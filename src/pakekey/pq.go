package pakekey

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/schollz/pqpake"
	"golang.org/x/crypto/hkdf"
)

const (
	// PQProtocolVersion is specific to the PQ peer-transfer handshake. The
	// discovery/SSH/legacy ProtocolVersion is deliberately unchanged.
	PQProtocolVersion = 3
	PQSuite           = "cpaceoquake-p384-mlbuaskem1024"
	PQNonceSize       = 32
)

// PQFrame is the complete authenticated setup frame. All fields, including
// ordered feature advertisements, enter the final key schedule.
type PQFrame struct {
	Version  int
	Step     int
	Suite    string
	Nonce    []byte
	Payload  []byte
	Features []string
}

func (f PQFrame) clone() PQFrame {
	f.Nonce = bytes.Clone(f.Nonce)
	f.Payload = bytes.Clone(f.Payload)
	f.Features = append([]string(nil), f.Features...)
	return f
}
func (f PQFrame) validate(step int) error {
	lengths := [...]int{0, 99, 1759, 1600}
	if step < 1 || step > 3 || f.Version != PQProtocolVersion || f.Step != step || f.Suite != PQSuite || len(f.Nonce) != PQNonceSize || len(f.Payload) != lengths[step] {
		return errors.New("invalid PQ handshake frame")
	}
	if len(f.Features) > 32 || (step == 3 && len(f.Features) != 0) {
		return errors.New("invalid PQ feature advertisement")
	}
	for _, feature := range f.Features {
		if len(feature) == 0 || len(feature) > 64 {
			return errors.New("invalid PQ feature")
		}
		for _, b := range []byte(feature) {
			if b < 0x21 || b > 0x7e {
				return errors.New("invalid PQ feature")
			}
		}
	}
	return nil
}
func pqInt(n int) []byte { return binary.LittleEndian.AppendUint64(nil, uint64(n)) }
func (f PQFrame) transcript() []byte {
	features := make([][]byte, len(f.Features))
	for i, s := range f.Features {
		features[i] = []byte(s)
	}
	return frame([]byte("pake"), pqInt(f.Version), pqInt(f.Step), []byte(f.Suite), f.Nonce, f.Payload, frame(features...))
}
func pqPublicContext(purpose, room string, nonce []byte) ([]byte, error) {
	if purpose != PurposeTransfer && purpose != PurposeLocalProbe && purpose != PurposeSSH {
		return nil, fmt.Errorf("unsupported PAKE purpose %q", purpose)
	}
	if room == "" || len(nonce) != PQNonceSize {
		return nil, errors.New("incomplete PQ session context")
	}
	session := frame([]byte("croc/pq/session/v3"), pqInt(PQProtocolVersion), []byte(PQSuite), []byte(room), []byte(purpose), nonce)
	a := frame([]byte("croc/pq/participant/v3"), []byte("receiver"))
	b := frame([]byte("croc/pq/participant/v3"), []byte("sender"))
	return pqpake.EncodePublicContext(session, a, b)
}

// DerivePQ binds the final PAKE result to all three setup frames and derives
// independent traffic, mutual-confirmation, and SAS keys. Intermediate CPace
// material never leaves pqpake or authenticates any croc message.
func DerivePQ(result pqpake.Result, purpose, room string, frames [3]PQFrame) (Keys, error) {
	defer clear(result.Key[:])
	for i, f := range frames {
		if err := f.validate(i + 1); err != nil {
			return Keys{}, err
		}
		if !bytes.Equal(f.Nonce, frames[0].Nonce) {
			return Keys{}, errors.New("PQ session nonce changed")
		}
	}
	context, err := pqPublicContext(purpose, room, frames[0].Nonce)
	if err != nil {
		return Keys{}, err
	}
	transcript := frame([]byte("croc/pq/channel/v3"), context, frames[0].transcript(), frames[1].transcript(), frames[2].transcript(), result.TranscriptHash[:])
	material := make([]byte, 96)
	defer clear(material)
	if _, err = io.ReadFull(hkdf.New(sha256.New, result.Key[:], frames[0].Nonce, transcript), material); err != nil {
		return Keys{}, err
	}
	root := make([]byte, 32)
	if _, err = io.ReadFull(hkdf.New(sha256.New, result.Key[:], frames[0].Nonce, frame([]byte("croc/sas/root/pq/v3"), transcript)), root); err != nil {
		return Keys{}, err
	}
	id := sha256.Sum256(transcript)
	return Keys{EncryptionKey: bytes.Clone(material[:32]), ConfirmationA: confirmationTag(material[32:64], transcript), ConfirmationB: confirmationTag(material[64:96], transcript), SASRoot: root, SessionID: bytes.Clone(id[:])}, nil
}

type PQInitiator struct {
	mu            sync.Mutex
	state         *pqpake.Initiator
	purpose, room string
	first         PQFrame
}
type PQResponder struct {
	mu            sync.Mutex
	state         *pqpake.Responder
	purpose, room string
	frames        [3]PQFrame
}

// StartPQ creates a fresh receiver nonce and returns setup frame 1.
func StartPQ(password []byte, purpose, room string, features []string) (*PQInitiator, PQFrame, error) {
	nonce := make([]byte, PQNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, PQFrame{}, err
	}
	context, err := pqPublicContext(purpose, room, nonce)
	if err != nil {
		return nil, PQFrame{}, err
	}
	state, payload, err := pqpake.CPaceOQUAKEP384MLKEM1024.Start(password, context, nil)
	if err != nil {
		return nil, PQFrame{}, err
	}
	first := PQFrame{Version: PQProtocolVersion, Step: 1, Suite: PQSuite, Nonce: nonce, Payload: payload, Features: append([]string(nil), features...)}
	if err = first.validate(1); err != nil {
		state.Destroy()
		return nil, PQFrame{}, err
	}
	return &PQInitiator{state: state, purpose: purpose, room: room, first: first.clone()}, first, nil
}

// RespondPQ accepts frame 1 and returns sender setup frame 2.
func RespondPQ(password []byte, purpose, room string, first PQFrame, features []string) (*PQResponder, PQFrame, error) {
	if err := first.validate(1); err != nil {
		return nil, PQFrame{}, err
	}
	first = first.clone()
	context, err := pqPublicContext(purpose, room, first.Nonce)
	if err != nil {
		return nil, PQFrame{}, err
	}
	state, payload, err := pqpake.CPaceOQUAKEP384MLKEM1024.Respond(password, context, nil, first.Payload)
	if err != nil {
		return nil, PQFrame{}, err
	}
	second := PQFrame{Version: PQProtocolVersion, Step: 2, Suite: PQSuite, Nonce: bytes.Clone(first.Nonce), Payload: payload, Features: append([]string(nil), features...)}
	if err = second.validate(2); err != nil {
		state.Destroy()
		return nil, PQFrame{}, err
	}
	return &PQResponder{state: state, purpose: purpose, room: room, frames: [3]PQFrame{first, second.clone()}}, second, nil
}

// Finish consumes the receiver state, returning frame 3 and provisional keys.
// The caller must exchange and check BOTH final-key confirmation tags.
func (s *PQInitiator) Finish(second PQFrame) (PQFrame, Keys, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == nil {
		return PQFrame{}, Keys{}, pqpake.ErrState
	}
	state := s.state
	s.state = nil
	defer state.Destroy()
	if err := second.validate(2); err != nil {
		return PQFrame{}, Keys{}, err
	}
	second = second.clone()
	if !bytes.Equal(s.first.Nonce, second.Nonce) {
		return PQFrame{}, Keys{}, errors.New("PQ session nonce changed")
	}
	result, payload, err := state.Finish(second.Payload)
	if err != nil {
		return PQFrame{}, Keys{}, err
	}
	defer clear(result.Key[:])
	third := PQFrame{Version: PQProtocolVersion, Step: 3, Suite: PQSuite, Nonce: bytes.Clone(s.first.Nonce), Payload: payload}
	keys, err := DerivePQ(result, s.purpose, s.room, [3]PQFrame{s.first, second, third})
	return third, keys, err
}

// Finish consumes the sender state and derives provisional keys from frame 3.
func (s *PQResponder) Finish(third PQFrame) (Keys, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == nil {
		return Keys{}, pqpake.ErrState
	}
	state := s.state
	s.state = nil
	defer state.Destroy()
	if err := third.validate(3); err != nil {
		return Keys{}, err
	}
	third = third.clone()
	if !bytes.Equal(s.frames[0].Nonce, third.Nonce) {
		return Keys{}, errors.New("PQ session nonce changed")
	}
	result, err := state.Finish(third.Payload)
	if err != nil {
		return Keys{}, err
	}
	defer clear(result.Key[:])
	s.frames[2] = third
	return DerivePQ(result, s.purpose, s.room, s.frames)
}
func (s *PQInitiator) Destroy() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != nil {
		s.state.Destroy()
		s.state = nil
	}
}
func (s *PQResponder) Destroy() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != nil {
		s.state.Destroy()
		s.state = nil
	}
}
