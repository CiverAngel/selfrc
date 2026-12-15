//go:build windows

// Command selfrc-win is SelfRC for Windows: one program that lets this
// computer be controlled (from a phone, a browser or another computer) and,
// later, controls other devices itself.
//
//	SelfRC.exe                    double-clicked: share this computer, open the login page if needed
//	SelfRC.exe host [-dir D]      share this computer (in this window, for now)
//	SelfRC.exe version
package main

import (
	"bufio"
	"fmt"
	"os"
)

// Version is set at build time.
var Version = "dev"

// clicked is true when the program was started without a command, which is
// what a double-click does: then it opens the Tailscale login page by
// itself and keeps its window open after an error so it can be read.
var clicked bool

func main() {
	if len(os.Args) < 2 {
		clicked = true
		fmt.Println("SelfRC 正在启动。这个窗口开着，别的设备就能控制这台电脑；关掉窗口就停止。")
		code := runHost(nil)
		if code != 0 {
			fmt.Println("\n按回车键关闭这个窗口。")
			bufio.NewReader(os.Stdin).ReadString('\n')
		}
		os.Exit(code)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var code int
	switch cmd {
	case "host":
		code = runHost(args)
	case "version", "--version", "-v":
		fmt.Println(Version)
	default:
		usage()
		code = 2
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprintln(os.Stderr, `用法：
  SelfRC.exe                    让别的设备控制这台电脑（双击就是这个）
  SelfRC.exe host [-dir 目录]   同上，可以指定数据目录
  SelfRC.exe version            版本号`)
}
