package comm

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestDirectoryTXTUsesSOCKSProxyWithoutLocalDNS(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	oldSocks, oldHTTP, oldResolver := Socks5Proxy, HttpProxy, net.DefaultResolver
	Socks5Proxy, HttpProxy = listener.Addr().String(), ""
	var localQueries atomic.Int32
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		localQueries.Add(1)
		return nil, net.ErrClosed
	}}
	t.Cleanup(func() { Socks5Proxy, HttpProxy, net.DefaultResolver = oldSocks, oldHTTP, oldResolver })
	done := make(chan error, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer connection.Close()
		_ = connection.SetDeadline(time.Now().Add(3 * time.Second))
		var greeting [2]byte
		if _, err := io.ReadFull(connection, greeting[:]); err != nil {
			done <- err
			return
		}
		methods := make([]byte, greeting[1])
		if _, err := io.ReadFull(connection, methods); err != nil {
			done <- err
			return
		}
		_, _ = connection.Write([]byte{5, 0})
		var header [4]byte
		if _, err := io.ReadFull(connection, header[:]); err != nil {
			done <- err
			return
		}
		if header[3] != 1 {
			done <- net.InvalidAddrError("DNS proxy destination must be an IP literal")
			return
		}
		var target [6]byte
		if _, err := io.ReadFull(connection, target[:]); err != nil {
			done <- err
			return
		}
		if binary.BigEndian.Uint16(target[4:]) != 53 {
			done <- net.InvalidAddrError("expected DNS port 53")
			return
		}
		_, _ = connection.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
		var length [2]byte
		if _, err := io.ReadFull(connection, length[:]); err != nil {
			done <- err
			return
		}
		packet := make([]byte, binary.BigEndian.Uint16(length[:]))
		if _, err := io.ReadFull(connection, packet); err != nil {
			done <- err
			return
		}
		var query dnsmessage.Message
		if err := query.Unpack(packet); err != nil {
			done <- err
			return
		}
		if query.Questions[0].Name.String() != "relays.getcroc.com." {
			done <- net.InvalidAddrError("unexpected DNS question")
			return
		}
		response := dnsmessage.Message{Header: dnsmessage.Header{ID: query.ID, Response: true, RecursionAvailable: true}, Questions: query.Questions,
			Answers: []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: query.Questions[0].Name, Class: dnsmessage.ClassINET, Type: dnsmessage.TypeTXT, TTL: 60}, Body: &dnsmessage.TXTResource{TXT: []string{"v=croc1;relays=proxy.example:9009"}}}}}
		bytes, err := response.Pack()
		if err != nil {
			done <- err
			return
		}
		binary.BigEndian.PutUint16(length[:], uint16(len(bytes)))
		_, err = connection.Write(append(length[:], bytes...))
		done <- err
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	records, err := LookupTXT(ctx, "relays.getcroc.com")
	require.NoError(t, err)
	require.Equal(t, []string{"v=croc1;relays=proxy.example:9009"}, records)
	require.NoError(t, <-done)
	require.Zero(t, localQueries.Load())
}
