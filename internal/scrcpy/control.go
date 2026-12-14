// Package scrcpy starts the official scrcpy server (v3.3.4) on the device and
// talks its protocol: one socket for the H.264 stream, one for control.
package scrcpy

import (
	"encoding/binary"
	"math"
	"unicode/utf8"
)

// Control message types (scrcpy ControlMessage.java, v3.3.4).
const (
	TypeInjectKeycode           = 0
	TypeInjectText              = 1
	TypeInjectTouch             = 2
	TypeInjectScroll            = 3
	TypeBackOrScreenOn          = 4
	TypeExpandNotificationPanel = 5
	TypeExpandSettingsPanel     = 6
	TypeCollapsePanels          = 7
	TypeGetClipboard            = 8
	TypeSetClipboard            = 9
	TypeSetDisplayPower         = 10
	TypeRotateDevice            = 11
	TypeResetVideo              = 17
)

// Android KeyEvent / MotionEvent actions.
const (
	ActionDown = 0
	ActionUp   = 1
	ActionMove = 2
)

// Pointer ids with special meaning on the server side.
const (
	PointerMouse         = math.MaxUint64     // -1
	PointerGenericFinger = math.MaxUint64 - 1 // -2
)

// Android key codes used by the console.
const (
	KeyHome       = 3
	KeyBack       = 4
	KeyVolumeUp   = 24
	KeyVolumeDown = 25
	KeyPower      = 26
	KeyEnter      = 66
	KeyDel        = 67
	KeyMenu       = 82
	KeyAppSwitch  = 187
	KeySleep      = 223
	KeyWakeup     = 224
)

// InjectTextMax is the server's limit for INJECT_TEXT payloads, in bytes.
const InjectTextMax = 300

// InjectKeycode builds an INJECT_KEYCODE message.
func InjectKeycode(action uint8, keycode, repeat, metaState int32) []byte {
	b := make([]byte, 14)
	b[0] = TypeInjectKeycode
	b[1] = action
	binary.BigEndian.PutUint32(b[2:], uint32(keycode))
	binary.BigEndian.PutUint32(b[6:], uint32(repeat))
	binary.BigEndian.PutUint32(b[10:], uint32(metaState))
	return b
}

// InjectText builds an INJECT_TEXT message. Text longer than InjectTextMax
// bytes is cut at a rune boundary. The server can only type characters that
// exist in the device key map; use SetClipboard with paste for anything else.
func InjectText(text string) []byte {
	t := truncateUTF8(text, InjectTextMax)
	b := make([]byte, 5+len(t))
	b[0] = TypeInjectText
	binary.BigEndian.PutUint32(b[1:], uint32(len(t)))
	copy(b[5:], t)
	return b
}

// InjectTouch builds an INJECT_TOUCH_EVENT message. x and y are in video
// pixels and w, h must equal the current video size, otherwise the server
// drops the event.
func InjectTouch(action uint8, pointerID uint64, x, y int32, w, h uint16, pressure float64, actionButton, buttons int32) []byte {
	b := make([]byte, 32)
	b[0] = TypeInjectTouch
	b[1] = action
	binary.BigEndian.PutUint64(b[2:], pointerID)
	binary.BigEndian.PutUint32(b[10:], uint32(x))
	binary.BigEndian.PutUint32(b[14:], uint32(y))
	binary.BigEndian.PutUint16(b[18:], w)
	binary.BigEndian.PutUint16(b[20:], h)
	binary.BigEndian.PutUint16(b[22:], u16Fixed(pressure))
	binary.BigEndian.PutUint32(b[24:], uint32(actionButton))
	binary.BigEndian.PutUint32(b[28:], uint32(buttons))
	return b
}

// InjectScroll builds an INJECT_SCROLL_EVENT message. hScroll and vScroll are
// in "notches", clamped to [-16, 16].
func InjectScroll(x, y int32, w, h uint16, hScroll, vScroll float64, buttons int32) []byte {
	b := make([]byte, 21)
	b[0] = TypeInjectScroll
	binary.BigEndian.PutUint32(b[1:], uint32(x))
	binary.BigEndian.PutUint32(b[5:], uint32(y))
	binary.BigEndian.PutUint16(b[9:], w)
	binary.BigEndian.PutUint16(b[11:], h)
	binary.BigEndian.PutUint16(b[13:], uint16(i16Fixed(hScroll/16)))
	binary.BigEndian.PutUint16(b[15:], uint16(i16Fixed(vScroll/16)))
	binary.BigEndian.PutUint32(b[17:], uint32(buttons))
	return b
}

// BackOrScreenOn builds a BACK_OR_SCREEN_ON message.
func BackOrScreenOn(action uint8) []byte { return []byte{TypeBackOrScreenOn, action} }

// SetDisplayPower turns the physical display on or off while mirroring goes on.
func SetDisplayPower(on bool) []byte {
	v := byte(0)
	if on {
		v = 1
	}
	return []byte{TypeSetDisplayPower, v}
}

// SetClipboard builds a SET_CLIPBOARD message; with paste the server also
// sends a paste key event, which is how non-ASCII text gets typed.
func SetClipboard(sequence uint64, text string, paste bool) []byte {
	b := make([]byte, 14+len(text))
	b[0] = TypeSetClipboard
	binary.BigEndian.PutUint64(b[1:], sequence)
	if paste {
		b[9] = 1
	}
	binary.BigEndian.PutUint32(b[10:], uint32(len(text)))
	copy(b[14:], text)
	return b
}

// Simple builds a message that has no payload (panels, rotate, reset video).
func Simple(typ byte) []byte { return []byte{typ} }

// IsTypeable reports whether INJECT_TEXT can type s (printable ASCII only).
func IsTypeable(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// u16Fixed encodes a value in [0, 1] the way Binary.u16FixedPointToFloat decodes it.
func u16Fixed(f float64) uint16 {
	switch {
	case f >= 1:
		return 0xffff
	case f <= 0:
		return 0
	}
	return uint16(f * 65536)
}

// i16Fixed encodes a value in [-1, 1] the way Binary.i16FixedPointToFloat decodes it.
func i16Fixed(f float64) int16 {
	switch {
	case f >= 1:
		return math.MaxInt16
	case f <= -1:
		return math.MinInt16
	}
	return int16(f * 32768)
}
