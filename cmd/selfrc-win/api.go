//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"selfrc/controller/core"
	"selfrc/controller/ui"
	"selfrc/internal/web"
)

// The window drives the engine through a small HTTP API on 127.0.0.1. It
// needs the key: random at every start. A window in the same process knows
// it; a window in another process (the service's engine) reads it from
// ui.json, in a folder only this account can read (for the service: the
// people who log in to this computer). The page gets it once in the address
// and then carries it in a cookie; the address is never shown.
//
// In the window's own process the API also exists before there is an engine
// at all: then it serves the install page ("setup").

//go:embed bridge.js
var bridgeJS []byte

const uiCookie = "selfrc_ui"

type api struct {
	key string
	ln  net.Listener
	srv *http.Server

	mu   sync.Mutex
	e    *engine // nil on the install page
	mode string  // "setup", or the engine's mode
	file string  // ui.json, while an engine is attached

	// Set by the window when it runs in this process.
	native func(m, a string) (string, error) // install, view, … (the browser fallback)
	start  func() error                      // run the engine in this process ("先不安装，直接用")
}

// uiInfo is ui.json.
type uiInfo struct {
	URL  string `json:"url"` // http://127.0.0.1:port
	Key  string `json:"key"`
	PID  int    `json:"pid"`
	Mode string `json:"mode"`
}

func newAPI() (*api, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		ln.Close()
		return nil, err
	}
	a := &api{key: hex.EncodeToString(b), ln: ln, mode: "setup"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.index)
	mux.HandleFunc("GET /{file}", a.static)
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, a.getMode()) })
	mux.HandleFunc("POST /api/call", a.call)
	a.srv = &http.Server{Handler: a.guard(mux), ReadHeaderTimeout: 10 * time.Second}
	go a.srv.Serve(ln)
	return a, nil
}

// URL opens the page and hands it the key.
func (a *api) URL() string { return "http://" + a.ln.Addr().String() + "/?k=" + a.key }

func (a *api) getMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mode
}

func (a *api) setMode(m string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.e == nil {
		a.mode = m
	}
}

func (a *api) engine() *engine {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.e
}

// attach puts an engine behind the API and writes ui.json so that windows in
// other processes can find it.
func (a *api) attach(e *engine) error {
	pub := e.dir
	if e.opts.mode == "service" {
		pub = publicDir(e.dir)
		if err := os.MkdirAll(pub, 0o755); err != nil {
			return err
		}
		if err := lockDir(pub, true); err != nil {
			e.logf("public folder: %v", err)
		}
	}
	file := filepath.Join(pub, "ui.json")
	info, _ := json.Marshal(uiInfo{URL: "http://" + a.ln.Addr().String(), Key: a.key, PID: os.Getpid(), Mode: e.opts.mode})
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, info, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		os.Remove(tmp)
		return err
	}
	a.mu.Lock()
	a.e, a.mode, a.file = e, e.opts.mode, file
	a.mu.Unlock()
	return nil
}

// detach takes the engine away again (it stopped); the page goes back to
// the install page.
func (a *api) detach(e *engine) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.e != e {
		return
	}
	if a.file != "" {
		os.Remove(a.file)
	}
	a.e, a.mode, a.file = nil, "setup", ""
}

func (a *api) close() {
	a.srv.Close()
	a.mu.Lock()
	if a.file != "" {
		os.Remove(a.file)
	}
	a.mu.Unlock()
}

func (a *api) keyOK(k string) bool {
	return k != "" && subtle.ConstantTimeCompare([]byte(k), []byte(a.key)) == 1
}

// guard: only this address (no DNS rebinding), only with the key.
func (a *api) guard(next http.Handler) http.Handler {
	self := a.ln.Addr().String()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != self {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/" && a.keyOK(r.URL.Query().Get("k")) {
			http.SetCookie(w, &http.Cookie{Name: uiCookie, Value: a.key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		c, _ := r.Cookie(uiCookie)
		if !(c != nil && a.keyOK(c.Value)) && !a.keyOK(r.Header.Get("X-SelfRC-Key")) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "请从 SelfRC 的窗口打开。")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (a *api) index(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(ui.Files, "index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	page := strings.Replace(string(b), `<script src="ui.js"></script>`, `<script src="bridge.js"></script>`+"\n"+`<script src="ui.js"></script>`, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, page)
}

func (a *api) static(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	var b []byte
	var err error
	switch {
	case name == "bridge.js":
		b = bridgeJS
	case name == "ui.js" || name == "ui.css":
		b, err = fs.ReadFile(ui.Files, name)
	default:
		b, err = fs.ReadFile(web.Static(), name)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch path.Ext(name) {
	case ".js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case ".css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case ".svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	case ".png":
		w.Header().Set("Content-Type", "image/png")
	}
	w.Write(b)
}

type callReq struct {
	M string `json:"m"`
	A string `json:"a"`
}

type callResp struct {
	OK bool   `json:"ok"`
	D  string `json:"d,omitempty"`
	E  string `json:"e,omitempty"`
}

func (a *api) call(w http.ResponseWriter, r *http.Request) {
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var in callReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d, err := a.do(r.Context(), in.M, in.A)
	out := callResp{OK: err == nil, D: d}
	if err != nil {
		out.E = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

var (
	errNoNode   = errors.New("Tailscale 还没启动")
	errNoEngine = errors.New("SelfRC 还没开始运行")
)

func (a *api) do(ctx context.Context, m, arg string) (string, error) {
	switch m {
	case "app":
		b, _ := json.Marshal(map[string]any{
			"version": Version, "build": "", "platform": "windows",
			"mode": a.getMode(), "canStart": a.start != nil,
		})
		return string(b), nil
	case "start": // the install page: "先不安装，直接用"
		if a.start == nil {
			return "", errors.New("这个窗口不能直接运行，请重新打开 SelfRC")
		}
		return "", a.start()
	case "install", "uninstall", "finish", "view", "openUrl", "quit":
		// Only reached without window.selfrcNative (the page is in a browser).
		if a.native == nil {
			return "", errors.New("请在 SelfRC 的窗口里操作")
		}
		return a.native(m, arg)
	}
	e := a.engine()
	if e == nil {
		return "", errNoEngine
	}
	switch m {
	// The controller apps' methods (controller/ui/ui.js).
	case "state":
		return core.State(), nil
	case "devices":
		return core.Devices()
	case "open":
		u, err := core.Open(arg)
		if err != nil {
			return "", err
		}
		label, kind := deviceLabel(arg)
		b, _ := json.Marshal(map[string]string{"url": u, "title": label, "kind": kind})
		return string(b), nil
	case "prefs":
		return "", core.SavePrefs(arg)
	case "logout":
		err := core.Logout()
		if e.node != nil {
			// Signed out: start over so the window can show a new login link.
			go func() {
				lctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				e.node.Login(lctx, "")
			}()
		}
		return "", err
	case "restart":
		return "", nil

	// Windows only: this computer, the other half of the same program.
	case "host":
		return e.hostJSON(ctx), nil
	case "keyLogin":
		if e.node == nil {
			return "", errNoNode
		}
		key := strings.TrimSpace(arg)
		if !strings.HasPrefix(key, "tskey-") {
			return "", errors.New("这不像 Tailscale 的密钥：应该以 tskey- 开头")
		}
		lctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		return "", e.node.Login(lctx, key)
	case "login":
		if e.node == nil {
			return "", errNoNode
		}
		lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		return "", e.node.Login(lctx, "")
	case "resetPass":
		return "", e.auth.Reset()
	case "setTier":
		if _, err := strconv.Atoi(arg); err != nil {
			return "", errors.New("画质不对")
		}
		return "", e.cfg.Set("tier", arg)
	}
	return "", errors.New("不认识的操作：" + m)
}

// deviceLabel is the name the list shows for a device (its note, else its
// model) and whether it is a computer ("desktop") or a phone ("").
func deviceLabel(dns string) (label, kind string) {
	raw, err := core.Devices()
	if err == nil {
		var list []struct {
			Name  string `json:"name"`
			DNS   string `json:"dns"`
			Title string `json:"title"`
			Note  string `json:"note"`
			Kind  string `json:"kind"`
		}
		if json.Unmarshal([]byte(raw), &list) == nil {
			for _, d := range list {
				if d.DNS != dns {
					continue
				}
				label, kind = d.Title, d.Kind
				if d.Note != "" {
					label = d.Note
				}
				if kind == "" && strings.HasPrefix(d.Name, "selfrc-desktop-") {
					kind = "desktop"
				}
				return label, kind
			}
		}
	}
	return strings.Split(dns, ".")[0], ""
}

// hostJSON is what the window shows about this computer.
func (e *engine) hostJSON(ctx context.Context) string {
	out := map[string]any{
		"title":    title(e.hostname()),
		"name":     e.displayName(),
		"passcode": e.auth.HasPasscode(),
		"tier":     e.cfg.Get().Tier,
		"mode":     e.opts.mode,
		"service":  serviceState(),
		"watching": e.hub.Stats().Viewers,
		"version":  Version,
		"state":    "Running",
	}
	if e.node != nil {
		ictx, cancel := context.WithTimeout(ctx, 5*time.Second)
		inf := e.node.Info(ictx)
		cancel()
		out["state"] = inf.State
	}
	b, _ := json.Marshal(out)
	return string(b)
}
