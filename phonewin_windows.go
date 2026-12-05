//go:build windows

package main

import (
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// ЭТАП B: окно scrcpy как экран телефона.
//
// scrcpy запускается с --window-borderless (без рамки и заголовка). Здесь окну добавляются закруглённые
// углы (SetWindowRgn) и перетаскивание: зажмите Alt и тяните левой кнопкой мыши. Нажатия Alt+ЛКМ
// «съедает» низкоуровневый хук мыши, поэтому телефон при перетаскивании ничего не нажимает.

var (
	gdi32                        = syscall.NewLazyDLL("gdi32.dll")
	procCreateRoundRectRgn       = gdi32.NewProc("CreateRoundRectRgn")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procSetWindowRgn             = user32.NewProc("SetWindowRgn")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procGetAsyncKeyState         = user32.NewProc("GetAsyncKeyState")
	procSetWindowsHookExW        = user32.NewProc("SetWindowsHookExW")
	procCallNextHookEx           = user32.NewProc("CallNextHookEx")
	procUnhookWindowsHookEx      = user32.NewProc("UnhookWindowsHookEx")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procSetProcessDPIAware       = user32.NewProc("SetProcessDPIAware")
)

const (
	whMouseLL    = 14
	wmMouseMove  = 0x0200
	wmLButtonDn  = 0x0201
	wmLButtonUp  = 0x0202
	vkMenu       = 0x12
	swpNoSize    = 0x0001
	swpNoZOrder  = 0x0004
	swpNoActive  = 0x0010
	swpAsyncPost = 0x4000
)

type winRect struct{ left, top, right, bottom int32 }
type winPoint struct{ x, y int32 }
type mouseLL struct {
	pt        winPoint
	mouseData uint32
	flags     uint32
	time      uint32
	extra     uintptr
}

// roundPct - текущее скругление в процентах (0 - без скругления).
var roundPct int32

// applyRounding переносит настройку скругления в переменную, которую читает поток окна.
func (a *App) applyRounding() {
	atomic.StoreInt32(&roundPct, int32(roundingPct[clampI(a.cfg.Rounding, 0, len(roundingPct)-1)]))
}

// ---------------------------------------------------------------- поиск окна scrcpy

var (
	enumMu   sync.Mutex
	enumPid  uint32
	enumHwnd uintptr
	enumCb   = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var pid uint32
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == enumPid {
			if vis, _, _ := procIsWindowVisible.Call(hwnd); vis != 0 {
				enumHwnd = hwnd
				return 0 // нашли, дальше не перебираем
			}
		}
		return 1
	})
)

func findWindowByPid(pid int) uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumPid, enumHwnd = uint32(pid), 0
	procEnumWindows.Call(enumCb, 0)
	return enumHwnd
}

func windowRect(hwnd uintptr) (winRect, bool) {
	var rc winRect
	r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	return rc, r != 0
}

// ---------------------------------------------------------------- перетаскивание с Alt

var (
	dragTarget atomic.Uintptr
	dragActive bool // трогается только из потока хука
	dragDX     int32
	dragDY     int32
	hookOnce   sync.Once
)

func altDown() bool {
	r, _, _ := procGetAsyncKeyState.Call(vkMenu)
	return r&0x8000 != 0
}

var hookCb = syscall.NewCallback(func(nCode, wParam, lParam uintptr) uintptr {
	if int32(nCode) >= 0 {
		tgt := dragTarget.Load()
		if tgt == 0 {
			dragActive = false
		} else {
			ms := (*mouseLL)(*(*unsafe.Pointer)(unsafe.Pointer(&lParam))) // указатель на MSLLHOOKSTRUCT от системы (в таком виде go vet не ругается)
			switch wParam {
			case wmLButtonDn:
				if altDown() {
					if rc, ok := windowRect(tgt); ok &&
						ms.pt.x >= rc.left && ms.pt.x < rc.right && ms.pt.y >= rc.top && ms.pt.y < rc.bottom {
						dragActive = true
						dragDX, dragDY = ms.pt.x-rc.left, ms.pt.y-rc.top
						return 1 // телефон этого нажатия не увидит
					}
				}
			case wmMouseMove:
				if dragActive {
					procSetWindowPos.Call(tgt, 0, uintptr(ms.pt.x-dragDX), uintptr(ms.pt.y-dragDY), 0, 0,
						swpNoSize|swpNoZOrder|swpNoActive|swpAsyncPost)
				}
			case wmLButtonUp:
				if dragActive {
					dragActive = false
					return 1
				}
			}
		}
	}
	r, _, _ := procCallNextHookEx.Call(0, nCode, wParam, lParam)
	return r
})

// ensureDragHook один раз запускает поток с низкоуровневым хуком мыши.
func ensureDragHook() {
	hookOnce.Do(func() {
		go func() {
			runtime.LockOSThread()
			h, _, _ := procSetWindowsHookExW.Call(whMouseLL, hookCb, 0, 0)
			if h == 0 {
				return
			}
			var msg [64]byte
			for {
				r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0)
				if int32(r) <= 0 {
					break
				}
			}
			procUnhookWindowsHookEx.Call(h)
		}()
	})
}

// ---------------------------------------------------------------- закругление

func applyRound(hwnd uintptr, w, h int32, pct int32) {
	if pct <= 0 {
		procSetWindowRgn.Call(hwnd, 0, 1)
		return
	}
	side := w
	if h < side {
		side = h
	}
	r := side * pct / 100
	if r < 6 {
		r = 6
	}
	// CreateRoundRectRgn принимает ширину и высоту эллипса скругления, то есть диаметр
	rgn, _, _ := procCreateRoundRectRgn.Call(0, 0, uintptr(w+1), uintptr(h+1), uintptr(2*r), uintptr(2*r))
	if rgn == 0 {
		return
	}
	procSetWindowRgn.Call(hwnd, rgn, 1) // после вызова регионом владеет система
}

// decorateWindow ждёт окно scrcpy, скругляет его углы и включает перетаскивание. Работает, пока scrcpy жив.
func decorateWindow(pid int, done <-chan struct{}) {
	procSetProcessDPIAware.Call() // координаты окон должны совпадать с реальными пикселями
	ensureDragHook()
	var hwnd uintptr
	var lw, lh, lp int32 = -1, -1, -1
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	defer func() {
		if hwnd != 0 {
			dragTarget.CompareAndSwap(hwnd, 0)
		}
	}()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
		}
		if hwnd == 0 {
			if hwnd = findWindowByPid(pid); hwnd == 0 {
				continue
			}
			dragTarget.Store(hwnd)
		}
		rc, ok := windowRect(hwnd)
		if !ok {
			dragTarget.CompareAndSwap(hwnd, 0)
			hwnd = 0
			continue
		}
		w, h := rc.right-rc.left, rc.bottom-rc.top
		p := atomic.LoadInt32(&roundPct)
		if w != lw || h != lh || p != lp {
			applyRound(hwnd, w, h, p)
			lw, lh, lp = w, h, p
		}
	}
}
