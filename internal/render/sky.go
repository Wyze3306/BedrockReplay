package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
)

type skyState struct {
	zenith, horizon [3]float32
	sunset          [3]float32
	sunsetAmount    float32
	sunDir          mgl32.Vec3
	viewDir         mgl32.Vec3
}

func mix3(a, b [3]float32, t float32) [3]float32 {
	return [3]float32{a[0] + (b[0]-a[0])*t, a[1] + (b[1]-a[1])*t, a[2] + (b[2]-a[2])*t}
}

func (r *Renderer) skyColours(tod float64, day float32, sun, view mgl32.Vec3) skyState {
	dayZenith := [3]float32{0.47, 0.65, 1.0}
	dayHorizon := [3]float32{0.75, 0.85, 1.0}
	nightZenith := [3]float32{0.01, 0.015, 0.04}
	nightHorizon := [3]float32{0.04, 0.05, 0.09}
	t := (day - 0.18) / 0.82
	s := skyState{
		zenith:  mix3(nightZenith, dayZenith, t),
		horizon: mix3(nightHorizon, dayHorizon, t),
		sunDir:  sun,
		viewDir: view,
	}
	// Sunrise/sunset glow when the sun is near the horizon.
	if a := 1 - math.Abs(float64(sun[1]))*3; a > 0 {
		s.sunset = [3]float32{1.0, 0.55, 0.25}
		s.sunsetAmount = float32(a)
		// Strongest when looking toward the sun.
		facing := float32(sun[0]*view[0]+sun[2]*view[2]) / float32(math.Max(0.001, math.Hypot(float64(view[0]), float64(view[2]))))
		facing = max(0, facing)
		s.horizon = mix3(s.horizon, s.sunset, s.sunsetAmount*(0.25+0.6*facing))
	}
	return s
}

// skyRow returns the background colour of a screen row.
func (r *Renderer) skyRow(s skyState, y, h int, pitch, fov float32, underwater bool, fog [3]float32) uint32 {
	if underwater {
		return pack(fog[0]*255, fog[1]*255, fog[2]*255)
	}
	// Elevation of the row's view ray, in degrees (approximate, ignores the horizontal offset).
	half := float32(h) / 2
	elev := -pitch + (half-float32(y))/half*fov/2
	var c [3]float32
	switch {
	case elev >= 0:
		t := float32(math.Min(1, float64(elev)/50))
		t = float32(math.Sqrt(float64(t)))
		c = mix3(s.horizon, s.zenith, t)
	default:
		// Below the horizon: the "void" colour fades to a darker horizon.
		t := float32(math.Min(1, float64(-elev)/20))
		c = mix3(s.horizon, [3]float32{s.horizon[0] * 0.55, s.horizon[1] * 0.6, s.horizon[2] * 0.7}, t)
	}
	return pack(c[0]*255, c[1]*255, c[2]*255)
}

// celestialQuads returns the sun and moon, as seen from the origin (rotation only).
func (r *Renderer) celestialQuads(sun mgl32.Vec3, tod float64) []Quad {
	var out []Quad
	add := func(dir mgl32.Vec3, size float32, tex *assets.Texture, u0, v0, u1, v1 float32) {
		if tex == nil {
			return
		}
		up := mgl32.Vec3{0, 0, 1}
		right := dir.Cross(up).Normalize()
		up = right.Cross(dir).Normalize()
		c := dir.Mul(100)
		rs, us := right.Mul(size), up.Mul(size)
		q := Quad{Tex: tex, Mode: ModeAdd, NoFog: true}
		white := [3]float32{1, 1, 1}
		q.V[0] = Vert{P: c.Sub(rs).Add(us), U: u0, V: v0, C: white, Lit: true}
		q.V[1] = Vert{P: c.Add(rs).Add(us), U: u1, V: v0, C: white, Lit: true}
		q.V[2] = Vert{P: c.Add(rs).Sub(us), U: u1, V: v1, C: white, Lit: true}
		q.V[3] = Vert{P: c.Sub(rs).Sub(us), U: u0, V: v1, C: white, Lit: true}
		out = append(out, q)
	}
	if t, ok := r.Pack.Texture("textures/environment/sun"); ok {
		add(sun, 15, t, 0, 0, 1, 1)
	}
	if t, ok := r.Pack.Texture("textures/environment/moon_phases"); ok {
		phase := int(tod/24000) % 8
		u0, v0 := float32(phase%4)/4, float32(phase/4)/2
		add(sun.Mul(-1), 10, t, u0, v0, u0+0.25, v0+0.5)
	}
	return out
}
