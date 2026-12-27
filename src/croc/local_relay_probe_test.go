package croc

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/tcp"
	"github.com/schollz/peerdiscovery"
)

func TestProbeRelayDataPortsRejectsPartialEmptyAndCanceled(t *testing.T) {
	if probeRelayDataPorts(t.Context(), "127.0.0.1", nil, func(context.Context, string) error {
		t.Fatal("should not dial empty port list")
		return nil
	}) {
		t.Fatal("accepted empty port list")
	}
	if probeRelayDataPorts(t.Context(), "127.0.0.1", []string{"9010", " "}, func(context.Context, string) error {
		t.Fatal("should not dial when any port is empty")
		return nil
	}) {
		t.Fatal("accepted blank port entry")
	}
	if probeRelayDataPorts(t.Context(), "127.0.0.1", []string{"9010", "9011"}, func(_ context.Context, addr string) error {
		if addr == "127.0.0.1:9011" {
			return errors.New("blocked")
		}
		return nil
	}) {
		t.Fatal("accepted blocked data port")
	}
	if !probeRelayDataPorts(t.Context(), "127.0.0.1", []string{"9010", "9011"}, func(context.Context, string) error {
		return nil
	}) {
		t.Fatal("rejected reachable data ports")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	if probeRelayDataPorts(ctx, "127.0.0.1", []string{"9010"}, func(c context.Context, _ string) error {
		<-c.Done()
		return c.Err()
	}) {
		t.Fatal("ignored canceled context")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("canceled probe took %v", time.Since(start))
	}
}

func startBrokenLocalRelay(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ports := freeConsecutiveTestPorts(t, 2)
	go tcp.RunCtx(ctx, "warn", "127.0.0.1", ports[0], "pass123", ports[1])
	waitForRelayPorts(t, ports[:1])
	return net.JoinHostPort("127.0.0.1", ports[0])
}

func waitForRelayPeerMessage(t *testing.T, ctx context.Context, addr, room string) (ready <-chan struct{}, msg <-chan []byte, done <-chan error) {
	t.Helper()
	readyCh := make(chan struct{})
	msgCh := make(chan []byte, 1)
	doneCh := make(chan error, 1)
	go func() {
		conn, _, _, _, err := tcp.ConnectToTCPServerControlContext(ctx, addr, "pass123", room, 5*time.Second)
		if err != nil {
			doneCh <- err
			return
		}
		defer conn.Close()
		close(readyCh)
		for {
			data, recvErr := conn.Receive()
			if recvErr != nil {
				doneCh <- recvErr
				return
			}
			if bytes.Equal(data, []byte{1}) {
				continue
			}
			msgCh <- data
			doneCh <- nil
			return
		}
	}()
	return readyCh, msgCh, doneCh
}

func TestConnectLocalRelayControlContextDoesNotConsumeSenderRoom(t *testing.T) {
	brokenAddr := startBrokenLocalRelay(t)

	// Sender waits in the room on the broken local relay.
	senderReady, senderMsg, senderDone := waitForRelayPeerMessage(t, t.Context(), brokenAddr, "untouched-room")
	<-senderReady

	client := &Client{
		Options: Options{IsSender: false, RelayPassword: "pass123", RoomName: "untouched-room"},
		stop:    newStop(t.Context()),
	}
	defer client.stop.Cancel()

	if _, err := client.connectLocalRelayControlContext(t.Context(), brokenAddr); err == nil {
		t.Fatal("expected broken local relay to be rejected")
	}
	select {
	case err := <-senderDone:
		t.Fatalf("failed data-port probe consumed sender room: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	// A real peer can still pair with the waiting sender.
	peer, _, _, _, err := tcp.ConnectToTCPServerControlContext(t.Context(), brokenAddr, "pass123", "untouched-room", 2*time.Second)
	if err != nil {
		t.Fatalf("real peer could not pair with sender: %v", err)
	}
	defer peer.Close()
	if err := peer.Send([]byte("real-peer")); err != nil {
		t.Fatalf("send real-peer: %v", err)
	}
	if err := <-senderDone; err != nil {
		t.Fatalf("sender failed pairing with real peer: %v", err)
	}
	if got := string(<-senderMsg); got != "real-peer" {
		t.Fatalf("sender received %q; want real-peer", got)
	}
}

func TestConnectLocalRelayControlContextOnlyJoinsOneHealthyCandidate(t *testing.T) {
	first := startTestRelay(t, 1)
	second := startTestRelay(t, 1)

	client := &Client{
		Options: Options{IsSender: false, RelayPassword: "pass123", RoomName: "single-join-room"},
		stop:    newStop(t.Context()),
	}
	defer client.stop.Cancel()

	// Pre-populate senders on both relays; only the winning relay should pair.
	firstReady, firstMsg, firstDone := waitForRelayPeerMessage(t, t.Context(), first.address, "single-join-room")
	secondReady, secondMsg, secondDone := waitForRelayPeerMessage(t, t.Context(), second.address, "single-join-room")
	<-firstReady
	<-secondReady

	res, err := client.connectLocalRelayControlContext(t.Context(), first.address, second.address)
	if err != nil {
		t.Fatalf("connectLocalRelayControlContext failed: %v", err)
	}
	defer res.connection.Close()
	if err := res.connection.Send([]byte("winner")); err != nil {
		t.Fatalf("send winner: %v", err)
	}

	winnerMsg, winnerDone, loserDone := firstMsg, firstDone, secondDone
	if res.address == second.address {
		winnerMsg, winnerDone, loserDone = secondMsg, secondDone, firstDone
	}
	if err := <-winnerDone; err != nil {
		t.Fatalf("winning relay sender error: %v", err)
	}
	if got := string(<-winnerMsg); got != "winner" {
		t.Fatalf("winning relay received %q; want winner", got)
	}
	select {
	case err := <-loserDone:
		t.Fatalf("losing healthy relay was unexpectedly joined: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestConnectLocalRelayControlContextBypassesUnreachableCandidate(t *testing.T) {
	hanging, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hanging.Close()
	go func() {
		for {
			c, err := hanging.Accept()
			if err != nil {
				return
			}
			// Hold connection open without answering PAKE.
			defer c.Close()
		}
	}()
	healthy := startTestRelay(t, 1)
	client := &Client{
		Options: Options{IsSender: false, RelayPassword: "pass123", RoomName: "bypass-room"},
		stop:    newStop(t.Context()),
	}
	defer client.stop.Cancel()

	// Wait a moment for the winner to pair when a sender joins healthy.
	senderDone := make(chan error, 1)
	go func() {
		conn, _, _, _, err := tcp.ConnectToTCPServerControlContext(t.Context(), healthy.address, "pass123", "bypass-room", 5*time.Second)
		if err == nil {
			defer conn.Close()
		}
		senderDone <- err
	}()
	start := time.Now()
	res, err := client.connectLocalRelayControlContext(t.Context(), hanging.Addr().String(), healthy.address)
	if err != nil {
		t.Fatalf("connectLocalRelayControlContext failed: %v", err)
	}
	defer res.connection.Close()
	if res.address != healthy.address {
		t.Fatalf("picked %q, want %q", res.address, healthy.address)
	}
	if elapsed := time.Since(start); elapsed >= localCandidateProbeBudget-500*time.Millisecond {
		t.Fatalf("did not bypass hanging candidate promptly: %v", elapsed)
	}
	if err := <-senderDone; err != nil {
		t.Fatalf("sender failed: %v", err)
	}
}

func TestConnectReceiverRelayControlFallsBackWhenLocalDataPortsBlocked(t *testing.T) {
	publicRelay := startTestRelay(t, 1)
	brokenAddr := startBrokenLocalRelay(t)
	_, brokenPort, err := net.SplitHostPort(brokenAddr)
	if err != nil {
		t.Fatal(err)
	}

	origDiscover := peerDiscover
	t.Cleanup(func() { peerDiscover = origDiscover })
	peerDiscover = func(settings ...peerdiscovery.Settings) ([]peerdiscovery.Discovered, error) {
		if len(settings) == 0 || settings[0].IPVersion == peerdiscovery.IPv6 {
			return nil, nil
		}
		return []peerdiscovery.Discovered{{Address: "127.0.0.1", Payload: []byte("croc" + brokenPort)}}, nil
	}

	client := &Client{
		Options: Options{IsSender: false, RelayPassword: "pass123", RoomName: "fallback-room"},
		stop:    newStop(t.Context()),
	}
	defer client.stop.Cancel()

	res, usingLocal, err := client.connectReceiverRelayControl(publicRelay.address)
	if err != nil {
		t.Fatalf("connectReceiverRelayControl failed: %v", err)
	}
	defer res.connection.Close()
	if usingLocal || res.address != publicRelay.address {
		t.Fatalf("expected fallback to public relay %q, got usingLocal=%v address=%q", publicRelay.address, usingLocal, res.address)
	}
}
