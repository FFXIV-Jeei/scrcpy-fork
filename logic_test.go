package main

import "testing"

func TestParseDefaultRoutes(t *testing.T) {
	out := `Network Destination        Netmask          Gateway       Interface  Metric
          0.0.0.0          0.0.0.0      192.168.2.1    192.168.2.100     25
          0.0.0.0          0.0.0.0         On-link      26.10.20.30      5
        127.0.0.0        255.0.0.0         On-link         127.0.0.1    331`
	r := parseDefaultRoutes(out)
	if len(r) != 1 || r[0].Gateway != "192.168.2.1" || r[0].Metric != 25 {
		t.Fatalf("bad routes: %+v", r)
	}
	if g := gatewayFor("192.168.2", r); g != "192.168.2.1" {
		t.Fatalf("gateway %s", g)
	}
	if g := gatewayFor("10.0.0", r); g != "10.0.0.1" {
		t.Fatalf("fallback gateway %s", g)
	}
}

func TestParseArp(t *testing.T) {
	out := `Interface: 192.168.2.100 --- 0x5
  Internet Address      Physical Address      Type
  192.168.2.1           aa-bb-cc-dd-ee-ff     dynamic
  192.168.2.240         11-22-33-44-55-66     динамический
  192.168.2.255         ff-ff-ff-ff-ff-ff     static
  224.0.0.22            01-00-5e-00-00-16     static`
	m := parseArp(out)
	if len(m) != 2 || m["192.168.2.240"] != "11:22:33:44:55:66" {
		t.Fatalf("bad arp: %+v", m)
	}
}

func TestParseMdnsAndDevices(t *testing.T) {
	m := parseMdns("adb-ABC123-xyz\t_adb-tls-connect._tcp.\t192.168.2.240:37123\n")
	if len(m) != 1 || m[0].IP != "192.168.2.240" || m[0].Port != 37123 {
		t.Fatalf("bad mdns: %+v", m)
	}
	d := parseAdbDevices("List of devices attached\n192.168.2.240:5555\tdevice\nR58M\tunauthorized\n")
	if len(d) != 2 || d[0].State != "device" || d[1].State != "unauthorized" {
		t.Fatalf("bad devices: %+v", d)
	}
}

func TestParseWmSize(t *testing.T) {
	w, h := parseWmSize("Physical size: 720x1640\nOverride size: 540x1230")
	if w != 540 || h != 1230 {
		t.Fatalf("size %dx%d", w, h)
	}
	w, h = parseWmSize("")
	if w != 720 || h != 1640 {
		t.Fatalf("default size %dx%d", w, h)
	}
}

func TestUTF16RoundTrip(t *testing.T) {
	if got := decodeUTF16LE(encodeUTF16LE("1234пин")); got != "1234пин" {
		t.Fatalf("roundtrip: %q", got)
	}
}

func TestWrapText(t *testing.T) {
	lines := wrapText("раз два три четыре пять", 10)
	for _, l := range lines {
		if runeLen(l) > 10 {
			t.Fatalf("line too long: %q", l)
		}
	}
	if len(lines) < 2 {
		t.Fatalf("not wrapped: %v", lines)
	}
}

func TestVirtualNames(t *testing.T) {
	for _, n := range []string{"Radmin VPN", "vEthernet (WSL)", "Wintun"} {
		if !isVirtualName(n) {
			t.Fatalf("%s should be virtual", n)
		}
	}
	for _, n := range []string{"Ethernet", "Wi-Fi", "Ethernet 2"} {
		if isVirtualName(n) {
			t.Fatalf("%s should be real", n)
		}
	}
}
