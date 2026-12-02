package main

import (
	"bufio"
	"fmt"
	"os"
)

func main() {
	if !acquireSingleInstance() {
		fmt.Println("Программа уже запущена в другом окне. Закройте её и запустите снова.")
		fmt.Print("Нажмите Enter для выхода...")
		bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(1)
	}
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
}
