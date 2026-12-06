package quictransport

import (
	"context"
	"errors"
	"net"
	"time"
)

const DefaultDialTimeout = 3 * time.Second

var ErrNotImplemented = errors.New("quictransport: not implemented yet")

type Session struct {
}

func (s *Session) OpenStream(ctx context.Context) (net.Conn, error) {
	return nil, ErrNotImplemented
}

func (s *Session) AcceptStream(ctx context.Context) (net.Conn, error) {
	return nil, ErrNotImplemented
}

func (s *Session) Close() error {
	return nil
}

type Listener struct {
}

func Listen(listenAddr string) (*Listener, string, error) {
	return nil, "", ErrNotImplemented
}

func (l *Listener) Addr() net.Addr {
	return nil
}

func (l *Listener) Accept(ctx context.Context) (*Session, error) {
	return nil, ErrNotImplemented
}

func (l *Listener) Close() error {
	return nil
}

func Dial(ctx context.Context, addrs []string, expectedFingerprint string, timeout time.Duration) (*Session, error) {
	return nil, ErrNotImplemented
}
