package main

import "testing"

func TestNormHex(t *testing.T) {
	cases := []struct{ in, def, want string }{
		{"#ff8a1e", "#000000", "#FF8A1E"},
		{"ff8a1e", "#000000", "#FF8A1E"},
		{" #12abEF ", "#000000", "#12ABEF"},
		{"#12345", "#AAAAAA", "#AAAAAA"},
		{"", "#AAAAAA", "#AAAAAA"},
		{"red", "#AAAAAA", "#AAAAAA"},
		{"#GGGGGG", "#AAAAAA", "#AAAAAA"},
	}
	for _, c := range cases {
		if got := normHex(c.in, c.def); got != c.want {
			t.Errorf("normHex(%q) = %q, ожидалось %q", c.in, got, c.want)
		}
	}
}

func TestSanitizeSettings(t *testing.T) {
	s := defaultSettings()
	s.StarCount, s.Brightness, s.HoleColor, s.UIColor = 5000, 3, "мусор", "#abc"
	s.sanitize()
	if s.StarCount != maxStarCount || s.Brightness != minBrightness {
		t.Errorf("пределы не применены: %d, %d", s.StarCount, s.Brightness)
	}
	if s.HoleColor != defaultHoleColor || s.UIColor != defaultUIColor {
		t.Errorf("неверные цвета не заменены: %q, %q", s.HoleColor, s.UIColor)
	}
	s.StarCount = -4
	s.sanitize()
	if s.StarCount != 0 {
		t.Errorf("отрицательное число звёзд: %d", s.StarCount)
	}
}

func TestApplySetting(t *testing.T) {
	a := &App{cfg: defaultSettings()}
	a.applySetting("starCount", 9999, "")
	if a.cfg.StarCount != maxStarCount {
		t.Errorf("starCount = %d", a.cfg.StarCount)
	}
	a.applySetting("brightness", 120, "")
	if a.cfg.Brightness != 120 {
		t.Errorf("brightness = %d", a.cfg.Brightness)
	}
	a.applySetting("holeColor", 0, "#00ff00")
	if a.cfg.HoleColor != "#00FF00" {
		t.Errorf("holeColor = %q", a.cfg.HoleColor)
	}
	a.applySetting("holeColor", 0, "не цвет") // неверное значение не должно затирать прежнее
	if a.cfg.HoleColor != "#00FF00" {
		t.Errorf("неверный цвет испортил настройку: %q", a.cfg.HoleColor)
	}
	a.applySetting("station", 0, "")
	if a.cfg.Station {
		t.Error("station должна выключиться")
	}
	a.applySetting("неизвестное", 1, "x") // неизвестные имена игнорируются
	a.applySetting("resetStyle", 0, "")
	d := defaultSettings()
	if a.cfg.StarCount != d.StarCount || a.cfg.HoleColor != d.HoleColor || !a.cfg.Station {
		t.Error("resetStyle не вернул значения по умолчанию")
	}
}
