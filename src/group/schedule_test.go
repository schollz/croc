package group

import (
	"slices"
	"testing"
	"time"
)

func TestPickTargets(t *testing.T) {
	cases := []struct {
		name    string
		mode    string
		waiting []int
		active  int
		want    []int
	}{
		{"seq: rảnh thì gửi người đầu tiên", modeSeq, []int{3, 1, 2}, 0, []int{3}},
		{"seq: đang gửi thì chờ", modeSeq, []int{3, 1, 2}, 1, nil},
		{"par: gửi tất cả", modePar, []int{1, 2, 3}, 0, []int{1, 2, 3}},
		{"par: vẫn gửi thêm khi đang bận", modePar, []int{4}, 3, []int{4}},
		{"không ai chờ", modePar, nil, 0, nil},
		{"chế độ lạ", "abc", []int{1}, 0, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pickTargets(tc.mode, tc.waiting, tc.active)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("pickTargets = %v, mong đợi %v", got, tc.want)
			}
		})
	}
	// par phải trả bản sao: sửa kết quả không được làm hỏng danh sách gốc.
	waiting := []int{1, 2}
	got := pickTargets(modePar, waiting, 0)
	got[0] = 99
	if waiting[0] != 1 {
		t.Fatal("pickTargets sửa vào danh sách waiting của người gọi")
	}
}

func TestTransferDeadline(t *testing.T) {
	const mib = 1 << 20
	if got := transferDeadline(100*mib, 0); got != 190*time.Second {
		t.Fatalf("100 MiB không giới hạn: %v, mong đợi 190s", got)
	}
	// Giới hạn 512 KiB/s: 100 MiB mất 200 s → 30 + 200 + 60.
	if got := transferDeadline(100*mib, 512*1024); got != 290*time.Second {
		t.Fatalf("100 MiB giới hạn 512k: %v, mong đợi 290s", got)
	}
	// Giới hạn lớn hơn 1 MiB/s thì vẫn tính theo 1 MiB/s.
	if got := transferDeadline(100*mib, 10*mib); got != 190*time.Second {
		t.Fatalf("100 MiB giới hạn 10M: %v, mong đợi 190s", got)
	}
}

func TestParseRate(t *testing.T) {
	good := map[string]int64{"": 0, "1000": 1000, "500k": 512000, "2M": 2 << 20, "1g": 1 << 30}
	for input, want := range good {
		got, err := parseRate(input)
		if err != nil || got != want {
			t.Errorf("parseRate(%q) = %d, %v; mong đợi %d", input, got, err, want)
		}
	}
	for _, bad := range []string{"k", "0", "-5k", "1.5M", "abc", "10x"} {
		if _, err := parseRate(bad); err == nil {
			t.Errorf("parseRate(%q) lẽ ra phải lỗi", bad)
		}
	}
}
