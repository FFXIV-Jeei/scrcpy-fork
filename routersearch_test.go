package main

import "testing"

func TestParseRouterNeighbors(t *testing.T) {
	out := "1767300000 aa:bb:cc:dd:ee:01 192.168.2.240 Pixel-7 01:aa:bb:cc:dd:ee:01\n" +
		"1767300000 aa:bb:cc:dd:ee:02 192.168.2.241 * *\n" +
		"---ARP---\n" +
		"IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.168.2.240    0x1         0x2         aa:bb:cc:dd:ee:01     *        br-lan\n" +
		"192.168.2.50     0x1         0x2         11:22:33:44:55:66     *        br-lan\n" +
		"192.168.2.99     0x1         0x0         00:00:00:00:00:00     *        br-lan\n" +
		"8.8.8.8          0x1         0x2         11:22:33:44:55:77     *        wan\n" +
		"done\n"
	got := parseRouterNeighbors(out)
	if len(got) != 3 {
		t.Fatalf("ожидалось 3 устройства, получено %d: %+v", len(got), got)
	}
	if got[0].IP != "192.168.2.240" || got[0].Name != "Pixel-7" || got[0].MAC != "aa:bb:cc:dd:ee:01" {
		t.Errorf("первое устройство разобрано неверно: %+v", got[0])
	}
	if got[1].Name != "" {
		t.Errorf("имя '*' должно быть пустым: %+v", got[1])
	}
	if got[2].IP != "192.168.2.50" {
		t.Errorf("ARP-запись потеряна: %+v", got[2])
	}
}
