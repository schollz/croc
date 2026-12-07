package group

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// testGroupOptions mô tả một lần chạy thử cả nhóm trong cùng tiến trình.
type testGroupOptions struct {
	relayPass string
	mode      string
	slots     int
	members   int
	fileSize  int    // mặc định 1 MiB
	throttle  string // --throttleUpload của origin (áp dụng cho mọi máy)
	// throttleScope: --throttle-scope ("" = mặc định all).
	throttleScope string
	// names: --name của từng member (mặc định may-1, may-2...).
	names []string
	// corruptFirst: member thứ nhất vào nhóm trước những người khác và GIAN LẬN
	// khi gửi tiếp (sửa 1 byte), giống bài demo ở mục 10 của brief.
	corruptFirst bool
	// dropFirstSender: member đầu tiên bắt đầu gửi tiếp sẽ "rớt mạng" (dừng hẳn)
	// sau 700 ms, giữa lúc đang gửi.
	dropFirstSender bool
	out             io.Writer // nil: origin in vào buffer (in ra khi lỗi), member bỏ đi
}

type testGroupRun struct {
	origin   *OriginResult
	outDirs  []string
	sha      string
	screen   string // màn hình của origin (khi opts.out == nil)
	probeKey string // khóa probe (hex), để test kiểm tra không lộ ra màn hình
	dropped  string // tên member đã bị cho rớt mạng (dropFirstSender)
	code     string // mã nhóm, để test kiểm tra không có trong log
}

// runTestGroup chạy relay + origin + các member, chờ cả nhóm xong.
func runTestGroup(t *testing.T, opts testGroupOptions) testGroupRun {
	t.Helper()
	relay := startTestRelay(t, opts.relayPass)
	size := opts.fileSize
	if size == 0 {
		size = 1 << 20
	}
	source, sha := writeRandomFile(t, t.TempDir(), "phim.bin", size)

	var originBuffer bytes.Buffer
	originOut, memberOut := io.Writer(&originBuffer), io.Discard
	if opts.out != nil {
		originOut, memberOut = opts.out, opts.out
	}
	origin, err := NewOrigin(OriginConfig{
		RelayAddress: relay, RelayPassword: opts.relayPass, FilePath: source,
		Expect: opts.members, Mode: opts.mode, Slots: opts.slots, ThrottleUpload: opts.throttle,
		ThrottleScope: opts.throttleScope, Out: originOut, LogDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	type originResult struct {
		result *OriginResult
		err    error
	}
	originDone := make(chan originResult, 1)
	go func() {
		result, err := origin.Run(ctx)
		originDone <- originResult{result, err}
	}()
	// Như ngoài đời: member chỉ chạy sau khi origin đã in mã nhóm, tức là origin
	// đã kịp mở các room chờ. Không chờ thì member có thể vào room trống trước
	// origin và phải dò lại sau joinRetryEvery (5 s), làm test chậm.
	time.Sleep(300 * time.Millisecond)

	// Mỗi member có context riêng để test có thể cho một máy "rớt mạng".
	var dropMu sync.Mutex
	stopMember := map[string]context.CancelFunc{}
	dropped := ""
	if opts.dropFirstSender {
		memberSendHook = func(name string) {
			dropMu.Lock()
			defer dropMu.Unlock()
			if dropped != "" {
				return
			}
			if stop := stopMember[name]; stop != nil {
				dropped = name
				time.AfterFunc(700*time.Millisecond, stop)
			}
		}
		t.Cleanup(func() { memberSendHook = nil })
	}

	type memberDone struct {
		name string
		err  error
	}
	outDirs := make([]string, opts.members)
	memberErrs := make(chan memberDone, opts.members)
	for i := range opts.members {
		outDirs[i] = t.TempDir()
		cheater := opts.corruptFirst && i == 0
		name := fmt.Sprintf("may-%d", i+1)
		if i < len(opts.names) {
			name = opts.names[i]
		}
		memberCtx, stop := context.WithCancel(ctx)
		dropMu.Lock()
		stopMember[name] = stop
		dropMu.Unlock()
		go func() {
			defer stop()
			_, err := RunMember(memberCtx, MemberConfig{
				RelayAddress: relay, RelayPassword: opts.relayPass, Code: origin.Code(),
				OutDir: outDirs[i], Name: name, Out: memberOut,
				CorruptForward: cheater,
			})
			memberErrs <- memberDone{name, err}
		}()
		if cheater {
			// Cho máy gian lận vào nhóm trước hẳn, để nó là người nhận đầu tiên
			// và vì thế là member đầu tiên được giao gửi tiếp.
			time.Sleep(1500 * time.Millisecond)
		}
	}

	got := <-originDone
	if got.err != nil {
		t.Fatalf("origin lỗi: %v\n--- màn hình origin ---\n%s", got.err, originBuffer.String())
	}
	for range opts.members {
		done := <-memberErrs
		dropMu.Lock()
		wasDropped := done.name == dropped
		dropMu.Unlock()
		if done.err != nil && !wasDropped {
			t.Fatalf("member %s lỗi: %v\n--- màn hình origin ---\n%s", done.name, done.err, originBuffer.String())
		}
	}
	t.Logf("--- màn hình origin ---\n%s", originBuffer.String())
	return testGroupRun{
		origin: got.result, outDirs: outDirs, sha: sha, screen: originBuffer.String(),
		probeKey: hex.EncodeToString(origin.probeKey), dropped: dropped, code: origin.Code(),
	}
}

// checkAllReceived: mọi member đều "done" và file trên đĩa đúng SHA-256.
func checkAllReceived(t *testing.T, run testGroupRun) {
	t.Helper()
	if len(run.origin.Members) != len(run.outDirs) {
		t.Fatalf("origin thấy %d member, mong đợi %d", len(run.origin.Members), len(run.outDirs))
	}
	for _, m := range run.origin.Members {
		if m.Status != statusDone {
			t.Errorf("member #%d %s: trạng thái %s", m.ID, m.Name, m.Status)
		}
	}
	for _, dir := range run.outDirs {
		sha, _, err := fileSHA256(filepath.Join(dir, "phim.bin"))
		if err != nil || sha != run.sha {
			t.Errorf("file trong %s: SHA-256 %s, lỗi %v", dir, sha, err)
		}
		// Thư mục tạm phải được dọn sạch.
		if _, err := os.Stat(filepath.Join(dir, tempDirName)); err == nil {
			t.Errorf("còn sót thư mục tạm trong %s", dir)
		}
	}
}

func TestGroupParallelThreeMembers(t *testing.T) {
	run := runTestGroup(t, testGroupOptions{relayPass: testRelayPass, mode: modePar, members: 3})
	checkAllReceived(t, run)
	if run.origin.MaxConcurrent != 3 {
		t.Errorf("par: origin gửi cùng lúc tối đa %d lượt, mong đợi 3", run.origin.MaxConcurrent)
	}
	for _, m := range run.origin.Members {
		if m.Route != routeLAN || m.Attempts != 1 {
			t.Errorf("member #%d: đường %s, %d lần thử; mong đợi lan, 1 lần", m.ID, m.Route, m.Attempts)
		}
	}
}

func TestGroupSequentialThreeMembers(t *testing.T) {
	run := runTestGroup(t, testGroupOptions{relayPass: testRelayPass, mode: modeSeq, members: 3})
	checkAllReceived(t, run)
	if run.origin.MaxConcurrent != 1 {
		t.Errorf("seq: origin gửi cùng lúc tối đa %d lượt, mong đợi 1", run.origin.MaxConcurrent)
	}
}

// TestGroupP2PForwarding: chế độ p2p, mỗi nguồn gửi 1 lượt một lúc. Origin chỉ
// gửi cho người đầu tiên; người đó nhận xong phải được giao gửi tiếp (mục 7:
// ưu tiên nguồn không phải origin). Tiêu chí GĐ2: có người nhận file từ một
// người nhận khác.
func TestGroupP2PForwarding(t *testing.T) {
	run := runTestGroup(t, testGroupOptions{relayPass: testRelayPass, mode: modeP2P, slots: 1, members: 3})
	checkAllReceived(t, run)
	if run.origin.MemberSent < 1 {
		t.Fatalf("không ai nhận từ member khác: origin gửi %d, member gửi %d", run.origin.OriginSent, run.origin.MemberSent)
	}
	fromMember := 0
	for _, m := range run.origin.Members {
		if m.From != "origin" {
			fromMember++
		}
	}
	if fromMember != run.origin.MemberSent || run.origin.OriginSent+run.origin.MemberSent != 3 {
		t.Fatalf("thống kê sai: %+v", run.origin)
	}
	if run.origin.MaxConcurrent != 1 {
		t.Errorf("p2p slots 1: origin gửi cùng lúc %d lượt, mong đợi 1", run.origin.MaxConcurrent)
	}

	// Log JSONL (mục 8) và bảng của `croc group report` đọc từ log đó.
	checkEventLog(t, run, map[string]int{
		logGroupCreated: 1, logMemberJoined: 3, logClusterFormed: 1, logGroupStarted: 1,
		logAssign: 3, logSenderReady: 3, logTransferDone: 3, logGroupFinished: 1,
	})
	var report bytes.Buffer
	if err := Report(&report, []string{run.origin.LogPath}, ReportOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Logf("--- croc group report ---\n%s", report.String())
	wantTotal := fmt.Sprintf("%.1f", float64(run.origin.Total.Milliseconds())/1000)
	wants := []string{run.origin.GroupID, "p2p", wantTotal, "may-1", "may-2", "may-3"}
	for _, m := range run.origin.Members {
		wants = append(wants, m.From) // "origin" hoặc "#k may-x" (thứ tự vào nhóm mỗi lần một khác)
	}
	for _, want := range wants {
		if !strings.Contains(report.String(), want) {
			t.Errorf("report thiếu %q", want)
		}
	}
}

// TestGroupCorruptSourceIsBanned: bài demo ở mục 10 của brief. Member #1 nhận
// đúng nhưng khi gửi tiếp thì cố ý sửa 1 byte. Bên nhận phải phát hiện sai
// SHA-256, origin phải cấm #1 làm nguồn, và người bị gửi sai phải nhận lại
// được file đúng từ nguồn khác.
func TestGroupCorruptSourceIsBanned(t *testing.T) {
	run := runTestGroup(t, testGroupOptions{
		relayPass: testRelayPass, mode: modeP2P, slots: 1, members: 3, corruptFirst: true,
	})
	checkAllReceived(t, run) // mọi người vẫn có file ĐÚNG
	cheater := run.origin.Members[0]
	if cheater.Name != "may-1" || !cheater.Banned {
		t.Fatalf("máy gian lận may-1 phải bị cấm: %+v", cheater)
	}
	if cheater.Sent != 0 {
		t.Errorf("máy gian lận không được tính là đã gửi thành công: %+v", cheater)
	}
	if cheater.SendFailed < 1 {
		t.Errorf("lượt gửi sai của máy gian lận phải được tính vào SendFailed: %+v", cheater)
	}
	if !strings.Contains(run.screen, "Gửi tiếp hỏng") || !strings.Contains(run.screen, "(bị cấm gửi)") {
		t.Errorf("bảng cuối phải có cột \"Gửi tiếp hỏng\" và ghi máy bị cấm:\n%s", run.screen)
	}
	retried := false
	for _, m := range run.origin.Members[1:] {
		if m.From == "#1 may-1" {
			t.Errorf("#%d nhận file từ máy gian lận mà không bị phát hiện", m.ID)
		}
		if m.Attempts > 1 {
			retried = true
		}
	}
	if !retried {
		t.Error("không ai phải nhận lại, tức là máy gian lận chưa từng được giao gửi tiếp")
	}
	events := checkEventLog(t, run, map[string]int{logTransferFailed: 1, logHolderBanned: 1, logTransferDone: 3})
	mismatch := false
	for _, event := range events {
		if event["event"] == logTransferFailed && event["reason"] == reasonHashMismatch && event["next"] == "retry" {
			mismatch = true
		}
	}
	if !mismatch {
		t.Error("log thiếu transfer_failed với reason hash_mismatch và next retry")
	}
}

// TestGroupThrottleIsPerMachine: --throttleUpload 512k ở chế độ par với 2
// member. Hai lượt của origin DÙNG CHUNG một bộ giới hạn, nên 2 × 1 MiB phải
// mất ít nhất (2048 − 512) KiB ÷ 512 KiB/s = 3 s (512 KiB là lượng "burst"
// cho phép gửi ngay lúc đầu). Nếu mỗi lượt có giới hạn riêng thì chỉ mất 1 s.
func TestGroupThrottleIsPerMachine(t *testing.T) {
	run := runTestGroup(t, testGroupOptions{relayPass: testRelayPass, mode: modePar, members: 2, throttle: "512k"})
	checkAllReceived(t, run)
	if run.origin.Total < 2500*time.Millisecond {
		t.Fatalf("2 lượt dùng chung giới hạn 512k chỉ mất %v; mong đợi ít nhất khoảng 3 s", run.origin.Total)
	}
}

// TestGroupSequentialThrottleKeepsSpeed: chế độ seq với giới hạn 512k, 3 lượt
// origin gửi nối tiếp nhau, đúng đường đi đã bị chậm khoảng 3 lần ở lượt thứ
// hai trong buổi thử thật (BAO_CAO_THU_G1_G3.md, mục 3.1). Mỗi lượt 1,5 MiB
// không được lâu hơn 1,5 MiB ÷ 512 KiB/s = 3 s (cộng 15% và 1,2 s bắt tay).
// Lượt 1 bắt đầu với xô vé đầy nên nhanh hơn; lượt 2, 3 bắt đầu với xô gần
// cạn nên gần đúng 3 s.
func TestGroupSequentialThrottleKeepsSpeed(t *testing.T) {
	const size = 1536 << 10
	run := runTestGroup(t, testGroupOptions{
		relayPass: testRelayPass, mode: modeSeq, members: 3, fileSize: size, throttle: "512k",
	})
	checkAllReceived(t, run)
	ideal := time.Duration(size) * time.Second / (512 << 10) // 1,5 MiB ÷ 512 KiB/s = 3 s
	limit := ideal*115/100 + 1200*time.Millisecond
	for _, m := range run.origin.Members {
		t.Logf("#%d %s: lượt mất %v (chờ %v mới có byte đầu tiên)", m.ID, m.Name, m.TransferTime, m.WaitTime)
		if m.TransferTime <= 0 || m.TransferTime > limit {
			t.Errorf("#%d %s: lượt mất %v, giới hạn 512k cho phép tối đa khoảng %v", m.ID, m.Name, m.TransferTime, limit)
		}
	}
}

// TestGroupLANFallsBackToRelay kiểm tra D8: lượt đi thẳng LAN không nối được
// thì lượt đó hỏng, và lần giao lại phải đi qua relay chung.
func TestGroupLANFallsBackToRelay(t *testing.T) {
	original := senderLANAddress
	// Cổng 1 trên 127.0.0.1 không có ai nghe → bên nhận bị từ chối ngay.
	senderLANAddress = func(string, string) string { return "127.0.0.1:1" }
	t.Cleanup(func() { senderLANAddress = original })

	run := runTestGroup(t, testGroupOptions{relayPass: testRelayPass, mode: modePar, members: 1})
	checkAllReceived(t, run)
	m := run.origin.Members[0]
	if m.Attempts != 2 || m.Route != routeRelay {
		t.Fatalf("mong đợi 2 lần thử và lần thành công đi relay; được %d lần, đường %s", m.Attempts, m.Route)
	}
	if run.origin.OriginFailed != 1 || run.origin.OriginSent != 1 {
		t.Errorf("origin: mong đợi 1 lượt hỏng + 1 lượt xong; được %d hỏng, %d xong", run.origin.OriginFailed, run.origin.OriginSent)
	}
}

// TestGroupThrottleScope: p2p với 2 member, file 2 MiB, giới hạn 512k. Origin
// gửi cho người thứ nhất, người đó gửi tiếp cho người thứ hai.
//   - scope all: lượt gửi tiếp cũng bị giới hạn → ít nhất (2048 − 512) KiB ÷
//     512 KiB/s = 3 s (512 KiB là burst của xô vé lúc đầy).
//   - scope origin: lượt gửi tiếp không bị giới hạn → dưới 2 s trên 1 máy.
//
// Lượt của origin thì luôn bị giới hạn (≥ 3 s) ở cả hai trường hợp.
func TestGroupThrottleScope(t *testing.T) {
	for _, tc := range []struct {
		scope            string
		forwardThrottled bool
	}{
		{throttleAll, true},
		{throttleOriginOnly, false},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			run := runTestGroup(t, testGroupOptions{
				relayPass: testRelayPass, mode: modeP2P, slots: 1, members: 2,
				fileSize: 2 << 20, throttle: "512k", throttleScope: tc.scope,
			})
			checkAllReceived(t, run)
			if run.origin.OriginSent != 1 || run.origin.MemberSent != 1 {
				t.Fatalf("mong đợi origin gửi 1 lượt, member gửi tiếp 1 lượt: %+v", run.origin)
			}
			for _, m := range run.origin.Members {
				throttled := m.From == "origin" || tc.forwardThrottled
				t.Logf("#%d %s nhận từ %s: %v (bị giới hạn: %v)", m.ID, m.Name, m.From, m.TransferTime, throttled)
				switch {
				case throttled && m.TransferTime < 2500*time.Millisecond:
					t.Errorf("#%d nhận từ %s mất %v: phải bị giới hạn 512k (≥ 3 s)", m.ID, m.From, m.TransferTime)
				case !throttled && m.TransferTime > 2*time.Second:
					t.Errorf("#%d nhận từ %s mất %v: --throttle-scope origin thì gửi tiếp không bị giới hạn", m.ID, m.From, m.TransferTime)
				}
			}
			wantLine := map[string]string{throttleAll: "VÀ mọi thành viên", throttleOriginOnly: "CHỈ cho origin"}[tc.scope]
			if !strings.Contains(run.screen, wantLine) {
				t.Errorf("dòng giới hạn của origin phải có %q:\n%s", wantLine, run.screen)
			}
		})
	}
}

// TestGroupTwoClusters giả lập trên MỘT máy hai mạng LAN khác nhau:
//
//	cụm A: origin, may-a1, may-a2       cụm B: may-b1, may-b2
//
// Probe giữa hai cụm bị chặn (hook probeBlocked, giống client isolation hay
// hai wifi khác nhau). Mong đợi:
//   - origin chia đúng 2 cụm;
//   - lượt trong cùng cụm đi "lan", lượt khác cụm đi "relay" NGAY LẦN ĐẦU (không
//     tốn một lần thử đi thẳng rồi hỏng như cách đoán /24 của GĐ2);
//   - cụm B có ít nhất một lượt khác cụm (lúc đầu B chưa có nguồn nào).
//
// Chạy riêng để xem màn hình origin: go test -run TestGroupTwoClusters -v ./src/group
func TestGroupTwoClusters(t *testing.T) {
	clusterOfName := func(name string) string {
		switch {
		case name == "origin":
			return "A"
		case strings.Contains(name, "may-a"):
			return "A"
		default:
			return "B"
		}
	}
	probeBlocked = func(from, to string) bool { return clusterOfName(from) != clusterOfName(to) }
	t.Cleanup(func() { probeBlocked = nil })

	run := runTestGroup(t, testGroupOptions{
		relayPass: testRelayPass, mode: modeP2P, slots: 1, members: 4,
		names: []string{"may-a1", "may-a2", "may-b1", "may-b2"},
	})
	checkAllReceived(t, run)
	crossCluster := 0
	for _, m := range run.origin.Members {
		if m.Cluster != clusterOfName(m.Name) {
			t.Errorf("#%d %s: cụm %q, mong đợi %q", m.ID, m.Name, m.Cluster, clusterOfName(m.Name))
		}
		same := clusterOfName(m.From) == clusterOfName(m.Name)
		wantRoute := map[bool]string{true: routeLAN, false: routeRelay}[same]
		if m.Route != wantRoute || m.Attempts != 1 {
			t.Errorf("#%d %s nhận từ %s: đường %s, %d lần thử; mong đợi %s, 1 lần", m.ID, m.Name, m.From, m.Route, m.Attempts, wantRoute)
		}
		if !same {
			crossCluster++
		}
	}
	if crossCluster == 0 {
		t.Error("cụm B phải có ít nhất một lượt nhận từ cụm A qua relay")
	}
	for _, want := range []string{"Cụm LAN (theo probe): A = origin", "vì probe cho thấy không nối thẳng được"} {
		if !strings.Contains(run.screen, want) {
			t.Errorf("màn hình origin thiếu %q", want)
		}
	}
}

// TestGroupSourceDropsWhileForwarding: một member đang gửi tiếp thì rớt mạng
// (dừng hẳn). Origin phải phát hiện, hủy lượt đó, và giao lại người nhận cho
// nguồn khác; cả nhóm vẫn xong. (Mục 7: "thành viên rớt thì hủy các lượt liên quan".)
func TestGroupSourceDropsWhileForwarding(t *testing.T) {
	run := runTestGroup(t, testGroupOptions{
		relayPass: testRelayPass, mode: modeP2P, slots: 1, members: 3,
		fileSize: 2 << 20, throttle: "512k", dropFirstSender: true,
	})
	if run.dropped == "" {
		t.Fatal("không member nào được giao gửi tiếp, test chưa thử được trường hợp rớt mạng")
	}
	checkAllReceived(t, run) // máy rớt đã nhận đủ trước khi rớt, nên cũng "done"
	retried := false
	for _, m := range run.origin.Members {
		if strings.HasSuffix(m.From, " "+run.dropped) {
			t.Errorf("#%d %s nhận từ máy đã rớt %s", m.ID, m.Name, run.dropped)
		}
		if m.Attempts >= 2 {
			retried = true
		}
	}
	if !retried {
		t.Error("người đang nhận từ máy rớt phải được giao lại (Số lần thử ≥ 2)")
	}
	if !strings.Contains(run.screen, "mất kết nối") || !strings.Contains(run.screen, "offline") {
		t.Errorf("origin phải báo máy rớt và lượt hỏng vì offline:\n%s", run.screen)
	}
}

// TestGroupDuplicateNames: 3 member cùng --name. Origin phải cảnh báo và đặt
// tên khác nhau (may-x, may-x-2, may-x-3) để bảng cuối và log không lẫn máy.
func TestGroupDuplicateNames(t *testing.T) {
	run := runTestGroup(t, testGroupOptions{
		relayPass: testRelayPass, mode: modePar, members: 3, fileSize: 64 << 10,
		names: []string{"may-x", "may-x", "may-x"},
	})
	checkAllReceived(t, run)
	got := map[string]bool{}
	for _, m := range run.origin.Members {
		got[m.Name] = true
	}
	for _, want := range []string{"may-x", "may-x-2", "may-x-3"} {
		if !got[want] {
			t.Errorf("thiếu tên %q; các tên: %v", want, got)
		}
	}
	if n := strings.Count(run.screen, "trùng với thành viên"); n != 2 {
		t.Errorf("origin phải cảnh báo trùng tên 2 lần, được %d:\n%s", n, run.screen)
	}
}

func TestGroupMemberWithWrongCode(t *testing.T) {
	relay := startTestRelay(t, testRelayPass)
	source, _ := writeRandomFile(t, t.TempDir(), "phim.bin", 1024)
	var originOut bytes.Buffer
	origin, err := NewOrigin(OriginConfig{
		RelayAddress: relay, RelayPassword: testRelayPass, FilePath: source,
		Expect: 1, Mode: modePar, Out: &originOut,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	originDone := make(chan error, 1)
	go func() {
		_, err := origin.Run(ctx)
		originDone <- err
	}()

	// Giữ 2 từ đầu (vào đúng room), đổi 2 từ cuối (sai mật khẩu PAKE).
	parsed, _ := parseGroupCode(origin.Code())
	wrongPAKE := "acorn-acre"
	if parsed.pakeWords == wrongPAKE {
		wrongPAKE = "ahead-alien"
	}
	_, err = RunMember(ctx, MemberConfig{
		RelayAddress: relay, RelayPassword: testRelayPass, Code: parsed.roomWords + "-" + wrongPAKE,
		OutDir: t.TempDir(), Out: io.Discard,
	})
	if !errors.Is(err, errWrongCode) {
		t.Fatalf("member sai mã: lỗi = %v, mong đợi errWrongCode", err)
	}
	// Origin phát hiện sai mã gần như cùng lúc member nhận lỗi; chờ một chút để
	// origin kịp in cảnh báo rồi mới dừng nó.
	time.Sleep(500 * time.Millisecond)
	cancel()
	<-originDone
	if !strings.Contains(originOut.String(), "sai mã") {
		t.Errorf("origin không báo có máy sai mã:\n%s", originOut.String())
	}
}

// TestGroupNoSecretsOnScreen chạy cả nhóm trong một TIẾN TRÌNH CON để bắt toàn
// bộ những gì hiện ra màn hình (stdout + stderr, cả của croc lẫn của nhóm),
// rồi kiểm tra không có code croc của lượt nào và không có mật khẩu relay.
// (Mã nhóm thì được in ra, vì member cần nó để vào nhóm.)
func TestGroupNoSecretsOnScreen(t *testing.T) {
	if os.Getenv("GROUP_SECRETS_CHILD") == "1" {
		groupSecretsChild(t)
		return
	}
	secretsFile := filepath.Join(t.TempDir(), "secrets.txt")
	cmd := exec.Command(os.Args[0], "-test.run=^TestGroupNoSecretsOnScreen$", "-test.v", "-test.count=1", "-test.timeout=120s")
	cmd.Env = append(os.Environ(), "GROUP_SECRETS_CHILD=1", "GROUP_SECRETS_FILE="+secretsFile)
	output, runErr := cmd.CombinedOutput()

	data, readErr := os.ReadFile(secretsFile)
	if runErr != nil || readErr != nil {
		t.Fatalf("tiến trình con lỗi: %v / %v\n%s", runErr, readErr, output)
	}
	secrets := strings.Fields(string(data))
	if len(secrets) < 4 { // ít nhất 2 code croc + mật khẩu relay + khóa probe
		t.Fatalf("tiến trình con chỉ ghi %d bí mật", len(secrets))
	}
	if !bytes.Contains(output, []byte("Mã nhóm:")) {
		t.Fatalf("không bắt được màn hình của tiến trình con:\n%s", output)
	}
	leaked := 0
	for _, secret := range secrets {
		if bytes.Contains(output, []byte(secret)) {
			leaked++
		}
	}
	t.Logf("số bí mật (code croc từng lượt + mật khẩu relay + khóa probe) xuất hiện trên màn hình: %d/%d", leaked, len(secrets))
	if leaked > 0 {
		t.Errorf("lộ %d bí mật ra màn hình", leaked)
	}
}

func groupSecretsChild(t *testing.T) {
	const relayPass = "mat-khau-relay-rieng"
	var mu sync.Mutex
	var codes []string
	original := newTransferCode
	newTransferCode = func() (string, error) {
		code, err := original()
		mu.Lock()
		codes = append(codes, code)
		mu.Unlock()
		return code, err
	}
	defer func() { newTransferCode = original }()

	// p2p để có cả code croc gửi cho member làm NGUỒN (role send), không chỉ bên nhận.
	run := runTestGroup(t, testGroupOptions{relayPass: relayPass, mode: modeP2P, slots: 1, members: 3, out: os.Stdout})
	checkAllReceived(t, run)
	if run.origin.MemberSent < 1 {
		t.Fatal("không có lượt chuyển tiếp nào; test chưa kiểm tra code gửi cho member làm nguồn")
	}

	mu.Lock()
	secrets := append(append([]string{}, codes...), relayPass, run.probeKey)
	mu.Unlock()

	// File log không được chứa bí mật nào, kể cả mã nhóm (màn hình thì phải có
	// mã nhóm để đọc cho các thành viên).
	logData, err := os.ReadFile(run.origin.LogPath)
	if err != nil {
		t.Fatalf("không đọc được log: %v", err)
	}
	leakedInLog := 0
	for _, secret := range append([]string{run.code}, secrets...) {
		if bytes.Contains(logData, []byte(secret)) {
			leakedInLog++
		}
	}
	t.Logf("số bí mật (mã nhóm + code croc + mật khẩu relay + khóa probe) xuất hiện trong file log: %d/%d", leakedInLog, len(secrets)+1)
	if leakedInLog > 0 {
		t.Errorf("lộ %d bí mật vào file log", leakedInLog)
	}
	if err := os.WriteFile(os.Getenv("GROUP_SECRETS_FILE"), []byte(strings.Join(secrets, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}
