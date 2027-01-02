package core

import (
	"math"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

func newPinnedHeadless(t *testing.T, root Element, w, h, scale float32) *headlessCore {
	t.Helper()
	return newTestCore(t, root, withSize(w, h), withScale(scale), withDirection(LayoutDirection(corebridge.LayoutDirectionLeftToRight)))
}

func assertPinnedVerifyOK(t *testing.T, hc *headlessCore, label string) {
	t.Helper()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("%s: VerifyIncremental failed: %v", label, err)
	}
}

func mustFindPinnedNode(t *testing.T, tree *treeStore, id string) *RenderNode {
	t.Helper()
	nid := tree.ids.resolveByPath(id)
	if nid == 0 {
		t.Fatalf("node %q not found in tree", id)
	}
	n := tree.arena.resolve(nid)
	if n == nil || n.flags&flagDead != 0 {
		t.Fatalf("node %q (id=%d) is nil or dead", id, nid)
	}
	return n
}

func findPinnedAXNode(root *corebridge.AccessibilityNode, id string) *corebridge.AccessibilityNode {
	if root == nil {
		return nil
	}
	if root.ID == id {
		return root
	}
	for _, ch := range root.Children {
		if found := findPinnedAXNode(ch, id); found != nil {
			return found
		}
	}
	return nil
}

func assertPinnedSemAXBoundsMatch(t *testing.T, hc *headlessCore, phase string, ids ...string) map[string]Rect {
	t.Helper()
	assertPinnedVerifyOK(t, hc, phase)
	tree := hc.win.pipeline.tree
	semTree, ok := hc.SemanticTree().(*SemanticTree)
	if !ok || semTree == nil {
		t.Fatalf("%s: missing SemanticTree", phase)
	}
	axRoot := hc.AccessibilityTree()
	if axRoot == nil {
		t.Fatalf("%s: missing AccessibilityTree", phase)
	}
	out := make(map[string]Rect, len(ids))
	for _, id := range ids {
		n := mustFindPinnedNode(t, tree, id)
		winBounds, okWin := nodeWindowBounds(tree, n)
		if !okWin {
			t.Fatalf("%s: nodeWindowBounds(%q) returned false", phase, id)
		}
		out[id] = winBounds
		semNode, okSem := semTree.Find(id)
		if !okSem {
			t.Fatalf("%s: SemanticTree.Find(%q) missing", phase, id)
		}
		if got := semNode.Bounds(); got != winBounds {
			t.Fatalf("%s: SemNode(%q).Bounds() = %+v, want nodeWindowBounds %+v", phase, id, got, winBounds)
		}
		axNode := findPinnedAXNode(axRoot, id)
		if axNode == nil {
			t.Fatalf("%s: AccessibilityTree missing %q", phase, id)
		}
		wantAX := corebridge.Rect{X: winBounds.X, Y: winBounds.Y, Width: winBounds.Width, Height: winBounds.Height}
		if axNode.Bounds != wantAX {
			t.Fatalf("%s: AXNode(%q).Bounds = %+v, want %+v", phase, id, axNode.Bounds, wantAX)
		}
	}
	return out
}

// T1: First-frame lazy *Ref binding to ancestor ScrollView.
func TestPinnedRowFirstFrameRefBinding(t *testing.T) {
	t.Parallel()
	scrollRef := NewRef()
	pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()

	root := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisHorizontal,
		Child: PinnedRow(
			PinnedRowSpec{
				ScrollSource: scrollRef,
				StartCount:   1,
				EndCount:     1,
				PinSurface:   ColorSurface,
				PinShadow:    true,
			},
			Div().ID("left").Style(pinStyle),
			Div().ID("m0").Style(midStyle),
			Div().ID("m1").Style(midStyle),
			Div().ID("m2").Style(midStyle),
			Div().ID("right").Style(pinStyle),
		).ID("row").Style(NewStyle().Width(760).Height(40).Build()),
	}).ID("sv").Ref(scrollRef).Style(NewStyle().Width(400).Height(100).Build())

	hc := newPinnedHeadless(t, root, 400, 100, 1)
	assertPinnedVerifyOK(t, hc, "first-frame")

	tree := hc.win.pipeline.tree
	sv := mustFindPinnedNode(t, tree, "sv")
	row := mustFindPinnedNode(t, tree, "row")
	pr := row.pinnedRowCold()
	if pr == nil || pr.sourceID != sv.id || !isPinnedRowActive(row) {
		t.Fatalf("first frame binding failed: pr=%+v want sourceID=%d", pr, sv.id)
	}
	if lb, ok := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "left")); !ok || lb.X != 0 {
		t.Fatalf("first frame left bounds = (%+v, %v), want X=0", lb, ok)
	}
	if rb, ok := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "right")); !ok || rb.X != 320 {
		t.Fatalf("first frame right bounds = (%+v, %v), want X=320", rb, ok)
	}
}

// T2: {LTR, RTL} x {Row, RowReverse} with non-zero border and padding on ScrollView and PinnedRow.
func TestPinnedRowFourDirectionsWithBorderPadding(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		dir          uint8
		reverse      bool
		wantStartRgt bool
	}{
		{name: "LTR_Row", dir: corebridge.LayoutDirectionLeftToRight, reverse: false, wantStartRgt: false},
		{name: "LTR_RowReverse", dir: corebridge.LayoutDirectionLeftToRight, reverse: true, wantStartRgt: true},
		{name: "RTL_Row", dir: corebridge.LayoutDirectionRightToLeft, reverse: false, wantStartRgt: true},
		{name: "RTL_RowReverse", dir: corebridge.LayoutDirectionRightToLeft, reverse: true, wantStartRgt: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scrollRef := NewRef()
			svStyle := NewStyle().Width(400).Height(100).Border(4, ColorBorder).Padding(6).Build()
			rowSB := NewStyle().Width(900).Height(60).Border(3, ColorBorder).Padding(5)
			if tc.reverse {
				rowSB = rowSB.RowReverse()
			} else {
				rowSB = rowSB.Row()
			}
			pinStyle := NewStyle().Width(70).Height(40).Background(ColorSurface).Build()
			midStyle := NewStyle().Width(240).Height(40).Background(ColorBackground).Build()

			root := ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: PinnedRow(
					PinnedRowSpec{
						ScrollSource: scrollRef,
						StartCount:   1,
						EndCount:     1,
						PinSurface:   ColorSurface,
						PinShadow:    true,
					},
					Div().ID("start-col").Style(pinStyle),
					Div().ID("mid-0").Style(midStyle),
					Div().ID("mid-1").Style(midStyle),
					Div().ID("mid-2").Style(midStyle),
					Div().ID("end-col").Style(pinStyle),
				).ID("row").Style(rowSB.Build()),
			}).ID("sv").Ref(scrollRef).Style(svStyle)

			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root:                 root,
				Width:                400,
				Height:               100,
				Scale:                1,
				ManualClock:          true,
				Direction:            tc.dir,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			t.Cleanup(hc.Close)
			assertPinnedVerifyOK(t, hc, tc.name+"-init")

			tree := hc.win.pipeline.tree
			sv := mustFindPinnedNode(t, tree, "sv")
			row := mustFindPinnedNode(t, tree, "row")
			pr := row.pinnedRowCold()
			if !isPinnedRowActive(row) || pr.geom.startIsRight != tc.wantStartRgt {
				t.Fatalf("%s: active=%v startIsRight=%v want %v", tc.name, isPinnedRowActive(row), pr.geom.startIsRight, tc.wantStartRgt)
			}

			// Scroll toward middle of horizontal scroll range.
			sc := sv.scrollCold()
			midX := (sc.min.X + sc.max.X) / 2
			hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 40, DeltaX: midX - sc.offset.X})
			hc.Frame()
			assertPinnedVerifyOK(t, hc, tc.name+"-scrolled")

			padBox := nodePaddingBox(tree, sv, 1)
			startCol := mustFindPinnedNode(t, tree, "start-col")
			endCol := mustFindPinnedNode(t, tree, "end-col")
			sb, _ := nodeWindowBounds(tree, startCol)
			eb, _ := nodeWindowBounds(tree, endCol)
			leftB, rightB := sb, eb
			if tc.wantStartRgt {
				leftB, rightB = eb, sb
			}
			if absFloat32(leftB.X-padBox.X) > 0.01 {
				t.Fatalf("%s: physical left X=%v, want sv padBox.X=%v", tc.name, leftB.X, padBox.X)
			}
			if absFloat32((rightB.X+rightB.Width)-(padBox.X+padBox.Width)) > 0.01 {
				t.Fatalf("%s: physical right maxX=%v, want sv padBox maxX=%v", tc.name, rightB.X+rightB.Width, padBox.X+padBox.Width)
			}
		})
	}
}

// T3: Dynamic StartCount / EndCount updates across frames.
func TestPinnedRowDynamicStartEndCounts(t *testing.T) {
	t.Parallel()
	scrollRef := NewRef()
	counts := NewState([2]int{1, 1})
	colStyle := NewStyle().Width(60).Height(40).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(180).Height(40).Background(ColorBackground).Build()

	root := Func(func(cx *Cx) Element {
		c := counts.Get(cx)
		return ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{
					ScrollSource: scrollRef,
					StartCount:   c[0],
					EndCount:     c[1],
					PinSurface:   ColorSurface,
					PinShadow:    true,
				},
				Div().ID("c0").Style(colStyle),
				Div().ID("c1").Style(colStyle),
				Div().ID("c2").Style(midStyle),
				Div().ID("c3").Style(midStyle),
				Div().ID("c4").Style(midStyle),
				Div().ID("c5").Style(colStyle),
				Div().ID("c6").Style(colStyle),
			).ID("row").Style(NewStyle().Width(780).Height(40).Build()),
		}).ID("sv").Ref(scrollRef).Style(NewStyle().Width(400).Height(100).Build())
	})

	hc := newPinnedHeadless(t, root, 400, 100, 1)
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 180})
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "init-1-1")

	steps := []struct {
		counts     [2]int
		wantActive bool
		wantStart  bool
		wantEnd    bool
	}{
		{[2]int{2, 0}, true, true, false},
		{[2]int{0, 2}, true, false, true},
		{[2]int{0, 0}, false, false, false},
		{[2]int{2, 2}, true, true, true},
		{[2]int{1, 1}, true, true, true},
	}
	for _, step := range steps {
		counts.Set(step.counts)
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "step")
		row := mustFindPinnedNode(t, hc.win.pipeline.tree, "row")
		pr := row.pinnedRowCold()
		if isPinnedRowActive(row) != step.wantActive || pr.geom.hasStart != step.wantStart || pr.geom.hasEnd != step.wantEnd {
			t.Fatalf("counts=%v: active=%v(want %v) hasStart=%v(want %v) hasEnd=%v(want %v)",
				step.counts, isPinnedRowActive(row), step.wantActive, pr.geom.hasStart, step.wantStart, pr.geom.hasEnd, step.wantEnd)
		}
	}
}

// T4: Same-frame ScrollSource rebind, unmount, and fresh mount.
func TestPinnedRowScrollSourceRebindAndUnmount(t *testing.T) {
	t.Parallel()
	refA := NewRef()
	refB := NewRef()
	mode := NewState(0) // 0=bind A, 1=bind B (inner), 2=unmount row, 3=remount fresh row on A

	pinStyle := NewStyle().Width(60).Height(40).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()

	root := Func(func(cx *Cx) Element {
		m := mode.Get(cx)
		var rowEl Element
		axisA := ScrollAxisHorizontal
		axisB := ScrollAxisVertical
		widthB := float32(520)
		if m == 1 {
			axisA = ScrollAxisVertical
			axisB = ScrollAxisHorizontal
			widthB = 360
		}
		if m != 2 {
			src := refA
			if m == 1 {
				src = refB
			}
			rowEl = PinnedRow(
				PinnedRowSpec{ScrollSource: src, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("pl").Style(pinStyle),
				Div().ID("pm0").Style(midStyle),
				Div().ID("pm1").Style(midStyle),
				Div().ID("pr").Style(pinStyle),
			).ID("row").Style(NewStyle().Width(520).Height(40).Build())
		}
		return ScrollView(ScrollViewSpec{
			Axis: axisA,
			Child: ScrollView(ScrollViewSpec{
				Axis:  axisB,
				Child: Column(rowEl),
			}).ID("svB").Ref(refB).Style(NewStyle().Width(widthB).Height(80).Build()),
		}).ID("svA").Ref(refA).Style(NewStyle().Width(360).Height(100).Build())
	})

	hc := newPinnedHeadless(t, root, 400, 120, 1)
	tree := hc.win.pipeline.tree
	assertPinnedVerifyOK(t, hc, "bind-A")
	if got := mustFindPinnedNode(t, tree, "row").pinnedRowCold().sourceID; got != mustFindPinnedNode(t, tree, "svA").id {
		t.Fatalf("mode 0 sourceID=%d, want svA=%d", got, mustFindPinnedNode(t, tree, "svA").id)
	}

	mode.Set(1)
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "rebind-B")
	if got := mustFindPinnedNode(t, tree, "row").pinnedRowCold().sourceID; got != mustFindPinnedNode(t, tree, "svB").id {
		t.Fatalf("mode 1 sourceID=%d, want svB=%d", got, mustFindPinnedNode(t, tree, "svB").id)
	}

	mode.Set(2)
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "unmount")
	if len(tree.pinnedRowIDs) != 0 {
		t.Fatalf("after unmount pinnedRowIDs len=%d, want 0", len(tree.pinnedRowIDs))
	}

	mode.Set(3)
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "remount-A")
	if len(tree.pinnedRowIDs) != 1 || mustFindPinnedNode(t, tree, "row").pinnedRowCold().sourceID != mustFindPinnedNode(t, tree, "svA").id {
		t.Fatalf("after remount pinnedRowIDs=%v sourceID=%d", tree.pinnedRowIDs, mustFindPinnedNode(t, tree, "row").pinnedRowCold().sourceID)
	}
}

// T5: Full 10-class degeneration matrix, strict D4475 zero-tolerance bounds, and D4661 #2 single-sided 80px rule.
func TestPinnedRowDegenerationMatrix(t *testing.T) {
	t.Parallel()

	pinStyle := NewStyle().Width(100).Height(40).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()

	t.Run("NilAndUnboundAndSiblingAndVerticalAndZeroCountsAndFullCounts", func(t *testing.T) {
		t.Parallel()
		unboundRef := NewRef()
		sibRef := NewRef()
		vertRef := NewRef()
		hRef := NewRef()
		makeRow := func(id string, spec PinnedRowSpec, nChildren int) Element {
			kids := make([]Element, nChildren)
			for i := range kids {
				kids[i] = Div().Style(NewStyle().Width(80).Height(30).Build())
			}
			return PinnedRow(spec, kids...).ID(id).Style(NewStyle().Width(float32(max(1, nChildren) * 80)).Height(30).Build())
		}
		root := Column(
			ScrollView(ScrollViewSpec{Axis: ScrollAxisHorizontal, Child: Div().Style(NewStyle().Width(600).Height(20).Build())}).
				Ref(sibRef).Style(NewStyle().Width(300).Height(20).Build()),
			ScrollView(ScrollViewSpec{
				Axis:  ScrollAxisVertical,
				Child: makeRow("r-vert", PinnedRowSpec{ScrollSource: vertRef, StartCount: 1}, 4),
			}).Ref(vertRef).Style(NewStyle().Width(300).Height(40).Build()),
			ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: Column(
					makeRow("r-nil", PinnedRowSpec{ScrollSource: nil, StartCount: 1}, 4),
					makeRow("r-unbound", PinnedRowSpec{ScrollSource: unboundRef, StartCount: 1}, 4),
					makeRow("r-sibling", PinnedRowSpec{ScrollSource: sibRef, StartCount: 1}, 4),
					makeRow("r-zero", PinnedRowSpec{ScrollSource: hRef, StartCount: 0, EndCount: 0}, 4),
					makeRow("r-full", PinnedRowSpec{ScrollSource: hRef, StartCount: 2, EndCount: 2}, 4),
					makeRow("r-zero-size", PinnedRowSpec{ScrollSource: hRef, StartCount: 1}, 3),
				),
			}).Ref(hRef).Style(NewStyle().Width(300).Height(240).Build()),
		)
		hc := newPinnedHeadless(t, root, 400, 320, 1)
		assertPinnedVerifyOK(t, hc, "degen-matrix")
		tree := hc.win.pipeline.tree
		for _, id := range []string{"r-vert", "r-nil", "r-unbound", "r-sibling", "r-zero", "r-full"} {
			if isPinnedRowActive(mustFindPinnedNode(t, tree, id)) {
				t.Fatalf("%s unexpectedly active", id)
			}
		}
		if !isPinnedRowActive(mustFindPinnedNode(t, tree, "r-zero-size")) {
			t.Fatal("control row r-zero-size should be active when non-zero")
		}
	})

	t.Run("CrossOverlayLayerBoundary", func(t *testing.T) {
		t.Parallel()
		mainScrollRef := NewRef()
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Column(
				Div().Style(NewStyle().Width(800).Height(40).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 0, Y: 0},
					Content: func(*Cx) Element {
						return PinnedRow(
							PinnedRowSpec{ScrollSource: mainScrollRef, StartCount: 1, EndCount: 1},
							Div().Style(pinStyle),
							Div().Style(midStyle),
							Div().Style(pinStyle),
						).ID("ov-cross-row").Style(NewStyle().Width(400).Height(40).Build())
					},
				}),
			),
		}).Ref(mainScrollRef).Style(NewStyle().Width(360).Height(100).Build())
		hc := newPinnedHeadless(t, root, 400, 120, 1)
		assertPinnedVerifyOK(t, hc, "cross-overlay")
		if isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "ov-cross-row")) {
			t.Fatal("PinnedRow in overlay binding main-tree ScrollSource must degenerate")
		}
	})

	t.Run("StrictZeroToleranceBounds0005", func(t *testing.T) {
		t.Parallel()
		rowCB := Rect{X: 10, Y: 0, Width: 400, Height: 40}
		srcPad := Rect{X: 0, Y: 0, Width: 350, Height: 100}
		// 0.005 overlap between left (maxX=110.005) and right (minX=110) must fail strict zero-tolerance.
		overlapGeom := pinnedRowGeom{
			hasStart:  true,
			hasEnd:    true,
			startMinX: 10,
			startMaxX: 110.005,
			startW:    100.005,
			endMinX:   110,
			endMaxX:   210,
			endW:      100,
		}
		if pinnedGeomFitsStrictBounds(overlapGeom, rowCB, srcPad) {
			t.Fatal("0.005 static zone overlap must fail pinnedGeomFitsStrictBounds")
		}
		// 0.005 out-of-bounds left of rowCB.X (9.995 < 10) must fail.
		oobLeft := pinnedRowGeom{
			hasStart:  true,
			startMinX: 9.995,
			startMaxX: 109.995,
			startW:    100,
		}
		if pinnedGeomFitsStrictBounds(oobLeft, rowCB, srcPad) {
			t.Fatal("0.005 left OOB must fail pinnedGeomFitsStrictBounds")
		}
		// 0.005 out-of-bounds right of rowCB.X+Width (410.005 > 410) must fail.
		oobRight := pinnedRowGeom{
			hasEnd:  true,
			endMinX: 310.005,
			endMaxX: 410.005,
			endW:    100,
		}
		if pinnedGeomFitsStrictBounds(oobRight, rowCB, srcPad) {
			t.Fatal("0.005 right OOB must fail pinnedGeomFitsStrictBounds")
		}
		// Exact boundary fit passes.
		exact := pinnedRowGeom{
			hasStart:  true,
			hasEnd:    true,
			startMinX: 10,
			startMaxX: 110,
			startW:    100,
			endMinX:   310,
			endMaxX:   410,
			endW:      100,
		}
		if !pinnedGeomFitsStrictBounds(exact, rowCB, srcPad) {
			t.Fatal("exact boundary fit must pass pinnedGeomFitsStrictBounds")
		}
		if pinnedGeomFitsStrictBounds(pinnedRowGeom{}, rowCB, srcPad) {
			t.Fatal("empty geom with !hasLeft && !hasRight must fail pinnedGeomFitsStrictBounds")
		}
		nan32 := float32(math.NaN())
		posInf := float32(math.Inf(1))
		negInf := float32(math.Inf(-1))
		nonFiniteCases := []struct {
			name   string
			geom   pinnedRowGeom
			rowCB  Rect
			srcPad Rect
		}{
			{"RowCBXNaN", exact, Rect{X: nan32, Width: 400, Height: 40}, srcPad},
			{"RowCBWidthNaN", exact, Rect{X: 10, Width: nan32, Height: 40}, srcPad},
			{"RowCBWidthPosInf", exact, Rect{X: 10, Width: posInf, Height: 40}, srcPad},
			{"RowCBXNegInf", exact, Rect{X: negInf, Width: 400, Height: 40}, srcPad},
			{"SrcPadWidthNaN", exact, rowCB, Rect{Width: nan32, Height: 100}},
			{"SrcPadWidthPosInf", exact, rowCB, Rect{Width: posInf, Height: 100}},
			{"SrcPadWidthNegInf", exact, rowCB, Rect{Width: negInf, Height: 100}},
			{"LeftMinNaN", pinnedRowGeom{hasStart: true, startMinX: nan32, startMaxX: 110, startW: 100}, rowCB, srcPad},
			{"LeftMaxNaN", pinnedRowGeom{hasStart: true, startMinX: 10, startMaxX: nan32, startW: 100}, rowCB, srcPad},
			{"LeftWNaN", pinnedRowGeom{hasStart: true, startMinX: 10, startMaxX: 110, startW: nan32}, rowCB, srcPad},
			{"LeftMinNegInf", pinnedRowGeom{hasStart: true, startMinX: negInf, startMaxX: 110, startW: 100}, rowCB, srcPad},
			{"LeftWPosInf", pinnedRowGeom{hasStart: true, startMinX: 10, startMaxX: 110, startW: posInf}, rowCB, srcPad},
			{"RightMinNaN", pinnedRowGeom{hasEnd: true, endMinX: nan32, endMaxX: 410, endW: 100}, rowCB, srcPad},
			{"RightMaxNaN", pinnedRowGeom{hasEnd: true, endMinX: 310, endMaxX: nan32, endW: 100}, rowCB, srcPad},
			{"RightWNaN", pinnedRowGeom{hasEnd: true, endMinX: 310, endMaxX: 410, endW: nan32}, rowCB, srcPad},
			{"RightMaxPosInf", pinnedRowGeom{hasEnd: true, endMinX: 310, endMaxX: posInf, endW: 100}, rowCB, srcPad},
			{"RightWPosInf", pinnedRowGeom{hasEnd: true, endMinX: 310, endMaxX: 410, endW: posInf}, rowCB, srcPad},
		}
		for _, tc := range nonFiniteCases {
			if pinnedGeomFitsStrictBounds(tc.geom, tc.rowCB, tc.srcPad) {
				t.Fatalf("%s: non-finite input must fail pinnedGeomFitsStrictBounds", tc.name)
			}
		}

		// P2-2: accumulatePinnedZoneSpan must propagate NaN/non-finite bounds from
		// 2nd+ concrete children (including inside transparent hosts) instead of
		// letting float min/max comparisons silently swallow NaN.
		makeConcrete := func(x, w float32) *RenderNode {
			return &RenderNode{kind: kindDiv, flags: flagMounted, bounds: Rect{X: x, Width: w, Height: 40}}
		}
		makeHost := func(kids ...*RenderNode) *RenderNode {
			return &RenderNode{kind: kindFunc, flags: flagMounted, children: kids}
		}
		spanNaNCases := []struct {
			name       string
			startCount int
			endCount   int
			children   []*RenderNode
			checkEnd   bool
		}{
			{
				name:       "SecondStartChildXNaN",
				startCount: 2,
				children:   []*RenderNode{makeConcrete(10, 50), makeConcrete(nan32, 40), makeConcrete(100, 200)},
			},
			{
				name:       "SecondStartChildWidthNaN",
				startCount: 2,
				children:   []*RenderNode{makeConcrete(10, 50), makeConcrete(60, nan32), makeConcrete(100, 200)},
			},
			{
				name:       "SecondStartChildWidthNegInf",
				startCount: 2,
				children:   []*RenderNode{makeConcrete(10, 50), makeConcrete(60, negInf), makeConcrete(100, 200)},
			},
			{
				name:       "SecondStartChildOverflowInf",
				startCount: 2,
				children:   []*RenderNode{makeConcrete(10, 50), makeConcrete(math.MaxFloat32, math.MaxFloat32), makeConcrete(100, 200)},
			},
			{
				name:       "SecondStartChildInTransparentHostNaN",
				startCount: 2,
				children: []*RenderNode{
					makeConcrete(10, 50),
					makeHost(makeConcrete(60, 40), makeConcrete(100, nan32)),
					makeConcrete(140, 200),
				},
			},
			{
				name:       "FirstStartChildNaNFollowedByFinite",
				startCount: 2,
				children:   []*RenderNode{makeConcrete(nan32, 40), makeConcrete(60, 50), makeConcrete(110, 200)},
			},
			{
				name:     "SecondEndChildWidthNaN",
				endCount: 2,
				children: []*RenderNode{makeConcrete(10, 200), makeConcrete(210, 50), makeConcrete(260, nan32)},
				checkEnd: true,
			},
		}
		for _, tc := range spanNaNCases {
			row := &RenderNode{kind: kindPinnedRow, flags: flagMounted, children: tc.children}
			geom := computePinnedRowGeom(row, tc.startCount, tc.endCount, dirRow)
			if tc.checkEnd {
				if !geom.hasEnd || !math.IsNaN(float64(geom.endMinX)) || !math.IsNaN(float64(geom.endMaxX)) || !math.IsNaN(float64(geom.endW)) {
					t.Fatalf("%s: expected propagated NaN end span, got %+v", tc.name, geom)
				}
			} else if !geom.hasStart || !math.IsNaN(float64(geom.startMinX)) || !math.IsNaN(float64(geom.startMaxX)) || !math.IsNaN(float64(geom.startW)) {
				t.Fatalf("%s: expected propagated NaN start span, got %+v", tc.name, geom)
			}
			if pinnedGeomFitsStrictBounds(geom, rowCB, srcPad) {
				t.Fatalf("%s: NaN child span must fail closed in pinnedGeomFitsStrictBounds", tc.name)
			}
		}

		// Also test live out-of-bounds child via negative margin degenerates row.
		scrollRef := NewRef()
		oobRoot := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1},
				Div().Style(NewStyle().Width(80).Height(40).MarginLeft(-1).Build()),
				Div().Style(midStyle),
				Div().Style(pinStyle),
			).ID("row-neg-margin").Style(NewStyle().Width(600).Height(40).Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(400).Height(80).Build())
		hc := newPinnedHeadless(t, oobRoot, 400, 80, 1)
		assertPinnedVerifyOK(t, hc, "neg-margin-oob")
		if isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "row-neg-margin")) {
			t.Fatal("row with negative-margin OOB pinned child must degenerate")
		}
	})

	t.Run("NarrowViewport80pxThresholdTwoSidedOnly", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		vpW := NewState(float32(279)) // 100 + 100 + 80 = 280 -> two-sided degenerates at 279, active at 280; single-sided stays active even at 120!
		root := Func(func(cx *Cx) Element {
			w := vpW.Get(cx)
			return ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: Column(
					PinnedRow(
						PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1},
						Div().Style(pinStyle),
						Div().Style(midStyle),
						Div().Style(pinStyle),
					).ID("two-sided").Style(NewStyle().Width(600).Height(30).Build()),
					PinnedRow(
						PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 0},
						Div().Style(pinStyle),
						Div().Style(midStyle),
						Div().Style(midStyle),
					).ID("start-only").Style(NewStyle().Width(600).Height(30).Build()),
					PinnedRow(
						PinnedRowSpec{ScrollSource: scrollRef, StartCount: 0, EndCount: 1},
						Div().Style(midStyle),
						Div().Style(midStyle),
						Div().Style(pinStyle),
					).ID("end-only").Style(NewStyle().Width(600).Height(30).Build()),
				),
			}).Ref(scrollRef).Style(NewStyle().Width(w).Height(120).Build())
		})
		hc := newPinnedHeadless(t, root, 400, 140, 1)
		tree := hc.win.pipeline.tree
		assertPinnedVerifyOK(t, hc, "vp-279")
		if isPinnedRowActive(mustFindPinnedNode(t, tree, "two-sided")) {
			t.Fatal("two-sided must degenerate when leftW+rightW+80 > vpW (280 > 279)")
		}
		if !isPinnedRowActive(mustFindPinnedNode(t, tree, "start-only")) || !isPinnedRowActive(mustFindPinnedNode(t, tree, "end-only")) {
			t.Fatal("single-sided rows must remain active at vpW=279")
		}

		vpW.Set(280)
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "vp-280")
		if !isPinnedRowActive(mustFindPinnedNode(t, tree, "two-sided")) {
			t.Fatal("two-sided must activate at exact threshold vpW=280")
		}

		// Single-sided with only 20px remaining (100 < 120, well below +80px): MUST stay active per D4661 #2!
		vpW.Set(120)
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "vp-120")
		if isPinnedRowActive(mustFindPinnedNode(t, tree, "two-sided")) {
			t.Fatal("two-sided must degenerate at vpW=120")
		}
		if !isPinnedRowActive(mustFindPinnedNode(t, tree, "start-only")) || !isPinnedRowActive(mustFindPinnedNode(t, tree, "end-only")) {
			t.Fatal("D4661 #2: single-sided rows must NOT trigger 80px threshold at vpW=120")
		}
	})

	t.Run("Rule3SelfBoundScrollSource", func(t *testing.T) {
		t.Parallel()
		selfRef := NewRef()
		selfScrollRef := NewRef()
		outerRef := NewRef()
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Column(
				PinnedRow(
					PinnedRowSpec{ScrollSource: selfRef, StartCount: 1, EndCount: 1},
					Div().Style(pinStyle),
					Div().Style(midStyle),
					Div().Style(pinStyle),
				).ID("r-self-plain").Ref(selfRef).Style(NewStyle().Width(600).Height(40).Build()),
				PinnedRow(
					PinnedRowSpec{ScrollSource: selfScrollRef, StartCount: 1, EndCount: 1},
					Div().Style(pinStyle),
					Div().Style(midStyle),
					Div().Style(pinStyle),
				).ID("r-self-scroll").Ref(selfScrollRef).Style(NewStyle().Width(300).Height(40).OverflowXScroll().Build()),
			),
		}).Ref(outerRef).Style(NewStyle().Width(360).Height(100).Build())
		hc := newPinnedHeadless(t, root, 400, 120, 1)
		assertPinnedVerifyOK(t, hc, "rule3-self-bound")
		tree := hc.win.pipeline.tree
		for _, id := range []string{"r-self-plain", "r-self-scroll"} {
			if isPinnedRowActive(mustFindPinnedNode(t, tree, id)) {
				t.Fatalf("rule #3: %s binding itself as ScrollSource must degenerate", id)
			}
		}
	})

	t.Run("Rule4ScrollableDegradedSelfScrollSemanticsAndAX", func(t *testing.T) {
		t.Parallel()
		t.Run("TopLevelOverflowYScroll", func(t *testing.T) {
			t.Parallel()
			outerRef := NewRef()
			root := ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: outerRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
					Div().ID("sy-c0").Style(NewStyle().Width(80).Height(60).Shrink(0).Build()),
					Div().ID("sy-c1").Style(NewStyle().Width(80).Height(60).Shrink(0).Build()),
					Div().ID("sy-c2").Style(NewStyle().Width(80).Height(60).Shrink(0).Build()),
				).ID("sy-row").Style(NewStyle().Width(600).Height(60).Column().OverflowYScroll().Build()),
			}).Ref(outerRef).Style(NewStyle().Width(360).Height(80).Build())
			hc := newPinnedHeadless(t, root, 400, 100, 1)
			tree := hc.win.pipeline.tree
			row := mustFindPinnedNode(t, tree, "sy-row")
			if isPinnedRowActive(row) {
				t.Fatal("rule #4: OverflowYScroll PinnedRow must degenerate")
			}
			ids := []string{"sy-row", "sy-c0", "sy-c1", "sy-c2"}
			before := assertPinnedSemAXBoundsMatch(t, hc, "sy-before", ids...)

			hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 30, DeltaY: 45})
			hc.Frame()
			after := assertPinnedSemAXBoundsMatch(t, hc, "sy-after", ids...)
			if after["sy-row"] != before["sy-row"] {
				t.Fatalf("sy-row own bounds changed on self-scroll: %+v -> %+v", before["sy-row"], after["sy-row"])
			}
			if after["sy-c0"].Y != before["sy-c0"].Y-45 || after["sy-c1"].Y != before["sy-c1"].Y-45 {
				t.Fatalf("sy children did not shift by -45: c0=%+v->%+v c1=%+v->%+v",
					before["sy-c0"], after["sy-c0"], before["sy-c1"], after["sy-c1"])
			}
		})

		t.Run("TopLevelOverflowXScroll", func(t *testing.T) {
			t.Parallel()
			outerRef := NewRef()
			root := ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: Column(
					Div().Style(NewStyle().Width(600).Height(10).Build()),
					PinnedRow(
						PinnedRowSpec{ScrollSource: outerRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
						Div().ID("sx-c0").Style(NewStyle().Width(180).Height(40).Shrink(0).Build()),
						Div().ID("sx-c1").Style(NewStyle().Width(180).Height(40).Shrink(0).Build()),
						Div().ID("sx-c2").Style(NewStyle().Width(180).Height(40).Shrink(0).Build()),
					).ID("sx-row").Style(NewStyle().Width(240).Height(50).OverflowXScroll().Build()),
				),
			}).Ref(outerRef).Style(NewStyle().Width(360).Height(80).Build())
			hc := newPinnedHeadless(t, root, 400, 100, 1)
			tree := hc.win.pipeline.tree
			row := mustFindPinnedNode(t, tree, "sx-row")
			if isPinnedRowActive(row) {
				t.Fatal("rule #4: OverflowXScroll PinnedRow must degenerate")
			}
			ids := []string{"sx-row", "sx-c0", "sx-c1", "sx-c2"}
			before := assertPinnedSemAXBoundsMatch(t, hc, "sx-before", ids...)

			hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 30, DeltaX: 60})
			hc.Frame()
			after := assertPinnedSemAXBoundsMatch(t, hc, "sx-after", ids...)
			if after["sx-row"] != before["sx-row"] {
				t.Fatalf("sx-row own bounds changed on self-scroll: %+v -> %+v", before["sx-row"], after["sx-row"])
			}
			if after["sx-c0"].X != before["sx-c0"].X-60 || after["sx-c1"].X != before["sx-c1"].X-60 {
				t.Fatalf("sx children did not shift by -60: c0=%+v->%+v c1=%+v->%+v",
					before["sx-c0"], after["sx-c0"], before["sx-c1"], after["sx-c1"])
			}
		})

		t.Run("NestedScrollableDegradedInsideActivePinnedRow", func(t *testing.T) {
			t.Parallel()
			outerRef := NewRef()
			outerCtrl := NewScrollController()
			root := ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: outerCtrl,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: outerRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
					PinnedRow(
						PinnedRowSpec{ScrollSource: outerRef, StartCount: 1, EndCount: 0},
						Div().ID("ns-c0").Style(NewStyle().Width(100).Height(30).Shrink(0).Build()),
						Div().ID("ns-c1").Style(NewStyle().Width(100).Height(30).Shrink(0).Build()),
						Div().ID("ns-c2").Style(NewStyle().Width(100).Height(30).Shrink(0).Build()),
					).ID("ns-inner").Style(NewStyle().Width(120).Height(40).OverflowXScroll().Build()),
					Div().ID("ns-mid").Style(NewStyle().Width(400).Height(40).Build()),
					Div().ID("ns-end").Style(NewStyle().Width(80).Height(40).Build()),
				).ID("ns-outer").Style(NewStyle().Width(600).Height(40).Build()),
			}).Ref(outerRef).Style(NewStyle().Width(360).Height(80).Build())
			hc := newPinnedHeadless(t, root, 400, 100, 1)
			tree := hc.win.pipeline.tree
			if !isPinnedRowActive(mustFindPinnedNode(t, tree, "ns-outer")) {
				t.Fatal("outer PinnedRow must be active")
			}
			if isPinnedRowActive(mustFindPinnedNode(t, tree, "ns-inner")) {
				t.Fatal("nested scrollable PinnedRow must degenerate")
			}
			ids := []string{"ns-outer", "ns-inner", "ns-c0", "ns-c1", "ns-mid", "ns-end"}
			hc.Run(func(any) { outerCtrl.ScrollToX(tree.baseCx(), 120, ScrollOptions{}) })
			hc.Frame()
			beforeInner := assertPinnedSemAXBoundsMatch(t, hc, "nested-outer-scrolled", ids...)
			if beforeInner["ns-inner"].X != 0 || beforeInner["ns-c0"].X != 0 {
				t.Fatalf("expected pinned ns-inner and ns-c0 stuck at X=0, got inner=%+v c0=%+v", beforeInner["ns-inner"], beforeInner["ns-c0"])
			}

			hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 20, DeltaX: 50})
			hc.Frame()
			afterInner := assertPinnedSemAXBoundsMatch(t, hc, "nested-inner-scrolled", ids...)
			if afterInner["ns-inner"].X != 0 {
				t.Fatalf("ns-inner own X changed on self-scroll: %+v", afterInner["ns-inner"])
			}
			if afterInner["ns-c0"].X != -50 || afterInner["ns-c1"].X != 50 {
				t.Fatalf("nested scrollable children double-shifted or missed shift: c0=%+v c1=%+v", afterInner["ns-c0"], afterInner["ns-c1"])
			}
		})
	})

	t.Run("Rule5ColumnDirectionAndFlexWrap", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Column(
				Div().Style(NewStyle().Width(600).Height(10).Build()),
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1},
					Div().Style(pinStyle),
					Div().Style(midStyle),
					Div().Style(pinStyle),
				).ID("r-col").Style(NewStyle().Width(400).Height(120).Column().Build()),
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1},
					Div().Style(pinStyle),
					Div().Style(midStyle),
					Div().Style(pinStyle),
				).ID("r-col-rev").Style(NewStyle().Width(400).Height(120).ColumnReverse().Build()),
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1},
					Div().Style(pinStyle),
					Div().Style(midStyle),
					Div().Style(pinStyle),
				).ID("r-wrap").Style(NewStyle().Width(400).Height(40).FlexWrap().Build()),
			),
		}).Ref(scrollRef).Style(NewStyle().Width(360).Height(320).Build())
		hc := newPinnedHeadless(t, root, 400, 340, 1)
		assertPinnedVerifyOK(t, hc, "rule5-col-wrap")
		tree := hc.win.pipeline.tree
		for _, id := range []string{"r-col", "r-col-rev", "r-wrap"} {
			if isPinnedRowActive(mustFindPinnedNode(t, tree, id)) {
				t.Fatalf("rule #5: %s must degenerate", id)
			}
		}
	})

	t.Run("Rule7IntermediateHorizontalScroller", func(t *testing.T) {
		t.Parallel()
		outerRef := NewRef()
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Column(
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: outerRef, StartCount: 1, EndCount: 1},
						Div().Style(pinStyle),
						Div().Style(midStyle),
						Div().Style(pinStyle),
					).ID("r-mid-h").Style(NewStyle().Width(700).Height(40).Build()),
				}).Style(NewStyle().Width(500).Height(60).Build()),
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisVertical,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: outerRef, StartCount: 1, EndCount: 1},
						Div().Style(pinStyle),
						Div().Style(midStyle),
						Div().Style(pinStyle),
					).ID("r-mid-v").Style(NewStyle().Width(700).Height(40).Build()),
				}).Style(NewStyle().Width(700).Height(60).Build()),
			),
		}).Ref(outerRef).Style(NewStyle().Width(360).Height(140).Build())
		hc := newPinnedHeadless(t, root, 400, 160, 1)
		assertPinnedVerifyOK(t, hc, "rule7-intermediate-scroller")
		tree := hc.win.pipeline.tree
		if isPinnedRowActive(mustFindPinnedNode(t, tree, "r-mid-h")) {
			t.Fatal("rule #7: intermediate horizontal scroller between row and ScrollSource must degenerate")
		}
		if !isPinnedRowActive(mustFindPinnedNode(t, tree, "r-mid-v")) {
			t.Fatal("control: intermediate vertical-only scroller must allow outer horizontal binding")
		}
	})

	t.Run("RealFullCountsEqualLenWideViewport", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		col80 := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Column(
				Div().Style(NewStyle().Width(900).Height(10).Build()),
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 2, EndCount: 2},
					Div().Style(col80),
					Div().Style(col80),
					Div().Style(col80),
					Div().Style(col80),
				).ID("full-two").Style(NewStyle().Width(900).Height(40).JustifyContent(SpaceBetween).Build()),
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 4, EndCount: 0},
					Div().Style(col80),
					Div().Style(col80),
					Div().Style(col80),
					Div().Style(col80),
				).ID("full-start").Style(NewStyle().Width(900).Height(40).Build()),
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 0, EndCount: 4},
					Div().Style(col80),
					Div().Style(col80),
					Div().Style(col80),
					Div().Style(col80),
				).ID("full-end").Style(NewStyle().Width(900).Height(40).Build()),
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 2, EndCount: 2},
					Div().Style(col80),
					Div().Style(col80),
					Div().Style(NewStyle().Width(580).Height(40).Background(ColorBackground).Build()),
					Div().Style(col80),
					Div().Style(col80),
				).ID("full-ctrl").Style(NewStyle().Width(900).Height(40).Build()),
			),
		}).Ref(scrollRef).Style(NewStyle().Width(500).Height(200).Build())
		hc := newPinnedHeadless(t, root, 520, 220, 1)
		assertPinnedVerifyOK(t, hc, "real-full-counts")
		tree := hc.win.pipeline.tree
		for _, id := range []string{"full-two", "full-start", "full-end"} {
			row := mustFindPinnedNode(t, tree, id)
			if isPinnedRowActive(row) {
				t.Fatalf("%s unexpectedly active with wide viewport 500 > 400", id)
			}
			pr := row.pinnedRowCold()
			if !computePinnedRowGeom(row, pr.startCount, pr.endCount, dirRow).overflowedCounts {
				t.Fatalf("%s expected overflowedCounts=true", id)
			}
		}
		if !isPinnedRowActive(mustFindPinnedNode(t, tree, "full-ctrl")) {
			t.Fatal("control row with 5 children and counts (2,2) must be active in 500px viewport")
		}
	})
}

// T6: ErrorBoundary fallback inside pinned column, nested same-source suppression, non-root empty fallback, and window-root fallback.
func TestPinnedRowErrorBoundaryFallbackAndNestedSameSource(t *testing.T) {
	t.Parallel()

	t.Run("PaintPanicInsidePinnedChildRestartsCleanly", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		shouldPanic := true
		pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()

		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				ErrorBoundary(
					func(*Cx) Element {
						return Canvas(func(p *Painter) {
							if shouldPanic {
								panic("pinned-paint-boom")
							}
							p.FillRect(0, 0, 80, 40, RGB(0xff0000))
						}).Style(pinStyle)
					},
					func(error, func()) Element {
						return Div().ID("pin-fallback").Style(pinStyle)
					},
				),
				Div().ID("m0").Style(midStyle),
				Div().ID("m1").Style(midStyle),
				Div().ID("pr").Style(pinStyle),
			).ID("row").Style(NewStyle().Width(560).Height(40).Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())

		hc := newTestCore(t, root, withSize(360, 80), withDirection(LayoutDirection(corebridge.LayoutDirectionLeftToRight)), withVerifyIncremental(true))
		assertPinnedVerifyOK(t, hc, "paint-panic-fallback")
		if mustFindPinnedNode(t, hc.win.pipeline.tree, "pin-fallback") == nil {
			t.Fatal("expected fallback node after pinned child paint panic")
		}
		if !isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "row")) {
			t.Fatal("row should remain active after fallback restart")
		}
	})

	t.Run("NestedSameSourceSuppressedInBatchAndFallback", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		pinStyle := NewStyle().Width(60).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(240).Height(40).Background(ColorBackground).Build()

		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 0},
				Div().Style(pinStyle),
				ErrorBoundary(
					func(*Cx) Element {
						return Canvas(func(*Painter) { panic("trigger-inner-fallback") }).Style(midStyle)
					},
					func(error, func()) Element {
						return PinnedRow(
							PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 0},
							Div().Style(NewStyle().Width(40).Height(30).Build()),
							Div().Style(NewStyle().Width(180).Height(30).Build()),
						).ID("inner-fallback-row").Style(midStyle)
					},
				),
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 0},
					Div().Style(NewStyle().Width(40).Height(30).Build()),
					Div().Style(NewStyle().Width(180).Height(30).Build()),
				).ID("inner-batch-row").Style(midStyle),
			).ID("outer-row").Style(NewStyle().Width(540).Height(40).Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())

		hc := newTestCore(t, root, withSize(360, 80), withDirection(LayoutDirection(corebridge.LayoutDirectionLeftToRight)), withVerifyIncremental(true))
		assertPinnedVerifyOK(t, hc, "nested-same-source")
		tree := hc.win.pipeline.tree
		if !isPinnedRowActive(mustFindPinnedNode(t, tree, "outer-row")) {
			t.Fatal("outer-row should be active")
		}
		if isPinnedRowActive(mustFindPinnedNode(t, tree, "inner-batch-row")) {
			t.Fatal("inner-batch-row sharing same ScrollSource must be suppressed")
		}
		if isPinnedRowActive(mustFindPinnedNode(t, tree, "inner-fallback-row")) {
			t.Fatal("inner-fallback-row outside outer batch sharing same ScrollSource must be suppressed")
		}
	})

	t.Run("NonRootEmptyFallbackAndWindowRootFallback", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		pinStyle := NewStyle().Width(60).Height(30).Build()
		midStyle := NewStyle().Width(200).Height(30).Build()

		// Non-root boundary with zero-size container triggers forceEmpty=true on fallback subtree.
		nonRoot := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Div().Style(NewStyle().Width(0).Height(0).Build()).Child(
				ErrorBoundary(
					func(*Cx) Element {
						return Div().Style(NewStyle().Width(0).Height(0).Build()).Child(
							Canvas(func(*Painter) { panic("empty-nonroot") }).Style(NewStyle().Width(20).Height(20).Shrink(0).Build()),
						)
					},
					func(error, func()) Element {
						return PinnedRow(
							PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1},
							Div().Style(pinStyle),
							Div().Style(midStyle),
						).ID("zero-fb-row").Style(NewStyle().Width(260).Height(30).Build())
					},
				),
			),
		}).Ref(scrollRef).Style(NewStyle().Width(300).Height(60).Build())
		hcNonRoot := newPinnedHeadless(t, nonRoot, 300, 60, 1)
		if err := hcNonRoot.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("non-root-empty-fb initial fault frame verify failed: %v", err)
		}
		hcNonRoot.Settle()
		assertPinnedVerifyOK(t, hcNonRoot, "non-root-empty-fb")
		if isPinnedRowActive(mustFindPinnedNode(t, hcNonRoot.win.pipeline.tree, "zero-fb-row")) {
			t.Fatal("zero-sized fallback PinnedRow must degenerate via forceEmpty=true")
		}

		// Window-root ErrorBoundary fallback with PinnedRow inside normal and zero viewport.
		fbScrollRef := NewRef()
		winRoot := ErrorBoundary(
			func(*Cx) Element {
				return Canvas(func(*Painter) { panic("win-root-boom") }).Style(NewStyle().Width(300).Height(80).Build())
			},
			func(error, func()) Element {
				return ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: fbScrollRef, StartCount: 1},
						Div().Style(pinStyle),
						Div().Style(midStyle),
						Div().Style(midStyle),
					).ID("win-fb-row").Style(NewStyle().Width(460).Height(30).Build()),
				}).Ref(fbScrollRef).Style(NewStyle().WidthPercent(100).HeightPercent(100).Build())
			},
		)
		hcWin := newPinnedHeadless(t, winRoot, 300, 80, 1)
		hcWin.Settle()
		assertPinnedVerifyOK(t, hcWin, "win-root-fb-normal")
		if !isPinnedRowActive(mustFindPinnedNode(t, hcWin.win.pipeline.tree, "win-fb-row")) {
			t.Fatal("window-root fallback PinnedRow should bind and activate in normal viewport")
		}
		hcWin.Resize(500, 80, 1)
		hcWin.Settle()
		assertPinnedVerifyOK(t, hcWin, "win-root-fb-wide-vp")
		if isPinnedRowActive(mustFindPinnedNode(t, hcWin.win.pipeline.tree, "win-fb-row")) {
			t.Fatal("window-root fallback PinnedRow must degenerate when horizontal overflow disappears")
		}

		// Window-root fallback returning Hidden(true) exercises windowRootEmpty (fbLID == invalidLayoutID).
		hiddenRef := NewRef()
		winRootHidden := ErrorBoundary(
			func(*Cx) Element {
				return Canvas(func(*Painter) { panic("win-root-hidden-fb") }).Style(NewStyle().Width(300).Height(80).Build())
			},
			func(error, func()) Element {
				return ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: hiddenRef, StartCount: 1},
						Div().Style(pinStyle),
						Div().Style(midStyle),
					).ID("win-fb-hidden-row").Style(NewStyle().Width(460).Height(30).Build()),
				}).Ref(hiddenRef).Style(NewStyle().Hidden(true).Width(300).Height(60).Build())
			},
		)
		hcWinHidden := newPinnedHeadless(t, winRootHidden, 300, 80, 1)
		hcWinHidden.Settle()
		assertPinnedVerifyOK(t, hcWinHidden, "win-root-fb-hidden")
		if isPinnedRowActive(findNodeByID(hcWinHidden.win.pipeline.tree.rootNode(), "win-fb-hidden-row")) {
			t.Fatal("hidden window-root fallback PinnedRow must stay inactive")
		}
	})
}

// T7: Canvas check inside pinned track under OverflowHidden + empty center channel / disjoint parent clip.
func TestPinnedRowCanvasCheckAndEmptyCenterViewport(t *testing.T) {
	t.Parallel()
	scrollRef := NewRef()
	startTick := NewState(0)
	centerTick := NewState(0)
	endTick := NewState(0)
	startComp := NewComputed(func(rc ReadContext) int { return startTick.Get(rc) / 2 })
	centerComp := NewComputed(func(rc ReadContext) int { return centerTick.Get(rc) / 2 })
	endComp := NewComputed(func(rc ReadContext) int { return endTick.Get(rc) / 2 })
	pinnedCanvasDraws := 0
	centerCanvasDraws := 0
	endCanvasDraws := 0

	pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()

	root := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisHorizontal,
		Child: PinnedRow(
			PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
			Div().Style(NewStyle().Width(80).Height(40).OverflowHidden().Build()).Child(
				Canvas(func(p *Painter) {
					_ = startComp.Get(p)
					pinnedCanvasDraws++
					p.FillRect(0, 0, 60, 20, RGB(0x3388ee))
				}).Style(NewStyle().Width(80).Height(40).Build()),
			),
			Canvas(func(p *Painter) {
				_ = centerComp.Get(p)
				centerCanvasDraws++
				p.FillRect(0, 0, 100, 20, RGB(0x888888))
			}).Style(midStyle),
			Div().Style(midStyle),
			Div().Style(midStyle),
			Canvas(func(p *Painter) {
				_ = endComp.Get(p)
				endCanvasDraws++
				p.FillRect(0, 0, 60, 20, RGB(0x22aa66))
			}).Style(pinStyle),
		).ID("row").Style(NewStyle().Width(760).Height(40).Build()),
	}).Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())

	hc := newTestCore(t, root, withSize(360, 80), withDirection(LayoutDirection(corebridge.LayoutDirectionLeftToRight)), withVerifyIncremental(true))
	assertPinnedVerifyOK(t, hc, "canvas-init")
	if pinnedCanvasDraws == 0 || centerCanvasDraws == 0 {
		t.Fatalf("expected initial canvas draws, got pinned=%d center=%d", pinnedCanvasDraws, centerCanvasDraws)
	}

	// Scroll far right so layout box of start pinned canvas is well outside viewport [-350..-270],
	// yet because it is pinned to X=0, pinnedTrackViewport must keep drawing it!
	beforePinned := pinnedCanvasDraws
	hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 350})
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "canvas-scrolled")
	if pinnedCanvasDraws <= beforePinned {
		t.Fatalf("pinned Canvas under OverflowHidden was skipped when scrolled: before=%d after=%d", beforePinned, pinnedCanvasDraws)
	}

	// Trigger reactive Canvas check pre-scan (walkCanvasCheckSubtree -> walkPinnedRowCanvasCheck)
	// without scrolling or relayouting, across start, center, and end zones!
	beforePinned = pinnedCanvasDraws
	// Clean Computed check (1/2 == 0): pre-scan runs walkPinnedRowCanvasCheck and avoids repaint.
	hc.Run(func(any) { startTick.Set(1) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "canvas-check-start-clean")
	if pinnedCanvasDraws != beforePinned {
		t.Fatalf("clean check-only unexpectedly redrew start canvas: before=%d after=%d", beforePinned, pinnedCanvasDraws)
	}
	// Dirty Computed check (2/2 == 1): walkPinnedRowCanvasCheck detects dirty pinned start canvas and repaints.
	hc.Run(func(any) { startTick.Set(2) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "canvas-check-start")
	if pinnedCanvasDraws <= beforePinned {
		t.Fatalf("walkPinnedRowCanvasCheck missed start pinned canvas update: before=%d after=%d", beforePinned, pinnedCanvasDraws)
	}
	beforeEnd := endCanvasDraws
	hc.Run(func(any) { endTick.Set(2) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "canvas-check-end")
	if endCanvasDraws <= beforeEnd {
		t.Fatalf("walkPinnedRowCanvasCheck missed end pinned canvas update: before=%d after=%d", beforeEnd, endCanvasDraws)
	}
	// center canvas is scrolled offscreen at offset=350 (layout X=[80,280], window X=[-270,-70]),
	// so mutating centerTick -> dirty centerComp must walk centerVP and NOT force a redraw of the offscreen canvas.
	beforeCenter := centerCanvasDraws
	hc.Run(func(any) { centerTick.Set(2) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "canvas-check-center-offscreen")
	if centerCanvasDraws != beforeCenter {
		t.Fatalf("offscreen center canvas unexpectedly redrew: before=%d after=%d", beforeCenter, centerCanvasDraws)
	}

	// Unit verify pinnedCenterViewport empty channel and disjoint parent clip return visible=false.
	emptyM := pinnedRowMetrics{active: true, centerClipLeft: 100, centerClipRight: 100}
	if _, ok := pinnedCenterViewport(emptyM, Rect{X: 0, Y: 0, Width: 300, Height: 40}); ok {
		t.Fatal("empty center channel must return visible=false")
	}
	disjointM := pinnedRowMetrics{active: true, centerClipLeft: 100, centerClipRight: 200}
	if _, ok := pinnedCenterViewport(disjointM, Rect{X: 250, Y: 0, Width: 100, Height: 40}); ok {
		t.Fatal("disjoint parent viewport must return visible=false")
	}
	// Verify pinnedTrackViewport inverse shift maps parent clip back to layout space.
	shiftedM := pinnedRowMetrics{active: true, scale: 1, baseXFX: -200, nextXFL: 0}
	tv := pinnedTrackViewport(shiftedM, pinnedZoneStart, Rect{X: 200, Y: 0, Width: 80, Height: 40})
	if tv.X != -1 || tv.Width != 82 {
		t.Fatalf("pinnedTrackViewport = %+v, want X=-1 Width=82", tv)
	}
}

// T8: PinSurface backdrop resolution (guaranteed A==1), outer Opacity no double attenuation,
// single opaque cover skip, theme switch (static & dynamic style_resolve), and Private() redaction masks.
func TestPinnedRowPinSurfaceBackdropAndShadow(t *testing.T) {
	t.Parallel()

	t.Run("BackdropResolutionMatrixAndThemeFallbackToWhite", func(t *testing.T) {
		t.Parallel()
		semiTheme := LightTheme()
		semiTheme.Background = RGBA(0x1a334d, 0.4)
		semiTheme.Surface = RGBA(0x334d66, 0.5)

		makeRowTree := func(pinSurface Color, ancBg Color, ancOpacity float32, th *Theme) (*RenderNode, *Theme) {
			tree := newTreeStore(NewApp())
			tree.app.SetTheme(th)
			pipe := newFramePipeline(tree, nil)
			scrollRef := NewRef()
			root := Div().Style(NewStyle().Width(400).Height(100).Background(ancBg).Opacity(ancOpacity).Build()).Child(
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{
							ScrollSource: scrollRef,
							StartCount:   1,
							EndCount:     1,
							PinSurface:   pinSurface,
							PinShadow:    true,
						},
						Div().Style(NewStyle().Width(80).Height(40).Build()),
						Div().Style(NewStyle().Width(300).Height(40).Build()),
						Div().Style(NewStyle().Width(300).Height(40).Build()),
						Div().Style(NewStyle().Width(80).Height(40).Build()),
					).ID("row").Style(NewStyle().Width(760).Height(40).Build()),
				}).Ref(scrollRef).Style(NewStyle().Width(400).Height(100).Build()),
			)
			pipe.runSyncFrame(root, 400, 100, 1)
			return mustFindPinnedNode(t, tree, "row"), th
		}

		// 1. Zero PinSurface on double-semi-transparent theme + semi-transparent ancestor -> falls back to white, A==1.
		row1, th1 := makeRowTree(Color{}, RGBA(0x80331a, 0.5), 1, semiTheme)
		got1 := resolvePinnedBackdropColor(row1, th1, th1)
		if got1.A != 1 {
			t.Fatalf("zero PinSurface on semi theme A=%v, want 1 (%+v)", got1.A, got1)
		}

		// 2. Fully transparent PinSurface -> inherits opaque surface, A==1.
		row2, th2 := makeRowTree(RGBA(0x000000, 0), RGB(0x204060), 1, LightTheme())
		got2 := resolvePinnedBackdropColor(row2, th2, th2)
		if got2.A != 1 {
			t.Fatalf("transparent PinSurface A=%v, want 1", got2.A)
		}
		gotNil := resolvePinnedBackdropColor(row2, nil, nil)
		if gotNil.A != 1 {
			t.Fatalf("nil themes fallback A=%v, want 1", gotNil.A)
		}

		// 3. Semi-transparent PinSurface -> composited over inherited opaque surface, A==1.
		row3, th3 := makeRowTree(RGBA(0xff0000, 0.5), RGB(0x0000ff), 1, LightTheme())
		got3 := resolvePinnedBackdropColor(row3, th3, th3)
		if got3.A != 1 || got3.R < 0.45 {
			t.Fatalf("semi PinSurface composited = %+v, want A=1 and blended R>=0.45", got3)
		}

		// 4. Outer Opacity(0.5) must NOT attenuate resolved backdrop alpha (no double attenuation).
		row4, th4 := makeRowTree(Color{}, RGB(0x224466), 0.5, LightTheme())
		got4 := resolvePinnedBackdropColor(row4, th4, th4)
		if got4.A != 1 {
			t.Fatalf("outer Opacity(0.5) attenuated backdrop color: %+v", got4)
		}
	})

	t.Run("SubtreeWithThemeDoesNotOverrideLayerBaseTheme", func(t *testing.T) {
		t.Parallel()
		lightTh := LightTheme()
		darkTh := DarkTheme()
		lightSurf := ColorSurface.Resolve(lightTh)
		lightBg := ColorBackground.Resolve(lightTh)
		darkSurf := ColorSurface.Resolve(darkTh)
		darkBg := ColorBackground.Resolve(darkTh)
		if lightSurf == darkSurf || lightBg == darkBg {
			t.Fatal("LightTheme and DarkTheme tokens must differ")
		}
		transPin := NewStyle().Width(80).Height(40).Build()
		midStyle := NewStyle().Width(200).Height(40).Background(RGB(0x777777)).Build()

		hasBackdropQuadColor := func(sc *scene.Scene, want ResolvedColor) bool {
			for _, q := range sc.Quads {
				if q.Bounds.W == 80 && q.Bounds.H == 40 &&
					q.Fill.R == want.R && q.Fill.G == want.G && q.Fill.B == want.B && q.Fill.A == 1 {
					return true
				}
			}
			return false
		}

		makeInnerDarkPinned := func(scrollRef *Ref, id string) Element {
			return ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: Color{}},
					Div().Style(transPin),
					Div().Style(midStyle),
					Div().Style(midStyle),
					Div().Style(midStyle),
					Div().Style(transPin),
				).ID(id).Style(NewStyle().Width(760).Height(40).Build()),
			}).Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())
		}

		refA := NewRef()
		rootA := Div().Style(NewStyle().Width(400).Height(100).Background(ColorSurface).Build()).Child(
			WithTheme(darkTh, makeInnerDarkPinned(refA, "row-a")),
		)
		hcA := newPinnedHeadless(t, rootA, 400, 100, 1)
		hcA.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 120})
		hcA.Frame()
		assertPinnedVerifyOK(t, hcA, "with-theme-light-ancestor")
		if !hasBackdropQuadColor(hcA.win.pipeline.render.presentedScene(), lightSurf) {
			t.Fatalf("expected backdrop matching LightTheme Surface=%+v, not DarkTheme Surface=%+v", lightSurf, darkSurf)
		}
		if hasBackdropQuadColor(hcA.win.pipeline.render.presentedScene(), darkSurf) {
			t.Fatalf("backdrop erroneously resolved ancestor ColorSurface under DarkTheme=%+v", darkSurf)
		}

		refB := NewRef()
		rootB := Div().Style(NewStyle().Width(400).Height(100).Build()).Child(
			WithTheme(darkTh, makeInnerDarkPinned(refB, "row-b")),
		)
		hcB := newPinnedHeadless(t, rootB, 400, 100, 1)
		hcB.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 120})
		hcB.Frame()
		assertPinnedVerifyOK(t, hcB, "with-theme-transparent-root")
		if !hasBackdropQuadColor(hcB.win.pipeline.render.presentedScene(), lightBg) {
			t.Fatalf("expected transparent-root backdrop matching LightTheme Background=%+v, not DarkTheme=%+v", lightBg, darkBg)
		}
		if hasBackdropQuadColor(hcB.win.pipeline.render.presentedScene(), darkBg) {
			t.Fatalf("transparent-root backdrop erroneously used DarkTheme Background=%+v", darkBg)
		}

		refC := NewRef()
		rootC := Div().Style(NewStyle().Width(400).Height(100).Background(ColorSurface).Build()).Child(
			WithTheme(darkTh, Div().Style(NewStyle().Width(380).Height(90).Background(ColorSurface).Build()).Child(
				makeInnerDarkPinned(refC, "row-c"),
			)),
		)
		hcC := newPinnedHeadless(t, rootC, 400, 100, 1)
		hcC.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 120})
		hcC.Frame()
		assertPinnedVerifyOK(t, hcC, "with-theme-dark-inner-ancestor")
		if !hasBackdropQuadColor(hcC.win.pipeline.render.presentedScene(), darkSurf) {
			t.Fatalf("expected dark-subtree ancestor backdrop matching DarkTheme Surface=%+v", darkSurf)
		}

		refD1 := NewRef()
		rootD1 := Div().Style(NewStyle().Width(400).Height(100).Build()).Child(
			Overlay(OverlaySpec{
				Position: &Point{X: 0, Y: 0},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(380).Height(90).Background(ColorSurface).Build()).Child(
						WithTheme(darkTh, makeInnerDarkPinned(refD1, "row-d1")),
					)
				},
			}),
		)
		hcD1 := newPinnedHeadless(t, rootD1, 400, 100, 1)
		hcD1.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 120})
		hcD1.Frame()
		assertPinnedVerifyOK(t, hcD1, "with-theme-overlay-light")
		if !hasBackdropQuadColor(hcD1.win.pipeline.render.presentedScene(), lightSurf) {
			t.Fatalf("overlay D1 expected LightTheme Surface=%+v backdrop", lightSurf)
		}

		refD2 := NewRef()
		rootD2 := Div().Style(NewStyle().Width(400).Height(100).Build()).Child(
			WithTheme(darkTh, Overlay(OverlaySpec{
				Position: &Point{X: 0, Y: 0},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(380).Height(90).Background(ColorSurface).Build()).Child(
						WithTheme(lightTh, makeInnerDarkPinned(refD2, "row-d2")),
					)
				},
			})),
		)
		hcD2 := newPinnedHeadless(t, rootD2, 400, 100, 1)
		hcD2.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 120})
		hcD2.Frame()
		assertPinnedVerifyOK(t, hcD2, "with-theme-overlay-dark-inherited")
		if !hasBackdropQuadColor(hcD2.win.pipeline.render.presentedScene(), darkSurf) {
			t.Fatalf("overlay D2 expected DarkTheme Surface=%+v backdrop from overlay inheritedCtx", darkSurf)
		}
	})

	t.Run("SingleOpaqueChildSkipsBackdropAndThemeSwitchStaticDynamic", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		opaquePin := NewStyle().Width(80).Height(40).Background(RGB(0x112233)).Build()
		transPin := NewStyle().Width(80).Height(40).Build()
		midStyle := NewStyle().Width(200).Height(40).Background(RGB(0xdddddd)).Build()
		hoverRowStyle := NewStyle().Width(760).Height(40).
			Hover(NewStyle().Background(ColorSurfaceHover).Build()).Build()

		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Column(
				PinnedRow(
					PinnedRowSpec{
						ScrollSource: scrollRef,
						StartCount:   1,
						EndCount:     1,
						PinSurface:   ColorSurface,
						PinShadow:    false,
					},
					Div().Style(opaquePin),
					Div().Style(midStyle),
					Div().Style(midStyle),
					Div().Style(midStyle),
					Div().Style(transPin),
				).ID("static-row").Style(NewStyle().Width(760).Height(40).Build()),
				PinnedRow(
					PinnedRowSpec{
						ScrollSource: scrollRef,
						StartCount:   1,
						EndCount:     1,
						PinSurface:   ColorSurface,
						PinShadow:    true,
					},
					Div().Style(transPin),
					Div().Style(midStyle),
					Div().Style(midStyle),
					Div().Style(midStyle),
					Div().Style(transPin),
				).ID("dyn-row").Style(hoverRowStyle),
			),
		}).Ref(scrollRef).Style(NewStyle().Width(400).Height(100).Build())

		hc := newPinnedHeadless(t, root, 400, 100, 1)
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 160})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "backdrop-init")

		tree := hc.win.pipeline.tree
		staticRow := mustFindPinnedNode(t, tree, "static-row")
		m := computePinnedRowMetrics(tree, staticRow, 1)
		_, s0, e0, sMin, sMax := pinnedZoneSpan(m.geom, len(staticRow.children), pinnedZoneStart)
		if !pinnedZoneHasSingleOpaqueCover(staticRow, s0, e0, sMin, sMax, m.rowPadBox, hc.app.Theme()) {
			t.Fatal("single opaque start child covering rowPadBox must skip backdrop")
		}
		_, s1, e1, eMin, eMax := pinnedZoneSpan(m.geom, len(staticRow.children), pinnedZoneEnd)
		if pinnedZoneHasSingleOpaqueCover(staticRow, s1, e1, eMin, eMax, m.rowPadBox, hc.app.Theme()) {
			t.Fatal("transparent end child must NOT skip backdrop")
		}

		// Hover dyn-row to enter dynamic style path, then switch theme Light -> Dark.
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 200, Y: 60}})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "dyn-hover")

		lightSurf := ColorSurface.Resolve(LightTheme())
		darkSurf := ColorSurface.Resolve(DarkTheme())
		hc.Run(func(any) {
			hc.app.SetTheme(DarkTheme())
		})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "theme-switch-dark")

		// Verify backdrop quads in presented scene now match dark surface color, not light.
		sc := hc.win.pipeline.render.presentedScene()
		foundDark := false
		for _, q := range sc.Quads {
			if q.Fill.R == darkSurf.R && q.Fill.G == darkSurf.G && q.Fill.B == darkSurf.B && q.Fill.A == 1 {
				foundDark = true
				break
			}
		}
		if !foundDark || lightSurf == darkSurf {
			t.Fatalf("theme switch did not update semantic PinSurface backdrop to darkSurf=%+v", darkSurf)
		}
	})

	t.Run("BareStaticPinnedRowThemeSwitch", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		transPin := NewStyle().Width(80).Height(40).Build()
		midStyle := NewStyle().Width(200).Height(40).Background(RGB(0xdddddd)).Build()

		// Bare PinnedRow with NO outer .Style(...) stays on single-spec pinnedRowSpec
		// so hasStaticStyleOnly() == true and theme switch hits resolveStaticNodeStyle.
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Div().Style(NewStyle().Width(760).Height(40).Build()).Child(
				PinnedRow(
					PinnedRowSpec{
						ScrollSource: scrollRef,
						StartCount:   1,
						EndCount:     1,
						PinSurface:   ColorSurface,
						PinShadow:    false,
					},
					Div().Style(transPin),
					Div().Style(midStyle),
					Div().Style(midStyle),
					Div().Style(midStyle),
					Div().Style(transPin),
				).ID("bare-static-row"),
			),
		}).Ref(scrollRef).Style(NewStyle().Width(400).Height(80).Build())

		hc := newPinnedHeadless(t, root, 400, 80, 1)
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 160})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "bare-static-init")

		bareRow := mustFindPinnedNode(t, hc.win.pipeline.tree, "bare-static-row")
		if !bareRow.hasStaticStyleOnly() {
			t.Fatal("bare PinnedRow without .Style(...) must satisfy hasStaticStyleOnly()")
		}
		if !isPinnedRowActive(bareRow) {
			t.Fatal("bare static PinnedRow must be active")
		}
		hasBackdropQuad := func(sc *scene.Scene, want ResolvedColor) bool {
			for _, q := range sc.Quads {
				if q.Bounds.W == 80 && q.Bounds.H == 40 &&
					q.Fill.R == want.R && q.Fill.G == want.G && q.Fill.B == want.B && q.Fill.A == 1 {
					return true
				}
			}
			return false
		}
		lightSurf := ColorSurface.Resolve(LightTheme())
		darkSurf := ColorSurface.Resolve(DarkTheme())
		if !hasBackdropQuad(hc.win.pipeline.render.presentedScene(), lightSurf) {
			t.Fatalf("bare static PinnedRow expected LightTheme Surface=%+v backdrop", lightSurf)
		}

		beforePaints := hc.win.pipeline.counters.Paints
		hc.Run(func(any) {
			hc.app.SetTheme(DarkTheme())
		})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "bare-static-theme-dark")

		if hc.win.pipeline.counters.Paints <= beforePaints {
			t.Fatalf("theme switch on bare static PinnedRow did not dirtyPaint: paints=%d->%d",
				beforePaints, hc.win.pipeline.counters.Paints)
		}
		sc := hc.win.pipeline.render.presentedScene()
		if !hasBackdropQuad(sc, darkSurf) || hasBackdropQuad(sc, lightSurf) {
			t.Fatalf("bare static PinnedRow theme switch failed: want dark=%+v without light=%+v", darkSurf, lightSurf)
		}
	})

	t.Run("PrivateRedactionMasksCoverBackdropAndAllPinShadowQuads", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		transPin := NewStyle().Width(80).Height(40).Build()
		midStyle := NewStyle().Width(200).Height(40).Background(RGB(0xeeeeee)).Build()

		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{
					ScrollSource: scrollRef,
					StartCount:   1,
					EndCount:     1,
					PinSurface:   ColorSurface,
					PinShadow:    true,
				},
				Div().Style(transPin),
				Div().Style(midStyle),
				Div().Style(midStyle),
				Div().Style(midStyle),
				Div().Style(transPin),
			).ID("priv-row").Private().Style(NewStyle().Width(760).Height(40).Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(400).Height(80).Build())

		hc := newPinnedHeadless(t, root, 400, 80, 1)
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 160})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "private-scrolled")

		sc := hc.win.pipeline.render.presentedScene()
		red := sc.Redacted()
		if !sc.HasRedaction() {
			t.Fatal("expected Private PinnedRow scene to record redaction")
		}
		// Check redaction masks cover left backdrop [0..80], left shadow [80..86], right shadow [314..320], right backdrop [320..400].
		wantSpots := []struct {
			name string
			x    float32
		}{
			{"left-backdrop", 40},
			{"left-shadow", 83},
			{"right-shadow", 317},
			{"right-backdrop", 360},
		}
		for _, spot := range wantSpots {
			covered := false
			for _, q := range red.Quads {
				if q.Fill == (scene.Color{A: 1}) && q.Bounds.X <= spot.x && spot.x <= q.Bounds.X+q.Bounds.W && q.Bounds.Y <= 20 && 20 <= q.Bounds.Y+q.Bounds.H {
					covered = true
					break
				}
			}
			if !covered {
				t.Fatalf("Private PinnedRow redacted scene missing mask covering %s (x=%v); quads=%+v", spot.name, spot.x, red.Quads)
			}
		}
	})
}

// T9: Hit priority (end -> start -> center), OverflowHidden end click, center clip boundary,
// nested OverflowHidden inside pinned zone, and embedded M1.4c native scrollbars in pinned & center zones.
func TestPinnedRowHitPriorityCenterClipAndOverflowHidden(t *testing.T) {
	t.Parallel()

	t.Run("PriorityAndOverflowHiddenAndNestedClip", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		pinStyle := NewStyle().Width(80).Height(50).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(200).Height(50).Background(ColorBackground).Build()

		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{
					ScrollSource: scrollRef,
					StartCount:   1,
					EndCount:     1,
					PinSurface:   ColorSurface,
					PinShadow:    true,
				},
				Div().ID("pin-start").Style(NewStyle().Width(80).Height(50).OverflowHidden().Padding(10).Background(ColorSurface).Build()).Child(
					Div().ID("nested-overflow-child").Style(NewStyle().Width(140).Height(30).Shrink(0).Background(ColorAccent).Build()),
				),
				Div().ID("mid-0").Style(midStyle),
				Div().ID("mid-1").Style(midStyle),
				Div().ID("mid-2").Style(midStyle),
				Div().ID("pin-end").Style(pinStyle),
			).ID("row").Style(NewStyle().Width(760).Height(50).OverflowHidden().Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())

		hc := newTestCore(t, root, withSize(360, 80), withDirection(LayoutDirection(corebridge.LayoutDirectionLeftToRight)), withVerifyIncremental(true))
		hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 25, DeltaX: 180})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "hit-scrolled")

		tree := hc.win.pipeline.tree
		// End pinned column under row OverflowHidden must still be clickable at [280, 360).
		if hit := hitTestTree(tree, Point{X: 320, Y: 25}); hit == nil || hit.cold == nil || hit.cold.explicitID != "pin-end" {
			t.Fatalf("hit at end pinned zone = %+v, want pin-end", hit)
		}
		// Start pinned zone inside nested OverflowHidden padding hits nested-overflow-child at X=30.
		if hit := hitTestTree(tree, Point{X: 30, Y: 25}); hit == nil || hit.cold == nil || hit.cold.explicitID != "nested-overflow-child" {
			t.Fatalf("hit inside nested OverflowHidden = %+v, want nested-overflow-child", hit)
		}
		// Left padding of pin-start before nested-overflow-child (X=5) hits pin-start.
		if hit := hitTestTree(tree, Point{X: 5, Y: 25}); hit == nil || hit.cold == nil || hit.cold.explicitID != "pin-start" {
			t.Fatalf("hit in pin-start left padding = %+v, want pin-start", hit)
		}
		// Just past pin-start's OverflowHidden padding-box clip (X=82, where unclipped nested-overflow-child [10,150) would extend) hits mid-0!
		if hit := hitTestTree(tree, Point{X: 82, Y: 25}); hit == nil || hit.cold == nil || hit.cold.explicitID != "mid-0" {
			t.Fatalf("hit at center channel left edge = %+v, want mid-0", hit)
		}
		// Nested clip rect of nested-overflow-child must be shifted to window coords [0, 80] (pin-start's pad box [0,80]).
		clipNested := nodeWindowClipRect(tree, mustFindPinnedNode(t, tree, "nested-overflow-child"))
		if clipNested.X != 0 || clipNested.Width != 80 {
			t.Fatalf("nested-overflow-child clip = %+v, want X=0 Width=80", clipNested)
		}

		// Verify end -> start priority when a pinned row has zero-gap touching or overlapping synthetic test via hitTestPinnedRow.
		if hit := hitTestTree(tree, Point{X: 280, Y: 25}); hit == nil || hit.cold == nil || hit.cold.explicitID != "pin-end" {
			t.Fatalf("hit at exact right boundary X=280 = %+v, want pin-end", hit)
		}
	})

	t.Run("EmbeddedM14cNativeScrollbarsInPinnedAndCenterZonesAndZeroOpacityOccluder", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		makeTall := func() Element {
			kids := make([]Element, 10)
			for i := range kids {
				kids[i] = Div().Style(NewStyle().Width(100).Height(40).Background(ColorBackground).Build())
			}
			return Column(kids...)
		}

		root := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			ScrollbarX: ScrollbarVisibilityVisible,
			Child: Column(
				PinnedRow(
					PinnedRowSpec{
						ScrollSource: scrollRef,
						StartCount:   1,
						EndCount:     1,
						PinSurface:   ColorSurface,
						PinShadow:    true,
					},
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						ScrollbarY: ScrollbarVisibilityVisible,
						Child:      makeTall(),
					}).ID("pin-vscroll").Style(NewStyle().Width(100).Height(100).Background(ColorSurface).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						ScrollbarY: ScrollbarVisibilityVisible,
						Child:      makeTall(),
					}).ID("mid-vscroll").Style(NewStyle().Width(240).Height(100).Background(ColorBackground).Build()),
					Div().Style(NewStyle().Width(300).Height(100).Background(ColorBackground).Build()),
					Div().ID("pin-end-occ").Style(NewStyle().Width(100).Height(100).Opacity(0).Build()),
				).ID("sb-row").Style(NewStyle().Width(740).Height(100).Build()),
			),
		}).ID("outer-hscroll").Ref(scrollRef).Style(NewStyle().Width(360).Height(120).Build())

		hc := newPinnedHeadless(t, root, 360, 120, 1)
		// Scroll horizontally so mid-vscroll's right-edge vertical scrollbar slides underneath pin-end-occ (Opacity 0)
		// while pin-vscroll stays stuck at X=[0,100].
		hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 50, DeltaX: 60})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "embedded-scrollbars-scrolled")

		tree := hc.win.pipeline.tree
		pinVS := mustFindPinnedNode(t, tree, "pin-vscroll")
		rsPin, _ := pinVS.effectiveResolvedStyle()
		gPin := computeScrollbarGeometry(tree, pinVS, rsPin, 1, [2]bool{false, true})
		if !gPin[1].ok || gPin[1].winHitRect.X < 80 || gPin[1].winHitRect.X+gPin[1].winHitRect.Width > 100 {
			t.Fatalf("pinned vertical scrollbar geometry out of stuck zone [0,100]: %+v", gPin[1])
		}
		// Hover pinned vertical scrollbar thumb -> must resolve to pin-vscroll.
		thumbPt := gPin[1].winThumbRect.Center()
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: thumbPt})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "embedded-scrollbar-hover")
		if hc.win.scroll.hover.target.nodeID != pinVS.id {
			t.Fatalf("scrollbar hover target = %d, want pin-vscroll %d", hc.win.scroll.hover.target.nodeID, pinVS.id)
		}

		// Scroll further so mid-vscroll's right scrollbar (at layout X=340) moves to window X=270,
		// which is underneath pin-end-occ at [260, 360] -> occluded by presented occluders (including zero-opacity track)!
		hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 50, DeltaX: 10})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "embedded-scrollbar-occluded")
		midVS := mustFindPinnedNode(t, tree, "mid-vscroll")
		rsMid, _ := midVS.effectiveResolvedStyle()
		gMid := computeScrollbarGeometry(tree, midVS, rsMid, 1, [2]bool{false, true})
		midThumbPt := gMid[1].winThumbRect.Center()
		if midThumbPt.X >= 260 {
			hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: midThumbPt})
			hc.Frame()
			assertPinnedVerifyOK(t, hc, "embedded-scrollbar-occluded-hover")
			if hc.win.scroll.hover.target.nodeID == midVS.id {
				t.Fatalf("occluded mid-vscroll scrollbar at %+v must NOT be hoverable behind pinned end zone", midThumbPt)
			}
		}

		// Zero-opacity PinnedRow overlapping a painted M1.4c scrollbar exercises
		// recordZeroOpacityPinnedRowOccluders and recordZeroOpacityPinnedTrackOccluders.
		zScrollRef := NewRef()
		zCtrl := NewScrollController()
		zRoot := Div().Style(NewStyle().Width(360).Height(100).Build()).Children(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				ScrollbarY: ScrollbarVisibilityVisible,
				Child:      makeTall(),
			}).ID("bg-sb").Style(NewStyle().Absolute().Top(0).Left(0).Width(360).Height(100).Build()),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: zCtrl,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: zScrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
					Div().ID("zo-l").Style(NewStyle().Width(80).Height(100).Background(ColorSurface).Build()).OnClick(func(*Cx) {}),
					Div().ID("zo-m").Style(NewStyle().Width(400).Height(100).Background(ColorBackground).Build()).OnClick(func(*Cx) {}),
					Div().ID("zo-r").Style(NewStyle().Width(80).Height(100).Background(ColorSurface).Build()).OnClick(func(*Cx) {}),
				).ID("zo-row").Style(NewStyle().Width(560).Height(100).Opacity(0).Build()),
			}).Ref(zScrollRef).Style(NewStyle().Absolute().Top(0).Left(0).Width(360).Height(100).Build()),
		)
		hcZO := newPinnedHeadless(t, zRoot, 360, 100, 1)
		hcZO.Run(func(any) { zCtrl.ScrollToX(hcZO.win.pipeline.tree.baseCx(), 60, ScrollOptions{}) })
		hcZO.Frame()
		assertPinnedVerifyOK(t, hcZO, "zero-opacity-pinned-occluders")
	})
}

// T10: Focus and ScrollIntoView fixed-point reveal (in-viewport pinned skips X keeps Y,
// outer scroll compensation, Codex P1-3, Codex P1-2 dual entrypoints + fixed point, and 5-level cap=4/5 slow paths).
func TestPinnedRowFocusAndSteadyScrollReveal(t *testing.T) {
	t.Parallel()

	t.Run("InViewportPinnedSkipsXAndKeepsYPlusOuterCompensation", func(t *testing.T) {
		t.Parallel()
		innerRef := NewRef()
		outerRef := NewRef()
		pinStyle := NewStyle().Width(80).Height(50).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(180).Height(50).Background(ColorBackground).Build()

		rows := make([]Element, 8)
		for i := range rows {
			idPrefix := "r0"
			if i == 7 {
				idPrefix = "r7"
			}
			rows[i] = PinnedRow(
				PinnedRowSpec{ScrollSource: innerRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID(idPrefix+"-left").Focusable(true).Style(pinStyle),
				Div().ID(idPrefix+"-m0").Focusable(true).Style(midStyle),
				Div().ID(idPrefix+"-m1").Focusable(true).Style(midStyle),
				Div().ID(idPrefix+"-m2").Focusable(true).Style(midStyle),
				Div().ID(idPrefix+"-right").Focusable(true).Style(pinStyle),
			).Style(NewStyle().Width(700).Height(50).Build())
		}
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: Row(
				Div().Style(NewStyle().Width(200).Height(120).Build()),
				ScrollView(ScrollViewSpec{
					Axis:  ScrollAxisBoth,
					Child: Column(rows...),
				}).ID("inner-sv").Ref(innerRef).Style(NewStyle().Width(360).Height(120).Build()),
			),
		}).ID("outer-sv").Ref(outerRef).Style(NewStyle().Width(300).Height(120).Build())

		hc := newPinnedHeadless(t, root, 300, 120, 1)
		// Scroll inner-sv right to X=200 so row0-left is stuck at inner X=0, outer at X=0.
		hc.SendWheel(corebridge.WheelInput{PositionX: 250, PositionY: 40, DeltaX: 200})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "reveal-init")

		tree := hc.win.pipeline.tree
		innerSV := mustFindPinnedNode(t, tree, "inner-sv")
		outerSV := mustFindPinnedNode(t, tree, "outer-sv")

		// Focus r7-left (horizontally visible as stuck left, vertically offscreen at Y=350):
		// must keep inner-sv X unchanged while scrolling Y to reveal r7-left!
		xBefore := innerSV.scrollCold().offset.X
		r7Left := mustFindPinnedNode(t, tree, "r7-left")
		hc.Focus(uint64(r7Left.id))
		hc.Settle()
		assertPinnedVerifyOK(t, hc, "reveal-r7-left")
		if innerSV.scrollCold().offset.X != xBefore {
			t.Fatalf("focusing horizontally-visible pinned child changed inner X: %v -> %v", xBefore, innerSV.scrollCold().offset.X)
		}
		if innerSV.scrollCold().offset.Y <= 0 {
			t.Fatalf("focusing vertically-offscreen pinned child did not scroll Y: %v", innerSV.scrollCold().offset.Y)
		}

		// Focus r7-right (inner right stuck at inner X=280..360, which is offscreen in outer-sv [0..300] since inner starts at X=200):
		// outer-sv must compensate in one step to bring r7-right into [0..300]!
		r7Right := mustFindPinnedNode(t, tree, "r7-right")
		hc.Focus(uint64(r7Right.id))
		hc.Settle()
		assertPinnedVerifyOK(t, hc, "reveal-r7-right-outer")
		rb, ok := nodeWindowBounds(tree, r7Right)
		if !ok || rb.X < -0.5 || rb.X+rb.Width > 300.5 || outerSV.scrollCold().offset.X <= 0 {
			t.Fatalf("outer scroll failed to reveal r7-right: bounds=%+v outerOffset=%+v", rb, outerSV.scrollCold().offset)
		}
	})

	t.Run("CodexP1_3ExactCase", func(t *testing.T) {
		t.Parallel()
		// Codex P1-3: s=1, vp=[0,80], row=[0,200], left=[0,100], target=[70,90] -> offset=110.
		tree := newTreeStore(NewApp())
		tree.presentedScale = 1
		sv := tree.arena.alloc()
		sv.kind = kindScrollView
		sv.flags = flagMounted | flagScrollable
		sv.bounds = Rect{X: 0, Y: 0, Width: 80, Height: 40}
		sc := newScrollCold()
		sc.axis = ScrollAxisHorizontal
		sc.canScrollX = true
		sc.min = Point{X: 0}
		sc.max = Point{X: 120}
		sc.offset = Point{X: 0}
		sv.ensureCold().scroll = sc

		row := tree.arena.alloc()
		row.kind = kindPinnedRow
		row.flags = flagMounted
		row.parentPtr = sv
		row.bounds = Rect{X: 0, Y: 0, Width: 200, Height: 40}
		pr := row.ensurePinnedRowCold()
		pr.sourceID = sv.id
		pr.geom = pinnedRowGeom{
			startEndIdx: 1,
			endStartIdx: 2,
			hasStart:    true,
			startMinX:   0,
			startMaxX:   100,
			startW:      100,
		}

		target := tree.arena.alloc()
		target.kind = kindDiv
		target.flags = flagMounted
		target.parentPtr = row
		target.bounds = Rect{X: 70, Y: 0, Width: 20, Height: 40}
		row.children = []*RenderNode{target, tree.arena.alloc()}
		sv.children = []*RenderNode{row}

		got := computeScrollIntoNodeOffset(tree, sv, sc, target, sc.offset, sc.min, sc.max)
		if got.X != 110 {
			t.Fatalf("Codex P1-3 offset = %v, want 110", got.X)
		}
		// Second call at offset=110 must be a fixed point!
		sc.offset.X = got.X
		got2 := computeScrollIntoNodeOffset(tree, sv, sc, target, sc.offset, sc.min, sc.max)
		if got2.X != 110 {
			t.Fatalf("Codex P1-3 second call fixed point = %v, want 110", got2.X)
		}
	})

	t.Run("MillionPxFractionalScaleDualEntrypointsAndFixedPoint", func(t *testing.T) {
		t.Parallel()
		// Fractional scale on a million-pixel wide row inside the D4670 safety domain:
		// both computeScrollIntoNodeOffset and executeIntoViewCommand must reveal in one step and reach a fixed point.
		const (
			scale  = float32(0.44916191697120667)
			lMin   = float32(1_000_000)
			lMax   = float32(1_000_363)
			rowMax = float32(1_500_000)
			padW   = float32(400)
			tMin   = float32(1_000_180)
			tMax   = float32(1_000_220)
			curX   = float32(1_400_000)
		)
		buildCase := func() (*treeStore, *framePipeline, *RenderNode, *RenderNode, *RenderNode) {
			tree := newTreeStore(NewApp())
			tree.presentedScale = scale
			pipe := newFramePipeline(tree, nil)
			sv := tree.arena.alloc()
			sv.kind = kindScrollView
			sv.flags = flagMounted | flagScrollable
			sv.bounds = Rect{X: 0, Y: 0, Width: padW, Height: 40}
			sc := newScrollCold()
			sc.axis = ScrollAxisHorizontal
			sc.canScrollX = true
			sc.min = Point{X: 0}
			sc.max = Point{X: rowMax - padW}
			sc.offset = Point{X: curX}
			sv.ensureCold().scroll = sc

			row := tree.arena.alloc()
			row.kind = kindPinnedRow
			row.flags = flagMounted
			row.parentPtr = sv
			row.bounds = Rect{X: lMin, Y: 0, Width: rowMax - lMin, Height: 40}
			pr := row.ensurePinnedRowCold()
			pr.sourceID = sv.id
			pr.geom = pinnedRowGeom{
				startEndIdx: 1,
				endStartIdx: 2,
				hasStart:    true,
				startMinX:   lMin,
				startMaxX:   lMax,
				startW:      lMax - lMin,
			}

			left := tree.arena.alloc()
			left.kind = kindDiv
			left.flags = flagMounted
			left.parentPtr = row
			left.bounds = Rect{X: lMin, Y: 0, Width: lMax - lMin, Height: 40}

			target := tree.arena.alloc()
			target.kind = kindDiv
			target.flags = flagMounted
			target.parentPtr = left
			target.bounds = Rect{X: tMin, Y: 0, Width: tMax - tMin, Height: 40}
			left.children = []*RenderNode{target}
			row.children = []*RenderNode{left, tree.arena.alloc()}
			sv.children = []*RenderNode{row}
			tree.root = sv.id
			return tree, pipe, sv, row, target
		}

		// Entrypoint 1: computeScrollIntoNodeOffset.
		tree1, _, sv1, row1, target1 := buildCase()
		sc1 := sv1.scrollCold()
		next1 := computeScrollIntoNodeOffset(tree1, sv1, sc1, target1, sc1.offset, sc1.min, sc1.max)
		sc1.offset = next1
		rule1 := pinnedRevealRule{row: row1, sourceID: sv1.id, zone: pinnedZoneStart}
		s1, e1 := evalPinnedRevealSpan(tree1, sv1, rule1, row1.bounds, row1.bounds, sv1.bounds, target1.bounds, scale, next1.X)
		if s1 < 0 || e1 > padW {
			t.Fatalf("computeScrollIntoNodeOffset failed to reveal in one step: offset=%v span=[%v, %v] vp=[0, %v]", next1.X, s1, e1, padW)
		}
		fixed1 := computeScrollIntoNodeOffset(tree1, sv1, sc1, target1, sc1.offset, sc1.min, sc1.max)
		if fixed1.X != next1.X {
			t.Fatalf("computeScrollIntoNodeOffset not fixed point: 1st=%v 2nd=%v", next1.X, fixed1.X)
		}

		// Entrypoint 2: executeIntoViewCommand.
		tree2, pipe2, sv2, row2, target2 := buildCase()
		st := presentRestartState{scale: scale}
		var execRec executedExplicitScroll
		pipe2.executeIntoViewCommand(&st, &execRec, scrollCommand{kind: scrollCmdIntoView, targetNodeID: target2.id}, target2, -1, nil)
		off2 := sv2.scrollCold().offset.X
		rule2 := pinnedRevealRule{row: row2, sourceID: sv2.id, zone: pinnedZoneStart}
		s2, e2 := evalPinnedRevealSpan(tree2, sv2, rule2, row2.bounds, row2.bounds, sv2.bounds, target2.bounds, scale, off2)
		if s2 < 0 || e2 > padW {
			t.Fatalf("executeIntoViewCommand failed to reveal in one step: offset=%v span=[%v, %v] vp=[0, %v]", off2, s2, e2, padW)
		}
		if off2 != next1.X {
			t.Fatalf("dual entrypoints disagreed: executeIntoView=%v computeScrollIntoView=%v", off2, next1.X)
		}
		pipe2.executeIntoViewCommand(&st, &execRec, scrollCommand{kind: scrollCmdIntoView, targetNodeID: target2.id}, target2, -1, nil)
		if sv2.scrollCold().offset.X != off2 {
			t.Fatalf("executeIntoViewCommand not fixed point: 1st=%v 2nd=%v", off2, sv2.scrollCold().offset.X)
		}
	})

	t.Run("FiveLevelNestedDifferentSourcesSlowPaths", func(t *testing.T) {
		t.Parallel()
		// 5 nested horizontal ScrollViews + PinnedRows -> hits cap=4/5 slow paths in pinnedRevealRuleSet and pinnedRowBaseTransformX.
		refs := [5]*Ref{NewRef(), NewRef(), NewRef(), NewRef(), NewRef()}
		innerEl := Element(Div().ID("deep-target").Focusable(true).Style(NewStyle().Width(60).Height(30).Background(ColorAccent).Build()))
		for level := 4; level >= 0; level-- {
			w := float32(360 + level*40)
			rowW := w + 260
			innerEl = ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: refs[level], StartCount: 1, EndCount: 0, PinSurface: ColorSurface},
					Div().Style(NewStyle().Width(40).Height(40).Build()),
					Div().Style(NewStyle().Width(180).Height(40).Build()),
					innerEl,
				).Style(NewStyle().Width(rowW).Height(50).Build()),
			}).Ref(refs[level]).Style(NewStyle().Width(w).Height(60).Build())
		}
		hc := newPinnedHeadless(t, innerEl, 400, 100, 1)
		assertPinnedVerifyOK(t, hc, "five-level-init")
		tree := hc.win.pipeline.tree
		target := mustFindPinnedNode(t, tree, "deep-target")
		// Directly exercise collectPinnedRevealRules and pinnedRowBaseTransformX with 5 ancestors (overflowing inline [4] buffers).
		rules := collectPinnedRevealRules(target, nil)
		if rules.count+len(rules.extra) != 5 || len(rules.extra) != 1 {
			t.Fatalf("5-level pinnedRevealRuleSet count=%d extra=%d, want 4+1", rules.count, len(rules.extra))
		}
		if _, ok := rules.findBySource(refs[0].NodeID()); !ok {
			t.Fatal("findBySource failed to locate 5th rule stored in extra heap slice")
		}
		// Focus deep-target and verify Oracle passes cleanly.
		hc.Focus(uint64(target.id))
		hc.Settle()
		assertPinnedVerifyOK(t, hc, "five-level-focus")
	})

	t.Run("RightEdgeStickyRevealBisectAndFixedPoint", func(t *testing.T) {
		t.Parallel()
		// Right pinned zone under fractional scale within the D4670 safety domain:
		// target lies right of safeRight and discrete stepping triggers bisectStickyRevealRight.
		const (
			s      = float32(0.44916191697120667)
			padW   = float32(400)
			rowMin = float32(1_000_000)
			rMin   = float32(1_499_637)
			rMax   = float32(1_500_000)
			curX   = float32(1_050_000)
		)
		tree := newTreeStore(NewApp())
		tree.presentedScale = s
		src := tree.arena.alloc()
		src.kind = kindScrollView
		src.flags = flagMounted | flagScrollable | flagClips
		src.bounds = Rect{X: 0, Y: 0, Width: padW, Height: 100}
		sc := newScrollCold()
		sc.axis = ScrollAxisHorizontal
		sc.canScrollX = true
		sc.min = Point{X: 0}
		sc.max = Point{X: rMax - padW}
		sc.offset = Point{X: curX}
		src.ensureCold().scroll = sc

		row := tree.arena.alloc()
		row.kind = kindPinnedRow
		row.flags = flagMounted
		row.parentPtr = src
		row.bounds = Rect{X: rowMin, Y: 0, Width: rMax - rowMin, Height: 40}
		pr := row.ensurePinnedRowCold()
		pr.sourceID = src.id
		pr.endCount = 1
		pr.geom = pinnedRowGeom{
			startEndIdx: 0,
			endStartIdx: 1,
			hasEnd:      true,
			endMinX:     rMin,
			endMaxX:     rMax,
			endW:        rMax - rMin,
		}
		rule := pinnedRevealRule{row: row, sourceID: src.id, zone: pinnedZoneEnd}
		target := Rect{X: rMin + 120, Y: 0, Width: 40, Height: 40}

		nextX := solveStickyAxisReveal(tree, src, sc, rule, target, src.bounds, s)
		safeLeft, safeRight := pinnedRevealSafeBounds(pr.geom, src.bounds, pinnedZoneEnd)
		s1, e1 := evalPinnedRevealSpan(tree, src, rule, row.bounds, row.bounds, src.bounds, target, s, nextX)
		if e1 > safeRight+1 || s1 < safeLeft-1 {
			t.Fatalf("right sticky reveal failed: nextX=%v span=[%v,%v] safe=[%v,%v]", nextX, s1, e1, safeLeft, safeRight)
		}
		// Fixed-point check: second call at nextX must stay invariant.
		sc.offset.X = nextX
		nextX2 := solveStickyAxisReveal(tree, src, sc, rule, target, src.bounds, s)
		if nextX2 != nextX {
			t.Fatalf("right sticky reveal not a fixed point: first=%v second=%v", nextX, nextX2)
		}
		// Direct bisectStickyRevealRight check verifying monotonic right boundary convergence.
		bX := bisectStickyRevealRight(tree, src, rule, row.bounds, row.bounds, src.bounds, target, s, safeRight, curX, sc.max.X)
		_, eb := evalPinnedRevealSpan(tree, src, rule, row.bounds, row.bounds, src.bounds, target, s, bX)
		if eb > safeRight+1 {
			t.Fatalf("bisectStickyRevealRight failed to satisfy safeRight: bX=%v eb=%v safeRight=%v", bX, eb, safeRight)
		}
	})
}

// T11: Overlay(AnchorRef) anchored to pinned column follows stuck position; anchored to center column moves & clips.
func TestPinnedRowOverlayAnchorTracking(t *testing.T) {
	t.Parallel()
	scrollRef := NewRef()
	pinAnchor := NewRef()
	centerAnchor := NewRef()
	pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()

	root := Column(
		ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("pin-anchor").Ref(pinAnchor).Style(pinStyle),
				Div().ID("mid-anchor").Ref(centerAnchor).Style(midStyle),
				Div().Style(midStyle),
				Div().Style(midStyle),
				Div().Style(pinStyle),
			).Style(NewStyle().Width(760).Height(40).Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(360).Height(100).Build()),
		Overlay(OverlaySpec{
			AnchorRef: pinAnchor,
			Placement: OverlayBelow,
			Gap:       4,
			Content: func(*Cx) Element {
				return Div().ID("ov-pin").Style(NewStyle().Width(60).Height(24).Background(ColorSurface).Build())
			},
		}),
		Overlay(OverlaySpec{
			AnchorRef: centerAnchor,
			Placement: OverlayBelow,
			Gap:       4,
			Content: func(*Cx) Element {
				return Div().ID("ov-mid").Style(NewStyle().Width(60).Height(24).Background(ColorSurface).Build())
			},
		}),
	)

	hc := newPinnedHeadless(t, root, 400, 160, 1)
	assertPinnedVerifyOK(t, hc, "overlay-anchor-init")
	tree := hc.win.pipeline.tree
	ovPin0, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "ov-pin"))
	ovMid0, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "ov-mid"))

	// Scroll X=120: pin-anchor stays stuck at X=0 -> ov-pin X unchanged; mid-anchor moves left by 120 -> ov-mid moves left.
	hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 120})
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "overlay-anchor-scrolled-120")
	ovPin1, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "ov-pin"))
	ovMid1, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "ov-mid"))
	if ovPin1.X != ovPin0.X {
		t.Fatalf("overlay anchored to stuck pinned col moved: %v -> %v", ovPin0.X, ovPin1.X)
	}
	if ovMid1.X >= ovMid0.X {
		t.Fatalf("overlay anchored to center col did not shift left: %v -> %v", ovMid0.X, ovMid1.X)
	}

	// Scroll X=+260 (total 380): mid-anchor [80, 280] is completely behind left pinned zone -> visible rect empty.
	hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 260})
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "overlay-anchor-scrolled-380")
	midVis := nodeWindowVisibleRect(tree, mustFindPinnedNode(t, tree, "mid-anchor"))
	if !midVis.Empty() {
		t.Fatalf("mid-anchor should be fully clipped behind left pinned zone at offset=380, got %+v", midVis)
	}
}

// T12: Multi-DPI fractional scale matrix, million-pixel wide tables under D4670 single-step
// float64 arithmetic, exact safety-domain boundaries, fail-closed guards, and Paint/Canvas consumer safety.
func TestPinnedRowFractionalScaleQuantizationMatrix(t *testing.T) {
	t.Parallel()

	t.Run("MultiDPILiveMatrix", func(t *testing.T) {
		t.Parallel()
		scales := []float32{1.0, 1.1, 1.25, 1.5, 1.75, 2.0, 3.0}
		for _, scVal := range scales {
			scrollRef := NewRef()
			pinStyle := NewStyle().Width(77).Height(40).Background(ColorSurface).Build()
			midStyle := NewStyle().Width(193).Height(40).Background(ColorBackground).Build()
			root := ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface, PinShadow: true},
					Div().ID("l").Style(pinStyle),
					Div().ID("m0").Style(midStyle),
					Div().ID("m1").Style(midStyle),
					Div().ID("m2").Style(midStyle),
					Div().ID("r").Style(pinStyle),
				).ID("row").Style(NewStyle().Width(733).Height(40).Build()),
			}).Ref(scrollRef).Style(NewStyle().Width(355).Height(80).Build())

			hc := newPinnedHeadless(t, root, 355, 80, scVal)
			for _, dx := range []float32{0, 17, 137.3, 211.7, 999} {
				if dx != 0 {
					hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: dx})
					hc.Frame()
				}
				assertPinnedVerifyOK(t, hc, "dpi-matrix")
				tree := hc.win.pipeline.tree
				row := mustFindPinnedNode(t, tree, "row")
				m := computePinnedRowMetrics(tree, row, scVal)
				if !m.active {
					t.Fatalf("scale=%v dx=%v: expected active row", scVal, dx)
				}
				_, _, lMax, _ := m.geom.physicalLeft()
				_, rMin, _, _ := m.geom.physicalRight()
				lPhys := float64(lMax)*float64(scVal) + float64(m.nextXFL)
				rPhys := float64(rMin)*float64(scVal) + float64(m.nextXFR)
				if lPhys > rPhys {
					t.Fatalf("scale=%v dx=%v: physical overlap detected lPhys=%v rPhys=%v nextXF=(%v,%v)",
						scVal, dx, lPhys, rPhys, m.nextXFL, m.nextXFR)
				}
			}
			// Dynamic runtime DPI switch exercises markPinnedSemanticsDirtyForScroll -> markPinnedSubtreeSemanticsDirty.
			nextScale := float32(1.75)
			if scVal == 1.75 {
				nextScale = 1.25
			}
			hc.Resize(360, 100, nextScale)
			hc.Frame()
			assertPinnedVerifyOK(t, hc, "dpi-live-scale-switch")
		}
	})

	t.Run("FractionalDPIAndMillionPixelTableNoDriftNoSeam", func(t *testing.T) {
		t.Parallel()
		const (
			totalW = float32(1_350_000) // <= 1<<21; at 3.0x => 4,050,000 <= 1<<22
			vpW    = float32(400)
			pinW   = float32(80)
		)
		scales := []float32{1.1, 1.25, 1.5, 1.75, 2.0, 3.0}
		offsets := []float32{0, 123.5, 500_000, 1_000_000, 1_000_003, 1_234_567, totalW - vpW}
		geom := pinnedRowGeom{
			startEndIdx: 1,
			endStartIdx: 2,
			hasStart:    true,
			hasEnd:      true,
			startMinX:   0,
			startMaxX:   pinW,
			startW:      pinW,
			endMinX:     totalW - pinW,
			endMaxX:     totalW,
			endW:        pinW,
		}
		rowCB := Rect{X: 0, Y: 0, Width: totalW, Height: 40}
		srcPad := Rect{X: 0, Y: 0, Width: vpW, Height: 40}

		for _, s := range scales {
			for _, off := range offsets {
				sc := &scrollCold{
					axis:          ScrollAxisHorizontal,
					canScrollX:    true,
					min:           Point{X: 0},
					max:           Point{X: totalW - vpW},
					offset:        Point{X: off},
					prevOffset:    Point{X: off},
					prevScale:     s,
					hasPrevOffset: true,
				}
				snapX, _ := sc.snappedPhysicalShift(s)
				m := computePinnedRowMetricsFromState(geom, rowCB, rowCB, srcPad, snapX, s, -snapX)
				if !m.active {
					t.Fatalf("scale=%v off=%v: expected active metrics inside D4670 safety domain", s, off)
				}
				// Left pinned zone starts at 0 and srcPad.X==0 => exact 0 physical drift.
				if m.nextXFL != 0 {
					t.Fatalf("scale=%v off=%v: left pinned zone drifted nextXFL=%v (snapX=%v)", s, off, m.nextXFL, snapX)
				}
				// Exact float64 non-overlap and zero-seam check on both edges.
				s64 := float64(s)
				lPhys := float64(pinW)*s64 + float64(m.nextXFL)
				rPhys := float64(totalW-pinW)*s64 + float64(m.nextXFR)
				if lPhys > rPhys {
					t.Fatalf("scale=%v off=%v: physical overlap lPhys=%v > rPhys=%v", s, off, lPhys, rPhys)
				}
				wantRightOut := float64(vpW) * s64
				gotRightOut := float64(totalW)*s64 + float64(m.nextXFR)
				if math.Abs(gotRightOut-wantRightOut) > 1 {
					t.Fatalf("scale=%v off=%v: right outer edge seam got=%v want=%v", s, off, gotRightOut, wantRightOut)
				}

				// Verify 5-path consistency on synthetic tree at offset=1_000_000.
				if off != 1_000_000 {
					continue
				}
				tree := newTreeStore(NewApp())
				tree.presentedScale = s
				sv := tree.arena.alloc()
				sv.kind = kindScrollView
				sv.flags = flagMounted | flagScrollable | flagClips
				sv.bounds = srcPad
				sv.ensureCold().scroll = sc

				row := tree.arena.alloc()
				row.kind = kindPinnedRow
				row.flags = flagMounted
				row.parentPtr = sv
				row.bounds = rowCB
				pr := row.ensurePinnedRowCold()
				pr.sourceID = sv.id
				pr.geom = geom
				pr.prevProjection = snapshotPinnedPrevProjection(tree, row, sv.id, geom, s)

				leftCh := tree.arena.alloc()
				leftCh.kind = kindDiv
				leftCh.flags = flagMounted
				leftCh.parentPtr = row
				leftCh.bounds = Rect{X: 0, Y: 0, Width: pinW, Height: 40}
				centerCh := tree.arena.alloc()
				centerCh.kind = kindDiv
				centerCh.flags = flagMounted
				centerCh.parentPtr = row
				centerCh.bounds = Rect{X: pinW, Y: 0, Width: totalW - 2*pinW, Height: 40}
				rightCh := tree.arena.alloc()
				rightCh.kind = kindDiv
				rightCh.flags = flagMounted
				rightCh.parentPtr = row
				rightCh.bounds = Rect{X: totalW - pinW, Y: 0, Width: pinW, Height: 40}
				row.children = []*RenderNode{leftCh, centerCh, rightCh}
				sv.children = []*RenderNode{row}

				mTree := computePinnedRowMetrics(tree, row, s)
				if !mTree.active || mTree.nextXFL != 0 {
					t.Fatalf("scale=%v computePinnedRowMetrics drifted: active=%v nextXFL=%v", s, mTree.active, mTree.nextXFL)
				}
				prevBase := prevPinnedBaseTransformX(tree, row, &pr.prevProjection)
				mPrev := computePrevPinnedMetricsWithBaseX(tree, &pr.prevProjection, prevBase)
				if !mPrev.active || mPrev.nextXFL != 0 || prevBase != -snapX {
					t.Fatalf("scale=%v prev metrics drifted: active=%v prevBase=%v nextXFL=%v", s, mPrev.active, prevBase, mPrev.nextXFL)
				}
				revStart, revEnd := evalPinnedRevealSpan(tree, sv, pinnedRevealRule{sourceID: sv.id, row: row, zone: pinnedZoneStart},
					rowCB, rowCB, srcPad, leftCh.bounds, s, off)
				if revStart != 0 || math.Abs(float64(revEnd-pinW)) > 1e-3 {
					t.Fatalf("scale=%v evalPinnedRevealSpan drifted: got=[%v,%v] want=[0,%v]", s, revStart, revEnd, pinW)
				}

				lb, okL := nodeWindowBounds(tree, leftCh)
				rb, okR := nodeWindowBounds(tree, rightCh)
				if !okL || !okR || lb.X+lb.Width > rb.X {
					t.Fatalf("scale=%v window bounds overlap: left=%+v right=%+v", s, lb, rb)
				}
				wantLeftRight := float32((float64(pinW)*s64 + float64(m.nextXFL)) / s64)
				wantRightLeft := float32((float64(totalW-pinW)*s64 + float64(m.nextXFR)) / s64)
				if lb.X+lb.Width != wantLeftRight || rb.X != wantRightLeft {
					t.Fatalf("scale=%v window bounds drift from float64 Paint edge: lbMax=%v want=%v; rbX=%v want=%v",
						s, lb.X+lb.Width, wantLeftRight, rb.X, wantRightLeft)
				}
				var occ pinnedOccluderSet
				addPinnedCenterOccluders(&occ, m)
				if occ.len() != 2 || occ.at(0).x1 > occ.at(1).x0 {
					t.Fatalf("scale=%v observer occluders inconsistent: len=%d occ0=%+v occ1=%+v", s, occ.len(), occ.at(0), occ.at(1))
				}
			}
		}

		// Non-zero srcPadBox.X and lMin at Scale=1.1, offset=1_000_000 must align without round-trip drift.
		const s11 = float32(1.1)
		snap11, _ := (&scrollCold{offset: Point{X: 1_000_000}}).snappedPhysicalShift(s11)
		geomOff := geom
		geomOff.startMinX = 25
		geomOff.startMaxX = 105
		srcPadOff := Rect{X: 10, Y: 0, Width: vpW, Height: 40}
		mOff := computePinnedRowMetricsFromState(geomOff, rowCB, rowCB, srcPadOff, snap11, s11, -snap11)
		gotLeftPhys := float64(geomOff.startMinX)*float64(s11) + float64(mOff.nextXFL)
		wantLeftPhys := float64(srcPadOff.X) * float64(s11)
		if !mOff.active || math.Abs(gotLeftPhys-wantLeftPhys) > 1e-4 {
			t.Fatalf("non-zero lMin/srcPadBox.X physical left edge drifted: active=%v got=%v want=%v", mOff.active, gotLeftPhys, wantLeftPhys)
		}
	})

	t.Run("D4670SafetyDomainBoundsAndFailClosed", func(t *testing.T) {
		t.Parallel()
		nan32 := float32(math.NaN())
		posInf32 := float32(math.Inf(1))
		negInf32 := float32(math.Inf(-1))

		// 1. roundPinnedPhysTowardBase covers both rounding-back (positive & negative) and exact/inward passthrough.
		const baseVal = float32(0)
		// 1<<20 (1,048,576) has float32 ULP = 0.0625; +0.04 rounds up to 1,048,576.0625 > v and must step back to 1,048,576.
		if got := roundPinnedPhysTowardBase(1_048_576.04, baseVal); got != 1_048_576 {
			t.Fatalf("roundPinnedPhysTowardBase(+1048576.04, 0) = %v, want 1048576", got)
		}
		if got := roundPinnedPhysTowardBase(-1_048_576.04, baseVal); got != -1_048_576 {
			t.Fatalf("roundPinnedPhysTowardBase(-1048576.04, 0) = %v, want -1048576", got)
		}
		if got := roundPinnedPhysTowardBase(1_048_576.02, baseVal); got != 1_048_576 {
			t.Fatalf("roundPinnedPhysTowardBase(+1048576.02, 0) = %v, want 1048576", got)
		}

		// 2. clampTwoSidedPinnedPhys64 covers all 4 branches (fits, left<=half, right<=half, symmetric split).
		if l, r := clampTwoSidedPinnedPhys64(30, 40, 100); l != 30 || r != 40 {
			t.Fatalf("clampTwoSidedPinnedPhys64(fit) = (%v,%v), want (30,40)", l, r)
		}
		if l, r := clampTwoSidedPinnedPhys64(20, 90, 100); l != 20 || r != 80 {
			t.Fatalf("clampTwoSidedPinnedPhys64(left<=half) = (%v,%v), want (20,80)", l, r)
		}
		if l, r := clampTwoSidedPinnedPhys64(90, 20, 100); l != 80 || r != 20 {
			t.Fatalf("clampTwoSidedPinnedPhys64(right<=half) = (%v,%v), want (80,20)", l, r)
		}
		if l, r := clampTwoSidedPinnedPhys64(80, 90, 100); l != 50 || r != 50 {
			t.Fatalf("clampTwoSidedPinnedPhys64(both>half) = (%v,%v), want (50,50)", l, r)
		}

		// 3. Exact boundary valid cases (inclusive): scale=1e-3 / 1e3, logical=1<<21, phys=1<<22.
		geom := pinnedRowGeom{
			hasStart: true, hasEnd: true,
			startMinX: 0, startMaxX: 80, startW: 80,
			endMinX: 520, endMaxX: 600, endW: 80,
		}
		rowCB := Rect{X: 0, Y: 0, Width: 600, Height: 40}
		srcPad := Rect{X: 0, Y: 0, Width: 300, Height: 40}

		if m := computePinnedRowMetricsFromState(geom, rowCB, rowCB, srcPad, 0.1, pinnedSafeMinScale, -0.1); !m.active {
			t.Fatalf("scale=pinnedSafeMinScale (%v) should be active", pinnedSafeMinScale)
		}
		if m := computePinnedRowMetricsFromState(geom, rowCB, rowCB, srcPad, 100_000, pinnedSafeMaxScale, -100_000); !m.active {
			t.Fatalf("scale=pinnedSafeMaxScale (%v) within phys domain should be active", pinnedSafeMaxScale)
		}
		maxLog := pinnedSafeMaxLogicalCoord
		maxLogRow := Rect{X: 0, Y: 0, Width: maxLog, Height: 40}
		maxLogGeom := pinnedRowGeom{
			hasStart: true, hasEnd: true,
			startMinX: 0, startMaxX: 80, startW: 80,
			endMinX: maxLog - 80, endMaxX: maxLog, endW: 80,
		}
		if m := computePinnedRowMetricsFromState(maxLogGeom, maxLogRow, maxLogRow, srcPad, pinnedSafeMaxPhysCoord, 2, -pinnedSafeMaxPhysCoord); !m.active {
			t.Fatalf("exact logical=1<<21 & phys=1<<22 boundary should be active")
		}

		// 4. Out-of-domain and non-finite inputs fail closed (active == false).
		overLog := pinnedSafeMaxLogicalCoord + 1
		overPhys := pinnedSafeMaxPhysCoord + 1
		rightOnlyGeom := pinnedRowGeom{hasEnd: true, endMinX: 520, endMaxX: 600, endW: 80}
		badCases := []struct {
			name   string
			geom   pinnedRowGeom
			rowCB  Rect
			rowPad Rect
			srcPad Rect
			snapX  float32
			scale  float32
			baseXF float32
		}{
			{"ScaleBelowMin", geom, rowCB, rowCB, srcPad, 0, math.Nextafter32(pinnedSafeMinScale, 0), 0},
			{"ScaleAboveMax", geom, rowCB, rowCB, srcPad, 0, pinnedSafeMaxScale + 1, 0},
			{"Scale1e-40", geom, rowCB, rowCB, srcPad, 0, 1e-40, 0},
			{"Scale1e37", geom, rowCB, rowCB, srcPad, 0, 1e37, 0},
			{"SnapXOverPhys", geom, rowCB, rowCB, srcPad, overPhys, 1, 0},
			{"SnapXNaN", geom, rowCB, rowCB, srcPad, nan32, 1, 0},
			{"BaseXFXOverPhys", geom, rowCB, rowCB, srcPad, 0, 1, -overPhys},
			{"BaseXFXNegInf", geom, rowCB, rowCB, srcPad, 0, 1, negInf32},
			{"NoPinnedZones", pinnedRowGeom{}, rowCB, rowCB, srcPad, 0, 1, 0},
			{"RowCBOverLogical", geom, Rect{X: 0, Y: 0, Width: overLog, Height: 40}, rowCB, srcPad, 0, 1, 0},
			{"RowCBXNaN", geom, Rect{X: nan32, Width: 600, Height: 40}, rowCB, srcPad, 0, 1, 0},
			{"RowCBYInf", geom, Rect{X: 0, Y: posInf32, Width: 600, Height: 40}, rowCB, srcPad, 0, 1, 0},
			{"RowPadBoxOverLogical", geom, rowCB, Rect{X: 0, Y: overLog, Width: 600, Height: 40}, srcPad, 0, 1, 0},
			{"SrcPadBoxOverLogical", geom, rowCB, rowCB, Rect{X: 0, Y: 0, Width: overLog, Height: 40}, 0, 1, 0},
			{"LeftMinOverLogical", pinnedRowGeom{hasStart: true, startMinX: -overLog, startMaxX: 0}, rowCB, rowCB, srcPad, 0, 1, 0},
			{"LeftMaxOverLogical", pinnedRowGeom{hasStart: true, startMinX: 0, startMaxX: overLog}, rowCB, rowCB, srcPad, 0, 1, 0},
			{"RightMinOverLogical", pinnedRowGeom{hasEnd: true, endMinX: -overLog, endMaxX: 0}, rowCB, rowCB, srcPad, 0, 1, 0},
			{"RightMaxOverLogical", pinnedRowGeom{hasEnd: true, endMinX: 0, endMaxX: overLog}, rowCB, rowCB, srcPad, 0, 1, 0},
			{"InvertedLeftAfterRight", pinnedRowGeom{hasStart: true, hasEnd: true, startMinX: 0, startMaxX: 200, endMinX: 100, endMaxX: 300}, rowCB, rowCB, srcPad, 0, 1, 0},
			// Computed nextXFL > 1<<22 (s=1000, base=4_000_000, lMove=1_000_000 => nextXFL=5_000_000)
			{"NextXFLOverPhys", pinnedRowGeom{hasStart: true, startMinX: 0, startMaxX: 100}, Rect{Width: 10_000, Height: 40}, Rect{Width: 10_000, Height: 40}, srcPad, 1_000_000, 1000, 4_000_000},
			// Computed nextXFR < -(1<<22) (s=1000, base=-4_000_000, rMove=1_000_000 => nextXFR=-5_000_000)
			{"NextXFROverPhys", pinnedRowGeom{hasEnd: true, endMinX: 9900, endMaxX: 10_000}, Rect{Width: 10_000, Height: 40}, Rect{Width: 10_000, Height: 40}, srcPad, 0, 1000, -4_000_000},
			// Computed physical edges lPhysIn / lPhysOut / rPhysIn / rPhysOut > 1<<22 while inputs stay inside safety domain
			{"LeftPhysInOverPhys", pinnedRowGeom{hasStart: true, startMinX: 0, startMaxX: 5000}, Rect{Width: 10_000, Height: 40}, Rect{Width: 10_000, Height: 40}, srcPad, 0, 1000, 0},
			{"LeftPhysOutOverPhys", pinnedRowGeom{hasStart: true, startMinX: -5000, startMaxX: 0}, Rect{X: -5000, Width: 10_000, Height: 40}, Rect{X: -5000, Width: 10_000, Height: 40}, srcPad, 0, 1000, 0},
			{"RightPhysInOverPhys", pinnedRowGeom{hasEnd: true, endMinX: 5000, endMaxX: 6000}, Rect{Width: 10_000, Height: 40}, Rect{Width: 10_000, Height: 40}, srcPad, 0, 1000, 0},
			{"RightPhysOutOverPhys", rightOnlyGeom, Rect{Width: 6000, Height: 40}, Rect{Width: 6000, Height: 40}, srcPad, 0, 1000, 4_000_000},
		}
		for _, tc := range badCases {
			if m := computePinnedRowMetricsFromState(tc.geom, tc.rowCB, tc.rowPad, tc.srcPad, tc.snapX, tc.scale, tc.baseXF); m.active {
				t.Fatalf("%s: expected fail-closed inactive metrics, got %+v", tc.name, m)
			}
		}

		// 5. pinnedMaxTravel & pinnedSummaryUnprojectMargin domain guards.
		if dxL, dxR := pinnedMaxTravel(geom, rowCB, 1e-40); dxL != 0 || dxR != 0 {
			t.Fatalf("pinnedMaxTravel(1e-40) = (%v,%v), want (0,0)", dxL, dxR)
		}
		if dxL, dxR := pinnedMaxTravel(geom, Rect{Width: overLog, Height: 40}, 1); dxL != 0 || dxR != 0 {
			t.Fatalf("pinnedMaxTravel(overLog rowCB) = (%v,%v), want (0,0)", dxL, dxR)
		}
		if dxL, dxR := pinnedMaxTravel(geom, rowCB, 1.5); dxL != 440 || dxR != -440 {
			t.Fatalf("pinnedMaxTravel(safe) = (%v,%v), want (440,-440)", dxL, dxR)
		}

		sumAnc := &RenderNode{kind: kindScrollView, flags: flagMounted | flagScrollable, bounds: Rect{X: nan32, Width: posInf32}}
		sumAnc.ensureCold().scroll = &scrollCold{min: Point{X: negInf32}, max: Point{X: posInf32}}
		sumRow := &RenderNode{kind: kindPinnedRow, flags: flagMounted, parentPtr: sumAnc}
		if got := pinnedSummaryUnprojectMargin(sumRow, rowCB, 1e-40); got != 0 {
			t.Fatalf("pinnedSummaryUnprojectMargin(1e-40) = %v, want 0", got)
		}
		if got := pinnedSummaryUnprojectMargin(sumRow, Rect{X: nan32, Width: 600}, 1); !isFinite(got) || got < 0 {
			t.Fatalf("pinnedSummaryUnprojectMargin(NaN/Inf inputs) = %v, want finite >= 0", got)
		}

		// 6. pinnedTrackViewport safety guards + Paint/Canvas consumer assertions.
		vp := Rect{X: 100, Y: 0, Width: 200, Height: 40}
		shiftedM := pinnedRowMetrics{active: true, scale: 1, baseXFX: -100, nextXFL: 0}
		nonFiniteTrackVPs := []Rect{
			{X: nan32, Y: 0, Width: 0, Height: 40},
			{X: nan32, Y: 0, Width: 200, Height: 40},
			{X: 0, Y: posInf32, Width: 200, Height: 40},
			{X: 0, Y: 0, Width: 200, Height: posInf32},
		}
		for idx, badVP := range nonFiniteTrackVPs {
			if got := pinnedTrackViewport(shiftedM, pinnedZoneStart, badVP); got != (Rect{}) {
				t.Fatalf("pinnedTrackViewport(badVP[%d]=%+v) = %+v, want zero Rect{}", idx, badVP, got)
			}
		}
		if got := pinnedTrackViewport(pinnedRowMetrics{active: true, scale: 1e-40, baseXFX: -10, nextXFL: 0}, pinnedZoneStart, vp); got != (Rect{}) {
			t.Fatalf("pinnedTrackViewport(scale=1e-40) = %+v, want zero Rect{}", got)
		}
		if got := pinnedTrackViewport(pinnedRowMetrics{active: true, scale: nan32, baseXFX: -10, nextXFL: 0}, pinnedZoneStart, vp); got != (Rect{}) {
			t.Fatalf("pinnedTrackViewport(scale=NaN) = %+v, want zero Rect{}", got)
		}
		if got := pinnedTrackViewport(pinnedRowMetrics{active: true, scale: posInf32, baseXFX: -10, nextXFL: 0}, pinnedZoneStart, vp); got != (Rect{}) {
			t.Fatalf("pinnedTrackViewport(scale=+Inf) = %+v, want zero Rect{}", got)
		}
		if got := pinnedTrackViewport(pinnedRowMetrics{active: true, scale: 1, baseXFX: -overPhys, nextXFL: 0}, pinnedZoneStart, vp); got != (Rect{}) {
			t.Fatalf("pinnedTrackViewport(overPhys baseXFX) = %+v, want zero Rect{}", got)
		}
		if got := pinnedTrackViewport(pinnedRowMetrics{active: true, scale: 1, baseXFX: 0, nextXFL: overPhys}, pinnedZoneStart, vp); got != (Rect{}) {
			t.Fatalf("pinnedTrackViewport(overPhys nextXFL) = %+v, want zero Rect{}", got)
		}

		// Extreme finite wide rect whose endpoints are both finite in float32, yet x1-x0 rounds to +Inf
		// (2^128 - 0.5*2^104 -> +Inf by IEEE-754 round-to-nearest-even): all 4 projection/unprojection
		// helpers must fail closed to Rect{} without leaking +Inf.
		extremeRect := Rect{X: float32(-1.5 * math.Ldexp(1, 104)), Y: 0, Width: math.MaxFloat32, Height: 40}
		if !isFiniteBox(extremeRect) {
			t.Fatalf("precondition failed: extremeRect must be finite, got %+v", extremeRect)
		}
		if got := pinnedTrackViewport(shiftedM, pinnedZoneStart, extremeRect); got != (Rect{}) {
			t.Fatalf("pinnedTrackViewport(extremeRect) leaked non-zero/non-finite rect: %+v", got)
		}
		if got := shiftedM.projectZoneRect(pinnedZoneStart, extremeRect); got != (Rect{}) {
			t.Fatalf("projectZoneRect(extremeRect) leaked non-zero/non-finite rect: %+v", got)
		}
		if got := projectWindowRectX(extremeRect, 100, 1); got != (Rect{}) {
			t.Fatalf("projectWindowRectX(extremeRect) leaked non-zero/non-finite rect: %+v", got)
		}
		if got := projectRectToScrollLocalX(extremeRect, 0, -100, 1); got != (Rect{}) {
			t.Fatalf("projectRectToScrollLocalX(extremeRect) leaked non-zero/non-finite rect: %+v", got)
		}

		// 7. Static safety-domain alignment in pinnedGeomFitsStrictBounds and evalPinnedRowCandidate
		// ensures ScrollIntoView / Summary degrade identically to Paint / HitTest outside D4670 bounds.
		if !pinnedGeomFitsStrictBounds(maxLogGeom, maxLogRow, srcPad) {
			t.Fatal("exact 1<<21 logical boundary must pass pinnedGeomFitsStrictBounds")
		}
		if pinnedGeomFitsStrictBounds(geom, Rect{X: 0, Y: 0, Width: overLog, Height: 40}, srcPad) {
			t.Fatal("rowCB exceeding 1<<21 must fail pinnedGeomFitsStrictBounds")
		}
		if pinnedGeomFitsStrictBounds(geom, rowCB, Rect{X: 0, Y: 0, Width: overLog, Height: 40}) {
			t.Fatal("srcPadBox exceeding 1<<21 must fail pinnedGeomFitsStrictBounds")
		}
		if pinnedGeomFitsStrictBounds(pinnedRowGeom{hasStart: true, startMinX: 0, startMaxX: 80, startW: overLog}, rowCB, srcPad) {
			t.Fatal("left zone width exceeding 1<<21 must fail pinnedGeomFitsStrictBounds")
		}
		if pinnedGeomFitsStrictBounds(pinnedRowGeom{hasEnd: true, endMinX: 520, endMaxX: 600, endW: overLog}, rowCB, srcPad) {
			t.Fatal("right zone width exceeding 1<<21 must fail pinnedGeomFitsStrictBounds")
		}

		// End-to-end headless check: row exceeding 1<<21 logical width degenerates at binding time
		// (sourceID == 0), so ScrollIntoView on a center child uses raw viewport without sticky deduction.
		overRef := NewRef()
		overRoot := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: overRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("over-l").Style(NewStyle().Width(80).Height(40).Background(ColorSurface).Build()),
				Div().ID("over-c").Style(NewStyle().Width(100).Height(40).Build()),
				Div().Style(NewStyle().Width(2_200_000).Height(40).Build()),
				Div().ID("over-r").Style(NewStyle().Width(80).Height(40).Background(ColorSurface).Build()),
			).ID("over-row").Style(NewStyle().Width(2_200_260).Height(40).Build()),
		}).ID("over-sv").Ref(overRef).Style(NewStyle().Width(320).Height(80).Build())
		hcOver := newPinnedHeadless(t, overRoot, 320, 80, 1)
		assertPinnedVerifyOK(t, hcOver, "over-domain-degenerated-binding")
		overTree := hcOver.win.pipeline.tree
		overRow := mustFindPinnedNode(t, overTree, "over-row")
		if isPinnedRowActive(overRow) {
			t.Fatalf("over-domain row must degenerate at binding time, got sourceID=%d", overRow.pinnedRowCold().sourceID)
		}
		overSV := mustFindPinnedNode(t, overTree, "over-sv")
		overCenter := mustFindPinnedNode(t, overTree, "over-c")
		overSV.scrollCold().offset.X = 200
		if rules := collectPinnedRevealRules(overCenter, nil); rules.count != 0 {
			t.Fatalf("degenerated over-domain row must emit 0 reveal rules, got %d", rules.count)
		}
		// Without sticky left deduction (leftW=80), revealing over-c at X=80 needs offset=80 (not 0).
		overSC := overSV.scrollCold()
		if gotOff := computeScrollIntoNodeOffset(overTree, overSV, overSC, overCenter, overSC.offset, overSC.min, overSC.max); gotOff.X != 80 {
			t.Fatalf("ScrollIntoView on degenerated over-domain center = %v, want 80 (no sticky deduction)", gotOff.X)
		}

		// Out-of-domain scale and rowPadBox exceeding 1<<21 (with safe rowCB via padding) must also fail candidate eval.
		safeRef := NewRef()
		padRoot := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: safeRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().Style(NewStyle().Width(80).Height(40).Background(ColorSurface).Build()),
				Div().Style(NewStyle().Width(400).Height(40).Build()),
				Div().Style(NewStyle().Width(80).Height(40).Background(ColorSurface).Build()),
			).ID("cand-row").Style(NewStyle().Width(560).Height(40).Build()),
		}).ID("cand-sv").Ref(safeRef).Style(NewStyle().Width(320).Height(80).Build())
		hcCand := newPinnedHeadless(t, padRoot, 320, 80, 1)
		candPipe := hcCand.win.pipeline
		candRow := mustFindPinnedNode(t, candPipe.tree, "cand-row")
		if sid, _ := candPipe.evalPinnedRowCandidate(candRow, 1e-4, false); sid != 0 {
			t.Fatalf("evalPinnedRowCandidate(scale=1e-4) = %d, want 0", sid)
		}
		// Simulate rowPadBox > 1<<21 while rowCB <= 1<<21 via padding on a synthetic layout box.
		candRow.bounds = Rect{X: 0, Y: 0, Width: pinnedSafeMaxLogicalCoord + 20, Height: 40}
		if sid, _ := candPipe.evalPinnedRowCandidate(candRow, 1, false); sid != 0 {
			t.Fatalf("evalPinnedRowCandidate(over-domain rowPadBox) = %d, want 0", sid)
		}

		// Consumer-level Paint & Canvas check: non-finite childViewport degrades to
		// uncropped Rect{} so valid pinned track children still paint and pass canvas check with 0 non-finite quads.
		scrollRef := NewRef()
		ctrl := NewScrollController()
		cvTick := NewState(0)
		cvComp := NewComputed(func(rc ReadContext) int { return cvTick.Get(rc) })
		canvasPainted := 0
		pinBg := NewStyle().Width(80).Height(40).Background(RGB(0x224466)).Build()
		midBg := NewStyle().Width(200).Height(40).Background(RGB(0xdddddd)).Build()
		consumerRoot := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: ctrl,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Canvas(func(p *Painter) {
					_ = cvComp.Get(p)
					canvasPainted++
					p.FillRect(0, 0, 60, 20, RGB(0x3388ee))
				}).ID("pin-cv").Style(NewStyle().Width(80).Height(40).Build()),
				Div().Style(midBg),
				Div().Style(midBg),
				Div().Style(pinBg),
			).ID("consumer-row").Style(NewStyle().Width(560).Height(40).Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(320).Height(80).Build())

		hc := newPinnedHeadless(t, consumerRoot, 320, 80, 1)
		tree := hc.win.pipeline.tree
		pipe := hc.win.pipeline
		hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 120, ScrollOptions{}) })
		hc.Frame()
		rowNode := mustFindPinnedNode(t, tree, "consumer-row")
		for idx, badVP := range []Rect{
			{X: 0, Y: posInf32, Width: 320, Height: 40},
			{X: nan32, Y: 0, Width: 320, Height: 40},
		} {
			cvTick.Set(idx + 1)
			if !pipe.walkPinnedRowCanvasCheck(rowNode, 1, badVP, 1, newPhysEffectState(Rect{Width: 320, Height: 80}, 1)) {
				t.Fatalf("walkPinnedRowCanvasCheck spuriously culled pinned Canvas under badVP=%+v", badVP)
			}
			sc := &scene.Scene{}
			sc.Reset(320, 80, scene.Color{})
			sc.SetTransform(scene.Transform{Scale: 1})
			sc.PushClip(scene.Rect{W: 320, H: 80})
			sc.SetTransform(scene.Transform{Scale: 1, X: -120})
			var tx presentRestartState
			beforeCV := canvasPainted
			pipe.paintPinnedRowTx(sc, rowNode, hc.app.Theme(), 1, badVP, 1, &tx, false)
			if canvasPainted <= beforeCV {
				t.Fatalf("paintPinnedRowTx spuriously culled pinned Canvas under badVP=%+v", badVP)
			}
			if len(sc.Quads) == 0 {
				t.Fatalf("paintPinnedRowTx produced 0 quads under badVP=%+v", badVP)
			}
			for qi, q := range sc.Quads {
				b := Rect{X: q.Bounds.X, Y: q.Bounds.Y, Width: q.Bounds.W, Height: q.Bounds.H}
				if !isFiniteBox(b) {
					t.Fatalf("paintPinnedRowTx leaked non-finite quad[%d]=%+v under badVP=%+v", qi, q.Bounds, badVP)
				}
			}
		}
	})

	t.Run("Scale150QuantizedBorderAndPaddingSeamAlignment", func(t *testing.T) {
		t.Parallel()
		// ADR-137 Stage 2A-1 (Q5=A) quantizes 1px border at Scale=1.5 to 1 phys px (0.6667 logical px).
		// Both single-sided and two-sided PinnedRows with 1px border + even/odd padding inside a
		// 1px-bordered ScrollView must stay active (no silent degradation), align flush with laid-out
		// children, pass ScrollIntoView and dynamic DPI switches, and satisfy incremental Oracle.
		const scale = float32(1.5)
		wantQuantBorder := float32(1.0) / scale

		type modeCase struct {
			name       string
			startCount int
			endCount   int
		}
		modes := []modeCase{
			{name: "StartOnly", startCount: 1, endCount: 0},
			{name: "EndOnly", startCount: 0, endCount: 1},
			{name: "BothSides", startCount: 1, endCount: 1},
		}
		paddings := []float32{0, 4, 5, 7, 8}

		pinStyle := NewStyle().Width(70).Height(40).Shrink(0).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(200).Height(40).Shrink(0).Background(ColorBackground).Build()
		svStyle := NewStyle().Width(360).Height(100).Border(1, ColorBorder).Build()

		for _, mc := range modes {
			for _, pad := range paddings {
				scrollRef := NewRef()
				ctrl := NewScrollController()
				rowSB := NewStyle().Width(540).Height(60).Border(1, ColorBorder)
				if pad > 0 {
					rowSB = rowSB.Padding(pad)
				}
				// Make children fill the row's exact inner content width so both start and end
				// pinned edges sit flush against rowCB boundaries.
				midFill := NewStyle().Height(40).Grow(1).Background(ColorBackground).Build()
				root := ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: ctrl,
					Child: PinnedRow(
						PinnedRowSpec{
							ScrollSource: scrollRef,
							StartCount:   mc.startCount,
							EndCount:     mc.endCount,
							PinSurface:   ColorSurface,
							PinShadow:    true,
						},
						Div().ID("q-start").Style(pinStyle),
						Div().ID("q-mid0").Style(midStyle),
						Div().ID("q-mid1").Style(midFill),
						Div().ID("q-end").Style(pinStyle),
					).ID("q-row").Style(rowSB.Build()),
				}).ID("q-sv").Ref(scrollRef).Style(svStyle)

				hc := newPinnedHeadless(t, root, 360, 100, scale)
				assertPinnedVerifyOK(t, hc, "scale150-quant-border-init")
				tree := hc.win.pipeline.tree
				sv := mustFindPinnedNode(t, tree, "q-sv")
				row := mustFindPinnedNode(t, tree, "q-row")
				startNode := mustFindPinnedNode(t, tree, "q-start")
				endNode := mustFindPinnedNode(t, tree, "q-end")

				if !isPinnedRowActive(row) {
					t.Fatalf("mode=%s pad=%v: PinnedRow silently degraded at Scale=1.5 with 1px border (rowCB=%+v srcPad=%+v geom=%+v)",
						mc.name, pad, rowContentBox(tree, row, scale), nodePaddingBox(tree, sv, scale), computePinnedRowGeom(row, mc.startCount, mc.endCount, dirRow))
				}
				srcPad := nodePaddingBox(tree, sv, scale)
				rowCB := rowContentBox(tree, row, scale)
				// Quantized ScrollView left border is 1/1.5 (0.6667), matching row.bounds.X flush (never raw 1.0).
				if absFloat32(srcPad.X-wantQuantBorder) > 1e-4 || srcPad.X != row.bounds.X {
					t.Fatalf("mode=%s pad=%v: srcPad.X=%v row.bounds.X=%v, want quantized border %v",
						mc.name, pad, srcPad.X, row.bounds.X, wantQuantBorder)
				}
				// Start/End children must align flush with rowCB (no gap or out-of-bounds mismatch).
				if mc.startCount > 0 && startNode.bounds.X != rowCB.X {
					t.Fatalf("mode=%s pad=%v: start child X=%v != rowCB.X=%v", mc.name, pad, startNode.bounds.X, rowCB.X)
				}
				if mc.endCount > 0 {
					endRight := endNode.bounds.X + endNode.bounds.Width
					cbRight := rowCB.X + rowCB.Width
					if endRight != cbRight {
						t.Fatalf("mode=%s pad=%v: end child right=%v != rowCB right=%v", mc.name, pad, endRight, cbRight)
					}
				}

				// Scroll mid-way so pinned zones actively stick, verify window edges sit flush with srcPadBox.
				hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 90, ScrollOptions{}) })
				hc.Frame()
				assertPinnedVerifyOK(t, hc, "scale150-quant-border-scrolled")
				if mc.startCount > 0 {
					lb, ok := nodeWindowBounds(tree, startNode)
					if !ok || absFloat32(lb.X-srcPad.X) > 1e-4 {
						t.Fatalf("mode=%s pad=%v: stuck start left edge=%v drifted from srcPad.X=%v (ok=%v)",
							mc.name, pad, lb.X, srcPad.X, ok)
					}
				}
				if mc.endCount > 0 {
					rb, ok := nodeWindowBounds(tree, endNode)
					wantRight := srcPad.X + srcPad.Width
					if !ok || absFloat32((rb.X+rb.Width)-wantRight) > 1e-4 {
						t.Fatalf("mode=%s pad=%v: stuck end right edge=%v drifted from srcPad right=%v (ok=%v)",
							mc.name, pad, rb.X+rb.Width, wantRight, ok)
					}
				}

				// ScrollIntoView fixed-point consistency with quantized ScrollView border.
				midNode := mustFindPinnedNode(t, tree, "q-mid0")
				sc := sv.scrollCold()
				rev1 := computeScrollIntoNodeOffset(tree, sv, sc, midNode, sc.offset, sc.min, sc.max)
				sc.offset = rev1
				rev2 := computeScrollIntoNodeOffset(tree, sv, sc, midNode, sc.offset, sc.min, sc.max)
				if rev2.X != rev1.X {
					t.Fatalf("mode=%s pad=%v: ScrollIntoView not fixed point: 1st=%v 2nd=%v", mc.name, pad, rev1.X, rev2.X)
				}
			}
		}

		// Dynamic DPI transition 1.0 -> 1.5 with 1px border + 5px padding must stay active and Oracle-clean.
		dynRef := NewRef()
		dynRoot := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: dynRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("dyn-l").Style(pinStyle),
				Div().Style(midStyle),
				Div().Style(NewStyle().Height(40).Grow(1).Build()),
				Div().ID("dyn-r").Style(pinStyle),
			).ID("dyn-row").Style(NewStyle().Width(540).Height(60).Border(1, ColorBorder).Padding(5).Build()),
		}).ID("dyn-sv").Ref(dynRef).Style(svStyle)
		hcDyn := newPinnedHeadless(t, dynRoot, 360, 100, 1.0)
		assertPinnedVerifyOK(t, hcDyn, "scale100-before-150")
		hcDyn.Resize(360, 100, scale)
		hcDyn.Frame()
		assertPinnedVerifyOK(t, hcDyn, "scale150-after-resize")
		dynTree := hcDyn.win.pipeline.tree
		dynRow := mustFindPinnedNode(t, dynTree, "dyn-row")
		if !isPinnedRowActive(dynRow) {
			t.Fatal("PinnedRow deactivated after dynamic 1.0 -> 1.5 resize with 1px border + 5px padding")
		}
		// Exercise layout-backed non-phys fallback (out-of-domain bounds on bordered+padded node)
		// and nil-tree / invalidLayoutID style fallback in nodeLayoutInsetBox.
		savedBounds := dynRow.bounds
		dynRow.bounds = Rect{X: 0, Y: 0, Width: pinnedSafeMaxLogicalCoord + 20, Height: 60}
		fbPad := nodePaddingBox(dynTree, dynRow, scale)
		fbCB := rowContentBox(dynTree, dynRow, scale)
		if !(fbPad.X > 0 && fbCB.X > fbPad.X) {
			t.Fatalf("out-of-domain layout fallback inset invalid: pad=%+v cb=%+v", fbPad, fbCB)
		}
		dynRow.bounds = savedBounds
		if stylePad := nodePaddingBox(nil, dynRow, scale); stylePad.X != dynRow.bounds.X+1 {
			t.Fatalf("nil-tree fallback nodePaddingBox.X = %v, want %v", stylePad.X, dynRow.bounds.X+1)
		}
		if styleCB := rowContentBox(nil, dynRow, scale); styleCB.X != dynRow.bounds.X+6 {
			t.Fatalf("nil-tree fallback rowContentBox.X = %v, want %v", styleCB.X, dynRow.bounds.X+6)
		}

		// P1-3: explicit scale parameter must govern quantization even when tree.presentedScale == 0.
		savedScale := dynTree.presentedScale
		dynTree.presentedScale = 0
		dynSV := mustFindPinnedNode(t, dynTree, "dyn-sv")
		if got := nodePaddingBox(dynTree, dynSV, scale); absFloat32(got.X-wantQuantBorder) > 1e-4 {
			t.Fatalf("explicit scale=1.5 with tree.presentedScale=0 gave srcPad.X=%v, want %v", got.X, wantQuantBorder)
		}
		if got := rowContentBox(dynTree, dynRow, scale); got.X != mustFindPinnedNode(t, dynTree, "dyn-l").bounds.X {
			t.Fatalf("explicit scale=1.5 with tree.presentedScale=0 gave rowCB.X=%v, want %v", got.X, mustFindPinnedNode(t, dynTree, "dyn-l").bounds.X)
		}
		dynTree.presentedScale = savedScale

		// P1-1 + P1-2 + P2 expanded fractional-DPI matrix: non-distributive cumulative rounding,
		// borderless padded rows, MarginLeft, and x0+w<x1 1-ULP spanCovering across {1.1, 1.25, 1.3, 1.5}.
		type seamCase struct {
			name      string
			scale     float32
			svWidth   float32
			svBorder  float32
			svPad     float32
			rowWidth  float32
			rowBorder float32
			rowPad    float32
			rowMargin float32
		}
		seamCases := []seamCase{
			{name: "1.5x_SVPad5_RowB1Pad4", scale: 1.5, svWidth: 360, svPad: 5, rowWidth: 540, rowBorder: 1, rowPad: 4},
			{name: "1.3x_SVB1_RowB1Pad5", scale: 1.3, svWidth: 360, svBorder: 1, rowWidth: 540, rowBorder: 1, rowPad: 5},
			{name: "1.5x_Margin4_RowB1Pad5", scale: 1.5, svWidth: 360, rowWidth: 540, rowBorder: 1, rowPad: 5, rowMargin: 4},
			{name: "1.5x_Borderless_SVPad3_RowPad4", scale: 1.5, svWidth: 360, svPad: 3, rowWidth: 540, rowPad: 4},
			{name: "1.1x_Borderless_SVPad100_RowPad1", scale: 1.1, svWidth: 460, svPad: 100, rowWidth: 540, rowPad: 1},
			{name: "1.25x_SVB1_RowB1Pad5", scale: 1.25, svWidth: 360, svBorder: 1, rowWidth: 540, rowBorder: 1, rowPad: 5},
			{name: "1.1x_SVB1_RowB1Pad5", scale: 1.1, svWidth: 360, svBorder: 1, rowWidth: 540, rowBorder: 1, rowPad: 5},
		}
		for _, scase := range seamCases {
			ref := NewRef()
			ctrl := NewScrollController()
			svSB := NewStyle().Width(scase.svWidth).Height(100)
			if scase.svBorder > 0 {
				svSB = svSB.Border(scase.svBorder, ColorBorder)
			}
			if scase.svPad > 0 {
				svSB = svSB.Padding(scase.svPad)
			}
			rowSB := NewStyle().Width(scase.rowWidth).Height(60)
			if scase.rowBorder > 0 {
				rowSB = rowSB.Border(scase.rowBorder, ColorBorder)
			}
			if scase.rowPad > 0 {
				rowSB = rowSB.Padding(scase.rowPad)
			}
			if scase.rowMargin > 0 {
				rowSB = rowSB.MarginLeft(scase.rowMargin)
			}
			el := ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: ctrl,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: ref, StartCount: 1, EndCount: 1, PinSurface: ColorSurface, PinShadow: true},
					Div().ID("m-l").Style(pinStyle),
					Div().ID("m-c").Style(NewStyle().Height(40).Grow(1).Background(ColorBackground).Build()),
					Div().ID("m-r").Style(pinStyle),
				).ID("m-row").Style(rowSB.Build()),
			}).ID("m-sv").Ref(ref).Style(svSB.Build())

			hcCase := newPinnedHeadless(t, el, scase.svWidth, 100, scase.scale)
			assertPinnedVerifyOK(t, hcCase, scase.name+"-init")
			tr := hcCase.win.pipeline.tree
			svN := mustFindPinnedNode(t, tr, "m-sv")
			rowN := mustFindPinnedNode(t, tr, "m-row")
			lN := mustFindPinnedNode(t, tr, "m-l")
			rN := mustFindPinnedNode(t, tr, "m-r")
			if !isPinnedRowActive(rowN) {
				t.Fatalf("%s: PinnedRow inactive (rowCB=%+v srcPad=%+v l=%+v r=%+v)",
					scase.name, rowContentBox(tr, rowN, scase.scale), nodePaddingBox(tr, svN, scase.scale), lN.bounds, rN.bounds)
			}
			cb := rowContentBox(tr, rowN, scase.scale)
			if lN.bounds.X != cb.X {
				t.Fatalf("%s: start.X=%v != rowCB.X=%v", scase.name, lN.bounds.X, cb.X)
			}
			if rEnd, cbEnd := rN.bounds.X+rN.bounds.Width, cb.X+cb.Width; rEnd > cbEnd || cbEnd-rEnd > ulp32(cbEnd) {
				t.Fatalf("%s: end right=%v misaligned with rowCB right=%v (ulp=%v)", scase.name, rEnd, cbEnd, ulp32(cbEnd))
			}
			scrollX := scase.svPad + scase.rowMargin + 40
			hcCase.Run(func(any) { ctrl.ScrollToX(tr.baseCx(), scrollX, ScrollOptions{}) })
			hcCase.Frame()
			assertPinnedVerifyOK(t, hcCase, scase.name+"-scrolled")
			srcP := nodePaddingBox(tr, svN, scase.scale)
			if lb, ok := nodeWindowBounds(tr, lN); !ok || absFloat32(lb.X-srcP.X) > 1e-3 {
				t.Fatalf("%s: scrolled left=%v drifted from srcPad.X=%v (ok=%v)", scase.name, lb.X, srcP.X, ok)
			}
			if rb, ok := nodeWindowBounds(tr, rN); !ok || absFloat32((rb.X+rb.Width)-(srcP.X+srcP.Width)) > 1e-3 {
				t.Fatalf("%s: scrolled right=%v drifted from srcPad right=%v (ok=%v)", scase.name, rb.X+rb.Width, srcP.X+srcP.Width, ok)
			}
		}

		// P2-1: split LargeCoord_100000_Scale200_PB1 into an in-domain phys-grid case
		// (origin=20000, scale=200, pb.Left=1 -> 4e6 <= pinnedSafeMaxPhysCoord) and an
		// explicit out-of-domain fallback case (origin=100000, scale=200 -> 2e7 > cap).
		for _, tc := range []struct {
			name         string
			origin       float32
			scale        float32
			border       float32
			pad          float32
			wantPhysPath bool
		}{
			{name: "NegOrigin_-10.5_Scale1.5", origin: -10.5, scale: 1.5, border: 1, pad: 4, wantPhysPath: true},
			{name: "NegOrigin_-10.5_Scale1.0", origin: -10.5, scale: 1.0, border: 1, pad: 4, wantPhysPath: true},
			{name: "InDomain_20000_Scale200_PB1", origin: 20000, scale: 200, border: 0.005, pad: 0, wantPhysPath: true},
			{name: "OutOfDomain_100000_Scale200_PB1", origin: 100000, scale: 200, border: 0.005, pad: 0, wantPhysPath: false},
		} {
			tr := newTreeStore(NewApp())
			tr.presentedScale = 0 // intentionally 0 to also prove explicit scale is authoritative
			lt := layout.NewTree()
			tr.layout = lt
			rowSt := layout.DefaultStyle()
			rowSt.Display = layout.DisplayFlex
			rowSt.FlexDirection = layout.FlexDirectionRow
			rowSt.Size = layout.Size[layout.Dimension]{Width: layout.Length(540), Height: layout.Length(60)}
			rowSt.Border = layout.Rect[layout.Dimension]{
				Top: layout.Length(tc.border), Right: layout.Length(tc.border),
				Bottom: layout.Length(tc.border), Left: layout.Length(tc.border),
			}
			rowSt.Padding = layout.Rect[layout.Dimension]{
				Top: layout.Length(tc.pad), Right: layout.Length(tc.pad),
				Bottom: layout.Length(tc.pad), Left: layout.Length(tc.pad),
			}
			childSt := layout.DefaultStyle()
			childSt.Size = layout.Size[layout.Dimension]{Width: layout.Length(80), Height: layout.Length(40)}
			childLID := lt.NewNode(childSt)
			rowLID := lt.NewNode(rowSt)
			lt.SetChildren(rowLID, childLID)
			avail := layout.Size[layout.AvailableSpace]{Width: layout.Definite(540), Height: layout.Definite(60)}
			opts := layout.Options{
				RoundingScale:  tc.scale,
				RoundingOrigin: layout.Point[float32]{X: tc.origin, Y: tc.origin},
			}
			if err := lt.Compute(rowLID, avail, opts); err != nil {
				t.Fatalf("%s: layout Compute failed: %v", tc.name, err)
			}
			pb, okPB := lt.PhysicalBorder(rowLID)
			if !okPB || pb.Left != 1 {
				t.Fatalf("%s: expected PhysicalBorder.Left==1, got (%+v, %v)", tc.name, pb, okPB)
			}
			rl := lt.Layout(rowLID)
			cl := lt.Layout(childLID)
			roundOrigin := float32(math.Floor(float64(tc.origin*tc.scale+0.5))) / tc.scale
			rowNode := tr.arena.alloc()
			rowNode.kind = kindPinnedRow
			rowNode.layoutID = rowLID
			rowNode.bounds = Rect{X: roundOrigin + rl.Location.X, Y: roundOrigin + rl.Location.Y, Width: rl.Size.Width, Height: rl.Size.Height}
			rowNode.declaredStyle = NewStyle().Border(tc.border, ColorBorder).Padding(tc.pad).Build()
			wantChildX := rowNode.bounds.X + cl.Location.X

			_, gotPhys := tryLayoutAnchoredInsetBox(tr, rowNode, true, tc.scale)
			if gotPhys != tc.wantPhysPath {
				t.Fatalf("%s: tryLayoutAnchoredInsetBox ok=%v, want %v", tc.name, gotPhys, tc.wantPhysPath)
			}
			gotPadBox := nodePaddingBox(tr, rowNode, tc.scale)
			gotCB := rowContentBox(tr, rowNode, tc.scale)
			if gotPadBox.X <= rowNode.bounds.X {
				t.Fatalf("%s: border swallowed by nodePaddingBox: got=%v bounds.X=%v", tc.name, gotPadBox.X, rowNode.bounds.X)
			}
			if gotCB.X != wantChildX {
				t.Fatalf("%s: rowContentBox.X=%v != laid-out child.X=%v", tc.name, gotCB.X, wantChildX)
			}
		}

		// Observer visibility with 1px-bordered ScrollView at 1.5x verifies observerPaddingBoxInWindow
		// uses quantized border (0.6667 logical px) without premature clipping or Oracle drift.
		obsRef := NewRef()
		obsCtrl := NewScrollController()
		var obsLeft, obsMid VisibilityInfo
		obsRoot := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: obsCtrl,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: obsRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("obs-l").Style(pinStyle).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) { obsLeft = info }),
				Div().ID("obs-m").Style(NewStyle().Width(260).Height(40).Shrink(0).Build()).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) { obsMid = info }),
				Div().Style(NewStyle().Width(200).Height(40).Shrink(0).Build()),
				Div().ID("obs-r").Style(pinStyle),
			).ID("obs-row").Style(NewStyle().Width(610).Height(44).Border(1, ColorBorder).Build()),
		}).ID("obs-sv").Ref(obsRef).Style(svStyle)
		hcObs := newPinnedHeadless(t, obsRoot, 360, 100, scale)
		assertPinnedVerifyOK(t, hcObs, "scale150-observer-border-init")
		if !isPinnedRowActive(mustFindPinnedNode(t, hcObs.win.pipeline.tree, "obs-row")) {
			t.Fatal("scale=1.5 1px-bordered observer row must be active")
		}
		if !obsLeft.Visible || obsLeft.Ratio < 0.99 || !obsMid.Visible {
			t.Fatalf("scale=1.5 1px-bordered observer init unexpected: left=%+v mid=%+v", obsLeft, obsMid)
		}
		hcObs.Run(func(any) { obsCtrl.ScrollToX(hcObs.win.pipeline.tree.baseCx(), 120, ScrollOptions{}) })
		hcObs.Frame()
		assertPinnedVerifyOK(t, hcObs, "scale150-observer-border-scrolled")
		if !obsLeft.Visible || obsLeft.Ratio < 0.99 {
			t.Fatalf("scale=1.5 1px-bordered stuck left observer degraded: %+v", obsLeft)
		}
	})
}

// TestPinnedRowDeepRecursionBaseTransformAndInheritedSurface verifies arbitrary-depth
// stack recursion for pinnedRowBaseTransformXWithOverride (>4 scroll ancestors) and
// resolvePinnedInheritedSurface (>16 ancestors), including overlayHost boundaries.
func TestPinnedRowDeepRecursionBaseTransformAndInheritedSurface(t *testing.T) {
	t.Parallel()

	t.Run("SixNonZeroHorizontalScrollAncestors", func(t *testing.T) {
		t.Parallel()
		const s = float32(1.5)
		tree := newTreeStore(NewApp())
		tree.presentedScale = s

		// Place an outer scroll above an overlayHost to ensure recursion stops at overlayHost.
		aboveOv := tree.arena.alloc()
		aboveOv.kind = kindScrollView
		aboveOv.flags = flagMounted | flagScrollable
		aboveOv.ensureCold().scroll = &scrollCold{offset: Point{X: 999}}

		ovHost := tree.arena.alloc()
		ovHost.kind = kindOverlay
		ovHost.flags = flagMounted
		ovHost.parentPtr = aboveOv

		// Build 6 non-zero horizontal scroll ancestors + 1 zero-offset scroll + 1 plain wrapper.
		offsets := []float32{11, 23, 0, 37, 41, 53, 67}
		parent := ovHost
		var wantXF float32
		var overrideNode *RenderNode
		for idx, off := range offsets {
			sv := tree.arena.alloc()
			sv.kind = kindScrollView
			sv.flags = flagMounted | flagScrollable
			sv.parentPtr = parent
			sv.ensureCold().scroll = &scrollCold{offset: Point{X: off}}
			if off != 0 {
				wantXF -= float32(math.Round(float64(off) * float64(s)))
			}
			if idx == 4 {
				overrideNode = sv
				wrap := tree.arena.alloc()
				wrap.kind = kindDiv
				wrap.flags = flagMounted
				wrap.parentPtr = sv
				parent = wrap
				continue
			}
			parent = sv
		}

		row := tree.arena.alloc()
		row.kind = kindPinnedRow
		row.flags = flagMounted
		row.parentPtr = parent

		if got := pinnedRowBaseTransformX(tree, row, s); got != wantXF {
			t.Fatalf("6 non-zero scroll ancestors baseTransformX = %v, want %v", got, wantXF)
		}
		wantOverride := wantXF + float32(math.Round(float64(41)*float64(s))) - float32(math.Round(float64(100)*float64(s)))
		if got := pinnedRowBaseTransformXWithOverride(tree, row, s, overrideNode.id, 100); got != wantOverride {
			t.Fatalf("6 non-zero scroll ancestors override baseTransformX = %v, want %v", got, wantOverride)
		}
	})

	t.Run("TwentyAncestorLayersInheritedSurface", func(t *testing.T) {
		t.Parallel()
		tree := newTreeStore(NewApp())
		light := LightTheme()
		dark := DarkTheme()

		// Above overlayHost: red background that must NOT leak across overlay boundary.
		aboveOv := tree.arena.alloc()
		aboveOv.kind = kindDiv
		aboveOv.flags = flagMounted
		aboveOv.declaredStyle = NewStyle().Background(RGB(0xff0000)).Build()

		ovHost := tree.arena.alloc()
		ovHost.kind = kindOverlay
		ovHost.flags = flagMounted
		ovHost.parentPtr = aboveOv

		// 20 layers (> old ancBuf[16] cap): layer 3 sets opaque dark surface via themeOverride,
		// layer 17 overlays translucent blue, all others transparent or nil style.
		translucentBlue := RGBA(0x204080, 0.5)
		parent := ovHost
		for depth := range 20 {
			n := tree.arena.alloc()
			n.kind = kindDiv
			n.flags = flagMounted
			n.parentPtr = parent
			switch depth {
			case 3:
				n.ensureCold().theme = &themeScopeCold{override: dark}
				n.declaredStyle = NewStyle().Background(ColorSurface).Build()
			case 17:
				n.declaredStyle = NewStyle().Background(translucentBlue).Build()
			case 19:
				n.kind = kindPinnedRow
			}
			parent = n
		}

		got := resolvePinnedInheritedSurface(parent, light)
		wantBase := ColorSurface.Resolve(dark)
		want := blendColorOver(translucentBlue.Resolve(dark), wantBase)
		want.A = 1
		if math.Abs(float64(got.R-want.R)) > 1e-5 ||
			math.Abs(float64(got.G-want.G)) > 1e-5 ||
			math.Abs(float64(got.B-want.B)) > 1e-5 ||
			got.A != 1 {
			t.Fatalf("20-layer resolvePinnedInheritedSurface = %+v, want %+v", got, want)
		}
	})
}

// T13b: Exhaustive single-operand truth table for shouldSyncMainPinnedRows + 100-column wide O(1) index dispatch.
func TestPinnedRowSyncGateAndWide100ColsO1(t *testing.T) {
	t.Parallel()

	// 1. Exhaustive truth table for shouldSyncMainPinnedRows.
	for _, cnt := range []int{0, 1, 5} {
		for mask := range 128 {
			force := mask&1 != 0
			phase1 := mask&2 != 0
			recov := mask&4 != 0
			layoutRan := mask&8 != 0
			vpChg := mask&16 != 0
			pendingBind := mask&32 != 0
			effChg := mask&64 != 0
			got := shouldSyncMainPinnedRows(cnt, force, phase1, recov, layoutRan, vpChg, pendingBind, effChg)
			want := cnt > 0 && mask != 0
			if got != want {
				t.Fatalf("shouldSyncMainPinnedRows(cnt=%d, mask=%07b) = %v, want %v", cnt, mask, got, want)
			}
		}
	}

	// 2. Wide 100-pinned-column row (50 start + 2 center + 50 end = 102 cols) verifying O(1) pinnedChildZoneAt + Oracle.
	scrollRef := NewRef()
	cols := make([]Element, 102)
	pinStyle := NewStyle().Width(10).Height(32).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(300).Height(32).Background(ColorBackground).Build()
	for i := range cols {
		if i < 50 || i >= 52 {
			cols[i] = Div().Style(pinStyle)
		} else {
			cols[i] = Div().Style(midStyle)
		}
	}
	// 50*10 + 50*10 + 80 = 1080 -> viewport 1200 activates two-sided pinning, row width 1600 overflows horizontally.
	root := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisHorizontal,
		Child: PinnedRow(
			PinnedRowSpec{ScrollSource: scrollRef, StartCount: 50, EndCount: 50, PinSurface: ColorSurface, PinShadow: true},
			cols...,
		).ID("wide-row").Style(NewStyle().Width(1600).Height(32).Build()),
	}).Ref(scrollRef).Style(NewStyle().Width(1200).Height(60).Build())

	hc := newPinnedHeadless(t, root, 1200, 60, 1)
	hc.SendWheel(corebridge.WheelInput{PositionX: 600, PositionY: 16, DeltaX: 200})
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "wide-100-cols")

	row := mustFindPinnedNode(t, hc.win.pipeline.tree, "wide-row")
	if !isPinnedRowActive(row) {
		t.Fatal("wide 100-pinned-col row should be active")
	}
	geom := row.pinnedRowCold().geom
	for idx := range 102 {
		got := pinnedChildZoneAt(geom, idx)
		want := pinnedZoneCenter
		if idx < 50 {
			want = pinnedZoneStart
		} else if idx >= 52 {
			want = pinnedZoneEnd
		}
		if got != want {
			t.Fatalf("pinnedChildZoneAt(%d) = %v, want %v", idx, got, want)
		}
	}
	_ = math.MaxInt
	_ = scene.Quad{}
}

// T14: Incremental Oracle matrix — style-only root keeping n.cold != nil, plus
// direct mismatch-branch unit coverage of comparePinnedRowIDs, compareNodePinnedRow,
// comparePinnedPrevProjection, and comparePinnedRowHitProjections.
func TestPinnedRowIncrementalOracleMatrix(t *testing.T) {
	t.Parallel()

	t.Run("StyleOnlyRootWithColdAndMutations", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		mode := NewState(0)
		s1 := NewStyle().Width(400).Height(120).Build()
		s2 := NewStyle().Padding(4).Background(ColorBackground).Build()
		s2Alt := NewStyle().Padding(8).Background(ColorSurface).Build()
		pinStyle := NewStyle().Width(70).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()

		root := Func(func(cx *Cx) Element {
			m := mode.Get(cx)
			extra := s2
			if m%2 == 1 {
				extra = s2Alt
			}
			return Div().ID("root").Style(s1, extra).Child(
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{
							ScrollSource: scrollRef,
							StartCount:   1,
							EndCount:     1,
							PinSurface:   ColorSurface,
							PinShadow:    m%2 == 0,
						},
						Div().ID("l").Style(pinStyle).Child(
							Func(func(*Cx) Element {
								return Div().ID("l-deep-wrap").Style(NewStyle().Width(40).Height(24).Build()).Child(
									Div().ID("l-deep-leaf").Style(NewStyle().Width(20).Height(16).Background(RGB(0x2266aa)).Build()),
								)
							}),
						),
						Div().ID("c0").Style(midStyle),
						Div().ID("c1").Style(midStyle),
						Div().ID("r").Style(pinStyle),
					).ID("row").Style(NewStyle().Width(540).Height(40).Build()),
				}).ID("sv").Ref(scrollRef).Style(NewStyle().Width(380).Height(80).Build()),
			)
		})

		hc := newPinnedHeadless(t, root, 400, 120, 1.5)
		assertPinnedVerifyOK(t, hc, "style-root-init")
		rootNode := mustFindPinnedNode(t, hc.win.pipeline.tree, "root")
		if rootNode.cold == nil {
			t.Fatal("expected style-only root with ID+two styles to keep n.cold != nil")
		}
		hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 30, DeltaX: 110})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "style-root-scroll")
		hc.Run(func(any) { mode.Set(1) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "style-root-mutate")
		hc.Resize(440, 140, 1.5)
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "style-root-resize")
	})

	t.Run("DirectCompareMismatchBranches", func(t *testing.T) {
		t.Parallel()
		makePair := func() (*headlessCore, *headlessCore, *treeStore, *treeStore, map[NodeID]NodeID, oracleTreeView) {
			pinStyle := NewStyle().Width(70).Height(40).Background(ColorSurface).Build()
			midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()
			build := func(scrollRef *Ref) Element {
				return ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{
							ScrollSource: scrollRef,
							StartCount:   1,
							EndCount:     1,
							PinSurface:   ColorSurface,
							PinShadow:    true,
						},
						Div().ID("l").Style(pinStyle).Child(
							Func(func(*Cx) Element {
								return Div().ID("l-deep-wrap").Style(NewStyle().Width(40).Height(24).Build()).Child(
									Div().ID("l-deep-leaf").Style(NewStyle().Width(20).Height(16).Background(RGB(0x2266aa)).Build()),
								)
							}),
						),
						Div().ID("c0").Style(midStyle),
						Div().ID("c1").Style(midStyle),
						Div().ID("r").Style(pinStyle),
					).ID("row").Style(NewStyle().Width(540).Height(40).Build()),
				}).ID("sv").Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())
			}
			hcA := newPinnedHeadless(t, build(NewRef()), 360, 80, 1)
			hcB := newPinnedHeadless(t, build(NewRef()), 360, 80, 1)
			hcA.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 90})
			hcA.Frame()
			hcB.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 90})
			hcB.Frame()
			tA, tB := hcA.win.pipeline.tree, hcB.win.pipeline.tree
			mustFindPinnedNode(t, tB, "row").pinnedRowCold().scrollSource = mustFindPinnedNode(t, tA, "row").pinnedRowCold().scrollSource
			mv := collectOracleTreeView(tA)
			rv := collectOracleTreeView(tB)
			mainToRef := make(map[NodeID]NodeID, len(mv.order))
			for _, path := range mv.order {
				mainToRef[mv.entries[path].node.id] = rv.entries[path].node.id
			}
			return hcA, hcB, tA, tB, mainToRef, mv
		}
		expectErr := func(label string, err error, substr string) {
			t.Helper()
			if err == nil || !strings.Contains(err.Error(), substr) {
				t.Fatalf("%s: err=%v, want substring %q", label, err, substr)
			}
		}

		// 1. comparePinnedRowIDs branches
		_, _, tA, tB, mainToRef, mv := makePair()
		if err := comparePinnedRowIDs(tA, tB, mv, mainToRef); err != nil {
			t.Fatalf("clean comparePinnedRowIDs failed: %v", err)
		}
		origMainIDs := append([]NodeID(nil), tA.pinnedRowIDs...)
		origRefIDs := append([]NodeID(nil), tB.pinnedRowIDs...)
		rowA := mustFindPinnedNode(t, tA, "row")
		rowB := mustFindPinnedNode(t, tB, "row")
		divA := mustFindPinnedNode(t, tA, "l")
		divB := mustFindPinnedNode(t, tB, "l")

		// len mismatch
		tA.pinnedRowIDs = nil
		expectErr("len", comparePinnedRowIDs(tA, tB, mv, mainToRef), "pinnedRowIDs len")
		// invalid main ID (wrong kind)
		tA.pinnedRowIDs = []NodeID{divA.id}
		expectErr("invalid-main", comparePinnedRowIDs(tA, tB, mv, mainToRef), "invalid live PinnedRow")
		// main ID missing from mainToRef
		tA.pinnedRowIDs = []NodeID{rowA.id}
		delete(mainToRef, rowA.id)
		expectErr("main-unmapped", comparePinnedRowIDs(tA, tB, mv, mainToRef), "not present in live tree")
		mainToRef[rowA.id] = rowB.id
		// duplicate main mapped ID
		tA.pinnedRowIDs = []NodeID{rowA.id, rowA.id}
		tB.pinnedRowIDs = []NodeID{rowB.id, rowB.id}
		expectErr("dup-main", comparePinnedRowIDs(tA, tB, mv, mainToRef), "duplicate main=")
		// invalid ref ID (wrong kind)
		tA.pinnedRowIDs = origMainIDs
		tB.pinnedRowIDs = []NodeID{divB.id}
		expectErr("invalid-ref", comparePinnedRowIDs(tA, tB, mv, mainToRef), "invalid live PinnedRow")
		// duplicate ref ID (with 2 distinct valid main rows mapped to same ref? No, need 2 distinct mapped main IDs and duplicate ref ID)
		// Make divA temporarily kindPinnedRow so mainMapped has 2 entries while ref has duplicate rowB.
		divA.kind = kindPinnedRow
		tA.pinnedRowIDs = []NodeID{rowA.id, divA.id}
		tB.pinnedRowIDs = []NodeID{rowB.id, rowB.id}
		expectErr("dup-ref", comparePinnedRowIDs(tA, tB, mv, mainToRef), "duplicate ref=")
		// ref missing from main mapping
		divB.kind = kindPinnedRow
		tA.pinnedRowIDs = []NodeID{rowA.id}
		tB.pinnedRowIDs = []NodeID{divB.id}
		expectErr("ref-missing-main", comparePinnedRowIDs(tA, tB, mv, mainToRef), "missing from main mapping")
		// live completeness mismatch (0 tracked vs 1 in live tree)
		divA.kind = kindDiv
		divB.kind = kindDiv
		tA.pinnedRowIDs = nil
		tB.pinnedRowIDs = nil
		expectErr("live-completeness", comparePinnedRowIDs(tA, tB, mv, mainToRef), "live completeness mismatch")
		tA.pinnedRowIDs = origMainIDs
		tB.pinnedRowIDs = origRefIDs

		// 2. compareNodePinnedRow + comparePinnedPrevProjection branches
		if err := compareNodePinnedRow("row", tA, tB, rowA, rowB, mainToRef); err != nil {
			t.Fatalf("clean compareNodePinnedRow failed: %v", err)
		}
		prA, prB := rowA.pinnedRowCold(), rowB.pinnedRowCold()
		savedPRB := *prB
		// presence mismatch
		rowB.cold.pinnedRow = nil
		expectErr("presence", compareNodePinnedRow("row", tA, tB, rowA, rowB, mainToRef), "pinnedRowCold presence")
		rowB.cold.pinnedRow = prB
		// nil both
		if err := compareNodePinnedRow("l", tA, tB, divA, divB, mainToRef); err != nil {
			t.Fatalf("both nil pinnedRowCold failed: %v", err)
		}
		// spec mismatch
		prB.pinShadow = !prB.pinShadow
		expectErr("spec", compareNodePinnedRow("row", tA, tB, rowA, rowB, mainToRef), "pinnedRowCold spec mismatch")
		*prB = savedPRB
		// sourceID mismatch
		prB.sourceID = 0
		expectErr("sourceID", compareNodePinnedRow("row", tA, tB, rowA, rowB, mainToRef), "pinnedRow.sourceID")
		*prB = savedPRB
		// geom mismatch
		prB.geom.startW += 1
		expectErr("geom", compareNodePinnedRow("row", tA, tB, rowA, rowB, mainToRef), "pinnedRowCold geom mismatch")
		*prB = savedPRB

		// prevProjection branches
		savedPrevA := prA.prevProjection
		savedPrevB := prB.prevProjection
		// flags mismatch
		prB.prevProjection.valid = !prA.prevProjection.valid
		expectErr("prev-flags", comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef), "prevProjection flags")
		// both invalid -> nil
		prA.prevProjection.valid = false
		prB.prevProjection.valid = false
		if err := comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef); err != nil {
			t.Fatalf("both invalid prevProjection failed: %v", err)
		}
		// frozen clean & mismatch
		prA.prevProjection = pinnedPrevProjection{
			valid:             true,
			hasFrozenDx:       true,
			frozenDxStart:     12,
			frozenDxEnd:       -8,
			frozenNextXFStart: 0,
			frozenNextXFEnd:   -20,
			scale:             1,
			geom:              savedPrevA.geom,
		}
		prB.prevProjection = prA.prevProjection
		if err := comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef); err != nil {
			t.Fatalf("matching frozen prevProjection failed: %v", err)
		}
		prB.prevProjection.frozenDxEnd = -9
		expectErr("prev-frozen", comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef), "prevProjection frozen mismatch")
		prB.prevProjection = prA.prevProjection
		prB.prevProjection.frozenNextXFStart = 1
		expectErr("prev-frozen-xf", comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef), "prevProjection frozen mismatch")
		// sourceID == 0 both -> nil
		prA.prevProjection = pinnedPrevProjection{valid: true, sourceID: 0}
		prB.prevProjection = pinnedPrevProjection{valid: true, sourceID: 0}
		if err := comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef); err != nil {
			t.Fatalf("zero sourceID prevProjection failed: %v", err)
		}
		// sourceID mismatch
		prA.prevProjection = savedPrevA
		prB.prevProjection = savedPrevB
		prB.prevProjection.sourceID = 0
		expectErr("prev-src", comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef), "prevProjection.sourceID")
		// state mismatch
		prB.prevProjection = savedPrevB
		prB.prevProjection.scale += 0.5
		expectErr("prev-state", comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef), "prevProjection state mismatch")
		// summaryMargin mismatch
		prB.prevProjection = savedPrevB
		prB.prevProjection.summaryMargin += 1
		expectErr("prev-summary-margin", comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef), "prevProjection state mismatch")
		// ancestorLen mismatch
		prB.prevProjection = savedPrevB
		prB.prevProjection.appendAncestor(divB.id)
		expectErr("prev-anclen", comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef), "prevProjection ancestorLen")
		// ancestor mapped ID mismatch
		prA.prevProjection = savedPrevA
		prB.prevProjection = savedPrevB
		prA.prevProjection.appendAncestor(divA.id)
		prB.prevProjection.appendAncestor(rowB.id)
		expectErr("prev-ancid", comparePinnedPrevProjection("row", tA, tB, &prA.prevProjection, &prB.prevProjection, mainToRef), "prevProjection.anc")
		prA.prevProjection = savedPrevA
		prB.prevProjection = savedPrevB

		// 3. comparePinnedRowHitProjections / compareNodeWindowProjections / comparePinnedRowChannelProbes
		if err := comparePinnedRowHitProjections(tA, tB, mainToRef); err != nil {
			t.Fatalf("clean comparePinnedRowHitProjections failed: %v", err)
		}
		// missing refRow
		delete(mainToRef, rowA.id)
		expectErr("hit-missing-row", comparePinnedRowHitProjections(tA, tB, mainToRef), "missing in refTree")
		mainToRef[rowA.id] = rowB.id
		// row nodeWindowBounds mismatch
		origRowBBounds := rowB.bounds
		rowB.bounds.X += 2
		expectErr("hit-row-bounds", comparePinnedRowHitProjections(tA, tB, mainToRef), "nodeWindowBounds mismatch")
		rowB.bounds = origRowBBounds
		// child missing in refTree
		delete(mainToRef, divA.id)
		expectErr("hit-missing-child", comparePinnedRowHitProjections(tA, tB, mainToRef), "pinnedRow child main=")
		mainToRef[divA.id] = divB.id
		// child nodeWindowClipRect mismatch
		origDivBClip := divB.clipRect
		svB := mustFindPinnedNode(t, tB, "sv")
		origSVBClip := svB.clipRect
		origSVBBounds := svB.bounds
		svB.bounds.Width -= 10
		expectErr("hit-child-clip", compareNodeWindowProjections("child", tA, tB, divA, divB), "nodeWindowClipRect mismatch")
		svB.bounds = origSVBBounds
		svB.clipRect = origSVBClip
		divB.clipRect = origDivBClip
		// child nodePrevWindowBounds mismatch
		origDivBPrev := divB.prevBounds
		divB.prevBounds.X += 5
		expectErr("hit-child-prev", compareNodeWindowProjections("child", tA, tB, divA, divB), "nodePrevWindowBounds mismatch")
		divB.prevBounds = origDivBPrev
		// channel probe hit mismatch (hide center child in refTree so channel probe hits different node)
		c0B := mustFindPinnedNode(t, tB, "c0")
		c1B := mustFindPinnedNode(t, tB, "c1")
		c0B.flags |= flagHidden
		c1B.flags |= flagHidden
		expectErr("hit-channel-probe", comparePinnedRowChannelProbes(tA, tB, rowA, mainToRef), "pinnedRow channel hitTestTree")
		c0B.flags &^= flagHidden
		c1B.flags &^= flagHidden
		// child center hitTestTree mismatch (hide left pinned child in refTree)
		divB.flags |= flagHidden
		expectErr("hit-child-center", compareHitPoint(tA, tB, nodeWindowVisibleRect(tA, divA).Center(), mainToRef, "pinnedRow child"), "hitTestTree")
		divB.flags &^= flagHidden

		// 4. Deep descendant recursion inside active PinnedRow (through transparent Func host)
		leafA := mustFindPinnedNode(t, tA, "l-deep-leaf")
		leafB := mustFindPinnedNode(t, tB, "l-deep-leaf")
		delete(mainToRef, leafA.id)
		expectErr("deep-missing-ref", comparePinnedRowHitProjections(tA, tB, mainToRef), "pinnedRow child main=")
		mainToRef[leafA.id] = leafB.id

		origLeafBBounds := leafB.bounds
		leafB.bounds.X += 3
		expectErr("deep-bounds", comparePinnedRowHitProjections(tA, tB, mainToRef), "nodeWindowBounds mismatch")
		leafB.bounds = origLeafBBounds

		origLeafBPrev := leafB.prevBounds
		leafB.prevBounds.X += 4
		expectErr("deep-prev-bounds", comparePinnedRowHitProjections(tA, tB, mainToRef), "nodePrevWindowBounds mismatch")
		leafB.prevBounds = origLeafBPrev

		origLeafBHit := leafB.hitExtent
		leafB.hitExtent = Rect{}
		expectErr("deep-hit-mismatch", comparePinnedRowHitProjections(tA, tB, mainToRef), "pinnedRow child hitTestTree")
		leafB.hitExtent = origLeafBHit

		// Duplicate pinnedRowIDs entry exercises seen-map dedup cleanly when descendant already visited.
		tA.pinnedRowIDs = []NodeID{rowA.id, rowA.id}
		if err := comparePinnedRowHitProjections(tA, tB, mainToRef); err != nil {
			t.Fatalf("dedup comparePinnedRowHitProjections failed: %v", err)
		}
		tA.pinnedRowIDs = origMainIDs

		// 5. compareMigratedPrevOps branches (empty, matching sentinel/ops, len, dead, unmapped, missing-ref, op fields)
		tA.migratedPrevOps = nil
		tB.migratedPrevOps = nil
		if err := compareMigratedPrevOps(tA, tB, mainToRef); err != nil {
			t.Fatalf("clean empty compareMigratedPrevOps failed: %v", err)
		}
		sampleOp := migratedPrevOp{shiftX: -90, shiftY: -12, nextXF: 18, scale: 1.5, isPinned: true}
		tA.migratedPrevOps = map[NodeID][]migratedPrevOp{
			divA.id:  {sampleOp},
			leafA.id: {},
		}
		tB.migratedPrevOps = map[NodeID][]migratedPrevOp{
			divB.id:  {sampleOp},
			leafB.id: {},
		}
		if err := compareMigratedPrevOps(tA, tB, mainToRef); err != nil {
			t.Fatalf("matching compareMigratedPrevOps failed: %v", err)
		}
		// len mismatch
		delete(tB.migratedPrevOps, leafB.id)
		expectErr("mig-len", compareMigratedPrevOps(tA, tB, mainToRef), "migratedPrevOps len")
		tB.migratedPrevOps[leafB.id] = []migratedPrevOp{}
		// dead main node
		divA.flags |= flagDead
		expectErr("mig-dead", compareMigratedPrevOps(tA, tB, mainToRef), "invalid live node")
		divA.flags &^= flagDead
		// unmapped main node
		delete(mainToRef, divA.id)
		expectErr("mig-unmapped", compareMigratedPrevOps(tA, tB, mainToRef), "not present in live tree")
		mainToRef[divA.id] = divB.id
		// mapped ref key missing in refTree
		delete(tB.migratedPrevOps, divB.id)
		tB.migratedPrevOps[rowB.id] = []migratedPrevOp{sampleOp}
		expectErr("mig-missing-ref", compareMigratedPrevOps(tA, tB, mainToRef), "missing in refTree")
		delete(tB.migratedPrevOps, rowB.id)
		// op slice len mismatch
		tB.migratedPrevOps[divB.id] = nil
		expectErr("mig-op-len", compareMigratedPrevOps(tA, tB, mainToRef), "migratedPrevOps main=")
		// each field mismatch in migratedPrevOp
		for name, mut := range map[string]func(*migratedPrevOp){
			"isPinned": func(op *migratedPrevOp) { op.isPinned = false },
			"shiftX":   func(op *migratedPrevOp) { op.shiftX += 1 },
			"shiftY":   func(op *migratedPrevOp) { op.shiftY += 1 },
			"nextXF":   func(op *migratedPrevOp) { op.nextXF += 1 },
			"scale":    func(op *migratedPrevOp) { op.scale += 0.5 },
		} {
			bad := sampleOp
			mut(&bad)
			tB.migratedPrevOps[divB.id] = []migratedPrevOp{bad}
			expectErr("mig-field-"+name, compareMigratedPrevOps(tA, tB, mainToRef), "migratedPrevOps main=")
		}
		tA.migratedPrevOps = nil
		tB.migratedPrevOps = nil
	})

	t.Run("OuterNonSourceScrollMaxChangeUpdatesSummaryMargin", func(t *testing.T) {
		t.Parallel()
		innerRef := NewRef()
		sibWidth := NewState[float32](200)
		pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(240).Height(40).Background(ColorBackground).Build()

		root := Func(func(cx *Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: Row(
					ScrollView(ScrollViewSpec{
						Axis: ScrollAxisHorizontal,
						Child: PinnedRow(
							PinnedRowSpec{ScrollSource: innerRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
							Div().Style(pinStyle),
							Div().Style(midStyle),
							Div().Style(midStyle),
							Div().Style(pinStyle),
						).ID("inner-row").Style(NewStyle().Width(640).Height(40).Build()),
					}).ID("inner-sv").Ref(innerRef).Style(NewStyle().Width(360).Height(80).Shrink(0).Build()),
					Div().ID("outer-sib").Style(NewStyle().Width(sibWidth.Get(cx)).Height(80).Shrink(0).Build()),
				),
			}).ID("outer-sv").Style(NewStyle().Width(360).Height(100).Build())
		})

		hc := newPinnedHeadless(t, root, 360, 100, 1)
		assertPinnedVerifyOK(t, hc, "outer-non-source-margin-init")
		tree := hc.win.pipeline.tree
		row := mustFindPinnedNode(t, tree, "inner-row")
		pr := row.pinnedRowCold()
		marginBefore := pr.prevProjection.summaryMargin
		inkBefore := row.inkBounds

		// Expanding the sibling inside the outer non-source ScrollView changes only outer sc.max.X;
		// inner ScrollView and PinnedRow geometry stay identical, yet summaryMargin & inkBounds must refresh.
		hc.Run(func(any) { sibWidth.Set(1_000_000) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "outer-non-source-margin-expanded")

		marginAfter := pr.prevProjection.summaryMargin
		if marginAfter <= marginBefore {
			t.Fatalf("prevProjection.summaryMargin did not grow after outer scroll max change: before=%v after=%v", marginBefore, marginAfter)
		}
		if row.inkBounds.Width <= inkBefore.Width {
			t.Fatalf("row.inkBounds did not expand with updated summaryMargin: before=%+v after=%+v", inkBefore, row.inkBounds)
		}
	})
}

// T16: PinnedRow inside Overlay exercising slow path, fast path (style/layout/viewport),
// styleRecovered slow path, and net zero-sync hover frame.
func TestPinnedRowInsideOverlayFastAndSlowPaths(t *testing.T) {
	t.Parallel()
	anchorRef := NewRef()
	ovScrollRef := NewRef()
	ovCtrl := NewScrollController()
	showOv := NewState(true)
	ovTint := NewState(false)
	ovWide := NewState(false)
	ovCrash := NewState(false)
	hoverTick := NewState(false)

	pinStyleA := NewStyle().Width(70).Height(36).Background(ColorSurface).Build()
	pinStyleB := NewStyle().Width(70).Height(36).Background(RGB(0xeef2f7)).Build()
	midStyle := NewStyle().Width(180).Height(36).Background(ColorBackground).Build()

	root := Column(
		Div().ID("anchor").Ref(anchorRef).Style(NewStyle().Width(100).Height(30).Background(ColorSurface).Build()),
		Func(func(cx *Cx) Element {
			_ = hoverTick.Get(cx)
			return Div().ID("main-box").Style(NewStyle().Width(120).Height(30).Background(ColorBackground).Build())
		}),
		Func(func(cx *Cx) Element {
			if !showOv.Get(cx) {
				return nil
			}
			return Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Gap:       4,
				Content: func(*Cx) Element {
					return Div().ID("ov-card").Style(NewStyle().Width(340).Height(90).Background(ColorSurface).Build()).Child(
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisHorizontal,
							Controller: ovCtrl,
							Child: Func(func(cx *Cx) Element {
								ps := pinStyleA
								if ovTint.Get(cx) {
									ps = pinStyleB
								}
								rowW := float32(500)
								if ovWide.Get(cx) {
									rowW = 620
								}
								return Column(
									ErrorBoundary(
										func(cx *Cx) Element {
											if ovCrash.Get(cx) {
												return Div().Style(NewStyle().Width(40).Height(10).Build()).Paint(PaintBindings{
													Background: NewComputed(func(ReadContext) Color { panic("ov-style-recover-boom") }),
												})
											}
											return Div().ID("ov-ok").Style(NewStyle().Width(40).Height(10).Build())
										},
										func(error, func()) Element {
											return Div().ID("ov-fb").Style(NewStyle().Width(40).Height(10).Build())
										},
									),
									PinnedRow(
										PinnedRowSpec{
											ScrollSource: ovScrollRef,
											StartCount:   1,
											EndCount:     1,
											PinSurface:   ColorSurface,
											PinShadow:    true,
										},
										Div().ID("ov-l").Style(ps),
										Div().ID("ov-c0").Style(midStyle),
										Div().ID("ov-c1").Style(midStyle),
										Div().ID("ov-r").Style(ps),
									).ID("ov-row").Style(NewStyle().Width(rowW).Height(36).Build()),
								)
							}),
						}).ID("ov-sv").Ref(ovScrollRef).Style(NewStyle().Width(320).Height(70).Build()),
					)
				},
			})
		}),
	).Style(NewStyle().Width(480).Height(260).Build())

	hc := newPinnedHeadless(t, root, 480, 260, 1)
	assertPinnedVerifyOK(t, hc, "ov-initial-slow-path")

	tree := hc.win.pipeline.tree
	ovRow := mustFindPinnedNode(t, tree, "ov-row")
	if !isPinnedRowActive(ovRow) {
		t.Fatal("PinnedRow inside overlay should be active after initial slow-path open")
	}

	// Scroll overlay horizontally -> steady scroll must keep overlay row pinned & Oracle clean.
	hc.Run(func(any) { ovCtrl.ScrollToX(tree.baseCx(), 80, ScrollOptions{}) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "ov-scrolled")
	ovL := mustFindPinnedNode(t, tree, "ov-l")
	ovR := mustFindPinnedNode(t, tree, "ov-r")
	ovSV := mustFindPinnedNode(t, tree, "ov-sv")
	svWin, _ := nodeWindowBounds(tree, ovSV)
	lWin, _ := nodeWindowBounds(tree, ovL)
	rWin, _ := nodeWindowBounds(tree, ovR)
	if lWin.X != svWin.X || rWin.X+rWin.Width != svWin.X+svWin.Width {
		t.Fatalf("overlay pinned zones not stuck: sv=%+v l=%+v r=%+v", svWin, lWin, rWin)
	}

	// Fast-path style-only update inside overlay (needStyle).
	syncBefore := hc.win.pipeline.pinnedRowSyncCalls
	hc.Run(func(any) { ovTint.Set(true) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "ov-fast-style")
	if hc.win.pipeline.pinnedRowSyncCalls <= syncBefore {
		t.Fatal("expected overlay fast-path style update to resync overlay PinnedRow")
	}

	// Fast-path layout update inside overlay (didLayout).
	syncBefore = hc.win.pipeline.pinnedRowSyncCalls
	hc.Run(func(any) { ovWide.Set(true) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "ov-fast-layout")
	if hc.win.pipeline.pinnedRowSyncCalls <= syncBefore {
		t.Fatal("expected overlay fast-path layout update to resync overlay PinnedRow")
	}

	// Slow-path viewport resize (ctx.vpChanged) + ErrorBoundary recovery inside overlay.
	hc.Resize(520, 280, 1)
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "ov-viewport-resize")

	hc.Run(func(any) { ovCrash.Set(true) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "ov-style-recovered")

	// Net zero-sync steady hover / pointer move frame (neither style, layout, nor viewport changes).
	syncBefore = hc.win.pipeline.pinnedRowSyncCalls
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse, PositionX: 20, PositionY: 15})
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "ov-zero-sync-hover")
	if hc.win.pipeline.pinnedRowSyncCalls != syncBefore {
		t.Fatalf("steady hover frame ran %d pinnedRowSyncCalls, want 0", hc.win.pipeline.pinnedRowSyncCalls-syncBefore)
	}
}

// T17: Non-full-width two-sided order-preserving trajectory (unfused & FMA non-overlap
// at every step) + D4661 #2 single-sided continuous sticking (zoneW=900, vpW=950, rowW=1000).
func TestPinnedRowNonFullWidthOrderPreservingTrajectory(t *testing.T) {
	t.Parallel()

	t.Run("TwoSidedNonFullWidthOrderPreservingAndNonOverlap", func(t *testing.T) {
		t.Parallel()
		for _, scale := range []float32{1, 1.25, 1.5, 1.75} {
			scrollRef := NewRef()
			ctrl := NewScrollController()
			pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
			midStyle := NewStyle().Width(240).Height(40).Background(ColorBackground).Build()
			// Scroll content is 1400px wide: leading 200px spacer + 800px PinnedRow (whose children
			// occupy 80+240+80=400px at the start of the 800px row) + trailing 400px spacer.
			root := ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: ctrl,
				Child: Row(
					Div().Style(NewStyle().Width(200).Height(40).Build()),
					PinnedRow(
						PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface, PinShadow: true},
						Div().ID("l").Style(pinStyle),
						Div().ID("c").Style(midStyle),
						Div().ID("r").Style(pinStyle),
					).ID("row").Style(NewStyle().Width(800).Height(40).Build()),
					Div().Style(NewStyle().Width(400).Height(40).Build()),
				).Style(NewStyle().Width(1400).Height(40).Build()),
			}).ID("sv").Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())

			hc := newPinnedHeadless(t, root, 360, 80, scale)
			tree := hc.win.pipeline.tree
			row := mustFindPinnedNode(t, tree, "row")
			leftNode := mustFindPinnedNode(t, tree, "l")
			rightNode := mustFindPinnedNode(t, tree, "r")

			var prevLeftX, prevRightX float32
			for step := 0; step <= 26; step++ {
				off := float32(step * 40)
				hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), off, ScrollOptions{}) })
				hc.Frame()
				assertPinnedVerifyOK(t, hc, "non-full-width-sweep")

				m := computePinnedRowMetrics(tree, row, scale)
				if !m.active {
					t.Fatalf("scale=%v off=%v: non-full-width row unexpectedly degenerated", scale, off)
				}
				_, _, lMax, _ := m.geom.physicalLeft()
				_, rMin, _, _ := m.geom.physicalRight()
				lPhys := float64(lMax)*float64(scale) + float64(m.nextXFL)
				rPhys := float64(rMin)*float64(scale) + float64(m.nextXFR)
				if lPhys > rPhys {
					t.Fatalf("scale=%v off=%v: pinned edges overlapped: L=%v R=%v", scale, off, lPhys, rPhys)
				}
				lb, _ := nodeWindowBounds(tree, leftNode)
				rb, _ := nodeWindowBounds(tree, rightNode)
				if lb.X+lb.Width > rb.X+0.01 {
					t.Fatalf("scale=%v off=%v: window order violated: left=%+v right=%+v", scale, off, lb, rb)
				}
				// As scroll offset increases monotonically, neither zone may jump rightward.
				if step > 0 && (lb.X > prevLeftX+0.01 || rb.X > prevRightX+0.01) {
					t.Fatalf("scale=%v off=%v: non-monotonic jump: left %v->%v right %v->%v",
						scale, off, prevLeftX, lb.X, prevRightX, rb.X)
				}
				prevLeftX, prevRightX = lb.X, rb.X
			}
		}
	})

	t.Run("SingleSidedD4661ContinuousSticking900In950Row1000", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			startCount int
			endCount   int
		}{
			{name: "StartOnly", startCount: 1, endCount: 0},
			{name: "EndOnly", startCount: 0, endCount: 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				scrollRef := NewRef()
				ctrl := NewScrollController()
				widePin := NewStyle().Width(900).Height(40).Background(ColorSurface).Build()
				smallMid := NewStyle().Width(100).Height(40).Background(ColorBackground).Build()
				var kids []Element
				if tc.startCount == 1 {
					kids = []Element{Div().ID("pin").Style(widePin), Div().ID("mid").Style(smallMid)}
				} else {
					kids = []Element{Div().ID("mid").Style(smallMid), Div().ID("pin").Style(widePin)}
				}
				root := ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: ctrl,
					Child: PinnedRow(
						PinnedRowSpec{
							ScrollSource: scrollRef,
							StartCount:   tc.startCount,
							EndCount:     tc.endCount,
							PinSurface:   ColorSurface,
							PinShadow:    true,
						},
						kids...,
					).ID("row").Style(NewStyle().Width(1000).Height(40).Build()),
				}).ID("sv").Ref(scrollRef).Style(NewStyle().Width(950).Height(80).Build())

				hc := newPinnedHeadless(t, root, 950, 80, 1)
				tree := hc.win.pipeline.tree
				row := mustFindPinnedNode(t, tree, "row")
				pinNode := mustFindPinnedNode(t, tree, "pin")
				for _, off := range []float32{0, 10, 25, 40, 50} {
					hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), off, ScrollOptions{}) })
					hc.Frame()
					assertPinnedVerifyOK(t, hc, tc.name)
					if !isPinnedRowActive(row) {
						t.Fatalf("%s off=%v: D4661 #2 single-sided zoneW=900 in vpW=950 must stay active", tc.name, off)
					}
					pb, ok := nodeWindowBounds(tree, pinNode)
					if !ok {
						t.Fatalf("%s off=%v: missing pin bounds", tc.name, off)
					}
					if tc.startCount == 1 {
						if pb.X != 0 {
							t.Fatalf("%s off=%v: start pin X=%v, want 0", tc.name, off, pb.X)
						}
					} else {
						if pb.X != 50 {
							t.Fatalf("%s off=%v: end pin X=%v, want 50 (vpW 950 - zoneW 900)", tc.name, off, pb.X)
						}
					}
				}
			})
		}
	})
}

// T18: Prev-bounds migration (parent-first & child-first), zone reorder, deep
// 6-level vertical/horizontal scroll overflow (cap=4/5/6), dirty-list dedup +
// restart idempotency, s=2 prevOffset=8388610 freeze on dead outer source,
// uncommitted panic unwind + recovery frames (non-migrating & re-migrating,
// Codex P1-3), committed-tail panic defer cleanup, and win.closed early return.
func TestPinnedRowPrevBoundsMigrationUnwindAndOverflow(t *testing.T) {
	t.Parallel()

	t.Run("ParentFirstChildFirstAndZoneReorderMigration", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		ctrl := NewScrollController()
		gkParent := NewGlobalKey()
		gkChild := NewGlobalKey()
		step := NewState(0)

		pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(180).Height(40).Background(ColorBackground).Build()
		innerStyle := NewStyle().Width(40).Height(20).Background(RGB(0x2266cc)).Build()

		root := Func(func(cx *Cx) Element {
			st := step.Get(cx)
			var rowKids []Element
			var destKids []Element
			switch st {
			case 0:
				// Initial: gkParent is in start pinned zone holding gkChild; k-a, k-b, k-c keyed for reorder.
				rowKids = []Element{
					Div().ID("p-box").GlobalKey(gkParent).Style(pinStyle).Child(
						Div().ID("c-box").GlobalKey(gkChild).Style(innerStyle),
					),
					Div().ID("k-mid0").Key("m0").Style(midStyle),
					Div().ID("k-mid1").Key("m1").Style(midStyle),
					Div().ID("k-end").Key("end").Style(pinStyle),
				}
			case 1:
				// Parent-first migration: gkParent (with gkChild) moves out to dest, AND k-end reorders to start.
				rowKids = []Element{
					Div().ID("k-end").Key("end").Style(pinStyle),
					Div().ID("k-mid0").Key("m0").Style(midStyle),
					Div().ID("k-mid1").Key("m1").Style(midStyle),
					Div().ID("k-fresh").Key("fresh").Style(pinStyle),
				}
				destKids = []Element{
					Div().ID("p-box").GlobalKey(gkParent).Style(pinStyle).Child(
						Div().ID("c-box").GlobalKey(gkChild).Style(innerStyle),
					),
				}
			case 2:
				// Child-first migration: gkChild moves back into pinned end zone while gkParent stays in dest.
				rowKids = []Element{
					Div().ID("k-mid0").Key("m0").Style(pinStyle),
					Div().ID("k-end").Key("end").Style(midStyle),
					Div().ID("k-mid1").Key("m1").Style(midStyle),
					Div().ID("c-box").GlobalKey(gkChild).Style(pinStyle),
				}
				destKids = []Element{
					Div().ID("p-box").GlobalKey(gkParent).Style(pinStyle),
				}
			}
			return Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: ctrl,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface, PinShadow: true},
						rowKids...,
					).ID("row").Style(NewStyle().Width(520).Height(40).Build()),
				}).ID("sv").Ref(scrollRef).Style(NewStyle().Width(340).Height(60).Build()),
				Div().ID("dest").Style(NewStyle().Width(340).Height(50).Build()).Children(destKids...),
			).Style(NewStyle().Width(340).Height(120).Build())
		})

		hc := newPinnedHeadless(t, root, 340, 120, 1)
		tree := hc.win.pipeline.tree
		hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 100, ScrollOptions{}) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "mig-scrolled")

		// Capture pre-migration window bounds for p-box, c-box, k-end.
		wantP, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "p-box"))
		wantC, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "c-box"))
		wantEnd, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "k-end"))
		if wantP.X != 0 || wantC.X != 0 || wantEnd.X != 260 {
			t.Fatalf("unexpected pre-migration bounds: p=%+v c=%+v end=%+v", wantP, wantC, wantEnd)
		}

		var seenP, seenC, seenEnd bool
		var gotPrevP, gotPrevC, gotPrevEnd Rect
		tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold == nil {
				return
			}
			switch n.cold.explicitID {
			case "p-box":
				gotPrevP, seenP = nodePrevWindowBounds(tree, n)
			case "c-box":
				gotPrevC, seenC = nodePrevWindowBounds(tree, n)
			case "k-end":
				gotPrevEnd, seenEnd = nodePrevWindowBounds(tree, n)
			}
		}
		hc.Run(func(any) { step.Set(1) })
		hc.Frame()
		tree.beforePaintNode = nil
		assertPinnedVerifyOK(t, hc, "mig-step1-parent-first-and-reorder")
		if !seenP || !seenC || !seenEnd {
			t.Fatalf("step1 beforePaintNode missed nodes: p=%v c=%v end=%v", seenP, seenC, seenEnd)
		}
		if gotPrevP != wantP || gotPrevC != wantC || gotPrevEnd != wantEnd {
			t.Fatalf("step1 pre-commit nodePrevWindowBounds mismatch: got=(%+v,%+v,%+v) want=(%+v,%+v,%+v)",
				gotPrevP, gotPrevC, gotPrevEnd, wantP, wantC, wantEnd)
		}

		wantC1, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "c-box"))
		wantEnd1, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "k-end"))
		var seenC2, seenEnd2 bool
		var gotPrevC2, gotPrevEnd2 Rect
		tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold == nil {
				return
			}
			switch n.cold.explicitID {
			case "c-box":
				gotPrevC2, seenC2 = nodePrevWindowBounds(tree, n)
			case "k-end":
				gotPrevEnd2, seenEnd2 = nodePrevWindowBounds(tree, n)
			}
		}
		hc.Run(func(any) { step.Set(2) })
		hc.Frame()
		tree.beforePaintNode = nil
		assertPinnedVerifyOK(t, hc, "mig-step2-child-first-and-reorder")
		if !seenC2 || !seenEnd2 {
			t.Fatalf("step2 beforePaintNode missed nodes: c=%v end=%v", seenC2, seenEnd2)
		}
		if gotPrevC2 != wantC1 || gotPrevEnd2 != wantEnd1 {
			t.Fatalf("step2 pre-commit nodePrevWindowBounds mismatch: got=(%+v,%+v) want=(%+v,%+v)",
				gotPrevC2, gotPrevEnd2, wantC1, wantEnd1)
		}
	})

	t.Run("DeepSixScrollAncestorsOverflowAndDirtyDedup", func(t *testing.T) {
		t.Parallel()
		hRef := NewRef()
		hCtrl := NewScrollController()
		var vCtrls [5]*ScrollController
		for i := range vCtrls {
			vCtrls[i] = NewScrollController()
		}
		pinStyle := NewStyle().Width(70).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(180).Height(40).Background(ColorBackground).Build()

		inner := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: hCtrl,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: hRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("deep-l").Style(pinStyle),
				Div().ID("deep-m0").Style(midStyle),
				Div().ID("deep-m1").Style(midStyle),
				Div().ID("deep-r").Style(pinStyle),
			).ID("deep-row").Style(NewStyle().Width(500).Height(40).Build()),
		}).ID("deep-h").Ref(hRef).Style(NewStyle().Width(340).Height(80).Build())

		// Wrap in 5 vertical ScrollViews -> 6 total scroll ancestors (> inline cap 4 -> hits cap=4/5/6 ancExtra spill).
		var cur Element = Column(
			Div().Style(NewStyle().Width(340).Height(30).Build()),
			inner,
			Div().Style(NewStyle().Width(340).Height(200).Build()),
		).Style(NewStyle().Width(340).Height(310).Build())
		for i := len(vCtrls) - 1; i >= 0; i-- {
			cur = ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: vCtrls[i],
				Child:      cur,
			}).Style(NewStyle().Width(340).Height(120).Build())
		}

		hc := newPinnedHeadless(t, cur, 340, 140, 1)
		tree := hc.win.pipeline.tree
		pipe := hc.win.pipeline
		row := mustFindPinnedNode(t, tree, "deep-row")
		pr := row.pinnedRowCold()
		if pr == nil || pr.prevProjection.ancestorLen() != 6 {
			t.Fatalf("expected 6 scroll ancestors spilling into ancExtra, got %d", pr.prevProjection.ancestorLen())
		}
		// Exercise hasAncestor across both inline (0..3) and extra (4..5) slots.
		for idx := range pr.prevProjection.ancestorLen() {
			if !pr.prevProjection.hasAncestor(pr.prevProjection.ancestorAt(idx)) {
				t.Fatalf("hasAncestor failed for idx=%d id=%d", idx, pr.prevProjection.ancestorAt(idx))
			}
		}
		if pr.prevProjection.hasAncestor(NodeID(999999)) {
			t.Fatal("hasAncestor unexpectedly matched non-existent NodeID")
		}
		// Exercise dirty-list deduplication (inDirtyPrev).
		pipe.markPinnedPrevDirty(row)
		pipe.markPinnedPrevDirty(row)
		if len(pipe.dirtyPinnedPrev) != 1 {
			t.Fatalf("dirtyPinnedPrev dedup failed: len=%d want 1", len(pipe.dirtyPinnedPrev))
		}
		pipe.commitDirtyPinnedPrev()
		if pr.inDirtyPrev || len(pipe.dirtyPinnedPrev) != 0 {
			t.Fatalf("commitDirtyPinnedPrev left dirty state: inDirty=%v len=%d", pr.inDirtyPrev, len(pipe.dirtyPinnedPrev))
		}

		hc.Run(func(any) {
			hCtrl.ScrollToX(tree.baseCx(), 80, ScrollOptions{})
			for i, vc := range vCtrls {
				vc.ScrollToY(tree.baseCx(), float32(5*(i+1)), ScrollOptions{})
			}
		})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "deep-6-ancestors-scrolled")
	})

	t.Run("Scale2MillionPxFreezeBeforeDeadOuterSource", func(t *testing.T) {
		t.Parallel()
		outerRef := NewRef()
		outerCtrl := NewScrollController()
		gkRow := NewGlobalKey()
		gkChild := NewGlobalKey()
		phase := NewState(0)

		pinStyle := NewStyle().Width(100).Height(40).Background(ColorSurface).Build()
		childStyle := NewStyle().Width(20).Height(20).MarginLeft(12.5).Background(RGB(0x2266cc)).Build()
		midStyle := NewStyle().Width(1_500_000).Height(40).Background(ColorBackground).Build()
		makeRow := func(withChild bool) Element {
			var leftKid Element
			if withChild {
				leftKid = Div().ID("f-l-child").GlobalKey(gkChild).Style(childStyle)
			}
			return PinnedRow(
				PinnedRowSpec{ScrollSource: outerRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("f-l").Style(pinStyle).Child(leftKid),
				Div().ID("f-m").Style(midStyle),
				Div().ID("f-r").Style(pinStyle),
			).ID("f-row").GlobalKey(gkRow).Style(NewStyle().Width(1_500_200).Height(40).Build())
		}

		root := Func(func(cx *Cx) Element {
			switch phase.Get(cx) {
			case 0:
				return Column(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: outerCtrl,
						Child:      makeRow(true),
					}).ID("outer-sv").Ref(outerRef).Style(NewStyle().Width(500).Height(80).Build()),
					Div().ID("survivor").Style(NewStyle().Width(500).Height(80).Build()),
				).Style(NewStyle().Width(500).Height(160).Build())
			case 1:
				return Column(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: outerCtrl,
						Child:      makeRow(false),
					}).ID("outer-sv").Ref(outerRef).Style(NewStyle().Width(500).Height(80).Build()),
					Div().ID("survivor").Style(NewStyle().Width(500).Height(80).Build()).Child(
						Div().ID("f-l-child").GlobalKey(gkChild).Style(childStyle),
					),
				).Style(NewStyle().Width(500).Height(160).Build())
			default:
				return Column(
					Div().ID("survivor").Style(NewStyle().Width(500).Height(80).Build()).Child(makeRow(true)),
				).Style(NewStyle().Width(500).Height(160).Build())
			}
		})

		hc := newPinnedHeadless(t, root, 500, 160, 2)
		tree := hc.win.pipeline.tree
		hc.Run(func(any) { outerCtrl.ScrollToX(tree.baseCx(), 1_000_000, ScrollOptions{}) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "s2-1m-scrolled")

		leftBefore, ok := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "f-l"))
		if !ok || absFloat32(leftBefore.X) > 0.5 {
			t.Fatalf("expected left pinned near X=0 at s=2 off=1_000_000, got (%+v, %v)", leftBefore, ok)
		}
		childBefore, okChild := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "f-l-child"))
		if !okChild || childBefore.X != 12.5 {
			t.Fatalf("expected f-l-child X=12.5 at s=2 off=1_000_000, got (%+v, %v)", childBefore, okChild)
		}
		rowBefore := mustFindPinnedNode(t, tree, "f-row")
		freezeBefore := evalPrevPinnedFreeze(tree, rowBefore, rowBefore.pinnedRowCold())
		if freezeBefore.dxStart == 0 {
			t.Fatalf("expected non-zero prev pinned dxStart at off=1_000_000, got (%v, %v)", freezeBefore.dxStart, freezeBefore.dxEnd)
		}

		var steadyPrev Rect
		var steadySeen bool
		tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold != nil && n.cold.explicitID == "f-l-child" {
				steadyPrev, steadySeen = nodePrevWindowBounds(tree, n)
			}
		}
		hc.Run(func(any) { outerCtrl.ScrollToX(tree.baseCx(), 1_000_002, ScrollOptions{}) })
		hc.Frame()
		tree.beforePaintNode = nil
		assertPinnedVerifyOK(t, hc, "s2-1m2-steady-prev")
		if !steadySeen || steadyPrev != childBefore {
			t.Fatalf("steady pre-commit nodePrevWindowBounds drifted: got=(%+v,%v) want=%+v", steadyPrev, steadySeen, childBefore)
		}

		childBeforeMig, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "f-l-child"))
		var childMigPrev Rect
		var childMigSeen bool
		tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold != nil && n.cold.explicitID == "f-l-child" {
				childMigPrev, childMigSeen = nodePrevWindowBounds(tree, n)
			}
		}
		hc.Run(func(any) { phase.Set(1) })
		hc.Frame()
		tree.beforePaintNode = nil
		assertPinnedVerifyOK(t, hc, "s2-1m2-child-migrated")
		if !childMigSeen || childMigPrev != childBeforeMig {
			t.Fatalf("migrated child pre-commit nodePrevWindowBounds drifted: got=(%+v,%v) want=%+v", childMigPrev, childMigSeen, childBeforeMig)
		}

		hc.Run(func(any) {
			phase.Set(0)
			outerCtrl.ScrollToX(tree.baseCx(), 1_000_000, ScrollOptions{})
		})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "s2-1m-restored")
		childBeforeDead, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "f-l-child"))
		var deadPrev Rect
		var deadSeen bool
		tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold != nil && n.cold.explicitID == "f-l-child" {
				deadPrev, deadSeen = nodePrevWindowBounds(tree, n)
			}
		}
		hc.Run(func(any) { phase.Set(2) })
		hc.Frame()
		tree.beforePaintNode = nil
		assertPinnedVerifyOK(t, hc, "s2-1m-dead-outer-migrated")
		if !deadSeen || deadPrev != childBeforeDead {
			t.Fatalf("dead-outer row migration pre-commit nodePrevWindowBounds drifted: got=(%+v,%v) want=%+v", deadPrev, deadSeen, childBeforeDead)
		}
	})

	t.Run("Scale15NestedTwoLayerAfterSiblingSwapRemoveAndMigration", func(t *testing.T) {
		t.Parallel()
		outerRef := NewRef()
		innerRef := NewRef()
		sibRef := NewRef()
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		gkOuterRow := NewGlobalKey()
		step := NewState(0)

		innerPin := NewStyle().Width(50).Height(36).Background(ColorSurface).Build()
		innerMid := NewStyle().Width(140).Height(36).Background(ColorBackground).Build()
		outerMid := NewStyle().Width(320).Height(40).Background(ColorBackground).Build()
		outerEnd := NewStyle().Width(60).Height(40).Background(ColorSurface).Build()

		makeOuterRowFor := func(oRef, iRef *Ref, iCtrl *ScrollController, gk GlobalKey, hasGK bool) Element {
			innerRow := PinnedRow(
				PinnedRowSpec{ScrollSource: iRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("in-l").Style(innerPin),
				Div().ID("in-m0").Style(innerMid),
				Div().ID("in-m1").Style(innerMid),
				Div().ID("in-r").Style(innerPin),
			).ID("inner-row").Style(NewStyle().Width(380).Height(36).Build())
			innerSV := ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: iCtrl,
				Child:      innerRow,
			}).ID("inner-sv").Ref(iRef).Style(NewStyle().Width(200).Height(40).Build())
			row := PinnedRow(
				PinnedRowSpec{ScrollSource: oRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				innerSV,
				Div().ID("out-m0").Style(outerMid),
				Div().ID("out-m1").Style(outerMid),
				Div().ID("out-r").Style(outerEnd),
			).ID("outer-row").Style(NewStyle().Width(900).Height(40).Build())
			if hasGK {
				row = row.GlobalKey(gk)
			}
			return row
		}
		makeOuterRow := func() Element {
			return makeOuterRowFor(outerRef, innerRef, innerCtrl, gkOuterRow, true)
		}

		root := Func(func(cx *Cx) Element {
			st := step.Get(cx)
			var sib Element
			if st == 0 {
				sib = ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: sibRef, StartCount: 1, EndCount: 1},
						Div().Style(innerPin),
						Div().Style(innerMid),
						Div().Style(innerMid),
						Div().Style(innerPin),
					).ID("sib-row").Style(NewStyle().Width(380).Height(24).Build()),
				}).Ref(sibRef).Style(NewStyle().Width(240).Height(24).Build())
			}
			if st < 2 {
				return Column(
					sib,
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: outerCtrl,
						Child:      makeOuterRow(),
					}).ID("outer-sv").Ref(outerRef).Style(NewStyle().Width(360).Height(50).Build()),
					Div().ID("nest-dest").Style(NewStyle().Width(900).Height(50).Build()),
				).Style(NewStyle().Width(960).Height(140).Build())
			}
			return Column(
				Div().ID("nest-dest").Style(NewStyle().Width(900).Height(50).Build()).Child(makeOuterRow()),
			).Style(NewStyle().Width(960).Height(140).Build())
		})

		hc := newPinnedHeadless(t, root, 960, 140, 1.5)
		tree := hc.win.pipeline.tree
		hc.Run(func(any) {
			outerCtrl.ScrollToX(tree.baseCx(), 137, ScrollOptions{})
			innerCtrl.ScrollToX(tree.baseCx(), 73, ScrollOptions{})
		})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "s15-nested-init")

		hc.Run(func(any) { step.Set(1) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "s15-nested-after-swap-remove")
		innerRow := mustFindPinnedNode(t, tree, "inner-row")
		outerRow := mustFindPinnedNode(t, tree, "outer-row")
		if len(tree.pinnedRowIDs) != 2 || tree.pinnedRowIDs[0] != innerRow.id || tree.pinnedRowIDs[1] != outerRow.id {
			t.Fatalf("expected swap-removed pinnedRowIDs=[inner=%d outer=%d], got %v", innerRow.id, outerRow.id, tree.pinnedRowIDs)
		}

		wantInL, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "in-l"))
		wantInR, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "in-r"))
		wantOutR, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "out-r"))

		var gotInL, gotInR, gotOutR Rect
		var seenInL, seenInR, seenOutR bool
		tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold == nil {
				return
			}
			switch n.cold.explicitID {
			case "in-l":
				gotInL, seenInL = nodePrevWindowBounds(tree, n)
			case "in-r":
				gotInR, seenInR = nodePrevWindowBounds(tree, n)
			case "out-r":
				gotOutR, seenOutR = nodePrevWindowBounds(tree, n)
			}
		}
		hc.Run(func(any) { step.Set(2) })
		hc.Frame()
		tree.beforePaintNode = nil
		assertPinnedVerifyOK(t, hc, "s15-nested-migrated-dead-outer")
		if !seenInL || !seenInR || !seenOutR {
			t.Fatalf("beforePaintNode missed nested nodes: inL=%v inR=%v outR=%v", seenInL, seenInR, seenOutR)
		}
		if gotInL != wantInL || gotInR != wantInR || gotOutR != wantOutR {
			t.Fatalf("nested pre-commit nodePrevWindowBounds mismatch: got=(%+v,%+v,%+v) want=(%+v,%+v,%+v)",
				gotInL, gotInR, gotOutR, wantInL, wantInR, wantOutR)
		}

		outerRef2 := NewRef()
		innerRef2 := NewRef()
		outerCtrl2 := NewScrollController()
		innerCtrl2 := NewScrollController()
		root2 := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: outerCtrl2,
			Child:      makeOuterRowFor(outerRef2, innerRef2, innerCtrl2, GlobalKey{}, false),
		}).ID("outer-sv").Ref(outerRef2).Style(NewStyle().Width(360).Height(50).Build())
		hc2 := newPinnedHeadless(t, root2, 960, 140, 1.5)
		tree2 := hc2.win.pipeline.tree
		hc2.Run(func(any) {
			outerCtrl2.ScrollToX(tree2.baseCx(), 137, ScrollOptions{})
			innerCtrl2.ScrollToX(tree2.baseCx(), 0, ScrollOptions{})
		})
		hc2.Frame()
		oRow2 := mustFindPinnedNode(t, tree2, "outer-row")
		iRow2 := mustFindPinnedNode(t, tree2, "inner-row")
		oPR2 := oRow2.pinnedRowCold()
		iPR2 := iRow2.pinnedRowCold()
		wantInnerBase := prevPinnedBaseTransformX(tree2, iRow2, &iPR2.prevProjection)
		commitPinnedPrevFreezes([]pinnedFreezePending{evalPrevPinnedFreeze(tree2, oRow2, oPR2)})
		gotInnerBase := prevPinnedBaseTransformX(tree2, iRow2, &iPR2.prevProjection)
		if gotInnerBase != wantInnerBase {
			t.Fatalf("prevPinnedBaseTransformX after outer freeze = %v, want exact %v", gotInnerBase, wantInnerBase)
		}
		commitPinnedPrevFreezes([]pinnedFreezePending{evalPrevPinnedFreeze(tree2, iRow2, iPR2)})
		if _, _, ok := prevPinnedWindowProj(tree2, iRow2, mustFindPinnedNode(t, tree2, "in-l")); ok {
			t.Fatal("frozen undisplaced start zone (dx==0) must return ok=false")
		}
		if _, _, ok := prevPinnedWindowProj(tree2, iRow2, mustFindPinnedNode(t, tree2, "in-r")); !ok {
			t.Fatal("frozen displaced end zone must return ok=true")
		}
		if z := pinnedChildZoneForPrev(nil, iPR2.prevProjection.geom, nil); z != pinnedZoneCenter {
			t.Fatalf("pinnedChildZoneForPrev(nil, nil) = %v, want center", z)
		}
		if z := pinnedChildZoneForPrev(iRow2, iPR2.prevProjection.geom, oRow2); z != pinnedZoneCenter {
			t.Fatalf("pinnedChildZoneForPrev(non-child) = %v, want center", z)
		}
	})

	t.Run("TwoPassFreezeInlineCap8AndOverflow9", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			count int
		}{
			{"Cap8", 8},
			{"Overflow9", 9},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				scrollRef := NewRef()
				ovScrollRef := NewRef()
				ctrl := NewScrollController()
				gkWrap := NewGlobalKey()
				phase := NewState(0)

				pinStyle := NewStyle().Width(60).Height(20).Background(ColorSurface).Build()
				midStyle := NewStyle().Width(140).Height(20).Background(ColorBackground).Build()

				makeRows := func(prefix string) []Element {
					rows := make([]Element, tc.count)
					for idx := range rows {
						rows[idx] = PinnedRow(
							PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
							Div().Style(pinStyle),
							Div().Style(midStyle),
							Div().Style(midStyle),
							Div().Style(pinStyle),
						).ID(prefix + "-" + string(rune('a'+idx))).Style(NewStyle().Width(400).Height(20).Build())
					}
					return rows
				}

				ovEl := Overlay(OverlaySpec{
					Position: &Point{X: 0, Y: 0},
					Content: func(*Cx) Element {
						return ScrollView(ScrollViewSpec{
							Axis: ScrollAxisHorizontal,
							Child: PinnedRow(
								PinnedRowSpec{ScrollSource: ovScrollRef, StartCount: 1, EndCount: 1},
								Div().Style(pinStyle),
								Div().Style(midStyle),
								Div().Style(midStyle),
								Div().Style(pinStyle),
							).ID("ov-other-domain").Style(NewStyle().Width(400).Height(20).Build()),
						}).Ref(ovScrollRef).Style(NewStyle().Width(240).Height(24).Build())
					},
				})

				root := Func(func(cx *Cx) Element {
					st := phase.Get(cx)
					wrap := Column(makeRows("mig")...).ID("mig-wrap").GlobalKey(gkWrap).Style(NewStyle().Width(400).Build())
					switch st {
					case 0:
						return Column(
							ScrollView(ScrollViewSpec{
								Axis:       ScrollAxisHorizontal,
								Controller: ctrl,
								Child:      wrap,
							}).ID("batch-sv").Ref(scrollRef).Style(NewStyle().Width(260).Height(200).Build()),
							Div().ID("batch-dest").Style(NewStyle().Width(260).Height(200).Build()),
							ovEl,
						).Style(NewStyle().Width(260).Height(420).Build())
					case 1:
						return Column(
							ScrollView(ScrollViewSpec{
								Axis:       ScrollAxisHorizontal,
								Controller: ctrl,
								Child:      Column(makeRows("dead")...).Style(NewStyle().Width(400).Build()),
							}).ID("batch-sv").Ref(scrollRef).Style(NewStyle().Width(260).Height(200).Build()),
							Div().ID("batch-dest").Style(NewStyle().Width(260).Height(200).Build()).Child(wrap),
							ovEl,
						).Style(NewStyle().Width(260).Height(420).Build())
					default:
						return Column(
							Div().ID("batch-dest").Style(NewStyle().Width(260).Height(200).Build()).Child(wrap),
							ovEl,
						).Style(NewStyle().Width(260).Height(420).Build())
					}
				})

				hc := newPinnedHeadless(t, root, 260, 420, 1.5)
				tree := hc.win.pipeline.tree
				hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 85, ScrollOptions{}) })
				hc.Frame()
				assertPinnedVerifyOK(t, hc, "batch-init")

				hc.Run(func(any) { phase.Set(1) })
				hc.Frame()
				assertPinnedVerifyOK(t, hc, "batch-mig-freeze")

				hc.Run(func(any) { phase.Set(2) })
				hc.Frame()
				assertPinnedVerifyOK(t, hc, "batch-dead-freeze")

				deadScrollRef := NewRef()
				deadCtrl := NewScrollController()
				deadRows := make([]Element, tc.count)
				for idx := range deadRows {
					deadRows[idx] = PinnedRow(
						PinnedRowSpec{ScrollSource: deadScrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
						Div().Style(pinStyle),
						Div().Style(midStyle),
						Div().Style(midStyle),
						Div().Style(pinStyle),
					).ID("ds-" + string(rune('a'+idx))).Style(NewStyle().Width(400).Height(20).Build())
				}
				deadRoot := ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: deadCtrl,
					Child:      Column(deadRows...).Style(NewStyle().Width(400).Build()),
				}).ID("ds-sv").Ref(deadScrollRef).Style(NewStyle().Width(260).Height(200).Build())
				hcDead := newPinnedHeadless(t, deadRoot, 260, 220, 1.5)
				treeDead := hcDead.win.pipeline.tree
				hcDead.Run(func(any) { deadCtrl.ScrollToX(treeDead.baseCx(), 85, ScrollOptions{}) })
				hcDead.Frame()
				svDead := mustFindPinnedNode(t, treeDead, "ds-sv")
				want := make([]pinnedFreezePending, tc.count)
				for idx := range tc.count {
					r := mustFindPinnedNode(t, treeDead, "ds-"+string(rune('a'+idx)))
					want[idx] = evalPrevPinnedFreeze(treeDead, r, r.pinnedRowCold())
				}
				freezePrevProjectionForDeadSource(treeDead, svDead)
				for idx := range tc.count {
					r := mustFindPinnedNode(t, treeDead, "ds-"+string(rune('a'+idx)))
					pp := &r.pinnedRowCold().prevProjection
					if !pp.hasFrozenDx || pp.sourceID != 0 ||
						pp.frozenDxStart != want[idx].dxStart || pp.frozenDxEnd != want[idx].dxEnd ||
						pp.frozenNextXFStart != want[idx].nextXFStart || pp.frozenNextXFEnd != want[idx].nextXFEnd {
						t.Fatalf("dead-source freeze row %d mismatch: got=(frozen=%v src=%d dx=%v/%v xf=%v/%v) want=(dx=%v/%v xf=%v/%v)",
							idx, pp.hasFrozenDx, pp.sourceID, pp.frozenDxStart, pp.frozenDxEnd, pp.frozenNextXFStart, pp.frozenNextXFEnd,
							want[idx].dxStart, want[idx].dxEnd, want[idx].nextXFStart, want[idx].nextXFEnd)
					}
				}
			})
		}
	})

	t.Run("UncommittedPanicUnwindAndRecoveryNonMigratingAndReMigrating", func(t *testing.T) {
		t.Parallel()
		for _, remigrate := range []bool{false, true} {
			name := "RecoveryNonMigrating"
			if remigrate {
				name = "RecoveryReMigrating"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				scrollRef := NewRef()
				ctrl := NewScrollController()
				gk := NewGlobalKey()
				slot := NewState(0) // 0=in pinned left, 1=in boxA, 2=in boxB
				pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
				midStyle := NewStyle().Width(180).Height(40).Background(ColorBackground).Build()

				root := Func(func(cx *Cx) Element {
					s := slot.Get(cx)
					var rowLeft, boxA, boxB Element
					item := Div().ID("mig-item").GlobalKey(gk).Style(pinStyle)
					switch s {
					case 0:
						rowLeft = item
					case 1:
						rowLeft = Div().ID("placeholder-l").Style(pinStyle)
						boxA = item
					case 2:
						rowLeft = Div().ID("placeholder-l").Style(pinStyle)
						boxB = item
					}
					return Column(
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisHorizontal,
							Controller: ctrl,
							Child: PinnedRow(
								PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
								rowLeft,
								Div().ID("m0").Style(midStyle),
								Div().ID("m1").Style(midStyle),
								Div().ID("r").Style(pinStyle),
							).ID("row").Style(NewStyle().Width(520).Height(40).Build()),
						}).ID("sv").Ref(scrollRef).Style(NewStyle().Width(340).Height(60).Build()),
						Div().ID("boxA").Style(NewStyle().Width(340).Height(40).Build()).Child(boxA),
						Div().ID("boxB").Style(NewStyle().Width(340).Height(40).Build()).Child(boxB),
					).Style(NewStyle().Width(340).Height(150).Build())
				})

				hc := newPinnedHeadless(t, root, 340, 150, 1)
				tree := hc.win.pipeline.tree
				hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 90, ScrollOptions{}) })
				hc.Frame()
				assertPinnedVerifyOK(t, hc, "unwind-init")

				// Trigger uncommitted panic in Paint (before normalReturn=true) on the migration frame!
				tripped := false
				tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
					if !tripped && n.cold != nil && n.cold.explicitID == "mig-item" {
						tripped = true
						panic("uncommitted-pinned-mig-boom")
					}
				}
				var caught any
				func() {
					defer func() { caught = recover() }()
					hc.Run(func(any) { slot.Set(1) })
					hc.Frame()
				}()
				tree.beforePaintNode = nil
				if caught == nil || !tripped {
					t.Fatalf("expected uncommitted paint panic, caught=%v tripped=%v", caught, tripped)
				}
				// Codex P1-3: migratedPrevOps MUST survive uncommitted unwind for the recovery frame!
				if len(tree.migratedPrevOps) == 0 {
					t.Fatal("migratedPrevOps was prematurely cleared on uncommitted panic unwind")
				}

				if remigrate {
					hc.Run(func(any) { slot.Set(2) })
				}
				hc.Frame()
				assertPinnedVerifyOK(t, hc, "unwind-recovery")
				if len(tree.migratedPrevOps) != 0 {
					t.Fatalf("migratedPrevOps not cleared after committed recovery frame: len=%d", len(tree.migratedPrevOps))
				}
			})
		}
	})

	t.Run("CommittedTailPanicDeferAndWinClosedEarlyReturn", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		ctrl := NewScrollController()
		gk := NewGlobalKey()
		step := NewState(0)
		dupActA := NewAction("pinned.dup.tail.panic", Capability(0))
		dupActB := NewAction("pinned.dup.tail.panic", Capability(1))
		pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(180).Height(40).Background(ColorBackground).Build()

		root := Func(func(cx *Cx) Element {
			st := step.Get(cx)
			item := Div().ID("tail-item").GlobalKey(gk).Style(pinStyle)
			var rowLeft, destChild Element
			if st == 0 {
				rowLeft = item
			} else {
				rowLeft = Div().ID("tail-l").Style(pinStyle).On(dupActA.Handle(func(*Cx) error { return nil }))
				destChild = item.On(dupActB.Handle(func(*Cx) error { return nil }))
			}
			return Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: ctrl,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
						rowLeft,
						Div().ID("tm0").Style(midStyle),
						Div().ID("tm1").Style(midStyle),
						Div().ID("tr").Style(pinStyle),
					).ID("t-row").Style(NewStyle().Width(520).Height(40).Build()),
				}).ID("t-sv").Ref(scrollRef).Style(NewStyle().Width(340).Height(60).Build()),
				Div().ID("t-dest").Style(NewStyle().Width(340).Height(50).Build()).Child(destChild),
			).Style(NewStyle().Width(340).Height(120).Build())
		})

		// Use sync frame with VerifyIncremental disabled on the intentional panic frame so OnError
		// fires inside syncMountedActions strictly AFTER normalReturn=true and BEFORE line 377.
		hc := newPinnedHeadless(t, root, 340, 120, 1)
		tree := hc.win.pipeline.tree
		pipe := hc.win.pipeline
		hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 70, ScrollOptions{}) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "tail-init")

		// Register OnError panic to fire inside syncMountedActions (committed tail after normalReturn=true).
		tailPanicked := false
		hc.win.app.OnError(func(error) {
			if !tailPanicked {
				tailPanicked = true
				panic("committed-tail-sync-actions-boom")
			}
		})
		var tailCaught any
		func() {
			defer func() { tailCaught = recover() }()
			hc.Run(func(any) { step.Set(1) })
			hc.Frame()
		}()
		if tailCaught == nil || !tailPanicked {
			t.Fatalf("expected committed-tail panic, caught=%v panicked=%v", tailCaught, tailPanicked)
		}
		// Defer must have cleared migratedPrevOps because normalReturn was already true!
		if len(tree.migratedPrevOps) != 0 {
			t.Fatalf("committed-tail defer failed to clear migratedPrevOps: len=%d", len(tree.migratedPrevOps))
		}

		// Exercise win.closed early return cleanup (clearPinnedFrameStateOnClose) in runSyncFrameBody.
		row := mustFindPinnedNode(t, tree, "t-row")
		pipe.markPinnedPrevDirty(row)
		tree.migratedPrevOps = map[NodeID][]migratedPrevOp{row.id: {{shiftX: 10}}}
		hc.win.closed = true
		pipe.runSyncFrameBody(root, 340, 120, 1)
		if len(pipe.dirtyPinnedPrev) != 0 || row.pinnedRowCold().inDirtyPrev || len(tree.migratedPrevOps) != 0 {
			t.Fatalf("clearPinnedFrameStateOnClose did not clear state: dirty=%d inDirty=%v ops=%d",
				len(pipe.dirtyPinnedPrev), row.pinnedRowCold().inDirtyPrev, len(tree.migratedPrevOps))
		}
	})

	t.Run("SameFrameParentAndChildIndependentMigrationChain", func(t *testing.T) {
		t.Parallel()
		srcRef := NewRef()
		destScrollRef := NewRef()
		srcCtrl := NewScrollController()
		destCtrl := NewScrollController()
		gkParent := NewGlobalKey()
		gkChild := NewGlobalKey()
		gkWrap := NewGlobalKey()
		gkWrapChild := NewGlobalKey()
		migrated := NewState(false)

		pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(180).Height(40).Background(ColorBackground).Build()

		// Two independent same-frame parent+child migration pairs:
		// 1) parent PinnedRow (gkParent) + its pinned left child (gkChild): parent migrates first,
		//    then capturePinnedRowReorderedPrevOps chains child onto t.migratedPrevOps[parent.id].
		// 2) parent wrapper Div inside pinned left zone (gkWrap) + its inner child (gkWrapChild):
		//    parent migrates to destA first, then child independently migrates to destB and walks
		//    through parent hitting t.migratedPrevOps[cur.id] directly inside captureMigratedPrevOps.
		root := Func(func(cx *Cx) Element {
			mig := migrated.Get(cx)
			childLeaf := Div().ID("mig-ch-leaf").GlobalKey(gkChild).Style(pinStyle)
			wrapLeaf := Div().ID("mig-wrap-leaf").GlobalKey(gkWrapChild).Style(NewStyle().Width(30).Height(20).Build())
			if !mig {
				wrapParent := Div().ID("mig-wrap-parent").GlobalKey(gkWrap).Style(pinStyle).Child(wrapLeaf)
				parentRow := PinnedRow(
					PinnedRowSpec{ScrollSource: srcRef, StartCount: 2, EndCount: 1, PinSurface: ColorSurface},
					childLeaf,
					wrapParent,
					Div().ID("cm0").Style(midStyle),
					Div().ID("cm1").Style(midStyle),
					Div().ID("cr").Style(pinStyle),
				).ID("mig-parent-row").GlobalKey(gkParent).Style(NewStyle().Width(600).Height(40).Build())
				return Column(
					Div().ID("dest-parent").Style(NewStyle().Width(360).Height(50).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: destCtrl,
						Child:      Div().ID("dest-child-slot").Style(NewStyle().Width(600).Height(50).Build()),
					}).ID("dest-sv").Ref(destScrollRef).Style(NewStyle().Width(360).Height(50).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: srcCtrl,
						Child:      parentRow,
					}).ID("src-sv").Ref(srcRef).Style(NewStyle().Width(360).Height(60).Build()),
				).Style(NewStyle().Width(360).Height(180).Build())
			}

			// Migration frame: dest-parent appears BEFORE dest-sv so parent migrations run first.
			migratedParentRow := PinnedRow(
				PinnedRowSpec{ScrollSource: srcRef, StartCount: 2, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("ph-0").Style(pinStyle),
				Div().ID("ph-1").Style(pinStyle),
				Div().ID("cm0").Style(midStyle),
				Div().ID("cm1").Style(midStyle),
				Div().ID("cr").Style(pinStyle),
			).ID("mig-parent-row").GlobalKey(gkParent).Style(NewStyle().Width(600).Height(40).Build())
			migratedWrapParent := Div().ID("mig-wrap-parent").GlobalKey(gkWrap).Style(pinStyle)
			return Column(
				Row(migratedParentRow, migratedWrapParent).ID("dest-parent").Style(NewStyle().Width(360).Height(50).Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: destCtrl,
					Child:      Row(childLeaf, wrapLeaf).ID("dest-child-slot").Style(NewStyle().Width(600).Height(50).Build()),
				}).ID("dest-sv").Ref(destScrollRef).Style(NewStyle().Width(360).Height(50).Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: srcCtrl,
					Child:      Div().ID("src-empty").Style(NewStyle().Width(600).Height(40).Build()),
				}).ID("src-sv").Ref(srcRef).Style(NewStyle().Width(360).Height(60).Build()),
			).Style(NewStyle().Width(360).Height(180).Build())
		})

		hc := newPinnedHeadless(t, root, 360, 180, 1.5)
		tree := hc.win.pipeline.tree
		hc.Run(func(any) {
			srcCtrl.ScrollToX(tree.baseCx(), 110, ScrollOptions{})
			destCtrl.ScrollToX(tree.baseCx(), 45, ScrollOptions{})
		})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "chain-mig-init")

		parentRowNode := mustFindPinnedNode(t, tree, "mig-parent-row")
		childLeafNode := mustFindPinnedNode(t, tree, "mig-ch-leaf")
		wrapParentNode := mustFindPinnedNode(t, tree, "mig-wrap-parent")
		wrapLeafNode := mustFindPinnedNode(t, tree, "mig-wrap-leaf")

		wantParentPrev, okP := nodeWindowBounds(tree, parentRowNode)
		wantChildPrev, okC := nodeWindowBounds(tree, childLeafNode)
		wantWrapPrev, okW := nodeWindowBounds(tree, wrapParentNode)
		wantWrapLeafPrev, okWL := nodeWindowBounds(tree, wrapLeafNode)
		if !okP || !okC || !okW || !okWL {
			t.Fatalf("missing initial window bounds: p=%v c=%v w=%v wl=%v", okP, okC, okW, okWL)
		}

		var gotParentPrev, gotChildPrev, gotWrapPrev, gotWrapLeafPrev Rect
		var gotChildOpsLen, gotWrapLeafOpsLen int
		checked := false
		tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if checked || n != childLeafNode {
				return
			}
			checked = true
			gotParentPrev, _ = nodePrevWindowBounds(tree, parentRowNode)
			gotChildPrev, _ = nodePrevWindowBounds(tree, childLeafNode)
			gotWrapPrev, _ = nodePrevWindowBounds(tree, wrapParentNode)
			gotWrapLeafPrev, _ = nodePrevWindowBounds(tree, wrapLeafNode)
			gotChildOpsLen = len(tree.migratedPrevOps[childLeafNode.id])
			gotWrapLeafOpsLen = len(tree.migratedPrevOps[wrapLeafNode.id])
		}

		hc.Run(func(any) { migrated.Set(true) })
		hc.Frame()
		tree.beforePaintNode = nil
		assertPinnedVerifyOK(t, hc, "chain-mig-frame")

		if !checked {
			t.Fatal("expected migration frame beforePaintNode check to run")
		}
		if gotChildOpsLen < 2 || gotWrapLeafOpsLen < 2 {
			t.Fatalf("expected chained migratedPrevOps (>=2 ops) for both migrated children, got child=%d wrapLeaf=%d",
				gotChildOpsLen, gotWrapLeafOpsLen)
		}
		if !rectBitsEqual(gotParentPrev, wantParentPrev) ||
			!rectBitsEqual(gotChildPrev, wantChildPrev) ||
			!rectBitsEqual(gotWrapPrev, wantWrapPrev) ||
			!rectBitsEqual(gotWrapLeafPrev, wantWrapLeafPrev) {
			t.Fatalf("chained migration prevWindowBounds mismatch:\n  parent=%+v want %+v\n  child=%+v want %+v\n  wrap=%+v want %+v\n  wrapLeaf=%+v want %+v",
				gotParentPrev, wantParentPrev, gotChildPrev, wantChildPrev, gotWrapPrev, wantWrapPrev, gotWrapLeafPrev, wantWrapLeafPrev)
		}
	})
}

// T19: Visibility Observer integration — flagClips on PinnedRow accumulates staticClip
// before pinned shift/occluder, Margin preload, all 3 zero-area sentinel classes under
// half-open occluders, and pinnedOccluderSet cap=4/5 heap slow path.
func TestPinnedRowVisibilityObserverIntegration(t *testing.T) {
	t.Parallel()

	t.Run("FlagClipsStaticClipAndMarginPreload", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		ctrl := NewScrollController()
		var preloadInfo VisibilityInfo
		var clipPinInfo VisibilityInfo
		pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
		midStyle := NewStyle().Width(100).Height(40).Background(ColorBackground).Build()

		// ScrollView viewport is 300px wide; PinnedRow has OverflowHidden (flagClips) and width 600px.
		// Preload target sits at X=[320, 360] (20px past viewport right edge 300): with Margin 40 it MUST be visible!
		root := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: ctrl,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("vis-l").Style(pinStyle).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
					clipPinInfo = info
				}),
				Div().ID("vis-m0").Style(NewStyle().Width(240).Height(40).Build()),
				Div().ID("vis-preload").Style(NewStyle().Width(40).Height(40).Build()).OnVisibilityChange(
					VisibilityOptions{Margin: UniformMargins(40)},
					func(_ *Cx, info VisibilityInfo) { preloadInfo = info },
				),
				Div().ID("vis-m1").Style(midStyle),
				Div().ID("vis-r").Style(pinStyle),
			).ID("vis-row").Style(NewStyle().Width(540).Height(40).OverflowHidden().Build()),
		}).ID("vis-sv").Ref(scrollRef).Style(NewStyle().Width(300).Height(80).Build())

		hc := newPinnedHeadless(t, root, 300, 80, 1)
		tree := hc.win.pipeline.tree
		assertPinnedVerifyOK(t, hc, "vis-init")
		if !clipPinInfo.Visible || clipPinInfo.Ratio < 0.99 {
			t.Fatalf("pinned left child should be fully visible initially: %+v", clipPinInfo)
		}
		// At offset=0: vis-preload is at X=[320,360], right pinned occluder is at X=[220,300],
		// expanded viewport with Margin 40 is [-40, 340], so [320,340] is unoccluded -> Visible=true!
		if !preloadInfo.Visible || preloadInfo.Ratio <= 0 {
			t.Fatalf("Margin=40 preload target at [320,360] past vp=300 should be visible (no rowPad64 truncation): %+v", preloadInfo)
		}
		// Scroll right by 100 so vis-preload moves to window X=[220,260], completely behind right occluder [220,300]!
		hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 100, ScrollOptions{}) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "vis-occluded")
		if preloadInfo.Visible {
			t.Fatalf("vis-preload moved under right pinned occluder [220,300] must become invisible: %+v", preloadInfo)
		}
	})

	t.Run("ThreeZeroAreaSentinelClassesAndHalfOpenEdges", func(t *testing.T) {
		t.Parallel()
		var occs pinnedOccluderSet
		occs.add(rect64{x0: 0, y0: 0, x1: 80, y1: 100})
		occs.add(rect64{x0: 220, y0: 0, x1: 300, y1: 100})

		// 1. Point sentinel (0x0): half-open [0, 80) covers x=0 and x=79.5, survives at x=80 and x=150.
		if sentinelSurvivesOccluders(rect64{x0: 0, y0: 10, x1: 0, y1: 10}, &occs) {
			t.Fatal("point sentinel at x=0 (inclusive left edge) must be covered")
		}
		if !sentinelSurvivesOccluders(rect64{x0: 80, y0: 10, x1: 80, y1: 10}, &occs) {
			t.Fatal("point sentinel at x=80 (exclusive right edge) must survive")
		}
		// 2. Vertical line sentinel (0 x 50): inside [0,80) covered; at x=80 survives; partially uncovered in Y survives.
		if sentinelSurvivesOccluders(rect64{x0: 40, y0: 10, x1: 40, y1: 60}, &occs) {
			t.Fatal("vertical sentinel fully inside occluder must be covered")
		}
		if !sentinelSurvivesOccluders(rect64{x0: 40, y0: 50, x1: 40, y1: 120}, &occs) {
			t.Fatal("vertical sentinel extending past occluder y1 must survive")
		}
		if !sentinelSurvivesOccluders(rect64{x0: 80, y0: 10, x1: 80, y1: 60}, &occs) {
			t.Fatal("vertical sentinel at exclusive edge x=80 must survive")
		}
		// 3. Horizontal line sentinel (W x 0): fully inside [0,80) covered; spanning [60,100] survives.
		if sentinelSurvivesOccluders(rect64{x0: 10, y0: 20, x1: 70, y1: 20}, &occs) {
			t.Fatal("horizontal sentinel fully inside [0,80) must be covered")
		}
		if !sentinelSurvivesOccluders(rect64{x0: 60, y0: 20, x1: 100, y1: 20}, &occs) {
			t.Fatal("horizontal sentinel spanning past x=80 must survive")
		}

		// Live headless check of all 3 sentinel classes inside center zone of an active PinnedRow.
		scrollRef := NewRef()
		ctrl := NewScrollController()
		var ptVis, hVis, vVis VisibilityInfo
		pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
		root := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: ctrl,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().Style(pinStyle),
				Row(
					Div().Style(NewStyle().Width(40).Height(40).Build()),
					Div().ID("s-pt").Style(NewStyle().Width(0).Height(0).Build()).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) { ptVis = info }),
					Div().ID("s-v").Style(NewStyle().Width(0).Height(20).Build()).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) { vVis = info }),
					Div().ID("s-h").Style(NewStyle().Width(20).Height(0).Build()).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) { hVis = info }),
					Div().Style(NewStyle().Width(300).Height(40).Build()),
				).Style(NewStyle().Width(360).Height(40).Build()),
				Div().Style(pinStyle),
			).Style(NewStyle().Width(520).Height(40).Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(300).Height(80).Build())

		hc := newPinnedHeadless(t, root, 300, 80, 1)
		tree := hc.win.pipeline.tree
		assertPinnedVerifyOK(t, hc, "sentinels-visible")
		if !ptVis.Visible || !vVis.Visible || !hVis.Visible {
			t.Fatalf("all 3 sentinels should be visible at X=120..140: pt=%+v v=%+v h=%+v", ptVis, vVis, hVis)
		}
		// Scroll by 70 -> X=120..140 shifts to 50..70, completely under left occluder [0,80).
		hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 70, ScrollOptions{}) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "sentinels-occluded")
		if ptVis.Visible || vVis.Visible || hVis.Visible {
			t.Fatalf("all 3 sentinels under left occluder [0,80) must be invisible: pt=%+v v=%+v h=%+v", ptVis, vVis, hVis)
		}
	})

	t.Run("PinnedOccluderSetCap4And5HeapSlowPath", func(t *testing.T) {
		t.Parallel()
		// Direct unit test hitting cap=4 inline fill + cap=5/6 extra spill + overlapping union area.
		var occs pinnedOccluderSet
		occs.add(rect64{x0: 0, y0: 0, x1: 0, y1: 10}) // empty ignored
		occs.add(rect64{x0: 0, y0: 0, x1: 20, y1: 50})
		occs.add(rect64{x0: 10, y0: 10, x1: 30, y1: 60})
		occs.add(rect64{x0: 40, y0: 0, x1: 50, y1: 40})
		occs.add(rect64{x0: 40, y0: 50, x1: 50, y1: 80})  // 4th -> fills inline[3]
		occs.add(rect64{x0: 60, y0: 0, x1: 70, y1: 100})  // 5th -> spills to extra[0]
		occs.add(rect64{x0: 65, y0: 20, x1: 80, y1: 100}) // 6th -> spills to extra[1]
		if occs.len() != 6 || len(occs.extra) != 2 {
			t.Fatalf("occluder set slow path mismatch: len=%d extra=%d", occs.len(), len(occs.extra))
		}
		area := occludedUnionArea(rect64{x0: 0, y0: 0, x1: 100, y1: 100}, &occs)
		// [0,10]:500 + [10,20]:600 + [20,30]:500 + [40,50]:(40+30)*10=700 + [60,65]:500 + [65,70]:500 + [70,80]:800 = 4100.
		if math.Abs(area-4100) > 1e-6 {
			t.Fatalf("occludedUnionArea = %v, want 4100", area)
		}

		// Live 3-nested active two-sided PinnedRows on 3 distinct ScrollViews -> 6 occluders in observer!
		ref1, ref2, ref3 := NewRef(), NewRef(), NewRef()
		var nestedVis VisibilityInfo
		p1 := NewStyle().Width(20).Height(40).Background(ColorSurface).Build()
		innerRow := PinnedRow(
			PinnedRowSpec{ScrollSource: ref3, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
			Div().Style(p1),
			Div().ID("obs-deep-center").Style(NewStyle().Width(200).Height(40).Build()).OnVisibilityChange(
				VisibilityOptions{Threshold: 0.1},
				func(_ *Cx, info VisibilityInfo) { nestedVis = info },
			),
			Div().Style(p1),
		).Style(NewStyle().Width(240).Height(40).Build())
		midRow := PinnedRow(
			PinnedRowSpec{ScrollSource: ref2, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
			Div().Style(p1),
			ScrollView(ScrollViewSpec{Axis: ScrollAxisHorizontal, Child: innerRow}).Ref(ref3).Style(NewStyle().Width(200).Height(40).Build()),
			Div().Style(p1),
		).Style(NewStyle().Width(240).Height(40).Build())
		outerRow := PinnedRow(
			PinnedRowSpec{ScrollSource: ref1, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
			Div().Style(p1),
			ScrollView(ScrollViewSpec{Axis: ScrollAxisHorizontal, Child: midRow}).Ref(ref2).Style(NewStyle().Width(200).Height(40).Build()),
			Div().Style(p1),
		).Style(NewStyle().Width(240).Height(40).Build())
		root := ScrollView(ScrollViewSpec{Axis: ScrollAxisHorizontal, Child: outerRow}).Ref(ref1).Style(NewStyle().Width(200).Height(60).Build())

		hc := newPinnedHeadless(t, root, 200, 60, 1)
		assertPinnedVerifyOK(t, hc, "nested-6-occluders")
		if !nestedVis.Visible || nestedVis.Ratio <= 0 || nestedVis.Ratio >= 1 {
			t.Fatalf("expected partial visibility under 6 nested pinned occluders, got %+v", nestedVis)
		}
	})

	t.Run("ViewportInnerGapsOccludedWhileOuterMarginPreloadPreserved", func(t *testing.T) {
		t.Parallel()
		// 1. Direct unit check of addPinnedCenterOccluders gap extension bounded by [srcWinLeft, srcWinRight].
		geomGap := pinnedRowGeom{
			hasStart: true, hasEnd: true,
			startMinX: 40, startMaxX: 120, startW: 80,
			endMinX: 180, endMaxX: 260, endW: 80,
		}
		mGap := computePinnedRowMetricsFromState(
			geomGap,
			Rect{X: 40, Y: 0, Width: 220, Height: 40},
			Rect{X: 40, Y: 0, Width: 220, Height: 40},
			Rect{X: 0, Y: 0, Width: 300, Height: 40},
			0, 1, 0,
		)
		var occs pinnedOccluderSet
		addPinnedCenterOccluders(&occs, mGap)
		if occs.len() != 2 {
			t.Fatalf("expected 2 gap-aligned occluders, got %d", occs.len())
		}
		if occs.at(0).x0 != 0 || occs.at(0).x1 != 120 {
			t.Fatalf("left occluder = [%v,%v], want [0,120] covering viewport gap [0,40]", occs.at(0).x0, occs.at(0).x1)
		}
		if occs.at(1).x0 != 180 || occs.at(1).x1 != 300 {
			t.Fatalf("right occluder = [%v,%v], want [180,300] covering viewport gap [260,300]", occs.at(1).x0, occs.at(1).x1)
		}

		// 2. End-to-end headless verification:
		// ScrollView width=300, content width=600, PinnedRow indented at [40, 560] (width=520).
		// At offset=0: left pinned=[40,110] leaves left viewport gap [0,40];
		//   - gap-left in [10,30] MUST be invisible (aligned with Paint/HitTest/Inspect.VisibleRect);
		//   - preload-left in [-30,-10] with Margin=40 MUST stay visible (outer preload preserved).
		// At offset=300: right pinned=[190,260] (window) leaves right viewport gap [260,300];
		//   - gap-right at content [570,590] -> window [270,290] MUST be invisible;
		//   - preload-right at content [610,630] -> window [310,330] with Margin=40 MUST stay visible.
		scrollRef := NewRef()
		ctrl := NewScrollController()
		var gapLeftVis, preloadLeftVis, centerVis, gapRightVis, preloadRightVis VisibilityInfo
		pinStyle := NewStyle().Width(70).Height(40).Background(ColorSurface).Build()

		centerZone := Row(
			Div().ID("gap-left").
				Style(NewStyle().Width(20).Height(40).MarginLeft(-100).MarginRight(80).Build()).
				OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) { gapLeftVis = info }),
			Div().ID("preload-left").
				Style(NewStyle().Width(20).Height(40).MarginLeft(-140).MarginRight(120).Build()).
				OnVisibilityChange(VisibilityOptions{Margin: UniformMargins(40)}, func(_ *Cx, info VisibilityInfo) { preloadLeftVis = info }),
			Div().ID("center-ok").
				Style(NewStyle().Width(40).Height(40).MarginLeft(10).Build()).
				OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) { centerVis = info }),
			Div().ID("gap-right").
				Style(NewStyle().Width(20).Height(40).MarginLeft(410).MarginRight(-430).Build()).
				OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) { gapRightVis = info }),
			Div().ID("preload-right").
				Style(NewStyle().Width(20).Height(40).MarginLeft(450).MarginRight(-470).Build()).
				OnVisibilityChange(VisibilityOptions{Margin: UniformMargins(40)}, func(_ *Cx, info VisibilityInfo) { preloadRightVis = info }),
		).Style(NewStyle().Width(380).Height(40).Build())

		root := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: ctrl,
			Child: Div().Style(NewStyle().Width(600).Height(40).Build()).Child(
				PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
					Div().ID("gap-pin-l").Style(pinStyle),
					centerZone,
					Div().ID("gap-pin-r").Style(pinStyle),
				).ID("gap-row").Style(NewStyle().Width(520).Height(40).MarginLeft(40).Build()),
			),
		}).ID("gap-sv").Ref(scrollRef).Style(NewStyle().Width(300).Height(80).Build())

		hc := newPinnedHeadless(t, root, 300, 80, 1)
		tree := hc.win.pipeline.tree
		assertPinnedVerifyOK(t, hc, "gap-init")

		if !isPinnedRowActive(mustFindPinnedNode(t, tree, "gap-row")) {
			t.Fatal("gap-row must be active")
		}
		gapLeftNode := mustFindPinnedNode(t, tree, "gap-left")
		if vis := nodeWindowVisibleRect(tree, gapLeftNode); !vis.Empty() {
			t.Fatalf("gap-left should be clipped out of VisibleRect, got %+v", vis)
		}
		if hit := hitTestTree(tree, Point{X: 20, Y: 20}); hit == gapLeftNode {
			t.Fatal("gap-left in viewport left gap must not be hit-testable")
		}
		if gapLeftVis.Visible {
			t.Fatalf("gap-left inside [srcWinLeft=0, lMin=40] gap must be occluded: %+v", gapLeftVis)
		}
		if !preloadLeftVis.Visible || preloadLeftVis.Ratio <= 0 {
			t.Fatalf("preload-left in [-30,-10] with Margin=40 must remain visible (no over-occlusion): %+v", preloadLeftVis)
		}
		if !centerVis.Visible {
			t.Fatalf("center-ok in open channel must be visible: %+v", centerVis)
		}

		// Scroll to max right (offset=300): right pinned occupies [190,260], leaving right gap [260,300].
		hc.Run(func(any) { ctrl.ScrollToX(tree.baseCx(), 300, ScrollOptions{}) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "gap-right-end")

		gapRightNode := mustFindPinnedNode(t, tree, "gap-right")
		if vis := nodeWindowVisibleRect(tree, gapRightNode); !vis.Empty() {
			t.Fatalf("gap-right should be clipped out of VisibleRect, got %+v", vis)
		}
		if hit := hitTestTree(tree, Point{X: 280, Y: 20}); hit == gapRightNode {
			t.Fatal("gap-right in viewport right gap must not be hit-testable")
		}
		if gapRightVis.Visible {
			t.Fatalf("gap-right inside [rMax_win=260, srcWinRight=300] gap must be occluded: %+v", gapRightVis)
		}
		if !preloadRightVis.Visible || preloadRightVis.Ratio <= 0 {
			t.Fatalf("preload-right in [310,330] with Margin=40 must remain visible (no over-occlusion): %+v", preloadRightVis)
		}
	})
}

// T20: Invalid counts (negative normalized to 0, full counts degenerating,
// math.MaxInt overflow guards) and nil / emptySlotSingleton child slots.
func TestPinnedRowInvalidCountsOverflowAndNilSlots(t *testing.T) {
	t.Parallel()
	pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()

	t.Run("NegativeFullAndMaxIntOverflowCounts", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name         string
			start, end   int
			wantActive   bool
			wantOverflow bool
		}{
			{name: "NegativeBoth", start: -5, end: -3, wantActive: false},
			{name: "NegativeStartValidEnd", start: -4, end: 1, wantActive: true},
			{name: "ValidStartNegativeEnd", start: 1, end: -7, wantActive: true},
			{name: "FullCountsEqualLen", start: 2, end: 2, wantActive: false, wantOverflow: true},
			{name: "MaxIntStartPlus1", start: math.MaxInt, end: 1, wantActive: false, wantOverflow: true},
			{name: "1PlusMaxIntEnd", start: 1, end: math.MaxInt, wantActive: false, wantOverflow: true},
			{name: "MaxIntBoth", start: math.MaxInt, end: math.MaxInt, wantActive: false, wantOverflow: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				scrollRef := NewRef()
				root := ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: scrollRef, StartCount: tc.start, EndCount: tc.end, PinSurface: ColorSurface},
						Div().Style(pinStyle),
						Div().Style(midStyle),
						Div().Style(midStyle),
						Div().Style(pinStyle),
					).ID("cnt-row").Style(NewStyle().Width(560).Height(40).Build()),
				}).Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())

				hc := newTestCore(t, root, withSize(360, 80), withDirection(LayoutDirection(corebridge.LayoutDirectionLeftToRight)), withVerifyIncremental(true))
				assertPinnedVerifyOK(t, hc, tc.name)
				row := mustFindPinnedNode(t, hc.win.pipeline.tree, "cnt-row")
				pr := row.pinnedRowCold()
				if isPinnedRowActive(row) != tc.wantActive {
					t.Fatalf("%s: active=%v want %v (geom=%+v)", tc.name, isPinnedRowActive(row), tc.wantActive, pr.geom)
				}
				rawGeom := computePinnedRowGeom(row, pr.startCount, pr.endCount, dirRow)
				if rawGeom.overflowedCounts != tc.wantOverflow {
					t.Fatalf("%s: rawGeom.overflowedCounts=%v want %v", tc.name, rawGeom.overflowedCounts, tc.wantOverflow)
				}
				if tc.start < 0 && pr.startCount != 0 {
					t.Fatalf("%s: negative StartCount not normalized: got %d", tc.name, pr.startCount)
				}
				if tc.end < 0 && pr.endCount != 0 {
					t.Fatalf("%s: negative EndCount not normalized: got %d", tc.name, pr.endCount)
				}
			})
		}
	})

	t.Run("NilAndEmptySlotSingletonChildrenCountOnlyReconciled", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				nil,
				When(false, Div().Style(pinStyle)),
				Div().ID("real-l").Style(pinStyle),
				nil,
				Div().ID("real-m0").Style(midStyle),
				emptySlotSingleton,
				Div().ID("real-m1").Style(midStyle),
				Div().ID("real-r").Style(pinStyle),
				nil,
			).ID("slot-row").Style(NewStyle().Width(560).Height(40).Build()),
		}).Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())

		hc := newTestCore(t, root, withSize(360, 80), withDirection(LayoutDirection(corebridge.LayoutDirectionLeftToRight)), withVerifyIncremental(true))
		hc.SendWheel(corebridge.WheelInput{PositionX: 180, PositionY: 20, DeltaX: 100})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "nil-empty-slots")
		tree := hc.win.pipeline.tree
		row := mustFindPinnedNode(t, tree, "slot-row")
		if len(row.children) != 4 || !isPinnedRowActive(row) {
			t.Fatalf("expected 4 reconciled children and active row, got len=%d active=%v", len(row.children), isPinnedRowActive(row))
		}
		lb, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "real-l"))
		rb, _ := nodeWindowBounds(tree, mustFindPinnedNode(t, tree, "real-r"))
		if lb.X != 0 || rb.X != 280 {
			t.Fatalf("real pinned children not stuck with nil/empty slots: l=%+v r=%+v", lb, rb)
		}
	})
}

// T21: All 23 PinnedRowElement builder methods on nil receiver & non-nil receiver,
// PaintBindings clearing, and pruneInteract / pruneObserverConfig restoring interact == nil.
func TestPinnedRowElementBuilderAPIAndNilGuards(t *testing.T) {
	t.Parallel()
	act := NewAction("pinned.test.act", Capability(0))
	handler := act.Handle(func(*Cx) error { return nil })
	st := NewStyle().Width(100).Height(40).Build()
	ref := NewRef()
	gk := NewGlobalKey()
	childA := Div()
	childB := Div()

	// 1. All 23 chained methods on (*PinnedRowElement)(nil) must return nil without panicking.
	var nilRow *PinnedRowElement
	if !nilRow.isNilElem() {
		t.Fatal("nilRow.isNilElem() must be true")
	}
	if nilRow.Style(st) != nil ||
		nilRow.Paint(PaintBindings{Background: NewState(ColorSurface)}) != nil ||
		nilRow.Ref(ref) != nil ||
		nilRow.ID("id") != nil ||
		nilRow.ScopeID("scope") != nil ||
		nilRow.Key("k") != nil ||
		nilRow.GlobalKey(gk) != nil ||
		nilRow.Private() != nil ||
		nilRow.Disabled(true) != nil ||
		nilRow.Child(childA) != nil ||
		nilRow.Children(childA, childB) != nil ||
		nilRow.Focusable(true) != nil ||
		nilRow.OnClick(func(*Cx) {}) != nil ||
		nilRow.OnDoubleClick(func(*Cx) {}) != nil ||
		nilRow.OnPointer(func(*Cx, PointerEvent) bool { return false }) != nil ||
		nilRow.OnDrag(func(*Cx, DragEvent) {}) != nil ||
		nilRow.OnContextMenu(func(*Cx, ContextMenuEvent) bool { return false }) != nil ||
		nilRow.OnKeyDown(func(*Cx, KeyEvent) bool { return false }) != nil ||
		nilRow.OnWheel(func(*Cx, WheelEvent) bool { return false }) != nil ||
		nilRow.On(handler) != nil ||
		nilRow.Action(act) != nil ||
		nilRow.OnSizeChange(func(*Cx, Size) {}) != nil ||
		nilRow.OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {}) != nil {
		t.Fatal("every chained method on nil *PinnedRowElement must return nil")
	}

	// 2. Non-nil chaining, nil-handler no-ops before interact alloc, Paint clearing, and pruneInteract / pruneObserverConfig.
	el := PinnedRow(PinnedRowSpec{ScrollSource: ref, StartCount: 1, EndCount: 1, PinSurface: ColorSurface, PinShadow: true})
	if el.isNilElem() {
		t.Fatal("non-nil PinnedRowElement reported isNilElem() == true")
	}
	// Passing nil handlers when interact == nil must not allocate interact.
	el.OnClick(nil).
		OnDoubleClick(nil).
		OnPointer(nil).
		OnDrag(nil).
		OnContextMenu(nil).
		OnKeyDown(nil).
		OnWheel(nil).
		On(ActionHandler{}).
		Action(nil).
		OnSizeChange(nil).
		OnVisibilityChange(VisibilityOptions{}, nil)
	if el.interact != nil {
		t.Fatal("nil handlers on fresh PinnedRowElement must not allocate interact")
	}

	// Populate all fields and verify.
	el.Style(st).
		Paint(PaintBindings{Background: NewState(ColorSurface)}).
		Ref(ref).
		ID("pr-id").
		ScopeID("pr-scope").
		Key("pr/key").
		GlobalKey(gk).
		Private().
		Disabled(true).
		Focusable(true).
		Child(childA).
		Children(nil, childB).
		OnClick(func(*Cx) {}).
		OnDoubleClick(func(*Cx) {}).
		OnPointer(func(*Cx, PointerEvent) bool { return false }).
		OnDrag(func(*Cx, DragEvent) {}).
		OnContextMenu(func(*Cx, ContextMenuEvent) bool { return false }).
		OnKeyDown(func(*Cx, KeyEvent) bool { return false }).
		OnWheel(func(*Cx, WheelEvent) bool { return false }).
		Action(act).
		OnSizeChange(func(*Cx, Size) {}).
		OnVisibilityChange(VisibilityOptions{Threshold: 0.5}, func(*Cx, VisibilityInfo) {})

	if el.paint == nil || el.ref != ref || el.id != "pr-id" || el.scopeID != "pr-scope" ||
		!el.hasKey || el.key != "pr/key" || el.globalKey != gk || !el.private || !el.disabled || !el.focusable ||
		len(el.children) != 3 || el.interact == nil || el.interact.observer == nil {
		t.Fatalf("unexpected populated PinnedRowElement state: %+v", el)
	}

	// Paint(PaintBindings{}) must clear el.paint.
	el.Paint(PaintBindings{})
	if el.paint != nil {
		t.Fatal("Paint(PaintBindings{}) must clear el.paint to nil")
	}

	// Clearing every handler & observer must prune observer and restore el.interact == nil.
	el.OnClick(nil).
		OnDoubleClick(nil).
		OnPointer(nil).
		OnDrag(nil).
		OnContextMenu(nil).
		OnKeyDown(nil).
		OnWheel(nil).
		Action(nil).
		OnSizeChange(nil).
		OnVisibilityChange(VisibilityOptions{}, nil)
	if el.interact != nil {
		t.Fatalf("clearing all handlers/observers must restore el.interact == nil, got %+v", el.interact)
	}

	// Also verify On(validHandler) allocates interact and preserves handler.
	el.On(handler)
	if el.interact == nil || len(el.interact.actionHandlers) != 1 {
		t.Fatalf("On(valid) failed: interact=%+v", el.interact)
	}
	// Verify OnVisibilityChange with nil when interact != nil but observer == nil is safe.
	el.OnVisibilityChange(VisibilityOptions{}, nil)
	if el.interact.observer != nil {
		t.Fatal("OnVisibilityChange(nil) should not allocate observer")
	}
}

// --- #C Deep Closure Regression Suite (DE-2=2B + P0-1..4 + P1-1..5 + P2-2..3) ---

func TestPinnedRowDeepClosure_DE2_2B_SameLayer25DFailClosed(t *testing.T) {
	t.Parallel()
	pinStyle := NewStyle().Width(70).Height(40).Shrink(0).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(380).Height(40).Shrink(0).Background(ColorBackground).Build()

	t.Run("FourSameLayerPositionsFailClosed", func(t *testing.T) {
		t.Parallel()
		for _, pos := range []string{"row_self", "between_src_and_row", "src_self", "above_src"} {
			scrollRef := NewRef()
			rowSB := NewStyle().Width(520).Height(44)
			if pos == "row_self" {
				rowSB = rowSB.ScaleEffect(1.2)
			}
			rowEl := PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface, PinShadow: true},
				Div().ID("p-l").Style(pinStyle),
				Div().ID("p-c").Style(midStyle),
				Div().ID("p-r").Style(pinStyle),
			).ID("row").Style(rowSB.Build())

			var svChild Element = rowEl
			if pos == "between_src_and_row" {
				svChild = Div(rowEl).Style(NewStyle().Width(520).Height(44).RotationEffect(0.2).Build())
			}
			svSB := NewStyle().Width(320).Height(80)
			if pos == "src_self" {
				svSB = svSB.ScaleEffect(1.1)
			}
			svEl := ScrollView(ScrollViewSpec{
				Axis:  ScrollAxisHorizontal,
				Child: svChild,
			}).ID("sv").Ref(scrollRef).Style(svSB.Build())

			var root Element = svEl
			if pos == "above_src" {
				root = Div(svEl).Style(NewStyle().Width(360).Height(100).RotationEffect(0.15).Build())
			}
			hc := newPinnedHeadless(t, root, 400, 120, 1)
			assertPinnedVerifyOK(t, hc, pos+"-init")
			row := mustFindPinnedNode(t, hc.win.pipeline.tree, "row")
			if isPinnedRowActive(row) {
				t.Fatalf("%s: expected PinnedRow fail-closed under same-layer 2.5D", pos)
			}
			hc.SendWheel(corebridge.WheelInput{PositionX: 160, PositionY: 40, DeltaX: 100})
			hc.Frame()
			assertPinnedVerifyOK(t, hc, pos+"-scrolled")
			if isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "row")) {
				t.Fatalf("%s: expected PinnedRow to remain fail-closed after scroll", pos)
			}
		}
	})

	t.Run("CrossOverlayHost25DDoesNotDisableOverlayPinnedRow", func(t *testing.T) {
		t.Parallel()
		ovScrollRef := NewRef()
		root := Div(
			Overlay(OverlaySpec{
				Position: &Point{X: 0, Y: 0},
				Content: func(*Cx) Element {
					return ScrollView(ScrollViewSpec{
						Axis: ScrollAxisHorizontal,
						Child: PinnedRow(
							PinnedRowSpec{ScrollSource: ovScrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
							Div().ID("ov-l").Style(pinStyle),
							Div().ID("ov-c").Style(midStyle),
							Div().ID("ov-r").Style(pinStyle),
						).ID("ov-row").Style(NewStyle().Width(520).Height(44).Build()),
					}).ID("ov-sv").Ref(ovScrollRef).Style(NewStyle().Width(300).Height(60).Build())
				},
			}),
		).Style(NewStyle().Width(360).Height(120).ScaleEffect(1.2).Build())

		hc := newPinnedHeadless(t, root, 400, 160, 1)
		assertPinnedVerifyOK(t, hc, "overlay-cross-25d")
		if !isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "ov-row")) {
			t.Fatal("Overlay PinnedRow must remain active despite 2.5D ancestor above Overlay host")
		}
		// Resize exercises the Overlay fast-path PinnedRow sync gate (overlay_phase.go:998).
		hc.Resize(420, 160, 1)
		assertPinnedVerifyOK(t, hc, "overlay-cross-25d-fastpath")
		if !isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "ov-row")) {
			t.Fatal("Overlay PinnedRow must remain active after fast-path resize")
		}
	})

	t.Run("Dynamic25DToggleResyncsMainPinnedRow", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		hoverStyle := NewStyle().Width(360).Height(100).
			Hover(NewStyle().ScaleEffect(1.2).Build()).Build()
		root := Div(
			ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
					Div().ID("dyn25-l").Style(pinStyle),
					Div().ID("dyn25-c").Style(midStyle),
					Div().ID("dyn25-r").Style(pinStyle),
				).ID("dyn25-row").Style(NewStyle().Width(520).Height(44).Build()),
			}).ID("dyn25-sv").Ref(scrollRef).Style(NewStyle().Width(320).Height(80).Build()),
		).ID("dyn25-outer").Style(hoverStyle)

		hc := newPinnedHeadless(t, root, 400, 120, 1)
		assertPinnedVerifyOK(t, hc, "dyn25-init")
		if !isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "dyn25-row")) {
			t.Fatal("expected active PinnedRow before dynamic 2.5D hover")
		}
		// Hover outer container -> activates 2.5D dynamically without Phase 1 or Layout.
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 340, Y: 90}})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "dyn25-hover-on")
		if isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "dyn25-row")) {
			t.Fatal("expected PinnedRow to fail-closed immediately when dynamic 2.5D activates on ancestor")
		}
		// Move outside -> clears dynamic 2.5D -> PinnedRow reactivates.
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 390, Y: 115}})
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "dyn25-hover-off")
		if !isPinnedRowActive(mustFindPinnedNode(t, hc.win.pipeline.tree, "dyn25-row")) {
			t.Fatal("expected PinnedRow to reactivate after dynamic 2.5D clears")
		}
	})
}

func TestPinnedRowDeepClosure_P0_1_WindowToNodeUnprojectAndChecked(t *testing.T) {
	t.Parallel()
	scrollRef := NewRef()
	ctrl := NewScrollController()
	pinStyle := NewStyle().Width(80).Height(40).Shrink(0).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(400).Height(40).Shrink(0).Background(ColorBackground).Build()

	var gotLeftLocal, gotRightLocal, gotCenterLocal Point
	var leftClicks, rightClicks, centerClicks int

	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisHorizontal,
		Controller: ctrl,
		Child: PinnedRow(
			PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
			Div().ID("u-l").Style(pinStyle).OnPointer(func(_ *Cx, e PointerEvent) bool {
				if e.Phase == PointerDown {
					gotLeftLocal = e.LocalPosition
					leftClicks++
				}
				return true
			}),
			Div().ID("u-c").Style(midStyle).OnPointer(func(_ *Cx, e PointerEvent) bool {
				if e.Phase == PointerDown {
					gotCenterLocal = e.LocalPosition
					centerClicks++
				}
				return true
			}),
			Div().ID("u-r").Style(pinStyle).OnPointer(func(_ *Cx, e PointerEvent) bool {
				if e.Phase == PointerDown {
					gotRightLocal = e.LocalPosition
					rightClicks++
				}
				return true
			}),
		).ID("u-row").Style(NewStyle().Width(560).Height(44).Build()),
	}).ID("u-sv").Ref(scrollRef).Style(NewStyle().Width(320).Height(80).Border(1, ColorBorder).Build())

	hc := newPinnedHeadless(t, root, 360, 100, 1.5)
	hc.Run(func(any) { ctrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 140, ScrollOptions{}) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "p0-1-scrolled")

	tree := hc.win.pipeline.tree
	lNode := mustFindPinnedNode(t, tree, "u-l")
	cNode := mustFindPinnedNode(t, tree, "u-c")
	rNode := mustFindPinnedNode(t, tree, "u-r")

	clickAndCheck := func(label string, target *RenderNode, winPt Point, clicks *int, localOut *Point) {
		t.Helper()
		hitPt, okHit := windowToNodeHitPoint(tree, target, winPt)
		chkPt, okChk := mapWindowPointToNodeChecked(tree, target, winPt)
		locPt, okLoc := windowToNodeLocal(tree, target, winPt)
		if !okHit || !okChk || !okLoc || hitPt != chkPt {
			t.Fatalf("%s: unproject failed: hit=(%+v,%v) chk=(%+v,%v) loc=(%+v,%v)", label, hitPt, okHit, chkPt, okChk, locPt, okLoc)
		}
		before := *clicks
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    corebridge.PointerButtonPrimary,
			Buttons:   corebridge.PointerButtonsPrimary,
			PointerID: int(MousePointerID),
			PositionX: winPt.X,
			PositionY: winPt.Y,
		})
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseUp,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    corebridge.PointerButtonPrimary,
			PointerID: int(MousePointerID),
			PositionX: winPt.X,
			PositionY: winPt.Y,
		})
		if *clicks != before+1 {
			t.Fatalf("%s: pointer click did not hit target at %+v", label, winPt)
		}
		if absFloat32(locPt.X-localOut.X) > 1e-3 || absFloat32(locPt.Y-localOut.Y) > 1e-3 {
			t.Fatalf("%s: windowToNodeLocal=%+v != PointerEvent.LocalPosition=%+v", label, locPt, *localOut)
		}
	}

	lWin, _ := nodeWindowBounds(tree, lNode)
	rWin, _ := nodeWindowBounds(tree, rNode)
	cVis := nodeWindowVisibleRect(tree, cNode)
	clickAndCheck("start-pinned", lNode, lWin.Center(), &leftClicks, &gotLeftLocal)
	clickAndCheck("end-pinned", rNode, rWin.Center(), &rightClicks, &gotRightLocal)
	clickAndCheck("center-visible", cNode, cVis.Center(), &centerClicks, &gotCenterLocal)

	// Center point occluded under Start pinned zone: checked mapping must reject while unchecked still maps.
	occludedWinPt := Point{X: lWin.Center().X, Y: cVis.Center().Y}
	if _, ok := mapWindowPointToNodeChecked(tree, cNode, occludedWinPt); ok {
		t.Fatalf("mapWindowPointToNodeChecked accepted center-occluded point %+v", occludedWinPt)
	}
	if _, ok := windowToNodeHitPoint(tree, cNode, occludedWinPt); !ok {
		t.Fatalf("windowToNodeHitPoint rejected center-occluded point %+v", occludedWinPt)
	}
	// Point outside clipping ScrollView bounds must be rejected by mapWindowPointToNodeChecked.
	if _, ok := mapWindowPointToNodeChecked(tree, lNode, Point{X: 355, Y: 95}); ok {
		t.Fatal("mapWindowPointToNodeChecked accepted point outside ScrollView clip")
	}
	// Non-2.5D chain must return zero scrollbarAffine2D from nodeSameLayerAffine2D.
	if xf := nodeSameLayerAffine2D(tree, lNode); xf != (scrollbarAffine2D{}) {
		t.Fatalf("expected zero affine for non-2.5D node, got %+v", xf)
	}

	// Cover defensive !m.active branch inside unmapWindowPointThroughPinnedRow.
	svNode := mustFindPinnedNode(t, tree, "u-sv")
	savedFlags := svNode.flags
	svNode.flags |= flagHidden
	if _, ok := windowToNodeHitPoint(tree, lNode, lWin.Center()); !ok {
		t.Fatal("windowToNodeHitPoint failed when pinned row metrics degraded inactive")
	}
	svNode.flags = savedFlags
}

func TestPinnedRowDeepClosure_P0_2_P0_4_Embedded25DSubtreeScrollbarEditableCanvasOccluder(t *testing.T) {
	t.Parallel()
	scrollRef := NewRef()
	ctrl := NewScrollController()
	edState := NewTextFieldState("hello\nworld\nline3\nline4")

	subSVStart := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		ScrollbarY: ScrollbarVisibilityVisible,
		Child:      Div().Style(NewStyle().Width(60).Height(200).Background(ColorBackground).Build()),
	}).ID("sub-sv-start").Style(NewStyle().Width(70).Height(50).ScaleEffect(1.1).RotationEffect(0.08).Build())

	subSVCenter := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		ScrollbarY: ScrollbarVisibilityVisible,
		Child:      Div().Style(NewStyle().Width(60).Height(200).Background(ColorBackground).Build()),
	}).ID("sub-sv-center").Style(NewStyle().Width(70).Height(50).ScaleEffect(1.05).Build())

	subEdEnd := EditableText(EditableTextSpec{
		State:      edState,
		LineLimits: MultiLine(2, 2),
	}).ID("sub-ed-end").Style(NewStyle().Width(70).Height(40).ScaleEffect(1.1).RotationEffect(-0.08).Build())

	var startCanvasDraws, endCanvasDraws int
	startTick := NewState(0)
	startComp := NewComputed(func(r ReadContext) int { return startTick.Get(r) / 2 })
	endTick := NewState(0)
	endComp := NewComputed(func(r ReadContext) int { return endTick.Get(r) / 2 })
	subCanvasStart := Canvas(func(p *Painter) {
		_ = startComp.Get(p)
		startCanvasDraws++
		p.FillRect(0, 0, 20, 20, RGB(0x336699))
	}).ID("sub-cvs-start").Style(NewStyle().Width(20).Height(20).ScaleEffect(1.2).Build())

	subCanvasEnd := Canvas(func(p *Painter) {
		_ = endComp.Get(p)
		endCanvasDraws++
		p.FillRect(0, 0, 20, 20, RGB(0x996633))
	}).ID("sub-cvs-end").Style(NewStyle().Width(20).Height(20).ScaleEffect(1.2).Build())

	endCvsRef := NewRef()
	endCvsCtrl := NewScrollController()
	zoRef := NewRef()
	zoCtrl := NewScrollController()

	// Base scrollable panel with visible vertical scrollbar so overlapping Opacity(0) PinnedRow
	// hits snap.unionHit and exercises recordZeroOpacityPinnedRowOccluders / TrackOccluders.
	baseSB := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		ScrollbarY: ScrollbarVisibilityVisible,
		Child:      Div().Style(NewStyle().Width(360).Height(400).Background(ColorBackground).Build()),
	}).Style(NewStyle().Absolute().Top(0).Left(0).Width(360).Height(130).Build())

	root := Column(
		Div(
			baseSB,
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: zoCtrl,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: zoRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
					Div().ID("zo-l").Style(NewStyle().Width(80).Height(120).Shrink(0).ScaleEffect(1.1).Background(ColorSurface).Build()),
					Div().ID("zo-c").Style(NewStyle().Width(470).Height(120).Shrink(0).Build()),
					Div().ID("zo-r").Style(NewStyle().Width(80).Height(120).Shrink(0).ScaleEffect(1.1).Background(ColorSurface).Build()),
				).ID("zo-row").Style(NewStyle().Width(630).Height(120).Opacity(0).Build()),
			}).ID("zo-sv").Ref(zoRef).Style(NewStyle().Absolute().Top(0).Left(0).Width(360).Height(130).Build()),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: ctrl,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface, PinShadow: true},
					Column(subSVStart, subCanvasStart).ID("slot-l").Style(NewStyle().Width(90).Height(80).Shrink(0).Background(ColorSurface).Build()),
					Row(
						Div().Style(NewStyle().Width(100).Height(80).Shrink(0).Build()),
						subSVCenter,
						Div().Style(NewStyle().Width(280).Height(80).Shrink(0).Build()),
					).ID("slot-c").Style(NewStyle().Width(450).Height(80).Shrink(0).Build()),
					Div(subEdEnd).ID("slot-r").Style(NewStyle().Width(90).Height(80).Shrink(0).Background(ColorSurface).Build()),
				).ID("emb-row").Style(NewStyle().Width(630).Height(84).Build()),
			}).ID("emb-sv").Ref(scrollRef).Style(NewStyle().Absolute().Top(0).Left(0).Width(360).Height(90).Build()),
		).Style(NewStyle().Width(360).Height(130).Build()),
		// Dedicated End-only 2.5D Canvas row exercises walkPinnedRowCanvasCheck End-zone stepPinnedRow.
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: endCvsCtrl,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: endCvsRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().Style(NewStyle().Width(70).Height(30).Shrink(0).Background(ColorSurface).Build()),
				Div().Style(NewStyle().Width(400).Height(30).Shrink(0).Build()),
				Div(subCanvasEnd).Style(NewStyle().Width(70).Height(30).Shrink(0).Background(ColorSurface).Build()),
			).ID("end-cvs-row").Style(NewStyle().Width(540).Height(30).Build()),
		}).Ref(endCvsRef).Style(NewStyle().Width(320).Height(30).Build()),
	)

	hc := newTestCore(t, root, withSize(400, 170), withDirection(LayoutDirection(corebridge.LayoutDirectionLeftToRight)), withVerifyIncremental(true))
	assertPinnedVerifyOK(t, hc, "p0-2-4-init")

	// Scroll right so Start/End tracks both have active displacement (zoneNextXF != baseXFX).
	startDrawsBefore := startCanvasDraws
	endDrawsBefore := endCanvasDraws
	hc.Run(func(any) {
		ctrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 140, ScrollOptions{})
		zoCtrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 140, ScrollOptions{})
		endCvsCtrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 120, ScrollOptions{})
	})
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "p0-2-4-scrolled")
	if startCanvasDraws <= startDrawsBefore || endCanvasDraws <= endDrawsBefore {
		t.Fatalf("expected embedded 2.5D Canvases in Start/End zones to repaint after scroll: start %d->%d end %d->%d",
			startDrawsBefore, startCanvasDraws, endDrawsBefore, endCanvasDraws)
	}
	// Trigger reactive Canvas check-only pre-scan (walkPinnedRowCanvasCheck) on both Start and End 2.5D Canvases:
	// tick=1 keeps Computed=0 (clean pre-scan traverses both Start and End zones), tick=2 triggers repaint.
	startDrawsBefore = startCanvasDraws
	endDrawsBefore = endCanvasDraws
	hc.Run(func(any) { startTick.Set(1); endTick.Set(1) })
	hc.Run(func(any) { startTick.Set(2); endTick.Set(2) })
	assertPinnedVerifyOK(t, hc, "p0-2-4-canvas-check")
	if startCanvasDraws <= startDrawsBefore || endCanvasDraws <= endDrawsBefore {
		t.Fatalf("expected reactive Canvas check pre-scan to trigger Start/End 2.5D Canvas repaint: start %d->%d end %d->%d",
			startDrawsBefore, startCanvasDraws, endDrawsBefore, endCanvasDraws)
	}

	tree := hc.win.pipeline.tree
	svStart := mustFindPinnedNode(t, tree, "sub-sv-start")
	svCenter := mustFindPinnedNode(t, tree, "sub-sv-center")
	edEnd := mustFindPinnedNode(t, tree, "sub-ed-end")

	// P0-4: 2.5D ScrollView inside Start pinned zone must keep visible localLogical scrollbar geometry.
	rsSV, _ := svStart.effectiveResolvedStyle()
	geoms := computeScrollbarGeometry(tree, svStart, rsSV, 1, [2]bool{})
	if !geoms[scrollbarVertical].ok || !geoms[scrollbarVertical].localLogical {
		t.Fatalf("2.5D ScrollView inside pinned Start zone lost scrollbar geometry: %+v", geoms[scrollbarVertical])
	}

	// P0-4: nodeSameLayerAffine2D + windowToNodeHitPoint round-trip on 2.5D EditableText inside End pinned zone.
	visPad, _, _, okPad := editableVisiblePadBox(tree, edEnd)
	if !okPad || visPad.Empty() {
		t.Fatalf("editableVisiblePadBox failed for 2.5D EditableText inside pinned End zone: (%+v, %v)", visPad, okPad)
	}
	xfEd := nodeSameLayerAffine2D(tree, edEnd)
	winEdCenter, okApply := xfEd.apply(edEnd.bounds.Center())
	if !okApply {
		t.Fatal("nodeSameLayerAffine2D.apply failed for 2.5D EditableText")
	}
	backEdCenter, okBack := windowToNodeHitPoint(tree, edEnd, winEdCenter)
	if !okBack || absFloat32(backEdCenter.X-edEnd.bounds.Center().X) > 1e-2 || absFloat32(backEdCenter.Y-edEnd.bounds.Center().Y) > 1e-2 {
		t.Fatalf("2.5D EditableText affine/unproject drift: center=%+v win=%+v back=%+v (ok=%v)", edEnd.bounds.Center(), winEdCenter, backEdCenter, okBack)
	}
	if hit := hitTestTree(tree, winEdCenter); hit != edEnd {
		t.Fatalf("hitTestTree(%+v) = %v, want embedded 2.5D EditableText %d", winEdCenter, hit, edEnd.id)
	}

	// Center 2.5D ScrollView: visible at offset=140, then scrolled under Start pinned zone -> center band clip rejects.
	rsCenter, _ := svCenter.effectiveResolvedStyle()
	if g := computeScrollbarGeometry(tree, svCenter, rsCenter, 1, [2]bool{}); !g[scrollbarVertical].ok {
		t.Fatalf("center 2.5D ScrollView should be visible at offset=140, got %+v", g[scrollbarVertical])
	}
	hc.Run(func(any) { ctrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 250, ScrollOptions{}) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "p0-2-4-center-clipped")
	if g := computeScrollbarGeometry(tree, svCenter, rsCenter, 1, [2]bool{}); g[scrollbarVertical].ok {
		t.Fatalf("center 2.5D ScrollView should be clipped when scrolled out of center channel, got %+v", g[scrollbarVertical])
	}
	// Also test computeNodeLocalClip25D when center channel clips the entire 2.5D center chain out (centerClipRight<=centerClipLeft).
	var chainCenterBuf [nodeChainStackCap]*RenderNode
	chainCenter, _ := appendSameLayerChain(chainCenterBuf[:0], svCenter)
	embRow := mustFindPinnedNode(t, tree, "emb-row")
	savedGeom := embRow.pinnedRowCold().geom
	// Temporarily widen pinned spans so centerClipLeft >= centerClipRight -> pinnedCenterViewport returns false.
	embRow.pinnedRowCold().geom.startMaxX = 300
	embRow.pinnedRowCold().geom.endMinX = 300
	if _, ok := computeNodeLocalClip25D(tree, chainCenter, 1, nodeHasLiveMovingScale); ok {
		t.Fatal("computeNodeLocalClip25D should return false when PinnedRow center channel collapses")
	}
	embRow.pinnedRowCold().geom = savedGeom

	// Exercise stepNodeLocalClipPinnedRow empty-clip & !m.active defensive branches cleanly.
	var chainBuf [nodeChainStackCap]*RenderNode
	chainStart, _ := appendSameLayerChain(chainBuf[:0], svStart)
	rowNode := mustFindPinnedNode(t, tree, "emb-row")
	phys0 := newPhysEffectState(Rect{Width: 400, Height: 160}, 1)
	if _, _, ok := stepNodeLocalClipPinnedRow(tree, rowNode, mustFindPinnedNode(t, tree, "slot-l"), Rect{X: 0, Y: 0, Width: 0, Height: 40}, phys0); ok {
		t.Fatal("stepNodeLocalClipPinnedRow should reject zero-width clip")
	}
	embSV := mustFindPinnedNode(t, tree, "emb-sv")
	saved := embSV.flags
	embSV.flags &^= flagScrollable
	if _, ok := computeNodeLocalClip25D(tree, chainStart, 1, nodeHasLiveMovingScale); !ok {
		t.Fatal("computeNodeLocalClip25D should pass through cleanly when pinned row metrics degrade inactive")
	}
	embSV.flags = saved
}

func TestPinnedRowDeepClosure_P0_3_AggregateSummaryEffect(t *testing.T) {
	t.Parallel()
	scrollRef := NewRef()
	pinStyle := NewStyle().Width(70).Height(40).Shrink(0).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(380).Height(40).Shrink(0).Background(ColorBackground).Build()
	root := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisHorizontal,
		Child: PinnedRow(
			PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
			Div().ID("s-l").Style(pinStyle),
			Div().ID("s-c").Style(midStyle),
			Div().ID("s-r").Style(pinStyle),
		).ID("s-row").Style(NewStyle().Width(520).Height(44).Build()),
	}).Ref(scrollRef).Style(NewStyle().Width(320).Height(80).Build())

	hc := newPinnedHeadless(t, root, 360, 100, 1)
	assertPinnedVerifyOK(t, hc, "p0-3-init")
	tree := hc.win.pipeline.tree
	row := mustFindPinnedNode(t, tree, "s-row")
	baseInk := row.inkBounds
	// White-box verify aggregatePinnedRowSummary applies applyNodeSummaryEffect when row carries a 2.5D override.
	dyn := row.ensureDynStyle()
	savedDyn := *dyn
	dyn.hasResolved = true
	dyn.hasEffOverride = true
	dyn.effScale = 2
	dyn.effRotation = 0
	hc.win.pipeline.aggregatePinnedRowSummary(row, hc.app.Theme(), row.clipRect)
	scaledInk := row.inkBounds
	*dyn = savedDyn
	if !(scaledInk.Width > baseInk.Width+100 && scaledInk.Height > baseInk.Height+20) {
		t.Fatalf("aggregatePinnedRowSummary did not apply applyNodeSummaryEffect: base=%+v scaled=%+v", baseInk, scaledInk)
	}
}

func TestPinnedRowDeepClosure_P1_1_P1_2_PONRPanicRollbackAndRecovery(t *testing.T) {
	t.Parallel()
	pinStyle := NewStyle().Width(70).Height(40).Shrink(0).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(380).Height(40).Shrink(0).Background(ColorBackground).Build()

	t.Run("Phase1MountPanicBeforePONRRecoversViaPendingBindingsSync", func(t *testing.T) {
		t.Parallel()
		mounted := NewState(false)
		scrollRef := NewRef()
		root := Func(func(cx *Cx) Element {
			if !mounted.Get(cx) {
				return Div().ID("placeholder").Style(NewStyle().Width(320).Height(80).Build())
			}
			return ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: PinnedRow(
					PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
					Div().ID("rec-l").Style(pinStyle),
					Div().ID("rec-c").Style(midStyle),
					Div().ID("rec-r").Style(pinStyle),
				).ID("rec-row").Style(NewStyle().Width(520).Height(44).Build()),
			}).ID("rec-sv").Ref(scrollRef).Style(NewStyle().Width(320).Height(80).Build())
		})

		hc := newPinnedHeadless(t, root, 360, 100, 1)
		assertPinnedVerifyOK(t, hc, "p1-1-init")
		pipe := hc.win.pipeline

		// Mount PinnedRow in Phase 1, then inject panic before PONR (step 3).
		mounted.Set(true)
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("inject-p1-1-ponr")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "inject-p1-1-ponr" {
			t.Fatalf("expected injected PONR panic, got %v", caught)
		}
		if !pipe.pendingBindingsSync {
			t.Fatal("expected pendingBindingsSync=true after pre-PONR Phase 1 panic")
		}
		row := findNodeByID(pipe.tree.rootNode(), "rec-row")
		if row == nil {
			t.Fatal("expected reconciled rec-row node to remain mounted under Plan A")
		}
		if pr := row.pinnedRowCold(); pr.sourceID != 0 || pr.inDirtyPrev {
			t.Fatalf("pre-PONR panic did not roll back newly synced PinnedRow: sourceID=%d inDirtyPrev=%v", pr.sourceID, pr.inDirtyPrev)
		}
		if len(pipe.dirtyPinnedPrev) != 0 {
			t.Fatalf("dirtyPinnedPrev leaked entries after rollback: %v", pipe.dirtyPinnedPrev)
		}

		// Recovery frame (no Phase 1): must resolve scrollRef via pendingBindingsSync and activate PinnedRow.
		rendersBefore := pipe.counters.Renders
		hc.Frame()
		if pipe.counters.Renders != rendersBefore {
			t.Fatalf("expected recovery frame without Phase 1, renders %d -> %d", rendersBefore, pipe.counters.Renders)
		}
		assertPinnedVerifyOK(t, hc, "p1-1-recovered")
		if !isPinnedRowActive(mustFindPinnedNode(t, pipe.tree, "rec-row")) {
			t.Fatal("rec-row failed to activate on recovery frame via pendingBindingsSync")
		}
	})

	t.Run("NonPhase1DeactivationPanicRestoresPrevSourceIDWithoutLeavingZero", func(t *testing.T) {
		t.Parallel()
		scrollRef := NewRef()
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("rb-l").Style(pinStyle),
				Div().ID("rb-c").Style(midStyle),
				Div().ID("rb-r").Style(pinStyle),
			).ID("rb-row").Style(NewStyle().Width(520).Height(44).Build()),
		}).ID("rb-sv").Ref(scrollRef).Style(NewStyle().WidthPercent(100).Height(80).Build())

		hc := newPinnedHeadless(t, root, 360, 100, 1)
		assertPinnedVerifyOK(t, hc, "p1-2-init")
		pipe := hc.win.pipeline
		row := mustFindPinnedNode(t, pipe.tree, "rb-row")
		sv := mustFindPinnedNode(t, pipe.tree, "rb-sv")
		if !isPinnedRowActive(row) || row.pinnedRowCold().sourceID != sv.id {
			t.Fatalf("expected active rb-row bound to sv=%d, got %d", sv.id, row.pinnedRowCold().sourceID)
		}
		prevGeom := row.pinnedRowCold().geom

		// Force a non-Phase1 viewport shrink (120 < 70+70+80) so syncSinglePinnedRow
		// transitions sourceID sv.id -> 0, then inject panic before PONR.
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("inject-p1-2-ponr")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Resize(120, 100, 1)
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "inject-p1-2-ponr" {
			t.Fatalf("expected injected P1-2 panic, got %v", caught)
		}
		pr := row.pinnedRowCold()
		if pr.sourceID != sv.id || pr.geom != prevGeom || pr.inDirtyPrev {
			t.Fatalf("rollback failed to restore baseline: sourceID=%d (want %d) geomMatch=%v inDirtyPrev=%v",
				pr.sourceID, sv.id, pr.geom == prevGeom, pr.inDirtyPrev)
		}
		if len(pipe.dirtyPinnedPrev) != 0 || !pipe.pendingBindingsSync {
			t.Fatalf("unexpected rollback flags: dirtyPinnedPrev=%v pendingBindingsSync=%v", pipe.dirtyPinnedPrev, pipe.pendingBindingsSync)
		}
		// Restore normal viewport and verify full recovery.
		hc.Resize(360, 100, 1)
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "p1-2-recovered")
		if !isPinnedRowActive(mustFindPinnedNode(t, pipe.tree, "rb-row")) {
			t.Fatal("rb-row should remain active after recovery")
		}

		// Direct unit contracts for styleFrameTx pinned rollback helpers:
		// inactive tx no-op, duplicate record preserves first baseline, idempotent removeDirtyPinnedPrev,
		// empty rollback no-op, and dead row skipped safely.
		var tx styleFrameTx
		tx.recordPinnedRowBaseline(row, pr) // inactive tx -> no-op
		if len(tx.pinnedEntries) != 0 {
			t.Fatal("inactive styleFrameTx must not record pinned baseline")
		}
		pipe.rollbackPinnedRowEntries(&tx) // empty -> no-op
		tx.active = true
		tx.recordPinnedRowBaseline(row, pr)
		savedSrc := pr.sourceID
		pr.sourceID = 0
		tx.recordPinnedRowBaseline(row, pr) // duplicate -> must preserve first baseline
		if len(tx.pinnedEntries) != 1 || tx.pinnedEntries[0].prevSourceID != savedSrc {
			t.Fatalf("duplicate recordPinnedRowBaseline overwrote first baseline: %+v", tx.pinnedEntries)
		}
		pr.sourceID = savedSrc
		pipe.removeDirtyPinnedPrev(row, pr) // !inDirtyPrev -> idempotent no-op
		deadRow := &RenderNode{id: 999999, flags: flagDead}
		tx.pinnedEntries = append(tx.pinnedEntries, pinnedRowTxEntry{row: deadRow})
		pipe.rollbackPinnedRowEntries(&tx)
	})
}

func TestPinnedRowDeepClosure_P1_3_Semantics2PCAndPinnedScaleAlias(t *testing.T) {
	t.Parallel()
	scrollRef := NewRef()
	ctrl := NewScrollController()
	pinStyle := NewStyle().Width(70).Height(40).Shrink(0).Background(ColorSurface).Build()
	midStyle := NewStyle().Width(380).Height(40).Shrink(0).Background(ColorBackground).Build()
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisHorizontal,
		Controller: ctrl,
		Child: Column(
			PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
				Div().ID("sem2pc-l").Style(pinStyle),
				Div().ID("sem2pc-c").Style(midStyle),
				Div().ID("sem2pc-r").Style(pinStyle),
			).ID("sem2pc-row").Style(NewStyle().Width(520).Height(44).Build()),
			PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1},
				Div().Style(pinStyle),
				Div().Style(midStyle),
				Div().Style(pinStyle),
			).ID("sem2pc-hidden").Style(NewStyle().Width(520).Height(44).Hidden(true).Build()),
		),
	}).ID("sem2pc-sv").Ref(scrollRef).Style(NewStyle().Width(320).Height(80).Build())

	hc := newPinnedHeadless(t, root, 360, 100, 1)
	assertPinnedVerifyOK(t, hc, "p1-3-init")
	pipe := hc.win.pipeline
	row := mustFindPinnedNode(t, pipe.tree, "sem2pc-row")
	if pipe.lastPinnedSemScale != 1 {
		t.Fatalf("initial lastPinnedSemScale = %v, want 1", pipe.lastPinnedSemScale)
	}

	// 1. skipPaint=true scroll must NOT mutate live dirtySemantics or lastPinnedSemScale.
	ctrl.ScrollToX(pipe.tree.baseCx(), 120, ScrollOptions{})
	pipe.executeFramePipeline(hc.app, true)
	if row.dirty&dirtySemantics != 0 {
		t.Fatal("skipPaint=true scroll frame dirtied live row.dirtySemantics")
	}
	if pipe.lastPinnedSemScale != 1 {
		t.Fatalf("skipPaint=true frame prematurely mutated lastPinnedSemScale=%v", pipe.lastPinnedSemScale)
	}
	if !pipe.tree.sem.pinnedScrollPending {
		t.Fatal("expected pinnedScrollPending=true after committed skipPaint scroll")
	}

	// Subsequent non-skipPaint frame must consume pinnedScrollPending and update semantics.
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "p1-3-after-skipPaint-scroll")
	if pipe.tree.sem.pinnedScrollPending {
		t.Fatal("expected pinnedScrollPending=false after committed non-skipPaint semantics export")
	}
	assertPinnedSemAXBoundsMatch(t, hc, "p1-3-skipPaint-bounds", "sem2pc-l", "sem2pc-c", "sem2pc-r")

	// 2. Pre-PONR panic during DPI switch must NOT commit lastPinnedSemScale or dirty live nodes.
	pipe.viewScale = 1.5
	pipe.beforePublishStepHook = func(step int) {
		if step == 3 {
			panic("inject-p1-3-dpi-ponr")
		}
	}
	var caught any
	func() {
		defer func() { caught = recover() }()
		pipe.executeFramePipeline(hc.app, false)
	}()
	pipe.beforePublishStepHook = nil
	if caught != "inject-p1-3-dpi-ponr" {
		t.Fatalf("expected P1-3 PONR panic, got %v", caught)
	}
	if pipe.lastPinnedSemScale != 1 {
		t.Fatalf("pre-PONR panic mutated lastPinnedSemScale=%v, want 1", pipe.lastPinnedSemScale)
	}

	// Recover at scale=1.5 -> commits lastPinnedSemScale=1.5 and matches Oracle.
	hc.Resize(360, 100, 1.5)
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "p1-3-dpi-150")
	if pipe.lastPinnedSemScale != 1.5 {
		t.Fatalf("lastPinnedSemScale = %v, want 1.5", pipe.lastPinnedSemScale)
	}
	assertPinnedSemAXBoundsMatch(t, hc, "p1-3-dpi-150-bounds", "sem2pc-l", "sem2pc-c", "sem2pc-r")

	// 3. semAncCtx.pinnedScale prevents cross-DPI cache aliasing when physical shiftX equals old value.
	lNode := mustFindPinnedNode(t, pipe.tree, "sem2pc-l")
	cached := pipe.tree.sem.cache[lNode.id]
	if cached == nil || cached.anc.pinnedScale != 1.5 {
		t.Fatalf("expected cached semOut with pinnedScale=1.5, got %+v", cached)
	}
	// Simulate scale=2.0 with identical pinnedShiftX/pinnedShiftY/pinnedInnerX -> anc equality must fail.
	nextAnc := cached.anc
	nextAnc.pinnedScale = 2.0
	if cached.anc == nextAnc {
		t.Fatal("semAncCtx failed to distinguish different pinnedScale values")
	}
}

func TestPinnedRowDeepClosure_P1_4_Float64AnchorExactCases(t *testing.T) {
	t.Parallel()

	t.Run("ExactCase1_Scale175_Orig34_W200_Pad4_Children80_32_80", func(t *testing.T) {
		t.Parallel()
		const scale float32 = 1.75
		tr := newTreeStore(NewApp())
		lt := layout.NewTree()
		tr.layout = lt

		rowSt := layout.DefaultStyle()
		rowSt.Display = layout.DisplayFlex
		rowSt.FlexDirection = layout.FlexDirectionRow
		rowSt.Size = layout.Size[layout.Dimension]{Width: layout.Length(200), Height: layout.Length(40)}
		rowSt.Padding = layout.Rect[layout.Dimension]{
			Top: layout.Length(4), Right: layout.Length(4),
			Bottom: layout.Length(4), Left: layout.Length(4),
		}
		var childLIDs [3]layout.NodeID
		for i, w := range [3]float32{80, 32, 80} {
			cs := layout.DefaultStyle()
			cs.Size = layout.Size[layout.Dimension]{Width: layout.Length(w), Height: layout.Length(32)}
			cs.FlexShrink = 0
			childLIDs[i] = lt.NewNode(cs)
		}
		rowLID := lt.NewNode(rowSt)
		lt.SetChildren(rowLID, childLIDs[0], childLIDs[1], childLIDs[2])
		opts := layout.Options{
			RoundingScale:  scale,
			RoundingOrigin: layout.Point[float32]{X: 34, Y: 0},
		}
		if err := lt.Compute(rowLID, layout.Size[layout.AvailableSpace]{Width: layout.Definite(200), Height: layout.Definite(40)}, opts); err != nil {
			t.Fatalf("Compute failed: %v", err)
		}
		rl := lt.Layout(rowLID)
		roundOrigX := float32(math.Floor(float64(34*scale+0.5))) / scale
		rowNode := tr.arena.alloc()
		rowNode.kind = kindPinnedRow
		rowNode.layoutID = rowLID
		rowNode.bounds = Rect{X: roundOrigX + rl.Location.X, Y: rl.Location.Y, Width: rl.Size.Width, Height: rl.Size.Height}
		rowNode.declaredStyle = NewStyle().Width(200).Height(40).Padding(4).Build()
		for i := range 3 {
			cl := lt.Layout(childLIDs[i])
			ch := tr.arena.alloc()
			ch.kind = kindDiv
			ch.layoutID = childLIDs[i]
			ch.parentPtr = rowNode
			ch.bounds = Rect{
				X:      rowNode.bounds.X + cl.Location.X,
				Y:      rowNode.bounds.Y + cl.Location.Y,
				Width:  cl.Size.Width,
				Height: cl.Size.Height,
			}
			rowNode.children = append(rowNode.children, ch)
		}
		geom := computePinnedRowGeom(rowNode, 1, 1, dirRow)
		rowCB := rowContentBox(tr, rowNode, scale)
		srcPad := Rect{X: 0, Y: 0, Width: 260, Height: 40}
		if !pinnedGeomFitsStrictBounds(geom, rowCB, srcPad) {
			t.Fatalf("Case 1 failed strict bounds: rowCB=%+v geom=%+v ch0=%+v ch2=%+v",
				rowCB, geom, rowNode.children[0].bounds, rowNode.children[2].bounds)
		}
	})

	t.Run("ExactCase2_Scale175_MarginLeft149_1_PadL6_PadR4", func(t *testing.T) {
		t.Parallel()
		const scale float32 = 1.75
		scrollRef := NewRef()
		ctrl := NewScrollController()
		root := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: ctrl,
			Child: PinnedRow(
				PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface, PinShadow: true},
				Div().ID("c2-l").Style(NewStyle().Width(70).Height(40).Shrink(0).Background(ColorSurface).Build()),
				Div().ID("c2-c").Style(NewStyle().Height(40).Grow(1).Background(ColorBackground).Build()),
				Div().ID("c2-r").Style(NewStyle().Width(80).Height(40).Shrink(0).Background(ColorSurface).Build()),
			).ID("c2-row").Style(NewStyle().Width(540).Height(48).MarginLeft(149.1).PaddingLeft(6).PaddingRight(4).Build()),
		}).ID("c2-sv").Ref(scrollRef).Style(NewStyle().Width(360).Height(80).Build())

		hc := newPinnedHeadless(t, root, 360, 80, scale)
		assertPinnedVerifyOK(t, hc, "p1-4-case2-init")
		tr := hc.win.pipeline.tree
		row := mustFindPinnedNode(t, tr, "c2-row")
		sv := mustFindPinnedNode(t, tr, "c2-sv")
		if !isPinnedRowActive(row) {
			t.Fatalf("Case 2 PinnedRow inactive: rowCB=%+v srcPad=%+v l=%+v r=%+v",
				rowContentBox(tr, row, scale), nodePaddingBox(tr, sv, scale),
				mustFindPinnedNode(t, tr, "c2-l").bounds, mustFindPinnedNode(t, tr, "c2-r").bounds)
		}
		if !pinnedGeomFitsStrictBounds(row.pinnedRowCold().geom, rowContentBox(tr, row, scale), nodePaddingBox(tr, sv, scale)) {
			t.Fatal("Case 2 pinnedGeomFitsStrictBounds returned false")
		}
		hc.Run(func(any) { ctrl.ScrollToX(tr.baseCx(), 180, ScrollOptions{}) })
		hc.Frame()
		assertPinnedVerifyOK(t, hc, "p1-4-case2-scrolled")
	})
}

func TestPinnedRowDeepClosure_P1_5_NodeLayoutInsetBoxGuards(t *testing.T) {
	t.Parallel()
	tr := newTreeStore(NewApp())
	lt := layout.NewTree()
	tr.layout = lt

	rowSt := layout.DefaultStyle()
	rowSt.Size = layout.Size[layout.Dimension]{Width: layout.Length(200), Height: layout.Length(60)}
	rowSt.Border = layout.Rect[layout.Dimension]{
		Top: layout.Length(1), Right: layout.Length(1),
		Bottom: layout.Length(1), Left: layout.Length(1),
	}
	rowSt.Padding = layout.Rect[layout.Dimension]{
		Top: layout.Length(4), Right: layout.Length(4),
		Bottom: layout.Length(4), Left: layout.Length(4),
	}
	lid := lt.NewNode(rowSt)
	if err := lt.Compute(lid, layout.Size[layout.AvailableSpace]{Width: layout.Definite(200), Height: layout.Definite(60)}, layout.Options{RoundingScale: 1.5}); err != nil {
		t.Fatalf("Compute failed: %v", err)
	}
	rl := lt.Layout(lid)
	n := tr.arena.alloc()
	n.kind = kindPinnedRow
	n.layoutID = lid
	n.bounds = Rect{X: rl.Location.X, Y: rl.Location.Y, Width: rl.Size.Width, Height: rl.Size.Height}
	n.declaredStyle = NewStyle().Border(1, ColorBorder).Padding(4).Build()

	// 1. flagHidden early return.
	n.flags |= flagHidden
	if got := nodePaddingBox(tr, n, 1.5); got != (Rect{}) {
		t.Fatalf("hidden nodePaddingBox = %+v, want zero Rect", got)
	}
	if got := rowContentBox(tr, n, 1.5); got != (Rect{}) {
		t.Fatalf("hidden rowContentBox = %+v, want zero Rect", got)
	}
	n.flags &^= flagHidden

	// 2. RoundingScale mismatch (layoutScale=1.5 vs explicit s=2.0) falls back to tree.layout.Layout.
	if _, ok := tryLayoutAnchoredInsetBox(tr, n, false, 2.0); ok {
		t.Fatal("tryLayoutAnchoredInsetBox accepted mismatched scale=2.0 when layoutScale=1.5")
	}
	wantFallbackPad := paddingBoxRect(n.bounds, [4]float32{rl.Border.Top, rl.Border.Right, rl.Border.Bottom, rl.Border.Left})
	if got := nodePaddingBox(tr, n, 2.0); got != wantFallbackPad {
		t.Fatalf("mismatched scale fallback nodePaddingBox = %+v, want %+v", got, wantFallbackPad)
	}

	// 3. Inset endpoint exceeding isSafePinnedPhys64 falls back cleanly even when orig.X*s is in-domain.
	nOOD := tr.arena.alloc()
	nOOD.kind = kindPinnedRow
	nOOD.bounds = Rect{X: 20000, Y: 0, Width: 200, Height: 60}
	nOOD.declaredStyle = NewStyle().Padding(2000).Build()
	if _, ok := layoutAnchoredInsetBox(nOOD, layout.Point[float32]{X: 20000, Y: 0}, layout.Size[float32]{Width: 200, Height: 60}, layout.Rect[int32]{}, true, 200); ok {
		t.Fatal("layoutAnchoredInsetBox accepted out-of-domain inset endpoint (20000+2000)*200 > pinnedSafeMaxPhysCoord")
	}
}

func TestPinnedRowDeepClosure_P2_2_UnifiedQuantizedScrollClipAndIntoView(t *testing.T) {
	t.Parallel()
	const scale float32 = 1.5
	scrollRef := NewRef()
	targetRef := NewRef()
	ctrl := NewScrollController()
	pinStyle := NewStyle().Width(70).Height(40).Shrink(0).Background(ColorSurface).Build()

	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisHorizontal,
		Controller: ctrl,
		Child: PinnedRow(
			PinnedRowSpec{ScrollSource: scrollRef, StartCount: 1, EndCount: 1, PinSurface: ColorSurface},
			Div().ID("q-l").Style(pinStyle),
			Row(
				Div().Style(NewStyle().Width(260).Height(40).Shrink(0).Build()),
				Div().ID("q-target").Ref(targetRef).Focusable(true).Style(NewStyle().Width(60).Height(40).Shrink(0).Background(ColorBackground).Build()),
				Div().Style(NewStyle().Width(140).Height(40).Shrink(0).Build()),
			).Style(NewStyle().Width(460).Height(40).Shrink(0).Build()),
			Div().ID("q-r").Style(pinStyle),
		).ID("q-row").Style(NewStyle().Width(600).Height(44).Build()),
	}).ID("q-sv").Ref(scrollRef).Style(NewStyle().Width(320).Height(80).Border(1, ColorBorder).Build())

	hc := newPinnedHeadless(t, root, 360, 100, scale)
	assertPinnedVerifyOK(t, hc, "p2-2-init")
	tr := hc.win.pipeline.tree
	sv := mustFindPinnedNode(t, tr, "q-sv")
	target := mustFindPinnedNode(t, tr, "q-target")

	// nodeWindowClipRectAtScale must use quantized nodePaddingBox (border=1px -> 1/1.5 = 0.6667, not 1.0):
	// for the row itself it matches wantPad.X directly; for the center target it shifts by left pinned width (70).
	wantPad := nodePaddingBox(tr, sv, scale)
	row := mustFindPinnedNode(t, tr, "q-row")
	gotRowClip := nodeWindowClipRectAtScale(tr, row, scale)
	if absFloat32(gotRowClip.X-wantPad.X) > 1e-5 {
		t.Fatalf("nodeWindowClipRectAtScale(row).X=%v != quantized nodePaddingBox.X=%v", gotRowClip.X, wantPad.X)
	}
	gotTargetClip := nodeWindowClipRectAtScale(tr, target, scale)
	if absFloat32(gotTargetClip.X-(wantPad.X+70)) > 1e-4 {
		t.Fatalf("nodeWindowClipRectAtScale(target).X=%v != quantized wantPad.X+70 (%v)", gotTargetClip.X, wantPad.X+70)
	}

	// Exercise both computeScrollIntoNodeOffset (ScrollToNode) and executeIntoViewCommand (Focus reveal).
	hc.Run(func(any) { ctrl.ScrollToNode(tr.baseCx(), target.id, ScrollOptions{}) })
	hc.Frame()
	assertPinnedVerifyOK(t, hc, "p2-2-scrollToNode")

	hc.Run(func(any) { ctrl.ScrollToX(tr.baseCx(), 0, ScrollOptions{}) })
	hc.Frame()
	hc.Focus(uint64(target.id))
	hc.Settle()
	assertPinnedVerifyOK(t, hc, "p2-2-intoView")
	if sv.scrollCold().offset.X <= 0 {
		t.Fatalf("expected Focus ScrollIntoView to reveal q-target, got offset.X=%v", sv.scrollCold().offset.X)
	}
}
