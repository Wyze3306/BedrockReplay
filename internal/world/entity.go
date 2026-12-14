package world

import (
	"math"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Entity is a replayed entity (player, mob, item...).
type Entity struct {
	RuntimeID uint64
	UniqueID  int64
	Type      string // e.g. "minecraft:player", "minecraft:zombie"
	UUID      uuid.UUID
	Name      string // username or name tag
	NameTag   string
	ShowName  bool
	Scale     float32
	Width     float32
	Height    float32
	Flags     int64
	Variant   int32

	Sneaking, Sprinting, Invisible, OnFire, Baby, Swimming, Gliding, Sleeping, Crawling bool

	BodyYaw   float32
	Yaw       float32
	Pitch     float32
	HeadYaw   float32
	HeldItem  string
	Armour    [4]string
	SwingAt   time.Duration
	HurtAt    time.Duration
	DeadAt    time.Duration
	SpawnedAt time.Duration

	samples []sample
}

type sample struct {
	t                time.Duration
	pos              mgl32.Vec3
	yaw, pitch, head float32
	walked           float32 // cumulative horizontal distance, drives the walk animation
	teleport         bool
}

// IsPlayer reports whether the entity is a player.
func (e *Entity) IsPlayer() bool { return e.Type == "minecraft:player" }

const maxSamples = 64

func (e *Entity) addSample(t time.Duration, pos mgl32.Vec3, yaw, pitch, head float32, teleport bool) {
	// Angles arrive unnormalised (e.g. pitch 340 for -20).
	pitch = wrap180(pitch)
	if pitch > 90 {
		pitch = 90
	} else if pitch < -90 {
		pitch = -90
	}
	yaw, head = wrap180(yaw), wrap180(head)
	walked := float32(0)
	if n := len(e.samples); n > 0 && !teleport {
		last := e.samples[n-1]
		d := pos.Sub(last.pos)
		walked = last.walked + float32(math.Hypot(float64(d[0]), float64(d[2])))
	} else if n > 0 {
		walked = e.samples[n-1].walked
	}
	if n := len(e.samples); n > 0 && e.samples[n-1].t == t {
		e.samples[n-1] = sample{t, pos, yaw, pitch, head, walked, teleport}
	} else {
		if len(e.samples) >= maxSamples {
			copy(e.samples, e.samples[1:])
			e.samples = e.samples[:len(e.samples)-1]
		}
		e.samples = append(e.samples, sample{t, pos, yaw, pitch, head, walked, teleport})
	}
	e.Yaw, e.Pitch, e.HeadYaw = yaw, pitch, head
}

func (e *Entity) lastTarget() (mgl32.Vec3, float32, float32, float32) {
	if len(e.samples) == 0 {
		return mgl32.Vec3{}, 0, 0, 0
	}
	s := e.samples[len(e.samples)-1]
	return s.pos, s.yaw, s.pitch, s.head
}

// Pose is an interpolated entity transform.
type Pose struct {
	Pos              mgl32.Vec3 // feet
	Yaw, Pitch, Head float32    // degrees; Yaw is the body yaw
	Walked           float32    // cumulative distance, for limb swing
	Speed            float32    // horizontal speed in blocks/s
	Valid            bool
}

// PoseAt interpolates the entity transform at time t (which should lag the newest sample a bit,
// like the real client does).
func (e *Entity) PoseAt(t time.Duration) Pose {
	n := len(e.samples)
	if n == 0 {
		return Pose{}
	}
	if t <= e.samples[0].t {
		s := e.samples[0]
		return Pose{Pos: s.pos, Yaw: s.yaw, Pitch: s.pitch, Head: s.head, Walked: s.walked, Valid: true}
	}
	i := n - 1
	for i > 0 && e.samples[i].t > t {
		i--
	}
	a := e.samples[i]
	if i == n-1 {
		return Pose{Pos: a.pos, Yaw: a.yaw, Pitch: a.pitch, Head: a.head, Walked: a.walked, Valid: true}
	}
	b := e.samples[i+1]
	if b.teleport {
		return Pose{Pos: a.pos, Yaw: a.yaw, Pitch: a.pitch, Head: a.head, Walked: a.walked, Valid: true}
	}
	span := float32((b.t - a.t).Seconds())
	f := float32((t - a.t).Seconds()) / span
	speed := float32(0)
	if span > 0 {
		speed = (b.walked - a.walked) / span
	}
	return Pose{
		Pos:    a.pos.Add(b.pos.Sub(a.pos).Mul(f)),
		Yaw:    lerpAngle(a.yaw, b.yaw, f),
		Pitch:  a.pitch + (b.pitch-a.pitch)*f,
		Head:   lerpAngle(a.head, b.head, f),
		Walked: a.walked + (b.walked-a.walked)*f,
		Speed:  speed,
		Valid:  true,
	}
}

// SpeedAt returns the average horizontal speed over the window ending at t.
func (e *Entity) SpeedAt(t, window time.Duration) float32 {
	a, b := e.PoseAt(t-window), e.PoseAt(t)
	if !a.Valid || !b.Valid || window <= 0 {
		return 0
	}
	return (b.Walked - a.Walked) / float32(window.Seconds())
}

func lerpAngle(a, b, f float32) float32 {
	d := float32(math.Mod(float64(b-a)+540, 360) - 180)
	return a + d*f
}

func (e *Entity) applyMetadata(m protocol.EntityMetadata) {
	if v, ok := m[protocol.EntityDataKeyFlags].(int64); ok {
		e.Flags = v
		bit := func(i int) bool { return v&(1<<i) != 0 }
		e.OnFire = bit(protocol.EntityDataFlagOnFire)
		e.Sneaking = bit(protocol.EntityDataFlagSneaking)
		e.Sprinting = bit(protocol.EntityDataFlagSprinting)
		e.Invisible = bit(protocol.EntityDataFlagInvisible)
		e.Baby = bit(protocol.EntityDataFlagBaby)
		e.ShowName = bit(protocol.EntityDataFlagShowName) || bit(protocol.EntityDataFlagAlwaysShowName)
		e.Gliding = bit(protocol.EntityDataFlagGliding)
		e.Swimming = bit(protocol.EntityDataFlagSwimming)
		e.Sleeping = bit(protocol.EntityDataFlagSleeping)
	}
	if v, ok := m[protocol.EntityDataKeyFlagsTwo].(int64); ok {
		e.Crawling = v&(1<<(protocol.EntityDataFlagCrawling-64)) != 0
	}
	if v, ok := m[protocol.EntityDataKeyName].(string); ok {
		e.NameTag = v
	}
	if v, ok := m[protocol.EntityDataKeyScale].(float32); ok && v > 0 {
		e.Scale = v
	}
	if v, ok := m[protocol.EntityDataKeyWidth].(float32); ok {
		e.Width = v
	}
	if v, ok := m[protocol.EntityDataKeyHeight].(float32); ok {
		e.Height = v
	}
	if v, ok := m[protocol.EntityDataKeyVariant].(int32); ok {
		e.Variant = v
	}
	if v, ok := m[protocol.EntityDataKeyAlwaysShowNameTag].(byte); ok && v != 0 {
		e.ShowName = true
	}
}

func wrap180(a float32) float32 {
	if a >= -180 && a < 180 {
		return a
	}
	return float32(math.Mod(math.Mod(float64(a)+180, 360)+360, 360) - 180)
}
