# Kịch bản demo `croc group` (khoảng 10 phút + hỏi đáp)

Có ba phương án, làm theo thứ tự ưu tiên:
- **(a) Chính:** mỗi bạn phát hotspot điện thoại riêng (khác mạng). Laptop chính L có 2 VM làm thành 1 cụm LAN. Dùng relay công khai.
- **(b) Dự phòng:** tất cả dùng chung một hotspot, relay chạy trên L. **Không cần Internet.**
- **(c) Cuối cùng:** chạy cả nhóm trên một mình L (`thu-1-may.ps1`), mở video buổi thử nhóm và bảng số liệu đã đo.

Số liệu so sánh 3 chế độ (tiêu chí 4 và 8) lấy từ buổi thử nhóm ([THU_NHOM.md](THU_NHOM.md)), vì không đủ thời gian đo 9 lần trên lớp. Định dạng log và lệnh `report`: xem [PHASE4.md](PHASE4.md). Cách build và gửi `croc-nvl.exe` cho cả nhóm: xem [BUILD_GUI_NHOM.md](BUILD_GUI_NHOM.md).

## 0. Thời lượng

| Phần | Thời lượng | Mục |
|---|---|---|
| Kiểm tra trước giờ demo | 5 phút (trước khi lên) | 3 |
| Giới thiệu, sơ đồ, bật Wireshark | 1 phút | 4, bước 1 |
| Vòng 1: gửi 20 MB cho 5 người | 3,5 phút (lượt qua 4G có thể lâu hơn) | 4, bước 2–6 |
| Wireshark | 1,5 phút | 4, bước 7 |
| Vòng 2: sửa 1 byte | 1,5 phút | 4, bước 8 |
| Bảng so sánh 3 chế độ | 1,5 phút | 4, bước 9 |
| Hỏi đáp | phần còn lại | |

Nếu phải chuyển sang (b): thêm khoảng 3 phút để mọi máy đổi mạng và đặt `CROC_RELAY`. Sang (c): khoảng 3 phút.

## 1. Kịch bản nào chứng minh tiêu chí nào (BRIEF mục 10)

| # | Tiêu chí | (a) Chính | (b) Dự phòng | Bằng chứng chỉ cho người xem |
|---|---|---|---|---|
| 1 | Một lệnh gửi, ≥ 3 người nhận, tất cả nhận đủ, SHA-256 khớp | **Có** (5 người nhận: 2 VM + 3 bạn) | **Có** | Bảng cuối của origin: mọi dòng `done`; mỗi member in `[✓] Đã nhận đủ …, SHA-256 khớp` |
| 2 | Có người nhận từ một người nhận khác | **Có**: VM2 nhận từ VM1 (LAN); các bạn nhận từ VM qua relay | **Có** | Cột "Nhận từ" có `#k …`, không phải `origin`; dòng `[↑] … gửi tiếp` trên máy member |
| 3 | Wireshark: dữ liệu lớn đi giữa các IP LAN, với relay chỉ có gói điều khiển | **Có, trong cụm A** (L + 2 VM). Lượt sang máy bạn đi qua relay vì khác mạng, đúng thiết kế, cần nói rõ | **Có, rõ nhất**: mọi lượt đều đi LAN | Wireshark → Statistics → Conversations (mục 7) |
| 4 | Origin upload ít hơn `seq`/`par` | Có, từ số liệu buổi thử nhóm, cộng dòng `Origin gửi xong …` của lần chạy trực tiếp (khoảng 2 lượt cho 5 người) | Như (a) | `croc group report logs\thu-nhom`: cột "Origin gửi TB" |
| 5 | Tự nhận ra các máy cùng mạng LAN | **Có, rõ nhất**: `Cụm LAN: A = origin, vm1, vm2 \| B = b1 \| C = b2 \| D = b3` và dòng `khác mạng, không cần probe` | **Một phần**: mọi máy cùng mạng nên tất cả ở cụm A (muốn có cụm B: mục 5) | Dòng `Cụm LAN (theo probe)` và các dòng `[≈]` |
| 6 | Sửa 1 byte ở máy chuyển tiếp: người nhận phát hiện và nhận lại từ nguồn khác | **Có** (vòng 2) | **Có** | `hash_mismatch`, `[⛔] Cấm nguồn`, lượt mới `(lần 2, …)` |
| 7 | Origin chỉ báo hoàn tất khi mọi người đã xong | **Có** | **Có** | `=== Hoàn tất` chỉ in sau dòng `[✓]` cuối cùng; trong log, `group_finished` đứng sau `transfer_done` cuối |
| 8 | Bảng so sánh 3 chế độ, mỗi chế độ ≥ 3 lần | Từ buổi thử nhóm | Từ buổi thử nhóm | `croc group report logs\thu-nhom`: bảng "Trung bình theo cấu hình" |

Tóm lại: (a) mạnh hơn ở tiêu chí 5 (khác mạng thật); (b) mạnh hơn ở tiêu chí 3 (mọi lượt đều đi LAN).

## 2. Chuẩn bị (xong từ hôm trước)

**Laptop chính (L)**, chạy origin, có VM1 và VM2:
- `croc-nvl.exe` và `croc-nvl-linux` build từ **cùng một commit** với bản gửi các bạn ([BUILD_GUI_NHOM.md](BUILD_GUI_NHOM.md)).
- Chạy `.\scripts\group\firewall.ps1 -ExePath .\croc-nvl.exe` bằng quyền admin. Đặt mạng hotspot H0 là **Private**.
- Tạo file demo:
  ```powershell
  .\scripts\group\make-testfile.ps1 -SizeMB 20 -Path .\demo-20MB.bin
  .\scripts\group\make-testfile.ps1 -SizeMB 10 -Path .\demo-10MB.bin
  ```
- VM1 và VM2 ở chế độ **Bridged** vào card Wi-Fi, đã có `~/croc-nvl` (bản Linux, `chmod +x`). Tắt ufw hoặc chạy `sudo ufw allow 9009:9049/tcp`.
- Đã có `logs\thu-nhom\` từ buổi thử nhóm. Chạy thử `.\croc-nvl.exe group report logs\thu-nhom` để chắc là in được bảng.
- Wireshark đã cài; biết tên card Wi-Fi.
- Video quay màn hình buổi thử nhóm, để sẵn trên L (phương án c).

**Laptop các bạn (B1, B2, B3):** đã làm đủ phần "Phía các bạn" trong [BUILD_GUI_NHOM.md](BUILD_GUI_NHOM.md): giải nén, `Unblock-File`, chạy `firewall.ps1` (admin), kiểm tra SHA-256 của exe khớp với L. Ở (a) firewall không bắt buộc, ở (b) thì bắt buộc.

## 3. Kiểm tra 5 phút trước giờ demo

Mỗi máy tự làm, xong thì báo "OK" trong nhóm chat. Hai việc đầu là **bắt buộc** (lỗi seq chậm ở lượt 2 hôm 07/12 không còn khi đã làm hai việc này, xem [PHASE4.md](PHASE4.md) mục 5).

**L và B1–B3 (PowerShell, trong thư mục có `croc-nvl.exe`):**
```powershell
# 1. Tắt VPN: Cloudflare WARP (biểu tượng ở khay hệ thống → tắt), VPN trường/công ty...
# 2. Dừng mọi tiến trình croc cũ (kể cả relay của lần tập trước)
Get-Process croc-nvl -ErrorAction SilentlyContinue | Stop-Process -Force
# 3. Dùng relay công khai (kịch bản a) và kiểm tra vào được relay: phải ra True
Remove-Item Env:CROC_RELAY -ErrorAction SilentlyContinue
(Test-NetConnection croc.schollz.com -Port 9009).TcpTestSucceeded
# 4. Mạng đang dùng phải là Private
Get-NetConnectionProfile | Format-Table Name, NetworkCategory
```

**Chỉ trên L:**
```powershell
ipconfig | Select-String "IPv4"                              # ghi IP Wi-Fi của L (dải hotspot H0)
Test-Path .\demo-20MB.bin, .\demo-10MB.bin, .\logs\thu-nhom  # phải ra 3 dòng True
if (Test-Path logs\demo) { Move-Item logs\demo "logs\demo-tap-$(Get-Date -Format HHmm)" }   # cất log của lần tập
```
- Mở Wireshark, chọn card Wi-Fi, chưa bấm Start. Gõ sẵn bộ lọc ở mục 7.
- Cắm sạc, tắt thông báo (Focus), phóng to chữ ở cửa sổ PowerShell (Ctrl + lăn chuột).

**VM1, VM2 (bash):**
```bash
pkill -f croc-nvl; unset CROC_RELAY; cd ~
ip -4 addr | grep inet                                   # phải có IP cùng dải với L
timeout 5 bash -c '</dev/tcp/croc.schollz.com/9009' && echo "relay OK"
```

Có máy nào ra `False` / không có `relay OK` / VM không có IP: xem bảng dự phòng ở mục 4. Gõ sẵn lệnh `join` trên các máy member (chỉ còn thiếu mã nhóm).

## 4. Kịch bản (a): 5 máy nhận, 4 mạng khác nhau

```
   Hotspot H0 (cụm A)                       relay công khai croc.schollz.com:9009
   ┌───────────────────────────┐               (chỉ là điểm hẹn; dữ liệu
   │ L (origin)  VM1  VM2      │                đi qua đây khi khác mạng)
   └───────────────────────────┘
   B1 trên H1 (cụm B)   B2 trên H2 (cụm C)   B3 trên H3 (cụm D)
```

Mỗi bước có một câu **"Nói"**: đang chứng minh điều gì, ở tầng mạng nào.

**Bước 1 (0:00–1:00). Giới thiệu.** Vẽ sơ đồ trên. L bấm **Start** trong Wireshark (card Wi-Fi).
- Nói: "Relay là điểm hẹn ở tầng ứng dụng. Máy nằm sau NAT không nhận được kết nối từ ngoài vào, nên mọi máy chủ động nối ra relay. Khi hai máy cùng LAN, dữ liệu đi thẳng giữa hai IP riêng, không qua relay."

**Bước 2 (1:00–1:30). Origin gửi.** **L:** `.\croc-nvl.exe group send --expect 5 --mode p2p --log-dir logs\demo .\demo-20MB.bin`
- Chỉ vào: SHA-256, mã nhóm 4 từ, khối lệnh cho PowerShell và bash, dòng `Log:`. Dán mã nhóm vào nhóm chat.
- Nói: "Một lệnh cho cả nhóm. SHA-256 là mã kiểm tra toàn vẹn ở tầng ứng dụng. Mã nhóm không gửi thẳng qua mạng: các bên dùng nó làm mật khẩu PAKE để tạo khoá mã hoá, nên relay chỉ chuyển byte đã mã hoá."

**Bước 3 (1:30–2:30). Thành viên vào.** **VM1, VM2 vào trước** (dán 2 dòng `export CROC_SECRET=…` và `./croc-nvl group join …`, thêm `--out ./nhan --name vm1` / `vm2`). Sau đó **B1, B2, B3** dán `$env:CROC_SECRET = "…"` rồi `.\croc-nvl.exe group join --out .\nhan --name b1` / `b2` / `b3`.
- Chỉ vào: các dòng `[+] Thành viên …`, và `[≈] #3 b1 có IP công cộng … khác … → khác mạng, không cần probe`. VM vào trước để đỡ tốn lượt vào room của IP hotspot H0 (mục 8).
- Nói: "Origin biết máy nào ở mạng nào nhờ địa chỉ IP nguồn mà relay nhìn thấy, ở tầng mạng. Sau NAT của hotspot, đó là IP công cộng của hotspot. Hai IP công cộng khác nhau nghĩa là hai mạng khác nhau, nên khỏi cần thử nối thẳng."

**Bước 4 (2:30–3:00). Phân cụm.** Nhóm tự bắt đầu khi đủ 5 người.
- Chỉ vào: `[≈] Probe của #2 vm2: nối thẳng được origin (…), #1 vm1 (…)` và `Cụm LAN (theo probe): A = origin, #1 vm1, #2 vm2 | B = #3 b1 | …`.
- Nói (tiêu chí 5): "Các máy chung IP công cộng thì thử mở kết nối TCP thẳng tới nhau: bắt tay 3 bước ở tầng giao vận, cổng 9040–9049, kèm HMAC để chắc là đúng máy trong nhóm. Nối được thì cùng cụm LAN. Không đoán theo dải /24."

**Bước 5 (3:00–4:30). Các lượt gửi.** Chờ, thường 1–2 phút tùy 4G.
- Chỉ vào: `[→] … (lần 1, đi thẳng LAN, …)` trong cụm A; `[→] … (lần 1, qua relay chung, vì hai máy khác mạng (khác IP công cộng))` sang máy các bạn: **đi relay ngay lần đầu, không thử LAN cho mất thời gian**. Tiêu chí 2: `#1 vm1 → #2 vm2`, `#1 vm1 → #4 b2`…
- Nói (tiêu chí 2): "Ai đã có bản đúng thì gửi tiếp. Trong cụm A, bên nhận mở TCP thẳng tới bên gửi bằng IP riêng, không qua NAT, không ra Internet. Sang máy khác mạng thì đi qua relay, vì NAT của hotspot chặn kết nối từ ngoài vào."

**Bước 6 (4:30–5:00). Bảng cuối.**
- Chỉ vào: mọi dòng `done`; `=== Hoàn tất` in sau dòng `[✓]` cuối; dòng `Origin gửi xong …` chỉ khoảng 2 lượt cho 5 người (`seq` là 5 lượt).
- Nói (tiêu chí 1, 7, 4): "Mọi người nhận đủ, SHA-256 khớp. Origin chỉ báo hoàn tất sau khi người cuối cùng báo xong qua kênh điều khiển. Origin chỉ upload khoảng 2 lượt thay vì 5; phần còn lại do các máy đã có file gửi tiếp."

**Bước 7 (5:00–6:30). Wireshark.** Bấm **Stop**, lọc và xem Conversations như mục 7.
- Chỉ vào: L ↔ VM1 và VM1 ↔ VM2 hàng chục MB; L ↔ relay của lượt LAN chỉ vài KB. Lượt sang B1–B3 có dữ liệu qua relay vì khác mạng. Nói trước con số bị gấp đôi (mục 7).
- Nói (tiêu chí 3): "Ở tầng mạng, Wireshark đếm byte theo từng cặp IP. Cặp L ↔ VM1 và VM1 ↔ VM2 mang hàng chục MB, còn cặp L ↔ relay của các lượt LAN chỉ vài KB. Vậy relay chỉ chuyển gói điều khiển."

**Bước 8 (6:30–8:00). Vòng 2: sửa 1 byte** (chỉ cụm A). **L:** `.\croc-nvl.exe group send --expect 2 --mode p2p --log-dir logs\demo .\demo-10MB.bin`. **VM1 vào trước:** `./croc-nvl group join --out ./nhan2 --name vm1 --corrupt-forward`; đợi VM1 in `Đã vào nhóm` rồi **VM2:** `./croc-nvl group join --out ./nhan2 --name vm2`.
- Chỉ vào: VM1 in `[DEMO] … SỬA 1 BYTE`; origin in `hỏng (hash_mismatch …)`, `[⛔] Cấm nguồn #1 vm1`, `origin → #2 vm2 (lần 2, …)`. Bảng cuối: `done (bị cấm gửi)`.
- Nói (tiêu chí 6): "Checksum của TCP chỉ bắt lỗi trên đường truyền, không bắt được máy chuyển tiếp cố ý sửa dữ liệu. SHA-256 ở tầng ứng dụng bắt được: origin cấm nguồn đó và giao lại lượt cho nguồn khác."

> `--corrupt-forward` là cờ ẩn, **chỉ dùng cho demo**.

**Bước 9 (8:00–9:30). Bảng so sánh.** `.\croc-nvl.exe group report logs\thu-nhom`, rồi `.\croc-nvl.exe group report logs\demo`.
- Chỉ vào: bảng "Trung bình theo cấu hình": seq / par / p2p, mỗi chế độ 3 lần, cột "Tổng TB" và "Origin gửi TB". Bảng của `logs\demo`: hai lần chạy vừa rồi, cột "Cùng / khác cụm".
- Nói (tiêu chí 8, 4): "Số liệu đo ở buổi thử nhóm: cùng file, cùng giới hạn 1 MiB/s cho mỗi máy, mỗi chế độ 3 lần. p2p nhanh hơn vì sau mỗi vòng số máy cùng upload tăng lên, còn seq và par chỉ dùng đường upload của origin."

### Dự phòng cho (a)

| Sự cố | Dấu hiệu | Làm gì | Mất |
|---|---|---|---|
| Relay công khai không vào được | Kiểm tra 5 phút ra `False`; origin in `[!] Lỗi khi chờ thành viên trên relay croc.schollz.com:9009 …`; member đứng mãi ở bước vào nhóm | Chuyển sang **(b)** (mục 5). (b) không cần Internet | 3 phút |
| VM không nhận IP từ hotspot | `ip -4 addr` không có IP cùng dải với L. Một số hotspot từ chối máy ảo Bridged, hoặc đã đủ số thiết bị tối đa | Tắt VM, Settings → Network Adapter → **NAT**, bật lại, `ip -4 addr` thấy `192.168.x.x` của VMnet8. Cụm A vẫn đúng nhờ probe (VM nối ra được L; hai VM cùng dải NAT nối được nhau). Bắt gói trên card **VMnet8** thay vì Wi-Fi | 2 phút |
| Hotspot H0 chặn kết nối thẳng (client isolation) | Trong cụm A có `[≈] Probe của #1 vm1: KHÔNG nối được origin (hết thời gian)`; VM tách khỏi cụm A; lượt L → VM đi relay | Kết quả vẫn đúng, chỉ chậm hơn. Muốn Wireshark thấy LAN: chuyển 2 VM sang **NAT** như dòng trên rồi chạy lại vòng 1 (gói giữa L và VM khi đó không đi qua hotspot) | 2 phút |
| Relay giới hạn số lần vào room (F7) | `relay đang giới hạn số lần vào room (mặc định 30 lần/phút cho mỗi IP)` | **Không làm gì**: chương trình tự chờ 15 s rồi thử lại. Giải thích luôn: đây là cơ chế chống lạm dụng của relay (mục 8) | 15 s |
| Một bạn không vào được (sai mã, mất 4G) | Origin đứng ở "Đang chờ thành viên" quá 1 phút | Nhấn **Enter** trên origin để bắt đầu với những người đã vào. Hoặc Ctrl+C rồi chạy lại với `--expect` bằng số người có mặt (mã nhóm mới) | 1 phút |
| Lượt sang máy bạn rất chậm (4G yếu) | Có `[→]` nhưng lâu không thấy `[✓]` | Trong lúc chờ, làm bước 7 (Wireshark) trước, vì cụm A thường xong sớm | 0 |
| Một lần chạy hỏng giữa chừng | Ai đó Ctrl+C nhầm, máy treo | Ctrl+C mọi máy, chạy lại bước 2 với mã nhóm mới. Lần hỏng vẫn có trong log, `report` không tính vào trung bình | 1 phút |
| Mọi thứ hỏng | | Phương án **(c)** (mục 6) | 3 phút |

## 5. Kịch bản (b): cùng một hotspot, relay trên L

Mọi máy vào **cùng một hotspot** (hoặc Wi-Fi không chặn client). Laptop các bạn **phải** chạy `firewall.ps1` và để mạng **Private**. Hotspot phải nhận được 6 thiết bị (L, 2 VM, 3 bạn); nếu không đủ, cho 2 VM dùng NAT để bớt 2 thiết bị.

```powershell
# L, cửa sổ 1 (để chạy suốt buổi):
.\croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60
# L, cửa sổ 2, và mọi máy Windows khác (thay <IP L>):
$env:CROC_RELAY = "<IP L>:9009"
(Test-NetConnection <IP L> -Port 9009).TcpTestSucceeded      # trên máy các bạn: phải ra True
```
```bash
# VM1, VM2:
export CROC_RELAY="<IP L>:9009"
timeout 5 bash -c '</dev/tcp/<IP L>/9009' && echo "relay OK"
```

Sau đó làm y như (a) từ bước 1, các lệnh giữ nguyên. Khác biệt:
- Bước 3: không có dòng `khác mạng, không cần probe`, vì relay trong LAN thấy IP riêng nên mọi cặp đều probe.
- Bước 4: `Cụm LAN: A = origin, vm1, vm2, b1, b2, b3`. Tất cả cùng cụm, nên tiêu chí 5 chỉ đạt một phần. Nói: "Mọi máy nối thẳng được nhau qua TCP ở tầng giao vận, nên chung một cụm."
- Bước 5 và 7: mọi lượt đi `lan`, Wireshark rõ nhất (tiêu chí 3). Nói: "Mọi luồng lớn đều giữa các IP LAN; luồng tới cổng 9009–9013 của L, tức relay, chỉ vài KB mỗi máy."
- (Tùy chọn, chỉ làm nếu đã tập) muốn có cụm B cho tiêu chí 5: trên VM2 chạy 3 lệnh `iptables` ở bài 5b của [PHIEU_THU_BC.md](PHIEU_THU_BC.md) trước vòng 1, gỡ ngay sau vòng 1.

### Dự phòng cho (b)

| Sự cố | Dấu hiệu | Làm gì |
|---|---|---|
| Relay công khai không vào được | | Không ảnh hưởng: (b) chỉ dùng relay trên L |
| Hotspot chặn kết nối thẳng (client isolation) | Trên máy các bạn, `Test-NetConnection <IP L> -Port 9009` ra `False` dù L đã chạy relay và `firewall.ps1`; member không vào được nhóm | Đổi sang hotspot của một điện thoại khác (điện thoại Android thường không chặn). Vẫn chặn thì quay lại (a) nếu relay công khai vào được; nếu không, sang (c) |
| Chỉ một máy bạn không nối được | Máy đó thành cụm riêng hoặc không vào được relay trên L | Chạy `firewall.ps1` (admin) trên máy đó, đặt mạng Private, chạy lại vòng sau. Gấp thì nhấn Enter trên origin để bắt đầu không có máy đó |
| VM không nhận IP | `ip -4 addr` không có IP cùng dải với L | Chuyển VM sang **NAT** như ở (a). VM vẫn tới được relay trên L qua `<IP L>:9009` |
| Mọi thứ hỏng | | Phương án **(c)** |

## 6. Phương án (c): một máy, video và số liệu đã đo

Chỉ cần L, không cần máy khác hay Internet. Script chạy relay, origin và 3 member thành các tiến trình riêng trên L, xong thì in màn hình origin, SHA-256 từng file nhận được và bảng `report`:
```powershell
Get-Process croc-nvl -ErrorAction SilentlyContinue | Stop-Process -Force
.\scripts\group\thu-1-may.ps1 -Members 3 -SizeMB 20             # tiêu chí 1, 2, 7 (khoảng 1 phút)
.\scripts\group\thu-1-may.ps1 -Members 3 -SizeMB 10 -Corrupt    # tiêu chí 6
.\croc-nvl.exe group report logs\thu-nhom                       # tiêu chí 4, 8
```
Sau đó mở video buổi thử nhóm cho tiêu chí 3 và 5 (Wireshark, máy khác mạng thật). Nói: "Trên một máy mọi tiến trình cùng IP, nên tất cả ở cụm A; phần khác mạng và Wireshark xem trong video đã quay ở buổi thử nhóm."

## 7. Wireshark

**Bắt gói** trên card Wi-Fi của L (VM dùng NAT thì trên card VMnet8). Các bộ lọc hiển thị (display filter):

| Muốn xem | Bộ lọc |
|---|---|
| Toàn bộ croc group (relay, local relay, probe) | `tcp.port in {9009..9049}` |
| Chỉ probe (vài kết nối rất nhỏ lúc vào nhóm) | `tcp.port in {9040..9049}` |
| Với relay công khai | `ip.addr == <IP relay>`. Lấy IP bằng `Resolve-DnsName croc.schollz.com -Type A` |
| Với relay trên L (kịch bản b) | `ip.addr == <IP L> and tcp.port in {9009..9013}` |
| Dữ liệu trong LAN (thay dải hotspot) | `ip.src == 192.168.43.0/24 and ip.dst == 192.168.43.0/24 and tcp.port in {9009..9039}` |

**Cách chỉ cho người xem:** *Statistics → Conversations → IPv4* (hoặc *TCP*), tick **Limit to display filter**, sắp xếp theo cột **Bytes**:
- Dòng trên cùng: L ↔ VM1, VM1 ↔ VM2, khoảng file 20 MB mỗi lượt (xem lưu ý đếm gấp đôi bên dưới).
- Dòng L ↔ relay **của lượt LAN**: chỉ vài KB (kênh điều khiển, cổng 9009).
- Ở (a), các lượt sang máy bạn (khác mạng) có dữ liệu qua relay. Đây là đường dự phòng đúng thiết kế, cần nói rõ.

**Lưu ý đếm gấp đôi với VM Bridged:** khi bắt gói trên **Windows** (card Wi-Fi), gói đi giữa Windows và VM Bridged, hoặc giữa hai VM, đi qua cùng một card, nên Wireshark thấy **2 lần**. Kết quả là file 100 MB hiện khoảng 220 MB (đã gặp ở buổi thử G1 ngày 07/12, báo cáo thử G1–G3 của nhóm). Khi demo:
- nói trước "con số gấp đôi vì VM chạy trên chính máy này";
- hoặc chỉ dùng để so sánh tương đối (LAN hàng chục MB so với relay vài KB);
- muốn số chính xác thì bắt trong VM: `sudo tcpdump -i ens33 -w vm2.pcap 'tcp portrange 9009-9049'`, Ctrl+C khi xong, chép `vm2.pcap` về mở bằng Wireshark.

Các gói giữa L và máy các bạn (khác mạng) **không** bị đếm gấp đôi.

## 8. Ghi chú về giới hạn của relay công khai (kịch bản a)

Relay tính số lần vào room cho **mỗi IP công cộng** trong 60 s gần nhất: tối đa 30 lần (đọc code, [PHASE3.md](PHASE3.md) mục 3). Ở (a), L, VM1 và VM2 dùng chung IP của hotspot H0:
- origin mở 7 room chờ, rồi thêm 1 room mỗi khi có người vào: khoảng 12 lần;
- VM1, VM2 vào trước: 1 + 2 = 3 lần;
- 2 lượt LAN trong cụm A: 2 lần;
- khoảng 3 lượt từ cụm A sang máy các bạn qua relay: 3 × 5 = 15 lần.

Tổng khoảng 32 lần, nhưng trải ra 1–2 phút (mọi người gõ lệnh vào nhóm mất thời gian). Vì cửa sổ là 60 s, thường không chạm giới hạn; nếu chạm thì chương trình tự chờ 15 s. Giữa vòng 1 và vòng 2 có phần Wireshark (khoảng 1,5 phút), nên lúc vòng 2 bắt đầu thì lượt đã được làm mới.
