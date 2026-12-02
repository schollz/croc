package group

import "net"

// topology là "bản đồ mạng" giữa các máy trong nhóm. Origin dùng nó cho 2 việc:
//
//  1. Lập lịch (mục 7, ưu tiên 1): chọn nguồn CÙNG CỤM LAN với người đang chờ.
//  2. Chọn đường đi của một lượt (D8): nối thẳng tới IP nào của bên gửi.
//
// Mọi quyết định về mạng nằm sau interface này. GĐ2 dùng subnetTopology (đoán
// theo dải IP). GĐ3 sẽ thêm một topology dựa trên kết quả probe thật giữa các
// máy; origin chỉ cần đổi hàm tạo topology, phần lập lịch không phải sửa.
type topology interface {
	// sameCluster: máy a và máy b có cùng cụm LAN (nói chuyện thẳng được) không.
	sameCluster(a, b int) bool
	// directIP: IP của máy source mà máy target nên dùng để nối thẳng.
	// "" nghĩa là không biết, lượt đó phải đi qua relay.
	directIP(source, target int) string
}

// subnetTopology đoán cụm LAN theo dải /24 của IP mà mỗi máy dùng để tới relay
// (routeIP): 192.168.1.12 và 192.168.1.30 cùng cụm, 192.168.1.12 và
// 192.168.5.7 khác cụm. Đây là phương án dự phòng D9 của brief. Đoán sai cũng
// không hỏng gì: lượt đi thẳng không nối được sẽ hỏng rồi tự đi relay (D8).
type subnetTopology struct {
	ips map[int]string // ID máy (0 = origin) → IP
}

func (t subnetTopology) sameCluster(a, b int) bool {
	return sameSubnet24(t.ips[a], t.ips[b])
}

func (t subnetTopology) directIP(source, _ int) string {
	return t.ips[source]
}

// sameSubnet24: hai IPv4 có chung 3 số đầu không.
func sameSubnet24(a, b string) bool {
	ipA, ipB := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if ipA == nil || ipB == nil {
		return false
	}
	return ipA[0] == ipB[0] && ipA[1] == ipB[1] && ipA[2] == ipB[2]
}
