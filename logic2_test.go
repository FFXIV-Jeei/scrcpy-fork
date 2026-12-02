package main

import "testing"

func TestConfigSwipeDefault(t *testing.T) {
	c := Config{DeviceW: 720, DeviceH: 1648}
	s := c.swipe()
	if len(s) != 5 || s[0] != 360 || s[1] < 1300 || s[1] > 1400 || s[3] < 400 || s[3] > 500 {
		t.Fatalf("bad swipe %v", s)
	}
	c.Swipe = []int{1, 2, 3, 4, 5}
	if got := c.swipe(); got[4] != 5 {
		t.Fatalf("explicit swipe ignored: %v", got)
	}
}

func TestCmpKey(t *testing.T) {
	if cmpKey([]int{64, 5, 0, 1}, []int{64, 4, 1, 0}) <= 0 {
		t.Fatal("5.0.1 must be newer than 4.1.0")
	}
	if cmpKey([]int{64, 5}, []int{64, 5, 0}) != 0 {
		t.Fatal("missing parts count as zero")
	}
}

func TestMergeMdnsOrder(t *testing.T) {
	list := []Found{
		{IP: "192.168.2.10", Port: 5555},
		{IP: "192.168.2.240", Port: 5555, ADB: true},
	}
	out := mergeMdns(list, []HostPort{{IP: "192.168.2.50", Port: 40001}, {IP: "192.168.2.10", Port: 41000}})
	if len(out) != 3 {
		t.Fatalf("want 3 devices, got %+v", out)
	}
	for _, f := range out {
		if f.IP == "192.168.2.10" && (!f.Wireless || f.Port != 41000) {
			t.Fatalf("mdns data not merged: %+v", f)
		}
	}
	if out[0].IP != "192.168.2.10" || out[2].IP != "192.168.2.240" {
		t.Fatalf("bad order: %+v", out)
	}
}

func TestFoundTags(t *testing.T) {
	f := Found{IP: "1.2.3.4", Port: 5555, ADB: true, MAC: "aa:bb"}
	if f.tags() != "ADB :5555 · aa:bb" {
		t.Fatalf("tags: %q", f.tags())
	}
}

func TestFitText(t *testing.T) {
	if fitText("абвгд", 3) != "аб…" || fitText("абв", 3) != "абв" || fitText("абв", 0) != "" {
		t.Fatal("fitText broken")
	}
}
