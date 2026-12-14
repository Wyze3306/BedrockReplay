package render

import (
	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

// The region used to mesh one 16³ section: the section plus a margin so that light can flow in
// from neighbouring sections.
const (
	margin = 8
	rsize  = 16 + 2*margin
)

type region struct {
	ox, oy, oz int // world coordinates of region cell (0,0,0)
	ids        [rsize * rsize * rsize]uint32
	water      [rsize * rsize * rsize]bool // waterlogged (second layer)
	sky, blk   [rsize * rsize * rsize]uint8
	infos      [rsize * rsize * rsize]*blockInfo
}

func ri(x, y, z int) int { return (y*rsize+z)*rsize + x }

// sectionMesh is the cached geometry of a section.
type sectionMesh struct {
	version uint64
	quads   []Quad
	min     mgl32.Vec3
	max     mgl32.Vec3
	// animated holds indices of quads with animated textures, and their base textures.
	animated []animQuad
}

type animQuad struct {
	idx  int
	base *assets.Texture
	tint uint32
	ov   bool
}

// mesher builds section meshes from the replayed world.
type mesher struct {
	r      *Renderer
	s      *world.State
	models *blockModels
	tick   float64
}

func (m *mesher) fill(rg *region, sx, sy, sz int) {
	rg.ox, rg.oy, rg.oz = sx*16-margin, sy*16-margin, sz*16-margin
	air := m.s.Palette.Air
	// Fill blocks, column by column, using the section objects directly for speed.
	for z := 0; z < rsize; z++ {
		for x := 0; x < rsize; x++ {
			wx, wz := rg.ox+x, rg.oz+z
			col := m.s.Column(int32(wx>>4), int32(wz>>4))
			for y := 0; y < rsize; y++ {
				wy := rg.oy + y
				id := air
				wl := false
				if col != nil && wy >= m.s.Dim.MinY && wy <= m.s.Dim.MaxY {
					si := (wy - m.s.Dim.MinY) >> 4
					if sub := col.Layers[0][si]; sub != nil {
						id = sub.At(wx&15, wy&15, wz&15)
					}
					if sub := col.Layers[1][si]; sub != nil {
						if l2 := sub.At(wx&15, wy&15, wz&15); l2 != air {
							wl = m.models.get(l2).liquid == 1
						}
					}
				}
				i := ri(x, y, z)
				rg.ids[i] = id
				rg.water[i] = wl
				rg.infos[i] = m.models.get(id)
			}
		}
	}
	m.light(rg)
}

// light computes sky and block light in the region with a flood fill.
func (m *mesher) light(rg *region) {
	var queue []int32
	// Sky light: open sky above the column's highest light-blocking block.
	for z := 0; z < rsize; z++ {
		for x := 0; x < rsize; x++ {
			h := m.r.height(m.s, rg.ox+x, rg.oz+z)
			for y := rsize - 1; y >= 0; y-- {
				wy := rg.oy + y
				i := ri(x, y, z)
				if wy > h {
					rg.sky[i] = 15
					queue = append(queue, int32(i))
				} else {
					rg.sky[i] = 0
				}
			}
		}
	}
	m.flood(rg, rg.sky[:], queue, true)
	queue = queue[:0]
	for i := range rg.blk {
		rg.blk[i] = 0
		if e := rg.infos[i].emission; e > 0 {
			rg.blk[i] = e
			queue = append(queue, int32(i))
		}
	}
	m.flood(rg, rg.blk[:], queue, false)
}

func (m *mesher) flood(rg *region, l []uint8, queue []int32, sky bool) {
	for len(queue) > 0 {
		i := int(queue[0])
		queue = queue[1:]
		v := l[i]
		if v <= 1 {
			continue
		}
		x, z, y := i%rsize, (i/rsize)%rsize, i/(rsize*rsize)
		try := func(nx, ny, nz int) {
			if nx < 0 || ny < 0 || nz < 0 || nx >= rsize || ny >= rsize || nz >= rsize {
				return
			}
			n := ri(nx, ny, nz)
			bi := rg.infos[n]
			if bi.opaque {
				return
			}
			dec := uint8(1)
			if bi.liquid == 1 || rg.water[n] || bi.mode == ModeCutout && bi.kind == kindCube {
				dec = 2
			}
			if v > dec && l[n] < v-dec {
				l[n] = v - dec
				queue = append(queue, int32(n))
			}
		}
		try(x+1, y, z)
		try(x-1, y, z)
		try(x, y, z+1)
		try(x, y, z-1)
		try(x, y+1, z)
		try(x, y-1, z)
	}
}

// face directions: Down, Up, North, South, West, East.
var faceDirs = [6][3]int{{0, -1, 0}, {0, 1, 0}, {0, 0, -1}, {0, 0, 1}, {-1, 0, 0}, {1, 0, 0}}

// faceShade is the directional shading of each face, as in the game.
var faceShade = [6]float32{0.5, 1.0, 0.8, 0.8, 0.6, 0.6}

// faceCorners gives, for each face, the 4 corners in unit-cube coordinates, in quad order, with UVs.
var faceCorners = [6][4][5]float32{
	// x, y, z, u, v
	{{0, 0, 1, 0, 1}, {1, 0, 1, 1, 1}, {1, 0, 0, 1, 0}, {0, 0, 0, 0, 0}}, // down
	{{0, 1, 0, 0, 0}, {1, 1, 0, 1, 0}, {1, 1, 1, 1, 1}, {0, 1, 1, 0, 1}}, // up
	{{1, 1, 0, 0, 0}, {0, 1, 0, 1, 0}, {0, 0, 0, 1, 1}, {1, 0, 0, 0, 1}}, // north
	{{0, 1, 1, 0, 0}, {1, 1, 1, 1, 0}, {1, 0, 1, 1, 1}, {0, 0, 1, 0, 1}}, // south
	{{0, 1, 0, 0, 0}, {0, 1, 1, 1, 0}, {0, 0, 1, 1, 1}, {0, 0, 0, 0, 1}}, // west
	{{1, 1, 1, 0, 0}, {1, 1, 0, 1, 0}, {1, 0, 0, 1, 1}, {1, 0, 1, 0, 1}}, // east
}

// build meshes a section.
func (m *mesher) build(rg *region, sx, sy, sz int) *sectionMesh {
	m.fill(rg, sx, sy, sz)
	sm := &sectionMesh{
		min: mgl32.Vec3{float32(sx * 16), float32(sy * 16), float32(sz * 16)},
		max: mgl32.Vec3{float32(sx*16 + 16), float32(sy*16 + 16), float32(sz*16 + 16)},
	}
	for y := margin; y < margin+16; y++ {
		for z := margin; z < margin+16; z++ {
			for x := margin; x < margin+16; x++ {
				i := ri(x, y, z)
				bi := rg.infos[i]
				wx, wy, wz := rg.ox+x, rg.oy+y, rg.oz+z
				switch bi.kind {
				case kindCube:
					m.cube(sm, rg, bi, x, y, z, wx, wy, wz)
				case kindCross:
					m.cross(sm, rg, bi, x, y, z, wx, wy, wz)
				case kindBoxes:
					for _, b := range bi.boxes {
						m.box(sm, rg, bi, b, x, y, z, wx, wy, wz)
					}
				case kindFence, kindWall, kindPane:
					for _, b := range m.connectBoxes(rg, bi, x, y, z) {
						m.box(sm, rg, bi, b, x, y, z, wx, wy, wz)
					}
				case kindLiquid:
					m.liquid(sm, rg, bi, x, y, z, wx, wy, wz)
				}
				if rg.water[i] && bi.liquid == 0 {
					m.liquid(sm, rg, m.models.get(m.waterID()), x, y, z, wx, wy, wz)
				}
			}
		}
	}
	return sm
}

func (m *mesher) waterID() uint32 {
	if id, ok := m.s.Palette.Find("minecraft:water", map[string]any{"liquid_depth": int32(0)}); ok {
		return id
	}
	return m.s.Palette.Air
}

// lightAt returns the light (0..1 brightness, warm block light share) of a cell.
func (m *mesher) lightAt(rg *region, i int) (sky, blk float32) {
	return float32(rg.sky[i]) / 15, float32(rg.blk[i]) / 15
}

func vert(p mgl32.Vec3, u, v, sky, blk, shade float32) Vert {
	return Vert{P: p, U: u, V: v, C: [3]float32{shade, shade, shade}, Sky: sky, Blk: blk}
}

func (m *mesher) tinted(ft faceTex, wx, wz int) (*assets.Texture, uint32) {
	var tint uint32
	switch ft.tint {
	case tintGrass:
		tint = m.r.biomeColour(m.s, wx, wz, tintGrass)
	case tintFoliage:
		tint = m.r.biomeColour(m.s, wx, wz, tintFoliage)
	case tintWater:
		tint = m.r.biomeColour(m.s, wx, wz, tintWater)
	case tintFixed:
		tint = ft.fixed
	}
	if tint == 0 && !ft.overlay {
		return ft.tex, 0
	}
	return m.r.tintCache.get(ft.tex, tint, ft.overlay), tint
}

func (m *mesher) addQuad(sm *sectionMesh, q Quad, ft faceTex, tint uint32) {
	if ft.tex.Frames > 1 {
		sm.animated = append(sm.animated, animQuad{idx: len(sm.quads), base: ft.tex, tint: tint, ov: ft.overlay})
		q.Tex = m.r.tintCache.get(ft.tex.Frame(m.tick), tint, ft.overlay)
	}
	sm.quads = append(sm.quads, q)
}

func (m *mesher) cube(sm *sectionMesh, rg *region, bi *blockInfo, x, y, z, wx, wy, wz int) {
	for f := 0; f < 6; f++ {
		d := faceDirs[f]
		ni := ri(x+d[0], y+d[1], z+d[2])
		nb := rg.infos[ni]
		if nb.opaque || (bi.cullSame && rg.ids[ni] == rg.ids[ri(x, y, z)]) {
			continue
		}
		ft := bi.faces[f]
		tex, tint := m.tinted(ft, wx, wz)
		q := Quad{Tex: tex, Mode: bi.mode}
		for c := 0; c < 4; c++ {
			corner := faceCorners[f][c]
			// Smooth light + ambient occlusion from the cells around this corner.
			s1, s2 := cornerAxes(f, corner)
			fx, fy, fz := x+d[0], y+d[1], z+d[2]
			a := ri(fx+s1[0], fy+s1[1], fz+s1[2])
			b := ri(fx+s2[0], fy+s2[1], fz+s2[2])
			cc := ri(fx+s1[0]+s2[0], fy+s1[1]+s2[1], fz+s1[2]+s2[2])
			oa, ob, oc := rg.infos[a].opaque, rg.infos[b].opaque, rg.infos[cc].opaque
			occl := 0
			if oa && ob {
				occl = 3
			} else {
				occl = b2i(oa) + b2i(ob) + b2i(oc)
			}
			sky, blk, n := float32(0), float32(0), float32(0)
			for _, j := range [4]int{ni, a, b, cc} {
				if j != ni && rg.infos[j].opaque {
					continue
				}
				s, bl := m.lightAt(rg, j)
				sky += s
				blk += bl
				n++
			}
			if n > 0 {
				sky, blk = sky/n, blk/n
			}
			q.V[c] = vert(mgl32.Vec3{float32(wx) + corner[0], float32(wy) + corner[1], float32(wz) + corner[2]},
				corner[3], corner[4], sky, blk, faceShade[f]*aoLevels[occl])
		}
		// Flip the diagonal to avoid anisotropy artefacts in AO.
		if q.V[0].C[0]*(q.V[0].Sky+0.2)+q.V[2].C[0]*(q.V[2].Sky+0.2) < q.V[1].C[0]*(q.V[1].Sky+0.2)+q.V[3].C[0]*(q.V[3].Sky+0.2) {
			q.V = [4]Vert{q.V[1], q.V[2], q.V[3], q.V[0]}
		}
		m.addQuad(sm, q, ft, tint)
	}
}

var aoLevels = [4]float32{1, 0.8, 0.65, 0.5}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// cornerAxes returns the two in-plane unit offsets pointing from the face centre toward a corner.
func cornerAxes(f int, c [5]float32) ([3]int, [3]int) {
	sign := func(v float32) int {
		if v > 0.5 {
			return 1
		}
		return -1
	}
	switch f {
	case 0, 1:
		return [3]int{sign(c[0]), 0, 0}, [3]int{0, 0, sign(c[2])}
	case 2, 3:
		return [3]int{sign(c[0]), 0, 0}, [3]int{0, sign(c[1]), 0}
	}
	return [3]int{0, 0, sign(c[2])}, [3]int{0, sign(c[1]), 0}
}

// cellLight returns the light for non-cube shapes, using the brightest neighbouring cell.
func (m *mesher) cellLight(rg *region, x, y, z int) (float32, float32) {
	sky, blk := m.lightAt(rg, ri(x, y, z))
	for _, d := range faceDirs {
		n := ri(x+d[0], y+d[1], z+d[2])
		if rg.infos[n].opaque {
			continue
		}
		s, b := m.lightAt(rg, n)
		sky, blk = max(sky, s), max(blk, b)
	}
	return sky, blk
}

func (m *mesher) box(sm *sectionMesh, rg *region, bi *blockInfo, b box, x, y, z, wx, wy, wz int) {
	for f := 0; f < 6; f++ {
		d := faceDirs[f]
		// Faces flush with the block boundary are hidden by opaque neighbours.
		flush := (f == 0 && b.min[1] == 0) || (f == 1 && b.max[1] == 1) || (f == 2 && b.min[2] == 0) ||
			(f == 3 && b.max[2] == 1) || (f == 4 && b.min[0] == 0) || (f == 5 && b.max[0] == 1)
		if flush && rg.infos[ri(x+d[0], y+d[1], z+d[2])].opaque {
			continue
		}
		ft := bi.faces[f]
		tex, tint := m.tinted(ft, wx, wz)
		sky, blk := m.cellLight(rg, x, y, z)
		q := Quad{Tex: tex, Mode: bi.mode}
		for c := 0; c < 4; c++ {
			k := faceCorners[f][c]
			px := lerp(b.min[0], b.max[0], k[0])
			py := lerp(b.min[1], b.max[1], k[1])
			pz := lerp(b.min[2], b.max[2], k[2])
			u, v := boxUV(f, px, py, pz)
			q.V[c] = vert(mgl32.Vec3{float32(wx) + px, float32(wy) + py, float32(wz) + pz}, u, v, sky, blk, faceShade[f])
		}
		m.addQuad(sm, q, ft, tint)
	}
}

func lerp(a, b, t float32) float32 { return a + (b-a)*t }

// boxUV projects block-local coordinates on a face, like the game does for partial blocks.
func boxUV(f int, x, y, z float32) (float32, float32) {
	switch f {
	case 0:
		return x, 1 - z
	case 1:
		return x, z
	case 2:
		return 1 - x, 1 - y
	case 3:
		return x, 1 - y
	case 4:
		return z, 1 - y
	}
	return 1 - z, 1 - y
}

func (m *mesher) cross(sm *sectionMesh, rg *region, bi *blockInfo, x, y, z, wx, wy, wz int) {
	ft := bi.faces[2]
	tex, tint := m.tinted(ft, wx, wz)
	sky, blk := m.cellLight(rg, x, y, z)
	// Small deterministic offset, like the game, so fields of grass do not look like a grid.
	h := uint32(wx*3129871) ^ uint32(wz*116129781)
	ox := (float32(h&15)/15 - 0.5) * 0.2
	oz := (float32((h>>4)&15)/15 - 0.5) * 0.2
	const a, b = 0.5 - 0.45, 0.5 + 0.45
	for _, diag := range [2][2][2]float32{{{a, a}, {b, b}}, {{a, b}, {b, a}}} {
		p0, p1 := diag[0], diag[1]
		q := Quad{Tex: tex, Mode: ModeCutout}
		q.V[0] = Vert{P: mgl32.Vec3{float32(wx) + p0[0] + ox, float32(wy) + 1, float32(wz) + p0[1] + oz}, U: 0, V: 0, C: [3]float32{0.9, 0.9, 0.9}, Sky: sky, Blk: blk}
		q.V[1] = Vert{P: mgl32.Vec3{float32(wx) + p1[0] + ox, float32(wy) + 1, float32(wz) + p1[1] + oz}, U: 1, V: 0, C: [3]float32{0.9, 0.9, 0.9}, Sky: sky, Blk: blk}
		q.V[2] = Vert{P: mgl32.Vec3{float32(wx) + p1[0] + ox, float32(wy), float32(wz) + p1[1] + oz}, U: 1, V: 1, C: [3]float32{0.9, 0.9, 0.9}, Sky: sky, Blk: blk}
		q.V[3] = Vert{P: mgl32.Vec3{float32(wx) + p0[0] + ox, float32(wy), float32(wz) + p0[1] + oz}, U: 0, V: 1, C: [3]float32{0.9, 0.9, 0.9}, Sky: sky, Blk: blk}
		m.addQuad(sm, q, ft, tint)
	}
}

func (m *mesher) liquid(sm *sectionMesh, rg *region, bi *blockInfo, x, y, z, wx, wy, wz int) {
	isSame := func(j int) bool {
		nb := rg.infos[j]
		return nb.liquid == bi.liquid || (bi.liquid == 1 && rg.water[j])
	}
	h := bi.height
	if isSame(ri(x, y+1, z)) {
		h = 1
	}
	for f := 0; f < 6; f++ {
		d := faceDirs[f]
		n := ri(x+d[0], y+d[1], z+d[2])
		if isSame(n) || (rg.infos[n].opaque && f != 1) {
			continue
		}
		if f == 1 && h >= 1 && rg.infos[n].opaque {
			continue
		}
		ft := bi.faces[f]
		tex, tint := m.tinted(ft, wx, wz)
		sky, blk := m.cellLight(rg, x, y, z)
		q := Quad{Tex: tex, Mode: bi.mode, Alpha: 0.8}
		if bi.liquid == 2 {
			q.Mode = ModeOpaque
			q.NoFog = false
		}
		for c := 0; c < 4; c++ {
			k := faceCorners[f][c]
			py := k[1] * h
			u, v := boxUV(f, k[0], py, k[2])
			q.V[c] = vert(mgl32.Vec3{float32(wx) + k[0], float32(wy) + py, float32(wz) + k[2]}, u, v, sky, blk, faceShade[f])
		}
		m.addQuad(sm, q, ft, tint)
	}
}

// connectBoxes builds fences, walls and panes, connecting to solid neighbours.
func (m *mesher) connectBoxes(rg *region, bi *blockInfo, x, y, z int) []box {
	conn := func(dx, dz int) bool {
		nb := rg.infos[ri(x+dx, y, z+dz)]
		if nb.kind == bi.kind {
			return true
		}
		return nb.opaque || (nb.solidish && bi.kind != kindPane && nb.kind != kindFence && nb.kind != kindWall)
	}
	var post box
	var armLo, armHi float32
	var armW float32
	switch bi.kind {
	case kindFence:
		post = box{[3]float32{6.0 / 16, 0, 6.0 / 16}, [3]float32{10.0 / 16, 1, 10.0 / 16}}
		armW = 1.0 / 16
	case kindWall:
		post = box{[3]float32{4.0 / 16, 0, 4.0 / 16}, [3]float32{12.0 / 16, 1, 12.0 / 16}}
		armLo, armHi, armW = 0, 14.0/16, 3.0/16
	default:
		post = box{[3]float32{7.0 / 16, 0, 7.0 / 16}, [3]float32{9.0 / 16, 1, 9.0 / 16}}
		armLo, armHi, armW = 0, 1, 1.0/16
	}
	out := []box{post}
	arms := func(lo, hi float32) {
		c0, c1 := 0.5-armW, 0.5+armW
		if conn(0, -1) {
			out = append(out, box{[3]float32{c0, lo, 0}, [3]float32{c1, hi, 0.5}})
		}
		if conn(0, 1) {
			out = append(out, box{[3]float32{c0, lo, 0.5}, [3]float32{c1, hi, 1}})
		}
		if conn(-1, 0) {
			out = append(out, box{[3]float32{0, lo, c0}, [3]float32{0.5, hi, c1}})
		}
		if conn(1, 0) {
			out = append(out, box{[3]float32{0.5, lo, c0}, [3]float32{1, hi, c1}})
		}
	}
	if bi.kind == kindFence {
		arms(6.0/16, 9.0/16)
		arms(12.0/16, 15.0/16)
	} else {
		arms(armLo, armHi)
	}
	return out
}
