//go:build linux && !android && (amd64 || arm64)

package text

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

func requireFreeTypeEnabled(t *testing.T) {
	t.Helper()
	t.Setenv(textEngineEnv, "")
	if freeTypeAvailable() {
		return
	}
	if os.Getenv("AMBI_REQUIRE_FREETYPE") == "1" {
		t.Fatalf("expected %s to load and pass ABI probe: %v", ftLibName, ftErr)
	}
	if lib, err := purego.Dlopen(ftLibName, purego.RTLD_LAZY|purego.RTLD_LOCAL); err == nil && lib != 0 {
		_ = purego.Dlclose(lib)
		t.Fatalf("%s is present but failed symbol resolution or ABI probe: %v", ftLibName, ftErr)
	}
	t.Skipf("%s not installed: %v", ftLibName, ftErr)
}

func writeTempFontFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func ftMaskCentroidXAndCoverage(m *image.Alpha, ox int) (cx, total float64) {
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

func ftMaskRowCentroidX(m *image.Alpha, y0, y1 int) (float64, float64) {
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

func shapeFTTestFont(ft *font.Font, sample string) ([]harfbuzz.GlyphInfo, []harfbuzz.GlyphPosition) {
	face := font.NewFace(ft)
	hbFont := harfbuzz.NewFont(face)
	upem := int32(ft.Upem())
	if upem <= 0 {
		upem = 1000
	}
	hbFont.XScale = upem << 6
	hbFont.YScale = hbFont.XScale
	buf := harfbuzz.NewBuffer()
	buf.AddRunes([]rune(sample), 0, -1)
	buf.Props.Direction = harfbuzz.LeftToRight
	buf.Props.Language = language.NewLanguage("en-US")
	buf.GuessSegmentProperties()
	buf.Shape(hbFont, nil)
	return buf.Info, buf.Pos
}

func TestFreeTypeMissingLibraryAndFallback(t *testing.T) {
	// Missing library path fails cleanly without panicking or mutating globals.
	if _, _, err := loadFreeTypeFrom("/nonexistent/libfreetype.so.999"); err == nil {
		t.Fatal("expected loadFreeTypeFrom to fail on nonexistent library path")
	}

	// Real shared library without FreeType symbols exercises Dlsym failure -> Dlclose.
	if _, _, err := loadFreeTypeFrom("libc.so.6"); err == nil || !strings.Contains(err.Error(), "FT_Init_FreeType") {
		t.Fatalf("loadFreeTypeFrom(libc.so.6) = %v, want missing FT_Init_FreeType symbol error", err)
	}

	// Default FontSystem + GlyphRasterizer work seamlessly whether libfreetype.so.6 is present or absent.
	t.Setenv(textEngineEnv, "")
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatalf("NewFontSystem failed: %v", err)
	}
	defer fs.Close()
	rast := fs.NewGlyphRasterizer()
	defer rast.Close()

	p := fs.Layout("Hello", Style{Size: 16}, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) == 0 {
		t.Fatalf("unexpected layout result: %+v", p)
	}
	g := p.Lines[0].Glyphs[0]
	mask, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
	if !ok || mask == nil || mask.Bounds().Empty() {
		t.Fatalf("fallback rasterization failed: ok=%v mask=%v", ok, mask)
	}
	if _, total := ftMaskCentroidXAndCoverage(mask, 0); total <= 0 {
		t.Fatal("fallback rasterization produced an empty mask")
	}
}

func TestFreeTypeABISentinelAndFallback(t *testing.T) {
	requireFreeTypeEnabled(t)

	// Re-run ABI sentinel probe directly against the loaded library.
	fns, lib, err := loadFreeTypeFrom(ftLibName)
	if err != nil {
		t.Fatalf("loadFreeTypeFrom(%s): %v", ftLibName, err)
	}
	defer func() { _ = purego.Dlclose(lib) }()
	if err := probeFreeTypeABI(&fns); err != nil {
		t.Fatalf("probeFreeTypeABI failed: %v", err)
	}
}

func TestFreeTypeShapeMatchesFullFont(t *testing.T) {
	requireFreeTypeEnabled(t)

	lib, err := newFTLibrary()
	if err != nil {
		t.Fatal(err)
	}
	defer lib.close()

	cases := []struct {
		name   string
		data   []byte
		sample string
	}{
		{"goregular", goregular.TTF, "Hello, office fi fl AV To! 0123456789"},
		{"gobold", gobold.TTF, "Bold shaping AV To WAV"},
		{"goitalic", goitalic.TTF, "Italic shaping fj fi"},
		{"gomono", gomono.TTF, "func main() { return 0xFF }"},
	}
	for _, tc := range cases {
		path := writeTempFontFile(t, tc.name+".ttf", tc.data)
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		parsedFull, err := parseSFNTFile(file, path, 0, false)
		ftFull := parsedFull.ft
		file.Close()
		if err != nil {
			t.Fatalf("parseSFNTFile(%s): %v", tc.name, err)
		}
		ftFace, err := lib.openFontFace(path, 0, false, 0, 0)
		if err != nil {
			t.Fatalf("openFontFace(%s): %v", tc.name, err)
		}
		ftShaping, err := ftFace.shapingFont()
		if err != nil {
			ftFace.close()
			t.Fatalf("shapingFont(%s): %v", tc.name, err)
		}
		// Big-endian tag probe: present table returns true/non-empty; absent table returns false/nil.
		if !ftFace.hasTable(tagHead) || len(ftFace.table(tagHead)) < 54 {
			ftFace.close()
			t.Fatalf("%s: head table missing via FT_Load_Sfnt_Table", tc.name)
		}
		if ftFace.hasTable(tagCOLR) || ftFace.table(tagCOLR) != nil {
			ftFace.close()
			t.Fatalf("%s: unexpected COLR table reported", tc.name)
		}

		infoA, posA := shapeFTTestFont(ftFull, tc.sample)
		infoB, posB := shapeFTTestFont(ftShaping, tc.sample)
		if len(infoA) != len(infoB) {
			ftFace.close()
			t.Fatalf("%s: glyph count full=%d ft=%d", tc.name, len(infoA), len(infoB))
		}
		fullFace := font.NewFace(ftFull)
		for i := range infoA {
			if infoA[i].Glyph != infoB[i].Glyph ||
				infoA[i].Cluster != infoB[i].Cluster ||
				posA[i].XAdvance != posB[i].XAdvance ||
				posA[i].YAdvance != posB[i].YAdvance ||
				posA[i].XOffset != posB[i].XOffset ||
				posA[i].YOffset != posB[i].YOffset {
				ftFace.close()
				t.Fatalf("%s[%d]: full=(gid=%d cl=%d adv=%d,%d off=%d,%d) ft=(gid=%d cl=%d adv=%d,%d off=%d,%d)",
					tc.name, i,
					infoA[i].Glyph, infoA[i].Cluster, posA[i].XAdvance, posA[i].YAdvance, posA[i].XOffset, posA[i].YOffset,
					infoB[i].Glyph, infoB[i].Cluster, posB[i].XAdvance, posB[i].YAdvance, posB[i].XOffset, posB[i].YOffset)
			}
			extFull, okFull := fullFace.GlyphExtents(infoA[i].Glyph)
			extFT, okFT := ftFace.extents(infoA[i].Glyph)
			hasInkFull := okFull && extFull.Width != 0 && extFull.Height != 0
			if hasInkFull != okFT {
				ftFace.close()
				t.Fatalf("%s gid=%d: extents ok full=%v(hasInk=%v) ft=%v", tc.name, infoA[i].Glyph, okFull, hasInkFull, okFT)
			}
			if hasInkFull && (math.Abs(float64(extFull.XBearing-extFT.XBearing)) > 0.01 ||
				math.Abs(float64(extFull.YBearing-extFT.YBearing)) > 0.01 ||
				math.Abs(float64(extFull.Width-extFT.Width)) > 0.01 ||
				math.Abs(float64(extFull.Height-extFT.Height)) > 0.01) {
				ftFace.close()
				t.Fatalf("%s gid=%d: extents full=%+v ft=%+v", tc.name, infoA[i].Glyph, extFull, extFT)
			}
		}
		ftFace.close()
	}
}

func TestFreeTypeRasterizeSubpixelAndBounds(t *testing.T) {
	requireFreeTypeEnabled(t)

	path := writeTempFontFile(t, "regular.ttf", goregular.TTF)
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	if !fs.freeType {
		t.Fatal("expected FreeType engine enabled on Linux")
	}

	fs.mu.Lock()
	rec := fs.register(&faceRec{family: "FTProbe", weight: WeightRegular, width: 5, path: path})
	fs.appFamilies[familyKey("FTProbe")] = []*faceRec{rec}
	if fs.load(rec) == nil {
		fs.mu.Unlock()
		t.Fatalf("failed to load FTProbe face: %v", rec.err)
	}
	ftFace := rec.ft
	ftParsed := rec.face.Font
	boldTwin := fs.boldTwin(rec)
	if fs.load(boldTwin) == nil {
		fs.mu.Unlock()
		t.Fatalf("failed to load FTProbe bold twin: %v", boldTwin.err)
	}
	fs.mu.Unlock()
	if ftFace == nil || boldTwin.ft == nil {
		t.Fatal("expected disk font faces to attach FreeType backend")
	}

	// 1. Quarter-pixel subpixel centroid monotonicity across 4 phases.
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
		gid, ok := ftParsed.NominalGlyph(tc.r)
		if !ok {
			t.Fatalf("missing glyph %q", tc.r)
		}
		var prevCX, cx0 float64
		for sub := range scene.SubpixelPhases {
			shift := float32(sub) / scene.SubpixelPhases
			mask, ox, _, ok := rasterizeFTFace(ftFace, gid, tc.size, shift, false, false, 0, &scratch)
			if !ok || mask == nil {
				t.Fatalf("%q size=%g sub=%d: rasterizeFTFace failed", tc.r, tc.size, sub)
			}
			cx, total := ftMaskCentroidXAndCoverage(mask, ox)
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

	// 2. Fractional scaling (including sub-pixel < 1.0 clamp guard).
	gidH, ok := ftParsed.NominalGlyph('H')
	if !ok {
		t.Fatal("missing glyph H")
	}
	m16, _, _, ok16 := rasterizeFTFace(ftFace, gidH, 16, 0, false, false, 0, &scratch)
	m32, _, _, ok32 := rasterizeFTFace(ftFace, gidH, 32.5, 0, false, false, 0, &scratch)
	if !ok16 || !ok32 || m32.Bounds().Dy() <= m16.Bounds().Dy()+8 {
		t.Fatalf("fractional scaling failed: 16px=%v(%v) 32.5px=%v(%v)", ok16, m16.Bounds(), ok32, m32.Bounds())
	}
	mHalf, _, _, okHalf := rasterizeFTFace(ftFace, gidH, 0.5, 0, false, false, 0, &scratch)
	mOne, _, _, okOne := rasterizeFTFace(ftFace, gidH, 1.0, 0, false, false, 0, &scratch)
	if !okHalf || !okOne {
		t.Fatalf("sub-pixel scaling failed: 0.5px=%v 1.0px=%v", okHalf, okOne)
	}
	_, covHalf := ftMaskCentroidXAndCoverage(mHalf, 0)
	_, covOne := ftMaskCentroidXAndCoverage(mOne, 0)
	if covHalf >= covOne {
		t.Fatalf("sub-pixel 0.5px clamped to 1.0px: covHalf=%.1f covOne=%.1f", covHalf, covOne)
	}

	// 3. Synthetic oblique slants glyph top right relative to bottom.
	obMask, _, _, ok := rasterizeFTFace(ftFace, gidH, 48, 0, true, false, 0, &scratch)
	if !ok || obMask == nil {
		t.Fatal("oblique rasterizeFTFace failed")
	}
	h := obMask.Bounds().Dy()
	topCX, topCov := ftMaskRowCentroidX(obMask, 0, h/3)
	botCX, botCov := ftMaskRowCentroidX(obMask, 2*h/3, h)
	if topCov == 0 || botCov == 0 || topCX-botCX <= 2 {
		t.Fatalf("oblique H did not slant right: topCX=%.2f botCX=%.2f", topCX, botCX)
	}

	// 4. Synthetic bold disk dilation covers inline kernel cap (96px, pad=2) and
	// heap slow path (100px, pad=3) while leaving shaping advance unchanged.
	if advA, advB := rec.face.HorizontalAdvance(gidH), boldTwin.face.HorizontalAdvance(gidH); advA <= 0 || advA != advB {
		t.Fatalf("synthetic bold altered advance: regular=%v twin=%v", advA, advB)
	}
	for _, tc := range []struct {
		size float32
		pad  int
	}{
		{size: 24, pad: 1},
		{size: 96, pad: 2},
		{size: 100, pad: 3},
	} {
		normM, normOX, normOY, okN := rasterizeFTFace(ftFace, gidH, tc.size, 0, false, false, 0, &scratch)
		boldM, boldOX, boldOY, okB := rasterizeFTFace(ftFace, gidH, tc.size, 0, false, true, 0, &scratch)
		if !okN || !okB {
			t.Fatalf("size %g normal/bold rasterize failed: %v %v", tc.size, okN, okB)
		}
		if boldM.Bounds().Dx() != normM.Bounds().Dx()+2*tc.pad ||
			boldM.Bounds().Dy() != normM.Bounds().Dy()+2*tc.pad ||
			boldOX != normOX-tc.pad || boldOY != normOY-tc.pad {
			t.Fatalf("size %g bold bounds=(%dx%d @ %d,%d), want (%dx%d @ %d,%d)",
				tc.size, boldM.Bounds().Dx(), boldM.Bounds().Dy(), boldOX, boldOY,
				normM.Bounds().Dx()+2*tc.pad, normM.Bounds().Dy()+2*tc.pad, normOX-tc.pad, normOY-tc.pad)
		}
		_, normCov := ftMaskCentroidXAndCoverage(normM, normOX)
		_, boldCov := ftMaskCentroidXAndCoverage(boldM, boldOX)
		if boldCov <= normCov*1.05 {
			t.Fatalf("size %g synthetic bold coverage %.1f did not grow over %.1f", tc.size, boldCov, normCov)
		}
	}

	// 5. Light-hinted masks stay within Line.Ink (inkPad = 96 = 1.5 px),
	// space glyphs return empty, bold+tone applies LUT after dilation, and
	// FontSystem.RasterizeGlyph handles evicted face entries via rasterizeSpecTemp.
	rast := fs.NewGlyphRasterizer()
	defer rast.Close()

	spaceLine := fs.Layout(" ", Style{Size: 16, Family: FormatFamilies("FTProbe")}, LayoutOptions{}).Lines[0]
	if len(spaceLine.Glyphs) == 1 {
		sk := scene.GlyphKey{Face: spaceLine.Glyphs[0].Face, Glyph: spaceLine.Glyphs[0].ID, Size: 16}
		if m, ox, oy, ok := rast.RasterizeGlyph(sk); ok || m != nil || ox != 0 || oy != 0 {
			t.Fatalf("rasterizer space glyph returned (%v, %d, %d, %v), want nil/0/0/false", m, ox, oy, ok)
		}
		if m, ox, oy, ok := fs.RasterizeGlyph(sk); ok || m != nil || ox != 0 || oy != 0 {
			t.Fatalf("FontSystem space glyph returned (%v, %d, %d, %v), want nil/0/0/false", m, ox, oy, ok)
		}
	} else {
		t.Fatalf("expected 1 space glyph, got %+v", spaceLine.Glyphs)
	}

	bt0, box0, boy0, bok0 := rasterizeFTFace(ftFace, gidH, 24, 0, false, true, 0, &scratch)
	bt3, box3, boy3, bok3 := rasterizeFTFace(ftFace, gidH, 24, 0, false, true, 3, &scratch)
	if !bok0 || !bok3 || bt0 == nil || bt3 == nil || box0 != box3 || boy0 != boy3 || bt0.Bounds() != bt3.Bounds() {
		t.Fatalf("bold+tone geometry mismatch: ok=(%v,%v) off=(%d,%d vs %d,%d)", bok0, bok3, box0, boy0, box3, boy3)
	}
	boldLifted := 0
	for i, a0 := range bt0.Pix {
		if want := glyphToneLUTs[3][a0]; bt3.Pix[i] != want {
			t.Fatalf("bold+tone pixel %d: got %d, want %d", i, bt3.Pix[i], want)
		}
		if a0 > 0 && a0 < 255 && bt3.Pix[i] > a0 {
			boldLifted++
		}
	}
	if boldLifted == 0 {
		t.Fatal("bold+tone 3 did not lift any antialiased pixel")
	}

	hk := scene.GlyphKey{Face: rec.id, Glyph: uint32(gidH), Size: 20}
	wantM, wantOX, wantOY, wantOK := fs.RasterizeGlyph(hk)
	fs.mu.Lock()
	savedRec := fs.faces[rec.id-1]
	fs.faces[rec.id-1] = nil
	fs.mu.Unlock()
	tmpM, tmpOX, tmpOY, tmpOK := fs.RasterizeGlyph(hk)
	fs.mu.Lock()
	fs.faces[rec.id-1] = savedRec
	fs.mu.Unlock()
	assertRasterMatch(t, "ft-spec-temp", hk, tmpM, wantM, tmpOX, tmpOY, wantOX, wantOY, tmpOK, wantOK)

	origins := []float32{0, 0.1, 0.3, 0.55, 0.8, 0.95}
	for _, size := range []float32{12, 13.5, 16, 20, 28} {
		line := fs.Layout("Hello WAV fjord 1/7", Style{Size: size, Family: FormatFamilies("FTProbe")}, LayoutOptions{}).Lines[0]
		if len(line.Glyphs) == 0 || line.Glyphs[0].Face != rec.id {
			t.Fatalf("size=%g: expected FTProbe face %d, got glyphs=%+v", size, rec.id, line.Glyphs)
		}
		for _, g := range line.Glyphs {
			m0, ox0, _, ok0 := rast.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
			if !ok0 || m0 == nil {
				continue
			}
			for _, origin := range origins {
				whole, sub := scene.SnapGlyphX(origin + g.X)
				mask, ox, oy, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size, SubX: sub})
				if !ok || mask == nil {
					t.Fatalf("size=%g gid=%d sub=%d: inked glyph returned empty", size, g.ID, sub)
				}
				lo, hi := origin+line.InkLeft+0.125-1e-3, origin+line.InkRight-0.125+1e-3
				leftCenter := whole + float32(ox) + 0.5
				rightCenter := whole + float32(ox+mask.Bounds().Dx()) - 0.5
				if leftCenter < lo || rightCenter > hi {
					t.Errorf("size=%g gid=%d origin=%.2f sub=%d: centers [%.3f, %.3f] outside [%.3f, %.3f]",
						size, g.ID, origin, sub, leftCenter, rightCenter, lo, hi)
				}
				fs.mu.Lock()
				ub, hasUB := glyphBox(rec, font.GID(g.ID), float64(g.Size), float64(sub)/scene.SubpixelPhases)
				fs.mu.Unlock()
				if hasUB && (oy < ub.y0-2 || oy+mask.Bounds().Dy() > ub.y1+2) {
					t.Errorf("size=%g gid=%d sub=%d: mask y=[%d, %d] outside unhinted y=[%d, %d] +/- 2px",
						size, g.ID, sub, oy, oy+mask.Bounds().Dy(), ub.y0, ub.y1)
				}
			}
			if g.X+float32(ox0) < line.InkLeft || g.X+float32(ox0+m0.Bounds().Dx()) > line.InkRight {
				t.Errorf("size=%g gid=%d sub=0: mask outside ink [%v, %v]", size, g.ID, line.InkLeft, line.InkRight)
			}
		}
	}
}

func TestFreeTypeToneBuckets(t *testing.T) {
	t.Setenv(textEngineEnv, "gotext")
	fsGo, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fsGo.Close()
	if fsGo.freeType {
		t.Fatal("AMBI_TEXT_ENGINE=gotext must disable FreeType")
	}
	gGo := fsGo.Layout("O", Style{Size: 24}, LayoutOptions{}).Lines[0].Glyphs[0]
	if fsGo.GlyphToneBuckets(gGo.Face) || fsGo.NewGlyphRasterizer().GlyphToneBuckets(gGo.Face) {
		t.Fatal("gotext fallback must report GlyphToneBuckets == false")
	}

	fsHeadless, err := NewFontSystem(Options{System: false})
	if err != nil {
		t.Fatal(err)
	}
	defer fsHeadless.Close()
	if fsHeadless.freeType {
		t.Fatal("System: false must not enable FreeType")
	}

	requireFreeTypeEnabled(t)
	diskPath := writeTempFontFile(t, "tone.ttf", goregular.TTF)
	fsFT, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	names, err := fsFT.RegisterFont(goregular.TTF)
	if err != nil {
		t.Fatal(err)
	}
	fsFT.mu.Lock()
	diskRec := fsFT.register(&faceRec{family: "FTTone", weight: WeightRegular, width: 5, path: diskPath})
	fsFT.appFamilies[familyKey("FTTone")] = []*faceRec{diskRec}
	if fsFT.load(diskRec) == nil {
		fsFT.mu.Unlock()
		t.Fatalf("failed to load FTTone: %v", diskRec.err)
	}
	diskID := diskRec.id
	fsFT.mu.Unlock()

	gMem := fsFT.Layout("O", Style{Size: 16, Family: FormatFamilies(names...)}, LayoutOptions{}).Lines[0].Glyphs[0]
	gFT := fsFT.Layout("O", Style{Size: 32, Family: FormatFamilies("FTTone")}, LayoutOptions{}).Lines[0].Glyphs[0]
	if gFT.Face != diskID {
		t.Fatalf("expected FTTone face %d, got %d", diskID, gFT.Face)
	}
	rast := fsFT.NewGlyphRasterizer()
	if !fsFT.GlyphToneBuckets(gFT.Face) || !rast.GlyphToneBuckets(gFT.Face) {
		t.Fatal("active FreeType face must report GlyphToneBuckets == true")
	}
	for name, face := range map[string]uint32{
		"zero":       0,
		"max_uint32": math.MaxUint32,
		"icon":       IconFace,
		"caption":    CaptionIconFace,
		"mem":        gMem.Face,
	} {
		if fsFT.GlyphToneBuckets(face) || rast.GlyphToneBuckets(face) {
			t.Fatalf("non-FreeType face %s (%d) reported GlyphToneBuckets == true", name, face)
		}
	}

	m0, ox0, oy0, ok0 := rast.RasterizeGlyph(scene.GlyphKey{Face: gFT.Face, Glyph: gFT.ID, Size: gFT.Size, Tone: 0})
	if !ok0 || m0 == nil {
		t.Fatal("failed to rasterize tone 0 FreeType glyph")
	}
	for tone := uint8(1); tone < glyphToneCount; tone++ {
		mt, oxt, oyt, okt := rast.RasterizeGlyph(scene.GlyphKey{Face: gFT.Face, Glyph: gFT.ID, Size: gFT.Size, Tone: tone})
		if !okt || mt == nil || oxt != ox0 || oyt != oy0 || mt.Bounds() != m0.Bounds() {
			t.Fatalf("tone %d geometry diverged from tone 0", tone)
		}
		lifted := 0
		for i, a0 := range m0.Pix {
			want := glyphToneLUTs[tone][a0]
			if mt.Pix[i] != want {
				t.Fatalf("tone %d pixel %d: got %d, want %d", tone, i, mt.Pix[i], want)
			}
			if a0 > 0 && a0 < 255 && mt.Pix[i] > a0 {
				lifted++
			}
		}
		if lifted == 0 {
			t.Fatalf("tone %d did not lift any antialiased pixel", tone)
		}
	}

	fsFT.Close()
	if !rast.GlyphToneBuckets(gFT.Face) {
		t.Fatal("retained FreeType face lost GlyphToneBuckets after FontSystem.Close")
	}
	rast.Close()
	if rast.GlyphToneBuckets(gFT.Face) {
		t.Fatal("closed GlyphRasterizer must report GlyphToneBuckets == false")
	}
}

func TestFreeTypeColorAndSpecialSkip(t *testing.T) {
	requireFreeTypeEnabled(t)

	// COLRv0 ColorLayers and ColorBitmap faces must skip FreeType loading.
	parsed, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := parsed.NominalGlyph('i')
	b, _ := parsed.NominalGlyph('W')
	colr, cpal := testColorTables(1, uint16(a), uint16(b))
	colrPath := writeTempFontFile(t, "colr.ttf", testColorFont(t, colr, cpal))

	bitmapPath := writeTempFontFile(t, "bitmap.ttf", buildTestSFNT(mixedOutlineTables(t, "bitmap")))

	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()

	fs.mu.Lock()
	colrRec := fs.register(&faceRec{path: colrPath, color: ColorLayers})
	colrLoaded := fs.load(colrRec)
	bmpRec := fs.register(&faceRec{path: bitmapPath, color: ColorBitmap})
	bmpLoaded := fs.load(bmpRec)
	memRec := fs.register(&faceRec{family: "MemOnly", path: "app:99", data: goregular.TTF})
	memLoaded := fs.load(memRec)
	goRec := fs.goSans[0]
	fs.mu.Unlock()

	if colrLoaded == nil || colrRec.err != nil {
		t.Fatalf("failed to load COLRv0 fixture: %v", colrRec.err)
	}
	if bmpLoaded == nil || bmpRec.err != nil {
		t.Fatalf("failed to load ColorBitmap fixture: %v", bmpRec.err)
	}
	if memLoaded == nil || memRec.err != nil {
		t.Fatalf("failed to load memory fixture: %v", memRec.err)
	}
	if !goRec.loaded || goRec.face == nil || goRec.err != nil {
		t.Fatalf("bundled Go face not loaded cleanly: loaded=%v err=%v", goRec.loaded, goRec.err)
	}

	for name, r := range map[string]*faceRec{
		"color_layers": colrRec,
		"color_bitmap": bmpRec,
		"memory":       memRec,
		"bundled_go":   goRec,
	} {
		if r.ft != nil {
			t.Fatalf("%s face unexpectedly attached FreeType handle", name)
		}
		if fs.GlyphToneBuckets(r.id) {
			t.Fatalf("%s face unexpectedly enabled GlyphToneBuckets", name)
		}
	}

	// Reject out-of-range face indices and invalid rasterize arguments.
	lib, err := newFTLibrary()
	if err != nil {
		t.Fatal(err)
	}
	defer lib.close()
	diskPath := writeTempFontFile(t, "idx.ttf", goregular.TTF)
	for _, badIdx := range []int{-1, 0x10000} {
		if _, err := lib.openFontFace(diskPath, badIdx, false, 0, 0); err == nil {
			t.Fatalf("expected error for face index %d", badIdx)
		}
	}
	ftFace, err := lib.openFontFace(diskPath, 0, false, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer ftFace.close()
	gidH, _ := parsed.NominalGlyph('H')
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	for _, tc := range []struct {
		name  string
		gid   font.GID
		size  float32
		shift float32
	}{
		{"gid_overflow", font.GID(math.MaxUint16) + 1, 16, 0},
		{"size_zero", gidH, 0, 0},
		{"size_neg", gidH, -8, 0},
		{"size_nan", gidH, nan, 0},
		{"size_inf", gidH, inf, 0},
		{"size_over_max", gidH, maxFontSize + 1, 0},
		{"shift_nan", gidH, 16, nan},
		{"shift_inf", gidH, 16, inf},
	} {
		if m, _, _, ok := rasterizeFTFace(ftFace, tc.gid, tc.size, tc.shift, false, false, 0, nil); ok || m != nil {
			t.Fatalf("%s: expected failure, got ok=%v mask=%v", tc.name, ok, m != nil)
		}
	}
}

func TestFreeTypeVariableDesignCoords(t *testing.T) {
	requireFreeTypeEnabled(t)

	tabs := goRegularTablesMap(t)
	tabs["fvar"] = buildTestFvarTable([]struct {
		tag              ot.Tag
		min, def, maxVal float32
	}{
		{tag: tagWght, min: 100, def: 400, maxVal: 900},
	})
	varPath := writeTempFontFile(t, "var_wght.ttf", buildTestSFNT(tabs))

	lib, err := newFTLibrary()
	if err != nil {
		t.Fatal(err)
	}
	defer lib.close()

	ftFace, err := lib.openFontFace(varPath, 0, true, 700, 0)
	if err != nil {
		t.Fatalf("openFontFace variable wght=700 failed: %v", err)
	}
	defer ftFace.close()
	if len(ftFace.spec.varCoords) != 1 || ftFace.spec.varCoords[0] != 700<<16 {
		t.Fatalf("varCoords = %v, want [%d]", ftFace.spec.varCoords, 700<<16)
	}
	ftParsed, err := ftFace.shapingFont()
	if err != nil {
		t.Fatalf("variable shapingFont failed: %v", err)
	}
	gidH, ok := ftParsed.NominalGlyph('H')
	if !ok || gidH == 0 {
		t.Fatal("variable font missing glyph 'H'")
	}

	// Pass the immutable ftFaceSpec with non-zero varCoords to a separate
	// GlyphRasterizer FT_Library so FT_Set_Var_Design_Coordinates runs there too.
	var specs rasterSpecTable
	specs.publish(1, &rasterFaceSpec{ft: ftParsed, ftSpec: ftFace.spec, upem: float64(ftParsed.Upem()), variable: true, wght: 700})
	rast := &GlyphRasterizer{specs: &specs, toneBuckets: true}
	defer rast.Close()
	m, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: 1, Glyph: uint32(gidH), Size: 20})
	if !ok || m == nil {
		t.Fatal("GlyphRasterizer failed to rasterize variable font spec")
	}
}

func TestFreeTypeEngineEnvFallback(t *testing.T) {
	t.Setenv(textEngineEnv, "gotext")
	fsGo, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fsGo.Close()
	if fsGo.freeType {
		t.Fatal("AMBI_TEXT_ENGINE=gotext must disable FreeType")
	}
	diskPath := writeTempFontFile(t, "env_go.ttf", goregular.TTF)
	fsGo.mu.Lock()
	recGo := fsGo.register(&faceRec{family: "EnvGo", weight: WeightRegular, width: 5, path: diskPath})
	if fsGo.load(recGo) == nil {
		fsGo.mu.Unlock()
		t.Fatalf("failed to load EnvGo: %v", recGo.err)
	}
	hasFTGo := recGo.ft != nil
	fsGo.mu.Unlock()
	if hasFTGo {
		t.Fatal("AMBI_TEXT_ENGINE=gotext created ftFace")
	}

	requireFreeTypeEnabled(t)
	fsFT, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fsFT.Close()
	if !fsFT.freeType {
		t.Fatal("expected FreeType enabled with default env")
	}
	fsFT.mu.Lock()
	recFT := fsFT.register(&faceRec{family: "EnvFT", weight: WeightRegular, width: 5, path: diskPath})
	if fsFT.load(recFT) == nil {
		fsFT.mu.Unlock()
		t.Fatalf("failed to load EnvFT: %v", recFT.err)
	}
	hasFT := recFT.ft != nil
	fsFT.mu.Unlock()
	if !hasFT {
		t.Fatal("expected disk font face to use FreeType under default env")
	}
}

func TestFreeTypeRasterizerLRUEviction(t *testing.T) {
	requireFreeTypeEnabled(t)

	fr, err := newFTRasterizer()
	if err != nil {
		t.Fatal(err)
	}
	defer fr.close()

	dir := t.TempDir()
	var evictedFace *ftFace
	for i := range ftFaceCacheCap + 1 {
		path := filepath.Join(dir, fmt.Sprintf("f_%02d.ttf", i))
		if err := os.WriteFile(path, goregular.TTF, 0o600); err != nil {
			t.Fatal(err)
		}
		spec := newFTFaceSpec(path, 0, nil)
		f, err := fr.getOrOpen(spec)
		if err != nil {
			t.Fatalf("open face %d: %v", i, err)
		}
		if i == 0 {
			evictedFace = f
		}
	}
	if fr.cache.len() != ftFaceCacheCap {
		t.Fatalf("ftRasterizer cache len = %d, want %d", fr.cache.len(), ftFaceCacheCap)
	}
	if !evictedFace.closed {
		t.Fatal("expected oldest FT_Face to be closed upon 65th insert")
	}
	if len(fr.handle.faces) != ftFaceCacheCap {
		t.Fatalf("live FT_Face count = %d, want %d", len(fr.handle.faces), ftFaceCacheCap)
	}
	fr.close()
	if len(fr.handle.faces) != 0 || !fr.handle.released() {
		t.Fatalf("fr.close() left live faces=%d released=%v", len(fr.handle.faces), fr.handle.released())
	}
}

func TestFreeTypeLifecycleAndConcurrentClose(t *testing.T) {
	requireFreeTypeEnabled(t)
	diskPath := writeTempFontFile(t, "life.ttf", goregular.TTF)

	loadProbe := func() (*FontSystem, Glyph, *ftLibHandle) {
		fs, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		fs.mu.Lock()
		rec := fs.register(&faceRec{family: "FTLife", weight: WeightRegular, width: 5, path: diskPath})
		fs.appFamilies[familyKey("FTLife")] = []*faceRec{rec}
		if fs.load(rec) == nil {
			fs.mu.Unlock()
			t.Fatalf("failed to load FTLife: %v", rec.err)
		}
		h := fs.ftLib.handle
		recID := rec.id
		fs.mu.Unlock()
		g := fs.Layout("H", Style{Size: 20, Family: FormatFamilies("FTLife")}, LayoutOptions{}).Lines[0].Glyphs[0]
		if g.Face != recID {
			t.Fatalf("expected FTLife face %d, got %d", recID, g.Face)
		}
		return fs, g, h
	}

	t.Run("CloseFontSystemFirst", func(t *testing.T) {
		fs, g, fsHandle := loadProbe()
		rast := fs.NewGlyphRasterizer()
		key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 20}
		if mask, _, _, ok := rast.RasterizeGlyph(key); !ok || mask == nil {
			t.Fatal("initial rasterize failed")
		}
		rHandle := rast.ftRaster.handle
		fs.Close()
		fs.Close()
		if !fsHandle.released() {
			t.Fatal("FontSystem.Close did not release its private FT_Library")
		}
		if rHandle.released() {
			t.Fatal("FontSystem.Close prematurely released GlyphRasterizer's private FT_Library")
		}
		if mask, _, _, ok := rast.RasterizeGlyph(key); !ok || mask == nil {
			t.Fatal("retained GlyphRasterizer failed after FontSystem.Close")
		}
		rast.Close()
		rast.Close()
		if !rHandle.released() {
			t.Fatal("GlyphRasterizer.Close did not release its private FT_Library")
		}
		if _, _, _, ok := rast.RasterizeGlyph(key); ok {
			t.Fatal("closed GlyphRasterizer returned ok=true")
		}
	})

	t.Run("CloseRasterizerFirst", func(t *testing.T) {
		fs, g, fsHandle := loadProbe()
		rast := fs.NewGlyphRasterizer()
		key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 20}
		if _, _, _, ok := rast.RasterizeGlyph(key); !ok {
			t.Fatal("initial rasterize failed")
		}
		rHandle := rast.ftRaster.handle
		rast.Close()
		if !rHandle.released() {
			t.Fatal("GlyphRasterizer.Close did not release its private FT_Library")
		}
		if fsHandle.released() {
			t.Fatal("GlyphRasterizer.Close prematurely released FontSystem's private FT_Library")
		}
		if mask, _, _, ok := fs.RasterizeGlyph(key); !ok || mask == nil {
			t.Fatal("FontSystem.RasterizeGlyph failed after GlyphRasterizer.Close")
		}
		fs.Close()
		if !fsHandle.released() {
			t.Fatal("FontSystem.Close did not release its private FT_Library")
		}
	})

	t.Run("GCFallbackReclaims", func(t *testing.T) {
		var fsHandle, rHandle *ftLibHandle
		func() {
			fs, g, h := loadProbe()
			fsHandle = h
			rast := fs.NewGlyphRasterizer()
			key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 20}
			if _, _, _, ok := rast.RasterizeGlyph(key); !ok {
				t.Fatal("initial rasterize failed")
			}
			rHandle = rast.ftRaster.handle
			// Intentionally omit fs.Close() and rast.Close() to exercise runtime.AddCleanup.
		}()
		deadline := time.Now().Add(3 * time.Second)
		for (!fsHandle.released() || !rHandle.released()) && time.Now().Before(deadline) {
			runtime.GC()
			runtime.Gosched()
			time.Sleep(10 * time.Millisecond)
		}
		if !fsHandle.released() || !rHandle.released() {
			t.Fatalf("GC cleanup fallback incomplete: fsReleased=%v rastReleased=%v", fsHandle.released(), rHandle.released())
		}
	})

	t.Run("ConcurrentCloseRace", func(t *testing.T) {
		for _, retainFirst := range []bool{false, true} {
			name := "unretained"
			if retainFirst {
				name = "retained"
			}
			t.Run(name, func(t *testing.T) {
				for range 20 {
					fs, g, _ := loadProbe()
					key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}
					rast := fs.NewGlyphRasterizer()
					if retainFirst {
						if _, _, _, ok := rast.RasterizeGlyph(key); !ok {
							t.Fatal("initial retain rasterize failed")
						}
					}
					start := make(chan struct{})
					var sawRetainedFailure atomic.Bool
					var wg sync.WaitGroup
					wg.Add(2)
					go func() {
						defer wg.Done()
						<-start
						fs.Close()
					}()
					go func() {
						defer wg.Done()
						<-start
						for range 16 {
							_, _, _, ok := rast.RasterizeGlyph(key)
							toned := rast.GlyphToneBuckets(key.Face)
							if retainFirst && (!ok || !toned) {
								sawRetainedFailure.Store(true)
							}
						}
					}()
					close(start)
					wg.Wait()
					rast.Close()
					if sawRetainedFailure.Load() {
						t.Fatal("retained FreeType face failed RasterizeGlyph or GlyphToneBuckets during concurrent FontSystem.Close")
					}
				}
			})
		}
	})
}
