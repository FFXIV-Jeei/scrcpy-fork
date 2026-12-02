package main

import (
	"math"
	"math/rand"
)

type fxKey struct {
	w, h, bg, neb, stars, accent int
	space                        bool
}

type star struct {
	x, y         int
	ph, sp, base float64
	kind         int
}

type satellite struct{ x, y, vx, vy float64 }

// FX - космический фон: туманности, звёзды, спутники, падающие звёзды.
type FX struct {
	key   fxKey
	bg    []RGB
	stars []star
	sats  []satellite
	rng   *rand.Rand

	sx, sy, svx, svy, slife float64
	nextShoot               float64
}

var starCols = []RGB{{190, 205, 235}, {160, 180, 225}, {255, 240, 215}}
var starGlyph = []rune{'·', '·', '+'}

// Ensure пересобирает фон, если изменились размер окна или настройки.
func (f *FX) Ensure(w, h int, cfg *Settings) {
	k := fxKey{w, h, cfg.Background, cfg.Nebula, cfg.Stars, cfg.Accent, cfg.Space}
	if f.rng != nil && k == f.key {
		return
	}
	f.key = k
	f.rng = rand.New(rand.NewSource(7))
	th := backgrounds[clampI(cfg.Background, 0, len(backgrounds)-1)]
	acc := accents[clampI(cfg.Accent, 0, len(accents)-1)].C

	type blob struct {
		x, y, rx, ry float64
		c            RGB
	}
	blobs := []blob{
		{0.18, 0.30, 0.45, 0.35, acc},
		{0.85, 0.70, 0.50, 0.40, RGB{110, 70, 200}},
		{0.62, 0.12, 0.35, 0.25, RGB{30, 140, 170}},
	}
	alpha := []float64{0, 0.16, 0.34}[clampI(cfg.Nebula, 0, 2)]

	f.bg = make([]RGB, w*h)
	for y := 0; y < h; y++ {
		base := mix(th.Top, th.Bottom, float64(y)/float64(maxInt(h-1, 1)))
		for x := 0; x < w; x++ {
			col := base
			if alpha > 0 {
				fx := float64(x) / float64(w)
				fy := float64(y) / float64(h)
				for _, b := range blobs {
					dx := (fx - b.x) / b.rx
					dy := (fy - b.y) / b.ry
					a := alpha * math.Exp(-(dx*dx+dy*dy)*2.2)
					col = mix(col, b.c, a)
				}
			}
			f.bg[y*w+x] = col
		}
	}

	div := []int{90, 48, 26}[clampI(cfg.Stars, 0, 2)]
	n := w * h / div
	f.stars = f.stars[:0]
	for i := 0; i < n; i++ {
		kind := 0
		r := f.rng.Float64()
		if r > 0.93 {
			kind = 2
		} else if r > 0.6 {
			kind = 1
		}
		f.stars = append(f.stars, star{
			x: f.rng.Intn(w), y: f.rng.Intn(h),
			ph: f.rng.Float64() * 6.28, sp: 0.6 + f.rng.Float64()*2.2,
			base: 0.4 + f.rng.Float64()*0.6, kind: kind,
		})
	}

	f.sats = f.sats[:0]
	for i := 0; i < 2; i++ {
		f.sats = append(f.sats, satellite{
			x: f.rng.Float64() * float64(w), y: f.rng.Float64() * float64(h) * 0.7,
			vx: 2.2 + f.rng.Float64()*1.5, vy: 0.5 + f.rng.Float64()*0.4,
		})
	}
	f.slife = 0
	f.nextShoot = 3
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Draw рисует фон в экран и двигает объекты.
func (f *FX) Draw(s *Screen, t, dt float64, cfg *Settings) {
	for i := range f.bg {
		s.back[i] = Cell{Ch: ' ', Fg: f.bg[i], Bg: f.bg[i]}
	}
	if !cfg.Space {
		return
	}
	for _, st := range f.stars {
		c := s.at(st.x, st.y)
		if c == nil {
			continue
		}
		b := st.base * (0.55 + 0.45*math.Sin(t*st.sp+st.ph))
		c.Fg = mix(c.Bg, starCols[st.kind], 0.15+0.8*b)
		c.Ch = starGlyph[st.kind]
	}

	if cfg.Satellites {
		w, h := float64(s.W), float64(s.H)
		for i := range f.sats {
			sa := &f.sats[i]
			sa.x += sa.vx * dt
			sa.y += sa.vy * dt
			if sa.x > w+4 || sa.y > h+2 {
				sa.x = -4
				sa.y = f.rng.Float64() * h * 0.6
			}
			ix, iy := int(math.Round(sa.x)), int(math.Round(sa.y))
			panel := RGB{110, 160, 255}
			body := RGB{220, 230, 245}
			s.Set(ix-1, iy, '═', panel)
			s.Set(ix, iy, '■', body)
			s.Set(ix+1, iy, '═', panel)
		}
	}

	if cfg.Shooting {
		if f.slife > 0 {
			f.sx += f.svx * dt
			f.sy += f.svy * dt
			f.slife -= dt
			fade := clampF(f.slife/1.2, 0, 1)
			for k := 0; k < 10; k++ {
				px := int(math.Round(f.sx - f.svx*float64(k)*0.015))
				py := int(math.Round(f.sy - f.svy*float64(k)*0.015))
				c := s.at(px, py)
				if c == nil {
					continue
				}
				br := (1 - float64(k)/10) * fade
				c.Fg = mix(c.Bg, RGB{235, 245, 255}, br)
				if k == 0 {
					c.Ch = '*'
				} else {
					c.Ch = '╱'
				}
			}
		} else {
			f.nextShoot -= dt
			if f.nextShoot <= 0 {
				w, h := float64(s.W), float64(s.H)
				f.sx = w * (0.4 + 0.6*f.rng.Float64())
				f.sy = f.rng.Float64() * h * 0.3
				f.svx = -(28 + f.rng.Float64()*14)
				f.svy = -f.svx * 0.45
				f.slife = 1.2
				f.nextShoot = 5 + f.rng.Float64()*8
			}
		}
	}
}
