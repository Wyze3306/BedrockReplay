// Package xauth provides a Microsoft account token source that is cached on disk, so the device-code
// login (open a URL, type a code) is only needed once.
package xauth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/sandertv/gophertunnel/minecraft/auth"
	"golang.org/x/oauth2"
)

// DefaultPath is where the token is cached.
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "mcreplay", "xbox-token.json")
}

// TokenSource returns a token source backed by the cache file at path. The first time, it prints a
// microsoft.com/link URL and a code to stdout.
func TokenSource(path string) oauth2.TokenSource {
	var src oauth2.TokenSource
	if b, err := os.ReadFile(path); err == nil {
		var t oauth2.Token
		if json.Unmarshal(b, &t) == nil && t.RefreshToken != "" {
			src = auth.RefreshTokenSourceWriter(&t, os.Stdout)
		}
	}
	if src == nil {
		fmt.Println("mcreplay: sign in with the Microsoft account that owns Minecraft (only needed once):")
		src = auth.WriterTokenSource(os.Stdout)
	}
	return &cached{src: src, path: path}
}

type cached struct {
	mu   sync.Mutex
	src  oauth2.TokenSource
	path string
	last string
}

func (c *cached) Token() (*oauth2.Token, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, err := c.src.Token()
	if err != nil {
		return nil, err
	}
	if t.RefreshToken != c.last {
		c.last = t.RefreshToken
		if b, err := json.Marshal(t); err == nil {
			_ = os.MkdirAll(filepath.Dir(c.path), 0o700)
			_ = os.WriteFile(c.path, b, 0o600)
		}
	}
	return t, nil
}
