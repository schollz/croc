package group

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	"github.com/schollz/croc/v11/src/codephrase"
)

// groupCode là mã nhóm đã tách làm hai phần (D13, mục 6.6 của brief).
type groupCode struct {
	// roomWords: 2 từ đầu. Chỉ dùng SAU KHI BĂM để đặt tên room trên relay.
	roomWords string
	// pakeWords: 2 từ sau. Mật khẩu PAKE, KHÔNG BAO GIỜ gửi đi đâu cả.
	pakeWords string
}

// NewGroupCode sinh một mã nhóm mới: 4 từ EFF ngẫu nhiên, ví dụ
// "apple-river-stone-candle".
func NewGroupCode() (string, error) {
	return codephrase.GenerateGroup()
}

// parseGroupCode kiểm tra và tách mã nhóm mà người dùng nhập.
func parseGroupCode(code string) (groupCode, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	roomWords, pakeWords, err := codephrase.SplitGroup(code)
	if err != nil {
		return groupCode{}, fmt.Errorf("mã nhóm phải gồm đúng 4 từ tiếng Anh nối bằng dấu '-': %w", err)
	}
	return groupCode{roomWords: roomWords, pakeWords: pakeWords}, nil
}

// controlRoom trả về tên room thứ n (n = 1, 2, 3...) của kênh điều khiển:
//
//	hex(SHA-256("croc-group-v1|ctl-N|" + 2 từ đầu))
//
// Relay chỉ thấy chuỗi hex này, không thấy chữ nào của mã nhóm.
func controlRoom(roomWords string, n int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("croc-group-v1|ctl-%d|%s", n, roomWords)))
	return hex.EncodeToString(sum[:])
}

// newTransferCode tạo code croc cho MỘT lượt truyền (mục 6.3 của brief).
// Đây là biến chứa hàm (không phải hàm thường) để test có thể thay bằng một
// hàm ghi lại các code đã sinh, rồi kiểm tra chúng không bị in ra màn hình.
var newTransferCode = randomTransferCode

// randomTransferCode sinh code dạng 4 từ × 8 chữ a–z bằng crypto/rand, ví dụ
// "qwhzkplm-abcdefgh-mnbvcxzl-poiuytre". Với 4 từ chữ thường, croc lấy 2 từ đầu
// làm room và 2 từ sau làm mật khẩu PAKE (F2), mỗi phần có 26^16 khả năng.
func randomTransferCode() (string, error) {
	const letters = "abcdefghijklmnopqrstuvwxyz"
	words := make([]string, 4)
	for i := range words {
		word := make([]byte, 8)
		for j := range word {
			// rand.Int cho số ngẫu nhiên đều trong [0, 26), không bị lệch.
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
			if err != nil {
				return "", err
			}
			word[j] = letters[n.Int64()]
		}
		words[i] = string(word)
	}
	return strings.Join(words, "-"), nil
}
