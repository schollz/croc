# Bản mô tả sản phẩm cho AI: croc group (nhóm 3, NVL)

> Tài liệu này dành cho trợ lý AI giúp nhóm lập trình. Đọc hết trước khi viết code. Nếu có điểm nào mâu thuẫn hoặc không làm được, hãy hỏi lại nhóm thay vì tự đổi hướng.

## 0. Cách làm việc với nhóm

- Nhóm 4 sinh viên môn Lập trình mạng, **cả nhóm mới học Go**. Giải thích bằng tiếng Việt, đơn giản, từng bước nhỏ; mỗi đoạn code mới phải kèm giải thích nó làm gì và vì sao.
- Máy Windows, dùng PowerShell. Lệnh ví dụ phải chạy được trên PowerShell.
- Sản phẩm nộp là **một buổi demo trực tiếp**, hạn khoảng 2 tuần kể từ 26/11/2026. Thầy sẽ hỏi; mỗi thành viên phải giải thích được phần mình làm. Ưu tiên code dễ hiểu hơn code thông minh.
- Làm theo từng giai đoạn ở mục 9. Mỗi giai đoạn phải chạy được và demo được trước khi sang giai đoạn sau.

## 1. Đề tài

croc (github.com/schollz/croc, bản v11) gửi file P2P giữa **đúng 2 máy**, có mã hóa đầu cuối. Muốn gửi một file cho N người thì người gửi phải gửi N lần, đường upload của người gửi thành nút thắt.

Yêu cầu của thầy cho nhóm: nhiều người cùng một mạng local thì người gửi chỉ cần gửi cho một người, rồi người đó gửi tiếp cho người khác. Trong LAN dữ liệu đi thẳng giữa các máy, không qua relay. Không có "nhóm trưởng" cố định: **ai đã nhận đúng file thì gửi tiếp được** (thiết kế peer-to-peer).

## 2. Các quyết định đã chốt (không đổi nếu nhóm chưa đồng ý)

| # | Quyết định | Lý do |
|---|---|---|
| D1 | **Sửa trực tiếp mã nguồn croc** (fork), thêm lệnh con `croc group`. Không viết chương trình riêng gọi croc từ bên ngoài | Thầy yêu cầu sửa mã nguồn croc |
| D2 | **Không có máy chủ riêng, không VPS.** Người gửi gốc (origin) tự làm điều phối | Nhóm không có máy chủ; gần ý P2P của thầy |
| D3 | Relay: `croc relay` chạy trên một laptop trong LAN (hoặc relay công cộng của croc). Relay chỉ là điểm hẹn và đường dự phòng | Không cần máy chủ |
| D4 | Mỗi cặp gửi–nhận là **một phiên croc chuẩn** (room riêng, PAKE riêng, mã hóa đầu cuối giữ nguyên) | PAKE chỉ cho 2 bên; giữ bảo mật và resume có sẵn |
| D5 | Gọi croc **như thư viện trong cùng tiến trình** (`croc.New(...)`, `Send`, `Receive`), không chạy tiến trình con | Tránh đọc stdout, tránh lỗi thoát mã 0 mà không nhận gì |
| D6 | Store-and-forward: nhận đủ file, kiểm tra SHA-256, rồi mới gửi tiếp | Đơn giản, đủ cho 2 tuần |
| D7 | Phạm vi bắt buộc là **trong cùng LAN**. Người ở mạng khác (qua Internet) là phần mở rộng | Hạn 2 tuần |

Ngoài phạm vi: gửi thư mục, chia mảnh kiểu BitTorrent, giao diện đồ họa, tự viết đục lỗ NAT, máy chủ điều phối riêng.

## 3. Những sự thật về croc cần biết (đã đối chiếu mã nguồn)

| # | Sự thật | Vị trí |
|---|---|---|
| F1 | Mỗi room trên relay chứa đúng 2 kết nối; người thứ 3 nhận `"room full"` | `src/tcp/tcp.go`, `admitToRoom` |
| F2 | Code 4 từ chữ thường a–z: room = SHA-256(2 từ đầu + "croc"), PAKE dùng 2 từ sau. Code 3 từ EFF chỉ dùng 1 từ cho room, dễ đụng room khi nhiều cặp chạy song song | `src/codephrase/codephrase.go`, `Parse` |
| F3 | Kênh điều khiển ở cổng 9009, kênh dữ liệu ở các cổng sau (mặc định 4 kết nối) | `openRelayDataChannels` |
| F4 | Bên gửi tự chạy local relay (quét cổng trống từ 9009, tối đa 200 cổng) và phát UDP multicast `239.255.255.250`; bên nhận trong LAN tự đi thẳng tới đó | `local_relay.go`, `broadcastOnLocalNetwork` |
| F5 | Nếu bên nhận vào room trước bên gửi, bước thăm dò LAN chờ tới 5 s (`localProbeReadTimeout`) rồi có thể báo `local discovery failed`. **Suy luận từ code, phải thử ở giai đoạn 0** | `src/croc/croc.go` |
| F6 | File ≥ 128 MiB với `--transport auto` có thể đi qua Tailcat/DERP của Tailscale. Dùng transport `relay` để giữ dữ liệu trên đường của mình | `tailcat_negotiation.go` |
| F7 | Relay giới hạn mặc định 30 lần join/phút mỗi IP nguồn và mỗi room. Cả lớp sau một NAT nên phải chạy relay với `--source-join-limit 600 --room-join-limit 60` | `src/tcp/defaults.go`, `src/cli/cli.go` |
| F8 | Khi kết nối tới relay, `tcp.ConnectToTCPServer(...)` trả về `ipaddr` = IP công cộng relay nhìn thấy | `src/tcp/tcp.go` |
| F9 | croc tự kết nối lại và resume tối đa 10 lần | `transferWithReconnect` |
| F10 | Có sẵn cơ chế loại tin nhắn trong `src/message` (ví dụ `TypePAKE`, `TypeFileInfo`) và hàm `message.Send(conn, key, msg)` mã hóa bằng khóa phiên | `src/message/message.go` |
| F11 | `croc.go` có biến/thiết lập dùng chung toàn tiến trình (ví dụ `Debug()` đặt mức log chung, `Quiet` thay `os.Stderr`). **Phải thử chạy nhiều `Client` song song trong một tiến trình** ở giai đoạn 0 | `src/croc/croc.go` |

Luồng đọc code: `main.go` → `src/cli` → `src/croc` → `src/tcp`.

## 4. Kiến trúc

```
                 relay (croc relay trên 1 laptop)
                  ▲  chỉ điểm hẹn + gói điều khiển
                  │
 origin S ──kênh điều khiển (mã hóa) ──► mỗi member
    │
    │ dữ liệu file: phiên croc từng cặp, trong LAN đi thẳng
    ▼
  A ──► B        S ──► C        (lượt 2: ai có file đều gửi)
  A ──► D        B ──► E ...    (lượt 3)
```

Thành phần, tất cả nằm trong binary croc đã sửa:

| Thành phần | Lệnh | Việc |
|---|---|---|
| Origin | `croc group send <file>` | Tính SHA-256, tạo mã nhóm, giữ kênh điều khiển với từng member, phân cụm LAN, lập lịch, ghi log, báo hoàn tất |
| Member | `croc group join` (mã qua `CROC_SECRET`) | Kết nối kênh điều khiển, báo IP LAN, chạy probe, nhận file, kiểm tra SHA-256, trở thành nguồn và gửi tiếp khi được giao |
| Relay | `croc relay` | Như croc gốc, chỉ tăng giới hạn join (F7) |

Gợi ý vị trí code: package mới `src/group/` (điều phối, lập lịch, probe, log), lệnh mới trong `src/cli/cli.go`, loại tin nhắn mới trong `src/message`, và một sửa nhỏ trong `src/croc` (mục 6.5).

## 5. Luồng hoạt động

1. **Tạo nhóm.** Origin chạy `croc group send film.mp4 --expect 4`. Tính SHA-256 (đọc theo luồng, không nạp cả file vào RAM), sinh mã nhóm, in mã ra màn hình.
2. **Tham gia.** Mỗi member chạy `croc group join` với mã nhóm. Member mở kênh điều khiển tới origin qua relay: thử room `<nhóm>-ctl-1`, `-ctl-2`… cho tới khi không bị `room full` (F1). Hai bên làm PAKE như croc gốc để có khóa; mọi tin sau đó đều mã hóa (F10).
3. **Báo thông tin.** Member gửi `hello`: IP công cộng (lấy từ `ipaddr` relay trả về khi kết nối, F8; origin không tự thấy được vì relay chỉ nối ống), danh sách IP LAN (dải private), cổng probe, tên máy.
4. **Phân cụm LAN.** Origin gom sơ bộ theo IP công cộng, rồi yêu cầu các member trong mỗi nhóm thử kết nối TCP thẳng tới `IP LAN:cổng probe` của nhau (timeout 500 ms). Kết nối được thì cùng cụm. Lý do: cùng IP công cộng chưa chắc nói chuyện thẳng được (wifi trường chia subnet, client isolation, 4G dùng CGNAT).
5. **Bắt đầu** khi đủ `--expect` member hoặc người gửi nhấn Enter.
6. **Lập lịch và truyền** (lặp tới khi xong, mục 7):
   - Origin chọn một nguồn rảnh và một member đang chờ, sinh **code croc ngẫu nhiên 4 từ chữ thường** cho cặp này (F2), gửi `assign` cho bên gửi trước.
   - Bên gửi gọi `croc.New(...).Send(...)`, khi đã vào room trên relay thì báo `ready` (mục 6.5).
   - Origin chỉ lúc đó mới gửi `assign` cho bên nhận (tránh F5). Bên nhận gọi `Receive()` vào thư mục tạm riêng của lượt đó.
7. **Kiểm tra.** Bên nhận so kích thước và SHA-256 với giá trị origin đã gửi qua kênh điều khiển. Đúng thì chuyển file vào thư mục đích, gửi `done`, trở thành nguồn. Sai thì xóa, gửi `failed: hash_mismatch`; origin không giao việc cho nguồn đó nữa.
8. **Hoàn tất.** Khi mọi member đã `done`, origin gửi `finished` cho tất cả, in bảng thời gian và ghi log.

Vì SHA-256 đi thẳng từ origin tới từng member qua kênh đã mã hóa, nguồn chuyển tiếp không làm giả được giá trị so sánh. Ký số Ed25519 là tùy chọn, chỉ cần khi sau này có nhiều tầng điều phối.

## 6. Giao thức điều phối

### 6.1 Kênh
Kênh điều khiển origin ↔ member đi qua room trên relay, dùng lại `comm`, `pakekey`, `message` của croc. Tin nhắn là JSON, gửi bằng `message.Send` với khóa PAKE. Member gửi `heartbeat` mỗi 5 s; mất 15 s thì coi là rớt.

### 6.2 Tin nhắn mới (thêm vào `src/message`)

| Loại | Hướng | Nội dung chính |
|---|---|---|
| `group-hello` | member → origin | IP công cộng, danh sách IP LAN, cổng probe, tên máy (memberID cũ nếu đang kết nối lại) |
| `group-welcome` | origin → member | tên file, kích thước, SHA-256, memberID được cấp |
| `group-probe` | origin → member | danh sách địa chỉ cần thử |
| `group-probe-result` | member → origin | danh sách memberID kết nối được |
| `group-assign` | origin → member | assignmentID, role (`send`/`recv`), peer, code croc, deadline |
| `group-ready` | member (gửi) → origin | assignmentID |
| `group-done` | member (nhận) → origin | assignmentID, SHA-256, số byte, thời gian (ms) |
| `group-failed` | member → origin | assignmentID, lý do (`croc_error`, `hash_mismatch`, `size_mismatch`, `deadline`, `io_error`) |
| `group-cancel` | origin → member | assignmentID |
| `group-heartbeat` | member → origin | các assignment đang chạy |
| `group-finished` | origin → mọi member | tổng thời gian |

### 6.3 Code croc cho từng lượt
Origin sinh ngẫu nhiên bằng `crypto/rand`, dạng 4 từ × 8 chữ a–z (ví dụ `qwhzkplm-abcdefgh-...`), mỗi lượt và mỗi lần thử lại một code mới. Chỉ gửi qua kênh điều khiển đã mã hóa, không ghi vào log.

### 6.4 Lời gọi croc trong tiến trình
- Gửi: `croc.New(croc.Options{IsSender: true, SharedSecret: code, RelayAddress: relay, RelayPassword: pass, NoPrompt: true, DisableClipboard: true, NoUpdateCheck: true, Transport: croc.TransportRelay, ThrottleUpload: ...})`, rồi `croc.GetFilesInfo(...)` và `Send(...)`.
- Nhận: `croc.New(croc.Options{SharedSecret: code, RelayAddress: relay, RelayPassword: pass, NoPrompt: true, Overwrite: true, OutDir: <thư mục tạm của lượt>, ...})`, rồi `Receive()`.
- Kiểm tra lại tên trường trong `Options` trước khi dùng; nếu khác thì theo mã nguồn.

### 6.5 Sửa nhỏ trong croc
Thêm vào `croc.Options` một callback, ví dụ `OnRelayReady func()`, gọi khi bên gửi đã vào room trên relay (sau `connectRelayControl` trong `Send`). Đây là cách báo `group-ready` chắc chắn, thay cho việc chờ cố định vài giây. Giữ thay đổi trong `croc.go` nhỏ nhất có thể và có unit test.

## 7. Lập lịch

Chạy mỗi khi có sự kiện (`done`, `failed`, member mới, rớt) và mỗi 1 s:

```
waiting = member đang chờ, theo thứ tự tham gia
với mỗi w trong waiting:
    ứng viên = các nguồn đang online, rảnh (số lượt đang gửi < slots), không bị cấm,
               chưa thất bại với w ở lần gần nhất
    chọn theo ưu tiên:
        1. cùng cụm LAN với w
        2. không phải origin (để origin dành băng thông cho cụm chưa có nguồn)
        3. đang gửi ít nhất
        4. trở thành nguồn sớm nhất
    tạo assignment(nguồn → w)
```

- `slots` mặc định 1. Với slots = 1 và tốc độ như nhau, số máy có file tăng gấp đôi mỗi lượt.
- Deadline mỗi lượt: `30 s + kích thước / 1 MiB/s + 60 s`. Quá hạn hoặc `failed` thì hủy và giao lại; một member thất bại 5 lần thì đánh dấu FAILED.
- Nguồn bị báo `hash_mismatch` hoặc `size_mismatch` thì bị cấm trong nhóm đó.

Chế độ so sánh (cờ `--mode`) để đo đạc:
- `seq`: origin gửi lần lượt cho từng người.
- `par`: origin gửi song song cho tất cả.
- `p2p`: lập lịch như trên (mặc định).

## 8. Đo đạc và log

Origin ghi `logs/<groupID>.jsonl`, mỗi dòng một sự kiện, thời gian UTC đến mili giây: `group_created`, `member_joined`, `cluster_formed`, `group_started`, `assign`, `sender_ready`, `transfer_done` (bytes, durationMs), `transfer_failed`, `holder_banned`, `member_offline`, `group_finished` (totalMs). Không ghi code croc hay khóa.

Kèm một script nhỏ (Python hoặc Go) đọc log và in: thời gian cả nhóm xong, thời gian từng người, số lượt trong cùng cụm hay khác cụm, số lần thử lại.

Thí nghiệm: N ∈ {2, 3, 4} (theo số máy thật), file 100 MB và 800 MB ngẫu nhiên, ép tốc độ bằng `--throttleUpload` để mô phỏng đường upload hẹp, mỗi điểm đo 3 lần. Wireshark trên máy origin: đếm luồng dữ liệu ra, chứng minh trong LAN dữ liệu đi giữa các IP `192.168.x.x` và với relay chỉ có gói điều khiển.

## 9. Giai đoạn thực hiện (2 tuần)

| Giai đoạn | Việc | Xong khi |
|---|---|---|
| 0. Thử nghiệm sớm (2 ngày đầu) | Build croc trên Windows; chạy `croc relay` trên 1 laptop; thử F5 (bên nhận vào trước), F11 (nhiều Client trong 1 tiến trình), `--transport relay` có còn đi thẳng trong LAN, wifi trường có chặn kết nối thẳng | Có ghi chú kết quả từng câu |
| 1. Gửi song song | `croc group send` gửi cho N người bằng N phiên croc trong tiến trình (`--mode par`) | 3 người nhận đủ file |
| 2. Kênh điều khiển + chuyển tiếp | Tin nhắn mục 6.2, member nhận xong gửi tiếp khi được giao, kiểm tra SHA-256, callback 6.5 | Có người nhận file từ người nhận khác |
| 3. Lập lịch + phân cụm | Lập lịch mục 7, probe LAN, deadline, giao lại, cấm nguồn | Tự chạy hết nhóm không cần thao tác tay |
| 4. Đo đạc + demo | Log, script, 3 chế độ, Wireshark, tập demo | Bảng số liệu và kịch bản demo |

Nếu chậm tiến độ: bỏ phân cụm bằng probe (chỉ gom theo IP công cộng), bỏ cấm nguồn, giữ lại các phần còn lại.

## 10. Tiêu chí hoàn thành (demo)

- [ ] Một lệnh gửi, từ 3 người nhận trở lên, tất cả nhận đủ file và SHA-256 khớp.
- [ ] Có người nhận file từ một người nhận khác, không phải từ origin.
- [ ] Wireshark: dữ liệu lớn đi giữa các IP LAN; với relay chỉ có gói điều khiển.
- [ ] Origin upload ít hơn so với chế độ `seq`/`par`.
- [ ] Tự nhận ra các máy cùng local.
- [ ] Cố ý sửa 1 byte ở máy chuyển tiếp thì người nhận phát hiện và nhận lại từ nguồn khác.
- [ ] Origin chỉ báo hoàn tất khi mọi người đã xong.
- [ ] Bảng so sánh thời gian 3 chế độ, mỗi chế độ đo ít nhất 3 lần.

## 11. Yêu cầu về chất lượng code

- Unit test cho lập lịch (các tình huống: 1 nguồn nhiều người chờ, cùng cụm, nguồn bị cấm, slots = 2, member rớt) và cho sinh code.
- `go test ./...` phải chạy được; không làm hỏng test có sẵn của croc.
- Không thay đổi hành vi của `croc send` và `croc` (nhận) thông thường.
- Không ghi code croc, khóa hay mật khẩu relay vào log.
- Chú thích bằng tiếng Việt hoặc tiếng Anh đơn giản ở những chỗ khó.
