package relayhealth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/tcp"
)

// The test executable doubles as a controlled client to exercise subprocess
// failures and payload verification without depending on public infrastructure.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--relay" {
		os.Exit(fixtureClient())
	}
	os.Exit(m.Run())
}

func fixtureClient() int {
	flagValue := func(flag string) string {
		index := slices.Index(os.Args, flag)
		if index >= 0 && index+1 < len(os.Args) {
			return os.Args[index+1]
		}
		return ""
	}
	mode := flagValue("--relay")
	name := "receiver"
	if slices.Contains(os.Args, "send") {
		name = "sender"
	}
	// A failing peer can cancel this client mid-write. Publish only complete PIDs.
	pidFile := name + ".pid"
	if err := os.WriteFile(pidFile+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return 1
	}
	if err := os.Rename(pidFile+".tmp", pidFile); err != nil {
		return 1
	}
	if mode == "fixture-fail" || (mode == "fixture-retry" && strings.Contains(os.Getenv("CROC_CONFIG_DIR"), "attempt-1")) {
		return 1
	}
	if mode == "fixture-stall" || (mode == "fixture-sender-fail" && name == "receiver") {
		time.Sleep(time.Minute)
		return 1
	}
	if mode == "fixture-sender-fail" {
		return 1
	}
	if name == "sender" || mode == "fixture-missing" {
		return 0
	}
	payload, err := os.ReadFile("healthcheck.bin")
	if err != nil {
		return 1
	}
	if mode == "fixture-corrupt" {
		payload[0] ^= 0xff
	}
	if err := os.WriteFile(filepath.Join(flagValue("--out"), "healthcheck.bin"), payload, 0o600); err != nil {
		return 1
	}
	return 0
}

func TestRunTransfer(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		mode string
		want string
	}{
		{"fixture-pass", ""},
		{"fixture-fail", "exit status"},
		{"fixture-sender-fail", "sender: exit status"},
		{"fixture-stall", "context deadline exceeded"},
		{"fixture-missing", "read received payload"},
		{"fixture-corrupt", "does not match"},
	} {
		t.Run(fixture.mode, func(t *testing.T) {
			directory := t.TempDir()
			timeout := 5 * time.Second
			if fixture.mode == "fixture-stall" {
				timeout = time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			started := time.Now()
			err := runTransfer(ctx, binary, fixture.mode, directory)
			if fixture.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), fixture.want) {
				t.Fatalf("got %v; want error containing %q", err, fixture.want)
			}
			if time.Since(started) > timeout+2*time.Second {
				t.Fatal("subprocess cleanup exceeded the deadline")
			}
			// Wait must have reaped every client before runTransfer returns.
			for _, name := range []string{"sender", "receiver"} {
				data, err := os.ReadFile(filepath.Join(directory, name+".pid"))
				if os.IsNotExist(err) { // A failing peer can cancel startup.
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				pid, err := strconv.Atoi(string(data))
				if err != nil {
					t.Fatal(err)
				}
				process, err := os.FindProcess(pid)
				if err == nil && process.Signal(syscall.Signal(0)) == nil {
					t.Errorf("%s process %d still running", name, pid)
				}
			}
		})
	}
}

func TestCheckRelayRetriesAndContinues(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opts := checkOptions{binary, t.TempDir(), 3, 5 * time.Second, time.Millisecond}
	for _, fixture := range []struct {
		mode     string
		attempts int
		failed   bool
	}{
		{"fixture-fail", 3, true},
		{"fixture-retry", 2, false},
		{"fixture-pass", 1, false},
	} {
		attempts, err := checkRelay(t.Context(), fixture.mode, opts, t.Logf)
		if attempts != fixture.attempts || (err != nil) != fixture.failed {
			t.Fatalf("%s: attempts=%d err=%v", fixture.mode, attempts, err)
		}
	}
}

func TestLocalRelayTransfer(t *testing.T) {
	binary := os.Getenv("CROC_HEALTHCHECK_BINARY")
	if binary == "" {
		t.Skip("set CROC_HEALTHCHECK_BINARY to exercise a real local relay")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var listeners []net.Listener
	for range 2 {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { listener.Close() })
		listeners = append(listeners, listener)
	}
	_, dataPort, err := net.SplitHostPort(listeners[1].Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, len(listeners))
	for _, listener := range listeners {
		go func() {
			done <- tcp.RunWithListener(listener, models.DEFAULT_PASSPHRASE, tcp.WithCtx(ctx), tcp.WithBanner(dataPort), tcp.WithLogLevel("error"))
		}()
	}
	t.Cleanup(func() {
		cancel()
		for range listeners {
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(5 * time.Second):
				t.Error("local relay did not stop")
			}
		}
	})
	t.Run("healthy", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := runTransfer(ctx, binary, listeners[0].Addr().String(), t.TempDir()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		if err := listeners[0].Close(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if err := runTransfer(ctx, binary, listeners[0].Addr().String(), t.TempDir()); err == nil {
			t.Fatal("unreachable relay passed")
		}
	})
	t.Run("stalled", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := runTransfer(ctx, binary, listener.Addr().String(), t.TempDir()); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(fmt.Errorf("stalled relay: %w", err))
		}
	})
}
