// Package publicrelay defines and measures croc's ordered public relay pool.
package publicrelay

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
)

const ProbeTimeout = time.Second

// FallbackRelays is the frozen four-relay pool used before DNS discovery.
// Its order must remain unchanged so older CLI codes retain their mapping.
func FallbackRelays() []string {
	return []string{"1.getcroc.com:9009", "2.getcroc.com:9009", "3.getcroc.com:9009", "4.getcroc.com:9009"}
}

// LegacyCandidates returns the distinct rendezvous addresses used by earlier
// prefixes of an append-only relay pool, newest first. New invitations carry
// their address explicitly; this is only for invitations without that hint.
func LegacyCandidates(code string, addresses []string) []string {
	var candidates []string
	for count := len(addresses); count > 0; count-- {
		index, _ := codephrase.RelayIndex(code, count)
		if !slices.Contains(candidates, addresses[index]) {
			candidates = append(candidates, addresses[index])
		}
	}
	for _, address := range addresses {
		if !slices.Contains(candidates, address) {
			candidates = append(candidates, address)
		}
	}
	return candidates
}

// Probe measures one complete croc ping/pong exchange.
type Probe func(ctx context.Context, address string, timeout time.Duration) (time.Duration, error)

type probeResult struct {
	index    int
	duration time.Duration
	err      error
}

// SelectFirst races one probe to every relay and returns as soon as the first
// relay completes a successful croc ping/pong exchange. Outstanding probes are
// canceled before returning.
func SelectFirst(ctx context.Context, addresses []string, timeout time.Duration, probe Probe) (int, time.Duration, error) {
	if len(addresses) == 0 {
		return 0, 0, errors.New("public relay pool is empty")
	}
	if timeout <= 0 {
		return 0, 0, errors.New("probe timeout must be positive")
	}
	if probe == nil {
		return 0, 0, errors.New("relay probe is required")
	}
	if ctx == nil {
		return 0, 0, errors.New("probe context is required")
	}

	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan probeResult, len(addresses))
	for index, address := range addresses {
		go func() {
			duration, err := probe(probeCtx, address, timeout)
			results <- probeResult{index: index, duration: duration, err: err}
		}()
	}

	for range addresses {
		select {
		case <-ctx.Done():
			return 0, 0, ctx.Err()
		case result := <-results:
			if result.err == nil {
				return result.index, result.duration, nil
			}
		}
	}
	return 0, 0, errors.New("no public relay available")
}
