// Package proxy implements the recording proxy: a man-in-the-middle Bedrock server that the real game
// connects to. It logs in to the target server in the player's place, forwards every packet both ways,
// and writes every packet to a .mcrec recording.
package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"github.com/sandertv/gophertunnel/minecraft/resource"
	"golang.org/x/oauth2"

	"github.com/Wyze3306/BedrockReplay/internal/recfile"
)

// Config configures the recording proxy.
type Config struct {
	// Listen is the address the game connects to, e.g. "0.0.0.0:19132".
	Listen string
	// Remote is the server to record, e.g. "play.example.net:19132".
	Remote string
	// Out is the recording path. With several sessions, "-2", "-3"... are appended.
	Out string
	// TokenSource authenticates to Xbox Live. Nil means offline mode (servers with auth disabled only).
	TokenSource oauth2.TokenSource
	// FetchPacks pre-connects to the server to download its resource packs, so the game gets them too.
	FetchPacks bool
	Log        *slog.Logger
}

// Run starts the proxy and blocks until ctx is cancelled.
func Run(ctx context.Context, cfg Config) error {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	var packs []*resource.Pack
	if cfg.FetchPacks {
		log.Info("connecting once to fetch the server's resource packs", "server", cfg.Remote)
		c, err := minecraft.Dialer{TokenSource: cfg.TokenSource}.DialContext(ctx, "raknet", cfg.Remote)
		if err != nil {
			return fmt.Errorf("pre-connect to %s: %w", cfg.Remote, err)
		}
		packs = c.ResourcePacks()
		_ = c.Close()
		log.Info("resource packs fetched", "count", len(packs))
	}
	var status minecraft.ServerStatusProvider = minecraft.NewStatusProvider("mcreplay → "+cfg.Remote, "mcreplay")
	if fs, err := minecraft.NewForeignStatusProvider(cfg.Remote); err == nil {
		status = fs
	}
	listener, err := minecraft.ListenConfig{
		StatusProvider:         status,
		ResourcePacks:          packs,
		TexturePacksRequired:   len(packs) > 0,
		AuthenticationDisabled: true,
	}.Listen("raknet", cfg.Listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	go func() {
		<-ctx.Done()
		_ = listener.Close()
	}()
	log.Info("proxy ready: add this server in Minecraft and join it", "address", cfg.Listen, "recording_to", cfg.Out)

	var session int
	var mu sync.Mutex
	for {
		c, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		mu.Lock()
		session++
		out := sessionPath(cfg.Out, session)
		mu.Unlock()
		go func(conn *minecraft.Conn) {
			if err := handle(ctx, cfg, log, listener, conn, packs, out); err != nil {
				log.Error("session ended with an error", "player", conn.IdentityData().DisplayName, "err", err)
			}
		}(c.(*minecraft.Conn))
	}
}

func sessionPath(base string, n int) string {
	if n == 1 {
		return base
	}
	ext := filepath.Ext(base)
	return fmt.Sprintf("%s-%d%s", strings.TrimSuffix(base, ext), n, ext)
}

// handle proxies and records one player session.
func handle(ctx context.Context, cfg Config, log *slog.Logger, listener *minecraft.Listener, client *minecraft.Conn, packs []*resource.Pack, out string) error {
	defer client.Close()
	f, err := os.Create(out)
	if err != nil {
		_ = listener.Disconnect(client, "mcreplay: cannot create recording")
		return err
	}
	rec, err := recfile.Create(f, recfile.Meta{
		Protocol:    protocol.CurrentProtocol,
		GameVersion: protocol.CurrentVersion,
		Server:      cfg.Remote,
		PlayerName:  client.IdentityData().DisplayName,
		Recorder:    "mcreplay proxy",
	})
	if err != nil {
		f.Close()
		return err
	}
	defer func() {
		n, b := rec.Stats()
		_ = rec.Close()
		log.Info("recording saved", "file", out, "packets", n, "bytes", b, "duration", rec.Elapsed().Round(time.Second))
	}()
	for _, p := range packs {
		if err := writePack(rec, p); err != nil {
			log.Warn("could not store resource pack in recording", "pack", p.Name(), "err", err)
		}
	}

	// Every packet the server sends is recorded here, including the login sequence (StartGame, item
	// registry...) that the game never sees raw because the proxy re-creates it.
	var localAddr string
	var addrOnce sync.Once
	dialer := minecraft.Dialer{
		TokenSource: cfg.TokenSource,
		ClientData:  client.ClientData(),
		PacketFunc: func(h packet.Header, payload []byte, src, dst net.Addr) {
			// The first packet of a connection is always written by us (RequestNetworkSettings), which
			// tells us which address is ours.
			addrOnce.Do(func() { localAddr = src.String() })
			kind := recfile.KindClientbound
			if src.String() == localAddr {
				kind = recfile.KindServerbound
			}
			_ = rec.Write(kind, h.PacketID, bytes.Clone(payload))
		},
	}
	if cfg.TokenSource == nil {
		// Offline mode: the server trusts the name we give it.
		id := client.IdentityData()
		id.XUID = ""
		dialer.IdentityData = id
	}
	dctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	server, err := dialer.DialContext(dctx, "raknet", cfg.Remote)
	cancel()
	if err != nil {
		_ = listener.Disconnect(client, "mcreplay: could not connect to "+cfg.Remote+": "+err.Error())
		return err
	}
	defer server.Close()
	log.Info("player connected through the proxy", "player", client.IdentityData().DisplayName, "server", cfg.Remote)

	var g sync.WaitGroup
	var startErr, spawnErr error
	g.Add(2)
	go func() { defer g.Done(); startErr = client.StartGame(server.GameData()) }()
	go func() { defer g.Done(); spawnErr = server.DoSpawn() }()
	g.Wait()
	if err := errors.Join(startErr, spawnErr); err != nil {
		return fmt.Errorf("spawn: %w", err)
	}

	stopFlush := make(chan struct{})
	defer close(stopFlush)
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				_ = rec.Flush()
			case <-stopFlush:
				return
			}
		}
	}()

	done := make(chan error, 2)
	// Game → server.
	go func() {
		for {
			b, err := client.ReadBytes()
			if err != nil {
				done <- nil
				return
			}
			var h packet.Header
			buf := bytes.NewBuffer(b)
			if err := h.Read(buf); err != nil {
				continue
			}
			if h.PacketID == packet.IDText || h.PacketID == packet.IDCommandRequest {
				if text, ok := chatText(h.PacketID, buf.Bytes(), server.GameData()); ok && handleChatCommand(text, rec, client, log) {
					continue
				}
			}
			_ = rec.Write(recfile.KindServerbound, h.PacketID, bytes.Clone(buf.Bytes()))
			if _, err := server.Write(b); err != nil {
				done <- err
				return
			}
		}
	}()
	// Server → game. Recording already happened in PacketFunc.
	go func() {
		for {
			b, err := server.ReadBytes()
			if err != nil {
				var disc minecraft.DisconnectError
				if errors.As(err, &disc) {
					_ = listener.Disconnect(client, disc.Error())
				}
				done <- nil
				return
			}
			if _, err := client.Write(b); err != nil {
				done <- err
				return
			}
		}
	}()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = listener.Disconnect(client, "mcreplay: proxy stopped")
	}
	return err
}

// chatText extracts the text of a chat message or command sent by the game.
func chatText(id uint32, payload []byte, gd minecraft.GameData) (s string, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	r := protocol.NewReader(bytes.NewBuffer(payload), 0, false)
	switch id {
	case packet.IDText:
		pk := &packet.Text{}
		pk.Marshal(r)
		return pk.Message, true
	case packet.IDCommandRequest:
		pk := &packet.CommandRequest{}
		pk.Marshal(r)
		return pk.CommandLine, true
	}
	return "", false
}

// handleChatCommand handles "!mark [label]" typed in the game chat: it stores a marker in the recording
// (to find highlights later) instead of sending the message to the server.
func handleChatCommand(text string, rec *recfile.Writer, client *minecraft.Conn, log *slog.Logger) bool {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "!mark") {
		return false
	}
	label := strings.TrimSpace(strings.TrimPrefix(text, "!mark"))
	if label == "" {
		label = "mark"
	}
	at := rec.Elapsed()
	_ = rec.Write(recfile.KindMarker, 0, []byte(label))
	log.Info("marker added", "label", label, "at", at.Round(time.Millisecond))
	_ = client.WritePacket(&packet.Text{
		TextType: packet.TextTypeRaw,
		Message:  fmt.Sprintf("§a[mcreplay] marker \"%s\" at %s", label, at.Round(time.Second)),
	})
	return true
}

func writePack(rec *recfile.Writer, p *resource.Pack) error {
	var buf bytes.Buffer
	hdr := fmt.Sprintf(`{"uuid":%q,"version":%q,"name":%q,"content_key":%q}`, p.UUID().String(), p.Version(), p.Name(), p.ContentKey())
	buf.WriteString(hdr)
	buf.WriteByte(0)
	if _, err := io.Copy(&buf, io.NewSectionReader(p, 0, int64(p.Len()))); err != nil {
		return err
	}
	return rec.Write(recfile.KindResourcePack, 0, buf.Bytes())
}
