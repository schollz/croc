package group

// report.go: lệnh `croc group report`. Đọc các file log JSONL của origin
// (eventlog.go) và in bảng (mục 8 của brief):
//
//  1. Mỗi lần chạy một dòng: chế độ, số thành viên, tổng thời gian, origin gửi
//     bao nhiêu, bao nhiêu lượt cùng cụm / khác cụm, bao nhiêu lượt hỏng.
//  2. Bảng từng thành viên (khi chỉ có 1 lần chạy, hoặc khi chạy với --detail).
//  3. Bảng trung bình: gộp các lần chạy CÙNG cấu hình (chế độ, số thành viên,
//     cỡ file, giới hạn tốc độ), khi có từ 2 lần chạy xong trở lên.
//
// Lệnh này chỉ đọc file, không dùng mạng.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// ReportOptions là các tùy chọn của `croc group report`.
type ReportOptions struct {
	Detail   bool // in bảng từng thành viên cho MỌI lần chạy
	Markdown bool // in bảng dạng Markdown (để dán vào báo cáo)
}

// logLine: mọi trường có thể có trong một dòng log; mỗi sự kiện chỉ dùng một phần.
type logLine struct {
	T             string      `json:"t"`
	Event         string      `json:"event"`
	GroupID       string      `json:"groupId"`
	Mode          string      `json:"mode"`
	Slots         int         `json:"slots"`
	File          string      `json:"file"`
	Bytes         int64       `json:"bytes"`
	ThrottleBps   int64       `json:"throttleBps"`
	ThrottleScope string      `json:"throttleScope"`
	Member        int         `json:"member"`
	Name          string      `json:"name"`
	Source        int         `json:"source"`
	Target        int         `json:"target"`
	Attempt       int         `json:"attempt"`
	Route         string      `json:"route"`
	SameCluster   bool        `json:"sameCluster"`
	DurationMs    int64       `json:"durationMs"`
	ElapsedMs     int64       `json:"elapsedMs"`
	TotalMs       int64       `json:"totalMs"`
	Members       []logMember `json:"members"` // chỉ có ở group_finished
	Clusters      []struct {
		Label   string `json:"label"`
		Members []int  `json:"members"`
	} `json:"clusters"`
}

// runReport: kết quả đọc MỘT file log (một lần chạy).
type runReport struct {
	path       string
	groupID    string
	mode       string
	slots      int
	file       string
	bytes      int64
	throttle   int64 // byte/s, 0 = không giới hạn
	scope      string
	createdAt  time.Time
	startedAt  time.Time
	lastAt     time.Time
	finished   bool
	aborted    bool
	totalMs    int64
	badLines   int
	members    map[int]*logMember // ID → thành viên
	order      []int              // ID theo thứ tự vào nhóm
	clusterOf  map[int]string
	originSent int
	memberSent int
	originFail int
	memberFail int
	sameDone   int // lượt thành công trong cùng cụm
	crossDone  int // lượt thành công giữa hai cụm
}

// member trả về thành viên id, tạo mới nếu chưa có.
func (r *runReport) member(id int) *logMember {
	m := r.members[id]
	if m == nil {
		m = &logMember{ID: id, Name: fmt.Sprintf("#%d", id), Status: statusWaiting}
		r.members[id] = m
		r.order = append(r.order, id)
	}
	return m
}

func (r *runReport) sourceName(id int) string {
	if id == originID {
		return "origin"
	}
	m := r.member(id)
	return fmt.Sprintf("#%d %s", m.ID, m.Name)
}

// readRun đọc một file log. Dòng hỏng (ví dụ dòng cuối bị cắt khi tắt máy)
// được bỏ qua và đếm lại.
func readRun(path string) (*runReport, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	r := &runReport{path: path, members: map[int]*logMember{}, clusterOf: map[int]string{}}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		text := strings.TrimSpace(scanner.Text())
		if text == "" {
			continue
		}
		var line logLine
		if err := json.Unmarshal([]byte(text), &line); err != nil || line.Event == "" {
			r.badLines++
			continue
		}
		r.apply(line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if r.groupID == "" {
		return nil, errors.New("không có sự kiện group_created (không phải log của croc group?)")
	}
	return r, nil
}

// apply cập nhật kết quả theo một sự kiện.
func (r *runReport) apply(line logLine) {
	at, err := time.Parse(time.RFC3339Nano, line.T)
	if err == nil && at.After(r.lastAt) {
		r.lastAt = at
	}
	switch line.Event {
	case logGroupCreated:
		r.groupID, r.mode, r.slots, r.file = line.GroupID, line.Mode, line.Slots, line.File
		r.bytes, r.throttle, r.scope, r.createdAt = line.Bytes, line.ThrottleBps, line.ThrottleScope, at
	case logMemberJoined:
		r.member(line.Member).Name = line.Name
	case logClusterFormed:
		for _, c := range line.Clusters {
			for _, id := range c.Members {
				r.clusterOf[id] = c.Label
			}
		}
	case logGroupStarted:
		r.startedAt = at
	case logAssign:
		m := r.member(line.Target)
		m.Attempts = max(m.Attempts, line.Attempt)
		if m.Status == statusWaiting {
			m.Status = statusReceiving
		}
	case logTransferDone:
		m := r.member(line.Target)
		m.Status, m.From, m.Route = statusDone, r.sourceName(line.Source), line.Route
		m.ElapsedMs, m.TransferMs = line.ElapsedMs, line.DurationMs
		if line.Source == originID {
			r.originSent++
		} else {
			r.memberSent++
			r.member(line.Source).Sent++
		}
		if line.SameCluster {
			r.sameDone++
		} else {
			r.crossDone++
		}
	case logTransferFailed:
		if line.Source == originID {
			r.originFail++
		} else {
			r.memberFail++
			r.member(line.Source).SendFailed++
		}
	case logHolderBanned:
		r.member(line.Member).Banned = true
	case logMemberOffline:
		if m := r.member(line.Member); m.Status != statusDone {
			m.Status = statusOffline
		}
	case logGroupFinished:
		r.finished, r.totalMs = true, line.TotalMs
		for _, summary := range line.Members { // bảng tổng kết của origin là chuẩn nhất
			*r.member(summary.ID) = summary
		}
	case logGroupAborted:
		r.aborted = true
	}
}

// ---------------------------------------------------------------------------
// In bảng
// ---------------------------------------------------------------------------

// Report đọc các file log (file .jsonl, thư mục, hoặc mẫu như logs\*.jsonl)
// rồi in bảng ra out. Không có tham số thì đọc thư mục "logs".
func Report(out io.Writer, args []string, opts ReportOptions) error {
	paths, err := findLogFiles(args)
	if err != nil {
		return err
	}
	var runs []*runReport
	for _, path := range paths {
		run, err := readRun(path)
		if err != nil {
			fmt.Fprintf(out, "Bỏ qua %s: %v\n", path, err)
			continue
		}
		if run.badLines > 0 {
			fmt.Fprintf(out, "Lưu ý: %s có %d dòng hỏng, đã bỏ qua.\n", path, run.badLines)
		}
		runs = append(runs, run)
	}
	if len(runs) == 0 {
		return errors.New("không đọc được lần chạy nào")
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].groupID < runs[j].groupID })

	fmt.Fprintf(out, "\nCác lần chạy (%d):\n\n", len(runs))
	runsTable(runs).print(out, opts.Markdown)
	fmt.Fprintln(out, "\"Cùng / khác cụm\": số lượt thành công mà bên nhận nối thẳng được / không nối thẳng được tới bên gửi (theo probe).")

	if len(runs) == 1 || opts.Detail {
		for _, run := range runs {
			fmt.Fprintf(out, "\nLần chạy %s (%s, %d thành viên, file %s):\n\n", run.groupID, run.modeText(), len(run.members), run.file)
			membersTable(run).print(out, opts.Markdown)
		}
	}

	finished := 0
	for _, run := range runs {
		if run.finished {
			finished++
		}
	}
	if finished >= 2 {
		fmt.Fprintf(out, "\nTrung bình theo cấu hình (chỉ tính %d lần chạy đã xong):\n\n", finished)
		averagesTable(runs).print(out, opts.Markdown)
	}
	if finished < len(runs) {
		fmt.Fprintf(out, "\n%d lần chạy chưa xong (bị dừng giữa chừng) không được tính vào trung bình.\n", len(runs)-finished)
	}
	return nil
}

// findLogFiles: mỗi tham số là một file, một thư mục (lấy mọi *.jsonl trong
// đó) hoặc một mẫu có * (PowerShell không tự mở rộng * cho chương trình ngoài).
func findLogFiles(args []string) ([]string, error) {
	if len(args) == 0 {
		args = []string{"logs"}
	}
	var paths []string
	for _, arg := range args {
		var found []string
		if info, err := os.Stat(arg); err == nil && info.IsDir() {
			found, _ = filepath.Glob(filepath.Join(arg, "*.jsonl"))
		} else if strings.ContainsAny(arg, "*?[") {
			found, _ = filepath.Glob(arg)
		} else if err == nil {
			found = []string{arg}
		} else {
			return nil, err
		}
		for _, path := range found {
			if !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("không tìm thấy file log .jsonl nào trong %s", strings.Join(args, ", "))
	}
	sort.Strings(paths)
	return paths, nil
}

func (r *runReport) modeText() string {
	if r.mode == modeP2P && r.slots > 1 {
		return fmt.Sprintf("p2p, slots %d", r.slots)
	}
	return r.mode
}

func (r *runReport) throttleText() string {
	if r.throttle <= 0 {
		return "-"
	}
	text := speedText(r.throttle)
	if r.mode == modeP2P && r.scope == throttleOriginOnly {
		text += " (chỉ origin)"
	}
	return text
}

func (r *runReport) totalText() string {
	switch {
	case r.finished:
		return seconds(r.totalMs)
	case r.aborted:
		return "dừng giữa chừng"
	default:
		return "chưa xong"
	}
}

func mibText(bytes int64) string { return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20)) }

func speedText(bps int64) string {
	if bps >= 1<<20 {
		return fmt.Sprintf("%.1f MiB/s", float64(bps)/(1<<20))
	}
	return fmt.Sprintf("%.0f KiB/s", float64(bps)/(1<<10))
}

func seconds(ms int64) string { return fmt.Sprintf("%.1f", float64(ms)/1000) }

func runsTable(runs []*runReport) reportTable {
	t := reportTable{header: []string{
		"Lần chạy", "Chế độ", "N", "File", "Giới hạn", "Tổng (s)", "Origin gửi", "Thành viên gửi", "Cùng / khác cụm", "Lượt hỏng",
	}}
	for _, r := range runs {
		t.rows = append(t.rows, []string{
			r.groupID, r.modeText(), fmt.Sprint(len(r.members)), mibText(r.bytes), r.throttleText(), r.totalText(),
			fmt.Sprintf("%d lượt, %s", r.originSent, mibText(int64(r.originSent)*r.bytes)),
			fmt.Sprintf("%d lượt", r.memberSent),
			fmt.Sprintf("%d / %d", r.sameDone, r.crossDone),
			fmt.Sprint(r.originFail + r.memberFail),
		})
	}
	return t
}

func membersTable(r *runReport) reportTable {
	t := reportTable{header: []string{
		"#", "Thành viên", "Cụm", "Kết quả", "Xong lúc (s)", "Lượt cuối (s)", "Nhận từ", "Đường", "Số lần thử", "Gửi tiếp xong", "Gửi tiếp hỏng",
	}}
	ids := append([]int(nil), r.order...)
	sort.Ints(ids)
	for _, id := range ids {
		m := r.members[id]
		cluster := m.Cluster
		if cluster == "" {
			cluster = r.clusterOf[m.ID]
		}
		elapsed, transfer, from, route := "-", "-", "-", "-"
		if m.Status == statusDone {
			elapsed, transfer, from, route = seconds(m.ElapsedMs), seconds(m.TransferMs), m.From, m.Route
		}
		status := m.Status
		if m.Banned {
			status += " (bị cấm gửi)"
		}
		t.rows = append(t.rows, []string{
			fmt.Sprint(m.ID), m.Name, orDash(cluster), status, elapsed, transfer, from, route,
			fmt.Sprint(m.Attempts), fmt.Sprint(m.Sent), fmt.Sprint(m.SendFailed),
		})
	}
	return t
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// averagesTable gộp các lần chạy đã xong theo cấu hình.
func averagesTable(runs []*runReport) reportTable {
	type config struct {
		mode     string
		slots    int
		members  int
		bytes    int64
		throttle int64
		scope    string
	}
	type sums struct {
		count, failed       int
		total, min, max     int64
		originBytes         int64
		sameDone, crossDone int
		example             *runReport
	}
	groups := map[config]*sums{}
	var order []config
	for _, r := range runs {
		if !r.finished {
			continue
		}
		key := config{r.mode, r.slots, len(r.members), r.bytes, r.throttle, r.scope}
		s := groups[key]
		if s == nil {
			s = &sums{min: r.totalMs, max: r.totalMs, example: r}
			groups[key] = s
			order = append(order, key)
		}
		s.count++
		s.total += r.totalMs
		s.min, s.max = min(s.min, r.totalMs), max(s.max, r.totalMs)
		s.originBytes += int64(r.originSent) * r.bytes
		s.failed += r.originFail + r.memberFail
		s.sameDone += r.sameDone
		s.crossDone += r.crossDone
	}
	modeRank := map[string]int{modeSeq: 0, modePar: 1, modeP2P: 2}
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		switch {
		case a.members != b.members:
			return a.members < b.members
		case a.bytes != b.bytes:
			return a.bytes < b.bytes
		case a.throttle != b.throttle:
			return a.throttle < b.throttle
		case a.scope != b.scope:
			return a.scope < b.scope
		case a.mode != b.mode:
			return modeRank[a.mode] < modeRank[b.mode]
		default:
			return a.slots < b.slots
		}
	})
	t := reportTable{header: []string{
		"Chế độ", "N", "File", "Giới hạn", "Số lần", "Tổng TB (s)", "Nhanh nhất - chậm nhất (s)", "Origin gửi TB", "Cùng / khác cụm TB", "Lượt hỏng TB",
	}}
	for _, key := range order {
		s := groups[key]
		n := float64(s.count)
		t.rows = append(t.rows, []string{
			s.example.modeText(), fmt.Sprint(key.members), mibText(key.bytes), s.example.throttleText(), fmt.Sprint(s.count),
			fmt.Sprintf("%.1f", float64(s.total)/n/1000),
			fmt.Sprintf("%s - %s", seconds(s.min), seconds(s.max)),
			fmt.Sprintf("%.1f MiB", float64(s.originBytes)/n/(1<<20)),
			fmt.Sprintf("%.1f / %.1f", float64(s.sameDone)/n, float64(s.crossDone)/n),
			fmt.Sprintf("%.1f", float64(s.failed)/n),
		})
	}
	return t
}

// reportTable: một bảng, in dạng cột thẳng hàng (terminal) hoặc Markdown.
type reportTable struct {
	header []string
	rows   [][]string
}

func (t reportTable) print(w io.Writer, markdown bool) {
	if markdown {
		fmt.Fprintln(w, "| "+strings.Join(t.header, " | ")+" |")
		fmt.Fprintln(w, "|"+strings.Repeat("---|", len(t.header)))
		for _, row := range t.rows {
			fmt.Fprintln(w, "| "+strings.Join(row, " | ")+" |")
		}
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(t.header, "\t"))
	for _, row := range t.rows {
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	tw.Flush()
}
