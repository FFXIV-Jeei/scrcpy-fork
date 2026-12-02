package main

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	reHostPort = regexp.MustCompile(`^(\d{1,3}(?:\.\d{1,3}){3})(?::(\d{2,5}))?$`)
	reCode     = regexp.MustCompile(`^\d{6}$`)
)

type wizardState struct {
	devices []Found
	info    string
}

// Prompt - страница с полями ввода.
type Prompt struct {
	Title      string
	Lines      []string
	Fields     []PField
	Vals       []string
	SubmitText string
	OnSubmit   func(vals []string)
	Extra      []Row
	Back       func()
}

type PField struct {
	Label, Hint string
	Mask        bool
	Max         int
}

func (a *App) firstFocusable(rows []Row) int {
	for i := range rows {
		if rows[i].focusable() {
			return i
		}
	}
	return -1
}

func (a *App) openPrompt(p *Prompt) {
	p.Vals = make([]string, len(p.Fields))
	a.prompt = p
	a.goPage(pagePrompt, 0)
	a.focus = a.firstFocusable(a.rows())
}

func (a *App) promptRows() []Row {
	p := a.prompt
	if p == nil {
		return nil
	}
	var rows []Row
	for i, f := range p.Fields {
		rows = append(rows, Row{Kind: rkInput, Icon: "▸", Title: f.Label, Hint: f.Hint,
			Value: &p.Vals[i], Mask: f.Mask, MaxLen: f.Max})
	}
	if p.SubmitText != "" {
		rows = append(rows, Row{Kind: rkButton, Icon: "►", Title: p.SubmitText, Sub: "Enter — подтвердить",
			BtnText: "Далее", Act: func() { p.OnSubmit(p.Vals) }})
	}
	rows = append(rows, p.Extra...)
	return rows
}

// ---------------------------------------------------------------- поиск телефона

func (a *App) openWizard() {
	a.goPage(pageWizard, 0)
	a.scanNetwork()
}

func (a *App) wizRows() []Row {
	var rows []Row
	if len(a.wiz.devices) > 0 {
		rows = append(rows, Row{Kind: rkSection, Title: "НАЙДЕНО В СЕТИ"})
		for _, d := range a.wiz.devices {
			d := d
			rows = append(rows, Row{Kind: rkButton, Icon: "■", Title: d.title(), Sub: d.tags(),
				BtnText: "Выбрать", Act: func() { a.connectDevice(d) }})
		}
	}
	rows = append(rows,
		Row{Kind: rkSection, Title: "ДРУГИЕ СПОСОБЫ"},
		Row{Kind: rkNav, Icon: "↔", Title: "Подключить по USB-кабелю", Sub: "Включит ADB по Wi-Fi, кабель потом можно убрать", Act: a.connectUSB},
		Row{Kind: rkNav, Icon: "▸", Title: "Ввести адрес вручную", Sub: "IP или IP:порт телефона", Act: a.openManualPrompt},
		Row{Kind: rkNav, Icon: "▸", Title: "Сопряжение по коду", Sub: "Android 11+: «Отладка по Wi-Fi»", Act: a.openPairPrompt},
		Row{Kind: rkNav, Icon: "↻", Title: "Сканировать заново", Sub: "Повторный поиск в сети", Act: a.scanNetwork},
	)
	return rows
}

func (a *App) scanNetwork() {
	a.startJob("Ищу телефон в сети…", func(ctx context.Context, status func(string)) func() {
		nets := LocalNets()
		var all []Found
		names := ""
		for _, n := range nets {
			status("Сканирую " + n.Prefix + ".0/24 (" + n.Name + ")")
			all = append(all, ScanNet(ctx, n, a.setProgress)...)
			names += " " + n.Prefix + ".0/24"
		}
		if a.adb != nil && ctx.Err() == nil {
			status("Ищу устройства с отладкой по Wi-Fi…")
			a.adb.StartServer(ctx)
			all = mergeMdns(all, a.adb.Mdns(ctx))
		} else {
			all = mergeMdns(all, nil)
		}
		return func() {
			a.wiz.devices = all
			switch {
			case len(nets) == 0:
				a.wiz.info = "Нет подключения к локальной сети"
			case len(all) == 0:
				a.wiz.info = "Ничего не найдено в" + names
			default:
				a.wiz.info = fmt.Sprintf("Сеть%s · найдено: %d", names, len(all))
			}
			a.focus = a.firstFocusable(a.rows())
			a.ensure = true
		}
	})
}

// connectDevice подключается к выбранному устройству, узнаёт его имя и размер экрана.
func (a *App) connectDevice(f Found) {
	if !a.toolsOK() {
		return
	}
	target := fmt.Sprintf("%s:%d", f.IP, f.Port)
	a.startJob("Подключаюсь к "+target+"…", func(ctx context.Context, status func(string)) func() {
		a.adb.StartServer(ctx)
		out := a.adb.Connect(ctx, target)
		if badConnect(out) {
			return func() {
				a.sayFor("Не удалось подключиться: "+out+" · включите «Отладку по Wi-Fi» на телефоне", 8)
			}
		}
		if !a.adb.WaitDevice(ctx, target, 20, status) {
			return func() { a.sayFor("Телефон не подтвердил подключение (окно «Разрешить отладку»)", 8) }
		}
		model := a.adb.Prop(ctx, target, "ro.product.model")
		man := a.adb.Prop(ctx, target, "ro.product.manufacturer")
		w, h := a.adb.ScreenSize(ctx, target)
		name := strings.TrimSpace(man + " " + model)
		if name == "" {
			name = "Android"
		}
		return func() {
			if a.conf.DeviceIp != "" && a.conf.DeviceIp != f.IP && a.conf.Main == nil {
				a.conf.Main = &MainPhone{Ip: a.conf.DeviceIp, Port: a.conf.DevicePort, Name: a.conf.DeviceName,
					W: a.conf.DeviceW, H: a.conf.DeviceH, PinEnc: a.conf.PinEnc, Swipe: a.conf.Swipe}
			}
			a.conf.DeviceIp, a.conf.DevicePort = f.IP, f.Port
			a.conf.DeviceName, a.conf.DeviceW, a.conf.DeviceH = name, w, h
			a.conf.Swipe = nil
			if err := saveConfig(a.conf); err != nil {
				a.sayFor("Не удалось сохранить config.json: "+err.Error(), 7)
			}
			a.openPinPrompt(true)
		}
	})
}

func (a *App) connectUSB() {
	if !a.toolsOK() {
		return
	}
	a.startJob("Ищу телефон по USB…", func(ctx context.Context, status func(string)) func() {
		a.adb.StartServer(ctx)
		serials := a.adb.UsbSerials(ctx)
		if len(serials) == 0 {
			return func() {
				a.sayFor("USB-устройство не найдено: включите «Отладку по USB», подключите кабель и разрешите доступ", 8)
			}
		}
		status("Определяю IP телефона…")
		ip := a.adb.PhoneWifiIP(ctx, serials[0])
		if ip == "" {
			return func() { a.sayFor("Не удалось определить IP телефона. Подключите его к Wi-Fi", 7) }
		}
		status("Включаю ADB по Wi-Fi (порт 5555)…")
		a.adb.TcpIP(ctx, serials[0], 5555)
		sleepCtx(ctx, 3*time.Second)
		return func() { a.connectDevice(Found{IP: ip, Port: 5555, ADB: true}) }
	})
}

func (a *App) openManualPrompt() {
	a.openPrompt(&Prompt{
		Title:      "Адрес телефона",
		Lines:      []string{"Введите IP телефона из «Настройки → О телефоне → IP-адрес». Если порт не 5555, добавьте его через двоеточие."},
		Fields:     []PField{{Label: "IP или IP:порт", Hint: "192.168.2.240", Max: 21}},
		SubmitText: "Подключиться",
		Back:       func() { a.goPage(pageWizard, 0); a.focus = a.firstFocusable(a.rows()) },
		OnSubmit: func(v []string) {
			m := reHostPort.FindStringSubmatch(strings.TrimSpace(v[0]))
			if m == nil {
				a.say("Неверный адрес. Пример: 192.168.2.240 или 192.168.2.240:5555")
				return
			}
			port := 5555
			if m[2] != "" {
				port, _ = strconv.Atoi(m[2])
			}
			a.connectDevice(Found{IP: m[1], Port: port, ADB: true})
		},
	})
}

func (a *App) openPairPrompt() {
	a.openPrompt(&Prompt{
		Title: "Сопряжение по коду",
		Lines: []string{
			"На телефоне: Настройки → Для разработчиков → Отладка по Wi-Fi → «Подключить устройство с помощью кода сопряжения».",
			"Впишите адрес и код с экрана телефона.",
		},
		Fields: []PField{
			{Label: "Адрес сопряжения", Hint: "IP:порт с экрана телефона", Max: 21},
			{Label: "Код сопряжения", Hint: "6 цифр", Max: 6},
		},
		SubmitText: "Выполнить сопряжение",
		Back:       func() { a.goPage(pageWizard, 0); a.focus = a.firstFocusable(a.rows()) },
		OnSubmit: func(v []string) {
			hp, code := strings.TrimSpace(v[0]), strings.TrimSpace(v[1])
			m := reHostPort.FindStringSubmatch(hp)
			if m == nil || m[2] == "" || !reCode.MatchString(code) {
				a.say("Неверный формат: адрес вида IP:порт и код из 6 цифр")
				return
			}
			a.pairDevice(m[1], hp, code)
		},
	})
}

func (a *App) pairDevice(ip, hostPort, code string) {
	if !a.toolsOK() {
		return
	}
	a.startJob("Выполняю сопряжение…", func(ctx context.Context, status func(string)) func() {
		a.adb.StartServer(ctx)
		ok, out := a.adb.Pair(ctx, hostPort, code)
		if !ok {
			return func() { a.sayFor("Сопряжение не удалось: "+out, 8) }
		}
		sleepCtx(ctx, 2*time.Second)
		for _, m := range a.adb.Mdns(ctx) {
			if m.IP == ip {
				return func() { a.connectDevice(Found{IP: ip, Port: m.Port, Wireless: true}) }
			}
		}
		return func() { a.openPortPrompt(ip) }
	})
}

func (a *App) openPortPrompt(ip string) {
	a.openPrompt(&Prompt{
		Title:      "Порт подключения",
		Lines:      []string{"Сопряжение выполнено. Впишите порт подключения: он указан на главном экране «Отладки по Wi-Fi» рядом с IP."},
		Fields:     []PField{{Label: "Порт", Hint: "например 41234", Max: 5}},
		SubmitText: "Подключиться",
		Back:       func() { a.goPage(pageWizard, 0); a.focus = a.firstFocusable(a.rows()) },
		OnSubmit: func(v []string) {
			p, err := strconv.Atoi(strings.TrimSpace(v[0]))
			if err != nil || p < 1024 || p > 65535 {
				a.say("Неверный порт")
				return
			}
			a.connectDevice(Found{IP: ip, Port: p, Wireless: true})
		},
	})
}

// ---------------------------------------------------------------- PIN

func (a *App) openPinPrompt(first bool) {
	hint := "только цифры"
	lines := []string{
		"PIN нужен только для авто-разблокировки экрана. Он хранится зашифрованным (Windows DPAPI) и открывается только вашей учётной записью.",
	}
	if !first {
		hint = "пусто — не менять, «-» — удалить"
	}
	p := &Prompt{
		Title:      "PIN-код телефона",
		Lines:      lines,
		Fields:     []PField{{Label: "PIN", Hint: hint, Mask: true, Max: 16}},
		SubmitText: "Сохранить PIN",
		Back:       func() { a.finishSetup(first) },
		OnSubmit: func(v []string) {
			pin := strings.TrimSpace(v[0])
			switch {
			case pin == "":
			case pin == "-":
				a.conf.PinEnc = ""
				_ = saveConfig(a.conf)
			default:
				enc, err := protectString(pin)
				if err != nil {
					a.sayFor("Не удалось зашифровать PIN: "+err.Error(), 6)
					return
				}
				a.conf.PinEnc = enc
				if err := saveConfig(a.conf); err != nil {
					a.sayFor("Не удалось сохранить config.json: "+err.Error(), 7)
					return
				}
			}
			a.finishSetup(first)
		},
		Extra: []Row{{Kind: rkButton, Icon: "►", Title: "Пропустить", Sub: "Телефон будет только просыпаться и смахивать экран",
			BtnText: "Пропустить", Act: func() { a.finishSetup(first) }}},
	}
	a.openPrompt(p)
}

func (a *App) finishSetup(first bool) {
	if first {
		a.offerTunnel(true) // дальше: поиск роутера OpenWrt и вопрос про туннель
		return
	}
	a.goPage(pageHome, 0)
}
