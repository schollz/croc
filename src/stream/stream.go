// Package stream implements croc's authenticated, ordered streaming protocol v1.
// It operates on any reliable byte stream, including net.Conn and QUIC streams.
// See src/docs/STREAMING.md for the wire format and key/transport requirements.
package stream

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// KeySize is the required size of a fresh, directional transfer key in bytes.
	KeySize = 32
	// MaxPayloadSize bounds each frame's plaintext and receiver allocation.
	MaxPayloadSize = 32 * 1024

	magic           = "crocstr\x01"
	saltSize        = 32
	preambleSize    = len(magic) + saltSize
	frameHeaderSize = 12
	// Reserve the last invocation for FIN and bound AES-GCM use per derived key.
	maxFrames = uint64(1) << 32
)

var (
	// ErrKeySize indicates an invalid directional transfer key length.
	ErrKeySize = errors.New("stream: key must be 32 bytes")
	// ErrProtocol indicates an unsupported magic or protocol version.
	ErrProtocol = errors.New("stream: invalid protocol header")
	// ErrSequence indicates a missing, replayed or reordered frame.
	ErrSequence = errors.New("stream: unexpected frame sequence (replay or reordering)")
	// ErrSequenceExhausted indicates the per-stream GCM invocation limit.
	ErrSequenceExhausted = errors.New("stream: frame sequence exhausted")
	// ErrFrameTooLarge indicates a plaintext length exceeding MaxPayloadSize.
	ErrFrameTooLarge = errors.New("stream: frame payload too large")
	// ErrAuthentication indicates a wrong key or modified frame.
	ErrAuthentication = errors.New("stream: frame authentication failed")
	// ErrClosed indicates a Write after a successful Close.
	ErrClosed = errors.New("stream: writer closed")
)

// Writer encrypts and writes frames without buffering until Close. A Write larger
// than MaxPayloadSize is split into frames. It must not be used concurrently.
type Writer struct {
	dst      io.Writer
	aead     cipher.AEAD
	preamble [preambleSize]byte
	started  bool
	seq      uint64
	buf      []byte
	closed   bool
	err      error
}

// NewWriter prepares a stream using a fresh random salt. It does no I/O until
// Write or Close, so peers can construct both ends of an unbuffered net.Pipe.
// key must be a fresh directional transfer key, never the PAKE password itself.
func NewWriter(dst io.Writer, key []byte) (*Writer, error) {
	if len(key) != KeySize {
		return nil, ErrKeySize
	}
	w := &Writer{dst: dst}
	copy(w.preamble[:], magic)
	if _, err := io.ReadFull(rand.Reader, w.preamble[len(magic):]); err != nil {
		return nil, fmt.Errorf("stream: generate salt: %w", err)
	}
	aead, err := newAEAD(key, w.preamble[len(magic):])
	if err != nil {
		return nil, err
	}
	w.aead = aead
	return w, nil
}

// Write sends p immediately, returning the number of plaintext bytes whose
// complete frames were written. An I/O error is terminal; do not retry that
// stream because a partial frame may already have reached the peer.
func (w *Writer) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	if w.closed {
		return 0, ErrClosed
	}
	n := 0
	for len(p) > 0 {
		if w.seq >= maxFrames-1 {
			return n, ErrSequenceExhausted
		}
		size := min(len(p), MaxPayloadSize)
		if err := w.writeFrame(p[:size]); err != nil {
			w.err = err
			return n, err
		}
		n += size
		p = p[size:]
	}
	return n, nil
}

// Close sends an authenticated, empty FIN frame. It is idempotent after success
// and does not close the underlying transport. Call it only after source EOF;
// on source failure, abort the transport instead of signaling successful EOF.
func (w *Writer) Close() error {
	if w.err != nil {
		return w.err
	}
	if w.closed {
		return nil
	}
	if err := w.writeFrame(nil); err != nil {
		w.err = err
		return err
	}
	w.closed = true
	return nil
}

func (w *Writer) writeFrame(p []byte) error {
	if !w.started {
		if err := writeFull(w.dst, w.preamble[:]); err != nil {
			return fmt.Errorf("stream: write preamble: %w", err)
		}
		w.started = true
	}
	if w.buf == nil {
		w.buf = make([]byte, frameHeaderSize, frameHeaderSize+MaxPayloadSize+w.aead.Overhead())
	}
	header := w.buf[:frameHeaderSize]
	binary.BigEndian.PutUint64(header[:8], w.seq)
	binary.BigEndian.PutUint32(header[8:], uint32(len(p)))
	var nonce [12]byte
	copy(nonce[4:], header[:8])
	frame := w.aead.Seal(header, nonce[:], p, header[:8])
	if err := writeFull(w.dst, frame); err != nil {
		return fmt.Errorf("stream: write frame %d: %w", w.seq, err)
	}
	w.seq++
	return nil
}

// Reader authenticates complete frames before releasing any plaintext. It
// returns io.EOF only for an authenticated FIN; transport EOF is truncation.
// A Reader must not be used concurrently. All non-nil errors are terminal.
type Reader struct {
	src     io.Reader
	key     [KeySize]byte
	aead    cipher.AEAD
	seq     uint64
	buf     []byte
	pending []byte
	err     error
}

// NewReader prepares to read a stream with the same directional transfer key
// supplied to NewWriter. It performs no I/O until Read is called.
func NewReader(src io.Reader, key []byte) (*Reader, error) {
	if len(key) != KeySize {
		return nil, ErrKeySize
	}
	r := &Reader{src: src}
	copy(r.key[:], key)
	return r, nil
}

// Read releases authenticated plaintext as soon as one frame has arrived.
func (r *Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.err != nil {
		return 0, r.err
	}
	if len(r.pending) == 0 {
		if err := r.readFrame(); err != nil {
			r.err = err
			return 0, err
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *Reader) readFrame() error {
	if r.aead == nil {
		var preamble [preambleSize]byte
		if err := readFull(r.src, preamble[:]); err != nil {
			return fmt.Errorf("stream: read preamble: %w", err)
		}
		if !bytes.Equal(preamble[:len(magic)], []byte(magic)) {
			return ErrProtocol
		}
		aead, err := newAEAD(r.key[:], preamble[len(magic):])
		clear(r.key[:])
		if err != nil {
			return err
		}
		r.aead = aead
		r.buf = make([]byte, MaxPayloadSize+r.aead.Overhead())
	}
	var header [frameHeaderSize]byte
	if err := readFull(r.src, header[:]); err != nil {
		return fmt.Errorf("stream: read frame header: %w", err)
	}
	seq := binary.BigEndian.Uint64(header[:8])
	if seq != r.seq {
		return fmt.Errorf("%w: got %d, want %d", ErrSequence, seq, r.seq)
	}
	size := binary.BigEndian.Uint32(header[8:])
	if size > MaxPayloadSize {
		return fmt.Errorf("%w: %d", ErrFrameTooLarge, size)
	}
	if seq >= maxFrames || (seq == maxFrames-1 && size != 0) {
		return ErrSequenceExhausted
	}
	body := r.buf[:int(size)+r.aead.Overhead()]
	if err := readFull(r.src, body); err != nil {
		return fmt.Errorf("stream: read frame body: %w", err)
	}
	var nonce [12]byte
	copy(nonce[4:], header[:8])
	plaintext, err := r.aead.Open(body[:0], nonce[:], body, header[:8])
	if err != nil {
		return ErrAuthentication
	}
	r.seq++
	if len(plaintext) == 0 {
		return io.EOF
	}
	r.pending = plaintext
	return nil
}

func newAEAD(key, salt []byte) (cipher.AEAD, error) {
	// HMAC-SHA256 is a PRF: a domain-separated, random salt derives an independent
	// AES key for each stream, so restarting the sequence cannot reuse a nonce.
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("croc/stream/v1/aes-256-gcm\x00"))
	_, _ = mac.Write(salt)
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func readFull(src io.Reader, p []byte) error {
	_, err := io.ReadFull(src, p)
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func writeFull(dst io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := dst.Write(p)
		if n < 0 || n > len(p) {
			return io.ErrShortWrite
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
