package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ЭТАП 6: связь движка (Go) с окном WPF (PowerShell).
//
// Движок остаётся «мозгом» программы: ADB, туннель, обновления, PIN, поиск телефона. Окно WPF - только
// «экран»: оно раз в ~0,15 с забирает состояние (GET /state) и отправляет команды (POST /cmd).
// Сервер слушает только 127.0.0.1 и требует секретный токен в заголовке X-Token.

// apiRow - строка списка страницы (то же, что Row в консоли, только данные).
type apiRow struct {
	Kind  int      `json:"kind"`
	Icon  string   `json:"icon"`
	Title string   `json:"title"`
	Sub   string   `json:"sub"`
	Opts  []string `json:"opts"`
	Btn   string   `json:"btn"`
	Val   int      `json:"val"`
	Text  string   `json:"text"`
	Mask  bool     `json:"mask"`
	Hint  string   `json:"hint"`
	Max   int      `json:"max"`
	Tone  int      `json:"tone"`
	Key   string   `json:"key"`
}

type apiLive struct {
	Have    bool   `json:"have"`
	Ping    int    `json:"ping"`
	Timeout bool   `json:"timeout"`
	Loss    int    `json:"loss"`
	Jitter  int    `json:"jitter"`
	Rate    bool   `json:"rate"`
	Down    string `json:"down"`
	Up      string `json:"up"`
	Mode    string `json:"mode"`
	Tone    int    `json:"tone"`
}

type apiSettings struct {
	StarCount  int    `json:"starCount"`
	HoleColor  string `json:"holeColor"`
	UIColor    string `json:"uiColor"`
	Brightness int    `json:"brightness"`
	Station    bool   `json:"station"`
	Planet     bool   `json:"planet"`
	Shooting   bool   `json:"shooting"`
	Reconnect  bool   `json:"reconnect"`
	PCVolume   int    `json:"pcVolume"`
}

type apiState struct {
	Version      string      `json:"version"`
	Page         string      `json:"page"`
	Tab          int         `json:"tab"`
	Title        string      `json:"title"`
	Subtitle     string      `json:"subtitle"`
	Variant      string      `json:"variant"`
	Lines        []string    `json:"lines"`
	CanBack      bool        `json:"canBack"`
	Rows         []apiRow    `json:"rows"`
	Busy         bool        `json:"busy"`
	Status       string      `json:"status"`
	ProgDone     int         `json:"progDone"`
	ProgTotal    int         `json:"progTotal"`
	Toast        string      `json:"toast"`
	PowerOn      bool        `json:"powerOn"`
	Reconnecting bool        `json:"reconnecting"`
	ScrcpyPid    int         `json:"scrcpyPid"` // 0 - scrcpy не запущен
	Audio        bool        `json:"audio"`
	KeepAlive    bool        `json:"keepAlive"` // есть что терять при закрытии окна: сессия, переподключение или задача
	Device       string      `json:"device"`
	DeviceIP     string      `json:"deviceIp"`
	Quality      int         `json:"quality"`
	QualityNames []string    `json:"qualityNames"`
	Tunnel       string      `json:"tunnel"`
	Live         apiLive     `json:"live"`
	Settings     apiSettings `json:"settings"`
	ShowSeq      int         `json:"showSeq"`
	Quit         bool        `json:"quit"`
}

// apiCmd - команда от окна к движку.
type apiCmd struct {
	Cmd    string            `json:"cmd"`
	Row    int               `json:"row"`
	Opt    int               `json:"opt"`
	Tab    int               `json:"tab"`
	Page   string            `json:"page"`
	Key    string            `json:"key"`
	Inputs map[string]string `json:"inputs"`
	Name   string            `json:"name"`
	Num    int               `json:"num"`
	Str    string            `json:"str"`
	Msg    string            `json:"msg"`
}

func pageName(p Page) string {
	switch p {
	case pageSettings:
		return "settings"
	case pageDiag:
		return "diag"
	case pageWizard:
		return "wizard"
	case pagePrompt:
		return "prompt"
	}
	return "home"
}

// buildState собирает снимок состояния. Вызывать только из главного потока движка.
func (a *App) buildState() apiState {
	st := apiState{
		Version:      version,
		Page:         pageName(a.page),
		Tab:          a.tab,
		Title:        "Управление",
		Subtitle:     "Телефон, туннель, обновления",
		Lines:        []string{},
		CanBack:      a.page != pageHome,
		Rows:         []apiRow{},
		Busy:         a.busy,
		Status:       a.getStatus(),
		ProgDone:     int(atomic.LoadInt32(&a.progDone)),
		ProgTotal:    int(atomic.LoadInt32(&a.progTotal)),
		PowerOn:      a.powerOn,
		Reconnecting: a.reconnecting,
		KeepAlive:    a.sess != nil || a.reconnecting || a.busy,
		Device:       a.deviceLabel(),
		DeviceIP:     a.conf.DeviceIp,
		Quality:      clampI(a.cfg.Quality, 0, len(qualityNames)-1),
		QualityNames: qualityNames,
		ShowSeq:      a.showSeq,
		Quit:         a.closing,
		Settings: apiSettings{
			StarCount:  a.cfg.StarCount,
			HoleColor:  a.cfg.HoleColor,
			UIColor:    a.cfg.UIColor,
			Brightness: a.cfg.Brightness,
			Station:    a.cfg.Station,
			Planet:     a.cfg.Planet,
			Shooting:   a.cfg.Shooting,
			Reconnect:  a.cfg.Reconnect,
			PCVolume:   a.cfg.PCVolume,
		},
	}
	if a.t < a.toastUntil {
		st.Toast = a.toast
	}
	st.Tunnel, _ = a.tunnelText()
	st.Audio = a.cfg.Audio
	if a.sess != nil && a.sess.cmd != nil && a.sess.cmd.Process != nil {
		st.ScrcpyPid = a.sess.cmd.Process.Pid
	}

	switch a.page {
	case pageSettings:
		st.Title, st.Subtitle = "Настройки", "Основное, оформление, о приложении"
	case pageDiag:
		st.Title, st.Subtitle = "Диагностика", "Связь с телефоном в реальном времени"
	case pageWizard:
		st.Title, st.Subtitle = "Поиск телефона", a.wiz.info
	case pagePrompt:
		if a.prompt != nil {
			st.Title, st.Subtitle = a.prompt.Title, ""
			st.Lines = append(st.Lines, a.prompt.Lines...)
			if a.prompt.Variant != nil {
				st.Variant = a.prompt.Variant()
			}
		}
	}

	for _, r := range a.rows() {
		ar := apiRow{Kind: r.Kind, Icon: r.Icon, Title: r.Title, Sub: r.Sub, Opts: r.Opts, Btn: r.BtnText,
			Mask: r.Mask, Hint: r.Hint, Max: r.MaxLen, Tone: r.Tone, Key: r.Key}
		if ar.Opts == nil {
			ar.Opts = []string{}
		}
		if r.Get != nil {
			ar.Val = r.Get()
		}
		if (r.Kind == rkInput || r.Kind == rkPattern) && r.Value != nil {
			ar.Text = *r.Value
		}
		st.Rows = append(st.Rows, ar)
	}

	if snap, ok := a.metricsSnap(); ok {
		l := apiLive{Mode: snap.Mode, Have: snap.HavePing, Ping: snap.Ping, Loss: snap.Loss, Jitter: snap.Jitter}
		if snap.HavePing {
			l.Timeout = snap.Ping < 0
			l.Tone = pingTone(snap.Ping)
		}
		if snap.HaveRate {
			l.Rate = true
			l.Down, l.Up = fmtRate(snap.Down), fmtRate(snap.Up)
		}
		st.Live = l
	}
	return st
}

// publish обновляет снимок, который отдаёт сервер. Вызывать только из главного потока движка.
func (a *App) publish() {
	if a.ipc == nil {
		return
	}
	b, err := json.Marshal(a.buildState())
	if err != nil {
		return
	}
	a.ipc.mu.Lock()
	a.ipc.snap = b
	a.ipc.mu.Unlock()
}

// applySetting меняет одну настройку оформления. Допустимые имена перечислены явно.
func (a *App) applySetting(name string, num int, str string) {
	switch name {
	case "starCount":
		a.cfg.StarCount = clampI(num, 0, maxStarCount)
	case "brightness":
		a.cfg.Brightness = clampI(num, minBrightness, maxBrightness)
	case "holeColor":
		a.cfg.HoleColor = normHex(str, a.cfg.HoleColor)
	case "uiColor":
		a.cfg.UIColor = normHex(str, a.cfg.UIColor)
	case "station":
		a.cfg.Station = num != 0
	case "planet":
		a.cfg.Planet = num != 0
	case "shooting":
		a.cfg.Shooting = num != 0
	case "resetStyle":
		d := defaultSettings()
		a.cfg.StarCount, a.cfg.Brightness = d.StarCount, d.Brightness
		a.cfg.HoleColor, a.cfg.UIColor = d.HoleColor, d.UIColor
		a.cfg.Station, a.cfg.Planet, a.cfg.Shooting = d.Station, d.Planet, d.Shooting
	default:
		return
	}
	a.save()
}

const hotkeys = "QSTDXUONHRP"

// handleCmd выполняет команду окна. Вызывать только из главного потока движка.
func (a *App) handleCmd(c apiCmd) {
	switch c.Cmd {
	case "show":
		if a.onShow != nil {
			a.onShow()
		} else {
			a.showSeq++
		}
	case "quit":
		a.quit = true
	case "activate":
		if a.busy {
			return
		}
		rows := a.rows()
		for k, v := range c.Inputs {
			i, err := strconv.Atoi(k)
			if err == nil && i >= 0 && i < len(rows) && (rows[i].Kind == rkInput || rows[i].Kind == rkPattern) && rows[i].Value != nil {
				*rows[i].Value = v
			}
		}
		if c.Row < 0 || c.Row >= len(rows) {
			return
		}
		a.focus = c.Row
		a.activate(c.Row, c.Opt)
	case "back":
		if !a.busy && a.page != pageHome {
			a.back()
		}
	case "page":
		if a.busy {
			return
		}
		switch c.Page {
		case "settings":
			a.goPage(pageSettings, clampI(c.Tab, 0, 2))
		case "diag":
			a.goPage(pageDiag, 0)
		default:
			a.goPage(pageHome, 0)
		}
	case "tab":
		if !a.busy {
			a.tab = clampI(c.Tab, 0, 2)
			a.scroll, a.focus = 0, -1
		}
	case "power":
		if !a.busy {
			a.focus = -1
			a.togglePower()
		}
	case "key":
		if a.busy || len(c.Key) != 1 {
			return
		}
		ch := c.Key[0]
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		for i := 0; i < len(hotkeys); i++ {
			if hotkeys[i] == ch {
				a.focus = -1
				a.handleKey(Event{Kind: evKey, VK: uint16(ch)})
				return
			}
		}
	case "cancel":
		if a.busy {
			h := a.updCancel
			a.updCancel = nil
			a.cancelJob()
			if h != nil {
				h()
			}
		}
	case "set":
		a.applySetting(c.Name, c.Num, c.Str)
	}
}

// ---------------------------------------------------------------- HTTP-сервер

type ipcServer struct {
	token     string
	port      int
	ln        net.Listener
	srv       *http.Server
	mu        sync.Mutex
	snap      []byte
	app       *App
	helloCh   chan struct{}
	helloOnce sync.Once
	errCh     chan string
}

func newToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func startIPC(a *App) (*ipcServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &ipcServer{token: newToken(), ln: ln, app: a, helloCh: make(chan struct{}), errCh: make(chan string, 4)}
	s.port = ln.Addr().(*net.TCPAddr).Port
	mux := http.NewServeMux()
	mux.HandleFunc("/state", s.handleState)
	mux.HandleFunc("/cmd", s.handleCommand)
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

func (s *ipcServer) Close() {
	if s.srv != nil {
		_ = s.srv.Close()
	}
}

func (s *ipcServer) authorized(r *http.Request) bool {
	return r.Header.Get("X-Token") == s.token
}

func (s *ipcServer) handleState(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	b := s.snap
	s.mu.Unlock()
	if b == nil {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func (s *ipcServer) handleCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorized(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	var c apiCmd
	if err := json.Unmarshal(body, &c); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	switch c.Cmd {
	case "hello":
		s.helloOnce.Do(func() { close(s.helloCh) })
	case "uierror":
		select {
		case s.errCh <- c.Msg:
		default:
		}
	default:
		s.app.post(func() { s.app.handleCmd(c) })
	}
	_, _ = w.Write([]byte("ok"))
}

// ---------------------------------------------------------------- второй запуск

// engineInfo - где искать уже работающий движок (для второго запуска программы).
type engineInfo struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

func engineInfoPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "scrcpy-fork", "engine.json")
}

func writeEngineInfo(port int, token string) {
	p := engineInfoPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = writeJSONFile(p, engineInfo{Port: port, Token: token, PID: os.Getpid()})
}

func removeEngineInfo() { _ = os.Remove(engineInfoPath()) }

// signalRunning просит уже запущенную копию показать окно. true - она откликнулась.
func signalRunning() bool {
	data, err := readJSONFile(engineInfoPath())
	if err != nil {
		return false
	}
	var in engineInfo
	if json.Unmarshal(data, &in) != nil || in.Port <= 0 || in.Token == "" {
		return false
	}
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(in.Port)+"/cmd",
		bytes.NewReader([]byte(`{"cmd":"show"}`)))
	if err != nil {
		return false
	}
	req.Header.Set("X-Token", in.Token)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
