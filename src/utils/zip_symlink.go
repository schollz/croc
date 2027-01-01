package utils

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"path"

	"github.com/schollz/croc/v11/src/receivefs"
)

// zipReceiveEntry records a fully validated destination, including links that
// will be skipped. Keeping them in the manifest prevents collision bypasses.
type zipReceiveEntry struct {
	receivefs.Entry
	target      string
	targetBytes int64
	skipReason  error
}

// directory is the directory this entry needs in both staging and the destination.
func (entry zipReceiveEntry) directory() string {
	if entry.Kind == receivefs.KindDirectory {
		return entry.Path
	}
	return path.Dir(entry.Path)
}

func planZipSymlinks(ctx context.Context, files []*zip.File, entries []receivefs.Entry, limit int64) ([]zipReceiveEntry, error) {
	plan := make([]zipReceiveEntry, len(entries))
	for i, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		plan[i].Entry = entry
		if entry.Kind != receivefs.KindSymlink {
			continue
		}
		target, err := readZipSymlink(ctx, files[i])
		if err != nil {
			return nil, fmt.Errorf("read symlink target for zip entry %q: %w", entry.Path, err)
		}
		plan[i].target, plan[i].targetBytes = target, int64(len(target))
		if plan[i].targetBytes > limit {
			return nil, fmt.Errorf("symlink payload for zip entry %q: %w", entry.Path, ErrUnzipSizeLimit)
		}
		limit -= plan[i].targetBytes
		if _, err = receivefs.NormalizeSymlinkTarget(path.Dir(entry.Path), target); err != nil {
			if !errors.Is(err, receivefs.ErrAbsoluteSymlinkTarget) {
				return nil, fmt.Errorf("symlink target for zip entry %q: %w", entry.Path, err)
			}
			plan[i].skipReason = receivefs.ErrAbsoluteSymlinkTarget
		}
	}
	return plan, nil
}

func readZipSymlink(ctx context.Context, file *zip.File) (string, error) {
	if file.UncompressedSize64 > receivefs.MaxSymlinkTargetBytes {
		return "", fmt.Errorf("%w: symlink target exceeds %d bytes", receivefs.ErrUnsafePath, receivefs.MaxSymlinkTargetBytes)
	}
	reader, err := file.Open()
	if err != nil {
		return "", err
	}
	// Read through EOF to check size and CRC, with a separate allocation bound
	// even if an untrusted header understates the payload's size.
	data, readErr := io.ReadAll(io.LimitReader(&contextReader{ctx: ctx, reader: reader}, receivefs.MaxSymlinkTargetBytes+1))
	closeErr := reader.Close()
	if err = errors.Join(readErr, closeErr); err != nil {
		return "", err
	}
	if len(data) > receivefs.MaxSymlinkTargetBytes {
		return "", fmt.Errorf("%w: oversized symlink target", receivefs.ErrUnsafePath)
	}
	return string(data), nil
}
