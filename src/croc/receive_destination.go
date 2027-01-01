package croc

import (
	"cmp"
	"errors"
	"fmt"
	"os"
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

func (c *Client) retainReceiveDestinations() {
	for i, file := range c.FilesToTransfer {
		_, completed := c.FilesHasFinished[i]
		if !completed && !file.written && file.offeredName == "" {
			continue
		}
		if c.receiveDestinations == nil {
			c.receiveDestinations = make(map[receiveIdentity]receiveDestination)
		}
		c.receiveDestinations[file.receiveIdentity()] = receiveDestination{
			name:      file.Name,
			written:   file.written,
			completed: completed || file.completedBefore || file.printed,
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
		file.written, file.completedBefore = dest.written, dest.completed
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
