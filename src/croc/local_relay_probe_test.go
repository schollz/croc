package croc

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/schollz/peerdiscovery"
	"github.com/stretchr/testify/require"
)

func TestRelayDataPorts(t *testing.T) {
	var client Client
	var calls atomic.Int32
	dial := func(context.Context, string) error { calls.Add(1); return nil }
	for _, banner := range []string{"", "9010, ", "0", "-1", "65536", "http", "1,2,3,"} {
		require.Error(t, probeRelayDataPorts(t.Context(), "127.0.0.1:9009", banner, dial), banner)
		require.Error(t, client.setRelayPorts(banner), banner)
	}
	require.NoError(t, probeRelayDataPorts(t.Context(), "203.0.113.1:9009", "9010", dial))
	require.Error(t, probeRelayDataPorts(t.Context(), "203.0.113.1:9009", "invalid", dial))
	require.Zero(t, calls.Load(), "invalid lists and public addresses must not be probed")
	const banner = " 9010 , 9011,9012,9013,9014,9015,9016,9017,ignored"
	require.NoError(t, client.setRelayPorts(banner))
	require.Equal(t, []string{"9010", "9011", "9012", "9013", "9014", "9015", "9016", "9017"}, client.Options.RelayPorts)
	got := make(chan string, tcp.MaxRelayDataPorts)
	require.NoError(t, probeRelayDataPorts(t.Context(), "[::1]:9009", banner, func(_ context.Context, addr string) error {
		got <- addr
		return nil
	}))
	close(got)
	var addresses []string
	for addr := range got {
		addresses = append(addresses, addr)
	}
	for _, port := range client.Options.RelayPorts {
		require.Contains(t, addresses, net.JoinHostPort("::1", port))
	}
}

func TestProbeRelayDataPortsCancellation(t *testing.T) {
	blocked := errors.New("blocked")
	waiting := make(chan struct{})
	stopped := make(chan struct{})
	err := probeRelayDataPorts(t.Context(), "127.0.0.1:9009", "9010,9011", func(ctx context.Context, addr string) error {
		if addr == "127.0.0.1:9011" {
			select {
			case <-waiting:
				return blocked
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		close(waiting)
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	})
	require.ErrorIs(t, err, blocked)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("failed probe did not cancel sibling")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = probeRelayDataPorts(ctx, "127.0.0.1:9009", "9010", func(ctx context.Context, _ string) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	})
	require.ErrorIs(t, err, context.Canceled)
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

func waitingRelayPeer(t *testing.T, addr, room string) *comm.Comm {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, _, _, err := tcp.ConnectToTCPServerControlContext(ctx, addr, "pass123", room)
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	return conn
}

func checkPeerMessage(t *testing.T, peer *comm.Comm, want string) {
	t.Helper()
	data, err := receiveControlFrameWithBudget(peer, localProbeReadTimeout)
	require.NoError(t, err)
	require.Equal(t, want, string(data))
}

func TestConnectLocalRelayControlContextDoesNotConsumeSenderRoom(t *testing.T) {
	brokenAddr := startBrokenLocalRelay(t)

	// Sender waits in the room on the broken local relay.
	sender := waitingRelayPeer(t, brokenAddr, "untouched-room")

	client := &Client{
		Options: Options{IsSender: false, RelayPassword: "pass123", RoomName: "untouched-room"},
		stop:    newStop(t.Context()),
	}
	defer client.stop.Cancel()

	if _, err := client.connectLocalRelayControlContext(t.Context(), "", brokenAddr); err == nil {
		t.Fatal("expected broken local relay to be rejected")
	}

	// A real peer can still pair with the waiting sender.
	peer := waitingRelayPeer(t, brokenAddr, "untouched-room")
	require.NoError(t, peer.Send([]byte("real-peer")))
	checkPeerMessage(t, sender, "real-peer")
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
	firstPeer := waitingRelayPeer(t, first.address, "single-join-room")
	secondPeer := waitingRelayPeer(t, second.address, "single-join-room")

	res, err := client.connectLocalRelayControlContext(t.Context(), "", first.address, second.address)
	if err != nil {
		t.Fatalf("connectLocalRelayControlContext failed: %v", err)
	}
	defer res.connection.Close()
	if err := res.connection.Send([]byte("winner")); err != nil {
		t.Fatalf("send winner: %v", err)
	}

	winner, loser, unused := firstPeer, secondPeer, second.address
	if res.address == second.address {
		winner, loser, unused = secondPeer, firstPeer, first.address
	}
	checkPeerMessage(t, winner, "winner")
	// Prove the other room is still available by pairing with it.
	other := waitingRelayPeer(t, unused, "single-join-room")
	require.NoError(t, other.Send([]byte("second-peer")))
	checkPeerMessage(t, loser, "second-peer")
}

func TestConnectLocalRelayControlContextBypassesUnreachableCandidate(t *testing.T) {
	hanging, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hanging.Close()
	// Leave the connection in the accept queue without answering PAKE.
	healthy := startTestRelay(t, 1)
	client := &Client{
		Options: Options{IsSender: false, RelayPassword: "pass123", RoomName: "bypass-room"},
		stop:    newStop(t.Context()),
	}
	defer client.stop.Cancel()

	waitingRelayPeer(t, healthy.address, "bypass-room")
	start := time.Now()
	res, err := client.connectLocalRelayControlContext(t.Context(), "", hanging.Addr().String(), healthy.address)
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

func TestReceiveRetainsPublicRelayWhenAdvertisedLocalPortIsBlocked(t *testing.T) {
	external := startTestRelay(t, 2)
	old := peerDiscover
	defer func() { peerDiscover = old }()
	peerDiscover = func(...peerdiscovery.Settings) ([]peerdiscovery.Discovered, error) { return nil, nil }
	receiveDir := t.TempDir()
	t.Chdir(receiveDir)
	source := filepath.Join(t.TempDir(), "test.bin")
	payload := bytes.Repeat([]byte("transfer-on-retained-relay"), 32768)
	require.NoError(t, os.WriteFile(source, payload, 0600))
	files, dirs, count, err := GetFilesInfo([]string{source}, false, false, nil)
	require.NoError(t, err)
	ports := freeConsecutiveTestPorts(t, 4)
	opts := Options{
		IsSender: true, SharedSecret: "blocked-local-port", RelayAddress: external.address,
		RelayPorts: ports[:3], RelayPassword: "pass123", Curve: "p256",
		NoCompress: true, Transport: TransportRelay, DisableClipboard: true, NoPrompt: true,
	}
	sender, err := newTestClient(opts)
	require.NoError(t, err)
	sender.localIPLookup = func() ([]string, error) { return []string{"127.0.0.1"}, nil }
	run := sender.stop.run
	// Advertise an additional unreachable port on the local relay only.
	blocked := ports[3]
	sender.stop.run = func(ctx context.Context, level string, ln net.Listener, pw string, banner ...string) error {
		return run(ctx, level, ln, pw, banner[0]+","+blocked)
	}
	opts.IsSender = false
	opts.Transport = TransportAuto
	opts.RelayCandidates = []string{external.address}
	receiver, err := newTestClient(opts)
	require.NoError(t, err)
	defer cancelClients(sender, receiver)
	out := make(chan error, 2)
	go func() { out <- sender.Send(files, dirs, count) }()
	go func() { out <- receiver.Receive() }()
	waitForTransferResults(t, out, 2, 10*time.Second, sender, receiver)
	addr, _ := receiver.currentRelayControlRoute()
	require.Equal(t, external.address, addr)
	got, err := os.ReadFile(filepath.Join(receiveDir, "test.bin"))
	require.NoError(t, err)
	require.Equal(t, payload, got)
}
