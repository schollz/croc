package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	storeapi "github.com/schollz/croc/v11/src/store"
	"github.com/schollz/croc/v11/src/storeclient"
	"github.com/stretchr/testify/require"
)

func TestStoredReceiveResumesAfterInterruption(t *testing.T) {
	testStoredResume(t, false)
}

func TestStoredResumeRequiresConsentForPendingDestination(t *testing.T) {
	testStoredResume(t, true)
}

func testStoredResume(t *testing.T, existingDestination bool) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CROC_CONFIG_DIR", configDir)
	t.Setenv("CROC_DO_CHECK", "0")
	require.NoError(t, writeVersionCheckCache(filepath.Join(configDir, versionCheckCacheName), versionCheckCache{CheckedAt: time.Now(), LatestVersion: Version}))
	service, err := storeapi.New(storeapi.Config{
		Root: t.TempDir(), MaxTransferBytes: 8 << 20, MaxTotalBytes: 32 << 20,
		MinFreeBytes: 1, MaxDownloads: 10, CreatePerHour: 100, MaxActiveUploads: 10, DisableRootLock: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	// While interrupt is set, only the first file's chunk can be downloaded.
	var interrupt atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if interrupt.Load() && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/chunks/") && !strings.HasSuffix(r.URL.Path, "/chunks/0") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		service.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	sourceDir := t.TempDir()
	names := []string{"first.txt", "second.txt"}
	var paths []string
	for _, name := range names {
		path := filepath.Join(sourceDir, name)
		require.NoError(t, os.WriteFile(path, []byte(name), 0600))
		paths = append(paths, path)
	}
	uploaded, err := new(storeclient.Client).Upload(t.Context(), server.URL, paths, storeclient.Callbacks{})
	require.NoError(t, err)
	token, err := uploaded.Share.CLIToken()
	require.NoError(t, err)
	t.Setenv("CROC_STORE_TOKEN", token)

	output := t.TempDir()
	args := []string{"croc", "--ignore-stdin", "--disable-clipboard", "--quiet", "--yes", "--out", output}
	interrupt.Store(true)
	require.Error(t, newApp().RunContext(t.Context(), args))
	require.FileExists(t, filepath.Join(output, names[0]))
	require.NoFileExists(t, filepath.Join(output, names[1]))

	interrupt.Store(false)
	if existingDestination {
		destination := filepath.Join(output, names[1])
		require.NoError(t, os.WriteFile(destination, []byte("keep"), 0600))
		require.EqualError(t, newApp().RunContext(t.Context(), args),
			"destination already exists (use --overwrite): "+destination)
		data, err := os.ReadFile(destination)
		require.NoError(t, err)
		require.Equal(t, "keep", string(data))
		args = append(args, "--overwrite")
	}
	require.NoError(t, newApp().RunContext(t.Context(), args))
	for _, name := range names {
		got, err := os.ReadFile(filepath.Join(output, name))
		require.NoError(t, err)
		require.Equal(t, name, string(got))
	}
}
