// Command sign-message prints a Cloudflare TXT value for message.getcroc.com.
// From the repository root: go run ./scripts/sign-message < message.txt
// The first line is centered. Leave the input blank to hide the banner.
// In .env, CROC_MESSAGE_PRIVATE_KEY is the base64 Ed25519 seed and
// CROC_MESSAGE_PUBLIC_KEY is the corresponding base64 public key.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/schollz/croc/v11/internal/banner"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func signingKey(config string) (ed25519.PrivateKey, error) {
	var private, public string
	for line := range strings.Lines(config) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch name {
		case "CROC_MESSAGE_PRIVATE_KEY":
			private = value
		case "CROC_MESSAGE_PUBLIC_KEY":
			public = value
		}
	}
	seed, err := base64.StdEncoding.Strict().DecodeString(private)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("expected CROC_MESSAGE_PRIVATE_KEY in .env to be a base64 Ed25519 seed")
	}
	key := ed25519.NewKeyFromSeed(seed)
	if public != base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) {
		return nil, errors.New("CROC_MESSAGE_PUBLIC_KEY in .env is missing or does not match the private key")
	}
	return key, nil
}

func run() error {
	config, err := os.ReadFile(".env")
	if err != nil {
		return err
	}
	key, err := signingKey(string(config))
	if err != nil {
		return err
	}
	text, err := io.ReadAll(io.LimitReader(os.Stdin, banner.MaxBytes+1))
	if err != nil {
		return err
	}
	if len(text) > banner.MaxBytes {
		return fmt.Errorf("input exceeds %d bytes", banner.MaxBytes)
	}
	record, err := banner.Sign(key, string(text))
	if err != nil {
		return err
	}
	if banner.Verify(record) == nil {
		return errors.New("signing key does not match croc's embedded public key")
	}
	// Escape DNS presentation syntax only after signing the actual TXT data.
	fmt.Printf("\"%s\"\n", strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(record))
	return nil
}
