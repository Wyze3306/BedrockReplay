// Package replayserver replays a recording into the real Minecraft client. The viewer joins as a
// spectator and watches the session happen again: the world, every entity and the player who recorded,
// shown as a normal player. Chat commands control playback (!pause, !speed 2, !seek 1:30, !cam auto...),
// and the game's own camera can be driven by the same camera modes as the video renderer, so the real
// client (with its shaders, ray tracing or texture packs) can be used to film.
package replayserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"github.com/sandertv/gophertunnel/minecraft/resource"

	"github.com/Wyze3306/BedrockReplay/internal/camera"
	"github.com/Wyze3306/BedrockReplay/internal/decode"
	"github.com/Wyze3306/BedrockReplay/internal/recfile"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

// Config configures the replay server.
type Config struct {
	File   string
	Listen string
	Speed  float64
	From   time.Duration
	Loop   bool
	Auth   bool // require Xbox Live authentication of viewers
	Log    *slog.Logger
}

// fakeRID is the runtime and unique ID given to the player who recorded, seen as another player.
const fakeRID = 1<<40 + 7

// session holds what every viewer needs from the start of the recording.
type session struct {
	meta     recfile.Meta
	duration time.Duration
	markers  []world.Marker
	start    *packet.StartGame
	items    []protocol.ItemEntry
	dims     []protocol.DimensionDefinition
	shapes   protocol.VoxelShapes
	radius   int32
	packs    []*resource.Pack
	timeline *camera.Timeline
}

func scan(file string) (*session, error) {
	rp, err := world.Open(file)
	if err != nil {
		return nil, err
	}
	defer rp.Close()
	s := &session{meta: rp.Meta, duration: rp.Duration, markers: rp.Markers, radius: 12}
	for _, p := range rp.Packs {
		pack, err := resource.Read(bytes.NewReader(p.Zip))
		if err != nil {
			continue
		}
		if p.Header.ContentKey != "" {
			pack = pack.WithContentKey(p.Header.ContentKey)
		}
		s.packs = append(s.packs, pack)
	}
	dec := decode.New()
	_, err = decode.ReadFile(file, dec, func(ev decode.Event) bool {
		switch pk := ev.Packet.(type) {
		case *packet.StartGame:
			s.start = pk
		case *packet.ItemRegistry:
			s.items = pk.Items
		case *packet.DimensionData:
			s.dims = pk.Definitions
		case *packet.VoxelShapes:
			s.shapes = protocol.VoxelShapes{Shapes: pk.Shapes, NameMap: pk.NameMap, CustomShapeCount: pk.CustomShapeCount}
		case *packet.ChunkRadiusUpdated:
			s.radius = pk.ChunkRadius
		case *packet.PlayerAuthInput:
			return false // in game: everything needed has been seen
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	if s.start == nil {
		return nil, errors.New("the recording has no StartGame packet")
	}
	return s, nil
}

// Run starts the replay server and blocks until ctx is cancelled.
func Run(ctx context.Context, cfg Config) error {
	if cfg.Speed <= 0 {
		cfg.Speed = 1
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	sess, err := scan(cfg.File)
	if err != nil {
		return err
	}
	l, err := minecraft.ListenConfig{
		AuthenticationDisabled: !cfg.Auth,
		StatusProvider:         minecraft.NewStatusProvider("Replay: "+sess.meta.PlayerName, "mcreplay"),
		ResourcePacks:          sess.packs,
		TexturePacksRequired:   len(sess.packs) > 0,
	}.Listen("raknet", cfg.Listen)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); l.Close() }()
	cfg.Log.Info("replay server ready: add this server in Minecraft and join it",
		"address", cfg.Listen, "recording", cfg.File, "duration", sess.duration.Round(time.Second))
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func(conn *minecraft.Conn) {
			defer conn.Close()
			v := &viewer{cfg: cfg, sess: sess, conn: conn, log: cfg.Log.With("viewer", conn.IdentityData().DisplayName)}
			if err := v.run(ctx); err != nil && !errors.Is(err, io.EOF) {
				v.log.Info("viewer left", "reason", err)
			}
		}(c.(*minecraft.Conn))
	}
}

type command struct {
	name string
	arg  string
}

type viewer struct {
	cfg  Config
	sess *session
	conn *minecraft.Conn
	log  *slog.Logger

	cmds chan command
	subs chan *packet.SubChunkRequest

	// Replay clock.
	speed      float64
	paused     bool
	baseReal   time.Time
	baseReplay time.Duration

	f       *os.File
	r       *recfile.Reader
	dec     *decode.Decoder
	state   *world.State
	started bool // past the recorded StartGame

	selfRID    uint64
	selfUnique int64
	fakeUUID   uuid.UUID
	fakeAdded  bool
	fakePos    mgl32.Vec3

	cache   map[[4]int32]protocol.SubChunkEntry
	pending map[[4]int32][]pendingSub

	cam     camera.Mode
	camName string
	lastHUD time.Time
	lastCam time.Time
}

type pendingSub struct {
	dim    int32
	pos    protocol.SubChunkPos
	offset protocol.SubChunkOffset
}

func (v *viewer) now() time.Duration {
	if v.paused {
		return v.baseReplay
	}
	return v.baseReplay + time.Duration(float64(time.Since(v.baseReal))*v.speed)
}

func (v *viewer) rebase(t time.Duration) {
	v.baseReplay, v.baseReal = t, time.Now()
}

func (v *viewer) run(ctx context.Context) error {
	sg := v.sess.start
	v.selfRID, v.selfUnique = sg.EntityRuntimeID, sg.EntityUniqueID
	gd := minecraft.GameData{
		WorldName:                    "Replay: " + v.sess.meta.PlayerName,
		WorldSeed:                    sg.WorldSeed,
		Difficulty:                   sg.Difficulty,
		EntityUniqueID:               sg.EntityUniqueID,
		EntityRuntimeID:              sg.EntityRuntimeID,
		PlayerGameMode:               packet.GameTypeSpectator,
		PersonaDisabled:              sg.PersonaDisabled,
		CustomSkinsDisabled:          sg.CustomSkinsDisabled,
		BaseGameVersion:              sg.BaseGameVersion,
		PlayerPosition:               sg.PlayerPosition,
		Pitch:                        sg.Pitch,
		Yaw:                          sg.Yaw,
		Dimension:                    sg.Dimension,
		WorldSpawn:                   sg.WorldSpawn,
		WorldGameMode:                sg.WorldGameMode,
		GameRules:                    sg.GameRules,
		Time:                         sg.Time,
		DayCycleLockTime:             sg.DayCycleLockTime,
		CustomBlocks:                 sg.Blocks,
		Items:                        v.sess.items,
		PlayerMovementSettings:       sg.PlayerMovementSettings,
		ServerAuthoritativeInventory: sg.ServerAuthoritativeInventory,
		Experiments:                  sg.Experiments,
		PlayerPermissions:            1,
		ChunkRadius:                  v.sess.radius,
		ClientSideGeneration:         false,
		UseBlockNetworkIDHashes:      sg.UseBlockNetworkIDHashes,
		PropertyData:                 sg.PropertyData,
		Dimensions:                   v.sess.dims,
		VoxelShapes:                  v.sess.shapes,
	}
	if err := v.conn.StartGameContext(ctx, gd); err != nil {
		return fmt.Errorf("start game: %w", err)
	}
	v.log.Info("viewer joined")
	_ = v.conn.WritePacket(&packet.CameraPresets{Presets: []protocol.CameraPreset{{Name: "minecraft:free"}}})

	v.cmds = make(chan command, 16)
	v.subs = make(chan *packet.SubChunkRequest, 256)
	go v.readLoop()

	v.speed = v.cfg.Speed
	v.say("§eReplay de §f%s§e (%s). Commandes : §f!help", v.sess.meta.PlayerName, fmtDur(v.sess.duration))
	target := v.cfg.From
	for {
		if err := v.restart(); err != nil {
			return err
		}
		err := v.play(ctx, target)
		v.close()
		var s seekTo
		switch {
		case errors.As(err, &s):
			target = time.Duration(s)
			v.clearClient()
		case err == nil && v.cfg.Loop:
			target = 0
			v.clearClient()
		case err == nil:
			v.say("§eFin du replay. §f!seek 0§e pour recommencer.")
			// Stay connected until the viewer seeks or leaves.
			for {
				select {
				case <-ctx.Done():
					return nil
				case c, ok := <-v.cmds:
					if !ok {
						return io.EOF
					}
					if t, ok := v.seekTarget(c, v.sess.duration); ok {
						target = t
						v.clearClient()
						goto next
					}
					v.command(c)
				case req := <-v.subs:
					v.subChunkRequest(req)
				}
			}
		default:
			return err
		}
	next:
	}
}

type seekTo time.Duration

func (s seekTo) Error() string { return "seek" }

func (v *viewer) restart() error {
	f, err := os.Open(v.cfg.File)
	if err != nil {
		return err
	}
	r, err := recfile.Open(f)
	if err != nil {
		f.Close()
		return err
	}
	v.f, v.r, v.dec = f, r, decode.New()
	v.state = world.New()
	v.state.SelfName = v.sess.meta.PlayerName
	v.started, v.fakeAdded = false, false
	v.cache = map[[4]int32]protocol.SubChunkEntry{}
	v.pending = map[[4]int32][]pendingSub{}
	return nil
}

func (v *viewer) close() {
	if v.r != nil {
		v.r.Close()
		v.f.Close()
		v.r = nil
	}
}

// clearClient removes every entity the viewer knows before a seek.
func (v *viewer) clearClient() {
	if v.state == nil {
		return
	}
	for _, e := range v.state.Entities {
		if e != v.state.Self {
			_ = v.conn.WritePacket(&packet.RemoveActor{EntityUniqueID: entityUnique(e)})
		}
	}
	if v.fakeAdded {
		_ = v.conn.WritePacket(&packet.RemoveActor{EntityUniqueID: fakeRID})
	}
}

func entityUnique(e *world.Entity) int64 {
	if e.UniqueID != 0 {
		return e.UniqueID
	}
	return int64(e.RuntimeID)
}

// play sends the recording from the start, fast-forwarding to `from`, then in real time.
func (v *viewer) play(ctx context.Context, from time.Duration) error {
	fast := from > 0
	if fast {
		v.say("§7avance rapide jusqu'à %s...", fmtDur(from))
	}
	v.rebase(from)
	for {
		rec, err := v.r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if fast && rec.Time >= from {
			fast = false
			v.snapshot()
			v.rebase(from)
		}
		if !fast {
			if err := v.waitUntil(ctx, rec.Time); err != nil {
				return err
			}
		}
		ev := v.dec.Decode(rec)
		v.handle(ev, fast)
		if ev.Packet != nil || rec.Kind == recfile.KindMarker {
			v.state.Apply(ev)
		}
		if fast {
			// Keep the connection serviced while fast-forwarding.
			select {
			case req := <-v.subs:
				v.subChunkRequest(req)
			default:
			}
		}
	}
}

// waitUntil sleeps until the replay clock reaches t, handling commands and the camera meanwhile.
func (v *viewer) waitUntil(ctx context.Context, t time.Duration) error {
	for {
		now := v.now()
		v.tick(now)
		if now >= t {
			return nil
		}
		wait := time.Duration(float64(t-now) / v.speed)
		if v.paused || wait > 50*time.Millisecond {
			wait = 50 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case c, ok := <-v.cmds:
			timer.Stop()
			if !ok {
				return io.EOF
			}
			if target, ok := v.seekTarget(c, now); ok {
				if target >= now {
					// Forward: keep going without waiting.
					v.rebase(target)
					continue
				}
				return seekTo(target)
			}
			v.command(c)
		case req := <-v.subs:
			timer.Stop()
			v.subChunkRequest(req)
		case <-timer.C:
		}
	}
}

// tick updates the scripted camera and the action bar.
func (v *viewer) tick(now time.Duration) {
	if v.cam != nil && time.Since(v.lastCam) >= 50*time.Millisecond && v.state.Self != nil {
		v.lastCam = time.Now()
		v.state.Now = now
		if c, ok := v.cam.At(v.state, nil); ok {
			_ = v.conn.WritePacket(&packet.CameraInstruction{Set: protocol.Option(protocol.CameraInstructionSet{
				Preset:   0,
				Ease:     protocol.Option(protocol.CameraEase{Type: protocol.EasingTypeLinear, Duration: 0.06}),
				Position: protocol.Option(c.Pos),
				Rotation: protocol.Option(mgl32.Vec2{c.Pitch, c.Yaw}),
			})})
		}
	}
	if time.Since(v.lastHUD) >= 500*time.Millisecond {
		v.lastHUD = time.Now()
		state := "▶"
		if v.paused {
			state = "❚❚"
		}
		hud := fmt.Sprintf("%s %s / %s  x%g", state, fmtDur(now), fmtDur(v.sess.duration), v.speed)
		if v.camName != "" {
			hud += "  cam:" + v.camName
		}
		_ = v.conn.WritePacket(&packet.SetTitle{ActionType: packet.TitleActionSetActionBar, Text: hud})
	}
}

// Packets that must not reach the viewer: login and spawn (already done by the listener), and anything
// that would control the viewer as if it were the recording player.
var drop = map[uint32]bool{
	packet.IDPlayStatus: true, packet.IDServerToClientHandshake: true, packet.IDResourcePacksInfo: true,
	packet.IDResourcePackStack: true, packet.IDResourcePackDataInfo: true, packet.IDResourcePackChunkData: true,
	packet.IDNetworkSettings: true, packet.IDStartGame: true, packet.IDItemRegistry: true,
	packet.IDDimensionData: true, packet.IDVoxelShapes: true, packet.IDJigsawStructureData: true,
	packet.IDDisconnect: true, packet.IDTransfer: true, packet.IDSetPlayerGameType: true,
	packet.IDUpdatePlayerGameType: true, packet.IDCorrectPlayerMovePrediction: true,
	packet.IDModalFormRequest: true, packet.IDServerSettingsResponse: true, packet.IDShowCredits: true,
	packet.IDContainerOpen: true, packet.IDContainerClose: true, packet.IDInventoryContent: true,
	packet.IDInventorySlot: true, packet.IDPlayerHotBar: true, packet.IDSetHealth: true,
	packet.IDRespawn: true, packet.IDUpdateAbilities: true, packet.IDUpdateAdventureSettings: true,
	packet.IDChunkRadiusUpdated: true, packet.IDClientCacheMissResponse: true, packet.IDCameraPresets: true,
	packet.IDCameraInstruction: true, packet.IDItemStackResponse: true, packet.IDCreativeContent: true,
	packet.IDSetDefaultGameType: true, packet.IDSubChunk: true,
	packet.IDSetLocalPlayerAsInitialised: true, packet.IDToastRequest: true,
}

// Visual-only packets skipped while fast-forwarding (positions are restored by snapshot).
var skipFast = map[uint32]bool{
	packet.IDMoveActorDelta: true, packet.IDMoveActorAbsolute: true, packet.IDMovePlayer: true,
	packet.IDAnimate: true, packet.IDLevelSoundEvent: true, packet.IDSetActorMotion: true,
	packet.IDMotionPredictionHints: true, packet.IDPlaySound: true, packet.IDSpawnParticleEffect: true,
	packet.IDActorEvent: true,
}

func (v *viewer) handle(ev decode.Event, fast bool) {
	rec := ev.Raw
	switch rec.Kind {
	case recfile.KindServerbound:
		v.recorderInput(ev, fast)
		return
	case recfile.KindClientbound:
	default:
		return
	}
	if rec.PacketID == packet.IDStartGame {
		v.started = true
		return
	}
	if !v.started {
		return
	}
	if rec.PacketID == packet.IDSubChunk {
		if pk, ok := ev.Packet.(*packet.SubChunk); ok {
			v.storeSubChunk(pk)
		}
		return
	}
	if drop[rec.PacketID] || (fast && skipFast[rec.PacketID]) {
		return
	}
	switch pk := ev.Packet.(type) {
	case *packet.MovePlayer:
		if pk.EntityRuntimeID == v.selfRID {
			v.fakePos = pk.Position
			if v.fakeAdded && !fast {
				pk.EntityRuntimeID = fakeRID
				_ = v.conn.WritePacket(pk)
			}
			return
		}
	case *packet.UpdateAttributes:
		if pk.EntityRuntimeID == v.selfRID {
			return
		}
	case *packet.SetActorData:
		if pk.EntityRuntimeID == v.selfRID {
			pk.EntityRuntimeID = fakeRID
			if v.fakeAdded {
				_ = v.conn.WritePacket(pk)
			}
			return
		}
	case *packet.Animate:
		if pk.EntityRuntimeID == v.selfRID {
			pk.EntityRuntimeID = fakeRID
			_ = v.conn.WritePacket(pk)
			return
		}
	case *packet.ActorEvent:
		if pk.EntityRuntimeID == v.selfRID {
			pk.EntityRuntimeID = fakeRID
			_ = v.conn.WritePacket(pk)
			return
		}
	case *packet.MobEquipment:
		if pk.EntityRuntimeID == v.selfRID {
			pk.EntityRuntimeID = fakeRID
			_ = v.conn.WritePacket(pk)
			return
		}
	case *packet.MobArmourEquipment:
		if pk.EntityRuntimeID == v.selfRID {
			pk.EntityRuntimeID = fakeRID
			_ = v.conn.WritePacket(pk)
			return
		}
	case *packet.SetActorMotion:
		if pk.EntityRuntimeID == v.selfRID {
			return
		}
	case *packet.ChangeDimension:
		v.writeRaw(rec)
		v.fakeAdded = false
		v.addFake()
		return
	case *packet.PlayerList:
		v.writeRaw(rec)
		for _, e := range pk.Entries {
			if e.ActionType != protocol.PlayerListActionRemove && e.EntityUniqueID == v.selfUnique {
				v.fakeUUID = e.UUID
				v.addFake()
			}
		}
		return
	}
	v.writeRaw(rec)
}

// recorderInput turns what the recording player sent into movement of its visible copy.
func (v *viewer) recorderInput(ev decode.Event, fast bool) {
	switch pk := ev.Packet.(type) {
	case *packet.PlayerAuthInput:
		v.fakePos = pk.Position
		if !v.fakeAdded || fast {
			return
		}
		_ = v.conn.WritePacket(&packet.MovePlayer{EntityRuntimeID: fakeRID, Position: pk.Position,
			Pitch: pk.Pitch, Yaw: pk.Yaw, HeadYaw: pk.HeadYaw, OnGround: true})
	case *packet.Animate:
		if v.fakeAdded && !fast && pk.ActionType == packet.AnimateActionSwingArm {
			_ = v.conn.WritePacket(&packet.Animate{ActionType: pk.ActionType, EntityRuntimeID: fakeRID})
		}
	}
}

// addFake spawns the recording player as a normal player entity.
func (v *viewer) addFake() {
	if v.fakeAdded || v.fakeUUID == uuid.Nil {
		return
	}
	pos := v.fakePos
	if pos == (mgl32.Vec3{}) {
		pos = v.sess.start.PlayerPosition
	}
	_ = v.conn.WritePacket(&packet.AddPlayer{
		UUID:            v.fakeUUID,
		Username:        v.sess.meta.PlayerName,
		EntityRuntimeID: fakeRID,
		Position:        pos,
		GameType:        packet.GameTypeSurvival,
		AbilityData:     protocol.AbilityData{EntityUniqueID: fakeRID},
		EntityMetadata:  protocol.NewEntityMetadata(),
	})
	v.fakeAdded = true
}

// snapshot restores every entity's position after a fast-forward.
func (v *viewer) snapshot() {
	t := v.state.Now
	for _, e := range v.state.Entities {
		p := e.PoseAt(t)
		if !p.Valid {
			continue
		}
		if e == v.state.Self {
			if v.fakeAdded {
				_ = v.conn.WritePacket(&packet.MovePlayer{EntityRuntimeID: fakeRID, Position: p.Pos.Add(mgl32.Vec3{0, world.PlayerEyeHeight, 0}),
					Pitch: p.Pitch, Yaw: p.Yaw, HeadYaw: p.Head, Mode: packet.MoveModeTeleport})
			}
			// Bring the viewer to the action.
			_ = v.conn.WritePacket(&packet.MovePlayer{EntityRuntimeID: v.selfRID, Position: p.Pos.Add(mgl32.Vec3{0, world.PlayerEyeHeight + 2, 0}),
				Pitch: p.Pitch, Yaw: p.Yaw, HeadYaw: p.Head, Mode: packet.MoveModeTeleport})
			continue
		}
		if e.IsPlayer() {
			_ = v.conn.WritePacket(&packet.MovePlayer{EntityRuntimeID: e.RuntimeID, Position: p.Pos.Add(mgl32.Vec3{0, world.PlayerEyeHeight, 0}),
				Pitch: p.Pitch, Yaw: p.Yaw, HeadYaw: p.Head, Mode: packet.MoveModeTeleport})
		} else {
			_ = v.conn.WritePacket(&packet.MoveActorAbsolute{EntityRuntimeID: e.RuntimeID, Flags: packet.MoveFlagTeleport,
				Position: p.Pos, Rotation: mgl32.Vec3{p.Pitch, p.Yaw, p.Head}})
		}
	}
}

func (v *viewer) writeRaw(rec recfile.Record) {
	var buf bytes.Buffer
	h := packet.Header{PacketID: rec.PacketID}
	_ = h.Write(&buf)
	buf.Write(rec.Payload)
	_, _ = v.conn.Write(buf.Bytes())
}

// Sub-chunks: the client asks for them after each LevelChunk. They are answered from the sub-chunks
// the original server sent, as soon as the replay has reached them.

func subKey(dim int32, x, y, z int32) [4]int32 { return [4]int32{dim, x, y, z} }

func (v *viewer) storeSubChunk(pk *packet.SubChunk) {
	for _, e := range pk.SubChunkEntries {
		k := subKey(pk.Dimension, pk.Position[0]+int32(e.Offset[0]), pk.Position[1]+int32(e.Offset[1]), pk.Position[2]+int32(e.Offset[2]))
		v.cache[k] = e
		if waiting := v.pending[k]; len(waiting) > 0 {
			delete(v.pending, k)
			for _, w := range waiting {
				v.sendSub(w, e)
			}
		}
	}
}

func (v *viewer) subChunkRequest(req *packet.SubChunkRequest) {
	var entries []protocol.SubChunkEntry
	for _, off := range req.Offsets {
		k := subKey(req.Dimension, req.Position[0]+int32(off[0]), req.Position[1]+int32(off[1]), req.Position[2]+int32(off[2]))
		if e, ok := v.cache[k]; ok {
			e.Offset = off
			entries = append(entries, e)
			continue
		}
		v.pending[k] = append(v.pending[k], pendingSub{dim: req.Dimension, pos: req.Position, offset: off})
	}
	if len(entries) > 0 {
		_ = v.conn.WritePacket(&packet.SubChunk{Dimension: req.Dimension, Position: req.Position, SubChunkEntries: entries})
	}
}

func (v *viewer) sendSub(w pendingSub, e protocol.SubChunkEntry) {
	e.Offset = w.offset
	_ = v.conn.WritePacket(&packet.SubChunk{Dimension: w.dim, Position: w.pos, SubChunkEntries: []protocol.SubChunkEntry{e}})
}

// readLoop reads the viewer's packets: chat commands and sub-chunk requests.
func (v *viewer) readLoop() {
	defer close(v.cmds)
	for {
		pk, err := v.conn.ReadPacket()
		if err != nil {
			return
		}
		switch pk := pk.(type) {
		case *packet.SubChunkRequest:
			v.subs <- pk
		case *packet.Text:
			if strings.HasPrefix(pk.Message, "!") {
				name, arg, _ := strings.Cut(strings.TrimPrefix(pk.Message, "!"), " ")
				v.cmds <- command{strings.ToLower(name), strings.TrimSpace(arg)}
			}
		case *packet.RequestChunkRadius:
			_ = v.conn.WritePacket(&packet.ChunkRadiusUpdated{ChunkRadius: pk.ChunkRadius})
		}
	}
}

// seekTarget returns the target time of a seek command.
func (v *viewer) seekTarget(c command, now time.Duration) (time.Duration, bool) {
	var t time.Duration
	switch c.name {
	case "seek", "goto":
		arg := c.arg
		for _, m := range v.sess.markers {
			if strings.EqualFold(m.Label, arg) {
				return m.Time, true
			}
		}
		rel := strings.HasPrefix(arg, "+") || strings.HasPrefix(arg, "-")
		d, err := parseClock(strings.TrimLeft(arg, "+-"))
		if err != nil {
			v.say("§c%v", err)
			return 0, false
		}
		switch {
		case strings.HasPrefix(arg, "-"):
			t = now - d
		case rel:
			t = now + d
		default:
			t = d
		}
	case "back", "b":
		t = now - 10*time.Second
	case "fwd", "f":
		t = now + 10*time.Second
	case "restart":
		t = 0
	default:
		return 0, false
	}
	if t < 0 {
		t = 0
	}
	if t > v.sess.duration {
		t = v.sess.duration
	}
	v.say("§7→ %s", fmtDur(t))
	return t, true
}

func (v *viewer) command(c command) {
	switch c.name {
	case "pause", "p":
		if !v.paused {
			v.rebase(v.now())
			v.paused = true
		}
		v.say("§e⏸ pause")
	case "play", "resume":
		if v.paused {
			v.paused = false
			v.baseReal = time.Now()
		}
		v.say("§e▶ lecture")
	case "speed", "s":
		sp, err := strconv.ParseFloat(strings.TrimSuffix(c.arg, "x"), 64)
		if err != nil || sp <= 0 || sp > 16 {
			v.say("§cvitesse entre 0.05 et 16, ex : !speed 0.5")
			return
		}
		v.rebase(v.now())
		v.speed = sp
		v.say("§evitesse x%g", sp)
	case "tp":
		if v.state.Self != nil {
			p := v.state.Self.PoseAt(v.state.Now)
			_ = v.conn.WritePacket(&packet.MovePlayer{EntityRuntimeID: v.selfRID, Position: p.Pos.Add(mgl32.Vec3{0, world.PlayerEyeHeight + 1, 0}),
				Yaw: p.Yaw, HeadYaw: p.Yaw, Pitch: p.Pitch, Mode: packet.MoveModeTeleport})
		}
	case "cam", "camera":
		if c.arg == "" || c.arg == "off" || c.arg == "free" {
			v.cam, v.camName = nil, ""
			_ = v.conn.WritePacket(&packet.CameraInstruction{Clear: protocol.Option(true)})
			v.say("§ecaméra libre")
			return
		}
		m, err := camera.Parse(c.arg)
		if err != nil {
			v.say("§c%v", err)
			return
		}
		if d, ok := m.(*camera.Director); ok {
			if v.sess.timeline == nil {
				v.say("§7analyse de l'enregistrement...")
				if rp, err := world.Open(v.cfg.File); err == nil {
					v.sess.timeline, _ = camera.Analyze(rp, 0, v.sess.duration, 250*time.Millisecond)
					rp.Close()
				}
			}
			d.Timeline = v.sess.timeline
		}
		v.cam, v.camName = m, c.arg
		v.say("§ecaméra : %s", c.arg)
	case "markers", "m":
		if len(v.sess.markers) == 0 {
			v.say("§7aucun marqueur (pendant l'enregistrement : !mark nom)")
		}
		for _, m := range v.sess.markers {
			v.say("§7%s  §f%s", fmtDur(m.Time), m.Label)
		}
	case "help", "h", "?":
		for _, l := range []string{
			"§e!pause §7/ §e!play §7— pause, lecture",
			"§e!speed 0.5 §7— vitesse (0.05 à 16)",
			"§e!seek 1:30 §7| §e!seek +10 §7| §e!seek -5 §7| §e!seek <marqueur> §7— se déplacer dans le temps",
			"§e!back §7/ §e!fwd §7— 10 secondes en arrière / en avant",
			"§e!tp §7— se téléporter sur le joueur enregistré",
			"§e!cam pov|third|front|orbit|auto|path:f.json §7— caméra scriptée, §e!cam off §7pour la libérer",
			"§e!markers §7— liste des marqueurs",
		} {
			v.say("%s", l)
		}
	default:
		v.say("§cCommande inconnue. §f!help")
	}
}

func (v *viewer) say(format string, args ...any) {
	_ = v.conn.WritePacket(&packet.Text{TextType: packet.TextTypeRaw, Message: fmt.Sprintf(format, args...)})
}

func fmtDur(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// parseClock parses "90", "1:30", "1:02:03" or a Go duration.
func parseClock(s string) (time.Duration, error) {
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	parts := strings.Split(s, ":")
	var total float64
	for _, p := range parts {
		f, err := strconv.ParseFloat(p, 64)
		if err != nil {
			return 0, fmt.Errorf("temps invalide %q (ex : 1:30, 90, +10)", s)
		}
		total = total*60 + f
	}
	return time.Duration(total * float64(time.Second)), nil
}
