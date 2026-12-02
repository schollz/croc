<#
.SYNOPSIS
  Tao mot file du lieu ngau nhien de thu truyen (vi du 100 MB, 800 MB).

.DESCRIPTION
  Ghi tung khoi 1 MiB lay tu bo sinh so ngau nhien an toan, nen khong ton RAM.
  In ra SHA-256 cua file de so sanh voi ben nhan.

.EXAMPLE
  .\scripts\group\make-testfile.ps1 -SizeMB 100
  .\scripts\group\make-testfile.ps1 -SizeMB 800 -Path .\phim-gia.bin
#>
param(
    [int]$SizeMB = 100,
    [string]$Path = ""
)
$ErrorActionPreference = "Stop"
if ($Path -eq "") { $Path = ".\test-$($SizeMB)MB.bin" }
# Doi duong dan tuong doi thanh duong dan day du theo thu muc hien tai cua PowerShell.
$fullPath = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Path)

$rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
$buffer = New-Object byte[] (1MB)
$stream = [System.IO.File]::Create($fullPath)
try {
    for ($i = 1; $i -le $SizeMB; $i++) {
        $rng.GetBytes($buffer)
        $stream.Write($buffer, 0, $buffer.Length)
        if ($i % 50 -eq 0) { Write-Host "  da ghi $i / $SizeMB MB" }
    }
} finally {
    $stream.Close()
}
Write-Host "Da tao $fullPath ($SizeMB MB)" -ForegroundColor Green
Get-FileHash -Algorithm SHA256 $fullPath | Format-List Hash, Path
