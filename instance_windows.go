//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var procCreateMutexW = kernel32.NewProc("CreateMutexW")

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
