//go:build windows && manual

package desktop

import (
	"testing"
	"time"
	"unsafe"

	"selfrc/internal/winapi"
)

// Moves the real mouse pointer for a moment: run by hand only,
//
//	go test -tags manual -run TestMoveMapping ./internal/desktop
func TestMoveMapping(t *testing.T) {
	SetDPIAware()
	type pt struct{ X, Y int32 }
	get := func() pt {
		var p pt
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
		return p
	}
	orig := get()
	defer procSetCursorPos.Call(uintptr(orig.X), uintptr(orig.Y))

	d, err := Displays()
	if err != nil || len(d) == 0 {
		t.Fatal(d, err)
	}
	in := newInjector()
	in.setDisplay(d[0])
	for _, c := range [][2]float64{{0.25, 0.25}, {0.5, 0.5}, {0.9, 0.1}} {
		m, _ := Parse(Mouse(MouseMove, ButtonNone, c[0], c[1]))
		if err := in.apply(m); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond) // Windows moves the pointer a moment later
		got := get()
		want := pt{int32(float64(d[0].X) + c[0]*float64(d[0].W-1) + 0.5), int32(float64(d[0].Y) + c[1]*float64(d[0].H-1) + 0.5)}
		t.Logf("%.2f,%.2f -> %v (want %v)", c[0], c[1], got, want)
		if abs(got.X-want.X) > 2 || abs(got.Y-want.Y) > 2 {
			t.Errorf("pointer at %v, want %v", got, want)
		}
	}
}

func abs(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

var (
	procGetCursorPos = winapi.NewProc("user32.dll", "GetCursorPos")
	procSetCursorPos = winapi.NewProc("user32.dll", "SetCursorPos")
)
