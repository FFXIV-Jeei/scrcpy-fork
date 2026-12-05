package main

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Net - локальная сеть /24, в которой ищем телефон.
type Net struct {
	IP, Prefix, Name string
}

// Found - найденное в сети устройство.
type Found struct {
	IP        string
	Port      int
	ADB       bool // открыт порт 5555
	Wireless  bool // найден через mDNS (отладка по Wi-Fi)
	MAC, Name string
}

func (f Found) title() string {
	if f.Name != "" {
		return f.IP + "  " + f.Name
	}
	return f.IP
}

func (f Found) tags() string {
	var t []string
	if f.ADB {
		t = append(t, "ADB :"+strconv.Itoa(f.Port))
	}
	if f.Wireless && !f.ADB {
		t = append(t, "Отладка по Wi-Fi :"+strconv.Itoa(f.Port))
	}
	if !f.ADB && !f.Wireless {
		t = append(t, "порт ADB закрыт")
	}
	if f.MAC != "" {
		t = append(t, f.MAC)
	}
	return strings.Join(t, " · ")
}

// LocalNets возвращает частные IPv4-сети физических адаптеров (без VPN/виртуальных).
func LocalNets() []Net {
	var res []Net
	seen := map[string]bool{}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualName(ifc.Name) {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, ad := range addrs {
			ipn, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipn.IP.To4()
			if ip4 == nil || !isPrivate4(ip4) {
				continue
			}
			prefix := fmt.Sprintf("%d.%d.%d", ip4[0], ip4[1], ip4[2])
			if seen[prefix] {
				continue
			}
			seen[prefix] = true
			res = append(res, Net{IP: ip4.String(), Prefix: prefix, Name: ifc.Name})
		}
	}
	return res
}

func lastOctet(ip string) int {
	i := strings.LastIndex(ip, ".")
	n, _ := strconv.Atoi(ip[i+1:])
	return n
}

// ScanNet проверяет порт ADB (5555) у всех адресов сети, затем дополняет список из ARP-таблицы.
func ScanNet(ctx context.Context, n Net, progress func(done, total int)) []Found {
	const total = 254
	var mu sync.Mutex
	found := map[string]*Found{}
	var done int32
	var wg sync.WaitGroup
	sem := make(chan struct{}, 100)
	dialer := &net.Dialer{Timeout: 700 * time.Millisecond}

	for i := 1; i <= total; i++ {
		ip := fmt.Sprintf("%s.%d", n.Prefix, i)
		if ctx.Err() != nil {
			break
		}
		if ip == n.IP {
			progress(int(atomic.AddInt32(&done, 1)), total)
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			defer func() { <-sem }()
			conn, err := dialer.DialContext(ctx, "tcp", ip+":5555")
			if err == nil {
				conn.Close()
				mu.Lock()
				found[ip] = &Found{IP: ip, Port: 5555, ADB: true}
				mu.Unlock()
			}
			progress(int(atomic.AddInt32(&done, 1)), total)
		}(ip)
	}
	wg.Wait()

	// ARP-таблица: видит и те устройства, у которых порт ADB закрыт
	if out, _ := runHidden(ctx, 6*time.Second, "arp", "-a"); out != "" {
		for ip, mac := range parseArp(out) {
			if !strings.HasPrefix(ip, n.Prefix+".") || ip == n.IP {
				continue
			}
			if f, ok := found[ip]; ok {
				f.MAC = mac
			} else {
				found[ip] = &Found{IP: ip, Port: 5555, MAC: mac}
			}
		}
	}

	// имена устройств (если роутер их знает)
	nctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var wg2 sync.WaitGroup
	for _, f := range found {
		wg2.Add(1)
		go func(f *Found) {
			defer wg2.Done()
			names, err := net.DefaultResolver.LookupAddr(nctx, f.IP)
			if err == nil && len(names) > 0 {
				mu.Lock()
				f.Name = strings.TrimSuffix(names[0], ".")
				mu.Unlock()
			}
		}(f)
	}
	wg2.Wait()

	res := make([]Found, 0, len(found))
	for _, f := range found {
		res = append(res, *f)
	}
	return res
}

// mergeMdns добавляет устройства с включённой "Отладкой по Wi-Fi" и сортирует список.
func mergeMdns(list []Found, ms []HostPort) []Found {
	idx := map[string]int{}
	for i, f := range list {
		idx[f.IP] = i
	}
	for _, m := range ms {
		if i, ok := idx[m.IP]; ok {
			list[i].Wireless = true
			if !list[i].ADB {
				list[i].Port = m.Port
			}
		} else {
			list = append(list, Found{IP: m.IP, Port: m.Port, Wireless: true})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		ai := list[i].ADB || list[i].Wireless
		aj := list[j].ADB || list[j].Wireless
		if ai != aj {
			return ai
		}
		return lastOctet(list[i].IP) < lastOctet(list[j].IP)
	})
	return list
}
