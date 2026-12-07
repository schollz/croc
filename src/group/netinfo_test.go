package group

import (
	"net"
	"slices"
	"testing"
)

// fakeNICs thay danh sách card mạng của máy bằng danh sách giả trong lúc test.
func fakeNICs(t *testing.T, nics ...nicAddr) {
	t.Helper()
	original := localNICAddrs
	localNICAddrs = func() []nicAddr { return nics }
	t.Cleanup(func() { localNICAddrs = original })
}

func nic(name, ip string) nicAddr {
	return nicAddr{name: name, flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast, ip: net.ParseIP(ip).To4()}
}

// Danh sách card giống máy dev ngày 07/12 (lấy bằng net.Interfaces) + WARP.
var devMachineNICs = []nicAddr{
	nic("CloudflareWARP", "172.16.0.2"),
	nic("Local Area Connection* 1", "169.254.157.135"),
	nic("VMware Network Adapter VMnet1", "10.10.10.1"),
	nic("VMware Network Adapter VMnet8", "192.168.222.1"),
	nic("Wi-Fi", "192.168.1.47"),
	{name: "Loopback Pseudo-Interface 1", flags: net.FlagUp | net.FlagLoopback, ip: net.ParseIP("127.0.0.1").To4()},
	nic("vEthernet (WSL (Hyper-V firewall))", "172.24.0.1"),
	{name: "Ethernet", flags: 0, ip: net.ParseIP("192.168.5.20").To4()}, // card đang tắt
}

func TestIsVirtualNIC(t *testing.T) {
	virtual := []string{
		"vEthernet (WSL (Hyper-V firewall))", "VMware Network Adapter VMnet8", "VirtualBox Host-Only Network",
		"Tailscale", "CloudflareWARP", "Loopback Pseudo-Interface 1", "docker0", "br-3f2a9c", "veth12ab",
		"virbr0", "vmnet8", "vboxnet0", "tailscale0", "lo", "wg0", "ztabcdef", "tun0", "utun3", "ZeroTier One Port",
	}
	physical := []string{"Wi-Fi", "Ethernet", "Ethernet 2", "Wi-Fi 2", "eth0", "ens33", "enp0s3", "wlan0", "wlp2s0", "eno1"}
	for _, name := range virtual {
		if !isVirtualNIC(name) {
			t.Errorf("%q phải bị coi là card ảo/VPN", name)
		}
	}
	for _, name := range physical {
		if isVirtualNIC(name) {
			t.Errorf("%q là card thật, không được lọc", name)
		}
	}
}

func TestLanIPsKeepsOnlyPhysicalCards(t *testing.T) {
	fakeNICs(t, devMachineNICs...)
	if got := lanIPs(); !slices.Equal(got, []string{"192.168.1.47"}) {
		t.Fatalf("lanIPs = %v, mong đợi chỉ IP wifi 192.168.1.47", got)
	}
}

// TestRouteIPAvoidsVPN: lỗi phát hiện ở bước A. Relay ở 127.0.0.1, hoặc kết nối
// tới relay đi qua card WARP, thì routeIP phải trả IP wifi, không phải IP VPN.
func TestRouteIPAvoidsVPN(t *testing.T) {
	fakeNICs(t, devMachineNICs...)
	cases := map[string]string{
		"127.0.0.1":     "192.168.1.47", // relay trên chính máy này
		"172.16.0.2":    "192.168.1.47", // kết nối tới relay đi qua card WARP
		"192.168.222.1": "192.168.1.47", // đi qua card VMware
		"192.168.1.47":  "192.168.1.47", // bình thường: giữ nguyên
		"203.0.113.9":   "203.0.113.9",  // không phải card ảo: giữ nguyên
	}
	for local, want := range cases {
		if got := usableRouteIP(local); got != want {
			t.Errorf("IP phía máy mình %s: routeIP = %s, mong đợi %s", local, got, want)
		}
	}

	// Kết nối thật tới 127.0.0.1 cũng phải ra IP wifi (giả).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := routeIP(conn); got != "192.168.1.47" {
		t.Errorf("routeIP(kết nối tới 127.0.0.1) = %s, mong đợi 192.168.1.47", got)
	}

	// Máy không có card thật nào: giữ 127.0.0.1 (chỉ chạy được trên một máy).
	fakeNICs(t, nic("CloudflareWARP", "172.16.0.2"))
	if got := usableRouteIP("127.0.0.1"); got != "127.0.0.1" {
		t.Errorf("không có card thật: routeIP = %s, mong đợi giữ 127.0.0.1", got)
	}
}

func TestMayShareLAN(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
		why  string
	}{
		{"203.0.113.5", "203.0.113.5", true, "cùng IP công cộng (cùng NAT): phải probe"},
		{"203.0.113.5", "198.51.100.7", false, "khác IP công cộng: khác mạng, không cần probe"},
		{"192.168.1.10", "192.168.1.20", true, "relay ở trong LAN nên thấy IP LAN: phải probe"},
		{"192.168.1.10", "10.0.0.5", true, "IP LAN khác dải vẫn có thể nối được qua router: phải probe"},
		{"203.0.113.5", "192.168.1.20", true, "một bên IP LAN: không kết luận được, phải probe"},
		{"100.64.3.4", "100.70.1.1", true, "CGNAT (4G) không phải IP công cộng: phải probe"},
		{"", "203.0.113.5", true, "chưa biết IP: phải probe"},
		{"127.0.0.1", "127.0.0.1", true, "relay trên cùng máy: phải probe"},
		{"192.168.1.85", "192.168.1.194", true, "relay trong LAN (buổi thử 07/12): IP riêng khác nhau, vẫn phải probe"},
		{"2001:db8:1::10", "2001:db8:1::20", true, "IPv6 không có NAT: cùng LAN vẫn khác IP, phải probe"},
		{"2001:db8:1::10", "203.0.113.5", true, "một bên IPv6, một bên IPv4: không so được, phải probe"},
	}
	for _, tc := range cases {
		if got := mayShareLAN(tc.a, tc.b); got != tc.want {
			t.Errorf("%s / %s: %v, mong đợi %v (%s)", tc.a, tc.b, got, tc.want, tc.why)
		}
	}
}
