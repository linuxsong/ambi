package text

import (
	"bufio"
	_ "embed"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/go-text/typesetting/bidi"
)

// Test fonts: subsets of Noto Sans Arabic 2.013 and Noto Sans Hebrew 3.001
// (SIL Open Font License 1.1, see testdata/OFL.txt), made with fontTools'
// pyftsubset keeping every layout feature. Arabic: U+0020, 060C, 061B,
// 061F, 0621-0652, 0660-0669. Hebrew: U+0020, 05B0-05C7, 05D0-05EA,
// 05F0-05F4. Neither covers brackets, which come from the Go fonts.
var (
	//go:embed testdata/NotoSansArabic-subset.ttf
	arabicTTF []byte
	//go:embed testdata/NotoSansHebrew-subset.ttf
	hebrewTTF []byte
)

// newBidiFS is newGoFS with the Hebrew and Arabic test fonts as fallbacks
// after the Go fonts.
func newBidiFS(t testing.TB) *FontSystem {
	t.Helper()
	fs := newGoFS(t)
	fs.sans = fs.goSans
	fs.korean = family{fs.register(&faceRec{family: "Noto Sans Hebrew", weight: WeightRegular, path: "test:hebrew", data: hebrewTTF})}
	fs.symbols = family{fs.register(&faceRec{family: "Noto Sans Arabic", weight: WeightRegular, path: "test:arabic", data: arabicTTF})}
	clear(fs.chains)
	return fs
}

// forEachRune calls f with every Unicode scalar value.
func forEachRune(f func(r rune)) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		f(r)
	}
}

// The precheck may over-report but never miss: a character that gives a
// left-to-right paragraph a nonzero level, between two Latin letters, is a
// candidate.
func TestRTLCandidateCoversGoText(t *testing.T) {
	var p bidi.Paragraph
	text := []rune{'a', 0, 'a'}
	forEachRune(func(r rune) {
		text[1] = r
		runs := p.Segment(text, bidi.Neutral)
		if (runs.NumRuns() > 1 || runs.Run(0).Level != 0) && !rtlCandidate(r) {
			t.Errorf("U+%04X gives nonzero levels but is not an RTL candidate", r)
		}
	})
}

// trailingNeutral is exactly the set that go-text's L1 resets at the end of
// a paragraph: after a right-to-left letter and a Latin letter in a
// left-to-right embedding (levels 1 and 2), a final character falls back
// to the paragraph level 1 only through L1.
func TestTrailingNeutralMatchesGoText(t *testing.T) {
	var p bidi.Paragraph
	text := []rune{0x05D0, 0x202A, 'a', 0}
	forEachRune(func(r rune) {
		text[3] = r
		runs := p.Segment(text, bidi.Neutral)
		last := runs.Run(runs.NumRuns() - 1)
		reset := last.Start <= 3 && last.Level == 1
		if reset != trailingNeutral(r) {
			t.Errorf("U+%04X: reset by L1 %v, trailingNeutral %v", r, reset, trailingNeutral(r))
		}
	})
}

// TestBidiCharacterConformance runs the Unicode conformance test
// BidiCharacterTest.txt through bidiLevels, lineLevels and visualOrder,
// with each case as one line. testdata holds every 100th case of the
// Unicode 17 file; AMBI_BIDI_CHARACTER_TEST names a full file, such as
// bidi/test/BidiCharacterTest.txt of the go-text module.
func TestBidiCharacterConformance(t *testing.T) {
	path := "testdata/BidiCharacterTest-subset.txt"
	if p := os.Getenv("AMBI_BIDI_CHARACTER_TEST"); p != "" {
		path = p
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fs := newGoFS(t)
	dirs := []bidi.Direction{bidi.LeftToRight, bidi.RightToLeft, bidi.Neutral}
	cases, failed := 0, 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' {
			continue
		}
		cases++
		field := strings.Split(line, ";")
		var runes []rune
		for _, h := range strings.Fields(field[0]) {
			v, err := strconv.ParseUint(h, 16, 32)
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			runes = append(runes, rune(v))
		}
		dir, _ := strconv.Atoi(field[1])
		wantPara, _ := strconv.Atoi(field[2])
		wantLevels, wantOrder := strings.Fields(field[3]), strings.Fields(field[4])

		sh := &shaped{runes: runes}
		sh.levels, sh.paras = fs.bidiLevels(runes, dirs[dir], false)
		para := sh.para(0).level
		levels := make([]int8, len(runes))
		if sh.levels != nil {
			if lv := sh.lineLevels(0, len(runes), para); lv != nil {
				levels = lv
			}
		}
		var kept []int
		var keptLevels []int8
		ok := int(para) == wantPara
		for i, w := range wantLevels {
			if w == "x" {
				continue
			}
			kept, keptLevels = append(kept, i), append(keptLevels, levels[i])
			ok = ok && w == strconv.Itoa(int(levels[i]))
		}
		var order []string
		for _, k := range visualOrder(keptLevels) {
			order = append(order, strconv.Itoa(kept[k]))
		}
		if !ok || !slices.Equal(order, wantOrder) {
			if failed++; failed <= 10 {
				t.Errorf("%s\n\tgot paragraph %d levels %v order %v", line, para, levels, order)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if cases == 0 || failed > 0 {
		t.Fatalf("%d of %d cases failed", failed, cases)
	}
}

func TestBidiParagraphs(t *testing.T) {
	fs := newGoFS(t)
	if lv, paras := fs.bidiLevels([]rune("plain text, 123\n"), bidi.Neutral, false); lv != nil || paras != nil {
		t.Fatalf("left-to-right text resolved: %v %v", lv, paras)
	}
	// Each paragraph takes its direction from its own first strong letter;
	// the separator ends it at its level.
	runes := []rune("ab\nאב c\n\n12")
	sh := &shaped{runes: runes}
	sh.levels, sh.paras = fs.bidiLevels(runes, bidi.Neutral, false)
	want := []int8{0, 0, 0, 1, 1, 1, 2, 1, 0, 0, 0}
	if !slices.Equal(sh.levels, want) {
		t.Fatalf("levels %v, want %v", sh.levels, want)
	}
	if want := []bidiPara{{3, 0, false}, {8, 1, true}, {9, 0, false}, {11, 0, false}}; !slices.Equal(sh.paras, want) {
		t.Fatalf("paragraphs %v, want %v", sh.paras, want)
	}
	for i, want := range []int8{0, 0, 0, 1, 1, 1, 1, 1, 0, 0, 0, 0} {
		if got := sh.para(i).level; got != want {
			t.Errorf("para(%d).level = %d, want %d", i, got, want)
		}
	}
	// L1 at a line end inside a paragraph: "אב " wrapped before "c".
	if got := sh.lineLevels(3, 6, 1); !slices.Equal(got, []int8{1, 1, 1}) {
		t.Errorf("line levels %v", got)
	}
	if got := sh.lineLevels(0, 3, 0); got != nil {
		t.Errorf("left-to-right line levels %v, want nil", got)
	}
}

// RightToLeft gives the direction Layout gives the first paragraph's lines.
func TestRightToLeft(t *testing.T) {
	fs := newBidiFS(t)
	for _, c := range []struct {
		s    string
		want bool
	}{
		{"", false},
		{"plain text, 123", false},
		{"שלום", true},
		{"abc שלום", false},
		{"שלום abc", true},
		{"123 مرحبا", true},            // digits are weak
		{"\u2067abc\u2069 שלום", true}, // P2 skips isolates
		{"abc\nשלום", false},           // only the first paragraph counts
		{"\nשלום", false},
		{"שלום\nabc", true},
	} {
		got := fs.RightToLeft(c.s, false)
		layout := fs.Layout(c.s, Style{Size: 20}, LayoutOptions{}).Lines[0].RightToLeft
		if got != c.want || layout != c.want {
			t.Errorf("%q: RightToLeft %v, Layout %v, want %v", c.s, got, layout, c.want)
		}
	}
}

// clusterOrder returns the clusters of a line's glyphs in visual order.
func clusterOrder(l *Line) []int {
	var out []int
	for _, g := range l.Glyphs {
		if len(out) == 0 || out[len(out)-1] != g.Cluster {
			out = append(out, g.Cluster)
		}
	}
	return out
}

// checkContiguous checks that glyphs are placed edge to edge, left to
// right, from startPen. Kerning offsets a glyph from its pen position (in
// right-to-left runs the shaper moves the glyph with its advance) by much
// less than a misplaced glyph would be.
func checkContiguous(t *testing.T, l *Line) {
	t.Helper()
	x := l.startPen
	for i, g := range l.Glyphs {
		if !approx(g.X, x, g.Size/8) {
			t.Fatalf("glyph %d (cluster %d) at %v, want %v: %+v", i, g.Cluster, g.X, x, l.Glyphs)
		}
		x += g.Advance
	}
}

func TestBidiLineOrder(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 20}
	for _, c := range []struct {
		s           string
		rightToLeft bool
		order       []int
	}{
		// Left-to-right paragraph with a Hebrew word.
		{"abc אבג def", false, []int{0, 1, 2, 3, 8, 6, 4, 10, 11, 12, 13}},
		// Right-to-left paragraph with a Latin word and a final period.
		{"אבג abc.", true, []int{10, 7, 8, 9, 6, 4, 2, 0}},
		// Arabic numbers keep their order inside a right-to-left run.
		{"אב ١٢", true, []int{5, 7, 4, 2, 0}},
	} {
		l := &fs.Layout(c.s, st, LayoutOptions{}).Lines[0]
		if l.RightToLeft != c.rightToLeft || !slices.Equal(clusterOrder(l), c.order) {
			t.Errorf("%q: right to left %v, clusters %v; want %v, %v", c.s, l.RightToLeft, clusterOrder(l), c.rightToLeft, c.order)
		}
		checkContiguous(t, l)
		for _, g := range l.Glyphs {
			r := []rune(c.s[g.Cluster:])[0]
			if hebrew := r >= 0x05D0 && r <= 0x05EA; hebrew != (g.Face == fs.korean[0].id) {
				t.Errorf("%q: %q drawn from face %d", c.s, r, g.Face)
			}
		}
	}
}

// Brackets in right-to-left runs are mirrored by the shaper (L4).
func TestBidiMirroring(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 20}
	ltr := fs.Layout("()", st, LayoutOptions{}).Lines[0].Glyphs
	l := &fs.Layout("א(ב)", st, LayoutOptions{}).Lines[0]
	if want := []int{5, 3, 2, 0}; !slices.Equal(clusterOrder(l), want) {
		t.Fatalf("clusters %v, want %v", clusterOrder(l), want)
	}
	// Visually "(ב)א": the closing bracket at 5 is drawn as "(", the
	// opening one at 2 as ")".
	if l.Glyphs[0].ID != ltr[0].ID || l.Glyphs[2].ID != ltr[1].ID {
		t.Errorf("glyphs %d %d, want mirrored %d %d", l.Glyphs[0].ID, l.Glyphs[2].ID, ltr[0].ID, ltr[1].ID)
	}
}

// Arabic letters join across style runs, which are shaped separately with
// the whole text as context.
func TestArabicJoiningAcrossRuns(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 20}
	const s = "سلام"
	ids := func(l *Line) []uint32 {
		var out []uint32
		for _, g := range l.Glyphs {
			out = append(out, g.ID)
		}
		return out
	}
	whole := &fs.Layout(s, st, LayoutOptions{}).Lines[0]
	split := &fs.LayoutRuns(s, []Run{{End: 2, Weight: WeightRegular}}, st, LayoutOptions{}).Lines[0]
	if !slices.Equal(ids(whole), ids(split)) {
		t.Errorf("glyphs %v split into runs %v", ids(whole), ids(split))
	}
	if split.Glyphs[len(split.Glyphs)-1].Run != 0 || split.Glyphs[0].Run != 1 {
		t.Errorf("runs of the split line: %+v", split.Glyphs)
	}
	alone := fs.Layout("س", st, LayoutOptions{}).Lines[0].Glyphs[0].ID
	if last := whole.Glyphs[len(whole.Glyphs)-1]; last.Cluster != 0 || last.ID == alone {
		t.Errorf("initial seen %d (cluster %d), isolated form %d", last.ID, last.Cluster, alone)
	}
	if want := []int{6, 4, 2, 0}; !slices.Equal(clusterOrder(whole), want) {
		t.Fatalf("clusters %v, want %v", clusterOrder(whole), want)
	}
}

// Offsets inside a right-to-left ligature are interpolated from its right
// edge, where it starts.
func TestBidiLigatureCaret(t *testing.T) {
	const s = "אבג"
	l := &Line{Glyphs: []Glyph{{X: 0, Advance: 12, rtl: true, Cluster: 0}}, End: len(s), src: s, RightToLeft: true}
	for i, want := range map[int]float32{0: 12, 2: 8, 4: 4, 6: 0} {
		// A fused multiply-subtract can round the interpolation differently.
		if got := l.CaretX(i); !approx(got, want, 1e-6) {
			t.Errorf("CaretX(%d) = %v, want %v", i, got, want)
		}
	}
	if got := l.RangeExtents(0, 2); !slices.Equal(got, []Extent{{8, 12}}) {
		t.Errorf("RangeExtents(0, 2) = %v", got)
	}
}

func TestBidiCaret(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 20}
	x := func(l *Line, cluster int) (left, right float32) {
		for _, g := range l.Glyphs {
			if g.Cluster == cluster {
				return g.X, g.X + g.Advance
			}
		}
		t.Fatalf("no cluster %d", cluster)
		return 0, 0
	}

	// Right-to-left: the caret moves from the right edge to the left one.
	l := &fs.Layout("אבג", st, LayoutOptions{}).Lines[0]
	alefL, alefR := x(l, 0)
	for i, want := range map[int]float32{0: l.Width, 2: alefL, 6: 0} {
		if got := l.CaretX(i); !approx(got, want, 1e-3) {
			t.Errorf("rtl CaretX(%d) = %v, want %v", i, got, want)
		}
	}
	if !approx(alefR, l.Width, 1e-3) || indexAt(l, l.Width) != 0 || indexAt(l, 0) != 6 {
		t.Errorf("rtl IndexAtX: %d %d", indexAt(l, l.Width), indexAt(l, 0))
	}

	// Mixed, visually "abc גבא def": at a direction change the caret
	// follows the run in the paragraph direction (strong cursor).
	const s = "abc אבג def"
	l = &fs.Layout(s, st, LayoutOptions{}).Lines[0]
	_, spaceR := x(l, 3)
	alefL, alefR = x(l, 4)
	for i, want := range map[int]float32{0: 0, 4: spaceR, 6: alefL, 10: alefR, len(s): l.Width} {
		if got := l.CaretX(i); !approx(got, want, 1e-3) {
			t.Errorf("mixed CaretX(%d) = %v, want %v", i, got, want)
		}
	}
	// "bc א" covers two intervals: "bc " and, apart, "א".
	bL, _ := x(l, 1)
	want := []Extent{{bL, spaceR}, {alefL, alefR}}
	if got := l.RangeExtents(1, 6); !slices.Equal(got, want) {
		t.Errorf("RangeExtents(1, 6) = %v, want %v", got, want)
	}
	if got := l.RangeExtents(0, len(s)); !slices.Equal(got, []Extent{{0, l.Width}}) {
		t.Errorf("full range %v, width %v", got, l.Width)
	}
	if got := l.RangeExtents(4, 4); got != nil {
		t.Errorf("empty range %v", got)
	}

	// Left-to-right extents are the carets of the range ends.
	l = &fs.Layout("left to right", st, LayoutOptions{}).Lines[0]
	if got := l.RangeExtents(2, 9); !slices.Equal(got, []Extent{{l.CaretX(2), l.CaretX(9)}}) {
		t.Errorf("ltr RangeExtents %v", got)
	}
}

// Arrow keys move the caret in display order: one grapheme per step, from
// one edge of the line to the other, through every boundary.
func TestBidiMoveVisual(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 20}
	for _, s := range []string{"abc אבג def", "aש1", "abc אבג 123", "אבג abc 123", "שלום, world!", "abc", "אבג"} {
		l := &fs.Layout(s, st, LayoutOptions{}).Lines[0]
		n := len(GraphemeBoundaries(s)) - 1
		seen := map[int]bool{}
		for _, right := range []bool{true, false} {
			i, a := l.IndexAtX(-1000)
			if !right {
				i, a = l.IndexAtX(1000)
			}
			x := l.CaretXAffinity(i, a)
			if want := map[bool]float32{true: 0, false: l.Width}[right]; !approx(x, want, 1e-3) {
				t.Errorf("%q: walk starts at %v, want %v", s, x, want)
			}
			seen[i] = true
			steps := 0
			for {
				ni, na, ok := l.MoveVisual(i, a, right)
				if !ok {
					break
				}
				nx := l.CaretXAffinity(ni, na)
				if right && nx <= x || !right && nx >= x {
					t.Errorf("%q: step %d from %d/%d (x %v) to %d/%d (x %v) goes the wrong way", s, steps, i, a, x, ni, na, nx)
				}
				// Stepping back returns to the same place.
				if bi, ba, _ := l.MoveVisual(ni, na, !right); l.CaretXAffinity(bi, ba) != x {
					t.Errorf("%q: step back from %d/%d lands at %v, want %v", s, ni, na, l.CaretXAffinity(bi, ba), x)
				}
				i, a, x = ni, na, nx
				seen[i] = true
				if steps++; steps > n {
					t.Fatalf("%q: walk does not end", s)
				}
			}
			if steps != n {
				t.Errorf("%q: %d steps, want %d", s, steps, n)
			}
			if want := map[bool]float32{true: l.Width, false: 0}[right]; !approx(x, want, 1e-3) {
				t.Errorf("%q: walk ends at %v, want %v", s, x, want)
			}
		}
		for _, b := range GraphemeBoundaries(s) {
			if !seen[b] {
				t.Errorf("%q: boundary %d never reached", s, b)
			}
		}
	}

	// In "a" + "ש" + "1" the digit takes level 2 and is drawn between
	// the two letters: no strong caret reaches the right edge, after the
	// Hebrew letter. Clicking there gives the end of the text, attached
	// to the edge, where typed Latin text appears.
	const s = "aש1"
	l := &fs.Layout(s, st, LayoutOptions{}).Lines[0]
	for _, b := range GraphemeBoundaries(s) {
		if approx(l.CaretX(b), l.Width, 1e-3) {
			t.Errorf("strong caret %d at the right edge", b)
		}
	}
	if i, a := l.IndexAtX(l.Width); i != len(s) || a != AffinityAfter {
		t.Errorf("IndexAtX(right edge) = %d/%d, want %d/after", i, a, len(s))
	}
	// At a direction change a click picks the strong caret.
	const m = "abc אבג def"
	l = &fs.Layout(m, st, LayoutOptions{}).Lines[0]
	for _, b := range []int{4, 10} {
		if i, a := l.IndexAtX(l.CaretX(b)); i != b || a != AffinityStrong {
			t.Errorf("IndexAtX(CaretX(%d)) = %d/%d", b, i, a)
		}
	}

	// Steps inside a right-to-left ligature go from its right edge.
	const h = "אבג"
	l = &Line{Glyphs: []Glyph{{X: 0, Advance: 12, rtl: true, Cluster: 0}}, End: len(h), src: h, RightToLeft: true}
	i, a, xs := 0, AffinityStrong, []float32{}
	for {
		var ok bool
		if i, a, ok = l.MoveVisual(i, a, false); !ok {
			break
		}
		xs = append(xs, l.CaretXAffinity(i, a))
	}
	if !slices.EqualFunc(xs, []float32{8, 4, 0}, func(got, want float32) bool {
		return approx(got, want, 1e-6)
	}) {
		t.Errorf("ligature steps %v", xs)
	}
}

// A wrapped right-to-left line starts at the right; its trailing space
// hangs on the left, out of the line width.
func TestBidiWrapAndHang(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 20}
	const s = "אבג דהו זחט"
	full := fs.Layout(s, st, LayoutOptions{})
	two := fs.Layout("אבג דהו", st, LayoutOptions{})
	p := fs.Layout(s, st, LayoutOptions{MaxWidth: (two.Width + full.Width) / 2, Wrap: true})
	if got := lineTexts(p, s); !slices.Equal(got, []string{"אבג דהו ", "זחט"}) {
		t.Fatalf("lines %q", got)
	}
	l := &p.Lines[0]
	if want := two.Lines[0].Width; !l.RightToLeft || !approx(l.Width, want, 1e-3) {
		t.Fatalf("right to left %v width %v, want %v", l.RightToLeft, l.Width, want)
	}
	space := l.Glyphs[0]
	if space.Cluster != 13 || !approx(space.X, -space.Advance, 1e-3) || l.startPen != space.X {
		t.Errorf("hanging space %+v, start pen %v", space, l.startPen)
	}
	checkContiguous(t, l)
	if got := l.CaretX(l.Start); !approx(got, l.Width, 1e-3) {
		t.Errorf("CaretX(start) = %v, want %v", got, l.Width)
	}
	if got := l.CaretX(l.End); got != space.X {
		t.Errorf("CaretX(end) = %v, want %v", got, space.X)
	}
}

func TestBidiEllipsis(t *testing.T) {
	fs := newBidiFS(t)
	const s = "אבג דהו זחט טיכ"
	for _, size := range []float32{14, 20} {
		st := Style{Size: size}
		full := fs.Layout(s, st, LayoutOptions{})
		for w := float32(1); w < full.Width+4; w += 0.5 {
			p := fs.Layout(s, st, LayoutOptions{MaxWidth: w, Ellipsis: true})
			l := &p.Lines[0]
			if !Fits(l, w) {
				t.Fatalf("size %v width %v: line does not fit: width %v ink %v..%v", size, w, l.Width, l.InkLeft, l.InkRight)
			}
			if !ellipsized(l) {
				continue
			}
			// The ellipsis ends the paragraph: it is drawn on the left.
			if g := l.Glyphs[0]; g.Cluster != l.End || g.X != 0 {
				t.Fatalf("size %v width %v: first glyph %+v, end %d", size, w, g, l.End)
			}
			checkContiguous(t, l)
			if got := l.CaretX(l.End); got != l.Glyphs[0].Advance {
				t.Fatalf("size %v width %v: CaretX(end) %v next to the ellipsis %v", size, w, got, l.Glyphs[0].Advance)
			}
		}
	}
}

func TestBidiRelayoutIsStable(t *testing.T) {
	fs := newBidiFS(t)
	texts := []string{
		"שלום עולם, זהו טקסט ארוך (עם סוגריים) ומספרים 123 ו-abc באמצע.",
		"مرحبا بالعالم، هذا نص طويل بالعربية ١٢٣ مع some English words.",
		"Mixed: English then עברית and العربية, then back.",
	}
	for _, size := range []float32{14, 17.5} {
		st := Style{Size: size}
		for _, s := range texts {
			for w := float32(20); w < 500; w += 13.37 {
				p := fs.Layout(s, st, LayoutOptions{MaxWidth: w, Wrap: true})
				for i := range p.Lines {
					checkContiguousIfPlain(t, s, &p.Lines[i])
				}
				if p.Width > w {
					continue
				}
				q := fs.Layout(s, st, LayoutOptions{MaxWidth: p.Width, Wrap: true})
				if !slices.Equal(lineTexts(p, s), lineTexts(q, s)) {
					t.Fatalf("size %v width %v: %q relayout at %v gives %q", size, w, lineTexts(p, s), p.Width, lineTexts(q, s))
				}
			}
		}
	}
}

// checkContiguousIfPlain checks visual placement for lines without
// combining marks or Arabic letters, whose glyphs have no offsets.
func checkContiguousIfPlain(t *testing.T, s string, l *Line) {
	t.Helper()
	for _, r := range s[l.Start:l.End] {
		if r >= 0x0600 && r <= 0x06FF {
			return
		}
	}
	checkContiguous(t, l)
	// Every source cluster appears exactly once.
	seen := map[int]bool{}
	for _, c := range clusterOrder(l) {
		if seen[c] {
			t.Fatalf("cluster %d twice in %q: %v", c, s[l.Start:l.End], clusterOrder(l))
		}
		seen[c] = true
	}
}

func BenchmarkLayoutMissBidi(b *testing.B) {
	fs := newBidiFS(b)
	st := Style{Size: 17.5}.normalize()
	opt := LayoutOptions{MaxWidth: 200, Wrap: true, Ellipsis: true, MaxLines: 2}
	const s = "تم التعامل مع الطلب في 12ms path=/api/v1/items"
	b.ReportAllocs()
	for b.Loop() {
		fs.mu.Lock()
		fs.layoutShaped(fs.shape(s, nil, st), st, opt)
		fs.mu.Unlock()
	}
}

func TestParagraphDirectionFallback(t *testing.T) {
	fs := newBidiFS(t)
	for _, c := range []struct {
		s        string
		ltr, rtl bool
	}{
		{"", false, true}, {"123.?!", false, true}, {"😀", false, true},
		{"١٢٣", false, true}, {"\u2067abc\u2069", false, true},
		{"\u2066\u2067א\u2069abc", false, true},
		{"\u2067א\u2069 A", false, false}, {"\u2066A\u2069 א", true, true},
		{"\u202a0!\u202c", false, true}, {"abc\nא", false, false}, {"\nabc", false, true},
	} {
		for _, rtl := range []bool{true, false, true} {
			st := Style{Size: 20, FallbackRightToLeft: rtl}
			want := c.ltr
			if rtl {
				want = c.rtl
			}
			firstDirection := fs.RightToLeft(c.s, rtl)
			if got := fs.Layout(c.s, st, LayoutOptions{}).Lines[0].RightToLeft; got != want || firstDirection != want {
				t.Errorf("%q, fallback RTL %v: layout %v, first paragraph %v, want %v", c.s, rtl, got, firstDirection, want)
			}
		}
	}
	// Force is a distinct input to P2: the fallback has no effect.
	for _, d := range []bidi.Direction{bidi.LeftToRight, bidi.RightToLeft} {
		for _, s := range []string{"abc", "א", "12"} {
			for _, fallback := range []bool{false, true} {
				_, ps := fs.bidiLevels([]rune(s), d, fallback)
				got := len(ps) > 0 && ps[0].level&1 == 1
				if got != (d == bidi.RightToLeft) {
					t.Fatalf("%q: forced %v, fallback RTL %v, paragraphs %+v", s, d, fallback, ps)
				}
			}
		}
	}
}

func TestNeutralWrappedParagraphs(t *testing.T) {
	fs := newBidiFS(t)
	const s = "123 456 789 123\nabc\n\n?!"
	options := LayoutOptions{Wrap: true, MaxWidth: 48}
	for _, rtl := range []bool{false, true, false} {
		st := Style{Size: 20, FallbackRightToLeft: rtl}
		p := fs.LayoutRuns(s, []Run{{End: 3, Weight: 700}}, st, options)
		if len(p.Lines) < 6 {
			t.Fatalf("missing wrapped/empty lines: %d", len(p.Lines))
		}
		for _, l := range p.Lines {
			want := rtl && !strings.HasPrefix(s[l.Start:], "abc")
			if !Fits(&l, 48) || l.RightToLeft != want {
				t.Errorf("fallback RTL %v, line %q: fits %v, RTL %v; want %v", rtl, s[l.Start:l.End], Fits(&l, 48), l.RightToLeft, want)
			}
		}
	}
}

func TestFallbackOnHardLineAndParagraphBreaks(t *testing.T) {
	fs := newGoFS(t)
	for _, tc := range []struct {
		s    string
		want []bool
	}{
		{"12\u2028abc", []bool{false, false}},
		{"12\u2029abc", []bool{true, false}},
		{"12\u001cabc", []bool{true, false}},
		{"12\u001dabc", []bool{true, false}},
		{"12\u001eabc", []bool{true, false}},
	} {
		p := fs.Layout(tc.s, Style{Size: 14, FallbackRightToLeft: true}, LayoutOptions{})
		var got []bool
		for _, l := range p.Lines {
			got = append(got, l.RightToLeft)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q: right-to-left lines %v, want %v", tc.s, got, tc.want)
		}
	}
}

func TestStrongLTRAndASCIINeutralCodePoints(t *testing.T) {
	fs := newGoFS(t)
	var para bidi.Paragraph
	for r := rune(0); r <= 0x7F; r++ {
		if paragraphSeparator(r) {
			continue
		}
		runs := para.Segment([]rune{r, '\u200f', ' '}, bidi.Neutral)
		gotRTL := runs.Run(runs.NumRuns()-1).Level&1 != 0
		if strongLTR(r) {
			if gotRTL {
				t.Fatalf("strongLTR(%U) was resolved RTL", r)
			}
		} else {
			if !gotRTL {
				t.Fatalf("ASCII %U expected neutral->RTL fallback, resolved LTR", r)
			}
		}
	}
	for r := rune(0x4E00); r <= 0x9FFF; r++ {
		if !strongLTR(r) {
			t.Fatalf("expected strongLTR(%U) == true", r)
		}
		runs := para.Segment([]rune{r, '\u200f', ' '}, bidi.Neutral)
		if runs.Run(runs.NumRuns()-1).Level&1 != 0 {
			t.Fatalf("Han %U resolved RTL", r)
		}
	}
	if lv, ps := fs.bidiLevels([]rune(strings.Repeat("package main\nfunc f() {}\n", 2500)), bidi.Neutral, true); lv != nil || ps != nil {
		t.Fatalf("pure ASCII multiline document under fallbackRTL did not return (nil, nil)")
	}
}

func TestFallbackRTLFastPathMatchesReference(t *testing.T) {
	fs := newGoFS(t)
	// Reference baseWithRTLFallback always runs go-text Segment.
	refLevels := func(s string) ([]int8, []bidiPara, bool) {
		runes := []rune(s)
		levels := make([]int8, len(runes))
		var paras []bidiPara
		nonzero := false
		for a := 0; a < len(runes); {
			b := a
			for b < len(runes) {
				r := runes[b]
				b++
				if paragraphSeparator(r) {
					break
				}
			}
			probe := append([]rune(nil), runes[a:b]...)
			// Mirror pre-fast-path paragraphLevels + baseWithRTLFallback.
			lv := fs.paragraphLevels(probe, levels[a:b], bidi.Neutral, true)
			reorder := lv != 0 || slices.ContainsFunc(levels[a:b], func(l int8) bool { return l != 0 })
			nonzero = nonzero || reorder
			paras = append(paras, bidiPara{int32(b), lv, reorder})
			a = b
		}
		if !nonzero {
			return nil, nil, paras[0].level&1 != 0
		}
		return levels, paras, paras[0].level&1 != 0
	}

	cases := []string{
		"hello world",
		"hello world\n",
		"hello\n\nworld",
		"hello\r\nworld",
		"hello\r\n",
		"123\nabc",
		"abc\n123",
		"中文测试\nEnglish line",
		"é\n12",
		"©",
		"\u200ea",
		"\u2066ש\u2069a",
		"\u2066a\u2069",
		"   123",
	}
	for _, s := range cases {
		gotLv, gotPs := fs.bidiLevels([]rune(s), bidi.Neutral, true)
		wantLv, wantPs, wantRTL := refLevels(s)
		if !slices.Equal(gotLv, wantLv) || !slices.Equal(gotPs, wantPs) {
			t.Errorf("%q:\n  got  lv=%v ps=%+v\n  want lv=%v ps=%+v", s, gotLv, gotPs, wantLv, wantPs)
		}
		if gotRTL := fs.RightToLeft(s, true); gotRTL != wantRTL {
			t.Errorf("%q: RightToLeft(true) = %v, want %v", s, gotRTL, wantRTL)
		}
	}
}
