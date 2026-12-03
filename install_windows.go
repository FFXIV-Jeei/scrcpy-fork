//go:build windows

package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// ЭТАП 5: мастер установки (обычный текстовый диалог до запуска «космического» интерфейса).

var (
	shell32                  = syscall.NewLazyDLL("shell32.dll")
	ole32                    = syscall.NewLazyDLL("ole32.dll")
	procSHGetKnownFolderPath = shell32.NewProc("SHGetKnownFolderPath")
	procCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")

	folderDesktop  = syscall.GUID{Data1: 0xB4BFCC3A, Data2: 0xDB2C, Data3: 0x424C, Data4: [8]byte{0xB0, 0x29, 0x7F, 0xE9, 0x9A, 0x87, 0xC6, 0x41}}
	folderPrograms = syscall.GUID{Data1: 0xA77F5D77, Data2: 0x2E2B, Data3: 0x44C3, Data4: [8]byte{0xA6, 0xA2, 0xAB, 0xA6, 0x01, 0x05, 0x4A, 0x51}}
)

// knownFolder возвращает системную папку пользователя (учитывает перенос Рабочего стола в OneDrive).
func knownFolder(id syscall.GUID) string {
	var p *uint16
	r, _, _ := procSHGetKnownFolderPath.Call(uintptr(unsafe.Pointer(&id)), 0, 0, uintptr(unsafe.Pointer(&p)))
	if p == nil {
		return ""
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	if r != 0 {
		return ""
	}
	var buf []uint16
	for ptr := unsafe.Pointer(p); len(buf) < 32768; ptr = unsafe.Add(ptr, 2) {
		c := *(*uint16)(ptr)
		if c == 0 {
			break
		}
		buf = append(buf, c)
	}
	return syscall.UTF16ToString(buf)
}

func desktopDir() string {
	if d := knownFolder(folderDesktop); d != "" {
		return d
	}
	if h := os.Getenv("USERPROFILE"); h != "" {
		return filepath.Join(h, "Desktop")
	}
	return ""
}

func startMenuDir() string {
	if d := knownFolder(folderPrograms); d != "" {
		return d
	}
	if a := os.Getenv("APPDATA"); a != "" {
		return filepath.Join(a, `Microsoft\Windows\Start Menu\Programs`)
	}
	return ""
}

// installPointerPath - указатель на установку, чтобы повторный запуск Setup.exe из «Загрузок»
// нашёл уже установленную программу.
func installPointerPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return ""
	}
	return filepath.Join(base, "scrcpy-fork", installMarker)
}

func createShortcut(lnk, target, workDir string) error {
	if err := os.MkdirAll(filepath.Dir(lnk), 0o755); err != nil {
		return err
	}
	_ = os.Remove(lnk)
	out := runPS(context.Background(), 30*time.Second, shortcutScript(lnk, target, workDir))
	if !fileExists(lnk) {
		if out == "" {
			out = "файл ярлыка не создан"
		}
		return fmt.Errorf("%s", out)
	}
	return nil
}

type prompter struct{ r *bufio.Reader }

func (p prompter) line(prompt string) string {
	fmt.Print(prompt)
	s, _ := p.r.ReadString('\n')
	return strings.TrimSpace(s)
}

func (p prompter) choice(title string, options []string, def int) int {
	fmt.Println(title)
	for i, o := range options {
		mark := " "
		if i+1 == def {
			mark = "*"
		}
		fmt.Printf("  %s %d) %s\n", mark, i+1, o)
	}
	for {
		v, ok := parseChoice(p.line(fmt.Sprintf("Номер [%d]: ", def)), len(options), def)
		if ok {
			fmt.Println()
			return v
		}
		fmt.Println("  Введите номер из списка или нажмите Enter.")
	}
}

func (p prompter) yesNo(prompt string, def bool) bool {
	hint := "Д/н"
	if !def {
		hint = "д/Н"
	}
	for {
		v, ok := parseYesNo(p.line(prompt+" ["+hint+"]: "), def)
		if ok {
			return v
		}
		fmt.Println("  Ответьте «д» или «н».")
	}
}

func pause(p prompter) { p.line("Нажмите Enter для выхода...") }

// runInstaller показывает мастер установки. handled=true: работа закончена, code - код выхода.
// handled=false: пользователь выбрал запуск отсюда без установки - продолжаем как обычно.
func runInstaller() (code int, handled bool) {
	p := prompter{bufio.NewReader(os.Stdin)}
	self, err := os.Executable()
	if err != nil {
		fmt.Println("Не удалось определить путь программы:", err)
		pause(p)
		return 1, true
	}
	fmt.Println()
	fmt.Println("  scrcpy fork - установка (" + version + ")")
	fmt.Println("  Зеркало и управление Android с ПК по Wi-Fi")
	fmt.Println()

	dir, fixedDir := "", false
	if ptr := installPointerPath(); ptr != "" {
		if in, ok := readInstallInfo(ptr); ok && fileExists(in.Exe) && !sameFile(in.Exe, self) {
			fmt.Println("Программа уже установлена:", in.Dir)
			fmt.Println()
			switch p.choice("Что сделать?", []string{
				"Запустить установленную",
				"Заменить её программу этой версией (настройки сохранятся)",
				"Установить в другое место",
				"Запустить отсюда без установки",
			}, 1) {
			case 1:
				return runRestarted(in.Exe), true
			case 2:
				dir, fixedDir = in.Dir, true
			case 4:
				return 0, false
			}
		}
	}
	if dir == "" {
		if p.choice("Это первый запуск вне папки установки.", []string{
			"Установить программу",
			"Запустить отсюда без установки",
		}, 1) == 2 {
			return 0, false
		}
	}

	if !fixedDir {
		def := filepath.Join(desktopDir(), installFolder)
		if desktopDir() == "" {
			def = filepath.Join(os.Getenv("USERPROFILE"), installFolder)
		}
		fmt.Println("Куда установить? Папка будет создана, дальше с ней можно делать что угодно.")
		for {
			d, err := normalizeInstallDir(p.line("Папка ["+def+"]: "), def)
			if err != nil {
				fmt.Println("  " + err.Error())
				continue
			}
			if dirIsNonEmpty(d) && !isInstalledLayout(d) {
				if !p.yesNo("  В папке уже есть другие файлы. Всё равно установить сюда?", false) {
					continue
				}
			}
			dir = d
			break
		}
		fmt.Println()
	}

	sc := p.choice("Ярлыки:", []string{
		"На Рабочий стол",
		"В меню Пуск",
		"И на Рабочий стол, и в меню Пуск",
		"Не нужны",
	}, shBoth)

	fmt.Println("Установка в:", dir)
	if !p.yesNo("Начать?", true) {
		fmt.Println("Отменено.")
		return 0, true
	}
	fmt.Println()

	target := filepath.Join(dir, installExeName)
	fmt.Println("[1/3] Копирую программу…")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Println("Не удалось создать папку:", err)
		pause(p)
		return 1, true
	}
	if err := installCopyExe(self, target); err != nil {
		fmt.Println("Не удалось скопировать программу:", err)
		fmt.Println("Выберите другую папку (например, на рабочем столе) и повторите.")
		pause(p)
		return 1, true
	}
	if err := os.WriteFile(filepath.Join(dir, "start.bat"), []byte(startBatContent()), 0o644); err != nil {
		fmt.Println("  start.bat не создан:", err)
	}
	info := newInstallInfo(dir)
	if err := writeJSONFile(filepath.Join(dir, installMarker), info); err != nil {
		fmt.Println("  Метка установки не записана:", err)
	}
	if ptr := installPointerPath(); ptr != "" {
		_ = writeJSONFile(ptr, info)
	}

	fmt.Println("[2/3] Ярлыки…")
	paths := shortcutPaths(sc, desktopDir(), startMenuDir())
	if sc != shNone && len(paths) == 0 {
		fmt.Println("  Не удалось найти папки для ярлыков.")
	}
	for _, lnk := range paths {
		if err := createShortcut(lnk, target, dir); err != nil {
			fmt.Println("  Ярлык не создан ("+lnk+"):", err)
		} else {
			fmt.Println("  Создан:", lnk)
		}
	}

	fmt.Println("[3/3] Запускаю установленную программу (scrcpy скачается при первом запуске)…")
	fmt.Println()
	return runRestarted(target), true
}

func sameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}
