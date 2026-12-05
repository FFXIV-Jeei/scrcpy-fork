package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ЭТАП C: способы разблокировки телефона: PIN, пароль (буквы, цифры, любые символы) и графический ключ.
//
// Секрет хранится зашифрованным (Windows DPAPI) в config.json, в поле PinEnc (имя осталось от старых версий):
//   PIN и пароль: сам текст;
//   графический ключ: "N:1,2,3,6" - размер сетки N (3..6) и номера ячеек по строкам, начиная с 1.
// Тип секрета записан в поле LockType; у старых конфигов его нет, и это PIN.

const (
	lockNone     = ""
	lockPIN      = "pin"
	lockPassword = "password"
	lockPattern  = "pattern"

	patternMinN      = 3
	patternMaxN      = 6
	patternMinPoints = 4 // меньше Android не принимает
)

// Lock - расшифрованная блокировка телефона.
type Lock struct {
	Type   string
	Secret string // PIN или пароль
	N      int    // размер сетки ключа
	Cells  []int  // ячейки ключа с учётом промежуточных точек
}

var reDigits = regexp.MustCompile(`\d+`)

func gcd(a, b int) int {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// fillPattern добавляет точки, через которые проходит прямая между соседними ячейками (так делает и сам
// Android: линия через непройденную точку захватывает её), убирает повторы и неверные номера.
func fillPattern(n int, cells []int) []int {
	var out []int
	seen := map[int]bool{}
	add := func(c int) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, c := range cells {
		if c < 1 || c > n*n {
			continue
		}
		if len(out) > 0 {
			prev := out[len(out)-1]
			r1, c1 := (prev-1)/n, (prev-1)%n
			r2, c2 := (c-1)/n, (c-1)%n
			dr, dc := r2-r1, c2-c1
			if g := gcd(dr, dc); g > 1 {
				for k := 1; k < g; k++ {
					add((r1+dr/g*k)*n + c1 + dc/g*k + 1)
				}
			}
		}
		add(c)
	}
	return out
}

// parsePatternText достаёт номера ячеек из текста вида "1-2-3-6", "1,2,3" или "1 2 3".
func parsePatternText(s string) []int {
	var res []int
	for _, m := range reDigits.FindAllString(s, -1) {
		if v, err := strconv.Atoi(m); err == nil {
			res = append(res, v)
		}
	}
	return res
}

func joinCells(cells []int, sep string) string {
	parts := make([]string, len(cells))
	for i, c := range cells {
		parts[i] = strconv.Itoa(c)
	}
	return strings.Join(parts, sep)
}

func encodePattern(n int, cells []int) string {
	return fmt.Sprintf("%d:%s", n, joinCells(cells, ","))
}

func decodePattern(s string) (n int, cells []int, ok bool) {
	i := strings.IndexByte(s, ':')
	if i < 1 {
		return 0, nil, false
	}
	n, err := strconv.Atoi(s[:i])
	if err != nil || n < patternMinN || n > patternMaxN {
		return 0, nil, false
	}
	cells = parsePatternText(s[i+1:])
	if len(cells) < patternMinPoints {
		return 0, nil, false
	}
	for _, c := range cells {
		if c < 1 || c > n*n {
			return 0, nil, false
		}
	}
	return n, cells, true
}

// validatePattern проверяет ключ, который ввёл пользователь, и возвращает полный путь.
func validatePattern(n int, cells []int) ([]int, error) {
	if n < patternMinN || n > patternMaxN {
		return nil, fmt.Errorf("размер сетки должен быть от %d×%d до %d×%d", patternMinN, patternMinN, patternMaxN, patternMaxN)
	}
	path := fillPattern(n, cells)
	if len(path) < patternMinPoints {
		return nil, fmt.Errorf("соедините минимум %d точки", patternMinPoints)
	}
	return path, nil
}

// patternPoints переводит ячейки в координаты экрана внутри прямоугольника сетки box (левый, верхний, правый, нижний).
func patternPoints(box []int, n int, cells []int) [][2]int {
	l, t, r, b := box[0], box[1], box[2], box[3]
	pts := make([][2]int, 0, len(cells))
	for _, c := range cells {
		row, col := (c-1)/n, (c-1)%n
		x := l + (2*col+1)*(r-l)/(2*n)
		y := t + (2*row+1)*(b-t)/(2*n)
		pts = append(pts, [2]int{x, y})
	}
	return pts
}

// defaultPatternBox - приблизительное положение сетки, если найти её на экране не удалось.
func defaultPatternBox(w, h int) []int {
	if w <= 0 || h <= 0 {
		w, h = 1080, 2400
	}
	return []int{w * 10 / 100, h * 45 / 100, w * 90 / 100, h * 88 / 100}
}

// isCollinear: все точки лежат на одной прямой (такой ключ можно провести одним swipe на старых Android).
func isCollinear(pts [][2]int) bool {
	if len(pts) < 3 {
		return true
	}
	x0, y0 := pts[0][0], pts[0][1]
	dx, dy := pts[1][0]-x0, pts[1][1]-y0
	for _, p := range pts[2:] {
		if dx*(p[1]-y0)-dy*(p[0]-x0) != 0 {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------- конфиг

func (c *Config) lock() Lock {
	if c.PinEnc == "" {
		return Lock{}
	}
	secret, err := unprotectString(c.PinEnc)
	if err != nil || secret == "" {
		return Lock{}
	}
	switch c.LockType {
	case lockPattern:
		n, cells, ok := decodePattern(secret)
		if !ok {
			return Lock{}
		}
		return Lock{Type: lockPattern, N: n, Cells: fillPattern(n, cells)}
	case lockPassword:
		return Lock{Type: lockPassword, Secret: secret}
	}
	return Lock{Type: lockPIN, Secret: secret}
}

// patternBox - ручное положение сетки из config.json (PatternBox: [левый, верхний, правый, нижний]).
func (c *Config) patternBox() []int {
	if len(c.PatternBox) == 4 && c.PatternBox[2] > c.PatternBox[0] && c.PatternBox[3] > c.PatternBox[1] {
		return c.PatternBox
	}
	return nil
}

// ---------------------------------------------------------------- сообщения о результате

// unlockMessage превращает результат Unlock в понятный текст. bad - это ошибка (показать дольше).
func unlockMessage(res string) (msg string, bad bool) {
	switch res {
	case "already":
		return "Телефон уже разблокирован", false
	case "done":
		return "Готово: телефон разблокирован", false
	case "nopin":
		return "Блокировка не задана: выполнены пробуждение и свайп (Настройки → Блокировка телефона)", false
	case "denied":
		return "Телефон не принимает ввод с компьютера. На Xiaomi/HyperOS включите «Отладка по USB (Настройки безопасности)» в разделе «Для разработчиков» и разрешите", true
	case "nonascii":
		return "Пароль содержит не латинские символы. Установите на телефон ADB Keyboard (com.android.adbkeyboard) или смените пароль на латиницу и цифры", true
	case "unsupported":
		return "Графический ключ сложной формы требует Android 12 и новее", true
	case "failed":
		return "Телефон остался заблокированным: проверьте PIN, пароль или ключ", true
	}
	return "", false
}

// ---------------------------------------------------------------- меню «Блокировка телефона»

// Способы разблокировки в меню.
const (
	modePIN = iota
	modePassword
	modePattern
	modeNone
)

type lockDraft struct {
	mode int
	pin  string
	pass string
	n    int    // размер сетки (3..6)
	pat  string // нарисованный ключ: номера ячеек через "-"
}

func modeOfType(t string) int {
	switch t {
	case lockPassword:
		return modePassword
	case lockPattern:
		return modePattern
	case lockNone:
		return modeNone
	}
	return modePIN
}

func (a *App) openPinPrompt(first bool) { a.openLockPrompt(first) }

func (a *App) openLockPrompt(first bool) {
	cur := a.conf.lock()
	st := &lockDraft{mode: modeOfType(cur.Type), n: 3}
	if first || cur.Type == lockNone {
		st.mode = modePIN
	}
	if cur.Type == lockPattern {
		st.n = cur.N
	}
	hasCur := cur.Type != lockNone

	dyn := func() []Row {
		rows := []Row{{Kind: rkSeg, Icon: "▸", Title: "Способ разблокировки", Sub: "Как открывается экран телефона",
			Opts: []string{"PIN", "Пароль", "Ключ", "Нет"},
			Get:  func() int { return st.mode },
			Set:  func(v int) { st.mode = clampI(v, 0, modeNone) }}}
		keep := ""
		if hasCur && modeOfType(cur.Type) == st.mode {
			keep = " Пусто — оставить прежний."
		}
		switch st.mode {
		case modePIN:
			rows = append(rows, Row{Kind: rkInput, Icon: "▸", Title: "PIN", Hint: "только цифры, от 4 до 16" + keep,
				Value: &st.pin, Mask: true, MaxLen: 16})
		case modePassword:
			rows = append(rows,
				Row{Kind: rkInput, Icon: "▸", Title: "Пароль", Hint: "буквы, цифры и символы" + keep, Value: &st.pass, Mask: true, MaxLen: 64},
				Row{Kind: rkInfo, Icon: "i", Title: "Не латиница", Tone: 2,
					Sub: "Кириллицу и другие символы вне латиницы телефон принимает только через ADB Keyboard (com.android.adbkeyboard)"})
		case modePattern:
			rows = append(rows, Row{Kind: rkSeg, Icon: "▦", Title: "Размер сетки", Sub: "Как в настройках блокировки телефона",
				Opts: []string{"3×3", "4×4", "5×5", "6×6"},
				Get:  func() int { return st.n - patternMinN },
				Set: func(v int) {
					if n := clampI(v, 0, 3) + patternMinN; n != st.n {
						st.n, st.pat = n, ""
					}
				}})
			if a.ipc != nil {
				rows = append(rows, Row{Kind: rkPattern, Icon: "✦", Title: "Нарисуйте ключ",
					Sub: "Зажмите кнопку мыши на первой точке и ведите по остальным. Минимум 4 точки." + keep,
					Value: &st.pat, MaxLen: st.n})
			} else {
				rows = append(rows, Row{Kind: rkInput, Icon: "✦", Title: "Ключ", Hint: "номера точек по строкам слева направо, например 1-2-3-6-9" + keep,
					Value: &st.pat, MaxLen: 60})
			}
			rows = append(rows, Row{Kind: rkButton, Icon: "↺", Title: "Стереть ключ", Sub: "Нарисовать заново", BtnText: "Стереть",
				Act: func() { st.pat = "" }})
		case modeNone:
			rows = append(rows, Row{Kind: rkInfo, Icon: "i", Title: "Без блокировки",
				Sub: "Телефон будет только просыпаться и смахивать экран блокировки"})
		}
		rows = append(rows, Row{Kind: rkButton, Icon: "►", Title: "Сохранить", Sub: "Секрет хранится зашифрованным (Windows DPAPI)",
			BtnText: "Сохранить", Act: func() { a.saveLock(first, st, cur) }})
		return rows
	}
	p := &Prompt{
		Title: "Блокировка телефона",
		Lines: []string{"Нужна только для авто-разблокировки экрана. Всё хранится зашифрованным и открывается только вашей учётной записью Windows."},
		Dyn:   dyn,
		Variant: func() string {
			return fmt.Sprintf("%d|%d", st.mode, st.n)
		},
		Back: func() { a.finishSetup(first) },
		Extra: []Row{{Kind: rkButton, Icon: "►", Title: "Пропустить", Sub: "Ничего не менять",
			BtnText: "Пропустить", Act: func() { a.finishSetup(first) }}},
	}
	a.openPrompt(p)
}

// saveLock проверяет введённое и сохраняет блокировку. Ошибки показываются подсказкой, меню остаётся открытым.
func (a *App) saveLock(first bool, st *lockDraft, cur Lock) {
	typ, secret := lockNone, ""
	sameKept := false // пусто и тип не менялся: оставляем прежнее
	switch st.mode {
	case modePIN:
		typ, secret = lockPIN, strings.TrimSpace(st.pin)
		if secret == "" {
			sameKept = cur.Type == lockPIN
			break
		}
		for _, r := range secret {
			if r < '0' || r > '9' {
				a.sayFor("PIN может состоять только из цифр", 5)
				return
			}
		}
		if len(secret) < 4 {
			a.sayFor("PIN должен быть не короче 4 цифр", 5)
			return
		}
	case modePassword:
		typ, secret = lockPassword, st.pass
		if secret == "" {
			sameKept = cur.Type == lockPassword
		}
	case modePattern:
		typ = lockPattern
		cells := parsePatternText(st.pat)
		if len(cells) == 0 {
			if cur.Type == lockPattern && cur.N == st.n {
				sameKept = true
				break
			}
			a.sayFor("Нарисуйте ключ: минимум 4 точки", 5)
			return
		}
		path, err := validatePattern(st.n, cells)
		if err != nil {
			a.sayFor("Ключ: "+err.Error(), 5)
			return
		}
		secret = encodePattern(st.n, path)
	}
	if !sameKept {
		if typ == lockNone {
			a.conf.PinEnc, a.conf.LockType = "", ""
		} else {
			if secret == "" {
				a.sayFor("Введите значение или выберите «Нет»", 5)
				return
			}
			enc, err := protectString(secret)
			if err != nil {
				a.sayFor("Не удалось зашифровать: "+err.Error(), 6)
				return
			}
			a.conf.PinEnc, a.conf.LockType = enc, typ
		}
		if err := saveConfig(a.conf); err != nil {
			a.sayFor("Не удалось сохранить config.json: "+err.Error(), 7)
			return
		}
		a.say("Блокировка сохранена")
	}
	a.finishSetup(first)
}
