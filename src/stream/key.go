package stream

import (
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
)

const (
	// SessionIDSize is the size of pakekey.Keys.SessionID, a SHA-256 transcript ID.
	SessionIDSize = sha256.Size
	// TransferIDSize is the size of a fresh, public ID for one logical live stream.
	TransferIDSize = 16

	transferKeyLabel = "croc/stream/v1/transfer-key\x00"
)

// Direction identifies fixed transfer roles, independently of which peer calls
// DeriveKey. The sender is PAKE party B; the receiver is PAKE party A.
type Direction uint8

const (
	// DirectionSenderToReceiver is encoded as the single byte 0x01.
	DirectionSenderToReceiver Direction = 1
	// DirectionReceiverToSender is encoded as the single byte 0x02.
	DirectionReceiverToSender Direction = 2
)

// ErrKeyContext indicates an invalid session ID, transfer ID or direction.
var ErrKeyContext = errors.New("stream: invalid key derivation context")

// KeyContext binds a directional key to an authenticated PAKE session and a
// logical stream. IDs are raw bytes, not their hexadecimal/base64 encodings.
type KeyContext struct {
	SessionID  []byte
	TransferID []byte
	Direction  Direction
}

// DeriveKey derives the 32-byte transfer key accepted by NewWriter/NewReader.
// sessionKey must be the confirmed pakekey.Keys.EncryptionKey (croc.Client.Key),
// not a password, the raw PAKE shared secret, or the SAS root. SessionID must be
// the corresponding pakekey.Keys.SessionID. The original sender generates a
// fresh random TransferID for each logical stream/retry and shares it over the
// authenticated control channel after PAKE confirmation and the secure-channel
// gate (including SAS approval when required). Integration must reject reused
// transfer IDs within a session; this pure derivation function keeps no state.
// Both peers must supply identical context, including the same fixed-role
// Direction. This helper validates sizes/values; the caller authenticates them.
func DeriveKey(sessionKey []byte, context KeyContext) ([]byte, error) {
	if len(sessionKey) != KeySize {
		return nil, ErrKeySize
	}
	if len(context.SessionID) != SessionIDSize {
		return nil, fmt.Errorf("%w: session ID must be %d bytes", ErrKeyContext, SessionIDSize)
	}
	if len(context.TransferID) != TransferIDSize {
		return nil, fmt.Errorf("%w: transfer ID must be %d bytes", ErrKeyContext, TransferIDSize)
	}
	if context.Direction != DirectionSenderToReceiver && context.Direction != DirectionReceiverToSender {
		return nil, fmt.Errorf("%w: unsupported direction %d", ErrKeyContext, context.Direction)
	}

	// Fixed-width fields make this encoding unambiguous. The final byte of the
	// label is NUL, and the direction is one byte, never a local "send"/"read" flag.
	info := make([]byte, 0, len(transferKeyLabel)+TransferIDSize+1)
	info = append(info, transferKeyLabel...)
	info = append(info, context.TransferID...)
	info = append(info, byte(context.Direction))
	key, err := hkdf.Key(sha256.New, sessionKey, context.SessionID, string(info), KeySize)
	if err != nil {
		return nil, fmt.Errorf("stream: derive transfer key: %w", err)
	}
	return key, nil
}
