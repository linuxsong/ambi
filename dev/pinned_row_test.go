package dev_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestPinnedRowBlackBoxHeadless(t *testing.T) {
	t.Parallel()

	scrollRef := core.NewRef()
	ctrl := core.NewScrollController()
	var clicks []string
	recordClick := func(name string) func(*core.Cx) {
		return func(*core.Cx) {
			clicks = append(clicks, name)
		}
	}

	scrollStyle := core.NewStyle().WidthPercent(100).Height(120).OverflowXScroll().Build()
	rowStyle := core.NewStyle().Width(1000).Height(60).Build()
	pinStyle := core.NewStyle().Width(80).Height(60).PaddingLeft(12).PaddingTop(10).Background(core.ColorSurface).Build()
	innerStyle := core.NewStyle().Width(40).Height(20).Background(core.ColorAccent).Build()
	centerStyle := core.NewStyle().Width(210).Height(60).PaddingLeft(15).PaddingTop(10).Background(core.ColorBackground).Build()

	root := core.ScrollView(core.ScrollViewSpec{
		Axis:       core.ScrollAxisHorizontal,
		Controller: ctrl,
		Child: core.PinnedRow(
			core.PinnedRowSpec{
				ScrollSource: scrollRef,
				StartCount:   1,
				EndCount:     1,
				PinSurface:   core.ColorSurface,
				PinShadow:    true,
			},
			core.Div().ID("pin-left").Style(pinStyle).Focusable(true).OnClick(recordClick("pin-left")).Child(
				core.Div().ID("pin-left-inner").Style(innerStyle).Focusable(true).OnClick(recordClick("pin-left-inner")),
			),
			core.Div().ID("mid-0").Style(centerStyle).Focusable(true).OnClick(recordClick("mid-0")),
			core.Div().ID("mid-1").Style(centerStyle).Focusable(true).OnClick(recordClick("mid-1")).Child(
				core.Div().ID("mid-1-inner").Style(innerStyle).Focusable(true).OnClick(recordClick("mid-1-inner")),
			),
			core.Div().ID("mid-2").Style(centerStyle).Focusable(true).OnClick(recordClick("mid-2")),
			core.Div().ID("mid-3").Style(centerStyle).Focusable(true).OnClick(recordClick("mid-3")),
			core.Div().ID("pin-right").Style(pinStyle).Focusable(true).OnClick(recordClick("pin-right")).Child(
				core.Div().ID("pin-right-inner").Style(innerStyle).Focusable(true).OnClick(recordClick("pin-right-inner")),
			),
		).ID("pinned-row").Style(rowStyle),
	}).ID("scroller").Ref(scrollRef).Style(scrollStyle)

	h := dev.NewHeadless(root, dev.WithSize(400, 120), dev.WithVerifyIncremental(true))
	defer h.Close()

	allIDs := []string{
		"pinned-row",
		"pin-left", "pin-left-inner",
		"mid-0", "mid-1", "mid-1-inner", "mid-2", "mid-3",
		"pin-right", "pin-right-inner",
	}

	assertProjectedBoundsMatch := func(phase string) map[string]dev.InspectInfo {
		t.Helper()
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("%s: VerifyIncremental failed: %v", phase, err)
		}
		axRoot := h.AccessibilityTree()
		if axRoot == nil {
			t.Fatalf("%s: AccessibilityTree() returned nil", phase)
		}
		infos := make(map[string]dev.InspectInfo, len(allIDs))
		for _, id := range allIDs {
			info, err := dev.Inspect(h, id)
			if err != nil {
				t.Fatalf("%s: Inspect(%q) failed: %v", phase, id, err)
			}
			infos[id] = info
			semNode, ok := h.Find(id)
			if !ok {
				t.Fatalf("%s: SemanticTree Find(%q) not found", phase, id)
			}
			if got := semNode.Bounds(); got != info.Bounds {
				t.Fatalf("%s: SemNode(%q).Bounds() = %+v, want Inspect window bounds %+v", phase, id, got, info.Bounds)
			}
			axNode := axRoot.Find(id)
			if axNode == nil {
				t.Fatalf("%s: AccessibilityTree Find(%q) not found", phase, id)
			}
			if axNode.Bounds != info.Bounds {
				t.Fatalf("%s: AXNode(%q).Bounds = %+v, want Inspect window bounds %+v", phase, id, axNode.Bounds, info.Bounds)
			}
		}
		return infos
	}

	// 1. Initial frame (400px viewport, offset=0): left at X=0, right stuck at X=320.
	infos0 := assertProjectedBoundsMatch("initial-offset-0")
	if infos0["pin-left"].Bounds.X != 0 || infos0["pin-left-inner"].Bounds.X != 12 {
		t.Fatalf("initial left bounds = %+v / %+v", infos0["pin-left"].Bounds, infos0["pin-left-inner"].Bounds)
	}
	if infos0["pin-right"].Bounds.X != 320 || infos0["pin-right-inner"].Bounds.X != 332 {
		t.Fatalf("initial stuck right bounds = %+v / %+v", infos0["pin-right"].Bounds, infos0["pin-right-inner"].Bounds)
	}

	// 2. Scroll horizontally to X=250: both sides stuck, center columns shifted by -250.
	h.Scroll(200, 30, 250, 0)
	infos250 := assertProjectedBoundsMatch("scrolled-250")
	if infos250["pin-left"].Bounds.X != 0 || infos250["pin-left-inner"].Bounds.X != 12 {
		t.Fatalf("scrolled-250 left bounds = %+v / %+v", infos250["pin-left"].Bounds, infos250["pin-left-inner"].Bounds)
	}
	if infos250["pin-right"].Bounds.X != 320 || infos250["pin-right-inner"].Bounds.X != 332 {
		t.Fatalf("scrolled-250 right bounds = %+v / %+v", infos250["pin-right"].Bounds, infos250["pin-right-inner"].Bounds)
	}
	if infos250["mid-1"].Bounds.X != 290-250 || infos250["mid-1-inner"].Bounds.X != 305-250 {
		t.Fatalf("scrolled-250 mid-1 bounds = %+v / %+v", infos250["mid-1"].Bounds, infos250["mid-1-inner"].Bounds)
	}

	// Overlap clicks: left/right pinned columns occlude underlying center columns; center channel hits mid-1.
	clicks = clicks[:0]
	h.ClickAt(core.Point{X: 30, Y: 20})
	h.ClickAt(core.Point{X: 350, Y: 20})
	h.ClickAt(core.Point{X: 160, Y: 20})
	if len(clicks) != 3 || clicks[0] != "pin-left-inner" || clicks[1] != "pin-right-inner" || clicks[2] != "mid-1" {
		t.Fatalf("overlap clicks = %v, want [pin-left-inner pin-right-inner mid-1]", clicks)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("post-click VerifyIncremental failed: %v", err)
	}

	// 3. Focus offscreen center column mid-3 -> revealed completely inside safe center channel [80, 320].
	h.Focus(infos250["mid-3"].NodeID)
	h.Settle()
	infosFocus := assertProjectedBoundsMatch("focus-mid-3")
	mid3Vis := infosFocus["mid-3"].VisibleRect
	if mid3Vis.X < 80 || mid3Vis.X+mid3Vis.Width > 320 || mid3Vis.Width != 210 {
		t.Fatalf("focused mid-3 VisibleRect = %+v, want full 210px inside [80, 320]", mid3Vis)
	}
	// Focusing already-visible pin-left must keep horizontal scroll offset unchanged.
	scBefore, err := dev.Inspect(h, "scroller")
	if err != nil {
		t.Fatalf("Inspect(scroller) failed: %v", err)
	}
	h.Focus(infosFocus["pin-left"].NodeID)
	h.Settle()
	scAfter, err := dev.Inspect(h, "scroller")
	if err != nil {
		t.Fatalf("Inspect(scroller) failed: %v", err)
	}
	if scAfter.Scroll.Offset.X != scBefore.Scroll.Offset.X {
		t.Fatalf("focusing visible pin-left changed scroll X from %v to %v", scBefore.Scroll.Offset.X, scAfter.Scroll.Offset.X)
	}
	assertProjectedBoundsMatch("focus-pin-left-stable")

	// 4. Transition to unstuck (wide 1100px viewport): both pinned zones sit at natural layout positions.
	h.Resize(1100, 120, 1)
	infosWide := assertProjectedBoundsMatch("unstuck-1100")
	if infosWide["pin-left"].Bounds.X != 0 || infosWide["pin-right"].Bounds.X != 920 {
		t.Fatalf("unstuck wide bounds: left=%+v right=%+v", infosWide["pin-left"].Bounds, infosWide["pin-right"].Bounds)
	}

	// 5. Transition back to stuck (400px viewport, offset=200).
	h.Resize(400, 120, 1)
	h.Scroll(200, 30, 200, 0)
	infosStuck := assertProjectedBoundsMatch("restuck-400")
	if infosStuck["pin-left"].Bounds.X != 0 || infosStuck["pin-right"].Bounds.X != 320 {
		t.Fatalf("restuck bounds: left=%+v right=%+v", infosStuck["pin-left"].Bounds, infosStuck["pin-right"].Bounds)
	}

	// 6. Transition to degenerated (200px < 80+80+80=240): row scrolls normally yet SemNode & AXNode stay exact.
	h.Resize(200, 120, 1)
	h.Scroll(100, 30, -50, 0)
	infosDeg := assertProjectedBoundsMatch("degenerated-200")
	if infosDeg["pin-left"].Bounds.X != -150 || infosDeg["pin-left-inner"].Bounds.X != -138 {
		t.Fatalf("degenerated left bounds = %+v / %+v", infosDeg["pin-left"].Bounds, infosDeg["pin-left-inner"].Bounds)
	}
	if infosDeg["pin-right"].Bounds.X != 770 || infosDeg["pin-right-inner"].Bounds.X != 782 {
		t.Fatalf("degenerated right bounds = %+v / %+v", infosDeg["pin-right"].Bounds, infosDeg["pin-right-inner"].Bounds)
	}
}
