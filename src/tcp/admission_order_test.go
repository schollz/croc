package tcp

import (
	"bytes"
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/crypt"
	"github.com/stretchr/testify/require"
)

// Delay the first admission write before it reaches the socket. Forwarding
// writes use the raw connection, so Comm's write lock cannot order them.
type delayedAdmissionConn struct {
	net.Conn
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (c *delayedAdmissionConn) Write(p []byte) (int, error) {
	first := false
	c.once.Do(func() {
		first = true
		close(c.started)
	})
	if first {
		<-c.release
	}
	return c.Conn.Write(p)
}

func TestRoomAdmissionConfirmsFirstPeerBeforeForwarding(t *testing.T) {
	for _, fast := range []bool{false, true} {
		name := "PAKE"
		if fast {
			name = "fast"
		}
		for _, outcome := range []string{"forward", "first-peer-closed", "relay-canceled"} {
			t.Run(name+"/"+outcome, func(t *testing.T) {
				s := newDefaultServer()
				s.rooms.rooms = make(map[string]roomInfo)
				firstServer, firstClient := net.Pipe()
				secondServer, secondClient := net.Pipe()
				delayed := &delayedAdmissionConn{
					Conn: firstServer, started: make(chan struct{}), release: make(chan struct{}),
				}
				first, second := comm.New(delayed), comm.New(secondServer)
				firstPeer, secondPeer := comm.New(firstClient), comm.New(secondClient)
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(delayed.release) }) }
				var wg sync.WaitGroup
				t.Cleanup(func() {
					s.stop.Cancel()
					first.Close()
					second.Close()
					firstPeer.Close()
					secondPeer.Close()
					release()
					wg.Wait()
				})

				key := bytes.Repeat([]byte{7}, 32)
				handshake := handshakeResult{room: "admission-order", strongKeyForEncryption: key, fast: fast}
				join := func(c *comm.Comm) <-chan error {
					done := make(chan error, 1)
					wg.Go(func() {
						_, err := s.clientCommunication(c, handshake)
						done <- err
					})
					return done
				}
				firstDone := join(first)
				select {
				case <-delayed.started:
				case <-time.After(5 * time.Second):
					t.Fatal("first peer did not reach admission confirmation")
				}
				secondDone := join(second)
				readConfirmation := func(peer *comm.Comm) {
					t.Helper()
					frame, err := peer.ReceiveWithDeadline(time.Now().Add(5 * time.Second))
					require.NoError(t, err)
					if !fast {
						frame, err = crypt.Decrypt(frame, key)
						require.NoError(t, err)
					}
					require.Equal(t, []byte("ok"), frame)
				}
				readConfirmation(secondPeer)
				if outcome == "first-peer-closed" {
					firstPeer.Close()
					release()
					require.Error(t, <-firstDone)
					select {
					case err := <-secondDone:
						require.Error(t, err)
					case <-time.After(5 * time.Second):
						t.Fatal("second peer did not stop after the first confirmation failed")
					}
					return
				}
				if outcome == "relay-canceled" {
					s.stop.Cancel()
					select {
					case err := <-secondDone:
						require.ErrorIs(t, err, context.Canceled)
					case <-time.After(5 * time.Second):
						t.Fatal("second peer did not stop while waiting for the first confirmation")
					}
					return
				}

				payload := []byte("handshake")
				sent := make(chan error, 1)
				wg.Go(func() { sent <- secondPeer.Send(payload) })
				// The other peer is ready and has sent application data, but the
				// first peer must receive its admission confirmation before any of it.
				frame, err := firstPeer.ReceiveWithDeadline(time.Now().Add(100 * time.Millisecond))
				require.Error(t, err, "received application frame %q before admission confirmation", frame)
				var timeout net.Error
				require.ErrorAs(t, err, &timeout)
				require.True(t, timeout.Timeout())

				release()
				readConfirmation(firstPeer)
				frame, err = firstPeer.ReceiveWithDeadline(time.Now().Add(5 * time.Second))
				require.NoError(t, err)
				require.Equal(t, payload, frame)
				require.NoError(t, <-sent)
				require.NoError(t, <-firstDone)
				firstPeer.Close()
				require.NoError(t, <-secondDone)
			})
		}
	}
}
