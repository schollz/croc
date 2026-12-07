# Kịch bản demo `croc group` (khoảng 10 phút)

Có hai kịch bản:
- **(a) Chính:** mỗi bạn phát hotspot điện thoại riêng (khác mạng). Laptop chính có 2 VM làm thành 1 cụm LAN. Dùng relay công khai.
- **(b) Dự phòng:** tất cả dùng chung một mạng, relay chạy trên laptop chính.

Số liệu so sánh 3 chế độ (tiêu chí 4 và 8) lấy từ buổi thử nhóm ([THU_NHOM.md](THU_NHOM.md)), vì không đủ thời gian đo 9 lần trên lớp. Định dạng log và lệnh `report` xem [PHASE4.md](PHASE4.md).

## 1. Kịch bản nào chứng minh tiêu chí nào (BRIEF mục 10)

| # | Tiêu chí | (a) Chính | (b) Dự phòng | Bằng chứng chỉ cho người xem |
|---|---|---|---|---|
| 1 | Một lệnh gửi, ≥ 3 người nhận, tất cả nhận đủ, SHA-256 khớp | **Có** (5 người nhận: 2 VM + 3 bạn) | **Có** | Bảng cuối của origin: mọi dòng `done`; mỗi member in `[✓] Đã nhận đủ …, SHA-256 khớp` |
| 2 | Có người nhận từ một người nhận khác | **Có**: VM2 nhận từ VM1 (LAN); các bạn nhận từ VM qua relay | **Có** | Cột "Nhận từ" có `#k …`, không phải `origin`; dòng `[↑] … gửi tiếp` trên máy member |
| 3 | Wireshark: dữ liệu lớn đi giữa các IP LAN, với relay chỉ có gói điều khiển | **Có, trong cụm A** (laptop + 2 VM). Lượt sang máy bạn đi qua relay vì khác mạng, đúng thiết kế, cần nói rõ | **Có, rõ nhất**: mọi lượt đều đi LAN | Wireshark → Statistics → Conversations (mục 4) |
| 4 | Origin upload ít hơn `seq`/`par` | Có, từ số liệu buổi thử nhóm, cộng dòng `Origin gửi xong …` của lần chạy trực tiếp (khoảng 2 lượt cho 5 người) | Như (a) | `croc group report logs\thu-nhom`: cột "Origin gửi TB" |
| 5 | Tự nhận ra các máy cùng mạng LAN | **Có, rõ nhất**: `Cụm LAN: A = origin, vm1, vm2 \| B = b1 \| C = b2 \| D = b3` và dòng `khác mạng, không cần probe` | **Một phần**: mọi máy cùng mạng nên tất cả ở cụm A. Muốn có cụm B thì làm thêm bước 5b trong [PHIEU_THU_BC.md](PHIEU_THU_BC.md) (chặn TCP trên VM2) | Dòng `Cụm LAN (theo probe)` và các dòng `[≈]` |
| 6 | Sửa 1 byte ở máy chuyển tiếp: người nhận phát hiện và nhận lại từ nguồn khác | **Có** (vòng 2) | **Có** | `hash_mismatch`, `[⛔] Cấm nguồn`, lượt mới `(lần 2, …)` |
| 7 | Origin chỉ báo hoàn tất khi mọi người đã xong | **Có** | **Có** | `=== Hoàn tất` chỉ in sau dòng `[✓]` cuối cùng; trong log, `group_finished` đứng sau `transfer_done` cuối |
| 8 | Bảng so sánh 3 chế độ, mỗi chế độ ≥ 3 lần | Từ buổi thử nhóm | Từ buổi thử nhóm | `croc group report logs\thu-nhom`: bảng "Trung bình theo cấu hình" |

Tóm lại: (a) mạnh hơn ở tiêu chí 5 (khác mạng thật); (b) mạnh hơn ở tiêu chí 3 (mọi lượt đều đi LAN).

## 2. Chuẩn bị (xong từ hôm trước)

**Laptop chính (L)**, chạy origin, có VM1 và VM2:
- `croc-nvl.exe` build từ nhánh `nvl-group`. Chạy `.\scripts\group\firewall.ps1 -ExePath .\croc-nvl.exe` bằng quyền admin, đặt mạng hotspot là **Private**.
- Tạo file demo:
  ```powershell
  .\scripts\group\make-testfile.ps1 -SizeMB 20 -Path .\demo-20MB.bin
  .\scripts\group\make-testfile.ps1 -SizeMB 10 -Path .\demo-10MB.bin
  ```
- VM1 và VM2 ở chế độ **Bridged** vào card Wi-Fi, đã có `~/croc-nvl` (bản Linux, `chmod +x`). Tắt ufw hoặc chạy `sudo ufw allow 9009:9049/tcp`.
- Đã có `logs\thu-nhom\` từ buổi thử nhóm. Chạy thử `.\croc-nvl.exe group report logs\thu-nhom` để chắc là in được bảng.
- Wireshark đã cài; biết tên card Wi-Fi.
- Video quay màn hình buổi thử nhóm (để dự phòng cuối cùng, mục 5).

**Laptop các bạn (B1, B2, B3):** có `croc-nvl.exe`. File tải qua mạng thì chạy `Unblock-File .\croc-nvl.exe` một lần để SmartScreen không chặn. Nên chạy `firewall.ps1` (admin): ở (a) không bắt buộc, ở (b) thì bắt buộc.

**Trước giờ demo 10 phút:**
- Mỗi máy kết nối hotspot của mình. VM1/VM2 nhận IP cùng dải với L (`ip -4 addr`).
- Trên mọi máy Windows: `Remove-Item Env:CROC_RELAY -ErrorAction SilentlyContinue`. Trên VM: `unset CROC_RELAY`. Ở (a), cả nhóm dùng relay công khai mặc định.
- Gõ sẵn lệnh `join` trên các máy member (chỉ còn thiếu mã nhóm).

## 3. Kịch bản (a): 5 máy nhận, 4 mạng khác nhau

```
   Hotspot H0 (cụm A)                       relay công khai croc.schollz.com:9009
   ┌───────────────────────────┐               (chỉ là điểm hẹn; dữ liệu
   │ L (origin)  VM1  VM2      │                đi qua đây khi khác mạng)
   └───────────────────────────┘
   B1 trên H1 (cụm B)   B2 trên H2 (cụm C)   B3 trên H3 (cụm D)
```

| Phút | Làm gì | Chỉ vào đâu, nói gì |
|---|---|---|
| 0:00 | Vẽ sơ đồ trên. L bấm **Start** trong Wireshark (card Wi-Fi) | "Relay chỉ là điểm hẹn. Ai có file đúng thì gửi tiếp." |
| 0:30 | **L:** `.\croc-nvl.exe group send --expect 5 --mode p2p --log-dir logs\demo .\demo-20MB.bin` | Phần đầu: SHA-256, mã nhóm 4 từ, lệnh cho PowerShell và bash, dòng `Log:` |
| 1:00 | **VM1, VM2 vào trước** (bash, dán 2 dòng `export CROC_SECRET=…` và `./croc-nvl group join …`, kèm `--out ./nhan --name vm1` / `vm2`). Sau đó **B1, B2, B3** dán `$env:CROC_SECRET = "…"` rồi `.\croc-nvl.exe group join --out .\nhan --name b1` / `b2` / `b3` | Các dòng `[+] Thành viên …`. VM vào trước để đỡ tốn lượt vào room của IP hotspot H0 (mục 6) |
| 2:00 | Nhóm tự bắt đầu khi đủ 5 người | **Tiêu chí 5:** dòng `[≈] #3 b1 có IP công cộng … khác … → khác mạng, không cần probe`; các dòng `[≈] Probe của #2 vm2: nối thẳng được origin (…), #1 vm1 (…)`; dòng `Cụm LAN (theo probe): A = origin, #1 vm1, #2 vm2 \| B = #3 b1 \| …` |
| 2:30 | Chờ các lượt chạy (khoảng 1–2 phút tùy 4G) | `[→] … (lần 1, đi thẳng LAN, …)` trong cụm A; `[→] … (lần 1, qua relay chung, vì hai máy khác mạng (khác IP công cộng))` sang máy các bạn: **đi relay ngay lần đầu, không thử LAN cho mất thời gian**. **Tiêu chí 2:** `#1 vm1 → #2 vm2`, `#1 vm1 → #4 b2`… |
| 4:00 | Bảng cuối | **Tiêu chí 1, 7:** mọi dòng `done`; `=== Hoàn tất` in sau dòng `[✓]` cuối. **Tiêu chí 4 (trực tiếp):** `Origin gửi xong …` chỉ khoảng 2 lượt cho 5 người, so với 5 lượt nếu dùng `seq` |
| 4:30 | Wireshark: **Stop**, rồi lọc như mục 4 | **Tiêu chí 3:** L↔VM1 và VM1↔VM2 hàng chục MB; L↔relay của lượt LAN chỉ vài KB. Lượt sang B1–B3 có dữ liệu qua relay vì khác mạng |
| 6:00 | **Vòng 2, sửa 1 byte** (chỉ cụm A). **L:** `.\croc-nvl.exe group send --expect 2 --mode p2p --log-dir logs\demo .\demo-10MB.bin`. **VM1 vào trước:** `./croc-nvl group join --out ./nhan2 --name vm1 --corrupt-forward`; đợi VM1 in `Đã vào nhóm` rồi **VM2:** `./croc-nvl group join --out ./nhan2 --name vm2` | **Tiêu chí 6:** VM1 in `[DEMO] … SỬA 1 BYTE`; origin in `hỏng (hash_mismatch …)`, `[⛔] Cấm nguồn #1 vm1`, `origin → #2 vm2 (lần 2, …)`. Bảng cuối: `done (bị cấm gửi)` |
| 7:30 | `.\croc-nvl.exe group report logs\thu-nhom` | **Tiêu chí 8, 4:** bảng "Trung bình theo cấu hình": seq / par / p2p, mỗi chế độ 3 lần; cột "Tổng TB" và "Origin gửi TB" |
| 8:30 | `.\croc-nvl.exe group report logs\demo` | Hai lần chạy vừa rồi; cột "Cùng / khác cụm" |
| 9:00 | Hỏi đáp | |

> `--corrupt-forward` là cờ ẩn, **chỉ dùng cho demo**.

## 4. Wireshark

**Bắt gói** trên card Wi-Fi của L. Các bộ lọc hiển thị (display filter):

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

## 5. Phương án dự phòng

| Sự cố | Dấu hiệu | Làm gì |
|---|---|---|
| Relay công khai không vào được hoặc rất chậm | `[!] Lỗi khi chờ thành viên trên relay croc.schollz.com:9009 …`, member không vào được | Chuyển sang **(b)** |
| Relay công khai giới hạn số lần vào room (F7) | `relay đang giới hạn số lần vào room (mặc định 30 lần/phút cho mỗi IP)` | **Không làm gì**: chương trình tự chờ 15 s rồi thử lại. Có thể giải thích luôn: đây là cơ chế chống lạm dụng của relay |
| VM Bridged không lấy được IP từ hotspot | `ip -4 addr` không có IP cùng dải với L | Chuyển VM sang **NAT**. Cụm A vẫn đúng nhờ probe (VM nối ra được L; hai VM cùng dải NAT nối được nhau). Lúc đó bắt gói trên card **VMnet8** thay vì Wi-Fi |
| Wi-Fi trường chặn máy nối thẳng với nhau (client isolation) | (b) chạy trên Wi-Fi trường: probe báo `KHÔNG nối được … (hết thời gian)`, mọi lượt đi relay | Kịch bản (a) không dùng Wi-Fi trường. Với (b), dùng **hotspot điện thoại** của một bạn thay Wi-Fi trường |
| Một máy bạn bị firewall chặn (ở b) | Máy đó thành cụm riêng, lượt tới nó đi relay | Vẫn chạy đúng. Chạy `firewall.ps1` (admin) trên máy đó rồi chạy lại vòng sau |
| Thiếu người (chỉ có 2 bạn) | | Đặt `--expect` bằng số member thật (ví dụ 4) |
| Mọi thứ hỏng | | Mở video buổi thử nhóm và chạy `group report logs\thu-nhom` (chỉ đọc file, không cần mạng) |

### Kịch bản (b): cùng một mạng, relay trên L

Mọi máy vào **cùng một hotspot** (hoặc Wi-Fi không chặn client). Laptop các bạn **phải** chạy `firewall.ps1` và để mạng **Private**.

```powershell
# L, cửa sổ 1 (để chạy suốt buổi):
.\croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60
# L, cửa sổ 2, và mọi máy Windows khác (thay <IP L>):
$env:CROC_RELAY = "<IP L>:9009"
```
```bash
# VM1, VM2:
export CROC_RELAY="<IP L>:9009"
```

Sau đó làm y như (a), các lệnh giữ nguyên. Khác biệt:
- `Cụm LAN: A = origin, vm1, vm2, b1, b2, b3`: tất cả cùng cụm (tiêu chí 5 chỉ đạt một phần).
- Mọi lượt đi `lan`, nên Wireshark rõ nhất (tiêu chí 3): mọi dòng lớn là giữa các IP LAN; dòng với `<IP L>:9009–9013` (relay) chỉ vài KB mỗi máy.
- Muốn có cụm B cho tiêu chí 5: trên VM2 chạy 2 lệnh `iptables` ở bài 5b của [PHIEU_THU_BC.md](PHIEU_THU_BC.md) trước vòng 1. Nhớ gỡ sau khi xong.

## 6. Ghi chú về giới hạn của relay công khai (kịch bản a)

Relay tính số lần vào room cho **mỗi IP công cộng** trong 60 s gần nhất: tối đa 30 lần (đọc code, [PHASE3.md](PHASE3.md) mục 3). Ở (a), L, VM1 và VM2 dùng chung IP của hotspot H0:
- origin mở 7 room chờ, rồi thêm 1 room mỗi khi có người vào: khoảng 12 lần;
- VM1, VM2 vào trước: 1 + 2 = 3 lần;
- 2 lượt LAN trong cụm A: 2 lần;
- khoảng 3 lượt từ cụm A sang máy các bạn qua relay: 3 × 5 = 15 lần.

Tổng khoảng 32 lần, nhưng trải ra 1–2 phút (mọi người gõ lệnh vào nhóm mất thời gian). Vì cửa sổ là 60 s, thường không chạm giới hạn; nếu chạm thì chương trình tự chờ 15 s. Giữa vòng 1 và vòng 2 có phần Wireshark (khoảng 1,5 phút), nên lúc vòng 2 bắt đầu thì lượt đã được làm mới.
