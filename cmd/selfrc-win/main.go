//go:build windows

// Command selfrc-win is SelfRC for Windows: one program that controls the
// user's phones and computers and lets this computer be controlled by them.
//
//	SelfRC.exe                    the window (double-click; Start menu)
//	SelfRC.exe host [-dir D]      share this computer from a terminal, no window
//	SelfRC.exe install            install (Program Files, service, Start menu)
//	SelfRC.exe uninstall          uninstall
//	SelfRC.exe version
//
// Used by the program itself: "service" (what Windows starts), "engine"
// (what the service starts in the console session), "view" (one device's
// window).
package main

import (
	"fmt"
	"os"
)

// Version is set at build time.
var Version = "dev"

func main() {
	if len(os.Args) < 2 {
		os.Exit(runApp())
	}
	cmd, args := os.Args[1], os.Args[2:]
	var code int
	switch cmd {
	case "host":
		attachConsole()
		code = runHost(args)
	case "install":
		code = runInstall(args)
	case "uninstall":
		code = runUninstall(args)
	case "service":
		code = runService()
	case "engine":
		code = runEngine(args)
	case "view":
		code = runView(args)
	case "version", "--version", "-v":
		attachConsole()
		fmt.Println(Version)
	default:
		attachConsole()
		usage()
		code = 2
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprintln(os.Stderr, `用法：
  SelfRC.exe                    打开 SelfRC（双击就是这个）
  SelfRC.exe host [-dir 目录]   不开窗口，在这个命令行里让别的设备控制这台电脑
  SelfRC.exe install            安装到这台电脑（开机自动运行，锁屏也能控制）
  SelfRC.exe uninstall          从这台电脑卸载
  SelfRC.exe version            版本号`)
}
