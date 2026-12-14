package render

import (
	"image"
	"image/color"
	"sort"

	"github.com/go-gl/mathgl/mgl32"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// drawLabels draws name tags (pixel font on a dark translucent box), farthest first.
func (r *Renderer) drawLabels(img *image.RGBA, labels []label, vp mgl32.Mat4) {
	sort.Slice(labels, func(i, j int) bool { return labels[i].dist > labels[j].dist })
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	scale := 1
	if H >= 700 {
		scale = 2
	}
	for _, l := range labels {
		c := vp.Mul4x1(l.pos.Vec4(1))
		if c[3] <= 0.1 || l.dist > 64 {
			continue
		}
		x := (c[0]/c[3]*0.5 + 0.5) * float32(W)
		y := (1 - (c[1]/c[3]*0.5 + 0.5)) * float32(H)
		DrawText(img, int(x), int(y), l.text, scale, true)
	}
}

// DrawText draws text centred (or left-aligned) at x, with its baseline box ending at y.
func DrawText(img *image.RGBA, x, y int, text string, scale int, centre bool) {
	face := basicfont.Face7x13
	w := font.MeasureString(face, text).Ceil()
	h := 13
	tmp := image.NewRGBA(image.Rect(0, 0, w+4, h+2))
	for i := 0; i < len(tmp.Pix); i += 4 {
		tmp.Pix[i+3] = 110
	}
	d := font.Drawer{Dst: tmp, Src: image.NewUniform(color.RGBA{255, 255, 255, 255}), Face: face, Dot: fixed.P(2, 11)}
	d.DrawString(text)
	tw, th := tmp.Bounds().Dx()*scale, tmp.Bounds().Dy()*scale
	x0, y0 := x, y-th
	if centre {
		x0 = x - tw/2
	}
	b := img.Bounds()
	for ty := 0; ty < th; ty++ {
		py := y0 + ty
		if py < b.Min.Y || py >= b.Max.Y {
			continue
		}
		for tx := 0; tx < tw; tx++ {
			px := x0 + tx
			if px < b.Min.X || px >= b.Max.X {
				continue
			}
			s := tmp.PixOffset(tx/scale, ty/scale)
			a := uint32(tmp.Pix[s+3])
			o := img.PixOffset(px, py)
			for k := 0; k < 3; k++ {
				img.Pix[o+k] = uint8((uint32(tmp.Pix[s+k])*255 + uint32(img.Pix[o+k])*(255-a)) / 255)
			}
		}
	}
}
