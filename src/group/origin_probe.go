package group

// origin_probe.go: phía origin của probe và phân cụm LAN (GĐ3).
//
// Khi một member mới vào nhóm (startProbes):
//  1. Gom sơ bộ theo IP mà relay nhìn thấy (mayShareLAN): hai máy có IP công
//     cộng khác nhau thì chắc chắn khác mạng, không cần probe.
//  2. Member mới thử nối tới origin và các member khác (group-probe).
//  3. Các member cũ thử nối tới member mới.
//
// Kết quả (group-probe-result) ghi vào o.reach. Lập lịch và chọn đường đọc
// o.reach qua probeTopology (topology.go). Probe thất bại hoặc không probe
// = không nối thẳng được → lượt đó đi qua relay ngay từ lần đầu.

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/schollz/croc/v11/src/message"
)

// startOriginProbe mở cổng probe của origin (memberID 0).
func (o *Origin) startOriginProbe() {
	o.originIPs = lanIPs()
	probe, err := startProbeListener()
	if err != nil {
		o.printf("[!] Không mở được cổng probe (%v): các máy sẽ không nối thẳng tới origin được, dữ liệu từ origin đi qua relay.", err)
		return
	}
	probe.setIdentity(originID, o.probeKey)
	o.probe = probe
}

// probing: member này còn đang chờ kết quả probe lúc vào nhóm không.
func (m *memberState) probing() bool {
	return !m.probeWaitUntil.IsZero() && time.Now().Before(m.probeWaitUntil)
}

// ipsOf: các IP để thử nối tới máy id (IP card thật + IP dùng tới relay, không trùng).
func (o *Origin) ipsOf(id int) []string {
	var ips []string
	if id == originID {
		ips = append(ips, o.originIPs...)
		ips = append(ips, o.originIP)
	} else if m := o.members[id]; m != nil {
		ips = append(ips, m.hello.LANIPs...)
		ips = append(ips, m.hello.RouteIP)
	}
	var unique []string
	for _, ip := range ips {
		if ip != "" && !slices.Contains(unique, ip) {
			unique = append(unique, ip)
		}
	}
	return unique
}

func (o *Origin) observedOf(id int) string {
	if id == originID {
		return o.originObserved
	}
	if m := o.members[id]; m != nil {
		return m.hello.ObservedIP
	}
	return ""
}

func (o *Origin) probeTargetFor(id int) probeTargetMsg {
	target := probeTargetMsg{ID: id, IPs: o.ipsOf(id)}
	if id == originID {
		target.Name, target.Port = "origin", o.probe.port()
	} else if m := o.members[id]; m != nil {
		target.Name, target.Port = m.name, m.hello.ProbePort
	}
	return target
}

// probePlan chia các máy khác (origin + member đang online) thành 2 nhóm, theo
// IP mà relay nhìn thấy (mayShareLAN): probe = có thể cùng LAN, phải thử;
// skip = chắc chắn khác mạng (khác IPv4 công cộng), không cần thử.
func (o *Origin) probePlan(m *memberState) (probe, skip []int) {
	others := append([]int{originID}, o.order...)
	for _, id := range others {
		if id == m.id || (id != originID && !o.members[id].online) {
			continue
		}
		if mayShareLAN(m.hello.ObservedIP, o.observedOf(id)) {
			probe = append(probe, id)
		} else {
			skip = append(skip, id)
		}
	}
	return probe, skip
}

// startProbes: member m vừa vào nhóm. Xem đầu file.
func (o *Origin) startProbes(m *memberState) {
	var targets []probeTargetMsg // những máy m cần thử nối tới
	var skipped []string         // khác IP công cộng → không probe
	probe, skip := o.probePlan(m)
	for _, id := range skip {
		skipped = append(skipped, o.sourceName(id))
	}
	for _, id := range probe {
		targets = append(targets, o.probeTargetFor(id))
		if id != originID {
			// Member cũ thử nối tới m (để biết m gửi tiếp cho nó được không).
			o.sendProbe(o.members[id], []probeTargetMsg{o.probeTargetFor(m.id)}, false)
		}
	}
	if len(skipped) > 0 {
		o.printf("[≈] #%d %s có IP công cộng %s khác %s → khác mạng, không cần probe.",
			m.id, m.name, m.hello.ObservedIP, strings.Join(skipped, ", "))
	}
	if len(targets) > 0 {
		o.sendProbe(m, targets, true)
	}
}

// sendProbe gửi group-probe cho m. joining = đây là lượt probe lúc m vào nhóm
// (origin chờ kết quả lượt này rồi mới giao lượt nhận cho m).
func (o *Origin) sendProbe(m *memberState, targets []probeTargetMsg, joining bool) {
	o.nextProbeID++
	if err := m.ctl.send(message.TypeGroupProbe, probeMsg{ProbeID: o.nextProbeID, Targets: targets}); err != nil {
		return // mất kết nối: readMember sẽ báo evMemberGone
	}
	if joining {
		m.joinProbeID = o.nextProbeID
		m.probeWaitUntil = time.Now().Add(probeGiveUp)
	}
}

// onProbeResult ghi kết quả probe của m vào o.reach và in ra.
func (o *Origin) onProbeResult(m *memberState, r probeResultMsg) {
	var ok, fail []string
	for _, res := range r.Results {
		if res.ID != originID && o.members[res.ID] == nil {
			continue
		}
		link := probeLink{from: m.id, to: res.ID}
		// Chỉ nhận IP nằm trong danh sách origin đã gửi cho m thử.
		if res.IP != "" && slices.Contains(o.ipsOf(res.ID), res.IP) {
			o.reach[link] = res.IP
			ok = append(ok, fmt.Sprintf("%s (%s, %d ms)", o.sourceName(res.ID), res.IP, res.RTTMs))
		} else {
			delete(o.reach, link)
			fail = append(fail, fmt.Sprintf("%s (%s)", o.sourceName(res.ID), res.Fail))
		}
	}
	if r.ProbeID == m.joinProbeID {
		m.probeWaitUntil = time.Time{}
	}
	line := fmt.Sprintf("[≈] Probe của #%d %s:", m.id, m.name)
	if len(ok) > 0 {
		line += " nối thẳng được " + strings.Join(ok, ", ")
	}
	if len(fail) > 0 {
		if len(ok) > 0 {
			line += ";"
		}
		line += " KHÔNG nối được " + strings.Join(fail, ", ")
	}
	o.printf("%s", line)
	if o.started {
		o.printClusters(false) // member vào muộn: in lại nếu cụm thay đổi
	}
}

// currentClusters: các cụm LAN hiện tại (origin và các member đang online).
func (o *Origin) currentClusters() [][]int {
	ids := []int{originID}
	for _, id := range o.order {
		if o.members[id].online || o.members[id].status == statusDone {
			ids = append(ids, id)
		}
	}
	return clusters(ids, o.reach)
}

// clusterLabels: ID máy → tên cụm ("A" là cụm có origin).
func (o *Origin) clusterLabels() map[int]string {
	labels := map[int]string{}
	for i, group := range o.currentClusters() {
		for _, id := range group {
			labels[id] = clusterLabel(i)
		}
	}
	return labels
}

// printClusters in các cụm LAN, ví dụ:
//
//	Cụm LAN (theo probe): A = origin, #1 may-1 | B = #2 may-2, #3 may-3
//
// always = false: chỉ in khi khác lần in trước. Mỗi lần in thì ghi thêm sự
// kiện cluster_formed vào log.
func (o *Origin) printClusters(always bool) {
	groups := o.currentClusters()
	var parts []string
	for i, group := range groups {
		names := make([]string, len(group))
		for j, id := range group {
			names[j] = o.sourceName(id)
		}
		parts = append(parts, clusterLabel(i)+" = "+strings.Join(names, ", "))
	}
	text := strings.Join(parts, " | ")
	if !always && text == o.shownClusters {
		return
	}
	o.shownClusters = text
	o.printf("Cụm LAN (theo probe): %s", text)
	o.logClusters(groups)
}
