package croc

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/schollz/croc/v11/src/message"
	"github.com/schollz/croc/v11/src/sas"
)

// SASChallenge is a human comparison of this PAKE session, not file consent.
// VerifySAS must return when ctx ends. Missing verifiers and errors refuse.
type SASChallenge struct {
	Format    string
	SessionID string
	Words     [2]string
}

type sasDecision struct {
	approved bool
	err      error
}

// Only the control owner mutates this state. The verifier goroutine posts a
// decision to the attempt; it never writes to the control connection.
type sasAttemptState struct {
	root, sessionID, nonce, peerCommit                                []byte
	started, complete, initialized, revealed, peerResult, localResult bool
	peerConfirm, peerApproved, localApproved                          bool
	timer                                                             *time.Timer
	cancel                                                            context.CancelFunc
}

func (s *sasAttemptState) close() {
	if s.timer != nil {
		s.timer.Stop()
	}
	if s.cancel != nil {
		s.cancel()
	}
	clear(s.root)
	clear(s.nonce)
}

func (c *Client) sasRoles() (local, peer string) {
	if c.Options.IsSender {
		return "sender", "receiver"
	}
	return "receiver", "sender"
}

func (c *Client) beginSAS(a *transferAttemptState) error {
	if !c.peerSAS {
		if c.Options.Confirm {
			return errors.New("--confirm requires SAS support; upgrade both croc clients")
		}
		return c.activateSecureChannel(a)
	}
	if a == nil {
		return errors.New("SAS transfer attempt is missing")
	}
	s := &a.sas
	if s.started || len(s.root) != 32 || len(s.sessionID) != 32 {
		return errors.New("invalid SAS initialization")
	}
	s.started = true
	c.sasPending = true
	s.nonce = make([]byte, 32)
	if _, err := rand.Read(s.nonce); err != nil {
		return fmt.Errorf("SAS randomness: %w", err)
	}
	role, _ := c.sasRoles()
	commit, err := sas.Commitment(s.sessionID, role, c.Options.Confirm, s.nonce)
	if err != nil {
		return err
	}
	s.timer = time.AfterFunc(30*time.Second, func() { a.report(errors.New("SAS initialization/reveal timed out")) })
	return message.Send(a.control, c.Key, message.Message{
		Type: message.TypeSASInit, Version: sas.Version, Message: sas.Format,
		Bytes: commit, Bytes2: s.sessionID, Num: int(sas.Flag(c.Options.Confirm)[0]),
	})
}

func (c *Client) processSASMessage(m message.Message, a *transferAttemptState) error {
	if a == nil || !a.sas.started || a.sas.complete || m.Version != sas.Version {
		return errors.New("unexpected SAS message or version")
	}
	s := &a.sas
	switch m.Type {
	case message.TypeSASInit:
		if s.initialized || len(m.Bytes) != 32 || !hmac.Equal(m.Bytes2, s.sessionID) || m.Message != sas.Format || (m.Num != 0 && m.Num != 1) {
			return errors.New("invalid or duplicate SAS initialization")
		}
		s.initialized, s.peerConfirm, s.peerCommit = true, m.Num == 1, append([]byte(nil), m.Bytes...)
		if !c.Options.Confirm && !s.peerConfirm {
			s.complete = true
			c.sasPending = false
			s.close()
			return c.activateSecureChannel(a)
		}
		return message.Send(a.control, c.Key, message.Message{Type: message.TypeSASReveal, Version: sas.Version, Bytes: s.nonce})
	case message.TypeSASReveal:
		if !s.initialized || s.revealed || len(m.Bytes) != 32 {
			return errors.New("unexpected SAS reveal")
		}
		_, peer := c.sasRoles()
		commit, err := sas.Commitment(s.sessionID, peer, s.peerConfirm, m.Bytes)
		if err != nil || !hmac.Equal(commit, s.peerCommit) {
			return errors.New("SAS commitment mismatch")
		}
		s.revealed = true
		s.timer.Stop()
		receiverNonce, senderNonce, receiverConfirm, senderConfirm := s.nonce, m.Bytes, c.Options.Confirm, s.peerConfirm
		if c.Options.IsSender {
			receiverNonce, senderNonce, receiverConfirm, senderConfirm = m.Bytes, s.nonce, s.peerConfirm, c.Options.Confirm
		}
		hash, err := sas.Hash(s.root, s.sessionID, receiverConfirm, senderConfirm, receiverNonce, senderNonce)
		if err != nil {
			return err
		}
		words, err := sas.Words(hash)
		clear(hash)
		clear(s.root)
		clear(s.nonce)
		if err != nil {
			return err
		}
		c.clearReceiveStatus()
		if c.Options.VerifySAS == nil {
			return errors.New("SAS verification requires a VerifySAS callback")
		}
		ctx, cancel := context.WithCancel(a.ctx)
		s.cancel = cancel
		challenge := SASChallenge{Format: sas.Format, SessionID: hex.EncodeToString(s.sessionID), Words: words}
		c.emit(PromptEvent{Type: "prompt", Kind: "verify", Words: words[:]})
		go func() {
			approved, err := c.Options.VerifySAS(ctx, challenge)
			select {
			case a.sasDecisions <- sasDecision{approved, err}:
			case <-ctx.Done():
			}
		}()
		return nil
	case message.TypeSASResult:
		if !s.revealed || s.peerResult || !hmac.Equal(m.Bytes, s.sessionID) || (m.Num != 0 && m.Num != 1) {
			return errors.New("unexpected SAS result")
		}
		s.peerResult, s.peerApproved = true, m.Num == 1
		if !s.peerApproved {
			return errors.New("peer refused SAS verification")
		}
		return c.finishSAS(a)
	}
	return errors.New("unknown SAS message")
}

func (c *Client) processSASDecision(d sasDecision, a *transferAttemptState) error {
	s := &a.sas
	if !s.revealed || s.complete || s.localResult {
		return errors.New("unexpected SAS decision")
	}
	s.localResult, s.localApproved = true, d.approved && d.err == nil
	if err := message.Send(a.control, c.Key, message.Message{Type: message.TypeSASResult,
		Version: sas.Version, Bytes: s.sessionID, Num: int(sas.Flag(s.localApproved)[0])}); err != nil {
		return err
	}
	if !s.localApproved {
		return errors.New("SAS verification refused")
	}
	if err := c.finishSAS(a); err != nil {
		return err
	}
	// Local approvals are control-loop events too. Unlike peer messages they
	// do not pass through processMessage's updateState call. In particular,
	// an inline-metadata sender approving last must send its manifest now;
	// the receiver has no further message to send until it gets that manifest.
	return c.updateState(a)
}

func (c *Client) finishSAS(a *transferAttemptState) error {
	s := &a.sas
	if !s.localApproved || !s.peerApproved {
		return nil
	}
	s.complete, c.sasVerified, c.sasPending = true, true, false
	s.close()
	return c.activateSecureChannel(a)
}
