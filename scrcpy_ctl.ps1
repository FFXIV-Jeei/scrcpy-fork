# scrcpy_ctl.ps1 - контроллер scrcpy по Wi-Fi: автообновление, SSH-туннель, разблокировка, живая панель, автореконнект
# Настройки читаются из config.json (создаёт Install-Scrcpy.ps1)
param([switch]$NoSelfUpdate)

$ErrorActionPreference = 'Continue'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$ProgressPreference = 'SilentlyContinue'

# ===================== НАСТРОЙКИ (из config.json) =====================
$ScriptVersion = '1.0.1'
$ScriptPath = $PSCommandPath
$Base = $PSScriptRoot
$ConfigFile = Join-Path $Base 'config.json'
if (-not (Test-Path $ConfigFile)) {
    Write-Host 'Не найден config.json. Запустите Install-Scrcpy.bat (установщик).' -ForegroundColor Red
    exit 1
}
$Cfg = Get-Content $ConfigFile -Raw -Encoding UTF8 | ConvertFrom-Json
function Cfg-Get([string]$name, $default) {
    $v = $Cfg.PSObject.Properties[$name]
    if ($null -ne $v -and $null -ne $v.Value -and "$($v.Value)" -ne '') { return $v.Value }
    return $default
}
$DeviceIp   = [string](Cfg-Get 'DeviceIp' '')
$DevicePort = [int](Cfg-Get 'DevicePort' 5555)
$DeviceName = [string](Cfg-Get 'DeviceName' 'Android')
$RouterIp   = [string](Cfg-Get 'RouterIp' '')
$RouterUser = [string](Cfg-Get 'RouterUser' 'root')
$UseTunnel  = [bool](Cfg-Get 'UseTunnel' $false) -and [bool]$RouterIp
$ZapretExclude = [bool](Cfg-Get 'ZapretExclude' $false)
$AutoRoutes = [bool](Cfg-Get 'AddRoutes' $false)
$ScrcpyArgs = @((Cfg-Get 'ScrcpyArgs' '--keyboard=uhid') -split '\s+' | Where-Object { $_ })
$Swipe      = @((Cfg-Get 'Swipe' @(360, 1350, 360, 450, 250)) | ForEach-Object { [int]$_ })
$EnableAudio  = [bool](Cfg-Get 'EnableAudio' $false)
$SelfUpdate   = [bool](Cfg-Get 'SelfUpdate' $true)
$UpdateRepo   = [string](Cfg-Get 'UpdateRepo' 'FFXIV-Jeei/scrcpy-fork')
$UpdateBranch = [string](Cfg-Get 'UpdateBranch' 'main')
$ScrcpyRepo   = [string](Cfg-Get 'ScrcpyRepo' 'Genymobile/scrcpy')
$ScrcpyUpdate = [bool](Cfg-Get 'ScrcpyUpdate' $true)
$RouterKey  = "$env:USERPROFILE\.ssh\scrcpy_router_ed25519"   # ключ создаётся скриптом сам
$RouterCmd  = '[ -x /etc/init.d/zapret ] && /etc/init.d/zapret status 2>&1 || echo no-zapret; echo done'
$TunnelPort = 15555      # порт SSH-туннеля на ПК (если занят, берётся следующий свободный)
$ProxyPort  = 15556      # порт счётчика трафика на ПК (если занят, берётся следующий свободный)
if (-not $DeviceIp) {
    Write-Host 'В config.json не задан DeviceIp. Запустите установщик заново.' -ForegroundColor Red
    exit 1
}
# =====================================================

$Target  = "${DeviceIp}:${DevicePort}"   # адрес, на который подключается adb (потом заменится)
$Base    = $PSScriptRoot
$AppRoot = Join-Path $Base 'scrcpy'
$ScriptVerFile = Join-Path $Base '.script_version.txt'
$VerFile = Join-Path $Base '.scrcpy_version.txt'
$LogOut  = Join-Path $env:TEMP 'scrcpy_session_out.log'
$LogErr  = Join-Path $env:TEMP 'scrcpy_session_err.log'

function Unprotect-Pin([string]$enc) {
    if (-not $enc) { return '' }
    try {
        $sec = ConvertTo-SecureString $enc
        $b = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
        try { return [Runtime.InteropServices.Marshal]::PtrToStringBSTR($b) }
        finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($b) }
    } catch { return '' }
}
$Pin = Unprotect-Pin ([string](Cfg-Get 'PinEnc' ''))

# Миграция: старый открытый .phone_pin.txt -> зашифрованный PIN в config.json
$legacyPin = Join-Path $Base '.phone_pin.txt'
if (-not $Pin -and (Test-Path $legacyPin)) {
    $lp = (Get-Content $legacyPin -Raw).Trim()
    if ($lp) {
        $Pin = $lp
        try {
            $encLegacy = ConvertTo-SecureString $lp -AsPlainText -Force | ConvertFrom-SecureString
            $Cfg | Add-Member -NotePropertyName PinEnc -NotePropertyValue $encLegacy -Force
            $Cfg | ConvertTo-Json -Depth 4 | Set-Content -Path $ConfigFile -Encoding UTF8
            Remove-Item $legacyPin -Force
        } catch {}
    }
}

# ---------------- ПРОФИЛИ КАЧЕСТВА (меньше трафика = меньше лагов) ----------------
$QualFile = Join-Path $Base '.quality.txt'
$Profiles = @(
    @{ Name = 'Эконом';   Args = @('--max-size=1024', '--video-bit-rate=2M', '--max-fps=24', '--video-buffer=40', '--no-audio') },
    @{ Name = 'Баланс';   Args = @('--max-size=1280', '--video-bit-rate=4M', '--max-fps=30', '--video-buffer=20', '--no-audio') },
    @{ Name = 'Качество'; Args = @('--video-bit-rate=8M', '--max-fps=60', '--no-audio') }
)
$script:QualityIdx = 1
if (Test-Path $QualFile) {
    $q = (Get-Content $QualFile -Raw).Trim()
    if ($q -match '^\d+$' -and [int]$q -lt $Profiles.Count) { $script:QualityIdx = [int]$q }
}
$script:HelpText = $null

function Save-Quality { Set-Content -Path $QualFile -Value $script:QualityIdx -NoNewline }
function Get-QualityName { return $Profiles[$script:QualityIdx].Name }

# Передаём только те опции, которые эта версия scrcpy реально знает (иначе он не запустится)
function Get-QualityArgs {
    $list = @($Profiles[$script:QualityIdx].Args)
    if ($EnableAudio) { $list = @($list | Where-Object { $_ -ne '--no-audio' }) }
    if ($null -eq $script:HelpText) {
        try { $script:HelpText = (& $script:Scrcpy --help 2>&1 | Out-String) } catch { $script:HelpText = '' }
    }
    if (-not $script:HelpText) { return $list }
    $ok = @()
    $skipped = @()
    foreach ($a in $list) {
        $name = ($a -split '=')[0]
        if ($script:HelpText.Contains($name)) { $ok += $a } else { $skipped += $name }
    }
    if ($skipped.Count -gt 0) { Write-Host "  Эта версия scrcpy не знает опции: $($skipped -join ', ') (пропущены)" -ForegroundColor Yellow }
    return $ok
}

# Папка текущей версии: scrcpy\scrcpy-win64-vX.Y.Z (поддерживается и старая плоская раскладка)
function Get-AppDir {
    $tag = ''
    if (Test-Path $VerFile) { $tag = (Get-Content $VerFile -Raw).Trim() }
    if ($tag) {
        $d = Join-Path $AppRoot "scrcpy-win64-$tag"
        if (Test-Path (Join-Path $d 'scrcpy.exe')) { return $d }
    }
    if (-not (Test-Path $AppRoot)) { return $null }
    $f = Get-ChildItem -Path $AppRoot -Recurse -Filter 'scrcpy.exe' -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($f) { return $f.DirectoryName }
    return $null
}

function Find-Exe([string]$name) {
    $d = Get-AppDir
    if (-not $d) { return $null }
    $p = Join-Path $d $name
    if (Test-Path $p) { return $p }
    $f = Get-ChildItem -Path $d -Recurse -Filter $name -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($f) { return $f.FullName }
    return $null
}

# ---------------- ВСПОМОГАТЕЛЬНОЕ ----------------
function Invoke-RouterSsh([string]$cmd, [int]$timeout = 4) {
    $a = @('-i', $RouterKey, '-o', 'BatchMode=yes', '-o', "ConnectTimeout=$timeout",
           '-o', 'StrictHostKeyChecking=no', '-o', 'UserKnownHostsFile=NUL', '-o', 'LogLevel=ERROR',
           "$RouterUser@$RouterIp", $cmd)
    $out = & ssh @a 2>&1 | ForEach-Object { "$_" }
    $code = $LASTEXITCODE
    $lines = @($out | Where-Object { $_ -and $_.Trim() })
    return [pscustomobject]@{ Code = $code; Out = ($lines -join "`n").Trim(); Last = $(if ($lines.Count) { $lines[-1].Trim() } else { '' }) }
}

function Get-FreePort([int]$start) {
    for ($p = $start; $p -lt $start + 30; $p++) {
        try {
            $l = New-Object Net.Sockets.TcpListener([Net.IPAddress]::Loopback, $p)
            $l.Start(); $l.Stop()
            return $p
        } catch {}
    }
    return $start
}

function Remove-OrphanTunnels {
    try {
        $ids = @((Get-Process).Id)
        Get-CimInstance Win32_Process -Filter "Name='ssh.exe'" -ErrorAction SilentlyContinue |
            Where-Object { $_.CommandLine -like "*:${DeviceIp}:${DevicePort}*" -and ($ids -notcontains $_.ParentProcessId) } |
            ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
    } catch {}
}

function Test-OtherInstance {
    $parentPid = 0
    try { $parentPid = (Get-CimInstance Win32_Process -Filter "ProcessId=$PID" -ErrorAction Stop).ParentProcessId } catch {}
    $others = @()
    try {
        $others = @(Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" -ErrorAction SilentlyContinue |
            Where-Object { $_.ProcessId -ne $PID -and $_.ProcessId -ne $parentPid -and $_.CommandLine -like '*scrcpy_ctl.ps1*' })
    } catch { return }
    if ($others.Count -eq 0) { return }
    Write-Host "Найдена другая запущенная копия скрипта (PID: $(($others.ProcessId) -join ', ')). Она занимает порты и мешает." -ForegroundColor Yellow
    Write-Host 'Закрыть её? [Y] да / [N] нет'
    $k = [Console]::ReadKey($true)
    if ($k.Key -eq 'Y') {
        $others | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
        Start-Sleep -Milliseconds 800
        Write-Host '  Закрыто.'
    }
}

# ---------------- САМООБНОВЛЕНИЕ СКРИПТА (через GitHub) ----------------
function Get-Remote([string]$url) {
    $r = Invoke-WebRequest -Uri $url -UseBasicParsing -TimeoutSec 8 -Headers @{ 'User-Agent' = 'scrcpy-ctl'; 'Cache-Control' = 'no-cache' }
    return ,($r.RawContentStream.ToArray())
}

# Хеш считается по тексту без BOM и с переводами строк LF, поэтому не зависит от CRLF/LF на GitHub
function Get-CanonicalHash([byte[]]$bytes) {
    $text = [Text.Encoding]::UTF8.GetString($bytes).TrimStart([char]0xFEFF)
    $text = $text -replace "`r`n", "`n"
    $sha = [Security.Cryptography.SHA256]::Create()
    $h = $sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($text))
    return (($h | ForEach-Object { $_.ToString('x2') }) -join '')
}

function Write-Normalized([string]$path, [byte[]]$bytes) {
    $text = [Text.Encoding]::UTF8.GetString($bytes).TrimStart([char]0xFEFF)
    $text = $text -replace "`r?`n", "`r`n"
    [IO.File]::WriteAllText($path, $text, (New-Object Text.UTF8Encoding($true)))
}

function Update-Self {
    if (-not $SelfUpdate -or -not $UpdateRepo) { return }
    Write-Host '[0/4] Проверка обновлений скрипта...'
    $raw = "https://raw.githubusercontent.com/$UpdateRepo/$UpdateBranch"
    $stamp = [DateTime]::UtcNow.Ticks
    try {
        $mb = Get-Remote "$raw/version.json?t=$stamp"
        $man = ([Text.Encoding]::UTF8.GetString($mb)).TrimStart([char]0xFEFF) | ConvertFrom-Json
        $rv = [version]([string]$man.version)
    } catch {
        Write-Host "  Не удалось проверить обновления ($($_.Exception.Message)), пропускаю." -ForegroundColor Yellow
        return
    }
    $lv = [version]$ScriptVersion
    if (Test-Path $ScriptVerFile) {
        try { $sv = [version]((Get-Content $ScriptVerFile -Raw).Trim()); if ($sv -gt $lv) { $lv = $sv } } catch {}
    }
    if ($rv -le $lv) { Write-Host "  Версия скрипта актуальна ($lv)"; return }

    Write-Host "  Доступна версия $rv (у вас $lv). Обновляю..."
    if ($man.notes) { Write-Host "  Что нового: $($man.notes)" }
    $name = 'scrcpy_ctl.ps1'
    $want = ''
    if ($man.files -and $man.files.PSObject.Properties[$name]) { $want = ([string]$man.files.$name).ToLower() }
    if (-not $want) { Write-Host '  В version.json нет контрольной суммы, обновление отменено.' -ForegroundColor Yellow; return }
    try { $bytes = Get-Remote "$raw/${name}?t=$stamp" }
    catch { Write-Host "  Не удалось скачать $name ($($_.Exception.Message))." -ForegroundColor Yellow; return }
    if ((Get-CanonicalHash $bytes) -ne $want) {
        Write-Host '  Контрольная сумма не совпала (возможно, GitHub ещё обновляет кэш). Повторю при следующем запуске.' -ForegroundColor Yellow
        return
    }
    $stage = Join-Path $env:TEMP "scrcpy_ctl_upd_$stamp"
    New-Item -ItemType Directory $stage | Out-Null
    $tmp = Join-Path $stage $name
    Write-Normalized $tmp $bytes
    $errs = $null
    $toks = $null
    [void][System.Management.Automation.Language.Parser]::ParseFile($tmp, [ref]$toks, [ref]$errs)
    if ($errs -and $errs.Count -gt 0) {
        Write-Host '  Новая версия содержит синтаксическую ошибку, обновление отменено.' -ForegroundColor Red
        Remove-Item $stage -Recurse -Force -ErrorAction SilentlyContinue
        return
    }
    $dest = Join-Path $Base $name
    try {
        Copy-Item $dest "$dest.bak" -Force
        Copy-Item $tmp $dest -Force
    } catch {
        Write-Host "  Не удалось заменить файл: $($_.Exception.Message)" -ForegroundColor Red
        Remove-Item $stage -Recurse -Force -ErrorAction SilentlyContinue
        return
    }
    Remove-Item $stage -Recurse -Force -ErrorAction SilentlyContinue
    Set-Content -Path $ScriptVerFile -Value $rv.ToString()
    Write-Host "  Обновлено до $rv (прежняя версия сохранена как $name.bak). Перезапускаю..." -ForegroundColor Green
    & powershell -NoProfile -ExecutionPolicy Bypass -File $ScriptPath -NoSelfUpdate
    exit $LASTEXITCODE
}

# ---------------- АВТООБНОВЛЕНИЕ scrcpy ----------------
# Старая плоская раскладка (файлы прямо в scrcpy\) -> scrcpy\scrcpy-win64-<версия>\
function Migrate-ScrcpyLayout {
    $d = Get-AppDir
    if (-not $d -or $d -ne $AppRoot) { return }
    $tag = ''
    if (Test-Path $VerFile) { $tag = (Get-Content $VerFile -Raw).Trim() }
    if (-not $tag) { return }
    $dest = Join-Path $AppRoot "scrcpy-win64-$tag"
    try {
        Get-Process scrcpy, adb -ErrorAction SilentlyContinue | Stop-Process -Force
        Start-Sleep -Milliseconds 500
        New-Item -ItemType Directory $dest -Force | Out-Null
        Get-ChildItem $AppRoot -Force | Where-Object { $_.FullName -ne $dest } | Move-Item -Destination $dest -Force
        Write-Host "  Папка scrcpy названа по версии: scrcpy-win64-$tag" -ForegroundColor Green
    } catch {
        Write-Host "  Не удалось привести папку к версионной раскладке: $($_.Exception.Message)" -ForegroundColor Yellow
    }
}

function Update-Scrcpy {
    Write-Host '[1/4] Проверка обновлений scrcpy...'
    Migrate-ScrcpyLayout
    if (-not $ScrcpyUpdate -and (Find-Exe 'scrcpy.exe')) {
        Write-Host '  Автообновление scrcpy выключено (ScrcpyUpdate в config.json).'
        return
    }
    try {
        $rel = Invoke-RestMethod -Uri "https://api.github.com/repos/$ScrcpyRepo/releases/latest" `
            -Headers @{ 'User-Agent' = 'scrcpy-ctl' } -TimeoutSec 10
    } catch {
        Write-Host "  GitHub недоступен, пропускаю: $($_.Exception.Message)" -ForegroundColor Yellow
        return
    }
    $asset = $rel.assets | Where-Object { $_.name -like 'scrcpy-win64-*.zip' } | Select-Object -First 1
    if (-not $asset) { Write-Host '  В релизе нет win64-архива, пропускаю.' -ForegroundColor Yellow; return }

    $cur = ''
    if (Test-Path $VerFile) { $cur = (Get-Content $VerFile -Raw).Trim() }
    if ($cur -eq $rel.tag_name -and (Find-Exe 'scrcpy.exe')) {
        Write-Host "  Актуальная версия $cur"
        return
    }

    Write-Host "  Новая версия $($rel.tag_name) (текущая: '$cur'). Скачиваю..."
    $tmp = Join-Path $env:TEMP 'scrcpy_upd'
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    New-Item -ItemType Directory $tmp | Out-Null
    $zip = Join-Path $tmp 'scrcpy.zip'
    try {
        Invoke-WebRequest -Uri $asset.browser_download_url -OutFile $zip -Headers @{ 'User-Agent' = 'scrcpy-ctl' }
    } catch {
        Write-Host "  Ошибка скачивания: $($_.Exception.Message)" -ForegroundColor Yellow
        return
    }
    Get-Process scrcpy, adb -ErrorAction SilentlyContinue | Stop-Process -Force
    Start-Sleep 1
    Expand-Archive -Path $zip -DestinationPath (Join-Path $tmp 'x') -Force
    $inner = Get-ChildItem (Join-Path $tmp 'x') -Directory | Select-Object -First 1
    if ($inner) { $srcDir = $inner.FullName; $leaf = $inner.Name }
    else { $srcDir = Join-Path $tmp 'x'; $leaf = "scrcpy-win64-$($rel.tag_name)" }
    if (-not (Test-Path $AppRoot)) { New-Item -ItemType Directory $AppRoot | Out-Null }
    $dest = Join-Path $AppRoot $leaf
    if (Test-Path $dest) { Remove-Item $dest -Recurse -Force }
    Move-Item $srcDir $dest
    Set-Content -Path $VerFile -Value $rel.tag_name
    # убираем старые версии и остатки старой раскладки
    Get-ChildItem $AppRoot -Force | Where-Object { $_.FullName -ne $dest } | Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    Write-Host "  Обновлено до $($rel.tag_name): $leaf" -ForegroundColor Green
}

# ---------------- ПРОВЕРКА СРЕДСТВ ОБХОДА ----------------
function Check-Bypass {
    Write-Host '[2/4] Проверка средств обхода...'
    $names = 'winws', 'goodbyedpi', 'zapret', 'nekoray', 'nekobox', 'v2rayn', 'xray', 'sing-box', 'clash', 'clash-verge', 'hiddify'
    $found = Get-Process -ErrorAction SilentlyContinue |
        Where-Object { $names -contains $_.ProcessName } |
        Select-Object -ExpandProperty ProcessName -Unique
    if ($found) { Write-Host "  ПК, процессы: $($found -join ', ')" } else { Write-Host '  ПК, процессы обхода: не найдены' }
    try {
        $vpn = Get-NetAdapter -ErrorAction Stop |
            Where-Object { $_.Status -eq 'Up' -and $_.InterfaceDescription -match 'TAP|Wintun|WireGuard|TUN|VPN' }
        if ($vpn) { Write-Host "  ПК, VPN/TUN-адаптеры: $(($vpn.Name) -join ', ')" }
    } catch {}

    if (-not $UseTunnel) { return }
    if (-not (Get-Command ssh -ErrorAction SilentlyContinue)) {
        Write-Host '  OpenWrt: ssh не найден в PATH, проверка пропущена'
        return
    }
    if (-not (Test-Path $RouterKey)) { Write-Host '  OpenWrt: ключа ещё нет, проверка после настройки ключа.'; return }
    $r = Invoke-RouterSsh $RouterCmd 3
    if ($r.Code -eq 0) {
        $ans = (($r.Out -split "`n") | Where-Object { $_ -ne 'done' }) -join ' '
        Write-Host "  OpenWrt ${RouterIp}: SSH ок. Ответ: $ans"
    } else {
        Write-Host "  OpenWrt ${RouterIp}: SSH недоступен по ключу" -ForegroundColor Yellow
    }
}

# ---------------- БЕЗОПАСНЫЙ ПУТЬ К ТЕЛЕФОНУ ----------------
$script:TunnelProc = $null
$script:UseTunnelActive = $false
$script:TunnelRetryAt = [datetime]::MinValue
$script:ProxyOk = $false
$script:TunnelPortUsed = $TunnelPort
$script:ProxyPortUsed = $ProxyPort

function Test-Admin {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    return (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Test-LocalPort([int]$port) {
    try {
        $c = New-Object Net.Sockets.TcpClient
        $r = $c.BeginConnect('127.0.0.1', $port, $null, $null)
        $ok = $r.AsyncWaitHandle.WaitOne(500)
        if ($ok) { $c.EndConnect($r) }
        $c.Close()
        return $ok
    } catch { return $false }
}

function Add-LocalBypass {
    $mask = $DeviceIp -replace '\.\d+$', '.*'
    $ifc = Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress -like $mask } | Select-Object -First 1
    if (-not $ifc) { Write-Host '  Не нашёл интерфейс в подсети телефона, маршруты пропущены.' -ForegroundColor Yellow; return }
    $need = @()
    foreach ($ip in (@($DeviceIp, $RouterIp) | Where-Object { $_ })) {
        if (-not (Get-NetRoute -DestinationPrefix "$ip/32" -ErrorAction SilentlyContinue)) { $need += $ip }
    }
    if ($need.Count -eq 0) { Write-Host '  Маршруты в обход VPN/TUN уже установлены.'; return }

    $errFile = Join-Path $env:TEMP 'scrcpy_route_err.txt'
    Remove-Item $errFile -ErrorAction SilentlyContinue
    $cmd = ($need | ForEach-Object {
        "foreach (`$s in 'ActiveStore','PersistentStore') { try { New-NetRoute -DestinationPrefix '$_/32' -InterfaceIndex $($ifc.InterfaceIndex) -NextHop '0.0.0.0' -RouteMetric 1 -PolicyStore `$s -ErrorAction Stop | Out-Null } catch { Add-Content -Path '$errFile' -Value (`$s + ': ' + `$_.Exception.Message) } }"
    }) -join '; '

    if (Test-Admin) {
        try { Invoke-Expression $cmd } catch { Write-Host "  Не удалось добавить маршруты: $($_.Exception.Message)" -ForegroundColor Yellow }
    } elseif ($AutoRoutes) {
        Write-Host '  Нужны права администратора для маршрутов в обход VPN (один раз). Сейчас появится запрос UAC...'
        try {
            $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($cmd))
            Start-Process powershell -Verb RunAs -WindowStyle Hidden -Wait -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', $enc)
        } catch {
            Write-Host '  UAC отклонён, маршруты пропущены.' -ForegroundColor Yellow
            return
        }
    } else {
        Write-Host '  Маршруты в обход VPN не установлены (AutoRoutes выключен, нужны права администратора).' -ForegroundColor Yellow
        return
    }

    $left = @($need | Where-Object { -not (Get-NetRoute -DestinationPrefix "$_/32" -ErrorAction SilentlyContinue) })
    if ($left.Count -eq 0) { Write-Host "  Маршруты в обход VPN/TUN для $($need -join ', ') установлены (интерфейс $($ifc.InterfaceAlias))." -ForegroundColor Green }
    else {
        Write-Host "  Не удалось установить маршруты для: $($left -join ', ')" -ForegroundColor Yellow
        if (Test-Path $errFile) { Get-Content $errFile | ForEach-Object { Write-Host "    $_" -ForegroundColor Yellow } }
        else { Write-Host '    Ошибок нет в журнале: возможно, запрос UAC был закрыт или отклонён.' -ForegroundColor Yellow }
    }
}

function Setup-RouterKey {
    if (Test-Path $RouterKey) { return $true }
    if (-not (Get-Command ssh-keygen -ErrorAction SilentlyContinue)) {
        Write-Host '  ssh-keygen не найден (включите компонент "Клиент OpenSSH" в Windows).' -ForegroundColor Yellow
        return $false
    }
    $dir = Split-Path $RouterKey
    if (-not (Test-Path $dir)) { New-Item -ItemType Directory $dir | Out-Null }
    Write-Host '  Создаю SSH-ключ для роутера (один раз)...'
    & ssh-keygen -q -t ed25519 -N '""' -f $RouterKey
    if (-not (Test-Path "$RouterKey.pub")) { Write-Host '  Не удалось создать ключ.' -ForegroundColor Red; return $false }
    $pub = Get-Content "$RouterKey.pub" -Raw
    Write-Host "  Сейчас SSH спросит пароль root от роутера $RouterIp ОДИН раз. Пароль нигде не сохраняется, на роутер ставится только публичный ключ."
    $remote = 'mkdir -p /etc/dropbear && cat >> /etc/dropbear/authorized_keys && chmod 600 /etc/dropbear/authorized_keys'
    $pub | & ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=NUL -o LogLevel=ERROR "$RouterUser@$RouterIp" $remote
    $chk = Invoke-RouterSsh 'echo ok'
    if ($chk.Code -ne 0) {
        Write-Host '  Ключ не встал автоматически. Вставьте содержимое файла ниже в LuCI: System, Administration, SSH-Keys:' -ForegroundColor Yellow
        Write-Host "  $RouterKey.pub"
        Remove-Item $RouterKey -ErrorAction SilentlyContinue
        return $false
    }
    Write-Host '  Вход по ключу работает.' -ForegroundColor Green
    return $true
}

function Set-RouterZapretExclude {
    $subnet = $DeviceIp -replace '\.\d+$', '.0/24'
    $cmd = '[ -d /opt/zapret/ipset ] || { echo no-zapret-dir; exit 0; }; f=/opt/zapret/ipset/zapret-ip-exclude.txt; grep -qx SUBNET $f 2>/dev/null && { echo already; exit 0; }; echo SUBNET >> $f; /etc/init.d/zapret restart >/dev/null 2>&1; echo added'
    $cmd = $cmd.Replace('SUBNET', $subnet)
    $r = Invoke-RouterSsh $cmd
    switch ($r.Last) {
        'added'         { Write-Host "  zapret на роутере: подсеть $subnet добавлена в исключения, сервис перезапущен." -ForegroundColor Green }
        'already'       { Write-Host "  zapret на роутере: подсеть $subnet уже в исключениях." }
        'no-zapret-dir' { Write-Host '  zapret на роутере: каталог /opt/zapret/ipset не найден, пропускаю (проверьте путь вручную).' -ForegroundColor Yellow }
        default         { Write-Host "  zapret на роутере: не удалось изменить ($($r.Out))" -ForegroundColor Yellow }
    }
}

function Stop-Tunnel {
    if ($script:TunnelProc -and -not $script:TunnelProc.HasExited) {
        try { $script:TunnelProc.Kill() } catch {}
    }
}

function Start-Tunnel {
    Stop-Tunnel
    $a = @('-N', '-L', "127.0.0.1:$($script:TunnelPortUsed):${DeviceIp}:${DevicePort}",
           '-o', 'ExitOnForwardFailure=yes', '-o', 'ServerAliveInterval=5', '-o', 'ServerAliveCountMax=2',
           '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=no', '-o', 'UserKnownHostsFile=NUL',
           '-i', "`"$RouterKey`"", "$RouterUser@$RouterIp")
    $script:TunnelProc = Start-Process -FilePath ssh -ArgumentList $a -WindowStyle Hidden -PassThru
    for ($i = 0; $i -lt 30; $i++) {
        if ($script:TunnelProc.HasExited) { return $false }
        if (Test-LocalPort $script:TunnelPortUsed) { return $true }
        Start-Sleep -Milliseconds 200
    }
    return $false
}

function Ensure-Tunnel {
    if (-not $script:UseTunnelActive) { return }
    if ($script:TunnelProc -and -not $script:TunnelProc.HasExited) { return }
    if ((Get-Date) -lt $script:TunnelRetryAt) { return }
    $script:TunnelRetryAt = (Get-Date).AddSeconds(5)
    Clear-Panel
    Write-Host '[TUNNEL] Туннель упал, перезапускаю...' -ForegroundColor Yellow
    if (Start-Tunnel) {
        $null = Connect-Adb
        Write-Host '[TUNNEL] Восстановлен.' -ForegroundColor Green
    } else {
        Write-Host '[TUNNEL] Не удалось поднять, повтор через 5 сек.' -ForegroundColor Red
    }
}

function Get-TunnelText {
    if (-not $script:UseTunnelActive) { return 'нет (прямое)' }
    if ($script:TunnelProc -and -not $script:TunnelProc.HasExited) { return "SSH через $RouterIp" }
    return 'упал'
}

function Setup-SecurePath {
    Write-Host '[3/4] Безопасный путь к телефону...'
    Remove-OrphanTunnels
    if ($AutoRoutes) { Add-LocalBypass }
    if (-not $UseTunnel) { Write-Host '  Прямое подключение (без туннеля).'; return }
    if (-not (Get-Command ssh -ErrorAction SilentlyContinue)) { Write-Host '  ssh не найден, туннель пропущен.' -ForegroundColor Yellow; return }
    if (-not (Setup-RouterKey)) { Write-Host '  Работаю без туннеля, напрямую.' -ForegroundColor Yellow; return }
    if ($ZapretExclude) { Set-RouterZapretExclude }
    if (-not $UseTunnel) { return }
    $script:TunnelPortUsed = Get-FreePort $TunnelPort
    if (Start-Tunnel) {
        $script:Target = "127.0.0.1:$($script:TunnelPortUsed)"
        $script:UseTunnelActive = $true
        Write-Host "  SSH-туннель поднят: 127.0.0.1:$($script:TunnelPortUsed) -> ${DeviceIp}:${DevicePort} через $RouterIp" -ForegroundColor Green
    } else {
        Write-Host '  Туннель поднять не удалось, работаю напрямую.' -ForegroundColor Yellow
    }
}

# ---------------- СЧЁТЧИК ТРАФИКА ADB (прокси на C#) ----------------
function Start-ByteProxy {
    $code = @'
using System;
using System.Net;
using System.Net.Sockets;
using System.Threading;
public class ByteProxy {
    public static long Down = 0;
    public static long Up = 0;
    public static volatile int Rtt = -1;
    public static int Seq = 0;
    static TcpListener L;
    static void WriteInt(byte[] b, int off, int v) {
        b[off] = (byte)v; b[off + 1] = (byte)(v >> 8); b[off + 2] = (byte)(v >> 16); b[off + 3] = (byte)(v >> 24);
    }
    static byte[] Cnxn() {
        byte[] payload = System.Text.Encoding.ASCII.GetBytes("host::\0");
        byte[] all = new byte[24 + payload.Length];
        int sum = 0;
        foreach (byte x in payload) sum += x;
        WriteInt(all, 0, 0x4e584e43);
        WriteInt(all, 4, 0x01000000);
        WriteInt(all, 8, 4096);
        WriteInt(all, 12, payload.Length);
        WriteInt(all, 16, sum);
        WriteInt(all, 20, unchecked((int)(0x4e584e43u ^ 0xffffffffu)));
        Array.Copy(payload, 0, all, 24, payload.Length);
        return all;
    }
    public static void StartProbe(string host, int port) {
        Thread t = new Thread(delegate() { ProbeLoop(host, port); });
        t.IsBackground = true;
        t.Start();
    }
    static void ProbeLoop(string host, int port) {
        byte[] msg = Cnxn();
        byte[] buf = new byte[4096];
        while (true) {
            TcpClient c = null;
            try {
                c = new TcpClient();
                c.NoDelay = true;
                c.ReceiveTimeout = 1500;
                c.SendTimeout = 1500;
                c.Connect(host, port);
                NetworkStream ns = c.GetStream();
                ns.Write(msg, 0, msg.Length);
                ns.Read(buf, 0, buf.Length);
                Thread.Sleep(50);
                while (ns.DataAvailable) ns.Read(buf, 0, buf.Length);
                while (true) {
                    Thread.Sleep(400);
                    System.Diagnostics.Stopwatch sw = System.Diagnostics.Stopwatch.StartNew();
                    ns.Write(msg, 0, msg.Length);
                    int n = ns.Read(buf, 0, buf.Length);
                    sw.Stop();
                    if (n <= 0) break;
                    Rtt = (int)Math.Max(1, Math.Round(sw.Elapsed.TotalMilliseconds));
                    Interlocked.Increment(ref Seq);
                    Thread.Sleep(30);
                    while (ns.DataAvailable) ns.Read(buf, 0, buf.Length);
                }
            } catch { }
            finally { try { if (c != null) c.Close(); } catch { } }
            Rtt = -1;
            Interlocked.Increment(ref Seq);
            Thread.Sleep(1000);
        }
    }
    public static void Start(int listenPort, string host, int port) {
        L = new TcpListener(IPAddress.Loopback, listenPort);
        L.Start();
        Thread t = new Thread(delegate() {
            while (true) {
                TcpClient c;
                try { c = L.AcceptTcpClient(); } catch { return; }
                ThreadPool.QueueUserWorkItem(delegate(object o) { Handle(c, host, port); });
            }
        });
        t.IsBackground = true;
        t.Start();
    }
    static void Handle(TcpClient c, string host, int port) {
        TcpClient s = null;
        try {
            s = new TcpClient();
            s.NoDelay = true;
            c.NoDelay = true;
            s.Connect(host, port);
            TcpClient sc = s;
            Thread a = new Thread(delegate() { Pipe(c, sc, false); });
            Thread b = new Thread(delegate() { Pipe(sc, c, true); });
            a.IsBackground = true;
            b.IsBackground = true;
            a.Start();
            b.Start();
            a.Join();
            b.Join();
        } catch { }
        finally {
            try { c.Close(); } catch { }
            try { if (s != null) s.Close(); } catch { }
        }
    }
    static void Pipe(TcpClient from, TcpClient to, bool down) {
        byte[] buf = new byte[65536];
        try {
            NetworkStream fs = from.GetStream();
            NetworkStream ts = to.GetStream();
            int n;
            while ((n = fs.Read(buf, 0, buf.Length)) > 0) {
                ts.Write(buf, 0, n);
                if (down) Interlocked.Add(ref Down, n); else Interlocked.Add(ref Up, n);
            }
        } catch { }
        try { to.Client.Shutdown(SocketShutdown.Send); } catch { }
    }
}
'@
    try {
        if (-not ('ByteProxy' -as [type])) { Add-Type -TypeDefinition $code -Language CSharp }
        if ($script:UseTunnelActive) { $h = '127.0.0.1'; $p = $script:TunnelPortUsed } else { $h = $DeviceIp; $p = $DevicePort }
        $script:ProxyPortUsed = Get-FreePort $ProxyPort
        [ByteProxy]::Start($script:ProxyPortUsed, $h, $p)
        [ByteProxy]::StartProbe($h, $p)
        $script:PingMode = 'ADB'
        $script:ProxyOk = $true
        $script:Target = "127.0.0.1:$($script:ProxyPortUsed)"
        Write-Host "  Счётчик трафика ADB: 127.0.0.1:$($script:ProxyPortUsed) -> ${h}:${p}"
    } catch {
        $script:ProxyOk = $false
        Write-Host "  Счётчик трафика недоступен ($($_.Exception.Message)), скорость будет n/a." -ForegroundColor Yellow
    }
}

# ---------------- ADB ----------------
function Connect-Adb { & $script:Adb connect $Target 2>&1 | Out-String }
function Adb-Shell { & $script:Adb -s $Target shell @args 2>&1 | Out-Null }

function Adb-Out { & $script:Adb -s $Target shell @args 2>&1 | ForEach-Object { "$_" } }

# Определяем (по возможности), заблокирован ли экран, чтобы не вводить PIN в открытый телефон
function Get-LockState {
    $txt = (Adb-Out 'dumpsys window | grep -e mDreamingLockscreen -e isKeyguardShowing -e mShowingLockscreen; dumpsys power | grep -e mWakefulness=') -join ' '
    if ($txt -match 'mWakefulness=(Asleep|Dozing)') { return 'locked' }
    if ($txt -match '(isKeyguardShowing|mShowingLockscreen)=true') { return 'locked' }
    if ($txt -match '(isKeyguardShowing|mShowingLockscreen)=false') { return 'unlocked' }
    if ($txt -match 'mDreamingLockscreen=true') { return 'locked' }
    return 'unknown'
}

function Unlock-Phone([switch]$Quiet) {
    if (-not $Quiet) { Write-Host ("Разблокировка (PIN: " + ('*' * $Pin.Length) + ')...') }
    $null = Connect-Adb
    if ((Get-LockState) -eq 'unlocked') {
        Write-Host '  Телефон уже разблокирован.' -ForegroundColor Green
        return 'already'
    }
    Adb-Shell input keyevent KEYCODE_WAKEUP
    Start-Sleep -Milliseconds 800
    Adb-Shell input swipe $Swipe[0] $Swipe[1] $Swipe[2] $Swipe[3] $Swipe[4]
    Start-Sleep -Milliseconds 800
    if ($Pin) {
        Adb-Shell input text $Pin
        Start-Sleep -Milliseconds 500
        Adb-Shell input keyevent 66
    } else {
        Write-Host '  PIN не задан: выполнены только пробуждение и свайп (меню P - задать PIN).' -ForegroundColor Yellow
    }
    Start-Sleep -Seconds 1
    return 'done'
}

function Unlock-InSession {
    Clear-Panel
    Write-Host '[UNLOCK] Разблокирую телефон...' -ForegroundColor Cyan
    $r = Unlock-Phone -Quiet
    if ($r -eq 'done') { Write-Host '[UNLOCK] Готово.' -ForegroundColor Green }
}

function Next-Quality {
    $script:QualityIdx = ($script:QualityIdx + 1) % $Profiles.Count
    Save-Quality
    Clear-Panel
    Write-Host "[PROFILE] Профиль: $(Get-QualityName). Перезапускаю scrcpy..." -ForegroundColor Cyan
}

# ---------------- ЖИВАЯ ПАНЕЛЬ (как в играх) ----------------
$script:Clock = [System.Diagnostics.Stopwatch]::StartNew()
$script:PingObj = New-Object System.Net.NetworkInformation.Ping
$script:PingTask = $null
$script:TcpTask = $null
$script:TcpClient = $null
$script:TcpSw = $null
$script:PingMode = 'ICMP'
$script:IcmpFails = 0
$script:ProbeSeq = 0
$script:NextPing = 0.0
$script:Samples = New-Object System.Collections.ArrayList
$script:PingMs = $null
$script:Jitter = 0
$script:Loss = 0
$script:PrevDown = 0L
$script:PrevUp = 0L
$script:PrevT = 0.0
$script:DownBps = 0.0
$script:UpBps = 0.0
$script:PanelDrawn = $false
$script:PanelTop = 0
$PanelH = 7
$PanelW = 56

function Reset-Panel {
    $script:PanelDrawn = $false
    $script:Samples.Clear()
    $script:PingTask = $null
    $script:TcpTask = $null
    $script:PrevT = 0.0
    $script:PrevDown = 0L
    $script:PrevUp = 0L
    $script:DownBps = 0.0
    $script:UpBps = 0.0
}

function Add-Sample($ms) {
    [void]$script:Samples.Add($ms)
    while ($script:Samples.Count -gt 30) { $script:Samples.RemoveAt(0) }
    $script:PingMs = $ms
    $lost = 0; $diffs = @(); $prev = $null
    foreach ($s in $script:Samples) {
        if ($null -eq $s) { $lost++; $prev = $null }
        else {
            if ($null -ne $prev) { $diffs += [math]::Abs($s - $prev) }
            $prev = $s
        }
    }
    $script:Loss = [math]::Round(100.0 * $lost / $script:Samples.Count)
    if ($diffs.Count -gt 0) { $script:Jitter = [math]::Round(($diffs | Measure-Object -Average).Average) } else { $script:Jitter = 0 }
    if ($script:PingMode -eq 'ICMP') {
        if ($null -eq $ms) { $script:IcmpFails++ } else { $script:IcmpFails = 0 }
        if ($script:IcmpFails -ge 6) { $script:PingMode = 'TCP'; $script:Samples.Clear() }
    }
}

function Update-Net {
    $now = $script:Clock.Elapsed.TotalSeconds
    if ($script:PingMode -eq 'ADB') {
        $seq = [ByteProxy]::Seq
        if ($seq -ne $script:ProbeSeq) {
            $script:ProbeSeq = $seq
            $r = [ByteProxy]::Rtt
            if ($r -ge 0) { Add-Sample $r } else { Add-Sample $null }
        }
    } elseif ($script:PingMode -eq 'ICMP') {
        if ($script:PingTask -and $script:PingTask.IsCompleted) {
            $ms = $null
            try { $r = $script:PingTask.Result; if ($r.Status -eq 'Success') { $ms = [int]$r.RoundtripTime } } catch {}
            $script:PingTask = $null
            Add-Sample $ms
        }
        if (-not $script:PingTask -and $now -ge $script:NextPing) {
            try { $script:PingTask = $script:PingObj.SendPingAsync($DeviceIp, 1000) } catch { $script:PingTask = $null }
            $script:NextPing = $now + 0.4
        }
    } else {
        if ($script:TcpTask) {
            if ($script:TcpTask.IsCompleted) {
                $ms = $null
                if ($script:TcpTask.Status -eq 'RanToCompletion') { $ms = [int][math]::Round($script:TcpSw.Elapsed.TotalMilliseconds) }
                try { $script:TcpClient.Close() } catch {}
                $script:TcpTask = $null
                Add-Sample $ms
            } elseif ($script:TcpSw.ElapsedMilliseconds -gt 1200) {
                try { $script:TcpClient.Close() } catch {}
                $script:TcpTask = $null
                Add-Sample $null
            }
        }
        if (-not $script:TcpTask -and $now -ge $script:NextPing) {
            $script:TcpClient = New-Object Net.Sockets.TcpClient
            $script:TcpSw = [System.Diagnostics.Stopwatch]::StartNew()
            try { $script:TcpTask = $script:TcpClient.ConnectAsync($DeviceIp, $DevicePort) } catch { $script:TcpTask = $null }
            $script:NextPing = $now + 0.4
        }
    }
    # скорость ADB по байтам через прокси
    if ($script:ProxyOk) {
        $dt = $now - $script:PrevT
        if ($script:PrevT -eq 0.0) {
            $script:PrevDown = [ByteProxy]::Down; $script:PrevUp = [ByteProxy]::Up; $script:PrevT = $now
        } elseif ($dt -ge 0.5) {
            $d = [ByteProxy]::Down; $u = [ByteProxy]::Up
            $script:DownBps = ($d - $script:PrevDown) / $dt
            $script:UpBps = ($u - $script:PrevUp) / $dt
            $script:PrevDown = $d; $script:PrevUp = $u; $script:PrevT = $now
        }
    }
}

function Fmt-Num([double]$v, [int]$dec) {
    return [string]::Format([Globalization.CultureInfo]::GetCultureInfo('ru-RU'), "{0:N$dec}", $v)
}

function Fmt-Rate([double]$bps) {
    if ($bps -ge 1MB) { return ((Fmt-Num ($bps / 1MB) 1) + ' МБ/с') }
    if ($bps -ge 1KB) { return ((Fmt-Num ($bps / 1KB) 0) + ' КБ/с') }
    return '0 КБ/с'
}

function Panel-Line([int]$row, [string]$text, [string]$color) {
    [Console]::SetCursorPosition(0, $script:PanelTop + $row)
    Write-Host $text.PadRight($PanelW) -NoNewline -ForegroundColor $color
}

function Draw-Panel {
    if (-not $script:PanelDrawn) {
        for ($i = 0; $i -lt $PanelH; $i++) { [Console]::WriteLine() }
        $script:PanelTop = [Console]::CursorTop - $PanelH
        if ($script:PanelTop -lt 0) { $script:PanelTop = 0 }
        $script:PanelDrawn = $true
    }
    if ($null -eq $script:PingMs) { $pt = 'TIMEOUT'; $pc = 'Red' }
    else {
        $pt = "$($script:PingMs) ms"
        if ($script:PingMs -lt 50) { $pc = 'Green' } elseif ($script:PingMs -lt 100) { $pc = 'Yellow' } else { $pc = 'Red' }
    }
    if ($script:ProxyOk) {
        $dl = "↓ $(Fmt-Rate $script:DownBps)"
        $ul = "↑ $(Fmt-Rate $script:UpBps)"
    } else { $dl = '↓ n/a'; $ul = '↑ n/a' }
    $lc = 'Green'
    if ($script:Loss -ge 20) { $lc = 'Red' } elseif ($script:Loss -gt 0) { $lc = 'Yellow' }
    $inner = $PanelW - 2
    $title = " SCRCPY LIVE [$($script:PingMode)] "
    Panel-Line 0 ('┌' + $title + ('─' * ($inner - $title.Length)) + '┐') 'DarkGray'
    Panel-Line 1 ("│ Пинг: $pt".PadRight($PanelW - 1) + '│') $pc
    Panel-Line 2 ("│ $dl    $ul".PadRight($PanelW - 1) + '│') 'Cyan'
    Panel-Line 3 ("│ Потери: $($script:Loss)%   Джиттер: $($script:Jitter) ms".PadRight($PanelW - 1) + '│') $lc
    Panel-Line 4 ("│ Туннель: $(Get-TunnelText) | Профиль: $(Get-QualityName)".PadRight($PanelW - 1) + '│') 'Gray'
    Panel-Line 5 ("│ [U] разблокировать   [Q] качество   [X] стоп".PadRight($PanelW - 1) + '│') 'White'
    Panel-Line 6 ('└' + ('─' * ($PanelW - 2)) + '┘') 'DarkGray'
    [Console]::SetCursorPosition(0, $script:PanelTop)
}

function Clear-Panel {
    if ($script:PanelDrawn) {
        for ($i = 0; $i -lt $PanelH; $i++) {
            [Console]::SetCursorPosition(0, $script:PanelTop + $i)
            [Console]::Write(' ' * $PanelW)
        }
        [Console]::SetCursorPosition(0, $script:PanelTop)
        $script:PanelDrawn = $false
    }
}

function Open-Tail([string]$path) {
    $fs = [System.IO.File]::Open($path, 'Open', 'Read', 'ReadWrite')
    return New-Object System.IO.StreamReader($fs, [System.Text.Encoding]::UTF8)
}

function Pump-Log($reader, $sb) {
    $buf = New-Object char[] 4096
    while ($true) {
        $n = $reader.Read($buf, 0, $buf.Length)
        if ($n -le 0) { break }
        [void]$sb.Append($buf, 0, $n)
        $text = $sb.ToString()
        $idx = $text.LastIndexOf("`n")
        if ($idx -ge 0) {
            $complete = $text.Substring(0, $idx)
            [void]$sb.Clear()
            [void]$sb.Append($text.Substring($idx + 1))
            Clear-Panel
            foreach ($l in ($complete -split "`r?`n")) { [Console]::WriteLine($l) }
        }
    }
}

function Flush-Log($sb) {
    if ($sb.Length -gt 0) {
        Clear-Panel
        [Console]::WriteLine($sb.ToString().TrimEnd())
        [void]$sb.Clear()
    }
}

# ---------------- СЕССИЯ scrcpy + watchdog ----------------
function Start-Session {
    Reset-Panel
    $fails = 0
    $stop = $false
    $restart = $false
    while (-not $stop) {
        $null = Connect-Adb
        Remove-Item $LogOut, $LogErr -ErrorAction SilentlyContinue
        $qa = @(Get-QualityArgs)
        Write-Host "[PROFILE] $(Get-QualityName): $($qa -join ' ')" -ForegroundColor DarkGray
        $t0 = Get-Date
        $proc = Start-Process -FilePath $script:Scrcpy -ArgumentList (@('-s', $Target) + $ScrcpyArgs + $qa) `
            -PassThru -NoNewWindow -RedirectStandardOutput $LogOut -RedirectStandardError $LogErr
        $null = $proc.Handle
        for ($i = 0; $i -lt 20 -and -not ((Test-Path $LogOut) -and (Test-Path $LogErr)); $i++) { Start-Sleep -Milliseconds 100 }
        $sbOut = New-Object System.Text.StringBuilder
        $sbErr = New-Object System.Text.StringBuilder
        $rOut = Open-Tail $LogOut
        $rErr = Open-Tail $LogErr

        while (-not $proc.HasExited) {
            while ([Console]::KeyAvailable) {
                $k = [Console]::ReadKey($true)
                if ($k.Key -eq 'X') {
                    $stop = $true
                    try { $proc.Kill() } catch {}
                } elseif ($k.Key -eq 'U') {
                    Unlock-InSession
                } elseif ($k.Key -eq 'Q') {
                    Next-Quality
                    $restart = $true
                    try { $proc.Kill() } catch {}
                }
            }
            Pump-Log $rOut $sbOut
            Pump-Log $rErr $sbErr
            Ensure-Tunnel
            Update-Net
            Draw-Panel
            Start-Sleep -Milliseconds 200
        }
        $proc.WaitForExit()
        Start-Sleep -Milliseconds 300
        Pump-Log $rOut $sbOut
        Pump-Log $rErr $sbErr
        Flush-Log $sbOut
        Flush-Log $sbErr
        Clear-Panel
        $rOut.Dispose(); $rErr.Dispose()

        if ($stop) { break }
        if ($restart) { $restart = $false; continue }
        $code = $proc.ExitCode
        $lived = ((Get-Date) - $t0).TotalSeconds
        if ($code -eq 0) { Write-Host 'Окно scrcpy закрыто.'; break }

        if ($lived -lt 4) { $fails++ } else { $fails = 0 }
        if ($fails -ge 3) {
            Write-Host '[WATCHDOG] scrcpy 3 раза подряд падает сразу после запуска. Причина выше в логе.' -ForegroundColor Red
            Write-Host "  Проверьте: порт $DevicePort на телефоне, туннель, экран разблокирован."
            break
        }
        Write-Host "[WATCHDOG] Связь потеряна (код $code). Переподключение через 3 сек... [X] отмена" -ForegroundColor Yellow
        for ($i = 0; $i -lt 30; $i++) {
            if ([Console]::KeyAvailable -and ([Console]::ReadKey($true)).Key -eq 'X') { $stop = $true; break }
            Start-Sleep -Milliseconds 100
        }
        & $script:Adb disconnect $Target 2>&1 | Out-Null
    }
    Clear-Panel
    $script:PanelDrawn = $false
    Write-Host 'Нажмите любую клавишу для возврата в меню...'
    $null = [Console]::ReadKey($true)
}

# ---------------- СТАРТ ----------------
if (-not $NoSelfUpdate) { Update-Self }
Test-OtherInstance
Update-Scrcpy
Check-Bypass
Setup-SecurePath

$script:Adb = Find-Exe 'adb.exe'
$script:Scrcpy = Find-Exe 'scrcpy.exe'
if (-not $script:Adb -or -not $script:Scrcpy) {
    Write-Host "Не найдены adb.exe / scrcpy.exe в $AppRoot (скачивание не удалось?)" -ForegroundColor Red
    Stop-Tunnel
    exit 1
}

Start-ByteProxy
Write-Host "[4/4] Подключение ADB к $Target..."
Write-Host ('  ' + (Connect-Adb).Trim())
Start-Sleep -Seconds 2

# ---------------- МЕНЮ ----------------
try {
while ($true) {
    Clear-Host
    $ver = ''
    if (Test-Path $VerFile) { $ver = (Get-Content $VerFile -Raw).Trim() }
    Write-Host '============================================================================'
    Write-Host "$DeviceName ($Target) | Туннель: $(Get-TunnelText) | scrcpy $ver | скрипт $ScriptVersion"
    Write-Host '============================================================================'
    Write-Host '[U / Г] Разблокировать и запустить scrcpy + живая панель'
    Write-Host '[S / Ы] Просто запустить scrcpy + живая панель (телефон уже разблокирован)'
    Write-Host "[Q / Й] Качество картинки: $(Get-QualityName) (нажмите, чтобы переключить)"
    Write-Host '[R / К] Переподключить ADB по Wi-Fi'
    Write-Host '[P / З] Изменить PIN для разблокировки'
    Write-Host 'Во время подключения: [U] разблокировать телефон, [Q] сменить качество, [X] остановить'
    Write-Host '============================================================================'
    $k = [Console]::ReadKey($true)
    switch ($k.Key) {
        'U' { $null = Unlock-Phone; Clear-Host; Write-Host 'scrcpy запущен. В этом окне: [U] разблокировать, [Q] качество, [X] остановить.'; Start-Session }
        'S' { Clear-Host; Write-Host 'scrcpy запущен. В этом окне: [U] разблокировать, [Q] качество, [X] остановить.'; Start-Session }
        'Q' { $script:QualityIdx = ($script:QualityIdx + 1) % $Profiles.Count; Save-Quality }
        'R' {
            Write-Host "Переподключение $Target..."
            & $script:Adb disconnect $Target 2>&1 | Out-Null
            Write-Host ('  ' + (Connect-Adb).Trim())
            Start-Sleep -Seconds 2
        }
        'P' {
            $sec = Read-Host 'Новый PIN (пусто = отмена, минус = удалить PIN)' -AsSecureString
            $plain = [Runtime.InteropServices.Marshal]::PtrToStringBSTR([Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec))
            if ($plain) {
                if ($plain.Trim() -eq '-') { $Pin = ''; $enc = '' }
                else { $Pin = $plain.Trim(); $enc = ConvertFrom-SecureString $sec }
                $Cfg | Add-Member -NotePropertyName PinEnc -NotePropertyValue $enc -Force
                try {
                    $Cfg | ConvertTo-Json -Depth 4 | Set-Content -Path $ConfigFile -Encoding UTF8
                    Write-Host 'PIN сохранён (зашифрован для вашей учётной записи Windows).'
                } catch { Write-Host "Не удалось сохранить: $($_.Exception.Message)" -ForegroundColor Yellow }
                Start-Sleep -Seconds 1
            }
        }
        'Escape' { exit 0 }
    }
}
} finally {
    Stop-Tunnel
}
