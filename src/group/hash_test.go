package group

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFileSHA256AndVerify(t *testing.T) {
	data := []byte("noi dung file thu nghiem cua nhom 3")
	path := filepath.Join(t.TempDir(), "a.bin")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])

	got, size, err := fileSHA256(path)
	if err != nil || got != want || size != int64(len(data)) {
		t.Fatalf("fileSHA256 = %s, %d, %v; mong đợi %s, %d", got, size, err, want, len(data))
	}
	if reason, err := verifyFile(path, int64(len(data)), want); reason != "" {
		t.Fatalf("file đúng mà bị báo %s: %v", reason, err)
	}
	if reason, _ := verifyFile(path, int64(len(data))+1, want); reason != reasonSizeMismatch {
		t.Fatalf("sai kích thước nhưng lý do = %q", reason)
	}
	// Sửa 1 byte (giống bài thử "máy chuyển tiếp sửa file" ở mục 10 của brief).
	data[0] ^= 0xff
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if reason, _ := verifyFile(path, int64(len(data)), want); reason != reasonHashMismatch {
		t.Fatalf("sửa 1 byte nhưng lý do = %q", reason)
	}
	if reason, _ := verifyFile(filepath.Join(t.TempDir(), "khong-co.bin"), 1, want); reason != reasonIOError {
		t.Fatalf("file không tồn tại nhưng lý do = %q", reason)
	}
}
