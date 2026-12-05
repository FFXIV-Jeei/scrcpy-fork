package main

import "fmt"

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (a *App) toggle(icon, title, sub string, p *bool) Row {
	return Row{Kind: rkToggle, Icon: icon, Title: title, Sub: sub,
		Get: func() int { return b2i(*p) },
		Set: func(v int) { *p = v == 1 }}
}

func (a *App) seg(icon, title, sub string, opts []string, p *int) Row {
	return Row{Kind: rkSeg, Icon: icon, Title: title, Sub: sub, Opts: opts,
		Get: func() int { return *p },
		Set: func(v int) { *p = v }}
}

func (a *App) rows() []Row {
	switch a.page {
	case pageHome:
		return a.homeRows()
	case pageDiag:
		return a.diagRows()
	case pageWizard:
		return a.wizRows()
	case pagePrompt:
		return a.promptRows()
	case pageSettings:
		switch a.tab {
		case 0:
			return a.mainRows()
		case 1:
			return a.styleRows()
		}
		return a.aboutRows()
	}
	return nil
}

func (a *App) homeRows() []Row {
	phoneSub := "Не выбран — нажмите «Найти»"
	if a.conf.DeviceIp != "" {
		phoneSub = a.deviceLabel() + " · " + a.conf.DeviceIp
	}
	rows := []Row{
		{Kind: rkCycle, Icon: "≡", Title: "Профиль", Sub: "Качество картинки и задержка",
			Opts: qualityNames,
			Get:  func() int { return a.cfg.Quality },
			Set:  func(v int) { a.cfg.Quality = v; a.qualityChanged() }},
		a.phoneVolumeRow(),
		a.pcVolumeRow(),
		{Kind: rkButton, Icon: "■", Title: "Телефон", Sub: phoneSub, BtnText: "Найти",
			Act: a.openWizard},
		{Kind: rkNav, Icon: "↔", Title: "Диагностика", Sub: "Пинг, потери, джиттер, скорость ADB",
			Act: func() { a.goPage(pageDiag, 0) }},
		a.tunnelRow(),
		{Kind: rkToggle, Icon: "↻", Title: "Автообновление", Sub: "scrcpy и форк, зеркала для РФ",
			Get: func() int { return b2i(a.cfg.AutoScrcpy && a.cfg.AutoFork) },
			Set: func(v int) { a.cfg.AutoScrcpy = v == 1; a.cfg.AutoFork = v == 1 }},
	}
	if a.conf.RouterIp != "" {
		rows = append(rows, Row{Kind: rkNav, Icon: "▸", Title: "Найти через роутер [N]",
			Sub: "Устройства из таблиц роутера OpenWrt", Act: a.searchViaRouter})
	}
	if m := a.conf.Main; m != nil && m.Ip != "" && (m.Ip != a.conf.DeviceIp || m.Port != a.conf.DevicePort) {
		rows = append(rows, Row{Kind: rkNav, Icon: "▸", Title: "Вернуть основной телефон [H]",
			Sub: m.Ip, Act: a.backToMain})
	}
	return rows
}

func (a *App) metricsSnap() (MetricsSnap, bool) {
	if p := a.getPath(); p != nil && p.metrics != nil {
		return p.metrics.snapshot(), true
	}
	return MetricsSnap{}, false
}

func (a *App) diagRows() []Row {
	snap, ok := a.metricsSnap()
	ping, pingT := "— (нет данных)", 0
	loss, lossT := "—", 0
	jit, jitT := "—", 0
	down, hist := "—", "—"
	mode := "—"
	if ok {
		mode = snap.Mode
		if snap.HavePing {
			if snap.Ping < 0 {
				ping, pingT = "TIMEOUT", 3
			} else {
				ping, pingT = fmt.Sprintf("%d мс", snap.Ping), pingTone(snap.Ping)
			}
			loss, lossT = fmt.Sprintf("%d %%", snap.Loss), lossTone(snap.Loss)
			jit, jitT = fmt.Sprintf("%d мс", snap.Jitter), jitterTone(snap.Jitter)
			hist = spark(snap.Samples)
		}
		if snap.HaveRate {
			down = "↓ " + fmtRate(snap.Down) + "   ↑ " + fmtRate(snap.Up)
		}
	}
	tt, _ := a.tunnelText()
	return []Row{
		{Kind: rkSection, Title: "СВЯЗЬ С ТЕЛЕФОНОМ · " + mode},
		{Kind: rkInfo, Icon: "↔", Title: "Пинг", Sub: ping, Tone: pingT},
		{Kind: rkInfo, Icon: "▽", Title: "Потери", Sub: loss, Tone: lossT},
		{Kind: rkInfo, Icon: "≈", Title: "Джиттер", Sub: jit, Tone: jitT},
		{Kind: rkInfo, Icon: "↕", Title: "Скорость ADB", Sub: down},
		{Kind: rkInfo, Icon: "▂", Title: "История пинга", Sub: hist},
		{Kind: rkSection, Title: "ПУТЬ"},
		{Kind: rkInfo, Icon: "⇄", Title: "Туннель", Sub: tt + " · профиль " + qualityNames[clampI(a.cfg.Quality, 0, 2)]},
	}
}

// liveStrip - короткая строка показателей под статусом на главном экране.
func (a *App) liveStrip() (string, RGB) {
	snap, ok := a.metricsSnap()
	if !ok || !snap.HavePing {
		return "", colDim
	}
	ping, col := "TIMEOUT", colBad
	if snap.Ping >= 0 {
		ping = fmt.Sprintf("%d мс", snap.Ping)
		col = []RGB{colDim, colGreen, colWarn, colBad}[pingTone(snap.Ping)]
	}
	rate := ""
	if snap.HaveRate {
		rate = " · ↓ " + fmtRate(snap.Down) + " ↑ " + fmtRate(snap.Up)
	}
	return fmt.Sprintf("%s%s · потери %d%%", ping, rate, snap.Loss), col
}

func (a *App) mainRows() []Row {
	return []Row{
		{Kind: rkSection, Title: "ТЕЛЕФОН"},
		{Kind: rkNav, Icon: "■", Title: "Найти другой телефон", Sub: "Поиск в сети, USB или по коду", Act: a.openWizard},
		{Kind: rkNav, Icon: "▸", Title: "Блокировка телефона", Sub: "PIN, пароль или графический ключ для авто-разблокировки", Act: func() { a.openPinPrompt(false) }},
		{Kind: rkNav, Icon: "▸", Title: "Разблокировать сейчас", Sub: "Пробуждение, свайп и ввод PIN, пароля или ключа", Act: a.unlockNow},
		{Kind: rkNav, Icon: "↻", Title: "Переподключить ADB", Sub: "Если пропала связь по Wi-Fi", Act: a.reconnect},
		{Kind: rkSection, Title: "ОБНОВЛЕНИЯ"},
		a.toggle("↻", "Обновлять scrcpy", "Оригинал Genymobile", &a.cfg.AutoScrcpy),
		a.toggle("↻", "Обновлять форк", "cyber-videokarta/scrcpy-fork", &a.cfg.AutoFork),
		a.seg("▼", "Источник загрузки", "Авто: зеркала, затем GitHub · SHA-256 проверяется всегда",
			[]string{"Авто", "Зеркала", "GitHub"}, &a.cfg.Mirror),
		{Kind: rkInfo, Icon: "●", Title: "Версия scrcpy", Sub: a.scrcpyVersionText()},
		{Kind: rkNav, Icon: "↻", Title: "Проверить обновления сейчас", Sub: "scrcpy и форк · Esc — отмена", Act: func() { a.startUpdates(true, nil) }},
		{Kind: rkSection, Title: "ПОДКЛЮЧЕНИЕ"},
		a.toggle("⇄", "Автопереподключение", "Вернуть связь при обрыве", &a.cfg.Reconnect),
		{Kind: rkToggle, Icon: "♪", Title: "Звук с телефона", Sub: "Звук телефона играет на ПК (перезапустит scrcpy)",
			Get: func() int { return b2i(a.cfg.Audio) },
			Set: func(v int) { a.cfg.Audio = v == 1; a.restartSession("Звук") }},
		a.tunnelRow(),
		{Kind: rkToggle, Icon: "↯", Title: "Маршруты в обход VPN", Sub: "До телефона и роутера мимо VPN/TUN (UAC)",
			Get: func() int { return b2i(a.conf.AddRoutes) },
			Set: func(v int) { a.conf.AddRoutes = v == 1; _ = saveConfig(a.conf); a.stopPath() }},
		{Kind: rkNav, Icon: "▸", Title: "Настроить роутер OpenWrt", Sub: "Найти роутер, поставить ключ, включить туннель", Act: a.routerSetup},
		{Kind: rkSection, Title: "ОКНО ТЕЛЕФОНА"},
		{Kind: rkToggle, Icon: "▯", Title: "Окно как экран телефона", Sub: "Без рамки, закруглённые углы. Alt + тянуть — переместить, Alt+F4 — закрыть",
			Get: func() int { return b2i(a.cfg.PhoneWindow) },
			Set: func(v int) { a.cfg.PhoneWindow = v == 1; a.restartSession("Окно телефона") }},
		{Kind: rkSeg, Icon: "◜", Title: "Скругление углов", Sub: "Применяется сразу", Opts: []string{"Нет", "Мало", "Средне", "Сильно"},
			Get: func() int { return a.cfg.Rounding },
			Set: func(v int) { a.cfg.Rounding = clampI(v, 0, len(roundingPct)-1); a.applyRounding() }},
	}
}

// phoneVolumeRow - ползунок громкости на самом телефоне.
func (a *App) phoneVolumeRow() Row {
	sub := "Музыка и видео на телефоне"
	if a.sess == nil && a.conf.DeviceIp == "" {
		sub = "Сначала выберите телефон"
	}
	return Row{Kind: rkSlider, Key: "phoneVolume", Icon: "♪", Title: "Громкость телефона", Sub: sub,
		Get: func() int { return a.volPct },
		Set: func(v int) { a.setPhoneVolume(v) }}
}

// pcVolumeRow - ползунок громкости звука телефона, который играет на ПК.
func (a *App) pcVolumeRow() Row {
	sub, tone := "Громкость звука телефона на этом ПК", 0
	if !a.cfg.Audio {
		sub, tone = "Звук выключен: Настройки → Звук с телефона", 2
	}
	return Row{Kind: rkSlider, Key: "pcVolume", Icon: "♫", Title: "Звук телефона на ПК", Sub: sub, Tone: tone,
		Get: func() int { return a.cfg.PCVolume },
		Set: func(v int) { a.cfg.PCVolume = clampI(v, 0, 100); a.save() }}
}

func (a *App) styleRows() []Row {
	names := make([]string, len(accents))
	for i, c := range accents {
		names[i] = c.Name
	}
	return []Row{
		{Kind: rkSection, Title: "ЦВЕТА"},
		{Kind: rkSwatch, Icon: "●", Title: "Цвет акцента", Sub: "Применяется сразу", Opts: names,
			Get: func() int { return a.cfg.Accent },
			Set: func(v int) { a.cfg.Accent = v }},
		a.seg("■", "Фон окна", "Тон космоса", []string{"Ночь", "Глубина", "Чёрный"}, &a.cfg.Background),
		a.seg("≈", "Туманности", "Цветные облака на фоне", []string{"Выкл", "Мягко", "Ярко"}, &a.cfg.Nebula),
		{Kind: rkSection, Title: "ГРАФИКА"},
		a.toggle("★", "Космос на фоне", "Анимация звёзд", &a.cfg.Space),
		a.seg("☆", "Количество звёзд", "Больше — красивее", []string{"Мало", "Средне", "Много"}, &a.cfg.Stars),
		a.toggle("◆", "Спутники", "Пролетают по небу", &a.cfg.Satellites),
		a.toggle("↘", "Падающие звёзды", "Изредка, по диагонали", &a.cfg.Shooting),
		a.toggle("○", "Орбита у кнопки", "Кольцо со спутником", &a.cfg.Orbit),
		a.toggle("↔", "Плавные переходы", "Появление страниц", &a.cfg.Smooth),
		{Kind: rkSeg, Icon: "▲", Title: "Кадров в секунду", Sub: "Ниже — меньше нагрузка",
			Opts: []string{"15", "20", "30", "60"},
			Get: func() int {
				for i, f := range fpsOptions {
					if f == a.cfg.FPS {
						return i
					}
				}
				return 2
			},
			Set: func(v int) { a.cfg.FPS = fpsOptions[clampI(v, 0, len(fpsOptions)-1)] }},
	}
}

func (a *App) aboutRows() []Row {
	return []Row{
		{Kind: rkSection, Title: "ПРИЛОЖЕНИЕ"},
		{Kind: rkInfo, Icon: "●", Title: "Версия", Sub: version},
		{Kind: rkInfo, Icon: "■", Title: "Репозиторий", Sub: "github.com/cyber-videokarta/scrcpy-fork"},
		{Kind: rkInfo, Icon: "■", Title: "Оригинал scrcpy", Sub: "github.com/Genymobile/scrcpy"},
		{Kind: rkInfo, Icon: "■", Title: "Файл настроек", Sub: a.cfgPath},
		{Kind: rkInfo, Icon: "■", Title: "adb.exe", Sub: a.toolPath(true)},
		{Kind: rkInfo, Icon: "■", Title: "scrcpy.exe", Sub: a.toolPath(false)},
	}
}

func (a *App) toolPath(adb bool) string {
	if a.adb == nil {
		return "не найден"
	}
	if adb {
		return a.adb.Exe
	}
	return a.adb.Scrcpy
}
