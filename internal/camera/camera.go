// Package camera computes camera transforms for each video frame: first person, third person,
// orbit, fixed shots, keyframed paths, and an automatic director.
package camera

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/render"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

// SolidFunc reports whether a block stops the camera.
type SolidFunc func(x, y, z int) bool

// Mode produces a camera for the state at its current time.
type Mode interface {
	At(s *world.State, solid SolidFunc) (render.Camera, bool)
}

// Parse builds a mode from a spec:
//
//	pov[:player]              first person
//	third[:player[:dist]]     behind the player
//	front[:player[:dist]]     facing the player
//	orbit[:player[:radius[:secondsPerTurn]]]
//	fixed:x,y,z,yaw,pitch     static shot
//	path:file.json            keyframes [{"t":0,"pos":[x,y,z],"yaw":0,"pitch":0,"fov":70}]
//	auto                      director: follows the action and cuts between players
func Parse(spec string) (Mode, error) {
	parts := strings.Split(spec, ":")
	arg := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return ""
	}
	num := func(i int, def float64) float64 {
		if v, err := strconv.ParseFloat(arg(i), 64); err == nil {
			return v
		}
		return def
	}
	switch parts[0] {
	case "pov", "fp", "first":
		return &POV{Target: arg(1)}, nil
	case "third", "follow":
		return &Third{Target: arg(1), Dist: float32(num(2, 4)), Smooth: 0.25}, nil
	case "front":
		return &Third{Target: arg(1), Dist: float32(num(2, 4)), Front: true, Smooth: 0.25}, nil
	case "orbit":
		return &Orbit{Target: arg(1), Radius: float32(num(2, 6)), Period: num(3, 20), Height: 2.5}, nil
	case "fixed":
		v := strings.Split(arg(1), ",")
		if len(v) < 3 {
			return nil, fmt.Errorf("fixed: expected x,y,z[,yaw,pitch]")
		}
		f := make([]float32, 5)
		for i := range v {
			x, err := strconv.ParseFloat(strings.TrimSpace(v[i]), 32)
			if err != nil || i >= 5 {
				return nil, fmt.Errorf("fixed: bad number %q", v[i])
			}
			f[i] = float32(x)
		}
		return &Fixed{Cam: render.Camera{Pos: mgl32.Vec3{f[0], f[1], f[2]}, Yaw: f[3], Pitch: f[4]}}, nil
	case "path":
		return LoadPath(strings.TrimPrefix(spec, "path:"))
	case "auto", "director":
		return &Director{ShotMin: 4 * time.Second, ShotMax: 9 * time.Second}, nil
	}
	return nil, fmt.Errorf("unknown camera mode %q", parts[0])
}

// Find returns the entity of a player by name (case-insensitive prefix), or the recording player.
func Find(s *world.State, name string) *world.Entity {
	if name == "" || strings.EqualFold(name, "self") || strings.EqualFold(name, s.SelfName) {
		return s.Self
	}
	var best *world.Entity
	for _, e := range s.Entities {
		if !e.IsPlayer() {
			continue
		}
		if strings.EqualFold(e.Name, name) {
			return e
		}
		if best == nil && strings.HasPrefix(strings.ToLower(e.Name), strings.ToLower(name)) {
			best = e
		}
	}
	return best
}

func eye(s *world.State, e *world.Entity) (world.Pose, mgl32.Vec3) {
	p := render.EntityPose(s, e)
	h := float32(world.PlayerEyeHeight)
	if e.Sneaking {
		h -= 0.3
	}
	if !e.IsPlayer() && e.Height > 0 {
		h = e.Height * 0.85
	}
	return p, p.Pos.Add(mgl32.Vec3{0, h, 0})
}

// LookAt returns yaw and pitch (degrees) to look from a to b.
func LookAt(a, b mgl32.Vec3) (yaw, pitch float32) {
	d := b.Sub(a)
	l := d.Len()
	if l < 1e-4 {
		return 0, 0
	}
	yaw = float32(math.Atan2(float64(-d[0]), float64(d[2])) * 180 / math.Pi)
	pitch = float32(math.Asin(float64(-d[1]/l)) * 180 / math.Pi)
	return
}

func dirOf(yaw, pitch float32) mgl32.Vec3 {
	return render.Camera{Yaw: yaw, Pitch: pitch}.Dir()
}

// clip pulls a camera placed at `to` (looking at `from`) closer so it stays out of walls.
func clip(solid SolidFunc, from, to mgl32.Vec3) mgl32.Vec3 {
	if solid == nil {
		return to
	}
	d := to.Sub(from)
	l := d.Len()
	const step = 0.1
	for t := float32(0); t <= l; t += step {
		p := from.Add(d.Mul(t / l))
		if solid(int(math.Floor(float64(p[0]))), int(math.Floor(float64(p[1]))), int(math.Floor(float64(p[2])))) {
			t = float32(math.Max(0.2, float64(t-0.3)))
			return from.Add(d.Mul(t / l))
		}
	}
	return to
}

// Visible reports whether the segment a→b crosses no solid block (ends excluded).
func Visible(solid SolidFunc, a, b mgl32.Vec3) bool {
	if solid == nil {
		return true
	}
	d := b.Sub(a)
	l := d.Len()
	for t := float32(0.3); t < l-0.3; t += 0.2 {
		p := a.Add(d.Mul(t / l))
		if solid(int(math.Floor(float64(p[0]))), int(math.Floor(float64(p[1]))), int(math.Floor(float64(p[2])))) {
			return false
		}
	}
	return true
}

// POV is the recording player's (or another player's) own view.
type POV struct{ Target string }

func (m *POV) At(s *world.State, _ SolidFunc) (render.Camera, bool) {
	e := Find(s, m.Target)
	if e == nil {
		return render.Camera{}, false
	}
	p, ep := eye(s, e)
	return render.Camera{Pos: ep, Yaw: p.Head, Pitch: p.Pitch}, true
}

// Third is a third-person camera behind (or in front of) a player, smoothed.
type Third struct {
	Target string
	Dist   float32
	Front  bool
	Smooth float64 // seconds of lag

	init     bool
	last     time.Duration
	yaw, pit float32
}

func (m *Third) At(s *world.State, solid SolidFunc) (render.Camera, bool) {
	e := Find(s, m.Target)
	if e == nil {
		return render.Camera{}, false
	}
	p, ep := eye(s, e)
	yaw, pitch := p.Head, p.Pitch*0.6+12
	if m.Front {
		yaw += 180
		pitch = -p.Pitch*0.6 + 8
	}
	dt := (s.Now - m.last).Seconds()
	m.last = s.Now
	if !m.init || dt < 0 || dt > 1 {
		m.yaw, m.pit, m.init = yaw, pitch, true
	} else {
		k := float32(1 - math.Exp(-dt/math.Max(m.Smooth, 1e-3)))
		m.yaw += angleDelta(m.yaw, yaw) * k
		m.pit += (pitch - m.pit) * k
	}
	d := dirOf(m.yaw, m.pit)
	pos := clip(solid, ep, ep.Sub(d.Mul(m.Dist)))
	return render.Camera{Pos: pos, Yaw: m.yaw, Pitch: m.pit}, true
}

func angleDelta(a, b float32) float32 {
	return float32(math.Mod(float64(b-a)+540, 360) - 180)
}

// Orbit circles around a player.
type Orbit struct {
	Target         string
	Radius, Height float32
	Period         float64
}

func (m *Orbit) At(s *world.State, solid SolidFunc) (render.Camera, bool) {
	e := Find(s, m.Target)
	if e == nil {
		return render.Camera{}, false
	}
	_, ep := eye(s, e)
	a := s.Now.Seconds() / m.Period * 2 * math.Pi
	pos := ep.Add(mgl32.Vec3{float32(math.Cos(a)) * m.Radius, m.Height, float32(math.Sin(a)) * m.Radius})
	pos = clip(solid, ep, pos)
	yaw, pitch := LookAt(pos, ep)
	return render.Camera{Pos: pos, Yaw: yaw, Pitch: pitch}, true
}

// Fixed is a static shot.
type Fixed struct{ Cam render.Camera }

func (m *Fixed) At(*world.State, SolidFunc) (render.Camera, bool) { return m.Cam, true }

// Key is a keyframe of a camera path. Time is in seconds from the start of the recording.
// Instead of yaw/pitch, a key may name a player to look at.
type Key struct {
	T      float64    `json:"t"`
	Pos    [3]float32 `json:"pos"`
	Yaw    float32    `json:"yaw"`
	Pitch  float32    `json:"pitch"`
	FOV    float32    `json:"fov"`
	Roll   float32    `json:"roll"`
	LookAt string     `json:"look_at"`
}

// Path interpolates keyframes with a Catmull-Rom spline.
type Path struct{ Keys []Key }

// LoadPath reads a JSON array of keyframes.
func LoadPath(file string) (*Path, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var keys []Key
	if err := json.Unmarshal(b, &keys); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s: no keyframes", file)
	}
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].T < keys[j].T })
	return &Path{Keys: keys}, nil
}

func (m *Path) At(s *world.State, _ SolidFunc) (render.Camera, bool) {
	k := m.Keys
	t := s.Now.Seconds()
	i := sort.Search(len(k), func(i int) bool { return k[i].T > t }) - 1
	if i < 0 {
		i = 0
	}
	j := i + 1
	if j >= len(k) {
		j = len(k) - 1
	}
	f := float32(0)
	if k[j].T > k[i].T {
		f = float32((t - k[i].T) / (k[j].T - k[i].T))
		f = float32(math.Max(0, math.Min(1, float64(f))))
	}
	at := func(n int) Key {
		if n < 0 {
			n = 0
		}
		if n >= len(k) {
			n = len(k) - 1
		}
		return k[n]
	}
	p0, p1, p2, p3 := at(i-1), at(i), at(j), at(j+1)
	var cam render.Camera
	for a := 0; a < 3; a++ {
		cam.Pos[a] = catmull(p0.Pos[a], p1.Pos[a], p2.Pos[a], p3.Pos[a], f)
	}
	// Unwrap yaws so the spline turns the short way.
	y1 := p1.Yaw
	y0 := y1 - angleDelta(p0.Yaw, y1)
	y2 := y1 + angleDelta(y1, p2.Yaw)
	y3 := y2 + angleDelta(p2.Yaw, p3.Yaw)
	cam.Yaw = catmull(y0, y1, y2, y3, f)
	cam.Pitch = catmull(p0.Pitch, p1.Pitch, p2.Pitch, p3.Pitch, f)
	cam.FOV = p1.FOV + (p2.FOV-p1.FOV)*f
	cam.Roll = p1.Roll + (p2.Roll-p1.Roll)*f
	target := p1.LookAt
	if f > 0.5 && p2.LookAt != "" {
		target = p2.LookAt
	}
	if target != "" {
		if e := Find(s, target); e != nil {
			_, ep := eye(s, e)
			cam.Yaw, cam.Pitch = LookAt(cam.Pos, ep)
		}
	}
	return cam, true
}

func catmull(p0, p1, p2, p3, t float32) float32 {
	t2, t3 := t*t, t*t*t
	return 0.5 * (2*p1 + (-p0+p2)*t + (2*p0-5*p1+4*p2-p3)*t2 + (-p0+3*p1-3*p2+p3)*t3)
}
