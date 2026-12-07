# Giai đoạn 2: Chuyển tiếp, kiểm tra SHA-256, cấm nguồn gian lận

Nhánh `nvl-group`. Mục tiêu GĐ2: member nhận xong trở thành **nguồn** và gửi tiếp cho người khác (chế độ `p2p`). Bên nhận kiểm tra file với **SHA-256 gốc của origin**. Nguồn gửi file sai bị cấm, và người nhận được giao lại từ nguồn khác.

## 1. Đã làm gì

| Phần | Thay đổi |
|---|---|
| Chuyển tiếp | `--mode p2p` (mặc định). Origin giao `group-assign` vai `send` cho member đã có file. Member chạy croc Send rồi báo `group-ready` kèm cổng local relay. Origin mới báo bên nhận (vai `recv`) nối thẳng tới máy đó (D8) |
| Lập lịch (mục 7) | `planTransfers`: ưu tiên nguồn **cùng cụm** → **không phải origin** → **đang gửi ít nhất** → **thành nguồn sớm nhất**. Tránh nguồn vừa thất bại với người đó, trừ khi đó là nguồn duy nhất. `--slots K`: mỗi máy gửi tối đa K lượt cùng lúc |
| Bản đồ mạng (D16) | Interface `topology` (`sameCluster`, `directIP`). GĐ2 đoán cụm theo dải /24. **GĐ3 chỉ cần thay hàm `Origin.topology()`** |
| Kiểm tra SHA-256 | Bên nhận so với SHA-256 mà **origin** gửi trong `group-welcome` qua kênh mã hóa, không dùng giá trị do bên gửi tiếp tự khai. Nhờ vậy máy chuyển tiếp không làm giả được |
| Cấm nguồn | Bên nhận báo `hash_mismatch`/`size_mismatch` khi nguồn là member → origin cấm nguồn đó, hủy các lượt nó đang gửi, và giao lại cho người bị gửi sai. Origin không bao giờ bị cấm |
| Giới hạn tốc độ (D15) | `--throttleUpload` là giới hạn của **mỗi máy**, dùng chung cho mọi lượt gửi của máy đó. Mặc định origin gửi giá trị này cho mọi member, nên **member gửi tiếp cũng bị giới hạn** (`--throttle-scope all`; xem mục 6). Thêm vào croc: `Options.UploadLimiter` và `NewUploadLimiter` (24 dòng, có test) |
| Demo gian lận | Cờ ẩn `croc group join --corrupt-forward`: máy đó gửi tiếp một bản sao bị sửa 1 byte. File của chính máy đó vẫn đúng |
| Deadline | Chia tốc độ cho số lượt chạy song song của nguồn, để chế độ `par` không bị quá hạn oan |

### Đọc code GĐ2

| File | Vai trò | Hàm chính |
|---|---|---|
| [src/croc/croc.go](../src/croc/croc.go) | Bộ giới hạn upload dùng chung | `Options.UploadLimiter`, `NewUploadLimiter` |
| [src/group/schedule.go](../src/group/schedule.go) | Lập lịch mục 7, deadline | `planTransfers`, `chooseP2PSource`, `betterSource`, `transferDeadline` |
| [src/group/topology.go](../src/group/topology.go) | Bản đồ mạng (GĐ3 sẽ thay) | `topology`, `subnetTopology`, `sameSubnet24` |
| [src/group/origin.go](../src/group/origin.go) | Vòng lặp sự kiện, nhận member, kết thúc | `Run`, `acceptMembers`, `onMemberMessage`, `onMemberGone`, `finish` |
| [src/group/origin_assign.go](../src/group/origin_assign.go) | Giao lượt, chuyển tiếp, cấm nguồn | `schedule`, `startAssignment`, `onSenderReady`, `routeFor`, `onDone`, `onFailedReport`, `banSource`, `failAssignment` |
| [src/group/origin_print.go](../src/group/origin_print.go) | In ra màn hình, bảng tổng kết | `printHeader`, `printSummary` |
| [src/group/member.go](../src/group/member.go) | Member nhận, kiểm tra, **gửi tiếp** | `receiveAssignment`, `startSend`, `sendAssignment`, `tamperedCopy` |
| [src/group/crocrun.go](../src/group/crocrun.go) | Gọi croc, bộ giới hạn chung | `runSend`, `runReceive`, `newLimiter` |

## 2. Test tự động

```powershell
go test -count=1 -v ./src/group
go test -count=1 -run "UploadLimiter|OnRelayReady" -v ./src/croc
powershell -ExecutionPolicy Bypass -File .\scripts\group\check-tests.ps1
```

| Test | Kiểm tra |
|---|---|
| `TestPlanTransfers` (16 tình huống) | Mục 11: 1 nguồn nhiều người chờ, slots 2, cùng cụm, ưu tiên member, nguồn bị cấm, nguồn rớt mạng, tránh nguồn vừa thất bại, seq/par |
| `TestGroupP2PForwarding` | 3 member `p2p`: có người **nhận từ member khác**, thống kê đúng |
| `TestGroupCorruptSourceIsBanned` | Máy gian lận bị phát hiện và **bị cấm**; người bị gửi sai nhận lại được file đúng từ nguồn khác |
| `TestGroupThrottleIsPerMachine` | 2 lượt của origin dùng chung giới hạn 512k: tổng thời gian ≥ 3 s, đúng lý thuyết |
| `TestGroupNoSecretsOnScreen` | Chạy `p2p` 3 member trong tiến trình con: **0/4** bí mật lộ ra màn hình (có cả code gửi cho member làm nguồn) |
| `TestSharedUploadLimiterThrottlesCombinedUpload` (croc) | 2 phiên dùng chung giới hạn: 2,1 s (lý thuyết 2,0 s); dùng giới hạn riêng: 0,6 s (lý thuyết 0,5 s) |

## 3. Chạy thử trên 1 máy

Cần `croc-nvl.exe` ở thư mục gốc repo. Nên chạy `scripts\group\firewall.ps1` trước (admin); nếu Windows hỏi *Allow access* thì bấm **Allow**, đừng bấm Cancel (xem PHASE1.md, mục "Sự cố thường gặp").

```powershell
go build -o croc-nvl.exe .
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass

# a) p2p với 3 member (mặc định), file 20 MB
.\scripts\group\thu-1-may.ps1

# b) Bài cấm nguồn gian lận: 4 member, may-1 gửi tiếp bản sửa 1 byte
.\scripts\group\thu-1-may.ps1 -Members 4 -SizeMB 30 -Corrupt

# c) So sánh 3 chế độ với "đường upload hẹp" 4 MiB/s mỗi máy
.\scripts\group\thu-1-may.ps1 -Members 4 -SizeMB 20 -Throttle 4M -Mode seq
.\scripts\group\thu-1-may.ps1 -Members 4 -SizeMB 20 -Throttle 4M -Mode par
.\scripts\group\thu-1-may.ps1 -Members 4 -SizeMB 20 -Throttle 4M -Mode p2p
```

Script chạy relay, origin và từng member thành **các tiến trình riêng**, giống như trên nhiều laptop. Cuối cùng nó in màn hình của origin và so SHA-256 của mọi file nhận được. Màn hình từng máy nằm trong `.\thu-1-may\*.log`.

### Mong đợi (đã chạy trên máy dev ngày 03/12)
- **a)** Có dòng `#x may-x nhận xong từ #y may-y`. Bảng tổng kết có cột "Nhận từ" ghi một member, và dòng cuối ghi `Thành viên gửi tiếp xong ≥ 1 lượt`. Cuối cùng in `Tat ca 3 may nhan dung file.`
- **b)** `[!] Lượt #k #1 may-1 → #j may-j hỏng (hash_mismatch: ...)`, rồi `[⛔] Cấm nguồn #1 may-1`, rồi may-j nhận lại từ nguồn khác. Dòng cuối ghi `Nguồn bị cấm vì gửi file sai: #1 may-1`. Cả 4 file vẫn **KHOP** (máy gian lận chỉ gửi bản sai, file của nó vẫn đúng).
- **c)** Kết quả trên máy dev:

  | Chế độ | Hoàn tất | Origin gửi |
  |---|---|---|
  | seq | 29,4 s | 4 lượt (80 MiB) |
  | par | 20,9 s | 4 lượt (80 MiB) |
  | p2p | **14,9 s** | **2 lượt (40 MiB)**, member gửi tiếp 2 lượt |

  Lý thuyết: `par` = 80 MiB ÷ 4 MiB/s = 20 s. `p2p` = 3 vòng (1 → 2 → 4 máy có file) × 5 s = 15 s. `seq` chậm hơn `par` vì mỗi lượt có thêm chi phí bắt tay.

## 4. Chạy thử trên 2 máy

Máy **A** chạy relay, origin và 1 member; máy **B** chạy 2 member, trong đó 1 máy gian lận. Như vậy có lượt chuyển tiếp **giữa hai máy thật**.

**A, cửa sổ 1 (relay):**
```powershell
.\croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60
```

**A, cửa sổ 2 (origin):** thay `192.168.1.10` bằng IP wifi của A (`ipconfig`). **Không dùng 127.0.0.1**, vì B phải tới được địa chỉ này.
```powershell
$env:CROC_RELAY = "192.168.1.10:9009"
.\scripts\group\make-testfile.ps1 -SizeMB 100
.\croc-nvl.exe group send --expect 3 --mode p2p .\test-100MB.bin
```

**A, cửa sổ 3 (member a1):**
```powershell
$env:CROC_RELAY = "192.168.1.10:9009"
$env:CROC_SECRET = "<mã nhóm A in ra>"
.\croc-nvl.exe group join --out .\nhan-a1 --name may-a1
```

**B, cửa sổ 1 (member b1, gian lận):** chạy **trước** b2 vài giây.
```powershell
$env:CROC_RELAY = "192.168.1.10:9009"
$env:CROC_SECRET = "<mã nhóm>"
.\croc-nvl.exe group join --out .\nhan-b1 --name may-b1 --corrupt-forward
```

**B, cửa sổ 2 (member b2):**
```powershell
$env:CROC_RELAY = "192.168.1.10:9009"
$env:CROC_SECRET = "<mã nhóm>"
.\croc-nvl.exe group join --out .\nhan-b2 --name may-b2
```

### Mong đợi
- Các lượt từ origin tới máy B có dòng `đi thẳng LAN, bên nhận nối tới <IP A>:9014` (9014 trở lên, vì relay trên A đã chiếm 9009–9013).
- Khi may-b1 được giao gửi tiếp, người nhận báo `hash_mismatch`, origin in `[⛔] Cấm nguồn ... may-b1`, và người đó nhận lại từ nguồn khác.
- Nếu một member trên A nhận từ một member trên B (hoặc ngược lại), đó là **chuyển tiếp giữa 2 máy thật**: dòng `[→]` ghi `bên nhận nối tới <IP của B>:9009`. Trên B, `.\scripts\group\watch-connections.ps1` thấy kết nối `Established` từ IP của A.
- Muốn thử không gian lận: bỏ `--corrupt-forward` ở may-b1.
- Muốn thấy rõ lợi ích của p2p trên 2 máy: thêm `--throttleUpload 4M` cho origin (mặc định áp cho mọi máy, kể cả member khi gửi tiếp) và so với `--mode par`. Thêm `--throttle-scope origin` nếu chỉ muốn giới hạn origin (mục 6).

## 5. Mẫu báo kết quả

```text
1 máy:
  a) p2p 3 member: hoàn tất ... s; có người nhận từ member khác? ...
  b) gian lận: có thấy hash_mismatch + "Cấm nguồn"? cả 4 file KHOP? ...
  c) seq ... s / par ... s / p2p ... s; origin gửi ... / ... / ... lượt
2 máy (IP A = ..., IP B = ..., wifi = ...):
  Lượt nào đi thẳng giữa A và B (dòng [→] và IP): ...
  Có chuyển tiếp giữa 2 máy không: ...
  Bài gian lận: ...
Lỗi lạ / ghi chú: ...
```

## 6. Bổ sung bước B (07/12, sau buổi thử G1–G3)

Làm theo mục 3.2 và 3.3 của `BAO_CAO_THU_G1_G3.md`. Không đổi gì trong croc gốc; chỉ sửa `src/group`, `src/cli/group.go` và `thu-1-may.ps1`.

### 6.1 `--throttleUpload` áp cho ai (`--throttle-scope`)

`--throttleUpload` **mặc định áp cho mọi máy**: origin gửi giá trị này cho mọi member trong `group-welcome`, nên member **khi gửi tiếp** cũng bị giới hạn cùng mức. Mỗi máy có một bộ giới hạn riêng, dùng chung cho mọi lượt máy đó gửi cùng lúc.

| | `--throttle-scope all` (mặc định) | `--throttle-scope origin` |
|---|---|---|
| Origin | bị giới hạn | bị giới hạn |
| Member khi gửi tiếp (`p2p`) | bị giới hạn cùng mức | **không** giới hạn |
| Mô phỏng | mọi máy đều có đường upload hẹp | origin mạng yếu, trong LAN thì nhanh |

- Ở `seq`/`par` chỉ origin gửi, nên phạm vi không ảnh hưởng gì.
- Origin in rõ phạm vi ở dòng `Giới hạn gửi:`. Ở `p2p` với scope `all`, member in thêm `Origin đặt giới hạn 2M/s cho máy này khi gửi tiếp cho người khác.`
- Deadline của lượt gửi tiếp tính theo tốc độ của **nguồn**: với scope `origin`, nguồn là member thì tính như không giới hạn.

Chạy trên 1 máy (07/12, 2 member, 20 MB, `-Throttle 2M`):

```powershell
.\scripts\group\thu-1-may.ps1 -Members 2 -SizeMB 20 -Throttle 2M -Mode par
.\scripts\group\thu-1-may.ps1 -Members 2 -SizeMB 20 -Throttle 2M -Mode p2p
.\scripts\group\thu-1-may.ps1 -Members 2 -SizeMB 20 -Throttle 2M -Mode p2p -ThrottleScope origin
```

| Chế độ | Hoàn tất | Lượt gửi tiếp may-1 → may-2 |
|---|---|---|
| par | 19,6 s | (không có) |
| p2p, scope all | 19,3 s | 9,7 s, 2,1 MiB/s |
| p2p, scope origin | **10,3 s** | **0,7 s**, 29,5 MiB/s |

Với 2 member và scope `all`, p2p **không** nhanh hơn par: cả hai đều phải đẩy 2 × 20 MiB qua các đường 2 MiB/s. Với scope `origin`, p2p thắng rõ ngay cả khi chỉ có 2 member, vì lượt gửi tiếp chỉ bị giới hạn bởi tốc độ LAN. Trên wifi thật lượt đó chậm hơn 0,7 s (khoảng 5–20 MiB/s tuỳ sóng) nhưng vẫn nhanh hơn 2 MiB/s nhiều.

### 6.2 Trùng `--name`

Khi member mới có tên trùng với một member đã vào (kể cả đã rớt), origin **tự thêm hậu tố** `-2`, `-3`… và in cảnh báo:

```text
[!] Tên "may-vm1" trùng với thành viên #1, nên trong nhóm gọi máy mới là "may-vm1-2". Lần sau hãy chạy join với --name khác.
```

Member đó cũng được báo (trong `group-welcome` có trường mới `name`): `[!] Tên "may-vm1" đã có máy khác trong nhóm dùng; origin gọi máy này là "may-vm1-2".` Nhờ vậy bảng cuối và log GĐ4 không lẫn hai máy với nhau.

### 6.3 Lệnh cho member dùng Linux

Ngoài 3 dòng PowerShell, origin in thêm dạng bash:

```text
Trên máy thành viên dùng Linux/macOS, chạy trong terminal (bash):
  export CROC_RELAY="192.168.1.10:9009"
  export CROC_SECRET="<mã nhóm>"
  ./croc-nvl group join    # thay croc-nvl bằng tên file croc trên máy đó
```

Tên file lấy từ tên file origin đang chạy, bỏ đuôi `.exe`. Nếu bản Linux có tên khác (ví dụ `croc-nvl-linux`) thì sửa tên trong dòng cuối. Mật khẩu relay vẫn **không** được in ra; nếu relay có mật khẩu, origin chỉ nhắc đặt thêm biến `CROC_PASS`.

### 6.4 Bảng cuối ghi rõ lượt hỏng

Cột "Đã gửi tiếp" tách thành **"Gửi tiếp xong"** và **"Gửi tiếp hỏng"**. Máy bị cấm có thêm chữ `(bị cấm gửi)` ở cột "Kết quả". Ví dụ ở bài gian lận:

```text
#  Thành viên  Kết quả            Xong lúc (s)  Nhận từ   Đường  Số lần thử  Gửi tiếp xong  Gửi tiếp hỏng
1  may-1       done (bị cấm gửi)  0.6           origin    lan    1           0              1
2  may-3       done               1.8           #3 may-2  lan    2           0              0
3  may-2       done               1.2           origin    lan    1           1              0
Origin gửi xong 2 lượt (2.0 MiB), hỏng 0 lượt. Thành viên gửi tiếp xong 1 lượt (1.0 MiB), hỏng 1 lượt.
Origin gửi cùng lúc nhiều nhất 1 lượt.
Lượt hỏng: lý do từng lượt ở các dòng [!] phía trên. Người nhận của lượt hỏng được giao lại, nên "Số lần thử" > 1.
Nguồn bị cấm vì gửi file sai: #1 may-1 (lượt gửi sai được tính vào cột "Gửi tiếp hỏng").
```

"Gửi tiếp hỏng" đếm **mọi** lượt máy đó làm nguồn mà không xong: gửi file sai, bên nhận rớt mạng, quá hạn… Lượt hỏng của origin nằm ở dòng `Origin gửi xong … hỏng … lượt`.

### 6.5 Test thêm ở bước B

| Test | Kiểm tra |
|---|---|
| `TestGroupThrottleScope` | p2p 2 member, 2 MiB, 512k. Scope `all`: lượt gửi tiếp 3,6 s (bị giới hạn). Scope `origin`: 0,6 s. Lượt của origin luôn ≥ 3 s |
| `TestGroupDuplicateNames` | 3 member cùng `--name may-x` → `may-x`, `may-x-2`, `may-x-3`, có 2 cảnh báo |
| `TestUniqueName` | Hậu tố đúng, kể cả khi ai đó tự đặt tên `may-vm1-2` |
| `TestPrintHeader…` | Có cả lệnh PowerShell lẫn bash; không lộ mật khẩu relay; dòng giới hạn ghi đúng phạm vi |
| `TestPrintSummaryShowsFailedSends` | Bảng có cột "Gửi tiếp hỏng", chữ "bị cấm gửi", dòng tổng có số lượt hỏng |
| `TestGroupCorruptSourceIsBanned` (bổ sung) | Máy gian lận có `SendFailed ≥ 1` và bảng cuối ghi rõ |
| `TestGroupLANFallsBackToRelay` (bổ sung) | Origin: 1 lượt hỏng (LAN) + 1 lượt xong (relay) |
