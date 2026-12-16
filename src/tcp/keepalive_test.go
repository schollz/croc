package tcp

import (
	"io"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/stretchr/testify/require"
)

// Enter the same post-handshake path as serve, with an unbuffered connection
// so the test controls exactly when each relay write can finish.
func joinKeepaliveRoom(t *testing.T, s *server) (*comm.Comm, <-chan error) {
	t.Helper()
	local, remote := net.Pipe()
	relay, peer := comm.New(local), comm.New(remote)
	t.Cleanup(relay.Close)
	t.Cleanup(peer.Close)
	require.NoError(t, local.SetDeadline(time.Time{}))
	done := make(chan error, 1)
	go func() {
		_, err := s.clientCommunication(relay, handshakeResult{room: "waiting", fast: true})
		done <- err
	}()
	frame, err := peer.ReceiveWithDeadline(time.Now().Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, []byte("ok"), frame)
	return peer, done
}

func blockedKeepalive(t *testing.T, s *server) (*comm.Comm, <-chan error) {
	t.Helper()
	t.Cleanup(s.stop.Cancel)
	s.rooms.rooms = make(map[string]roomInfo)
	first, done := joinKeepaliveRoom(t, s)

	// Read only the header. The relay is now stuck writing the payload.
	var header [8]byte
	_, err := io.ReadFull(first.Connection(), header[:])
	require.NoError(t, err)
	require.Equal(t, "croc\x01\x00\x00\x00", string(header[:]))
	synctest.Wait()
	require.True(t, s.rooms.TryLock(), "blocked keepalive holds the room map lock")
	s.rooms.Unlock()
	return first, done
}

func TestKeepaliveDoesNotBlockOtherRooms(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newDefaultServer()
		first, done := blockedKeepalive(t, s)

		require.True(t, s.admitToRoom("other", nil).created)
		require.False(t, s.admitToRoom("other", nil).created)
		s.rooms.Lock()
		full := s.rooms.rooms["other"].full
		s.rooms.Unlock()
		require.True(t, full)
		s.deleteRoom("other", nil)
		s.rooms.Lock()
		_, other := s.rooms.rooms["other"]
		_, waiting := s.rooms.rooms["waiting"]
		s.rooms.Unlock()
		require.False(t, other)
		require.True(t, waiting)

		time.Sleep(keepaliveWriteTimeout)
		synctest.Wait()
		select {
		case err := <-done:
			require.ErrorIs(t, err, os.ErrDeadlineExceeded)
		default:
			t.Fatal("blocked keepalive did not time out")
		}
		require.Empty(t, s.rooms.rooms)
		_, err := first.Connection().Read(make([]byte, 1))
		require.ErrorIs(t, err, io.EOF)
	})
}

func TestKeepaliveHandoff(t *testing.T) {
	for _, outcome := range []string{"forward", "timeout"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newDefaultServer()
				paired := false
				s.roomPaired = func() { paired = true }
				first, firstDone := blockedKeepalive(t, s)
				second, secondDone := joinKeepaliveRoom(t, s)
				synctest.Wait()
				require.False(t, paired, "pipe started during a keepalive")

				if outcome == "timeout" {
					time.Sleep(keepaliveWriteTimeout)
					synctest.Wait()
					require.ErrorIs(t, <-firstDone, os.ErrDeadlineExceeded)
					require.ErrorIs(t, <-secondDone, os.ErrDeadlineExceeded)
					require.False(t, paired)
					require.Empty(t, s.rooms.rooms)
					return
				}

				var payload [1]byte
				_, err := io.ReadFull(first.Connection(), payload[:])
				require.NoError(t, err)
				require.Equal(t, byte(1), payload[0])
				synctest.Wait()
				require.True(t, paired)
				require.NoError(t, <-firstDone)

				// A stale keepalive deadline would break writes to the first peer.
				time.Sleep(keepaliveWriteTimeout + time.Second)
				sent := make(chan error, 1)
				go func() { sent <- second.Send([]byte("forwarded")) }()
				frame, err := first.ReceiveWithDeadline(time.Now().Add(time.Second))
				require.NoError(t, err)
				require.Equal(t, []byte("forwarded"), frame)
				require.NoError(t, <-sent)
				first.Close()
				require.NoError(t, <-secondDone)
			})
		})
	}
}

func TestKeepaliveEvictedRoomNameReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newDefaultServer()
		s.maxRoomsOpen = 1
		_, done := blockedKeepalive(t, s)
		eviction := s.admitToRoom("other", nil)
		require.True(t, eviction.evicted)
		// Reuse the name before the evicting goroutine closes the old socket.
		local, remote := net.Pipe()
		defer local.Close()
		defer remote.Close()
		replacement := comm.New(local)
		require.True(t, s.admitToRoom("waiting", replacement).created)
		eviction.evictedConnection.Close()
		synctest.Wait()
		require.Error(t, <-done)
		require.Same(t, replacement, s.rooms.rooms["waiting"].first)
		require.NoError(t, local.SetDeadline(time.Time{}))
	})
}

func TestKeepaliveRoomCleanup(t *testing.T) {
	for _, outcome := range []string{"expired", "shutdown"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newDefaultServer()
				s.roomTTL = time.Second
				s.roomCleanupInterval = 2 * time.Second
				_, done := blockedKeepalive(t, s)
				go s.deleteOldRooms()
				synctest.Wait()
				if outcome == "shutdown" {
					s.stop.Cancel()
				} else {
					time.Sleep(s.roomCleanupInterval)
				}
				synctest.Wait()
				select {
				case err := <-done:
					require.Error(t, err)
				default:
					t.Fatal("room cleanup did not interrupt blocked keepalive")
				}
				require.Empty(t, s.rooms.rooms)
			})
		})
	}
}
