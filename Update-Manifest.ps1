# Update-Manifest.ps1 - для владельца репозитория: обновляет версию в скрипте и пересчитывает version.json
# Использование: powershell -ExecutionPolicy Bypass -File Update-Manifest.ps1 -Version 1.0.1 -Notes "что изменилось"
param(
    [Parameter(Mandatory = $true)][string]$Version,
    [string]$Notes = ''
)
$ErrorActionPreference = 'Stop'
$base = $PSScriptRoot
[void][version]$Version

# 1. прописываем версию внутрь скрипта
$ctl = Join-Path $base 'scrcpy_ctl.ps1'
$text = [IO.File]::ReadAllText($ctl, [Text.Encoding]::UTF8)
$text = [regex]::Replace($text, "(\`$ScriptVersion\s*=\s*')[^']*'", "`${1}$Version'")
[IO.File]::WriteAllText($ctl, $text, (New-Object Text.UTF8Encoding($true)))

# 2. хеш по тексту без BOM и с LF (как считает скрипт на стороне пользователя)
function Get-CanonicalHash([string]$path) {
    $bytes = [IO.File]::ReadAllBytes($path)
    $s = [Text.Encoding]::UTF8.GetString($bytes).TrimStart([char]0xFEFF) -replace "`r`n", "`n"
    $h = [Security.Cryptography.SHA256]::Create().ComputeHash([Text.Encoding]::UTF8.GetBytes($s))
    return (($h | ForEach-Object { $_.ToString('x2') }) -join '')
}
$files = [ordered]@{ 'scrcpy_ctl.ps1' = (Get-CanonicalHash $ctl) }
$man = [ordered]@{ version = $Version; notes = $Notes; files = $files }
$man | ConvertTo-Json -Depth 4 | Set-Content -Path (Join-Path $base 'version.json') -Encoding UTF8

Write-Host "Готово: версия $Version, version.json обновлён."
Write-Host 'Теперь загрузите в репозиторий scrcpy_ctl.ps1 и version.json.'
