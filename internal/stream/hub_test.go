package stream

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"

	"selfrc/internal/scrcpy"
	"selfrc/internal/stream/streamtest"
)

func recv(t *testing.T, v *Viewer) Msg {
	t.Helper()
	select {
	case m := <-v.C():
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a message")
	}
	return Msg{}
}

// fragTiming reads the start time (tfdt) and duration (trun) of a fragment.
func fragTiming(t *testing.T, frag []byte) (start uint64, dur uint32) {
	t.Helper()
	i := bytes.Index(frag, []byte("tfdt"))
	j := bytes.Index(frag, []byte("trun"))
	if i < 0 || j < 0 || frag[i+4] != 1 {
		t.Fatalf("unexpected fragment layout")
	}
	return binary.BigEndian.Uint64(frag[i+8:]), binary.BigEndian.Uint32(frag[j+16:])
}

func TestHubPipeline(t *testing.T) {
	sessions := make(chan *streamtest.FakeSession, 4)
	var gotOpts scrcpy.Options
	h := New(Config{
		ScreenSize: func() (int, int, error) { return 1080, 2400, nil },
		Defaults:   func() (int, bool, time.Duration) { return 240, true, 50 * time.Millisecond },
		Start: func(ctx context.Context, o scrcpy.Options) (Session, error) {
			gotOpts = o
			f := streamtest.NewFake()
			sessions <- f
			return f, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Run(ctx)

	v := h.Join()
	var f *streamtest.FakeSession
	select {
	case f = <-sessions:
	case <-time.After(2 * time.Second):
		t.Fatal("session not started")
	}
	if gotOpts.MaxSize != 536 || gotOpts.MaxFPS != 30 || gotOpts.BitRate != 500_000 {
		t.Fatalf("options %+v", gotOpts)
	}

	f.Pkts <- scrcpy.Packet{Config: true, Data: streamtest.ConfigPacket()}
	f.Pkts <- scrcpy.Packet{Data: []byte{0, 0, 0, 1, 0x41, 9}} // delta before any key: dropped
	f.Pkts <- scrcpy.Packet{Key: true, Data: []byte{0, 0, 0, 1, 0x65, 1, 2}}
	f.Pkts <- scrcpy.Packet{Data: []byte{0, 0, 0, 1, 0x41, 3}}

	// The state change may arrive before or after init; skip it.
	var m Msg
	for {
		m = recv(t, v)
		if !(m.Text && json.Valid(m.Data) && string(m.Data[:12]) == `{"error":"",`) {
			break
		}
	}
	var init struct {
		T     string
		Codec string
		W, H  int
	}
	if !m.Text || json.Unmarshal(m.Data, &init) != nil || init.T != "init" || init.W != 240 || init.H != 536 || init.Codec != "avc1.42c01e" {
		t.Fatalf("init text: %s", m.Data)
	}
	if m = recv(t, v); m.Text || m.Data[0] != KindInit {
		t.Fatalf("want init segment, got %v", m.Data[:1])
	}
	if m = recv(t, v); m.Text || m.Data[0] != KindKey {
		t.Fatalf("want key fragment")
	}
	keyTime, keyDur := fragTiming(t, m.Data[1:])
	if m = recv(t, v); m.Text || m.Data[0] != KindMedia {
		t.Fatalf("want delta fragment")
	}
	nextTime, _ := fragTiming(t, m.Data[1:])
	if keyDur != FrameHold || nextTime <= keyTime {
		t.Fatalf("frame times %d then %d, duration %d", keyTime, nextTime, keyDur)
	}

	if err := h.Touch(scrcpy.ActionDown, 0, 0.5, 0.5); err != nil {
		t.Fatal(err)
	}
	if err := h.Text("你好"); err != nil {
		t.Fatal(err)
	}
	sent := f.Sent()
	touch := sent[len(sent)-2]
	if x, y := binary.BigEndian.Uint32(touch[10:]), binary.BigEndian.Uint32(touch[14:]); x != 120 || y != 268 {
		t.Fatalf("touch at %d,%d", x, y)
	}
	if w, hh := binary.BigEndian.Uint16(touch[18:]), binary.BigEndian.Uint16(touch[20:]); w != 240 || hh != 536 {
		t.Fatalf("touch frame %dx%d", w, hh)
	}
	var types []byte
	for _, m := range f.Sent() {
		types = append(types, m[0])
	}
	if types[0] != scrcpy.TypeSetDisplayPower {
		t.Fatalf("screen should be turned off first, sent %v", types)
	}
	if types[len(types)-1] != scrcpy.TypeSetClipboard {
		t.Fatalf("non-ASCII text should paste through the clipboard, sent %v", types)
	}

	// A viewer can ask for a key frame; the request goes out as RESET_VIDEO
	// (at most once a second, and the early delta frame already asked once).
	time.Sleep(time.Second)
	h.RequestKey()
	deadline := time.Now().Add(2 * time.Second)
	for {
		sent := f.Sent()
		if last := sent[len(sent)-1]; len(last) == 1 && last[0] == scrcpy.TypeResetVideo {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RequestKey did not reset the video")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Switching tier restarts the session with the new size.
	if err := h.SetTier(360); err != nil {
		t.Fatal(err)
	}
	select {
	case f = <-sessions:
	case <-time.After(2 * time.Second):
		t.Fatal("session not restarted")
	}
	if gotOpts.MaxSize != 800 {
		t.Fatalf("360p max size %d", gotOpts.MaxSize)
	}

	// Leaving stops the capture after the idle period.
	h.Leave(v)
	select {
	case <-f.Closed:
	case <-time.After(2 * time.Second):
		t.Fatal("session not stopped after idle")
	}
	if err := h.SetTier(999); err == nil {
		t.Fatal("unknown tier accepted")
	}
}

func TestMaxSize(t *testing.T) {
	cases := []struct{ short, w, h, want int }{
		{120, 1080, 2400, 272},
		{240, 1080, 2400, 536},
		{360, 1080, 2400, 800},
		{240, 2400, 1080, 536}, // landscape report
		{360, 720, 1280, 640},
	}
	for _, c := range cases {
		if got := MaxSize(c.short, c.w, c.h); got != c.want {
			t.Errorf("MaxSize(%d, %dx%d) = %d, want %d", c.short, c.w, c.h, got, c.want)
		}
	}
}

func TestJoinWithPrefs(t *testing.T) {
	sizes := make(chan int, 4)
	sessions := make(chan *streamtest.FakeSession, 4)
	h := New(Config{
		ScreenSize: func() (int, int, error) { return 1080, 2400, nil },
		Defaults:   func() (int, bool, time.Duration) { return 240, true, 5 * time.Second },
		Start: func(ctx context.Context, o scrcpy.Options) (Session, error) {
			f := streamtest.NewFake()
			sizes <- o.MaxSize
			sessions <- f
			return f, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Run(ctx)

	next := func() (int, *streamtest.FakeSession) {
		t.Helper()
		select {
		case n := <-sizes:
			f := <-sessions
			for i := 0; i < 200; i++ { // wait until the hub serves it
				h.mu.Lock()
				s := h.sess
				h.mu.Unlock()
				if s == Session(f) {
					return n, f
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatal("session not served")
		case <-time.After(2 * time.Second):
			t.Fatal("session not started")
		}
		return 0, nil
	}
	powerOff := func(f *streamtest.FakeSession) bool {
		for _, b := range f.Sent() {
			if bytes.Equal(b, scrcpy.SetDisplayPower(false)) {
				return true
			}
		}
		return false
	}
	yes, no := true, false

	// First viewer: its wishes beat the phone's defaults.
	v := h.JoinWith(Prefs{Tier: 720, ScreenOff: &no})
	n, f := next()
	if n != 1600 || powerOff(f) {
		t.Fatalf("first join: size %d, screen off %v", n, powerOff(f))
	}
	// Let it show a frame, or the hub takes the restart below for an encoder
	// that refused the size and bumps it.
	f.Pkts <- scrcpy.Packet{Config: true, Data: streamtest.ConfigPacket()}
	f.Pkts <- scrcpy.Packet{Key: true, Data: []byte{0, 0, 0, 1, 0x65, 1, 2}}
	for m := recv(t, v); m.Text || m.Data[0] != KindKey; m = recv(t, v) {
	}
	// A second viewer must not change the picture under the first.
	v2 := h.JoinWith(Prefs{Tier: 120, ScreenOff: &yes})
	select {
	case <-f.Closed:
		t.Fatal("second viewer restarted the session")
	case <-time.After(100 * time.Millisecond):
	}
	h.Leave(v2)
	h.Leave(v)

	// Back during the idle period with other wishes: restart at the new tier.
	v = h.JoinWith(Prefs{Tier: 240, ScreenOff: &yes})
	select {
	case <-f.Closed:
	case <-time.After(2 * time.Second):
		t.Fatal("idle session not restarted for the new tier")
	}
	n, f = next()
	if n != 536 {
		t.Fatalf("rejoin size %d", n)
	}
	for i := 0; i < 100 && !powerOff(f); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if !powerOff(f) {
		t.Fatal("screen not turned off")
	}
	h.Leave(v)

	// No wishes: same as Join, defaults for a fresh session.
	h.mu.Lock()
	h.tier = 480
	h.mu.Unlock()
	if p := (Prefs{Tier: 999}); p.Tier != 0 {
		v = h.JoinWith(p) // unknown tier is ignored
		h.mu.Lock()
		tier := h.tier
		h.mu.Unlock()
		if tier != 480 {
			t.Fatalf("unknown tier changed the tier to %d", tier)
		}
		h.Leave(v)
	}
}
