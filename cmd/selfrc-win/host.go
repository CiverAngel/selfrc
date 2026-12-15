//go:build windows

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"selfrc/internal/auth"
	"selfrc/internal/config"
	"selfrc/internal/desktop"
	"selfrc/internal/device"
	"selfrc/internal/logx"
	"selfrc/internal/node"
	"selfrc/internal/scrcpy"
	"selfrc/internal/stream"
	"selfrc/internal/web"
)

// devListen is wired up only in builds with the selfrcdev tag; see dev.go.
var devListen func(fs *flag.FlagSet) *string

// deskTiers are the quality levels for a computer screen, by short side.
// The picture is encoded on the CPU (Media Foundation's software H.264);
// frames only go out when the screen changes. The small ones run at 60
// frames a second (smooth on a phone), the big ones at 30. 2160 is "原画":
// the screen's own size (the picture is never made bigger than the screen).
var deskTiers = map[int]stream.Tier{
	360:  {Short: 360, BitRate: 900_000, FPS: 60},
	480:  {Short: 480, BitRate: 1_500_000, FPS: 60},
	720:  {Short: 720, BitRate: 3_000_000, FPS: 60},
	1080: {Short: 1080, BitRate: 5_000_000, FPS: 30},
	1440: {Short: 1440, BitRate: 8_000_000, FPS: 30},
	2160: {Short: 2160, BitRate: 12_000_000, FPS: 30},
}

// userDir is where a copy running as a normal user keeps its state.
func userDir() string {
	if d := os.Getenv("SELFRC_DIR"); d != "" {
		return d
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "SelfRC")
}

type host struct {
	dir  string
	logf func(string, ...any)
	cfg  *config.Store
	auth *auth.Store
	hub  *stream.Hub
	node *node.Node // nil in dev mode
}

func runHost(args []string) int {
	// Physical pixels everywhere: capture and mouse positions must agree.
	desktop.SetDPIAware()

	fs := flag.NewFlagSet("host", flag.ExitOnError)
	dir := fs.String("dir", userDir(), "state directory")
	var dev *string
	if devListen != nil {
		dev = devListen(fs)
	}
	_ = fs.Parse(args)
	// One SelfRC per computer (the loopback test build may run beside it).
	if (dev == nil || *dev == "") && !singleInstance() {
		fmt.Fprintln(os.Stderr, "SelfRC 已经在这台电脑上运行了，不用再开一个。")
		return 1
	}

	for _, sub := range []string{"", "logs", "auth", "net"} {
		if err := os.MkdirAll(filepath.Join(*dir, sub), 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	lockErr := lockDir(*dir)
	lf, err := logx.Open(filepath.Join(*dir, "logs", "selfrc.log"), 1<<20)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	logger := log.New(io.MultiWriter(lf, os.Stderr), "", log.LstdFlags)
	logf := logger.Printf
	logf("SelfRC %s host starting (pid %d)", Version, os.Getpid())
	if lockErr != nil {
		logf("could not restrict access to %s: %v", *dir, lockErr)
	}
	os.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")

	h := &host{dir: *dir, logf: logf}
	if h.cfg, err = config.OpenProfile(filepath.Join(*dir, "config.json"), config.Desktop); err != nil {
		logf("config: %v (using defaults)", err)
	}
	if h.auth, err = auth.Open(filepath.Join(*dir, "auth")); err != nil {
		logf("auth: %v", err)
		return 1
	}
	access, err := logx.OpenAccess(filepath.Join(*dir, "logs", "access.log"))
	if err != nil {
		logf("access log: %v", err)
		return 1
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	h.hub = stream.New(stream.Config{
		Tiers:      deskTiers,
		ScreenSize: primarySize,
		Defaults: func() (int, bool, time.Duration) {
			s := h.cfg.Get()
			return s.Tier, false, s.IdleStop()
		},
		Start: func(ctx context.Context, o scrcpy.Options) (stream.Session, error) {
			s, err := desktop.Start(ctx, desktop.Options{Display: -1, MaxSize: o.MaxSize, BitRate: o.BitRate, MaxFPS: o.MaxFPS, Logf: logf})
			if err != nil {
				return nil, err
			}
			return s, nil
		},
		Logf: logf,
	})
	go h.hub.Run(ctx)

	deps := web.Deps{
		Kind:       "desktop",
		Auth:       h.auth,
		Hub:        h.hub,
		DeviceName: h.displayName,
		Version:    Version,
		Defaults:   func() (int, bool) { return h.cfg.Get().Tier, false },
		Battery:    desktop.Battery,
		Logf:       logf,
		Audit: func(e web.Event) {
			access.Add(logx.Entry{Kind: e.Kind, Node: e.Node, User: e.User, IP: e.IP, OK: e.OK, Detail: e.Detail})
		},
	}

	var ln net.Listener
	if dev != nil && *dev != "" {
		if ln, err = devSetup(*dev, &deps); err != nil {
			logf("dev listener: %v", err)
			return 1
		}
		logf("DEV MODE: console on http://%s without Tailscale", *dev)
	} else {
		n, err := node.Start(ctx, node.Config{Dir: filepath.Join(*dir, "net"), Hostname: h.hostname(), Logf: logf})
		if err != nil {
			logf("%v", err)
			return 1
		}
		defer n.Close()
		h.node = n
		ln = n.Listener()
		deps.Identify, deps.HostAllowed, deps.Route = n.Identify, n.HostAllowed, n.Route
		go h.reportLogin(ctx)
	}

	srv, err := web.New(deps)
	if err != nil {
		logf("web: %v", err)
		return 1
	}
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("http: %v", err)
			cancel()
		}
	}()

	<-ctx.Done()
	logf("stopping")
	sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer scancel()
	_ = httpSrv.Shutdown(sctx)
	return 0
}

// primarySize is the primary monitor's size in pixels.
func primarySize() (int, int, error) {
	ds, err := desktop.Displays()
	if err != nil {
		return 0, 0, err
	}
	for _, d := range ds {
		if d.Primary {
			return d.W, d.H, nil
		}
	}
	if len(ds) > 0 {
		return ds[0].W, ds[0].H, nil
	}
	return 0, 0, errors.New("没有找到显示器")
}

func computerName() string {
	if n, err := os.Hostname(); err == nil && n != "" {
		return n
	}
	return "windows"
}

func (h *host) displayName() string {
	if n := h.cfg.Get().Name; n != "" {
		return n
	}
	return computerName()
}

func (h *host) hostname() string {
	if n := h.cfg.Get().Hostname; n != "" {
		return n
	}
	return device.DefaultHostname(computerName())
}

// reportLogin prints the Tailscale login link while one is needed.
// title is how the controller apps show a host name:
// "selfrc-desktop-study" -> "Desktop Study" (controller/core.Title).
func title(host string) string {
	words := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(host, "selfrc-"), "-", " "))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	if len(words) == 0 {
		return host
	}
	return strings.Join(words, " ")
}

func (h *host) reportLogin(ctx context.Context) {
	shown := ""
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		inf := h.node.Info(ctx)
		if inf.State == "NeedsLogin" && inf.AuthURL != "" && inf.AuthURL != shown {
			shown = inf.AuthURL
			h.logf("Tailscale 需要登录，用浏览器打开：%s", inf.AuthURL)
			if clicked {
				if err := openURL(inf.AuthURL); err == nil {
					fmt.Println("已经在浏览器里打开了登录页：用和手机上 SelfRC 相同的账号登录。")
				}
			}
		}
		if inf.State == "Running" && shown != "running" {
			shown = "running"
			h.logf("已连上 Tailscale：%s", h.node.URL())
			fmt.Printf("可以用了：手机上打开 SelfRC App，列表里点「%s」（第一次连要设一个口令）。\n", title(h.hostname()))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
