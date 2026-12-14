// Command bot is a scripted Bedrock client used to generate test recordings. It sends the same packets
// as a real player: movement (PlayerAuthInput), arm swings, attacks on other players, chat, and
// sub-chunk requests. It also applies the knockback the server sends, so fights look real.
//
// Modes:
//
//	circle, line, still   simple movements around the spawn (test bench)
//	fight                 chase a target (or the nearest player) and hit it, strafing and jumping
//	flee                  run away from a target
//	path                  walk through waypoints (-path "x,z;x,z", relative to the spawn), then idle
package main

import (
	"encoding/base64"
	"flag"
	"fmt"
	"image"
	"image/draw"
	_ "image/png"
	"log"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const eyeHeight = 1.62

type other struct {
	name string
	rid  uint64
	pos  mgl32.Vec3 // feet
	dead bool
}

type world struct {
	mu      sync.Mutex
	others  map[uint64]*other
	byUID   map[int64]uint64
	vel     mgl32.Vec3 // knockback received, blocks per tick
	dead    bool
	selfRID uint64
}

func main() {
	addr := flag.String("addr", "127.0.0.1:19140", "server address")
	name := flag.String("name", "Bot", "player name")
	mode := flag.String("mode", "circle", "movement: circle, line, still, fight, flee, path")
	radius := flag.Float64("r", 6, "circle radius / line half-length")
	dur := flag.Duration("t", 20*time.Second, "how long to play")
	phase := flag.Float64("phase", 0, "start phase (radians)")
	cx := flag.Float64("cx", 0, "path centre X offset from spawn")
	cz := flag.Float64("cz", 0, "path centre Z offset from spawn")
	skin := flag.String("skin", "", "64x64 PNG skin")
	say := flag.String("say", "", "chat messages to send, e.g. \"3s=!seek 0:15,8s=!pause\"")
	target := flag.String("target", "", "fight/flee: player to chase (default: nearest)")
	allies := flag.String("allies", "", "fight: comma-separated players never attacked")
	skill := flag.Float64("skill", 0.6, "fight: 0..1, attack rate, aim and speed")
	startAfter := flag.Duration("start", 0, "stay idle this long before acting")
	path := flag.String("path", "", "path: waypoints x,z;x,z relative to the spawn")
	speed := flag.Float64("speed", 4.3, "walking speed (blocks/s)")
	seed := flag.Int64("seed", 1, "random seed")
	tint := flag.String("tint", "", "recolour the skin's clothes: shirt colour RRGGBB")
	tint2 := flag.String("tint2", "", "recolour the skin's trousers: RRGGBB")
	bound := flag.String("bound", "", "fight/flee: stay inside this circle, \"x,z,r\" relative to the spawn (the bot has no block collisions)")
	flag.Parse()
	rng := rand.New(rand.NewSource(*seed))

	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: *name}}
	if *skin != "" {
		if err := setSkin(&d.ClientData, *skin, *tint, *tint2); err != nil {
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
	start := gd.PlayerPosition.Sub(mgl32.Vec3{0, eyeHeight, 0}) // feet
	log.Printf("%s spawned at %v", *name, start)
	var boundC [2]float32
	var boundR float32
	hasBound := false
	if *bound != "" {
		var x, z, r float32
		if _, err := fmt.Sscanf(*bound, "%f,%f,%f", &x, &z, &r); err == nil && r > 0 {
			boundC, boundR, hasBound = [2]float32{x, z}, r, true
		}
	}

	w := &world{others: map[uint64]*other{}, byUID: map[int64]uint64{}, selfRID: gd.EntityRuntimeID}
	go readLoop(conn, w)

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
	var waypoints []mgl32.Vec3
	for _, p := range strings.Split(*path, ";") {
		xs, zs, ok := strings.Cut(p, ",")
		if !ok {
			continue
		}
		x, _ := strconv.ParseFloat(strings.TrimSpace(xs), 64)
		z, _ := strconv.ParseFloat(strings.TrimSpace(zs), 64)
		waypoints = append(waypoints, start.Add(mgl32.Vec3{float32(x), 0, float32(z)}))
	}
	allySet := map[string]bool{}
	for _, a := range strings.Split(*allies, ",") {
		allySet[strings.ToLower(strings.TrimSpace(a))] = true
	}

	ground := start[1]
	centre := mgl32.Vec3{start[0] + float32(*cx), start[1], start[2] + float32(*cz)}
	pos := start
	if *mode == "fight" || *mode == "flee" || *mode == "path" {
		pos = centre // start there instead of at the spawn
	}
	var vel mgl32.Vec3 // own horizontal intent + vertical, blocks/tick
	yaw, pitch := gd.Yaw, gd.Pitch
	t0 := time.Now()
	tick := uint64(0)
	nextAttack := time.Duration(0)
	strafeDir := float32(1)
	wp := 0
	var deadSince time.Time
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		el := time.Since(t0)
		if el > *dur {
			break
		}
		w.mu.Lock()
		kb := w.vel
		w.vel = mgl32.Vec3{}
		dead := w.dead
		w.mu.Unlock()
		if dead {
			if deadSince.IsZero() {
				deadSince = time.Now()
				log.Printf("%s died", *name)
			}
			if time.Since(deadSince) > 2*time.Second {
				break
			}
			continue
		}
		s := el.Seconds()
		onGround := pos[1] <= ground+1e-3
		if kb != (mgl32.Vec3{}) {
			vel = kb
			onGround = false
		}
		var want mgl32.Vec3 // desired horizontal move this tick
		jump, sneak, swing := false, false, false
		look := mgl32.Vec3{}
		hasLook := false
		maxStep := float32(*speed / 20)
		active := el >= *startAfter

		switch *mode {
		case "circle", "line", "still":
			var p mgl32.Vec3
			switch *mode {
			case "circle":
				a := *phase + s*0.35
				p = centre.Add(mgl32.Vec3{float32(math.Cos(a) * *radius), 0, float32(math.Sin(a) * *radius)})
			case "line":
				p = centre.Add(mgl32.Vec3{float32(math.Sin(s*0.4) * *radius), 0, 0})
			default:
				p = centre
			}
			want = p.Sub(pos)
			want[1] = 0
			jump = math.Mod(s, 4) < 0.05
			sneak = math.Mod(s, 7) > 5.5
			swing = tick%15 == 0
		case "fight", "flee":
			tgt := w.pick(*target, pos, allySet, *name)
			if os.Getenv("BOT_DEBUG") != "" && tick%40 == 0 {
				if tgt != nil {
					log.Printf("%s at %.1f target %s at %.1f dist %.1f active %v", *name, pos, tgt.name, tgt.pos, tgt.pos.Sub(pos).Len(), active)
				} else {
					log.Printf("%s at %.1f no target (%d known)", *name, pos, len(w.others))
				}
			}
			if tgt == nil || !active {
				break
			}
			to := tgt.pos.Sub(pos)
			to[1] = 0
			dist := to.Len()
			look, hasLook = tgt.pos.Add(mgl32.Vec3{0, eyeHeight * 0.85, 0}), true
			if *mode == "flee" {
				if dist < 14 {
					want = to.Mul(-1)
					if want.Len() > 0 {
						want = want.Normalize().Mul(maxStep * 1.25)
					}
					// Look back over the shoulder now and then.
					hasLook = math.Mod(s, 3) < 0.6
					if !hasLook {
						look = pos.Add(want.Mul(20)).Add(mgl32.Vec3{0, eyeHeight, 0})
						hasLook = true
					}
					jump = rng.Float64() < 0.03
				}
				break
			}
			if dist > 0.01 {
				dir := to.Normalize()
				side := mgl32.Vec3{-dir[2], 0, dir[0]}
				if rng.Float64() < 0.02 {
					strafeDir = -strafeDir
				}
				switch {
				case dist > 2.6:
					want = dir.Mul(maxStep * float32(1+0.3**skill)) // sprint in
					if rng.Float64() < 0.04 {
						jump = true
					}
				case dist < 1.6:
					want = dir.Mul(-maxStep * 0.6).Add(side.Mul(strafeDir * maxStep * 0.5))
				default:
					want = side.Mul(strafeDir * maxStep * 0.7).Add(dir.Mul(maxStep * 0.2))
					if rng.Float64() < 0.05**skill {
						jump = true // critical hits come from falling
					}
				}
			}
			if dist <= 3.4 && el >= nextAttack {
				gap := time.Duration((0.85 - 0.45**skill) * float64(time.Second))
				nextAttack = el + gap + time.Duration(rng.Float64()*0.25*float64(time.Second))
				swing = true
				if rng.Float64() < 0.55+0.4**skill {
					attack(conn, gd.EntityRuntimeID, tgt.rid, pos)
				}
			}
		case "path":
			if !active {
				break
			}
			if wp < len(waypoints) {
				to := waypoints[wp].Sub(pos)
				to[1] = 0
				if to.Len() < 0.3 {
					wp++
				} else {
					want = to
				}
			} else {
				// Idle: look around slowly.
				yaw += float32(math.Sin(s*0.8)) * 2
			}
		}
		// Stay inside the bound: slide along its edge instead of walking out.
		if hasBound {
			c := mgl32.Vec3{start[0] + boundC[0], pos[1], start[2] + boundC[1]}
			rad := pos.Sub(c)
			rad[1] = 0
			if d := rad.Len(); d > boundR-1.5 && d > 0.01 {
				n := rad.Mul(1 / d)
				if out := want.Dot(n); out > 0 {
					tan := mgl32.Vec3{-n[2], 0, n[0]}
					if want.Dot(tan) < 0 {
						tan = tan.Mul(-1)
					}
					l := want.Len()
					want = want.Sub(n.Mul(out)).Add(tan.Mul(l * 0.6))
				}
				if d > boundR {
					want = want.Sub(n.Mul(maxStep * 0.5))
				}
			}
		}
		// Limit the walking speed.
		if l := want.Len(); l > maxStep*1.4 {
			want = want.Mul(maxStep * 1.4 / l)
		}
		if onGround {
			vel[0], vel[2] = vel[0]*0.4+want[0]*0.6, vel[2]*0.4+want[2]*0.6
			vel[1] = 0
			if jump {
				vel[1] = 0.42
			}
		} else {
			vel[0], vel[2] = vel[0]*0.91+want[0]*0.09, vel[2]*0.91+want[2]*0.09
		}
		prev := pos
		pos = pos.Add(vel)
		if !onGround || vel[1] > 0 {
			vel[1] = (vel[1] - 0.08) * 0.98
		}
		if pos[1] < ground {
			pos[1], vel[1] = ground, 0
		}
		move := pos.Sub(prev)
		if hasLook {
			eye := pos.Add(mgl32.Vec3{0, eyeHeight, 0})
			dl := look.Sub(eye)
			ty := float32(math.Atan2(-float64(dl[0]), float64(dl[2])) * 180 / math.Pi)
			tp := float32(-math.Atan2(float64(dl[1]), math.Hypot(float64(dl[0]), float64(dl[2]))) * 180 / math.Pi)
			yaw += wrap(ty-yaw) * 0.5
			pitch += (tp - pitch) * 0.5
		} else if h := math.Hypot(float64(move[0]), float64(move[2])); h > 1e-3 {
			ty := float32(math.Atan2(-float64(move[0]), float64(move[2])) * 180 / math.Pi)
			yaw += wrap(ty-yaw) * 0.35
			pitch *= 0.9
		}
		flags := protocol.NewInputFlags(packet.InputFlagCount)
		if sneak {
			flags.Set(packet.InputFlagSneaking)
		}
		if jump && onGround {
			flags.Set(packet.InputFlagJumping)
			flags.Set(packet.InputFlagStartJumping)
		}
		if math.Hypot(float64(move[0]), float64(move[2])) > float64(maxStep)*1.05 {
			flags.Set(packet.InputFlagSprinting)
		}
		_ = conn.WritePacket(&packet.PlayerAuthInput{
			Pitch: pitch, Yaw: yaw, HeadYaw: yaw, Position: pos.Add(mgl32.Vec3{0, eyeHeight, 0}), Delta: move,
			MoveVector: mgl32.Vec2{0, 1}, InputData: flags, InputMode: packet.InputModeMouse,
			PlayMode: packet.PlayModeNormal, Tick: tick,
		})
		if swing {
			_ = conn.WritePacket(&packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: gd.EntityRuntimeID})
		}
		tick++
	}
	log.Printf("%s done", *name)
}

func wrap(a float32) float32 {
	return float32(math.Mod(float64(a)+540, 360) - 180)
}

func attack(conn *minecraft.Conn, self, target uint64, pos mgl32.Vec3) {
	_ = conn.WritePacket(&packet.InventoryTransaction{TransactionData: &protocol.UseItemOnEntityTransactionData{
		TargetEntityRuntimeID: target,
		ActionType:            protocol.UseItemOnEntityActionAttack,
		Position:              pos.Add(mgl32.Vec3{0, eyeHeight, 0}),
	}})
}

// pick returns the named target, or the nearest living player that is not an ally.
func (w *world) pick(name string, pos mgl32.Vec3, allies map[string]bool, self string) *other {
	w.mu.Lock()
	defer w.mu.Unlock()
	var best *other
	bestD := float32(math.MaxFloat32)
	for _, o := range w.others {
		if o.dead || allies[strings.ToLower(o.name)] || strings.EqualFold(o.name, self) {
			continue
		}
		if name != "" && strings.EqualFold(o.name, name) {
			return o
		}
		if name != "" {
			continue
		}
		if d := o.pos.Sub(pos).Len(); d < bestD {
			best, bestD = o, d
		}
	}
	return best
}

func readLoop(conn *minecraft.Conn, w *world) {
	for {
		pk, err := conn.ReadPacket()
		if err != nil {
			return
		}
		w.mu.Lock()
		switch pk := pk.(type) {
		case *packet.LevelChunk:
			// Like the real game, request the sub-chunks of chunks sent in sub-chunk request mode.
			if limit, ok := pk.SubChunkLimit.Value(); ok {
				var offsets []protocol.SubChunkOffset
				for y := int32(0); y <= limit && y < 24; y++ {
					offsets = append(offsets, protocol.SubChunkOffset{0, int8(y), 0})
				}
				go conn.WritePacket(&packet.SubChunkRequest{
					Dimension: pk.Dimension,
					Position:  protocol.SubChunkPos{pk.Position[0], -4, pk.Position[1]},
					Offsets:   offsets,
				})
			}
		case *packet.AddPlayer:
			w.others[pk.EntityRuntimeID] = &other{name: pk.Username, rid: pk.EntityRuntimeID, pos: pk.Position.Sub(mgl32.Vec3{0, eyeHeight, 0})}
			w.byUID[int64(pk.EntityRuntimeID)] = pk.EntityRuntimeID
		case *packet.MovePlayer:
			if o := w.others[pk.EntityRuntimeID]; o != nil {
				o.pos = pk.Position.Sub(mgl32.Vec3{0, eyeHeight, 0})
			}
		case *packet.MoveActorAbsolute:
			if o := w.others[pk.EntityRuntimeID]; o != nil {
				o.pos = pk.Position.Sub(mgl32.Vec3{0, eyeHeight, 0})
			}
		case *packet.RemoveActor:
			for rid, o := range w.others {
				if int64(rid) == pk.EntityUniqueID {
					o.dead = true
					delete(w.others, rid)
				}
			}
		case *packet.ActorEvent:
			if pk.EventType == packet.ActorEventDeath {
				if pk.EntityRuntimeID == w.selfRID {
					w.dead = true
				} else if o := w.others[pk.EntityRuntimeID]; o != nil {
					o.dead = true
				}
			}
		case *packet.SetHealth:
			if pk.Health <= 0 {
				w.dead = true
			}
		case *packet.UpdateAttributes:
			if pk.EntityRuntimeID == w.selfRID {
				for _, a := range pk.Attributes {
					if a.Name == "minecraft:health" && a.Value <= 0 {
						w.dead = true
					}
				}
			}
		case *packet.Respawn:
			if pk.State == packet.RespawnStateSearchingForSpawn {
				w.dead = true
			}
		case *packet.SetActorMotion:
			if pk.EntityRuntimeID == w.selfRID {
				w.vel = pk.Velocity
			}
		}
		w.mu.Unlock()
	}
}

func setSkin(cd *login.ClientData, path, tint, tint2 string) error {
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
	recolour(rgba, tint, [][4]int{{16, 16, 40, 32}, {40, 16, 56, 32}, {32, 48, 48, 64}, {16, 32, 40, 48}, {40, 32, 56, 48}, {48, 48, 64, 64}})
	recolour(rgba, tint2, [][4]int{{0, 16, 16, 32}, {16, 48, 32, 64}, {0, 32, 16, 48}, {0, 48, 16, 64}})
	cd.SkinData = base64.StdEncoding.EncodeToString(rgba.Pix)
	cd.SkinImageWidth, cd.SkinImageHeight = rgba.Bounds().Dx(), rgba.Bounds().Dy()
	geo := "geometry.humanoid.custom"
	if strings.Contains(path, "alex") {
		geo = "geometry.humanoid.customSlim"
	}
	cd.SkinResourcePatch = base64.StdEncoding.EncodeToString([]byte(`{"geometry":{"default":"` + geo + `"}}`))
	cd.SkinID = "custom_" + path
	return nil
}

// recolour tints the clothes pixels of skin regions (x0, y0, x1, y1), keeping their shading.
// Skin-coloured pixels (hands, neck) are left alone.
func recolour(img *image.RGBA, hex string, regions [][4]int) {
	if len(hex) != 6 {
		return
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return
	}
	tr, tg, tb := float64(v>>16&255), float64(v>>8&255), float64(v&255)
	for _, rg := range regions {
		for y := rg[1]; y < rg[3] && y < img.Bounds().Dy(); y++ {
			for x := rg[0]; x < rg[2]; x++ {
				o := img.PixOffset(x, y)
				r, g, b, a := float64(img.Pix[o]), float64(img.Pix[o+1]), float64(img.Pix[o+2]), img.Pix[o+3]
				if a == 0 || (r > g && g > b && r > 90 && r-b > 40) {
					continue
				}
				l := (0.3*r + 0.59*g + 0.11*b) / 128
				img.Pix[o] = uint8(math.Min(255, tr*l))
				img.Pix[o+1] = uint8(math.Min(255, tg*l))
				img.Pix[o+2] = uint8(math.Min(255, tb*l))
			}
		}
	}
}
