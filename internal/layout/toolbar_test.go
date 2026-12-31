package layout

import (
	"math"
	"math/rand/v2"
	"testing"
	"unsafe"
)

func toolbarContainerStyle(w, h Dimension) Style {
	s := DefaultStyle()
	s.Display = DisplayFlex
	s.ToolbarOverflow = true
	s.Size = Size[Dimension]{Width: w, Height: h}
	return s
}

func toolbarItemStyle(kind ToolbarItemKind, priority int32, w, h Dimension) Style {
	s := DefaultStyle()
	s.ToolbarItemKind = kind
	s.ToolbarPriority = priority
	s.Size = Size[Dimension]{Width: w, Height: h}
	return s
}

func TestToolbarStyleAndStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(node{}); got != 1472 {
		t.Fatalf("sizeof(node) = %d, want 1472 (D4681)", got)
	}
	if got := unsafe.Sizeof(Style{}); got > 296 {
		t.Fatalf("sizeof(Style) = %d, want <= 296", got)
	}

	tree := NewTree()
	s := DefaultStyle()
	s.ToolbarItemKind = ToolbarItemOverflow + 1
	root := tree.NewNode(s)
	if err := tree.Compute(root, maxContentAvailable(), Options{RoundingScale: 1}); err == nil {
		t.Fatal("expected error for invalid ToolbarItemKind")
	}
}

func TestToolbarOverflowPassThroughAndAlwaysShowOverflow(t *testing.T) {
	tree := NewTree()
	tbStyle := toolbarContainerStyle(Length(260), Length(32))
	tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}

	a := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(60), Length(24)))
	b := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(60), Length(24)))
	c := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(60), Length(24)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(30), Length(24)))
	tb := tree.NewNode(tbStyle, a, b, c, more)

	// Pass-through: 60+4+60+4+60 = 188 <= 260, More is collapsed.
	mustCompute(t, tree, tb, definiteAvailable(260, 32), Options{RoundingScale: 1})
	for _, id := range []NodeID{a, b, c} {
		if tree.Collapsed(id) {
			t.Fatalf("item %d unexpectedly collapsed in wide pass", id)
		}
	}
	if !tree.Collapsed(more) {
		t.Fatal("expected overflow button to collapse when all items fit")
	}
	expectSize(t, tree, more, 0, 0)

	// AlwaysShowOverflow: More stays visible even when all items fit.
	tbStyle.ToolbarAlwaysShowOverflow = true
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(260, 32), Options{RoundingScale: 1})
	if tree.Collapsed(more) || tree.Collapsed(c) {
		t.Fatalf("expected all items + more visible: c=%v more=%v", tree.Collapsed(c), tree.Collapsed(more))
	}

	// Narrow to 210: 60+4+60+4+60+4+30 = 222 > 210 -> c must collapse even when AlwaysShowOverflow was true.
	tbStyle.Size.Width = Length(210)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(210, 32), Options{RoundingScale: 1})
	if tree.Collapsed(a) || tree.Collapsed(b) || !tree.Collapsed(c) || tree.Collapsed(more) {
		t.Fatalf("unexpected collapse states at width 210: a=%v b=%v c=%v more=%v",
			tree.Collapsed(a), tree.Collapsed(b), tree.Collapsed(c), tree.Collapsed(more))
	}
}

func TestToolbarOverflowPriorityAndOrder24vs25(t *testing.T) {
	// Exercise both <= 24 insertion sort and > 24 heapsort paths plus tie-breaking.
	for _, count := range []int{24, 25} {
		tree := NewTree()
		items := make([]NodeID, 0, count+1)
		for i := range count {
			prio := int32((i % 5) - 2) // priorities in [-2..2], repeated to force tie-breaks
			n := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, prio, Length(20), Length(20)))
			items = append(items, n)
		}
		more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(20), Length(20)))
		items = append(items, more)

		// Budget fits 10 collapsible items + More (11 * 20 = 220, gap = 0).
		tb := tree.NewNode(toolbarContainerStyle(Length(220), Length(24)), items...)
		mustCompute(t, tree, tb, definiteAvailable(220, 24), Options{RoundingScale: 1})

		if tree.Collapsed(more) {
			t.Fatalf("count=%d: expected More visible", count)
		}
		keptCount := 0
		for i := range count {
			if !tree.Collapsed(items[i]) {
				keptCount++
			}
		}
		if keptCount != 10 {
			t.Fatalf("count=%d: keptCount = %d, want 10", count, keptCount)
		}

		// Verify kept items have strictly higher priority than collapsed ones, or
		// equal priority with earlier declaration index.
		for i := range count {
			if tree.Collapsed(items[i]) {
				continue
			}
			pi := (i % 5) - 2
			for j := range count {
				if !tree.Collapsed(items[j]) {
					continue
				}
				pj := (j % 5) - 2
				if pi < pj || (pi == pj && i > j) {
					t.Fatalf("count=%d: kept item %d (prio=%d) should not beat collapsed item %d (prio=%d)",
						count, i, pi, j, pj)
				}
			}
		}
	}
}

func TestToolbarOverflowMonotonicSweep(t *testing.T) {
	tree := NewTree()
	tbStyle := toolbarContainerStyle(Length(400), Length(28))
	tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}

	// Last item narrower than More ensures threshold monotonicity even when
	// replacing a narrow trailing item with a wider More button.
	fixed := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(50), Length(20)))
	b1 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 10, Length(48), Length(20)))
	b2 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 5, Length(48), Length(20)))
	b3 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(16), Length(20)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(32), Length(20)))
	tb := tree.NewNode(tbStyle, fixed, b1, b2, b3, more)

	// Sweep down then back up across exact boundary widths.
	widths := make([]float32, 0, 250)
	for w := float32(220); w >= 40; w -= 2 {
		widths = append(widths, w)
	}
	prevKept := 999
	for _, w := range widths {
		tbStyle.Size.Width = Length(w)
		tree.SetStyle(tb, tbStyle)
		mustCompute(t, tree, tb, definiteAvailable(w, 28), Options{RoundingScale: 1})
		kept := 0
		for _, id := range []NodeID{b1, b2, b3} {
			if !tree.Collapsed(id) {
				kept++
			}
		}
		if kept > prevKept {
			t.Fatalf("non-monotonic kept count when shrinking to w=%.1f: %d > %d", w, kept, prevKept)
		}
		prevKept = kept
	}
	for w := float32(40); w <= 220; w += 2 {
		tbStyle.Size.Width = Length(w)
		tree.SetStyle(tb, tbStyle)
		mustCompute(t, tree, tb, definiteAvailable(w, 28), Options{RoundingScale: 1})
		kept := 0
		for _, id := range []NodeID{b1, b2, b3} {
			if !tree.Collapsed(id) {
				kept++
			}
		}
		if kept < prevKept {
			t.Fatalf("non-monotonic kept count when widening to w=%.1f: %d < %d", w, kept, prevKept)
		}
		prevKept = kept
	}
}

func TestToolbarOverflowDirectionsAndRTL(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  FlexDirection
		rtl  bool
	}{
		{"RowLTR", FlexDirectionRow, false},
		{"RowRTL", FlexDirectionRow, true},
		{"RowReverse", FlexDirectionRowReverse, false},
		{"Column", FlexDirectionColumn, false},
		{"ColumnReverse", FlexDirectionColumnReverse, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			tbStyle := toolbarContainerStyle(Auto(), Auto())
			tbStyle.FlexDirection = tc.dir
			if tc.rtl {
				tbStyle.Direction = DirectionRTL
			}
			if tc.dir.isRow() {
				tbStyle.Size = Size[Dimension]{Width: Length(140), Height: Length(30)}
			} else {
				tbStyle.Size = Size[Dimension]{Width: Length(40), Height: Length(140)}
			}
			tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(4)}

			var w, h Dimension = Length(50), Length(24)
			if tc.dir.isColumn() {
				w, h = Length(32), Length(50)
			}
			b1 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 10, w, h))
			b2 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 5, w, h))
			b3 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 1, w, h))
			more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
			tb := tree.NewNode(tbStyle, b1, b2, b3, more)

			mustCompute(t, tree, tb, maxContentAvailable(), Options{RoundingScale: 1})
			// 50+4+50+4+24 = 132 <= 140 (fits b1, b2, more; b3 collapsed).
			if tree.Collapsed(b1) || tree.Collapsed(b2) || !tree.Collapsed(b3) || tree.Collapsed(more) {
				t.Fatalf("unexpected collapse states: b1=%v b2=%v b3=%v more=%v",
					tree.Collapsed(b1), tree.Collapsed(b2), tree.Collapsed(b3), tree.Collapsed(more))
			}

			l1, lMore := tree.Layout(b1), tree.Layout(more)
			if tc.dir == FlexDirectionRow && tc.rtl {
				if !(lMore.Location.X < l1.Location.X) {
					t.Fatalf("RTL expected more X=%.1f left of b1 X=%.1f", lMore.Location.X, l1.Location.X)
				}
			}
			if tc.dir == FlexDirectionRowReverse {
				if !(lMore.Location.X < l1.Location.X) {
					t.Fatalf("RowReverse expected more X=%.1f left of b1 X=%.1f", lMore.Location.X, l1.Location.X)
				}
			}
			if tc.dir == FlexDirectionColumn {
				if !(l1.Location.Y < lMore.Location.Y) {
					t.Fatalf("Column expected b1 Y=%.1f above more Y=%.1f", l1.Location.Y, lMore.Location.Y)
				}
			}
			if tc.dir == FlexDirectionColumnReverse {
				if !(lMore.Location.Y < l1.Location.Y) {
					t.Fatalf("ColumnReverse expected more Y=%.1f above b1 Y=%.1f", lMore.Location.Y, l1.Location.Y)
				}
			}
		})
	}
}

func TestToolbarOverflowDividerSpacerDisplayNoneOOF(t *testing.T) {
	tree := NewTree()
	tbStyle := toolbarContainerStyle(Length(220), Length(32))
	tbStyle.Padding = edges(Length(4))
	tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}

	leadDiv := tree.NewNode(toolbarItemStyle(ToolbarItemDivider, 0, Length(2), Length(20)))
	b1 := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(20)))
	div1 := tree.NewNode(toolbarItemStyle(ToolbarItemDivider, 0, Length(2), Length(20)))
	div2 := tree.NewNode(toolbarItemStyle(ToolbarItemDivider, 0, Length(2), Length(20)))
	spc1Style := toolbarItemStyle(ToolbarItemSpacer, 0, Length(0), Length(1))
	spc1Style.FlexGrow = 1
	spc1 := tree.NewNode(spc1Style)
	b2 := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(20)))
	div3 := tree.NewNode(toolbarItemStyle(ToolbarItemDivider, 0, Length(2), Length(20)))
	b3 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(60), Length(20)))
	spc2Style := spc1Style
	spc2 := tree.NewNode(spc2Style)
	b4 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(60), Length(20)))

	noneStyle := toolbarItemStyle(ToolbarItemCollapsible, 100, Length(40), Length(20))
	noneStyle.Display = DisplayNone
	noneChild := tree.NewNode(noneStyle)

	oofStyle := toolbarItemStyle(ToolbarItemCollapsible, -100, Length(10), Length(10))
	oofStyle.Position = PositionAbsolute
	oofChild := tree.NewNode(oofStyle)

	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(20)))
	tb := tree.NewNode(tbStyle, leadDiv, b1, div1, div2, spc1, b2, div3, b3, spc2, b4, noneChild, oofChild, more)

	// Inner budget = 220 - 8 = 212. b1(40)+div1(2)+spc1(0)+b2(40)+div3(2)+b3(60)+more(24)+6*4 = 192 <= 212; adding spc2+b4 overflows.
	mustCompute(t, tree, tb, definiteAvailable(220, 32), Options{RoundingScale: 1})

	if !tree.Collapsed(leadDiv) || !tree.Collapsed(div2) {
		t.Fatalf("expected leading and duplicate dividers collapsed: lead=%v div2=%v",
			tree.Collapsed(leadDiv), tree.Collapsed(div2))
	}
	if tree.Collapsed(div1) || tree.Collapsed(spc1) || tree.Collapsed(div3) || tree.Collapsed(b3) {
		t.Fatalf("expected div1/spc1/div3/b3 kept: div1=%v spc1=%v div3=%v b3=%v",
			tree.Collapsed(div1), tree.Collapsed(spc1), tree.Collapsed(div3), tree.Collapsed(b3))
	}
	if !tree.Collapsed(spc2) || !tree.Collapsed(b4) {
		t.Fatalf("expected trailing spc2 & b4 collapsed: spc2=%v b4=%v", tree.Collapsed(spc2), tree.Collapsed(b4))
	}
	if tree.Collapsed(noneChild) {
		t.Fatal("DisplayNone child should not be marked toolbar-collapsed")
	}
	if tree.Collapsed(oofChild) {
		t.Fatal("PositionAbsolute child should not be marked toolbar-collapsed")
	}
	if tree.Layout(b3).Location.X <= tree.Layout(b1).Location.X+60 {
		t.Fatalf("expected spc1 to expand and push b2/b3 right; b3.X=%.1f", tree.Layout(b3).Location.X)
	}
}

func TestToolbarOverflowIntrinsicWrapMarginMinMaxAndAutoParent(t *testing.T) {
	tree := NewTree()
	tbStyle := toolbarContainerStyle(Auto(), Auto())
	tbStyle.FlexWrap = FlexWrapWrap // ToolbarOverflow forces single line
	tbStyle.Padding.Left = Length(5)
	tbStyle.Padding.Right = Length(5)
	tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}

	fixed := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24)))
	fieldStyle := toolbarItemStyle(ToolbarItemCollapsible, 5, Auto(), Length(24))
	fieldStyle.MinSize.Width = Length(80)
	fieldStyle.FlexGrow = 1
	field := tree.NewNode(fieldStyle)
	btnStyle := toolbarItemStyle(ToolbarItemCollapsible, 1, Length(50), Length(24))
	btnStyle.Margin.Left = Length(6)
	btnStyle.Margin.Right = Length(6)
	btn := tree.NewNode(btnStyle)
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
	tb := tree.NewNode(tbStyle, fixed, field, btn, more)

	// 1. MinContent collapses all collapsible items -> width = padding(10) + fixed(40) + gap(4) + more(24) = 78.
	mustCompute(t, tree, tb, Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}, Options{RoundingScale: 1})
	expectSize(t, tree, tb, 78, 24)
	if !tree.Collapsed(field) || !tree.Collapsed(btn) || tree.Collapsed(more) {
		t.Fatalf("MinContent collapse mismatch: field=%v btn=%v more=%v",
			tree.Collapsed(field), tree.Collapsed(btn), tree.Collapsed(more))
	}

	// 2. MaxContent keeps everything and suppresses More -> 10 + 40 + 4 + 80 + 4 + (6+50+6) = 200.
	mustCompute(t, tree, tb, maxContentAvailable(), Options{RoundingScale: 1})
	expectSize(t, tree, tb, 200, 24)
	if tree.Collapsed(field) || tree.Collapsed(btn) || !tree.Collapsed(more) {
		t.Fatalf("MaxContent mismatch: field=%v btn=%v more=%v",
			tree.Collapsed(field), tree.Collapsed(btn), tree.Collapsed(more))
	}

	// 3. Auto-width toolbar nested inside Row with Shrink=1: probing runModeComputeSize must not lock collapsed flags prematurely.
	rowStyle := DefaultStyle()
	rowStyle.Display = DisplayFlex
	rowStyle.Size = Size[Dimension]{Width: Length(200), Height: Length(32)}
	tbStyle.FlexShrink = 1
	tree.SetStyle(tb, tbStyle)
	trailingStyle := toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24))
	trailingStyle.FlexShrink = 0
	trailing := tree.NewNode(trailingStyle)
	row := tree.NewNode(rowStyle, tb, trailing)

	mustCompute(t, tree, row, definiteAvailable(200, 32), Options{RoundingScale: 1})
	if !tree.Collapsed(field) || !tree.Collapsed(btn) || tree.Collapsed(more) {
		t.Fatalf("nested row shrunk toolbar mismatch: field=%v btn=%v more=%v",
			tree.Collapsed(field), tree.Collapsed(btn), tree.Collapsed(more))
	}

	// Expand row to 220 -> toolbar gets 180 (inner 170) -> fits fixed(40)+field(80)+more(24)+8 = 152 <= 170, AND field FlexGrow=1 expands to 98!
	rowStyle.Size.Width = Length(220)
	tree.SetStyle(row, rowStyle)
	mustCompute(t, tree, row, definiteAvailable(220, 32), Options{RoundingScale: 1})
	if tree.Collapsed(field) || !tree.Collapsed(btn) || tree.Collapsed(more) {
		t.Fatalf("nested row widened toolbar mismatch: field=%v btn=%v more=%v",
			tree.Collapsed(field), tree.Collapsed(btn), tree.Collapsed(more))
	}
	expectSize(t, tree, field, 98, 24)

	// 4. MaxSize clamp under MaxContent.
	maxOnly := tree.NewNode(toolbarContainerStyle(Auto(), Length(28)))
	sMax := tree.nodes[maxOnly].style
	sMax.MaxSize.Width = Length(110)
	tree.SetStyle(maxOnly, sMax)
	m1 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 2, Length(60), Length(20)))
	m2 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 1, Length(60), Length(20)))
	mMore := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(20)))
	tree.SetChildren(maxOnly, m1, m2, mMore)
	mustCompute(t, tree, maxOnly, maxContentAvailable(), Options{RoundingScale: 1})
	if tree.Collapsed(m1) || !tree.Collapsed(m2) || tree.Collapsed(mMore) {
		t.Fatalf("MaxSize under MaxContent mismatch: m1=%v m2=%v more=%v",
			tree.Collapsed(m1), tree.Collapsed(m2), tree.Collapsed(mMore))
	}
	expectSize(t, tree, maxOnly, 84, 28)
}

func TestToolbarOverflowIncrementalCacheChangedSinceAndReparent(t *testing.T) {
	tree := NewTree()
	leafW := float32(90)
	leafStyle := DefaultStyle()
	leafStyle.ToolbarItemKind = ToolbarItemCollapsible
	c1 := tree.NewLeaf(leafStyle, MeasureFunc(func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
		w := leafW
		if !math.IsNaN(float64(known.Width)) {
			w = known.Width
		}
		h := float32(20)
		if !math.IsNaN(float64(known.Height)) {
			h = known.Height
		}
		return Size[float32]{Width: w, Height: h}
	}))
	// Zero-size collapsible item tests ChangedSince when unrounded geometry stays empty.
	zeroItem := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, -1, Length(0), Length(0)))
	fixed := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(60), Length(20)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(20)))
	tb := tree.NewNode(toolbarContainerStyle(Length(100), Length(30)), fixed, c1, zeroItem, more)

	mustCompute(t, tree, tb, definiteAvailable(100, 30), Options{RoundingScale: 1})
	if !tree.Collapsed(c1) || !tree.Collapsed(zeroItem) {
		t.Fatalf("expected both collapsible items collapsed: c1=%v zero=%v", tree.Collapsed(c1), tree.Collapsed(zeroItem))
	}
	genCollapsed := tree.Generation()

	// Steady repeat: ChangedSince must be false.
	mustCompute(t, tree, tb, definiteAvailable(100, 30), Options{RoundingScale: 1})
	if tree.ChangedSince(tb, genCollapsed) || tree.ChangedSince(zeroItem, genCollapsed) {
		t.Fatal("steady frame should not mark ChangedSince")
	}

	// Shrink collapsed child's intrinsic width inside MarkDirty -> cache invalidation pops c1 back onto bar!
	genBeforeShrink := tree.Generation()
	leafW = 16
	tree.MarkDirty(c1)
	mustCompute(t, tree, tb, definiteAvailable(100, 30), Options{RoundingScale: 1})
	if tree.Collapsed(c1) {
		t.Fatal("MarkDirty shrinking collapsed child should pop c1 back onto toolbar")
	}
	if !tree.ChangedSince(c1, genBeforeShrink) || !tree.ChangedSince(tb, genBeforeShrink) {
		t.Fatal("expected ChangedSince after child uncollapsed")
	}

	// Reparent a collapsed zeroItem out of toolbar into a normal flex container -> resets Collapsed to false.
	tree.SetStyle(tb, toolbarContainerStyle(Length(70), Length(30)))
	mustCompute(t, tree, tb, definiteAvailable(70, 30), Options{RoundingScale: 1})
	if !tree.Collapsed(zeroItem) {
		t.Fatal("expected zeroItem collapsed at width 70")
	}
	genZeroCollapsed := tree.Generation()

	normStyle := DefaultStyle()
	normStyle.Display = DisplayFlex
	normStyle.Size = Size[Dimension]{Width: Length(200), Height: Length(40)}
	tree.SetChildren(tb, fixed, c1, more)
	normalParent := tree.NewNode(normStyle, zeroItem)
	root := tree.NewNode(normStyle, tb, normalParent)
	mustCompute(t, tree, root, definiteAvailable(200, 40), Options{RoundingScale: 1})
	if tree.Collapsed(zeroItem) {
		t.Fatal("reparented child in normal flex container must clear Collapsed")
	}
	if !tree.ChangedSince(zeroItem, genZeroCollapsed) {
		t.Fatal("expected ChangedSince true when zero-size item flips Collapsed true->false")
	}

	// Steady state 0 allocs verification.
	allocs := testing.AllocsPerRun(50, func() {
		mustCompute(t, tree, root, definiteAvailable(200, 40), Options{RoundingScale: 1})
	})
	if allocs != 0 {
		t.Fatalf("steady toolbar Compute allocated %.2f times, want 0", allocs)
	}
}

func TestToolbarOverflowNegativeMarginLinearFallback(t *testing.T) {
	tree := NewTree()
	negStyle := toolbarItemStyle(ToolbarItemCollapsible, 1, Length(10), Length(20))
	negStyle.Margin.Left = Length(-30)
	b1 := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(80), Length(20)))
	b2 := tree.NewNode(negStyle)
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(20), Length(20)))
	tb := tree.NewNode(toolbarContainerStyle(Length(50), Length(24)), b1, b2, more)

	mustCompute(t, tree, tb, definiteAvailable(50, 24), Options{RoundingScale: 1})
	// Fixed(80) + negMargin(-20) = 60 > 50, so linear scan checks k=0 -> Fixed(80) + More(20).
	if tree.Collapsed(b1) || !tree.Collapsed(b2) || tree.Collapsed(more) {
		t.Fatalf("unexpected negative-margin fallback result: b1=%v b2=%v more=%v",
			tree.Collapsed(b1), tree.Collapsed(b2), tree.Collapsed(more))
	}
}

func TestToolbarOverflowMinContentRespectsMinSize(t *testing.T) {
	tree := NewTree()
	tbStyle := toolbarContainerStyle(Auto(), Auto())
	tbStyle.MinSize.Width = Length(260)
	tbStyle.Padding = edges(Length(4))
	tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}

	fixed := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24)))
	c1 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 2, Length(80), Length(24)))
	c2 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 1, Length(80), Length(24)))
	c3 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(90), Length(24)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
	tb := tree.NewNode(tbStyle, fixed, c1, c2, c3, more)

	// Inner min width = 260 - 8 = 252.
	// fixed(40)+c1(80)+c2(80)+more(24)+3*4 = 236 <= 252, while adding c3 overflows.
	mustCompute(t, tree, tb, Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}, Options{RoundingScale: 1})
	if tree.Collapsed(c1) || tree.Collapsed(c2) || !tree.Collapsed(c3) || tree.Collapsed(more) {
		t.Fatalf("MinContent with MinSize collapsed wrong items: c1=%v c2=%v c3=%v more=%v",
			tree.Collapsed(c1), tree.Collapsed(c2), tree.Collapsed(c3), tree.Collapsed(more))
	}
	expectSize(t, tree, tb, 260, 32)

	// Under MaxContent with both MinSize(220) and MaxSize(160), MinSize takes precedence.
	s2 := toolbarContainerStyle(Auto(), Auto())
	s2.MinSize.Width = Length(220)
	s2.MaxSize.Width = Length(160)
	s2.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}
	tree.SetStyle(tb, s2)
	mustCompute(t, tree, tb, maxContentAvailable(), Options{RoundingScale: 1})
	// fixed(40)+c1(80)+more(24)+2*4 = 152 <= 220; adding c2(80) gives 236 > 220 -> only c1 stays.
	if tree.Collapsed(c1) || !tree.Collapsed(c2) || !tree.Collapsed(c3) || tree.Collapsed(more) {
		t.Fatalf("MaxContent with MinSize>MaxSize wrong items: c1=%v c2=%v c3=%v more=%v",
			tree.Collapsed(c1), tree.Collapsed(c2), tree.Collapsed(c3), tree.Collapsed(more))
	}
	expectSize(t, tree, tb, 220, 24)
}

func TestToolbarOverflowPreservesEdgeSpacersWithoutOverflow(t *testing.T) {
	tree := NewTree()
	tbStyle := toolbarContainerStyle(Length(200), Length(32))
	tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}

	spcStyle := toolbarItemStyle(ToolbarItemSpacer, 0, Length(0), Length(1))
	spcStyle.FlexGrow = 1
	leadSpc := tree.NewNode(spcStyle)
	b1 := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24)))
	b2 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 1, Length(70), Length(24)))
	trailSpc := tree.NewNode(spcStyle)
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
	tb := tree.NewNode(tbStyle, leadSpc, b1, b2, trailSpc, more)

	// 1. All items fit without overflow: both leading and trailing spacers stay active (centered pair).
	mustCompute(t, tree, tb, definiteAvailable(200, 32), Options{RoundingScale: 1})
	if tree.Collapsed(leadSpc) || tree.Collapsed(trailSpc) || tree.Collapsed(b2) || !tree.Collapsed(more) {
		t.Fatalf("unexpected collapse without overflow: leadSpc=%v trailSpc=%v b2=%v more=%v",
			tree.Collapsed(leadSpc), tree.Collapsed(trailSpc), tree.Collapsed(b2), tree.Collapsed(more))
	}
	// Space distributed evenly to both spacers: 200 - (40 + 70 + 3*4) = 78 -> 39 each, b1.X = 39 + 4 = 43.
	if math.Abs(float64(tree.Layout(b1).Location.X-43)) > 0.5 {
		t.Fatalf("expected leading spacer to center b1 near X=43, got %.2f", tree.Layout(b1).Location.X)
	}

	// 2. Right-aligned single trailing Spacer when alwaysShowOverflow is set and all items fit.
	trailOnly := tree.NewNode(spcStyle)
	f1 := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24)))
	m1 := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
	tbRightMoreStyle := tbStyle
	tbRightMoreStyle.ToolbarAlwaysShowOverflow = true
	tbRightMore := tree.NewNode(tbRightMoreStyle, f1, trailOnly, m1)
	mustCompute(t, tree, tbRightMore, definiteAvailable(200, 32), Options{RoundingScale: 1})
	if tree.Collapsed(trailOnly) || tree.Collapsed(m1) {
		t.Fatalf("expected trailing spacer kept with alwaysShowOverflow when no item overflows: spc=%v more=%v",
			tree.Collapsed(trailOnly), tree.Collapsed(m1))
	}
	if tree.Layout(m1).Location.X < 170 {
		t.Fatalf("expected trailing spacer to push more to right edge, m1.X=%.1f", tree.Layout(m1).Location.X)
	}

	// 3. Narrow width causes b2 to overflow: both edge spacers must collapse.
	tbStyle.Size.Width = Length(100)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(100, 32), Options{RoundingScale: 1})
	if !tree.Collapsed(leadSpc) || !tree.Collapsed(trailSpc) || !tree.Collapsed(b2) || tree.Collapsed(more) {
		t.Fatalf("expected edge spacers collapsed during overflow: leadSpc=%v trailSpc=%v b2=%v more=%v",
			tree.Collapsed(leadSpc), tree.Collapsed(trailSpc), tree.Collapsed(b2), tree.Collapsed(more))
	}
}

func TestSetToolbarItemAndCollapsedBranches(t *testing.T) {
	tree := NewTree()
	b1 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 1, Length(60), Length(20)))
	b2 := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 2, Length(60), Length(20)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(20)))
	tb := tree.NewNode(toolbarContainerStyle(Length(100), Length(24)), b1, b2, more)

	// Invalid ID records sticky error on an isolated tree; Collapsed(invalid) == false.
	errTree := NewTree()
	errTree.SetToolbarItem(NodeID(999999), ToolbarItemFixed, 0)
	if errTree.Collapsed(NodeID(999999)) {
		t.Fatal("Collapsed(invalid) should be false")
	}
	errRoot := errTree.NewNode(toolbarContainerStyle(Length(80), Length(20)))
	if err := errTree.Compute(errRoot, definiteAvailable(80, 20), Options{RoundingScale: 1}); err == nil {
		t.Fatal("expected Compute to fail after SetToolbarItem on missing node")
	}

	mustCompute(t, tree, tb, definiteAvailable(100, 24), Options{RoundingScale: 1})
	// Initially b2(prio 2) kept, b1(prio 1) collapsed.
	if !tree.Collapsed(b1) || tree.Collapsed(b2) || tree.Collapsed(more) {
		t.Fatalf("initial collapse mismatch: b1=%v b2=%v more=%v",
			tree.Collapsed(b1), tree.Collapsed(b2), tree.Collapsed(more))
	}

	// Same kind+priority should be a zero-allocation / cache-preserving no-op.
	tree.SetToolbarItem(b1, ToolbarItemCollapsible, 1)
	if err := tree.Compute(tb, definiteAvailable(100, 24), Options{RoundingScale: 1}); err != nil {
		t.Fatal(err)
	}
	if !tree.Collapsed(b1) || tree.Collapsed(b2) {
		t.Fatalf("no-op SetToolbarItem changed result: b1=%v b2=%v", tree.Collapsed(b1), tree.Collapsed(b2))
	}

	// Mutating priority on child invalidates parent layout and flips collapsed winner.
	tree.SetToolbarItem(b1, ToolbarItemCollapsible, 10)
	mustCompute(t, tree, tb, definiteAvailable(100, 24), Options{RoundingScale: 1})
	if tree.Collapsed(b1) || !tree.Collapsed(b2) || tree.Collapsed(more) {
		t.Fatalf("updated priority did not invalidate parent: b1=%v b2=%v more=%v",
			tree.Collapsed(b1), tree.Collapsed(b2), tree.Collapsed(more))
	}

	// Root node mutation (!hasParent branch).
	rootLeaf := tree.NewNode(toolbarContainerStyle(Length(80), Length(20)))
	mustCompute(t, tree, rootLeaf, definiteAvailable(80, 20), Options{RoundingScale: 1})
	tree.SetToolbarItem(rootLeaf, ToolbarItemFixed, 3)
	mustCompute(t, tree, rootLeaf, definiteAvailable(80, 20), Options{RoundingScale: 1})

	// Invalid ToolbarItemKind sets sticky error surfaced by Compute.
	tree.SetToolbarItem(b1, ToolbarItemKind(99), 0)
	if err := tree.Compute(tb, definiteAvailable(100, 24), Options{RoundingScale: 1}); err == nil {
		t.Fatal("expected Compute to fail after invalid ToolbarItemKind")
	}
}

func TestToolbarOverflowMinContentWithMinSizeMeasuresItemsAtMaxContent(t *testing.T) {
	buildFlexTextToolbar := func(tree *Tree, minW Dimension) (tb, fixed, coll, more NodeID) {
		tbStyle := toolbarContainerStyle(Auto(), Auto())
		tbStyle.MinSize.Width = minW
		tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}

		fixed = tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24)))
		collStyle := toolbarItemStyle(ToolbarItemCollapsible, 1, Auto(), Length(24))
		coll = tree.NewLeaf(collStyle, MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
			w := float32(80) // MaxContent / Definite width
			if avail.Width.Kind == AvailableMinContent {
				w = 20 // MinContent width (e.g. wrapped text)
			}
			if !math.IsNaN(float64(known.Width)) {
				w = known.Width
			}
			h := float32(24)
			if !math.IsNaN(float64(known.Height)) {
				h = known.Height
			}
			return Size[float32]{Width: w, Height: h}
		}))
		more = tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
		tb = tree.NewNode(tbStyle, fixed, coll, more)
		return
	}

	// 1. MinSize.Width=100 under AvailableMinContent must measure coll at MaxContent (80),
	// matching Definite(100): 40 + 4 + 80 = 124 > 100 -> collapse coll and show more.
	treeMin := NewTree()
	tbMin, fixedMin, collMin, moreMin := buildFlexTextToolbar(treeMin, Length(100))
	mustCompute(t, treeMin, tbMin, Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}, Options{RoundingScale: 1})

	treeDef := NewTree()
	tbDef, fixedDef, collDef, moreDef := buildFlexTextToolbar(treeDef, Length(100))
	mustCompute(t, treeDef, tbDef, definiteAvailable(100, 24), Options{RoundingScale: 1})

	if !treeMin.Collapsed(collMin) || treeMin.Collapsed(moreMin) || treeMin.Collapsed(fixedMin) {
		t.Fatalf("MinContent+MinSize(100) collapse mismatch: fixed=%v coll=%v more=%v",
			treeMin.Collapsed(fixedMin), treeMin.Collapsed(collMin), treeMin.Collapsed(moreMin))
	}
	if !treeDef.Collapsed(collDef) || treeDef.Collapsed(moreDef) || treeDef.Collapsed(fixedDef) {
		t.Fatalf("Definite(100) collapse mismatch: fixed=%v coll=%v more=%v",
			treeDef.Collapsed(fixedDef), treeDef.Collapsed(collDef), treeDef.Collapsed(moreDef))
	}
	if treeMin.Layout(tbMin).Size != treeDef.Layout(tbDef).Size ||
		treeMin.Layout(moreMin).Location != treeDef.Layout(moreDef).Location {
		t.Fatalf("MinContent+MinSize(100) layout %+v/%+v != Definite(100) %+v/%+v",
			treeMin.Layout(tbMin), treeMin.Layout(moreMin),
			treeDef.Layout(tbDef), treeDef.Layout(moreDef))
	}

	// 2. When MinSize.Width=130 fits fixed(40)+4+max(80)=124, coll stays kept at 80 (not shrunk to 20).
	treeWide := NewTree()
	tbW, _, collW, moreW := buildFlexTextToolbar(treeWide, Length(130))
	mustCompute(t, treeWide, tbW, Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}, Options{RoundingScale: 1})
	if treeWide.Collapsed(collW) || !treeWide.Collapsed(moreW) {
		t.Fatalf("MinContent+MinSize(130) unexpected collapse: coll=%v more=%v",
			treeWide.Collapsed(collW), treeWide.Collapsed(moreW))
	}
	expectSize(t, treeWide, collW, 80, 24)
}

func TestToolbarOverflowTwoEndpointMinContentAndParentFlexAlignment(t *testing.T) {
	runMinProbe := func(t *testing.T, collW float32, alwaysMore bool, vertical bool) (width, height float32, collCollapsed, moreCollapsed bool) {
		t.Helper()
		tree := NewTree()
		tbStyle := toolbarContainerStyle(Auto(), Auto())
		if vertical {
			tbStyle.FlexDirection = FlexDirectionColumn
			tbStyle.Gap = Size[Dimension]{Width: Length(0), Height: Length(4)}
		} else {
			tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}
		}
		tbStyle.Padding = edges(Length(5)) // inset = 10 counted once
		tbStyle.ToolbarAlwaysShowOverflow = alwaysMore

		mkSize := func(main, cross float32) (Dimension, Dimension) {
			if vertical {
				return Length(cross), Length(main)
			}
			return Length(main), Length(cross)
		}
		fw, fh := mkSize(40, 24)
		cw, ch := mkSize(collW, 24)
		mw, mh := mkSize(24, 24)
		fixed := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, fw, fh))
		coll := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 1, cw, ch))
		more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, mw, mh))
		tb := tree.NewNode(tbStyle, fixed, coll, more)

		avail := Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}
		if vertical {
			avail = Size[AvailableSpace]{Width: MaxContent(), Height: MinContent()}
		}
		mustCompute(t, tree, tb, avail, Options{RoundingScale: 1})
		l := tree.Layout(tb)
		return l.Size.Width, l.Size.Height, tree.Collapsed(coll), tree.Collapsed(more)
	}

	// 1. Short collapsible item (< More 24) keeps all and hides More: 10 + 40 + 4 + 16 = 70 < 78.
	w, _, collC, moreC := runMinProbe(t, 16, false, false)
	if w != 70 || collC || !moreC {
		t.Fatalf("short item should keep all (w=70): w=%.1f collC=%v moreC=%v", w, collC, moreC)
	}

	// 2. Tie (all == collapsed == 68) prefers all-shown: 10 + 40 + 4 + 24 = 78.
	w, _, collC, moreC = runMinProbe(t, 24, false, false)
	if w != 78 || collC || !moreC {
		t.Fatalf("tie should keep all (w=78): w=%.1f collC=%v moreC=%v", w, collC, moreC)
	}

	// 3. Longer item (> More 24) collapses to Fixed+More: 10 + 40 + 4 + 24 = 78 < 94.
	w, _, collC, moreC = runMinProbe(t, 40, false, false)
	if w != 78 || !collC || moreC {
		t.Fatalf("longer item should collapse to 78: w=%.1f collC=%v moreC=%v", w, collC, moreC)
	}

	// 4. Static OverflowItems (alwaysShowOverflow=true) counts More on BOTH endpoints:
	// all = 10 + 40 + 4 + 16 + 4 + 24 = 98, collapsed = 10 + 40 + 4 + 24 = 78 -> picks 78.
	w, _, collC, moreC = runMinProbe(t, 16, true, false)
	if w != 78 || !collC || moreC {
		t.Fatalf("static overflow should count More on both endpoints (w=78): w=%.1f collC=%v moreC=%v", w, collC, moreC)
	}

	// 5. Vertical symmetry: short item keeps all (h=70), long item collapses (h=78).
	_, vh, vCollC, vMoreC := runMinProbe(t, 16, false, true)
	if vh != 70 || vCollC || !vMoreC {
		t.Fatalf("vertical short item mismatch: h=%.1f collC=%v moreC=%v", vh, vCollC, vMoreC)
	}
	_, vh, vCollC, vMoreC = runMinProbe(t, 40, false, true)
	if vh != 78 || !vCollC || vMoreC {
		t.Fatalf("vertical long item mismatch: h=%.1f collC=%v moreC=%v", vh, vCollC, vMoreC)
	}

	// 6. No collapsible items -> always keeps all fixed items (respecting ToolbarAlwaysShowOverflow).
	for _, alwaysMore := range []bool{false, true} {
		tree := NewTree()
		tbStyle := toolbarContainerStyle(Auto(), Auto())
		tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}
		tbStyle.ToolbarAlwaysShowOverflow = alwaysMore
		f1 := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24)))
		f2 := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(30), Length(24)))
		more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
		tb := tree.NewNode(tbStyle, f1, f2, more)
		mustCompute(t, tree, tb, Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}, Options{RoundingScale: 1})
		wantW := float32(74)
		if alwaysMore {
			wantW = 102
		}
		expectSize(t, tree, tb, wantW, 24)
		if tree.Collapsed(more) == alwaysMore {
			t.Fatalf("alwaysMore=%v wrong more collapsed state: %v", alwaysMore, tree.Collapsed(more))
		}
	}

	// 7. 20/80 counterexample in parent Row: collapsible child has MinContent=20 < More(24) but MaxContent=80.
	// Parent Row(Width=72) with unshrinkable sibling(20) shrinks Auto Toolbar; Toolbar MUST report min-content = 76
	// (padding 8 + Fixed 40 + gap 4 + More 24), NOT 72 (using 20), so More fits cleanly without clipping!
	buildRowCounterexample := func(minW, maxW float32, vertical bool) {
		tree := NewTree()
		tbStyle := toolbarContainerStyle(Auto(), Auto())
		tbStyle.Padding = edges(Length(4)) // inset = 8
		if vertical {
			tbStyle.FlexDirection = FlexDirectionColumn
			tbStyle.Gap = Size[Dimension]{Width: Length(0), Height: Length(4)}
		} else {
			tbStyle.Gap = Size[Dimension]{Width: Length(4), Height: Length(0)}
		}
		mkDim := func(main, cross float32) (Dimension, Dimension) {
			if vertical {
				return Length(cross), Length(main)
			}
			return Length(main), Length(cross)
		}
		fw, fh := mkDim(40, 24)
		mw, mh := mkDim(24, 24)
		fixed := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, fw, fh))
		var minQueries, maxQueries int
		coll := tree.NewLeaf(toolbarItemStyle(ToolbarItemCollapsible, 1, Auto(), Auto()),
			MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
				a := avail.Width
				if vertical {
					a = avail.Height
				}
				m := maxW
				if a.Kind == AvailableMinContent {
					minQueries++
					m = minW
				} else {
					maxQueries++
				}
				if vertical {
					w, h := float32(24), m
					if !math.IsNaN(float64(known.Width)) {
						w = known.Width
					}
					if !math.IsNaN(float64(known.Height)) {
						h = known.Height
					}
					return Size[float32]{Width: w, Height: h}
				}
				w, h := m, float32(24)
				if !math.IsNaN(float64(known.Width)) {
					w = known.Width
				}
				if !math.IsNaN(float64(known.Height)) {
					h = known.Height
				}
				return Size[float32]{Width: w, Height: h}
			}))
		more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, mw, mh))
		tb := tree.NewNode(tbStyle, fixed, coll, more)

		sibStyle := DefaultStyle()
		sibStyle.Display = DisplayFlex
		sibStyle.FlexShrink = 0
		sw, sh := mkDim(20, 24)
		sibStyle.Size = Size[Dimension]{Width: sw, Height: sh}
		sib := tree.NewNode(sibStyle)

		rowStyle := DefaultStyle()
		rowStyle.Display = DisplayFlex
		if vertical {
			rowStyle.FlexDirection = FlexDirectionColumn
			rowStyle.Size = Size[Dimension]{Width: Length(40), Height: Length(50)}
		} else {
			rowStyle.FlexDirection = FlexDirectionRow
			rowStyle.Size = Size[Dimension]{Width: Length(50), Height: Length(40)}
		}
		row := tree.NewNode(rowStyle, tb, sib)

		mustCompute(t, tree, row, maxContentAvailable(), Options{RoundingScale: 1})
		if !layoutCheckEnabled && minQueries > 1 {
			t.Fatalf("ToolbarOverflow issued %d MinContent queries to collapsible item (want <= 1 cached auto-min probe)", minQueries)
		}
		if maxQueries == 0 {
			t.Fatal("expected MaxContent queries for collapsible item")
		}

		tbL := tree.Layout(tb)
		moreL := tree.Layout(more)
		collL := tree.Layout(coll)
		if vertical {
			if maxW == 80 && (tbL.Size.Height != 76 || !tree.Collapsed(coll) || tree.Collapsed(more)) {
				t.Fatalf("vertical 20/80 counterexample failed: tb=%.1f coll=%v more=%v", tbL.Size.Height, tree.Collapsed(coll), tree.Collapsed(more))
			}
			if maxW == 20 && (tbL.Size.Height != 72 || tree.Collapsed(coll) || !tree.Collapsed(more) || collL.Size.Height != 20) {
				t.Fatalf("vertical 10/20 counterexample failed: tb=%.1f collH=%.1f collC=%v moreC=%v", tbL.Size.Height, collL.Size.Height, tree.Collapsed(coll), tree.Collapsed(more))
			}
			if !tree.Collapsed(more) && moreL.Location.Y+moreL.Size.Height > tbL.Size.Height-4+0.01 {
				t.Fatalf("vertical More overflows toolbar content box: more=%.1f+%.1f tb=%.1f", moreL.Location.Y, moreL.Size.Height, tbL.Size.Height)
			}
		} else {
			if maxW == 80 && (tbL.Size.Width != 76 || !tree.Collapsed(coll) || tree.Collapsed(more)) {
				t.Fatalf("horizontal 20/80 counterexample failed: tb=%.1f coll=%v more=%v", tbL.Size.Width, tree.Collapsed(coll), tree.Collapsed(more))
			}
			if maxW == 20 && (tbL.Size.Width != 72 || tree.Collapsed(coll) || !tree.Collapsed(more) || collL.Size.Width != 20) {
				t.Fatalf("horizontal 10/20 counterexample failed: tb=%.1f collW=%.1f collC=%v moreC=%v", tbL.Size.Width, collL.Size.Width, tree.Collapsed(coll), tree.Collapsed(more))
			}
			if !tree.Collapsed(more) && moreL.Location.X+moreL.Size.Width > tbL.Size.Width-4+0.01 {
				t.Fatalf("horizontal More overflows toolbar content box: more=%.1f+%.1f tb=%.1f", moreL.Location.X, moreL.Size.Width, tbL.Size.Width)
			}
		}
	}
	buildRowCounterexample(20, 80, false)
	buildRowCounterexample(10, 20, false)
	buildRowCounterexample(20, 80, true)
	buildRowCounterexample(10, 20, true)

	// 8. MaxSize clamping consistency in Auto Toolbar under AvailableDefinite & AvailableMinContent.
	{
		tree := NewTree()
		tbStyle := toolbarContainerStyle(Auto(), Auto())
		cStyle := toolbarItemStyle(ToolbarItemCollapsible, 1, Auto(), Length(24))
		cStyle.MaxSize.Width = Length(50)
		coll := tree.NewLeaf(cStyle, MeasureFunc(func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
			w := float32(80)
			if !math.IsNaN(float64(known.Width)) {
				w = known.Width
			}
			return Size[float32]{Width: w, Height: 24}
		}))
		more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
		tb := tree.NewNode(tbStyle, coll, more)
		mustCompute(t, tree, tb, Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}, Options{RoundingScale: 1})
		expectSize(t, tree, tb, 24, 24) // More(24) < clamped(50)
		mustCompute(t, tree, tb, definiteAvailable(200, 24), Options{RoundingScale: 1})
		expectSize(t, tree, tb, 50, 24) // MaxWidth(50), not raw flexBasis 80
	}

	// 9. Cold layout query count & L2 auto-min skip check: explicit Width(200) inside wide Row
	// must NOT trigger redundant MinContent probes on non-shrinking Toolbar (ADR-097 L2 preserved).
	for _, tc := range []struct {
		name      string
		collStyle Style
		wantMax   int
	}{
		{"definite-coll", toolbarItemStyle(ToolbarItemCollapsible, 1, Length(60), Length(24)), 1},
		{"auto-coll-min0", func() Style {
			s := toolbarItemStyle(ToolbarItemCollapsible, 1, Auto(), Length(24))
			s.MinSize.Width = Length(0)
			return s
		}(), 2},
		{"auto-coll", toolbarItemStyle(ToolbarItemCollapsible, 1, Auto(), Length(24)), 3},
	} {
		tree := NewTree()
		tbStyle := toolbarContainerStyle(Length(200), Length(24))
		var leafQueries int
		coll := tree.NewLeaf(tc.collStyle,
			MeasureFunc(func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
				leafQueries++
				w := float32(60)
				if !math.IsNaN(float64(known.Width)) {
					w = known.Width
				}
				return Size[float32]{Width: w, Height: 24}
			}))
		more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
		tb := tree.NewNode(tbStyle, coll, more)
		rowStyle := DefaultStyle()
		rowStyle.Display = DisplayFlex
		rowStyle.Size = Size[Dimension]{Width: Length(400), Height: Length(40)}
		row := tree.NewNode(rowStyle, tb)
		mustCompute(t, tree, row, definiteAvailable(400, 40), Options{RoundingScale: 1})
		if !layoutCheckEnabled && leafQueries > tc.wantMax {
			t.Fatalf("%s: unexpected cold measure queries: got %d, want <= %d", tc.name, leafQueries, tc.wantMax)
		}
	}

	// 10. All-DisplayNone/OOF toolbar (len(lines) == 0) under MinContent returns inset-only size cleanly.
	{
		tree := NewTree()
		tbStyle := toolbarContainerStyle(Auto(), Auto())
		tbStyle.Padding = edges(Length(5))
		hiddenStyle := toolbarItemStyle(ToolbarItemCollapsible, 0, Length(40), Length(20))
		hiddenStyle.Display = DisplayNone
		hidden := tree.NewNode(hiddenStyle)
		tb := tree.NewNode(tbStyle, hidden)
		mustCompute(t, tree, tb, Size[AvailableSpace]{Width: MinContent(), Height: MaxContent()}, Options{RoundingScale: 1})
		expectSize(t, tree, tb, 10, 10)
	}
}

func TestToolbarRandomTreesOracle(t *testing.T) {
	const numSeeds = 60
	const numMutations = 12

	type nodeSpec struct {
		style Style
		leafW float32
		leafH float32
	}

	for seed := range uint64(numSeeds) {
		rng := rand.New(rand.NewPCG(seed+9001, seed*7+17))
		incTree := NewTree()

		nodeCount := 6 + rng.IntN(20)
		specs := make([]nodeSpec, nodeCount)
		children := make([][]int, nodeCount)
		ids := make([]NodeID, nodeCount)

		randItemStyle := func(isToolbarChild bool) Style {
			s := DefaultStyle()
			s.Display = DisplayFlex
			if rng.IntN(3) == 0 {
				s.ToolbarOverflow = true
				s.ToolbarAlwaysShowOverflow = rng.IntN(3) == 0
				if rng.IntN(2) == 0 {
					s.FlexDirection = FlexDirectionColumn
				}
				if rng.IntN(4) == 0 {
					s.FlexDirection |= 1 // RowReverse / ColumnReverse
				}
				if rng.IntN(3) == 0 {
					s.Direction = DirectionRTL
				}
			}
			if rng.IntN(5) == 0 {
				s.BoxSizing = ContentBox
			}
			if rng.IntN(3) == 0 {
				s.Gap.Width = Length(float32(rng.IntN(8)))
				s.Gap.Height = Length(float32(rng.IntN(6)))
			}
			if rng.IntN(4) == 0 {
				s.Padding = edges(Length(float32(rng.IntN(6))))
			}
			if rng.IntN(3) == 0 {
				s.Size.Width = Length(float32(20 + rng.IntN(240)))
			}
			if rng.IntN(4) == 0 {
				s.MaxSize.Width = Length(float32(60 + rng.IntN(180)))
			}
			if rng.IntN(5) == 0 {
				s.MinSize.Width = Length(float32(10 + rng.IntN(40)))
			}
			if rng.IntN(5) == 0 {
				s.FlexGrow = float32(rng.IntN(2))
			}
			if isToolbarChild {
				switch rng.IntN(6) {
				case 0:
					s.ToolbarItemKind = ToolbarItemFixed
				case 1:
					s.ToolbarItemKind = ToolbarItemDivider
				case 2:
					s.ToolbarItemKind = ToolbarItemSpacer
				case 3:
					s.ToolbarItemKind = ToolbarItemOverflow
				default:
					s.ToolbarItemKind = ToolbarItemCollapsible
				}
				s.ToolbarPriority = int32(rng.IntN(5) - 2)
				if rng.IntN(14) == 0 {
					s.Display = DisplayNone
				} else if rng.IntN(14) == 0 {
					s.Position = PositionAbsolute
				}
				if rng.IntN(12) == 0 {
					s.Margin.Left = Length(float32(rng.IntN(15) - 5))
				}
			}
			return s
		}

		// Build bottom-up tree (root = nodeCount - 1).
		for i := range nodeCount {
			if i == nodeCount-1 {
				specs[i].style = randItemStyle(false)
				specs[i].style.Display = DisplayFlex
				specs[i].style.ToolbarOverflow = true
			} else {
				specs[i].style = randItemStyle(true)
			}
			specs[i].leafW = float32(12 + rng.IntN(60))
			specs[i].leafH = float32(16 + rng.IntN(20))
		}
		for i := range nodeCount - 1 {
			p := i + 1 + rng.IntN(nodeCount-1-i)
			children[p] = append(children[p], i)
		}

		for i := range nodeCount {
			var chIDs []NodeID
			for _, c := range children[i] {
				chIDs = append(chIDs, ids[c])
			}
			if len(children[i]) == 0 {
				idx := i
				ids[i] = incTree.NewLeaf(specs[i].style, MeasureFunc(func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
					w, h := specs[idx].leafW, specs[idx].leafH
					if !math.IsNaN(float64(known.Width)) {
						w = known.Width
					}
					if !math.IsNaN(float64(known.Height)) {
						h = known.Height
					}
					return Size[float32]{Width: w, Height: h}
				}))
			} else {
				ids[i] = incTree.NewNode(specs[i].style, chIDs...)
			}
		}

		verifyMatchesFresh := func(step int, avail Size[AvailableSpace], opts Options) {
			root := ids[nodeCount-1]
			if err := incTree.Compute(root, avail, opts); err != nil {
				t.Fatalf("seed %d step %d Compute: %v", seed, step, err)
			}
			fresh := NewTree()
			fIDs := make([]NodeID, nodeCount)
			for i := range nodeCount {
				var ch []NodeID
				for _, c := range children[i] {
					ch = append(ch, fIDs[c])
				}
				if len(children[i]) == 0 {
					idx := i
					fIDs[i] = fresh.NewLeaf(specs[i].style, MeasureFunc(func(known Size[float32], _ Size[AvailableSpace]) Size[float32] {
						w, h := specs[idx].leafW, specs[idx].leafH
						if !math.IsNaN(float64(known.Width)) {
							w = known.Width
						}
						if !math.IsNaN(float64(known.Height)) {
							h = known.Height
						}
						return Size[float32]{Width: w, Height: h}
					}))
				} else {
					fIDs[i] = fresh.NewNode(specs[i].style, ch...)
				}
			}
			if err := fresh.Compute(fIDs[nodeCount-1], avail, opts); err != nil {
				t.Fatalf("seed %d step %d fresh Compute: %v", seed, step, err)
			}
			for i := range nodeCount {
				il := incTree.Layout(ids[i])
				fl := fresh.Layout(fIDs[i])
				checkFiniteLayout(t, il)
				if !layoutApproxOrBitEq(il, fl) {
					t.Fatalf("seed %d step %d node %d layout mismatch:\n  inc:   %+v\n  fresh: %+v",
						seed, step, i, il, fl)
				}
				if incTree.Collapsed(ids[i]) != fresh.Collapsed(fIDs[i]) {
					t.Fatalf("seed %d step %d node %d collapsed mismatch: inc=%v fresh=%v",
						seed, step, i, incTree.Collapsed(ids[i]), fresh.Collapsed(fIDs[i]))
				}
			}
		}

		avail := definiteAvailable(float32(80+rng.IntN(320)), float32(60+rng.IntN(260)))
		opts := Options{RoundingScale: 1}
		verifyMatchesFresh(-1, avail, opts)

		for step := range numMutations {
			target := rng.IntN(nodeCount)
			switch rng.IntN(4) {
			case 0: // Mutate style (width, overflow toggle, DisplayNone, kind, priority)
				specs[target].style = randItemStyle(target != nodeCount-1)
				if target == nodeCount-1 {
					specs[target].style.Display = DisplayFlex
				}
				incTree.SetStyle(ids[target], specs[target].style)
			case 1: // Mutate leaf intrinsic width
				if len(children[target]) == 0 {
					specs[target].leafW = float32(8 + rng.IntN(90))
					incTree.MarkDirty(ids[target])
				}
			case 2: // Change viewport constraints and rounding scale
				switch rng.IntN(4) {
				case 0:
					avail = definiteAvailable(float32(40+rng.IntN(400)), float32(40+rng.IntN(300)))
				case 1:
					avail = Size[AvailableSpace]{Width: MinContent(), Height: MinContent()}
				case 2:
					avail = maxContentAvailable()
				case 3:
					avail = definiteAvailable(float32(rng.IntN(160)), float32(rng.IntN(160)))
				}
				scales := []float32{0, 1, 1.5, 2}
				opts.RoundingScale = scales[rng.IntN(len(scales))]
			case 3: // Rotate children of an existing parent
				if len(children[target]) >= 2 {
					last := children[target][len(children[target])-1]
					copy(children[target][1:], children[target][:len(children[target])-1])
					children[target][0] = last
					var chIDs []NodeID
					for _, c := range children[target] {
						chIDs = append(chIDs, ids[c])
					}
					incTree.SetChildren(ids[target], chIDs...)
				}
			}
			verifyMatchesFresh(step, avail, opts)
		}
	}
}

func checkFiniteLayout(t *testing.T, l Layout) {
	t.Helper()
	vals := []float32{
		l.Location.X, l.Location.Y,
		l.Size.Width, l.Size.Height,
		l.ContentSize.Width, l.ContentSize.Height,
		l.OverflowInlineStart,
		l.OverflowBlockStart,
	}
	for _, v := range vals {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("non-finite layout value in %+v", l)
		}
	}
}

func layoutApproxOrBitEq(a, b Layout) bool {
	return a.Order == b.Order &&
		f32BitEq(a.Location.X, b.Location.X) &&
		f32BitEq(a.Location.Y, b.Location.Y) &&
		f32BitEq(a.Size.Width, b.Size.Width) &&
		f32BitEq(a.Size.Height, b.Size.Height) &&
		f32BitEq(a.ContentSize.Width, b.ContentSize.Width) &&
		f32BitEq(a.ContentSize.Height, b.ContentSize.Height) &&
		f32BitEq(a.OverflowInlineStart, b.OverflowInlineStart) &&
		f32BitEq(a.OverflowBlockStart, b.OverflowBlockStart)
}

func TestToolbarOverflowMaxContentFixedSizeAndBasisAlignment(t *testing.T) {
	// 1. Wide parent Row sizing an Auto-width Toolbar whose collapsible item sets both
	// Size.Width and FlexBasis must receive MaxContent from kept items' hypotheticalOuterSize
	// (+ gaps/insets), so a wide parent never under-allocates and falsely collapses buttons.
	{
		tree := NewTree()
		rowStyle := DefaultStyle()
		rowStyle.Display = DisplayFlex
		rowStyle.FlexDirection = FlexDirectionRow

		tbStyle := toolbarContainerStyle(Auto(), Auto())
		tbStyle.Gap.Width = Length(4)
		tbStyle.Padding = edges(Length(2))

		pin := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24)))

		sA := toolbarItemStyle(ToolbarItemCollapsible, 1, Length(40), Length(24))
		sA.FlexBasis = Length(90)
		sA.Margin.Right = Length(6)
		itemA := tree.NewNode(sA)

		sB := toolbarItemStyle(ToolbarItemCollapsible, 0, Length(80), Length(24))
		sB.FlexBasis = Length(30)
		itemB := tree.NewNode(sB)

		more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
		tb := tree.NewNode(tbStyle, pin, itemA, itemB, more)
		row := tree.NewNode(rowStyle, tb)

		mustCompute(t, tree, row, definiteAvailable(400, 40), Options{RoundingScale: 1})
		if tree.Collapsed(pin) || tree.Collapsed(itemA) || tree.Collapsed(itemB) {
			t.Fatalf("expected all items uncollapsed in wide parent: pin=%v a=%v b=%v",
				tree.Collapsed(pin), tree.Collapsed(itemA), tree.Collapsed(itemB))
		}
		if !tree.Collapsed(more) {
			t.Fatal("expected More button collapsed when all items fit")
		}
		// pin(40) + gap(4) + itemA(basis 90 + margin 6) + gap(4) + itemB(basis 30) + inset(4) = 178
		expectSize(t, tree, tb, 178, 28)
	}

	// 2. Auto-width Toolbar with MaxSize under direct AvailableMaxContent collapses against
	// maxInner and reports the kept items' outer span.
	{
		tree := NewTree()
		tbStyle := toolbarContainerStyle(Auto(), Auto())
		tbStyle.MaxSize.Width = Length(120)
		tbStyle.Gap.Width = Length(4)
		tbStyle.Padding = edges(Length(2))

		pin := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(24)))
		sHigh := toolbarItemStyle(ToolbarItemCollapsible, 5, Length(20), Length(24))
		sHigh.FlexBasis = Length(30)
		itemHigh := tree.NewNode(sHigh)
		sLow := toolbarItemStyle(ToolbarItemCollapsible, 1, Length(40), Length(24))
		sLow.FlexBasis = Length(60)
		itemLow := tree.NewNode(sLow)
		more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))

		tb := tree.NewNode(tbStyle, pin, itemHigh, itemLow, more)
		avail := Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()}
		mustCompute(t, tree, tb, avail, Options{RoundingScale: 1})
		if tree.Collapsed(pin) || tree.Collapsed(itemHigh) || !tree.Collapsed(itemLow) || tree.Collapsed(more) {
			t.Fatalf("unexpected collapse under MaxContent+MaxWidth: pin=%v high=%v low=%v more=%v",
				tree.Collapsed(pin), tree.Collapsed(itemHigh), tree.Collapsed(itemLow), tree.Collapsed(more))
		}
		// pin(40) + gap(4) + itemHigh(30) + gap(4) + more(24) + inset(4) = 106
		expectSize(t, tree, tb, 106, 28)
	}
}

func TestToolbarOverflowPersistentCollapseCacheRetention(t *testing.T) {
	tree := NewTree()
	var leafW, leafH float32 = 70, 20
	var sizeCalls int
	leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
		sizeCalls++
		return Size[float32]{Width: leafW, Height: leafH}
	}))
	boxStyle := toolbarItemStyle(ToolbarItemCollapsible, 0, Auto(), Auto())
	box := tree.NewNode(boxStyle, leaf)
	pin := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(20)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(20)))

	tbStyle := toolbarContainerStyle(Length(200), Length(24))
	tbStyle.AlignItems = AlignItemsFlexStart
	tb := tree.NewNode(tbStyle, pin, box, more)

	// 1. Wide pass: box and leaf receive final layout and populate measure caches.
	mustCompute(t, tree, tb, definiteAvailable(400, 40), Options{RoundingScale: 1})
	if tree.Collapsed(box) || sizeCalls == 0 {
		t.Fatalf("expected wide layout visible with measurements: collapsed=%v sizeCalls=%d", tree.Collapsed(box), sizeCalls)
	}
	if !tree.nodes[box].cache.finalLayoutEntry.ok || !tree.nodes[leaf].cache.finalLayoutEntry.ok {
		t.Fatal("expected finalLayoutEntry populated when wide")
	}

	// 2. First narrow pass collapses box: finalLayoutEntry must drop while measure caches survive.
	tbStyle.Size.Width = Length(100)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(400, 40), Options{RoundingScale: 1})
	if !tree.Collapsed(box) {
		t.Fatal("expected box collapsed at width 100")
	}
	if tree.nodes[box].cache.finalLayoutEntry.ok || tree.nodes[leaf].cache.finalLayoutEntry.ok {
		t.Fatal("expected finalLayoutEntry cleared on collapsed box and descendant")
	}
	if tree.nodes[box].cache.validEntries == 0 || tree.nodes[leaf].cache.validEntries == 0 {
		t.Fatal("expected measure caches retained across collapse")
	}

	// 3. Second narrower pass while still collapsed: retained measure entries avoid cold re-measure.
	sizeCalls = 0
	tbStyle.Size.Width = Length(80)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(400, 40), Options{RoundingScale: 1})
	if !tree.Collapsed(box) {
		t.Fatal("expected box still collapsed at width 80")
	}
	if !layoutCheckEnabled && sizeCalls != 0 {
		t.Fatalf("persistently collapsed item re-measured %d times on cache hit, want 0", sizeCalls)
	}

	// 4. Widening restores non-collapsed layout cleanly (no stale zero layout).
	tbStyle.Size.Width = Length(200)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(400, 40), Options{RoundingScale: 1})
	if tree.Collapsed(box) {
		t.Fatal("expected box uncollapsed at width 200")
	}
	expectSize(t, tree, box, 70, 20)
	expectSize(t, tree, leaf, 70, 20)

	// 5. Mutating collapsed descendant style invalidates cleanly via evictedGen + revalidate.
	tbStyle.Size.Width = Length(100)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(400, 40), Options{RoundingScale: 1})
	if !tree.Collapsed(box) {
		t.Fatal("expected box re-collapsed")
	}
	leafW = 90
	tree.MarkDirty(leaf)
	tbStyle.Size.Width = Length(220)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(400, 40), Options{RoundingScale: 1})
	expectSize(t, tree, box, 90, 20)
	expectSize(t, tree, leaf, 90, 20)
}

func TestToolbarOverflowCollapsedBaselineDescendantMarkDirty(t *testing.T) {
	tree := NewTree()
	var leafW, leafH float32 = 50, 12
	var sizeCalls int
	leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
		sizeCalls++
		return Size[float32]{Width: leafW, Height: leafH}
	}))
	childA := tree.NewNode(DefaultStyle(), leaf)
	childB := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
		return Size[float32]{Width: 60, Height: 32}
	}))

	boxStyle := toolbarItemStyle(ToolbarItemCollapsible, 0, Auto(), Auto())
	boxStyle.FlexDirection = FlexDirectionRow
	boxStyle.AlignItems = AlignItemsBaseline
	box := tree.NewNode(boxStyle, childA, childB)

	pin := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(40), Length(30)))
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))

	tbStyle := toolbarContainerStyle(Length(200), Length(140))
	tbStyle.FlexDirection = FlexDirectionColumn
	tbStyle.AlignItems = AlignItemsFlexStart
	tb := tree.NewNode(tbStyle, pin, box, more)

	// 1. Tall pass: baseline row box and its subtree lay out normally.
	mustCompute(t, tree, tb, definiteAvailable(220, 200), Options{RoundingScale: 1})
	if tree.Collapsed(box) || !tree.nodes[box].cache.finalLayoutEntry.ok || !tree.nodes[leaf].cache.finalLayoutEntry.ok {
		t.Fatalf("expected tall layout uncollapsed with final layouts: collapsed=%v boxOK=%v leafOK=%v",
			tree.Collapsed(box), tree.nodes[box].cache.finalLayoutEntry.ok, tree.nodes[leaf].cache.finalLayoutEntry.ok)
	}

	// 2. Short pass collapses box: finalLayoutEntry clears while measure caches survive.
	tbStyle.Size.Height = Length(60)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(220, 200), Options{RoundingScale: 1})
	if !tree.Collapsed(box) {
		t.Fatal("expected box collapsed at height 60")
	}
	for _, id := range []NodeID{box, childA, leaf, childB} {
		if l := tree.Layout(id); l != (Layout{}) || tree.nodes[id].cache.finalLayoutEntry.ok || tree.nodes[id].unrounded != (nodeLayout64{}) {
			t.Fatalf("node %d must keep zero layout without final cache while collapsed: layout=%+v unrounded=%+v finalOK=%v",
				id, l, tree.nodes[id].unrounded, tree.nodes[id].cache.finalLayoutEntry.ok)
		}
	}
	if tree.nodes[box].cache.validEntries == 0 {
		t.Fatal("expected measure caches retained on collapsed baseline box")
	}

	// 3. Unmarked narrow adjustment while collapsed reuses retained measure caches.
	sizeCalls = 0
	tbStyle.Size.Height = Length(59)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(220, 200), Options{RoundingScale: 1})
	if !tree.Collapsed(box) {
		t.Fatal("expected box still collapsed at height 59")
	}
	if !layoutCheckEnabled && sizeCalls != 0 {
		t.Fatalf("persistently collapsed item re-measured %d times on cache hit, want 0", sizeCalls)
	}

	// 4. MarkDirty on collapsed baseline descendant under unchanged short constraint:
	// box height stays 32 (below childB), yet revalidate must NOT run answersUnchanged
	// and pollute childA/childB/leaf with non-zero layouts from calculateBaselines.
	leafH = 16
	tree.MarkDirty(leaf)
	mustCompute(t, tree, tb, definiteAvailable(220, 200), Options{RoundingScale: 1})
	if !tree.Collapsed(box) {
		t.Fatal("expected box still collapsed after descendant MarkDirty")
	}
	for _, id := range []NodeID{box, childA, leaf, childB} {
		if l := tree.Layout(id); l != (Layout{}) || tree.nodes[id].cache.finalLayoutEntry.ok || tree.nodes[id].unrounded != (nodeLayout64{}) {
			t.Fatalf("collapsed baseline node %d polluted after MarkDirty: layout=%+v unrounded=%+v finalOK=%v",
				id, l, tree.nodes[id].unrounded, tree.nodes[id].cache.finalLayoutEntry.ok)
		}
	}

	// 5. Re-expanding restores box with updated leaf height cleanly.
	tbStyle.Size.Height = Length(140)
	tree.SetStyle(tb, tbStyle)
	mustCompute(t, tree, tb, definiteAvailable(220, 200), Options{RoundingScale: 1})
	if tree.Collapsed(box) {
		t.Fatal("expected box uncollapsed at height 140")
	}
	expectSize(t, tree, box, 110, 32)
	expectSize(t, tree, leaf, 50, 16)
}

func TestPrepareLeafReuse(t *testing.T) {
	tree := NewTree()
	leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		return Size[float32]{Width: 90, Height: 20}
	}))
	item := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(180), Length(24)), leaf)
	other := tree.NewNode(toolbarItemStyle(ToolbarItemFixed, 0, Length(30), Length(24)))
	root := tree.NewNode(toolbarContainerStyle(Length(320), Length(32)), item, other)
	second := tree.NewNode(DefaultStyle())
	avail, opts := maxContentAvailable(), Options{RoundingScale: 1}
	if tree.PrepareLeafReuse(leaf, root, avail, opts, true) {
		t.Fatal("cold tree checked external inputs")
	}
	if err := tree.Compute(root, avail, opts); err != nil {
		t.Fatal(err)
	}
	changed := avail
	changed.Width = Definite(120)
	if tree.PrepareLeafReuse(leaf, second, avail, opts, true) ||
		tree.PrepareLeafReuse(leaf, root, changed, opts, true) ||
		tree.PrepareLeafReuse(leaf, root, avail, Options{RoundingScale: 2}, true) {
		t.Fatal("full invalidation checked external inputs")
	}
	if !tree.PrepareLeafReuse(leaf, root, avail, opts, true) {
		t.Fatal("stable visible leaf lost its cached measurement")
	}
	// A pending ancestor can change the partition. A second dynamic input
	// can do so even without a style mutation.
	for _, sole := range []bool{false, true} {
		if sole {
			tree.MarkDirty(root)
		}
		if tree.PrepareLeafReuse(leaf, root, avail, opts, sole) {
			t.Fatal("preflight ran before a possible partition change")
		}
		for _, id := range []NodeID{leaf, item, root} {
			if tree.nodes[id].cache.nonEmpty {
				t.Errorf("node %d retained an answer", id)
			}
		}
		if !tree.nodes[other].cache.finalLayoutEntry.ok {
			t.Error("sibling cache cleared")
		}
		if err := tree.Compute(root, avail, opts); err != nil {
			t.Fatal(err)
		}
	}
	tree.MarkDirty(other)
	if tree.PrepareLeafReuse(other, root, avail, opts, true) {
		t.Fatal("dirty leaf checked stale inputs")
	}
}

func TestToolbarItemStyleKeepsResolvedPolicy(t *testing.T) {
	tree := NewTree()
	style := toolbarItemStyle(ToolbarItemFixed, 0, Length(80), Length(24))
	item, more := tree.NewNode(style), tree.NewNode(style)
	root := tree.NewNode(toolbarContainerStyle(Length(240), Length(32)), item, more)
	tree.SetToolbarItem(item, ToolbarItemCollapsible, 7)
	tree.SetToolbarItem(more, ToolbarItemOverflow, 0)
	compute := func() { mustCompute(t, tree, root, maxContentAvailable(), Options{}) }
	compute()
	tree.SetToolbarItemStyle(item, style)
	tree.SetToolbarItemStyle(more, style)
	tree.SetToolbarItem(item, ToolbarItemCollapsible, 7)
	tree.SetToolbarItem(more, ToolbarItemOverflow, 0)
	if len(tree.pending) != 0 || !tree.nodes[item].cache.finalLayoutEntry.ok {
		t.Fatal("unchanged item or overflow button dirtied the toolbar")
	}
	checkChange := func(name string) {
		t.Helper()
		if !tree.nodes[root].pending || tree.nodes[item].cache.nonEmpty {
			t.Fatalf("%s change did not invalidate the item and toolbar", name)
		}
		compute()
	}
	tree.SetToolbarItem(item, ToolbarItemCollapsible, 8)
	checkChange("priority")
	style.Size.Width = Length(90)
	tree.SetToolbarItemStyle(item, style)
	checkChange("width")
	if got := tree.nodes[item].style; got.ToolbarItemKind != ToolbarItemCollapsible || got.ToolbarPriority != 8 {
		t.Fatal("box update lost the overflow policy")
	}
	tree.SetToolbarItem(item, ToolbarItemFixed, 0)
	checkChange("kind")
	tree.SetToolbarItem(item, ToolbarItemCollapsible, 7)
	compute()
	tree.SetStyle(item, style)
	checkChange("full style")
}

func TestPrepareLeafReuseSteadyCollapse(t *testing.T) {
	tree := NewTree()
	leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		return Size[float32]{Width: 90, Height: 20}
	}))
	item := tree.NewNode(toolbarItemStyle(ToolbarItemCollapsible, 0, Length(180), Length(24)), leaf)
	more := tree.NewNode(toolbarItemStyle(ToolbarItemOverflow, 0, Length(24), Length(24)))
	style := toolbarContainerStyle(Length(80), Length(32))
	tb := tree.NewNode(style, item, more)
	root := tree.NewNode(DefaultStyle(), tb)
	avail, opts := maxContentAvailable(), Options{RoundingScale: 1}
	mustCompute(t, tree, root, avail, opts)
	if !tree.Collapsed(item) || len(tree.pending) != 0 || tree.nodes[leaf].cache.nonEmpty {
		t.Fatal("expected a stable collapsed item with an unmeasured leaf")
	}
	if tree.PrepareLeafReuse(leaf, root, avail, opts, true) {
		t.Fatal("unmeasured leaf requested input validation")
	}
	for _, id := range []NodeID{root, tb} {
		if !tree.nodes[id].cache.finalLayoutEntry.ok {
			t.Errorf("steady collapse cleared node %d", id)
		}
	}

	// A retained item kind alone cannot cause partitioning.
	style.ToolbarOverflow = false
	tree.SetStyle(tb, style)
	mustCompute(t, tree, root, avail, opts)
	if !tree.PrepareLeafReuse(leaf, root, avail, opts, false) {
		t.Fatal("inactive toolbar policy prevented reuse")
	}
}

func TestPrepareLeafReuseCollapsedBaseline(t *testing.T) {
	for _, mode := range []string{"dependency", "evicted"} {
		t.Run(mode, func(t *testing.T) {
			tree := NewTree()
			first := func(Size[float32]) LeafBaselines { return LeafBaselines{First: 20, HasFirst: true} }
			editor := &testBaselineLeaf{measure: fixedMeasure(180, 34), baselines: first}
			leaf := tree.NewLeaf(DefaultStyle(), editor)
			g := DefaultStyle()
			g.Display, g.AlignItems = DisplayGrid, AlignItemsEnd
			g.Size = Size[Dimension]{Width: Length(180), Height: Length(80)}
			g.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(180)))
			g.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(80)))
			grid := tree.NewNode(g, leaf)
			peer := tree.NewLeaf(DefaultStyle(), &testBaselineLeaf{measure: fixedMeasure(100, 66), baselines: first})
			r := toolbarItemStyle(ToolbarItemCollapsible, 0, Length(280), Auto())
			r.AlignItems = AlignItemsBaseline
			row := tree.NewNode(r, grid, peer)
			tb := toolbarContainerStyle(Length(280), Length(104))
			tb.FlexDirection = FlexDirectionColumn
			root := tree.NewNode(tb, row)
			avail, opts := maxContentAvailable(), Options{}
			mustCompute(t, tree, root, avail, opts)

			// The grid baseline is 80 - 34 + 20. The peer adds 46 below it.
			if !tree.Collapsed(row) || len(tree.pending) != 0 || tree.nodes[leaf].cache.nonEmpty ||
				tree.baselines == nil || !tree.baselines.deps.has(leaf) {
				t.Fatal("expected a collapsed 112px row with only a baseline dependency on the leaf")
			}
			if mode == "evicted" {
				// Losing the row's questions retires the grid's child edge too.
				tree.dropBaselineChildren(row, true)
				if tree.baselines.deps.has(leaf) || tree.nodes[leaf].evictedGen != tree.nodes[grid].cacheGen {
					t.Fatal("expected only the current parent's eviction marker")
				}
			}
			editor.measure = fixedMeasure(180, 50)
			if tree.PrepareLeafReuse(leaf, root, avail, opts, true) || tree.nodes[root].cache.nonEmpty {
				t.Fatal("partition retained the old baseline or requested eager validation")
			}
			compareFreshLayout(t, tree, root, avail, opts)
			if tree.Collapsed(row) || tree.Layout(row).Size.Height != 96 || tree.Layout(leaf).Size.Height != 50 {
				t.Fatalf("expected expanded 96px row, got row=%+v leaf=%+v", tree.Layout(row), tree.Layout(leaf))
			}
		})
	}
}

func TestPrepareLeafReuseEvictionVisibility(t *testing.T) {
	tree := NewTree()
	leaf := tree.NewLeaf(DefaultStyle(), fixedMeasure(20, 10))
	parent := tree.NewNode(DefaultStyle(), leaf)
	root := tree.NewNode(DefaultStyle(), parent)
	avail, opts := maxContentAvailable(), Options{}
	mustCompute(t, tree, root, avail, opts)
	// Isolate the marker left when a parent loses its last known answer.
	tree.clearCache(leaf)
	tree.nodes[leaf].evictedGen = tree.nodes[parent].cacheGen
	reuse := func() bool { return tree.PrepareLeafReuse(leaf, root, avail, opts, true) }
	if !reuse() {
		t.Fatal("current eviction must trigger input validation outside a toolbar")
	}
	hidden := DefaultStyle()
	hidden.Display = DisplayNone
	tree.SetStyle(root, hidden)
	mustCompute(t, tree, root, avail, opts)
	if !tree.hasCachedAnswer(leaf) || reuse() {
		t.Fatal("ancestor hiding must suppress validation despite a current eviction")
	}
	tree.clearCache(parent)
	if tree.hasCachedAnswer(leaf) {
		t.Fatal("old eviction outlived the parent's cache generation")
	}
	tree.SetStyle(root, DefaultStyle())
	tree.SetStyle(leaf, hidden)
	mustCompute(t, tree, root, avail, opts)
	tree.nodes[leaf].evictedGen = tree.nodes[parent].cacheGen
	if reuse() {
		t.Fatal("hidden leaf requested input validation")
	}
}
