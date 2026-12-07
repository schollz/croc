# Hiểu GĐ1–2 để tự trình bày với thầy

Tài liệu này giải thích **những gì đã chạy được** ở GĐ1 (kênh điều khiển, gửi `seq`/`par`) và GĐ2 (chuyển tiếp, kiểm tra SHA-256, cấm nguồn). Không có code mới; mọi tên hàm và số dòng đều khớp với nhánh `nvl-group` ngày 04/12/2026.

- [0. Bức tranh lớn trong 1 phút](#0-bức-tranh-lớn-trong-1-phút)
- [1. Sơ đồ một lần chạy p2p với 3 member](#1-sơ-đồ-một-lần-chạy-p2p-với-3-member)
- [2. Đọc log thật, từng dòng](#2-đọc-log-thật-từng-dòng)
- [3. Những chỗ đã sửa trong mã croc gốc](#3-những-chỗ-đã-sửa-trong-mã-croc-gốc)
- [4. 8 câu thầy có thể hỏi](#4-8-câu-thầy-có-thể-hỏi)

---

## 0. Bức tranh lớn trong 1 phút

**Ví dụ đời thường: phát tài liệu cho lớp.** Thầy có 1 bản tài liệu, cần phát cho 30 bạn.
- Cách cũ (croc gốc, chế độ `seq`/`par`): thầy tự photo 30 lần. Máy photo của thầy (= đường upload của người gửi) là cổ chai.
- Cách của nhóm (`p2p`): thầy đưa cho bạn A. A có bản rồi thì A cũng photo được. Vòng sau thầy đưa B, A đưa C; vòng sau nữa 4 người cùng photo… Số người có tài liệu **tăng gấp đôi mỗi vòng**.
- Để không ai "photo lệch": thầy gửi riêng cho từng bạn một **dấu vân tay** của bản gốc, trong phong bì niêm phong. Bạn nào nhận bản photo thì so vân tay. Sai thì báo thầy, và thầy **cấm** người photo lệch đó photo tiếp.

| Khái niệm | Ví dụ đời thường | Trong code |
|---|---|---|
| Relay | Quán cà phê để hẹn gặp. Quán chỉ xếp hai người vào cùng một bàn, không đọc thư của họ | `croc relay` (không sửa) |
| Room | Số bàn trong quán. Mỗi bàn đúng 2 ghế | tên room = chuỗi hex 64 ký tự |
| Mã nhóm 4 từ | Câu ám hiệu: 2 từ đầu cho biết số bàn (đã mã hóa), 2 từ sau là mật khẩu chỉ người trong nhóm biết | `codes.go`, `codephrase.GenerateGroup` |
| PAKE | Hai người cùng biết một mật khẩu ngắn, chứng minh với nhau là mình biết, rồi cùng tạo ra một chìa khóa mạnh. Mật khẩu **không bao giờ được nói ra** | `control.go`: `memberPAKE`, `originPAKE` |
| Kênh điều khiển | Đường điện thoại riêng, đã mã hóa, giữa thầy và từng bạn: chỉ để nói "gửi cho ai, đã xong chưa" | `controlConn` |
| Phiên croc | Một lần giao bưu kiện (file) giữa đúng 2 người, có khóa riêng | `runSend`, `runReceive` |
| SHA-256 | Dấu vân tay của file: sửa 1 byte là vân tay khác hẳn | `hash.go` |
| Local relay | Mỗi máy gửi tự mở một "quầy nhận hàng" ngay tại nhà mình, để người nhận trong LAN tới thẳng | croc gốc, `Options.IP` (D8) |

---

## 1. Sơ đồ một lần chạy p2p với 3 member

**Các vai:** S = origin (máy có file gốc), R = relay, M1, M2, M3 = member.

```text
                       R (relay: chỉ là điểm hẹn)
           kênh điều khiển ▲      ▲      ▲  (mỗi member một kênh, đã mã hóa)
                           │      │      │
   S ──────────────────────┴──────┴──────┘
   │
   │ dữ liệu file: đi THẲNG giữa các máy trong LAN (không qua R)
   ▼
  Vòng 1:  S ─► M1
  Vòng 2:  S ─► M2        M1 ─► M3        (M1 vừa nhận xong đã gửi tiếp)
```

Dưới đây là từng bước. Mỗi khung ghi **file : hàm** theo đúng thứ tự gọi.

### Bước 1. S tạo nhóm

```text
S> croc-nvl.exe group send --expect 3 --mode p2p phim.bin

src/cli/group.go : groupSend            đọc cờ, gọi package group
└─ src/group/origin.go : NewOrigin
   ├─ hash.go     : fileSHA256          tính vân tay SHA-256 (đọc từng khối, không nạp cả file vào RAM)
   ├─ crocrun.go  : newLimiter          (nếu có --throttleUpload) → croc.NewUploadLimiter
   ├─ codes.go    : NewGroupCode        → codephrase.GenerateGroup  = "cloth-mummy-comic-mousy"
   └─ codes.go    : parseGroupCode      → codephrase.SplitGroup     = room "cloth-mummy" + PAKE "comic-mousy"
└─ origin.go : Origin.Run               vòng lặp sự kiện chính (mọi trạng thái chỉ sửa ở đây)
   ├─ origin_print.go : printHeader     in mã nhóm + lệnh cho member
   └─ origin.go : acceptMembers         mở sẵn max(4, expect+2) = 5 room: ctl-1 … ctl-5
      └─ control.go : waitForMember     vào room controlRoom("cloth-mummy", n), ngồi chờ
```
Tên room thứ n = `hex(SHA-256("croc-group-v1|ctl-n|cloth-mummy"))` ([codes.go: controlRoom](../src/group/codes.go#L43)). Relay chỉ thấy chuỗi hex này.

### Bước 2. Member vào nhóm (tìm room + PAKE)

```text
M> $env:CROC_SECRET = "cloth-mummy-comic-mousy"
M> croc-nvl.exe group join

src/cli/group.go : groupJoin
└─ member.go : RunMember → joinWithRetry → control.go : joinControl
   với n = 1, 2, 3 ...
     tcp.ConnectToTCPServer(relay, controlRoom(..., n))       (hàm có sẵn của croc)
       relay báo "relay admission rejected" (room đã đủ 2 người, F1)
         → control.go : isRoomFull → thử room n+1
     control.go : memberPAKE  ◄──── PAKE ────►  control.go : originPAKE (phía S)
        M → S : PAKE         (giá trị A, đường cong "p256", dấu hiệu "croc-group-v1")
        S → M : PAKE         (giá trị B, salt 32 byte)
        M → S : PAKE-confirm (thẻ xác nhận của M)
        S → M : PAKE-confirm (thẻ xác nhận của S)
     → control.go : deriveControlKeys: hai bên có CÙNG khóa phiên (purpose "group-control")
```
Từ đây mọi tin trên kênh điều khiển đi qua [control.go: controlConn.send](../src/group/control.go#L59): `encode` (protocol.go) → `message.Send` của croc (nén + mã hóa bằng khóa phiên).

### Bước 3. hello / welcome

```text
M → S : group-hello   {tên máy, IP relay nhìn thấy, IP dùng để tới relay, các IP LAN}
        member.go : RunMember
S     : origin.go : readHello → sự kiện evMemberJoined → onMemberJoined   (cấp memberID)
S → M : group-welcome {memberID, tên file, kích thước, SHA-256 GỐC, chế độ, giới hạn tốc độ}
M     : member.go : readWelcome   (kiểm tra tên file an toàn, tạo bộ giới hạn tốc độ)

Sau đó, chạy song song suốt buổi:
S : origin.go : readMember   đọc tin của M; 15 s im lặng = M rớt mạng
M : member.go : heartbeat    5 s gửi một "tôi còn sống"
```

### Bước 4. Bắt đầu và lập lịch

```text
đủ --expect 3 người → origin.go : requestStart
sau mỗi sự kiện và mỗi 1 s → origin_assign.go : schedule
   └─ schedule.go : planTransfers(waiting=[#1,#2,#3], nguồn=[origin], slots=1)
        topology.go : subnetTopology (đoán cùng cụm LAN theo dải /24)
        → origin chỉ gửi 1 lượt một lúc → chọn (origin → #1)
   └─ origin_assign.go : startAssignment(origin, #1)
        codes.go    : newTransferCode   = "qwhzkplm-abcdefgh-..."  (BÍ MẬT, chỉ đi trên kênh mã hóa)
        schedule.go : transferDeadline  = 30 s + kích thước/tốc độ + 60 s
        go crocrun.go : runSend(...)    = croc.NewCtx + croc Send, chạy trong goroutine
```

### Bước 5. Truyền file trong một lượt

```text
S (bên trong croc Send, phần croc gốc):
  1. mở local relay ngay trên S (cổng 9009 + 4 cổng dữ liệu)
  2. vào room của lượt này trên relay chung (room = hash 2 từ đầu của code croc)
  3. ★ gọi OnRelayReady("9009")              ← chỗ nhóm thêm vào croc.go
      → sự kiện evSendReady → origin_assign.go : onSenderReady
          routeFor: IP của S + cổng → "192.168.1.47:9009", đường "lan"   (D8)
S → M1 : group-assign {role "recv", code croc, route "lan", senderAddr "192.168.1.47:9009", deadline}

M1 : member.go : startReceive → receiveAssignment
       crocrun.go : runReceive(..., Options.IP = "192.168.1.47:9009") → croc Receive
M1 ──TCP thẳng──► local relay của S (1 cổng điều khiển + 4 cổng dữ liệu)
       croc tự làm PAKE riêng của lượt (purpose "peer-transfer") → mã hóa → gửi dữ liệu
```
Vì có `Options.IP`, M1 nối thẳng tới S. Relay chung R **không nhìn thấy một byte nào** của file.

### Bước 6. Kiểm tra SHA-256

```text
M1 : file nằm trong thư mục tạm  .croc-group\luot-1\phim.bin
     hash.go : verifyFile
       kích thước == welcome.Size ?   (nhanh, so trước)
       SHA-256    == welcome.SHA256 ? (giá trị GỐC do S gửi ở bước 3)
         đúng → os.Rename ra thư mục nhận → M1 → S : group-done
         sai  → xóa                        → M1 → S : group-failed {hash_mismatch}
S  : origin.go : onMemberMessage → origin_assign.go : onDone
       #1 = done, sourceSince = bây giờ   → từ giờ M1 là một NGUỒN
```

### Bước 7. Member gửi tiếp (GĐ2)

```text
schedule → planTransfers(waiting=[#2,#3], nguồn=[origin, #1])
   #2: ưu tiên "không phải origin" → chọn #1     → lượt #2: #1 → #2
   #3: #1 đã bận (slots 1)          → chọn origin → lượt #3: origin → #3

startAssignment(#1, #2):  S → M1 : group-assign {role "send", code croc mới}
M1 : member.go : startSend → sendAssignment → crocrun.go : runSend(..., OnRelayReady)
     croc của M1 vào relay → callback → M1 → S : group-ready {LocalRelayPort "9014"}
S  : onMemberMessage → onSenderReady → routeFor
S → M2 : group-assign {role "recv", senderAddr "IP của M1:9014"}
M2 ──TCP thẳng──► local relay của M1 → nhận → verifyFile với SHA-256 CỦA ORIGIN → group-done
```

### Bước 8. Nếu nguồn gian lận (GĐ2)

```text
M2 : verifyFile sai → M2 → S : group-failed {hash_mismatch}
S  : origin_assign.go : onFailedReport
       failAssignment   → dừng cả 2 phía, M2 quay lại hàng chờ
       banSource(#1)    → M1 không bao giờ được chọn làm nguồn nữa
schedule lần sau → M2 nhận lại từ một nguồn khác
```

### Bước 9. Kết thúc

```text
origin.go : allFinished   không còn ai "đang chờ" hay "đang nhận"
origin.go : finish        S → mọi M : group-finished {tổng thời gian}
                          origin_print.go : printSummary (bảng tổng kết)
M : member.go : loop      nhận group-finished → in "Cả nhóm đã nhận xong" → thoát
```

### Tóm tắt các tin nhắn

| Tin | Hướng | Bên gửi (file : hàm) | Bên nhận (file : hàm) |
|---|---|---|---|
| PAKE ×2, PAKE-confirm ×2 | M ↔ S | `control.go : memberPAKE` | `control.go : originPAKE` |
| `group-hello` | M → S | `member.go : RunMember` | `origin.go : readHello` |
| `group-welcome` | S → M | `origin.go : onMemberJoined` | `member.go : readWelcome` |
| `group-assign` (send) | S → nguồn | `origin_assign.go : startAssignment` | `member.go : startSend` |
| `group-ready` | nguồn → S | `member.go : sendAssignment` | `origin_assign.go : onSenderReady` |
| `group-assign` (recv) | S → đích | `origin_assign.go : onSenderReady` | `member.go : startReceive` |
| `group-done` / `group-failed` | M → S | `member.go : receiveAssignment` | `origin_assign.go : onDone` / `onFailedReport` |
| `group-cancel` | S → M | `origin_assign.go : stopBothSides` | `member.go : cancelAssignment` |
| `group-heartbeat` | M → S | `member.go : heartbeat` | `origin.go : readMember` |
| `group-finished` | S → mọi M | `origin.go : finish` | `member.go : loop` |

---

## 2. Đọc log thật, từng dòng

Lệnh đã chạy (04/12/2026, trên **một máy**, mỗi vai là một tiến trình riêng):

```powershell
.\scripts\group\thu-1-may.ps1          # mặc định: p2p, 3 member, file 20 MB
```

Vì cả nhóm chạy trên một máy nên mọi IP đều là `192.168.1.47` (IP wifi của máy). Relay chạy ở `127.0.0.1:9209`.

### 2.1 Màn hình origin (S)

```text
 1  Đang tính SHA-256 của phim-thu.bin ...
 2  croc group: người gửi gốc (origin)
 3    File:    phim-thu.bin (20.0 MiB)
 4    SHA-256: dcd6a55b742348c104bb91f4566cc1792108d3613398adc2a5de8dede6e9beae
 5    Chế độ:  p2p (mỗi nguồn gửi tối đa 1 lượt cùng lúc)
 6    Relay:   127.0.0.1:9209
 7  Mã nhóm:  cloth-mummy-comic-mousy
 8    $env:CROC_RELAY = "127.0.0.1:9209"
 9    $env:CROC_SECRET = "cloth-mummy-comic-mousy"
10    .\croc-nvl.exe group join
11  Đang chờ thành viên: đủ 3 người sẽ tự bắt đầu; nhấn Enter để bắt đầu sớm.
12  09:28:03  [+] Thành viên #1 may-1 (192.168.1.47) đã vào nhóm. Hiện có 1 thành viên.
13  09:28:03  [+] Thành viên #2 may-3 (192.168.1.47) đã vào nhóm. Hiện có 2 thành viên.
14  09:28:03  [+] Thành viên #3 may-2 (192.168.1.47) đã vào nhóm. Hiện có 3 thành viên.
15  09:28:03  === Bắt đầu (đủ 3 thành viên): chế độ p2p, 3 thành viên ===
16  09:28:03  [→] Lượt #1: origin → #1 may-1 (lần 1, đi thẳng LAN, bên nhận nối tới 192.168.1.47:9009)
17  09:28:04  [✓] #1 may-1 nhận xong từ origin, SHA-256 khớp: 0.7 s, 30.3 MiB/s, đường lan, lần 1
18  09:28:04  [→] Lượt #3: origin → #3 may-2 (lần 1, đi thẳng LAN, bên nhận nối tới 192.168.1.47:9009)
19  09:28:04  [→] Lượt #2: #1 may-1 → #2 may-3 (lần 1, đi thẳng LAN, bên nhận nối tới 192.168.1.47:9014)
20  09:28:05  [✓] #2 may-3 nhận xong từ #1 may-1, SHA-256 khớp: 0.7 s, 27.3 MiB/s, đường lan, lần 1
21  09:28:05  [✓] #3 may-2 nhận xong từ origin, SHA-256 khớp: 0.7 s, 27.0 MiB/s, đường lan, lần 1
22  === Hoàn tất sau 1.5 s (chế độ p2p) ===
23  #  Thành viên  Kết quả  Xong lúc (s)  Nhận từ   Đường  Số lần thử  Đã gửi tiếp
24  1  may-1       done     0.7           origin    lan    1           1
25  2  may-3       done     1.5           #1 may-1  lan    1           0
26  3  may-2       done     1.5           origin    lan    1           0
27  Origin đã gửi 2 lượt (40.0 MiB), các thành viên gửi tiếp 1 lượt (20.0 MiB). Origin gửi cùng lúc nhiều nhất 1 lượt.
```

| Dòng | Bước | Giải thích |
|---|---|---|
| 1 | 1 | `NewOrigin` → `fileSHA256` đang tính vân tay của file |
| 2–6 | 1 | `printHeader`. Dòng 4 là SHA-256 gốc, sẽ gửi cho từng member trong `group-welcome`. Dòng 5: `--slots 1`, mỗi máy chỉ gửi 1 lượt một lúc |
| 7 | 1 | Mã nhóm do `codephrase.GenerateGroup` sinh. "cloth-mummy" dùng (sau khi băm) để đặt tên room; "comic-mousy" là mật khẩu PAKE |
| 8–10 | 1 | Lệnh để member chạy. Mã nhóm **được phép** in ra, vì member cần nó để vào. Code croc của từng lượt và mật khẩu relay thì **không bao giờ** được in |
| 11 | 1 | `acceptMembers` đã mở sẵn 5 room và đang chờ |
| 12–14 | 2 + 3 | Mỗi dòng `[+]` = một member đã làm xong PAKE và gửi `group-hello`; `onMemberJoined` cấp số thứ tự. **#n là thứ tự vào nhóm**, tên `may-x` do `--name` đặt. Ở đây may-3 vào trước may-2 nên may-3 là #2. IP hiển thị là `192.168.1.47` dù relay là `127.0.0.1`: hàm `routeIP` (netinfo.go) thấy địa chỉ loopback nên lấy IP của card mạng thật, vì máy khác không dùng được 127.0.0.1 |
| 15 | 4 | Đủ `--expect 3` → `requestStart` |
| 16 | 4 + 5 | `planTransfers` chọn origin → #1. Dòng này được in **khi croc của origin đã vào relay** (`OnRelayReady`, rồi `onSenderReady`). "bên nhận nối tới …:9009" là `Options.IP`, tức đi thẳng (D8) |
| 17 | 6 | may-1 nhận xong, tự so SHA-256 khớp, báo `group-done` → `onDone`. Từ giây này may-1 là một **nguồn** |
| 18–19 | 7 | `planTransfers` chạy lại: #2 được giao cho **may-1** (ưu tiên nguồn không phải origin), #3 cho origin. Hai lượt chạy **song song**, đây là vòng 2 |
| 18 trước 19? | 7 | Lượt #2 được tạo trước lượt #3, nhưng dòng `[→]` chỉ in khi **bên gửi đã sẵn sàng**. Origin tự chạy croc ngay trong tiến trình của mình nên sẵn sàng gần như tức thì. may-1 phải nhận `group-assign`, khởi động croc, vào relay, rồi gửi `group-ready` về, nên chậm hơn một chút |
| 19 (…:9014) | 7 | Local relay của may-1 lấy cổng 9014. Vì cả nhóm chạy trên **một máy**, cổng 9009–9013 đang bị local relay của origin (lượt #3) giữ, nên croc tự quét lên (F4). Trên laptop thật, may-1 sẽ dùng 9009 của máy nó |
| 20 | 6 + 7 | may-3 nhận **từ may-1**, và so với SHA-256 **của origin** chứ không phải của may-1 → khớp. Đây chính là tiêu chí GĐ2: "có người nhận file từ một người nhận khác" |
| 21 | 6 | may-2 nhận từ origin |
| 22–26 | 9 | `finish` → `printSummary`. "Xong lúc" tính từ lúc bắt đầu (dòng 15). "Đã gửi tiếp": may-1 đã gửi 1 lượt |
| 27 | 9 | Origin chỉ upload **2 lượt (40 MiB)**. Ở chế độ `seq`/`par`, origin phải gửi 3 lượt (60 MiB) |

Tốc độ 30 MiB/s ở đây không có ý nghĩa đo đạc, vì dữ liệu không đi qua wifi (mọi thứ trong một máy). Số đo thật phải lấy trên laptop thật.

> **Từ bước B (07/12)** màn hình origin có vài thay đổi nhỏ so với log trên. Sau các dòng 8–10 có thêm lệnh dạng bash (`export CROC_SECRET="…"`) cho member dùng Linux. Cột "Đã gửi tiếp" tách thành **"Gửi tiếp xong"** và **"Gửi tiếp hỏng"**. Dòng 27 thành `Origin gửi xong 2 lượt (40.0 MiB), hỏng 0 lượt. Thành viên gửi tiếp xong 1 lượt (20.0 MiB), hỏng 0 lượt.` Xem [PHASE2.md](PHASE2.md) mục 6.

### 2.2 Màn hình member

**may-1 (#1): nhận từ origin rồi gửi tiếp**
```text
09:28:03  Đang tìm nhóm qua relay 127.0.0.1:9209 ...                    ← bước 2: joinWithRetry / joinControl
09:28:03  Đã vào nhóm: bạn là thành viên #1. File: phim-thu.bin (20.0 MiB), SHA-256 dcd6a55b742348c1…
                                                                         ← bước 3: readWelcome; vân tay GỐC đã nằm trong máy
09:28:03  Đang chờ origin bắt đầu gửi...
09:28:03  [↓] Lượt #1: nhận từ origin (lần 1, đi thẳng LAN tới 192.168.1.47:9009)...
                                                                         ← bước 5: receiveAssignment, Options.IP
09:28:04  [✓] Đã nhận đủ từ origin, SHA-256 khớp (0.7 s, 30.3 MiB/s). Lưu tại ...\may-1\phim-thu.bin
                                                                         ← bước 6: verifyFile đúng → Rename → group-done
09:28:04      Từ giờ máy này có thể gửi tiếp cho người khác.
09:28:04  [↑] Lượt #2: gửi tiếp cho #2 may-3 (lần 1)...                  ← bước 7: startSend / sendAssignment
09:28:05  [↑] Lượt #2: đã gửi xong cho may-3 (0.8 s).                    ← croc Send của may-1 kết thúc
09:28:05  === Cả nhóm đã nhận xong sau 1.5 s ===                         ← bước 9: group-finished
```

**may-3 (#2): nhận từ một member khác**
```text
09:28:04  [↓] Lượt #2: nhận từ #1 may-1 (lần 1, đi thẳng LAN tới 192.168.1.47:9014)...
                                                     ← địa chỉ là local relay của MAY-1, do origin báo trong group-assign
09:28:05  [✓] Đã nhận đủ từ #1 may-1, SHA-256 khớp (0.7 s, 27.3 MiB/s).
                                                     ← so với SHA-256 trong group-welcome (của origin)
```

**may-2 (#3)** giống may-1 nhưng không được giao gửi tiếp: lúc nó nhận xong thì cả nhóm đã xong.

### 2.3 Dòng thời gian (gộp 4 màn hình)

```text
09:28:03  3 member vào nhóm → bắt đầu → vòng 1: origin → may-1
09:28:04  may-1 xong → vòng 2: origin → may-2  ‖  may-1 → may-3      (2 lượt song song)
09:28:05  may-2, may-3 xong → group-finished
          Máy có file: 1 → 2 → 4.  N = 3 member chỉ cần 2 vòng thay vì 3 lượt nối tiếp.
```

### 2.4 Khi có gian lận (log thật ngày 03/12, `thu-1-may.ps1 -Members 4 -Corrupt`)

```text
[→] Lượt #2: #1 may-1 → #2 may-2 (lần 1, đi thẳng LAN, ...)
[!] Lượt #2 #1 may-1 → #2 may-2 hỏng (hash_mismatch: file nhận từ #1 may-1 sai: SHA-256 cfccc35f29d8…, mong đợi b1dd6ae8ac80…)
    #2 may-2 quay lại hàng chờ, sẽ giao lại.
[⛔] Cấm nguồn #1 may-1: gửi file sai SHA-256 ở lượt #2. Từ giờ máy này không được gửi tiếp nữa.
[→] Lượt #5: origin → #2 may-2 (lần 2, ...)
[✓] #2 may-2 nhận xong từ origin, SHA-256 khớp ...
```
Đây là bước 8: `verifyFile` sai → `group-failed` → `onFailedReport` → `failAssignment` + `banSource` → `schedule` giao lại.

---

## 3. Những chỗ đã sửa trong mã croc gốc

**Nguyên tắc:** mọi thứ của nhóm nằm trong package mới `src/group/` và file `src/cli/group.go`. Trong các file có sẵn của croc, nhóm **thêm** 80 dòng và chỉ **sửa đúng 1 dòng cũ**: điều kiện kiểm tra mục đích trong `pakekey.Identities` (mục 3.3). Mỗi phần thêm vào đều là **tùy chọn**: không dùng thì croc chạy y như bản gốc. Lệnh `croc send`, `croc` (nhận) và `croc relay` không đổi. Kiểm chứng bằng `scripts/group/check-tests.ps1`: không có test gốc nào lỗi thêm.

**Nói về "tầng mạng" cho đúng.** croc chạy hoàn toàn ở **tầng ứng dụng** của mô hình TCP/IP, trên nền TCP. TCP (tầng 4) và IP (tầng 3) do Windows lo, nhóm không đụng tới. Nếu thầy hỏi theo mô hình **OSI 7 tầng**, các phần bên trong ứng dụng ứng với:
- **tầng 5, phiên:** hẹn gặp, mở và đồng bộ phiên;
- **tầng 6, trình diễn:** nén, mã hóa, thỏa thuận khóa;
- **tầng 7, ứng dụng:** ý nghĩa của các tin nhắn, file.

### 3.1 `OnRelayReady`: báo "bên gửi đã sẵn sàng"

- **Ở đâu:** khai báo trường ở [croc.go:155](../src/croc/croc.go#L155); gọi ở [croc.go:1951-1953](../src/croc/croc.go#L1951), trong `Send`, ngay sau khi vào được room trên relay (`connectRelayControl`, dòng 1935) và trước khi chờ bên nhận (`senderWaitForHandshake`, dòng 1954). 11 dòng.
- **Sửa gì:** thêm một hàm "gọi lại" (callback) tùy chọn. croc gọi nó đúng 1 lần, truyền theo **cổng local relay** của phiên gửi.
- **Vì sao cần:**
  1. **F5:** bên nhận vào room trước bên gửi quá 5 s thì croc báo `local discovery failed`. Trễ 0,5–5 s thì không lỗi nhưng **mất đường LAN**, dữ liệu đi vòng qua relay. Đã đo ở giai đoạn 0: 5,1 s, rồi 2,1 s qua relay. Vì vậy origin phải biết **chính xác** lúc bên gửi sẵn sàng, chứ không "chờ đại 3 giây".
  2. **D8:** có cổng thì bên nhận nối thẳng bằng `Options.IP = "IP bên gửi:cổng"`. Không phải dò multicast nữa: multicast có thể bắt nhầm bên gửi khác (F12), và trên máy dev nó còn không hoạt động.
- **Đời thường:** người giao hàng nhắn "tôi đã đứng ở cổng số 9009" rồi mới gọi người nhận ra lấy. Không gọi người nhận ra đứng chờ khi shipper còn chưa tới.
- **Tầng:** tầng phiên (5): đồng bộ thời điểm mở phiên giữa hai bên. Thông tin truyền lên là một cổng TCP (địa chỉ tầng 4).
- **Test:** `TestOnRelayReady`. Hàm được gọi đúng 1 lần, **trước** khi bên nhận vào, và trả đúng cổng.

### 3.2 `UploadLimiter` + `NewUploadLimiter`: một "vòi nước" cho cả máy

- **Ở đâu:** trường ở [croc.go:161](../src/croc/croc.go#L161); hàm tạo ở [croc.go:167](../src/croc/croc.go#L167); dùng ở [croc.go:512-514](../src/croc/croc.go#L512). croc đã có sẵn chỗ kiểm tra giới hạn trước mỗi khối dữ liệu ([croc.go:4010](../src/croc/croc.go#L4010), `ReserveN`). 24 dòng.
- **Sửa gì:** cho phép nhiều phiên gửi **dùng chung một bộ giới hạn**. Nếu có `UploadLimiter` thì croc dùng nó thay cho bộ giới hạn riêng của phiên.
- **Vì sao cần (D15):** `--throttleUpload` gốc giới hạn **từng phiên**. Ở chế độ `par`, origin chạy 3 phiên cùng lúc thì thực tế được dùng 3 lần băng thông, nên bảng so sánh seq/par/p2p sẽ sai. Thí nghiệm của đề tài là "đường upload hẹp **của một máy**".
- **Đời thường:** cả nhà dùng **một vòi nước** chứ không phải mỗi người một vòi. Cách hoạt động là "xô vé" (token bucket): mỗi giây đổ thêm một số vé vào xô; gửi 1 byte tốn 1 vé; hết vé thì phải chờ. Xô phải chứa được ít nhất một khối dữ liệu (64 KiB), nếu không thì khối đó chờ mãi; vì vậy `NewUploadLimiter` đặt dung tích xô theo đúng quy tắc của croc.
- **Tầng:** tầng ứng dụng, điều tiết lưu lượng (traffic shaping). Ý tưởng giống "điều khiển luồng" của TCP ở tầng 4, nhưng làm ở ứng dụng.
- **Test:** hai phiên dùng chung giới hạn 512 KiB/s mất **2,1 s** (lý thuyết 2,0 s); dùng giới hạn riêng chỉ **0,6 s** (lý thuyết 0,5 s).

### 3.3 `pakekey`: thêm mục đích `group-control`

- **Ở đâu:** [pakekey.go:27](../src/pakekey/pakekey.go#L27) (hằng mới, 3 dòng kèm chú thích) và [pakekey.go:55](../src/pakekey/pakekey.go#L55): dòng kiểm tra cũ được sửa để thêm `PurposeGroup` vào danh sách hợp lệ. Đây là dòng cũ duy nhất bị sửa trong toàn bộ croc.
- **Sửa gì:** cho phép PAKE với mục đích mới "group-control".
- **Vì sao cần:** PAKE của croc trộn **mục đích + tên room** vào danh tính hai bên và vào khóa. Nhờ vậy khóa tạo cho việc này không dùng nhầm được cho việc khác ("phân tách miền"). Kênh điều khiển nhóm là một việc mới nên cần tên mới; nếu không, croc báo lỗi `unsupported PAKE purpose`.
- **PAKE là gì, nói ngắn:** hai người biết chung một mật khẩu ngắn ("comic-mousy"). Họ trao đổi vài con số toán học, chứng minh với nhau rằng mình biết mật khẩu, và cùng tạo ra một khóa mạnh. Mật khẩu **không đi trên mạng**. Kẻ nghe lén không thể đem các con số về nhà để thử mật khẩu; muốn đoán thì phải kết nối thật, và mỗi lần kết nối chỉ được đoán một lần.
- **Đời thường:** cùng một chùm chìa, nhưng chìa làm cho "phòng họp" thì không mở được "kho hàng".
- **Tầng:** tầng trình diễn (6), phần bảo mật: thỏa thuận khóa và mã hóa.
- **Test:** `TestGroupPurposeIsAcceptedAndSeparated`. Cùng mật khẩu, cùng room, nhưng khác mục đích thì ra khóa khác.

### 3.4 `message`: 11 loại tin `group-*`

- **Ở đâu:** [message.go:63-79](../src/message/message.go#L63). 19 dòng.
- **Sửa gì:** đặt tên cho 11 loại tin (`group-hello`, `group-welcome`, `group-assign`…), cộng dấu hiệu `FeatureGroupControl = "croc-group-v1"`. Nội dung từng tin là JSON, nằm trong trường `Bytes` của kiểu `message.Message` có sẵn (định nghĩa trong [protocol.go](../src/group/protocol.go)).
- **Vì sao cần:** dùng lại khung tin nhắn của croc (F10). `message.Send` của croc tự nén và mã hóa, nên nhóm không phải tự viết phần mã hóa. Dấu hiệu "croc-group-v1" giúp origin nhận ra và từ chối mọi thứ không phải croc group lỡ lạc vào room của nhóm.
- **Đời thường:** các mẫu phiếu trong văn phòng: phiếu đăng ký, phiếu giao việc, phiếu báo xong. Ai cầm phiếu cũng biết phải làm gì.
- **Tầng:** tầng ứng dụng (7): định nghĩa giao thức, tức "các loại gói tin và ý nghĩa của chúng". Phần nén và mã hóa khi gửi thuộc tầng 6.

### 3.5 `codephrase`: sinh và tách mã nhóm 4 từ

- **Ở đâu:** [codephrase.go:119](../src/codephrase/codephrase.go#L119) (`GenerateGroup`), [codephrase.go:127](../src/codephrase/codephrase.go#L127) (`SplitGroup`). 21 dòng.
- **Sửa gì:** sinh 4 từ ngẫu nhiên (`crypto/rand`) từ danh sách 1296 từ EFF của croc; tách thành 2 từ đầu + 2 từ sau. Khi tách phải dùng lại hàm có sẵn `effWordSequence`, vì danh sách có từ `yo-yo` chứa dấu gạch nối, nên không tách đơn giản bằng dấu "-" được.
- **Vì sao cần (D13, mục 6.6 của brief):** 2 từ đầu, sau khi băm, đặt tên room; 2 từ sau chỉ làm mật khẩu PAKE. Relay chỉ thấy hash của 2 từ đầu nên **không dò ngược được mật khẩu**. Nếu băm cả mã 3 từ thì người chạy relay có thể thử hết khoảng 2,2 tỉ khả năng trong vài phút. Hai nhóm chỉ trùng room khi trùng cả 2 từ đầu, xác suất 1/1.679.616.
- **Đời thường:** câu ám hiệu có hai phần: "bàn số 7" (ai trong quán cũng thấy) và "mật khẩu" (chỉ người trong nhóm biết). Lộ số bàn không làm lộ mật khẩu.
- **Tầng:** tầng phiên (5): đặt tên điểm hẹn (room). Phần 2 từ sau là đầu vào bí mật cho tầng 6.
- **Test:** `TestGenerateAndSplitGroup`, `TestSplitGroupSupportsHyphenatedWords`, `TestSplitGroupRejectsOtherCodeShapes`.

### 3.6 `cli.go`: đăng ký lệnh

- 1 dòng: `groupCommand(),` trong danh sách lệnh ([cli.go:115](../src/cli/cli.go#L115)). Phần còn lại của lệnh nằm trong file mới `src/cli/group.go`.

### Bảng tóm tắt

| Chỗ sửa | Số dòng | Vì sao | Tầng (OSI) | Test |
|---|---|---|---|---|
| `OnRelayReady` | 11 thêm | F5 (thời điểm), D8 (cổng để nối thẳng) | 5 | `TestOnRelayReady` |
| `UploadLimiter`, `NewUploadLimiter` | 24 thêm | Giới hạn upload theo máy, đo công bằng (D15) | 7 (điều tiết lưu lượng) | `TestSharedUploadLimiter...` |
| `PurposeGroup` | 3 thêm + 1 sửa | Khóa riêng cho kênh điều khiển | 6 | `TestGroupPurpose...` |
| `TypeGroup*`, `FeatureGroupControl` | 19 | Giao thức tin nhắn của nhóm | 7 (nén/mã hóa: 6) | `TestEncodeDecodeRoundTrip` |
| `GenerateGroup`, `SplitGroup` | 21 | Mã 4 từ, relay không dò được mật khẩu (D13) | 5 | `TestGenerateAndSplitGroup` |
| `groupCommand()` | 1 | Thêm lệnh `croc group` | 7 | — |

**Không sửa:** `src/tcp` (relay), `src/comm` (đóng khung gói tin TCP), `src/crypt` (mã hóa). Vì vậy `croc relay` gốc dùng được cho `croc group`.

---

## 4. 8 câu thầy có thể hỏi

**1. Relay có đọc được file hay các tin điều khiển không?**
Không. Relay chỉ nối hai ống TCP với nhau (như quán xếp hai người vào cùng bàn). Kênh điều khiển được mã hóa bằng khóa PAKE (mật khẩu là 2 từ cuối của mã nhóm, mà relay không có). Dữ liệu file trong LAN đi **thẳng** giữa các máy, không qua relay. Nếu một lượt phải đi qua relay (dự phòng D8), dữ liệu vẫn được croc mã hóa đầu cuối.

**2. Origin vẫn điều phối thì có còn là P2P không?**
Là mô hình **lai**, giống BitTorrent có tracker. Phần **dữ liệu** là P2P thật: ai có file đúng thì gửi tiếp, và origin chỉ upload 2 trên 3 lượt (log mục 2, dòng 27). Phần **điều phối** (ai gửi cho ai) nằm ở origin. Origin không phải máy chủ riêng mà chính là laptop của người gửi, đúng yêu cầu "không VPS, không máy chủ riêng" (D2).

**3. Nếu máy chuyển tiếp sửa file thì sao?**
Bên nhận phát hiện. SHA-256 gốc đi **thẳng từ origin** tới từng member qua kênh mã hóa, trong `group-welcome`. Bên nhận so file với giá trị đó (`verifyFile`), không dùng giá trị do máy chuyển tiếp tự khai. Sai thì báo `hash_mismatch`, origin cấm máy đó (`banSource`) và giao lại từ nguồn khác. Demo được bằng `--corrupt-forward` (log mục 2.4).

**4. Vì sao p2p nhanh hơn, và nhanh hơn bao nhiêu?**
Số máy có file tăng gấp đôi mỗi vòng (1 → 2 → 4 → 8…), nên N member chỉ cần khoảng log₂(N+1) vòng thay vì N lượt nối tiếp. Đo trên 1 máy, 4 member, file 20 MB, mỗi máy giới hạn 4 MiB/s: `seq` 29,4 s, `par` 20,9 s, `p2p` **14,9 s**, và origin chỉ upload **một nửa** (40 MiB thay vì 80 MiB). Giới hạn đặt cho **từng máy** (dùng chung cho mọi lượt của máy đó), nên so sánh công bằng.

**5. Mã nhóm và tên room tính thế nào? Sao không băm cả mã cho chắc?**
Room thứ N = `SHA-256("croc-group-v1|ctl-N|" + 2 từ đầu)`, còn 2 từ sau là mật khẩu PAKE. Nếu băm cả mã thì tên room trở thành "đáp án để kiểm tra": người chạy relay thử lần lượt mọi mã có thể có, băm rồi so với tên room, và thử hết khoảng 2,2 tỉ khả năng chỉ trong vài phút. Tách hai phần thì relay không có gì để đem về thử.

**6. Vì sao phải sửa croc (`OnRelayReady`)? Chờ vài giây không được à?**
Thử nghiệm giai đoạn 0 cho thấy bên nhận vào room trước bên gửi quá 5 s thì lỗi `local discovery failed`, còn trễ 0,5–5 s thì không lỗi nhưng mất đường LAN, dữ liệu đi vòng qua relay. "Chờ vài giây" thì máy chậm vẫn lỗi, còn máy nhanh thì mất thời gian vô ích. Callback cho biết **đúng lúc** bên gửi sẵn sàng, kèm cổng để bên nhận nối thẳng. Thay đổi chỉ 11 dòng, không đặt callback thì croc chạy y như cũ.

**7. Làm sao chứng minh dữ liệu đi thẳng trong LAN?**
Có 3 cách:
- Log của origin ghi `đi thẳng LAN, bên nhận nối tới <IP máy gửi>:9009`.
- Trên máy gửi, `watch-connections.ps1` hoặc `resmon` cho thấy kết nối và tốc độ gửi lớn tới **IP của máy nhận**, không tới IP của relay.
- Wireshark: lọc theo IP hai laptop thì thấy các gói dữ liệu lớn, còn với relay chỉ có vài gói điều khiển nhỏ.

Nếu không nối thẳng được (ví dụ wifi chặn), lượt đó hỏng sau tối đa khoảng 5 s và lần sau tự đi qua relay (D8).

**8. Một máy rớt mạng giữa chừng thì sao?**
Member gửi `group-heartbeat` mỗi 5 s. Origin 15 s không nghe gì thì coi member đó đã rớt (`onMemberGone`): mọi lượt nó đang nhận **hoặc đang gửi tiếp** đều bị hủy, và người đang nhận từ nó quay lại hàng chờ để nhận từ nguồn khác. Ngoài ra mỗi lượt có **deadline** (30 s + kích thước/tốc độ + 60 s); một member thất bại 5 lần thì bị đánh dấu `failed` để nhóm vẫn kết thúc được.

---

### Tự ôn nhanh trước buổi gặp thầy (5 phút)

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass
.\scripts\group\thu-1-may.ps1                              # chỉ vào dòng 16–21 và 27 của mục 2.1
.\scripts\group\thu-1-may.ps1 -Members 4 -Corrupt          # chỉ vào dòng [⛔] Cấm nguồn
go test -count=1 -run "TestPlanTransfers|TestOnRelayReady" -v ./src/group ./src/croc
```
