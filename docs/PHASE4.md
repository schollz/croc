# GĐ4: log, report, hai sửa đổi sau bước C (07/12) và chuẩn bị demo (08/12)

## 1. Đã làm gì

| Việc | Ở đâu |
|---|---|
| Origin ghi log JSONL `logs/<groupID>.jsonl`, đủ sự kiện của BRIEF mục 8 | [eventlog.go](../src/group/eventlog.go), cờ `--log-dir` (mặc định `logs`, `""` = không ghi) |
| `croc group report`: in bảng từng lần chạy, từng thành viên, trung bình theo cấu hình | [report.go](../src/group/report.go) |
| **Sửa 1:** chỉ bỏ qua probe khi hai máy có **IPv4** công cộng khác nhau. IPv6 thì luôn probe | `mayShareLAN` trong [netinfo.go](../src/group/netinfo.go), test `TestProbePlanUsesObservedIP` |
| **Sửa 2:** cổng probe cố định 9040–9049; `firewall.ps1` mở theo cổng 9009–9039 (relay, local relay) và 9040–9049 (probe), đồng thời gỡ rule **Block** mà Windows tự tạo cho `croc-nvl.exe` | [probe.go](../src/group/probe.go), [firewall.ps1](../scripts/group/firewall.ps1) |
| Kịch bản demo và phiếu thử nhóm | [DEMO.md](DEMO.md), [THU_NHOM.md](THU_NHOM.md) |

### Sửa 1: IP công cộng và relay trong LAN

"IP công cộng" là địa chỉ mà **relay** nhìn thấy khi máy vào room (F8). Origin dùng nó để quyết định có cần probe hay không:

| Relay thấy | Kết luận |
|---|---|
| Hai IPv4 công cộng **khác nhau** (ví dụ hai hotspot) | Khác mạng, không cần probe. Origin in `[≈] … có IP công cộng … khác … → khác mạng, không cần probe.` |
| Hai IPv4 công cộng **giống nhau** (chung một wifi, đi Internet qua cùng NAT) | Probe |
| IP riêng: relay trong LAN thấy `192.168.1.85`, `192.168.1.194`; relay trên chính máy origin thấy `127.0.0.1` | Probe. Các IP này khác nhau nhưng không phải IP công cộng |
| IPv6 | Probe. **Đây là chỗ đã sửa:** IPv6 không có NAT, nên hai máy trong **cùng** một LAN vẫn có hai IPv6 công cộng khác nhau. Trước khi sửa, hai máy này sẽ bị coi nhầm là khác mạng nếu relay được nối bằng IPv6. Relay công khai mặc định `croc.schollz.com` hiện chỉ có địa chỉ IPv4 (kiểm tra ngày 07/12), nên buổi demo không bị ảnh hưởng; sửa để phòng trường hợp dùng relay có IPv6 |

Vì vậy, buổi thử 07/12 (relay 192.168.1.47) không bị ảnh hưởng: relay thấy IP riêng nên vẫn probe. Có test cho đúng trường hợp đó và 5 trường hợp khác (`TestProbePlanUsesObservedIP`, `TestMayShareLAN`).

### Sửa 2: cổng probe và Windows Firewall

Trước đây cổng probe do hệ điều hành chọn ngẫu nhiên. Nó vẫn được mở nhờ rule "chương trình `croc-nvl.exe`" của `firewall.ps1`, nhưng có hai chỗ hỏng thật:

1. Rule theo chương trình gắn với **đường dẫn đầy đủ** của file. Chép `croc-nvl.exe` sang thư mục khác mà không chạy lại script thì rule không còn khớp.
2. Lần đầu một chương trình mở cổng, Windows hiện hộp thoại "Allow access". Nếu bấm **Cancel**, hoặc chỉ tick "Private" (mặc định) trong khi mạng đang là **Public**, Windows tạo rule **Block** cho chương trình đó. **Rule Block luôn thắng rule Allow**, kể cả rule mở theo cổng. Hotspot điện thoại thường bị Windows xếp vào Public.

Đã sửa:
- Probe dùng cổng **9040–9049**: máy đầu tiên lấy 9040, tiến trình thứ hai trên cùng máy lấy 9041… Nếu cả dải bận thì hệ điều hành tự chọn cổng khác.
- `firewall.ps1` mở thêm theo **cổng**: 9009–9039 cho relay và local relay, 9040–9049 cho probe. Script cũng **gỡ các rule Block** gắn với đúng file `croc-nvl.exe` đó và in tên các rule đã gỡ.
- Trên Linux: `sudo ufw allow 9009:9049/tcp` (hoặc tắt ufw khi thử).
- Lọc trong Wireshark: probe là `tcp.port in {9040..9049}`.

## 2. Log JSONL

Mỗi lần chạy `croc group send` ghi một file `logs/<groupID>.jsonl` (thư mục tính từ chỗ đang đứng khi chạy lệnh). `groupID` = giờ UTC lúc tạo nhóm + 4 ký tự ngẫu nhiên, ví dụ `20261207-145457-4998`. ID này **không** liên quan tới mã nhóm. Đường dẫn file được in ở phần đầu màn hình origin (dòng `Log:`). Thư mục `logs/` đã được thêm vào `.gitignore`.

Mỗi dòng là một sự kiện; `t` là giờ UTC đến mili giây. Các trường:

| Sự kiện | Khi nào | Trường chính |
|---|---|---|
| `group_created` | origin bắt đầu chạy | `groupId`, `mode`, `slots`, `expect`, `file`, `bytes`, `sha256`, `throttleBps`, `throttleScope`, `relay` (chỉ địa chỉ) |
| `member_joined` | có member vào | `member`, `name`, `requestedName`, `routeIp`, `lanIps`, `observedIp` |
| `cluster_formed` | lúc bắt đầu, và mỗi lần cụm thay đổi | `clusters`: `[{label, members, names}]` (0 = origin) |
| `group_started` | đủ người và mỗi member đã báo probe của chính nó | `reason`, `memberCount` |
| `assign` | giao một lượt | `assignment`, `source`, `target`, `attempt`, `route` (dự kiến), `sameCluster`, `deadlineMs` |
| `sender_ready` | bên gửi đã vào relay | `assignment`, `route` (chốt), `senderAddr` (khi `lan`), `relayReason` (`other_network` = khác IP công cộng nên không probe / `probe` = probe thất bại / `lan_failed` = lần trước đi thẳng hỏng / `no_local_relay`) |
| `transfer_done` | bên nhận xong, SHA-256 khớp | như `assign` + `bytes`, `durationMs`, `waitMs` (chờ byte đầu tiên), `elapsedMs` (tính từ lúc bắt đầu) |
| `transfer_failed` | một lượt hỏng | như `assign` + `reason`, `detail`, `next` (`retry` / `retry_after_rate_limit` / `failed` / `offline`) |
| `holder_banned` | cấm nguồn gửi sai | `member`, `name`, `assignment` |
| `member_offline` | member mất kết nối | `member`, `name`, `status`, `error` |
| `group_finished` | mọi người xong | `totalMs`, `originSent`, `originBytes`, `memberSent`, `memberBytes`, `originFailed`, `memberFailed`, `maxConcurrent`, `members` (bảng tổng kết) |
| `group_aborted` | (thêm) origin bị Ctrl+C trước khi xong | `reason`, `started` |

`originBytes` = số lượt origin gửi **thành công** × cỡ file. Phần đã gửi của các lượt hỏng không được tính.

**Bí mật:** log không bao giờ có mã nhóm, code croc của các lượt, khóa probe hay mật khẩu relay. Mỗi lời gọi ghi log liệt kê rõ từng trường được ghi. Test `TestGroupNoSecretsOnScreen` chạy cả nhóm rồi tìm từng bí mật trong file log: không bí mật nào xuất hiện.

Ví dụ thật (test `TestGroupCorruptSourceIsBanned`, member #1 gửi tiếp file bị sửa 1 byte; đã bớt một số trường):

```json
{"t":"2026-12-07T14:54:59.817Z","event":"cluster_formed","clusters":[{"label":"A","members":[0,1,2,3],"names":["origin","#1 may-1","#2 may-3","#3 may-2"]}]}
{"t":"2026-12-07T14:54:59.817Z","event":"group_started","memberCount":3,"reason":"đủ 3 thành viên"}
{"t":"2026-12-07T14:55:00.412Z","event":"assign","assignment":2,"attempt":1,"route":"lan","sameCluster":true,"source":1,"target":2}
{"t":"2026-12-07T14:55:00.441Z","event":"sender_ready","assignment":2,"route":"lan","senderAddr":"192.168.1.47:39005"}
{"t":"2026-12-07T14:55:01.065Z","event":"transfer_failed","assignment":2,"attempt":1,"reason":"hash_mismatch","next":"retry","source":1,"target":2}
{"t":"2026-12-07T14:55:01.065Z","event":"holder_banned","assignment":2,"member":1,"name":"may-1"}
{"t":"2026-12-07T14:55:01.065Z","event":"assign","assignment":4,"attempt":2,"route":"lan","sameCluster":true,"source":3,"target":2}
{"t":"2026-12-07T14:55:01.673Z","event":"transfer_done","assignment":4,"attempt":2,"bytes":1048576,"durationMs":590,"route":"lan","source":3,"target":2}
{"t":"2026-12-07T14:55:01.675Z","event":"group_finished","originSent":2,"memberSent":1,"memberFailed":1,"totalMs":1856,"members":[…]}
```

## 3. `croc group report`

```powershell
.\croc-nvl.exe group report                       # đọc mọi file trong .\logs
.\croc-nvl.exe group report logs\thu-nhom         # một thư mục khác
.\croc-nvl.exe group report logs\2026120*.jsonl   # mẫu có * (chương trình tự mở rộng)
.\croc-nvl.exe group report --detail logs         # in bảng từng thành viên cho MỌI lần chạy
.\croc-nvl.exe group report --md logs | Out-File -Encoding utf8 ket-qua.md   # Markdown để dán vào báo cáo
```

> PowerShell 5.1: **không dùng `>`** để lưu ra file. Toán tử này ghi UTF-16, nên tiếng Việt và bảng Markdown sẽ hỏng khi mở bằng chỗ khác. Dùng `| Out-File -Encoding utf8`.

In ra 3 bảng:
1. **Các lần chạy**: mỗi lần một dòng, gồm chế độ, N (số member), cỡ file, giới hạn tốc độ, tổng thời gian, origin gửi bao nhiêu lượt/MiB, thành viên gửi tiếp bao nhiêu lượt, số lượt **cùng cụm / khác cụm**, số lượt hỏng (= số lần phải thử lại).
2. **Từng thành viên**: in khi chỉ có 1 lần chạy, hoặc khi có `--detail`. Gồm cụm, kết quả, xong lúc, thời gian lượt cuối, nhận từ, đường, số lần thử, gửi tiếp xong/hỏng.
3. **Trung bình theo cấu hình**: in khi có từ 2 lần chạy xong trở lên. Gộp các lần chạy cùng chế độ, N, cỡ file, giới hạn tốc độ; có trung bình, nhanh nhất – chậm nhất, origin gửi trung bình. Lần chạy bị dừng giữa chừng được liệt kê ở bảng 1 nhưng không tính vào trung bình.

Ví dụ (test `TestReportAveragesRuns`, số liệu giả):

```
Trung bình theo cấu hình (chỉ tính 4 lần chạy đã xong):

Chế độ  N  File      Giới hạn   Số lần  Tổng TB (s)  Nhanh nhất - chậm nhất (s)  Origin gửi TB  Cùng / khác cụm TB  Lượt hỏng TB
seq     3  20.0 MiB  2.0 MiB/s  2       41.0         40.0 - 42.0                 60.0 MiB       3.0 / 0.0           0.0
p2p     3  20.0 MiB  2.0 MiB/s  2       21.0         20.0 - 22.0                 20.0 MiB       3.0 / 0.0           0.0
```

## 4. Test mới

| Test | Kiểm tra |
|---|---|
| `TestEncodeEvent`, `TestNewGroupID` | Định dạng một dòng (`t`, `event` đứng đầu; UTC mili giây); groupID |
| `TestGroupP2PForwarding` (thêm) | Log có đủ sự kiện mục 8; `assign`/`transfer_done` có `route` và `attempt`; `report` đọc lại đúng tổng thời gian và nguồn của từng người |
| `TestGroupCorruptSourceIsBanned` (thêm) | Log có `transfer_failed` (`hash_mismatch`, `next: retry`) và `holder_banned` |
| `TestGroupNoSecretsOnScreen` (thêm) | File log không chứa mã nhóm, code croc, mật khẩu relay, khóa probe |
| `TestReportAveragesRuns` | Gộp trung bình, bỏ lần chạy dở, bỏ dòng hỏng, mẫu `*`, Markdown |
| `TestProbePlanUsesObservedIP` | Sửa 1 (relay trong LAN, relay công cộng, hotspot khác nhau, IPv6) |
| `TestProbeListenerUsesFixedPorts` | Sửa 2 (dải 9040–9049, bận hết thì lấy cổng khác) |

## 5. Sau phiếu thử B+C (08/12)

Phiếu [PHIEU_THU_BC.md](PHIEU_THU_BC.md) chạy trên Windows + 2 VM sáng 08/12, bản build từ commit `50a39e5b`: mọi bài đạt. Từ đây **đóng băng tính năng**, chỉ sửa lỗi và tài liệu cho demo.

**Lỗi 3.1 (seq chậm ở lượt 2): đã đóng.** Hôm 07/12, `seq` 50 MiB với giới hạn 2M mất khoảng 100 s vì lượt 2 chậm gấp đôi lượt 1. Hôm 08/12, cùng lệnh: 24.9 s + 24.9 s = 50.0 s, không có dòng "chờ … mới có byte đầu tiên". Khác biệt giữa hai buổi: hôm 08/12 đã **tắt Cloudflare WARP** và **dừng mọi tiến trình croc cũ** trước khi chạy. Chưa chứng minh được việc nào là nguyên nhân, nên cả hai thành bước bắt buộc trong [DEMO.md](DEMO.md) mục 3 và [THU_NHOM.md](THU_NHOM.md) phần 0.

| Ghi chú của phiếu | Kết luận | Đã sửa |
|---|---|---|
| 1. Bài 5b làm rớt SSH | Luật `REJECT` không xét trạng thái kết nối, nên chặn cả gói trả lời của phiên SSH đang mở | Thêm `-m conntrack --ctstate NEW` (chỉ chặn kết nối **mới**); thêm luật `INPUT` (trừ cổng 22) để VM1 cũng không nối vào VM2 được, nếu không VM2 sẽ về cụm A; gỡ luật theo số thứ tự (`-D INPUT 1`, `-D OUTPUT 1` hai lần), không cần biến `$W` |
| 2. Bài 5a bắt đầu trước khi probe xong | **Chủ ý.** Origin chỉ chờ probe **của chính member mới** (các chiều member đó nối ra), vì đó là các chiều cần để member đó **nhận** file: bên nhận nối tới bên gửi. Chiều ngược lại (máy cũ nối tới member mới) chỉ cần khi member mới **gửi tiếp**, tức sớm nhất là sau khi nó nhận xong. Kết quả đó về muộn thì tệ nhất là một lượt đi relay thay vì LAN, không sai kết quả; dòng `Cụm LAN` được in lại khi cụm đổi | Không đổi code. Sửa chú thích trong [origin.go](../src/group/origin.go), [PHASE3.md](PHASE3.md) và dòng `group_started` ở bảng mục 2 |
| 3. In "chờ 1.1 s mới có byte đầu tiên" | 1.1 s là thời gian lập kết nối bình thường (relay, PAKE, mở các kênh dữ liệu) | Chỉ in khi chờ từ **3 s** trở lên (trước là 1 s): `slowStartThreshold` trong [member.go](../src/group/member.go); `TestDescribeTiming` thêm trường hợp 1.1 s |
| 4. Log thử lẫn vào bảng trung bình | `group report logs` đọc mọi file `.jsonl` ngay trong `logs` | [THU_NHOM.md](THU_NHOM.md): mỗi phần một thư mục log, cất `logs\thu-nhom` cũ trước lần đo đầu, cờ `--md` đặt **trước** thư mục |

Thêm cho buổi demo: [DEMO.md](DEMO.md) viết lại theo góc nhìn "chỉ có demo" (thời lượng, kiểm tra 5 phút, dự phòng cho từng kịch bản, câu nói cho từng bước); [BUILD_GUI_NHOM.md](BUILD_GUI_NHOM.md) hướng dẫn build và gửi `croc-nvl.exe` cho các bạn không cài Go.
