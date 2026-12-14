package world

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/Wyze3306/BedrockReplay/internal/blocks"
)

// TestDecodeSubChunk encodes a v9 sub-chunk the way servers do (1 bit per block, stone in a
// checkerboard over air) and decodes it back.
func TestDecodeSubChunk(t *testing.T) {
	pal := blocks.NewPalette(false, nil)
	stone, ok := pal.Find("minecraft:stone", nil)
	if !ok {
		t.Fatal("no stone")
	}
	var buf bytes.Buffer
	buf.Write([]byte{9, 1, 0xfe}) // version, layers, y index -2 (y -32..-17)
	buf.WriteByte(1<<1 | 1)       // 1 bit per block, runtime IDs
	words := make([]uint32, 128)
	for i := 0; i < 4096; i++ {
		x, z, y := i>>8, (i>>4)&15, i&15
		if (x+y+z)%2 == 0 {
			words[i/32] |= 1 << (i % 32)
		}
	}
	for _, w := range words {
		binary.Write(&buf, binary.LittleEndian, w)
	}
	protocol.WriteVarint32(&buf, 2)
	protocol.WriteVarint32(&buf, int32(pal.Air))
	protocol.WriteVarint32(&buf, int32(stone))

	layers, y, err := decodeSubChunk(&buf, pal, Dimension(0))
	if err != nil {
		t.Fatal(err)
	}
	if y != 2 { // index from the bottom of the overworld (-64 → 0)
		t.Fatalf("y index %d", y)
	}
	s := layers[0]
	for _, p := range [][3]int{{0, 0, 0}, {1, 0, 0}, {3, 5, 7}, {15, 15, 14}} {
		want := pal.Air
		if (p[0]+p[1]+p[2])%2 == 0 {
			want = stone
		}
		if got := s.At(p[0], p[1], p[2]); got != want {
			t.Errorf("block %v: got %d want %d", p, got, want)
		}
	}
}

func TestTranslate(t *testing.T) {
	if got := translate("§r§e%multiplayer.player.joined§r", []string{"Steve"}); got != "§r§eSteve a rejoint la partie§r" {
		t.Fatal(got)
	}
	if got := translate("hello", nil); got != "hello" {
		t.Fatal(got)
	}
}
