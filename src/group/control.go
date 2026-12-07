package group

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/message"
	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/schollz/pake/v3"
)

const (
	controlCurve      = "p256"           // đường cong elliptic dùng cho PAKE của kênh điều khiển
	maxControlMessage = 1 << 20          // một tin điều khiển tối đa 1 MiB (thực tế chỉ vài trăm byte)
	pakeStepTimeout   = 10 * time.Second // mỗi bước PAKE phải xong trong thời gian này
	originReplyWait   = 4 * time.Second  // member chờ origin trả lời PAKE trong một room
	maxControlRooms   = 64               // member thử tối đa chừng này room mỗi lượt dò
	relayDialTimeout  = 5 * time.Second
)

var (
	// errNoOrigin: member vào được room nhưng không có origin trả lời.
	errNoOrigin = errors.New("chưa thấy origin của nhóm trên relay")
	// errWrongCode: member gặp origin nhưng PAKE không khớp → sai 2 từ cuối của mã.
	errWrongCode = errors.New("mã nhóm không đúng: tìm thấy nhóm nhưng PAKE không khớp (kiểm tra lại 2 từ cuối của mã)")
	// errWrongMemberCode: phía origin thấy một máy làm PAKE sai mật khẩu.
	errWrongMemberCode = errors.New("một máy vào room của nhóm nhưng sai mã (PAKE không khớp)")
	// errRelayRateLimited: relay từ chối vì vượt giới hạn số lần vào room (F7).
	errRelayRateLimited = errors.New("relay đang giới hạn số lần vào room (mặc định 30 lần/phút cho mỗi IP); sẽ thử lại sau")
)

// rateLimitBackoff: bị relay giới hạn thì chờ chừng này rồi mới thử lại. Giới
// hạn tính trong cửa sổ 1 phút, nên thử lại dồn dập chỉ làm chậm thêm.
const rateLimitBackoff = 15 * time.Second

// relayPing là gói 1 byte mà relay gửi mỗi giây cho người đang chờ MỘT MÌNH
// trong room (F10). Không phải tin nhắn của nhóm nên phải bỏ qua.
var relayPing = []byte{1}

// controlConn là kênh điều khiển ĐÃ MÃ HÓA giữa origin và MỘT member.
type controlConn struct {
	conn       *comm.Comm
	key        []byte // khóa phiên lấy từ PAKE; mọi tin sau PAKE đều mã hóa bằng khóa này
	localIP    string // IP phía máy mình của kết nối tới relay (xem routeIP)
	observedIP string // IP của máy mình mà relay nhìn thấy (F8)

	// sendMu: nhiều goroutine có thể cùng gửi (ví dụ heartbeat và báo kết quả).
	// Khóa lại để các khung tin không bị ghi xen vào nhau trên cùng kết nối TCP.
	sendMu sync.Mutex
}

func newControlConn(conn *comm.Comm, key []byte, observed string) *controlConn {
	return &controlConn{conn: conn, key: key, localIP: routeIP(conn.Connection()), observedIP: hostOf(observed)}
}

// send mã hóa và gửi một tin. message.Send của croc nén JSON rồi mã hóa bằng khóa.
func (c *controlConn) send(kind message.Type, payload any) error {
	m, err := encode(kind, payload)
	if err != nil {
		return err
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	// Không để một lần gửi bị kẹt mãi nếu mạng có vấn đề.
	if err := c.conn.Connection().SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	return message.Send(c.conn, c.key, m)
}

// receive chờ tin tiếp theo, tối đa timeout (0 = chờ rất lâu).
func (c *controlConn) receive(timeout time.Duration) (message.Message, error) {
	return receiveMessage(c.conn, c.key, timeout)
}

func (c *controlConn) close() {
	c.conn.Close()
}

// receiveMessage đọc một tin, bỏ qua gói ping của relay. key = nil nghĩa là
// tin chưa mã hóa (chỉ dùng trong lúc làm PAKE).
func receiveMessage(conn *comm.Comm, key []byte, timeout time.Duration) (message.Message, error) {
	if timeout <= 0 {
		timeout = 24 * time.Hour
	}
	// Hạn chót tính MỘT lần: gói ping đến mỗi giây không được làm "gia hạn" chờ.
	deadline := time.Now().Add(timeout)
	for {
		data, err := conn.ReceiveWithDeadlineLimit(deadline, maxControlMessage)
		if err != nil {
			return message.Message{}, err
		}
		if bytes.Equal(data, relayPing) {
			continue
		}
		return message.DecodeWithLimit(key, data, maxControlMessage)
	}
}

// ---------------------------------------------------------------------------
// PAKE trên kênh điều khiển
//
// Member là bên A (bắt đầu), origin là bên B (trả lời):
//
//	A → B: PAKE  (giá trị A, tên đường cong, dấu hiệu "croc-group-v1")
//	B → A: PAKE  (giá trị B, salt 32 byte)
//	A → B: PAKE-confirm (thẻ xác nhận của A)
//	B → A: PAKE-confirm (thẻ xác nhận của B)
//
// Hai bên chỉ tính ra cùng khóa nếu dùng cùng mật khẩu (2 từ cuối của mã) và
// cùng tên room. Thẻ xác nhận cho mỗi bên biết chắc bên kia có cùng khóa.
// Mật khẩu không bao giờ đi trên mạng, kể cả dạng băm.
// ---------------------------------------------------------------------------

// memberPAKE: phía member. Trả về khóa phiên.
func memberPAKE(conn *comm.Comm, room, password string) ([]byte, error) {
	A, err := pakekey.Init([]byte(password), 0, controlCurve, pakekey.PurposeGroup, room)
	if err != nil {
		return nil, err
	}
	initiator := append([]byte(nil), A.Bytes()...)
	err = message.Send(conn, nil, message.Message{
		Type: message.TypePAKE, Version: pakekey.ProtocolVersion,
		Bytes: initiator, Bytes2: []byte(controlCurve),
		Features: []string{message.FeatureGroupControl},
	})
	if err != nil {
		return nil, err
	}

	// Chờ origin trả lời. Không ai trả lời (room trống), hoặc người trả lời
	// không phải origin (ví dụ một member khác cũng lạc vào room trống) thì
	// coi như room này không có origin.
	reply, err := receiveMessage(conn, nil, originReplyWait)
	if err != nil {
		return nil, errNoOrigin
	}
	if reply.Type != message.TypePAKE || reply.Version != pakekey.ProtocolVersion ||
		!slices.Contains(reply.Features, message.FeatureGroupControl) || len(reply.Bytes2) != pakekey.SaltSize {
		return nil, errNoOrigin
	}
	if err = A.Update(reply.Bytes); err != nil {
		return nil, fmt.Errorf("giá trị PAKE của origin không hợp lệ: %w", err)
	}
	keys, err := deriveControlKeys(A, room, initiator, reply.Bytes, reply.Bytes2)
	if err != nil {
		return nil, err
	}
	err = message.Send(conn, nil, message.Message{
		Type: message.TypePAKEConfirm, Version: pakekey.ProtocolVersion, Bytes: keys.ConfirmationA,
	})
	if err != nil {
		return nil, err
	}
	confirm, err := receiveMessage(conn, nil, pakeStepTimeout)
	if err != nil || confirm.Type != message.TypePAKEConfirm || !pakekey.Confirm(keys.ConfirmationB, confirm.Bytes) {
		// Đã gặp đúng origin mà xác nhận không khớp (origin đóng kết nối khi thấy
		// thẻ của mình sai): gần như chắc chắn là sai 2 từ cuối của mã.
		return nil, errWrongCode
	}
	return keys.EncryptionKey, nil
}

// originPAKE: phía origin. request là tin PAKE đầu tiên member gửi tới.
func originPAKE(conn *comm.Comm, room, password string, request message.Message) ([]byte, error) {
	if request.Type != message.TypePAKE || request.Version != pakekey.ProtocolVersion ||
		!slices.Contains(request.Features, message.FeatureGroupControl) || string(request.Bytes2) != controlCurve {
		return nil, errors.New("có kết nối lạ vào room của nhóm (không phải croc group cùng phiên bản)")
	}
	B, err := pakekey.Init([]byte(password), 1, controlCurve, pakekey.PurposeGroup, room)
	if err != nil {
		return nil, err
	}
	if err = B.Update(request.Bytes); err != nil {
		return nil, fmt.Errorf("giá trị PAKE của member không hợp lệ: %w", err)
	}
	responder := append([]byte(nil), B.Bytes()...)
	salt := make([]byte, pakekey.SaltSize)
	if _, err = rand.Read(salt); err != nil {
		return nil, err
	}
	keys, err := deriveControlKeys(B, room, request.Bytes, responder, salt)
	if err != nil {
		return nil, err
	}
	err = message.Send(conn, nil, message.Message{
		Type: message.TypePAKE, Version: pakekey.ProtocolVersion,
		Bytes: responder, Bytes2: salt,
		Features: []string{message.FeatureGroupControl},
	})
	if err != nil {
		return nil, err
	}
	confirm, err := receiveMessage(conn, nil, pakeStepTimeout)
	if err != nil || confirm.Type != message.TypePAKEConfirm || !pakekey.Confirm(keys.ConfirmationA, confirm.Bytes) {
		return nil, errWrongMemberCode
	}
	err = message.Send(conn, nil, message.Message{
		Type: message.TypePAKEConfirm, Version: pakekey.ProtocolVersion, Bytes: keys.ConfirmationB,
	})
	if err != nil {
		return nil, err
	}
	return keys.EncryptionKey, nil
}

// deriveControlKeys tính khóa phiên và 2 thẻ xác nhận từ kết quả PAKE. Mọi giá
// trị đã trao đổi (room, 2 giá trị PAKE, salt) đều được đưa vào, nên kẻ đứng
// giữa sửa bất kỳ giá trị nào thì hai bên sẽ ra khóa khác nhau.
func deriveControlKeys(p *pake.Pake, room string, initiator, responder, salt []byte) (pakekey.Keys, error) {
	shared, err := p.SessionKey()
	if err != nil {
		return pakekey.Keys{}, err
	}
	return pakekey.Derive(shared, pakekey.Context{
		Purpose: pakekey.PurposeGroup, Room: room, Curve: controlCurve,
		Initiator: initiator, Responder: responder, Salt: salt,
	})
}

// ---------------------------------------------------------------------------
// Vào room
// ---------------------------------------------------------------------------

// waitForMember: origin vào room thứ n rồi chờ (có thể rất lâu) tới khi một
// member tới và làm PAKE thành công.
func waitForMember(ctx context.Context, relay, relayPass string, code groupCode, n int) (*controlConn, error) {
	room := controlRoom(code.roomWords, n)
	conn, _, observed, err := tcp.ConnectToTCPServer(relay, relayPass, room, relayDialTimeout)
	if err != nil {
		return nil, err
	}
	// Khi ctx bị hủy (origin dừng), đóng kết nối để lệnh đọc bên dưới thoát ra.
	stopClose := context.AfterFunc(ctx, conn.Close)
	defer stopClose()
	first, err := receiveMessage(conn, nil, 0)
	if err != nil {
		conn.Close()
		return nil, err
	}
	key, err := originPAKE(conn, room, code.pakeWords, first)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return newControlConn(conn, key, observed), nil
}

// joinedControl là kết quả khi member đã vào nhóm.
type joinedControl struct {
	ctl  *controlConn
	room int // số thứ tự room đã vào
}

// joinControl: member thử lần lượt các room ctl-1, ctl-2... của nhóm.
//   - Relay báo room đầy (F1: "relay admission rejected") → thử room sau.
//   - Vào được nhưng không có origin trả lời → dừng lượt dò này, trả errNoOrigin
//     (origin luôn giữ các room đang chờ liền nhau, nên đã gặp room trống thì
//     các room sau cũng trống). Người gọi chờ một chút rồi dò lại từ đầu.
//   - Gặp origin nhưng sai mật khẩu → errWrongCode, không thử tiếp.
func joinControl(ctx context.Context, relay, relayPass string, code groupCode) (*joinedControl, error) {
	for n := 1; n <= maxControlRooms; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		room := controlRoom(code.roomWords, n)
		conn, _, observed, err := tcp.ConnectToTCPServer(relay, relayPass, room, relayDialTimeout)
		if err != nil {
			if isRoomFull(err) {
				continue
			}
			if isRateLimited(err) {
				return nil, errRelayRateLimited
			}
			return nil, fmt.Errorf("không vào được relay %s: %w", relay, err)
		}
		stopClose := context.AfterFunc(ctx, conn.Close)
		key, err := memberPAKE(conn, room, code.pakeWords)
		stopClose()
		if err != nil {
			conn.Close()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
		return &joinedControl{ctl: newControlConn(conn, key, observed), room: n}, nil
	}
	return nil, errNoOrigin
}

// isRoomFull nhận ra lỗi "room đã đủ 2 người" của relay. Đường handshake
// thường chỉ trả lỗi chung "relay admission rejected" (F1).
func isRoomFull(err error) bool {
	text := err.Error()
	return strings.Contains(text, "relay admission rejected") || strings.Contains(text, "room full")
}

// isRateLimited nhận ra lỗi "relay đang giới hạn số lần vào room" (F7): mặc
// định 30 lần/phút cho mỗi IP nguồn và cho mỗi room (src/tcp/admission.go).
// Lỗi này có thể đã đi qua croc và redact.Error nên so theo chữ.
func isRateLimited(err error) bool {
	return err != nil && isRateLimitedText(err.Error())
}

func isRateLimitedText(text string) bool {
	return strings.Contains(text, "rate limited")
}
