package group

import (
	"context"
	"encoding/hex"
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

// tempDirName là thư mục tạm (nằm trong thư mục nhận) của croc group:
//   - luot-N: file đang nhận ở lượt N. Chỉ khi đúng kích thước và SHA-256 mới
//     được chuyển ra thư mục nhận.
//   - demo-sai: bản sao bị sửa 1 byte (chỉ khi chạy --corrupt-forward).
//
// Cả thư mục bị xóa khi member kết thúc.
const tempDirName = ".croc-group"

// MemberConfig là các thiết lập của thành viên (`croc group join`).
type MemberConfig struct {
	RelayAddress  string
	RelayPassword string // BÍ MẬT: không in ra màn hình
	Code          string // mã nhóm 4 từ (lấy từ CROC_SECRET)
	OutDir        string // thư mục lưu file nhận được (mặc định ".")
	Name          string // tên hiển thị (mặc định: tên máy)
	Out           io.Writer
	// CorruptForward: CHỈ ĐỂ DEMO. Khi gửi tiếp cho người khác, gửi một bản sao
	// đã bị sửa 1 byte, để thấy bên nhận phát hiện sai SHA-256 và origin cấm
	// máy này làm nguồn (mục 10 của brief). File của chính máy này vẫn đúng.
	CorruptForward bool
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
	name     string // tên trong nhóm
	settings crocSettings
	ctl      *controlConn
	welcome  welcomeMsg
	outDir   string
	corrupt  bool
	probe    *probeListener // cổng probe của máy này (nil nếu không mở được)
	probeKey []byte         // BÍ MẬT: khóa probe nhận từ origin

	// mu bảo vệ các trường bên dưới: vòng đọc tin, goroutine nhận và các
	// goroutine gửi tiếp cùng dùng chúng.
	mu        sync.Mutex
	receiving *runningAssignment         // lượt đang nhận (tối đa 1)
	sending   map[int]context.CancelFunc // các lượt đang gửi tiếp: ID → hàm hủy
	received  string                     // đường dẫn file đã nhận đủ và đúng
	tampered  string                     // bản sao bị sửa (demo), tạo một lần

	printMu sync.Mutex // nhiều goroutine cùng in: khóa để các dòng không lẫn vào nhau
}

// runningAssignment là lượt đang nhận.
type runningAssignment struct {
	id     int
	cancel context.CancelFunc
}

// RunMember vào nhóm, nhận file, gửi tiếp khi được giao, tới khi origin báo
// cả nhóm đã xong.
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
		corrupt:  cfg.CorruptForward,
		sending:  map[int]context.CancelFunc{},
	}
	defer os.RemoveAll(filepath.Join(outDir, tempDirName))
	if mem.corrupt {
		mem.printf("[DEMO] Máy này sẽ CỐ Ý SỬA 1 BYTE khi gửi tiếp cho người khác (--corrupt-forward).")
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

	// 2. Mở cổng probe, chào origin (group-hello) và chờ group-welcome.
	mem.probe, err = startProbeListener()
	if err != nil {
		mem.printf("[!] Không mở được cổng probe (%v): máy khác sẽ không nối thẳng tới máy này được.", err)
	}
	defer mem.probe.close()
	err = mem.ctl.send(message.TypeGroupHello, helloMsg{
		Name: name, ObservedIP: mem.ctl.observedIP, RouteIP: mem.ctl.localIP, LANIPs: lanIPs(),
		ProbePort: mem.probe.port(),
	})
	if err != nil {
		return nil, err
	}
	if err := mem.readWelcome(); err != nil {
		return nil, err
	}
	mem.name = name
	mem.printf("Đã vào nhóm: bạn là thành viên #%d. File: %s (%.1f MiB), SHA-256 %s…",
		mem.welcome.MemberID, mem.welcome.FileName, float64(mem.welcome.Size)/(1<<20), mem.welcome.SHA256[:16])
	if given := mem.welcome.Name; given != "" && given != name {
		mem.printf("[!] Tên %q đã có máy khác trong nhóm dùng; origin gọi máy này là %q.", name, given)
		mem.name = given
	}
	mem.printf("IP card mạng thật: %s; cổng probe %d.", strings.Join(lanIPs(), ", "), mem.probe.port())
	if mem.welcome.Throttle != "" && mem.welcome.Mode == modeP2P {
		mem.printf("Origin đặt giới hạn %s/s cho máy này khi gửi tiếp cho người khác.", mem.welcome.Throttle)
	}
	mem.printf("Đang chờ origin bắt đầu gửi...")

	// 3. Gửi heartbeat đều đặn và xử lý tin của origin tới khi xong.
	loopCtx, stopLoop := context.WithCancel(ctx)
	defer stopLoop()
	go mem.heartbeat(loopCtx)
	result, err := mem.loop(loopCtx)
	mem.cancelAll()
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return result, err
}

// joinWithRetry thử vào nhóm; chưa thấy origin (có thể origin chưa chạy) hoặc
// relay đang giới hạn số lần vào room thì chờ rồi thử lại, tới khi được hoặc
// người dùng nhấn Ctrl+C.
func joinWithRetry(ctx context.Context, relay, relayPass string, code groupCode, printf func(string, ...any)) (*joinedControl, error) {
	announced := false
	for {
		joined, err := joinControl(ctx, relay, relayPass, code)
		if err == nil {
			return joined, nil
		}
		wait := joinRetryEvery
		switch {
		case errors.Is(err, errRelayRateLimited):
			printf("[!] %v", err)
			wait = rateLimitBackoff
		case !errors.Is(err, errNoOrigin):
			return nil, err
		case !announced:
			printf("Chưa thấy origin (có thể origin chưa chạy hoặc sai 2 từ đầu của mã). Vẫn đang thử lại...")
			announced = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// joinRetryEvery: chưa thấy origin thì chờ chừng này rồi dò lại. Mỗi lần dò là
// ít nhất một lần vào room trên relay, mà relay giới hạn 30 lần/phút cho mỗi
// IP (F7), nên không dò quá dày.
const joinRetryEvery = 5 * time.Second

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
	// Giới hạn tốc độ gửi tiếp do origin quyết định: mặc định giống origin
	// (--throttle-scope all), hoặc không giới hạn (--throttle-scope origin).
	limiter, err := newLimiter(mem.welcome.Throttle)
	if err != nil {
		return err
	}
	mem.settings.limiter = limiter
	// Khóa probe: từ giờ cổng probe của máy này trả lời với memberID của nó.
	key, err := hex.DecodeString(mem.welcome.ProbeKey)
	if err != nil || len(key) != 32 {
		return fmt.Errorf("khóa probe từ origin không hợp lệ")
	}
	mem.probeKey = key
	mem.probe.setIdentity(mem.welcome.MemberID, key)
	return nil
}

// answerProbe: origin nhờ máy này thử nối thẳng tới vài máy khác (probe.go).
func (mem *member) answerProbe(ctx context.Context, p probeMsg) {
	results := runProbes(ctx, mem.name, p.Targets, mem.probeKey)
	if err := mem.ctl.send(message.TypeGroupProbeResult, probeResultMsg{ProbeID: p.ProbeID, Results: results}); err != nil {
		mem.printf("[!] Không báo được kết quả probe cho origin: %v", err)
	}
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
			switch a.Role {
			case roleRecv:
				mem.startReceive(ctx, a)
			case roleSend:
				mem.startSend(ctx, a)
			default:
				mem.reportFailed(a.AssignmentID, reasonCrocError, "vai không hợp lệ: "+a.Role)
			}
		case message.TypeGroupProbe:
			var p probeMsg
			if err := decode(m, &p); err != nil {
				mem.printf("[?] group-probe hỏng: %v", err)
				continue
			}
			go mem.answerProbe(ctx, p)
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

// ---------------------------------------------------------------------------
// Nhận
// ---------------------------------------------------------------------------

func (mem *member) startReceive(ctx context.Context, a assignMsg) {
	mem.mu.Lock()
	busy := mem.receiving != nil
	var assignCtx context.Context
	var cancel context.CancelFunc
	if !busy {
		assignCtx, cancel = context.WithTimeout(ctx, time.Duration(a.DeadlineMs)*time.Millisecond)
		mem.receiving = &runningAssignment{id: a.AssignmentID, cancel: cancel}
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
	defer mem.clearReceiving(a.AssignmentID)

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
	stopWatching := watchFirstData(tempDir, started)
	err := runReceive(ctx, mem.settings, a.Code, tempDir, senderAddr)
	wait := stopWatching()
	if err != nil {
		reason := reasonCrocError
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = reasonDeadline
		}
		mem.reportFailed(a.AssignmentID, reason, err.Error())
		return
	}
	duration := time.Since(started)

	// Kiểm tra với SHA-256 GỐC mà origin gửi trong group-welcome (qua kênh mã
	// hóa), KHÔNG phải giá trị do bên gửi tiếp tự khai. Nhờ vậy một máy chuyển
	// tiếp gian lận không thể làm giả giá trị để so sánh.
	got := filepath.Join(tempDir, mem.welcome.FileName)
	if reason, err := verifyFile(got, mem.welcome.Size, mem.welcome.SHA256); reason != "" {
		mem.reportFailed(a.AssignmentID, reason, fmt.Sprintf("file nhận từ %s sai: %v", a.PeerName, err))
		return
	}
	dest := filepath.Join(mem.outDir, mem.welcome.FileName)
	_ = os.Remove(dest) // ghi đè file cùng tên của lần chạy trước (nếu có)
	if err := os.Rename(got, dest); err != nil {
		mem.reportFailed(a.AssignmentID, reasonIOError, err.Error())
		return
	}
	mem.mu.Lock()
	mem.received = dest
	mem.mu.Unlock()

	err = mem.ctl.send(message.TypeGroupDone, doneMsg{
		AssignmentID: a.AssignmentID, SHA256: mem.welcome.SHA256, Bytes: mem.welcome.Size,
		DurationMs: duration.Milliseconds(), Route: a.Route, WaitMs: wait.Milliseconds(),
	})
	if err != nil {
		mem.printf("[!] Không báo được cho origin: %v", err)
	}
	mem.printf("[✓] Đã nhận đủ từ %s, SHA-256 khớp (%s). Lưu tại %s",
		a.PeerName, describeTiming(mem.welcome.Size, duration, wait), dest)
	mem.printf("    Từ giờ máy này có thể gửi tiếp cho người khác.")
}

// watchFirstData kiểm tra thư mục tạm mỗi 100 ms. Lần đầu thấy có byte dữ liệu
// thì ghi lại đã chờ bao lâu (tính từ started). Hàm trả về stop: gọi stop()
// để dừng theo dõi và lấy thời gian chờ đó (bằng toàn bộ thời gian nếu không
// có byte nào). Dùng để phân biệt "truyền chậm đều" với "đứng chờ rồi mới
// truyền" (báo cáo thử thật, mục 3.1).
func watchFirstData(dir string, started time.Time) (stop func() time.Duration) {
	done := make(chan struct{})
	result := make(chan time.Duration, 1)
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				result <- time.Since(started)
				return
			case <-ticker.C:
				if bytesIn(dir) > 0 {
					result <- time.Since(started)
					return
				}
			}
		}
	}()
	var once sync.Once
	var wait time.Duration
	return func() time.Duration {
		once.Do(func() {
			close(done)
			wait = <-result
		})
		return wait
	}
}

// bytesIn: tổng kích thước các file nằm ngay trong thư mục dir.
func bytesIn(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total
}

// slowStartThreshold: chỉ in phần "chờ … s mới có byte đầu tiên" khi chờ từ
// chừng này trở lên. Lập kết nối croc bình thường (relay, PAKE, mở 4 kênh dữ
// liệu) mất khoảng 0,5–1,5 s; dưới 3 s thì không có gì bất thường để báo.
const slowStartThreshold = 3 * time.Second

// describeTiming: "24.6 s, 2.0 MiB/s" kèm phần chờ nếu đáng kể, ví dụ
// "75.2 s, 0.7 MiB/s; chờ 50.1 s mới có byte đầu tiên, khi đang truyền 2.0 MiB/s".
func describeTiming(size int64, duration, wait time.Duration) string {
	mib := float64(size) / (1 << 20)
	text := fmt.Sprintf("%.1f s, %.1f MiB/s", duration.Seconds(), mib/max(duration.Seconds(), 0.001))
	if wait >= slowStartThreshold {
		active := max((duration - wait).Seconds(), 0.001)
		text += fmt.Sprintf("; chờ %.1f s mới có byte đầu tiên, khi đang truyền %.1f MiB/s", wait.Seconds(), mib/active)
	}
	return text
}

// ---------------------------------------------------------------------------
// Gửi tiếp
// ---------------------------------------------------------------------------

func (mem *member) startSend(ctx context.Context, a assignMsg) {
	mem.mu.Lock()
	path := mem.received
	mem.mu.Unlock()
	if path == "" {
		mem.reportFailed(a.AssignmentID, reasonIOError, "máy này chưa có file đầy đủ để gửi tiếp")
		return
	}
	if mem.corrupt {
		tampered, err := mem.tamperedCopy(path)
		if err != nil {
			mem.reportFailed(a.AssignmentID, reasonIOError, err.Error())
			return
		}
		path = tampered
	}
	sendCtx, cancel := context.WithTimeout(ctx, time.Duration(a.DeadlineMs)*time.Millisecond)
	mem.mu.Lock()
	mem.sending[a.AssignmentID] = cancel
	mem.mu.Unlock()
	go mem.sendAssignment(sendCtx, cancel, a, path)
}

// memberSendHook: CHỈ DÙNG TRONG TEST (ví dụ giả lập máy rớt mạng đúng lúc
// đang gửi tiếp). nil khi chạy thật.
var memberSendHook func(name string)

// sendAssignment chạy croc Send để gửi tiếp file cho người khác. Khi croc đã
// vào relay thì báo origin (group-ready) kèm cổng local relay, để origin báo
// bên nhận nối thẳng tới máy này (D8).
func (mem *member) sendAssignment(ctx context.Context, cancel context.CancelFunc, a assignMsg, path string) {
	defer cancel()
	defer mem.clearSending(a.AssignmentID)
	mem.printf("[↑] Lượt #%d: gửi tiếp cho #%d %s (lần %d)...", a.AssignmentID, a.PeerID, a.PeerName, a.Attempt)
	if memberSendHook != nil {
		memberSendHook(mem.name)
	}
	started := time.Now()
	err := runSend(ctx, mem.settings, a.Code, path, func(port string) {
		if err := mem.ctl.send(message.TypeGroupReady, readyMsg{AssignmentID: a.AssignmentID, LocalRelayPort: port}); err != nil {
			mem.printf("[!] Không báo được cho origin: %v", err)
		}
	})
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		mem.printf("[↑] Lượt #%d: origin đã hủy.", a.AssignmentID)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		mem.reportFailed(a.AssignmentID, reasonDeadline, "phía gửi tiếp quá hạn")
	case err != nil:
		mem.reportFailed(a.AssignmentID, reasonCrocError, err.Error())
	default:
		mem.printf("[↑] Lượt #%d: đã gửi xong cho %s (%.1f s).", a.AssignmentID, a.PeerName, time.Since(started).Seconds())
	}
}

// tamperedCopy (CHỈ DEMO) tạo một bản sao của file với 1 byte ở giữa bị đảo
// bit, trong thư mục tạm, cùng tên file. Bản gốc của máy này không bị đụng tới.
func (mem *member) tamperedCopy(path string) (string, error) {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if mem.tampered != "" {
		return mem.tampered, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("file rỗng, không sửa được byte nào")
	}
	position := len(data) / 2
	data[position] ^= 0xff
	dir := filepath.Join(mem.outDir, tempDirName, "demo-sai")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tampered := filepath.Join(dir, filepath.Base(path))
	if err := os.WriteFile(tampered, data, 0o644); err != nil {
		return "", err
	}
	mem.tampered = tampered
	mem.printf("[DEMO] Đã tạo bản sao sửa byte thứ %d để gửi tiếp.", position)
	return tampered, nil
}

// ---------------------------------------------------------------------------
// Báo cáo, heartbeat, hủy
// ---------------------------------------------------------------------------

func (mem *member) reportFailed(assignmentID int, reason, detail string) {
	mem.printf("[✗] Lượt #%d hỏng (%s): %s", assignmentID, reason, detail)
	if err := mem.ctl.send(message.TypeGroupFailed, failedMsg{AssignmentID: assignmentID, Reason: reason, Detail: detail}); err != nil {
		mem.printf("[!] Không báo được cho origin: %v", err)
	}
}

// heartbeat báo origin "còn sống" mỗi 5 s, kèm các lượt đang chạy.
func (mem *member) heartbeat(ctx context.Context) {
	ticker := time.NewTicker(heartbeatEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := mem.ctl.send(message.TypeGroupHeartbeat, heartbeatMsg{Active: mem.activeIDs()}); err != nil {
				return
			}
		}
	}
}

func (mem *member) activeIDs() []int {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	var ids []int
	if mem.receiving != nil {
		ids = append(ids, mem.receiving.id)
	}
	for id := range mem.sending {
		ids = append(ids, id)
	}
	return ids
}

// cancelAssignment hủy lượt id (dù máy này đang nhận hay đang gửi tiếp lượt đó).
func (mem *member) cancelAssignment(id int) {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if mem.receiving != nil && mem.receiving.id == id {
		mem.receiving.cancel()
	}
	if cancel, ok := mem.sending[id]; ok {
		cancel()
	}
}

func (mem *member) cancelAll() {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if mem.receiving != nil {
		mem.receiving.cancel()
	}
	for _, cancel := range mem.sending {
		cancel()
	}
}

func (mem *member) clearReceiving(id int) {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if mem.receiving != nil && mem.receiving.id == id {
		mem.receiving = nil
	}
}

func (mem *member) clearSending(id int) {
	mem.mu.Lock()
	defer mem.mu.Unlock()
	delete(mem.sending, id)
}

func (mem *member) printf(format string, args ...any) {
	mem.printMu.Lock()
	defer mem.printMu.Unlock()
	fmt.Fprintf(mem.out, "%s  %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}
