package ui

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func TestScreenshotWindowsScripts(t *testing.T) {
	root := os.Getenv("WINDIR")
	if root == "" {
		root = `C:\Windows`
	}
	if _, err := os.Stat(filepath.Join(root, "Fonts", "Leelawui.ttf")); err != nil && os.Getenv("AMBI_VM_SCREENSHOTS") == "" {
		t.Skip("Windows system fonts are not installed")
	}
	samples := []struct{ value, lang string }{
		{"ไทย", "th"},
		{"देवनागरी", "hi"},
		{"ខ្មែរ", "km"},
	}
	const width = 180
	v := newView(func(cx *Cx) Element {
		row := Div().Row().Background(White)
		for _, s := range samples {
			row.Child(Div().Width(width).Padding(10).Child(Text(s.value).Lang(s.lang).FontSize(32).TextColor(Black)))
		}
		return row
	})
	h := NewHeadless(v, HeadlessOptions{Width: float32(width * len(samples)), Height: 90, SystemFonts: true})
	defer h.Close()
	shot := windowsFontScreenshot(t, h, "")
	for i, s := range samples {
		h.do(func() {
			p := h.app.fonts.Layout(s.value, text.Style{Size: 32, Lang: s.lang}, text.LayoutOptions{})
			if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) == 0 {
				t.Errorf("%q: no shaped glyphs", s.value)
				return
			}
			for _, g := range p.Lines[0].Glyphs {
				if g.ID == 0 {
					t.Errorf("%q: .notdef in %+v", s.value, p.Lines[0].Glyphs)
				}
			}
		})
		ink := 0
		for y := 0; y < shot.Rect.Dy(); y++ {
			for x := i * width; x < (i+1)*width; x++ {
				if p := shot.RGBAAt(x, y); p.R < 80 && p.G < 80 && p.B < 80 {
					ink++
				}
			}
		}
		if ink < 30 {
			t.Errorf("%q: %d dark pixels", s.value, ink)
		}
	}
}

// Use a small outline font with known COLR layers so a font update cannot
// remove the foreground-color case. Paint the same glyph on hover.
func TestScreenshotWindowsCOLRForeground(t *testing.T) {
	root := t.TempDir()
	t.Setenv("WINDIR", root)
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := filepath.Join(root, "Fonts")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seguiemj.ttf"), foregroundCOLRFont(t), 0o644); err != nil {
		t.Fatal(err)
	}
	red, blue := RGB(0xff0000), RGB(0x0000ff)
	// Use U+00A9 ('©') so emoji fallback allows the COLRv0 seguiemj.ttf face
	// while non-emoji ASCII letters rightly skip color emoji fonts.
	v := newView(func(cx *Cx) Element {
		return Div().ID("target").Background(White).Padding(10).TextColor(red).
			HoverStyle(func(s *Style) { s.TextColor(blue) }).
			Child(Text("©").FontSize(48))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 90, Height: 85, SystemFonts: true, verifyIncremental: true})
	defer h.Close()
	before := windowsFontScreenshot(t, h, "-before")
	first := slices.Clone(sceneOf(h).Glyphs)
	h.do(func() {
		h.w.state("target").setHovered(true)
		h.w.markPaintState("target")
	})
	assertStateRepaint(t, h, true)
	after := windowsFontScreenshot(t, h, "-after")
	second := sceneOf(h).Glyphs
	if len(first) != 2 || len(second) != 2 {
		t.Fatalf("layers before/after = %d/%d, want two", len(first), len(second))
	}
	for i := range first {
		if first[i].Key != second[i].Key {
			t.Errorf("layer %d changed its glyph key", i)
		}
	}
	if first[0].Color != second[0].Color || first[1].Color != scene.Color(red) || second[1].Color != scene.Color(blue) {
		t.Errorf("colors before/after = %v/%v", first, second)
	}
	for i, img := range []*image.RGBA{before, after} {
		var redPixels, bluePixels int
		for y := 0; y < img.Rect.Dy(); y++ {
			for x := 0; x < img.Rect.Dx(); x++ {
				p := img.RGBAAt(x, y)
				if p.R > 200 && p.G < 80 && p.B < 80 {
					redPixels++
				}
				if p.B > 200 && p.G < 80 && p.R < 80 {
					bluePixels++
				}
			}
		}
		if (i == 0 && (redPixels < 30 || bluePixels != 0)) ||
			(i == 1 && (bluePixels < 30 || redPixels != 0)) {
			t.Errorf("image %d: foreground has %d red pixels and %d blue pixels", i, redPixels, bluePixels)
		}
	}
}

func windowsFontScreenshot(t *testing.T, h *Headless, suffix string) *image.RGBA {
	t.Helper()
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	saveFailedVMScreenshot(t, suffix, img)
	return img
}

func foregroundCOLRFont(t *testing.T) []byte {
	t.Helper()
	face, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	base, _ := face.NominalGlyph('©')
	fixed, _ := face.NominalGlyph('W')
	var colr bytes.Buffer
	if err := binary.Write(&colr, binary.BigEndian, [...]uint16{
		0, 1, 0, 14, 0, 20, 2, // v0 header
		uint16(base), 0, 2, // base record
		uint16(fixed), 0, uint16(base), 0xffff, // layer records
	}); err != nil {
		t.Fatal(err)
	}
	cpal := []byte{0, 0, 0, 1, 0, 1, 0, 1, 0, 0, 0, 14, 0, 0, 0, 200, 255, 255}
	ld, err := ot.NewLoader(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	tables := []ot.Table{{Tag: ot.MustNewTag("COLR"), Content: colr.Bytes()}, {Tag: ot.MustNewTag("CPAL"), Content: cpal}}
	for _, tag := range ld.Tables() {
		raw, err := ld.RawTable(tag)
		if err != nil {
			t.Fatal(err)
		}
		tables = append(tables, ot.Table{Tag: tag, Content: raw})
	}
	slices.SortFunc(tables, func(a, b ot.Table) int { return int(a.Tag) - int(b.Tag) })
	return ot.WriteOpentype(tables, ot.TrueType)
}
