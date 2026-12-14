package assets

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"sync"
)

// Texture is an RGBA image. Each pixel is packed as R | G<<8 | B<<16 | A<<24 (the byte order of
// image.RGBA), so it can be copied into frames directly.
type Texture struct {
	W, H int
	Pix  []uint32
	// Frames > 1 for animated (flipbook) textures stacked vertically; each frame is W×FrameH.
	Frames     int
	FrameH     int
	TicksFrame int
	// Translucent is set when some pixels are partially transparent (water, stained glass).
	Translucent bool
	// Cutout is set when some pixels are fully transparent (leaves, flowers).
	Cutout bool

	frameMu sync.Mutex
	frames  []*Texture
}

// At returns the pixel at (x, y), wrapping coordinates.
func (t *Texture) At(x, y int) uint32 {
	x %= t.W
	y %= t.H
	if x < 0 {
		x += t.W
	}
	if y < 0 {
		y += t.H
	}
	return t.Pix[y*t.W+x]
}

// Frame returns a single-frame texture for an animated texture at a game tick.
func (t *Texture) Frame(tick float64) *Texture {
	if t.Frames <= 1 {
		return t
	}
	tf := t.TicksFrame
	if tf <= 0 {
		tf = 1
	}
	f := int(tick/float64(tf)) % t.Frames
	if f < 0 {
		f += t.Frames
	}
	t.frameMu.Lock()
	defer t.frameMu.Unlock()
	if t.frames == nil {
		t.frames = make([]*Texture, t.Frames)
	}
	if t.frames[f] == nil {
		t.frames[f] = &Texture{W: t.W, H: t.FrameH, Pix: t.Pix[f*t.W*t.FrameH : (f+1)*t.W*t.FrameH], Frames: 1, FrameH: t.FrameH, Translucent: t.Translucent, Cutout: t.Cutout}
	}
	return t.frames[f]
}

// FromImage converts an image.
func FromImage(img image.Image) *Texture {
	b := img.Bounds()
	rgba, ok := img.(*image.NRGBA)
	if !ok {
		rgba = image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	}
	t := &Texture{W: b.Dx(), H: b.Dy(), Pix: make([]uint32, b.Dx()*b.Dy()), Frames: 1, FrameH: b.Dy()}
	for y := 0; y < t.H; y++ {
		row := rgba.Pix[y*rgba.Stride:]
		for x := 0; x < t.W; x++ {
			p := row[x*4 : x*4+4]
			t.Pix[y*t.W+x] = uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16 | uint32(p[3])<<24
		}
	}
	t.scanAlpha()
	return t
}

func (t *Texture) scanAlpha() {
	for _, p := range t.Pix {
		a := p >> 24
		if a == 0 {
			t.Cutout = true
		} else if a < 250 {
			t.Translucent = true
		}
	}
}

// FromRGBA wraps raw RGBA bytes (as in player skins).
func FromRGBA(w, h int, data []byte) (*Texture, error) {
	if w <= 0 || h <= 0 || len(data) < w*h*4 {
		return nil, errors.New("invalid RGBA image")
	}
	t := &Texture{W: w, H: h, Pix: make([]uint32, w*h), Frames: 1, FrameH: h}
	for i := range t.Pix {
		p := data[i*4 : i*4+4]
		t.Pix[i] = uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16 | uint32(p[3])<<24
	}
	t.scanAlpha()
	return t, nil
}

// Decode decodes a PNG, JPEG or TGA file.
func Decode(name string, b []byte) (*Texture, error) {
	if len(name) > 4 && name[len(name)-4:] == ".tga" {
		return decodeTGA(b)
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return FromImage(img), nil
}

// decodeTGA decodes uncompressed and RLE true-colour/greyscale TGA images.
func decodeTGA(b []byte) (*Texture, error) {
	if len(b) < 18 {
		return nil, errors.New("tga: too short")
	}
	idLen := int(b[0])
	cmapType := b[1]
	typ := b[2]
	cmapLen := int(b[5]) | int(b[6])<<8
	cmapDepth := int(b[7])
	w := int(b[12]) | int(b[13])<<8
	h := int(b[14]) | int(b[15])<<8
	bpp := int(b[16])
	desc := b[17]
	if w == 0 || h == 0 {
		return nil, errors.New("tga: empty image")
	}
	if typ != 2 && typ != 10 && typ != 3 && typ != 11 {
		return nil, fmt.Errorf("tga: unsupported image type %d", typ)
	}
	pos := 18 + idLen
	if cmapType == 1 {
		pos += cmapLen * ((cmapDepth + 7) / 8)
	}
	bytesPP := bpp / 8
	if bytesPP < 1 || bytesPP > 4 {
		return nil, fmt.Errorf("tga: unsupported depth %d", bpp)
	}
	n := w * h
	raw := make([]byte, 0, n*bytesPP)
	if typ == 2 || typ == 3 {
		end := pos + n*bytesPP
		if end > len(b) {
			return nil, errors.New("tga: truncated")
		}
		raw = append(raw, b[pos:end]...)
	} else {
		for len(raw) < n*bytesPP {
			if pos >= len(b) {
				return nil, errors.New("tga: truncated RLE")
			}
			hdr := b[pos]
			pos++
			count := int(hdr&0x7f) + 1
			if hdr&0x80 != 0 {
				if pos+bytesPP > len(b) {
					return nil, errors.New("tga: truncated RLE")
				}
				px := b[pos : pos+bytesPP]
				pos += bytesPP
				for i := 0; i < count; i++ {
					raw = append(raw, px...)
				}
			} else {
				end := pos + count*bytesPP
				if end > len(b) {
					return nil, errors.New("tga: truncated RLE")
				}
				raw = append(raw, b[pos:end]...)
				pos = end
			}
		}
	}
	t := &Texture{W: w, H: h, Pix: make([]uint32, n), Frames: 1, FrameH: h}
	topDown := desc&0x20 != 0
	rightToLeft := desc&0x10 != 0
	for i := 0; i < n; i++ {
		px := raw[i*bytesPP : i*bytesPP+bytesPP]
		var r, g, bl, a byte = 0, 0, 0, 255
		switch bytesPP {
		case 1:
			r, g, bl = px[0], px[0], px[0]
		case 2:
			v := uint16(px[0]) | uint16(px[1])<<8
			r, g, bl = byte((v>>10)&31)<<3, byte((v>>5)&31)<<3, byte(v&31)<<3
		case 3:
			bl, g, r = px[0], px[1], px[2]
		case 4:
			bl, g, r, a = px[0], px[1], px[2], px[3]
		}
		x, y := i%w, i/w
		if !topDown {
			y = h - 1 - y
		}
		if rightToLeft {
			x = w - 1 - x
		}
		t.Pix[y*w+x] = uint32(r) | uint32(g)<<8 | uint32(bl)<<16 | uint32(a)<<24
	}
	t.scanAlpha()
	return t, nil
}
