package recfile

import (
	"bytes"
	"io"
	"testing"
	"time"
)

type nopCloser struct{ *bytes.Buffer }

func (nopCloser) Close() error { return nil }

func TestRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w, err := Create(nopCloser{&buf}, Meta{Server: "example:19132", PlayerName: "P"})
	if err != nil {
		t.Fatal(err)
	}
	recs := []Record{
		{Time: 0, Kind: KindClientbound, PacketID: 11, Payload: []byte("start")},
		{Time: 50 * time.Millisecond, Kind: KindServerbound, PacketID: 144, Payload: bytes.Repeat([]byte{7}, 1000)},
		{Time: 2 * time.Second, Kind: KindMarker, Payload: []byte("but")},
	}
	for _, r := range recs {
		if err := w.WriteAt(r.Time, r.Kind, r.PacketID, r.Payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Open(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if r.Meta.PlayerName != "P" || r.Meta.Server != "example:19132" {
		t.Fatalf("meta %+v", r.Meta)
	}
	for i, want := range recs {
		got, err := r.Next()
		if err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
		if got.Time != want.Time || got.Kind != want.Kind || got.PacketID != want.PacketID || !bytes.Equal(got.Payload, want.Payload) {
			t.Fatalf("record %d: got %+v", i, got)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}
	// A truncated file (crash during recording) reads up to the cut without error.
	r, _ = Open(bytes.NewReader(buf.Bytes()[:buf.Len()-5]))
	for {
		if _, err := r.Next(); err != nil {
			if err != io.EOF {
				t.Fatalf("truncated: %v", err)
			}
			break
		}
	}
}
