// Package banner defines the signed TXT record shared by croc and its offline signer.
package banner

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	publicKey = "ZwzxXgl+vQYrxvSQlhgXETe29CJ4HwnXe4rs+P6PAKA="
	version   = "v1"
	MaxBytes  = 1024
)

// Sign encodes a headline and optional body lines, preserving indentation.
// Blank input signs "v1:" alone to disable the banner without deleting the TXT record.
func Sign(key ed25519.PrivateKey, text string) (string, error) {
	text = strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if strings.Trim(text, " \t\r\n") == "" {
		text = ""
	} else if strings.Contains(text, "|") || !valid(strings.Split(text, "\n")) {
		return "", errors.New("expected a blank message or 1–10 nonempty printable lines of up to 120 bytes each, without pipes")
	}
	body := strings.ReplaceAll(text, "\n", "|")
	signature := ed25519.Sign(key, []byte(version+":"+body))
	record := version + ":" + base64.StdEncoding.EncodeToString(signature) + ":" + body
	if len(record) > MaxBytes {
		return "", errors.New("signed TXT record exceeds 1024 bytes")
	}
	return record, nil
}

// Verify returns nil for an invalid record and a non-nil empty slice for a
// signed instruction to hide the banner.
func Verify(record string) []string {
	if len(record) > MaxBytes || strings.ContainsAny(record, "\r\n") {
		return nil
	}
	v, rest, ok := strings.Cut(record, ":")
	if !ok || v != version {
		return nil
	}
	encoded, body, ok := strings.Cut(rest, ":")
	if !ok {
		return nil
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil
	}
	pub, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, []byte(v+":"+body), sig) {
		return nil
	}
	if body == "" {
		return []string{}
	}
	lines := strings.Split(body, "|")
	if !valid(lines) {
		return nil
	}
	return lines
}

func valid(lines []string) bool {
	if len(lines) > 10 {
		return false
	}
	for _, line := range lines {
		if len(line) > 120 || strings.TrimSpace(line) == "" || !utf8.ValidString(line) {
			return false
		}
		for _, r := range line {
			if !unicode.IsPrint(r) {
				return false
			}
		}
	}
	return true
}
