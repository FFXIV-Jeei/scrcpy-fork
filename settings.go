package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// version подставляется при сборке (-X main.version=...).
var version = "2.0.0-dev"

// Значения оформления по умолчанию (оранжевый космос).
const (
	defaultHoleColor = "#FF8A1E"
	defaultUIColor   = "#FF8A1E"
	maxStarCount     = 800
	minBrightness    = 30
	maxBrightness    = 150
)

// roundingPct - радиус скругления окна телефона в процентах от меньшей стороны окна.
var roundingPct = []int{0, 5, 8, 12}

var reHexColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// normHex приводит цвет к виду #RRGGBB (заглавными); неверное значение заменяется на def.
func normHex(s, def string) string {
	s = strings.TrimSpace(s)
	if s != "" && s[0] != '#' {
		s = "#" + s
	}
	if !reHexColor.MatchString(s) {
		return def
	}
	return strings.ToUpper(s)
}

// Settings - настройки оформления и поведения. Хранятся в ui.json рядом с программой.
type Settings struct {
	Accent     int  `json:"accent"`
	Background int  `json:"background"`
	Nebula     int  `json:"nebula"`
	Space      bool `json:"space"`
	Stars      int  `json:"stars"`
	Satellites bool `json:"satellites"`
	Shooting   bool `json:"shooting"`
	Orbit      bool `json:"orbit"`
	Smooth     bool `json:"smooth"`
	FPS        int  `json:"fps"`

	// Оформление окна WPF (этап 6).
	StarCount  int    `json:"starCount"`  // количество звёзд на фоне: 0..800
	HoleColor  string `json:"holeColor"`  // цвет чёрной дыры, #RRGGBB
	UIColor    string `json:"uiColor"`    // цвет самого приложения (акцент), #RRGGBB
	Brightness int    `json:"brightness"` // яркость космоса, % (30..150)
	Station    bool   `json:"station"`    // космическая станция
	Planet     bool   `json:"planet"`     // планета на орбите чёрной дыры

	// Этап B: окно scrcpy в виде телефона и громкость.
	PhoneWindow bool `json:"phoneWindow"` // окно scrcpy без рамки, с закруглёнными углами
	Rounding    int  `json:"rounding"`    // 0 нет, 1 мало, 2 средне, 3 сильно
	PCVolume    int  `json:"pcVolume"`    // громкость звука телефона на ПК, %

	AutoScrcpy bool `json:"autoScrcpy"`
	AutoFork   bool `json:"autoFork"`
	Mirror     int  `json:"mirror"`
	Reconnect  bool `json:"reconnect"`
	Audio      bool `json:"audio"`
	Tunnel     bool `json:"tunnel"`
	Quality    int  `json:"quality"`

	LastCheck int64    `json:"lastCheck"`          // время последней удачной проверки обновлений (unix)
	Mirrors   []string `json:"mirrors,omitempty"` // свои зеркала GitHub (по умолчанию - встроенный список)
}

func defaultSettings() Settings {
	return Settings{
		Accent: 0, Background: 0, Nebula: 2, Space: true, Stars: 2,
		Satellites: true, Shooting: true, Orbit: true, Smooth: true, FPS: 30,
		StarCount: 260, HoleColor: defaultHoleColor, UIColor: defaultUIColor, Brightness: 100,
		Station: true, Planet: true,
		PhoneWindow: true, Rounding: 2, PCVolume: 100,
		AutoScrcpy: true, AutoFork: true, Mirror: 0, Reconnect: true,
		Audio: false, Tunnel: false, Quality: 1,
	}
}

func settingsPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "ui.json"
	}
	return filepath.Join(filepath.Dir(exe), "ui.json")
}

// sanitize приводит значения к допустимым пределам (файл могли править руками).
func (s *Settings) sanitize() {
	s.Accent = clampI(s.Accent, 0, len(accents)-1)
	s.Background = clampI(s.Background, 0, len(backgrounds)-1)
	s.Nebula = clampI(s.Nebula, 0, 2)
	s.Stars = clampI(s.Stars, 0, 2)
	s.Mirror = clampI(s.Mirror, 0, 2)
	s.Quality = clampI(s.Quality, 0, 2)
	s.StarCount = clampI(s.StarCount, 0, maxStarCount)
	s.Brightness = clampI(s.Brightness, minBrightness, maxBrightness)
	s.Rounding = clampI(s.Rounding, 0, len(roundingPct)-1)
	s.PCVolume = clampI(s.PCVolume, 0, 100)
	s.HoleColor = normHex(s.HoleColor, defaultHoleColor)
	s.UIColor = normHex(s.UIColor, defaultUIColor)
	ok := false
	for _, f := range fpsOptions {
		if f == s.FPS {
			ok = true
		}
	}
	if !ok {
		s.FPS = 30
	}
}

func loadSettings(path string) Settings {
	s := defaultSettings()
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	_ = json.Unmarshal(data, &s)
	s.sanitize()
	return s
}

func saveSettings(path string, s Settings) {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o644)
}
