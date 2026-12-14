// Command server is a local Dragonfly test server with a hand-built scene (house, trees, pond, path,
// coloured blocks), used to produce real recordings without an online server.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"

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
	w.SetTime(5000)
	spawn := w.Spawn()
	// Keep the scene's chunks loaded: without saving, unloaded chunks would be regenerated empty.
	loader := world.NewLoader(4, w, world.NopViewer{})
	_ = w.Do(func(tx *world.Tx) {
		loader.Move(tx, spawn.Vec3Centre())
		loader.Load(tx, 81)
		gy := buildScene(tx, spawn)
		w.SetSpawn(cube.Pos{spawn.X(), gy + 1, spawn.Z() - 4})
	}).Wait(context.Background())
	log.Info("scene built", "spawn", spawn)

	srv.Listen()
	for p := range srv.Accept() {
		log.Info("player joined", "name", p.Name())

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

func buildScene(tx *world.Tx, spawn cube.Pos) int {
	// Find the ground surface at spawn.
	gy := spawn.Y()
	for gy > tx.Range().Min() && tx.Block(cube.Pos{spawn.X(), gy, spawn.Z()}) == (block.Air{}) {
		gy--
	}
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
