package main

import (
	"bufio"
	"fmt"
	"os"
)

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "--restarted" {
			restarted = true
		}
	}
	// после самообновления старая копия держит мьютекс и ждёт новую, поэтому новая его не проверяет
	if !restarted && !acquireSingleInstance() {
		fmt.Println("Программа уже запущена в другом окне. Закройте её и запустите снова.")
		fmt.Print("Нажмите Enter для выхода...")
		bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(1)
	}
	// ЭТАП 5: Setup.exe, запущенный вне папки установки, сначала ставит программу
	if wantsInstaller(os.Args[1:], appDir()) {
		if code, handled := runInstaller(); handled {
			os.Exit(code)
		}
	}
	cleanupUpdateLeftovers()
	con, err := OpenConsole()
	if err != nil {
		fmt.Println("Не удалось подготовить консоль:", err)
		fmt.Println("Запустите программу в Windows Terminal или в обычном окне консоли Windows 10/11.")
		fmt.Print("Нажмите Enter для выхода...")
		bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(1)
	}
	defer func() {
		if r := recover(); r != nil {
			con.Close()
			fmt.Println("Ошибка программы:", r)
			fmt.Print("Нажмите Enter для выхода...")
			bufio.NewReader(os.Stdin).ReadString('\n')
			os.Exit(1)
		}
	}()
	app := NewApp(con)
	app.Run()
	con.Close()
	if restartExe != "" {
		fmt.Println(restartNote)
		os.Exit(runRestarted(restartExe))
	}
}
