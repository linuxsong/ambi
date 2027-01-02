package layout

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// compareFreshLayout rebuilds the same input without copying caches or layout
// results, and compares every field of every reachable node exactly.
func compareFreshLayout(t *testing.T, tree *Tree, root NodeID, available Size[AvailableSpace], opts Options) {
	t.Helper()
	fresh, ids := freshCopy(tree, root)
	mustCompute(t, tree, root, available, opts)
	mustCompute(t, fresh, ids[root], available, opts)
	for id, other := range ids {
		diff := nodeResultDiff(tree, fresh, id, other, opts.RoundingScale > 0)
		if diff == "" {
			continue
		}
		for p := id; ; p = tree.nodes[p].parent {
			n := &tree.nodes[p]
			t.Logf("ancestor %d display=%v parent=%d hasParent=%v children=%v", p, n.style.Display, n.parent, n.hasParent, n.children)
			if !n.hasParent {
				break
			}
		}
		t.Fatalf("node %d incremental %s", id, diff)
	}
}

// freshCopy copies the styles and leaves of root's subtree to a new tree and
// returns it with the copy of each node.
func freshCopy(tree *Tree, root NodeID) (*Tree, map[NodeID]NodeID) {
	fresh := NewTree()
	ids := map[NodeID]NodeID{}
	var copyNode func(NodeID) NodeID
	copyNode = func(id NodeID) NodeID {
		n := &tree.nodes[id]
		children := make([]NodeID, len(n.children))
		for i, c := range n.children {
			children[i] = copyNode(c)
		}
		copied := fresh.NewNode(n.style, children...)
		fresh.SetLeaf(copied, n.leaf)
		ids[id] = copied
		return copied
	}
	copyNode(root)
	return fresh, ids
}

// nodeResultDiff describes the first difference between the results of id in
// tree and other in fresh, or returns "". The solver's end edges and the
// commit's inputs only exist if rounded.
func nodeResultDiff(tree, fresh *Tree, id, other NodeID, rounded bool) string {
	if got, want := tree.Layout(id), fresh.Layout(other); !layoutBitEq(got, want) {
		return fmt.Sprintf("layout differs\n got: %+v\nwant: %+v", got, want)
	}
	gotRect, gotOK := tree.PhysicalRect(id)
	wantRect, wantOK := fresh.PhysicalRect(other)
	if gotRect != wantRect || gotOK != wantOK {
		return fmt.Sprintf("PhysicalRect = %+v, %v, want %+v, %v", gotRect, gotOK, wantRect, wantOK)
	}
	gotBorder, gotOK := tree.PhysicalBorder(id)
	wantBorder, wantOK := fresh.PhysicalBorder(other)
	if gotBorder != wantBorder || gotOK != wantOK {
		return fmt.Sprintf("PhysicalBorder = %+v, %v, want %+v, %v", gotBorder, gotOK, wantBorder, wantOK)
	}
	if !rounded {
		return ""
	}
	if got, want := tree.physEnd(id), fresh.physEnd(other); !point64BitEq(got, want) {
		return fmt.Sprintf("physEnd = %v, want %v", got, want)
	}
	n, o := &tree.nodes[id], &fresh.nodes[other]
	if !f32BitEq(n.roundScale, o.roundScale) || !point64BitEq(n.roundOrigin, o.roundOrigin) {
		return fmt.Sprintf("commit input = %v at %v, want %v at %v", n.roundScale, n.roundOrigin, o.roundScale, o.roundOrigin)
	}
	return ""
}

// TestNodeResultDiffSeesSubpixelState changes stored float64 state without
// moving any pixel. Such a difference surfaces only at another origin, so the
// comparison has to look at the state itself.
func TestNodeResultDiffSeesSubpixelState(t *testing.T) {
	tree := NewTree()
	grow := DefaultStyle()
	grow.FlexGrow = 1
	leaf := tree.NewLeaf(grow, nil)
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(101.3, 20.2)
	root := tree.NewNode(rootStyle, leaf)
	available, opts := definiteAvailable(200, 200), Options{RoundingScale: 1.75}
	fresh, ids := freshCopy(tree, root)
	mustCompute(t, tree, root, available, opts)
	mustCompute(t, fresh, ids[root], available, opts)
	diff := func(rounded bool) string { return nodeResultDiff(tree, fresh, leaf, ids[leaf], rounded) }
	if got := diff(true); got != "" {
		t.Fatalf("equal trees differ: %s", got)
	}

	for _, tc := range []struct {
		name  string
		state *float64
	}{
		{"physEnd = ", &tree.physEnds[leaf].X},
		{"physEnd = ", &tree.physEnds[leaf].Y},
		{"commit input = ", &tree.nodes[leaf].roundOrigin.X},
	} {
		old, rect := *tc.state, mustPhysRect(t, tree, leaf)
		*tc.state = math.Nextafter(old, math.Inf(1))
		commitAt(tree, root, 0, 0)
		if tc.name == "commit input = " {
			*tc.state = math.Nextafter(old, math.Inf(1)) // The commit restored it.
		}
		if got := mustPhysRect(t, tree, leaf); got != rect {
			t.Fatalf("one ulp moved a pixel: %+v, want %+v", got, rect)
		}
		if got := diff(true); !strings.HasPrefix(got, tc.name) {
			t.Errorf("diff = %q, want one in %q", got, tc.name)
		}
		if got := diff(false); got != "" {
			t.Errorf("the public results differ too: %s", got)
		}
		*tc.state = old
	}
}

func layoutBitEq(a, b Layout) bool {
	return a.Order == b.Order &&
		pointBitEq(a.Location, b.Location) &&
		sizeBitEq(a.Size, b.Size) &&
		sizeBitEq(a.ContentSize, b.ContentSize) &&
		f32BitEq(a.OverflowInlineStart, b.OverflowInlineStart) &&
		f32BitEq(a.OverflowBlockStart, b.OverflowBlockStart) &&
		rectBitEq(a.Border, b.Border) &&
		rectBitEq(a.Padding, b.Padding) &&
		rectBitEq(a.Margin, b.Margin) &&
		sizeBitEq(a.Scrollbar, b.Scrollbar)
}

func TestPersistentMeasurementInvalidation(t *testing.T) {
	tree := NewTree()
	width, calls, otherCalls := float32(10), 0, 0
	measure := MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		calls++
		return Size[float32]{Width: width, Height: 10}
	})
	leaf := tree.NewLeaf(DefaultStyle(), measure)
	other := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		otherCalls++
		return Size[float32]{Width: 20, Height: 10}
	}))
	s := DefaultStyle()
	s.Size = lengthSize(300, 100)
	root := tree.NewNode(s, leaf, other)
	available := definiteAvailable(300, 100)
	mustCompute(t, tree, root, available, Options{})
	before := calls
	tree.SetStyle(leaf, DefaultStyle())
	tree.SetChildren(root, leaf, other)
	tree.SetLeaf(leaf, measure)
	mustCompute(t, tree, root, available, Options{})
	if !layoutCheckEnabled && calls != before {
		t.Fatalf("unchanged inputs remeasured leaf: %d -> %d", before, calls)
	}
	width = 35
	tree.MarkDirty(leaf)
	rootGen := tree.nodes[root].cacheGen
	before = calls
	otherBefore := otherCalls
	mustCompute(t, tree, root, available, Options{})
	if calls == before || (!layoutCheckEnabled && otherCalls != otherBefore) {
		t.Fatalf("measurement calls after leaf mutation: changed %d -> %d, sibling %d -> %d", before, calls, otherBefore, otherCalls)
	}
	if tree.nodes[root].cacheGen == rootGen {
		t.Fatal("a changed answer did not recompute the parent")
	}
	compareFreshLayout(t, tree, root, available, Options{})
	width = 48
	tree.InvalidateAll()
	compareFreshLayout(t, tree, root, available, Options{})

	// Function identity is not a valid measurement signature. A fresh closure
	// with unchanged inputs keeps the cache; a changed input needs MarkDirty.
	before = calls
	tree.SetLeaf(leaf, MeasureFunc(func(k Size[float32], a Size[AvailableSpace]) Size[float32] { return measure(k, a) }))
	mustCompute(t, tree, root, available, Options{})
	if !layoutCheckEnabled && calls != before {
		t.Fatal("replacing a non-nil closure invalidated cached measurements")
	}
	tree.SetLeaf(leaf, nil)
	compareFreshLayout(t, tree, root, available, Options{})
	tree.SetLeaf(leaf, measure)
	compareFreshLayout(t, tree, root, available, Options{})
}

func TestPersistentTreeChanges(t *testing.T) {
	tree := NewTree()
	a := tree.NewLeaf(DefaultStyle(), wrapMeasure(2, nil))
	b := tree.NewLeaf(DefaultStyle(), wrapMeasure(7, nil))
	abs := DefaultStyle()
	abs.Position = PositionAbsolute
	abs.Size = Size[Dimension]{Width: Percent(40), Height: Length(13.3)}
	abs.Inset = Rect[Dimension]{Left: Percent(20), Top: Length(1.3), Right: Auto(), Bottom: Auto()}
	c := tree.NewLeaf(abs, nil)
	col := DefaultStyle()
	col.FlexDirection = FlexDirectionColumn
	col.Gap.Height = Length(1.3)
	left := tree.NewNode(col, a, b)
	right := tree.NewNode(col, c)
	rootStyle := DefaultStyle()
	rootStyle.Size = lengthSize(203.3, 100.7)
	root := tree.NewNode(rootStyle, left, right)
	available := definiteAvailable(203.3, 100.7)
	check := func() { compareFreshLayout(t, tree, root, available, Options{RoundingScale: 1.25}) }
	check()
	tree.SetChildren(left, b, a)
	check()
	tree.SetChildren(right, a, c) // move from another parent
	if !slices.Equal(tree.childIDs(left), []NodeID{b}) {
		t.Fatal("reparenting did not detach the old parent's child")
	}
	check()
	hidden := col
	hidden.Display = DisplayNone
	tree.SetStyle(right, hidden)
	check()
	// A sibling rebuild visits the unchanged hidden child. Its cached zero
	// size must not preserve the order assigned by the flex parent.
	tree.SetLeaf(b, wrapMeasure(9, nil))
	tree.MarkDirty(b)
	check()
	tree.SetLeaf(a, wrapMeasure(14, nil))
	tree.MarkDirty(a) // hidden nodes have no cache, but must dirty ancestors
	check()
	tree.SetStyle(right, col)
	check()

	tree.Remove(b)
	if tree.Layout(b) != (Layout{}) || tree.Len() != 5 {
		t.Fatal("removed node is still live")
	}
	recycled := tree.NewLeaf(DefaultStyle(), fixedMeasure(17, 19))
	if recycled != b {
		t.Fatalf("released handle %d was not reused: got %d", b, recycled)
	}
	tree.SetChildren(right, recycled, a, c)
	check()
	tree.Remove(left)
	check()
	if tree.Len() != 5 {
		t.Fatalf("live count = %d, want 5", tree.Len())
	}

	for _, scale := range []float32{2, 0, 1, 1.25} {
		for _, space := range []Size[AvailableSpace]{available, definiteAvailable(141, 80), maxContentAvailable()} {
			compareFreshLayout(t, tree, root, space, Options{RoundingScale: scale})
		}
	}
	// Computing a formerly nested node as a root changes its stored position.
	// Going back to the whole tree must not reuse the old ancestor's layout.
	compareFreshLayout(t, tree, a, available, Options{RoundingScale: 1.25})
	check()
}

// A change whose answers to the parent are unchanged must not recompute the
// ancestors, but must still lay out its own subtree and re-round it.
func TestPersistentRevalidationCutoff(t *testing.T) {
	tree := NewTree()
	rowStyle := DefaultStyle()
	rowStyle.Gap.Width = Length(3.3)
	var labels []NodeID
	var rows []NodeID
	for i := range 4 {
		label := tree.NewLeaf(DefaultStyle(), fixedMeasure(40.4, 10.2))
		value := tree.NewLeaf(DefaultStyle(), fixedMeasure(12.6, 10.2))
		labels = append(labels, label)
		rows = append(rows, tree.NewNode(rowStyle, label, value))
		_ = i
	}
	col := DefaultStyle()
	col.FlexDirection = FlexDirectionColumn
	col.Gap.Height = Length(1.7)
	list := tree.NewNode(col, rows...)
	rootStyle := DefaultStyle()
	rootStyle.FlexDirection = FlexDirectionColumn
	rootStyle.Size = lengthSize(300.5, 200.5)
	root := tree.NewNode(rootStyle, list)
	available := definiteAvailable(300.5, 200.5)
	opts := Options{RoundingScale: 1.25}
	mustCompute(t, tree, root, available, opts)

	gens := func(ids ...NodeID) []uint32 {
		var g []uint32
		for _, id := range ids {
			g = append(g, tree.nodes[id].cacheGen)
		}
		return g
	}
	// A wider label moves its sibling but keeps the row's height: the cutoff
	// is at the row.
	tree.SetLeaf(labels[1], fixedMeasure(57.9, 10.2))
	tree.MarkDirty(labels[1])
	before := gens(root, list, rows[0], rows[1])
	compareFreshLayout(t, tree, root, available, opts)
	after := gens(root, list, rows[0], rows[1])
	if after[0] != before[0] || after[1] != before[1] || after[2] != before[2] {
		t.Fatalf("unchanged answers recomputed ancestors or siblings: %v -> %v", before, after)
	}
	if after[3] == before[3] {
		t.Fatal("the label's changed width did not recompute its row")
	}
	// A taller label changes the row's height: the list is recomputed.
	tree.SetLeaf(labels[2], fixedMeasure(57.9, 24.6))
	tree.MarkDirty(labels[2])
	before = gens(root, list)
	compareFreshLayout(t, tree, root, available, opts)
	if after := gens(root, list); after[1] == before[1] {
		t.Fatal("a changed row height did not recompute the list")
	}
	// Several changes in one pass, nested in each other.
	tree.SetLeaf(labels[0], fixedMeasure(30.1, 10.2))
	tree.MarkDirty(labels[0])
	tree.SetLeaf(labels[3], fixedMeasure(30.1, 18.2))
	tree.MarkDirty(labels[3])
	tree.SetChildren(rows[2], labels[2])
	compareFreshLayout(t, tree, root, available, opts)
}

// A node that dropped a cache entry no longer knows every question its parent
// asked, so a change to it must recompute the parent.
func TestPersistentRevalidationEviction(t *testing.T) {
	tree := NewTree()
	words := 9
	leaf := tree.NewLeaf(DefaultStyle(), wrapMeasure(words, nil))
	col := DefaultStyle()
	col.FlexDirection = FlexDirectionColumn
	inner := tree.NewNode(col, leaf)
	spacer := tree.NewLeaf(DefaultStyle(), nil)
	rowStyle := DefaultStyle()
	rowStyle.AlignItems = AlignItemsStart
	rowStyle.Size = lengthSize(400, 300)
	root := tree.NewNode(rowStyle, spacer, inner)
	available := definiteAvailable(400, 300)
	opts := Options{RoundingScale: 2}
	mustCompute(t, tree, root, available, opts)
	// Each spacer width asks the column (and so the leaf) new questions
	// without clearing the column's cache.
	for i := range 14 {
		s := DefaultStyle()
		s.Size.Width = Length(float32(40 + 17*i))
		tree.SetStyle(spacer, s)
		compareFreshLayout(t, tree, root, available, opts)
	}
	if tree.nodes[leaf].evictedGen != tree.nodes[inner].cacheGen {
		t.Fatal("expected the leaf to have dropped one of its parent's questions")
	}
	innerGen := tree.nodes[inner].cacheGen
	tree.SetLeaf(leaf, wrapMeasure(words, nil)) // same answers, but unverifiable
	tree.MarkDirty(leaf)
	compareFreshLayout(t, tree, root, available, opts)
	if tree.nodes[inner].cacheGen == innerGen {
		t.Fatal("a change after an eviction did not recompute the parent")
	}
	for i := range 14 {
		s := DefaultStyle()
		s.Size.Width = Length(float32(40 + 17*(13-i)))
		tree.SetStyle(spacer, s)
		tree.SetLeaf(leaf, wrapMeasure(words+i%2, nil))
		tree.MarkDirty(leaf)
		compareFreshLayout(t, tree, root, available, opts)
	}
}

func TestPersistentMutationValidation(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		mutate     func(*Tree, NodeID, NodeID)
	}{
		{"duplicate", "duplicate", func(tr *Tree, root, leaf NodeID) { tr.SetChildren(root, leaf, leaf) }},
		{"cycle", "cycle", func(tr *Tree, root, leaf NodeID) { tr.SetChildren(leaf, root) }},
		{"missing child", "does not exist", func(tr *Tree, root, _ NodeID) { tr.SetChildren(root, 100) }},
		{"removed child", "does not exist", func(tr *Tree, root, _ NodeID) {
			x := tr.NewLeaf(DefaultStyle(), nil)
			tr.Remove(x)
			tr.SetChildren(root, x)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := NewTree()
			leaf := tree.NewLeaf(DefaultStyle(), fixedMeasure(10, 10))
			root := tree.NewNode(DefaultStyle(), leaf)
			mustCompute(t, tree, root, maxContentAvailable(), Options{})
			tc.mutate(tree, root, leaf)
			if !slices.Equal(tree.childIDs(root), []NodeID{leaf}) || tree.nodes[leaf].parent != root || !tree.nodes[leaf].hasParent {
				t.Fatal("invalid mutation changed existing links")
			}
			if err := tree.Compute(root, maxContentAvailable(), Options{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Compute error = %v, want %q", err, tc.want)
			}
		})
	}
}

// A measurement made for one parent height must not answer for another
// (D114; minimized from a TestPersistentRandomChanges seed).
func TestPersistentCacheParentHeight(t *testing.T) {
	style := func(set func(*Style)) Style {
		s := DefaultStyle()
		set(&s)
		return s
	}
	tree := NewTree()
	// mid is 159 tall (115 padding and its child's 44), unless its parent's
	// height is known, which resolves max-height 0% and leaves 115.
	inner := tree.NewNode(style(func(s *Style) { s.Border.Bottom = Length(44) }))
	mid := tree.NewNode(style(func(s *Style) {
		s.MaxSize.Height = Percent(0)
		s.Padding.Bottom = Length(115)
	}), inner)
	wrap := tree.NewNode(style(func(s *Style) { s.FlexWrap = FlexWrapWrap }), mid)
	root := tree.NewNode(style(func(s *Style) { s.FlexDirection = FlexDirectionColumn }), wrap)
	available := definiteAvailable(100, 100)
	// The final layout of wrap, 159 tall, measures mid's height at width 0
	// with parent height 159.
	mustCompute(t, tree, root, available, Options{})
	// As a row item wrap is sized with no known height, which measures mid
	// the same way but with no parent height.
	tree.SetStyle(root, style(func(s *Style) { s.Size.Width = Length(0) }))
	compareFreshLayout(t, tree, root, available, Options{})
	if got := tree.Layout(wrap).Size.Height; got != 159 {
		t.Fatalf("wrap height = %v, want 159", got)
	}
}

// Measuring baseline-aligned descendants must preserve cached geometry (D114).
func TestPersistentCacheBaselineMeasurement(t *testing.T) {
	style := func(set func(*Style)) Style {
		s := DefaultStyle()
		set(&s)
		return s
	}
	tree := NewTree()
	// inner sits at the bottom of column, which is as tall as row once
	// row's height is known and 10 tall before.
	inner := tree.NewNode(style(func(s *Style) { s.Size = lengthSize(10, 10) }))
	column := tree.NewNode(style(func(s *Style) {
		s.FlexDirection = FlexDirectionColumn
		s.JustifyContent = JustifyContentFlexEnd
		s.Size = Size[Dimension]{Width: Length(20), Height: Percent(100)}
	}), inner)
	other := tree.NewNode(style(func(s *Style) { s.Size = lengthSize(10, 30) }))
	row := tree.NewNode(style(func(s *Style) { s.AlignItems = AlignItemsBaseline }), column, other)
	wrap := tree.NewNode(style(func(s *Style) { s.AlignItems = AlignItemsFlexStart }), row)
	rootStyle := func(height float32) Style {
		return style(func(s *Style) {
			s.AlignItems = AlignItemsFlexStart
			s.Size = lengthSize(200, height)
		})
	}
	root := tree.NewNode(rootStyle(100), wrap)
	available := definiteAvailable(300, 300)
	mustCompute(t, tree, root, available, Options{})
	// Measuring row in the new available height probes column 10 tall to
	// find its baseline; the question for row's final layout is unchanged.
	tree.SetStyle(root, rootStyle(150))
	compareFreshLayout(t, tree, root, available, Options{})
	if got := tree.Layout(inner).Location.Y; got != 20 {
		t.Fatalf("inner y = %v, want 20", got)
	}

	t.Run("grid", func(t *testing.T) {
		gt := NewTree()
		gInner := gt.NewNode(style(func(s *Style) { s.Size = lengthSize(10, 10) }))
		gCol := gt.NewNode(style(func(s *Style) {
			s.FlexDirection = FlexDirectionColumn
			s.JustifyContent = JustifyContentFlexEnd
			s.Size = Size[Dimension]{Width: Length(20), Height: Percent(100)}
		}), gInner)
		gOther := gt.NewNode(style(func(s *Style) { s.Size = lengthSize(10, 30) }))
		gRow := gt.NewNode(style(func(s *Style) {
			s.Display = DisplayGrid
			s.GridTemplateColumns = NewGridTemplateTracks(
				GridTemplateSingle(TrackLength(30)),
				GridTemplateSingle(TrackLength(30)),
			)
			s.AlignItems = AlignItemsBaseline
		}), gCol, gOther)
		gWrap := gt.NewNode(style(func(s *Style) { s.AlignItems = AlignItemsFlexStart }), gRow)
		gRoot := gt.NewNode(rootStyle(100), gWrap)
		mustCompute(t, gt, gRoot, available, Options{})
		gt.SetStyle(gRoot, rootStyle(150))
		compareFreshLayout(t, gt, gRoot, available, Options{})
	})
}

// Parent-side clamping (for example Grid's alignAndPositionItem) can make the
// stored unrounded.size smaller than layoutOutput.size; revalidation must
// compare overflow contributions against that stored size.
func TestPersistentRevalidateClampedOverflow(t *testing.T) {
	tree := NewTree()
	measuredH := float32(10)
	leafStyle := DefaultStyle()
	leafStyle.Overflow = Point[Overflow]{X: OverflowClip, Y: OverflowVisible}
	leafStyle.Border = edges(Length(10))
	leafStyle.Padding.Top = Length(20)
	leafStyle.MinSize = Size[Dimension]{Width: Length(100), Height: Auto()}
	leafStyle.MaxSize = Size[Dimension]{Width: Auto(), Height: Length(30)}
	leafStyle.AspectRatio = 1
	leaf := tree.NewLeaf(leafStyle, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
		return Size[float32]{Width: 80, Height: measuredH}
	}))

	rootStyle := DefaultStyle()
	rootStyle.Display = DisplayGrid
	rootStyle.Size = lengthSize(200, 200)
	rootStyle.Overflow.Y = OverflowScroll
	rootStyle.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(150)))
	root := tree.NewNode(rootStyle, leaf)

	available := definiteAvailable(200, 200)
	mustCompute(t, tree, root, available, Options{})

	measuredH = 35
	tree.MarkDirty(leaf)
	compareFreshLayout(t, tree, root, available, Options{})
	// Border.Top (10) + Padding.Top (20) + measuredH (35) = 65, which exceeds
	// the parent-clamped unrounded.size.Height (40) while staying below the
	// unclamped layoutOutput.size.Height (100).
	if got := tree.Layout(root).ContentSize.Height; got != 65 {
		t.Fatalf("root ContentSize.Height = %v, want 65", got)
	}
}

// Inputs share a cache entry only if layout cannot tell them apart (D114).
func TestCacheKeyIsExact(t *testing.T) {
	base := layoutInput{
		runMode:                    runModeComputeSize,
		axis:                       requestedAxisBoth,
		knownDimensions:            sizeNone,
		knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
		parentSize:                 Size[optF64]{Width: some(100), Height: some(50)},
		availableSpace:             availSizeFromPublic(definiteAvailable(100, 50), 1),
	}
	knownWidth := func(definite bool) func(*layoutInput) {
		return func(in *layoutInput) {
			in.knownDimensions.Width = some(80)
			in.knownDimensionsAreDefinite.Width = definite
		}
	}
	for _, tc := range []struct {
		name   string
		both   func(*layoutInput)
		change func(*layoutInput)
		hit    bool
	}{
		{"parent height", nil, func(in *layoutInput) { in.parentSize.Height = none }, false},
		{"negative parent width", nil, func(in *layoutInput) { in.parentSize.Width = some(-100) }, false},
		{"negative known width", nil, func(in *layoutInput) { in.knownDimensions.Width = some(-100) }, false},
		{"available space of an indefinite known width", knownWidth(false), func(in *layoutInput) {
			in.availableSpace.Width = maxContent64()
		}, false},
		{"available space of a definite known width", knownWidth(true), func(in *layoutInput) {
			in.availableSpace.Width = maxContent64()
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stored := base
			if tc.both != nil {
				tc.both(&stored)
			}
			asked := stored
			tc.change(&asked)
			var c cache
			c.store(&stored, outputFromOuterSize(Size[float64]{Width: 1, Height: 2}))
			if _, hit := c.get(&asked); hit != tc.hit {
				t.Fatalf("hit = %v, want %v", hit, tc.hit)
			}
		})
	}
}

// randomSeeds returns the default seeds, or 0..N-1 if AMBI_LAYOUT_SEEDS=N is
// set (for stress runs).
func randomSeeds(t *testing.T, defaults ...uint64) []uint64 {
	v := os.Getenv("AMBI_LAYOUT_SEEDS")
	if v == "" {
		return defaults
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		t.Fatalf("AMBI_LAYOUT_SEEDS=%q is not a positive integer", v)
	}
	seeds := make([]uint64, n)
	for i := range seeds {
		seeds[i] = uint64(i)
	}
	return seeds
}

func TestPersistentRandomChanges(t *testing.T) {
	for _, seed := range randomSeeds(t, 7, 29, 73, 101, 211) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, seed+1))
			tree := NewTree()
			var build func(int) NodeID
			build = func(depth int) NodeID {
				if depth == 0 || rng.IntN(3) == 0 {
					return tree.NewLeaf(randomTreeStyle(rng), randomTestLeaf(rng, true))
				}
				kids := make([]NodeID, rng.IntN(5))
				for i := range kids {
					kids[i] = build(depth - 1)
				}
				return tree.NewNode(randomTreeStyle(rng), kids...)
			}
			root := tree.NewNode(randomTreeStyle(rng), build(3), build(3), build(3))
			available := definiteAvailable(300, 200)
			opts := Options{RoundingScale: 1.25}
			var reachable func(NodeID) []NodeID
			reachable = func(id NodeID) []NodeID {
				ids := []NodeID{id}
				for _, c := range tree.childIDs(id) {
					ids = append(ids, reachable(c)...)
				}
				return ids
			}
			compareFreshLayout(t, tree, root, available, opts)
			for step := 0; step < 600; step++ {
				ids := reachable(root)
				id := ids[rng.IntN(len(ids))]
				op := rng.IntN(12)
				switch op {
				case 0:
					tree.SetStyle(id, randomTreeStyle(rng))
				case 1:
					tree.SetLeaf(id, randomTestLeaf(rng, true))
					tree.MarkDirty(id)
				case 2:
					child := build(1)
					kids := slices.Clone(tree.childIDs(id))
					at := rng.IntN(len(kids) + 1)
					kids = slices.Insert(kids, at, child)
					tree.SetChildren(id, kids...)
				case 3:
					if id != root {
						for _, c := range reachable(id) {
							tree.Remove(c)
						}
					}
				case 4:
					kids := slices.Clone(tree.childIDs(id))
					rng.Shuffle(len(kids), func(i, j int) { kids[i], kids[j] = kids[j], kids[i] })
					tree.SetChildren(id, kids...)
				case 5:
					child := ids[rng.IntN(len(ids))]
					if child != root && !slices.Contains(reachable(child), id) {
						kids := slices.DeleteFunc(slices.Clone(tree.childIDs(id)), func(c NodeID) bool { return c == child })
						kids = slices.Insert(kids, rng.IntN(len(kids)+1), child)
						tree.SetChildren(id, kids...)
					}
				case 6:
					s := tree.nodes[id].style
					if s.Display == DisplayNone {
						s.Display = DisplayFlex
					} else {
						s.Display = DisplayNone
					}
					tree.SetStyle(id, s)
				case 7:
					spaces := []Size[AvailableSpace]{maxContentAvailable(), definiteAvailable(300, 200),
						{Width: MinContent(), Height: Definite(50)}, definiteAvailable(0, 0)}
					available = spaces[rng.IntN(len(spaces))]
					opts.RoundingScale = []float32{0, 1, 1.25, 2}[rng.IntN(4)]
				case 8:
					tree.InvalidateAll()
				case 9:
					tree.SetStyle(id, tree.nodes[id].style)
					tree.SetChildren(id, slices.Clone(tree.childIDs(id))...)
					tree.SetLeaf(id, tree.nodes[id].leaf)
				case 10:
					// Content changes that usually keep the answers.
					tree.MarkDirty(id)
					tree.MarkDirty(ids[rng.IntN(len(ids))])
				case 11:
					// Several unrelated changes in one pass.
					for range 1 + rng.IntN(4) {
						c := ids[rng.IntN(len(ids))]
						if len(tree.childIDs(c)) == 0 {
							tree.SetLeaf(c, randomTestLeaf(rng, true))
						}
						tree.MarkDirty(c)
					}
				}
				if !t.Run(fmt.Sprintf("%d_op%d_node%d", step, op, id), func(t *testing.T) { compareFreshLayout(t, tree, root, available, opts) }) {
					return
				}
			}
		})
	}
}

// changeSnapshot is the Layout and children of the reachable nodes right
// after a Compute.
type changeSnapshot map[NodeID]struct {
	layout Layout
	kids   []NodeID
}

func snapshotChanges(tree *Tree, root NodeID) changeSnapshot {
	snap := changeSnapshot{}
	var walk func(NodeID)
	walk = func(id NodeID) {
		snap[id] = struct {
			layout Layout
			kids   []NodeID
		}{tree.Layout(id), slices.Clone(tree.childIDs(id))}
		for _, c := range tree.childIDs(id) {
			walk(c)
		}
	}
	walk(root)
	return snap
}

// checkChangedSince requires ChangedSince to report every subtree whose
// Layouts or children differ from those in old, taken at generation gen. It
// returns the number of subtrees reported without a difference.
func checkChangedSince(t *testing.T, tree *Tree, root NodeID, old changeSnapshot, gen uint64) (extra int) {
	t.Helper()
	var walk func(NodeID) bool
	walk = func(id NodeID) bool {
		was, ok := old[id]
		differs := !ok || was.layout != tree.Layout(id) || !slices.Equal(was.kids, tree.childIDs(id))
		for _, c := range tree.childIDs(id) {
			if walk(c) {
				differs = true
			}
		}
		switch reported := tree.ChangedSince(id, gen); {
		case differs && !reported:
			t.Errorf("node %d changed since generation %d (now %d), but ChangedSince is false", id, gen, tree.Generation())
		case !differs && reported:
			extra++
		}
		return differs
	}
	walk(root)
	return extra
}

func TestChangedSinceRandomChanges(t *testing.T) {
	for _, seed := range []uint64{3, 17, 59, 131} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, seed+1))
			tree := NewTree()
			var build func(int) NodeID
			build = func(depth int) NodeID {
				if depth == 0 || rng.IntN(3) == 0 {
					return tree.NewLeaf(randomTreeStyle(rng), randomTestLeaf(rng, false))
				}
				kids := make([]NodeID, rng.IntN(5))
				for i := range kids {
					kids[i] = build(depth - 1)
				}
				return tree.NewNode(randomTreeStyle(rng), kids...)
			}
			newRoot := func() NodeID { return tree.NewNode(randomTreeStyle(rng), build(3), build(3), build(3)) }
			root := newRoot()
			var reachable func(NodeID) []NodeID
			reachable = func(id NodeID) []NodeID {
				ids := []NodeID{id}
				for _, c := range tree.childIDs(id) {
					ids = append(ids, reachable(c)...)
				}
				return ids
			}
			available := definiteAvailable(300, 200)
			opts := Options{RoundingScale: 1.25}
			snaps := map[uint64]changeSnapshot{}
			var checked, extra int
			for step := 0; step < 500; step++ {
				ids := reachable(root)
				id := ids[rng.IntN(len(ids))]
				switch op := rng.IntN(14); op {
				case 0:
					tree.SetStyle(id, randomTreeStyle(rng))
				case 1:
					tree.SetLeaf(id, randomTestLeaf(rng, false))
					tree.MarkDirty(id)
				case 2:
					kids := slices.Clone(tree.childIDs(id))
					tree.SetChildren(id, slices.Insert(kids, rng.IntN(len(kids)+1), build(1))...)
				case 3:
					if id != root {
						for _, c := range reachable(id) {
							tree.Remove(c)
						}
					}
				case 4:
					kids := slices.Clone(tree.childIDs(id))
					rng.Shuffle(len(kids), func(i, j int) { kids[i], kids[j] = kids[j], kids[i] })
					tree.SetChildren(id, kids...)
				case 5:
					child := ids[rng.IntN(len(ids))]
					if child != root && !slices.Contains(reachable(child), id) {
						kids := slices.DeleteFunc(slices.Clone(tree.childIDs(id)), func(c NodeID) bool { return c == child })
						tree.SetChildren(id, slices.Insert(kids, rng.IntN(len(kids)+1), child)...)
					}
				case 6, 7:
					s := tree.nodes[id].style
					if s.Display == DisplayNone {
						s.Display = DisplayFlex
					} else {
						s.Display = DisplayNone
					}
					tree.SetStyle(id, s)
				case 8:
					spaces := []Size[AvailableSpace]{maxContentAvailable(), definiteAvailable(300, 200),
						{Width: MinContent(), Height: Definite(50)}, definiteAvailable(0, 0)}
					available = spaces[rng.IntN(len(spaces))]
				case 9:
					opts.RoundingScale = []float32{0, 1, 1.25, 2}[rng.IntN(4)]
				case 10:
					tree.InvalidateAll()
				case 11:
					tree.MarkDirty(id)
				case 12:
					if rng.IntN(4) == 0 {
						// Handles are reused, often for nodes with the old
						// nodes' layouts.
						tree.Reset()
						root = newRoot()
					}
				case 13:
					// A no-op step: nothing may be reported.
				}
				if err := tree.Compute(root, available, opts); err != nil {
					t.Fatalf("step %d: %v", step, err)
				}
				gen := tree.Generation()
				if gen != uint64(step+1) {
					t.Fatalf("step %d: generation %d", step, gen)
				}
				for _, back := range []uint64{1, 2, 3} {
					if old, ok := snaps[gen-back]; ok {
						checked++
						extra += checkChangedSince(t, tree, root, old, gen-back)
					}
				}
				if opts.RoundingScale > 0 {
					for _, id := range reachable(root) {
						if tree.ChangedSince(id, gen) {
							t.Fatalf("step %d: node %d changed since the last Compute", step, id)
						}
					}
				}
				if t.Failed() {
					t.Fatalf("step %d failed", step)
				}
				snaps[gen] = snapshotChanges(tree, root)
				delete(snaps, gen-3)
			}
			t.Logf("%d comparisons, %d subtrees reported without a change", checked, extra)
		})
	}
}

// Rounding, then an unrounded Compute, then rounding again can bring a
// rounded layout back to its earlier value while the unrounded one in
// between differed.
func TestChangedSinceUnroundedCompute(t *testing.T) {
	tree := NewTree()
	style := DefaultStyle()
	style.Size = Size[Dimension]{Width: Length(10.25), Height: Length(4)}
	leaf := tree.NewLeaf(style, nil)
	root := tree.NewNode(DefaultStyle(), leaf)
	widths := []float32{}
	for _, scale := range []float32{1, 0, 1} {
		if err := tree.Compute(root, definiteAvailable(100, 100), Options{RoundingScale: scale}); err != nil {
			t.Fatal(err)
		}
		widths = append(widths, tree.Layout(leaf).Size.Width)
	}
	if !slices.Equal(widths, []float32{10, 10.25, 10}) {
		t.Fatalf("widths %v", widths)
	}
	if !tree.ChangedSince(leaf, 2) || !tree.ChangedSince(root, 2) {
		t.Error("the change since the unrounded Compute is not reported")
	}
	if tree.ChangedSince(leaf, 3) {
		t.Error("a change is reported since the last Compute")
	}
	if !tree.ChangedSince(leaf, 4) || !tree.ChangedSince(NodeID(99), 3) {
		t.Error("future generations and unknown nodes must report a change")
	}
}

func TestPersistentRevalidateSignedZeroBitEq(t *testing.T) {
	posZero := float32(0)
	negZero := float32(math.Copysign(0, -1))
	posBits := math.Float32bits(posZero)
	negBits := math.Float32bits(negZero)

	// 1. OverflowHidden child whose scrollableOverflowRect.Right flips +0.0 <-> -0.0
	// while its parent overflow contribution stays unchanged. Both revalidate's
	// patch check and setUnroundedLayout must preserve exact sign bits.
	t.Run("overflow_rect_patch_preserves_sign_bits", func(t *testing.T) {
		for _, opts := range []Options{{}, {RoundingScale: 2}} {
			tree := NewTree()
			measWidth := posZero
			leafStyle := DefaultStyle()
			leafStyle.Size = lengthSize(40, 20)
			leafStyle.Overflow = Point[Overflow]{X: OverflowHidden, Y: OverflowHidden}
			leafStyle.Padding.Left = Length(negZero)
			leafStyle.Padding.Right = Length(negZero)
			child := tree.NewLeaf(leafStyle, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
				return Size[float32]{Width: measWidth, Height: 10}
			}))
			rootStyle := DefaultStyle()
			rootStyle.Size = lengthSize(100, 50)
			root := tree.NewNode(rootStyle, child)
			avail := definiteAvailable(100, 50)

			compareFreshLayout(t, tree, root, avail, opts)
			if got := math.Float64bits(tree.nodes[child].unrounded.scrollableOverflowRect.Right); got != math.Float64bits(0) {
				t.Fatalf("frame 1 unrounded overflow.Right bits = 0x%016x, want +0.0", got)
			}

			measWidth = negZero
			tree.MarkDirty(child)
			compareFreshLayout(t, tree, root, avail, opts)
			negBits64 := math.Float64bits(math.Copysign(0, -1))
			if got := math.Float64bits(tree.nodes[child].unrounded.scrollableOverflowRect.Right); got != negBits64 {
				t.Fatalf("frame 2 unrounded overflow.Right bits = 0x%016x, want 0x%016x", got, negBits64)
			}
			if opts.RoundingScale == 0 {
				if got := math.Float32bits(tree.Layout(child).ContentSize.Width); got != negBits {
					t.Fatalf("frame 2 Layout.ContentSize.Width bits = 0x%08x, want 0x%08x", got, negBits)
				}
			}

			// Flip back to +0.0.
			measWidth = posZero
			tree.MarkDirty(child)
			compareFreshLayout(t, tree, root, avail, opts)
			if got := math.Float64bits(tree.nodes[child].unrounded.scrollableOverflowRect.Right); got != math.Float64bits(0) {
				t.Fatalf("frame 3 unrounded overflow.Right bits = 0x%016x, want +0.0", got)
			}
		}
	})

	// 2. White-box check that answersUnchanged rejects +0.0 vs -0.0 differences
	// across measureEntries (Horizontal, Vertical, Both) and finalLayoutEntry.size.
	t.Run("answers_unchanged_measure_and_final_size_signed_zero", func(t *testing.T) {
		tree := NewTree()
		childStyle := DefaultStyle()
		childStyle.Padding = edges(Length(negZero))
		childStyle.Border = edges(Length(negZero))
		child := tree.NewLeaf(childStyle, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
			return Size[float32]{Width: negZero, Height: negZero}
		}))
		root := tree.NewNode(DefaultStyle(), child)
		avail := definiteAvailable(100, 100)
		mustCompute(t, tree, root, avail, Options{})

		in := layoutInput{
			runMode:                    runModeComputeSize,
			sizingMode:                 sizingModeContentSize,
			axis:                       requestedAxisBoth,
			knownDimensions:            sizeNone,
			knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
			parentSize:                 sizeNone,
			availableSpace:             maxContentSize64,
		}
		negBits64 := math.Float64bits(math.Copysign(0, -1))
		if got := tree.computeChildLayout(child, in).size; math.Float64bits(got.Width) != negBits64 || math.Float64bits(got.Height) != negBits64 {
			t.Fatalf("expected child size (-0,-0) bits [0x%016x,0x%016x], got [0x%016x,0x%016x]", negBits64, negBits64, math.Float64bits(got.Width), math.Float64bits(got.Height))
		}

		for _, ax := range []requestedAxis{requestedAxisHorizontal, requestedAxisVertical, requestedAxisBoth} {
			axIn := in
			axIn.axis = ax
			old := cache{
				validEntries: 1,
				measureEntries: [cacheSize]measureCacheEntry{
					0: {
						input:   packInput(&axIn),
						content: Size[float64]{Width: 0, Height: 0},
					},
				},
			}
			tree.clearCache(child)
			if tree.answersUnchanged(child, &old) {
				t.Fatalf("axis=%v: answersUnchanged accepted +0.0 vs -0.0 measure entry", ax)
			}
		}

		avail64 := availSizeFromPublic(avail, 1)
		finalIn := layoutInput{
			runMode:                    runModePerformLayout,
			sizingMode:                 sizingModeContentSize,
			axis:                       requestedAxisBoth,
			knownDimensions:            sizeNone,
			knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
			parentSize:                 availSizeIntoOptions(avail64),
			availableSpace:             avail64,
		}
		oldFinal := cache{
			finalLayoutEntry: finalCacheEntry{
				ok:    true,
				input: packInput(&finalIn),
				size:  Size[float64]{Width: 0, Height: 0},
			},
		}
		tree.clearCache(child)
		if tree.answersUnchanged(child, &oldFinal) {
			t.Fatalf("answersUnchanged accepted +0.0 vs -0.0 finalLayoutEntry.size")
		}
	})

	// 3. finalLayoutEntry size and firstBaseline switching between +0.0 and -0.0
	// must invalidate the parent's revalidation and keep caches consistent.
	t.Run("final_entry_baseline_and_size_signed_zero", func(t *testing.T) {
		tree := NewTree()
		baseVal := posZero
		leafStyle := DefaultStyle()
		leafStyle.Size = lengthSize(20, 20)
		leafStyle.Padding.Top = Length(negZero)
		leafStyle.Border.Top = Length(negZero)
		leafStyle.Margin.Top = Length(negZero)
		blChild := tree.NewLeaf(leafStyle, &testBaselineLeaf{
			measure: func(Size[float32], Size[AvailableSpace]) Size[float32] {
				return Size[float32]{Width: 20, Height: 20}
			},
			baselines: func(Size[float32]) LeafBaselines {
				return LeafBaselines{First: baseVal, HasFirst: true}
			},
		})
		rowStyle := DefaultStyle()
		rowStyle.AlignItems = AlignItemsBaseline
		rowStyle.Padding.Top = Length(negZero)
		rowStyle.Border.Top = Length(negZero)
		row := tree.NewNode(rowStyle, blChild)
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(100, 100)
		rootStyle.AlignItems = AlignItemsFlexStart
		root := tree.NewNode(rootStyle, row)
		avail := definiteAvailable(100, 100)

		compareFreshLayout(t, tree, root, avail, Options{})
		rowGen1 := tree.nodes[row].cacheGen
		if got := math.Float64bits(float64(tree.nodes[blChild].cache.finalLayoutEntry.firstBaseline)); got != math.Float64bits(0) {
			t.Fatalf("frame 1 firstBaseline bits = 0x%016x, want +0.0", got)
		}

		baseVal = negZero
		tree.MarkDirty(blChild)
		compareFreshLayout(t, tree, root, avail, Options{})
		if tree.nodes[row].cacheGen == rowGen1 {
			t.Fatalf("expected row cacheGen to change when blChild firstBaseline flipped +0.0 -> -0.0")
		}
		if got := math.Float64bits(float64(tree.nodes[blChild].cache.finalLayoutEntry.firstBaseline)); got != math.Float64bits(math.Copysign(0, -1)) {
			t.Fatalf("frame 2 firstBaseline bits = 0x%016x, want -0.0", got)
		}
	})

	// 4. Compute lastAvailable and roundLayoutInner must treat +0.0 and -0.0 as
	// distinct so changes in available space or unrounded margins update final
	// layouts and ChangedSince.
	t.Run("compute_available_and_rounding_signed_zero", func(t *testing.T) {
		// 4a. Compute lastAvailable Width: Definite(+0.0) -> Definite(-0.0).
		tree := NewTree()
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(10, 10)
		rootStyle.Margin.Left = Percent(100)
		root := tree.NewNode(rootStyle)
		mustCompute(t, tree, root, Size[AvailableSpace]{Width: Definite(posZero), Height: Definite(100)}, Options{})
		if got := math.Float32bits(tree.Layout(root).Margin.Left); got != posBits {
			t.Fatalf("frame 1 root Margin.Left bits = 0x%08x, want 0x%08x", got, posBits)
		}
		mustCompute(t, tree, root, Size[AvailableSpace]{Width: Definite(negZero), Height: Definite(100)}, Options{})
		if got := math.Float32bits(tree.Layout(root).Margin.Left); got != negBits {
			t.Fatalf("frame 2 root Margin.Left bits = 0x%08x, want 0x%08x", got, negBits)
		}

		// 4b. roundLayoutInner final.Margin (+0.0 -> -0.0), roundOrigin (+0.0 -> -0.0),
		// and hidden-node reset under RoundingScale > 0.
		rt := NewTree()
		rs := DefaultStyle()
		rs.Size = lengthSize(10, 10)
		rs.Margin.Left = Percent(100)
		r := rt.NewNode(rs)
		mustCompute(t, rt, r, Size[AvailableSpace]{Width: Definite(posZero), Height: Definite(100)}, Options{RoundingScale: 2})
		gen1 := rt.Generation()
		if got := math.Float32bits(rt.Layout(r).Margin.Left); got != posBits {
			t.Fatalf("frame 1 rounded Margin.Left bits = 0x%08x, want 0x%08x", got, posBits)
		}

		mustCompute(t, rt, r, Size[AvailableSpace]{Width: Definite(negZero), Height: Definite(100)}, Options{RoundingScale: 2})
		if !rt.ChangedSince(r, gen1) {
			t.Fatalf("expected ChangedSince to report rounded Margin.Left sign change (+0.0 -> -0.0)")
		}
		if got := math.Float32bits(rt.Layout(r).Margin.Left); got != negBits {
			t.Fatalf("frame 2 rounded Margin.Left bits = 0x%08x, want 0x%08x", got, negBits)
		}

		mustCompute(t, rt, r, Size[AvailableSpace]{Width: Definite(negZero), Height: Definite(100)}, Options{RoundingScale: 2, RoundingOrigin: Point[float32]{X: negZero}})
		if got := math.Float64bits(rt.nodes[r].roundOrigin.X); got != math.Float64bits(math.Copysign(0, -1)) {
			t.Fatalf("frame 3 roundOrigin.X bits = 0x%016x, want -0.0", got)
		}

		cs := DefaultStyle()
		cs.Size = lengthSize(10, 10)
		cs.Margin.Left = Length(negZero)
		hc := rt.NewNode(cs)
		hr := rt.NewNode(DefaultStyle(), hc)
		mustCompute(t, rt, hr, definiteAvailable(100, 100), Options{RoundingScale: 2})
		if got := math.Float32bits(rt.Layout(hc).Margin.Left); got != negBits {
			t.Fatalf("frame 4a child Margin.Left bits = 0x%08x, want 0x%08x", got, negBits)
		}
		gen3 := rt.Generation()
		cs.Display = DisplayNone
		rt.SetStyle(hc, cs)
		mustCompute(t, rt, hr, definiteAvailable(100, 100), Options{RoundingScale: 2})
		if !rt.ChangedSince(hc, gen3) {
			t.Fatalf("expected ChangedSince when DisplayNone resets -0.0 Margin.Left to +0.0")
		}
		if got := math.Float32bits(rt.Layout(hc).Margin.Left); got != posBits {
			t.Fatalf("frame 4b hidden child Margin.Left bits = 0x%08x, want 0x%08x", got, posBits)
		}
	})
}

// Revalidating a visible child with asymmetric borders must account for the
// child's direction-aware start border and frame origin when deciding whether
// the parent's scrollable overflow contribution changed.
func TestPersistentRevalidateVisibleChildBorderOverflow(t *testing.T) {
	// Border widths chosen so *1.75 produces exact integer physical borders
	// (Left=14, Right=21, Top=7, Bottom=7), keeping the logical crossing
	// thresholds identical at scale=0 and scale=1.75.
	border := Rect[Dimension]{Left: Length(8), Right: Length(12), Top: Length(4), Bottom: Length(4)}
	const (
		childW, childH = float32(40), float32(20)
		rootW, rootH   = float32(100), float32(50)
	)

	for _, parentDir := range []Direction{DirectionLTR, DirectionRTL} {
		for _, childDir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, parentOverflow := range []Point[Overflow]{
				{X: OverflowScroll, Y: OverflowScroll},
				{X: OverflowVisible, Y: OverflowVisible},
			} {
				for _, opts := range []Options{{}, {RoundingScale: 1.75}} {
					ovLabel := "scroll"
					if parentOverflow.X == OverflowVisible {
						ovLabel = "visible"
					}
					name := fmt.Sprintf("parent=%v/child=%v/ov=%s/scale=%v", parentDir, childDir, ovLabel, opts.RoundingScale)
					t.Run(name, func(t *testing.T) {
						startBorderX := float32(8)
						if childDir.isRTL() {
							startBorderX = 12
						}
						// Threshold where grandchild width crosses childW - startBorderX
						// while staying strictly below childW (40).
						thresholdX := childW - startBorderX
						thresholdY := childH - 4

						measW := thresholdX - 2
						measH := thresholdY - 2

						tree := NewTree()
						grandStyle := DefaultStyle()
						grandStyle.FlexShrink = 0
						grand := tree.NewLeaf(grandStyle, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
							return Size[float32]{Width: measW, Height: measH}
						}))

						midStyle := DefaultStyle()
						midStyle.Direction = childDir
						midStyle.FlexShrink = 0
						midStyle.Size = lengthSize(childW, childH)
						midStyle.Border = border
						mid := tree.NewNode(midStyle, grand)

						rootStyle := DefaultStyle()
						rootStyle.Direction = parentDir
						rootStyle.Size = lengthSize(rootW, rootH)
						rootStyle.Overflow = parentOverflow
						root := tree.NewNode(rootStyle, mid)

						avail := definiteAvailable(rootW, rootH)
						compareFreshLayout(t, tree, root, avail, opts)
						gen1 := tree.nodes[root].cacheGen

						// Step 1: change within [0, childW - startBorderX] keeps parent
						// contribution unchanged; answersUnchanged patches mid and keeps
						// root's cache intact.
						measW = thresholdX - 4
						tree.MarkDirty(grand)
						compareFreshLayout(t, tree, root, avail, opts)
						if tree.nodes[root].cacheGen != gen1 {
							t.Fatalf("expected root cacheGen to stay %d when grandchild stays within child border box, got %d",
								gen1, tree.nodes[root].cacheGen)
						}

						// Step 2: cross childW - startBorderX (still < childW); parent
						// must invalidate and recompute to match a fresh tree bit for bit.
						measW = thresholdX + 3
						tree.MarkDirty(grand)
						compareFreshLayout(t, tree, root, avail, opts)
						gen2 := tree.nodes[root].cacheGen
						if gen2 == gen1 {
							t.Fatalf("expected root cacheGen to change when grandchild crossed childW-startBorderX (%v -> %v)",
								thresholdX-4, measW)
						}

						// Step 3: return below childW - startBorderX; parent must recompute again.
						measW = thresholdX - 1
						tree.MarkDirty(grand)
						compareFreshLayout(t, tree, root, avail, opts)
						gen3 := tree.nodes[root].cacheGen
						if gen3 == gen2 {
							t.Fatalf("expected root cacheGen to change when grandchild shrank back below childW-startBorderX")
						}

						// Step 4: cross childH - border.Top on the block axis.
						measH = thresholdY + 3
						tree.MarkDirty(grand)
						compareFreshLayout(t, tree, root, avail, opts)
						if tree.nodes[root].cacheGen == gen3 {
							t.Fatalf("expected root cacheGen to change when grandchild crossed childH-border.Top")
						}
					})
				}
			}
		}
	}

	// Negative overflow crossing -startBorder on an absolutely positioned descendant
	// must also invalidate the parent and match a fresh layout bit for bit.
	t.Run("negative_overflow_crosses_start_border", func(t *testing.T) {
		for _, parentDir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, childDir := range []Direction{DirectionLTR, DirectionRTL} {
				startBorderX := float32(8)
				if childDir.isRTL() {
					startBorderX = 12
				}
				tree := NewTree()
				absStyle := DefaultStyle()
				absStyle.Position = PositionAbsolute
				absStyle.Size = lengthSize(10, 10)
				setInset := func(inline, top float32) {
					if childDir.isRTL() {
						absStyle.Inset = Rect[Dimension]{Left: Auto(), Right: Length(inline), Top: Length(top), Bottom: Auto()}
					} else {
						absStyle.Inset = Rect[Dimension]{Left: Length(inline), Right: Auto(), Top: Length(top), Bottom: Auto()}
					}
				}
				setInset(-(startBorderX - 2), -2)
				absChild := tree.NewLeaf(absStyle, nil)

				midStyle := DefaultStyle()
				midStyle.Direction = childDir
				midStyle.FlexShrink = 0
				midStyle.Size = lengthSize(childW, childH)
				midStyle.Border = border
				mid := tree.NewNode(midStyle, absChild)

				rootStyle := DefaultStyle()
				rootStyle.Direction = parentDir
				rootStyle.Size = lengthSize(rootW, rootH)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				root := tree.NewNode(rootStyle, mid)

				avail := definiteAvailable(rootW, rootH)
				compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 1})
				gen1 := tree.nodes[root].cacheGen

				setInset(-(startBorderX + 3), -2)
				tree.SetStyle(absChild, absStyle)
				compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 1})
				if tree.nodes[root].cacheGen == gen1 {
					t.Fatalf("parent=%v child=%v: expected root recompute when negative overflow crossed -startBorder",
						parentDir, childDir)
				}
			}
		}
	})
}
