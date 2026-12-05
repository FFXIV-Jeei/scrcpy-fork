//go:build windows

package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// ЭТАП 6: режим «движок + окно WPF».
//
// Go-программа работает как движок и держит сессию ADB/scrcpy. Окно рисует скрипт PowerShell (WPF),
// вшитый в exe. Окно можно закрыть: движок и сессия продолжают работать, а в трее остаётся значок,
// через который окно открывается снова (то же делает повторный запуск ярлыка).

//go:embed ui/scrcpy-ui.ps1
var uiScript string

const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

var (
	procFreeConsole      = kernel32.NewProc("FreeConsole")
	procGetConsoleWindow = kernel32.NewProc("GetConsoleWindow")
	user32               = syscall.NewLazyDLL("user32.dll")
	procMessageBoxW      = user32.NewProc("MessageBoxW")
	procShowWindow       = user32.NewProc("ShowWindow")

	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
)

// consoleHidden: окно консоли спрятано движком (его надо показать, если придётся вернуться в консоль).
var consoleHidden bool

func hasConsole() bool {
	r, _, _ := procGetConsoleWindow.Call()
	return r != 0
}

// ownsConsole: консоль принадлежит только этому процессу (запуск ярлыком или двойным щелчком),
// а не терминалу, из которого программу запустили вручную.
func ownsConsole() bool {
	if !hasConsole() {
		return false
	}
	var pids [4]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return n == 1
}

func setConsoleVisible(show bool) {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return
	}
	cmd := uintptr(0) // SW_HIDE
	if show {
		cmd = 5 // SW_SHOW
	}
	procShowWindow.Call(hwnd, cmd)
}

func messageBox(title, text string) {
	t, err1 := syscall.UTF16PtrFromString(text)
	c, err2 := syscall.UTF16PtrFromString(title)
	if err1 != nil || err2 != nil {
		return
	}
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x10) // MB_ICONERROR
}

// startDetached запускает программу отдельным процессом без консоли и не ждёт её.
func startDetached(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: detachedProcess | createNewProcessGroup}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// relaunch запускает установленную (или обновлённую) копию вместо этой и возвращает код выхода.
func relaunch(exe string) int {
	if consoleMode {
		return runRestarted(exe)
	}
	if err := startDetached(exe, "--restarted"); err != nil {
		fmt.Println("Не удалось запустить программу:", err)
		return 1
	}
	fmt.Println("Открываю окно программы…")
	time.Sleep(700 * time.Millisecond)
	return 0
}

func psExe() string {
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if fileExists(p) {
			return p
		}
	}
	return "powershell.exe"
}

// uiProc - процесс окна WPF.
type uiProc struct {
	cmd    *exec.Cmd
	script string
	out    *tailBuf
	done   chan struct{}
}

func startUI(port int, token string) (*uiProc, error) {
	exe, _ := os.Executable()
	script := filepath.Join(os.TempDir(), "scrcpy-fork-ui-"+strconv.Itoa(os.Getpid())+".ps1")
	// Windows PowerShell 5.1 читает скрипт без метки BOM как ANSI, поэтому русский текст ломается.
	data := append([]byte{0xEF, 0xBB, 0xBF}, []byte(uiScript)...)
	if err := os.WriteFile(script, data, 0o600); err != nil {
		return nil, err
	}
	cmd := exec.Command(psExe(), "-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-STA",
		"-File", script, "-Port", strconv.Itoa(port), "-Token", token, "-Exe", exe)
	hide(cmd)
	out := &tailBuf{}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		_ = os.Remove(script)
		return nil, err
	}
	p := &uiProc{cmd: cmd, script: script, out: out, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		_ = os.Remove(script)
		close(p.done)
	}()
	return p, nil
}

func (p *uiProc) kill() {
	if p != nil && p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

// engineFallback: окно не запустилось - работаем в консоли (если она есть) или сообщаем об ошибке.
func engineFallback(a *App, srv *ipcServer, reason string) int {
	a.shutdown()
	if srv != nil {
		srv.Close()
	}
	removeEngineInfo()
	if consoleHidden {
		setConsoleVisible(true)
		consoleHidden = false
	}
	if hasConsole() {
		fmt.Println("Окно интерфейса не запустилось:", reason)
		fmt.Println("Запускаю консольный интерфейс (его можно включить сразу: scrcpy-fork.exe --console).")
		fmt.Println()
		consoleMode = true
		fallbackReason = reason
		return runConsole()
	}
	messageBox("scrcpy fork", "Не удалось открыть окно интерфейса:\n"+reason+"\n\nЗапустите программу в терминале с ключом --console.")
	return 1
}

// runEngineMode - основной режим: движок в этом процессе, интерфейс - окно WPF.
func runEngineMode() int {
	a := newAppCore()
	srv, err := startIPC(a)
	if err != nil {
		return engineFallback(a, nil, "не удалось открыть локальный порт: "+err.Error())
	}
	a.ipc = srv
	writeEngineInfo(srv.port, srv.token)
	defer removeEngineInfo()
	a.publish() // окно сразу получит состояние

	// пока окно готовится, чёрная консоль (если она наша) не должна мозолить глаза
	ownConsole := ownsConsole()
	if ownConsole {
		setConsoleVisible(false)
		consoleHidden = true
	}
	ui, err := startUI(srv.port, srv.token)
	if err != nil {
		return engineFallback(a, srv, "не удалось запустить PowerShell: "+err.Error())
	}
	uiErr := ""
	select {
	case <-srv.helloCh:
	case msg := <-srv.errCh:
		uiErr = msg
	case <-ui.done:
		uiErr = "окно закрылось при запуске"
		if l := ui.out.Last(); l != "" {
			uiErr += ": " + l
		}
	case <-time.After(40 * time.Second):
		uiErr = "окно не отозвалось за 40 секунд"
	}
	if uiErr != "" {
		ui.kill()
		return engineFallback(a, srv, uiErr)
	}

	// окно работает: наша консоль больше не нужна
	if ownConsole {
		procFreeConsole.Call()
		consoleHidden = false
	}
	a.startup()

	doneCh := ui.done
	uiGone := false
	a.onShow = func() {
		if !uiGone {
			a.showSeq++
			return
		}
		// окно было закрыто (сессия при этом жила дальше) - открываем заново
		if nu, err := startUI(srv.port, srv.token); err == nil {
			ui = nu
			doneCh = nu.done
			uiGone = false
		}
	}

	last := time.Now()
	for !a.quit {
		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case fn := <-a.jobs:
			fn()
		case <-doneCh:
			uiGone = true
			doneCh = nil
		case <-timer.C:
		}
		timer.Stop()
		now := time.Now()
		dt := now.Sub(last).Seconds()
		last = now
		if dt > 0.5 {
			dt = 0.5
		}
		a.t += dt
		a.dt = dt
		a.tickReconnect()
		// окно исчезло (например, упало), а сессии нет - работать без интерфейса незачем
		if uiGone && a.sess == nil && !a.reconnecting && !a.busy {
			a.quit = true
		}
		a.publish()
	}

	// завершение: окно получает сигнал выхода, затем всё останавливается
	a.closing = true
	a.publish()
	select {
	case <-doneCh:
	case <-time.After(1500 * time.Millisecond):
	}
	ui.kill()
	a.shutdown()
	srv.Close()
	removeEngineInfo()
	if restartExe != "" {
		if err := startDetached(restartExe, "--restarted"); err != nil {
			messageBox("scrcpy fork", "Не удалось перезапустить программу после обновления:\n"+err.Error())
			return 1
		}
	}
	return 0
}
