// Package shorts turns a recording into a vertical short video, edited automatically: it finds the
// highlights (kills, hits, explosions, builds), picks the camera shots, ramps the speed (slow motion
// on kills, fast forward through lulls), and adds captions, a kill counter, health, a progress bar,
// a colour grade, sound effects and a beat generated on the fly (no copyrighted music).
package shorts

import (
	"os"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/Wyze3306/BedrockReplay/internal/decode"
	"github.com/Wyze3306/BedrockReplay/internal/recfile"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

// EventKind is the type of a highlight event.
type EventKind int

const (
	Hurt EventKind = iota
	Death
	Explosion
	Marker
)

// Event is something that happened in the recording.
type Event struct {
	T        time.Duration
	Kind     EventKind
	Victim   string // player or entity name
	Attacker string // best guess, for hurts and deaths
	Pos      mgl32.Vec3
	Label    string
}

// Analysis is what the editor knows about a recording.
type Analysis struct {
	Duration time.Duration
	Self     string
	Events   []Event
	Health   []HealthSample // health of the recording player
	Blocks   []BlockSample  // block changes per bucket (builds, explosions)
	// Placed blocks, to frame builds: centre and extent of the changed area.
	BuildCentre mgl32.Vec3
	BuildRadius float32
	BuildTop    float32
	Players     map[string]bool
}

// HealthSample is the recording player's health at a time.
type HealthSample struct {
	T      time.Duration
	Health float64
}

// BlockSample counts block changes in a time bucket.
type BlockSample struct {
	T     time.Duration
	Count int
}

const blockBucket = 250 * time.Millisecond

// Analyze reads the whole recording once.
func Analyze(file string) (*Analysis, error) {
	a := &Analysis{Players: map[string]bool{}}
	s := world.New()
	var meta recfile.Meta
	var minP, maxP mgl32.Vec3
	placed := 0
	nameOf := func(rid uint64) string {
		if s.Self != nil && rid == s.Self.RuntimeID {
			return s.SelfName
		}
		if e := s.Entities[rid]; e != nil {
			if e.Name != "" {
				return e.Name
			}
			return strings.TrimPrefix(e.Type, "minecraft:")
		}
		return ""
	}
	// attackerOf guesses who hit a victim: the closest player that swung less than 0.5 s ago.
	selfHit := map[uint64]time.Duration{} // last time the recording player attacked an entity
	attackerOf := func(rid uint64, t time.Duration) string {
		if at, ok := selfHit[rid]; ok && t-at < 700*time.Millisecond {
			return s.SelfName
		}
		v := s.Entities[rid]
		if s.Self != nil && rid == s.Self.RuntimeID {
			v = s.Self
		}
		if v == nil {
			return ""
		}
		vp := v.PoseAt(t).Pos
		best, bestD := "", float32(6)
		consider := func(e *world.Entity) {
			if e == v || !e.IsPlayer() || e.SwingAt <= 0 || t-e.SwingAt > 500*time.Millisecond {
				return
			}
			if d := e.PoseAt(t).Pos.Sub(vp).Len(); d < bestD {
				best, bestD = nameOf(e.RuntimeID), d
			}
		}
		for _, e := range s.Entities {
			consider(e)
		}
		if s.Self != nil {
			consider(s.Self)
		}
		return best
	}
	if f, err := os.Open(file); err == nil {
		if r, err := recfile.Open(f); err == nil {
			s.SelfName = r.Meta.PlayerName
			r.Close()
		}
		f.Close()
	}
	var err error
	meta, err = decode.ReadFile(file, decode.New(), func(ev decode.Event) bool {
		s.Apply(ev)
		a.Duration = ev.Time
		if ev.Kind == recfile.KindMarker {
			a.Events = append(a.Events, Event{T: ev.Time, Kind: Marker, Label: string(ev.Raw.Payload)})
			return true
		}
		if ev.Kind == recfile.KindServerbound {
			if pk, ok := ev.Packet.(*packet.InventoryTransaction); ok {
				if d, ok := pk.TransactionData.(*protocol.UseItemOnEntityTransactionData); ok && d.ActionType == protocol.UseItemOnEntityActionAttack {
					selfHit[d.TargetEntityRuntimeID] = ev.Time
				}
			}
			return true
		}
		if ev.Kind != recfile.KindClientbound {
			return true
		}
		switch pk := ev.Packet.(type) {
		case *packet.AddPlayer:
			a.Players[pk.Username] = true
		case *packet.ActorEvent:
			victim := nameOf(pk.EntityRuntimeID)
			pos := mgl32.Vec3{}
			if e := s.Entities[pk.EntityRuntimeID]; e != nil {
				pos = e.PoseAt(ev.Time).Pos
			}
			switch pk.EventType {
			case packet.ActorEventHurt:
				a.Events = append(a.Events, Event{T: ev.Time, Kind: Hurt, Victim: victim, Attacker: attackerOf(pk.EntityRuntimeID, ev.Time), Pos: pos})
			case packet.ActorEventDeath:
				att := attackerOf(pk.EntityRuntimeID, ev.Time)
				if at, ok := selfHit[pk.EntityRuntimeID]; ok && ev.Time-at < 3*time.Second {
					att = s.SelfName // the recording player hit it last
				}
				// The last hit usually names the killer better than the death moment.
				for i := len(a.Events) - 1; i >= 0 && att == ""; i-- {
					if e := a.Events[i]; e.Kind == Hurt && e.Victim == victim && ev.Time-e.T < 3*time.Second {
						att = e.Attacker
					}
				}
				a.Events = append(a.Events, Event{T: ev.Time, Kind: Death, Victim: victim, Attacker: att, Pos: pos})
			}
		case *packet.LevelSoundEvent:
			if pk.SoundType == packet.SoundEventExplode {
				a.Events = append(a.Events, Event{T: ev.Time, Kind: Explosion, Pos: pk.Position})
			}
		case *packet.SetHealth:
			a.Health = append(a.Health, HealthSample{ev.Time, float64(pk.Health)})
		case *packet.UpdateAttributes:
			if s.Self != nil && pk.EntityRuntimeID == s.Self.RuntimeID {
				for _, at := range pk.Attributes {
					if at.Name == "minecraft:health" {
						a.Health = append(a.Health, HealthSample{ev.Time, float64(at.Value)})
					}
				}
			}
		case *packet.UpdateBlock:
			if ev.Time > 2*time.Second { // ignore the initial world
				a.addBlock(ev.Time)
				p := mgl32.Vec3{float32(pk.Position[0]), float32(pk.Position[1]), float32(pk.Position[2])}
				if placed == 0 {
					minP, maxP = p, p
				}
				for i := 0; i < 3; i++ {
					minP[i] = min(minP[i], p[i])
					maxP[i] = max(maxP[i], p[i])
				}
				placed++
			}
		case *packet.UpdateSubChunkBlocks:
			if ev.Time > 2*time.Second {
				for range pk.Blocks {
					a.addBlock(ev.Time)
				}
				for _, b := range pk.Blocks {
					p := mgl32.Vec3{float32(b.BlockPos[0]), float32(b.BlockPos[1]), float32(b.BlockPos[2])}
					if placed == 0 {
						minP, maxP = p, p
					}
					for i := 0; i < 3; i++ {
						minP[i] = min(minP[i], p[i])
						maxP[i] = max(maxP[i], p[i])
					}
					placed++
				}
			}
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	a.Self = meta.PlayerName
	if placed > 0 {
		a.BuildCentre = minP.Add(maxP).Mul(0.5)
		a.BuildCentre[1] = minP[1]
		a.BuildRadius = max(maxP[0]-minP[0], maxP[2]-minP[2]) / 2
		a.BuildTop = maxP[1]
	}
	return a, nil
}

func (a *Analysis) addBlock(t time.Duration) {
	i := int(t / blockBucket)
	for len(a.Blocks) <= i {
		a.Blocks = append(a.Blocks, BlockSample{T: time.Duration(len(a.Blocks)) * blockBucket})
	}
	a.Blocks[i].Count++
}

// HealthAt returns the recording player's health at t (20 if unknown).
func (a *Analysis) HealthAt(t time.Duration) float64 {
	h := 20.0
	for _, s := range a.Health {
		if s.T > t {
			break
		}
		h = s.Health
	}
	return h
}

// Kills returns the deaths in order.
func (a *Analysis) Kills() []Event {
	var out []Event
	for _, e := range a.Events {
		if e.Kind == Death {
			out = append(out, e)
		}
	}
	return out
}

// Of returns the events of a kind.
func (a *Analysis) Of(k EventKind) []Event {
	var out []Event
	for _, e := range a.Events {
		if e.Kind == k {
			out = append(out, e)
		}
	}
	return out
}
