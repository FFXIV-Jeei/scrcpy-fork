package main

import (
	"io"
	"strconv"
	"unicode/utf8"
)

// RGB - цвет в 24 бита.
type RGB struct{ R, G, B uint8 }

func rgb(r, g, b int) RGB {
	return RGB{uint8(clampI(r, 0, 255)), uint8(clampI(g, 0, 255)), uint8(clampI(b, 0, 255))}
}

func clampI(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// mix - смешивает два цвета: t=0 даёт a, t=1 даёт b.
func mix(a, b RGB, t float64) RGB {
	t = clampF(t, 0, 1)
	f := func(x, y uint8) uint8 {
		return uint8(float64(x) + (float64(y)-float64(x))*t + 0.5)
	}
	return RGB{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B)}
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// fitText обрезает строку до n символов, добавляя многоточие.
func fitText(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// Cell - одна ячейка консоли.
type Cell struct {
	Ch     rune
	Fg, Bg RGB
	Bold   bool
}

// Screen - двойная буфферизация: рисуем в back, на экран уходит только разница.
type Screen struct {
	W, H                   int
	back, front            []Cell
	cx0, cy0, cx1, cy1     int
	full                   bool
}

func NewScreen(w, h int) *Screen {
	s := &Screen{}
	s.Resize(w, h)
	return s
}

func (s *Screen) Resize(w, h int) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	s.W, s.H = w, h
	s.back = make([]Cell, w*h)
	s.front = make([]Cell, w*h)
	s.full = true
	s.ResetClip()
}

func (s *Screen) ResetClip() { s.cx0, s.cy0, s.cx1, s.cy1 = 0, 0, s.W, s.H }

func (s *Screen) SetClip(x0, y0, x1, y1 int) {
	s.cx0 = clampI(x0, 0, s.W)
	s.cy0 = clampI(y0, 0, s.H)
	s.cx1 = clampI(x1, 0, s.W)
	s.cy1 = clampI(y1, 0, s.H)
}

func (s *Screen) at(x, y int) *Cell {
	if x < s.cx0 || x >= s.cx1 || y < s.cy0 || y >= s.cy1 {
		return nil
	}
	return &s.back[y*s.W+x]
}

// Set ставит символ и цвет текста, фон ячейки не трогает.
func (s *Screen) Set(x, y int, ch rune, fg RGB) {
	if c := s.at(x, y); c != nil {
		c.Ch = ch
		c.Fg = fg
	}
}

// Text пишет строку, фон ячеек остаётся прежним.
func (s *Screen) Text(x, y int, str string, fg RGB, bold bool) {
	i := 0
	for _, r := range str {
		if c := s.at(x+i, y); c != nil {
			c.Ch = r
			c.Fg = fg
			c.Bold = bold
		}
		i++
	}
}

// FillBg заливает прямоугольник цветом фона и стирает символы.
func (s *Screen) FillBg(x, y, w, h int, col RGB) {
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			if c := s.at(x+i, y+j); c != nil {
				c.Ch = ' '
				c.Bg = col
				c.Bold = false
			}
		}
	}
}

// Tint подмешивает цвет к фону (стеклянная карточка) и стирает символы.
func (s *Screen) Tint(x, y, w, h int, col RGB, a float64) {
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			if c := s.at(x+i, y+j); c != nil {
				c.Ch = ' '
				c.Bg = mix(c.Bg, col, a)
				c.Bold = false
			}
		}
	}
}

// Box рисует рамку со скруглёнными углами.
func (s *Screen) Box(x, y, w, h int, fg RGB) {
	for i := 1; i < w-1; i++ {
		s.Set(x+i, y, '─', fg)
		s.Set(x+i, y+h-1, '─', fg)
	}
	for j := 1; j < h-1; j++ {
		s.Set(x, y+j, '│', fg)
		s.Set(x+w-1, y+j, '│', fg)
	}
	s.Set(x, y, '╭', fg)
	s.Set(x+w-1, y, '╮', fg)
	s.Set(x, y+h-1, '╰', fg)
	s.Set(x+w-1, y+h-1, '╯', fg)
}

// Pixel рисует "пиксель" с прозрачностью: ячейка делится по вертикали на два (символ ▀).
// x - колонка, py - полуряд (две вертикальные точки на одну строку).
func (s *Screen) Pixel(x, py int, c RGB, a float64) {
	if a <= 0 {
		return
	}
	cell := s.at(x, py>>1)
	if cell == nil {
		return
	}
	var top, bot RGB
	if cell.Ch == '▀' {
		top, bot = cell.Fg, cell.Bg
	} else {
		top, bot = cell.Bg, cell.Bg
	}
	if py&1 == 0 {
		top = mix(top, c, a)
	} else {
		bot = mix(bot, c, a)
	}
	cell.Ch = '▀'
	cell.Fg = top
	cell.Bg = bot
	cell.Bold = false
}

func appendColor(b []byte, code int, c RGB) []byte {
	b = append(b, "\x1b["...)
	b = strconv.AppendInt(b, int64(code), 10)
	b = append(b, ";2;"...)
	b = strconv.AppendInt(b, int64(c.R), 10)
	b = append(b, ';')
	b = strconv.AppendInt(b, int64(c.G), 10)
	b = append(b, ';')
	b = strconv.AppendInt(b, int64(c.B), 10)
	b = append(b, 'm')
	return b
}

// Present выводит на экран только изменившиеся ячейки.
func (s *Screen) Present(w io.Writer) error {
	buf := make([]byte, 0, 1<<15)
	if s.full {
		buf = append(buf, "\x1b[0m\x1b[2J"...)
	}
	var curFg, curBg RGB
	haveCol := false
	bold := false
	cx, cy := -1, -1
	for y := 0; y < s.H; y++ {
		for x := 0; x < s.W; x++ {
			i := y*s.W + x
			c := s.back[i]
			if !s.full && c == s.front[i] {
				continue
			}
			s.front[i] = c
			if cx != x || cy != y {
				buf = append(buf, "\x1b["...)
				buf = strconv.AppendInt(buf, int64(y+1), 10)
				buf = append(buf, ';')
				buf = strconv.AppendInt(buf, int64(x+1), 10)
				buf = append(buf, 'H')
			}
			if c.Bold != bold {
				if c.Bold {
					buf = append(buf, "\x1b[1m"...)
				} else {
					buf = append(buf, "\x1b[22m"...)
				}
				bold = c.Bold
			}
			if !haveCol || c.Fg != curFg {
				buf = appendColor(buf, 38, c.Fg)
				curFg = c.Fg
			}
			if !haveCol || c.Bg != curBg {
				buf = appendColor(buf, 48, c.Bg)
				curBg = c.Bg
			}
			haveCol = true
			ch := c.Ch
			if ch == 0 {
				ch = ' '
			}
			buf = utf8.AppendRune(buf, ch)
			cx, cy = x+1, y
		}
	}
	s.full = false
	if len(buf) == 0 {
		return nil
	}
	_, err := w.Write(buf)
	return err
}
