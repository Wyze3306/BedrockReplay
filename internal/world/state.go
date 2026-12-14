package world

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/Wyze3306/BedrockReplay/internal/blocks"
	"github.com/Wyze3306/BedrockReplay/internal/decode"
	"github.com/Wyze3306/BedrockReplay/internal/recfile"
)

// PlayerEyeHeight is the distance between a player's feet and the position sent on the network.
const PlayerEyeHeight = 1.62

// ChunkPos identifies a column.
type ChunkPos [2]int32

// State is the replayed game state at the current time.
type State struct {
	Now     time.Duration
	Palette *blocks.Palette
	Dim     Dim
	Columns map[ChunkPos]*Column

	Entities map[uint64]*Entity // by runtime ID
	byUnique map[int64]uint64
	Players  map[uuid.UUID]*PlayerInfo

	heldSlot int

	// Self is the recording player's entity (always present after StartGame).
	Self      *Entity
	SelfName  string
	Started   bool
	StartGame *packet.StartGame

	// Time of day in ticks, at TimeAt; advances when DayCycle is set.
	worldTime int64
	timeAt    time.Duration
	DayCycle  bool
	Raining   float32

	Markers []Marker
	// BlockVersion increases on every block change, for cheap "did anything change" checks.
	BlockVersion uint64
	// Chat holds recent chat/system messages.
	Chat []ChatLine

	items map[int32]string
	// Biomes maps biome IDs to their climate, from BiomeDefinitionList.
	Biomes map[uint32]Biome
	// Explosions of the last few seconds, for the explosion effect.
	Explosions []Explosion
}

// Explosion is an explosion heard at a position.
type Explosion struct {
	Pos mgl32.Vec3
	T   time.Duration
}

// Biome is a biome's climate, used for grass/foliage/water colours.
type Biome struct {
	Name        string
	Temperature float32
	Downfall    float32
	Water       uint32 // 0xAARRGGBB, 0 if unknown
}

// Marker is a user marker recorded with "!mark".
type Marker struct {
	Time  time.Duration
	Label string
}

// ChatLine is a chat message.
type ChatLine struct {
	Time   time.Duration
	Source string
	Text   string
}

// PlayerInfo is a player list entry.
type PlayerInfo struct {
	UUID     uuid.UUID
	Name     string
	UniqueID int64
	Skin     *protocol.Skin
	// SkinVersion changes when the skin changes, so renderers can rebuild cached textures.
	SkinVersion int
}

// New returns an empty state.
func New() *State {
	return &State{
		Columns:  map[ChunkPos]*Column{},
		Entities: map[uint64]*Entity{},
		byUnique: map[int64]uint64{},
		Players:  map[uuid.UUID]*PlayerInfo{},
		Dim:      Dimension(0),
		DayCycle: true,
		items:    map[int32]string{},
		Biomes:   map[uint32]Biome{},
	}
}

// TimeOfDay returns the world time in ticks (0..24000) at the current replay time.
func (s *State) TimeOfDay() float64 {
	t := float64(s.worldTime)
	if s.DayCycle {
		t += (s.Now - s.timeAt).Seconds() * 20
	}
	return math.Mod(t, 24000)
}

// Block returns the state index at a position (layer 0), or Air outside loaded chunks.
func (s *State) Block(x, y, z int) uint32 {
	return s.BlockLayer(x, y, z, 0)
}

// BlockLayer returns the state index of a layer at a position.
func (s *State) BlockLayer(x, y, z, layer int) uint32 {
	if y < s.Dim.MinY || y > s.Dim.MaxY {
		return s.Palette.Air
	}
	c := s.Columns[ChunkPos{int32(x >> 4), int32(z >> 4)}]
	if c == nil {
		return s.Palette.Air
	}
	sub := c.Layers[layer][(y-s.Dim.MinY)>>4]
	if sub == nil {
		return s.Palette.Air
	}
	return sub.At(x&15, y&15, z&15)
}

// Column returns a loaded column.
func (s *State) Column(cx, cz int32) *Column { return s.Columns[ChunkPos{cx, cz}] }

func (s *State) setBlock(x, y, z int, layer int, v uint32) {
	if y < s.Dim.MinY || y > s.Dim.MaxY || layer > 1 {
		return
	}
	c := s.Columns[ChunkPos{int32(x >> 4), int32(z >> 4)}]
	if c == nil {
		return
	}
	i := (y - s.Dim.MinY) >> 4
	sub := c.Layers[layer][i]
	if sub == nil {
		if v == s.Palette.Air {
			return
		}
		sub = &Sub{pal: []uint32{s.Palette.Air}}
		c.Layers[layer][i] = sub
	}
	sub.Set(x&15, y&15, z&15, v)
	c.Version++
	s.BlockVersion++
	// Neighbouring columns may need new meshes too (faces on the border).
	for _, d := range [][2]int32{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
		if n := s.Columns[ChunkPos{c.X + d[0], c.Z + d[1]}]; n != nil && (x&15 == 0 && d[0] == -1 || x&15 == 15 && d[0] == 1 || z&15 == 0 && d[1] == -1 || z&15 == 15 && d[1] == 1) {
			n.Version++
		}
	}
}

// Apply updates the state with one recorded event.
func (s *State) Apply(ev decode.Event) {
	s.Now = ev.Time
	switch ev.Kind {
	case recfile.KindMarker:
		s.Markers = append(s.Markers, Marker{Time: ev.Time, Label: string(ev.Raw.Payload)})
		return
	case recfile.KindServerbound:
		s.applyServerbound(ev)
		return
	case recfile.KindClientbound:
	default:
		return
	}
	switch pk := ev.Packet.(type) {
	case *packet.StartGame:
		s.startGame(pk)
	case *packet.BiomeDefinitionList:
		for _, b := range pk.BiomeDefinitions {
			name := ""
			if int(b.NameIndex) < len(pk.StringList) && b.NameIndex >= 0 {
				name = pk.StringList[b.NameIndex]
			}
			bio := Biome{Name: name, Temperature: b.Temperature, Downfall: b.Downfall}
			if b.MapWaterColour != 0 {
				bio.Water = uint32(b.MapWaterColour) | 0xff000000
			}
			s.Biomes[uint32(uint16(b.BiomeID))] = bio
		}
	case *packet.ItemRegistry:
		for _, it := range pk.Items {
			s.items[int32(it.RuntimeID)] = it.Name
		}
	case *packet.LevelChunk:
		s.levelChunk(pk)
	case *packet.SubChunk:
		s.subChunk(pk)
	case *packet.UpdateBlock:
		if s.Palette != nil {
			if v, ok := s.Palette.Lookup(pk.NewBlockRuntimeID); ok {
				s.setBlock(int(pk.Position[0]), int(pk.Position[1]), int(pk.Position[2]), int(pk.Layer), v)
			}
		}
	case *packet.UpdateSubChunkBlocks:
		if s.Palette != nil {
			for l, list := range [][]protocol.BlockChangeEntry{pk.Blocks, pk.Extra} {
				for _, e := range list {
					if v, ok := s.Palette.Lookup(e.BlockRuntimeID); ok {
						s.setBlock(int(e.BlockPos[0]), int(e.BlockPos[1]), int(e.BlockPos[2]), l, v)
					}
				}
			}
		}
	case *packet.ChangeDimension:
		s.Dim = Dimension(pk.Dimension)
		s.Columns = map[ChunkPos]*Column{}
		for id, e := range s.Entities {
			if e != s.Self {
				delete(s.Entities, id)
			}
		}
		s.BlockVersion++
		if s.Self != nil {
			s.Self.addSample(ev.Time, pk.Position.Sub(mgl32.Vec3{0, PlayerEyeHeight, 0}), s.Self.Yaw, s.Self.Pitch, s.Self.HeadYaw, true)
		}
	case *packet.NetworkChunkPublisherUpdate:
		s.unloadFar(pk.Position, int32(pk.Radius))
	case *packet.SetTime:
		s.worldTime, s.timeAt = int64(pk.Time), ev.Time
	case *packet.GameRulesChanged:
		s.gameRules(pk.GameRules)
	case *packet.LevelSoundEvent:
		if pk.SoundType == packet.SoundEventExplode {
			n := 0
			for _, x := range s.Explosions {
				if ev.Time-x.T < 4*time.Second {
					s.Explosions[n] = x
					n++
				}
			}
			s.Explosions = append(s.Explosions[:n], Explosion{Pos: pk.Position, T: ev.Time})
		}
	case *packet.LevelEvent:
		switch pk.EventType {
		case packet.LevelEventStartRaining:
			s.Raining = 1
		case packet.LevelEventStopRaining:
			s.Raining = 0
		}
	case *packet.PlayerList:
		s.playerList(pk)
	case *packet.PlayerSkin:
		if p := s.Players[pk.UUID]; p != nil {
			sk := pk.Skin
			p.Skin = &sk
			p.SkinVersion++
		}
	case *packet.AddPlayer:
		e := s.addEntity(pk.EntityRuntimeID, 0, "minecraft:player", ev.Time, pk.Position.Sub(mgl32.Vec3{0, PlayerEyeHeight, 0}), pk.Yaw, pk.Pitch, pk.HeadYaw)
		e.UUID = pk.UUID
		e.Name = pk.Username
		e.applyMetadata(pk.EntityMetadata)
		e.HeldItem = s.itemName(pk.HeldItem)
		if p := s.Players[pk.UUID]; p != nil {
			s.byUnique[p.UniqueID] = pk.EntityRuntimeID
		}
	case *packet.AddActor:
		e := s.addEntity(pk.EntityRuntimeID, pk.EntityUniqueID, pk.EntityType, ev.Time, pk.Position, pk.Yaw, pk.Pitch, pk.HeadYaw)
		e.BodyYaw = pk.BodyYaw
		e.applyMetadata(pk.EntityMetadata)
	case *packet.AddItemActor:
		e := s.addEntity(pk.EntityRuntimeID, pk.EntityUniqueID, "minecraft:item", ev.Time, pk.Position, 0, 0, 0)
		e.HeldItem = s.itemName(pk.Item)
		e.applyMetadata(pk.EntityMetadata)
	case *packet.RemoveActor:
		if rid, ok := s.byUnique[pk.EntityUniqueID]; ok {
			if e := s.Entities[rid]; e != nil && e != s.Self {
				delete(s.Entities, rid)
			}
			delete(s.byUnique, pk.EntityUniqueID)
		}
	case *packet.TakeItemActor:
		if e := s.Entities[pk.ItemEntityRuntimeID]; e != nil && e != s.Self {
			delete(s.Entities, pk.ItemEntityRuntimeID)
		}
	case *packet.MoveActorAbsolute:
		if e := s.Entities[pk.EntityRuntimeID]; e != nil && e != s.Self {
			pos := pk.Position
			if e.IsPlayer() {
				pos = pos.Sub(mgl32.Vec3{0, PlayerEyeHeight, 0})
			}
			e.addSample(ev.Time, pos, pk.Rotation[2], pk.Rotation[0], pk.Rotation[1], pk.Flags&packet.MoveFlagTeleport != 0)
		}
	case *packet.MoveActorDelta:
		if e := s.Entities[pk.EntityRuntimeID]; e != nil && e != s.Self {
			pos, yaw, pitch, head := e.lastTarget()
			if e.IsPlayer() {
				pos = pos.Add(mgl32.Vec3{0, PlayerEyeHeight, 0})
			}
			if v, ok := pk.PositionX.Value(); ok {
				pos[0] = v
			}
			if v, ok := pk.PositionY.Value(); ok {
				pos[1] = v
			}
			if v, ok := pk.PositionZ.Value(); ok {
				pos[2] = v
			}
			if v, ok := pk.RotationX.Value(); ok {
				pitch = v
			}
			if v, ok := pk.RotationY.Value(); ok {
				yaw = v
			}
			if v, ok := pk.RotationYHead.Value(); ok {
				head = v
			}
			if e.IsPlayer() {
				pos = pos.Sub(mgl32.Vec3{0, PlayerEyeHeight, 0})
			}
			e.addSample(ev.Time, pos, yaw, pitch, head, pk.ForceMove)
		}
	case *packet.MovePlayer:
		e := s.Entities[pk.EntityRuntimeID]
		if e == nil {
			break
		}
		// For the recording player, the server only sends corrections and teleports.
		tp := pk.Mode == packet.MoveModeTeleport || pk.Mode == packet.MoveModeReset
		e.addSample(ev.Time, pk.Position.Sub(mgl32.Vec3{0, PlayerEyeHeight, 0}), pk.Yaw, pk.Pitch, pk.HeadYaw, tp)
	case *packet.SetActorData:
		if e := s.Entities[pk.EntityRuntimeID]; e != nil {
			e.applyMetadata(pk.EntityMetadata)
		}
	case *packet.Animate:
		if e := s.Entities[pk.EntityRuntimeID]; e != nil && e != s.Self {
			if pk.ActionType == packet.AnimateActionSwingArm {
				e.SwingAt = ev.Time
			}
		}
	case *packet.ActorEvent:
		if e := s.Entities[pk.EntityRuntimeID]; e != nil {
			switch pk.EventType {
			case packet.ActorEventHurt:
				e.HurtAt = ev.Time
			case packet.ActorEventDeath:
				e.DeadAt = ev.Time
			case packet.ActorEventStartAttacking:
				e.SwingAt = ev.Time
			}
		}
	case *packet.MobEquipment:
		if e := s.Entities[pk.EntityRuntimeID]; e != nil && pk.WindowID == 0 {
			e.HeldItem = s.itemName(pk.NewItem)
		}
	case *packet.MobArmourEquipment:
		if e := s.Entities[pk.EntityRuntimeID]; e != nil {
			e.Armour = [4]string{s.itemName(pk.Helmet), s.itemName(pk.Chestplate), s.itemName(pk.Leggings), s.itemName(pk.Boots)}
		}
	case *packet.Text:
		msg := translate(pk.Message, pk.Parameters)
		if pk.SourceName != "" {
			msg = "<" + pk.SourceName + "> " + msg
		}
		if msg != "" {
			s.Chat = append(s.Chat, ChatLine{Time: ev.Time, Source: pk.SourceName, Text: msg})
		}
	case *packet.SetActorMotion:
		// Motion is visible through the next position updates; nothing to do.
	case *packet.InventoryContent:
		for i, it := range pk.Content {
			s.selfSlot(pk.WindowID, uint32(i), it)
		}
	case *packet.InventorySlot:
		s.selfSlot(pk.WindowID, pk.Slot, pk.NewItem)
	}
}

func (s *State) applyServerbound(ev decode.Event) {
	if s.Self == nil {
		return
	}
	switch pk := ev.Packet.(type) {
	case *packet.PlayerAuthInput:
		e := s.Self
		e.addSample(ev.Time, pk.Position.Sub(mgl32.Vec3{0, PlayerEyeHeight, 0}), pk.Yaw, pk.Pitch, pk.HeadYaw, false)
		if pk.InputData.Present() {
			e.Sneaking = pk.InputData.Load(packet.InputFlagSneaking) || pk.InputData.Load(packet.InputFlagSneakDown)
			e.Sprinting = pk.InputData.Load(packet.InputFlagSprinting)
		}
		if pk.InputData.Present() && pk.InputData.Load(packet.InputFlagMissedSwing) {
			e.SwingAt = ev.Time
		}
	case *packet.MovePlayer:
		s.Self.addSample(ev.Time, pk.Position.Sub(mgl32.Vec3{0, PlayerEyeHeight, 0}), pk.Yaw, pk.Pitch, pk.HeadYaw, false)
	case *packet.Animate:
		if pk.ActionType == packet.AnimateActionSwingArm {
			s.Self.SwingAt = ev.Time
		}
	case *packet.InventoryTransaction:
		s.Self.SwingAt = ev.Time
	case *packet.MobEquipment:
		s.Self.HeldItem = s.itemName(pk.NewItem)
		s.heldSlot = int(pk.HotBarSlot)
	}
}

// selfSlot tracks the recording player's own armour and held item, which the server sends as
// inventory contents rather than equipment packets.
func (s *State) selfSlot(window, slot uint32, it protocol.ItemInstance) {
	if s.Self == nil {
		return
	}
	switch window {
	case protocol.WindowIDArmour:
		if slot < 4 {
			s.Self.Armour[slot] = s.itemName(it)
		}
	case protocol.WindowIDInventory:
		if int(slot) == s.heldSlot {
			s.Self.HeldItem = s.itemName(it)
		}
	}
}

func (s *State) startGame(pk *packet.StartGame) {
	s.StartGame = pk
	s.Started = true
	s.Palette = blocks.NewPalette(pk.UseBlockNetworkIDHashes, pk.Blocks)
	s.Dim = Dimension(pk.Dimension)
	s.worldTime, s.timeAt = pk.Time, s.Now
	s.gameRules(pk.GameRules)
	e := s.addEntity(pk.EntityRuntimeID, pk.EntityUniqueID, "minecraft:player", s.Now, pk.PlayerPosition.Sub(mgl32.Vec3{0, PlayerEyeHeight, 0}), pk.Yaw, pk.Pitch, pk.Yaw)
	e.Name = s.SelfName
	s.Self = e
}

func (s *State) gameRules(rules []protocol.GameRule) {
	for _, r := range rules {
		if strings.EqualFold(r.Name, "dodaylightcycle") {
			if b, ok := r.Value.(bool); ok {
				s.worldTime, s.timeAt = int64(s.TimeOfDay()), s.Now
				s.DayCycle = b
			}
		}
	}
}

func (s *State) levelChunk(pk *packet.LevelChunk) {
	if s.Palette == nil || pk.Dimension != s.Dim.ID {
		return
	}
	pos := ChunkPos{pk.Position[0], pk.Position[1]}
	c := newColumn(pos[0], pos[1], s.Dim)
	if old := s.Columns[pos]; old != nil {
		c.Version = old.Version + 1
	}
	s.Columns[pos] = c
	s.BlockVersion++
	if _, requestMode := pk.SubChunkLimit.Value(); requestMode {
		// Sub-chunks arrive later in SubChunk packets.
		return
	}
	if pk.CacheEnabled {
		// Blob cache: data is not in the packet. The recorder disables the cache, so this is rare.
		return
	}
	_ = decodeColumn(c, pk.RawPayload, int(pk.SubChunkCount), s.Palette, s.Dim)
	s.touchNeighbours(pos)
}

func (s *State) subChunk(pk *packet.SubChunk) {
	if s.Palette == nil || pk.Dimension != s.Dim.ID {
		return
	}
	for _, e := range pk.SubChunkEntries {
		cx := pk.Position[0] + int32(e.Offset[0])
		cy := pk.Position[1] + int32(e.Offset[1])
		cz := pk.Position[2] + int32(e.Offset[2])
		pos := ChunkPos{cx, cz}
		c := s.Columns[pos]
		if c == nil {
			c = newColumn(cx, cz, s.Dim)
			s.Columns[pos] = c
		}
		yi := int(cy) - (s.Dim.MinY >> 4)
		if yi < 0 || yi >= len(c.Layers[0]) {
			continue
		}
		switch e.Result {
		case protocol.SubChunkResultSuccessAllAir:
			c.setLayers(yi, nil, s.Palette.Air)
		case protocol.SubChunkResultSuccess:
			payload, ok := e.RawPayload.Value()
			if !ok {
				continue
			}
			layers, _, err := decodeSubChunk(bytes.NewBuffer(payload), s.Palette, s.Dim)
			if err == nil {
				c.setLayers(yi, layers, s.Palette.Air)
			}
		}
		s.BlockVersion++
		s.touchNeighbours(pos)
	}
}

func (s *State) touchNeighbours(p ChunkPos) {
	for _, d := range [][2]int32{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
		if n := s.Columns[ChunkPos{p[0] + d[0], p[1] + d[1]}]; n != nil {
			n.Version++
		}
	}
}

func (s *State) unloadFar(centre protocol.BlockPos, radius int32) {
	cx, cz := centre[0]>>4, centre[2]>>4
	r := (radius >> 4) + 2
	for p := range s.Columns {
		dx, dz := p[0]-cx, p[1]-cz
		if dx*dx+dz*dz > r*r {
			delete(s.Columns, p)
			s.BlockVersion++
		}
	}
}

func (s *State) playerList(pk *packet.PlayerList) {
	for _, e := range pk.Entries {
		if e.ActionType == protocol.PlayerListActionRemove {
			delete(s.Players, e.UUID)
			continue
		}
		sk := e.Skin
		p := s.Players[e.UUID]
		if p == nil {
			p = &PlayerInfo{UUID: e.UUID}
			s.Players[e.UUID] = p
		}
		p.Name, p.UniqueID, p.Skin = e.Username, e.EntityUniqueID, &sk
		p.SkinVersion++
		if s.StartGame != nil && e.EntityUniqueID == s.StartGame.EntityUniqueID && s.Self != nil {
			s.Self.UUID = e.UUID
			if s.Self.Name == "" {
				s.Self.Name = e.Username
			}
		}
	}
}

func (s *State) addEntity(rid uint64, unique int64, typ string, t time.Duration, pos mgl32.Vec3, yaw, pitch, head float32) *Entity {
	e := &Entity{RuntimeID: rid, UniqueID: unique, Type: typ, Scale: 1, SpawnedAt: t}
	e.addSample(t, pos, yaw, pitch, head, true)
	s.Entities[rid] = e
	if unique != 0 {
		s.byUnique[unique] = rid
	} else {
		// Players and items: unique ID usually equals runtime ID on most servers.
		s.byUnique[int64(rid)] = rid
	}
	return e
}

// SkinOf returns the skin of a player entity, if known.
func (s *State) SkinOf(e *Entity) (*protocol.Skin, int) {
	if p := s.Players[e.UUID]; p != nil && p.Skin != nil {
		return p.Skin, p.SkinVersion
	}
	return nil, 0
}

func (s *State) itemName(it protocol.ItemInstance) string {
	if it.Stack.NetworkID == 0 {
		return ""
	}
	return s.items[it.Stack.NetworkID]
}

// Common translation keys sent by servers, in French.
var translations = map[string]string{
	"multiplayer.player.joined":   "%s a rejoint la partie",
	"multiplayer.player.left":     "%s a quitté la partie",
	"death.attack.player":         "%s a été tué par %s",
	"death.attack.generic":        "%s est mort",
	"death.attack.fall":           "%s a heurté le sol trop violemment",
	"death.attack.outOfWorld":     "%s est tombé hors du monde",
	"death.attack.lava":           "%s a essayé de nager dans la lave",
	"death.attack.drown":          "%s s'est noyé",
	"death.fell.accident.generic": "%s a fait une chute mortelle",
}

// translate replaces "%key" translation keys (possibly wrapped in § codes) with text.
func translate(msg string, params []string) string {
	i := strings.Index(msg, "%")
	if i < 0 {
		return msg
	}
	j := i + 1
	for j < len(msg) && (msg[j] == '.' || msg[j] == '_' || msg[j] >= 'a' && msg[j] <= 'z' || msg[j] >= 'A' && msg[j] <= 'Z' || msg[j] >= '0' && msg[j] <= '9') {
		j++
	}
	key := msg[i+1 : j]
	tmpl, ok := translations[key]
	if !ok {
		tmpl = key
		for _, p := range params {
			tmpl += " " + p
		}
		return msg[:i] + tmpl + msg[j:]
	}
	args := make([]any, strings.Count(tmpl, "%s"))
	for k := range args {
		if k < len(params) {
			args[k] = params[k]
		} else {
			args[k] = "?"
		}
	}
	return msg[:i] + fmt.Sprintf(tmpl, args...) + msg[j:]
}
