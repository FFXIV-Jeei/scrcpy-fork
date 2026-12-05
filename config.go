package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Config - данные подключения к телефону (config.json). Ключи совпадают со старым скриптом,
// поэтому старый config.json читается как есть, а незнакомые ключи при сохранении не теряются.
type Config struct {
	DeviceIp   string `json:"DeviceIp"`
	DevicePort int    `json:"DevicePort"`
	DeviceName string `json:"DeviceName"`
	DeviceW    int    `json:"DeviceW"`
	DeviceH    int    `json:"DeviceH"`
	PinEnc     string `json:"PinEnc"`
	LockType   string `json:"LockType"`   // "", "pin", "password", "pattern" (у старых конфигов пусто = PIN)
	PatternBox []int  `json:"PatternBox"` // вручную: положение сетки ключа [левый, верхний, правый, нижний]
	Swipe      []int  `json:"Swipe"`
	ScrcpyArgs string `json:"ScrcpyArgs"`

	RouterIp      string `json:"RouterIp"`
	RouterUser    string `json:"RouterUser"`
	UseTunnel     bool   `json:"UseTunnel"`
	ZapretExclude bool   `json:"ZapretExclude"`
	AddRoutes     bool   `json:"AddRoutes"`

	Main *MainPhone `json:"MainPhone,omitempty"`
}

// MainPhone - запомненный основной телефон: к нему возвращает клавиша H.
type MainPhone struct {
	Ip     string `json:"Ip"`
	Port   int    `json:"Port"`
	Name   string `json:"Name"`
	W      int    `json:"W"`
	H      int    `json:"H"`
	PinEnc string `json:"PinEnc"`
	LockType string `json:"LockType"`
	Swipe  []int  `json:"Swipe"`
}

func appDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func configPath() string { return filepath.Join(appDir(), "config.json") }

func readJSONFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}), nil
}

func loadConfig() Config {
	c := Config{DevicePort: 5555, ScrcpyArgs: "--keyboard=uhid", RouterUser: "root"}
	if data, err := readJSONFile(configPath()); err == nil {
		_ = json.Unmarshal(data, &c)
	}
	if c.DevicePort <= 0 {
		c.DevicePort = 5555
	}
	if c.RouterUser == "" {
		c.RouterUser = "root"
	}
	if c.ScrcpyArgs == "" {
		c.ScrcpyArgs = "--keyboard=uhid"
	}
	return c
}

func saveConfig(c Config) error {
	m := map[string]json.RawMessage{}
	if data, err := readJSONFile(configPath()); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	ours := map[string]json.RawMessage{}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &ours); err != nil {
		return err
	}
	for k, v := range ours {
		m[k] = v
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath(), out, 0o644)
}

func (c *Config) target() string { return fmt.Sprintf("%s:%d", c.DeviceIp, c.DevicePort) }

// swipe возвращает жест смахивания экрана блокировки: x1 y1 x2 y2 мс.
func (c *Config) swipe() []int {
	if len(c.Swipe) == 5 {
		return c.Swipe
	}
	w, h := c.DeviceW, c.DeviceH
	if w <= 0 || h <= 0 {
		w, h = 720, 1640
	}
	return []int{w / 2, h * 82 / 100, w / 2, h * 27 / 100, 250}
}
