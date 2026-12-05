package main

import "strings"

// Виды строк списка.
const (
	rkSection = iota // заголовок раздела
	rkToggle         // переключатель
	rkSeg            // выбор из нескольких вариантов в ряд
	rkSwatch         // выбор цвета
	rkCycle          // значение с выпадающим списком (листается по кругу)
	rkButton         // кнопка
	rkNav            // переход на другую страницу
	rkInfo           // информационная строка
	rkInput          // поле ввода текста
	rkSlider // ползунок 0..100 (рисуется только в окне WPF)
	rkPattern // рисование графического ключа мышью (только окно WPF)
)

// Row - строка списка настроек.
type Row struct {
	Kind       int
	Icon       string
	Title, Sub string
	Opts       []string
	BtnText    string
	Value      *string
	Mask       bool
	Hint       string
	MaxLen     int
	Tone       int // цвет подписи: 1 хорошо, 2 внимание, 3 плохо
	Key        string // имя строки для окна WPF (например, "pcVolume")
	Get        func() int
	Set        func(int)
	Act        func()
}

func (r *Row) focusable() bool { return r.Kind != rkSection && r.Kind != rkInfo }

func rowH(r *Row) int {
	if r.Kind == rkSection {
		return 2
	}
	return 4
}

// Hit - область, реагирующая на щелчок мыши.
type Hit struct {
	X, Y, W, H int
	Row, Opt   int
	Act        string
}

func (a *App) addHit(h Hit) {
	if a.hitClip {
		if h.Y < a.hy0 {
			h.H -= a.hy0 - h.Y
			h.Y = a.hy0
		}
		if h.Y+h.H > a.hy1 {
			h.H = a.hy1 - h.Y
		}
		if h.H <= 0 {
			return
		}
	}
	a.hits = append(a.hits, h)
}

func ctrlWidth(r *Row) int {
	switch r.Kind {
	case rkToggle:
		return 8
	case rkSeg:
		w := 0
		for _, o := range r.Opts {
			w += runeLen(o) + 2
		}
		return w
	case rkSwatch:
		return len(r.Opts) * 4
	case rkCycle:
		return runeLen(r.Opts[clampI(r.Get(), 0, len(r.Opts)-1)]) + 2
	case rkButton:
		return runeLen(r.BtnText) + 2
	case rkNav:
		return 1
	}
	return 0
}

func (a *App) drawCtrl(x, y int, r *Row, idx int) {
	s := a.scr
	acc := a.accent()
	switch r.Kind {
	case rkToggle:
		on := r.Get() == 1
		track := colTrackOff
		if on {
			track = acc
		}
		s.FillBg(x, y, 8, 1, track)
		kx := x
		if on {
			kx = x + 5
		}
		s.FillBg(kx, y, 3, 1, colKnob)
		a.addHit(Hit{X: x, Y: y, W: 8, H: 1, Row: idx, Opt: -1})
	case rkSeg:
		cur := r.Get()
		cx := x
		for i, o := range r.Opts {
			ow := runeLen(o) + 2
			bg, fg, bold := colSegBg, colDim, false
			if i == cur {
				bg, fg, bold = acc, colDark, true
			}
			s.FillBg(cx, y, ow, 1, bg)
			s.Text(cx+1, y, o, fg, bold)
			a.addHit(Hit{X: cx, Y: y, W: ow, H: 1, Row: idx, Opt: i})
			cx += ow
		}
	case rkSwatch:
		cur := r.Get()
		for i := range r.Opts {
			sx := x + i*4
			col := accents[clampI(i, 0, len(accents)-1)].C
			s.FillBg(sx+1, y, 2, 1, col)
			if i == cur {
				s.Text(sx, y, "[", colText, true)
				s.Text(sx+3, y, "]", colText, true)
			}
			a.addHit(Hit{X: sx, Y: y, W: 4, H: 1, Row: idx, Opt: i})
		}
	case rkCycle:
		val := r.Opts[clampI(r.Get(), 0, len(r.Opts)-1)]
		s.Text(x, y, val+" ▾", acc, true)
		a.addHit(Hit{X: x, Y: y, W: runeLen(val) + 2, H: 1, Row: idx, Opt: -1})
	case rkButton:
		w := runeLen(r.BtnText) + 2
		s.FillBg(x, y, w, 1, acc)
		s.Text(x+1, y, r.BtnText, colDark, true)
		a.addHit(Hit{X: x, Y: y, W: w, H: 1, Row: idx, Opt: -1})
	case rkNav:
		s.Text(x, y, "›", colDim, true)
		a.addHit(Hit{X: x, Y: y, W: 1, H: 1, Row: idx, Opt: -1})
	}
}

func (a *App) drawCard(x, y, w int, r *Row, idx int, focused bool) {
	s := a.scr
	acc := a.accent()
	s.Tint(x, y, w, 4, colCard, 0.82)
	bc := colBorder
	if focused {
		bc = acc
	}
	s.Box(x, y, w, 4, bc)
	a.addHit(Hit{X: x, Y: y, W: w, H: 4, Row: idx, Opt: -2})
	s.FillBg(x+2, y+1, 5, 2, mix(colCard, acc, 0.22))
	s.Text(x+4, y+1, r.Icon, acc, true)
	cw := ctrlWidth(r)
	cx0 := x + w - 2 - cw
	a.drawCtrl(cx0, y+1, r, idx)
	titleW := cx0 - (x + 9) - 1
	if cw == 0 {
		titleW = x + w - 2 - (x + 9)
	}
	s.Text(x+9, y+1, fitText(r.Title, titleW), colText, true)
	sub, subCol := r.Sub, colDim
	switch r.Tone {
	case 1:
		subCol = colGreen
	case 2:
		subCol = colWarn
	case 3:
		subCol = colBad
	}
	if r.Kind == rkInput && r.Value != nil {
		v := *r.Value
		if r.Mask {
			v = strings.Repeat("•", runeLen(v))
		}
		if v != "" {
			subCol = colText
		} else if !focused {
			v = r.Hint
		}
		if focused && int(a.t*2)%2 == 0 {
			v += "▏"
		}
		sub = v
	}
	s.Text(x+9, y+2, fitText(sub, w-11), subCol, false)
}

// drawList рисует прокручиваемый список строк в области (x, y, w, h).
func (a *App) drawList(rows []Row, x, y, w, h int) {
	s := a.scr
	if h < 1 {
		return
	}
	tops := make([]int, len(rows))
	total := 0
	for i := range rows {
		tops[i] = total
		total += rowH(&rows[i])
	}
	a.maxScroll = maxInt(0, total-h)
	if a.ensure && a.focus >= 0 && a.focus < len(rows) {
		t := tops[a.focus]
		if a.focus > 0 && rows[a.focus-1].Kind == rkSection {
			t -= rowH(&rows[a.focus-1])
		}
		b := tops[a.focus] + rowH(&rows[a.focus])
		if t < a.scroll {
			a.scroll = t
		}
		if b > a.scroll+h {
			a.scroll = b - h
		}
	}
	a.ensure = false
	a.scroll = clampI(a.scroll, 0, a.maxScroll)

	a.hitClip, a.hy0, a.hy1 = true, y, y+h
	s.SetClip(0, y, s.W, y+h)
	for i := range rows {
		r := &rows[i]
		ry := y + tops[i] - a.scroll
		if ry+rowH(r) <= y || ry >= y+h {
			continue
		}
		if r.Kind == rkSection {
			s.Text(x+1, ry, r.Title, colDim, true)
			continue
		}
		a.drawCard(x, ry, w, r, i, i == a.focus)
	}
	s.ResetClip()
	a.hitClip = false

	if a.maxScroll > 0 {
		thumb := h * h / total
		if thumb < 1 {
			thumb = 1
		}
		pos := 0
		if h-thumb > 0 {
			pos = a.scroll * (h - thumb) / a.maxScroll
		}
		for i := 0; i < h; i++ {
			ch, col := '│', colBorder
			if i >= pos && i < pos+thumb {
				ch, col = '┃', a.accent()
			}
			s.Set(x+w, y+i, ch, col)
		}
	}
}
