// Package blocks maps the block runtime IDs found in network chunks to block states (name + properties).
//
// Bedrock servers use one of two numbering schemes, announced in StartGame:
//   - network ID hashes: the ID is an FNV-1a hash of the state, so it does not depend on the palette;
//   - sorted runtime IDs: the ID is the index in the full palette, sorted by FNV-1 64 hash of the block name.
//
// The vanilla palette (block_states.nbt) comes from Dragonfly (MIT licence) and matches the protocol
// version of this build.
package blocks

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

//go:embed data/block_states.nbt
var vanillaStates []byte

// State is a block state.
type State struct {
	Name  string // with namespace, e.g. "minecraft:oak_log"
	Props map[string]any
}

// Short returns the name without "minecraft:".
func (s State) Short() string { return strings.TrimPrefix(s.Name, "minecraft:") }

// String returns e.g. "oak_log[pillar_axis=y]".
func (s State) String() string {
	if len(s.Props) == 0 {
		return s.Short()
	}
	keys := make([]string, 0, len(s.Props))
	for k := range s.Props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%v", k, s.Props[k])
	}
	return s.Short() + "[" + strings.Join(parts, ",") + "]"
}

// Str returns a string property, or "".
func (s State) Str(k string) string {
	v, _ := s.Props[k].(string)
	return v
}

// Int returns an integer/byte/bool property, or -1.
func (s State) Int(k string) int {
	switch v := s.Props[k].(type) {
	case int32:
		return int(v)
	case uint8:
		return int(v)
	case int8:
		return int(v)
	case int16:
		return int(v)
	case bool:
		if v {
			return 1
		}
		return 0
	}
	return -1
}

// Palette resolves runtime IDs.
type Palette struct {
	States []State
	hashes bool
	byHash map[uint32]uint32
	Air    uint32 // index of minecraft:air in States
}

// NewPalette builds the palette used by a server, from the StartGame settings.
func NewPalette(useHashes bool, custom []protocol.BlockEntry) *Palette {
	var states []State
	seen := map[string]bool{}
	dec := nbt.NewDecoder(bytes.NewBuffer(vanillaStates))
	for {
		var s struct {
			Name    string         `nbt:"name"`
			Props   map[string]any `nbt:"states"`
			Version int32          `nbt:"version"`
		}
		if err := dec.Decode(&s); err != nil {
			break
		}
		if s.Props == nil {
			s.Props = map[string]any{}
		}
		states = append(states, State{Name: s.Name, Props: s.Props})
		seen[s.Name] = true
	}
	for _, c := range custom {
		if seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		states = append(states, customStates(c)...)
	}
	p := &Palette{hashes: useHashes}
	if !useHashes {
		sort.SliceStable(states, func(i, j int) bool { return fnv164(states[i].Name) < fnv164(states[j].Name) })
	}
	p.States = states
	p.byHash = make(map[uint32]uint32, len(states))
	for i, s := range states {
		p.byHash[Hash(s.Name, s.Props)] = uint32(i)
		if s.Name == "minecraft:air" {
			p.Air = uint32(i)
		}
	}
	return p
}

// Lookup returns the index in States of a runtime ID.
func (p *Palette) Lookup(rid uint32) (uint32, bool) {
	if p.hashes {
		i, ok := p.byHash[rid]
		return i, ok
	}
	if int(rid) < len(p.States) {
		return rid, true
	}
	return 0, false
}

// Find returns the index of a state by name and properties.
func (p *Palette) Find(name string, props map[string]any) (uint32, bool) {
	i, ok := p.byHash[Hash(name, props)]
	return i, ok
}

func fnv164(s string) uint64 {
	h := fnv.New64()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// Hash computes the network block hash of a state (FNV-1a 32 of its canonical little-endian NBT).
func Hash(name string, props map[string]any) uint32 {
	if name == "minecraft:unknown" {
		return 0xfffffffe
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b []byte
	str := func(s string) {
		b = binary.LittleEndian.AppendUint16(b, uint16(len(s)))
		b = append(b, s...)
	}
	b = append(b, 10, 0, 0, 8)
	str("name")
	str(name)
	b = append(b, 10)
	str("states")
	for _, k := range keys {
		switch v := props[k].(type) {
		case string:
			b = append(b, 8)
			str(k)
			str(v)
		case uint8:
			b = append(b, 1)
			str(k)
			b = append(b, v)
		case int8:
			b = append(b, 1)
			str(k)
			b = append(b, byte(v))
		case bool:
			b = append(b, 1)
			str(k)
			if v {
				b = append(b, 1)
			} else {
				b = append(b, 0)
			}
		case int16:
			b = append(b, 2)
			str(k)
			b = binary.LittleEndian.AppendUint16(b, uint16(v))
		case int32:
			b = append(b, 3)
			str(k)
			b = binary.LittleEndian.AppendUint32(b, uint32(v))
		}
	}
	b = append(b, 0, 0)
	h := fnv.New32a()
	_, _ = h.Write(b)
	return h.Sum32()
}

// customStates expands the permutations of a custom block's properties.
func customStates(c protocol.BlockEntry) []State {
	type prop struct {
		name string
		vals []any
	}
	var props []prop
	if list, ok := c.Properties["properties"].([]any); ok {
		for _, e := range list {
			m, ok := e.(map[string]any)
			if !ok {
				continue
			}
			name, _ := m["name"].(string)
			vals, _ := m["enum"].([]any)
			if name != "" && len(vals) > 0 {
				props = append(props, prop{name, vals})
			}
		}
	}
	out := []State{{Name: c.Name, Props: map[string]any{}}}
	for _, p := range props {
		var next []State
		for _, s := range out {
			for _, v := range p.vals {
				m := make(map[string]any, len(s.Props)+1)
				for k, x := range s.Props {
					m[k] = x
				}
				m[p.name] = v
				next = append(next, State{Name: s.Name, Props: m})
			}
		}
		out = next
	}
	return out
}
