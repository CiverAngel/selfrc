//go:build windows

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
)

// devListen is wired up only in builds with the selfrcdev tag; see dev.go.
var devListen func(fs *flag.FlagSet) *string

// runHost runs the engine in this console window, without a window of its
// own: for testing, and for setups that want no window at all.
func runHost(args []string) int {
	fs := flag.NewFlagSet("host", flag.ExitOnError)
	dir := fs.String("dir", userDir(), "state directory")
	var dev *string
	if devListen != nil {
		dev = devListen(fs)
	}
	_ = fs.Parse(args)
	o := engineOpts{dir: *dir, mode: "console", logw: os.Stderr}
	if dev != nil {
		o.dev = *dev
	}
	// One engine per computer (the loopback test build may run beside it).
	if o.dev == "" {
		release, ok := hostLock()
		if !ok {
			fmt.Fprintln(os.Stderr, "SelfRC 已经在这台电脑上运行了，不用再开一个。")
			return 1
		}
		defer release()
	}
	o.onYield = func() {
		fmt.Println("这台电脑已经安装了 SelfRC（系统服务在运行），这里停止，这个窗口可以关掉了。")
	}
	o.onLogin = func(u string) {
		if u != "" {
			fmt.Println("Tailscale 需要登录，用浏览器打开：" + u)
		} else {
			fmt.Println("已连上 Tailscale，别的设备可以控制这台电脑了。")
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	e, err := startEngine(ctx, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	<-e.ctx.Done()
	e.Stop()
	return 0
}
