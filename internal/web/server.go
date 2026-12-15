// Package web serves the console: login, the live screen over WebSocket,
// and the control messages coming back.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"selfrc/internal/auth"
	"selfrc/internal/desktop"
	"selfrc/internal/scrcpy"
	"selfrc/internal/stream"
)

//go:embed static
var staticFS embed.FS

const cookieName = "selfrc_s"

// Identity is the tailnet device on the other end of a request.
type Identity struct {
	NodeID   string // stable across key rotation
	NodeName string // short host name, shown to the user
	User     string // tailnet login name
	IP       string
}

// Event is one line of the access log.
type Event struct {
	Kind   string `json:"kind"`
	Node   string `json:"node,omitempty"`
	User   string `json:"user,omitempty"`
	IP     string `json:"ip,omitempty"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Deps connects the server to the rest of the daemon.
type Deps struct {
	Auth *auth.Store
	Hub  *stream.Hub

	// Identify returns who is calling, or an error when the caller is not
	// one of the owner's own devices.
	Identify func(ctx context.Context, remoteAddr string) (Identity, error)
	// HostAllowed guards against DNS rebinding: only this device's own
	// tailnet names and addresses are accepted in the Host header.
	HostAllowed func(host string) bool

	// Kind is "desktop" for a Windows computer (mouse, keyboard, its own
	// page); empty for a phone.
	Kind       string
	DeviceName func() string
	Version    string                            // module version, e.g. v0.1.13
	Defaults   func() (tier int, screenOff bool) // what a new session starts with
	Battery    func() (level int, charging, ok bool)
	Route      func(ctx context.Context, ip string) string
	Unlock     func() error

	Audit func(Event)
	Logf  func(format string, args ...any)
}

// Server is the HTTP handler.
type Server struct {
	d       Deps
	pages   fs.FS
	login   []byte
	console []byte // the phone page, or the desktop one

	denyMu   sync.Mutex
	lastDeny time.Time

	blockMu   sync.Mutex
	lastBlock time.Time // last "input refused" told to a viewer
}

// New builds the server.
func New(d Deps) (*Server, error) {
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	if d.Audit == nil {
		d.Audit = func(Event) {}
	}
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	s := &Server{d: d, pages: sub}
	if s.login, err = fs.ReadFile(sub, "login.html"); err != nil {
		return nil, err
	}
	page := "console.html"
	if s.desk() {
		page = "desk.html"
	}
	if s.console, err = fs.ReadFile(sub, page); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) desk() bool { return s.d.Kind == "desktop" }

type ctxKey struct{}

func identity(r *http.Request) Identity { id, _ := r.Context().Value(ctxKey{}).(Identity); return id }

// Handler returns the full handler with all checks applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(s.pages)))
	mux.HandleFunc("GET /api/me", s.me)
	mux.HandleFunc("POST /api/setup", s.setup)
	mux.HandleFunc("POST /api/login", s.loginAPI)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /ws", s.ws)
	return s.guard(mux)
}

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; media-src 'self' blob:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cache-Control", "no-store")

		if !s.d.HostAllowed(r.Host) {
			s.deny(r, Identity{}, "host "+r.Host)
			http.Error(w, "403：请用这台手机的 Tailscale 名字或地址打开", http.StatusForbidden)
			return
		}
		id, err := s.d.Identify(r.Context(), r.RemoteAddr)
		if err != nil {
			s.deny(r, id, err.Error())
			http.Error(w, "403：只有登录同一个 Tailscale 账号的设备能打开", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

// deny logs refused requests, at most one per 10 seconds.
func (s *Server) deny(r *http.Request, id Identity, why string) {
	s.denyMu.Lock()
	quiet := time.Since(s.lastDeny) < 10*time.Second
	if !quiet {
		s.lastDeny = time.Now()
	}
	s.denyMu.Unlock()
	if !quiet {
		s.d.Audit(Event{Kind: "denied", Node: id.NodeName, User: id.User, IP: hostOnly(r.RemoteAddr), Detail: why})
	}
}

func (s *Server) authed(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	return s.d.Auth.Check(c.Value, identity(r).NodeID)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.authed(r) {
		w.Write(s.console)
	} else {
		w.Write(s.login)
	}
}

func (s *Server) kind() string {
	if s.desk() {
		return "desktop"
	}
	return "phone"
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"setup":   !s.d.Auth.HasPasscode(),
		"authed":  s.authed(r),
		"node":    identity(r).NodeName,
		"device":  s.d.DeviceName(),
		"version": s.d.Version,
		"kind":    s.kind(),
	}
	if s.d.Defaults != nil {
		out["tier"], out["screen_off"] = s.d.Defaults()
	}
	writeJSON(w, http.StatusOK, out)
}

type passReq struct {
	Pass string `json:"pass"`
}

// readPost enforces same-origin JSON posts, which also blocks form-based CSRF.
func readPost(w http.ResponseWriter, r *http.Request, v any) bool {
	if o := r.Header.Get("Origin"); o == "" || !sameOrigin(o, r.Host) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "来源不对"})
		return false
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "格式不对"})
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<10))
	if err != nil || json.Unmarshal(body, v) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "格式不对"})
		return false
	}
	return true
}

func sameOrigin(origin, host string) bool {
	o := strings.TrimPrefix(strings.TrimPrefix(origin, "http://"), "https://")
	return strings.EqualFold(o, host)
}

func (s *Server) setCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/",
		MaxAge: int(auth.SessionTTL / time.Second), HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var req passReq
	if !readPost(w, r, &req) {
		return
	}
	id := identity(r)
	token, err := s.d.Auth.Setup(id.NodeID, req.Pass)
	s.d.Audit(Event{Kind: "setup", Node: id.NodeName, User: id.User, IP: id.IP, OK: err == nil, Detail: errText(err)})
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, auth.ErrHasPasscode) {
			code = http.StatusConflict
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	s.setCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) loginAPI(w http.ResponseWriter, r *http.Request) {
	var req passReq
	if !readPost(w, r, &req) {
		return
	}
	id := identity(r)
	token, err := s.d.Auth.Login(id.NodeID, req.Pass)
	s.d.Audit(Event{Kind: "login", Node: id.NodeName, User: id.User, IP: id.IP, OK: err == nil, Detail: errText(err)})
	if err != nil {
		var le auth.LockedError
		code := http.StatusUnauthorized
		if errors.As(err, &le) {
			code = http.StatusTooManyRequests
		} else if errors.Is(err, auth.ErrNoPasscode) {
			code = http.StatusConflict
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	s.setCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	var req struct{}
	if !readPost(w, r, &req) {
		return
	}
	if c, err := r.Cookie(cookieName); err == nil {
		s.d.Auth.Logout(c.Value)
	}
	id := identity(r)
	s.d.Audit(Event{Kind: "logout", Node: id.NodeName, User: id.User, IP: id.IP, OK: true})
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// input is one control message from the console.
type input struct {
	T   string  `json:"t"`
	A   int     `json:"a"`
	B   int     `json:"b"`
	ID  int     `json:"id"`
	X   float64 `json:"x"`
	Y   float64 `json:"y"`
	DX  float64 `json:"dx"`
	DY  float64 `json:"dy"`
	K   string  `json:"k"`
	S   string  `json:"s"`
	V   int     `json:"v"`
	Off bool    `json:"off"`
	N   uint64  `json:"n"`
}

var keyCodes = map[string]int32{
	"back":    scrcpy.KeyBack,
	"home":    scrcpy.KeyHome,
	"recent":  scrcpy.KeyAppSwitch,
	"power":   scrcpy.KeyPower,
	"volup":   scrcpy.KeyVolumeUp,
	"voldown": scrcpy.KeyVolumeDown,
	"menu":    scrcpy.KeyMenu,
	"enter":   scrcpy.KeyEnter,
	"del":     scrcpy.KeyDel,
	"wakeup":  scrcpy.KeyWakeup,
}

// joinPrefs reads the viewer's wishes from /ws?tier=720&off=1 (set by the
// controller app's per-phone settings; absent from a plain browser).
func joinPrefs(r *http.Request) stream.Prefs {
	var p stream.Prefs
	q := r.URL.Query()
	if n, err := strconv.Atoi(q.Get("tier")); err == nil {
		p.Tier = n
	}
	switch q.Get("off") {
	case "1":
		b := true
		p.ScreenOff = &b
	case "0":
		b := false
		p.ScreenOff = &b
	}
	return p
}

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	if !s.authed(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Accept checks that Origin matches Host.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(16 << 10)

	id := identity(r)
	started := time.Now()
	s.d.Audit(Event{Kind: "open", Node: id.NodeName, User: id.User, IP: id.IP, OK: true})
	defer func() {
		s.d.Audit(Event{Kind: "close", Node: id.NodeName, User: id.User, IP: id.IP, OK: true, Detail: time.Since(started).Round(time.Second).String()})
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	v := s.d.Hub.JoinWith(joinPrefs(r))
	defer s.d.Hub.Leave(v)
	if s.desk() {
		// A viewer that vanished mid-press must not leave Ctrl or a mouse
		// button held down on the computer.
		defer s.d.Hub.Raw(desktop.Release())
	}

	replies := make(chan []byte, 16)
	go func() {
		defer cancel()
		var lastUnlock time.Time
		for {
			typ, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var in input
			if json.Unmarshal(data, &in) != nil {
				continue
			}
			if in.T == "ack" { // the browser received in.N frames so far
				s.d.Hub.Ack(v, in.N)
				continue
			}
			if in.T == "unlock" {
				if time.Since(lastUnlock) < time.Second {
					continue
				}
				lastUnlock = time.Now()
			}
			if msg := s.handle(in); msg != "" {
				b, _ := json.Marshal(map[string]string{"t": "err", "msg": msg})
				select {
				case replies <- b:
				default:
				}
			}
		}
	}()

	write := func(typ websocket.MessageType, b []byte) bool {
		wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
		defer wcancel()
		return c.Write(wctx, typ, b) == nil
	}
	hello, _ := json.Marshal(map[string]any{"t": "hello", "device": s.d.DeviceName(), "node": id.NodeName, "version": s.d.Version, "kind": s.kind()})
	if !write(websocket.MessageText, hello) {
		return
	}
	stat := func() bool { return write(websocket.MessageText, s.stats(ctx, id, v)) }
	if !stat() {
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			c.Close(websocket.StatusNormalClosure, "")
			return
		case m, ok := <-v.C():
			if !ok {
				return
			}
			typ := websocket.MessageBinary
			if m.Text {
				typ = websocket.MessageText
			}
			if !write(typ, m.Data) {
				return
			}
		case b := <-replies:
			if !write(websocket.MessageText, b) {
				return
			}
		case <-tick.C:
			if !stat() {
				return
			}
		}
	}
}

func (s *Server) stats(ctx context.Context, id Identity, v *stream.Viewer) []byte {
	st := s.d.Hub.Stats()
	m := map[string]any{
		"t": "stat", "state": st.State, "error": st.Error, "tier": st.Tier,
		"w": st.W, "h": st.H, "fps": math.Round(st.FPS), "kbps": math.Round(st.Kbps),
		"viewers": st.Viewers, "screen_off": st.Screen,
	}
	if rtt := s.d.Hub.RoundTrip(v); rtt > 0 {
		m["rtt"] = rtt.Milliseconds() // picture delay as this browser sees it
	}
	if lvl, charging, ok := s.d.Battery(); ok {
		m["battery"], m["charging"] = lvl, charging
	}
	if s.d.Route != nil {
		m["route"] = s.d.Route(ctx, id.IP)
	}
	b, _ := json.Marshal(m)
	return b
}

// handle applies one control message; it returns text worth showing the user.
func (s *Server) handle(in input) string {
	if s.desk() {
		return s.handleDesk(in)
	}
	h := s.d.Hub
	var err error
	switch in.T {
	case "touch":
		if in.A < 0 || in.A > 2 || in.ID < 0 || in.ID > 9 || !unit(in.X) || !unit(in.Y) {
			return ""
		}
		_ = h.Touch(uint8(in.A), in.ID, in.X, in.Y)
		return ""
	case "scroll":
		if !unit(in.X) || !unit(in.Y) || !finite(in.DX) || !finite(in.DY) {
			return ""
		}
		_ = h.Scroll(in.X, in.Y, clamp(in.DX, -16, 16), clamp(in.DY, -16, 16))
		return ""
	case "key":
		code, ok := keyCodes[in.K]
		if !ok {
			return ""
		}
		err = h.Key(code)
	case "text":
		if len(in.S) > 4096 {
			return "一次最多发 4000 个字"
		}
		err = h.Text(in.S)
	case "tier":
		err = h.SetTier(in.V)
	case "kf":
		h.RequestKey()
	case "screen":
		err = h.SetScreenOff(in.Off)
	case "notify":
		err = h.Simple(scrcpy.TypeExpandNotificationPanel)
	case "settings":
		err = h.Simple(scrcpy.TypeExpandSettingsPanel)
	case "collapse":
		err = h.Simple(scrcpy.TypeCollapsePanels)
	case "rotate":
		err = h.Simple(scrcpy.TypeRotateDevice)
	case "unlock":
		if s.d.Unlock != nil {
			err = s.d.Unlock()
		}
	case "env":
		// The viewer's window, once per connection (console.js), for layout
		// bugs on screens we have never seen. Printable ASCII only, short.
		s.d.Logf("viewer env: %s", printable(in.S, 300))
		return ""
	default:
		return ""
	}
	if err != nil {
		s.d.Logf("control %s: %v", in.T, err)
		if errors.Is(err, stream.ErrNoVideo) {
			return err.Error()
		}
		return "手机没响应，稍后再试"
	}
	return ""
}

// handleDesk is handle for a computer: mouse, wheel, keys by their physical
// position, text, and the shortcuts a browser cannot pass on.
func (s *Server) handleDesk(in input) string {
	h := s.d.Hub
	var err error
	switch in.T {
	case "m": // mouse: a 0 down / 1 up / 2 move, b button, x y 0..1
		if in.A < 0 || in.A > 2 || in.B < 0 || in.B > 3 || !unit(in.X) || !unit(in.Y) {
			return ""
		}
		err = h.Raw(desktop.Mouse(byte(in.A), byte(in.B), clamp(in.X, 0, 1), clamp(in.Y, 0, 1)))
	case "w": // wheel, in notches (fractions allowed)
		if !finite(in.DX) || !finite(in.DY) {
			return ""
		}
		err = h.Raw(desktop.Wheel(clamp(in.DX, -20, 20), clamp(in.DY, -20, 20)))
	case "kb": // a key by KeyboardEvent.code: a 1 down / 0 up
		scan := desktop.ScanCode(in.K)
		if scan == 0 {
			return ""
		}
		err = h.Raw(desktop.Key(in.A == 1, scan))
	case "text":
		if len(in.S) > desktop.TextMax {
			return "一次最多发 4000 个字"
		}
		err = h.Raw(desktop.Text(in.S))
	case "combo":
		id, ok := desktop.Combos[in.K]
		if !ok {
			return ""
		}
		err = h.Raw(desktop.Combo(id))
	case "release":
		err = h.Raw(desktop.Release())
	case "tier":
		err = h.SetTier(in.V)
	case "kf":
		h.RequestKey()
	case "env":
		s.d.Logf("viewer env: %s", printable(in.S, 300))
		return ""
	default:
		return ""
	}
	if err != nil {
		if !errors.Is(err, desktop.ErrInputBlocked) {
			s.d.Logf("control %s: %v", in.T, err)
		}
		switch {
		case errors.Is(err, stream.ErrNoVideo):
			return err.Error()
		case errors.Is(err, desktop.ErrInputBlocked):
			// Every mouse move fails the same way: say it once in a while.
			s.blockMu.Lock()
			defer s.blockMu.Unlock()
			if time.Since(s.lastBlock) < 8*time.Second {
				return ""
			}
			s.lastBlock = time.Now()
			return err.Error()
		}
		if in.T == "tier" || in.T == "combo" {
			return err.Error()
		}
		return "电脑没响应，稍后再试"
	}
	return ""
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// printable keeps printable ASCII, cut to max bytes: safe for one log line.
func printable(s string, max int) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s) && len(b) < max; i++ {
		if c := s[i]; c >= 0x20 && c < 0x7f {
			b = append(b, c)
		}
	}
	return string(b)
}

// unit accepts coordinates slightly outside the picture (fingers sliding off).
func unit(f float64) bool { return finite(f) && f >= -0.2 && f <= 1.2 }

func clamp(f, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, f)) }

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func hostOnly(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// Static is the console's shared files (app.css, theme.js, squircle.js...);
// SelfRC for Windows also uses them for its own window.
func Static() fs.FS {
	sub, _ := fs.Sub(staticFS, "static")
	return sub
}
