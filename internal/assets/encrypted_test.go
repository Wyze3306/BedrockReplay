package assets

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"testing"
)

func TestDecryptPack(t *testing.T) {
	contentKey := "0123456789abcdef0123456789ABCDEF"
	fileKey := "fedcba9876543210FEDCBA9876543210"
	secret := []byte(`{"format_version":"1.10.0"}`)
	encFile, _ := cfb8Encrypt([]byte(fileKey), secret)
	list, _ := json.Marshal(map[string]any{"content": []map[string]string{{"path": "blocks.json", "key": fileKey}, {"path": "manifest.json"}}})
	encList, _ := cfb8Encrypt([]byte(contentKey), list)
	header := make([]byte, 0x100)
	copy(header[4:], []byte{0xfc, 0xb9, 0xcf, 0x9b})

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, b []byte) { w, _ := zw.Create(name); w.Write(b) }
	add("pack/manifest.json", []byte(`{}`))
	add("pack/contents.json", append(header, encList...))
	add("pack/blocks.json", encFile)
	zw.Close()

	out, err := DecryptPack(buf.Bytes(), contentKey)
	if err != nil {
		t.Fatal(err)
	}
	zr, _ := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	for _, f := range zr.File {
		if f.Name == "pack/blocks.json" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			if !bytes.Equal(b, secret) {
				t.Fatalf("got %q", b)
			}
			return
		}
	}
	t.Fatal("blocks.json missing")
}
