package blocks

import (
	"testing"

	_ "github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/world"
)

// TestSortedPaletteMatchesDragonfly checks that the sorted runtime IDs we compute are the ones a real
// server (Dragonfly) puts in its chunks.
func TestSortedPaletteMatchesDragonfly(t *testing.T) {
	world.DefaultBlockRegistry.Finalize()
	p := NewPalette(false, nil)
	for i := uint32(0); ; i++ {
		b, ok := world.DefaultBlockRegistry.BlockByRuntimeID(i)
		if !ok {
			if int(i) != len(p.States) {
				t.Fatalf("dragonfly has %d states, we have %d", i, len(p.States))
			}
			return
		}
		name, props := b.EncodeBlock()
		if int(i) >= len(p.States) || p.States[i].Name != name || Hash(name, props) != Hash(p.States[i].Name, p.States[i].Props) {
			t.Fatalf("runtime ID %d: dragonfly %s %v, ours %v", i, name, props, p.States[i])
		}
	}
}

func TestHashLookup(t *testing.T) {
	p := NewPalette(true, nil)
	i, ok := p.Lookup(Hash("minecraft:stone", map[string]any{}))
	if !ok || p.States[i].Name != "minecraft:stone" {
		t.Fatalf("hash lookup of stone failed: %v %v", i, ok)
	}
}
