//go:build windows

package main

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const createNoWindow = 0x08000000

// hide запрещает появление чёрного окна консоли у дочернего процесса.
func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// runHidden запускает программу без окна и возвращает её вывод (stdout+stderr).
func runHidden(ctx context.Context, timeout time.Duration, exe string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	hide(cmd)
	cmd.WaitDelay = 2 * time.Second // adb может оставить фоновый сервер, не ждём его бесконечно
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}
