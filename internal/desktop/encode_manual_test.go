//go:build windows && manual

package desktop

import (
	"runtime"
	"testing"
	"time"

	"selfrc/internal/winapi"
)

// How long converting and encoding a frame takes at each computer tier,
// with a picture that changes every frame (the worst case: scrolling or
// video). Touches no screen, mouse or keyboard:
//
//	go test -tags manual -run TestEncodeCost -v ./internal/desktop
func TestEncodeCost(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := winapi.CoInitialize(); err != nil {
		t.Fatal(err)
	}
	defer winapi.CoUninitialize()
	if err := mfStartup(); err != nil {
		t.Fatal(err)
	}
	defer mfShutdown()

	const sw, sh = 2560, 1600 // the screen being shared
	img := make([]byte, sw*sh*4)
	for _, c := range []struct {
		name string
		long int
		rate int
	}{
		{"1080p", 1728, 6_000_000},
		{"1440p", 2304, 9_000_000},
		{"原画", 2560, 12_000_000},
	} {
		w, h := FitSize(sw, sh, c.long)
		enc, err := newEncoder(w, h, 60, c.rate)
		if err != nil {
			t.Fatal(err)
		}
		conv := NewConverter(sw, sh, w, h)
		nv12 := make([]byte, conv.Size())
		const n = 120
		var convDur, encDur time.Duration
		bytes := 0
		for f := 0; f < n; f++ {
			// A moving pattern: every pixel changes every frame.
			for y := 0; y < sh; y += 2 {
				row := img[y*sw*4 : (y+1)*sw*4]
				for x := 0; x < sw*4; x += 4 {
					v := byte(x/4 + y + f*7)
					row[x], row[x+1], row[x+2], row[x+3] = v, v^0x55, byte(y+f*3), 255
				}
			}
			t0 := time.Now()
			conv.Convert(nv12, img, sw*4)
			t1 := time.Now()
			data, err := enc.Encode(nv12)
			if err != nil {
				t.Fatal(err)
			}
			convDur += t1.Sub(t0)
			encDur += time.Since(t1)
			bytes += len(data)
		}
		enc.Close()
		per := float64(convDur+encDur) / n / float64(time.Millisecond)
		t.Logf("%-6s %dx%d: %.1f ms converting + %.1f ms encoding = %.1f ms a frame (60 fps needs under 16.7), %.1f Mbps out",
			c.name, w, h, float64(convDur)/n/float64(time.Millisecond), float64(encDur)/n/float64(time.Millisecond), per,
			float64(bytes*8)/2/1e6)
	}
}
