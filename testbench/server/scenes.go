package main

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/df-mc/dragonfly/server"
	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/world"
)

// setter places a block relative to the scene origin.
type setter func(x, y, z int, b world.Block)

// buildArena builds a circular PvP arena: patterned floor, team colours, walls with lanterns,
// pillars, a spectator stand and some trees outside.
func buildArena(set setter) {
	const r = 14
	stoneBricks := block.StoneBricks{Type: block.NormalStoneBricks()}
	for x := -r - 3; x <= r+3; x++ {
		for z := -r - 3; z <= r+3; z++ {
			d := math.Hypot(float64(x), float64(z))
			switch {
			case d <= 2.5:
				set(x, 0, z, block.Quartz{Smooth: true})
			case d <= 3.5:
				set(x, 0, z, block.Gold{})
			case d <= r-1:
				ring := int(d) % 4
				var b world.Block = block.Stone{Smooth: true}
				if ring == 0 {
					b = block.Andesite{Polished: true}
				}
				// Team halves with a stripe of colour.
				if int(d) == 7 || int(d) == 8 {
					if x < 0 {
						b = block.Concrete{Colour: item.ColourRed()}
					} else if x > 0 {
						b = block.Concrete{Colour: item.ColourBlue()}
					} else {
						b = block.Quartz{Smooth: true}
					}
				}
				set(x, 0, z, b)
			case d <= r+1:
				set(x, 0, z, stoneBricks)
				for y := 1; y <= 3; y++ {
					set(x, y, z, stoneBricks)
				}
				// Crenellations.
				a := math.Atan2(float64(z), float64(x))
				if int(math.Floor((a+math.Pi)*12/math.Pi))%2 == 0 {
					set(x, 4, z, block.StoneBricks{Type: block.MossyStoneBricks()})
				}
			}
		}
	}
	// Pillars with lights.
	for i := 0; i < 8; i++ {
		a := float64(i) * math.Pi / 4
		px, pz := int(math.Round(math.Cos(a)*(r-2))), int(math.Round(math.Sin(a)*(r-2)))
		for y := 1; y <= 5; y++ {
			set(px, y, pz, block.QuartzPillar{Axis: cube.Y})
		}
		set(px, 6, pz, block.SeaLantern{})
		set(px, 7, pz, block.Lantern{})
	}
	// Lanterns on the wall.
	for i := 0; i < 24; i++ {
		a := float64(i) * math.Pi / 12
		set(int(math.Round(math.Cos(a)*(r+0.5))), 5, int(math.Round(math.Sin(a)*(r+0.5))), block.Lantern{})
	}
	// Spectator stand on the north side.
	for tier := 0; tier < 4; tier++ {
		for x := -8; x <= 8; x++ {
			z := -r - 3 - tier
			for y := 0; y <= tier+3; y++ {
				set(x, y, z, stoneBricks)
			}
			set(x, tier+4, z, block.Stairs{Block: block.Planks{Wood: block.DarkOakWood()}, Facing: cube.South})
		}
	}
	// Trees and grass outside.
	for _, t := range [][2]int{{-22, 4}, {21, -6}, {19, 12}, {-18, 16}, {4, 23}, {-12, -26}, {14, -24}} {
		tree(set, t[0], t[1])
	}
	for i := 0; i < 80; i++ {
		x, z := (i*37)%61-30, (i*53)%61-30
		if math.Hypot(float64(x), float64(z)) < r+4 {
			continue
		}
		if i%4 == 0 {
			set(x, 1, z, block.Flower{Type: block.Cornflower()})
		} else {
			set(x, 1, z, block.ShortGrass{})
		}
	}
}

// buildTNTHouse builds a wooden house with TNT hidden under the floor; it returns the TNT positions.
func buildTNTHouse(set setter) [][3]int {
	var tnt [][3]int
	hx, hz := -4, -4
	for x := 0; x <= 8; x++ {
		for z := 0; z <= 8; z++ {
			set(hx+x, -1, hz+z, block.TNT{})
			tnt = append(tnt, [3]int{hx + x, -1, hz + z})
			set(hx+x, 0, hz+z, block.Planks{Wood: block.SpruceWood()})
			for y := 1; y <= 4; y++ {
				edgeX, edgeZ := x == 0 || x == 8, z == 0 || z == 8
				switch {
				case edgeX && edgeZ:
					set(hx+x, y, hz+z, block.Log{Wood: block.SpruceWood(), Axis: cube.Y})
				case edgeX || edgeZ:
					if y == 2 && (x == 2 || x == 6 || z == 2 || z == 6) {
						set(hx+x, y, hz+z, block.Glass{})
					} else {
						set(hx+x, y, hz+z, block.Planks{Wood: block.OakWood()})
					}
				}
			}
		}
	}
	set(hx+4, 1, hz, block.Air{})
	set(hx+4, 2, hz, block.Air{})
	for i := 0; i <= 4; i++ {
		for x := -1 + i; x <= 9-i; x++ {
			for z := -1 + i; z <= 9-i; z++ {
				if x == -1+i || x == 9-i || z == -1+i || z == 9-i {
					set(hx+x, 5+i, hz+z, block.Bricks{})
				}
			}
		}
	}
	set(hx+4, 3, hz+1, block.Torch{Facing: cube.FaceDown})
	set(hx+2, 1, hz+6, block.CraftingTable{})
	set(hx+6, 1, hz+6, block.NewChest())
	// A garden around it.
	for _, t := range [][2]int{{-12, 8}, {10, 9}, {-11, -9}, {12, -7}} {
		tree(set, t[0], t[1])
	}
	for x := -1; x <= 1; x++ {
		for z := -16; z < -4; z++ {
			set(x, 0, z, block.DirtPath{})
		}
	}
	return tnt
}

// buildPlan is a structure placed block by block over time ("satisfying build" timelapse).
type placement struct {
	pos cube.Pos
	b   world.Block
}

// castlePlan returns the blocks of a castle tower with walls, in the order they should appear:
// from the bottom up, turning around the centre, so the build grows like a spiral.
func castlePlan(ox, gy, oz int) []placement {
	var out []placement
	add := func(x, y, z int, b world.Block) {
		out = append(out, placement{cube.Pos{ox + x, gy + y, oz + z}, b})
	}
	stone := block.StoneBricks{Type: block.NormalStoneBricks()}
	mossy := block.StoneBricks{Type: block.MossyStoneBricks()}
	deep := block.DeepslateBricks{}
	// Courtyard floor.
	for x := -9; x <= 9; x++ {
		for z := -9; z <= 9; z++ {
			if (x+z)%3 == 0 {
				add(x, 0, z, mossy)
			} else {
				add(x, 0, z, block.Andesite{Polished: true})
			}
		}
	}
	// Outer walls with corner towers.
	for x := -9; x <= 9; x++ {
		for z := -9; z <= 9; z++ {
			edge := x == -9 || x == 9 || z == -9 || z == 9
			corner := (x <= -7 || x >= 7) && (z <= -7 || z >= 7)
			if !edge && !corner {
				continue
			}
			h := 4
			if corner {
				h = 7
			}
			for y := 1; y <= h; y++ {
				var b world.Block = stone
				if (x*7+y*3+z*5)%5 == 0 {
					b = mossy
				}
				add(x, y, z, b)
			}
			if (x+z)%2 == 0 {
				add(x, h+1, z, deep)
			}
		}
	}
	// Gate.
	for y := 1; y <= 3; y++ {
		for x := -1; x <= 1; x++ {
			add(x, y, -9, block.Air{})
		}
	}
	// Central keep: round tower.
	for y := 1; y <= 16; y++ {
		for x := -4; x <= 4; x++ {
			for z := -4; z <= 4; z++ {
				d := math.Hypot(float64(x), float64(z))
				if d > 4.4 || d < 3.4 {
					continue
				}
				var b world.Block = stone
				if y%5 == 0 {
					b = deep
				}
				if y%4 == 2 && (x == 0 || z == 0) {
					b = block.Glass{}
				}
				add(x, y, z, b)
			}
		}
	}
	// Roof cone.
	for i := 0; i <= 6; i++ {
		rr := 5.5 - float64(i)*0.85
		for x := -6; x <= 6; x++ {
			for z := -6; z <= 6; z++ {
				d := math.Hypot(float64(x), float64(z))
				if d <= rr && d > rr-1.3 {
					add(x, 17+i, z, block.Terracotta{})
				}
			}
		}
	}
	add(0, 24, 0, block.Gold{})
	add(0, 25, 0, block.Lantern{})
	// Torches and lanterns.
	for _, p := range [][2]int{{-9, -9}, {9, -9}, {-9, 9}, {9, 9}} {
		add(p[0], 9, p[1], block.Lantern{})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].pos, out[j].pos
		if a.Y() != b.Y() {
			return a.Y() < b.Y()
		}
		aa := math.Atan2(float64(a.Z()-oz), float64(a.X()-ox))
		ab := math.Atan2(float64(b.Z()-oz), float64(b.X()-ox))
		return aa < ab
	})
	return out
}

// Kits give equipment by player name, e.g. "Hero:diamond,Bot1:leather".
func parseKits(s string) map[string]string {
	m := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		if k, v, ok := strings.Cut(kv, ":"); ok {
			m[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return m
}

func giveKit(p *player.Player, kit string) {
	var (
		tier  item.ArmourTier
		sword item.ToolTier
	)
	switch kit {
	case "netherite":
		tier, sword = item.ArmourTierNetherite{}, item.ToolTierNetherite
	case "diamond":
		tier, sword = item.ArmourTierDiamond{}, item.ToolTierDiamond
	case "iron":
		tier, sword = item.ArmourTierIron{}, item.ToolTierIron
	case "gold":
		tier, sword = item.ArmourTierGold{}, item.ToolTierGold
	case "leather":
		tier, sword = item.ArmourTierLeather{}, item.ToolTierWood
	case "chain":
		tier, sword = item.ArmourTierChain{}, item.ToolTierStone
	default:
		return
	}
	p.Armour().Set(
		item.NewStack(item.Helmet{Tier: tier}, 1),
		item.NewStack(item.Chestplate{Tier: tier}, 1),
		item.NewStack(item.Leggings{Tier: tier}, 1),
		item.NewStack(item.Boots{Tier: tier}, 1),
	)
	_ = p.Inventory().SetItem(0, item.NewStack(item.Sword{Tier: sword}, 1))
	p.SetHeldItems(item.NewStack(item.Sword{Tier: sword}, 1), item.Stack{})
}

// deathHandler broadcasts kill messages like a PvP server.
type deathHandler struct {
	player.NopHandler
	srv *server.Server
}

func (h deathHandler) HandleDeath(p *player.Player, src world.DamageSource, _ *bool) {
	msg := "§c" + p.Name() + " §7est mort"
	switch s := src.(type) {
	case entity.AttackDamageSource:
		if k, ok := s.Attacker.(*player.Player); ok {
			msg = "§c" + p.Name() + " §7a été éliminé par §a" + k.Name()
		}
	case entity.ExplosionDamageSource:
		msg = "§c" + p.Name() + " §7a explosé"
	}
	for o := range h.srv.Players(p.Tx()) {
		o.Message(msg)
	}
}

// startBuild places a plan progressively over d.
func startBuild(w *world.World, plan []placement, d time.Duration) {
	perTick := int(math.Ceil(float64(len(plan)) / (d.Seconds() * 20)))
	go func() {
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		for i := 0; i < len(plan); i += perTick {
			<-t.C
			chunk := plan[i:min(i+perTick, len(plan))]
			w.Do(func(tx *world.Tx) {
				for _, p := range chunk {
					tx.SetBlock(p.pos, p.b, nil)
				}
			})
		}
	}()
}

// igniteTNT lights the TNT at the given positions, one after another.
func igniteTNT(w *world.World, pos []cube.Pos, gap time.Duration) {
	go func() {
		for _, p := range pos {
			w.Do(func(tx *world.Tx) {
				if t, ok := tx.Block(p).(block.TNT); ok {
					t.Ignite(p, tx, nil)
				}
			})
			time.Sleep(gap)
		}
	}()
}
