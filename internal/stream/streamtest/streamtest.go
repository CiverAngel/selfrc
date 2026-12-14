// Package streamtest has fakes for testing code that drives a stream.Hub
// without a phone.
package streamtest

import (
	"errors"
	"sync"

	"selfrc/internal/scrcpy"
)

type bitWriter struct {
	buf  []byte
	nbit int
}

func (w *bitWriter) u(n int, v uint32) {
	for i := n - 1; i >= 0; i-- {
		if w.nbit%8 == 0 {
			w.buf = append(w.buf, 0)
		}
		if (v>>uint(i))&1 == 1 {
			w.buf[len(w.buf)-1] |= 1 << (7 - uint(w.nbit%8))
		}
		w.nbit++
	}
}

func (w *bitWriter) ue(v uint32) {
	v++
	n := 0
	for t := v; t > 1; t >>= 1 {
		n++
	}
	w.u(n, 0)
	w.u(n+1, v)
}

// ConfigPacket returns an Annex-B SPS + PPS for a 240x536 baseline stream.
func ConfigPacket() []byte {
	w := &bitWriter{}
	w.ue(0)   // sps id
	w.ue(0)   // log2_max_frame_num - 4
	w.ue(2)   // poc type
	w.ue(1)   // max refs
	w.u(1, 0) // gaps
	w.ue(14)  // width in MBs - 1 -> 240
	w.ue(33)  // height in MBs - 1 -> 544
	w.u(1, 1) // frame_mbs_only
	w.u(1, 1) // direct_8x8
	w.u(1, 1) // cropping
	w.ue(0)   // left
	w.ue(0)   // right
	w.ue(0)   // top
	w.ue(4)   // bottom: 4 * 2 = 8 px -> 536
	w.u(1, 0) // vui
	w.u(1, 1) // stop bit
	sps := append([]byte{0x67, 66, 0xc0, 30}, w.buf...)
	pkt := append([]byte{0, 0, 0, 1}, sps...)
	return append(pkt, 0, 0, 0, 1, 0x68, 0xce, 0x38, 0x80)
}

// FakeSession stands in for a scrcpy session: tests feed Pkts and read Sent.
type FakeSession struct {
	Pkts   chan scrcpy.Packet
	Closed chan struct{}

	mu   sync.Mutex
	sent [][]byte
	once sync.Once
}

// NewFake returns a session with room for 16 queued packets.
func NewFake() *FakeSession {
	return &FakeSession{Pkts: make(chan scrcpy.Packet, 16), Closed: make(chan struct{})}
}

func (f *FakeSession) ReadPacket() (scrcpy.Packet, error) {
	select {
	case p := <-f.Pkts:
		return p, nil
	case <-f.Closed:
		return scrcpy.Packet{}, errors.New("closed")
	}
}

func (f *FakeSession) Send(b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, append([]byte(nil), b...))
	return nil
}

func (f *FakeSession) Close() { f.once.Do(func() { close(f.Closed) }) }

// Sent returns a copy of every control message written so far.
func (f *FakeSession) Sent() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.sent...)
}

// FeedPicture queues a config packet, a key frame and a delta frame.
func (f *FakeSession) FeedPicture() {
	f.Pkts <- scrcpy.Packet{Config: true, Data: ConfigPacket()}
	f.Pkts <- scrcpy.Packet{Key: true, Data: []byte{0, 0, 0, 1, 0x65, 1, 2}}
	f.Pkts <- scrcpy.Packet{Data: []byte{0, 0, 0, 1, 0x41, 3}}
}
