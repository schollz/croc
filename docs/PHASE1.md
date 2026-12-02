# Giai đoạn 1: Kênh điều khiển + gửi `seq`/`par`

Nhánh `nvl-group`. Mục tiêu GĐ1 (D14): origin gửi một file cho 3 người trở lên bằng `--mode seq` hoặc `--mode par`. Các member nhận code croc của từng lượt qua kênh điều khiển đã mã hóa, không ai phải gõ code croc, và code không hiện ra màn hình nào. Trong LAN, dữ liệu đi thẳng từ origin tới member (D8).

## 1. Đã làm gì

| Phần | Thay đổi |
|---|---|
| Mã nhóm (D13) | 4 từ EFF. Room kênh điều khiển = `hex(SHA-256("croc-group-v1\|ctl-N\|" + 2 từ đầu))`; 2 từ sau là mật khẩu PAKE |
| Kênh điều khiển | Member tìm origin ở các room `ctl-1`, `ctl-2`…, làm PAKE (purpose `group-control`), rồi trao đổi tin đã mã hóa: hello, welcome, assign, done, failed, cancel, heartbeat, finished |
| Callback 6.5 | `croc.Options.OnRelayReady(localRelayPort)`: origin chỉ báo member vào nhận **sau khi** bên gửi đã vào relay (tránh F5) |
| D8 | Lần 1: member nối thẳng `IP origin:cổng local relay` bằng `Options.IP`. Hỏng thì lần sau đi qua relay chung |
| Kiểm tra file | Member nhận vào thư mục tạm `.croc-group`, so kích thước và SHA-256 với giá trị origin gửi, đúng mới chuyển ra thư mục nhận |
| Lệnh mới | `croc group send --expect N --mode seq\|par [--throttleUpload 500k] <file>` và `croc group join [--out DIR] [--name TEN]` |

### Đọc code GĐ1 (để mỗi người giải thích được phần mình)

| File | Vai trò | Hàm chính |
|---|---|---|
| [src/codephrase/codephrase.go](../src/codephrase/codephrase.go) | Sinh và tách mã nhóm 4 từ | `GenerateGroup`, `SplitGroup` (dùng lại `effWordSequence` để hiểu đúng từ "yo-yo") |
| [src/pakekey/pakekey.go](../src/pakekey/pakekey.go) | Thêm purpose `group-control`, để khóa của kênh nhóm khác hẳn khóa truyền file | `PurposeGroup` |
| [src/message/message.go](../src/message/message.go) | Tên 11 loại tin `group-*` | `TypeGroupHello` … `TypeGroupFinished`, `FeatureGroupControl` |
| [src/croc/croc.go](../src/croc/croc.go) | Sửa duy nhất trong croc: callback khi bên gửi đã vào relay | `Options.OnRelayReady` (gọi trong `Send`) |
| [src/group/codes.go](../src/group/codes.go) | Mã nhóm, tên room, code croc từng lượt | `parseGroupCode`, `controlRoom`, `randomTransferCode` |
| [src/group/control.go](../src/group/control.go) | Kênh điều khiển: vào room, PAKE, gửi/nhận tin mã hóa | `memberPAKE`, `originPAKE`, `joinControl`, `waitForMember`, `controlConn.send/receive` |
| [src/group/protocol.go](../src/group/protocol.go) | Nội dung từng loại tin, đóng/mở gói JSON | `helloMsg`, `assignMsg`…, `encode`, `decode` |
| [src/group/crocrun.go](../src/group/crocrun.go) | Gọi croc như thư viện với bộ `Options` chuẩn (`Quiet`, `Transport: relay`…) | `runSend`, `runReceive` |
| [src/group/origin.go](../src/group/origin.go) | Người gửi gốc: nhận member, giao lượt, xử lý kết quả. **Một vòng lặp sự kiện duy nhất**, nên không cần khóa | `Run`, `acceptMembers`, `startAssignment`, `onSendReady`, `onDone`, `failAssignment` |
| [src/group/member.go](../src/group/member.go) | Thành viên: vào nhóm, nhận file, kiểm tra SHA-256, heartbeat | `RunMember`, `receiveAssignment`, `heartbeat` |
| [src/group/schedule.go](../src/group/schedule.go) | Chọn ai được gửi tiếp theo (`seq`/`par`), deadline mỗi lượt | `pickTargets`, `transferDeadline`, `parseRate` |
| [src/group/hash.go](../src/group/hash.go) | SHA-256 theo luồng, kiểm tra file nhận | `fileSHA256`, `verifyFile` |
| [src/group/netinfo.go](../src/group/netinfo.go) | Tên máy, IP LAN, IP dùng để tới relay | `routeIP`, `lanIPs` |
| [src/cli/group.go](../src/cli/group.go) | Đọc cờ dòng lệnh, gọi `group.NewOrigin` / `group.RunMember` | `groupSend`, `groupJoin` |

Deadline mỗi lượt là `30 s + kích thước / tốc độ + 60 s`. Tốc độ lấy 1 MiB/s, hoặc tốc độ `--throttleUpload` nếu nhỏ hơn, để lượt bị giới hạn tốc độ không bị coi là quá hạn oan.

## 2. Test tự động (đã chạy trên máy dev)

```powershell
go test -count=1 -v ./src/group
go test -count=1 -run TestOnRelayReady -v ./src/croc
powershell -ExecutionPolicy Bypass -File .\scripts\group\check-tests.ps1
```

| Test | Kiểm tra |
|---|---|
| `TestGroupParallelThreeMembers` | `par`, 3 member: tất cả nhận đủ, SHA-256 đúng, origin gửi cùng lúc 3 lượt, cả 3 **đi thẳng LAN** ở lần 1 |
| `TestGroupSequentialThreeMembers` | `seq`, 3 member: tất cả nhận đủ, origin chỉ gửi **1 lượt một lúc** |
| `TestGroupLANFallsBackToRelay` | D8: lần đi thẳng hỏng → lần 2 **qua relay** và thành công |
| `TestGroupMemberWithWrongCode` | Sai 2 từ cuối → member báo "mã nhóm không đúng", origin báo "sai mã" |
| `TestGroupNoSecretsOnScreen` | Chạy cả nhóm trong tiến trình con, bắt toàn bộ màn hình: **0 code croc, 0 mật khẩu relay** |
| `TestControl*` | PAKE qua relay, room đầy thì sang room sau, không có origin, sai mật khẩu relay |
| `TestOnRelayReady` | Callback gọi đúng 1 lần, **trước** khi bên nhận vào, trả đúng cổng local relay |
| `TestPickTargets`, `TestTransferDeadline`, `TestParseRate`, `TestRandomTransferCode`… | Các hàm thuần |

## 3. Chạy thử trên laptop thật

Chuẩn bị như [PHASE0.md](PHASE0.md) phần B: build `croc-nvl.exe`, chép sang các máy, chạy `firewall.ps1` (admin), mạng Private. Máy R chạy relay; máy A là origin; B, C, D là member.

**R (relay):**
```powershell
.\croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60
```

**A (origin):**
```powershell
$env:CROC_RELAY = "192.168.1.10:9009"          # IP của R
.\scripts\group\make-testfile.ps1 -SizeMB 100
.\croc-nvl.exe group send --expect 3 --mode par .\test-100MB.bin
```
A in ra **mã nhóm** (4 từ) và đúng các lệnh để member chạy. Lưu ý: chưa có `--mode` thì mặc định là `p2p`, chế độ này tới GĐ3 mới có, nên GĐ1 **phải ghi** `--mode par` hoặc `--mode seq`.

**B, C, D (member):**
```powershell
$env:CROC_RELAY = "192.168.1.10:9009"
$env:CROC_SECRET = "<mã nhóm A in ra>"
.\croc-nvl.exe group join --out .\nhan
```

Đủ 3 người thì A tự bắt đầu; nếu không dùng `--expect`, nhấn Enter trên A.

### Mong đợi
- A in `[+] Thành viên #1 ...` cho từng người, rồi `=== Bắt đầu ...`, rồi mỗi lượt có dòng `[→] Lượt #k: origin → #i ... (lần 1, đi thẳng LAN, bên nhận nối tới <IP A>:9009)`.
- Mỗi member in `[↓] ... đi thẳng LAN tới <IP A>:...`, rồi `[✓] Đã nhận đủ, SHA-256 khớp`, rồi `=== Cả nhóm đã nhận xong ===`.
- A in bảng tổng kết: mọi dòng có `done`, đường `lan`, số lần thử 1.
- Trên A chạy `.\scripts\group\watch-connections.ps1` trong lúc gửi: thấy kết nối `Established` từ **IP của B, C, D** vào cổng 9009+ của A, không phải tới R.
- **Không màn hình nào** có code croc (dạng `abcdefgh-abcdefgh-abcdefgh-abcdefgh`) hay mật khẩu relay. Chỉ có **mã nhóm** 4 từ, vì member cần nó để vào nhóm.

### Các bài thử nên làm
1. `--mode par` với 3 member, file 100 MB. Ghi thời gian "Hoàn tất sau".
2. `--mode seq`, cùng file. Mong đợi: các lượt lần lượt từng người; bảng tổng kết ghi "gửi cùng lúc nhiều nhất 1 lượt".
3. **D8 (đi thẳng hỏng → qua relay):** trên A (PowerShell admin) tạm chặn kết nối đi vào croc-nvl. Luật chặn luôn thắng luật cho phép:
   ```powershell
   New-NetFirewallRule -DisplayName "croc-nvl: CHAN THU (bai 3)" -Group "croc-nvl (nhom 3)" `
       -Direction Inbound -Program (Resolve-Path .\croc-nvl.exe).Path -Protocol TCP -Action Block
   ```
   Chạy lại bài 1 với **R khác A**. Mong đợi: A in `[!] Lượt ... hỏng (croc_error: ... i/o timeout)` sau khoảng 5 s, rồi `Sẽ giao lại ... đường relay`, rồi `[→] ... (lần 2, qua relay chung)` và cuối cùng thành công. Xong thì gỡ luật chặn:
   ```powershell
   Remove-NetFirewallRule -DisplayName "croc-nvl: CHAN THU (bai 3)"
   ```
4. **Sai mã:** một member đặt `CROC_SECRET` đúng 2 từ đầu nhưng sai 2 từ cuối. Mong đợi: member báo `mã nhóm không đúng`, A báo `một máy vào room của nhóm nhưng sai mã`, các member khác vẫn chạy bình thường.
5. **Member vào trước origin:** chạy `group join` trên B trước khi A chạy `group send`. Mong đợi: B in `Chưa thấy origin ... Vẫn đang thử lại...`, rồi tự vào nhóm khi A chạy.
6. **Rớt mạng:** trong lúc nhận, tắt wifi một member. Mong đợi: khoảng 15 s sau, A in `[-] #i ... mất kết nối`; nhóm vẫn kết thúc, bảng ghi member đó `offline`.

### Sự cố thường gặp
- **Lượt nào cũng "đi thẳng LAN" hỏng rồi mới qua relay.** Có thể máy origin có luật **chặn** croc-nvl. Windows tự tạo luật này khi ai đó bấm *Cancel* ở hộp thoại *Allow access*. Kiểm tra (admin):
  ```powershell
  Get-NetFirewallApplicationFilter | Where-Object Program -like "*croc-nvl*" |
      Get-NetFirewallRule | Format-Table DisplayName, Action, Enabled
  ```
  Dòng nào có `Action = Block` thì xóa: `Remove-NetFirewallRule -DisplayName "<tên>"`.
- **Member báo "Chưa thấy origin" mãi.** Kiểm tra hai máy dùng cùng `CROC_RELAY`, và 2 từ đầu của mã nhóm có đúng không.
- **Member báo "mã nhóm không đúng".** 2 từ cuối của mã bị gõ sai.

## 4. Mẫu báo kết quả

```text
Ngày, wifi: ...      R = ...  A = ...  B, C, D = ...
Bài 1 (par, 100 MB): hoàn tất sau ... s; đường của từng member: ...; watch-connections trên A thấy IP: ...
Bài 2 (seq, 100 MB): hoàn tất sau ... s
Bài 3 (D8): có thấy hỏng lần 1 rồi qua relay lần 2 không? ...
Bài 4 (sai mã): ...
Bài 5 (member vào trước): ...
Bài 6 (rớt mạng): ...
Có thấy code croc hay mật khẩu relay trên màn hình nào không: ...
Lỗi lạ / ghi chú: ...
```
