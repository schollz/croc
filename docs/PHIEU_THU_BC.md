# Phiếu thử bước B + C trên Windows + 2 VM (khoảng 25 phút)

Đã chạy ngày 08/12: mọi bài đạt, kết luận ở [PHASE4.md](PHASE4.md) mục 5. Bài 5b đã sửa luật `iptables` sau lần chạy đó.

Một buổi, chạy lần lượt từ trên xuống. Mỗi bài ghi rõ **lệnh** và **kết quả mong đợi**; điền kết quả vào phiếu ở cuối.

**Máy:**
- **W**: laptop Windows. Chạy relay và origin; ở bài 4 thêm một member.
- **VM1**, **VM2**: máy ảo Linux, card mạng **Bridged**. Riêng bài 5, VM2 chuyển sang NAT.

Thay `192.168.1.47` bằng IP Wi-Fi của W (xem bằng `ipconfig`). Tên member dùng trong phiếu: `may-vm1`, `may-vm2`, `may-w`.

---

## 0. Chuẩn bị (6 phút)

**W, PowerShell trong thư mục repo:** build cả 2 bản và tạo file thử.
```powershell
Get-Process croc-nvl -ErrorAction SilentlyContinue | Stop-Process   # dọn tiến trình cũ
go build -o croc-nvl.exe .
$env:GOOS = "linux"; $env:GOARCH = "amd64"; go build -o croc-nvl-linux .; Remove-Item Env:GOOS, Env:GOARCH
.\scripts\group\make-testfile.ps1 -SizeMB 10      # có sẵn test-50MB.bin thì không cần tạo lại
```

**W, PowerShell "Run as administrator":** chạy lại vì rule đã đổi sang dải cổng 9009–9039 (relay) và 9040–9049 (probe, từ bản sau commit f53d5b90).
```powershell
.\scripts\group\firewall.ps1 -ExePath .\croc-nvl.exe
```
Mạng Wi-Fi phải là **Private**. Bảng cuối của script ghi `NetworkCategory`.

**Chép `croc-nvl-linux` sang 2 VM với tên `croc-nvl`**, theo cách đã làm lần trước (thư mục chia sẻ hoặc `scp`). Ví dụ với `scp`:
```powershell
scp .\croc-nvl-linux <user>@<IP VM1>:~/croc-nvl
```

**Trên mỗi VM (bash):**
```bash
pkill -f croc-nvl; chmod +x ~/croc-nvl; cd ~
sudo ufw status            # nếu "active": sudo ufw disable (bật lại sau buổi thử)
export CROC_RELAY="192.168.1.47:9009"
ip -4 addr | grep inet     # ghi lại IP Bridged (192.168.1.x)
```

**W, cửa sổ RELAY** (để chạy suốt buổi):
```powershell
.\croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60
```

**W, cửa sổ ORIGIN:**
```powershell
$env:CROC_RELAY = "192.168.1.47:9009"
```

> Mỗi lần origin chạy `group send` là một **mã nhóm mới**. Trên VM, dán dòng `export CROC_SECRET="…"` mà origin in ra (khối "Linux/macOS"), rồi chạy lệnh `join` của bài đó. Member tự thoát khi nhóm xong.

---

## Bài 1. `seq` 50 MiB, 2M: chạy lại lỗi 3.1 (2 phút)

**ORIGIN:**
```powershell
.\croc-nvl.exe group send --expect 2 --mode seq --throttleUpload 2M .\test-50MB.bin
```
**VM1:** `./croc-nvl group join --out ./nhan --name may-vm1`. **VM2:** tương tự, `--name may-vm2`.

**Mong đợi:**
- Origin in `Giới hạn gửi: 2M/s cho origin, dùng chung cho mọi lượt origin gửi (chế độ seq: chỉ origin gửi).`
- Có dòng `Cụm LAN (theo probe): A = origin, #1 may-vm1, #2 may-vm2`.
- Hai dòng `[✓]` đều khoảng **24–26 s, 2.0 MiB/s**. Tổng khoảng **50 s**; lần thử trước đây là 100 s.

**Nếu lượt 2 vẫn chậm,** chép nguyên dòng `[✓]` của lượt 2:
- Có đoạn `chờ … s mới có byte đầu tiên, khi đang truyền 2.0 MiB/s`: máy **đứng chờ lúc kết nối**, không phải lỗi bộ giới hạn.
- Không có đoạn đó: chậm thật trong lúc truyền. Chạy lại, và trong lúc lượt 2 đang chạy thì chạy lệnh sau trên W rồi chép kết quả:
  ```powershell
  Get-NetTCPConnection -State Established -OwningProcess (Get-Process croc-nvl).Id -ErrorAction SilentlyContinue | Group-Object RemoteAddress | Format-Table Name, Count
  ```

## Bài 2. `--throttle-scope origin` và lệnh bash (bước B, 1,5 phút)

**ORIGIN:**
```powershell
.\croc-nvl.exe group send --expect 2 --mode p2p --throttleUpload 2M --throttle-scope origin .\test-50MB.bin
```
**VM1 vào trước** (`--name may-vm1`), đợi VM1 in `Đã vào nhóm` rồi VM2 mới vào (`--name may-vm2`). Lần này dán **nguyên khối bash** origin in ra, kể cả dòng `./croc-nvl group join`, rồi thêm `--out ./nhan --name …` vào cuối.

**Mong đợi:**
- Phần đầu của origin có dòng `Giới hạn gửi: 2M/s CHỈ cho origin (--throttle-scope origin); thành viên gửi tiếp không bị giới hạn.`, và khối `Trên máy thành viên dùng Linux/macOS…` với 3 dòng `export CROC_RELAY=…`, `export CROC_SECRET=…`, `./croc-nvl group join`.
- Mỗi VM in `IP card mạng thật: 192.168.1.x; cổng probe …`. Không có IP `172.17.x` của docker hay `192.168.122.x` của virbr.
- `#1 may-vm1 nhận xong từ origin`: khoảng 25 s, 2.0 MiB/s.
- `#2 may-vm2 nhận xong từ #1 may-vm1`: **nhanh hơn hẳn 2 MiB/s** (tốc độ LAN giữa 2 VM), đường `lan`.
- Tổng **dưới 50 s rõ rệt**, khoảng 30–35 s. G3 p2p trước đây là 49,3 s.

## Bài 3. Trùng tên + bảng lượt hỏng (bước B, 1 phút)

**ORIGIN:** `.\croc-nvl.exe group send --expect 2 --mode p2p .\test-10MB.bin`

**VM1 vào trước:** `./croc-nvl group join --out ./nhan --name may-vm --corrupt-forward`. Đợi VM1 in `Đã vào nhóm`, rồi **VM2:** `./croc-nvl group join --out ./nhan --name may-vm`.

**Mong đợi:**
- Origin in `[!] Tên "may-vm" trùng với thành viên #1, nên trong nhóm gọi máy mới là "may-vm-2".` VM2 in `[!] Tên "may-vm" đã có máy khác trong nhóm dùng; origin gọi máy này là "may-vm-2".`
- Lượt `#1 may-vm → #2 may-vm-2` hỏng (`hash_mismatch`), sau đó `[⛔] Cấm nguồn #1 may-vm`, rồi `origin → #2 may-vm-2 (lần 2, …)`.
- Bảng cuối: dòng may-vm có `done (bị cấm gửi)` và **Gửi tiếp hỏng = 1**; dòng may-vm-2 có **Số lần thử = 2**, Nhận từ = origin. Dòng tổng ghi `Thành viên gửi tiếp xong 0 lượt (0.0 MiB), hỏng 1 lượt.`

## Bài 4. Member trên Windows: lọc card ảo, IP không lấy nhầm VPN (bước C, 2 phút)

Mở thêm một **cửa sổ MEMBER-W** trên W. Cố ý đặt relay là `127.0.0.1` để thử lỗi chọn IP đã sửa:
```powershell
$env:CROC_RELAY = "127.0.0.1:9009"
```
**ORIGIN:** `.\croc-nvl.exe group send --expect 3 --mode p2p .\test-10MB.bin`

**MEMBER-W:** dán dòng `$env:CROC_SECRET = "…"` origin in ra, rồi `.\croc-nvl.exe group join --out .\nhan-w --name may-w`. **VM1**, **VM2:** join như bài 1.

**Mong đợi:**
- MEMBER-W in `IP card mạng thật: 192.168.1.47; …`: **chỉ** IP Wi-Fi, không có `172.24.0.1` (WSL), `192.168.222.1` (VMnet8), `10.10.10.1` (VMnet1), `172.16.0.2` (WARP).
- Dòng `[+] Thành viên #… may-w (192.168.1.47)` ở origin hiện IP Wi-Fi, không phải `127.0.0.1` hay `172.16.0.2`.
- Có các dòng `[≈] Probe của …` với RTT vài ms, và `Cụm LAN (theo probe): A = origin, …, …, …`. Cả 3 member ở cụm A.
- Mọi lượt đi `lan`, đều thành công ở lần 1.
- **Nếu máy có Cloudflare WARP:** bật WARP rồi chạy lại bài này. Hai dòng IP ở trên vẫn phải là `192.168.1.47`. Xong thì tắt WARP.

## Bài 5. Probe thay cho cách đoán theo dải /24 (bước C, 6 phút)

GĐ2 đoán "cùng mạng" khi 2 máy có IP cùng dải /24. Bài này thử cả hai trường hợp đoán sai:
- **5a:** khác dải nhưng vẫn nối thẳng được.
- **5b:** cùng dải nhưng không nối thẳng được.

### 5a. VM2 ở NAT: khác dải /24 nhưng vẫn đi thẳng

**Chuyển VM2 sang NAT:**
1. Trong VMware: *VM → Settings → Network Adapter → NAT* → OK.
2. Trong VM2, tắt rồi bật lại mạng (hoặc chạy `sudo dhclient -r; sudo dhclient`).
3. Chạy `ip -4 addr | grep inet` và ghi lại IP mới, dạng `192.168.222.x`.

Lúc này VM2 vẫn nối ra được W và VM1, đi qua NAT của VMware. Chiều ngược lại thì không: VM1 không nối vào được VM2.

**ORIGIN:** `.\croc-nvl.exe group send --expect 2 --mode p2p .\test-10MB.bin`

**VM1 join trước** (`--name may-vm1`). Đợi VM1 in `Đã vào nhóm` rồi **VM2** mới join (`--name may-vm2`).

**Mong đợi ở 5a:**
- `[≈] Probe của #2 may-vm2: nối thẳng được origin (192.168.1.47, … ms), #1 may-vm1 (192.168.1.x, … ms)`.
- `[≈] Probe của #1 may-vm1: KHÔNG nối được #2 may-vm2 (hết thời gian)`. Lý do cũng có thể là `lỗi kết nối`. Dòng này cho thấy probe có hướng: VM2 nối ra được, VM1 không nối vào được.
- `Cụm LAN (theo probe): A = origin, #1 may-vm1, #2 may-vm2`. Nối được một chiều cũng tính là cùng cụm.
- Lượt `#1 may-vm1 → #2 may-vm2 (lần 1, đi thẳng LAN, bên nhận nối tới 192.168.1.x:9009)`, thành công, đường `lan`.
- Ý nghĩa: hai máy khác dải /24 (192.168.1.x và 192.168.222.x). Nếu đoán theo /24 như GĐ2 thì lượt này đã đi relay.

**Chuyển VM2 về Bridged:** đổi Network Adapter về *Bridged*, tắt/bật mạng, rồi kiểm tra `ip -4 addr` thấy lại `192.168.1.x`.

### 5b. VM2 bị chặn TCP: cùng dải /24 nhưng là cụm khác

Trên **VM2**, chặn mọi kết nối TCP **mới** giữa VM2 và mạng Wi-Fi theo cả hai chiều, chỉ chừa relay trên W (cổng 9009–9013) và SSH (cổng 22). Kết quả là VM2 như đang ở một mạng khác, chỉ tới được relay. Thay `192.168.1.47` và `192.168.1.0/24` bằng IP và dải Wi-Fi thật:
```bash
sudo iptables -I OUTPUT 1 -p tcp -d 192.168.1.47 --dport 9009:9013 -j ACCEPT
sudo iptables -I OUTPUT 2 -p tcp -d 192.168.1.0/24 -m conntrack --ctstate NEW -j REJECT --reject-with tcp-reset
sudo iptables -I INPUT 1 -p tcp -s 192.168.1.0/24 -m conntrack --ctstate NEW ! --dport 22 -j REJECT --reject-with tcp-reset
```
- `--ctstate NEW`: chỉ chặn gói **mở** kết nối mới. Gói của các kết nối đang có, ví dụ phiên SSH đang mở từ W, vẫn đi được. Bản trước (08/12) thiếu điều kiện này nên SSH bị ngắt ngay.
- Luật `INPUT`: chặn VM1 nối **vào** VM2. Thiếu luật này thì probe VM1 → VM2 thành công, mà nối được một chiều cũng tính là cùng cụm, nên VM2 sẽ hiện ở cụm A.
- Nếu SSH vẫn bị ngắt thì chạy bài này trong cửa sổ console của VMware.

**ORIGIN:** `.\croc-nvl.exe group send --expect 2 --mode p2p .\test-10MB.bin`

**VM1 join trước**, rồi VM2, như 5a.

**Mong đợi ở 5b:**
- `[≈] Probe của #2 may-vm2: KHÔNG nối được origin (…), #1 may-vm1 (…)`. Lý do có thể là `hết thời gian` hoặc `bị từ chối kết nối`; lần thử 08/12 ra `hết thời gian`.
- `[≈] Probe của #1 may-vm1: KHÔNG nối được #2 may-vm2 (…)`.
- `Cụm LAN (theo probe): A = origin, #1 may-vm1 | B = #2 may-vm2`. Dòng này có thể được in lại sau vài giây, khi kết quả probe của VM1 về.
- `[→] Lượt #2: #1 may-vm1 → #2 may-vm2 (lần 1, qua relay chung, vì probe cho thấy không nối thẳng được)`. VM2 không nối được tới origin lẫn VM1, nên không có nguồn nào "cùng cụm". Bộ lập lịch khi đó ưu tiên thành viên (VM1) hơn origin.
- `[✓] #2 may-vm2 nhận xong từ #1 may-vm1, …, đường relay, lần 1`.
- Bảng cuối: cột **Cụm** có may-vm1 = A, may-vm2 = B. may-vm2 có **Số lần thử = 1**.
- Ý nghĩa: hai máy cùng dải 192.168.1.x. GĐ2 sẽ thử đi thẳng trước, hỏng ở lần 1, rồi lần 2 mới đi relay.

**Gỡ luật chặn trên VM2** (bắt buộc trước bài 6). Xóa theo số thứ tự nên không cần nhớ biến hay gõ lại luật:
```bash
sudo iptables -L INPUT -n --line-numbers | head -3     # dòng 1 phải là luật REJECT ... ctstate NEW ... dpt:!22
sudo iptables -L OUTPUT -n --line-numbers | head -4    # dòng 1 = ACCEPT ... dpts:9009:9013, dòng 2 = REJECT ... ctstate NEW
sudo iptables -D INPUT 1
sudo iptables -D OUTPUT 1
sudo iptables -D OUTPUT 1
sudo iptables -L INPUT -n; sudo iptables -L OUTPUT -n  # không còn các luật trên
```

## Bài 6. Nguồn rớt mạng giữa lúc gửi tiếp (bước C, 2 phút)

**ORIGIN:**
```powershell
.\croc-nvl.exe group send --expect 2 --mode p2p --throttleUpload 2M .\test-50MB.bin
```
VM1 vào trước, rồi VM2. Khoảng 25 s sau, VM1 in `[↑] Lượt #2: gửi tiếp cho #2 may-vm2`. Đợi thêm khoảng 5 s rồi nhấn **Ctrl+C trên VM1**.

**Mong đợi:**
- Origin in các dòng sau. Hai dòng đầu có thể đổi chỗ cho nhau:
  - `[-] #1 may-vm1 mất kết nối: …`
  - `[!] Lượt #2 #1 may-vm1 → #2 may-vm2 hỏng (offline)`. Nếu VM2 báo lỗi trước khi origin thấy VM1 mất kết nối thì lý do là `croc_error: …`. Cả hai đều đúng.
  - `#2 may-vm2 quay lại hàng chờ, sẽ giao lại.`
  - `[→] Lượt #3: origin → #2 may-vm2 (lần 2, đi thẳng LAN, …)`
- Bảng cuối:
  - may-vm1: `done` (đã có file trước khi rớt), **Gửi tiếp hỏng = 1**.
  - may-vm2: `done`, Nhận từ = origin, **Số lần thử = 2**.
- Tổng khoảng 55–60 s. File trên VM2 khớp SHA-256: so `sha256sum ~/nhan/test-50MB.bin` trên VM2 với dòng SHA-256 ở đầu màn hình origin.
- Biến thể nếu còn thời gian: thay vì Ctrl+C, ngắt mạng VM1 (*VM → Removable Devices → Network Adapter → Disconnect*). Origin phát hiện sau **tối đa 15 s** im lặng, rồi xử lý như trên.

---

## Phiếu kết quả (chép, điền, gửi lại)

```text
Ngày: ...   IP W = ...   IP VM1 = ...   IP VM2 (Bridged) = ...   IP VM2 (NAT) = ...
Bài 1 seq 50M 2M:   lượt 1 = ... s (... MiB/s)   lượt 2 = ... s (... MiB/s)   tổng = ... s
                    dòng [✓] lượt 2 có "chờ ... s mới có byte đầu tiên"? ...
Bài 2 scope origin: VM1 ... s   VM2 (từ VM1) ... s, ... MiB/s   tổng ... s   có khối bash? ...
Bài 3 trùng tên:    cảnh báo ở origin? ...  ở VM2? ...   bảng: Gửi tiếp hỏng = ...  Số lần thử VM2 = ...
Bài 4 member W:     "IP card mạng thật" = ...   IP ở dòng [+] = ...   (WARP bật: ... )
                    dòng "Cụm LAN" = ...
Bài 5a (VM2 NAT):   probe VM2→VM1 = ...   probe VM1→VM2 = ...   lượt VM1→VM2 đường = ...
Bài 5b (iptables):  dòng "Cụm LAN" = ...   lượt VM1→VM2 = ... (có "vì probe..."? ...)  số lần thử = ...
Bài 6 rớt mạng:     có "mất kết nối"? ...  lý do hỏng = ...  VM2 lần 2 từ ... ; tổng ... s
Lỗi lạ / ghi chú: ...
```
