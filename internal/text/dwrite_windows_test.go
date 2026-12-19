//go:build windows

package text

import (
	"bytes"
	"image"
	"math"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

type dwShapeSample struct {
	label string
	text  string
	lang  string
	dir   harfbuzz.Direction
}

var dwAliasedLevels = map[uint8]bool{
	0: true, 16: true, 32: true, 48: true, 64: true, 80: true,
	96: true, 112: true, 128: true, 143: true, 159: true, 175: true,
	191: true, 207: true, 223: true, 239: true, 255: true,
}

func requireSystemFontPath(t *testing.T, find finder, name string) string {
	t.Helper()
	path, ok := find(name)
	if !ok {
		t.Fatalf("required system font %q not found", name)
	}
	return path
}

func shapeDWFont(ft *font.Font, variable bool, wght, opsz float32, sc dwShapeSample) ([]harfbuzz.GlyphInfo, []harfbuzz.GlyphPosition) {
	face := font.NewFace(ft)
	if variable {
		var vars []font.Variation
		if wght > 0 {
			vars = append(vars, font.Variation{Tag: tagWght, Value: wght})
		}
		if opsz > 0 {
			vars = append(vars, font.Variation{Tag: tagOpsz, Value: opsz})
		}
		if len(vars) > 0 {
			face.SetVariations(vars)
		}
	}
	hbFont := harfbuzz.NewFont(face)
	upem := int32(ft.Upem())
	if upem <= 0 {
		upem = 1000
	}
	hbFont.XScale = upem << 6
	hbFont.YScale = hbFont.XScale
	buf := harfbuzz.NewBuffer()
	buf.AddRunes([]rune(sc.text), 0, -1)
	buf.Props.Direction = sc.dir
	if sc.lang != "" {
		buf.Props.Language = language.NewLanguage(sc.lang)
	}
	buf.GuessSegmentProperties()
	buf.Shape(hbFont, nil)
	return buf.Info, buf.Pos
}

func maskCentroidXAndCoverage(m *image.Alpha, ox int) (cx, total float64) {
	b := m.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a := float64(m.AlphaAt(x, y).A)
			cx += a * (float64(x+ox) + 0.5)
			total += a
		}
	}
	if total == 0 {
		return 0, 0
	}
	return cx / total, total
}

func maskRowCentroidX(m *image.Alpha, y0, y1 int) (float64, float64) {
	b := m.Bounds()
	y0 = max(y0, b.Min.Y)
	y1 = min(y1, b.Max.Y)
	var cx, total float64
	for y := y0; y < y1; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a := float64(m.AlphaAt(x, y).A)
			cx += a * (float64(x) + 0.5)
			total += a
		}
	}
	if total == 0 {
		return 0, 0
	}
	return cx / total, total
}

func TestDWriteShapeMatchesFullFont(t *testing.T) {
	find := dirFinder(windowsFontDirs())
	targets := []struct {
		file     string
		index    int
		variable bool
		wght     float32
		opsz     float32
		samples  []dwShapeSample
	}{
		{
			file: "segoeui.ttf",
			samples: []dwShapeSample{
				{label: "latin", text: "Hello, office fi fl AV To!", lang: "en-US", dir: harfbuzz.LeftToRight},
				{label: "combining", text: "e\u0301 a\u0308 n\u0303", lang: "en-US", dir: harfbuzz.LeftToRight},
				{label: "arabic_rtl", text: "مرحبا بالعالم", lang: "ar", dir: harfbuzz.RightToLeft},
			},
		},
		{
			file:     "SegUIVar.ttf",
			variable: true,
			wght:     400,
			opsz:     17,
			samples: []dwShapeSample{
				{label: "var_default_latin", text: "Hello AV To fi fl", lang: "en-US", dir: harfbuzz.LeftToRight},
				{label: "var_default_arabic", text: "مرحبا", lang: "ar", dir: harfbuzz.RightToLeft},
			},
		},
		{
			file:     "SegUIVar.ttf",
			variable: true,
			wght:     700,
			opsz:     12,
			samples: []dwShapeSample{
				{label: "var_bold_small", text: "Bold Optical 12px WAV", lang: "en-US", dir: harfbuzz.LeftToRight},
			},
		},
		{
			file:     "SegUIVar.ttf",
			variable: true,
			wght:     300,
			opsz:     28,
			samples: []dwShapeSample{
				{label: "var_light_display", text: "Light Display 28px To", lang: "en-US", dir: harfbuzz.LeftToRight},
			},
		},
		{
			file: "consola.ttf",
			samples: []dwShapeSample{
				{label: "mono", text: "func main() { return 0xFF }", lang: "en-US", dir: harfbuzz.LeftToRight},
			},
		},
		{
			file:  "msyh.ttc",
			index: 1,
			samples: []dwShapeSample{
				{label: "cjk_sc", text: "微软雅黑界面排版测试 123", lang: "zh-CN", dir: harfbuzz.LeftToRight},
				{label: "cjk_ja", text: "日本語ひらがなカタカナ漢字", lang: "ja", dir: harfbuzz.LeftToRight},
			},
		},
		{
			file: "malgun.ttf",
			samples: []dwShapeSample{
				{label: "korean", text: "안녕하세요 한글 테스트", lang: "ko", dir: harfbuzz.LeftToRight},
			},
		},
	}

	for _, tgt := range targets {
		path := requireSystemFontPath(t, find, tgt.file)
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		ftFull, _, err := parseSFNTFile(f, path, tgt.index, false)
		f.Close()
		if err != nil {
			t.Fatalf("parseSFNTFile(%s[%d]): %v", tgt.file, tgt.index, err)
		}
		dw, err := newDWFace(path, tgt.index, tgt.variable, tgt.wght, tgt.opsz)
		if err != nil {
			t.Fatalf("newDWFace(%s[%d], var=%v, wght=%g, opsz=%g): %v", tgt.file, tgt.index, tgt.variable, tgt.wght, tgt.opsz, err)
		}
		ftDW, err := dw.shapingFont()
		if err != nil {
			dw.close()
			t.Fatalf("shapingFont(%s[%d]): %v", tgt.file, tgt.index, err)
		}
		if tgt.variable {
			var ff5 uintptr
			hr := int32(comCall(dw.face, dwSlotQueryInterface, uintptr(unsafe.Pointer(&iidIDWriteFontFace5)), uintptr(unsafe.Pointer(&ff5))))
			if hr < 0 || ff5 == 0 {
				dw.close()
				t.Fatalf("%s: expected IDWriteFontFace5 support, hr=0x%08x", tgt.file, uint32(hr))
			}
			hasVar := uint32(comCall(ff5, dwSlotFontFace5HasVariations))
			comRelease(ff5)
			if hasVar == 0 {
				dw.close()
				t.Fatalf("%s: IDWriteFontFace5::HasVariations returned false", tgt.file)
			}
		}

		fullFace := font.NewFace(ftFull)
		if tgt.variable {
			fullFace.SetVariations([]font.Variation{
				{Tag: tagWght, Value: tgt.wght},
				{Tag: tagOpsz, Value: tgt.opsz},
			})
		}
		for _, sc := range tgt.samples {
			infoA, posA := shapeDWFont(ftFull, tgt.variable, tgt.wght, tgt.opsz, sc)
			infoB, posB := shapeDWFont(ftDW, tgt.variable, tgt.wght, tgt.opsz, sc)
			if len(infoA) != len(infoB) {
				dw.close()
				t.Fatalf("%s/%s: glyph count full=%d dw=%d", tgt.file, sc.label, len(infoA), len(infoB))
			}
			for i := range infoA {
				if infoA[i].Glyph != infoB[i].Glyph ||
					infoA[i].Cluster != infoB[i].Cluster ||
					posA[i].XAdvance != posB[i].XAdvance ||
					posA[i].YAdvance != posB[i].YAdvance ||
					posA[i].XOffset != posB[i].XOffset ||
					posA[i].YOffset != posB[i].YOffset {
					dw.close()
					t.Fatalf("%s/%s[%d]: full=(gid=%d cl=%d adv=%d,%d off=%d,%d) dw=(gid=%d cl=%d adv=%d,%d off=%d,%d)",
						tgt.file, sc.label, i,
						infoA[i].Glyph, infoA[i].Cluster, posA[i].XAdvance, posA[i].YAdvance, posA[i].XOffset, posA[i].YOffset,
						infoB[i].Glyph, infoB[i].Cluster, posB[i].XAdvance, posB[i].YAdvance, posB[i].XOffset, posB[i].YOffset)
				}
				// Verify unhinted design extents match go-text (non-variable faces;
				// variable design extents are verified against the instantiated dw face).
				if !tgt.variable {
					extFull, okFull := fullFace.GlyphExtents(infoA[i].Glyph)
					extDW, okDW := dw.extents(infoA[i].Glyph)
					hasInkFull := okFull && extFull.Width != 0 && extFull.Height != 0
					if hasInkFull != okDW {
						dw.close()
						t.Fatalf("%s/%s gid=%d: extents ok full=%v(hasInk=%v ext=%+v) dw=%v", tgt.file, sc.label, infoA[i].Glyph, okFull, hasInkFull, extFull, okDW)
					}
					if hasInkFull && (math.Abs(float64(extFull.XBearing-extDW.XBearing)) > 0.01 ||
						math.Abs(float64(extFull.YBearing-extDW.YBearing)) > 0.01 ||
						math.Abs(float64(extFull.Width-extDW.Width)) > 0.01 ||
						math.Abs(float64(extFull.Height-extDW.Height)) > 0.01) {
						dw.close()
						t.Fatalf("%s/%s gid=%d: extents full=%+v dw=%+v", tgt.file, sc.label, infoA[i].Glyph, extFull, extDW)
					}
				}
			}
		}
		dw.close()
	}

	// Verify COLR/CPAL table detection via little-endian TryGetFontTable tags.
	emojiPath := requireSystemFontPath(t, find, "seguiemj.ttf")
	dwEmoji, err := newDWFace(emojiPath, 0, false, 0, 0)
	if err != nil {
		t.Fatalf("newDWFace(seguiemj.ttf): %v", err)
	}
	defer dwEmoji.close()
	if !dwEmoji.hasTable(tagCOLR) || !dwEmoji.hasTable(tagCPAL) {
		t.Fatalf("seguiemj.ttf: hasTable(COLR)=%v hasTable(CPAL)=%v", dwEmoji.hasTable(tagCOLR), dwEmoji.hasTable(tagCPAL))
	}
	if len(dwEmoji.table(tagCOLR)) == 0 {
		t.Fatal("seguiemj.ttf: empty COLR table copy")
	}
}

func TestDWriteRasterizeSubpixelAndBounds(t *testing.T) {
	find := dirFinder(windowsFontDirs())
	segoePath := requireSystemFontPath(t, find, "segoeui.ttf")
	dw, err := newDWFace(segoePath, 0, false, 0, 0)
	if err != nil {
		t.Fatalf("newDWFace(segoeui.ttf): %v", err)
	}
	defer dw.close()
	ft, err := dw.shapingFont()
	if err != nil {
		t.Fatalf("shapingFont: %v", err)
	}

	// 1. Subpixel centroid stepping and exact 17-level ALIASED_1x1 coverage.
	var scratch []byte
	for _, tc := range []struct {
		r    rune
		size float32
	}{
		{'H', 20},
		{'e', 24},
		{'O', 32},
		{'W', 20},
	} {
		gid, ok := ft.NominalGlyph(tc.r)
		if !ok {
			t.Fatalf("missing glyph %q", tc.r)
		}
		var prevCX float64
		var cx0 float64
		for sub := range scene.SubpixelPhases {
			shift := float32(sub) / scene.SubpixelPhases
			mask, ox, _, ok := rasterizeDW(dw.releaseRefs(), gid, tc.size, shift, false, false, 0, &scratch)
			if !ok || mask == nil {
				t.Fatalf("%q size=%g sub=%d: rasterizeDW failed", tc.r, tc.size, sub)
			}
			for _, a := range mask.Pix {
				if !dwAliasedLevels[a] {
					t.Fatalf("%q size=%g sub=%d: unexpected alpha level %d outside 17-level ALIASED_1x1 ramp", tc.r, tc.size, sub, a)
				}
			}
			cx, total := maskCentroidXAndCoverage(mask, ox)
			if total <= 0 {
				t.Fatalf("%q size=%g sub=%d: empty mask coverage", tc.r, tc.size, sub)
			}
			if sub == 0 {
				cx0 = cx
			} else if cx <= prevCX {
				t.Fatalf("%q size=%g: centroid did not advance at sub=%d (prev=%.4f cur=%.4f)", tc.r, tc.size, sub, prevCX, cx)
			}
			prevCX = cx
		}
		span := prevCX - cx0
		if span < 0.55 || span > 0.95 {
			t.Fatalf("%q size=%g: subpixel centroid span %.4f outside [0.55, 0.95]", tc.r, tc.size, span)
		}
	}

	// 2. Synthetic oblique slants the top of the glyph to the right.
	gidH, ok := ft.NominalGlyph('H')
	if !ok {
		t.Fatal("missing glyph H")
	}
	obMask, _, _, ok := rasterizeDW(dw.releaseRefs(), gidH, 48, 0, true, false, 0, &scratch)
	if !ok || obMask == nil {
		t.Fatal("oblique rasterizeDW failed")
	}
	h := obMask.Bounds().Dy()
	topCX, topCov := maskRowCentroidX(obMask, 0, h/3)
	botCX, botCov := maskRowCentroidX(obMask, 2*h/3, h)
	if topCov == 0 || botCov == 0 || topCX-botCX <= 2 {
		t.Fatalf("oblique H did not slant right: topCX=%.2f botCX=%.2f", topCX, botCX)
	}

	// 3. Synthetic bold disk dilation covers inline kernel cap (96px, pad=2 -> 25 taps)
	// and heap slow path (100px/144px, pad=3 -> 49 taps) while strictly growing coverage.
	for _, tc := range []struct {
		size float32
		pad  int
	}{
		{size: 24, pad: 1},
		{size: 96, pad: 2},
		{size: 100, pad: 3},
		{size: 144, pad: 3},
	} {
		normM, normOX, normOY, ok := rasterizeDW(dw.releaseRefs(), gidH, tc.size, 0, false, false, 0, &scratch)
		if !ok {
			t.Fatalf("size %g normal rasterizeDW failed", tc.size)
		}
		boldM, boldOX, boldOY, ok := rasterizeDW(dw.releaseRefs(), gidH, tc.size, 0, false, true, 0, &scratch)
		if !ok {
			t.Fatalf("size %g bold rasterizeDW failed", tc.size)
		}
		if boldM.Bounds().Dx() != normM.Bounds().Dx()+2*tc.pad ||
			boldM.Bounds().Dy() != normM.Bounds().Dy()+2*tc.pad ||
			boldOX != normOX-tc.pad || boldOY != normOY-tc.pad {
			t.Fatalf("size %g bold bounds=(%dx%d @ %d,%d), want (%dx%d @ %d,%d)",
				tc.size, boldM.Bounds().Dx(), boldM.Bounds().Dy(), boldOX, boldOY,
				normM.Bounds().Dx()+2*tc.pad, normM.Bounds().Dy()+2*tc.pad, normOX-tc.pad, normOY-tc.pad)
		}
		_, normCov := maskCentroidXAndCoverage(normM, normOX)
		_, boldCov := maskCentroidXAndCoverage(boldM, boldOX)
		if boldCov <= normCov*1.05 {
			t.Fatalf("size %g synthetic bold coverage %.1f did not grow over normal %.1f", tc.size, boldCov, normCov)
		}
	}

	// 4. Hinted masks stay inside unhinted Line.Ink bounds + 2px DirectWrite padding
	// across sizes, weights, italics, synthetic bold, and subpixel phases.
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	if !fs.directWrite {
		t.Fatal("expected DirectWrite engine enabled on Windows")
	}
	rast := fs.NewGlyphRasterizer()
	defer rast.Close()

	// Verify synthetic bold preserves shaping advance strictly.
	for _, s := range []string{"Hello WAV fjord 1/7", "中文排版测试"} {
		reg := fs.Layout(s, Style{Size: 16, Weight: WeightRegular}, LayoutOptions{}).Lines[0]
		synth := fs.Layout(s, Style{Size: 16, Weight: WeightRegular, BoldText: true, Family: FormatFamilies("Microsoft YaHei UI")}, LayoutOptions{}).Lines[0]
		if len(reg.Glyphs) == len(synth.Glyphs) && s == "中文排版测试" && reg.Width != synth.Width {
			t.Logf("note: YaHei bold face matched real bold width reg=%v bold=%v", reg.Width, synth.Width)
		}
	}
	fs.mu.Lock()
	var baseRec *faceRec
	for _, r := range fs.faces {
		if r != nil && r.dw != nil && !r.italic && !r.oblique && !r.syntheticBold {
			baseRec = r
			break
		}
	}
	var twinRec *faceRec
	if baseRec != nil {
		twinRec = fs.boldTwin(baseRec)
		fs.load(twinRec)
	}
	fs.mu.Unlock()
	if baseRec == nil || twinRec == nil || twinRec.dw == nil {
		t.Fatal("failed to create DirectWrite synthetic bold twin")
	}
	if baseRec.face.HorizontalAdvance(gidH) != twinRec.face.HorizontalAdvance(gidH) {
		t.Fatalf("synthetic bold altered advance: base=%v twin=%v",
			baseRec.face.HorizontalAdvance(gidH), twinRec.face.HorizontalAdvance(gidH))
	}

	styles := []Style{
		{Size: 12},
		{Size: 13},
		{Size: 14},
		{Size: 16, Italic: true},
		{Size: 20, Weight: WeightBold},
		{Size: 28, Weight: WeightBold, Italic: true},
	}
	for _, st := range styles {
		for _, text := range []string{"Hello WAV fjord 1/7", "中文排版测试 123"} {
			line := fs.Layout(text, st, LayoutOptions{}).Lines[0]
			for _, g := range line.Glyphs {
				if fs.ColorFormat(g.Face) != NoColor {
					continue
				}
				for sub := range uint8(scene.SubpixelPhases) {
					key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size, SubX: sub}
					mask, ox, oy, ok := rast.RasterizeGlyph(key)
					if !ok || mask == nil {
						continue
					}
					shift := float32(sub) / scene.SubpixelPhases
					const hintMargin = 2.0
					for _, x := range []float32{g.X, float32(math.Round(float64(g.X)))} {
						left := x - shift + float32(ox)
						right := x - shift + float32(ox+mask.Bounds().Dx())
						if left < line.InkLeft-hintMargin || right > line.InkRight+hintMargin {
							t.Errorf("size=%g %q face=%d gid=%d sub=%d: mask [%.2f, %.2f] outside ink [%.2f, %.2f] +/- %.0fpx",
								st.Size, text, g.Face, g.ID, sub, left, right, line.InkLeft, line.InkRight, hintMargin)
						}
					}
					fs.mu.Lock()
					rec := fs.faces[g.Face-1]
					var ub box
					var hasUB bool
					if rec != nil {
						ub, hasUB = glyphBox(rec, font.GID(g.ID), float64(g.Size), float64(shift))
					}
					fs.mu.Unlock()
					if hasUB && (oy < ub.y0-int(hintMargin) || oy+mask.Bounds().Dy() > ub.y1+int(hintMargin)) {
						t.Errorf("size=%g %q face=%d gid=%d sub=%d: mask y=[%d, %d] outside unhinted y=[%d, %d] +/- %.0fpx",
							st.Size, text, g.Face, g.ID, sub, oy, oy+mask.Bounds().Dy(), ub.y0, ub.y1, hintMargin)
					}
				}
			}
		}
	}
}

func countIsolatedDarkInterior(m *image.Alpha) (interior255, darkIsolated int) {
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	// Flood-fill all non-solid (< 255) pixels reachable from any 0-alpha
	// background pixel. Legitimate antialiasing (including acute counter tips)
	// stays connected to background, whereas enclosed overlap darkening does not.
	visited := make([]bool, w*h)
	queue := make([]int, 0, w*h/4)
	for y := range h {
		for x := range w {
			a := m.AlphaAt(b.Min.X+x, b.Min.Y+y).A
			if a == 255 {
				interior255++
			} else if a == 0 || x == 0 || x == w-1 || y == 0 || y == h-1 {
				// Pixels on the mask border touch the implicit 0-alpha outside.
				idx := y*w + x
				visited[idx] = true
				queue = append(queue, idx)
			}
		}
	}
	dirs := [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}}
	for len(queue) > 0 {
		idx := queue[0]
		queue = queue[1:]
		x, y := idx%w, idx/w
		for _, d := range dirs {
			nx, ny := x+d[0], y+d[1]
			if nx < 0 || ny < 0 || nx >= w || ny >= h {
				continue
			}
			nidx := ny*w + nx
			if visited[nidx] {
				continue
			}
			if m.AlphaAt(b.Min.X+nx, b.Min.Y+ny).A < 255 {
				visited[nidx] = true
				queue = append(queue, nidx)
			}
		}
	}
	for y := range h {
		for x := range w {
			a := m.AlphaAt(b.Min.X+x, b.Min.Y+y).A
			if a > 0 && a < 255 && !visited[y*w+x] {
				darkIsolated++
			}
		}
	}
	return interior255, darkIsolated
}

func TestDWriteVariableOverlapNoDarkening(t *testing.T) {
	find := dirFinder(windowsFontDirs())
	varPath := requireSystemFontPath(t, find, "SegUIVar.ttf")
	for _, wght := range []float32{400, 700} {
		dw, err := newDWFace(varPath, 0, true, wght, 17)
		if err != nil {
			t.Fatalf("newDWFace(SegUIVar wght=%g): %v", wght, err)
		}
		ft, err := dw.shapingFont()
		if err != nil {
			dw.close()
			t.Fatalf("shapingFont(SegUIVar wght=%g): %v", wght, err)
		}
		for _, size := range []float32{48, 72} {
			for _, r := range []rune{'A', 'B', 'R', 'a', 'e', 'g', '4', '8'} {
				gid, ok := ft.NominalGlyph(r)
				if !ok {
					dw.close()
					t.Fatalf("missing glyph %q in SegUIVar.ttf", r)
				}
				mask, _, _, ok := rasterizeDW(dw.releaseRefs(), gid, size, 0, false, false, 0, nil)
				if !ok || mask == nil {
					dw.close()
					t.Fatalf("SegUIVar wght=%g size=%g %q failed to rasterize", wght, size, r)
				}
				solid, darkIsolated := countIsolatedDarkInterior(mask)
				if solid == 0 {
					dw.close()
					t.Fatalf("SegUIVar wght=%g size=%g %q: no solid 255 pixels", wght, size, r)
				}
				if darkIsolated != 0 {
					dw.close()
					t.Fatalf("SegUIVar wght=%g size=%g %q: found %d isolated darkened interior pixels", wght, size, r, darkIsolated)
				}
			}
		}
		dw.close()
	}
}

func TestDWriteCOLRv0EmojiRegression(t *testing.T) {
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	rast := fs.NewGlyphRasterizer()
	defer rast.Close()

	p := fs.Layout("😀", Style{Size: 32}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 {
		t.Fatalf("unexpected emoji layout: %+v", p)
	}
	g := p.Lines[0].Glyphs[0]
	if fs.ColorFormat(g.Face) != ColorLayers {
		t.Fatalf("expected ColorLayers emoji face, got %v", fs.ColorFormat(g.Face))
	}
	fs.mu.Lock()
	rec := fs.faces[g.Face-1]
	hasDW := rec != nil && rec.dw != nil
	fs.mu.Unlock()
	if hasDW {
		t.Fatal("COLRv0 emoji face must skip DirectWrite shaping-only loading")
	}
	layers := fs.GlyphLayers(g.Face, g.ID)
	if len(layers) == 0 {
		t.Fatal("no COLRv0 layers returned")
	}
	for _, layer := range layers {
		key := scene.GlyphKey{Face: g.Face, Glyph: uint32(layer.Glyph), Size: 32}
		wantM, wantOX, wantOY, wantOK := fs.RasterizeGlyph(key)
		gotM, gotOX, gotOY, gotOK := rast.RasterizeGlyph(key)
		assertRasterMatch(t, "dwrite-colrv0", key, gotM, wantM, gotOX, gotOY, wantOX, wantOY, gotOK, wantOK)
	}
}

func TestDWriteEngineEnvFallback(t *testing.T) {
	// 1. AMBI_TEXT_ENGINE=gotext disables DirectWrite.
	t.Setenv(dwTextEngineEnv, "gotext")
	fsGo, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fsGo.Close()
	if fsGo.directWrite {
		t.Fatal("AMBI_TEXT_ENGINE=gotext did not disable DirectWrite")
	}
	p := fsGo.Layout("Hello 中文", Style{Size: 16}, LayoutOptions{})
	rasterized := 0
	for _, g := range p.Lines[0].Glyphs {
		fsGo.mu.Lock()
		rec := fsGo.faces[g.Face-1]
		hasDW := rec != nil && rec.dw != nil
		fsGo.mu.Unlock()
		if hasDW {
			t.Fatalf("gotext fallback unexpectedly created dwFace for face %d", g.Face)
		}
		key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}
		if mask, _, _, ok := fsGo.RasterizeGlyph(key); ok && mask != nil {
			rasterized++
		}
	}
	if rasterized == 0 {
		t.Fatal("gotext fallback rasterized 0 glyphs")
	}

	// 2. Default Windows system fonts enable DirectWrite, while bundled and
	// in-memory RegisterFont faces stay on the pure-Go path.
	t.Setenv(dwTextEngineEnv, "")
	fsDW, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fsDW.Close()
	if !fsDW.directWrite {
		t.Fatal("expected DirectWrite enabled with default env")
	}
	names, err := fsDW.RegisterFont(goregular.TTF)
	if err != nil {
		t.Fatal(err)
	}
	memLine := fsDW.Layout("Memory", Style{Size: 16, Family: FormatFamilies(names...)}, LayoutOptions{}).Lines[0]
	fsDW.mu.Lock()
	memRec := fsDW.faces[memLine.Glyphs[0].Face-1]
	memHasDW := memRec != nil && memRec.dw != nil
	fsDW.mu.Unlock()
	if memHasDW {
		t.Fatal("in-memory RegisterFont face unexpectedly used DirectWrite")
	}
	sysLine := fsDW.Layout("Hello 中文", Style{Size: 16}, LayoutOptions{}).Lines[0]
	dwCount := 0
	for _, g := range sysLine.Glyphs {
		fsDW.mu.Lock()
		rec := fsDW.faces[g.Face-1]
		if rec != nil && rec.dw != nil {
			dwCount++
		}
		fsDW.mu.Unlock()
	}
	if dwCount == 0 {
		t.Fatal("expected at least one system font glyph to use DirectWrite")
	}

	// 3. Headless default (System: false) keeps DirectWrite disabled.
	fsHeadless, err := NewFontSystem(Options{System: false})
	if err != nil {
		t.Fatal(err)
	}
	defer fsHeadless.Close()
	if fsHeadless.directWrite {
		t.Fatal("System: false must not enable DirectWrite")
	}
}

func TestDWriteLifecycleAndConcurrentClose(t *testing.T) {
	t.Run("CloseFontSystemFirst", func(t *testing.T) {
		fs, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		g := fs.Layout("H", Style{Size: 20}, LayoutOptions{}).Lines[0].Glyphs[0]
		fs.mu.Lock()
		ref := fs.faces[g.Face-1].dw.releaseRefs()
		fs.mu.Unlock()
		if ref == nil || ref.released() {
			t.Fatal("expected active DirectWrite ref")
		}
		rast := fs.NewGlyphRasterizer()
		key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 20}
		if mask, _, _, ok := rast.RasterizeGlyph(key); !ok || mask == nil {
			t.Fatal("initial rasterize failed")
		}
		fs.Close()
		fs.Close()
		if ref.released() {
			t.Fatal("FontSystem.Close prematurely released ref retained by GlyphRasterizer")
		}
		if mask, _, _, ok := rast.RasterizeGlyph(key); !ok || mask == nil {
			t.Fatal("retained GlyphRasterizer failed after FontSystem.Close")
		}
		rast.Close()
		rast.Close()
		if !ref.released() {
			t.Fatal("GlyphRasterizer.Close did not release final DirectWrite ref")
		}
		if _, _, _, ok := rast.RasterizeGlyph(key); ok {
			t.Fatal("closed GlyphRasterizer returned ok=true")
		}
	})

	t.Run("CloseRasterizerFirst", func(t *testing.T) {
		fs, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		g := fs.Layout("H", Style{Size: 20}, LayoutOptions{}).Lines[0].Glyphs[0]
		fs.mu.Lock()
		ref := fs.faces[g.Face-1].dw.releaseRefs()
		fs.mu.Unlock()
		rast := fs.NewGlyphRasterizer()
		key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 20}
		if _, _, _, ok := rast.RasterizeGlyph(key); !ok {
			t.Fatal("initial rasterize failed")
		}
		rast.Close()
		if ref.released() {
			t.Fatal("GlyphRasterizer.Close prematurely released ref owned by FontSystem")
		}
		fs.Close()
		if !ref.released() {
			t.Fatal("FontSystem.Close did not release final DirectWrite ref")
		}
	})

	t.Run("GCFallbackReclaims", func(t *testing.T) {
		fs, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		g := fs.Layout("H", Style{Size: 20}, LayoutOptions{}).Lines[0].Glyphs[0]
		fs.mu.Lock()
		ref := fs.faces[g.Face-1].dw.releaseRefs()
		fs.mu.Unlock()
		func() {
			rast := fs.NewGlyphRasterizer()
			key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 20}
			if _, _, _, ok := rast.RasterizeGlyph(key); !ok {
				t.Fatal("initial rasterize failed")
			}
			// Intentionally omit rast.Close() to exercise runtime.AddCleanup.
		}()
		fs.Close()
		deadline := time.Now().Add(3 * time.Second)
		for !ref.released() && time.Now().Before(deadline) {
			runtime.GC()
			runtime.Gosched()
			time.Sleep(10 * time.Millisecond)
		}
		if !ref.released() {
			t.Fatal("GC cleanup fallback did not release unclosed GlyphRasterizer DirectWrite ref")
		}
	})

	t.Run("ConcurrentRasterAndLayout", func(t *testing.T) {
		fs, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		_, baselines, _, _ := collectRasterTestCorpus(t, fs)
		rast := fs.NewGlyphRasterizer()
		defer rast.Close()

		var wg sync.WaitGroup
		stop := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				_ = fs.Layout("Optical Resize 中文 한국어 12345", Style{Size: float32(12 + i%20), Weight: 600}, LayoutOptions{})
				if i%10 == 0 {
					fs.NextFrame()
				}
			}
		}()

		for iter := range 30 {
			for _, base := range baselines {
				m, ox, oy, ok := rast.RasterizeGlyph(base.key)
				if ok != base.ok || ox != base.ox || oy != base.oy ||
					(m == nil) != (base.mask == nil) ||
					(m != nil && (m.Bounds() != base.mask.Bounds() || !bytes.Equal(m.Pix, base.mask.Pix))) {
					close(stop)
					wg.Wait()
					t.Fatalf("iter %d key %+v mismatch under concurrent shaping", iter, base.key)
				}
			}
		}
		close(stop)
		wg.Wait()
	})
}

func TestDWriteMemoryComparison(t *testing.T) {
	const sample = "Hello, ambi! 中文排版测试 日本語 한국어 0123456789"
	measure := func(engine string) (liveBytes, totalBytes int64, mallocs uint64, elapsed time.Duration) {
		t.Setenv(dwTextEngineEnv, engine)
		runtime.GC()
		var base, after, live runtime.MemStats
		runtime.ReadMemStats(&base)
		start := time.Now()
		fs, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		p := fs.Layout(sample, Style{Size: 16}, LayoutOptions{})
		rast := fs.NewGlyphRasterizer()
		for _, g := range p.Lines[0].Glyphs {
			key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}
			rast.RasterizeGlyph(key)
		}
		elapsed = time.Since(start)
		runtime.ReadMemStats(&after)
		runtime.GC()
		runtime.ReadMemStats(&live)
		runtime.KeepAlive(p)
		runtime.KeepAlive(rast)
		runtime.KeepAlive(fs)
		rast.Close()
		fs.Close()
		runtime.GC()
		return int64(live.HeapAlloc) - int64(base.HeapAlloc),
			int64(after.TotalAlloc - base.TotalAlloc),
			after.Mallocs - base.Mallocs,
			elapsed
	}

	goLive, goTotal, goMallocs, goElapsed := measure("gotext")
	dwLive, dwTotal, dwMallocs, dwElapsed := measure("")
	redPct := 0.0
	if goLive > 0 {
		redPct = (1 - float64(dwLive)/float64(goLive)) * 100
	}
	t.Logf("memory gotext: live=%d B total=%d B mallocs=%d elapsed=%s", goLive, goTotal, goMallocs, goElapsed)
	t.Logf("memory dwrite: live=%d B total=%d B mallocs=%d elapsed=%s (live reduction=%.1f%%)", dwLive, dwTotal, dwMallocs, dwElapsed, redPct)
	if dwLive >= goLive/2 {
		t.Fatalf("expected DirectWrite live heap < 50%% of gotext: dwrite=%d gotext=%d (reduction=%.1f%%)", dwLive, goLive, redPct)
	}
}

func TestDWriteToneBuckets(t *testing.T) {
	t.Setenv(dwTextEngineEnv, "gotext")
	fsGo, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fsGo.Close()
	rastGo := fsGo.NewGlyphRasterizer()
	defer rastGo.Close()
	if fsGo.GlyphToneBuckets() || rastGo.GlyphToneBuckets() {
		t.Fatal("AMBI_TEXT_ENGINE=gotext must report GlyphToneBuckets() == false")
	}

	fsHeadless, err := NewFontSystem(Options{System: false})
	if err != nil {
		t.Fatal(err)
	}
	defer fsHeadless.Close()
	if fsHeadless.GlyphToneBuckets() || fsHeadless.NewGlyphRasterizer().GlyphToneBuckets() {
		t.Fatal("Options{System: false} must report GlyphToneBuckets() == false")
	}

	t.Setenv(dwTextEngineEnv, "")
	fsDW, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fsDW.Close()
	rastDW := fsDW.NewGlyphRasterizer()
	defer rastDW.Close()
	if !fsDW.GlyphToneBuckets() || !rastDW.GlyphToneBuckets() {
		t.Fatal("active DirectWrite engine must report GlyphToneBuckets() == true")
	}

	g := fsDW.Layout("O", Style{Size: 32}, LayoutOptions{}).Lines[0].Glyphs[0]
	m0, ox0, oy0, ok0 := rastDW.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size, Tone: 0})
	m3, ox3, oy3, ok3 := rastDW.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size, Tone: 3})
	if !ok0 || !ok3 || m0 == nil || m3 == nil {
		t.Fatal("failed to rasterize tone 0 / tone 3 glyph")
	}
	if ox0 != ox3 || oy0 != oy3 || m0.Bounds() != m3.Bounds() {
		t.Fatalf("tone 0 and tone 3 geometry diverged: (%d,%d,%v) vs (%d,%d,%v)", ox0, oy0, m0.Bounds(), ox3, oy3, m3.Bounds())
	}
	lifted := 0
	for i := range m0.Pix {
		a0, a3 := m0.Pix[i], m3.Pix[i]
		if a3 != glyphToneLUTs[3][a0] {
			t.Fatalf("pixel %d: tone 3 got %d, want LUT[%d]=%d", i, a3, a0, glyphToneLUTs[3][a0])
		}
		if a0 > 0 && a0 < 255 && a3 > a0 {
			lifted++
		}
	}
	if lifted == 0 {
		t.Fatal("expected tone 3 to lift at least one antialiased edge pixel")
	}
	rastDW.Close()
	if rastDW.GlyphToneBuckets() {
		t.Fatal("closed GlyphRasterizer must report GlyphToneBuckets() == false")
	}
}
