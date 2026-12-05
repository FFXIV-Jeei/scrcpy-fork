package main

import (
	"bufio"
	"fmt"
	"os"
	"time"
)

// fallbackReason: почему окно WPF не открылось (показывается подсказкой в консольном режиме).
var fallbackReason string

// consoleMode: интерфейс в консоли (--console или запасной вариант, если окно WPF не открылось).
var consoleMode bool

func waitEnter() {
	fmt.Print("Нажмите Enter для выхода...")
	bufio.NewReader(os.Stdin).ReadString('\n')
}

func main() {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "--restarted":
			restarted = true
		case "--console":
			consoleMode = true
		}
	}
	ok := true
	switch {
	case restarted && consoleMode:
		// после самообновления старая копия держит мьютекс и ждёт новую, поэтому новая его не проверяет
	case restarted:
		// в режиме окна старая копия сразу выходит, поэтому ждём, пока она отпустит мьютекс
		ok = acquireSingleInstanceWait(8 * time.Second)
	default:
		ok = acquireSingleInstance()
	}
	if !ok {
		// уже работает другая копия: просим её показать окно (она могла быть скрыта в трее)
		if !consoleMode && signalRunning() {
			os.Exit(0)
		}
		fmt.Println("Программа уже запущена в другом окне. Закройте её и запустите снова.")
		waitEnter()
		os.Exit(1)
	}
	// ЭТАП 5: Setup.exe, запущенный вне папки установки, сначала ставит программу
	if wantsInstaller(os.Args[1:], appDir()) {
		if code, handled := runInstaller(); handled {
			os.Exit(code)
		}
	}
	cleanupUpdateLeftovers()
	if consoleMode {
		os.Exit(runConsole())
	}
	os.Exit(runEngineMode())
}

// runConsole - прежний интерфейс в консоли (этапы 1-5).
func runConsole() int {
	con, err := OpenConsole()
	if err != nil {
		fmt.Println("Не удалось подготовить консоль:", err)
		fmt.Println("Запустите программу в Windows Terminal или в обычном окне консоли Windows 10/11.")
		waitEnter()
		return 1
	}
	defer func() {
		if r := recover(); r != nil {
			con.Close()
			fmt.Println("Ошибка программы:", r)
			waitEnter()
			os.Exit(1)
		}
	}()
	app := NewApp(con)
	if fallbackReason != "" {
		app.sayFor("Окно WPF не открылось: "+fallbackReason+". Журнал: %TEMP%\\scrcpy-fork-ui.log", 20)
	}
	app.Run()
	con.Close()
	if restartExe != "" {
		fmt.Println(restartNote)
		return runRestarted(restartExe)
	}
	return 0
}
