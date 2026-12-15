package desktop

import "testing"

func solid(w, h int, r, g, b byte) []byte {
	img := make([]byte, w*h*4)
	for i := 0; i < len(img); i += 4 {
		img[i], img[i+1], img[i+2], img[i+3] = b, g, r, 255
	}
	return img
}

func TestConvertColours(t *testing.T) {
	cases := []struct {
		name    string
		r, g, b byte
		y, u, v byte
	}{
		{"white", 255, 255, 255, 235, 128, 128},
		{"black", 0, 0, 0, 16, 128, 128},
		{"red", 255, 0, 0, 63, 102, 240},
	}
	for _, sz := range [][4]int{{64, 32, 64, 32}, {160, 90, 64, 36}, {64, 36, 128, 72}} {
		for _, tc := range cases {
			c := NewConverter(sz[0], sz[1], sz[2], sz[3])
			dst := make([]byte, c.Size())
			c.Convert(dst, solid(sz[0], sz[1], tc.r, tc.g, tc.b), sz[0]*4)
			n := sz[2] * sz[3]
			for i := 0; i < n; i++ {
				if d := int(dst[i]) - int(tc.y); d < -1 || d > 1 {
					t.Fatalf("%v %s: Y[%d]=%d want %d", sz, tc.name, i, dst[i], tc.y)
				}
			}
			for i := n; i < len(dst); i += 2 {
				if d := int(dst[i]) - int(tc.u); d < -1 || d > 1 {
					t.Fatalf("%v %s: U=%d want %d", sz, tc.name, dst[i], tc.u)
				}
				if d := int(dst[i+1]) - int(tc.v); d < -1 || d > 1 {
					t.Fatalf("%v %s: V=%d want %d", sz, tc.name, dst[i+1], tc.v)
				}
			}
		}
	}
}

func TestConvertScalesEdges(t *testing.T) {
	// left half black, right half white: after halving, the edge stays in
	// the middle and the far columns keep their colours.
	sw, sh := 200, 100
	img := make([]byte, sw*sh*4)
	for y := 0; y < sh; y++ {
		for x := sw / 2; x < sw; x++ {
			o := (y*sw + x) * 4
			img[o], img[o+1], img[o+2] = 255, 255, 255
		}
	}
	c := NewConverter(sw, sh, 100, 50)
	dst := make([]byte, c.Size())
	c.Convert(dst, img, sw*4)
	row := dst[10*100 : 11*100]
	if row[0] != 16 || row[99] != 235 {
		t.Fatalf("edges: %d %d", row[0], row[99])
	}
	if row[48] != 16 || row[51] != 235 {
		t.Fatalf("middle blurred too far: %v", row[45:55])
	}
}

func TestFitSize(t *testing.T) {
	cases := []struct{ sw, sh, max, w, h int }{
		{2560, 1600, 1728, 1728, 1080},
		{1920, 1080, 0, 1920, 1080},
		{1920, 1080, 4000, 1920, 1080},
		{1366, 768, 1280, 1280, 718},
		{1081, 1921, 1281, 720, 1280},
	}
	for _, c := range cases {
		w, h := FitSize(c.sw, c.sh, c.max)
		if w != c.w || h != c.h {
			t.Errorf("FitSize(%d,%d,%d) = %d,%d want %d,%d", c.sw, c.sh, c.max, w, h, c.w, c.h)
		}
	}
}

func BenchmarkConvert1440to1080(b *testing.B) {
	sw, sh := 2560, 1600
	img := solid(sw, sh, 30, 120, 200)
	c := NewConverter(sw, sh, 1728, 1080)
	dst := make([]byte, c.Size())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Convert(dst, img, sw*4)
	}
}

func BenchmarkConvertSame1080(b *testing.B) {
	sw, sh := 1920, 1080
	img := solid(sw, sh, 30, 120, 200)
	c := NewConverter(sw, sh, sw, sh)
	dst := make([]byte, c.Size())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Convert(dst, img, sw*4)
	}
}
