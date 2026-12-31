package croc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"

	"github.com/schollz/croc/v11/src/receivefs"
	"github.com/schollz/croc/v11/src/utils"
)

type symlinkIdentity struct{ name, target string }

// Filter before preparation assigns indexes, snapshots, and bundle identities.
func prepareSendSymlinks(ctx context.Context, files []FileInfo) ([]FileInfo, int, error) {
	selected := make([]FileInfo, 0, len(files))
	skipped := 0
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, skipped, err
		}
		if file.Mode&os.ModeSymlink != 0 {
			name := sourceFilePath(file)
			target, err := os.Readlink(name)
			if err != nil {
				return nil, skipped, fmt.Errorf("read symlink %q: %w", name, err)
			}
			if _, err = receivefs.NormalizeSymlinkTarget(receivefs.PlainSpaces(file.FolderRemote), target); err != nil {
				if !errors.Is(err, receivefs.ErrAbsoluteSymlinkTarget) {
					return nil, skipped, fmt.Errorf("symlink %q: %w", name, err)
				}
				utils.WarnSkippedSymlink(ctx, name, target)
				skipped++
				continue
			}
			file.Symlink = target
		}
		selected = append(selected, file)
	}
	return selected, skipped, nil
}

// skipSpecialFiles drops the pipes, sockets, and devices found in a folder or
// named by the user. Preparing them would block or fail the whole transfer.
func skipSpecialFiles(ctx context.Context, files []FileInfo) []FileInfo {
	selected := make([]FileInfo, 0, len(files))
	for _, file := range files {
		if utils.IsSpecialFile(file.Mode) {
			utils.WarnSkippedSpecialFile(ctx, sourceFilePath(file))
			continue
		}
		selected = append(selected, file)
	}
	return selected
}

func (c *Client) warnSkippedSymlinks() {
	ctx := c.symlinkWarningContext(c.clientContext())
	newWarnings := 0
	for _, file := range c.FilesToTransfer {
		if file.skipReason == nil {
			continue
		}
		identity := symlinkIdentity{path.Join(file.FolderRemote, file.Name), file.Symlink}
		if _, warned := c.warnedSymlinks[identity]; warned {
			continue
		}
		if c.warnedSymlinks == nil {
			c.warnedSymlinks = make(map[symlinkIdentity]struct{})
		}
		c.warnedSymlinks[identity] = struct{}{}
		utils.WarnSkippedSymlink(ctx, identity.name, identity.target)
		newWarnings++
	}
	utils.ReportSkippedSymlinks(ctx, newWarnings)
}

func (c *Client) symlinkWarningOutput() io.Writer {
	if c.warningOutput != nil {
		return c.warningOutput
	}
	return os.Stderr
}

func (c *Client) symlinkWarningContext(ctx context.Context) context.Context {
	return utils.WithSymlinkWarningOutput(ctx, c.symlinkWarningOutput())
}
