// Package core is the shared engine of the SelfRC controller apps (Android
// APK and iOS IPA). It embeds Tailscale (tsnet, userspace: no VPN icon, no
// Network Extension), lists the user's SelfRC phones, and opens a local
// proxy so a WebView can load a phone's console unchanged.
//
// Build for the apps with gomobile (controller/android/build.py does this):
//
//	gomobile bind -target=android/arm64 -androidapi 26 -tags ts_omit_logtail -o selfrc-core.aar ./controller/core
//	gomobile bind -target=ios           -tags ts_omit_logtail -o SelfrcCore.xcframework ./controller/core
//
// Only gomobile-friendly types (string, bool, error, exported interfaces)
// cross the boundary; structured results are JSON strings.
package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/tsnet"
)

// DevicePrefix is the hostname prefix every SelfRC phone uses on the tailnet
// (see internal/node in the phone module). The app itself must never use it.
const DevicePrefix = "selfrc-"

const proxyCookie = "selfrc_app"

var (
	mu       sync.Mutex
	srv      *tsnet.Server
	lc       *local.Client
	logger   *log.Logger
	proxies  = map[string]*proxy{} // by device DNS name
	attached bool                  // srv belongs to the caller of Attach
)

// Start brings up the embedded Tailscale node. dir must be app-private
// storage (Android: filesDir; iOS: Application Support). hostname is how
// this app shows up on the tailnet (e.g. "rc-pixel-8"). Safe to call again.
func Start(dir, hostname string) error {
	mu.Lock()
	defer mu.Unlock()
	if srv != nil {
		return nil
	}
	if strings.HasPrefix(hostname, DevicePrefix) {
		return fmt.Errorf("hostname %q would be listed as a phone", hostname)
	}
	os.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")
	// Phone modems drop batched UDP sends; see docs/开发说明.md §6.0.
	os.Setenv("TS_DEBUG_DISABLE_UDP_GSO", "true")
	os.Setenv("TS_DEBUG_DISABLE_UDP_GRO", "true")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	logger = openLog(filepath.Join(dir, "core.log"))
	loadPrefs(filepath.Join(dir, "prefs.json"))
	s := &tsnet.Server{Dir: filepath.Join(dir, "tailscale"), Hostname: hostname, Logf: logger.Printf, UserLogf: logger.Printf}
	if err := s.Start(); err != nil {
		logger.Printf("start: %v", err)
		return err
	}
	c, err := s.LocalClient()
	if err != nil {
		s.Close()
		return err
	}
	srv, lc = s, c
	logger.Printf("started as %q", hostname)
	return nil
}

// Attach uses a Tailscale node that is already running instead of starting
// one: SelfRC for Windows shares the computer and controls other devices
// with the same login. dir holds prefs.json and core.log. The node stays
// the caller's: Logout signs out but does not close it, Stop leaves it.
func Attach(s *tsnet.Server, dir string) error {
	mu.Lock()
	defer mu.Unlock()
	if srv != nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	c, err := s.LocalClient()
	if err != nil {
		return err
	}
	logger = openLog(filepath.Join(dir, "core.log"))
	loadPrefs(filepath.Join(dir, "prefs.json"))
	srv, lc, attached = s, c, true
	return nil
}

// State returns JSON {"state","auth_url","user","self"}. state is
// Tailscale's backend state ("NeedsLogin", "Starting", "Running", ...).
// When auth_url is set, the app opens it in the system browser.
func State() string {
	out := map[string]string{"state": "Stopped"}
	if c := client(); c != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if st, err := c.Status(ctx); err == nil {
			out["state"], out["auth_url"] = st.BackendState, st.AuthURL
			if st.Self != nil {
				out["self"] = st.Self.HostName
				if u, ok := st.User[st.Self.UserID]; ok {
					out["user"] = u.LoginName
				}
			}
		} else {
			out["error"] = err.Error()
		}
	}
	return mustJSON(out)
}

type device struct {
	Name       string `json:"name"`  // e.g. selfrc-redmi-k40-gaming
	Title      string `json:"title"` // e.g. Redmi K40 Gaming
	DNS        string `json:"dns"`   // MagicDNS name, no trailing dot
	IP         string `json:"ip"`    // first Tailscale IP
	Online     bool   `json:"online"`
	LastSeen   string `json:"last_seen,omitempty"` // RFC 3339, offline devices only
	phonePrefs        // the owner's note and connect settings for it (note, tier, off, taps)
	phoneInfo         // what the phone itself reports (version, def_tier, def_off)
}

// Devices returns a JSON array of the user's SelfRC phones, online first.
// Only devices of the same Tailscale account are visible here at all; the
// phone checks the account again on every request.
func Devices() (string, error) {
	c := client()
	if c == nil {
		return "", errors.New("not started")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := c.Status(ctx)
	if err != nil {
		return "", err
	}
	list := []device{}
	for _, p := range st.Peer {
		if !strings.HasPrefix(p.HostName, DevicePrefix) || (st.Self != nil && p.UserID != st.Self.UserID) {
			continue
		}
		d := device{Name: p.HostName, Title: Title(p.HostName), DNS: strings.TrimSuffix(p.DNSName, "."), Online: p.Online}
		if len(p.TailscaleIPs) > 0 {
			d.IP = p.TailscaleIPs[0].String()
		}
		if !p.Online && !p.LastSeen.IsZero() {
			d.LastSeen = p.LastSeen.UTC().Format(time.RFC3339)
		}
		d.phonePrefs = prefsFor(d.DNS)
		d.phoneInfo = infoFor(d.DNS, p.Online)
		list = append(list, d)
	}
	label := func(d device) string {
		if d.Note != "" {
			return d.Note
		}
		return d.Title
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Online != list[j].Online {
			return list[i].Online
		}
		return label(list[i]) < label(list[j])
	})
	return mustJSON(list), nil
}

// Title turns "selfrc-redmi-k40-gaming" into "Redmi K40 Gaming".
func Title(host string) string {
	words := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(host, DevicePrefix), "-", " "))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	if len(words) == 0 {
		return host
	}
	return strings.Join(words, " ")
}

// Open starts (or reuses) a local proxy to the phone and returns the URL the
// WebView should load. The URL carries a one-time key; the proxy then only
// serves requests that hold its cookie, so other apps on this phone cannot
// use the loopback port to reach the device.
func Open(dns string) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if srv == nil {
		return "", errors.New("not started")
	}
	p := proxies[dns]
	if p == nil {
		var err error
		if p, err = newProxy(srv, dns); err != nil {
			return "", err
		}
		proxies[dns] = p
	}
	return "http://" + p.ln.Addr().String() + "/__selfrc_open?k=" + p.key, nil
}

// NetworkChanged tells Tailscale the network changed (Wi-Fi <-> mobile data).
// ifName is the interface now carrying the default route ("" if none). On
// Android Tailscale only polls every 10 minutes by itself.
func NetworkChanged(ifName string) {
	setDefaultRoute(ifName)
	mu.Lock()
	s := srv
	mu.Unlock()
	if s == nil {
		return
	}
	if nm, ok := s.Sys().NetMon.GetOK(); ok && nm != nil {
		nm.InjectEvent()
	}
}

// Logout signs this app out of Tailscale and closes every proxy.
func Logout() error {
	c := client()
	if c == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.Logout(ctx)
	mu.Lock()
	keep := attached
	mu.Unlock()
	if keep {
		CloseProxies()
	} else {
		Stop()
	}
	return err
}

// CloseProxies drops every local proxy; the next Open starts a fresh one on
// the same port with a new key. iOS calls it when the app returns from the
// background, because the system may reclaim a suspended app's listening
// sockets and the old proxy would then be dead.
func CloseProxies() {
	mu.Lock()
	defer mu.Unlock()
	closeProxiesLocked()
}

func closeProxiesLocked() {
	for k, p := range proxies {
		p.ln.Close()
		delete(proxies, k)
	}
}

// Stop shuts the node and proxies down (app going away).
func Stop() {
	mu.Lock()
	defer mu.Unlock()
	closeProxiesLocked()
	if srv != nil {
		if !attached {
			srv.Close()
		}
		srv, lc, attached = nil, nil, false
	}
}

func client() *local.Client {
	mu.Lock()
	defer mu.Unlock()
	return lc
}

type proxy struct {
	ln  net.Listener
	key string
}

// proxyPort keeps each phone on the same loopback port across launches, so
// the console's per-origin settings (theme, last layout) stick.
func proxyPort(dns string) int {
	h := fnv.New32a()
	h.Write([]byte(dns))
	return 21000 + int(h.Sum32()%20000)
}

func newProxy(s *tsnet.Server, dns string) (*proxy, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", proxyPort(dns)))
	if err != nil {
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return nil, err
		}
	}
	b := make([]byte, 16)
	rand.Read(b)
	p := &proxy{ln: ln, key: hex.EncodeToString(b)}
	target := &url.URL{Scheme: "http", Host: dns}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = dns // the phone only answers its own names (DNS rebinding guard)
			if r.In.Header.Get("Origin") != "" {
				r.Out.Header.Set("Origin", "http://"+dns) // its WebSocket origin check
			}
			r.Out.Header.Del("Cookie")
			for _, c := range r.In.Cookies() {
				if c.Name != proxyCookie {
					r.Out.AddCookie(c)
				}
			}
		},
		Transport: &http.Transport{DialContext: s.Dial, ForceAttemptHTTP2: false, MaxIdleConnsPerHost: 4},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if logger != nil {
				logger.Printf("proxy %s %s: %v", dns, r.URL.Path, err)
			}
			http.Error(w, "连不上这台手机："+err.Error(), http.StatusBadGateway)
		},
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__selfrc_open" {
			if r.URL.Query().Get("k") != p.key {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: proxyCookie, Value: p.key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			// The console reads the per-phone settings from its query.
			http.Redirect(w, r, "/"+prefsFor(dns).query(), http.StatusFound)
			return
		}
		if c, err := r.Cookie(proxyCookie); err != nil || c.Value != p.key {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		rp.ServeHTTP(w, r)
	})
	go http.Serve(ln, h)
	return p, nil
}

// openLog appends to path, starting over once it passes 1 MB.
func openLog(path string) *log.Logger {
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return log.New(os.Stderr, "", log.LstdFlags)
	}
	return log.New(f, "", log.LstdFlags)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
