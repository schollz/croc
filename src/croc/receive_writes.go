package croc

import (
	"os"
	"sync"
	"time"
)

// Writes have settled when none followed for this long. Asking for the
// metadata after every chunk instead would make NFS and SMB flush each one.
const settleDelay = 20 * time.Millisecond

// receiveWrites writes an incoming file and notices when anything else changed
// it, by comparing it with the metadata that croc's own last write left.
type receiveWrites struct {
	file    *os.File
	timer   *time.Timer
	mu      sync.Mutex
	writing int
	settled os.FileInfo // nil until the writes have settled
	changed bool        // by something else, or the metadata is unknown
}

func trackReceiveWrites(file *os.File) *receiveWrites {
	w := &receiveWrites{file: file}
	w.settled = w.inspect()
	w.timer = time.AfterFunc(settleDelay, w.settle)
	return w
}

// inspect compares the open file with its settled metadata. Some filesystems
// set the modification time again on close, so compare before that.
func (w *receiveWrites) inspect() os.FileInfo {
	info, err := w.file.Stat()
	if err != nil || w.settled != nil && !sameVersion(w.settled, info) {
		w.changed = true
	}
	return info
}

func (w *receiveWrites) settle() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.writing == 0 && w.settled == nil {
		w.settled = w.inspect()
	}
}

func (w *receiveWrites) WriteAt(data []byte, position int64) (int, error) {
	w.mu.Lock()
	if w.settled != nil {
		w.inspect()
		w.settled = nil
	}
	w.writing++
	w.mu.Unlock()

	n, err := w.file.WriteAt(data, position)

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.writing--; w.writing == 0 {
		w.timer.Reset(settleDelay)
	}
	return n, err
}

// close returns the file as croc left it, or nil if something else changed it.
func (w *receiveWrites) close() (os.FileInfo, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.timer.Stop()
	info := w.inspect()
	if w.changed {
		info = nil
	}
	return info, w.file.Close()
}

func sameVersion(a, b os.FileInfo) bool {
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
