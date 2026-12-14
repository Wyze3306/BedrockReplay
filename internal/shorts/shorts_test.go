package shorts

import (
	"image"
	"image/color"
	"testing"
	"time"
)

func TestSpaced(t *testing.T) {
	for in, want := range map[int]string{0: "0", 999: "999", 1394: "1 394", 1234567: "1 234 567"} {
		if got := spaced(in); got != want {
			t.Errorf("spaced(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestOverlaysDraw(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 360, 640))
	st := textStyle{Kind: 1, Size: 60, Fill: color.RGBA{255, 214, 10, 255}, Stroke: color.RGBA{0, 0, 0, 255}, StrokeW: 4, Alpha: 1, Shadow: true, Scale: 1}
	drawText(img, 180, 120, "1 CONTRE 3\nÇA PASSE ?", st)
	drawHearts(img, 20, 500, 3, 13, 1)
	drawIcon(img, swordIcon, 10, 10, 2, 1)
	drawn := 0
	for y := 60; y < 180; y++ {
		for x := 0; x < 360; x++ {
			if c := img.RGBAAt(x, y); c.R > 200 && c.G > 150 && c.B < 90 {
				drawn++
			}
		}
	}
	if drawn < 500 {
		t.Errorf("caption: %d yellow pixels, want a lot more", drawn)
	}
}

func TestMusicLength(t *testing.T) {
	tr := newTrack(3 * time.Second)
	tr.renderMusic(Music{BPM: 128, Seed: 1, Mood: "phonk"}, []Span{{time.Second, 2 * time.Second}}, 0.5)
	tr.explosion(time.Second, 1)
	if len(tr.L) < 3*sampleRate {
		t.Fatalf("track has %d samples, want at least %d", len(tr.L), 3*sampleRate)
	}
	var peak float32
	for _, v := range tr.L {
		peak = max(peak, abs32(v))
	}
	if peak == 0 {
		t.Error("track is silent")
	}
}
