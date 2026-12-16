package receivefs

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

func (r *Root) publishAfterLinkError(staged, destination string, linkErr error) error {
	parent := filepath.Dir(staged)
	if !publicationUnsupported(linkErr) || parent != filepath.Dir(destination) {
		return linkErr
	}

	// Pin the common parent through os.Root for both the rename and the copy.
	dir, err := r.root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	handle, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer handle.Close()
	fd := int(handle.Fd())
	from, to := filepath.Base(staged), filepath.Base(destination)
	err = unix.RenameatxNp(fd, from, fd, to, unix.RENAME_EXCL)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) {
		return publishByCopy(dir, from, to)
	}
	if err != nil {
		return &os.LinkError{Op: "renameatx_np", Old: staged, New: destination, Err: err}
	}
	return nil
}

// macOS exFAT supports neither hard links nor exclusive renames. The copy is
// visible while in progress, but O_EXCL still protects a late destination.
// Keep the verified staging file until the copy has been synced and closed.
func publishByCopy(dir *os.Root, staged, destination string) error {
	src, err := dir.Open(staged)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if err = copyExclusive(dir, destination, src, info); err != nil {
		return err
	}
	return dir.Remove(staged)
}

func copyExclusive(dir *os.Root, destination string, src io.Reader, info os.FileInfo) error {
	dst, err := dir.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.CopyN(dst, src, info.Size())
	if err == nil {
		modified := info.ModTime()
		err = unix.Futimes(int(dst.Fd()), []unix.Timeval{
			unix.NsecToTimeval(time.Now().UnixNano()),
			{Sec: modified.Unix(), Usec: int32(modified.Nanosecond() / 1000)},
		})
	}
	if err == nil {
		err = dst.Sync()
	}
	// Compare after writing but before closing. On exFAT the file ID
	// can change when space is allocated or pending writes are flushed.
	created, statErr := dst.Stat()
	current, lookupErr := dir.Lstat(destination)
	err = errors.Join(err, statErr, lookupErr, dst.Close())
	if statErr != nil || lookupErr != nil {
		return err
	}
	if !os.SameFile(created, current) {
		return errors.Join(err, &os.PathError{Op: "publish", Path: destination, Err: os.ErrExist})
	}
	if err != nil {
		return errors.Join(err, dir.Remove(destination))
	}
	return nil
}
