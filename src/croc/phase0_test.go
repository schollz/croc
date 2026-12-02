//go:build phase0

// File này chứa các thử nghiệm của GIAI ĐOẠN 0 (xem docs/PHASE0.md).
//
// Dòng "//go:build phase0" ở trên làm Go chỉ biên dịch file này khi có tag
// phase0. Vì vậy `go test ./...` bình thường KHÔNG chạy các thử nghiệm này.
//
// Chạy trong PowerShell, ở thư mục gốc repo:
//
//	go test -tags phase0 -run Phase0 -count=1 -v ./src/croc
//
// Tất cả chạy trên MỘT máy: relay thử nghiệm ở 127.0.0.1, còn "IP LAN" là IP
// của chính máy này. Kết quả trên mạng thật vẫn phải thử bằng tay.
// Các thử nghiệm chủ yếu IN KẾT QUẢ (dòng bắt đầu bằng "KẾT QUẢ"); chỉ báo FAIL
// khi có điều chắc chắn sai (file nhận về hỏng, lộ code croc khi Quiet...).
package croc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/tcp"
	"github.com/schollz/croc/v11/src/utils"
)

const (
	// Cố ý khác mật khẩu mặc định "pass123": croc chỉ in "--pass ..." ra màn
	// hình khi mật khẩu khác mặc định (F11), nên phải dùng mật khẩu riêng.
	phase0RelayPassword = "phase0-relay-pass"
	phase0FileName      = "phase0.bin"
	phase0FileSize      = 2 << 20 // 2 MiB
)

// ===================== Các hàm dùng chung =====================

// startPhase0Relay chạy một relay croc (1 cổng điều khiển + 4 cổng dữ liệu)
// ngay trong tiến trình test, với giới hạn join giống lệnh
// `croc relay --source-join-limit 600 --room-join-limit 60`.
// Trả về địa chỉ cổng điều khiển, ví dụ "127.0.0.1:53211".
func startPhase0Relay(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	listeners := make([]net.Listener, 5)
	ports := make([]string, 5)
	for i := range listeners {
		// Cổng 0 nghĩa là để hệ điều hành tự chọn một cổng trống.
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[i] = listener
		_, ports[i], _ = net.SplitHostPort(listener.Addr().String())
	}
	// "Banner" của cổng điều khiển = danh sách cổng dữ liệu (F3).
	banner := strings.Join(ports[1:], ",")
	var wg sync.WaitGroup
	for i, listener := range listeners {
		wg.Go(func() {
			limits := tcp.WithAdmissionLimits(600, 60, time.Minute)
			if i == 0 {
				_ = tcp.RunWithListener(listener, phase0RelayPassword,
					tcp.WithCtx(ctx), tcp.WithLogLevel("error"), limits, tcp.WithBanner(banner))
				return
			}
			_ = tcp.RunWithListener(listener, phase0RelayPassword,
				tcp.WithCtx(ctx), tcp.WithLogLevel("error"), limits)
		})
	}
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return net.JoinHostPort("127.0.0.1", ports[0])
}

// phase0Code sinh code croc dạng 4 từ × 8 chữ a–z bằng crypto/rand,
// đúng dạng mục 6.3 của brief.
func phase0Code() string {
	const letters = "abcdefghijklmnopqrstuvwxyz"
	words := make([]string, 4)
	for i := range words {
		word := make([]byte, 8)
		for j := range word {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
			if err != nil {
				panic(err)
			}
			word[j] = letters[n.Int64()]
		}
		words[i] = string(word)
	}
	return strings.Join(words, "-")
}

// phase0RandomFile tạo một file ngẫu nhiên 2 MiB trong dir,
// trả về đường dẫn và SHA-256 của nó.
func phase0RandomFile(t *testing.T, dir string) (string, [32]byte) {
	t.Helper()
	data := make([]byte, phase0FileSize)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, phase0FileName)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, sha256.Sum256(data)
}

// phase0CheckFile so SHA-256 của file nhận được với giá trị mong đợi.
func phase0CheckFile(outDir string, want [32]byte) error {
	data, err := os.ReadFile(filepath.Join(outDir, phase0FileName))
	if err != nil {
		return err
	}
	if sha256.Sum256(data) != want {
		return errors.New("SHA-256 không khớp")
	}
	return nil
}

// phase0LANIP chọn một IPv4 dải private của máy này (ví dụ 192.168.1.101).
// Không có thì dùng 127.0.0.1.
func phase0LANIP() string {
	ips, _ := utils.GetLocalIPs()
	for _, text := range ips {
		ip := net.ParseIP(text)
		if ip != nil && ip.To4() != nil && ip.IsPrivate() {
			return text
		}
	}
	return "127.0.0.1"
}

// phase0SendOptions là bộ Options mà `croc group` sẽ dùng cho bên gửi
// (mục 6.4 và cuối mục 3 của brief).
func phase0SendOptions(relay, code string, quiet, local bool) Options {
	return Options{
		IsSender:         true,
		SharedSecret:     code,
		RelayAddress:     relay,
		RelayPassword:    phase0RelayPassword,
		RelayPorts:       []string{"9009", "9010", "9011", "9012", "9013"},
		NoPrompt:         true,
		DisableClipboard: true,
		NoUpdateCheck:    true,
		Transport:        TransportRelay,
		Curve:            "p256",
		HashAlgorithm:    "xxhash",
		MulticastAddress: "239.255.255.250",
		Quiet:            quiet,
		DisableLocal:     !local,
	}
}

// phase0ReceiveOptions là bộ Options cho bên nhận. Nếu ip khác rỗng, bên nhận
// nối thẳng tới local relay của bên gửi (phương án A / D8): không dùng
// multicast, không dùng relay chung.
func phase0ReceiveOptions(relay, code, outDir, ip string, quiet, local bool) Options {
	return Options{
		SharedSecret:     code,
		RelayAddress:     relay,
		RelayPassword:    phase0RelayPassword,
		NoPrompt:         true,
		Overwrite:        true,
		OutDir:           outDir,
		DisableClipboard: true,
		NoUpdateCheck:    true,
		Curve:            "p256",
		MulticastAddress: "239.255.255.250",
		IP:               ip,
		Quiet:            quiet,
		DisableLocal:     !local,
	}
}

// phase0Session là một phiên croc (gửi hoặc nhận) đang chạy nền.
type phase0Session struct {
	client  *Client
	cancel  context.CancelFunc // gọi để hủy phiên (giống group-cancel / quá deadline)
	done    chan error         // nhận kết quả của Send() hoặc Receive()
	started time.Time
}

// startPhase0Send tạo client bằng croc.NewCtx (để hủy được) rồi gọi Send nền.
func startPhase0Send(opts Options, path string) (*phase0Session, error) {
	files, folders, totalFolders, err := GetFilesInfo([]string{path}, false, false, nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	client, err := NewCtx(ctx, opts)
	if err != nil {
		cancel()
		return nil, err
	}
	s := &phase0Session{client: client, cancel: cancel, done: make(chan error, 1), started: time.Now()}
	go func() { s.done <- client.Send(files, folders, totalFolders) }()
	return s, nil
}

// startPhase0Receive tạo client bằng croc.NewCtx rồi gọi Receive nền.
func startPhase0Receive(opts Options) (*phase0Session, error) {
	ctx, cancel := context.WithCancel(context.Background())
	client, err := NewCtx(ctx, opts)
	if err != nil {
		cancel()
		return nil, err
	}
	s := &phase0Session{client: client, cancel: cancel, done: make(chan error, 1), started: time.Now()}
	go func() { s.done <- client.Receive() }()
	return s, nil
}

// waitJoined chờ tới khi bên gửi đã vào room trên relay chung. Đây đúng là
// thời điểm callback OnRelayReady (mục 6.5) sẽ được gọi sau này.
func (s *phase0Session) waitJoined(timeout time.Duration) error {
	joined := make(chan struct{})
	go func() {
		s.client.waitForExternalIP()
		close(joined)
	}()
	select {
	case <-joined:
		return nil
	case err := <-s.done:
		s.done <- err // trả lại kết quả để wait() vẫn đọc được
		return fmt.Errorf("bên gửi dừng trước khi vào relay: %v", err)
	case <-time.After(timeout):
		return errors.New("quá hạn chờ bên gửi vào relay")
	}
}

// wait chờ phiên kết thúc tối đa timeout. Quá hạn thì hủy phiên, trả hung=true.
func (s *phase0Session) wait(timeout time.Duration) (hung bool, err error) {
	select {
	case err = <-s.done:
		return false, err
	case <-time.After(timeout):
		s.cancel()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
		}
		return true, nil
	}
}

// route cho biết phiên đã nối kênh điều khiển tới địa chỉ nào, và đó có phải
// đường thẳng tới local relay của bên gửi (không qua relay chung) hay không.
func (s *phase0Session) route() (address string, direct bool) {
	address, _ = s.client.currentRelayControlRoute()
	return address, s.client.relayControlRouteIsPeerToPeer(address)
}

func phase0RouteName(direct bool) string {
	if direct {
		return "THẲNG tới local relay của bên gửi (LAN)"
	}
	return "QUA relay chung"
}

// ===================== F5: bên nhận vào room trước =====================

// TestPhase0F5ReceiverFirst thử 3 thứ tự vào room:
//   - bên gửi vào trước (như thiết kế: chỉ giao cho bên nhận sau khi bên gửi ready)
//   - bên nhận vào trước 2 s
//   - bên nhận vào trước 10 s
//
// Dự đoán từ code: 10 s → "local discovery failed"; 2 s → vẫn nhận được nhưng
// đi qua relay chung; bên gửi trước → đi thẳng.
func TestPhase0F5ReceiverFirst(t *testing.T) {
	cases := []struct {
		name          string
		receiverFirst bool
		delay         time.Duration
	}{
		{"ben-gui-vao-truoc", false, 0},
		{"ben-nhan-vao-truoc-2s", true, 2 * time.Second},
		{"ben-nhan-vao-truoc-10s", true, 10 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			relay := startPhase0Relay(t)
			src, sum := phase0RandomFile(t, t.TempDir())
			outDir := t.TempDir()
			code := phase0Code()
			sendOpts := phase0SendOptions(relay, code, true, true)
			recvOpts := phase0ReceiveOptions(relay, code, outDir, "", true, true)

			var sender, receiver *phase0Session
			var err error
			if tc.receiverFirst {
				if receiver, err = startPhase0Receive(recvOpts); err != nil {
					t.Fatal(err)
				}
				// Đợi đủ "delay" rồi bên gửi mới vào. Nếu bên nhận dừng sớm hơn thì thôi đợi.
				select {
				case doneErr := <-receiver.done:
					receiver.done <- doneErr
				case <-time.After(tc.delay):
				}
				if sender, err = startPhase0Send(sendOpts, src); err != nil {
					t.Fatal(err)
				}
			} else {
				if sender, err = startPhase0Send(sendOpts, src); err != nil {
					t.Fatal(err)
				}
				if err = sender.waitJoined(15 * time.Second); err != nil {
					t.Fatal(err)
				}
				if receiver, err = startPhase0Receive(recvOpts); err != nil {
					t.Fatal(err)
				}
			}
			defer sender.cancel()
			defer receiver.cancel()

			hung, recvErr := receiver.wait(45 * time.Second)
			seconds := time.Since(receiver.started).Seconds()
			_, direct := receiver.route()
			switch {
			case hung:
				t.Logf("KẾT QUẢ F5 [%s]: bên nhận TREO quá 45 s", tc.name)
			case recvErr != nil:
				t.Logf("KẾT QUẢ F5 [%s]: bên nhận LỖI sau %.1f s: %v", tc.name, seconds, recvErr)
			default:
				if fileErr := phase0CheckFile(outDir, sum); fileErr != nil {
					t.Errorf("KẾT QUẢ F5 [%s]: nhận xong nhưng file sai: %v", tc.name, fileErr)
					return
				}
				t.Logf("KẾT QUẢ F5 [%s]: nhận OK sau %.1f s (tính từ lúc bên nhận bắt đầu), SHA-256 khớp, đường đi: %s",
					tc.name, seconds, phase0RouteName(direct))
			}
		})
	}
}

// ===================== F11: nhiều Client song song trong 1 tiến trình =====================

// TestPhase0F11ParallelClients chạy 3 cặp gửi–nhận SONG SONG trong cùng một
// tiến trình và kiểm tra:
//  1. cả 3 cặp nhận đủ file, SHA-256 khớp;
//  2. code croc và mật khẩu relay có xuất hiện trên màn hình (stdout/stderr) không.
//
// Để bắt được MỌI thứ in ra màn hình (kể cả của croc), test tự chạy lại chính
// nó thành một tiến trình con và đọc toàn bộ đầu ra của tiến trình con đó.
// Tiến trình con ghi các bí mật vào một file riêng để tiến trình cha so sánh.
func TestPhase0F11ParallelClients(t *testing.T) {
	if os.Getenv("PHASE0_F11_CHILD") == "1" {
		phase0F11Child(t)
		return
	}
	runs := []struct {
		name  string
		route string // "lan": bên nhận nối thẳng bằng IP (D8); "relay": tắt local, chỉ qua relay
		quiet bool
	}{
		{"quiet-false-lan", "lan", false},
		{"quiet-true-lan", "lan", true},
		{"quiet-true-relay", "relay", true},
	}
	for _, run := range runs {
		t.Run(run.name, func(t *testing.T) {
			secretsFile := filepath.Join(t.TempDir(), "secrets.txt")
			cmd := exec.Command(os.Args[0], "-test.run=^TestPhase0F11ParallelClients$", "-test.v", "-test.count=1", "-test.timeout=240s")
			quiet := "0"
			if run.quiet {
				quiet = "1"
			}
			cmd.Env = append(os.Environ(),
				"PHASE0_F11_CHILD=1", "PHASE0_QUIET="+quiet, "PHASE0_ROUTE="+run.route,
				"PHASE0_SECRETS_FILE="+secretsFile)
			output, runErr := cmd.CombinedOutput()

			secretsData, readErr := os.ReadFile(secretsFile)
			if readErr != nil {
				t.Fatalf("tiến trình con không ghi file bí mật: %v (lỗi chạy: %v)", readErr, runErr)
			}
			var secrets []string
			for _, line := range strings.Split(string(secretsData), "\n") {
				if line = strings.TrimSpace(line); line != "" {
					secrets = append(secrets, line)
				}
			}
			leaked := 0
			masked := string(output)
			for _, secret := range secrets {
				if bytes.Contains(output, []byte(secret)) {
					leaked++
				}
				masked = strings.ReplaceAll(masked, secret, "<BÍ-MẬT>")
			}
			// In lại các dòng kết quả của tiến trình con (đã che bí mật).
			for _, line := range strings.Split(masked, "\n") {
				if strings.Contains(line, "cặp") || strings.Contains(line, "FAIL") || strings.Contains(line, "panic") {
					t.Log("  [con] " + strings.TrimSpace(line))
				}
			}
			if runErr != nil {
				t.Fatalf("tiến trình con lỗi: %v", runErr)
			}
			t.Logf("KẾT QUẢ F11 [%s]: 3 cặp song song chạy xong; số bí mật (3 code croc + mật khẩu relay) xuất hiện trên màn hình: %d/%d",
				run.name, leaked, len(secrets))
			if run.quiet && leaked > 0 {
				t.Errorf("Quiet=true mà vẫn lộ %d bí mật ra màn hình", leaked)
			}
		})
	}
}

// phase0F11Child là phần chạy trong tiến trình con của TestPhase0F11ParallelClients.
func phase0F11Child(t *testing.T) {
	quiet := os.Getenv("PHASE0_QUIET") == "1"
	lan := os.Getenv("PHASE0_ROUTE") == "lan"
	relay := startPhase0Relay(t)

	const pairs = 3
	codes := make([]string, pairs)
	sources := make([]string, pairs)
	sums := make([][32]byte, pairs)
	outDirs := make([]string, pairs)
	for i := range pairs {
		codes[i] = phase0Code()
		sources[i], sums[i] = phase0RandomFile(t, t.TempDir())
		outDirs[i] = t.TempDir()
	}
	// Ghi bí mật ra file (KHÔNG in ra màn hình) để tiến trình cha so sánh.
	secrets := append(append([]string{}, codes...), phase0RelayPassword)
	if err := os.WriteFile(os.Getenv("PHASE0_SECRETS_FILE"), []byte(strings.Join(secrets, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}

	summaries := make([]string, pairs)
	errs := make([]error, pairs)
	var wg sync.WaitGroup
	for i := range pairs {
		wg.Go(func() {
			summaries[i], errs[i] = phase0RunPair(relay, codes[i], sources[i], sums[i], outDirs[i], lan, quiet)
		})
	}
	wg.Wait()
	for i := range pairs {
		if errs[i] != nil {
			t.Errorf("cặp %d: LỖI: %v", i+1, errs[i])
			continue
		}
		t.Logf("cặp %d: %s", i+1, summaries[i])
	}
}

// phase0RunPair chạy một cặp gửi–nhận theo đúng trình tự của `croc group`:
// bên gửi vào relay trước, rồi bên nhận mới bắt đầu.
func phase0RunPair(relay, code, src string, sum [32]byte, outDir string, lan, quiet bool) (string, error) {
	sender, err := startPhase0Send(phase0SendOptions(relay, code, quiet, lan), src)
	if err != nil {
		return "", fmt.Errorf("tạo bên gửi: %w", err)
	}
	defer sender.cancel()
	if err = sender.waitJoined(15 * time.Second); err != nil {
		return "", err
	}
	ip := ""
	if lan {
		ip = net.JoinHostPort(phase0LANIP(), sender.client.localRelayPort)
	}
	receiver, err := startPhase0Receive(phase0ReceiveOptions(relay, code, outDir, ip, quiet, lan))
	if err != nil {
		return "", fmt.Errorf("tạo bên nhận: %w", err)
	}
	defer receiver.cancel()
	if hung, recvErr := receiver.wait(60 * time.Second); hung || recvErr != nil {
		return "", fmt.Errorf("bên nhận: treo=%v, lỗi=%v", hung, recvErr)
	}
	if hung, sendErr := sender.wait(15 * time.Second); hung || sendErr != nil {
		return "", fmt.Errorf("bên gửi: treo=%v, lỗi=%v", hung, sendErr)
	}
	if err = phase0CheckFile(outDir, sum); err != nil {
		return "", err
	}
	_, direct := receiver.route()
	return fmt.Sprintf("nhận đủ, SHA-256 khớp, %.1f s, đường đi: %s, cổng local relay bên gửi: %s",
		time.Since(receiver.started).Seconds(), phase0RouteName(direct), sender.client.localRelayPort), nil
}

// ===================== F12: 2 bên gửi cùng lúc trong 1 LAN =====================

// TestPhase0F12TwoSendersSameLAN: 2 bên gửi chạy cùng lúc (cả hai đều phát
// multicast), rồi 2 bên nhận bắt đầu cùng lúc KHÔNG đặt IP (như croc thường).
// Đếm số lần bên nhận vào nhầm local relay của cặp kia và bị treo.
func TestPhase0F12TwoSendersSameLAN(t *testing.T) {
	relay := startPhase0Relay(t)
	const rounds = 5
	tally := map[string]int{}
	for round := 1; round <= rounds; round++ {
		for i, outcome := range phase0F12Round(t, relay, false) {
			tally[outcome]++
			t.Logf("vòng %d, bên nhận %d: %s", round, i+1, outcome)
		}
	}
	t.Logf("KẾT QUẢ F12 (KHÔNG đặt IP, %d vòng × 2 bên nhận): %v", rounds, tally)
}

// TestPhase0F12FixWithIP: như trên nhưng bên nhận đặt Options.IP =
// "<IP LAN>:<cổng local relay của đúng bên gửi>" (phương án A / D8).
// Mong đợi: lần nào cũng đúng cặp và đi thẳng.
func TestPhase0F12FixWithIP(t *testing.T) {
	relay := startPhase0Relay(t)
	const rounds = 3
	tally := map[string]int{}
	for round := 1; round <= rounds; round++ {
		for i, outcome := range phase0F12Round(t, relay, true) {
			tally[outcome]++
			t.Logf("vòng %d, bên nhận %d: %s", round, i+1, outcome)
		}
	}
	t.Logf("KẾT QUẢ F12-A (CÓ đặt IP, %d vòng × 2 bên nhận): %v", rounds, tally)
	if tally[phase0OutcomeDirect] != rounds*2 {
		t.Errorf("phương án A chưa ổn: %v", tally)
	}
}

const (
	phase0OutcomeDirect = "OK, đi thẳng LAN"
	phase0OutcomeRelay  = "OK, qua relay chung"
	phase0OutcomeWrong  = "TREO: vào nhầm local relay của cặp kia"
	phase0OutcomeHung   = "TREO (lý do khác)"
	phase0OutcomeBad    = "SAI FILE"
)

// phase0F12Round chạy 1 vòng: 2 bên gửi, rồi 2 bên nhận cùng lúc.
func phase0F12Round(t *testing.T, relay string, useIP bool) []string {
	t.Helper()
	return phase0F12RoundWithReceiverRelay(t, relay, relay, useIP)
}

// phase0F12RoundWithReceiverRelay giống phase0F12Round nhưng cho bên nhận đi
// tới relay qua địa chỉ receiverRelay (có thể là proxy làm chậm).
func phase0F12RoundWithReceiverRelay(t *testing.T, relay, receiverRelay string, useIP bool) []string {
	t.Helper()
	type pair struct {
		code, src, outDir string
		sum               [32]byte
		sender, receiver  *phase0Session
	}
	pairs := make([]*pair, 2)
	for i := range pairs {
		p := &pair{code: phase0Code(), outDir: t.TempDir()}
		p.src, p.sum = phase0RandomFile(t, t.TempDir())
		sender, err := startPhase0Send(phase0SendOptions(relay, p.code, true, true), p.src)
		if err != nil {
			t.Fatal(err)
		}
		p.sender = sender
		pairs[i] = p
	}
	defer func() {
		for _, p := range pairs {
			p.sender.cancel()
			if p.receiver != nil {
				p.receiver.cancel()
			}
		}
	}()
	for _, p := range pairs {
		if err := p.sender.waitJoined(15 * time.Second); err != nil {
			t.Fatal(err)
		}
	}
	// Cả hai bên nhận bắt đầu cùng lúc.
	for _, p := range pairs {
		ip := ""
		if useIP {
			ip = net.JoinHostPort(phase0LANIP(), p.sender.client.localRelayPort)
		}
		receiver, err := startPhase0Receive(phase0ReceiveOptions(receiverRelay, p.code, p.outDir, ip, true, true))
		if err != nil {
			t.Fatal(err)
		}
		p.receiver = receiver
	}
	outcomes := make([]string, len(pairs))
	var wg sync.WaitGroup
	for i, p := range pairs {
		other := pairs[1-i]
		wg.Go(func() {
			hung, err := p.receiver.wait(15 * time.Second)
			address, direct := p.receiver.route()
			_, port, _ := net.SplitHostPort(address)
			switch {
			case hung && port == other.sender.client.localRelayPort:
				outcomes[i] = phase0OutcomeWrong
			case hung:
				outcomes[i] = phase0OutcomeHung
			case err != nil:
				outcomes[i] = "LỖI: " + err.Error()
			case phase0CheckFile(p.outDir, p.sum) != nil:
				outcomes[i] = phase0OutcomeBad
			case direct:
				outcomes[i] = phase0OutcomeDirect
			default:
				outcomes[i] = phase0OutcomeRelay
			}
		})
	}
	wg.Wait()
	return outcomes
}

// TestPhase0F12MulticastDiscovery gọi đúng bước "dò multicast" mà bên nhận
// croc dùng (Limit 1, chờ tối đa 200 ms), lặp 10 lần trong khi 2 bên gửi đang
// phát. In ra mỗi lần nghe được local relay nào. Nếu không nghe được gì thì
// trên máy này multicast không hoạt động và F12 chỉ thử được trên LAN thật.
func TestPhase0F12MulticastDiscovery(t *testing.T) {
	relay := startPhase0Relay(t)
	ports := map[string]string{}
	for i := 1; i <= 2; i++ {
		src, _ := phase0RandomFile(t, t.TempDir())
		sender, err := startPhase0Send(phase0SendOptions(relay, phase0Code(), true, true), src)
		if err != nil {
			t.Fatal(err)
		}
		defer sender.cancel()
		if err = sender.waitJoined(15 * time.Second); err != nil {
			t.Fatal(err)
		}
		ports[sender.client.localRelayPort] = fmt.Sprintf("bên gửi %d", i)
	}
	// Một client nhận "giả" chỉ để mượn hàm dò của croc; không gọi Receive.
	probe, err := newTestClient(phase0ReceiveOptions(relay, phase0Code(), t.TempDir(), "", true, true))
	if err != nil {
		t.Fatal(err)
	}
	defer probe.stop.Cancel()
	tally := map[string]int{}
	for range 10 {
		addresses := discoveredRelayAddresses(probe.discoverReceivePeers())
		if len(addresses) == 0 {
			tally["không nghe được ai"]++
			continue
		}
		for _, address := range addresses {
			_, port, _ := net.SplitHostPort(address)
			who, ok := ports[port]
			if !ok {
				who = "croc khác trong mạng (cổng " + port + ")"
			}
			tally[who]++
		}
	}
	t.Logf("KẾT QUẢ F12-multicast (10 lần dò, mỗi lần lấy bên đầu tiên nghe thấy): %v", tally)
}

// TestPhase0F12SlowRelay giống TestPhase0F12TwoSendersSameLAN nhưng bên nhận
// đi tới relay qua một proxy làm chậm 300 ms (giả lập relay ở xa, ví dụ relay
// công cộng). Khi relay chậm, bước dò multicast có thời gian để "thắng".
func TestPhase0F12SlowRelay(t *testing.T) {
	relay := startPhase0Relay(t)
	slowRelay := startPhase0SlowProxy(t, relay, 300*time.Millisecond)
	const rounds = 5
	tally := map[string]int{}
	for round := 1; round <= rounds; round++ {
		for i, outcome := range phase0F12RoundWithReceiverRelay(t, relay, slowRelay, false) {
			tally[outcome]++
			t.Logf("vòng %d, bên nhận %d: %s", round, i+1, outcome)
		}
	}
	t.Logf("KẾT QUẢ F12-relay-chậm (KHÔNG đặt IP, %d vòng × 2 bên nhận): %v", rounds, tally)
}

// startPhase0SlowProxy mở một cổng TCP; mỗi kết nối tới nó phải chờ delay rồi
// mới được nối tiếp tới target. Trả về địa chỉ của proxy.
func startPhase0SlowProxy(t *testing.T, target string, delay time.Duration) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			incoming, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer incoming.Close()
				time.Sleep(delay)
				outgoing, dialErr := net.Dial("tcp", target)
				if dialErr != nil {
					return
				}
				defer outgoing.Close()
				go func() { _, _ = io.Copy(outgoing, incoming) }()
				_, _ = io.Copy(incoming, outgoing)
			}()
		}
	}()
	return listener.Addr().String()
}

// TestPhase0F12UnreachableSenderIP đo thời gian croc tự báo lỗi khi bên nhận
// đặt Options.IP tới một địa chỉ KHÔNG nối được (dùng cho yêu cầu "timeout
// ngắn rồi coi lượt đó là failed" của D8).
func TestPhase0F12UnreachableSenderIP(t *testing.T) {
	relay := startPhase0Relay(t)
	closedPort := freeConsecutiveTestPorts(t, 1)[0]
	cases := []struct{ name, ip string }{
		{"cổng không có ai nghe trên máy có thật", net.JoinHostPort("127.0.0.1", closedPort)},
		{"IP không có máy nào (192.0.2.1, giống bị client isolation chặn)", "192.0.2.1:9009"},
	}
	for _, tc := range cases {
		receiver, err := startPhase0Receive(phase0ReceiveOptions(relay, phase0Code(), t.TempDir(), tc.ip, true, true))
		if err != nil {
			t.Fatal(err)
		}
		hung, recvErr := receiver.wait(30 * time.Second)
		receiver.cancel()
		if hung {
			t.Logf("KẾT QUẢ F12-timeout [%s]: TREO quá 30 s", tc.name)
			continue
		}
		t.Logf("KẾT QUẢ F12-timeout [%s]: báo lỗi sau %.1f s: %v", tc.name, time.Since(receiver.started).Seconds(), recvErr)
	}
}
