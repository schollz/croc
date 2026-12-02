package group

import (
	"net"
	"os"

	"github.com/schollz/croc/v11/src/utils"
)

// hostName trả về tên máy (để hiển thị cho người dùng dễ nhận ra ai là ai).
func hostName() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "khong-ro-ten"
	}
	return name
}

// lanIPs liệt kê các IPv4 dải private của máy này (10.x, 172.16–31.x,
// 192.168.x). Bỏ loopback (127.x) và 169.254.x.x (địa chỉ Windows tự đặt khi
// card mạng không lấy được IP). Gửi trong group-hello; GĐ3 dùng để probe.
func lanIPs() []string {
	ips, _ := utils.GetLocalIPs()
	var result []string
	for _, text := range ips {
		ip := net.ParseIP(text)
		if ip == nil || ip.To4() == nil || !ip.IsPrivate() {
			continue
		}
		result = append(result, text)
	}
	return result
}

// routeIP trả về IP mà máy này dùng để nói chuyện với relay: chính là địa
// chỉ phía MÌNH của kết nối tới relay. Card mạng "đi được tới relay" gần như
// chắc chắn là card wifi/LAN thật, không phải card ảo (xem PHASE0.md, phần E).
//
// Nếu kết nối là 127.x (relay chạy trên chính máy này và CROC_RELAY đặt là
// 127.0.0.1 hoặc localhost) thì IP đó vô dụng với máy khác; khi đó lấy IP của
// card mạng mặc định.
func routeIP(conn net.Conn) string {
	if conn == nil {
		return ""
	}
	ip := hostOf(conn.LocalAddr().String())
	if parsed := net.ParseIP(ip); parsed != nil && parsed.IsLoopback() {
		if outward := utils.LocalIP(); outward != "" {
			return outward
		}
		// Máy không có mạng ra ngoài: giữ 127.x (chỉ dùng được khi mọi thứ chạy trên một máy).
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
