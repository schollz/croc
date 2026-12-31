package croc

import (
	"cmp"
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

// Planning a rename doesn't mean we opened the file. Likewise an unchanged
// local file can be complete without ever having been written by this client.
type receiveDestination struct {
	name               string
	written, completed bool
	replaceable        os.FileInfo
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

// FAT rounds modification times to two seconds.
const modTimeSlack = 2 * time.Second

// openReceiveFile identifies the file that this attempt is still writing. It
// returns nil if there is none, so a file that an earlier attempt left is not
// taken for croc's again after the user replaced it.
func (c *Client) openReceiveFile() os.FileInfo {
	c.receiveMutex.Lock()
	defer c.receiveMutex.Unlock()
	if c.CurrentFile == nil || c.CurrentFileIsClosed {
		return nil
	}
	info, err := c.CurrentFile.Stat()
	if err != nil {
		return nil
	}
	return info
}

// Call this once the file is closed and nothing writes to it, because Windows
// may update the modification time as late as that. opened identifies the file
// croc wrote. If its name now belongs to another file, that one is not croc's.
// Neither is a file that was modified after croc's last write: a lost
// connection can go unnoticed for long while croc still has the file open.
func (c *Client) rememberUnfinishedFile(index int, opened os.FileInfo) {
	file := &c.FilesToTransfer[index]
	file.replaceable = nil
	c.receiveMutex.Lock()
	lastWrite := c.lastReceiveWrite
	c.receiveMutex.Unlock()
	root, err := c.receiveFilesystem()
	if err != nil {
		return
	}
	current, err := root.Lstat(path.Join(file.FolderRemote, file.Name))
	if err == nil && os.SameFile(opened, current) && !current.ModTime().After(lastWrite.Add(modTimeSlack)) {
		file.replaceable = current
	}
}

// mayReplace reports whether the destination is still the file that croc or
// the user left to be replaced, and not one that was put there or edited since.
func (f FileInfo) mayReplace(root *receivefs.Root) bool {
	current, err := root.Lstat(path.Join(f.FolderRemote, f.Name))
	return err == nil && os.SameFile(f.replaceable, current) &&
		f.replaceable.Size() == current.Size() && f.replaceable.ModTime().Equal(current.ModTime())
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
