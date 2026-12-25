package croc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/schollz/progressbar/v3"
	"github.com/stretchr/testify/require"
)

// eventLog collects the events of one client.
type eventLog struct {
	mu     sync.Mutex
	events []any
}

func (l *eventLog) add(event any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func eventsOf[T any](l *eventLog) (events []T) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, event := range l.events {
		if event, ok := event.(T); ok {
			events = append(events, event)
		}
	}
	return events
}

func (l *eventLog) phases() (phases []string) {
	for _, event := range eventsOf[PhaseEvent](l) {
		phases = append(phases, event.Phase)
	}
	return phases
}

// requireProgress checks that every file's progress only grows, never passes
// its size and ends there, and returns the first progress of each file.
func (l *eventLog) requireProgress(t *testing.T, sizes map[string]int64) map[string]int64 {
	t.Helper()
	first, last := map[string]int64{}, map[string]int64{}
	for _, event := range eventsOf[ProgressEvent](l) {
		require.Equal(t, sizes[event.File], event.BytesTotal, event.File)
		require.Greater(t, event.BytesTransferred, last[event.File], event.File)
		require.LessOrEqual(t, event.BytesTransferred, event.BytesTotal, event.File)
		require.InDelta(t, 100*float64(event.BytesTransferred)/float64(event.BytesTotal), event.Percent, 0.001)
		if _, seen := first[event.File]; !seen {
			first[event.File] = event.BytesTransferred
		}
		last[event.File] = event.BytesTransferred
	}
	require.Equal(t, sizes, last)
	return first
}

// requireComplete checks that the events end with one complete event for names.
func (l *eventLog) requireComplete(t *testing.T, names ...string) {
	t.Helper()
	complete := eventsOf[CompleteEvent](l)
	require.Len(t, complete, 1)
	got := []string{}
	for _, file := range complete[0].Files {
		got = append(got, file.Name)
	}
	require.ElementsMatch(t, names, got)
	l.mu.Lock()
	defer l.mu.Unlock()
	require.Equal(t, []any{
		complete[0],
		PhaseEvent{Type: "phase", Phase: "complete", Message: "transfer complete"},
	}, l.events[len(l.events)-2:])
}

func TestEventsReportTransfer(t *testing.T) {
	files := map[string]string{"big.bin": strings.Repeat("0123456789abcdef", 1<<16), "empty.txt": ""}
	names := []string{"big.bin", "empty.txt"}
	sizes := map[string]int64{"big.bin": 1 << 20}
	for i := range 40 {
		name := fmt.Sprintf("small%d.txt", i)
		files[name] = strings.Repeat("s", i+1)
		names = append(names, name)
		sizes[name] = int64(i + 1)
	}
	var sent, received eventLog
	_, sendErr, receiveErr := promptTransfer(t, files, nil,
		Options{SharedSecret: "7123-event-test-code", OnEvent: sent.add},
		Options{SharedSecret: "7123-event-test-code", NoPrompt: true, OnEvent: received.add})
	require.NoError(t, sendErr)
	require.NoError(t, receiveErr)

	require.Equal(t, []string{"hashing", "connecting", "transferring", "complete"}, sent.phases())
	require.Equal(t, []string{"connecting", "transferring", "complete"}, received.phases())
	codes := eventsOf[CodeEvent](&sent)
	require.Len(t, codes, 1)
	require.Equal(t, "7123-event-test-code", codes[0].Code)
	require.Empty(t, eventsOf[CodeEvent](&received))
	for _, log := range []*eventLog{&sent, &received} {
		log.requireProgress(t, sizes)
		log.requireComplete(t, names...)
	}
}

func TestEventsCountResumedAndDeclinedFiles(t *testing.T) {
	// Every chunk of the first half is already there, the others are missing.
	half := make([]byte, 1<<20)
	for i := range half {
		half[i] = byte(1 + i%251)
	}
	files := map[string]string{"resumed.bin": string(half) + string(half), "kept.txt": "theirs"}
	existing := map[string]string{"resumed.bin": string(half) + strings.Repeat("\x00", len(half)), "kept.txt": "mine"}
	answers := &questionLog{answer: func(q Question) bool { return q.Name != "kept.txt" }}
	var sent, received eventLog
	dir, sendErr, receiveErr := promptTransfer(t, files, existing,
		Options{OnEvent: sent.add},
		Options{NoPrompt: true, Prompt: answers.prompt, OnEvent: received.add})
	require.NoError(t, sendErr)
	require.NoError(t, receiveErr)
	kept, err := os.ReadFile(filepath.Join(dir, "kept.txt"))
	require.NoError(t, err)
	require.Equal(t, "mine", string(kept))

	for _, log := range []*eventLog{&sent, &received} {
		first := log.requireProgress(t, map[string]int64{"resumed.bin": 2 << 20})
		require.Greater(t, first["resumed.bin"], int64(len(half)))
	}
	received.requireComplete(t, "resumed.bin")
	require.Empty(t, eventsOf[PromptEvent](&received), "Options.Prompt answers, so croc does not wait on stdin")
}

func TestEventsReportReconnect(t *testing.T) {
	var sent, received eventLog
	require.NoError(t, runReconnectDropTest(t, 1, false, func(sender, receiver *Client) {
		sender.Options.OnEvent, receiver.Options.OnEvent = sent.add, received.add
	}))
	require.Equal(t, []string{"hashing", "connecting", "transferring", "connecting", "transferring", "complete"}, sent.phases())
	require.Equal(t, []string{"connecting", "transferring", "connecting", "transferring", "complete"}, received.phases())
	for _, log := range []*eventLog{&sent, &received} {
		require.Len(t, eventsOf[CompleteEvent](log), 1)
		for _, event := range eventsOf[ProgressEvent](log) {
			require.LessOrEqual(t, event.BytesTransferred, event.BytesTotal)
		}
	}
}

func TestEventsHaveNoCompleteAfterRefusal(t *testing.T) {
	var sent, received eventLog
	refuse := func(context.Context, Question) (bool, error) { return false, nil }
	_, sendErr, receiveErr := promptTransfer(t, map[string]string{"a.txt": "a"}, nil,
		Options{OnEvent: sent.add}, Options{Prompt: refuse, OnEvent: received.add})
	require.Error(t, sendErr)
	require.Error(t, receiveErr)
	for _, log := range []*eventLog{&sent, &received} {
		require.Empty(t, eventsOf[CompleteEvent](log))
		require.NotContains(t, log.phases(), "complete")
	}

	// Send returns no error when the sender itself refuses under Ask.
	var asked eventLog
	(&Client{Options: Options{OnEvent: asked.add}}).emitComplete()
	require.Empty(t, asked.events)
}

func TestQuestionEvents(t *testing.T) {
	var log eventLog
	c := &Client{Options: Options{OnEvent: log.add}}
	c.emitQuestion(Question{Kind: QuestionAccept, Name: "laptop", Files: []FileInfo{{Name: "a.txt", FolderRemote: "docs/", Size: 3}}})
	c.emitQuestion(Question{Kind: QuestionSend, Name: "laptop"})
	c.emitQuestion(Question{Kind: QuestionOverwrite, Name: "docs/a.txt"})
	fmt.Fprintf(WarningWriter(c.emit), "Warning: skipped\n")
	var lines []string
	for _, event := range log.events {
		line, err := json.Marshal(event)
		require.NoError(t, err)
		lines = append(lines, string(line))
	}
	require.Equal(t, []string{
		`{"type":"prompt","kind":"accept","name":"laptop","files":[{"name":"docs/a.txt","bytes":3}]}`,
		`{"type":"prompt","kind":"send","name":"laptop"}`,
		`{"type":"prompt","kind":"overwrite","name":"docs/a.txt"}`,
		`{"type":"warning","message":"Warning: skipped"}`,
	}, lines)
}

func TestTerminalShowsProgressEvents(t *testing.T) {
	var log eventLog
	c := &Client{Options: Options{OnEvent: log.add}}
	bar := c.newProgressBar(100, "a.bin", 0)
	c.setProgressBar(bar)
	c.addProgress(40)
	c.beginFileProgress(FileInfo{Name: "a.bin", Size: 100}, 40)
	file := c.events.file.Load()

	// The bar waits for the next event, like every other reader of them.
	file.add(5)
	require.Empty(t, log.events)
	require.EqualValues(t, 40, bar.State().CurrentBytes)

	file.reported = file.reported.Add(-progressEventInterval)
	file.add(10)
	file.add(45)
	for i, want := range []int64{55, 100} {
		require.Equal(t, want, eventsOf[ProgressEvent](&log)[i].BytesTransferred)
	}
	require.EqualValues(t, 100, bar.State().CurrentBytes)
	c.finishProgress()
	require.Equal(t, 1, c.finishedNum)
}

func TestLateProgressLeavesNextFileAlone(t *testing.T) {
	c := new(Client)
	begin := func(name string) *progressbar.ProgressBar {
		bar := c.newProgressBar(100, name, 0)
		c.setProgressBar(bar)
		c.beginFileProgress(FileInfo{Name: name, Size: 100}, 0)
		return bar
	}
	first := begin("first.bin")
	late := c.events.file.Load()
	late.add(60)
	c.finishProgress()
	second := begin("second.bin")
	late.add(40)
	require.EqualValues(t, 100, first.State().CurrentBytes)
	require.Zero(t, second.State().CurrentBytes)
	require.Equal(t, 1, c.finishedNum)
}
