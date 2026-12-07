package group

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEncodeEvent(t *testing.T) {
	at := time.Date(2026, 12, 7, 15, 30, 1, 123456789, time.FixedZone("ICT", 7*3600))
	line, err := encodeEvent(at, logAssign, map[string]any{"route": "lan", "attempt": 2})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"t":"2026-12-07T08:30:01.123Z","event":"assign","attempt":2,"route":"lan"}` + "\n"
	if string(line) != want {
		t.Errorf("được %s mong đợi %s", line, want)
	}
	empty, _ := encodeEvent(at, logGroupStarted, nil)
	if string(empty) != `{"t":"2026-12-07T08:30:01.123Z","event":"group_started"}`+"\n" {
		t.Errorf("sự kiện không có trường: %s", empty)
	}
}

func TestNewGroupID(t *testing.T) {
	at := time.Date(2026, 12, 7, 15, 30, 1, 0, time.FixedZone("ICT", 7*3600))
	id, err := newGroupID(at)
	if err != nil || !strings.HasPrefix(id, "20261207-083001-") || len(id) != len("20261207-083001-a1b2") {
		t.Errorf("groupID %q, lỗi %v", id, err)
	}
}

// readLogEvents đọc file log, kiểm tra mỗi dòng là JSON có "t" (UTC, mili giây)
// và "event", rồi trả về danh sách sự kiện.
func readLogEvents(t *testing.T, path string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("không mở được log: %v", err)
	}
	defer file.Close()
	var events []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var event map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatalf("dòng log không phải JSON: %s", scanner.Text())
		}
		stamp, _ := event["t"].(string)
		if _, err := time.Parse(logTimeFormat, stamp); err != nil || !strings.HasSuffix(stamp, "Z") {
			t.Errorf("thời gian %q không đúng dạng UTC mili giây", stamp)
		}
		events = append(events, event)
	}
	return events
}

// checkEventLog: log có đủ các sự kiện của mục 8 (ít nhất số lần trong want),
// và các sự kiện assign/transfer_done/transfer_failed có route + attempt.
func checkEventLog(t *testing.T, run testGroupRun, want map[string]int) []map[string]any {
	t.Helper()
	if run.origin.LogPath == "" {
		t.Fatal("origin không ghi log")
	}
	events := readLogEvents(t, run.origin.LogPath)
	if data, err := os.ReadFile(run.origin.LogPath); err == nil {
		t.Logf("--- log %s ---\n%s", filepath.Base(run.origin.LogPath), data)
	}
	count := map[string]int{}
	for _, event := range events {
		name := event["event"].(string)
		count[name]++
		switch name {
		case logAssign, logTransferDone, logTransferFailed:
			if _, ok := event["route"]; !ok {
				t.Errorf("%s thiếu route: %v", name, event)
			}
			if _, ok := event["attempt"]; !ok {
				t.Errorf("%s thiếu attempt: %v", name, event)
			}
		}
	}
	for name, n := range want {
		if count[name] < n {
			t.Errorf("log có %d sự kiện %s, mong đợi ít nhất %d (đếm được: %v)", count[name], name, n, count)
		}
	}
	if first := events[0]["event"]; first != logGroupCreated {
		t.Errorf("sự kiện đầu tiên là %v, mong đợi group_created", first)
	}
	if last := events[len(events)-1]["event"]; last != logGroupFinished {
		t.Errorf("sự kiện cuối là %v, mong đợi group_finished", last)
	}
	return events
}

// TestReportAveragesRuns: report gộp đúng các lần chạy cùng cấu hình và bỏ qua
// lần chạy chưa xong.
func TestReportAveragesRuns(t *testing.T) {
	dir := t.TempDir()
	writeFakeRun(t, dir, "20261208-010000-aaaa", modeSeq, 42000, 3, true)
	writeFakeRun(t, dir, "20261208-010100-bbbb", modeSeq, 40000, 3, true)
	writeFakeRun(t, dir, "20261208-010200-cccc", modeP2P, 22000, 1, true)
	writeFakeRun(t, dir, "20261208-010300-dddd", modeP2P, 20000, 1, true)
	writeFakeRun(t, dir, "20261208-010400-eeee", modeP2P, 0, 1, false)

	var out bytes.Buffer
	if err := Report(&out, []string{dir}, ReportOptions{}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	t.Log("\n" + text)
	for _, want := range []string{
		"Các lần chạy (5)",
		"Trung bình theo cấu hình (chỉ tính 4 lần chạy đã xong)",
		"1 lần chạy chưa xong",
		"dừng giữa chừng",
		"41.0", "40.0 - 42.0", "60.0 MiB", // seq: trung bình, nhanh nhất - chậm nhất, origin gửi 3 x 20 MiB
		"21.0", "20.0 - 22.0", "20.0 MiB", // p2p
	} {
		if !strings.Contains(text, want) {
			t.Errorf("report thiếu %q", want)
		}
	}
	averages := text[strings.Index(text, "Trung bình"):]
	if strings.Index(averages, "seq") > strings.Index(averages, "p2p") {
		t.Error("bảng trung bình phải xếp seq trước p2p")
	}
	if strings.Contains(text, "Lần chạy 2026") {
		t.Error("nhiều lần chạy mà không có --detail thì không in bảng từng thành viên")
	}

	// Mẫu có * (PowerShell không tự mở rộng) và dạng Markdown.
	out.Reset()
	if err := Report(&out, []string{filepath.Join(dir, "*.jsonl")}, ReportOptions{Markdown: true, Detail: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "| Chế độ | N |") || !strings.Contains(out.String(), "Lần chạy 20261208-010000-aaaa") {
		t.Errorf("Markdown/--detail sai:\n%s", out.String())
	}
	if err := Report(&out, []string{filepath.Join(dir, "khong-co")}, ReportOptions{}); err == nil {
		t.Error("đường dẫn không tồn tại phải báo lỗi")
	}
}

// writeFakeRun ghi một file log giả: 3 member, file 20 MiB, giới hạn 2 MiB/s.
// originSent lượt đầu do origin gửi, các lượt sau do #1 gửi tiếp.
func writeFakeRun(t *testing.T, dir, groupID, mode string, totalMs int64, originSent int, finished bool) {
	t.Helper()
	const size = 20 << 20
	at := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	add := func(event string, fields map[string]any) {
		line, err := encodeEvent(at, event, fields)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(line)
		at = at.Add(time.Second)
	}
	add(logGroupCreated, map[string]any{
		"groupId": groupID, "mode": mode, "slots": 1, "file": "phim.bin", "bytes": size,
		"throttleBps": 2 << 20, "throttleScope": throttleAll,
	})
	var members []logMember
	for id := 1; id <= 3; id++ {
		add(logMemberJoined, map[string]any{"member": id, "name": fmt.Sprintf("may-%d", id)})
	}
	add(logGroupStarted, map[string]any{"memberCount": 3})
	for id := 1; id <= 3; id++ {
		source, from := originID, "origin"
		if id > originSent {
			source, from = 1, "#1 may-1"
		}
		add(logAssign, map[string]any{"assignment": id, "source": source, "target": id, "attempt": 1, "route": routeLAN})
		if !finished && id == 3 {
			break
		}
		add(logTransferDone, map[string]any{
			"assignment": id, "source": source, "target": id, "attempt": 1, "route": routeLAN,
			"sameCluster": true, "bytes": size, "durationMs": 10000, "elapsedMs": 10000 * id,
		})
		members = append(members, logMember{
			ID: id, Name: fmt.Sprintf("may-%d", id), Status: statusDone, Cluster: "A",
			ElapsedMs: int64(10000 * id), From: from, Route: routeLAN, Attempts: 1,
		})
	}
	if finished {
		add(logGroupFinished, map[string]any{"totalMs": totalMs, "originSent": originSent, "members": members})
	} else {
		add(logGroupAborted, map[string]any{"reason": "context canceled"})
		buf.WriteString(`{"t":"2026-12-08T01:00:30.000Z","event":"assi`) // dòng cuối bị cắt
	}
	if err := os.WriteFile(filepath.Join(dir, groupID+".jsonl"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
