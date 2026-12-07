package models

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

// LookupTXT uses the OS resolver normally. Internal DNS and proxy mode use
// the existing public DNS servers. A proxy dialer always carries DNS over TCP
// through the proxy, preserving remote DNS without a local directory lookup.
func LookupTXT(ctx context.Context, name string, dial func(context.Context, string) (net.Conn, error)) ([]string, error) {
	if dial == nil && !INTERNAL_DNS {
		return net.DefaultResolver.LookupTXT(ctx, name)
	}
	if dial == nil {
		dial = func(ctx context.Context, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		}
	}
	var failures []error
	for _, server := range publicDNS {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dial(ctx, server+":53")
		}}
		records, err := resolver.LookupTXT(attemptCtx, name)
		cancel()
		if err == nil {
			return records, nil
		}
		failures = append(failures, err)
	}
	return nil, fmt.Errorf("TXT lookup failed through configured DNS servers: %w", errors.Join(failures...))
}
