//go:build android

package tailcat

import (
	"net"

	_ "tailscale.com/feature/androidbin"
	"tailscale.com/net/netmon"
)

// RegisterInterfaceGetter bypasses netmon.HookInterfacesFallback, so invoke
// androidbin's registered fallback explicitly and return an empty slice when
// offline so netmon.New still starts cleanly. Importing androidbin also pulls
// in androiddns, which activates only on android && !cgo builds.
func init() {
	fallback := netmon.HookInterfacesFallback.GetOrNil()
	netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
		return androidInterfacesOrFallback(net.Interfaces, fallback), nil
	})
}
