package widgets_test

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestPopoverTriggerDismissFocusRestoreAndPlacement(t *testing.T) {
	t.Parallel()

	open := core.NewState(false)
	triggerRef := core.NewRef()
	popRef := core.NewRef()
	gk := core.NewGlobalKey()
	dismissCount := 0
	placedCount := 0
	var lastPlaced core.PlacedOverlay
	placement := core.NewState(core.OverlayBelow)
	matchWidth := core.NewState(false)
	dir := core.NewState(core.LayoutDirectionLeftToRight)

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			btn := widgets.Button("Options").ID("pop-trigger").Ref(triggerRef).
				Style(core.NewStyle().Width(140).Build()).
				OnClick(func(*core.Cx) { open.Set(!open.Peek()) }).Element()
			pop := widgets.Popover().
				Open(open.Get(cx)).
				ID("pop-card").
				ScopeID("pops").
				Key("pk").
				GlobalKey(gk).
				Ref(popRef).
				Private().
				Label("Filter options").
				Description("Narrow visible rows").
				Trigger(triggerRef).
				Placement(placement.Get(cx)).
				Gap(6).
				MatchWidth(matchWidth.Get(cx)).
				FocusOnOpen(true).
				RestoreFocus(true).
				DismissOnOutsideClick(true).
				ConsumeOutsideClick(false).
				DismissOnEscape(true).
				DismissOnHidden(false).
				OnPlaced(func(_ *core.Cx, po core.PlacedOverlay) {
					placedCount++
					lastPlaced = po
				}).
				OnDismiss(func(*core.Cx) {
					dismissCount++
					open.Set(false)
				}).
				Content(widgets.Button("Apply").ID("pop-apply").Element()).
				Paint(core.PaintBindings{}).
				Style(core.NewStyle().Padding(10).Build()).
				Element()
			return core.Div(btn, pop).Style(
				core.NewStyle().Column().Width(360).Height(260).Padding(40).LayoutDirection(dir.Get(cx)).Build(),
			)
		}),
		dev.WithSize(360, 260),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	// Closed initially.
	if _, ok := h.SemanticTree().Find("pops/pop-card"); ok {
		t.Fatal("popover must not mount when Open(false)")
	}

	// Open via trigger click -> focus moves into popover (pop-apply), OnPlaced fires.
	if err := h.Click("pop-trigger"); err != nil {
		t.Fatalf("Click(pop-trigger): %v", err)
	}
	h.Settle()

	sem, ok := h.SemanticTree().Find("pops/pop-card")
	if !ok {
		t.Fatal("popover must mount when Open(true)")
	}
	if sem.Role() != core.RoleDialog || sem.Modal() {
		t.Fatalf("popover role=%q modal=%v, want non-modal RoleDialog", sem.Role(), sem.Modal())
	}
	if sem.Label() != "Filter options" || sem.Description() != "Narrow visible rows" || !sem.Private() {
		t.Fatalf("popover semantics mismatch: label=%q desc=%q private=%v", sem.Label(), sem.Description(), sem.Private())
	}
	if !popRef.NodeID().Valid() {
		t.Fatal("popRef must bind to popover card node")
	}
	if placedCount == 0 {
		t.Fatal("OnPlaced callback must fire when popover opens")
	}
	applyInfo, err := dev.InspectPath(h, "pops/pop-apply")
	if err != nil {
		t.Fatalf("InspectPath(pops/pop-apply): %v", err)
	}
	if h.FocusedNode() != applyInfo.NodeID {
		t.Fatalf("FocusOnOpen focused %d, want pop-apply %d", h.FocusedNode(), applyInfo.NodeID)
	}

	// Below placement uses Gap(6).
	trigInfo, err := dev.Inspect(h, "pop-trigger")
	if err != nil {
		t.Fatalf("Inspect(pop-trigger): %v", err)
	}
	if lastPlaced.PanelRect.Y != trigInfo.Bounds.Y+trigInfo.Bounds.Height+6 {
		t.Fatalf("below PanelRect.Y = %v, want %v", lastPlaced.PanelRect.Y, trigInfo.Bounds.Y+trigInfo.Bounds.Height+6)
	}

	// MatchWidth(true) enforces panel width >= trigger width; MatchWidth(false) restores natural width.
	naturalWidth := lastPlaced.PanelRect.Width
	if naturalWidth >= trigInfo.Bounds.Width {
		t.Fatalf("expected natural panel width %v < trigger width %v for MatchWidth regression", naturalWidth, trigInfo.Bounds.Width)
	}
	matchWidth.Set(true)
	h.Settle()
	if lastPlaced.PanelRect.Width < trigInfo.Bounds.Width {
		t.Fatalf("MatchWidth(true) panel width %v < trigger width %v", lastPlaced.PanelRect.Width, trigInfo.Bounds.Width)
	}
	matchWidth.Set(false)
	h.Settle()
	if lastPlaced.PanelRect.Width != naturalWidth {
		t.Fatalf("MatchWidth(false) panel width %v != natural width %v", lastPlaced.PanelRect.Width, naturalWidth)
	}

	// Beside places at exact Gap(6) on the trailing side in LTR and mirrors cleanly in RTL.
	placement.Set(core.OverlayBeside)
	h.Settle()
	ltrRect := lastPlaced.PanelRect
	wantLTRX := trigInfo.Bounds.X + trigInfo.Bounds.Width + 6
	if ltrRect.X != wantLTRX {
		t.Fatalf("Beside LTR PanelRect.X = %v, want %v (trig right + gap 6)", ltrRect.X, wantLTRX)
	}
	dir.Set(core.LayoutDirectionRightToLeft)
	h.Settle()
	rtlTrigInfo, err := dev.Inspect(h, "pop-trigger")
	if err != nil {
		t.Fatalf("Inspect(pop-trigger RTL): %v", err)
	}
	rtlRect := lastPlaced.PanelRect
	wantRTLRight := rtlTrigInfo.Bounds.X - 6
	if rtlRect.X+rtlRect.Width != wantRTLRight {
		t.Fatalf("Beside RTL PanelRect right = %v, want %v (trig left - gap 6)", rtlRect.X+rtlRect.Width, wantRTLRight)
	}

	// Escape dismisses and restores focus to trigger.
	h.Press(core.KeyEscape)
	h.Settle()
	if dismissCount != 1 || open.Peek() {
		t.Fatalf("Escape dismiss mismatch: count=%d open=%v", dismissCount, open.Peek())
	}
	if h.FocusedNode() != triggerRef.NodeID() {
		t.Fatalf("RestoreFocus after Escape = %d, want trigger %d", h.FocusedNode(), triggerRef.NodeID())
	}

	// Re-open, click outside -> dismisses.
	open.Set(true)
	h.Settle()
	h.ClickAt(core.Point{X: 350, Y: 250})
	h.Settle()
	if dismissCount != 2 || open.Peek() {
		t.Fatalf("outside click dismiss mismatch: count=%d open=%v", dismissCount, open.Peek())
	}

	// Re-open, click trigger -> dismisses without immediately re-opening.
	open.Set(true)
	h.Settle()
	if err := h.Click("pop-trigger"); err != nil {
		t.Fatalf("Click(pop-trigger) while open: %v", err)
	}
	h.Settle()
	if dismissCount != 3 || open.Peek() {
		t.Fatalf("trigger click must dismiss without re-open: count=%d open=%v", dismissCount, open.Peek())
	}

	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}

func TestPopoverPositionAnchorRectConvenienceAndNilSafety(t *testing.T) {
	t.Parallel()

	var nilPop *widgets.PopoverElement
	if nilPop.Open(true).Content(nil).Label("a").Description("b").Trigger(nil).
		AnchorRef(nil).AnchorNode(0).AnchorRect(core.Rect{}).Position(core.Point{}).
		Placement(core.OverlayBelow).Below().Above().Beside().Gap(4).MatchWidth(true).
		DismissOnOutsideClick(true).ConsumeOutsideClick(false).DismissOnEscape(true).
		DismissOnHidden(false).DismissOnDisabled(false).FocusOnOpen(false).RestoreFocus(false).
		OnDismiss(nil).OnPlaced(nil).Style().Paint(core.PaintBindings{}).
		Ref(nil).Private().ID("p").ScopeID("s").Key("k").GlobalKey(core.GlobalKey{}).Element() != nil {
		t.Fatal("nil PopoverElement chain must return nil")
	}

	h := dev.NewHeadless(
		core.Div(
			// 1. Position(pt) without explicit Gap defaults to gap=0 -> exact (120, 80).
			widgets.Popover().
				ID("pos-pop").
				Position(core.Point{X: 120, Y: 80}).
				Placement(core.OverlayPlacement(99)).
				Element(),
			// 2. Position(pt) with explicit Gap(8) offsets Y by 8 -> (120, 88).
			widgets.Popover().
				ID("pos-gap-pop").
				Position(core.Point{X: 120, Y: 80}).
				Gap(8).
				Element(),
			// 3. Explicit Gap(NaN) normalizes to 0 -> (120, 80).
			widgets.Popover().
				ID("pos-nan-pop").
				Position(core.Point{X: 120, Y: 80}).
				Gap(float32(math.NaN())).
				Element(),
			widgets.Popover().
				ID("rect-pop").
				AnchorRect(core.Rect{X: 20, Y: 180, Width: 60, Height: 20}).
				Above().
				Gap(-4).
				Label("Rect anchored").
				Content(core.Text("Hi")).
				Element(),
		).Style(core.NewStyle().Width(320).Height(240).Build()),
		dev.WithSize(320, 240),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	posInfo, err := dev.Inspect(h, "pos-pop")
	if err != nil {
		t.Fatalf("Inspect(pos-pop): %v", err)
	}
	if posInfo.Bounds.X != 120 || posInfo.Bounds.Y != 80 {
		t.Fatalf("pos-pop (no explicit Gap) bounds = %+v, want (120,80)", posInfo.Bounds)
	}
	posGapInfo, err := dev.Inspect(h, "pos-gap-pop")
	if err != nil {
		t.Fatalf("Inspect(pos-gap-pop): %v", err)
	}
	if posGapInfo.Bounds.X != 120 || posGapInfo.Bounds.Y != 88 {
		t.Fatalf("pos-gap-pop (Gap(8)) bounds = %+v, want (120,88)", posGapInfo.Bounds)
	}
	posNaNInfo, err := dev.Inspect(h, "pos-nan-pop")
	if err != nil {
		t.Fatalf("Inspect(pos-nan-pop): %v", err)
	}
	if posNaNInfo.Bounds.X != 120 || posNaNInfo.Bounds.Y != 80 {
		t.Fatalf("pos-nan-pop (Gap(NaN)) bounds = %+v, want (120,80)", posNaNInfo.Bounds)
	}
	rectInfo, err := dev.Inspect(h, "rect-pop")
	if err != nil {
		t.Fatalf("Inspect(rect-pop): %v", err)
	}
	if rectInfo.Bounds.Y+rectInfo.Bounds.Height != 180 {
		t.Fatalf("rect-pop bottom = %v, want 180 (above anchor rect, gap 0)", rectInfo.Bounds.Y+rectInfo.Bounds.Height)
	}

	// Verify explicit AnchorRef and AnchorNode anchor selection paths.
	anchorRef := core.NewRef()
	anchorID := core.NewState(core.NodeID(0))
	hRef := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			target := core.Div().ID("ext-anchor").Ref(anchorRef).
				Style(core.NewStyle().Width(80).Height(24).Build())
			return core.Div(
				target,
				widgets.Popover().ID("ref-pop").AnchorRef(anchorRef).Gap(4).Content(core.Text("R")).Element(),
				widgets.Popover().ID("node-pop").AnchorNode(anchorID.Get(cx)).Gap(8).Content(core.Text("N")).Element(),
			).Style(core.NewStyle().Width(240).Height(180).Padding(16).Build())
		}),
		dev.WithSize(240, 180),
		dev.WithVerifyIncremental(true),
	)
	defer hRef.Close()
	anchorID.Set(anchorRef.NodeID())
	hRef.Settle()

	extInfo, err := dev.Inspect(hRef, "ext-anchor")
	if err != nil {
		t.Fatalf("Inspect(ext-anchor): %v", err)
	}
	rpInfo, err := dev.Inspect(hRef, "ref-pop")
	if err != nil {
		t.Fatalf("Inspect(ref-pop): %v", err)
	}
	if rpInfo.Bounds.Y != extInfo.Bounds.Y+extInfo.Bounds.Height+4 {
		t.Fatalf("ref-pop Y = %v, want %v", rpInfo.Bounds.Y, extInfo.Bounds.Y+extInfo.Bounds.Height+4)
	}
	npInfo, err := dev.Inspect(hRef, "node-pop")
	if err != nil {
		t.Fatalf("Inspect(node-pop): %v", err)
	}
	if npInfo.Bounds.Y != extInfo.Bounds.Y+extInfo.Bounds.Height+8 {
		t.Fatalf("node-pop Y = %v, want %v", npInfo.Bounds.Y, extInfo.Bounds.Y+extInfo.Bounds.Height+8)
	}
	if err := hRef.VerifyIncremental(); err != nil {
		t.Fatalf("hRef VerifyIncremental: %v", err)
	}

	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}

func TestPopoverLastAnchorWinsSanitizationAndNilOnDismissClamp(t *testing.T) {
	t.Parallel()

	anchorRef := core.NewRef()
	h := dev.NewHeadless(
		core.Div(
			core.Div().ID("win-anchor").Ref(anchorRef).
				Style(core.NewStyle().Width(90).Height(28).Build()),
			// Last anchor setter wins: Position then AnchorRef places below anchorRef.
			widgets.Popover().
				ID("last-wins-pop").
				Position(core.Point{X: 220, Y: 180}).
				AnchorRef(anchorRef).
				Gap(5).
				Content(core.Text("Anchored")).
				Element(),
			// NaN / +Inf / negative dimensions are sanitized instead of rejecting the overlay.
			widgets.Popover().
				ID("sanitized-rect-pop").
				AnchorRect(core.Rect{
					X:      float32(math.NaN()),
					Y:      float32(math.Inf(1)),
					Width:  -20,
					Height: float32(math.Inf(-1)),
				}).
				Content(core.Text("Safe")).
				Element(),
			widgets.Popover().
				ID("sanitized-pos-pop").
				Position(core.Point{
					X: float32(math.Inf(1)),
					Y: float32(math.NaN()),
				}).
				Content(core.Text("Pos")).
				Element(),
			// OnDismiss(nil) with dismiss/consume/hidden flags clamps cleanly without core rejection.
			widgets.Popover().
				ID("clamped-dismiss-pop").
				Position(core.Point{X: 80, Y: 120}).
				OnDismiss(nil).
				DismissOnOutsideClick(true).
				ConsumeOutsideClick(true).
				DismissOnEscape(true).
				DismissOnHidden(true).
				DismissOnDisabled(true).
				Content(core.Text("Persistent")).
				Element(),
		).Style(core.NewStyle().Width(320).Height(240).Padding(12).Build()),
		dev.WithSize(320, 240),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	anchorInfo, err := dev.Inspect(h, "win-anchor")
	if err != nil {
		t.Fatalf("Inspect(win-anchor): %v", err)
	}
	popInfo, err := dev.Inspect(h, "last-wins-pop")
	if err != nil {
		t.Fatalf("Inspect(last-wins-pop): %v", err)
	}
	if popInfo.Bounds.X != anchorInfo.Bounds.X {
		t.Fatalf("Position->AnchorRef X = %v, want %v", popInfo.Bounds.X, anchorInfo.Bounds.X)
	}
	if popInfo.Bounds.Y != anchorInfo.Bounds.Y+anchorInfo.Bounds.Height+5 {
		t.Fatalf("Position->AnchorRef Y = %v, want %v", popInfo.Bounds.Y, anchorInfo.Bounds.Y+anchorInfo.Bounds.Height+5)
	}
	for _, id := range []string{"sanitized-rect-pop", "sanitized-pos-pop", "clamped-dismiss-pop"} {
		if _, err := dev.Inspect(h, id); err != nil {
			t.Fatalf("expected %s to mount cleanly, got error: %v", id, err)
		}
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}
