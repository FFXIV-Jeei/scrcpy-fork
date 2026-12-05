package main

import (
	"context"
	"encoding/binary"
	"math"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ByteProxy - локальный TCP-прокси перед телефоном: считает трафик ADB и раз в ~0,4 с
// измеряет задержку настоящим ADB-рукопожатием (CNXN), а не ICMP-пингом.
type ByteProxy struct {
	down, up int64
	rtt, seq int32
	ln       net.Listener
	host     string
	port     int
	done     chan struct{}
	once     sync.Once
}

// newCnxn собирает пакет ADB CNXN ("host::").
func newCnxn() []byte {
	payload := []byte("host::\x00")
	buf := make([]byte, 24+len(payload))
	var sum uint32
	for _, b := range payload {
		sum += uint32(b)
	}
	binary.LittleEndian.PutUint32(buf[0:], 0x4e584e43)
	binary.LittleEndian.PutUint32(buf[4:], 0x01000000)
	binary.LittleEndian.PutUint32(buf[8:], 4096)
	binary.LittleEndian.PutUint32(buf[12:], uint32(len(payload)))
	binary.LittleEndian.PutUint32(buf[16:], sum)
	binary.LittleEndian.PutUint32(buf[20:], 0x4e584e43^0xffffffff)
	copy(buf[24:], payload)
	return buf
}

// StartByteProxy слушает 127.0.0.1:listenPort (0 - любой свободный) и пересылает на host:port.
func StartByteProxy(listenPort int, host string, port int) (*ByteProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(listenPort))
	if err != nil {
		return nil, err
	}
	p := &ByteProxy{ln: ln, host: host, port: port, done: make(chan struct{})}
	atomic.StoreInt32(&p.rtt, -1)
	go p.acceptLoop()
	go p.probeLoop()
	return p, nil
}

func (p *ByteProxy) Addr() string { return p.ln.Addr().String() }

func (p *ByteProxy) Close() {
	p.once.Do(func() {
		close(p.done)
		p.ln.Close()
	})
}

func (p *ByteProxy) Rtt() int                  { return int(atomic.LoadInt32(&p.rtt)) }
func (p *ByteProxy) Seq() int32                { return atomic.LoadInt32(&p.seq) }
func (p *ByteProxy) Bytes() (down, up int64)   { return atomic.LoadInt64(&p.down), atomic.LoadInt64(&p.up) }
func (p *ByteProxy) upstream() string          { return net.JoinHostPort(p.host, strconv.Itoa(p.port)) }

func (p *ByteProxy) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-p.done:
		return false
	case <-t.C:
		return true
	}
}

func (p *ByteProxy) acceptLoop() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.handle(c)
	}
}

func (p *ByteProxy) handle(c net.Conn) {
	defer c.Close()
	up, err := net.DialTimeout("tcp", p.upstream(), 5*time.Second)
	if err != nil {
		return
	}
	defer up.Close()
	fin := make(chan struct{}, 2)
	go func() { pipe(up, c, &p.up); fin <- struct{}{} }()   // ПК -> телефон
	go func() { pipe(c, up, &p.down); fin <- struct{}{} }() // телефон -> ПК
	<-fin
	<-fin
}

func pipe(dst, src net.Conn, counter *int64) {
	buf := make([]byte, 64*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				break
			}
			atomic.AddInt64(counter, int64(n))
		}
		if err != nil {
			break
		}
	}
	if tc, ok := dst.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
}

func drain(c net.Conn, buf []byte) {
	for {
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Millisecond))
		if n, err := c.Read(buf); err != nil || n == 0 {
			return
		}
	}
}

func (p *ByteProxy) probeLoop() {
	msg := newCnxn()
	buf := make([]byte, 4096)
	for {
		select {
		case <-p.done:
			return
		default:
		}
		p.probeOnce(msg, buf)
		atomic.StoreInt32(&p.rtt, -1)
		atomic.AddInt32(&p.seq, 1)
		if !p.sleep(time.Second) {
			return
		}
	}
}

func (p *ByteProxy) probeOnce(msg, buf []byte) {
	c, err := net.DialTimeout("tcp", p.upstream(), 1500*time.Millisecond)
	if err != nil {
		return
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	if _, err := c.Write(msg); err != nil {
		return
	}
	if _, err := c.Read(buf); err != nil {
		return
	}
	time.Sleep(50 * time.Millisecond)
	drain(c, buf)
	for {
		if !p.sleep(400 * time.Millisecond) {
			return
		}
		_ = c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
		t0 := time.Now()
		if _, err := c.Write(msg); err != nil {
			return
		}
		n, err := c.Read(buf)
		if err != nil || n <= 0 {
			return
		}
		ms := int32(math.Max(1, math.Round(float64(time.Since(t0).Microseconds())/1000)))
		atomic.StoreInt32(&p.rtt, ms)
		atomic.AddInt32(&p.seq, 1)
		time.Sleep(30 * time.Millisecond)
		drain(c, buf)
	}
}

// ---------------------------------------------------------------- метрики

// Metrics - показатели связи для живой панели.
type Metrics struct {
	mu       sync.Mutex
	samples  []int // мс, -1 = потеря
	ping     int
	havePing bool
	loss     int
	jitter   int
	down, up float64
	haveRate bool
	mode     string
}

type MetricsSnap struct {
	Ping     int
	HavePing bool
	Loss     int
	Jitter   int
	Down, Up float64
	HaveRate bool
	Mode     string
	Samples  []int
}

func NewMetrics(mode string) *Metrics { return &Metrics{mode: mode} }

func (m *Metrics) addSample(ms int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.samples = append(m.samples, ms)
	if len(m.samples) > 30 {
		m.samples = m.samples[len(m.samples)-30:]
	}
	m.ping, m.havePing = ms, true
	lost, sum, cnt, prev := 0, 0, 0, -1
	for _, s := range m.samples {
		if s < 0 {
			lost++
			prev = -1
			continue
		}
		if prev >= 0 {
			d := s - prev
			if d < 0 {
				d = -d
			}
			sum += d
			cnt++
		}
		prev = s
	}
	m.loss = int(math.Round(100 * float64(lost) / float64(len(m.samples))))
	m.jitter = 0
	if cnt > 0 {
		m.jitter = int(math.Round(float64(sum) / float64(cnt)))
	}
}

func (m *Metrics) setRates(down, up float64) {
	m.mu.Lock()
	m.down, m.up, m.haveRate = down, up, true
	m.mu.Unlock()
}

func (m *Metrics) snapshot() MetricsSnap {
	m.mu.Lock()
	defer m.mu.Unlock()
	return MetricsSnap{Ping: m.ping, HavePing: m.havePing, Loss: m.loss, Jitter: m.jitter,
		Down: m.down, Up: m.up, HaveRate: m.haveRate, Mode: m.mode,
		Samples: append([]int(nil), m.samples...)}
}

// runMetrics собирает показатели: задержку берёт у прокси (ADB) или, без прокси, замеряет TCP.
func runMetrics(ctx context.Context, m *Metrics, p *ByteProxy, host string, port int) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var lastSeq int32
	var prevT time.Time
	var prevD, prevU int64
	var nextTCP time.Time
	if p != nil {
		lastSeq = p.Seq()
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := time.Now()
		if p != nil {
			if seq := p.Seq(); seq != lastSeq {
				lastSeq = seq
				m.addSample(p.Rtt())
			}
			d, u := p.Bytes()
			if prevT.IsZero() {
				prevT, prevD, prevU = now, d, u
			} else if dt := now.Sub(prevT).Seconds(); dt >= 0.5 {
				m.setRates(float64(d-prevD)/dt, float64(u-prevU)/dt)
				prevT, prevD, prevU = now, d, u
			}
		} else if now.After(nextTCP) {
			nextTCP = now.Add(400 * time.Millisecond)
			go func() {
				t0 := time.Now()
				c, err := net.DialTimeout("tcp", addr, 1200*time.Millisecond)
				if err != nil {
					m.addSample(-1)
					return
				}
				c.Close()
				m.addSample(maxInt(1, int(time.Since(t0).Milliseconds())))
			}()
		}
	}
}

// ---------------------------------------------------------------- форматирование

func fmtRate(bps float64) string {
	switch {
	case bps >= 1<<20:
		return strconv.FormatFloat(bps/(1<<20), 'f', 1, 64) + " МБ/с"
	case bps >= 1<<10:
		return strconv.Itoa(int(bps/(1<<10))) + " КБ/с"
	}
	return "0 КБ/с"
}

// spark рисует график задержки столбиками; × - потеря пакета.
func spark(samples []int) string {
	if len(samples) == 0 {
		return ""
	}
	levels := []rune("▁▂▃▄▅▆▇█")
	top := 50
	for _, s := range samples {
		if s > top {
			top = s
		}
	}
	out := make([]rune, 0, len(samples))
	for _, s := range samples {
		if s < 0 {
			out = append(out, '×')
			continue
		}
		out = append(out, levels[clampI(s*7/top, 0, 7)])
	}
	return string(out)
}

// tone оценивает показатель: 1 - хорошо, 2 - так себе, 3 - плохо.
func pingTone(ms int) int {
	switch {
	case ms < 0:
		return 3
	case ms < 50:
		return 1
	case ms < 100:
		return 2
	}
	return 3
}

func lossTone(p int) int {
	switch {
	case p >= 20:
		return 3
	case p > 0:
		return 2
	}
	return 1
}

func jitterTone(ms int) int {
	switch {
	case ms < 15:
		return 1
	case ms < 40:
		return 2
	}
	return 3
}
