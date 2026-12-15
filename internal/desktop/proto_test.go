package desktop

import "testing"

func TestProtoRoundTrip(t *testing.T) {
	m, err := Parse(Mouse(MouseDown, ButtonRight, 0.25, 1))
	if err != nil || m.Type != TypeMouse || m.Action != MouseDown || m.Button != ButtonRight {
		t.Fatalf("mouse: %+v %v", m, err)
	}
	if m.X < 0.2499 || m.X > 0.2501 || m.Y != 1 {
		t.Fatalf("mouse pos: %v %v", m.X, m.Y)
	}
	m, _ = Parse(Mouse(MouseMove, ButtonNone, -3, 7))
	if m.X != 0 || m.Y != 1 {
		t.Fatalf("clamp: %v %v", m.X, m.Y)
	}
	m, _ = Parse(Wheel(-1.5, 2))
	if m.DX != -180 || m.DY != 240 {
		t.Fatalf("wheel: %+v", m)
	}
	m, _ = Parse(Key(true, ScanCode("ArrowLeft")))
	if !m.Down || m.Scan != 0xE04B {
		t.Fatalf("key: %+v", m)
	}
	m, _ = Parse(Text("你好, world"))
	if m.Text != "你好, world" {
		t.Fatalf("text: %q", m.Text)
	}
	long := make([]byte, TextMax+10)
	for i := range long {
		long[i] = 'a'
	}
	s := "中" + string(long)
	m, _ = Parse(Text(s))
	if len(m.Text) > TextMax || m.Text[:3] != "中" {
		t.Fatalf("long text: %d", len(m.Text))
	}
	m, _ = Parse(Combo(ComboLock))
	if m.Combo != ComboLock {
		t.Fatalf("combo: %+v", m)
	}
	if _, err := Parse([]byte{TypeMouse, 0}); err == nil {
		t.Fatal("short message accepted")
	}
	if IsDesktopMsg([]byte{17}) || !IsDesktopMsg(Release()) {
		t.Fatal("IsDesktopMsg")
	}
}

func TestPointerDrawUndo(t *testing.T) {
	iw, ih := 8, 8
	img := solid(iw, ih, 10, 20, 30)
	orig := append([]byte(nil), img...)
	// 4x4 colour shape, fully opaque white, partly off the right edge
	shape := make([]byte, 4*4*4)
	for i := 0; i < len(shape); i += 4 {
		shape[i], shape[i+1], shape[i+2], shape[i+3] = 255, 255, 255, 255
	}
	var p pointer
	p.draw(img, iw, ih, shape, shapeColor, 4, 4, 16, 6, 2)
	if o := (2*iw + 6) * 4; img[o] != 255 {
		t.Fatalf("not drawn: %v", img[o:o+4])
	}
	if o := (2*iw + 5) * 4; img[o] != 30 {
		t.Fatalf("drew outside: %v", img[o:o+4])
	}
	p.undo(img, iw)
	for i := range img {
		if img[i] != orig[i] {
			t.Fatalf("undo left byte %d = %d", i, img[i])
		}
	}
	// monochrome, 1 px wide and 2 px tall (AND rows, then XOR rows):
	// row 0: and 0, xor 1 -> white; row 1: and 1, xor 0 -> unchanged
	mono := []byte{0x00, 0x80, 0x80, 0x00}
	p.draw(img, iw, ih, mono, shapeMonochrome, 1, 4, 1, 0, 0)
	if img[0] != 255 || img[1] != 255 || img[2] != 255 {
		t.Fatalf("mono row 0: %v", img[0:4])
	}
	if o := iw * 4; img[o] != 30 {
		t.Fatalf("mono row 1 changed: %v", img[o:o+4])
	}
	p.undo(img, iw)
	if img[0] != 30 {
		t.Fatal("mono undo")
	}
}
