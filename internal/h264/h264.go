// Package h264 holds the small amount of H.264 bitstream handling the agent
// needs: splitting Annex-B access units, converting them to length-prefixed
// samples for MP4, and reading the picture size out of an SPS.
package h264

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// NAL unit types used here.
const (
	NALSPS = 7
	NALPPS = 8
)

// SplitAnnexB returns the NAL units of an Annex-B byte stream, without their
// start codes. Empty units are dropped.
func SplitAnnexB(b []byte) [][]byte {
	var nals [][]byte
	start := -1
	i := 0
	for i+2 < len(b) {
		// A start code is 00 00 01, optionally preceded by another 00.
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			if start >= 0 {
				end := i
				if end > start && b[end-1] == 0 {
					end-- // four-byte start code: drop its leading zero
				}
				if end > start {
					nals = append(nals, b[start:end])
				}
			}
			i += 3
			start = i
			continue
		}
		i++
	}
	if start >= 0 && start < len(b) {
		nals = append(nals, b[start:])
	} else if start < 0 && len(b) > 0 {
		// No start code at all: treat the whole buffer as one unit.
		nals = append(nals, b)
	}
	return nals
}

// NALType returns the nal_unit_type of a unit, or -1 for an empty one.
func NALType(nal []byte) int {
	if len(nal) == 0 {
		return -1
	}
	return int(nal[0] & 0x1f)
}

// ToAVCC converts an Annex-B access unit to the 4-byte length-prefixed form
// MP4 samples use. Parameter sets are left out: they travel in the avcC box.
func ToAVCC(annexB []byte) []byte {
	nals := SplitAnnexB(annexB)
	size := 0
	for _, n := range nals {
		if t := NALType(n); t == NALSPS || t == NALPPS {
			continue
		}
		size += 4 + len(n)
	}
	out := make([]byte, 0, size)
	for _, n := range nals {
		if t := NALType(n); t == NALSPS || t == NALPPS {
			continue
		}
		out = binary.BigEndian.AppendUint32(out, uint32(len(n)))
		out = append(out, n...)
	}
	return out
}

// ParamSets extracts the first SPS and PPS from a config packet.
func ParamSets(annexB []byte) (sps, pps []byte, err error) {
	for _, n := range SplitAnnexB(annexB) {
		switch NALType(n) {
		case NALSPS:
			if sps == nil {
				sps = n
			}
		case NALPPS:
			if pps == nil {
				pps = n
			}
		}
	}
	if sps == nil || pps == nil {
		return nil, nil, errors.New("h264: config packet without SPS and PPS")
	}
	return sps, pps, nil
}

// SPSInfo is what the agent needs from a sequence parameter set.
type SPSInfo struct {
	Width, Height int
	Profile       byte
	Compat        byte
	Level         byte
}

// CodecString is the RFC 6381 codec name browsers want, e.g. avc1.42c01e.
func (s SPSInfo) CodecString() string {
	return fmt.Sprintf("avc1.%02x%02x%02x", s.Profile, s.Compat, s.Level)
}

// ParseSPS reads the profile, level and cropped picture size of an SPS NAL
// unit (including its one-byte header).
func ParseSPS(nal []byte) (SPSInfo, error) {
	if len(nal) < 4 || NALType(nal) != NALSPS {
		return SPSInfo{}, errors.New("h264: not an SPS")
	}
	info := SPSInfo{Profile: nal[1], Compat: nal[2], Level: nal[3]}
	r := &bitReader{b: unescape(nal[4:])}

	r.ue() // seq_parameter_set_id
	chroma := uint32(1)
	switch info.Profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chroma = r.ue()
		if chroma == 3 {
			r.u(1) // separate_colour_plane_flag
		}
		r.ue()           // bit_depth_luma_minus8
		r.ue()           // bit_depth_chroma_minus8
		r.u(1)           // qpprime_y_zero_transform_bypass_flag
		if r.u(1) == 1 { // seq_scaling_matrix_present_flag
			lists := 8
			if chroma == 3 {
				lists = 12
			}
			for i := 0; i < lists; i++ {
				if r.u(1) == 1 {
					size := 16
					if i >= 6 {
						size = 64
					}
					r.skipScalingList(size)
				}
			}
		}
	}
	r.ue()          // log2_max_frame_num_minus4
	switch r.ue() { // pic_order_cnt_type
	case 0:
		r.ue() // log2_max_pic_order_cnt_lsb_minus4
	case 1:
		r.u(1) // delta_pic_order_always_zero_flag
		r.se() // offset_for_non_ref_pic
		r.se() // offset_for_top_to_bottom_field
		n := r.ue()
		if n > 255 {
			return SPSInfo{}, errors.New("h264: bad SPS")
		}
		for i := uint32(0); i < n; i++ {
			r.se()
		}
	}
	r.ue() // max_num_ref_frames
	r.u(1) // gaps_in_frame_num_value_allowed_flag
	wMbs := r.ue() + 1
	hMapUnits := r.ue() + 1
	frameMbsOnly := r.u(1)
	if frameMbsOnly == 0 {
		r.u(1) // mb_adaptive_frame_field_flag
	}
	r.u(1) // direct_8x8_inference_flag
	var cl, cr, ct, cb uint32
	if r.u(1) == 1 { // frame_cropping_flag
		cl, cr, ct, cb = r.ue(), r.ue(), r.ue(), r.ue()
	}
	if r.err != nil {
		return SPSInfo{}, r.err
	}

	cropX, cropY := uint32(1), 2-frameMbsOnly
	switch chroma {
	case 1: // 4:2:0
		cropX, cropY = 2, 2*(2-frameMbsOnly)
	case 2: // 4:2:2
		cropX = 2
	}
	w := int(wMbs*16) - int((cl+cr)*cropX)
	h := int((2-frameMbsOnly)*hMapUnits*16) - int((ct+cb)*cropY)
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return SPSInfo{}, errors.New("h264: implausible SPS size")
	}
	info.Width, info.Height = w, h
	return info, nil
}

// unescape removes emulation prevention bytes (00 00 03 -> 00 00).
func unescape(b []byte) []byte {
	out := make([]byte, 0, len(b))
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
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

type bitReader struct {
	b   []byte
	pos int // in bits
	err error
}

func (r *bitReader) u(n int) uint32 {
	var v uint32
	for i := 0; i < n; i++ {
		if r.pos >= len(r.b)*8 {
			if r.err == nil {
				r.err = errors.New("h264: SPS truncated")
			}
			return 0
		}
		bit := (r.b[r.pos/8] >> (7 - uint(r.pos%8))) & 1
		v = v<<1 | uint32(bit)
		r.pos++
	}
	return v
}

func (r *bitReader) ue() uint32 {
	zeros := 0
	for r.u(1) == 0 {
		if r.err != nil || zeros > 31 {
			if r.err == nil {
				r.err = errors.New("h264: bad exp-Golomb code")
			}
			return 0
		}
		zeros++
	}
	if zeros == 0 {
		return 0
	}
	return (1<<uint(zeros) - 1) + r.u(zeros)
}

func (r *bitReader) se() int32 {
	k := r.ue()
	if k&1 == 1 {
		return int32((k + 1) / 2)
	}
	return -int32(k / 2)
}

func (r *bitReader) skipScalingList(size int) {
	last, next := int32(8), int32(8)
	for j := 0; j < size; j++ {
		if next != 0 {
			delta := r.se()
			next = (last + delta + 256) % 256
		}
		if next != 0 {
			last = next
		}
	}
}
