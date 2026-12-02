package main

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ADB - пути к adb.exe и scrcpy.exe и операции над ними.
type ADB struct {
	Exe, Scrcpy string
}

var (
	reNum       = regexp.MustCompile(`\d+`)
	reAsleep    = regexp.MustCompile(`mWakefulness=(Asleep|Dozing)`)
	reKgTrue    = regexp.MustCompile(`(isKeyguardShowing|mShowingLockscreen)=true`)
	reKgFalse   = regexp.MustCompile(`(isKeyguardShowing|mShowingLockscreen)=false`)
	reDream     = regexp.MustCompile(`mDreamingLockscreen=true`)
	reTCPSerial = regexp.MustCompile(`:\d+$`)
)

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func verKey(dir string) []int {
	var k []int
	for _, m := range reNum.FindAllString(filepath.Base(dir), -1) {
		n, _ := strconv.Atoi(m)
		k = append(k, n)
	}
	return k
}

func cmpKey(a, b []int) int {
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}

// findTools ищет scrcpy.exe + adb.exe рядом с программой (папка scrcpy, в том числе вида
// scrcpy-win64-vX.Y.Z), затем в PATH. Если версий несколько - берёт самую новую.
func findTools() *ADB {
	root := appDir()
	best := ""
	var bestKey []int
	for _, base := range []string{filepath.Join(root, "scrcpy"), root} {
		_ = filepath.WalkDir(base, func(p string, de fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if de.IsDir() {
				if strings.Count(strings.TrimPrefix(p, base), string(os.PathSeparator)) > 3 {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.EqualFold(de.Name(), "scrcpy.exe") {
				dir := filepath.Dir(p)
				if fileExists(filepath.Join(dir, "adb.exe")) {
					k := verKey(dir)
					if best == "" || cmpKey(k, bestKey) > 0 {
						best, bestKey = dir, k
					}
				}
			}
			return nil
		})
		if best != "" {
			break
		}
	}
	if best != "" {
		return &ADB{Exe: filepath.Join(best, "adb.exe"), Scrcpy: filepath.Join(best, "scrcpy.exe")}
	}
	adbP, err1 := exec.LookPath("adb.exe")
	scP, err2 := exec.LookPath("scrcpy.exe")
	if err1 == nil && err2 == nil {
		return &ADB{Exe: adbP, Scrcpy: scP}
	}
	return nil
}

func (d *ADB) Run(ctx context.Context, timeout time.Duration, args ...string) string {
	out, _ := runHidden(ctx, timeout, d.Exe, args...)
	return out
}

func (d *ADB) StartServer(ctx context.Context) {
	d.Run(ctx, 15*time.Second, "start-server")
}

func (d *ADB) Connect(ctx context.Context, target string) string {
	return d.Run(ctx, 12*time.Second, "connect", target)
}

func (d *ADB) Disconnect(ctx context.Context, target string) {
	d.Run(ctx, 6*time.Second, "disconnect", target)
}

func (d *ADB) Shell(ctx context.Context, target string, args ...string) string {
	a := append([]string{"-s", target, "shell"}, args...)
	return d.Run(ctx, 10*time.Second, a...)
}

// WaitDevice ждёт, пока телефон перейдёт в состояние device (подтверждение отладки и т.п.).
func (d *ADB) WaitDevice(ctx context.Context, target string, tries int, status func(string)) bool {
	warned := false
	for i := 0; i < tries; i++ {
		st := strings.ToLower(d.Run(ctx, 6*time.Second, "-s", target, "get-state"))
		if st == "device" {
			return true
		}
		if strings.Contains(st, "unauthorized") && !warned {
			status("Подтвердите на телефоне окно «Разрешить отладку» (отметьте «Всегда разрешать»)")
			warned = true
		}
		if !sleepCtx(ctx, 2*time.Second) {
			return false
		}
	}
	return false
}

func (d *ADB) Prop(ctx context.Context, target, name string) string {
	return strings.TrimSpace(d.Shell(ctx, target, "getprop", name))
}

func (d *ADB) ScreenSize(ctx context.Context, target string) (int, int) {
	return parseWmSize(d.Shell(ctx, target, "wm", "size"))
}

// LockState: "locked", "unlocked" или "unknown".
func (d *ADB) LockState(ctx context.Context, target string) string {
	txt := d.Shell(ctx, target, "dumpsys window | grep -e mDreamingLockscreen -e isKeyguardShowing -e mShowingLockscreen; dumpsys power | grep -e mWakefulness=")
	switch {
	case reAsleep.MatchString(txt):
		return "locked"
	case reKgTrue.MatchString(txt):
		return "locked"
	case reKgFalse.MatchString(txt):
		return "unlocked"
	case reDream.MatchString(txt):
		return "locked"
	}
	return "unknown"
}

// Unlock будит телефон, смахивает экран блокировки и вводит PIN.
// Результат: "already", "done", "nopin" или "cancel".
func (d *ADB) Unlock(ctx context.Context, target, pin string, swipe []int) string {
	if d.LockState(ctx, target) == "unlocked" {
		return "already"
	}
	d.Shell(ctx, target, "input", "keyevent", "KEYCODE_WAKEUP")
	if !sleepCtx(ctx, 800*time.Millisecond) {
		return "cancel"
	}
	if len(swipe) == 5 {
		args := []string{"input", "swipe"}
		for _, v := range swipe {
			args = append(args, strconv.Itoa(v))
		}
		d.Shell(ctx, target, args...)
	}
	if !sleepCtx(ctx, 800*time.Millisecond) {
		return "cancel"
	}
	if pin == "" {
		return "nopin"
	}
	d.Shell(ctx, target, "input", "text", pin)
	if !sleepCtx(ctx, 500*time.Millisecond) {
		return "cancel"
	}
	d.Shell(ctx, target, "input", "keyevent", "66")
	sleepCtx(ctx, time.Second)
	return "done"
}

// UsbSerials возвращает серийные номера устройств, подключённых по кабелю.
func (d *ADB) UsbSerials(ctx context.Context) []string {
	var res []string
	for _, dev := range parseAdbDevices(d.Run(ctx, 10*time.Second, "devices")) {
		if dev.State == "device" && !reTCPSerial.MatchString(dev.Serial) {
			res = append(res, dev.Serial)
		}
	}
	return res
}

func (d *ADB) PhoneWifiIP(ctx context.Context, serial string) string {
	out := d.Run(ctx, 8*time.Second, "-s", serial, "shell", "ip", "-f", "inet", "addr", "show", "wlan0")
	if ip := firstGroup(reInet, out); ip != "" {
		return ip
	}
	out = d.Run(ctx, 8*time.Second, "-s", serial, "shell", "ip", "route", "get", "1.1.1.1")
	return firstGroup(reSrc, out)
}

func (d *ADB) TcpIP(ctx context.Context, serial string, port int) {
	d.Run(ctx, 10*time.Second, "-s", serial, "tcpip", strconv.Itoa(port))
}

func (d *ADB) Pair(ctx context.Context, hostPort, code string) (bool, string) {
	out := d.Run(ctx, 20*time.Second, "pair", hostPort, code)
	return strings.Contains(out, "Successfully paired"), out
}

func (d *ADB) Mdns(ctx context.Context) []HostPort {
	return parseMdns(d.Run(ctx, 8*time.Second, "mdns", "services"))
}
