package main

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// routerNeighCmd читает на роутере OpenWrt аренды DHCP (имена) и ARP-таблицу (все живые устройства сети).
const routerNeighCmd = `cat /tmp/dhcp.leases 2>/dev/null; echo ---ARP---; cat /proc/net/arp 2>/dev/null; echo done`

// parseRouterNeighbors разбирает вывод routerNeighCmd.
// Аренды DHCP: "срок mac ip имя clientid"; ARP: "IP  тип  флаги  mac  маска  интерфейс".
func parseRouterNeighbors(out string) []Found {
	names := map[string]string{}
	macs := map[string]string{}
	var order []string
	seen := map[string]bool{}
	add := func(ip string) {
		if !seen[ip] {
			seen[ip] = true
			order = append(order, ip)
		}
	}
	valid := func(s string) bool {
		ip := net.ParseIP(s).To4()
		return ip != nil && isPrivate4(ip) && !strings.HasSuffix(s, ".255") && !strings.HasSuffix(s, ".0")
	}
	inArp := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "done" {
			continue
		}
		if line == "---ARP---" {
			inArp = true
			continue
		}
		f := strings.Fields(line)
		if !inArp {
			if len(f) >= 3 && valid(f[2]) {
				add(f[2])
				macs[f[2]] = strings.ToLower(f[1])
				if len(f) >= 4 && f[3] != "*" {
					names[f[2]] = f[3]
				}
			}
			continue
		}
		if len(f) >= 4 && valid(f[0]) && f[2] != "0x0" {
			mac := strings.ToLower(f[3])
			if mac == "00:00:00:00:00:00" {
				continue
			}
			add(f[0])
			macs[f[0]] = mac
		}
	}
	res := make([]Found, 0, len(order))
	for _, ip := range order {
		res = append(res, Found{IP: ip, Port: 5555, MAC: macs[ip], Name: names[ip]})
	}
	return res
}

// probeADB проверяет с этого ПК, открыт ли порт 5555 у каждого устройства, и сортирует список.
func probeADB(ctx context.Context, list []Found) []Found {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 50)
	d := &net.Dialer{Timeout: 800 * time.Millisecond}
	for i := range list {
		wg.Add(1)
		sem <- struct{}{}
		go func(f *Found) {
			defer wg.Done()
			defer func() { <-sem }()
			c, err := d.DialContext(ctx, "tcp", fmt.Sprintf("%s:%d", f.IP, f.Port))
			if err == nil {
				c.Close()
				f.ADB = true
			}
		}(&list[i])
	}
	wg.Wait()
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].ADB != list[j].ADB {
			return list[i].ADB
		}
		return lastOctet(list[i].IP) < lastOctet(list[j].IP)
	})
	return list
}

// searchViaRouter - клавиша N: ищет устройства по таблицам роутера OpenWrt (видит и другие подсети/VLAN),
// результат показывается в том же списке, что и обычный поиск.
func (a *App) searchViaRouter() {
	if a.conf.RouterIp == "" {
		a.sayFor("Роутер не задан: на главной откройте строку «Защищённый туннель» и укажите роутер OpenWrt", 7)
		return
	}
	conf := a.conf
	own := map[string]bool{conf.RouterIp: true}
	for _, n := range LocalNets() {
		own[n.IP] = true
	}
	a.startJob("Ищу устройства через роутер "+conf.RouterIp+"…", func(ctx context.Context, status func(string)) func() {
		fail := func(msg string) func() { return func() { a.sayFor(msg, 8) } }
		ssh := findSSH()
		if ssh == "" {
			return fail("Не найден ssh.exe: включите «Клиент OpenSSH» (Параметры → Приложения → Дополнительные компоненты)")
		}
		key := routerKeyPath()
		if !fileExists(key) {
			return fail("Нет ключа для роутера: сначала настройте защищённый туннель")
		}
		r := routerSSH(ctx, ssh, key, conf.RouterUser, conf.RouterIp, routerNeighCmd, 5)
		if r.Code != 0 {
			return fail("Не удалось войти на роутер " + conf.RouterIp + " по ключу")
		}
		var list []Found
		for _, f := range parseRouterNeighbors(r.Out) {
			if !own[f.IP] {
				list = append(list, f)
			}
		}
		status(fmt.Sprintf("Проверяю порт ADB у %d устройств…", len(list)))
		list = probeADB(ctx, list)
		return func() {
			a.wiz.devices = list
			a.wiz.info = fmt.Sprintf("Роутер %s · найдено: %d", conf.RouterIp, len(list))
			a.goPage(pageWizard, 0)
			a.focus = a.firstFocusable(a.rows())
			if len(list) == 0 {
				a.sayFor("Роутер не знает ни одного устройства в сети", 6)
			}
		}
	})
}

// backToMain - клавиша H: возвращает основной телефон (тот, что был выбран до переключения на другой).
func (a *App) backToMain() {
	m := a.conf.Main
	switch {
	case m == nil || m.Ip == "":
		a.sayFor("Основной телефон не задан: он запоминается, когда вы выбираете другой телефон", 7)
		return
	case m.Ip == a.conf.DeviceIp && m.Port == a.conf.DevicePort:
		a.say("Это уже основной телефон")
		return
	}
	if a.sess != nil {
		a.stopSession()
	}
	a.reconnecting = false
	a.fails = 0
	a.conf.DeviceIp, a.conf.DevicePort = m.Ip, m.Port
	a.conf.DeviceName, a.conf.DeviceW, a.conf.DeviceH = m.Name, m.W, m.H
	a.conf.PinEnc, a.conf.LockType, a.conf.Swipe = m.PinEnc, m.LockType, m.Swipe
	if err := saveConfig(a.conf); err != nil {
		a.sayFor("Не удалось сохранить config.json: "+err.Error(), 7)
		return
	}
	name := m.Name
	if name == "" {
		name = m.Ip
	}
	a.sayFor("Основной телефон: "+name+" ("+m.Ip+")", 5)
}
