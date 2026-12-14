// Package render is a CPU (software) renderer for replayed Minecraft Bedrock worlds. It needs no GPU:
// everything is rasterised with goroutines, one screen tile per worker.
package render

import (
	"math"
	"runtime"
	"sort"
	"sync"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
)

// Blend modes.
const (
	ModeOpaque uint8 = iota
	ModeCutout       // alpha-tested (leaves, flowers, glass)
	ModeBlend        // alpha-blended (water, stained glass), drawn after opaque, back to front
	ModeAdd          // additive (sun, glow)
)

// Vert is a vertex in world space.
type Vert struct {
	P    mgl32.Vec3
	U, V float32
	C    [3]float32 // colour multiplier (shading, ambient occlusion, tint), 1 = unchanged
	// Sky and Blk are the sky and block light levels (0..1); the final colour depends on the time
	// of day, so it is computed when projecting.
	Sky, Blk float32
	// Lit marks vertices that ignore lighting (sky, sun, UI).
	Lit bool
}

// Quad is four vertices in order (two triangles 0-1-2, 0-2-3), with a texture.
type Quad struct {
	V     [4]Vert
	Tex   *assets.Texture
	Mode  uint8
	Alpha float32 // extra opacity multiplier for ModeBlend (0 means 1)
	NoFog bool
}

// screen-space vertex after projection.
type sVert struct {
	x, y    float32 // pixels
	iw      float32 // 1/w
	uw, vw  float32 // u/w, v/w
	r, g, b float32 // colour/w
	fw      float32 // fog/w
}

type sTri struct {
	v                      [3]sVert
	tex                    *mip
	mode                   uint8
	alpha                  float32
	depth                  float32 // for sorting translucent triangles
	minX, minY, maxX, maxY int
}

// Frame is a render target.
type Frame struct {
	W, H      int
	Color     []uint32 // RGBA packed like image.RGBA
	Depth     []float32
	Fog       [3]float32
	tris      []sTri
	blend     []sTri
	tiles     [][]int32
	tileBlend [][]int32
	tw, th    int
}

const tileSize = 64

// NewFrame allocates a frame.
func NewFrame(w, h int) *Frame {
	f := &Frame{W: w, H: h, Color: make([]uint32, w*h), Depth: make([]float32, w*h)}
	f.tw, f.th = (w+tileSize-1)/tileSize, (h+tileSize-1)/tileSize
	f.tiles = make([][]int32, f.tw*f.th)
	f.tileBlend = make([][]int32, f.tw*f.th)
	return f
}

// Clear fills the frame with a background drawn by bg (per row colour) and resets depth.
func (f *Frame) Clear(bg func(y int) uint32) {
	for y := 0; y < f.H; y++ {
		c := bg(y)
		row := f.Color[y*f.W : (y+1)*f.W]
		for x := range row {
			row[x] = c
		}
	}
	for i := range f.Depth {
		f.Depth[i] = 0
	}
	f.tris = f.tris[:0]
	f.blend = f.blend[:0]
}

// Pipeline transforms quads to screen space.
type Pipeline struct {
	VP       mgl32.Mat4
	Eye      mgl32.Vec3
	FogStart float32
	FogEnd   float32
	W, H     int
	mips     *mipCache
	Light    func(sky, blk float32) [3]float32
}

// fog factor for a world-space point (0 = no fog, 1 = full fog).
func (p *Pipeline) fog(pt mgl32.Vec3) float32 {
	d := pt.Sub(p.Eye)
	dist := float32(math.Sqrt(float64(d[0]*d[0] + d[2]*d[2] + d[1]*d[1]*0.3)))
	if dist <= p.FogStart {
		return 0
	}
	if dist >= p.FogEnd {
		return 1
	}
	t := (dist - p.FogStart) / (p.FogEnd - p.FogStart)
	return t * t
}

type clipVert struct {
	c    mgl32.Vec4
	u, v float32
	col  [3]float32
	fog  float32
}

// Project projects quads and appends triangles to out (opaque/cutout) and blend.
func (p *Pipeline) Project(quads []Quad, noFogAll bool, out, blend []sTri) ([]sTri, []sTri) {
	var poly [8]clipVert
	var tmp [8]clipVert
	for qi := range quads {
		q := &quads[qi]
		if q.Tex == nil {
			continue
		}
		var cv [4]clipVert
		allOut := [6]bool{true, true, true, true, true, true}
		for i := 0; i < 4; i++ {
			v := &q.V[i]
			c := p.VP.Mul4x1(mgl32.Vec4{v.P[0], v.P[1], v.P[2], 1})
			col := v.C
			if !v.Lit && p.Light != nil {
				l := p.Light(v.Sky, v.Blk)
				col = [3]float32{col[0] * l[0], col[1] * l[1], col[2] * l[2]}
			}
			cv[i] = clipVert{c: c, u: v.U, v: v.V, col: col}
			if !noFogAll && !q.NoFog {
				cv[i].fog = p.fog(v.P)
			}
			// Trivial frustum rejection.
			allOut[0] = allOut[0] && c[0] < -c[3]
			allOut[1] = allOut[1] && c[0] > c[3]
			allOut[2] = allOut[2] && c[1] < -c[3]
			allOut[3] = allOut[3] && c[1] > c[3]
			allOut[4] = allOut[4] && c[3] < 0.05
			allOut[5] = allOut[5] && cv[i].fog >= 1
		}
		if allOut[0] || allOut[1] || allOut[2] || allOut[3] || allOut[4] || allOut[5] {
			continue
		}
		// Back-face culling is not done: many Bedrock models rely on double-sided faces.
		n := 4
		copy(poly[:], cv[:])
		// Clip against the near plane (w > near).
		const near = 0.05
		needClip := false
		for i := 0; i < 4; i++ {
			if poly[i].c[3] < near {
				needClip = true
			}
		}
		if needClip {
			m := 0
			for i := 0; i < n; i++ {
				a, b := poly[i], poly[(i+1)%n]
				ain, bin := a.c[3] >= near, b.c[3] >= near
				if ain {
					tmp[m] = a
					m++
				}
				if ain != bin {
					t := (near - a.c[3]) / (b.c[3] - a.c[3])
					tmp[m] = lerpClip(a, b, t)
					m++
				}
			}
			n = m
			copy(poly[:], tmp[:m])
			if n < 3 {
				continue
			}
		}
		var sv [8]sVert
		for i := 0; i < n; i++ {
			c := poly[i]
			iw := 1 / c.c[3]
			sv[i] = sVert{
				x:  (c.c[0]*iw*0.5 + 0.5) * float32(p.W),
				y:  (1 - (c.c[1]*iw*0.5 + 0.5)) * float32(p.H),
				iw: iw, uw: c.u * iw, vw: c.v * iw,
				r: c.col[0] * iw, g: c.col[1] * iw, b: c.col[2] * iw,
				fw: c.fog * iw,
			}
		}
		mode := q.Mode
		if mode == ModeOpaque && q.Tex.Cutout {
			mode = ModeCutout
		}
		alpha := q.Alpha
		if alpha == 0 {
			alpha = 1
		}
		var tex *mip
		for i := 1; i+1 < n; i++ {
			t := sTri{v: [3]sVert{sv[0], sv[i], sv[i+1]}, mode: mode, alpha: alpha}
			if !t.bounds(p.W, p.H) {
				continue
			}
			if tex == nil {
				tex = p.mips.get(q.Tex)
			}
			t.tex = tex
			if mode == ModeBlend || mode == ModeAdd {
				t.depth = (t.v[0].iw + t.v[1].iw + t.v[2].iw) / 3
				blend = append(blend, t)
			} else {
				out = append(out, t)
			}
		}
	}
	return out, blend
}

func lerpClip(a, b clipVert, t float32) clipVert {
	return clipVert{
		c:   a.c.Add(b.c.Sub(a.c).Mul(t)),
		u:   a.u + (b.u-a.u)*t,
		v:   a.v + (b.v-a.v)*t,
		col: [3]float32{a.col[0] + (b.col[0]-a.col[0])*t, a.col[1] + (b.col[1]-a.col[1])*t, a.col[2] + (b.col[2]-a.col[2])*t},
		fog: a.fog + (b.fog-a.fog)*t,
	}
}

func (t *sTri) bounds(w, h int) bool {
	minx := min(t.v[0].x, t.v[1].x, t.v[2].x)
	maxx := max(t.v[0].x, t.v[1].x, t.v[2].x)
	miny := min(t.v[0].y, t.v[1].y, t.v[2].y)
	maxy := max(t.v[0].y, t.v[1].y, t.v[2].y)
	if maxx < 0 || maxy < 0 || minx >= float32(w) || miny >= float32(h) {
		return false
	}
	area := (t.v[1].x-t.v[0].x)*(t.v[2].y-t.v[0].y) - (t.v[2].x-t.v[0].x)*(t.v[1].y-t.v[0].y)
	if area == 0 || math.IsNaN(float64(area)) {
		return false
	}
	t.minX = max(int(minx), 0)
	t.minY = max(int(miny), 0)
	t.maxX = min(int(maxx)+1, w-1)
	t.maxY = min(int(maxy)+1, h-1)
	return true
}

// Draw rasterises all projected triangles into the frame, in parallel per tile.
func (f *Frame) Draw(opaque, blend []sTri, fog [3]float32) {
	f.tris, f.blend, f.Fog = opaque, blend, fog
	// Translucent triangles are drawn back to front.
	sort.SliceStable(f.blend, func(i, j int) bool { return f.blend[i].depth < f.blend[j].depth })
	for i := range f.tiles {
		f.tiles[i] = f.tiles[i][:0]
		f.tileBlend[i] = f.tileBlend[i][:0]
	}
	bin := func(list []sTri, tiles [][]int32) {
		for i := range list {
			t := &list[i]
			for ty := t.minY / tileSize; ty <= t.maxY/tileSize && ty < f.th; ty++ {
				for tx := t.minX / tileSize; tx <= t.maxX/tileSize && tx < f.tw; tx++ {
					tiles[ty*f.tw+tx] = append(tiles[ty*f.tw+tx], int32(i))
				}
			}
		}
	}
	bin(f.tris, f.tiles)
	bin(f.blend, f.tileBlend)

	jobs := make(chan int, len(f.tiles))
	for i := range f.tiles {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for w := 0; w < runtime.GOMAXPROCS(0); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ti := range jobs {
				x0, y0 := (ti%f.tw)*tileSize, (ti/f.tw)*tileSize
				x1, y1 := min(x0+tileSize, f.W)-1, min(y0+tileSize, f.H)-1
				for _, idx := range f.tiles[ti] {
					f.raster(&f.tris[idx], x0, y0, x1, y1)
				}
				for _, idx := range f.tileBlend[ti] {
					f.raster(&f.blend[idx], x0, y0, x1, y1)
				}
			}
		}()
	}
	wg.Wait()
}

func (f *Frame) raster(t *sTri, tx0, ty0, tx1, ty1 int) {
	x0, y0 := max(t.minX, tx0), max(t.minY, ty0)
	x1, y1 := min(t.maxX, tx1), min(t.maxY, ty1)
	if x0 > x1 || y0 > y1 {
		return
	}
	a, b, c := &t.v[0], &t.v[1], &t.v[2]
	area := (b.x-a.x)*(c.y-a.y) - (c.x-a.x)*(b.y-a.y)
	if area < 0 {
		b, c = c, b
		area = -area
	}
	inv := 1 / area
	// Edge functions E(p) = (x1-x0)(py-y0) - (y1-y0)(px-x0), evaluated at pixel centres.
	e0dx, e0dy := -(c.y - b.y), c.x-b.x // edge b→c, weight of a
	e1dx, e1dy := -(a.y - c.y), a.x-c.x // edge c→a, weight of b
	e2dx, e2dy := -(b.y - a.y), b.x-a.x // edge a→b, weight of c
	px, py := float32(x0)+0.5, float32(y0)+0.5
	row0 := (c.x-b.x)*(py-b.y) - (c.y-b.y)*(px-b.x)
	row1 := (a.x-c.x)*(py-c.y) - (a.y-c.y)*(px-c.x)
	row2 := (b.x-a.x)*(py-a.y) - (b.y-a.y)*(px-a.x)

	// Mip level from texel density (constant per triangle).
	tex := t.tex.level(t, area)
	tw, th := tex.W, tex.H
	fw, fh := float32(tw), float32(th)
	fogR, fogG, fogB := f.Fog[0], f.Fog[1], f.Fog[2]
	mode := t.mode
	alpha := t.alpha

	for y := y0; y <= y1; y++ {
		w0, w1, w2 := row0, row1, row2
		base := y * f.W
		for x := x0; x <= x1; x++ {
			if w0 >= 0 && w1 >= 0 && w2 >= 0 {
				l0, l1, l2 := w0*inv, w1*inv, w2*inv
				iw := l0*a.iw + l1*b.iw + l2*c.iw
				idx := base + x
				if iw > f.Depth[idx] {
					wz := 1 / iw
					u := (l0*a.uw + l1*b.uw + l2*c.uw) * wz
					v := (l0*a.vw + l1*b.vw + l2*c.vw) * wz
					tu := int(floor32(u * fw))
					tv := int(floor32(v * fh))
					tu %= tw
					if tu < 0 {
						tu += tw
					}
					tv %= th
					if tv < 0 {
						tv += th
					}
					texel := tex.Pix[tv*tw+tu]
					ta := texel >> 24
					if ta < 8 || (mode == ModeCutout && ta < 128) {
						goto next
					}
					{
						cr := (l0*a.r + l1*b.r + l2*c.r) * wz
						cg := (l0*a.g + l1*b.g + l2*c.g) * wz
						cb := (l0*a.b + l1*b.b + l2*c.b) * wz
						fg := (l0*a.fw + l1*b.fw + l2*c.fw) * wz
						r := float32(texel&0xff) * cr
						g := float32((texel>>8)&0xff) * cg
						bl := float32((texel>>16)&0xff) * cb
						if fg > 0 {
							r += (fogR - r) * fg
							g += (fogG - g) * fg
							bl += (fogB - bl) * fg
						}
						switch mode {
						case ModeBlend:
							al := float32(ta) / 255 * alpha
							dst := f.Color[idx]
							r = r*al + float32(dst&0xff)*(1-al)
							g = g*al + float32((dst>>8)&0xff)*(1-al)
							bl = bl*al + float32((dst>>16)&0xff)*(1-al)
						case ModeAdd:
							al := float32(ta) / 255 * alpha
							dst := f.Color[idx]
							r = r*al + float32(dst&0xff)
							g = g*al + float32((dst>>8)&0xff)
							bl = bl*al + float32((dst>>16)&0xff)
						default:
							f.Depth[idx] = iw
						}
						f.Color[idx] = pack(r, g, bl)
					}
				}
			}
		next:
			w0 += e0dx
			w1 += e1dx
			w2 += e2dx
		}
		row0 += e0dy
		row1 += e1dy
		row2 += e2dy
	}
}

func floor32(v float32) float32 {
	if v >= 0 {
		return float32(int(v))
	}
	i := float32(int(v))
	if i == v {
		return i
	}
	return i - 1
}

func pack(r, g, b float32) uint32 {
	return clamp8(r) | clamp8(g)<<8 | clamp8(b)<<16 | 0xff000000
}

func clamp8(v float32) uint32 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint32(v)
}
