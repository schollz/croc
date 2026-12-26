//go:build android

package tailcat

import (
	"net"

	"tailscale.com/net/netmon"
)

func init() {
	netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
		return androidInterfacesOrFallback(net.Interfaces, probeAndroidOutboundIP)
	})
}
