# Build bản cuối và gửi `croc-nvl.exe` cho cả nhóm

Các bạn **không cần cài Go**: `croc-nvl.exe` là một file chạy độc lập (khoảng 35 MB). Mọi máy phải chạy **cùng một bản**; cách kiểm tra là so SHA-256 của file exe. Lệnh `--version` không dùng để kiểm tra được, vì mọi bản đều in `11.6.6` giống croc gốc.

## Phía L (người build, có Go)

PowerShell, trong thư mục repo:
```powershell
git switch nvl-group
git status --short                  # không được có dòng " M src/..." (code sửa mà chưa commit)
git log -1 --oneline                # ghi lại mã commit, gửi kèm vào nhóm chat
Get-Process croc-nvl -ErrorAction SilentlyContinue | Stop-Process -Force   # exe đang chạy thì không ghi đè được
go build -o croc-nvl.exe .
$env:GOOS = "linux"; $env:GOARCH = "amd64"; go build -o croc-nvl-linux .; Remove-Item Env:GOOS, Env:GOARCH
.\croc-nvl.exe group report -h      # in trợ giúp của "report" = đúng bản mới
```

Đóng gói exe cùng script firewall, rồi lấy SHA-256:
```powershell
New-Item -ItemType Directory -Force goi-nhom | Out-Null
Copy-Item .\croc-nvl.exe, .\scripts\group\firewall.ps1 goi-nhom\
Compress-Archive -Path goi-nhom\* -DestinationPath croc-nvl-nhom.zip -Force
(Get-FileHash .\croc-nvl.exe -Algorithm SHA256).Hash
```
- Gửi `croc-nvl-nhom.zip` qua **Google Drive** hoặc USB. Gmail chặn file `.exe` kể cả khi nằm trong `.zip`.
- Dán vào nhóm chat: mã commit và chuỗi SHA-256 ở dòng cuối.
- `goi-nhom\`, `croc-nvl-nhom.zip`, `croc-nvl-linux` đã nằm trong `.gitignore`.

**2 VM:** chép `croc-nvl-linux` sang với tên `croc-nvl` (thư mục chia sẻ hoặc `scp .\croc-nvl-linux <user>@<IP VM>:~/croc-nvl`), rồi:
```bash
chmod +x ~/croc-nvl
sha256sum ~/croc-nvl     # so với (Get-FileHash .\croc-nvl-linux).Hash trên L (chữ thường/chữ hoa không quan trọng)
```

## Phía các bạn (B1, B2, B3)

1. Tải `croc-nvl-nhom.zip` về. Mở PowerShell **thường** rồi giải nén vào một thư mục **cố định**, dùng thư mục này tới hết buổi demo (rule firewall gắn với đường dẫn đầy đủ của file exe):
   ```powershell
   Get-Process croc-nvl -ErrorAction SilentlyContinue | Stop-Process -Force
   Expand-Archive "$HOME\Downloads\croc-nvl-nhom.zip" -DestinationPath "$HOME\croc-nvl" -Force
   cd "$HOME\croc-nvl"
   Get-ChildItem | Unblock-File                              # bỏ dấu "tải từ Internet" để SmartScreen không chặn
   (Get-FileHash .\croc-nvl.exe -Algorithm SHA256).Hash      # phải GIỐNG HỆT chuỗi L gửi trong nhóm chat
   .\croc-nvl.exe group report -h                            # in trợ giúp của "report" = chạy được
   ```
2. Mở PowerShell bằng **Run as administrator** (chuột phải vào PowerShell), chạy:
   ```powershell
   cd "$HOME\croc-nvl"
   powershell -ExecutionPolicy Bypass -File .\firewall.ps1 -ExePath .\croc-nvl.exe
   ```
   Script in bảng 4 rule Allow, tên các rule Block đã gỡ (nếu có) và loại mạng. Mạng đang dùng phải là **Private**: Settings → Network & internet → Wi-Fi → (tên mạng) → Network profile type → Private.
3. Từ đây, mọi lệnh `croc-nvl.exe` đều chạy trong `$HOME\croc-nvl`, PowerShell thường là đủ.

**Nếu Windows Defender xoá hoặc chặn file** (thỉnh thoảng báo nhầm với chương trình viết bằng Go): Windows Security → Virus & threat protection → Protection history → chọn mục `croc-nvl.exe` → Restore (hoặc Allow on device). Sau đó kiểm tra lại SHA-256.

**Khi L gửi bản mới:** dừng croc cũ, giải nén **đè vào cùng thư mục** (lệnh ở bước 1, có `-Force`), chạy lại `Unblock-File` và so SHA-256. Giữ nguyên thư mục thì không cần chạy lại `firewall.ps1`.
