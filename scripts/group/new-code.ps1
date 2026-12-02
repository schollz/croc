<#
.SYNOPSIS
  In ra mot code croc ngau nhien dang 4 tu x 8 chu a-z (giong muc 6.3 cua brief).

.DESCRIPTION
  Dung cho cac bai thu tay o giai doan 0, de moi lan thu co mot room moi tren
  relay (code 4 tu: room tinh tu 2 tu dau, PAKE dung 2 tu sau - F2).
  Doc code cho may kia roi ca hai may cung dat:
      $env:CROC_SECRET = "<code vua in>"
#>
$letters = "abcdefghijklmnopqrstuvwxyz"
$rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
$bytes = New-Object byte[] 1
$words = @()
for ($w = 0; $w -lt 4; $w++) {
    $word = ""
    while ($word.Length -lt 8) {
        $rng.GetBytes($bytes)
        # Bo cac gia tri >= 234 de moi chu cai co xac suat bang nhau (234 = 9 * 26).
        if ($bytes[0] -lt 234) { $word += $letters[$bytes[0] % 26] }
    }
    $words += $word
}
$code = $words -join "-"
Write-Host $code
Write-Host ""
Write-Host "Tren CA HAI may chay:" -ForegroundColor Yellow
Write-Host "  `$env:CROC_SECRET = `"$code`""
