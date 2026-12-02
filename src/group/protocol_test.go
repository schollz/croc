package group

import (
	"testing"

	"github.com/schollz/croc/v11/src/message"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	in := assignMsg{AssignmentID: 7, Attempt: 2, Role: roleRecv, Code: "aaaaaaaa-bbbbbbbb-cccccccc-dddddddd",
		Route: routeLAN, SenderAddr: "192.168.1.5:9009", DeadlineMs: 90_000}
	m, err := encode(message.TypeGroupAssign, in)
	if err != nil {
		t.Fatal(err)
	}
	if m.Type != message.TypeGroupAssign || m.Version != protocolVersion {
		t.Fatalf("sai loại hoặc phiên bản: %+v", m)
	}
	// Đi qua đúng đường mã hóa thật của croc: message.Encode rồi Decode với khóa.
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	wire, err := message.Encode(key, m)
	if err != nil {
		t.Fatal(err)
	}
	back, err := message.Decode(key, wire)
	if err != nil {
		t.Fatal(err)
	}
	var out assignMsg
	if err := decode(back, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("nhận %+v, mong đợi %+v", out, in)
	}
	// Sai khóa thì không đọc được (tin trên dây đã được mã hóa).
	wrongKey := make([]byte, 32)
	if _, err := message.Decode(wrongKey, wire); err == nil {
		t.Fatal("giải mã bằng khóa sai mà không báo lỗi")
	}
}

func TestDecodeRejectsOtherVersion(t *testing.T) {
	m, err := encode(message.TypeGroupHello, helloMsg{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	m.Version = protocolVersion + 1
	var out helloMsg
	if err := decode(m, &out); err == nil {
		t.Fatal("khác phiên bản mà không báo lỗi")
	}
}
