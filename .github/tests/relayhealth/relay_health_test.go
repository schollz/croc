// This package is run explicitly by relay-health.yml. Go's ./... pattern skips
// .github, so ordinary tests never depend on the public relays being available.
package relayhealth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/publicrelay"
)

type checkOptions struct {
	binary     string
	artifacts  string
	attempts   int
	timeout    time.Duration
	retryDelay time.Duration
}

func TestPublicRelays(t *testing.T) {
	binary := os.Getenv("CROC_HEALTHCHECK_BINARY")
	if binary == "" {
		t.Skip("set CROC_HEALTHCHECK_BINARY to a built croc executable to check live relays")
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatal(err)
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	artifacts := os.Getenv("CROC_HEALTHCHECK_ARTIFACTS")
	if artifacts == "" {
		artifacts = t.TempDir()
	}
	opts := checkOptions{binary, artifacts, 3, 45 * time.Second, 5 * time.Second}
	directory, err := publicrelay.DefaultResolver().Lookup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	addresses := directory.Addresses
	if len(addresses) == 0 {
		t.Fatal("public relay pool is empty")
	}

	var summary *os.File
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		var err error
		summary, err = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer summary.Close()
		if _, err := fmt.Fprintln(summary, "## Relay health check\n\n64 KiB file transfers through each current public relay; up to three 45-second attempts.\n\n| Relay | Result | Attempts |\n| --- | --- | --- |"); err != nil {
			t.Fatal(err)
		}
	}

	for _, address := range addresses {
		t.Run(address, func(t *testing.T) {
			attempts, err := checkRelay(t.Context(), address, opts, t.Logf)
			status := "PASS"
			if err != nil {
				status = "FAIL"
				if os.Getenv("GITHUB_ACTIONS") == "true" {
					fmt.Printf("::error title=Relay health check::%s failed after %d attempts; see retained sender and receiver logs\n", address, attempts)
				}
				t.Errorf("%s: %v", address, err)
			} else if attempts > 1 {
				status = "PASS (recovered on retry)"
			}
			if summary != nil {
				if _, err := fmt.Fprintf(summary, "| `%s` | %s | %d |\n", address, status, attempts); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

func checkRelay(ctx context.Context, address string, opts checkOptions, logf func(string, ...any)) (int, error) {
	var lastErr error
	for attempt := 1; attempt <= opts.attempts; attempt++ {
		// Each retry gets a new payload, room, receive directory and config.
		directory := filepath.Join(opts.artifacts, strings.NewReplacer(":", "_", "/", "_", "[", "", "]", "").Replace(address), fmt.Sprintf("attempt-%d", attempt))
		attemptCtx, cancel := context.WithTimeout(ctx, opts.timeout)
		started := time.Now()
		lastErr = runTransfer(attemptCtx, opts.binary, address, directory)
		cancel()
		logf("%s attempt %d (%s): %v; logs: %s", address, attempt, time.Since(started).Round(time.Millisecond), lastErr, directory)
		if lastErr == nil {
			return attempt, nil
		}
		if attempt == opts.attempts || ctx.Err() != nil {
			return attempt, lastErr
		}
		select {
		case <-time.After(opts.retryDelay):
		case <-ctx.Done():
			return attempt, ctx.Err()
		}
	}
	return 0, fmt.Errorf("no transfer attempts configured")
}

func runTransfer(ctx context.Context, binary, address, directory string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	directory, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	destination := filepath.Join(directory, "received")
	if err := os.MkdirAll(destination, 0o700); err != nil {
		return err
	}
	payload := make([]byte, 64*1024)
	if _, err := rand.Read(payload); err != nil {
		return err
	}
	source := filepath.Join(directory, "healthcheck.bin")
	if err := os.WriteFile(source, payload, 0o600); err != nil {
		return err
	}
	secretBytes := make([]byte, 24)
	if _, err := rand.Read(secretBytes); err != nil {
		return err
	}
	secret := hex.EncodeToString(secretBytes)
	secret = secret[:4] + "-" + secret[4:]
	common := []string{
		"--relay", address, "--relay6", "", "--pass", models.DEFAULT_PASSPHRASE,
		"--socks5", "", "--connect", "", "--yes", "--ignore-stdin",
		"--disable-clipboard", "--no-update-check", "--no-compress",
		"--debug",
	}

	type processResult struct {
		name string
		err  error
	}
	results := make(chan processResult, 2)
	running := 0
	// Kill and reap both clients on any failure, including a partial startup.
	defer func() {
		cancel()
		for running > 0 {
			<-results
			running--
		}
	}()
	for _, name := range []string{"sender", "receiver"} {
		log, err := os.Create(filepath.Join(directory, name+".log"))
		if err != nil {
			return err
		}
		defer log.Close()
		args := append([]string(nil), common...)
		if name == "sender" {
			args = append(args, "send", "--no-local", "--transport", "relay", source)
		} else {
			// --ip bypasses receiver LAN discovery and its local-route exchange.
			args = append(args, "--ip", address, "--out", destination)
		}
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Stdout, cmd.Stderr = log, log
		cmd.Dir = directory
		// Do not inherit stored-transfer tokens or remembered relay settings.
		for _, variable := range os.Environ() {
			if !strings.HasPrefix(variable, "CROC_") {
				cmd.Env = append(cmd.Env, variable)
			}
		}
		cmd.Env = append(cmd.Env, "CROC_SECRET="+secret, "CROC_CONFIG_DIR="+filepath.Join(directory, "config-"+name))
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start %s: %w", name, err)
		}
		running++
		go func() { results <- processResult{name, cmd.Wait()} }()
	}
	for running > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case result := <-results:
			running--
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if result.err != nil {
				return fmt.Errorf("%s: %w", result.name, result.err)
			}
		}
	}
	received, err := os.ReadFile(filepath.Join(destination, filepath.Base(source)))
	if err != nil {
		return fmt.Errorf("read received payload: %w", err)
	}
	if !bytes.Equal(payload, received) {
		return fmt.Errorf("received payload does not match the sent 64 KiB file")
	}
	return nil
}
