package group

import (
	"bytes"
	"context"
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
	members   int
	out       io.Writer // nil: origin in vào buffer (in ra khi lỗi), member bỏ đi
}

type testGroupRun struct {
	origin  *OriginResult
	outDirs []string
	sha     string
}

// runTestGroup chạy relay + origin + các member, chờ cả nhóm xong.
func runTestGroup(t *testing.T, opts testGroupOptions) testGroupRun {
	t.Helper()
	relay := startTestRelay(t, opts.relayPass)
	source, sha := writeRandomFile(t, t.TempDir(), "phim.bin", 1<<20)

	var originBuffer bytes.Buffer
	originOut, memberOut := io.Writer(&originBuffer), io.Discard
	if opts.out != nil {
		originOut, memberOut = opts.out, opts.out
	}
	origin, err := NewOrigin(OriginConfig{
		RelayAddress: relay, RelayPassword: opts.relayPass, FilePath: source,
		Expect: opts.members, Mode: opts.mode, Out: originOut,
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

	outDirs := make([]string, opts.members)
	memberErrs := make(chan error, opts.members)
	for i := range opts.members {
		outDirs[i] = t.TempDir()
		go func() {
			_, err := RunMember(ctx, MemberConfig{
				RelayAddress: relay, RelayPassword: opts.relayPass, Code: origin.Code(),
				OutDir: outDirs[i], Name: fmt.Sprintf("may-%d", i+1), Out: memberOut,
			})
			memberErrs <- err
		}()
	}

	got := <-originDone
	if got.err != nil {
		t.Fatalf("origin lỗi: %v\n--- màn hình origin ---\n%s", got.err, originBuffer.String())
	}
	for range opts.members {
		if err := <-memberErrs; err != nil {
			t.Fatalf("member lỗi: %v\n--- màn hình origin ---\n%s", err, originBuffer.String())
		}
	}
	t.Logf("--- màn hình origin ---\n%s", originBuffer.String())
	return testGroupRun{origin: got.result, outDirs: outDirs, sha: sha}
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
	if len(secrets) < 3 { // ít nhất 2 code croc + mật khẩu relay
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
	t.Logf("số bí mật (code croc từng lượt + mật khẩu relay) xuất hiện trên màn hình: %d/%d", leaked, len(secrets))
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

	run := runTestGroup(t, testGroupOptions{relayPass: relayPass, mode: modePar, members: 2, out: os.Stdout})
	checkAllReceived(t, run)

	mu.Lock()
	secrets := append(append([]string{}, codes...), relayPass)
	mu.Unlock()
	if err := os.WriteFile(os.Getenv("GROUP_SECRETS_FILE"), []byte(strings.Join(secrets, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}
