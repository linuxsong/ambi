//go:build darwin && !ios && arm64

package text

import (
	"bytes"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

// newCTFS creates a system-font FontSystem, which loads system fonts
// through CoreText.
func newCTFS(t *testing.T) *FontSystem {
	t.Helper()
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

type faceCase struct {
	name string
	r    *faceRec
	text string
}

// ctCases loads the system faces the tests exercise, with sample text. CJK,
// Korean and symbol fonts are registered by file: the CJK font CoreText
// falls back to has no outlines go-text can read, and
// TestCoreTextMasksMatchOutlines compares with go-text's rasterizer.
func (fs *FontSystem) ctCases() []faceCase {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	var out []faceCase
	add := func(name string, f family, w Weight, text string) {
		if r := f.pick(w); r != nil && fs.load(r) != nil {
			out = append(out, faceCase{name, r, text})
		}
	}
	file := func(name, path string, oblique bool, text string) {
		if _, err := os.Stat(path); err != nil {
			return
		}
		r := fs.register(&faceRec{family: name, weight: WeightRegular, path: path, oblique: oblique})
		if fs.load(r) != nil {
			out = append(out, faceCase{name, r, text})
		}
	}
	add("sans", fs.sans, WeightRegular, "AgjQW@&fi")
	add("sans bold", fs.sans, WeightBold, "AgjQW@&fi")
	add("sans light", fs.sans, 300, "Agk")
	add("sans italic", fs.sansI, WeightRegular, "Agf")
	add("mono", fs.mono, WeightRegular, "0O{}")
	file("cjk", "/System/Library/Fonts/Hiragino Sans GB.ttc", false, "中文，")
	file("cjk oblique", "/System/Library/Fonts/Hiragino Sans GB.ttc", true, "中g")
	file("korean", "/System/Library/Fonts/AppleSDGothicNeo.ttc", false, "한글")
	file("symbols", "/System/Library/Fonts/Apple Symbols.ttf", false, "★")
	return out
}

func (c faceCase) glyphs(t *testing.T) []font.GID {
	var out []font.GID
	for _, ch := range c.text {
		if g, ok := c.r.face.NominalGlyph(ch); ok {
			out = append(out, g)
		} else {
			t.Errorf("%s: no glyph for %q", c.name, ch)
		}
	}
	return out
}

func TestCoreTextEngine(t *testing.T) {
	cases := newCTFS(t).ctCases()
	if len(cases) < 9 {
		t.Fatalf("only %d system faces", len(cases))
	}
	for _, c := range cases {
		if c.r.ct == nil {
			t.Errorf("%s: not a CoreText face", c.name)
		}
	}
}

// The cached ink extents are CoreText's, for every glyph of the test faces:
// on the first call, which fills the cache, and on the second, which reads
// it.
func TestCoreTextInkCache(t *testing.T) {
	fs := newCTFS(t)
	cases := fs.ctCases()
	lib, err := purego.Dlopen(pathCoreText, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	var ctFontGetGlyphCount func(font uintptr) int
	purego.RegisterLibFunc(&ctFontGetGlyphCount, lib, "CTFontGetGlyphCount")
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, c := range cases {
		n, empty := ctFontGetGlyphCount(c.r.ct.refs.font.Load()), 0
		if n <= 0 || n > 0x10000 {
			t.Fatalf("%s: %d glyphs", c.name, n)
		}
		for pass := range 2 {
			for g := range font.GID(n) {
				want, wantOK := c.r.ct.extents(g)
				got, ok := c.r.extents(g)
				if got != want || ok != wantOK {
					t.Fatalf("%s glyph %d pass %d: %+v %t, CoreText %+v %t", c.name, g, pass, got, ok, want, wantOK)
				}
				if pass == 0 && !ok {
					empty++
				}
			}
		}
		if empty == 0 {
			t.Errorf("%s: every one of %d glyphs has ink", c.name, n)
		}
		t.Logf("%s: %d glyphs, %d without ink", c.name, n, empty)
	}
}

type cgSize struct{ w, _ float64 }

var ctFontGetAdvancesForGlyphs func(font uintptr, orientation uint32, glyphs *uint16, advances *cgSize, n int) float64

// The shaper and CoreText see the same face instance: same face of a
// collection, same weight and optical size, also for the optical-size
// instances of larger text (whose advances differ from the face's).
func TestCoreTextAdvancesMatchShaper(t *testing.T) {
	fs := newCTFS(t)
	cases := fs.ctCases()
	lib, err := purego.Dlopen(pathCoreText, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	purego.RegisterLibFunc(&ctFontGetAdvancesForGlyphs, lib, "CTFontGetAdvancesForGlyphs")
	for _, c := range cases {
		changed := false
		for _, size := range []float64{textOpticalSize, 28, 72} {
			fs.mu.Lock()
			r := fs.instance(c.r, size)
			fs.mu.Unlock()
			for _, gid := range c.glyphs(t) {
				g := uint16(gid)
				var adv cgSize
				ctFontGetAdvancesForGlyphs(r.ct.refs.font.Load(), 0, &g, &adv, 1)
				want := adv.w * r.upem / r.ct.upem
				got := float64(r.face.HorizontalAdvance(gid))
				if math.Abs(got-want) > 0.5 {
					t.Errorf("%s at %v pt, glyph %d: shaper advance %.2f, CoreText %.2f (font units)", c.name, size, gid, got, want)
				}
				changed = changed || got != float64(c.r.face.HorizontalAdvance(gid))
			}
		}
		if strings.HasPrefix(c.name, "sans") && !changed {
			t.Errorf("%s: optical-size instances have the advances of the face", c.name)
		}
	}
}

// maskStats returns the coverage-weighted center of a mask placed at
// (ox, oy) and its total coverage.
func maskStats(m *image.Alpha, ox, oy int) (cx, cy, total float64) {
	b := m.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a := float64(m.AlphaAt(x, y).A)
			cx += a * (float64(x+ox) + 0.5)
			cy += a * (float64(y+oy) + 0.5)
			total += a
		}
	}
	return cx / total, cy / total, total
}

// CoreText masks match the masks go-text rasterizes from the same font's
// outlines (as for the Go fonts and on Linux) in placement and slant, and
// move by a quarter pixel per subpixel phase. The two rasterizers differ
// slightly (CoreText adds some coverage at small sizes, variable outlines
// differ by a few hundredths of a pixel), so placement errors are caught by
// per-glyph bounds and by the mean over all glyphs; phases are checked as in
// TestRasterizeSubpixelPhases.
func TestCoreTextMasksMatchOutlines(t *testing.T) {
	ctFS := newCTFS(t)
	goFS := newGoFS(t)
	cases := ctFS.ctCases()
	// The same faces loaded by go-text: goFS has no system fonts, so it
	// parses the files itself.
	refs := make([]*faceRec, len(cases))
	for i, c := range cases {
		refs[i] = goFS.register(&faceRec{family: c.r.family, weight: c.r.weight, path: c.r.path, index: c.r.index,
			wght: c.r.wght, variable: c.r.variable, italic: c.r.italic, oblique: c.r.oblique})
		if goFS.load(refs[i]) == nil {
			t.Fatalf("%s: go-text cannot load %s: %v", c.name, c.r.path, refs[i].err)
		}
	}
	for _, size := range []float32{9, 11, 17.5, 32, 96} {
		var sumDX, sumDY float64
		var steps [scene.SubpixelPhases]float64
		n := 0
		for i, c := range cases {
			ref := refs[i]
			for _, gid := range c.glyphs(t) {
				var cx0, cy0 float64
				for sub := range uint8(scene.SubpixelPhases) {
					k := scene.GlyphKey{Face: c.r.id, Glyph: uint32(gid), Size: size, SubX: sub}
					m, ox, oy, ok := ctFS.RasterizeGlyph(k)
					k.Face = ref.id
					mr, oxr, oyr, okr := goFS.RasterizeGlyph(k)
					if !ok || !okr {
						t.Fatalf("%s glyph %d size %v phase %d: CoreText ok %v, outline ok %v", c.name, gid, size, sub, ok, okr)
					}
					cx, cy, total := maskStats(m, ox, oy)
					rx, ry, rtotal := maskStats(mr, oxr, oyr)
					if sub == 0 {
						cx0, cy0 = cx, cy
						sumDX, sumDY, n = sumDX+cx-rx, sumDY+cy-ry, n+1
						if math.Abs(cx-rx) > 0.3 || math.Abs(cy-ry) > 0.3 || math.Abs(total/rtotal-1) > 0.12 {
							t.Errorf("%s glyph %d size %v: coverage %.0f at (%.3f,%.3f), outline %.0f at (%.3f,%.3f)",
								c.name, gid, size, total, cx, cy, rtotal, rx, ry)
						}
						continue
					}
					want, tol, yTol := float64(sub)/4, 0.2, 0.06
					if size >= 28 {
						tol = 0.06
						yTol = 0.02
					}
					steps[sub] += cx - cx0
					if math.Abs(cx-cx0-want) > tol || math.Abs(cy-cy0) > yTol {
						t.Errorf("%s glyph %d size %v phase %d: moved (%.3f,%.3f) px, want (%.2f±%v,0±%v)",
							c.name, gid, size, sub, cx-cx0, cy-cy0, want, tol, yTol)
					}
				}
			}
		}
		if dx, dy := sumDX/float64(n), sumDY/float64(n); math.Abs(dx) > 0.08 || math.Abs(dy) > 0.08 {
			t.Errorf("size %v: CoreText masks are offset by (%.3f,%.3f) px on average", size, dx, dy)
		}
		for sub := 1; sub < scene.SubpixelPhases; sub++ {
			if got, want := steps[sub]/float64(n), float64(sub)/4; math.Abs(got-want) > 0.035 {
				t.Errorf("size %v phase %d: mean shift %.3f px, want %.2f", size, sub, got, want)
			}
		}
	}
}

// CoreText's coverage stays inside the glyph box, so masks lose no ink and
// the measured ink extents hold.
func TestCoreTextCoverageInsideBox(t *testing.T) {
	const pad = 3
	fs := newCTFS(t)
	cases := fs.ctCases()
	for _, s := range []string{"中文，", "한글", "ไทย", "हिन्दी"} {
		g := fs.Layout(s, Style{Size: 14}, LayoutOptions{}).Lines[0].Glyphs[0]
		cases = append(cases, faceCase{"fallback " + s, fs.faces[g.Face-1], s})
	}
	for _, c := range cases {
		for _, gid := range c.glyphs(t) {
			for _, size := range []float64{9.5, 17.5, 40} {
				for sub := range scene.SubpixelPhases {
					shift := float64(sub) / scene.SubpixelPhases
					b, ok := glyphBox(c.r, gid, size, shift)
					if !ok {
						t.Fatalf("%s glyph %d: no box", c.name, gid)
					}
					w, h := b.x1-b.x0, b.y1-b.y0
					m := c.r.ct.rasterize(gid, size/c.r.upem, shift-float64(b.x0)+pad, float64(b.y1)+pad, w+2*pad, h+2*pad, false)
					var outside int
					for y := range h + 2*pad {
						for x := range w + 2*pad {
							in := x >= pad && x < pad+w && y >= pad && y < pad+h
							if !in && m.AlphaAt(x, y).A != 0 {
								outside++
							}
						}
					}
					if outside > 0 {
						t.Errorf("%s glyph %d size %v phase %d: %d covered pixels outside the %dx%d box", c.name, gid, size, sub, outside, w, h)
					}
				}
			}
		}
	}
}

// Loading the system UI font no longer decodes its outlines and glyph
// variations (the go-text path allocated about 72 MB for SF).
func TestCoreTextLoadIsCheap(t *testing.T) {
	fs := newCTFS(t)
	r := fs.sans.pick(WeightRegular)
	if r == nil {
		t.Skip("no system UI font")
	}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	fs.mu.Lock()
	f := fs.load(r)
	fs.mu.Unlock()
	runtime.ReadMemStats(&m1)
	if f == nil {
		t.Fatal(r.err)
	}
	d := m1.TotalAlloc - m0.TotalAlloc
	t.Logf("loading %s allocated %.1f MB", r.path, float64(d)/(1<<20))
	if d > 16<<20 {
		t.Errorf("loading %s allocated %.1f MB", r.path, float64(d)/(1<<20))
	}
}

// fallbackText has a word in scripts the UI font does not cover.
const fallbackText = "Hello 中文 日本語 한국어 ไทย हिन्दी العربية עברית ქართული አማርኛ"

func TestCoreTextFallbackMetadata(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}
	const family = "FallbackProbe"
	const ps = family + "-Regular"
	path := filepath.Join(t.TempDir(), "probe.ttf")
	data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: family, psName: ps, weight: 400,
	})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, namedFirst := range []bool{false, true} {
		fs := newGoFS(t)
		fs.coreText = true
		t.Cleanup(fs.Close)
		named := func() *faceRec {
			return fs.register(describeFile(path, file("probe.ttf"))[0])
		}
		if namedFirst {
			named()
		}
		// fallbackFace supplies the requested weight and the selected source.
		got := fs.register(&faceRec{family: family, psName: ps, path: path, weight: WeightBold})
		base := named()
		if base.weight != WeightRegular || base.syntheticBold || got.weight != WeightRegular ||
			!got.syntheticBold || got != fs.matchFamilyFaces([]*faceRec{base}, WeightBold, false) {
			t.Errorf("named first %t: base %d/%t, fallback %d/%t", namedFirst,
				base.weight, base.syntheticBold, got.weight, got.syntheticBold)
		}
		instance := fs.register(&faceRec{family: family, psName: ps, path: path,
			weight: WeightBold, variable: true, wght: 650})
		if instance.weight != 650 || instance.syntheticBold {
			t.Errorf("selected wght 650: got %d, synthetic %t", instance.weight, instance.syntheticBold)
		}
	}
}

func TestCoreTextOpticalSizeOnly(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}
	data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "OpticalProbe", psName: "OpticalProbe-Regular", weight: 400,
		extraTabs: map[string][]byte{"fvar": buildFvarTable(0, 0, 0, 8, 12, 72)},
		extraNames: []struct {
			id  uint16
			str string
		}{{256, "Optical Size"}},
	})
	ct, err := newCTFaceFromData(data, 0, false, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer ct.close()
	variable, wght, lo, hi := ctAxes(ct.refs.font.Load())
	if !variable || wght != 0 || lo != 8 || hi != 72 {
		t.Fatalf("opsz-only axes = (%t, %v, %v, %v)", variable, wght, lo, hi)
	}
}

// Text in other scripts falls back to the fonts CoreText chooses: real
// glyphs, never the bundled Go fonts, one face per script, and no new
// faces or CoreText queries once a script has been seen.
func TestCoreTextFallback(t *testing.T) {
	fs := newCTFS(t)
	l := fs.Layout(fallbackText, Style{Size: 14}, LayoutOptions{}).Lines[0]
	faceOf := map[rune]uint32{}
	for _, g := range l.Glyphs {
		r := fs.faces[g.Face-1]
		ch, _ := utf8.DecodeRuneInString(fallbackText[g.Cluster:])
		if ch != ' ' && (g.ID == 0 || strings.HasPrefix(r.path, "go:")) {
			t.Errorf("%q: glyph %d of %s", ch, g.ID, r.path)
		}
		faceOf[ch] = g.Face
	}
	if faceOf['中'] != faceOf['文'] || faceOf['中'] == faceOf['H'] {
		t.Errorf("CJK faces %d %d, Latin %d", faceOf['中'], faceOf['文'], faceOf['H'])
	}
	t.Logf("CJK: %s", fs.faces[faceOf['中']-1].path)
	n := len(fs.faces)
	fs.Layout("另一段中文 다른 한국어 ภาษาไทย", Style{Size: 14}, LayoutOptions{})
	if len(fs.faces) != n {
		t.Errorf("seen scripts registered %d more faces", len(fs.faces)-n)
	}

	// Bold and italic text fall back to bold and slanted faces.
	face := func(st Style) *faceRec {
		return fs.faces[fs.Layout("中", st, LayoutOptions{}).Lines[0].Glyphs[0].Face-1]
	}
	reg, bold, ital := face(Style{Size: 14}), face(Style{Size: 14, Weight: WeightBold}), face(Style{Size: 14, Italic: true})
	if bold == reg || (reg.variable && bold.wght <= reg.wght) {
		t.Errorf("bold CJK face %s wght %v, regular wght %v", bold.path, bold.wght, reg.wght)
	}
	if !ital.oblique || ital.path != reg.path {
		t.Errorf("italic CJK face %s oblique %v, regular %s", ital.path, ital.oblique, reg.path)
	}

	// A code point no font has goes to CoreText's last-resort font, as in
	// native text.
	const unassigned = "\U0010FFFD"
	g := fs.Layout(unassigned, Style{Size: 14}, LayoutOptions{}).Lines[0].Glyphs[0]
	if r := fs.faces[g.Face-1]; strings.HasPrefix(r.path, "go:") {
		t.Errorf("unassigned code point drawn with %s", r.path)
	}

	// A grapheme CoreText gives to a color font (emoji, left to the emoji
	// face) is remembered as a miss and not asked about again.
	fs.mu.Lock()
	defer fs.mu.Unlock()
	ch := fs.chainFor(WeightRegular, FontSansSerif, false, "")
	if r := fs.fallbackFace(ch, []rune("😀")); r != nil || !ch.misses["😀"] {
		t.Errorf("color fallback: face %v, misses %v", r, ch.misses)
	}
}

// IsColorFace runs without the lock while fallback faces are registered
// (run with -race).
func TestCoreTextIsColorFaceConcurrent(t *testing.T) {
	fs := newCTFS(t)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				for id := range uint32(200) {
					fs.IsColorFace(id)
				}
			}
		}
	}()
	for _, s := range strings.Fields(fallbackText) {
		fs.Layout(s, Style{Size: 14, Italic: true}, LayoutOptions{})
	}
	close(stop)
	wg.Wait()
}

// Emoji sequences shape to one color glyph each, drawn by CoreText at the
// requested size and not cut off.
func TestCoreTextEmoji(t *testing.T) {
	fs := newCTFS(t)
	if len(fs.emoji) != 1 || fs.emoji[0].color != ColorBitmap {
		t.Fatalf("emoji family %v", fs.emoji)
	}
	for _, s := range []string{"😀", "👍🏽", "👨\u200d👩\u200d👧", "🇨🇳", "❤️"} {
		// Variation selectors become zero-width glyphs.
		var gs []Glyph
		for _, g := range fs.Layout(s, Style{Size: 32}, LayoutOptions{}).Lines[0].Glyphs {
			if g.Advance > 0 {
				gs = append(gs, g)
			}
		}
		if len(gs) != 1 || !fs.IsColorFace(gs[0].Face) {
			t.Errorf("%q: %d glyphs, color %v", s, len(gs), len(gs) > 0 && fs.IsColorFace(gs[0].Face))
			continue
		}
		r := fs.faces[gs[0].Face-1]
		if r.ct == nil {
			t.Fatalf("%q: emoji face is not a CoreText face", s)
		}
		for _, size := range []float32{16, 32, 64} {
			cg, ok := fs.ColorGlyph(gs[0].Face, gs[0].ID, size)
			if !ok || cg.W < size*0.8 || cg.W > size*1.4 || cg.H < size*0.8 || cg.H > size*1.4 {
				t.Errorf("%q size %v: ok %v, %+v", s, size, ok, cg)
				continue
			}
			// Drawn with room to spare, no color reaches beyond the image.
			const pad = 4
			gid := font.GID(gs[0].ID)
			ext, _ := r.ct.extents(gid)
			k := float64(size) / r.upem
			x0 := int(math.Floor(float64(ext.XBearing)*k)) - 1
			y1 := int(math.Ceil(-float64(ext.YBearing+ext.Height)*k)) + 1
			w, h := int(cg.W), int(cg.H)
			m := r.ct.rasterizeColor(gid, k, float64(-x0+pad), float64(y1+pad), w+2*pad, h+2*pad)
			for y := range h + 2*pad {
				for x := range w + 2*pad {
					if in := x >= pad && x < pad+w && y >= pad && y < pad+h; !in && m.RGBAAt(x, y).A != 0 {
						t.Fatalf("%q size %v: color at (%d,%d) outside the %dx%d image", s, size, x-pad, y-pad, w, h)
					}
				}
			}
		}
	}
}

// go-text reads every 'morx' ligature list to the end of the table; the
// emoji font's subtables are isolated before parsing (parseMorxSplit), which
// keeps about 9 MB of glyph IDs off the heap and changes no shaping result. All
// sequences of emoji-test.txt (Emoji 18.0) were checked once; these cover
// each kind of sequence and all form ligatures (couples with two skin tones
// are two half glyphs in this font).
func TestCoreTextEmojiMorxTrimmed(t *testing.T) {
	fs := newCTFS(t)
	if len(fs.emoji) != 1 {
		t.Fatalf("emoji family %v", fs.emoji)
	}
	r := fs.emoji[0]
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.load(r) == nil {
		t.Fatal(r.err)
	}
	raw := r.ct.table(tagMorx)
	if raw == nil {
		t.Skip("the emoji font has no morx table")
	}
	var res shapingResource
	res.init(ot.TrueType)
	for _, tag := range coreShapingTags {
		if d := r.ct.table(tag); len(d) > 0 {
			res.addData(tag, d)
		}
	}
	if !r.ct.hasTable(tagGPOS) && !r.ct.hasTable(tagKerx) {
		for _, tag := range coreOutlineTags {
			if d := r.ct.table(tag); len(d) > 0 {
				res.addData(tag, d)
			}
		}
	}
	if err := res.finalize(); err != nil {
		t.Fatal(err)
	}
	ld, err := ot.NewLoader(&res)
	if err != nil {
		t.Fatal(err)
	}
	untrimmed, err := font.NewFont(ld)
	if err != nil {
		t.Fatal(err)
	}
	ligatures := func(ft *font.Font) (n int) {
		for _, ch := range ft.Morx {
			for _, s := range ch.Subtables {
				if l, ok := s.Data.(font.MorxLigatureSubtable); ok {
					n += len(l.Ligatures)
				}
			}
		}
		return n
	}
	if got, all := ligatures(r.face.Font), ligatures(untrimmed); got > len(raw)/2 || got >= all {
		t.Errorf("%d ligatures kept (untrimmed %d) from a %d-byte table", got, all, len(raw))
	}
	ref := &faceRec{face: font.NewFace(untrimmed), upem: r.upem, loaded: true}
	for _, s := range []string{
		"👨\u200d👩\u200d👧\u200d👦", "🧑🏻\u200d❤️\u200d💋\u200d🧑🏿", "👩🏽\u200d🤝\u200d👨🏿", "🫱🏻\u200d🫲🏿",
		"👩🏾\u200d🚀", "👨🏻\u200d🦰", "🧑🏼\u200d🦯\u200d➡️", "🏳️\u200d🌈", "🏴\u200d☠️", "❤️\u200d🔥", "🐻\u200d❄️",
		"🇯🇵", "🇺🇳", "🏴\U000E0067\U000E0062\U000E0073\U000E0063\U000E0074\U000E007F", "#️⃣", "👍🏽",
	} {
		runes := []rune(s)
		shape := func(f *faceRec) ([]harfbuzz.GlyphInfo, []harfbuzz.GlyphPosition) {
			info, pos := fs.shapeRun(runes, run{end: len(runes), ctxEnd: len(runes), face: f, script: language.Common}, "")
			return slices.Clone(info), slices.Clone(pos)
		}
		info, pos := shape(r)
		wantInfo, wantPos := shape(ref)
		same := len(info) == len(wantInfo)
		for i := 0; same && i < len(info); i++ {
			same = info[i].Glyph == wantInfo[i].Glyph && info[i].Cluster == wantInfo[i].Cluster && pos[i] == wantPos[i]
		}
		if !same || len(info) >= len(runes) {
			t.Errorf("%q: %d glyphs for %d code points, same as untrimmed %v", s, len(info), len(runes), same)
		}
	}
}

var (
	nativeOnce                       sync.Once
	nativeErr                        error
	cfAttributedStringCreate         func(alloc, str, attrs uintptr) uintptr
	ctLineCreateWithAttributedString func(as uintptr) uintptr
	ctLineGetTypographicBounds       func(line uintptr, ascent, descent, leading *float64) float64
	ctFontAttributeName              uintptr
)

const ctFontUIFontEmphasizedSystem = 3

// nativeWidth is the width of s laid out by CoreText (CTLine) in the system
// UI font of size points, as AppKit's systemFontOfSize: sets it: 'trak' and
// the optical size follow the size.
func nativeWidth(t *testing.T, s string, size float64, bold, italic bool) float64 {
	t.Helper()
	loadNative(t)
	typ := uint32(ctFontUIFontSystem)
	if bold {
		typ = ctFontUIFontEmphasizedSystem
	}
	f := ctFontCreateUIFontForLanguage(typ, size, 0)
	if italic {
		it := ctFontCreateCopyWithSymbolicTraits(f, 0, nil, ctTraitItalic, ctTraitItalic)
		cfRelease(f)
		f = it
	}
	defer cfRelease(f)
	return lineWidth(s, f)
}

func loadNative(t *testing.T) {
	t.Helper()
	nativeOnce.Do(func() {
		cf, err := purego.Dlopen(pathCoreFoundation, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			nativeErr = err
			return
		}
		ct, err := purego.Dlopen(pathCoreText, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			nativeErr = err
			return
		}
		purego.RegisterLibFunc(&cfAttributedStringCreate, cf, "CFAttributedStringCreate")
		purego.RegisterLibFunc(&ctLineCreateWithAttributedString, ct, "CTLineCreateWithAttributedString")
		purego.RegisterLibFunc(&ctLineGetTypographicBounds, ct, "CTLineGetTypographicBounds")
		addr, err := purego.Dlsym(ct, "kCTFontAttributeName")
		if err != nil {
			nativeErr = err
			return
		}
		ctMemcpy(unsafe.Pointer(&ctFontAttributeName), addr, unsafe.Sizeof(ctFontAttributeName))
	})
	if nativeErr != nil {
		t.Fatal(nativeErr)
	}
}

func lineWidth(s string, f uintptr) float64 {
	u := utf16.Encode([]rune(s))
	str := cfStringCreateWithCharacters(0, &u[0], len(u))
	defer cfRelease(str)
	keys, values := []uintptr{ctFontAttributeName}, []uintptr{f}
	attrs := cfDictionaryCreate(0, &keys[0], &values[0], 1, cfDictKeyCallBacks, cfDictValueCallBacks)
	defer cfRelease(attrs)
	as := cfAttributedStringCreate(0, str, attrs)
	defer cfRelease(as)
	line := ctLineCreateWithAttributedString(as)
	defer cfRelease(line)
	return ctLineGetTypographicBounds(line, nil, nil, nil)
}

// Text advances as far as CoreText sets it in the system font at every
// size, at 1x and 2x (ADR-008): 'trak' tracking and the optical size follow
// the logical size, and CJK text falls back to the PingFang UI face AppKit
// uses at that size (its text design below 20 pt, display design from 20
// pt), tracked by its single-track 'trak' table. 34 pt differs by 0.05%:
// CoreText interpolates 'trak' between two sizes slightly differently. CJK
// punctuation is left out because CoreText compresses it when laying out
// lines.
func TestCoreTextWidthsMatchNative(t *testing.T) {
	fs := newCTFS(t)
	const sample, cjk = "Hello, World! Settings General Appearance 0123456789", "中文排版测试汉字"
	cases := []struct {
		text         string
		bold, italic bool
	}{
		{sample, false, false},
		{sample, true, false},
		{sample, false, true},
		{"Toyota WAVE fifty q\u0301 e\u0301", false, false},
		{cjk, false, false},
		{cjk, true, false},
		{"设置 Settings 通用 General", false, false},
	}
	for _, c := range cases {
		for _, size := range []float64{9, 10, 11, 12, 13, 13.5, 15, 16.5, 17, 18, 19.5, 20, 20.5, 22, 24, 28, 30.25, 34, 48, 72, 96, 120} {
			want := nativeWidth(t, c.text, size, c.bold, c.italic)
			for _, scale := range []float64{1, 2} {
				st := Style{Size: float32(size * scale), Scale: float32(scale), Italic: c.italic}
				if c.bold {
					st.Weight = WeightBold
				}
				l := fs.Layout(c.text, st, LayoutOptions{}).Lines[0]
				got := float64(l.Width) / scale
				tol := want*0.001 + float64(len(l.Glyphs))/64
				if math.Abs(got-want) > tol {
					t.Errorf("%q bold=%v italic=%v %v pt at %vx: width %.3f, CoreText %.3f", c.text, c.bold, c.italic, size, scale, got, want)
				}
			}
		}
	}
}

// Tracking goes after a cluster's last glyph, so combining marks keep their
// place on the base; emoji are not tracked; 'trak' applies only to fonts
// with a STAT table, as in CoreText; and go-text does not track on its own
// (newFont hides STAT, which would turn its 'trak' on).
func TestCoreTextTrackingDetails(t *testing.T) {
	fs := newCTFS(t)
	// SF tracks +38 units at 9 pt and none at 12 pt.
	at := func(size float32) []Glyph {
		return fs.Layout("q\u0301q", Style{Size: size}, LayoutOptions{}).Lines[0].Glyphs
	}
	g9, g12 := at(9), at(12)
	if len(g9) != 3 || len(g12) != 3 {
		t.Fatalf("glyphs %d and %d, want q, mark, q", len(g9), len(g12))
	}
	if d := (g9[1].X - g9[0].X) - (g12[1].X-g12[0].X)*9/12; math.Abs(float64(d)) > 1.0/32 {
		t.Errorf("mark moved %.3f px from its base", d)
	}
	sf := fs.sans.pick(WeightRegular)
	want := float32(38.0 / sf.upem * 9)
	if d := (g9[2].X - g9[0].X) - (g12[2].X-g12[0].X)*9/12; math.Abs(float64(d-want)) > 1.0/32 {
		t.Errorf("cluster tracked by %.3f px, want %.3f", d, want)
	}

	if w := fs.Layout("😀😀", Style{Size: 13}, LayoutOptions{}).Lines[0].Width; math.Abs(float64(w-26)) > 1.0/64 {
		t.Errorf("two emoji at 13 px are %.3f px wide, want 26 (no tracking)", w)
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, stat := range []bool{true, false} {
		statCopied := false
		trakCopied := false
		table := func(tag ot.Tag) []byte {
			if tag == tagSTAT {
				statCopied = true
			}
			if tag == tagTrak {
				trakCopied = true
			}
			return sf.ct.table(tag)
		}
		hasTable := func(tag ot.Tag) bool {
			if tag == tagSTAT {
				return stat
			}
			return sf.ct.hasTable(tag)
		}
		ft, err := shapingFont(table, hasTable)
		if err != nil {
			t.Fatal(err)
		}
		if statCopied {
			t.Errorf("SF with STAT %v: STAT payload was copied instead of probed", stat)
		}
		if trakCopied != stat {
			t.Errorf("SF with STAT %v: trak copied = %v, want %v", stat, trakCopied, stat)
		}
		if ft.STAT != nil || ft.Trak.IsEmpty() == stat {
			t.Errorf("SF with STAT %v: STAT kept %v, trak empty %v", stat, ft.STAT != nil, ft.Trak.IsEmpty())
		}
	}
}

// ctVariation returns the coordinate of an axis of a CTFont (-1: no such
// axis). CoreText leaves coordinates at the axis default (opsz 28 in SF)
// out of the variation dictionary.
func ctVariation(f uintptr, tag ot.Tag) float64 {
	var v float64
	if vars := ctFontCopyVariation(f); vars != 0 {
		defer cfRelease(vars)
		key := cfInt32(int32(tag))
		defer cfRelease(key)
		if n := cfDictionaryGetValue(vars, key); n != 0 {
			cfNumberGetValue(n, cfNumberFloat64Type, unsafe.Pointer(&v))
			return v
		}
	}
	axes := ctFontCopyVariationAxes(f)
	if axes == 0 {
		return -1
	}
	defer cfRelease(axes)
	for i := range cfArrayGetCount(axes) {
		axis := cfArrayGetValueAtIndex(axes, i)
		var id int32
		if cfNumberGetValue(cfDictionaryGetValue(axis, ctAxisIdentifierKey), cfNumberSInt32Type, unsafe.Pointer(&id)) && id == int32(tag) {
			cfNumberGetValue(cfDictionaryGetValue(axis, ctAxisDefaultValueKey), cfNumberFloat64Type, unsafe.Pointer(&v))
			return v
		}
	}
	return -1
}

// Text above 17 pt uses optical-size instances of the system font
// (ADR-008): opsz is the logical size clamped to each face's axis, CoreText
// keeps that explicit coordinate, each value is registered once, and up to
// 17 pt the face itself is used. Both LRUs hold at most maxInstances entries.
func TestCoreTextOpticalSizeInstances(t *testing.T) {
	fs := newCTFS(t)
	sf, sfb, sfi := fs.sans.pick(WeightRegular), fs.sans.pick(WeightBold), fs.sansI.pick(WeightRegular)
	if sf == nil || sfb == nil || sfi == nil || !sfi.italic || !(sf.omax > sf.omin) {
		t.Fatalf("system font faces %v %v %v", sf, sfb, sfi)
	}
	faceAt := func(st Style) *faceRec {
		g := fs.Layout("Hello", st, LayoutOptions{}).Lines[0].Glyphs[0]
		fs.mu.Lock()
		defer fs.mu.Unlock()
		return fs.faces[g.Face-1]
	}
	for _, c := range []struct {
		size   float32
		w      Weight
		italic bool
		want   float32 // 0: the face itself
	}{
		{9, 0, false, 0}, {13, 0, false, 0}, {17, 0, false, 0}, {17.5, 0, false, 17.5}, {20, 0, false, 20},
		{30.25, 0, false, 30.5}, {96, 0, false, 96}, {200, 0, false, 96}, {28, WeightBold, false, 28},
		{13, 0, true, 0}, {20, 0, true, 20}, {28, 0, true, 28}, {40, 0, true, 28},
	} {
		face := sf
		switch {
		case c.italic:
			face = sfi
		case c.w == WeightBold:
			face = sfb
		}
		var first *faceRec
		for _, scale := range []float32{1, 2} {
			r := faceAt(Style{Size: c.size * scale, Scale: scale, Weight: c.w, Italic: c.italic})
			if first == nil {
				first = r
			} else if r != first {
				t.Errorf("%v pt w%d italic=%v: face #%d at 2x, #%d at 1x", c.size, c.w, c.italic, r.id, first.id)
			}
			if c.want == 0 {
				if r != face {
					t.Errorf("%v pt w%d italic=%v: face #%d opsz %v, want the face #%d", c.size, c.w, c.italic, r.id, r.opsz, face.id)
				}
				continue
			}
			if r.origin != face || r.opsz != c.want || fs.IsColorFace(r.id) {
				t.Errorf("%v pt w%d italic=%v: face #%d of #%v opsz %v, want an instance of #%d at %v",
					c.size, c.w, c.italic, r.id, r.origin, r.opsz, face.id, c.want)
			}
			if got := ctVariation(r.ct.refs.font.Load(), tagOpsz); got != float64(c.want) {
				t.Errorf("%v pt w%d italic=%v: CoreText opsz %v, want %v", c.size, c.w, c.italic, got, c.want)
			}
		}
	}
	if faceAt(Style{Size: 40, Italic: true}) != faceAt(Style{Size: 28, Italic: true}) {
		t.Error("italic instances above the axis are not shared")
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()
	for i := 0; sf.inst.len() < maxInstances; i++ {
		fs.instance(sf, 40+float64(i)*0.5)
	}
	if sf.inst.len() != maxInstances {
		t.Fatalf("sf.inst.len() = %d, want %d", sf.inst.len(), maxInstances)
	}
	if r := fs.instance(sf, 50.125); r.opsz != 50.0 {
		t.Errorf("quantized instance 50.125 became %v, want 50", r.opsz)
	}
	for pass := range 2 {
		facesBefore := len(fs.faces)
		for v := 60.0; v < 70; v += 0.5 {
			r := fs.instance(sf, v)
			if r.opsz != float32(v) || ctVariation(r.ct.refs.font.Load(), tagOpsz) != v {
				t.Fatalf("%v pt: opsz %v, want exact coordinate after eviction", v, r.opsz)
			}
		}
		if sf.inst.len() != maxInstances || (pass == 1 && len(fs.faces) != facesBefore) {
			t.Errorf("pass %d: inst=%d faces=%d (before %d)", pass, sf.inst.len(), len(fs.faces), facesBefore)
		}
	}

	base := fs.chainFor(WeightRegular, FontSansSerif, false, "")
	if fs.chainForSize(WeightRegular, FontSansSerif, false, "", 13) != base || fs.chainForSize(WeightRegular, FontSansSerif, false, "", 200).key.query != maxQuerySize {
		t.Error("chains of 13 pt and 200 pt text")
	}
	for v := 18.0; base.sized.len() < maxInstances; v += 0.5 {
		fs.chainForSize(WeightRegular, FontSansSerif, false, "", v)
	}
	if base.sized.len() != maxInstances {
		t.Fatalf("base.sized.len() = %d, want %d", base.sized.len(), maxInstances)
	}
	if c := fs.chainForSize(WeightRegular, FontSansSerif, false, "", 60.3); c.key.query != 60.5 || c.primary != base.primary {
		t.Errorf("chain for 60.3 pt: query %v", c.key.query)
	}
	if base.sized.len() != maxInstances {
		t.Errorf("base.sized exceeded LRU bound: %d != %d", base.sized.len(), maxInstances)
	}
}

// Text in other scripts falls back as AppKit text in the system font does:
// to the font CoreText picks for the system UI font of the same weight and
// size, at every scale, for monospaced and italic text too (ADR-008). For
// CJK that is PingFang UI, its text design below 20 pt and display design
// from 20 pt. In rich text each run falls back at its own size.
func TestCoreTextFallbackBySize(t *testing.T) {
	fs := newCTFS(t)
	native := func(size float64, bold bool) ctFontRef {
		t.Helper()
		typ := uint32(ctFontUIFontSystem)
		if bold {
			typ = ctFontUIFontEmphasizedSystem
		}
		ui := ctFontCreateUIFontForLanguage(typ, size, 0)
		defer cfRelease(ui)
		fs.mu.Lock()
		wantLang := fs.fallbackLocaleCT(fs.chainFor(WeightRegular, FontSansSerif, false, ""), []rune("中"))
		fs.mu.Unlock()
		ref, ok := ctFallback(ui, []rune("中"), wantLang)
		if !ok {
			t.Fatalf("no CoreText fallback for 中 at %v pt", size)
		}
		return ref
	}
	faceOf := func(g Glyph) *faceRec {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		return fs.faces[g.Face-1]
	}
	if a, b := native(13, false), native(28, false); a.path == b.path && a.index == b.index {
		t.Fatalf("CoreText falls back to %s[%d] at 13 and 28 pt", a.path, a.index)
	}
	for _, size := range []float32{13, 17, 19.5, 20, 28, 120} {
		for _, bold := range []bool{false, true} {
			want := native(float64(size), bold)
			for _, st := range []Style{{Size: size}, {Size: 2 * size, Scale: 2}, {Size: size, Mono: true}, {Size: size, Italic: true}} {
				if bold {
					st.Weight = WeightBold
				}
				r := faceOf(fs.Layout("中", st, LayoutOptions{}).Lines[0].Glyphs[0])
				if r.path != want.path || r.index != want.index {
					t.Errorf("%+v: 中 in %s[%d], CoreText %s[%d] (%s)", st, r.path, r.index, want.path, want.index, want.family)
				}
			}
		}
	}
	gs := fs.LayoutRuns("中中", []Run{{End: len("中"), Size: 28}}, Style{Size: 13}, LayoutOptions{}).Lines[0].Glyphs
	for i, size := range []float64{28, 13} {
		if r, want := faceOf(gs[i]), native(size, false); r.index != want.index {
			t.Errorf("rich text run of %v pt: 中 in %s[%d], CoreText [%d]", size, r.path, r.index, want.index)
		}
	}
}

// TestCTLangFallback checks that CoreText picks a different font for each
// Han convention (ADR-010): PingFang SC, TC and HK and Hiragino.
func TestCTLangFallback(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}
	if ctFontCreateForStringWithLanguage == nil {
		t.Skip("CTFontCreateForStringWithLanguage is not available")
	}
	fs, err := NewFontSystem(Options{System: true, Languages: []string{"en-US"}})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	// CoreText may return the hidden UI variants (".PingFang UI SC",
	// ".Hiragino Kaku Gothic Interface"), so match family and region loosely.
	for _, c := range []struct{ tag, family, suffix string }{
		{"zh-Hans", "PingFang", " SC"}, {"zh-Hant", "PingFang", " TC"}, {"zh-HK", "PingFang", " HK"}, {"ja", "Hiragino", ""},
	} {
		f := hanFamily(fs, c.tag, "-")
		t.Logf("%s: %s", c.tag, f)
		if !strings.Contains(f, c.family) || !strings.HasSuffix(f, c.suffix) {
			t.Errorf("%s: family %q, want %s…%s", c.tag, f, c.family, c.suffix)
		}
		if other, dup := seen[f]; dup {
			t.Errorf("%s and %s share %q", c.tag, other, f)
		}
		seen[f] = c.tag
	}
	t.Logf("ko: %s, no language: %s", hanFamily(fs, "ko", "-"), hanFamily(fs, "", "-"))
}

// TestCoreTextSetLanguagesFallback verifies that macOS CoreText fallback
// dynamically follows FontSystem.SetLanguages when Style.Lang is empty (D4476).
func TestCoreTextSetLanguagesFallback(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}
	if ctFontCreateForStringWithLanguage == nil {
		t.Skip("CTFontCreateForStringWithLanguage is not available")
	}
	fs, err := NewFontSystem(Options{System: true, Languages: []string{"zh-Hans"}})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()

	faceFamily := func() string {
		t.Helper()
		p := fs.Layout("直", Style{Size: 14}, LayoutOptions{})
		if len(p.Lines) == 0 || len(p.Lines[0].Glyphs) == 0 {
			t.Fatal("missing glyph for 直")
		}
		g := p.Lines[0].Glyphs[0]
		fs.mu.Lock()
		defer fs.mu.Unlock()
		return fs.faces[g.Face-1].family
	}

	got := faceFamily()
	if !strings.Contains(got, "PingFang") || !strings.HasSuffix(got, " SC") {
		t.Fatalf("initial zh-Hans family = %q, want PingFang… SC", got)
	}

	gen0 := fs.Generation()
	if !fs.SetLanguages([]string{"ja"}) {
		t.Fatal("SetLanguages([ja]) = false, want true")
	}
	if gotGen := fs.Generation(); gotGen != gen0+1 {
		t.Fatalf("Generation() = %d, want %d", gotGen, gen0+1)
	}
	if got = faceFamily(); !strings.Contains(got, "Hiragino") {
		t.Fatalf("after SetLanguages([ja]) family = %q, want Hiragino", got)
	}

	if !fs.SetLanguages([]string{"zh-Hant"}) {
		t.Fatal("SetLanguages([zh-Hant]) = false, want true")
	}
	if got = faceFamily(); !strings.Contains(got, "PingFang") || !strings.HasSuffix(got, " TC") {
		t.Fatalf("after SetLanguages([zh-Hant]) family = %q, want PingFang… TC", got)
	}

	if !fs.SetLanguages(nil) {
		t.Fatal("SetLanguages(nil) = false, want true")
	}
	if got = faceFamily(); !strings.Contains(got, "PingFang") || !strings.HasSuffix(got, " SC") {
		t.Fatalf("after SetLanguages(nil) family = %q, want PingFang… SC", got)
	}
}

// The regional format is the user's AppleLocale preference, independent of
// LANG and of the main bundle's localizations.
func TestSystemRegionalFormatDarwin(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreFoundation is not available")
	}
	t.Setenv("LC_ALL", "ko_KR.UTF-8")
	got := SystemRegionalFormat()
	if got == "" || got != canonLang(got) {
		t.Fatalf("SystemRegionalFormat() = %q", got)
	}
	if out, err := exec.Command("defaults", "read", "-g", "AppleLocale").Output(); err == nil {
		if want := canonLang(strings.TrimSpace(string(out))); got != want {
			t.Errorf("SystemRegionalFormat() = %q, AppleLocale gives %q", got, want)
		}
	}
	t.Logf("regional format %q, preferred languages %q", got, SystemLanguages())
}

func TestCoreTextReleaseCleanupAndClose(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	var (
		cfRetain         func(uintptr) uintptr
		cfGetRetainCount func(uintptr) int64
	)
	purego.RegisterLibFunc(&cfRetain, cf, "CFRetain")
	purego.RegisterLibFunc(&cfGetRetainCount, cf, "CFGetRetainCount")

	fs := newCTFS(t)
	_ = fs.Layout("Hello 😀 中文", Style{Size: 16}, LayoutOptions{})
	var sample *faceRec
	for _, r := range fs.faces {
		if r != nil && r.ct != nil {
			sample = r
			break
		}
	}
	if sample == nil {
		t.Fatal("expected at least one CoreText face")
	}

	// Upright ctFace: draw == font must be released exactly once by close(),
	// and repeated close() calls must be no-ops.
	upright, err := newCTFace(sample.path, sample.index, sample.variable, sample.wght, sample.opszValue(), false)
	if err != nil {
		t.Fatalf("newCTFace upright: %v", err)
	}
	if upright.refs.draw.Load() != upright.refs.font.Load() {
		t.Fatalf("expected upright draw == font")
	}
	rawFont := upright.refs.font.Load()
	cfRetain(rawFont)
	before := cfGetRetainCount(rawFont)
	upright.close()
	if got := cfGetRetainCount(rawFont); got != before-1 {
		cfRelease(rawFont)
		t.Fatalf("upright close retain count = %d, want %d (single release)", got, before-1)
	}
	upright.close() // idempotent
	if got := cfGetRetainCount(rawFont); got != before-1 {
		cfRelease(rawFont)
		t.Fatalf("second close changed retain count to %d", got)
	}
	cfRelease(rawFont)

	// Oblique ctFace: draw != font must both be released via runtime.AddCleanup on GC.
	fRef, dRef, oRefs, beforeF, beforeD := func() (uintptr, uintptr, *ctReleaseRefs, int64, int64) {
		oblique, err := newCTFace(sample.path, sample.index, sample.variable, sample.wght, sample.opszValue(), true)
		if err != nil {
			t.Fatalf("newCTFace oblique: %v", err)
		}
		if oblique.refs.draw.Load() == oblique.refs.font.Load() {
			oblique.close()
			t.Fatalf("expected oblique draw != font")
		}
		fRef, dRef := oblique.refs.font.Load(), oblique.refs.draw.Load()
		oRefs := oblique.refs
		cfRetain(fRef)
		cfRetain(dRef)
		return fRef, dRef, oRefs, cfGetRetainCount(fRef), cfGetRetainCount(dRef)
	}()
	waitForCleanup := func(done func() bool) {
		t.Helper()
		for range 50 {
			runtime.GC()
			runtime.Gosched()
			if done() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("runtime.AddCleanup did not release CoreText handle in time")
	}
	waitForCleanup(oRefs.released)
	if oRefs.font.Load() != 0 || oRefs.draw.Load() != 0 {
		t.Errorf("oblique refs not zeroed: font=%x draw=%x", oRefs.font.Load(), oRefs.draw.Load())
	}
	if got := cfGetRetainCount(fRef); got != beforeF-1 {
		t.Errorf("oblique font retain count after GC = %d, want %d", got, beforeF-1)
	}
	if got := cfGetRetainCount(dRef); got != beforeD-1 {
		t.Errorf("oblique draw retain count after GC = %d, want %d", got, beforeD-1)
	}
	cfRelease(fRef)
	cfRelease(dRef)

	// ctQuery: released via runtime.AddCleanup on GC.
	qFont, qRefs, beforeQ := func() (uintptr, *cfReleaseRefs, int64) {
		q := newCTQuery(WeightRegular, false, 14)
		if q == nil {
			t.Fatal("newCTQuery returned nil")
		}
		qFont := q.font
		qRefs := q.refs
		cfRetain(qFont)
		return qFont, qRefs, cfGetRetainCount(qFont)
	}()
	waitForCleanup(qRefs.released)
	if qRefs.a != 0 {
		t.Errorf("ctQuery ref not zeroed: %+v", qRefs)
	}
	if got := cfGetRetainCount(qFont); got != beforeQ-1 {
		t.Errorf("ctQuery font retain count after GC = %d, want %d", got, beforeQ-1)
	}
	cfRelease(qFont)

	// FontSystem.Close() releases attached ctFaces and ctQueries deterministically.
	_ = fs.Layout("Hello 😀 中文", Style{Size: 16}, LayoutOptions{})
	var trackedFaces []*ctReleaseRefs
	for _, r := range fs.faces {
		if r != nil && r.ct != nil {
			trackedFaces = append(trackedFaces, r.ct.refs)
		}
	}
	var trackedQueries []*cfReleaseRefs
	for _, ch := range fs.chains {
		if ch != nil && ch.query != nil {
			trackedQueries = append(trackedQueries, ch.query.refs)
		}
	}
	if len(trackedFaces) == 0 {
		t.Fatal("expected CoreText face handles inside FontSystem")
	}
	fs.Close()
	fs.Close() // idempotent
	for i, ref := range trackedFaces {
		if !ref.released() || ref.font.Load() != 0 || ref.draw.Load() != 0 {
			t.Fatalf("FontSystem.Close left tracked face ref[%d] unreleased: released=%v font=%x draw=%x",
				i, ref.released(), ref.font.Load(), ref.draw.Load())
		}
	}
	for i, ref := range trackedQueries {
		if !ref.released() || ref.a != 0 || ref.b != 0 {
			t.Fatalf("FontSystem.Close left tracked query ref[%d] unreleased: %+v", i, ref)
		}
	}
}

// TestCoreTextNonEmojiSkipsColorEmojiFont checks ADR-053 stage 1 on macOS:
// first-time CJK/Arabic/ASCII/text-presentation layout neither loads the system
// color emoji font nor reads its cmap, while real emoji sequences still select it.
func TestCoreTextNonEmojiSkipsColorEmojiFont(t *testing.T) {
	nonEmojiCases := []struct {
		name string
		text string
	}{
		{"cjk-zhongwen", "中文"},
		{"cjk-wenzi", "文字"},
		{"arabic-full", "العربية"},
		{"arabic-short", "العرب"},
		{"ascii", "ASCII2"},
		{"ascii-keycap-bases", "0123#*"},
		{"out-of-range-pua", "\U0010FFFD"},
		{"text-selector-heart", "❤\uFE0E"},
		{"text-selector-smile", "☺\uFE0E"},
		{"fallback-scripts", fallbackText},
	}
	for _, tc := range nonEmojiCases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newCTFS(t)
			if len(fs.emoji) == 0 {
				t.Skip("no system color emoji font registered")
			}
			emoji := fs.emoji[0]
			fs.Layout(tc.text, Style{Size: 16}, LayoutOptions{})
			if emoji.loaded || emoji.face != nil || emoji.ct != nil || emoji.cmap != nil {
				t.Fatalf("%q touched color emoji font %q: loaded=%v face=%v ct=%v cmap=%v",
					tc.text, emoji.family, emoji.loaded, emoji.face != nil, emoji.ct != nil, emoji.cmap != nil)
			}
			if fs.cmaps[fontKey{emoji.path, emoji.index}] != nil {
				t.Fatalf("%q populated fs.cmaps entry for %q", tc.text, emoji.family)
			}
		})
	}

	t.Run("real-emoji-sequences", func(t *testing.T) {
		fs := newCTFS(t)
		if len(fs.emoji) == 0 {
			t.Skip("no system color emoji font registered")
		}
		emoji := fs.emoji[0]
		p := fs.Layout("😀 👍🏽 👨\u200d👩\u200d👧 #️⃣ ☕ ✅", Style{Size: 16}, LayoutOptions{})
		if !emoji.loaded || emoji.face == nil || emoji.ct == nil || emoji.cmap == nil || emoji.cmap.cm == nil {
			t.Fatalf("real emoji did not load color emoji font cleanly: loaded=%v face=%v ct=%v cmap=%v",
				emoji.loaded, emoji.face != nil, emoji.ct != nil, emoji.cmap != nil)
		}
		if !fs.IsColorFace(emoji.id) {
			t.Fatalf("expected %q to report IsColorFace == true", emoji.family)
		}
		usedEmoji := false
		for _, line := range p.Lines {
			for _, g := range line.Glyphs {
				if g.Face == emoji.id {
					usedEmoji = true
				}
			}
		}
		if !usedEmoji {
			t.Fatalf("expected glyphs routed to color emoji face %d (%q)", emoji.id, emoji.family)
		}
	})
}

// TestCoreTextCoverageReadsCmapBeforeLoad checks that unloaded CoreText
// file-backed faces extract cmap tables via readCmap without instantiating
// CTFont/shapingFont, and cleanly fall back on unreadable paths.
func TestCoreTextCoverageReadsCmapBeforeLoad(t *testing.T) {
	fs := newCTFS(t)
	var cand *faceRec
	for _, r := range fs.faces {
		if r.path != "" && !r.loaded && r.color == NoColor {
			if _, err := os.Stat(r.path); err == nil {
				cand = r
				break
			}
		}
	}
	if cand == nil {
		t.Skip("no unloaded CoreText file-backed face found")
	}

	fs.mu.Lock()
	_ = fs.mapsRune(cand, 'A')
	fs.mu.Unlock()

	if cand.cmap == nil || cand.cmap.cm == nil {
		t.Fatalf("expected CoreText face %q (%s#%d) coverage to read cmap", cand.family, cand.path, cand.index)
	}
	if cand.loaded || cand.face != nil || cand.ct != nil {
		t.Fatalf("CoreText coverage must keep %q unloaded: loaded=%v face=%v ct=%v",
			cand.family, cand.loaded, cand.face != nil, cand.ct != nil)
	}

	missing := fs.register(&faceRec{path: filepath.Join(t.TempDir(), "missing-coretext.ttf")})
	fs.mu.Lock()
	cm := fs.coverage(missing)
	fs.mu.Unlock()
	if cm != nil || missing.loaded || missing.err != nil || missing.ct != nil {
		t.Fatalf("missing CoreText file coverage unexpected state: cm=%v loaded=%v err=%v ct=%v",
			cm, missing.loaded, missing.err, missing.ct != nil)
	}
	fs.mu.Lock()
	loaded := fs.load(missing)
	fs.mu.Unlock()
	if loaded != nil || !missing.loaded || missing.err == nil {
		t.Fatalf("missing CoreText load expected clean failure: face=%v loaded=%v err=%v",
			loaded, missing.loaded, missing.err)
	}
}

func BenchmarkCoverageColdSystem(b *testing.B) {
	if !coreTextAvailable() {
		b.Skip("CoreText is not available")
	}
	probe, err := NewFontSystem(Options{System: true})
	if err != nil {
		b.Fatal(err)
	}
	var targetPath string
	var targetIndex int
	for _, r := range probe.faces {
		if r.path != "" && !r.loaded && r.color == NoColor {
			if _, err := os.Stat(r.path); err == nil {
				targetPath, targetIndex = r.path, r.index
				break
			}
		}
	}
	if targetPath == "" {
		b.Skip("no CoreText file-backed face found")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		cm, err := readCmap(targetPath, targetIndex)
		if err != nil || cm == nil {
			b.Fatalf("readCmap(%q, %d) = %v, %v", targetPath, targetIndex, cm, err)
		}
	}
}

func BenchmarkCoverageHotSystem(b *testing.B) {
	if !coreTextAvailable() {
		b.Skip("CoreText is not available")
	}
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		b.Fatal(err)
	}
	var cand *faceRec
	for _, r := range fs.faces {
		if r.path != "" && !r.loaded && r.color == NoColor {
			if _, err := os.Stat(r.path); err == nil {
				cand = r
				break
			}
		}
	}
	if cand == nil {
		b.Skip("no unloaded CoreText file-backed face found")
	}
	if fs.coverage(cand) == nil {
		b.Fatal("nil cmap")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = fs.mapsRune(cand, 'A')
	}
}

// TestCoreTextOutOfRangeGID verifies that glyph IDs exceeding 16-bit CGGlyph
// range (> 0xffff) are rejected cleanly instead of truncating to uint16(gid)
// and measuring/drawing the wrapped glyph.
func TestCoreTextOutOfRangeGID(t *testing.T) {
	fs := newCTFS(t)
	cases := fs.ctCases()
	if len(cases) == 0 {
		t.Skip("no CoreText faces available")
	}
	c := cases[0]
	glyphs := c.glyphs(t)
	if len(glyphs) == 0 {
		t.Fatal("expected at least one glyph")
	}
	valid := glyphs[0]
	if _, ok := c.r.ct.extents(valid); !ok {
		t.Fatalf("expected valid glyph %d to have ink extents", valid)
	}

	for _, bad := range []font.GID{0x10000, 0x10000 + valid, math.MaxUint32} {
		if ext, ok := c.r.ct.extents(bad); ok || ext != (font.GlyphExtents{}) {
			t.Fatalf("extents(%#x) = (%+v, %v), want zero and false", bad, ext, ok)
		}
		if m := c.r.ct.rasterize(bad, 16/c.r.upem, 0, 12, 16, 16, false); m != nil {
			t.Fatalf("rasterize(%#x) returned non-nil mask", bad)
		}
		if m := c.r.ct.rasterizeColor(bad, 16/c.r.upem, 0, 12, 16, 16); m != nil {
			t.Fatalf("rasterizeColor(%#x) returned non-nil image", bad)
		}
		if m, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: c.r.id, Glyph: uint32(bad), Size: 16}); ok || m != nil {
			t.Fatalf("RasterizeGlyph(%#x) = (%v, %v), want nil and false", bad, m, ok)
		}
	}

	if len(fs.emoji) > 0 {
		l := fs.Layout("😀", Style{Size: 32}, LayoutOptions{}).Lines[0].Glyphs
		for _, g := range l {
			if g.Advance > 0 && fs.IsColorFace(g.Face) {
				bad := uint32(0x10000) + g.ID
				if cg, ok := fs.ColorGlyph(g.Face, bad, 32); ok || cg.Image != nil {
					t.Fatalf("ColorGlyph(%#x) = (%+v, %v), want zero and false", bad, cg, ok)
				}
				break
			}
		}
	}
}

func TestMacOSCoreTextDecoupledIndicesAndSystemFonts(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}

	// Null-safe cfDictionary helper check (P2-5).
	if d := cfDictionary([]uintptr{0}, []uintptr{0}); d != 0 {
		cfRelease(d)
		t.Fatal("cfDictionary with zero handle returned non-zero")
	}
	if d := cfDictionary(nil, nil); d != 0 {
		cfRelease(d)
		t.Fatal("empty cfDictionary returned non-zero")
	}

	// Empty path guard in newCTFacePS / otFaceIndex.
	if _, err := newCTFacePS("", 0, "", false, 0, textOpticalSize, false); err == nil {
		t.Fatal("expected error for empty path in newCTFacePS")
	}
	if _, ok := otFaceIndex("", "Helvetica"); ok {
		t.Fatal("expected false for empty path in otFaceIndex")
	}

	// If ThonburiUI.ttc is installed (2 OT faces vs 6 CT descriptors), verify
	// otFaceIndex maps .ThonburiUIWatch-Regular -> OT index 1 and newCTFacePS opens it.
	const thonburi = "/System/Library/Fonts/ThonburiUI.ttc"
	if _, err := os.Stat(thonburi); err == nil {
		idx, ok := otFaceIndex(thonburi, ".ThonburiUIWatch-Regular")
		if !ok || idx != 1 {
			t.Fatalf("otFaceIndex(ThonburiUIWatch-Regular) = (%d, %v), want (1, true)", idx, ok)
		}
		ct, err := newCTFacePS(thonburi, idx, ".ThonburiUIWatch-Regular", true, 400, 17, false)
		if err != nil {
			t.Fatalf("newCTFacePS(ThonburiUIWatch): %v", err)
		}
		ct.close()
	}

	// If Skia.ttf is installed (1 OT face vs 10 CT descriptors, descs[0] is Black),
	// verify resolving "Skia" selects OT index 0 and loads the Regular descriptor.
	const skia = "/System/Library/Fonts/Supplemental/Skia.ttf"
	if _, err := os.Stat(skia); err == nil {
		fs := newCTFS(t)
		p := fs.Layout("Skia", Style{Size: 20, Family: "Skia"}, LayoutOptions{})
		if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 4 {
			t.Fatalf("Skia layout failed: %+v", p.Lines)
		}
		fs.mu.Lock()
		rec := fs.faces[p.Lines[0].Glyphs[0].Face-1]
		fs.mu.Unlock()
		if rec.path != skia || rec.index != 0 || rec.ct == nil {
			t.Fatalf("Skia resolved to unexpected face %+v", rec)
		}
		gotPS := cfString(ctFontCopyPostScriptName(rec.ct.refs.font.Load()))
		if gotPS != "Skia-Regular" {
			t.Fatalf("Skia CTFont PostScript name = %q, want Skia-Regular (not descs[0] Black)", gotPS)
		}
	}
}

func TestCoreTextVariableTTCNamedInstanceAndItalicDecoupling(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}

	// Build a dual-face variable TTC where both faces share the same family
	// stem ("VarDual"):
	//   Face 0 (Upright): base "VarDual-Regular", fvar instance "VarDual-Bold"
	//   Face 1 (Italic):  base "VarDual-Italic",  fvar instance "VarDual-BoldItalic"
	f0 := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "VarDual",
		subfam: "Regular",
		psName: "VarDual-Regular",
		weight: 400,
		extraNames: []struct {
			id  uint16
			str string
		}{
			{257, "Regular"},
			{258, "VarDual-Regular"},
			{259, "Bold"},
			{260, "VarDual-Bold"},
		},
		extraTabs: map[string][]byte{
			"fvar": buildFvarWithNamedInstances(300, 400, 700, []struct {
				nameID uint16
				psID   uint16
				val    float32
			}{
				{257, 1, 350},     // invalid PostScriptNameID (<256 and !=6) must be ignored
				{257, 40000, 380}, // out-of-range PostScriptNameID (>=32768) must be ignored
				{257, 258, 400},
				{259, 260, 700},
			}),
		},
	})
	f1 := cloneSFNTWithOverrides(t, goitalic.TTF, fontOverride{
		name16:   "VarDual",
		subfam:   "Italic",
		psName:   "VarDual-Italic",
		weight:   400,
		fsSel:    1,
		macStyle: 2,
		extraNames: []struct {
			id  uint16
			str string
		}{
			{257, "Italic"},
			{258, "VarDual-Italic"},
			{259, "Bold Italic"},
			{260, "VarDual-BoldItalic"},
		},
		extraTabs: map[string][]byte{
			"fvar": buildFvarWithNamedInstances(300, 400, 700, []struct {
				nameID uint16
				psID   uint16
				val    float32
			}{
				{257, 1, 350},     // invalid PostScriptNameID (<256 and !=6) must be ignored
				{257, 40000, 380}, // out-of-range PostScriptNameID (>=32768) must be ignored
				{257, 258, 400},
				{259, 260, 700},
			}),
		},
	})
	ttc := buildTestTTC(t, f0, f1)
	ttcPath := filepath.Join(t.TempDir(), "vardual.ttc")
	if err := os.WriteFile(ttcPath, ttc, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		faceIndexMu.Lock()
		delete(faceIndex, ttcPath)
		faceIndexMu.Unlock()
	})

	cases := []struct {
		ps   string
		want int
	}{
		{"VarDual-Regular", 0},
		{"VarDual-Bold", 0},
		{"VarDual-Italic", 1},
		{"VarDual-BoldItalic", 1},   // fvar named instance must hit italic Face 1
		{"VarDual-CustomItalic", 1}, // unlisted italic variant must not collapse onto upright Face 0
		{"VarDual-CustomWeight", 0}, // unlisted upright variant stays upright Face 0
	}
	for _, tc := range cases {
		got, ok := otFaceIndex(ttcPath, tc.ps)
		if !ok || got != tc.want {
			t.Fatalf("otFaceIndex(%q) = (%d, %v), want (%d, true)", tc.ps, got, ok, tc.want)
		}
	}
	if info := loadOTFileFaces(ttcPath); func() bool { _, ok := info.byPS["VarDual"]; return ok }() {
		t.Fatalf("out-of-spec fvar PostScriptNameID 1 leaked family name into byPS: %v", info.byPS)
	}

	// Opening Face 1 from both file path and memory bytes must resolve to an Italic CTFont.
	ctFile, err := newCTFacePS(ttcPath, 1, "VarDual-BoldItalic", true, 700, textOpticalSize, false)
	if err != nil {
		t.Fatalf("newCTFacePS(Face 1 BoldItalic): %v", err)
	}
	filePS := cfString(ctFontCopyPostScriptName(ctFile.refs.font.Load()))
	ctFile.close()
	if !isPSItalic(filePS) {
		t.Fatalf("newCTFacePS(Face 1) selected upright descriptor %q", filePS)
	}

	ctMem, err := newCTFaceFromDataPS(ttc, 1, "", true, 700, textOpticalSize, false)
	if err != nil {
		t.Fatalf("newCTFaceFromDataPS(Face 1): %v", err)
	}
	memPS := cfString(ctFontCopyPostScriptName(ctMem.refs.font.Load()))
	ctMem.close()
	if !isPSItalic(memPS) {
		t.Fatalf("newCTFaceFromDataPS(Face 1) selected upright descriptor %q", memPS)
	}

	// Step-2 (altPS) and Step-3 (stem + italic + weight tie-break) fallback slow
	// paths in matchCTDescriptor: pack 4 static faces into a TTC so CoreText emits
	// separate descriptors in order [Thin, Medium, ThinItalic, Regular]. An
	// unlisted upright PS name must pick Regular (score 3) over earlier Thin/Medium,
	// and an unlisted italic PS name must stay on ThinItalic without crossing upright.
	stemThin := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "StemPick",
		subfam: "Thin",
		psName: "StemPick-Thin",
		weight: 250,
	})
	stemBoldItalic := cloneSFNTWithOverrides(t, goitalic.TTF, fontOverride{
		name16:   "StemPick",
		subfam:   "Bold Italic",
		psName:   "StemPick-BoldItalic",
		weight:   700,
		fsSel:    1,
		macStyle: 3,
	})
	stemMed := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "StemPick",
		subfam: "Medium",
		psName: "StemPick-Medium",
		weight: 500,
	})
	stemItalic := cloneSFNTWithOverrides(t, goitalic.TTF, fontOverride{
		name16:   "StemPick",
		subfam:   "Italic",
		psName:   "StemPick-Italic",
		weight:   400,
		fsSel:    1,
		macStyle: 2,
	})
	stemRegular := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: "StemPick",
		subfam: "Regular",
		psName: "StemPick-Regular",
		weight: 400,
	})
	stemTTC := buildTestTTC(t, stemThin, stemBoldItalic, stemMed, stemItalic, stemRegular)
	cfStem := cfDataCreate(0, &stemTTC[0], len(stemTTC))
	if cfStem == 0 {
		t.Fatal("CFDataCreate failed for StemPick")
	}
	defer cfRelease(cfStem)
	descs := ctFontManagerCreateFontDescriptorsFromData(cfStem)
	if descs == 0 {
		t.Fatal("CTFontManagerCreateFontDescriptorsFromData failed for StemPick")
	}
	defer cfRelease(descs)
	dAlt, err := matchCTDescriptor(descs, "StemPick-Unlisted", []string{"", "StemPick-Medium"}, "<stem>", 0)
	if err != nil {
		t.Fatalf("matchCTDescriptor altPS match: %v", err)
	}
	if got := cfString(ctFontDescriptorCopyAttribute(dAlt, ctFontNameAttribute)); got != "StemPick-Medium" {
		t.Fatalf("matchCTDescriptor altPS = %q, want StemPick-Medium", got)
	}
	dUp, err := matchCTDescriptor(descs, "StemPick-Custom", nil, "<stem>", 0)
	if err != nil {
		t.Fatalf("matchCTDescriptor upright fallback: %v", err)
	}
	if got := cfString(ctFontDescriptorCopyAttribute(dUp, ctFontNameAttribute)); got != "StemPick-Regular" {
		t.Fatalf("matchCTDescriptor upright stem fallback = %q, want StemPick-Regular", got)
	}
	dIt, err := matchCTDescriptor(descs, "StemPick-CustomItalic", nil, "<stem>", 0)
	if err != nil {
		t.Fatalf("matchCTDescriptor italic fallback: %v", err)
	}
	if got := cfString(ctFontDescriptorCopyAttribute(dIt, ctFontNameAttribute)); got != "StemPick-Italic" {
		t.Fatalf("matchCTDescriptor italic stem fallback = %q, want StemPick-Italic (higher score than BoldItalic)", got)
	}
}

func TestCoreTextConcurrentCloseRace(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}

	// Verify retained CoreText faces survive FontSystem.Close and release when
	// GlyphRasterizer.Close runs.
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	p := fs.Layout("Hello 中文", Style{Size: 18}, LayoutOptions{})
	ip := fs.Layout("Italic", Style{Size: 18, Italic: true}, LayoutOptions{})
	var keys []scene.GlyphKey
	for _, ln := range append(slices.Clone(p.Lines), ip.Lines...) {
		for _, g := range ln.Glyphs {
			if g.ID != 0 {
				keys = append(keys, scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
			}
		}
	}
	if len(keys) == 0 {
		fs.Close()
		t.Fatal("expected CoreText glyph keys")
	}
	rast := fs.NewGlyphRasterizer()
	type snap struct {
		key  scene.GlyphKey
		mask *image.Alpha
		ox   int
		oy   int
	}
	var snaps []snap
	for _, k := range keys {
		m, ox, oy, ok := rast.RasterizeGlyph(k)
		if ok && m != nil {
			cp := image.NewAlpha(m.Bounds())
			copy(cp.Pix, m.Pix)
			snaps = append(snaps, snap{key: k, mask: cp, ox: ox, oy: oy})
		}
	}
	if len(snaps) == 0 {
		rast.Close()
		fs.Close()
		t.Fatal("expected at least one rasterized CoreText glyph")
	}
	var retained []*ctReleaseRefs
	for _, st := range rast.states {
		if st.ct != nil {
			retained = append(retained, st.ct)
		}
	}
	if len(retained) == 0 {
		rast.Close()
		fs.Close()
		t.Fatal("expected GlyphRasterizer to retain at least one ctReleaseRefs")
	}

	fs.Close()
	for i, ref := range retained {
		if ref.released() {
			rast.Close()
			t.Fatalf("retained ctReleaseRefs[%d] released prematurely by FontSystem.Close", i)
		}
	}
	for _, sn := range snaps {
		m, ox, oy, ok := rast.RasterizeGlyph(sn.key)
		if !ok || m == nil || ox != sn.ox || oy != sn.oy || m.Bounds() != sn.mask.Bounds() || !bytes.Equal(m.Pix, sn.mask.Pix) {
			rast.Close()
			t.Fatalf("retained rasterization mismatch after FontSystem.Close for %+v", sn.key)
		}
	}
	rast.Close()
	rast.Close()
	for i, ref := range retained {
		if !ref.released() || ref.font.Load() != 0 || ref.draw.Load() != 0 {
			t.Fatalf("GlyphRasterizer.Close left ctReleaseRefs[%d] unreleased", i)
		}
	}
	if _, _, _, ok := rast.RasterizeGlyph(snaps[0].key); ok {
		t.Fatal("RasterizeGlyph succeeded after GlyphRasterizer.Close")
	}

	// Verify runtime.AddCleanup releases retained refs if GlyphRasterizer.Close is skipped.
	gcRefs := func() []*ctReleaseRefs {
		gcFS, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		gp := gcFS.Layout("CleanupProbe", Style{Size: 16}, LayoutOptions{})
		gr := gcFS.NewGlyphRasterizer()
		for _, ln := range gp.Lines {
			for _, g := range ln.Glyphs {
				gr.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
			}
		}
		var refs []*ctReleaseRefs
		for _, st := range gr.states {
			if st.ct != nil {
				refs = append(refs, st.ct)
			}
		}
		gcFS.Close()
		return refs
	}()
	if len(gcRefs) == 0 {
		t.Fatal("expected retained refs for GC cleanup check")
	}
	for range 60 {
		runtime.GC()
		runtime.Gosched()
		allDone := true
		for _, ref := range gcRefs {
			if !ref.released() {
				allDone = false
				break
			}
		}
		if allDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for i, ref := range gcRefs {
		if !ref.released() {
			t.Fatalf("runtime.AddCleanup did not release retained ctReleaseRefs[%d]", i)
		}
	}

	// Hammer concurrent GlyphRasterizer.RasterizeGlyph against FontSystem.Close under -race.
	for range 12 {
		rfs, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		rp := rfs.Layout("Race 中文 12345", Style{Size: 16, Weight: WeightBold}, LayoutOptions{})
		var rkeys []scene.GlyphKey
		for _, ln := range rp.Lines {
			for _, g := range ln.Glyphs {
				if g.ID != 0 {
					rkeys = append(rkeys, scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size})
				}
			}
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				rr := rfs.NewGlyphRasterizer()
				defer rr.Close()
				<-start
				for i := range 25 {
					k := rkeys[i%len(rkeys)]
					rr.RasterizeGlyph(k)
				}
			})
		}
		wg.Go(func() {
			<-start
			runtime.Gosched()
			rfs.Close()
		})
		close(start)
		wg.Wait()
		rfs.Close()
	}
}

func TestCoreTextZeroHandleSafetyAndParseFailureClose(t *testing.T) {
	if !coreTextAvailable() {
		t.Skip("CoreText is not available")
	}
	releaseCF(0)
	var out int32
	if cfNumberValue(0, cfNumberSInt32Type, unsafe.Pointer(&out)) {
		t.Fatal("cfNumberValue(0) returned true")
	}
	var c *ctFace
	if c.tryRetain() != nil {
		t.Fatal("nil ctFace.tryRetain returned non-nil")
	}

	// A font accepted by CoreText with a corrupt glyf/hmtx or unreadable path
	// after creating r.ct must close r.ct on fs.parse failure.
	fs := newCTFS(t)
	defer fs.Close()
	// CoreText faces load lazily; shape a run so at least one file-backed face is attached.
	_ = fs.Layout("Hello", Style{Size: 16}, LayoutOptions{})
	var sample *faceRec
	for _, r := range fs.faces {
		if r.ct != nil && r.path != "" && !strings.HasPrefix(r.path, "go:") {
			sample = r
			break
		}
	}
	if sample == nil {
		t.Fatal("no CoreText file-backed face found")
	}
	// Inject a failing cached parse entry for a cloned recKey so load opens r.ct
	// then immediately fails in fs.parse.
	failPath := sample.path
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fk := fontKey{failPath, sample.index}
	orig := fs.fonts[fk]
	fs.fonts[fk] = &parsedFont{shapingErr: os.ErrInvalid}
	defer func() { fs.fonts[fk] = orig }()
	probe := &faceRec{
		family: sample.family,
		psName: sample.psName,
		weight: sample.weight,
		width:  sample.width,
		path:   failPath,
		index:  sample.index,
	}
	if face := fs.load(probe); face != nil {
		t.Fatal("expected load to fail with injected shapingErr")
	}
	if probe.ct != nil || probe.err == nil {
		t.Fatalf("expected failed load to close and clear r.ct: ct=%v err=%v", probe.ct, probe.err)
	}
}
