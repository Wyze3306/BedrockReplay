package assets

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// DecryptPack decrypts an encrypted Bedrock resource pack (as sent by servers with a content key)
// and returns a plain zip.
//
// Layout: contents.json starts with a 256-byte header (version, magic 0x9BCFB9FC, content id) and
// is followed by AES-256-CFB8 data, keyed with the content key (IV = first 16 bytes of the key).
// The decrypted JSON lists every file with its own key; files are encrypted the same way.
func DecryptPack(data []byte, contentKey string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	files := map[string]*zip.File{}
	root := ""
	for _, f := range zr.File {
		files[f.Name] = f
		if path.Base(f.Name) == "manifest.json" && (root == "" || len(f.Name) < len(root)+len("manifest.json")) {
			root = strings.TrimSuffix(f.Name, "manifest.json")
		}
	}
	read := func(name string) ([]byte, error) {
		f, ok := files[name]
		if !ok {
			return nil, fmt.Errorf("%s: not found", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}
	raw, err := read(root + "contents.json")
	if err != nil {
		return nil, err
	}
	if len(raw) < 0x100 || !bytes.Equal(raw[4:8], []byte{0xfc, 0xb9, 0xcf, 0x9b}) {
		return nil, errors.New("contents.json is not encrypted")
	}
	plain, err := cfb8Decrypt([]byte(contentKey), raw[0x100:])
	if err != nil {
		return nil, err
	}
	var contents struct {
		Content []struct {
			Path string `json:"path"`
			Key  string `json:"key"`
		} `json:"content"`
	}
	if err := json.Unmarshal(bytes.TrimRight(plain, "\x00"), &contents); err != nil {
		return nil, fmt.Errorf("wrong content key? %w", err)
	}
	keys := map[string]string{}
	for _, c := range contents.Content {
		if c.Key != "" {
			keys[root+c.Path] = c.Key
		}
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Name == root+"contents.json" {
			continue
		}
		b, err := read(f.Name)
		if err != nil {
			return nil, err
		}
		if k, ok := keys[f.Name]; ok {
			if b, err = cfb8Decrypt([]byte(k), b); err != nil {
				return nil, err
			}
		}
		w, err := zw.Create(f.Name)
		if err != nil {
			return nil, err
		}
		w.Write(b)
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// cfb8Decrypt decrypts AES-CFB8 with IV = key[:16].
func cfb8Decrypt(key, data []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	reg := make([]byte, 16)
	copy(reg, key[:16])
	tmp := make([]byte, 16)
	out := make([]byte, len(data))
	for i, c := range data {
		block.Encrypt(tmp, reg)
		out[i] = c ^ tmp[0]
		copy(reg, reg[1:])
		reg[15] = c
	}
	return out, nil
}

// cfb8Encrypt is the inverse of cfb8Decrypt (used by tests).
func cfb8Encrypt(key, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	reg := make([]byte, 16)
	copy(reg, key[:16])
	tmp := make([]byte, 16)
	out := make([]byte, len(data))
	for i, p := range data {
		block.Encrypt(tmp, reg)
		out[i] = p ^ tmp[0]
		copy(reg, reg[1:])
		reg[15] = out[i]
	}
	return out, nil
}
