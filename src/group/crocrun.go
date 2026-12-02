package group

import (
	"context"
	"fmt"
	"strconv"

	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/redact"
	"golang.org/x/time/rate"
)

// localRelayFirstPort là cổng đầu tiên mà local relay của bên gửi thử dùng;
// cổng bận thì croc tự thử các cổng sau (F4). 9009 giống croc gốc. Đây là biến
// để test dùng dải cổng khác, không tranh cổng 9009 với test gốc của croc
// (TestFindOpenPorts) khi `go test ./...` chạy nhiều package cùng lúc.
var localRelayFirstPort = 9009

// localRelayPorts: 5 cổng (1 điều khiển + 4 dữ liệu) bắt đầu từ localRelayFirstPort.
func localRelayPorts() []string {
	ports := make([]string, 5)
	for i := range ports {
		ports[i] = strconv.Itoa(localRelayFirstPort + i)
	}
	return ports
}

// newLimiter tạo bộ giới hạn tốc độ gửi từ giá trị kiểu --throttleUpload
// ("500k", "2M"...). "" = không giới hạn (trả về nil).
func newLimiter(throttle string) (*rate.Limiter, error) {
	limiter, err := croc.NewUploadLimiter(throttle)
	if err != nil {
		return nil, fmt.Errorf("giá trị --throttleUpload %q không hợp lệ: dùng số nguyên dương, có thể thêm k, m hoặc g, ví dụ 500k", throttle)
	}
	return limiter, nil
}

// limiterRate: tốc độ (byte/s) của bộ giới hạn; 0 = không giới hạn.
func limiterRate(limiter *rate.Limiter) int64 {
	if limiter == nil {
		return 0
	}
	return int64(limiter.Limit())
}

// crocSettings là các thiết lập chung cho mọi phiên croc của một máy trong nhóm.
type crocSettings struct {
	relay     string // địa chỉ relay, ví dụ "192.168.1.10:9009"
	relayPass string // mật khẩu relay: BÍ MẬT, không in ra
	// limiter: bộ giới hạn tốc độ gửi DÙNG CHUNG cho mọi phiên gửi của máy này
	// (--throttleUpload). Máy gửi 3 lượt cùng lúc thì tổng 3 lượt vẫn chỉ bằng
	// giới hạn, đúng như một "đường upload hẹp". nil = không giới hạn.
	limiter *rate.Limiter
}

// sendOptions là bộ croc.Options cho bên gửi (mục 6.4 và cuối mục 3 của brief).
// Các giá trị Curve, HashAlgorithm, RelayPorts, MulticastAddress vốn do CLI
// của croc đặt hộ; gọi croc như thư viện thì phải tự đặt.
func (s crocSettings) sendOptions(code string, onReady func(localRelayPort string)) croc.Options {
	return croc.Options{
		IsSender:         true,
		SharedSecret:     code,
		RelayAddress:     s.relay,
		RelayPassword:    s.relayPass,
		RelayPorts:       localRelayPorts(),
		NoPrompt:         true,
		DisableClipboard: true,
		NoUpdateCheck:    true,
		Transport:        croc.TransportRelay, // không đi Tailcat/DERP (F6)
		Curve:            "p256",
		HashAlgorithm:    "xxhash",
		MulticastAddress: "239.255.255.250",
		UploadLimiter:    s.limiter,
		Quiet:            true, // D12: croc không được in code/mật khẩu ra màn hình (F11)
		OnRelayReady:     onReady,
	}
}

// receiveOptions là bộ croc.Options cho bên nhận.
//
// senderAddr khác rỗng (đường "lan", D8): nối thẳng tới local relay của bên
// gửi bằng Options.IP; croc sẽ bỏ qua relay chung và bỏ qua dò multicast (F12).
// senderAddr rỗng (đường "relay"): DisableLocal = true để đi hẳn qua relay
// chung, không dò multicast, không hỏi "ips?".
func (s crocSettings) receiveOptions(code, outDir, senderAddr string) croc.Options {
	return croc.Options{
		SharedSecret:     code,
		RelayAddress:     s.relay,
		RelayPassword:    s.relayPass,
		NoPrompt:         true,
		Overwrite:        true,
		OutDir:           outDir,
		DisableClipboard: true,
		NoUpdateCheck:    true,
		Curve:            "p256",
		MulticastAddress: "239.255.255.250",
		Quiet:            true,
		IP:               senderAddr,
		DisableLocal:     senderAddr == "",
	}
}

// runSend chạy MỘT phiên croc gửi file path tới khi xong, lỗi, hoặc ctx bị hủy.
// onReady được croc gọi khi bên gửi đã vào room trên relay (callback 6.5).
func runSend(ctx context.Context, s crocSettings, code, path string, onReady func(localRelayPort string)) error {
	files, folders, totalFolders, err := croc.GetFilesInfo([]string{path}, false, false, nil)
	if err != nil {
		return err
	}
	// croc.NewCtx: khi ctx bị hủy (quá hạn, origin hủy lượt), croc tự dừng.
	client, err := croc.NewCtx(ctx, s.sendOptions(code, onReady))
	if err != nil {
		return redact.Error(err, code, s.relayPass)
	}
	// redact.Error thay mọi chỗ có code hoặc mật khẩu relay trong thông báo lỗi
	// bằng chữ [REDACTED], để lỗi in ra màn hình không làm lộ bí mật.
	return redact.Error(client.Send(files, folders, totalFolders), code, s.relayPass)
}

// runReceive chạy MỘT phiên croc nhận file vào thư mục outDir.
func runReceive(ctx context.Context, s crocSettings, code, outDir, senderAddr string) error {
	client, err := croc.NewCtx(ctx, s.receiveOptions(code, outDir, senderAddr))
	if err != nil {
		return redact.Error(err, code, s.relayPass)
	}
	return redact.Error(client.Receive(), code, s.relayPass)
}
