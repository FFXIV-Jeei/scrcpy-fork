package main

import (
	"context"
	"fmt"
	"strings"
)

// offerTunnel ищет роутер OpenWrt и, если нашёл, предлагает поднять защищённый туннель.
// first - вызов из первичной настройки (после ввода PIN).
func (a *App) offerTunnel(first bool) {
	dev := a.conf.DeviceIp
	if dev == "" {
		a.goPage(pageHome, 0)
		return
	}
	a.startJob("Ищу роутер OpenWrt…", func(ctx context.Context, status func(string)) func() {
		gw := phoneGateway(ctx, dev)
		ri := DetectRouter(ctx, gw)
		by := detectBypass(ctx)
		return func() {
			switch {
			case ri.Found():
				a.tunnelOfferPrompt(ri, by, first)
			case first:
				a.goPage(pageHome, 0)
				a.sayFor("Телефон настроен: "+a.deviceLabel()+" · роутер OpenWrt не найден, подключение напрямую", 6)
			default:
				a.openRouterIPPrompt()
			}
		}
	})
}

func (a *App) tunnelOfferPrompt(ri RouterInfo, by []string, first bool) {
	lines := []string{
		fmt.Sprintf("Найден роутер %s (%s).", ri.IP, ri.describe()),
		"Поднять защищённый SSH-туннель до телефона через этот роутер — в обход VPN и средств обхода блокировок, чтобы трафик ADB не урезался?",
	}
	routes := len(by) > 0
	if routes {
		lines = append(lines, "Обнаружено на ПК: "+strings.Join(by, ", ")+". Для маршрутов в обход один раз появится запрос UAC.")
	}
	lines = append(lines, "Пароль root спросят один раз в отдельном окне, он нигде не сохраняется: на роутер ставится только публичный ключ.")
	a.openPrompt(&Prompt{
		Title: "Туннель через OpenWrt",
		Lines: lines,
		Back:  func() { a.declineTunnel(first) },
		Extra: []Row{
			{Kind: rkButton, Icon: "►", Title: "Да, настроить туннель", Sub: "Ключ, туннель, маршруты в обход VPN",
				BtnText: "Да", Act: func() { a.setupTunnel(ri.IP, routes) }},
			{Kind: rkButton, Icon: "►", Title: "Нет, подключаться напрямую", Sub: "Можно включить позже в настройках",
				BtnText: "Нет", Act: func() { a.declineTunnel(first) }},
		},
	})
}

func (a *App) declineTunnel(first bool) {
	a.conf.UseTunnel = false
	_ = saveConfig(a.conf)
	a.stopPath()
	a.goPage(pageHome, 0)
	if first {
		a.sayFor("Телефон настроен: "+a.deviceLabel(), 5)
	}
}

func (a *App) openRouterIPPrompt() {
	ip := a.conf.RouterIp
	hint := "обычно 192.168.1.1 или 192.168.0.1"
	if ip != "" {
		hint = ip
	}
	a.openPrompt(&Prompt{
		Title:      "Адрес роутера OpenWrt",
		Lines:      []string{"Автоматически роутер не определился. Если у вас OpenWrt, впишите его адрес."},
		Fields:     []PField{{Label: "IP роутера", Hint: hint, Max: 15}},
		SubmitText: "Продолжить",
		Back:       func() { a.goPage(pageSettings, 0) },
		OnSubmit: func(v []string) {
			s := strings.TrimSpace(v[0])
			if s == "" {
				s = a.conf.RouterIp
			}
			if m := reHostPort.FindStringSubmatch(s); m == nil || m[2] != "" {
				a.say("Неверный адрес. Пример: 192.168.1.1")
				return
			}
			a.setupTunnel(s, a.conf.AddRoutes)
		},
	})
}

// routerSetup - кнопка в настройках: найти роутер и предложить туннель.
func (a *App) routerSetup() {
	if a.conf.DeviceIp == "" {
		a.say("Сначала выберите телефон")
		return
	}
	a.offerTunnel(false)
}

// setupTunnel: создаёт ключ, ставит его на роутер, настраивает исключения zapret и включает туннель.
func (a *App) setupTunnel(routerIP string, routes bool) {
	conf := a.conf
	conf.RouterIp = routerIP
	if conf.RouterUser == "" {
		conf.RouterUser = "root"
	}
	fail := func(msg string) func() {
		return func() {
			a.goPage(pageHome, 0)
			a.sayFor(msg, 10)
		}
	}
	a.startJob("Настраиваю вход на роутер…", func(ctx context.Context, status func(string)) func() {
		ssh := findSSH()
		if ssh == "" {
			return fail("Не найден ssh.exe: включите «Клиент OpenSSH» (Параметры → Приложения → Дополнительные компоненты)")
		}
		key := routerKeyPath()
		status("Создаю SSH-ключ…")
		if err := ensureRouterKey(ctx, key); err != nil {
			return fail(err.Error())
		}
		if r := routerSSH(ctx, ssh, key, conf.RouterUser, routerIP, "echo ok", 4); r.Code != 0 {
			status("Введите пароль root роутера в открывшемся окне…")
			if err := installRouterKey(ctx, ssh, key, conf.RouterUser, routerIP); err != nil {
				return fail("Не удалось установить ключ: " + err.Error())
			}
			if r = routerSSH(ctx, ssh, key, conf.RouterUser, routerIP, "echo ok", 4); r.Code != 0 {
				return fail("Вход по ключу не заработал. Добавьте ключ из файла " + key + ".pub в LuCI: System → Administration → SSH-Keys")
			}
		}
		status("Проверяю zapret на роутере…")
		z := routerSSH(ctx, ssh, key, conf.RouterUser, routerIP, routerZapretCmd, 4)
		zapret := z.Code == 0 && !strings.Contains(z.Out, "no-zapret")
		note := ""
		if zapret {
			if cmd := zapretExcludeCmd(conf.DeviceIp); cmd != "" {
				switch routerSSH(ctx, ssh, key, conf.RouterUser, routerIP, cmd, 6).Last {
				case "added":
					note = " · подсеть добавлена в исключения zapret"
				case "already":
					note = " · подсеть уже в исключениях zapret"
				}
			}
		}
		return func() {
			conf.UseTunnel, conf.ZapretExclude, conf.AddRoutes = true, zapret, routes
			a.conf = conf
			if err := saveConfig(a.conf); err != nil {
				a.sayFor("Не удалось сохранить config.json: "+err.Error(), 7)
			}
			a.stopPath()
			a.goPage(pageHome, 0)
			a.sayFor("Туннель через "+routerIP+" настроен"+note, 7)
		}
	})
}

// setTunnel - переключатель «Туннель OpenWrt».
func (a *App) setTunnel(v int) {
	if v == 1 {
		if a.conf.RouterIp != "" && fileExists(routerKeyPath()) {
			a.conf.UseTunnel = true
			_ = saveConfig(a.conf)
			a.stopPath()
			a.say("Туннель включён: применится при следующем подключении")
		} else {
			a.routerSetup()
		}
		return
	}
	a.conf.UseTunnel = false
	_ = saveConfig(a.conf)
	a.stopPath()
	a.say("Туннель выключен: применится при следующем подключении")
}

func (a *App) tunnelRow() Row {
	return Row{Kind: rkToggle, Icon: "⇄", Title: "Туннель OpenWrt", Sub: "SSH через роутер, в обход VPN",
		Get: func() int { return b2i(a.conf.UseTunnel) },
		Set: a.setTunnel}
}

func (a *App) tunnelText() (string, RGB) {
	if !a.conf.UseTunnel {
		return "выкл", colDim
	}
	if p := a.getPath(); p != nil && p.tunnel && !p.TunnelUp() {
		return "упал", colBad
	}
	return "вкл", colGreen
}
