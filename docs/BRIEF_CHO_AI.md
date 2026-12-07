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
| D8 | (Chốt 02/12) Lượt truyền **trong cùng cụm**: bên nhận nối thẳng tới local relay của đúng bên gửi bằng `Options.IP = "<IP LAN bên gửi>:<cổng local relay>"` (cổng lấy từ callback `OnRelayReady`, mục 6.5). Không nối được trong timeout ngắn → lượt đó `failed`; lần giao lại (attempt+1) **bỏ `Options.IP`** và đi qua relay như croc thường. Log ghi mỗi lượt đi đường `lan` hay `relay` | Tránh F12 (bắt nhầm bên gửi); Wireshark rõ ràng |
| D9 | (Chốt 02/12) Relay trong LAN: phân cụm bằng **probe mọi cặp member** (≤ 5 máy → ≤ 20 lần thử song song). `group-hello` vẫn mang IP mà relay nhìn thấy (dùng khi relay ở Internet) nhưng chưa dùng để gom nhóm. Dự phòng nếu chậm tiến độ: gom theo dải /24 của IP LAN | F8 |
| D10 | (Chốt 02/12) Thêm purpose `group-control` vào `src/pakekey` cho kênh điều khiển | F10 |
| D11 | (Chốt 02/12) Script đọc log là lệnh Go `croc group report <file.jsonl>` | Không phải cài Python |
| D12 | (Chốt 02/12) Mọi phiên croc trong `croc group` chạy với `Quiet: true`; giao diện của `croc group` in ra stdout | F11: `Send` tự in code croc và mật khẩu relay |
| D13 | (Chốt 03/12) Mã nhóm là **4 từ EFF** (danh sách từ của croc). Room kênh điều khiển thứ N = `hex(SHA-256("croc-group-v1\|ctl-N\|" + 2 từ đầu))`; mật khẩu PAKE = 2 từ sau, không bao giờ gửi tới relay. Hàm sinh/tách mã 4 từ đặt trong `src/codephrase` | Tránh relay dò ngược ra mã (mục 6.6); 2 nhóm chỉ đụng room với xác suất 1/1.679.616 |
| D15 | (Chốt 03/12) `--throttleUpload` là giới hạn **của mỗi máy**: mọi phiên gửi trên cùng một máy dùng chung một bộ giới hạn (`croc.Options.UploadLimiter`, tạo bằng `croc.NewUploadLimiter`). Origin gửi giá trị này cho mọi member trong `group-welcome` | Giới hạn theo từng phiên làm chế độ `par` được dùng N lần băng thông, bảng so sánh sẽ sai |
| D16 | (Chốt 03/12) GĐ2 cài luôn bộ lập lịch mục 7 (`planTransfers`), với "bản đồ mạng" tách riêng sau interface `topology`: GĐ2 đoán cụm theo dải /24 của IP tới relay; GĐ3 chỉ thay `topology` bằng kết quả probe | Chuyển tiếp cần một bộ lập lịch; tách `topology` để GĐ3 chỉnh theo kết quả LAN thật mà không sửa phần lập lịch |
| D14 | (Chốt 03/12) Chia lại giai đoạn (mục 9): GĐ1 kênh điều khiển + `OnRelayReady` + D8 + chế độ `seq`/`par`; GĐ2 chuyển tiếp + kiểm tra SHA-256 + cấm nguồn; GĐ3 lập lịch `p2p` + probe có kiểm tra memberID; GĐ4 log, report, hướng dẫn demo | Chế độ `par` cần kênh điều khiển để phát code mà không in ra màn hình, và cần D8 vì origin chạy nhiều phiên gửi cùng lúc |

Ngoài phạm vi: gửi thư mục, chia mảnh kiểu BitTorrent, giao diện đồ họa, tự viết đục lỗ NAT, máy chủ điều phối riêng.

## 3. Những sự thật về croc cần biết (đã đối chiếu mã nguồn ngày 02/12/2026)

> Số dòng tính theo mã gốc ở commit `63ed9a0d`, trước khi nhóm sửa. Sau khi sửa `src/croc/croc.go` (mục 6.5), số dòng trong file đó lệch đi vài dòng. Chữ **đậm** là chỗ khác hoặc thêm so với bản brief đầu tiên.

| # | Sự thật | Vị trí | Hệ quả cho nhóm |
|---|---|---|---|
| F1 | Mỗi room trên relay chứa đúng 2 kết nối; người thứ 3 bị relay trả `"room full"`. **Nhưng phía client không thấy chữ `room full`**: hàm handshake thường chỉ trả lỗi chung `relay admission rejected` (chỉ đường "fast admission" mới trả `relay room full`) | `src/tcp/tcp.go:117` (`admitToRoom`), `:633`, `:1068-1073`, `:937-939` | Member dò `-ctl-N`: coi lỗi `relay admission rejected` là "room đầy, thử N+1" |
| F2 | Code đúng 4 từ chữ thường a–z: room = SHA-256(`"từ1-từ2"` + `"croc"`), PAKE dùng `"từ3-từ4"`. Code 3 từ: room chỉ từ 1 từ đầu, dễ đụng room khi nhiều cặp chạy song song. **`Parse` thử khớp "3 từ EFF" trước; code 4 từ × 8 chữ ngẫu nhiên không khớp nên luôn vào nhánh 4 từ. `codephrase.Generate()` chỉ sinh code 3 từ EFF** | `src/codephrase/codephrase.go:194-222`, `:105` | Tự viết hàm sinh code 4 từ × 8 chữ bằng `crypto/rand` |
| F3 | Kênh điều khiển ở cổng đầu (9009), kênh dữ liệu ở các cổng sau (relay báo danh sách trong "banner"; mặc định 4 kết nối). **Danh sách cổng của bên gửi lấy từ `Options.RelayPorts`: CLI đặt `9009..9013`, gọi như thư viện thì phải tự đặt; để trống sẽ lỗi `local relay needs at least one port`** | `src/croc/croc.go:2989` (`openRelayDataChannels`), `src/cli/cli.go:647-650`, `src/croc/local_relay.go:63` | Đặt `RelayPorts = 9009..9013` khi gọi `Send` |
| F4 | Bên gửi tự chạy local relay (quét cổng trống từ cổng đầu của `RelayPorts`, tối đa 200 cổng) và phát UDP multicast `239.255.255.250` (**và cả IPv6**) với nội dung `"croc"+cổng`. **Chỉ phát trong 30 s**; sau đó bên nhận chỉ còn cách hỏi `ips?` qua relay để biết IP LAN. **Trên máy đang chạy `croc relay` (đã chiếm 9009–9013), hoặc khi gửi song song, local relay dùng cổng 9014 trở lên** | `src/croc/local_relay.go:34`, `src/croc/croc.go:1480-1508` (`broadcastOnLocalNetwork`), `:1486` | Mở Windows Firewall theo **chương trình** `croc-nvl.exe`, không chỉ cổng 9009–9013 |
| F5 | Nếu bên nhận vào room trước bên gửi: bên nhận gửi `pake1` qua relay rồi chờ trả lời (bỏ qua ping). **Không có trả lời trong 5 s (`localProbeReadTimeout`) → lỗi `local discovery failed` và dừng hẳn. Trả lời tới sau 0,5 s (`localProbeResponseTimeout`) nhưng trước 5 s → không lỗi nhưng bỏ qua đường LAN, dữ liệu đi qua relay.** Kiểm chứng ở giai đoạn 0 | `src/croc/croc.go:395-396`, `:1709-1727` (`receiveControlFrame`), `:2224-2229` | Chỉ giao `assign` cho bên nhận sau khi bên gửi báo `ready` (6.5) |
| F6 | File ≥ 128 MiB với `--transport auto` có thể đi qua Tailcat/DERP của Tailscale. **`Transport: relay` chỉ tắt Tailcat; đường local relay (LAN) do `DisableLocal` quyết định nên vẫn hoạt động. Bên nhận không được đặt `Transport` khác `auto` (lỗi `transport selection is sender-only`)** | `src/croc/tailcat_negotiation.go:26`, `:225`, `src/croc/croc.go:439-441` | Bên gửi `Transport: croc.TransportRelay`; bên nhận để trống |
| F7 | Relay giới hạn mặc định 30 lần join/phút mỗi IP nguồn và mỗi room; tăng bằng `--source-join-limit`, `--room-join-limit`. **Giới hạn tính theo IP mà relay nhìn thấy: relay trong LAN thấy IP LAN riêng của từng máy; relay công cộng thấy chung 1 IP NAT cho cả lớp (và nhóm không chỉnh được giới hạn của nó)**. **(Đọc code 07/12) Mỗi lần client vào room tính 1 lần, kể cả khi room đã đầy (`room full`); lần bị từ chối vì vượt giới hạn thì không tính thêm. Client nhận lỗi `relay admission rate limited`. Tối đa 128 room đang chờ (room chờ lâu nhất bị đóng khi vượt), 64 handshake đang dở (32 mỗi IP), room sống tối đa 3 giờ. Mỗi phiên croc qua relay = 5 lần join mỗi bên (1 điều khiển + 4 kênh dữ liệu); đi thẳng LAN thì chỉ bên gửi join relay chung 1 lần** | `src/tcp/defaults.go:14-16`, `src/tcp/admission.go:37-60`, `src/tcp/tcp.go:117-160`, `:601-607`, `:1068-1072`, `src/croc/croc.go` (`openRelayDataChannels`), `src/cli/cli.go:175-176` | Chạy relay: `croc relay --source-join-limit 600 --room-join-limit 60`. **Relay công cộng: member dò lại 5 s một lần, bị giới hạn thì chờ 15 s rồi thử lại; tính toán ở PHASE3.md mục 3** |
| F8 | **Khác bản đầu.** Khi vào room, relay gửi lại `banner\|\|\|địa-chỉ` với địa chỉ = `RemoteAddr().String()`, tức **`IP:cổng` mà relay nhìn thấy**: relay công cộng → IP công cộng; **relay trong LAN → IP LAN**. `tcp.ConnectToTCPServer` trả giá trị này trong `ipaddr`; bên trong `Send`/`Receive` thì croc đi qua `connectRelayControl` → `tcp.HandshakeTCPServerCapability` | `src/tcp/tcp.go:553`, `:865`, `:1051-1053`, `src/croc/relay_dial.go:116-122` | Không gom nhóm theo IP này khi relay ở LAN (D9). Vẫn gửi trong `group-hello` (bỏ phần cổng) |
| F9 | croc tự kết nối lại và resume tối đa 10 lần | `src/croc/croc.go:79`, `:822` (`transferWithReconnect`) | — |
| F10 | Có sẵn cơ chế loại tin nhắn trong `src/message`; **`Message` chỉ có các trường chung (`Type, Version, Message, Bytes, Bytes2, Num, Features`)**; `message.Send(conn, key, msg)` nén rồi mã hóa bằng khóa. **Khóa lấy từ PAKE qua `pakekey.Init/Derive`, nhưng `pakekey.Identities` chỉ chấp nhận 3 purpose có sẵn. Mẫu làm PAKE 2 bên qua room relay: `guestPAKE`/`hostPAKE` trong `sshshare`. Relay gửi ping `[]byte{1}` mỗi giây cho người đang chờ một mình trong room** | `src/message/message.go:68-91`, `src/pakekey/pakekey.go:51-56`, `src/sshshare/protocol.go:109-257`, `src/tcp/tcp.go:343-367` | Nội dung tin nhóm là JSON đặt trong `Bytes`; thêm purpose `group-control` (D10); kênh điều khiển bỏ qua gói `[]byte{1}` |
| F11 | `croc.go` có thiết lập dùng chung toàn tiến trình: `New()` gọi `Debug()` đặt mức log chung; **`Quiet: true` thay `os.Stderr` bằng NUL cho cả tiến trình và không đặt lại. `Send` luôn in code croc ra stderr, và in cả `--pass <mật khẩu relay>` nếu mật khẩu khác mặc định. Test có sẵn của croc đã chạy 1 gửi + 1 nhận trong cùng tiến trình. Có `croc.NewCtx(ctx, opts)` để hủy phiên từ bên ngoài.** Thử nhiều cặp song song ở giai đoạn 0 | `src/croc/croc.go:442`, `:453-458`, `:1852-1873`, `src/croc/outdir_test.go:16`, `src/croc/ctx.go:62` | D12; dùng `NewCtx` cho deadline và `group-cancel` |
| F12 | **(Mới)** Bên nhận tìm bên gửi trong LAN bằng multicast và **lấy bên đầu tiên nghe thấy** (`Limit: 1`), còn local relay của bên gửi nhận **mọi room**. Khi có ≥ 2 phiên gửi cùng lúc trong một LAN (chế độ `par`, hoặc `p2p` từ lượt 2), bên nhận có thể vào nhầm local relay của cặp khác, ngồi một mình trong room và **chờ mãi** (vòng nhận chỉ bỏ qua ping, không có timeout). Kiểm chứng ở giai đoạn 0 | `src/croc/croc.go:2033-2046`, `src/croc/relay_dial.go:163-263`, `src/croc/ctx.go:33`, `src/croc/croc.go:2448` | Phương án A (D8) |

**Các trường `croc.Options` phải tự đặt khi gọi như thư viện** (CLI vốn đặt hộ, `src/cli/cli.go:652-686`): `Curve: "p256"`, `HashAlgorithm: "xxhash"`, `RelayPorts` (bên gửi), `MulticastAddress: "239.255.255.250"`, `Quiet: true`. Để trống `RelayAddress6`, nếu không croc sẽ thử song song cả relay IPv6 công cộng. Tên các trường ở mục 6.4 đều đúng với mã nguồn (`src/croc/croc.go:99-148`).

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
4. **Phân cụm LAN.** Origin gom sơ bộ theo IP công cộng (chỉ kết luận "khác mạng" khi hai máy có **IPv4** công cộng khác nhau; IPv6 không có NAT nên luôn probe), rồi yêu cầu các member trong mỗi nhóm thử kết nối TCP thẳng tới `IP LAN:cổng probe` của nhau (đã làm: timeout 1,5 s, cổng probe 9040–9049; PHASE3.md, PHASE4.md). Kết nối được thì cùng cụm. Lý do: cùng IP công cộng chưa chắc nói chuyện thẳng được (wifi trường chia subnet, client isolation, 4G dùng CGNAT).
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
| `group-assign` | origin → member | assignmentID, attempt, role (`send`/`recv`), peer, code croc, deadline, route (`lan`/`relay`); với bên nhận đi `lan`: thêm `IP LAN bên gửi:cổng local relay` (D8) |
| `group-ready` | member (gửi) → origin | assignmentID, cổng local relay của phiên gửi (D8) |
| `group-done` | member (nhận) → origin | assignmentID, SHA-256, số byte, thời gian (ms), route thực tế |
| `group-failed` | member → origin | assignmentID, lý do (`croc_error`, `hash_mismatch`, `size_mismatch`, `deadline`, `io_error`) |
| `group-cancel` | origin → member | assignmentID |
| `group-heartbeat` | member → origin | các assignment đang chạy |
| `group-finished` | origin → mọi member | tổng thời gian |

### 6.3 Code croc cho từng lượt
Origin sinh ngẫu nhiên bằng `crypto/rand`, dạng 4 từ × 8 chữ a–z (ví dụ `qwhzkplm-abcdefgh-...`), mỗi lượt và mỗi lần thử lại một code mới. Chỉ gửi qua kênh điều khiển đã mã hóa, không ghi vào log.

### 6.4 Lời gọi croc trong tiến trình
- Gửi: `croc.New(croc.Options{IsSender: true, SharedSecret: code, RelayAddress: relay, RelayPassword: pass, NoPrompt: true, DisableClipboard: true, NoUpdateCheck: true, Transport: croc.TransportRelay, ThrottleUpload: ...})`, rồi `croc.GetFilesInfo(...)` và `Send(...)`.
- Nhận: `croc.New(croc.Options{SharedSecret: code, RelayAddress: relay, RelayPassword: pass, NoPrompt: true, Overwrite: true, OutDir: <thư mục tạm của lượt>, ...})`, rồi `Receive()`.
- Kiểm tra lại tên trường trong `Options` trước khi dùng; nếu khác thì theo mã nguồn. (Đã kiểm tra 02/12: tên đúng; xem thêm danh sách trường phải tự đặt cuối mục 3.)
- Cả hai bên: `Quiet: true` (D12), gọi qua `croc.NewCtx(ctx, ...)` để hủy được khi quá deadline hoặc có `group-cancel`.
- Bên nhận đi đường `lan` (D8): thêm `IP: "<IP LAN bên gửi>:<cổng local relay>"`; đi đường `relay`: để trống `IP`.

### 6.5 Sửa nhỏ trong croc
Thêm vào `croc.Options` một callback `OnRelayReady func(localRelayPort string)`, gọi khi bên gửi đã vào room trên relay (sau `connectRelayControl` thành công, trước `senderWaitForHandshake` trong `Send`, `src/croc/croc.go:1903-1919`). Tham số là cổng điều khiển của local relay mà phiên gửi này đang chạy (rỗng nếu `DisableLocal`), dùng cho D8. Đây là cách báo `group-ready` chắc chắn, thay cho việc chờ cố định vài giây. Callback để `nil` thì croc chạy y như cũ. Giữ thay đổi trong `croc.go` nhỏ nhất có thể và có unit test.

### 6.6 Mã nhóm, room kênh điều khiển và bảo mật (D13)

**Cách tính.** Mã nhóm gồm 4 từ lấy ngẫu nhiên (`crypto/rand`) từ danh sách 1296 từ EFF của croc, ví dụ `apple-river-stone-candle`.
- *Phần room* = 2 từ đầu (`apple-river`). Room thứ N của kênh điều khiển = `hex(SHA-256("croc-group-v1|ctl-N|apple-river"))`, ví dụ N = 1, 2, 3…
- *Phần PAKE* = 2 từ sau (`stone-candle`). Chỉ dùng làm mật khẩu PAKE (purpose `group-control`, gắn với tên room), **không bao giờ gửi đi**, kể cả gửi cho relay.

**Vì sao không băm cả mã để làm tên room.** Relay nhìn thấy tên room. Nếu tên room = SHA-256(toàn bộ mã), thì người chạy relay có thể thử lần lượt mọi mã có thể có, băm từng mã và so với tên room:
- Mã 3 từ EFF: 1296³ ≈ 2,2 tỉ khả năng. Một laptop băm SHA-256 được hàng chục triệu lần mỗi giây trên mỗi nhân CPU, nên **thử hết chỉ mất vài phút**.
- Tìm ra mã tức là biết luôn mật khẩu PAKE. Khi đó người chạy relay có thể đứng giữa kênh điều khiển: đọc SHA-256, đọc code croc của từng lượt, giả làm origin.
- PAKE vốn được thiết kế để chống đoán mật khẩu: kẻ tấn công chỉ được đoán **một lần cho mỗi lần kết nối** và không kiểm tra đoán thử "tại chỗ" được. Băm cả mã vào tên room sẽ phá đúng tính chất đó.

Croc gốc tránh vấn đề này bằng cách tách code: từ làm room khác từ làm mật khẩu PAKE (F2). `croc group` làm giống hệt. Relay chỉ biết hash của 2 từ đầu, hoàn toàn không biết gì về 2 từ sau. Muốn giả làm origin, kẻ tấn công phải đoán đúng 2 từ sau ngay trong một lần PAKE (xác suất 1/1.679.616 mỗi lần thử).

**Đụng room giữa 2 nhóm** chỉ xảy ra khi trùng cả 2 từ đầu: xác suất 1/1.679.616 cho mỗi cặp nhóm. Code 3 từ của croc gốc chỉ dùng 1 từ cho room nên xác suất là 1/1296. Nếu có đụng, PAKE sẽ thất bại (khác mật khẩu) và member thử room tiếp theo, không lộ dữ liệu.

**Cách member tìm origin (F1).** Origin luôn giữ sẵn vài room đang chờ (`ctl-1`, `ctl-2`…, mở thêm khi có người vào). Member thử lần lượt từ `ctl-1`: relay từ chối (`relay admission rejected`, nghĩa là room đầy) thì thử room sau; vào được nhưng không có origin trả lời PAKE trong vài giây thì cũng thử room sau.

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

Origin ghi `logs/<groupID>.jsonl`, mỗi dòng một sự kiện, thời gian UTC đến mili giây: `group_created`, `member_joined`, `cluster_formed`, `group_started`, `assign`, `sender_ready`, `transfer_done` (bytes, durationMs), `transfer_failed`, `holder_banned`, `member_offline`, `group_finished` (totalMs). Các sự kiện `assign`, `transfer_done`, `transfer_failed` có trường `route` (`lan`/`relay`) và `attempt` (D8). Không ghi code croc, khóa hay mật khẩu relay.

Kèm một script nhỏ (Python hoặc Go) đọc log và in: thời gian cả nhóm xong, thời gian từng người, số lượt trong cùng cụm hay khác cụm, số lần thử lại.

Thí nghiệm: N ∈ {2, 3, 4} (theo số máy thật), file 100 MB và 800 MB ngẫu nhiên, ép tốc độ bằng `--throttleUpload` để mô phỏng đường upload hẹp, mỗi điểm đo 3 lần. Wireshark trên máy origin: đếm luồng dữ liệu ra, chứng minh trong LAN dữ liệu đi giữa các IP `192.168.x.x` và với relay chỉ có gói điều khiển.

## 9. Giai đoạn thực hiện (chia lại 03/12, D14)

| Giai đoạn | Việc | Xong khi | Hạn |
|---|---|---|---|
| 0. Thử nghiệm sớm | Build croc trên Windows; chạy `croc relay` trên 1 laptop; thử F5 (bên nhận vào trước), F11 (nhiều Client trong 1 tiến trình), `--transport relay` có còn đi thẳng trong LAN, wifi trường có chặn kết nối thẳng, F12 (2 bên gửi cùng lúc trong 1 LAN thì bên nhận có vào nhầm không) | Có ghi chú kết quả từng câu trong `docs/PHASE0.md` | 03/12 |
| 1. Kênh điều khiển + gửi `seq`/`par` | Mã nhóm 4 từ (6.6), kênh điều khiển (6.1, các tin hello/welcome/assign/ready/done/failed/cancel/heartbeat/finished), callback `OnRelayReady` (6.5), D8 (đi thẳng bằng `Options.IP`, hỏng thì lần sau qua relay), `croc group send --mode seq\|par` và `croc group join` | 3 người nhận đủ file từ origin, SHA-256 khớp, không lộ code croc/mật khẩu relay | 04/12 |
| 2. Chuyển tiếp | Member nhận xong trở thành nguồn và gửi tiếp khi được giao; kiểm tra SHA-256; cấm nguồn gửi sai | Có người nhận file từ người nhận khác | 06/12 |
| 3. Lập lịch `p2p` + phân cụm | Lập lịch mục 7, probe LAN (bên trả lời phải xác nhận đúng memberID, vì card mạng ảo có thể trùng IP), deadline, giao lại | Tự chạy hết nhóm không cần thao tác tay | 08/12 |
| 4. Đo đạc + demo | Log JSONL, `croc group report`, 3 chế độ, Wireshark, `docs/DEMO.md` (và phiếu thử nhóm `docs/THU_NHOM.md`), tập demo | Bảng số liệu và kịch bản demo | 09/12 |

Hết mỗi giai đoạn dừng lại để nhóm chạy thử trên laptop thật rồi mới làm tiếp.

Nếu chậm tiến độ: GĐ3 bỏ probe, gom cụm theo dải /24 của IP LAN (D9); bỏ cấm nguồn; giữ lại các phần còn lại.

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
