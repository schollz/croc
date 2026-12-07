package group

import (
	"time"
)

// Các chế độ gửi (cờ --mode).
const (
	modeSeq = "seq" // origin gửi lần lượt cho từng người
	modePar = "par" // origin gửi song song cho tất cả
	modeP2P = "p2p" // ai đã có file đúng thì gửi tiếp (mục 7)
)

// originID là ID của origin khi nó đóng vai nguồn. Member có ID từ 1 trở đi.
const originID = 0

// noSource: member chưa thất bại lượt nào.
const noSource = -1

// Một member thất bại nhiều lần thế này thì đánh dấu FAILED (mục 7).
const maxAttempts = 5

// sourceInfo: một máy đang có file đầy đủ và đúng (origin, hoặc member đã nhận xong).
type sourceInfo struct {
	id      int       // originID = origin
	active  int       // số lượt máy này đang gửi
	readyAt time.Time // lúc trở thành nguồn (origin: lúc nhóm bắt đầu)
	online  bool
	banned  bool // đã gửi file sai SHA-256 → không bao giờ được chọn nữa
}

// targetInfo: một member đang chờ nhận.
type targetInfo struct {
	id         int
	lastFailed int // nguồn của lượt thất bại gần nhất (noSource nếu chưa thất bại)
}

// planInput là mọi thứ hàm lập lịch cần biết. Không có gì về mạng hay croc ở
// đây, nên hàm lập lịch test được dễ dàng (schedule_test.go).
type planInput struct {
	mode    string
	slots   int          // p2p: mỗi nguồn gửi cùng lúc tối đa chừng này lượt
	waiting []targetInfo // member đang chờ, theo thứ tự tham gia
	sources []sourceInfo
	// sameCluster(nguồn, người nhận): người nhận nối thẳng được tới nguồn
	// (theo probe). nil = không biết gì về mạng.
	sameCluster func(source, target int) bool
}

// plannedTransfer: một lượt nên bắt đầu ngay: nguồn source gửi cho target.
type plannedTransfer struct {
	source, target int
}

// planTransfers chọn các lượt bắt đầu ngay bây giờ (mục 7 của brief):
//
//	với mỗi w trong waiting (theo thứ tự tham gia):
//	    ứng viên = nguồn online, không bị cấm, còn chỗ (đang gửi < slots),
//	               và không phải nguồn vừa thất bại với w
//	    chọn theo ưu tiên: 1. cùng cụm LAN với w
//	                       2. không phải origin
//	                       3. đang gửi ít nhất
//	                       4. trở thành nguồn sớm nhất
//
// Chế độ seq/par chỉ dùng origin làm nguồn (để đo so sánh).
func planTransfers(in planInput) []plannedTransfer {
	// Làm việc trên bản sao để đếm "đang gửi" của các lượt vừa chọn trong lần gọi này.
	sources := append([]sourceInfo(nil), in.sources...)
	var plan []plannedTransfer
	for _, w := range in.waiting {
		index := chooseSource(in, sources, w)
		if index < 0 {
			continue
		}
		sources[index].active++
		plan = append(plan, plannedTransfer{source: sources[index].id, target: w.id})
	}
	return plan
}

// chooseSource trả về vị trí (trong sources) của nguồn được chọn cho w, hoặc -1.
func chooseSource(in planInput, sources []sourceInfo, w targetInfo) int {
	switch in.mode {
	case modeSeq, modePar:
		for i, s := range sources {
			if s.id != originID {
				continue
			}
			if in.mode == modeSeq && s.active > 0 {
				return -1 // seq: origin chỉ gửi một lượt một lúc
			}
			return i
		}
		return -1
	case modeP2P:
		return chooseP2PSource(in, sources, w)
	default:
		return -1
	}
}

func chooseP2PSource(in planInput, sources []sourceInfo, w targetInfo) int {
	slots := max(in.slots, 1)
	usable := func(s sourceInfo) bool { return s.online && !s.banned }
	// Tránh nguồn vừa thất bại với w, NHƯNG nếu đó là nguồn dùng được duy nhất
	// (ví dụ mới chỉ có origin) thì vẫn phải dùng, không thì w chờ mãi.
	avoidLastFailed := false
	for _, s := range sources {
		if usable(s) && s.id != w.lastFailed {
			avoidLastFailed = true
			break
		}
	}
	best := -1
	for i, s := range sources {
		if !usable(s) || s.active >= slots || (avoidLastFailed && s.id == w.lastFailed) {
			continue
		}
		if best < 0 || betterSource(in, s, sources[best], w) {
			best = i
		}
	}
	return best
}

// betterSource: a có tốt hơn b để gửi cho w không (theo thứ tự ưu tiên mục 7).
func betterSource(in planInput, a, b sourceInfo, w targetInfo) bool {
	if in.sameCluster != nil {
		aNear, bNear := in.sameCluster(a.id, w.id), in.sameCluster(b.id, w.id)
		if aNear != bNear {
			return aNear // 1. cùng cụm LAN
		}
	}
	if (a.id == originID) != (b.id == originID) {
		return a.id != originID // 2. không phải origin
	}
	if a.active != b.active {
		return a.active < b.active // 3. đang gửi ít nhất
	}
	if !a.readyAt.Equal(b.readyAt) {
		return a.readyAt.Before(b.readyAt) // 4. trở thành nguồn sớm nhất
	}
	return a.id < b.id // hòa hết thì lấy ID nhỏ hơn, để kết quả luôn giống nhau
}

// transferDeadline: thời gian tối đa cho một lượt truyền (mục 7 của brief):
//
//	30 s + kích thước / tốc độ + 60 s
//
// Tốc độ cơ sở là 1 MiB/s, hoặc giới hạn --throttleUpload nếu nhỏ hơn. Nguồn
// gửi nhiều lượt cùng lúc thì các lượt chia nhau băng thông, nên tốc độ mỗi
// lượt chia cho số lượt chạy song song (concurrency).
func transferDeadline(size int64, throttleBytesPerSecond int64, concurrency int) time.Duration {
	const oneMiB = 1 << 20
	speed := float64(oneMiB)
	if throttleBytesPerSecond > 0 && float64(throttleBytesPerSecond) < speed {
		speed = float64(throttleBytesPerSecond)
	}
	speed /= float64(max(concurrency, 1))
	transfer := time.Duration(float64(size) / speed * float64(time.Second))
	return 30*time.Second + transfer + 60*time.Second
}
