package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/Wyze3306/BedrockReplay/internal/replayserver"
	"github.com/Wyze3306/BedrockReplay/internal/world"
)

func cmdServe(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: mcreplay serve session.mcrec [-listen 0.0.0.0:19133] [options]\n\nJoin the address in Minecraft to watch the replay as a spectator. Type !help in the chat.")
		fs.PrintDefaults()
	}
	listen := fs.String("listen", "0.0.0.0:19133", "address to listen on")
	speed := fs.Float64("speed", 1, "initial playback speed")
	from := fs.String("from", "", "start time or marker")
	loop := fs.Bool("loop", false, "start again at the end")
	auth := fs.Bool("auth", false, "require viewers to be signed in to Xbox Live")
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
	var start world.Marker
	if *from != "" {
		rp, err := world.Open(file)
		if err != nil {
			return err
		}
		t, err := parseTime(*from, rp.Markers)
		rp.Close()
		if err != nil {
			return err
		}
		start.Time = t
	}
	return replayserver.Run(ctx, replayserver.Config{File: file, Listen: *listen, Speed: *speed, From: start.Time, Loop: *loop, Auth: *auth})
}
