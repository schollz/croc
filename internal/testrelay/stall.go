// Package testrelay provides local relay fixtures for client tests.
package testrelay

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

// Stall accepts one connection without replying. It checks that the client
// returns and releases the socket, even when canceled during admission.
func Stall(t *testing.T, host string, onAccept context.CancelFunc, connect func(address string) error) error {
	t.Helper()
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() { result <- connect(net.JoinHostPort(host, port)) }()
	if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatalf("relay did not accept a connection: %v", err)
	}
	defer conn.Close()
	// A second dial (e.g. an accidental legacy retry) must fail the test.
	listener.Close()
	if onAccept != nil {
		onAccept()
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("client did not close the stalled connection")
	}
	select {
	case err := <-result:
		return err
	case <-time.After(time.Second):
		t.Fatal("client remained blocked after closing the connection")
		return nil
	}
}
