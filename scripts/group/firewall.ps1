<#
.SYNOPSIS
  Mo (hoac go) Windows Firewall cho croc-nvl.exe tren may nay.

.DESCRIPTION
  Phai chay trong PowerShell mo bang "Run as administrator".
  Tao 3 rule trong nhom "croc-nvl (nhom 3)":
    1. Cho chuong trinh croc-nvl.exe nhan ket noi TCP vao (moi cong):
       local relay cua ben gui dung 9009 tro len, co the 9014+ (F4),
       va cong probe cua croc group (cong ngau nhien, GD3).
    2. Cho chuong trinh croc-nvl.exe nhan UDP vao (multicast tim nhau trong LAN).
    3. Mo cong TCP 9009-9020 (laptop chay `croc relay` chiem 9009-9013; local
       relay cua origin/member tren cung may do nhay len 9014+).
  Cuoi cung in loai mang (Public/Private) cua cac card mang.
  Neu mang la Public va Windows bat "Block all incoming connections" thi
  rule Allow bi bo qua: doi mang sang Private
  (Settings > Network > Wi-Fi > Network profile type > Private).

.EXAMPLE
  .\scripts\group\firewall.ps1 -ExePath .\croc-nvl.exe
.EXAMPLE
  .\scripts\group\firewall.ps1 -Remove
#>
param(
    [string]$ExePath = ".\croc-nvl.exe",
    [switch]$Remove
)
$ErrorActionPreference = "Stop"
$ruleGroup = "croc-nvl (nhom 3)"

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Host "Can quyen admin: mo PowerShell bang 'Run as administrator' roi chay lai." -ForegroundColor Red
    exit 1
}

# Go cac rule cu (neu co) de chay lai khong bi trung.
Get-NetFirewallRule -Group $ruleGroup -ErrorAction SilentlyContinue | Remove-NetFirewallRule
if ($Remove) {
    Write-Host "Da go cac rule nhom '$ruleGroup'."
    exit 0
}

$exe = (Resolve-Path $ExePath).Path
New-NetFirewallRule -DisplayName "croc-nvl: chuong trinh (TCP vao)" -Group $ruleGroup `
    -Direction Inbound -Program $exe -Protocol TCP -Action Allow -Profile Any | Out-Null
New-NetFirewallRule -DisplayName "croc-nvl: chuong trinh (UDP vao, multicast)" -Group $ruleGroup `
    -Direction Inbound -Program $exe -Protocol UDP -Action Allow -Profile Any | Out-Null
New-NetFirewallRule -DisplayName "croc-nvl: relay TCP 9009-9020" -Group $ruleGroup `
    -Direction Inbound -Protocol TCP -LocalPort 9009-9020 -Action Allow -Profile Any | Out-Null

Write-Host "Da tao rule cho $exe :" -ForegroundColor Green
Get-NetFirewallRule -Group $ruleGroup | Format-Table DisplayName, Enabled, Profile, Action -AutoSize

Write-Host "Loai mang hien tai (nen la Private; Public thuong bi chan nhieu hon):"
Get-NetConnectionProfile | Format-Table InterfaceAlias, Name, NetworkCategory -AutoSize
