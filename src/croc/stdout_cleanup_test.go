package croc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStdoutDoesNotDeleteUnwrittenLocalFile(t *testing.T) {
	const kept = "keep-this-local-copy\n"
	senderPayload := []byte("sender-bytes-that-differ\n")
	keptCopy := kept

	tests := []struct {
		name            string
		sender          []byte
		local           *string
		answer          string
		inputErr        error
		wantPrompts     int
		wantTransferred int
		wantUnchanged   int
		wantContents    *string
	}{
		{
			name:         "declined overwrite",
			sender:       senderPayload,
			local:        &keptCopy,
			answer:       "n",
			wantPrompts:  1,
			wantContents: &keptCopy,
		},
		{
			name:         "overwrite prompt eof",
			sender:       senderPayload,
			local:        &keptCopy,
			inputErr:     io.EOF,
			wantPrompts:  1,
			wantContents: &keptCopy,
		},
		{
			name:         "declined resume",
			sender:       senderPayload,
			local:        new(string(senderPayload[:8])),
			answer:       "n",
			wantPrompts:  1,
			wantContents: new(string(senderPayload[:8])),
		},
		{
			name:          "identical hash",
			sender:        senderPayload,
			local:         new(string(senderPayload)),
			wantUnchanged: 1,
			wantContents:  new(string(senderPayload)),
		},
		{
			name:            "approved overwrite is removed after stdout",
			sender:          senderPayload,
			local:           &keptCopy,
			answer:          "y",
			wantPrompts:     1,
			wantTransferred: 1,
		},
		{
			name:            "new file is staged and removed",
			sender:          senderPayload,
			wantTransferred: 1,
		},
		{
			name:            "new empty file is staged and removed",
			sender:          []byte{},
			wantTransferred: 1,
		},
		{
			name:         "declined empty overwrite",
			sender:       []byte{},
			local:        &keptCopy,
			answer:       "n",
			wantPrompts:  1,
			wantContents: &keptCopy,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			receiveDir := t.TempDir()
			sendDir := t.TempDir()
			payloadPath := filepath.Join(sendDir, ".bashrc")
			if err := os.WriteFile(payloadPath, tc.sender, 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.local != nil {
				if err := os.WriteFile(filepath.Join(receiveDir, ".bashrc"), []byte(*tc.local), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(receiveDir)

			prompts := 0
			originalInput := receiveOverwriteInput
			receiveOverwriteInput = func(context.Context, string) (string, error) {
				prompts++
				return tc.answer, tc.inputErr
			}
			t.Cleanup(func() { receiveOverwriteInput = originalInput })

			localPorts := freeConsecutiveTestPorts(t, 2)
			localAddress := net.JoinHostPort("127.0.0.1", localPorts[0])
			secret := fmt.Sprintf("8123-stdoutclean-%d", time.Now().UnixNano())
			sender, err := newTestClient(Options{
				IsSender:      true,
				SharedSecret:  secret,
				RelayAddress:  localAddress,
				RelayPorts:    append([]string(nil), localPorts...),
				RelayPassword: "pass123",
				NoPrompt:      true,
				DisableLocal:  false,
				OnlyLocal:     true,
				Curve:         "ed25519",
				GitIgnore:     false,
				NoCompress:    true,
			})
			if err != nil {
				t.Fatal(err)
			}
			receiver, err := newTestClient(Options{
				IsSender:      false,
				SharedSecret:  secret,
				RelayAddress:  localAddress,
				IP:            localAddress,
				RelayPassword: "pass123",
				Stdout:        true,
				NoPrompt:      true,
				DisableLocal:  false,
				Curve:         "ed25519",
				NoCompress:    true,
			})
			if err != nil {
				t.Fatal(err)
			}

			filesInfo, emptyFolders, totalNumberFolders, err := GetFilesInfo([]string{payloadPath}, false, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			results := make(chan error, 2)
			go func() {
				results <- sender.Send(filesInfo, emptyFolders, totalNumberFolders)
			}()
			waitForRelayPorts(t, localPorts)
			go func() {
				results <- receiver.Receive()
			}()
			waitForTransferResults(t, results, 2, 20*time.Second, sender, receiver)

			if prompts != tc.wantPrompts {
				t.Errorf("overwrite prompts = %d, want %d", prompts, tc.wantPrompts)
			}
			if receiver.numberOfTransferredFiles != tc.wantTransferred {
				t.Errorf("transferred files = %d, want %d", receiver.numberOfTransferredFiles, tc.wantTransferred)
			}
			// A finished non-empty receive is hashed again and counted unchanged.
			// Only the skip path must report the unchanged total exactly.
			if tc.wantTransferred == 0 && receiver.numberOfUnchangedFiles != tc.wantUnchanged {
				t.Errorf("unchanged files = %d, want %d", receiver.numberOfUnchangedFiles, tc.wantUnchanged)
			}

			got, err := os.ReadFile(filepath.Join(receiveDir, ".bashrc"))
			if tc.wantContents == nil {
				if err == nil {
					t.Fatalf("staging file still exists with contents %q", got)
				}
				if !os.IsNotExist(err) {
					t.Fatalf("stat staging file: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("pre-existing .bashrc was removed: %v", err)
			}
			if string(got) != *tc.wantContents {
				t.Fatalf("pre-existing .bashrc contents = %q, want %q", got, *tc.wantContents)
			}
		})
	}
}

func TestStdoutCleanupKeepsTransferError(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("partial.bin", []byte("part"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := overwriteTestClient(t, FileInfo{Name: "partial.bin", FolderRemote: ".", Size: 100}, Options{
		HashAlgorithm: defaultHashAlgorithm,
		NoPrompt:      true,
		Stdout:        true,
	})
	if err := client.recipientInitializeFile(); err != nil {
		t.Fatal(err)
	}
	client.stop = newStop(context.Background())
	client.updateLifecycle(func(state *transferLifecycle) { state.ChannelSecured = true })
	client.markTransferStarted()
	client.connection(0).Close()

	if err := client.transfer(); !isTransferDisconnectError(err) {
		t.Fatalf("transfer error = %v, want a disconnect error", err)
	}
	if _, err := os.Stat("partial.bin"); !os.IsNotExist(err) {
		t.Fatalf("partial file was not removed: %v", err)
	}
}

func TestStdoutPrintsOnceWhenConnectionDropsAfterPrinting(t *testing.T) {
	// More than a pipe holds, so printing is still blocked when the connection drops.
	payload := strings.Repeat("printed only once\n", 50_000)
	for _, tc := range []struct {
		name, file    string
		text, archive bool
	}{
		{name: "file", file: "payload.txt"},
		{name: "text", file: "croc-stdin-payload", text: true},
		{name: "archive", file: "folder.zip", archive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			receiveDir := t.TempDir()
			if tc.archive {
				writeTestZip(t, tc.file, map[string]string{"folder/payload.txt": payload})
			} else if err := os.WriteFile(tc.file, []byte(payload), 0o644); err != nil {
				t.Fatal(err)
			}
			filesInfo, emptyFolders, totalNumberFolders, err := GetFilesInfo([]string{tc.file}, false, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			filesInfo[0].TempFile = tc.archive

			controlPort, stopRelay := startReconnectRelay(t)
			defer stopRelay()
			options := Options{
				IsSender:       true,
				SharedSecret:   fmt.Sprintf("8124-stdoutonce-%d", time.Now().UnixNano()),
				RelayAddress:   net.JoinHostPort("127.0.0.1", controlPort),
				RelayPassword:  "pass123",
				NoPrompt:       true,
				DisableLocal:   true,
				Curve:          "ed25519",
				NoCompress:     true,
				NoMultiplexing: true,
				SendingText:    tc.text,
			}
			sender, err := newTestClient(options)
			if err != nil {
				t.Fatal(err)
			}
			options.IsSender, options.SendingText = false, false
			options.Stdout, options.OutDir = !tc.text, receiveDir
			receiver, err := newTestClient(options)
			if err != nil {
				t.Fatal(err)
			}

			stdout, stdoutWriter, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stdout.Close() })
			redirectTestStdout(t, stdoutWriter)
			printed := make(chan string, 1)
			go func() {
				first := make([]byte, 1)
				_, _ = io.ReadFull(stdout, first)
				sender.connection(0).Close()
				rest, _ := io.ReadAll(stdout)
				printed <- string(first) + string(rest)
			}()

			results := make(chan error, 2)
			go func() { results <- sender.Send(filesInfo, emptyFolders, totalNumberFolders) }()
			go func() {
				if err := waitHashed(sender); err != nil {
					results <- err
					return
				}
				results <- receiver.Receive()
			}()
			waitForTransferResults(t, results, 2, 20*time.Second, sender, receiver)
			_ = stdoutWriter.Close()

			if got := strings.Count(<-printed, payload); got != 1 {
				t.Errorf("payload printed %d times, want 1", got)
			}
			if tc.archive {
				if got, err := os.ReadFile(filepath.Join(receiveDir, "folder", "payload.txt")); err != nil || string(got) != payload {
					t.Errorf("extracted %d bytes, %v, want %d", len(got), err, len(payload))
				}
			}
		})
	}
}

func redirectTestStdout(t *testing.T, out *os.File) {
	t.Helper()
	previous := os.Stdout
	os.Stdout = out
	t.Cleanup(func() {
		os.Stdout = previous
		_ = out.Close()
	})
}

func TestStdoutWriteErrorFailsTransfer(t *testing.T) {
	name := filepath.Join(t.TempDir(), "read-only")
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	readOnly, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	redirectTestStdout(t, readOnly)
	_, first, second := promptTransfer(t, map[string]string{"payload.txt": "payload"}, nil,
		Options{}, Options{Stdout: true, NoPrompt: true})
	if first == nil || second == nil {
		t.Fatalf("both sides should fail: %v, %v", first, second)
	}
	if !strings.Contains(errors.Join(first, second).Error(), "write to stdout") {
		t.Fatalf("missing stdout error: %v, %v", first, second)
	}
}

func TestStdoutKeepsReplacement(t *testing.T) {
	t.Chdir(t.TempDir())
	client := overwriteTestClient(t, FileInfo{Name: "payload", FolderRemote: ".", Size: 5}, Options{Stdout: true})
	if err := client.recipientInitializeFile(); err != nil {
		t.Fatal(err)
	}
	if err := client.CurrentFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("payload", "moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("payload", []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := client.cleanupStdoutFiles(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile("payload"); err != nil || string(got) != "local" {
		t.Fatalf("replacement file = %q, %v", got, err)
	}
}

func TestStdoutCleansEveryStagedFile(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	redirectTestStdout(t, out)
	files := map[string]string{"a": "first", "b": "second", "empty": "", "same": "keep"}
	dir, sendErr, receiveErr := promptTransfer(t, files, map[string]string{"same": "keep"}, Options{}, Options{Stdout: true, NoPrompt: true})
	if sendErr != nil || receiveErr != nil {
		t.Fatalf("transfer failed: %v, %v", sendErr, receiveErr)
	}
	if got, err := os.ReadFile(out.Name()); err != nil || (string(got) != "firstsecond" && string(got) != "secondfirst") {
		t.Fatalf("stdout = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "same")); err != nil || string(got) != "keep" {
		t.Fatalf("unchanged file = %q, %v", got, err)
	}
	for _, name := range []string{"a", "b", "empty"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("staging file %s still exists: %v", name, err)
		}
	}
}
