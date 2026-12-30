package croc

import (
	"errors"
	"fmt"
	"io"
	"os"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/receivefs"
)

// written follows a destination across reconnects. Cleanup owns only the
// files this attempt opened, never a remembered path or a skipped file.
func (c *Client) recordReceiveWrite(index int, name string, file *os.File) error {
	c.FilesToTransfer[index].written = true
	if !c.Options.Stdout {
		return nil
	}
	var info os.FileInfo
	var err error
	if file != nil {
		info, err = file.Stat()
	} else {
		// A symlink has no open file handle. Track the link itself.
		root, rootErr := c.receiveFilesystem()
		if rootErr != nil {
			return rootErr
		}
		info, err = root.Lstat(name)
	}
	if err != nil {
		return err
	}
	if c.stdoutStages == nil {
		c.stdoutStages = make(map[string]os.FileInfo)
	}
	c.stdoutStages[name] = info
	return nil
}

// Stream from the handle we wrote. A retry may need the archive again for
// extraction, but it must not print a second copy.
func (c *Client) finishReceiveFile(file *os.File) error {
	index := c.FilesToTransferCurrentNum
	dest := &c.FilesToTransfer[index]
	if c.Options.Stdout && !dest.completedBefore {
		if _, err := io.CopyN(os.Stdout, io.NewSectionReader(file, 0, dest.Size), dest.Size); err != nil {
			_ = file.Close()
			return fmt.Errorf("write to stdout: %w", err)
		}
		dest.printed = true
	}
	opened, _ := file.Stat()
	if err := file.Close(); err != nil {
		return err
	}
	c.rememberUnfinishedFile(index, opened)
	return nil
}

// Run after the receive workers have stopped and all file handles are closed.
func (c *Client) cleanupStdoutFiles() error {
	stages := c.stdoutStages
	c.stdoutStages = nil
	if len(stages) == 0 {
		return nil
	}
	fmt.Fprintln(os.Stderr)
	root, err := c.receiveFilesystem()
	if err != nil {
		return err
	}
	var firstErr error
	for name, staged := range stages {
		if err := removeStdoutStage(root, name, staged); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Warnf("error removing %s: %v", name, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func removeStdoutStage(root *receivefs.Root, name string, staged os.FileInfo) error {
	current, err := root.Lstat(name)
	if err != nil || !os.SameFile(staged, current) {
		return err
	}
	return root.Remove(name)
}
