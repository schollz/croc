package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	stdlog "log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/storeclient"
	"github.com/schollz/croc/v11/src/storecrypto"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/schollz/croc/v11/src/utils"
)

// versionEvent is the first line of --json output.
type versionEvent struct {
	Type    string `json:"type"`
	Version string `json:"version"`
	Role    string `json:"role"`
}

// storeEvent has what formatStoredSendInstructions prints for people.
type storeEvent struct {
	Type      string    `json:"type"`
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	RevokeID  string    `json:"revokeId"`
}

// errorEvent is the last line of --json output for a command that failed.
type errorEvent struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

const jsonEventsKey = "json-events"

// errCodeOnCommandLine replaces the instructions croc prints to stdout, which
// end the command without an error.
var errCodeOnCommandLine = errors.New("set CROC_SECRET instead of passing the code phrase as an argument")

// jsonEvents writes one JSON object per line to the stderr croc started with.
type jsonEvents struct {
	mu      sync.Mutex
	encoder *json.Encoder
	logs    io.Writer
}

// startJSONEvents returns nil unless the command transfers files and has --json.
// From then on os.Stderr discards what croc prints for people, and so does the
// standard logger, which some dependencies use and which keeps its own stderr.
func startJSONEvents(c *cli.Context) *jsonEvents {
	if !c.Bool("json") || c.Bool("classic") {
		return nil
	}
	role := "receiver"
	switch c.Command.Name {
	case "":
		if c.IsSet("revoke") {
			role = "sender"
		}
	case "send", "store":
		role = "sender"
	default:
		return nil
	}
	events := &jsonEvents{encoder: json.NewEncoder(os.Stderr), logs: stdlog.Writer()}
	events.encoder.SetEscapeHTML(false)
	if discard, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		os.Stderr = discard
	}
	stdlog.SetOutput(io.Discard)
	c.App.Metadata[jsonEventsKey] = events
	c.Context = utils.WithSymlinkWarningOutput(c.Context, croc.WarningWriter(events.emit))
	events.emit(versionEvent{Type: "version", Version: Version, Role: role})
	return events
}

// eventCallback returns the function that prints a --json event, or nil.
func eventCallback(c *cli.Context) func(event any) {
	if c.App == nil {
		return nil
	}
	if events, ok := c.App.Metadata[jsonEventsKey].(*jsonEvents); ok {
		return events.emit
	}
	return nil
}

func (e *jsonEvents) emit(event any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.encoder != nil {
		_ = e.encoder.Encode(event)
	}
}

// finish prints err, if any, and ends the output.
func (e *jsonEvents) finish(err error) {
	if e == nil {
		return
	}
	if err != nil {
		e.emit(errorEvent{Type: "error", Code: errorCode(err), Message: err.Error()})
	}
	e.mu.Lock()
	e.encoder = nil
	e.mu.Unlock()
	stdlog.SetOutput(e.logs)
}

// errorCode sorts errors into the few kinds a program may want to tell apart.
func errorCode(err error) string {
	text := err.Error()
	contains := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(text, part) {
				return true
			}
		}
		return false
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case contains("peer error: "):
		// A client reports "refusing files" to its peer whatever went wrong.
		return "peer_failed"
	case contains("refused files", "transfer refused", "refused SAS verification", "SAS verification refused"):
		return "refused"
	case contains("message authentication failed", "bad password", "password mismatch"):
		return "auth_failed"
	case contains("could not secure channel"),
		// A sender hangs up on a receiver whose code phrase does not match.
		contains("local discovery failed") && errors.Is(err, io.EOF):
		return "handshake_failed"
	case contains(tcp.ErrAdmissionLimited.Error()):
		return "rate_limited"
	case errors.Is(err, croc.ErrRelayConnection), contains("could not connect to"):
		return "relay_unreachable"
	case errors.Is(err, context.DeadlineExceeded), contains("timed out", "timeout"):
		return "timed_out"
	default:
		return "failed"
	}
}

// storedEventCallbacks reports a stored transfer the way croc.Client does.
func storedEventCallbacks(emit func(event any)) storeclient.Callbacks {
	var (
		mu         sync.Mutex
		phase      string
		started    time.Time
		reported   time.Time
		startBytes int64
	)
	return storeclient.Callbacks{
		Status: func(value string) {
			mu.Lock()
			defer mu.Unlock()
			next, message := phase, ""
			switch {
			case strings.HasPrefix(value, "Hashing "):
				next, message = "hashing", "hashing files"
			case strings.HasPrefix(value, "Reserving "):
				next, message = "connecting", "reserving encrypted temporary storage"
			case strings.HasPrefix(value, "Uploading "), strings.HasPrefix(value, "Downloading "):
				next, message = "transferring", "transferring files"
			}
			if next != phase {
				phase = next
				emit(croc.PhaseEvent{Type: "phase", Phase: phase, Message: message})
			}
		},
		Progress: func(value storeclient.Progress) {
			mu.Lock()
			defer mu.Unlock()
			now := time.Now()
			if started.IsZero() {
				started, startBytes = now, value.TotalBytes
			}
			if value.FileSize <= 0 || (value.FileBytes < value.FileSize && now.Sub(reported) < 100*time.Millisecond) {
				return
			}
			reported = now
			speed := int64(0)
			if elapsed := now.Sub(started).Seconds(); elapsed > 0 {
				speed = int64(float64(value.TotalBytes-startBytes) / elapsed)
			}
			emit(croc.ProgressEvent{
				Type: "progress", File: value.FileName,
				BytesTransferred: value.FileBytes, BytesTotal: value.FileSize,
				Percent:  100 * float64(value.FileBytes) / float64(value.FileSize),
				SpeedBps: speed,
			})
		},
	}
}

func emitStoredComplete(emit func(event any), files []croc.EventFile) {
	emit(croc.CompleteEvent{Type: "complete", Files: files})
	emit(croc.PhaseEvent{Type: "phase", Phase: "complete", Message: "transfer complete"})
}

// storedUploadFiles lists the files of an upload for its complete event. The
// upload itself reports the ones that cannot be read.
func storedUploadFiles(paths []string) []croc.EventFile {
	files := make([]croc.EventFile, 0, len(paths))
	for _, name := range paths {
		if info, err := os.Stat(name); err == nil {
			files = append(files, croc.EventFile{Name: filepath.Base(name), Bytes: info.Size()})
		}
	}
	return files
}

func storedDownloadFiles(manifest storecrypto.Manifest) []croc.EventFile {
	files := make([]croc.EventFile, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		files = append(files, croc.EventFile{Name: file.Name, Bytes: file.Size})
	}
	return files
}
