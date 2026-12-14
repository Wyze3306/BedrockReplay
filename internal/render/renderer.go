package render

import (
	"image"
	"math"
	"runtime"
	"sync"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
	"github.com/Wyze3306/BedrockReplay/internal/blocks"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

// Camera is a viewpoint. Yaw and pitch follow the game's conventions: yaw 0 looks toward +Z
// (south), 90 toward -X (west); positive pitch looks down.
type Camera struct {
	Pos   mgl32.Vec3
	Yaw   float32
	Pitch float32
	FOV   float32 // vertical, degrees
	Roll  float32
}

// Dir returns the view direction.
func (c Camera) Dir() mgl32.Vec3 {
	y, p := float64(mgl32.DegToRad(c.Yaw)), float64(mgl32.DegToRad(c.Pitch))
	return mgl32.Vec3{float32(-math.Sin(y) * math.Cos(p)), float32(-math.Sin(p)), float32(math.Cos(y) * math.Cos(p))}
}

// Options configure the renderer.
type Options struct {
	Width, Height int
	SSAA          int // supersampling factor (1 = off)
	Distance      int // render distance in chunks
	NameTags      bool
	HideSelf      bool   // do not draw the recording player (first-person view)
	HideName      string // do not draw this player (first-person view of another player)
	Clouds        bool
}

// Renderer draws frames of a replayed world.
type Renderer struct {
	Pack *assets.Pack
	Opt  Options

	pal       *blocks.Palette
	models    *blockModels
	meshes    map[[3]int]*sectionMesh
	heights   map[world.ChunkPos]*heightMap
	biomeCols map[world.ChunkPos]*biomeColours
	tintCache *tintCache
	mips      *mipCache
	frame     *Frame
	regions   chan *region
	skins     map[string]*skinEntry
	day       float32
	nightTint float32
	tick      float64
	mu        sync.Mutex
}

type heightMap struct {
	version uint64
	h       [256]int16
}

type biomeColours struct {
	version               uint64
	grass, foliage, water uint32
}

// New returns a renderer.
func New(pack *assets.Pack, opt Options) *Renderer {
	if opt.SSAA < 1 {
		opt.SSAA = 1
	}
	if opt.Distance <= 0 {
		opt.Distance = 8
	}
	r := &Renderer{Pack: pack, Opt: opt, meshes: map[[3]int]*sectionMesh{}, heights: map[world.ChunkPos]*heightMap{},
		biomeCols: map[world.ChunkPos]*biomeColours{}, tintCache: newTintCache(), mips: newMipCache(),
		skins: map[string]*skinEntry{}}
	r.frame = NewFrame(opt.Width*opt.SSAA, opt.Height*opt.SSAA)
	r.regions = make(chan *region, runtime.GOMAXPROCS(0))
	for i := 0; i < cap(r.regions); i++ {
		r.regions <- &region{}
	}
	return r
}

// height returns the highest light-blocking block of a column (MinY-1 if none).
func (r *Renderer) height(s *world.State, x, z int) int {
	cp := world.ChunkPos{int32(x >> 4), int32(z >> 4)}
	col := s.Columns[cp]
	if col == nil {
		return s.Dim.MinY - 1
	}
	r.mu.Lock()
	hm := r.heights[cp]
	if hm == nil || hm.version != col.Version {
		hm = &heightMap{version: col.Version}
		for i := range hm.h {
			hm.h[i] = int16(s.Dim.MinY - 1)
		}
		for lx := 0; lx < 16; lx++ {
			for lz := 0; lz < 16; lz++ {
			scan:
				for si := len(col.Layers[0]) - 1; si >= 0; si-- {
					sub := col.Layers[0][si]
					if sub == nil {
						continue
					}
					for ly := 15; ly >= 0; ly-- {
						bi := r.models.get(sub.At(lx, ly, lz))
						if bi.opaque || bi.liquid != 0 || (bi.kind == kindCube && bi.mode == ModeCutout) {
							hm.h[lz*16+lx] = int16(s.Dim.MinY + si*16 + ly)
							break scan
						}
					}
				}
			}
		}
		r.heights[cp] = hm
	}
	r.mu.Unlock()
	return int(hm.h[(z&15)*16+(x&15)])
}

// biomeColour returns the tint of a column.
func (r *Renderer) biomeColour(s *world.State, x, z int, kind uint8) uint32 {
	cp := world.ChunkPos{int32(x >> 4), int32(z >> 4)}
	col := s.Columns[cp]
	r.mu.Lock()
	defer r.mu.Unlock()
	bc := r.biomeCols[cp]
	var ver uint64
	if col != nil {
		ver = col.Version
	}
	if bc == nil || bc.version != ver {
		bc = &biomeColours{version: ver}
		temp, rain := float32(0.8), float32(0.4) // plains
		name := "plains"
		if col != nil {
			// Use the biome of the section near the surface.
			si := (64 - s.Dim.MinY) >> 4
			if si >= len(col.Biome) {
				si = len(col.Biome) - 1
			}
			if b, ok := s.Biomes[col.Biome[si]]; ok {
				temp, rain, name = b.Temperature, b.Downfall, b.Name
			}
		}
		bc.grass = r.Pack.GrassColour(temp, rain)
		bc.foliage = r.Pack.FoliageColour(temp, rain)
		bc.water = r.Pack.WaterColour(name)
		r.biomeCols[cp] = bc
	}
	switch kind {
	case tintGrass:
		return bc.grass
	case tintFoliage:
		return bc.foliage
	}
	return bc.water
}

// lightColour converts light levels to a colour, for the current time of day.
func (r *Renderer) lightColour(sky, blk float32) [3]float32 {
	curve := func(l float32) float32 { return l / (3 - 2*l) }
	s := curve(sky) * r.day
	b := curve(blk) * 1.05
	const ambient = 0.045
	night := r.nightTint
	return [3]float32{
		ambient + max(s*(1-0.15*night), b),
		ambient + max(s*(1-0.08*night), b*0.86),
		ambient + max(s, b*0.66),
	}
}

// celestial returns the sun direction and day factor for a world time in ticks.
func celestial(t float64) (mgl32.Vec3, float32) {
	phi := t / 24000 * 2 * math.Pi
	sun := mgl32.Vec3{float32(math.Cos(phi)), float32(math.Sin(phi)), 0.12}.Normalize()
	day := float32(math.Sin(phi)*3 + 0.4)
	day = max(0, min(1, day))
	return sun, 0.18 + 0.82*day
}

// Render draws the state from a camera and returns the image.
func (r *Renderer) Render(s *world.State, cam Camera) *image.RGBA {
	if s.Palette == nil {
		img := image.NewRGBA(image.Rect(0, 0, r.Opt.Width, r.Opt.Height))
		return img
	}
	r.sync(s)
	tod := s.TimeOfDay()
	r.tick = float64(s.Now.Seconds() * 20)
	sunDir, day := celestial(tod)
	r.day = day
	r.nightTint = 1 - (day-0.18)/0.82

	f := r.frame
	W, H := f.W, f.H
	fov := cam.FOV
	if fov <= 0 {
		fov = 70
	}
	aspect := float32(W) / float32(H)
	far := float32(r.Opt.Distance*16 + 32)
	proj := mgl32.Perspective(mgl32.DegToRad(fov), aspect, 0.05, far)
	pitch := max(-89.9, min(89.9, cam.Pitch))
	cam.Pitch = pitch
	dir := cam.Dir()
	up := mgl32.Vec3{0, 1, 0}
	if cam.Roll != 0 {
		right := dir.Cross(up).Normalize()
		rr := float64(mgl32.DegToRad(cam.Roll))
		up = up.Mul(float32(math.Cos(rr))).Add(right.Mul(float32(math.Sin(rr))))
	}
	view := mgl32.LookAtV(cam.Pos, cam.Pos.Add(dir), up)
	vp := proj.Mul4(view)

	sky := r.skyColours(tod, day, sunDir, dir)
	fogColour := sky.horizon
	underwater := r.models.get(s.Block(floorI(cam.Pos[0]), floorI(cam.Pos[1]), floorI(cam.Pos[2]))).liquid == 1
	fogStart, fogEnd := float32(r.Opt.Distance*16)*0.55, float32(r.Opt.Distance*16)
	if underwater {
		fogColour = [3]float32{0.08, 0.22, 0.45}
		fogStart, fogEnd = 2, 24
	}
	f.Clear(func(y int) uint32 { return r.skyRow(sky, y, H, pitch, fov, underwater, fogColour) })

	pipe := &Pipeline{VP: vp, Eye: cam.Pos, FogStart: fogStart, FogEnd: fogEnd, W: W, H: H, mips: r.mips, Light: r.lightColour}

	// Sky objects (sun, moon), without depth.
	skyPipe := &Pipeline{VP: proj.Mul4(mgl32.LookAtV(mgl32.Vec3{}, dir, up)), W: W, H: H, mips: r.mips}
	opq, bl := skyPipe.Project(r.celestialQuads(sunDir, tod), true, nil, nil)
	if len(bl) > 0 {
		f.Draw(nil, bl, [3]float32{})
		for i := range f.Depth {
			f.Depth[i] = 0
		}
	}
	_ = opq

	meshes := r.visibleMeshes(s, cam, vp)
	// Animated textures (water, lava, fire...).
	for _, sm := range meshes {
		for _, a := range sm.animated {
			sm.quads[a.idx].Tex = r.tintCache.get(a.base.Frame(r.tick), a.tint, a.ov)
		}
	}
	entQuads, labels := r.entityQuads(s, cam)

	type result struct{ o, b []sTri }
	workers := runtime.GOMAXPROCS(0)
	results := make([]result, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			var o, b []sTri
			for i := w; i < len(meshes); i += workers {
				o, b = pipe.Project(meshes[i].quads, false, o, b)
			}
			if w == 0 {
				o, b = pipe.Project(entQuads, false, o, b)
			}
			results[w] = result{o, b}
		}(w)
	}
	wg.Wait()
	var opaque, blend []sTri
	for _, res := range results {
		opaque = append(opaque, res.o...)
		blend = append(blend, res.b...)
	}
	f.Draw(opaque, blend, [3]float32{fogColour[0] * 255, fogColour[1] * 255, fogColour[2] * 255})
	if underwater {
		tintFrame(f, 0.75, 0.85, 1.0)
	}
	img := downsampleFrame(f, r.Opt.SSAA)
	if r.Opt.NameTags {
		r.drawLabels(img, labels, vp)
	}
	return img
}

func floorI(v float32) int { return int(math.Floor(float64(v))) }

// visibleMeshes returns up-to-date meshes of the sections in view, building them in parallel.
func (r *Renderer) visibleMeshes(s *world.State, cam Camera, vp mgl32.Mat4) []*sectionMesh {
	ccx, ccz := floorI(cam.Pos[0])>>4, floorI(cam.Pos[2])>>4
	R := r.Opt.Distance
	type job struct {
		key [3]int
		ver uint64
	}
	var todo []job
	var out []*sectionMesh
	minS := s.Dim.MinY >> 4
	for cx := ccx - R; cx <= ccx+R; cx++ {
		for cz := ccz - R; cz <= ccz+R; cz++ {
			if (cx-ccx)*(cx-ccx)+(cz-ccz)*(cz-ccz) > (R+1)*(R+1) {
				continue
			}
			col := s.Column(int32(cx), int32(cz))
			if col == nil {
				continue
			}
			for si := range col.Layers[0] {
				if col.Layers[0][si] == nil && col.Layers[1][si] == nil {
					continue
				}
				sy := minS + si
				mn := mgl32.Vec3{float32(cx * 16), float32(sy * 16), float32(cz * 16)}
				if !aabbVisible(vp, mn, mn.Add(mgl32.Vec3{16, 16, 16})) {
					continue
				}
				key := [3]int{cx, sy, cz}
				if sm := r.meshes[key]; sm != nil && sm.version == col.Version {
					out = append(out, sm)
					continue
				}
				todo = append(todo, job{key, col.Version})
			}
		}
	}
	if len(todo) > 0 {
		var mu sync.Mutex
		var wg sync.WaitGroup
		jobs := make(chan job, len(todo))
		for _, j := range todo {
			jobs <- j
		}
		close(jobs)
		for w := 0; w < cap(r.regions); w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rg := <-r.regions
				defer func() { r.regions <- rg }()
				m := &mesher{r: r, s: s, models: r.models, tick: r.tick}
				for j := range jobs {
					sm := m.build(rg, j.key[0], j.key[1], j.key[2])
					sm.version = j.ver
					mu.Lock()
					r.meshes[j.key] = sm
					out = append(out, sm)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
	}
	// Forget meshes far away to bound memory.
	if len(r.meshes) > 20000 {
		for k := range r.meshes {
			if abs(k[0]-ccx) > R+4 || abs(k[2]-ccz) > R+4 {
				delete(r.meshes, k)
			}
		}
	}
	return out
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// aabbVisible tests a box against the view frustum (in clip space).
func aabbVisible(vp mgl32.Mat4, mn, mx mgl32.Vec3) bool {
	var out [6]int
	for i := 0; i < 8; i++ {
		p := mgl32.Vec4{mn[0], mn[1], mn[2], 1}
		if i&1 != 0 {
			p[0] = mx[0]
		}
		if i&2 != 0 {
			p[1] = mx[1]
		}
		if i&4 != 0 {
			p[2] = mx[2]
		}
		c := vp.Mul4x1(p)
		if c[0] < -c[3] {
			out[0]++
		}
		if c[0] > c[3] {
			out[1]++
		}
		if c[1] < -c[3] {
			out[2]++
		}
		if c[1] > c[3] {
			out[3]++
		}
		if c[3] < 0 {
			out[4]++
		}
		if c[2] > c[3] {
			out[5]++
		}
	}
	for _, n := range out {
		if n == 8 {
			return false
		}
	}
	return true
}

func tintFrame(f *Frame, r, g, b float32) {
	for i, c := range f.Color {
		f.Color[i] = pack(float32(c&0xff)*r, float32((c>>8)&0xff)*g, float32((c>>16)&0xff)*b)
	}
}

// downsampleFrame averages SSAA×SSAA blocks into the output image.
func downsampleFrame(f *Frame, n int) *image.RGBA {
	w, h := f.W/n, f.H/n
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var wg sync.WaitGroup
	rows := make(chan int, h)
	for y := 0; y < h; y++ {
		rows <- y
	}
	close(rows)
	for k := 0; k < runtime.GOMAXPROCS(0); k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for y := range rows {
				for x := 0; x < w; x++ {
					var r, g, b uint32
					for dy := 0; dy < n; dy++ {
						for dx := 0; dx < n; dx++ {
							c := f.Color[(y*n+dy)*f.W+x*n+dx]
							r += c & 0xff
							g += (c >> 8) & 0xff
							b += (c >> 16) & 0xff
						}
					}
					d := uint32(n * n)
					o := img.PixOffset(x, y)
					img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = byte(r/d), byte(g/d), byte(b/d), 255
				}
			}
		}()
	}
	wg.Wait()
	return img
}

// tintCache bakes biome tints into textures.
type tintCache struct {
	mu sync.Mutex
	m  map[tintKey]*assets.Texture
}

type tintKey struct {
	t       *assets.Texture
	tint    uint32
	overlay bool
}

func newTintCache() *tintCache { return &tintCache{m: map[tintKey]*assets.Texture{}} }

func (c *tintCache) get(t *assets.Texture, tint uint32, overlay bool) *assets.Texture {
	if tint == 0 && !overlay {
		return t
	}
	k := tintKey{t, tint, overlay}
	c.mu.Lock()
	defer c.mu.Unlock()
	if o, ok := c.m[k]; ok {
		return o
	}
	tr, tg, tb := (tint>>16)&0xff, (tint>>8)&0xff, tint&0xff
	if tint == 0 {
		tr, tg, tb = 255, 255, 255
	}
	o := &assets.Texture{W: t.W, H: t.H, Pix: make([]uint32, len(t.Pix)), Frames: t.Frames, FrameH: t.FrameH, TicksFrame: t.TicksFrame}
	for i, p := range t.Pix {
		a := p >> 24
		r, g, b := p&0xff, (p>>8)&0xff, (p>>16)&0xff
		if overlay {
			// Grass side: the tint mask is the alpha channel; the texture itself is opaque.
			if a >= 128 {
				r, g, b = r*tr/255, g*tg/255, b*tb/255
			}
			a = 255
		} else {
			r, g, b = r*tr/255, g*tg/255, b*tb/255
		}
		o.Pix[i] = r | g<<8 | b<<16 | a<<24
	}
	for _, p := range o.Pix {
		if p>>24 == 0 {
			o.Cutout = true
		} else if p>>24 < 250 {
			o.Translucent = true
		}
	}
	c.m[k] = o
	return o
}

// Solid reports whether the block at x, y, z blocks the camera's view (anything but air, plants and
// liquids: leaves and glass count, so the camera never ends up inside a tree).
func (r *Renderer) Solid(s *world.State, x, y, z int) bool {
	if s.Palette == nil {
		return false
	}
	r.sync(s)
	switch r.models.get(s.Block(x, y, z)).kind {
	case kindInvisible, kindCross, kindLiquid:
		return false
	}
	return true
}

// sync resets the caches when the block palette changes (new world).
func (r *Renderer) sync(s *world.State) {
	if s.Palette != r.pal {
		r.pal = s.Palette
		r.models = newBlockModels(r.Pack, s.Palette)
		r.meshes = map[[3]int]*sectionMesh{}
		r.heights = map[world.ChunkPos]*heightMap{}
	}
}
