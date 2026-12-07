package publicrelay

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDirectoryPreservesPublishedOrder(t *testing.T) {
	addresses, err := ParseDirectory([]string{"unrelated", "v=croc1;relays=second.example:9009, first.example:9010,[::1]:9009"})
	require.NoError(t, err)
	require.Equal(t, []string{"second.example:9009", "first.example:9010", "[::1]:9009"}, addresses)
}

func TestDirectoryRejectsInvalidRecords(t *testing.T) {
	for _, records := range [][]string{
		nil, {"unrelated"}, {"v=croc2;relays=one.example:9009"},
		{"v=croc1;relays="}, {"v=croc1;relays=one.example"},
		{"v=croc1;relays=one.example:0"}, {"v=croc1;relays=one.example:65536"},
		{"v=croc1;relays=one.example:9009,"},
		{"v=croc1;relays=one.example:9009,one.example:9009"},
		{"v=croc1;relays=ONE.example:9009,one.example:9009"},
		{"v=croc1;relays=one.example:9009", "v=croc1;relays=two.example:9009"},
		{"v=croc1;relays=user@one.example:9009"}, {"v=croc1;relays=one example:9009"},
	} {
		t.Run(joinRecords(records), func(t *testing.T) {
			_, err := ParseDirectory(records)
			require.Error(t, err)
		})
	}
}

func joinRecords(records []string) string {
	if len(records) == 0 {
		return "empty"
	}
	return records[0]
}

func TestDirectoryDNSCacheAndFourRelayFallback(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "config", "relay-directory.json")
	record := "v=croc1;relays=new.example:9009,older.example:9009"
	var failure error
	resolver := Resolver{CacheFile: cache, LookupTXT: func(ctx context.Context, name string) ([]string, error) {
		require.Equal(t, DirectoryName, name)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), DirectoryLookupTimeout)
		return []string{record}, failure
	}}
	first, err := resolver.Resolve(t.Context())
	require.NoError(t, err)
	require.Equal(t, "dns", first.Source)
	require.Equal(t, []string{"new.example:9009", "older.example:9009"}, first.Addresses)
	bytes, err := os.ReadFile(cache)
	require.NoError(t, err)
	failure = errors.New("DNS unavailable")
	fallback, err := resolver.Resolve(t.Context())
	require.NoError(t, err)
	require.Equal(t, "fallback", fallback.Source)
	require.Equal(t, FallbackRelays(), fallback.Addresses)
	require.Contains(t, fallback.Candidates("zackary"), "new.example:9009")
	unchanged, err := os.ReadFile(cache)
	require.NoError(t, err)
	require.Equal(t, bytes, unchanged)
	_, err = resolver.Lookup(t.Context())
	require.Error(t, err, "health checks must require successful DNS")
	failure = nil
	record = "v=croc1;relays=replacement.example:9009"
	second, err := resolver.Resolve(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"replacement.example:9009"}, second.Addresses)
	require.Contains(t, second.Previous, "new.example:9009")
	// Returned lists are operation snapshots, independent of later lookups.
	require.Equal(t, "new.example:9009", first.Addresses[0])
}

func TestInvalidDNSDoesNotReplaceValidCache(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "relay-directory.json")
	resolver := Resolver{CacheFile: cache, LookupTXT: func(context.Context, string) ([]string, error) {
		return []string{"v=croc1;relays=valid.example:9009"}, nil
	}}
	_, err := resolver.Lookup(t.Context())
	require.NoError(t, err)
	before, err := os.ReadFile(cache)
	require.NoError(t, err)
	resolver.LookupTXT = func(context.Context, string) ([]string, error) { return []string{"v=croc1;relays=invalid"}, nil }
	directory, err := resolver.Resolve(t.Context())
	require.NoError(t, err)
	require.Equal(t, FallbackRelays(), directory.Addresses)
	after, err := os.ReadFile(cache)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestDirectoryCancellationDoesNotFallBack(t *testing.T) {
	resolver := Resolver{LookupTXT: func(ctx context.Context, _ string) ([]string, error) { <-ctx.Done(); return nil, ctx.Err() }}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := resolver.Resolve(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

func TestDirectoryIgnoresCorruptCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-directory.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"addresses":["bad"]}`), 0o600))
	resolver := Resolver{CacheFile: path, LookupTXT: func(context.Context, string) ([]string, error) { return nil, errors.New("offline") }}
	directory, err := resolver.Resolve(t.Context())
	require.NoError(t, err)
	require.Equal(t, FallbackRelays(), directory.Addresses)
	require.Empty(t, directory.Previous)
}
