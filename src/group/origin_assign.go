package group

// origin_assign.go: giao lượt truyền, chuyển tiếp giữa member, xử lý kết quả,
// cấm nguồn gửi sai, deadline.
//
// Một lượt (assignment) source → target diễn ra như sau:
//
//	1. startAssignment: sinh code croc mới.
//	   - source là origin: origin tự chạy croc Send.
//	   - source là member: gửi group-assign (role "send") cho member đó.
//	2. Bên gửi vào relay → croc gọi OnRelayReady:
//	   - origin: sự kiện evSendReady;  member: tin group-ready.
//	   → onSenderReady: chọn đường (routeFor) rồi gửi group-assign (role
//	     "recv") cho target. Bên nhận chỉ được báo SAU khi bên gửi sẵn sàng (F5).
//	3. target nhận, tự kiểm tra kích thước + SHA-256 với giá trị origin đã gửi
//	   trong group-welcome, rồi báo group-done hoặc group-failed.
//	4. Sai SHA-256 / kích thước khi nguồn là member → cấm nguồn đó (banSource).

import (
	"context"
	"net"
	"time"

	"github.com/schollz/croc/v11/src/message"
)

// senderLANAddress ghép địa chỉ mà bên nhận dùng để nối thẳng (D8).
// Là biến để test có thể giả lập trường hợp không nối thẳng được.
var senderLANAddress = func(ip, port string) string { return net.JoinHostPort(ip, port) }

// topology trả về "bản đồ mạng" hiện tại của nhóm: kết quả probe thật (GĐ3,
// xem topology.go và origin_probe.go). GĐ2 dùng cách đoán theo dải /24.
func (o *Origin) topology() topology {
	return probeTopology{reach: o.reach}
}

// schedule tìm các lượt có thể bắt đầu ngay (schedule.go) rồi bắt đầu chúng.
func (o *Origin) schedule() {
	topo := o.topology()
	in := planInput{
		mode: o.cfg.Mode, slots: o.cfg.Slots,
		// "Cùng cụm" theo hướng cần dùng: người nhận nối thẳng được tới nguồn.
		sameCluster: func(source, target int) bool { return topo.directIP(source, target) != "" },
	}
	now := time.Now()
	for _, id := range o.order {
		m := o.members[id]
		// Chưa giao cho member còn đang probe (chưa biết nó nối được tới ai), hoặc
		// đang phải chờ vì relay giới hạn số lần vào room.
		if m.online && m.status == statusWaiting && !m.probing() && !now.Before(m.retryAfter) {
			in.waiting = append(in.waiting, targetInfo{id: m.id, lastFailed: m.lastFailedSource})
		}
	}
	in.sources = append(in.sources, sourceInfo{
		id: originID, active: o.activeFrom(originID), readyAt: o.startTime, online: true,
	})
	if o.cfg.Mode == modeP2P {
		for _, id := range o.order {
			m := o.members[id]
			if m.status == statusDone {
				in.sources = append(in.sources, sourceInfo{
					id: m.id, active: o.activeFrom(m.id), readyAt: m.sourceSince, online: m.online, banned: m.banned,
				})
			}
		}
	}
	for _, p := range planTransfers(in) {
		o.startAssignment(p.source, o.members[p.target])
	}
}

// activeFrom: số lượt nguồn source đang gửi.
func (o *Origin) activeFrom(source int) int {
	count := 0
	for _, a := range o.assignments {
		if !a.finished && a.source == source {
			count++
		}
	}
	return count
}

// expectedConcurrency: một nguồn có thể phải gửi cùng lúc tối đa bao nhiêu lượt
// (để tính deadline cho công bằng: các lượt song song chia nhau băng thông).
func (o *Origin) expectedConcurrency(source int) int {
	switch {
	case o.cfg.Mode == modePar && source == originID:
		return len(o.members)
	case o.cfg.Mode == modeP2P:
		return o.cfg.Slots
	default:
		return 1
	}
}

// sourceRate: giới hạn tốc độ gửi (byte/s) của nguồn; 0 = không giới hạn.
// Member chỉ bị giới hạn khi --throttle-scope all (mặc định).
func (o *Origin) sourceRate(source int) int64 {
	if source != originID && o.memberThrottle() == "" {
		return 0
	}
	return limiterRate(o.limiter)
}

func (o *Origin) startAssignment(source int, target *memberState) {
	code, err := newTransferCode()
	if err != nil {
		o.printf("[!] Không sinh được code croc: %v", err)
		return
	}
	o.nextAssignID++
	target.attempts++
	target.status = statusReceiving
	a := &assignment{
		id: o.nextAssignID, source: source, target: target.id, attempt: target.attempts, code: code,
		deadline: time.Now().Add(transferDeadline(o.size, o.sourceRate(source), o.expectedConcurrency(source))),
	}
	o.assignments[a.id] = a
	fields := o.logAssignmentFields(a)
	fields["route"] = o.plannedRoute(source, target.id) // đường dự kiến; chốt ở sender_ready
	fields["deadlineMs"] = time.Until(a.deadline).Milliseconds()
	o.logEvent(logAssign, fields)

	if source == originID {
		ctx, cancel := context.WithCancel(o.ctx)
		a.cancel = cancel
		o.maxActive = max(o.maxActive, o.activeFrom(originID))
		id := a.id // goroutine bên dưới chỉ dùng bản sao id, không đụng vào a
		go func() {
			err := runSend(ctx, o.croc, code, o.cfg.FilePath, func(port string) {
				o.emit(evSendReady{assignmentID: id, port: port})
			})
			o.emit(evSendEnded{assignmentID: id, err: err})
		}()
		return
	}

	// Nguồn là member: nhờ member đó gửi tiếp.
	s := o.members[source]
	err = s.ctl.send(message.TypeGroupAssign, assignMsg{
		AssignmentID: a.id, Attempt: a.attempt, Role: roleSend, PeerID: target.id, PeerName: target.name,
		Code: code, DeadlineMs: time.Until(a.deadline).Milliseconds(),
	})
	if err != nil {
		o.failAssignment(a, reasonOffline, "không gửi được lệnh cho nguồn")
	}
}

// onSenderReady: bên gửi đã vào relay → chọn đường rồi mới báo bên nhận.
func (o *Origin) onSenderReady(a *assignment, port string) {
	if a.finished {
		return
	}
	t := o.members[a.target]
	route, senderAddr := o.routeFor(a.source, a.target, port)
	a.route = route
	why := o.relayReason(a.source, a.target, route)
	o.logEvent(logSenderReady, map[string]any{
		"assignment": a.id, "route": route, "senderAddr": senderAddr, "relayReason": why,
	})
	err := t.ctl.send(message.TypeGroupAssign, assignMsg{
		AssignmentID: a.id, Attempt: a.attempt, Role: roleRecv, PeerID: a.source, PeerName: o.sourceName(a.source),
		Code: a.code, Route: route, SenderAddr: senderAddr, DeadlineMs: time.Until(a.deadline).Milliseconds(),
	})
	if err != nil {
		o.failAssignment(a, reasonOffline, err.Error())
		return
	}
	where := "qua relay chung"
	switch why {
	case "":
		where = "đi thẳng LAN, bên nhận nối tới " + senderAddr
	case "other_network":
		where += ", vì hai máy khác mạng (khác IP công cộng)"
	case "probe":
		where += ", vì probe cho thấy không nối thẳng được"
	case "lan_failed":
		where += ", vì lần trước đi thẳng bị hỏng"
	}
	o.printf("[→] Lượt #%d: %s → #%d %s (lần %d, %s)", a.id, o.sourceName(a.source), t.id, t.name, a.attempt, where)
}

// relayReason: vì sao lượt source → target đi relay ("" nếu đi LAN). Dùng để
// in ra màn hình và ghi log (trường relayReason của sender_ready).
func (o *Origin) relayReason(source, target int, route string) string {
	switch {
	case route == routeLAN:
		return ""
	case !mayShareLAN(o.observedOf(source), o.observedOf(target)):
		return "other_network" // khác IP công cộng: không probe (origin_probe.go)
	case !o.sameCluster(source, target):
		return "probe"
	case o.lanFailed[[2]int{source, target}]:
		return "lan_failed"
	default:
		return "no_local_relay"
	}
}

// plannedRoute: đường dự kiến của lượt source → target lúc giao (giống
// routeFor, nhưng chưa biết bên gửi có mở được local relay không).
func (o *Origin) plannedRoute(source, target int) string {
	if o.lanFailed[[2]int{source, target}] || !o.sameCluster(source, target) {
		return routeRelay
	}
	return routeLAN
}

// routeFor quyết định đường đi của một lượt source → target (D8):
//   - probe cho thấy target KHÔNG nối thẳng được tới source (hoặc không probe vì
//     khác IP công cộng) → relay ngay từ lần đầu;
//   - cặp này đã từng hỏng khi đi thẳng → relay;
//   - nguồn không có local relay (port rỗng) → relay;
//   - còn lại → lan: bên nhận nối thẳng tới "IP nguồn mà probe đã tới được:port".
func (o *Origin) routeFor(source, target int, port string) (route, senderAddr string) {
	ip := o.topology().directIP(source, target)
	if o.lanFailed[[2]int{source, target}] || ip == "" || port == "" {
		return routeRelay, ""
	}
	return routeLAN, senderLANAddress(ip, port)
}

// onOriginSendEnded: phiên croc gửi của ORIGIN đã kết thúc.
func (o *Origin) onOriginSendEnded(e evSendEnded) {
	a := o.assignments[e.assignmentID]
	if a == nil || a.finished || e.err == nil {
		// e.err == nil: croc đã gửi xong; chờ bên nhận kiểm tra SHA-256 rồi báo done.
		return
	}
	o.failAssignment(a, reasonCrocError, "phía gửi (origin): "+e.err.Error())
}

func (o *Origin) onDone(m *memberState, done doneMsg) {
	a := o.assignments[done.AssignmentID]
	if a == nil || a.finished || a.target != m.id {
		return
	}
	// Member đã tự kiểm tra SHA-256; origin kiểm tra lại giá trị member báo về.
	if done.SHA256 != o.sha || done.Bytes != o.size {
		o.failAssignment(a, reasonHashMismatch, "giá trị member báo về không khớp file gốc")
		return
	}
	a.finished = true
	m.status = statusDone
	m.elapsed = time.Since(o.startTime)
	m.sourceSince = time.Now() // từ giờ member này là một nguồn
	m.from = a.source
	m.route = done.Route
	m.transferTime = time.Duration(done.DurationMs) * time.Millisecond
	m.waitTime = time.Duration(done.WaitMs) * time.Millisecond
	if a.source == originID {
		o.originSent++
	} else {
		o.members[a.source].sent++
		o.memberSent++
	}
	o.printf("[✓] #%d %s nhận xong từ %s, SHA-256 khớp: %s, đường %s, lần %d",
		m.id, m.name, o.sourceName(a.source), describeTiming(done.Bytes, m.transferTime, m.waitTime), done.Route, a.attempt)
	fields := o.logAssignmentFields(a)
	fields["bytes"] = done.Bytes
	fields["durationMs"] = done.DurationMs // member đo: từ lúc bắt đầu nhận tới lúc nhận đủ
	fields["waitMs"] = done.WaitMs         // phần chờ byte đầu tiên
	fields["elapsedMs"] = m.elapsed.Milliseconds()
	o.logEvent(logTransferDone, fields)
}

// onFailedReport: một member báo group-failed. Member đó có thể là bên nhận
// hoặc bên gửi tiếp của lượt.
func (o *Origin) onFailedReport(m *memberState, f failedMsg) {
	a := o.assignments[f.AssignmentID]
	if a == nil || a.finished {
		return
	}
	switch m.id {
	case a.source:
		o.failAssignment(a, f.Reason, "phía gửi: "+f.Detail)
	case a.target:
		o.failAssignment(a, f.Reason, f.Detail)
		// Bên nhận thấy file sai SHA-256/kích thước. SHA-256 gốc đi thẳng từ
		// origin qua kênh mã hóa, nên lỗi này là do NGUỒN gửi file sai → cấm.
		// Origin giữ file gốc nên không bao giờ bị cấm.
		if (f.Reason == reasonHashMismatch || f.Reason == reasonSizeMismatch) && a.source != originID {
			o.banSource(a.source, a.id)
		}
	}
}

// banSource cấm một member làm nguồn và hủy mọi lượt nó đang gửi.
func (o *Origin) banSource(source, assignmentID int) {
	s := o.members[source]
	if s == nil || s.banned {
		return
	}
	s.banned = true
	o.printf("[⛔] Cấm nguồn #%d %s: gửi file sai SHA-256 ở lượt #%d. Từ giờ máy này không được gửi tiếp nữa.",
		s.id, s.name, assignmentID)
	o.logEvent(logHolderBanned, map[string]any{"member": s.id, "name": s.name, "assignment": assignmentID})
	for _, other := range o.assignments {
		if !other.finished && other.source == source {
			o.failAssignment(other, reasonSourceBanned, "")
		}
	}
}

// failAssignment kết thúc một lượt hỏng: dừng cả hai phía, đưa bên nhận về
// hàng chờ (nếu còn lượt thử) và ghi nhớ để lần sau chọn khác.
func (o *Origin) failAssignment(a *assignment, reason, detail string) {
	if a.finished {
		return
	}
	a.finished = true
	o.stopBothSides(a)
	if a.source == originID {
		o.originFailed++
	} else if s := o.members[a.source]; s != nil {
		s.sendFailed++
	}
	t := o.members[a.target]
	if a.route == routeLAN {
		o.lanFailed[[2]int{a.source, a.target}] = true // D8: lần sau cặp này đi relay
	}
	t.lastFailedSource = a.source
	shown := ""
	if detail != "" {
		shown = ": " + detail
	}
	o.printf("[!] Lượt #%d %s → #%d %s hỏng (%s%s)", a.id, o.sourceName(a.source), t.id, t.name, reason, shown)
	next := "retry" // bên nhận sẽ ra sao (ghi log)
	switch {
	case !t.online:
		t.status = statusOffline
		next = "offline"
	case t.attempts >= maxAttempts:
		t.status = statusFailed
		next = "failed"
		o.printf("[✗] #%d %s thất bại %d lần, bỏ qua thành viên này.", t.id, t.name, t.attempts)
	case isRateLimitedText(detail):
		// Giao lại ngay thì relay lại từ chối và 5 lần thử bị đốt hết trong vài giây.
		t.status = statusWaiting
		t.retryAfter = time.Now().Add(rateLimitBackoff)
		next = "retry_after_rate_limit"
		o.printf("    Relay đang giới hạn số lần vào room (F7). #%d %s chờ %.0f s rồi giao lại.",
			t.id, t.name, rateLimitBackoff.Seconds())
	default:
		t.status = statusWaiting
		o.printf("    #%d %s quay lại hàng chờ, sẽ giao lại.", t.id, t.name)
	}
	fields := o.logAssignmentFields(a)
	fields["reason"] = reason
	fields["detail"] = detail
	fields["next"] = next
	o.logEvent(logTransferFailed, fields)
}

// stopBothSides dừng phiên croc của bên gửi và bên nhận của lượt a.
func (o *Origin) stopBothSides(a *assignment) {
	if a.source == originID {
		if a.cancel != nil {
			a.cancel()
		}
	} else if s := o.members[a.source]; s != nil && s.online {
		_ = s.ctl.send(message.TypeGroupCancel, cancelMsg{AssignmentID: a.id})
	}
	if t := o.members[a.target]; t != nil && t.online {
		_ = t.ctl.send(message.TypeGroupCancel, cancelMsg{AssignmentID: a.id})
	}
}

// checkDeadlines hủy các lượt quá hạn (chạy mỗi giây).
func (o *Origin) checkDeadlines() {
	now := time.Now()
	for _, a := range o.assignments {
		if !a.finished && now.After(a.deadline) {
			o.failAssignment(a, reasonDeadline, "quá thời gian cho phép")
		}
	}
}
