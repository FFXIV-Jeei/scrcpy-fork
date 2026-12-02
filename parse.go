package main

import (
	"net"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

var (
	reRouteDefault = regexp.MustCompile(`^\s*0\.0\.0\.0\s+0\.0\.0\.0\s+(\d+\.\d+\.\d+\.\d+)\s+(\d+\.\d+\.\d+\.\d+)\s+(\d+)`)
	reArp          = regexp.MustCompile(`(?i)^\s*(\d+\.\d+\.\d+\.\d+)\s+([0-9a-f]{2}(?:-[0-9a-f]{2}){5})\s`)
	reMdns         = regexp.MustCompile(`_adb-tls-connect\._tcp\.?\s+(\d+\.\d+\.\d+\.\d+):(\d+)`)
	reAdbDev       = regexp.MustCompile(`^(\S+)\s+(device|offline|unauthorized)\s*$`)
	reSize         = regexp.MustCompile(`(\d{3,5})x(\d{3,5})`)
	reInet         = regexp.MustCompile(`inet\s+(\d+\.\d+\.\d+\.\d+)/`)
	reSrc          = regexp.MustCompile(`src\s+(\d+\.\d+\.\d+\.\d+)`)
	reFail         = regexp.MustCompile(`(?i)failed|cannot|unable|refused|timed out`)
	reVirtualName  = regexp.MustCompile(`(?i)virtual|vpn|tap|wintun|hyper-v|vmware|virtualbox|radmin|tun|loopback|bluetooth|vethernet|wsl|npcap|docker`)
)

type gwEntry struct {
	Gateway string
	Iface   string
	Metric  int
}

// parseDefaultRoutes разбирает вывод "route print -4": маршруты по умолчанию.
func parseDefaultRoutes(out string) []gwEntry {
	var res []gwEntry
	for _, line := range strings.Split(out, "\n") {
		m := reRouteDefault.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		metric, _ := strconv.Atoi(m[3])
		res = append(res, gwEntry{Gateway: m[1], Iface: m[2], Metric: metric})
	}
	return res
}

// gatewayFor подбирает шлюз для подсети a.b.c (лучший по метрике), иначе a.b.c.1.
func gatewayFor(prefix string, gws []gwEntry) string {
	best := ""
	bestMetric := 1 << 30
	for _, g := range gws {
		if strings.HasPrefix(g.Gateway, prefix+".") && g.Metric < bestMetric {
			best, bestMetric = g.Gateway, g.Metric
		}
	}
	if best == "" {
		return prefix + ".1"
	}
	return best
}

// parseArp разбирает вывод "arp -a": IP -> MAC (без широковещательных и мультикаст-записей).
func parseArp(out string) map[string]string {
	res := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		m := reArp.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ip, mac := m[1], strings.ToLower(m[2])
		if strings.HasPrefix(mac, "ff-ff-ff") || strings.HasPrefix(mac, "01-00-5e") || strings.HasPrefix(mac, "00-00-00") {
			continue
		}
		if strings.HasSuffix(ip, ".255") || strings.HasSuffix(ip, ".0") {
			continue
		}
		res[ip] = strings.ReplaceAll(mac, "-", ":")
	}
	return res
}

type HostPort struct {
	IP   string
	Port int
}

// parseMdns разбирает вывод "adb mdns services".
func parseMdns(out string) []HostPort {
	var res []HostPort
	for _, line := range strings.Split(out, "\n") {
		m := reMdns.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		p, _ := strconv.Atoi(m[2])
		res = append(res, HostPort{IP: m[1], Port: p})
	}
	return res
}

type adbDev struct{ Serial, State string }

// parseAdbDevices разбирает вывод "adb devices".
func parseAdbDevices(out string) []adbDev {
	var res []adbDev
	for _, line := range strings.Split(out, "\n") {
		m := reAdbDev.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		res = append(res, adbDev{Serial: m[1], State: m[2]})
	}
	return res
}

// parseWmSize достаёт размер экрана из "wm size" (берётся последнее значение).
func parseWmSize(out string) (int, int) {
	all := reSize.FindAllStringSubmatch(out, -1)
	if len(all) == 0 {
		return 720, 1640
	}
	last := all[len(all)-1]
	w, _ := strconv.Atoi(last[1])
	h, _ := strconv.Atoi(last[2])
	return w, h
}

func firstGroup(re *regexp.Regexp, s string) string {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return m[1]
}

func isPrivate4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil || (ip4[0] == 169 && ip4[1] == 254) {
		return false
	}
	return ip4[0] == 10 || (ip4[0] == 192 && ip4[1] == 168) || (ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31)
}

func isVirtualName(name string) bool { return reVirtualName.MatchString(name) }

func decodeUTF16LE(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

func encodeUTF16LE(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[2*i] = byte(v)
		b[2*i+1] = byte(v >> 8)
	}
	return b
}

// wrapText переносит текст по словам на строки не длиннее width символов.
func wrapText(s string, width int) []string {
	if width < 4 {
		return []string{s}
	}
	var lines []string
	cur := ""
	for _, w := range strings.Fields(s) {
		if cur == "" {
			cur = w
		} else if runeLen(cur)+1+runeLen(w) <= width {
			cur += " " + w
		} else {
			lines = append(lines, cur)
			cur = w
		}
		for runeLen(cur) > width {
			r := []rune(cur)
			lines = append(lines, string(r[:width]))
			cur = string(r[width:])
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
