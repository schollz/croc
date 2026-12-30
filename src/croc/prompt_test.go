package croc

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/message"
)

// promptTransfer sends files from a temp folder to a receiver in another temp
// folder (the working directory for the test) and returns the receive folder
// and both errors. A name ending in "/" is an empty folder; existing holds
// files to create in the receive folder first.
func promptTransfer(t *testing.T, files, existing map[string]string, sender, receiver Options, inspect ...func(*Client, *Client)) (receiveDir string, sendErr, receiveErr error) {
	t.Helper()
	relay := startTestRelay(t, 4)
	source := t.TempDir()
	receiveDir = t.TempDir()
	t.Chdir(receiveDir)
	write := func(dir string, entries map[string]string) []string {
		var paths []string
		for name, content := range entries {
			var err error
			if strings.HasSuffix(name, "/") {
				err = os.MkdirAll(filepath.Join(dir, name), 0o755)
			} else {
				err = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
				if err == nil {
					err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			paths = append(paths, filepath.Join(dir, name))
		}
		return paths
	}
	write(receiveDir, existing)
	filesInfo, folders, totalFolders, err := GetFilesInfo(write(source, files), false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	secret := fmt.Sprintf("prompt-%d", time.Now().UnixNano())
	for _, o := range []*Options{&sender, &receiver} {
		if o.SharedSecret == "" {
			o.SharedSecret = secret
		}
		o.RelayAddress, o.RelayPassword = relay.address, "pass123"
		o.DisableLocal, o.DisableClipboard, o.Curve = true, true, "siec"
	}
	sender.IsSender, sender.Transport, sender.RelayPorts = true, TransportRelay, slices.Clone(relay.allPorts)
	s, err := newTestClient(sender)
	if err != nil {
		t.Fatal(err)
	}
	r, err := newTestClient(receiver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancelClients(s, r) })
	results := make(chan error, 2)
	go func() { results <- s.Send(filesInfo, folders, totalFolders) }()
	go func() { results <- r.Receive() }()
	timeout := time.After(20 * time.Second)
	var errs []error
	for range 2 {
		select {
		case err := <-results:
			errs = append(errs, err)
		case <-timeout:
			t.Fatal("transfer timed out")
		}
	}
	for _, check := range inspect {
		check(s, r)
	}
	// Both errors are reported together: which side fails first is a race.
	return receiveDir, errs[0], errs[1]
}

type questionLog struct {
	mu        sync.Mutex
	questions []Question
	answer    func(Question) bool
}

func (l *questionLog) prompt(_ context.Context, q Question) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.questions = append(l.questions, q)
	return l.answer(q), nil
}

func (l *questionLog) of(kind QuestionKind) (names []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, q := range l.questions {
		if q.Kind == kind {
			if kind == QuestionOverwrite && !q.Required {
				panic("overwrite question is not Required: croc asks it under NoPrompt")
			}
			names = append(names, q.Name)
		}
	}
	slices.Sort(names)
	return names
}

func TestPromptAcceptsUnderNoPrompt(t *testing.T) {
	// One file: a multi-file send trips the existing race on the sender's TotalSent reset.
	files := map[string]string{"a.txt": "hello"}
	log := questionLog{answer: func(Question) bool { return true }}
	dir, sendErr, receiveErr := promptTransfer(t, files, nil, Options{NoPrompt: true}, Options{NoPrompt: true, Prompt: log.prompt})
	if sendErr != nil || receiveErr != nil {
		t.Fatalf("send error %v, receive error %v", sendErr, receiveErr)
	}
	if len(log.questions) != 1 || log.questions[0].Kind != QuestionAccept || log.questions[0].Required || len(log.questions[0].Files) != 1 {
		t.Errorf("questions = %+v, want one non-required accept question for the file", log.questions)
	}
	for name, want := range files {
		if got, _ := os.ReadFile(filepath.Join(dir, name)); string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestPromptCanRefuse(t *testing.T) {
	log := questionLog{answer: func(Question) bool { return false }}
	dir, sendErr, receiveErr := promptTransfer(t, map[string]string{"secret.txt": "payload"}, nil, Options{NoPrompt: true}, Options{Prompt: log.prompt})
	if sendErr == nil || receiveErr == nil {
		t.Fatalf("send error %v, receive error %v; want both to fail", sendErr, receiveErr)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("refused transfer wrote %v", entries)
	}
}

func TestPromptSenderCanRefuse(t *testing.T) {
	log := questionLog{answer: func(q Question) bool { return q.Kind != QuestionSend }}
	sender := recipientReadyTestClient(t, 1)
	sender.Options.Ask = true
	sender.Options.Prompt = log.prompt
	sender.receiveMutex = new(sync.Mutex)
	local, peer := net.Pipe()
	defer peer.Close()
	sender.setConnection(0, comm.New(local))
	control := comm.New(peer)
	result := make(chan error, 1)
	go func() { result <- sender.transfer() }()
	if err := message.Send(control, sender.Key, message.Message{Type: message.TypeRecipientReady, Bytes: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	// Read until the sender closes the control connection or sends a duplicate.
	messages := readStagedMessages(t, control, sender.Key, 2)
	select {
	case err := <-result:
		if !isFatalSenderRouteError(err) {
			t.Errorf("sender refusal must stop all routes, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not stop after refusing")
	}
	if got := <-messages; len(got) != 1 || got[0].Type != message.TypeError || got[0].Message != "refusing files" {
		t.Errorf("refusal messages = %+v", got)
	}
}

func TestPromptPeerMetadata(t *testing.T) {
	const invalid = "peer\x1b[0m\r\n"
	log := questionLog{answer: func(Question) bool { return true }}
	receiver := manifestTestClient()
	receiver.Options.Prompt = log.prompt
	receiver.peerInlineMetadata = true
	defer receiver.closeReceiveFilesystem()
	output, err := captureStderr(t, func() error {
		_, err := receiver.processSenderInfo(SenderInfo{
			Ask:             true,
			MachineID:       invalid,
			ExternalIP:      invalid,
			FilesToTransfer: []FileInfo{{Name: "report.txt", FolderRemote: ".", Size: 42}},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Exclude the local machine ID from test diagnostics.
	_, prompt, _ := strings.Cut(output, "\n")
	if strings.Contains(output, "\x1b") || prompt != "Accept 'report.txt' (42 B) from 'unknown'? (Y/n) \nReceiving (<-unknown)\n" {
		t.Fatalf("unexpected receiver prompt: %q", prompt)
	}

	sender := recipientReadyTestClient(t, 1)
	sender.Options.Ask = true
	sender.Options.Prompt = log.prompt
	output, err = captureStderr(t, func() error {
		return processRecipientReadyForTest(t, sender, RemoteFileRequest{MachineID: invalid})
	})
	if err != nil {
		t.Fatal(err)
	}
	if output != "Send to machine 'unknown'? (Y/n) " {
		t.Fatalf("unexpected sender output: %q", output)
	}
	for _, kind := range []QuestionKind{QuestionAccept, QuestionSend} {
		if names := log.of(kind); !slices.Equal(names, []string{"unknown"}) {
			t.Errorf("question %v names = %q, want [unknown]", kind, names)
		}
	}
}

func TestPromptSenderAskForcesReceiverQuestion(t *testing.T) {
	log := questionLog{answer: func(Question) bool { return true }}
	_, sendErr, receiveErr := promptTransfer(t, map[string]string{"a.txt": "hello"}, nil,
		Options{NoPrompt: true, Ask: true, Prompt: log.prompt},
		Options{NoPrompt: true, Prompt: log.prompt})
	if sendErr != nil || receiveErr != nil {
		t.Fatalf("send error %v, receive error %v", sendErr, receiveErr)
	}
	for _, q := range log.questions {
		if !q.Required || q.Name == "" {
			t.Errorf("question %+v: want Required and a machine ID", q)
		}
	}
	if len(log.questions) != 2 || len(log.of(QuestionAccept)) != 1 || len(log.of(QuestionSend)) != 1 {
		t.Errorf("questions = %+v, want one accept and one send", log.questions)
	}
}

func TestPromptSASDoesNotUseFileConsent(t *testing.T) {
	log := questionLog{answer: func(Question) bool { return true }}
	_, sendErr, receiveErr := promptTransfer(t, map[string]string{"a.txt": "hello"}, nil,
		Options{NoPrompt: true, Confirm: true, Prompt: log.prompt, VerifySAS: func(context.Context, SASChallenge) (bool, error) { return true, nil }},
		Options{NoPrompt: true, Prompt: log.prompt, VerifySAS: func(context.Context, SASChallenge) (bool, error) { return true, nil }})
	if sendErr != nil || receiveErr != nil {
		t.Fatalf("send error %v, receive error %v", sendErr, receiveErr)
	}
	if len(log.questions) != 1 || log.questions[0].Kind != QuestionAccept || log.questions[0].Required {
		t.Errorf("questions = %+v, want normal optional file consent only", log.questions)
	}
}

func TestPromptRecipientAskDoesNotEnableSAS(t *testing.T) {
	log := questionLog{answer: func(Question) bool { return true }}
	_, sendErr, receiveErr := promptTransfer(t, map[string]string{"a.txt": "hello"}, nil,
		Options{NoPrompt: true, Prompt: log.prompt},
		Options{NoPrompt: true, Ask: true, Prompt: log.prompt})
	if sendErr != nil || receiveErr != nil {
		t.Fatalf("send error %v, receive error %v", sendErr, receiveErr)
	}
	if len(log.questions) != 1 || log.questions[0].Kind != QuestionAccept || !log.questions[0].Required {
		t.Errorf("questions = %+v, want only a required receiver acceptance", log.questions)
	}
}

func TestPromptAskAndConfirmAreIndependent(t *testing.T) {
	log := questionLog{answer: func(Question) bool { return true }}
	var mu sync.Mutex
	var challenges []SASChallenge
	verify := func(_ context.Context, q SASChallenge) (bool, error) {
		mu.Lock()
		challenges = append(challenges, q)
		mu.Unlock()
		return true, nil
	}
	_, sendErr, receiveErr := promptTransfer(t, map[string]string{"a.txt": "hello"}, nil,
		Options{NoPrompt: true, Ask: true, Confirm: true, Prompt: log.prompt, VerifySAS: verify},
		Options{NoPrompt: true, Prompt: log.prompt, VerifySAS: verify})
	if sendErr != nil || receiveErr != nil {
		t.Fatalf("send error %v, receive error %v", sendErr, receiveErr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(challenges) != 2 || challenges[0] != challenges[1] {
		t.Errorf("SAS challenges = %+v, want both peers to compare the same words", challenges)
	}
	if len(log.of(QuestionAccept)) != 1 || len(log.of(QuestionSend)) != 1 {
		t.Errorf("questions = %+v, want legacy accept and send prompts as well", log.questions)
	}
}

// An unchanged file is skipped without a question; a changed one is asked about.
func TestPromptAnswersFileOverwrite(t *testing.T) {
	log := questionLog{answer: func(Question) bool { return true }}
	dir, sendErr, receiveErr := promptTransfer(t,
		map[string]string{"same.txt": "same", "changed.txt": "new!"},
		map[string]string{"same.txt": "same", "changed.txt": "old"},
		Options{NoPrompt: true}, Options{NoPrompt: true, Prompt: log.prompt})
	if sendErr != nil || receiveErr != nil {
		t.Fatalf("send error %v, receive error %v", sendErr, receiveErr)
	}
	if got := log.of(QuestionOverwrite); !slices.Equal(got, []string{"changed.txt"}) {
		t.Errorf("overwrite questions = %v, want only changed.txt", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "changed.txt")); string(got) != "new!" {
		t.Errorf("changed.txt = %q, want the sender's content", got)
	}
}

// Of two offered empty folders, only the one that has content locally is asked about.
func TestPromptAnswersEmptyFolderOverwrite(t *testing.T) {
	log := questionLog{answer: func(q Question) bool { return q.Kind == QuestionAccept }}
	_, sendErr, receiveErr := promptTransfer(t,
		map[string]string{"full/": "", "blank/": ""},
		map[string]string{"full/keep.txt": "keep", "blank/": ""},
		Options{NoPrompt: true}, Options{NoPrompt: true, Prompt: log.prompt})
	if sendErr != nil || receiveErr != nil {
		t.Fatalf("send error %v, receive error %v", sendErr, receiveErr)
	}
	if got := log.of(QuestionOverwrite); !slices.Equal(got, []string{"full"}) {
		t.Errorf("overwrite questions = %v, want only full", got)
	}
}

func TestEmptyFolderFlagsSkipPrompt(t *testing.T) {
	for name, receiver := range map[string]Options{"overwrite": {Overwrite: true}, "rename": {Rename: true}} {
		t.Run(name, func(t *testing.T) {
			log := questionLog{answer: func(Question) bool { return true }}
			receiver.NoPrompt, receiver.Prompt = true, log.prompt
			dir, sendErr, receiveErr := promptTransfer(t,
				map[string]string{"full/": ""}, map[string]string{"full/keep.txt": "keep"},
				Options{NoPrompt: true}, receiver)
			if sendErr != nil || receiveErr != nil {
				t.Fatalf("send error %v, receive error %v", sendErr, receiveErr)
			}
			if got := log.of(QuestionOverwrite); len(got) != 0 {
				t.Errorf("overwrite questions = %v, want none", got)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "full", "keep.txt")); string(got) != "keep" {
				t.Errorf("full/keep.txt = %q, want it kept", got)
			}
		})
	}
}

// Skipping the folder would report success for something that was not received.
func TestEmptyFolderBlockedByFileFails(t *testing.T) {
	dir, sendErr, receiveErr := promptTransfer(t,
		map[string]string{"full/": ""}, map[string]string{"full": "keep"},
		Options{NoPrompt: true}, Options{NoPrompt: true, Overwrite: true})
	if sendErr == nil || receiveErr == nil {
		t.Errorf("send error %v, receive error %v; want both to fail", sendErr, receiveErr)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "full")); string(got) != "keep" {
		t.Errorf("full = %q, want the file kept", got)
	}
}
