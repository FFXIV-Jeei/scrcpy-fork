# Install-Scrcpy.ps1 - установщик "Scrcpy по Wi-Fi"
# Скачивает scrcpy, ищет устройства в локальной сети, настраивает запуск и ярлыки.
$ErrorActionPreference = 'Continue'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
try { [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12 } catch {}
$ProgressPreference = 'SilentlyContinue'

$Src        = $PSScriptRoot
$InstallDir = Join-Path $env:LOCALAPPDATA 'ScrcpyCtl'
$AppDir     = Join-Path $InstallDir 'scrcpy'
$CfgFile    = Join-Path $InstallDir 'config.json'
$VerFile    = Join-Path $InstallDir '.scrcpy_version.txt'
$LinkName   = 'Scrcpy по Wi-Fi'
$script:Adb = $null

# ---------------- ВСПОМОГАТЕЛЬНОЕ ----------------
function Show-Header {
    Clear-Host
    Write-Host '============================================================'
    Write-Host '  Установщик "Scrcpy по Wi-Fi"'
    Write-Host '  Зеркало и управление Android с ПК по сети'
    Write-Host '============================================================'
    Write-Host ''
}

function Ask-YesNo([string]$q, [bool]$default = $true) {
    if ($default) { $hint = '[Y/n]' } else { $hint = '[y/N]' }
    while ($true) {
        Write-Host "$q $hint " -NoNewline
        $k = [Console]::ReadKey($true)
        Write-Host ''
        if ($k.Key -eq 'Enter') { return $default }
        if ($k.Key -eq 'Y') { return $true }
        if ($k.Key -eq 'N') { return $false }
    }
}

function Norm-Choice([string]$s) {
    $s = $s.Trim().ToLower()
    $map = @{ 'к' = 'r'; 'ь' = 'm'; 'г' = 'u'; 'ц' = 'w'; 'й' = 'q' }
    if ($map.ContainsKey($s)) { return $map[$s] }
    return $s
}

function Find-Exe([string]$name) {
    if (-not (Test-Path $AppDir)) { return $null }
    $f = Get-ChildItem -Path $AppDir -Recurse -Filter $name -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($f) { return $f.FullName }
    return $null
}

function Invoke-Adb { & $script:Adb @args 2>&1 | ForEach-Object { "$_" } }

function Get-LinkPaths {
    return @(
        (Join-Path ([Environment]::GetFolderPath('Programs')) "$LinkName.lnk"),
        (Join-Path ([Environment]::GetFolderPath('Desktop')) "$LinkName.lnk")
    )
}

# ---------------- УСТАНОВКА scrcpy ----------------
function Install-ScrcpyFiles {
    Write-Host '[1/5] Загрузка scrcpy...'
    try {
        $rel = Invoke-RestMethod -Uri 'https://api.github.com/repos/Genymobile/scrcpy/releases/latest' `
            -Headers @{ 'User-Agent' = 'scrcpy-ctl-installer' } -TimeoutSec 15
    } catch {
        Write-Host "  GitHub недоступен: $($_.Exception.Message)" -ForegroundColor Red
        Write-Host "  Скачайте scrcpy-win64 вручную с github.com/Genymobile/scrcpy/releases и распакуйте в: $AppDir" -ForegroundColor Yellow
        return $false
    }
    $asset = $rel.assets | Where-Object { $_.name -like 'scrcpy-win64-*.zip' } | Select-Object -First 1
    if (-not $asset) { Write-Host '  В релизе нет win64-архива.' -ForegroundColor Red; return $false }

    $cur = ''
    if (Test-Path $VerFile) { $cur = (Get-Content $VerFile -Raw).Trim() }
    if ($cur -eq $rel.tag_name -and (Find-Exe 'scrcpy.exe') -and (Find-Exe 'adb.exe')) {
        Write-Host "  Уже установлена версия $cur"
        return $true
    }

    $tmp = Join-Path $env:TEMP 'scrcpy_inst'
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    New-Item -ItemType Directory $tmp | Out-Null
    $zip = Join-Path $tmp 'scrcpy.zip'
    Write-Host "  Скачиваю $($rel.tag_name) ($([math]::Round($asset.size / 1MB, 1)) МБ)..."
    try {
        Invoke-WebRequest -Uri $asset.browser_download_url -OutFile $zip -Headers @{ 'User-Agent' = 'scrcpy-ctl-installer' }
    } catch {
        Write-Host "  Ошибка скачивания: $($_.Exception.Message)" -ForegroundColor Red
        return $false
    }
    Get-Process scrcpy, adb -ErrorAction SilentlyContinue | Stop-Process -Force
    Start-Sleep -Seconds 1
    Expand-Archive -Path $zip -DestinationPath (Join-Path $tmp 'x') -Force
    $inner = Get-ChildItem (Join-Path $tmp 'x') -Directory | Select-Object -First 1
    if ($inner) { $srcDir = $inner.FullName; $leaf = $inner.Name } else { $srcDir = Join-Path $tmp 'x'; $leaf = "scrcpy-win64-$($rel.tag_name)" }
    if (Test-Path $AppDir) { Remove-Item $AppDir -Recurse -Force }
    New-Item -ItemType Directory -Path $AppDir -Force | Out-Null
    Move-Item $srcDir (Join-Path $AppDir $leaf)
    Set-Content -Path $VerFile -Value $rel.tag_name
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    Write-Host "  Установлено: $($rel.tag_name)" -ForegroundColor Green
    return $true
}

# ---------------- ПОИСК УСТРОЙСТВ В СЕТИ ----------------
# Сканируется только /24 вашей собственной частной сети.
function Get-LocalNets {
    $res = @()
    $ads = Get-NetAdapter -ErrorAction SilentlyContinue |
        Where-Object { $_.Status -eq 'Up' -and $_.InterfaceDescription -notmatch 'Virtual|VPN|TAP|Wintun|Hyper-V|VMware|VirtualBox|Radmin|TUN|Loopback|Bluetooth' }
    foreach ($ad in $ads) {
        $ips = Get-NetIPAddress -InterfaceIndex $ad.ifIndex -AddressFamily IPv4 -ErrorAction SilentlyContinue |
            Where-Object { $_.IPAddress -notlike '169.254.*' }
        foreach ($ip in $ips) {
            $p = $ip.IPAddress.Split('.')
            $isPriv = ($p[0] -eq '10') -or ($p[0] -eq '192' -and $p[1] -eq '168') -or ($p[0] -eq '172' -and [int]$p[1] -ge 16 -and [int]$p[1] -le 31)
            if (-not $isPriv) { continue }
            $res += [pscustomobject]@{ Ip = $ip.IPAddress; Prefix = ($p[0..2] -join '.'); Name = $ad.Name }
        }
    }
    return $res
}

function Scan-Network($net) {
    $pings = @{}
    $conns = @{}
    $clients = @{}
    foreach ($i in 1..254) {
        $ip = "$($net.Prefix).$i"
        if ($ip -eq $net.Ip) { continue }
        $pg = New-Object System.Net.NetworkInformation.Ping
        try { $pings[$ip] = $pg.SendPingAsync($ip, 900) } catch {}
        $c = New-Object Net.Sockets.TcpClient
        $clients[$ip] = $c
        try { $conns[$ip] = $c.ConnectAsync($ip, 5555) } catch {}
    }
    for ($i = 0; $i -lt 6; $i++) { Start-Sleep -Milliseconds 300; Write-Host '.' -NoNewline }
    Write-Host ''

    $found = @{}
    foreach ($ip in @($pings.Keys)) {
        $alive = $false
        $adb = $false
        try { if ($pings[$ip].Status -eq 'RanToCompletion' -and $pings[$ip].Result.Status -eq 'Success') { $alive = $true } } catch {}
        try { if ($conns.ContainsKey($ip) -and $conns[$ip].Status -eq 'RanToCompletion' -and $clients[$ip].Connected) { $adb = $true } } catch {}
        if ($alive -or $adb) {
            $found[$ip] = [pscustomobject]@{ Ip = $ip; Port = 5555; Alive = $alive; Adb = $adb; Mac = ''; Name = ''; Wireless = $false }
        }
    }
    foreach ($c in @($clients.Values)) { try { $c.Close() } catch {} }

    # ARP-таблица: находит и те устройства, которые не отвечают на ping
    try {
        $neigh = @(Get-NetNeighbor -AddressFamily IPv4 -ErrorAction Stop |
            Where-Object { $_.IPAddress -like "$($net.Prefix).*" -and $_.LinkLayerAddress -and $_.LinkLayerAddress -notmatch '^(00-00-00-00-00-00|FF-FF-FF-FF-FF-FF)$' })
        foreach ($n in $neigh) {
            $ip = $n.IPAddress
            if ($ip -eq $net.Ip -or $ip.EndsWith('.255')) { continue }
            if (-not $found.ContainsKey($ip) -and $n.State -eq 'Reachable') {
                $found[$ip] = [pscustomobject]@{ Ip = $ip; Port = 5555; Alive = $false; Adb = $false; Mac = ''; Name = ''; Wireless = $false }
            }
            if ($found.ContainsKey($ip)) { $found[$ip].Mac = $n.LinkLayerAddress }
        }
    } catch {}

    # Имена устройств (если роутер их знает)
    try {
        $tk = @{}
        foreach ($ip in @($found.Keys)) { $tk[$ip] = [System.Net.Dns]::GetHostEntryAsync($ip) }
        try { [void][System.Threading.Tasks.Task]::WaitAll([System.Threading.Tasks.Task[]]@($tk.Values), 2500) } catch {}
        foreach ($ip in @($tk.Keys)) {
            if ($tk[$ip].Status -eq 'RanToCompletion') { $found[$ip].Name = [string]$tk[$ip].Result.HostName }
        }
    } catch {}

    return @($found.Values)
}

function Get-MdnsDevices {
    $res = @()
    foreach ($l in (Invoke-Adb mdns services)) {
        if ($l -match '_adb-tls-connect\._tcp\.?\s+(\d{1,3}(?:\.\d{1,3}){3}):(\d+)') {
            $res += [pscustomobject]@{ Ip = $Matches[1]; Port = [int]$Matches[2] }
        }
    }
    return $res
}

function Scan-All($net) {
    Write-Host "Сканирую сеть $($net.Prefix).0/24 ($($net.Name))..."
    $list = @(Scan-Network $net)
    $map = @{}
    foreach ($d in $list) { $map[$d.Ip] = $d }
    foreach ($m in @(Get-MdnsDevices)) {
        if ($map.ContainsKey($m.Ip)) {
            $map[$m.Ip].Wireless = $true
            if (-not $map[$m.Ip].Adb) { $map[$m.Ip].Port = $m.Port }
        } else {
            $map[$m.Ip] = [pscustomobject]@{ Ip = $m.Ip; Port = $m.Port; Alive = $true; Adb = $false; Mac = ''; Name = ''; Wireless = $true }
        }
    }
    return @($map.Values | Sort-Object @{ Expression = { -not ($_.Adb -or $_.Wireless) } }, @{ Expression = { [int](($_.Ip -split '\.')[3]) } })
}

function Show-Devices($list) {
    Write-Host ''
    if ($list.Count -eq 0) { Write-Host '  Устройства не найдены.' -ForegroundColor Yellow }
    $n = 0
    foreach ($d in $list) {
        $n++
        $tags = @()
        if ($d.Adb) { $tags += 'ADB :5555' }
        if ($d.Wireless) { $tags += "Отладка по Wi-Fi :$($d.Port)" }
        $line = ('[{0,2}] {1,-15} {2,-28} {3}' -f $n, $d.Ip, $d.Name, ($tags -join ', '))
        if ($d.Adb -or $d.Wireless) { $color = 'Green' } else { $color = 'Gray' }
        Write-Host $line -ForegroundColor $color
        if ($d.Mac) {
            $mac = $d.Mac
            $c = ($d.Mac -replace '[-:]', '')
            if ($c.Length -ge 2 -and (@('2', '6', 'A', 'E') -contains $c.Substring(1, 1).ToUpper())) { $mac += '  (частный MAC, как у телефонов)' }
            Write-Host "       MAC: $mac" -ForegroundColor DarkGray
        }
    }
}

function Show-AdbHints {
    Write-Host ''
    Write-Host 'Как включить ADB по Wi-Fi:' -ForegroundColor Cyan
    Write-Host '  Вариант 1 (любой Android): подключите телефон кабелем, включите "Отладку по USB", разрешите доступ, затем выберите пункт U.'
    Write-Host '  Вариант 2 (Android 11+): Настройки, Для разработчиков, "Отладка по Wi-Fi", затем пункт W (сопряжение по коду).'
    Write-Host ''
}

function Ask-Manual {
    $ip = (Read-Host 'IP телефона').Trim()
    $tmpIp = $null
    if ($ip -notmatch '^\d{1,3}(\.\d{1,3}){3}$' -or -not [Net.IPAddress]::TryParse($ip, [ref]$tmpIp)) {
        Write-Host 'Неверный IP.' -ForegroundColor Yellow
        return $null
    }
    $p = (Read-Host 'Порт (Enter = 5555)').Trim()
    if (-not $p) { $p = '5555' }
    if ($p -notmatch '^\d{2,5}$') { Write-Host 'Неверный порт.' -ForegroundColor Yellow; return $null }
    return [pscustomobject]@{ Ip = $ip; Port = [int]$p; Alive = $true; Adb = $false; Mac = ''; Name = ''; Wireless = $false }
}

function Connect-ViaUsb {
    $serials = @()
    foreach ($l in (Invoke-Adb devices)) {
        if ($l -match '^(\S+)\s+device\s*$') {
            $s = $Matches[1]
            if ($s -notmatch ':\d+$') { $serials += $s }
        }
    }
    if ($serials.Count -eq 0) {
        Write-Host 'USB-устройство не найдено. Включите "Отладку по USB", подключите кабель и разрешите отладку на телефоне.' -ForegroundColor Yellow
        return $null
    }
    $s = $serials[0]
    Write-Host "USB-устройство: $s"
    $ip = ''
    foreach ($l in (Invoke-Adb -s $s shell ip -f inet addr show wlan0)) {
        if ($l -match 'inet\s+(\d{1,3}(?:\.\d{1,3}){3})/') { $ip = $Matches[1]; break }
    }
    if (-not $ip) {
        foreach ($l in (Invoke-Adb -s $s shell ip route get 1.1.1.1)) {
            if ($l -match 'src\s+(\d{1,3}(?:\.\d{1,3}){3})') { $ip = $Matches[1]; break }
        }
    }
    if (-not $ip) {
        Write-Host 'Не удалось определить IP телефона. Убедитесь, что он подключён к Wi-Fi.' -ForegroundColor Yellow
        return $null
    }
    Write-Host "  IP телефона: $ip. Включаю ADB по Wi-Fi (порт 5555)..."
    Invoke-Adb -s $s tcpip 5555 | Out-Null
    Start-Sleep -Seconds 3
    Write-Host '  Готово, кабель можно отключить.' -ForegroundColor Green
    return [pscustomobject]@{ Ip = $ip; Port = 5555; Alive = $true; Adb = $true; Mac = ''; Name = ''; Wireless = $false }
}

function Pair-Device {
    Write-Host 'На телефоне: Настройки, Для разработчиков, Отладка по Wi-Fi, "Подключить устройство с помощью кода сопряжения".'
    $hp = (Read-Host 'Адрес сопряжения (IP:порт с экрана телефона)').Trim()
    $code = (Read-Host 'Код сопряжения (6 цифр)').Trim()
    if ($hp -notmatch '^\d{1,3}(\.\d{1,3}){3}:\d+$' -or $code -notmatch '^\d{6}$') {
        Write-Host 'Неверный формат адреса или кода.' -ForegroundColor Yellow
        return $null
    }
    $out = (Invoke-Adb pair $hp $code) -join ' '
    Write-Host "  $out"
    if ($out -notmatch 'Successfully paired') { return $null }
    $ip = $hp.Split(':')[0]
    Start-Sleep -Seconds 2
    foreach ($m in @(Get-MdnsDevices)) {
        if ($m.Ip -eq $ip) {
            return [pscustomobject]@{ Ip = $ip; Port = $m.Port; Alive = $true; Adb = $false; Mac = ''; Name = ''; Wireless = $true }
        }
    }
    $p = (Read-Host 'Порт подключения (на главном экране "Отладки по Wi-Fi", рядом с IP)').Trim()
    if ($p -match '^\d{2,5}$') {
        return [pscustomobject]@{ Ip = $ip; Port = [int]$p; Alive = $true; Adb = $false; Mac = ''; Name = ''; Wireless = $true }
    }
    return $null
}

function Select-Device {
    $nets = @(Get-LocalNets)
    $net = $null
    if ($nets.Count -ge 1) {
        $net = $nets[0]
        if ($nets.Count -gt 1) {
            Write-Host 'Найдено несколько сетей:'
            for ($i = 0; $i -lt $nets.Count; $i++) {
                Write-Host ('  [{0}] {1}.0/24  ({2})' -f ($i + 1), $nets[$i].Prefix, $nets[$i].Name)
            }
            $a = (Read-Host 'Какую сканировать? (Enter = 1)').Trim()
            if ($a -match '^\d+$' -and [int]$a -ge 1 -and [int]$a -le $nets.Count) { $net = $nets[[int]$a - 1] }
        }
    } else {
        Write-Host 'Не нашёл активную частную сеть (Wi-Fi/Ethernet). Подключите ПК к той же сети, что и телефон, или введите IP вручную (M).' -ForegroundColor Yellow
    }

    $list = @()
    $needScan = $true
    while ($true) {
        if ($needScan -and $net) {
            $list = @(Scan-All $net)
            $needScan = $false
        }
        Show-Devices $list
        Write-Host ''
        Write-Host 'Введите номер устройства или букву:'
        Write-Host '  R  пересканировать сеть'
        Write-Host '  M  ввести IP вручную'
        Write-Host '  U  подключить телефон по USB-кабелю (включит ADB по Wi-Fi)'
        Write-Host '  W  сопряжение по коду (Android 11+, "Отладка по Wi-Fi")'
        Write-Host '  Q  выход'
        $c = Norm-Choice (Read-Host 'Выбор')
        if ($c -match '^\d+$') {
            $i = [int]$c
            if ($i -ge 1 -and $i -le $list.Count) { return $list[$i - 1] }
            Write-Host 'Нет такого номера.' -ForegroundColor Yellow
        } elseif ($c -eq 'r') {
            $needScan = $true
        } elseif ($c -eq 'm') {
            $d = Ask-Manual
            if ($d) { return $d }
        } elseif ($c -eq 'u') {
            $d = Connect-ViaUsb
            if ($d) { return $d }
        } elseif ($c -eq 'w') {
            $d = Pair-Device
            if ($d) { return $d }
        } elseif ($c -eq 'q') {
            return $null
        }
    }
}

function Confirm-Device($dev) {
    $t = "$($dev.Ip):$($dev.Port)"
    Write-Host ''
    Write-Host "[3/5] Подключаюсь к $t..."
    $r = (Invoke-Adb connect $t) -join ' '
    Write-Host "  $r"
    if ($r -match 'failed|cannot|unable|refused|timed out') {
        Write-Host '  Не удалось подключиться.' -ForegroundColor Yellow
        Show-AdbHints
        return $null
    }
    $ok = $false
    $warned = $false
    for ($i = 0; $i -lt 20; $i++) {
        $st = ((Invoke-Adb -s $t get-state) -join ' ').Trim()
        if ($st -eq 'device') { $ok = $true; break }
        if ($st -match 'unauthorized' -and -not $warned) {
            Write-Host '  Подтвердите на телефоне окно "Разрешить отладку" (поставьте "Всегда разрешать")...' -ForegroundColor Yellow
            $warned = $true
        }
        Start-Sleep -Seconds 2
    }
    if (-not $ok) {
        Write-Host '  Телефон не подтвердил подключение.' -ForegroundColor Yellow
        Show-AdbHints
        return $null
    }
    $model = ((Invoke-Adb -s $t shell getprop ro.product.model) -join '').Trim()
    $man = ((Invoke-Adb -s $t shell getprop ro.product.manufacturer) -join '').Trim()
    $wm = (Invoke-Adb -s $t shell wm size) -join ' '
    $w = 720
    $h = 1640
    $mm = [regex]::Matches($wm, '(\d{3,5})x(\d{3,5})')
    if ($mm.Count -gt 0) {
        $last = $mm[$mm.Count - 1]
        $w = [int]$last.Groups[1].Value
        $h = [int]$last.Groups[2].Value
    }
    $name = ("$man $model").Trim()
    if (-not $name) { $name = 'Android' }
    Write-Host "  Подключено: $name, экран ${w}x${h}" -ForegroundColor Green
    return [pscustomobject]@{ Ip = $dev.Ip; Port = $dev.Port; Name = $name; W = $w; H = $h }
}

# ---------------- НАСТРОЙКИ ----------------
function Detect-Bypass {
    $names = 'winws', 'goodbyedpi', 'zapret', 'nekoray', 'nekobox', 'v2rayn', 'xray', 'sing-box', 'clash', 'clash-verge', 'hiddify'
    $found = @(Get-Process -ErrorAction SilentlyContinue | Where-Object { $names -contains $_.ProcessName } | Select-Object -ExpandProperty ProcessName -Unique)
    $vpn = @()
    try {
        $vpn = @(Get-NetAdapter -ErrorAction Stop | Where-Object { $_.Status -eq 'Up' -and $_.InterfaceDescription -match 'TAP|Wintun|WireGuard|TUN' } | Select-Object -ExpandProperty Name)
    } catch {}
    return @($found + $vpn)
}

function Guess-Router([string]$devIp) {
    $mask = $devIp -replace '\.\d+$', '.*'
    try {
        $gw = Get-NetRoute -DestinationPrefix '0.0.0.0/0' -ErrorAction Stop |
            Where-Object { $_.NextHop -like $mask } | Sort-Object RouteMetric | Select-Object -First 1
        if ($gw) { return [string]$gw.NextHop }
    } catch {}
    return ($devIp -replace '\.\d+$', '.1')
}

function New-Link([string]$path, [string]$icon) {
    $sh = New-Object -ComObject WScript.Shell
    $lnk = $sh.CreateShortcut($path)
    $lnk.TargetPath = Join-Path $InstallDir 'start.bat'
    $lnk.WorkingDirectory = $InstallDir
    $lnk.WindowStyle = 1
    $lnk.IconLocation = $icon
    $lnk.Description = 'Scrcpy по Wi-Fi: подключение, разблокировка, живая панель'
    $lnk.Save()
}

# ---------------- УДАЛЕНИЕ ----------------
function Uninstall-All {
    if ($Src -eq $InstallDir) {
        Write-Host 'Запустите удаление из папки распаковки архива, а не из папки установки.' -ForegroundColor Yellow
        return
    }
    if (-not (Ask-YesNo "Удалить $InstallDir и ярлыки?" $false)) { return }
    Get-Process scrcpy, adb -ErrorAction SilentlyContinue | Stop-Process -Force
    try {
        $cfg = Get-Content $CfgFile -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($cfg.AddRoutes) {
            $ips = @($cfg.DeviceIp, $cfg.RouterIp) | Where-Object { $_ }
            $cmd = ($ips | ForEach-Object {
                "foreach (`$s in 'ActiveStore','PersistentStore') { Remove-NetRoute -DestinationPrefix '$_/32' -PolicyStore `$s -Confirm:`$false -ErrorAction SilentlyContinue }"
            }) -join '; '
            if ($cmd -and (Ask-YesNo 'Удалить добавленные маршруты (потребуется запрос UAC)?' $true)) {
                $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($cmd))
                Start-Process powershell -Verb RunAs -WindowStyle Hidden -Wait -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', $enc)
            }
        }
    } catch {}
    foreach ($l in (Get-LinkPaths)) { Remove-Item $l -Force -ErrorAction SilentlyContinue }
    Remove-Item $InstallDir -Recurse -Force -ErrorAction SilentlyContinue
    Write-Host 'Удалено. SSH-ключ роутера (если был) остался в папке .ssh вашего профиля.' -ForegroundColor Green
}

# ============================ ОСНОВНОЙ ХОД ============================
Show-Header

if (Test-Path $CfgFile) {
    Write-Host 'Найдена установленная копия.' -ForegroundColor Yellow
    Write-Host '  [1] Выбрать другое устройство / переустановить'
    Write-Host '  [2] Удалить'
    Write-Host '  [3] Выход'
    $a = (Read-Host 'Выбор').Trim()
    if ($a -eq '2') { Uninstall-All; exit 0 }
    if ($a -ne '1') { exit 0 }
    Write-Host ''
}

foreach ($f in 'scrcpy_ctl.ps1', 'start.bat') {
    if (-not (Test-Path (Join-Path $Src $f)) -and $Src -ne $InstallDir) {
        Write-Host "Не найден файл $f рядом с установщиком. Распакуйте архив целиком." -ForegroundColor Red
        exit 1
    }
}

New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
if (-not (Install-ScrcpyFiles)) { exit 1 }
$script:Adb = Find-Exe 'adb.exe'
if (-not $script:Adb) { Write-Host 'adb.exe не найден в установленном scrcpy.' -ForegroundColor Red; exit 1 }
Invoke-Adb start-server | Out-Null

Write-Host ''
Write-Host '[2/5] Поиск устройств в сети'
Write-Host 'Телефон должен быть в той же сети Wi-Fi, а на нём включена отладка (см. подсказки ниже, если не найдётся).'
$dev = $null
while (-not $dev) {
    $sel = Select-Device
    if (-not $sel) { Write-Host 'Установка отменена.'; exit 0 }
    $dev = Confirm-Device $sel
}

Write-Host ''
Write-Host '[4/5] Настройки'

# PIN
Write-Host 'PIN телефона нужен только для авто-разблокировки. Хранится зашифрованным (привязан к вашей учётной записи Windows).'
$sec = Read-Host 'PIN (Enter = не использовать)' -AsSecureString
$pinEnc = ''
if ($sec.Length -gt 0) { $pinEnc = ConvertFrom-SecureString $sec }

# Средства обхода и маршруты
$bypass = @(Detect-Bypass)
$addRoutes = $false
if ($bypass.Count -gt 0) {
    Write-Host "Обнаружены средства обхода/VPN: $($bypass -join ', ')" -ForegroundColor Yellow
    $addRoutes = Ask-YesNo 'Добавить маршруты, чтобы они не перехватывали трафик до телефона? (один запрос UAC)' $true
}

# Туннель через роутер
$useTunnel = $false
$routerIp = ''
$routerUser = 'root'
$zapret = $false
Write-Host ''
Write-Host 'Если средства обхода блокировок режут связь с телефоном, ADB можно пустить через SSH-туннель роутера (нужен роутер OpenWrt с SSH).'
if (Ask-YesNo 'Использовать SSH-туннель через роутер?' $false) {
    $guess = Guess-Router $dev.Ip
    $r = (Read-Host "IP роутера (Enter = $guess)").Trim()
    if (-not $r) { $r = $guess }
    $u = (Read-Host 'Пользователь SSH (Enter = root)').Trim()
    if (-not $u) { $u = 'root' }
    $routerIp = $r
    $routerUser = $u
    $useTunnel = $true
    $zapret = Ask-YesNo 'Добавить вашу подсеть в исключения zapret на роутере (если он там установлен)?' $true
    Write-Host 'При первом запуске скрипт создаст SSH-ключ и один раз спросит пароль роутера. Пароль нигде не сохраняется.'
}

# Автообновление скрипта
Write-Host ''
Write-Host 'Скрипт может сам обновляться с GitHub автора (FFXIV-Jeei/scrcpy-fork). Каждое обновление проверяется по контрольной сумме SHA-256.'
$selfUpdate = Ask-YesNo 'Включить автообновление скрипта?' $true

# Свайп для разблокировки считаем от разрешения экрана
$x = [int]($dev.W / 2)
$y1 = [int]($dev.H * 0.82)
$y2 = [int]($dev.H * 0.27)

$cfg = [ordered]@{
    Version       = 1
    DeviceIp      = $dev.Ip
    DevicePort    = $dev.Port
    DeviceName    = $dev.Name
    PinEnc        = $pinEnc
    Swipe         = @($x, $y1, $x, $y2, 250)
    AddRoutes     = $addRoutes
    UseTunnel     = $useTunnel
    RouterIp      = $routerIp
    RouterUser    = $routerUser
    ZapretExclude = $zapret
    ScrcpyArgs    = '--keyboard=uhid'
    SelfUpdate    = $selfUpdate
    UpdateRepo    = 'FFXIV-Jeei/scrcpy-fork'
    UpdateBranch  = 'main'
}
$cfg | ConvertTo-Json -Depth 4 | Set-Content -Path $CfgFile -Encoding UTF8

if ($Src -ne $InstallDir) {
    Copy-Item (Join-Path $Src 'scrcpy_ctl.ps1') $InstallDir -Force
    Copy-Item (Join-Path $Src 'start.bat') $InstallDir -Force
}
Get-ChildItem $InstallDir -File -ErrorAction SilentlyContinue | Unblock-File -ErrorAction SilentlyContinue

# Ярлыки
Write-Host ''
Write-Host '[5/5] Ярлыки'
$exe = Find-Exe 'scrcpy.exe'
if ($exe) { $icon = "$exe,0" } else { $icon = "$env:SystemRoot\System32\SHELL32.dll,15" }
$links = Get-LinkPaths
New-Link $links[0] $icon
Write-Host "  Ярлык в меню Пуск: $LinkName" -ForegroundColor Green
if (Ask-YesNo 'Создать ещё и ярлык на рабочем столе?' $false) {
    New-Link $links[1] $icon
    Write-Host '  Ярлык на рабочем столе создан.' -ForegroundColor Green
}

Write-Host ''
Write-Host '============================================================'
Write-Host " Готово. Устройство: $($dev.Name) ($($dev.Ip):$($dev.Port))" -ForegroundColor Green
Write-Host " Папка: $InstallDir"
Write-Host " Запуск: ярлык ""$LinkName"" в меню Пуск (можно закрепить на панели задач)."
Write-Host ' Настройки: config.json в папке установки (можно править в блокноте).'
Write-Host '============================================================'
if (Ask-YesNo 'Запустить сейчас?' $true) {
    Start-Process -FilePath (Join-Path $InstallDir 'start.bat') -WorkingDirectory $InstallDir
}
