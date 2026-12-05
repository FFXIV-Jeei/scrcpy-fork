//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	routerZapretCmd = `[ -x /etc/init.d/zapret ] && /etc/init.d/zapret status 2>&1 || echo no-zapret; echo done`
	routerExcludeTp = `[ -d /opt/zapret/ipset ] || { echo no-zapret-dir; exit 0; }; f=/opt/zapret/ipset/zapret-ip-exclude.txt; grep -qx SUBNET $f 2>/dev/null && { echo already; exit 0; }; echo SUBNET >> $f; /etc/init.d/zapret restart >/dev/null 2>&1; echo added`
)

func findOpenSSHTool(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	p := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", name)
	if fileExists(p) {
		return p
	}
	return ""
}

func findSSH() string { return findOpenSSHTool("ssh.exe") }

// routerKeyPath - тот же файл ключа, что использовала старая версия.
func routerKeyPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".ssh", "scrcpy_router_ed25519")
}

type sshResult struct {
	Code      int
	Out, Last string
}

// routerSSH выполняет команду на роутере по ключу (без запроса пароля).
func routerSSH(ctx context.Context, ssh, key, user, ip, cmd string, timeout int) sshResult {
	args := []string{"-i", key, "-o", "BatchMode=yes", "-o", "ConnectTimeout=" + strconv.Itoa(timeout),
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=NUL", "-o", "LogLevel=ERROR",
		user + "@" + ip, cmd}
	out, err := runHidden(ctx, time.Duration(timeout+10)*time.Second, ssh, args...)
	code := 0
	if err != nil {
		code = 1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
	}
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	res := sshResult{Code: code, Out: strings.Join(lines, "\n")}
	if len(lines) > 0 {
		res.Last = lines[len(lines)-1]
	}
	return res
}

// ensureRouterKey создаёт ключ ed25519, если его ещё нет.
func ensureRouterKey(ctx context.Context, key string) error {
	if fileExists(key) && fileExists(key+".pub") {
		return nil
	}
	keygen := findOpenSSHTool("ssh-keygen.exe")
	if keygen == "" {
		return errors.New("не найден ssh-keygen (включите компонент «Клиент OpenSSH» в Windows)")
	}
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		return err
	}
	_ = os.Remove(key)
	_ = os.Remove(key + ".pub")
	if out, err := runHidden(ctx, 30*time.Second, keygen, "-q", "-t", "ed25519", "-N", "", "-f", key); err != nil || !fileExists(key+".pub") {
		return fmt.Errorf("не удалось создать ключ: %s", out)
	}
	return nil
}

// installRouterKey показывает отдельное окно, где ssh один раз спросит пароль root,
// и добавляет публичный ключ на роутер. Пароль программа не видит и не хранит.
func installRouterKey(ctx context.Context, ssh, key, user, ip string) error {
	pubRaw, err := os.ReadFile(key + ".pub")
	if err != nil {
		return err
	}
	pub := strings.TrimSpace(string(pubRaw))
	if pub == "" || strings.ContainsAny(pub, "'\"\r\n") {
		return errors.New("файл открытого ключа повреждён")
	}
	remote := fmt.Sprintf("mkdir -p /etc/dropbear && (grep -qF '%s' /etc/dropbear/authorized_keys 2>/dev/null || echo '%s' >> /etc/dropbear/authorized_keys) && chmod 600 /etc/dropbear/authorized_keys", pub, pub)
	bat := filepath.Join(os.TempDir(), "scrcpy_router_key.bat")
	text := "@echo off\r\nchcp 65001 >nul\r\ncls\r\n" +
		"echo Настройка входа по ключу на роутер " + ip + "\r\n" +
		"echo Введите пароль root от роутера (символы при вводе не видны) и нажмите Enter.\r\n" +
		"echo Пароль нигде не сохраняется: на роутер ставится только публичный ключ.\r\n" +
		"echo.\r\n" +
		"\"" + ssh + "\" -o StrictHostKeyChecking=no -o UserKnownHostsFile=NUL -o LogLevel=ERROR " + user + "@" + ip + " \"" + remote + "\"\r\n" +
		"echo.\r\npause\r\n"
	if err := os.WriteFile(bat, []byte(text), 0o600); err != nil {
		return err
	}
	defer os.Remove(bat)

	// "start /wait" открывает полноценное окно консоли, в котором ssh может спросить пароль
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
		CmdLine:       `cmd.exe /c start "" /wait "` + bat + `"`,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func zapretExcludeCmd(deviceIP string) string {
	i := strings.LastIndex(deviceIP, ".")
	if i < 0 {
		return ""
	}
	return strings.ReplaceAll(routerExcludeTp, "SUBNET", deviceIP[:i]+".0/24")
}
