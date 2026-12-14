package gpu

import (
	"image"
	"image/color"

	"github.com/linuxsong/ambi/internal/scene"
)

var (
	black = scene.Color{R: 0, G: 0, B: 0, A: 1}
	white = scene.Color{R: 1, G: 1, B: 1, A: 1}
	red   = scene.Color{R: 1, A: 1}
	green = scene.Color{G: 1, A: 1}
	blue  = scene.Color{B: 1, A: 1}
)

func rgba(c scene.Color) color.RGBA {
	return color.RGBA{uint8(c.R*255 + .5), uint8(c.G*255 + .5), uint8(c.B*255 + .5), uint8(c.A*255 + .5)}
}

// fakeRaster serves synthetic masks and counts rasterizations per key.
type fakeRaster struct {
	calls map[scene.GlyphKey]int
	masks map[uint32]fakeGlyph
}

type fakeGlyph struct {
	mask   *image.Alpha
	ox, oy int
}

func newFakeRaster() *fakeRaster {
	return &fakeRaster{calls: map[scene.GlyphKey]int{}, masks: map[uint32]fakeGlyph{}}
}

// solid registers glyph id as a w×h mask of value v drawn above the baseline.
func (f *fakeRaster) solid(id uint32, w, h int, v uint8) {
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	for i := range m.Pix {
		m.Pix[i] = v
	}
	f.masks[id] = fakeGlyph{m, 0, -h}
}

func (f *fakeRaster) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	f.calls[k]++
	g, ok := f.masks[k.Glyph]
	if !ok {
		return nil, 0, 0, false
	}
	return g.mask, g.ox, g.oy, true
}

func (f *fakeRaster) total() int {
	n := 0
	for _, v := range f.calls {
		n += v
	}
	return n
}

func key(id uint32) scene.GlyphKey { return scene.GlyphKey{Face: 1, Glyph: id, Size: 16} }

// texel is the coverage of pixel (x, y) of the 8x8 mask of glyph id in list
// scenes. Values are distinct within a mask, so misplaced texels show.
func texel(id uint32, x, y int) uint8 { return uint8(40 + (id*5+uint32(y*8+x)*3)%210) }

// listScene draws glyph ids, in order, as 8x8 masks on an 8-column grid of
// whole-pixel positions.
func listScene(f *fakeRaster, ids ...uint32) *scene.Scene {
	var sc scene.Scene
	sc.Reset(64, 64, black)
	for i, id := range ids {
		m := image.NewAlpha(image.Rect(0, 0, 8, 8))
		for y := 0; y < 8; y++ {
			for x := 0; x < 8; x++ {
				m.SetAlpha(x, y, color.Alpha{texel(id, x, y)})
			}
		}
		f.masks[id] = fakeGlyph{m, 0, -8}
		sc.AddGlyph(scene.Glyph{Key: key(id), X: float32(i % 8 * 8), Y: float32(i/8*8 + 8), Color: white})
	}
	return &sc
}

// ids returns [from, to).
func ids(from, to uint32) []uint32 {
	var out []uint32
	for id := from; id < to; id++ {
		out = append(out, id)
	}
	return out
}

// gridScene draws glyph ids [from, to) as 8x8 masks on an 8-column grid.
func gridScene(f *fakeRaster, from, to uint32) *scene.Scene {
	return listScene(f, ids(from, to)...)
}

func imageScene(imgs ...scene.Image) *scene.Scene {
	var sc scene.Scene
	sc.Reset(64, 64, black)
	for _, img := range imgs {
		sc.AddImage(img)
	}
	return &sc
}

func maskScene(masks ...scene.Mask) *scene.Scene {
	var sc scene.Scene
	sc.Reset(64, 64, black)
	for _, m := range masks {
		sc.AddMask(m)
	}
	return &sc
}

// coverageMask has coverage x*20+y*7 at (x, y).
func coverageMask(w, h int) *image.Alpha {
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.Pix[y*m.Stride+x] = uint8(x*20 + y*7)
		}
	}
	return m
}

func plainLayer(b scene.Rect, opacity float32) scene.Layer {
	return scene.Layer{Bounds: b, Opacity: opacity, Scale: 1}
}

// solidImage returns a w×h image of one premultiplied color.
func solidImage(w, h int, c color.RGBA) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return m
}
