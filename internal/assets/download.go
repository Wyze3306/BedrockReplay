package assets

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// VanillaRepo is Mojang's official repository of the vanilla packs.
const VanillaRepo = "https://github.com/Mojang/bedrock-samples"

// vanillaPaths are the parts of the vanilla resource pack the renderer uses.
var vanillaPaths = []string{
	"blocks.json", "biomes_client.json", "textures/terrain_texture.json", "textures/flipbook_textures.json",
	"textures/item_texture.json", "textures/blocks/", "textures/entity/", "textures/items/",
	"textures/colormap/", "textures/environment/", "textures/models/", "textures/particle/", "models/", "entity/",
}

// DefaultVanillaDir is where the vanilla pack is cached.
func DefaultVanillaDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "mcreplay", "vanilla")
}

// HasVanilla reports whether dir holds a downloaded vanilla pack.
func HasVanilla(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "blocks.json"))
	return err == nil
}

// DownloadVanilla fetches the vanilla resource pack into dir. It uses git (sparse checkout, ~60 MB)
// when available and falls back to the GitHub tarball.
func DownloadVanilla(dir string, log io.Writer) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), "vanilla-dl-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if _, err := exec.LookPath("git"); err == nil {
		if err := gitSparse(tmp, log); err == nil {
			return install(filepath.Join(tmp, "repo", "resource_pack"), dir)
		} else {
			fmt.Fprintln(log, "git download failed, trying the tarball:", err)
		}
	}
	if err := tarball(tmp, log); err != nil {
		return err
	}
	return install(filepath.Join(tmp, "resource_pack"), dir)
}

func gitSparse(tmp string, log io.Writer) error {
	repo := filepath.Join(tmp, "repo")
	run := func(args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Stdout, cmd.Stderr = log, log
		cmd.Env = append(os.Environ(), "GIT_LFS_SKIP_SMUDGE=1")
		return cmd.Run()
	}
	fmt.Fprintln(log, "downloading the vanilla resource pack from", VanillaRepo)
	if err := run("clone", "--quiet", "--depth", "1", "--filter=blob:none", "--sparse", VanillaRepo, repo); err != nil {
		return err
	}
	args := []string{"-C", repo, "sparse-checkout", "set", "--no-cone"}
	for _, p := range vanillaPaths {
		args = append(args, "/resource_pack/"+p)
	}
	return run(args...)
}

func tarball(tmp string, log io.Writer) error {
	url := VanillaRepo + "/archive/refs/heads/main.tar.gz"
	fmt.Fprintln(log, "downloading", url)
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// Strip the top folder ("bedrock-samples-main/").
		_, name, ok := strings.Cut(h.Name, "/")
		if !ok || !strings.HasPrefix(name, "resource_pack/") || h.Typeflag != tar.TypeReg {
			continue
		}
		rel := strings.TrimPrefix(name, "resource_pack/")
		wanted := false
		for _, p := range vanillaPaths {
			if rel == p || strings.HasSuffix(p, "/") && strings.HasPrefix(rel, p) {
				wanted = true
			}
		}
		if !wanted || strings.Contains(rel, "..") {
			continue
		}
		dst := filepath.Join(tmp, "resource_pack", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		f, err := os.Create(dst)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, tr)
		f.Close()
		if err != nil {
			return err
		}
	}
}

func install(src, dst string) error {
	if _, err := os.Stat(filepath.Join(src, "blocks.json")); err != nil {
		return fmt.Errorf("downloaded pack is incomplete (no blocks.json)")
	}
	_ = os.RemoveAll(dst)
	return os.Rename(src, dst)
}
