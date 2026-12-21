package tcp

import (
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestAdmissionLimiterEnforcesSourceAndRoomWindows(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)

	t.Run("source", func(t *testing.T) {
		limiter := newAdmissionLimiter(2, 20, time.Minute)
		now := base
		limiter.now = func() time.Time { return now }
		if !limiter.allow("192.0.2.10", "room-a") || !limiter.allow("192.0.2.10", "room-b") {
			t.Fatal("admissions below the per-source limit were rejected")
		}
		if limiter.allow("192.0.2.10", "room-c") {
			t.Fatal("admission above the per-source limit was accepted")
		}
		if !limiter.allow("192.0.2.11", "room-c") {
			t.Fatal("one source exhausted another source's allowance")
		}
		now = now.Add(time.Minute + time.Nanosecond)
		if !limiter.allow("192.0.2.10", "room-c") {
			t.Fatal("source allowance did not recover after the window")
		}
	})

	t.Run("room", func(t *testing.T) {
		limiter := newAdmissionLimiter(20, 2, time.Minute)
		limiter.now = func() time.Time { return base }
		if !limiter.allow("192.0.2.20", "target") || !limiter.allow("192.0.2.21", "target") {
			t.Fatal("admissions below the per-room limit were rejected")
		}
		if limiter.allow("192.0.2.22", "target") {
			t.Fatal("admission above the per-room limit was accepted")
		}
		if !limiter.allow("192.0.2.22", "other") {
			t.Fatal("one room exhausted another room's allowance")
		}
	})
}

func TestRoomDenialsStillConsumeTheSourceAllowance(t *testing.T) {
	limiter := newAdmissionLimiter(2, 1, time.Minute)
	limiter.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	if !limiter.allow("192.0.2.1", "full") {
		t.Fatal("initial room join was rejected")
	}
	if limiter.allow("192.0.2.2", "full") {
		t.Fatal("full room join was accepted")
	}
	if !limiter.allow("192.0.2.2", "other") {
		t.Fatal("second source attempt should remain below its source limit")
	}
	if limiter.allow("192.0.2.2", "third") {
		t.Fatal("room denial did not consume the source allowance")
	}
}

func TestRelayAdmissionLimitsAreEnforcedOnTheWire(t *testing.T) {
	t.Run("source", func(t *testing.T) {
		events := make(chan string, 8)
		_, address, stopServer := startConfiguredTestServer(t,
			WithAdmissionLimits(1, 20, time.Minute),
			WithRelayEventCallback(func(event string) { events <- event }),
		)
		defer stopServer()
		first, _, _, err := ConnectToTCPServer(address, "pass123", "room-a")
		if err != nil {
			t.Fatal(err)
		}
		defer first.Close()
		second, _, _, err := ConnectToTCPServer(address, "pass123", "room-b")
		if second != nil {
			second.Close()
		}
		if !errors.Is(err, ErrAdmissionLimited) {
			t.Fatalf("second source join error = %v", err)
		}
		assertRelayEvent(t, events, "relay-source-limited")
	})

	t.Run("room", func(t *testing.T) {
		events := make(chan string, 8)
		_, address, stopServer := startConfiguredTestServer(t,
			WithAdmissionLimits(20, 1, time.Minute),
			WithRelayEventCallback(func(event string) { events <- event }),
		)
		defer stopServer()
		first, _, _, err := ConnectToTCPServer(address, "pass123", "target")
		if err != nil {
			t.Fatal(err)
		}
		defer first.Close()
		second, _, _, err := ConnectToTCPServer(address, "pass123", "target")
		if second != nil {
			second.Close()
		}
		if !errors.Is(err, ErrAdmissionLimited) {
			t.Fatalf("second room join error = %v", err)
		}
		assertRelayEvent(t, events, "relay-room-limited")
	})
}

func TestAdmissionLimiterRejectionReasons(t *testing.T) {
	limiter := newAdmissionLimiter(1, 1, time.Minute)
	for _, test := range []struct{ source, room, reason string }{
		{"a", "room", ""},
		{"a", "room", "relay-source-limited"}, // Source limit takes precedence.
		{"b", "room", "relay-room-limited"},
		{"b", "other", "relay-source-limited"}, // Room denial consumes a source join.
	} {
		allowed, reason := limiter.allowWithReason(test.source, test.room)
		if reason != test.reason || allowed != (test.reason == "") {
			t.Fatalf("join %s/%s: allowed=%v reason=%q; want %q", test.source, test.room, allowed, reason, test.reason)
		}
	}
}

func TestAdmissionLimiterIsSafeUnderConcurrentJoins(t *testing.T) {
	const limit = 32
	limiter := newAdmissionLimiter(limit, limit, time.Minute)
	limiter.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	accepted := make(chan bool, limit*4)
	for range limit * 4 {
		go func() { accepted <- limiter.allow("198.51.100.4", "target") }()
	}
	count := 0
	for range limit * 4 {
		if <-accepted {
			count++
		}
	}
	if count != limit {
		t.Fatalf("accepted %d concurrent joins, want %d", count, limit)
	}
}

func TestCanonicalSourceCoalescesIPv4MappedAddresses(t *testing.T) {
	plain := canonicalSource(&net.TCPAddr{IP: net.ParseIP("192.0.2.5"), Port: 1111})
	mapped := canonicalSource(&net.TCPAddr{IP: net.ParseIP("::ffff:192.0.2.5"), Port: 2222})
	if plain != "192.0.2.5" || mapped != plain {
		t.Fatalf("canonical sources = %q and %q", plain, mapped)
	}
}

func TestWithAdmissionLimits(t *testing.T) {
	server := newDefaultServer()
	if err := WithAdmissionLimits(11, 7, 15*time.Second)(server); err != nil {
		t.Fatal(err)
	}
	if server.sourceJoinLimit != 11 || server.roomJoinLimit != 7 || server.joinLimitWindow != 15*time.Second {
		t.Fatalf("unexpected admission configuration: %+v", server)
	}
	for _, option := range []serverOptsFunc{
		WithAdmissionLimits(0, 1, time.Second),
		WithAdmissionLimits(1, 0, time.Second),
		WithAdmissionLimits(1, 1, 0),
	} {
		if err := option(newDefaultServer()); err == nil {
			t.Fatal("invalid admission configuration was accepted")
		}
	}
}

func TestAdmissionLimiterPrunesExpiredEntriesDuringRejections(t *testing.T) {
	t.Run("room-limited rejections prune expired sources", func(t *testing.T) {
		base := time.Unix(1_700_000_000, 0)
		now := base
		limiter := newAdmissionLimiter(2, 1, time.Minute)
		limiter.now = func() time.Time { return now }

		if !limiter.allow("owner-1", "hot-room") {
			t.Fatal("initial room join was rejected")
		}
		for i := range 50 {
			allowed, reason := limiter.allowWithReason(fmt.Sprintf("expired-%d", i), "hot-room")
			if allowed || reason != "relay-room-limited" {
				t.Fatalf("expected room-limited rejection, got allowed=%v reason=%q", allowed, reason)
			}
		}

		// Advance past the window so all earlier source entries expire, then fill
		// the room once and drive enough room-limited rejections to drain them incrementally.
		now = base.Add(2 * time.Minute)
		if !limiter.allow("owner-2", "hot-room") {
			t.Fatal("fresh room join after window was rejected")
		}
		for i := range 20 {
			allowed, reason := limiter.allowWithReason(fmt.Sprintf("active-%d", i), "hot-room")
			if allowed || reason != "relay-room-limited" {
				t.Fatalf("expected room-limited rejection %d, got allowed=%v reason=%q", i, allowed, reason)
			}
		}

		limiter.mu.Lock()
		defer limiter.mu.Unlock()
		for i := range 50 {
			if _, stillPresent := limiter.sources[fmt.Sprintf("expired-%d", i)]; stillPresent {
				t.Fatalf("expired source entry expired-%d was not pruned during room-limited rejections", i)
			}
		}
		if _, stillPresent := limiter.sources["owner-1"]; stillPresent {
			t.Fatal("expired source entry owner-1 was not pruned during room-limited rejections")
		}
		if _, stillPresent := limiter.sources["active-0"]; !stillPresent {
			t.Fatal("active source entry active-0 was pruned prematurely")
		}
	})

	t.Run("expiry queue spans and releases chunks cleanly", func(t *testing.T) {
		base := time.Unix(1_700_000_000, 0)
		now := base
		limiter := newAdmissionLimiter(100, 100, time.Minute)
		limiter.now = func() time.Time { return now }

		// Fill across multiple 256-entry chunks: 300 old + 20 mid, then expire old
		// and push 300 more so chunk boundaries are crossed in both push and prune.
		for i := range 300 {
			if !limiter.allow(fmt.Sprintf("old-%d", i), fmt.Sprintf("old-room-%d", i)) {
				t.Fatalf("old join %d rejected", i)
			}
		}
		now = base.Add(30 * time.Second)
		for i := range 20 {
			if !limiter.allow(fmt.Sprintf("mid-%d", i), fmt.Sprintf("mid-room-%d", i)) {
				t.Fatalf("mid join %d rejected", i)
			}
		}
		now = base.Add(65 * time.Second) // old-* expired, mid-* still active
		for i := range 300 {
			if !limiter.allow(fmt.Sprintf("new-%d", i), fmt.Sprintf("new-room-%d", i)) {
				t.Fatalf("new join %d rejected", i)
			}
		}

		limiter.mu.Lock()
		for i := range 300 {
			if _, exists := limiter.sources[fmt.Sprintf("old-%d", i)]; exists {
				limiter.mu.Unlock()
				t.Fatalf("expired source old-%d remained after chunked prune", i)
			}
		}
		for i := range 20 {
			if _, exists := limiter.sources[fmt.Sprintf("mid-%d", i)]; !exists {
				limiter.mu.Unlock()
				t.Fatalf("active source mid-%d was pruned early", i)
			}
		}
		limiter.mu.Unlock()

		// Expire everything remaining and confirm full drain releases earlier chunks.
		now = base.Add(5 * time.Minute)
		for range 25 {
			limiter.allow("final", "final-room")
		}
		limiter.mu.Lock()
		defer limiter.mu.Unlock()
		if len(limiter.sources) != 1 || len(limiter.rooms) != 1 {
			t.Fatalf("expected only final entries after drain, got sources=%d rooms=%d", len(limiter.sources), len(limiter.rooms))
		}
		if limiter.sourceOrder.head != limiter.sourceOrder.tail || limiter.roomOrder.head != limiter.roomOrder.tail {
			t.Fatal("drained expiry chunks were not unlinked")
		}
	})

	t.Run("source-limited rejections prune expired maps", func(t *testing.T) {
		base := time.Unix(1_700_000_000, 0)
		now := base
		limiter := newAdmissionLimiter(1, 10, time.Minute)
		limiter.now = func() time.Time { return now }

		expiredCount := admissionPruneBatch + 1
		for i := range expiredCount {
			if !limiter.allow(fmt.Sprintf("old-source-%d", i), fmt.Sprintf("old-room-%d", i)) {
				t.Fatalf("initial join %d was rejected", i)
			}
		}
		now = base.Add(2 * time.Minute)
		if !limiter.allow("noisy-source", "active-room") {
			t.Fatal("fresh join after window was rejected")
		}

		// The accepted join prunes one batch, leaving one expired entry for the rejected join.
		lastSource := fmt.Sprintf("old-source-%d", expiredCount-1)
		lastRoom := fmt.Sprintf("old-room-%d", expiredCount-1)
		limiter.mu.Lock()
		_, hasRemainingSource := limiter.sources[lastSource]
		_, hasRemainingRoom := limiter.rooms[lastRoom]
		limiter.mu.Unlock()
		if !hasRemainingSource || !hasRemainingRoom {
			t.Fatalf("expected one expired entry left after accepted join, got source=%v room=%v", hasRemainingSource, hasRemainingRoom)
		}

		allowed, reason := limiter.allowWithReason("noisy-source", "active-room")
		if allowed || reason != "relay-source-limited" {
			t.Fatalf("expected source-limited rejection, got allowed=%v reason=%q", allowed, reason)
		}

		limiter.mu.Lock()
		defer limiter.mu.Unlock()
		for i := range expiredCount {
			if _, stillPresent := limiter.sources[fmt.Sprintf("old-source-%d", i)]; stillPresent {
				t.Fatalf("expired source entry old-source-%d was not pruned during source-limited rejection", i)
			}
			if _, stillPresent := limiter.rooms[fmt.Sprintf("old-room-%d", i)]; stillPresent {
				t.Fatalf("expired room entry old-room-%d was not pruned during source-limited rejection", i)
			}
		}
		if _, stillPresent := limiter.sources["noisy-source"]; !stillPresent {
			t.Fatal("active source entry noisy-source was pruned prematurely")
		}
		if _, stillPresent := limiter.rooms["active-room"]; !stillPresent {
			t.Fatal("active room entry active-room was pruned prematurely")
		}
	})
}

func BenchmarkAdmissionLimiterPruneUnderLoad(b *testing.B) {
	for _, entries := range []int{10_000, 100_000} {
		b.Run(fmt.Sprintf("entries=%d", entries), func(b *testing.B) {
			base := time.Unix(1_700_000_000, 0)
			now := base
			limiter := newAdmissionLimiter(30, 30, time.Minute)
			limiter.now = func() time.Time { return now }
			for i := range entries {
				limiter.allow(fmt.Sprintf("src-%d", i), fmt.Sprintf("room-%d", i))
			}
			now = base.Add(2 * time.Minute)
			// Fill one room so subsequent calls take the rejection path.
			for i := range 30 {
				limiter.allow(fmt.Sprintf("hot-src-%d", i), "hot-room")
			}
			b.ResetTimer()
			var maxCall time.Duration
			for i := range b.N {
				start := time.Now()
				limiter.allowWithReason(fmt.Sprintf("caller-%d", i%32), "hot-room")
				if d := time.Since(start); d > maxCall {
					maxCall = d
				}
			}
			b.ReportMetric(float64(maxCall.Nanoseconds())/1e3, "max-us/op")
		})
	}
}

func BenchmarkAdmissionLimiterGrowthSpike(b *testing.B) {
	base := time.Unix(1_700_000_000, 0)
	limiter := newAdmissionLimiter(30, 30, time.Minute)
	limiter.now = func() time.Time { return base }

	sources := make([]string, b.N)
	rooms := make([]string, b.N)
	for i := range b.N {
		sources[i] = fmt.Sprintf("src-%d", i)
		rooms[i] = fmt.Sprintf("room-%d", i)
	}

	var (
		maxBoundary   time.Duration
		totalBoundary time.Duration
		boundaries    int
	)
	b.ResetTimer()
	for i := range b.N {
		if i%admissionChunkSize == 0 {
			start := time.Now()
			limiter.allow(sources[i], rooms[i])
			d := time.Since(start)
			totalBoundary += d
			boundaries++
			if d > maxBoundary {
				maxBoundary = d
			}
		} else {
			limiter.allow(sources[i], rooms[i])
		}
	}
	if boundaries > 0 {
		b.ReportMetric(float64(totalBoundary.Nanoseconds())/float64(boundaries)/1e3, "boundary-avg-us")
		b.ReportMetric(float64(maxBoundary.Nanoseconds())/1e3, "boundary-max-us")
	}
}
