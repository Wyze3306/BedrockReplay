// Package decode turns raw recorded packets back into gophertunnel packets.
package decode

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/Wyze3306/BedrockReplay/internal/recfile"
)

// Event is a decoded record.
type Event struct {
	Time   time.Duration
	Kind   recfile.Kind
	Packet packet.Packet // nil for non-packet records or packets that failed to decode
	Raw    recfile.Record
	Err    error
}

// Decoder decodes records in order. It tracks the shield item ID, which the protocol needs to read
// item stacks.
type Decoder struct {
	server, client packet.Pool
	shieldID       int32
	// Skip lists packet IDs that should not be decoded (left as nil Packet), to save time.
	Skip map[uint32]bool
}

// New returns a Decoder.
func New() *Decoder {
	return &Decoder{server: packet.NewServerPool(), client: packet.NewClientPool(), Skip: map[uint32]bool{}}
}

// Decode decodes one record.
func (d *Decoder) Decode(rec recfile.Record) (ev Event) {
	ev = Event{Time: rec.Time, Kind: rec.Kind, Raw: rec}
	var pool packet.Pool
	switch rec.Kind {
	case recfile.KindClientbound:
		pool = d.server
	case recfile.KindServerbound:
		pool = d.client
	default:
		return ev
	}
	if d.Skip[rec.PacketID] {
		return ev
	}
	f, ok := pool[rec.PacketID]
	if !ok {
		ev.Packet = &packet.Unknown{PacketID: rec.PacketID, Payload: rec.Payload}
		return ev
	}
	pk := f()
	defer func() {
		if r := recover(); r != nil {
			ev.Packet = nil
			ev.Err = fmt.Errorf("decode %T: %v", pk, r)
		}
	}()
	buf := bytes.NewBuffer(rec.Payload)
	pk.Marshal(protocol.NewReader(buf, d.shieldID, false))
	ev.Packet = pk
	if reg, ok := pk.(*packet.ItemRegistry); ok {
		for _, it := range reg.Items {
			if it.Name == "minecraft:shield" {
				d.shieldID = int32(it.RuntimeID)
			}
		}
	}
	return ev
}

// ReadFile decodes a whole recording file and calls fn for each event. fn may return false to stop.
func ReadFile(path string, d *Decoder, fn func(Event) bool) (recfile.Meta, error) {
	f, err := os.Open(path)
	if err != nil {
		return recfile.Meta{}, err
	}
	defer f.Close()
	r, err := recfile.Open(f)
	if err != nil {
		return recfile.Meta{}, err
	}
	defer r.Close()
	for {
		rec, err := r.Next()
		if err == io.EOF {
			return r.Meta, nil
		}
		if err != nil {
			return r.Meta, err
		}
		if !fn(d.Decode(rec)) {
			return r.Meta, nil
		}
	}
}
