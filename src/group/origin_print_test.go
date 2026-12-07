package group

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/models"
)

// testHeader in phần đầu màn hình của origin với cấu hình cfg.
func testHeader(cfg OriginConfig) string {
	var buf bytes.Buffer
	o := &Origin{
		cfg: cfg, out: &buf, code: "acorn-acre-ahead-alien",
		fileName: "phim.bin", size: 50 << 20, sha: strings.Repeat("ab", 32),
	}
	o.printHeader()
	return buf.String()
}

func TestPrintHeaderShowsPowerShellAndBash(t *testing.T) {
	screen := testHeader(OriginConfig{
		RelayAddress: "192.168.1.10:9009", RelayPassword: "mat-khau-relay-rieng",
		ExeName: "croc-nvl.exe", Mode: modeP2P, Slots: 1,
	})
	for _, want := range []string{
		`$env:CROC_RELAY = "192.168.1.10:9009"`,
		`$env:CROC_SECRET = "acorn-acre-ahead-alien"`,
		`.\croc-nvl.exe group join`,
		`export CROC_RELAY="192.168.1.10:9009"`,
		`export CROC_SECRET="acorn-acre-ahead-alien"`,
		`./croc-nvl group join`,
		"CROC_PASS",
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("thiếu %q trong:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "mat-khau-relay-rieng") {
		t.Errorf("lộ mật khẩu relay:\n%s", screen)
	}
	// thu-1-may.ps1 đọc mã nhóm từ dòng PowerShell đầu tiên có `CROC_SECRET = "`;
	// dòng bash không có dấu cách quanh "=" nên không lẫn vào.
	if n := strings.Count(screen, `CROC_SECRET = "`); n != 1 {
		t.Errorf("có %d dòng dạng PowerShell chứa mã nhóm, mong đợi 1", n)
	}
}

func TestPrintHeaderDefaultRelayHasNoRelayLine(t *testing.T) {
	screen := testHeader(OriginConfig{
		RelayAddress: models.DEFAULT_RELAY, RelayPassword: models.DEFAULT_PASSPHRASE,
		ExeName: "croc", Mode: modeSeq,
	})
	if strings.Contains(screen, "CROC_RELAY") || strings.Contains(screen, "CROC_PASS") {
		t.Errorf("relay mặc định thì không cần đặt CROC_RELAY/CROC_PASS:\n%s", screen)
	}
	if !strings.Contains(screen, "./croc group join") {
		t.Errorf("thiếu lệnh bash:\n%s", screen)
	}
}

func TestPrintHeaderExplainsThrottleScope(t *testing.T) {
	for _, tc := range []struct {
		mode, scope, want, notWant string
	}{
		{modeP2P, throttleAll, "origin VÀ mọi thành viên khi gửi tiếp", "CHỈ cho origin"},
		{modeP2P, throttleOriginOnly, "CHỈ cho origin", "VÀ mọi thành viên"},
		{modeSeq, throttleAll, "chỉ origin gửi", "VÀ mọi thành viên"},
	} {
		screen := testHeader(OriginConfig{
			RelayAddress: "10.0.0.1:9009", ExeName: "croc", Mode: tc.mode, Slots: 1,
			ThrottleUpload: "2M", ThrottleScope: tc.scope,
		})
		if !strings.Contains(screen, tc.want) || strings.Contains(screen, tc.notWant) {
			t.Errorf("%s/%s: mong đợi %q, không có %q:\n%s", tc.mode, tc.scope, tc.want, tc.notWant, screen)
		}
	}
	if screen := testHeader(OriginConfig{RelayAddress: "10.0.0.1:9009", Mode: modeP2P}); strings.Contains(screen, "Giới hạn gửi") {
		t.Errorf("không có --throttleUpload thì không in dòng giới hạn:\n%s", screen)
	}
}

func TestMemberThrottleFollowsScope(t *testing.T) {
	for scope, want := range map[string]string{throttleAll: "2M", throttleOriginOnly: ""} {
		o := &Origin{cfg: OriginConfig{ThrottleUpload: "2M", ThrottleScope: scope}}
		if got := o.memberThrottle(); got != want {
			t.Errorf("scope %s: member nhận giới hạn %q, mong đợi %q", scope, got, want)
		}
	}
	o := &Origin{cfg: OriginConfig{ThrottleUpload: "512k", ThrottleScope: throttleOriginOnly}}
	o.limiter, _ = newLimiter("512k")
	if o.sourceRate(originID) != 512<<10 || o.sourceRate(3) != 0 {
		t.Errorf("scope origin: deadline của origin phải tính theo 512k, của member theo không giới hạn")
	}
}

func TestNewOriginRejectsBadThrottleScope(t *testing.T) {
	_, err := NewOrigin(OriginConfig{Mode: modeP2P, ThrottleScope: "moi-nguoi", FilePath: "khong-can.bin"})
	if err == nil || !strings.Contains(err.Error(), "--throttle-scope") {
		t.Fatalf("mong đợi lỗi --throttle-scope không hợp lệ, được %v", err)
	}
}

func TestUniqueName(t *testing.T) {
	o := &Origin{members: map[int]*memberState{}}
	add := func(name string) (string, *memberState) {
		unique, clash := o.uniqueName(name)
		id := len(o.order) + 1
		o.members[id] = &memberState{id: id, name: unique}
		o.order = append(o.order, id)
		return unique, clash
	}
	for _, tc := range []struct {
		name, want string
		clashID    int // 0 = không trùng
	}{
		{"may-vm1", "may-vm1", 0},
		{"may-vm2", "may-vm2", 0},
		{"may-vm1", "may-vm1-2", 1},
		{"may-vm1", "may-vm1-3", 1},
		{"may-vm1-2", "may-vm1-2-2", 3}, // tên tự đặt trùng đúng tên đã thêm hậu tố
	} {
		got, clash := add(tc.name)
		clashID := 0
		if clash != nil {
			clashID = clash.id
		}
		if got != tc.want || clashID != tc.clashID {
			t.Errorf("%q: được %q (trùng #%d), mong đợi %q (trùng #%d)", tc.name, got, clashID, tc.want, tc.clashID)
		}
	}
}

func TestPrintSummaryShowsFailedSends(t *testing.T) {
	var buf bytes.Buffer
	o := &Origin{cfg: OriginConfig{Mode: modeP2P}, out: &buf, size: 10 << 20}
	o.printSummary(&OriginResult{
		Total: 30 * time.Second, OriginSent: 2, OriginFailed: 1, MemberSent: 1, MaxConcurrent: 1,
		Members: []MemberSummary{
			{ID: 1, Name: "may-b", Status: statusDone, From: "origin", Route: routeLAN, Attempts: 1, SendFailed: 1, Banned: true},
			{ID: 2, Name: "may-c", Status: statusDone, From: "origin", Route: routeLAN, Attempts: 2, Sent: 1},
			{ID: 3, Name: "may-r", Status: statusDone, From: "#2 may-c", Route: routeLAN, Attempts: 1},
		},
	})
	screen := buf.String()
	for _, want := range []string{
		"Gửi tiếp hỏng",
		"done (bị cấm gửi)",
		"Origin gửi xong 2 lượt (20.0 MiB), hỏng 1 lượt",
		"Thành viên gửi tiếp xong 1 lượt (10.0 MiB), hỏng 1 lượt",
		"Lượt hỏng:",
		"Nguồn bị cấm vì gửi file sai: #1 may-b",
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("thiếu %q trong:\n%s", want, screen)
		}
	}
}
