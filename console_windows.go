//go:build windows

package main

import (
	"encoding/binary"
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode             = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode             = kernel32.NewProc("SetConsoleMode")
	procGetConsoleScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
	procReadConsoleInputW          = kernel32.NewProc("ReadConsoleInputW")
	procSetConsoleOutputCP         = kernel32.NewProc("SetConsoleOutputCP")
	procSetConsoleTitleW           = kernel32.NewProc("SetConsoleTitleW")
)

const (
	enableProcessedInput = 0x0001
	enableLineInput      = 0x0002
	enableEchoInput      = 0x0004
	enableWindowInput    = 0x0008
	enableMouseInput     = 0x0010
	enableQuickEdit      = 0x0040
	enableExtendedFlags  = 0x0080

	enableProcessedOutput = 0x0001
	enableVTProcessing    = 0x0004
)

// Коды клавиш Windows (VK_*). Для букв используется код заглавной латинской буквы,
// поэтому горячие клавиши работают в любой раскладке.
const (
	vkBack   = 0x08
	vkTab    = 0x09
	vkReturn = 0x0D
	vkEscape = 0x1B
	vkSpace  = 0x20
	vkLeft   = 0x25
	vkUp     = 0x26
	vkRight  = 0x27
	vkDown   = 0x28
)

const (
	evKey = iota + 1
	evClick
	evWheel
)

// Event - событие ввода.
type Event struct {
	Kind  int
	VK    uint16
	Ch    rune
	Ctrl  bool
	X, Y  int
	Wheel int
}

type coord struct{ X, Y int16 }
type smallRect struct{ Left, Top, Right, Bottom int16 }
type consoleInfo struct {
	Size       coord
	CursorPos  coord
	Attributes uint16
	Window     smallRect
	MaxSize    coord
}

type inputRecord struct {
	EventType uint16
	_         uint16
	Data      [16]byte
}

// Console - управление окном консоли.
type Console struct {
	inH, outH     syscall.Handle
	oldIn, oldOut uint32
}

// OpenConsole включает режим цветного вывода и ввод мыши, переключается на отдельный экран.
func OpenConsole() (*Console, error) {
	c := &Console{inH: syscall.Handle(os.Stdin.Fd()), outH: syscall.Handle(os.Stdout.Fd())}
	if r, _, e := procGetConsoleMode.Call(uintptr(c.inH), uintptr(unsafe.Pointer(&c.oldIn))); r == 0 {
		return nil, e
	}
	if r, _, e := procGetConsoleMode.Call(uintptr(c.outH), uintptr(unsafe.Pointer(&c.oldOut))); r == 0 {
		return nil, e
	}
	out := c.oldOut | enableProcessedOutput | enableVTProcessing
	if r, _, e := procSetConsoleMode.Call(uintptr(c.outH), uintptr(out)); r == 0 {
		return nil, e
	}
	in := (c.oldIn | enableWindowInput | enableMouseInput | enableExtendedFlags) &^
		(enableQuickEdit | enableLineInput | enableEchoInput | enableProcessedInput)
	procSetConsoleMode.Call(uintptr(c.inH), uintptr(in))
	procSetConsoleOutputCP.Call(65001)
	title, _ := syscall.UTF16PtrFromString("SCRCPY")
	procSetConsoleTitleW.Call(uintptr(unsafe.Pointer(title)))
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[0m\x1b[2J")
	return c, nil
}

// Close возвращает консоль в исходное состояние.
func (c *Console) Close() {
	os.Stdout.WriteString("\x1b[0m\x1b[?7h\x1b[?25h\x1b[?1049l")
	procSetConsoleMode.Call(uintptr(c.inH), uintptr(c.oldIn))
	procSetConsoleMode.Call(uintptr(c.outH), uintptr(c.oldOut))
}

func (c *Console) info() (consoleInfo, bool) {
	var ci consoleInfo
	r, _, _ := procGetConsoleScreenBufferInfo.Call(uintptr(c.outH), uintptr(unsafe.Pointer(&ci)))
	return ci, r != 0
}

// Size - размер видимой области в символах.
func (c *Console) Size() (int, int) {
	ci, ok := c.info()
	if !ok {
		return 80, 25
	}
	w := int(ci.Window.Right-ci.Window.Left) + 1
	h := int(ci.Window.Bottom-ci.Window.Top) + 1
	if w < 1 || h < 1 {
		return 80, 25
	}
	return w, h
}

func (c *Console) origin() (int, int) {
	ci, ok := c.info()
	if !ok {
		return 0, 0
	}
	return int(ci.Window.Left), int(ci.Window.Top)
}

// Events запускает чтение ввода и возвращает канал событий.
func (c *Console) Events() <-chan Event {
	ch := make(chan Event, 128)
	go func() {
		defer close(ch)
		var recs [64]inputRecord
		var n uint32
		var prevLeft uint32
		for {
			r, _, _ := procReadConsoleInputW.Call(uintptr(c.inH), uintptr(unsafe.Pointer(&recs[0])),
				uintptr(len(recs)), uintptr(unsafe.Pointer(&n)))
			if r == 0 {
				return
			}
			for i := 0; i < int(n); i++ {
				rec := &recs[i]
				switch rec.EventType {
				case 1: // клавиатура
					if binary.LittleEndian.Uint32(rec.Data[0:4]) == 0 {
						continue
					}
					ev := Event{Kind: evKey}
					ev.VK = binary.LittleEndian.Uint16(rec.Data[6:8])
					ev.Ch = rune(binary.LittleEndian.Uint16(rec.Data[10:12]))
					ctl := binary.LittleEndian.Uint32(rec.Data[12:16])
					ev.Ctrl = ctl&(0x0004|0x0008) != 0
					ch <- ev
				case 2: // мышь
					x := int(int16(binary.LittleEndian.Uint16(rec.Data[0:2])))
					y := int(int16(binary.LittleEndian.Uint16(rec.Data[2:4])))
					btn := binary.LittleEndian.Uint32(rec.Data[4:8])
					flags := binary.LittleEndian.Uint32(rec.Data[12:16])
					if flags&0x4 != 0 { // колесо
						w := 1
						if int16(btn>>16) < 0 {
							w = -1
						}
						ch <- Event{Kind: evWheel, Wheel: w}
						continue
					}
					left := btn & 1
					if left != 0 && prevLeft == 0 {
						ox, oy := c.origin()
						ch <- Event{Kind: evClick, X: x - ox, Y: y - oy}
					}
					prevLeft = left
				}
			}
		}
	}()
	return ch
}
