package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ЭТАП C: ввод PIN, пароля и графического ключа на телефоне через ADB.

var reLockBounds = regexp.MustCompile(`<node[^>]*?(?:lockPatternView|LockPatternView)[^>]*?bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"`)

// injectDenied: телефон отказал во вводе (на Xiaomi/HyperOS нужна «Отладка по USB (Настройки безопасности)»).
func injectDenied(out string) bool {
	return strings.Contains(out, "INJECT_EVENTS") || strings.Contains(out, "SecurityException")
}

func isPlainASCII(s string) bool {
	for _, r := range s {
		if r < 32 || r > 126 {
			return false
		}
	}
	return s != ""
}

// shQuote оборачивает строку в одинарные кавычки для оболочки телефона.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sdkLevel - версия Android (API), 0 если узнать не удалось.
func (d *ADB) sdkLevel(ctx context.Context, target string) int {
	v, _ := strconv.Atoi(d.Prop(ctx, target, "ro.build.version.sdk"))
	return v
}

// patternBox ищет на экране сетку графического ключа. state: "found", "absent" (экран разобран, сетки нет)
// или "error" (разобрать экран не удалось).
func (d *ADB) patternBox(ctx context.Context, target string) (box []int, state string) {
	const dump = "/sdcard/.scrcpy_fork_ui.xml"
	for try := 0; try < 2; try++ {
		out := d.Shell(ctx, target, "uiautomator dump "+dump+" >/dev/null 2>&1; cat "+dump+" 2>/dev/null; rm -f "+dump)
		if !strings.Contains(out, "<hierarchy") {
			if !sleepCtx(ctx, 600*time.Millisecond) {
				return nil, "error"
			}
			continue
		}
		m := reLockBounds.FindStringSubmatch(out)
		if m == nil {
			return nil, "absent"
		}
		box = make([]int, 4)
		for i := range box {
			box[i], _ = strconv.Atoi(m[i+1])
		}
		if box[2] > box[0] && box[3] > box[1] {
			return box, "found"
		}
		return nil, "absent"
	}
	return nil, "error"
}

// drawPattern проводит палец по точкам одним непрерывным жестом.
func (d *ADB) drawPattern(ctx context.Context, target string, pts [][2]int) string {
	if len(pts) < 2 {
		return "failed"
	}
	if sdk := d.sdkLevel(ctx, target); sdk > 0 && sdk < 31 {
		// до Android 12 нет "input motionevent": одним swipe можно провести только прямую
		if !isCollinear(pts) {
			return "unsupported"
		}
		a, b := pts[0], pts[len(pts)-1]
		out := d.Shell(ctx, target, "input", "swipe", strconv.Itoa(a[0]), strconv.Itoa(a[1]), strconv.Itoa(b[0]), strconv.Itoa(b[1]), "600")
		if injectDenied(out) {
			return "denied"
		}
		return "ok"
	}
	var sb strings.Builder
	add := func(act string, x, y int) {
		if sb.Len() > 0 {
			sb.WriteString("; ")
		}
		fmt.Fprintf(&sb, "input motionevent %s %d %d", act, x, y)
	}
	add("DOWN", pts[0][0], pts[0][1])
	for i := 1; i < len(pts); i++ {
		add("MOVE", (pts[i-1][0]+pts[i][0])/2, (pts[i-1][1]+pts[i][1])/2)
		add("MOVE", pts[i][0], pts[i][1])
	}
	last := pts[len(pts)-1]
	add("UP", last[0], last[1])
	out := d.Run(ctx, 30*time.Second, "-s", target, "shell", sb.String())
	if injectDenied(out) {
		return "denied"
	}
	return "ok"
}

// typeASCII вводит латиницу, цифры и символы через "input text". Пробел - %s; символ % вводится отдельно,
// иначе "%s" внутри пароля превратился бы в пробел.
func (d *ADB) typeASCII(ctx context.Context, target, s string) string {
	var chunk strings.Builder
	flush := func() string {
		if chunk.Len() == 0 {
			return ""
		}
		out := d.Shell(ctx, target, "input text "+shQuote(chunk.String()))
		chunk.Reset()
		return out
	}
	for _, r := range s {
		switch r {
		case '%':
			if out := flush(); injectDenied(out) {
				return "denied"
			}
			if out := d.Shell(ctx, target, "input text "+shQuote("%")); injectDenied(out) {
				return "denied"
			}
		case ' ':
			chunk.WriteString("%s")
		default:
			chunk.WriteRune(r)
		}
	}
	if out := flush(); injectDenied(out) {
		return "denied"
	}
	return "ok"
}

const adbKeyboardPkg = "com.android.adbkeyboard"
const adbKeyboardIME = adbKeyboardPkg + "/.AdbIME"

// typeUnicode вводит любой текст (в том числе кириллицу) через клавиатуру ADB Keyboard, если она установлена.
func (d *ADB) typeUnicode(ctx context.Context, target, s string) string {
	if !strings.Contains(d.Shell(ctx, target, "pm", "list", "packages", adbKeyboardPkg), "package:"+adbKeyboardPkg) {
		return "nonascii"
	}
	old := strings.TrimSpace(d.Shell(ctx, target, "settings", "get", "secure", "default_input_method"))
	d.Shell(ctx, target, "ime", "enable", adbKeyboardIME)
	d.Shell(ctx, target, "ime", "set", adbKeyboardIME)
	if !sleepCtx(ctx, 700*time.Millisecond) {
		return "ok"
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(s))
	d.Shell(ctx, target, "am", "broadcast", "-a", "ADB_INPUT_B64", "--es", "msg", b64)
	if !sleepCtx(ctx, 500*time.Millisecond) {
		return "ok"
	}
	if old != "" && !strings.Contains(old, "null") && !strings.Contains(old, "Error") {
		defer d.Shell(context.Background(), target, "ime", "set", old)
	}
	return "ok"
}

func (d *ADB) typePassword(ctx context.Context, target, pw string) string {
	if isPlainASCII(pw) {
		return d.typeASCII(ctx, target, pw)
	}
	return d.typeUnicode(ctx, target, pw)
}

func (d *ADB) swipeUp(ctx context.Context, target string, swipe []int) {
	if len(swipe) != 5 {
		return
	}
	args := []string{"input", "swipe"}
	for _, v := range swipe {
		args = append(args, strconv.Itoa(v))
	}
	d.Shell(ctx, target, args...)
}

// Unlock будит телефон, открывает экран блокировки и вводит PIN, пароль или графический ключ.
// Результат: "already", "done", "nopin", "cancel", "denied", "nonascii", "unsupported", "failed".
// Ввод делается ровно один раз: повторы привели бы к блокировке телефона.
func (d *ADB) Unlock(ctx context.Context, target string, lk Lock, swipe, box []int) string {
	if d.LockState(ctx, target) == "unlocked" {
		return "already"
	}
	if out := d.Shell(ctx, target, "input", "keyevent", "KEYCODE_WAKEUP"); injectDenied(out) {
		return "denied"
	}
	if !sleepCtx(ctx, 800*time.Millisecond) {
		return "cancel"
	}

	if lk.Type == lockPattern {
		return d.unlockPattern(ctx, target, lk, swipe, box)
	}

	d.swipeUp(ctx, target, swipe)
	if !sleepCtx(ctx, 800*time.Millisecond) {
		return "cancel"
	}
	if lk.Type == lockNone {
		return "nopin"
	}
	if lk.Type == lockPIN {
		if out := d.Shell(ctx, target, "input", "text", lk.Secret); injectDenied(out) {
			return "denied"
		}
	} else if res := d.typePassword(ctx, target, lk.Secret); res != "ok" {
		return res
	}
	if !sleepCtx(ctx, 500*time.Millisecond) {
		return "cancel"
	}
	d.Shell(ctx, target, "input", "keyevent", "66")
	sleepCtx(ctx, time.Second)
	if d.LockState(ctx, target) == "locked" {
		return "failed"
	}
	return "done"
}

func (d *ADB) unlockPattern(ctx context.Context, target string, lk Lock, swipe, box []int) string {
	b, state := d.patternBox(ctx, target)
	if state == "absent" {
		// экран блокировки ещё не показал сетку: смахиваем вверх (только когда точно знаем, что сетки нет,
		// иначе свайп поперёк сетки мог бы засчитаться как неверная попытка)
		d.swipeUp(ctx, target, swipe)
		if !sleepCtx(ctx, 900*time.Millisecond) {
			return "cancel"
		}
		b, state = d.patternBox(ctx, target)
	}
	if state != "found" {
		if len(box) == 4 {
			b = box
		} else {
			w, h := d.ScreenSize(ctx, target)
			b = defaultPatternBox(w, h)
		}
	}
	res := d.drawPattern(ctx, target, patternPoints(b, lk.N, lk.Cells))
	if res != "ok" {
		return res
	}
	sleepCtx(ctx, 1200*time.Millisecond)
	if d.LockState(ctx, target) == "locked" {
		return "failed"
	}
	return "done"
}
