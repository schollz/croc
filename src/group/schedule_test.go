package group

import (
	"slices"
	"testing"
	"time"
)

// Thời điểm cố định để test không phụ thuộc đồng hồ.
var t0 = time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)

func origin() sourceInfo { return sourceInfo{id: originID, readyAt: t0, online: true} }

func memberSource(id int, readyAfter time.Duration) sourceInfo {
	return sourceInfo{id: id, readyAt: t0.Add(readyAfter), online: true}
}

func waitingIDs(ids ...int) []targetInfo {
	var out []targetInfo
	for _, id := range ids {
		out = append(out, targetInfo{id: id, lastFailed: noSource})
	}
	return out
}

// clusters tạo hàm sameCluster từ bảng ID → tên cụm.
func clusters(of map[int]string) func(a, b int) bool {
	return func(a, b int) bool { return of[a] != "" && of[a] == of[b] }
}

func TestPlanTransfers(t *testing.T) {
	cases := []struct {
		name string
		in   planInput
		want []plannedTransfer
	}{
		{
			name: "seq: origin rảnh thì gửi cho người chờ đầu tiên",
			in:   planInput{mode: modeSeq, waiting: waitingIDs(3, 1, 2), sources: []sourceInfo{origin()}},
			want: []plannedTransfer{{0, 3}},
		},
		{
			name: "seq: origin đang gửi thì chờ, kể cả khi có member làm nguồn được",
			in: planInput{mode: modeSeq, waiting: waitingIDs(2),
				sources: []sourceInfo{{id: originID, active: 1, online: true}, memberSource(1, time.Second)}},
			want: nil,
		},
		{
			name: "par: origin gửi cho tất cả cùng lúc",
			in:   planInput{mode: modePar, waiting: waitingIDs(1, 2, 3), sources: []sourceInfo{origin()}},
			want: []plannedTransfer{{0, 1}, {0, 2}, {0, 3}},
		},
		{
			name: "p2p, 1 nguồn nhiều người chờ, slots 1: chỉ 1 lượt",
			in:   planInput{mode: modeP2P, slots: 1, waiting: waitingIDs(1, 2, 3), sources: []sourceInfo{origin()}},
			want: []plannedTransfer{{0, 1}},
		},
		{
			name: "p2p, slots 2: một nguồn gửi 2 lượt cùng lúc",
			in:   planInput{mode: modeP2P, slots: 2, waiting: waitingIDs(1, 2, 3), sources: []sourceInfo{origin()}},
			want: []plannedTransfer{{0, 1}, {0, 2}},
		},
		{
			name: "p2p: ưu tiên member hơn origin (để origin dành băng thông)",
			in: planInput{mode: modeP2P, slots: 1, waiting: waitingIDs(2),
				sources: []sourceInfo{origin(), memberSource(1, time.Second)}},
			want: []plannedTransfer{{1, 2}},
		},
		{
			name: "p2p: nhiều nguồn rảnh chia đều, nguồn sớm nhất trước, origin sau cùng",
			in: planInput{mode: modeP2P, slots: 1, waiting: waitingIDs(4, 5, 6),
				sources: []sourceInfo{origin(), memberSource(2, 2*time.Second), memberSource(1, time.Second)}},
			want: []plannedTransfer{{1, 4}, {2, 5}, {0, 6}},
		},
		{
			name: "p2p, cùng cụm: chọn nguồn cùng cụm dù là origin",
			in: planInput{mode: modeP2P, slots: 1, waiting: waitingIDs(3),
				sources:     []sourceInfo{origin(), memberSource(1, time.Second)},
				sameCluster: clusters(map[int]string{0: "A", 1: "B", 3: "A"})},
			want: []plannedTransfer{{0, 3}},
		},
		{
			name: "p2p, cùng cụm: mỗi người chờ lấy nguồn ở cụm của mình",
			in: planInput{mode: modeP2P, slots: 1, waiting: waitingIDs(5, 6),
				sources:     []sourceInfo{origin(), memberSource(1, time.Second), memberSource(2, 2*time.Second)},
				sameCluster: clusters(map[int]string{0: "A", 1: "A", 2: "B", 5: "B", 6: "A"})},
			want: []plannedTransfer{{2, 5}, {1, 6}},
		},
		{
			name: "p2p: nguồn bị cấm không bao giờ được chọn",
			in: planInput{mode: modeP2P, slots: 1, waiting: waitingIDs(2),
				sources: []sourceInfo{origin(), {id: 1, readyAt: t0, online: true, banned: true}}},
			want: []plannedTransfer{{0, 2}},
		},
		{
			name: "p2p: nguồn đã rớt mạng không được chọn",
			in: planInput{mode: modeP2P, slots: 1, waiting: waitingIDs(2),
				sources: []sourceInfo{{id: originID, active: 1, online: true}, {id: 1, readyAt: t0, online: false}}},
			want: nil,
		},
		{
			name: "p2p: tránh nguồn vừa thất bại với người chờ",
			in: planInput{mode: modeP2P, slots: 1, waiting: []targetInfo{{id: 2, lastFailed: 1}},
				sources: []sourceInfo{origin(), memberSource(1, time.Second)}},
			want: []plannedTransfer{{0, 2}},
		},
		{
			name: "p2p: nguồn vừa thất bại là nguồn duy nhất thì vẫn dùng",
			in: planInput{mode: modeP2P, slots: 1, waiting: []targetInfo{{id: 2, lastFailed: originID}},
				sources: []sourceInfo{origin()}},
			want: []plannedTransfer{{0, 2}},
		},
		{
			name: "p2p: tránh nguồn vừa thất bại kể cả khi nguồn khác đang bận (chờ nguồn khác)",
			in: planInput{mode: modeP2P, slots: 1, waiting: []targetInfo{{id: 2, lastFailed: 1}},
				sources: []sourceInfo{{id: originID, active: 1, online: true}, memberSource(1, time.Second)}},
			want: nil,
		},
		{
			name: "p2p, slots 2: chọn nguồn đang gửi ít hơn",
			in: planInput{mode: modeP2P, slots: 2, waiting: waitingIDs(5),
				sources: []sourceInfo{{id: 1, active: 1, readyAt: t0, online: true}, {id: 2, active: 0, readyAt: t0.Add(time.Hour), online: true}}},
			want: []plannedTransfer{{2, 5}},
		},
		{
			name: "chế độ lạ: không làm gì",
			in:   planInput{mode: "abc", waiting: waitingIDs(1), sources: []sourceInfo{origin()}},
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := planTransfers(tc.in)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("planTransfers = %v, mong đợi %v", got, tc.want)
			}
		})
	}
}

func TestPlanTransfersDoesNotChangeInput(t *testing.T) {
	sources := []sourceInfo{origin()}
	planTransfers(planInput{mode: modePar, waiting: waitingIDs(1, 2), sources: sources})
	if sources[0].active != 0 {
		t.Fatal("planTransfers sửa vào danh sách nguồn của người gọi")
	}
}

func TestTransferDeadline(t *testing.T) {
	const mib = 1 << 20
	cases := []struct {
		name        string
		throttle    int64
		concurrency int
		want        time.Duration
	}{
		{"không giới hạn, 1 lượt: 30 + 100 + 60", 0, 1, 190 * time.Second},
		{"giới hạn 512k: 100 MiB mất 200 s", 512 << 10, 1, 290 * time.Second},
		{"giới hạn lớn hơn 1 MiB/s vẫn tính 1 MiB/s", 10 * mib, 1, 190 * time.Second},
		{"4 lượt song song chia băng thông: 100 MiB mất 400 s", 0, 4, 490 * time.Second},
	}
	for _, tc := range cases {
		if got := transferDeadline(100*mib, tc.throttle, tc.concurrency); got != tc.want {
			t.Errorf("%s: %v, mong đợi %v", tc.name, got, tc.want)
		}
	}
}

func TestSubnetTopology(t *testing.T) {
	topo := subnetTopology{ips: map[int]string{0: "192.168.1.5", 1: "192.168.1.30", 2: "192.168.5.7", 3: ""}}
	if !topo.sameCluster(0, 1) {
		t.Error("192.168.1.5 và 192.168.1.30 phải cùng cụm")
	}
	if topo.sameCluster(0, 2) || topo.sameCluster(0, 3) || topo.sameCluster(3, 3) {
		t.Error("khác dải /24 hoặc không biết IP thì không cùng cụm")
	}
	if topo.directIP(2, 0) != "192.168.5.7" || topo.directIP(9, 0) != "" {
		t.Error("directIP sai")
	}
}
