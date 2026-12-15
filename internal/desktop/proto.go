package desktop

import (
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

// Control messages for a desktop. They travel the same way as scrcpy's
// control messages (internal/stream sends raw bytes to the session) and use
// type numbers scrcpy does not, so one session can take both.
const (
	TypeMouse   = 0x80 // action, button, x, y (0..65535 across the display)
	TypeWheel   = 0x81 // dx, dy in 1/120 notches
	TypeKey     = 0x82 // down, scan code (0xE0xx for extended keys)
	TypeText    = 0x83 // UTF-8 text, typed as Unicode key strokes
	TypeCombo   = 0x84 // one of the Combo* shortcuts
	TypeRelease = 0x85 // release every key and button still held
)

// Mouse actions and buttons.
const (
	MouseDown = 0
	MouseUp   = 1
	MouseMove = 2

	ButtonNone   = 0
	ButtonLeft   = 1
	ButtonMiddle = 2
	ButtonRight  = 3
)

// Shortcuts the browser cannot send as key strokes (the local system would
// act on them first).
const (
	ComboCtrlAltDel = 1
	ComboWin        = 2 // Start menu
	ComboAltTab     = 3
	ComboLock       = 4 // Win+L
	ComboTaskMgr    = 5 // Ctrl+Shift+Esc
	ComboDesktop    = 6 // Win+D
	ComboExplorer   = 7 // Win+E
)

// Combos maps the names the console uses to the shortcuts.
var Combos = map[string]byte{
	"cad":      ComboCtrlAltDel,
	"win":      ComboWin,
	"alttab":   ComboAltTab,
	"lock":     ComboLock,
	"taskmgr":  ComboTaskMgr,
	"desktop":  ComboDesktop,
	"explorer": ComboExplorer,
}

// ErrInputBlocked means Windows refused the input: the lock screen or a UAC
// prompt is up, and only the SelfRC service can reach those.
var ErrInputBlocked = errors.New("电脑拒绝了这个操作（锁屏或管理员确认框），把 SelfRC 装成系统服务就能控制")

// TextMax is the longest text one message carries, in bytes.
const TextMax = 4096

// Mouse builds a TypeMouse message; x and y are 0..1 across the picture.
func Mouse(action, button byte, x, y float64) []byte {
	b := []byte{TypeMouse, action, button, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(b[3:], unit16(x))
	binary.BigEndian.PutUint16(b[5:], unit16(y))
	return b
}

// Wheel builds a TypeWheel message; dx and dy are in notches (positive dy
// scrolls up, positive dx scrolls right, like the Windows wheel).
func Wheel(dx, dy float64) []byte {
	b := []byte{TypeWheel, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(b[1:], uint16(notch(dx)))
	binary.BigEndian.PutUint16(b[3:], uint16(notch(dy)))
	return b
}

// Key builds a TypeKey message for a scan code from ScanCode.
func Key(down bool, scan uint16) []byte {
	b := []byte{TypeKey, 0, 0, 0}
	if down {
		b[1] = 1
	}
	binary.BigEndian.PutUint16(b[2:], scan)
	return b
}

// Text builds a TypeText message (at most TextMax bytes, cut at a rune).
func Text(s string) []byte {
	for len(s) > TextMax {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	b := make([]byte, 3, 3+len(s))
	b[0] = TypeText
	binary.BigEndian.PutUint16(b[1:], uint16(len(s)))
	return append(b, s...)
}

// Combo builds a TypeCombo message.
func Combo(id byte) []byte { return []byte{TypeCombo, id} }

// Release builds a TypeRelease message.
func Release() []byte { return []byte{TypeRelease} }

func unit16(f float64) uint16 {
	if !(f > 0) {
		return 0
	}
	if f >= 1 {
		return 65535
	}
	return uint16(f*65535 + 0.5)
}

func notch(f float64) int16 {
	v := f * 120
	if v > 32767 {
		v = 32767
	}
	if v < -32767 {
		v = -32767
	}
	return int16(v)
}

// Msg is one decoded desktop control message.
type Msg struct {
	Type   byte
	Action byte
	Button byte
	X, Y   float64 // 0..1
	DX, DY int     // 1/120 notches
	Down   bool
	Scan   uint16
	Text   string
	Combo  byte
}

var errShort = errors.New("desktop: short message")

// Parse decodes one desktop control message.
func Parse(b []byte) (Msg, error) {
	if len(b) == 0 {
		return Msg{}, errShort
	}
	m := Msg{Type: b[0]}
	switch b[0] {
	case TypeMouse:
		if len(b) < 7 {
			return m, errShort
		}
		m.Action, m.Button = b[1], b[2]
		m.X = float64(binary.BigEndian.Uint16(b[3:])) / 65535
		m.Y = float64(binary.BigEndian.Uint16(b[5:])) / 65535
	case TypeWheel:
		if len(b) < 5 {
			return m, errShort
		}
		m.DX = int(int16(binary.BigEndian.Uint16(b[1:])))
		m.DY = int(int16(binary.BigEndian.Uint16(b[3:])))
	case TypeKey:
		if len(b) < 4 {
			return m, errShort
		}
		m.Down = b[1] != 0
		m.Scan = binary.BigEndian.Uint16(b[2:])
	case TypeText:
		if len(b) < 3 {
			return m, errShort
		}
		n := int(binary.BigEndian.Uint16(b[1:]))
		if len(b) < 3+n {
			return m, errShort
		}
		m.Text = string(b[3 : 3+n])
	case TypeCombo:
		if len(b) < 2 {
			return m, errShort
		}
		m.Combo = b[1]
	case TypeRelease:
	default:
		return m, errors.New("desktop: unknown message")
	}
	return m, nil
}

// IsDesktopMsg reports whether a control message is one of ours (and not
// a scrcpy one).
func IsDesktopMsg(b []byte) bool { return len(b) > 0 && b[0] >= TypeMouse && b[0] <= TypeRelease }
