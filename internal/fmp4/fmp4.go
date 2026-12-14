// Package fmp4 writes the fragmented MP4 that browsers' Media Source
// Extensions play: one init segment per video configuration, then one small
// fragment per frame so the picture is shown as soon as it arrives.
package fmp4

import (
	"encoding/binary"
	"errors"
)

// Timescale of the video track: 90 kHz, the usual for video.
const Timescale = 90000

const trackID = 1

// box is a tiny MP4 box builder: a size placeholder, a type, then content.
type box struct{ b []byte }

func (x *box) open(typ string) int {
	at := len(x.b)
	x.b = append(x.b, 0, 0, 0, 0)
	x.b = append(x.b, typ...)
	return at
}

func (x *box) fullOpen(typ string, version byte, flags uint32) int {
	at := x.open(typ)
	x.u32(uint32(version)<<24 | flags&0xffffff)
	return at
}

func (x *box) close(at int) {
	binary.BigEndian.PutUint32(x.b[at:], uint32(len(x.b)-at))
}

func (x *box) u8(v byte)    { x.b = append(x.b, v) }
func (x *box) u16(v uint16) { x.b = binary.BigEndian.AppendUint16(x.b, v) }
func (x *box) u32(v uint32) { x.b = binary.BigEndian.AppendUint32(x.b, v) }
func (x *box) u64(v uint64) { x.b = binary.BigEndian.AppendUint64(x.b, v) }
func (x *box) raw(v []byte) { x.b = append(x.b, v...) }
func (x *box) zeros(n int)  { x.b = append(x.b, make([]byte, n)...) }

// identity matrix used by mvhd and tkhd
func (x *box) matrix() {
	for _, v := range []uint32{0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000} {
		x.u32(v)
	}
}

// Init returns the initialization segment for an H.264 track of the given
// size with the given parameter sets (NAL units without start codes).
func Init(width, height int, sps, pps []byte) ([]byte, error) {
	if len(sps) < 4 || len(pps) < 1 || len(sps) > 0xffff || len(pps) > 0xffff {
		return nil, errors.New("fmp4: bad parameter sets")
	}
	if width <= 0 || height <= 0 || width > 0xffff || height > 0xffff {
		return nil, errors.New("fmp4: bad size")
	}
	x := &box{b: make([]byte, 0, 768)}

	ftyp := x.open("ftyp")
	x.raw([]byte("isom"))
	x.u32(0x200)
	x.raw([]byte("isomiso6avc1mp41"))
	x.close(ftyp)

	moov := x.open("moov")

	mvhd := x.fullOpen("mvhd", 0, 0)
	x.u32(0)          // creation time
	x.u32(0)          // modification time
	x.u32(Timescale)  // timescale
	x.u32(0)          // duration: unknown, it is a live stream
	x.u32(0x00010000) // rate 1.0
	x.u16(0x0100)     // volume 1.0
	x.zeros(10)
	x.matrix()
	x.zeros(24) // pre_defined
	x.u32(trackID + 1)
	x.close(mvhd)

	trak := x.open("trak")
	tkhd := x.fullOpen("tkhd", 0, 0x000003) // enabled, in movie
	x.u32(0)
	x.u32(0)
	x.u32(trackID)
	x.u32(0) // reserved
	x.u32(0) // duration
	x.zeros(8)
	x.u16(0) // layer
	x.u16(0) // alternate group
	x.u16(0) // volume (video)
	x.u16(0)
	x.matrix()
	x.u32(uint32(width) << 16)
	x.u32(uint32(height) << 16)
	x.close(tkhd)

	mdia := x.open("mdia")
	mdhd := x.fullOpen("mdhd", 0, 0)
	x.u32(0)
	x.u32(0)
	x.u32(Timescale)
	x.u32(0)
	x.u16(0x55c4) // language "und"
	x.u16(0)
	x.close(mdhd)

	hdlr := x.fullOpen("hdlr", 0, 0)
	x.u32(0)
	x.raw([]byte("vide"))
	x.zeros(12)
	x.raw([]byte("Video\x00"))
	x.close(hdlr)

	minf := x.open("minf")
	vmhd := x.fullOpen("vmhd", 0, 1)
	x.zeros(8)
	x.close(vmhd)
	dinf := x.open("dinf")
	dref := x.fullOpen("dref", 0, 0)
	x.u32(1)
	url := x.fullOpen("url ", 0, 1) // media is in the same file
	x.close(url)
	x.close(dref)
	x.close(dinf)

	stbl := x.open("stbl")
	stsd := x.fullOpen("stsd", 0, 0)
	x.u32(1)
	avc1 := x.open("avc1")
	x.zeros(6)
	x.u16(1) // data reference index
	x.zeros(16)
	x.u16(uint16(width))
	x.u16(uint16(height))
	x.u32(0x00480000) // 72 dpi
	x.u32(0x00480000)
	x.u32(0)
	x.u16(1)    // frame count
	x.zeros(32) // compressor name
	x.u16(0x0018)
	x.u16(0xffff)
	avcC := x.open("avcC")
	x.u8(1)      // configurationVersion
	x.u8(sps[1]) // profile
	x.u8(sps[2]) // compatibility
	x.u8(sps[3]) // level
	x.u8(0xff)   // 4-byte NAL lengths
	x.u8(0xe1)   // one SPS
	x.u16(uint16(len(sps)))
	x.raw(sps)
	x.u8(1) // one PPS
	x.u16(uint16(len(pps)))
	x.raw(pps)
	x.close(avcC)
	x.close(avc1)
	x.close(stsd)
	for _, t := range []string{"stts", "stsc", "stco"} {
		at := x.fullOpen(t, 0, 0)
		x.u32(0)
		x.close(at)
	}
	stsz := x.fullOpen("stsz", 0, 0)
	x.u32(0)
	x.u32(0)
	x.close(stsz)
	x.close(stbl)
	x.close(minf)
	x.close(mdia)
	x.close(trak)

	mvex := x.open("mvex")
	trex := x.fullOpen("trex", 0, 0)
	x.u32(trackID)
	x.u32(1) // default sample description index
	x.u32(0)
	x.u32(0)
	x.u32(0)
	x.close(trex)
	x.close(mvex)

	x.close(moov)
	return x.b, nil
}

// Sample flags (ISO/IEC 14496-12 8.8.3.1).
const (
	flagsSync    = 0x02000000 // depends on no other sample
	flagsNonSync = 0x01010000 // depends on others, not a sync sample
)

// Fragment returns one movie fragment holding a single sample. seq starts
// at 1 and increases; baseTime and duration are in Timescale units; sample
// is the frame in length-prefixed (AVCC) form.
func Fragment(seq uint32, baseTime uint64, duration uint32, key bool, sample []byte) []byte {
	x := &box{b: make([]byte, 0, 112+len(sample))}
	moof := x.open("moof")
	mfhd := x.fullOpen("mfhd", 0, 0)
	x.u32(seq)
	x.close(mfhd)
	traf := x.open("traf")
	tfhd := x.fullOpen("tfhd", 0, 0x020000) // default-base-is-moof
	x.u32(trackID)
	x.close(tfhd)
	tfdt := x.fullOpen("tfdt", 1, 0)
	x.u64(baseTime)
	x.close(tfdt)
	// data offset, duration, size, flags
	trun := x.fullOpen("trun", 0, 0x000001|0x000100|0x000200|0x000400)
	x.u32(1)
	offsetAt := len(x.b)
	x.u32(0) // data offset, patched below
	x.u32(duration)
	x.u32(uint32(len(sample)))
	if key {
		x.u32(flagsSync)
	} else {
		x.u32(flagsNonSync)
	}
	x.close(trun)
	x.close(traf)
	x.close(moof)
	// The sample starts right after the mdat header.
	binary.BigEndian.PutUint32(x.b[offsetAt:], uint32(len(x.b)+8))
	mdat := x.open("mdat")
	x.raw(sample)
	x.close(mdat)
	return x.b
}
