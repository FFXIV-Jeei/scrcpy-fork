package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ЭТАП 5, чистая логика установщика (без обращений к Windows API - её проверяют тесты).

const (
	installExeName = "scrcpy-fork.exe" // постоянный файл в корне папки установки (на него ведут ярлыки)
	installMarker  = "install.json"    // метка «здесь установлено» рядом с программой
	installFolder  = "scrcpy-fork"     // имя папки по умолчанию
	shortcutName   = "scrcpy fork"
)

// Выбор ярлыков.
const (
	shDesktop = 1
	shStart   = 2
	shBoth    = 3
	shNone    = 4
)

// installInfo - содержимое install.json (и указателя в %LOCALAPPDATA%).
type installInfo struct {
	Dir     string `json:"dir"`
	Exe     string `json:"exe"`
	Version string `json:"version"`
	Time    string `json:"time"`
}

// isInstalledLayout: true, если рядом с программой уже «живая» установка (метка, настройки или
// папка scrcpy). Тогда установщик не показывается: это обычный запуск (в том числе старой
// переносной копии или папки, куда форк уже ставили).
func isInstalledLayout(dir string) bool {
	for _, name := range []string{installMarker, "config.json", "ui.json", "scrcpy"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// wantsInstaller решает, показывать ли мастер установки.
func wantsInstaller(args []string, exeDir string) bool {
	force := false
	for _, a := range args {
		switch a {
		case "--no-install", "--restarted":
			return false
		case "--install":
			force = true
		}
	}
	return force || !isInstalledLayout(exeDir)
}

// parseChoice разбирает ответ «номер из списка»: пусто - значение по умолчанию.
func parseChoice(s string, n, def int) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return def, true
	}
	v := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		v = v*10 + int(r-'0')
		if v > 1000 {
			return 0, false
		}
	}
	if v < 1 || v > n {
		return 0, false
	}
	return v, true
}

// parseYesNo: «д/да/y/yes» и «н/нет/n/no»; пусто - значение по умолчанию.
func parseYesNo(s string, def bool) (val, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return def, true
	case "д", "да", "y", "yes", "1":
		return true, true
	case "н", "нет", "n", "no", "0":
		return false, true
	}
	return false, false
}

var rePercent = regexp.MustCompile(`%([^%\\/:*?"<>|]+)%`)

// normalizeInstallDir приводит введённый путь к полному: убирает кавычки, раскрывает %VAR%,
// пусто = значение по умолчанию. Корень диска и относительные пути не принимаются.
func normalizeInstallDir(in, def string) (string, error) {
	s := strings.TrimSpace(in)
	s = strings.Trim(s, `"'`)
	s = strings.TrimSpace(s)
	if s == "" {
		s = def
	}
	s = rePercent.ReplaceAllStringFunc(s, func(m string) string {
		if v := os.Getenv(m[1 : len(m)-1]); v != "" {
			return v
		}
		return m
	})
	if !filepath.IsAbs(s) {
		return "", errors.New("нужен полный путь, например C:\\Games\\scrcpy-fork")
	}
	s = filepath.Clean(s)
	if filepath.Dir(s) == s {
		return "", errors.New("корень диска не подходит - укажите папку внутри диска")
	}
	return s, nil
}

// dirIsNonEmpty: папка существует и в ней что-то есть.
func dirIsNonEmpty(dir string) bool {
	ents, err := os.ReadDir(dir)
	return err == nil && len(ents) > 0
}

// startBatContent - start.bat для совместимости со старой версией (раньше он запускал скрипт).
func startBatContent() string {
	return "@echo off\r\n\"%~dp0" + installExeName + "\"\r\n"
}

// shortcutPaths - куда класть ярлыки при данном выборе.
func shortcutPaths(choice int, desktop, start string) []string {
	var out []string
	if (choice == shDesktop || choice == shBoth) && desktop != "" {
		out = append(out, filepath.Join(desktop, shortcutName+".lnk"))
	}
	if (choice == shStart || choice == shBoth) && start != "" {
		out = append(out, filepath.Join(start, shortcutName+".lnk"))
	}
	return out
}

// psQuote оформляет строку для одинарных кавычек PowerShell.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// shortcutScript - скрипт PowerShell, создающий .lnk (WScript.Shell).
func shortcutScript(lnk, target, workDir string) string {
	return "$ErrorActionPreference='Stop'\n" +
		"$s=New-Object -ComObject WScript.Shell\n" +
		"$l=$s.CreateShortcut(" + psQuote(lnk) + ")\n" +
		"$l.TargetPath=" + psQuote(target) + "\n" +
		"$l.WorkingDirectory=" + psQuote(workDir) + "\n" +
		"$l.IconLocation=" + psQuote(target+",0") + "\n" +
		"$l.Description='scrcpy fork'\n" +
		"$l.Save()\n"
}

// installCopyExe копирует программу в dst. Существующий файл (не запущенный: единственный
// экземпляр гарантирует мьютекс) переименовывается в .old и удаляется.
func installCopyExe(src, dst string) error {
	if a, err := os.Stat(src); err == nil {
		if b, err := os.Stat(dst); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		if st, e := os.Stat(src); e == nil && st.Size() != n {
			err = fmt.Errorf("скопировано %d байт из %d", n, st.Size())
		}
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		if err := replaceSelf(dst, tmp); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		_ = os.Remove(dst + ".old")
		return nil
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func readInstallInfo(path string) (installInfo, bool) {
	data, err := readJSONFile(path)
	if err != nil {
		return installInfo{}, false
	}
	var in installInfo
	if json.Unmarshal(data, &in) != nil || in.Exe == "" {
		return installInfo{}, false
	}
	return in, true
}

func newInstallInfo(dir string) installInfo {
	return installInfo{
		Dir: dir, Exe: filepath.Join(dir, installExeName),
		Version: version, Time: time.Now().Format(time.RFC3339),
	}
}
