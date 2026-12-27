package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/publicrelay"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/stretchr/testify/require"
)

type blockingCLIReader struct {
	started chan struct{}
	release chan struct{}
}

func TestRunContextVersionHasNoBanner(t *testing.T) {
	for _, flag := range []string{"--version", "-v"} {
		t.Run(flag, func(t *testing.T) {
			output, err := os.CreateTemp(t.TempDir(), "version-output")
			require.NoError(t, err)
			t.Cleanup(func() { output.Close() })
			oldArgs, oldStdout, oldStderr := os.Args, os.Stdout, os.Stderr
			os.Args = []string{"croc", flag}
			os.Stdout, os.Stderr = output, output
			t.Cleanup(func() {
				os.Args, os.Stdout, os.Stderr = oldArgs, oldStdout, oldStderr
			})

			require.NoError(t, RunContext(t.Context()))
			_, err = output.Seek(0, io.SeekStart)
			require.NoError(t, err)
			data, err := io.ReadAll(output)
			require.NoError(t, err)
			require.Equal(t, "croc version "+Version+"\n", string(data))
		})
	}
}

func TestCurveDefaultAndOverrides(t *testing.T) {
	for _, test := range []struct {
		name, explicit, remembered, want string
	}{
		{name: "default", want: "p384"},
		{name: "explicit", explicit: "p521", want: "p521"},
		{name: "remembered", remembered: "p256", want: "p256"},
		{name: "explicit beats remembered", explicit: "p384", remembered: "p256", want: "p384"},
	} {
		for _, receive := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/receive=%v", test.name, receive), func(t *testing.T) {
				app := newApp()
				app.Action = func(ctx *cli.Context) error {
					options := croc.Options{Curve: ctx.String("curve")}
					remembered := croc.Options{Curve: test.remembered}
					if receive {
						applyRememberedCommonOptions(ctx, &options, &remembered)
					} else {
						applyRememberedSendOptions(ctx, &options, remembered)
					}
					require.Equal(t, test.want, options.Curve)
					return nil
				}
				args := []string{"croc"}
				if test.explicit != "" {
					args = append(args, "--curve", test.explicit)
				}
				require.NoError(t, app.Run(args))
			})
		}
	}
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
	t.Setenv("CROC_DO_CHECK", "0")

	for _, args := range [][]string{
		{"croc", "send"},
		{"croc", "--ignore-stdin", "send"},
	} {
		err := newApp().Run(args)
		require.EqualError(t, err, "must specify file: croc send [filename(s) or folder]")
	}
}

func TestRelayMaxRoomsOpenConfiguration(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		unsetEnv(t, "CROC_MAX_ROOMS_OPEN")
		got := runRelayWithCapturedMaxRooms(t, []string{"croc", "relay"})
		if got != tcp.DEFAULT_MAX_ROOMS_OPEN {
			t.Fatalf("default max rooms open = %d, want %d", got, tcp.DEFAULT_MAX_ROOMS_OPEN)
		}
	})

	t.Run("flag", func(t *testing.T) {
		unsetEnv(t, "CROC_MAX_ROOMS_OPEN")
		got := runRelayWithCapturedMaxRooms(t, []string{"croc", "relay", "--max-rooms-open", "17"})
		if got != 17 {
			t.Fatalf("flag max rooms open = %d, want 17", got)
		}
	})

	t.Run("environment", func(t *testing.T) {
		t.Setenv("CROC_MAX_ROOMS_OPEN", "23")
		got := runRelayWithCapturedMaxRooms(t, []string{"croc", "relay"})
		if got != 23 {
			t.Fatalf("environment max rooms open = %d, want 23", got)
		}
	})
}

func TestRelayRejectsNonPositiveMaxRoomsOpen(t *testing.T) {
	for _, value := range []string{"0", "-1"} {
		t.Run(value, func(t *testing.T) {
			unsetEnv(t, "CROC_MAX_ROOMS_OPEN")
			app := newApp()
			err := app.Run([]string{"croc", "relay", "--max-rooms-open=" + value})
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
			"croc", "relay", "--host", "127.0.0.1", "--ports", strings.Join(ports, ","),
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
	for _, key := range []string{"CROC_MAX_PENDING_HANDSHAKES_PER_SOURCE", "CROC_FIRST_MESSAGE_TIMEOUT"} {
		unsetEnv(t, key)
	}
	t.Run("defaults", func(t *testing.T) {
		unsetEnv(t, "CROC_MAX_PENDING_HANDSHAKES")
		unsetEnv(t, "CROC_HANDSHAKE_TIMEOUT")
		got := runRelayWithCapturedConfig(t, []string{"croc", "relay"})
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
		unsetEnv(t, "CROC_MAX_PENDING_HANDSHAKES")
		unsetEnv(t, "CROC_HANDSHAKE_TIMEOUT")
		got := runRelayWithCapturedConfig(t, []string{
			"croc", "relay",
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
		t.Setenv("CROC_MAX_PENDING_HANDSHAKES", "23")
		t.Setenv("CROC_HANDSHAKE_TIMEOUT", "8m")
		t.Setenv("CROC_MAX_PENDING_HANDSHAKES_PER_SOURCE", "31")
		t.Setenv("CROC_FIRST_MESSAGE_TIMEOUT", "10m")
		got := runRelayWithCapturedConfig(t, []string{"croc", "relay"})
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
		t.Setenv("CROC_MAX_PENDING_HANDSHAKES_PER_SOURCE", "8")
		t.Setenv("CROC_FIRST_MESSAGE_TIMEOUT", "2m")
		got := runRelayWithCapturedConfig(t, []string{"croc", "relay", "--max-pending-handshakes-per-source=3", "--first-message-timeout=7s"})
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
			unsetEnv(t, "CROC_MAX_PENDING_HANDSHAKES")
			unsetEnv(t, "CROC_HANDSHAKE_TIMEOUT")
			unsetEnv(t, "CROC_MAX_PENDING_HANDSHAKES_PER_SOURCE")
			unsetEnv(t, "CROC_FIRST_MESSAGE_TIMEOUT")
			err := newApp().Run([]string{"croc", "relay", tt.arg})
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
	for _, key := range []string{"CROC_SOURCE_JOIN_LIMIT", "CROC_ROOM_JOIN_LIMIT", "CROC_JOIN_LIMIT_WINDOW"} {
		unsetEnv(t, key)
	}
	t.Run("defaults", func(t *testing.T) {
		got := runRelayWithCapturedConfig(t, []string{"croc", "relay"})
		if got.sourceJoinLimit != tcp.DEFAULT_SOURCE_JOIN_LIMIT ||
			got.roomJoinLimit != tcp.DEFAULT_ROOM_JOIN_LIMIT ||
			got.joinLimitWindow != tcp.DEFAULT_JOIN_LIMIT_WINDOW {
			t.Fatalf("unexpected default admission configuration: %+v", got)
		}
	})
	t.Run("flags", func(t *testing.T) {
		got := runRelayWithCapturedConfig(t, []string{
			"croc", "relay",
			"--source-join-limit", "12",
			"--room-join-limit", "5",
			"--join-limit-window", "45s",
		})
		if got.sourceJoinLimit != 12 || got.roomJoinLimit != 5 || got.joinLimitWindow != 45*time.Second {
			t.Fatalf("unexpected flag admission configuration: %+v", got)
		}
	})
	t.Run("environment", func(t *testing.T) {
		t.Setenv("CROC_SOURCE_JOIN_LIMIT", "13")
		t.Setenv("CROC_ROOM_JOIN_LIMIT", "4")
		t.Setenv("CROC_JOIN_LIMIT_WINDOW", "30s")
		got := runRelayWithCapturedConfig(t, []string{"croc", "relay"})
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
			for _, key := range []string{"CROC_SOURCE_JOIN_LIMIT", "CROC_ROOM_JOIN_LIMIT", "CROC_JOIN_LIMIT_WINDOW"} {
				unsetEnv(t, key)
			}
			err := newApp().Run([]string{"croc", "relay", tt.arg})
			if err == nil || err.Error() != tt.want {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestRelayRejectsInvalidPortsAndTransfers(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "negative transfers", args: []string{"--transfers=-1"}, want: "must fit within ports"},
		{name: "single transfer", args: []string{"--transfers=1"}, want: "at least two ports"},
		{name: "single explicit port", args: []string{"--ports=9009"}, want: "at least two ports"},
		{name: "negative port", args: []string{"--port=-1"}, want: "must fit within ports"},
		{name: "port overflow", args: []string{"--port=65535", "--transfers=2"}, want: "must fit within ports"},
		{name: "invalid ports entry zero", args: []string{"--ports=0,9010"}, want: "invalid relay port"},
		{name: "invalid ports entry too large", args: []string{"--ports=9009,65536"}, want: "invalid relay port"},
		{name: "invalid ports entry non-numeric", args: []string{"--ports=abc,9010"}, want: "invalid relay port"},
		{name: "duplicate ports", args: []string{"--ports=9009,9009"}, want: "duplicate relay port 9009"},
		{name: "duplicate ports with leading zero", args: []string{"--ports=9009,09009"}, want: "duplicate relay port 9009"},
		{name: "duplicate ports later in list", args: []string{"--ports=9009,9010,9009"}, want: "duplicate relay port 9009"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, key := range []string{"CROC_PORT", "CROC_PORTS"} {
				unsetEnv(t, key)
			}
			err := newApp().Run(append([]string{"croc", "relay"}, tt.args...))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}

	t.Run("valid upper port boundary", func(t *testing.T) {
		for _, key := range []string{"CROC_PORT", "CROC_PORTS"} {
			unsetEnv(t, key)
		}
		app := newApp()
		var got []string
		for _, command := range app.Commands {
			if command.Name == "relay" {
				command.Action = func(c *cli.Context) error {
					var err error
					got, err = resolveRelayPorts(c)
					return err
				}
			}
		}
		require.NoError(t, app.Run([]string{"croc", "relay", "--port=65534", "--transfers=2"}))
		require.Equal(t, []string{"65534", "65535"}, got)
	})

	t.Run("zero port and transfers use flag defaults", func(t *testing.T) {
		for _, key := range []string{"CROC_PORT", "CROC_PORTS"} {
			unsetEnv(t, key)
		}
		runResolve := func(args ...string) []string {
			app := newApp()
			var got []string
			for _, command := range app.Commands {
				if command.Name == "relay" {
					command.Action = func(c *cli.Context) error {
						var err error
						got, err = resolveRelayPorts(c)
						return err
					}
				}
			}
			require.NoError(t, app.Run(append([]string{"croc", "relay"}, args...)))
			return got
		}
		defaults := runResolve()
		require.Equal(t, []string{"9009", "9010", "9011", "9012", "9013"}, defaults)
		require.Equal(t, defaults, runResolve("--transfers=0"))
		require.Equal(t, defaults, runResolve("--port=0", "--transfers=0"))
	})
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

// determinePass should trim a pass from --pass/CROC_PASS, not just from a file.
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

	if err := app.Run([]string{"croc", "--revoke", "transfer-id"}); err != nil {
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
	if err := app.Run([]string{"croc", "send"}); err != nil {
		t.Fatalf("parse default transport: %v", err)
	}
	if got != "auto" {
		t.Fatalf("default transport = %q, want auto", got)
	}
	if err := app.Run([]string{"croc", "send", "--transport", "derp"}); err != nil {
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
	if err := newApp().Run([]string{"croc", "--transport", "derp", "code"}); err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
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
			args: []string{"croc", "--ignore-stdin", "send", "--transport", "magic", "--text", "hello"},
			want: `invalid transport "magic" (choose auto, derp, or relay)`,
		},
		{
			name: "local derp",
			args: []string{"croc", "--local", "--ignore-stdin", "send", "--transport", "derp", "--text", "hello"},
			want: "--transport must be auto for local-only transfers",
		},
		{
			name: "local relay",
			args: []string{"croc", "--local", "--ignore-stdin", "send", "--transport", "relay", "--text", "hello"},
			want: "--transport must be auto for local-only transfers",
		},
		{
			name: "stored derp",
			args: []string{"croc", "--ignore-stdin", "send", "--transport", "derp", "--store", "unused"},
			want: "--transport must be auto for stored transfers",
		},
		{
			name: "stored relay",
			args: []string{"croc", "--ignore-stdin", "send", "--transport", "relay", "--store", "unused"},
			want: "--transport must be auto for stored transfers",
		},
	}
	if _, downgraded, err := croc.ResolveTransportMode(string(croc.TransportDERP)); err != nil {
		t.Fatal(err)
	} else if !downgraded {
		tests = append(tests, transportErrorTest{
			name: "qrcode",
			args: []string{"croc", "--ignore-stdin", "send", "--transport", "derp", "--qrcode", "unused"},
			want: "--transport derp cannot be combined with --qrcode",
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

func TestSendHashWithRememberedOptions(t *testing.T) {
	for _, tt := range []struct {
		name  string
		saved *croc.Options
		want  string
	}{
		{"default", nil, "xxhash"},
		{"older config without hash", &croc.Options{}, "xxhash"},
		{"saved hash", &croc.Options{HashAlgorithm: "imohash"}, "imohash"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			options, err := loadTestSendOptions(t, tt.saved, "send")
			require.NoError(t, err)
			require.Equal(t, tt.want, options.HashAlgorithm)
		})
	}
}

func TestStoreDownloadsFlagParsing(t *testing.T) {
	for _, testCase := range []struct {
		name string
		args []string
		want int
	}{
		{name: "default", args: []string{"croc", "send"}, want: 1},
		{name: "custom", args: []string{"croc", "send", "--store-downloads", "4"}, want: 4},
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
		{name: "default", args: []string{"croc", "send"}, want: "1d"},
		{name: "custom", args: []string{"croc", "send", "--store-expiration", "3d"}, want: "3d"},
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
		"croc",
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
				"croc",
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
			t.Fatal("serve belongs to the standalone croc-web binary")
		}
	}
	if err := newApp().Run([]string{"croc", "serve"}); err == nil || err.Error() != "the web server has moved to the standalone croc-web binary" {
		t.Fatalf("croc serve error = %v", err)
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

func TestSendCodeGenerators(t *testing.T) {
	for _, letters := range []bool{false, true} {
		for _, public := range []bool{false, true} {
			code, err := generateSendCode(letters, 1, public, publicrelay.FallbackRelays())
			require.NoError(t, err)
			if letters {
				require.Regexp(t, `^[a-z]{8}-[a-z]{8}-[a-z]{8}$`, code)
			} else {
				// All generated words must belong to a supported word list.
				_, err = codephrase.ParseSSH(code + "-" + code)
				require.NoError(t, err)
			}
			if public {
				index, err := codephrase.RelayIndex(code, len(publicrelay.FallbackRelays()))
				require.NoError(t, err)
				require.Equal(t, 1, index)
			}
		}
	}
}

func TestLettersFlagPreservesSuppliedCode(t *testing.T) {
	for _, test := range []struct {
		name, argument, env, remembered, want string
	}{
		{name: "environment", env: "env-secret", argument: "argument-secret", want: "env-secret"},
		{name: "explicit", argument: "argument-secret", remembered: "remembered-secret", want: "argument-secret"},
		{name: "remembered", remembered: "remembered-secret", want: "remembered-secret"},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				command.Action = func(ctx *cli.Context) error {
					require.True(t, ctx.Bool("letters"))
					options := croc.Options{SharedSecret: ctx.String("code")}
					applyRememberedSendOptions(ctx, &options, croc.Options{SharedSecret: test.remembered})
					secret := resolveSendSharedSecret(options.SharedSecret, test.env)
					require.Equal(t, test.want, secret)
					return nil
				}
			}
			args := []string{"croc", "send", "--letters"}
			if test.argument != "" {
				args = append(args, "--code", test.argument)
			}
			require.NoError(t, app.Run(args))
		})
	}
}

func TestLettersRejectsStoredMode(t *testing.T) {
	t.Setenv("CROC_SECRET", "")
	err := newApp().Run([]string{"croc", "--ignore-stdin", "send", "--store", "--letters", "unused"})
	require.ErrorContains(t, err, "--letters applies to live-transfer codes")
	err = newApp().Run([]string{"croc", "--ignore-stdin", "send", "--store", "--letters=false"})
	require.ErrorContains(t, err, "must specify file")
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
		mutate     func(*croc.Options)
		wantPublic bool
	}{
		{name: "defaults", args: []string{"croc", "send"}, wantPublic: true},
		{name: "explicit relay", args: []string{"croc", "--relay", "relay.example:9009", "send"}},
		{name: "explicit relay6", args: []string{"croc", "--relay6", "[::1]:9009", "send"}},
		{name: "local only", args: []string{"croc", "--local", "send"}},
		{
			name: "remembered custom relay",
			args: []string{"croc", "send"},
			mutate: func(options *croc.Options) {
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
					options := croc.Options{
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
	relays := publicrelay.FallbackRelays()
	codes := []string{
		"Word-word-word",
		"poker-hedge-floss",
		"acid-acorn-acre",
		"custom-passphrase",
	}
	// Exercise assignment to every current pool member, including new relays.
	for index := range relays {
		code, err := codephrase.GenerateForRelay(index, len(relays))
		require.NoError(t, err)
		codes = append(codes, code)
	}
	for _, code := range codes {
		index, err := codephrase.RelayIndex(code, len(relays))
		require.NoError(t, err)
		address := relays[index]
		options := croc.Options{SharedSecret: code, RelayAddress6: models.DEFAULT_RELAY6}
		if err := assignPublicRelayForCode(&options, publicrelay.FallbackRelays()); err != nil {
			t.Fatalf("assign %q: %v", code, err)
		}
		if options.RelayAddress != address || options.RelayAddress6 != "" || !options.PublicRelay {
			t.Fatalf("assign %q = %#v", code, options)
		}
	}
}

func TestSelectBestPublicRelay(t *testing.T) {
	probe := func(ctx context.Context, address string, _ time.Duration) (time.Duration, error) {
		switch address {
		case publicrelay.FallbackRelays()[0]:
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(30 * time.Millisecond):
				return 30 * time.Millisecond, nil
			}
		case publicrelay.FallbackRelays()[1]:
			time.Sleep(10 * time.Millisecond)
			return 10 * time.Millisecond, nil
		default:
			return 0, errors.New("unavailable")
		}
	}
	index, err := selectBestPublicRelay(context.Background(), probe, publicrelay.FallbackRelays())
	if err != nil {
		t.Fatal(err)
	}
	if index != 1 {
		t.Fatalf("best relay index = %d, want 1", index)
	}
}

func TestSelectBestPublicRelayHonorsCommandCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	startedProbe := make(chan struct{}, len(publicrelay.FallbackRelays()))
	probe := func(ctx context.Context, _ string, _ time.Duration) (time.Duration, error) {
		startedProbe <- struct{}{}
		<-ctx.Done()
		return 0, ctx.Err()
	}
	result := make(chan error, 1)
	go func() {
		_, err := selectBestPublicRelay(ctx, probe, publicrelay.FallbackRelays())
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
	t.Setenv("CROC_CONFIG_DIR", configDirectory)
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
			args := append([]string{"croc", "--ignore-stdin"}, command...)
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
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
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
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	relays := publicrelay.FallbackRelays()
	if err := saveBestPublicRelay(relays[2]); err != nil {
		t.Fatal(err)
	}
	probes := 0
	index, err := selectPublicRelay(context.Background(), func(context.Context, string, time.Duration) (time.Duration, error) {
		probes++
		return 0, errors.New("probe should not run")
	}, publicrelay.FallbackRelays())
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
			t.Setenv("CROC_CONFIG_DIR", configDir)
			if err := os.WriteFile(filepath.Join(configDir, "best-relay"), []byte(cached), 0o600); err != nil {
				t.Fatal(err)
			}
			winner := publicrelay.FallbackRelays()[1]
			index, err := selectPublicRelay(context.Background(), func(ctx context.Context, address string, _ time.Duration) (time.Duration, error) {
				if address == winner {
					return time.Millisecond, nil
				}
				<-ctx.Done()
				return 0, ctx.Err()
			}, publicrelay.FallbackRelays())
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
	t.Setenv("CROC_CONFIG_DIR", configPath)
	winner := publicrelay.FallbackRelays()[0]
	index, err := selectPublicRelay(context.Background(), func(ctx context.Context, address string, _ time.Duration) (time.Duration, error) {
		if address == winner {
			return time.Millisecond, nil
		}
		<-ctx.Done()
		return 0, ctx.Err()
	}, publicrelay.FallbackRelays())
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
		{name: "relay failure", generated: true, err: fmt.Errorf("send: %w", croc.ErrRelayConnection)},
		{name: "peer failure", generated: true, err: errors.New("peer disconnected"), wantCache: true},
		{name: "custom code", err: croc.ErrRelayConnection, wantCache: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("CROC_CONFIG_DIR", t.TempDir())
			if err := saveBestPublicRelay(publicrelay.FallbackRelays()[0]); err != nil {
				t.Fatal(err)
			}
			clearBestPublicRelayOnSendError(test.generated, test.err)
			_, err := os.Stat(filepath.Join(os.Getenv("CROC_CONFIG_DIR"), "best-relay"))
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
			args:       []string{"croc", "send"},
			remembered: true,
			want:       true,
		},
		{
			name:       "inherits remembered false",
			args:       []string{"croc", "send"},
			remembered: false,
			want:       false,
		},
		{
			name:       "explicit false overrides remembered true",
			args:       []string{"croc", "--disable-clipboard=false", "send"},
			remembered: true,
			want:       false,
		},
		{
			name:       "explicit true overrides remembered false",
			args:       []string{"croc", "--disable-clipboard", "send"},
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
				var got croc.Options
				command.Action = func(ctx *cli.Context) error {
					got.DisableClipboard = ctx.Bool("disable-clipboard")
					applyRememberedSendOptions(ctx, &got, croc.Options{DisableClipboard: tt.remembered})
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

func TestApplyRememberedSendOptionsNoCompressAndZip(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want bool
	}{
		{"inherits remembered no-compress and zip", []string{"croc", "send"}, true},
		{"explicit false overrides remembered no-compress and zip", []string{"croc", "--no-compress=false", "send", "--zip=false"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				command.Action = func(ctx *cli.Context) error {
					options := croc.Options{NoCompress: ctx.Bool("no-compress"), ZipFolder: ctx.Bool("zip")}
					applyRememberedSendOptions(ctx, &options, croc.Options{NoCompress: true, ZipFolder: true})
					if options.NoCompress != test.want {
						t.Errorf("NoCompress = %v, want %v", options.NoCompress, test.want)
					}
					if options.ZipFolder != test.want {
						t.Errorf("ZipFolder = %v, want %v", options.ZipFolder, test.want)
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

func TestApplyRememberedSendOptionsAskConfirmQuiet(t *testing.T) {
	for _, test := range []struct {
		name       string
		args       []string
		remembered croc.Options
		want       bool
	}{
		{"inherits remembered ask confirm quiet", []string{"croc", "send"}, croc.Options{Ask: true, Confirm: true, Quiet: true}, true},
		{"explicit false overrides remembered true", []string{"croc", "--ask=false", "--confirm=false", "--quiet=false", "send"}, croc.Options{Ask: true, Confirm: true, Quiet: true}, false},
		{"explicit true overrides remembered false", []string{"croc", "--ask", "--confirm", "--quiet", "send"}, croc.Options{}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				command.Action = func(ctx *cli.Context) error {
					options := croc.Options{Ask: ctx.Bool("ask"), Confirm: ctx.Bool("confirm"), Quiet: ctx.Bool("quiet")}
					applyRememberedSendOptions(ctx, &options, test.remembered)
					if options.Ask != test.want || options.Confirm != test.want || options.Quiet != test.want {
						t.Errorf("ask=%v confirm=%v quiet=%v, want %v", options.Ask, options.Confirm, options.Quiet, test.want)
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

func TestApplyRememberedSendOptionsTransport(t *testing.T) {
	for _, test := range []struct {
		name       string
		args       []string
		remembered croc.TransportMode
		want       croc.TransportMode
	}{
		{
			name:       "inherits remembered DERP",
			args:       []string{"croc", "send"},
			remembered: croc.TransportDERP,
			want:       croc.TransportDERP,
		},
		{
			name:       "explicit relay overrides remembered DERP",
			args:       []string{"croc", "send", "--transport", "relay"},
			remembered: croc.TransportDERP,
			want:       croc.TransportRelay,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				command.Action = func(ctx *cli.Context) error {
					got, err := croc.ParseTransportMode(ctx.String("transport"))
					if err != nil {
						return err
					}
					options := croc.Options{Transport: got}
					applyRememberedSendOptions(ctx, &options, croc.Options{Transport: test.remembered})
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

func TestApplyRememberedReceiveOptions(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		remembered croc.Options
		want       croc.Options
	}{
		{
			name:       "inherits remembered stdout ask confirm quiet",
			args:       []string{"croc"},
			remembered: croc.Options{Stdout: true, Ask: true, Confirm: true, Quiet: true},
			want:       croc.Options{Stdout: true, Ask: true, Confirm: true, Quiet: true},
		},
		{
			name:       "explicit false overrides remembered true",
			args:       []string{"croc", "--stdout=false", "--ask=false", "--confirm=false", "--quiet=false"},
			remembered: croc.Options{Stdout: true, Ask: true, Confirm: true, Quiet: true},
			want:       croc.Options{},
		},
		{
			name:       "explicit true overrides remembered false",
			args:       []string{"croc", "--stdout", "--ask", "--confirm", "--quiet"},
			remembered: croc.Options{},
			want:       croc.Options{Stdout: true, Ask: true, Confirm: true, Quiet: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newApp()
			var got croc.Options
			app.Action = func(ctx *cli.Context) error {
				got = croc.Options{
					Stdout:  ctx.Bool("stdout"),
					Ask:     ctx.Bool("ask"),
					Confirm: ctx.Bool("confirm"),
					Quiet:   ctx.Bool("quiet"),
				}
				applyRememberedCommonOptions(ctx, &got, &tt.remembered)
				return nil
			}
			if err := app.Run(tt.args); err != nil {
				t.Fatalf("apply remembered receive options: %v", err)
			}
			if got.Stdout != tt.want.Stdout || got.Ask != tt.want.Ask || got.Confirm != tt.want.Confirm || got.Quiet != tt.want.Quiet {
				t.Fatalf("stdout=%v ask=%v confirm=%v quiet=%v, want stdout=%v ask=%v confirm=%v quiet=%v",
					got.Stdout, got.Ask, got.Confirm, got.Quiet,
					tt.want.Stdout, tt.want.Ask, tt.want.Confirm, tt.want.Quiet)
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

func TestApplyRememberedSendOptionsThrottleUpload(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"inherits remembered upload limit", []string{"croc", "send"}, "500k"},
		{"explicit limit overrides remembered upload limit", []string{"croc", "--throttleUpload", "200k", "send"}, "200k"},
		{"explicit empty limit clears remembered upload limit", []string{"croc", "--throttleUpload=", "send"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApp()
			for _, command := range app.Commands {
				if command.Name != "send" {
					continue
				}
				command.Action = func(ctx *cli.Context) error {
					options := croc.Options{ThrottleUpload: ctx.String("throttleUpload")}
					applyRememberedSendOptions(ctx, &options, croc.Options{ThrottleUpload: "500k"})
					if options.ThrottleUpload != test.want {
						t.Errorf("ThrottleUpload = %q, want %q", options.ThrottleUpload, test.want)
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

// Run the same option loading path as a live send against an isolated send.json.
func loadTestSendOptions(t *testing.T, remembered *croc.Options, args ...string) (croc.Options, error) {
	t.Helper()
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	if remembered != nil {
		data, err := json.Marshal(remembered)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(getSendConfigFile(false), data, 0o600))
	}
	app := newApp()
	var options croc.Options
	app.Command("send").Action = func(ctx *cli.Context) (err error) {
		options, err = loadSendOptions(ctx, croc.TransportAuto)
		return err
	}
	err := app.Run(append([]string{"croc"}, args...))
	return options, err
}

func TestRememberedRelayAddresses(t *testing.T) {
	unsetEnv(t, "CROC_RELAY")
	unsetEnv(t, "CROC_RELAY6")
	ipv4 := croc.Options{RelayAddress: "non-default: relay.example:9009", RelayAddress6: "default"}
	ipv6 := croc.Options{RelayAddress: "default", RelayAddress6: "non-default: [2001:db8::1]:9009"}
	for _, test := range []struct {
		name                  string
		saved                 croc.Options
		args                  []string
		wantRelay, wantRelay6 string
	}{
		{"defaults", croc.Options{RelayAddress: "default", RelayAddress6: "default"}, nil, models.DEFAULT_RELAY, models.DEFAULT_RELAY6},
		{"remembered relay", ipv4, nil, "relay.example:9009", ""},
		{"remembered relay6", ipv6, nil, "", "[2001:db8::1]:9009"},
		{"explicit default relay over remembered relay6", ipv6, []string{"--relay=" + models.DEFAULT_RELAY}, models.DEFAULT_RELAY, models.DEFAULT_RELAY6},
		{"explicit default relay6 over remembered relay", ipv4, []string{"--relay6=" + models.DEFAULT_RELAY6}, models.DEFAULT_RELAY, models.DEFAULT_RELAY6},
		{"explicit relay over remembered relay6", ipv6, []string{"--relay=other.example:9009"}, "other.example:9009", ""},
		{"explicit relay6 over remembered relay", ipv4, []string{"--relay6=[2001:db8::2]:9009"}, "", "[2001:db8::2]:9009"},
	} {
		t.Run(test.name, func(t *testing.T) {
			options, err := loadTestSendOptions(t, &test.saved, append(test.args, "send")...)
			require.NoError(t, err)
			require.Equal(t, test.wantRelay, options.RelayAddress)
			require.Equal(t, test.wantRelay6, options.RelayAddress6)

			app := newApp()
			app.Action = func(ctx *cli.Context) error {
				options = croc.Options{RelayAddress: ctx.String("relay"), RelayAddress6: ctx.String("relay6")}
				keepCustomRelayOnly(&options)
				applyRememberedCommonOptions(ctx, &options, &test.saved)
				return nil
			}
			require.NoError(t, app.Run(append([]string{"croc"}, test.args...)))
			require.Equal(t, test.wantRelay, options.RelayAddress)
			require.Equal(t, test.wantRelay6, options.RelayAddress6)
		})
	}
}

func TestRememberedSendPorts(t *testing.T) {
	saved := &croc.Options{RelayPorts: []string{"19100", "19101"}}
	defaults := []string{"9009", "9010", "9011", "9012", "9013"}
	for _, test := range []struct {
		name  string
		saved *croc.Options
		args  []string
		want  []string
	}{
		{"defaults", nil, []string{"send"}, defaults},
		{"older config without ports", &croc.Options{}, []string{"send"}, defaults},
		{"inherit both", saved, []string{"send"}, saved.RelayPorts},
		{"override base", saved, []string{"send", "--port=19200"}, []string{"19200", "19201"}},
		{"override count", saved, []string{"send", "--transfers=2"}, []string{"19100", "19101", "19102"}},
		{"override both", saved, []string{"send", "--port=65533", "--transfers=2"}, []string{"65533", "65534", "65535"}},
		{"explicit zeros use defaults", saved, []string{"send", "--port=0", "--transfers=0"}, defaults},
		{"replace saved settings", saved, []string{"--remember", "send"}, defaults},
	} {
		t.Run(test.name, func(t *testing.T) {
			options, err := loadTestSendOptions(t, test.saved, test.args...)
			require.NoError(t, err)
			require.Equal(t, test.want, options.RelayPorts)
		})
	}
}

func TestInvalidSendPorts(t *testing.T) {
	for _, args := range [][]string{
		{"send", "--transfers=-2"}, {"send", "--port=-1"},
		{"send", "--port=65535", "--transfers=1"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, err := loadTestSendOptions(t, nil, args...)
			require.ErrorContains(t, err, "must fit within ports")
		})
	}
	_, err := loadTestSendOptions(t, &croc.Options{RelayPorts: []string{"bad"}}, "send")
	require.ErrorContains(t, err, "invalid remembered base port")
	_, err = loadTestSendOptions(t, &croc.Options{RelayPorts: []string{"70000", "70001"}}, "send")
	require.ErrorContains(t, err, "invalid remembered base port")
}

func TestRememberedSendOptions(t *testing.T) {
	t.Setenv("CROC_NO_UPDATE_CHECK", "")
	saved := &croc.Options{
		NoMultiplexing: true, NoPrompt: true, Stdout: true, IgnoreStdin: true,
		ShowQrCode: true, ExtendedClipboard: true, NoUpdateCheck: true,
		MulticastAddress: "239.1.2.3", Exclude: []string{"node_modules"}, ExcludeFile: []string{"a/b.txt"},
	}
	for _, test := range []struct {
		name string
		args []string
		want croc.Options
	}{
		{"inherit", []string{"send"}, *saved},
		{"override", []string{
			"--yes=false", "--stdout=false", "--ignore-stdin=false", "--extended-clipboard=false",
			"--no-update-check=false", "--multicast", "239.9.9.9", "send", "--no-multi=false",
			"--qrcode=false", "--exclude", " X, Y ", "--exclude-file", "./a.txt,b.txt",
		}, croc.Options{MulticastAddress: "239.9.9.9", Exclude: []string{"x", "y"}, ExcludeFile: []string{"a.txt", "b.txt"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := loadTestSendOptions(t, saved, test.args...)
			require.NoError(t, err)
			require.Equal(t, test.want.NoMultiplexing, got.NoMultiplexing)
			require.Equal(t, test.want.NoPrompt, got.NoPrompt)
			require.Equal(t, test.want.Stdout, got.Stdout)
			require.Equal(t, test.want.IgnoreStdin, got.IgnoreStdin)
			require.Equal(t, test.want.ShowQrCode, got.ShowQrCode)
			require.Equal(t, test.want.ExtendedClipboard, got.ExtendedClipboard)
			require.Equal(t, test.want.NoUpdateCheck, got.NoUpdateCheck)
			require.Equal(t, test.want.MulticastAddress, got.MulticastAddress)
			require.Equal(t, test.want.Exclude, got.Exclude)
			require.Equal(t, test.want.ExcludeFile, got.ExcludeFile)
		})
	}
	t.Run("explicit no-multi overrides saved false", func(t *testing.T) {
		options, err := loadTestSendOptions(t, &croc.Options{}, "send", "--no-multi")
		require.NoError(t, err)
		require.True(t, options.NoMultiplexing)
	})
}

func TestApplyRememberedReceiveOptionsClipboardAndUpdateCheck(t *testing.T) {
	t.Setenv("CROC_NO_UPDATE_CHECK", "")
	remembered := croc.Options{DisableClipboard: true, ExtendedClipboard: true, NoUpdateCheck: true, MulticastAddress: "239.1.2.3"}
	for _, test := range []struct {
		name string
		args []string
		want croc.Options
	}{
		{"inherits remembered", []string{"croc"}, remembered},
		{"explicit false overrides", []string{"croc", "--disable-clipboard=false", "--extended-clipboard=false", "--no-update-check=false", "--multicast", "239.9.9.9"}, croc.Options{MulticastAddress: "239.9.9.9"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApp()
			app.Action = func(ctx *cli.Context) error {
				options := croc.Options{
					DisableClipboard:  ctx.Bool("disable-clipboard"),
					ExtendedClipboard: ctx.Bool("extended-clipboard"),
					NoUpdateCheck:     ctx.Bool("no-update-check"),
					MulticastAddress:  ctx.String("multicast"),
				}
				applyRememberedCommonOptions(ctx, &options, &remembered)
				if !reflect.DeepEqual(options, test.want) {
					t.Errorf("got %+v, want %+v", options, test.want)
				}
				return nil
			}
			if err := app.Run(test.args); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSendHonorsGlobalProxyFlags(t *testing.T) {
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	t.Setenv("CROC_DO_CHECK", "0")
	oldSocks5, oldHTTP := comm.Socks5Proxy, comm.HttpProxy
	t.Cleanup(func() { comm.Socks5Proxy, comm.HttpProxy = oldSocks5, oldHTTP })
	global := []string{"--socks5", "127.0.0.1:9050", "--connect", "proxy.example:3128"}
	local := []string{"--socks5", "127.0.0.1:9150", "--connect", "local.example:3128"}
	for _, command := range []struct{ name, badFlag, badValue, wantErr string }{
		// both fail right after send() sets the proxy globals, before any network use
		{"send", "--transport", "bogus", "invalid transport"},
		{"store", "--downloads", "0", "must be positive"},
	} {
		for _, test := range []struct {
			name                 string
			env                  bool
			before, after        []string
			wantSocks5, wantHTTP string
		}{
			{"global", false, global, nil, "127.0.0.1:9050", "proxy.example:3128"},
			{"local", false, nil, local, "127.0.0.1:9150", "local.example:3128"},
			{"both", false, global, local, "127.0.0.1:9150", "local.example:3128"},
			{"env", true, nil, nil, "127.0.0.1:1080", "env.example:3128"},
			{"env and global", true, global, nil, "127.0.0.1:9050", "proxy.example:3128"},
		} {
			t.Run(command.name+"/"+test.name, func(t *testing.T) {
				socks5Env, httpEnv := "", ""
				if test.env {
					socks5Env, httpEnv = "127.0.0.1:1080", "env.example:3128"
				}
				t.Setenv("SOCKS5_PROXY", socks5Env)
				t.Setenv("HTTP_PROXY", httpEnv)
				comm.Socks5Proxy, comm.HttpProxy = "unset", "unset"
				args := append([]string{"croc", "--ignore-stdin", "--quiet"}, test.before...)
				args = append(args, command.name)
				args = append(args, test.after...)
				args = append(args, command.badFlag, command.badValue, "payload.txt")
				err := newApp().Run(args)
				require.ErrorContains(t, err, command.wantErr)
				require.Equal(t, test.wantSocks5, comm.Socks5Proxy)
				require.Equal(t, test.wantHTTP, comm.HttpProxy)
			})
		}
	}
}

func TestFilterExcluded(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll("Top/Build/sub", 0o755))
	require.NoError(t, os.MkdirAll("Top/BuildEmpty", 0o755))
	for _, name := range []string{"first.txt", "file.TMP", "Top/Build/sub/file.txt", "Top/last.txt"} {
		require.NoError(t, os.WriteFile(name, []byte("x"), 0o600))
	}
	args := []string{"first.txt", "file.TMP", "Top"}
	exclusions := []string{".tmp", "top/build"}
	files, folders, _, err := croc.GetFilesInfoContext(t.Context(), args, false, false, exclusions)
	require.NoError(t, err)
	require.Empty(t, folders)
	require.Len(t, files, 2)
	require.Equal(t, "first.txt", files[0].Name)
	require.Equal(t, "last.txt", files[1].Name)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, _, err = croc.GetFilesInfoContext(ctx, args, false, false, exclusions)
	require.ErrorIs(t, err, context.Canceled)
}

func TestResolveReceiveSharedSecret(t *testing.T) {
	const link = "https://getcroc.com/?code=carroll-fitted-jam"
	for _, test := range []struct {
		name, arg, env, saved, want     string
		allowBareCode, showInstructions bool
	}{
		{name: "prompt"},
		{name: "saved", saved: "old", want: "old"},
		{name: "environment overrides saved", env: "new", saved: "old", want: "new"},
		{name: "classic argument", arg: "explicit", env: "new", saved: "old", allowBareCode: true, want: "explicit"},
		{name: "unix argument", arg: "explicit", saved: "old", showInstructions: true},
		{name: "unix environment", arg: "explicit", env: "new", saved: "old", want: "new"},
		{name: "browser link", arg: link, env: "new", saved: "old", want: link},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, instructions, err := resolveReceiveSharedSecret(test.arg, test.env, test.saved, test.allowBareCode)
			require.NoError(t, err)
			require.Equal(t, test.want, got)
			require.Equal(t, test.showInstructions, instructions)
		})
	}
}

func TestReceiveUsesRememberedSecret(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CROC_CONFIG_DIR", configDir)
	t.Setenv("CROC_SECRET", "")
	t.Setenv("CROC_STORE_TOKEN", "")
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer relay.Close()
	dialed := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := relay.Accept()
			if err != nil {
				return
			}
			conn.Close()
			select {
			case dialed <- struct{}{}:
			default:
			}
		}
	}()
	saved, err := json.Marshal(croc.Options{SharedSecret: "saved-code", RelayAddress: "non-default: " + relay.Addr().String()})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "receive.json"), saved, 0o600))

	// The relay hangs up at once, so the receive fails after dialing it.
	t.Chdir(t.TempDir())
	err = newApp().Run([]string{"croc", "--ignore-stdin", "--no-update-check"})
	require.Error(t, err)
	select {
	case <-dialed:
	case <-time.After(time.Second):
		t.Fatalf("relay was not dialed: %v", err)
	}
}
