package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// version подставляется при сборке (-X main.version=...).
var version = "2.0.0-dev"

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

func loadSettings(path string) Settings {
	s := defaultSettings()
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	_ = json.Unmarshal(data, &s)
	s.Accent = clampI(s.Accent, 0, len(accents)-1)
	s.Background = clampI(s.Background, 0, len(backgrounds)-1)
	s.Nebula = clampI(s.Nebula, 0, 2)
	s.Stars = clampI(s.Stars, 0, 2)
	s.Mirror = clampI(s.Mirror, 0, 2)
	s.Quality = clampI(s.Quality, 0, 2)
	ok := false
	for _, f := range fpsOptions {
		if f == s.FPS {
			ok = true
		}
	}
	if !ok {
		s.FPS = 30
	}
	return s
}

func saveSettings(path string, s Settings) {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o644)
}
