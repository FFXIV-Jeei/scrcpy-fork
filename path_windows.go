//go:build windows

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Path - защищённый путь к телефону: (маршруты в обход VPN) -> (SSH-туннель через роутер) -> счётчик ADB.
type Path struct {
	sig      string
	target   string // адрес, к которому подключается adb
	proxy    *ByteProxy
	metrics  *Metrics
	cancel   context.CancelFunc
	tunnel   bool
	tunnelUp int32
}

func (p *Path) Stop() {
	if p.cancel != nil {
		p.cancel()
	}
	if p.proxy != nil {
		p.proxy.Close()
	}
}

func (p *Path) TunnelUp() bool { return atomic.LoadInt32(&p.tunnelUp) == 1 }

func pathSig(c Config) string {
	return fmt.Sprintf("%s:%d|%t|%s|%s|%t", c.DeviceIp, c.DevicePort, c.UseTunnel, c.RouterIp, c.RouterUser, c.AddRoutes)
}

func (a *App) getPath() *Path {
	a.pathMu.Lock()
	defer a.pathMu.Unlock()
	return a.path
}

// stopPath останавливает туннель и прокси; в следующий раз путь соберётся заново.
func (a *App) stopPath() {
	a.pathMu.Lock()
	cur := a.path
	a.path = nil
	a.pathMu.Unlock()
	if cur != nil {
		cur.Stop()
		if a.adb != nil {
			go a.adb.Disconnect(context.Background(), cur.target)
		}
	}
}

// ---------------------------------------------------------------- туннель

type tun struct {
	cmd    *exec.Cmd
	exited chan struct{}
}

func startTunnel(ctx context.Context, ssh, key string, c Config, localPort int) (*tun, bool) {
	args := []string{"-N", "-L", fmt.Sprintf("127.0.0.1:%d:%s:%d", localPort, c.DeviceIp, c.DevicePort),
		"-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2",
		"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=NUL",
		"-i", key, c.RouterUser + "@" + c.RouterIp}
	cmd := exec.Command(ssh, args...)
	hide(cmd)
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	t := &tun{cmd: cmd, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(t.exited)
	}()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort))
	for i := 0; i < 30; i++ {
		select {
		case <-t.exited:
			return nil, false
		default:
		}
		if conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond); err == nil {
			conn.Close()
			return t, true
		}
		if !sleepCtx(ctx, 200*time.Millisecond) {
			break
		}
	}
	_ = cmd.Process.Kill()
	return nil, false
}

// supervise перезапускает упавший туннель каждые 5 секунд.
func (p *Path) supervise(ctx context.Context, t *tun, restart func() *tun, onRestore func()) {
	atomic.StoreInt32(&p.tunnelUp, 1)
	for {
		select {
		case <-ctx.Done():
			_ = t.cmd.Process.Kill()
			return
		case <-t.exited:
		}
		atomic.StoreInt32(&p.tunnelUp, 0)
		for {
			if !sleepCtx(ctx, 5*time.Second) {
				return
			}
			if nt := restart(); nt != nil {
				t = nt
				break
			}
		}
		atomic.StoreInt32(&p.tunnelUp, 1)
		onRestore()
	}
}

// ---------------------------------------------------------------- PowerShell

func runPS(ctx context.Context, timeout time.Duration, script string) string {
	enc := base64.StdEncoding.EncodeToString(encodeUTF16LE(script))
	out, _ := runHidden(ctx, timeout, "powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-EncodedCommand", enc)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Символ ¤ заменяется на обратный апостроф PowerShell (в строке Go его писать нельзя).
const routesScript = `
$ErrorActionPreference = 'SilentlyContinue'
$dev = '%DEV%'; $router = '%ROUTER%'
$mask = $dev -replace '\.\d+$', '.*'
$ifc = Get-NetIPAddress -AddressFamily IPv4 | Where-Object { $_.IPAddress -like $mask } | Select-Object -First 1
if (-not $ifc) { 'noif'; exit }
$need = @()
foreach ($ip in (@($dev, $router) | Where-Object { $_ })) { if (-not (Get-NetRoute -DestinationPrefix "$ip/32")) { $need += $ip } }
if ($need.Count -eq 0) { 'present'; exit }
$cmd = ($need | ForEach-Object { "foreach (¤$s in 'ActiveStore','PersistentStore') { try { New-NetRoute -DestinationPrefix '$_/32' -InterfaceIndex $($ifc.InterfaceIndex) -NextHop '0.0.0.0' -RouteMetric 1 -PolicyStore ¤$s -ErrorAction Stop | Out-Null } catch {} }" }) -join '; '
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$admin = (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if ($admin) { Invoke-Expression $cmd }
else {
  try {
    $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($cmd))
    Start-Process powershell -Verb RunAs -WindowStyle Hidden -Wait -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-EncodedCommand',$enc)
  } catch { 'uac-denied'; exit }
}
$left = @($need | Where-Object { -not (Get-NetRoute -DestinationPrefix "$_/32") })
if ($left.Count -eq 0) { 'ok' } else { 'fail' }
`

// addLocalBypass добавляет маршруты /32 до телефона и роутера мимо VPN/TUN (нужен UAC один раз).
func addLocalBypass(ctx context.Context, c Config) string {
	s := strings.ReplaceAll(routesScript, "¤", "`")
	s = strings.ReplaceAll(s, "%DEV%", c.DeviceIp)
	s = strings.ReplaceAll(s, "%ROUTER%", c.RouterIp)
	return runPS(ctx, 150*time.Second, s)
}

func killOrphanTunnels(ctx context.Context, c Config) {
	s := fmt.Sprintf(`Get-CimInstance Win32_Process -Filter "Name='ssh.exe'" | Where-Object { $_.CommandLine -like '*:%s:%d*' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }`, c.DeviceIp, c.DevicePort)
	runPS(ctx, 20*time.Second, s)
}

// ---------------------------------------------------------------- сборка пути

// ensurePath поднимает (или переиспользует) путь к телефону и возвращает адрес для adb.
// Второй результат - предупреждение для пользователя (если что-то не удалось).
func (a *App) ensurePath(ctx context.Context, conf Config, status func(string)) (string, string) {
	sig := pathSig(conf)
	if cur := a.getPath(); cur != nil && cur.sig == sig {
		return cur.target, ""
	}
	a.stopPath()
	var warns []string
	host, port := conf.DeviceIp, conf.DevicePort

	if conf.AddRoutes {
		status("Маршруты в обход VPN (может появиться запрос UAC)…")
		switch addLocalBypass(ctx, conf) {
		case "noif":
			warns = append(warns, "маршруты пропущены: нет интерфейса в подсети телефона")
		case "uac-denied":
			warns = append(warns, "UAC отклонён, маршруты не добавлены")
		case "fail":
			warns = append(warns, "не удалось добавить маршруты в обход VPN")
		}
	}
	killOrphanTunnels(ctx, conf)

	pctx, cancel := context.WithCancel(context.Background())
	p := &Path{sig: sig, cancel: cancel}

	if conf.UseTunnel && conf.RouterIp != "" {
		status("Поднимаю SSH-туннель через роутер " + conf.RouterIp + "…")
		ssh, key := findSSH(), routerKeyPath()
		switch {
		case ssh == "":
			warns = append(warns, "ssh.exe не найден, туннель пропущен")
		case !fileExists(key):
			warns = append(warns, "нет ключа роутера, туннель пропущен (Настройки → Настроить роутер)")
		default:
			lp := freePort(15555)
			if t, ok := startTunnel(ctx, ssh, key, conf, lp); ok {
				host, port = "127.0.0.1", lp
				p.tunnel = true
				restart := func() *tun {
					nt, ok := startTunnel(pctx, ssh, key, conf, lp)
					if !ok {
						return nil
					}
					return nt
				}
				go p.supervise(pctx, t, restart, func() {
					if a.adb != nil {
						a.adb.Connect(pctx, p.target)
					}
				})
			} else {
				warns = append(warns, "туннель поднять не удалось, работаю напрямую")
			}
		}
	}

	m := NewMetrics("TCP")
	proxy, err := StartByteProxy(freePort(15556), host, port)
	if err != nil {
		warns = append(warns, "счётчик трафика недоступен: "+err.Error())
		p.target = conf.target()
		go runMetrics(pctx, m, nil, host, port)
	} else {
		m = NewMetrics("ADB")
		p.proxy = proxy
		p.target = proxy.Addr()
		go runMetrics(pctx, m, proxy, host, port)
	}
	p.metrics = m

	a.pathMu.Lock()
	a.path = p
	a.pathMu.Unlock()
	return p.target, strings.Join(warns, "; ")
}

// ---------------------------------------------------------------- обнаружение

// phoneGateway определяет шлюз (роутер) в подсети телефона.
func phoneGateway(ctx context.Context, deviceIP string) string {
	i := strings.LastIndex(deviceIP, ".")
	if i < 0 {
		return ""
	}
	out, _ := runHidden(ctx, 8*time.Second, "route", "print", "-4")
	return gatewayFor(deviceIP[:i], parseDefaultRoutes(out))
}

var reVPNName = regexp.MustCompile(`(?i)vpn|tap|wintun|wireguard|tun|radmin`)

var bypassProcs = map[string]bool{"winws": true, "goodbyedpi": true, "zapret": true, "nekoray": true,
	"nekobox": true, "v2rayn": true, "xray": true, "sing-box": true, "clash": true, "clash-verge": true, "hiddify": true}

// detectBypass ищет на ПК запущенные средства обхода блокировок и VPN/TUN-адаптеры.
func detectBypass(ctx context.Context) []string {
	var found []string
	seen := map[string]bool{}
	out, _ := runHidden(ctx, 10*time.Second, "tasklist", "/fo", "csv", "/nh")
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, `"`) {
			continue
		}
		end := strings.Index(l[1:], `"`)
		if end < 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSuffix(strings.ToLower(l[1:1+end]), ".exe"))
		if bypassProcs[name] && !seen[name] {
			seen[name] = true
			found = append(found, name)
		}
	}
	if ifs, err := net.Interfaces(); err == nil {
		for _, ifc := range ifs {
			if ifc.Flags&net.FlagUp != 0 && reVPNName.MatchString(ifc.Name) {
				found = append(found, ifc.Name)
			}
		}
	}
	return found
}
