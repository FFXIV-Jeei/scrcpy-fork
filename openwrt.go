package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RouterInfo - что удалось узнать о роутере.
type RouterInfo struct {
	IP       string
	LuCI     bool // веб-интерфейс OpenWrt (uhttpd/LuCI)
	Dropbear bool // SSH-сервер Dropbear (стоит на OpenWrt)
}

func (r RouterInfo) Found() bool { return r.LuCI || r.Dropbear }

func (r RouterInfo) describe() string {
	var t []string
	if r.LuCI {
		t = append(t, "LuCI")
	}
	if r.Dropbear {
		t = append(t, "SSH Dropbear")
	}
	return strings.Join(t, ", ")
}

// DetectRouter проверяет адрес: отвечает ли там OpenWrt (по вебу LuCI и баннеру SSH).
func DetectRouter(ctx context.Context, ip string) RouterInfo {
	ri := RouterInfo{IP: ip}
	if ip == "" {
		return ri
	}
	client := &http.Client{Timeout: 2500 * time.Millisecond}
	if req, err := http.NewRequestWithContext(ctx, "GET", "http://"+ip+"/", nil); err == nil {
		if resp, err := client.Do(req); err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			low := strings.ToLower(string(body))
			srv := strings.ToLower(resp.Header.Get("Server"))
			if strings.Contains(srv, "uhttpd") || strings.Contains(low, "luci") || strings.Contains(low, "openwrt") {
				ri.LuCI = true
			}
		}
	}
	if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "22"), 1500*time.Millisecond); err == nil {
		_ = c.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
		buf := make([]byte, 64)
		n, _ := c.Read(buf)
		c.Close()
		if strings.Contains(strings.ToLower(string(buf[:n])), "dropbear") {
			ri.Dropbear = true
		}
	}
	return ri
}

// freePort возвращает первый свободный локальный порт, начиная со start.
func freePort(start int) int {
	for p := start; p < start+30; p++ {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			l.Close()
			return p
		}
	}
	return start
}
