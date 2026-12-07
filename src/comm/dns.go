package comm

import (
	"context"
	"net"

	"github.com/schollz/croc/v11/src/models"
)

// LookupTXT follows the same DNS/proxy policy as relay connections. The raw
// TCP connection carries DNS framing, never croc framing or authentication.
func LookupTXT(ctx context.Context, name string) ([]string, error) {
	if Socks5Proxy == "" && HttpProxy == "" {
		return models.LookupTXT(ctx, name, nil)
	}
	return models.LookupTXT(ctx, name, func(ctx context.Context, address string) (net.Conn, error) {
		connection, err := NewConnectionContext(ctx, address, 0)
		if err != nil {
			return nil, err
		}
		return connection.connection, nil
	})
}
