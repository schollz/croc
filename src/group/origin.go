package group

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/schollz/croc/v11/src/message"
	"github.com/schollz/croc/v11/src/models"
)

const (
	heartbeatEvery     = 5 * time.Second  // member gửi heartbeat mỗi 5 s
	memberSilenceLimit = 15 * time.Second // origin không nghe gì 15 s thì coi member đã rớt
)

// Trạng thái của một member, nhìn từ phía origin.
const (
	statusWaiting   = "waiting"   // đang chờ được giao một lượt nhận
	statusReceiving = "receiving" // đang nhận
	statusDone      = "done"      // đã nhận đủ, SHA-256 khớp
	statusFailed    = "failed"    // thất bại quá maxAttempts lần
	statusOffline   = "offline"   // mất kết nối trước khi nhận xong
)

// OriginConfig là các thiết lập của người gửi gốc (`croc group send`).
type OriginConfig struct {
	RelayAddress   string
	RelayPassword  string // BÍ MẬT: không in ra màn hình
	FilePath       string
	Expect         int    // tự bắt đầu khi đủ chừng này member (0 = chờ Enter)
	Mode           string // modeSeq hoặc modePar (p2p: GĐ2–3)
	ThrottleUpload string // giới hạn tốc độ gửi của MỖI phiên croc, ví dụ "500k"
	ExeName        string // tên file chạy, để in hướng dẫn cho member (mặc định "croc")
	Out            io.Writer
	// Start: mỗi lần nhận được một giá trị (người gửi nhấn Enter) thì bắt đầu ngay.
	Start <-chan struct{}
}

// OriginResult là kết quả cuối cùng của cả nhóm.
type OriginResult struct {
	Total         time.Duration
	Members       []MemberSummary
	MaxConcurrent int // số lượt origin gửi cùng lúc nhiều nhất (seq: 1; par: số member)
}

// MemberSummary là kết quả của một member.
type MemberSummary struct {
	ID       int
	Name     string
	Status   string
	Elapsed  time.Duration // từ lúc nhóm bắt đầu tới lúc member này nhận xong
	Route    string        // đường đi của lượt thành công (lan / relay)
	Attempts int
}

// memberState là những gì origin biết về một member.
type memberState struct {
	id        int
	name      string
	hello     helloMsg
	ctl       *controlConn
	online    bool
	status    string
	attempts  int           // số lượt đã giao cho member này
	lanFailed bool          // D8: một lượt đi thẳng LAN đã hỏng → các lượt sau đi qua relay
	elapsed   time.Duration // lúc nhận xong (tính từ lúc nhóm bắt đầu)
	route     string
}

// assignment là một lượt truyền: origin → một member.
type assignment struct {
	id       int
	target   int
	attempt  int
	code     string // code croc của lượt: BÍ MẬT
	route    string
	deadline time.Time
	cancel   context.CancelFunc // hủy phiên croc gửi của origin
	finished bool
}

// Các sự kiện đưa vào vòng lặp chính. Mỗi loại là một struct nhỏ.
type (
	// evMemberJoined: một member vừa làm xong PAKE và gửi hello.
	evMemberJoined struct {
		ctl   *controlConn
		hello helloMsg
	}
	// evMemberMessage: một tin từ member (done, failed, heartbeat...).
	evMemberMessage struct {
		memberID int
		msg      message.Message
	}
	// evMemberGone: kênh điều khiển của member bị đứt hoặc im lặng quá 15 s.
	evMemberGone struct {
		memberID int
		err      error
	}
	// evSendReady: croc gọi OnRelayReady, bên gửi đã vào relay.
	evSendReady struct {
		assignmentID int
		port         string
	}
	// evSendEnded: phiên croc Send của origin đã kết thúc.
	evSendEnded struct {
		assignmentID int
		err          error
	}
	// evRoomProblem: lỗi khi chờ member ở một room trên relay.
	evRoomProblem struct {
		err error
	}
)

// senderLANAddress ghép địa chỉ mà bên nhận dùng để nối thẳng (D8).
// Là biến để test có thể giả lập trường hợp không nối thẳng được.
var senderLANAddress = func(ip, port string) string { return net.JoinHostPort(ip, port) }

// Origin là người gửi gốc của nhóm.
type Origin struct {
	cfg          OriginConfig
	out          io.Writer
	code         string    // mã nhóm (4 từ), in ra cho các member
	parsed       groupCode // mã nhóm đã tách
	croc         crocSettings
	fileName     string
	size         int64
	sha          string
	throttleRate int64

	ctx    context.Context
	events chan any

	members       map[int]*memberState
	order         []int // ID member theo thứ tự tham gia
	assignments   map[int]*assignment
	nextMemberID  int
	nextAssignID  int
	started       bool
	startTime     time.Time
	maxActive     int
	lastProblemAt time.Time
}

// NewOrigin kiểm tra cấu hình, tính SHA-256 của file và sinh mã nhóm.
// Chưa kết nối mạng; mạng bắt đầu ở Run.
func NewOrigin(cfg OriginConfig) (*Origin, error) {
	if cfg.Mode == modeP2P {
		return nil, errors.New("chế độ p2p sẽ có ở GĐ2–3; hiện dùng --mode seq hoặc --mode par")
	}
	if cfg.Mode != modeSeq && cfg.Mode != modePar {
		return nil, fmt.Errorf("chế độ %q không hợp lệ (seq, par)", cfg.Mode)
	}
	if cfg.Expect < 0 {
		return nil, errors.New("--expect phải >= 0")
	}
	rate, err := parseRate(cfg.ThrottleUpload)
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
	return &Origin{
		cfg: cfg, out: out, code: code, parsed: parsed,
		croc:     crocSettings{relay: cfg.RelayAddress, relayPass: cfg.RelayPassword, throttle: cfg.ThrottleUpload},
		fileName: filepath.Base(cfg.FilePath), size: size, sha: sha, throttleRate: rate,
		events:      make(chan any, 256),
		members:     map[int]*memberState{},
		assignments: map[int]*assignment{},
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
	o.printHeader()
	go o.acceptMembers(ctx)

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	start := o.cfg.Start
	for {
		select {
		case <-ctx.Done():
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
		o.onSendReady(e)
	case evSendEnded:
		o.onSendEnded(e)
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
					open(r.n, time.Second)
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
	o.nextMemberID++
	m := &memberState{id: o.nextMemberID, name: e.hello.Name, hello: e.hello, ctl: e.ctl, online: true, status: statusWaiting}
	o.members[m.id] = m
	o.order = append(o.order, m.id)
	err := m.ctl.send(message.TypeGroupWelcome, welcomeMsg{
		MemberID: m.id, FileName: o.fileName, Size: o.size, SHA256: o.sha, Mode: o.cfg.Mode,
	})
	if err != nil {
		o.onMemberGone(evMemberGone{memberID: m.id, err: err})
		return
	}
	go o.readMember(m.id, m.ctl)
	o.printf("[+] Thành viên #%d %s (%s) đã vào nhóm. Hiện có %d thành viên.", m.id, m.name, e.hello.RouteIP, len(o.members))
	if !o.started && o.cfg.Expect > 0 && len(o.members) >= o.cfg.Expect {
		o.requestStart(fmt.Sprintf("đủ %d thành viên", o.cfg.Expect))
	}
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

func (o *Origin) onRoomProblem(e evRoomProblem) {
	if errors.Is(e.err, errWrongMemberCode) {
		o.printf("[!] %v", e.err)
		return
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
// Bắt đầu và lập lịch
// ---------------------------------------------------------------------------

func (o *Origin) requestStart(reason string) {
	if o.started {
		return
	}
	if len(o.members) == 0 {
		o.printf("Chưa có thành viên nào, tiếp tục chờ...")
		return
	}
	o.started = true
	o.startTime = time.Now()
	o.printf("=== Bắt đầu (%s): chế độ %s, %d thành viên ===", reason, o.cfg.Mode, len(o.members))
}

// schedule giao lượt mới cho các member đang chờ, theo chế độ seq/par.
func (o *Origin) schedule() {
	var waiting []int
	for _, id := range o.order {
		if o.members[id].status == statusWaiting {
			waiting = append(waiting, id)
		}
	}
	for _, id := range pickTargets(o.cfg.Mode, waiting, o.activeCount()) {
		o.startAssignment(o.members[id])
	}
}

func (o *Origin) activeCount() int {
	count := 0
	for _, a := range o.assignments {
		if !a.finished {
			count++
		}
	}
	return count
}

// startAssignment bắt đầu một lượt origin → m: sinh code mới rồi chạy croc
// Send trong một goroutine. Bên nhận CHƯA được báo gì; chỉ khi croc gọi
// OnRelayReady (bên gửi đã vào relay) thì mới gửi group-assign (tránh F5).
func (o *Origin) startAssignment(m *memberState) {
	code, err := newTransferCode()
	if err != nil {
		o.printf("[!] Không sinh được code croc: %v", err)
		return
	}
	o.nextAssignID++
	m.attempts++
	m.status = statusReceiving
	ctx, cancel := context.WithCancel(o.ctx)
	a := &assignment{
		id: o.nextAssignID, target: m.id, attempt: m.attempts, code: code, cancel: cancel,
		deadline: time.Now().Add(transferDeadline(o.size, o.throttleRate)),
	}
	o.assignments[a.id] = a
	o.maxActive = max(o.maxActive, o.activeCount())

	id := a.id // goroutine bên dưới chỉ dùng bản sao id, không đụng vào a
	go func() {
		err := runSend(ctx, o.croc, code, o.cfg.FilePath, func(port string) {
			o.emit(evSendReady{assignmentID: id, port: port})
		})
		o.emit(evSendEnded{assignmentID: id, err: err})
	}()
}

// onSendReady: croc bên gửi đã vào relay → giờ mới báo bên nhận (group-assign).
func (o *Origin) onSendReady(e evSendReady) {
	a := o.assignments[e.assignmentID]
	if a == nil || a.finished {
		return
	}
	m := o.members[a.target]
	// D8: lần đầu đi thẳng tới local relay của origin. Dùng IP mà origin dùng
	// để tới relay trên kênh của chính member này (thường là IP wifi thật).
	// Một lượt đi thẳng đã hỏng thì các lượt sau đi qua relay chung.
	a.route = routeRelay
	senderAddr := ""
	if !m.lanFailed && e.port != "" && m.ctl.localIP != "" {
		a.route = routeLAN
		senderAddr = senderLANAddress(m.ctl.localIP, e.port)
	}
	err := m.ctl.send(message.TypeGroupAssign, assignMsg{
		AssignmentID: a.id, Attempt: a.attempt, Role: roleRecv, PeerID: 0, PeerName: "origin",
		Code: a.code, Route: a.route, SenderAddr: senderAddr,
		DeadlineMs: time.Until(a.deadline).Milliseconds(),
	})
	if err != nil {
		o.failAssignment(a, reasonOffline, err.Error())
		return
	}
	where := "qua relay chung"
	if a.route == routeLAN {
		where = "đi thẳng LAN, bên nhận nối tới " + senderAddr
	}
	o.printf("[→] Lượt #%d: origin → #%d %s (lần %d, %s)", a.id, m.id, m.name, a.attempt, where)
}

// onSendEnded: phiên croc gửi của origin đã kết thúc.
func (o *Origin) onSendEnded(e evSendEnded) {
	a := o.assignments[e.assignmentID]
	if a == nil || a.finished || e.err == nil {
		// e.err == nil: croc đã gửi xong; chờ member kiểm tra SHA-256 rồi báo done.
		return
	}
	o.cancelOnMember(a)
	o.failAssignment(a, reasonCrocError, "phía gửi: "+e.err.Error())
}

// ---------------------------------------------------------------------------
// Tin từ member
// ---------------------------------------------------------------------------

func (o *Origin) onMemberMessage(e evMemberMessage) {
	m := o.members[e.memberID]
	if m == nil {
		return
	}
	switch e.msg.Type {
	case message.TypeGroupHeartbeat:
		// Không cần làm gì: nhận được tin là đủ biết member còn sống.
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
		if a := o.assignments[failed.AssignmentID]; a != nil && a.target == m.id {
			o.failAssignment(a, failed.Reason, failed.Detail)
		}
	default:
		o.printf("[?] #%d gửi tin %s, bỏ qua", m.id, e.msg.Type)
	}
}

func (o *Origin) onDone(m *memberState, done doneMsg) {
	a := o.assignments[done.AssignmentID]
	if a == nil || a.finished || a.target != m.id {
		return
	}
	// Member đã tự kiểm tra; origin kiểm tra lại giá trị member báo về.
	if done.SHA256 != o.sha || done.Bytes != o.size {
		o.failAssignment(a, reasonHashMismatch, "giá trị member báo về không khớp file gốc")
		return
	}
	a.finished = true
	m.status = statusDone
	m.elapsed = time.Since(o.startTime)
	m.route = done.Route
	seconds := float64(done.DurationMs) / 1000
	speed := 0.0
	if seconds > 0 {
		speed = float64(done.Bytes) / (1 << 20) / seconds
	}
	o.printf("[✓] #%d %s nhận xong, SHA-256 khớp: %.1f s, %.1f MiB/s, đường %s, lần %d",
		m.id, m.name, seconds, speed, done.Route, a.attempt)
}

// failAssignment kết thúc một lượt hỏng và đưa member về hàng chờ (nếu còn lượt thử).
func (o *Origin) failAssignment(a *assignment, reason, detail string) {
	if a.finished {
		return
	}
	a.finished = true
	a.cancel() // dừng phiên croc gửi của origin
	m := o.members[a.target]
	if a.route == routeLAN {
		m.lanFailed = true
	}
	if detail != "" {
		detail = ": " + detail
	}
	o.printf("[!] Lượt #%d tới #%d %s hỏng (%s%s)", a.id, m.id, m.name, reason, detail)
	switch {
	case !m.online:
		m.status = statusOffline
	case m.attempts >= maxAttempts:
		m.status = statusFailed
		o.printf("[✗] #%d %s thất bại %d lần, bỏ qua thành viên này.", m.id, m.name, m.attempts)
	default:
		m.status = statusWaiting
		next := routeLAN
		if m.lanFailed {
			next = routeRelay
		}
		o.printf("    Sẽ giao lại cho #%d (lần %d, đường %s).", m.id, m.attempts+1, next)
	}
}

func (o *Origin) onMemberGone(e evMemberGone) {
	m := o.members[e.memberID]
	if m == nil || !m.online {
		return
	}
	m.online = false
	m.ctl.close()
	if m.status == statusDone {
		return
	}
	o.printf("[-] #%d %s mất kết nối: %v", m.id, m.name, e.err)
	m.status = statusOffline
	for _, a := range o.assignments {
		if a.target == m.id && !a.finished {
			o.failAssignment(a, reasonOffline, "")
		}
	}
}

// cancelOnMember báo member hủy lượt a (nếu member còn kết nối).
func (o *Origin) cancelOnMember(a *assignment) {
	if m := o.members[a.target]; m != nil && m.online {
		_ = m.ctl.send(message.TypeGroupCancel, cancelMsg{AssignmentID: a.id})
	}
}

// checkDeadlines hủy các lượt quá hạn (chạy mỗi giây).
func (o *Origin) checkDeadlines() {
	now := time.Now()
	for _, a := range o.assignments {
		if !a.finished && now.After(a.deadline) {
			o.cancelOnMember(a)
			o.failAssignment(a, reasonDeadline, "quá thời gian cho phép")
		}
	}
}

// ---------------------------------------------------------------------------
// Kết thúc
// ---------------------------------------------------------------------------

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

	result := &OriginResult{Total: total, MaxConcurrent: o.maxActive}
	for _, id := range o.order {
		m := o.members[id]
		result.Members = append(result.Members, MemberSummary{
			ID: m.id, Name: m.name, Status: m.status, Elapsed: m.elapsed, Route: m.route, Attempts: m.attempts,
		})
	}
	o.printSummary(result)
	return result
}

func (o *Origin) closeAll() {
	for _, a := range o.assignments {
		a.cancel()
	}
	for _, m := range o.members {
		if m.online {
			m.online = false
			m.ctl.close()
		}
	}
}

// ---------------------------------------------------------------------------
// In ra màn hình
// ---------------------------------------------------------------------------

func (o *Origin) printf(format string, args ...any) {
	fmt.Fprintf(o.out, "%s  %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

func (o *Origin) printHeader() {
	exe := o.cfg.ExeName
	if exe == "" {
		exe = "croc"
	}
	fmt.Fprintf(o.out, "\ncroc group: người gửi gốc (origin)\n")
	fmt.Fprintf(o.out, "  File:    %s (%.1f MiB)\n", o.fileName, float64(o.size)/(1<<20))
	fmt.Fprintf(o.out, "  SHA-256: %s\n", o.sha)
	fmt.Fprintf(o.out, "  Chế độ:  %s\n", o.cfg.Mode)
	fmt.Fprintf(o.out, "  Relay:   %s\n\n", o.cfg.RelayAddress)
	fmt.Fprintf(o.out, "Mã nhóm:  %s\n\n", o.code)
	fmt.Fprintf(o.out, "Trên mỗi máy thành viên, chạy trong PowerShell:\n")
	if o.cfg.RelayAddress != models.DEFAULT_RELAY {
		fmt.Fprintf(o.out, "  $env:CROC_RELAY = \"%s\"\n", o.cfg.RelayAddress)
	}
	fmt.Fprintf(o.out, "  $env:CROC_SECRET = \"%s\"\n", o.code)
	fmt.Fprintf(o.out, "  .\\%s group join\n", exe)
	if o.cfg.RelayPassword != models.DEFAULT_PASSPHRASE {
		fmt.Fprintf(o.out, "  (Relay có mật khẩu riêng: mỗi máy đặt thêm $env:CROC_PASS. Mật khẩu không được in ra đây.)\n")
	}
	fmt.Fprintln(o.out)
	if o.cfg.Expect > 0 {
		fmt.Fprintf(o.out, "Đang chờ thành viên: đủ %d người sẽ tự bắt đầu; nhấn Enter để bắt đầu sớm.\n\n", o.cfg.Expect)
	} else {
		fmt.Fprintf(o.out, "Đang chờ thành viên: nhấn Enter để bắt đầu gửi.\n\n")
	}
}

func (o *Origin) printSummary(r *OriginResult) {
	fmt.Fprintf(o.out, "\n=== Hoàn tất sau %.1f s (chế độ %s, gửi cùng lúc nhiều nhất %d lượt) ===\n",
		r.Total.Seconds(), o.cfg.Mode, r.MaxConcurrent)
	members := append([]MemberSummary(nil), r.Members...)
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
	w := tabwriter.NewWriter(o.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "#\tThành viên\tKết quả\tXong lúc (s)\tĐường\tSố lần thử")
	for _, m := range members {
		elapsed := "-"
		if m.Status == statusDone {
			elapsed = fmt.Sprintf("%.1f", m.Elapsed.Seconds())
		}
		route := m.Route
		if route == "" {
			route = "-"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%d\n", m.ID, m.Name, m.Status, elapsed, route, m.Attempts)
	}
	w.Flush()
}
