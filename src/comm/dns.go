package comm

import (
	"context"
	"net"

	"github.com/schollz/croc/v11/src/models"
)

// LookupTXT follows the same DNS/proxy policy as relay connections. The raw
// TCP connection carries DNS framing, never croc framing or authentication.
func LookupTXT(ctx context.Context, name string) ([]string, error) {
	return LookupTXTWithProxy(ctx, name, Socks5Proxy, HttpProxy)
}

// LookupTXTWithProxy uses a snapshot of the caller's proxy settings so a
// canceled startup lookup never races with command initialization.
func LookupTXTWithProxy(ctx context.Context, name, socks5, httpProxy string) ([]string, error) {
	if socks5 == "" && httpProxy == "" {
		return models.LookupTXT(ctx, name, nil)
	}
	return models.LookupTXT(ctx, name, func(ctx context.Context, address string) (net.Conn, error) {
		connection, err := newConnectionContext(ctx, address, socks5, httpProxy, 0)
		if err != nil {
			return nil, err
		}
		return connection.connection, nil
	})
}
