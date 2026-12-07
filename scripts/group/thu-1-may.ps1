<#
.SYNOPSIS
  Chay thu ca nhom croc group tren MOT may: 1 relay, 1 origin, N member,
  moi vai la mot tien trinh croc-nvl.exe rieng (giong nhu tren nhieu laptop).

.DESCRIPTION
  - Relay chay o cong RelayPort..RelayPort+4 (mac dinh 9209-9213) de khong
    dung cong 9009 ma local relay cua ben gui se dung.
  - Origin: croc-nvl.exe group send --expect N --mode <Mode> <file>
  - Member i: croc-nvl.exe group join --out <WorkDir>\may-i --name may-i
    Voi -Corrupt: may-1 vao nhom truoc va chay --corrupt-forward
    (gui tiep ban bi sua 1 byte) de thu bai "cam nguon gian lan".
  - Man hinh cua tung vai duoc ghi vao file .log trong WorkDir; log JSONL cua
    origin ghi vao WorkDir\logs.
  Cuoi cung in man hinh cua origin, so SHA-256 cua moi file nhan duoc va
  bang cua `croc-nvl.exe group report`.

.EXAMPLE
  .\scripts\group\thu-1-may.ps1
.EXAMPLE
  .\scripts\group\thu-1-may.ps1 -Members 4 -Mode p2p -SizeMB 50 -Corrupt
.EXAMPLE
  .\scripts\group\thu-1-may.ps1 -Mode par -Throttle 2M
.EXAMPLE
  .\scripts\group\thu-1-may.ps1 -Members 2 -Throttle 2M -ThrottleScope origin
  (chi origin bi gioi han; member gui tiep khong gioi han)
#>
param(
    [string]$Exe = ".\croc-nvl.exe",
    [int]$Members = 3,
    [ValidateSet("p2p", "par", "seq")][string]$Mode = "p2p",
    [int]$Slots = 1,
    [int]$SizeMB = 20,
    [string]$Throttle = "",
    [ValidateSet("all", "origin")][string]$ThrottleScope = "all",
    [switch]$Corrupt,
    [int]$RelayPort = 9209,
    [string]$WorkDir = ".\thu-1-may"
)
$ErrorActionPreference = "Stop"
# Hien dung chu tieng Viet (UTF-8) khi in lai file log ra man hinh.
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

$exePath = (Resolve-Path $Exe).Path
$work = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($WorkDir)
if (Test-Path $work) { Remove-Item -Recurse -Force $work }
New-Item -ItemType Directory -Force $work | Out-Null

# 1. File thu.
$file = Join-Path $work "phim-thu.bin"
& (Join-Path $PSScriptRoot "make-testfile.ps1") -SizeMB $SizeMB -Path $file | Out-Null
$wantHash = (Get-FileHash -Algorithm SHA256 $file).Hash
Write-Host "File thu: $file ($SizeMB MB), SHA-256 $wantHash"

$started = @()
function Start-Role([string]$name, [string[]]$arguments) {
    $p = Start-Process -FilePath $exePath -ArgumentList $arguments -PassThru -WindowStyle Hidden `
        -RedirectStandardOutput (Join-Path $work "$name.log") -RedirectStandardError (Join-Path $work "$name.err.log")
    $script:started += $p
    return $p
}

try {
    # 2. Relay.
    $ports = ($RelayPort..($RelayPort + 4)) -join ","
    Start-Role "relay" @("relay", "--ports", $ports, "--source-join-limit", "600", "--room-join-limit", "60") | Out-Null
    Start-Sleep -Seconds 1
    $env:CROC_RELAY = "127.0.0.1:$RelayPort"

    # 3. Origin.
    $logDir = Join-Path $work "logs"
    $originArgs = @("group", "send", "--expect", "$Members", "--mode", $Mode, "--slots", "$Slots", "--log-dir", $logDir)
    if ($Throttle -ne "") { $originArgs += @("--throttleUpload", $Throttle, "--throttle-scope", $ThrottleScope) }
    $origin = Start-Role "origin" ($originArgs + @($file))

    # 4. Doc ma nhom tu man hinh cua origin.
    $code = $null
    for ($i = 0; $i -lt 100 -and -not $code; $i++) {
        Start-Sleep -Milliseconds 200
        $line = Get-Content (Join-Path $work "origin.log") -Encoding UTF8 -ErrorAction SilentlyContinue |
            Where-Object { $_ -match 'CROC_SECRET = "(.+)"' } | Select-Object -First 1
        if ($line -and $line -match 'CROC_SECRET = "(.+)"') { $code = $Matches[1] }
    }
    if (-not $code) { throw "Khong doc duoc ma nhom tu origin.log" }
    Write-Host "Ma nhom: $code"
    $env:CROC_SECRET = $code

    # 5. Cac member.
    for ($i = 1; $i -le $Members; $i++) {
        $memberArgs = @("group", "join", "--out", (Join-Path $work "may-$i"), "--name", "may-$i")
        if ($Corrupt -and $i -eq 1) { $memberArgs += "--corrupt-forward" }
        Start-Role "may-$i" $memberArgs | Out-Null
        if ($Corrupt -and $i -eq 1) { Start-Sleep -Seconds 2 } # may gian lan vao truoc
    }

    # 6. Cho origin xong.
    $timeout = 120 + 10 * $SizeMB
    Write-Host "Dang chay... (toi da $timeout s)"
    if (-not $origin.WaitForExit($timeout * 1000)) { Write-Host "Origin chua xong sau $timeout s!" -ForegroundColor Red }
    Start-Sleep -Seconds 2

    # 7. Ket qua.
    Write-Host ""
    Write-Host "===== Man hinh origin =====" -ForegroundColor Cyan
    Get-Content (Join-Path $work "origin.log") -Encoding UTF8
    Write-Host ""
    Write-Host "===== SHA-256 cac file nhan duoc =====" -ForegroundColor Cyan
    $ok = $true
    for ($i = 1; $i -le $Members; $i++) {
        $got = Join-Path $work "may-$i\phim-thu.bin"
        if (Test-Path $got) {
            $hash = (Get-FileHash -Algorithm SHA256 $got).Hash
            $match = $hash -eq $wantHash
            if (-not $match) { $ok = $false }
            Write-Host ("may-{0}: {1}  {2}" -f $i, $hash, $(if ($match) { "KHOP" } else { "SAI" }))
        } else {
            $ok = $false
            Write-Host "may-${i}: KHONG CO FILE" -ForegroundColor Red
        }
    }
    if ($ok) { Write-Host "Tat ca $Members may nhan dung file." -ForegroundColor Green }
    Write-Host ""
    Write-Host "===== croc-nvl.exe group report =====" -ForegroundColor Cyan
    & $exePath group report $logDir
    Write-Host "Man hinh tung may: $work\*.log   Log JSONL: $logDir"
} finally {
    foreach ($p in $started) { if (-not $p.HasExited) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue } }
}
