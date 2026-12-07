package croc

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

// TestNewUploadLimiterMatchesThrottleUpload: a limiter from NewUploadLimiter
// must behave exactly like the one croc builds from the same ThrottleUpload.
func TestNewUploadLimiterMatchesThrottleUpload(t *testing.T) {
	for _, value := range []string{"10", "300k", "2m", "1g"} {
		shared, err := NewUploadLimiter(value)
		if err != nil {
			t.Fatalf("NewUploadLimiter(%q): %v", value, err)
		}
		client, err := New(Options{SharedSecret: "limiter-match", IsSender: true, Curve: "p256", ThrottleUpload: value})
		if err != nil {
			t.Fatal(err)
		}
		if shared.Limit() != client.limiter.Limit() || shared.Burst() != client.limiter.Burst() {
			t.Errorf("%q: shared limiter %v/%d, ThrottleUpload limiter %v/%d", value,
				shared.Limit(), shared.Burst(), client.limiter.Limit(), client.limiter.Burst())
		}
	}
	if limiter, err := NewUploadLimiter(""); limiter != nil || err != nil {
		t.Errorf(`NewUploadLimiter("") = %v, %v; want nil, nil`, limiter, err)
	}
	if _, err := NewUploadLimiter("0k"); err == nil {
		t.Error(`NewUploadLimiter("0k") succeeded; want an error`)
	}
}

// TestUploadLimiterIsSharedAndPreferred: senders given the same UploadLimiter
// use that very limiter, even when ThrottleUpload is also set; receivers and
// clients without it are unchanged.
func TestUploadLimiterIsSharedAndPreferred(t *testing.T) {
	shared, err := NewUploadLimiter("1m")
	if err != nil {
		t.Fatal(err)
	}
	first, err := New(Options{SharedSecret: "limiter-shared-1", IsSender: true, Curve: "p256", UploadLimiter: shared})
	if err != nil {
		t.Fatal(err)
	}
	second, err := New(Options{SharedSecret: "limiter-shared-2", IsSender: true, Curve: "p256", ThrottleUpload: "1k", UploadLimiter: shared})
	if err != nil {
		t.Fatal(err)
	}
	if first.limiter != shared || second.limiter != shared {
		t.Fatal("senders did not use the shared UploadLimiter")
	}
	receiver, err := New(Options{SharedSecret: "limiter-shared-3", Curve: "p256", UploadLimiter: shared})
	if err != nil {
		t.Fatal(err)
	}
	if receiver.limiter != nil {
		t.Fatal("a receiver must not throttle uploads")
	}
	plain, err := New(Options{SharedSecret: "limiter-shared-4", IsSender: true, Curve: "p256"})
	if err != nil {
		t.Fatal(err)
	}
	if plain.limiter != nil {
		t.Fatal("a sender without ThrottleUpload or UploadLimiter must not be throttled")
	}
}

// TestSharedUploadLimiterThrottlesCombinedUpload sends two files at the same
// time through one shared 512 KiB/s limiter. The bucket starts with one burst
// (512 KiB) of tokens, so 2 × 768 KiB cannot finish in less than
// (1536 − 512) KiB ÷ 512 KiB/s = 2 s. With separate limiters each transfer
// would need only (768 − 512) ÷ 512 = 0.5 s. Only the lower bound is checked,
// because a transfer can never beat its limiter but may be slower on a busy
// machine.
func TestSharedUploadLimiterThrottlesCombinedUpload(t *testing.T) {
	shared, err := NewUploadLimiter("512k")
	if err != nil {
		t.Fatal(err)
	}
	elapsed := runLimitedPairs(t, func() *rate.Limiter { return shared })
	t.Logf("two transfers sharing one limiter took %v", elapsed)
	if elapsed < 1500*time.Millisecond {
		t.Fatalf("two transfers sharing a 512 KiB/s limiter took %v; want at least about 2 s", elapsed)
	}

	separate := runLimitedPairs(t, func() *rate.Limiter {
		limiter, _ := NewUploadLimiter("512k")
		return limiter
	})
	t.Logf("two transfers with separate limiters took %v (for comparison)", separate)
}

// TestSharedUploadLimiterSequentialTransfers checks the case reported on real
// laptops (docs/BAO_CAO_THU_G1_G3.md, 3.1): with one shared limiter, a second
// transfer that started after the first had finished ran about three times
// slower. Three transfers below go one after another through the sender's
// local relay, as `croc group` does. The bucket is given time to refill
// between them, so every transfer must take about as long as the first, and
// the bucket must be full again after each one (nothing keeps using tokens).
func TestSharedUploadLimiterSequentialTransfers(t *testing.T) {
	shared, err := NewUploadLimiter("512k")
	if err != nil {
		t.Fatal(err)
	}
	refill := time.Duration(float64(shared.Burst())/float64(shared.Limit())*float64(time.Second)) + 200*time.Millisecond
	var durations []time.Duration
	for round := 1; round <= 3; round++ {
		elapsed := runLimitedTransfer(t, shared, 2560<<10)
		durations = append(durations, elapsed)
		time.Sleep(refill)
		tokens := shared.Tokens()
		t.Logf("transfer %d took %v; %v later the shared bucket holds %.0f of %d tokens",
			round, elapsed, refill, tokens, shared.Burst())
		if tokens < 0.9*float64(shared.Burst()) {
			t.Errorf("after transfer %d the bucket did not refill (%.0f of %d tokens): something still uses the limiter",
				round, tokens, shared.Burst())
		}
	}
	checkSimilarDurations(t, durations)
}

// TestSharedUploadLimiterPartlyOverlappingTransfers starts a second transfer
// while the first is half done. Together they move 2 × 2.5 MiB through one
// 512 KiB/s limiter that starts with one 512 KiB burst, so from the first
// start to the last end they need about (5 − 0.5) MiB ÷ 0.5 MiB/s = 9 s, not
// more (nothing is throttled twice) and not less (nothing escapes the limit).
func TestSharedUploadLimiterPartlyOverlappingTransfers(t *testing.T) {
	shared, err := NewUploadLimiter("512k")
	if err != nil {
		t.Fatal(err)
	}
	const size = 2560 << 10
	firstTransfer := prepareLimitedTransfer(t, shared, size)
	secondTransfer := prepareLimitedTransfer(t, shared, size)
	type outcome struct {
		elapsed time.Duration
		err     error
	}
	second := make(chan outcome, 1)
	started := time.Now()
	go func() {
		time.Sleep(2 * time.Second) // the first transfer is about half done
		elapsed, err := secondTransfer.run()
		second <- outcome{elapsed, err}
	}()
	first, err := firstTransfer.run()
	if err != nil {
		t.Fatal(err)
	}
	secondResult := <-second
	if secondResult.err != nil {
		t.Fatal(secondResult.err)
	}
	secondElapsed := secondResult.elapsed
	total := time.Since(started)
	ideal := time.Duration(float64(2*size-shared.Burst()) / float64(shared.Limit()) * float64(time.Second))
	t.Logf("first %v, second %v, both together %v (ideal %v plus connection setup)", first, secondElapsed, total, ideal)
	if total < ideal*9/10 {
		t.Errorf("both transfers took %v; the shared limit allows no less than about %v", total, ideal)
	}
	if total > ideal*115/100+2*time.Second {
		t.Errorf("both transfers took %v; with one shared limit they need about %v", total, ideal)
	}
}

// checkSimilarDurations fails when a transfer took more than 10% longer than
// the first one.
func checkSimilarDurations(t *testing.T, durations []time.Duration) {
	t.Helper()
	for i, d := range durations[1:] {
		ratio := float64(d) / float64(durations[0])
		if ratio > 1.10 {
			t.Errorf("transfer %d took %v, %.0f%% longer than the first (%v)", i+2, d, (ratio-1)*100, durations[0])
		}
	}
}

// runLimitedTransfer sends one file of size bytes through limiter, with the
// receiver dialing the sender's local relay directly (Options.IP), and
// returns how long the transfer took. It waits for both sides to return.
func runLimitedTransfer(t *testing.T, limiter *rate.Limiter, size int) time.Duration {
	t.Helper()
	elapsed, err := prepareLimitedTransfer(t, limiter, size).run()
	if err != nil {
		t.Fatal(err)
	}
	return elapsed
}

// limitedTransfer is one transfer prepared in the test goroutine. Its run
// method reports failures as an error instead of calling t.Fatal, so it may
// run in another goroutine.
type limitedTransfer struct {
	relayAddress string
	localPorts   []string
	limiter      *rate.Limiter
	content      []byte
	path, outDir string

	mu      sync.Mutex
	clients []*Client
}

func prepareLimitedTransfer(t *testing.T, limiter *rate.Limiter, size int) *limitedTransfer {
	t.Helper()
	lt := &limitedTransfer{
		relayAddress: startTestRelay(t, 4).address,
		localPorts:   freeConsecutiveTestPorts(t, 5),
		limiter:      limiter,
		content:      make([]byte, size),
		outDir:       t.TempDir(),
	}
	if _, err := rand.Read(lt.content); err != nil {
		t.Fatal(err)
	}
	lt.path = filepath.Join(t.TempDir(), "sequential.bin")
	if err := os.WriteFile(lt.path, lt.content, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		lt.mu.Lock()
		defer lt.mu.Unlock()
		cancelClients(lt.clients...)
	})
	return lt
}

func (lt *limitedTransfer) keep(c *Client) {
	lt.mu.Lock()
	lt.clients = append(lt.clients, c)
	lt.mu.Unlock()
}

func (lt *limitedTransfer) run() (time.Duration, error) {
	filesInfo, folders, totalFolders, err := GetFilesInfo([]string{lt.path}, false, false, nil)
	if err != nil {
		return 0, err
	}
	code := fmt.Sprintf("seq%d-limited-%d", time.Now().UnixNano()%10, time.Now().UnixNano())
	ready := make(chan string, 1)
	sender, err := newTestClient(Options{
		IsSender: true, SharedSecret: code, RelayAddress: lt.relayAddress, RelayPassword: "pass123",
		RelayPorts: lt.localPorts, DisableClipboard: true, NoPrompt: true, Curve: "p256",
		Transport: TransportRelay, Quiet: true, NoCompress: true, UploadLimiter: lt.limiter,
		OnRelayReady: func(port string) { ready <- port },
	})
	if err != nil {
		return 0, err
	}
	lt.keep(sender)
	results := make(chan error, 2)
	started := time.Now()
	go func() { results <- sender.Send(filesInfo, folders, totalFolders) }()
	var port string
	select {
	case port = <-ready:
	case err := <-results:
		return 0, fmt.Errorf("Send ended before OnRelayReady: %v", err)
	case <-time.After(15 * time.Second):
		return 0, fmt.Errorf("sender never joined the relay")
	}
	receiver, err := newTestClient(Options{
		SharedSecret: code, RelayAddress: lt.relayAddress, RelayPassword: "pass123",
		IP: net.JoinHostPort("127.0.0.1", port), DisableClipboard: true, NoPrompt: true, Overwrite: true,
		Curve: "p256", OutDir: lt.outDir, Quiet: true,
	})
	if err != nil {
		return 0, err
	}
	lt.keep(receiver)
	go func() { results <- receiver.Receive() }()
	timeout := time.After(120 * time.Second)
	for range 2 {
		select {
		case err := <-results:
			if err != nil {
				return 0, fmt.Errorf("transfer failed: %w", err)
			}
		case <-timeout:
			return 0, fmt.Errorf("transfer timed out")
		}
	}
	elapsed := time.Since(started)
	got, err := os.ReadFile(filepath.Join(lt.outDir, "sequential.bin"))
	if err != nil || !bytes.Equal(got, lt.content) {
		return 0, fmt.Errorf("received %d bytes, %v; want %d bytes", len(got), err, len(lt.content))
	}
	return elapsed, nil
}

// runLimitedPairs runs two sender/receiver pairs concurrently through a test
// relay, giving each sender limiterFor(), and returns how long both took.
func runLimitedPairs(t *testing.T, limiterFor func() *rate.Limiter) time.Duration {
	t.Helper()
	relay := startTestRelay(t, 4)
	content := make([]byte, 768<<10)
	if _, err := rand.Read(content); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 4)
	var clients []*Client
	var outDirs []string
	started := time.Now()
	for i := range 2 {
		source, outDir := t.TempDir(), t.TempDir()
		path := filepath.Join(source, "limited.bin")
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		filesInfo, folders, totalFolders, err := GetFilesInfo([]string{path}, false, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		// The first four bytes name the relay room for codes like this (F2 in
		// docs/BRIEF_CHO_AI.md), so they must differ between the two pairs.
		code := fmt.Sprintf("%dlim-shared-%d", i, time.Now().UnixNano())
		sender, err := newTestClient(Options{
			IsSender: true, SharedSecret: code, RelayAddress: relay.address, RelayPassword: "pass123",
			DisableLocal: true, DisableClipboard: true, NoPrompt: true, Curve: "p256",
			Transport: TransportRelay, Quiet: true, NoCompress: true, UploadLimiter: limiterFor(),
		})
		if err != nil {
			t.Fatal(err)
		}
		receiver, err := newTestClient(Options{
			SharedSecret: code, RelayAddress: relay.address, RelayPassword: "pass123",
			DisableLocal: true, DisableClipboard: true, NoPrompt: true, Overwrite: true,
			Curve: "p256", OutDir: outDir, Quiet: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, sender, receiver)
		outDirs = append(outDirs, outDir)
		go func() { results <- sender.Send(filesInfo, folders, totalFolders) }()
		go func() { results <- receiver.Receive() }()
	}
	t.Cleanup(func() { cancelClients(clients...) })
	waitForTransferResults(t, results, 4, 60*time.Second, clients...)
	elapsed := time.Since(started)
	for _, dir := range outDirs {
		got, err := os.ReadFile(filepath.Join(dir, "limited.bin"))
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("received %d bytes, %v; want %d bytes", len(got), err, len(content))
		}
	}
	return elapsed
}
