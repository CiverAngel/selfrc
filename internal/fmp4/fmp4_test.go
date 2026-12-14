package fmp4

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// walk parses a box tree and returns the path of every box, e.g. "moov/trak".
func walk(t *testing.T, b []byte, prefix string, out *[]string, containers map[string]int) {
	t.Helper()
	for len(b) > 0 {
		if len(b) < 8 {
			t.Fatalf("%s: trailing %d bytes", prefix, len(b))
		}
		size := int(binary.BigEndian.Uint32(b))
		typ := string(b[4:8])
		if size < 8 || size > len(b) {
			t.Fatalf("%s%s: bad size %d of %d", prefix, typ, size, len(b))
		}
		path := prefix + typ
		*out = append(*out, path)
		if skip, ok := containers[typ]; ok {
			walk(t, b[8+skip:size], path+"/", out, containers)
		}
		b = b[size:]
	}
}

var containers = map[string]int{
	"moov": 0, "trak": 0, "mdia": 0, "minf": 0, "dinf": 0, "stbl": 0, "mvex": 0,
	"moof": 0, "traf": 0,
	"stsd": 8, // full box header + entry count
	"dref": 8,
	"avc1": 78, // visual sample entry fields
}

func TestInitStructure(t *testing.T) {
	sps := []byte{0x67, 0x42, 0xc0, 0x1e, 0xaa}
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	b, err := Init(360, 800, sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	walk(t, b, "", &paths, containers)
	for _, want := range []string{"ftyp", "moov/mvhd", "moov/trak/tkhd", "moov/trak/mdia/minf/stbl/stsd/avc1/avcC", "moov/mvex/trex"} {
		found := false
		for _, p := range paths {
			if p == want {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %s in %v", want, paths)
		}
	}
	if !bytes.Contains(b, sps) || !bytes.Contains(b, pps) {
		t.Error("parameter sets not embedded")
	}
	if _, err := Init(0, 10, sps, pps); err == nil {
		t.Error("accepted zero width")
	}
	if _, err := Init(10, 10, []byte{0x67}, pps); err == nil {
		t.Error("accepted short SPS")
	}
}

func TestFragment(t *testing.T) {
	sample := []byte{0, 0, 0, 3, 0x65, 1, 2}
	b := Fragment(7, 123456789, 3000, true, sample)
	var paths []string
	walk(t, b, "", &paths, containers)
	want := []string{"moof", "moof/mfhd", "moof/traf", "moof/traf/tfhd", "moof/traf/tfdt", "moof/traf/trun", "mdat"}
	if len(paths) != len(want) {
		t.Fatalf("paths %v", paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("paths %v", paths)
		}
	}
	// The trun data offset must point at the sample inside mdat.
	trun := bytes.Index(b, []byte("trun"))
	off := int(binary.BigEndian.Uint32(b[trun+12:]))
	if !bytes.Equal(b[off:off+len(sample)], sample) {
		t.Fatalf("data offset %d does not point at the sample", off)
	}
	tfdt := bytes.Index(b, []byte("tfdt"))
	if got := binary.BigEndian.Uint64(b[tfdt+8:]); got != 123456789 {
		t.Fatalf("tfdt %d", got)
	}
	flags := binary.BigEndian.Uint32(b[trun+24:])
	if flags != flagsSync {
		t.Fatalf("key frame flags %x", flags)
	}
	nb := Fragment(8, 0, 3000, false, sample)
	trun = bytes.Index(nb, []byte("trun"))
	if binary.BigEndian.Uint32(nb[trun+24:]) != flagsNonSync {
		t.Fatal("non-key flags")
	}
}
