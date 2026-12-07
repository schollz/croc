package group

import (
	"fmt"
	"testing"
)

func TestProbeTopologyIsDirectional(t *testing.T) {
	// #2 là máy ảo chế độ NAT: nó nối ra được origin và #1, nhưng #1 không nối vào được #2.
	topo := probeTopology{reach: map[probeLink]string{
		{from: 1, to: originID}: "192.168.1.47",
		{from: 2, to: originID}: "192.168.1.47",
		{from: 2, to: 1}:        "192.168.1.85",
	}}
	cases := []struct {
		source, target int
		want           string
	}{
		{originID, 1, "192.168.1.47"}, // #1 nhận từ origin: nối thẳng
		{1, 2, "192.168.1.85"},        // #2 nhận từ #1: #2 nối ra được #1
		{2, 1, ""},                    // #1 nhận từ #2: #1 không nối vào được → relay
		{originID, 3, ""},             // #3 chưa probe → relay
	}
	for _, tc := range cases {
		if got := topo.directIP(tc.source, tc.target); got != tc.want {
			t.Errorf("%d → %d: %q, mong đợi %q", tc.source, tc.target, got, tc.want)
		}
	}
}

func TestClusters(t *testing.T) {
	reach := map[probeLink]string{
		{from: 1, to: originID}: "10.0.0.1",
		{from: 2, to: 1}:        "10.0.0.2", // nối một chiều cũng tính là cùng cụm
		{from: 4, to: 3}:        "172.20.0.3",
		{from: 3, to: 5}:        "",        // thử mà không được
		{from: 9, to: 3}:        "1.2.3.4", // máy 9 không còn trong nhóm: bỏ qua
	}
	got := fmt.Sprint(clusters([]int{originID, 1, 2, 3, 4, 5}, reach))
	if want := "[[0 1 2] [3 4] [5]]"; got != want {
		t.Fatalf("clusters = %s, mong đợi %s", got, want)
	}
	if clusterLabel(0) != "A" || clusterLabel(2) != "C" {
		t.Error("tên cụm phải là A, B, C...")
	}
}
