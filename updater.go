package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var (
	restartExe  string // не пусто - после выхода запустить обновлённую программу
	restartNote string
	restarted   bool // эта копия запущена после самообновления (--restarted)
)

// updatePlan - что и как проверять.
type updatePlan struct {
	Scrcpy, Fork bool
	Mode         int // 0 авто, 1 только зеркала, 2 только GitHub
	Mirrors      []string
	ADB          *ADB // текущий scrcpy/adb (nil - не установлен)
	CurFork      string
}

// updateResult - итог проверки/установки.
type updateResult struct {
	Checked   bool // хотя бы один ответ от GitHub получен
	Installed bool // scrcpy установлен/обновлён
	OldTag    string
	NewTag    string
	ForkTag   string
	Restart   string // путь к новому exe, если форк заменён
	Notes     []string
	Err       string // главная проблема (показывается дольше)
}

// runUpdates выполняет проверку и установку (в фоновом потоке). Сначала scrcpy, потом форк:
// после замены форка программа перезапускается, поэтому он идёт последним.
func runUpdates(ctx context.Context, p updatePlan, status func(string), progress func(done, total int64)) updateResult {
	var res updateResult
	client := newHTTP()
	tmp := filepath.Join(os.TempDir(), "scrcpy-fork-update")
	_ = os.MkdirAll(tmp, 0o755)
	defer os.RemoveAll(tmp)

	if p.Scrcpy {
		status("Проверяю обновления scrcpy…")
		rel, err := fetchRelease(ctx, client, scrcpyRepo)
		if err != nil {
			if ctx.Err() != nil {
				return res
			}
			if p.ADB == nil {
				res.Err = "Не удалось узнать версию scrcpy: " + err.Error() +
					" · без официальной контрольной суммы (api.github.com) скачивать нельзя"
			} else {
				res.Notes = append(res.Notes, "scrcpy: нет связи с GitHub")
			}
		} else {
			res.Checked = true
			cur := currentScrcpyTag(ctx, p.ADB)
			res.OldTag = cur
			if p.ADB == nil || cur == "" || newerVer(rel.Tag, cur) {
				if err := installScrcpy(ctx, client, rel, p, tmp, status, progress, &res); err != nil && ctx.Err() == nil {
					if p.ADB == nil {
						res.Err = err.Error()
					} else {
						res.Notes = append(res.Notes, err.Error())
					}
				}
			}
		}
	}
	if ctx.Err() != nil {
		return res
	}
	if p.Fork {
		if err := updateFork(ctx, client, p, tmp, status, progress, &res); err != nil && ctx.Err() == nil {
			res.Notes = append(res.Notes, "форк: "+err.Error())
		}
	}
	return res
}

func installScrcpy(ctx context.Context, client *http.Client, rel *ghRelease, p updatePlan, tmp string,
	status func(string), progress func(done, total int64), res *updateResult) error {
	asset, ok := pickAsset(rel, reScrcpyZip)
	if !ok {
		return errors.New("в релизе scrcpy нет архива для Windows (win64)")
	}
	want := sha256For(rel, asset)
	if want == "" {
		return fmt.Errorf("в релизе scrcpy %s нет контрольной суммы SHA-256 — без проверки не устанавливаю", rel.Tag)
	}
	zipPath := filepath.Join(tmp, asset.Name)
	status("Скачиваю scrcpy " + rel.Tag + "…")
	_, err := downloadVerified(ctx, client, sourceURLs(asset.URL, p.Mode, p.Mirrors), zipPath, dlOpts{
		Want: want, Size: asset.Size, Progress: progress,
		Status: func(label string) { status("Скачиваю scrcpy " + rel.Tag + " · " + label) },
	})
	if err != nil {
		return fmt.Errorf("не удалось скачать scrcpy %s: %v", rel.Tag, err)
	}
	progress(0, 0)
	status("Устанавливаю scrcpy " + rel.Tag + "…")
	if p.ADB != nil {
		p.ADB.Run(ctx, 10*time.Second, "kill-server") // отпустить файлы старой версии
	}
	leaf, err := installScrcpyZip(ctx, zipPath, filepath.Join(appDir(), "scrcpy"), rel.Tag)
	if err != nil {
		return fmt.Errorf("не удалось установить scrcpy %s: %v", rel.Tag, err)
	}
	pruneOldVersions(ctx, filepath.Join(appDir(), "scrcpy"), leaf)
	res.Installed, res.NewTag = true, rel.Tag
	return nil
}

func updateFork(ctx context.Context, client *http.Client, p updatePlan, tmp string,
	status func(string), progress func(done, total int64), res *updateResult) error {
	status("Проверяю обновление форка…")
	rel, err := fetchRelease(ctx, client, forkRepo)
	if err != nil {
		if errors.Is(err, errNoRelease) {
			res.Checked = true
			return nil
		}
		return err
	}
	res.Checked = true
	if !newerVer(rel.Tag, p.CurFork) {
		return nil
	}
	asset, ok := pickAsset(rel, reForkExe)
	if !ok {
		return fmt.Errorf("в релизе %s нет файла scrcpy-fork.exe", rel.Tag)
	}
	want := sha256For(rel, asset)
	if want == "" {
		return fmt.Errorf("в релизе %s нет контрольной суммы SHA-256 — без проверки не обновляю", rel.Tag)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	newPath := exe + ".new"
	status("Скачиваю форк " + rel.Tag + "…")
	_, err = downloadVerified(ctx, client, sourceURLs(asset.URL, p.Mode, p.Mirrors), newPath, dlOpts{
		Want: want, Size: asset.Size, Progress: progress,
		Status: func(label string) { status("Скачиваю форк " + rel.Tag + " · " + label) },
	})
	if err != nil {
		return fmt.Errorf("не удалось скачать %s: %v", rel.Tag, err)
	}
	progress(0, 0)
	if err := replaceSelf(exe, newPath); err != nil {
		_ = os.Remove(newPath)
		return fmt.Errorf("не удалось заменить программу: %v", err)
	}
	res.ForkTag, res.Restart = rel.Tag, exe
	return nil
}

// cleanupUpdateLeftovers убирает остатки прошлых обновлений (.old, .new, временная папка).
func cleanupUpdateLeftovers() {
	if exe, err := os.Executable(); err == nil {
		_ = os.Remove(exe + ".old")
		_ = os.Remove(exe + ".new")
	}
	_ = os.RemoveAll(filepath.Join(appDir(), "scrcpy", ".stage"))
}

// runRestarted запускает обновлённую программу в этой же консоли и ждёт её завершения.
// Флаг --restarted: мьютекс единственного экземпляра пока держит эта (старая) копия.
func runRestarted(exe string) int {
	args := []string{"--restarted"}
	if consoleMode {
		args = append(args, "--console")
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Println("Не удалось перезапустить программу:", err)
		return 1
	}
	return 0
}

// ---------------------------------------------------------------- связь с интерфейсом

func (a *App) mirrorList() []string { return normalizeMirrors(a.cfg.Mirrors) }

// autoUpdatePlan: что проверять при запуске. Успешная проверка не повторяется 10 минут,
// если scrcpy уже установлен.
func (a *App) autoUpdatePlan() (scr, fork bool) {
	scr = a.adb == nil || a.cfg.AutoScrcpy
	fork = a.cfg.AutoFork && forkUpdatable() && !restarted
	if a.adb != nil && time.Now().Unix()-a.cfg.LastCheck < 600 {
		scr, fork = false, false
	}
	return
}

// startUpdates проверяет и ставит обновления. manual - по кнопке (проверяет всё и сообщает «обновлений нет»).
// then вызывается после завершения или отмены (Esc): например, открыть мастер выбора телефона.
func (a *App) startUpdates(manual bool, then func()) {
	var scr, fork bool
	if manual {
		if a.sess != nil || a.reconnecting {
			a.say("Сначала остановите scrcpy (X)")
			return
		}
		scr, fork = true, forkUpdatable()
	} else {
		scr, fork = a.autoUpdatePlan()
	}
	if !scr && !fork {
		if then != nil {
			then()
		}
		return
	}
	plan := updatePlan{Scrcpy: scr, Fork: fork, Mode: a.cfg.Mirror, Mirrors: a.mirrorList(), ADB: a.adb, CurFork: version}
	a.updCancel = then
	a.startJob("Проверяю обновления…", func(ctx context.Context, status func(string)) func() {
		res := runUpdates(ctx, plan, status, func(done, total int64) {
			if total <= 0 {
				a.setProgress(0, 0)
			} else {
				a.setProgress(int(done), int(total))
			}
		})
		return func() {
			a.updCancel = nil
			a.finishUpdates(res, manual, then)
		}
	})
}

func (a *App) finishUpdates(res updateResult, manual bool, then func()) {
	if res.Checked {
		a.cfg.LastCheck = time.Now().Unix()
		a.save()
	}
	if res.Installed {
		a.adb = findTools()
		a.helpMu.Lock()
		a.help = ""
		a.helpMu.Unlock()
		a.stopPath()
	}
	if res.Restart != "" {
		restartExe = res.Restart
		restartNote = "Форк обновлён до " + res.ForkTag + ". Перезапускаю…"
		a.quit = true
		return
	}
	if then != nil {
		then()
	}
	if res.Err != "" {
		a.sayFor(res.Err, 10)
		return
	}
	var parts []string
	if res.Installed {
		if res.OldTag != "" {
			parts = append(parts, "scrcpy "+res.OldTag+" → "+res.NewTag)
		} else {
			parts = append(parts, "scrcpy "+res.NewTag+" установлен")
		}
	}
	parts = append(parts, res.Notes...)
	switch {
	case len(parts) > 0:
		a.sayFor(strings.Join(parts, " · "), 8)
	case manual:
		a.say("Обновлений нет")
	}
}

// scrcpyVersionText - строка «Версия scrcpy» в настройках (без запуска процессов).
func (a *App) scrcpyVersionText() string {
	if a.adb == nil {
		return "не установлен"
	}
	if t := scrcpyTagFromPath(a.adb); t != "" {
		return t
	}
	return "найден, версия неизвестна"
}
