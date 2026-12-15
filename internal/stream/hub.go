// Package stream runs one scrcpy session on demand and fans its video out to
// every connected viewer as fragmented MP4, the format browsers can play
// through Media Source Extensions.
package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"selfrc/internal/fmp4"
	"selfrc/internal/h264"
	"selfrc/internal/scrcpy"
)

// Tier is one of the three quality levels.
type Tier struct {
	Short   int // short side of the video, pixels
	BitRate int
	FPS     int
}

// Tiers are the only allowed quality levels, keyed by short side.
var Tiers = map[int]Tier{
	120: {Short: 120, BitRate: 200_000, FPS: 30},
	240: {Short: 240, BitRate: 500_000, FPS: 30},
	// The MediaTek encoder overshoots by ~22-25% (measured at 60 fps on a
	// scrolling screen), so these are set ~20% under the rate we want on the wire:
	// 360p ≈ 1.0, 480p ≈ 1.5, 720p ≈ 2.4 Mbps actual.
	360: {Short: 360, BitRate: 800_000, FPS: 60},
	480: {Short: 480, BitRate: 1_200_000, FPS: 60},
	720: {Short: 720, BitRate: 2_000_000, FPS: 60},
}

// Binary message kinds sent to viewers (first byte of every binary message).
const (
	KindInit  = 0 // fMP4 initialization segment
	KindMedia = 1 // one fMP4 fragment (moof + mdat) holding one frame
	KindKey   = 2 // like KindMedia, but the frame is a key frame
)

// FrameHold is the duration written for every frame (one hour); see onFrame.
const FrameHold = 3600 * fmp4.Timescale

// Msg is one WebSocket message for a viewer.
type Msg struct {
	Text bool
	Data []byte
}

// Config wires the hub to the device.
type Config struct {
	Jar     string
	RunDir  string
	LogPath string

	// ScreenSize returns the display size in pixels (any orientation).
	ScreenSize func() (w, h int, err error)
	// Defaults are read every time a session starts.
	Defaults func() (tier int, screenOff bool, idle time.Duration)
	// Start replaces scrcpy.Start: tests, and the Windows host (which shares
	// its desktop through the same options).
	Start func(context.Context, scrcpy.Options) (Session, error)
	// Tiers replaces the phone tiers (a computer screen wants bigger ones).
	Tiers map[int]Tier

	Logf func(format string, args ...any)
}

// Session is the part of *scrcpy.Session the hub uses.
type Session interface {
	ReadPacket() (scrcpy.Packet, error)
	Send([]byte) error
	Close()
}

// Hub owns the scrcpy session and the viewers.
type Hub struct {
	cfg  Config
	kick chan struct{}

	mu        sync.Mutex
	viewers   map[*Viewer]struct{}
	sess      Session
	tier      int
	screenOff bool
	state     string // idle, starting, running, error
	lastErr   string
	idleTimer *time.Timer
	bump      int // extra size steps after an encoder refused a tiny size

	// video state
	init      []byte
	initText  []byte
	w, h      int
	seq       uint32
	epoch     time.Time // frame times count from here
	lastTS    uint64    // time of the newest frame, in fmp4.Timescale units
	lastReset time.Time
	clipSeq   uint64

	// stats over the last window
	frames, bytes   int
	fps, kbps       float64
	statsWindowFrom time.Time
}

// Viewer is one connected console. Everything but out is guarded by Hub.mu.
type Viewer struct {
	out      chan Msg
	needInit bool
	needKey  bool
	flow     flow
}

// C delivers the viewer's messages; it is closed when the viewer leaves.
func (v *Viewer) C() <-chan Msg { return v.out }

// New creates a hub; call Run to start its supervisor.
func New(cfg Config) *Hub {
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.Start == nil {
		cfg.Start = func(ctx context.Context, o scrcpy.Options) (Session, error) { return scrcpy.Start(ctx, o) }
	}
	if cfg.Tiers == nil {
		cfg.Tiers = Tiers
	}
	now := time.Now()
	return &Hub{cfg: cfg, kick: make(chan struct{}, 1), viewers: map[*Viewer]struct{}{}, state: "idle", epoch: now, statsWindowFrom: now}
}

// Prefs are what a viewer asks for when it connects (the controller app's
// per-phone settings). Zero values mean "use the phone's defaults". They only
// apply when nobody else is watching, so joining never changes the picture
// under another viewer.
type Prefs struct {
	Tier      int   // 0: default
	ScreenOff *bool // nil: default
}

// Join adds a viewer and starts the video if needed.
func (h *Hub) Join() *Viewer { return h.JoinWith(Prefs{}) }

// JoinWith is Join with the viewer's own tier and screen-off wishes.
func (h *Hub) JoinWith(p Prefs) *Viewer {
	v := &Viewer{out: make(chan Msg, 120), needInit: true, needKey: true}
	h.mu.Lock()
	first := len(h.viewers) == 0
	if first && h.sess == nil {
		tier, screenOff, _ := h.cfg.Defaults()
		h.tier, h.screenOff, h.bump = tier, screenOff, 0
	}
	var restart Session // a session still idling from the last viewer
	power := false
	if first {
		if _, ok := h.cfg.Tiers[p.Tier]; ok && p.Tier != h.tier {
			h.tier, h.bump = p.Tier, 0
			restart = h.sess
		}
		if p.ScreenOff != nil && *p.ScreenOff != h.screenOff {
			h.screenOff = *p.ScreenOff
			power = h.sess != nil
		}
	}
	off := h.screenOff
	h.viewers[v] = struct{}{}
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	h.requestKeyLocked()
	h.mu.Unlock()
	if power {
		_ = h.send(scrcpy.SetDisplayPower(!off))
	}
	if restart != nil {
		restart.Close() // Run starts a new one with the new tier
	}
	h.wake()
	return v
}

// Leave removes a viewer. The session keeps running for the idle period so a
// quick reconnect does not restart the encoder.
func (h *Hub) Leave(v *Viewer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.viewers[v]; !ok {
		return
	}
	delete(h.viewers, v)
	close(v.out)
	f := &v.flow
	if f.sent > 0 {
		h.cfg.Logf("stream: viewer left: %d frames sent, %d held back (link backed up), round trip %v (best %v)",
			f.sent, f.skipped, f.srtt.Round(time.Millisecond), f.minRTT.Round(time.Millisecond))
	}
	if len(h.viewers) == 0 {
		_, _, idle := h.cfg.Defaults()
		h.idleTimer = time.AfterFunc(idle, h.stopIfIdle)
	}
}

func (h *Hub) stopIfIdle() {
	h.mu.Lock()
	sess := h.sess
	idle := len(h.viewers) == 0
	h.mu.Unlock()
	if idle && sess != nil {
		h.cfg.Logf("stream: no viewers, stopping capture")
		sess.Close()
	}
}

// Run supervises the scrcpy session until ctx ends.
func (h *Hub) Run(ctx context.Context) {
	backoff := time.Second
	for {
		for !h.wanted() {
			select {
			case <-ctx.Done():
				return
			case <-h.kick:
			}
		}
		opts, err := h.options()
		if err == nil {
			h.setState("starting", "")
			var sess Session
			sess, err = h.cfg.Start(ctx, opts)
			if err == nil {
				backoff = time.Second
				gotFrame := h.serve(ctx, sess)
				sess.Close()
				h.mu.Lock()
				h.sess = nil
				h.mu.Unlock()
				if ctx.Err() != nil {
					return
				}
				if gotFrame || !h.wanted() {
					h.setState("idle", "")
					continue
				}
				err = errors.New("编码器没有出画面")
			}
		}
		h.cfg.Logf("stream: %v", err)
		h.mu.Lock()
		if h.bump < 4 {
			h.bump++ // some hardware encoders refuse very small sizes
		}
		h.mu.Unlock()
		h.setState("error", err.Error())
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > 15*time.Second {
			backoff = 15 * time.Second
		}
	}
}

func (h *Hub) wanted() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.viewers) > 0
}

func (h *Hub) wake() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

func (h *Hub) options() (scrcpy.Options, error) {
	h.mu.Lock()
	tier, bump := h.cfg.Tiers[h.tier], h.bump
	h.mu.Unlock()
	if tier.Short == 0 {
		tier = h.cfg.Tiers[240]
		if tier.Short == 0 {
			tier = h.cfg.Tiers[TierNames(h.cfg.Tiers)[0]] // the smallest
		}
	}
	w, hh, err := h.cfg.ScreenSize()
	if err != nil || w <= 0 || hh <= 0 {
		w, hh = 9, 20 // typical phone shape
	}
	return scrcpy.Options{
		Jar:             h.cfg.Jar,
		RunDir:          h.cfg.RunDir,
		LogPath:         h.cfg.LogPath,
		MaxSize:         MaxSize(tier.Short, w, hh) + bump*16,
		BitRate:         tier.BitRate,
		MaxFPS:          tier.FPS,
		PowerOffOnClose: true,
	}, nil
}

// MaxSize converts a short-side target into scrcpy's max_size (long side),
// keeping the screen's aspect ratio and a multiple of 8.
func MaxSize(short, w, h int) int {
	long, sh := w, h
	if sh > long {
		long, sh = sh, long
	}
	v := (short*long + sh/2) / sh
	return (v + 7) / 8 * 8
}

// serve pumps packets from one session; it reports whether any frame came.
func (h *Hub) serve(ctx context.Context, sess Session) bool {
	h.mu.Lock()
	h.sess = sess
	off := h.screenOff
	h.lastReset = time.Time{}
	h.mu.Unlock()
	if off {
		_ = sess.Send(scrcpy.SetDisplayPower(false))
	}

	stop := context.AfterFunc(ctx, sess.Close)
	defer stop()

	gotFrame := false
	for {
		p, err := sess.ReadPacket()
		if err != nil {
			return gotFrame
		}
		if p.Config {
			h.onConfig(p.Data)
			continue
		}
		if !gotFrame {
			gotFrame = true
			h.mu.Lock()
			h.bump = 0
			h.mu.Unlock()
			h.setState("running", "")
		}
		h.onFrame(p)
	}
}

func (h *Hub) onConfig(data []byte) {
	sps, pps, err := h264.ParamSets(data)
	if err != nil {
		h.cfg.Logf("stream: %v", err)
		return
	}
	info, err := h264.ParseSPS(sps)
	if err != nil {
		h.cfg.Logf("stream: %v", err)
		return
	}
	init, err := fmp4.Init(info.Width, info.Height, sps, pps)
	if err != nil {
		h.cfg.Logf("stream: %v", err)
		return
	}
	text, _ := json.Marshal(map[string]any{"t": "init", "codec": info.CodecString(), "w": info.Width, "h": info.Height})

	h.mu.Lock()
	defer h.mu.Unlock()
	if bytes.Equal(init, h.init) {
		return
	}
	h.init = init
	h.initText = text
	h.w, h.h = info.Width, info.Height
	for v := range h.viewers {
		v.needInit, v.needKey = true, true
	}
}

func (h *Hub) onFrame(p scrcpy.Packet) {
	sample := h264.ToAVCC(p.Data)
	if len(sample) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.init == nil {
		return
	}
	// Frames carry the time they reached us rather than a frame count, and
	// each one claims to last an hour. The browser's clock then runs in step
	// with the phone, never runs out of picture while the screen is still
	// (which would make it pause and buffer before showing the next change),
	// and a new frame simply takes over from the previous one.
	ts := uint64(time.Since(h.epoch) / (time.Second / fmp4.Timescale))
	if ts <= h.lastTS {
		ts = h.lastTS + 1
	}
	h.lastTS = ts
	h.seq++
	frag := fmp4.Fragment(h.seq, ts, FrameHold, p.Key, sample)
	kind := byte(KindMedia)
	if p.Key {
		kind = KindKey
	}
	msg := Msg{Data: append([]byte{kind}, frag...)}

	h.frames++
	h.bytes += len(p.Data)
	if el := time.Since(h.statsWindowFrom); el >= 2*time.Second {
		h.fps = float64(h.frames) / el.Seconds()
		h.kbps = float64(h.bytes*8) / el.Seconds() / 1000
		h.frames, h.bytes, h.statsWindowFrom = 0, 0, time.Now()
	}

	now := time.Now()
	for v := range h.viewers {
		f := &v.flow
		if v.needKey {
			// Wait for a key frame, and for the link to drain first if it
			// was backed up; ask the encoder for one once it has.
			if f.backedUp(now) {
				f.skipped++
				continue
			}
			if !p.Key {
				h.requestKeyLocked()
				continue
			}
			if v.needInit {
				if !v.trySend(Msg{Text: true, Data: h.initText}) || !v.trySend(Msg{Data: append([]byte{KindInit}, h.init...)}) {
					continue
				}
				v.needInit = false
			}
			v.needKey = false
		} else if f.backedUp(now) {
			v.needKey = true // frames are piling up on the way: stop and start over later
			f.skipped++
			continue
		}
		if !v.trySend(msg) {
			v.needKey = true // the connection is not even taking frames: skip to the next key frame
			h.requestKeyLocked()
			continue
		}
		f.onSent(now)
	}
}

// Ack records that the viewer's browser has received its first n frames.
func (h *Hub) Ack(v *Viewer, n uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.viewers[v]; !ok {
		return
	}
	now := time.Now()
	v.flow.onAck(n, now)
	if v.needKey && !v.flow.backedUp(now) {
		h.requestKeyLocked() // drained after a backup: resume without waiting for the screen to change
	}
}

// RoundTrip is the smoothed time from sending a frame to the viewer until it
// confirmed receiving it (0 before the first confirmation).
func (h *Hub) RoundTrip(v *Viewer) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return v.flow.srtt
}

func (v *Viewer) trySend(m Msg) bool {
	select {
	case v.out <- m:
		return true
	default:
		return false
	}
}

// RequestKey asks for a fresh key frame; a viewer whose player lost its
// place (for example after the browser dropped buffered video) uses it.
func (h *Hub) RequestKey() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requestKeyLocked()
}

// requestKeyLocked asks the encoder for a fresh key frame (at most once a second).
func (h *Hub) requestKeyLocked() {
	if h.sess == nil || time.Since(h.lastReset) < time.Second {
		return
	}
	h.lastReset = time.Now()
	sess := h.sess
	go func() { _ = sess.Send(scrcpy.Simple(scrcpy.TypeResetVideo)) }()
}

func (h *Hub) setState(state, errText string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state == state && h.lastErr == errText {
		return
	}
	h.state, h.lastErr = state, errText
	text, _ := json.Marshal(map[string]any{"t": "video", "state": state, "error": errText})
	for v := range h.viewers {
		v.trySend(Msg{Text: true, Data: text})
	}
}

// Stats is a snapshot for status displays.
type Stats struct {
	State   string  `json:"state"`
	Error   string  `json:"error,omitempty"`
	Tier    int     `json:"tier"`
	W       int     `json:"w"`
	H       int     `json:"h"`
	FPS     float64 `json:"fps"`
	Kbps    float64 `json:"kbps"`
	Viewers int     `json:"viewers"`
	Screen  bool    `json:"screen_off"`
}

// Stats returns the current numbers.
func (h *Hub) Stats() Stats {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := Stats{State: h.state, Error: h.lastErr, Tier: h.tier, W: h.w, H: h.h, Viewers: len(h.viewers), Screen: h.screenOff}
	if h.state == "running" && time.Since(h.statsWindowFrom) < 5*time.Second {
		s.FPS, s.Kbps = h.fps, h.kbps
	}
	return s
}

// ErrNoVideo means there is no running session to control.
var ErrNoVideo = errors.New("画面还没开始")

func (h *Hub) send(msg []byte) error {
	h.mu.Lock()
	sess := h.sess
	h.mu.Unlock()
	if sess == nil {
		return ErrNoVideo
	}
	return sess.Send(msg)
}

// Touch injects a finger event; x and y are 0..1 across the picture.
func (h *Hub) Touch(action uint8, pointer int, x, y float64) error {
	h.mu.Lock()
	w, hh := h.w, h.h
	h.mu.Unlock()
	if w == 0 || hh == 0 {
		return ErrNoVideo
	}
	pressure := 1.0
	if action == scrcpy.ActionUp {
		pressure = 0
	}
	px, py := clampPixel(x, w), clampPixel(y, hh)
	return h.send(scrcpy.InjectTouch(action, uint64(pointer), px, py, uint16(w), uint16(hh), pressure, 0, 0))
}

// Scroll injects a wheel event at x, y (0..1); dx, dy in notches.
func (h *Hub) Scroll(x, y, dx, dy float64) error {
	h.mu.Lock()
	w, hh := h.w, h.h
	h.mu.Unlock()
	if w == 0 || hh == 0 {
		return ErrNoVideo
	}
	return h.send(scrcpy.InjectScroll(clampPixel(x, w), clampPixel(y, hh), uint16(w), uint16(hh), dx, dy, 0))
}

func clampPixel(f float64, size int) int32 {
	v := int32(f * float64(size))
	if v < 0 {
		v = 0
	}
	if v >= int32(size) {
		v = int32(size) - 1
	}
	return v
}

// Key presses and releases an Android key.
func (h *Hub) Key(code int32) error {
	if err := h.send(scrcpy.InjectKeycode(scrcpy.ActionDown, code, 0, 0)); err != nil {
		return err
	}
	return h.send(scrcpy.InjectKeycode(scrcpy.ActionUp, code, 0, 0))
}

// Text types text into the focused field; anything the key map cannot type
// (Chinese, emoji, newlines) goes through the clipboard and a paste.
func (h *Hub) Text(s string) error {
	if s == "" {
		return nil
	}
	if scrcpy.IsTypeable(s) && len(s) <= scrcpy.InjectTextMax {
		return h.send(scrcpy.InjectText(s))
	}
	h.mu.Lock()
	h.clipSeq++
	seq := h.clipSeq
	h.mu.Unlock()
	return h.send(scrcpy.SetClipboard(seq, s, true))
}

// Raw sends a control message as it is (the desktop ones from
// internal/desktop).
func (h *Hub) Raw(msg []byte) error { return h.send(msg) }

// Simple sends a payload-less control message (panels, rotate).
func (h *Hub) Simple(typ byte) error { return h.send(scrcpy.Simple(typ)) }

// SetScreenOff turns the physical display off or on while the video runs.
func (h *Hub) SetScreenOff(off bool) error {
	h.mu.Lock()
	h.screenOff = off
	h.mu.Unlock()
	return h.send(scrcpy.SetDisplayPower(!off))
}

// TierNames lists the short sides of a tier table, smallest first.
func TierNames(tiers map[int]Tier) []int {
	out := make([]int, 0, len(tiers))
	for k := range tiers {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// SetTier switches quality; the session restarts with the new size.
func (h *Hub) SetTier(t int) error {
	if _, ok := h.cfg.Tiers[t]; !ok {
		var names []string
		for _, n := range TierNames(h.cfg.Tiers) {
			names = append(names, strconv.Itoa(n)+"p")
		}
		return errors.New("只有 " + strings.Join(names, " / "))
	}
	h.mu.Lock()
	if h.tier == t {
		h.mu.Unlock()
		return nil
	}
	h.tier, h.bump = t, 0
	sess := h.sess
	h.mu.Unlock()
	if sess != nil {
		sess.Close() // Run starts a new one right away
	}
	return nil
}
