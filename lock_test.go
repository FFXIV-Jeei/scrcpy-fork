package main

import (
	"reflect"
	"testing"
)

func TestFillPattern(t *testing.T) {
	// 1-3 в сетке 3x3 проходит через 2
	if got := fillPattern(3, []int{1, 3, 9, 7}); !reflect.DeepEqual(got, []int{1, 2, 3, 6, 9, 8, 7}) {
		t.Errorf("fillPattern 3x3: %v", got)
	}
	// 1-9 по диагонали проходит через 5
	if got := fillPattern(3, []int{1, 9}); !reflect.DeepEqual(got, []int{1, 5, 9}) {
		t.Errorf("диагональ: %v", got)
	}
	// в сетке 4x4 от 1 до 4 проходят 2 и 3
	if got := fillPattern(4, []int{1, 4}); !reflect.DeepEqual(got, []int{1, 2, 3, 4}) {
		t.Errorf("4x4: %v", got)
	}
	// повторы и неверные номера отбрасываются
	if got := fillPattern(3, []int{1, 1, 99, 2, 0, 5}); !reflect.DeepEqual(got, []int{1, 2, 5}) {
		t.Errorf("повторы: %v", got)
	}
	// ход конём ничего не добавляет
	if got := fillPattern(3, []int{1, 8}); !reflect.DeepEqual(got, []int{1, 8}) {
		t.Errorf("ход конём: %v", got)
	}
}

func TestPatternEncoding(t *testing.T) {
	s := encodePattern(4, []int{1, 2, 3, 7, 12})
	n, cells, ok := decodePattern(s)
	if !ok || n != 4 || !reflect.DeepEqual(cells, []int{1, 2, 3, 7, 12}) {
		t.Fatalf("decode(%q) = %d %v %v", s, n, cells, ok)
	}
	for _, bad := range []string{"", "1,2,3,4", "2:1,2,3,4", "7:1,2,3,4", "3:1,2,3", "3:1,2,3,10", "x:1,2,3,4"} {
		if _, _, ok := decodePattern(bad); ok {
			t.Errorf("%q не должен разбираться", bad)
		}
	}
}

func TestParsePatternText(t *testing.T) {
	for _, in := range []string{"1-2-3-6", "1,2,3,6", "1 2 3 6", " 1 - 2 - 3 - 6 "} {
		if got := parsePatternText(in); !reflect.DeepEqual(got, []int{1, 2, 3, 6}) {
			t.Errorf("%q -> %v", in, got)
		}
	}
}

func TestValidatePattern(t *testing.T) {
	if _, err := validatePattern(3, []int{1, 2, 3}); err == nil {
		t.Error("3 точки - мало")
	}
	// две точки, но между ними промежуточные: 1-9 даёт 1-5-9, всё равно 3 точки
	if _, err := validatePattern(3, []int{1, 9}); err == nil {
		t.Error("1-5-9 - всего 3 точки")
	}
	// 1-3-7: между 1 и 3 лежит 2, между 3 и 7 лежит 5, итого 1-2-3-5-7
	if path, err := validatePattern(3, []int{1, 3, 7}); err != nil || !reflect.DeepEqual(path, []int{1, 2, 3, 5, 7}) {
		t.Errorf("1-3-7: %v %v", path, err)
	}
	if _, err := validatePattern(2, []int{1, 2, 3, 4}); err == nil {
		t.Error("сетка 2x2 не бывает")
	}
	if _, err := validatePattern(7, []int{1, 2, 3, 4}); err == nil {
		t.Error("сетка 7x7 не поддерживается")
	}
}

func TestPatternPoints(t *testing.T) {
	// сетка 3x3 в прямоугольнике 0,0 - 300,300: центры ячеек 50, 150, 250
	pts := patternPoints([]int{0, 0, 300, 300}, 3, []int{1, 5, 9})
	want := [][2]int{{50, 50}, {150, 150}, {250, 250}}
	if !reflect.DeepEqual(pts, want) {
		t.Errorf("patternPoints: %v", pts)
	}
	pts = patternPoints([]int{100, 200, 700, 800}, 6, []int{1, 36})
	if pts[0] != [2]int{150, 250} || pts[1] != [2]int{650, 750} {
		t.Errorf("6x6: %v", pts)
	}
}

func TestCollinear(t *testing.T) {
	if !isCollinear([][2]int{{0, 0}, {10, 10}, {20, 20}}) {
		t.Error("диагональ - одна прямая")
	}
	if isCollinear([][2]int{{0, 0}, {10, 0}, {10, 10}}) {
		t.Error("угол - не прямая")
	}
}

func TestDefaultPatternBox(t *testing.T) {
	b := defaultPatternBox(1080, 2400)
	if len(b) != 4 || b[2] <= b[0] || b[3] <= b[1] {
		t.Errorf("box: %v", b)
	}
}

func TestShellHelpers(t *testing.T) {
	if got := shQuote("it's"); got != `'it'\''s'` {
		t.Errorf("shQuote: %s", got)
	}
	if !isPlainASCII("Pa$$w0rd !") || isPlainASCII("пароль1") || isPlainASCII("") {
		t.Error("isPlainASCII")
	}
	if !injectDenied("java.lang.SecurityException: Injecting input events requires INJECT_EVENTS") || injectDenied("") {
		t.Error("injectDenied")
	}
}

func TestLockBoundsRegexp(t *testing.T) {
	xml := `<hierarchy rotation="0"><node index="0" text="" resource-id="com.android.systemui:id/lockPatternView" class="android.view.View" package="com.android.systemui" bounds="[90,1180][990,2080]"/></hierarchy>`
	m := reLockBounds.FindStringSubmatch(xml)
	if m == nil || m[1] != "90" || m[2] != "1180" || m[3] != "990" || m[4] != "2080" {
		t.Errorf("bounds: %v", m)
	}
	if reLockBounds.FindStringSubmatch(`<hierarchy><node resource-id="x" bounds="[0,0][10,10]"/></hierarchy>`) != nil {
		t.Error("чужой узел не должен находиться")
	}
}

func TestUnlockMessage(t *testing.T) {
	for _, r := range []string{"denied", "nonascii", "unsupported", "failed"} {
		if m, bad := unlockMessage(r); m == "" || !bad {
			t.Errorf("%s: %q %v", r, m, bad)
		}
	}
	if m, bad := unlockMessage("done"); m == "" || bad {
		t.Errorf("done: %q %v", m, bad)
	}
	if m, _ := unlockMessage("cancel"); m != "" {
		t.Errorf("cancel не должен показывать текст: %q", m)
	}
}

func TestModeOfType(t *testing.T) {
	if modeOfType("") != modeNone || modeOfType(lockPIN) != modePIN || modeOfType(lockPassword) != modePassword || modeOfType(lockPattern) != modePattern {
		t.Error("modeOfType")
	}
}
