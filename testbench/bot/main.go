// Command bot is a scripted Bedrock client used to generate test recordings: it walks, looks around,
// jumps, sneaks and swings its arm, like a player would.
package main

import (
	"encoding/base64"
	"flag"
	"image"
	"image/draw"
	_ "image/png"
	"log"
	"math"
	"os"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:19140", "server address")
	name := flag.String("name", "Bot", "player name")
	mode := flag.String("mode", "circle", "movement: circle, line, still")
	radius := flag.Float64("r", 6, "circle radius / line half-length")
	dur := flag.Duration("t", 20*time.Second, "how long to play")
	phase := flag.Float64("phase", 0, "start phase (radians)")
	cx := flag.Float64("cx", 0, "path centre X offset from spawn")
	cz := flag.Float64("cz", 0, "path centre Z offset from spawn")
	skin := flag.String("skin", "", "64x64 PNG skin")
	say := flag.String("say", "", "chat messages to send, e.g. \"3s=!seek 0:15,8s=!pause\"")
	flag.Parse()

	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: *name}}
	if *skin != "" {
		if err := setSkin(&d.ClientData, *skin); err != nil {
			log.Fatal(err)
		}
	}
	conn, err := d.Dial("raknet", *addr)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	if err := conn.DoSpawn(); err != nil {
		log.Fatal(err)
	}
	gd := conn.GameData()
	start := gd.PlayerPosition // eye position
	log.Printf("%s spawned at %v", *name, start)

	go func() {
		for {
			pk, err := conn.ReadPacket()
			if err != nil {
				return
			}
			// Like the real game, request the sub-chunks of chunks sent in sub-chunk request mode.
			if lc, ok := pk.(*packet.LevelChunk); ok {
				if limit, ok := lc.SubChunkLimit.Value(); ok {
					var offsets []protocol.SubChunkOffset
					for y := int32(0); y <= limit && y < 24; y++ {
						offsets = append(offsets, protocol.SubChunkOffset{0, int8(y), 0})
					}
					_ = conn.WritePacket(&packet.SubChunkRequest{
						Dimension: lc.Dimension,
						Position:  protocol.SubChunkPos{lc.Position[0], -4, lc.Position[1]},
						Offsets:   offsets,
					})
				}
			}
		}
	}()
	_ = conn.WritePacket(&packet.Text{TextType: packet.TextTypeChat, SourceName: *name, Message: "hello from " + *name, XUID: ""})
	for _, item := range strings.Split(*say, ",") {
		at, msg, ok := strings.Cut(item, "=")
		d, err := time.ParseDuration(at)
		if !ok || err != nil {
			continue
		}
		time.AfterFunc(d, func() {
			_ = conn.WritePacket(&packet.Text{TextType: packet.TextTypeChat, SourceName: *name, Message: msg})
		})
	}

	centre := mgl32.Vec3{start[0] + float32(*cx), start[1], start[2] + float32(*cz)}
	t0 := time.Now()
	tick := uint64(0)
	prev := start
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		el := time.Since(t0)
		if el > *dur {
			break
		}
		s := el.Seconds()
		var pos mgl32.Vec3
		switch *mode {
		case "circle":
			a := *phase + s*0.35
			pos = centre.Add(mgl32.Vec3{float32(math.Cos(a) * *radius), 0, float32(math.Sin(a) * *radius)})
		case "line":
			pos = centre.Add(mgl32.Vec3{float32(math.Sin(s*0.4) * *radius), 0, 0})
		default:
			pos = centre
		}
		// Small jumps every 4 seconds.
		jp := math.Mod(s, 4)
		if jp < 0.6 {
			pos[1] += float32(math.Sin(jp/0.6*math.Pi) * 1.1)
		}
		d := pos.Sub(prev)
		yaw := float32(math.Atan2(-float64(d[0]), float64(d[2])) * 180 / math.Pi)
		if d.Len() < 1e-4 {
			yaw = float32(s * 40)
		}
		pitch := float32(math.Sin(s*0.7) * 20)
		flags := protocol.NewInputFlags(packet.InputFlagCount)
		if math.Mod(s, 7) > 5.5 {
			flags.Set(packet.InputFlagSneaking)
		}
		_ = conn.WritePacket(&packet.PlayerAuthInput{
			Pitch: pitch, Yaw: yaw, HeadYaw: yaw, Position: pos, Delta: d,
			MoveVector: mgl32.Vec2{0, 1}, InputData: flags, InputMode: packet.InputModeMouse,
			PlayMode: packet.PlayModeNormal, Tick: tick,
		})
		if tick%15 == 0 {
			_ = conn.WritePacket(&packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: gd.EntityRuntimeID})
		}
		prev = pos
		tick++
	}
	log.Printf("%s done", *name)
}

func setSkin(cd *login.ClientData, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return err
	}
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	cd.SkinData = base64.StdEncoding.EncodeToString(rgba.Pix)
	cd.SkinImageWidth, cd.SkinImageHeight = rgba.Bounds().Dx(), rgba.Bounds().Dy()
	cd.SkinResourcePatch = base64.StdEncoding.EncodeToString([]byte(`{"geometry":{"default":"geometry.humanoid.custom"}}`))
	cd.SkinID = "custom_" + path
	return nil
}
