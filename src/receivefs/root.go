package receivefs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"time"
)

// Root performs receive operations relative to one opened destination root.
// os.Root keeps operations contained even when path components are replaced
// concurrently.
type Root struct {
	root *os.Root
	name string
}

// OpenRoot opens an existing destination directory.
func OpenRoot(name string) (*Root, error) {
	absolute, err := filepath.Abs(name)
	if err != nil {
		return nil, fmt.Errorf("resolve receive root: %w", err)
	}
	opened, err := os.OpenRoot(absolute)
	if err != nil {
		return nil, fmt.Errorf("open receive root: %w", err)
	}
	return &Root{root: opened, name: absolute}, nil
}

func (r *Root) Close() error { return r.root.Close() }
func (r *Root) Name() string { return r.name }

func native(name string, allowRoot bool) (string, error) {
	clean, err := Normalize(name, allowRoot)
	if err != nil {
		return "", err
	}
	return filepath.FromSlash(clean), nil
}

func (r *Root) Open(name string) (*os.File, error) {
	clean, err := native(name, false)
	if err != nil {
		return nil, err
	}
	if err = r.RejectSymlinkPath(name); err != nil {
		return nil, err
	}
	return r.root.Open(clean)
}

// OpenFile opens a validated path while preserving os.OpenFile flag behavior.
func (r *Root) OpenFile(name string, flag int, perm fs.FileMode) (*os.File, error) {
	clean, err := native(name, false)
	if err != nil {
		return nil, err
	}
	if err = r.RejectSymlinkPath(name); err != nil {
		return nil, err
	}
	return r.root.OpenFile(clean, flag, perm.Perm())
}

// OpenDestination is OpenFile for a file the user agreed to receive: it also
// opens an existing read-only file, which keeps its mode. An interrupted
// transfer leaves such files, because a new file gets the sender's mode before
// its data arrives.
func (r *Root) OpenDestination(name string, flag int, perm fs.FileMode) (*os.File, error) {
	file, err := r.OpenFile(name, flag, perm)
	if !errors.Is(err, fs.ErrPermission) {
		return file, err
	}
	clean, cleanErr := native(name, false)
	if cleanErr != nil {
		return nil, cleanErr
	}
	info, statErr := r.root.Lstat(clean)
	if statErr != nil || !info.Mode().IsRegular() || info.Mode()&0o200 != 0 {
		return nil, err
	}
	mode := info.Mode().Perm()
	if r.root.Chmod(clean, mode|0o600) != nil {
		return nil, err
	}
	// The open file stays writable after its mode is back.
	defer r.root.Chmod(clean, mode)
	return r.OpenFile(name, flag, perm)
}

func (r *Root) Lstat(name string) (fs.FileInfo, error) {
	clean, err := native(name, true)
	if err != nil {
		return nil, err
	}
	return r.root.Lstat(clean)
}

// Readlink reads the link itself without following its target.
func (r *Root) Readlink(name string) (string, error) {
	clean, err := native(name, false)
	if err != nil {
		return "", err
	}
	if err = r.RejectSymlinkPath(path.Dir(name)); err != nil {
		return "", err
	}
	target, err := r.root.Readlink(clean)
	return filepath.ToSlash(target), err
}

func (r *Root) Stat(name string) (fs.FileInfo, error) {
	clean, err := native(name, true)
	if err != nil {
		return nil, err
	}
	return r.root.Stat(clean)
}

func (r *Root) MkdirAll(name string, perm fs.FileMode) error {
	clean, err := native(name, true)
	if err != nil {
		return err
	}
	if clean == "." {
		return nil
	}
	if err = r.RejectSymlinkPath(name); err != nil {
		return err
	}
	return r.root.MkdirAll(clean, perm.Perm())
}

func (r *Root) Remove(name string) error {
	clean, err := native(name, false)
	if err != nil {
		return err
	}
	return r.root.Remove(clean)
}

func (r *Root) RemoveAll(name string) error {
	clean, err := native(name, false)
	if err != nil {
		return err
	}
	return r.root.RemoveAll(clean)
}

func (r *Root) Rename(oldName, newName string) error {
	oldClean, err := native(oldName, false)
	if err != nil {
		return err
	}
	newClean, err := native(newName, false)
	if err != nil {
		return err
	}
	if err = r.RejectSymlinkPath(path.Dir(newName)); err != nil {
		return err
	}
	return r.root.Rename(oldClean, newClean)
}

// PublishNew publishes a staged regular file without replacing a destination
// that appeared after preflight. Both names remain scoped to the receive root.
func (r *Root) PublishNew(staged, destination string) error {
	oldClean, err := native(staged, false)
	if err != nil {
		return err
	}
	newClean, err := native(destination, false)
	if err != nil {
		return err
	}
	if err = r.RejectSymlinkPath(staged); err != nil {
		return err
	}
	if err = r.RejectSymlinkPath(destination); err != nil {
		return err
	}
	if err = r.root.Link(oldClean, newClean); err != nil {
		return r.publishAfterLinkError(oldClean, newClean, err)
	}
	return r.root.Remove(oldClean)
}

func (r *Root) Symlink(target, name string) error {
	cleanName, err := native(name, false)
	if err != nil {
		return err
	}
	slashName, err := Normalize(name, false)
	if err != nil {
		return err
	}
	cleanTarget, err := NormalizeSymlinkTarget(path.Dir(slashName), target)
	if err != nil {
		return fmt.Errorf("unsafe symlink target: %w", err)
	}
	if err = r.RejectSymlinkPath(path.Dir(slashName)); err != nil {
		return err
	}
	if err = r.root.Symlink(filepath.FromSlash(cleanTarget), cleanName); err != nil {
		hint := ""
		if runtime.GOOS == "windows" {
			hint = "; enable Windows Developer Mode or run with symlink privileges"
		}
		return fmt.Errorf("create symlink %q -> %q%s: %w", name, cleanTarget, hint, err)
	}
	return nil
}

func (r *Root) Chtimes(name string, atime, mtime time.Time) error {
	clean, err := native(name, false)
	if err != nil {
		return err
	}
	return r.root.Chtimes(clean, atime, mtime)
}

// RejectSymlinkPath preserves croc's refusal of existing symlink components.
// The subsequent os.Root operation supplies containment if a component changes
// after this inspection.
func (r *Root) RejectSymlinkPath(name string) error {
	clean, err := Normalize(name, true)
	if err != nil {
		return err
	}
	if clean == "." {
		return nil
	}
	current := ""
	for _, component := range splitPath(clean) {
		current = path.Join(current, component)
		info, statErr := r.root.Lstat(filepath.FromSlash(current))
		if errors.Is(statErr, fs.ErrNotExist) {
			return nil
		}
		if statErr != nil {
			return fmt.Errorf("inspect destination %q: %w", current, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to open symlink destination path component %q", current)
		}
	}
	return nil
}

func splitPath(name string) []string {
	if name == "." || name == "" {
		return nil
	}
	var parts []string
	for name != "." && name != "/" {
		parts = append([]string{path.Base(name)}, parts...)
		name = path.Dir(name)
	}
	return parts
}

// CreateTemp creates an exclusive random file below dir and returns its
// root-relative slash path.
func (r *Root) CreateTemp(dir, prefix string, perm fs.FileMode) (*os.File, string, error) {
	cleanDir, err := Normalize(dir, true)
	if err != nil {
		return nil, "", err
	}
	if err = r.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, "", err
	}
	for range 100 {
		var random [12]byte
		if _, err = rand.Read(random[:]); err != nil {
			return nil, "", fmt.Errorf("generate temporary filename: %w", err)
		}
		name := prefix + hex.EncodeToString(random[:])
		if cleanDir != "." {
			name = path.Join(cleanDir, name)
		}
		file, openErr := r.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(openErr, fs.ErrExist) {
			continue
		}
		if openErr != nil {
			return nil, "", openErr
		}
		return file, name, nil
	}
	return nil, "", errors.New("could not allocate a unique temporary file")
}

// CreateTempDir creates an exclusive private directory below dir and returns
// its root-relative slash path.
func (r *Root) CreateTempDir(dir, prefix string) (string, error) {
	cleanDir, err := Normalize(dir, true)
	if err != nil {
		return "", err
	}
	if err = r.MkdirAll(cleanDir, 0o700); err != nil {
		return "", err
	}
	for range 100 {
		var random [12]byte
		if _, err = rand.Read(random[:]); err != nil {
			return "", fmt.Errorf("generate temporary directory name: %w", err)
		}
		name := prefix + hex.EncodeToString(random[:])
		if cleanDir != "." {
			name = path.Join(cleanDir, name)
		}
		cleanName, cleanErr := native(name, false)
		if cleanErr != nil {
			return "", cleanErr
		}
		mkdirErr := r.root.Mkdir(cleanName, 0o700)
		if errors.Is(mkdirErr, fs.ErrExist) {
			continue
		}
		if mkdirErr != nil {
			return "", mkdirErr
		}
		return name, nil
	}
	return "", errors.New("could not allocate a unique temporary directory")
}

// WriteFileAtomic writes, syncs, and renames a private file over name.
func (r *Root) WriteFileAtomic(name string, data []byte, perm fs.FileMode) error {
	clean, err := Normalize(name, false)
	if err != nil {
		return err
	}
	dir := path.Dir(clean)
	temp, tempName, err := r.CreateTemp(dir, ".croc-write-", 0o600)
	if err != nil {
		return err
	}
	defer r.Remove(tempName)
	if _, err = temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Chmod(perm.Perm()); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	return r.Rename(tempName, clean)
}
