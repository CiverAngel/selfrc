//go:build windows

package desktop

import (
	"errors"
	"runtime"
	"sync"
	"unicode/utf16"
	"unsafe"

	"selfrc/internal/winapi"
)

// Input injection with SendInput. Mouse positions are absolute on the
// virtual desktop, so the process must be DPI aware (SetDPIAware) for the
// numbers to be physical pixels like the captured image.

var (
	procSendInput          = winapi.NewProc("user32.dll", "SendInput")
	procGetSystemMetrics   = winapi.NewProc("user32.dll", "GetSystemMetrics")
	procLockWorkStation    = winapi.NewProc("user32.dll", "LockWorkStation")
	procSetDpiAwareCtx     = winapi.NewProc("user32.dll", "SetProcessDpiAwarenessContext")
	procSetProcessDPIAware = winapi.NewProc("user32.dll", "SetProcessDPIAware")
	procSendSAS            = winapi.NewProc("sas.dll", "SendSAS")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseMove       = 0x0001
	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800
	mouseHWheel     = 0x1000
	mouseVirtual    = 0x4000
	mouseAbsolute   = 0x8000

	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004
	keyScancode = 0x0008

	smXVirtual  = 76
	smYVirtual  = 77
	smCXVirtual = 78
	smCYVirtual = 79
)

// mouseInput and keybdInput are INPUT with the matching union member
// (40 bytes on 64-bit Windows).
type mouseInput struct {
	Type      uint32
	_         uint32
	Dx, Dy    int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	_         uint32
	Extra     uintptr
}

type keybdInput struct {
	Type  uint32
	_     uint32
	Vk    uint16
	Scan  uint16
	Flags uint32
	Time  uint32
	_     uint32
	Extra uintptr
	_     uint64
}

// SetDPIAware makes this process see physical pixels. Call it first thing.
func SetDPIAware() {
	if procSetDpiAwareCtx.Find() == nil {
		const perMonitorV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
		if r := procSetDpiAwareCtx.Call(perMonitorV2); r != 0 {
			return
		}
	}
	procSetProcessDPIAware.Call()
}

// injector sends input to the display being shared. SendInput runs on a
// thread of its own that follows the input desktop (deskFollower), so that
// typing and clicking also work at the lock screen when SelfRC runs as SYSTEM.
type injector struct {
	mu      sync.Mutex
	disp    Display // where 0..1 maps to
	buttons map[byte]bool
	keys    map[uint16]bool
	calls   chan func()
	closed  bool
	desk    deskFollower // only touched on the input thread
}

func newInjector() *injector {
	in := &injector{buttons: map[byte]bool{}, keys: map[uint16]bool{}, calls: make(chan func())}
	go in.loop()
	return in
}

func (in *injector) loop() {
	runtime.LockOSThread() // never unlocked: the thread may sit on another desktop
	for fn := range in.calls {
		if in.desk.due() {
			in.desk.follow()
		}
		fn()
	}
}

// do runs fn on the input thread (in.mu held). When Windows took none of
// the input, the desktop may just have switched: look again and retry once.
func (in *injector) do(fn func() error) error {
	if in.closed {
		return nil
	}
	run := func(force bool) error {
		done := make(chan error, 1)
		in.calls <- func() {
			if force {
				in.desk.follow()
			}
			done <- fn()
		}
		return <-done
	}
	err := run(false)
	if errors.Is(err, ErrInputBlocked) {
		err = run(true)
	}
	return err
}

// stop ends the input thread (after release).
func (in *injector) stop() {
	in.mu.Lock()
	defer in.mu.Unlock()
	if !in.closed {
		in.closed = true
		close(in.calls)
	}
}

func (in *injector) setDisplay(d Display) {
	in.mu.Lock()
	in.disp = d
	in.mu.Unlock()
}

// sendMouse and sendKeys report ErrInputBlocked when Windows took none of
// the events: the lock screen or a UAC prompt is up, and this process may
// not reach that desktop. (Input into an administrator's window is dropped
// without any sign; nothing can tell that apart.)
func sendMouse(ins []mouseInput) error {
	if len(ins) == 0 {
		return nil
	}
	if n := procSendInput.Call(uintptr(len(ins)), uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0])); n == 0 {
		return ErrInputBlocked
	}
	return nil
}

func sendKeys(ins []keybdInput) error {
	if len(ins) == 0 {
		return nil
	}
	if n := procSendInput.Call(uintptr(len(ins)), uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0])); n == 0 {
		return ErrInputBlocked
	}
	return nil
}

// absolute converts 0..1 on the shared display to SendInput's 0..65535 on
// the virtual desktop.
func (in *injector) absolute(x, y float64) (int32, int32) {
	d := in.disp
	px := float64(d.X) + x*float64(d.W-1)
	py := float64(d.Y) + y*float64(d.H-1)
	vx := float64(int32(procGetSystemMetrics.Call(smXVirtual)))
	vy := float64(int32(procGetSystemMetrics.Call(smYVirtual)))
	vw := float64(int32(procGetSystemMetrics.Call(smCXVirtual)))
	vh := float64(int32(procGetSystemMetrics.Call(smCYVirtual)))
	if vw < 2 || vh < 2 {
		vw, vh = float64(d.W), float64(d.H)
	}
	nx := (px - vx) * 65535 / (vw - 1)
	ny := (py - vy) * 65535 / (vh - 1)
	return int32(nx + 0.5), int32(ny + 0.5)
}

func buttonFlags(b byte, down bool) uint32 {
	switch {
	case b == ButtonLeft && down:
		return mouseLeftDown
	case b == ButtonLeft:
		return mouseLeftUp
	case b == ButtonRight && down:
		return mouseRightDown
	case b == ButtonRight:
		return mouseRightUp
	case b == ButtonMiddle && down:
		return mouseMiddleDown
	case b == ButtonMiddle:
		return mouseMiddleUp
	}
	return 0
}

// apply carries out one desktop control message.
func (in *injector) apply(m Msg) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.do(func() error { return in.applyOn(m) })
}

func (in *injector) applyOn(m Msg) error {
	switch m.Type {
	case TypeMouse:
		x, y := in.absolute(m.X, m.Y)
		mi := mouseInput{Type: inputMouse, Dx: x, Dy: y, Flags: mouseMove | mouseAbsolute | mouseVirtual}
		if m.Action == MouseDown || m.Action == MouseUp {
			down := m.Action == MouseDown
			mi.Flags |= buttonFlags(m.Button, down)
			if down {
				in.buttons[m.Button] = true
			} else {
				delete(in.buttons, m.Button)
			}
		}
		return sendMouse([]mouseInput{mi})
	case TypeWheel:
		var ins []mouseInput
		if m.DY != 0 {
			ins = append(ins, mouseInput{Type: inputMouse, Flags: mouseWheel, MouseData: uint32(int32(m.DY))})
		}
		if m.DX != 0 {
			ins = append(ins, mouseInput{Type: inputMouse, Flags: mouseHWheel, MouseData: uint32(int32(m.DX))})
		}
		return sendMouse(ins)
	case TypeKey:
		if m.Scan == 0 {
			return nil
		}
		if m.Down {
			in.keys[m.Scan] = true
		} else {
			delete(in.keys, m.Scan)
		}
		return sendKeys([]keybdInput{scanInput(m.Scan, m.Down)})
	case TypeText:
		var ins []keybdInput
		for _, u := range utf16.Encode([]rune(m.Text)) {
			if u == '\n' {
				ins = append(ins, scanInput(0x1C, true), scanInput(0x1C, false)) // Enter
				continue
			}
			if u == '\r' {
				continue
			}
			ins = append(ins, keybdInput{Type: inputKeyboard, Scan: u, Flags: keyUnicode},
				keybdInput{Type: inputKeyboard, Scan: u, Flags: keyUnicode | keyUp})
		}
		return sendKeys(ins)
	case TypeCombo:
		return in.combo(m.Combo)
	case TypeRelease:
		in.releaseLocked()
	}
	return nil
}

func scanInput(scan uint16, down bool) keybdInput {
	k := keybdInput{Type: inputKeyboard, Scan: scan & 0xFF, Flags: keyScancode}
	if scan&0xFF00 == 0xE000 {
		k.Flags |= keyExtended
	}
	if !down {
		k.Flags |= keyUp
	}
	return k
}

func (in *injector) combo(id byte) error {
	switch id {
	case ComboLock:
		procLockWorkStation.Call()
		return nil
	case ComboCtrlAltDel:
		if SendSAS != nil {
			return SendSAS()
		}
		if procSendSAS.Find() != nil {
			return errors.New("这台电脑不支持远程发送 Ctrl+Alt+Del")
		}
		procSendSAS.Call(0) // works only from a service running as SYSTEM
		return nil
	}
	keys := comboKeys(id)
	if keys == nil {
		return nil
	}
	var ins []keybdInput
	for _, k := range keys {
		ins = append(ins, scanInput(k, true))
	}
	for i := len(keys) - 1; i >= 0; i-- {
		ins = append(ins, scanInput(keys[i], false))
	}
	return sendKeys(ins)
}

// release lets go of every key and button still held down (a viewer that
// vanished mid-press must not leave Ctrl stuck).
func (in *injector) release() {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.do(func() error { in.releaseLocked(); return nil })
}

func (in *injector) releaseLocked() {
	var ks []keybdInput
	for k := range in.keys {
		ks = append(ks, scanInput(k, false))
	}
	_ = sendKeys(ks)
	var ms []mouseInput
	for b := range in.buttons {
		ms = append(ms, mouseInput{Type: inputMouse, Flags: buttonFlags(b, false)})
	}
	_ = sendMouse(ms)
	in.keys = map[uint16]bool{}
	in.buttons = map[byte]bool{}
}
