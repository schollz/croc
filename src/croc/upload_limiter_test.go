package croc

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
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
