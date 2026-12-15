//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	webview2 "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"

	"selfrc/internal/desktop"
)

// The SelfRC window (double-click SelfRC.exe, or its Start menu entry): the
// user's devices to control, and this computer, which they can control.
//
// Where the engine runs:
//   - installed: in the service; the window finds it through ui.json in
//     %ProgramData%\SelfRC\public and only shows its pages;
//   - not installed: the window first offers to install. "先不安装，直接用"
//     runs the engine inside the window instead (it stops with the window),
//     and is remembered for the next start.

const appTitle = "SelfRC"

type app struct {
	ctx context.Context
	api *api

	mu      sync.Mutex
	w       webview2.WebView // nil: no WebView2, the page is in the browser
	hwnd    uintptr
	eng     *engine
	release func() // the one-engine-per-computer lock
}

var errNoWebView = errors.New("这台电脑没有 WebView2")

func runApp() int {
	desktop.SetDPIAware()
	if !appInstance() {
		raiseWindow(appTitle)
		return 0
	}
	a := &app{ctx: context.Background()}
	var err error
	if a.api, err = newAPI(); err != nil {
		messageBox("SelfRC 打不开："+err.Error(), 0x10)
		return 1
	}
	defer a.api.close()
	a.api.native = a.native
	a.api.start = func() error {
		if err := a.startEngine(); err != nil {
			return err
		}
		setPortable(true)
		return nil
	}

	target := a.api.URL()
	if u, ok := findEngine(); ok {
		target = u.page()
	} else if serviceState() != "none" {
		// Installed, but the engine is not up yet (the computer just
		// started, or the service is restarting it): wait for it.
		a.api.setMode("wait")
		go a.waitService()
	} else if portableChosen() {
		a.startEngine() // on failure the page offers to install / start again
	}

	w, err := newWebWindow(appTitle, 1040, 780)
	if err != nil {
		return a.inBrowser(target)
	}
	a.mu.Lock()
	a.w, a.hwnd = w, uintptr(w.Window())
	a.mu.Unlock()
	info, _ := json.Marshal(map[string]any{"version": Version, "installed": runningInstalled()})
	w.Init("window.selfrcWin=" + string(info) + ";")
	w.Bind("selfrcNative", a.nativeAsync)
	w.Navigate(target)
	w.Run()
	a.stopEngine()
	return 0
}

// inBrowser shows the page in the default browser (no WebView2 here).
func (a *app) inBrowser(target string) int {
	if err := openURL(target); err != nil {
		messageBox("SelfRC 打不开浏览器："+err.Error(), 0x10)
		return 1
	}
	if a.api.getMode() == "service" || !strings.HasPrefix(target, "http://"+a.api.ln.Addr().String()) {
		return 0 // the service serves the page; nothing to keep running here
	}
	messageBox("SelfRC 已经在浏览器里打开。\n\n这台电脑没有 WebView2，所以用浏览器显示。关掉这个提示框，SelfRC 就停止运行（安装以后就不用开着它）。", 0x40)
	a.stopEngine()
	return 0
}

// newWebWindow makes a window with a WebView2 page in it; size in
// 100 %-pixels.
func newWebWindow(title string, w, h int) (webview2.WebView, error) {
	if v, err := webviewloader.GetInstalledVersion(); err != nil || v == "" {
		return nil, errNoWebView
	}
	pw, ph := fitSize(w, h)
	data := ""
	if d := os.Getenv("SELFRC_DIR"); d != "" { // tests: keep everything in one place
		data = filepath.Join(d, "WebView2")
	} else if c, err := os.UserCacheDir(); err == nil { // %LOCALAPPDATA%
		data = filepath.Join(c, "SelfRC", "WebView2")
	}
	wv := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  data,
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title: title, Width: pw, Height: ph, IconId: 1, Center: true,
		},
	})
	if wv == nil {
		return nil, errNoWebView
	}
	return wv, nil
}

// appInstance: one window per person logged in.
func appInstance() bool {
	name, _ := windows.UTF16PtrFromString(`Local\SelfRC-window`)
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		windows.CloseHandle(h)
		return false
	}
	return true // the handle stays open until the program ends
}

// ---------- finding the engine ----------

func (u uiInfo) page() string { return u.URL + "/?k=" + url.QueryEscape(u.Key) }

// findEngine looks for a running engine: the service's, else one started
// by hand ("SelfRC.exe host").
func findEngine() (uiInfo, bool) {
	for _, d := range []string{publicDir(serviceDir()), userDir()} {
		if u, ok := engineAt(d); ok {
			return u, true
		}
	}
	return uiInfo{}, false
}

func engineAt(dir string) (uiInfo, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "ui.json"))
	if err != nil {
		return uiInfo{}, false
	}
	var u uiInfo
	if json.Unmarshal(b, &u) != nil || !strings.HasPrefix(u.URL, "http://127.0.0.1:") {
		return uiInfo{}, false
	}
	req, _ := http.NewRequest("GET", u.URL+"/api/ping", nil)
	req.Header.Set("X-SelfRC-Key", u.Key)
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return uiInfo{}, false
	}
	resp.Body.Close()
	return u, resp.StatusCode == http.StatusOK
}

// waitService waits for the service's engine and then shows it. After a
// while the page offers to repair (install again), and the wait goes on.
func (a *app) waitService() {
	if u, ok := waitEngine(publicDir(serviceDir()), 30*time.Second); ok {
		a.navigate(u.page())
		return
	}
	a.api.setMode("repair")
	a.eval("location.reload()")
	for {
		if u, ok := waitEngine(publicDir(serviceDir()), time.Hour); ok {
			a.navigate(u.page())
			return
		}
	}
}

func waitEngine(dir string, d time.Duration) (uiInfo, bool) {
	deadline := time.Now().Add(d)
	for {
		if u, ok := engineAt(dir); ok {
			return u, true
		}
		if time.Now().After(deadline) {
			return uiInfo{}, false
		}
		time.Sleep(700 * time.Millisecond)
	}
}

func (a *app) navigate(u string) {
	a.mu.Lock()
	w := a.w
	a.mu.Unlock()
	if w == nil {
		openURL(u)
		return
	}
	w.Dispatch(func() { w.Navigate(u) })
}

func (a *app) eval(js string) {
	a.mu.Lock()
	w := a.w
	a.mu.Unlock()
	if w != nil {
		w.Dispatch(func() { w.Eval(js) })
	}
}

// ---------- the engine inside the window (not installed) ----------

func (a *app) startEngine() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.eng != nil {
		return nil
	}
	release, ok := hostLock()
	if !ok {
		return errors.New("这台电脑上已经有一个 SelfRC 在运行")
	}
	e, err := startEngine(a.ctx, engineOpts{dir: userDir(), mode: "app", api: a.api, onYield: func() { go a.yield() }})
	if err != nil {
		release()
		return err
	}
	a.eng, a.release = e, release
	return nil
}

// yield: SelfRC got installed (maybe from another account): stop the engine
// in this window and show the installed one.
func (a *app) yield() {
	a.stopEngine()
	setPortable(false)
	a.api.setMode("wait")
	a.eval("location.reload()")
	a.waitService()
}

func (a *app) stopEngine() bool {
	a.mu.Lock()
	e, release := a.eng, a.release
	a.eng, a.release = nil, nil
	a.mu.Unlock()
	if e == nil {
		return false
	}
	e.Stop()
	release()
	return true
}

func portableFlag() string { return filepath.Join(userDir(), "portable") }

func portableChosen() bool {
	_, err := os.Stat(portableFlag())
	return err == nil
}

func setPortable(on bool) {
	if on {
		os.MkdirAll(userDir(), 0o700)
		os.WriteFile(portableFlag(), []byte("先不安装，直接用\n"), 0o600)
	} else {
		os.Remove(portableFlag())
	}
}

// ---------- what only the window can do ----------

// nativeAsync is window.selfrcNative(id, m, a): it answers through
// window.__selfrcNativeDone(id, ok, data) so that slow work (installing)
// never holds up the window.
func (a *app) nativeAsync(id, m, arg string) {
	go func() {
		d, err := a.native(m, arg)
		ok, msg := err == nil, d
		if err != nil {
			msg = err.Error()
		}
		id, _ := json.Marshal(id)
		data, _ := json.Marshal(msg)
		a.eval(fmt.Sprintf("window.__selfrcNativeDone&&window.__selfrcNativeDone(%s,%t,%s)", id, ok, data))
	}()
}

func (a *app) native(m, arg string) (string, error) {
	switch m {
	case "view":
		return "", openView(arg)
	case "openUrl":
		if !strings.HasPrefix(arg, "https://") && !strings.HasPrefix(arg, "http://") {
			return "", errors.New("不是网页地址")
		}
		return "", openURL(arg)
	case "quit":
		a.mu.Lock()
		w := a.w
		a.mu.Unlock()
		if w != nil {
			w.Dispatch(w.Terminate)
		}
		return "", nil
	case "install":
		return "", a.install()
	case "finish":
		return "", a.finish(arg == "1")
	case "uninstall":
		return "", a.uninstall()
	}
	return "", errors.New("不认识的操作：" + m)
}

// openView opens a device in a window of its own (a process of its own:
// each window ends its own program when it closes).
func openView(arg string) error {
	var v struct{ URL, Title, Kind string }
	if err := json.Unmarshal([]byte(arg), &v); err != nil {
		return err
	}
	if !strings.HasPrefix(v.URL, "http://127.0.0.1:") {
		return errors.New("地址不对")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return exec.Command(exe, "view", "-url", v.URL, "-title", v.Title, "-kind", v.Kind).Start()
}

// elevated runs "SelfRC.exe <cmd> -result FILE …" as administrator and
// returns what it reported.
func (a *app) elevated(cmd string, args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	res := filepath.Join(os.TempDir(), fmt.Sprintf("selfrc-%s-%d.txt", cmd, os.Getpid()))
	os.Remove(res)
	defer os.Remove(res)
	a.mu.Lock()
	hwnd := a.hwnd
	a.mu.Unlock()
	code, err := runElevated(hwnd, exe, append([]string{cmd, "-result", res}, args...))
	if err != nil {
		return err
	}
	b, err := os.ReadFile(res)
	if err != nil {
		return fmt.Errorf("没有完成（代码 %d）", code)
	}
	if s := strings.TrimSpace(string(b)); s != "ok" {
		return errors.New(s)
	}
	return nil
}

func (a *app) install() error {
	// The engine in this window must stop first: its login moves to the
	// service.
	had := a.stopEngine()
	if err := a.elevated("install", "-from", userDir()); err != nil {
		if had {
			a.startEngine()
		}
		return err
	}
	setPortable(false)
	return nil
}

// finish: the install page's 完成. Put the icon on the desktop if wanted,
// then show the installed SelfRC.
func (a *app) finish(desk bool) error {
	if desk {
		if l := userDesktopLink(); l != "" {
			if err := makeShortcut(l, installedExe(), "SelfRC"); err != nil {
				return fmt.Errorf("没能在桌面放图标：%v", err)
			}
		}
	}
	u, ok := waitEngine(publicDir(serviceDir()), 40*time.Second)
	if !ok {
		return errors.New("SelfRC 服务还没起来，过一会儿从开始菜单打开 SelfRC")
	}
	a.navigate(u.page())
	return nil
}

func (a *app) uninstall() error {
	if l := userDesktopLink(); l != "" {
		os.Remove(l)
	}
	return a.elevated("uninstall")
}
