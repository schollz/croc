package group

// netinfo.go: thông tin mạng của máy này: tên máy, các IP của card mạng THẬT,
// IP dùng để tới relay, và cách đoán sơ bộ hai máy có thể cùng LAN không.

import (
	"net"
	"os"
	"strings"
)

// hostName trả về tên máy (để hiển thị cho người dùng dễ nhận ra ai là ai).
func hostName() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "khong-ro-ten"
	}
	return name
}

// nicAddr là một địa chỉ IPv4 gắn trên một card mạng của máy này.
type nicAddr struct {
	name  string // tên card, ví dụ "Wi-Fi", "vEthernet (WSL)", "ens33"
	flags net.Flags
	ip    net.IP
}

// localNICAddrs liệt kê mọi IPv4 trên mọi card mạng. Là biến để test thay được.
var localNICAddrs = func() []nicAddr {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var result []nicAddr
	for _, nic := range interfaces {
		addrs, err := nic.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.To4() != nil {
				result = append(result, nicAddr{name: nic.Name, flags: nic.Flags, ip: ipNet.IP.To4()})
			}
		}
	}
	return result
}

// Tên (hoặc phần tên) của card mạng ẢO thường gặp. Card ảo có IP riêng của nó
// (ví dụ WSL 172.24.0.1, VMware 192.168.222.1, VirtualBox 192.168.56.1), máy
// khác trong LAN không tới được, và hai laptop khác nhau có thể có CÙNG IP ảo.
// Card VPN (Cloudflare WARP, Tailscale...) cũng bỏ: đó không phải đường LAN.
var virtualNICWords = []string{
	"vethernet", "hyper-v", "wsl", // Windows: WSL, Hyper-V
	"vmware", "vmnet", // VMware (VMnet1, VMnet8 trên máy chủ)
	"virtualbox", "vbox", "host-only", // VirtualBox
	"docker", "br-", "veth", "virbr", "cni", "flannel", "lxc", "lxd", // Docker, máy ảo Linux
	"tailscale", "zerotier", "hamachi", "radmin", "wireguard", "nordlynx", // VPN
	"warp", "openvpn", "tap-", "tun", "utun", "vpn",
	"loopback", "pseudo", "npcap", "bluetooth",
}

// isVirtualNIC: card có tên này có phải card ảo/VPN không (không phân biệt hoa thường).
func isVirtualNIC(name string) bool {
	lower := strings.ToLower(name)
	if lower == "lo" || strings.HasPrefix(lower, "lo:") || strings.HasPrefix(lower, "wg") || strings.HasPrefix(lower, "zt") {
		return true
	}
	for _, word := range virtualNICWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// usableLANIP: địa chỉ này có thể dùng để máy khác trong LAN nối tới không:
// card đang bật, không phải card ảo/VPN, không phải 127.x hay 169.254.x.x
// (địa chỉ Windows tự đặt khi card không lấy được IP).
func usableLANIP(a nicAddr) bool {
	return a.flags&net.FlagUp != 0 && a.flags&net.FlagLoopback == 0 &&
		!isVirtualNIC(a.name) && !a.ip.IsLoopback() && !a.ip.IsLinkLocalUnicast() &&
		!a.ip.IsMulticast() && !a.ip.IsUnspecified()
}

// lanIPs liệt kê IPv4 của các card mạng THẬT (wifi, dây LAN) của máy này.
// Gửi trong group-hello; các máy khác probe tới những IP này (probe.go).
func lanIPs() []string {
	var result []string
	for _, a := range localNICAddrs() {
		if usableLANIP(a) {
			result = append(result, a.ip.String())
		}
	}
	return result
}

// isVirtualIP: ip có thuộc một card ảo/VPN của máy này không.
func isVirtualIP(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, a := range localNICAddrs() {
		if a.ip.Equal(parsed) {
			return isVirtualNIC(a.name)
		}
	}
	return false
}

// routeIP trả về IP mà máy này dùng để nói chuyện với relay: chính là địa
// chỉ phía MÌNH của kết nối tới relay. Dùng để hiển thị, và là một trong các
// IP để máy khác probe tới.
//
// Hai trường hợp IP đó vô dụng với máy khác, khi đó lấy IP card thật đầu tiên:
//   - 127.x: relay chạy trên chính máy này và CROC_RELAY là 127.0.0.1/localhost.
//   - IP của card ảo/VPN: ví dụ relay ở Internet mà máy đang bật Cloudflare
//     WARP, kết nối tới relay đi qua card WARP (172.16.0.2).
//
// (Bản GĐ1–2 hỏi "đường ra mặc định" của máy, nên khi bật WARP thì lấy nhầm
// 172.16.0.2. Lỗi này phát hiện ở bước A ngày 07/12.)
func routeIP(conn net.Conn) string {
	if conn == nil {
		return ""
	}
	return usableRouteIP(hostOf(conn.LocalAddr().String()))
}

// usableRouteIP: phần quyết định của routeIP, tách riêng để test.
func usableRouteIP(ip string) string {
	if parsed := net.ParseIP(ip); parsed != nil && (parsed.IsLoopback() || isVirtualIP(ip)) {
		if ips := lanIPs(); len(ips) > 0 {
			return ips[0]
		}
		// Máy không có card mạng thật: giữ nguyên (chỉ dùng được khi mọi thứ chạy trên một máy).
	}
	return ip
}

// hostOf bỏ phần cổng: "192.168.1.5:9009" → "192.168.1.5".
func hostOf(address string) string {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return address
	}
	return host
}

// cgnat là dải 100.64.0.0/10: nhà mạng (4G) và Tailscale dùng, không phải IP công cộng.
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// isPublicIP: IP công cộng trên Internet (không phải private, 127.x, 169.254.x.x, CGNAT).
func isPublicIP(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !cgnat.Contains(ip)
}

// mayShareLAN: hai máy có THỂ cùng LAN không, đoán theo IP mà relay nhìn thấy
// (observed IP, F8). Đây chỉ là bước gom sơ bộ trước khi probe:
//   - Cả hai là IPv4 công cộng và KHÁC nhau → hai máy ra Internet qua hai NAT
//     khác nhau (hai mạng khác nhau) → không cần probe, coi là khác cụm.
//   - Còn lại → phải probe mới biết. Cùng IP công cộng (cùng NAT) vẫn có thể
//     bị chặn (client isolation). Relay ở trong LAN thì relay thấy IP LAN
//     riêng của từng máy (ví dụ 192.168.1.85 và 192.168.1.194): khác nhau
//     nhưng không phải IP công cộng. IPv6 không có NAT: mỗi máy trong CÙNG một
//     LAN có IPv6 công cộng riêng, nên khác IPv6 không có nghĩa là khác mạng.
func mayShareLAN(observedA, observedB string) bool {
	a, b := net.ParseIP(observedA), net.ParseIP(observedB)
	if a.To4() == nil || b.To4() == nil {
		return true // chưa biết, hoặc IPv6
	}
	if isPublicIP(a) && isPublicIP(b) {
		return a.Equal(b)
	}
	return true
}
