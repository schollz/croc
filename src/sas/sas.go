// Package sas implements croc's commitment-protected, two-word SAS extension.
// It adapts RFC 6189's SAS principles to croc's confirmed PAKE channel; it is
// not a ZRTP wire protocol implementation.
package sas

import (
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
)

const Feature = "sas-b256-v1"
const Format = "B256"
const Version = 1

// The standardized PGP lists, also consumed by the browser implementation.
// Source: https://github.com/wernerd/ZRTPCPP/blob/master/zrtp/ZrtpTextData.cpp
//
//go:embed words.json
var wordJSON []byte

var words struct{ Even, Odd [256]string }

func init() {
	if err := json.Unmarshal(wordJSON, &words); err != nil {
		panic(err)
	}
}

// Frame uses the same length-prefixed encoding as croc's PAKE transcript.
func Frame(fields ...[]byte) []byte {
	var result []byte
	for _, field := range fields {
		var size [8]byte
		binary.LittleEndian.PutUint64(size[:], uint64(len(field)))
		result = append(result, size[:]...)
		result = append(result, field...)
	}
	return result
}

// Flag encodes a request flag as one byte in the commitment and SAS context.
func Flag(required bool) []byte {
	if required {
		return []byte{1}
	}
	return []byte{0}
}

// Commitment hides a nonce until both peers have fixed their contributions.
func Commitment(sessionID []byte, role string, required bool, nonce []byte) ([]byte, error) {
	if len(sessionID) != 32 || len(nonce) != 32 || (role != "receiver" && role != "sender") {
		return nil, errors.New("invalid SAS commitment context")
	}
	hash := sha256.Sum256(Frame([]byte("croc/sas/commit/v1"), sessionID,
		[]byte(role), Flag(required), []byte(Format), nonce))
	return hash[:], nil
}

// Hash implements the single-counter HMAC-SHA256 KDF of RFC 6189 section
// 4.5.1 with label SAS and L=256. Croc supplies its own PAKE-bound context.
func Hash(root, sessionID []byte, receiverConfirm, senderConfirm bool, receiverNonce, senderNonce []byte) ([]byte, error) {
	if len(root) != 32 || len(sessionID) != 32 || len(receiverNonce) != 32 || len(senderNonce) != 32 {
		return nil, errors.New("invalid SAS derivation context")
	}
	context := Frame([]byte("croc/sas/context/v1"), sessionID, Flag(receiverConfirm),
		Flag(senderConfirm), []byte(Format), receiverNonce, senderNonce)
	mac := hmac.New(sha256.New, root)
	mac.Write([]byte{0, 0, 0, 1})
	mac.Write([]byte("SAS\x00"))
	mac.Write(context)
	mac.Write([]byte{0, 0, 1, 0})
	return mac.Sum(nil), nil
}

// Words renders the most significant 16 bits as lowercase PGP words.
func Words(hash []byte) ([2]string, error) {
	if len(hash) < 2 {
		return [2]string{}, errors.New("SAS hash is too short")
	}
	return [2]string{strings.ToLower(words.Even[hash[0]]), strings.ToLower(words.Odd[hash[1]])}, nil
}
