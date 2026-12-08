package group

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWatchFirstData(t *testing.T) {
	dir := t.TempDir()
	started := time.Now()
	stop := watchFirstData(dir, started)
	time.Sleep(400 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), []byte("du lieu"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	wait := stop()
	if wait < 350*time.Millisecond || wait > 650*time.Millisecond {
		t.Fatalf("byte đầu tiên tới sau khoảng 400 ms, đo được %v", wait)
	}
	if again := stop(); again != wait {
		t.Fatalf("gọi stop lần 2 phải trả cùng giá trị: %v và %v", wait, again)
	}

	// Không có byte nào: thời gian chờ bằng toàn bộ thời gian theo dõi.
	empty := watchFirstData(t.TempDir(), time.Now())
	time.Sleep(200 * time.Millisecond)
	if wait := empty(); wait < 200*time.Millisecond {
		t.Fatalf("thư mục trống: chờ %v, mong đợi ít nhất 200 ms", wait)
	}
}

func TestDescribeTiming(t *testing.T) {
	const size = 50 << 20
	if got := describeTiming(size, 25*time.Second, 200*time.Millisecond); got != "25.0 s, 2.0 MiB/s" {
		t.Errorf("chờ ngắn thì không ghi phần chờ: %q", got)
	}
	// 1,1 s là thời gian lập kết nối bình thường (phiếu B+C, bài 3): không báo.
	if got := describeTiming(size, 26*time.Second, 1100*time.Millisecond); strings.Contains(got, "chờ") {
		t.Errorf("chờ 1,1 s không được ghi phần chờ: %q", got)
	}
	got := describeTiming(size, 75*time.Second, 50*time.Second)
	if !strings.Contains(got, "chờ 50.0 s") || !strings.Contains(got, "khi đang truyền 2.0 MiB/s") {
		t.Errorf("chờ lâu thì phải ghi phần chờ và tốc độ khi đang truyền: %q", got)
	}
}
