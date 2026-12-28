package croc

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/schollz/croc/v11/src/models"
)

// A new file gets the sender's mode before its data arrives. The partial copy
// of a read-only file, such as a git pack, is read-only when it is offered again.
func TestReadOnlyFileResumesAfterReconnect(t *testing.T) {
	const chunk = models.TCP_BUFFER_SIZE / 2
	t.Chdir(t.TempDir())
	offered := FileInfo{Name: "objects.pack", FolderRemote: ".", Size: 2 * chunk, Mode: 0o444}
	client := overwriteTestClient(t, offered, Options{HashAlgorithm: defaultHashAlgorithm, NoPrompt: true, Overwrite: true, Curve: "p256"})
	client.pakePassphrase = "passphrase"
	offerAgain(t, client, 0, offered)
	want := bytes.Repeat([]byte("p"), 2*chunk)
	if _, err := client.CurrentFile.WriteAt(want[:chunk], 0); err != nil {
		t.Fatal(err)
	}

	offerAgain(t, client, 1, offered)
	if missing := []int64{chunk, chunk, 1}; !slices.Equal(client.CurrentFileChunkRanges, missing) {
		t.Fatalf("after reconnect: chunk ranges = %v, want %v", client.CurrentFileChunkRanges, missing)
	}
	if _, err := client.CurrentFile.WriteAt(want[chunk:], chunk); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(offered.Name); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("resumed file has the wrong contents (read error %v)", err)
	}
	requireReadOnly(t, offered.Name)
}

func TestOverwriteReadOnlyFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    int64
		decline bool
		stdout  bool // deletes the file after printing it, so a read-only one is refused
	}{
		{name: "with data", size: 4},
		{name: "empty"},
		{name: "decline", decline: true},
		{name: "stdout", size: 4, stdout: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.stdout && os.Geteuid() == 0 {
				t.Skip("requires enforced file permissions")
			}
			t.Chdir(t.TempDir())
			const old = "old notes"
			if err := os.WriteFile("notes.txt", []byte(old), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod("notes.txt", 0o444); err != nil {
				t.Fatal(err)
			}
			offered := FileInfo{Name: "notes.txt", FolderRemote: ".", Size: tc.size, Mode: 0o644}
			questions := questionLog{answer: func(Question) bool { return false }}
			client := overwriteTestClient(t, offered, Options{
				HashAlgorithm: defaultHashAlgorithm, Overwrite: !tc.decline,
				Stdout: tc.stdout, NoPrompt: true, Prompt: questions.prompt,
			})
			err := client.updateIfRecipientHasFileInfo()
			if tc.stdout {
				if !errors.Is(err, os.ErrPermission) {
					t.Fatalf("stdout: want permission error, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tc.decline && !slices.Equal(questions.of(QuestionOverwrite), []string{offered.Name}) {
				t.Fatal("expected a single overwrite prompt")
			}
			if tc.stdout || tc.decline {
				if data, err := os.ReadFile(offered.Name); err != nil || string(data) != old {
					t.Fatalf("existing file changed: %q, %v", data, err)
				}
			} else if info, err := os.Stat(offered.Name); err != nil || info.Size() != tc.size {
				t.Fatalf("file info = %+v, %v; want size %d", info, err, tc.size)
			}
			requireReadOnly(t, "notes.txt")
		})
	}
}

func requireReadOnly(t *testing.T, name string) {
	t.Helper()
	if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0o444 {
		t.Fatalf("%s is no longer read-only: %+v, %v", name, info, err)
	}
}
