package group

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
)

// fileSHA256 tính SHA-256 của file theo luồng: io.Copy đọc từng khối nhỏ và
// đưa vào hàm băm, nên file 800 MB cũng không chiếm 800 MB RAM.
// Trả về SHA-256 dạng hex và kích thước file (byte).
func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	hasher := sha256.New()
	size, err := io.Copy(hasher, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hasher.Sum(nil)), size, nil
}

// verifyFile kiểm tra file vừa nhận có đúng kích thước và đúng SHA-256 mà
// origin đã gửi qua kênh điều khiển đã mã hóa (group-welcome).
// Trả về "" nếu đúng, hoặc lý do sai: reasonSizeMismatch, reasonHashMismatch,
// reasonIOError (kèm lỗi chi tiết).
func verifyFile(path string, wantSize int64, wantSHA string) (reason string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return reasonIOError, err
	}
	// So kích thước trước vì rất nhanh; sai kích thước thì khỏi cần băm.
	if info.Size() != wantSize {
		return reasonSizeMismatch, fmt.Errorf("kích thước %d byte, mong đợi %d byte", info.Size(), wantSize)
	}
	gotSHA, _, err := fileSHA256(path)
	if err != nil {
		return reasonIOError, err
	}
	if gotSHA != wantSHA {
		return reasonHashMismatch, fmt.Errorf("SHA-256 %s…, mong đợi %s…", gotSHA[:12], wantSHA[:12])
	}
	return "", nil
}
