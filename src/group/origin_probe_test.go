package group

import (
	"fmt"
	"slices"
	"testing"
)

// TestProbePlanUsesObservedIP: member mới vào nhóm thì origin quyết định thử
// (probe) tới những máy nào, theo IP mà relay nhìn thấy của từng máy.
func TestProbePlanUsesObservedIP(t *testing.T) {
	cases := []struct {
		name        string
		origin      string   // IP của origin mà relay nhìn thấy
		members     []string // IP của từng member mà relay nhìn thấy; member cuối là máy MỚI vào
		probe, skip []int    // mong đợi (0 = origin)
	}{
		{
			name:   "relay trong LAN như buổi thử 07/12: relay thấy IP riêng khác nhau, vẫn phải probe",
			origin: "192.168.1.47", members: []string{"192.168.1.85", "192.168.1.194"},
			probe: []int{0, 1},
		},
		{
			name:   "relay chạy ngay trên máy origin (origin thấy 127.0.0.1)",
			origin: "127.0.0.1", members: []string{"192.168.1.85", "192.168.1.194"},
			probe: []int{0, 1},
		},
		{
			name:   "relay công cộng, cả nhóm chung một wifi (chung IP công cộng)",
			origin: "203.0.113.5", members: []string{"203.0.113.5", "203.0.113.5"},
			probe: []int{0, 1},
		},
		{
			name:   "relay công cộng, máy mới ở hotspot riêng: khác mạng, không probe",
			origin: "203.0.113.5", members: []string{"203.0.113.5", "198.51.100.7"},
			skip: []int{0, 1},
		},
		{
			name:   "relay công cộng, máy mới chung mạng với origin, khác mạng với #1",
			origin: "203.0.113.5", members: []string{"198.51.100.7", "203.0.113.5"},
			probe: []int{0}, skip: []int{1},
		},
		{
			name:   "relay đi bằng IPv6: cùng LAN nhưng mỗi máy một IPv6, phải probe",
			origin: "2001:db8::1", members: []string{"2001:db8::2", "2001:db8::3"},
			probe: []int{0, 1},
		},
	}
	for _, tc := range cases {
		o := &Origin{originObserved: tc.origin, members: map[int]*memberState{}}
		for i, ip := range tc.members {
			m := &memberState{id: i + 1, name: fmt.Sprintf("may-%d", i+1), online: true, hello: helloMsg{ObservedIP: ip}}
			o.members[m.id] = m
			o.order = append(o.order, m.id)
		}
		newest := o.members[len(tc.members)]
		probe, skip := o.probePlan(newest)
		if !slices.Equal(probe, tc.probe) || !slices.Equal(skip, tc.skip) {
			t.Errorf("%s: probe %v, bỏ qua %v; mong đợi probe %v, bỏ qua %v", tc.name, probe, skip, tc.probe, tc.skip)
		}
	}
}

// TestRelayReason: lý do đi relay in ra màn hình phải đúng với chuyện đã xảy
// ra (không probe vì khác mạng, probe thất bại, hay lần trước đi thẳng hỏng).
func TestRelayReason(t *testing.T) {
	o := &Origin{
		originObserved: "203.0.113.5",
		members: map[int]*memberState{
			1: {id: 1, hello: helloMsg{ObservedIP: "203.0.113.5"}},  // cùng hotspot với origin
			2: {id: 2, hello: helloMsg{ObservedIP: "198.51.100.7"}}, // hotspot khác
		},
		reach:     map[probeLink]string{{from: 1, to: originID}: "192.168.43.10"},
		lanFailed: map[[2]int]bool{},
	}
	cases := []struct {
		source, target int
		route, want    string
	}{
		{originID, 1, routeLAN, ""},
		{originID, 2, routeRelay, "other_network"},
		{1, 2, routeRelay, "other_network"},
		{2, 1, routeRelay, "other_network"},
		{1, originID, routeRelay, "probe"}, // origin không bao giờ nhận; chỉ để thử nhánh probe
	}
	for _, tc := range cases {
		if got := o.relayReason(tc.source, tc.target, tc.route); got != tc.want {
			t.Errorf("%d → %d (%s): %q, mong đợi %q", tc.source, tc.target, tc.route, got, tc.want)
		}
	}
	o.lanFailed[[2]int{originID, 1}] = true
	if got := o.relayReason(originID, 1, routeRelay); got != "lan_failed" {
		t.Errorf("cặp đã hỏng khi đi thẳng: %q, mong đợi lan_failed", got)
	}
}
