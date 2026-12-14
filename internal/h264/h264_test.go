package h264

import (
	"bytes"
	"testing"
)

// bitWriter builds SPS payloads for tests.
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

func (w *bitWriter) se(v int32) {
	if v > 0 {
		w.ue(uint32(2*v - 1))
	} else {
		w.ue(uint32(-2 * v))
	}
}

// escape inserts emulation prevention bytes.
func escape(b []byte) []byte {
	var out []byte
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		out = append(out, c)
	}
	return out
}

type spsSpec struct {
	profile, level    byte
	chroma            uint32
	wMbs, hMaps       uint32
	frameMbsOnly      uint32
	crop              [4]uint32
	pocType           uint32
	withScalingMatrix bool
}

func buildSPS(s spsSpec) []byte {
	w := &bitWriter{}
	w.ue(0) // sps id
	if s.profile == 100 {
		w.ue(s.chroma)
		w.ue(0)
		w.ue(0)
		w.u(1, 0)
		if s.withScalingMatrix {
			w.u(1, 1)
			for i := 0; i < 8; i++ {
				if i == 0 || i == 6 {
					w.u(1, 1)
					size := 16
					if i >= 6 {
						size = 64
					}
					for j := 0; j < size; j++ {
						w.se(1)
					}
				} else {
					w.u(1, 0)
				}
			}
		} else {
			w.u(1, 0)
		}
	}
	w.ue(4) // log2_max_frame_num_minus4
	w.ue(s.pocType)
	switch s.pocType {
	case 0:
		w.ue(4)
	case 1:
		w.u(1, 0)
		w.se(-3)
		w.se(2)
		w.ue(2)
		w.se(1)
		w.se(-1)
	}
	w.ue(1)   // max_num_ref_frames
	w.u(1, 0) // gaps
	w.ue(s.wMbs - 1)
	w.ue(s.hMaps - 1)
	w.u(1, s.frameMbsOnly)
	if s.frameMbsOnly == 0 {
		w.u(1, 0)
	}
	w.u(1, 1) // direct_8x8
	if s.crop != [4]uint32{} {
		w.u(1, 1)
		for _, c := range s.crop {
			w.ue(c)
		}
	} else {
		w.u(1, 0)
	}
	w.u(1, 0) // vui_parameters_present_flag
	w.u(1, 1) // rbsp stop bit
	head := []byte{0x67, s.profile, 0x00, s.level}
	return append(head, escape(w.buf)...)
}

func TestParseSPS(t *testing.T) {
	cases := []struct {
		name string
		spec spsSpec
		w, h int
	}{
		// 360x800 portrait: 23x50 macroblocks, cropped 8 px right
		{"baseline 360x800", spsSpec{profile: 66, level: 30, chroma: 1, wMbs: 23, hMaps: 50, frameMbsOnly: 1, crop: [4]uint32{0, 4, 0, 0}}, 360, 800},
		{"high 1080x2400", spsSpec{profile: 100, level: 50, chroma: 1, wMbs: 68, hMaps: 150, frameMbsOnly: 1, crop: [4]uint32{0, 4, 0, 0}}, 1080, 2400},
		{"high with scaling lists", spsSpec{profile: 100, level: 31, chroma: 1, wMbs: 15, hMaps: 34, frameMbsOnly: 1, crop: [4]uint32{0, 0, 0, 4}, withScalingMatrix: true}, 240, 536},
		{"poc type 1", spsSpec{profile: 66, level: 13, chroma: 1, wMbs: 8, hMaps: 17, frameMbsOnly: 1, pocType: 1}, 128, 272},
		{"interlaced", spsSpec{profile: 77, level: 30, chroma: 1, wMbs: 45, hMaps: 18, frameMbsOnly: 0, crop: [4]uint32{0, 0, 0, 2}}, 720, 568},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			info, err := ParseSPS(buildSPS(c.spec))
			if err != nil {
				t.Fatal(err)
			}
			if info.Width != c.w || info.Height != c.h {
				t.Fatalf("got %dx%d, want %dx%d", info.Width, info.Height, c.w, c.h)
			}
			if info.Profile != c.spec.profile || info.Level != c.spec.level {
				t.Fatalf("profile/level %d/%d", info.Profile, info.Level)
			}
		})
	}
}

func TestParseSPSRejectsGarbage(t *testing.T) {
	for _, b := range [][]byte{nil, {0x67}, {0x68, 1, 2, 3, 4}, {0x67, 66, 0, 30}} {
		if _, err := ParseSPS(b); err == nil {
			t.Fatalf("accepted %x", b)
		}
	}
}

func TestSplitAndAVCC(t *testing.T) {
	sps := []byte{0x67, 1, 2}
	pps := []byte{0x68, 3}
	idr := []byte{0x65, 9, 9, 9}
	stream := append(append(append([]byte{0, 0, 0, 1}, sps...), append([]byte{0, 0, 1}, pps...)...), append([]byte{0, 0, 0, 1}, idr...)...)
	nals := SplitAnnexB(stream)
	if len(nals) != 3 || !bytes.Equal(nals[0], sps) || !bytes.Equal(nals[1], pps) || !bytes.Equal(nals[2], idr) {
		t.Fatalf("split: %x", nals)
	}
	s, p, err := ParamSets(stream)
	if err != nil || !bytes.Equal(s, sps) || !bytes.Equal(p, pps) {
		t.Fatalf("paramsets: %x %x %v", s, p, err)
	}
	got := ToAVCC(stream)
	want := append([]byte{0, 0, 0, 4}, idr...)
	if !bytes.Equal(got, want) {
		t.Fatalf("avcc %x want %x", got, want)
	}
}

func TestCodecString(t *testing.T) {
	if got := (SPSInfo{Profile: 0x42, Compat: 0xc0, Level: 0x1e}).CodecString(); got != "avc1.42c01e" {
		t.Fatal(got)
	}
}
