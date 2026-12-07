<#
.SYNOPSIS
  Mo (hoac go) Windows Firewall cho croc-nvl.exe tren may nay.

.DESCRIPTION
  Phai chay trong PowerShell mo bang "Run as administrator".
  Tao 4 rule trong nhom "croc-nvl (nhom 3)":
    1. Cho chuong trinh croc-nvl.exe nhan ket noi TCP vao (moi cong).
    2. Cho chuong trinh croc-nvl.exe nhan UDP vao (multicast tim nhau trong LAN).
    3. Mo cong TCP 9009-9039: relay (`croc relay` chiem 9009-9013) va local
       relay cua ben gui (9009 tro len; tren may dang chay relay thi 9014+, F4).
    4. Mo cong TCP 9040-9049: cong probe cua croc group (GD3).
  Rule 3 va 4 mo theo CONG, nen van dung khi rule 1 khong khop duong dan
  (vi du chep croc-nvl.exe sang thu muc khac ma chua chay lai script nay).

  Script cung GO cac rule CHAN (Block) ma Windows tu tao cho dung file
  croc-nvl.exe nay. Windows tao rule Block khi lan dau chay chuong trinh ma
  bam "Cancel", hoac chi tick "Private" (thi mang Public bi chan). Rule Block
  luon thang rule Allow, nen neu khong go thi cac rule tren vo tac dung.

  Cuoi cung in loai mang (Public/Private) cua cac card mang.
  Neu mang la Public va Windows bat "Block all incoming connections" thi
  rule Allow bi bo qua: doi mang sang Private
  (Settings > Network > Wi-Fi > Network profile type > Private).
  Hotspot dien thoai thuong bi Windows xep vao Public.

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
New-NetFirewallRule -DisplayName "croc-nvl: relay va local relay TCP 9009-9039" -Group $ruleGroup `
    -Direction Inbound -Protocol TCP -LocalPort 9009-9039 -Action Allow -Profile Any | Out-Null
New-NetFirewallRule -DisplayName "croc-nvl: probe TCP 9040-9049" -Group $ruleGroup `
    -Direction Inbound -Protocol TCP -LocalPort 9040-9049 -Action Allow -Profile Any | Out-Null

Write-Host "Da tao rule cho $exe :" -ForegroundColor Green
Get-NetFirewallRule -Group $ruleGroup | Format-Table DisplayName, Enabled, Profile, Action -AutoSize

# Tim rule Block (chieu vao) gan voi dung file croc-nvl.exe nay.
$blockRules = @()
foreach ($rule in @(Get-NetFirewallRule -Direction Inbound -Action Block -ErrorAction SilentlyContinue)) {
    try {
        $program = ($rule | Get-NetFirewallApplicationFilter).Program
    } catch {
        continue
    }
    if ($program -and ([Environment]::ExpandEnvironmentVariables($program) -ieq $exe)) {
        $blockRules += $rule
    }
}
if ($blockRules.Count -eq 0) {
    Write-Host "Khong co rule Block nao chan $exe ."
} else {
    foreach ($rule in $blockRules) {
        try {
            $rule | Remove-NetFirewallRule
            Write-Host "Da go rule CHAN do Windows tu tao: '$($rule.DisplayName)' (Profile $($rule.Profile))" -ForegroundColor Yellow
        } catch {
            Write-Host "KHONG go duoc rule CHAN '$($rule.DisplayName)' (co the do Group Policy): $_" -ForegroundColor Red
        }
    }
}

Write-Host "Loai mang hien tai (nen la Private; Public thuong bi chan nhieu hon):"
Get-NetConnectionProfile | Format-Table InterfaceAlias, Name, NetworkCategory -AutoSize
