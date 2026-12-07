package group

// probe.go: kiểm tra THẬT xem máy này có nối thẳng (TCP) được tới máy khác
// trong nhóm không, để biết ai cùng cụm LAN (GĐ3, mục 5 bước 4 của brief).
//
// Mỗi máy (origin và mọi member) mở một cổng TCP "probe". Máy X muốn biết có
// tới được máy Y không thì nối tới từng IP của Y:
//
//	X → Y:  "croc-group-probe-v1 <nonce>\n"         (nonce: 16 byte ngẫu nhiên)
//	Y → X:  "<memberID của Y> <HMAC>\n"              HMAC = HMAC-SHA256(khóa probe, nonce|memberID)
//
// X chỉ tin là "tới được Y" khi memberID đúng là Y VÀ HMAC đúng. Lý do: nối
// được tới một IP chưa chắc là đúng máy Y. Card mạng ảo có thể trùng IP giữa
// hai laptop (ví dụ VirtualBox luôn là 192.168.56.1), hoặc IP đó là máy của
// nhóm khác. Khóa probe do origin sinh ngẫu nhiên và gửi cho từng member qua
// kênh điều khiển đã mã hóa, nên máy ngoài nhóm không trả lời giả được, và
// khóa không bao giờ đi trên mạng dưới dạng rõ (chỉ có HMAC).

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	probeGreeting = "croc-group-probe-v1"
	// probeTimeout: thời gian tối đa cho MỘT lần thử (nối + hỏi + trả lời).
	// Trong LAN chỉ mất vài ms; 1,5 s là đủ rộng cho wifi chậm mà không làm cả
	// nhóm chờ lâu khi IP đó không tới được.
	probeTimeout = 1500 * time.Millisecond
	// probeGiveUp: origin chờ kết quả probe của một member tối đa chừng này,
	// sau đó cứ lập lịch (chưa biết thì coi như không nối thẳng được → relay).
	probeGiveUp = 5 * time.Second
)

// Lý do probe tới một máy thất bại (gửi trong group-probe-result, origin in ra).
const (
	probeFailTimeout  = "hết thời gian"
	probeFailRefused  = "bị từ chối kết nối"
	probeFailWrongID  = "máy khác trả lời (sai memberID hoặc khóa)"
	probeFailNoAddr   = "không có IP nào để thử"
	probeFailOther    = "lỗi kết nối"
	probeFailBlockedT = "bị chặn (giả lập trong test)"
)

// probeBlocked: CHỈ DÙNG TRONG TEST, để giả lập trên một máy rằng hai máy ở
// hai mạng khác nhau (probe giữa chúng thất bại). nil khi chạy thật.
var probeBlocked func(fromName, toName string) bool

// newProbeKey sinh khóa probe 32 byte ngẫu nhiên (origin gọi một lần cho cả nhóm).
func newProbeKey() ([]byte, error) {
	key := make([]byte, 32)
	_, err := rand.Read(key)
	return key, err
}

// probeMAC = HMAC-SHA256(key, "croc-group-probe-v1|<nonce>|<id>"), dạng hex.
func probeMAC(key []byte, nonce string, id int) string {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s|%s|%d", probeGreeting, nonce, id)
	return hex.EncodeToString(mac.Sum(nil))
}

// ---------------------------------------------------------------------------
// Phía trả lời
// ---------------------------------------------------------------------------

// probeListener lắng nghe ở một cổng TCP và trả lời probe của các máy khác.
type probeListener struct {
	ln net.Listener

	mu  sync.Mutex
	id  int
	key []byte // nil: chưa biết memberID/khóa (chưa nhận group-welcome) → không trả lời
}

// Cổng probe: thử lần lượt probeFirstPort…probeLastPort, cổng nào trống thì
// dùng (nhiều tiến trình trên cùng máy lấy các cổng kế tiếp). Cổng cố định để:
//   - firewall.ps1 mở sẵn dải này theo CỔNG, nên vẫn chạy được khi rule theo
//     chương trình không khớp (chép croc-nvl.exe sang thư mục khác...);
//   - lọc được trong Wireshark: tcp.port in {9040..9049}.
//
// Dải này nằm trên các cổng relay và local relay (9009 trở lên, F4). Nếu bận
// hết thì để hệ điều hành chọn cổng bất kỳ (vẫn chạy nếu firewall cho phép).
const (
	probeFirstPort = 9040
	probeLastPort  = 9049
)

// startProbeListener mở cổng probe trên mọi card mạng (xem probeFirstPort).
func startProbeListener() (*probeListener, error) {
	var ln net.Listener
	var err error
	for port := probeFirstPort; port <= probeLastPort; port++ {
		if ln, err = net.Listen("tcp", ":"+strconv.Itoa(port)); err == nil {
			break
		}
	}
	if ln == nil {
		if ln, err = net.Listen("tcp", ":0"); err != nil {
			return nil, err
		}
	}
	p := &probeListener{ln: ln}
	go p.serve()
	return p, nil
}

// port: cổng đang lắng nghe (0 nếu p là nil).
func (p *probeListener) port() int {
	if p == nil {
		return 0
	}
	return p.ln.Addr().(*net.TCPAddr).Port
}

// setIdentity: từ giờ trả lời probe với memberID id, ký bằng khóa key.
func (p *probeListener) setIdentity(id int, key []byte) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.id, p.key = id, key
}

func (p *probeListener) close() {
	if p != nil {
		p.ln.Close()
	}
}

func (p *probeListener) serve() {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			return // listener đã đóng
		}
		go p.answer(conn)
	}
}

func (p *probeListener) answer(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(probeTimeout))
	p.mu.Lock()
	id, key := p.id, p.key
	p.mu.Unlock()
	if key == nil {
		return
	}
	line, err := readShortLine(conn)
	if err != nil {
		return
	}
	nonce, ok := strings.CutPrefix(line, probeGreeting+" ")
	if !ok || len(nonce) != 32 {
		return // không phải probe của croc group: im lặng đóng
	}
	fmt.Fprintf(conn, "%d %s\n", id, probeMAC(key, nonce, id))
}

// readShortLine đọc một dòng tối đa 200 byte (probe chỉ trao đổi vài chục byte).
func readShortLine(conn net.Conn) (string, error) {
	reader := bufio.NewReaderSize(conn, 256)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	if len(line) > 200 {
		return "", errors.New("dòng quá dài")
	}
	return strings.TrimSpace(string(line)), nil
}

// ---------------------------------------------------------------------------
// Phía thử
// ---------------------------------------------------------------------------

var errWrongPeer = errors.New(probeFailWrongID)

// probeAddress thử một địa chỉ "IP:cổng": nối được VÀ đúng máy wantID thì trả
// về thời gian khứ hồi.
func probeAddress(ctx context.Context, address string, wantID int, key []byte) (time.Duration, error) {
	started := time.Now()
	dialer := net.Dialer{Timeout: probeTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(probeTimeout))
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return 0, err
	}
	nonce := hex.EncodeToString(raw)
	if _, err := fmt.Fprintf(conn, "%s %s\n", probeGreeting, nonce); err != nil {
		return 0, err
	}
	line, err := readShortLine(conn)
	if err != nil {
		return 0, err
	}
	idText, mac, ok := strings.Cut(line, " ")
	id, convErr := strconv.Atoi(idText)
	if !ok || convErr != nil || id != wantID || !hmac.Equal([]byte(mac), []byte(probeMAC(key, nonce, id))) {
		return 0, errWrongPeer
	}
	return time.Since(started), nil
}

// probeFailReason đổi lỗi kết nối thành một lý do ngắn, dễ hiểu.
func probeFailReason(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, errWrongPeer):
		return probeFailWrongID
	case errors.As(err, &netErr) && netErr.Timeout():
		return probeFailTimeout
	case strings.Contains(strings.ToLower(err.Error()), "refused"):
		return probeFailRefused
	default:
		return probeFailOther
	}
}

// probeTarget thử MỌI IP của một máy cùng lúc; IP nào trả lời đúng trước thì dùng IP đó.
func probeTarget(ctx context.Context, target probeTargetMsg, key []byte) probeResult {
	result := probeResult{ID: target.ID}
	if len(target.IPs) == 0 || target.Port == 0 {
		result.Fail = probeFailNoAddr
		return result
	}
	type attempt struct {
		ip  string
		rtt time.Duration
		err error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	attempts := make(chan attempt, len(target.IPs))
	for _, ip := range target.IPs {
		go func() {
			rtt, err := probeAddress(ctx, net.JoinHostPort(ip, strconv.Itoa(target.Port)), target.ID, key)
			attempts <- attempt{ip, rtt, err}
		}()
	}
	// Ưu tiên lý do "sai máy" > "bị từ chối" > "hết thời gian" khi mọi IP đều hỏng.
	rank := map[string]int{probeFailWrongID: 3, probeFailRefused: 2, probeFailTimeout: 1}
	for range target.IPs {
		a := <-attempts
		if a.err == nil {
			result.IP, result.RTTMs, result.Fail = a.ip, a.rtt.Milliseconds(), ""
			return result
		}
		if reason := probeFailReason(a.err); result.Fail == "" || rank[reason] > rank[result.Fail] {
			result.Fail = reason
		}
	}
	return result
}

// runProbes thử mọi máy trong danh sách cùng lúc (tối đa vài máy, mỗi máy vài IP).
func runProbes(ctx context.Context, myName string, targets []probeTargetMsg, key []byte) []probeResult {
	results := make([]probeResult, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		if probeBlocked != nil && probeBlocked(myName, target.Name) {
			results[i] = probeResult{ID: target.ID, Fail: probeFailBlockedT}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = probeTarget(ctx, target, key)
		}()
	}
	wg.Wait()
	return results
}
