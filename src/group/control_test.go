package group

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/message"
)

const testRelayPass = "pass123"

// openOriginRooms cho origin chờ ở các room 1..count (giống acceptMembers nhưng
// đơn giản hơn) và trả về channel nhận kênh của từng member vào được.
func openOriginRooms(ctx context.Context, relay string, code groupCode, count int) <-chan *controlConn {
	joined := make(chan *controlConn, count)
	for n := 1; n <= count; n++ {
		go func() {
			ctl, err := waitForMember(ctx, relay, testRelayPass, code, n)
			if err == nil {
				joined <- ctl
			}
		}()
	}
	return joined
}

func TestControlJoinAndExchange(t *testing.T) {
	relay := startTestRelay(t, testRelayPass)
	code := mustParseCode(t, "acid-acorn-acre-acts")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	originSide := openOriginRooms(ctx, relay, code, 3)
	time.Sleep(200 * time.Millisecond) // cho origin kịp vào các room

	// Hai member vào lần lượt: member 1 lấy room 1, member 2 thấy room 1 đầy
	// (F1) nên phải sang room 2.
	first, err := joinControl(ctx, relay, testRelayPass, code)
	if err != nil {
		t.Fatal(err)
	}
	defer first.ctl.close()
	second, err := joinControl(ctx, relay, testRelayPass, code)
	if err != nil {
		t.Fatal(err)
	}
	defer second.ctl.close()
	if first.room == second.room {
		t.Fatalf("hai member cùng vào room %d", first.room)
	}
	if first.ctl.observedIP != "127.0.0.1" {
		t.Errorf("IP relay nhìn thấy = %q, mong đợi 127.0.0.1 (F8)", first.ctl.observedIP)
	}

	// Mỗi member gửi hello (đã mã hóa); origin đọc cả hai kênh, tìm kênh theo tên.
	if err := first.ctl.send(message.TypeGroupHello, helloMsg{Name: "may-1"}); err != nil {
		t.Fatal(err)
	}
	if err := second.ctl.send(message.TypeGroupHello, helloMsg{Name: "may-2"}); err != nil {
		t.Fatal(err)
	}
	byName := map[string]*controlConn{}
	for range 2 {
		ctl := <-originSide
		defer ctl.close()
		m, err := ctl.receive(5 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var hello helloMsg
		if err := decode(m, &hello); err != nil {
			t.Fatal(err)
		}
		byName[hello.Name] = ctl
	}
	origin1 := byName["may-1"]
	if origin1 == nil || byName["may-2"] == nil {
		t.Fatalf("origin không nhận đủ hello: %v", byName)
	}
	// Chiều ngược lại: origin gửi welcome cho member 1.
	if err := origin1.send(message.TypeGroupWelcome, welcomeMsg{MemberID: 1, FileName: "a.bin"}); err != nil {
		t.Fatal(err)
	}
	m, err := first.ctl.receive(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var welcome welcomeMsg
	if err := decode(m, &welcome); err != nil || welcome.MemberID != 1 || welcome.FileName != "a.bin" {
		t.Fatalf("member đọc welcome sai: %+v, %v", welcome, err)
	}
}

func TestControlWrongCode(t *testing.T) {
	relay := startTestRelay(t, testRelayPass)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	openOriginRooms(ctx, relay, mustParseCode(t, "acid-acorn-acre-acts"), 1)
	time.Sleep(200 * time.Millisecond)

	// Đúng 2 từ đầu (nên vào đúng room) nhưng sai 2 từ cuối (mật khẩu PAKE).
	_, err := joinControl(ctx, relay, testRelayPass, mustParseCode(t, "acid-acorn-ahead-alien"))
	if !errors.Is(err, errWrongCode) {
		t.Fatalf("lỗi = %v, mong đợi errWrongCode", err)
	}
}

func TestControlNoOrigin(t *testing.T) {
	relay := startTestRelay(t, testRelayPass)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	started := time.Now()
	_, err := joinControl(ctx, relay, testRelayPass, mustParseCode(t, "acid-acorn-acre-acts"))
	if !errors.Is(err, errNoOrigin) {
		t.Fatalf("lỗi = %v, mong đợi errNoOrigin", err)
	}
	if elapsed := time.Since(started); elapsed > 2*originReplyWait {
		t.Fatalf("mất %v mới báo không thấy origin, quá lâu", elapsed)
	}
}

func TestControlWrongRelayPassword(t *testing.T) {
	relay := startTestRelay(t, "mat-khau-dung")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := joinControl(ctx, relay, "mat-khau-sai", mustParseCode(t, "acid-acorn-acre-acts"))
	if err == nil || errors.Is(err, errNoOrigin) {
		t.Fatalf("sai mật khẩu relay mà lỗi = %v", err)
	}
}
