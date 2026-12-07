package group

// eventlog.go: nhật ký sự kiện của origin (mục 8 của brief). Mỗi dòng là một
// JSON, thời gian UTC đến mili giây, ví dụ:
//
//	{"t":"2026-12-07T08:30:01.123Z","event":"assign","assignment":3,"attempt":1,...}
//
// File: <LogDir>/<groupID>.jsonl (mặc định logs/). groupID gồm thời điểm tạo
// nhóm và 4 ký tự ngẫu nhiên; nó KHÔNG liên quan gì tới mã nhóm.
//
// BÍ MẬT: mỗi lời gọi logEvent liệt kê rõ từng trường được ghi, và không trường
// nào là mã nhóm, code croc của lượt, khóa probe hay mật khẩu relay. Test
// TestGroupNoSecretsOnScreen kiểm tra cả màn hình lẫn file log.
//
// Chỉ vòng lặp sự kiện của origin ghi log (một goroutine), nên không cần khóa.
// Xem docs/PHASE4.md để biết ý nghĩa từng trường.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Tên các sự kiện trong log (mục 8).
const (
	logGroupCreated   = "group_created"
	logMemberJoined   = "member_joined"
	logClusterFormed  = "cluster_formed"
	logGroupStarted   = "group_started"
	logAssign         = "assign"
	logSenderReady    = "sender_ready"
	logTransferDone   = "transfer_done"
	logTransferFailed = "transfer_failed"
	logHolderBanned   = "holder_banned"
	logMemberOffline  = "member_offline"
	logGroupFinished  = "group_finished"
	logGroupAborted   = "group_aborted" // thêm: origin bị dừng (Ctrl+C) trước khi xong
)

// logTimeFormat: RFC 3339, mili giây, UTC (đuôi "Z").
const logTimeFormat = "2006-01-02T15:04:05.000Z07:00"

// logFormatVersion tăng lên khi đổi ý nghĩa các trường (report.go đọc).
const logFormatVersion = 1

// newGroupID: "20261207-083001-a1b2" (giờ UTC lúc tạo nhóm + 2 byte ngẫu nhiên).
func newGroupID(now time.Time) (string, error) {
	random := make([]byte, 2)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(random), nil
}

// eventLog là file log của một lần chạy. nil = không ghi log.
type eventLog struct {
	file *os.File
	path string
}

// openEventLog tạo thư mục dir (nếu chưa có) và file <dir>/<groupID>.jsonl.
func openEventLog(dir, groupID string) (*eventLog, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, groupID+".jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &eventLog{file: file, path: path}, nil
}

// write ghi một dòng. Ghi thẳng xuống file (không đệm) để nếu chương trình bị
// tắt giữa chừng thì các dòng đã ghi vẫn còn.
func (l *eventLog) write(now time.Time, event string, fields map[string]any) error {
	if l == nil {
		return nil
	}
	line, err := encodeEvent(now, event, fields)
	if err != nil {
		return err
	}
	_, err = l.file.Write(line)
	return err
}

func (l *eventLog) close() {
	if l != nil {
		l.file.Close()
	}
}

// encodeEvent: {"t":...,"event":...,<các trường khác theo thứ tự ABC>}\n.
// "t" và "event" luôn đứng đầu cho dễ đọc bằng mắt.
func encodeEvent(now time.Time, event string, fields map[string]any) ([]byte, error) {
	head, err := json.Marshal(struct {
		T     string `json:"t"`
		Event string `json:"event"`
	}{now.UTC().Format(logTimeFormat), event})
	if err != nil {
		return nil, err
	}
	line := head[:len(head)-1] // bỏ dấu "}" cuối
	if len(fields) == 0 {
		return append(line, '}', '\n'), nil
	}
	body, err := json.Marshal(fields) // map: json sắp xếp khóa theo ABC
	if err != nil {
		return nil, err
	}
	line = append(line, ',')
	line = append(line, body[1:]...) // bỏ dấu "{" đầu
	return append(line, '\n'), nil
}

// ---------------------------------------------------------------------------
// Phía origin
// ---------------------------------------------------------------------------

// openLog mở file log nếu cấu hình có LogDir. Lỗi thì chỉ cảnh báo: thiếu log
// không được làm hỏng việc gửi file.
func (o *Origin) openLog() {
	if o.cfg.LogDir == "" {
		return
	}
	log, err := openEventLog(o.cfg.LogDir, o.groupID)
	if err != nil {
		o.printf("[!] Không tạo được file log trong %s: %v. Vẫn gửi bình thường, chỉ là không có log.", o.cfg.LogDir, err)
		return
	}
	o.log = log
}

// logEvent ghi một sự kiện; lỗi ghi chỉ báo một lần.
func (o *Origin) logEvent(event string, fields map[string]any) {
	if err := o.log.write(time.Now(), event, fields); err != nil && !o.logFailed {
		o.logFailed = true
		o.printf("[!] Không ghi được log %s: %v", o.log.path, err)
	}
}

// sameCluster: target nối thẳng được tới source (theo probe), tức là cùng cụm
// theo hướng của lượt source → target.
func (o *Origin) sameCluster(source, target int) bool {
	return o.topology().directIP(source, target) != ""
}

// logAssignmentFields: các trường chung của assign / transfer_done / transfer_failed.
func (o *Origin) logAssignmentFields(a *assignment) map[string]any {
	return map[string]any{
		"assignment": a.id, "source": a.source, "target": a.target, "attempt": a.attempt,
		"route": a.route, "sameCluster": o.sameCluster(a.source, a.target),
	}
}

// logGroupCreatedEvent: sự kiện đầu tiên, mô tả cấu hình của lần chạy.
func (o *Origin) logGroupCreatedEvent() {
	o.logEvent(logGroupCreated, map[string]any{
		"format": logFormatVersion, "groupId": o.groupID, "mode": o.cfg.Mode, "slots": o.cfg.Slots,
		"expect": o.cfg.Expect, "file": o.fileName, "bytes": o.size, "sha256": o.sha,
		"throttleBps": limiterRate(o.limiter), "throttleScope": o.cfg.ThrottleScope,
		"relay": o.cfg.RelayAddress, // chỉ địa chỉ; mật khẩu relay KHÔNG ghi
	})
}

// logClusters ghi cụm LAN hiện tại (lúc bắt đầu và mỗi khi thay đổi).
func (o *Origin) logClusters(groups [][]int) {
	type clusterLine struct {
		Label   string   `json:"label"`
		Members []int    `json:"members"`
		Names   []string `json:"names"`
	}
	var lines []clusterLine
	for i, group := range groups {
		line := clusterLine{Label: clusterLabel(i), Members: group}
		for _, id := range group {
			line.Names = append(line.Names, o.sourceName(id))
		}
		lines = append(lines, line)
	}
	o.logEvent(logClusterFormed, map[string]any{"clusters": lines})
}

// logMember: một dòng trong danh sách members của group_finished.
type logMember struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Cluster    string `json:"cluster"`
	ElapsedMs  int64  `json:"elapsedMs"`  // lúc nhận xong, tính từ lúc nhóm bắt đầu
	From       string `json:"from"`       // nguồn của lượt thành công
	Route      string `json:"route"`      // đường của lượt thành công
	Attempts   int    `json:"attempts"`   // số lượt đã giao cho member này
	Sent       int    `json:"sent"`       // số lượt gửi tiếp thành công
	SendFailed int    `json:"sendFailed"` // số lượt làm nguồn nhưng hỏng
	Banned     bool   `json:"banned"`
	TransferMs int64  `json:"transferMs"` // thời gian của lượt thành công (member đo)
	WaitMs     int64  `json:"waitMs"`     // trong đó, chờ byte đầu tiên
}

// logGroupFinishedEvent: sự kiện cuối, kèm bảng tổng kết.
func (o *Origin) logGroupFinishedEvent(r *OriginResult) {
	memberFailed := 0
	members := make([]logMember, 0, len(r.Members))
	for _, m := range r.Members {
		memberFailed += m.SendFailed
		members = append(members, logMember{
			ID: m.ID, Name: m.Name, Status: m.Status, Cluster: m.Cluster, ElapsedMs: m.Elapsed.Milliseconds(),
			From: m.From, Route: m.Route, Attempts: m.Attempts, Sent: m.Sent, SendFailed: m.SendFailed,
			Banned: m.Banned, TransferMs: m.TransferTime.Milliseconds(), WaitMs: m.WaitTime.Milliseconds(),
		})
	}
	o.logEvent(logGroupFinished, map[string]any{
		"totalMs": r.Total.Milliseconds(), "originSent": r.OriginSent, "memberSent": r.MemberSent,
		"originFailed": r.OriginFailed, "memberFailed": memberFailed,
		"originBytes": int64(r.OriginSent) * o.size, "memberBytes": int64(r.MemberSent) * o.size,
		"maxConcurrent": r.MaxConcurrent, "members": members,
	})
}
