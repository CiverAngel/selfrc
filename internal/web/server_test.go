package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"selfrc/internal/auth"
	"selfrc/internal/scrcpy"
	"selfrc/internal/stream"
	"selfrc/internal/stream/streamtest"
)

type rig struct {
	t      *testing.T
	srv    *httptest.Server
	host   string
	fake   chan *streamtest.FakeSession
	events []Event
	evMu   sync.Mutex
	block  bool // Identify refuses everyone
}

func newRig(t *testing.T) *rig {
	t.Helper()
	store, err := auth.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, fake: make(chan *streamtest.FakeSession, 4)}
	hub := stream.New(stream.Config{
		ScreenSize: func() (int, int, error) { return 1080, 2400, nil },
		Defaults:   func() (int, bool, time.Duration) { return 240, false, time.Minute },
		Start: func(ctx context.Context, o scrcpy.Options) (stream.Session, error) {
			f := streamtest.NewFake()
			r.fake <- f
			return f, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go hub.Run(ctx)

	s, err := New(Deps{
		Auth: store,
		Hub:  hub,
		Identify: func(ctx context.Context, remote string) (Identity, error) {
			if r.block {
				return Identity{}, errors.New("not your device")
			}
			return Identity{NodeID: "n1", NodeName: "my-laptop", User: "you@github", IP: "100.64.0.2"}, nil
		},
		HostAllowed: func(h string) bool { return h == r.host },
		DeviceName:  func() string { return "家里的手机" },
		Version:     "v9.9.9",
		Defaults:    func() (int, bool) { return 240, true },
		Battery:     func() (int, bool, bool) { return 86, true, true },
		Route:       func(context.Context, string) string { return "直连 · 23 ms" },
		Audit: func(e Event) {
			r.evMu.Lock()
			r.events = append(r.events, e)
			r.evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.srv = httptest.NewServer(s.Handler())
	t.Cleanup(r.srv.Close)
	r.host = strings.TrimPrefix(r.srv.URL, "http://")
	return r
}

func (r *rig) do(method, path, body, cookie string, hdr map[string]string) (*http.Response, string) {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.srv.URL+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", r.srv.URL)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookieName+"="+cookie)
	}
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	if h, ok := hdr["Host"]; ok {
		req.Host = h
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func sessionCookie(resp *http.Response) string {
	for _, c := range resp.Cookies() {
		if c.Name == cookieName {
			return c.Value
		}
	}
	return ""
}

func TestGuards(t *testing.T) {
	r := newRig(t)

	if resp, _ := r.do("GET", "/", "", "", map[string]string{"Host": "evil.example"}); resp.StatusCode != 403 {
		t.Fatalf("foreign Host header: %d", resp.StatusCode)
	}
	r.block = true
	if resp, _ := r.do("GET", "/", "", "", nil); resp.StatusCode != 403 {
		t.Fatalf("unknown device: %d", resp.StatusCode)
	}
	r.block = false

	resp, body := r.do("GET", "/", "", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "login.js") {
		t.Fatalf("index without login should be the login page")
	}
	for _, h := range []string{"Content-Security-Policy", "X-Frame-Options", "X-Content-Type-Options"} {
		if resp.Header.Get(h) == "" {
			t.Errorf("missing %s", h)
		}
	}
	_, body = r.do("GET", "/api/me", "", "", nil)
	if !strings.Contains(body, `"setup":true`) || !strings.Contains(body, `"node":"my-laptop"`) ||
		!strings.Contains(body, `"version":"v9.9.9"`) || !strings.Contains(body, `"tier":240`) || !strings.Contains(body, `"screen_off":true`) {
		t.Fatalf("me: %s", body)
	}

	// CSRF: wrong origin, missing origin, form encoding.
	if resp, _ := r.do("POST", "/api/setup", `{"pass":"123456"}`, "", map[string]string{"Origin": "http://evil.example"}); resp.StatusCode != 403 {
		t.Fatalf("cross-origin setup: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/api/setup", `{"pass":"123456"}`, "", map[string]string{"Origin": ""}); resp.StatusCode != 403 {
		t.Fatalf("setup without origin: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/api/setup", `pass=123456`, "", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); resp.StatusCode != 415 {
		t.Fatalf("form setup: %d", resp.StatusCode)
	}

	resp, _ = r.do("POST", "/api/setup", `{"pass":"圣诞快乐2026"}`, "", nil)
	tok := sessionCookie(resp)
	if resp.StatusCode != 200 || tok == "" {
		t.Fatalf("setup: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/api/setup", `{"pass":"take-over-1"}`, "", nil); resp.StatusCode != 409 {
		t.Fatalf("second setup must fail: %d", resp.StatusCode)
	}
	if _, body := r.do("GET", "/", "", tok, nil); !strings.Contains(body, "console.js") {
		t.Fatal("logged-in index should be the console")
	}

	resp, body = r.do("POST", "/api/login", `{"pass":"wrong-one"}`, "", nil)
	if resp.StatusCode != 401 || !strings.Contains(body, "还能再试 4 次") {
		t.Fatalf("wrong login: %d %s", resp.StatusCode, body)
	}
	resp, _ = r.do("POST", "/api/login", `{"pass":"圣诞快乐2026"}`, "", nil)
	if resp.StatusCode != 200 || sessionCookie(resp) == "" {
		t.Fatalf("login: %d", resp.StatusCode)
	}

	if resp, _ := r.do("POST", "/api/logout", `{}`, tok, nil); resp.StatusCode != 200 {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if _, body := r.do("GET", "/", "", tok, nil); !strings.Contains(body, "login.js") {
		t.Fatal("token still works after logout")
	}

	r.evMu.Lock()
	defer r.evMu.Unlock()
	kinds := ""
	for _, e := range r.events {
		kinds += e.Kind + ","
	}
	if !strings.Contains(kinds, "denied,") || !strings.Contains(kinds, "setup,") || !strings.Contains(kinds, "login,") || !strings.Contains(kinds, "logout,") {
		t.Fatalf("audit log: %s", kinds)
	}
}

func TestWebSocket(t *testing.T) {
	r := newRig(t)
	resp, _ := r.do("POST", "/api/setup", `{"pass":"圣诞快乐2026"}`, "", nil)
	tok := sessionCookie(resp)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(r.srv.URL, "http") + "/ws"

	if _, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {r.srv.URL}}}); err == nil {
		t.Fatal("websocket without login accepted")
	}
	hdr := http.Header{"Origin": {"http://evil.example"}, "Cookie": {cookieName + "=" + tok}}
	if _, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr}); err == nil {
		t.Fatal("cross-origin websocket accepted")
	}

	hdr.Set("Origin", r.srv.URL)
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()

	var f *streamtest.FakeSession
	select {
	case f = <-r.fake:
	case <-time.After(3 * time.Second):
		t.Fatal("capture did not start")
	}
	f.FeedPicture()

	var texts []string
	var kinds []byte
	for len(kinds) < 3 {
		typ, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v (texts %v)", err, texts)
		}
		if typ == websocket.MessageText {
			texts = append(texts, string(data))
		} else {
			kinds = append(kinds, data[0])
		}
	}
	if !bytes.Equal(kinds, []byte{stream.KindInit, stream.KindKey, stream.KindMedia}) {
		t.Fatalf("binary kinds %v", kinds)
	}
	all := strings.Join(texts, "\n")
	for _, want := range []string{`"t":"hello"`, `"device":"家里的手机"`, `"version":"v9.9.9"`, `"t":"stat"`, `"route":"直连 · 23 ms"`, `"t":"init"`, `"codec":"avc1.42c01e"`} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %s in %s", want, all)
		}
	}

	send := func(v any) {
		b, _ := json.Marshal(v)
		if err := c.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	send(map[string]any{"t": "touch", "a": 0, "id": 1, "x": 0.25, "y": 0.75})
	send(map[string]any{"t": "touch", "a": 0, "id": 99, "x": 0.5, "y": 0.5}) // bad id: ignored
	send(map[string]any{"t": "key", "k": "home"})
	send(map[string]any{"t": "key", "k": "rm -rf"}) // unknown: ignored
	send(map[string]any{"t": "text", "s": "hi"})

	deadline := time.Now().Add(2 * time.Second)
	var sent [][]byte
	for time.Now().Before(deadline) {
		if sent = f.Sent(); len(sent) >= 4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var touches, keys, texts2 int
	for _, m := range sent {
		switch m[0] {
		case scrcpy.TypeInjectTouch:
			touches++
			if x, y := binary.BigEndian.Uint32(m[10:]), binary.BigEndian.Uint32(m[14:]); x != 60 || y != 402 || m[9] != 1 {
				t.Errorf("touch at %d,%d id %d", x, y, m[9])
			}
		case scrcpy.TypeInjectKeycode:
			keys++
		case scrcpy.TypeInjectText:
			texts2++
		}
	}
	if touches != 1 || keys != 2 || texts2 != 1 {
		t.Fatalf("control messages: %d touches, %d key events, %d texts", touches, keys, texts2)
	}
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"win 348x812 | dpr 3":    "win 348x812 | dpr 3",
		"a\nb\x1b[31mc · d":      "ab[31mc  d",
		strings.Repeat("x", 300): strings.Repeat("x", 200),
	} {
		if got := printable(in, 200); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJoinPrefs(t *testing.T) {
	for q, want := range map[string]string{
		"":                "0 <nil>",
		"?tier=720&off=1": "720 true",
		"?tier=x&off=0":   "0 false",
		"?off=yes":        "0 <nil>",
	} {
		p := joinPrefs(httptest.NewRequest("GET", "/ws"+q, nil))
		got := fmt.Sprint(p.Tier, " <nil>")
		if p.ScreenOff != nil {
			got = fmt.Sprint(p.Tier, " ", *p.ScreenOff)
		}
		if got != want {
			t.Errorf("%q: got %s, want %s", q, got, want)
		}
	}
}
