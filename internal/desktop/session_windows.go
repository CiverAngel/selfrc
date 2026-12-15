//go:build windows

package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"selfrc/internal/h264"
	"selfrc/internal/scrcpy"
	"selfrc/internal/winapi"
)

// Options for one sharing session.
type Options struct {
	Display int // index from Displays; -1 for the primary monitor
	MaxSize int // long side of the video, pixels (0: the screen's own size)
	BitRate int
	MaxFPS  int
	Logf    func(format string, args ...any)
}

// Session shares one monitor until closed. It satisfies the session
// interface internal/stream expects from scrcpy.
type Session struct {
	opts    Options
	packets chan scrcpy.Packet
	keyReq  chan struct{}
	done    chan struct{}
	cancel  context.CancelFunc
	once    sync.Once
	input   *injector

	mu  sync.Mutex
	err error
}

// Start begins capturing and encoding.
func Start(ctx context.Context, o Options) (*Session, error) {
	if o.MaxFPS <= 0 {
		o.MaxFPS = 30
	}
	if o.BitRate <= 0 {
		o.BitRate = 4_000_000
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Session{
		opts:    o,
		packets: make(chan scrcpy.Packet, 8),
		keyReq:  make(chan struct{}, 1),
		done:    make(chan struct{}),
		cancel:  cancel,
		input:   newInjector(),
	}
	ready := make(chan error, 1)
	go s.run(ctx, ready)
	select {
	case err := <-ready:
		if err != nil {
			s.Close()
			return nil, err
		}
	case <-ctx.Done():
		s.Close()
		return nil, ctx.Err()
	}
	return s, nil
}

// ReadPacket returns the next config or frame packet.
func (s *Session) ReadPacket() (scrcpy.Packet, error) {
	select {
	case p := <-s.packets:
		return p, nil
	case <-s.done:
		s.mu.Lock()
		err := s.err
		s.mu.Unlock()
		if err == nil {
			err = errors.New("会话已结束")
		}
		return scrcpy.Packet{}, err
	}
}

// Send takes a control message: a desktop one (TypeMouse...) or the few
// scrcpy ones that make sense here.
func (s *Session) Send(msg []byte) error {
	if len(msg) == 0 {
		return nil
	}
	if IsDesktopMsg(msg) {
		m, err := Parse(msg)
		if err != nil {
			return err
		}
		return s.input.apply(m)
	}
	switch msg[0] {
	case scrcpy.TypeResetVideo:
		s.RequestKey()
	}
	return nil
}

// RequestKey asks for a key frame (sent even if the screen did not change).
func (s *Session) RequestKey() {
	select {
	case s.keyReq <- struct{}{}:
	default:
	}
}

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Close stops the session and lets go of any held keys.
func (s *Session) Close() {
	s.cancel()
	s.input.release()
	s.input.stop()
	<-s.done
}

func (s *Session) fail(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *Session) emit(ctx context.Context, p scrcpy.Packet) bool {
	select {
	case s.packets <- p:
		return true
	case <-ctx.Done():
		return false
	}
}

// run owns every COM object; they all live on this one OS thread.
func (s *Session) run(ctx context.Context, ready chan<- error) {
	defer s.once.Do(func() { close(s.done) })
	// Never unlocked: the thread may end up on the lock screen's desktop,
	// and must not go back to Go's pool from there (it ends with run).
	runtime.LockOSThread()
	o := s.opts
	var desk deskFollower
	if desk.follow() {
		o.Logf("desktop: capturing the %s desktop", desk.name)
	}

	if err := winapi.CoInitialize(); err != nil {
		ready <- err
		return
	}
	defer winapi.CoUninitialize()
	if err := mfStartup(); err != nil {
		ready <- err
		return
	}
	defer mfShutdown()

	var (
		dup     *duplicator
		enc     *encoder
		conv    *Converter
		nv12    []byte
		ptr     pointer
		lastCfg []byte
		start   = time.Now()
		gap     = time.Second / time.Duration(o.MaxFPS)
		last    time.Time
		dirty   bool
		// work per frame, for the log line when the session ends
		frames          int
		convDur, encDur time.Duration
	)
	defer func() {
		if frames > 0 {
			o.Logf("desktop: %d frames, per frame %.1f ms converting + %.1f ms encoding",
				frames, ms(convDur)/float64(frames), ms(encDur)/float64(frames))
		}
	}()
	closeAll := func() {
		if enc != nil {
			enc.Close()
			enc = nil
		}
		if dup != nil {
			dup.Close()
			dup = nil
		}
	}
	defer closeAll()

	// open (re)starts capture; the encoder is rebuilt only when the size changes.
	open := func() error {
		if dup != nil {
			dup.Close()
			dup = nil
		}
		d, err := newDuplicator(o.Display)
		if err != nil {
			return err
		}
		dup = d
		s.input.setDisplay(d.Display)
		w, h := FitSize(d.W, d.H, o.MaxSize)
		if enc == nil || enc.W != w || enc.H != h || conv.sw != d.W || conv.sh != d.H {
			if enc != nil {
				enc.Close()
				enc = nil
			}
			e, err := newEncoder(w, h, o.MaxFPS, o.BitRate)
			if err != nil {
				return err
			}
			enc = e
			conv = NewConverter(d.W, d.H, w, h)
			nv12 = make([]byte, conv.Size())
			o.Logf("desktop: %s %dx%d -> %dx%d, %d fps, %d kbps", d.Display.Name, d.W, d.H, w, h, o.MaxFPS, o.BitRate/1000)
		}
		enc.RequestKey()
		dirty = true
		return nil
	}

	if err := open(); err != nil {
		ready <- err
		return
	}
	ready <- nil

	encode := func() bool {
		if dup.ptrVisible && dup.shape != nil {
			si := dup.shapeInfo
			ptr.draw(dup.img, dup.W, dup.H, dup.shape, si.Type, int(si.Width), int(si.Height), int(si.Pitch), dup.ptrX, dup.ptrY)
		}
		t0 := time.Now()
		conv.Convert(nv12, dup.img, dup.W*4)
		ptr.undo(dup.img, dup.W)
		t1 := time.Now()
		data, err := enc.Encode(nv12)
		frames++
		convDur += t1.Sub(t0)
		encDur += time.Since(t1)
		if err != nil {
			s.fail(fmt.Errorf("编码失败：%w", err))
			return false
		}
		if len(data) == 0 {
			return true
		}
		cfg := paramSets(data)
		if cfg != nil && !bytes.Equal(cfg, lastCfg) {
			lastCfg = cfg
			if !s.emit(ctx, scrcpy.Packet{Config: true, Data: cfg}) {
				return false
			}
		}
		key := false
		for _, n := range h264.SplitAnnexB(data) {
			if h264.NALType(n) == 5 {
				key = true
				break
			}
		}
		return s.emit(ctx, scrcpy.Packet{PTS: uint64(time.Since(start) / time.Microsecond), Key: key, Data: data})
	}

	lostSince := time.Time{}
	lost := func(err error) bool {
		// Desktop switch (lock screen, UAC), resolution change or a
		// full-screen app: set capture up again.
		if lostSince.IsZero() {
			lostSince = time.Now()
			o.Logf("desktop: capture: %v", err)
		}
		if time.Since(lostSince) > 30*time.Second && !lockedOut() {
			s.fail(fmt.Errorf("截屏一直失败：%w", err))
			return false
		}
		time.Sleep(200 * time.Millisecond)
		if desk.follow() {
			o.Logf("desktop: now on the %s desktop", desk.name)
		}
		if oerr := open(); oerr == nil {
			lostSince = time.Time{}
		}
		return true
	}
	for ctx.Err() == nil {
		if dup == nil || enc == nil {
			if !lost(errors.New("截屏没有在运行")) {
				return
			}
			continue
		}
		select {
		case <-s.keyReq:
			enc.RequestKey()
			dirty = true
		default:
		}
		var err error
		if dirty && dup.haveImg {
			if wait := gap - time.Since(last); wait > 0 {
				time.Sleep(wait) // let changes pile up, then take the newest
			}
			if _, err = dup.Next(0); err == nil {
				if !encode() {
					return
				}
				dirty = false
				last = time.Now()
				continue
			}
		} else {
			var changed bool
			if changed, err = dup.Next(100); err == nil {
				if changed {
					dirty = true
				}
				continue
			}
		}
		if !lost(err) {
			return
		}
	}
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// paramSets returns the SPS and PPS of an access unit as Annex B, or nil.
func paramSets(au []byte) []byte {
	var out []byte
	for _, n := range h264.SplitAnnexB(au) {
		if t := h264.NALType(n); t == h264.NALSPS || t == h264.NALPPS {
			out = append(out, 0, 0, 0, 1)
			out = append(out, n...)
		}
	}
	return out
}

// lockedOut reports whether the input desktop is one this process may not
// open: the lock screen while SelfRC is not installed. Then capture waits
// (the last picture stays) until someone unlocks at the computer, instead
// of ending the session.
func lockedOut() bool {
	h := procOpenInputDesktop.Call(0, 0, desktopAccess)
	if h == 0 {
		return true
	}
	procCloseDesktop.Call(h)
	return false
}
