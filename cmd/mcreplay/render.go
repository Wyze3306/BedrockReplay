package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
	"github.com/Wyze3306/BedrockReplay/internal/camera"
	"github.com/Wyze3306/BedrockReplay/internal/render"
	"github.com/Wyze3306/BedrockReplay/internal/video"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

const renderUsage = `Usage: mcreplay render session.mcrec [-o video.mp4] [options]

Camera modes (-camera):
  auto                         automatic director: follows the action, cuts between players
  pov[:player]                 first person (default player: the one who recorded)
  third[:player[:dist]]        third person, behind
  front[:player[:dist]]        third person, facing the player
  orbit[:player[:radius[:sec]]] turns around the player
  fixed:x,y,z[,yaw,pitch]      static shot
  path:keys.json               keyframed path, see README

Time: -from/-to accept seconds (12.5), durations (1m30s) or a marker name (set in game with !mark).
`

func parseTime(v string, markers []world.Marker) (time.Duration, error) {
	if v == "" {
		return -1, nil
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return time.Duration(f * float64(time.Second)), nil
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d, nil
	}
	for _, m := range markers {
		if strings.EqualFold(m.Label, v) {
			return m.Time, nil
		}
	}
	return 0, fmt.Errorf("bad time %q (not a number, duration or marker)", v)
}

// loadPacks stacks vanilla, the packs recorded from the server and user packs.
func loadPacks(vanilla string, recorded []world.Pack, extra []string) (*assets.Pack, error) {
	if vanilla == "" {
		vanilla = assets.DefaultVanillaDir()
	}
	if !assets.HasVanilla(vanilla) {
		return nil, fmt.Errorf("vanilla resource pack not found in %s: run `mcreplay assets` first", vanilla)
	}
	fs := &assets.FS{}
	fs.Add(assets.DirLayer{Root: vanilla})
	// The server sends packs in priority order, highest first: add them lowest first.
	for i := len(recorded) - 1; i >= 0; i-- {
		p := recorded[i]
		data := p.Zip
		if p.Header.ContentKey != "" {
			dec, err := assets.DecryptPack(data, p.Header.ContentKey)
			if err != nil {
				fmt.Fprintf(os.Stderr, "pack %s: cannot decrypt: %v (skipped)\n", p.Header.Name, err)
				continue
			}
			data = dec
		}
		l, err := assets.NewZipLayer(p.Header.Name, data)
		if err != nil {
			fmt.Fprintf(os.Stderr, "pack %s: %v (skipped)\n", p.Header.Name, err)
			continue
		}
		fs.Add(l)
	}
	for _, e := range extra {
		st, err := os.Stat(e)
		if err != nil {
			return nil, err
		}
		if st.IsDir() {
			fs.Add(assets.DirLayer{Root: e})
			continue
		}
		b, err := os.ReadFile(e)
		if err != nil {
			return nil, err
		}
		l, err := assets.NewZipLayer(filepath.Base(e), b)
		if err != nil {
			return nil, err
		}
		fs.Add(l)
	}
	return assets.Load(fs)
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func cmdRender(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("render", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, renderUsage); fs.PrintDefaults() }
	out := fs.String("o", "", "output: video file (.mp4 .mkv .webm .gif), PNG folder (frames/), or .png for one frame (default: <recording>.mp4)")
	camSpec := fs.String("camera", "auto", "camera mode")
	from := fs.String("from", "", "start time or marker")
	to := fs.String("to", "", "end time or marker")
	at := fs.String("at", "", "render a single frame at this time (with -o frame.png)")
	speed := fs.Float64("speed", 1, "playback speed (0.5 = slow motion)")
	fps := fs.Int("fps", 30, "frames per second")
	size := fs.String("size", "1280x720", "video size")
	ssaa := fs.Int("ssaa", 2, "supersampling (1 = off, 2 = 4 samples per pixel)")
	dist := fs.Int("distance", 8, "render distance in chunks")
	fov := fs.Float64("fov", 70, "vertical field of view")
	crf := fs.Int("crf", 18, "x264 quality (lower = better)")
	preset := fs.String("preset", "medium", "x264 preset")
	audio := fs.String("audio", "", "audio file to add to the video")
	vanilla := fs.String("vanilla", "", "vanilla resource pack directory (default: cache of `mcreplay assets`)")
	noNames := fs.Bool("no-names", false, "hide name tags")
	chat := fs.Bool("chat", false, "show chat messages")
	showSelf := fs.Bool("show-self", false, "show the recording player's model in first person modes")
	var packs multiFlag
	fs.Var(&packs, "pack", "extra resource pack (folder or .mcpack/.zip), can be repeated")
	// Allow the recording before or after the flags.
	var file string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		file, args = args[0], args[1:]
	}
	fs.Parse(args)
	if file == "" {
		file = fs.Arg(0)
	}
	if file == "" {
		fs.Usage()
		return errors.New("missing recording")
	}
	var W, H int
	if _, err := fmt.Sscanf(*size, "%dx%d", &W, &H); err != nil || W <= 0 || H <= 0 {
		return fmt.Errorf("bad -size %q", *size)
	}
	W, H = W&^1, H&^1 // yuv420p needs even sizes

	rp, err := world.Open(file)
	if err != nil {
		return err
	}
	defer rp.Close()
	start, err := parseTime(*from, rp.Markers)
	if err != nil {
		return err
	}
	end, err := parseTime(*to, rp.Markers)
	if err != nil {
		return err
	}
	if start < 0 {
		start = 0
	}
	if end < 0 || end > rp.Duration {
		end = rp.Duration
	}
	if end <= start {
		return fmt.Errorf("empty time range %v → %v (recording lasts %v)", start, end, rp.Duration)
	}

	pack, err := loadPacks(*vanilla, rp.Packs, packs)
	if err != nil {
		return err
	}
	mode, err := camera.Parse(*camSpec)
	if err != nil {
		return err
	}
	firstPerson := strings.HasPrefix(*camSpec, "pov") || strings.HasPrefix(*camSpec, "fp")
	r := render.New(pack, render.Options{Width: W, Height: H, SSAA: *ssaa, Distance: *dist,
		NameTags: !*noNames, HideSelf: firstPerson && !*showSelf, Clouds: true})

	if d, ok := mode.(*camera.Director); ok {
		fmt.Fprintln(os.Stderr, "analysing the recording for the director...")
		tl, err := camera.Analyze(rp, start, end, 250*time.Millisecond)
		if err != nil {
			return err
		}
		d.Timeline = tl
	}

	frame := func(t time.Duration) (*image.RGBA, error) {
		if err := rp.AdvanceTo(t); err != nil {
			return nil, err
		}
		s := rp.State
		cam, ok := mode.At(s, func(x, y, z int) bool { return r.Solid(s, x, y, z) })
		if !ok {
			cam = render.Camera{}
			if s.Self != nil {
				cam, _ = (&camera.POV{}).At(s, nil)
			}
		}
		if cam.FOV == 0 {
			cam.FOV = float32(*fov)
		}
		// In auto mode, hide the subject only when the camera is inside its head.
		r.Opt.HideSelf = firstPerson && !*showSelf
		if !firstPerson && s.Self != nil {
			p := render.EntityPose(s, s.Self)
			r.Opt.HideSelf = p.Pos.Add([3]float32{0, 1.62, 0}).Sub(cam.Pos).Len() < 0.6
		}
		img := r.Render(s, cam)
		if *chat {
			drawChat(img, s)
		}
		return img, nil
	}

	if *at != "" {
		t, err := parseTime(*at, rp.Markers)
		if err != nil {
			return err
		}
		if *out == "" {
			*out = strings.TrimSuffix(file, filepath.Ext(file)) + ".png"
		}
		img, err := frame(t)
		if err != nil {
			return err
		}
		return video.SavePNG(*out, img)
	}

	if *out == "" {
		*out = strings.TrimSuffix(file, filepath.Ext(file)) + ".mp4"
	}
	if strings.EqualFold(filepath.Ext(*out), ".png") {
		img, err := frame(start)
		if err != nil {
			return err
		}
		return video.SavePNG(*out, img)
	}
	w, err := video.Create(*out, video.Options{Width: W, Height: H, FPS: *fps, CRF: *crf, Preset: *preset, Audio: *audio})
	if err != nil {
		return err
	}
	total := int(float64(end-start) / *speed * float64(*fps) / float64(time.Second))
	began := time.Now()
	// Render in one goroutine, encode in another.
	frames := make(chan *image.RGBA, 2)
	errc := make(chan error, 1)
	go func() {
		var err error
		for img := range frames {
			if err == nil {
				err = w.WriteFrame(img)
			}
		}
		errc <- err
	}()
	var renderErr error
	for i := 0; i < total; i++ {
		if ctx.Err() != nil {
			renderErr = ctx.Err()
			break
		}
		t := start + time.Duration(float64(i)**speed*float64(time.Second)/float64(*fps))
		img, err := frame(t)
		if err != nil {
			renderErr = err
			break
		}
		frames <- img
		if i%10 == 0 || i == total-1 {
			el := time.Since(began)
			eta := time.Duration(float64(el) / float64(i+1) * float64(total-i-1))
			fmt.Fprintf(os.Stderr, "\rframe %d/%d  t=%5.1fs  %.1f fps  ETA %v   ", i+1, total, t.Seconds(),
				float64(i+1)/el.Seconds(), eta.Round(time.Second))
		}
	}
	close(frames)
	encErr := <-errc
	closeErr := w.Close()
	fmt.Fprintln(os.Stderr)
	if renderErr != nil {
		return renderErr
	}
	if encErr != nil {
		return encErr
	}
	if closeErr != nil {
		return closeErr
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d frames in %v)\n", *out, total, time.Since(began).Round(time.Second))
	return nil
}

// drawChat draws the chat lines of the last 10 seconds at the bottom left.
func drawChat(img *image.RGBA, s *world.State) {
	H := img.Bounds().Dy()
	scale := 1
	if H >= 700 {
		scale = 2
	}
	var lines []string
	for i := len(s.Chat) - 1; i >= 0 && len(lines) < 6; i-- {
		c := s.Chat[i]
		if s.Now-c.Time > 10*time.Second || c.Time > s.Now {
			if c.Time > s.Now {
				continue
			}
			break
		}
		lines = append(lines, stripFormatting(c.Text))
	}
	y := H - 40*scale
	for _, l := range lines {
		render.DrawText(img, 8, y, l, scale, false)
		y -= 15 * scale
	}
}

// stripFormatting removes Minecraft § colour codes.
func stripFormatting(s string) string {
	var b strings.Builder
	skip := false
	for _, r := range s {
		if skip {
			skip = false
			continue
		}
		if r == '§' {
			skip = true
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
