package croc

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"path"
	"strings"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/receivefs"
	"github.com/schollz/croc/v11/src/termui"
	"github.com/schollz/croc/v11/src/utils"
)

type receiveDecision struct{ requested, fresh, pending bool }

// Only user consent is cached. Disk contents are checked again after reception,
// so verification never depends on invalidating a planning cache.
func (c *Client) preflightReceiveFile(index int) (receiveDecision, error) {
	file := c.FilesToTransfer[index]
	if _, done := c.FilesHasFinished[index]; done || file.declined || file.skipReason != nil {
		return receiveDecision{}, nil
	}
	if c.progressiveHashActive() && !file.Prepared {
		return receiveDecision{pending: true}, nil
	}
	// The staging file of --stdout is gone after a disconnect. Do not request it
	// again, except for an archive, which still has to be extracted.
	if c.Options.Stdout && file.completedBefore && !file.TempFile {
		c.FilesHasFinished[index] = struct{}{}
		return receiveDecision{}, nil
	}
	root, err := c.receiveFilesystem()
	if err != nil {
		return receiveDecision{}, err
	}
	destination := path.Join(file.FolderRemote, file.Name)
	if err = root.RejectSymlinkPath(path.Dir(destination)); err != nil {
		return receiveDecision{}, err
	}
	stat, err := root.Lstat(destination)
	if err != nil && !os.IsNotExist(err) {
		return receiveDecision{}, err
	}
	exists := err == nil
	matches := false
	if exists && file.Size > 0 && file.Symlink == "" && stat.Mode().IsRegular() && stat.Size() == file.Size {
		hash, err := c.hashReceiveFile(c.clientContext(), destination, c.Options.HashAlgorithm, receiveFileHash)
		if err != nil {
			return receiveDecision{}, fmt.Errorf("hash existing destination %q: %w", destination, err)
		}
		matches = bytes.Equal(hash, file.Hash)
		if matches && c.progressiveHashActive() {
			known, exact, pending := c.exactHashDecision(index)
			switch {
			case known:
				matches = exact
			case pending:
				return receiveDecision{pending: true}, nil
			default:
				if err := c.beginExactHash(index, destination); err != nil {
					return receiveDecision{}, err
				}
				return receiveDecision{pending: true}, nil
			}
		}
	}
	if exists && file.completedBefore && file.Size == 0 && file.Symlink == "" && stat.Mode().IsRegular() && stat.Size() == 0 {
		matches = true
	}
	if exists && file.completedBefore && file.Symlink != "" && stat.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(destination)
		if err != nil {
			return receiveDecision{}, err
		}
		cleanTarget, targetErr := receivefs.NormalizeSymlinkTarget(file.FolderRemote, file.Symlink)
		matches = targetErr == nil && target == cleanTarget
	}
	if matches {
		c.FilesToTransfer[index].replaceable = nil
		delete(c.receiveDestinations, file.receiveIdentity())
		if c.FilesHasFinished == nil {
			c.FilesHasFinished = make(map[int]struct{})
		}
		c.FilesHasFinished[index] = struct{}{}
		if !file.completedBefore && !file.written {
			c.numberOfUnchangedFiles++
		}
		if !file.ModTime.IsZero() && file.Symlink == "" {
			if err := root.Chtimes(destination, file.ModTime, file.ModTime); err != nil {
				log.Warnf("chtimes: %v", err)
			}
		}
		return receiveDecision{}, nil
	}
	textArtifact := c.Options.SendingText && strings.HasPrefix(path.Base(file.Name), "croc-stdin-")
	// Look again: hashing can take minutes, and the user may replace the file.
	foreign := exists && !textArtifact && !file.mayReplace(c.clientContext(), root)
	if foreign || !exists {
		c.FilesToTransfer[index].replaceable = nil
		delete(c.receiveDestinations, file.receiveIdentity())
	}
	if foreign && c.Options.Rename {
		name, err := c.unusedReceiveName(root, index)
		if err != nil {
			return receiveDecision{}, err
		}
		output, color := termui.Output(os.Stderr)
		fmt.Fprintf(output, "Receiving %s as %s\n", quotedFilename(file.Name, color), quotedFilename(name, color))
		c.FilesToTransfer[index].renameDestination(name)
		return receiveDecision{requested: true, fresh: true}, nil
	}
	if foreign && !c.Options.Overwrite {
		accepted, err := c.askReceiveOverwrite(c.clientContext(), root, file, file.Size > 0 && file.Symlink == "" && stat.Mode().IsRegular())
		if err != nil {
			return receiveDecision{}, err
		}
		if !accepted {
			c.FilesToTransfer[index].declined = true
			return receiveDecision{}, nil
		}
		c.FilesToTransfer[index].replaceable = &receiveFileVersion{info: stat}
	}
	return receiveDecision{requested: true, fresh: !exists}, nil
}

func (c *Client) unusedReceiveName(root *receivefs.Root, index int) (string, error) {
	file := c.FilesToTransfer[index]
	if c.reservedNames == nil {
		c.reservedNames = make(utils.ReservedNames, len(c.FilesToTransfer))
		for _, other := range c.FilesToTransfer {
			c.reservedNames.Reserve(path.Join(other.FolderRemote, other.Name))
		}
		for _, folder := range c.EmptyFoldersToTransfer {
			c.reservedNames.Reserve(folder.FolderRemote)
		}
	}
	name, err := c.reservedNames.Next(root, path.Join(file.FolderRemote, cmp.Or(file.offeredName, file.Name)))
	if err != nil {
		return "", err
	}
	return path.Base(name), nil
}
