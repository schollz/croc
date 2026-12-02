<#
.SYNOPSIS
  Moi giay in lai danh sach ket noi TCP cua cac tien trinh croc-nvl tren may nay.

.DESCRIPTION
  Dung de xem du lieu di thang giua cac laptop hay di qua relay:
    - RemoteAddress la IP laptop ben kia  -> di thang trong LAN
    - RemoteAddress la IP laptop chay relay, cong 9009-9013 -> di qua relay
  Muon thay toc do tung ket noi: mo resmon.exe > tab Network > TCP Connections.
  Bam Ctrl+C de dung.

.EXAMPLE
  .\scripts\group\watch-connections.ps1
#>
param(
    [string]$ProcessName = "croc-nvl",
    [int]$Seconds = 300
)
$end = (Get-Date).AddSeconds($Seconds)
while ((Get-Date) -lt $end) {
    $procs = @(Get-Process -Name $ProcessName -ErrorAction SilentlyContinue)
    Clear-Host
    Write-Host ("{0}  Ket noi TCP cua {1} (Ctrl+C de dung)" -f (Get-Date -Format HH:mm:ss), $ProcessName)
    if ($procs.Count -eq 0) {
        Write-Host "(chua co tien trinh $ProcessName nao dang chay)"
    } else {
        Get-NetTCPConnection -OwningProcess $procs.Id -ErrorAction SilentlyContinue |
            Where-Object { $_.State -eq "Established" -or $_.State -eq "Listen" } |
            Sort-Object OwningProcess, State, LocalPort |
            Format-Table @{ n = "PID"; e = { $_.OwningProcess } }, State, LocalAddress, LocalPort, RemoteAddress, RemotePort -AutoSize |
            Out-Host
    }
    Start-Sleep -Seconds 1
}
