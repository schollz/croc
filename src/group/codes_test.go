package group

import (
	"regexp"
	"testing"

	"github.com/schollz/croc/v11/src/codephrase"
)

func TestNewGroupCodeParses(t *testing.T) {
	code, err := NewGroupCode()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseGroupCode(code)
	if err != nil {
		t.Fatalf("mã vừa sinh không tách được: %v", err)
	}
	// Ghép 2 phần lại phải ra đúng mã ban đầu.
	if parsed.roomWords+"-"+parsed.pakeWords != code {
		t.Fatalf("tách sai: %+v", parsed)
	}
}

func TestParseGroupCode(t *testing.T) {
	parsed, err := parseGroupCode("  Acid-Acorn-Acre-Acts \n")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.roomWords != "acid-acorn" || parsed.pakeWords != "acre-acts" {
		t.Fatalf("tách sai: %+v", parsed)
	}
	for _, bad := range []string{"", "acid-acorn-acre", "acid-acorn-acre-acts-ahead", "abcdefgh-abcdefgh-abcdefgh-abcdefgh"} {
		if _, err := parseGroupCode(bad); err == nil {
			t.Errorf("mã %q lẽ ra phải bị từ chối", bad)
		}
	}
}

func TestControlRoom(t *testing.T) {
	room1 := controlRoom("acid-acorn", 1)
	// Giá trị cố định = hex(SHA-256("croc-group-v1|ctl-1|acid-acorn")), tính
	// độc lập bằng lệnh sha256sum. Nếu ai đó đổi công thức, test này báo ngay
	// (mọi máy trong nhóm phải tính ra cùng một tên room).
	const want = "7f6a261e32bf3129893807818b6fef187f61e435707975c38e9617c40b089b39"
	if room1 != want {
		t.Fatalf("controlRoom = %s, mong đợi %s", room1, want)
	}
	if controlRoom("acid-acorn", 1) != room1 {
		t.Fatal("cùng đầu vào phải cho cùng room")
	}
	if controlRoom("acid-acorn", 2) == room1 {
		t.Fatal("room 1 và room 2 phải khác nhau")
	}
	if controlRoom("acid-acre", 1) == room1 {
		t.Fatal("hai nhóm khác 2 từ đầu phải có room khác nhau")
	}
	// Tên room không được chứa chữ nào của mã nhóm.
	if regexp.MustCompile("acid|acorn").MatchString(room1) {
		t.Fatal("tên room lộ chữ của mã nhóm")
	}
	// Room của croc group phải khác room croc thường dùng cho cùng các từ.
	components, err := codephrase.Parse("acid-acorn-acre-acts")
	if err != nil {
		t.Fatal(err)
	}
	if components.RoomName == room1 {
		t.Fatal("room kênh điều khiển trùng room của croc thường")
	}
}

func TestRandomTransferCode(t *testing.T) {
	shape := regexp.MustCompile(`^[a-z]{8}-[a-z]{8}-[a-z]{8}-[a-z]{8}$`)
	seen := map[string]bool{}
	for range 50 {
		code, err := randomTransferCode()
		if err != nil {
			t.Fatal(err)
		}
		if !shape.MatchString(code) {
			t.Fatalf("code %q không đúng dạng 4 từ × 8 chữ a–z", code)
		}
		if seen[code] {
			t.Fatalf("code bị lặp: %q", code)
		}
		seen[code] = true
		// croc phải hiểu đây là code 4 từ: room từ 2 từ đầu, PAKE từ 2 từ sau (F2).
		components, err := codephrase.Parse(code)
		if err != nil {
			t.Fatal(err)
		}
		if components.Format != codephrase.FormatFourWord {
			t.Fatalf("croc đọc code %q theo dạng %q, mong đợi four-word", code, components.Format)
		}
	}
}
