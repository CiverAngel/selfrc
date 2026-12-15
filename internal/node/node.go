// Package node runs the embedded Tailscale node (tsnet): no VPN, no TUN
// device, no Tailscale app. The console listener exists only inside the
// tailnet.
package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"

	// Enforce Tailnet Lock signatures when the owner turns it on.
	_ "tailscale.com/feature/tailnetlock"

	"selfrc/internal/web"
)

// Config for Start.
type Config struct {
	Dir      string // state directory (keys live here)
	Hostname string
	AuthKey  string // optional; only used for the first login
	Logf     func(format string, args ...any)
	// Debug also sends Tailscale's own detailed log (control, DERP, keys)
	// to Logf. Off normally: it is very chatty.
	Debug bool
}

// Node wraps the tsnet server.
type Node struct {
	cfg Config
	srv *tsnet.Server
	lc  *local.Client
	ln  net.Listener

	mu      sync.Mutex
	fetchMu sync.Mutex // one on-the-spot status fetch at a time (current)
	st      *ipnstate.Status
	stAt    time.Time
	routes  map[string]routeEntry
	started time.Time
}

type routeEntry struct {
	text string
	at   time.Time
	busy bool // a ping is under way
}

// Start brings the node up (or into the "needs login" state) and listens on
// port 80 inside the tailnet.
func Start(ctx context.Context, cfg Config) (*Node, error) {
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	srv := &tsnet.Server{
		Dir:      cfg.Dir,
		Hostname: cfg.Hostname,
		AuthKey:  cfg.AuthKey,
		UserLogf: func(format string, args ...any) {
			// The login URL is shown through the status command instead.
			if !strings.Contains(format, "go to: %s") {
				cfg.Logf("tailscale: "+format, args...)
			}
		},
	}
	if cfg.Debug {
		srv.Logf = func(format string, args ...any) { cfg.Logf("ts: "+format, args...) }
	}
	if err := srv.Start(); err != nil {
		return nil, fmt.Errorf("tailscale start: %w", err)
	}
	lc, err := srv.LocalClient()
	if err != nil {
		srv.Close()
		return nil, err
	}
	ln, err := srv.Listen("tcp", ":80")
	if err != nil {
		srv.Close()
		return nil, fmt.Errorf("listen on tailnet: %w", err)
	}
	n := &Node{cfg: cfg, srv: srv, lc: lc, ln: ln, routes: map[string]routeEntry{}, started: time.Now()}
	n.refresh(ctx)
	go n.poll(ctx)
	return n, nil
}

// Listener is the tailnet-only listener for the console.
func (n *Node) Listener() net.Listener { return n.ln }

// Server is the Tailscale node itself, for code that also dials out from
// it (SelfRC for Windows controls other devices through the same login).
func (n *Node) Server() *tsnet.Server { return n.srv }

// Close shuts the node down.
func (n *Node) Close() error { return n.srv.Close() }

func (n *Node) poll(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.refresh(ctx)
		}
	}
}

func (n *Node) refresh(ctx context.Context) *ipnstate.Status {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := n.lc.Status(ctx)
	if err != nil {
		return n.status()
	}
	n.mu.Lock()
	n.st, n.stAt = st, time.Now()
	n.mu.Unlock()
	return st
}

func (n *Node) status() *ipnstate.Status {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.st
}

// current is status() for request checks. Right after a restart the first
// requests arrive before the 5-second poll has seen our own name and
// account; refusing them showed the iPhone app a blank page (2026-12-11).
// So an incomplete status is fetched again on the spot, one caller at a time.
func (n *Node) current() *ipnstate.Status {
	if st := n.status(); complete(st) {
		return st
	}
	n.fetchMu.Lock()
	defer n.fetchMu.Unlock()
	if st := n.status(); complete(st) {
		return st // another request just fetched it
	}
	return n.refresh(context.Background())
}

func complete(st *ipnstate.Status) bool {
	return st != nil && st.Self != nil && st.Self.DNSName != "" && !st.Self.UserID.IsZero()
}

// Identify implements web.Deps.Identify: only untagged devices that belong
// to the same Tailscale account as this phone get in.
func (n *Node) Identify(ctx context.Context, remoteAddr string) (web.Identity, error) {
	who, err := n.lc.WhoIs(ctx, remoteAddr)
	if err != nil {
		return web.Identity{}, fmt.Errorf("unknown peer %s", remoteAddr)
	}
	id := web.Identity{IP: hostOnly(remoteAddr)}
	if who.Node != nil {
		id.NodeID = string(who.Node.StableID)
		id.NodeName = who.Node.ComputedName
		if id.NodeName == "" {
			id.NodeName = strings.Split(who.Node.Name, ".")[0]
		}
	}
	if who.UserProfile != nil {
		id.User = who.UserProfile.LoginName
	}
	st := n.current()
	if st == nil || st.Self == nil || st.Self.UserID.IsZero() {
		return id, errors.New("node not ready")
	}
	if who.Node == nil {
		return id, errors.New("peer has no node info")
	}
	if who.Node.IsTagged() {
		return id, errors.New("tagged device")
	}
	if who.Node.User != st.Self.UserID {
		return id, fmt.Errorf("device of another account (%s)", id.User)
	}
	return id, nil
}

// HostAllowed accepts only this node's own names and addresses, which stops
// DNS-rebinding pages from talking to the console through the browser.
func (n *Node) HostAllowed(host string) bool {
	h := strings.ToLower(host)
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	h = strings.Trim(h, "[]")
	h = strings.TrimSuffix(h, ".")
	st := n.current()
	if st == nil || st.Self == nil {
		return false
	}
	if dns := strings.TrimSuffix(strings.ToLower(st.Self.DNSName), "."); dns != "" {
		if h == dns || h == strings.Split(dns, ".")[0] {
			return true
		}
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		for _, a := range st.Self.TailscaleIPs {
			if a == ip {
				return true
			}
		}
	}
	return false
}

// Route describes how a peer reaches us, e.g. "直连 · 23 ms" or
// "中转 · 香港 · 140 ms". Results are cached for 10 seconds.
func (n *Node) Route(_ context.Context, ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	// Never wait for the ping here: the console's stats go out on the same
	// connection as the video, and a ping over a relay can take seconds.
	// Answer from the last result (or from the peer list) and refresh in
	// the background.
	n.mu.Lock()
	e := n.routes[ip]
	if !e.busy && time.Since(e.at) >= 10*time.Second {
		e.busy = true
		n.routes[ip] = e
		go n.pingRoute(ip, addr)
	}
	n.mu.Unlock()
	if e.text != "" {
		return e.text
	}
	return n.routeFromStatus(addr)
}

func (n *Node) pingRoute(ip string, addr netip.Addr) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	text := ""
	res, err := n.lc.Ping(ctx, addr, tailcfg.PingDisco)
	switch {
	case err != nil || res == nil || res.Err != "":
		text = n.routeFromStatus(addr)
	case res.Endpoint != "":
		text = fmt.Sprintf("直连 · %d ms", int(res.LatencySeconds*1000+0.5))
	case res.PeerRelay != "":
		text = fmt.Sprintf("中继 · %d ms", int(res.LatencySeconds*1000+0.5))
	default:
		text = fmt.Sprintf("中转 · %s · %d ms", RegionName(res.DERPRegionCode), int(res.LatencySeconds*1000+0.5))
	}
	n.mu.Lock()
	n.routes[ip] = routeEntry{text: text, at: time.Now()}
	n.mu.Unlock()
}

func (n *Node) routeFromStatus(addr netip.Addr) string {
	st := n.status()
	if st == nil {
		return ""
	}
	for _, p := range st.Peer {
		for _, a := range p.TailscaleIPs {
			if a != addr {
				continue
			}
			switch {
			case p.CurAddr != "":
				return "直连"
			case p.PeerRelay != "":
				return "中继"
			case p.Relay != "":
				return "中转 · " + RegionName(p.Relay)
			}
			return ""
		}
	}
	return ""
}

// RegionName turns a DERP region code into a place name.
func RegionName(code string) string {
	names := map[string]string{
		"hkg": "香港", "tok": "东京", "sin": "新加坡", "syd": "悉尼", "blr": "班加罗尔",
		"sfo": "旧金山", "lax": "洛杉矶", "sea": "西雅图", "dfw": "达拉斯", "ord": "芝加哥",
		"den": "丹佛", "mia": "迈阿密", "nyc": "纽约", "tor": "多伦多", "fra": "法兰克福",
		"lhr": "伦敦", "par": "巴黎", "ams": "阿姆斯特丹", "mad": "马德里", "waw": "华沙",
		"dbi": "迪拜", "jnb": "约翰内斯堡", "sao": "圣保罗", "nai": "内罗毕", "hnl": "檀香山",
	}
	if v, ok := names[strings.ToLower(code)]; ok {
		return v
	}
	if code == "" {
		return "未知"
	}
	return code
}

// Info is what the status command shows.
type Info struct {
	State      string    `json:"state"` // NeedsLogin, Starting, Running, Stopped, NeedsMachineAuth...
	AuthURL    string    `json:"auth_url,omitempty"`
	Hostname   string    `json:"hostname"`
	DNSName    string    `json:"dns_name,omitempty"`
	IPs        []string  `json:"ips,omitempty"`
	User       string    `json:"user,omitempty"`
	KeyExpiry  time.Time `json:"key_expiry,omitempty"`
	ExpiryOff  bool      `json:"expiry_disabled"`
	Health     []string  `json:"health,omitempty"`
	Peers      int       `json:"peers"`
	PeersAlive int       `json:"peers_online"`
}

// Info returns a fresh snapshot.
func (n *Node) Info(ctx context.Context) Info {
	st := n.refresh(ctx)
	inf := Info{State: "Starting", Hostname: n.cfg.Hostname}
	if st == nil {
		return inf
	}
	inf.State, inf.AuthURL, inf.Health = st.BackendState, st.AuthURL, st.Health
	if st.Self != nil {
		inf.DNSName = strings.TrimSuffix(st.Self.DNSName, ".")
		for _, a := range st.Self.TailscaleIPs {
			inf.IPs = append(inf.IPs, a.String())
		}
		if st.Self.KeyExpiry != nil {
			inf.KeyExpiry = *st.Self.KeyExpiry
		} else if st.BackendState == ipn.Running.String() {
			inf.ExpiryOff = true
		}
		if u, ok := st.User[st.Self.UserID]; ok {
			inf.User = u.LoginName
		}
	}
	for _, p := range st.Peer {
		inf.Peers++
		if p.Online {
			inf.PeersAlive++
		}
	}
	return inf
}

// URL is the console address inside the tailnet.
func (n *Node) URL() string {
	st := n.status()
	if st == nil || st.Self == nil || st.Self.DNSName == "" {
		return ""
	}
	return "http://" + strings.Split(st.Self.DNSName, ".")[0] + "/"
}

// Login starts an interactive login, or uses authKey when given.
func (n *Node) Login(ctx context.Context, authKey string) error {
	prefs, err := n.lc.GetPrefs(ctx)
	if err != nil {
		return err
	}
	prefs.WantRunning = true
	if authKey != "" {
		return n.loginWithKey(ctx, authKey, prefs)
	}
	if _, err := n.lc.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{WantRunning: true}, WantRunningSet: true}); err != nil {
		return err
	}
	return n.lc.StartLoginInteractive(ctx)
}

// keyLoginWait is how long loginWithKey waits for control to answer.
const keyLoginWait = 15 * time.Second

// loginWithKey logs in with an auth key the way `tailscale up --auth-key`
// does: Start only hands the key over, and a device without a node key then
// sits in NeedsLogin; StartLoginInteractive makes control register it, with
// the key instead of a login page. It returns once the device is running,
// with control's own message when the key is refused, or nil after
// keyLoginWait (a slow network may still finish later).
func (n *Node) loginWithKey(ctx context.Context, key string, prefs *ipn.Prefs) error {
	wctx, cancel := context.WithTimeout(ctx, keyLoginWait)
	defer cancel()
	// Watch first so the outcome can't slip past.
	w, err := n.lc.WatchIPNBus(wctx, 0)
	if err != nil {
		return err
	}
	defer w.Close()
	if err := n.lc.Start(ctx, ipn.Options{AuthKey: key, UpdatePrefs: prefs}); err != nil {
		return err
	}
	if err := n.lc.StartLoginInteractive(ctx); err != nil {
		return err
	}
	for {
		nt, err := w.Next()
		if err != nil {
			return nil // timed out: still trying
		}
		if nt.ErrMessage != nil {
			return fmt.Errorf("认证密钥登录失败：%s（看看密钥是否复制完整、是否过期或已删除）", *nt.ErrMessage)
		}
		if nt.State != nil && *nt.State == ipn.Running {
			n.refresh(ctx)
			return nil
		}
	}
}

// Logout removes this device from the tailnet.
func (n *Node) Logout(ctx context.Context) error { return n.lc.Logout(ctx) }

func hostOnly(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}
