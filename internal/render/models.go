package render

import (
	"strings"
	"sync"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
	"github.com/Wyze3306/BedrockReplay/internal/blocks"
)

// Block shape kinds.
const (
	kindInvisible uint8 = iota
	kindCube
	kindCross
	kindBoxes
	kindLiquid
	kindFence
	kindWall
	kindPane
)

// Tint kinds.
const (
	tintNone uint8 = iota
	tintGrass
	tintFoliage
	tintWater
	tintFixed
)

type box struct {
	min, max [3]float32 // in block units (0..1)
}

type faceTex struct {
	tex     *assets.Texture
	overlay bool
	tint    uint8
	fixed   uint32 // for tintFixed (0xAARRGGBB)
}

type blockInfo struct {
	kind     uint8
	faces    [6]faceTex
	boxes    []box
	opaque   bool // full, opaque cube: hides neighbour faces and casts AO
	mode     uint8
	emission uint8
	liquid   uint8 // 1 water, 2 lava
	height   float32
	name     string
	cullSame bool // hide faces between identical blocks (glass, water)
	solidish bool // fences connect to it
}

type blockModels struct {
	pack  *assets.Pack
	pal   *blocks.Palette
	mu    sync.RWMutex
	infos []*blockInfo
}

func newBlockModels(pack *assets.Pack, pal *blocks.Palette) *blockModels {
	return &blockModels{pack: pack, pal: pal, infos: make([]*blockInfo, len(pal.States))}
}

func (m *blockModels) get(i uint32) *blockInfo {
	m.mu.RLock()
	bi := m.infos[i]
	m.mu.RUnlock()
	if bi != nil {
		return bi
	}
	bi = m.build(m.pal.States[i])
	m.mu.Lock()
	m.infos[i] = bi
	m.mu.Unlock()
	return bi
}

var crossNames = []string{"short_grass", "tall_grass", "fern", "large_fern", "deadbush", "dead_bush", "poppy", "dandelion",
	"blue_orchid", "allium", "azure_bluet", "_tulip", "oxeye_daisy", "cornflower", "lily_of_the_valley", "wither_rose",
	"sweet_berry_bush", "reeds", "sugar_cane", "wheat", "carrots", "potatoes", "beetroot", "torchflower", "pitcher_plant", "pitcher_crop",
	"web", "cobweb", "_roots", "nether_sprouts", "seagrass", "kelp*", "hanging_roots", "_sapling", "sunflower", "lilac",
	"rose_bush", "peony", "brown_mushroom", "red_mushroom", "crimson_fungus", "warped_fungus", "bamboo_sapling",
	"cave_vines*", "weeping_vines", "twisting_vines", "open_eyeblossom", "closed_eyeblossom", "bush",
	"firefly_bush", "short_dry_grass", "tall_dry_grass", "pink_petals", "wildflowers", "leaf_litter", "melon_stem", "pumpkin_stem"}

var emitters = map[string]uint8{
	"torch": 14, "lantern": 15, "glowstone": 15, "sea_lantern": 15, "lava": 15, "flowing_lava": 15, "fire": 15,
	"lit_pumpkin": 15, "shroomlight": 15, "end_rod": 14, "beacon": 15, "magma": 3, "glow_lichen": 7, "campfire": 15,
	"soul_campfire": 10, "soul_torch": 10, "soul_lantern": 10, "soul_fire": 10, "redstone_torch": 7, "lit_furnace": 13,
	"lit_blast_furnace": 13, "lit_smoker": 13, "crying_obsidian": 10, "ochre_froglight": 15, "verdant_froglight": 15,
	"pearlescent_froglight": 15, "lit_redstone_lamp": 15, "redstone_lamp": 0, "sea_pickle": 6, "conduit": 15,
	"respawn_anchor": 15, "end_portal": 15, "portal": 11, "jack_o_lantern": 15, "lit_redstone_ore": 9,
	"lit_deepslate_redstone_ore": 9, "glow_berries": 14, "light_block": 15, "copper_torch": 14, "copper_lantern": 15,
	"underwater_torch": 14, "colored_torch_red": 14, "colored_torch_blue": 14, "colored_torch_green": 14, "colored_torch_purple": 14,
}

// hasAny matches a name against patterns: "_x" is a suffix, "x*" a prefix, anything else exact.
func hasAny(s string, list []string) bool {
	for _, x := range list {
		switch {
		case strings.HasPrefix(x, "_"):
			if strings.HasSuffix(s, x) {
				return true
			}
		case strings.HasSuffix(x, "*"):
			if strings.HasPrefix(s, x[:len(x)-1]) {
				return true
			}
		case s == x:
			return true
		}
	}
	return false
}

func (m *blockModels) build(st blocks.State) *blockInfo {
	name := st.Short()
	bi := &blockInfo{kind: kindCube, mode: ModeOpaque, height: 1, name: name}
	bi.emission = emitters[name]
	if strings.HasSuffix(name, "_torch") && bi.emission == 0 {
		bi.emission = 14
	}
	if strings.HasPrefix(name, "lit_") && bi.emission == 0 {
		bi.emission = 12
	}
	if strings.HasSuffix(name, "candle") && st.Int("lit") == 1 {
		bi.emission = uint8(3 * (st.Int("candles") + 1))
	}
	switch {
	case name == "air" || strings.HasSuffix(name, "_air") || name == "barrier" || name == "structure_void" ||
		strings.HasPrefix(name, "light_block") || name == "moving_block" || name == "unknown" || name == "invisible_bedrock" ||
		name == "fire" || name == "soul_fire" || strings.HasPrefix(name, "element_") || name == "end_gateway" ||
		strings.HasSuffix(name, "_sign") || strings.HasSuffix(name, "_banner") || name == "trip_wire" || name == "tripwire":
		bi.kind = kindInvisible
		return bi
	}
	faces, ok := m.pack.BlockFaces(name)
	if !ok {
		// Unknown to the pack (custom block without texture): draw a neutral cube.
		bi.kind = kindCube
		for i := range bi.faces {
			bi.faces[i] = faceTex{tex: fallbackTexture}
		}
		bi.opaque = true
		bi.solidish = true
		return bi
	}
	for i, f := range faces {
		bi.faces[i] = faceTex{tex: f.Tex, overlay: f.Overlay, tint: tintOf(name, f.Path)}
		if bi.faces[i].tex == nil {
			bi.faces[i].tex = fallbackTexture
		}
		switch {
		case strings.Contains(name, "birch_leaves"):
			bi.faces[i].tint, bi.faces[i].fixed = tintFixed, 0xff80a755
		case strings.Contains(name, "spruce_leaves"):
			bi.faces[i].tint, bi.faces[i].fixed = tintFixed, 0xff619961
		case name == "waterlily" || name == "lily_pad":
			bi.faces[i].tint, bi.faces[i].fixed = tintFixed, 0xff208030
		}
	}
	translucent, cutout := false, false
	for _, f := range bi.faces {
		if f.tex.Translucent && !f.overlay {
			translucent = true
		}
		if f.tex.Cutout && !f.overlay {
			cutout = true
		}
	}
	switch {
	case name == "water" || name == "flowing_water":
		bi.kind, bi.liquid, bi.mode, bi.cullSame = kindLiquid, 1, ModeBlend, true
		bi.height = liquidHeight(st)
		for i := range bi.faces {
			bi.faces[i].tint = tintWater
		}
		return bi
	case name == "lava" || name == "flowing_lava":
		bi.kind, bi.liquid, bi.cullSame = kindLiquid, 2, true
		bi.height = liquidHeight(st)
		return bi
	case hasAny(name, crossNames) || strings.HasSuffix(name, "_flower") || strings.HasSuffix(name, "_bush") && !strings.Contains(name, "berry"):
		bi.kind, bi.mode = kindCross, ModeCutout
		if strings.HasPrefix(name, "tall_") || name == "large_fern" || name == "sunflower" || name == "lilac" || name == "rose_bush" || name == "peony" {
			if st.Int("upper_block_bit") == 1 {
				// The top half of double plants uses the "top" texture when the pack has one.
				if top, ok := m.pack.BlockFaces(name + "_top"); ok && top[0].Tex != nil {
					for i := range bi.faces {
						bi.faces[i].tex = top[0].Tex
					}
				}
			}
		}
		return bi
	case strings.HasSuffix(name, "torch"):
		bi.kind, bi.mode = kindBoxes, ModeCutout
		bi.boxes = []box{{[3]float32{7.0 / 16, 0, 7.0 / 16}, [3]float32{9.0 / 16, 10.0 / 16, 9.0 / 16}}}
		return bi
	case strings.HasSuffix(name, "lantern") && !strings.Contains(name, "sea") && !strings.Contains(name, "jack"):
		bi.kind, bi.mode = kindBoxes, ModeCutout
		y0 := float32(0)
		if st.Int("hanging") == 1 {
			y0 = 1.0 / 16
		}
		bi.boxes = []box{{[3]float32{5.0 / 16, y0, 5.0 / 16}, [3]float32{11.0 / 16, y0 + 7.0/16, 11.0 / 16}}}
		return bi
	case strings.Contains(name, "_slab") && !strings.Contains(name, "double"):
		bi.kind = kindBoxes
		bi.solidish = true
		if st.Str("minecraft:vertical_half") == "top" {
			bi.boxes = []box{{[3]float32{0, 0.5, 0}, [3]float32{1, 1, 1}}}
		} else {
			bi.boxes = []box{{[3]float32{0, 0, 0}, [3]float32{1, 0.5, 1}}}
		}
	case strings.HasSuffix(name, "_stairs"):
		bi.kind = kindBoxes
		bi.solidish = true
		bi.boxes = stairBoxes(st.Int("weirdo_direction"), st.Int("upside_down_bit") == 1)
	case strings.HasSuffix(name, "_fence") || name == "fence" || name == "nether_brick_fence":
		bi.kind = kindFence
		bi.solidish = true
	case strings.HasSuffix(name, "_wall") || name == "cobblestone_wall":
		bi.kind = kindWall
		bi.solidish = true
	case strings.HasSuffix(name, "_pane") || name == "iron_bars" || name == "glass_pane":
		bi.kind, bi.mode = kindPane, ModeCutout
		if translucent {
			bi.mode = ModeBlend
		}
		bi.solidish = true
	case strings.HasSuffix(name, "_carpet") || name == "carpet":
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{0, 0, 0}, [3]float32{1, 1.0 / 16, 1}}}
	case name == "snow_layer":
		bi.kind = kindBoxes
		h := float32(st.Int("height")+1) / 8
		bi.boxes = []box{{[3]float32{0, 0, 0}, [3]float32{1, h, 1}}}
	case name == "farmland" || name == "grass_path" || name == "dirt_path":
		bi.kind = kindBoxes
		bi.solidish = true
		bi.boxes = []box{{[3]float32{0, 0, 0}, [3]float32{1, 15.0 / 16, 1}}}
	case name == "cactus":
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{1.0 / 16, 0, 1.0 / 16}, [3]float32{15.0 / 16, 1, 15.0 / 16}}}
	case strings.Contains(name, "chest") && !strings.Contains(name, "plate"):
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{1.0 / 16, 0, 1.0 / 16}, [3]float32{15.0 / 16, 14.0 / 16, 15.0 / 16}}}
	case strings.HasSuffix(name, "_bed") || name == "bed":
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{0, 0, 0}, [3]float32{1, 9.0 / 16, 1}}}
	case strings.HasSuffix(name, "_door"):
		bi.kind, bi.mode = kindBoxes, ModeCutout
		bi.boxes = []box{doorBox(st)}
	case strings.HasSuffix(name, "_trapdoor") || name == "trapdoor":
		bi.kind, bi.mode = kindBoxes, ModeCutout
		bi.boxes = []box{trapdoorBox(st)}
	case strings.HasSuffix(name, "_pressure_plate"):
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{1.0 / 16, 0, 1.0 / 16}, [3]float32{15.0 / 16, 1.0 / 16, 15.0 / 16}}}
	case strings.HasSuffix(name, "_button"):
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{5.0 / 16, 0, 6.0 / 16}, [3]float32{11.0 / 16, 2.0 / 16, 10.0 / 16}}}
	case name == "ladder" || name == "vine" || name == "glow_lichen" || name == "sculk_vein" || name == "resin_clump":
		bi.kind, bi.mode = kindBoxes, ModeCutout
		bi.boxes = []box{{[3]float32{0, 0, 15.0 / 16}, [3]float32{1, 1, 1}}}
	case name == "waterlily" || name == "lily_pad":
		bi.kind, bi.mode = kindBoxes, ModeCutout
		bi.boxes = []box{{[3]float32{0, 0, 0}, [3]float32{1, 1.0 / 64, 1}}}
	case name == "flower_pot":
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{5.0 / 16, 0, 5.0 / 16}, [3]float32{11.0 / 16, 6.0 / 16, 11.0 / 16}}}
	case name == "end_rod" || name == "lightning_rod" || strings.HasSuffix(name, "chain"):
		bi.kind, bi.mode = kindBoxes, ModeCutout
		bi.boxes = []box{{[3]float32{7.0 / 16, 0, 7.0 / 16}, [3]float32{9.0 / 16, 1, 9.0 / 16}}}
	case name == "enchanting_table":
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{0, 0, 0}, [3]float32{1, 12.0 / 16, 1}}}
	case name == "anvil" || strings.HasSuffix(name, "_anvil") || name == "brewing_stand" || name == "cauldron" || name == "hopper" || name == "grindstone" || name == "stonecutter_block" || name == "bell":
		bi.kind = kindBoxes
		bi.boxes = []box{{[3]float32{1.0 / 16, 0, 1.0 / 16}, [3]float32{15.0 / 16, 1, 15.0 / 16}}}
	}
	if bi.kind == kindCube {
		bi.solidish = true
		switch {
		case translucent:
			bi.mode = ModeBlend
			bi.cullSame = true
		case cutout:
			bi.mode = ModeCutout
			bi.cullSame = strings.Contains(name, "glass")
		default:
			bi.opaque = true
		}
		if strings.Contains(name, "leaves") {
			bi.mode = ModeCutout
			bi.opaque = false
		}
	}
	if bi.kind == kindBoxes && translucent {
		bi.mode = ModeBlend
	} else if bi.kind == kindBoxes && cutout && bi.mode == ModeOpaque {
		bi.mode = ModeCutout
	}
	return bi
}

func tintOf(name, path string) uint8 {
	p := strings.ToLower(path)
	switch {
	case strings.Contains(p, "grass_top") || strings.Contains(p, "grass_side") && !strings.Contains(p, "snow") && !strings.Contains(p, "carried"),
		strings.Contains(p, "tallgrass"), strings.Contains(p, "double_plant_grass"), strings.Contains(p, "double_plant_fern"),
		p == "textures/blocks/fern", strings.Contains(p, "reeds"), strings.Contains(p, "short_grass"):
		return tintGrass
	case strings.Contains(p, "leaves") && !strings.Contains(p, "azalea") && !strings.Contains(p, "cherry") && !strings.Contains(p, "pale"),
		strings.Contains(p, "vine") && !strings.Contains(p, "cave_vines") && !strings.Contains(p, "weeping") && !strings.Contains(p, "twisting"):
		return tintFoliage
	case strings.Contains(p, "water"):
		return tintWater
	}
	return tintNone
}

func liquidHeight(st blocks.State) float32 {
	d := st.Int("liquid_depth")
	if d <= 0 {
		return 14.0 / 16
	}
	if d >= 8 {
		return 1
	}
	return float32(8-d) / 9
}

// stairBoxes returns the two boxes of a stair. weirdo_direction: 0 east, 1 west, 2 south, 3 north
// (the side where the step is high).
func stairBoxes(dir int, upside bool) []box {
	base := box{[3]float32{0, 0, 0}, [3]float32{1, 0.5, 1}}
	step := box{[3]float32{0, 0.5, 0}, [3]float32{1, 1, 1}}
	if upside {
		base = box{[3]float32{0, 0.5, 0}, [3]float32{1, 1, 1}}
		step = box{[3]float32{0, 0, 0}, [3]float32{1, 0.5, 1}}
	}
	switch dir {
	case 0:
		step.min[0] = 0.5
	case 1:
		step.max[0] = 0.5
	case 2:
		step.min[2] = 0.5
	case 3:
		step.max[2] = 0.5
	}
	return []box{base, step}
}

func doorBox(st blocks.State) box {
	t := float32(3.0 / 16)
	// direction: 0 east, 1 south, 2 west, 3 north (facing when closed).
	dir := st.Int("direction")
	if st.Int("open_bit") == 1 {
		dir = (dir + 1) % 4
	}
	switch dir {
	case 0:
		return box{[3]float32{0, 0, 0}, [3]float32{t, 1, 1}}
	case 1:
		return box{[3]float32{0, 0, 0}, [3]float32{1, 1, t}}
	case 2:
		return box{[3]float32{1 - t, 0, 0}, [3]float32{1, 1, 1}}
	}
	return box{[3]float32{0, 0, 1 - t}, [3]float32{1, 1, 1}}
}

func trapdoorBox(st blocks.State) box {
	t := float32(3.0 / 16)
	if st.Int("open_bit") == 1 {
		switch st.Int("direction") {
		case 0:
			return box{[3]float32{0, 0, 0}, [3]float32{t, 1, 1}}
		case 1:
			return box{[3]float32{1 - t, 0, 0}, [3]float32{1, 1, 1}}
		case 2:
			return box{[3]float32{0, 0, 0}, [3]float32{1, 1, t}}
		}
		return box{[3]float32{0, 0, 1 - t}, [3]float32{1, 1, 1}}
	}
	if st.Int("upside_down_bit") == 1 {
		return box{[3]float32{0, 1 - t, 0}, [3]float32{1, 1, 1}}
	}
	return box{[3]float32{0, 0, 0}, [3]float32{1, t, 1}}
}

// fallbackTexture is used for blocks the packs do not describe.
var fallbackTexture = func() *assets.Texture {
	t := &assets.Texture{W: 16, H: 16, Pix: make([]uint32, 256), Frames: 1, FrameH: 16}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			c := uint32(0xff8a8a8a)
			if (x/8+y/8)%2 == 0 {
				c = 0xff6e6e6e
			}
			if x == 0 || y == 0 {
				c = 0xff505050
			}
			t.Pix[y*16+x] = c
		}
	}
	return t
}()
