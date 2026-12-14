package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"selfrc/internal/ctl"
	"selfrc/internal/device"
	"selfrc/internal/logx"
)

func runCLI(cmd string, args []string) int {
	sock := ctlPath(stateDir())
	call := func(c string, a map[string]string, timeout time.Duration) (json.RawMessage, error) {
		resp, err := ctl.Call(sock, ctl.Request{Cmd: c, Args: a}, timeout)
		if err != nil {
			return nil, err
		}
		if !resp.OK {
			return nil, errors.New(resp.Error)
		}
		return resp.Data, nil
	}
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "出错了："+err.Error())
		return 1
	}

	switch cmd {
	case "status":
		fs := flag.NewFlagSet("status", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "machine-readable output")
		_ = fs.Parse(args)
		data, err := call("status", nil, 15*time.Second)
		if *asJSON {
			if err != nil {
				b, _ := json.Marshal(map[string]any{"running": false, "error": err.Error()})
				fmt.Println(string(b))
				return 0
			}
			fmt.Println(string(data))
			return 0
		}
		if err != nil {
			return fail(err)
		}
		var s Status
		_ = json.Unmarshal(data, &s)
		printHuman(s)
		return 0

	case "login":
		fs := flag.NewFlagSet("login", flag.ExitOnError)
		key := fs.String("authkey", "", "Tailscale auth key; - reads it from stdin")
		open := fs.Bool("open", false, "open the login page in the phone's browser")
		_ = fs.Parse(args)
		if *key == "-" {
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			*key = strings.TrimSpace(line)
		}
		data, err := call("login", map[string]string{"authkey": *key}, 30*time.Second)
		if err != nil {
			return fail(err)
		}
		var inf struct {
			State   string `json:"state"`
			AuthURL string `json:"auth_url"`
		}
		_ = json.Unmarshal(data, &inf)
		switch {
		case inf.State == "Running":
			fmt.Println("已登录 Tailscale")
		case inf.AuthURL != "":
			fmt.Println("用浏览器打开这个网址登录 Tailscale：")
			fmt.Println(inf.AuthURL)
			if *open {
				_ = device.OpenURL(inf.AuthURL)
			}
		default:
			fmt.Println("正在登录，稍后用 selfrcd status 查看")
		}
		return 0

	case "open-login":
		if _, err := call("open-login", nil, 15*time.Second); err != nil {
			return fail(err)
		}
		fmt.Println("已在浏览器打开登录页")
		return 0

	case "logout", "passcode-reset", "restart":
		if _, err := call(cmd, nil, 20*time.Second); err != nil {
			return fail(err)
		}
		fmt.Println(map[string]string{
			"logout":         "已退出 Tailscale，这台手机从你的设备列表里移除了",
			"passcode-reset": "访问口令已清除，下次打开网址时重新设置",
			"restart":        "远控服务正在重启",
		}[cmd])
		return 0

	case "set":
		if len(args) != 2 {
			usage()
			return 2
		}
		if _, err := call("set", map[string]string{"key": args[0], "value": args[1]}, 10*time.Second); err != nil {
			return fail(err)
		}
		fmt.Println("已保存")
		return 0

	case "log":
		fs := flag.NewFlagSet("log", flag.ExitOnError)
		n := fs.Int("n", 50, "lines")
		asJSON := fs.Bool("json", false, "machine-readable output")
		_ = fs.Parse(args)
		which := "access"
		if fs.NArg() > 0 {
			which = fs.Arg(0)
		}
		data, err := call("log", map[string]string{"which": which, "n": fmt.Sprint(*n)}, 10*time.Second)
		if err != nil {
			if *asJSON {
				fmt.Println("[]")
				return 0
			}
			return fail(err)
		}
		if *asJSON {
			fmt.Println(string(data))
			return 0
		}
		if which == "daemon" {
			var lines []string
			_ = json.Unmarshal(data, &lines)
			fmt.Println(strings.Join(lines, "\n"))
			return 0
		}
		var entries []logx.Entry
		_ = json.Unmarshal(data, &entries)
		for _, e := range entries {
			fmt.Println(describe(e))
		}
		return 0

	case "start":
		if _, err := call("status", nil, 5*time.Second); err == nil {
			fmt.Println("远控服务已经在运行")
			return 0
		}
		if err := startDetached("/system/bin/sh", filepath.Join(moduleDir(), "service.sh")); err != nil {
			return fail(err)
		}
		fmt.Println("远控服务正在启动")
		return 0

	case "action":
		return action(call)
	}
	usage()
	return 2
}

// action is what Magisk's action button runs: show the state, start what
// is missing, and open the Tailscale login page when a login is needed.
func action(call func(string, map[string]string, time.Duration) (json.RawMessage, error)) int {
	data, err := call("status", nil, 15*time.Second)
	if errors.Is(err, ctl.ErrNotRunning) {
		fmt.Println("远控服务没在运行，正在启动…")
		if err := startDetached("/system/bin/sh", filepath.Join(moduleDir(), "service.sh")); err != nil {
			fmt.Println("启动失败：" + err.Error())
			return 1
		}
		for i := 0; i < 30 && err != nil; i++ {
			time.Sleep(time.Second)
			data, err = call("status", nil, 15*time.Second)
		}
	}
	if err != nil {
		fmt.Println("出错了：" + err.Error())
		return 1
	}
	var s Status
	_ = json.Unmarshal(data, &s)
	// Just started (or just installed), Tailscale is still connecting for a
	// few seconds. Wait for the real state, so a phone that needs a login
	// gets the login page right away.
	for i := 0; i < 15 && (s.Tailscale.State == "" || s.Tailscale.State == "NoState" || s.Tailscale.State == "Starting"); i++ {
		time.Sleep(time.Second)
		if d, err := call("status", nil, 15*time.Second); err == nil {
			_ = json.Unmarshal(d, &s)
		}
	}
	if s.Tailscale.State == "NeedsLogin" {
		if d, err := call("login", nil, 30*time.Second); err == nil {
			_ = json.Unmarshal(d, &s.Tailscale)
		}
		if s.Tailscale.AuthURL != "" {
			_ = device.OpenURL(s.Tailscale.AuthURL)
			fmt.Println("已在浏览器打开 Tailscale 登录页，登录完回来再点一次「操作」查看状态。")
			fmt.Println()
		}
	}
	printHuman(s)
	return 0
}

func printHuman(s Status) {
	fmt.Printf("SelfRC 远控被控端 %s\n\n", s.Version)
	ts := s.Tailscale
	switch ts.State {
	case "Running":
		fmt.Println("● 远控在线")
		if s.URL != "" {
			fmt.Println("  网址：" + s.URL)
		}
	case "NeedsLogin":
		fmt.Println("○ 还没登录 Tailscale")
		if ts.AuthURL != "" {
			fmt.Println("  登录网址：" + ts.AuthURL)
		}
	case "NeedsMachineAuth":
		fmt.Println("○ 等你在 Tailscale 管理后台批准这台设备")
	case "Dev":
		fmt.Println("● 调试模式（没有 Tailscale）")
	default:
		fmt.Println("○ 正在连接 Tailscale（" + ts.State + "）")
	}
	if ts.User != "" {
		fmt.Println("  账号：" + ts.User)
	}
	if ts.Hostname != "" {
		fmt.Printf("  设备名：%s  %s\n", ts.Hostname, strings.Join(ts.IPs, " "))
	}
	switch {
	case ts.ExpiryOff:
		fmt.Println("  登录有效期：已关闭过期")
	case !ts.KeyExpiry.IsZero():
		days := int(time.Until(ts.KeyExpiry).Hours() / 24)
		fmt.Printf("  登录有效期：%d 天后过期（建议在 Tailscale 管理后台关闭这台的密钥过期）\n", days)
	}
	fmt.Println()
	if s.PasscodeSet {
		fmt.Printf("访问口令：已设置（%d 个设备保持登录）\n", s.Sessions)
	} else {
		fmt.Println("访问口令：还没设置，第一次打开网址时设置")
	}
	if s.Video.Viewers > 0 {
		fmt.Printf("画面：%d 人在看 · %dp\n", s.Video.Viewers, s.Video.Tier)
	} else {
		fmt.Println("画面：没人在看")
	}
	if s.LastAccess != nil {
		fmt.Printf("上次连接：%s · %s\n", friendlyTime(s.LastAccess.Time), s.LastAccess.Node)
	}
	if s.Battery != nil {
		ch := ""
		if s.Battery.Charging {
			ch = " · 充电中"
		}
		fmt.Printf("电量：%d%%%s\n", s.Battery.Level, ch)
	}
	fmt.Printf("已运行：%s\n", (time.Duration(s.UptimeSec) * time.Second).String())
}

func friendlyTime(t time.Time) string {
	now := time.Now()
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return "今天 " + t.Format("15:04")
	case now.Sub(t) < 48*time.Hour && d2-d1 == 1:
		return "昨天 " + t.Format("15:04")
	}
	return t.Format("1月2日 15:04")
}

func describe(e logx.Entry) string {
	what := map[string]string{
		"setup": "设置口令", "login": "输入口令", "logout": "退出登录", "open": "开始控制",
		"close": "结束控制", "denied": "拒绝访问", "passcode-reset": "重置口令", "tailscale-logout": "退出 Tailscale",
	}[e.Kind]
	if what == "" {
		what = e.Kind
	}
	res := "成功"
	if !e.OK {
		res = "失败"
	}
	line := fmt.Sprintf("%s  %s  %s %s", friendlyTime(e.Time), e.Node, what, res)
	if e.Detail != "" {
		line += "（" + e.Detail + "）"
	}
	return line
}
