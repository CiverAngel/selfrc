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
	"strconv"
	"syscall"
	"time"

	"selfrc/internal/auth"
	"selfrc/internal/config"
	"selfrc/internal/ctl"
	"selfrc/internal/device"
	"selfrc/internal/logx"
	"selfrc/internal/node"
	"selfrc/internal/stream"
	"selfrc/internal/web"
)

// devListen is wired up only in builds with the selfrcdev tag; see dev.go.
var devListen func(fs *flag.FlagSet) *string

type daemon struct {
	dir     string
	module  string
	logf    func(string, ...any)
	cfg     *config.Store
	auth    *auth.Store
	hub     *stream.Hub
	node    *node.Node // nil in dev mode
	access  *logx.Access
	started time.Time
	wake    bool
	dev     bool
	restart chan struct{}
}

func runDaemon(args []string) int {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	dir := fs.String("dir", stateDir(), "state directory")
	module := fs.String("module", moduleDir(), "module directory")
	var dev *string
	if devListen != nil {
		dev = devListen(fs)
	}
	_ = fs.Parse(args)

	for _, sub := range []string{"", "run", "logs", "auth", "tailscale"} {
		if err := os.MkdirAll(filepath.Join(*dir, sub), 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	_ = os.Chmod(*dir, 0o700)

	unlock, err := lockFile(filepath.Join(*dir, "run", "selfrcd.lock"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "selfrcd is already running")
		return 0
	}
	defer unlock()

	lf, err := logx.Open(filepath.Join(*dir, "logs", "selfrcd.log"), 1<<20)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// Only the file: the supervisor keeps stderr for crashes.
	logger := log.New(lf, "", log.LstdFlags)
	logf := logger.Printf
	logf("selfrcd %s starting (pid %d)", Version, os.Getpid())

	// Tailscale must not upload logs from this phone.
	os.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")
	// Phone modem drivers (seen on MediaTek ccmni) drop batched UDP sends
	// (GSO): ping got through but TCP inside the tunnel crawled at ~3 KB/s.
	// Our rates are tiny, so send packets one by one.
	os.Setenv("TS_DEBUG_DISABLE_UDP_GSO", "true")
	os.Setenv("TS_DEBUG_DISABLE_UDP_GRO", "true")
	if err := device.ProtectFromOOM(); err != nil {
		logf("oom protection: %v", err)
	}

	d := &daemon{dir: *dir, module: *module, logf: logf, started: time.Now(), restart: make(chan struct{}, 1)}
	if d.cfg, err = config.Open(filepath.Join(*dir, "config.json")); err != nil {
		logf("config: %v (using defaults)", err)
	}
	if d.auth, err = auth.Open(filepath.Join(*dir, "auth")); err != nil {
		logf("auth: %v", err)
		return 1
	}
	if d.access, err = logx.OpenAccess(filepath.Join(*dir, "logs", "access.log")); err != nil {
		logf("access log: %v", err)
		return 1
	}
	d.setWakeLock(d.cfg.Get().KeepAwake)
	defer d.setWakeLock(false)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()

	d.hub = stream.New(stream.Config{
		Jar:        filepath.Join(*module, "scrcpy-server.jar"),
		RunDir:     filepath.Join(*dir, "run"),
		LogPath:    filepath.Join(*dir, "logs", "scrcpy.log"),
		ScreenSize: device.ScreenSize,
		Defaults: func() (int, bool, time.Duration) {
			s := d.cfg.Get()
			return s.Tier, s.ScreenOff, s.IdleStop()
		},
		Logf: logf,
	})
	go d.hub.Run(ctx)

	deps := web.Deps{
		Auth:       d.auth,
		Hub:        d.hub,
		DeviceName: d.displayName,
		Version:    Version,
		Defaults: func() (int, bool) {
			s := d.cfg.Get()
			return s.Tier, s.ScreenOff
		},
		Battery: device.Battery,
		Unlock:  device.Unlock,
		Logf:    logf,
		Audit: func(e web.Event) {
			d.access.Add(logx.Entry{Kind: e.Kind, Node: e.Node, User: e.User, IP: e.IP, OK: e.OK, Detail: e.Detail})
		},
	}

	var ln net.Listener
	if dev != nil && *dev != "" {
		d.dev = true
		if ln, err = devSetup(*dev, &deps); err != nil {
			logf("dev listener: %v", err)
			return 1
		}
		logf("DEV MODE: console on %s without Tailscale", *dev)
	} else {
		// `touch <dir>/tslog` (and restart) to see Tailscale's own log too.
		_, dbgErr := os.Stat(filepath.Join(*dir, "tslog"))
		n, err := node.Start(ctx, node.Config{Dir: filepath.Join(*dir, "tailscale"), Hostname: d.hostname(), Logf: logf, Debug: dbgErr == nil})
		if err != nil {
			logf("%v", err)
			return 1
		}
		defer n.Close()
		d.node = n
		ln = n.Listener()
		deps.Identify, deps.HostAllowed, deps.Route = n.Identify, n.HostAllowed, n.Route
		go d.watchLogin(ctx)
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
	go func() {
		if err := ctl.Serve(ctx, ctlPath(*dir), d.handleCtl); err != nil {
			logf("control socket: %v", err)
		}
	}()

	select {
	case <-ctx.Done():
		logf("stopping")
	case <-d.restart:
		logf("restarting on request")
	}
	sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer scancel()
	_ = httpSrv.Shutdown(sctx)
	cancel()
	return 0
}

func (d *daemon) setWakeLock(on bool) {
	if on == d.wake {
		return
	}
	if err := device.HoldWakeLock(on); err != nil {
		d.logf("wake lock: %v", err)
		return
	}
	d.wake = on
}

func (d *daemon) displayName() string {
	if n := d.cfg.Get().Name; n != "" {
		return n
	}
	return device.Model()
}

func (d *daemon) hostname() string {
	if h := d.cfg.Get().Hostname; h != "" {
		return h
	}
	return device.DefaultHostname(device.Model())
}

// watchLogin posts a notification while Tailscale waits for a login, so a
// phone that lost its login is noticed even without opening the module page.
func (d *daemon) watchLogin(ctx context.Context) {
	notified := ""
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		inf := d.node.Info(ctx)
		if inf.State == "NeedsLogin" && inf.AuthURL != "" && inf.AuthURL != notified {
			notified = inf.AuthURL
			d.logf("tailscale needs login")
			device.Notify("selfrc", "SelfRC 需要登录 Tailscale", "在 SelfRC 的模块页面、「操作」按钮或被控端 App 里登录；狐狸面具重新装一次模块也会打开登录页。")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Status is what `selfrcd status --json` prints and the module page reads.
type Status struct {
	Running     bool            `json:"running"`
	Version     string          `json:"version"`
	PID         int             `json:"pid"`
	UptimeSec   int64           `json:"uptime_sec"`
	Dev         bool            `json:"dev,omitempty"`
	Name        string          `json:"name"`
	URL         string          `json:"url,omitempty"`
	Tailscale   node.Info       `json:"tailscale"`
	Settings    config.Settings `json:"settings"`
	Video       stream.Stats    `json:"video"`
	Battery     *Battery        `json:"battery,omitempty"`
	PasscodeSet bool            `json:"passcode_set"`
	Sessions    int             `json:"sessions"`
	LastAccess  *logx.Entry     `json:"last_access,omitempty"`
	WakeLock    bool            `json:"wake_lock"`
}

// Battery is part of Status.
type Battery struct {
	Level    int  `json:"level"`
	Charging bool `json:"charging"`
}

func (d *daemon) status(ctx context.Context) Status {
	s := Status{
		Running: true, Version: Version, PID: os.Getpid(), UptimeSec: int64(time.Since(d.started).Seconds()),
		Dev: d.dev, Name: d.displayName(), Settings: d.cfg.Get(), Video: d.hub.Stats(),
		PasscodeSet: d.auth.HasPasscode(), Sessions: d.auth.SessionCount(),
		LastAccess: d.access.Last(), WakeLock: d.wake,
	}
	if lvl, ch, ok := device.Battery(); ok {
		s.Battery = &Battery{Level: lvl, Charging: ch}
	}
	if d.node != nil {
		s.Tailscale = d.node.Info(ctx)
		s.URL = d.node.URL()
	} else {
		s.Tailscale = node.Info{State: "Dev", Hostname: d.hostname()}
	}
	return s
}

func (d *daemon) handleCtl(ctx context.Context, req ctl.Request) (any, error) {
	switch req.Cmd {
	case "status":
		return d.status(ctx), nil
	case "login":
		if d.node == nil {
			return nil, errors.New("调试模式没有 Tailscale")
		}
		if err := d.node.Login(ctx, req.Args["authkey"]); err != nil {
			return nil, err
		}
		// Give control a moment to hand out the login URL.
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			inf := d.node.Info(ctx)
			if inf.AuthURL != "" || inf.State == "Running" {
				return inf, nil
			}
			time.Sleep(500 * time.Millisecond)
		}
		return d.node.Info(ctx), nil
	case "open-login":
		if d.node == nil {
			return nil, errors.New("调试模式没有 Tailscale")
		}
		inf := d.node.Info(ctx)
		if inf.AuthURL == "" {
			return nil, errors.New("现在不需要登录")
		}
		return inf, device.OpenURL(inf.AuthURL)
	case "logout":
		if d.node == nil {
			return nil, errors.New("调试模式没有 Tailscale")
		}
		d.access.Add(logx.Entry{Kind: "tailscale-logout", OK: true, Detail: "from phone"})
		return nil, d.node.Logout(ctx)
	case "passcode-reset":
		d.access.Add(logx.Entry{Kind: "passcode-reset", OK: true, Detail: "from phone"})
		return nil, d.auth.Reset()
	case "set":
		key, val := req.Args["key"], req.Args["value"]
		if err := d.cfg.Set(key, val); err != nil {
			return nil, err
		}
		if key == "keep_awake" {
			d.setWakeLock(d.cfg.Get().KeepAwake)
		}
		return d.cfg.Get(), nil
	case "log":
		n, _ := strconv.Atoi(req.Args["n"])
		if n <= 0 || n > 500 {
			n = 100
		}
		if req.Args["which"] == "daemon" {
			return logx.Tail(filepath.Join(d.dir, "logs", "selfrcd.log"), n), nil
		}
		return d.access.Recent(n), nil
	case "restart":
		// Answer first, then go down; the supervisor starts a new daemon.
		time.AfterFunc(300*time.Millisecond, func() {
			select {
			case d.restart <- struct{}{}:
			default:
			}
		})
		return nil, nil
	}
	return nil, fmt.Errorf("unknown command %q", req.Cmd)
}
