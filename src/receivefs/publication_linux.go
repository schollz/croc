package receivefs

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Stored transfers stage beside the destination. Filesystems such as exFAT
// reject hard links but support an atomic rename without replacement.
func (r *Root) publishAfterLinkError(staged, destination string, linkErr error) error {
	parent := filepath.Dir(staged)
	if !publicationUnsupported(linkErr) || parent != filepath.Dir(destination) {
		return linkErr
	}

	// Resolve the parent through os.Root and pass only basenames to renameat2.
	dir, err := r.root.OpenFile(parent, unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	fd := int(dir.Fd())
	if err = unix.Renameat2(fd, filepath.Base(staged), fd, filepath.Base(destination), unix.RENAME_NOREPLACE); err != nil {
		return &os.LinkError{Op: "renameat2", Old: staged, New: destination, Err: err}
	}
	return nil
}
