package croc

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// TestOnRelayReady checks the OnRelayReady callback used by `croc group`:
//   - it is called exactly once;
//   - it is called BEFORE any receiver joins (the receiver below is only
//     started after the callback, so a callback that waited for the receiver
//     would make this test time out);
//   - it reports the sender's own local relay port, or "" with DisableLocal;
//   - a receiver can use that port through Options.IP to connect directly.
func TestOnRelayReady(t *testing.T) {
	for _, disableLocal := range []bool{false, true} {
		t.Run(fmt.Sprintf("DisableLocal=%v", disableLocal), func(t *testing.T) {
			relay := startTestRelay(t, 4)
			source, outDir := t.TempDir(), t.TempDir()
			content := bytes.Repeat([]byte("relay-ready "), 50_000)
			path := filepath.Join(source, "ready.bin")
			if err := os.WriteFile(path, content, 0o644); err != nil {
				t.Fatal(err)
			}
			filesInfo, folders, totalFolders, err := GetFilesInfo([]string{path}, false, false, nil)
			if err != nil {
				t.Fatal(err)
			}

			var calls atomic.Int32
			ready := make(chan string, 4)
			code := fmt.Sprintf("ready-%d", time.Now().UnixNano())
			sender, err := newTestClient(Options{
				IsSender: true, SharedSecret: code,
				RelayAddress: relay.address, RelayPassword: "pass123",
				RelayPorts:   freeConsecutiveTestPorts(t, 5),
				DisableLocal: disableLocal, DisableClipboard: true, NoPrompt: true,
				Curve: "p256", Transport: TransportRelay, Quiet: true,
				OnRelayReady: func(localRelayPort string) {
					calls.Add(1)
					ready <- localRelayPort
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			results := make(chan error, 2)
			go func() { results <- sender.Send(filesInfo, folders, totalFolders) }()

			var port string
			select {
			case port = <-ready:
			case err := <-results:
				t.Fatalf("Send ended before OnRelayReady: %v", err)
			case <-time.After(15 * time.Second):
				t.Fatal("OnRelayReady was not called before a receiver joined")
			}
			if disableLocal {
				if port != "" {
					t.Fatalf("local relay port = %q with DisableLocal, want empty", port)
				}
			} else if port == "" || port != sender.localRelayPort {
				t.Fatalf("local relay port = %q, want the sender's local relay port %q", port, sender.localRelayPort)
			}

			receiveOptions := Options{
				SharedSecret: code, RelayAddress: relay.address, RelayPassword: "pass123",
				DisableLocal: true, DisableClipboard: true, NoPrompt: true, Overwrite: true,
				Curve: "p256", OutDir: outDir, Quiet: true,
			}
			if !disableLocal {
				// Dial the sender's local relay directly, as `croc group` does (D8).
				receiveOptions.DisableLocal = false
				receiveOptions.IP = net.JoinHostPort("127.0.0.1", port)
			}
			receiver, err := newTestClient(receiveOptions)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { cancelClients(sender, receiver) })
			go func() { results <- receiver.Receive() }()
			waitForTransferResults(t, results, 2, 30*time.Second, sender, receiver)

			got, err := os.ReadFile(filepath.Join(outDir, "ready.bin"))
			if err != nil || !bytes.Equal(got, content) {
				t.Fatalf("received %d bytes, %v; want %d bytes", len(got), err, len(content))
			}
			if n := calls.Load(); n != 1 {
				t.Fatalf("OnRelayReady called %d times, want 1", n)
			}
		})
	}
}
