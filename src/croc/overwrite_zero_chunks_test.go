package croc

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/utils"
)

// An existing file of the same size may contain zero chunks without being an
// incomplete download. Requesting only those chunks can never fix its hash.
func TestOverwriteFileWithZeroChunksRequestsWholeFile(t *testing.T) {
	const chunk = models.TCP_BUFFER_SIZE / 2
	t.Chdir(t.TempDir())
	content := func(first byte) []byte {
		return slices.Concat(bytes.Repeat([]byte{first}, chunk), make([]byte, chunk), bytes.Repeat([]byte("z"), chunk))
	}
	if err := os.WriteFile("new", content('n'), 0o600); err != nil {
		t.Fatal(err)
	}
	hash, err := utils.HashFile("new", defaultHashAlgorithm)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile("disk.img", content('o'), 0o600); err != nil {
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
