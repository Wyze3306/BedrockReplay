package shorts

import (
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
	"github.com/Wyze3306/BedrockReplay/internal/camera"
	"github.com/Wyze3306/BedrockReplay/internal/render"
	"github.com/Wyze3306/BedrockReplay/internal/video"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

// Options configures a short.
type Options struct {
	File     string
	Out      string
	Pack     *assets.Pack
	Template string // auto, fight, build, explosion
	Subject  string // player the short is about (default: who recorded)
	Victim   string // explosion: player to show in first person before the blast
	Hook     string // caption shown at the start ("\n" for line breaks)
	Sub      string // smaller line under the hook
	Outro    string // caption at the end
	Width    int    // render size (vertical), upscaled to OutW x OutH
	Height   int
	OutW     int
	OutH     int
	FPS      int
	SSAA     int
	MaxLen   time.Duration
	Seed     int64
	Log      io.Writer
}

// shotKind is a camera shot of the edit.
// teaserLen is how long the result is shown at the start of a build short.
const teaserLen = 1500 * time.Millisecond

type shotKind int

const (
	shotIntro shotKind = iota
	shotShoulder
	shotKill
	shotReaction
	shotPOV
	shotWide
	shotOrbitBuild
	shotVictimPOV
	shotCrater
)

type shot struct {
	from, to time.Duration // replay time
	kind     shotKind
	target   string
	seq      int
	anchor   mgl32.Vec3
}

type caption struct {
	from, to time.Duration // output time
	text     string
	style    textStyle
	y        float64 // centre, fraction of the height
	pop      bool
}

// plan is the edit decision list.
type plan struct {
	template string
	from, to time.Duration
	speed    func(t time.Duration) float64
	shots    []shot
	subject  string
	kills    []Event       // kills by the subject (or all deaths)
	reveal   time.Duration // build: when the last block is placed
	teaser   time.Duration // replay time shown first, before going back to the start (0 = none)
	total    int           // kills to show in the counter
	explos   []Event
}

// Make builds the short.
func Make(o Options) error {
	if o.Width == 0 {
		o.Width, o.Height = 720, 1280
	}
	if o.OutW == 0 {
		o.OutW, o.OutH = 1080, 1920
	}
	if o.FPS == 0 {
		o.FPS = 30
	}
	if o.SSAA == 0 {
		o.SSAA = 2
	}
	if o.MaxLen == 0 {
		o.MaxLen = 35 * time.Second
	}
	if o.Log == nil {
		o.Log = os.Stderr
	}
	a, err := Analyze(o.File)
	if err != nil {
		return err
	}
	p := makePlan(a, o)
	fmt.Fprintf(o.Log, "short %q: template %s, subject %s, replay %v → %v, %d kills, %d explosions\n",
		filepath.Base(o.Out), p.template, p.subject, p.from.Round(100*time.Millisecond), p.to.Round(100*time.Millisecond), len(p.kills), len(p.explos))

	// Output frame → replay time.
	var times []time.Duration
	dt := 1 / float64(o.FPS)
	for t := p.from; t < p.to && len(times) < int(o.MaxLen.Seconds()*float64(o.FPS)); {
		times = append(times, t)
		t += time.Duration(p.speed(t) * dt * float64(time.Second))
	}
	// Teaser: open on the finished result for a moment, then go back to the start.
	main := times
	if p.teaser > 0 {
		var tz []time.Duration
		for t := p.teaser; t < p.teaser+teaserLen; t += time.Duration(dt * float64(time.Second)) {
			tz = append(tz, t)
		}
		times = append(tz, times...)
	}
	offset := len(times) - len(main)
	outLen := time.Duration(float64(len(times)) * dt * float64(time.Second))
	outAt := func(rt time.Duration) time.Duration {
		i := sort.Search(len(main), func(i int) bool { return main[i] >= rt })
		return time.Duration(float64(i+offset) * dt * float64(time.Second))
	}
	caps := captions(p, o, outAt, outLen)

	// Sound track.
	wav := strings.TrimSuffix(o.Out, filepath.Ext(o.Out)) + ".wav"
	if err := soundtrack(p, a, outAt, outLen, times, dt, wav, o.Seed); err != nil {
		return err
	}
	defer os.Remove(wav)

	rp, err := world.Open(o.File)
	if err != nil {
		return err
	}
	defer rp.Close()
	r := render.New(o.Pack, render.Options{Width: o.Width, Height: o.Height, SSAA: o.SSAA, Distance: 7, NameTags: true})
	w, err := video.Create(o.Out, video.Options{Width: o.Width, Height: o.Height, FPS: o.FPS, CRF: 19, Preset: "medium",
		Audio: wav, Filter: fmt.Sprintf("scale=%d:%d:flags=lanczos", o.OutW, o.OutH), Log: o.Log})
	if err != nil {
		return err
	}
	cam := newDirector(p, a, o.Seed)
	began := time.Now()
	var prev time.Duration
	for i, t := range times {
		if t < prev {
			// After the teaser: replay from the start, with a fresh renderer (its caches are
			// keyed by chunk versions, which start again from zero).
			if err := rp.Rewind(); err != nil {
				w.Close()
				return err
			}
			r = render.New(o.Pack, r.Opt)
		}
		prev = t
		if err := rp.AdvanceTo(t); err != nil {
			w.Close()
			return err
		}
		s := rp.State
		solid := func(x, y, z int) bool { return r.Solid(s, x, y, z) }
		c, hide := cam.at(s, t, solid)
		r.Opt.HideSelf = hide == s.SelfName && hide != ""
		r.Opt.HideName = hide
		img := r.Render(s, c)
		ot := time.Duration(float64(i) * dt * float64(time.Second))
		post(img, p, a, caps, t, ot, outLen, outAt)
		if err := w.WriteFrame(img); err != nil {
			w.Close()
			return err
		}
		if i%15 == 0 || i == len(times)-1 {
			el := time.Since(began)
			fmt.Fprintf(o.Log, "\r  frame %d/%d  %.1f fps   ", i+1, len(times), float64(i+1)/el.Seconds())
		}
	}
	fmt.Fprintln(o.Log)
	return w.Close()
}

// makePlan chooses the template, the replay window, the speed ramps and the shots.
func makePlan(a *Analysis, o Options) *plan {
	p := &plan{subject: o.Subject, template: o.Template}
	if p.subject == "" {
		p.subject = a.Self
	}
	deaths := a.Kills()
	// Chain reactions give dozens of explosions: keep one per burst.
	for _, e := range a.Of(Explosion) {
		if n := len(p.explos); n == 0 || e.T-p.explos[n-1].T > 600*time.Millisecond {
			p.explos = append(p.explos, e)
		}
	}
	placed := 0
	for _, b := range a.Blocks {
		placed += b.Count
	}
	if p.template == "" || p.template == "auto" {
		switch {
		case len(p.explos) > 0:
			p.template = "explosion"
		case len(deaths) > 0:
			p.template = "fight"
		case placed > 200:
			p.template = "build"
		default:
			p.template = "fight"
		}
	}
	rng := rand.New(rand.NewSource(o.Seed))
	switch p.template {
	case "build":
		var first, last time.Duration = -1, 0
		for _, b := range a.Blocks {
			if b.Count > 0 {
				if first < 0 {
					first = b.T
				}
				last = b.T
			}
		}
		if first < 0 {
			first, last = 0, a.Duration
		}
		p.from = max(0, first-1500*time.Millisecond)
		p.to = min(a.Duration, last+3*time.Second)
		build := last - first
		// Squeeze the build into ~15 s, intro and reveal at normal speed.
		fast := math.Max(1, build.Seconds()/15)
		p.speed = func(t time.Duration) float64 {
			switch {
			case t < first:
				return 1
			case t > last:
				return 0.8
			default:
				return fast
			}
		}
		p.shots = []shot{{from: p.from, to: p.to, kind: shotOrbitBuild}}
		p.reveal = last
		p.teaser = min(a.Duration, last+1500*time.Millisecond)
	case "explosion":
		e := p.explos[0]
		lastE := p.explos[len(p.explos)-1]
		p.from = max(0, e.T-9*time.Second)
		p.to = min(a.Duration, lastE.T+4500*time.Millisecond)
		p.speed = func(t time.Duration) float64 {
			d := (t - e.T).Seconds()
			switch {
			case d < -6:
				return 1.6
			case d < -0.25:
				return 1
			case d < 1.4:
				return 0.33
			default:
				return 0.9
			}
		}
		victim := o.Victim
		if victim == "" {
			// The player closest to the blast who is not the subject.
			for _, ev := range a.Events {
				if ev.Kind == Death && ev.T >= e.T-time.Second {
					victim = ev.Victim
					break
				}
			}
		}
		wide := e.Pos.Add(mgl32.Vec3{12, 9, -17})
		// Wide shot (the victim walks in), a closer low angle that pushes in during the countdown,
		// back to the wide shot for the blast, then a high orbit over the crater.
		close := e.Pos.Add(mgl32.Vec3{-9, 4, -14})
		p.shots = []shot{
			{from: p.from, to: e.T - 3500*time.Millisecond, kind: shotWide, anchor: wide},
			{from: e.T - 3500*time.Millisecond, to: e.T - 200*time.Millisecond, kind: shotWide, anchor: close},
			{from: e.T - 200*time.Millisecond, to: e.T + 2500*time.Millisecond, kind: shotWide, anchor: wide.Add(mgl32.Vec3{3, 3, -4})},
			{from: e.T + 2500*time.Millisecond, to: p.to + time.Second, kind: shotCrater, anchor: e.Pos},
		}
		_ = victim
		p.kills = deaths
		p.total = len(deaths)
	default: // fight
		for _, d := range deaths {
			if d.Attacker == p.subject || p.subject == "" {
				p.kills = append(p.kills, d)
			}
		}
		if len(p.kills) == 0 {
			p.kills = deaths
		}
		p.total = len(p.kills)
		hurts := a.Of(Hurt)
		first := a.Duration / 3
		if len(hurts) > 0 {
			first = hurts[0].T
		}
		last := first + 10*time.Second
		if len(p.kills) > 0 {
			last = p.kills[len(p.kills)-1].T
		}
		p.from = max(0, first-2800*time.Millisecond)
		p.to = min(a.Duration, last+2600*time.Millisecond)
		kills := p.kills
		busy := func(t time.Duration) bool {
			for _, h := range hurts {
				if d := (h.T - t).Seconds(); d > -1.2 && d < 1.2 {
					return true
				}
			}
			return false
		}
		p.speed = func(t time.Duration) float64 {
			for i, k := range kills {
				d := (t - k.T).Seconds()
				lo, hi := -0.55, 0.75
				if i == len(kills)-1 {
					lo, hi = -0.9, 1.1 // the last kill gets the longest slow motion
				}
				if d > lo && d < hi {
					return 0.3
				}
			}
			if t < first-1500*time.Millisecond || t > last+500*time.Millisecond {
				return 1
			}
			if !busy(t) {
				return 1.7
			}
			return 1
		}
		// Shots: intro on the subject, then over the shoulder, kill cams and reactions.
		p.shots = append(p.shots, shot{from: p.from, to: first - 600*time.Millisecond, kind: shotIntro})
		cur := first - 600*time.Millisecond
		for i, k := range kills {
			ks := k.T - 700*time.Millisecond
			if ks > cur {
				p.shots = append(p.shots, shot{from: cur, to: ks, kind: shotShoulder})
			}
			p.shots = append(p.shots, shot{from: ks, to: k.T + 900*time.Millisecond, kind: shotKill, target: k.Victim, seq: i + rng.Intn(3)})
			cur = k.T + 900*time.Millisecond
			if i == len(kills)-1 {
				p.shots = append(p.shots, shot{from: cur, to: p.to + time.Second, kind: shotReaction})
				cur = p.to + time.Second
			}
		}
		if cur < p.to {
			p.shots = append(p.shots, shot{from: cur, to: p.to + time.Second, kind: shotShoulder})
		}
	}
	// Respect the maximum length: speed everything up uniformly if needed.
	var n float64
	dt := 1.0 / 30
	for t := p.from; t < p.to; t += time.Duration(p.speed(t) * dt * float64(time.Second)) {
		n++
	}
	if outLen := n * dt; outLen > o.MaxLen.Seconds() {
		k := outLen / o.MaxLen.Seconds()
		base := p.speed
		p.speed = func(t time.Duration) float64 { return base(t) * k }
	}
	return p
}

// captions writes the text overlays of the edit, in output time.
func captions(p *plan, o Options, outAt func(time.Duration) time.Duration, outLen time.Duration) []caption {
	white := color.RGBA{255, 255, 255, 255}
	yellow := color.RGBA{255, 214, 10, 255}
	black := color.RGBA{0, 0, 0, 255}
	big := textStyle{Kind: 1, Size: 96, Fill: yellow, Stroke: black, StrokeW: 7, Alpha: 1, Shadow: true}
	sub := textStyle{Kind: 0, Size: 38, Fill: white, Stroke: black, StrokeW: 5, Alpha: 1, Shadow: true}
	hook, subline, outro := o.Hook, o.Sub, o.Outro
	switch p.template {
	case "build":
		if hook == "" {
			hook = "UN CHÂTEAU\nEN 20 SECONDES"
		}
		if subline == "" {
			subline = "regarde jusqu'à la fin"
		}
		if outro == "" {
			outro = "TU METTRAIS\nCOMBIEN /10 ?"
		}
	case "explosion":
		if hook == "" {
			hook = "POV : TON POTE\nT'INVITE CHEZ LUI"
		}
		if subline == "" {
			subline = "il avait préparé une surprise"
		}
		if outro == "" {
			outro = "IL A RIEN\nVU VENIR"
		}
	default:
		if hook == "" {
			if p.total >= 3 {
				hook = fmt.Sprintf("1 CONTRE %d", p.total)
			} else {
				hook = "LE DUEL\nLE PLUS SERRÉ"
			}
		}
		if subline == "" {
			subline = "ils pensaient avoir gagné..."
		}
		if outro == "" {
			outro = "TU AURAIS\nSURVÉCU ?"
		}
	}
	var caps []caption
	caps = append(caps, caption{from: 0, to: 2800 * time.Millisecond, text: hook, style: big, y: 0.2, pop: true})
	caps = append(caps, caption{from: 350 * time.Millisecond, to: 2800 * time.Millisecond, text: subline, style: sub, y: 0.2 + 0.05*float64(strings.Count(hook, "\n")+1), pop: true})
	end := outLen - 2*time.Second
	if end < 3*time.Second {
		end = outLen * 2 / 3
	}
	out := big
	out.Fill = white
	caps = append(caps, caption{from: end, to: outLen + time.Second, text: outro, style: out, y: 0.24, pop: true})
	if p.template == "explosion" && len(p.explos) > 0 {
		e := outAt(p.explos[0].T)
		cd := big
		cd.Size = 150
		cd.Fill = color.RGBA{255, 60, 40, 255}
		// Countdown in replay seconds before the blast.
		for i, n := range []string{"3", "2", "1"} {
			t0 := outAt(p.explos[0].T - time.Duration(3-i)*time.Second)
			t1 := outAt(p.explos[0].T - time.Duration(2-i)*time.Second)
			if t0 >= 3*time.Second || i > 0 {
				caps = append(caps, caption{from: t0, to: min(t1, e), text: n, style: cd, y: 0.5, pop: true})
			}
		}
	}
	return caps
}

// soundtrack generates the music and sound effects aligned to the edit.
func soundtrack(p *plan, a *Analysis, outAt func(time.Duration) time.Duration, outLen time.Duration, times []time.Duration, dt float64, path string, seed int64) error {
	tr := newTrack(outLen)
	var slow []Span
	inSlow := false
	var spanStart time.Duration
	for i, t := range times {
		ot := time.Duration(float64(i) * dt * float64(time.Second))
		sp := p.speed(t)
		if sp < 0.5 && !inSlow {
			inSlow, spanStart = true, ot
		} else if sp >= 0.5 && inSlow {
			inSlow = false
			slow = append(slow, Span{spanStart, ot})
		}
	}
	if inSlow {
		slow = append(slow, Span{spanStart, outLen})
	}
	m := Music{BPM: 128, Seed: seed, Mood: "phonk"}
	switch p.template {
	case "build":
		m.Mood, m.BPM = "chill", 96
	case "explosion":
		m.Mood, m.BPM = "epic", 120
	}
	// Align the first big moment with a bar downbeat.
	var key time.Duration = -1
	if len(p.kills) > 0 {
		key = outAt(p.kills[0].T)
	} else if len(p.explos) > 0 {
		key = outAt(p.explos[0].T)
	}
	if key > 0 {
		bar := 4 * 60 / m.BPM
		k := key.Seconds()
		m.Offset = time.Duration((math.Ceil(k/bar)*bar - k) * float64(time.Second))
	}
	tr.renderMusic(m, slow, 0.55)
	// Effects.
	for _, e := range a.Events {
		if e.T < p.from || e.T > p.to {
			continue
		}
		ot := outAt(e.T)
		switch e.Kind {
		case Hurt:
			tr.hit(ot, 0.5)
		case Death:
			tr.boom(ot, 0.9)
		}
	}
	for i, k := range p.kills {
		if k.T < p.from || k.T > p.to {
			continue
		}
		ot := outAt(k.T)
		tr.ding(ot+80*time.Millisecond, 880*math.Pow(2, float64(i)/6), 0.35)
		tr.whoosh(ot-400*time.Millisecond, 500*time.Millisecond, 0.5)
	}
	if len(p.kills) > 0 {
		last := outAt(p.kills[len(p.kills)-1].T)
		tr.riser(last, 1500*time.Millisecond, 0.35)
	}
	for _, e := range p.explos {
		tr.explosion(outAt(e.T), 1.2)
	}
	if len(p.explos) > 0 {
		tr.riser(outAt(p.explos[0].T), 2500*time.Millisecond, 0.4)
	}
	tr.whoosh(0, 400*time.Millisecond, 0.6)
	if p.teaser > 0 {
		tr.whoosh(teaserLen-250*time.Millisecond, 500*time.Millisecond, 0.8)
	}
	if p.reveal > 0 {
		at := outAt(p.reveal)
		tr.riser(at, 2*time.Second, 0.3)
		tr.ding(at, 1320, 0.5)
		tr.ding(at+120*time.Millisecond, 1760, 0.4)
	}
	// Fade out the end.
	n := len(tr.L)
	end := int(outLen.Seconds() * sampleRate)
	for i := max(0, end-sampleRate); i < n; i++ {
		g := float32(math.Max(0, float64(end-i)/sampleRate))
		tr.L[i] *= g
		tr.R[i] *= g
	}
	return tr.writeWAV(path)
}

// post adds the grade, effects and overlays to a frame.
func post(img *image.RGBA, p *plan, a *Analysis, caps []caption, rt, ot, outLen time.Duration, outAt func(time.Duration) time.Duration) {
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	grade(img, 1.08, 1.22)
	vignette(img, 0.55)
	// Flashes on kills and explosions.
	for _, k := range p.kills {
		if d := (ot - outAt(k.T)).Seconds(); d >= 0 && d < 0.25 {
			flash(img, color.RGBA{255, 255, 255, 255}, 0.55*(1-d/0.25))
		}
	}
	for _, e := range p.explos {
		if d := (ot - outAt(e.T)).Seconds(); d >= 0 && d < 0.6 {
			flash(img, color.RGBA{255, 230, 180, 255}, 0.85*(1-d/0.6))
		}
	}
	scale := float64(W) / 720
	if p.reveal > 0 {
		if d := (ot - outAt(p.reveal)).Seconds(); d >= 0 && d < 0.35 {
			flash(img, color.RGBA{255, 255, 255, 255}, 0.6*(1-d/0.35))
		}
	}
	// Captions.
	for _, c := range caps {
		if ot < c.from || ot >= c.to {
			continue
		}
		st := c.style
		st.Size = int(float64(st.Size) * scale)
		st.StrokeW = max(1, int(float64(st.StrokeW)*scale))
		age := (ot - c.from).Seconds()
		left := (c.to - ot).Seconds()
		if c.pop {
			st.Scale = easeOutBack(age / 0.28)
		}
		st.Alpha = math.Min(1, left/0.2)
		drawText(img, W/2, int(c.y*float64(H)), c.text, st)
	}
	// Kill counter and feed.
	if p.template == "fight" || p.template == "explosion" {
		n := 0
		var lastKill Event
		for _, k := range p.kills {
			if k.T <= rt {
				n++
				lastKill = k
			}
		}
		if n > 0 && p.template == "fight" {
			kt := outAt(lastKill.T)
			age := (ot - kt).Seconds()
			// Big pop in the middle right after the kill, then a small counter in the corner.
			if age < 1.1 {
				st := textStyle{Kind: 1, Size: int(150 * scale), Fill: color.RGBA{255, 60, 50, 255}, Stroke: color.RGBA{0, 0, 0, 255}, StrokeW: int(8 * scale), Shadow: true,
					Scale: easeOutBack(age / 0.25), Alpha: math.Min(1, (1.1-age)/0.25)}
				label := fmt.Sprintf("%d/%d", n, p.total)
				switch {
				case p.total == 1:
					label = "K.O."
				case n == p.total:
					label = "ACE !"
				}
				drawText(img, W/2, int(0.42*float64(H)), label, st)
			}
			if p.total > 1 {
				cst := textStyle{Kind: 1, Size: int(54 * scale), Fill: color.RGBA{255, 255, 255, 255}, Stroke: color.RGBA{0, 0, 0, 255}, StrokeW: int(5 * scale), Alpha: 1}
				ipx := int(5 * scale)
				drawIcon(img, skullIcon, W-int(150*scale), int(0.08*float64(H))-ipx*5, ipx, 1)
				drawText(img, W-int(64*scale), int(0.08*float64(H)), fmt.Sprint(n), cst)
			}
		}
		// Kill feed: the last two kills, sliding in at the left.
		y := int(0.66 * float64(H))
		shown := 0
		for i := len(p.kills) - 1; i >= 0 && shown < 2; i-- {
			k := p.kills[i]
			age := (ot - outAt(k.T)).Seconds()
			if age < 0 || age > 3.5 {
				continue
			}
			slide := math.Min(1, age/0.18)
			fs := int(34 * scale)
			ipx := max(1, int(2.6*scale))
			gap := 12*ipx + int(24*scale)
			left, right := strings.ToUpper(k.Attacker), strings.ToUpper(k.Victim)
			icon := swordIcon
			if left == "" {
				icon = skullIcon
			}
			lw, rw := textWidth(0, fs, left), textWidth(0, fs, right)
			tw := lw + gap + rw
			x := int(-float64(tw+40)*(1-slide)) + int(24*scale)
			alpha := math.Min(1, (3.5-age)/0.3)
			fillRect(img, image.Rect(x-int(14*scale), y-fs, x+tw+int(14*scale), y+int(14*scale)), color.RGBA{180, 20, 20, 255}, 0.82*alpha)
			ty := y - fs/2 + int(6*scale)
			white := color.RGBA{255, 255, 255, 255}
			if left != "" {
				drawText(img, x+lw/2, ty, left, textStyle{Kind: 0, Size: fs, Fill: white, Alpha: alpha})
			}
			drawIcon(img, icon, x+lw+int(12*scale), ty-6*ipx, ipx, alpha)
			drawText(img, x+lw+gap+rw/2, ty, right, textStyle{Kind: 0, Size: fs, Fill: white, Alpha: alpha})
			y -= int(float64(fs) * 1.7)
			shown++
		}
	}
	// Health of the recording player during fights.
	if p.template == "fight" && p.subject == a.Self && ot > 2800*time.Millisecond {
		px := int(4 * scale)
		hx := W/2 - 10*8*px/2
		drawHearts(img, hx, int(0.86*float64(H)), px, a.HealthAt(rt), 0.95)
	}
	if p.template == "build" {
		blocks := 0
		for _, b := range a.Blocks {
			if b.T <= rt {
				blocks += b.Count
			}
		}
		if blocks > 0 && ot > 2800*time.Millisecond {
			st := textStyle{Kind: 1, Size: int(72 * scale), Fill: color.RGBA{255, 255, 255, 255}, Stroke: color.RGBA{0, 0, 0, 255}, StrokeW: int(6 * scale), Alpha: 1, Shadow: true}
			drawText(img, W/2, int(0.83*float64(H)), fmt.Sprintf("%s BLOCS", spaced(blocks)), st)
		}
	}
	// Progress bar (retention).
	prog := math.Min(1, ot.Seconds()/outLen.Seconds())
	bh := int(10 * scale)
	fillRect(img, image.Rect(0, H-bh, W, H), color.RGBA{0, 0, 0, 255}, 0.5)
	fillRect(img, image.Rect(0, H-bh, int(float64(W)*prog), H), color.RGBA{255, 214, 10, 255}, 1)
}

// spaced formats 12345 as "12 345".
func spaced(n int) string {
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// director computes the camera for each frame from the shot list, with smoothing and shake.
type director struct {
	p     *plan
	a     *Analysis
	rng   *rand.Rand
	last  time.Duration
	pos   mgl32.Vec3
	look  mgl32.Vec3
	init  bool
	shotI int
	// Last known eye position of each kill victim (dead players are removed from the world).
	victimPos map[string]mgl32.Vec3
}

func newDirector(p *plan, a *Analysis, seed int64) *director {
	return &director{p: p, a: a, rng: rand.New(rand.NewSource(seed)), shotI: -1, victimPos: map[string]mgl32.Vec3{}}
}

func (d *director) shotAt(t time.Duration) (shot, int) {
	for i, s := range d.p.shots {
		if t >= s.from && t < s.to {
			return s, i
		}
	}
	if n := len(d.p.shots); n > 0 {
		return d.p.shots[n-1], n - 1
	}
	return shot{kind: shotShoulder}, 0
}

func eyeOf(s *world.State, e *world.Entity) mgl32.Vec3 {
	p := render.EntityPose(s, e)
	h := float32(world.PlayerEyeHeight)
	if e.Sneaking {
		h -= 0.3
	}
	return p.Pos.Add(mgl32.Vec3{0, h, 0})
}

// enemy returns the closest living player to e.
func enemy(s *world.State, e *world.Entity) *world.Entity {
	var best *world.Entity
	bd := float32(30)
	ep := render.EntityPose(s, e).Pos
	consider := func(o *world.Entity) {
		if o == e || !o.IsPlayer() || o.DeadAt > 0 && s.Now-o.DeadAt > 800*time.Millisecond {
			return
		}
		if dd := render.EntityPose(s, o).Pos.Sub(ep).Len(); dd < bd {
			best, bd = o, dd
		}
	}
	for _, o := range s.Entities {
		consider(o)
	}
	if s.Self != nil {
		consider(s.Self)
	}
	return best
}

// at returns the camera at replay time t, and the name of a player to hide (first person).
func (d *director) at(s *world.State, t time.Duration, solid camera.SolidFunc) (render.Camera, string) {
	sh, idx := d.shotAt(t)
	cut := idx != d.shotI
	d.shotI = idx
	dt := (t - d.last).Seconds()
	d.last = t
	subj := camera.Find(s, d.p.subject)
	var pos, look mgl32.Vec3
	fov := float32(78)
	hide := ""
	smooth := 0.12
	switch sh.kind {
	case shotPOV:
		if subj != nil {
			c, _ := (&camera.POV{Target: d.p.subject}).At(s, nil)
			c.FOV = 82
			d.init = false
			return d.shake(c, t), subj.Name
		}
	case shotVictimPOV:
		if v := camera.Find(s, sh.target); v != nil {
			c, _ := (&camera.POV{Target: sh.target}).At(s, nil)
			c.FOV = 82
			d.init = false
			return d.shake(c, t), v.Name
		}
		fallthrough
	case shotWide:
		pos = sh.anchor
		age := float32((t - sh.from).Seconds())
		look = sh.anchor.Sub(mgl32.Vec3{12, 9, -17})
		if len(d.p.explos) > 0 {
			look = d.p.explos[0].Pos.Add(mgl32.Vec3{0, 2.5, 0})
		}
		push := float32(0.25)
		if look.Sub(pos).Len() < 18 {
			push = 0.6 // the close angle creeps in during the countdown
		}
		pos = pos.Add(look.Sub(pos).Normalize().Mul(age * push))
		smooth = 0
		fov = 70
	case shotCrater:
		age := (t - sh.from).Seconds()
		ang := age*0.3 - 2.2
		look = sh.anchor.Add(mgl32.Vec3{0, 1, 0})
		pos = look.Add(mgl32.Vec3{float32(math.Cos(ang)) * 21, 16 - float32(age)*0.5, float32(math.Sin(ang)) * 21})
		fov = 74
		smooth = 0
	case shotOrbitBuild:
		prog := (t - d.p.from).Seconds() / math.Max(1, (d.p.to-d.p.from).Seconds())
		c := d.a.BuildCentre
		top := d.a.BuildTop - c[1]
		pr := float32(prog)
		rad := d.a.BuildRadius*1.4 + 6 + pr*(d.a.BuildRadius*0.9+5)
		h := 3 + pr*(top+5)
		ang := prog*2*math.Pi*1.1 - math.Pi/2
		pos = c.Add(mgl32.Vec3{float32(math.Cos(ang)) * rad, h, float32(math.Sin(ang)) * rad})
		look = c.Add(mgl32.Vec3{0, 0.45 * pr * top, 0})
		smooth = 0
		fov = 75
	default:
		if subj == nil {
			if s.Self == nil {
				return render.Camera{FOV: fov}, ""
			}
			subj = s.Self
		}
		se := eyeOf(s, subj)
		pose := render.EntityPose(s, subj)
		switch sh.kind {
		case shotIntro:
			// Behind and above the subject, looking at the players in front of him (the hook:
			// "him against them"), slowly pushing in.
			age := float32((t - sh.from).Seconds())
			var sum mgl32.Vec3
			n := 0
			for _, o := range s.Entities {
				if o != subj && o.IsPlayer() && o.DeadAt == 0 {
					sum = sum.Add(eyeOf(s, o))
					n++
				}
			}
			target := se.Add(dirFromYaw(pose.Yaw).Mul(6))
			if n > 0 {
				target = sum.Mul(1 / float32(n))
			}
			axis := target.Sub(se)
			axis[1] = 0
			if axis.Len() < 0.1 {
				axis = dirFromYaw(pose.Yaw)
			}
			axis = axis.Normalize()
			// From behind the others: they fill the foreground, the subject stands alone in the back.
			gap := target.Sub(se).Len()
			dist := gap + max(2.5, 5-age*0.6)
			pos = se.Add(axis.Mul(dist)).Add(mgl32.Vec3{0, 1.4, 0})
			look = se.Add(target).Mul(0.5).Add(mgl32.Vec3{0, -0.4, 0})
			look = se.Mul(0.7).Add(target.Mul(0.3))
			fov = 80
			smooth = 0
		case shotKill:
			// Killer and victim lined up along the view axis (the frame is narrow), with a slow
			// sideways sweep; every other kill is seen from behind the victim, facing the killer.
			vp, ok := d.victimPos[sh.target]
			if v := camera.Find(s, sh.target); v != nil {
				vp, ok = eyeOf(s, v), true
				d.victimPos[sh.target] = vp
			}
			if !ok {
				vp = se.Add(dirFromYaw(pose.Head).Mul(2.5))
			}
			axis := vp.Sub(se)
			axis[1] = 0
			if axis.Len() < 0.1 {
				axis = dirFromYaw(pose.Yaw)
			}
			axis = axis.Normalize()
			perp := mgl32.Vec3{axis[2], 0, -axis[0]}
			prog := float32((t - sh.from).Seconds() / math.Max(0.1, (sh.to-sh.from).Seconds()))
			side := (prog*2 - 1) * 1.1
			if sh.seq%2 == 0 {
				pos = se.Sub(axis.Mul(2.6)).Add(perp.Mul(side)).Add(mgl32.Vec3{0, 0.25, 0})
			} else {
				pos = vp.Add(axis.Mul(2.4)).Add(perp.Mul(side)).Add(mgl32.Vec3{0, -0.35, 0})
			}
			look = se.Add(vp).Mul(0.5).Add(mgl32.Vec3{0, -0.2, 0})
			fov = 74
			smooth = 0
		case shotReaction:
			yaw := float64(pose.Yaw) * math.Pi / 180
			fwd := mgl32.Vec3{-float32(math.Sin(yaw)), 0, float32(math.Cos(yaw))}
			pos = se.Add(fwd.Mul(2.8)).Add(mgl32.Vec3{0.3, -0.35, 0})
			look = se
			fov = 62
			smooth = 0.4
		default: // shoulder
			target := se.Add(dirFromYaw(pose.Head).Mul(4))
			if en := enemy(s, subj); en != nil {
				target = eyeOf(s, en)
			}
			back := se.Sub(target)
			back[1] = 0
			if back.Len() < 0.01 {
				back = dirFromYaw(pose.Yaw).Mul(-1)
			}
			back = back.Normalize()
			right := mgl32.Vec3{back[2], 0, -back[0]}
			pos = se.Add(back.Mul(3.6)).Add(right.Mul(0.55)).Add(mgl32.Vec3{0, 1.0, 0})
			look = se.Mul(0.6).Add(target.Mul(0.4))
			fov = 84
			smooth = 0.18
			if c := clipCam(solid, se, pos); c.Sub(se).Len() < 2.2 {
				// A wall behind the subject: film from the other side, over the opponent's shoulder.
				fwd := back.Mul(-1)
				alt := target.Add(fwd.Mul(2.6)).Add(right.Mul(-0.5)).Add(mgl32.Vec3{0, 0.8, 0})
				if a := clipCam(solid, se, alt); a.Sub(se).Len() > c.Sub(se).Len() {
					pos = alt
					look = se.Mul(0.6).Add(target.Mul(0.4))
				}
			}
		}
		pos = clipCam(solid, se, pos)
	}
	if cut || !d.init || dt <= 0 || dt > 0.5 || smooth == 0 {
		d.pos, d.look, d.init = pos, look, true
	} else {
		k := float32(1 - math.Exp(-dt/smooth))
		d.pos = d.pos.Add(pos.Sub(d.pos).Mul(k))
		d.look = d.look.Add(look.Sub(d.look).Mul(k))
	}
	if os.Getenv("SHORTS_DEBUG") != "" {
		var sp mgl32.Vec3
		if subj != nil {
			sp = render.EntityPose(s, subj).Pos
		}
		fmt.Fprintf(os.Stderr, "t=%v shot=%d subj=%v cam=%v look=%v\n", t.Round(10*time.Millisecond), sh.kind, sp, d.pos, d.look)
	}
	yaw, pitch := camera.LookAt(d.pos, d.look)
	c := render.Camera{Pos: d.pos, Yaw: yaw, Pitch: pitch, FOV: fov}
	// Zoom punch right after kills.
	for _, k := range d.p.kills {
		if dd := (t - k.T).Seconds(); dd >= 0 && dd < 0.35 {
			c.FOV -= float32(10 * (1 - dd/0.35))
		}
	}
	return d.shake(c, t), hide
}

// shake adds a decaying camera shake after kills and explosions.
func (d *director) shake(c render.Camera, t time.Duration) render.Camera {
	amp := 0.0
	for _, k := range d.p.kills {
		if dd := (t - k.T).Seconds(); dd >= 0 && dd < 0.5 {
			amp = math.Max(amp, 1.6*(1-dd/0.5))
		}
	}
	for _, e := range d.p.explos {
		if dd := (t - e.T).Seconds(); dd >= 0 && dd < 2 {
			amp = math.Max(amp, 5*math.Pow(1-dd/2, 2))
		}
	}
	if amp > 0 {
		s := t.Seconds()
		c.Yaw += float32(amp * math.Sin(s*53.1))
		c.Pitch += float32(amp * 0.7 * math.Sin(s*41.7+1))
		c.Roll += float32(amp * 0.5 * math.Sin(s*37.3+2))
	}
	return c
}

func dirFromYaw(yaw float32) mgl32.Vec3 {
	y := float64(yaw) * math.Pi / 180
	return mgl32.Vec3{-float32(math.Sin(y)), 0, float32(math.Cos(y))}
}

// clipCam keeps the camera out of blocks between the subject and the wanted position.
func clipCam(solid camera.SolidFunc, from, to mgl32.Vec3) mgl32.Vec3 {
	d := to.Sub(from)
	l := d.Len()
	if l < 1e-3 || solid == nil {
		return to
	}
	for t := float32(0.2); t <= l; t += 0.1 {
		p := from.Add(d.Mul(t / l))
		if solid(int(math.Floor(float64(p[0]))), int(math.Floor(float64(p[1]))), int(math.Floor(float64(p[2])))) {
			t = max(0.3, t-0.35)
			return from.Add(d.Mul(t / l))
		}
	}
	return to
}
