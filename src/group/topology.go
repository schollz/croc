package group

import "sort"

// topology là "bản đồ mạng" giữa các máy trong nhóm. Origin dùng nó cho 2 việc:
//
//  1. Lập lịch (mục 7, ưu tiên 1): chọn nguồn mà người nhận nối thẳng được.
//  2. Chọn đường đi của một lượt (D8): bên nhận nối thẳng tới IP nào của bên gửi.
//
// Mọi quyết định về mạng nằm sau interface này, phần lập lịch không phải biết
// probe hay IP là gì.
type topology interface {
	// directIP: IP của máy source mà máy target nối thẳng tới được.
	// "" nghĩa là không nối thẳng được (hoặc chưa biết): lượt đó đi qua relay.
	directIP(source, target int) string
}

// probeLink là một cặp (máy thử, máy được thử).
type probeLink struct{ from, to int }

// probeTopology: bản đồ mạng từ kết quả probe THẬT (GĐ3). reach[{X, Y}] là IP
// của Y mà X đã nối tới được và Y trả lời đúng memberID. Không có trong map
// nghĩa là X không tới được Y, hoặc chưa probe (ví dụ hai máy khác IP công
// cộng nên không cần probe).
//
// Chú ý: kết quả có HƯỚNG. Ví dụ máy ảo chế độ NAT nối ra được máy trong LAN,
// nhưng máy trong LAN không nối vào được máy ảo đó. Bên NHẬN là bên nối tới
// local relay của bên GỬI, nên lượt source → target dùng reach[{target, source}].
type probeTopology struct {
	reach map[probeLink]string
}

func (t probeTopology) directIP(source, target int) string {
	return t.reach[probeLink{from: target, to: source}]
}

// clusters chia các máy thành cụm LAN: hai máy cùng cụm nếu ít nhất một bên
// nối thẳng được tới bên kia (và cứ thế lan ra). Kết quả để HIỂN THỊ và ghi
// log; lập lịch thì dùng directIP (có hướng). Cụm chứa origin đứng đầu; trong
// mỗi cụm các ID xếp tăng dần.
func clusters(ids []int, reach map[probeLink]string) [][]int {
	parent := map[int]int{}
	for _, id := range ids {
		parent[id] = id
	}
	var find func(int) int
	find = func(x int) int {
		if parent[x] != x {
			parent[x] = find(parent[x])
		}
		return parent[x]
	}
	for link, ip := range reach {
		_, okFrom := parent[link.from]
		_, okTo := parent[link.to]
		if ip != "" && okFrom && okTo {
			parent[find(link.from)] = find(link.to)
		}
	}
	groups := map[int][]int{}
	for _, id := range ids {
		root := find(id)
		groups[root] = append(groups[root], id)
	}
	var result [][]int
	for _, group := range groups {
		sort.Ints(group)
		result = append(result, group)
	}
	sort.Slice(result, func(i, j int) bool { return result[i][0] < result[j][0] })
	return result
}

// clusterLabel: tên cụm thứ i: A, B, C...
func clusterLabel(i int) string {
	if i < 26 {
		return string(rune('A' + i))
	}
	return "Z+"
}
