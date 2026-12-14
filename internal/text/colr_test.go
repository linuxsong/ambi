package text

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

func testColorTables(version, glyph, layer uint16) (colr, cpal []byte) {
	headerSize := uint32(14)
	if version == 1 {
		headerSize = 34
	}
	be := binary.BigEndian
	colr = be.AppendUint16(nil, version)
	colr = be.AppendUint16(colr, 1) // base glyphs
	colr = be.AppendUint32(colr, headerSize)
	colr = be.AppendUint32(colr, headerSize+6)
	colr = be.AppendUint16(colr, 2) // layers
	if version == 1 {
		// A v1 PaintSolid for the same base glyph, after the v0 records.
		colr = be.AppendUint32(colr, headerSize+14)
		colr = append(colr, make([]byte, 16)...)
	}
	colr = be.AppendUint16(colr, glyph)
	colr = be.AppendUint16(colr, 0)
	colr = be.AppendUint16(colr, 2)
	colr = be.AppendUint16(colr, glyph)
	colr = be.AppendUint16(colr, 0)
	colr = be.AppendUint16(colr, layer)
	colr = be.AppendUint16(colr, foregroundPaletteIndex)
	if version == 1 {
		colr = be.AppendUint32(colr, 1)
		colr = be.AppendUint16(colr, glyph)
		colr = be.AppendUint32(colr, 10)
		colr = append(colr, 2, 0, 0, 0x40, 0) // PaintSolid, palette 0, alpha 1
	}
	// Two distinct palettes; palette 0 points to the second BGRA record.
	cpal = []byte{0, 0, 0, 1, 0, 2, 0, 2, 0, 0, 0, 16, 0, 1, 0, 0,
		255, 0, 0, 255, 0, 128, 255, 128}
	return colr, cpal
}

func TestCOLRv0Layers(t *testing.T) {
	for _, version := range []uint16{0, 1} {
		colr, cpal := testColorTables(version, 10, 20)
		table := parseCOLRv0(colr, cpal)
		if table == nil {
			t.Fatalf("version %d: rejected table", version)
		}
		layers := table.glyphLayers(10)
		if len(layers) != 2 || layers[0].Glyph != 10 || layers[1].Glyph != 20 {
			t.Fatalf("version %d: layers %+v", version, layers)
		}
		for _, glyph := range []uint32{9, 11, 0x1000a} {
			if table.glyphLayers(glyph) != nil {
				t.Fatalf("unexpected layers for glyph %d", glyph)
			}
		}
		fg := scene.Color{B: 1, A: 0.5}
		want := scene.Color{R: 1, G: 128.0 / 255, A: 64.0 / 255}
		if c := layers[0].Color(fg); c != want {
			t.Errorf("palette color %+v, want %+v", c, want)
		}
		if c := layers[1].Color(fg); c != fg {
			t.Errorf("foreground color %+v, want %+v", c, fg)
		}
	}
	colr, cpal := testColorTables(0, 10, 20)
	cpal = []byte{0, 1, 0, 1, 0, 1, 0, 1, 0, 0, 0, 26, 0, 0}
	cpal = append(cpal, make([]byte, 12)...)
	cpal = append(cpal, 0, 128, 255, 128)
	if parseCOLRv0(colr, cpal) == nil {
		t.Fatal("rejected CPAL v1 palette")
	}
}

func TestCOLRv0InvalidTables(t *testing.T) {
	for _, tc := range []struct {
		name string
		cpal bool
		pos  int
		data []byte
	}{
		{"base offset", false, 4, []byte{255, 255, 255, 255}},
		{"layer offset", false, 8, []byte{0, 0, 0, 1}},
		{"layer range", false, 18, []byte{0, 3}},
		{"palette index", false, 22, []byte{0, 2}},
		{"palette offset", true, 8, []byte{255, 255, 255, 255}},
		{"palette range", true, 12, []byte{0, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			colr, cpal := testColorTables(0, 10, 20)
			target := colr
			if tc.cpal {
				target = cpal
			}
			copy(target[tc.pos:], tc.data)
			if parseCOLRv0(colr, cpal) != nil {
				t.Fatal("accepted invalid table")
			}
		})
	}
	colr, cpal := testColorTables(1, 10, 20)
	if parseCOLRv0(colr[:33], cpal) != nil || parseCOLRv0(colr, cpal[:len(cpal)-1]) != nil {
		t.Fatal("accepted truncated table")
	}
}

func TestCOLRv0OutlineLayers(t *testing.T) {
	face, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := face.NominalGlyph('i')
	b, _ := face.NominalGlyph('W')
	colr, cpal := testColorTables(1, uint16(a), uint16(b))
	path := filepath.Join(t.TempDir(), "color.ttf")
	data := testColorFont(t, colr, cpal)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	fs := newGoFS(t)
	r := fs.register(&faceRec{path: path, color: ColorLayers})
	full, err := font.ParseTTF(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if g, ok := full.GlyphDataColor(a); !ok {
		t.Fatal("go-text did not find the v1 paint")
	} else if _, ok := g.Paint.(tables.PaintSolid); !ok {
		t.Fatalf("go-text returned %T, want v1 PaintSolid", g.Paint)
	}
	if f := fs.load(r); f == nil {
		t.Fatal(r.err)
	} else if f.COLR != nil {
		t.Fatal("go-text parsed the hidden COLR table")
	}
	layers := fs.GlyphLayers(r.id, uint32(a))
	if len(layers) != 2 {
		t.Fatalf("layers %+v", layers)
	}
	ink, ok := glyphInkBox(r, a, 32)
	if !ok {
		t.Fatal("no ink for layered glyph")
	}
	for _, layer := range layers {
		mask, x, y, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: r.id, Glyph: uint32(layer.Glyph), Size: 32})
		if !ok || mask == nil || x < ink.x0 || x+mask.Rect.Dx() > ink.x1 || y < ink.y0 || y+mask.Rect.Dy() > ink.y1 {
			t.Errorf("layer %d: mask %v at (%d, %d) outside %+v", layer.Glyph, ok, x, y, ink)
		}
	}
}

func testColorFont(t *testing.T, colr, cpal []byte) []byte {
	t.Helper()
	ld, err := ot.NewLoader(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	tabs := map[string][]byte{"COLR": colr, "CPAL": cpal}
	for _, tag := range ld.Tables() {
		tabs[tag.String()], err = ld.RawTable(tag)
		if err != nil {
			t.Fatal(err)
		}
	}
	return buildTestSFNT(tabs)
}
