package scrcpy

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
)

func TestInjectKeycode(t *testing.T) {
	got := hex.EncodeToString(InjectKeycode(ActionUp, KeyAppSwitch, 0, 0))
	want := "00" + "01" + "000000bb" + "00000000" + "00000000"
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestInjectTouch(t *testing.T) {
	b := InjectTouch(ActionDown, PointerGenericFinger, 120, 268, 240, 536, 1, 0, 0)
	if len(b) != 32 {
		t.Fatalf("len %d", len(b))
	}
	want := "02" + "00" + "fffffffffffffffe" + "00000078" + "0000010c" + "00f0" + "0218" + "ffff" + "00000000" + "00000000"
	if got := hex.EncodeToString(b); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if b := InjectTouch(ActionUp, 3, 0, 0, 1, 1, 0, 0, 0); binary.BigEndian.Uint16(b[22:]) != 0 {
		t.Fatal("pressure 0 should encode as 0")
	}
	if b := InjectTouch(ActionMove, 3, 0, 0, 1, 1, 0.5, 0, 0); binary.BigEndian.Uint16(b[22:]) != 0x8000 {
		t.Fatal("pressure 0.5 should encode as 0x8000")
	}
}

func TestInjectScroll(t *testing.T) {
	b := InjectScroll(10, 20, 240, 536, 0, -1, 0)
	if len(b) != 21 || b[0] != TypeInjectScroll {
		t.Fatalf("bad header %x", b)
	}
	// -1 notch = -1/16 of the range = -2048 in i16 fixed point.
	if v := int16(binary.BigEndian.Uint16(b[15:])); v != -2048 {
		t.Fatalf("vscroll %d", v)
	}
	if v := int16(binary.BigEndian.Uint16(InjectScroll(0, 0, 1, 1, 99, 0, 0)[13:])); v != 0x7fff {
		t.Fatalf("hscroll should clamp, got %d", v)
	}
}

func TestInjectTextTruncatesOnRuneBoundary(t *testing.T) {
	s := strings.Repeat("a", 299) + "中"
	b := InjectText(s)
	n := binary.BigEndian.Uint32(b[1:])
	if n != 299 || len(b) != 5+299 {
		t.Fatalf("length %d / %d", n, len(b))
	}
	if b := InjectText("hi"); hex.EncodeToString(b) != "01000000026869" {
		t.Fatalf("got %x", b)
	}
}

func TestSetClipboard(t *testing.T) {
	b := SetClipboard(7, "你好", true)
	want := "09" + "0000000000000007" + "01" + "00000006" + hex.EncodeToString([]byte("你好"))
	if got := hex.EncodeToString(b); got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestSmallMessages(t *testing.T) {
	cases := map[string][]byte{
		"0a00": SetDisplayPower(false),
		"0a01": SetDisplayPower(true),
		"0401": BackOrScreenOn(ActionUp),
		"11":   Simple(TypeResetVideo),
		"05":   Simple(TypeExpandNotificationPanel),
		"0b":   Simple(TypeRotateDevice),
	}
	for want, b := range cases {
		if got := hex.EncodeToString(b); got != want {
			t.Errorf("got %s want %s", got, want)
		}
	}
}

func TestIsTypeable(t *testing.T) {
	if !IsTypeable("Hello, world! 123") || IsTypeable("你好") || IsTypeable("tab\t") {
		t.Fatal("IsTypeable wrong")
	}
}

func packet(pts uint64, data []byte) []byte {
	b := make([]byte, 12+len(data))
	binary.BigEndian.PutUint64(b, pts)
	binary.BigEndian.PutUint32(b[8:], uint32(len(data)))
	copy(b[12:], data)
	return b
}

func TestReadPacket(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(packet(flagConfig, []byte{0, 0, 0, 1, 0x67}))
	stream.Write(packet(flagKeyFrame|123456, []byte{0, 0, 0, 1, 0x65, 1}))
	stream.Write(packet(140000, []byte{0, 0, 0, 1, 0x41}))
	stream.Write(packet(0, nil)) // size 0 is invalid

	s := &Session{vr: bufio.NewReader(&stream)}
	p, err := s.ReadPacket()
	if err != nil || !p.Config || p.Key || len(p.Data) != 5 {
		t.Fatalf("config packet: %+v %v", p, err)
	}
	p, err = s.ReadPacket()
	if err != nil || p.Config || !p.Key || p.PTS != 123456 || len(p.Data) != 6 {
		t.Fatalf("key packet: %+v %v", p, err)
	}
	p, err = s.ReadPacket()
	if err != nil || p.Key || p.PTS != 140000 {
		t.Fatalf("delta packet: %+v %v", p, err)
	}
	if _, err := s.ReadPacket(); err == nil {
		t.Fatal("size 0 should fail")
	}
}
