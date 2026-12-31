package text

import (
	"math"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestVisualZeroWidthMarks(t *testing.T) {
	const src = "א\u200e\u200fא"
	l := Line{src: src, End: len(src), RightToLeft: true, Glyphs: []Glyph{
		{Cluster: 8, rtl: true, Advance: 10},
		{Cluster: 5, rtl: true},
		{Cluster: 2},
		{Cluster: 0, rtl: true, Advance: 10},
	}}
	c := l.caretLine()
	if order, _ := c.visual(); !slices.Equal(order, []int{3, 2, 1, 0}) {
		t.Errorf("visual order = %v", order)
	}
	i, a := 0, AffinityStrong
	for _, want := range []struct {
		index    int
		affinity Affinity
	}{{2, AffinityBefore}, {2, AffinityAfter}, {8, AffinityBefore}, {10, AffinityBefore}} {
		var ok bool
		i, a, ok = l.MoveVisual(i, a, false)
		if !ok || i != want.index || a != want.affinity {
			t.Fatalf("move left = (%d,%d,%v), want %v", i, a, ok, want)
		}
	}
}

func TestVisualStrictOrdering(t *testing.T) {
	// All marks coincide. The first visual cluster holds two RTL marks.
	const src = "\u200f\u200e\u200f\u200f"
	l := Line{src: src, End: len(src), Glyphs: []Glyph{
		{Cluster: 6, rtl: true}, {Cluster: 3}, {Cluster: 0, rtl: true},
	}}
	c := l.caretLine()
	for _, a := range c.segs {
		for _, b := range c.segs {
			ab := compareVisual(a, b)
			if ab != -compareVisual(b, a) || (ab == 0) != (a == b) {
				t.Fatalf("inconsistent comparison of %d and %d", a.start, b.start)
			}
			for _, d := range c.segs {
				if ab < 0 && compareVisual(b, d) < 0 && compareVisual(a, d) >= 0 {
					t.Fatalf("non-transitive order at %d, %d, %d", a.start, b.start, d.start)
				}
			}
		}
	}
	var permute func(int)
	permute = func(k int) {
		if k == len(c.segs) {
			order, rank := c.visual()
			for v, want := range []int{9, 6, 3, 0} {
				i := order[v]
				if c.segs[i].start != want || rank[i] != v {
					t.Fatalf("segments %v: order %v, rank %v", c.segs, order, rank)
				}
			}
			return
		}
		for i := k; i < len(c.segs); i++ {
			c.segs[k], c.segs[i] = c.segs[i], c.segs[k]
			permute(k + 1)
			c.segs[k], c.segs[i] = c.segs[i], c.segs[k]
		}
	}
	permute(0)
}

func TestLigatureGraphemeCarets(t *testing.T) {
	for _, tc := range []struct {
		text  string
		rtl   bool
		stops []int
		x     []float32
	}{
		{"لَا", true, []int{0, 4, 6}, []float32{12, 6, 0}},
		{"éfi", false, []int{0, 3, 4, 5}, []float32{0, 4, 8, 12}},
		{"f界", false, []int{0, 1, 4}, []float32{0, 6, 12}},
	} {
		t.Run(tc.text, func(t *testing.T) {
			l := Line{src: tc.text, End: len(tc.text), RightToLeft: tc.rtl,
				Glyphs: []Glyph{{Advance: 12, rtl: tc.rtl}}}
			for k, off := range tc.stops {
				x := tc.x[k]
				if got := l.CaretX(off); got != x {
					t.Errorf("CaretX(%d) = %v, want %v", off, got, x)
				}
				for _, hit := range []float32{x - 1.5, x, x + 1.5} {
					if got, a := l.IndexAtX(hit); got != off || a != AffinityStrong {
						t.Errorf("IndexAtX(%v) = (%d,%v), want strong %d", hit, got, a, off)
					}
				}
				if k == 0 {
					continue
				}
				prev, x0 := tc.stops[k-1], tc.x[k-1]
				if got := l.CaretX(off - 1); got != x0 {
					t.Errorf("inside [%d,%d) caret = %v, want %v", prev, off, got, x0)
				}
				want := []Extent{{min(x0, x), max(x0, x)}}
				if got := l.RangeExtents(prev, off); !slices.Equal(got, want) {
					t.Errorf("RangeExtents(%d,%d) = %v, want %v", prev, off, got, want)
				}
			}
		})
	}
}

func assertLineMatchesCaretLine(t *testing.T, name string, l *Line) {
	t.Helper()
	c := l.caretLine()
	_, rank := c.visual()
	for i := l.Start - 2; i <= l.End+2; i++ {
		for _, a := range [...]Affinity{AffinityStrong, AffinityBefore, AffinityAfter} {
			gotX := l.CaretXAffinity(i, a)
			wantX := c.x(c.boundary(i), a)
			if math.Float32bits(gotX) != math.Float32bits(wantX) {
				t.Fatalf("%s CaretXAffinity(%d,%d) = %v, want %v", name, i, a, gotX, wantX)
			}
			for _, right := range []bool{true, false} {
				gi, ga, gok := l.MoveVisual(i, a, right)
				wi, wa, wok := refMoveVisual(&c, rank, i, a, right)
				if gi != wi || ga != wa || gok != wok {
					t.Fatalf("%s MoveVisual(%d,%d,%v) = (%d,%d,%v), want (%d,%d,%v)",
						name, i, a, right, gi, ga, gok, wi, wa, wok)
				}
			}
		}
	}

	probeX := []float32{-100, -1, 0, 1, 2.5, 5, 7.5, 10, 15, 20, 25, 30, 100,
		float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))}
	for _, seg := range c.segs {
		mid := (seg.left + seg.right) * 0.5
		probeX = append(probeX, seg.left, mid, seg.right)
	}
	for _, x := range probeX {
		gi, ga := l.IndexAtX(x)
		wi, wa := refIndexAtX(&c, x)
		if gi != wi || ga != wa {
			t.Fatalf("%s IndexAtX(%v) = (%d,%d), want (%d,%d)", name, x, gi, ga, wi, wa)
		}
	}

	for s := l.Start - 1; s <= l.End+1; s++ {
		for e := l.Start - 1; e <= l.End+1; e++ {
			got := l.RangeExtents(s, e)
			want := refRangeExtents(&c, s, e)
			if !extentsBitEqual(got, want) {
				t.Fatalf("%s RangeExtents(%d,%d) = %v, want %v", name, s, e, got, want)
			}
		}
	}
}

func extentsBitEqual(a, b []Extent) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Float32bits(a[i].Left) != math.Float32bits(b[i].Left) ||
			math.Float32bits(a[i].Right) != math.Float32bits(b[i].Right) {
			return false
		}
	}
	return true
}

func refIndexAtX(c *caretLine, x float32) (int, Affinity) {
	bestK, bestA, bestD, bestRank := 0, AffinityStrong, float32(-1), 0
	for k := 0; k <= len(c.segs); k++ {
		strong := c.x(k, AffinityStrong)
		for _, a := range [...]Affinity{AffinityStrong, AffinityBefore, AffinityAfter} {
			cx, rank := strong, 0
			if a != AffinityStrong {
				if cx = c.x(k, a); cx == strong {
					continue
				}
				rank = 1
				if s := k - 1; a == AffinityAfter {
					s = k
					if s < len(c.segs) && c.segs[s].rtl != c.l.RightToLeft {
						rank = 2
					}
				} else if s >= 0 && c.segs[s].rtl != c.l.RightToLeft {
					rank = 2
				}
			}
			d := cx - x
			if d < 0 {
				d = -d
			}
			if bestD < 0 || d < bestD || d == bestD && rank < bestRank {
				bestK, bestA, bestD, bestRank = k, a, d, rank
			}
		}
	}
	return c.index(bestK), bestA
}

func refMoveVisual(c *caretLine, rank []int, byteIndex int, a Affinity, right bool) (int, Affinity, bool) {
	order, _ := c.visual()
	k := c.boundary(byteIndex)
	n := len(c.segs)
	var v int
	if c.resolve(k, a) == AffinityBefore {
		switch {
		case k == 0 && c.l.RightToLeft:
			v = n
		case k == 0:
			v = 0
		case c.segs[k-1].rtl:
			v = rank[k-1]
		default:
			v = rank[k-1] + 1
		}
	} else {
		switch {
		case k == n && c.l.RightToLeft:
			v = 0
		case k == n:
			v = n
		case c.segs[k].rtl:
			v = rank[k] + 1
		default:
			v = rank[k]
		}
	}
	if right {
		if v >= len(order) {
			return byteIndex, a, false
		}
		s := c.segs[order[v]]
		if s.rtl {
			return s.start, AffinityAfter, true
		}
		return s.end, AffinityBefore, true
	}
	if v <= 0 {
		return byteIndex, a, false
	}
	s := c.segs[order[v-1]]
	if s.rtl {
		return s.end, AffinityBefore, true
	}
	return s.start, AffinityAfter, true
}

func refRangeExtents(c *caretLine, start, end int) []Extent {
	k0, k1 := c.boundary(start), c.boundary(end)
	if k0 >= k1 {
		return nil
	}
	out := make([]Extent, 0, k1-k0)
	for _, s := range c.segs[k0:k1] {
		out = append(out, Extent{s.left, s.right})
	}
	slices.SortFunc(out, compareExtentLeft)
	merged := out[:0]
	for _, e := range out {
		if k := len(merged) - 1; k >= 0 && e.Left <= merged[k].Right {
			merged[k].Right = max(merged[k].Right, e.Right)
			continue
		}
		merged = append(merged, e)
	}
	return merged
}

func TestCaretMonotonicLTREquivalence(t *testing.T) {
	padLine := Line{
		src:    "fi",
		End:    2,
		Glyphs: []Glyph{{Cluster: 0, Advance: 14}},
		extra: &lineExtra{
			glyphAdv: []lineGlyphAdv{{left: 0, right: 14, rawLeft: 2, rawRight: 12}},
		},
	}
	cases := []struct {
		name string
		line Line
	}{
		{"empty", Line{src: "", End: 0, startPen: 5}},
		{"ellipsis_only", Line{src: "ab", End: 2, startPen: 5, Glyphs: []Glyph{{Cluster: 2, Advance: 10}}}},
		{"leading_ellipsis", Line{src: "ab", End: 2, Glyphs: []Glyph{{Cluster: 2, Advance: 10}, {Cluster: 0, Advance: 8}, {Cluster: 1, Advance: 6}}}},
		{"plain_ltr", Line{src: "abcd", End: 4, Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 1, Advance: 0}, {Cluster: 2, Advance: 10}, {Cluster: 3, Advance: 5}}}},
		{"ligature_padding", padLine},
		{"no_leading_glyph", Line{src: "abcd", End: 4, Glyphs: []Glyph{{Cluster: 2, Advance: 10}}}},
		{"mid_grapheme_first_cluster", Line{src: "e\u0301", End: 3, Glyphs: []Glyph{{Cluster: 1, Advance: 10}}}},
		// Combo A: fallback mark merged with following ligature cluster.
		{"combo_a_fallback_ligature", Line{src: "e\u0301b", End: 4, Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 1, Advance: 12}}}},
		// Combo A across 3 clusters: base + combining mark + combining mark+next.
		{"combo_a_three_clusters", Line{src: "e\u0301\u0302b", End: 6, Glyphs: []Glyph{{Cluster: 0, Advance: 6}, {Cluster: 1, Advance: 4}, {Cluster: 3, Advance: 12}}}},
		// Combo B: ligature followed by fallback mark extending its last grapheme.
		{"combo_b_ligature_fallback", Line{src: "ae\u0301", End: 4, Glyphs: []Glyph{{Cluster: 0, Advance: 20}, {Cluster: 2, Advance: 10}}}},
		// Line with non-zero l.Start (absolute byte coordinates inside l.src).
		{"nonzero_start", Line{src: "XXe\u0301bYY", Start: 2, End: 6, startPen: 3, Glyphs: []Glyph{{Cluster: 2, Advance: 10}, {Cluster: 3, Advance: 12}}}},
		{"zero_width_grapheme", Line{src: "\u200d", End: 3, Glyphs: []Glyph{{Cluster: 0, Advance: 0}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, ok := tc.line.monotonicLTRBounds(); !ok {
				t.Fatalf("%s unexpectedly rejected by monotonicLTRBounds", tc.name)
			}
			assertLineMatchesCaretLine(t, tc.name, &tc.line)
		})
	}

	if runtime.GOOS != "js" {
		const n = 260
		src := strings.Repeat("a", n)
		glyphs := make([]Glyph, n)
		for i := range glyphs {
			glyphs[i] = Glyph{Cluster: i, Advance: 8}
		}
		longLine := Line{src: src, End: n, Glyphs: glyphs}
		dst := make([]Extent, 0, 1)
		if a := testing.AllocsPerRun(20, func() { _ = longLine.CaretXAffinity(130, AffinityBefore) }); a != 0 {
			t.Errorf("long LTR CaretXAffinity allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _ = longLine.IndexAtX(1040) }); a != 0 {
			t.Errorf("long LTR IndexAtX allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _, _ = longLine.MoveVisual(130, AffinityStrong, true) }); a != 0 {
			t.Errorf("long LTR MoveVisual allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { dst = longLine.AppendRangeExtents(dst[:0], 10, 250) }); a != 0 {
			t.Errorf("long LTR AppendRangeExtents allocs = %v, want 0", a)
		}
	}
}

func TestCaretMonotonicLTRRejections(t *testing.T) {
	nan := float32(math.NaN())
	cases := []struct {
		name string
		line Line
	}{
		{"rtl_base", Line{src: "ab", End: 2, RightToLeft: true, Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 1, Advance: 10}}}},
		{"rtl_glyph_in_ltr", Line{src: "ab", End: 2, Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 1, Advance: 10, rtl: true}}}},
		{"cluster_before_start", Line{src: "xab", Start: 1, End: 3, Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 1, Advance: 10}}}},
		{"cluster_out_of_order", Line{src: "ab", End: 2, Glyphs: []Glyph{{Cluster: 1, Advance: 10}, {Cluster: 0, Advance: 10}}}},
		{"negative_advance", Line{src: "ab", End: 2, Glyphs: []Glyph{{Cluster: 0, Advance: -6}, {Cluster: 1, Advance: -2}}}},
		{"inverted_padding", Line{src: "a", End: 1, Glyphs: []Glyph{{Cluster: 0, Advance: 10}}, extra: &lineExtra{glyphAdv: []lineGlyphAdv{{left: 0, right: 10, rawLeft: 8, rawRight: 2}}}}},
		{"nan_extent", Line{src: "a", End: 1, Glyphs: []Glyph{{Cluster: 0, Advance: nan}}}},
		{"infinite_sum_overflow", Line{src: "ab", End: 2, Glyphs: []Glyph{{Cluster: 0, Advance: 3e38}, {Cluster: 1, Advance: 3e38}}}},
		{"cluster_width_overflow", Line{src: "ab", End: 2, Glyphs: []Glyph{{Cluster: 0, Advance: 3e38}, {Cluster: 0, Advance: 3e38}}, extra: &lineExtra{glyphAdv: []lineGlyphAdv{{left: -3e38, right: 0, rawLeft: -3e38, rawRight: 0}, {left: 0, right: 3e38, rawLeft: 0, rawRight: 3e38}}}}},
		{"interior_ellipsis_gap", Line{src: "ab", End: 2, Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 2, Advance: 5}, {Cluster: 1, Advance: 10}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, ok := tc.line.monotonicLTRBounds(); ok {
				t.Fatalf("%s unexpectedly accepted by monotonicLTRBounds", tc.name)
			}
			assertLineMatchesCaretLine(t, tc.name, &tc.line)
		})
	}
}

func TestCaretBiDiInlineCapAndSlowPaths(t *testing.T) {
	// 1. segBuf overflow: 128 vs 129 graphemes in 1 RTL ligature cluster.
	makeSegLine := func(n int) Line {
		return Line{
			src:         strings.Repeat("a", n),
			End:         n,
			RightToLeft: true,
			Glyphs:      []Glyph{{Cluster: 0, Advance: float32(n * 4), rtl: true}},
		}
	}
	seg128, seg129 := makeSegLine(128), makeSegLine(129)
	assertLineMatchesCaretLine(t, "seg128", &seg128)
	assertLineMatchesCaretLine(t, "seg129", &seg129)

	// 2. clusterBuf overflow: 1 grapheme split across 128 vs 129 fallback clusters.
	makeClusterLine := func(n int) Line {
		src := "a" + strings.Repeat("\u0301", n-1)
		glyphs := make([]Glyph, 0, n)
		off := 0
		for i := range n {
			glyphs = append(glyphs, Glyph{Cluster: off, Advance: 2, rtl: true})
			if i == 0 {
				off++
			} else {
				off += 2
			}
		}
		return Line{src: src, End: len(src), RightToLeft: true, Glyphs: glyphs}
	}
	cls128, cls129 := makeClusterLine(128), makeClusterLine(129)
	assertLineMatchesCaretLine(t, "cls128", &cls128)
	assertLineMatchesCaretLine(t, "cls129", &cls129)

	// 3. extBuf overflow: 128 vs 129 graphemes in BiDi AppendRangeExtents.
	dst128 := make([]Extent, 0, 128)
	dst129 := make([]Extent, 0, 129)
	if got := seg128.AppendRangeExtents(dst128, 0, 128); len(got) != 1 {
		t.Fatalf("seg128 extents = %v", got)
	}
	if got := seg129.AppendRangeExtents(dst129, 0, 129); len(got) != 1 {
		t.Fatalf("seg129 extents = %v", got)
	}

	// 4. slotBuf overflow: 128 vs 129 graphemes in BiDi MoveVisual.
	if _, _, ok := seg128.MoveVisual(0, AffinityStrong, false); !ok {
		t.Fatal("seg128 MoveVisual left failed")
	}
	if _, _, ok := seg129.MoveVisual(0, AffinityStrong, false); !ok {
		t.Fatal("seg129 MoveVisual left failed")
	}

	if runtime.GOOS != "js" {
		if a := testing.AllocsPerRun(20, func() { _ = seg128.CaretXAffinity(64, AffinityStrong) }); a != 0 {
			t.Errorf("seg128 CaretXAffinity allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _ = cls128.CaretXAffinity(1, AffinityStrong) }); a != 0 {
			t.Errorf("cls128 CaretXAffinity allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { dst128 = seg128.AppendRangeExtents(dst128[:0], 0, 128) }); a != 0 {
			t.Errorf("seg128 AppendRangeExtents allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _, _ = seg128.MoveVisual(64, AffinityStrong, false) }); a != 0 {
			t.Errorf("seg128 MoveVisual allocs = %v, want 0", a)
		}
	}
}

func TestAppendRangeExtentsContract(t *testing.T) {
	// Prefix isolation: existing dst element touching the new suffix must NOT merge across.
	ltr := Line{
		src:    "e\u0301b",
		End:    4,
		Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 3, Advance: 10}},
	}
	prefix := make([]Extent, 1, 4)
	prefix[0] = Extent{0, 10}
	got := ltr.AppendRangeExtents(prefix, 0, 3)
	if len(got) != 2 || got[0] != (Extent{0, 10}) || got[1] != (Extent{0, 10}) {
		t.Fatalf("prefix merge leaked across dst[:base]: %v", got)
	}

	// Empty, reversed, and intra-grapheme ranges return dst unchanged.
	for _, r := range [][2]int{{0, 0}, {3, 0}, {0, 1}, {2, 2}, {-5, -1}, {10, 20}} {
		if out := ltr.AppendRangeExtents(prefix, r[0], r[1]); len(out) != 1 || out[0] != prefix[0] {
			t.Fatalf("range %v modified dst: %v", r, out)
		}
		if out := ltr.RangeExtents(r[0], r[1]); out != nil {
			t.Fatalf("RangeExtents%v = %v, want nil", r, out)
		}
	}

	// Zero-width grapheme retains Extent{x, x} when aligned s0 < s1.
	zw := Line{src: "\u200d", End: 3, Glyphs: []Glyph{{Cluster: 0, Advance: 0}}}
	if out := zw.RangeExtents(0, 3); !slices.Equal(out, []Extent{{0, 0}}) {
		t.Fatalf("zero-width RangeExtents = %v, want [{0 0}]", out)
	}

	// Non-zero l.Start line clamps and aligns in absolute byte coordinates.
	sub := Line{
		src:    "XXabYY",
		Start:  2,
		End:    4,
		Glyphs: []Glyph{{Cluster: 2, Advance: 6}, {Cluster: 3, Advance: 8}},
	}
	if out := sub.RangeExtents(0, 6); !slices.Equal(out, []Extent{{0, 14}}) {
		t.Fatalf("sub full RangeExtents = %v, want [{0 14}]", out)
	}
	if out := sub.RangeExtents(3, 2); out != nil {
		t.Fatalf("sub reversed RangeExtents = %v, want nil", out)
	}

	// Capacity-insufficient dst grows properly and preserves prefix.
	small := []Extent{{99, 100}}
	grown := ltr.AppendRangeExtents(small, 0, 4)
	if !slices.Equal(grown, []Extent{{99, 100}, {0, 20}}) {
		t.Fatalf("grown AppendRangeExtents = %v", grown)
	}

	// BiDi multi-interval merge.
	bidi := Line{
		src:    "abא",
		End:    4,
		Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 2, Advance: 10, rtl: true}, {Cluster: 1, Advance: 10}},
	}
	wantBiDi := []Extent{{0, 10}, {20, 30}}
	if out := bidi.RangeExtents(0, 4); !slices.Equal(out, []Extent{{0, 30}}) {
		t.Fatalf("bidi full = %v", out)
	}
	if out := bidi.RangeExtents(0, 2); !slices.Equal(out, wantBiDi) {
		t.Fatalf("bidi split = %v, want %v", out, wantBiDi)
	}
}

func TestRangeBoxesEquivalenceAndAllocs(t *testing.T) {
	l := Line{
		src:    "abא",
		End:    4,
		Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 2, Advance: 10, rtl: true}, {Cluster: 1, Advance: 10}},
	}
	offsets := []int{-1, 0, 1, 1, 2, 4, 10}
	var got []Extent
	for box := range l.RangeBoxes(offsets) {
		got = append(got, box)
	}
	c := l.caretLine()
	var want []Extent
	for i := 1; i < len(offsets); i++ {
		s, e := c.boundary(offsets[i-1]), c.boundary(offsets[i])
		x := c.x(s, AffinityBefore)
		b := Extent{x, x}
		if s < e {
			g := c.segs[s]
			b = Extent{g.left, g.right}
			for _, g := range c.segs[s+1 : e] {
				b.Left, b.Right = min(b.Left, g.left), max(b.Right, g.right)
			}
		}
		want = append(want, b)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("RangeBoxes = %v, want %v", got, want)
	}

	// Early break must stop immediately without panicking.
	for range l.RangeBoxes(offsets) {
		break
	}

	if runtime.GOOS != "js" {
		if a := testing.AllocsPerRun(20, func() {
			var sink float32
			for box := range l.RangeBoxes(offsets) {
				sink += box.Right - box.Left
			}
			_ = sink
		}); a != 0 {
			t.Errorf("inlined RangeBoxes allocs = %v, want 0", a)
		}
	}
}

func TestBlocksCaretVirtualAndZeroAllocs(t *testing.T) {
	makeBlocks := func(emptyRTL bool) *Blocks {
		const s0 = "abcd\n"
		const s1 = "efgh\n"
		const s2 = "ijkl\n"
		p0 := &Paragraph{
			Lines: []Line{
				{src: s0, Start: 0, End: 2, top: 0, Height: 10, Glyphs: []Glyph{{Cluster: 0, Advance: 8}, {Cluster: 1, Advance: 8}}},
				{src: s0, Start: 2, End: 4, top: 10, Height: 10, Glyphs: []Glyph{{Cluster: 2, Advance: 8}, {Cluster: 3, Advance: 8}}},
			},
			Height: 20,
		}
		p1 := &Paragraph{
			Lines: []Line{
				{src: s1, Start: 0, End: 4, top: 0, Height: 10, Glyphs: []Glyph{{Cluster: 0, Advance: 8}, {Cluster: 1, Advance: 8}, {Cluster: 2, Advance: 8}, {Cluster: 3, Advance: 8}}},
			},
			Height: 10,
		}
		p2 := &Paragraph{
			Lines: []Line{
				{src: s2, Start: 0, End: 4, top: 0, Height: 10, Glyphs: []Glyph{{Cluster: 0, Advance: 8}, {Cluster: 1, Advance: 8}, {Cluster: 2, Advance: 8}, {Cluster: 3, Advance: 8}}},
			},
			Height:           10,
			EmptyRightToLeft: emptyRTL,
		}
		return &Blocks{
			s:      s0 + s1 + s2,
			height: 40,
			lines:  4,
			paras: []block{
				{start: 0, top: 0, height: 20, p: p0},
				{start: len(s0), top: 20, height: 10, p: p1},
				{start: len(s0) + len(s1), top: 30, height: 10, p: p2},
			},
		}
	}

	bLTR := makeBlocks(false)
	bRTL := makeBlocks(true)
	shift := func(l *Line) float32 {
		if l.RightToLeft {
			return 24
		}
		return 12
	}

	// Binary search hit tests across multiple paragraphs and bounds.
	if got := bLTR.ParagraphAt(-1); got != 0 {
		t.Fatalf("ParagraphAt(-1) = %d, want 0", got)
	}
	if got := bLTR.ParagraphAt(0); got != 0 {
		t.Fatalf("ParagraphAt(0) = %d, want 0", got)
	}
	if got := bLTR.ParagraphAt(5); got != 1 {
		t.Fatalf("ParagraphAt(5) = %d, want 1", got)
	}
	if got := bLTR.ParagraphAt(10); got != 2 {
		t.Fatalf("ParagraphAt(10) = %d, want 2", got)
	}
	if got := bLTR.ParagraphAt(100); got != 2 {
		t.Fatalf("ParagraphAt(100) = %d, want 2", got)
	}
	if got := bLTR.ParagraphAtY(-1); got != -1 {
		t.Fatalf("ParagraphAtY(-1) = %d, want -1", got)
	}
	if got := bLTR.ParagraphAtY(0); got != 0 {
		t.Fatalf("ParagraphAtY(0) = %d, want 0", got)
	}
	if got := bLTR.ParagraphAtY(25); got != 1 {
		t.Fatalf("ParagraphAtY(25) = %d, want 1", got)
	}
	if got := bLTR.ParagraphAtY(35); got != 2 {
		t.Fatalf("ParagraphAtY(35) = %d, want 2", got)
	}
	if got := bLTR.ParagraphAtY(40); got != 3 {
		t.Fatalf("ParagraphAtY(40) = %d, want 3", got)
	}

	// Virtual empty line: LTR shift, RTL shift, and nil shift.
	end := len(bLTR.Text())
	if x, y := bLTR.Caret(end, AffinityStrong, shift); x != 12 || y != 40 {
		t.Fatalf("virtual LTR Caret = (%v, %v), want (12, 40)", x, y)
	}
	if x, y := bRTL.Caret(end, AffinityStrong, shift); x != 24 || y != 40 {
		t.Fatalf("virtual RTL Caret = (%v, %v), want (24, 40)", x, y)
	}
	if x, y := bLTR.Caret(end, AffinityStrong, nil); x != 0 || y != 40 {
		t.Fatalf("virtual nil-shift Caret = (%v, %v), want (0, 40)", x, y)
	}

	// Soft-wrap end handling via VerticalAt and CrossLine.
	if i, a := bLTR.VerticalAt(3, AffinityStrong, -1, 100, nil); i != 1 || a != AffinityAfter {
		t.Fatalf("soft-wrap VerticalAt up = (%d, %d), want (1, %d)", i, a, AffinityAfter)
	}
	if i, a, ok := bLTR.CrossLine(0, 1, false); !ok || i != 1 || a != AffinityAfter {
		t.Fatalf("soft-wrap CrossLine left = (%d, %d, %v), want (1, %d, true)", i, a, ok, AffinityAfter)
	}

	if runtime.GOOS != "js" {
		if a := testing.AllocsPerRun(20, func() { _, _ = bLTR.Caret(end, AffinityStrong, shift) }); a != 0 {
			t.Errorf("virtual LTR Caret allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _ = bRTL.Caret(end, AffinityStrong, shift) }); a != 0 {
			t.Errorf("virtual RTL Caret allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _ = bLTR.Caret(7, AffinityStrong, shift) }); a != 0 {
			t.Errorf("mid Caret allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _ = bLTR.IndexAt(20, 25, shift) }); a != 0 {
			t.Errorf("IndexAt allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _, _ = bLTR.LineOf(7, AffinityStrong) }); a != 0 {
			t.Errorf("LineOf allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _ = bLTR.VerticalAt(7, AffinityStrong, -1, 28, shift) }); a != 0 {
			t.Errorf("VerticalAt allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() { _, _, _ = bLTR.CrossLine(0, 1, false) }); a != 0 {
			t.Errorf("CrossLine allocs = %v, want 0", a)
		}
	}
}

func TestLineFirstVisualSpan(t *testing.T) {
	// Monotonic LTR line with multi-byte grapheme ("e\u0301").
	ltrSrc := "ab" + "e\u0301" + "z"
	ltr := Line{
		src: ltrSrc,
		End: len(ltrSrc),
		Glyphs: []Glyph{
			{Cluster: 0, Advance: 10},
			{Cluster: 1, Advance: 10},
			{Cluster: 2, Advance: 12},
			{Cluster: 5, Advance: 8},
		},
	}
	if x0, x1, first, last, ok := ltr.FirstVisualSpan(0, len(ltrSrc)); !ok || x0 != 0 || x1 != 40 || first != 0 || last != len(ltrSrc) {
		t.Fatalf("LTR full = (%v,%v,%d,%d,%v), want (0,40,0,%d,true)", x0, x1, first, last, ok, len(ltrSrc))
	}
	if x0, x1, first, last, ok := ltr.FirstVisualSpan(1, 5); !ok || x0 != 10 || x1 != 32 || first != 1 || last != 5 {
		t.Fatalf("LTR sub = (%v,%v,%d,%d,%v), want (10,32,1,5,true)", x0, x1, first, last, ok)
	}
	// Empty, reversed, out-of-range, and inside a single multi-byte grapheme.
	if _, _, _, _, ok := ltr.FirstVisualSpan(2, 2); ok {
		t.Fatal("empty range should return ok=false")
	}
	if _, _, _, _, ok := ltr.FirstVisualSpan(4, 2); ok {
		t.Fatal("reversed range should return ok=false")
	}
	if _, _, _, _, ok := ltr.FirstVisualSpan(2, 3); ok {
		t.Fatal("range inside single grapheme should return ok=false")
	}

	// BiDi line: LTR paragraph "abאבc" -> visual order a(0), b(1), ב(2), א(3), c(4).
	bidiSrc := "abאבc"
	offAlef := len("ab")
	offBet := len("abא")
	offC := len("abאב")
	bidi := Line{
		src: bidiSrc,
		End: len(bidiSrc),
		Glyphs: []Glyph{
			{Cluster: 0, Advance: 10},
			{Cluster: 1, Advance: 10},
			{Cluster: offBet, Advance: 10, rtl: true},
			{Cluster: offAlef, Advance: 10, rtl: true},
			{Cluster: offC, Advance: 10},
		},
	}
	// Full range "abאבc" has visual ranks [0,1,3,2,4], forming one visually contiguous span [0, 50].
	if x0, x1, first, last, ok := bidi.FirstVisualSpan(0, len(bidiSrc)); !ok || x0 != 0 || x1 != 50 || first != 0 || last != len(bidiSrc) {
		t.Fatalf("BiDi full contiguous span = (%v,%v,%d,%d,%v), want (0,50,0,%d,true)", x0, x1, first, last, ok, len(bidiSrc))
	}
	// Prefix "abא" has visual ranks [0,1,3] (gap at visual slot 2 = 'ב'), so longest contiguous prefix stops at "ab".
	if x0, x1, first, last, ok := bidi.FirstVisualSpan(0, offBet); !ok || x0 != 0 || x1 != 20 || first != 0 || last != offAlef {
		t.Fatalf("BiDi gapped prefix = (%v,%v,%d,%d,%v), want (0,20,0,%d,true)", x0, x1, first, last, ok, offAlef)
	}
	// Classic [0, 2, 1] rank pattern ("aאב"): full range is visually contiguous [0, 30], while "aא" stops at "a".
	bidi021Src := "aאב"
	off021Alef := 1
	off021Bet := 1 + len("א")
	bidi021 := Line{
		src: bidi021Src,
		End: len(bidi021Src),
		Glyphs: []Glyph{
			{Cluster: 0, Advance: 10},
			{Cluster: off021Bet, Advance: 10, rtl: true},
			{Cluster: off021Alef, Advance: 10, rtl: true},
		},
	}
	if x0, x1, first, last, ok := bidi021.FirstVisualSpan(0, len(bidi021Src)); !ok || x0 != 0 || x1 != 30 || first != 0 || last != len(bidi021Src) {
		t.Fatalf("BiDi [0,2,1] full = (%v,%v,%d,%d,%v), want (0,30,0,%d,true)", x0, x1, first, last, ok, len(bidi021Src))
	}
	if x0, x1, first, last, ok := bidi021.FirstVisualSpan(0, off021Bet); !ok || x0 != 0 || x1 != 10 || first != 0 || last != off021Alef {
		t.Fatalf("BiDi [0,2,1] gapped = (%v,%v,%d,%d,%v), want (0,10,0,%d,true)", x0, x1, first, last, ok, off021Alef)
	}
	// Continuing from offAlef covers contiguous RTL run "אב" (ranks 3, 2) -> [20, 40].
	if x0, x1, first, last, ok := bidi.FirstVisualSpan(offAlef, offC); !ok || x0 != 20 || x1 != 40 || first != offAlef || last != offC {
		t.Fatalf("BiDi RTL run = (%v,%v,%d,%d,%v), want (20,40,%d,%d,true)", x0, x1, first, last, ok, offAlef, offC)
	}
	// Querying across RTL+LTR "אבc" has ranks {3, 2, 4} = visual [2..4], visually contiguous [20, 50].
	if x0, x1, first, last, ok := bidi.FirstVisualSpan(offAlef, len(bidiSrc)); !ok || x0 != 20 || x1 != 50 || first != offAlef || last != len(bidiSrc) {
		t.Fatalf("BiDi RTL+LTR contiguous = (%v,%v,%d,%d,%v), want (20,50,%d,%d,true)", x0, x1, first, last, ok, offAlef, len(bidiSrc))
	}
	// Inside multi-byte grapheme on non-monotonic line returns ok=false.
	if _, _, _, _, ok := bidi.FirstVisualSpan(offAlef, offAlef+1); ok {
		t.Fatal("BiDi range inside single grapheme should return ok=false")
	}

	// A physical gap between visually adjacent segments ends the span, as in RangeExtents.
	gapped := Line{src: "ab", End: 2, Glyphs: []Glyph{{Cluster: 0, Advance: 10}, {Cluster: 2, Advance: 5}, {Cluster: 1, Advance: 10}}}
	for _, rng := range [][2]int{{0, 2}, {0, 1}, {1, 2}} {
		want := gapped.RangeExtents(rng[0], rng[1])[0]
		x0, x1, first, last, ok := gapped.FirstVisualSpan(rng[0], rng[1])
		if !ok || (Extent{x0, x1}) != want || first != rng[0] || last != first+1 {
			t.Fatalf("gapped %v = (%v,%v,%d,%d,%v), want %+v over one byte", rng, x0, x1, first, last, ok, want)
		}
	}

	// D3612 boundary: RTL lines at caretInlineCap (128, stack fast path) and 129 (heap slow path).
	makeRTL := func(n int) Line {
		var sb strings.Builder
		glyphs := make([]Glyph, n)
		for range n {
			sb.WriteString("א")
		}
		s := sb.String()
		for v := range n {
			logical := n - 1 - v
			glyphs[v] = Glyph{Cluster: logical * len("א"), Advance: 8, rtl: true}
		}
		return Line{src: s, End: len(s), RightToLeft: true, Glyphs: glyphs}
	}
	rtl128 := makeRTL(caretInlineCap)
	if x0, x1, first, last, ok := rtl128.FirstVisualSpan(0, rtl128.End); !ok || x0 != 0 || x1 != float32(caretInlineCap*8) || first != 0 || last != rtl128.End {
		t.Fatalf("RTL 128 = (%v,%v,%d,%d,%v)", x0, x1, first, last, ok)
	}
	rtl129 := makeRTL(caretInlineCap + 1)
	if x0, x1, first, last, ok := rtl129.FirstVisualSpan(0, rtl129.End); !ok || x0 != 0 || x1 != float32((caretInlineCap+1)*8) || first != 0 || last != rtl129.End {
		t.Fatalf("RTL 129 = (%v,%v,%d,%d,%v)", x0, x1, first, last, ok)
	}

	if runtime.GOOS != "js" {
		if a := testing.AllocsPerRun(20, func() {
			_, _, _, _, _ = ltr.FirstVisualSpan(0, len(ltrSrc))
		}); a != 0 {
			t.Errorf("LTR FirstVisualSpan allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() {
			_, _, _, _, _ = bidi.FirstVisualSpan(0, len(bidiSrc))
		}); a != 0 {
			t.Errorf("BiDi FirstVisualSpan allocs = %v, want 0", a)
		}
		if a := testing.AllocsPerRun(20, func() {
			_, _, _, _, _ = rtl128.FirstVisualSpan(0, rtl128.End)
		}); a != 0 {
			t.Errorf("RTL 128 FirstVisualSpan allocs = %v, want 0", a)
		}
	}
}
