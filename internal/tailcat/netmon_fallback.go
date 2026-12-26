//go:build !js

package tailcat

import (
	"net"

	"tailscale.com/net/netmon"
)

func androidInterfacesOrFallback(
	systemIfaces func() ([]net.Interface, error),
	fallback func() ([]netmon.Interface, error),
) ([]netmon.Interface, error) {
	if ifs, err := systemIfaces(); err == nil {
		wrapped := make([]netmon.Interface, len(ifs))
		for i := range ifs {
			wrapped[i].Interface = &ifs[i]
		}
		return wrapped, nil
	}
	if fallback != nil {
		if ifs, err := fallback(); err == nil {
			return ifs, nil
		}
	}
	// Offline or between networks: return an empty list so netmon.New/NewStatic
	// start with a non-nil empty *netmon.State instead of failing.
	return []netmon.Interface{}, nil
}
