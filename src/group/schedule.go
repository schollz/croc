package group

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Các chế độ gửi (cờ --mode).
const (
	modeSeq = "seq" // origin gửi lần lượt cho từng người
	modePar = "par" // origin gửi song song cho tất cả
	modeP2P = "p2p" // ai có file thì gửi tiếp (GĐ2–3)
)

// pickTargets chọn các member mà origin sẽ BẮT ĐẦU gửi ngay bây giờ.
//
//	waiting: ID các member đang chờ nhận, theo thứ tự tham gia nhóm
//	active:  số lượt origin đang gửi dở
//
// seq: chỉ khi origin đang rảnh mới gửi cho người đầu tiên đang chờ.
// par: gửi cho tất cả những người đang chờ cùng lúc.
// Hàm không đụng tới mạng nên test được dễ dàng (schedule_test.go).
func pickTargets(mode string, waiting []int, active int) []int {
	if len(waiting) == 0 {
		return nil
	}
	switch mode {
	case modeSeq:
		if active > 0 {
			return nil
		}
		return waiting[:1]
	case modePar:
		return append([]int(nil), waiting...)
	default:
		return nil
	}
}

// Một member thất bại nhiều lần thế này thì đánh dấu FAILED (mục 7).
const maxAttempts = 5

// transferDeadline: thời gian tối đa cho một lượt truyền (mục 7 của brief):
//
//	30 s + kích thước / tốc độ + 60 s
//
// Tốc độ lấy 1 MiB/s, hoặc tốc độ của --throttleUpload nếu nhỏ hơn; nếu
// không, file 100 MB gửi với giới hạn 500k (≈ 200 s) sẽ luôn bị coi là quá hạn.
func transferDeadline(size int64, throttleBytesPerSecond int64) time.Duration {
	const oneMiB = 1 << 20
	speed := int64(oneMiB)
	if throttleBytesPerSecond > 0 && throttleBytesPerSecond < speed {
		speed = throttleBytesPerSecond
	}
	transfer := time.Duration(float64(size) / float64(speed) * float64(time.Second))
	return 30*time.Second + transfer + 60*time.Second
}

// parseRate đọc giá trị --throttleUpload giống croc: số nguyên dương, có thể
// thêm k, m, g (bội số 1024). Ví dụ "500k" = 512000 byte/s. "" = không giới hạn.
func parseRate(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	multiplier := int64(1)
	switch value[len(value)-1] {
	case 'k', 'K':
		multiplier = 1 << 10
	case 'm', 'M':
		multiplier = 1 << 20
	case 'g', 'G':
		multiplier = 1 << 30
	}
	number := value
	if multiplier != 1 {
		number = value[:len(value)-1]
	}
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt64/multiplier {
		return 0, fmt.Errorf("giá trị --throttleUpload %q không hợp lệ: dùng số nguyên dương, có thể thêm k, m hoặc g, ví dụ 500k", value)
	}
	return n * multiplier, nil
}
