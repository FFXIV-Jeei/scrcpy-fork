package main

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func TestCnxnPacket(t *testing.T) {
	b := newCnxn()
	if len(b) != 24+7 || b[0] != 'C' || b[1] != 'N' || b[2] != 'X' || b[3] != 'N' {
		t.Fatalf("bad CNXN packet: % x", b)
	}
	if b[12] != 7 || binary.LittleEndian.Uint32(b[16:]) != 562 {
		t.Fatalf("bad length/checksum: % x", b[:24])
	}
}

func TestByteProxyCountsAndRtt(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { io.Copy(c, c); c.Close() }(c)
		}
	}()
	p, err := StartByteProxy(0, "127.0.0.1", ln.Addr().(*net.TCPAddr).Port)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	c, err := net.Dial("tcp", p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("echo failed: %q %v", buf, err)
	}
	time.Sleep(50 * time.Millisecond)
	down, up := p.Bytes()
	if down < 5 || up < 5 {
		t.Fatalf("counters: down=%d up=%d", down, up)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if p.Seq() > 0 && p.Rtt() >= 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("RTT was never measured")
}

func TestMetricsLossJitter(t *testing.T) {
	m := NewMetrics("ADB")
	for _, v := range []int{10, 14, -1, 20, 30} {
		m.addSample(v)
	}
	s := m.snapshot()
	if s.Loss != 20 || s.Jitter != 7 || s.Ping != 30 || len(s.Samples) != 5 {
		t.Fatalf("bad snapshot: %+v", s)
	}
	for i := 0; i < 40; i++ {
		m.addSample(5)
	}
	if n := len(m.snapshot().Samples); n != 30 {
		t.Fatalf("window must be 30, got %d", n)
	}
}

func TestFormatters(t *testing.T) {
	if fmtRate(0) != "0 КБ/с" || fmtRate(2048) != "2 КБ/с" || fmtRate(3*1024*1024) != "3.0 МБ/с" {
		t.Fatalf("fmtRate: %s %s %s", fmtRate(0), fmtRate(2048), fmtRate(3*1024*1024))
	}
	if spark([]int{10, -1}) == "" || []rune(spark([]int{10, -1}))[1] != '×' {
		t.Fatal("spark must mark loss")
	}
	if pingTone(20) != 1 || pingTone(70) != 2 || pingTone(300) != 3 || pingTone(-1) != 3 {
		t.Fatal("pingTone")
	}
}

func TestFreePortSkipsBusy(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	busy := l.Addr().(*net.TCPAddr).Port
	if p := freePort(busy); p == busy {
		t.Fatalf("freePort returned busy port %d", p)
	}
}
