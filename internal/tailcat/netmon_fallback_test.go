//go:build !js

package tailcat

import (
	"errors"
	"net"
	"net/netip"
	"testing"

	"tailscale.com/net/netmon"
)

func TestAndroidInterfacesFallbackBuildsSyntheticRoutes(t *testing.T) {
	ifaces, err := androidInterfacesOrFallback(
		func() ([]net.Interface, error) { return nil, errors.New("netlinkrib: permission denied") },
		func(network, _ string) (netip.Addr, bool) {
			if network == "udp4" {
				return netip.MustParseAddr("192.168.1.42"), true
			}
			return netip.Addr{}, false
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ifaces) != 1 || ifaces[0].Name != "android" || len(ifaces[0].AltAddrs) != 1 {
		t.Fatalf("unexpected synthetic interface: %+v", ifaces)
	}
}

func TestAndroidInterfacesFallbackOfflineReturnsNonNilEmptyState(t *testing.T) {
	t.Cleanup(func() { netmon.RegisterInterfaceGetter(nil) })
	netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
		return androidInterfacesOrFallback(
			func() ([]net.Interface, error) { return nil, errors.New("netlinkrib: permission denied") },
			func(string, string) (netip.Addr, bool) { return netip.Addr{}, false },
		)
	})
	m := netmon.NewStatic()
	st := m.InterfaceState()
	if st == nil {
		t.Fatal("expected non-nil InterfaceState when offline")
	}
	if st.HaveV4 || st.HaveV6 {
		t.Fatalf("expected HaveV4=false, HaveV6=false when offline, got %+v", st)
	}
}
