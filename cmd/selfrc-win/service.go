//go:build windows

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"selfrc/internal/desktop"
	"selfrc/internal/logx"
)

// The installed SelfRC runs as a Windows service. The service itself lives
// in session 0, which has no screen, so it starts the engine
// ("SelfRC.exe engine") as SYSTEM in the session someone uses (chooseSession:
// the one on the monitor, or a Remote Desktop one). As SYSTEM the engine can
// also see and work the lock screen and Windows' "allow changes" prompts.
// When that changes (switch user, Remote Desktop connects or goes away),
// the service moves the engine to the new session.

const svcName = "SelfRC"

// stopEvent tells the engine to stop (set by the service); sasEvent asks
// the service to press Ctrl+Alt+Del (only a service may: SendSAS).
const (
	stopEvent = `Global\SelfRC-engine-stop`
	sasEvent  = `Global\SelfRC-sas`
)

var procSendSAS = windows.NewLazySystemDLL("sas.dll").NewProc("SendSAS")

// serviceState is "none" (not installed), "running", "stopped" or
// "starting"; anyone may ask.
func serviceState() string {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "none"
	}
	defer windows.CloseServiceHandle(m)
	name, _ := windows.UTF16PtrFromString(svcName)
	s, err := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return "none"
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(s, &st); err != nil {
		return "none"
	}
	switch st.CurrentState {
	case windows.SERVICE_RUNNING:
		return "running"
	case windows.SERVICE_START_PENDING:
		return "starting"
	default:
		return "stopped"
	}
}

// runService is what Windows starts ("SelfRC.exe service").
func runService() int {
	if ok, _ := svc.IsWindowsService(); !ok {
		fmt.Fprintln(os.Stderr, "这个命令只给 Windows 服务用。")
		return 2
	}
	if err := svc.Run(svcName, &service{}); err != nil {
		return 1
	}
	return 0
}

type service struct{}

func (s *service) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	dir := serviceDir()
	os.MkdirAll(filepath.Join(dir, "logs"), 0o700)
	var w io.Writer = io.Discard
	if lf, err := logx.Open(filepath.Join(dir, "logs", "service.log"), 256<<10); err == nil {
		w = lf
	}
	logf := log.New(w, "", log.LstdFlags).Printf
	logf("service %s starting", Version)

	sup, err := newSupervisor(logf)
	if err != nil {
		logf("%v", err)
		return true, 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { sup.run(ctx); close(done) }()
	go sup.serveSAS(ctx)
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptSessionChange}
	for c := range req {
		switch c.Cmd {
		case svc.Interrogate:
			st <- c.CurrentStatus
		case svc.SessionChange:
			sup.poke()
		case svc.Stop, svc.Shutdown:
			st <- svc.Status{State: svc.StopPending, WaitHint: 10000}
			cancel()
			<-done
			logf("service stopped")
			return false, 0
		}
	}
	cancel()
	<-done
	return false, 0
}

// supervisor keeps one engine running in the console session.
type supervisor struct {
	logf  func(string, ...any)
	exe   string
	stop  windows.Handle // stopEvent
	pokes chan struct{}
}

func newSupervisor(logf func(string, ...any)) (*supervisor, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	name, _ := windows.UTF16PtrFromString(stopEvent)
	ev, err := windows.CreateEvent(nil, 1, 0, name) // manual reset, not set
	if err != nil {
		return nil, fmt.Errorf("stop event: %w", err)
	}
	return &supervisor{logf: logf, exe: exe, stop: ev, pokes: make(chan struct{}, 1)}, nil
}

// serveSAS presses Ctrl+Alt+Del whenever the engine asks.
func (s *supervisor) serveSAS(ctx context.Context) {
	name, _ := windows.UTF16PtrFromString(sasEvent)
	ev, err := windows.CreateEvent(nil, 0, 0, name) // auto reset
	if err != nil {
		s.logf("sas event: %v", err)
		return
	}
	defer windows.CloseHandle(ev)
	go func() { <-ctx.Done(); windows.SetEvent(ev) }()
	for {
		windows.WaitForSingleObject(ev, windows.INFINITE)
		if ctx.Err() != nil {
			return
		}
		if procSendSAS.Find() != nil {
			s.logf("Ctrl+Alt+Del: sas.dll missing")
			continue
		}
		procSendSAS.Call(0)
		s.logf("Ctrl+Alt+Del sent")
	}
}

// poke: the sessions changed (someone logged on or off, switched, …).
func (s *supervisor) poke() {
	select {
	case s.pokes <- struct{}{}:
	default:
	}
}

func (s *supervisor) run(ctx context.Context) {
	defer windows.CloseHandle(s.stop)
	backoff := time.Second
	for ctx.Err() == nil {
		sid := chooseSession()
		if sid == 0xFFFFFFFF { // nobody at the console for a moment (switching)
			s.wait(ctx, time.Second)
			continue
		}
		windows.ResetEvent(s.stop)
		p, err := s.spawn(sid)
		if err != nil {
			s.logf("start engine in session %d: %v", sid, err)
			s.wait(ctx, backoff)
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		s.logf("engine %d started in session %d", p.pid, sid)
		start := time.Now()
		reason := s.watch(ctx, p, sid)
		if reason == "exited" {
			var code uint32
			windows.GetExitCodeProcess(p.h, &code)
			reason = fmt.Sprintf("exited with code %d", code)
			if code == 3 {
				reason += " (another SelfRC on this computer holds the lock; it hands over within seconds)"
			}
		}
		s.logf("engine %d: %s", p.pid, reason)
		windows.CloseHandle(p.h)
		if strings.HasPrefix(reason, "exited") {
			if time.Since(start) > time.Minute {
				backoff = time.Second
			}
			s.wait(ctx, backoff)
			backoff = min(backoff*2, 30*time.Second)
		}
	}
}

type child struct {
	h   windows.Handle
	pid uint32
}

// watch waits until the engine exits, the console moves to another
// session, or the service stops; in the last two cases it stops the engine.
func (s *supervisor) watch(ctx context.Context, p child, sid uint32) string {
	exited := make(chan struct{})
	go func() {
		windows.WaitForSingleObject(p.h, windows.INFINITE)
		close(exited)
	}()
	for {
		select {
		case <-exited:
			return "exited"
		case <-s.pokes:
			if now := chooseSession(); now != sid && now != 0xFFFFFFFF {
				s.halt(p, exited)
				return fmt.Sprintf("moved to session %d", now)
			}
		case <-ctx.Done():
			s.halt(p, exited)
			return "stopped with the service"
		}
	}
}

// chooseSession picks the session to share: the one on the monitor when
// someone is logged in there; else one someone is using over Remote
// Desktop (a cloud PC reached with mstsc: its console only shows the
// sign-in screen); else the monitor's sign-in screen.
func chooseSession() uint32 {
	c := windows.WTSGetActiveConsoleSessionId()
	if c != 0xFFFFFFFF && hasUser(c) {
		return c
	}
	var infos *windows.WTS_SESSION_INFO
	var n uint32
	if windows.WTSEnumerateSessions(0, 0, 1, &infos, &n) == nil && infos != nil {
		defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(infos)))
		for _, si := range unsafe.Slice(infos, n) {
			if si.SessionID != 0 && si.State == windows.WTSActive && hasUser(si.SessionID) {
				return si.SessionID
			}
		}
	}
	return c
}

func hasUser(sid uint32) bool {
	var t windows.Token
	if windows.WTSQueryUserToken(sid, &t) != nil {
		return false
	}
	t.Close()
	return true
}

// halt asks the engine to stop and waits a little; then it ends it.
func (s *supervisor) halt(p child, exited <-chan struct{}) {
	windows.SetEvent(s.stop)
	select {
	case <-exited:
	case <-time.After(6 * time.Second):
		windows.TerminateProcess(p.h, 1)
		<-exited
	}
}

func (s *supervisor) wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-s.pokes:
	case <-time.After(d):
	}
}

// spawn starts "SelfRC.exe engine" as SYSTEM in session sid, on the
// session's interactive desktop.
func (s *supervisor) spawn(sid uint32) (child, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_DEFAULT|windows.TOKEN_ADJUST_SESSIONID, &tok); err != nil {
		return child{}, fmt.Errorf("token: %w", err)
	}
	defer tok.Close()
	var dup windows.Token
	if err := windows.DuplicateTokenEx(tok, windows.MAXIMUM_ALLOWED, nil, windows.SecurityIdentification, windows.TokenPrimary, &dup); err != nil {
		return child{}, fmt.Errorf("duplicate token: %w", err)
	}
	defer dup.Close()
	if err := windows.SetTokenInformation(dup, windows.TokenSessionId, (*byte)(unsafe.Pointer(&sid)), uint32(unsafe.Sizeof(sid))); err != nil {
		return child{}, fmt.Errorf("session: %w", err)
	}
	cmd := windows.EscapeArg(s.exe) + " engine -parent " + fmt.Sprint(os.Getpid())
	cl, _ := windows.UTF16PtrFromString(cmd)
	desk, _ := windows.UTF16PtrFromString(`winsta0\default`)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(s.exe))
	si := windows.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(dup, nil, cl, nil, nil, false,
		windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT, nil, dir, &si, &pi); err != nil {
		return child{}, err
	}
	windows.CloseHandle(pi.Thread)
	return child{h: pi.Process, pid: pi.ProcessId}, nil
}

// runEngine is "SelfRC.exe engine": the engine as the service starts it.
func runEngine(args []string) int {
	fs := flag.NewFlagSet("engine", flag.ExitOnError)
	parent := fs.Int("parent", 0, "the service's process id")
	_ = fs.Parse(args)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go waitForStop(*parent, cancel)
	desktop.SendSAS = askSAS
	release, ok := hostLock()
	if !ok {
		return 3
	}
	defer release()
	e, err := startEngine(ctx, engineOpts{dir: serviceDir(), mode: "service"})
	if err != nil {
		return 1
	}
	<-e.ctx.Done()
	e.Stop()
	return 0
}

// askSAS: the engine's Ctrl+Alt+Del, pressed by the service.
func askSAS() error {
	name, _ := windows.UTF16PtrFromString(sasEvent)
	ev, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return fmt.Errorf("Ctrl+Alt+Del 没发出去：%w", err)
	}
	defer windows.CloseHandle(ev)
	return windows.SetEvent(ev)
}

// waitForStop cancels when the service sets the stop event or goes away.
func waitForStop(parent int, cancel func()) {
	var hs []windows.Handle
	name, _ := windows.UTF16PtrFromString(stopEvent)
	if ev, err := windows.OpenEvent(windows.SYNCHRONIZE, false, name); err == nil {
		hs = append(hs, ev)
	}
	if parent > 0 {
		if p, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(parent)); err == nil {
			hs = append(hs, p)
		}
	}
	if len(hs) == 0 {
		return
	}
	windows.WaitForMultipleObjects(hs, false, windows.INFINITE)
	cancel()
}
