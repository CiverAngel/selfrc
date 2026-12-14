package stream

import "time"

// Flow control.
//
// The video goes out over TCP inside Tailscale. When the path is slower than
// the video for a moment (a relay, a weak mobile signal), TCP does not lose
// anything: it queues. Its send buffer holds up to megabytes, which at these
// bit rates is tens of seconds, so the picture falls further and further
// behind while taps still arrive quickly in the other direction.
//
// To keep the picture live, the browser acknowledges every frame it
// receives. Each viewer tracks how long its oldest unacknowledged frame has
// been on the way. If that is clearly longer than the usual round trip, the
// link is backed up: the viewer stops getting frames, waits until what is
// already on the way has arrived, and then starts again from a fresh key
// frame. Delay stays bounded to roughly one round trip plus a margin.

const (
	ackRing     = 512                    // frames remembered per viewer
	lagFloor    = 500 * time.Millisecond // always allowed on top of the best round trip
	lagCeiling  = 4 * time.Second        // never wait longer than this
	minRTTReset = 10 * time.Second       // forget the best round trip after this long
)

type flow struct {
	sent, acked uint64 // media frames handed to the connection / confirmed by the browser
	sentAt      [ackRing]time.Time

	srtt, rttvar time.Duration // smoothed round trip and its variation (RFC 6298 style)
	minRTT       time.Duration
	minRTTAt     time.Time

	skipped int // frames held back because the link was backed up
}

// onSent records that frame number f.sent+1 was handed to the connection.
func (f *flow) onSent(now time.Time) {
	f.sent++
	f.sentAt[f.sent%ackRing] = now
}

// onAck records that the browser has received the first n frames.
func (f *flow) onAck(n uint64, now time.Time) {
	if n <= f.acked || n > f.sent {
		return
	}
	f.acked = n
	r := now.Sub(f.sentAt[n%ackRing])
	if r < 0 {
		r = 0
	}
	if f.srtt == 0 {
		f.srtt, f.rttvar = r, r/2
	} else {
		d := f.srtt - r
		if d < 0 {
			d = -d
		}
		f.rttvar = (3*f.rttvar + d) / 4
		f.srtt = (7*f.srtt + r) / 8
	}
	if f.minRTT == 0 || r < f.minRTT || now.Sub(f.minRTTAt) > minRTTReset {
		f.minRTT, f.minRTTAt = r, now
	}
}

// lagLimit is how long a frame may be on the way before the link counts as
// backed up.
func (f *flow) lagLimit() time.Duration {
	l := f.srtt + 4*f.rttvar
	if m := f.minRTT + lagFloor; l < m {
		l = m
	}
	if l > lagCeiling {
		l = lagCeiling
	}
	return l
}

// backedUp reports whether frames are piling up on the way to the browser.
// A browser that has never acknowledged anything (an old page) is not
// flow-controlled at all.
func (f *flow) backedUp(now time.Time) bool {
	if f.acked == 0 || f.sent == f.acked {
		return false
	}
	if f.sent-f.acked >= ackRing-1 {
		return true
	}
	return now.Sub(f.sentAt[(f.acked+1)%ackRing]) > f.lagLimit()
}
