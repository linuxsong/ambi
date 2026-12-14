package text

import (
	"slices"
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
