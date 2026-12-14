// Package world rebuilds the game state (blocks, entities, players, time) from recorded packets.
package world

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/Wyze3306/BedrockReplay/internal/blocks"
)

// Sub is a 16×16×16 section. Values are indices into blocks.Palette.States.
type Sub struct {
	pal []uint32
	idx []uint16 // nil when the section holds a single value (pal[0])
}

// At returns the state at local coordinates.
func (s *Sub) At(x, y, z int) uint32 {
	if s.idx == nil {
		return s.pal[0]
	}
	return s.pal[s.idx[x<<8|z<<4|y]]
}

// Set changes the state at local coordinates.
func (s *Sub) Set(x, y, z int, v uint32) {
	pi := -1
	for i, p := range s.pal {
		if p == v {
			pi = i
			break
		}
	}
	if pi < 0 {
		s.pal = append(s.pal, v)
		pi = len(s.pal) - 1
	}
	if s.idx == nil {
		if pi == 0 {
			return
		}
		s.idx = make([]uint16, 4096)
	}
	s.idx[x<<8|z<<4|y] = uint16(pi)
}

// Uniform reports whether the whole section is one state, and which.
func (s *Sub) Uniform() (uint32, bool) {
	if s.idx == nil {
		return s.pal[0], true
	}
	return 0, false
}

// Column is a chunk column.
type Column struct {
	X, Z int32
	// Layers[0] holds the blocks, Layers[1] the second layer (water in waterlogged blocks).
	Layers [2][]*Sub
	Biome  []uint32 // per sub-chunk, the most common biome ID (good enough for tinting)
	// Version counts modifications, so renderers know when to rebuild meshes.
	Version uint64
}

// Dim describes the vertical range of a dimension.
type Dim struct {
	ID         int32
	MinY, MaxY int // inclusive
}

func (d Dim) subs() int { return (d.MaxY - d.MinY + 1) >> 4 }

// Dimension returns the default range of a dimension ID.
func Dimension(id int32) Dim {
	switch id {
	case 1:
		return Dim{ID: 1, MinY: 0, MaxY: 127}
	case 2:
		return Dim{ID: 2, MinY: 0, MaxY: 255}
	}
	return Dim{ID: 0, MinY: -64, MaxY: 319}
}

func newColumn(x, z int32, d Dim) *Column {
	n := d.subs()
	return &Column{X: x, Z: z, Layers: [2][]*Sub{make([]*Sub, n), make([]*Sub, n)}, Biome: make([]uint32, n)}
}

var errShort = errors.New("chunk data too short")

// decodeSubChunk decodes one network-encoded sub-chunk. It returns the sub-chunk index relative to
// the dimension's minimum, or -1 if the payload had no absolute Y.
func decodeSubChunk(buf *bytes.Buffer, pal *blocks.Palette, d Dim) (layers []*Sub, yIndex int, err error) {
	ver, err := buf.ReadByte()
	if err != nil {
		return nil, 0, errShort
	}
	yIndex = -1
	switch ver {
	case 1:
		s, err := decodeStorage(buf, pal, false)
		if err != nil {
			return nil, 0, err
		}
		return []*Sub{s}, -1, nil
	case 8, 9:
		n, err := buf.ReadByte()
		if err != nil {
			return nil, 0, errShort
		}
		if ver == 9 {
			y, err := buf.ReadByte()
			if err != nil {
				return nil, 0, errShort
			}
			yIndex = int(int8(y)) - (d.MinY >> 4)
		}
		for i := 0; i < int(n); i++ {
			s, err := decodeStorage(buf, pal, false)
			if err != nil {
				return nil, 0, err
			}
			layers = append(layers, s)
		}
		return layers, yIndex, nil
	}
	return nil, 0, fmt.Errorf("unknown sub-chunk version %d", ver)
}

// decodeStorage decodes a paletted storage. With biome set, palette values are kept as-is.
func decodeStorage(buf *bytes.Buffer, pal *blocks.Palette, biome bool) (*Sub, error) {
	h, err := buf.ReadByte()
	if err != nil {
		return nil, errShort
	}
	bits := int(h >> 1)
	if bits == 0x7f {
		return nil, nil // "same as previous" (biomes only)
	}
	if bits > 32 {
		return nil, fmt.Errorf("invalid storage bit size %d", bits)
	}
	var words []uint32
	if bits > 0 {
		perWord := 32 / bits
		count := (4096 + perWord - 1) / perWord
		data := buf.Next(count * 4)
		if len(data) != count*4 {
			return nil, errShort
		}
		words = make([]uint32, count)
		for i := range words {
			words[i] = uint32(data[i*4]) | uint32(data[i*4+1])<<8 | uint32(data[i*4+2])<<16 | uint32(data[i*4+3])<<24
		}
	}
	var n int32 = 1
	if bits > 0 {
		if err := protocol.Varint32(buf, &n); err != nil {
			return nil, err
		}
		if n <= 0 || n > 4096 {
			return nil, fmt.Errorf("invalid palette size %d", n)
		}
	}
	values := make([]uint32, n)
	for i := range values {
		var v int32
		if err := protocol.Varint32(buf, &v); err != nil {
			return nil, err
		}
		if biome {
			values[i] = uint32(v)
			continue
		}
		idx, ok := pal.Lookup(uint32(v))
		if !ok {
			idx = unknownState(pal)
		}
		values[i] = idx
	}
	s := &Sub{pal: values}
	if bits == 0 || len(values) == 1 {
		return s, nil
	}
	s.idx = make([]uint16, 4096)
	perWord := 32 / bits
	mask := uint32(1)<<bits - 1
	for i := 0; i < 4096; i++ {
		v := uint16((words[i/perWord] >> (uint(i%perWord) * uint(bits))) & mask)
		if int(v) >= len(values) {
			v = 0
		}
		s.idx[i] = v
	}
	return s, nil
}

func unknownState(pal *blocks.Palette) uint32 {
	if i, ok := pal.Find("minecraft:info_update", map[string]any{}); ok {
		return i
	}
	return pal.Air
}

// isAir reports whether a section holds only air.
func isAir(s *Sub, air uint32) bool {
	if s == nil {
		return true
	}
	v, ok := s.Uniform()
	return ok && v == air
}

// decodeColumn decodes a full LevelChunk payload (non sub-chunk-request mode).
func decodeColumn(c *Column, data []byte, count int, pal *blocks.Palette, d Dim) error {
	buf := bytes.NewBuffer(data)
	n := d.subs()
	for i := 0; i < count; i++ {
		layers, y, err := decodeSubChunk(buf, pal, d)
		if err != nil {
			return err
		}
		if y < 0 {
			y = i
		}
		if y >= n {
			continue
		}
		c.setLayers(y, layers, pal.Air)
	}
	// Biomes: one storage per sub-chunk of the dimension.
	var last *Sub
	for i := 0; i < n && buf.Len() > 0; i++ {
		b, err := decodeStorage(buf, pal, true)
		if err != nil {
			break
		}
		if b == nil {
			b = last
		}
		last = b
		if b != nil {
			c.Biome[i] = dominant(b)
		}
	}
	return nil
}

func (c *Column) setLayers(y int, layers []*Sub, air uint32) {
	c.Layers[0][y], c.Layers[1][y] = nil, nil
	for l := 0; l < len(layers) && l < 2; l++ {
		if !isAir(layers[l], air) {
			c.Layers[l][y] = layers[l]
		}
	}
	c.Version++
}

func dominant(s *Sub) uint32 {
	if s.idx == nil {
		return s.pal[0]
	}
	counts := make([]int, len(s.pal))
	for _, v := range s.idx {
		counts[v]++
	}
	best := 0
	for i, c := range counts {
		if c > counts[best] {
			best = i
		}
	}
	return s.pal[best]
}
