package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// tailBuf хранит последние байты вывода процесса (для показа причины сбоя).
type tailBuf struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = t.b[len(t.b)-4096:]
	}
	return len(p), nil
}

func (t *tailBuf) Last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.ReplaceAll(string(t.b), "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// Session - запущенный scrcpy.
type Session struct {
	cmd     *exec.Cmd
	out     *tailBuf
	started time.Time
	killed  bool
	restart bool
	done    chan struct{} // закрывается, когда процесс scrcpy завершился
}

// Профили качества из старой версии (меньше трафика - меньше лагов).
var profiles = [][]string{
	{"--max-size=1024", "--video-bit-rate=2M", "--max-fps=24", "--video-buffer=40", "--no-audio"},
	{"--max-size=1280", "--video-bit-rate=4M", "--max-fps=30", "--video-buffer=20", "--no-audio"},
	{"--video-bit-rate=8M", "--max-fps=60", "--no-audio"},
}

func (a *App) toolsOK() bool {
	if a.adb == nil || a.adb.Exe == "" || a.adb.Scrcpy == "" {
		a.sayFor("Не найдены adb.exe и scrcpy.exe — «Проверить обновления» в настройках скачает их, либо положите папку scrcpy рядом с программой", 8)
		return false
	}
	return true
}

func (a *App) scrcpyHelp(ctx context.Context) string {
	a.helpMu.Lock()
	defer a.helpMu.Unlock()
	if a.help == "" {
		a.help, _ = runHidden(ctx, 8*time.Second, a.adb.Scrcpy, "--help")
	}
	return a.help
}

// buildArgs собирает аргументы scrcpy; опции, которых эта версия не знает, пропускаются.
func (a *App) buildArgs(ctx context.Context, target, extra string, quality int, audio, borderless bool) []string {
	args := []string{"-s", target}
	args = append(args, strings.Fields(extra)...)
	help := a.scrcpyHelp(ctx)
	if borderless && (help == "" || strings.Contains(help, "--window-borderless")) {
		args = append(args, "--window-borderless")
	}
	for _, o := range profiles[clampI(quality, 0, len(profiles)-1)] {
		if audio && o == "--no-audio" {
			continue
		}
		name := strings.SplitN(o, "=", 2)[0]
		if help == "" || strings.Contains(help, name) {
			args = append(args, o)
		}
	}
	return args
}

func badConnect(out string) bool { return reFail.MatchString(out) }

func withWarn(msg, warn string) string {
	if warn == "" {
		return msg
	}
	return msg + " · " + warn
}

// startSession: поднимает путь к телефону, подключает ADB, при необходимости разблокирует
// телефон и запускает scrcpy.
func (a *App) startSession(unlock bool) { a.startSessionAuto(unlock, false) }

func (a *App) startSessionAuto(unlock, auto bool) {
	if a.conf.DeviceIp == "" {
		a.openWizard()
		return
	}
	if !a.toolsOK() {
		return
	}
	conf := a.conf
	lk, swipe, pbox := conf.lock(), conf.swipe(), conf.patternBox()
	quality, audio, borderless := a.cfg.Quality, a.cfg.Audio, a.cfg.PhoneWindow
	a.startJob("Подключаюсь к "+conf.target()+"…", func(ctx context.Context, status func(string)) func() {
		a.adb.StartServer(ctx)
		target, warn := a.ensurePath(ctx, conf, status)
		status("Подключаюсь к " + target + "…")
		out := a.adb.Connect(ctx, target)
		if badConnect(out) {
			return func() { a.connectFailed(auto, withWarn("Не удалось подключиться: "+out, warn)) }
		}
		if !a.adb.WaitDevice(ctx, target, 15, status) {
			return func() {
				a.connectFailed(auto, withWarn("Телефон не отвечает. Проверьте Wi-Fi и «Отладку по Wi-Fi»", warn))
			}
		}
		unlockRes := ""
		if unlock {
			status("Разблокирую телефон…")
			unlockRes = a.adb.Unlock(ctx, target, lk, swipe, pbox)
		}
		status("Запускаю scrcpy…")
		args := a.buildArgs(ctx, target, conf.ScrcpyArgs, quality, audio, borderless)
		cmd := exec.Command(a.adb.Scrcpy, args...)
		hide(cmd)
		cmd.Dir = filepath.Dir(a.adb.Scrcpy)
		cmd.Env = append(os.Environ(), "ADB="+a.adb.Exe)
		cmd.WaitDelay = 2 * time.Second
		tail := &tailBuf{}
		cmd.Stdout, cmd.Stderr = tail, tail
		if err := cmd.Start(); err != nil {
			return func() { a.sayFor("Не удалось запустить scrcpy: "+err.Error(), 7) }
		}
		s := &Session{cmd: cmd, out: tail, started: time.Now(), done: make(chan struct{})}
		go func() {
			_ = cmd.Wait()
			close(s.done)
			a.post(func() { a.onSessionExit(s) })
		}()
		return func() {
			if msg, bad := unlockMessage(unlockRes); bad {
				a.sayFor(msg, 9)
			}
			a.sess = s
			a.sessTarget = target
			a.powerOn = true
			if borderless {
				go decorateWindow(s.cmd.Process.Pid, s.done)
			}
			a.refreshPhoneVolume()
			a.sayFor(withWarn("scrcpy запущен", warn), 5)
		}
	})
}

func (a *App) connectFailed(auto bool, msg string) {
	if auto {
		a.scheduleReconnect(msg, 0)
		return
	}
	a.sayFor(msg, 8)
}

func (a *App) stopSession() {
	if a.sess != nil {
		a.sess.killed = true
		_ = a.sess.cmd.Process.Kill()
	}
}

// stopOrCancel - клавиша X: остановить scrcpy или отменить ожидание переподключения.
func (a *App) stopOrCancel() {
	switch {
	case a.reconnecting:
		a.reconnecting = false
		a.fails = 0
		a.say("Автопереподключение отменено")
	case a.sess != nil:
		a.stopSession()
	}
}

// restartSession перезапускает scrcpy с новыми параметрами, если он сейчас работает.
func (a *App) restartSession(why string) {
	if a.sess != nil && !a.sess.restart {
		a.sess.restart = true
		_ = a.sess.cmd.Process.Kill()
		a.say(why + " — перезапускаю scrcpy")
	}
}

// qualityChanged перезапускает scrcpy с новым профилем, если он сейчас работает.
func (a *App) qualityChanged() {
	a.restartSession("Профиль: " + qualityNames[clampI(a.cfg.Quality, 0, 2)])
}

func (a *App) onSessionExit(s *Session) {
	if a.sess != s {
		return
	}
	a.sess = nil
	a.sessTarget = ""
	a.powerOn = false
	if s.restart {
		a.startSession(false)
		return
	}
	if s.killed {
		return
	}
	code := -1
	if s.cmd.ProcessState != nil {
		code = s.cmd.ProcessState.ExitCode()
	}
	if code == 0 {
		a.fails = 0
		a.say("Окно scrcpy закрыто")
		return
	}
	last := s.out.Last()
	if !a.cfg.Reconnect {
		a.sayFor(fmt.Sprintf("scrcpy завершился (код %d): %s", code, last), 8)
		return
	}
	a.scheduleReconnect(fmt.Sprintf("код %d: %s", code, last), time.Since(s.started))
}

// scheduleReconnect - сторожевой таймер: через 3 секунды пробуем подключиться снова;
// после 3 быстрых неудач подряд останавливаемся и показываем причину.
func (a *App) scheduleReconnect(reason string, lived time.Duration) {
	if lived < 4*time.Second {
		a.fails++
	} else {
		a.fails = 0
	}
	if a.fails >= 3 {
		a.fails = 0
		a.sayFor("Сторожевой таймер: 3 неудачи подряд. "+reason, 10)
		return
	}
	a.reconnecting = true
	a.reconnectAt = a.t + 3
	a.sayFor("Связь потеряна. Переподключение через 3 с · X — отмена", 3.2)
}

// tickReconnect вызывается каждый кадр: запускает отложенное переподключение.
func (a *App) tickReconnect() {
	if !a.reconnecting || a.t < a.reconnectAt || a.busy {
		return
	}
	a.reconnecting = false
	if p := a.getPath(); p != nil && a.adb != nil {
		go a.adb.Disconnect(context.Background(), p.target)
	}
	a.startSessionAuto(false, true)
}

// unlockNow разблокирует телефон без запуска scrcpy.
func (a *App) unlockNow() {
	if a.conf.DeviceIp == "" {
		a.openWizard()
		return
	}
	if !a.toolsOK() {
		return
	}
	conf := a.conf
	lk, swipe, pbox := conf.lock(), conf.swipe(), conf.patternBox()
	a.startJob("Разблокирую телефон…", func(ctx context.Context, status func(string)) func() {
		a.adb.StartServer(ctx)
		target, _ := a.ensurePath(ctx, conf, status)
		a.adb.Connect(ctx, target)
		res := a.adb.Unlock(ctx, target, lk, swipe, pbox)
		return func() {
			if msg, bad := unlockMessage(res); msg != "" {
				if bad {
					a.sayFor(msg, 9)
				} else {
					a.sayFor(msg, 6)
				}
			}
		}
	})
}

// reconnect переподключает ADB по Wi-Fi (клавиша R в старой версии).
func (a *App) reconnect() {
	if a.conf.DeviceIp == "" {
		a.openWizard()
		return
	}
	if !a.toolsOK() {
		return
	}
	conf := a.conf
	a.startJob("Переподключаю ADB…", func(ctx context.Context, status func(string)) func() {
		a.adb.StartServer(ctx)
		target, warn := a.ensurePath(ctx, conf, status)
		a.adb.Disconnect(ctx, target)
		out := a.adb.Connect(ctx, target)
		ok := !badConnect(out) && a.adb.WaitDevice(ctx, target, 8, status)
		return func() {
			if ok {
				a.sayFor(withWarn("ADB подключён: "+target, warn), 5)
			} else {
				a.sayFor("Не удалось переподключиться: "+out, 7)
			}
		}
	})
}

func (a *App) shutdown() {
	a.cancelJob()
	a.reconnecting = false
	if a.sess != nil {
		a.sess.killed = true
		_ = a.sess.cmd.Process.Kill()
	}
	a.stopPath()
}
