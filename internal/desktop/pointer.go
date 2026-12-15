package desktop

// Pointer shapes as Desktop Duplication reports them
// (DXGI_OUTDUPL_POINTER_SHAPE_TYPE).
const (
	shapeMonochrome  = 1 // 1 bpp AND mask over 1 bpp XOR mask (height is doubled)
	shapeColor       = 2 // 32 bpp BGRA with alpha
	shapeMaskedColor = 4 // 32 bpp: alpha 0 = replace with colour, 0xFF = XOR with colour
)

// pointer draws a mouse pointer into a BGRA image and can undo it.
type pointer struct {
	saved  []byte
	sx, sy int // saved rectangle in the image
	sw, sh int
}

// draw paints shape (typ, w, h, pitch) with its top-left at (x, y) into img
// (iw x ih, 4 bytes per pixel), remembering what it covered.
func (p *pointer) draw(img []byte, iw, ih int, shape []byte, typ uint32, w, h, pitch, x, y int) {
	p.sw, p.sh = 0, 0
	if typ == shapeMonochrome {
		h /= 2
	}
	// clip to the image
	x0, y0, x1, y1 := x, y, x+w, y+h
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > iw {
		x1 = iw
	}
	if y1 > ih {
		y1 = ih
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}
	p.sx, p.sy, p.sw, p.sh = x0, y0, x1-x0, y1-y0
	need := p.sw * p.sh * 4
	if cap(p.saved) < need {
		p.saved = make([]byte, need)
	}
	p.saved = p.saved[:need]
	for row := 0; row < p.sh; row++ {
		o := ((y0+row)*iw + x0) * 4
		copy(p.saved[row*p.sw*4:(row+1)*p.sw*4], img[o:o+p.sw*4])
	}

	for iy := y0; iy < y1; iy++ {
		sy := iy - y
		for ix := x0; ix < x1; ix++ {
			sx := ix - x
			o := (iy*iw + ix) * 4
			switch typ {
			case shapeColor:
				s := sy*pitch + sx*4
				if s+3 >= len(shape) {
					continue
				}
				a := int(shape[s+3])
				if a == 0 {
					continue
				}
				for c := 0; c < 3; c++ {
					img[o+c] = byte((int(shape[s+c])*a + int(img[o+c])*(255-a) + 127) / 255)
				}
			case shapeMaskedColor:
				s := sy*pitch + sx*4
				if s+3 >= len(shape) {
					continue
				}
				if shape[s+3] == 0 {
					img[o], img[o+1], img[o+2] = shape[s], shape[s+1], shape[s+2]
				} else {
					img[o] ^= shape[s]
					img[o+1] ^= shape[s+1]
					img[o+2] ^= shape[s+2]
				}
			case shapeMonochrome:
				andOff := sy*pitch + sx/8
				xorOff := (sy+h)*pitch + sx/8
				if xorOff >= len(shape) {
					continue
				}
				bit := byte(0x80 >> (sx % 8))
				and := shape[andOff]&bit != 0
				xor := shape[xorOff]&bit != 0
				switch {
				case !and && !xor:
					img[o], img[o+1], img[o+2] = 0, 0, 0
				case !and && xor:
					img[o], img[o+1], img[o+2] = 255, 255, 255
				case and && xor:
					img[o], img[o+1], img[o+2] = ^img[o], ^img[o+1], ^img[o+2]
				}
			}
		}
	}
}

// undo restores what the last draw covered.
func (p *pointer) undo(img []byte, iw int) {
	for row := 0; row < p.sh; row++ {
		o := ((p.sy+row)*iw + p.sx) * 4
		copy(img[o:o+p.sw*4], p.saved[row*p.sw*4:(row+1)*p.sw*4])
	}
	p.sw, p.sh = 0, 0
}
