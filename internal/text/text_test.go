package text

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
	"unsafe"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
	"github.com/linuxsong/ambi/internal/scene"
	"golang.org/x/image/font/gofont/goregular"
)

func newGoFS(t testing.TB) *FontSystem {
	t.Helper()
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func lineTexts(p *Paragraph, s string) []string {
	var out []string
	for _, l := range p.Lines {
		out = append(out, s[l.Start:l.End])
	}
	return out
}

func approx(a, b, tol float32) bool { return float32(math.Abs(float64(a-b))) <= tol }

func TestWidthAndHeightScaleWithSize(t *testing.T) {
	fs := newGoFS(t)
	const s = "Hello, World! The quick brown fox jumps."
	base := fs.Layout(s, Style{Size: 14}, LayoutOptions{})
	n := float32(len(base.Lines[0].Glyphs))
	for _, k := range []float32{1.25, 2} {
		p := fs.Layout(s, Style{Size: 14 * k}, LayoutOptions{})
		// Each advance is rounded to 1/64 px independently at both sizes.
		tol := n*(1+k)*0.5/64 + 1e-3
		if got, want := p.Lines[0].Width, base.Lines[0].Width*k; !approx(got, want, tol) {
			t.Errorf("size %v: width %v, want %v±%v", 14*k, got, want, tol)
		}
		if got, want := p.Height, base.Height*k; !approx(got, want, want*1e-5) {
			t.Errorf("size %v: height %v, want %v", 14*k, got, want)
		}
		if got, want := p.Baseline, base.Baseline*k; !approx(got, want, want*1e-5) {
			t.Errorf("size %v: baseline %v, want %v", 14*k, got, want)
		}
		m0, m := fs.Metrics(Style{Size: 14}), fs.Metrics(Style{Size: 14 * k})
		if !approx(m.Ascent, m0.Ascent*k, 1e-4) || !approx(m.LineHeight, m0.LineHeight*k, 1e-4) {
			t.Errorf("size %v: metrics %+v not %v x %+v", 14*k, m, k, m0)
		}
	}
	// Fractional sizes are not truncated: 17.5 must differ from 17.
	if a, b := fs.Layout(s, Style{Size: 17}, LayoutOptions{}), fs.Layout(s, Style{Size: 17.5}, LayoutOptions{}); a.Width >= b.Width {
		t.Errorf("17px width %v >= 17.5px width %v", a.Width, b.Width)
	}
}

func TestMetrics(t *testing.T) {
	fs := newGoFS(t)
	m := fs.Metrics(Style{Size: 20})
	if m.Ascent <= 0 || m.Descent <= 0 || !approx(m.LineHeight, m.Ascent+m.Descent+m.LineGap, 1e-4) {
		t.Fatalf("bad metrics %+v", m)
	}
	p := fs.Layout("x", Style{Size: 20}, LayoutOptions{})
	if p.LineHeight != m.LineHeight || p.Height != m.LineHeight || p.Baseline != m.LineGap/2+m.Ascent {
		t.Errorf("paragraph %+v does not match metrics %+v", p, m)
	}
	p = fs.Layout("a\nb", Style{Size: 20}, LayoutOptions{LineHeight: 30})
	if p.LineHeight != 30 || p.Height != 60 || !approx(p.Baseline, (30-m.Ascent-m.Descent)/2+m.Ascent, 1e-4) {
		t.Errorf("explicit line height: %+v", p)
	}
}

func TestWrapAtSpaces(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 14}
	const s = "the quick brown fox"
	w := fs.Layout("the quick", st, LayoutOptions{}).Lines[0].Width
	maxW := max(fs.Layout("the quick", st, LayoutOptions{}).Width, fs.Layout("brown fox", st, LayoutOptions{}).Width) + 1
	p := fs.Layout(s, st, LayoutOptions{MaxWidth: maxW, Wrap: true})
	if got, want := lineTexts(p, s), []string{"the quick ", "brown fox"}; !slices.Equal(got, want) {
		t.Fatalf("lines %q, want %q", got, want)
	}
	for i := range p.Lines {
		if !Fits(&p.Lines[i], maxW) {
			t.Errorf("line %d does not fit: %+v", i, p.Lines[i])
		}
	}
	// The hanging space is not part of the width.
	if p.Lines[0].Width != w {
		t.Errorf("first line width %v, want %v", p.Lines[0].Width, w)
	}
	if p.Height != 2*p.LineHeight || p.Width > maxW {
		t.Errorf("paragraph size %vx%v", p.Width, p.Height)
	}
}

func TestLongWordStaysWholeUnlessBreakWords(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 14}
	const s = "a supercalifragilistic word"
	long := fs.Layout("supercalifragilistic", st, LayoutOptions{})
	maxW := long.Width / 3

	p := fs.Layout(s, st, LayoutOptions{MaxWidth: maxW, Wrap: true})
	if got, want := lineTexts(p, s), []string{"a ", "supercalifragilistic ", "word"}; !slices.Equal(got, want) {
		t.Fatalf("lines %q, want %q", got, want)
	}
	if p.Lines[1].Width != long.Lines[0].Width || p.Width <= maxW {
		t.Errorf("overflowing word width %v (paragraph %v), want %v", p.Lines[1].Width, p.Width, long.Lines[0].Width)
	}

	// Min-content: a tiny MaxWidth yields the widest word.
	mc := fs.Layout(s, st, LayoutOptions{MaxWidth: 1, Wrap: true})
	if mc.Width != long.Width {
		t.Errorf("min-content width %v, want %v", mc.Width, long.Width)
	}

	p = fs.Layout(s, st, LayoutOptions{MaxWidth: maxW, Wrap: true, BreakWords: true})
	if len(p.Lines) < 5 || strings.Join(lineTexts(p, s), "") != s {
		t.Fatalf("broken lines %q", lineTexts(p, s))
	}
	for i := range p.Lines {
		if !Fits(&p.Lines[i], maxW) {
			t.Errorf("line %d %q does not fit %v: %+v", i, lineTexts(p, s)[i], maxW, p.Lines[i])
		}
	}
	// Breaking never splits a grapheme: "e\u0301" stays together.
	const comb = "e\u0301e\u0301e\u0301e\u0301"
	p = fs.Layout(comb, st, LayoutOptions{MaxWidth: 1, Wrap: true, BreakWords: true})
	if got := lineTexts(p, comb); len(got) != 4 || got[0] != "e\u0301" {
		t.Errorf("combining lines %q", got)
	}
}

func TestWrapAndEllipsisKeepClusters(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 17}
	for _, s := range []string{"A \u0301WWWW", "क \u093fकिWWWW", "ก \u0e48ก้WWWW"} {
		sh := fs.shape(s, nil, st.normalize())
		if sh.bound[2] {
			t.Fatalf("%q: boundary before combining mark", s)
		}
		for _, opt := range []LayoutOptions{
			{Wrap: true}, {Wrap: true, BreakWords: true},
			{Ellipsis: true}, {Wrap: true, BreakWords: true, MaxLines: 1, Ellipsis: true},
		} {
			for width := float32(1); width <= 90; width++ {
				opt.MaxWidth = width
				p := fs.Layout(s, st, opt)
				for _, l := range p.Lines {
					for _, off := range []int{l.Start, l.End} {
						i, ok := slices.BinarySearch(sh.byteOff, off)
						if !ok || !sh.bound[i] {
							t.Fatalf("%q %+v: illegal break at byte %d", s, opt, off)
						}
					}
				}
				if !opt.Ellipsis && strings.Join(lineTexts(p, s), "") != s {
					t.Fatalf("%q %+v: wrapping lost text", s, opt)
				}
			}
		}
	}
}

func TestRelayoutAtMeasuredWidthIsStable(t *testing.T) {
	fs := newGoFS(t)
	texts := []string{
		"the quick brown fox jumps over the lazy dog",
		"Wrap me, please; I have punctuation, numbers 12345 and a hyphen-ated word.",
		"f j T y fff jjj",
	}
	for _, size := range []float32{14, 17.5, 28} {
		st := Style{Size: size}
		for _, s := range texts {
			for w := float32(20); w < 400; w += 13.37 {
				for _, bw := range []bool{false, true} {
					p := fs.Layout(s, st, LayoutOptions{MaxWidth: w, Wrap: true, BreakWords: bw})
					if p.Width > w {
						// An overflowing word widens the box; at the wider
						// width more text may legitimately share a line.
						continue
					}
					q := fs.Layout(s, st, LayoutOptions{MaxWidth: p.Width, Wrap: true, BreakWords: bw})
					if !slices.Equal(lineTexts(p, s), lineTexts(q, s)) {
						t.Fatalf("size %v width %v: %q relayout at %v gives %q", size, w, lineTexts(p, s), p.Width, lineTexts(q, s))
					}
				}
			}
			// Max-content measurement re-laid out at its own width.
			p := fs.Layout(s, st, LayoutOptions{Wrap: true})
			q := fs.Layout(s, st, LayoutOptions{MaxWidth: p.Width, Wrap: true})
			if len(q.Lines) != 1 {
				t.Errorf("max-content relayout wrapped: %q", lineTexts(q, s))
			}
		}
	}
}

func TestHardLineBreaks(t *testing.T) {
	fs := newGoFS(t)
	const s = "one\ntwo\r\n\nthree\n"
	p := fs.Layout(s, Style{Size: 14}, LayoutOptions{})
	if got, want := lineTexts(p, s), []string{"one", "two", "", "three"}; !slices.Equal(got, want) {
		t.Fatalf("lines %q, want %q", got, want)
	}
	for _, l := range p.Lines {
		for _, g := range l.Glyphs {
			if g.Cluster < l.Start || g.Cluster >= l.End {
				t.Errorf("glyph cluster %d outside line [%d,%d)", g.Cluster, l.Start, l.End)
			}
		}
	}
	p = fs.Layout("", Style{Size: 14}, LayoutOptions{})
	if len(p.Lines) != 1 || p.Height != p.LineHeight || p.Width != 0 {
		t.Errorf("empty paragraph %+v", p)
	}
}

func TestTabsAndControls(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 14}
	sp := fs.Layout(" ", st, LayoutOptions{}).Width
	if got := fs.Layout("\t", st, LayoutOptions{}).Width; got != 4*sp {
		t.Errorf("tab width %v, want %v", got, 4*sp)
	}
	if got := fs.Layout("\x01", st, LayoutOptions{}).Width; got != sp {
		t.Errorf("control width %v, want space %v", got, sp)
	}
}

func ellipsized(l *Line) bool { return l.ellipsis > 0 }

func TestTrackingSkipsZeroAdvanceClusters(t *testing.T) {
	fs := newGoFS(t)
	for _, units := range []int16{-64, 64} {
		trak := buildTestTrakTable()
		binary.BigEndian.PutUint16(trak[32:], uint16(units))
		data := cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
			name16: "Tracked", extraTabs: map[string][]byte{"trak": trak, "STAT": buildTestSTATTable()},
		})
		if _, err := fs.RegisterFont(data); err != nil {
			t.Fatal(err)
		}
		st := Style{Family: "tracked", Size: 32}
		width := func(s string, style Style) float32 {
			return fs.Layout(s, style, LayoutOptions{}).Lines[0].Width
		}
		for _, s := range []string{"A", "A\u200d", "q\u0301"} {
			if d := width(s, st) - width(s, Style{Size: st.Size}); d != float32(units)/64 {
				t.Fatalf("%q: tracking delta %g, want %g", s, d, float32(units)/64)
			}
		}
		for _, c := range "\u200b\u200c\u200d\u200e\u200f\u202a\u202b\u202c\u2060\u2066\u2067\u2069" {
			line := fs.Layout(string(c), st, LayoutOptions{}).Lines[0]
			if line.Width != 0 || len(line.Glyphs) == 0 || line.Glyphs[0].X != 0 {
				t.Errorf("%U with trak %d: got width %g, glyphs %+v", c, units, line.Width, line.Glyphs)
			}
		}
	}
}

func TestEllipsisFits(t *testing.T) {
	fs := newGoFS(t)
	const s = "Truncate this rather long label, please"
	for _, size := range []float32{14, 17.5, 28} {
		st := Style{Size: size}
		full := fs.Layout(s, st, LayoutOptions{})
		prevEnd := 0
		for w := float32(0.25); w < full.Width+4; w += 0.25 {
			p := fs.Layout(s, st, LayoutOptions{MaxWidth: w, Ellipsis: true})
			l := &p.Lines[0]
			if !Fits(l, w) {
				t.Fatalf("size %v width %v: line does not fit: width %v ink %v..%v", size, w, l.Width, l.InkLeft, l.InkRight)
			}
			fitsFull := Fits(&full.Lines[0], w)
			wantEllipsis := !fitsFull && len(l.Glyphs) > 0
			if p.Truncated == fitsFull || ellipsized(l) != wantEllipsis {
				t.Fatalf("size %v width %v: truncated=%v ellipsis=%v but full fits=%v", size, w, p.Truncated, ellipsized(l), fitsFull)
			}
			if l.End < prevEnd {
				t.Fatalf("size %v width %v: visible end went back %d -> %d", size, w, prevEnd, l.End)
			}
			prevEnd = l.End
			if ellipsized(l) {
				last := l.Glyphs[len(l.Glyphs)-1]
				if last.Cluster != l.End || strings.HasSuffix(s[:l.End], " ") {
					t.Fatalf("size %v width %v: ellipsis cluster %d end %d text %q", size, w, last.Cluster, l.End, s[:l.End])
				}
			}
		}
	}
}

func TestMaxLines(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 14}
	const s = "one two three four five six seven eight nine ten"
	maxW := fs.Layout("one two three", st, LayoutOptions{}).Width

	p := fs.Layout(s, st, LayoutOptions{MaxWidth: maxW, Wrap: true, MaxLines: 2})
	if len(p.Lines) != 2 || !p.Truncated || ellipsized(&p.Lines[1]) {
		t.Fatalf("clamped without ellipsis: %q truncated=%v", lineTexts(p, s), p.Truncated)
	}
	p = fs.Layout(s, st, LayoutOptions{MaxWidth: maxW, Wrap: true, MaxLines: 2, Ellipsis: true})
	if len(p.Lines) != 2 || !p.Truncated || !ellipsized(&p.Lines[1]) || ellipsized(&p.Lines[0]) {
		t.Fatalf("clamped with ellipsis: %q truncated=%v", lineTexts(p, s), p.Truncated)
	}
	for i := range p.Lines {
		if !Fits(&p.Lines[i], maxW) {
			t.Errorf("line %d does not fit", i)
		}
	}
	if p.Height != 2*p.LineHeight {
		t.Errorf("height %v", p.Height)
	}
	// Exactly MaxLines lines: nothing is truncated.
	p = fs.Layout("a\nb", st, LayoutOptions{MaxLines: 2, Ellipsis: true})
	if p.Truncated || ellipsized(&p.Lines[1]) {
		t.Errorf("exact fit truncated: %+v", p)
	}
	// Unbounded width: the ellipsis is appended to the kept line.
	p = fs.Layout("a\nb\nc", st, LayoutOptions{MaxLines: 2, Ellipsis: true})
	if got := lineTexts(p, "a\nb\nc"); !slices.Equal(got, []string{"a", "b"}) || !ellipsized(&p.Lines[1]) {
		t.Errorf("lines %q", got)
	}
	// Without Wrap, overflowing hard lines are cut individually.
	const two = "a fairly long first line\nshort"
	p = fs.Layout(two, st, LayoutOptions{MaxWidth: 60, Ellipsis: true})
	if len(p.Lines) != 2 || !ellipsized(&p.Lines[0]) || ellipsized(&p.Lines[1]) || !Fits(&p.Lines[0], 60) {
		t.Errorf("nowrap lines %q", lineTexts(p, two))
	}
	// A width too small even for "…" yields an empty line that still fits.
	p = fs.Layout("abc", st, LayoutOptions{MaxWidth: 0.5, Ellipsis: true})
	if len(p.Lines[0].Glyphs) != 0 || !p.Truncated || !Fits(&p.Lines[0], 0.5) {
		t.Errorf("tiny width line %+v", p.Lines[0])
	}
}

// indexAt returns the byte index of the caret nearest to x on l.
func indexAt(l *Line, x float32) int {
	i, _ := l.IndexAtX(x)
	return i
}

func TestCaretRoundTrip(t *testing.T) {
	fs := newGoFS(t)
	for _, s := range []string{"Héllo, e\u0301 x\tz", "", "ab  "} {
		for _, size := range []float32{14, 17.5} {
			l := &fs.Layout(s, Style{Size: size}, LayoutOptions{}).Lines[0]
			prev := float32(-1)
			for _, b := range GraphemeBoundaries(s) {
				x := l.CaretX(b)
				if x <= prev && b > 0 {
					t.Errorf("%q: caret x not increasing at %d: %v <= %v", s, b, x, prev)
				}
				prev = x
				if got := indexAt(l, x); got != b {
					t.Errorf("%q: IndexAtX(CaretX(%d)=%v) = %d", s, b, x, got)
				}
			}
			if l.CaretX(len(s)) != l.Width || l.CaretX(0) != 0 {
				t.Errorf("%q: caret ends %v %v, width %v", s, l.CaretX(0), l.CaretX(len(s)), l.Width)
			}
		}
	}
	l := &fs.Layout("e\u0301x", Style{Size: 14}, LayoutOptions{}).Lines[0]
	if l.CaretX(1) != 0 || l.CaretX(3) == 0 {
		t.Errorf("caret inside combining cluster: %v, after: %v", l.CaretX(1), l.CaretX(3))
	}
	if got := indexAt(l, -10); got != 0 {
		t.Errorf("IndexAtX(-10) = %d", got)
	}
	if got := indexAt(l, 1000); got != 4 {
		t.Errorf("IndexAtX(1000) = %d", got)
	}
	// Truncated lines map positions up to the visible end only.
	p := fs.Layout("abcdefghijkl", Style{Size: 14}, LayoutOptions{MaxWidth: 40, Ellipsis: true})
	l = &p.Lines[0]
	if got := indexAt(l, 1000); got != l.End {
		t.Errorf("truncated IndexAtX = %d, want %d", got, l.End)
	}
	if ex := l.Glyphs[len(l.Glyphs)-1].X; l.CaretX(l.End) != ex {
		t.Errorf("caret at visible end %v, ellipsis at %v", l.CaretX(l.End), ex)
	}
}

func TestGraphemeHelpers(t *testing.T) {
	cases := []struct {
		s     string
		bound []int
	}{
		{"e\u0301a", []int{0, 3, 4}},
		{"a\r\nb", []int{0, 1, 3, 4}},
		{"\U0001F468\u200D\U0001F469\u200D\U0001F467x", []int{0, 18, 19}},
		{"\U0001F1FA\U0001F1F8\U0001F1EC\U0001F1E7", []int{0, 8, 16}},
		{"中文", []int{0, 3, 6}},
		{"", []int{0}},
	}
	for _, c := range cases {
		if got := GraphemeBoundaries(c.s); !slices.Equal(got, c.bound) {
			t.Errorf("%q: bounds %v, want %v", c.s, got, c.bound)
		}
		for i := -1; i <= len(c.s)+1; i++ {
			next, prev := len(c.s), 0
			for _, b := range c.bound {
				if b > i {
					next = b
					break
				}
			}
			for _, b := range c.bound {
				if b < i {
					prev = b
				}
			}
			if got := NextGrapheme(c.s, i); got != next {
				t.Errorf("NextGrapheme(%q, %d) = %d, want %d", c.s, i, got, next)
			}
			if got := PrevGrapheme(c.s, i); got != prev {
				t.Errorf("PrevGrapheme(%q, %d) = %d, want %d", c.s, i, got, prev)
			}
		}
	}
}

func TestCombiningMarkIsOneCluster(t *testing.T) {
	fs := newGoFS(t)
	// Go fonts lack U+0301; HarfBuzz composes e+U+0301 into é.
	l := fs.Layout("e\u0301", Style{Size: 14}, LayoutOptions{}).Lines[0]
	pre := fs.Layout("é", Style{Size: 14}, LayoutOptions{}).Lines[0]
	if len(l.Glyphs) != 1 || l.Glyphs[0].ID != pre.Glyphs[0].ID || l.Width != pre.Width {
		t.Errorf("decomposed %+v, precomposed %+v", l.Glyphs, pre.Glyphs)
	}
}

func TestRasterize(t *testing.T) {
	fs := newGoFS(t)
	for _, size := range []float32{14, 17.5, 28} {
		g := fs.Layout("A", Style{Size: size}, LayoutOptions{}).Lines[0].Glyphs[0]
		mask, ox, oy, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size})
		if !ok || mask == nil {
			t.Fatalf("size %v: no mask for A", size)
		}
		ink := 0
		for _, a := range mask.Pix {
			if a > 0 {
				ink++
			}
		}
		b := mask.Bounds()
		if ink == 0 || oy >= 0 || -oy > int(size) || ox < -1 || b.Dx() > int(size) {
			t.Errorf("size %v: mask %v ink %d offset (%d,%d)", size, b, ink, ox, oy)
		}
	}
	sp := fs.Layout(" ", Style{Size: 14}, LayoutOptions{}).Lines[0].Glyphs[0]
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: sp.Face, Glyph: sp.ID, Size: 14}); ok {
		t.Error("space produced a mask")
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: 0, Glyph: 1, Size: 14}); ok {
		t.Error("invalid face produced a mask")
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: 9999, Glyph: 1, Size: 14}); ok {
		t.Error("unknown face produced a mask")
	}
}

func TestMixedOutlineInk(t *testing.T) {
	fs := newGoFS(t)
	for _, kind := range []string{"bitmap", "svg"} {
		names, err := fs.RegisterFont(buildTestSFNT(mixedOutlineTables(t, kind)))
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []float32{12, 17, 48} {
			ref := fs.Layout("A", Style{Size: size}, LayoutOptions{}).Lines[0]
			line := fs.Layout("A", Style{Size: size, Family: FormatFamilies(names...)}, LayoutOptions{}).Lines[0]
			g := line.Glyphs[0]
			if g.Face == ref.Glyphs[0].Face || fs.ColorFormat(g.Face) != NoColor ||
				line.Width != ref.Width || line.InkLeft != ref.InkLeft || line.InkRight != ref.InkRight {
				t.Fatalf("%s at %g: wrong face or ink bounds: %+v", kind, size, line)
			}
			for sub := range uint8(scene.SubpixelPhases) {
				mask, x, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size, SubX: sub})
				if !ok || len(bytes.Trim(mask.Pix, "\x00")) == 0 ||
					float32(x)+0.5 < line.InkLeft || float32(x+mask.Rect.Dx())-0.5 > line.InkRight+float32(sub)/scene.SubpixelPhases {
					t.Fatalf("%s at %g phase %d: empty or clipped ink", kind, size, sub)
				}
			}
		}
	}
}

// TestInkBoundsRaster checks that every mask, placed at its glyph position
// rounded to whole pixels, lies inside the line's ink extent.
func TestInkBoundsRaster(t *testing.T) {
	fs := newGoFS(t)
	for _, size := range []float32{14, 17.5, 21, 28} {
		st := Style{Size: size}
		for _, s := range []string{"fjord Typewriter WAV ʃ 1/7", "Wy.", "jumps!"} {
			l := fs.Layout(s, st, LayoutOptions{}).Lines[0]
			for _, g := range l.Glyphs {
				mask, ox, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size})
				if !ok {
					continue
				}
				for _, x := range []float32{g.X, float32(math.Round(float64(g.X)))} {
					left, right := x+float32(ox), x+float32(ox+mask.Bounds().Dx())
					if left < l.InkLeft || right > l.InkRight {
						t.Errorf("size %v %q: glyph %d mask [%v,%v] outside ink [%v,%v]", size, s, g.ID, left, right, l.InkLeft, l.InkRight)
					}
				}
			}
		}
	}
}

// TestGlyphBounds checks that GlyphLeft and GlyphRight are the extremes of
// the glyph origins and ends, also with tabs and an ellipsis.
func TestGlyphBounds(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 14}
	for _, c := range []struct {
		s   string
		opt LayoutOptions
	}{
		{"plain words", LayoutOptions{}},
		{"tab\tat end\t", LayoutOptions{}},
		{"wrapped with hanging spaces     and more", LayoutOptions{MaxWidth: 60, Wrap: true}},
		{"cut with an ellipsis here", LayoutOptions{MaxWidth: 50, Ellipsis: true}},
		{"", LayoutOptions{}},
	} {
		for i, l := range fs.Layout(c.s, st, c.opt).Lines {
			if len(l.Glyphs) == 0 {
				if l.GlyphLeft != 0 || l.GlyphRight != 0 {
					t.Errorf("%q line %d: no glyphs, bounds %v..%v", c.s, i, l.GlyphLeft, l.GlyphRight)
				}
				continue
			}
			lo, hi := float32(math.Inf(1)), float32(math.Inf(-1))
			for _, g := range l.Glyphs {
				lo, hi = min(lo, g.X), max(hi, g.X, g.X+g.Advance)
			}
			if l.GlyphLeft != lo || l.GlyphRight != hi {
				t.Errorf("%q line %d: bounds %v..%v, glyphs %v..%v", c.s, i, l.GlyphLeft, l.GlyphRight, lo, hi)
			}
		}
	}
}

func TestLayoutCache(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 14}
	opt := LayoutOptions{MaxWidth: 100, Wrap: true}
	p := fs.Layout("cached text", st, opt)
	if q := fs.Layout("cached text", st, opt); q != p {
		t.Error("cache miss for identical input")
	}
	// Sizes equal at 1/64 px precision share an entry; weight 0 is regular.
	if q := fs.Layout("cached text", Style{Size: 14.000001, Weight: 400}, opt); q != p {
		t.Error("normalized style missed the cache")
	}
	if q := fs.Layout("cached text", st, LayoutOptions{MaxWidth: 101, Wrap: true}); q == p {
		t.Error("different options returned the same paragraph")
	}
	if q := fs.Layout("cached text", Style{Size: 14, Weight: WeightBold}, opt); runtime.GOOS == "js" {
		// js/wasm synthesizes bold while keeping shaping advances unchanged.
		qFace := q.Lines[0].Glyphs[0].Face
		pFace := p.Lines[0].Glyphs[0].Face
		qRec := testFaceByID(fs, qFace)
		if q == p || qFace == pFace || qRec == nil || !qRec.syntheticBold {
			t.Errorf("bold paragraph face %d (%+v) vs regular face %d", qFace, qRec, pFace)
		}
	} else if q == p || q.Width <= p.Width {
		t.Errorf("bold paragraph %v vs regular %v", q.Width, p.Width)
	}
	if q := fs.Layout("cached text", Style{Size: 14, Mono: true}, opt); q.Lines[0].Glyphs[0].Face == p.Lines[0].Glyphs[0].Face {
		t.Error("mono style used the sans face")
	}
	for i := 0; i < layoutCacheSize+10; i++ {
		fs.Layout(strings.Repeat("x", i%50)+string(rune('a'+i%26)), st, LayoutOptions{MaxWidth: float32(i)})
	}
	if fs.layouts.len() != layoutCacheSize || fs.shapes.len() > shapeCacheSize {
		t.Errorf("cache sizes %d %d", fs.layouts.len(), fs.shapes.len())
	}
}

func TestLayoutCacheOwnsSubstring(t *testing.T) {
	for _, runs := range [][]Run{nil, {{End: 5, Weight: WeightBold}}} {
		fs := newGoFS(t)
		st := Style{Size: 14}
		doc := strings.Repeat("example ", 1<<18)
		s := doc[8:15]
		p := fs.LayoutRuns(s, runs, st, LayoutOptions{})
		owned := unsafe.StringData(p.Lines[0].src)
		if owned == unsafe.StringData(s) || p.Lines[0].src != s {
			t.Fatal("line did not retain a compact copy")
		}
		// A new width misses the layout cache but reuses the shaped text.
		q := fs.LayoutRuns(doc[16:23], runs, st, LayoutOptions{MaxWidth: 200})
		if p == q || fs.ShapeCalls() != 1 || unsafe.StringData(q.Lines[0].src) != owned {
			t.Fatal("rewrap did not share the compact source")
		}
		for k := range fs.layouts.m {
			if unsafe.StringData(k.s) != owned {
				t.Fatal("layout key retained the original document")
			}
		}
		for k := range fs.shapes.m {
			sh, _ := fs.shapes.get(k)
			if unsafe.StringData(k.s) != owned || unsafe.StringData(sh.src) != owned {
				t.Fatal("shape key or value retained the original document")
			}
		}
		if n := testing.AllocsPerRun(50, func() { fs.LayoutRuns(s, runs, st, LayoutOptions{}) }); n != 0 {
			t.Fatalf("layout hit allocated %v times", n)
		}
	}
}

func TestLRUKeepsFrameWorkingSet(t *testing.T) {
	c := newLRU[int, int](4, 10, 2)
	c.advance()
	for i := 0; i < 8; i++ { // one frame using more than the capacity
		c.put(i, i)
	}
	c.advance()
	for i := 0; i < 8; i++ {
		if _, ok := c.get(i); !ok {
			t.Fatalf("entry %d of the last frame was evicted", i)
		}
	}
	for i := 8; i < 20; i++ { // the hard limit still applies
		c.put(i, i)
	}
	if c.len() != 10 {
		t.Fatalf("len %d over the hard limit", c.len())
	}
	c.advance()
	c.get(19)
	c.advance() // the rest went unused for keep frames
	if c.len() != 4 {
		t.Fatalf("len %d after stale entries aged out", c.len())
	}
	if _, ok := c.get(19); !ok {
		t.Fatal("most recent entry dropped")
	}
}

func TestMissingGlyphsUsePrimaryFace(t *testing.T) {
	fs := newGoFS(t)
	p := fs.Layout("a中b", Style{Size: 14}, LayoutOptions{})
	gs := p.Lines[0].Glyphs
	if len(gs) != 3 || gs[0].Face != gs[1].Face || gs[1].ID != 0 || gs[1].Advance <= 0 {
		t.Errorf("glyphs %+v", gs)
	}
	if gs[1].Cluster != 1 || gs[2].Cluster != 4 {
		t.Errorf("clusters %d %d", gs[1].Cluster, gs[2].Cluster)
	}
}

func TestConcurrentUse(t *testing.T) {
	fs := newGoFS(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				p := fs.Layout("concurrent text "+string(rune('a'+j%26)), Style{Size: 14 + float32(i)}, LayoutOptions{MaxWidth: 60, Wrap: true})
				g := p.Lines[0].Glyphs[0]
				fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 14 + float32(i)})
			}
		}(i)
	}
	wg.Wait()
}

func BenchmarkLayoutHit(b *testing.B) {
	fs := newGoFS(b)
	st := Style{Size: 17.5}
	opt := LayoutOptions{MaxWidth: 200, Wrap: true, Ellipsis: true, MaxLines: 2}
	const s = "2026-11-10 12:00:00 INFO request handled in 12ms path=/api/v1/items"
	fs.Layout(s, st, opt)
	b.ReportAllocs()
	for b.Loop() {
		fs.Layout(s, st, opt)
	}
}

func BenchmarkLayoutMiss(b *testing.B) {
	fs := newGoFS(b)
	st := Style{Size: 17.5}.normalize()
	opt := LayoutOptions{MaxWidth: 200, Wrap: true, Ellipsis: true, MaxLines: 2}
	const s = "2026-11-10 12:00:00 INFO request handled in 12ms path=/api/v1/items"
	b.ReportAllocs()
	for b.Loop() {
		// Bypass both caches: shape and lay out from scratch.
		fs.mu.Lock()
		fs.layoutShaped(fs.shape(s, nil, st), st, opt)
		fs.mu.Unlock()
	}
}

func BenchmarkLayoutRewrap(b *testing.B) {
	fs := newGoFS(b)
	st := Style{Size: 17.5}.normalize()
	const s = "2026-11-10 12:00:00 INFO request handled in 12ms path=/api/v1/items"
	b.ReportAllocs()
	w := float32(0)
	for b.Loop() {
		// Shaping cache hit, layout miss (a new available width).
		w = float32(int(w+7) % 400)
		fs.mu.Lock()
		fs.layoutShaped(fs.shapeCached(s, st), st, LayoutOptions{MaxWidth: w + 50, Wrap: true})
		fs.mu.Unlock()
	}
}

// BenchmarkLayoutParagraphs lays out 60 short log lines, each a
// paragraph, from scratch (miss), with the shaping cached (rewrap) and from
// the layout cache (hit): dense short paragraphs, each shaped on its own
// since D3483.
func BenchmarkLayoutParagraphs(b *testing.B) {
	var lines []string
	for i := range 60 {
		lines = append(lines, fmt.Sprintf("2026-11-10 12:00:%02d INFO request handled in %dms path=/api/v1/items/%d", i, 3+i%17, i*7))
	}
	s := strings.Join(lines, "\n")
	system, err := NewFontSystem(Options{System: true, Languages: []string{"zh-Hans"}})
	if err != nil {
		b.Fatal(err)
	}
	for _, c := range []struct {
		name string
		fs   *FontSystem
		st   Style
	}{
		{"go", newGoFS(b), Style{Size: 17.5}.normalize()},
		{"system", system, Style{Size: 26, Scale: 2}.normalize()},
	} {
		fs, st := c.fs, c.st
		opt := LayoutOptions{MaxWidth: 1200, Wrap: true}
		b.Run(c.name+"/miss", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				fs.mu.Lock()
				fs.layoutShaped(fs.shape(s, nil, st), st, opt)
				fs.mu.Unlock()
			}
		})
		b.Run(c.name+"/rewrap", func(b *testing.B) {
			b.ReportAllocs()
			w := float32(0)
			for b.Loop() {
				w = float32(int(w+37) % 600)
				fs.mu.Lock()
				fs.layoutShaped(fs.shapeCached(s, st), st, LayoutOptions{MaxWidth: w + 600, Wrap: true})
				fs.mu.Unlock()
			}
		})
		b.Run(c.name+"/hit", func(b *testing.B) {
			fs.Layout(s, st, opt)
			b.ReportAllocs()
			for b.Loop() {
				fs.Layout(s, st, opt)
			}
		})
	}
}

// The ink cache keeps each glyph's entry, with or without ink, across page
// boundaries, and ignores glyph IDs above 16 bits.
func TestInkCachePages(t *testing.T) {
	var c inkCache
	ext := func(g font.GID) font.GlyphExtents {
		return font.GlyphExtents{XBearing: float32(g), Width: 1, Height: -1}
	}
	set := []font.GID{0, 255, 256, 4097, 0xffff}
	for _, g := range set {
		c.set(g, ext(g), g != 256)
	}
	for _, g := range set {
		if e := c.get(g); e == nil || e.ext != ext(g) || e.ok != (g != 256) {
			t.Errorf("glyph %d: got %+v", g, e)
		}
	}
	c.set(0x10000, ext(0), true)
	for _, g := range []font.GID{1, 254, 257, 4096, 0xfffe, 0x10000} {
		if e := c.get(g); e != nil {
			t.Errorf("glyph %d: cached %+v", g, e)
		}
	}
	if len(c.pages) != 256 {
		t.Errorf("%d pages", len(c.pages))
	}
}

// BenchmarkLayoutMissSystem is BenchmarkLayoutMiss with the platform fonts
// (CoreText on macOS) at 13 pt and 2x: new text in glyphs seen before.
func BenchmarkLayoutMissSystem(b *testing.B) {
	fs, err := NewFontSystem(Options{System: true, Languages: []string{"zh-Hans"}})
	if err != nil {
		b.Fatal(err)
	}
	st := Style{Size: 26, Scale: 2}.normalize()
	for _, c := range []struct {
		name string
		s    string
		opt  LayoutOptions
	}{
		{"label", "Settings", LayoutOptions{}},
		{"price", "12345.67", LayoutOptions{}},
		{"log", "2026-11-10 12:00:00 INFO request handled in 12ms path=/api/v1/items", LayoutOptions{}},
		{"zh", "保留节点树让不变的子树在重建时直接复用，只有改动的部分重新排版和绘制。", LayoutOptions{}},
		{"para", strings.Repeat("The quick brown fox jumps over the lazy dog, then naps by the river. ", 8), LayoutOptions{MaxWidth: 1200, Wrap: true}},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				fs.mu.Lock()
				fs.layoutShaped(fs.shape(c.s, nil, st), st, c.opt)
				fs.mu.Unlock()
			}
		})
	}
}

func sceneKey(g Glyph, size float32) scene.GlyphKey {
	return scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size}
}

// maskCentroid is the coverage-weighted mean x of the mask pixel centers in
// pen coordinates (offsetX applied) and the total coverage.
func maskCentroid(mask *image.Alpha, ox int) (cx, total float64) {
	b := mask.Bounds()
	var sum float64
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a := float64(mask.AlphaAt(x, y).A)
			sum += a * (float64(x-b.Min.X+ox) + 0.5)
			total += a
		}
	}
	return sum / total, total
}

func TestRasterizeSubpixelPhases(t *testing.T) {
	fs := newGoFS(t)
	for _, size := range []float32{11, 14, 17.5, 28} {
		var mean [scene.SubpixelPhases]float64
		n := 0
		for _, r := range "AoWʃ&gaeHxsBRmlit1" {
			g := fs.Layout(string(r), Style{Size: size}, LayoutOptions{}).Lines[0].Glyphs[0]
			k := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size}
			m0, ox0, oy0, ok := fs.RasterizeGlyph(k)
			if !ok {
				t.Fatalf("size %v %q: no mask", size, r)
			}
			c0, total0 := maskCentroid(m0, ox0)
			n++
			for sub := uint8(1); sub < scene.SubpixelPhases; sub++ {
				k.SubX = sub
				m, ox, oy, ok := fs.RasterizeGlyph(k)
				if !ok {
					t.Fatalf("size %v %q phase %d: no mask", size, r, sub)
				}
				if oy != oy0 || m.Bounds().Dy() != m0.Bounds().Dy() {
					t.Errorf("size %v %q phase %d: vertical placement (%d,%d), phase 0 (%d,%d)",
						size, r, sub, oy, m.Bounds().Dy(), oy0, m0.Bounds().Dy())
				}
				// The shifted ink may cross one more or one fewer pixel edge.
				if d := m.Bounds().Dx() - m0.Bounds().Dx(); d < -1 || d > 1 {
					t.Errorf("size %v %q phase %d: width %d, phase 0 width %d", size, r, sub, m.Bounds().Dx(), m0.Bounds().Dx())
				}
				c, total := maskCentroid(m, ox)
				if math.Abs(total/total0-1) > 0.01 {
					t.Errorf("size %v %q phase %d: coverage %v, phase 0 %v", size, r, sub, total, total0)
				}
				// Pixel-center centroids of box-filtered coverage are not exactly
				// shift-equivariant: thin stems at small sizes deviate by up to
				// about 1/(8*stem width) px. Large glyphs track the shift closely.
				want, tol := float64(sub)/4, 0.2
				if size >= 28 {
					tol = 0.06
				}
				if d := c - c0 - want; math.Abs(d) > tol {
					t.Errorf("size %v %q phase %d: centroid moved %.3f px, want %.2f±%v", size, r, sub, c-c0, want, tol)
				}
				mean[sub] += c - c0
			}
		}
		// Averaged over glyphs, each phase moves the ink by a quarter pixel.
		for sub := 1; sub < scene.SubpixelPhases; sub++ {
			if got, want := mean[sub]/float64(n), float64(sub)/4; math.Abs(got-want) > 0.035 {
				t.Errorf("size %v phase %d: mean centroid shift %.3f px, want %.2f", size, sub, got, want)
			}
		}
	}
}

// TestRasterizePhaseZeroUnshifted checks that phase 0 and out-of-range phases
// wrap onto the same mask, so whole-pixel positions keep their rendering.
func TestRasterizePhaseZeroUnshifted(t *testing.T) {
	fs := newGoFS(t)
	g := fs.Layout("g", Style{Size: 15.25}, LayoutOptions{}).Lines[0].Glyphs[0]
	k := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 15.25}
	m0, ox0, oy0, _ := fs.RasterizeGlyph(k)
	k.SubX = scene.SubpixelPhases
	m, ox, oy, _ := fs.RasterizeGlyph(k)
	if ox != ox0 || oy != oy0 || m.Rect != m0.Rect || !slices.Equal(m.Pix, m0.Pix) {
		t.Error("phase SubpixelPhases differs from phase 0")
	}
	k.SubX = 2
	if m2, _, _, _ := fs.RasterizeGlyph(k); slices.Equal(m2.Pix, m0.Pix) {
		t.Error("phase 2 equals phase 0")
	}
}

// TestInkBoundsSubpixel checks that masks placed the way the renderer places
// them (scene.SnapGlyphX) keep every pixel center at least 1/8 px inside the
// line's ink extent, for line origins anywhere within a pixel.
func TestInkBoundsSubpixel(t *testing.T) {
	fs := newGoFS(t)
	for _, size := range []float32{14, 17.5, 21} {
		for _, s := range []string{"fjord Typewriter WAV ʃ 1/7", "Wy.", "jumps!"} {
			l := fs.Layout(s, Style{Size: size}, LayoutOptions{}).Lines[0]
			for _, origin := range []float32{0, 0.1, 0.3, 0.55, 0.8, 0.95} {
				for _, g := range l.Glyphs {
					whole, sub := scene.SnapGlyphX(origin + g.X)
					mask, ox, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size, SubX: sub})
					if !ok {
						continue
					}
					first := whole + float32(ox) + 0.5 // pixel centers
					last := first + float32(mask.Bounds().Dx()-1)
					lo, hi := origin+l.InkLeft+0.125-1e-3, origin+l.InkRight-0.125+1e-3
					if first < lo || last > hi {
						t.Errorf("size %v %q origin %v: glyph %d phase %d centers [%v,%v] outside [%v,%v]",
							size, s, origin, g.ID, sub, first, last, lo, hi)
					}
				}
			}
		}
	}
}

func TestLayoutRuns(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatal(err)
	}
	s := "plain bold code tail"
	runs := []Run{{End: 6}, {End: 11, Weight: WeightBold}, {End: 16, Mono: true}}
	p := fs.LayoutRuns(s, runs, Style{Size: 20}, LayoutOptions{})
	if len(p.Lines) != 1 {
		t.Fatalf("lines %d", len(p.Lines))
	}
	faces := map[int]uint32{}
	for _, g := range p.Lines[0].Glyphs {
		want := 3
		switch {
		case g.Cluster < 6:
			want = 0
		case g.Cluster < 11:
			want = 1
		case g.Cluster < 16:
			want = 2
		}
		if g.Run != want {
			t.Fatalf("glyph at %d in run %d, want %d", g.Cluster, g.Run, want)
		}
		faces[g.Run] = g.Face
	}
	if faces[0] == faces[1] || faces[0] == faces[2] || faces[0] != faces[3] {
		t.Fatalf("faces per run %v: bold and mono runs need their own faces", faces)
	}
	plain := fs.Layout(s, Style{Size: 20}, LayoutOptions{})
	if p.Width == plain.Width {
		t.Fatal("styled runs measure like plain text")
	}
	// Wrapping works across runs, and the cache keeps run sets apart.
	w := fs.LayoutRuns(s, runs, Style{Size: 20}, LayoutOptions{Wrap: true, MaxWidth: p.Width / 2})
	if len(w.Lines) < 2 {
		t.Fatalf("no wrap: %d lines", len(w.Lines))
	}
	if q := fs.LayoutRuns(s, runs[:1], Style{Size: 20}, LayoutOptions{}); q == p || q.Lines[0].Glyphs[7].Run != 1 {
		t.Fatal("different runs share a cached layout")
	}
}

// The ellipsis of a truncated rich line is in the base style, not in the
// first run's (which may be colored or underlined).
func TestLayoutRunsEllipsisIsBaseStyle(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatal(err)
	}
	s := "first run then a much longer second run of text"
	runs := []Run{{End: 10, Weight: WeightBold}, {End: len(s)}}
	p := fs.LayoutRuns(s, runs, Style{Size: 20}, LayoutOptions{MaxWidth: 150, Ellipsis: true})
	if len(p.Lines) != 1 || !p.Truncated {
		t.Fatalf("lines %d truncated %v", len(p.Lines), p.Truncated)
	}
	gs := p.Lines[0].Glyphs
	if last := gs[len(gs)-1]; last.Run != len(runs) {
		t.Fatalf("ellipsis glyph in run %d, want the base style %d", last.Run, len(runs))
	}
}

// goRegularTable returns a table of the Go Regular font.
func goRegularTable(t *testing.T) func(tag ot.Tag) []byte {
	t.Helper()
	dir, err := readTableDir(bytes.NewReader(goregular.TTF), -1)
	if err != nil {
		t.Fatal(err)
	}
	return func(tag ot.Tag) []byte {
		if r, ok := dir[tag.String()]; ok {
			return goregular.TTF[r.offset : r.offset+r.length]
		}
		return nil
	}
}

// shapeCompare shapes text with the full Go Regular face and with a face of
// ft, and reports differing glyphs.
func shapeCompare(t *testing.T, ft *font.Font, text string) (bare *faceRec) {
	t.Helper()
	fs := newGoFS(t)
	full := fs.goSans[0]
	bare = &faceRec{face: font.NewFace(ft), upem: full.upem, loaded: true}
	runes := []rune(text)
	shape := func(rec *faceRec) ([]harfbuzz.GlyphInfo, []harfbuzz.GlyphPosition) {
		info, pos := fs.shapeRun(runes, run{end: len(runes), ctxEnd: len(runes), face: rec, script: language.Latin}, "")
		return slices.Clone(info), slices.Clone(pos)
	}
	wantInfo, wantPos := shape(full)
	info, pos := shape(bare)
	if len(info) != len(wantInfo) {
		t.Fatalf("%d glyphs, want %d", len(info), len(wantInfo))
	}
	for i := range info {
		if info[i].Glyph != wantInfo[i].Glyph || info[i].Cluster != wantInfo[i].Cluster || pos[i] != wantPos[i] {
			t.Errorf("glyph %d: %d %+v, want %d %+v", i, info[i].Glyph, pos[i], wantInfo[i].Glyph, wantPos[i])
		}
	}
	return bare
}

// Shaping takes advances from the metrics tables, not from the outlines: a
// font made of the shaping tables only (as copied from CoreText, ADR-005)
// shapes text without marks exactly like the full font.
func TestShapeWithoutOutlines(t *testing.T) {
	ft, err := buildShapingFont(goRegularTable(t), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	bare := shapeCompare(t, ft, "Hello, World! office AVATAR fi 0123 é")
	g, _ := bare.face.NominalGlyph('H')
	if _, ok := bare.face.GlyphExtents(g); ok {
		t.Error("the font has outlines")
	}
}

// Fonts without GPOS (Go Regular, SF Mono) keep their outlines in the shaping
// font: HarfBuzz positions combining marks from glyph extents there.
func TestShapingFontKeepsOutlinesWithoutGPOS(t *testing.T) {
	ft, err := shapingFont(goRegularTable(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	shapeCompare(t, ft, "e\u0301 a\u0308\u0323 n\u0303 Hello")
}

// morxPlan.inspect detects non-trailing ligature subtables and rejects tables
// cut short at any byte boundary.
func TestMorxPlanInspect(t *testing.T) {
	be := binary.BigEndian
	u32 := func(b []byte, v ...uint32) []byte {
		for _, x := range v {
			b = be.AppendUint32(b, x)
		}
		return b
	}
	noncontextual := u32(nil, 16, 4, 1, 0)
	ligature := u32(nil, 12+28+6, 2, 1, 0, 0, 0, 0, 28, 28, 28)
	ligature = append(ligature, 0, 7, 0, 8, 0, 9)
	// Trailing ligature needs no split; non-trailing ligature requires split.
	chainTrailing := u32(nil, 1, uint32(16+len(noncontextual)+len(ligature)), 0, 2)
	rawTrailing := slices.Concat(be.AppendUint16(be.AppendUint16(nil, 2), 0), u32(nil, 1), chainTrailing, noncontextual, ligature)
	var plan morxPlan
	if plan.inspect(rawTrailing) {
		t.Fatal("trailing-only ligature subtable unexpectedly requested split")
	}
	if len(plan.chains) != 1 || len(plan.subs) != 2 || plan.subs[0].isLig || !plan.subs[1].isLig {
		t.Fatalf("unexpected trailing plan: chains=%+v subs=%+v", plan.chains, plan.subs)
	}

	chainSplit := u32(nil, 1, uint32(16+len(ligature)+len(noncontextual)), 0, 2)
	rawSplit := slices.Concat(be.AppendUint16(be.AppendUint16(nil, 2), 0), u32(nil, 1), chainSplit, ligature, noncontextual)
	if !plan.inspect(rawSplit) {
		t.Fatal("non-trailing ligature subtable did not request split")
	}
	for n := range len(rawSplit) {
		if plan.inspect(rawSplit[:n]) {
			t.Errorf("table cut at %d bytes accepted for split", n)
		}
	}
}

// Scale defaults to 1, and a layout depends on the logical size only: the
// same text at scale k advances k times as far, up to the 1/64 px rounding
// of each glyph (ADR-008). Width also covers the ink, which is rounded out
// to whole physical pixels plus half a pixel: up to 1.5 px more at scale 1.
func TestLayoutScale(t *testing.T) {
	const s = "Hello, World! Typography AVATAR 中文 1.5"
	for _, sys := range []bool{false, true} {
		fs, err := NewFontSystem(Options{System: sys})
		if err != nil {
			t.Fatal(err)
		}
		one := fs.Layout(s, Style{Size: 13, Scale: 1}, LayoutOptions{})
		for _, bad := range []float32{0, -1, float32(math.NaN())} {
			if fs.Layout(s, Style{Size: 13, Scale: bad}, LayoutOptions{}) != one {
				t.Errorf("system=%v: Scale %v is not 1", sys, bad)
			}
		}
		for _, size := range []float32{9, 13, 17, 20.5, 28} {
			base := fs.Layout(s, Style{Size: size, Scale: 1}, LayoutOptions{})
			tol := float32(len(base.Lines[0].Glyphs)) / 64
			for _, k := range []float32{1.25, 2} {
				p := fs.Layout(s, Style{Size: size * k, Scale: k}, LayoutOptions{})
				if d := p.Lines[0].Width/k - base.Lines[0].Width; d > tol || d < -tol {
					t.Errorf("system=%v size %v scale %v: advance %v, want %v", sys, size, k, p.Lines[0].Width, base.Lines[0].Width*k)
				}
				if d := p.Width/k - base.Width; d > tol+1.5 || d < -tol-1.5 {
					t.Errorf("system=%v size %v scale %v: width %v, want %v", sys, size, k, p.Width, base.Width*k)
				}
			}
		}
	}
}

func TestLRUByteBudgetAndMaxEntry(t *testing.T) {
	// Entry count boundary: cap vs cap+1 and keep-frame eviction.
	c := newByteLRU[int, int](3, 5, 2, 100, 180, 120)
	for i := range 3 {
		c.putSized(i, i, 20)
	}
	if c.len() != 3 || c.totalBytes() != 60 {
		t.Fatalf("at cap: len=%d bytes=%d, want 3 / 60", c.len(), c.totalBytes())
	}
	c.advance()
	c.putSized(3, 3, 20) // gen=1: tail (key 0, gen=0) is still within keep=2
	if c.len() != 4 || c.totalBytes() != 80 {
		t.Fatalf("at cap+1 within keep: len=%d bytes=%d, want 4 / 80", c.len(), c.totalBytes())
	}
	c.advance() // gen=2: key 0 aged out (gen 2-0 == keep 2) -> trimmed to cap=3
	if c.len() != 3 || c.totalBytes() != 60 {
		t.Fatalf("after keep expiry: len=%d bytes=%d, want 3 / 60", c.len(), c.totalBytes())
	}
	if _, ok := c.get(0); ok {
		t.Fatal("oldest entry 0 should have been evicted")
	}

	// Byte soft vs hard ceiling: frame 2 entries grow up to byteHard (180),
	// then inserting another entry crosses byteHard and evicts down to byteCap (100).
	b := newByteLRU[int, int](100, 200, 2, 100, 180, 120)
	b.advance()
	b.putSized(1, 1, 50)
	b.putSized(2, 2, 50)
	if b.totalBytes() != 100 {
		t.Fatalf("at byteCap: %d", b.totalBytes())
	}
	b.putSized(3, 3, 50) // 150 > byteCap, <= byteHard: kept in current frame
	if b.len() != 3 || b.totalBytes() != 150 {
		t.Fatalf("between byteCap and byteHard: len=%d bytes=%d", b.len(), b.totalBytes())
	}
	b.putSized(4, 4, 50) // 200 > byteHard: evicts oldest recent entry until <= byteHard (150)
	if b.len() != 3 || b.totalBytes() != 150 {
		t.Fatalf("over byteHard: len=%d bytes=%d, want 3 / 150", b.len(), b.totalBytes())
	}
	if _, ok := b.get(1); ok {
		t.Fatal("entry 1 should be evicted when over byteHard")
	}
	if _, ok := b.get(2); !ok {
		t.Fatal("entry 2 should stay within byteHard while recent")
	}

	// Updating an existing key adjusts bytes and evicts if over maxEntryBytes.
	b.putSized(3, 30, 80) // bytes: 80 + 50 + 50 = 180 == byteHard
	if b.totalBytes() != 180 {
		t.Fatalf("after key resize: bytes=%d, want 180", b.totalBytes())
	}
	b.advance()
	b.advance() // drop keys 2 and 4 back under byteCap=100
	if b.totalBytes() > 100 {
		t.Fatalf("after advance drop: bytes=%d, want <= 100", b.totalBytes())
	}
	b.putSized(5, 5, 121) // exceeds maxEntryBytes=120: skipped cleanly
	if _, ok := b.get(5); ok {
		t.Fatal("oversized new entry should not be cached")
	}
	b.putSized(3, 31, 121) // existing key resized above maxEntryBytes: removed
	if _, ok := b.get(3); ok {
		t.Fatal("existing entry resized above maxEntryBytes should be removed")
	}
	if b.totalBytes() != 0 {
		t.Fatalf("empty cache bytes=%d, want 0", b.totalBytes())
	}
}

func TestLongDocumentEditingCacheBounded(t *testing.T) {
	fs := newGoFS(t)
	lines := make([]string, 5000)
	for i := range lines {
		lines[i] = "func lineValue() int { return 1234567890 }"
	}
	var doc strings.Builder
	doc.Grow(5000 * 44)
	for _, line := range lines {
		doc.WriteString(line)
		doc.WriteByte('\n')
	}
	base := doc.String()
	st := Style{Size: 14}
	opt := LayoutOptions{Wrap: true, MaxWidth: 800}

	for step := range 12 {
		edited := base + strings.Repeat("x", step+1)
		_ = fs.Layout(edited, st, opt)
		fs.NextFrame()
		if got := fs.shapes.totalBytes(); got > shapeCacheBytesHard {
			t.Fatalf("step %d: shape cache bytes %d > hard %d", step, got, shapeCacheBytesHard)
		}
		if got := fs.layouts.totalBytes(); got > layoutCacheBytesHard {
			t.Fatalf("step %d: layout cache bytes %d > hard %d", step, got, layoutCacheBytesHard)
		}
	}
	for range cacheKeepFrames + 1 {
		fs.NextFrame()
	}
	if got := fs.shapes.totalBytes(); got > shapeCacheBytes {
		t.Fatalf("idle shape cache bytes %d > budget %d", got, shapeCacheBytes)
	}
	if got := fs.layouts.totalBytes(); got > layoutCacheBytes {
		t.Fatalf("idle layout cache bytes %d > budget %d", got, layoutCacheBytes)
	}
	runtime.GC()
}

func TestLayoutRunsInheritance(t *testing.T) {
	st := Style{Size: 17, Family: FontMonospace}
	for _, explicit := range []Run{{Size: 0.001}, {Family: " "}} {
		checkRunInheritance(t, newGoFS(t), "WWW WWW", st, explicit)
	}
}

// Check both insertion orders against uncached shaping. The second width
// must reuse the right shape even if the layout for that width is cold.
func checkRunInheritance(t *testing.T, fs *FontSystem, s string, st Style, explicit Run) {
	t.Helper()
	explicit.End = len(s)
	runs := []Run{{End: len(s)}, explicit}
	for range 2 {
		fs.shapes.clear()
		fs.layouts.clear()
		for _, width := range []float32{200, 20} {
			opt := LayoutOptions{MaxWidth: width, Wrap: true, BreakWords: true}
			var prev *Paragraph
			for _, r := range runs {
				rr := []Run{r}
				want := layoutDirect(fs, s, rr, st, opt)
				if reflect.DeepEqual(prev, want) {
					t.Fatalf("fixture produced identical cold layouts for %+v", runs)
				}
				prev = want
				got := fs.LayoutRuns(s, rr, st, opt)
				if !reflect.DeepEqual(got, want) || got != fs.LayoutRuns(s, rr, st, opt) {
					t.Fatalf("width %g, run %+v: cached layout differs from cold layout or missed on repeat", width, r)
				}
			}
		}
		slices.Reverse(runs)
	}
}

func TestLayoutRunsKeyZeroAllocHitAndCorrectness(t *testing.T) {
	fs := newGoFS(t)
	s := "Hello 世界 123"
	runsA := []Run{
		{End: 5, Weight: WeightBold, Size: 16},
		{End: len(s), Mono: true, Italic: true, Lang: "ja"},
	}
	runsB := []Run{
		{End: 5, Weight: WeightBold, Size: 18}, // different size
		{End: len(s), Mono: true, Italic: true, Lang: "ja"},
	}
	runsC := []Run{
		{End: 6, Weight: WeightBold, Size: 16}, // different End
		{End: len(s), Mono: true, Italic: true, Lang: "ja"},
	}
	runsD := []Run{
		{End: 5, Weight: WeightBold, Size: 16},
		{End: len(s), Mono: true, Italic: true, Lang: "zh_CN.UTF-8"}, // canonicalized to zh-CN != ja
	}
	st := Style{Size: 14}
	opt := LayoutOptions{MaxWidth: 500}
	pA := fs.LayoutRuns(s, runsA, st, opt)
	pB := fs.LayoutRuns(s, runsB, st, opt)
	pC := fs.LayoutRuns(s, runsC, st, opt)
	pD := fs.LayoutRuns(s, runsD, st, opt)
	if pA == pB || pA == pC || pA == pD {
		t.Fatal("distinct run configurations collided in cache")
	}
	if pA.Lines[0].Glyphs[0].Size == pB.Lines[0].Glyphs[0].Size {
		t.Fatal("run size change lost")
	}
	// Canonical language normalization should hit the same cached entry.
	runsD2 := []Run{
		{End: 5, Weight: WeightBold, Size: 16},
		{End: len(s), Mono: true, Italic: true, Lang: "zh-CN"},
	}
	if got := fs.LayoutRuns(s, runsD2, st, opt); got != pD {
		t.Fatal("equivalent canonical language runs missed cache")
	}
	allocs := testing.AllocsPerRun(50, func() {
		if got := fs.LayoutRuns(s, runsA, st, opt); got != pA {
			t.Fatal("cache miss on repeated LayoutRuns")
		}
	})
	if allocs != 0 {
		t.Fatalf("LayoutRuns cache hit allocated %.1f times, want 0", allocs)
	}
}

func TestGraphemeWindowBoundaryAndFallback(t *testing.T) {
	checkMatchesFull := func(t *testing.T, name, s string) {
		t.Helper()
		b := GraphemeBoundaries(s)
		for i := -2; i <= len(s)+2; i++ {
			wantNext, wantPrev := len(s), 0
			for _, off := range b {
				if off > i {
					wantNext = off
					break
				}
			}
			for _, off := range b {
				if off < i {
					wantPrev = off
				}
			}
			if got := NextGrapheme(s, i); got != wantNext {
				t.Fatalf("%s: NextGrapheme(len=%d, %d) = %d, want %d", name, len(s), i, got, wantNext)
			}
			if got := PrevGrapheme(s, i); got != wantPrev {
				t.Fatalf("%s: PrevGrapheme(len=%d, %d) = %d, want %d", name, len(s), i, got, wantPrev)
			}
		}
	}

	// 1. Inline stack capacity threshold: cap (128 runes) vs cap+1 (129 runes).
	atCap := "a" + strings.Repeat("\u0301", graphemeInlineCap-2) + "b"
	overCap := "a" + strings.Repeat("\u0301", graphemeInlineCap-1) + "b"
	if utf8.RuneCountInString(atCap) != graphemeInlineCap || utf8.RuneCountInString(overCap) != graphemeInlineCap+1 {
		t.Fatalf("unexpected test rune counts")
	}
	checkMatchesFull(t, "inlineCap", atCap)
	checkMatchesFull(t, "inlineCap+1", overCap)

	// 2. Long paragraph (> graphemeParaMaxBytes) cut by ASCII and CJK safe isolators.
	prefix := strings.Repeat("x", 300) + strings.Repeat("中", 120)
	middle := "e\u0301👩‍💻\U0001F1FA\U0001F1F8\U0001F1EC\U0001F1E7"
	suffix := strings.Repeat("文", 120) + strings.Repeat("y", 300)
	longMixed := prefix + middle + suffix
	if len(longMixed) <= graphemeParaMaxBytes {
		t.Fatalf("expected paragraph longer than %d bytes", graphemeParaMaxBytes)
	}
	fullBounds := GraphemeBoundaries(longMixed)
	for i := len(prefix) - 12; i <= len(prefix)+len(middle)+12; i++ {
		wantNext, wantPrev := len(longMixed), 0
		for _, off := range fullBounds {
			if off > i {
				wantNext = off
				break
			}
		}
		for _, off := range fullBounds {
			if off < i {
				wantPrev = off
			}
		}
		if got := NextGrapheme(longMixed, i); got != wantNext {
			t.Fatalf("longMixed Next(%d) = %d, want %d", i, got, wantNext)
		}
		if got := PrevGrapheme(longMixed, i); got != wantPrev {
			t.Fatalf("longMixed Prev(%d) = %d, want %d", i, got, wantPrev)
		}
	}
	checkMatchesFull(t, "longMixedEdge", prefix+"a"+suffix)

	// 3. Long complex context (> graphemeParaMaxBytes) with NO safe isolators:
	// an uninterrupted chain of Regional Indicators where parity from paragraph
	// start decides every pair; must fall back to the paragraph bounds.
	flagPair := "\U0001F1FA\U0001F1F8"      // 8 bytes per flag (2 RI runes)
	riChain := strings.Repeat(flagPair, 90) // 720 bytes > graphemeParaMaxBytes
	withParas := "header line\r\n" + riChain + "\n" + "e\u0301\xffz\u0600a"
	checkMatchesFull(t, "riFallbackChain", withParas)
}

func TestGraphemeSafeIsolatorsComplete(t *testing.T) {
	// Every printable ASCII and CJK Han code point must break unconditionally
	// against adjacent ASCII/CJK characters under UAX #29.
	var probe []rune
	for r := rune(0x20); r <= 0x7E; r++ {
		probe = append(probe, r)
	}
	for r := rune(0x4E00); r <= 0x9FFF; r++ {
		probe = append(probe, r)
	}
	for _, r := range probe {
		if !isGraphemeSafeIsolator(r) {
			t.Fatalf("expected isGraphemeSafeIsolator(%U) == true", r)
		}
	}
	s := string(probe)
	bounds := GraphemeBoundaries(s)
	// Every rune in probe must form its own isolated 1-rune grapheme cluster.
	if len(bounds) != len(probe)+1 {
		t.Fatalf("safe isolator string produced %d clusters for %d runes", len(bounds)-1, len(probe))
	}
}
