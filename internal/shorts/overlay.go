package shorts

import (
	_ "embed"
	"image"
	"image/color"
	"math"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed fonts/Montserrat-Black.ttf
var montserratTTF []byte

//go:embed fonts/Anton-Regular.ttf
var antonTTF []byte

var (
	fontsOnce sync.Once
	heavy     *opentype.Font
	tall      *opentype.Font
	faces     = map[[2]int]font.Face{}
	facesMu   sync.Mutex
)

func loadFonts() {
	fontsOnce.Do(func() {
		heavy, _ = opentype.Parse(montserratTTF)
		tall, _ = opentype.Parse(antonTTF)
	})
}

// face returns a cached face: kind 0 = Montserrat Black, 1 = Anton.
func face(kind, size int) font.Face {
	loadFonts()
	facesMu.Lock()
	defer facesMu.Unlock()
	k := [2]int{kind, size}
	if f, ok := faces[k]; ok {
		return f
	}
	src := heavy
	if kind == 1 {
		src = tall
	}
	f, err := opentype.NewFace(src, &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		panic(err)
	}
	faces[k] = f
	return f
}

// textStyle describes a caption.
type textStyle struct {
	Kind    int
	Size    int
	Fill    color.RGBA
	Stroke  color.RGBA
	StrokeW int     // outline width in pixels
	Scale   float64 // extra scale for pop animations (1 = none)
	Alpha   float64
	Shadow  bool
}

// drawText draws centred text (several lines separated by \n) with its centre at (cx, cy).
func drawText(dst *image.RGBA, cx, cy int, text string, st textStyle) {
	if st.Alpha <= 0 {
		return
	}
	if st.Scale <= 0 {
		st.Scale = 1
	}
	size := int(math.Round(float64(st.Size) * st.Scale))
	if size < 4 {
		return
	}
	f := face(st.Kind, size)
	lines := strings.Split(text, "\n")
	lineH := int(float64(size) * 1.12)
	m := f.Metrics()
	asc := m.Ascent.Ceil()
	totalH := lineH*(len(lines)-1) + asc
	y0 := cy - totalH/2
	sw := int(math.Round(float64(st.StrokeW) * st.Scale))
	for i, line := range lines {
		w := font.MeasureString(f, line).Ceil()
		// Render the line into a mask with room for the outline.
		mw, mh := w+2*sw+4, lineH+2*sw+4
		mask := image.NewAlpha(image.Rect(0, 0, mw, mh))
		d := font.Drawer{Dst: mask, Src: image.Opaque, Face: f, Dot: fixed.P(sw+2, sw+2+asc)}
		d.DrawString(line)
		x := cx - mw/2
		y := y0 + i*lineH - sw - 2
		if st.Shadow {
			composite(dst, dilate(mask, sw+2), x+int(4*st.Scale), y+int(6*st.Scale), color.RGBA{0, 0, 0, 140}, st.Alpha)
		}
		if sw > 0 {
			composite(dst, dilate(mask, sw), x, y, st.Stroke, st.Alpha)
		}
		composite(dst, mask, x, y, st.Fill, st.Alpha)
	}
}

// textWidth returns the width of a line.
func textWidth(kind, size int, s string) int {
	return font.MeasureString(face(kind, size), s).Ceil()
}

// dilate grows a mask by r pixels (round brush), for outlines.
func dilate(m *image.Alpha, r int) *image.Alpha {
	if r <= 0 {
		return m
	}
	b := m.Bounds()
	out := image.NewAlpha(b)
	// Horizontal then vertical max filter with a disc approximation.
	tmp := image.NewAlpha(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			var mx uint8
			for dx := -r; dx <= r; dx++ {
				xx := x + dx
				if xx < b.Min.X || xx >= b.Max.X {
					continue
				}
				if v := m.Pix[m.PixOffset(xx, y)]; v > mx {
					mx = v
				}
			}
			tmp.Pix[tmp.PixOffset(x, y)] = mx
		}
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			var mx uint8
			for dy := -r; dy <= r; dy++ {
				yy := y + dy
				if yy < b.Min.Y || yy >= b.Max.Y {
					continue
				}
				if v := tmp.Pix[tmp.PixOffset(x, yy)]; v > mx {
					mx = v
				}
			}
			out.Pix[out.PixOffset(x, y)] = mx
		}
	}
	return out
}

// composite blends a colour through a mask at (x, y).
func composite(dst *image.RGBA, mask *image.Alpha, x, y int, c color.RGBA, alpha float64) {
	b := mask.Bounds()
	db := dst.Bounds()
	ca := float64(c.A) / 255 * alpha
	for my := b.Min.Y; my < b.Max.Y; my++ {
		py := y + my
		if py < db.Min.Y || py >= db.Max.Y {
			continue
		}
		for mx := b.Min.X; mx < b.Max.X; mx++ {
			px := x + mx
			if px < db.Min.X || px >= db.Max.X {
				continue
			}
			a := float64(mask.Pix[mask.PixOffset(mx, my)]) / 255 * ca
			if a <= 0 {
				continue
			}
			o := dst.PixOffset(px, py)
			dst.Pix[o] = uint8(float64(c.R)*a + float64(dst.Pix[o])*(1-a))
			dst.Pix[o+1] = uint8(float64(c.G)*a + float64(dst.Pix[o+1])*(1-a))
			dst.Pix[o+2] = uint8(float64(c.B)*a + float64(dst.Pix[o+2])*(1-a))
		}
	}
}

// fillRect blends a rectangle.
func fillRect(dst *image.RGBA, r image.Rectangle, c color.RGBA, alpha float64) {
	r = r.Intersect(dst.Bounds())
	a := float64(c.A) / 255 * alpha
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			o := dst.PixOffset(x, y)
			dst.Pix[o] = uint8(float64(c.R)*a + float64(dst.Pix[o])*(1-a))
			dst.Pix[o+1] = uint8(float64(c.G)*a + float64(dst.Pix[o+1])*(1-a))
			dst.Pix[o+2] = uint8(float64(c.B)*a + float64(dst.Pix[o+2])*(1-a))
		}
	}
}

// flash brightens the whole frame (kill flash, explosion).
func flash(dst *image.RGBA, c color.RGBA, amount float64) {
	if amount <= 0 {
		return
	}
	fillRect(dst, dst.Bounds(), c, math.Min(1, amount))
}

// vignette darkens the borders, for a cinematic look.
func vignette(dst *image.RGBA, strength float64) {
	b := dst.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	for y := 0; y < b.Dy(); y++ {
		ny := (float64(y)/h - 0.5) * 2
		for x := 0; x < b.Dx(); x++ {
			nx := (float64(x)/w - 0.5) * 2
			d := (nx*nx*0.6 + ny*ny*0.4)
			k := 1 - strength*math.Max(0, d-0.25)
			if k >= 1 {
				continue
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o] = uint8(float64(dst.Pix[o]) * k)
			dst.Pix[o+1] = uint8(float64(dst.Pix[o+1]) * k)
			dst.Pix[o+2] = uint8(float64(dst.Pix[o+2]) * k)
		}
	}
}

// grade applies a punchy colour grade: contrast and saturation.
func grade(dst *image.RGBA, contrast, saturation float64) {
	for i := 0; i < len(dst.Pix); i += 4 {
		r, g, b := float64(dst.Pix[i]), float64(dst.Pix[i+1]), float64(dst.Pix[i+2])
		l := 0.3*r + 0.59*g + 0.11*b
		r, g, b = l+(r-l)*saturation, l+(g-l)*saturation, l+(b-l)*saturation
		r, g, b = (r-128)*contrast+128, (g-128)*contrast+128, (b-128)*contrast+128
		dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2] = clamp8(r), clamp8(g), clamp8(b)
	}
}

func clamp8(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// heart is a 9x9 pixel-art heart (1 = fill, 2 = outline).
var heart = [9]string{
	".22.22...",
	"2112112..",
	"2111112..",
	"2111112..",
	".21112...",
	"..212....",
	"...2.....",
	".........",
	".........",
}

// drawHearts draws a health bar of 10 hearts (health 0..20) at (x, y) with a pixel size.
func drawHearts(dst *image.RGBA, x, y, px int, health float64, alpha float64) {
	for i := 0; i < 10; i++ {
		fillAmt := math.Max(0, math.Min(1, (health-float64(i*2))/2))
		for hy, row := range heart {
			for hx, c := range row {
				var col color.RGBA
				switch {
				case c == '2':
					col = color.RGBA{20, 0, 0, 255}
				case c == '1' && float64(hx) < 1+fillAmt*6:
					col = color.RGBA{230, 30, 40, 255}
					if hy == 1 && hx == 1 {
						col = color.RGBA{255, 200, 200, 255}
					}
				case c == '1':
					col = color.RGBA{60, 20, 20, 255}
				default:
					continue
				}
				r := image.Rect(x+i*8*px+hx*px, y+hy*px, x+i*8*px+(hx+1)*px, y+(hy+1)*px)
				fillRect(dst, r, col, alpha)
			}
		}
	}
}

// easeOutBack gives a pop-in scale with overshoot for t in [0,1].
func easeOutBack(t float64) float64 {
	if t >= 1 {
		return 1
	}
	if t <= 0 {
		return 0
	}
	const c1, c3 = 1.70158 * 1.4, 1.70158*1.4 + 1
	return 1 + c3*math.Pow(t-1, 3) + c1*math.Pow(t-1, 2)
}

// Pixel-art icons drawn next to text (the fonts have no emoji).
var (
	swordIcon = []string{
		"..........ww",
		".........wsw",
		"........wsw.",
		".......wsw..",
		"......wsw...",
		"..y..wsw....",
		"..yywsw.....",
		"...yyw......",
		"..bbyy......",
		".bb..y......",
		"bb..........",
		"b...........",
	}
	skullIcon = []string{
		"..wwwwww..",
		".wwwwwwww.",
		"wwwwwwwwww",
		"ww..ww..ww",
		"ww..ww..ww",
		"wwwwwwwwww",
		".wwww.www.",
		"..wwwwww..",
		"..w.ww.w..",
	}
	iconColours = map[rune]color.RGBA{
		'w': {245, 245, 245, 255}, 's': {170, 230, 240, 255}, 'y': {230, 180, 40, 255}, 'b': {110, 70, 30, 255},
	}
)

// drawIcon draws an icon with its top left corner at (x, y), one icon pixel = px screen pixels,
// with a black outline.
func drawIcon(dst *image.RGBA, icon []string, x, y, px int, alpha float64) {
	for pass := 0; pass < 2; pass++ {
		for iy, row := range icon {
			for ix, c := range row {
				if c == '.' {
					continue
				}
				r := image.Rect(x+ix*px, y+iy*px, x+(ix+1)*px, y+(iy+1)*px)
				if pass == 0 {
					fillRect(dst, r.Inset(-px/2-1), color.RGBA{0, 0, 0, 255}, alpha)
				} else {
					fillRect(dst, r, iconColours[c], alpha)
				}
			}
		}
	}
}
