package text

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"io"
	"math"
	"os"
	"sync/atomic"

	"github.com/go-text/typesetting/font"
)

// ColorGlyph is a color bitmap glyph (emoji) to draw as an image.
type ColorGlyph struct {
	Image *image.RGBA // premultiplied, as image.RGBA defines
	// Key identifies the pixels (face, glyph and bitmap strike); it never
	// collides with ui image keys, which count up from 1.
	Key uint64
	// X, Y, W, H place the image relative to the pen position on the
	// baseline, in physical pixels (y down).
	X, Y, W, H float32
	unit       float32 // em per stored unit (cache entries only)
}

type colorKey struct {
	face, glyph uint32
	ppem        uint16
}

// maxColorGlyphs bounds the decoded bitmap cache.
const maxColorGlyphs = 1024

// ColorFormat describes the color representation a face may contain.
type ColorFormat uint8

const (
	NoColor ColorFormat = iota
	ColorBitmap
	ColorLayers
)

type colorFormatPage struct {
	formats [rasterPageSize]atomic.Uint32
}

// colorFormatTable is an append-only, lock-free table indexed by Face ID - 1.
// Entries are published under FontSystem.mu during registration and read
// atomically by ColorFormat and IsColorFace without locking.
type colorFormatTable struct {
	pages atomic.Pointer[[]*colorFormatPage]
}

func (t *colorFormatTable) publish(id uint32, cf ColorFormat) {
	if id == 0 || uint64(id) > uint64(math.MaxInt) {
		return
	}
	idx := uint64(id - 1)
	pageIdx := idx >> rasterPageShift
	slot := idx & (rasterPageSize - 1)
	if pageIdx >= uint64(math.MaxInt-1) {
		return
	}

	psPtr := t.pages.Load()
	if psPtr == nil || pageIdx >= uint64(len(*psPtr)) {
		var old []*colorFormatPage
		if psPtr != nil {
			old = *psPtr
		}
		next := make([]*colorFormatPage, int(pageIdx)+1)
		copy(next, old)
		for i := len(old); i < len(next); i++ {
			next[i] = new(colorFormatPage)
		}
		t.pages.Store(&next)
		psPtr = &next
	}
	(*psPtr)[pageIdx].formats[slot].Store(uint32(cf))
}

func (t *colorFormatTable) get(id uint32) ColorFormat {
	if id == 0 {
		return NoColor
	}
	psPtr := t.pages.Load()
	if psPtr == nil {
		return NoColor
	}
	idx := uint64(id - 1)
	pageIdx := idx >> rasterPageShift
	if pageIdx >= uint64(len(*psPtr)) {
		return NoColor
	}
	return ColorFormat((*psPtr)[pageIdx].formats[idx&(rasterPageSize-1)].Load())
}

// ColorFormat reports the color representation of face without locking.
func (fs *FontSystem) ColorFormat(face uint32) ColorFormat {
	if fs == nil {
		return NoColor
	}
	return fs.colorTable.get(face)
}

// IsColorFace reports whether the face may contain color glyphs.
func (fs *FontSystem) IsColorFace(face uint32) bool {
	return fs.ColorFormat(face) != NoColor
}

func colorPpem(size float64) uint16 {
	return uint16(min(math.Ceil(size), math.MaxUint16))
}

// ColorGlyph returns the color bitmap of a glyph at size physical pixels
// per em, scaled from the font's nearest larger strike; ok is false for
// glyphs without one (draw those with RasterizeGlyph).
func (fs *FontSystem) ColorGlyph(face, glyph uint32, size float32) (ColorGlyph, bool) {
	if fs.ColorFormat(face) != ColorBitmap || !isPositiveFinite(size) || size > maxFontSize {
		return ColorGlyph{}, false
	}
	if spec := fs.rasterSpecs.get(face); spec != nil {
		if spec.web != nil {
			return spec.web.colorGlyph(face, glyph, size)
		}
		if spec.webEvicted {
			return ColorGlyph{}, false
		}
	}
	cg, ok, webEp := fs.colorGlyphLocked(face, glyph, size)
	if webEp != nil {
		return webEp.colorGlyph(face, glyph, size)
	}
	return cg, ok
}

func (fs *FontSystem) colorGlyphLocked(face, glyph uint32, size float32) (ColorGlyph, bool, *webGlyphEpoch) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed || face == 0 || uint64(face) > uint64(len(fs.faces)) {
		return ColorGlyph{}, false, nil
	}
	r := fs.faces[face-1]
	if r == nil {
		if spec := fs.rasterSpecs.get(face); spec != nil && spec.web != nil {
			return ColorGlyph{}, false, spec.web
		}
		return ColorGlyph{}, false, nil
	}
	f := fs.load(r)
	if f == nil || fs.closed {
		return ColorGlyph{}, false, nil
	}
	ppem := colorPpem(float64(size))
	k := colorKey{face, glyph, ppem}
	cg, cached := fs.colors[k]
	if !cached {
		if r.ct != nil {
			cg = ctColorGlyph(r, glyph, ppem)
		} else {
			cg = decodeColorGlyph(r, f, glyph, ppem)
		}
		if len(fs.colors) >= maxColorGlyphs {
			clear(fs.colors)
		}
		fs.colors[k] = cg
	}
	if cg == nil {
		return ColorGlyph{}, false, nil
	}
	out := *cg
	s := size * cg.unit
	out.X, out.Y, out.W, out.H, out.unit = cg.X*s, cg.Y*s, cg.W*s, cg.H*s, 0
	return out, true, nil
}

// prepareEmoji prefers CBDT bitmaps and accepts COLR/CPAL on Windows.
// CoreText handles color glyphs separately on macOS.
func prepareEmoji(fam family, allowCOLR bool) family {
	var out family
	for _, r := range fam {
		if r.data != nil {
			continue
		}
		f, err := os.Open(r.path)
		if err != nil {
			continue
		}
		dir, err := readTableDir(f, r.index)
		f.Close()
		if err != nil {
			continue
		}
		switch {
		case dir["CBDT"].length != 0:
			r.color = ColorBitmap
		case allowCOLR && dir["COLR"].length != 0 && dir["CPAL"].length != 0:
			r.color = ColorLayers
		default:
			continue
		}
		out = append(out, r)
	}
	return out
}

func ctColorGlyphBounds(ext font.GlyphExtents, upem float64, ppem uint16) (x0, y0, y1, w, h int, ok bool) {
	if ppem == 0 || !(upem > 0) || math.IsNaN(upem) || math.IsInf(upem, 0) {
		return 0, 0, 0, 0, 0, false
	}
	xb, yb, ew, eh := float64(ext.XBearing), float64(ext.YBearing), float64(ext.Width), float64(ext.Height)
	if math.IsNaN(xb) || math.IsInf(xb, 0) ||
		math.IsNaN(yb) || math.IsInf(yb, 0) ||
		math.IsNaN(ew) || math.IsInf(ew, 0) ||
		math.IsNaN(eh) || math.IsInf(eh, 0) ||
		ew <= 0 || eh >= 0 {
		return 0, 0, 0, 0, 0, false
	}
	k := float64(ppem) / upem
	fx0 := math.Floor(xb*k) - 1
	fx1 := math.Ceil((xb+ew)*k) + 1
	fy0 := math.Floor(-yb*k) - 1
	fy1 := math.Ceil(-(yb+eh)*k) + 1
	if math.IsNaN(fx0) || math.IsInf(fx0, 0) ||
		math.IsNaN(fx1) || math.IsInf(fx1, 0) ||
		math.IsNaN(fy0) || math.IsInf(fy0, 0) ||
		math.IsNaN(fy1) || math.IsInf(fy1, 0) {
		return 0, 0, 0, 0, 0, false
	}
	const maxCoord = float64(math.MaxInt32)
	if math.Abs(fx0) > maxCoord || math.Abs(fx1) > maxCoord ||
		math.Abs(fy0) > maxCoord || math.Abs(fy1) > maxCoord {
		return 0, 0, 0, 0, 0, false
	}
	x0, x1 := int(fx0), int(fx1)
	y0, y1 = int(fy0), int(fy1)
	w, h = x1-x0, y1-y0
	if w <= 0 || h <= 0 || w > maxMask || h > maxMask || w > maxGlyphPNGPixels/h {
		return 0, 0, 0, 0, 0, false
	}
	return x0, y0, y1, w, h, true
}

// ctColorGlyph renders a color glyph with CoreText at ppem pixels per em,
// one pixel larger on every side than its bounds for the antialiased edge
// of scaled bitmaps; X, Y, W, H are pixels at ppem.
func ctColorGlyph(r *faceRec, glyph uint32, ppem uint16) *ColorGlyph {
	if r == nil || r.ct == nil {
		return nil
	}
	ext, ok := r.ct.extents(font.GID(glyph))
	if !ok {
		return nil
	}
	x0, y0, y1, w, h, ok := ctColorGlyphBounds(ext, r.upem, ppem)
	if !ok {
		return nil
	}
	k := float64(ppem) / r.upem
	img := r.ct.rasterizeColor(font.GID(glyph), k, float64(-x0), float64(y1), w, h)
	if img == nil {
		return nil
	}
	return &ColorGlyph{Image: img, Key: colorGlyphKey(r.id, glyph, ppem), unit: 1 / float32(ppem),
		X: float32(x0), Y: float32(y0), W: float32(w), H: float32(h)}
}

// colorGlyphKey identifies the pixels of a color glyph for the GPU's image
// cache; the high bit keeps it apart from ui image keys.
func colorGlyphKey(face, glyph uint32, ppem uint16) uint64 {
	return 1<<63 | uint64(face)<<40 | uint64(glyph&0xffffff)<<16 | uint64(ppem)
}

// decodeColorGlyph decodes a CBDT or sbix PNG glyph; X, Y, W, H are left in
// units of unit em.
func decodeColorGlyph(r *faceRec, f *font.Face, glyph uint32, ppem uint16) *ColorGlyph {
	f.SetPpem(ppem, ppem)
	defer f.SetPpem(0, 0)
	gid := font.GID(glyph)
	bm, ok := f.GlyphDataBitmap(gid)
	if !ok || bm.Format != font.PNG {
		return nil
	}
	ext, ok := f.GlyphExtents(gid)
	if !ok || ext.Width == 0 || ext.Height == 0 {
		return nil
	}
	rgba := decodePNG(bm.Data)
	if rgba == nil {
		return nil
	}
	return &ColorGlyph{Image: rgba, Key: colorGlyphKey(r.id, glyph, ppem), unit: 1 / float32(r.upem),
		X: ext.XBearing, Y: -ext.YBearing, W: ext.Width, H: -ext.Height}
}

// Limit each cached PNG glyph to 16 MiB of RGBA pixels.
const maxGlyphPNGPixels = 4 << 20

func decodePNG(data []byte) *image.RGBA {
	return decodePNGWith(data, png.Decode)
}

func decodePNGWith(data []byte, decode func(io.Reader) (image.Image, error)) (rgba *image.RGBA) {
	defer func() {
		if recover() != nil {
			rgba = nil
		}
	}()

	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxMask || cfg.Height > maxMask || cfg.Width > maxGlyphPNGPixels/cfg.Height {
		return nil
	}
	img, err := decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := img.Bounds()
	if b.Dx() != cfg.Width || b.Dy() != cfg.Height {
		return nil
	}
	rgba = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Rect, img, b.Min, draw.Src)
	return rgba
}
