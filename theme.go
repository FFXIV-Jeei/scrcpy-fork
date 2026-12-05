package main

type namedColor struct {
	Name string
	C    RGB
}

var accents = []namedColor{
	{"Синий", RGB{76, 154, 255}},
	{"Бирюзовый", RGB{35, 209, 176}},
	{"Фиолетовый", RGB{155, 120, 255}},
	{"Зелёный", RGB{60, 220, 130}},
	{"Розовый", RGB{255, 90, 160}},
	{"Оранжевый", RGB{255, 150, 50}},
}

type bgTheme struct {
	Name        string
	Top, Bottom RGB
}

var backgrounds = []bgTheme{
	{"Ночь", RGB{8, 16, 34}, RGB{12, 30, 62}},
	{"Глубина", RGB{4, 9, 22}, RGB{6, 16, 40}},
	{"Чёрный", RGB{0, 0, 0}, RGB{4, 6, 10}},
}

var fpsOptions = []int{15, 20, 30, 60}

var (
	colText     = RGB{235, 240, 250}
	colDim      = RGB{130, 142, 168}
	colCard     = RGB{18, 26, 48}
	colBorder   = RGB{44, 58, 92}
	colTrackOff = RGB{58, 64, 84}
	colKnob     = RGB{238, 242, 250}
	colSegBg    = RGB{30, 38, 62}
	colChip     = RGB{24, 34, 62}
	colDark     = RGB{8, 14, 28}
	colGreen    = RGB{60, 220, 130}
	colWarn     = RGB{255, 200, 70}
	colBad      = RGB{255, 90, 90}
)
