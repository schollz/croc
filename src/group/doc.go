// Package group thêm lệnh `croc group`: gửi MỘT file cho CẢ NHÓM.
//
// Hai vai:
//   - origin (người gửi gốc, `croc group send`): giữ file gốc và điều phối cả nhóm.
//   - member (thành viên, `croc group join`): nhận file. Từ GĐ2, member nhận
//     xong còn gửi tiếp cho người khác.
//
// Ba loại kết nối:
//
//  1. Kênh điều khiển (control.go). Mỗi member có một kênh riêng tới origin,
//     đi qua một room trên relay. Hai bên làm PAKE (purpose "group-control")
//     bằng 2 từ cuối của mã nhóm, sau đó mọi tin nhắn đều được mã hóa. Trên
//     kênh này chỉ có tin nhỏ: hello, welcome, probe, assign, ready, done...
//  2. Probe (probe.go, GĐ3). Kết nối TCP ngắn giữa các máy để biết ai nối
//     thẳng được tới ai (cùng cụm LAN). Bên trả lời phải chứng minh đúng
//     memberID bằng HMAC với khóa probe của nhóm.
//  3. Phiên croc (crocrun.go). Mỗi lượt truyền file là một phiên croc chuẩn
//     giữa 2 máy, với một code croc ngẫu nhiên riêng (codes.go). Nếu probe cho
//     thấy bên nhận nối được tới bên gửi, bên nhận nối thẳng tới local relay
//     của bên gửi (quyết định D8); nếu không thì đi qua relay chung.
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
// Đo đạc (GĐ4): origin ghi log JSONL logs/<groupID>.jsonl (eventlog.go);
// `croc group report` đọc log và in bảng (report.go). Xem docs/PHASE4.md.
//
// Toàn bộ thiết kế: docs/BRIEF_CHO_AI.md.
package group
