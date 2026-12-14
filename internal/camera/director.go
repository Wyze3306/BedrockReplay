package camera

import (
	"math"
	"sort"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/render"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

// Timeline is the result of a pre-pass over a whole recording: where every player is and how much
// is happening around them. Because the video is rendered offline, the director can use it to cut
// to an action slightly *before* it happens, like a human editor would.
type Timeline struct {
	Step    time.Duration
	Start   time.Duration
	Players map[string][]Sample // by player name
}

// Sample is one player's state in one timeline step.
type Sample struct {
	Present  bool
	Pos      mgl32.Vec3
	Activity float32 // movement + combat + chat
}

// Analyze replays the recording without rendering, sampling every step.
func Analyze(rp *world.Replayer, from, to, step time.Duration) (*Timeline, error) {
	if err := rp.AdvanceTo(from); err != nil {
		return nil, err
	}
	tl := &Timeline{Step: step, Start: from, Players: map[string][]Sample{}}
	n := int((to-from)/step) + 1
	chats := 0
	for i := 0; i < n; i++ {
		t := from + time.Duration(i)*step
		if err := rp.AdvanceTo(t); err != nil {
			return nil, err
		}
		s := rp.State
		for _, e := range s.Entities {
			if !e.IsPlayer() || e.Name == "" {
				continue
			}
			p := e.PoseAt(t)
			if !p.Valid {
				continue
			}
			row := tl.Players[e.Name]
			if row == nil {
				row = make([]Sample, n)
				tl.Players[e.Name] = row
			}
			a := float32(math.Min(float64(e.SpeedAt(t, time.Second)), 8)) * 0.15
			if e.SwingAt > 0 && t-e.SwingAt < step*2 {
				a += 1.5
			}
			if e.HurtAt > 0 && t-e.HurtAt < step*2 {
				a += 3
			}
			if e.DeadAt > 0 && t-e.DeadAt < time.Second {
				a += 4
			}
			row[i] = Sample{Present: true, Pos: p.Pos, Activity: a}
		}
		for ; chats < len(s.Chat); chats++ {
			c := s.Chat[chats]
			if row := tl.Players[c.Source]; row != nil && row[i].Present {
				row[i].Activity += 1
			}
		}
	}
	// Players near other players get a bonus: encounters make good shots.
	for i := 0; i < n; i++ {
		for a, ra := range tl.Players {
			if !ra[i].Present {
				continue
			}
			for b, rb := range tl.Players {
				if a != b && rb[i].Present && ra[i].Pos.Sub(rb[i].Pos).Len() < 6 {
					ra[i].Activity += 0.5
				}
			}
		}
	}
	return tl, rp.Rewind()
}

func (tl *Timeline) index(t time.Duration) int { return int((t - tl.Start) / tl.Step) }

// score sums the activity of a player over [t, t+d].
func (tl *Timeline) score(name string, t, d time.Duration) (float32, bool) {
	row := tl.Players[name]
	i0, i1 := tl.index(t), tl.index(t+d)
	var sum float32
	present := 0
	for i := i0; i <= i1; i++ {
		if i >= 0 && i < len(row) && row[i].Present {
			sum += row[i].Activity + 0.2
			present++
		}
	}
	return sum, present > (i1-i0)/2
}

// partner returns the player closest to name over the window, if within 8 blocks.
func (tl *Timeline) partner(name string, t, d time.Duration) string {
	row := tl.Players[name]
	best, bestD := "", float32(8)
	i := tl.index(t + d/2)
	if i < 0 || i >= len(row) || !row[i].Present {
		return ""
	}
	for other, r := range tl.Players {
		if other != name && r[i].Present {
			if dd := r[i].Pos.Sub(row[i].Pos).Len(); dd < bestD {
				best, bestD = other, dd
			}
		}
	}
	return best
}

type shotKind int

const (
	shotChase shotKind = iota
	shotOrbit
	shotFront
	shotCrane
	shotTwo
	shotPOV
)

// Director cuts between players and shot types following the action.
type Director struct {
	Timeline         *Timeline
	ShotMin, ShotMax time.Duration
	Lead             time.Duration // how early to cut before an action

	shotStart time.Duration
	hiddenAt  time.Duration // when the subject became hidden, or -1
	shotEnd   time.Duration
	subject   string
	partner   string
	kind      shotKind
	seq       int
	anchor    mgl32.Vec3
	third     Third
	started   bool
}

func (d *Director) At(s *world.State, solid SolidFunc) (render.Camera, bool) {
	if d.Lead == 0 {
		d.Lead = 1500 * time.Millisecond
	}
	if !d.started || s.Now >= d.shotEnd || s.Now < d.shotStart || Find(s, d.subject) == nil {
		d.plan(s, solid)
	}
	cam, ok := d.shot(s, solid)
	// Cut when the subject stays hidden behind blocks for a moment.
	if e := Find(s, d.subject); ok && e != nil && d.kind != shotPOV {
		_, ep := eye(s, e)
		if Visible(solid, cam.Pos, ep) {
			d.hiddenAt = -1
		} else if d.hiddenAt < 0 {
			d.hiddenAt = s.Now
		} else if s.Now-d.hiddenAt > 400*time.Millisecond && s.Now-d.shotStart > time.Second {
			d.plan(s, solid)
			cam, ok = d.shot(s, solid)
		}
	}
	return cam, ok
}

func (d *Director) shot(s *world.State, solid SolidFunc) (render.Camera, bool) {
	e := Find(s, d.subject)
	if e == nil {
		e = s.Self
		if e == nil {
			return render.Camera{}, false
		}
	}
	_, ep := eye(s, e)
	switch d.kind {
	case shotPOV:
		return (&POV{Target: d.subject}).At(s, solid)
	case shotOrbit:
		age := (s.Now - d.shotStart).Seconds()
		a := float64(d.seq)*2.1 + age*0.35
		pos := ep.Add(mgl32.Vec3{float32(math.Cos(a)) * 5.5, 2, float32(math.Sin(a)) * 5.5})
		pos = clip(solid, ep, pos)
		y, p := LookAt(pos, ep)
		return render.Camera{Pos: pos, Yaw: y, Pitch: p}, true
	case shotCrane:
		// A high, slowly rising wide shot from a point chosen when the shot started.
		age := float32((s.Now - d.shotStart).Seconds())
		pos := d.anchor.Add(mgl32.Vec3{0, age * 0.25, 0})
		y, p := LookAt(pos, ep)
		return render.Camera{Pos: pos, Yaw: y, Pitch: p, FOV: 60}, true
	case shotTwo:
		if o := Find(s, d.partner); o != nil {
			_, op := eye(s, o)
			mid := ep.Add(op).Mul(0.5)
			span := op.Sub(ep)
			side := mgl32.Vec3{-span[2], 0, span[0]}
			if side.Len() < 1e-3 {
				side = mgl32.Vec3{1, 0, 0}
			}
			side = side.Normalize()
			if d.seq%2 == 1 {
				side = side.Mul(-1)
			}
			dist := float32(math.Max(4, float64(span.Len())*1.1+2))
			pos := clip(solid, mid, mid.Add(side.Mul(dist)).Add(mgl32.Vec3{0, 1.2, 0}))
			y, p := LookAt(pos, mid)
			return render.Camera{Pos: pos, Yaw: y, Pitch: p}, true
		}
		fallthrough
	case shotFront:
		d.third.Target, d.third.Front, d.third.Dist, d.third.Smooth = d.subject, true, 3.5, 0.35
		return d.third.At(s, solid)
	default:
		d.third.Target, d.third.Front, d.third.Dist, d.third.Smooth = d.subject, false, 4.5, 0.3
		return d.third.At(s, solid)
	}
}

// plan picks the next shot.
func (d *Director) plan(s *world.State, solid SolidFunc) {
	d.started = true
	d.hiddenAt = -1
	d.seq++
	d.shotStart = s.Now
	length := d.ShotMin + time.Duration(float64(d.ShotMax-d.ShotMin)*hash01(d.seq))
	prev := d.subject
	if tl := d.Timeline; tl != nil && len(tl.Players) > 0 {
		names := make([]string, 0, len(tl.Players))
		for n := range tl.Players {
			names = append(names, n)
		}
		sort.Strings(names)
		var best string
		bestScore := float32(-1)
		for _, n := range names {
			sc, ok := tl.score(n, s.Now+d.Lead/2, length)
			if !ok || Find(s, n) == nil {
				continue
			}
			if n == prev {
				sc *= 0.7 // prefer variety
			}
			if sc > bestScore {
				best, bestScore = n, sc
			}
		}
		if best != "" {
			d.subject = best
		}
		// If something big happens soon for another player, end this shot just before it.
		for _, n := range names {
			for t := s.Now + d.ShotMin; t < s.Now+length; t += tl.Step {
				if n != d.subject {
					i := tl.index(t + d.Lead)
					if row := tl.Players[n]; i >= 0 && i < len(row) && row[i].Activity >= 3 {
						length = t - s.Now
						break
					}
				}
			}
		}
		d.partner = tl.partner(d.subject, s.Now, length)
	}
	if d.subject == "" || Find(s, d.subject) == nil {
		d.subject = s.SelfName
	}
	d.shotEnd = s.Now + length
	kinds := []shotKind{shotChase, shotOrbit, shotFront, shotCrane, shotChase, shotPOV}
	d.kind = kinds[int(hash01(d.seq*7+3)*float64(len(kinds)))%len(kinds)]
	if d.partner != "" && d.seq%2 == 0 {
		d.kind = shotTwo
	}
	d.third = Third{}
	if d.kind == shotCrane {
		d.kind = shotOrbit
		if e := Find(s, d.subject); e != nil {
			_, ep := eye(s, e)
			// Try a few directions and keep the first with a clear view.
			a0 := hash01(d.seq*13) * 2 * math.Pi
			for i := 0; i < 8; i++ {
				a := a0 + float64(i)*math.Pi/4
				p := ep.Add(mgl32.Vec3{float32(math.Cos(a)) * 11, 5, float32(math.Sin(a)) * 11})
				if Visible(solid, p, ep) && !solidAt(solid, p) {
					d.anchor, d.kind = p, shotCrane
					break
				}
			}
		}
	}
}

func hash01(n int) float64 {
	x := uint32(n)*2654435761 ^ 0x9e3779b9
	x ^= x >> 15
	x *= 2246822519
	x ^= x >> 13
	return float64(x%10000) / 10000
}

func solidAt(solid SolidFunc, p mgl32.Vec3) bool {
	return solid != nil && solid(int(math.Floor(float64(p[0]))), int(math.Floor(float64(p[1]))), int(math.Floor(float64(p[2]))))
}
