package croc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/receivefs"
)

// Manifest positions can change on reconnect. Match the normalized sender
// metadata, including the digest that may arrive after the initial offer.
type receiveIdentity struct {
	folder, name, hash, symlink string
	size                        int64
	mode                        os.FileMode
	modified                    time.Time
	temp                        bool
}

func (f FileInfo) receiveIdentity() receiveIdentity {
	return receiveIdentity{
		folder:   f.FolderRemote,
		name:     cmp.Or(f.offeredName, f.Name),
		hash:     string(f.Hash),
		symlink:  f.Symlink,
		size:     f.Size,
		mode:     f.Mode,
		modified: f.ModTime.UTC(),
		temp:     f.TempFile,
	}
}

func (f *FileInfo) renameDestination(name string) {
	f.offeredName = cmp.Or(f.offeredName, f.Name)
	f.Name = name
}

// Restoring the sender's timestamp is best effort. Chtimes follows symlinks,
// so never apply a link's timestamp to its target.
func (f FileInfo) restoreModTime(root *receivefs.Root, name string) {
	if f.Symlink != "" || f.ModTime.IsZero() {
		return
	}
	if err := root.Chtimes(name, f.ModTime, f.ModTime); err != nil {
		log.Warnf("chtimes: %v", err)
	}
}

// Planning a rename doesn't mean we opened the file. Likewise an unchanged
// local file can be complete without ever having been written by this client.
type receiveDestination struct {
	name               string
	written, completed bool
	replaceable        *receiveFileVersion
}

// A user's approval is associated with the metadata they saw. A written file
// additionally carries the block contents that croc expects to find on disk.
type receiveFileVersion struct {
	info     os.FileInfo
	contents *receiveContents
}

// Apply the sender's permissions only to new files. An approved overwrite
// keeps the receiver's permissions even when the incoming file is empty.
func (c *Client) openDestination(root *receivefs.Root, name string, mode os.FileMode) (*os.File, error) {
	open := root.OpenDestination
	if c.Options.Stdout {
		// Stdout deletes the staging file after printing it.
		open = root.OpenFile
	}
	file, err := open(name, os.O_RDWR, 0o666)
	if !errors.Is(err, os.ErrNotExist) {
		return file, err
	}
	file, err = root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("could not create %s: %w", name, err)
	}
	if err = file.Chmod(mode.Perm()); err != nil {
		log.Error(err)
	}
	return file, nil
}

// detachReceiveFile takes over the file that this attempt is still writing, so
// the workers can end their writes before it is closed. It returns nil if there
// is none: a file that an earlier attempt left may not be croc's anymore.
func (c *Client) detachReceiveFile() *receiveWrites {
	c.receiveMutex.Lock()
	defer c.receiveMutex.Unlock()
	if c.CurrentFile == nil || c.CurrentFileIsClosed {
		return nil
	}
	c.CurrentFileIsClosed = true
	return c.receiveWrites
}

// closeReceiveFile closes a file that nothing writes to anymore and remembers
// it as croc's own, unless it was changed or its name belongs to another file.
func (c *Client) closeReceiveFile(index int, writes *receiveWrites, interrupted bool) error {
	file := &c.FilesToTransfer[index]
	file.replaceable = nil
	left, contents, err := writes.close(c.clientContext(), interrupted && c.Options.Stdout)
	if err != nil {
		return err
	}
	if left == nil {
		if errors.Is(writes.writeErr, errReceiveDestinationChanged) {
			delete(c.stdoutStages, path.Join(file.FolderRemote, file.Name))
		}
		return nil
	}
	root, err := c.receiveFilesystem()
	if err != nil {
		return err
	}
	current, err := root.Lstat(path.Join(file.FolderRemote, file.Name))
	if err == nil && os.SameFile(left, current) && current.Size() == file.Size {
		file.replaceable = &receiveFileVersion{info: current, contents: contents}
	}
	return nil
}

// mayReplace reports whether the destination is still the file that croc or
// the user left to be replaced, and not one that was put there or edited since.
func (f FileInfo) mayReplace(ctx context.Context, root *receivefs.Root) bool {
	version := f.replaceable
	if version == nil {
		return false
	}
	name := path.Join(f.FolderRemote, f.Name)
	current, err := root.Lstat(name)
	if err != nil || !os.SameFile(version.info, current) || !sameVersion(version.info, current) {
		return false
	}
	if version.contents == nil {
		return true
	}
	file, err := root.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(current, opened) || !sameVersion(current, opened) {
		return false
	}
	if matches, err := version.contents.matches(ctx, file, current.Size()); err != nil || !matches {
		return false
	}
	current, err = root.Lstat(name)
	return err == nil && os.SameFile(opened, current) && sameVersion(opened, current)
}

func (c *Client) retainReceiveDestinations() {
	for i, file := range c.FilesToTransfer {
		_, completed := c.FilesHasFinished[i]
		if !completed && !file.written && file.replaceable == nil && file.offeredName == "" {
			continue
		}
		if c.receiveDestinations == nil {
			c.receiveDestinations = make(map[receiveIdentity]receiveDestination)
		}
		c.receiveDestinations[file.receiveIdentity()] = receiveDestination{
			name:        file.Name,
			written:     file.written,
			completed:   completed || file.completedBefore || file.printed,
			replaceable: file.replaceable,
		}
	}
}

func (c *Client) beginReceiveManifest() error {
	// Always run preflight again, even for previously completed files.
	c.FilesHasFinished = make(map[int]struct{})
	c.FilesToTransferCurrentNum = 0
	c.reservedNames = nil
	return c.restoreDestinations(c.FilesToTransfer)
}

// Apply a whole offer or a single newly prepared file. Any restored name
// must still be unique across the entire manifest.
func (c *Client) restoreDestinations(files []FileInfo) error {
	if len(c.receiveDestinations) == 0 {
		return nil
	}
	renamed := false
	for i := range files {
		file := &files[i]
		if c.progressiveHashActive() && !file.Prepared {
			continue
		}
		dest, ok := c.receiveDestinations[file.receiveIdentity()]
		if !ok {
			continue
		}
		file.written, file.completedBefore, file.replaceable = dest.written, dest.completed, dest.replaceable
		// Every text offer gets a new temporary name.
		if file.Name != dest.name && !c.Options.SendingText {
			file.renameDestination(dest.name)
			renamed = true
		}
	}
	if renamed {
		c.reservedNames = nil // A late progressive hash can restore a different path.
		_, _, err := validateReceiveMetadata(c.FilesToTransfer, c.EmptyFoldersToTransfer)
		return err
	}
	return nil
}
