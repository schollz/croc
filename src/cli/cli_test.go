package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homura-ai/akesi/internal/cli"
	"github.com/homura-ai/akesi/src/akesi"
	"github.com/homura-ai/akesi/src/codephrase"
	"github.com/homura-ai/akesi/src/models"
	"github.com/homura-ai/akesi/src/publicrelay"
	"github.com/homura-ai/akesi/src/tcp"
	"github.com/stretchr/testify/require"
)

type blockingCLIReader struct {
	started chan struct{}
	release chan struct{}
}

func (r *blockingCLIReader) Read([]byte) (int, error) {
	select {
	case <-r.started:
	default:
		close(r.started)
	}
	<-r.release
	return 0, io.EOF
}

func TestCopyStdinContextCancelsAndRemovesTemporaryFile(t *testing.T) {
	t.Chdir(t.TempDir())
	reader := &blockingCLIReader{started: make(chan struct{}), release: make(chan struct{})}
	defer close(reader.release)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := copyStdinContext(ctx, reader)
		result <- err
	}()
	<-reader.started
	started := time.Now()
	cancel()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
		require.Less(t, time.Since(started), 500*time.Millisecond)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stdin copy did not stop after cancellation")
	}
	matches, err := filepath.Glob("croc-stdin-*")
	if err != nil {
		t.Fatal(err)
	}
	require.Empty(t, matches, "canceled stdin copy left a temporary file")
}

func TestSendHandlesUnavailableStdin(t *testing.T) {
	stdin, err := os.CreateTemp(t.TempDir(), "closed-stdin")
	if err != nil {
		t.Fatal(err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if stat, err := stdin.Stat(); err == nil || stat != nil {
		t.Fatalf("closed stdin Stat() = (%v, %v), want (nil, error)", stat, err)
	}

	oldStdin := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() { os.Stdin = oldStdin })
	t.Setenv("AKESI_DO_CHECK", "0")

	for _, args := range [][]string{
		{"akesi", "send"},
		{"akesi", "--ignore-stdin", "send"},
	} {
		err := newApp().Run(args)
		require.EqualError(t, err, "must specify file: akesi send [filename(s) or folder]")
	}
}

func TestRelayMaxRoomsOpenConfiguration(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		unsetEnv(t, "AKESI_MAX_ROOMS_OPEN")
		got := runRelayWithCapturedMaxRooms(t, []string{"akesi", "relay"})
		if got != tcp.DEFAULT_MAX_ROOMS_OPEN {
			t.Fatalf("default max rooms open = %d, want %d", got, tcp.DEFAULT_MAX_ROOMS_OPEN)
		}
	})

	t.Run("flag", func(t *testing.T) {
		unsetEnv(t, "AKESI_MAX_ROOMS_OPEN")
		got := runRelayWithCapturedMaxRooms(t, []string{"akesi", "relay", "--max-rooms-open", "17"})
		if got != 17 {
			t.Fatalf("flag max rooms open = %d, want 17", got)
		}
	})

	t.Run("environment", func(t *testing.T) {
		t.Setenv("AKESI_MAX_ROOMS_OPEN", "23")
		got := runRelayWithCapturedMaxRooms(t, []string{"akesi", "relay"})
		if got != 23 {
			t.Fatalf("environment max rooms open = %d, want 23", got)
		}
	})
}

func TestRelayRejectsNonPositiveMaxRoomsOpen(t *testing.T) {
	for _, value := range []string{"0", "-1"} {
		t.Run(value, func(t *testing.T) {
			unsetEnv(t, "AKESI_MAX_ROOMS_OPEN")
			app := newApp()
			err := app.Run([]string{"akesi", "relay", "--max-rooms-open=" + value})
			if err == nil {
				t.Fatalf("--max-rooms-open=%s unexpectedly succeeded", value)
			}
			if got := err.Error(); got != "--max-rooms-open must be positive" {
				t.Fatalf("unexpected error: %q", got)
			}
		})
	}
}

func TestRelayStopsPromptlyWhenCommandContextIsCanceled(t *testing.T) {
	listeners := make([]net.Listener, 0, 2)
	ports := make([]string, 0, 2)
	for range 2 {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, listener)
		_, port, err := net.SplitHostPort(listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		ports = append(ports, port)
	}
	for _, listener := range listeners {
		_ = listener.Close()
	}

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- newApp().RunContext(ctx, []string{
			"akesi", "relay", "--host", "127.0.0.1", "--ports", strings.Join(ports, ","),
		})
	}()
	address := net.JoinHostPort("127.0.0.1", ports[0])
	require.Eventually(t, func() bool { return tcp.PingServer(address) == nil }, 2*time.Second, 10*time.Millisecond)
	started := time.Now()
	cancel()
	select {
	case err := <-result:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("relay cancellation returned %v", err)
		}
		if elapsed := time.Since(started); elapsed >= 500*time.Millisecond {
			t.Fatalf("relay cancellation took %s", elapsed)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("relay did not stop after command context cancellation")
	}
}

func TestRelayHandshakeGuardConfiguration(t *testing.T) {
	for _, key := range []string{"AKESI_MAX_PENDING_HANDSHAKES_PER_SOURCE", "AKESI_FIRST_MESSAGE_TIMEOUT"} {
		unsetEnv(t, key)
	}
	t.Run("defaults", func(t *testing.T) {
		unsetEnv(t, "AKESI_MAX_PENDING_HANDSHAKES")
		unsetEnv(t, "AKESI_HANDSHAKE_TIMEOUT")
		got := runRelayWithCapturedConfig(t, []string{"akesi", "relay"})
		if got.maxPendingHandshakes != tcp.DEFAULT_MAX_PENDING_HANDSHAKES {
			t.Fatalf("default max pending handshakes = %d, want %d", got.maxPendingHandshakes, tcp.DEFAULT_MAX_PENDING_HANDSHAKES)
		}
		if got.handshakeTimeout != tcp.DEFAULT_HANDSHAKE_TIMEOUT {
			t.Fatalf("default handshake timeout = %s, want %s", got.handshakeTimeout, tcp.DEFAULT_HANDSHAKE_TIMEOUT)
		}
		if got.maxPendingHandshakesPerSource != tcp.DEFAULT_MAX_PENDING_HANDSHAKES_PER_SOURCE || got.firstMessageTimeout != tcp.DEFAULT_FIRST_MESSAGE_TIMEOUT {
			t.Fatalf("unexpected source/first-message defaults: %+v", got)
		}
	})

	t.Run("flags", func(t *testing.T) {
		unsetEnv(t, "AKESI_MAX_PENDING_HANDSHAKES")
		unsetEnv(t, "AKESI_HANDSHAKE_TIMEOUT")
		got := runRelayWithCapturedConfig(t, []string{
			"akesi", "relay",
			"--max-pending-handshakes", "19",
			"--handshake-timeout", "7m",
			"--max-pending-handshakes-per-source", "83",
			"--first-message-timeout", "9m",
		})
		if got.maxPendingHandshakes != 19 {
			t.Fatalf("max pending handshakes = %d, want 19", got.maxPendingHandshakes)
		}
		if got.handshakeTimeout != 7*time.Minute {
			t.Fatalf("handshake timeout = %s, want 7m", got.handshakeTimeout)
		}
		if got.maxPendingHandshakesPerSource != 83 || got.firstMessageTimeout != 9*time.Minute {
			t.Fatalf("unexpected source/first-message flags: %+v", got)
		}
	})

	t.Run("environment", func(t *testing.T) {
		t.Setenv("AKESI_MAX_PENDING_HANDSHAKES", "23")
		t.Setenv("AKESI_HANDSHAKE_TIMEOUT", "8m")
		t.Setenv("AKESI_MAX_PENDING_HANDSHAKES_PER_SOURCE", "31")
		t.Setenv("AKESI_FIRST_MESSAGE_TIMEOUT", "10m")
		got := runRelayWithCapturedConfig(t, []string{"akesi", "relay"})
		if got.maxPendingHandshakes != 23 {
			t.Fatalf("max pending handshakes = %d, want 23", got.maxPendingHandshakes)
		}
		if got.handshakeTimeout != 8*time.Minute {
			t.Fatalf("handshake timeout = %s, want 8m", got.handshakeTimeout)
		}
		if got.maxPendingHandshakesPerSource != 31 || got.firstMessageTimeout != 10*time.Minute {
			t.Fatalf("unexpected source/first-message environment: %+v", got)
		}
	})
	t.Run("flags override environment", func(t *testing.T) {
		t.Setenv("AKESI_MAX_PENDING_HANDSHAKES_PER_SOURCE", "8")
		t.Setenv("AKESI_FIRST_MESSAGE_TIMEOUT", "2m")
		got := runRelayWithCapturedConfig(t, []string{"akesi", "relay", "--max-pending-handshakes-per-source=3", "--first-message-timeout=7s"})
		if got.maxPendingHandshakesPerSource != 3 || got.firstMessageTimeout != 7*time.Second {
			t.Fatalf("flags did not override environment: %+v", got)
		}
	})
}

func TestRelayRejectsNonPositiveHandshakeGuards(t *testing.T) {
	tests := []struct {
		name string
		arg  string
		want string
	}{
		{name: "zero pending", arg: "--max-pending-handshakes=0", want: "--max-pending-handshakes must be positive"},
		{name: "negative pending", arg: "--max-pending-handshakes=-1", want: "--max-pending-handshakes must be positive"},
		{name: "zero source pending", arg: "--max-pending-handshakes-per-source=0", want: "--max-pending-handshakes-per-source must be positive"},
		{name: "negative source pending", arg: "--max-pending-handshakes-per-source=-1", want: "--max-pending-handshakes-per-source must be positive"},
		{name: "zero first message timeout", arg: "--first-message-timeout=0s", want: "--first-message-timeout must be positive"},
		{name: "negative first message timeout", arg: "--first-message-timeout=-1s", want: "--first-message-timeout must be positive"},
		{name: "zero timeout", arg: "--handshake-timeout=0s", want: "--handshake-timeout must be positive"},
		{name: "negative timeout", arg: "--handshake-timeout=-1s", want: "--handshake-timeout must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			unsetEnv(t, "AKESI_MAX_PENDING_HANDSHAKES")
			unsetEnv(t, "AKESI_HANDSHAKE_TIMEOUT")
			unsetEnv(t, "AKESI_MAX_PENDING_HANDSHAKES_PER_SOURCE")
			unsetEnv(t, "AKESI_FIRST_MESSAGE_TIMEOUT")
			err := newApp().Run([]string{"akesi", "relay", tt.arg})
			if err == nil {
				t.Fatalf("%s unexpectedly succeeded", tt.arg)
			}
			if err.Error() != tt.want {
				t.Fatalf("unexpected error: %q", err)
			}
		})
	}
}

func TestRelayAdmissionLimitConfiguration(t *testing.T) {
	for _, key := range []string{"AKESI_SOURCE_JOIN_LIMIT", "AKESI_ROOM_JOIN_LIMIT", "AKESI_JOIN_LIMIT_WINDOW"} {
		unsetEnv(t, key)
	}
	t.Run("defaults", func(t *testing.T) {
		got := runRelayWithCapturedConfig(t, []string{"akesi", "relay"})
		if got.sourceJoinLimit != tcp.DEFAULT_SOURCE_JOIN_LIMIT ||
			got.roomJoinLimit != tcp.DEFAULT_ROOM_JOIN_LIMIT ||
			got.joinLimitWindow != tcp.DEFAULT_JOIN_LIMIT_WINDOW {
			t.Fatalf("unexpected default admission configuration: %+v", got)
		}
	})
	t.Run("flags", func(t *testing.T) {
		got := runRelayWithCapturedConfig(t, []string{
			"akesi", "relay",
			"--source-join-limit", "12",
			"--room-join-limit", "5",
			"--join-limit-window", "45s",
		})
		if got.sourceJoinLimit != 12 || got.roomJoinLimit != 5 || got.joinLimitWindow != 45*time.Second {
			t.Fatalf("unexpected flag admission configuration: %+v", got)
		}
	})
	t.Run("environment", func(t *testing.T) {
		t.Setenv("AKESI_SOURCE_JOIN_LIMIT", "13")
		t.Setenv("AKESI_ROOM_JOIN_LIMIT", "4")
		t.Setenv("AKESI_JOIN_LIMIT_WINDOW", "30s")
		got := runRelayWithCapturedConfig(t, []string{"akesi", "relay"})
		if got.sourceJoinLimit != 13 || got.roomJoinLimit != 4 || got.joinLimitWindow != 30*time.Second {
			t.Fatalf("unexpected environment admission configuration: %+v", got)
		}
	})
}

func TestRelayRejectsNonPositiveAdmissionLimits(t *testing.T) {
	tests := []struct {
		arg  string
		want string
	}{
		{arg: "--source-join-limit=0", want: "--source-join-limit must be positive"},
		{arg: "--room-join-limit=-1", want: "--room-join-limit must be positive"},
		{arg: "--join-limit-window=0s", want: "--join-limit-window must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.arg, func(t *testing.T) {
			for _, key := range []string{"AKESI_SOURCE_JOIN_LIMIT", "AKESI_ROOM_JOIN_LIMIT", "AKESI_JOIN_LIMIT_WINDOW"} {
				unsetEnv(t, key)
			}
			err := newApp().Run([]string{"akesi", "relay", tt.arg})
			if err == nil || err.Error() != tt.want {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func runRelayWithCapturedMaxRooms(t *testing.T, args []string) int {
	t.Helper()
	return runRelayWithCapturedConfig(t, args).maxRoomsOpen
}

type capturedRelayConfig struct {
	maxRoomsOpen                  int
	maxPendingHandshakes          int
	maxPendingHandshakesPerSource int
	firstMessageTimeout           time.Duration
	handshakeTimeout              time.Duration
	sourceJoinLimit               int
	roomJoinLimit                 int
	joinLimitWindow               time.Duration
}

func runRelayWithCapturedConfig(t *testing.T, args []string) capturedRelayConfig {
	t.Helper()
	app := newApp()
	var got capturedRelayConfig
	for _, command := range app.Commands {
		if command.Name != "relay" {
			continue
		}
		command.Action = func(ctx *cli.Context) error {
			got.maxRoomsOpen = ctx.Int("max-rooms-open")
			got.maxPendingHandshakes = ctx.Int("max-pending-handshakes")
			got.maxPendingHandshakesPerSource = ctx.Int("max-pending-handshakes-per-source")
			got.firstMessageTimeout = ctx.Duration("first-message-timeout")
			got.handshakeTimeout = ctx.Duration("handshake-timeout")
			got.sourceJoinLimit = ctx.Int("source-join-limit")
			got.roomJoinLimit = ctx.Int("room-join-limit")
			got.joinLimitWindow = ctx.Duration("join-limit-window")
			return nil
		}
		if err := app.Run(args); err != nil {
			t.Fatalf("parse relay configuration: %v", err)
		}
		return got
	}
	t.Fatal("relay command not found")
	return capturedRelayConfig{}
}

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	oldValue, wasSet := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unset %s: %v", key, err)
	}
	t.Cleanup(func() {
		if wasSet {
			if err := os.Setenv(key, oldValue); err != nil {
				t.Errorf("restore %s: %v", key, err)
			}
			return
		}
		if err := os.Unsetenv(key); err != nil {
			t.Errorf("clear %s: %v", key, err)
		}
	})
}

func TestWritePrivateConfigFile(t *testing.T) {
	tests := []struct {
		name     string
		existing bool
	}{
		{name: "new config"},
		{name: "existing permissive config", existing: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.json")
			if tt.existing {
				if err := os.WriteFile(configPath, []byte("old secret"), 0o644); err != nil {
					t.Fatalf("create existing config: %v", err)
				}
				if err := os.Chmod(configPath, 0o644); err != nil {
					t.Fatalf("make existing config permissive: %v", err)
				}
			}

			want := []byte(`{"RelayPassword":"new secret"}`)
			if err := writePrivateConfigFile(configPath, want); err != nil {
				t.Fatalf("write private config: %v", err)
			}

			got, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatalf("read config: %v", err)
			}
			if string(got) != string(want) {
				t.Fatalf("config contents = %q, want %q", got, want)
			}

			if runtime.GOOS != "windows" {
				info, err := os.Stat(configPath)
				if err != nil {
					t.Fatalf("stat config: %v", err)
				}
				if gotMode := info.Mode().Perm(); gotMode != 0o600 {
					t.Fatalf("config permissions = %o, want 600", gotMode)
				}
			}
		})
	}
}

// determinePass should trim a pass from --pass/AKESI_PASS, not just from a file.
func TestDeterminePassTrimsEnvValue(t *testing.T) {
	set := flag.NewFlagSet("test", flag.ContinueOnError)
	set.String("pass", "", "")
	if err := set.Set("pass", "pass123\n"); err != nil {
		t.Fatalf("failed to set flag: %v", err)
	}
	ctx := cli.NewContext(nil, set, nil)

	got := determinePass(ctx)
	want := "pass123"
	if got != want {
		t.Errorf("determinePass(%q) = %q, want %q", "pass123\\n", got, want)
	}
}

func TestRevokeIsRootFlag(t *testing.T) {
	app := newApp()
	var revoke string
	app.Action = func(ctx *cli.Context) error {
		revoke = ctx.String("revoke")
		return nil
	}

	if err := app.Run([]string{"akesi", "--revoke", "transfer-id"}); err != nil {
		t.Fatalf("parse --revoke: %v", err)
	}
	if revoke != "transfer-id" {
		t.Fatalf("--revoke = %q, want transfer-id", revoke)
	}
	for _, command := range app.Commands {
		if command.Name == "revoke" {
			t.Fatal("revoke should not be registered as a subcommand")
		}
	}
}

func TestTransportIsSendOnlyAndDefaultsToAuto(t *testing.T) {
	app := newApp()
	var got string
	var sendHasTransport bool
	for _, command := range app.Commands {
		if command.Name == "send" {
			for _, sendFlag := range command.Flags {
				if sendFlag.Names()[0] == "transport" {
					sendHasTransport = true
					break
				}
			}
			command.Action = func(ctx *cli.Context) error {
				got = ctx.String("transport")
				return nil
			}
		}
	}
	if err := app.Run([]string{"akesi", "send"}); err != nil {
		t.Fatalf("parse default transport: %v", err)
	}
	if got != "auto" {
		t.Fatalf("default transport = %q, want auto", got)
	}
	if err := app.Run([]string{"akesi", "send", "--transport", "derp"}); err != nil {
		t.Fatalf("parse --transport derp: %v", err)
	}
	if got != "derp" {
		t.Fatalf("transport = %q, want derp", got)
	}
	if !sendHasTransport {
		t.Fatal("--transport is not registered on the send command")
	}
	for _, rootFlag := range app.Flags {
		if rootFlag.Names()[0] == "transport" {
			t.Fatal("--transport must not be registered as a root flag")
		}
	}
	if err := newApp().Run([]string{"akesi", "--transport", "derp", "code"}); err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Fatalf("receiver-side --transport error = %v", err)
	}
}

func TestTransportRejectsInvalidValuesAndIncompatibleCLIOptions(t *testing.T) {
	type transportErrorTest struct {
		name string
		args []string
		want string
	}
	tests := []transportErrorTest{
		{
			name: "invalid",
			args: []string{"akesi", "--ignore-stdin", "send", "--transport", "magic", "--text", "hello"},
			want: `invalid transport "magic" (choose auto, derp, direct, or relay)`,
		},
		{
			name: "local direct",
			args: []string{"akesi", "--local", "--ignore-stdin", "send", "--transport", "direct", "--text", "hello"},
			want: "--transport must be auto for local-only transfers",
		},
		{
			name: "stored direct",
			args: []string{"akesi", "--ignore-stdin", "send", "--transport", "direct", "--store", "unused"},
			want: "--transport must be auto for stored transfers",
		},
		{
			name: "local derp",
			args: []string{"akesi", "--local", "--ignore-stdin", "send", "--transport", "derp", "--text", "hello"},
			want: "--transport must be auto for local-only transfers",
		},
		{
			name: "local relay",
			args: []string{"akesi", "--local", "--ignore-stdin", "send", "--transport", "relay", "--text", "hello"},
			want: "--transport must be auto for local-only transfers",
		},
		{
			name: "direct threshold with relay",
			args: []string{"akesi", "--ignore-stdin", "send", "--transport", "relay", "--direct-threshold", "0", "--text", "hello"},
			want: "--direct-threshold only applies to --transport auto",
		},
		{
			name: "invalid direct threshold",
			args: []string{"akesi", "--ignore-stdin", "send", "--direct-threshold", "lots", "--text", "hello"},
			want: `--direct-threshold: invalid byte size "lots"`,
		},
		{
			name: "stored derp",
			args: []string{"akesi", "--ignore-stdin", "send", "--transport", "derp", "--store", "unused"},
			want: "--transport must be auto for stored transfers",
		},
		{
			name: "stored relay",
			args: []string{"akesi", "--ignore-stdin", "send", "--transport", "relay", "--store", "unused"},
			want: "--transport must be auto for stored transfers",
		},
	}
	if _, downgraded, err := akesi.ResolveTransportMode(string(akesi.TransportDERP)); err != nil {
		t.Fatal(err)
	} else if !downgraded {
		tests = append(tests, transportErrorTest{
			name: "qrcode",
			args: []string{"akesi", "--ignore-stdin", "send", "--transport", "derp", "--qrcode", "unused"},
			want: "--transport derp cannot be combined with --qrcode",
		}, transportErrorTest{
			name: "qrcode direct",
			args: []string{"akesi", "--ignore-stdin", "send", "--transport", "direct", "--qrcode", "unused"},
			want: "--transport direct cannot be combined with --qrcode",
		})
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := newApp().Run(test.args)
			if err == nil || err.Error() != test.want {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestSendHashDefaultsToXXHash(t *testing.T) {
	app := newApp()
	var algorithm string
	for _, command := range app.Commands {
		if command.Name == "send" {
			command.Action = func(ctx *cli.Context) error {
				algorithm = ctx.String("hash")
				return nil
			}
		}
	}
	if err := app.Run([]string{"akesi", "send"}); err != nil {
		t.Fatal(err)
	}
	if algorithm != "xxhash" {
		t.Fatalf("default hash = %q", algorithm)
	}
}

func TestStoreDownloadsFlagParsing(t *testing.T) {
	for _, testCase := range []struct {
		name string
		args []string
		want int
	}{
		{name: "default", args: []string{"akesi", "send"}, want: 1},
		{name: "custom", args: []string{"akesi", "send", "--store-downloads", "4"}, want: 4},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				var got int
				command.Action = func(ctx *cli.Context) error {
					got = ctx.Int("store-downloads")
					return nil
				}
				if err := app.Run(testCase.args); err != nil {
					t.Fatalf("parse store downloads: %v", err)
				}
				if got != testCase.want {
					t.Fatalf("store downloads = %d, want %d", got, testCase.want)
				}
				return
			}
			t.Fatal("send command not found")
		})
	}
}

func TestStoreExpirationFlagParsing(t *testing.T) {
	for _, testCase := range []struct {
		name string
		args []string
		want string
	}{
		{name: "default", args: []string{"akesi", "send"}, want: "1d"},
		{name: "custom", args: []string{"akesi", "send", "--store-expiration", "3d"}, want: "3d"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				var got string
				command.Action = func(ctx *cli.Context) error {
					got = ctx.String("store-expiration")
					return nil
				}
				if err := app.Run(testCase.args); err != nil {
					t.Fatalf("parse store expiration: %v", err)
				}
				if got != testCase.want {
					t.Fatalf("store expiration = %q, want %q", got, testCase.want)
				}
				return
			}
			t.Fatal("send command not found")
		})
	}
}

func TestStoredSendRejectsInvalidExpiration(t *testing.T) {
	err := newApp().Run([]string{
		"akesi",
		"--ignore-stdin",
		"send",
		"--store",
		"--store-expiration=30s",
		"unused-file",
	})
	if err == nil || !strings.Contains(err.Error(), "invalid --store-expiration") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStoredSendRejectsNonPositiveDownloadCount(t *testing.T) {
	for _, value := range []string{"0", "-1"} {
		t.Run(value, func(t *testing.T) {
			err := newApp().Run([]string{
				"akesi",
				"--ignore-stdin",
				"send",
				"--store",
				"--store-downloads=" + value,
				"unused-file",
			})
			if err == nil || err.Error() != "--store-downloads must be positive" {
				t.Fatalf("unexpected error for %s downloads: %v", value, err)
			}
		})
	}
}

func TestServeIsNotRegistered(t *testing.T) {
	for _, command := range newApp().Commands {
		if command.Name == "serve" {
			t.Fatal("serve belongs to the standalone akesi-web binary")
		}
	}
	if err := newApp().Run([]string{"akesi", "serve"}); err == nil || err.Error() != "the web server has moved to the standalone akesi-web binary" {
		t.Fatalf("akesi serve error = %v", err)
	}
}

func TestParseRelayPorts(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "plain comma separated",
			in:   "9009,9010,9011",
			want: []string{"9009", "9010", "9011"},
		},
		{
			name: "spaces after commas are trimmed",
			in:   "9009, 9010, 9011",
			want: []string{"9009", "9010", "9011"},
		},
		{
			name: "surrounding and trailing empties are dropped",
			in:   " 9009 ,, 9010 ,",
			want: []string{"9009", "9010"},
		},
		{
			name: "single port",
			in:   "9009",
			want: []string{"9009"},
		},
		{
			name: "empty string yields no ports",
			in:   "",
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseRelayPorts(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseRelayPorts(%q) = %#v, want %#v", tt.in, got, tt.want)
			}
		})
	}
}

func TestResolveSendSharedSecret(t *testing.T) {
	t.Run("uses env secret", func(t *testing.T) {
		got := resolveSendSharedSecret("generated-secret", "password-example")
		if got != "password-example" {
			t.Fatalf("expected env secret, got %q", got)
		}
	})

	t.Run("falls back to existing secret when env is empty", func(t *testing.T) {
		got := resolveSendSharedSecret("generated-secret", "")
		if got != "generated-secret" {
			t.Fatalf("expected existing secret, got %q", got)
		}
	})
}

func TestUsesPublicRelayOnlyForUnmodifiedDefaults(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		mutate     func(*akesi.Options)
		wantPublic bool
	}{
		{name: "defaults", args: []string{"akesi", "send"}, wantPublic: true},
		{name: "explicit relay", args: []string{"akesi", "--relay", "relay.example:9009", "send"}},
		{name: "explicit relay6", args: []string{"akesi", "--relay6", "[::1]:9009", "send"}},
		{name: "local only", args: []string{"akesi", "--local", "send"}},
		{
			name: "remembered custom relay",
			args: []string{"akesi", "send"},
			mutate: func(options *akesi.Options) {
				options.RelayAddress = "remembered.example:9009"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				var got bool
				command.Action = func(ctx *cli.Context) error {
					options := akesi.Options{
						RelayAddress:  ctx.String("relay"),
						RelayAddress6: ctx.String("relay6"),
						OnlyLocal:     ctx.Bool("local"),
					}
					if tt.mutate != nil {
						tt.mutate(&options)
					}
					got = usesPublicRelay(ctx, options)
					return nil
				}
				if err := app.Run(tt.args); err != nil {
					t.Fatal(err)
				}
				if got != tt.wantPublic {
					t.Fatalf("usesPublicRelay = %v, want %v", got, tt.wantPublic)
				}
				return
			}
			t.Fatal("send command not found")
		})
	}
}

func TestAssignPublicRelayForCode(t *testing.T) {
	tests := map[string]string{
		"Word-word-word":    "1.getcroc.com:9009",
		"poker-hedge-floss": "2.getcroc.com:9009",
		"acid-acorn-acre":   "3.getcroc.com:9009",
		"custom-passphrase": "4.getcroc.com:9009",
	}
	for code, address := range tests {
		options := akesi.Options{SharedSecret: code, RelayAddress6: models.DEFAULT_RELAY6}
		if err := assignPublicRelayForCode(&options); err != nil {
			t.Fatalf("assign %q: %v", code, err)
		}
		if options.RelayAddress != address || options.RelayAddress6 != "" || !options.PublicRelay {
			t.Fatalf("assign %q = %#v", code, options)
		}
	}
}

func TestAssignPublicRelayIgnoresSenderAddress(t *testing.T) {
	for _, code := range []string{"Word-word-word", "poker-hedge-floss", "acid-acorn-acre", "custom-passphrase"} {
		plain := akesi.Options{SharedSecret: code, RelayAddress6: models.DEFAULT_RELAY6}
		withAddress := akesi.Options{
			SharedSecret:  codephrase.WithSenderAddress(code, netip.MustParseAddrPort("203.0.113.7:9009")),
			RelayAddress6: models.DEFAULT_RELAY6,
		}
		if err := assignPublicRelayForCode(&plain); err != nil {
			t.Fatal(err)
		}
		if err := assignPublicRelayForCode(&withAddress); err != nil {
			t.Fatal(err)
		}
		if withAddress.RelayAddress != plain.RelayAddress {
			t.Fatalf("%q with a sender address uses %s; the plain code uses %s", code, withAddress.RelayAddress, plain.RelayAddress)
		}
	}
}

func TestSelectBestPublicRelay(t *testing.T) {
	probe := func(ctx context.Context, address string, _ time.Duration) (time.Duration, error) {
		switch address {
		case publicrelay.Relays()[0]:
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(30 * time.Millisecond):
				return 30 * time.Millisecond, nil
			}
		case publicrelay.Relays()[1]:
			time.Sleep(10 * time.Millisecond)
			return 10 * time.Millisecond, nil
		default:
			return 0, errors.New("unavailable")
		}
	}
	index, err := selectBestPublicRelay(context.Background(), probe)
	if err != nil {
		t.Fatal(err)
	}
	if index != 1 {
		t.Fatalf("best relay index = %d, want 1", index)
	}
}

func TestSelectBestPublicRelayHonorsCommandCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	startedProbe := make(chan struct{}, len(publicrelay.Relays()))
	probe := func(ctx context.Context, _ string, _ time.Duration) (time.Duration, error) {
		startedProbe <- struct{}{}
		<-ctx.Done()
		return 0, ctx.Err()
	}
	result := make(chan error, 1)
	go func() {
		_, err := selectBestPublicRelay(ctx, probe)
		result <- err
	}()
	<-startedProbe
	started := time.Now()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("relay selection cancellation returned %v", err)
		}
		if elapsed := time.Since(started); elapsed >= 500*time.Millisecond {
			t.Fatalf("relay selection cancellation took %s", elapsed)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("relay selection did not stop after cancellation")
	}
}

func TestStoredSendHonorsCommandCancellation(t *testing.T) {
	configDirectory := t.TempDir()
	t.Setenv("AKESI_CONFIG_DIR", configDirectory)
	if err := writeVersionCheckCache(filepath.Join(configDirectory, versionCheckCacheName), versionCheckCache{
		CheckedAt: time.Now().UTC(), LatestVersion: Version,
	}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "payload.txt")
	if err := os.WriteFile(file, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, command := range [][]string{{"send", "--store"}, {"store"}} {
		t.Run(command[0], func(t *testing.T) {
			started := time.Now()
			args := append([]string{"akesi", "--ignore-stdin"}, command...)
			args = append(args, file)
			err := newApp().RunContext(ctx, args)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("stored send cancellation returned %v", err)
			}
			if elapsed := time.Since(started); elapsed >= 500*time.Millisecond {
				t.Fatalf("stored send cancellation took %s", elapsed)
			}
		})
	}
}

func TestBestPublicRelayCacheUsesAddressAndCurrentPoolOrder(t *testing.T) {
	t.Setenv("AKESI_CONFIG_DIR", t.TempDir())
	relays := []string{"one:9009", "two:9009", "three:9009"}
	if err := saveBestPublicRelay("two:9009"); err != nil {
		t.Fatal(err)
	}
	index, err := loadBestPublicRelay(relays)
	if err != nil {
		t.Fatal(err)
	}
	if index != 1 {
		t.Fatalf("cached relay index = %d, want 1", index)
	}
	index, err = loadBestPublicRelay([]string{"three:9009", "one:9009", "two:9009"})
	if err != nil {
		t.Fatal(err)
	}
	if index != 2 {
		t.Fatalf("reordered cached relay index = %d, want 2", index)
	}
	cacheFile, err := getBestRelayCacheFile(false)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(cacheFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("cache permissions = %o, want 600", got)
	}
}

func TestSelectPublicRelayCacheHitBypassesProbes(t *testing.T) {
	t.Setenv("AKESI_CONFIG_DIR", t.TempDir())
	relays := publicrelay.Relays()
	if err := saveBestPublicRelay(relays[2]); err != nil {
		t.Fatal(err)
	}
	probes := 0
	index, err := selectPublicRelay(context.Background(), func(context.Context, string, time.Duration) (time.Duration, error) {
		probes++
		return 0, errors.New("probe should not run")
	})
	if err != nil {
		t.Fatal(err)
	}
	if index != 2 || probes != 0 {
		t.Fatalf("selection = (%d, %d probes), want (2, 0)", index, probes)
	}
}

func TestSelectPublicRelayReplacesInvalidCache(t *testing.T) {
	for _, cached := range []string{"", "unknown:9009", " 2.getcroc.com:9009"} {
		t.Run(fmt.Sprintf("cached_%q", cached), func(t *testing.T) {
			configDir := t.TempDir()
			t.Setenv("AKESI_CONFIG_DIR", configDir)
			if err := os.WriteFile(filepath.Join(configDir, "best-relay"), []byte(cached), 0o600); err != nil {
				t.Fatal(err)
			}
			winner := publicrelay.Relays()[1]
			index, err := selectPublicRelay(context.Background(), func(ctx context.Context, address string, _ time.Duration) (time.Duration, error) {
				if address == winner {
					return time.Millisecond, nil
				}
				<-ctx.Done()
				return 0, ctx.Err()
			})
			if err != nil {
				t.Fatal(err)
			}
			if index != 1 {
				t.Fatalf("selected index = %d, want 1", index)
			}
			contents, err := os.ReadFile(filepath.Join(configDir, "best-relay"))
			if err != nil {
				t.Fatal(err)
			}
			if string(contents) != winner {
				t.Fatalf("cache = %q, want %q", contents, winner)
			}
		})
	}
}

func TestSelectPublicRelayIgnoresCacheWriteFailure(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(configPath, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AKESI_CONFIG_DIR", configPath)
	winner := publicrelay.Relays()[0]
	index, err := selectPublicRelay(context.Background(), func(ctx context.Context, address string, _ time.Duration) (time.Duration, error) {
		if address == winner {
			return time.Millisecond, nil
		}
		<-ctx.Done()
		return 0, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if index != 0 {
		t.Fatalf("selected index = %d, want 0", index)
	}
}

func TestRelayConnectionErrorClearsOnlyGeneratedPublicCache(t *testing.T) {
	tests := []struct {
		name      string
		generated bool
		err       error
		wantCache bool
	}{
		{name: "relay failure", generated: true, err: fmt.Errorf("send: %w", akesi.ErrRelayConnection)},
		{name: "peer failure", generated: true, err: errors.New("peer disconnected"), wantCache: true},
		{name: "custom code", err: akesi.ErrRelayConnection, wantCache: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("AKESI_CONFIG_DIR", t.TempDir())
			if err := saveBestPublicRelay(publicrelay.Relays()[0]); err != nil {
				t.Fatal(err)
			}
			clearBestPublicRelayOnSendError(test.generated, test.err)
			_, err := os.Stat(filepath.Join(os.Getenv("AKESI_CONFIG_DIR"), "best-relay"))
			if test.wantCache && err != nil {
				t.Fatalf("cache should remain: %v", err)
			}
			if !test.wantCache && !os.IsNotExist(err) {
				t.Fatalf("cache should be removed, stat error = %v", err)
			}
		})
	}
}

func TestShouldExitForUnixSendCode(t *testing.T) {
	tests := []struct {
		name                string
		goos                string
		codeFlagSet         bool
		classicInsecureMode bool
		envSecret           string
		want                bool
	}{
		{
			name:                "unix with code flag and no env exits",
			goos:                "linux",
			codeFlagSet:         true,
			classicInsecureMode: false,
			envSecret:           "",
			want:                true,
		},
		{
			name:                "unix with env set does not exit",
			goos:                "linux",
			codeFlagSet:         true,
			classicInsecureMode: false,
			envSecret:           "password-example",
			want:                false,
		},
		{
			name:                "classic mode does not exit",
			goos:                "linux",
			codeFlagSet:         true,
			classicInsecureMode: true,
			envSecret:           "",
			want:                false,
		},
		{
			name:                "windows does not exit",
			goos:                "windows",
			codeFlagSet:         true,
			classicInsecureMode: false,
			envSecret:           "",
			want:                false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shouldExitForUnixSendCode(tt.goos, tt.codeFlagSet, tt.classicInsecureMode, tt.envSecret)
			if got != tt.want {
				t.Fatalf("expected %v, got %v", tt.want, got)
			}
		})
	}
}

func TestApplyRememberedSendOptionsDisableClipboard(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		remembered bool
		want       bool
	}{
		{
			name:       "inherits remembered true",
			args:       []string{"akesi", "send"},
			remembered: true,
			want:       true,
		},
		{
			name:       "inherits remembered false",
			args:       []string{"akesi", "send"},
			remembered: false,
			want:       false,
		},
		{
			name:       "explicit false overrides remembered true",
			args:       []string{"akesi", "--disable-clipboard=false", "send"},
			remembered: true,
			want:       false,
		},
		{
			name:       "explicit true overrides remembered false",
			args:       []string{"akesi", "--disable-clipboard", "send"},
			remembered: false,
			want:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				var got akesi.Options
				command.Action = func(ctx *cli.Context) error {
					got.DisableClipboard = ctx.Bool("disable-clipboard")
					applyRememberedSendOptions(ctx, &got, akesi.Options{DisableClipboard: tt.remembered})
					return nil
				}
				if err := app.Run(tt.args); err != nil {
					t.Fatalf("apply remembered send options: %v", err)
				}
				if got.DisableClipboard != tt.want {
					t.Fatalf("DisableClipboard = %v, want %v", got.DisableClipboard, tt.want)
				}
				return
			}
			t.Fatal("send command not found")
		})
	}
}

func TestApplyRememberedSendOptionsTransport(t *testing.T) {
	for _, test := range []struct {
		name       string
		args       []string
		remembered akesi.TransportMode
		want       akesi.TransportMode
	}{
		{
			name:       "inherits remembered DERP",
			args:       []string{"akesi", "send"},
			remembered: akesi.TransportDERP,
			want:       akesi.TransportDERP,
		},
		{
			name:       "explicit relay overrides remembered DERP",
			args:       []string{"akesi", "send", "--transport", "relay"},
			remembered: akesi.TransportDERP,
			want:       akesi.TransportRelay,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				command.Action = func(ctx *cli.Context) error {
					got, err := akesi.ParseTransportMode(ctx.String("transport"))
					if err != nil {
						return err
					}
					options := akesi.Options{Transport: got}
					applyRememberedSendOptions(ctx, &options, akesi.Options{Transport: test.remembered})
					if options.Transport != test.want {
						t.Fatalf("Transport = %q, want %q", options.Transport, test.want)
					}
					return nil
				}
				if err := app.Run(test.args); err != nil {
					t.Fatal(err)
				}
				return
			}
			t.Fatal("send command not found")
		})
	}
}

func TestRememberedDirectThreshold(t *testing.T) {
	remembered := int64(16 << 20)
	for _, test := range []struct {
		name string
		args []string
		want *int64
	}{
		{name: "inherits remembered threshold", args: []string{"akesi", "send"}, want: &remembered},
		{name: "explicit threshold overrides remembered", args: []string{"akesi", "send", "--direct-threshold", "0"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				command.Action = func(ctx *cli.Context) error {
					var options akesi.Options
					applyRememberedSendOptions(ctx, &options, akesi.Options{AutoTailcatThreshold: &remembered})
					if (options.AutoTailcatThreshold == nil) != (test.want == nil) ||
						(test.want != nil && *options.AutoTailcatThreshold != *test.want) {
						t.Fatalf("AutoTailcatThreshold = %v, want %v", options.AutoTailcatThreshold, test.want)
					}
					return nil
				}
				if err := app.Run(test.args); err != nil {
					t.Fatal(err)
				}
				return
			}
			t.Fatal("send command not found")
		})
	}
}

func TestDirectThresholdRejectsRememberedNonAutoTransport(t *testing.T) {
	for _, remembered := range []akesi.TransportMode{akesi.TransportRelay, akesi.TransportDERP} {
		t.Run(string(remembered), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("AKESI_CONFIG_DIR", dir)
			if err := os.WriteFile(filepath.Join(dir, "send.json"), []byte(`{"Transport":"`+string(remembered)+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			// A fresh version-check cache keeps the background update check
			// from writing into the directory while it is being removed.
			if err := writeVersionCheckCache(filepath.Join(dir, versionCheckCacheName), versionCheckCache{
				CheckedAt: time.Now().UTC(), LatestVersion: Version,
			}); err != nil {
				t.Fatal(err)
			}
			// The relay refuses connections, so a send that slips past the
			// check fails fast instead of waiting for a receiver.
			err := newApp().Run([]string{"akesi", "--ignore-stdin", "--relay", "127.0.0.1:1", "send", "--no-local", "--direct-threshold", "0", "--text", "hello"})
			if err == nil || err.Error() != "--direct-threshold only applies to --transport auto" {
				t.Fatalf("error = %v; want the threshold to be rejected with a remembered %s transport", err, remembered)
			}
		})
	}
}

func TestWriteTailcatRelayFallbackWarning(t *testing.T) {
	for _, test := range []struct {
		name       string
		quiet      bool
		downgraded bool
		want       string
	}{
		{name: "downgraded", downgraded: true, want: tailcatRelayFallbackWarning + "\n"},
		{name: "quiet", quiet: true, downgraded: true},
		{name: "unchanged"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output strings.Builder
			writeTailcatRelayFallbackWarning(&output, test.quiet, test.downgraded)
			if got := output.String(); got != test.want {
				t.Fatalf("warning output = %q; want %q", got, test.want)
			}
		})
	}
}

func TestSTUNServersFlag(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		env  string
		want []string
	}{
		{name: "unset uses defaults", args: []string{"akesi", "send"}},
		{name: "list", args: []string{"akesi", "--stun", "stun:a.example:3478, stun:b.example:3478", "send"}, want: []string{"stun:a.example:3478", "stun:b.example:3478"}},
		{name: "none disables", args: []string{"akesi", "--stun", "none", "send"}, want: []string{}},
		{name: "environment", args: []string{"akesi", "send"}, env: "none", want: []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.env != "" {
				t.Setenv("AKESI_STUN", test.env)
			}
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				command.Action = func(ctx *cli.Context) error {
					got := stunServers(ctx)
					if (got == nil) != (test.want == nil) || !reflect.DeepEqual(append([]string{}, got...), append([]string{}, test.want...)) {
						t.Fatalf("stunServers = %#v, want %#v", got, test.want)
					}
					return nil
				}
				if err := app.Run(test.args); err != nil {
					t.Fatal(err)
				}
				return
			}
			t.Fatal("send command not found")
		})
	}
}
