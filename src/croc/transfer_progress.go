package croc

import (
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/schollz/croc/v11/src/termui"
	"github.com/schollz/progressbar/v3"
)

// A negotiated bundle session shares one visible bar across bundles and the
// individual files between them. Per-file bars still drive completion callbacks.
type transferProgressDisplay struct {
	mu           sync.Mutex
	bar          *progressbar.ProgressBar
	output       io.Writer
	colorEnabled bool
	totalFiles   int
	fileNumber   int
	filename     string
	unitSize     int64
	unitDone     int64
	closed       bool
}

// progressBarThrottle is shorter than the time between one file's events, so
// that a bar skips none of them. Small files can end much faster than that.
const progressBarThrottle = progressEventInterval / 2

// progressUnit is what the terminal shows of the current file or bundle: its own
// bar, if it has one, and its share of the session's bar, if there is one.
type progressUnit struct {
	mu       sync.Mutex
	display  *transferProgressDisplay
	bar      *progressbar.ProgressBar
	shown    int64
	finished bool
}

// add ignores a finished unit: the receiver can confirm a file before the
// sender has counted its last chunk.
func (u *progressUnit) add(delta int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.advance(delta)
}

// show moves the unit to done bytes.
func (u *progressUnit) show(done int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.advance(done - u.shown)
}

func (u *progressUnit) advance(delta int64) {
	if u.finished {
		return
	}
	u.shown += delta
	if u.display != nil {
		u.display.advance("", 0, delta)
	}
	if u.bar != nil {
		_ = u.bar.Add64(delta)
	}
}

func (u *progressUnit) finish() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.finished {
		return
	}
	u.finished = true
	if u.display != nil {
		u.display.finishUnit()
	}
	if u.bar != nil {
		_ = u.bar.Finish()
	}
}

func newTransferProgressDisplay(files []FileInfo, folders int, output io.Writer, colorEnabled bool) *transferProgressDisplay {
	total := int64(folders)
	for _, file := range files {
		// Empty files use the same one-byte indicator as individual transfers.
		total += max(int64(1), file.Size)
	}
	p := &transferProgressDisplay{output: output, colorEnabled: colorEnabled, totalFiles: len(files) + folders}
	p.bar = termui.NewProgress(termui.ProgressConfig{
		Max:          max(int64(1), total),
		Writer:       output,
		ColorEnabled: colorEnabled,
		Throttle:     progressBarThrottle,
	})
	return p
}

func (c *Client) progressDisplaySnapshot() *transferProgressDisplay {
	c.barMu.RLock()
	defer c.barMu.RUnlock()
	return c.progressDisplay
}

func (c *Client) ensureProgressDisplay(bundle bool) *transferProgressDisplay {
	if !bundle && !(c.bundles.peerHandshake && (c.Options.IsSender || c.bundles.manifest) && c.bundleTransferEligible() && len(c.FilesToTransfer) > 1) {
		return nil
	}
	c.barMu.Lock()
	defer c.barMu.Unlock()
	if c.progressDisplay == nil {
		output, colorEnabled := termui.Output(os.Stderr)
		c.progressDisplay = newTransferProgressDisplay(c.FilesToTransfer, len(c.EmptyFoldersToTransfer), output, colorEnabled)
	}
	return c.progressDisplay
}

func (p *transferProgressDisplay) describe(filename string, number int) {
	if filename == "" {
		filename = p.filename
	}
	number = min(p.totalFiles, max(p.fileNumber, number))
	if filename == p.filename && number == p.fileNumber {
		return
	}
	p.filename, p.fileNumber = filename, number
	p.bar.Describe(termui.ProgressDescription(fmt.Sprintf("%d/%d ", p.fileNumber, p.totalFiles), p.filename, p.colorEnabled))
}

func (p *transferProgressDisplay) begin(size int64, filename string, number int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unitSize, p.unitDone = size, 0
	p.describe(filename, number)
	_ = p.bar.Add64(0) // The bar measures its speed from the first call.
}

func (p *transferProgressDisplay) advance(filename string, number int, delta int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if filename != "" && (filename != p.filename || number > p.fileNumber) {
		p.describe(filename, number)
	}
	delta = min(max(int64(0), delta), p.unitSize-p.unitDone)
	p.unitDone += delta
	_ = p.bar.Add64(delta)
}

func (p *transferProgressDisplay) finishUnit() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	_ = p.bar.Add64(p.unitSize - p.unitDone)
	p.unitDone = p.unitSize
}

func (p *transferProgressDisplay) completeFile(number int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.describe("", number)
}

func (p *transferProgressDisplay) close(success bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if success {
		p.describe("", p.totalFiles)
		_ = p.bar.Finish()
	}
	_, _ = fmt.Fprintln(p.output)
}
