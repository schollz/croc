# Phiếu thử nhóm: 3–4 laptop khác mạng + VM (khoảng 75 phút)

Mục tiêu của buổi thử:
1. Đo **bảng so sánh 3 chế độ, mỗi chế độ 3 lần** (tiêu chí 4 và 8). Log lưu vào `logs\thu-nhom`; [DEMO.md](DEMO.md) dùng lại thư mục này.
2. Thử phân cụm khi các máy **khác mạng thật**, dùng relay công khai (tiêu chí 5).
3. Thử các tình huống lỗi qua Internet: gửi sai, rớt mạng, Wi-Fi trường chặn kết nối thẳng.
4. Tập kịch bản demo (a) một lần và **quay video** làm dự phòng.

Log và lệnh `report`: xem [PHASE4.md](PHASE4.md).

## Vai trò

| Máy | Mạng | Chạy | Ghi chú |
|---|---|---|---|
| **L**, laptop chính | hotspot **H0** (điện thoại của người giữ L) | origin, Wireshark | |
| **VM1**, **VM2** (trên L) | Bridged vào Wi-Fi của L, tức cũng là H0 | member, bash | cùng cụm A với L |
| **B1**, **B2**, (**B3**) | mỗi máy một hotspot riêng: H1, H2, (H3) | member, PowerShell | mỗi máy một cụm |

**N** = số member = 2 VM + số laptop bạn (4 hoặc 5). Mọi lệnh dưới đây ghi `--expect N`; thay N bằng số thật.

Phân công thêm: một người **ghi bảng** ở cuối phiếu (phòng khi log hỏng), một người **quay màn hình** L (Win+Alt+R của Xbox Game Bar, hoặc OBS).

Mã nhóm của từng lần chạy gửi qua nhóm chat. Origin chép **khối PowerShell** (cho B1–B3) và **khối bash** (cho VM) mà nó in ra. Mỗi mã chỉ dùng cho một lần chạy. Không chép mã nhóm vào tài liệu hay báo cáo.

## Phần 0. Chuẩn bị (10 phút)

**Mọi máy, trước khi chạy bất kỳ lệnh nào (bắt buộc):** tắt VPN (Cloudflare WARP, VPN trường/công ty…) và dừng mọi tiến trình croc cũ, kể cả relay của lần thử trước. Lỗi "seq chậm ở lượt 2" hôm 07/12 không còn khi đã làm hai việc này ([PHASE4.md](PHASE4.md) mục 5).
```powershell
Get-Process croc-nvl -ErrorAction SilentlyContinue | Stop-Process -Force    # Windows
```
```bash
pkill -f croc-nvl                                                           # VM
```

**L** (trong thư mục repo, nhánh `nvl-group`):
- Build `croc-nvl.exe` và `croc-nvl-linux`, gửi cho các bạn: làm theo [BUILD_GUI_NHOM.md](BUILD_GUI_NHOM.md). Chép `croc-nvl-linux` vào 2 VM với tên `croc-nvl` (`chmod +x croc-nvl`).
- Tạo file thử và cất log cũ:
  ```powershell
  .\scripts\group\make-testfile.ps1 -SizeMB 5  -Path .\thu-5MB.bin
  .\scripts\group\make-testfile.ps1 -SizeMB 10 -Path .\thu-10MB.bin
  .\scripts\group\make-testfile.ps1 -SizeMB 20 -Path .\thu-20MB.bin
  Remove-Item Env:CROC_RELAY -ErrorAction SilentlyContinue      # dùng relay công khai mặc định
  # logs\thu-nhom phải TRỐNG trước lần đo đầu tiên. Có log cũ (lần tập, phiếu thử) thì cất sang tên khác:
  if (Test-Path logs\thu-nhom) { Move-Item logs\thu-nhom "logs\thu-nhom-cu-$(Get-Date -Format MMdd-HHmm)" }
  ```
- PowerShell **admin**: `.\scripts\group\firewall.ps1 -ExePath .\croc-nvl.exe`. Đặt mạng H0 là **Private** (hotspot thường bị Windows xếp vào Public).

**VM1, VM2:**
```bash
unset CROC_RELAY
sudo ufw allow 9009:9049/tcp     # hoặc: sudo ufw disable (bật lại sau buổi thử)
ip -4 addr | grep inet           # phải có IP cùng dải với L
```

**B1, B2, B3:** làm phần "Phía các bạn" trong [BUILD_GUI_NHOM.md](BUILD_GUI_NHOM.md) (giải nén, `Unblock-File`, so SHA-256 với L, `firewall.ps1`). Rồi trong PowerShell, ở thư mục có `croc-nvl.exe`:
```powershell
Remove-Item Env:CROC_RELAY -ErrorAction SilentlyContinue
```
Firewall trên B1–B3 không bắt buộc ở phần 1–3, vì mỗi máy ở một mạng riêng và chỉ nối ra relay. Phần 4 thì **bắt buộc**: chạy `firewall.ps1` (admin) và đặt mạng Private. Nếu Windows hỏi "Allow access" khi chạy lần đầu, bấm **Allow**. Nếu lỡ bấm Cancel thì chạy `firewall.ps1`: script sẽ gỡ rule chặn.

### Log của buổi thử

Mỗi phần ghi log vào **một thư mục riêng**, để số liệu đo không lẫn với các lần thử lỗi:

| Phần | Thư mục (`--log-dir`) |
|---|---|
| 1. Khởi động | `logs\khoi-dong` |
| 2. Đo 3 chế độ | `logs\thu-nhom` (chỉ có 9 lần đo, cộng lần hỏng nếu có) |
| 3. Tình huống lỗi | `logs\loi` |
| 4. Cùng mạng, 100 MB | `logs\lan-100` |

- `group report <thư mục>` chỉ đọc các file `.jsonl` nằm **ngay trong** thư mục đó, không đọc thư mục con. Vì vậy `group report logs` **không** gộp các phần trên, và `group report logs\thu-nhom` chỉ có số liệu đo.
- Các cờ (`--md`, `--detail`) phải đứng **trước** thư mục: `group report --md logs\thu-nhom`. Viết `group report logs\thu-nhom --md` sẽ báo lỗi không tìm thấy file `--md`.
- Lỡ ghi một lần chạy sai vào `logs\thu-nhom` (sai file, sai cờ, có người vào nhầm) mà lần đó vẫn chạy xong: cất file của lần đó ra chỗ khác. Tên file là dòng `Log:` ở phần đầu màn hình origin:
  ```powershell
  New-Item -ItemType Directory -Force logs\bo | Out-Null; Move-Item logs\thu-nhom\<groupID>.jsonl logs\bo\
  ```

## Phần 1. Khởi động (5 phút)

**L:**
```powershell
.\croc-nvl.exe group send --expect N --mode p2p --log-dir logs\khoi-dong .\thu-5MB.bin
```
**VM1, VM2 vào trước**: dán khối bash, thêm `--out ./nhan --name vm1` (hoặc `vm2`). Sau đó **B1–B3** dán khối PowerShell, thêm `--out .\nhan --name b1` (`b2`, `b3`).

**Mong đợi:**
- Khi B1 vào: `[≈] #3 b1 có IP công cộng … khác origin, #1 vm1, #2 vm2 → khác mạng, không cần probe.`
- `Cụm LAN (theo probe): A = origin, #1 vm1, #2 vm2 | B = #3 b1 | C = #4 b2 | …`
- Lượt trong cụm A: `đi thẳng LAN`. Lượt sang B1–B3: `qua relay chung, vì hai máy khác mạng (khác IP công cộng)`, thành công ngay **lần 1**. (Nếu hai hotspot đi chung một IP của nhà mạng thì dòng này là `vì probe cho thấy không nối thẳng được`; vẫn đúng.)
- Bảng cuối: mọi dòng `done`.

Nếu VM1 và VM2 **không** cùng cụm A với origin: kiểm tra IP của VM (bước chuẩn bị), firewall trên L, ufw trên VM. Nếu hai bạn trên **cùng một nhà mạng** mà vẫn thấy dòng `KHÔNG nối được … (hết thời gian)` thay cho `khác mạng, không cần probe`: hai hotspot đang đi Internet qua cùng một IP của nhà mạng. Kết quả vẫn đúng (khác cụm), chỉ chậm thêm khoảng 1,5 s lúc vào nhóm.

## Phần 2. Đo 3 chế độ, mỗi chế độ 3 lần (khoảng 35 phút)

Mọi lần chạy dùng **cùng file 20 MB** và cùng giới hạn **1 MiB/s cho mỗi máy** (`--throttleUpload 1M`, mặc định áp cho cả origin lẫn member gửi tiếp). Giới hạn này giúp các máy có đường upload giống nhau, vì upload 4G mỗi máy một khác và thay đổi liên tục. Log vào **`logs\thu-nhom`**.

**Chạy xen kẽ** seq → par → p2p → seq → par → p2p → seq → par → p2p. Nếu mạng 4G chậm đi giữa buổi, cả 3 chế độ cùng chịu như nhau.

```powershell
# seq: origin gửi lần lượt từng người
.\croc-nvl.exe group send --expect N --mode seq --throttleUpload 1M --log-dir logs\thu-nhom .\thu-20MB.bin
# par: origin gửi song song cho mọi người (dùng chung 1 MiB/s)
.\croc-nvl.exe group send --expect N --mode par --throttleUpload 1M --log-dir logs\thu-nhom .\thu-20MB.bin
# p2p: ai có file thì gửi tiếp
.\croc-nvl.exe group send --expect N --mode p2p --throttleUpload 1M --log-dir logs\thu-nhom .\thu-20MB.bin
```
Mỗi lần, member vào theo **cùng thứ tự**: VM1, VM2, B1, B2, B3. Sau mỗi lần, người ghi chép điền một dòng vào bảng ở cuối phiếu.

**Thời gian ước tính** (N = 5, 20 MiB, 1 MiB/s): `seq` và `par` khoảng 100 s, `p2p` khoảng 60 s (3 vòng: 1 → 2 → 4 máy có file), cộng khoảng 1 phút để mọi người vào nhóm.

**Dung lượng 4G:** mỗi lần `seq`/`par`, H0 upload khoảng 60 MB (3 lượt sang B1–B3; lượt sang VM không đi qua 4G). Cả phần 2 tốn khoảng 450 MB upload trên H0 và khoảng 180 MB download trên mỗi máy bạn. Nếu dung lượng hạn chế thì dùng file 10 MB với `--throttleUpload 512k` (thời gian như cũ). Ghi lại lựa chọn vào phiếu.

**Lần chạy hỏng** (ai đó vào nhầm, Ctrl+C…): chạy lại lần đó. Lần hỏng vẫn có trong log nhưng `report` không tính vào trung bình.

Xong phần 2:
```powershell
.\croc-nvl.exe group report logs\thu-nhom
```
Kiểm tra bảng "Trung bình theo cấu hình" có 3 dòng seq / par / p2p, cột "Số lần" = 3. **Mong đợi:** `p2p` có "Tổng TB" nhỏ nhất và "Origin gửi TB" nhỏ hơn hẳn (khoảng 40 MiB so với 100 MiB).

## Phần 3. Tình huống lỗi (15 phút)

Log vào `logs\loi` (không lẫn với số liệu đo).

**3a. Gửi sai qua relay.** **B1 vào trước**, có thêm cờ `--corrupt-forward`. Đợi B1 in `Đã vào nhóm` rồi mới tới VM1, VM2, B2, B3.
```powershell
.\croc-nvl.exe group send --expect N --mode p2p --log-dir logs\loi .\thu-10MB.bin
```
Mong đợi: B1 nhận đầu tiên (từ origin), rồi được giao gửi tiếp cho máy đang chờ mà origin chưa rảnh để gửi, thường là VM2, qua relay vì khác mạng. Lượt đó `hỏng (hash_mismatch …)`, rồi `[⛔] Cấm nguồn #1 b1`, rồi người đó nhận lại từ nguồn khác (`lần 2`). Bảng cuối: `done (bị cấm gửi)`.

**3b. Rớt mạng giữa lúc gửi tiếp.**
```powershell
.\croc-nvl.exe group send --expect N --mode p2p --throttleUpload 1M --log-dir logs\loi .\thu-20MB.bin
```
Khi một máy bạn in `[↑] Lượt #k: gửi tiếp cho …`, đợi khoảng 5 s rồi **tắt Wi-Fi** trên máy đó (không Ctrl+C).
Mong đợi: tối đa khoảng 15 s sau, origin in `[-] … mất kết nối`, `hỏng (offline)` hoặc `hỏng (croc_error …)`, rồi giao lại cho người nhận. Bảng cuối: máy rớt có "Gửi tiếp hỏng" = 1. Người nhận của lượt đó có "Số lần thử" = 2.

**3c. Wi-Fi trường (chỉ làm nếu đang ở trường).** L, B1 và B2 cùng vào Wi-Fi trường, các VM tắt. Dùng relay công khai:
```powershell
.\croc-nvl.exe group send --expect 2 --mode p2p --log-dir logs\loi .\thu-5MB.bin
```
- Thấy `[≈] Probe của #1 b1: nối thẳng được origin …` và mọi lượt đi `lan`: Wi-Fi trường **không** chặn, kịch bản (b) dùng được Wi-Fi trường.
- Thấy `KHÔNG nối được … (hết thời gian)` và mọi lượt đi `relay`: Wi-Fi trường **chặn** (client isolation). Kịch bản (b) phải dùng hotspot điện thoại. Kết quả nhóm vẫn đúng, chỉ chậm hơn.

## Phần 4. (Tùy chọn, 15 phút) Cùng một mạng, file 100 MB

Theo BRIEF mục 8 (file 100 MB). Đây cũng là bài tập cho kịch bản (b) của [DEMO.md](DEMO.md). Mọi máy vào **cùng hotspot H0**. B1–B3 **phải** chạy `firewall.ps1` và đặt mạng Private. Relay chạy trên L, nên không đụng tới relay công khai:
```powershell
# L, cửa sổ riêng:
.\croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60
# L và B1-B3 (thay <IP L>); VM: export CROC_RELAY="<IP L>:9009"
$env:CROC_RELAY = "<IP L>:9009"
.\scripts\group\make-testfile.ps1 -SizeMB 100 -Path .\thu-100MB.bin    # chỉ trên L
.\croc-nvl.exe group send --expect N --mode seq --throttleUpload 2M --log-dir logs\lan-100 .\thu-100MB.bin
```
Chạy `seq`, `par`, `p2p`, mỗi chế độ 1 lần (thêm lần nếu còn thời gian). Mong đợi: một cụm A duy nhất, mọi lượt đi `lan`, `p2p` nhanh hơn rõ rệt. Bật Wireshark trên L trong lần `p2p` để luyện phần Wireshark của demo.

Xong thì chuyển lại relay công khai: `Remove-Item Env:CROC_RELAY` (VM: `unset CROC_RELAY`).

## Phần 5. Tập demo (10 phút)

Chạy đúng kịch bản (a) trong [DEMO.md](DEMO.md) mục 3, bấm giờ, và **quay video** toàn bộ màn hình L. Ghi lại phút nào bị chậm.

## Cuối buổi

```powershell
.\croc-nvl.exe group report logs\thu-nhom
.\croc-nvl.exe group report --md --detail logs\thu-nhom | Out-File -Encoding utf8 ket-qua-thu-nhom.md
Compress-Archive -Path logs -DestinationPath logs-thu-nhom.zip
```
- Không dùng `>` để lưu ra file: PowerShell 5.1 ghi UTF-16, tiếng Việt sẽ hỏng.
- `logs\` có IP của các máy trong nhóm và đã nằm trong `.gitignore`. Giữ file zip trong nhóm, không đẩy lên GitHub.
- Gửi lại: `ket-qua-thu-nhom.md`, bảng ghi tay bên dưới, kết quả phần 1 và 3, video.

## Bảng ghi tay (phòng khi log hỏng)

```text
Ngày: ...   N = ...   File: 20 MB / 10 MB   Giới hạn: 1M / 512k   Số bạn: ...
Mạng: H0 = ... (nhà mạng)   H1 = ...   H2 = ...   H3 = ...

Lần | Chế độ | Tổng (s) | Origin gửi (lượt) | Thành viên gửi (lượt) | Lượt hỏng | Ghi chú
----+--------+----------+-------------------+-----------------------+-----------+--------
 1  | seq    |          |                   |                       |           |
 2  | par    |          |                   |                       |           |
 3  | p2p    |          |                   |                       |           |
 4  | seq    |          |                   |                       |           |
 5  | par    |          |                   |                       |           |
 6  | p2p    |          |                   |                       |           |
 7  | seq    |          |                   |                       |           |
 8  | par    |          |                   |                       |           |
 9  | p2p    |          |                   |                       |           |

Phần 1: dòng "Cụm LAN" = ...
Phần 3a: lượt hỏng hash_mismatch? ...  cấm b1? ...  nhận lại từ ...
Phần 3b: phát hiện sau ... s   lý do = offline / croc_error   giao lại? ...
Phần 3c: Wi-Fi trường chặn? có / không
Phần 4:  seq ... s   par ... s   p2p ... s
Phần 5:  demo hết ... phút; chỗ chậm: ...
```
