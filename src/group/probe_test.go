package group

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"
)

func testProbeListener(t *testing.T, id int, key []byte) *probeListener {
	t.Helper()
	p, err := startProbeListener()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	if key != nil {
		p.setIdentity(id, key)
	}
	return p
}

// TestProbeListenerUsesFixedPorts: cổng probe nằm trong dải cố định mà
// firewall.ps1 mở sẵn; dải đó bận hết thì vẫn mở được ở cổng khác.
func TestProbeListenerUsesFixedPorts(t *testing.T) {
	first := testProbeListener(t, 1, nil)
	if port := first.port(); port < probeFirstPort || port > probeLastPort {
		t.Fatalf("cổng probe %d, mong đợi trong %d-%d", port, probeFirstPort, probeLastPort)
	}
	// Chiếm hết các cổng còn trống trong dải.
	for port := probeFirstPort; port <= probeLastPort; port++ {
		if ln, err := net.Listen("tcp", ":"+strconv.Itoa(port)); err == nil {
			t.Cleanup(func() { ln.Close() })
		}
	}
	fallback := testProbeListener(t, 2, nil)
	if port := fallback.port(); port >= probeFirstPort && port <= probeLastPort {
		t.Fatalf("dải %d-%d đã bận hết mà vẫn lấy được cổng %d", probeFirstPort, probeLastPort, port)
	}
}

func TestProbeVerifiesMemberID(t *testing.T) {
	key, _ := newProbeKey()
	otherKey, _ := newProbeKey()
	listener := testProbeListener(t, 3, key)
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(listener.port()))
	ctx := context.Background()

	if rtt, err := probeAddress(ctx, address, 3, key); err != nil {
		t.Fatalf("đúng máy #3, đúng khóa: phải thành công, lỗi %v", err)
	} else {
		t.Logf("probe 127.0.0.1 mất %v", rtt)
	}
	// Máy trả lời là #3 nhưng ta đang tìm #2 (ví dụ hai laptop trùng IP card ảo).
	if _, err := probeAddress(ctx, address, 2, key); probeFailReason(err) != probeFailWrongID {
		t.Errorf("tìm #2 mà #3 trả lời: phải báo sai máy, được %v", err)
	}
	// Máy của nhóm khác (khóa khác) cũng có memberID 3.
	if _, err := probeAddress(ctx, address, 3, otherKey); probeFailReason(err) != probeFailWrongID {
		t.Errorf("khác khóa nhóm: phải báo sai máy, được %v", err)
	}
	// Chưa nhận group-welcome (chưa biết memberID): không trả lời.
	silent := testProbeListener(t, 0, nil)
	silentAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(silent.port()))
	if _, err := probeAddress(ctx, silentAddr, 0, key); err == nil {
		t.Error("cổng probe chưa có memberID không được trả lời")
	}
}

func TestProbeRefusedIsFast(t *testing.T) {
	key, _ := newProbeKey()
	// Lấy một cổng trống rồi đóng lại: không ai nghe ở đó.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().String()
	ln.Close()
	started := time.Now()
	_, err = probeAddress(context.Background(), address, 1, key)
	if err == nil {
		t.Fatal("không ai nghe mà probe thành công")
	}
	if took := time.Since(started); took > probeTimeout+500*time.Millisecond {
		t.Errorf("probe mất %v, không được quá probeTimeout %v", took, probeTimeout)
	}
	t.Logf("lý do: %s (%v)", probeFailReason(err), err)
}

// TestProbeTargetTriesEveryIP: máy đích có nhiều IP, chỉ một IP tới được.
// 192.0.2.1 là dải tài liệu (TEST-NET-1), không bao giờ tới được: hết thời gian.
func TestProbeTargetTriesEveryIP(t *testing.T) {
	key, _ := newProbeKey()
	listener := testProbeListener(t, 4, key)
	started := time.Now()
	result := probeTarget(context.Background(), probeTargetMsg{
		ID: 4, IPs: []string{"192.0.2.1", "127.0.0.1"}, Port: listener.port(),
	}, key)
	if result.IP != "127.0.0.1" || result.Fail != "" {
		t.Fatalf("phải tới được qua 127.0.0.1: %+v", result)
	}
	// IP tới được thắng ngay, không phải chờ IP hỏng hết thời gian.
	if took := time.Since(started); took > time.Second {
		t.Errorf("mất %v: phải trả kết quả ngay khi có IP trả lời đúng", took)
	}

	none := probeTarget(context.Background(), probeTargetMsg{ID: 4, IPs: nil, Port: listener.port()}, key)
	if none.IP != "" || none.Fail != probeFailNoAddr {
		t.Errorf("không có IP: %+v", none)
	}
}

func TestRunProbesHonoursTestBlock(t *testing.T) {
	key, _ := newProbeKey()
	a := testProbeListener(t, 1, key)
	b := testProbeListener(t, 2, key)
	probeBlocked = func(from, to string) bool { return from == "may-x" && to == "may-b" }
	t.Cleanup(func() { probeBlocked = nil })
	results := runProbes(context.Background(), "may-x", []probeTargetMsg{
		{ID: 1, Name: "may-a", IPs: []string{"127.0.0.1"}, Port: a.port()},
		{ID: 2, Name: "may-b", IPs: []string{"127.0.0.1"}, Port: b.port()},
	}, key)
	if results[0].IP != "127.0.0.1" || results[1].IP != "" || results[1].Fail != probeFailBlockedT {
		t.Fatalf("kết quả sai: %+v", results)
	}
}
