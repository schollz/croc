package tcp

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/stretchr/testify/require"
)

func beforeRoomConn(t *testing.T, address string) *comm.Comm {
	t.Helper()
	conn, err := comm.NewConnectionContext(t.Context(), address, time.Second)
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	timer := time.AfterFunc(5*time.Second, conn.Close)
	t.Cleanup(func() { timer.Stop() })
	return conn
}

func expectPeerMessage(t *testing.T, peer *comm.Comm, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := peer.ReceiveWithDeadline(deadline)
		require.NoError(t, err)
		if !bytes.Equal(got, []byte{1}) {
			require.Equal(t, want, string(got))
			return
		}
	}
}

func TestHandshakeTCPServerBeforeRoomDoesNotJoinUntilCalled(t *testing.T) {
	s, address, stop := startConfiguredTestServer(t, WithBanner("9010,9011"))
	defer stop()

	conn := beforeRoomConn(t, address)

	banner, _, _, _, err := HandshakeTCPServerBeforeRoom(conn, "pass123")
	require.NoError(t, err)
	require.Equal(t, "9010,9011", banner)

	// Closing before calling join must leave no room behind.
	conn.Close()
	require.Eventually(t, func() bool {
		s.rooms.Lock()
		defer s.rooms.Unlock()
		return len(s.rooms.rooms) == 0
	}, time.Second, 10*time.Millisecond)
}

func TestHandshakeTCPServerBeforeRoomJoinsSameSocket(t *testing.T) {
	_, address, stop := startConfiguredTestServer(t, WithBanner("9010,9011"))
	defer stop()

	conn := beforeRoomConn(t, address)

	banner, _, _, join, err := HandshakeTCPServerBeforeRoom(conn, "pass123")
	require.NoError(t, err)
	require.Equal(t, "9010,9011", banner)

	require.NoError(t, join("same-socket-room"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	peer, _, _, _, err := ConnectToTCPServerControlContext(ctx, address, "pass123", "same-socket-room", time.Second)
	require.NoError(t, err)
	defer peer.Close()
	require.NoError(t, conn.Send([]byte("hello-pre-room")))
	expectPeerMessage(t, peer, "hello-pre-room")
}

func TestHandshakeTCPServerBeforeRoomRejectsBadPassword(t *testing.T) {
	_, address, stop := startConfiguredTestServer(t, WithBanner("9010,9011"))
	defer stop()

	conn := beforeRoomConn(t, address)

	_, _, _, join, err := HandshakeTCPServerBeforeRoom(conn, "wrong-password")
	require.EqualError(t, err, "bad password")
	require.Nil(t, join)
	require.NoError(t, conn.Connection().SetDeadline(time.Now().Add(time.Second)))
}

func TestHandshakeTCPServerBeforeRoomHonorsPreRoomCloseWithWaitingPeer(t *testing.T) {
	_, address, stop := startConfiguredTestServer(t, WithBanner("9010,9011"))
	defer stop()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sender, _, _, _, err := ConnectToTCPServerControlContext(ctx, address, "pass123", "real-room")
	require.NoError(t, err)
	defer sender.Close()

	conn := beforeRoomConn(t, address)
	_, _, _, _, err = HandshakeTCPServerBeforeRoom(conn, "pass123")
	require.NoError(t, err)
	conn.Close()

	// The sender can still pair with the real receiver after the probe closes.
	receiver := beforeRoomConn(t, address)
	_, _, _, err = HandshakeTCPServerCapability(receiver, "pass123", "real-room")
	require.NoError(t, err)
	require.NoError(t, receiver.Send([]byte("real-peer")))
	expectPeerMessage(t, sender, "real-peer")
}
