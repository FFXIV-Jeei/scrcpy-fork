package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Этап 4: загрузка и проверка обновлений. Здесь только «чистая» логика (релизы GitHub, зеркала,
// скачивание с проверкой SHA-256, распаковка, замена папок), без интерфейса - её можно тестировать.

const (
	scrcpyRepo   = "Genymobile/scrcpy"
	forkRepo     = "cyber-videokarta/scrcpy-fork"
	stallTimeout = 15 * time.Second // сколько ждать байты, прежде чем бросить источник
)

// defaultMirrors - зеркала-прокси GitHub вида «префикс + полный адрес». Это публичные сервисы:
// какие из них доступны, зависит от провайдера и меняется. Свой список можно задать в ui.json
// (ключ "mirrors"). Безопасность не зависит от зеркал: файл всё равно проверяется по SHA-256
// из официального релиза.
var defaultMirrors = []string{
	"https://ghfast.top/",
	"https://gh-proxy.com/",
	"https://ghproxy.net/",
}

var (
	reVer       = regexp.MustCompile(`^[vV]?(\d+(?:\.\d+)*)$`)
	reHex64     = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)
	reOnlyHex   = regexp.MustCompile(`(?i)^\W*([0-9a-f]{64})\W*$`)
	reIsHex64   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reScrcpyZip = regexp.MustCompile(`(?i)^scrcpy-win64-.*\.zip$`)
	reForkExe   = regexp.MustCompile(`(?i)^scrcpy-fork\.exe$`) // Setup.exe в релизе - установщик, им программа не обновляется
	reTagInDir  = regexp.MustCompile(`(?i)v(\d+(?:\.\d+)+)`)
	reVerOut    = regexp.MustCompile(`scrcpy\s+(\d+(?:\.\d+)+)`)
)

type ghAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type ghRelease struct {
	Tag    string    `json:"tag_name"`
	Body   string    `json:"body"`
	Assets []ghAsset `json:"assets"`
}

var errNoRelease = errors.New("релизов пока нет")

func userAgent() string { return "scrcpy-fork/" + version }

func newHTTP() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}}
}

// ---------------------------------------------------------------- версии

// parseVer разбирает метку релиза вида v3.3.1 или 2.0.1. Сборки вроде "dev-12" и "2.0.0-dev"
// не разбираются: такие версии не обновляются сами.
func parseVer(tag string) ([]int, bool) {
	m := reVer.FindStringSubmatch(strings.TrimSpace(tag))
	if m == nil {
		return nil, false
	}
	var k []int
	for _, p := range strings.Split(m[1], ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		k = append(k, n)
	}
	return k, true
}

// newerVer: remote строго новее cur (если любую из версий не разобрать - false).
func newerVer(remote, cur string) bool {
	r, ok1 := parseVer(remote)
	c, ok2 := parseVer(cur)
	if !ok1 || !ok2 {
		return false
	}
	return cmpKey(r, c) > 0
}

// forkUpdatable: у этой сборки есть настоящий номер версии (собрана по тегу vX.Y.Z).
func forkUpdatable() bool {
	_, ok := parseVer(version)
	return ok
}

// scrcpyTagFromPath достаёт номер версии из имени папки (scrcpy-win64-v3.3.1 -> v3.3.1).
func scrcpyTagFromPath(d *ADB) string {
	if d == nil || d.Scrcpy == "" {
		return ""
	}
	if m := reTagInDir.FindStringSubmatch(filepath.Base(filepath.Dir(d.Scrcpy))); m != nil {
		return "v" + m[1]
	}
	return ""
}

// currentScrcpyTag: версия установленного scrcpy (по имени папки, иначе по scrcpy --version).
func currentScrcpyTag(ctx context.Context, d *ADB) string {
	if d == nil {
		return ""
	}
	if t := scrcpyTagFromPath(d); t != "" {
		return t
	}
	out, _ := runHidden(ctx, 6*time.Second, d.Scrcpy, "--version")
	if m := reVerOut.FindStringSubmatch(out); m != nil {
		return "v" + m[1]
	}
	return ""
}

// ---------------------------------------------------------------- GitHub и зеркала

// fetchRelease запрашивает последний релиз у официального API GitHub. Контрольная сумма берётся
// только отсюда (не из зеркал), поэтому подменить файл через зеркало нельзя.
func fetchRelease(ctx context.Context, client *http.Client, repo string) (*ghRelease, error) {
	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "GET", "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, simplifyErr(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 404:
		return nil, errNoRelease
	case 403, 429:
		return nil, errors.New("лимит запросов к GitHub, попробуйте позже")
	default:
		return nil, fmt.Errorf("GitHub ответил HTTP %d", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, err
	}
	if rel.Tag == "" {
		return nil, errors.New("пустой ответ GitHub")
	}
	return &rel, nil
}

func pickAsset(rel *ghRelease, re *regexp.Regexp) (ghAsset, bool) {
	for _, a := range rel.Assets {
		if re.MatchString(a.Name) {
			return a, true
		}
	}
	return ghAsset{}, false
}

// sha256For возвращает официальную SHA-256 файла релиза: поле digest у файла, иначе строка
// с именем файла в описании релиза. Пустая строка - суммы нет (тогда ничего не ставим).
func sha256For(rel *ghRelease, asset ghAsset) string {
	d := strings.ToLower(strings.TrimSpace(asset.Digest))
	if strings.HasPrefix(d, "sha256:") {
		if h := strings.TrimPrefix(d, "sha256:"); reIsHex64.MatchString(h) {
			return h
		}
	}
	lines := strings.Split(strings.ReplaceAll(rel.Body, "\r", ""), "\n")
	name := strings.ToLower(asset.Name)
	for i, l := range lines {
		if !strings.Contains(strings.ToLower(l), name) {
			continue
		}
		if m := reHex64.FindString(l); m != "" {
			return strings.ToLower(m)
		}
		if i+1 < len(lines) {
			if m := reOnlyHex.FindStringSubmatch(lines[i+1]); m != nil {
				return strings.ToLower(m[1])
			}
		}
	}
	return ""
}

// normalizeMirrors приводит список зеркал к виду «https://хост/»; пустой список - зеркала по умолчанию.
func normalizeMirrors(list []string) []string {
	var out []string
	for _, m := range list {
		m = strings.TrimSpace(m)
		if !strings.HasPrefix(m, "https://") {
			continue
		}
		if !strings.HasSuffix(m, "/") {
			m += "/"
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		out = append(out, defaultMirrors...)
	}
	return out
}

// sourceURLs строит цепочку источников: mode 0 - зеркала, затем GitHub; 1 - только зеркала; 2 - только GitHub.
func sourceURLs(direct string, mode int, mirrors []string) []string {
	var out []string
	if mode != 2 {
		for _, m := range mirrors {
			out = append(out, m+direct)
		}
	}
	if mode != 1 {
		out = append(out, direct)
	}
	return out
}

func srcLabel(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Host == "" {
		return link
	}
	if u.Host == "github.com" {
		return "GitHub"
	}
	return u.Host
}

func simplifyErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("таймаут")
	}
	return err
}

// ---------------------------------------------------------------- скачивание

type dlOpts struct {
	Want     string // SHA-256 (hex), обязательна
	Size     int64  // ожидаемый размер, 0 - неизвестен
	Progress func(done, total int64)
	Status   func(label string) // источник, из которого идёт загрузка
}

// downloadVerified пробует источники по очереди; файл принимается, только если SHA-256 совпала.
// Возвращает адрес источника, из которого удалось скачать.
func downloadVerified(ctx context.Context, client *http.Client, urls []string, dest string, o dlOpts) (string, error) {
	if !reIsHex64.MatchString(strings.ToLower(o.Want)) {
		return "", errors.New("нет контрольной суммы SHA-256")
	}
	if len(urls) == 0 {
		return "", errors.New("нет источников для загрузки")
	}
	var errs []string
	for _, u := range urls {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		label := srcLabel(u)
		if o.Status != nil {
			o.Status(label)
		}
		err := downloadOne(ctx, client, u, dest, o)
		if err == nil {
			return u, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		errs = append(errs, label+": "+err.Error())
	}
	return "", errors.New(strings.Join(errs, "; "))
}

func downloadOne(ctx context.Context, client *http.Client, link, dest string, o dlOpts) error {
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	stall := time.AfterFunc(stallTimeout, cancel)
	defer stall.Stop()

	req, err := http.NewRequestWithContext(actx, "GET", link, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() == nil && actx.Err() != nil {
			return errors.New("нет ответа")
		}
		return simplifyErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	total := o.Size
	if total <= 0 {
		total = resp.ContentLength
	}
	limit := int64(400 << 20)
	if o.Size > 0 {
		limit = o.Size + (1 << 20)
	}

	part := dest + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var done int64
	var rerr error
	for {
		n, e := resp.Body.Read(buf)
		if n > 0 {
			stall.Reset(stallTimeout)
			done += int64(n)
			if done > limit {
				rerr = errors.New("файл больше ожидаемого")
				break
			}
			if _, we := f.Write(buf[:n]); we != nil {
				rerr = we
				break
			}
			h.Write(buf[:n])
			if o.Progress != nil {
				o.Progress(done, total)
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			rerr = e
			break
		}
	}
	cerr := f.Close()
	if rerr == nil {
		rerr = cerr
	}
	if rerr != nil {
		os.Remove(part)
		if ctx.Err() == nil && actx.Err() != nil {
			return errors.New("соединение зависло")
		}
		return simplifyErr(rerr)
	}
	if o.Size > 0 && done != o.Size {
		os.Remove(part)
		return fmt.Errorf("размер %d вместо %d", done, o.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, o.Want) {
		os.Remove(part)
		return errors.New("контрольная сумма не совпала")
	}
	_ = os.Remove(dest)
	return os.Rename(part, dest)
}

// ---------------------------------------------------------------- установка scrcpy

func writeZipFile(zf *zip.File, target string) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(rc, 600<<20))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// extractZip распаковывает архив в destDir; пути вне destDir (zip-slip) отвергаются.
func extractZip(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	base := filepath.Clean(destDir) + string(os.PathSeparator)
	var total int64
	for _, zf := range zr.File {
		target := filepath.Join(destDir, zf.Name)
		if !strings.HasPrefix(target, base) {
			return fmt.Errorf("небезопасный путь в архиве: %s", zf.Name)
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		total += int64(zf.UncompressedSize64)
		if total > 600<<20 {
			return errors.New("архив слишком большой")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := writeZipFile(zf, target); err != nil {
			return err
		}
	}
	return nil
}

// findToolsDir ищет внутри root папку, где лежат и scrcpy.exe, и adb.exe.
func findToolsDir(root string) string {
	found := ""
	_ = filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil || found != "" {
			return nil
		}
		if !de.IsDir() && strings.EqualFold(de.Name(), "scrcpy.exe") && fileExists(filepath.Join(filepath.Dir(p), "adb.exe")) {
			found = filepath.Dir(p)
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// removeAllRetry удаляет папку; если файлы заняты (работает adb/scrcpy), завершает их и пробует ещё раз.
func removeAllRetry(ctx context.Context, p string) error {
	err := os.RemoveAll(p)
	if err == nil {
		return nil
	}
	_, _ = runHidden(ctx, 8*time.Second, "taskkill", "/F", "/IM", "adb.exe", "/IM", "scrcpy.exe")
	sleepCtx(ctx, 800*time.Millisecond)
	return os.RemoveAll(p)
}

// installScrcpyZip распаковывает архив рядом (на том же диске) и ставит папку scrcpy-win64-<версия> в root.
// Возвращает имя папки. Если такая папка уже есть, она заменяется.
func installScrcpyZip(ctx context.Context, zipPath, root, tag string) (string, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	stage := filepath.Join(root, ".stage")
	_ = os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	if err := extractZip(zipPath, stage); err != nil {
		return "", err
	}
	src := findToolsDir(stage)
	if src == "" {
		return "", errors.New("в архиве нет scrcpy.exe и adb.exe")
	}
	leaf := filepath.Base(src)
	if src == stage || !strings.Contains(strings.ToLower(leaf), strings.ToLower(tag)) {
		leaf = "scrcpy-win64-" + tag
	}
	dest := filepath.Join(root, leaf)
	if _, err := os.Stat(dest); err == nil {
		if err := removeAllRetry(ctx, dest); err != nil {
			return "", fmt.Errorf("не удалось заменить папку %s: %v", leaf, err)
		}
	}
	if err := os.Rename(src, dest); err != nil {
		return "", err
	}
	return leaf, nil
}

// pruneOldVersions удаляет старые папки scrcpy-win64-* (кроме keep); что не удалилось - не страшно:
// программа всегда берёт самую новую версию.
func pruneOldVersions(ctx context.Context, root, keep string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() && n != keep && strings.HasPrefix(strings.ToLower(n), "scrcpy-win64-") {
			_ = removeAllRetry(ctx, filepath.Join(root, n))
		}
	}
}

// ---------------------------------------------------------------- замена самой программы

// replaceSelf подменяет запущенный exe: Windows разрешает переименовать работающий файл, поэтому
// старый уходит в .old (удаляется при следующем запуске), а новый встаёт на его место.
func replaceSelf(exe, newPath string) error {
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(newPath, exe); err != nil {
		_ = os.Rename(old, exe)
		return err
	}
	return nil
}
