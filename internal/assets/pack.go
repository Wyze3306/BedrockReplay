package assets

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Pack gives access to the textures and models of a stack of resource packs.
type Pack struct {
	FS *FS

	mu       sync.Mutex
	textures map[string]*Texture // by path without extension
	missing  map[string]bool

	blocks    map[string]blockDef
	terrain   map[string][]terrainTex
	flipbooks map[string]flipbook
	items     map[string][]string

	grassMap, foliageMap *Texture
	waterColours         map[string]uint32

	entities   map[string]*EntityDef
	geometries map[string]*Geometry
}

type blockDef struct {
	Textures map[string]string // face → terrain key ("*" for all)
}

type terrainTex struct {
	Path    string
	Overlay uint32 // overlay_color (tint mask texture) as RGB, 0 if none
	Tint    uint32 // tint_color, 0 if none
}

type flipbook struct {
	TicksPerFrame int
}

// Load reads the pack definitions. Textures and models are loaded lazily.
func Load(fs *FS) (*Pack, error) {
	p := &Pack{FS: fs, textures: map[string]*Texture{}, missing: map[string]bool{},
		blocks: map[string]blockDef{}, terrain: map[string][]terrainTex{}, flipbooks: map[string]flipbook{},
		items: map[string][]string{}, waterColours: map[string]uint32{}}
	for _, b := range fs.ReadAll("blocks.json") {
		var m map[string]json.RawMessage
		if err := UnmarshalJSONC(b, &m); err != nil {
			continue
		}
		for name, raw := range m {
			var d struct {
				Textures json.RawMessage `json:"textures"`
			}
			if json.Unmarshal(raw, &d) != nil || d.Textures == nil {
				continue
			}
			def := blockDef{Textures: map[string]string{}}
			var s string
			if json.Unmarshal(d.Textures, &s) == nil {
				def.Textures["*"] = s
			} else {
				_ = json.Unmarshal(d.Textures, &def.Textures)
			}
			p.blocks[strings.TrimPrefix(name, "minecraft:")] = def
		}
	}
	if len(p.blocks) == 0 {
		return nil, fmt.Errorf("no blocks.json found: run 'mcreplay assets' to download the vanilla resource pack")
	}
	for _, b := range fs.ReadAll("textures/terrain_texture.json") {
		var m struct {
			Data map[string]struct {
				Textures json.RawMessage `json:"textures"`
			} `json:"texture_data"`
		}
		if UnmarshalJSONC(b, &m) != nil {
			continue
		}
		for k, v := range m.Data {
			p.terrain[k] = parseTerrainTextures(v.Textures)
		}
	}
	for _, b := range fs.ReadAll("textures/item_texture.json") {
		var m struct {
			Data map[string]struct {
				Textures json.RawMessage `json:"textures"`
			} `json:"texture_data"`
		}
		if UnmarshalJSONC(b, &m) != nil {
			continue
		}
		for k, v := range m.Data {
			for _, t := range parseTerrainTextures(v.Textures) {
				p.items[k] = append(p.items[k], t.Path)
			}
		}
	}
	for _, b := range fs.ReadAll("textures/flipbook_textures.json") {
		var list []struct {
			Texture string `json:"flipbook_texture"`
			Ticks   int    `json:"ticks_per_frame"`
		}
		if UnmarshalJSONC(b, &list) != nil {
			continue
		}
		for _, f := range list {
			p.flipbooks[f.Texture] = flipbook{TicksPerFrame: f.Ticks}
		}
	}
	for _, b := range fs.ReadAll("biomes_client.json") {
		var m struct {
			Biomes map[string]struct {
				Water string `json:"water_surface_color"`
			} `json:"biomes"`
		}
		if UnmarshalJSONC(b, &m) != nil {
			continue
		}
		for k, v := range m.Biomes {
			if c, ok := parseColour(v.Water); ok {
				p.waterColours[k] = c
			}
		}
	}
	p.grassMap, _ = p.Texture("textures/colormap/grass")
	p.foliageMap, _ = p.Texture("textures/colormap/foliage")
	return p, nil
}

func parseTerrainTextures(raw json.RawMessage) []terrainTex {
	one := func(r json.RawMessage) (terrainTex, bool) {
		var s string
		if json.Unmarshal(r, &s) == nil {
			return terrainTex{Path: s}, true
		}
		var o struct {
			Path    string `json:"path"`
			Overlay string `json:"overlay_color"`
			Tint    string `json:"tint_color"`
		}
		if json.Unmarshal(r, &o) == nil && o.Path != "" {
			t := terrainTex{Path: o.Path}
			t.Overlay, _ = parseColour(o.Overlay)
			t.Tint, _ = parseColour(o.Tint)
			return t, true
		}
		return terrainTex{}, false
	}
	if t, ok := one(raw); ok {
		return []terrainTex{t}
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var out []terrainTex
		for _, r := range list {
			if t, ok := one(r); ok {
				out = append(out, t)
			}
		}
		return out
	}
	var v struct {
		Variations []json.RawMessage `json:"variations"`
	}
	if json.Unmarshal(raw, &v) == nil {
		for _, r := range v.Variations {
			if t, ok := one(r); ok {
				return []terrainTex{t}
			}
		}
	}
	return nil
}

func parseColour(s string) (uint32, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 && len(s) != 8 {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, false
	}
	if len(s) == 8 {
		v &= 0xffffff
	}
	return uint32(v) | 0xff000000, true
}

// Texture loads a texture by path without extension (e.g. "textures/blocks/stone").
func (p *Pack) Texture(path string) (*Texture, bool) {
	path = strings.TrimSuffix(strings.TrimSuffix(path, ".png"), ".tga")
	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.textures[path]; ok {
		return t, true
	}
	if p.missing[path] {
		return nil, false
	}
	for _, ext := range []string{".png", ".tga", ".jpg"} {
		b, err := p.FS.Read(path + ext)
		if err != nil {
			continue
		}
		t, err := Decode(path+ext, b)
		if err != nil {
			continue
		}
		if fb, ok := p.flipbooks[path]; ok && t.H > t.W && t.H%t.W == 0 {
			t.Frames = t.H / t.W
			t.FrameH = t.W
			t.TicksFrame = fb.TicksPerFrame
		}
		p.textures[path] = t
		return t, true
	}
	p.missing[path] = true
	return nil, false
}

// Face indices.
const (
	Down = iota
	Up
	North
	South
	West
	East
)

// FaceTexture describes the texture of one block face.
type FaceTexture struct {
	Tex *Texture
	// Overlay marks a tint-mask texture (grass side): opaque pixels with alpha 0 are not tinted,
	// pixels with alpha 255 are tinted with the biome colour.
	Overlay bool
	Key     string // terrain key, used to decide biome tinting
	Path    string
}

var blockAliases = map[string]string{
	"grass_block":       "grass",
	"sea_lantern":       "seaLantern",
	"iron_chain":        "chain",
	"underwater_torch":  "torch",
	"underwater_tnt":    "tnt",
	"invisible_bedrock": "",
}

// BlockFaces returns the textures of the six faces of a block (Down, Up, North, South, West, East).
func (p *Pack) BlockFaces(short string) ([6]FaceTexture, bool) {
	var out [6]FaceTexture
	name := short
	def, ok := p.blocks[name]
	if !ok {
		if a, has := blockAliases[name]; has {
			name = a
		} else if strings.HasPrefix(name, "hard_") {
			name = strings.TrimPrefix(name, "hard_")
		} else if strings.HasPrefix(name, "colored_torch") {
			name = "torch"
		}
		def, ok = p.blocks[name]
	}
	if !ok {
		// Last resort: a terrain key or texture file named after the block.
		if ft, ok := p.terrainFace(short); ok {
			for i := range out {
				out[i] = ft
			}
			return out, true
		}
		return out, false
	}
	faceKey := func(f string) string {
		if k, ok := def.Textures[f]; ok {
			return k
		}
		switch f {
		case "north", "south", "east", "west":
			if k, ok := def.Textures["side"]; ok {
				return k
			}
		}
		return def.Textures["*"]
	}
	found := false
	for i, f := range []string{"down", "up", "north", "south", "west", "east"} {
		if ft, ok := p.terrainFace(faceKey(f)); ok {
			out[i] = ft
			found = true
		}
	}
	return out, found
}

func (p *Pack) terrainFace(key string) (FaceTexture, bool) {
	if key == "" {
		return FaceTexture{}, false
	}
	list := p.terrain[key]
	if len(list) == 0 {
		if t, ok := p.Texture("textures/blocks/" + key); ok {
			return FaceTexture{Tex: t, Key: key, Path: "textures/blocks/" + key}, true
		}
		return FaceTexture{}, false
	}
	tt := list[0]
	t, ok := p.Texture(tt.Path)
	if !ok {
		return FaceTexture{}, false
	}
	return FaceTexture{Tex: t, Overlay: tt.Overlay != 0, Key: key, Path: tt.Path}, true
}

// ItemTexture returns the icon of an item (e.g. "minecraft:diamond_sword").
func (p *Pack) ItemTexture(name string) (*Texture, bool) {
	short := strings.TrimPrefix(name, "minecraft:")
	for _, k := range []string{short, strings.TrimSuffix(short, "_item")} {
		if paths := p.items[k]; len(paths) > 0 {
			if t, ok := p.Texture(paths[0]); ok {
				return t, true
			}
		}
		if t, ok := p.Texture("textures/items/" + k); ok {
			return t, true
		}
	}
	return nil, false
}

// GrassColour returns the grass tint for a climate (temperature, downfall), from the colormap.
func (p *Pack) GrassColour(temp, rain float32) uint32 {
	return colormap(p.grassMap, temp, rain, 0xff91bd59)
}

// FoliageColour returns the leaves tint for a climate.
func (p *Pack) FoliageColour(temp, rain float32) uint32 {
	return colormap(p.foliageMap, temp, rain, 0xff77ab2f)
}

// WaterColour returns the water colour of a biome by name.
func (p *Pack) WaterColour(biome string) uint32 {
	if c, ok := p.waterColours[biome]; ok {
		return c
	}
	if c, ok := p.waterColours["default"]; ok {
		return c
	}
	return 0xff44aff5
}

func colormap(t *Texture, temp, rain float32, def uint32) uint32 {
	if t == nil {
		return def
	}
	clamp := func(v float32) float32 {
		if v < 0 {
			return 0
		}
		if v > 1 {
			return 1
		}
		return v
	}
	temp = clamp(temp)
	rain = clamp(rain) * temp
	x := int((1 - temp) * float32(t.W-1))
	y := int((1 - rain) * float32(t.H-1))
	c := t.At(x, y)
	// Colormap pixel is RGBA packed; convert to 0xAARRGGBB.
	r, g, b := c&0xff, (c>>8)&0xff, (c>>16)&0xff
	return 0xff000000 | r<<16 | g<<8 | b
}
