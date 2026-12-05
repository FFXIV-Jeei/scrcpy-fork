package main

import (
	"context"
	"math"
	"os"
	"sync"
	"time"
)

type Page int

const (
	pageHome Page = iota
	pageSettings
	pageDiag
	pageWizard
	pagePrompt
)

var qualityNames = []string{"Эконом", "Баланс", "Качество"}

// App - состояние программы. Менять его можно только из главного потока (Run).
type App struct {
	con     *Console
	scr     *Screen
	fx      *FX
	cfg     Settings // оформление и поведение (ui.json)
	cfgPath string
	conf    Config // данные телефона (config.json)
	adb     *ADB

	page  Page
	tab   int
	focus int // -1: главный элемент страницы (кнопка питания или вкладки)

	scroll, maxScroll int
	ensure            bool

	hits         []Hit
	hitClip      bool
	hy0, hy1     int
	t, dt, pageT float64

	powerOn    bool
	sess       *Session
	toast      string
	toastUntil float64
	quit       bool

	wiz    wizardState
	prompt *Prompt

	jobs      chan func()
	jobID     int
	jobCancel context.CancelFunc
	busy      bool
	statusMu  sync.Mutex
	status    string
	progDone  int32
	progTotal int32

	helpMu sync.Mutex
	help   string

	path   *Path
	pathMu sync.Mutex

	fails        int
	reconnecting bool
	reconnectAt  float64

	updCancel func() // что сделать, если проверку обновлений прервали по Esc

	// ЭТАП 6: режим движка (окно WPF показывает состояние и шлёт команды)
	ipc     *ipcServer
	showSeq int    // растёт, когда окну нужно показаться (второй запуск, значок в трее)
	closing bool   // движок завершается: окно должно закрыться
	onShow  func() // как показать окно (если окно закрыто, запускается заново)

	// ЭТАП B: громкость телефона и адрес текущей сессии
	sessTarget string // адрес телефона у работающего scrcpy (при туннеле он другой)
	volPct     int
	volMin     int
	volMax     int
	volWant    int32 // -1: нет ожидающего значения (только через sync/atomic)
	volRun     bool
}

// newAppCore создаёт состояние программы без консоли (общая часть консольного режима и движка).
func newAppCore() *App {
	a := &App{fx: &FX{}, cfgPath: settingsPath(), focus: -1, jobs: make(chan func(), 64), volWant: -1, volPct: 50}
	a.cfg = loadSettings(a.cfgPath)
	a.conf = loadConfig()
	a.adb = findTools()
	a.applyRounding()
	return a
}

// startup: при запуске проверяются обновления scrcpy и форка; на первом запуске после них
// открывается поиск телефона.
func (a *App) startup() {
	first := a.conf.DeviceIp == ""
	a.startUpdates(false, func() {
		if first {
			a.openWizard()
		}
	})
}

func NewApp(con *Console) *App {
	w, h := con.Size()
	a := newAppCore()
	a.con = con
	a.scr = NewScreen(w, h)
	a.startup()
	return a
}

func (a *App) accent() RGB { return accents[clampI(a.cfg.Accent, 0, len(accents)-1)].C }
func (a *App) save()       { saveSettings(a.cfgPath, a.cfg) }

func (a *App) sayFor(msg string, secs float64) {
	a.toast = msg
	a.toastUntil = a.t + secs
}
func (a *App) say(msg string) { a.sayFor(msg, 3) }

func (a *App) deviceLabel() string {
	if a.conf.DeviceName != "" {
		return a.conf.DeviceName
	}
	if a.conf.DeviceIp != "" {
		return a.conf.DeviceIp
	}
	return "Телефон не выбран"
}

func (a *App) goPage(p Page, tab int) {
	a.page, a.tab = p, tab
	a.focus, a.scroll = -1, 0
	a.ensure = false
	a.pageT = 0
}

func (a *App) back() {
	switch a.page {
	case pageHome:
		a.quit = true
	case pagePrompt:
		if a.prompt != nil && a.prompt.Back != nil {
			a.prompt.Back()
		} else {
			a.goPage(pageHome, 0)
		}
	default:
		a.goPage(pageHome, 0)
	}
}

func (a *App) togglePower() {
	if a.reconnecting {
		a.stopOrCancel()
		return
	}
	if a.sess != nil {
		a.stopSession()
		return
	}
	a.startSession(true)
}

func (a *App) doAction(act string) {
	switch act {
	case "close":
		a.quit = true
	case "back":
		a.back()
	case "settings":
		a.goPage(pageSettings, 0)
	case "power":
		a.focus = -1
		a.togglePower()
	case "tab0", "tab1", "tab2":
		a.tab = int(act[3] - '0')
		a.scroll, a.focus = 0, -1
	}
}

// ---------------------------------------------------------------- ввод

func (a *App) handle(e Event) {
	switch e.Kind {
	case evKey:
		a.handleKey(e)
	case evClick:
		if !a.busy {
			a.click(e.X, e.Y)
		}
	case evWheel:
		a.scroll = clampI(a.scroll-e.Wheel*2, 0, a.maxScroll)
	}
}

// inputKey обрабатывает набор текста, если выбрано поле ввода.
func (a *App) inputKey(e Event) bool {
	rows := a.rows()
	if a.focus < 0 || a.focus >= len(rows) || rows[a.focus].Kind != rkInput || rows[a.focus].Value == nil {
		return false
	}
	r := &rows[a.focus]
	switch {
	case e.VK == vkBack:
		rs := []rune(*r.Value)
		if len(rs) > 0 {
			*r.Value = string(rs[:len(rs)-1])
		}
		return true
	case e.Ch >= 32 && e.Ch != 127 && !e.Ctrl:
		if r.MaxLen <= 0 || runeLen(*r.Value) < r.MaxLen {
			*r.Value += string(e.Ch)
		}
		return true
	}
	return false
}

func (a *App) handleKey(e Event) {
	if e.Ctrl && e.VK == 'C' {
		a.quit = true
		return
	}
	if a.busy {
		if e.VK == vkEscape {
			h := a.updCancel
			a.updCancel = nil
			a.cancelJob()
			if h != nil {
				h()
			}
		}
		return
	}
	if a.inputKey(e) {
		return
	}
	switch e.VK {
	case vkEscape:
		a.back()
	case vkUp:
		a.move(-1)
	case vkDown:
		a.move(1)
	case vkLeft:
		a.horiz(-1)
	case vkRight:
		a.horiz(1)
	case vkReturn, vkSpace:
		a.enter()
	case 'Q':
		if a.page == pageHome {
			a.cfg.Quality = (a.cfg.Quality + 1) % len(qualityNames)
			a.save()
			a.qualityChanged()
		}
	case 'S':
		if a.page == pageHome {
			if a.sess != nil || a.reconnecting {
				a.say("scrcpy уже запущен · X — остановить")
			} else {
				a.startSession(false)
			}
		}
	case 'T':
		if a.page == pageHome {
			a.goPage(pageSettings, 0)
		}
	case 'D':
		if a.page == pageHome {
			a.goPage(pageDiag, 0)
		}
	case 'X':
		if a.page == pageHome {
			a.stopOrCancel()
		}
	case 'U':
		if a.page == pageHome {
			if a.sess != nil || a.reconnecting {
				a.unlockNow()
			} else {
				a.startSession(true)
			}
		}
	case 'O':
		if a.page == pageHome {
			a.unlockNow()
		}
	case 'N':
		if a.page == pageHome {
			a.searchViaRouter()
		}
	case 'H':
		if a.page == pageHome {
			a.backToMain()
		}
	case 'R':
		if a.page == pageHome {
			a.reconnect()
		}
	case 'P':
		if a.page == pageHome {
			a.openPinPrompt(false)
		}
	}
}

func (a *App) move(dir int) {
	rows := a.rows()
	i := a.focus
	for {
		i += dir
		if i < -1 || i >= len(rows) {
			return
		}
		if i == -1 || rows[i].focusable() {
			break
		}
	}
	a.focus = i
	a.ensure = true
}

func (a *App) horiz(dir int) {
	if a.focus < 0 {
		if a.page == pageSettings {
			a.tab = clampI(a.tab+dir, 0, 2)
			a.scroll = 0
		}
		return
	}
	rows := a.rows()
	if a.focus >= len(rows) {
		return
	}
	r := &rows[a.focus]
	switch r.Kind {
	case rkSeg, rkSwatch:
		r.Set(clampI(r.Get()+dir, 0, len(r.Opts)-1))
		a.save()
	case rkCycle:
		n := len(r.Opts)
		r.Set((r.Get() + dir + n) % n)
		a.save()
	case rkToggle:
		r.Set(b2i(dir > 0))
		a.save()
	}
}

func (a *App) enter() {
	if a.focus < 0 {
		if a.page == pageHome {
			a.togglePower()
		}
		return
	}
	a.activate(a.focus, -1)
}

// activate выполняет действие строки; opt: номер варианта, -1 - листать, -2 - щелчок по карточке.
func (a *App) activate(ri, opt int) {
	rows := a.rows()
	if ri < 0 || ri >= len(rows) {
		return
	}
	r := &rows[ri]
	switch r.Kind {
	case rkToggle:
		r.Set(1 - r.Get())
		a.save()
	case rkSeg, rkSwatch:
		if opt >= 0 {
			r.Set(opt)
		} else if opt == -1 {
			r.Set((r.Get() + 1) % len(r.Opts))
		}
		a.save()
	case rkCycle:
		r.Set((r.Get() + 1) % len(r.Opts))
		a.save()
	case rkSlider:
		if opt >= 0 && r.Set != nil {
			r.Set(clampI(opt, 0, 100))
		}
	case rkButton, rkNav:
		if r.Act != nil {
			r.Act()
		}
	case rkInput:
		if opt == -1 { // Enter: перейти к следующему полю или нажать кнопку после полей
			for j := ri + 1; j < len(rows); j++ {
				if rows[j].focusable() {
					a.focus = j
					a.ensure = true
					if rows[j].Kind == rkButton && rows[j].Act != nil {
						rows[j].Act()
					}
					break
				}
			}
		}
	}
}

func (a *App) click(x, y int) {
	for i := len(a.hits) - 1; i >= 0; i-- {
		h := a.hits[i]
		if x < h.X || x >= h.X+h.W || y < h.Y || y >= h.Y+h.H {
			continue
		}
		if h.Act != "" {
			a.doAction(h.Act)
			return
		}
		a.focus = h.Row
		a.activate(h.Row, h.Opt)
		return
	}
}

// ---------------------------------------------------------------- главный цикл

func (a *App) Run() {
	events := a.con.Events()
	last := time.Now()
	for !a.quit {
		fps := a.cfg.FPS
		if fps < 5 {
			fps = 30
		}
		timer := time.NewTimer(time.Second / time.Duration(fps))
		select {
		case e, ok := <-events:
			if !ok {
				a.quit = true
			} else {
				a.handle(e)
			}
		case fn := <-a.jobs:
			fn()
		case <-timer.C:
		}
		timer.Stop()
		if w, h := a.con.Size(); w != a.scr.W || h != a.scr.H {
			a.scr.Resize(w, h)
		}
		now := time.Now()
		dt := now.Sub(last).Seconds()
		last = now
		if dt > 0.25 {
			dt = 0.25
		}
		a.t += dt
		a.dt = dt
		if a.cfg.Smooth && a.pageT < 1 {
			a.pageT += dt / 0.28
		} else {
			a.pageT = 1
		}
		a.tickReconnect()
		a.draw()
		a.scr.Present(os.Stdout)
	}
	a.shutdown()
}

// ---------------------------------------------------------------- рисование

func (a *App) draw() {
	s := a.scr
	a.fx.Ensure(s.W, s.H, &a.cfg)
	a.fx.Draw(s, a.t, a.dt, &a.cfg)
	a.hits = a.hits[:0]
	a.hitClip = false
	a.maxScroll = 0
	if s.W < 58 || s.H < 22 {
		a.drawTooSmall()
		return
	}
	colW := s.W - 2
	if colW > 64 {
		colW = 64
	}
	colX := (s.W - colW) / 2
	if a.busy {
		a.drawBusy(colX, colW)
	} else {
		switch a.page {
		case pageSettings:
			a.drawSettings(colX, colW)
		case pageDiag:
			a.drawDiag(colX, colW)
		case pageWizard:
			a.drawWizard(colX, colW)
		case pagePrompt:
			a.drawPrompt(colX, colW)
		default:
			a.drawHome(colX, colW)
		}
	}
	a.drawHint()
	if a.cfg.Smooth && a.pageT < 1 {
		a.applyFade(a.pageT)
	}
}

func (a *App) applyFade(t float64) {
	e := t * t * (3 - 2*t)
	for i := range a.scr.back {
		c := &a.scr.back[i]
		c.Bg = mix(a.fx.bg[i], c.Bg, e)
		c.Fg = mix(c.Bg, c.Fg, e)
	}
}

func (a *App) drawTooSmall() {
	s := a.scr
	lines := []string{"Окно слишком маленькое", "Растяните его хотя бы до 60 x 30"}
	y := s.H/2 - 1
	for i, l := range lines {
		col := colDim
		if i == 0 {
			col = colText
		}
		s.Text((s.W-runeLen(l))/2, y+i, l, col, i == 0)
	}
}

func (a *App) drawHint() {
	s := a.scr
	msg := ""
	col := colDim
	switch {
	case a.t < a.toastUntil:
		msg, col = a.toast, a.accent()
	case a.busy:
		msg = "Esc — отмена"
	case a.page == pageHome:
		msg = "U пуск+разблок. · S пуск · O разблок. · Q качество · X стоп · T настр."
	case a.page == pagePrompt:
		msg = "Enter — далее · Esc — назад"
	default:
		msg = "↑↓ выбор · ←→ изменить · Enter · Esc назад"
	}
	msg = fitText(msg, s.W-2)
	s.Text((s.W-runeLen(msg))/2, s.H-1, msg, col, false)
}

func (a *App) drawHeader(colX, colW int, back bool) {
	s := a.scr
	acc := a.accent()
	x := colX
	if back {
		s.Text(x, 1, "←", colText, true)
		a.addHit(Hit{X: x - 1, Y: 1, W: 4, H: 1, Row: -1, Act: "back"})
		x += 3
	} else {
		s.Text(x, 1, "●", acc, true)
		x += 2
	}
	s.Text(x, 1, "S C R C P Y", colDim, true)
	closeX := colX + colW - 1
	s.Text(closeX, 1, "×", colDim, true)
	a.addHit(Hit{X: closeX - 1, Y: 1, W: 3, H: 1, Row: -1, Act: "close"})
	if !back {
		s.Text(closeX-4, 1, "≡", colDim, true)
		a.addHit(Hit{X: closeX - 5, Y: 1, W: 3, H: 1, Row: -1, Act: "settings"})
	}
}

func (a *App) drawChips(cx, y int) {
	phoneDot := colDim
	if a.powerOn {
		phoneDot = colGreen
	}
	tunnel, tunnelDot := a.tunnelText()
	labels := []string{fitText(a.deviceLabel(), 14), "Туннель: " + tunnel, "Профиль: " + qualityNames[a.cfg.Quality]}
	dots := []RGB{phoneDot, tunnelDot, a.accent()}
	total := len(labels) - 1
	for _, l := range labels {
		total += runeLen(l) + 4
	}
	x := cx - total/2
	for i, l := range labels {
		w := runeLen(l) + 4
		a.scr.FillBg(x, y, w, 1, colChip)
		a.scr.Text(x+1, y, "●", dots[i], false)
		a.scr.Text(x+3, y, l, colText, false)
		x += w + 1
	}
}

func (a *App) drawHome(colX, colW int) {
	s := a.scr
	a.drawHeader(colX, colW, false)
	rows := a.homeRows()

	br := s.H - 2 - 4 - 1 - len(rows)*4
	br = clampI(br, 8, 14)
	statusY := 2 + br
	cardsY := statusY + 4
	R := br - 4
	cx := s.W / 2
	cy := 4 + br // центр кнопки в "полурядах"

	a.drawPower(cx, cy, R)
	a.addHit(Hit{X: cx - R - 2, Y: (cy - R) >> 1, W: 2*R + 5, H: ((cy + R) >> 1) - ((cy-R)>>1) + 1, Row: -1, Act: "power"})

	title, sub := "Выключено", "Нажмите, чтобы подключить"
	if a.powerOn {
		title, sub = "Подключено", "Нажмите, чтобы отключить"
	}
	if a.reconnecting {
		title, sub = "Переподключение…", "Нажмите или X, чтобы отменить"
	}
	tcol := colText
	if a.focus == -1 {
		tcol = a.accent()
	}
	s.Text(cx-runeLen(title)/2, statusY, title, tcol, true)
	s.Text(cx-runeLen(sub)/2, statusY+1, sub, colDim, false)
	if a.sess != nil {
		if txt, col := a.liveStrip(); txt != "" {
			txt = fitText(txt, colW)
			s.Text(cx-runeLen(txt)/2, statusY+2, txt, col, false)
		}
	}
	a.drawChips(cx, statusY+3)

	a.drawList(rows, colX, cardsY, colW, s.H-1-cardsY)
}

func (a *App) drawTitle(colX int, text string) {
	a.scr.Text(colX, 3, text, colText, true)
}

func (a *App) drawTabs(colX, colW, y int) {
	s := a.scr
	acc := a.accent()
	names := []string{"Основные", "Оформление", "О приложении"}
	s.FillBg(colX, y, colW, 1, colSegBg)
	tw := colW / 3
	for i, n := range names {
		x0 := colX + i*tw
		w := tw
		if i == 2 {
			w = colW - 2*tw
		}
		label, fg, bold := n, colDim, false
		if i == a.tab {
			s.FillBg(x0, y, w, 1, acc)
			fg, bold = colDark, true
			if a.focus == -1 {
				label = "‹ " + n + " ›"
			}
		}
		s.Text(x0+(w-runeLen(label))/2, y, label, fg, bold)
		a.addHit(Hit{X: x0, Y: y, W: w, H: 1, Row: -1, Act: "tab" + string(rune('0'+i))})
	}
}

func (a *App) drawSettings(colX, colW int) {
	s := a.scr
	a.drawHeader(colX, colW, true)
	a.drawTitle(colX, "Настройки")
	a.drawTabs(colX, colW, 5)
	y0 := 7
	a.drawList(a.rows(), colX, y0, colW, s.H-1-y0)
}

func (a *App) drawDiag(colX, colW int) {
	s := a.scr
	a.drawHeader(colX, colW, true)
	a.drawTitle(colX, "Диагностика")
	y0 := 5
	a.drawList(a.rows(), colX, y0, colW, s.H-1-y0)
}

func (a *App) drawWizard(colX, colW int) {
	s := a.scr
	a.drawHeader(colX, colW, true)
	a.drawTitle(colX, "Поиск телефона")
	info := fitText(a.wiz.info, colW)
	s.Text(colX, 4, info, colDim, false)
	y0 := 6
	a.drawList(a.rows(), colX, y0, colW, s.H-1-y0)
}

func (a *App) drawPrompt(colX, colW int) {
	s := a.scr
	a.drawHeader(colX, colW, true)
	if a.prompt == nil {
		return
	}
	a.drawTitle(colX, a.prompt.Title)
	y := 5
	for _, l := range a.prompt.Lines {
		for _, w := range wrapText(l, colW) {
			s.Text(colX, y, w, colDim, false)
			y++
		}
	}
	y++
	a.drawList(a.rows(), colX, y, colW, s.H-1-y)
}

// drawPower рисует большую круглую кнопку из "пикселей" (полублоков).
func (a *App) drawPower(cx, cy, R int) {
	s := a.scr
	acc := a.accent()
	on := a.powerOn
	ringCol := RGB{150, 160, 182}
	ringW := 1.8
	if on {
		ringCol, ringW = acc, 2.4
	}
	discCol := RGB{14, 22, 44}
	if on {
		discCol = mix(discCol, acc, 0.22)
	}
	fr := float64(R)
	orbR := fr + 2.2
	ang := a.t * 0.9
	ox := float64(cx) + orbR*math.Cos(ang)
	oy := float64(cy) + orbR*math.Sin(ang)
	ext := R + 6

	for py := cy - ext; py <= cy+ext; py++ {
		for px := cx - ext; px <= cx+ext; px++ {
			dx := float64(px - cx)
			dy := float64(py - cy)
			d := math.Hypot(dx, dy)
			if d < fr {
				s.Pixel(px, py, discCol, clampF(fr-d, 0, 1)*0.62)
			}
			if ra := clampF(ringW/2+0.5-math.Abs(d-fr), 0, 1); ra > 0 {
				s.Pixel(px, py, ringCol, ra*0.95)
			}
			if on && d > fr {
				if g := 0.42 * math.Exp(-(d-fr)/2.6); g > 0.02 {
					s.Pixel(px, py, acc, g)
				}
			}
			if a.cfg.Orbit {
				if oa := clampF(1.0-math.Abs(d-orbR), 0, 1) * 0.16; oa > 0 {
					s.Pixel(px, py, RGB{160, 190, 255}, oa)
				}
				dd := math.Hypot(float64(px)-ox, float64(py)-oy)
				if da := clampF(1.8-dd, 0, 1); da > 0 {
					s.Pixel(px, py, RGB{230, 240, 255}, da)
				}
			}
		}
	}

	// значок питания: дуга с разрывом сверху и вертикальная черта
	r2 := math.Max(2.2, fr*0.38)
	iconCol := RGB{165, 175, 196}
	if on {
		iconCol = RGB{235, 245, 255}
	}
	span := int(r2) + 2
	for py := cy - span; py <= cy+span; py++ {
		for px := cx - span; px <= cx+span; px++ {
			dx := float64(px - cx)
			dy := float64(py - cy)
			d := math.Hypot(dx, dy)
			th := math.Atan2(dx, -dy)
			al := 0.0
			if math.Abs(th) > 0.62 {
				al = clampF(0.9+0.5-math.Abs(d-r2), 0, 1)
			}
			if math.Abs(dx) < 1.4 && dy < -r2*0.15 && dy > -r2*1.2 {
				al = math.Max(al, clampF(1.4-math.Abs(dx), 0, 1))
			}
			if al > 0 {
				s.Pixel(px, py, iconCol, al)
			}
		}
	}
}
