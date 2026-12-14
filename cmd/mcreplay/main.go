// Command mcreplay records Minecraft Bedrock sessions packet by packet and replays them to film videos.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/Wyze3306/BedrockReplay/internal/decode"
	"github.com/Wyze3306/BedrockReplay/internal/proxy"
	"github.com/Wyze3306/BedrockReplay/internal/recfile"
	"github.com/Wyze3306/BedrockReplay/internal/xauth"
)

const usage = `mcreplay — record a Minecraft Bedrock session packet by packet, then replay it to film videos.

Usage:
  mcreplay record  -server host:port [-listen 0.0.0.0:19132] [-o session.mcrec] [-offline]
  mcreplay info    session.mcrec
  mcreplay render  session.mcrec -o video.mp4 [options]   (see mcreplay render -h)
  mcreplay serve   session.mcrec [-listen 0.0.0.0:19133]   (replay into the real game)
  mcreplay shorts  session.mcrec [-template auto] [-o short.mp4]  (auto-edited vertical short)
  mcreplay assets  [-dir DIR]                               (download the vanilla resource pack)

Game version: Minecraft Bedrock %s (protocol %d).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, usage, protocol.CurrentVersion, protocol.CurrentProtocol)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))

	var err error
	switch os.Args[1] {
	case "record":
		err = cmdRecord(ctx, os.Args[2:])
	case "info":
		err = cmdInfo(os.Args[2:])
	case "render":
		err = cmdRender(ctx, os.Args[2:])
	case "serve":
		err = cmdServe(ctx, os.Args[2:])
	case "shorts":
		err = cmdShorts(ctx, os.Args[2:])
	case "assets":
		err = cmdAssets(ctx, os.Args[2:])
	case "-h", "--help", "help":
		fmt.Printf(usage, protocol.CurrentVersion, protocol.CurrentProtocol)
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "mcreplay:", err)
		os.Exit(1)
	}
}

func cmdRecord(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("record", flag.ExitOnError)
	server := fs.String("server", "", "server to record, host:port (port 19132 if omitted)")
	listen := fs.String("listen", "0.0.0.0:19132", "address the game connects to")
	out := fs.String("o", "", "recording file (default: <server>-<date>.mcrec)")
	offline := fs.Bool("offline", false, "do not log in to Xbox Live (only for servers with authentication disabled)")
	tokenPath := fs.String("token", xauth.DefaultPath(), "where the Microsoft login is cached")
	noPacks := fs.Bool("no-packs", false, "do not pre-download the server's resource packs")
	_ = fs.Parse(args)
	if *server == "" {
		return fmt.Errorf("record: -server is required")
	}
	remote := withPort(*server)
	if *out == "" {
		*out = fmt.Sprintf("%s-%s.mcrec", sanitize(*server), time.Now().Format("2006-01-02_15-04-05"))
	}
	cfg := proxy.Config{Listen: *listen, Remote: remote, Out: *out, FetchPacks: !*noPacks}
	if !*offline {
		cfg.TokenSource = xauth.TokenSource(*tokenPath)
	}
	return proxy.Run(ctx, cfg)
}

func cmdInfo(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: mcreplay info session.mcrec")
	}
	counts := map[string]int{}
	sizes := map[string]int{}
	var last time.Duration
	var n, errs, packs int
	var markers []string
	var firstErr error
	d := decode.New()
	meta, err := decode.ReadFile(args[0], d, func(ev decode.Event) bool {
		n++
		last = ev.Time
		switch ev.Kind {
		case recfile.KindResourcePack:
			packs++
			return true
		case recfile.KindMarker:
			markers = append(markers, fmt.Sprintf("%s  %s", ev.Time.Round(time.Millisecond), ev.Raw.Payload))
			return true
		}
		if ev.Err != nil {
			errs++
			if firstErr == nil {
				firstErr = ev.Err
			}
		}
		name := fmt.Sprintf("%s %s", ev.Kind, packetName(ev))
		counts[name]++
		sizes[name] += len(ev.Raw.Payload)
		return true
	})
	if err != nil {
		return err
	}
	fmt.Printf("Server:   %s\nPlayer:   %s\nStarted:  %s\nVersion:  %s (protocol %d)\nDuration: %s\nRecords:  %d (%d resource packs, %d decode errors)\n",
		meta.Server, meta.PlayerName, meta.Started.Format(time.RFC1123), meta.GameVersion, meta.Protocol, last.Round(time.Millisecond), n, packs, errs)
	if firstErr != nil {
		fmt.Printf("First decode error: %v\n", firstErr)
	}
	if len(markers) > 0 {
		fmt.Println("\nMarkers:")
		for _, m := range markers {
			fmt.Println("  " + m)
		}
	}
	names := make([]string, 0, len(counts))
	for k := range counts {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool { return counts[names[i]] > counts[names[j]] })
	fmt.Println("\nPackets:")
	for _, k := range names {
		fmt.Printf("  %7d  %9s  %s\n", counts[k], humanBytes(sizes[k]), k)
	}
	return nil
}

func packetName(ev decode.Event) string {
	if ev.Packet == nil {
		return fmt.Sprintf("packet#%d", ev.Raw.PacketID)
	}
	if u, ok := ev.Packet.(*packet.Unknown); ok {
		return fmt.Sprintf("unknown#%d", u.PacketID)
	}
	return fmt.Sprintf("%T", ev.Packet)[len("*packet."):]
}

func humanBytes(n int) string {
	switch {
	case n > 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n > 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func withPort(s string) string {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return s
		}
		if s[i] == ']' {
			break
		}
	}
	return s + ":19132"
}

func sanitize(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			b[i] = '_'
		}
	}
	return string(b)
}
