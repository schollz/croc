package tcp

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/stretchr/testify/require"
)

func TestHandshakeTCPServerBeforeRoomDoesNotJoinUntilCalled(t *testing.T) {
	s, address, stop := startConfiguredTestServer(t, WithBanner("9010,9011"))
	defer stop()

	conn, err := comm.NewConnectionContext(t.Context(), address, time.Second)
	require.NoError(t, err)
	defer conn.Close()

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

	conn, err := comm.NewConnectionContext(t.Context(), address, time.Second)
	require.NoError(t, err)
	defer conn.Close()

	banner, _, _, join, err := HandshakeTCPServerBeforeRoom(conn, "pass123")
	require.NoError(t, err)
	require.Equal(t, "9010,9011", banner)

	joined := make(chan error, 1)
	go func() {
		joined <- join("same-socket-room")
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	peer, _, _, _, err := ConnectToTCPServerControlContext(ctx, address, "pass123", "same-socket-room", time.Second)
	require.NoError(t, err)
	defer peer.Close()

	require.NoError(t, <-joined)

	want := []byte("hello-pre-room")
	require.NoError(t, conn.Send(want))
	for {
		got, recvErr := peer.Receive()
		require.NoError(t, recvErr)
		if bytes.Equal(got, []byte{1}) {
			continue
		}
		require.Equal(t, want, got)
		break
	}
}

func TestHandshakeTCPServerBeforeRoomRejectsBadPassword(t *testing.T) {
	_, address, stop := startConfiguredTestServer(t, WithBanner("9010,9011"))
	defer stop()

	conn, err := comm.NewConnectionContext(t.Context(), address, time.Second)
	require.NoError(t, err)
	defer conn.Close()

	_, _, _, join, err := HandshakeTCPServerBeforeRoom(conn, "wrong-password")
	require.EqualError(t, err, "bad password")
	require.Nil(t, join)
	require.NoError(t, conn.Connection().SetDeadline(time.Now().Add(time.Second)))
}

func TestHandshakeTCPServerBeforeRoomHonorsPreRoomCloseWithWaitingPeer(t *testing.T) {
	_, address, stop := startConfiguredTestServer(t, WithBanner("9010,9011"))
	defer stop()

	// Sender waits in the room for a peer message.
	senderReady := make(chan struct{})
	waitingDone := make(chan error, 1)
	senderMsg := make(chan []byte, 1)
	go func() {
		sender, _, _, _, err := ConnectToTCPServerControlContext(t.Context(), address, "pass123", "real-room", 5*time.Second)
		if err != nil {
			waitingDone <- err
			return
		}
		defer sender.Close()
		close(senderReady)
		for {
			msg, recvErr := sender.Receive()
			if recvErr != nil {
				waitingDone <- recvErr
				return
			}
			if bytes.Equal(msg, []byte{1}) {
				continue
			}
			senderMsg <- msg
			waitingDone <- nil
			return
		}
	}()
	<-senderReady

	// Probe and close before calling join; waiting sender must remain untouched.
	conn, err := comm.NewConnectionContext(t.Context(), address, time.Second)
	require.NoError(t, err)
	_, _, _, _, err = HandshakeTCPServerBeforeRoom(conn, "pass123")
	require.NoError(t, err)
	conn.Close()

	select {
	case err := <-waitingDone:
		t.Fatalf("closing before join unexpectedly disturbed waiting sender: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	// Real receiver can still pair with the waiting sender and exchange data.
	realConn, err := net.DialTimeout("tcp", address, time.Second)
	require.NoError(t, err)
	receiver := comm.New(realConn)
	defer receiver.Close()
	_, _, _, err = HandshakeTCPServerCapability(receiver, "pass123", "real-room")
	require.NoError(t, err)
	require.NoError(t, receiver.Send([]byte("real-peer")))
	require.NoError(t, <-waitingDone)
	require.Equal(t, []byte("real-peer"), <-senderMsg)
}
