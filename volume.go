package main

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

// ЭТАП B: громкость телефона через ADB.
//
// На Android 8+ работает "cmd media_session volume --stream 3 --get/--set N" (stream 3 - музыка и видео).
// Запасные пути: "media volume" (Android 11+) и клавиши громкости (на Xiaomi/HyperOS бывает нужно).

var reVolume = regexp.MustCompile(`volume is (\d+) in range \[(\d+)\.\.(\d+)\]`)

// parseVolume разбирает ответ "volume is 5 in range [0..15]".
func parseVolume(out string) (cur, min, max int, ok bool) {
	m := reVolume.FindStringSubmatch(out)
	if m == nil {
		return 0, 0, 0, false
	}
	cur, _ = strconv.Atoi(m[1])
	min, _ = strconv.Atoi(m[2])
	max, _ = strconv.Atoi(m[3])
	if max <= min {
		return 0, 0, 0, false
	}
	return cur, min, max, true
}

// volumePct переводит уровень телефона в проценты.
func volumePct(cur, min, max int) int {
	if max <= min {
		return 0
	}
	return clampI((cur-min)*100/(max-min), 0, 100)
}

// volumeLevel переводит проценты в уровень телефона.
func volumeLevel(pct, min, max int) int {
	pct = clampI(pct, 0, 100)
	return clampI(min+(pct*(max-min)+50)/100, min, max)
}

func volumeFailed(out string) bool {
	l := strings.ToLower(out)
	return strings.Contains(l, "error") || strings.Contains(l, "exception") || strings.Contains(l, "unknown") ||
		strings.Contains(l, "not found") || strings.Contains(l, "usage:")
}

// GetVolume читает громкость музыки: текущий уровень и диапазон [min..max].
func (d *ADB) GetVolume(ctx context.Context, target string) (cur, min, max int, ok bool) {
	for _, cmd := range [][]string{
		{"cmd", "media_session", "volume", "--stream", "3", "--get"},
		{"media", "volume", "--stream", "3", "--get"},
	} {
		if c, mn, mx, ok := parseVolume(d.Shell(ctx, target, cmd...)); ok {
			return c, mn, mx, true
		}
	}
	return 0, 0, 0, false
}

// SetVolume выставляет уровень громкости музыки. false - ни один способ не сработал.
func (d *ADB) SetVolume(ctx context.Context, target string, level int) bool {
	lv := strconv.Itoa(level)
	for _, cmd := range [][]string{
		{"cmd", "media_session", "volume", "--stream", "3", "--set", lv},
		{"media", "volume", "--stream", "3", "--set", lv},
	} {
		if !volumeFailed(d.Shell(ctx, target, cmd...)) {
			return true
		}
	}
	return false
}

// VolumeKeys нажимает клавишу громкости n раз (вверх или вниз).
func (d *ADB) VolumeKeys(ctx context.Context, target string, up bool, n int) {
	key := "KEYCODE_VOLUME_DOWN"
	if up {
		key = "KEYCODE_VOLUME_UP"
	}
	for i := 0; i < n && i < 30; i++ {
		d.Shell(ctx, target, "input", "keyevent", key)
	}
}

// volTarget - к какому адресу обращаться по ADB: к работающей сессии или к сохранённому телефону.
func (a *App) volTarget() string {
	if a.sess != nil && a.sessTarget != "" {
		return a.sessTarget
	}
	if a.conf.DeviceIp == "" {
		return ""
	}
	return a.conf.target()
}

// refreshPhoneVolume читает текущую громкость телефона (в фоне, интерфейс не блокируется).
func (a *App) refreshPhoneVolume() {
	target := a.volTarget()
	if target == "" || a.adb == nil || a.adb.Exe == "" {
		return
	}
	adb := a.adb
	go func() {
		cur, mn, mx, ok := adb.GetVolume(context.Background(), target)
		if !ok {
			return
		}
		a.post(func() {
			// не затираем значение, которое пользователь как раз двигает
			if a.volRun || atomic.LoadInt32(&a.volWant) >= 0 {
				return
			}
			a.volMin, a.volMax = mn, mx
			a.volPct = volumePct(cur, mn, mx)
		})
	}()
}

// setPhoneVolume ставит громкость телефона. Быстрые движения ползунка сливаются: в работе всегда
// только последнее значение.
func (a *App) setPhoneVolume(pct int) {
	pct = clampI(pct, 0, 100)
	prev := a.volPct
	a.volPct = pct
	atomic.StoreInt32(&a.volWant, int32(pct))
	if a.volRun || a.adb == nil || a.adb.Exe == "" {
		return
	}
	target := a.volTarget()
	if target == "" {
		return
	}
	a.volRun = true
	adb, mn, mx := a.adb, a.volMin, a.volMax
	go func() {
		ctx := context.Background()
		last := prev
		for {
			w := int(atomic.SwapInt32(&a.volWant, -1))
			if w < 0 {
				break
			}
			if mx <= mn {
				if _, m1, m2, ok := adb.GetVolume(ctx, target); ok {
					mn, mx = m1, m2
				}
			}
			switch {
			case mx > mn && adb.SetVolume(ctx, target, volumeLevel(w, mn, mx)):
			default:
				// запасной путь: клавиши громкости (на большинстве телефонов 15 шагов)
				steps := (w - last) * 15 / 100
				if steps > 0 {
					adb.VolumeKeys(ctx, target, true, steps)
				} else if steps < 0 {
					adb.VolumeKeys(ctx, target, false, -steps)
				}
			}
			last = w
		}
		a.post(func() {
			a.volRun = false
			if mx > mn {
				a.volMin, a.volMax = mn, mx
			}
			if w := atomic.LoadInt32(&a.volWant); w >= 0 {
				a.setPhoneVolume(int(w))
			}
		})
	}()
}
