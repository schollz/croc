// Package group thêm lệnh `croc group`: gửi MỘT file cho CẢ NHÓM.
//
// Hai vai:
//   - origin (người gửi gốc, `croc group send`): giữ file gốc và điều phối cả nhóm.
//   - member (thành viên, `croc group join`): nhận file. Từ GĐ2, member nhận
//     xong còn gửi tiếp cho người khác.
//
// Hai loại kết nối:
//
//  1. Kênh điều khiển (control.go). Mỗi member có một kênh riêng tới origin,
//     đi qua một room trên relay. Hai bên làm PAKE (purpose "group-control")
//     bằng 2 từ cuối của mã nhóm, sau đó mọi tin nhắn đều được mã hóa. Trên
//     kênh này chỉ có tin nhỏ: hello, welcome, assign, ready, done...
//  2. Phiên croc (crocrun.go). Mỗi lượt truyền file là một phiên croc chuẩn
//     giữa 2 máy, với một code croc ngẫu nhiên riêng (codes.go). Trong LAN,
//     bên nhận nối thẳng tới local relay của bên gửi (quyết định D8).
//
// Một lượt truyền (assignment) diễn ra theo thứ tự:
//
//	origin: sinh code → bắt đầu croc Send → croc gọi OnRelayReady(cổng)
//	origin → member: group-assign (code, "IP:cổng" của bên gửi)
//	member: croc Receive → kiểm tra kích thước + SHA-256
//	member → origin: group-done (hoặc group-failed)
//
// Origin xử lý mọi sự kiện trong MỘT vòng lặp duy nhất (origin.go), nên trạng
// thái của nhóm không bao giờ bị hai goroutine sửa cùng lúc.
//
// Toàn bộ thiết kế: docs/BRIEF_CHO_AI.md.
package group
