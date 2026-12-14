package world

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/Wyze3306/BedrockReplay/internal/decode"
	"github.com/Wyze3306/BedrockReplay/internal/recfile"
)

// Pack is a resource pack stored in a recording.
type Pack struct {
	Header recfile.PackHeader
	Zip    []byte
}

// Replayer plays a recording forward in time and keeps a State up to date.
type Replayer struct {
	Path     string
	Meta     recfile.Meta
	Duration time.Duration
	Markers  []Marker
	Packs    []Pack
	State    *State

	f       *os.File
	r       *recfile.Reader
	dec     *decode.Decoder
	pending *recfile.Record
	done    bool
}

// Open scans a recording (duration, markers, packs) and returns a Replayer at time 0.
func Open(path string) (*Replayer, error) {
	rp := &Replayer{Path: path}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r, err := recfile.Open(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	rp.Meta = r.Meta
	for {
		rec, err := r.Next()
		if err != nil {
			break
		}
		rp.Duration = rec.Time
		switch rec.Kind {
		case recfile.KindMarker:
			rp.Markers = append(rp.Markers, Marker{Time: rec.Time, Label: string(rec.Payload)})
		case recfile.KindResourcePack:
			if i := bytes.IndexByte(rec.Payload, 0); i > 0 {
				var h recfile.PackHeader
				if json.Unmarshal(rec.Payload[:i], &h) == nil {
					rp.Packs = append(rp.Packs, Pack{Header: h, Zip: rec.Payload[i+1:]})
				}
			}
		}
	}
	r.Close()
	f.Close()
	return rp, rp.Rewind()
}

// Rewind goes back to the start of the recording with an empty state.
func (rp *Replayer) Rewind() error {
	rp.Close()
	f, err := os.Open(rp.Path)
	if err != nil {
		return err
	}
	r, err := recfile.Open(f)
	if err != nil {
		f.Close()
		return err
	}
	rp.f, rp.r, rp.dec, rp.pending, rp.done = f, r, decode.New(), nil, false
	// Packets that the replay never needs: skip decoding them (they are large).
	for _, id := range skipIDs {
		rp.dec.Skip[id] = true
	}
	rp.State = New()
	rp.State.SelfName = rp.Meta.PlayerName
	return nil
}

// AdvanceTo applies every record up to and including time t. Going backwards rewinds.
func (rp *Replayer) AdvanceTo(t time.Duration) error {
	if t < rp.State.Now {
		if err := rp.Rewind(); err != nil {
			return err
		}
	}
	for !rp.done {
		var rec recfile.Record
		if rp.pending != nil {
			rec = *rp.pending
			rp.pending = nil
		} else {
			var err error
			rec, err = rp.r.Next()
			if err == io.EOF {
				rp.done = true
				break
			}
			if err != nil {
				return err
			}
		}
		if rec.Time > t {
			rp.pending = &rec
			break
		}
		rp.State.Apply(rp.dec.Decode(rec))
	}
	rp.State.Now = t
	return nil
}

// Each calls fn with every decoded event of the recording from the current position, without
// touching the State. Used by the replay server.
func (rp *Replayer) Each(fn func(decode.Event) bool) error {
	for {
		rec, err := rp.r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !fn(rp.dec.Decode(rec)) {
			return nil
		}
	}
}

// Close releases the file.
func (rp *Replayer) Close() {
	if rp.r != nil {
		rp.r.Close()
		rp.r = nil
	}
	if rp.f != nil {
		rp.f.Close()
		rp.f = nil
	}
}

var skipIDs = []uint32{
	packetIDCraftingData, packetIDCreativeContent, packetIDAvailableCommands,
	packetIDLogin, packetIDTrimData,
}
