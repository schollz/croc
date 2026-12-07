package models

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestTXTLookupUsesProvidedTCPDialer(t *testing.T) {
	previousResolver := net.DefaultResolver
	var localQueries atomic.Int32
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		localQueries.Add(1)
		return nil, net.ErrClosed
	}}
	t.Cleanup(func() { net.DefaultResolver = previousResolver })
	var tunneled atomic.Int32
	records, err := LookupTXT(t.Context(), "relays.getcroc.com", func(ctx context.Context, address string) (net.Conn, error) {
		tunneled.Add(1)
		require.Equal(t, publicDNS[0]+":53", address)
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			var header [2]byte
			if _, err := io.ReadFull(server, header[:]); err != nil {
				return
			}
			request := make([]byte, binary.BigEndian.Uint16(header[:]))
			if _, err := io.ReadFull(server, request); err != nil {
				return
			}
			var question dnsmessage.Message
			if err := question.Unpack(request); err != nil {
				return
			}
			response := dnsmessage.Message{Header: dnsmessage.Header{ID: question.Header.ID, Response: true, RecursionAvailable: true}, Questions: question.Questions,
				Answers: []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: question.Questions[0].Name, Class: dnsmessage.ClassINET, Type: dnsmessage.TypeTXT, TTL: 60}, Body: &dnsmessage.TXTResource{TXT: []string{"v=croc1;relays=", "relay.example:9009"}}}}}
			bytes, err := response.Pack()
			if err != nil {
				return
			}
			binary.BigEndian.PutUint16(header[:], uint16(len(bytes)))
			_, _ = server.Write(append(header[:], bytes...))
		}()
		return client, nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"v=croc1;relays=relay.example:9009"}, records)
	require.Zero(t, localQueries.Load())
	require.Positive(t, tunneled.Load())
}
