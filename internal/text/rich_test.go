package text

import (
	"image"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

// A run twice the paragraph size makes its line taller; all runs of the
// line share one baseline, and lines without it keep the base height.
func TestLayoutRunsMixedSizes(t *testing.T) {
	fs := newGoFS(t)
	s := "small BIG small words that wrap onto more lines"
	runs := []Run{{End: 6}, {End: 9, Size: 40}}
	st := Style{Size: 20}
	base := fs.Layout(s, st, LayoutOptions{})
	p := fs.LayoutRuns(s, runs, st, LayoutOptions{})
	if len(p.Lines) != 1 {
		t.Fatalf("lines %d", len(p.Lines))
	}
	l := p.Lines[0]
	big := fs.Metrics(Style{Size: 40})
	if !approx(l.Height, big.LineHeight, 0.01) || !approx(p.Height, l.Height, 0) {
		t.Fatalf("line height %v paragraph %v, want the big run's %v", l.Height, p.Height, big.LineHeight)
	}
	if !approx(l.Baseline, big.Ascent+(big.LineHeight-big.Ascent-big.Descent)/2, 0.01) || p.Baseline != l.Baseline {
		t.Fatalf("baseline %v (paragraph %v), big ascent %v", l.Baseline, p.Baseline, big.Ascent)
	}
	if p.LineHeight != base.LineHeight {
		t.Fatalf("base line height %v, want %v", p.LineHeight, base.LineHeight)
	}
	for _, g := range l.Glyphs {
		want := float32(20)
		if g.Run == 1 {
			want = 40
		}
		if g.Size != want || g.Y != 0 {
			t.Fatalf("glyph %d of run %d: size %v y %v", g.Cluster, g.Run, g.Size, g.Y)
		}
	}
	if p.Width <= base.Width {
		t.Fatalf("big run does not widen the line: %v <= %v", p.Width, base.Width)
	}

	// Wrapped: the first line holds the big run, the others are base lines
	// stacked below it.
	w := fs.LayoutRuns(s, runs, st, LayoutOptions{Wrap: true, MaxWidth: p.Width / 3})
	if len(w.Lines) < 3 {
		t.Fatalf("lines %d", len(w.Lines))
	}
	top := float32(0)
	for i, l := range w.Lines {
		want := base.LineHeight
		if i == 0 {
			want = big.LineHeight
		}
		if !approx(l.Height, want, 0.01) || !approx(l.Top(), top, 0.01) || !approx(l.Baseline-l.Top(), map[bool]float32{true: p.Baseline, false: base.Baseline}[i == 0], 0.01) {
			t.Fatalf("line %d: top %v height %v baseline %v", i, l.Top(), l.Height, l.Baseline)
		}
		if !Fits(&l, p.Width/3) && l.End-l.Start > 4 {
			t.Fatalf("line %d does not fit", i)
		}
		top += l.Height
		if got := w.LineAt(l.Top() + l.Height/2); got != i {
			t.Fatalf("LineAt(middle of %d) = %d", i, got)
		}
	}
	if !approx(w.Height, top, 0.01) || w.LineAt(-1) != -1 || w.LineAt(top+1) != len(w.Lines) {
		t.Fatalf("height %v want %v; LineAt outside %d %d", w.Height, top, w.LineAt(-1), w.LineAt(top+1))
	}

	// Caret math is unchanged by sizes: carets follow the advances.
	x := l.CaretX(9)
	if i := indexAt(&l, x); i != 9 || x <= base.Lines[0].CaretX(9) {
		t.Fatalf("caret at 9: x %v index %d", x, i)
	}

	// Truncation keeps the big run's line box and fits the width.
	e := fs.LayoutRuns(s, runs, st, LayoutOptions{MaxWidth: p.Width / 2, Ellipsis: true, MaxLines: 1})
	if len(e.Lines) != 1 || !e.Truncated || !Fits(&e.Lines[0], p.Width/2) || !approx(e.Height, big.LineHeight, 0.01) {
		t.Fatalf("ellipsis: %d lines truncated %v height %v", len(e.Lines), e.Truncated, e.Height)
	}

	// An explicit line height scales with each run's size.
	lh := fs.LayoutRuns(s, runs, st, LayoutOptions{LineHeight: 30})
	if !approx(lh.Height, 60, 0.01) || !approx(lh.LineHeight, 30, 0) {
		t.Fatalf("explicit line height: %v (base %v), want 60", lh.Height, lh.LineHeight)
	}
	// A smaller run does not change the line box.
	sm := fs.LayoutRuns(s, []Run{{End: 6, Size: 10}}, st, LayoutOptions{})
	if sm.Height != base.Height || sm.Baseline != base.Baseline {
		t.Fatalf("small run: height %v baseline %v, want %v %v", sm.Height, sm.Baseline, base.Height, base.Baseline)
	}
}

// A line's top is the exact sum of the heights above it rounded once
// (D3483), the paragraph height is the whole sum rounded once, and LineAt
// tiles the paragraph with the line boxes. Uniform lines keep i*LineHeight.
func TestLayoutLineTops(t *testing.T) {
	fs := newGoFS(t)
	s := strings.Repeat("small BIG\nwords that wrap onto lines\vmid ", 8)
	var runs []Run
	for i := 0; i < 8; i++ {
		at := i * len(s) / 8
		runs = append(runs, Run{End: at + 6}, Run{End: at + 9, Size: 20 + float32(i)*3.7}, Run{End: at + 38}, Run{End: at + 41, Size: 31.3})
	}
	st := Style{Size: 13}
	opt := LayoutOptions{Wrap: true, MaxWidth: 120, LineHeight: 17.3}
	p := fs.LayoutRuns(s, runs, st, opt)
	if len(p.Lines) < 30 {
		t.Fatalf("lines %d", len(p.Lines))
	}
	var sum float64
	var acc float32
	drift := 0
	for i, l := range p.Lines {
		if l.top != sum || l.Top() != float32(sum) {
			t.Fatalf("line %d: top %v (%v), want %v", i, l.top, l.Top(), sum)
		}
		if acc != l.Top() {
			drift++
		}
		checkLineAt(t, p, i, l.Top())
		if i > 0 {
			checkLineAt(t, p, i-1, math.Nextafter32(l.Top(), float32(math.Inf(-1))))
		}
		sum += float64(l.Height)
		acc += l.Height
	}
	if p.Height != float32(sum) {
		t.Fatalf("height %v, want %v", p.Height, float32(sum))
	}
	checkLineAt(t, p, len(p.Lines)-1, math.Nextafter32(p.Height, 0))
	checkLineAt(t, p, len(p.Lines), p.Height)
	checkLineAt(t, p, -1, -math.SmallestNonzeroFloat32)
	if drift == 0 {
		t.Fatalf("no top differs from a float32 running sum: the fixture does not test the rounding")
	}

	u := fs.Layout(strings.Repeat("words that wrap onto lines ", 20), st, opt)
	for i, l := range u.Lines {
		if l.Top() != float32(i)*u.LineHeight || l.Height != u.LineHeight {
			t.Fatalf("uniform line %d: top %v height %v, want %v %v", i, l.Top(), l.Height, float32(i)*u.LineHeight, u.LineHeight)
		}
	}
	if n := len(u.Lines); n < 10 || u.Height != float32(n)*u.LineHeight {
		t.Fatalf("uniform: %d lines height %v, want %v", n, u.Height, float32(n)*u.LineHeight)
	}
}

func checkLineAt(t *testing.T, p *Paragraph, want int, y float32) {
	t.Helper()
	if got := p.LineAt(y); got != want {
		t.Fatalf("LineAt(%v) = %d, want %d", y, got, want)
	}
}

// Italic runs use the bundled Go italics (or synthetic obliques on js/wasm).
func TestItalicFaces(t *testing.T) {
	fs := newGoFS(t)
	face := func(st Style) uint32 { return fs.Layout("x", st, LayoutOptions{}).Lines[0].Glyphs[0].Face }
	if runtime.GOOS == "js" {
		regular := face(Style{Size: 14})
		monoRegular := face(Style{Size: 14, Mono: true})
		cases := []struct {
			st       Style
			baseID   uint32
			wantPath string
			wantBold bool
		}{
			{Style{Size: 14, Italic: true}, regular, "go:Go", false},
			{Style{Size: 14, Italic: true, Weight: WeightBold}, regular, "go:Go", true},
			{Style{Size: 14, Italic: true, Mono: true}, monoRegular, "go:Go Mono", false},
			{Style{Size: 14, Italic: true, Mono: true, Weight: WeightBold}, monoRegular, "go:Go Mono", true},
		}
		seen := map[uint32]bool{regular: true, monoRegular: true}
		for _, c := range cases {
			gotID := face(c.st)
			rec := testFaceByID(fs, gotID)
			if gotID == c.baseID || seen[gotID] || rec == nil || rec.path != c.wantPath || !rec.oblique || rec.syntheticBold != c.wantBold {
				t.Errorf("%+v: face %d (%+v), want distinct obliqueTwin path=%q synthBold=%v", c.st, gotID, rec, c.wantPath, c.wantBold)
			}
			seen[gotID] = true
		}
		p := fs.LayoutRuns("up it", []Run{{End: 3}, {End: 5, Italic: true}}, Style{Size: 14}, LayoutOptions{})
		gs := p.Lines[0].Glyphs
		last := testFaceByID(fs, gs[len(gs)-1].Face)
		if gs[0].Face == gs[len(gs)-1].Face || last == nil || last.path != "go:Go" || !last.oblique || last.syntheticBold {
			t.Fatalf("italic run faces %d %d (%+v)", gs[0].Face, gs[len(gs)-1].Face, last)
		}
		return
	}
	cases := []struct {
		st   Style
		want *faceRec
	}{
		{Style{Size: 14, Italic: true}, fs.goSansI.pick(WeightRegular)},
		{Style{Size: 14, Italic: true, Weight: WeightBold}, fs.goSansI.pick(WeightBold)},
		{Style{Size: 14, Italic: true, Mono: true}, fs.goMonoI.pick(WeightRegular)},
		{Style{Size: 14, Italic: true, Mono: true, Weight: WeightBold}, fs.goMonoI.pick(WeightBold)},
	}
	for _, c := range cases {
		if got := face(c.st); got != c.want.id || !c.want.italic || c.want.oblique {
			t.Errorf("%+v: face %d, want %d (%s)", c.st, got, c.want.id, c.want.family)
		}
	}
	if face(Style{Size: 14}) == face(Style{Size: 14, Italic: true}) {
		t.Error("italic uses the upright face")
	}
	p := fs.LayoutRuns("up it", []Run{{End: 3}, {End: 5, Italic: true}}, Style{Size: 14}, LayoutOptions{})
	gs := p.Lines[0].Glyphs
	if gs[0].Face == gs[len(gs)-1].Face || gs[len(gs)-1].Face != fs.goSansI[0].id {
		t.Fatalf("italic run faces %d %d", gs[0].Face, gs[len(gs)-1].Face)
	}
}

// Discovered families use their italic files; families without one get
// synthetic obliques that rasterize slanted.
func TestItalicDiscoveryAndOblique(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Go fonts stand in for DejaVu (discovery reads names and styles).
	write("DejaVuSans.ttf", goregular.TTF)
	write("DejaVuSans-Bold.ttf", gobold.TTF)
	write("DejaVuSans-Oblique.ttf", goitalic.TTF)
	write("DejaVuSansMono.ttf", goregular.TTF)

	fs := newGoFS(t)
	fs.discoverWith(linuxFonts(), walkFinder([]string{dir}))
	fs.sansI = fs.italicOr(fs.sansI, fs.sans)
	fs.monoI = fs.italicOr(fs.monoI, fs.mono)
	if len(fs.sans) != 2 || len(fs.sansI) != 1 || !fs.sansI[0].italic || fs.sansI[0].oblique {
		t.Fatalf("sans %d italic %d %+v", len(fs.sans), len(fs.sansI), fs.sansI)
	}
	if ch := fs.chainFor(WeightRegular, FontSansSerif, true, ""); ch.primary != fs.sansI[0] {
		t.Fatalf("italic chain %v", fs.describeChain(WeightRegular, FontSansSerif, true))
	}
	if len(fs.monoI) != 1 || !fs.monoI[0].oblique || fs.monoI[0].path != fs.mono[0].path || fs.monoI[0].id == fs.mono[0].id {
		t.Fatalf("mono italic %+v", fs.monoI)
	}
	up := fs.Layout("l", Style{Size: 40, Mono: true}, LayoutOptions{}).Lines[0]
	ob := fs.Layout("l", Style{Size: 40, Mono: true, Italic: true}, LayoutOptions{}).Lines[0]
	if ob.Glyphs[0].Face != fs.monoI[0].id || ob.Glyphs[0].ID != up.Glyphs[0].ID || ob.Width != up.Width {
		t.Fatalf("oblique glyph %+v upright %+v", ob.Glyphs[0], up.Glyphs[0])
	}
	if ob.InkRight <= up.InkRight {
		t.Fatalf("oblique ink right %v <= upright %v", ob.InkRight, up.InkRight)
	}
	// The top of the slanted "l" is right of its bottom.
	center := func(m *image.Alpha, y int) float64 {
		var sum, n float64
		for x := 0; x < m.Rect.Dx(); x++ {
			a := float64(m.AlphaAt(x, y).A)
			sum, n = sum+a*float64(x), n+a
		}
		return sum / n
	}
	m, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: ob.Glyphs[0].Face, Glyph: ob.Glyphs[0].ID, Size: 40})
	mu, _, _, _ := fs.RasterizeGlyph(scene.GlyphKey{Face: up.Glyphs[0].Face, Glyph: up.Glyphs[0].ID, Size: 40})
	if !ok || mu == nil {
		t.Fatal("no mask")
	}
	h := m.Rect.Dy()
	slant := center(m, 1) - center(m, h-2)
	if upright := center(mu, 1) - center(mu, mu.Rect.Dy()-2); slant-upright < 0.15*float64(h) {
		t.Fatalf("oblique slant %.1f px over %d rows (upright %.1f)", slant, h, upright)
	}
	// Every inked mask column is inside the measured ink extent.
	if float32(m.Rect.Dx()) > ob.InkRight-ob.InkLeft+1 {
		t.Fatalf("mask %d px wider than ink %v..%v", m.Rect.Dx(), ob.InkLeft, ob.InkRight)
	}
}
