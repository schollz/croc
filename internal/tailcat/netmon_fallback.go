//go:build !js

package tailcat

import (
	"net"
	"net/netip"
	"time"

	"tailscale.com/net/netmon"
)

func androidInterfacesOrFallback(
	systemIfaces func() ([]net.Interface, error),
	probeIP func(network, addr string) (netip.Addr, bool),
) ([]netmon.Interface, error) {
	if ifs, err := systemIfaces(); err == nil {
		wrapped := make([]netmon.Interface, len(ifs))
		for i := range ifs {
			wrapped[i].Interface = &ifs[i]
		}
		return wrapped, nil
	}
	// UDP Dial performs only a local kernel route lookup and transmits zero bytes.
	var addrs []net.Addr
	if ip, ok := probeIP("udp4", "8.8.8.8:53"); ok {
		addrs = append(addrs, &net.IPNet{IP: ip.AsSlice(), Mask: net.CIDRMask(32, 32)})
	}
	if ip, ok := probeIP("udp6", "[2001:4860:4860::8888]:53"); ok {
		addrs = append(addrs, &net.IPNet{IP: ip.AsSlice(), Mask: net.CIDRMask(128, 128)})
	}
	if len(addrs) == 0 {
		// Offline or between networks: keep InterfaceState non-nil and empty so
		// netmon.NewStatic/New do not leave netcheck with a nil *netmon.State.
		return []netmon.Interface{}, nil
	}
	return []netmon.Interface{{
		Interface: &net.Interface{
			MTU:   1500,
			Name:  "android",
			Flags: net.FlagUp | net.FlagRunning,
		},
		AltAddrs: addrs,
	}}, nil
}

func probeAndroidOutboundIP(network, addr string) (netip.Addr, bool) {
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.Dial(network, addr)
	if err != nil {
		return netip.Addr{}, false
	}
	defer c.Close()
	ua, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok {
		return netip.Addr{}, false
	}
	ip, ok := netip.AddrFromSlice(ua.IP)
	if !ok {
		return netip.Addr{}, false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsUnspecified() {
		return netip.Addr{}, false
	}
	return ip, true
}
