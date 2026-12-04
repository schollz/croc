package stream

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"testing"
)

func keyVectorInputs() ([]byte, KeyContext) {
	key := make([]byte, KeySize)
	sessionID := make([]byte, SessionIDSize)
	transferID := make([]byte, TransferIDSize)
	for i := range key {
		key[i] = byte(i)
		sessionID[i] = byte(i + 32)
	}
	for i := range transferID {
		transferID[i] = byte(i + 64)
	}
	return key, KeyContext{
		SessionID: sessionID, TransferID: transferID, Direction: DirectionSenderToReceiver,
	}
}

func TestDeriveKeyVectors(t *testing.T) {
	// RFC 5869 Extract+Expand calculated independently with .NET HMACSHA256.
	// IKM=00..1f, salt=20..3f, transfer ID=40..4f, direction=01.
	// Each variant changes only the named input relative to the base vector.
	for _, tc := range []struct {
		name string
		want string
	}{
		{"base", "3d0ca314b2785532e08c1c6ef7a72ec04487597baead0c385fbbf6f64054c478"},
		{"reverse", "559710fcca54dcecd61435bba31925c6119d30925e83766664821da52c0382b2"},
		{"transfer", "47f625dedb8160bb9d0deddd2fdb7ff76653a7aa73aad39bf475dc2b708b3abf"},
		{"session", "33bdd9de909110d8f7711c6c11d0708215e70fbf6a8f95d4d9cdc5fd0587bfa7"},
		{"key", "37cdc60b69417d5455cffdf1fc740490c30f301c46d3ca8f8543fdef5b14321b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionKey, context := keyVectorInputs()
			switch tc.name {
			case "reverse":
				context.Direction = DirectionReceiverToSender
			case "transfer":
				context.TransferID[0] ^= 0x80
			case "session":
				context.SessionID[0] ^= 0x80
			case "key":
				sessionKey[0] ^= 0x80
			}
			key, err := DeriveKey(sessionKey, context)
			if err != nil {
				t.Fatal(err)
			}
			if got := hex.EncodeToString(key); got != tc.want {
				t.Fatalf("DeriveKey = %s; want %s", got, tc.want)
			}
			// The other peer derives independently from the same authenticated inputs.
			peerKey, err := DeriveKey(bytes.Clone(sessionKey), KeyContext{
				SessionID: bytes.Clone(context.SessionID), TransferID: bytes.Clone(context.TransferID), Direction: context.Direction,
			})
			if err != nil || !bytes.Equal(key, peerKey) {
				t.Fatalf("peer key mismatch: %v", err)
			}
		})
	}
}

func TestDeriveKeyRejectsInvalidContext(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*[]byte, *KeyContext)
		want error
	}{
		{"missing key", func(k *[]byte, c *KeyContext) { *k = nil }, ErrKeySize},
		{"short key", func(k *[]byte, c *KeyContext) { *k = (*k)[:31] }, ErrKeySize},
		{"long key", func(k *[]byte, c *KeyContext) { *k = append(*k, 0) }, ErrKeySize},
		{"missing session", func(k *[]byte, c *KeyContext) { c.SessionID = nil }, ErrKeyContext},
		{"short session", func(k *[]byte, c *KeyContext) { c.SessionID = c.SessionID[:31] }, ErrKeyContext},
		{"long session", func(k *[]byte, c *KeyContext) { c.SessionID = append(c.SessionID, 0) }, ErrKeyContext},
		{"missing transfer", func(k *[]byte, c *KeyContext) { c.TransferID = nil }, ErrKeyContext},
		{"short transfer", func(k *[]byte, c *KeyContext) { c.TransferID = c.TransferID[:15] }, ErrKeyContext},
		{"long transfer", func(k *[]byte, c *KeyContext) { c.TransferID = append(c.TransferID, 0) }, ErrKeyContext},
		{"missing direction", func(k *[]byte, c *KeyContext) { c.Direction = 0 }, ErrKeyContext},
		{"unknown direction", func(k *[]byte, c *KeyContext) { c.Direction = 3 }, ErrKeyContext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionKey, context := keyVectorInputs()
			tc.edit(&sessionKey, &context)
			key, err := DeriveKey(sessionKey, context)
			if key != nil || !errors.Is(err, tc.want) {
				t.Fatalf("DeriveKey = %x, %v; want nil, %v", key, err, tc.want)
			}
		})
	}
}

func TestDerivedKeyStream(t *testing.T) {
	sessionKey, context := keyVectorInputs()
	senderKey, err := DeriveKey(sessionKey, context)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	w, err := NewWriter(&wire, senderKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("live stream using a PAKE-derived key")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// Independently derive the same fixed sender-to-receiver direction at the receiver.
	peerSessionKey, peerContext := keyVectorInputs()
	receiverKey, err := DeriveKey(peerSessionKey, peerContext)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(bytes.NewReader(wire.Bytes()), receiverKey)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "live stream using a PAKE-derived key" {
		t.Fatalf("derived key round trip = %q, %v", got, err)
	}
	for _, change := range []string{"transfer", "direction", "session"} {
		t.Run(change, func(t *testing.T) {
			key, ctx := keyVectorInputs()
			switch change {
			case "transfer":
				ctx.TransferID[0] ^= 0x80
			case "direction":
				ctx.Direction = DirectionReceiverToSender
			case "session":
				ctx.SessionID[0] ^= 0x80
			}
			wrongKey, err := DeriveKey(key, ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := decodeStream(t, wire.Bytes(), wrongKey); len(got) != 0 || !errors.Is(err, ErrAuthentication) {
				t.Fatalf("mismatched context: got %q, %v; want no plaintext, authentication error", got, err)
			}
		})
	}
}
