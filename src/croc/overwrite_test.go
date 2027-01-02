package croc

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/message"
	"github.com/schollz/croc/v11/src/receivefs"
)

// discardingPeer returns a connection to a peer that reads everything.
func discardingPeer(t *testing.T) *comm.Comm {
	t.Helper()
	local, remote := net.Pipe()
	go func() {
		_, _ = io.Copy(io.Discard, remote)
	}()
	t.Cleanup(func() {
		_ = local.Close()
		_ = remote.Close()
	})
	return comm.New(local)
}

func overwriteTestClient(t *testing.T, file FileInfo, options Options) *Client {
	t.Helper()
	client := &Client{
		Options:               options,
		FilesToTransfer:       []FileInfo{file},
		FilesHasFinished:      make(map[int]struct{}),
		TotalNumberOfContents: 1,
		conn:                  []*comm.Comm{discardingPeer(t)},
		receiveMutex:          new(sync.Mutex),
	}
	client.updateLifecycle(func(state *transferLifecycle) { state.FileInfoTransferred = true })
	t.Cleanup(client.closeReceiveFilesystem)
	t.Cleanup(func() {
		if client.CurrentFile != nil {
			_ = client.CurrentFile.Close()
		}
	})
	return client
}

func TestReceiveOverwritePromptHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	overwrite, err := (&Client{}).askReceiveOverwrite(ctx, nil, FileInfo{Name: "payload", FolderRemote: "."}, false)
	if overwrite || !errors.Is(err, context.Canceled) {
		t.Fatalf("askReceiveOverwrite() = (%v, %v), want (false, context.Canceled)", overwrite, err)
	}
}

func TestSizeZeroOverwriteRequiresApproval(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".bashrc", []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	originalInput := receiveOverwriteInput
	receiveOverwriteInput = func(context.Context, string) (string, error) { return "n", nil }
	t.Cleanup(func() { receiveOverwriteInput = originalInput })

	client := overwriteTestClient(t, FileInfo{Name: ".bashrc", FolderRemote: ".", Size: 0}, Options{
		HashAlgorithm: defaultHashAlgorithm,
		NoPrompt:      true,
	})
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(".bashrc")
	if err != nil || string(contents) != "keep me" {
		t.Fatalf("declined overwrite contents = %q, %v", contents, err)
	}
}

func TestSizeZeroOverwriteFlagTruncates(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".bashrc", []byte("replace me"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := overwriteTestClient(t, FileInfo{Name: ".bashrc", FolderRemote: ".", Size: 0}, Options{
		HashAlgorithm: defaultHashAlgorithm,
		Overwrite:     true,
	})
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(".bashrc")
	if err != nil || info.Size() != 0 {
		t.Fatalf("overwritten file info = %+v, %v", info, err)
	}
}

func TestIncomingSymlinkOverwriteRequiresApproval(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("destination", []byte("regular file"), 0o644); err != nil {
		t.Fatal(err)
	}
	originalInput := receiveOverwriteInput
	receiveOverwriteInput = func(context.Context, string) (string, error) { return "n", nil }
	t.Cleanup(func() { receiveOverwriteInput = originalInput })

	client := overwriteTestClient(t, FileInfo{Name: "destination", FolderRemote: ".", Symlink: "target"}, Options{HashAlgorithm: defaultHashAlgorithm})
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat("destination")
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("declined symlink overwrite info = %+v, %v", info, err)
	}
}

func TestNewSizeZeroFileDoesNotPrompt(t *testing.T) {
	t.Chdir(t.TempDir())
	originalInput := receiveOverwriteInput
	receiveOverwriteInput = func(context.Context, string) (string, error) {
		t.Fatal("overwrite prompt called for new file")
		return "", nil
	}
	t.Cleanup(func() { receiveOverwriteInput = originalInput })

	client := overwriteTestClient(t, FileInfo{Name: "empty", FolderRemote: ".", Size: 0}, Options{HashAlgorithm: defaultHashAlgorithm})
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat("empty")
	if err != nil || info.Size() != 0 {
		t.Fatalf("new empty file info = %+v, %v", info, err)
	}
}

func TestReceiveStdinNamedFileCollision(t *testing.T) {
	const name = "croc-stdin-notes.txt"
	const original = "keep me"
	files := []struct {
		name    string
		size    int64
		symlink string
	}{
		{name: "same size", size: int64(len(original))},
		{name: "shorter", size: 3},
		{name: "longer", size: 12},
		{name: "empty"},
		{name: "symlink", size: 6, symlink: "target"},
	}
	policies := []struct {
		name        string
		answer      string
		inputErr    error
		overwrite   bool
		rename      bool
		wantPrompts int
		wantReceive bool
	}{
		{name: "declined", answer: "n", wantPrompts: 1},
		{name: "closed stdin", inputErr: io.EOF, wantPrompts: 1},
		{name: "approved", answer: "yes", wantPrompts: 1, wantReceive: true},
		{name: "overwrite", overwrite: true, wantReceive: true},
		{name: "rename", rename: true, wantReceive: true},
	}
	for _, file := range files {
		for _, policy := range policies {
			t.Run(file.name+"/"+policy.name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				if err := os.WriteFile(name, []byte(original), 0o644); err != nil {
					t.Fatal(err)
				}
				promptCount := 0
				originalInput := receiveOverwriteInput
				receiveOverwriteInput = func(context.Context, string) (string, error) {
					promptCount++
					return policy.answer, policy.inputErr
				}
				t.Cleanup(func() { receiveOverwriteInput = originalInput })

				client := overwriteTestClient(t, FileInfo{
					Name: name, FolderRemote: ".", Size: file.size, Symlink: file.symlink,
					Hash: []byte("different"), Mode: 0o644,
				}, Options{
					HashAlgorithm: defaultHashAlgorithm,
					NoPrompt:      true,
					Overwrite:     policy.overwrite,
					Rename:        policy.rename,
				})
				if err := client.updateIfRecipientHasFileInfo(); err != nil {
					t.Fatal(err)
				}
				if promptCount != policy.wantPrompts {
					t.Errorf("overwrite prompts = %d, want %d", promptCount, policy.wantPrompts)
				}
				if !policy.wantReceive || policy.rename {
					info, err := os.Lstat(name)
					if err != nil || !info.Mode().IsRegular() {
						t.Fatalf("original file replaced: info = %+v, err = %v", info, err)
					}
					contents, err := os.ReadFile(name)
					if err != nil || string(contents) != original {
						t.Fatalf("original contents = %q, %v, want %q", contents, err, original)
					}
				}
				if !policy.wantReceive {
					if client.CurrentFile != nil || client.lifecycleSnapshot().RecipientRequested {
						t.Fatal("declined file was opened or requested")
					}
					return
				}

				wantName := name
				if policy.rename {
					wantName = "croc-stdin-notes (1).txt"
				}
				if got := client.FilesToTransfer[0].Name; got != wantName {
					t.Fatalf("received filename = %q, want %q", got, wantName)
				}
				info, err := os.Lstat(wantName)
				if err != nil {
					t.Fatal(err)
				}
				if file.symlink != "" {
					target, err := os.Readlink(wantName)
					if err != nil || target != file.symlink {
						t.Fatalf("received symlink target = %q, %v, want %q", target, err, file.symlink)
					}
				} else {
					if !info.Mode().IsRegular() || info.Size() != file.size {
						t.Fatalf("received file info = %+v, want regular file of size %d", info, file.size)
					}
					if file.size > 0 && (client.CurrentFile == nil || !client.lifecycleSnapshot().RecipientRequested) {
						t.Fatal("approved file was not opened and requested")
					}
				}
			})
		}
	}
}

func TestReceiveTextArtifactDoesNotPromptOrRename(t *testing.T) {
	for _, policy := range []struct {
		name   string
		rename bool
	}{
		{name: "default"},
		{name: "rename", rename: true},
	} {
		t.Run(policy.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			const senderName = "croc-stdin-honest"
			const original = "keep me"
			if err := os.WriteFile(senderName, []byte(original), 0o644); err != nil {
				t.Fatal(err)
			}
			originalInput := receiveOverwriteInput
			receiveOverwriteInput = func(context.Context, string) (string, error) {
				t.Fatal("overwrite prompt called for receiver-created text artifact")
				return "", nil
			}
			t.Cleanup(func() { receiveOverwriteInput = originalInput })

			client := overwriteTestClient(t, FileInfo{}, Options{NoPrompt: true, Rename: policy.rename})
			client.resetLifecycle()
			done, err := client.processSenderInfo(SenderInfo{
				FilesToTransfer: []FileInfo{{Name: senderName, FolderRemote: ".", Size: 12}},
				SendingText:     true,
			})
			if done || err != nil {
				t.Fatalf("processSenderInfo() = (%v, %v), want accepted text offer", done, err)
			}
			artifactName := path.Base(client.FilesToTransfer[0].Name)
			if artifactName == senderName {
				t.Fatal("text transfer reused the sender's filename")
			}
			if err := client.updateIfRecipientHasFileInfo(); err != nil {
				t.Fatal(err)
			}
			if client.FilesToTransfer[0].Name != artifactName {
				t.Fatal("text artifact was renamed")
			}
			if client.CurrentFile == nil || !client.lifecycleSnapshot().RecipientRequested {
				t.Fatal("text artifact was not opened and requested")
			}
			contents, err := os.ReadFile(senderName)
			if err != nil || string(contents) != original {
				t.Fatalf("original contents = %q, %v, want %q", contents, err, original)
			}
		})
	}
}

func TestUnrequestedArchiveIsNotExtracted(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "keep.zip", map[string]string{"mine.txt": "mine"})
	originalInput := receiveOverwriteInput
	receiveOverwriteInput = func(context.Context, string) (string, error) {
		t.Error("unexpected overwrite prompt")
		return "n", nil
	}
	t.Cleanup(func() { receiveOverwriteInput = originalInput })

	client := overwriteTestClient(t, FileInfo{Name: "new.bin", FolderRemote: ".", Size: 1, Mode: 0o644}, Options{
		HashAlgorithm: defaultHashAlgorithm,
		NoPrompt:      true,
	})
	client.FilesToTransfer = append(client.FilesToTransfer, FileInfo{Name: "keep.zip", FolderRemote: ".", Size: 99999, TempFile: true})
	client.TotalNumberOfContents = len(client.FilesToTransfer)
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	if !client.lifecycleSnapshot().RecipientRequested || client.FilesToTransferCurrentNum != 0 {
		t.Fatal("expected the receiver to be waiting for the first file")
	}

	// Extraction must protect unvisited entries even if the transfer reports success.
	client.updateLifecycle(func(state *transferLifecycle) { state.Successful = true })
	checkArchivePreserved(t, client)
}

func checkArchivePreserved(t *testing.T, client *Client) {
	t.Helper()
	if err := client.extractReceivedArchives(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("keep.zip"); err != nil {
		t.Errorf("archive was removed: %v", err)
	}
	if _, err := os.Stat("mine.txt"); !os.IsNotExist(err) {
		t.Errorf("archive was extracted: %v", err)
	}
}

func TestArchiveRequiresCompletedWrite(t *testing.T) {
	for _, tc := range []struct {
		name              string
		written, finished bool
	}{
		{name: "unchanged local file", finished: true},
		{name: "unfinished download", written: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeTestZip(t, "keep.zip", map[string]string{"mine.txt": "mine"})
			client := overwriteTestClient(t, FileInfo{Name: "keep.zip", FolderRemote: ".", TempFile: true, written: tc.written}, Options{})
			if tc.finished {
				client.FilesHasFinished[0] = struct{}{}
			}
			checkArchivePreserved(t, client)
		})
	}
}

func TestReceivedArchiveExtractsAfterReconnect(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "source.zip", map[string]string{"mine.txt": "mine"})
	client := renameTestClient(t, defaultHashAlgorithm)
	hash, err := client.hashReceiveFile(t.Context(), "source.zip", defaultHashAlgorithm, receiveFileHash)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("source.zip")
	if err != nil {
		t.Fatal(err)
	}
	offered := FileInfo{Name: "received.zip", FolderRemote: ".", Size: int64(len(data)), Hash: hash, Mode: 0o644, TempFile: true}
	offerAgain(t, client, 0, offered)
	if _, err := client.CurrentFile.WriteAt(data, 0); err != nil {
		t.Fatal(err)
	}
	// The connection drops before the receiver verifies the completed download.
	offerAgain(t, client, 1, offered)
	if !client.lifecycleSnapshot().Successful {
		t.Fatal("matching archive did not finish after reconnect")
	}
	if err := client.extractReceivedArchives(); err != nil {
		t.Fatal(err)
	}
	if contents, err := os.ReadFile("mine.txt"); err != nil || string(contents) != "mine" {
		t.Fatalf("extracted contents = %q, %v", contents, err)
	}
	if _, err := os.Stat("received.zip"); !os.IsNotExist(err) {
		t.Fatalf("received archive was not removed: %v", err)
	}
}

func TestDeclinedArchiveIsNotExtracted(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "keep.zip", map[string]string{"mine.txt": "mine"})
	originalInput := receiveOverwriteInput
	receiveOverwriteInput = func(context.Context, string) (string, error) { return "n", nil }
	t.Cleanup(func() { receiveOverwriteInput = originalInput })

	client := overwriteTestClient(t, FileInfo{Name: "keep.zip", FolderRemote: ".", Size: 99999, TempFile: true}, Options{
		HashAlgorithm: defaultHashAlgorithm,
		NoPrompt:      true,
	})
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	if !client.lifecycleSnapshot().Successful {
		t.Fatal("transfer with only a declined file did not finish")
	}
	if _, finished := client.FilesHasFinished[0]; finished {
		t.Fatal("declined archive was recorded as finished")
	}
	checkArchivePreserved(t, client)
}

func TestOverwriteReplacesArchiveMembersWithoutPrompt(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "folder.zip", map[string]string{"folder/a.txt": "new"})
	if err := os.Mkdir("folder", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("folder/a.txt", []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := overwriteTestClient(t, FileInfo{Name: "folder.zip", FolderRemote: ".", TempFile: true}, Options{
		HashAlgorithm: defaultHashAlgorithm,
		NoPrompt:      true,
		Overwrite:     true,
		Prompt: func(_ context.Context, question Question) (bool, error) {
			t.Errorf("prompted for %q", question.Name)
			return false, nil
		},
	})
	markTestFileReceived(client)
	if err := client.extractReceivedArchives(); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile("folder/a.txt")
	if err != nil || string(contents) != "new" {
		t.Fatalf("extracted contents = %q, %v, want %q", contents, err, "new")
	}
	if _, err := os.Stat("folder.zip"); !os.IsNotExist(err) {
		t.Fatalf("extracted archive was not removed: %v", err)
	}
}

func TestOverwriteRefusesSymlinkAtArchiveMember(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "folder.zip", map[string]string{"folder/a.txt": "new"})
	if err := os.Mkdir("folder", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("folder/target.txt", []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.txt", "folder/a.txt"); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	client := overwriteTestClient(t, FileInfo{Name: "folder.zip", FolderRemote: ".", TempFile: true}, Options{
		HashAlgorithm: defaultHashAlgorithm,
		NoPrompt:      true,
		Overwrite:     true,
	})
	markTestFileReceived(client)
	err := client.extractReceivedArchives()
	if err == nil || !strings.Contains(err.Error(), "symlink destination path component") {
		t.Errorf("extraction error = %v, want the symlink refusal", err)
	}
	if target, err := os.Readlink("folder/a.txt"); err != nil || target != "target.txt" {
		t.Errorf("existing symlink = %q, %v, want target.txt", target, err)
	}
	if contents, err := os.ReadFile("folder/target.txt"); err != nil || string(contents) != "old" {
		t.Errorf("symlink target = %q, %v, want %q", contents, err, "old")
	}
}

func TestRenameKeepsExistingArchiveMembers(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "folder.zip", map[string]string{
		"folder/a.txt":     "new",
		"folder/a (1).txt": "sent with a number",
		"folder/b.txt":     "no conflict",
		"folder/link.txt":  "new link",
	})
	if err := os.Mkdir("folder", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("folder/a.txt", []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"folder/a.txt":     "old",
		"folder/a (1).txt": "sent with a number",
		"folder/a (2).txt": "new",
		"folder/b.txt":     "no conflict",
		"folder/link.txt":  "new link",
	}
	if err := os.Symlink("a.txt", "folder/link.txt"); err != nil {
		t.Logf("symlinks are unavailable: %v", err)
	} else {
		want["folder/link.txt"] = "old"
		want["folder/link (1).txt"] = "new link"
	}
	client := overwriteTestClient(t, FileInfo{Name: "folder.zip", FolderRemote: ".", TempFile: true}, Options{
		HashAlgorithm: defaultHashAlgorithm,
		NoPrompt:      true,
		Rename:        true,
		Prompt: func(_ context.Context, question Question) (bool, error) {
			t.Errorf("prompted for %q", question.Name)
			return false, nil
		},
	})
	markTestFileReceived(client)
	if err := client.extractReceivedArchives(); err != nil {
		t.Fatal(err)
	}
	for name, content := range want {
		if got, err := os.ReadFile(name); err != nil || string(got) != content {
			t.Errorf("%s = %q, %v, want %q", name, got, err, content)
		}
	}
	entries, err := os.ReadDir("folder")
	if err != nil || len(entries) != len(want) {
		t.Errorf("folder has %d entries, %v, want %d", len(entries), err, len(want))
	}
	if _, err := os.Stat("folder.zip"); !os.IsNotExist(err) {
		t.Errorf("extracted archive was not removed: %v", err)
	}
}

// lateWriter runs write once, from the first Err call after a member is staged.
type lateWriter struct {
	context.Context
	staged string
	write  func()
	done   bool
}

func (w *lateWriter) Err() error {
	if matches, _ := filepath.Glob(filepath.Join(".croc-extract-*", w.staged)); len(matches) > 0 && !w.done {
		w.done = true
		w.write()
	}
	return w.Context.Err()
}

func TestRenameKeepsFileCreatedDuringExtraction(t *testing.T) {
	for _, tc := range []struct {
		name, late, saved string
		existing, symlink bool
	}{
		{name: "numbered name", late: "a (1).txt", saved: "a (2).txt", existing: true},
		{name: "original name", late: "a.txt", saved: "a (1).txt"},
		{name: "symlink numbered name", late: "a (1).txt", saved: "a (2).txt", existing: true, symlink: true},
		{name: "symlink original name", late: "a.txt", saved: "a (1).txt", symlink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			want := map[string]string{tc.late: "late", tc.saved: "incoming"}
			if tc.symlink {
				if err := os.Symlink("target", "probe"); err != nil {
					t.Skipf("symlinks are unavailable: %v", err)
				}
				if err := os.Remove("probe"); err != nil {
					t.Fatal(err)
				}
				writeTestSymlinkZip(t, "input.zip", "a.txt", "target")
				if err := os.WriteFile("target", []byte("incoming"), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				writeTestZip(t, "input.zip", map[string]string{"a.txt": "incoming"})
			}
			if tc.existing {
				want["a.txt"] = "existing"
				if err := os.WriteFile("a.txt", []byte("existing"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			client := overwriteTestClient(t, FileInfo{Name: "input.zip", FolderRemote: ".", TempFile: true}, Options{
				HashAlgorithm: defaultHashAlgorithm, NoPrompt: true, Rename: true,
			})
			ctx := &lateWriter{Context: t.Context(), staged: "a.txt", write: func() {
				if err := os.WriteFile(tc.late, []byte("late"), 0o644); err != nil {
					t.Error(err)
				}
			}}
			client.stop = &stop{ctx: ctx}
			markTestFileReceived(client)
			if err := client.extractReceivedArchives(); err != nil {
				t.Fatal(err)
			}
			if !ctx.done {
				t.Fatal("the late file was never written")
			}
			for name, content := range want {
				if got, err := os.ReadFile(name); err != nil || string(got) != content {
					t.Errorf("%s = %q, %v, want %q", name, got, err, content)
				}
			}
			if tc.symlink {
				if target, err := os.Readlink(tc.saved); err != nil || target != "target" {
					t.Errorf("%s links to %q, %v, want target", tc.saved, target, err)
				}
			}
			if leftover, _ := filepath.Glob(".croc-extract-*"); len(leftover) != 0 {
				t.Errorf("staging was not removed: %v", leftover)
			}
		})
	}
}

func TestRenameSkipsImplicitArchiveDirectories(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "input.zip", map[string]string{"a.txt": "incoming", "a (1).txt/b": "nested"})
	if err := os.WriteFile("a.txt", []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := overwriteTestClient(t, FileInfo{Name: "input.zip", FolderRemote: ".", TempFile: true}, Options{
		// Rename takes precedence when both options are set.
		HashAlgorithm: defaultHashAlgorithm, NoPrompt: true, Rename: true, Overwrite: true,
	})
	markTestFileReceived(client)
	if err := client.extractReceivedArchives(); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"a.txt": "existing", "a (2).txt": "incoming", "a (1).txt/b": "nested"} {
		if got, err := os.ReadFile(name); err != nil || string(got) != content {
			t.Errorf("%s = %q, %v, want %q", name, got, err, content)
		}
	}
}

// declineOnce answers no to the first overwrite prompt and reports any later
// prompt, accepting it the way a user changing their mind would.
func declineOnce(t *testing.T) {
	t.Helper()
	originalInput := receiveOverwriteInput
	asked := false
	receiveOverwriteInput = func(context.Context, string) (string, error) {
		if asked {
			t.Error("declined file was prompted again")
			return "y", nil
		}
		asked = true
		return "n", nil
	}
	t.Cleanup(func() { receiveOverwriteInput = originalInput })
}

func TestDeclinedArchiveSurvivesReconnect(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "keep.zip", map[string]string{"mine.txt": "mine"})
	declineOnce(t)

	offered := FileInfo{Name: "keep.zip", FolderRemote: ".", Size: 99999, TempFile: true}
	client := overwriteTestClient(t, offered, Options{
		HashAlgorithm: defaultHashAlgorithm,
		NoPrompt:      true,
	})
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	// a reconnect resets the lifecycle and the sender offers the file list again
	client.resetLifecycle()
	if _, err := client.processSenderInfo(SenderInfo{FilesToTransfer: []FileInfo{offered}}); err != nil {
		t.Fatal(err)
	}
	checkArchivePreserved(t, client)
}

func renameTestClient(t *testing.T, algorithm string) *Client {
	t.Helper()
	client := overwriteTestClient(t, FileInfo{}, Options{
		HashAlgorithm: algorithm, NoPrompt: true, Rename: true, Curve: "p256",
	})
	client.pakePassphrase = "passphrase"
	return client
}

// disconnect ends the attempt the way a dropped connection does.
func disconnect(t *testing.T, client *Client) {
	t.Helper()
	if err := client.finishTransferAttempt(new(transferAttemptState)); err != nil {
		t.Fatal(err)
	}
	client.CurrentFile = nil
	client.conn = []*comm.Comm{discardingPeer(t)}
}

// offerAgain hands the client the file list the way a sender does, first (attempt 0)
// or after a reconnect.
func offerAgain(t *testing.T, client *Client, attempt int, offered ...FileInfo) {
	t.Helper()
	if attempt == 0 {
		client.resetLifecycle()
	} else {
		disconnect(t, client)
		if err := client.resetForReconnectAttempt(attempt); err != nil {
			t.Fatal(err)
		}
	}
	client.peerProgressiveHash = client.Options.HashAlgorithm == progressiveHashAlgorithm
	if _, err := client.processSenderInfo(SenderInfo{
		FilesToTransfer: offered, HashAlgorithm: client.Options.HashAlgorithm, NextReconnectRoom: "next-room",
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
}

func TestRenamedFileKeepsItsNameAfterReconnect(t *testing.T) {
	t.Chdir(t.TempDir())
	const original = "the user's own video file"
	if err := os.WriteFile("video.mkv", []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	offered := FileInfo{Name: "video.mkv", FolderRemote: ".", Size: 4096, Mode: 0o644}
	client := renameTestClient(t, defaultHashAlgorithm)
	for attempt := range 3 {
		offerAgain(t, client, attempt, offered)
		if contents, err := os.ReadFile("video.mkv"); err != nil || string(contents) != original {
			t.Fatalf("attempt %d: existing video.mkv changed: %d bytes, err %v", attempt, len(contents), err)
		}
		if got := client.FilesToTransfer[0].Name; got != "video (1).mkv" {
			t.Fatalf("attempt %d: receiving %q, want %q", attempt, got, "video (1).mkv")
		}
	}
}

func TestRenameKeepsLeadingDotInName(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{".bashrc", ".bashrc (1)"},
		{".config.json", ".config (1).json"},
		{"video.mkv", "video (1).mkv"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile(tc.name, []byte("the user's own file"), 0o644); err != nil {
				t.Fatal(err)
			}
			offered := FileInfo{Name: tc.name, FolderRemote: ".", Size: 4096, Mode: 0o644}
			client := renameTestClient(t, defaultHashAlgorithm)
			for attempt := range 2 {
				offerAgain(t, client, attempt, offered)
				if got := client.FilesToTransfer[0].Name; got != tc.want {
					t.Fatalf("attempt %d: receiving %q, want %q", attempt, got, tc.want)
				}
			}
		})
	}
}

func TestFreshRenameFileResumesAfterReconnect(t *testing.T) {
	t.Chdir(t.TempDir())
	offered := FileInfo{Name: "big.iso", FolderRemote: ".", Size: 4096, Mode: 0o644}
	client := renameTestClient(t, defaultHashAlgorithm)
	for attempt := range 2 {
		offerAgain(t, client, attempt, offered)
	}
	if got := client.FilesToTransfer[0].Name; got != "big.iso" {
		t.Fatalf("receiving %q after reconnect, want the partial big.iso", got)
	}
	if _, err := os.Stat("big (1).iso"); !os.IsNotExist(err) {
		t.Fatalf("partial file was renamed away after reconnect: %v", err)
	}
}

func TestRenameReconnectReorderedFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	one := FileInfo{Name: "one.mkv", FolderRemote: ".", Size: 4096, Mode: 0o644}
	two := one
	two.Name = "two.mkv"
	for _, file := range []FileInfo{one, two} {
		if err := os.WriteFile(file.Name, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	client := renameTestClient(t, defaultHashAlgorithm)
	offerAgain(t, client, 0, one, two)
	offerAgain(t, client, 1, two, one)
	for i, file := range []FileInfo{two, one} {
		if data, err := os.ReadFile(file.Name); err != nil || string(data) != "mine" {
			t.Fatalf("%s changed after reordering: %d bytes, err %v", file.Name, len(data), err)
		}
		if !client.FilesToTransfer[i].written {
			t.Fatalf("lost track of the partial file for %s", file.Name)
		}
	}
	if got := client.FilesToTransfer[0].Name; got != "two (1).mkv" {
		t.Fatalf("opened %q after reordering", got)
	}
	decision, err := client.preflightReceiveFile(1)
	if err != nil || !decision.requested || decision.fresh || client.FilesToTransfer[1].Name != "one (1).mkv" {
		t.Fatalf("failed to resume the moved partial file: %+v, %v", decision, err)
	}
}

func preparedFileMessage(t *testing.T, hash []byte) message.Message {
	t.Helper()
	payload, err := json.Marshal(filePrepared{Index: 0, Hash: hash})
	if err != nil {
		t.Fatal(err)
	}
	return message.Message{Type: message.TypeFilePrepared, Bytes: payload}
}

func TestRenameReconnectProgressiveHash(t *testing.T) {
	t.Chdir(t.TempDir())
	offered := FileInfo{Name: "video.mkv", FolderRemote: ".", Size: 4096, Mode: 0o644}
	if err := os.WriteFile(offered.Name, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := renameTestClient(t, progressiveHashAlgorithm)
	hash := []byte("incoming digest")
	prepared := preparedFileMessage(t, hash)
	// The first manifest has no digest. A retry can include it immediately
	// or deliver it later in another file-prepared message.
	for attempt := range 3 {
		file := offered
		if attempt == 1 {
			file.Prepared, file.Hash = true, hash
		}
		offerAgain(t, client, attempt, file)
		if !file.Prepared {
			if client.CurrentFile != nil {
				t.Fatal("opened a file before receiving its digest")
			}
			if err := client.processMessageFilePrepared(prepared); err != nil {
				t.Fatal(err)
			}
			if err := client.updateIfRecipientHasFileInfo(); err != nil {
				t.Fatal(err)
			}
		}
		if data, err := os.ReadFile(offered.Name); err != nil || string(data) != "mine" {
			t.Fatalf("attempt %d changed original: %d bytes, err %v", attempt, len(data), err)
		}
		if got := client.FilesToTransfer[0].Name; got != "video (1).mkv" {
			t.Fatalf("attempt %d receiving %q", attempt, got)
		}
	}
}

func TestRenameReconnectChangedDigest(t *testing.T) {
	t.Chdir(t.TempDir())
	file := FileInfo{Name: "video.mkv", FolderRemote: ".", Size: 4096, Mode: 0o644, Hash: []byte("first")}
	client := renameTestClient(t, defaultHashAlgorithm)
	offerAgain(t, client, 0, file)
	file.Hash = []byte("second")
	offerAgain(t, client, 1, file)
	if got := client.FilesToTransfer[0].Name; got != "video (1).mkv" {
		t.Fatalf("changed file inherited a previous write to %q", got)
	}
}

func TestRenameReconnectLateHashRejectsCollision(t *testing.T) {
	t.Chdir(t.TempDir())
	file := FileInfo{Name: "video.mkv", FolderRemote: ".", Size: 4096, Mode: 0o644, Prepared: true, Hash: []byte("digest")}
	if err := os.WriteFile(file.Name, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := renameTestClient(t, progressiveHashAlgorithm)
	offerAgain(t, client, 0, file)
	prepared := preparedFileMessage(t, file.Hash)
	file.Prepared, file.Hash = false, nil
	other := file
	other.Name = "VIDEO (1).MKV"
	offerAgain(t, client, 1, file, other)
	if err := client.processMessageFilePrepared(prepared); !errors.Is(err, receivefs.ErrPathCollision) {
		t.Fatalf("restored a conflicting destination: %v", err)
	}
}

// answerOverwrite replaces the terminal: it counts the overwrite questions and
// gives each the same answer. An empty answer is what a closed stdin gives.
func answerOverwrite(t *testing.T, answer string) *int {
	t.Helper()
	asked := 0
	originalInput := receiveOverwriteInput
	receiveOverwriteInput = func(context.Context, string) (string, error) {
		asked++
		if answer == "" {
			return "", io.EOF
		}
		return answer, nil
	}
	t.Cleanup(func() { receiveOverwriteInput = originalInput })
	return &asked
}

func TestReconnectResumesWithoutAsking(t *testing.T) {
	asked := answerOverwrite(t, "")
	err := runReconnectDropTest(t, 1, false, func(_, receiver *Client) {
		receiver.Options.Overwrite = false
	})
	if err != nil || *asked != 0 {
		t.Fatalf("receiver asked %d times about its own partial file, err %v", *asked, err)
	}
}

func TestHashMismatchFailsWithoutAsking(t *testing.T) {
	t.Chdir(t.TempDir())
	offered := FileInfo{Name: "data.db", FolderRemote: ".", Size: 4096, Mode: 0o644, Hash: []byte("offered!")}
	asked := answerOverwrite(t, "")
	client := overwriteTestClient(t, offered, Options{HashAlgorithm: defaultHashAlgorithm, NoPrompt: true})
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	// The whole file arrived, but its content doesn't match the offer.
	client.CurrentFileIsClosed = true
	if err := client.finishReceiveFile(client.CurrentFile); err != nil {
		t.Fatal(err)
	}
	client.updateLifecycle(func(state *transferLifecycle) { state.RecipientRequested = false })
	if err := client.updateIfRecipientHasFileInfo(); err == nil || *asked != 0 {
		t.Fatalf("mismatch was not reported: asked %d times, err %v", *asked, err)
	}
}

func TestOverwriteApprovalSurvivesReconnect(t *testing.T) {
	t.Chdir(t.TempDir())
	offered := FileInfo{Name: "big.iso", FolderRemote: ".", Size: 4096, Mode: 0o644}
	if err := os.WriteFile(offered.Name, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	asked := answerOverwrite(t, "y")
	client := overwriteTestClient(t, FileInfo{}, Options{HashAlgorithm: defaultHashAlgorithm, NoPrompt: true, Curve: "p256"})
	client.pakePassphrase, client.nextReconnectRoom = "passphrase", "next-room"
	client.FilesToTransfer = []FileInfo{offered}
	// A bundle of earlier files can be planned past this one: the user has
	// answered, but the connection drops before the file is opened.
	if decision, err := client.preflightReceiveFile(0); err != nil || !decision.requested {
		t.Fatalf("approved file was not requested: %+v, %v", decision, err)
	}
	for attempt := 1; attempt < 3; attempt++ {
		offerAgain(t, client, attempt, offered)
		if !client.lifecycleSnapshot().RecipientRequested || client.FilesToTransfer[0].declined {
			t.Fatalf("attempt %d: approved file was not requested", attempt)
		}
		if attempt == 2 {
			writeReceiveChunk(t, client, 0)
		}
	}
	if *asked != 1 {
		t.Fatalf("asked %d times, want once", *asked)
	}
}

// replaceFile puts another file of the same size and modification time in the
// place of name, so only its identity tells the two apart.
func replaceFile(t *testing.T, name string) (contents string) {
	t.Helper()
	old, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	contents = strings.Repeat("u", int(old.Size()))
	if err = os.WriteFile("new", []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes("new", old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename("new", name); err != nil {
		t.Fatal(err)
	}
	return contents
}

func editFile(t *testing.T, name string) (contents string) {
	t.Helper()
	old, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	contents = strings.Repeat("e", int(old.Size()))
	if err = os.WriteFile(name, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	later := old.ModTime().Add(time.Minute)
	if err = os.Chtimes(name, later, later); err != nil {
		t.Fatal(err)
	}
	return contents
}

func TestReplacedPartialFileIsKeptAfterReconnect(t *testing.T) {
	offered := FileInfo{Name: "big.iso", FolderRemote: ".", Size: 4096, Mode: 0o644}
	for name, tc := range map[string]struct {
		change    func(*testing.T, string) string
		hanging   bool // croc hasn't noticed the disconnect yet
		rename    bool
		drops     int // attempts that end before the file is checked again
		wantAsked int
		wantName  string
	}{
		"replaced":               {replaceFile, false, false, 0, 1, "big.iso"},
		"edited":                 {editFile, false, false, 0, 1, "big.iso"},
		"replaced while hanging": {replaceFile, true, false, 0, 1, "big.iso"},
		"edited while hanging":   {editFile, true, false, 0, 1, "big.iso"},
		"replaced, second drop":  {replaceFile, false, false, 1, 1, "big.iso"},
		"edited, second drop":    {editFile, false, false, 1, 1, "big.iso"},
		"replaced with --rename": {replaceFile, false, true, 0, 0, "big (1).iso"},
		"edited with --rename":   {editFile, false, true, 0, 0, "big (1).iso"},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "replaced while hanging" && runtime.GOOS == "windows" {
				t.Skip("Windows does not replace an open file")
			}
			t.Chdir(t.TempDir())
			asked := answerOverwrite(t, "n")
			client := renameTestClient(t, defaultHashAlgorithm)
			client.Options.Rename = tc.rename
			offerAgain(t, client, 0, offered)
			if !tc.hanging {
				disconnect(t, client)
			}
			contents := tc.change(t, offered.Name)
			if tc.hanging {
				disconnect(t, client)
			}
			for attempt := range tc.drops {
				if err := client.resetForReconnectAttempt(attempt + 1); err != nil {
					t.Fatal(err)
				}
				info := SenderInfo{FilesToTransfer: []FileInfo{offered}, HashAlgorithm: defaultHashAlgorithm, NextReconnectRoom: "next-room"}
				if _, err := client.processSenderInfo(info); err != nil {
					t.Fatal(err)
				}
				disconnect(t, client)
			}
			offerAgain(t, client, tc.drops+1, offered)
			if got, err := os.ReadFile(offered.Name); err != nil || string(got) != contents {
				t.Fatalf("the user's new file was overwritten: %d bytes, err %v", len(got), err)
			}
			if got := client.FilesToTransfer[0].Name; got != tc.wantName || *asked != tc.wantAsked {
				t.Fatalf("receiving %q, asked %d times, want %q and %d", got, *asked, tc.wantName, tc.wantAsked)
			}
		})
	}
}

func TestReconnectPreservesImmediateResize(t *testing.T) {
	t.Chdir(t.TempDir())
	client := renameTestClient(t, defaultHashAlgorithm)
	client.Options.Rename = false
	asked := answerOverwrite(t, "n")
	file := FileInfo{Name: "data", FolderRemote: ".", Size: 4096, Mode: 0644}
	offerAgain(t, client, 0, file)
	if err := os.WriteFile(file.Name, make([]byte, 8192), 0644); err != nil {
		t.Fatal(err)
	}
	offerAgain(t, client, 1, file)
	info, err := os.Stat(file.Name)
	if err != nil {
		t.Fatal(err)
	}
	if *asked != 1 || info.Size() != 8192 {
		t.Fatalf("prompts = %d, size = %d", *asked, info.Size())
	}
}

func writeReceiveChunk(t *testing.T, client *Client, position int64) {
	t.Helper()
	if _, err := client.receiveWrites.WriteAt([]byte("from the sender"), position); err != nil {
		t.Fatal(err)
	}
}

// The edits keep their real modification times, right after croc's last write.
func TestReconnectPreservesImmediateEdit(t *testing.T) {
	file := FileInfo{Name: "data", FolderRemote: ".", Size: 4096, Mode: 0o644}
	for name, tc := range map[string]struct {
		size      int
		rename    bool
		recovered bool // the connection delivers one more chunk before it drops
	}{
		"same size":                  {4096, false, false},
		"same size with --rename":    {4096, true, false},
		"same size, then a chunk":    {4096, false, true},
		"larger":                     {8192, false, false},
		"larger with --rename":       {8192, true, false},
		"smaller":                    {100, false, false},
		"smaller, then a chunk":      {100, false, true},
		"same size, chunk, --rename": {4096, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			client := renameTestClient(t, defaultHashAlgorithm)
			client.Options.Rename = tc.rename
			asked := answerOverwrite(t, "n")
			offerAgain(t, client, 0, file)
			writeReceiveChunk(t, client, 0)
			if err := os.WriteFile(file.Name, []byte(strings.Repeat("e", tc.size)), 0o644); err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(file.Name)
			if err != nil {
				t.Fatal(err)
			}
			if tc.recovered {
				if n, err := client.receiveWrites.WriteAt([]byte("from the sender"), 2048); n != 0 || err == nil {
					t.Fatalf("write after the edit wrote %d bytes, err %v", n, err)
				}
			}
			offerAgain(t, client, 1, file)
			got, err := os.ReadFile(file.Name)
			if err != nil || string(got) != string(want) {
				t.Fatalf("the edit was lost: %d bytes, err %v", len(got), err)
			}
			wantName, wantAsked := "data", 1
			if tc.rename {
				wantName, wantAsked = "data (1)", 0
			}
			if name := client.FilesToTransfer[0].Name; name != wantName || *asked != wantAsked {
				t.Fatalf("receiving %q, asked %d times, want %q and %d", name, *asked, wantName, wantAsked)
			}
		})
	}
}

func TestReconnectPreservesEditWithUnchangedTimestamp(t *testing.T) {
	const chunkSize = 32768
	for _, test := range []struct {
		name                    string
		recover, rename, stdout bool
	}{
		{name: "disconnect"},
		{name: "next chunk", recover: true},
		{name: "next chunk with --rename", recover: true, rename: true},
		{name: "disconnect with --stdout", stdout: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			file := FileInfo{Name: "data", FolderRemote: ".", Size: 2 * chunkSize, Mode: 0o644}
			client := renameTestClient(t, defaultHashAlgorithm)
			client.Options.Rename = test.rename
			client.Options.Stdout = test.stdout
			asked := answerOverwrite(t, "n")
			offerAgain(t, client, 0, file)
			if _, err := client.receiveWrites.WriteAt([]byte("from the sender"), 0); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(file.Name)
			if err != nil {
				t.Fatal(err)
			}
			editor, err := os.OpenFile(file.Name, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, writeErr := editor.WriteAt([]byte("the user's edit"), chunkSize)
			if err := errors.Join(writeErr, editor.Close()); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(file.Name, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			edited, err := os.Stat(file.Name)
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(info, edited) || !sameVersion(info, edited) {
				t.Fatal("the in-place edit changed the file identity, size, or modification time")
			}
			want, err := os.ReadFile(file.Name)
			if err != nil {
				t.Fatal(err)
			}
			var chunkErr, laterErr error
			if test.recover {
				_, chunkErr = client.receiveWrites.WriteAt(make([]byte, chunkSize), chunkSize)
				_, laterErr = client.receiveWrites.WriteAt([]byte("another chunk"), 0)
			}
			if test.stdout {
				disconnect(t, client)
				if err := client.cleanupStdoutFiles(); err != nil {
					t.Fatal(err)
				}
			} else {
				offerAgain(t, client, 1, file)
			}
			got, err := os.ReadFile(file.Name)
			if err != nil || string(got) != string(want) {
				t.Fatalf("the edit was lost: %d bytes, err %v, chunk errors %v and %v", len(got), err, chunkErr, laterErr)
			}
			if test.recover && (chunkErr == nil || laterErr == nil) {
				t.Fatalf("writes after the edit returned %v and %v", chunkErr, laterErr)
			}
			if test.stdout {
				return
			}
			wantName, wantAsked := file.Name, 1
			if test.rename {
				wantName, wantAsked = "data (1)", 0
			}
			if got := client.FilesToTransfer[0].Name; got != wantName || *asked != wantAsked {
				t.Fatalf("receiving %q, asked %d times, want %q and %d", got, *asked, wantName, wantAsked)
			}
		})
	}
}

func TestReconnectStopsWritingAfterEditOutsideNextChunk(t *testing.T) {
	file := FileInfo{Name: "data", FolderRemote: ".", Size: 2 * receiveBlockSize, Mode: 0o644}
	for _, test := range []struct {
		name   string
		offset int64
	}{
		{name: "first chunk edited", offset: 0},
		{name: "data appended", offset: file.Size},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			client := renameTestClient(t, defaultHashAlgorithm)
			client.Options.Rename = false
			asked := answerOverwrite(t, "n")
			offerAgain(t, client, 0, file)
			writeReceiveChunk(t, client, 0)
			info, err := os.Stat(file.Name)
			if err != nil {
				t.Fatal(err)
			}
			editor, err := os.OpenFile(file.Name, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, writeErr := editor.WriteAt([]byte("the user's edit"), test.offset)
			if err := errors.Join(writeErr, editor.Close()); err != nil {
				t.Fatal(err)
			}
			changed := info.ModTime().Add(time.Hour)
			if err := os.Chtimes(file.Name, changed, changed); err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(file.Name)
			if err != nil {
				t.Fatal(err)
			}
			chunk := []byte(strings.Repeat("s", receiveBlockSize))
			if n, err := client.receiveWrites.WriteAt(chunk, receiveBlockSize); n != 0 || !errors.Is(err, errReceiveDestinationChanged) {
				t.Errorf("the next chunk wrote %d bytes, err %v", n, err)
			}
			offerAgain(t, client, 1, file)
			if got, err := os.ReadFile(file.Name); err != nil || string(got) != string(want) {
				t.Fatalf("the file changed after the edit: %d bytes, err %v", len(got), err)
			}
			if *asked != 1 || !client.FilesToTransfer[0].declined {
				t.Fatalf("asked %d times, declined %v", *asked, client.FilesToTransfer[0].declined)
			}
		})
	}
}

func TestReconnectResumesUntouchedFileWithoutAsking(t *testing.T) {
	t.Chdir(t.TempDir())
	file := FileInfo{Name: "data", FolderRemote: ".", Size: 2*receiveBlockSize + 16, Mode: 0o644}
	client := renameTestClient(t, defaultHashAlgorithm)
	client.Options.Rename = false
	asked := answerOverwrite(t, "")
	for attempt := range 4 {
		offerAgain(t, client, attempt, file)
		if *asked != 0 || !client.lifecycleSnapshot().RecipientRequested {
			t.Fatalf("attempt %d: partial file was not resumed, asked %d times", attempt, *asked)
		}
		switch attempt {
		case 0: // receive the partial final block first
			writeReceiveChunk(t, client, 2*receiveBlockSize)
		case 1: // write across a block boundary, then towards the start
			writeReceiveChunk(t, client, receiveBlockSize-4)
			writeReceiveChunk(t, client, 0)
		} // and drops without any data
	}
}

func TestReplacedFileAfterApprovalIsAskedAbout(t *testing.T) {
	t.Chdir(t.TempDir())
	offered := FileInfo{Name: "big.iso", FolderRemote: ".", Size: 4096, Mode: 0o644}
	if err := os.WriteFile(offered.Name, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	asked := answerOverwrite(t, "y")
	client := renameTestClient(t, defaultHashAlgorithm)
	client.Options.Rename = false
	client.nextReconnectRoom = "next-room"
	client.FilesToTransfer = []FileInfo{offered}
	if _, err := client.preflightReceiveFile(0); err != nil || *asked != 1 {
		t.Fatalf("asked %d times, err %v", *asked, err)
	}
	contents := replaceFile(t, offered.Name)
	askedAgain := answerOverwrite(t, "n")
	offerAgain(t, client, 1, offered)
	if got, err := os.ReadFile(offered.Name); err != nil || string(got) != contents || *askedAgain != 1 {
		t.Fatalf("approval was used for another file: asked again %d times, %d bytes, err %v", *askedAgain, len(got), err)
	}
}

func TestSecondDropBeforeOpenStillResumes(t *testing.T) {
	t.Chdir(t.TempDir())
	offered := FileInfo{Name: "big.iso", FolderRemote: ".", Size: 4096, Mode: 0o644}
	asked := answerOverwrite(t, "")
	client := renameTestClient(t, defaultHashAlgorithm)
	client.Options.Rename = false
	offerAgain(t, client, 0, offered)
	disconnect(t, client)
	// The second attempt ends before the sender offers its files.
	if err := client.resetForReconnectAttempt(1); err != nil {
		t.Fatal(err)
	}
	client.nextReconnectRoom = "next-room"
	offerAgain(t, client, 2, offered)
	if *asked != 0 || !client.lifecycleSnapshot().RecipientRequested || client.CurrentFileIsClosed {
		t.Fatalf("partial file was not resumed, asked %d times", *asked)
	}
}

func TestCompletedFileChangedLaterStillAsks(t *testing.T) {
	t.Chdir(t.TempDir())
	offered := FileInfo{Name: "sheet.csv", FolderRemote: ".", Size: 4096, Mode: 0o644}
	const edited = "edited while the other files arrive"
	if err := os.WriteFile(offered.Name, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	asked := answerOverwrite(t, "n")
	client := overwriteTestClient(t, offered, Options{HashAlgorithm: defaultHashAlgorithm, NoPrompt: true, Curve: "p256"})
	client.pakePassphrase, client.nextReconnectRoom = "passphrase", "next-room"
	client.FilesToTransfer[0].written = true
	client.FilesHasFinished[0] = struct{}{}
	offerAgain(t, client, 1, offered)
	if data, err := os.ReadFile(offered.Name); err != nil || string(data) != edited || *asked != 1 {
		t.Fatalf("completed file: asked %d times, now %d bytes, err %v", *asked, len(data), err)
	}
}

func TestDeclinedFileIsNotPromptedAgain(t *testing.T) {
	t.Chdir(t.TempDir())
	writeTestZip(t, "keep.zip", map[string]string{"mine.txt": "mine"})
	declineOnce(t)

	client := overwriteTestClient(t, FileInfo{Name: "keep.zip", FolderRemote: ".", Size: 99999, TempFile: true, Prepared: true}, Options{
		HashAlgorithm: progressiveHashAlgorithm,
		NoPrompt:      true,
	})
	client.peerProgressiveHash = true
	client.FilesToTransfer = append(client.FilesToTransfer, FileInfo{Name: "next.bin", FolderRemote: ".", Size: 5})
	// the second file is not prepared yet, so this pass stops after the prompt
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	client.FilesToTransfer[1].Prepared = true
	if err := client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	if client.FilesToTransferCurrentNum != 1 {
		t.Fatalf("receiving file %d, want the file after the declined one", client.FilesToTransferCurrentNum)
	}
}

func writeTestSymlinkZip(t *testing.T, name, link, target string) {
	t.Helper()
	file, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	writer := zip.NewWriter(file)
	header := &zip.FileHeader{Name: link, Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0o777)
	entry, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(entry, target); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
}
