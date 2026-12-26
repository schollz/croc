package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/croc"
	storeapi "github.com/schollz/croc/v11/src/store"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/stretchr/testify/require"
)

// runJSON runs croc --json with args and returns what it printed to stderr,
// where every line has to be a JSON object with a type.
func runJSON(t *testing.T, args ...string) ([]map[string]any, error) {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "stderr")
	require.NoError(t, err)
	defer output.Close()
	oldArgs, oldStderr := os.Args, os.Stderr
	defer func() { os.Args, os.Stderr = oldArgs, oldStderr }()
	os.Args, os.Stderr = append([]string{"croc", "--json"}, args...), output
	runErr := RunContext(t.Context())

	data, err := os.ReadFile(output.Name())
	require.NoError(t, err)
	var events []map[string]any
	for lines := bufio.NewScanner(bytes.NewReader(data)); lines.Scan(); {
		var event map[string]any
		require.NoError(t, json.Unmarshal(lines.Bytes(), &event), "%q", lines.Text())
		require.NotEmpty(t, event["type"])
		events = append(events, event)
	}
	return events, runErr
}

func eventTypes(events []map[string]any) (types []string) {
	for _, event := range events {
		name := event["type"].(string)
		if name == "phase" {
			name += " " + event["phase"].(string)
		}
		types = append(types, name)
	}
	return types
}

func isolateJSONTest(t *testing.T) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CROC_CONFIG_DIR", configDir)
	t.Setenv("CROC_SECRET", "")
	t.Setenv("CROC_STORE_TOKEN", "")
	// An available update must not add a notice to the events.
	t.Setenv("CROC_DO_CHECK", "1")
	require.NoError(t, writeVersionCheckCache(filepath.Join(configDir, versionCheckCacheName), versionCheckCache{CheckedAt: time.Now(), LatestVersion: "999.0.0"}))
}

func TestJSONStoredTransfer(t *testing.T) {
	isolateJSONTest(t)
	service, err := storeapi.New(storeapi.Config{
		Root: t.TempDir(), MaxTransferBytes: 8 << 20, MaxTotalBytes: 32 << 20,
		MinFreeBytes: 1, MaxDownloads: 10, CreatePerHour: 100, MaxActiveUploads: 10, DisableRootLock: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)
	source := filepath.Join(t.TempDir(), "stored.txt")
	require.NoError(t, os.WriteFile(source, []byte("stored upload fixture"), 0o600))
	files := []any{map[string]any{"name": "stored.txt", "bytes": 21.0}}

	events, err := runJSON(t, "--ignore-stdin", "--disable-clipboard", "store", "--url", server.URL, source)
	require.NoError(t, err)
	require.Equal(t, []string{
		"version", "phase hashing", "phase connecting", "phase transferring", "progress", "store", "complete", "phase complete",
	}, eventTypes(events))
	require.Equal(t, map[string]any{"type": "version", "version": Version, "role": "sender"}, events[0])
	require.Equal(t, 100.0, events[4]["percent"])
	require.Equal(t, files, events[6]["files"])
	stored := events[5]
	require.Contains(t, stored["url"], server.URL)
	receipts, err := readStoreReceipts()
	require.NoError(t, err)
	require.Len(t, receipts, 1)
	require.Equal(t, receipts[0].ID, stored["revokeId"])
	expires, err := time.Parse(time.RFC3339, stored["expiresAt"].(string))
	require.NoError(t, err)
	require.WithinDuration(t, receipts[0].ExpiresAt, expires, time.Second)

	t.Setenv("CROC_STORE_TOKEN", stored["token"].(string))
	out := t.TempDir()
	events, err = runJSON(t, "--yes", "--out", out)
	require.NoError(t, err)
	require.Equal(t, []string{
		"version", "phase connecting", "phase transferring", "progress", "complete", "phase complete",
	}, eventTypes(events))
	require.Equal(t, "receiver", events[0]["role"])
	require.Equal(t, files, events[4]["files"])
	require.FileExists(t, filepath.Join(out, "stored.txt"))

	// The only download is used up, so the next one ends with an error event.
	events, err = runJSON(t, "--yes", "--out", t.TempDir())
	require.Error(t, err)
	require.Equal(t, []string{"version", "phase connecting", "error"}, eventTypes(events))
	require.Equal(t, err.Error(), events[2]["message"])
}

func TestJSONFailsWhereCrocPrintsInstructions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows accepts code phrases as arguments")
	}
	isolateJSONTest(t)
	file := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	for _, args := range [][]string{
		{"--relay", "127.0.0.1:1", "7123-code-on-commandline"},
		{"--relay", "127.0.0.1:1", "--ignore-stdin", "send", "--code", "7123-code-on-commandline", file},
		{file},
	} {
		events, err := runJSON(t, args...)
		require.Error(t, err)
		require.Equal(t, []string{"version", "error"}, eventTypes(events), args)
		require.Equal(t, "failed", events[1]["code"])
	}
}

func TestErrorCode(t *testing.T) {
	for want, errs := range map[string][]error{
		"canceled":          {context.Canceled, fmt.Errorf("receive: %w", context.Canceled)},
		"refused":           {errors.New("refused files"), errors.New("stored transfer refused"), errors.New("peer refused SAS verification")},
		"peer_failed":       {errors.New("peer error: refusing files"), fmt.Errorf("%w: peer error: refusing files", croc.ErrDERPConnection)},
		"auth_failed":       {errors.New("cipher: message authentication failed"), errors.New("password mismatch")},
		"handshake_failed":  {errors.New("could not secure channel"), fmt.Errorf("local discovery failed: %w", io.EOF)},
		"relay_unreachable": {fmt.Errorf("%w: connection refused", croc.ErrRelayConnection), errors.New("could not connect to 127.0.0.1:1: i/o timeout")},
		"rate_limited":      {fmt.Errorf("%w: could not connect to 127.0.0.1:1: %v", croc.ErrRelayConnection, tcp.ErrAdmissionLimited)},
		"timed_out":         {context.DeadlineExceeded, errors.New("local discovery failed: read tcp: i/o timeout")},
		"failed":            {errors.New("no such file or directory"), errors.New("connection refused")},
	} {
		for _, err := range errs {
			require.Equal(t, want, errorCode(err), err.Error())
		}
	}
}
