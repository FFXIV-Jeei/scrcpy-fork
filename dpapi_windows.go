//go:build windows

package main

import (
	"encoding/hex"
	"errors"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	procLocalFree          = kernel32.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func blobBytes(b dataBlob) []byte {
	if b.cbData == 0 || b.pbData == nil {
		return nil
	}
	out := make([]byte, b.cbData)
	copy(out, unsafe.Slice(b.pbData, b.cbData))
	return out
}

// protectString шифрует строку средствами Windows (DPAPI, текущий пользователь).
// Формат (hex от UTF-16) совпадает с ConvertFrom-SecureString из PowerShell.
func protectString(s string) (string, error) {
	raw := encodeUTF16LE(s)
	if len(raw) == 0 {
		return "", errors.New("пустая строка")
	}
	in := dataBlob{uint32(len(raw)), &raw[0]}
	var out dataBlob
	r, _, e := procCryptProtectData.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)))
	runtime.KeepAlive(raw)
	if r == 0 {
		return "", e
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	return hex.EncodeToString(blobBytes(out)), nil
}

func unprotectString(h string) (string, error) {
	enc, err := hex.DecodeString(h)
	if err != nil || len(enc) == 0 {
		return "", errors.New("неверный формат")
	}
	in := dataBlob{uint32(len(enc)), &enc[0]}
	var out dataBlob
	r, _, e := procCryptUnprotectData.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)))
	runtime.KeepAlive(enc)
	if r == 0 {
		return "", e
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	raw := blobBytes(out)
	return decodeUTF16LE(raw), nil
}
