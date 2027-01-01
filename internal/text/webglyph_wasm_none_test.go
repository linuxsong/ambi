//go:build js && ambi_web_no_gofont

package text

import (
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/webglyph"
)

func TestWebGlyphNoGoFontSafe(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()
	if len(fs.faces) != 0 {
		t.Fatalf("expected zero initial faces, got %d", len(fs.faces))
	}

	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			if req.Text == "😀" {
				return makeColorResult(2, 2, [4]byte{5, 6, 7, 255}, 0, 2, 4, len(req.ClusterStarts))
			}
			return makeMonoResult(2, 3, 0xaa, 1, 3, 5, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)

	mEntry, mRes := fs.ResolveWebGlyph(makeWebRequest("中", 16))
	if mRes.Status != webglyph.StatusReady || mEntry.Face == 0 || mEntry.Glyph != 1 || mEntry.Color {
		t.Fatalf("mono resolve = (%+v, %+v)", mEntry, mRes)
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: mEntry.Face, Glyph: mEntry.Glyph, Size: 16}); !ok {
		t.Fatal("mono RasterizeGlyph failed with zero bundled Go fonts")
	}
	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: mEntry.Face, Glyph: mEntry.Glyph, Size: 16}); !ok {
		t.Fatal("mono GlyphInkBounds failed with zero bundled Go fonts")
	}

	cEntry, cRes := fs.ResolveWebGlyph(webglyph.Request{
		Style:         webglyph.Style{SizePx: 16},
		Text:          "😀",
		ClusterStarts: []uint32{0},
		ColorMode:     webglyph.ColorModeColor,
	})
	if cRes.Status != webglyph.StatusReady || cEntry.Face == 0 || cEntry.Face == mEntry.Face || !cEntry.Color {
		t.Fatalf("color resolve = (%+v, %+v)", cEntry, cRes)
	}
	if _, ok := fs.ColorGlyph(cEntry.Face, cEntry.Glyph, 16); !ok {
		t.Fatal("ColorGlyph failed with zero bundled Go fonts")
	}
	if fs.sfntFaceCount != 0 {
		t.Fatalf("sfntFaceCount = %d after web epochs, want 0", fs.sfntFaceCount)
	}
	calls := prov.calls.Load()
	if p := fs.Layout("hello", Style{Size: 16}, LayoutOptions{}); p == nil || len(p.Lines) != 0 {
		t.Fatalf("Layout without SFNT fonts = %+v, want empty Paragraph", p)
	}
	if n := prov.calls.Load() - calls; n != 0 {
		t.Fatalf("Layout of Latin text made %d provider calls, want 0", n)
	}
}

func TestWebGlyphNoGoFontLayout(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()
	fs.SetWebGlyphProvider(&webRecorder{})

	st := Style{Size: 16}
	if m := fs.Metrics(st); m.Ascent != 14 || m.Descent != 4 || m.LineHeight <= 0 {
		t.Fatalf("Metrics = %+v", m)
	}
	s := "你好，世界！\n😀👍🏽"
	p := fs.Layout(s, st, LayoutOptions{})
	if len(p.Lines) != 2 || len(p.Lines[0].Glyphs) != 6 || len(p.Lines[1].Glyphs) != 2 || p.Lines[0].Width != 6*16 {
		t.Fatalf("Layout = %+v", p)
	}
	b := fs.NewBlocks(s, nil, st, LayoutOptions{MaxWidth: 50})
	if b.Text() != s || b.Paragraphs() != 2 || b.LineCount() < 3 || b.Height() <= 0 {
		t.Fatalf("Blocks: text %q, %d paragraphs, %d lines, height %v", b.Text(), b.Paragraphs(), b.LineCount(), b.Height())
	}
	// Text without a font or glyphs for it keeps its lines.
	b = fs.NewBlocks("hello\vworld\nabc", nil, st, LayoutOptions{})
	if b.LineCount() != 3 || b.Height() != 3*16 || b.ParagraphAtY(40) != 1 {
		t.Fatalf("kept Blocks: %d lines, height %v, paragraph %d at 40", b.LineCount(), b.Height(), b.ParagraphAtY(40))
	}
	if fs.sfntFaceCount != 0 {
		t.Fatalf("sfntFaceCount = %d, want 0", fs.sfntFaceCount)
	}
}
