package camera

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/Wyze3306/BedrockReplay/internal/render"
)

func TestLookAtMatchesDir(t *testing.T) {
	for _, d := range []mgl32.Vec3{{1, 0, 0}, {0, 0, 1}, {-1, -1, 2}, {0.3, 0.8, -1}} {
		yaw, pitch := LookAt(mgl32.Vec3{}, d)
		got := render.Camera{Yaw: yaw, Pitch: pitch}.Dir()
		if got.Sub(d.Normalize()).Len() > 1e-4 {
			t.Errorf("%v: yaw %.1f pitch %.1f gives %v", d, yaw, pitch, got)
		}
	}
}

func TestCatmullPassesThroughKeys(t *testing.T) {
	if v := catmull(0, 1, 5, 2, 0); v != 1 {
		t.Fatal(v)
	}
	if v := catmull(0, 1, 5, 2, 1); math.Abs(float64(v-5)) > 1e-5 {
		t.Fatal(v)
	}
}

func TestParse(t *testing.T) {
	for _, s := range []string{"auto", "pov", "pov:Steve", "third:Steve:5", "front", "orbit::8:30", "fixed:1,2,3,90,10"} {
		if _, err := Parse(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	if _, err := Parse("nope"); err == nil {
		t.Error("expected error")
	}
}
