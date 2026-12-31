package croc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/schollz/croc/v11/internal/testrelay"
	"github.com/schollz/croc/v11/src/comm"
	"github.com/stretchr/testify/require"
)

func TestRaceRelayTCPUsesFirstReachableAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		connection, acceptErr := listener.Accept()
		if acceptErr == nil {
			accepted <- connection
		}
	}()

	race := relayRace{stagger: time.Millisecond, dial: relayDialer(time.Second)}
	route, err := race.run(t.Context(), []string{"127.0.0.1:1", listener.Addr().String()})
	connection, address := route.connection, route.address
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if address != listener.Addr().String() {
		t.Fatalf("selected %q, want %q", address, listener.Addr())
	}
	select {
	case serverConnection := <-accepted:
		serverConnection.Close()
	case <-time.After(time.Second):
		t.Fatal("reachable address was not dialed")
	}
}

func TestRaceRelayTCPRejectsEmptyAddressList(t *testing.T) {
	if _, err := (relayRace{}).run(t.Context(), nil); err == nil {
		t.Fatal("empty address list succeeded")
	}
}

func TestRaceRelayTCPClosesSimultaneousLoser(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	addresses := []string{"127.0.0.1:1", "127.0.0.1:2"}
	connections := make([]*comm.Comm, 2)
	peers := make([]net.Conn, 2)
	deadline, _ := ctx.Deadline()
	for i := range connections {
		local, peer := net.Pipe()
		connections[i] = comm.New(local)
		peers[i] = peer
		defer local.Close()
		defer peer.Close()
		if err := local.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		if err := peer.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	dial := func(_ context.Context, address string) (*comm.Comm, error) {
		started <- struct{}{}
		select {
		case <-release:
			if address == addresses[0] {
				return connections[0], nil
			}
			return connections[1], nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	result := make(chan relayCandidate, 1)
	go func() {
		route, err := (relayRace{dial: dial}).run(ctx, addresses)
		result <- relayCandidate{route: route, err: err}
	}()
	for range connections {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("both dials did not start")
		}
	}
	close(release)
	var winner relayCandidate
	select {
	case winner = <-result:
	case <-ctx.Done():
		t.Fatal("no winning connection returned")
	}
	if winner.err != nil {
		t.Fatal(winner.err)
	}
	winnerIndex := 0
	if winner.route.address == addresses[1] {
		winnerIndex = 1
	}
	if winner.route.address != addresses[winnerIndex] || winner.route.connection != connections[winnerIndex] {
		t.Fatal("returned connection does not match its address")
	}
	if _, err := peers[1-winnerIndex].Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("losing connection was not closed: %v", err)
	}
	writeDone := make(chan error, 1)
	go func() {
		_, err := peers[winnerIndex].Write([]byte("x"))
		writeDone <- err
	}()
	var received [1]byte
	if _, err := io.ReadFull(winner.route.connection.Connection(), received[:]); err != nil {
		t.Fatalf("winning connection is not usable: %v", err)
	}
	if err := <-writeDone; err != nil || received[0] != 'x' {
		t.Fatalf("winning connection transfer: byte=%q, error=%v", received[0], err)
	}
}

func TestRaceRelayTCPCancelsPendingDial(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	connection := comm.New(local)
	pending := make(chan struct{})
	canceled := make(chan struct{})
	dial := func(ctx context.Context, address string) (*comm.Comm, error) {
		if address == "127.0.0.1:1" {
			select {
			case <-pending:
				return connection, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		close(pending)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	}
	route, err := (relayRace{dial: dial}).run(ctx, []string{"127.0.0.1:1", "127.0.0.1:2"})
	winner, address := route.connection, route.address
	if err != nil || winner != connection || address != "127.0.0.1:1" {
		t.Fatalf("unexpected winner: address=%q, error=%v", address, err)
	}
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("losing dial was not canceled")
	}
}

func TestRelayControlCancellationClosesPendingHandshake(t *testing.T) {
	for _, local := range []bool{true, false} {
		t.Run(fmt.Sprintf("local=%t", local), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := &Client{Options: Options{RelayPassword: "pass", RoomName: "room"}}
			err := testrelay.Stall(t, "127.0.0.1", cancel, func(address string) error {
				if local {
					_, err := client.connectLocalRelayControlContext(ctx, "", address)
					return err
				}
				_, err := client.connectRelayControlContext(ctx, address)
				return err
			})
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestRelayControlTimesOutPendingHandshake(t *testing.T) {
	client := &Client{Options: Options{RelayPassword: "pass", RoomName: "room"}, relayHandshakeTimeout: 80 * time.Millisecond}
	err := testrelay.Stall(t, "127.0.0.1", nil, func(address string) error {
		_, err := client.connectRelayControlContext(t.Context(), address)
		return err
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "relay handshake timed out")
}

func TestRelayControlRespectsShorterCallerDeadline(t *testing.T) {
	client := &Client{Options: Options{RelayPassword: "pass", RoomName: "room"}}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := testrelay.Stall(t, "127.0.0.1", nil, func(address string) error {
		_, err := client.connectRelayControlContext(ctx, address)
		return err
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotContains(t, err.Error(), "relay handshake timed out")
}

func TestReconnectRelayAttemptTimesOutPendingHandshake(t *testing.T) {
	err := testrelay.Stall(t, "127.0.0.1", nil, func(address string) error {
		client := &Client{
			Options:             Options{RelayPassword: "pass"},
			relayControlAddress: address, nextReconnectRoom: "reconnect-room",
			relayHandshakeTimeout: 80 * time.Millisecond, stop: newStop(t.Context()),
		}
		return client.reconnectRelayAttempt(func(*comm.Comm) error { return nil })
	})
	require.ErrorContains(t, err, "relay handshake timed out")
	require.ErrorContains(t, err, context.DeadlineExceeded.Error())
}

func TestOpenRelayDataChannelsTimesOutPendingHandshake(t *testing.T) {
	err := testrelay.Stall(t, "127.0.0.1", nil, func(address string) error {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		client := &Client{
			Options: Options{
				RelayAddress: address, RelayPorts: []string{port},
				RelayPassword: "pass", RoomName: "room",
			},
			relayHandshakeTimeout: 80 * time.Millisecond, stop: newStop(t.Context()),
		}
		return client.openRelayDataChannels(&transferAttemptState{}, []int{0}, false)
	})
	require.ErrorIs(t, err, ErrRelayConnection)
	require.ErrorContains(t, err, "relay handshake timed out")
	require.ErrorContains(t, err, context.DeadlineExceeded.Error())
}

func TestNormalizeRelayAddress(t *testing.T) {
	for address, want := range map[string]string{
		"":                       "",
		"localhost":              "localhost:9009",
		"relay.example":          "relay.example:9009",
		"relay.example:9010":     "relay.example:9010",
		"relay.example:":         "relay.example:9009",
		"10.0.0.5":               "10.0.0.5:9009",
		"10.0.0.5:9010":          "10.0.0.5:9010",
		"::1":                    "[::1]:9009",
		"[::1]":                  "[::1]:9009",
		"[::1]:":                 "[::1]:9009",
		"[::1]:9010":             "[::1]:9010",
		"2001:db8::5":            "[2001:db8::5]:9009",
		"[2001:db8::5]":          "[2001:db8::5]:9009",
		"[2001:db8::5]:9010":     "[2001:db8::5]:9010",
		"croc6.schollz.com:9009": "croc6.schollz.com:9009",
	} {
		if got := normalizeRelayAddress(address); got != want {
			t.Errorf("normalizeRelayAddress(%q) = %q, want %q", address, got, want)
		}
	}
}

func TestRelayRaceBoundsAndDeduplicatesCandidates(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	addresses := []string{"", "127.0.0.1", " 127.0.0.1:9009 "}
	for i := 1; i <= maxConcurrentRelayCandidates; i++ {
		addresses = append(addresses, fmt.Sprintf("127.0.0.1:%d", 9010+i))
	}
	started := make(chan string, len(addresses))
	release := make(chan struct{})
	race := relayRace{dial: func(ctx context.Context, addr string) (*comm.Comm, error) {
		started <- addr
		select {
		case <-release:
			return nil, errors.New("unreachable")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	done := make(chan error, 1)
	go func() { _, err := race.run(ctx, addresses); done <- err }()
	for range maxConcurrentRelayCandidates {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("dial slots did not fill")
		}
	}
	select {
	case <-started:
		t.Fatal("too many simultaneous relay attempts")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-done:
		require.ErrorContains(t, err, "unreachable")
	case <-ctx.Done():
		t.Fatal("queued candidates did not finish")
	}
	require.Len(t, started, 1, "exactly one unique candidate should have been queued")
}

func TestRelayRaceCancellationDuringAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, peer := net.Pipe()
	defer peer.Close()
	defer client.Close()
	joining := make(chan struct{})
	race := relayRace{
		dial: func(context.Context, string) (*comm.Comm, error) { return comm.New(client), nil },
		prepare: func(context.Context, *relayControlResult) (func() error, error) {
			return func() error {
				close(joining)
				_, err := client.Read(make([]byte, 1))
				return err
			}, nil
		},
	}
	done := make(chan error, 1)
	go func() { _, err := race.run(ctx, []string{"127.0.0.1"}); done <- err }()
	select {
	case <-joining:
		cancel()
	case <-time.After(time.Second):
		t.Fatal("room admission did not start")
	}
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("room admission remained blocked")
	}
}
