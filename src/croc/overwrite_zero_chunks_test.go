package croc

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/utils"
)

// An existing file of the same size may contain zero chunks without being an
// incomplete download. Requesting only those chunks can never fix its hash.
func TestOverwriteFileWithZeroChunksRequestsWholeFile(t *testing.T) {
	const chunk = models.TCP_BUFFER_SIZE / 2
	t.Chdir(t.TempDir())
	if err := os.WriteFile("new", zeroChunkContent('n'), 0o600); err != nil {
		t.Fatal(err)
	}
	hash, err := utils.HashFile("new", defaultHashAlgorithm)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile("disk.img", zeroChunkContent('o'), 0o600); err != nil {
		t.Fatal(err)
	}
	file := FileInfo{Name: "disk.img", FolderRemote: ".", Size: 3 * chunk, Mode: 0o600, Hash: hash}
	client := overwriteTestClient(t, file, Options{HashAlgorithm: defaultHashAlgorithm, Overwrite: true, NoPrompt: true, Curve: "p256"})
	client.pakePassphrase = "passphrase"
	offerAgain(t, client, 0, file)

	// The first request resumes: it asks for the zero chunk only.
	zeroChunk := []int64{chunk, chunk, 1}
	if !slices.Equal(client.CurrentFileChunkRanges, zeroChunk) {
		t.Fatalf("first request: chunk ranges = %v, want %v", client.CurrentFileChunkRanges, zeroChunk)
	}

	// The zero chunk arrived, but the hash is still wrong.
	if err = client.CurrentFile.Close(); err != nil {
		t.Fatal(err)
	}
	client.updateLifecycle(func(state *transferLifecycle) { state.RecipientRequested = false })
	if err = client.updateIfRecipientHasFileInfo(); err != nil {
		t.Fatal(err)
	}
	if len(client.CurrentFileChunkRanges) != 0 {
		t.Fatalf("second request: chunk ranges = %v, want the whole file", client.CurrentFileChunkRanges)
	}

	// A full copy that still fails verification must not loop forever.
	if err = client.CurrentFile.Close(); err != nil {
		t.Fatal(err)
	}
	client.updateLifecycle(func(state *transferLifecycle) { state.RecipientRequested = false })
	if err = client.updateIfRecipientHasFileInfo(); err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("after full retry: got %v, want hash mismatch", err)
	}

	// After a reconnect the sender offers the file again and it resumes.
	offerAgain(t, client, 1, file)
	if !slices.Equal(client.CurrentFileChunkRanges, zeroChunk) {
		t.Fatalf("after reconnect: chunk ranges = %v, want %v", client.CurrentFileChunkRanges, zeroChunk)
	}
	// --stdout prints the file after the first request, so it cannot be partial.
	client.Options.Stdout = true
	offerAgain(t, client, 2, file)
	if len(client.CurrentFileChunkRanges) != 0 {
		t.Fatalf("--stdout: chunk ranges = %v, want the whole file", client.CurrentFileChunkRanges)
	}
}

func zeroChunkContent(first byte) []byte {
	const chunk = models.TCP_BUFFER_SIZE / 2
	return slices.Concat(bytes.Repeat([]byte{first}, chunk), make([]byte, chunk), bytes.Repeat([]byte("z"), chunk))
}

func TestOverwriteZeroChunkRetryCountsOnce(t *testing.T) {
	t.Chdir(t.TempDir())
	dst := t.TempDir()
	want := zeroChunkContent('n')
	if err := os.WriteFile("disk.img", want, 0o600); err != nil {
		t.Fatal(err)
	}
	received := filepath.Join(dst, "disk.img")
	if err := os.WriteFile(received, zeroChunkContent('o'), 0o600); err != nil {
		t.Fatal(err)
	}
	sender, receiver := transferWithAlternateRoute(t, "disk.img", dst, true)
	got, err := os.ReadFile(received)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("incorrect contents after retry (read error %v)", err)
	}
	if receiver.numberOfTransferredFiles != 1 || receiver.finishedNum != 1 || sender.finishedNum != 1 {
		t.Fatalf("transferred %d, receiver progress %d, sender progress %d, want one each",
			receiver.numberOfTransferredFiles, receiver.finishedNum, sender.finishedNum)
	}
}
