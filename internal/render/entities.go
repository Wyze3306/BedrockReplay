package render

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

type skinEntry struct {
	tex *assets.Texture
	geo *assets.Geometry
}

type label struct {
	pos  mgl32.Vec3
	text string
	dist float32
}

// interpolation delays, like the game's own smoothing of network movement.
const (
	remoteDelay = 100 * time.Millisecond
	selfDelay   = 50 * time.Millisecond
)

// EntityPose returns the interpolated pose of an entity at the current replay time.
func EntityPose(s *world.State, e *world.Entity) world.Pose {
	d := remoteDelay
	if e == s.Self {
		d = selfDelay
	}
	return e.PoseAt(s.Now - d)
}

func (r *Renderer) entityQuads(s *world.State, cam Camera) ([]Quad, []label) {
	var quads []Quad
	var labels []label
	maxDist := float32(r.Opt.Distance * 16)
	for _, e := range s.Entities {
		if e.Invisible {
			continue
		}
		if e == s.Self && r.Opt.HideSelf {
			continue
		}
		pose := EntityPose(s, e)
		if !pose.Valid {
			continue
		}
		dist := pose.Pos.Sub(cam.Pos).Len()
		if dist > maxDist {
			continue
		}
		if e.DeadAt > 0 && s.Now-e.DeadAt > 1500*time.Millisecond {
			continue
		}
		sky, blk := r.entityLight(s, pose.Pos)
		switch {
		case e.Type == "minecraft:item":
			quads = append(quads, r.itemQuads(s, e, pose, cam, sky, blk)...)
			continue
		case e.IsPlayer():
			tex, geo := r.playerModel(s, e)
			if geo == nil {
				continue
			}
			quads = append(quads, r.modelQuads(s, e, pose, geo, tex, sky, blk)...)
		default:
			tex, geo := r.mobModel(e)
			if geo == nil || tex == nil {
				quads = append(quads, r.boxQuads(e, pose, sky, blk)...)
			} else {
				quads = append(quads, r.modelQuads(s, e, pose, geo, tex, sky, blk)...)
			}
		}
		name := e.NameTag
		if name == "" && e.IsPlayer() {
			name = e.Name
		}
		if name != "" && (e.IsPlayer() || e.ShowName) && (e != s.Self || !r.Opt.HideSelf) {
			h := e.Height
			if h == 0 {
				h = 1.8
			}
			if e.Sneaking {
				h -= 0.25
			}
			labels = append(labels, label{pos: pose.Pos.Add(mgl32.Vec3{0, h*e.Scale + 0.5, 0}), text: name, dist: dist})
		}
	}
	return quads, labels
}

func (r *Renderer) entityLight(s *world.State, p mgl32.Vec3) (float32, float32) {
	x, y, z := floorI(p[0]), floorI(p[1]+0.5), floorI(p[2])
	sky := float32(1)
	if h := r.height(s, x, z); y <= h {
		sky = 0.45
	}
	return sky, 0
}

// playerModel returns the skin texture and geometry of a player.
func (r *Renderer) playerModel(s *world.State, e *world.Entity) (*assets.Texture, *assets.Geometry) {
	skin, ver := s.SkinOf(e)
	key := fmt.Sprintf("%s/%d", e.UUID, ver)
	if se, ok := r.skins[key]; ok {
		return se.tex, se.geo
	}
	se := &skinEntry{}
	geoID := "geometry.humanoid.custom"
	var extra []*assets.Geometry
	if skin != nil {
		if t, err := assets.FromRGBA(int(skin.SkinImageWidth), int(skin.SkinImageHeight), skin.SkinData); err == nil {
			se.tex = t
		}
		var patch struct {
			Geometry struct {
				Default string `json:"default"`
			} `json:"geometry"`
		}
		if json.Unmarshal(skin.SkinResourcePatch, &patch) == nil && patch.Geometry.Default != "" {
			geoID = patch.Geometry.Default
		}
		if len(skin.SkinGeometry) > 0 {
			extra = assets.ParseGeometries(skin.SkinGeometry)
		}
	}
	if g, ok := r.Pack.ResolveIn(extra, geoID); ok {
		se.geo = g
	} else if g, ok := r.Pack.Geometry("geometry.humanoid.custom"); ok {
		se.geo = g
	}
	if se.tex == nil {
		se.tex, _ = r.Pack.Texture("textures/entity/steve")
	}
	r.skins[key] = se
	return se.tex, se.geo
}

func (r *Renderer) mobModel(e *world.Entity) (*assets.Texture, *assets.Geometry) {
	key := "mob/" + e.Type
	if e.Baby {
		key += "/baby"
	}
	if se, ok := r.skins[key]; ok {
		return se.tex, se.geo
	}
	se := &skinEntry{}
	if def, ok := r.Pack.Entity(e.Type); ok {
		pick := func(m map[string]string) string {
			if e.Baby {
				if v, ok := m["baby"]; ok {
					return v
				}
			}
			if v, ok := m["default"]; ok {
				return v
			}
			for _, v := range m {
				return v
			}
			return ""
		}
		if g, ok := r.Pack.Geometry(pick(def.Geometry)); ok {
			se.geo = g
		}
		if t, ok := r.Pack.Texture(pick(def.Textures)); ok {
			se.tex = t
		}
	}
	r.skins[key] = se
	return se.tex, se.geo
}

// boneAnim computes procedural animation rotations (degrees) for well-known bone names.
func boneAnim(s *world.State, e *world.Entity, pose world.Pose, name string) mgl32.Vec3 {
	speed := pose.Speed
	if speed == 0 {
		speed = e.SpeedAt(s.Now-remoteDelay, 250*time.Millisecond)
	}
	amount := float32(math.Min(1, float64(speed)/4.3))
	phase := float64(pose.Walked) * 38.17 * math.Pi / 180 * 1.6
	swing := float32(math.Cos(phase)) * 55 * amount
	var rot mgl32.Vec3
	lname := strings.ToLower(name)
	switch lname {
	case "head":
		rot[0] = pose.Pitch
		rot[1] = angleDiff(pose.Head, pose.Yaw)
	case "rightleg", "leg0", "leg3":
		rot[0] = swing
	case "leftleg", "leg1", "leg2":
		rot[0] = -swing
	case "rightarm":
		rot[0] = -swing * 0.8
		rot[2] = 3 + float32(math.Sin(s.Now.Seconds()*1.2))*2
		if p := swingProgress(s.Now, e.SwingAt); p > 0 {
			k := float32(math.Sin(float64(p) * math.Pi))
			rot[0] += -90 * k
			rot[1] += 20 * k
		}
	case "leftarm":
		rot[0] = swing * 0.8
		rot[2] = -3 - float32(math.Sin(s.Now.Seconds()*1.2))*2
	case "body":
		if e.Sneaking {
			rot[0] = 28
		}
	}
	if e.Sneaking && (lname == "rightleg" || lname == "leftleg") {
		rot[0] -= 0
	}
	return rot
}

func swingProgress(now, at time.Duration) float32 {
	if at <= 0 {
		return 0
	}
	d := now - at
	const dur = 300 * time.Millisecond
	if d < 0 || d > dur {
		return 0
	}
	return float32(d) / float32(dur)
}

func angleDiff(a, b float32) float32 {
	d := math.Mod(float64(a-b)+540, 360) - 180
	return float32(math.Max(-75, math.Min(75, d)))
}

// modelQuads poses a Bedrock geometry and returns its faces in world space.
func (r *Renderer) modelQuads(s *world.State, e *world.Entity, pose world.Pose, geo *assets.Geometry, tex *assets.Texture, sky, blk float32) []Quad {
	if tex == nil {
		return nil
	}
	tw, th := float32(geo.TexW), float32(geo.TexH)
	if tw == 0 || th == 0 {
		tw, th = float32(tex.W), float32(tex.H)
	}
	scale := e.Scale
	if scale <= 0 {
		scale = 1
	}
	if e.Baby && geo.ID != "" && !strings.Contains(geo.ID, "baby") {
		scale *= 0.5
	}
	// Entity → world: translate, rotate by body yaw, scale, mirror X (Bedrock models are mirrored),
	// and model units (1/16 block).
	root := mgl32.Translate3D(pose.Pos[0], pose.Pos[1], pose.Pos[2])
	if e.Sneaking && e.IsPlayer() {
		root = root.Mul4(mgl32.Translate3D(0, -0.2, 0))
	}
	root = root.Mul4(mgl32.HomogRotate3DY(mgl32.DegToRad(180 - pose.Yaw)))
	if e.DeadAt > 0 {
		t := float32(math.Min(1, (s.Now-e.DeadAt).Seconds()/0.6))
		root = root.Mul4(mgl32.HomogRotate3DZ(mgl32.DegToRad(90 * t)))
	}
	root = root.Mul4(mgl32.Scale3D(-scale/16, scale/16, scale/16))

	col := [3]float32{1, 1, 1}
	if e.HurtAt > 0 && s.Now-e.HurtAt < 400*time.Millisecond || e.DeadAt > 0 {
		col = [3]float32{1, 0.45, 0.45}
	}
	bones := map[string]*assets.Bone{}
	for _, b := range geo.Bones {
		bones[b.Name] = b
	}
	mats := map[string]mgl32.Mat4{}
	var boneMat func(b *assets.Bone, depth int) mgl32.Mat4
	boneMat = func(b *assets.Bone, depth int) mgl32.Mat4 {
		if m, ok := mats[b.Name]; ok {
			return m
		}
		parent := mgl32.Ident4()
		if p, ok := bones[b.Parent]; ok && depth < 32 && p != b {
			parent = boneMat(p, depth+1)
		}
		rot := mgl32.Vec3(b.Rotation).Add(boneAnim(s, e, pose, b.Name))
		local := mgl32.Translate3D(b.Pivot[0], b.Pivot[1], b.Pivot[2]).
			Mul4(rotZYX(rot)).
			Mul4(mgl32.Translate3D(-b.Pivot[0], -b.Pivot[1], -b.Pivot[2]))
		m := parent.Mul4(local)
		mats[b.Name] = m
		return m
	}
	var out []Quad
	for _, b := range geo.Bones {
		if b.NeverRender || hiddenBone(b.Name) {
			continue
		}
		m := root.Mul4(boneMat(b, 0))
		for _, c := range b.Cubes {
			cm := m
			if c.Rotation != ([3]float32{}) {
				p := c.Pivot
				if !c.HasPivot {
					p = [3]float32{c.Origin[0] + c.Size[0]/2, c.Origin[1] + c.Size[1]/2, c.Origin[2] + c.Size[2]/2}
				}
				cm = cm.Mul4(mgl32.Translate3D(p[0], p[1], p[2])).Mul4(rotZYX(c.Rotation)).Mul4(mgl32.Translate3D(-p[0], -p[1], -p[2]))
			}
			out = appendCube(out, cm, c, tex, tw, th, col, sky, blk)
		}
	}
	return out
}

func hiddenBone(name string) bool {
	switch strings.ToLower(name) {
	case "cape", "elytra", "helmet", "chestplate", "leggings", "boots", "rightitem", "leftitem":
		return true
	}
	return false
}

// rotZYX returns the rotation of a Bedrock bone or cube (degrees, applied X then Y then Z), in the
// geometry file's space. Bedrock rotations are left-handed: positive X tilts the front down, positive
// Y turns to the model's right. The model is mirrored on X afterwards, which flips Y and Z, hence the
// signs here.
func rotZYX(r mgl32.Vec3) mgl32.Mat4 {
	return mgl32.HomogRotate3DZ(mgl32.DegToRad(-r[2])).
		Mul4(mgl32.HomogRotate3DY(mgl32.DegToRad(r[1]))).
		Mul4(mgl32.HomogRotate3DX(mgl32.DegToRad(-r[0])))
}

// appendCube emits the 6 faces of a cube with box or per-face UVs.
func appendCube(out []Quad, m mgl32.Mat4, c assets.Cube, tex *assets.Texture, tw, th float32, col [3]float32, sky, blk float32) []Quad {
	x0, y0, z0 := c.Origin[0]-c.Inflate, c.Origin[1]-c.Inflate, c.Origin[2]-c.Inflate
	x1, y1, z1 := c.Origin[0]+c.Size[0]+c.Inflate, c.Origin[1]+c.Size[1]+c.Inflate, c.Origin[2]+c.Size[2]+c.Inflate
	w, h, d := c.Size[0], c.Size[1], c.Size[2]
	u, v := c.BoxUV[0], c.BoxUV[1]
	type face struct {
		key   string
		p     [4][3]float32 // corners: top-left, top-right, bottom-right, bottom-left (as seen in the texture)
		uv    [4]float32    // u0, v0, u1, v1 for box UV
		shade float32
	}
	// Faces in Bedrock model space (X is mirrored when drawn). See the package notes on UV orientation.
	faces := []face{
		{"north", [4][3]float32{{x0, y1, z0}, {x1, y1, z0}, {x1, y0, z0}, {x0, y0, z0}}, [4]float32{u + d, v + d, u + d + w, v + d + h}, 0.8},
		{"south", [4][3]float32{{x1, y1, z1}, {x0, y1, z1}, {x0, y0, z1}, {x1, y0, z1}}, [4]float32{u + 2*d + w, v + d, u + 2*d + 2*w, v + d + h}, 0.8},
		{"east", [4][3]float32{{x0, y1, z1}, {x0, y1, z0}, {x0, y0, z0}, {x0, y0, z1}}, [4]float32{u, v + d, u + d, v + d + h}, 0.65},
		{"west", [4][3]float32{{x1, y1, z0}, {x1, y1, z1}, {x1, y0, z1}, {x1, y0, z0}}, [4]float32{u + d + w, v + d, u + 2*d + w, v + d + h}, 0.65},
		{"up", [4][3]float32{{x0, y1, z1}, {x1, y1, z1}, {x1, y1, z0}, {x0, y1, z0}}, [4]float32{u + d, v, u + d + w, v + d}, 1.0},
		{"down", [4][3]float32{{x0, y0, z0}, {x1, y0, z0}, {x1, y0, z1}, {x0, y0, z1}}, [4]float32{u + d + w, v, u + d + 2*w, v + d}, 0.5},
	}
	for _, f := range faces {
		uv := f.uv
		if c.PerFace != nil {
			pf, ok := c.PerFace[f.key]
			if !ok {
				continue
			}
			uv = [4]float32{pf.UV[0], pf.UV[1], pf.UV[0] + pf.Size[0], pf.UV[1] + pf.Size[1]}
		} else if c.Mirror {
			uv[0], uv[2] = uv[2], uv[0]
		}
		u0, v0, u1, v1 := uv[0]/tw, uv[1]/th, uv[2]/tw, uv[3]/th
		uvs := [4][2]float32{{u0, v0}, {u1, v0}, {u1, v1}, {u0, v1}}
		q := Quad{Tex: tex, Mode: ModeCutout}
		cc := [3]float32{col[0] * f.shade, col[1] * f.shade, col[2] * f.shade}
		for i := 0; i < 4; i++ {
			p := m.Mul4x1(mgl32.Vec4{f.p[i][0], f.p[i][1], f.p[i][2], 1})
			q.V[i] = Vert{P: p.Vec3(), U: uvs[i][0], V: uvs[i][1], C: cc, Sky: sky, Blk: blk}
		}
		out = append(out, q)
	}
	return out
}

// boxQuads draws an entity without a model as a box of its size.
func (r *Renderer) boxQuads(e *world.Entity, pose world.Pose, sky, blk float32) []Quad {
	w, h := e.Width, e.Height
	if w == 0 {
		w = 0.6
	}
	if h == 0 {
		h = 0.6
	}
	t, ok := r.Pack.Texture("textures/blocks/wool_colored_white")
	if !ok {
		t = fallbackTexture
	}
	m := mgl32.Translate3D(pose.Pos[0], pose.Pos[1], pose.Pos[2]).Mul4(mgl32.HomogRotate3DY(mgl32.DegToRad(-pose.Yaw)))
	c := assets.Cube{Origin: [3]float32{-w / 2, 0, -w / 2}, Size: [3]float32{w, h, w}}
	return appendCube(nil, m, c, t, 1, 1, [3]float32{0.8, 0.6, 0.9}, sky, blk)
}

// itemQuads draws a dropped item as a spinning, bobbing sprite.
func (r *Renderer) itemQuads(s *world.State, e *world.Entity, pose world.Pose, cam Camera, sky, blk float32) []Quad {
	tex, ok := r.Pack.ItemTexture(e.HeldItem)
	if !ok {
		if faces, ok := r.Pack.BlockFaces(strings.TrimPrefix(e.HeldItem, "minecraft:")); ok && faces[2].Tex != nil {
			tex = faces[2].Tex
		} else {
			return nil
		}
	}
	age := (s.Now - e.SpawnedAt).Seconds()
	bob := float32(math.Sin(age*2.5))*0.08 + 0.15
	angle := float32(age * 1.8)
	c := pose.Pos.Add(mgl32.Vec3{0, bob + 0.12, 0})
	right := mgl32.Vec3{float32(math.Cos(float64(angle))), 0, float32(math.Sin(float64(angle)))}.Mul(0.22)
	up := mgl32.Vec3{0, 0.22, 0}
	q := Quad{Tex: tex, Mode: ModeCutout}
	col := [3]float32{1, 1, 1}
	q.V[0] = Vert{P: c.Sub(right).Add(up), U: 0, V: 0, C: col, Sky: sky, Blk: blk}
	q.V[1] = Vert{P: c.Add(right).Add(up), U: 1, V: 0, C: col, Sky: sky, Blk: blk}
	q.V[2] = Vert{P: c.Add(right).Sub(up), U: 1, V: 1, C: col, Sky: sky, Blk: blk}
	q.V[3] = Vert{P: c.Sub(right).Sub(up), U: 0, V: 1, C: col, Sky: sky, Blk: blk}
	return []Quad{q}
}
