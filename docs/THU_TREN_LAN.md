# Buổi thử trên laptop thật: C2–C7 (giai đoạn 0) và GĐ2

Một buổi khoảng **60–90 phút**, cần **4 laptop** Windows cùng một wifi. Làm **đúng thứ tự** dưới đây: bài trước chuẩn bị cho bài sau, và C6 cho biết wifi có dùng được không trước khi tốn thời gian vào các bài khác.

Đặt vai cho 4 máy và giữ nguyên suốt buổi:

| Vai | Việc chính |
|---|---|
| **R** | Chạy relay suốt buổi; ở GĐ2 làm thêm một member |
| **A** | Máy gửi (C3, C5, C7) và origin (GĐ2) |
| **B** | Máy nhận; ở GĐ2 là member (bài gian lận) |
| **C** | Máy nhận thứ hai (C7); ở GĐ2 là member |

Chỉ có 3 máy thì cho R kiêm luôn vai C.

Chi tiết và giải thích của từng bài nằm ở [PHASE0.md](PHASE0.md) (C2–C7) và [PHASE2.md](PHASE2.md) (GĐ2). Trang này chỉ là thứ tự chạy.

---

## 0. Chuẩn bị ở nhà (1 người, máy có Go)

```powershell
cd "đường-dẫn-tới\croc"
git checkout nvl-group
git pull
go build -o croc-nvl.exe .
.\croc-nvl.exe --version                     # croc version 11.6.6
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass
.\scripts\group\thu-1-may.ps1                # thử nhanh trên 1 máy: phải in "Tat ca 3 may nhan dung file."
```

Tạo thư mục `C:\croc-nhom3` gồm `croc-nvl.exe` và nguyên thư mục `scripts\group`, giữ đúng cấu trúc:

```text
C:\croc-nhom3\croc-nvl.exe
C:\croc-nhom3\scripts\group\*.ps1
```

Chép thư mục này sang 4 laptop (USB hoặc chat). **Mọi máy phải dùng cùng một file `croc-nvl.exe`.**

---

## 1. Chuẩn bị trên MỖI laptop (10 phút)

**a) Mở khóa file** (file tải qua mạng bị Windows đánh dấu). PowerShell thường:
```powershell
cd C:\croc-nhom3
Get-ChildItem -Recurse | Unblock-File
```

**b) Firewall và loại mạng.** Mở PowerShell bằng *Run as administrator*:
```powershell
cd C:\croc-nhom3
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass
.\scripts\group\firewall.ps1 -ExePath .\croc-nvl.exe
```
Xem bảng cuối mà script in ra. Nếu cột `NetworkCategory` là `Public`, chạy (thay tên card theo cột `InterfaceAlias`):
```powershell
Set-NetConnectionProfile -InterfaceAlias "Wi-Fi" -NetworkCategory Private
```
Nếu suốt buổi Windows hiện hộp thoại *Allow access* cho croc-nvl thì bấm **Allow**. **Không bấm Cancel**, vì Cancel tạo luật chặn (xem PHASE1.md, mục "Sự cố thường gặp").

**c) Ghi IP wifi.** Chạy `ipconfig`, xem mục *Wireless LAN adapter Wi-Fi* → *IPv4 Address* và *Subnet Mask*. Điền vào bảng, rồi gửi cho cả nhóm:

| Máy | IP wifi | Subnet mask |
|---|---|---|
| R | | |
| A | | |
| B | | |
| C | | |

**d) Mỗi cửa sổ PowerShell** mở để chạy croc (trừ cửa sổ relay) đều chạy 3 dòng này trước (thay `192.168.1.10` bằng IP của **R**):
```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass
$env:CROC_RELAY = "192.168.1.10:9009"
$env:CROC_NO_UPDATE_CHECK = "true"
```

---

## 2. C6: wifi có cho 2 laptop nói chuyện thẳng không? (5 phút, LÀM TRƯỚC)

Mọi bài sau đều cần kết nối thẳng giữa các máy, nên kiểm tra việc này trước.

**B** mở một cổng nghe thử (để đó, xong thì Ctrl+C):
```powershell
.\croc-nvl.exe relay --ports 9300,9301
```
**A**:
```powershell
Test-NetConnection <IP của B> -Port 9300
ping <IP của B>
```
Rồi đổi vai: A mở cổng, B thử tới A.

- `TcpTestSucceeded : True` cả hai chiều: **tốt**, làm tiếp.
- `False` cả hai chiều dù đã chạy firewall.ps1: nhiều khả năng wifi bật *client isolation* (chặn các máy nói chuyện với nhau). **Chuyển cả 4 máy sang hotspot điện thoại**, làm lại bước 1c, 1d và bài C6, rồi mới làm tiếp. Ghi lại kết quả của cả hai mạng.

---

## 3. C2: relay (5 phút)

**R**, mở một cửa sổ đặt tên "RELAY", để chạy suốt buổi:
```powershell
cd C:\croc-nhom3
.\croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60
```
Mong đợi: thấy `starting TCP server on :9009` … `:9013`.

**A, B, C** kiểm tra đường tới relay:
```powershell
Test-NetConnection <IP của R> -Port 9009       # mong đợi TcpTestSucceeded : True
```

---

## 4. C3: bên nhận vào room trước bên gửi, F5 (10 phút)

Dùng A (gửi) và B (nhận). Trên A tạo file thử một lần:
```powershell
.\scripts\group\make-testfile.ps1 -SizeMB 100
```
Làm 3 lần, **mỗi lần một code mới**: A chạy `.\scripts\group\new-code.ps1`, đọc code cho B, rồi cả hai máy đặt `$env:CROC_SECRET = "<code>"`.

| Lần | Thứ tự | Lệnh | Mong đợi |
|---|---|---|---|
| 1 | B trước, đếm **10 s**, rồi A | B: `.\croc-nvl.exe --yes --overwrite`  A: `.\croc-nvl.exe send --transport relay .\test-100MB.bin` | Khoảng 5 s sau khi bắt đầu, B báo `local discovery failed`. Bấm Ctrl+C ở A |
| 2 | B trước, đếm **2 s**, rồi A | như trên | B nhận được; dòng `Receiving (<-...)` có **1** địa chỉ (qua relay) |
| 3 | **A trước**, đợi A in `On the other computer, run:`, rồi B | như trên | Dòng `Receiving (IP-B<-IP-A)` có **2** địa chỉ (đi thẳng) |

---

## 5. C5: `--transport relay` có còn đi thẳng trong LAN không? (10 phút)

A gửi, B nhận, R chỉ chạy relay.

1. **A**, mở thêm một cửa sổ: `.\scripts\group\watch-connections.ps1`. Có thể mở thêm `resmon.exe` → tab *Network* → *TCP Connections*.
2. Code mới cho A và B (như bài C3).
3. **A**: `.\croc-nvl.exe send --transport relay .\test-100MB.bin`. Đợi A in code, rồi **B**: `.\croc-nvl.exe --yes --overwrite`.
4. Mong đợi: B in `Receiving (IP-B<-IP-A)`. Trên A, các kết nối `Established` có RemoteAddress là **IP của B**, và resmon cho thấy *Send (B/sec)* lớn tới IP của B, **không phải** tới IP của R.
5. **Đối chứng** (code mới): A chạy `.\croc-nvl.exe send --no-local --transport relay .\test-100MB.bin`. Lần này dữ liệu phải đi tới **IP của R**, và B in một địa chỉ.

---

## 6. C7: 2 bên gửi cùng lúc thì bên nhận có vào nhầm không, F12 (15 phút)

**Phần 1: croc thường, lặp 5 lần:**
1. **A** mở **2 cửa sổ** (đều đã làm bước 1d), mỗi cửa sổ một code riêng: X và Y. Cả hai chạy `.\croc-nvl.exe send --transport relay .\test-100MB.bin`, đợi cả hai in `On the other computer, run:`.
2. **B** đặt code X, **C** đặt code Y. Đếm 3-2-1 rồi **cùng lúc** chạy `.\croc-nvl.exe --yes --overwrite`. Làm **trong vòng 20 giây** sau khi A in code, vì bên gửi chỉ phát multicast trong 30 s.
3. Ghi lại cho từng bên nhận: nhận xong, hay **đứng yên quá 30 s không có thanh tiến độ** (= vào nhầm). Ctrl+C các cửa sổ còn treo, đổi code mới, lặp lại.

**Phần 2: phương án A (đặt IP), lặp 3 lần:**
1. Làm lại bước 1. Trên A xem cổng của từng cửa sổ gửi:
   ```powershell
   Get-Process croc-nvl | Sort-Object StartTime | Format-Table Id, StartTime
   Get-NetTCPConnection -State Listen -OwningProcess (Get-Process croc-nvl).Id |
       Sort-Object OwningProcess, LocalPort | Format-Table OwningProcess, LocalPort
   ```
   Tiến trình có `StartTime` sớm hơn là cửa sổ X. Với mỗi tiến trình, **cổng nhỏ nhất** là cổng cần dùng.
2. **B**: `.\croc-nvl.exe --ip <IP-A>:<cổng của X> --yes --overwrite`. **C** làm tương tự với cổng của Y.
3. Mong đợi: lần nào cũng nhận đúng file, dòng `Receiving` có 2 địa chỉ.

---

## 7. GĐ2: `croc group` chế độ p2p (25 phút)

Vai: **A** là origin; **B**, **C**, **R** là 3 member (R mở **cửa sổ mới**, cửa sổ RELAY vẫn chạy). Mỗi lần A chạy `group send` sẽ có **mã nhóm mới**, nên member phải đặt lại `CROC_SECRET` và chạy lại `group join` mỗi lần (member tự thoát khi nhóm xong).

Lệnh của member (thay `x` bằng tên máy: `r`, `b`, `c`):
```powershell
$env:CROC_SECRET = "<mã nhóm A in ra>"
.\croc-nvl.exe group join --out .\nhan --name may-x
```

**G1. p2p cơ bản, file 100 MB**
- **A**: `.\croc-nvl.exe group send --expect 3 --mode p2p .\test-100MB.bin`
- B, C, R: chạy lệnh member ở trên.
- Trên **B** (hoặc C) mở thêm `.\scripts\group\watch-connections.ps1`: lúc B gửi tiếp sẽ thấy kết nối từ IP của **máy member khác** (không phải A).
- Mong đợi:
  - Dòng `[→] Lượt #k: #i may-x → #j may-y (... bên nhận nối tới <IP máy x>:90xx)`, nghĩa là có chuyển tiếp giữa 2 laptop. Cổng là 9009 trên B/C, và 9014 trở lên trên R vì relay đã chiếm 9009–9013.
  - Bảng tổng kết: cột "Nhận từ" có ít nhất một member; dòng cuối ghi `Thành viên gửi tiếp xong ≥ 1 lượt`.
  - Tất cả `done`.

**G2. Cấm nguồn gian lận**
- **A** chạy lại `group send` như G1 (mã mới).
- **B chạy trước** (đặt mã mới), đợi B in `Đã vào nhóm` rồi C và R mới chạy:
  ```powershell
  .\croc-nvl.exe group join --out .\nhan --name may-b --corrupt-forward
  ```
- Mong đợi: B in `[DEMO] ... SỬA 1 BYTE`. Origin in `hash_mismatch`, rồi `[⛔] Cấm nguồn #1 may-b`, rồi người bị gửi sai nhận lại từ nguồn khác. Bảng cuối: may-b ghi `done (bị cấm gửi)`, cột "Gửi tiếp hỏng" = 1, và có dòng `Nguồn bị cấm vì gửi file sai: #1 may-b`. Mọi máy vẫn `done`.

**G3. So sánh 3 chế độ với "đường upload hẹp"**
- **A** tạo file 50 MB một lần: `.\scripts\group\make-testfile.ps1 -SizeMB 50`
- Chạy lần lượt 3 lệnh, mỗi lệnh là một lượt chạy đầy đủ (member chạy lại `group join` mỗi lần):
  ```powershell
  .\croc-nvl.exe group send --expect 3 --mode seq --throttleUpload 2M .\test-50MB.bin
  .\croc-nvl.exe group send --expect 3 --mode par --throttleUpload 2M .\test-50MB.bin
  .\croc-nvl.exe group send --expect 3 --mode p2p --throttleUpload 2M .\test-50MB.bin
  ```
- Vì sao giới hạn 2 MiB/s: trên **wifi**, mọi máy dùng chung một kênh sóng. Không giới hạn thì "cổ chai" là wifi chứ không phải đường upload của từng máy, và lợi ích của p2p bị che mất. Giới hạn mỗi máy 2 MiB/s (thấp hơn khả năng của wifi) mô phỏng đúng "đường upload hẹp" của đề tài.
- **Giới hạn áp cho mọi máy**: ở `p2p`, member khi gửi tiếp cũng chỉ được 2 MiB/s (origin in `Giới hạn gửi: 2M/s cho MỖI MÁY: origin VÀ mọi thành viên khi gửi tiếp`). Muốn chỉ giới hạn origin, thêm `--throttle-scope origin` (PHASE2.md mục 6.1).
- Lý thuyết với 3 member: seq ≈ par ≈ 3 × 50 MiB ÷ 2 MiB/s ≈ 75 s; **p2p ≈ 50 s** (2 vòng × 25 s); origin chỉ gửi 100 MiB thay vì 150 MiB.
- Ghi "Hoàn tất sau … s" và dòng "Origin gửi xong … lượt" của mỗi chế độ.
- Nếu còn thời gian: chạy thêm `--mode p2p --throttle-scope origin`. Lượt gửi tiếp giữa member đi với tốc độ wifi, nên p2p phải nhanh hơn hẳn 50 s.

**G4 (nếu còn thời gian, các bài của GĐ1).** Sai mã, member vào trước origin, rớt mạng giữa chừng, đi thẳng hỏng thì chuyển qua relay: xem PHASE1.md mục 3, bài 3–6.

---

## 8. Dọn dẹp

- Ctrl+C cửa sổ RELAY trên R.
- Nếu không muốn giữ luật firewall: PowerShell admin, `.\scripts\group\firewall.ps1 -Remove`.
- Xóa các file `test-*.bin` và thư mục `nhan`.

---

## 9. Phiếu kết quả (copy, điền, gửi lại)

```text
Ngày, địa điểm, tên wifi: ...
IP + subnet mask: R = ... A = ... B = ... C = ...
Có phải chuyển sang hotspot không: ...

C6 client isolation:  A→B ...  B→A ...   (hotspot nếu có: A→B ...  B→A ...)
C2 relay: TcpTestSucceeded từ A ... B ... C ...
C3 F5: lần 1 (B trước 10 s) → ...
       lần 2 (B trước 2 s)  → ... (1 hay 2 địa chỉ)
       lần 3 (A trước)      → ... (1 hay 2 địa chỉ)
C5: dòng Receiving của B: ...   resmon trên A: tốc độ lớn tới IP ...
    đối chứng --no-local: tốc độ lớn tới IP ...
C7 phần 1 (không đặt IP): số lượt treo = ... / 10
C7 phần 2 (đặt IP): số lượt đúng = ... / 6

GĐ2 G1: hoàn tất ... s; dòng chuyển tiếp giữa 2 máy (copy dòng [→]): ...
        watch-connections thấy IP: ...
GĐ2 G2: có hash_mismatch + "Cấm nguồn"? mọi máy done? ...
GĐ2 G3: seq ... s (origin gửi ... lượt) | par ... s (...) | p2p ... s (...)
G4 (nếu làm): ...

Lỗi lạ, hộp thoại firewall, antivirus...: ...
Gửi kèm: ảnh chụp màn hình origin ở G1, G2, G3 (bảng tổng kết).
```
