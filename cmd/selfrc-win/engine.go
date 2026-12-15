//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"selfrc/controller/core"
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

// deskTiers are the quality levels for a computer screen, by short side.
// The picture is encoded on the CPU (Media Foundation's software H.264);
// frames only go out when the screen changes. All run at up to 60 frames a
// second (user, 2026-12-15: "你咋不开放60帧"); a slower CPU simply sends
// fewer. Measured on a Ryzen 7 7735H with every pixel changing every frame
// (go test -tags manual -run TestEncodeCost ./internal/desktop): 1080p
// 8.9 ms, 1440p 15.8 ms, 原画 2560x1600 13.2 ms a frame. 2160 is "原画":
// the screen's own size (the picture is never made bigger than the screen).
var deskTiers = map[int]stream.Tier{
	360:  {Short: 360, BitRate: 900_000, FPS: 60},
	480:  {Short: 480, BitRate: 1_500_000, FPS: 60},
	720:  {Short: 720, BitRate: 3_000_000, FPS: 60},
	1080: {Short: 1080, BitRate: 6_000_000, FPS: 60},
	1440: {Short: 1440, BitRate: 9_000_000, FPS: 60},
	2160: {Short: 2160, BitRate: 12_000_000, FPS: 60},
}

// Where SelfRC keeps its state.
//   - Not installed (started from wherever the exe is): the user's own
//     %APPDATA%\SelfRC; it then stops when its window closes.
//   - Installed: the service runs it as SYSTEM with %ProgramData%\SelfRC,
//     so it also works at the lock screen and before anyone logs in.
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

func serviceDir() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "SelfRC")
}

// publicDir holds ui.json (the window's way in to the engine). For the
// service it must be readable by the people who log in to this computer;
// everything else in serviceDir is SYSTEM and Administrators only.
func publicDir(dir string) string { return filepath.Join(dir, "public") }

type engineOpts struct {
	dir     string
	dev     string    // loopback address: test build without Tailscale
	mode    string    // "app" (inside the window), "service" or "console"
	logw    io.Writer // also log here (console mode: the terminal)
	onLogin func(url string)
	api     *api   // the window's API in this process; nil: the engine makes its own
	onYield func() // the installed service took over (app and console modes)
}

// engine is the working part of SelfRC: the Tailscale node; the console
// other devices open to control this computer; the controller side (the
// user's other devices, through the same login); and the local API the
// window talks to.
type engine struct {
	opts   engineOpts
	dir    string
	logf   func(string, ...any)
	cfg    *config.Store
	auth   *auth.Store
	hub    *stream.Hub
	node   *node.Node // nil in dev mode
	api    *api
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

func startEngine(parent context.Context, o engineOpts) (*engine, error) {
	// Physical pixels everywhere: capture and mouse positions must agree.
	desktop.SetDPIAware()
	for _, sub := range []string{"", "logs", "auth", "net", "app"} {
		if err := os.MkdirAll(filepath.Join(o.dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	lockErr := lockDir(o.dir, false)
	lf, err := logx.Open(filepath.Join(o.dir, "logs", "selfrc.log"), 1<<20)
	if err != nil {
		return nil, err
	}
	var w io.Writer = lf
	if o.logw != nil {
		w = io.MultiWriter(lf, o.logw)
	}
	logf := log.New(w, "", log.LstdFlags).Printf
	logf("SelfRC %s starting (%s, pid %d)", Version, o.mode, os.Getpid())
	if lockErr != nil {
		logf("could not restrict access to %s: %v", o.dir, lockErr)
	}
	os.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")

	ctx, cancel := context.WithCancel(parent)
	e := &engine{opts: o, dir: o.dir, logf: logf, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	fail := func(err error) (*engine, error) {
		cancel()
		logf("%v", err)
		return nil, err
	}
	if e.cfg, err = config.OpenProfile(filepath.Join(o.dir, "config.json"), config.Desktop); err != nil {
		logf("config: %v (using defaults)", err)
	}
	if e.auth, err = auth.Open(filepath.Join(o.dir, "auth")); err != nil {
		return fail(fmt.Errorf("auth: %w", err))
	}
	access, err := logx.OpenAccess(filepath.Join(o.dir, "logs", "access.log"))
	if err != nil {
		return fail(fmt.Errorf("access log: %w", err))
	}

	e.hub = stream.New(stream.Config{
		Tiers:      deskTiers,
		ScreenSize: primarySize,
		Defaults: func() (int, bool, time.Duration) {
			s := e.cfg.Get()
			return s.Tier, false, s.IdleStop()
		},
		Start: func(ctx context.Context, so scrcpy.Options) (stream.Session, error) {
			s, err := desktop.Start(ctx, desktop.Options{Display: -1, MaxSize: so.MaxSize, BitRate: so.BitRate, MaxFPS: so.MaxFPS, Logf: logf})
			if err != nil {
				return nil, err
			}
			return s, nil
		},
		Logf: logf,
	})
	go e.hub.Run(ctx)

	deps := web.Deps{
		Kind:       "desktop",
		Auth:       e.auth,
		Hub:        e.hub,
		DeviceName: e.displayName,
		Version:    Version,
		Defaults:   func() (int, bool) { return e.cfg.Get().Tier, false },
		Battery:    desktop.Battery,
		Logf:       logf,
		Audit: func(ev web.Event) {
			access.Add(logx.Entry{Kind: ev.Kind, Node: ev.Node, User: ev.User, IP: ev.IP, OK: ev.OK, Detail: ev.Detail})
		},
	}

	var ln net.Listener
	if o.dev != "" {
		if ln, err = devSetup(o.dev, &deps); err != nil {
			return fail(fmt.Errorf("dev listener: %w", err))
		}
		logf("DEV MODE: console on http://%s without Tailscale", o.dev)
	} else {
		n, err := node.Start(ctx, node.Config{Dir: filepath.Join(o.dir, "net"), Hostname: e.hostname(), Logf: logf})
		if err != nil {
			return fail(err)
		}
		e.node = n
		ln = n.Listener()
		deps.Identify, deps.HostAllowed, deps.Route = n.Identify, n.HostAllowed, n.Route
		if err := core.Attach(n.Server(), filepath.Join(o.dir, "app")); err != nil {
			n.Close()
			return fail(fmt.Errorf("controller: %w", err))
		}
		go e.watchLogin(ctx)
	}

	srv, err := web.New(deps)
	if err != nil {
		e.closeNode()
		return fail(fmt.Errorf("web: %w", err))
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

	ownAPI := o.api == nil
	if ownAPI {
		if e.api, err = newAPI(); err != nil {
			e.closeNode()
			return fail(fmt.Errorf("window API: %w", err))
		}
	} else {
		e.api = o.api
	}
	if err := e.api.attach(e); err != nil {
		if ownAPI {
			e.api.close()
		}
		e.closeNode()
		return fail(fmt.Errorf("window API: %w", err))
	}

	// The loopback test build runs beside the service; it does not step aside.
	if (o.mode == "app" || o.mode == "console") && o.dev == "" {
		go e.yieldToService(ctx)
	}

	go func() {
		<-ctx.Done()
		logf("stopping")
		sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = httpSrv.Shutdown(sctx)
		scancel()
		if ownAPI {
			e.api.close()
		} else {
			e.api.detach(e)
		}
		core.Stop()
		e.closeNode()
		close(e.done)
	}()
	return e, nil
}

// yieldToService stops this engine once SelfRC is installed and its
// service runs: only one engine can share the computer, and the service's
// one must win (else it starts, finds this one, and gives up, over and
// over — the window then waits for it forever).
func (e *engine) yieldToService(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if serviceState() != "running" {
			continue
		}
		e.logf("SelfRC is installed and its service runs: handing over to it")
		if e.opts.onYield != nil {
			e.opts.onYield()
		}
		e.cancel()
		return
	}
}

// Stop shuts everything down and waits until it is done.
func (e *engine) Stop() {
	e.cancel()
	<-e.done
}

func (e *engine) closeNode() {
	if e.node != nil {
		e.node.Close()
	}
}

// watchLogin reports the Tailscale login link while one is needed.
func (e *engine) watchLogin(ctx context.Context) {
	shown := ""
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		inf := e.node.Info(ctx)
		if inf.State == "NeedsLogin" && inf.AuthURL != "" && inf.AuthURL != shown {
			shown = inf.AuthURL
			e.logf("Tailscale needs a login: %s", inf.AuthURL)
			if e.opts.onLogin != nil {
				e.opts.onLogin(inf.AuthURL)
			}
		}
		if inf.State == "Running" && shown != "running" {
			shown = "running"
			e.logf("on Tailscale as %s", e.node.URL())
			if e.opts.onLogin != nil {
				e.opts.onLogin("")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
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

func (e *engine) displayName() string {
	if n := e.cfg.Get().Name; n != "" {
		return n
	}
	return computerName()
}

func (e *engine) hostname() string {
	if n := e.cfg.Get().Hostname; n != "" {
		return n
	}
	return device.DefaultHostname(computerName())
}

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
