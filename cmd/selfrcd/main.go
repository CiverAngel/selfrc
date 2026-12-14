// Command selfrcd is the SelfRC agent on the phone at home.
//
//	selfrcd run                  start the daemon (service.sh does this)
//	selfrcd status [--json]      show state
//	selfrcd login [--authkey K]  start Tailscale login (prints / opens the URL)
//	selfrcd logout               leave the tailnet
//	selfrcd passcode-reset       forget the access passcode and all logins
//	selfrcd set KEY VALUE        change a setting
//	selfrcd log [access|daemon]  recent log lines
//	selfrcd restart              restart the daemon
//	selfrcd action               what the module's action button runs
package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// Version is set at build time.
var Version = "dev"

const defaultDir = "/data/adb/selfrc"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var code int
	switch cmd {
	case "run":
		code = runDaemon(args)
	case "status", "login", "logout", "passcode-reset", "set", "log", "restart", "action", "start", "open-login":
		code = runCLI(cmd, args)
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
  selfrcd status [--json]        查看状态
  selfrcd login [--authkey KEY]  登录 Tailscale
  selfrcd logout                 退出 Tailscale
  selfrcd passcode-reset         重置访问口令
  selfrcd set KEY VALUE          修改设置（name hostname tier screen_off keep_awake idle_stop_sec）
  selfrcd log [access|daemon]    查看记录
  selfrcd restart                重启远控服务
  selfrcd run                    启动服务（开机脚本用）`)
}

// moduleDir is where the module is installed: <module>/bin/selfrcd.
func moduleDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "/data/adb/modules/selfrc"
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(filepath.Dir(exe))
}

func stateDir() string {
	if d := os.Getenv("SELFRC_DIR"); d != "" {
		return d
	}
	return defaultDir
}

func ctlPath(dir string) string { return filepath.Join(dir, "run", "ctl.sock") }
