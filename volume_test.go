package main

import "testing"

func TestParseVolume(t *testing.T) {
	cur, mn, mx, ok := parseVolume("volume is 7 in range [0..15]")
	if !ok || cur != 7 || mn != 0 || mx != 15 {
		t.Fatalf("parseVolume: %d %d %d %v", cur, mn, mx, ok)
	}
	if _, _, _, ok := parseVolume("Error: unknown command"); ok {
		t.Error("мусор не должен разбираться")
	}
	if _, _, _, ok := parseVolume("volume is 1 in range [5..5]"); ok {
		t.Error("пустой диапазон не должен разбираться")
	}
}

func TestVolumeConversion(t *testing.T) {
	if got := volumeLevel(100, 0, 15); got != 15 {
		t.Errorf("100%% = %d", got)
	}
	if got := volumeLevel(0, 0, 15); got != 0 {
		t.Errorf("0%% = %d", got)
	}
	if got := volumeLevel(50, 0, 15); got != 8 {
		t.Errorf("50%% = %d", got)
	}
	if got := volumePct(15, 0, 15); got != 100 {
		t.Errorf("15/15 = %d%%", got)
	}
	if got := volumePct(0, 0, 15); got != 0 {
		t.Errorf("0/15 = %d%%", got)
	}
	if got := volumeLevel(500, 0, 15); got != 15 {
		t.Errorf("больше 100%% должно обрезаться: %d", got)
	}
}
