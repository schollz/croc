package cli

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/stretchr/testify/require"
)

// Run the CLI sender in a subprocess to isolate its working directory, settings
// and terminal output from the receiver inspecting the actual offer.
func TestSendFolderCounts(t *testing.T) {
	if os.Getenv("CROC_TEST_FOLDER_SENDER") == "1" {
		require.NoError(t, newApp().Run(flag.Args()))
		return
	}

	for _, tt := range []struct {
		name string
		args []string
		want int
	}{
		{"text", []string{"--exclude", "unused", "--text", "hello"}, 0},
		{"substring", []string{"--exclude", "DROP,empty", "top"}, 1},
		{"exact", []string{"--exclude-file", "a/b/drop.txt", "top"}, 2},
		{"git", []string{"--git", "top"}, 2},
		{"skipped symlink", []string{"top"}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source, dest := t.TempDir(), t.TempDir()
			t.Chdir(dest)
			top := filepath.Join(source, "top")
			require.NoError(t, os.MkdirAll(filepath.Join(top, "a", "b"), 0o755))
			require.NoError(t, os.Mkdir(filepath.Join(top, "empty"), 0o755))
			keep := filepath.Join(top, "keep.txt")
			require.NoError(t, os.WriteFile(keep, []byte("keep"), 0o600))
			drop := filepath.Join(top, "a", "b", "drop.txt")
			if tt.name == "skipped symlink" {
				if err := os.Symlink(keep, drop); err != nil {
					t.Skipf("symlink creation unavailable: %v", err)
				}
			} else {
				require.NoError(t, os.WriteFile(drop, []byte("drop"), 0o600))
			}
			if tt.name == "git" {
				require.NoError(t, os.WriteFile(filepath.Join(top, ".gitignore"), []byte("drop.txt\n"), 0o600))
			}

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			relay := folderTestRelay(t, ctx)
			const secret = "test-folder-counts"
			receiver, err := croc.NewCtx(ctx, croc.Options{
				SharedSecret: secret, RelayAddress: relay, RelayPassword: models.DEFAULT_PASSPHRASE,
				DisableLocal: true, NoPrompt: true, Curve: pakekey.DefaultCurve,
			})
			require.NoError(t, err)
			args := []string{"-test.run=^TestSendFolderCounts$", "--", "croc", "--relay", relay,
				"--ignore-stdin", "--disable-clipboard", "--no-update-check", "send", "--no-local", "--transport", "relay"}
			cmd := exec.CommandContext(ctx, os.Args[0], append(args, tt.args...)...)
			cmd.Dir = source
			cmd.Env = append(os.Environ(), "CROC_TEST_FOLDER_SENDER=1", "CROC_SECRET="+secret,
				"CROC_CONFIG_DIR="+t.TempDir(), "CROC_PASS="+models.DEFAULT_PASSPHRASE, "SOCKS5_PROXY=", "HTTP_PROXY=", "NO_COLOR=1")
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			require.NoError(t, cmd.Start())
			receiveErr := receiver.Receive()
			sendErr := cmd.Wait()
			require.NoError(t, receiveErr, "%s", output.String())
			require.NoError(t, sendErr, "%s", output.String())
			require.Equal(t, tt.want, receiver.TotalNumberFolders)
			if tt.want == 0 {
				require.True(t, receiver.Options.SendingText)
				require.Contains(t, output.String(), "Sending 'text' (")
				return
			}
			require.Contains(t, output.String(), fmt.Sprintf("and %d folders (", tt.want))
			require.FileExists(t, "top/keep.txt")
			require.NoDirExists(t, "top/a")
			if tt.want == 2 {
				require.DirExists(t, "top/empty")
			} else {
				require.NoDirExists(t, "top/empty")
			}
		})
	}
}

func folderTestRelay(t *testing.T, ctx context.Context) string {
	t.Helper()
	start := func(banner ...string) *net.TCPAddr {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		done := make(chan error, 1)
		go func() {
			done <- tcp.RunWithListener(listener, models.DEFAULT_PASSPHRASE, tcp.WithCtx(ctx), tcp.WithBanner(banner...))
		}()
		t.Cleanup(func() {
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Error("relay did not stop")
			}
		})
		return listener.Addr().(*net.TCPAddr)
	}
	data := start()
	return start(fmt.Sprint(data.Port)).String()
}
