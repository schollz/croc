package group

// origin.go: người gửi gốc. File này có vòng lặp sự kiện chính và phần nhận
// member mới. Phần giao lượt/chuyển tiếp/cấm nguồn ở origin_assign.go, phần in
// ra màn hình ở origin_print.go.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/schollz/croc/v11/src/message"
	"golang.org/x/time/rate"
)

const (
	heartbeatEvery     = 5 * time.Second  // member gửi heartbeat mỗi 5 s
	memberSilenceLimit = 15 * time.Second // origin không nghe gì 15 s thì coi member đã rớt
)

// Trạng thái của một member, nhìn từ phía origin.
const (
	statusWaiting   = "waiting"   // đang chờ được giao một lượt nhận
	statusReceiving = "receiving" // đang nhận
	statusDone      = "done"      // đã nhận đủ, SHA-256 khớp → từ giờ là một NGUỒN
	statusFailed    = "failed"    // thất bại quá maxAttempts lần
	statusOffline   = "offline"   // mất kết nối trước khi nhận xong
)

// Phạm vi của --throttleUpload (cờ --throttle-scope).
const (
	throttleAll        = "all"    // origin VÀ mọi member khi gửi tiếp (mặc định)
	throttleOriginOnly = "origin" // chỉ origin; member gửi tiếp không bị giới hạn
)

// OriginConfig là các thiết lập của người gửi gốc (`croc group send`).
type OriginConfig struct {
	RelayAddress  string
	RelayPassword string // BÍ MẬT: không in ra màn hình
	FilePath      string
	Expect        int    // tự bắt đầu khi đủ chừng này member (0 = chờ Enter)
	Mode          string // modeSeq, modePar hoặc modeP2P
	Slots         int    // p2p: mỗi nguồn gửi cùng lúc tối đa chừng này lượt (mặc định 1)
	// ThrottleUpload: giới hạn tốc độ gửi của MỖI MÁY (dùng chung cho mọi phiên
	// gửi trên máy đó), ví dụ "500k".
	ThrottleUpload string
	// ThrottleScope: ThrottleUpload áp cho ai. "all" (mặc định): origin gửi giá
	// trị này cho mọi member, nên member gửi tiếp cũng bị giới hạn. "origin":
	// chỉ origin bị giới hạn (mô phỏng "origin mạng yếu, trong LAN thì nhanh").
	ThrottleScope string
	ExeName       string // tên file chạy, để in hướng dẫn cho member (mặc định "croc")
	// LogDir: thư mục ghi log JSONL của lần chạy (eventlog.go). "" = không ghi.
	LogDir string
	Out    io.Writer
	// Start: mỗi lần nhận được một giá trị (người gửi nhấn Enter) thì bắt đầu ngay.
	Start <-chan struct{}
}

// OriginResult là kết quả cuối cùng của cả nhóm.
type OriginResult struct {
	Total         time.Duration
	Members       []MemberSummary
	MaxConcurrent int // số lượt ORIGIN gửi cùng lúc nhiều nhất
	OriginSent    int // số lượt thành công do origin gửi
	MemberSent    int // số lượt thành công do member gửi tiếp
	OriginFailed  int // số lượt origin gửi nhưng hỏng (vì bất kỳ lý do gì)
	GroupID       string
	LogPath       string // file log JSONL ("" nếu không ghi log)
}

// MemberSummary là kết quả của một member.
type MemberSummary struct {
	ID       int
	Name     string
	Status   string
	Elapsed  time.Duration // từ lúc nhóm bắt đầu tới lúc member này nhận xong
	From     string        // nguồn của lượt thành công ("origin" hoặc "#2 may-2")
	Route    string        // đường đi của lượt thành công (lan / relay)
	Attempts int           // số lượt đã giao cho member này
	Sent     int           // số lượt member này đã gửi tiếp thành công
	// SendFailed: số lượt member này làm nguồn nhưng hỏng (gửi file sai, bên
	// nhận rớt, quá hạn...). Lý do từng lượt nằm trong các dòng [!] của origin.
	SendFailed int
	Banned     bool   // bị cấm làm nguồn vì gửi file sai
	Cluster    string // cụm LAN theo probe: "A" là cụm của origin, rồi "B", "C"...
	// TransferTime: thời gian của lượt thành công (từ lúc member bắt đầu nhận
	// tới lúc nhận đủ); WaitTime: phần đầu của nó, trước khi có byte đầu tiên.
	TransferTime time.Duration
	WaitTime     time.Duration
}

// memberState là những gì origin biết về một member.
type memberState struct {
	id     int
	name   string
	hello  helloMsg
	ctl    *controlConn
	online bool
	status string

	attempts         int       // số lượt đã giao cho member này (làm bên nhận)
	lastFailedSource int       // nguồn của lượt thất bại gần nhất (noSource nếu chưa)
	sourceSince      time.Time // lúc nhận xong, tức lúc trở thành nguồn
	banned           bool      // đã gửi file sai → không được làm nguồn nữa
	retryAfter       time.Time // relay đang giới hạn số lần vào room: chưa giao lại trước lúc này

	// Probe lúc vào nhóm: member thử nối tới origin và các member khác. Chưa có
	// kết quả (và chưa quá probeGiveUp) thì chưa giao lượt nhận cho member này.
	joinProbeID    int
	probeWaitUntil time.Time

	elapsed      time.Duration // lúc nhận xong (tính từ lúc nhóm bắt đầu)
	from         int           // nguồn của lượt thành công
	route        string        // đường đi của lượt thành công
	transferTime time.Duration // thời gian của lượt thành công (member đo)
	waitTime     time.Duration // trong đó, chờ bao lâu mới có byte đầu tiên
	sent         int           // số lượt đã gửi tiếp thành công
	sendFailed   int           // số lượt làm nguồn nhưng hỏng
}

// assignment là một lượt truyền: source → target.
type assignment struct {
	id       int
	source   int // originID hoặc ID member
	target   int
	attempt  int
	code     string // code croc của lượt: BÍ MẬT
	route    string // quyết định khi bên gửi đã sẵn sàng
	deadline time.Time
	cancel   context.CancelFunc // chỉ khi origin là bên gửi: hủy phiên croc của origin
	finished bool
}

// Các sự kiện đưa vào vòng lặp chính. Mỗi loại là một struct nhỏ.
type (
	// evMemberJoined: một member vừa làm xong PAKE và gửi hello.
	evMemberJoined struct {
		ctl   *controlConn
		hello helloMsg
	}
	// evMemberMessage: một tin từ member (ready, done, failed, heartbeat...).
	evMemberMessage struct {
		memberID int
		msg      message.Message
	}
	// evMemberGone: kênh điều khiển của member bị đứt hoặc im lặng quá 15 s.
	evMemberGone struct {
		memberID int
		err      error
	}
	// evSendReady: croc của ORIGIN gọi OnRelayReady, origin đã vào relay.
	evSendReady struct {
		assignmentID int
		port         string
	}
	// evSendEnded: phiên croc Send của ORIGIN đã kết thúc.
	evSendEnded struct {
		assignmentID int
		err          error
	}
	// evRoomProblem: lỗi khi chờ member ở một room trên relay.
	evRoomProblem struct {
		err error
	}
)

// Origin là người gửi gốc của nhóm.
type Origin struct {
	cfg      OriginConfig
	out      io.Writer
	code     string    // mã nhóm (4 từ), in ra cho các member
	parsed   groupCode // mã nhóm đã tách
	croc     crocSettings
	limiter  *rate.Limiter
	fileName string
	size     int64
	sha      string
	originIP string // IP mà origin dùng để tới relay (biết khi member đầu tiên vào)

	// Log JSONL (eventlog.go). groupID không liên quan tới mã nhóm.
	groupID   string
	log       *eventLog // nil = không ghi log
	logFailed bool

	// Probe (probe.go, origin_probe.go).
	probeKey       []byte               // BÍ MẬT: khóa ký câu trả lời probe, gửi cho member trong welcome
	probe          *probeListener       // cổng probe của origin (nil nếu không mở được)
	originIPs      []string             // IP card mạng thật của origin
	originObserved string               // IP của origin mà relay nhìn thấy (F8)
	reach          map[probeLink]string // kết quả probe: {X, Y} → IP của Y mà X nối tới được
	nextProbeID    int
	shownClusters  string // cụm đã in gần nhất (để chỉ in lại khi thay đổi)

	ctx    context.Context
	events chan any

	members      map[int]*memberState
	order        []int // ID member theo thứ tự tham gia
	assignments  map[int]*assignment
	lanFailed    map[[2]int]bool // D8: cặp (nguồn, đích) đã hỏng khi đi thẳng → đi relay
	nextMemberID int
	nextAssignID int
	startReason  string // đã có lệnh bắt đầu (đủ người / nhấn Enter), đang chờ probe của member mới
	started      bool
	startTime    time.Time
	maxActive    int
	originSent   int
	memberSent   int
	originFailed int

	lastProblemAt time.Time
}

// NewOrigin kiểm tra cấu hình, tính SHA-256 của file và sinh mã nhóm.
// Chưa kết nối mạng; mạng bắt đầu ở Run.
func NewOrigin(cfg OriginConfig) (*Origin, error) {
	if cfg.Mode != modeSeq && cfg.Mode != modePar && cfg.Mode != modeP2P {
		return nil, fmt.Errorf("chế độ %q không hợp lệ (seq, par, p2p)", cfg.Mode)
	}
	if cfg.Expect < 0 {
		return nil, errors.New("--expect phải >= 0")
	}
	cfg.Slots = max(cfg.Slots, 1)
	switch cfg.ThrottleScope {
	case "":
		cfg.ThrottleScope = throttleAll
	case throttleAll, throttleOriginOnly:
	default:
		return nil, fmt.Errorf("--throttle-scope %q không hợp lệ (all hoặc origin)", cfg.ThrottleScope)
	}
	limiter, err := newLimiter(cfg.ThrottleUpload)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(cfg.FilePath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s không phải là file thường (croc group chỉ gửi một file)", cfg.FilePath)
	}
	out := cfg.Out
	if out == nil {
		out = os.Stdout
	}
	fmt.Fprintf(out, "Đang tính SHA-256 của %s ...\n", filepath.Base(cfg.FilePath))
	sha, size, err := fileSHA256(cfg.FilePath)
	if err != nil {
		return nil, err
	}
	code, err := NewGroupCode()
	if err != nil {
		return nil, err
	}
	parsed, err := parseGroupCode(code)
	if err != nil {
		return nil, err
	}
	probeKey, err := newProbeKey()
	if err != nil {
		return nil, err
	}
	groupID, err := newGroupID(time.Now())
	if err != nil {
		return nil, err
	}
	return &Origin{
		cfg: cfg, out: out, code: code, parsed: parsed, limiter: limiter, probeKey: probeKey, groupID: groupID,
		reach:    map[probeLink]string{},
		croc:     crocSettings{relay: cfg.RelayAddress, relayPass: cfg.RelayPassword, limiter: limiter},
		fileName: filepath.Base(cfg.FilePath), size: size, sha: sha,
		events:      make(chan any, 256),
		members:     map[int]*memberState{},
		assignments: map[int]*assignment{},
		lanFailed:   map[[2]int]bool{},
	}, nil
}

// Code trả về mã nhóm.
func (o *Origin) Code() string { return o.code }

// Run chạy origin tới khi cả nhóm xong (hoặc ctx bị hủy).
//
// Mọi trạng thái của nhóm chỉ được đọc/sửa trong vòng lặp for-select bên dưới.
// Các goroutine khác (chờ member ở room, đọc tin của từng member, chạy croc)
// chỉ GỬI SỰ KIỆN vào o.events; nhờ vậy không cần khóa (mutex) cho trạng thái.
func (o *Origin) Run(ctx context.Context) (*OriginResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	o.ctx = ctx
	o.startOriginProbe()
	defer o.probe.close()
	o.openLog()
	defer o.log.close()
	o.printHeader()
	o.logGroupCreatedEvent()
	go o.acceptMembers(ctx)

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	start := o.cfg.Start
	for {
		select {
		case <-ctx.Done():
			o.logEvent(logGroupAborted, map[string]any{"reason": ctx.Err().Error(), "started": o.started})
			o.closeAll()
			return nil, ctx.Err()
		case _, ok := <-start:
			if !ok {
				start = nil // channel đã đóng: không chọn nhánh này nữa
			}
			o.requestStart("người gửi nhấn Enter")
		case ev := <-o.events:
			o.handle(ev)
		case <-ticker.C:
			o.checkDeadlines()
		}
		o.maybeStart()
		if o.started {
			o.schedule()
		}
		if o.allFinished() {
			return o.finish(), nil
		}
	}
}

// emit đưa một sự kiện vào vòng lặp chính (gọi từ các goroutine khác).
func (o *Origin) emit(ev any) {
	select {
	case o.events <- ev:
	case <-o.ctx.Done():
	}
}

func (o *Origin) handle(ev any) {
	switch e := ev.(type) {
	case evMemberJoined:
		o.onMemberJoined(e)
	case evMemberMessage:
		o.onMemberMessage(e)
	case evMemberGone:
		o.onMemberGone(e)
	case evSendReady:
		if a := o.assignments[e.assignmentID]; a != nil {
			o.onSenderReady(a, e.port)
		}
	case evSendEnded:
		o.onOriginSendEnded(e)
	case evRoomProblem:
		o.onRoomProblem(e)
	}
}

// ---------------------------------------------------------------------------
// Nhận member mới
// ---------------------------------------------------------------------------

// acceptMembers luôn giữ sẵn vài room đang chờ trên relay (ctl-1, ctl-2...).
// Mỗi room chỉ chứa được 2 người (F1), nên mỗi khi có member vào một room thì
// mở thêm room kế tiếp. Room nào lỗi thì mở lại chính room đó sau 1 s.
func (o *Origin) acceptMembers(ctx context.Context) {
	type roomResult struct {
		n   int
		ctl *controlConn
		err error
	}
	results := make(chan roomResult)
	open := func(n int, delay time.Duration) {
		go func() {
			if delay > 0 {
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return
				}
			}
			ctl, err := waitForMember(ctx, o.cfg.RelayAddress, o.cfg.RelayPassword, o.parsed, n)
			select {
			case results <- roomResult{n, ctl, err}:
			case <-ctx.Done():
				if ctl != nil {
					ctl.close()
				}
			}
		}()
	}
	waitingRooms := max(4, o.cfg.Expect+2)
	next := 1
	for ; next <= waitingRooms; next++ {
		open(next, 0)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-results:
			if r.err != nil {
				if ctx.Err() == nil {
					o.emit(evRoomProblem{err: r.err})
					// Relay giới hạn số lần vào room (F7): thử lại dồn dập chỉ tốn
					// thêm lượt của cả nhóm (giới hạn tính theo IP), nên chờ lâu hơn.
					delay := time.Second
					if isRateLimited(r.err) {
						delay = rateLimitBackoff
					}
					open(r.n, delay)
				}
				continue
			}
			go o.readHello(r.ctl)
			open(next, 0)
			next++
		}
	}
}

// readHello đọc tin đầu tiên (group-hello) của member vừa vào.
func (o *Origin) readHello(ctl *controlConn) {
	m, err := ctl.receive(memberSilenceLimit)
	var hello helloMsg
	if err == nil && m.Type != message.TypeGroupHello {
		err = fmt.Errorf("tin đầu tiên là %s, mong đợi group-hello", m.Type)
	}
	if err == nil {
		err = decode(m, &hello)
	}
	if err != nil {
		ctl.close()
		o.emit(evRoomProblem{err: fmt.Errorf("member mới không gửi hello hợp lệ: %w", err)})
		return
	}
	o.emit(evMemberJoined{ctl: ctl, hello: hello})
}

func (o *Origin) onMemberJoined(e evMemberJoined) {
	if o.originIP == "" {
		o.originIP = e.ctl.localIP
	}
	if o.originObserved == "" {
		o.originObserved = e.ctl.observedIP
	}
	o.nextMemberID++
	name, clash := o.uniqueName(e.hello.Name)
	m := &memberState{
		id: o.nextMemberID, name: name, hello: e.hello, ctl: e.ctl,
		online: true, status: statusWaiting, lastFailedSource: noSource,
	}
	o.members[m.id] = m
	o.order = append(o.order, m.id)
	err := m.ctl.send(message.TypeGroupWelcome, welcomeMsg{
		MemberID: m.id, Name: name, FileName: o.fileName, Size: o.size, SHA256: o.sha,
		Mode: o.cfg.Mode, Throttle: o.memberThrottle(), ProbeKey: hex.EncodeToString(o.probeKey),
	})
	if err != nil {
		o.onMemberGone(evMemberGone{memberID: m.id, err: err})
		return
	}
	go o.readMember(m.id, m.ctl)
	o.printf("[+] Thành viên #%d %s (%s) đã vào nhóm. Hiện có %d thành viên.", m.id, m.name, e.hello.RouteIP, len(o.members))
	o.logEvent(logMemberJoined, map[string]any{
		"member": m.id, "name": m.name, "requestedName": e.hello.Name,
		"routeIp": e.hello.RouteIP, "lanIps": e.hello.LANIPs, "observedIp": e.hello.ObservedIP,
	})
	if clash != nil {
		o.printf("[!] Tên %q trùng với thành viên #%d, nên trong nhóm gọi máy mới là %q. Lần sau hãy chạy join với --name khác.",
			e.hello.Name, clash.id, name)
	}
	o.startProbes(m)
	if !o.started && o.cfg.Expect > 0 && len(o.members) >= o.cfg.Expect {
		o.requestStart(fmt.Sprintf("đủ %d thành viên", o.cfg.Expect))
	}
}

// uniqueName trả về tên hiển thị không trùng với member nào đã vào nhóm (kể cả
// member đã rớt), để bảng tổng kết và log không lẫn hai máy với nhau. Nếu
// trùng thì thêm hậu tố -2, -3...; clash là member đang giữ tên gốc (nil nếu
// không trùng).
func (o *Origin) uniqueName(name string) (unique string, clash *memberState) {
	holder := func(n string) *memberState {
		for _, id := range o.order {
			if m := o.members[id]; m.name == n {
				return m
			}
		}
		return nil
	}
	clash = holder(name)
	if clash == nil {
		return name, nil
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", name, i)
		if holder(candidate) == nil {
			return candidate, clash
		}
	}
}

// memberThrottle: giới hạn tốc độ gửi tiếp mà origin giao cho member trong
// group-welcome. "" = member không bị giới hạn (--throttle-scope origin).
func (o *Origin) memberThrottle() string {
	if o.cfg.ThrottleScope == throttleOriginOnly {
		return ""
	}
	return o.cfg.ThrottleUpload
}

// readMember đọc liên tục các tin của một member và đưa vào vòng lặp chính.
// Member gửi heartbeat mỗi 5 s, nên 15 s không nghe gì nghĩa là member đã rớt.
func (o *Origin) readMember(id int, ctl *controlConn) {
	for {
		m, err := ctl.receive(memberSilenceLimit)
		if err != nil {
			o.emit(evMemberGone{memberID: id, err: err})
			return
		}
		o.emit(evMemberMessage{memberID: id, msg: m})
	}
}

func (o *Origin) onMemberMessage(e evMemberMessage) {
	m := o.members[e.memberID]
	if m == nil {
		return
	}
	switch e.msg.Type {
	case message.TypeGroupHeartbeat:
		// Không cần làm gì: nhận được tin là đủ biết member còn sống.
	case message.TypeGroupProbeResult:
		var result probeResultMsg
		if err := decode(e.msg, &result); err != nil {
			o.printf("[?] #%d gửi group-probe-result hỏng: %v", m.id, err)
			return
		}
		o.onProbeResult(m, result)
	case message.TypeGroupReady:
		var ready readyMsg
		if err := decode(e.msg, &ready); err != nil {
			o.printf("[?] #%d gửi group-ready hỏng: %v", m.id, err)
			return
		}
		if a := o.assignments[ready.AssignmentID]; a != nil && a.source == m.id {
			o.onSenderReady(a, ready.LocalRelayPort)
		}
	case message.TypeGroupDone:
		var done doneMsg
		if err := decode(e.msg, &done); err != nil {
			o.printf("[?] #%d gửi group-done hỏng: %v", m.id, err)
			return
		}
		o.onDone(m, done)
	case message.TypeGroupFailed:
		var failed failedMsg
		if err := decode(e.msg, &failed); err != nil {
			o.printf("[?] #%d gửi group-failed hỏng: %v", m.id, err)
			return
		}
		o.onFailedReport(m, failed)
	default:
		o.printf("[?] #%d gửi tin %s, bỏ qua", m.id, e.msg.Type)
	}
}

func (o *Origin) onMemberGone(e evMemberGone) {
	m := o.members[e.memberID]
	if m == nil || !m.online {
		return
	}
	m.online = false
	m.ctl.close()
	if m.status != statusDone {
		m.status = statusOffline
	}
	o.printf("[-] #%d %s mất kết nối: %v", m.id, m.name, e.err)
	o.logEvent(logMemberOffline, map[string]any{"member": m.id, "name": m.name, "status": m.status, "error": e.err.Error()})
	// Mọi lượt mà member này đang nhận HOẶC đang gửi tiếp đều hỏng theo.
	for _, a := range o.assignments {
		if !a.finished && (a.target == m.id || a.source == m.id) {
			o.failAssignment(a, reasonOffline, "")
		}
	}
}

func (o *Origin) onRoomProblem(e evRoomProblem) {
	if errors.Is(e.err, errWrongMemberCode) {
		o.printf("[!] %v", e.err)
		return
	}
	if isRateLimited(e.err) {
		e.err = errRelayRateLimited
	}
	// Lỗi relay (relay chưa chạy, sai mật khẩu relay...) có thể lặp lại mỗi giây
	// ở nhiều room; chỉ in tối đa 10 s một lần cho đỡ rối màn hình.
	if time.Since(o.lastProblemAt) < 10*time.Second {
		return
	}
	o.lastProblemAt = time.Now()
	o.printf("[!] Lỗi khi chờ thành viên trên relay %s: %v", o.cfg.RelayAddress, e.err)
}

// ---------------------------------------------------------------------------
// Bắt đầu và kết thúc
// ---------------------------------------------------------------------------

// requestStart: đủ người hoặc người gửi nhấn Enter. Nhóm thật sự bắt đầu ở
// maybeStart, khi mỗi member đã có kết quả probe CỦA CHÍNH NÓ (xem maybeStart).
func (o *Origin) requestStart(reason string) {
	if o.started {
		return
	}
	if len(o.members) == 0 {
		o.printf("Chưa có thành viên nào, tiếp tục chờ...")
		return
	}
	o.startReason = reason
	o.maybeStart()
}

// maybeStart bắt đầu nhóm nếu đã có lệnh bắt đầu và mọi member đã báo kết quả
// probe của chính nó (hoặc đã quá probeGiveUp). Gọi sau mỗi sự kiện và mỗi giây.
//
// Chủ ý chỉ chờ probe "member mới → các máy khác": đó là các chiều cần để member
// mới NHẬN file (bên nhận nối tới bên gửi). Probe ngược "máy cũ → member mới"
// chỉ cần khi member mới đã có file và gửi tiếp, tức là ít nhất một lượt truyền
// sau, nên không chờ; kết quả về sau thì cụm được in lại (printClusters).
func (o *Origin) maybeStart() {
	if o.started || o.startReason == "" {
		return
	}
	for _, m := range o.members {
		if m.online && m.probing() {
			return
		}
	}
	o.started = true
	o.startTime = time.Now()
	o.printf("=== Bắt đầu (%s): chế độ %s, %d thành viên ===", o.startReason, o.cfg.Mode, len(o.members))
	o.printClusters(true) // ghi cả sự kiện cluster_formed
	o.logEvent(logGroupStarted, map[string]any{"reason": o.startReason, "memberCount": len(o.members)})
}

// allFinished: đã bắt đầu, và không còn ai đang chờ hay đang nhận.
func (o *Origin) allFinished() bool {
	if !o.started || len(o.members) == 0 {
		return false
	}
	for _, m := range o.members {
		if m.status == statusWaiting || m.status == statusReceiving {
			return false
		}
	}
	return true
}

func (o *Origin) finish() *OriginResult {
	total := time.Since(o.startTime)
	for _, m := range o.members {
		if m.online {
			_ = m.ctl.send(message.TypeGroupFinished, finishedMsg{TotalMs: total.Milliseconds()})
		}
	}
	o.closeAll()

	result := &OriginResult{
		Total: total, MaxConcurrent: o.maxActive, OriginSent: o.originSent, MemberSent: o.memberSent,
		OriginFailed: o.originFailed, GroupID: o.groupID,
	}
	if o.log != nil {
		result.LogPath = o.log.path
	}
	clusterOf := o.clusterLabels()
	for _, id := range o.order {
		m := o.members[id]
		from := ""
		if m.status == statusDone {
			from = o.sourceName(m.from)
		}
		result.Members = append(result.Members, MemberSummary{
			ID: m.id, Name: m.name, Status: m.status, Elapsed: m.elapsed, From: from, Route: m.route,
			Attempts: m.attempts, Sent: m.sent, SendFailed: m.sendFailed, Banned: m.banned,
			Cluster: clusterOf[m.id], TransferTime: m.transferTime, WaitTime: m.waitTime,
		})
	}
	o.logGroupFinishedEvent(result)
	o.printSummary(result)
	return result
}

func (o *Origin) closeAll() {
	for _, a := range o.assignments {
		if a.cancel != nil {
			a.cancel()
		}
	}
	for _, m := range o.members {
		if m.online {
			m.online = false
			m.ctl.close()
		}
	}
}
