package assets

import (
	"encoding/json"
	"strings"
)

// Geometry is a Bedrock entity model ("geometry.xxx").
type Geometry struct {
	ID     string
	TexW   int
	TexH   int
	Bones  []*Bone
	parent string
}

// Bone is a node of a model.
type Bone struct {
	Name        string
	Parent      string
	Pivot       [3]float32
	Rotation    [3]float32
	Mirror      bool
	NeverRender bool
	Cubes       []Cube
}

// Cube is a box of a bone, in model units (1/16 block).
type Cube struct {
	Origin, Size [3]float32
	Inflate      float32
	Mirror       bool
	Rotation     [3]float32
	Pivot        [3]float32
	HasPivot     bool
	BoxUV        [2]float32
	PerFace      map[string]FaceUV // north, south, east, west, up, down
}

// FaceUV is a per-face UV rectangle.
type FaceUV struct {
	UV   [2]float32
	Size [2]float32
}

type rawCube struct {
	Origin   [3]float32      `json:"origin"`
	Size     [3]float32      `json:"size"`
	UV       json.RawMessage `json:"uv"`
	Inflate  float32         `json:"inflate"`
	Mirror   *bool           `json:"mirror"`
	Rotation [3]float32      `json:"rotation"`
	Pivot    *[3]float32     `json:"pivot"`
}

type rawBone struct {
	Name        string     `json:"name"`
	Parent      string     `json:"parent"`
	Pivot       [3]float32 `json:"pivot"`
	Rotation    [3]float32 `json:"rotation"`
	BindPose    [3]float32 `json:"bind_pose_rotation"`
	Mirror      bool       `json:"mirror"`
	NeverRender bool       `json:"neverRender"`
	Cubes       []rawCube  `json:"cubes"`
}

func (rb rawBone) bone() *Bone {
	b := &Bone{Name: rb.Name, Parent: rb.Parent, Pivot: rb.Pivot, Rotation: rb.Rotation, Mirror: rb.Mirror, NeverRender: rb.NeverRender}
	if b.Rotation == ([3]float32{}) {
		b.Rotation = rb.BindPose
	}
	for _, rc := range rb.Cubes {
		c := Cube{Origin: rc.Origin, Size: rc.Size, Inflate: rc.Inflate, Mirror: rb.Mirror, Rotation: rc.Rotation}
		if rc.Mirror != nil {
			c.Mirror = *rc.Mirror
		}
		if rc.Pivot != nil {
			c.Pivot, c.HasPivot = *rc.Pivot, true
		}
		var box [2]float32
		if json.Unmarshal(rc.UV, &box) == nil {
			c.BoxUV = box
		} else {
			var faces map[string]struct {
				UV   [2]float32 `json:"uv"`
				Size [2]float32 `json:"uv_size"`
			}
			if json.Unmarshal(rc.UV, &faces) == nil {
				c.PerFace = map[string]FaceUV{}
				for k, f := range faces {
					c.PerFace[k] = FaceUV{UV: f.UV, Size: f.Size}
				}
			}
		}
		b.Cubes = append(b.Cubes, c)
	}
	return b
}

// ParseGeometries parses a geometry file in either the 1.8 or the 1.12+ format.
func ParseGeometries(b []byte) []*Geometry {
	var top map[string]json.RawMessage
	if UnmarshalJSONC(b, &top) != nil {
		return nil
	}
	var out []*Geometry
	if raw, ok := top["minecraft:geometry"]; ok {
		var list []struct {
			Description struct {
				ID   string `json:"identifier"`
				TexW int    `json:"texture_width"`
				TexH int    `json:"texture_height"`
			} `json:"description"`
			Bones []rawBone `json:"bones"`
		}
		if json.Unmarshal(raw, &list) == nil {
			for _, g := range list {
				geo := &Geometry{ID: g.Description.ID, TexW: g.Description.TexW, TexH: g.Description.TexH}
				for _, rb := range g.Bones {
					geo.Bones = append(geo.Bones, rb.bone())
				}
				out = append(out, geo)
			}
		}
		return out
	}
	for key, raw := range top {
		if !strings.HasPrefix(key, "geometry.") {
			continue
		}
		var g struct {
			TexW  int       `json:"texturewidth"`
			TexH  int       `json:"textureheight"`
			Bones []rawBone `json:"bones"`
		}
		if json.Unmarshal(raw, &g) != nil {
			continue
		}
		id, parent, _ := strings.Cut(key, ":")
		geo := &Geometry{ID: id, TexW: g.TexW, TexH: g.TexH, parent: parent}
		for _, rb := range g.Bones {
			geo.Bones = append(geo.Bones, rb.bone())
		}
		out = append(out, geo)
	}
	return out
}

// resolve applies 1.8-style inheritance ("geometry.child:geometry.parent").
func resolveGeometry(g *Geometry, all map[string]*Geometry, depth int) *Geometry {
	if g.parent == "" || depth > 8 {
		return g
	}
	p, ok := all[g.parent]
	if !ok {
		return g
	}
	p = resolveGeometry(p, all, depth+1)
	merged := &Geometry{ID: g.ID, TexW: g.TexW, TexH: g.TexH}
	if merged.TexW == 0 {
		merged.TexW, merged.TexH = p.TexW, p.TexH
	}
	own := map[string]*Bone{}
	for _, b := range g.Bones {
		own[b.Name] = b
	}
	for _, b := range p.Bones {
		if o, ok := own[b.Name]; ok {
			merged.Bones = append(merged.Bones, o)
			delete(own, b.Name)
		} else {
			merged.Bones = append(merged.Bones, b)
		}
	}
	for _, b := range g.Bones {
		if _, ok := own[b.Name]; ok {
			merged.Bones = append(merged.Bones, b)
		}
	}
	return merged
}

func (p *Pack) loadGeometries() {
	if p.geometries != nil {
		return
	}
	p.geometries = map[string]*Geometry{}
	for _, f := range p.FS.List("models") {
		if !strings.HasSuffix(f, ".json") {
			continue
		}
		b, err := p.FS.Read(f)
		if err != nil {
			continue
		}
		for _, g := range ParseGeometries(b) {
			p.geometries[g.ID] = g
		}
	}
	for id, g := range p.geometries {
		p.geometries[id] = resolveGeometry(g, p.geometries, 0)
	}
}

// Geometry returns a model by identifier.
func (p *Pack) Geometry(id string) (*Geometry, bool) {
	p.mu.Lock()
	p.loadGeometries()
	g, ok := p.geometries[id]
	p.mu.Unlock()
	return g, ok
}

// ResolveIn returns a geometry from extra (e.g. a skin's own geometry JSON) with pack fallback.
func (p *Pack) ResolveIn(extra []*Geometry, id string) (*Geometry, bool) {
	p.mu.Lock()
	p.loadGeometries()
	all := map[string]*Geometry{}
	for k, v := range p.geometries {
		all[k] = v
	}
	p.mu.Unlock()
	for _, g := range extra {
		all[g.ID] = g
	}
	g, ok := all[id]
	if !ok {
		return nil, false
	}
	return resolveGeometry(g, all, 0), true
}

// EntityDef is a client entity definition.
type EntityDef struct {
	ID       string
	Textures map[string]string
	Geometry map[string]string
}

// Entity returns the client definition of an entity type (e.g. "minecraft:zombie").
func (p *Pack) Entity(id string) (*EntityDef, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entities == nil {
		p.entities = map[string]*EntityDef{}
		for _, f := range p.FS.List("entity") {
			b, err := p.FS.Read(f)
			if err != nil {
				continue
			}
			var m struct {
				CE struct {
					D struct {
						ID       string            `json:"identifier"`
						Textures map[string]string `json:"textures"`
						Geometry map[string]string `json:"geometry"`
					} `json:"description"`
				} `json:"minecraft:client_entity"`
			}
			if UnmarshalJSONC(b, &m) != nil || m.CE.D.ID == "" {
				continue
			}
			d := m.CE.D
			// Prefer the newest definition when several files define the same entity.
			if _, dup := p.entities[d.ID]; dup && strings.Contains(f, ".v1.0.") {
				continue
			}
			p.entities[d.ID] = &EntityDef{ID: d.ID, Textures: d.Textures, Geometry: d.Geometry}
		}
	}
	e, ok := p.entities[id]
	return e, ok
}
