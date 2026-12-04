package stream

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"testing/iotest"
	"time"
)

var testKey = bytes.Repeat([]byte{0x42}, KeySize)

func encodeStream(t *testing.T, chunks ...[]byte) []byte {
	t.Helper()
	var wire bytes.Buffer
	w, err := NewWriter(&wire, testKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, chunk := range chunks {
		if n, err := w.Write(chunk); err != nil || n != len(chunk) {
			t.Fatalf("Write = %d, %v; want %d, nil", n, err, len(chunk))
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return wire.Bytes()
}

func decodeStream(t *testing.T, wire, key []byte) ([]byte, error) {
	t.Helper()
	r, err := NewReader(bytes.NewReader(wire), key)
	if err != nil {
		t.Fatal(err)
	}
	return io.ReadAll(r)
}

func splitFrames(t *testing.T, wire []byte) [][]byte {
	t.Helper()
	var frames [][]byte
	for rest := wire[preambleSize:]; len(rest) > 0; {
		size := frameHeaderSize + int(binary.BigEndian.Uint32(rest[8:12])) + 16
		if size > len(rest) {
			t.Fatal("incomplete test frame")
		}
		frames = append(frames, bytes.Clone(rest[:size]))
		rest = rest[size:]
	}
	return frames
}

func TestRoundTrip(t *testing.T) {
	for _, size := range []int{0, 1, MaxPayloadSize, MaxPayloadSize + 1, 3*MaxPayloadSize + 13} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			data := make([]byte, size)
			if _, err := rand.Read(data); err != nil {
				t.Fatal(err)
			}
			wire := encodeStream(t, data)
			r, err := NewReader(iotest.OneByteReader(bytes.NewReader(wire)), testKey)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("round trip: got %d bytes, err %v; want %d identical bytes", len(got), err, size)
			}
			if n, err := r.Read(make([]byte, 1)); n != 0 || err != io.EOF {
				t.Fatalf("Read after FIN = %d, %v", n, err)
			}
		})
	}
}

func TestRejectReplayAndReordering(t *testing.T) {
	wire := encodeStream(t, []byte("alpha"), []byte("beta"))
	frames := splitFrames(t, wire)
	for _, tc := range []struct {
		name   string
		order  []int
		prefix string
	}{
		{"reordered", []int{1, 0, 2}, ""},
		{"replayed", []int{0, 0, 1, 2}, "alpha"},
		{"missing", []int{0, 2}, "alpha"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := bytes.Clone(wire[:preambleSize])
			for _, i := range tc.order {
				mutated = append(mutated, frames[i]...)
			}
			got, err := decodeStream(t, mutated, testKey)
			if !errors.Is(err, ErrSequence) || string(got) != tc.prefix {
				t.Fatalf("ReadAll = %q, %v; want %q, ErrSequence", got, err, tc.prefix)
			}
		})
	}
}

func TestWireVector(t *testing.T) {
	// Generated independently using .NET HMACSHA256 and AesGcm, not this codec.
	// Key = 00..1f; salt = 20..3f; DATA(seq=0,"hello"), FIN(seq=1).
	const vector = "63726f6373747201" +
		"202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f" +
		"00000000000000000000000535583314daf354442593cd7c2e01724779bfe221b1" +
		"000000000000000100000000b6d0ca45c3662064403fad3a61f3a0b0"
	wire, err := hex.DecodeString(vector)
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, KeySize)
	for i := range key {
		key[i] = byte(i)
	}
	if got, err := decodeStream(t, wire, key); err != nil || string(got) != "hello" {
		t.Fatalf("wire vector = %q, %v", got, err)
	}
	// Fix the writer's salt to check the other direction against the same vector.
	var dst bytes.Buffer
	w, err := NewWriter(&dst, key)
	if err != nil {
		t.Fatal(err)
	}
	copy(w.preamble[:], wire[:preambleSize])
	w.aead, err = newAEAD(key, w.preamble[len(magic):])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(dst.Bytes(), wire) {
		t.Fatalf("writer vector = %x; want %x", dst.Bytes(), wire)
	}
}

func TestFINMustAuthenticate(t *testing.T) {
	wire := encodeStream(t, []byte("payload"))
	wire[len(wire)-1] ^= 1
	got, err := decodeStream(t, wire, testKey)
	if string(got) != "payload" || !errors.Is(err, ErrAuthentication) {
		t.Fatalf("modified FIN: got %q, %v; want authenticated payload then error", got, err)
	}
}

func TestRejectTampering(t *testing.T) {
	wire := encodeStream(t, []byte("secret"))
	for _, tc := range []struct {
		name string
		edit func([]byte)
		want error
	}{
		{"version", func(b []byte) { b[len(magic)-1]++ }, ErrProtocol},
		{"salt", func(b []byte) { b[len(magic)] ^= 1 }, ErrAuthentication},
		{"payload", func(b []byte) { b[preambleSize+frameHeaderSize] ^= 1 }, ErrAuthentication},
		{"tag", func(b []byte) { b[preambleSize+frameHeaderSize+6] ^= 1 }, ErrAuthentication},
		{"length", func(b []byte) { binary.BigEndian.PutUint32(b[preambleSize+8:], 5) }, ErrAuthentication},
		{"forged-fin", func(b []byte) { binary.BigEndian.PutUint32(b[preambleSize+8:], 0) }, ErrAuthentication},
		{"oversized", func(b []byte) { binary.BigEndian.PutUint32(b[preambleSize+8:], MaxPayloadSize+1) }, ErrFrameTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := bytes.Clone(wire)
			tc.edit(mutated)
			got, err := decodeStream(t, mutated, testKey)
			if !errors.Is(err, tc.want) || len(got) != 0 {
				t.Fatalf("ReadAll = %q, %v; want no plaintext, %v", got, err, tc.want)
			}
		})
	}
	wrongKey := bytes.Repeat([]byte{0x24}, KeySize)
	if got, err := decodeStream(t, wire, wrongKey); !errors.Is(err, ErrAuthentication) || len(got) != 0 {
		t.Fatalf("wrong key: got %q, %v", got, err)
	}
}

func TestSequenceCannotBeRelabeled(t *testing.T) {
	wire := encodeStream(t, []byte("first"), []byte("second"))
	frames := splitFrames(t, wire)
	// An attacker relabels the second frame to the expected first sequence.
	binary.BigEndian.PutUint64(frames[1][:8], 0)
	mutated := append(bytes.Clone(wire[:preambleSize]), frames[1]...)
	if got, err := decodeStream(t, mutated, testKey); !errors.Is(err, ErrAuthentication) || len(got) != 0 {
		t.Fatalf("relabeled frame: got %q, %v", got, err)
	}
}

func TestRejectTruncationAtEveryByte(t *testing.T) {
	wire := encodeStream(t, []byte("payload"))
	for cut := 0; cut < len(wire); cut++ {
		if _, err := decodeStream(t, wire[:cut], testKey); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("cut at byte %d: got %v; want unexpected EOF", cut, err)
		}
	}
}

func TestReaderFailureIsTerminal(t *testing.T) {
	wire := encodeStream(t, []byte("secret"))
	wire[preambleSize+frameHeaderSize] ^= 1
	r, err := NewReader(bytes.NewReader(wire), testKey)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	for range 2 {
		if n, err := r.Read(buf); n != 0 || !errors.Is(err, ErrAuthentication) {
			t.Fatalf("Read = %d, %v; want terminal authentication error", n, err)
		}
	}
}

type shortWriter struct {
	bytes.Buffer
}

func (w *shortWriter) Write(p []byte) (int, error) {
	return w.Buffer.Write(p[:min(len(p), 7)])
}

func TestShortWritesAndClose(t *testing.T) {
	var dst shortWriter
	w, err := NewWriter(&dst, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if dst.Len() != 0 {
		t.Fatal("constructor performed I/O")
	}
	if n, err := w.Write(nil); n != 0 || err != nil || dst.Len() != 0 {
		t.Fatalf("empty Write = %d, %v; emitted %d bytes", n, err, dst.Len())
	}
	if _, err := w.Write([]byte("payload")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	length := dst.Len()
	if err := w.Close(); err != nil || dst.Len() != length {
		t.Fatalf("second Close = %v; size changed from %d to %d", err, length, dst.Len())
	}
	if n, err := w.Write([]byte("late")); n != 0 || !errors.Is(err, ErrClosed) {
		t.Fatalf("Write after Close = %d, %v", n, err)
	}
	got, err := decodeStream(t, dst.Bytes(), testKey)
	if err != nil || string(got) != "payload" {
		t.Fatalf("short writes round trip = %q, %v", got, err)
	}
}

type failingWriter struct {
	remaining int
	calls     int
	err       error
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.calls++
	n := min(w.remaining, len(p))
	w.remaining -= n
	if n < len(p) {
		return n, w.err
	}
	return n, nil
}

func TestWriteFailureIsTerminal(t *testing.T) {
	failure := errors.New("broken transport")
	for _, limit := range []int{0, preambleSize + 3, preambleSize + frameHeaderSize + MaxPayloadSize + 16 + 3} {
		dst := &failingWriter{remaining: limit, err: failure}
		w, err := NewWriter(dst, testKey)
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		if limit > preambleSize+frameHeaderSize+MaxPayloadSize+16 {
			want = MaxPayloadSize
		}
		if n, err := w.Write(make([]byte, MaxPayloadSize+1)); n != want || !errors.Is(err, failure) {
			t.Fatalf("limit %d: Write = %d, %v; want %d, failure", limit, n, err, want)
		}
		calls := dst.calls
		if _, err := w.Write([]byte("retry")); !errors.Is(err, failure) {
			t.Fatalf("retry = %v", err)
		}
		if err := w.Close(); !errors.Is(err, failure) || dst.calls != calls {
			t.Fatalf("Close = %v; I/O retried after failure", err)
		}
	}
	// A writer returning (0, nil) must not cause a busy loop.
	w, err := NewWriter(&failingWriter{}, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("payload")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("zero-progress write = %v", err)
	}
}

func TestKeyValidation(t *testing.T) {
	for _, size := range []int{0, 16, 31, 33} {
		if _, err := NewWriter(io.Discard, make([]byte, size)); !errors.Is(err, ErrKeySize) {
			t.Fatalf("NewWriter key size %d: %v", size, err)
		}
		if _, err := NewReader(bytes.NewReader(nil), make([]byte, size)); !errors.Is(err, ErrKeySize) {
			t.Fatalf("NewReader key size %d: %v", size, err)
		}
	}
}

func TestIndependentStreamsCannotMixFrames(t *testing.T) {
	first := encodeStream(t, []byte("first"))
	second := encodeStream(t, []byte("second"))
	if bytes.Equal(first[:preambleSize], second[:preambleSize]) {
		t.Fatal("independent writers reused the same salt")
	}
	mutated := append(bytes.Clone(first[:preambleSize]), second[preambleSize:]...)
	if got, err := decodeStream(t, mutated, testKey); !errors.Is(err, ErrAuthentication) || len(got) != 0 {
		t.Fatalf("mixed streams: got %q, %v", got, err)
	}
}

func TestFrameLimitReservesFIN(t *testing.T) {
	var dst bytes.Buffer
	w, err := NewWriter(&dst, testKey)
	if err != nil {
		t.Fatal(err)
	}
	w.seq = maxFrames - 2
	if _, err := w.Write([]byte("last data")); err != nil {
		t.Fatal(err)
	}
	if n, err := w.Write([]byte("too much")); n != 0 || !errors.Is(err, ErrSequenceExhausted) {
		t.Fatalf("limit: Write = %d, %v", n, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(bytes.NewReader(dst.Bytes()), testKey)
	if err != nil {
		t.Fatal(err)
	}
	r.seq = maxFrames - 2
	if got, err := io.ReadAll(r); err != nil || string(got) != "last data" {
		t.Fatalf("last frames: got %q, %v", got, err)
	}
}

func pipePair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	sender, receiver := net.Pipe()
	t.Cleanup(func() { _ = sender.Close(); _ = receiver.Close() })
	for _, conn := range []net.Conn{sender, receiver} {
		if err := conn.SetDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	return sender, receiver
}

func TestPlaintextArrivesBeforeSenderFinishes(t *testing.T) {
	sender, receiver := pipePair(t)
	w, err := NewWriter(sender, testKey)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(receiver, testKey)
	if err != nil {
		t.Fatal(err)
	}
	finish := make(chan struct{})
	t.Cleanup(func() { close(finish) })
	done := make(chan error, 1)
	go func() {
		if _, err := w.Write([]byte("live")); err != nil {
			done <- err
			return
		}
		<-finish
		done <- w.Close()
	}()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(r, buf); err != nil || string(buf) != "live" {
		t.Fatalf("live Read = %q, %v", buf, err)
	}
	select {
	case err := <-done:
		t.Fatalf("sender finished before test allowed FIN: %v", err)
	default:
	}
	finish <- struct{}{}
	if rest, err := io.ReadAll(r); err != nil || len(rest) != 0 {
		t.Fatalf("FIN: got %q, %v", rest, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNetPipe100MiBRandom(t *testing.T) {
	const size = int64(100 * 1024 * 1024)
	sender, receiver := pipePair(t)
	w, err := NewWriter(sender, testKey)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(receiver, testKey)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		n   int64
		sum []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer sender.Close()
		hash := sha256.New()
		n, err := io.CopyN(io.MultiWriter(w, hash), rand.Reader, size)
		if err == nil {
			err = w.Close()
		}
		done <- result{n: n, sum: hash.Sum(nil), err: err}
	}()
	hash := sha256.New()
	n, err := io.Copy(hash, r)
	if err != nil {
		t.Fatal(err)
	}
	sent := <-done
	if sent.err != nil || sent.n != size || n != size || !bytes.Equal(hash.Sum(nil), sent.sum) {
		t.Fatalf("100 MiB transfer: sent %d, received %d, sender err %v, SHA-256 match %v", sent.n, n, sent.err, bytes.Equal(hash.Sum(nil), sent.sum))
	}
}
