// Package assets loads Bedrock resource packs: the vanilla pack (downloaded once from Mojang's
// bedrock-samples repository) with the server's packs from the recording layered on top.
package assets

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Layer is one resource pack.
type Layer interface {
	Open(name string) ([]byte, error)
	List(dir string) []string // file names (full paths) under dir, recursively
	Name() string
}

// FS is a stack of packs; later layers override earlier ones.
type FS struct {
	layers []Layer
}

// Add pushes a layer on top.
func (f *FS) Add(l Layer) { f.layers = append(f.layers, l) }

// Layers returns the layers, bottom first.
func (f *FS) Layers() []Layer { return f.layers }

// Read returns a file from the top-most layer that has it.
func (f *FS) Read(name string) ([]byte, error) {
	for i := len(f.layers) - 1; i >= 0; i-- {
		if b, err := f.layers[i].Open(name); err == nil {
			return b, nil
		}
	}
	return nil, fs.ErrNotExist
}

// ReadAll returns the file from every layer that has it, bottom first (for JSON files that merge).
func (f *FS) ReadAll(name string) [][]byte {
	var out [][]byte
	for _, l := range f.layers {
		if b, err := l.Open(name); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// List lists files under dir across all layers.
func (f *FS) List(dir string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range f.layers {
		for _, n := range l.List(dir) {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Strings(out)
	return out
}

// DirLayer is a pack stored in a directory.
type DirLayer struct{ Root string }

func (d DirLayer) Name() string { return d.Root }

func (d DirLayer) Open(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(d.Root, filepath.FromSlash(name)))
}

func (d DirLayer) List(dir string) []string {
	var out []string
	root := filepath.Join(d.Root, filepath.FromSlash(dir))
	_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			rel, _ := filepath.Rel(d.Root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

// ZipLayer is a pack stored as a zip (as servers send them). The pack root is the folder holding
// manifest.json, which may be nested.
type ZipLayer struct {
	name   string
	files  map[string]*zip.File
	prefix string
}

// NewZipLayer opens a pack zip.
func NewZipLayer(name string, data []byte) (*ZipLayer, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	z := &ZipLayer{name: name, files: map[string]*zip.File{}}
	best := -1
	for _, f := range zr.File {
		n := strings.TrimPrefix(path.Clean("/"+f.Name), "/")
		z.files[n] = f
		if path.Base(n) == "manifest.json" {
			depth := strings.Count(n, "/")
			if best < 0 || depth < best {
				best = depth
				z.prefix = strings.TrimSuffix(n, "manifest.json")
			}
		}
	}
	return z, nil
}

func (z *ZipLayer) Name() string { return z.name }

func (z *ZipLayer) Open(name string) ([]byte, error) {
	f, ok := z.files[z.prefix+name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

func (z *ZipLayer) List(dir string) []string {
	var out []string
	p := z.prefix + strings.TrimSuffix(dir, "/") + "/"
	for n := range z.files {
		if strings.HasPrefix(n, p) && !strings.HasSuffix(n, "/") {
			out = append(out, strings.TrimPrefix(n, z.prefix))
		}
	}
	return out
}

// ErrEncrypted is returned for packs whose content is encrypted and no key was recorded.
var ErrEncrypted = errors.New("resource pack is encrypted")

// UnmarshalJSONC decodes JSON that may contain // and /* */ comments and trailing commas, as
// Bedrock packs often do.
func UnmarshalJSONC(b []byte, v any) error {
	return json.Unmarshal(cleanJSON(b), v)
}

func cleanJSON(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	out := make([]byte, 0, len(b))
	inStr, esc := false, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch {
		case c == '"':
			inStr = true
			out = append(out, c)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
				i++
			}
			i++
		case c == ',':
			// Drop trailing commas.
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\n' || b[j] == '\r' || b[j] == '\t') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}
