package main

import (
	"context"
	"math"
	"sync/atomic"
)

func (a *App) setStatus(s string) {
	a.statusMu.Lock()
	a.status = s
	a.statusMu.Unlock()
}

func (a *App) getStatus() string {
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	return a.status
}

func (a *App) setProgress(done, total int) {
	atomic.StoreInt32(&a.progDone, int32(done))
	atomic.StoreInt32(&a.progTotal, int32(total))
}

// post ставит действие в очередь главного потока (всё состояние интерфейса меняется только там).
func (a *App) post(fn func()) {
	select {
	case a.jobs <- fn:
	default:
		go func() { a.jobs <- fn }()
	}
}

// startJob запускает фоновую задачу. work выполняется в отдельном потоке и возвращает
// действие, которое будет выполнено в главном потоке по завершении (или nil).
func (a *App) startJob(label string, work func(ctx context.Context, status func(string)) func()) {
	a.cancelJob()
	ctx, cancel := context.WithCancel(context.Background())
	a.jobCancel = cancel
	id := a.jobID
	a.busy = true
	a.setStatus(label)
	a.setProgress(0, 0)
	go func() {
		fin := work(ctx, a.setStatus)
		a.post(func() {
			if a.jobID != id {
				return
			}
			a.busy = false
			a.jobCancel = nil
			cancel()
			if fin != nil {
				fin()
			}
		})
	}()
}

func (a *App) cancelJob() {
	if a.jobCancel != nil {
		a.jobCancel()
		a.jobCancel = nil
	}
	a.jobID++
	a.busy = false
}

func (a *App) drawSpinner(cx, cy, R int) {
	acc := a.accent()
	head := a.t * 4.0
	fr := float64(R)
	for py := cy - R - 3; py <= cy+R+3; py++ {
		for px := cx - R - 3; px <= cx+R+3; px++ {
			dx := float64(px - cx)
			dy := float64(py - cy)
			d := math.Hypot(dx, dy)
			ring := clampF(1.7-math.Abs(d-fr), 0, 1)
			if ring <= 0 {
				continue
			}
			th := math.Atan2(dy, dx)
			diff := math.Mod(head-th, 2*math.Pi)
			if diff < 0 {
				diff += 2 * math.Pi
			}
			br := math.Max(0, 1-diff/3.6)
			a.scr.Pixel(px, py, acc, ring*(0.12+0.88*br*br))
		}
	}
}

// drawBusy - экран ожидания: вращающееся кольцо, статус и (если известно) прогресс.
func (a *App) drawBusy(colX, colW int) {
	s := a.scr
	cx := s.W / 2
	cyRow := s.H/2 - 3
	a.drawSpinner(cx, cyRow*2, 6)
	st := fitText(a.getStatus(), colW)
	s.Text(cx-runeLen(st)/2, cyRow+6, st, colText, true)
	total := int(atomic.LoadInt32(&a.progTotal))
	done := int(atomic.LoadInt32(&a.progDone))
	if total > 0 {
		bw := clampI(colW-8, 10, 40)
		x0 := cx - bw/2
		fill := bw * clampI(done, 0, total) / total
		s.FillBg(x0, cyRow+8, fill, 1, a.accent())
		s.FillBg(x0+fill, cyRow+8, bw-fill, 1, colSegBg)
	}
}
