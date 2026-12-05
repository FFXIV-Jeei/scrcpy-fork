package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseChoice(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		def  int
		want int
		ok   bool
	}{
		{"", 4, 3, 3, true},
		{" 2 ", 4, 3, 2, true},
		{"4", 4, 3, 4, true},
		{"5", 4, 3, 0, false},
		{"0", 4, 3, 0, false},
		{"a", 4, 3, 0, false},
		{"99999999999", 4, 3, 0, false},
	}
	for _, c := range cases {
		got, ok := parseChoice(c.in, c.n, c.def)
		if got != c.want || ok != c.ok {
			t.Errorf("parseChoice(%q)=%d,%v want %d,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestParseYesNo(t *testing.T) {
	cases := []struct {
		in       string
		def      bool
		val, ok  bool
	}{
		{"", true, true, true},
		{"", false, false, true},
		{"Да", false, true, true},
		{"н", true, false, true},
		{"YES", false, true, true},
		{"no", true, false, true},
		{"мб", true, false, false},
	}
	for _, c := range cases {
		v, ok := parseYesNo(c.in, c.def)
		if v != c.val || ok != c.ok {
			t.Errorf("parseYesNo(%q)=%v,%v want %v,%v", c.in, v, ok, c.val, c.ok)
		}
	}
}

func TestNormalizeInstallDir(t *testing.T) {
	base := t.TempDir()
	def := filepath.Join(base, "def")
	if got, err := normalizeInstallDir("", def); err != nil || got != def {
		t.Errorf("пусто: %q %v", got, err)
	}
	q := `"` + filepath.Join(base, "a", "..", "b") + `"`
	if got, err := normalizeInstallDir(q, def); err != nil || got != filepath.Join(base, "b") {
		t.Errorf("кавычки и ..: %q %v", got, err)
	}
	t.Setenv("SF_TEST_DIR", base)
	if got, err := normalizeInstallDir("%SF_TEST_DIR%"+string(os.PathSeparator)+"x", def); err != nil || got != filepath.Join(base, "x") {
		t.Errorf("%%VAR%%: %q %v", got, err)
	}
	if _, err := normalizeInstallDir("relative/dir", def); err == nil {
		t.Error("относительный путь должен отклоняться")
	}
	if _, err := normalizeInstallDir(filepath.VolumeName(base)+string(os.PathSeparator), def); err == nil {
		t.Error("корень диска должен отклоняться")
	}
}

func TestWantsInstaller(t *testing.T) {
	dir := t.TempDir()
	if !wantsInstaller(nil, dir) {
		t.Error("пустая папка: нужен установщик")
	}
	if wantsInstaller([]string{"--no-install"}, dir) || wantsInstaller([]string{"--restarted"}, dir) {
		t.Error("--no-install и --restarted отключают установщик")
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if wantsInstaller(nil, dir) {
		t.Error("есть config.json: это уже установка")
	}
	if !wantsInstaller([]string{"--install"}, dir) {
		t.Error("--install включает установщик принудительно")
	}
	d2 := t.TempDir()
	_ = os.Mkdir(filepath.Join(d2, "scrcpy"), 0o755)
	if wantsInstaller(nil, d2) {
		t.Error("есть папка scrcpy: это уже установка")
	}
}

func TestShortcutPathsAndScript(t *testing.T) {
	if got := shortcutPaths(shNone, "D", "S"); len(got) != 0 {
		t.Errorf("none: %v", got)
	}
	if got := shortcutPaths(shDesktop, "D", "S"); len(got) != 1 || !strings.HasPrefix(got[0], "D") {
		t.Errorf("desktop: %v", got)
	}
	if got := shortcutPaths(shStart, "D", "S"); len(got) != 1 || !strings.HasPrefix(got[0], "S") {
		t.Errorf("start: %v", got)
	}
	if got := shortcutPaths(shBoth, "D", ""); len(got) != 1 {
		t.Errorf("both без Пуска: %v", got)
	}
	if got := shortcutPaths(shBoth, "D", "S"); len(got) != 2 {
		t.Errorf("both: %v", got)
	}
	s := shortcutScript(`C:\Users\O'Neil\x.lnk`, `C:\a\scrcpy-fork.exe`, `C:\a`)
	if !strings.Contains(s, `'C:\Users\O''Neil\x.lnk'`) || !strings.Contains(s, "WScript.Shell") {
		t.Errorf("скрипт ярлыка: %s", s)
	}
}

func TestStartBat(t *testing.T) {
	b := startBatContent()
	if !strings.Contains(b, installExeName) || !strings.Contains(b, "%~dp0") || !strings.Contains(b, "\r\n") {
		t.Errorf("start.bat: %q", b)
	}
}

func TestInstallCopyExe(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "src.exe")
	dst := filepath.Join(d, "inst", installExeName)
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	if err := os.WriteFile(src, []byte("v1-data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installCopyExe(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "v1-data" {
		t.Fatalf("копия: %q", b)
	}
	// повторная установка поверх существующего файла
	if err := os.WriteFile(src, []byte("v2-longer-data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installCopyExe(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "v2-longer-data" {
		t.Fatalf("замена: %q", b)
	}
	for _, left := range []string{dst + ".new", dst + ".old"} {
		if fileExists(left) {
			t.Errorf("остался временный файл %s", left)
		}
	}
	// копирование файла в самого себя ничего не ломает
	if err := installCopyExe(dst, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "v2-longer-data" {
		t.Fatalf("самокопия: %q", b)
	}
}

func TestInstallInfoRoundTrip(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "x", installMarker)
	in := newInstallInfo(d)
	if err := writeJSONFile(p, in); err != nil {
		t.Fatal(err)
	}
	got, ok := readInstallInfo(p)
	if !ok || got.Dir != d || got.Exe != filepath.Join(d, installExeName) {
		t.Fatalf("round trip: %+v %v", got, ok)
	}
	if _, ok := readInstallInfo(filepath.Join(d, "нет.json")); ok {
		t.Error("несуществующий файл не должен читаться")
	}
}
