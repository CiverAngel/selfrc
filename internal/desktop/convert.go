// Package desktop shares a Windows desktop the way scrcpy shares a phone
// screen: it captures the screen, encodes H.264 and injects mouse and
// keyboard input. Its Session speaks the same packets as internal/scrcpy,
// so internal/stream and the web console work unchanged.
//
// This file holds the portable parts: colour conversion and scaling.
package desktop

import (
	"runtime"
	"sync"
)

// Converter turns a BGRA screen image into an NV12 picture of another size,
// scaling with bilinear filtering and BT.709 limited-range colours (what the
// encoder is told to write into the stream).
type Converter struct {
	sw, sh, dw, dh int
	// for every destination column / row: the first source column / row and
	// the weight (0..256) of the next one
	x0, y0 []int32
	xf, yf []int32
	work   int
}

// NewConverter prepares a conversion from sw x sh to dw x dh (both even).
func NewConverter(sw, sh, dw, dh int) *Converter {
	c := &Converter{sw: sw, sh: sh, dw: dw, dh: dh}
	c.x0, c.xf = axis(sw, dw)
	c.y0, c.yf = axis(sh, dh)
	c.work = runtime.NumCPU() / 2
	if c.work < 1 {
		c.work = 1
	}
	if c.work > 8 {
		c.work = 8
	}
	return c
}

// axis maps each destination index to a source position (pixel centres
// aligned), split into an integer part and a 0..256 fraction.
func axis(src, dst int) (i0, f []int32) {
	i0 = make([]int32, dst)
	f = make([]int32, dst)
	for d := 0; d < dst; d++ {
		// source position of this pixel's centre, in 1/256 pixels
		p := ((2*d+1)*src*256)/(2*dst) - 128
		if p < 0 {
			p = 0
		}
		i := p >> 8
		fr := p & 255
		if i >= src-1 {
			i, fr = src-1, 0
		}
		i0[d], f[d] = int32(i), int32(fr)
	}
	return i0, f
}

// Size returns the NV12 buffer size for the destination.
func (c *Converter) Size() int { return c.dw*c.dh + c.dw*c.dh/2 }

// Convert fills dst (Size bytes) from src (BGRA rows of stride bytes).
func (c *Converter) Convert(dst, src []byte, stride int) {
	pairs := c.dh / 2
	if c.work == 1 || pairs < 16 {
		c.rows(dst, src, stride, 0, pairs)
		return
	}
	var wg sync.WaitGroup
	per := (pairs + c.work - 1) / c.work
	for from := 0; from < pairs; from += per {
		to := from + per
		if to > pairs {
			to = pairs
		}
		wg.Add(1)
		go func(from, to int) {
			defer wg.Done()
			c.rows(dst, src, stride, from, to)
		}(from, to)
	}
	wg.Wait()
}

// rows converts destination row pairs [from, to).
func (c *Converter) rows(dst, src []byte, stride, from, to int) {
	dw := c.dw
	yPlane := dst[:dw*c.dh]
	uv := dst[dw*c.dh:]
	same := c.sw == c.dw && c.sh == c.dh
	for pr := from; pr < to; pr++ {
		r0, r1 := 2*pr, 2*pr+1
		yRow0 := yPlane[r0*dw : r0*dw+dw]
		yRow1 := yPlane[r1*dw : r1*dw+dw]
		uvRow := uv[pr*dw : pr*dw+dw]
		for x := 0; x+1 < dw; x += 2 {
			var r, g, b [4]int32
			if same {
				o := r0*stride + x*4
				b[0], g[0], r[0] = int32(src[o]), int32(src[o+1]), int32(src[o+2])
				b[1], g[1], r[1] = int32(src[o+4]), int32(src[o+5]), int32(src[o+6])
				o += stride
				b[2], g[2], r[2] = int32(src[o]), int32(src[o+1]), int32(src[o+2])
				b[3], g[3], r[3] = int32(src[o+4]), int32(src[o+5]), int32(src[o+6])
			} else {
				r[0], g[0], b[0] = c.sample(src, stride, x, r0)
				r[1], g[1], b[1] = c.sample(src, stride, x+1, r0)
				r[2], g[2], b[2] = c.sample(src, stride, x, r1)
				r[3], g[3], b[3] = c.sample(src, stride, x+1, r1)
			}
			yRow0[x] = luma(r[0], g[0], b[0])
			yRow0[x+1] = luma(r[1], g[1], b[1])
			yRow1[x] = luma(r[2], g[2], b[2])
			yRow1[x+1] = luma(r[3], g[3], b[3])
			ar := (r[0] + r[1] + r[2] + r[3] + 2) >> 2
			ag := (g[0] + g[1] + g[2] + g[3] + 2) >> 2
			ab := (b[0] + b[1] + b[2] + b[3] + 2) >> 2
			uvRow[x] = clamp8(128 + ((-26*ar - 86*ag + 112*ab + 128) >> 8))
			uvRow[x+1] = clamp8(128 + ((112*ar - 102*ag - 10*ab + 128) >> 8))
		}
	}
}

// sample returns the bilinear-filtered colour of destination pixel (x, y).
func (c *Converter) sample(src []byte, stride, x, y int) (r, g, b int32) {
	sx, fx := int(c.x0[x]), c.xf[x]
	sy, fy := int(c.y0[y]), c.yf[y]
	sx1, sy1 := sx+1, sy+1
	if sx1 >= c.sw {
		sx1 = sx
	}
	if sy1 >= c.sh {
		sy1 = sy
	}
	o00 := sy*stride + sx*4
	o01 := sy*stride + sx1*4
	o10 := sy1*stride + sx*4
	o11 := sy1*stride + sx1*4
	w00 := (256 - fx) * (256 - fy)
	w01 := fx * (256 - fy)
	w10 := (256 - fx) * fy
	w11 := fx * fy
	mix := func(i int) int32 {
		return (int32(src[o00+i])*w00 + int32(src[o01+i])*w01 + int32(src[o10+i])*w10 + int32(src[o11+i])*w11 + 32768) >> 16
	}
	return mix(2), mix(1), mix(0)
}

func luma(r, g, b int32) byte { return byte(16 + ((47*r + 157*g + 16*b + 128) >> 8)) }

func clamp8(v int32) byte {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return byte(v)
}

// FitSize picks the encoded size for a sw x sh screen whose long side may be
// at most maxLong (0: no limit): same shape, both sides even, never larger
// than the screen.
func FitSize(sw, sh, maxLong int) (w, h int) {
	w, h = sw, sh
	long := sw
	if sh > long {
		long = sh
	}
	if maxLong > 0 && long > maxLong {
		w = sw * maxLong / long
		h = sh * maxLong / long
	}
	w &^= 1
	h &^= 1
	if w < 2 {
		w = 2
	}
	if h < 2 {
		h = 2
	}
	return w, h
}
