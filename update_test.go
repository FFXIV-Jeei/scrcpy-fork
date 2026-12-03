package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewerVer(t *testing.T) {
	cases := []struct {
		remote, cur string
		want        bool
	}{
		{"v3.3.2", "v3.3.1", true},
		{"v3.3.1", "v3.3.1", false},
		{"v3.4", "v3.3.9", true},
		{"v3.10.0", "v3.9.0", true},
		{"v2.0.0", "v2.0.1", false},
		{"v2.0.1", "2.0.0-dev", false}, // dev-сборки сами не обновляются
		{"v2.0.1", "dev-5", false},
		{"", "v1.0.0", false},
	}
	for _, c := range cases {
		if got := newerVer(c.remote, c.cur); got != c.want {
			t.Errorf("newerVer(%q,%q)=%v, ожидалось %v", c.remote, c.cur, got, c.want)
		}
	}
}

func TestSha256For(t *testing.T) {
	h1 := strings.Repeat("ab", 32)
	h2 := strings.Repeat("cd", 32)
	asset := ghAsset{Name: "scrcpy-win64-v3.3.zip"}

	// поле digest у файла
	a := asset
	a.Digest = "sha256:" + strings.ToUpper(h1)
	if got := sha256For(&ghRelease{}, a); got != h1 {
		t.Errorf("digest: %q", got)
	}
	// строка в описании: хеш и имя в одной строке
	rel := &ghRelease{Body: "## Hashes\r\n" + h2 + "  scrcpy-linux-v3.3.tar.gz\r\n" + h1 + "  scrcpy-win64-v3.3.zip\r\n"}
	if got := sha256For(rel, asset); got != h1 {
		t.Errorf("тело, одна строка: %q", got)
	}
	// имя, а хеш на следующей строке
	rel = &ghRelease{Body: "scrcpy-win64-v3.3.zip\n`" + h1 + "`\n"}
	if got := sha256For(rel, asset); got != h1 {
		t.Errorf("тело, следующая строка: %q", got)
	}
	// суммы нет
	if got := sha256For(&ghRelease{Body: "просто текст про scrcpy-win64-v3.3.zip"}, asset); got != "" {
		t.Errorf("ожидалась пустая сумма, получено %q", got)
	}
	// чужой файл не подходит
	if got := sha256For(&ghRelease{Body: h2 + "  other.zip"}, asset); got != "" {
		t.Errorf("хеш чужого файла: %q", got)
	}
}

func TestSourceURLsAndMirrors(t *testing.T) {
	d := "https://github.com/x/y/releases/download/v1/a.zip"
	m := []string{"https://m1.example/", "https://m2.example/"}
	if got := sourceURLs(d, 0, m); len(got) != 3 || got[0] != m[0]+d || got[2] != d {
		t.Errorf("авто: %v", got)
	}
	if got := sourceURLs(d, 1, m); len(got) != 2 || got[1] != m[1]+d {
		t.Errorf("зеркала: %v", got)
	}
	if got := sourceURLs(d, 2, m); len(got) != 1 || got[0] != d {
		t.Errorf("github: %v", got)
	}
	got := normalizeMirrors([]string{" https://a.example ", "http://небезопасно/", "ftp://x"})
	if len(got) != 1 || got[0] != "https://a.example/" {
		t.Errorf("normalizeMirrors: %v", got)
	}
	if got := normalizeMirrors(nil); len(got) != len(defaultMirrors) {
		t.Errorf("зеркала по умолчанию: %v", got)
	}
}

func sumHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestDownloadVerifiedFallsBackAndRejectsTampered(t *testing.T) {
	good := []byte("настоящий файл релиза")
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("подменённый файл от плохого зеркала"))
	}))
	defer bad.Close()
	gone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "нет", http.StatusNotFound)
	}))
	defer gone.Close()
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(good)
	}))
	defer ok.Close()

	dest := filepath.Join(t.TempDir(), "a.bin")
	src, err := downloadVerified(context.Background(), &http.Client{}, []string{bad.URL, gone.URL, ok.URL}, dest,
		dlOpts{Want: sumHex(good), Size: int64(len(good))})
	if err != nil || src != ok.URL {
		t.Fatalf("src=%q err=%v", src, err)
	}
	data, _ := os.ReadFile(dest)
	if string(data) != string(good) {
		t.Errorf("в файле не то содержимое: %q", data)
	}
	if fileExists(dest + ".part") {
		t.Errorf("остался временный файл .part")
	}

	// все источники плохие - файла быть не должно
	dest2 := filepath.Join(t.TempDir(), "b.bin")
	if _, err := downloadVerified(context.Background(), &http.Client{}, []string{bad.URL, gone.URL}, dest2,
		dlOpts{Want: sumHex(good)}); err == nil {
		t.Fatalf("ожидалась ошибка, когда ни один источник не прошёл проверку")
	}
	if fileExists(dest2) || fileExists(dest2+".part") {
		t.Errorf("подменённый файл не должен оставаться на диске")
	}

	// без контрольной суммы не скачиваем вообще
	if _, err := downloadVerified(context.Background(), &http.Client{}, []string{ok.URL}, dest2, dlOpts{}); err == nil {
		t.Errorf("без SHA-256 загрузка должна отклоняться")
	}
}

func TestDownloadVerifiedCancelled(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) }))
	defer ok.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := downloadVerified(ctx, &http.Client{}, []string{ok.URL}, filepath.Join(t.TempDir(), "c"),
		dlOpts{Want: sumHex([]byte("x"))}); err == nil {
		t.Errorf("отменённая загрузка должна вернуть ошибку")
	}
}

func makeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestExtractZipRejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "evil.zip")
	makeZip(t, zp, map[string]string{"../evil.txt": "x"})
	dest := filepath.Join(dir, "out")
	os.MkdirAll(dest, 0o755)
	if err := extractZip(zp, dest); err == nil {
		t.Fatalf("путь с .. должен отвергаться")
	}
	if fileExists(filepath.Join(dir, "evil.txt")) {
		t.Fatalf("файл записан за пределы папки")
	}
}

func TestInstallScrcpyZipAndPrune(t *testing.T) {
	root := t.TempDir()
	// старая версия уже стоит
	old := filepath.Join(root, "scrcpy-win64-v9.0.0")
	os.MkdirAll(old, 0o755)
	os.WriteFile(filepath.Join(old, "scrcpy.exe"), []byte("old"), 0o644)
	os.WriteFile(filepath.Join(old, "adb.exe"), []byte("old"), 0o644)

	zp := filepath.Join(t.TempDir(), "scrcpy.zip")
	makeZip(t, zp, map[string]string{
		"scrcpy-win64-v9.9.9/scrcpy.exe": "new",
		"scrcpy-win64-v9.9.9/adb.exe":    "new",
		"scrcpy-win64-v9.9.9/x/readme":   "r",
	})
	leaf, err := installScrcpyZip(context.Background(), zp, root, "v9.9.9")
	if err != nil || leaf != "scrcpy-win64-v9.9.9" {
		t.Fatalf("leaf=%q err=%v", leaf, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, leaf, "scrcpy.exe")); string(b) != "new" {
		t.Errorf("scrcpy.exe не из нового архива")
	}
	if _, err := os.Stat(filepath.Join(root, ".stage")); err == nil {
		t.Errorf("временная папка .stage не удалена")
	}
	pruneOldVersions(context.Background(), root, leaf)
	if _, err := os.Stat(old); err == nil {
		t.Errorf("старая версия не удалена")
	}
	if _, err := os.Stat(filepath.Join(root, leaf)); err != nil {
		t.Errorf("новая версия пропала")
	}

	// архив без adb.exe - ошибка
	bad := filepath.Join(t.TempDir(), "bad.zip")
	makeZip(t, bad, map[string]string{"a/scrcpy.exe": "x"})
	if _, err := installScrcpyZip(context.Background(), bad, root, "v1.0.0"); err == nil {
		t.Errorf("архив без adb.exe должен отвергаться")
	}

	// плоский архив получает имя по версии
	flat := filepath.Join(t.TempDir(), "flat.zip")
	makeZip(t, flat, map[string]string{"scrcpy.exe": "f", "adb.exe": "f"})
	if leaf, err := installScrcpyZip(context.Background(), flat, root, "v9.9.10"); err != nil || leaf != "scrcpy-win64-v9.9.10" {
		t.Errorf("плоский архив: leaf=%q err=%v", leaf, err)
	}
}

func TestReplaceSelf(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "Setup.exe")
	nw := exe + ".new"
	os.WriteFile(exe, []byte("v1"), 0o644)
	os.WriteFile(nw, []byte("v2"), 0o644)
	if err := replaceSelf(exe, nw); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "v2" {
		t.Errorf("exe не заменён: %q", b)
	}
	if b, _ := os.ReadFile(exe + ".old"); string(b) != "v1" {
		t.Errorf(".old не создан: %q", b)
	}
	if fileExists(nw) {
		t.Errorf(".new должен исчезнуть")
	}
	// нет нового файла - старый возвращается на место
	os.Remove(exe + ".old")
	if err := replaceSelf(exe, filepath.Join(dir, "нет.new")); err == nil {
		t.Errorf("ожидалась ошибка")
	}
	if b, _ := os.ReadFile(exe); string(b) != "v2" {
		t.Errorf("после неудачи exe должен остаться прежним: %q", b)
	}
}

func TestScrcpyTagFromPath(t *testing.T) {
	d := &ADB{Scrcpy: filepath.Join("C:", "app", "scrcpy", "scrcpy-win64-v3.3.1", "scrcpy.exe")}
	if got := scrcpyTagFromPath(d); got != "v3.3.1" {
		t.Errorf("получено %q", got)
	}
	if got := scrcpyTagFromPath(&ADB{Scrcpy: filepath.Join("C:", "tools", "scrcpy.exe")}); got != "" {
		t.Errorf("ожидалась пустая версия, получено %q", got)
	}
	if scrcpyTagFromPath(nil) != "" {
		t.Errorf("nil должен давать пустую версию")
	}
}
