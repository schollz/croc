//go:build !js

package tailcat

import (
	"errors"
	"net"
	"testing"

	"tailscale.com/net/netmon"
)

func TestAndroidInterfacesFallbackUsesSystemIfacesFirst(t *testing.T) {
	fallbackCalled := false
	ifaces, err := androidInterfacesOrFallback(
		func() ([]net.Interface, error) {
			return []net.Interface{{Name: "wlan0", MTU: 1500, Flags: net.FlagUp}}, nil
		},
		func() ([]netmon.Interface, error) {
			fallbackCalled = true
			return nil, errors.New("should not be called")
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fallbackCalled {
		t.Fatal("expected fallback not to be called when systemIfaces succeeds")
	}
	if len(ifaces) != 1 || ifaces[0].Name != "wlan0" {
		t.Fatalf("unexpected interfaces: %+v", ifaces)
	}
}

func TestAndroidInterfacesFallbackUsesHookResult(t *testing.T) {
	want := []netmon.Interface{{
		Interface: &net.Interface{Name: "android", MTU: 1500, Flags: net.FlagUp | net.FlagRunning},
		AltAddrs:  []net.Addr{&net.IPNet{IP: net.IPv4(192, 168, 1, 42), Mask: net.CIDRMask(32, 32)}},
	}}
	ifaces, err := androidInterfacesOrFallback(
		func() ([]net.Interface, error) { return nil, errors.New("netlinkrib: permission denied") },
		func() ([]netmon.Interface, error) { return want, nil },
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ifaces) != 1 || ifaces[0].Name != "android" || len(ifaces[0].AltAddrs) != 1 {
		t.Fatalf("unexpected fallback interface: %+v", ifaces)
	}
}

func TestAndroidInterfacesFallbackOfflineReturnsNonNilEmptyState(t *testing.T) {
	t.Cleanup(func() { netmon.RegisterInterfaceGetter(nil) })
	netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
		return androidInterfacesOrFallback(
			func() ([]net.Interface, error) { return nil, errors.New("netlinkrib: permission denied") },
			func() ([]netmon.Interface, error) { return nil, errors.New("androidbin: no outbound routes found") },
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

func TestAndroidInterfacesFallbackNilHookReturnsEmpty(t *testing.T) {
	ifaces, err := androidInterfacesOrFallback(
		func() ([]net.Interface, error) { return nil, errors.New("netlinkrib: permission denied") },
		nil,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ifaces) != 0 {
		t.Fatalf("expected empty interfaces, got %+v", ifaces)
	}
}
