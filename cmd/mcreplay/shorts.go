package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Wyze3306/BedrockReplay/internal/shorts"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

const shortsUsage = `usage: mcreplay shorts session.mcrec [flags]

Monte automatiquement un short vertical (1080x1920, musique et effets) à partir
d'un enregistrement : détection des kills, ralentis, caméras, textes, son.

Templates :
  auto       choisit selon le contenu (explosion > combat > construction)
  fight      combat : intro, caméra épaule, kill-cams au ralenti, compteur
  build      timelapse de construction en orbite, compteur de blocs
  explosion  plan large, POV de la victime, compte à rebours, explosion

`

func cmdShorts(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("shorts", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, shortsUsage); fs.PrintDefaults() }
	out := fs.String("o", "", "output video (default: <recording>.short.mp4)")
	tpl := fs.String("template", "auto", "auto, fight, build or explosion")
	subject := fs.String("subject", "", "player the short is about (default: the recording player)")
	victim := fs.String("victim", "", "explosion: player shown in first person before the blast")
	hook := fs.String("hook", "", `opening caption ("\n" = new line)`)
	sub := fs.String("sub", "", "small line under the hook")
	outro := fs.String("outro", "", "closing caption")
	size := fs.String("size", "720x1280", "render size (upscaled to -out-size)")
	outSize := fs.String("out-size", "1080x1920", "video size")
	fps := fs.Int("fps", 30, "frames per second")
	ssaa := fs.Int("ssaa", 2, "supersampling")
	maxLen := fs.Duration("max", 35*time.Second, "maximum length")
	seed := fs.Int64("seed", 1, "random seed (music, camera angles)")
	vanilla := fs.String("vanilla", "", "vanilla resource pack directory")
	analyze := fs.Bool("analyze", false, "only print the detected events")
	var packs multiFlag
	fs.Var(&packs, "pack", "extra resource pack, can be repeated")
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
	if *analyze {
		a, err := shorts.Analyze(file)
		if err != nil {
			return err
		}
		names := map[shorts.EventKind]string{shorts.Hurt: "hurt", shorts.Death: "death", shorts.Explosion: "explosion", shorts.Marker: "marker"}
		fmt.Printf("recording %v, player %s\n", a.Duration.Round(time.Millisecond), a.Self)
		for _, e := range a.Events {
			fmt.Printf("%9v  %-9s %-12s by %-12s %s\n", e.T.Round(time.Millisecond), names[e.Kind], e.Victim, e.Attacker, e.Label)
		}
		n := 0
		for _, b := range a.Blocks {
			n += b.Count
		}
		fmt.Printf("%d block changes, build centre %v radius %.1f top %.0f\n", n, a.BuildCentre, a.BuildRadius, a.BuildTop)
		return nil
	}
	var o shorts.Options
	if _, err := fmt.Sscanf(*size, "%dx%d", &o.Width, &o.Height); err != nil {
		return fmt.Errorf("bad -size %q", *size)
	}
	if _, err := fmt.Sscanf(*outSize, "%dx%d", &o.OutW, &o.OutH); err != nil {
		return fmt.Errorf("bad -out-size %q", *outSize)
	}
	o.Width, o.Height, o.OutW, o.OutH = o.Width&^1, o.Height&^1, o.OutW&^1, o.OutH&^1
	rp, err := world.Open(file)
	if err != nil {
		return err
	}
	recorded := rp.Packs
	rp.Close()
	pack, err := loadPacks(*vanilla, recorded, packs)
	if err != nil {
		return err
	}
	if *out == "" {
		*out = strings.TrimSuffix(file, ".mcrec") + ".short.mp4"
	}
	o.File, o.Out, o.Pack = file, *out, pack
	o.Template, o.Subject, o.Victim = *tpl, *subject, *victim
	o.Hook = strings.ReplaceAll(*hook, `\n`, "\n")
	o.Sub, o.Outro = *sub, strings.ReplaceAll(*outro, `\n`, "\n")
	o.FPS, o.SSAA, o.MaxLen, o.Seed = *fps, *ssaa, *maxLen, *seed
	_ = ctx
	if err := shorts.Make(o); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "wrote", *out)
	return nil
}
