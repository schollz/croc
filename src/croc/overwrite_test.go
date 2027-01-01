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
	"strings"
	"sync"
	"testing"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/message"
	"github.com/schollz/croc/v11/src/receivefs"
)

func overwriteTestClient(t *testing.T, file FileInfo, options Options) *Client {
	t.Helper()
	local, remote := net.Pipe()
	go func() {
		_, _ = io.Copy(io.Discard, remote)
	}()
	t.Cleanup(func() {
		_ = local.Close()
		_ = remote.Close()
	})
	client := &Client{
		Options:               options,
		FilesToTransfer:       []FileInfo{file},
		FilesHasFinished:      make(map[int]struct{}),
		TotalNumberOfContents: 1,
		conn:                  []*comm.Comm{comm.New(local)},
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

// offerAgain hands the client the file list the way a sender does, first (attempt 0)
// or after a reconnect.
func offerAgain(t *testing.T, client *Client, attempt int, offered ...FileInfo) {
	t.Helper()
	if attempt == 0 {
		client.resetLifecycle()
	} else {
		if client.CurrentFile != nil {
			_ = client.CurrentFile.Close()
			client.CurrentFile = nil
		}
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
