package croc

import (
	"io"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// progressEventInterval limits how often one file reports its progress.
const progressEventInterval = 100 * time.Millisecond

// The events below are what Options.OnEvent receives. Each one marshals to the
// line that croc --json prints for it, and Type names the event in that line.

// EventFile is one file of a transfer. Name is its slash-separated path
// relative to the receive folder.
type EventFile struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// CodeEvent ("code") carries the code phrase a sender's peer needs, and the web
// receive link when there is one.
type CodeEvent struct {
	Type string `json:"type"`
	Code string `json:"code"`
	URL  string `json:"url,omitempty"`
}

// PhaseEvent ("phase") reports that a transfer moved on to hashing, connecting,
// transferring or complete. An interrupted transfer goes back to connecting.
type PhaseEvent struct {
	Type    string `json:"type"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
}

// ProgressEvent ("progress") reports how much of one file has been transferred.
// SpeedBps is the average number of bytes per second.
type ProgressEvent struct {
	Type             string  `json:"type"`
	File             string  `json:"file"`
	BytesTransferred int64   `json:"bytesTransferred"`
	BytesTotal       int64   `json:"bytesTotal"`
	Percent          float64 `json:"percent"`
	SpeedBps         int64   `json:"speedBps"`
}

// PromptEvent ("prompt") reports that croc waits for one line on stdin: a code
// phrase for kind "code", otherwise y or n. The other kinds are "accept",
// "send", "overwrite" and "verify", which has the two words to compare.
type PromptEvent struct {
	Type  string      `json:"type"`
	Kind  string      `json:"kind"`
	Name  string      `json:"name,omitempty"`
	Files []EventFile `json:"files,omitempty"`
	Words []string    `json:"words,omitempty"`
}

// WarningEvent ("warning") reports something that was left out of a transfer.
type WarningEvent struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// CompleteEvent ("complete") reports a successful transfer. A receiver leaves
// out files it declined or skipped.
type CompleteEvent struct {
	Type  string      `json:"type"`
	Files []EventFile `json:"files"`
}

// WarningWriter returns a writer that reports every write as a WarningEvent.
func WarningWriter(onEvent func(event any)) io.Writer { return warningWriter(onEvent) }

type warningWriter func(event any)

func (w warningWriter) Write(p []byte) (int, error) {
	if text := strings.TrimSpace(string(p)); text != "" {
		w(WarningEvent{Type: "warning", Message: text})
	}
	return len(p), nil
}

// eventState is what a Client needs to report its events.
type eventState struct {
	mu       sync.Mutex
	phase    string
	finished bool
	file     atomic.Pointer[fileProgress]
}

func (c *Client) emit(event any) {
	if c.Options.OnEvent == nil {
		return
	}
	c.events.mu.Lock()
	defer c.events.mu.Unlock()
	if !c.events.finished {
		c.Options.OnEvent(event)
	}
}

func (c *Client) emitPhase(phase, message string) {
	if c.Options.OnEvent == nil {
		return
	}
	c.events.mu.Lock()
	defer c.events.mu.Unlock()
	if c.events.finished || c.events.phase == phase {
		return
	}
	c.events.phase = phase
	c.Options.OnEvent(PhaseEvent{Type: "phase", Phase: phase, Message: message})
}

func (c *Client) emitQuestion(q Question) {
	event := PromptEvent{Type: "prompt", Name: q.Name}
	switch q.Kind {
	case QuestionAccept:
		event.Kind = "accept"
		event.Files = eventFiles(q.Files)
	case QuestionSend:
		event.Kind = "send"
	case QuestionOverwrite:
		event.Kind = "overwrite"
	}
	c.emit(event)
}

// emitComplete ends the events of a successful transfer. Send also returns
// without an error when the sender refused the receiver under Ask.
func (c *Client) emitComplete() {
	if c.Options.OnEvent == nil || !c.lifecycleSnapshot().Successful {
		return
	}
	c.emit(CompleteEvent{Type: "complete", Files: eventFiles(c.FilesToTransfer)})
	c.emitPhase("complete", "transfer complete")
	c.events.mu.Lock()
	c.events.finished = true
	c.events.mu.Unlock()
}

func eventFile(file FileInfo) EventFile {
	return EventFile{Name: path.Join(file.FolderRemote, file.Name), Bytes: file.Size}
}

func eventFiles(files []FileInfo) []EventFile {
	list := make([]EventFile, 0, len(files))
	for _, file := range files {
		if !file.declined && file.skipReason == nil {
			list = append(list, eventFile(file))
		}
	}
	return list
}

// transferRate measures bytes sent or received since it was started.
type transferRate struct {
	started time.Time
	bytes   int64
}

func (r *transferRate) perSecond(now time.Time) int64 {
	if elapsed := now.Sub(r.started).Seconds(); elapsed > 0 {
		return int64(float64(r.bytes) / elapsed)
	}
	return 0
}

// fileProgress counts the bytes of one file. Nothing else counts them: the
// terminal and Options.OnEvent both show the ProgressEvents it reports.
type fileProgress struct {
	terminal func(event ProgressEvent)
	emit     func(event any)
	mu       sync.Mutex
	file     EventFile
	done     int64
	rate     *transferRate
	reported time.Time
}

// beginFileProgress makes file the one that c.events.file counts, and shows it
// on the current progress bar. The first resumed bytes of it are already there
// and do not count towards its speed.
func (c *Client) beginFileProgress(file FileInfo, resumed int64) {
	now := time.Now()
	unit := c.progressUnitSnapshot()
	c.events.file.Store(&fileProgress{
		terminal: func(event ProgressEvent) { unit.show(event.BytesTransferred) },
		emit:     c.emit, file: eventFile(file), done: resumed,
		rate: &transferRate{started: now}, reported: now,
	})
}

// newBundleFileProgress returns one fileProgress for each file of a bundle.
// They share a rate, because a bundle's files are transferred together, and
// their caller must not use them concurrently. terminal also gets the file's
// position in indices.
func (c *Client) newBundleFileProgress(indices []int, terminal func(member int, event ProgressEvent)) []*fileProgress {
	files := make([]*fileProgress, len(indices))
	now := time.Now()
	rate := &transferRate{started: now}
	for i, index := range indices {
		files[i] = &fileProgress{
			terminal: func(event ProgressEvent) { terminal(i, event) },
			emit:     c.emit, file: eventFile(c.FilesToTransfer[index]), rate: rate, reported: now,
		}
	}
	return files
}

func (p *fileProgress) add(delta int64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if delta <= 0 || p.done >= p.file.Bytes {
		return
	}
	p.done = min(p.done+delta, p.file.Bytes)
	p.rate.bytes += delta
	now := time.Now()
	if p.done < p.file.Bytes && now.Sub(p.reported) < progressEventInterval {
		return
	}
	p.reported = now
	event := ProgressEvent{
		Type: "progress", File: p.file.Name,
		BytesTransferred: p.done, BytesTotal: p.file.Bytes,
		Percent:  100 * float64(p.done) / float64(p.file.Bytes),
		SpeedBps: p.rate.perSecond(now),
	}
	p.terminal(event)
	p.emit(event)
}
