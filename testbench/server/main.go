// Command server is a local Dragonfly test server with a hand-built scene (house, trees, pond, path,
// coloured blocks), used to produce real recordings without an online server.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/df-mc/dragonfly/server"
	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:19140", "RakNet address")
	scene := flag.String("scene", "bench", "scene: bench, arena, build, tnt")
	kits := flag.String("kits", "", "equipment by player, e.g. Hero:netherite,Bot1:leather")
	tod := flag.Int("time", 5000, "time of day (ticks: 1000 morning, 6000 noon, 12500 sunset, 18000 night)")
	waitFor := flag.Int("wait", 1, "start the scenario when this many players have joined")
	delay := flag.Duration("delay", 3*time.Second, "delay between the start and the scenario event")
	buildTime := flag.Duration("build-time", 20*time.Second, "build scene: duration of the build")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	uc := server.DefaultConfig()
	uc.Server.AuthEnabled = false
	uc.Server.Name = "mcreplay test bench"
	uc.World.SaveData = false
	uc.Players.SaveData = false
	conf, err := uc.Config(log)
	if err != nil {
		panic(err)
	}
	conf.Listeners = []func(server.Config) (server.Listener, error){
		func(c server.Config) (server.Listener, error) {
			l, err := minecraft.ListenConfig{
				StatusProvider:         c.StatusProvider,
				AuthenticationDisabled: true,
				ResourcePacks:          c.Resources,
			}.Listen("raknet", *addr)
			if err != nil {
				return nil, err
			}
			return rakListener{l}, nil
		},
	}
	srv := conf.New()
	srv.CloseOnProgramEnd()

	w := srv.World()
	w.StopTime()
	w.SetTime(*tod)
	spawn := w.Spawn()
	// Keep the scene's chunks loaded: without saving, unloaded chunks would be regenerated empty.
	loader := world.NewLoader(4, w, world.NopViewer{})
	var (
		gy   int
		tnt  [][3]int
		plan []placement
	)
	_ = w.Do(func(tx *world.Tx) {
		loader.Move(tx, spawn.Vec3Centre())
		loader.Load(tx, 81)
		gy = ground(tx, spawn)
		set := func(x, y, z int, b world.Block) { tx.SetBlock(cube.Pos{spawn.X() + x, gy + y, spawn.Z() + z}, b, nil) }
		switch *scene {
		case "arena":
			buildArena(set)
			w.SetSpawn(cube.Pos{spawn.X(), gy + 1, spawn.Z() - 8})
		case "tnt":
			tnt = buildTNTHouse(set)
			w.SetSpawn(cube.Pos{spawn.X(), gy + 1, spawn.Z() - 12})
		case "build":
			plan = castlePlan(spawn.X(), gy, spawn.Z())
			w.SetSpawn(cube.Pos{spawn.X(), gy + 1, spawn.Z() - 16})
		default:
			buildScene(tx, spawn)
			w.SetSpawn(cube.Pos{spawn.X(), gy + 1, spawn.Z() - 4})
		}
	}).Wait(context.Background())
	log.Info("scene built", "scene", *scene, "spawn", spawn)

	kitOf := parseKits(*kits)
	joined := 0
	srv.Listen()
	for p := range srv.Accept() {
		log.Info("player joined", "name", p.Name())
		p.Handle(deathHandler{srv: srv})
		giveKit(p, kitOf[strings.ToLower(p.Name())])
		joined++
		if joined != *waitFor {
			continue
		}
		switch *scene {
		case "build":
			time.AfterFunc(*delay, func() { startBuild(w, plan, *buildTime) })
		case "tnt":
			var pos []cube.Pos
			for _, t := range tnt {
				pos = append(pos, cube.Pos{spawn.X() + t[0], gy + t[1], spawn.Z() + t[2]})
			}
			// Light a few in the middle: the explosions chain to the rest.
			sort.Slice(pos, func(i, j int) bool {
				return pos[i].Vec3().Sub(spawn.Vec3()).Len() < pos[j].Vec3().Sub(spawn.Vec3()).Len()
			})
			time.AfterFunc(*delay, func() { igniteTNT(w, pos[:3], 150*time.Millisecond) })
		}
	}
}

type rakListener struct{ *minecraft.Listener }

func (l rakListener) Accept() (session.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return c.(session.Conn), nil
}

func (l rakListener) Disconnect(conn session.Conn, reason string) error {
	return l.Listener.Disconnect(conn.(*minecraft.Conn), reason)
}

// ground returns the height of the surface at spawn.
func ground(tx *world.Tx, spawn cube.Pos) int {
	gy := spawn.Y()
	for gy > tx.Range().Min() && tx.Block(cube.Pos{spawn.X(), gy, spawn.Z()}) == (block.Air{}) {
		gy--
	}
	return gy
}

func buildScene(tx *world.Tx, spawn cube.Pos) int {
	gy := ground(tx, spawn)
	ox, oz := spawn.X(), spawn.Z()
	set := func(x, y, z int, b world.Block) { tx.SetBlock(cube.Pos{ox + x, gy + y, oz + z}, b, nil) }

	// Stone path along X.
	for x := -20; x <= 20; x++ {
		for z := -1; z <= 1; z++ {
			set(x, 0, z, block.Gravel{})
		}
	}
	// House: cobblestone floor, oak planks walls with log corners, glass windows, red wool roof.
	hx, hz := 4, 4
	for x := 0; x <= 6; x++ {
		for z := 0; z <= 6; z++ {
			set(hx+x, 0, hz+z, block.Cobblestone{})
			for y := 1; y <= 4; y++ {
				edgeX, edgeZ := x == 0 || x == 6, z == 0 || z == 6
				switch {
				case edgeX && edgeZ:
					set(hx+x, y, hz+z, block.Log{Wood: block.OakWood(), Axis: cube.Y})
				case edgeX || edgeZ:
					if y == 2 && (x == 3 || z == 3) {
						set(hx+x, y, hz+z, block.Glass{})
					} else {
						set(hx+x, y, hz+z, block.Planks{Wood: block.OakWood()})
					}
				}
			}
		}
	}
	// Door opening facing the path.
	set(hx+3, 1, hz, block.Air{})
	set(hx+3, 2, hz, block.Air{})
	for i := 0; i <= 3; i++ {
		for x := -1 + i; x <= 7-i; x++ {
			for z := -1 + i; z <= 7-i; z++ {
				if x == -1+i || x == 7-i || z == -1+i || z == 7-i {
					set(hx+x, 5+i, hz+z, block.Wool{Colour: item.ColourRed()})
				}
			}
		}
	}
	set(hx+3, 3, hz+1, block.Torch{Facing: cube.FaceDown})

	// Trees.
	for _, t := range [][2]int{{-8, 6}, {-12, -7}, {12, -8}, {-4, -10}} {
		tree(set, t[0], t[1])
	}
	// Pond.
	for x := -10; x <= -4; x++ {
		for z := -6; z <= -3; z++ {
			set(x, 0, z, block.Water{Still: true, Depth: 8})
			set(x, -1, z, block.Sand{})
		}
	}
	// A colourful wall to check textures and colours.
	colours := item.Colours()
	for i, c := range colours {
		set(-6+i, 1, 10, block.Wool{Colour: c})
		set(-6+i, 2, 10, block.Concrete{Colour: c})
	}
	// Flowers and grass.
	for i := 0; i < 30; i++ {
		x, z := (i*7)%23-11, (i*11)%17+2
		if x > 2 && x < 12 && z > 2 && z < 12 {
			continue
		}
		if i%3 == 0 {
			set(x, 1, z, block.Flower{Type: block.Poppy()})
		} else {
			set(x, 1, z, block.ShortGrass{})
		}
	}
	// Stairs, slabs and a fence to exercise non-cube shapes.
	set(0, 1, 6, block.Stairs{Block: block.Planks{Wood: block.OakWood()}, Facing: cube.North})
	set(1, 1, 6, block.Slab{Block: block.Planks{Wood: block.OakWood()}})
	for x := -3; x <= 0; x++ {
		set(x, 1, 3, block.WoodFence{Wood: block.OakWood()})
	}
	set(2, 1, -4, block.Lantern{})
	return gy
}

func tree(set func(x, y, z int, b world.Block), x, z int) {
	for y := 1; y <= 5; y++ {
		set(x, y, z, block.Log{Wood: block.OakWood(), Axis: cube.Y})
	}
	for dy := 3; dy <= 6; dy++ {
		r := 2
		if dy >= 5 {
			r = 1
		}
		for dx := -r; dx <= r; dx++ {
			for dz := -r; dz <= r; dz++ {
				if dx == 0 && dz == 0 && dy <= 5 {
					continue
				}
				if r == 2 && (dx == -2 || dx == 2) && (dz == -2 || dz == 2) {
					continue
				}
				set(x+dx, dy, z+dz, block.Leaves{Type: block.OakLeaves(), Persistent: true})
			}
		}
	}
}
