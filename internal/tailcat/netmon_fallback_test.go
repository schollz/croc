//go:build !js

package tailcat

import (
	"errors"
	"net"
	"reflect"
	"testing"

	"tailscale.com/net/netmon"
)

func TestAndroidInterfacesFallbackUsesSystemIfacesFirst(t *testing.T) {
	system := []net.Interface{{Name: "wlan0"}, {Name: "rmnet0"}}
	ifaces := androidInterfacesOrFallback(
		func() ([]net.Interface, error) { return system, nil },
		func() ([]netmon.Interface, error) {
			t.Fatal("called fallback despite successful interface lookup")
			return nil, nil
		},
	)
	if !reflect.DeepEqual(ifaces, []netmon.Interface{{Interface: &system[0]}, {Interface: &system[1]}}) {
		t.Fatalf("unexpected interfaces: %+v", ifaces)
	}
}

func TestAndroidInterfacesFallback(t *testing.T) {
	denied := func() ([]net.Interface, error) { return nil, errors.New("netlinkrib: permission denied") }
	want := netmon.Interface{
		Interface: &net.Interface{Name: "android", MTU: 1500, Flags: net.FlagUp | net.FlagRunning},
		AltAddrs:  []net.Addr{&net.IPNet{IP: net.IPv4(192, 168, 1, 42), Mask: net.CIDRMask(32, 32)}},
	}
	ifaces := androidInterfacesOrFallback(denied, func() ([]netmon.Interface, error) {
		return []netmon.Interface{want}, nil
	})
	if !reflect.DeepEqual(ifaces, []netmon.Interface{want}) {
		t.Fatalf("unexpected fallback interface: %+v", ifaces)
	}

	// Check the getter directly. NewStatic masks enumeration errors by
	// returning an empty state even when the getter fails.
	for name, hook := range map[string]func() ([]netmon.Interface, error){
		"offline": func() ([]netmon.Interface, error) { return nil, errors.New("no outbound routes") },
		"no hook": nil,
	} {
		t.Run(name, func(t *testing.T) {
			if got := androidInterfacesOrFallback(denied, hook); got == nil || len(got) != 0 {
				t.Fatalf("got %#v, want a non-nil empty interface list", got)
			}
		})
	}
}
