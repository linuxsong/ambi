// Partly ported from Taffy (MIT), commit 0064bd5, tests/hand_written/measure.rs,
// rounding.rs, root_constraints.rs and min_max_overrides.rs.

package layout

import (
	"math"
	"strings"
	"testing"
	"unsafe"
)

func lengthSize(w, h float32) Size[Dimension] {
	return Size[Dimension]{Width: Length(w), Height: Length(h)}
}

func edges(d Dimension) Rect[Dimension] { return Rect[Dimension]{Left: d, Right: d, Top: d, Bottom: d} }

func maxContentAvailable() Size[AvailableSpace] {
	return Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()}
}

func definiteAvailable(w, h float32) Size[AvailableSpace] {
	return Size[AvailableSpace]{Width: Definite(w), Height: Definite(h)}
}

// fixedMeasure mirrors TestNodeContext::fixed in Taffy's test helpers.
func fixedMeasure(w, h float32) MeasureFunc {
	return func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
		return Size[float32]{Width: w, Height: h}
	}
}

func mustCompute(t *testing.T, tree *Tree, root NodeID, available Size[AvailableSpace], opts Options) {
	t.Helper()
	if err := tree.Compute(root, available, opts); err != nil {
		t.Fatal(err)
	}
}

func expectSize(t *testing.T, tree *Tree, id NodeID, w, h float32) {
	t.Helper()
	if got := tree.Layout(id).Size; got.Width != w || got.Height != h {
		t.Errorf("node %d size = %vx%v, want %vx%v", id, got.Width, got.Height, w, h)
	}
}

func expectLocation(t *testing.T, tree *Tree, id NodeID, x, y float32) {
	t.Helper()
	if got := tree.Layout(id).Location; got.X != x || got.Y != y {
		t.Errorf("node %d location = (%v, %v), want (%v, %v)", id, got.X, got.Y, x, y)
	}
}

// Ported from Taffy's tests/hand_written/measure.rs.
func TestMeasureTaffyHandWritten(t *testing.T) {
	rounding := Options{RoundingScale: 1}

	t.Run("measure_root", func(t *testing.T) {
		tree := NewTree()
		node := tree.NewLeaf(DefaultStyle(), fixedMeasure(100, 100))
		mustCompute(t, tree, node, maxContentAvailable(), rounding)
		expectSize(t, tree, node, 100, 100)
	})

	t.Run("measure_child_constraint_padding_parent", func(t *testing.T) {
		tree := NewTree()
		child := tree.NewLeaf(DefaultStyle(), fixedMeasure(100, 100))
		s := DefaultStyle()
		s.Size.Width = Length(50)
		s.Padding = edges(Length(10))
		node := tree.NewNode(s, child)
		mustCompute(t, tree, node, maxContentAvailable(), rounding)
		expectLocation(t, tree, node, 0, 0)
		expectSize(t, tree, node, 50, 120)
		expectLocation(t, tree, child, 10, 10)
		expectSize(t, tree, child, 100, 100)
	})

	t.Run("measure_child_with_flex_shrink", func(t *testing.T) {
		tree := NewTree()
		s0 := DefaultStyle()
		s0.Size = lengthSize(50, 50)
		s0.FlexShrink = 0
		child0 := tree.NewLeaf(s0, nil)
		child1 := tree.NewLeaf(DefaultStyle(), fixedMeasure(100, 50))
		s := DefaultStyle()
		s.Size.Width = Length(100)
		node := tree.NewNode(s, child0, child1)
		mustCompute(t, tree, node, maxContentAvailable(), rounding)
		expectSize(t, tree, child1, 100, 50)
	})

	t.Run("remeasure_child_after_growing", func(t *testing.T) {
		// TestNodeContext::aspect_ratio(10, 2): height = width * 2.
		aspect := MeasureFunc(func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
			w := known.Width
			if w != w {
				w = 10
			}
			h := known.Height
			if h != h {
				h = w * 2
			}
			return Size[float32]{Width: w, Height: h}
		})
		tree := NewTree()
		s0 := DefaultStyle()
		s0.Size = lengthSize(50, 50)
		child0 := tree.NewLeaf(s0, nil)
		s1 := DefaultStyle()
		s1.FlexGrow = 1
		child1 := tree.NewLeaf(s1, aspect)
		s := DefaultStyle()
		s.Size.Width = Length(100)
		s.AlignItems = AlignItemsStart
		node := tree.NewNode(s, child0, child1)
		mustCompute(t, tree, node, maxContentAvailable(), rounding)
		expectSize(t, tree, child1, 50, 100)
	})

	t.Run("flex_basis_overrides_measure", func(t *testing.T) {
		tree := NewTree()
		s0 := DefaultStyle()
		s0.FlexBasis = Length(50)
		s0.FlexGrow = 1
		child0 := tree.NewLeaf(s0, nil)
		child1 := tree.NewLeaf(s0, fixedMeasure(100, 100))
		s := DefaultStyle()
		s.Size = lengthSize(200, 100)
		node := tree.NewNode(s, child0, child1)
		mustCompute(t, tree, node, maxContentAvailable(), rounding)
		expectSize(t, tree, child0, 100, 100)
		expectSize(t, tree, child1, 100, 100)
	})

	t.Run("stretch_overrides_measure", func(t *testing.T) {
		tree := NewTree()
		child := tree.NewLeaf(DefaultStyle(), fixedMeasure(50, 50))
		s := DefaultStyle()
		s.Size = lengthSize(100, 100)
		node := tree.NewNode(s, child)
		mustCompute(t, tree, node, maxContentAvailable(), rounding)
		expectSize(t, tree, child, 50, 100)
	})

	t.Run("explicit_min_main_size_skips_min_content_measurement", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.MinSize.Width = Length(10)
		child := tree.NewLeaf(s, MeasureFunc(func(_ Size[float32], available Size[AvailableSpace]) Size[float32] {
			if available.Width.Kind == AvailableMinContent {
				t.Error("measured under a min-content constraint")
			}
			return Size[float32]{Width: 10, Height: 10}
		}))
		root := tree.NewNode(DefaultStyle(), child)
		mustCompute(t, tree, root, maxContentAvailable(), rounding)
	})

	t.Run("measure_absolute_child", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Position = PositionAbsolute
		child := tree.NewLeaf(s, fixedMeasure(50, 50))
		ps := DefaultStyle()
		ps.Size = lengthSize(100, 100)
		node := tree.NewNode(ps, child)
		mustCompute(t, tree, node, maxContentAvailable(), rounding)
		expectSize(t, tree, child, 50, 50)
	})
}

// wrapMeasure measures a text-like leaf of `words` words, each 20 wide and
// 10 tall, which wraps at word boundaries: its height depends on the width
// it is given.
func wrapMeasure(words int, knownWidths *[]float32) MeasureFunc {
	const wordWidth, lineHeight = 20, 10
	return func(known Size[float32], available Size[AvailableSpace]) Size[float32] {
		if knownWidths != nil {
			*knownWidths = append(*knownWidths, known.Width)
		}
		var limit float32
		switch {
		case known.Width == known.Width:
			limit = known.Width
		case available.Width.Kind == AvailableDefinite:
			limit = available.Width.Value
		case available.Width.Kind == AvailableMinContent:
			limit = 0
		default:
			limit = float32(math.Inf(1))
		}
		perLine := words
		if limit < float32(words*wordWidth) {
			perLine = max(1, int(limit/wordWidth))
		}
		lines := (words + perLine - 1) / perLine
		w := float32(perLine * wordWidth)
		if known.Width == known.Width {
			w = known.Width
		}
		return Size[float32]{Width: w, Height: float32(lines * lineHeight)}
	}
}

func TestMeasureWrappingText(t *testing.T) {
	t.Run("column stretch gives the text a definite width", func(t *testing.T) {
		tree := NewTree()
		text := tree.NewLeaf(DefaultStyle(), wrapMeasure(10, nil))
		s := DefaultStyle()
		s.FlexDirection = FlexDirectionColumn
		s.Size.Width = Length(100)
		root := tree.NewNode(s, text)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		expectSize(t, tree, text, 100, 20)
		expectSize(t, tree, root, 100, 20)
	})

	t.Run("row item shrinks and wraps", func(t *testing.T) {
		var knownWidths []float32
		tree := NewTree()
		text := tree.NewLeaf(DefaultStyle(), wrapMeasure(10, &knownWidths))
		s := DefaultStyle()
		s.Size.Width = Length(100)
		root := tree.NewNode(s, text)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		expectSize(t, tree, text, 100, 20)
		expectSize(t, tree, root, 100, 20)
		sawUnknown, sawKnown := false, false
		for _, w := range knownWidths {
			if w != w {
				sawUnknown = true
			} else if w == 100 {
				sawKnown = true
			}
		}
		if !sawUnknown || !sawKnown {
			t.Errorf("measure known widths = %v; want both NaN (unknown) and 100", knownWidths)
		}
	})

	t.Run("two items share the line", func(t *testing.T) {
		tree := NewTree()
		a := tree.NewLeaf(DefaultStyle(), wrapMeasure(10, nil))
		b := tree.NewLeaf(DefaultStyle(), wrapMeasure(10, nil))
		s := DefaultStyle()
		s.Size.Width = Length(100)
		root := tree.NewNode(s, a, b)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		expectSize(t, tree, a, 50, 50)
		expectSize(t, tree, b, 50, 50)
		expectLocation(t, tree, b, 50, 0)
		expectSize(t, tree, root, 100, 50)
	})

	t.Run("max-content", func(t *testing.T) {
		tree := NewTree()
		text := tree.NewLeaf(DefaultStyle(), wrapMeasure(10, nil))
		root := tree.NewNode(DefaultStyle(), text)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		expectSize(t, tree, root, 200, 10)
	})

	t.Run("min-content", func(t *testing.T) {
		tree := NewTree()
		text := tree.NewLeaf(DefaultStyle(), wrapMeasure(10, nil))
		root := tree.NewNode(DefaultStyle(), text)
		mustCompute(t, tree, root, Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}, Options{})
		expectSize(t, tree, root, 20, 100)
	})

	t.Run("definite viewport", func(t *testing.T) {
		// Like Taffy, an auto-sized flex root is sized from its items' flex
		// basis (here the max-content width), so the root is sized to the
		// viewport explicitly.
		tree := NewTree()
		text := tree.NewLeaf(DefaultStyle(), wrapMeasure(10, nil))
		rs := DefaultStyle()
		rs.Size.Width = Percent(100)
		root := tree.NewNode(rs, text)
		mustCompute(t, tree, root, definiteAvailable(60, 500), Options{})
		expectSize(t, tree, text, 60, 40)
	})

	t.Run("padded text wraps at its content width", func(t *testing.T) {
		// Known widths passed to the measure function are content-box
		// widths (a deliberate deviation from Taffy, which passes the
		// border-box width here).
		var knownWidths []float32
		tree := NewTree()
		ts := DefaultStyle()
		ts.Padding = edges(Length(10))
		text := tree.NewLeaf(ts, wrapMeasure(10, &knownWidths))
		s := DefaultStyle()
		s.FlexDirection = FlexDirectionColumn
		s.Size.Width = Length(100)
		root := tree.NewNode(s, text)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		// 80 wide content: 4 words per line, 3 lines.
		expectSize(t, tree, text, 100, 50)
		for _, w := range knownWidths {
			if w == w && w != 80 {
				t.Errorf("measure got known width %v, want the 80px content width", w)
			}
		}
	})

	t.Run("NaN result is treated as zero", func(t *testing.T) {
		tree := NewTree()
		nan := float32(math.NaN())
		leaf := tree.NewLeaf(DefaultStyle(), fixedMeasure(nan, 10))
		root := tree.NewNode(DefaultStyle(), leaf)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		expectSize(t, tree, leaf, 0, 10)
	})
}

func TestPercentSizes(t *testing.T) {
	tree := NewTree()
	sa := DefaultStyle()
	sa.Size = Size[Dimension]{Width: Percent(50), Height: Percent(50)}
	a := tree.NewLeaf(sa, nil)

	sb := DefaultStyle()
	sb.Size.Width = Percent(25)
	sb.Margin.Left = Percent(10)
	sb.Padding.Top = Percent(10) // vertical padding percentages resolve against the width
	b := tree.NewLeaf(sb, nil)

	sc := DefaultStyle()
	sc.Position = PositionAbsolute
	sc.Inset = Rect[Dimension]{Left: Percent(50), Top: Percent(10), Right: Auto(), Bottom: Auto()}
	sc.Size = Size[Dimension]{Width: Percent(25), Height: Percent(50)}
	c := tree.NewLeaf(sc, nil)

	sr := DefaultStyle()
	sr.Size = lengthSize(200, 100)
	sr.Padding = edges(Length(10))
	root := tree.NewNode(sr, a, b, c)
	mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: 1})

	// The content box is 180x80.
	expectLocation(t, tree, a, 10, 10)
	expectSize(t, tree, a, 90, 40)
	expectLocation(t, tree, b, 118, 10)
	expectSize(t, tree, b, 45, 80)
	if got := tree.Layout(b).Padding.Top; got != 18 {
		t.Errorf("percentage padding-top = %v, want 18", got)
	}
	if got := tree.Layout(b).Margin.Left; got != 18 {
		t.Errorf("percentage margin-left = %v, want 18", got)
	}
	// Absolute boxes resolve against the padding box (200x100).
	expectLocation(t, tree, c, 100, 10)
	expectSize(t, tree, c, 50, 50)

	t.Run("indefinite percentage basis behaves as auto", func(t *testing.T) {
		tree := NewTree()
		sp := DefaultStyle()
		sp.Size.Height = Percent(50)
		pct := tree.NewLeaf(sp, nil)
		sf := DefaultStyle()
		sf.Size.Height = Length(30)
		fixed := tree.NewLeaf(sf, nil)
		sr := DefaultStyle()
		sr.FlexDirection = FlexDirectionColumn
		sr.Size.Width = Length(100)
		root := tree.NewNode(sr, pct, fixed)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		expectSize(t, tree, pct, 100, 0)
		expectSize(t, tree, root, 100, 30)
	})

	t.Run("root percentage resolves against the viewport", func(t *testing.T) {
		// Ported from Taffy's root_constraints.rs.
		tree := NewTree()
		s := DefaultStyle()
		s.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
		node := tree.NewLeaf(s, nil)
		mustCompute(t, tree, node, definiteAvailable(100, 200), Options{RoundingScale: 1})
		expectSize(t, tree, node, 100, 200)
	})
}

// Ported from Taffy's min_max_overrides.rs and root_constraints.rs.
func TestMinMaxAndRootConstraints(t *testing.T) {
	cases := []struct {
		name          string
		style         func(*Style)
		available     Size[AvailableSpace]
		wantW, wantH  float32
		withChildLeaf bool
	}{
		{"min_overrides_max", func(s *Style) {
			s.Size = lengthSize(50, 50)
			s.MinSize = lengthSize(100, 100)
			s.MaxSize = lengthSize(10, 10)
		}, definiteAvailable(100, 100), 100, 100, false},
		{"max_overrides_size", func(s *Style) {
			s.Size = lengthSize(50, 50)
			s.MaxSize = lengthSize(10, 10)
		}, definiteAvailable(100, 100), 10, 10, false},
		{"min_overrides_size", func(s *Style) {
			s.Size = lengthSize(50, 50)
			s.MinSize = lengthSize(100, 100)
		}, definiteAvailable(100, 100), 100, 100, false},
		{"root_with_no_size", func(s *Style) {}, definiteAvailable(100, 100), 0, 0, false},
		{"root_with_larger_size", func(s *Style) {
			s.Size = lengthSize(200, 200)
		}, definiteAvailable(100, 100), 200, 200, false},
		{"root_padding_and_border_larger_than_definite_size", func(s *Style) {
			s.Size = lengthSize(10, 10)
			s.Padding = edges(Length(10))
			s.Border = edges(Length(10))
		}, maxContentAvailable(), 40, 40, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := NewTree()
			s := DefaultStyle()
			c.style(&s)
			var node NodeID
			if c.withChildLeaf {
				node = tree.NewNode(s, tree.NewLeaf(DefaultStyle(), nil))
			} else {
				node = tree.NewLeaf(s, nil)
			}
			mustCompute(t, tree, node, c.available, Options{RoundingScale: 1})
			expectSize(t, tree, node, c.wantW, c.wantH)
		})
	}
}

// threeColumns builds a 100x10 row (offset by a fractional padding) with
// three equal flexible children of width 100/3.
func threeColumns(tree *Tree, padding float32) (root NodeID, children [3]NodeID) {
	s := DefaultStyle()
	s.FlexGrow = 1
	s.FlexBasis = Length(0)
	for i := range children {
		children[i] = tree.NewLeaf(s, nil)
	}
	rs := DefaultStyle()
	rs.Size = lengthSize(100+2*padding, 10)
	rs.Padding = edges(Length(padding))
	root = tree.NewNode(rs, children[:]...)
	return root, children
}

func TestRounding(t *testing.T) {
	t.Run("detached origin changes between computes", func(t *testing.T) {
		tree := NewTree()
		s := DefaultStyle()
		s.Size = lengthSize(8.25, 8.25)
		child := tree.NewLeaf(s, nil)
		root := tree.NewNode(DefaultStyle(), child)
		available := definiteAvailable(40, 40)
		opts := Options{RoundingScale: 1}
		mustCompute(t, tree, root, available, opts)
		if got := tree.Layout(child).Size.Width; got != 8 {
			t.Fatalf("width at zero origin = %g, want 8", got)
		}
		gen := tree.Generation()
		opts.RoundingOrigin = Point[float32]{X: 0.4, Y: 0.4}
		mustCompute(t, tree, root, available, opts)
		if got := tree.Layout(child).Size.Width; got != 9 {
			t.Errorf("width at offset origin = %g, want 9", got)
		}
		if origin, ok := tree.UnroundedOrigin(child); !ok || origin != opts.RoundingOrigin {
			t.Errorf("child origin = %v, %v, want %v, true", origin, ok, opts.RoundingOrigin)
		}
		if !tree.ChangedSince(root, gen) {
			t.Error("root did not record its child's rounded geometry change")
		}
	})

	t.Run("rounding_doesnt_leave_gaps", func(t *testing.T) {
		// Ported from Taffy's tests/hand_written/rounding.rs.
		tree := NewTree()
		sq := DefaultStyle()
		sq.Size = lengthSize(100.3, 100.3)
		a := tree.NewLeaf(sq, nil)
		b := tree.NewLeaf(sq, nil)
		rs := DefaultStyle()
		rs.Size = lengthSize(963.3333, 1000)
		rs.JustifyContent = JustifyContentCenter
		root := tree.NewNode(rs, a, b)
		mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: 1})
		la, lb := tree.Layout(a), tree.Layout(b)
		if la.Location.X+la.Size.Width != lb.Location.X {
			t.Errorf("gap between %v+%v and %v", la.Location.X, la.Size.Width, lb.Location.X)
		}
	})

	t.Run("no rounding", func(t *testing.T) {
		tree := NewTree()
		root, children := threeColumns(tree, 0)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		if w := tree.Layout(children[0]).Size.Width; math.Abs(float64(w)-100.0/3) > 1e-4 {
			t.Errorf("unrounded width = %v, want 33.333", w)
		}
	})

	for _, c := range []struct {
		scale   float32
		padding float32
		wantX   [3]float32
		wantW   [3]float32
	}{
		{1, 0, [3]float32{0, 33, 67}, [3]float32{33, 34, 33}},
		{2, 0, [3]float32{0, 33.5, 66.5}, [3]float32{33.5, 33, 33.5}},
		{1.25, 0, [3]float32{0, 33.6, 66.4}, [3]float32{33.6, 32.8, 33.6}},
		// A fractional offset: edges snap in viewport coordinates.
		{2, 0.3, [3]float32{0.5, 33.5, 67}, [3]float32{33, 33.5, 33.5}},
	} {
		tree := NewTree()
		root, children := threeColumns(tree, c.padding)
		mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: c.scale})
		var right float32
		for i, id := range children {
			l := tree.Layout(id)
			if math.Abs(float64(l.Location.X-c.wantX[i])) > 1e-4 || math.Abs(float64(l.Size.Width-c.wantW[i])) > 1e-4 {
				t.Errorf("scale %v padding %v: child %d x=%v w=%v, want x=%v w=%v",
					c.scale, c.padding, i, l.Location.X, l.Size.Width, c.wantX[i], c.wantW[i])
			}
			for _, edge := range []float32{l.Location.X, l.Location.X + l.Size.Width} {
				if v := float64(edge * c.scale); math.Abs(v-math.Round(v)) > 1e-3 {
					t.Errorf("scale %v: edge %v is not a multiple of 1/scale", c.scale, edge)
				}
			}
			if i > 0 && math.Abs(float64(right-l.Location.X)) > 1e-4 {
				t.Errorf("scale %v: gap between child %d (ends at %v) and child %d (starts at %v)", c.scale, i-1, right, i, l.Location.X)
			}
			right = l.Location.X + l.Size.Width
		}
	}
}

func TestLayoutFields(t *testing.T) {
	tree := NewTree()
	cs := DefaultStyle()
	cs.Size.Height = Length(200)
	cs.FlexShrink = 0
	child := tree.NewLeaf(cs, nil)
	rs := DefaultStyle()
	rs.FlexDirection = FlexDirectionColumn
	rs.Size = lengthSize(100, 100)
	rs.Border = edges(Length(1))
	rs.Padding = edges(Length(4))
	rs.Overflow.Y = OverflowScroll
	rs.ScrollbarWidth = 10
	root := tree.NewNode(rs, child)
	mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: 1})

	l := tree.Layout(root)
	if l.Scrollbar != (Size[float32]{Width: 10}) {
		t.Errorf("Scrollbar = %v", l.Scrollbar)
	}
	if l.Border != (Rect[float32]{Left: 1, Right: 1, Top: 1, Bottom: 1}) || l.Padding != (Rect[float32]{Left: 4, Right: 4, Top: 4, Bottom: 4}) {
		t.Errorf("Border = %v, Padding = %v", l.Border, l.Padding)
	}
	if l.ContentSize != (Size[float32]{Width: 88, Height: 208}) {
		t.Errorf("ContentSize = %v, want 88x208", l.ContentSize)
	}
	if l.ScrollWidth() != 0 || l.ScrollHeight() != 110 {
		t.Errorf("scroll size = %vx%v, want 0x110", l.ScrollWidth(), l.ScrollHeight())
	}
	expectLocation(t, tree, child, 5, 5)
	expectSize(t, tree, child, 80, 200)

	t.Run("auto margins and order", func(t *testing.T) {
		tree := NewTree()
		hidden := DefaultStyle()
		hidden.Display = DisplayNone
		hidden.Size = lengthSize(30, 30)
		h := tree.NewLeaf(hidden, nil)
		cs := DefaultStyle()
		cs.Size = lengthSize(20, 20)
		cs.Margin.Left = Auto()
		c := tree.NewLeaf(cs, nil)
		rs := DefaultStyle()
		rs.Size = lengthSize(100, 20)
		root := tree.NewNode(rs, h, c)
		mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: 1})
		expectSize(t, tree, h, 0, 0)
		expectLocation(t, tree, c, 80, 0)
		if l := tree.Layout(c); l.Margin.Left != 80 || l.Order != 1 {
			t.Errorf("margin-left = %v, order = %v; want 80, 1", l.Margin.Left, l.Order)
		}
	})
}

func TestResetReuse(t *testing.T) {
	tree := NewTree()

	// Frame 1.
	a := tree.NewLeaf(DefaultStyle(), fixedMeasure(10, 10))
	rs := DefaultStyle()
	rs.Padding = edges(Length(5))
	root := tree.NewNode(rs, a)
	mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: 1})
	expectSize(t, tree, root, 20, 20)

	// Frame 2: a different tree with reused IDs.
	tree.Reset()
	if tree.Len() != 0 {
		t.Fatalf("Len after Reset = %d", tree.Len())
	}
	b := tree.NewLeaf(DefaultStyle(), fixedMeasure(30, 40))
	if b != 0 {
		t.Fatalf("first ID after Reset = %d, want 0", b)
	}
	cs := DefaultStyle()
	cs.FlexDirection = FlexDirectionColumn
	c := tree.NewLeaf(DefaultStyle(), fixedMeasure(5, 5))
	root = tree.NewNode(cs, b, c)
	mustCompute(t, tree, root, maxContentAvailable(), Options{RoundingScale: 1})
	expectSize(t, tree, root, 30, 45)
	expectLocation(t, tree, c, 0, 40)
	if got := tree.Layout(root).Padding; got != (Rect[float32]{}) {
		t.Errorf("stale padding after Reset: %v", got)
	}

	t.Run("MarkDirty re-measures", func(t *testing.T) {
		width := float32(10)
		tree := NewTree()
		leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			return Size[float32]{Width: width, Height: 10}
		}))
		root := tree.NewNode(DefaultStyle(), leaf)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		expectSize(t, tree, root, 10, 10)
		width = 25
		tree.MarkDirty(leaf)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
		expectSize(t, tree, root, 25, 10)
	})

	t.Run("steady state does not allocate", func(t *testing.T) {
		tree := NewTree()
		measure := wrapMeasure(10, nil)
		build := func() {
			tree.Reset()
			var rows [8]NodeID
			for i := range rows {
				text := tree.NewLeaf(DefaultStyle(), measure)
				abs := DefaultStyle()
				abs.Position = PositionAbsolute
				badge := tree.NewLeaf(abs, nil)
				rs := DefaultStyle()
				rs.Gap.Width = Length(4)
				rows[i] = tree.NewNode(rs, text, badge)
			}
			root := DefaultStyle()
			root.FlexDirection = FlexDirectionColumn
			root.FlexWrap = FlexWrapWrap
			id := tree.NewNode(root, rows[:]...)
			if err := tree.Compute(id, definiteAvailable(150, 400), Options{RoundingScale: 2}); err != nil {
				t.Fatal(err)
			}
		}
		build()
		if allocs := testing.AllocsPerRun(20, build); allocs != 0 {
			t.Errorf("rebuild + Compute allocates %v times per frame, want 0", allocs)
		}
	})
}

func TestInvalidInput(t *testing.T) {
	nan := float32(math.NaN())
	cases := []struct {
		name  string
		build func(tree *Tree) NodeID
		avail Size[AvailableSpace]
		opts  Options
		want  string
	}{
		{"zero style", func(tree *Tree) NodeID { return tree.NewLeaf(Style{}, nil) },
			maxContentAvailable(), Options{}, "Padding.Left is auto"},
		{"NaN size", func(tree *Tree) NodeID {
			s := DefaultStyle()
			s.Size.Width = Length(nan)
			return tree.NewLeaf(s, nil)
		}, maxContentAvailable(), Options{}, "Size.Width is not finite"},
		{"negative padding", func(tree *Tree) NodeID {
			s := DefaultStyle()
			s.Padding.Top = Length(-1)
			return tree.NewLeaf(s, nil)
		}, maxContentAvailable(), Options{}, "Padding.Top is negative"},
		{"NaN flex grow", func(tree *Tree) NodeID {
			s := DefaultStyle()
			s.FlexGrow = nan
			return tree.NewLeaf(s, nil)
		}, maxContentAvailable(), Options{}, "FlexGrow"},
		{"invalid enum", func(tree *Tree) NodeID {
			s := DefaultStyle()
			s.FlexDirection = 42
			return tree.NewLeaf(s, nil)
		}, maxContentAvailable(), Options{}, "FlexDirection"},
		{"missing child", func(tree *Tree) NodeID { return tree.NewNode(DefaultStyle(), 7) },
			maxContentAvailable(), Options{}, "does not exist"},
		{"two parents", func(tree *Tree) NodeID {
			c := tree.NewLeaf(DefaultStyle(), nil)
			tree.NewNode(DefaultStyle(), c)
			return tree.NewNode(DefaultStyle(), c)
		}, maxContentAvailable(), Options{}, "already has a parent"},
		{"NaN available space", func(tree *Tree) NodeID { return tree.NewLeaf(DefaultStyle(), nil) },
			Size[AvailableSpace]{Width: Definite(nan), Height: MaxContent()}, Options{}, "available width"},
		{"negative rounding scale", func(tree *Tree) NodeID { return tree.NewLeaf(DefaultStyle(), nil) },
			maxContentAvailable(), Options{RoundingScale: -1}, "RoundingScale"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := NewTree()
			root := c.build(tree)
			err := tree.Compute(root, c.avail, c.opts)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Compute error = %v, want it to mention %q", err, c.want)
			}
		})
	}

	t.Run("unknown root and layout", func(t *testing.T) {
		tree := NewTree()
		if err := tree.Compute(3, maxContentAvailable(), Options{}); err == nil {
			t.Error("Compute with an unknown root succeeded")
		}
		if l := tree.Layout(3); l != (Layout{}) {
			t.Errorf("Layout of unknown node = %v", l)
		}
	})

	t.Run("Reset clears the error", func(t *testing.T) {
		tree := NewTree()
		tree.NewLeaf(Style{}, nil)
		tree.Reset()
		root := tree.NewLeaf(DefaultStyle(), nil)
		mustCompute(t, tree, root, maxContentAvailable(), Options{})
	})
}

func TestNodeStructSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("size guard targets 64-bit builds")
	}
	if got := unsafe.Sizeof(node{}); got != 1472 {
		t.Fatalf("unsafe.Sizeof(node{}) = %d, want 1472 (D4681)", got)
	}
}

func TestFlexItemStructSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("size guard targets 64-bit builds")
	}
	if got := unsafe.Sizeof(flexItem{}) - unsafe.Sizeof(flexItemCheck{}); got != 408 {
		t.Fatalf("unsafe.Sizeof(flexItem{}) - diagnostic payload = %d, want 408", got)
	}
}

func TestParentSizeDepsTracking(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Style)
		want uint8
	}{
		{"default", func(*Style) {}, 0},
		{"size width percent", func(s *Style) { s.Size.Width = Percent(50) }, parentSizeDepWidth},
		{"min width percent", func(s *Style) { s.MinSize.Width = Percent(20) }, parentSizeDepWidth},
		{"max width percent", func(s *Style) { s.MaxSize.Width = Percent(80) }, parentSizeDepWidth},
		{"padding left percent", func(s *Style) { s.Padding.Left = Percent(10) }, parentSizeDepWidth},
		{"padding right percent", func(s *Style) { s.Padding.Right = Percent(10) }, parentSizeDepWidth},
		{"padding top percent", func(s *Style) { s.Padding.Top = Percent(10) }, parentSizeDepWidth},
		{"padding bottom percent", func(s *Style) { s.Padding.Bottom = Percent(10) }, parentSizeDepWidth},
		{"border left percent", func(s *Style) { s.Border.Left = Percent(10) }, parentSizeDepWidth},
		{"border right percent", func(s *Style) { s.Border.Right = Percent(10) }, parentSizeDepWidth},
		{"border top percent", func(s *Style) { s.Border.Top = Percent(10) }, parentSizeDepWidth},
		{"border bottom percent", func(s *Style) { s.Border.Bottom = Percent(10) }, parentSizeDepWidth},
		{"size height percent", func(s *Style) { s.Size.Height = Percent(50) }, parentSizeDepHeight},
		{"min height percent", func(s *Style) { s.MinSize.Height = Percent(20) }, parentSizeDepHeight},
		{"max height percent", func(s *Style) { s.MaxSize.Height = Percent(80) }, parentSizeDepHeight},
		{"margin/inset/gap/flexbasis percent do not set deps", func(s *Style) {
			s.Margin = edges(Percent(10))
			s.Inset = edges(Percent(10))
			s.Gap = Size[Dimension]{Width: Percent(10), Height: Percent(10)}
			s.FlexBasis = Percent(50)
		}, 0},
		{"both axes", func(s *Style) {
			s.Padding.Bottom = Percent(10)
			s.MaxSize.Height = Percent(90)
		}, parentSizeDepWidth | parentSizeDepHeight},
	}

	tree := NewTree()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := DefaultStyle()
			tc.edit(&s)
			id := tree.NewNode(s)
			if got := tree.nodes[id].parentSizeDeps; got != tc.want {
				t.Fatalf("NewNode parentSizeDeps = %#x, want %#x", got, tc.want)
			}
			// Toggling via SetStyle updates parentSizeDeps both ways.
			percentBoth := DefaultStyle()
			percentBoth.Size = Size[Dimension]{Width: Percent(50), Height: Percent(50)}
			tree.SetStyle(id, percentBoth)
			if got := tree.nodes[id].parentSizeDeps; got != (parentSizeDepWidth | parentSizeDepHeight) {
				t.Fatalf("SetStyle(both) parentSizeDeps = %#x, want %#x", got, parentSizeDepWidth|parentSizeDepHeight)
			}
			tree.SetStyle(id, s)
			if got := tree.nodes[id].parentSizeDeps; got != tc.want {
				t.Fatalf("SetStyle(back) parentSizeDeps = %#x, want %#x", got, tc.want)
			}
			tree.Remove(id)
			if got := tree.nodes[id].parentSizeDeps; got != 0 {
				t.Fatalf("Remove left parentSizeDeps = %#x, want 0", got)
			}
		})
	}
}
