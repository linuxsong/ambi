package text

import (
	"encoding/binary"
	"image/color"
	"sort"

	ot "github.com/go-text/typesetting/font/opentype"

	"github.com/linuxsong/ambi/internal/scene"
)

var (
	tagCOLR = ot.MustNewTag("COLR")
	tagCPAL = ot.MustNewTag("CPAL")
)

const foregroundPaletteIndex = 0xffff

// GlyphLayer is one outline and its tint in a COLRv0 glyph. The same
// outline mask can be shared by layers with different tints.
type GlyphLayer struct {
	Glyph      uint16
	tint       color.NRGBA
	foreground bool
}

// Color resolves the layer tint at paint time, including text opacity.
func (l GlyphLayer) Color(text scene.Color) scene.Color {
	if l.foreground {
		return text
	}
	const unit = 1.0 / 255
	return scene.Color{
		R: float32(l.tint.R) * unit, G: float32(l.tint.G) * unit, B: float32(l.tint.B) * unit,
		A: float32(l.tint.A) * unit * text.A,
	}
}

type colorBase struct {
	glyph, first, count uint16
}

type colrTable struct {
	bases  []colorBase // sorted by glyph ID
	layers []GlyphLayer
}

// GlyphLayers returns the immutable, bottom-to-top layers of a glyph, or
// nil if it has no COLRv0 representation. The caller must not modify them.
func (fs *FontSystem) GlyphLayers(face, glyph uint32) []GlyphLayer {
	if fs.ColorFormat(face) != ColorLayers {
		return nil
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.closed || face == 0 || uint64(face) > uint64(len(fs.faces)) {
		return nil
	}
	r := fs.faces[face-1]
	if r == nil || fs.load(r) == nil || fs.closed {
		return nil
	}
	return r.colr.glyphLayers(glyph)
}

func (c *colrTable) glyphLayers(glyph uint32) []GlyphLayer {
	if c == nil {
		return nil
	}
	i := sort.Search(len(c.bases), func(i int) bool { return uint32(c.bases[i].glyph) >= glyph })
	if i == len(c.bases) || uint32(c.bases[i].glyph) != glyph {
		return nil
	}
	b := c.bases[i]
	first, end := int(b.first), int(b.first)+int(b.count)
	return c.layers[first:end:end]
}

// parseCOLRv0 reads only the v0 records, present at the same offsets in the
// version 0 and 1 headers. Palette 0 is resolved once, keeping neither
// raw table nor any of the v1 paint data here.
func parseCOLRv0(colr, cpal []byte) *colrTable {
	be := binary.BigEndian
	if len(colr) < 14 {
		return nil
	}
	version := be.Uint16(colr)
	headerSize := uint32(14)
	if version == 1 {
		headerSize = 34
	}
	if version > 1 || len(colr) < int(headerSize) {
		return nil
	}
	nBase, nLayer := int(be.Uint16(colr[2:])), int(be.Uint16(colr[12:]))
	baseOff, layerOff := be.Uint32(colr[4:]), be.Uint32(colr[8:])
	if nBase == 0 || nLayer == 0 || baseOff < headerSize || layerOff < headerSize {
		return nil
	}
	bases, layers := colorRecords(colr, baseOff, nBase, 6), colorRecords(colr, layerOff, nLayer, 4)
	palette := paletteZero(cpal)
	if bases == nil || layers == nil || palette == nil {
		return nil
	}

	out := &colrTable{bases: make([]colorBase, nBase), layers: make([]GlyphLayer, nLayer)}
	for i := range out.bases {
		b := bases[6*i:]
		base := colorBase{be.Uint16(b), be.Uint16(b[2:]), be.Uint16(b[4:])}
		if int(base.first)+int(base.count) > nLayer || (i > 0 && base.glyph <= out.bases[i-1].glyph) {
			return nil
		}
		out.bases[i] = base
	}
	for i := range out.layers {
		l := layers[4*i:]
		layer := GlyphLayer{Glyph: be.Uint16(l)}
		index := int(be.Uint16(l[2:]))
		switch {
		case index == foregroundPaletteIndex:
			layer.foreground = true
		case index < len(palette)/4:
			bgra := palette[4*index:]
			layer.tint = color.NRGBA{R: bgra[2], G: bgra[1], B: bgra[0], A: bgra[3]}
		default:
			return nil
		}
		out.layers[i] = layer
	}
	return out
}

// paletteZero returns the BGRA entries of the first CPAL palette. The v1
// metadata follows the v0 header and palette offsets and is not needed.
func paletteZero(cpal []byte) []byte {
	be := binary.BigEndian
	if len(cpal) < 14 {
		return nil
	}
	version := be.Uint16(cpal)
	entries := int(be.Uint16(cpal[2:]))
	palettes := int(be.Uint16(cpal[4:]))
	count := int(be.Uint16(cpal[6:]))
	off := be.Uint32(cpal[8:])
	headerSize := 12 + 2*palettes
	if version == 1 {
		headerSize += 12
	}
	if version > 1 || entries == 0 || palettes == 0 || off < uint32(headerSize) {
		return nil
	}
	first := int(be.Uint16(cpal[12:]))
	records := colorRecords(cpal, off, count, 4)
	if records == nil || first+entries > count {
		return nil
	}
	return records[4*first : 4*(first+entries)]
}

func colorRecords(raw []byte, offset uint32, count, size int) []byte {
	end := uint64(offset) + uint64(count*size)
	if end > uint64(len(raw)) {
		return nil
	}
	return raw[int(offset):int(end)]
}
