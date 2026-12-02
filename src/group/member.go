package group

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/schollz/croc/v11/src/message"
)

// tempDirName là thư mục tạm (nằm trong thư mục nhận) chứa file đang nhận.
// Chỉ khi file đúng kích thước và SHA-256 mới được chuyển ra thư mục nhận.
const tempDirName = ".croc-group"

// MemberConfig là các thiết lập của thành viên (`croc group join`).
type MemberConfig struct {
	RelayAddress  string
	RelayPassword string // BÍ MẬT: không in ra màn hình
	Code          string // mã nhóm 4 từ (lấy từ CROC_SECRET)
	OutDir        string // thư mục lưu file nhận được (mặc định ".")
	Name          string // tên hiển thị (mặc định: tên máy)
	Out           io.Writer
}

// MemberResult là kết quả khi nhóm đã hoàn tất.
type MemberResult struct {
	MemberID int
	FilePath string        // file đã nhận ("" nếu chưa nhận được)
	Total    time.Duration // thời gian cả nhóm hoàn tất (do origin báo)
}

// member giữ trạng thái của thành viên trong lúc chạy.
type member struct {
	out      io.Writer
	settings crocSettings
	ctl      *controlConn
	welcome  welcomeMsg
	outDir   string

	mu       sync.Mutex // bảo vệ 2 trường dưới (goroutine nhận file và vòng đọc tin cùng dùng)
	current  *runningAssignment
	received string // đường dẫn file đã nhận đủ

	printMu sync.Mutex // nhiều goroutine cùng in: khóa để các dòng không lẫn vào nhau
}

// runningAssignment là lượt đang nhận (GĐ1: mỗi member nhận tối đa 1 lượt một lúc).
type runningAssignment struct {
	id     int
	cancel context.CancelFunc
}

// RunMember vào nhóm và nhận file tới khi origin báo cả nhóm đã xong.
func RunMember(ctx context.Context, cfg MemberConfig) (*MemberResult, error) {
	code, err := parseGroupCode(cfg.Code)
	if err != nil {
		return nil, err
	}
	out := cfg.Out
	if out == nil {
		out = os.Stdout
	}
	name := cfg.Name
	if name == "" {
		name = hostName()
	}
	outDir := cfg.OutDir
	if outDir == "" {
		outDir = "."
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	mem := &member{
		out:      out,
		settings: crocSettings{relay: cfg.RelayAddress, relayPass: cfg.RelayPassword},
		outDir:   outDir,
	}

	// 1. Tìm origin trên relay và làm PAKE.
	mem.printf("Đang tìm nhóm qua relay %s ...", cfg.RelayAddress)
	joined, err := joinWithRetry(ctx, cfg.RelayAddress, cfg.RelayPassword, code, mem.printf)
	if err != nil {
		return nil, err
	}
	mem.ctl = joined.ctl
	defer mem.ctl.close()
	stopClose := context.AfterFunc(ctx, mem.ctl.close) // Ctrl+C → đóng kênh để vòng đọc thoát
	defer stopClose()

	// 2. Chào origin (group-hello) và chờ group-welcome.
	err = mem.ctl.send(message.TypeGroupHello, helloMsg{
		Name: name, ObservedIP: joined.observedIP, RouteIP: mem.ctl.localIP, LANIPs: lanIPs(),
	})
	if err != nil {
		return nil, err
	}
	if err := mem.readWelcome(); err != nil {
		return nil, err
	}
	mem.printf("Đã vào nhóm: bạn là thành viên #%d. File: %s (%.1f MiB), SHA-256 %s…",
		mem.welcome.MemberID, mem.welcome.FileName, float64(mem.welcome.Size)/(1<<20), mem.welcome.SHA256[:16])
	mem.printf("Đang chờ origin bắt đầu gửi...")

	// 3. Gửi heartbeat đều đặn và xử lý tin của origin tới khi xong.
	loopCtx, stopLoop := context.WithCancel(ctx)
	defer stopLoop()
	go mem.heartbeat(loopCtx)
	result, err := mem.loop(loopCtx)
	mem.cancelCurrent()
	_ = os.Remove(filepath.Join(outDir, tempDirName)) // xóa thư mục tạm nếu đã trống
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return result, err
}

// joinWithRetry thử vào nhóm; chưa thấy origin (có thể origin chưa chạy) thì
// chờ 2 s rồi thử lại, tới khi được hoặc người dùng nhấn Ctrl+C.
func joinWithRetry(ctx context.Context, relay, relayPass string, code groupCode, printf func(string, ...any)) (*joinedControl, error) {
	announced := false
	for {
		joined, err := joinControl(ctx, relay, relayPass, code)
		if err == nil {
			return joined, nil
		}
		if !errors.Is(err, errNoOrigin) {
			return nil, err
		}
		if !announced {
			printf("Chưa thấy origin (có thể origin chưa chạy hoặc sai 2 từ đầu của mã). Vẫn đang thử lại...")
			announced = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (mem *member) readWelcome() error {
	m, err := mem.ctl.receive(30 * time.Second)
	if err != nil {
		return fmt.Errorf("không nhận được group-welcome: %w", err)
	}
	if m.Type != message.TypeGroupWelcome {
		return fmt.Errorf("tin đầu tiên của origin là %s, mong đợi group-welcome", m.Type)
	}
	if err := decode(m, &mem.welcome); err != nil {
		return err
	}
	// Tên file do origin gửi phải là tên file trơn: không được chứa thư mục
	// hay "..", nếu không một origin xấu có thể ghi file ra ngoài thư mục nhận.
	name := mem.welcome.FileName
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\:`) {
		return fmt.Errorf("tên file %q từ origin không hợp lệ", name)
	}
	if len(mem.welcome.SHA256) != 64 {
		return fmt.Errorf("SHA-256 từ origin không hợp lệ")
	}
	return nil
}

// loop đọc tin của origin tới khi nhận group-finished hoặc mất kết nối.
func (mem *member) loop(ctx context.Context) (*MemberResult, error) {
	for {
		m, err := mem.ctl.receive(0)
		if err != nil {
			return nil, fmt.Errorf("mất kết nối với origin: %w", err)
		}
		switch m.Type {
		case message.TypeGroupAssign:
			var a assignMsg
			if err := decode(m, &a); err != nil {
				mem.printf("[?] group-assign hỏng: %v", err)
				continue
			}
			mem.onAssign(ctx, a)
		case message.TypeGroupCancel:
			var c cancelMsg
			if err := decode(m, &c); err == nil {
				mem.cancelAssignment(c.AssignmentID)
			}
		case message.TypeGroupFinished:
			var f finishedMsg
			_ = decode(m, &f)
			total := time.Duration(f.TotalMs) * time.Millisecond
			mem.printf("=== Cả nhóm đã nhận xong sau %.1f s ===", total.Seconds())
			mem.mu.Lock()
			received := mem.received
			mem.mu.Unlock()
			return &MemberResult{MemberID: mem.welcome.MemberID, FilePath: received, Total: total}, nil
		default:
			mem.printf("[?] origin gửi tin %s, bỏ qua", m.Type)
		}
	}
}

func (mem *member) onAssign(ctx context.Context, a assignMsg) {
	if a.Role != roleRecv {
		mem.reportFailed(a.AssignmentID, reasonCrocError, "bản này chưa hỗ trợ gửi tiếp (GĐ2)")
		return
	}
	mem.mu.Lock()
	busy := mem.current != nil
	var assignCtx context.Context
	var cancel context.CancelFunc
	if !busy {
		assignCtx, cancel = context.WithTimeout(ctx, time.Duration(a.DeadlineMs)*time.Millisecond)
		mem.current = &runningAssignment{id: a.AssignmentID, cancel: cancel}
	}
	mem.mu.Unlock()
	if busy {
		mem.reportFailed(a.AssignmentID, reasonCrocError, "đang nhận một lượt khác")
		return
	}
	go mem.receiveAssignment(assignCtx, cancel, a)
}

// receiveAssignment nhận file của một lượt vào thư mục tạm, kiểm tra kích thước
// và SHA-256, rồi mới chuyển vào thư mục nhận và báo group-done.
func (mem *member) receiveAssignment(ctx context.Context, cancel context.CancelFunc, a assignMsg) {
	defer cancel()
	defer mem.clearCurrent(a.AssignmentID)

	senderAddr := ""
	via := "qua relay chung"
	if a.Route == routeLAN {
		senderAddr = a.SenderAddr
		via = "đi thẳng LAN tới " + a.SenderAddr
	}
	mem.printf("[↓] Lượt #%d: nhận từ %s (lần %d, %s)...", a.AssignmentID, a.PeerName, a.Attempt, via)

	tempDir := filepath.Join(mem.outDir, tempDirName, fmt.Sprintf("luot-%d", a.AssignmentID))
	_ = os.RemoveAll(tempDir)
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		mem.reportFailed(a.AssignmentID, reasonIOError, err.Error())
		return
	}
	defer os.RemoveAll(tempDir)

	started := time.Now()
	if err := runReceive(ctx, mem.settings, a.Code, tempDir, senderAddr); err != nil {
		reason := reasonCrocError
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = reasonDeadline
		}
		mem.reportFailed(a.AssignmentID, reason, err.Error())
		return
	}
	duration := time.Since(started)

	got := filepath.Join(tempDir, mem.welcome.FileName)
	if reason, err := verifyFile(got, mem.welcome.Size, mem.welcome.SHA256); reason != "" {
		mem.reportFailed(a.AssignmentID, reason, err.Error())
		return
	}
	dest := filepath.Join(mem.outDir, mem.welcome.FileName)
	_ = os.Remove(dest) // ghi đè file cùng tên của lần thử trước (nếu có)
	if err := os.Rename(got, dest); err != nil {
		mem.reportFailed(a.AssignmentID, reasonIOError, err.Error())
		return
	}
	mem.mu.Lock()
	mem.received = dest
	mem.mu.Unlock()

	err := mem.ctl.send(message.TypeGroupDone, doneMsg{
		AssignmentID: a.AssignmentID, SHA256: mem.welcome.SHA256, Bytes: mem.welcome.Size,
		DurationMs: duration.Milliseconds(), Route: a.Route,
	})
	if err != nil {
		mem.printf("[!] Không báo được cho origin: %v", err)
	}
	speed := float64(mem.welcome.Size) / (1 << 20) / max(duration.Seconds(), 0.001)
	mem.printf("[✓] Đã nhận đủ, SHA-256 khớp (%.1f s, %.1f MiB/s). Lưu tại %s", duration.Seconds(), speed, dest)
}

func (mem *member) reportFailed(assignmentID int, reason, detail string) {
	mem.printf("[✗] Lượt #%d hỏng (%s): %s", assignmentID, reason, detail)
	if err := mem.ctl.send(message.TypeGroupFailed, failedMsg{AssignmentID: assignmentID, Reason: reason, Detail: detail}); err != nil {
		mem.printf("[!] Không báo được cho origin: %v", err)
	}
}

// heartbeat báo origin "còn sống" mỗi 5 s.
func (mem *member) heartbeat(ctx context.Context) {
	ticker := time.NewTicker(heartbeatEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var active []int
			mem.mu.Lock()
			if mem.current != nil {
				active = []int{mem.current.id}
			}
			mem.mu.Unlock()
			if err := mem.ctl.send(message.TypeGroupHeartbeat, heartbeatMsg{Active: active}); err != nil {
				return
			}
		}
	}
}

func (mem *member) cancelAssignment(id int) {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if mem.current != nil && mem.current.id == id {
		mem.printf("Origin hủy lượt #%d.", id)
		mem.current.cancel()
	}
}

func (mem *member) cancelCurrent() {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if mem.current != nil {
		mem.current.cancel()
	}
}

func (mem *member) clearCurrent(id int) {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if mem.current != nil && mem.current.id == id {
		mem.current = nil
	}
}

func (mem *member) printf(format string, args ...any) {
	mem.printMu.Lock()
	defer mem.printMu.Unlock()
	fmt.Fprintf(mem.out, "%s  %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}
