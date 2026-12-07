# Giai đoạn 0: Thử nghiệm sớm

Nhánh `nvl-group`. Mục tiêu: trả lời các câu hỏi ở mục 9 của [BRIEF_CHO_AI.md](BRIEF_CHO_AI.md) **trước** khi viết `croc group`, để thiết kế dựa trên kết quả thật chứ không dựa trên suy đoán.

Phần A đã chạy tự động trên một máy Windows 11 ngày 02/12/2026. Phần C là các bài thử trên nhiều laptop thật; nhóm chạy, rồi điền vào bảng tóm tắt và mẫu ở phần F.

## Tóm tắt kết quả

| # | Câu hỏi | Trên 1 máy (tự động, 02/12) | Trên LAN thật (nhóm điền) |
|---|---|---|---|
| 1 | Build croc trên Windows được không? | ✅ `go build -o croc-nvl.exe .` chạy được (Go 1.27.4), in ra `croc version 11.6.6`. Lần build đầu mất khoảng 19 phút vì phải tải module | |
| 2 | `croc relay` chạy với giới hạn join mới không? | ✅ Có. Gửi/nhận qua relay đó OK, SHA-256 khớp (thử trên cổng 9109–9113) | |
| 3 | F5: bên nhận vào room trước thì sao? | ✅ **Đúng như dự đoán từ code.** Bên nhận vào trước 10 s → lỗi `local discovery failed` sau 5,1 s. Vào trước 2 s → vẫn nhận được, nhưng **qua relay chung**. Bên gửi vào trước → **đi thẳng** | |
| 4 | F11: nhiều `Client` song song trong 1 tiến trình có ổn không? | ✅ 3 cặp song song đều nhận đủ, SHA-256 khớp, cả khi đi thẳng lẫn khi qua relay. Với `Quiet=false`: **lộ 4/4 bí mật** (3 code croc + mật khẩu relay) ra màn hình. Với `Quiet=true`: **lộ 0/4** | Không cần thử |
| 5 | `Transport: relay` có còn đi thẳng trong LAN không? | ✅ Trên 1 máy: có (bên gửi vào trước → đường thẳng) | |
| 6 | Wifi trường có chặn kết nối thẳng giữa 2 laptop (client isolation)? | Không thử được trên 1 máy | |
| 7 | F12: 2 bên gửi cùng lúc trong 1 LAN thì bên nhận có vào nhầm không? | ⚠️ **Không tái hiện được trên 1 máy**, vì multicast ở máy này không nghe được gì (10/10 lần dò trống). Phương án A (đặt `Options.IP`) đúng 6/6 lần. Khi IP không nối được: cổng đóng → lỗi ngay (0,0 s); IP không có máy → lỗi sau 5,0 s | |

## Phần A. Thử nghiệm tự động (đã chạy)

Các thử nghiệm nằm trong [src/croc/phase0_test.go](../src/croc/phase0_test.go). File này có dòng `//go:build phase0`, nghĩa là Go chỉ biên dịch nó khi thêm `-tags phase0`; vì vậy `go test ./...` bình thường không chạy các thử nghiệm này. Chạy lại toàn bộ (khoảng 40 giây):

```powershell
go test -tags phase0 -run Phase0 -count=1 -v ./src/croc
```

Lọc riêng các dòng kết quả:

```powershell
go test -tags phase0 -run Phase0 -count=1 -v ./src/croc | Select-String "KẾT QUẢ"
```

Mọi thử nghiệm dùng một relay croc chạy ngay trong tiến trình test (127.0.0.1, giới hạn join 600/60) và file ngẫu nhiên 2 MiB. Bên gửi dùng đúng bộ `Options` mà `croc group` sẽ dùng: `Transport: relay`, `Curve: p256`, `RelayPorts: 9009..9013`, `Quiet`... Cả hai bên tạo bằng `croc.NewCtx` để có thể hủy.

| Test | Làm gì | Kết quả 02/12 |
|---|---|---|
| `TestPhase0F5ReceiverFirst` | 3 thứ tự vào room: bên gửi trước; bên nhận trước 2 s; bên nhận trước 10 s | Bên gửi trước: OK sau 0,6 s, **thẳng**. Nhận trước 2 s: OK sau 2,1 s, **qua relay chung**. Nhận trước 10 s: **lỗi sau 5,1 s** `local discovery failed: ... i/o timeout` |
| `TestPhase0F11ParallelClients` | Chạy lại chính test thành **tiến trình con** để bắt toàn bộ stdout/stderr, rồi trong đó chạy 3 cặp song song. Tìm 3 code croc và mật khẩu relay trong đầu ra | `quiet-false-lan`: 3 cặp OK, thẳng; **4/4 bí mật lộ**. `quiet-true-lan`: 3 cặp OK, thẳng; **0/4**. `quiet-true-relay`: 3 cặp OK qua relay; **0/4** |
| `TestPhase0F12TwoSendersSameLAN` | 2 bên gửi cùng phát multicast, 2 bên nhận bắt đầu cùng lúc, không đặt IP. 5 vòng | 10/10 OK, thẳng. Không tái hiện F12 (xem test dưới để biết lý do) |
| `TestPhase0F12MulticastDiscovery` | Gọi đúng hàm dò multicast của bên nhận croc 10 lần, trong lúc 2 bên gửi đang phát | **10/10 không nghe được ai**. Trên máy này bên nhận luôn đi đường "relay chung + hỏi `ips?`", là đường luôn đúng cặp |
| `TestPhase0F12SlowRelay` | Như trên nhưng relay bị làm chậm 300 ms (giả lập relay ở xa) | 10/10 OK. Cùng lý do: multicast không hoạt động trên máy này |
| `TestPhase0F12FixWithIP` | Phương án A: bên nhận đặt `IP = <IP LAN>:<cổng local relay của đúng bên gửi>` | **6/6 đúng cặp, đi thẳng** |
| `TestPhase0F12UnreachableSenderIP` | Bên nhận đặt `IP` tới địa chỉ không nối được | Cổng đóng: lỗi ngay (0,0 s, `actively refused`). IP không có máy (192.0.2.1): lỗi sau **5,0 s** (`i/o timeout`) |

Ngoài ra đã thử CLI thật (file exe đã build, cổng relay 9109–9113, file 3 MB): `croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60`, gửi `send --transport relay`, nhận `--yes --overwrite`. Kết quả nhận đủ, SHA-256 khớp, dòng in ra `Receiving (10.10.10.1<-127.0.0.1)` (hai địa chỉ = đi thẳng).

> Mẹo VS Code: gopls báo "No packages found" cho `phase0_test.go` vì build tag. Muốn hết cảnh báo, thêm `"gopls": {"buildFlags": ["-tags=phase0"]}` vào settings.json của workspace (không bắt buộc).

## Phần B. Chuẩn bị các laptop

Đặt tên máy: **R** chạy relay, **A**, **B**, **C** là các máy gửi/nhận. Nếu chỉ có 2 máy thì cho R = A (xem lưu ý ở C5).

1. **Build một lần** (trên máy có Go), ở thư mục gốc repo:
   ```powershell
   git checkout nvl-group
   go build -o croc-nvl.exe .
   .\croc-nvl.exe --version          # mong đợi: croc version 11.6.6
   ```
   Chép `croc-nvl.exe` và thư mục `scripts\group` sang các laptop khác (USB hoặc chat). Các máy đó **không cần cài Go**.
2. **Cho phép chạy script** trong cửa sổ PowerShell đang dùng (chỉ có hiệu lực trong cửa sổ đó):
   ```powershell
   Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass
   ```
3. **Firewall** trên MỌI laptop. Mở PowerShell bằng *Run as administrator*, `cd` tới thư mục chứa `croc-nvl.exe`, rồi chạy:
   ```powershell
   Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass
   .\scripts\group\firewall.ps1 -ExePath .\croc-nvl.exe
   ```
   Script mở cho **chương trình** `croc-nvl.exe` (TCP và UDP) và cho cổng TCP 9009–9039 (relay, local relay) và 9040–9049 (probe) (trước 07/12 là 9009–9013, rồi 9009–9020); script cũng gỡ rule Block mà Windows tự tạo cho chương trình (PHASE4.md). Lý do mở theo chương trình chứ không chỉ theo cổng: local relay của bên gửi có thể dùng cổng 9014 trở lên (F4); trong thử nghiệm 3 bên gửi song song đã lấy các cổng 9009, 9010, 9011, 9012. Gỡ rule khi xong: `.\scripts\group\firewall.ps1 -Remove`.
4. **Loại mạng phải là Private.** Script ở bước 3 in ra cột `NetworkCategory`. Nếu là `Public`, chạy (admin, thay tên card theo cột `InterfaceAlias`):
   ```powershell
   Set-NetConnectionProfile -InterfaceAlias "Wi-Fi" -NetworkCategory Private
   ```
5. **Ghi lại IP Wi-Fi** của từng máy: chạy `ipconfig`, xem mục *Wireless LAN adapter Wi-Fi* → *IPv4 Address* và *Subnet Mask*. Bỏ qua các card ảo (VMware, Hyper-V, vEthernet, WSL, VPN).
6. **Tạo file thử** trên máy gửi:
   ```powershell
   .\scripts\group\make-testfile.ps1 -SizeMB 100
   ```

Mỗi cửa sổ PowerShell dùng để gửi hoặc nhận phải đặt địa chỉ relay (thay IP của R):

```powershell
$env:CROC_RELAY = "192.168.1.10:9009"
```

Mỗi lần thử nên dùng **code mới** để có room mới trên relay. Một máy chạy `.\scripts\group\new-code.ps1`, đọc code cho máy kia, rồi **cả hai** đặt `$env:CROC_SECRET = "..."`.

## Phần C. Các bài thử trên laptop thật

### C1. Build (câu 1)
Trên mỗi máy: `.\croc-nvl.exe --version` → `croc version 11.6.6`. Ghi lại nếu Windows SmartScreen hoặc antivirus chặn file exe.

### C2. Relay trên 1 laptop (câu 2)
Trên R:
```powershell
.\croc-nvl.exe relay --source-join-limit 600 --room-join-limit 60
```
Mong đợi: các dòng `starting croc relay version 11.6.6` và `starting TCP server on :9009` … `:9013`. Để cửa sổ này mở suốt buổi thử.

Trên A và B kiểm tra đường tới relay:
```powershell
Test-NetConnection 192.168.1.10 -Port 9009      # thay IP của R
```
Mong đợi: `TcpTestSucceeded : True`. Nếu `False`: kiểm tra firewall trên R (Phần B bước 3, 4) và câu C6.

### C3. F5: bên nhận vào room trước (câu 3)
Dùng A (gửi) và B (nhận); cả hai đã đặt `CROC_RELAY` và cùng một `CROC_SECRET` mới.

1. **B chạy trước:** `.\croc-nvl.exe --yes --overwrite`
2. Đếm **10 giây**, rồi trên A: `.\croc-nvl.exe send --transport relay .\test-100MB.bin`
3. Mong đợi: khoảng 5 s sau khi bắt đầu, B báo lỗi `local discovery failed`. Bấm Ctrl+C ở A.
4. Đổi code mới, làm lại nhưng A chạy sau B chỉ **khoảng 2 giây**. Mong đợi: B nhận được, dòng `Receiving (<-...)` chỉ có **một** địa chỉ, nghĩa là đi qua relay.
5. Đổi code mới, lần này **A chạy trước**, đợi A in `On the other computer, run:` rồi mới chạy B. Mong đợi: dòng `Receiving (IP-B<-IP-A)` có **hai** địa chỉ, nghĩa là đi thẳng.

### C4. F11 (câu 4)
Đây là câu hỏi về code chạy trong một tiến trình, nên không cần thử trên nhiều máy. Kết quả ở Phần A. Muốn chạy lại: `go test -tags phase0 -run Phase0F11 -count=1 -v ./src/croc`.

### C5. `--transport relay` có còn đi thẳng trong LAN? (câu 5)
Tốt nhất dùng 3 máy: R chạy relay, A gửi, B nhận.

1. Trên A mở thêm một cửa sổ và chạy `.\scripts\group\watch-connections.ps1`. Có thể mở thêm `resmon.exe` → tab *Network* → *TCP Connections* để xem tốc độ gửi theo từng địa chỉ.
2. A: `.\croc-nvl.exe send --transport relay .\test-100MB.bin`; đợi A in code, rồi B: `.\croc-nvl.exe --yes --overwrite`.
3. Mong đợi:
   - B in `Receiving (IP-B<-IP-A)` (hai địa chỉ).
   - Trên A, resmon cho thấy *Send (B/sec)* lớn tới **IP của B**, không tới IP của R.
   - Trên A, `watch-connections` cho thấy các kết nối `Established` có RemoteAddress = IP của B.
4. **Đối chứng:** làm lại với `send --no-local --transport relay`. Lần này dữ liệu phải đi A → R → B: resmon trên A cho thấy tốc độ gửi lớn tới IP của R, và B in một địa chỉ.
5. (Tùy chọn) Wireshark trên A, bộ lọc: `ip.addr == <IP-B> && tcp.len > 1000`.

Nếu chỉ có 2 máy (R = A): relay đã chiếm cổng 9009–9013, nên local relay của A sẽ dùng cổng 9014 trở lên. Đi thẳng = B nối tới **A:9014+**; qua relay = B nối tới **A:9009–9013**.

### C6. Wifi có chặn kết nối thẳng giữa 2 laptop không? (câu 6)
Làm trên **wifi trường**, và nên làm thêm trên **hotspot điện thoại** (phương án dự phòng cho buổi demo).

1. Trên B mở một cổng nghe thử (Ctrl+C để tắt):
   ```powershell
   .\croc-nvl.exe relay --ports 9300,9301
   ```
2. Trên A:
   ```powershell
   Test-NetConnection 192.168.1.12 -Port 9300      # thay IP của B
   ping 192.168.1.12
   ```
3. Đổi vai: A mở cổng, B thử.
4. Ghi lại: tên wifi, IP và subnet mask của 2 máy, kết quả `TcpTestSucceeded` cả hai chiều. Hai máy khác subnet (ví dụ 10.20.1.x và 10.20.5.x) mà vẫn `True` là tốt. `False` cả hai chiều dù firewall đã mở thì nhiều khả năng wifi bật client isolation.

### C7. F12: 2 bên gửi cùng lúc trong 1 LAN (câu 7)
Cần A (gửi 2 file cùng lúc), B và C (nhận). Nếu chỉ có 2 máy, B mở 2 cửa sổ nhận.

**Phần 1, croc thường (không đặt IP):**
1. Trên A mở **2 cửa sổ** PowerShell, mỗi cửa sổ một code riêng (X và Y, tạo bằng `new-code.ps1`), đều đặt `CROC_RELAY`. Ở cả hai cửa sổ chạy `.\croc-nvl.exe send --transport relay .\test-100MB.bin`, đợi cả hai in `On the other computer, run:`.
2. B đặt code X, C đặt code Y. Đếm 3-2-1 rồi **cùng lúc** chạy `.\croc-nvl.exe --yes --overwrite` trên B và C.
3. Ghi lại cho mỗi bên nhận: nhận xong, hay **đứng yên quá 30 giây không có thanh tiến độ** (nghĩa là vào nhầm local relay của cặp kia). Ctrl+C mọi cửa sổ còn treo.
4. Lặp lại **5 lần**, mỗi lần code mới.

**Phần 2, phương án A (đặt IP):**
1. Làm lại bước 1 ở trên. Trên A xem cổng local relay của từng cửa sổ gửi:
   ```powershell
   Get-Process croc-nvl | Sort-Object StartTime | Format-Table Id, StartTime
   Get-NetTCPConnection -State Listen -OwningProcess (Get-Process croc-nvl).Id |
       Sort-Object OwningProcess, LocalPort | Format-Table OwningProcess, LocalPort
   ```
   Tiến trình có `StartTime` sớm hơn là cửa sổ gửi thứ nhất. Với mỗi `OwningProcess`, **cổng nhỏ nhất** là cổng điều khiển của local relay.
2. B (code X): `.\croc-nvl.exe --ip <IP-A>:<cổng của cửa sổ X> --yes --overwrite`; C (code Y) làm tương tự với cổng của cửa sổ Y.
3. Mong đợi: lần nào cũng nhận đúng file, `Receiving (IP-B<-IP-A)`. Làm 3 lần.

## Phần D. Test gốc của croc trên Windows

Chạy `go test ./...` trên mã **chưa sửa** (commit `63ed9a0d`) trên Windows đã có sẵn **5–6 package lỗi** (6 nếu tính `src/tcp`, test lúc lỗi lúc không). Tất cả do môi trường Windows, không liên quan tới tính năng nhóm:

| Package | Test lỗi | Lý do |
|---|---|---|
| `src/cli` | `TestBestPublicRelayCacheUsesAddressAndCurrentPoolOrder`, `TestFormatUnixSSHCodeMessage` | Quyền file kiểu Unix (`666`, mong đợi `600`); thông báo chỉ dành cho Unix |
| `src/croc` | `TestCrocSymlink`, `TestReceiveStdinNamedFileCollision/symlink/*` | Tạo symlink cần quyền admin hoặc Developer Mode (`A required privilege is not held by the client`) |
| `src/croc` | `TestResumeScansOpenDestinationAfterOutDirSwap`, `TestExistingDestinationHashUsesReceiveRootAfterOutDirSwap` | Windows không cho đổi tên thư mục đang mở |
| `src/install` | `TestInstaller*`, `TestLinux32Bit...`, `TestStampVersion` | Script cài đặt viết cho shell Unix; quyền file Unix |
| `src/tcp` | `TestWrongPassword` | Lúc lỗi lúc không (lỗi 3/4 lần chạy trên máy thử); chưa điều tra, không thuộc phạm vi nhóm |
| `src/utils` | `TestUnzipThroughOpenedRootResistsDestinationReplacement` | Đổi tên thư mục đang mở |

Danh sách đầy đủ nằm trong [test-baseline-windows.txt](test-baseline-windows.txt). Vì vậy tiêu chí "`go test ./...` chạy qua" được hiểu là: **không có test lỗi mới so với danh sách này**. Kiểm tra bằng:

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\group\check-tests.ps1
```

Script in `OK: khong co test loi moi...` (mã thoát 0), hoặc liệt kê test lỗi mới (mã thoát 1).

Lưu ý: test `TestFindOpenPorts` (`src/utils`) cần các cổng 9009–9012 **đang trống**. Nếu lúc chạy test máy đang mở `croc relay` hoặc đang chạy thử `croc group`, test này sẽ lỗi. Hãy tắt các chương trình đó rồi chạy lại.

Lưu ý: test `TestCrocIgnoreGit` của croc tạo file `src/croc/.gitignore` (nội dung `LICENSE`) và trên Windows không xóa được vì test quên đóng file. Sau khi chạy `go test`, nếu `git status` thấy file này thì xóa đi, **đừng commit**.

## Phần E. Ghi chú cho các giai đoạn sau

1. **D8 (phương án A) là cần thiết, không chỉ để tránh F12.** Trên máy thử, multicast hoàn toàn không hoạt động. Khi đó croc chỉ tìm được đường LAN nếu bên nhận hỏi `ips?` trong vòng 0,5 s (F5). Đặt `Options.IP` theo IP đã probe giúp đường đi không phụ thuộc vào multicast hay vào thời điểm.
2. **Card mạng ảo.** Máy thử có các IP 169.254.x.x, 10.10.10.1, 192.168.222.1, 172.24.0.1, ngoài IP wifi thật 192.168.1.101. Trong thử CLI, bên nhận đã nối qua `10.10.10.1`. Hai laptop có thể có **cùng IP ảo** (cùng phần mềm VPN hoặc máy ảo), nên "nối tới IP đó" có thể lại nối vào **chính máy mình**. Hệ quả cho giai đoạn 3:
   - Khi probe, bên được thử phải trả lời kèm memberID (hoặc một số ngẫu nhiên), để bên thử biết đã nối đúng máy chứ không phải chính mình.
   - `group-hello` bỏ các IP 169.254.x.x.
3. **Timeout khi IP không tới được:** croc tự báo lỗi sau khoảng 5 s (thời gian chờ kết nối của `raceRelayTCP`, `src/croc/relay_dial.go:117`). Vậy yêu cầu "timeout ngắn rồi coi lượt đó là failed" của D8 đã có sẵn ở bước nối; deadline của cả lượt (mục 7) vẫn cần, cho trường hợp nối được nhưng bị treo về sau.
4. **Thêm một thiết lập dùng chung toàn tiến trình (F11):** mỗi khi một relay khởi động trong tiến trình, kể cả local relay của mỗi phiên gửi, nó gọi `log.SetLevel(...)` cho cả tiến trình (`src/tcp/tcp.go:206`). Với `Debug: false`, croc dùng mức `warn`, nên không ảnh hưởng gì.

## Phần F. Mẫu báo kết quả (copy, điền, gửi lại)

```text
Ngày thử: ...        Địa điểm / tên wifi: ...
Máy: R = ... (IP ...), A = ... (IP ...), B = ... (IP ...), C = ... (IP ...)
Subnet mask wifi: ...

C1 build: exe chạy trên mọi máy? (có/không, bị chặn ở đâu)
C2 relay: TcpTestSucceeded từ A: ...  từ B: ...
C3 F5: nhận trước 10 s → ...   nhận trước 2 s → ... (1 hay 2 địa chỉ)   gửi trước → ... (1 hay 2 địa chỉ)
C5 transport relay: dòng Receiving của B: ...   resmon trên A: tốc độ lớn tới IP ...
   đối chứng --no-local: ...
C6 client isolation (wifi trường): A→B ...  B→A ...   (hotspot): A→B ...  B→A ...
C7 F12 không đặt IP, 5 lần: số lần treo = ... / 10 lượt nhận
C7 F12 có đặt IP, 3 lần: số lần đúng = ... / 6
Ghi chú khác (popup firewall, antivirus, lỗi lạ...): ...
```
