package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
)

func cmdAssets(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("assets", flag.ExitOnError)
	dir := fs.String("dir", assets.DefaultVanillaDir(), "where to put the vanilla resource pack")
	force := fs.Bool("force", false, "download again even if present")
	fs.Parse(args)
	if assets.HasVanilla(*dir) && !*force {
		fmt.Printf("vanilla resource pack already in %s (use -force to update)\n", *dir)
		return nil
	}
	fmt.Printf("downloading the vanilla resource pack (Mojang/bedrock-samples) into %s...\n", *dir)
	if err := assets.DownloadVanilla(*dir, os.Stderr); err != nil {
		return err
	}
	fmt.Println("done")
	return nil
}
