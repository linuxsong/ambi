package widgets_test

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func hoverNode(t *testing.T, h *dev.Headless, id string) {
	t.Helper()
	info, err := dev.Inspect(h, id)
	if err != nil {
		t.Fatalf("Inspect(%s): %v", id, err)
	}
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerMove,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Position:  info.Bounds.Center(),
	})
	h.Frame()
}

func moveAway(h *dev.Headless, pt core.Point) {
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerMove,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Position:  pt,
	})
	h.Frame()
}

func TestTooltipHoverDelayShortcutAndNonFocusSteal(t *testing.T) {
	t.Parallel()

	clicks := 0
	btnRef := core.NewRef()
	tipRef := core.NewRef()
	gk := core.NewGlobalKey()
	customStrings := widgets.NewStrings(widgets.Strings{
		TooltipShortcut: func(label, shortcut string) string {
			return label + " [" + shortcut + "]"
		},
	})
	useCustom := core.NewState(false)
	disabled := core.NewState(false)
	showChild := core.NewState(true)

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			var set widgets.StringSet
			if useCustom.Get(cx) {
				set = customStrings
			}
			var target core.Element
			if showChild.Get(cx) {
				btn := widgets.Button("Save").ID("save-btn").Ref(btnRef).OnClick(func(*core.Cx) {
					clicks++
				}).Element()
				target = widgets.Tooltip("Save file", btn).
					Shortcut("Cmd+S").
					Placement(core.OverlayBelow).
					Gap(8).
					Disabled(disabled.Get(cx)).
					ID("save-tip").
					ScopeID("tips").
					Key("tk").
					GlobalKey(gk).
					Ref(tipRef).
					Private().
					Paint(core.PaintBindings{}).
					Style(core.NewStyle().PaddingX(10).Build()).
					Element()
			}
			return widgets.WithStrings(set, core.Div(target).Style(
				core.NewStyle().Column().Width(320).Height(220).Padding(20).Build(),
			))
		}),
		dev.WithSize(320, 220),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	// Wrapper must never insert a focusable ancestor ahead of child.
	order := h.FocusOrder()
	if len(order) != 1 || order[0] != btnRef.NodeID() {
		t.Fatalf("FocusOrder = %v, want [%d]", order, btnRef.NodeID())
	}

	// Hover enters child -> hidden before default 600ms delay, visible after.
	hoverNode(t, h, "save-btn")
	if _, ok := h.SemanticTree().Find("tips/save-tip"); ok {
		t.Fatal("tooltip must not appear before delay elapses")
	}
	h.Advance(599 * time.Millisecond)
	h.Settle()
	if _, ok := h.SemanticTree().Find("tips/save-tip"); ok {
		t.Fatal("tooltip must remain hidden at 599ms")
	}
	h.Advance(1 * time.Millisecond)
	h.Settle()

	sem, ok := h.SemanticTree().Find("tips/save-tip")
	if !ok {
		t.Fatal("tooltip must appear once 600ms delay elapses")
	}
	if sem.Role() != core.RoleTooltip {
		t.Fatalf("tooltip role = %q, want %q", sem.Role(), core.RoleTooltip)
	}
	if sem.Label() != "Save file (Cmd+S)" {
		t.Fatalf("tooltip label = %q, want %q", sem.Label(), "Save file (Cmd+S)")
	}
	if !sem.Private() {
		t.Fatal("tooltip Private() must propagate to bubble node")
	}
	if !tipRef.NodeID().Valid() {
		t.Fatal("tooltip Ref must bind to bubble node while open")
	}
	if sem.HasAction("focus") {
		t.Fatal("pass-through tooltip must not expose focus action")
	}

	// Verify placement below child with 8px gap.
	btnInfo, err := dev.Inspect(h, "save-btn")
	if err != nil {
		t.Fatalf("Inspect(save-btn): %v", err)
	}
	tipInfo, err := dev.InspectPath(h, "tips/save-tip")
	if err != nil {
		t.Fatalf("InspectPath(tips/save-tip): %v", err)
	}
	if tipInfo.Bounds.Y != btnInfo.Bounds.Y+btnInfo.Bounds.Height+8 {
		t.Fatalf("tooltip Y = %v, want %v (below + gap 8)", tipInfo.Bounds.Y, btnInfo.Bounds.Y+btnInfo.Bounds.Height+8)
	}

	// Custom StringSet formatter updates TooltipShortcut output.
	useCustom.Set(true)
	h.Frame()
	if customSem, ok := h.SemanticTree().Find("tips/save-tip"); !ok || customSem.Label() != "Save file [Cmd+S]" {
		t.Fatalf("custom tooltip label = %q (ok=%v), want %q", customSem.Label(), ok, "Save file [Cmd+S]")
	}

	// Verify empty TooltipShortcut formatter return falls back to default formatting.
	emptyFmt := widgets.NewStrings(widgets.Strings{
		TooltipShortcut: func(string, string) string { return "" },
	})
	hFallback := dev.NewHeadless(
		widgets.WithStrings(emptyFmt, widgets.Tooltip("Open", core.Text("O").ID("o-btn")).
			Shortcut("Cmd+O").Delay(0).ID("o-tip").Element()),
		dev.WithSize(160, 100),
		dev.WithManualClock(),
	)
	defer hFallback.Close()
	hoverNode(t, hFallback, "o-btn")
	if fs, ok := hFallback.SemanticTree().Find("o-tip"); !ok || fs.Label() != "Open (Cmd+O)" {
		t.Fatalf("empty formatter fallback = %q (ok=%v), want %q", fs.Label(), ok, "Open (Cmd+O)")
	}

	// PointerDown dismisses tooltip without swallowing child click.
	if err := h.Click("save-btn"); err != nil {
		t.Fatalf("Click(save-btn): %v", err)
	}
	if clicks != 1 {
		t.Fatalf("child button clicks = %d, want 1", clicks)
	}
	if _, ok := h.SemanticTree().Find("tips/save-tip"); ok {
		t.Fatal("tooltip must dismiss on PointerDown")
	}

	// Disabling tooltip while timer is pending cancels open cleanly.
	hoverNode(t, h, "save-btn")
	disabled.Set(true)
	h.Frame()
	h.Advance(1 * time.Second)
	h.Settle()
	if _, ok := h.SemanticTree().Find("tips/save-tip"); ok {
		t.Fatal("disabled tooltip must not open after timer elapses")
	}

	// Re-enable, leave before delay elapses -> must not open.
	disabled.Set(false)
	h.Frame()
	hoverNode(t, h, "save-btn")
	moveAway(h, core.Point{X: 300, Y: 200})
	h.Advance(1 * time.Second)
	h.Settle()
	if _, ok := h.SemanticTree().Find("tips/save-tip"); ok {
		t.Fatal("tooltip must cancel when pointer leaves before delay")
	}

	// Unmounting while timer is pending must not panic or retain leaked errors.
	hoverNode(t, h, "save-btn")
	showChild.Set(false)
	h.Frame()
	h.Advance(2 * time.Second)
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}

func TestTooltipImmediateDelayBoundariesAndNilSafety(t *testing.T) {
	t.Parallel()

	// Nil receiver chain safety and empty child handling.
	var nilTip *widgets.TooltipElement
	if nilTip.Shortcut("x").Placement(core.OverlayAbove).Gap(4).Delay(time.Second).
		Disabled(false).Style().Paint(core.PaintBindings{}).Ref(nil).Private().
		ID("x").ScopeID("s").Key("k").GlobalKey(core.GlobalKey{}).Element() != nil {
		t.Fatal("nil TooltipElement chain must return nil")
	}
	orphan := widgets.Tooltip("orphan", nil).Element()
	if orphan == nil {
		t.Fatal("Tooltip(text, nil).Element() returned nil, want empty SingleSlot sentinel")
	}
	if _, ok := core.SingleSlot(orphan); ok {
		t.Fatal("core.SingleSlot(Tooltip(text, nil).Element()) must report ok=false")
	}
	ho := dev.NewHeadless(orphan, dev.WithSize(100, 60), dev.WithVerifyIncremental(true))
	defer ho.Close()
	if len(ho.Errors()) != 0 {
		t.Fatalf("orphan Tooltip errors = %v", ho.Errors())
	}
	if len(ho.FocusOrder()) != 0 {
		t.Fatalf("orphan Tooltip must render empty element, got focus order %v", ho.FocusOrder())
	}
	st := ho.SemanticTree()
	if st == nil {
		t.Fatal("orphan Tooltip SemanticTree must be non-nil")
	}
	count := 0
	for range st.Root().Children() {
		count++
	}
	if count != 0 {
		t.Fatalf("orphan Tooltip must mount 0 semantic children, got %d", count)
	}

	// Column stretch must not trigger hover in empty trailing space;
	// touch / pressed-button PointerEnter must not open tooltip;
	// open tooltip closes when clicking a child that consumes PointerDown.
	consumed := 0
	consumer := core.Div(core.Text("Eat")).ID("eat-btn").
		Style(core.NewStyle().Width(50).Height(24).Build()).
		OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
			if ev.Phase == core.PointerDown {
				consumed++
				return true
			}
			return false
		})
	hGuard := dev.NewHeadless(
		core.Div(
			widgets.Tooltip("Compact", consumer).Delay(0).ID("eat-tip").Element(),
		).Style(core.NewStyle().Column().AlignItems(core.Stretch).Width(320).Height(160).Build()),
		dev.WithSize(320, 160),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer hGuard.Close()

	// Hover far to the right inside the 320px Column must NOT trigger tooltip.
	moveAway(hGuard, core.Point{X: 280, Y: 12})
	if _, ok := hGuard.SemanticTree().Find("eat-tip"); ok {
		t.Fatal("tooltip must not trigger in stretched trailing empty space of Column")
	}

	eatInfo, err := dev.Inspect(hGuard, "eat-btn")
	if err != nil {
		t.Fatalf("Inspect(eat-btn): %v", err)
	}
	// Touch PointerEnter must not open tooltip.
	hGuard.SendPointer(core.PointerEvent{
		Phase: core.PointerMove, Type: core.PointerTouch, PointerID: 2,
		Position: eatInfo.Bounds.Center(),
	})
	hGuard.Frame()
	if _, ok := hGuard.SemanticTree().Find("eat-tip"); ok {
		t.Fatal("touch pointer hover must not open tooltip")
	}
	// Mouse PointerEnter while a mouse button is held (drag into target) must not open tooltip.
	hGuard.SendPointer(core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
		Position: core.Point{X: 280, Y: 120},
	})
	hGuard.SendPointer(core.PointerEvent{
		Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Buttons: core.PointerButtonsPrimary, Position: eatInfo.Bounds.Center(),
	})
	hGuard.Frame()
	if _, ok := hGuard.SemanticTree().Find("eat-tip"); ok {
		t.Fatal("pressed-button mouse hover must not open tooltip")
	}
	hGuard.SendPointer(core.PointerEvent{
		Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Button:   core.PointerButtonPrimary,
		Position: eatInfo.Bounds.Center(),
	})
	hGuard.Frame()
	// Move out, then normal mouse enter opens tooltip; clicking consuming child dismisses it.
	moveAway(hGuard, core.Point{X: 280, Y: 120})
	hGuard.SendPointer(core.PointerEvent{
		Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Position: eatInfo.Bounds.Center(),
	})
	hGuard.Frame()
	if _, ok := hGuard.SemanticTree().Find("eat-tip"); !ok {
		t.Fatal("normal mouse hover must open tooltip")
	}
	hGuard.ClickAt(eatInfo.Bounds.Center())
	hGuard.Settle()
	if consumed != 1 {
		t.Fatalf("expected child to consume PointerDown once, got %d", consumed)
	}
	if _, ok := hGuard.SemanticTree().Find("eat-tip"); ok {
		t.Fatal("open tooltip must close even when child consumes PointerDown")
	}
	if err := hGuard.VerifyIncremental(); err != nil {
		t.Fatalf("hGuard VerifyIncremental: %v", err)
	}

	h := dev.NewHeadless(
		core.Div(
			widgets.Tooltip("Instant", core.Text("Hover").ID("txt-target")).
				Delay(-10*time.Millisecond).
				Gap(float32(math.NaN())).
				Placement(core.OverlayPlacement(99)).
				ID("instant-tip").
				Element(),
			widgets.Tooltip("", core.Text("Empty").ID("empty-target")).
				Delay(0).
				ID("empty-tip").
				Element(),
			widgets.Tooltip("NegativeGap", core.Text("Neg").ID("neg-target")).
				Delay(50*time.Millisecond).
				Gap(-5).
				ID("neg-tip").
				Element(),
		).Style(core.NewStyle().Column().Gap(40).Padding(40).Width(300).Height(260).Build()),
		dev.WithSize(300, 260),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	// Explicit Delay <= 0 opens immediately without waiting for timer advance.
	hoverNode(t, h, "txt-target")
	if sem, ok := h.SemanticTree().Find("instant-tip"); !ok || sem.Label() != "Instant" {
		t.Fatalf("instant tooltip sem = ok=%v label=%q, want Instant", ok, sem.Label())
	}

	// Empty text + empty shortcut never opens a tooltip.
	hoverNode(t, h, "empty-target")
	h.Advance(time.Second)
	h.Settle()
	if _, ok := h.SemanticTree().Find("empty-tip"); ok {
		t.Fatal("empty tooltip must not open")
	}

	// Custom positive delay with clamped negative gap opens cleanly.
	hoverNode(t, h, "neg-target")
	if _, ok := h.SemanticTree().Find("neg-tip"); ok {
		t.Fatal("neg-tip must wait for 50ms delay")
	}
	h.Advance(50 * time.Millisecond)
	h.Settle()
	negInfo, err := dev.Inspect(h, "neg-target")
	if err != nil {
		t.Fatalf("Inspect(neg-target): %v", err)
	}
	tipInfo, err := dev.Inspect(h, "neg-tip")
	if err != nil {
		t.Fatalf("Inspect(neg-tip): %v", err)
	}
	// Placement defaults to Above; negative gap clamped to 0.
	if tipInfo.Bounds.Y+tipInfo.Bounds.Height != negInfo.Bounds.Y {
		t.Fatalf("neg-tip bottom=%v, want target top=%v (gap 0)", tipInfo.Bounds.Y+tipInfo.Bounds.Height, negInfo.Bounds.Y)
	}

	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}
