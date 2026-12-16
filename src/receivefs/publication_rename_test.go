//go:build linux || windows

package receivefs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestPublishAfterLinkDenied(t *testing.T) {
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	staged := filepath.Join("nested", ".file.part")
	destination := filepath.Join("nested", "filé")
	if err = root.WriteFileAtomic(staged, []byte("verified"), 0o600); err != nil {
		t.Fatal(err)
	}
	ioErr := &os.LinkError{Op: "linkat", Err: syscall.EIO}
	if err = root.publishAfterLinkError(staged, destination, ioErr); err != ioErr {
		t.Fatalf("unexpected fallback for I/O error: %v", err)
	}

	denied := &os.LinkError{Op: "linkat", Err: syscall.EPERM}
	if runtime.GOOS == "windows" {
		denied.Err = syscall.Errno(1) // ERROR_INVALID_FUNCTION on exFAT
	}
	if err = root.publishAfterLinkError(staged, "file", denied); err != denied {
		t.Fatalf("unexpected cross-directory fallback: %v", err)
	}
	if err = root.WriteFileAtomic(destination, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = root.publishAfterLinkError(staged, destination, denied); !errors.Is(err, os.ErrExist) {
		t.Fatalf("late conflict = %v", err)
	}
	if got, err := root.root.ReadFile(destination); err != nil || string(got) != "existing" {
		t.Fatalf("late destination = %q, %v", got, err)
	}
	if err = root.Remove(destination); err != nil {
		t.Fatal(err)
	}
	if err = root.publishAfterLinkError(staged, destination, denied); err != nil {
		t.Fatal(err)
	}
	if got, err := root.root.ReadFile(destination); err != nil || string(got) != "verified" {
		t.Fatalf("published contents = %q, %v", got, err)
	}
	if _, err = root.Lstat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging name retained: %v", err)
	}
}
