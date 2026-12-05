//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	procCreateMutexW = kernel32.NewProc("CreateMutexW")
	procCloseHandle  = kernel32.NewProc("CloseHandle")
)

// acquireSingleInstance возвращает false, если программа уже запущена.
func acquireSingleInstance() bool {
	name, err := syscall.UTF16PtrFromString(`Local\scrcpy-fork-ctl`)
	if err != nil {
		return true
	}
	h, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return true
	}
	if errno, ok := e.(syscall.Errno); ok && errno == 183 { // ERROR_ALREADY_EXISTS
		return false
	}
	return true
}

// acquireSingleInstanceWait ждёт до d, пока другая копия (например, старая перед самообновлением)
// отпустит мьютекс. Каждая неудачная попытка закрывает свой дескриптор, иначе мьютекс не освободился бы.
func acquireSingleInstanceWait(d time.Duration) bool {
	deadline := time.Now().Add(d)
	name, err := syscall.UTF16PtrFromString(`Local\scrcpy-fork-ctl`)
	if err != nil {
		return true
	}
	for {
		h, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
		if h == 0 {
			return true
		}
		if errno, ok := e.(syscall.Errno); ok && errno == 183 { // ERROR_ALREADY_EXISTS
			procCloseHandle.Call(h)
			if time.Now().After(deadline) {
				return false
			}
			time.Sleep(200 * time.Millisecond)
			continue
		}
		return true
	}
}
