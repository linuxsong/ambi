package core

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
)

func newLBHeadless(tb testing.TB, root Element, w, h float32, verify bool, opts ...testCoreOption) *headlessCore {
	tb.Helper()
	hc := newTestCore(tb, root, append([]testCoreOption{withSize(w, h), withVerifyIncremental(verify)}, opts...)...)
	assertLastVerifyClean(tb, hc)
	return hc
}

func mustOracleResize(t *testing.T, hc *headlessCore, w, h float32) {
	t.Helper()
	hc.Resize(w, h, 1)
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("resize frame oracle mismatch: %v", err)
	}
}

func mustOracleAdvance(t *testing.T, hc *headlessCore, step time.Duration) {
	t.Helper()
	hc.Advance(step)
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("advance frame oracle mismatch: %v", err)
	}
}

// runLBFrames applies fn in one frame, then runs one more without new input. Both
// Oracle verdicts are checked because the second frame overwrites the first.
func runLBFrames(t *testing.T, hc *headlessCore, fn func(app any)) {
	t.Helper()
	hc.Run(fn)
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("changing frame oracle mismatch: %v", err)
	}
	hc.Frame()
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("following frame oracle mismatch: %v", err)
	}
}

// lbFeedbackGrid lays out item next to two builders whose sizes never settle. A wide
// second column makes the first builder tall. That leaves the second builder a short row,
// where it gets wide and narrows the second column again. item fills that column, so it
// sees a width of 100, then 80, then 20.
func lbFeedbackGrid(item Element) Element {
	pick := func(large bool) float32 {
		if large {
			return 80
		}
		return 20
	}
	return Div(Grid(
		LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
			return Div().Style(NewStyle().Width(10).Height(pick(c.MaxWidth > 50)).Build())
		}).Style(NewStyle().GridColumn(1).GridRow(0).Build()),
		LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
			return Div().Style(NewStyle().Width(pick(c.MaxHeight < 50)).Height(10).Build())
		}).Style(NewStyle().GridColumn(0).GridRow(1).Build()),
		Row(item).Style(NewStyle().GridColumn(1).GridRow(2).Build()),
	).Style(NewStyle().Width(100).Height(130).Shrink(0).
		GridColumns(TrackAuto, TrackFraction(1)).
		GridRows(TrackAuto, TrackFraction(1), TrackFixed(30)).Build()))
}

// A builder that does not fill its grid area is offered what the fixed column
// leaves, also after that column or the window changes.
func TestLayoutBuilderAlignedInGridArea(t *testing.T) {
	sidebar := NewState(float32(240))
	var last BoxConstraints
	root := Column(Func(func(cx *Cx) Element {
		return Grid(
			Div().Style(NewStyle().GridColumn(0).Height(20).Build()),
			LayoutBuilder(func(cx *Cx, c BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					last = c
				}
				if c.MaxWidth >= 300 {
					return lbTestBox("wide", 300)
				}
				return lbTestBox("narrow", 100)
			}).Style(NewStyle().GridColumn(1).JustifySelf(Start).Build()),
		).Style(NewStyle().GridColumns(TrackFixed(sidebar.Get(cx)), TrackFraction(1)).Build())
	}))
	hc := newLBHeadless(t, root, 400, 200, true)
	check := func(step string, maxWidth float32, leaf string, leafWidth float32) {
		t.Helper()
		if last.MinWidth != 0 || last.MaxWidth != maxWidth {
			t.Fatalf("%s: width [%v, %v], want [0, %v]", step, last.MinWidth, last.MaxWidth, maxWidth)
		}
		if info, err := hc.Inspect(leaf); err != nil || info.Bounds.Width != leafWidth {
			t.Fatalf("%s: %s = %+v, err %v, want width %v", step, leaf, info.Bounds, err, leafWidth)
		}
	}
	check("mount", 160, "narrow", 100)
	runLBFrames(t, hc, func(any) { sidebar.Set(80) })
	check("narrower sidebar", 320, "wide", 300)
	runLBFrames(t, hc, func(any) { sidebar.Set(240) })
	check("wider sidebar", 160, "narrow", 100)
	mustOracleResize(t, hc, 600, 200)
	check("wider window", 360, "wide", 300)
}

type lbStatefulCounter struct {
	state *State[int]
	id    string
}

func (c *lbStatefulCounter) Build(cx *Cx) Element {
	_ = c.state.Get(cx)
	return Div().ID(c.id).Style(NewStyle().Width(50).Height(20).Build())
}

func assertFloat32PosZeroSafe(t *testing.T, label string, got, want float32) {
	t.Helper()
	if math.IsInf(float64(want), 1) {
		if !math.IsInf(float64(got), 1) {
			t.Fatalf("%s = %v, want +Inf", label, got)
		}
		return
	}
	if math.IsNaN(float64(got)) || got != want {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	if want == 0 && math.Signbit(float64(got)) {
		t.Fatalf("%s = -0.0, want +0.0", label)
	}
}

func TestBoxConstraintsContractTable(t *testing.T) {
	t.Parallel()
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	nan := float32(math.NaN())
	negZero := float32(math.Copysign(0, -1))

	cases := []struct {
		name           string
		c              BoxConstraints
		boundedW       bool
		boundedH       bool
		tightW         bool
		tightH         bool
		isTight        bool
		wantSmallest   Size
		wantBiggest    Size
		probeSize      Size
		wantConstrain  Size
		probeInf       Size
		wantConstrainI Size
	}{
		{
			name:           "zero value",
			c:              BoxConstraints{},
			boundedW:       true,
			boundedH:       true,
			tightW:         true,
			tightH:         true,
			isTight:        true,
			wantSmallest:   Size{Width: 0, Height: 0},
			wantBiggest:    Size{Width: 0, Height: 0},
			probeSize:      Size{Width: 50, Height: 40},
			wantConstrain:  Size{Width: 0, Height: 0},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: 0, Height: 0},
		},
		{
			name:           "tight both axes",
			c:              BoxConstraints{MinWidth: 120, MaxWidth: 120, MinHeight: 80, MaxHeight: 80},
			boundedW:       true,
			boundedH:       true,
			tightW:         true,
			tightH:         true,
			isTight:        true,
			wantSmallest:   Size{Width: 120, Height: 80},
			wantBiggest:    Size{Width: 120, Height: 80},
			probeSize:      Size{Width: 10, Height: 200},
			wantConstrain:  Size{Width: 120, Height: 80},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: 120, Height: 80},
		},
		{
			name:           "loose both axes",
			c:              BoxConstraints{MinWidth: 10, MaxWidth: 200, MinHeight: 20, MaxHeight: 100},
			boundedW:       true,
			boundedH:       true,
			tightW:         false,
			tightH:         false,
			isTight:        false,
			wantSmallest:   Size{Width: 10, Height: 20},
			wantBiggest:    Size{Width: 200, Height: 100},
			probeSize:      Size{Width: 50, Height: 150},
			wantConstrain:  Size{Width: 50, Height: 100},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: 200, Height: 100},
		},
		{
			name:           "unbounded +Inf both axes",
			c:              BoxConstraints{MinWidth: 0, MaxWidth: posInf, MinHeight: 15, MaxHeight: posInf},
			boundedW:       false,
			boundedH:       false,
			tightW:         false,
			tightH:         false,
			isTight:        false,
			wantSmallest:   Size{Width: 0, Height: 15},
			wantBiggest:    Size{Width: posInf, Height: posInf},
			probeSize:      Size{Width: 300, Height: 5},
			wantConstrain:  Size{Width: 300, Height: 15},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: posInf, Height: posInf},
		},
		{
			name:           "mixed tight width and unbounded height",
			c:              BoxConstraints{MinWidth: 160, MaxWidth: 160, MinHeight: 0, MaxHeight: posInf},
			boundedW:       true,
			boundedH:       false,
			tightW:         true,
			tightH:         false,
			isTight:        false,
			wantSmallest:   Size{Width: 160, Height: 0},
			wantBiggest:    Size{Width: 160, Height: posInf},
			probeSize:      Size{Width: 40, Height: 999},
			wantConstrain:  Size{Width: 160, Height: 999},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: 160, Height: posInf},
		},
		{
			name:           "NaN min and max collapse to 0",
			c:              BoxConstraints{MinWidth: nan, MaxWidth: nan, MinHeight: nan, MaxHeight: 60},
			boundedW:       true,
			boundedH:       true,
			tightW:         true,
			tightH:         false,
			isTight:        false,
			wantSmallest:   Size{Width: 0, Height: 0},
			wantBiggest:    Size{Width: 0, Height: 60},
			probeSize:      Size{Width: nan, Height: nan},
			wantConstrain:  Size{Width: 0, Height: 0},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: 0, Height: 60},
		},
		{
			name:           "negative and -Inf clamp to 0",
			c:              BoxConstraints{MinWidth: -20, MaxWidth: negInf, MinHeight: negInf, MaxHeight: -5},
			boundedW:       true,
			boundedH:       true,
			tightW:         true,
			tightH:         true,
			isTight:        true,
			wantSmallest:   Size{Width: 0, Height: 0},
			wantBiggest:    Size{Width: 0, Height: 0},
			probeSize:      Size{Width: -10, Height: negInf},
			wantConstrain:  Size{Width: 0, Height: 0},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: 0, Height: 0},
		},
		{
			name:           "+Inf min sanitizes to 0 while keeping max",
			c:              BoxConstraints{MinWidth: posInf, MaxWidth: posInf, MinHeight: posInf, MaxHeight: 50},
			boundedW:       false,
			boundedH:       true,
			tightW:         false,
			tightH:         false,
			isTight:        false,
			wantSmallest:   Size{Width: 0, Height: 0},
			wantBiggest:    Size{Width: posInf, Height: 50},
			probeSize:      Size{Width: 75, Height: 75},
			wantConstrain:  Size{Width: 75, Height: 50},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: posInf, Height: 50},
		},
		{
			name:           "inverted min > max collapses to tight min",
			c:              BoxConstraints{MinWidth: 140, MaxWidth: 40, MinHeight: 90, MaxHeight: 0},
			boundedW:       true,
			boundedH:       true,
			tightW:         true,
			tightH:         true,
			isTight:        true,
			wantSmallest:   Size{Width: 140, Height: 90},
			wantBiggest:    Size{Width: 140, Height: 90},
			probeSize:      Size{Width: 50, Height: 50},
			wantConstrain:  Size{Width: 140, Height: 90},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: 140, Height: 90},
		},
		{
			name:           "negative zero sanitizes to +0.0",
			c:              BoxConstraints{MinWidth: negZero, MaxWidth: negZero, MinHeight: negZero, MaxHeight: 40},
			boundedW:       true,
			boundedH:       true,
			tightW:         true,
			tightH:         false,
			isTight:        false,
			wantSmallest:   Size{Width: 0, Height: 0},
			wantBiggest:    Size{Width: 0, Height: 40},
			probeSize:      Size{Width: negZero, Height: negZero},
			wantConstrain:  Size{Width: 0, Height: 0},
			probeInf:       Size{Width: posInf, Height: posInf},
			wantConstrainI: Size{Width: 0, Height: 40},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.c.HasBoundedWidth(); got != tc.boundedW {
				t.Fatalf("HasBoundedWidth() = %v, want %v", got, tc.boundedW)
			}
			if got := tc.c.HasBoundedHeight(); got != tc.boundedH {
				t.Fatalf("HasBoundedHeight() = %v, want %v", got, tc.boundedH)
			}
			if got := tc.c.HasTightWidth(); got != tc.tightW {
				t.Fatalf("HasTightWidth() = %v, want %v", got, tc.tightW)
			}
			if got := tc.c.HasTightHeight(); got != tc.tightH {
				t.Fatalf("HasTightHeight() = %v, want %v", got, tc.tightH)
			}
			if got := tc.c.IsTight(); got != tc.isTight {
				t.Fatalf("IsTight() = %v, want %v", got, tc.isTight)
			}
			sm := tc.c.Smallest()
			assertFloat32PosZeroSafe(t, "Smallest.Width", sm.Width, tc.wantSmallest.Width)
			assertFloat32PosZeroSafe(t, "Smallest.Height", sm.Height, tc.wantSmallest.Height)
			bg := tc.c.Biggest()
			assertFloat32PosZeroSafe(t, "Biggest.Width", bg.Width, tc.wantBiggest.Width)
			assertFloat32PosZeroSafe(t, "Biggest.Height", bg.Height, tc.wantBiggest.Height)
			cs := tc.c.Constrain(tc.probeSize)
			assertFloat32PosZeroSafe(t, "Constrain.Width", cs.Width, tc.wantConstrain.Width)
			assertFloat32PosZeroSafe(t, "Constrain.Height", cs.Height, tc.wantConstrain.Height)
			ci := tc.c.Constrain(tc.probeInf)
			assertFloat32PosZeroSafe(t, "Constrain(+Inf).Width", ci.Width, tc.wantConstrainI.Width)
			assertFloat32PosZeroSafe(t, "Constrain(+Inf).Height", ci.Height, tc.wantConstrainI.Height)
		})
	}
}

func TestLayoutBuilderFourQuadrantAndDefaultGridIsolation(t *testing.T) {
	t.Run("four quadrants observed accurately", func(t *testing.T) {
		var gotQ1, gotQ2, gotQ3, gotQ4 BoxConstraints
		root := Column(
			// Q1: Tight W x Tight H
			LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
				gotQ1 = c
				return Div().Style(NewStyle().Width(20).Height(20).Build())
			}).Style(NewStyle().Width(240).Height(120).Build()),
			// Q2: Tight W x Unbounded H (vertical ScrollView)
			ScrollView(ScrollViewSpec{
				Axis: ScrollAxisVertical,
				Child: LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
					gotQ2 = c
					return Div().Style(NewStyle().Width(20).Height(30).Build())
				}).Style(NewStyle().Width(200).Build()),
			}).Style(NewStyle().Width(200).Height(80).Build()),
			// Q3: Loose W x Tight H (Row with MaxWidth and fixed Height)
			Row(
				LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
					gotQ3 = c
					return Div().Style(NewStyle().Width(60).Height(40).Build())
				}).Style(NewStyle().MaxWidth(180).Height(90).Build()),
			).Style(NewStyle().Width(300).Height(90).Build()),
			// Q4: Unbounded W x Unbounded H (ScrollBoth)
			ScrollView(ScrollViewSpec{
				Axis: ScrollAxisBoth,
				Child: LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
					gotQ4 = c
					return Div().Style(NewStyle().Width(40).Height(40).Build())
				}),
			}).Style(NewStyle().Width(150).Height(60).Build()),
		).Style(NewStyle().Width(400).Height(400).Build())

		_ = newLBHeadless(t, root, 400, 400, true)

		if !gotQ1.IsTight() || gotQ1.MinWidth != 240 || gotQ1.MinHeight != 120 {
			t.Fatalf("Q1 = %+v, want tight 240x120", gotQ1)
		}
		if !gotQ2.HasTightWidth() || gotQ2.MinWidth != 200 || gotQ2.HasBoundedHeight() {
			t.Fatalf("Q2 = %+v, want tight W=200 & unbounded H", gotQ2)
		}
		if gotQ3.HasTightWidth() || !gotQ3.HasBoundedWidth() || gotQ3.MaxWidth != 180 || !gotQ3.HasTightHeight() || gotQ3.MinHeight != 90 {
			t.Fatalf("Q3 = %+v, want loose W<=180 & tight H=90", gotQ3)
		}
		if gotQ4.HasBoundedWidth() || gotQ4.HasBoundedHeight() {
			t.Fatalf("Q4 = %+v, want unbounded W & H", gotQ4)
		}
	})

	t.Run("normal Div stays Flex Row and default LB Grid vs 8+6 override bits vs 5 child-placement bits", func(t *testing.T) {
		// Verify normal Div stays Flex Row: two 40x20 children sit side-by-side.
		// Verify default LB (no container override) uses single-cell Grid: auto-width child stretches to 200.
		overrideCases := []struct {
			name        string
			style       Style
			wantGrid    bool
			wantBitMask func(resolvedStyle) bool
		}{
			// Default: no container bits -> DisplayGrid
			{name: "default", style: NewStyle().Width(200).Height(60).Build(), wantGrid: true},
			// 8 container bits in lbLayoutOverrideSet0
			{name: "sDisplay_Grid", style: NewStyle().Width(200).Height(60).Grid().Build(), wantGrid: true},
			{name: "sDirection_Row", style: NewStyle().Width(200).Height(60).Row().Build(), wantGrid: false},
			{name: "sWrap_FlexWrap", style: NewStyle().Width(200).Height(60).FlexWrap().Build(), wantGrid: false},
			{name: "sAlignItems", style: NewStyle().Width(200).Height(60).AlignItems(Start).Build(), wantGrid: false},
			{name: "sAlignContent", style: NewStyle().Width(200).Height(60).AlignContent(Center).Build(), wantGrid: false},
			{name: "sJustify", style: NewStyle().Width(200).Height(60).JustifyContent(End).Build(), wantGrid: false},
			{name: "sGapX", style: NewStyle().Width(200).Height(60).GapX(8).Build(), wantGrid: false},
			{name: "sGapY", style: NewStyle().Width(200).Height(60).GapY(8).Build(), wantGrid: false},
			// 6 container bits in lbLayoutOverrideSet1
			{name: "sGridColumns", style: NewStyle().Width(200).Height(60).GridColumns(TrackFixed(80), TrackFixed(80)).Build(), wantGrid: false},
			{name: "sGridRows", style: NewStyle().Width(200).Height(60).GridRows(TrackFixed(30)).Build(), wantGrid: false},
			{name: "sJustifyItems", style: NewStyle().Width(200).Height(60).JustifyItems(Start).Build(), wantGrid: false},
			{name: "sGridAutoRows", style: NewStyle().Width(200).Height(60).GridAutoRows(TrackFixed(20)).Build(), wantGrid: false},
			{name: "sGridAutoFlow", style: NewStyle().Width(200).Height(60).GridAutoFlow(GridAutoFlowColumn).Build(), wantGrid: false},
			{name: "sGridAutoColumns", style: NewStyle().Width(200).Height(60).GridAutoColumns(TrackFixed(20)).Build(), wantGrid: false},
			// 5 Grid child-placement bits MUST preserve default single-cell Grid
			{name: "child_sGridColumn", style: NewStyle().Width(200).Height(60).GridColumn(1).Build(), wantGrid: true},
			{name: "child_sGridRow", style: NewStyle().Width(200).Height(60).GridRow(1).Build(), wantGrid: true},
			{name: "child_sGridColumnSpan", style: NewStyle().Width(200).Height(60).GridColumnSpan(2).Build(), wantGrid: true},
			{name: "child_sGridRowSpan", style: NewStyle().Width(200).Height(60).GridRowSpan(2).Build(), wantGrid: true},
			{name: "child_sJustifySelf", style: NewStyle().Width(200).Height(60).JustifySelf(Start).Build(), wantGrid: true},
		}

		// Confirm bit masks cover exact 8 + 6 bits and exclude the 5 child-placement bits.
		wantMask0 := sDisplay | sDirection | sWrap | sAlignItems | sAlignContent | sJustify | sGapX | sGapY
		if lbLayoutOverrideSet0 != wantMask0 {
			t.Fatalf("lbLayoutOverrideSet0 = %#x, want %#x", lbLayoutOverrideSet0, wantMask0)
		}
		wantMask1 := sGridColumns | sGridRows | sJustifyItems | sGridAutoRows | sGridAutoFlow | sGridAutoColumns
		if lbLayoutOverrideSet1 != wantMask1 {
			t.Fatalf("lbLayoutOverrideSet1 = %#x, want %#x", lbLayoutOverrideSet1, wantMask1)
		}
		childBits := sGridColumn | sGridRow | sGridColumnSpan | sGridRowSpan | sJustifySelf
		if lbLayoutOverrideSet1&childBits != 0 {
			t.Fatalf("lbLayoutOverrideSet1 must exclude 5 Grid child-placement bits: overlap=%#x", lbLayoutOverrideSet1&childBits)
		}

		var children []Element
		// Normal Div check
		children = append(children,
			Div(
				Div().ID("div-c1").Style(NewStyle().Width(40).Height(20).Build()),
				Div().ID("div-c2").Style(NewStyle().Width(40).Height(20).Build()),
			).ID("plain-div").Style(NewStyle().Width(200).Height(40).Build()),
		)
		for i, oc := range overrideCases {
			childID := "lb-child-" + oc.name
			lbID := "lb-" + oc.name
			_ = i
			children = append(children,
				LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					// Auto-width child: fills 200px when parent is default DisplayGrid (without explicit GridColumns),
					// stays 0px when parent falls back to Flex Row.
					return Div().ID(childID).Style(NewStyle().Height(20).Build())
				}).ID(lbID).Style(oc.style),
			)
		}
		hc := newLBHeadless(t, Column(children...).Style(NewStyle().Width(300).Height(2000).Build()), 300, 2000, true)

		c1Info, err := hc.Inspect("div-c1")
		if err != nil {
			t.Fatalf("inspect div-c1: %v", err)
		}
		c2Info, err := hc.Inspect("div-c2")
		if err != nil {
			t.Fatalf("inspect div-c2: %v", err)
		}
		if c2Info.Bounds.X != c1Info.Bounds.X+40 || c2Info.Bounds.Y != c1Info.Bounds.Y {
			t.Fatalf("plain Div did not keep Flex Row: c1=%+v c2=%+v", c1Info.Bounds, c2Info.Bounds)
		}

		tree := hc.win.pipeline.tree
		for _, oc := range overrideCases {
			lbNode := findNodeByID(tree.rootNode(), "lb-"+oc.name)
			if lbNode == nil {
				t.Fatalf("missing node lb-%s", oc.name)
			}
			rs, _ := lbNode.effectiveResolvedStyle()
			gotStyle := toLayoutStyle(rs, lbNode.effectiveLayoutDir(), false)
			if rs.set[0]&lbLayoutOverrideSet0 == 0 && rs.set[1]&lbLayoutOverrideSet1 == 0 {
				gotStyle.Display = layout.DisplayGrid
			}
			isGrid := gotStyle.Display == layout.DisplayGrid
			if isGrid != oc.wantGrid {
				t.Fatalf("case %s: resolved DisplayGrid=%v, want %v (set0=%#x set1=%#x)",
					oc.name, isGrid, oc.wantGrid, rs.set[0]&lbLayoutOverrideSet0, rs.set[1]&lbLayoutOverrideSet1)
			}
			chInfo, err := hc.Inspect("lb-child-" + oc.name)
			if err != nil {
				t.Fatalf("inspect lb-child-%s: %v", oc.name, err)
			}
			if oc.wantGrid && chInfo.Bounds.Width != 200 {
				t.Fatalf("case %s: default Grid child width = %v, want 200", oc.name, chInfo.Bounds.Width)
			}
			if !oc.wantGrid && oc.name != "sGridColumns" && oc.name != "sGridRows" && oc.name != "sJustifyItems" &&
				oc.name != "sGridAutoRows" && oc.name != "sGridAutoFlow" && oc.name != "sGridAutoColumns" {
				if chInfo.Bounds.Width != 0 {
					t.Fatalf("case %s: Flex override child width = %v, want 0", oc.name, chInfo.Bounds.Width)
				}
			}
		}
	})
}

func TestLayoutBuilderHandlesLiveCommitAndOwnershipIndex(t *testing.T) {
	t.Run("same LB GlobalKey lossless migration Row to Column preserves local state and NodeID", func(t *testing.T) {
		gk := NewGlobalKey()
		var observedLocal *State[int]
		mounts := 0
		root := LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
			wrapped := Mount(func(*InitContext) *lbStatefulCounter {
				mounts++
				observedLocal = NewState(42)
				return &lbStatefulCounter{state: observedLocal, id: "gk-wrap"}
			}).GlobalKey(gk)
			if c.MaxWidth >= 300 {
				return Row(wrapped).Style(NewStyle().Width(c.MaxWidth).Height(60).Build())
			}
			return Column(wrapped).Style(NewStyle().Width(c.MaxWidth).Height(60).Build())
		}).Style(NewStyle().Flex1().Build())

		hc := newLBHeadless(t, root, 400, 120, true)
		tree := hc.win.pipeline.tree
		idBefore := findNodeByID(tree.rootNode(), "gk-wrap").id
		runLBFrames(t, hc, func(any) {
			observedLocal.Set(99)
		})
		mustOracleResize(t, hc, 200, 120)
		idAfter := findNodeByID(tree.rootNode(), "gk-wrap").id
		if idAfter != idBefore {
			t.Fatalf("same-LB GK migration changed NodeID: %v -> %v", idBefore, idAfter)
		}
		if mounts != 1 {
			t.Fatalf("same-LB GK migration remounted child: mounts=%d, want 1", mounts)
		}
		var gotVal int
		hc.Run(func(any) {
			gotVal = observedLocal.Peek()
		})
		if gotVal != 99 {
			t.Fatalf("migrated state = %d, want 99", gotVal)
		}
	})

	t.Run("cross-host GlobalKey uses unmount-old mount-new across Main, LB_A, LB_B, Overlay", func(t *testing.T) {
		gk := NewGlobalKey()
		hostMode := NewState(0) // 0=Main, 1=LB_A, 2=LB_B, 3=Overlay
		anchorRef := NewRef()
		mounts := 0
		makeTagged := func(tag string) Element {
			return Mount(func(*InitContext) *lbStatefulCounter {
				mounts++
				return &lbStatefulCounter{state: NewState(mounts), id: "gk-node-" + tag}
			}).GlobalKey(gk).ID("gk-node")
		}
		root := Func(func(cx *Cx) Element {
			mode := hostMode.Get(cx)
			var mainSlot Element
			if mode == 0 {
				mainSlot = makeTagged("main")
			}
			var ov Element
			if mode == 3 {
				ov = Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return makeTagged("overlay")
					},
				})
			}
			return Column(
				Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
				mainSlot,
				LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if hostMode.Get(cx) == 1 {
						return makeTagged("lba")
					}
					return nil
				}).Style(NewStyle().Width(80).Height(30).Build()),
				LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if hostMode.Get(cx) == 2 {
						return makeTagged("lbb")
					}
					return nil
				}).Style(NewStyle().Width(80).Height(30).Build()),
				ov,
			).Style(NewStyle().Width(300).Height(300).Build())
		})

		hc := newLBHeadless(t, root, 300, 300, true)
		id0 := findNodeByID(hc.win.pipeline.tree.rootNode(), "gk-node").id
		runLBFrames(t, hc, func(any) { hostMode.Set(1) })
		id1 := findNodeByID(hc.win.pipeline.tree.rootNode(), "gk-node").id
		runLBFrames(t, hc, func(any) { hostMode.Set(2) })
		id2 := findNodeByID(hc.win.pipeline.tree.rootNode(), "gk-node").id
		runLBFrames(t, hc, func(any) { hostMode.Set(3) })
		if id0 == id1 || id1 == id2 {
			t.Fatalf("cross-host GK unexpectedly migrated NodeID: id0=%v id1=%v id2=%v", id0, id1, id2)
		}
		if mounts != 4 {
			t.Fatalf("cross-host GK mounts = %d, want 4", mounts)
		}
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors: %v", errs)
		}
	})

	t.Run("dual-live conflicts in Main and Overlay + cross-domain isolation + rollback preserves live sibling", func(t *testing.T) {
		// 1) Two sibling LBs in Main holding same GK -> errDuplicateGlobalKey caught by ErrorBoundary; sibling A's GK preserved!
		gkSibling := NewGlobalKey()
		var caughtSiblingErr error
		root1 := Row(
			LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return Div().GlobalKey(gkSibling).ID("sib-a").Style(NewStyle().Width(40).Height(20).Build())
			}).Style(NewStyle().Width(80).Height(40).Build()),
			ErrorBoundary(func(*Cx) Element {
				return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					return Div().GlobalKey(gkSibling).ID("sib-b").Style(NewStyle().Width(40).Height(20).Build())
				}).Style(NewStyle().Width(80).Height(40).Build())
			}, func(err error, _ func()) Element {
				caughtSiblingErr = err
				return Div().ID("sib-b-fb").Style(NewStyle().Width(40).Height(20).Build())
			}),
		).Style(NewStyle().Width(300).Height(100).Build())
		hc1 := newLBHeadless(t, root1, 300, 100, true)
		if !errors.Is(caughtSiblingErr, errDuplicateGlobalKey) {
			t.Fatalf("sibling LBs dual-live err = %v, want errDuplicateGlobalKey", caughtSiblingErr)
		}
		sibA := findNodeByID(hc1.win.pipeline.tree.rootNode(), "sib-a")
		if sibA == nil {
			t.Fatal("sibling A must stay alive after sibling B rollback")
		}
		if gotID := hc1.win.pipeline.tree.globalKeys[scopedGlobalKey{hostID: nodeDeferredHostID(sibA), key: gkSibling}]; gotID != sibA.id {
			t.Fatalf("sibling A GlobalKey mapping corrupted after rollback: got %v, want %v", gotID, sibA.id)
		}

		// 2) Main node + LB node dual-live -> errDuplicateGlobalKey, external Main sibling mapping preserved!
		gkMainLB := NewGlobalKey()
		var caughtMainLBErr error
		root2 := Column(
			Div().GlobalKey(gkMainLB).ID("main-owner").Style(NewStyle().Width(40).Height(20).Build()),
			ErrorBoundary(func(*Cx) Element {
				return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					return Div().GlobalKey(gkMainLB).ID("lb-thief").Style(NewStyle().Width(40).Height(20).Build())
				}).Style(NewStyle().Width(80).Height(40).Build())
			}, func(err error, _ func()) Element {
				caughtMainLBErr = err
				return Div().ID("main-lb-fb").Style(NewStyle().Width(40).Height(20).Build())
			}),
		).Style(NewStyle().Width(300).Height(100).Build())
		hc2 := newLBHeadless(t, root2, 300, 100, true)
		if !errors.Is(caughtMainLBErr, errDuplicateGlobalKey) {
			t.Fatalf("main+LB dual-live err = %v, want errDuplicateGlobalKey", caughtMainLBErr)
		}
		mainOwner := findNodeByID(hc2.win.pipeline.tree.rootNode(), "main-owner")
		if mainOwner == nil {
			t.Fatal("main-owner must remain alive")
		}
		if gotID := hc2.win.pipeline.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gkMainLB}]; gotID != mainOwner.id {
			t.Fatalf("main-owner GlobalKey mapping lost after LB rollback: got %v, want %v", gotID, mainOwner.id)
		}

		// 3) Same Overlay two sibling LBs -> errDuplicateGlobalKey; Main vs Overlay & Overlay A vs B -> allowed!
		// 3) Same Overlay two sibling LBs -> errDuplicateGlobalKey (preserving sibling A's live mapping);
		//    distinct GlobalKeys across Main and Overlays coexist cleanly.
		gkOvDup := NewGlobalKey()
		gkMain := NewGlobalKey()
		gkOv2 := NewGlobalKey()
		aRef1, aRef2 := NewRef(), NewRef()
		var caughtOvDup error
		root3 := Column(
			Div().Ref(aRef1).GlobalKey(gkMain).ID("main-owner-3").Style(NewStyle().Width(40).Height(20).Build()),
			Div().Ref(aRef2).Style(NewStyle().Width(40).Height(20).Build()),
			Overlay(OverlaySpec{
				AnchorRef: aRef1,
				Placement: OverlayBelow,
				Content: func(*Cx) Element {
					return Row(
						LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
							return Div().GlobalKey(gkOvDup).ID("ov-lb-a").Style(NewStyle().Width(30).Height(20).Build())
						}).Style(NewStyle().Width(40).Height(30).Build()),
						ErrorBoundary(func(*Cx) Element {
							return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
								return Div().GlobalKey(gkOvDup).ID("ov-lb-b").Style(NewStyle().Width(30).Height(20).Build())
							}).Style(NewStyle().Width(40).Height(30).Build())
						}, func(err error, _ func()) Element {
							caughtOvDup = err
							return Div().ID("ov-lb-fb").Style(NewStyle().Width(30).Height(20).Build())
						}),
					).Style(NewStyle().Width(160).Height(40).Build())
				},
			}),
			Overlay(OverlaySpec{
				AnchorRef: aRef2,
				Placement: OverlayBelow,
				Content: func(*Cx) Element {
					return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
						return Div().GlobalKey(gkOv2).ID("ov2-owner").Style(NewStyle().Width(30).Height(20).Build())
					}).Style(NewStyle().Width(60).Height(30).Build())
				},
			}),
		).Style(NewStyle().Width(300).Height(200).Build())
		hc3 := newLBHeadless(t, root3, 300, 200, true)
		if !errors.Is(caughtOvDup, errDuplicateGlobalKey) {
			t.Fatalf("same-overlay sibling LBs dual-live err = %v, want errDuplicateGlobalKey", caughtOvDup)
		}
		ovLBA := findNodeByID(hc3.win.pipeline.tree.rootNode(), "ov-lb-a")
		if ovLBA == nil {
			t.Fatal("ov-lb-a must stay alive after ov-lb-b rollback")
		}
		if got := hc3.win.pipeline.tree.globalKeys[scopedGlobalKey{hostID: nodeDeferredHostID(ovLBA), key: gkOvDup}]; got != ovLBA.id {
			t.Fatalf("ov-lb-a GlobalKey mapping corrupted after rollback: got %v, want %v", got, ovLBA.id)
		}
		if _, err := hc3.Inspect("ov2-owner"); err != nil {
			t.Fatalf("ov2-owner should stay alive: %v", err)
		}
	})

	t.Run("frame handle index drops a key-matched child when it loses its GK", func(t *testing.T) {
		gk := NewGlobalKey()
		root := LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
			if c.MaxWidth >= 300 {
				return Row(
					Div().Key("holder").GlobalKey(gk).ID("first-holder").Style(NewStyle().Width(40).Height(20).Build()),
					Div().Key("other").ID("other-box").Style(NewStyle().Width(40).Height(20).Build()),
				).Style(NewStyle().Width(c.MaxWidth).Height(40).Build())
			}
			// Unmount the GK node on resize so the frame handle index drops it.
			return Row(
				Div().Key("holder").ID("dropped-holder").Style(NewStyle().Width(40).Height(20).Build()),
			).Style(NewStyle().Width(c.MaxWidth).Height(40).Build())
		}).Style(NewStyle().Flex1().Build())

		hc := newLBHeadless(t, root, 360, 100, true)
		tree := hc.win.pipeline.tree
		first := findNodeByID(tree.rootNode(), "first-holder")
		if first == nil {
			t.Fatal("missing first-holder")
		}
		sgk := scopedGlobalKey{hostID: nodeDeferredHostID(first), key: gk}
		if got := tree.globalKeys[sgk]; got != first.id {
			t.Fatalf("initial globalKeys[%+v] = %v, want %v", sgk, got, first.id)
		}

		// Resize unmounts first-holder end-to-end and commits the sealed index.
		mustOracleResize(t, hc, 220, 100)
		if _, exists := tree.globalKeys[sgk]; exists {
			t.Fatalf("expected globalKeys[%+v] deleted after LB unmount", sgk)
		}
	})

	t.Run("InnerLB direct reuse catches conflict against outer sibling", func(t *testing.T) {
		gk := NewGlobalKey()
		addDup := NewState(false)
		var caughtErr error
		innerLB := LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
			return Div().GlobalKey(gk).ID("inner-gk").Style(NewStyle().Width(30).Height(20).Build())
		}).Key("inner-lb").Style(NewStyle().Width(60).Height(30).Build())

		root := ErrorBoundary(func(cx *Cx) Element {
			dup := addDup.Get(cx)
			var extra Element
			if dup {
				extra = Div().GlobalKey(gk).ID("outer-dup").Style(NewStyle().Width(30).Height(20).Build())
			}
			// Outer Component re-reconciles innerLB directly without dirtying the inner LB.
			return Column(innerLB, extra).Style(NewStyle().Width(200).Height(100).Build())
		}, func(err error, _ func()) Element {
			caughtErr = err
			return Div().ID("retained-fb").Style(NewStyle().Width(40).Height(20).Build())
		})

		hc := newLBHeadless(t, root, 200, 100, true)
		if _, err := hc.Inspect("inner-gk"); err != nil {
			t.Fatalf("expected inner-gk mounted initially: %v", err)
		}
		runLBFrames(t, hc, func(any) { addDup.Set(true) })
		if !errors.Is(caughtErr, errDuplicateGlobalKey) {
			t.Fatalf("retained InnerLB duplicate GK err = %v, want errDuplicateGlobalKey", caughtErr)
		}
	})

	t.Run("boundary rollback preserves deferred LB ownership invariants", func(t *testing.T) {
		// Site 1: callInBoundary (panic inside ErrorBoundary build after reconciling child LB & GK)
		gk1 := NewGlobalKey()
		fail1 := NewState(false)
		var err1 error
		root1 := ErrorBoundary(func(cx *Cx) Element {
			doFail := fail1.Get(cx)
			return Column(
				LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					return Div().GlobalKey(gk1).ID("b1-inner").Style(NewStyle().Width(30).Height(20).Build())
				}).Key("b1-lb").Style(NewStyle().Width(60).Height(30).Build()),
				Func(func(*Cx) Element {
					if doFail {
						panic("site1-callInBoundary")
					}
					return Div().Style(NewStyle().Width(10).Height(10).Build())
				}),
			).Style(NewStyle().Width(100).Height(80).Build())
		}, func(err error, _ func()) Element {
			err1 = err
			return Div().GlobalKey(gk1).ID("b1-fb").Style(NewStyle().Width(30).Height(20).Build())
		})
		hc1 := newLBHeadless(t, root1, 100, 80, true)
		runLBFrames(t, hc1, func(any) { fail1.Set(true) })
		if err1 == nil {
			t.Fatal("site1 should catch panic")
		}
		if _, err := hc1.Inspect("b1-fb"); err != nil {
			t.Fatalf("site1 fallback should mount cleanly using gk1: %v", err)
		}

		// Site 2: boundarySubNeedsRun (Computed depPull panic inside ErrorBoundary subscription check)
		trigger2 := NewState(0)
		badComp := NewComputed(func(rc ReadContext) int {
			v := trigger2.Get(rc)
			if v > 0 {
				panic("site2-depPull")
			}
			return v
		})
		var err2 error
		root2 := ErrorBoundary(func(cx *Cx) Element {
			_ = badComp.Get(cx)
			return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return Div().ID("b2-ok").Style(NewStyle().Width(20).Height(20).Build())
			}).Style(NewStyle().Width(60).Height(30).Build())
		}, func(err error, _ func()) Element {
			err2 = err
			return Div().ID("b2-fb").Style(NewStyle().Width(20).Height(20).Build())
		})
		hc2 := newLBHeadless(t, root2, 100, 80, true)
		runLBFrames(t, hc2, func(any) { trigger2.Set(1) })
		if err2 == nil {
			t.Fatal("site2 boundarySubNeedsRun should catch Computed depPull panic")
		}
		if _, err := hc2.Inspect("b2-fb"); err != nil {
			t.Fatalf("site2 fallback not mounted: %v", err)
		}

		// Site 3: reconcileBoundaryFallback (inner fallback panics after mounting an LB child -> outer boundary catches)
		fail3 := NewState(false)
		var outerErr3 error
		root3 := ErrorBoundary(func(cx *Cx) Element {
			return ErrorBoundary(func(cx *Cx) Element {
				if fail3.Get(cx) {
					panic("inner-boom")
				}
				return Div().ID("b3-ok").Style(NewStyle().Width(20).Height(20).Build())
			}, func(_ error, _ func()) Element {
				return Column(
					LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
						return Div().ID("b3-fb-lb").Style(NewStyle().Width(20).Height(20).Build())
					}).Style(NewStyle().Width(40).Height(20).Build()),
					Func(func(*Cx) Element {
						panic("site3-fallback-boom")
					}),
				)
			})
		}, func(err error, _ func()) Element {
			outerErr3 = err
			return Div().ID("b3-outer-fb").Style(NewStyle().Width(20).Height(20).Build())
		})
		hc3 := newLBHeadless(t, root3, 100, 80, true)
		runLBFrames(t, hc3, func(any) { fail3.Set(true) })
		if outerErr3 == nil {
			t.Fatal("site3 outer ErrorBoundary should catch inner fallback failure")
		}
		if _, err := hc3.Inspect("b3-outer-fb"); err != nil {
			t.Fatalf("site3 outer fallback not mounted: %v", err)
		}
	})

	t.Run("pure resize mounts and unmounts Ref + EditableText + ScrollController with Oracle", func(t *testing.T) {
		ref := NewRef()
		tfState := NewTextFieldState("hello")
		sc := NewScrollController()
		root := LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
			if c.MaxWidth >= 300 {
				return Column(
					Div().Ref(ref).ID("live-ref").Style(NewStyle().Width(80).Height(20).Build()),
					EditableText(EditableTextSpec{State: tfState}).ID("live-tf").Style(NewStyle().Width(120).Height(28).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: sc,
						Child:      Div().Style(NewStyle().Width(100).Height(400).Build()),
					}).ID("live-sv").Style(NewStyle().Width(120).Height(60).Build()),
				).Style(NewStyle().Width(c.MaxWidth).Height(140).Build())
			}
			return Div().ID("compact-empty").Style(NewStyle().Width(40).Height(20).Build())
		}).Style(NewStyle().Flex1().Build())

		hc := newLBHeadless(t, root, 360, 200, true)
		tree := hc.win.pipeline.tree
		if !ref.NodeID().Valid() {
			t.Fatal("Ref must be live initially")
		}
		if !tree.textFieldHosts[tfState].nodeID.Valid() {
			t.Fatal("TextFieldState host must be live initially")
		}
		if !tree.scrollControllers[sc].Valid() {
			t.Fatal("ScrollController host must be live initially")
		}

		// Pure resize (0 Phase 1 renders!) unmounts all three handles.
		rendersBefore := hc.win.pipeline.counters.Renders
		mustOracleResize(t, hc, 200, 200)
		if hc.win.pipeline.counters.Renders != rendersBefore {
			t.Fatalf("pure resize unexpectedly ran Phase 1 Renders: %d -> %d", rendersBefore, hc.win.pipeline.counters.Renders)
		}
		if ref.NodeID().Valid() {
			t.Fatal("Ref must be detached after pure-resize unmount")
		}
		if tree.textFieldHosts[tfState].nodeID.Valid() {
			t.Fatal("TextFieldState host must be detached after pure-resize unmount")
		}
		if tree.scrollControllers[sc].Valid() {
			t.Fatal("ScrollController must be detached after pure-resize unmount")
		}

		// Pure resize back remounts all three handles cleanly.
		mustOracleResize(t, hc, 360, 200)
		if !ref.NodeID().Valid() {
			t.Fatal("Ref must reattach on pure-resize remount")
		}
		if !tree.textFieldHosts[tfState].nodeID.Valid() {
			t.Fatal("TextFieldState host must reattach on pure-resize remount")
		}
		if !tree.scrollControllers[sc].Valid() {
			t.Fatal("ScrollController must reattach on pure-resize remount")
		}
	})
}

func TestLayoutBuilderEditableMultiLineScrollController(t *testing.T) {
	st := NewTextFieldState(makeNumberedLines(60))
	ctrl := NewScrollController()
	var scrollCallbacks int
	var runCmd func(*Cx)
	root := LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
		if c.MaxWidth < 160 {
			return Div().ID("lb-ed-compact").Style(NewStyle().Width(60).Height(20).Build())
		}
		edW := min(c.MaxWidth-20, 220)
		return Column(
			EditableText(EditableTextSpec{
				State:            st,
				LineLimits:       MultiLine(3, 5),
				ScrollController: ctrl,
				ScrollChain:      ScrollChainContain,
				OnScroll: func(_ *Cx, _ ScrollInfo) {
					scrollCallbacks++
				},
			}).ID("lb-ed").Style(NewStyle().Width(edW).Height(90).Build()),
			Div().ID("lb-btn").OnClick(func(cx *Cx) {
				if runCmd != nil {
					runCmd(cx)
				}
			}).Style(NewStyle().Width(40).Height(20).Build()),
		).Style(NewStyle().Width(c.MaxWidth).Height(120).Build())
	}).Style(NewStyle().Flex1().Build())

	hc := newLBHeadless(t, root, 360, 200, true)
	tree := hc.win.pipeline.tree
	clickBtn := func(fn func(*Cx)) {
		t.Helper()
		runCmd = fn
		btnID, err := tree.lookupByID("lb-btn")
		if err != nil {
			t.Fatalf("lb-btn lookup failed: %v", err)
		}
		b := tree.arena.resolve(btnID).bounds
		pt := Point{X: b.X + 5, Y: b.Y + 5}
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hc.Settle()
	}

	edID, err := tree.lookupByID("lb-ed")
	if err != nil {
		t.Fatalf("lb-ed not mounted: %v", err)
	}
	edNode := tree.arena.resolve(edID)
	if edNode.flags&(flagScrollable|flagClips) != flagScrollable|flagClips {
		t.Fatalf("lb-ed flags = %v, want scrollable+clips", edNode.flags)
	}
	if tree.scrollControllers[ctrl] != edID {
		t.Fatalf("ScrollController bound to %v, want %v", tree.scrollControllers[ctrl], edID)
	}
	sc := edNode.scrollCold()
	if sc == nil || sc.max.Y <= 0 {
		t.Fatalf("syncPlacedEditableScrollMetrics did not populate max.Y after Phase 3b: sc=%+v", sc)
	}
	wideMaxY := sc.max.Y

	var settled bool
	clickBtn(func(cx *Cx) {
		ctrl.ScrollToY(cx, 40, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settled = ok }})
	})
	if !settled || ctrl.Offset().Y != 40 {
		t.Fatalf("ScrollToY(40) inside LB failed: settled=%v offset=%v", settled, ctrl.Offset())
	}
	if scrollCallbacks == 0 {
		t.Fatal("expected OnScroll callback to fire for EditableText inside LB")
	}

	// Pure resize narrows LB width -> Phase 3b re-layout must resync editable scroll metrics.
	rendersBefore := hc.win.pipeline.counters.Renders
	mustOracleResize(t, hc, 180, 200)
	if hc.win.pipeline.counters.Renders != rendersBefore {
		t.Fatalf("pure resize unexpectedly ran Phase 1: %d -> %d", rendersBefore, hc.win.pipeline.counters.Renders)
	}
	edID, err = tree.lookupByID("lb-ed")
	if err != nil {
		t.Fatalf("lb-ed missing after narrow resize: %v", err)
	}
	edNode = tree.arena.resolve(edID)
	if edNode.scrollCold().viewport.Width != 160 {
		t.Fatalf("narrow viewport width = %v, want 160", edNode.scrollCold().viewport.Width)
	}
	if edNode.scrollCold().max.Y < wideMaxY {
		t.Fatalf("narrower wrap unexpectedly reduced max.Y: wide=%v narrow=%v", wideMaxY, edNode.scrollCold().max.Y)
	}

	// Focus EditableText and trigger caret reveal to the bottom after Phase 3b.
	hc.Focus(uint64(edID))
	st.SetSelection(CollapsedSelection(len(st.PeekText())))
	hc.SendText("Z")
	hc.Settle()
	if ctrl.Offset().Y <= 40 {
		t.Fatalf("expected caret reveal to scroll EditableText toward bottom, got offset=%v", ctrl.Offset())
	}

	// Pure resize unmounts EditableText and unbinds ScrollController cleanly.
	mustOracleResize(t, hc, 120, 200)
	if tree.scrollControllers[ctrl].Valid() {
		t.Fatalf("ScrollController still bound after LB unmount: %v", tree.scrollControllers[ctrl])
	}
	unmountedSettled := true
	runLBFrames(t, hc, func(any) {
		ctrl.ScrollToY(tree.baseCx(), 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { unmountedSettled = ok }})
	})
	if unmountedSettled {
		t.Fatal("ScrollToY on unmounted LB EditableText must settle false")
	}

	// Pure resize remounts EditableText and rebinds ScrollController cleanly.
	mustOracleResize(t, hc, 360, 200)
	edID, err = tree.lookupByID("lb-ed")
	if err != nil || tree.scrollControllers[ctrl] != edID {
		t.Fatalf("ScrollController did not rebind on remount: err=%v bound=%v edID=%v", err, tree.scrollControllers[ctrl], edID)
	}
	remountSettled := false
	clickBtn(func(cx *Cx) {
		ctrl.ScrollToY(cx, 25, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { remountSettled = ok }})
	})
	if !remountSettled || ctrl.Offset().Y != 25 {
		t.Fatalf("ScrollToY(25) after remount failed: settled=%v offset=%v", remountSettled, ctrl.Offset())
	}
}

func TestLayoutBuilderRestoredAfterFailedMigration(t *testing.T) {
	envKey := NewEnvironmentKey("default")
	key := NewGlobalKey()
	move := NewState(false)
	var builderEnv, childEnv string
	box := func() Element {
		return Column(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			builderEnv = ReadEnvironment(cx, envKey)
			return Mount(func(*InitContext) *probeComp {
				return &probeComp{name: "child", buildFn: func(cx *Cx) Element {
					childEnv = ReadEnvironment(cx, envKey)
					return Text(childEnv)
				}}
			}).ID("child")
		}).ID("lb").Style(NewStyle().Height(20).Build())).GlobalKey(key)
	}
	hc := newLBHeadless(t, Func(func(cx *Cx) Element {
		if move.Get(cx) {
			return Row(
				WithEnvironment(envKey, "b", Div(box()).ID("b")),
				Func(func(*Cx) Element { panic("move failed") }),
			)
		}
		return Row(Text("left"), WithEnvironment(envKey, "a", Div(box()).ID("a")))
	}), 200, 100, true)
	root := hc.win.pipeline.tree.rootNode()
	lbNode, child := findNodeByID(root, "lb"), findNodeByID(root, "child")

	move.Set(true)
	expectPanicString(t, "move failed", hc.Frame)
	if !lbNode.layoutBuilderCold().pendingParentMigrated || lbNode.dirty&dirtyPostLayout == 0 {
		t.Fatal("restored builder is not pending")
	}
	if child.cold.buildSub.state == computedDirty {
		t.Fatal("content of the restored builder was invalidated directly")
	}

	builderEnv, childEnv = "", ""
	move.Set(false)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
	if builderEnv != "a" || childEnv != "a" {
		t.Fatalf("environment after recovery: builder %q, child %q, want a", builderEnv, childEnv)
	}
}

func TestLayoutBuilderReportsErrorsOfItsContent(t *testing.T) {
	for _, test := range []struct {
		name         string
		buildFails   bool
		inner, outer int
	}{
		{"content recovers", false, 1, 0},
		{"builder fails after its content recovered", true, 0, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			inner, outer := 0, 0
			fallback := func(error, func()) Element { return Text("fallback") }
			hc := newLBHeadless(t, ErrorBoundary(func(*Cx) Element {
				return LayoutBuilder(func(*Cx, BoxConstraints) Element {
					return Row(
						ErrorBoundary(func(*Cx) Element { panic("content") }, fallback).OnError(func(error) { inner++ }),
						Func(func(*Cx) Element {
							if test.buildFails {
								panic("builder")
							}
							return nil
						}),
					)
				}).Style(NewStyle().Width(100).Height(40).Build())
			}, fallback).OnError(func(error) { outer++ }), 200, 100, true)
			hc.Frame()
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatal(err)
			}
			if inner != test.inner || outer != test.outer {
				t.Fatalf("reported content %d, builder %d times, want %d and %d", inner, outer, test.inner, test.outer)
			}
		})
	}
}

// Builders nested in an auto-sized sibling build one level per wave, and each level
// moves the width left for the builder next to them. That builder has to end up with the
// final width, and the chain is not a feedback cycle.
func TestLayoutBuilderFollowsNestedBuildersOfItsSibling(t *testing.T) {
	for depth := 1; depth < maxLayoutBuilderNestingDepth; depth++ {
		for _, first := range []bool{true, false} {
			t.Run(fmt.Sprintf("depth %d/first %v", depth, first), func(t *testing.T) {
				extra := NewState[float32](20)
				builds := 0
				var last float32
				var nest func(level int, width float32) Element
				nest = func(level int, width float32) Element {
					box := Div().Style(NewStyle().Width(width).Height(10).Shrink(0).Build())
					if level == 0 {
						return box
					}
					return LayoutBuilder(func(*Cx, BoxConstraints) Element {
						return Row(box, nest(level-1, width))
					}).Style(NewStyle().Shrink(0).Build())
				}
				root := Func(func(cx *Cx) Element {
					follower := LayoutBuilder(func(cx *Cx, c BoxConstraints) Element {
						if !IsVerifyReadOnly(cx) {
							builds++
							last = c.MaxWidth
						}
						return Div().Style(NewStyle().Width(10).Height(10).Build())
					}).ID("follower").Style(NewStyle().Flex1().Build())
					items := []Element{follower, nest(depth, extra.Get(cx))}
					if !first {
						slices.Reverse(items)
					}
					return Column(Row(items...)).Style(NewStyle().Width(400).Height(100).Build())
				})
				hc := newLBHeadless(t, root, 400, 100, true)
				check := func(label string, want float32) {
					t.Helper()
					if last != want || builds != 2 {
						t.Fatalf("%s: last width %v after %d builds, want %v after 2", label, last, builds, want)
					}
					if info, err := hc.Inspect("follower"); err != nil || info.Bounds.Width != want {
						t.Fatalf("%s: follower = %+v, err=%v, want width %v", label, info.Bounds, err, want)
					}
					if errs := hc.Errors(); len(errs) != 0 {
						t.Fatalf("%s: errors = %v", label, errs)
					}
					builds = 0
				}
				levels := float32(depth + 1)
				check("mount", 400-20*levels)
				runLBFrames(t, hc, func(any) { extra.Set(30) })
				check("update", 400-30*levels)
			})
		}
	}
}

// The check for pending logical work must report a hidden builder's trigger. Otherwise
// it clears the path to a node that is still dirty.
func TestHiddenLayoutBuilderTriggerIsPendingWork(t *testing.T) {
	hidden, val := NewState(false), NewState[float32](10)
	hc := newLBHeadless(t, Func(func(cx *Cx) Element {
		return Column(Div(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			return Div().ID("leaf").Style(NewStyle().Width(val.Get(cx)).Height(10).Build())
		}).ID("lb").Style(NewStyle().Width(80).Height(20).Hidden(hidden.Get(cx)).Build())))
	}), 200, 100, true)
	runLBFrames(t, hc, func(any) { hidden.Set(true) })
	tree := hc.win.pipeline.tree
	hc.app.Batch(func() { val.Set(30) })
	if !resolvePostLayoutLogicalWork(tree, tree.rootNode()) {
		t.Fatal("the trigger of the hidden builder is not reported")
	}
	lb := findNodeByID(tree.rootNode(), "lb")
	for cur := lb.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.dirty&subDirtyPostLayout == 0 {
			t.Fatalf("%v above a pending builder lost subDirtyPostLayout", cur.kind)
		}
	}
	mustOracleFrame(t, hc)
	if resolvePostLayoutLogicalWork(tree, tree.rootNode()) {
		t.Fatal("the hidden builder still reports work after a frame")
	}
	runLBFrames(t, hc, func(any) { hidden.Set(false) })
	if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
		t.Fatalf("leaf = %+v, err=%v, want width 30", info.Bounds, err)
	}
}

func TestLayoutBuilderElementOptions(t *testing.T) {
	bound, opacity, ref := NewState(true), NewState[float32](0.5), NewRef()
	hc := newLBHeadless(t, Func(func(cx *Cx) Element {
		bindings := PaintBindings{}
		if bound.Get(cx) {
			bindings.Opacity = opacity
		}
		return LayoutBuilder(func(*Cx, BoxConstraints) Element { return lbTestBox("leaf", 20) }).
			ID("lb").ScopeID("panel").Ref(ref).Private().Disabled(true).Paint(bindings)
	}), 200, 100, true)
	node := findNodeByID(hc.win.pipeline.tree.rootNode(), "lb")
	if ref.NodeID() != node.id {
		t.Fatalf("ref = %v, want %v", ref.NodeID(), node.id)
	}
	if !slices.Equal(node.cold.scopeIDs, []string{"panel"}) {
		t.Fatalf("scope IDs = %q, want panel", node.cold.scopeIDs)
	}
	if leaf := findNodeByID(node, "leaf"); node.flags&flagPrivate == 0 || leaf.flags&flagDisabled == 0 {
		t.Fatalf("private or disabled is missing: builder %#x, content %#x", node.flags, leaf.flags)
	}
	if !node.hasPaintBindings() {
		t.Fatal("the paint bindings are missing")
	}
	runLBFrames(t, hc, func(any) { bound.Set(false) })
	if node.hasPaintBindings() {
		t.Fatal("empty bindings did not clear the previous ones")
	}
}

// Content below a builder can depend on a Computed that was only possibly changed. The
// check for pending logical work has to evaluate it, and must not report an unchanged one.
func TestLayoutBuilderContentComputedIsPendingWork(t *testing.T) {
	anchorRef := NewRef()
	hosts := map[string]func(content Element) Element{
		"main": func(content Element) Element { return content },
		"overlay": func(content Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element { return content }}),
			)
		},
	}
	for name, host := range hosts {
		t.Run(name, func(t *testing.T) {
			raw, builds := NewState(0), 0
			parity := NewComputed(func(rc ReadContext) int { return raw.Get(rc) % 2 })
			hc := newLBHeadless(t, host(countingLB(&builds, func(*Cx) Element {
				return Row(lbTestBox("still", 10), lbTestFunc("leaf", func(cx *Cx) float32 { return float32(20 + 10*parity.Get(cx)) }))
			})), 300, 200, true)
			lb := findNodeByID(hc.win.pipeline.tree.rootNode(), "lb").layoutBuilderCold()
			hc.app.Batch(func() { raw.Set(2) })
			if !lb.subReconcileDirty {
				t.Fatal("the possible change did not reach the builder")
			}
			if hc.win.hasLogicalWorkForDiscreteFlush() || lb.subReconcileDirty {
				t.Fatal("an unchanged Computed is reported as work")
			}
			hc.app.Batch(func() { raw.Set(3) })
			if !hc.win.hasLogicalWorkForDiscreteFlush() {
				t.Fatal("a changed Computed is not reported as work")
			}
			mustOracleFrame(t, hc)
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 || builds != 1 {
				t.Fatalf("leaf = %+v, err=%v after %d builds, want width 30 after 1", info.Bounds, err, builds)
			}
		})
	}
}
