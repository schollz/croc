package croc

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/message"
	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/schollz/croc/v11/src/sas"
)

func TestSASLiveTransfers(t *testing.T) {
	for _, mode := range []pakekey.Mode{pakekey.ModeAuto, pakekey.ModeSPAKE2, pakekey.ModePQ} {
		t.Run(string(mode), func(t *testing.T) {
			for _, requested := range []string{"sender", "receiver", "both"} {
				t.Run(requested, func(t *testing.T) {
					var mu sync.Mutex
					var challenges []SASChallenge
					verify := func(ctx context.Context, q SASChallenge) (bool, error) {
						mu.Lock()
						challenges = append(challenges, q)
						mu.Unlock()
						if q.Format != sas.Format || len(q.SessionID) != 64 || q.Words[0] == "" || q.Words[1] == "" {
							t.Errorf("invalid challenge: %+v", q)
						}
						// No destination files or directories can exist while a user is
						// still deciding, even if the other user has already approved.
						if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 {
							t.Errorf("destination changed before SAS approval: %v, %v", entries, err)
						}
						return true, ctx.Err()
					}
					sender := Options{PAKE: mode, NoPrompt: true, Confirm: requested != "receiver", VerifySAS: verify}
					receiver := Options{PAKE: mode, NoPrompt: true, Confirm: requested != "sender", VerifySAS: verify}
					dir, sendErr, receiveErr := promptTransfer(t, map[string]string{"a.txt": "hello", "b.txt": "world", "empty/": ""}, nil, sender, receiver)
					if sendErr != nil || receiveErr != nil {
						t.Fatalf("transfer: %v / %v", sendErr, receiveErr)
					}
					mu.Lock()
					defer mu.Unlock()
					if len(challenges) != 2 || challenges[0] != challenges[1] {
						t.Fatalf("challenges: %+v", challenges)
					}
					if data, err := os.ReadFile(filepath.Join(dir, "b.txt")); err != nil || string(data) != "world" {
						t.Fatalf("payload: %q, %v", data, err)
					}
				})
			}
		})
	}
}

func TestSASRefusalsWriteNothing(t *testing.T) {
	for _, mode := range []pakekey.Mode{pakekey.ModeAuto, pakekey.ModeSPAKE2, pakekey.ModePQ} {
		t.Run(string(mode), func(t *testing.T) {
			for _, failure := range []string{"reject", "callback error", "missing verifier"} {
				t.Run(failure, func(t *testing.T) {
					verify := func(context.Context, SASChallenge) (bool, error) { return true, nil }
					refuse := func(context.Context, SASChallenge) (bool, error) { return false, nil }
					if failure == "callback error" {
						refuse = func(context.Context, SASChallenge) (bool, error) { return true, errors.New("verification failed") }
					}
					if failure == "missing verifier" {
						refuse = nil
					}
					dir, e1, e2 := promptTransfer(t, map[string]string{"secret.txt": "secret", "empty/": ""}, nil,
						Options{PAKE: mode, NoPrompt: true, Confirm: true, VerifySAS: refuse}, Options{PAKE: mode, NoPrompt: true, VerifySAS: verify})
					if e1 == nil || e2 == nil {
						t.Fatalf("refusal succeeded: %v / %v", e1, e2)
					}
					if entries, _ := os.ReadDir(dir); len(entries) != 0 {
						t.Fatalf("refusal wrote %v", entries)
					}
				})
			}
		})
	}
}

func TestSASPeerRejectionCancelsPendingVerifier(t *testing.T) {
	for _, mode := range []pakekey.Mode{pakekey.ModeAuto, pakekey.ModeSPAKE2, pakekey.ModePQ} {
		t.Run(string(mode), func(t *testing.T) {
			started, cancelled := make(chan struct{}), make(chan struct{})
			defer func() {
				select {
				case <-cancelled:
				case <-time.After(time.Second):
					t.Error("verifier was not cancelled")
				}
			}()
			_, e1, e2 := promptTransfer(t, map[string]string{"secret.txt": "secret"}, nil,
				Options{PAKE: mode, NoPrompt: true, Confirm: true, VerifySAS: func(ctx context.Context, _ SASChallenge) (bool, error) {
					close(started)
					<-ctx.Done()
					close(cancelled)
					return false, ctx.Err()
				}}, Options{PAKE: mode, NoPrompt: true, VerifySAS: func(context.Context, SASChallenge) (bool, error) { <-started; return false, nil }})
			if e1 == nil || e2 == nil {
				t.Fatalf("refusal succeeded: %v / %v", e1, e2)
			}
		})
	}
}

func TestSASRejectsInvalidMessages(t *testing.T) {
	sessionID := bytes.Repeat([]byte{7}, 32)
	for _, tc := range []struct {
		name  string
		state sasAttemptState
		frame message.Message
	}{
		{"before initialization", sasAttemptState{}, message.Message{Type: message.TypeSASInit, Version: 1}},
		{"wrong version", sasAttemptState{started: true}, message.Message{Type: message.TypeSASInit, Version: 2}},
		{"wrong session", sasAttemptState{started: true, sessionID: sessionID}, message.Message{Type: message.TypeSASInit, Version: 1, Message: sas.Format, Bytes: make([]byte, 32), Bytes2: make([]byte, 32)}},
		{"duplicate init", sasAttemptState{started: true, initialized: true}, message.Message{Type: message.TypeSASInit, Version: 1}},
		{"early reveal", sasAttemptState{started: true}, message.Message{Type: message.TypeSASReveal, Version: 1, Bytes: make([]byte, 32)}},
		{"bad commitment", sasAttemptState{started: true, initialized: true, sessionID: sessionID, peerCommit: make([]byte, 32)}, message.Message{Type: message.TypeSASReveal, Version: 1, Bytes: make([]byte, 32)}},
		{"duplicate reveal", sasAttemptState{started: true, initialized: true, revealed: true}, message.Message{Type: message.TypeSASReveal, Version: 1, Bytes: make([]byte, 32)}},
		{"early result", sasAttemptState{started: true}, message.Message{Type: message.TypeSASResult, Version: 1, Num: 1, Bytes: sessionID}},
		{"duplicate result", sasAttemptState{started: true, revealed: true, peerResult: true}, message.Message{Type: message.TypeSASResult, Version: 1, Num: 1, Bytes: sessionID}},
		{"replayed result", sasAttemptState{started: true, revealed: true, sessionID: sessionID}, message.Message{Type: message.TypeSASResult, Version: 1, Num: 1, Bytes: make([]byte, 32)}},
		{"completed session", sasAttemptState{started: true, complete: true}, message.Message{Type: message.TypeSASResult, Version: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{}
			if err := c.processSASMessage(tc.frame, &transferAttemptState{sas: tc.state}); err == nil {
				t.Fatal("accepted invalid SAS message")
			}
		})
	}
}

func TestSASGateRejectsTransferFrames(t *testing.T) {
	c := &Client{Key: make([]byte, 32)}
	for _, kind := range []message.Type{message.TypeFileInfo, message.TypeRecipientReady, message.TypeTailcatOffer, message.TypeFinished, message.TypeExternalIP} {
		payload, err := message.Encode(c.Key, message.Message{Type: kind})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.processMessage(payload, &transferAttemptState{sas: sasAttemptState{started: true}}); err == nil {
			t.Fatalf("accepted early %s", kind)
		}
	}
	if err := (&Client{Options: Options{Confirm: true}}).beginSAS(nil); err == nil {
		t.Fatal("accepted unsupported peer")
	}
}

func TestSASPendingFailureCannotRetry(t *testing.T) {
	c := &Client{sasPending: true, peerReconnectVersion: ReconnectVersion,
		reconnectVersion: ReconnectVersion, nextReconnectRoom: "previous-room"}
	if c.canRetryTransfer(transferDisconnectError{err: errors.New("disconnected during verification")}, 0) {
		t.Fatal("verification failure was automatically retried")
	}
}

func TestSASLocalApprovalDoesNotActivateTransport(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	control := comm.New(local)
	c := &Client{Key: make([]byte, 32)}
	a := &transferAttemptState{control: control, sas: sasAttemptState{started: true, revealed: true, sessionID: make([]byte, 32)}}
	read := make(chan struct{})
	go func() { _, _ = comm.New(remote).Receive(); close(read) }()
	if err := c.processSASDecision(sasDecision{approved: true}, a); err != nil {
		t.Fatal(err)
	}
	<-read
	if a.sas.complete || c.sasVerified || c.lifecycleSnapshot().ChannelSecured {
		t.Fatal("local approval activated transfer before peer approval")
	}
}

func TestSASSenderApprovingLastSendsManifestWithoutAnotherPeerMessage(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		name := "legacy manifest"
		if chunked {
			name = "chunked manifest"
		}
		t.Run(name, func(t *testing.T) {
			local, remote := net.Pipe()
			defer local.Close()
			defer remote.Close()
			if err := remote.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			control := comm.New(local)
			c := &Client{
				Options: Options{IsSender: true, Confirm: true, Transport: TransportRelay, RelayAddress: "127.0.0.1:1"},
				Key:     make([]byte, 32), stop: newStop(t.Context()),
				conn: []*comm.Comm{control}, filesReady: make(chan struct{}),
				peerInlineMetadata: true, peerChunkedFileInfo: chunked,
				FilesToTransfer: []FileInfo{{Name: "sample.txt", Size: 3, Prepared: true}},
			}
			close(c.filesReady)
			a := &transferAttemptState{
				control: control,
				sas: sasAttemptState{
					started: true, initialized: true, revealed: true,
					peerResult: true, peerApproved: true, sessionID: make([]byte, 32),
				},
			}
			// The receiver has already approved and now only reads. In the
			// inline-metadata path, no other peer message will advance the sender.
			frames := make(chan []message.Type, 1)
			go func() {
				peer := comm.New(remote)
				var kinds []message.Type
				for {
					payload, err := peer.Receive()
					if err != nil {
						frames <- kinds
						return
					}
					m, err := message.Decode(c.Key, payload)
					if err != nil {
						frames <- kinds
						return
					}
					kinds = append(kinds, m.Type)
					if m.Type == message.TypeFileInfo || m.Type == message.TypeFileInfoEnd {
						frames <- kinds
						return
					}
				}
			}()
			if err := c.processSASDecision(sasDecision{approved: true}, a); err != nil {
				t.Fatal(err)
			}
			if !c.lifecycleSnapshot().FileInfoTransferred {
				t.Fatal("sender's final SAS approval did not send the file manifest")
			}
			kinds := <-frames
			last := message.TypeFileInfo
			if chunked {
				last = message.TypeFileInfoEnd
			}
			if len(kinds) < 2 || kinds[0] != message.TypeSASResult || kinds[len(kinds)-1] != last {
				t.Fatalf("frames after approval = %v; want SAS approval followed by a complete manifest", kinds)
			}
		})
	}
}

func TestSASReconnectRequiresFreshComparison(t *testing.T) {
	t.Chdir(t.TempDir())
	var mu sync.Mutex
	counts := make(map[string]int)
	verify := func(_ context.Context, q SASChallenge) (bool, error) {
		mu.Lock()
		counts[q.SessionID]++
		mu.Unlock()
		return true, nil
	}
	err := runReconnectDropTest(t, 0, false, func(sender, receiver *Client) {
		sender.Options.Confirm = true
		sender.Options.VerifySAS, receiver.Options.VerifySAS = verify, verify
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(counts) < 2 {
		t.Fatalf("reconnect reused SAS session: %v", counts)
	}
	for session, count := range counts {
		if count != 2 {
			t.Errorf("session %s was verified %d times, want both peers", session, count)
		}
	}
}
