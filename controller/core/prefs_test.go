package core

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrefs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	loadPrefs(path)
	const dns = "selfrc-a.example.ts.net"

	if err := SavePrefs(`{"dns":"` + dns + `","note":"  客厅\n的手机 ","tier":480,"off":false,"taps":true}`); err != nil {
		t.Fatal(err)
	}
	p := prefsFor(dns)
	if p.Note != "客厅的手机" || p.Tier != 480 || p.Off == nil || *p.Off || p.Taps == nil || !*p.Taps {
		t.Fatalf("saved %+v", p)
	}
	if q := p.query(); q != "?off=0&taps=1&tier=480" {
		t.Fatalf("query %q", q)
	}

	// It survives a restart.
	loadPrefs(path)
	if prefsFor(dns).Note != "客厅的手机" {
		t.Fatal("not persisted")
	}

	for _, bad := range []string{
		`{"note":"x"}`,                      // no device
		`{"dns":"` + dns + `","tier":1080}`, // no such tier
		`{"dns":"` + dns + `","note":"` + strings.Repeat("长", 25) + `"}`,
		`not json`,
	} {
		if SavePrefs(bad) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if prefsFor(dns).Tier != 480 {
		t.Fatal("a rejected save changed the settings")
	}

	// Only some fields: the rest go back to the phone's defaults.
	if err := SavePrefs(`{"dns":"` + dns + `","note":"卧室"}`); err != nil {
		t.Fatal(err)
	}
	if p := prefsFor(dns); p.Tier != 0 || p.Off != nil || p.query() != "" {
		t.Fatalf("partial save kept %+v", p)
	}
	// Nothing left: forgotten.
	if err := SavePrefs(`{"dns":"` + dns + `"}`); err != nil {
		t.Fatal(err)
	}
	loadPrefs(path)
	if len(prefs) != 0 {
		t.Fatalf("still stored: %v", prefs)
	}
}

func TestDeviceJSON(t *testing.T) {
	off := true
	d := device{Name: "selfrc-a", Title: "A", DNS: "a", Online: true,
		phonePrefs: phonePrefs{Note: "客厅", Tier: 720},
		phoneInfo:  phoneInfo{Asked: true, Version: "v0.1.13", DefTier: 240, DefOff: &off}}
	b, _ := json.Marshal(d)
	for _, want := range []string{`"note":"客厅"`, `"tier":720`, `"version":"v0.1.13"`, `"def_tier":240`, `"def_off":true`, `"asked":true`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s in %s", want, b)
		}
	}
}

// The one-time link the app opens hands the phone's settings to the console.
func TestOpenRedirect(t *testing.T) {
	loadPrefs(filepath.Join(t.TempDir(), "prefs.json"))
	const dns = "selfrc-b.example.ts.net"
	if err := SavePrefs(`{"dns":"` + dns + `","tier":720,"off":true}`); err != nil {
		t.Fatal(err)
	}
	p, err := newProxy(nil, dns) // never dials in this test
	if err != nil {
		t.Fatal(err)
	}
	defer p.ln.Close()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := "http://" + p.ln.Addr().String()
	resp, err := c.Get(base + "/__selfrc_open?k=" + p.key)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusFound || loc != "/?off=1&tier=720" {
		t.Fatalf("got %d to %q", resp.StatusCode, loc)
	}
	if resp, err = c.Get(base + "/__selfrc_open?k=wrong"); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong key: %v %v", resp.StatusCode, err)
	}
	resp.Body.Close()
}
