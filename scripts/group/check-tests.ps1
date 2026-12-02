<#
.SYNOPSIS
  Chay `go test ./...` va so voi danh sach test loi SAN CO tren Windows.

.DESCRIPTION
  Mot so test goc cua croc loi tren Windows ngay ca khi chua sua gi (can quyen
  tao symlink, quyen file kieu Unix, script cai dat cho Linux...). Danh sach do
  nam trong docs/test-baseline-windows.txt.
  Script nay bao "OK" neu KHONG co test loi moi so voi danh sach do, tuc la
  nhom khong lam hong them test nao cua croc.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\scripts\group\check-tests.ps1
.EXAMPLE
  # Tao lai danh sach goc (chi lam tren code chua sua):
  powershell -ExecutionPolicy Bypass -File .\scripts\group\check-tests.ps1 -UpdateBaseline
#>
param([switch]$UpdateBaseline)

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
$baselineFile = Join-Path $repoRoot "docs\test-baseline-windows.txt"

Push-Location $repoRoot
try {
    Write-Host "Dang chay 'go test -count=1 ./...' (co the mat vai phut)..."
    # Goi qua cmd de gom ca stdout va stderr thanh chu thuong.
    $output = cmd /c "go test -count=1 ./... 2>&1"
} finally {
    Pop-Location
}

$failedTests = @($output | Select-String -Pattern '^\s*--- FAIL: (\S+)' |
        ForEach-Object { $_.Matches[0].Groups[1].Value } | Sort-Object -Unique)
$failedPackages = @($output | Select-String -Pattern '^FAIL\s+(\S+)' |
        ForEach-Object { "PKG " + $_.Matches[0].Groups[1].Value } | Sort-Object -Unique)
$current = @($failedTests) + @($failedPackages)

if ($UpdateBaseline) {
    $header = "# Test loi san co khi chay go test ./... tren Windows, truoc khi nhom sua code. Tao bang check-tests.ps1 -UpdateBaseline."
    (@($header) + $current) | Set-Content -Encoding ascii $baselineFile
    Write-Host "Da ghi $($current.Count) dong vao $baselineFile"
    exit 0
}

$baseline = @(Get-Content $baselineFile | Where-Object { $_ -and -not $_.StartsWith("#") })
$newFailures = @($current | Where-Object { $baseline -notcontains $_ })
$nowPassing = @($baseline | Where-Object { $current -notcontains $_ })

Write-Host ("Lan nay co {0} test loi, {1} package loi. Danh sach goc co {2} dong." -f `
        $failedTests.Count, $failedPackages.Count, $baseline.Count)
if ($nowPassing.Count -gt 0) {
    Write-Host "Co trong danh sach goc nhung lan nay khong loi (binh thuong, co the do test chap chon):"
    $nowPassing | ForEach-Object { Write-Host "  $_" }
}
if ($newFailures.Count -gt 0) {
    Write-Host "CO TEST LOI MOI so voi danh sach goc:" -ForegroundColor Red
    $newFailures | ForEach-Object { Write-Host "  $_" -ForegroundColor Red }
    exit 1
}
Write-Host "OK: khong co test loi moi so voi danh sach goc." -ForegroundColor Green
exit 0
