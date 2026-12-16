package receivefs

import (
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDarwinPublicationFallback(t *testing.T) {
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	const staged, destination = "nested/.file.part", "nested/file"
	if err = root.WriteFileAtomic(staged, []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	ioErr := &os.LinkError{Op: "linkat", Err: syscall.EIO}
	if err = root.publishAfterLinkError(staged, destination, ioErr); err != ioErr {
		t.Fatalf("unexpected fallback for I/O error: %v", err)
	}
	unsupported := &os.LinkError{Op: "linkat", Err: syscall.ENOTSUP}
	if err = root.publishAfterLinkError(staged, "file", unsupported); err != unsupported {
		t.Fatalf("unexpected cross-directory fallback: %v", err)
	}
	if err = root.publishAfterLinkError(staged, destination, unsupported); err != nil {
		t.Fatal(err)
	}
	if got, err := root.root.ReadFile(destination); err != nil || string(got) != "verified" {
		t.Fatalf("published contents = %q, %v", got, err)
	}
}

// Exercise the exFAT path even on hosts where exclusive renames succeed.
func TestPublishByCopy(t *testing.T) {
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err = dir.WriteFile("part", []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	modified := time.Unix(1700000000, 0)
	if err = dir.Chtimes("part", modified, modified); err != nil {
		t.Fatal(err)
	}
	if err = dir.WriteFile("existing", []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = publishByCopy(dir, "part", "existing"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("late conflict = %v", err)
	}
	if got, err := dir.ReadFile("existing"); err != nil || string(got) != "keep" {
		t.Fatalf("late destination = %q, %v", got, err)
	}
	// A short read must leave the destination available for a retry.
	staged, err := dir.Stat("part")
	if err != nil {
		t.Fatal(err)
	}
	if err = copyExclusive(dir, "fresh", strings.NewReader("short"), staged); !errors.Is(err, io.EOF) {
		t.Fatalf("short copy = %v", err)
	}
	if err = publishByCopy(dir, "part", "fresh"); err != nil {
		t.Fatal(err)
	}
	if got, err := dir.ReadFile("fresh"); err != nil || string(got) != "verified" {
		t.Fatalf("published contents = %q, %v", got, err)
	}
	info, err := dir.Stat("fresh")
	if err != nil || !info.ModTime().Equal(modified) {
		t.Fatalf("published metadata = %v, %v", info, err)
	}
	if _, err = dir.Lstat("part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging name retained: %v", err)
	}
}
