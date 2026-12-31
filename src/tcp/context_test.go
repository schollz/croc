package tcp

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/schollz/croc/v11/internal/testrelay"
	"github.com/schollz/croc/v11/src/comm"
	"github.com/stretchr/testify/require"
)

func TestConnectToTCPServerControlContextCancelsHandshake(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var connection *comm.Comm
	err := testrelay.Stall(t, "127.0.0.1", nil, func(address string) error {
		var err error
		connection, _, _, _, err = ConnectToTCPServerControlContext(ctx, address, "pass", "room", time.Second)
		return err
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, connection)
}

func TestConnectToTCPServerWithCapabilityContextCancelsFastHandshake(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := testrelay.Stall(t, "127.0.0.1", cancel, func(address string) error {
		_, _, _, _, err := ConnectToTCPServerWithCapabilityContext(ctx, address, "pass", "room-0", "capability", time.Second)
		return err
	})
	require.ErrorIs(t, err, context.Canceled)
}

func TestSuccessfulRelayHandshakeReleasesConnection(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	require.NoError(t, runRelayHandshake(ctx, comm.New(client), time.Second, func() error { return nil }))
	cancel()
	require.NoError(t, client.SetDeadline(time.Now().Add(time.Second)))
	done := make(chan error, 1)
	go func() {
		_, err := peer.Write([]byte("x"))
		done <- err
	}()
	var b [1]byte
	_, err := client.Read(b[:])
	require.NoError(t, err)
	require.NoError(t, <-done)
	require.Equal(t, byte('x'), b[0])
}
