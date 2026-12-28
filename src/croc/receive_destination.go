package croc

import (
	"cmp"
	"os"
	"time"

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

// Planning a rename doesn't mean we opened the file. Likewise an unchanged
// local file can be complete without ever having been written by this client.
type receiveDestination struct {
	name               string
	written, completed bool
}

// openDestination opens the file that a receive writes, even if it is read-only.
// --stdout deletes the file after printing it, so there a read-only one is refused.
func (c *Client) openDestination(root *receivefs.Root, name string, flag int) (*os.File, error) {
	if c.Options.Stdout {
		return root.OpenFile(name, flag, 0o666)
	}
	return root.OpenDestination(name, flag, 0o666)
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
		_, _, err := validateReceiveMetadata(c.FilesToTransfer, c.EmptyFoldersToTransfer)
		return err
	}
	return nil
}
