package shorts

import (
	"bufio"
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"time"
)

const sampleRate = 44100

// Track is a stereo mix being built, in float samples.
type Track struct {
	L, R []float32
	rng  *rand.Rand
}

func newTrack(d time.Duration) *Track {
	n := int(d.Seconds()*sampleRate) + sampleRate
	return &Track{L: make([]float32, n), R: make([]float32, n), rng: rand.New(rand.NewSource(7))}
}

func (tr *Track) add(i int, l, r float32) {
	if i >= 0 && i < len(tr.L) {
		tr.L[i] += l
		tr.R[i] += r
	}
}

// Music describes the generated beat.
type Music struct {
	BPM    float64
	Offset time.Duration // music time at output time 0
	Seed   int64
	Mood   string // "phonk" (fights), "chill" (builds), "epic" (explosions)
}

// Slow marks output time ranges where the music is muffled (slow motion).
type Span struct{ From, To time.Duration }

// renderMusic writes the beat over the whole track. Slow-motion spans get a low-pass filter.
func (tr *Track) renderMusic(m Music, slow []Span, gain float32) {
	beat := 60 / m.BPM
	rng := rand.New(rand.NewSource(m.Seed))
	// A minor-key riff (semitones from the root) for the bass and cowbell.
	scales := map[string][]int{"phonk": {0, 0, 3, 5, 7, 5, 3, -2}, "chill": {0, 4, 7, 11, 9, 7, 4, 2}, "epic": {0, 3, 7, 3, 8, 7, 3, 2}}
	riff := scales[m.Mood]
	if riff == nil {
		riff = scales["phonk"]
	}
	root := 41.2 // E1
	if m.Mood == "chill" {
		root = 55 // A1
	}
	total := float64(len(tr.L)) / sampleRate
	off := m.Offset.Seconds()
	music := make([]float32, len(tr.L))
	add := func(t float64, f func(dt float64) float64, dur float64, g float64) {
		start := int((t - off) * sampleRate)
		for k := 0; k < int(dur*sampleRate); k++ {
			i := start + k
			if i < 0 || i >= len(music) {
				continue
			}
			music[i] += float32(f(float64(k)/sampleRate) * g)
		}
	}
	firstBeat := math.Floor(off/beat) * beat
	for bt, n := firstBeat, int(math.Floor(off/beat)); bt < off+total; bt, n = bt+beat, n+1 {
		bar := n / 4
		pos := n % 4
		intro := bar < 1 && m.Mood != "chill" // first bar: build-up, no drums
		// Kick on 1 and 3 (and a syncopated one), snare/clap on 2 and 4.
		if !intro {
			if pos == 0 || pos == 2 || (pos == 3 && bar%2 == 1) {
				add(bt, kick, 0.45, 0.9)
			}
			if pos == 1 || pos == 3 {
				add(bt, func(dt float64) float64 { return snare(dt, rng) }, 0.3, 0.45)
			}
			// Hats on eighths, open hat on off-beats.
			for h := 0; h < 2; h++ {
				add(bt+float64(h)*beat/2, func(dt float64) float64 { return hat(dt, rng, h == 1) }, 0.12, 0.13)
			}
		}
		// 808 bass on the first beat of each half bar.
		if pos%2 == 0 && m.Mood != "chill" {
			note := riff[(bar*2+pos/2)%len(riff)]
			f := root * math.Pow(2, float64(note)/12)
			add(bt, func(dt float64) float64 { return bass808(dt, f) }, beat*1.9, 0.55)
		}
		// Lead: phonk cowbell, chill pluck or epic brass-ish saw.
		for s := 0; s < 4; s++ {
			step := n*4 + s
			if (step*5+bar)%3 == 1 && m.Mood == "phonk" || m.Mood != "phonk" && s%2 == 0 {
				note := riff[(step/2+bar)%len(riff)] + 12*3
				f := root * math.Pow(2, float64(note)/12)
				t := bt + float64(s)*beat/4
				switch m.Mood {
				case "phonk":
					add(t, func(dt float64) float64 { return cowbell(dt, f) }, 0.25, 0.22)
				case "chill":
					add(t, func(dt float64) float64 { return pluck(dt, f) }, 0.6, 0.2)
				default:
					add(t, func(dt float64) float64 { return saw(dt, f/2) }, beat/2, 0.12)
				}
			}
		}
	}
	// Low-pass in slow-motion spans (one-pole filter whose cutoff dives in and out).
	var y float32
	for i := range music {
		t := time.Duration(float64(i) / sampleRate * float64(time.Second))
		a := float32(1)
		for _, s := range slow {
			if t >= s.From-150*time.Millisecond && t <= s.To+150*time.Millisecond {
				a = 0.06
			}
		}
		y += (music[i] - y) * a
		v := soft(y * gain)
		tr.L[i] += v
		tr.R[i] += v
	}
}

func kick(t float64) float64 {
	f := 45 + 110*math.Exp(-t*30)
	return math.Sin(2*math.Pi*f*t-0.0) * math.Exp(-t*7) * 1.2
}

func snare(t float64, rng *rand.Rand) float64 {
	return (rng.Float64()*2-1)*math.Exp(-t*18)*0.8 + math.Sin(2*math.Pi*190*t)*math.Exp(-t*25)*0.5
}

func hat(t float64, rng *rand.Rand, open bool) float64 {
	d := 70.0
	if open {
		d = 25
	}
	n := rng.Float64()*2 - 1
	return n * math.Exp(-t*d)
}

func bass808(t, f float64) float64 {
	// Pitch glides down slightly, with saturation.
	ff := f * (1 + 0.6*math.Exp(-t*25))
	v := math.Sin(2*math.Pi*ff*t) * math.Exp(-t*1.6)
	return math.Tanh(v * 2.2)
}

func cowbell(t, f float64) float64 {
	sq := func(f float64) float64 {
		if math.Sin(2*math.Pi*f*t) > 0 {
			return 1
		}
		return -1
	}
	return (sq(f)*0.6 + sq(f*1.48)*0.4) * math.Exp(-t*11)
}

func pluck(t, f float64) float64 {
	return (math.Sin(2*math.Pi*f*t) + 0.3*math.Sin(4*math.Pi*f*t)) * math.Exp(-t*5)
}

func saw(t, f float64) float64 {
	p := math.Mod(t*f, 1)
	env := math.Min(1, t*30) * math.Exp(-t*3)
	return (2*p - 1) * env
}

func soft(v float32) float32 { return float32(math.Tanh(float64(v))) }

// SFX.

func (tr *Track) hit(at time.Duration, gain float32) {
	s := int(at.Seconds() * sampleRate)
	for k := 0; k < sampleRate/6; k++ {
		t := float64(k) / sampleRate
		v := (tr.rng.Float64()*2-1)*math.Exp(-t*40)*0.6 + math.Sin(2*math.Pi*(90+200*math.Exp(-t*50))*t)*math.Exp(-t*22)
		tr.add(s+k, float32(v)*gain, float32(v)*gain)
	}
}

// boom is a kill impact: sub drop, noise burst and a metallic ring.
func (tr *Track) boom(at time.Duration, gain float32) {
	s := int(at.Seconds() * sampleRate)
	var lp float64
	for k := 0; k < sampleRate*2; k++ {
		t := float64(k) / sampleRate
		n := tr.rng.Float64()*2 - 1
		lp += (n - lp) * 0.08
		v := math.Sin(2*math.Pi*(38+60*math.Exp(-t*8))*t)*math.Exp(-t*2.2)*1.1 + lp*math.Exp(-t*4)*1.5 +
			math.Sin(2*math.Pi*1318*t)*math.Exp(-t*6)*0.12
		tr.add(s+k, float32(v)*gain, float32(v)*gain)
	}
}

// whoosh is a filtered noise sweep (transitions, slow-motion entry).
func (tr *Track) whoosh(at time.Duration, dur time.Duration, gain float32) {
	s := int(at.Seconds() * sampleRate)
	n := int(dur.Seconds() * sampleRate)
	var lp float64
	for k := 0; k < n; k++ {
		x := float64(k) / float64(n)
		c := 0.02 + 0.3*x*x
		lp += (tr.rng.Float64()*2 - 1 - lp) * c
		env := math.Sin(math.Pi * x)
		pan := float32(x)
		v := float32(lp * env * 1.5)
		tr.add(s+k, v*(1-pan)*gain, v*pan*gain)
	}
}

// explosion is a long rumbling blast.
func (tr *Track) explosion(at time.Duration, gain float32) {
	s := int(at.Seconds() * sampleRate)
	var lp, lp2 float64
	for k := 0; k < sampleRate*3; k++ {
		t := float64(k) / sampleRate
		lp += (tr.rng.Float64()*2 - 1 - lp) * 0.15
		lp2 += (lp - lp2) * 0.05
		v := lp*math.Exp(-t*5)*1.4 + lp2*math.Exp(-t*1.2)*3 + math.Sin(2*math.Pi*32*t)*math.Exp(-t*2)
		tr.add(s+k, float32(v)*gain, float32(v)*gain*0.95)
	}
}

// riser builds tension before an event that ends at `at`.
func (tr *Track) riser(at time.Duration, dur time.Duration, gain float32) {
	start := at - dur
	s := int(start.Seconds() * sampleRate)
	n := int(dur.Seconds() * sampleRate)
	var lp float64
	for k := 0; k < n; k++ {
		x := float64(k) / float64(n)
		t := float64(k) / sampleRate
		lp += (tr.rng.Float64()*2 - 1 - lp) * (0.01 + 0.4*x)
		f := 200 + 1800*x*x
		v := (lp*0.7 + math.Sin(2*math.Pi*f*t)*0.15) * x * x
		tr.add(s+k, float32(v)*gain, float32(v)*gain)
	}
}

// ding is a short bright bell (kill counter).
func (tr *Track) ding(at time.Duration, pitch float64, gain float32) {
	s := int(at.Seconds() * sampleRate)
	for k := 0; k < sampleRate/2; k++ {
		t := float64(k) / sampleRate
		v := (math.Sin(2*math.Pi*pitch*t) + 0.4*math.Sin(2*math.Pi*pitch*2.76*t)) * math.Exp(-t*7)
		tr.add(s+k, float32(v)*gain, float32(v)*gain)
	}
}

// writeWAV writes the track as 16-bit stereo, normalised to avoid clipping.
func (tr *Track) writeWAV(path string) error {
	// Loudness for phones: bring the average level to about -15 dBFS and let the soft clipper
	// (tanh) tame the peaks, instead of normalising on the loudest transient.
	var sum float64
	for i := range tr.L {
		sum += float64(tr.L[i])*float64(tr.L[i]) + float64(tr.R[i])*float64(tr.R[i])
	}
	rms := math.Sqrt(sum / float64(2*max(1, len(tr.L))))
	g := float32(0.18 / math.Max(rms, 1e-4))
	g = min(max(g, 0.3), 12)
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	n := len(tr.L)
	le := binary.LittleEndian
	w.WriteString("RIFF")
	binary.Write(w, le, uint32(36+n*4))
	w.WriteString("WAVEfmt ")
	binary.Write(w, le, uint32(16))
	binary.Write(w, le, uint16(1))
	binary.Write(w, le, uint16(2))
	binary.Write(w, le, uint32(sampleRate))
	binary.Write(w, le, uint32(sampleRate*4))
	binary.Write(w, le, uint16(4))
	binary.Write(w, le, uint16(16))
	w.WriteString("data")
	binary.Write(w, le, uint32(n*4))
	for i := 0; i < n; i++ {
		binary.Write(w, le, int16(soft(tr.L[i]*g)*32000))
		binary.Write(w, le, int16(soft(tr.R[i]*g)*32000))
	}
	return w.Flush()
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
