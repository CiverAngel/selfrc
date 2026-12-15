package core

// Per-phone settings the owner keeps in the app (a note, how to connect), and
// what each phone reports about itself (its module version and defaults).
// The settings live next to the Tailscale state in prefs.json.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"tailscale.com/tsnet"
)

// phonePrefs is what the owner set for one phone. Zero values mean "the
// phone's own default".
type phonePrefs struct {
	Note string `json:"note,omitempty"` // shown instead of the model name
	Tier int    `json:"tier,omitempty"` // 120, 240, 360, 480 or 720
	Off  *bool  `json:"off,omitempty"`  // turn the phone's screen off while connected
	Taps *bool  `json:"taps,omitempty"` // show where you tap
}

const maxNote = 24 // characters

var (
	pmu       sync.Mutex // guards the vars below; never held while taking mu
	prefsPath string
	prefs     = map[string]phonePrefs{} // by device DNS name
	infos     = map[string]*infoEntry{} // by device DNS name
)

func loadPrefs(path string) {
	pmu.Lock()
	defer pmu.Unlock()
	prefsPath = path
	prefs = map[string]phonePrefs{}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if err := json.Unmarshal(b, &prefs); err != nil {
		prefs = map[string]phonePrefs{}
		if logger != nil {
			logger.Printf("prefs: %v", err)
		}
	}
}

func prefsFor(dns string) phonePrefs {
	pmu.Lock()
	defer pmu.Unlock()
	return prefs[dns]
}

// SavePrefs stores one phone's settings. arg is JSON:
//
//	{"dns": "selfrc-x.tailnet.ts.net", "note": "客厅", "tier": 480, "off": true, "taps": false}
//
// Fields left out go back to the phone's defaults; with none left the phone
// is forgotten.
func SavePrefs(arg string) error {
	var in struct {
		DNS string `json:"dns"`
		phonePrefs
	}
	if err := json.Unmarshal([]byte(arg), &in); err != nil {
		return errors.New("设置的格式不对")
	}
	if in.DNS == "" {
		return errors.New("没说是哪台设备")
	}
	p, err := in.phonePrefs.clean()
	if err != nil {
		return err
	}
	pmu.Lock()
	defer pmu.Unlock()
	if prefsPath == "" {
		return errors.New("not started")
	}
	next := make(map[string]phonePrefs, len(prefs)+1)
	for k, v := range prefs {
		next[k] = v
	}
	if p.empty() {
		delete(next, in.DNS)
	} else {
		next[in.DNS] = p
	}
	b, _ := json.MarshalIndent(next, "", "  ")
	tmp := prefsPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, prefsPath); err != nil {
		return err
	}
	prefs = next
	return nil
}

func (p phonePrefs) clean() (phonePrefs, error) {
	p.Note = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, p.Note))
	if utf8.RuneCountInString(p.Note) > maxNote {
		return p, fmt.Errorf("备注最多 %d 个字", maxNote)
	}
	switch p.Tier {
	case 0, 120, 240, 360, 480, 720, 1080, 1440, 2160: // the last three: computers
	default:
		return p, errors.New("画质只有 120p 到 720p（电脑还有 1080p、1440p、原画）")
	}
	return p, nil
}

func (p phonePrefs) empty() bool { return p.Note == "" && p.Tier == 0 && p.Off == nil && p.Taps == nil }

// query is how the console gets them: "?off=1&taps=0&tier=480", or "".
func (p phonePrefs) query() string {
	v := url.Values{}
	if p.Tier != 0 {
		v.Set("tier", strconv.Itoa(p.Tier))
	}
	if p.Off != nil {
		v.Set("off", bit(*p.Off))
	}
	if p.Taps != nil {
		v.Set("taps", bit(*p.Taps))
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

func bit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// phoneInfo is what a device says about itself on /api/me.
type phoneInfo struct {
	Asked   bool   `json:"asked,omitempty"`    // we got an answer (old modules send no version)
	Kind    string `json:"kind,omitempty"`     // "desktop" for a computer, "" for a phone
	Version string `json:"version,omitempty"`  // module version, e.g. v0.1.13
	DefTier int    `json:"def_tier,omitempty"` // tier a new session starts with
	DefOff  *bool  `json:"def_off,omitempty"`  // whether it turns its screen off by itself
}

type infoEntry struct {
	info phoneInfo
	next time.Time // when to ask again
	busy bool
}

const (
	infoTTL   = 2 * time.Minute
	infoRetry = 15 * time.Second
)

// infoFor returns what we last heard from the phone and, when that is old,
// asks again in the background; the list refreshes every few seconds, so the
// answer shows up on the next refresh.
func infoFor(dns string, online bool) phoneInfo {
	s := server() // before pmu: Start takes mu, then pmu
	pmu.Lock()
	defer pmu.Unlock()
	e := infos[dns]
	if e == nil {
		e = &infoEntry{}
		infos[dns] = e
	}
	if online && s != nil && !e.busy && time.Now().After(e.next) {
		e.busy = true
		go func() {
			info, err := askPhone(s, dns)
			pmu.Lock()
			e.busy = false
			if err == nil {
				e.info, e.next = info, time.Now().Add(infoTTL)
			} else {
				e.next = time.Now().Add(infoRetry)
			}
			pmu.Unlock()
			if err != nil && logger != nil {
				logger.Printf("info %s: %v", dns, err)
			}
		}()
	}
	return e.info
}

func askPhone(s *tsnet.Server, dns string) (phoneInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+dns+"/api/me", nil)
	if err != nil {
		return phoneInfo{}, err
	}
	c := &http.Client{Transport: &http.Transport{DialContext: s.Dial, DisableKeepAlives: true}}
	resp, err := c.Do(req)
	if err != nil {
		return phoneInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return phoneInfo{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var me struct {
		Kind      string `json:"kind"`
		Version   string `json:"version"`
		Tier      int    `json:"tier"`
		ScreenOff *bool  `json:"screen_off"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&me); err != nil {
		return phoneInfo{}, err
	}
	return phoneInfo{Asked: true, Kind: me.Kind, Version: me.Version, DefTier: me.Tier, DefOff: me.ScreenOff}, nil
}

func server() *tsnet.Server {
	mu.Lock()
	defer mu.Unlock()
	return srv
}
