package stream

import (
	"context"
	"testing"
	"time"

	"selfrc/internal/scrcpy"
	"selfrc/internal/stream/streamtest"
)

func TestFlowLimits(t *testing.T) {
	var f flow
	t0 := time.Unix(1000, 0)

	// A browser that never acknowledges (an old page) is left alone.
	for i := 0; i < 600; i++ {
		f.onSent(t0)
	}
	if f.backedUp(t0.Add(time.Hour)) {
		t.Fatal("old pages must not be flow-controlled")
	}

	// Steady 400 ms round trips.
	f = flow{}
	now := t0
	for i := 0; i < 50; i++ {
		f.onSent(now)
		f.onAck(f.sent, now.Add(400*time.Millisecond))
		now = now.Add(33 * time.Millisecond)
	}
	if f.srtt != 400*time.Millisecond || f.minRTT != 400*time.Millisecond {
		t.Fatalf("srtt %v min %v", f.srtt, f.minRTT)
	}
	if l := f.lagLimit(); l != 900*time.Millisecond {
		t.Fatalf("limit %v, want best round trip + %v", l, lagFloor)
	}

	// Frames stop being acknowledged: fine for a while, then backed up.
	f.onSent(now)
	if f.backedUp(now.Add(800 * time.Millisecond)) {
		t.Fatal("backed up too early")
	}
	if !f.backedUp(now.Add(950 * time.Millisecond)) {
		t.Fatal("should be backed up after the limit")
	}
	f.onAck(f.sent, now.Add(960*time.Millisecond))
	if f.backedUp(now.Add(time.Second)) {
		t.Fatal("nothing on the way any more")
	}

	// Stale or impossible acknowledgements are ignored.
	acked := f.acked
	f.onAck(acked-1, now)
	f.onAck(f.sent+5, now)
	if f.acked != acked {
		t.Fatalf("acked moved to %d", f.acked)
	}

	// Very jittery links get a wider allowance, but never past the ceiling.
	f.srtt, f.rttvar = 3*time.Second, 2*time.Second
	if l := f.lagLimit(); l != lagCeiling {
		t.Fatalf("limit %v, want ceiling", l)
	}
}

// A browser that stops acknowledging gets no more frames once the link
// counts as backed up; when it catches up, the hub asks for a key frame and
// the viewer resumes from it.
func TestHubHoldsBackWhenBackedUp(t *testing.T) {
	sessions := make(chan *streamtest.FakeSession, 1)
	h := New(Config{
		ScreenSize: func() (int, int, error) { return 1080, 2400, nil },
		Defaults:   func() (int, bool, time.Duration) { return 120, false, time.Minute },
		Start: func(ctx context.Context, o scrcpy.Options) (Session, error) {
			f := streamtest.NewFake()
			sessions <- f
			return f, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Run(ctx)
	v := h.Join()
	f := <-sessions

	f.FeedPicture() // config, key, delta
	media := 0
	for media < 2 {
		if m := recv(t, v); !m.Text && m.Data[0] != KindInit {
			media++
		}
	}
	time.Sleep(5 * time.Millisecond)
	h.Ack(v, 2) // quick round trip: limit is about lagFloor
	if rtt := h.RoundTrip(v); rtt <= 0 || rtt > 200*time.Millisecond {
		t.Fatalf("round trip %v", rtt)
	}

	delta := scrcpy.Packet{Data: []byte{0, 0, 0, 1, 0x41, 7}}
	f.Pkts <- delta // frame 3: sent, never acknowledged
	recv(t, v)
	time.Sleep(lagFloor + 100*time.Millisecond)
	f.Pkts <- delta                                                       // held back
	f.Pkts <- scrcpy.Packet{Key: true, Data: []byte{0, 0, 0, 1, 0x65, 8}} // still backed up: held back too
	time.Sleep(50 * time.Millisecond)
	select {
	case m := <-v.C():
		t.Fatalf("got a frame while backed up: %v", m.Data[:1])
	default:
	}

	resets := func() int {
		n := 0
		for _, m := range f.Sent() {
			if len(m) == 1 && m[0] == scrcpy.TypeResetVideo {
				n++
			}
		}
		return n
	}
	before := resets()
	time.Sleep(time.Second) // let the key-frame rate limit pass
	h.Ack(v, 3)             // caught up
	deadline := time.Now().Add(2 * time.Second)
	for resets() == before {
		if time.Now().After(deadline) {
			t.Fatal("no key frame requested after the link drained")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.Pkts <- delta // not a key frame: still waiting
	f.Pkts <- scrcpy.Packet{Key: true, Data: []byte{0, 0, 0, 1, 0x65, 9}}
	if m := recv(t, v); m.Text || m.Data[0] != KindKey {
		t.Fatalf("want the key frame, got %v", m.Data[:1])
	}
	h.mu.Lock()
	skipped := v.flow.skipped
	h.mu.Unlock()
	if skipped != 2 {
		t.Fatalf("skipped %d frames, want 2", skipped)
	}
}
