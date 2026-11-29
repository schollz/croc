package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/stretchr/testify/require"
)

func TestResolveReceiveSharedSecret(t *testing.T) {
	tests := []struct {
		name        string
		goos        string
		secret      string
		envSecret   string
		classic     bool
		force       bool
		wantSecret  string
		wantRefused bool
		wantForced  bool
	}{
		{name: "unix command-line code is refused without force", goos: "linux", secret: "film-alibi-jet", wantRefused: true},
		{name: "unix command-line code is accepted with force", goos: "linux", secret: "film-alibi-jet", force: true, wantSecret: "film-alibi-jet", wantForced: true},
		{name: "environment code wins over a forced command-line code", goos: "linux", secret: "film-alibi-jet", envSecret: "env-secret-code", force: true, wantSecret: "env-secret-code"},
		{name: "environment code is used without a command-line code", goos: "darwin", envSecret: "env-secret-code", force: true, wantSecret: "env-secret-code"},
		{name: "classic mode accepts without warning", goos: "linux", secret: "film-alibi-jet", classic: true, force: true, wantSecret: "film-alibi-jet"},
		{name: "windows accepts without warning", goos: "windows", secret: "film-alibi-jet", force: true, wantSecret: "film-alibi-jet"},
		{name: "no code prompts", goos: "linux", force: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			secret, refused, forced := resolveReceiveSharedSecret(tt.goos, tt.secret, tt.envSecret, tt.classic, tt.force)
			require.Equal(t, tt.wantSecret, secret)
			require.Equal(t, tt.wantRefused, refused)
			require.Equal(t, tt.wantForced, forced)
		})
	}
}

func TestWriteForcedCommandLineCodeWarning(t *testing.T) {
	var output strings.Builder
	writeForcedCommandLineCodeWarning(&output, false)
	require.Equal(t, forcedCommandLineCodeWarning, output.String())
	require.Contains(t, output.String(), "process list")

	var quiet strings.Builder
	writeForcedCommandLineCodeWarning(&quiet, true)
	require.Empty(t, quiet.String())
}

func TestForceFlagParsesForReceiveAndSend(t *testing.T) {
	classicFile := isolateConfigDir(t)
	for _, args := range [][]string{
		{"croc", "-f", "film-alibi-jet"},
		{"croc", "--force", "film-alibi-jet"},
		{"croc", "-f", "send", "--code", "film-alibi-jet", "file.txt"},
	} {
		app := newApp()
		var force bool
		app.Action = func(c *cli.Context) error {
			force = c.Bool("force")
			return nil
		}
		for _, command := range app.Commands {
			if command.Name == "send" {
				command.Action = app.Action
			}
		}
		require.NoError(t, app.Run(args), args)
		require.True(t, force, args)
	}
	require.NoFileExists(t, classicFile)
}

func TestUnixReceiveRefusesCommandLineCodeWithoutForce(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("UNIX-only restriction")
	}
	classicFile := isolateConfigDir(t)
	unsetEnv(t, "CROC_SECRET")
	t.Setenv("CROC_DO_CHECK", "0")

	stdout, stderr := captureStdoutStderr(t, func() {
		require.NoError(t, newApp().Run([]string{"croc", "--ignore-stdin", "film-alibi-jet"}))
	})
	require.Contains(t, stdout, "does not accept receive codes on the UNIX")
	require.Contains(t, stdout, "croc -f 'film-alibi-jet'")
	require.NotContains(t, stderr, forcedCommandLineCodeWarning)
	require.NoFileExists(t, classicFile)
}

func TestUnixReceiveAcceptsCommandLineCodeWithForce(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("UNIX-only restriction")
	}
	classicFile := isolateConfigDir(t)
	unsetEnv(t, "CROC_SECRET")
	t.Setenv("CROC_DO_CHECK", "0")
	t.Chdir(t.TempDir())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	stdout, stderr := captureStdoutStderr(t, func() {
		go func() {
			defer close(done)
			// The cancelled context stops the transfer right after the code
			// has been accepted; only the code handling is under test.
			_ = newApp().RunContext(ctx, []string{"croc", "-f", "--ignore-stdin", "--disable-clipboard", "--relay", "127.0.0.1:1", "film-alibi-jet"})
		}()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("forced receive did not stop after its context was cancelled")
		}
	})
	require.NotContains(t, stdout, "does not accept receive codes")
	require.Contains(t, stderr, forcedCommandLineCodeWarning)
	require.NoFileExists(t, classicFile)
}

func isolateConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CROC_CONFIG_DIR", dir)
	return filepath.Join(dir, "classic_enabled")
}

func captureStdoutStderr(t *testing.T, run func()) (string, string) {
	t.Helper()
	outRead, outWrite, err := os.Pipe()
	require.NoError(t, err)
	errRead, errWrite, err := os.Pipe()
	require.NoError(t, err)
	oldStdout, oldStderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outWrite, errWrite
	outDone := make(chan string)
	errDone := make(chan string)
	go func() { b, _ := io.ReadAll(outRead); outDone <- string(b) }()
	go func() { b, _ := io.ReadAll(errRead); errDone <- string(b) }()
	func() {
		defer func() {
			os.Stdout, os.Stderr = oldStdout, oldStderr
			outWrite.Close()
			errWrite.Close()
		}()
		run()
	}()
	return <-outDone, <-errDone
}

func TestUnixCodeHintsMentionForce(t *testing.T) {
	require.Contains(t, unixSendCodeMessage, "croc -f send --code **** file.txt")
	require.Contains(t, formatUnixSSHCodeMessage("acid-acorn-acre-acts-ahead-alien", "", "", false), "add -f before ssh")
}
