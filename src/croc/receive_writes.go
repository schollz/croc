package croc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/cespare/xxhash/v2"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/utils"
)

const (
	receiveBlockSize = models.TCP_BUFFER_SIZE / 2
	blocksPerPage    = 256
)

var zeroReceiveBlock [receiveBlockSize]byte

var errReceiveDestinationChanged = errors.New("receive destination changed during transfer")

// Store eight bytes per nonzero block in dense portions of a file and allocate
// nothing for untouched pages of a newly preallocated file.
type receiveContents struct {
	pages map[int64]*[blocksPerPage]uint64
}

func receiveBlockHash(data []byte) uint64 {
	if bytes.Equal(data, zeroReceiveBlock[:len(data)]) {
		return 0
	}
	return max(1, xxhash.Sum64(data))
}

func (c *receiveContents) record(offset int64, data []byte) {
	block := offset / receiveBlockSize
	pageIndex := block / blocksPerPage
	page := c.pages[pageIndex]
	digest := receiveBlockHash(data)
	if page == nil {
		if digest == 0 {
			return
		}
		if c.pages == nil {
			c.pages = make(map[int64]*[blocksPerPage]uint64)
		}
		page = new([blocksPerPage]uint64)
		c.pages[pageIndex] = page
	}
	page[block%blocksPerPage] = digest
}

func (c *receiveContents) matchesBlock(offset int64, data []byte) bool {
	block := offset / receiveBlockSize
	digest := uint64(0)
	if page := c.pages[block/blocksPerPage]; page != nil {
		digest = page[block%blocksPerPage]
	}
	return digest == receiveBlockHash(data)
}

func (c *receiveContents) matches(ctx context.Context, file *os.File, size int64) (bool, error) {
	var buffer [receiveBlockSize]byte
	for offset := int64(0); offset < size; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		block := buffer[:min(receiveBlockSize, size-offset)]
		if _, err := file.ReadAt(block, offset); err != nil {
			return false, err
		}
		if !c.matchesBlock(offset, block) {
			return false, nil
		}
		offset += int64(len(block))
	}
	return true, nil
}

// receiveWrites remembers the file immediately after each croc write. Content
// checks cover filesystems whose modification times are delayed or too coarse.
type receiveWrites struct {
	file     *os.File
	mu       sync.Mutex
	info     os.FileInfo
	contents *receiveContents
	buffer   [receiveBlockSize]byte
	writeErr error
	closed   bool
}

func trackReceiveWrites(file *os.File, existingSize, size int64, scanMissing bool, prior *receiveContents) (*receiveWrites, []int64, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	w := &receiveWrites{file: file, info: info, contents: new(receiveContents)}
	if info.Size() != size {
		return nil, nil, w.changedError()
	}
	inspect := func(offset int64, block []byte) error {
		w.contents.record(offset, block)
		return nil
	}
	if prior != nil {
		w.contents = prior
		inspect = func(offset int64, block []byte) error {
			if !prior.matchesBlock(offset, block) {
				return w.changedError()
			}
			return nil
		}
	}
	missing := []int64{}
	if scanMissing {
		missing, err = utils.InspectMissingChunksFile(file, size, receiveBlockSize, inspect)
		if err != nil {
			return nil, nil, err
		}
	} else {
		// Truncate adds zeros, so only bytes that predate the truncate need reading.
		for offset := int64(0); offset < min(existingSize, size); {
			block := w.buffer[:min(receiveBlockSize, size-offset)]
			if _, err := file.ReadAt(block, offset); err != nil {
				return nil, nil, err
			}
			if err := inspect(offset, block); err != nil {
				return nil, nil, err
			}
			offset += int64(len(block))
		}
	}
	if err := w.checkVersion(); err != nil {
		return nil, nil, err
	}
	return w, missing, nil
}

func (w *receiveWrites) changedError() error {
	return fmt.Errorf("%w: %q", errReceiveDestinationChanged, w.file.Name())
}

func (w *receiveWrites) checkVersion() error {
	info, err := w.file.Stat()
	if err == nil && !sameVersion(w.info, info) {
		return w.changedError()
	}
	return err
}

func (w *receiveWrites) WriteAt(data []byte, position int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if position < 0 || position > w.info.Size() || int64(len(data)) > w.info.Size()-position {
		return 0, os.ErrInvalid
	}
	// The scratch block represents exactly what the local file should contain
	// after this write, even for an unaligned or partial incoming chunk.
	for offset := position; offset < position+int64(len(data)); {
		blockStart := offset / receiveBlockSize * receiveBlockSize
		block := w.buffer[:min(receiveBlockSize, w.info.Size()-blockStart)]
		if _, err := w.file.ReadAt(block, blockStart); err != nil {
			w.writeErr = w.checkVersion()
			if w.writeErr == nil {
				w.writeErr = err
			}
			return 0, w.writeErr
		}
		if !w.contents.matchesBlock(blockStart, block) {
			w.writeErr = w.changedError()
			return 0, w.writeErr
		}
		n := copy(block[offset-blockStart:], data[offset-position:])
		w.contents.record(blockStart, block)
		offset += int64(n)
	}
	if w.writeErr = w.checkVersion(); w.writeErr != nil {
		return 0, w.writeErr
	}
	n, err := w.file.WriteAt(data, position)
	if err != nil {
		w.writeErr = err
		return n, err
	}
	info, err := w.file.Stat()
	if err == nil && info.Size() != w.info.Size() {
		err = w.changedError()
	}
	if err == nil {
		w.info = info
	}
	w.writeErr = err
	return n, err
}

func (w *receiveWrites) close(ctx context.Context, verifyContents bool) (os.FileInfo, *receiveContents, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.writeErr == nil {
		w.writeErr = w.checkVersion()
	}
	if verifyContents && w.writeErr == nil {
		// A disconnected --stdout transfer will delete its staging file before
		// the next offer has a chance to check the saved contents.
		matches, err := w.contents.matches(ctx, w.file, w.info.Size())
		if err == nil && !matches {
			w.writeErr = w.changedError()
		}
	}
	if w.writeErr != nil {
		w.contents = nil
		return nil, nil, w.file.Close()
	}
	contents := w.contents
	w.contents = nil
	return w.info, contents, w.file.Close()
}

func sameVersion(a, b os.FileInfo) bool {
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
