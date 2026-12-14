package render

import (
	"math"
	"sync"

	"github.com/Wyze3306/BedrockReplay/internal/assets"
)

// mip is a texture with its mipmap chain, so distant surfaces do not shimmer in videos.
type mip struct {
	levels []*assets.Texture
}

type mipCache struct {
	mu sync.Mutex
	m  map[*assets.Texture]*mip
}

func newMipCache() *mipCache { return &mipCache{m: map[*assets.Texture]*mip{}} }

func (c *mipCache) get(t *assets.Texture) *mip {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.m[t]; ok {
		return m
	}
	m := &mip{levels: []*assets.Texture{t}}
	cur := t
	for cur.W >= 2 && cur.H >= 2 && cur.W%2 == 0 && cur.H%2 == 0 && len(m.levels) < 5 {
		cur = downsample(cur)
		m.levels = append(m.levels, cur)
	}
	c.m[t] = m
	return m
}

// downsample halves a texture, averaging colours of visible texels only (so leaf edges keep their
// colour instead of turning black) and keeping alpha as coverage.
func downsample(t *assets.Texture) *assets.Texture {
	w, h := t.W/2, t.H/2
	o := &assets.Texture{W: w, H: h, Pix: make([]uint32, w*h), Frames: 1, FrameH: h, Cutout: t.Cutout, Translucent: t.Translucent}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b, a, n uint32
			var amax uint32
			for _, p := range [4]uint32{t.Pix[(2*y)*t.W+2*x], t.Pix[(2*y)*t.W+2*x+1], t.Pix[(2*y+1)*t.W+2*x], t.Pix[(2*y+1)*t.W+2*x+1]} {
				pa := p >> 24
				a += pa
				if pa > amax {
					amax = pa
				}
				if pa > 0 {
					r += p & 0xff
					g += (p >> 8) & 0xff
					b += (p >> 16) & 0xff
					n++
				}
			}
			if n > 0 {
				r, g, b = r/n, g/n, b/n
			}
			alpha := a / 4
			if t.Cutout && !t.Translucent {
				// Keep cutout textures crisp: a texel is solid when at least half its sources are.
				if a >= 2*255 {
					alpha = 255
				} else {
					alpha = 0
				}
			}
			o.Pix[y*w+x] = r | g<<8 | b<<16 | alpha<<24
		}
	}
	return o
}

// level picks the mip level for a triangle from its texel/pixel ratio.
func (m *mip) level(t *sTri, area2 float32) *assets.Texture {
	if len(m.levels) == 1 {
		return m.levels[0]
	}
	base := m.levels[0]
	var uv [3][2]float32
	for i := range t.v {
		w := 1 / t.v[i].iw
		uv[i] = [2]float32{t.v[i].uw * w * float32(base.W), t.v[i].vw * w * float32(base.H)}
	}
	texArea := float32(math.Abs(float64((uv[1][0]-uv[0][0])*(uv[2][1]-uv[0][1]) - (uv[2][0]-uv[0][0])*(uv[1][1]-uv[0][1]))))
	if area2 <= 0 || texArea <= 0 {
		return base
	}
	l := int(0.5*math.Log2(float64(texArea/area2)) + 0.3)
	if l <= 0 {
		return base
	}
	if l >= len(m.levels) {
		l = len(m.levels) - 1
	}
	return m.levels[l]
}
