package group

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/tcp"
)

func init() {
	// Local relay của các phiên gửi trong test dùng dải cổng 39000+, không đụng
	// tới 9009–9013 mà test gốc của croc (TestFindOpenPorts) cần trống.
	localRelayFirstPort = 39000
}

// startTestRelay chạy một relay croc (1 cổng điều khiển + 4 cổng dữ liệu)
// trong tiến trình test, trên 127.0.0.1, với giới hạn join giống lệnh
// `croc relay --source-join-limit 600 --room-join-limit 60`.
// Trả về địa chỉ cổng điều khiển, ví dụ "127.0.0.1:53211".
func startTestRelay(t *testing.T, password string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	listeners := make([]net.Listener, 5)
	ports := make([]string, 5)
	for i := range listeners {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[i] = listener
		_, ports[i], _ = net.SplitHostPort(listener.Addr().String())
	}
	banner := strings.Join(ports[1:], ",")
	var wg sync.WaitGroup
	for i, listener := range listeners {
		wg.Go(func() {
			limits := tcp.WithAdmissionLimits(600, 60, time.Minute)
			if i == 0 {
				_ = tcp.RunWithListener(listener, password, tcp.WithCtx(ctx), tcp.WithLogLevel("error"), limits, tcp.WithBanner(banner))
				return
			}
			_ = tcp.RunWithListener(listener, password, tcp.WithCtx(ctx), tcp.WithLogLevel("error"), limits)
		})
	}
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return net.JoinHostPort("127.0.0.1", ports[0])
}

// writeRandomFile tạo file ngẫu nhiên và trả về đường dẫn cùng SHA-256 (hex).
func writeRandomFile(t *testing.T, dir, name string, size int) (string, string) {
	t.Helper()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return path, hex.EncodeToString(sum[:])
}

// mustParseCode tách một mã nhóm cố định dùng trong test.
func mustParseCode(t *testing.T, code string) groupCode {
	t.Helper()
	parsed, err := parseGroupCode(code)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
