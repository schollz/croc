# Giai đoạn 3: Probe, phân cụm LAN, lập lịch p2p

Nhánh `nvl-group`. Mục tiêu GĐ3: origin **tự biết** máy nào nối thẳng được tới máy nào (cùng cụm LAN) bằng kết nối thử thật (probe). Lượt trong cùng cụm thì đi thẳng; lượt khác cụm thì đi relay **ngay từ lần đầu**, không tốn một lần thử đi thẳng rồi hỏng.

## 1. Đã làm gì

| Phần | Thay đổi |
|---|---|
| Lọc card mạng ảo | `lanIPs` chỉ lấy IPv4 của card **thật** (wifi, dây LAN). Bỏ card có tên vEthernet/WSL/Hyper-V, VMware/VMnet, VirtualBox/Host-Only, Docker/br-/veth/virbr, Tailscale/ZeroTier/WireGuard/WARP/VPN/tun, Loopback; bỏ 127.x và 169.254.x.x |
| Sửa lỗi chọn IP (bước A) | `routeIP`: khi kết nối tới relay là 127.x **hoặc đi qua card ảo/VPN**, lấy IP card thật đầu tiên. Bản cũ hỏi "đường ra mặc định" của máy nên khi bật Cloudflare WARP thì lấy nhầm `172.16.0.2` |
| Probe có kiểm tra memberID | Mỗi máy mở một cổng TCP probe. Bên trả lời phải gửi đúng memberID kèm HMAC tính bằng khóa probe của nhóm (mục 2) |
| Gom sơ bộ theo IP công cộng | Hai máy có IP công cộng **khác nhau** (relay ở Internet thấy) thì chắc chắn khác mạng: không probe, coi là khác cụm. Còn lại đều probe (relay ở LAN thấy IP LAN nên không gom được) |
| Bản đồ mạng có hướng | `probeTopology`: lượt nguồn → đích dùng kết quả "**đích** nối được tới **nguồn**", vì bên nhận là bên nối tới local relay của bên gửi. Ví dụ máy ảo NAT nối ra được máy trong LAN nhưng không ai nối vào được nó |
| Chờ probe rồi mới bắt đầu | Đủ người hoặc nhấn Enter thì origin chờ **mỗi member báo kết quả probe của chính nó** (member → origin và các máy khác, tối đa 5 s), in "Cụm LAN (theo probe)", rồi mới bắt đầu. Đó là các chiều cần để member đó **nhận** file. Probe ngược (máy cũ → member mới) **không** được chờ: nó chỉ cần khi member mới đã có file và gửi tiếp, tức là ít nhất một lượt sau; khi kết quả về, dòng "Cụm LAN" được in lại nếu thay đổi. Phiếu B+C bài 5a (08/12) thấy đúng điều này: "Bắt đầu" lúc 09:57:07, kết quả probe ngược lúc 09:57:09. Member vào muộn chưa probe xong thì chưa được giao lượt |
| Chọn đường | Probe hỏng hoặc không probe → `relay` ngay lần 1, dòng `[→]` ghi `vì probe cho thấy không nối thẳng được`. D8 (đi thẳng hỏng thì lần sau đi relay) vẫn giữ |
| Giới hạn của relay | Đọc code relay (mục 3). Member dò origin 5 s một lần (trước là 2 s). Bị relay từ chối vì vượt giới hạn thì origin, member và lượt truyền đều **chờ 15 s** rồi mới thử lại, không đốt hết 5 lần thử trong vài giây |
| Lập lịch mục 7, deadline, giao lại, 5 lần thì FAILED, member rớt thì hủy lượt liên quan | Đã có từ GĐ2; GĐ3 thêm test tích hợp "nguồn rớt mạng giữa lúc gửi tiếp" |
| Bảng cuối | Thêm cột **Cụm** (A là cụm của origin) |
| Firewall | `firewall.ps1` mở dải cổng 9009–9020 (trước là 9009–9013), ghi chú về mạng Public. **Sau bước C (PHASE4.md):** 9009–9039 cho relay/local relay, 9040–9049 cho probe (cổng probe cố định), gỡ rule Block do Windows tự tạo |

Không sửa thêm gì trong croc gốc (`src/croc`, `src/tcp`...).

## 2. Probe hoạt động thế nào

```text
origin                         member X (mới vào)                 member Y (đã có)
  │  ◄── group-hello: IP thật, cổng probe, IP relay thấy ──│
  │  ── group-welcome: ..., khóa probe (qua kênh mã hóa) ─►│
  │  ── group-probe: "thử origin, Y" ─────────────────────►│
  │  ── group-probe: "thử X" ─────────────────────────────────────────────────────►│
  │                               │── TCP tới IP:cổng probe của Y ──────────────────►│
  │                               │   "croc-group-probe-v1 <nonce>"                  │
  │                               │◄── "<memberID của Y> <HMAC(khóa, nonce|ID)>" ────│
  │  ◄── group-probe-result: "tới được origin qua 192.168.1.47 (2 ms), Y qua ..." │
```

- **Vì sao phải kiểm tra memberID:** nối được tới một IP chưa chắc là đúng máy. Card ảo có thể trùng IP giữa hai laptop (VirtualBox luôn là `192.168.56.1`); máy X thử IP đó có thể nối vào **chính nó**. Cổng probe của X sẽ trả lời bằng memberID của X, khác Y, nên bị loại.
- **Vì sao có HMAC:** IP đó cũng có thể là máy của một nhóm khác đang chạy croc group cùng lúc (cũng có memberID 2). Chỉ máy có khóa probe của nhóm mới tính được HMAC đúng. Khóa chỉ đi qua kênh điều khiển đã mã hóa và không bao giờ in ra (test `TestGroupNoSecretsOnScreen` kiểm tra cả khóa probe).
- **Thời gian chờ:** mỗi lần thử tối đa 1,5 s. Mọi IP của một máy được thử cùng lúc; IP nào trả lời đúng trước thì dùng IP đó.
- **Cụm để hiển thị:** hai máy cùng cụm nếu ít nhất một bên nối được tới bên kia. Lập lịch thì dùng kết quả có hướng.

## 3. Giới hạn của relay (đọc code `src/tcp`)

| Giới hạn | Giá trị mặc định | Ở đâu | Ý nghĩa với croc group |
|---|---|---|---|
| Số lần vào room mỗi IP nguồn | 30 / phút | `defaults.go:14`, `admission.go:37-60` | Mọi máy sau cùng một NAT (cả lớp dùng chung wifi) **dùng chung** 30 lần này trên relay công cộng |
| Số lần vào mỗi room | 30 / phút | như trên | Room `ctl-1` bị mọi member thử: vẫn dư với ≤ 5 member |
| Room đang chờ trên cả relay | 128, room chờ lâu nhất bị đóng | `tcp.go:117-160` | Relay công cộng đông người thì room chờ của origin (chờ lâu nhất) có thể bị đóng; origin tự mở lại sau 1 s |
| Handshake đang dở | 64 (32 mỗi IP) | `defaults.go` | Không đáng kể |
| Room sống tối đa | 3 giờ | `defaults.go` | Không đáng kể |

Chi tiết cách đếm:
- Mỗi lần client vào room tính **1 lần**, kể cả khi room đã đầy (`room full`). Lần bị từ chối vì vượt giới hạn thì **không** tính thêm. Client nhận lỗi `relay admission rate limited`.
- Một phiên croc đi **qua relay** = mỗi bên 5 lần (1 kênh điều khiển + 4 kênh dữ liệu). Đi **thẳng LAN** thì chỉ bên gửi vào relay chung 1 lần; bên nhận nối vào local relay của bên gửi.

Ước tính cho 1 nhóm 4 member, `--expect 4`, mọi lượt đi thẳng LAN:

| Việc | Số lần vào room |
|---|---|
| Origin mở sẵn `max(4, expect+2)` = 6 room chờ, rồi thêm 1 room mỗi khi có member vào | 6 + 4 = 10 |
| Member thứ k thử `ctl-1` … `ctl-k` | 1 + 2 + 3 + 4 = 10 |
| 4 lượt truyền, mỗi lượt bên gửi vào relay 1 lần | 4 |
| **Tổng** | **≈ 24 trong khoảng 1 phút** |

- **Mọi máy chung một NAT + relay công cộng:** 24/30, sát giới hạn. Thêm một lượt đi qua relay (+9) hoặc một nhóm khác chạy cùng lúc trên cùng wifi là vượt. Khi vượt, origin/member in `relay đang giới hạn số lần vào room (mặc định 30 lần/phút cho mỗi IP)` và **tự chờ 15 s** rồi thử lại, thay vì thất bại.
- **Máy ở các mạng khác nhau** (buổi thử nhóm): mỗi IP tự có 30 lần, origin dùng khoảng 10–12, mỗi member dưới 10: không lo.
- **Relay tự chạy trong LAN:** chạy với `--source-join-limit 600 --room-join-limit 60` như các hướng dẫn trước.
- Relay công cộng có thể được chủ relay cấu hình khác mặc định; nhóm không kiểm soát được. Đây là số theo mã nguồn.

## 4. Bản đồ code

### 4.1 Mỗi file trong `src/group` làm gì

| File | Việc |
|---|---|
| `doc.go` | Mô tả tổng quan package: hai vai, ba loại kết nối, thứ tự một lượt |
| `codes.go` | Sinh mã nhóm 4 từ, tách 2 từ đầu (tên room) và 2 từ sau (mật khẩu PAKE), tính tên room `ctl-N`, sinh code croc ngẫu nhiên cho từng lượt |
| `control.go` | Kênh điều khiển: vào room trên relay, làm PAKE, gửi/nhận tin đã mã hóa. Origin chờ ở room (`waitForMember`), member dò room (`joinControl`) |
| `protocol.go` | Định nghĩa nội dung (JSON) của từng loại tin `group-*` và hàm `encode`/`decode` |
| `netinfo.go` | Thông tin mạng của máy: IP card thật (lọc card ảo), IP dùng tới relay (`routeIP`), đoán sơ bộ "có thể cùng LAN" theo IP công cộng |
| `probe.go` | Cổng probe (trả lời bằng memberID + HMAC) và phía thử (nối tới IP:cổng, kiểm tra câu trả lời) |
| `topology.go` | "Bản đồ mạng" từ kết quả probe: `directIP` (bên nhận nối thẳng tới IP nào của bên gửi), chia cụm để hiển thị |
| `schedule.go` | Lập lịch mục 7 (`planTransfers`): chọn nguồn cho từng người đang chờ; tính deadline của một lượt. Không biết gì về mạng hay croc nên test dễ |
| `crocrun.go` | Gọi croc như thư viện: bộ `croc.Options` cho bên gửi/nhận, bộ giới hạn upload dùng chung, `runSend`/`runReceive` |
| `hash.go` | Tính SHA-256 theo luồng, kiểm tra file nhận được (kích thước + SHA-256) |
| `origin.go` | Origin: cấu hình, **vòng lặp sự kiện duy nhất**, nhận member mới, xử lý tin của member, bắt đầu và kết thúc nhóm |
| `origin_probe.go` | Origin điều phối probe: ai thử tới ai, ghi kết quả, in cụm LAN |
| `origin_assign.go` | Origin giao lượt: lập lịch, bắt đầu lượt, chọn đường (`routeFor`), xử lý done/failed, cấm nguồn, deadline |
| `origin_print.go` | Mọi thứ origin in ra: phần đầu (mã nhóm, lệnh cho member), bảng tổng kết |
| `eventlog.go` (GĐ4) | Ghi log JSONL `logs/<groupID>.jsonl` của origin; không bao giờ ghi bí mật |
| `report.go` (GĐ4) | `croc group report`: đọc log, in bảng từng lần chạy, từng thành viên, trung bình |
| `member.go` | Member: vào nhóm, probe khi được nhờ, nhận file vào thư mục tạm rồi kiểm tra, gửi tiếp khi được giao, heartbeat |

Ngoài `src/group`: `src/cli/group.go` đọc cờ dòng lệnh; `src/croc/croc.go` có 2 chỗ thêm (`OnRelayReady`, `UploadLimiter`); `src/message` có thêm tên các tin `group-*`; `src/pakekey` có thêm purpose `group-control`; `src/codephrase` có `GenerateGroup`/`SplitGroup`.

### 4.2 Các hàm chính theo thứ tự chạy

**A. Vào nhóm và probe**

1. Member: `RunMember` (member.go) → `joinWithRetry` → `joinControl` (control.go) thử room `ctl-1, ctl-2…` → `memberPAKE`.
   Cùng lúc, origin: `acceptMembers` (origin.go) → `waitForMember` (control.go) → `originPAKE`.
2. Member: `startProbeListener` (probe.go) → gửi `group-hello`.
   Origin: `readHello` → sự kiện `evMemberJoined` → `onMemberJoined` → `uniqueName` → gửi `group-welcome` (có khóa probe).
3. Origin: `startProbes` (origin_probe.go): `mayShareLAN` (netinfo.go) → `sendProbe` cho member mới (thử origin + các member khác) và cho các member cũ (thử member mới).
4. Member: `loop` nhận `group-probe` → `answerProbe` → `runProbes` → `probeTarget` → `probeAddress` (probe.go) → gửi `group-probe-result`.
5. Origin: `onProbeResult` ghi `o.reach` → `maybeStart` (origin.go): đủ người và mỗi member đã báo probe của chính nó thì in "=== Bắt đầu" và `printClusters` (probe ngược về sau thì in lại cụm nếu đổi).

**B. Một lượt gửi tiếp member X → member Y (p2p)**

1. Origin: `schedule` (origin_assign.go) → `planTransfers` (schedule.go) chọn X cho Y → `startAssignment`: `newTransferCode` (codes.go), `transferDeadline`, gửi `group-assign` vai `send` cho X.
2. X: `loop` → `startSend` → `sendAssignment` → `runSend` (crocrun.go) → croc `Send`. Khi croc đã vào relay, croc gọi `OnRelayReady(cổng)` → X gửi `group-ready`.
3. Origin: `onMemberMessage` → `onSenderReady` → `routeFor` → `probeTopology.directIP` (topology.go). Có IP thì `lan` + "IP:cổng", không có thì `relay` → gửi `group-assign` vai `recv` cho Y.
4. Y: `loop` → `startReceive` → `receiveAssignment` → `runReceive` (croc `Receive`, có `Options.IP` nếu `lan`) → `verifyFile` (hash.go) → chuyển file ra thư mục nhận → gửi `group-done`.
5. Origin: `onDone` → Y thành nguồn → `schedule` chạy lại.
   Nếu hỏng: `onFailedReport` → `failAssignment` (giao lại, quá 5 lần thì FAILED) và `banSource` nếu sai SHA-256. Nếu một máy rớt: `onMemberGone` hủy mọi lượt liên quan. Nếu quá hạn: `checkDeadlines`.
6. Hết người chờ: `allFinished` → `finish` → gửi `group-finished` → `printSummary` (origin_print.go).

Lượt có nguồn là **origin** chỉ khác ở bước 2: origin tự chạy `runSend` trong một goroutine, `OnRelayReady` thành sự kiện `evSendReady`.

## 5. Test tự động

```powershell
go test -count=1 -v ./src/group
powershell -ExecutionPolicy Bypass -File .\scripts\group\check-tests.ps1
```

| Test | Kiểm tra |
|---|---|
| `TestIsVirtualNIC`, `TestLanIPsKeepsOnlyPhysicalCards` | Danh sách card giống máy dev (WSL, VMnet1/8, WARP, Wi-Fi, card tắt, 169.254) → chỉ còn IP wifi |
| `TestRouteIPAvoidsVPN` | Kết nối tới relay là 127.0.0.1, đi qua WARP `172.16.0.2`, đi qua VMnet8 → đều ra IP wifi |
| `TestMayShareLAN` | 8 trường hợp IP công cộng / IP LAN / CGNAT / chưa biết |
| `TestProbeVerifiesMemberID` | Đúng máy + đúng khóa thì được; sai memberID, sai khóa (nhóm khác), cổng chưa có memberID thì bị loại |
| `TestProbeRefusedIsFast`, `TestProbeTargetTriesEveryIP` | Cổng đóng thì báo ngay; nhiều IP thì IP đúng thắng ngay, không chờ IP hỏng hết thời gian |
| `TestProbeTopologyIsDirectional`, `TestClusters` | Kết quả có hướng (máy ảo NAT); chia cụm |
| `TestGroupTwoClusters` | Giả lập 2 mạng trên 1 máy (mục 6): chia đúng 2 cụm, lượt trong cụm `lan`, khác cụm `relay` ngay lần 1 |
| `TestGroupSourceDropsWhileForwarding` | Member đang gửi tiếp thì rớt: origin báo `mất kết nối`, lượt hỏng `offline`, người nhận được giao lại nguồn khác, cả nhóm vẫn xong |
| `TestGroupNoSecretsOnScreen` (bổ sung) | **0/5** bí mật lộ ra màn hình: code croc các lượt, mật khẩu relay, **khóa probe** |

## 6. Giả lập 2 cụm trên 1 máy

```powershell
go test -count=1 -run TestGroupTwoClusters -v ./src/group
```

Test chạy relay, origin và 4 member trong cùng tiến trình. Hook `probeBlocked` chặn probe giữa cụm A (origin, may-a1, may-a2) và cụm B (may-b1, may-b2), giống hai wifi khác nhau hoặc wifi bật client isolation. Màn hình origin (chạy ngày 07/12):

```text
[≈] Probe của #1 may-b2: KHÔNG nối được origin (bị chặn (giả lập trong test))
[≈] Probe của #2 may-b1: nối thẳng được #1 may-b2 (192.168.1.47, 0 ms); KHÔNG nối được origin (bị chặn (giả lập trong test))
[≈] Probe của #3 may-a1: nối thẳng được origin (192.168.1.47, 0 ms); KHÔNG nối được #1 may-b2 (...), #2 may-b1 (...)
[≈] Probe của #4 may-a2: nối thẳng được origin (192.168.1.47, 0 ms), #3 may-a1 (192.168.1.47, 0 ms); KHÔNG nối được ...
Cụm LAN (theo probe): A = origin, #3 may-a1, #4 may-a2 | B = #1 may-b2, #2 may-b1
[→] Lượt #1: origin → #1 may-b2 (lần 1, qua relay chung, vì probe cho thấy không nối thẳng được)
[→] Lượt #3: origin → #3 may-a1 (lần 1, đi thẳng LAN, bên nhận nối tới 192.168.1.47:39002)
[→] Lượt #2: #1 may-b2 → #2 may-b1 (lần 1, đi thẳng LAN, bên nhận nối tới 192.168.1.47:39000)
[→] Lượt #4: #3 may-a1 → #4 may-a2 (lần 1, đi thẳng LAN, bên nhận nối tới 192.168.1.47:39002)
```

Đọc: cụm B chưa có nguồn nên lượt đầu tiên của B phải đi relay từ origin. Sau đó may-b2 gửi tiếp cho may-b1 **trong cụm B** (đi thẳng), không phải kéo thêm dữ liệu qua relay. Mọi lượt đều thành công ở lần 1.

`.\scripts\group\thu-1-may.ps1` vẫn chạy như trước (mọi máy cùng cụm A); màn hình origin có thêm các dòng `[≈] Probe của …` và `Cụm LAN (theo probe): A = origin, #1 may-1, #2 may-2, #3 may-3`.

## 7. Thử trên Windows + 2 VM

Xem [PHIEU_THU_BC.md](PHIEU_THU_BC.md): một phiếu thử gộp cho bước B, bước C và lỗi 3.1. Kết quả ngày 08/12 (mọi bài đạt, lỗi 3.1 đã đóng): [PHASE4.md](PHASE4.md) mục 5.
