package core

import (
	"errors"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestPointAndPointerValueTypes(t *testing.T) {
	t.Parallel()

	p := Point{X: 3, Y: -4}
	q := Point{X: 5, Y: 7}
	if got := p.Add(q); got != (Point{X: 8, Y: 3}) {
		t.Fatalf("Add = %+v, want {8 3}", got)
	}
	if got := q.Sub(p); got != (Point{X: 2, Y: 11}) {
		t.Fatalf("Sub = %+v, want {2 11}", got)
	}
	if got := p.Scale(2.5); got != (Point{X: 7.5, Y: -10}) {
		t.Fatalf("Scale = %+v, want {7.5 -10}", got)
	}

	if !ModifierNone.Contains(ModifierNone) {
		t.Fatal("ModifierNone.Contains(ModifierNone) must be true")
	}
	combo := ModifierShift | ModifierCommand
	if !combo.Contains(ModifierNone) || !combo.Contains(ModifierShift) || !combo.Contains(combo) {
		t.Fatalf("combo.Contains unexpected false for %#x", combo)
	}
	if combo.Contains(ModifierShift | ModifierAlt) {
		t.Fatalf("combo must not contain ModifierShift|ModifierAlt")
	}
	if !combo.Shift() || combo.Control() || combo.Alt() || !combo.Command() {
		t.Fatalf("combo accessors mismatch: shift=%v ctrl=%v alt=%v cmd=%v",
			combo.Shift(), combo.Control(), combo.Alt(), combo.Command())
	}
	all := ModifierShift | ModifierControl | ModifierAlt | ModifierCommand
	if !all.Shift() || !all.Control() || !all.Alt() || !all.Command() {
		t.Fatal("all modifiers must report true on all accessors")
	}

	btnCases := []struct {
		btn  PointerButton
		want PointerButtons
		ok   bool
	}{
		{PointerButtonNone, PointerButtonsNone, false},
		{PointerButtonPrimary, PointerButtonsPrimary, true},
		{PointerButtonSecondary, PointerButtonsSecondary, true},
		{PointerButtonMiddle, PointerButtonsMiddle, true},
		{PointerButtonBack, PointerButtonsBack, true},
		{PointerButtonForward, PointerButtonsForward, true},
		{PointerButton(99), PointerButtonsNone, false},
	}
	for _, tc := range btnCases {
		got, ok := tc.btn.Mask()
		if got != tc.want || ok != tc.ok {
			t.Fatalf("PointerButton(%d).Mask() = (%#x, %v), want (%#x, %v)", tc.btn, got, ok, tc.want, tc.ok)
		}
		allButtons := PointerButtonsPrimary | PointerButtonsSecondary | PointerButtonsMiddle | PointerButtonsBack | PointerButtonsForward
		if allButtons.Has(tc.btn) != tc.ok {
			t.Fatalf("allButtons.Has(%d) = %v, want %v", tc.btn, allButtons.Has(tc.btn), tc.ok)
		}
		if tc.ok && !tc.want.Has(tc.btn) {
			t.Fatalf("mask(%#x).Has(%d) must be true", tc.want, tc.btn)
		}
		if tc.ok && PointerButtonsNone.Has(tc.btn) {
			t.Fatalf("PointerButtonsNone.Has(%d) must be false", tc.btn)
		}
	}
}

func TestDivInteractNilReceiversAndCleanup(t *testing.T) {
	t.Parallel()

	var nilDiv *DivElement
	if nilDiv.Disabled(true) != nil ||
		nilDiv.OnClick(func(*Cx) {}) != nil ||
		nilDiv.OnDoubleClick(func(*Cx) {}) != nil ||
		nilDiv.OnPointer(func(*Cx, PointerEvent) bool { return false }) != nil ||
		nilDiv.OnDrag(func(*Cx, DragEvent) {}) != nil ||
		nilDiv.OnContextMenu(func(*Cx, ContextMenuEvent) bool { return false }) != nil {
		t.Fatal("nil DivElement interaction setters must return nil")
	}

	d := Div()
	d.OnClick(nil).OnDoubleClick(nil).OnPointer(nil).OnDrag(nil).OnContextMenu(nil)
	if d.interact != nil {
		t.Fatal("setting nil callbacks on empty DivElement must keep interact nil")
	}

	d.OnClick(func(*Cx) {}).OnDoubleClick(func(*Cx) {}).
		OnPointer(func(*Cx, PointerEvent) bool { return false }).
		OnDrag(func(*Cx, DragEvent) {}).
		OnContextMenu(func(*Cx, ContextMenuEvent) bool { return false })
	if d.interact == nil || d.interact.isEmpty() {
		t.Fatal("expected populated interact payload")
	}
	d.OnClick(nil)
	if d.interact == nil || d.interact.onClick != nil || d.interact.onDoubleClick == nil {
		t.Fatal("partial nil clear must clear only onClick")
	}
	d.OnDoubleClick(nil).OnPointer(nil).OnDrag(nil).OnContextMenu(nil)
	if d.interact != nil {
		t.Fatal("clearing all five callbacks must reset DivElement.interact to nil")
	}
}

func TestTransparentInputWrappersAndReconcile(t *testing.T) {
	t.Parallel()

	var nilPtrWrap *pointerWrapperElement
	var nilCtxWrap *contextMenuWrapperElement
	if !isNilElement(nilPtrWrap) || !isNilElement(nilCtxWrap) {
		t.Fatal("typed-nil input wrappers must satisfy isNilElement")
	}
	if nilPtrWrap.wrappedChild() != nil || nilCtxWrap.wrappedChild() != nil {
		t.Fatal("typed-nil input wrappers must return nil wrappedChild")
	}

	hPtr := func(*Cx, PointerEvent) bool { return false }
	hCtx := func(*Cx, ContextMenuEvent) bool { return false }

	if got := OnPointer(hPtr, nil); got != emptySlotSingleton {
		t.Fatalf("OnPointer(h, nil) = %T, want emptySlotSingleton", got)
	}
	if got := OnPointer(hPtr, When(false, Div())); got != emptySlotSingleton {
		t.Fatalf("OnPointer(h, empty) = %T, want emptySlotSingleton", got)
	}
	if got := OnPointer(hPtr, Keyed("k", emptySlotSingleton)); got != emptySlotSingleton {
		t.Fatalf("OnPointer(h, wrapped empty) = %T, want emptySlotSingleton", got)
	}
	if got := OnContextMenu(hCtx, nil); got != emptySlotSingleton {
		t.Fatalf("OnContextMenu(h, nil) = %T, want emptySlotSingleton", got)
	}
	if got := OnContextMenu(hCtx, When(false, Div())); got != emptySlotSingleton {
		t.Fatalf("OnContextMenu(h, empty) = %T, want emptySlotSingleton", got)
	}
	if got := OnContextMenu(hCtx, Keyed("k", emptySlotSingleton)); got != emptySlotSingleton {
		t.Fatalf("OnContextMenu(h, wrapped empty) = %T, want emptySlotSingleton", got)
	}

	// Verify wrappedChild on live wrappers.
	inner := Div()
	pw := OnPointer(hPtr, inner).(transparentWrapper)
	cw := OnContextMenu(hCtx, inner).(transparentWrapper)
	if pw.wrappedChild() != inner || cw.wrappedChild() != inner {
		t.Fatal("live input wrappers must expose inner child via wrappedChild")
	}

	// nil handler must NOT unwrap Fragment/Each past single-slot validation.
	for _, tc := range []struct {
		name string
		el   Element
	}{
		{"OnPointer_nil_Fragment_root", OnPointer(nil, Fragment(Div(), Div()))},
		{"OnContextMenu_nil_Fragment_root", OnContextMenu(nil, Fragment(Div(), Div()))},
		{"OnPointer_nil_Each_child", Column(OnPointer(nil, Each([]string{"a", "b"}, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element { return Text(s) })))},
		{"OnContextMenu_nil_Fragment_child", Column(OnContextMenu(nil, Fragment(Div(), Div())))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				r := recover()
				if !errors.Is(recoveredToError(r), errMultiElementInSingleSlot) {
					t.Fatalf("recovered %v, want %v", r, errMultiElementInSingleSlot)
				}
			}()
			tree := newTreeStore(NewApp())
			tree.runRoot(tc.el, true)
		})
	}

	// Exceeding maxFlowDepth must panic with errMaxFlowDepthExceeded.
	t.Run("maxFlowDepth", func(t *testing.T) {
		t.Parallel()
		defer func() {
			r := recover()
			if !errors.Is(recoveredToError(r), errMaxFlowDepthExceeded) {
				t.Fatalf("recovered %v, want %v", r, errMaxFlowDepthExceeded)
			}
		}()
		el := Element(Div())
		for range maxFlowDepth + 2 {
			el = OnPointer(hPtr, el)
		}
		tree := newTreeStore(NewApp())
		tree.runRoot(el, true)
	})

	// Wrap Div, Text, Mount, Func, and ErrorBoundary; verify outer-to-inner chain storage,
	// full overwrite on partial/full removal, and markNodeDead clearing c.interact.
	t.Run("wrap_all_node_kinds_and_cleanup", func(t *testing.T) {
		t.Parallel()
		mode := NewState(0)
		var order []string
		mkPtr := func(tag string) PointerHandler {
			return func(*Cx, PointerEvent) bool {
				order = append(order, tag)
				return false
			}
		}
		mkCtx := func(tag string) ContextMenuHandler {
			return func(*Cx, ContextMenuEvent) bool {
				order = append(order, tag)
				return false
			}
		}
		pOuter := mkPtr("outer")
		pInner := mkPtr("inner")
		pDiv := mkPtr("div")
		cOuter := mkCtx("c-outer")
		cInner := mkCtx("c-inner")
		cDiv := mkCtx("c-div")

		root := Func(func(cx *Cx) Element {
			switch mode.Get(cx) {
			case 0:
				return Column(
					OnPointer(pOuter, OnPointer(pInner, OnContextMenu(cOuter, OnContextMenu(cInner,
						Div().OnClick(func(*Cx) {}).OnDoubleClick(func(*Cx) {}).OnPointer(pDiv).OnDrag(func(*Cx, DragEvent) {}).OnContextMenu(cDiv).ID("d"),
					)))),
					OnPointer(pOuter, Text("txt").ID("txt")),
					OnContextMenu(cOuter, Mount(func(*InitContext) *nilBodyComp { return &nilBodyComp{} })),
					OnPointer(pOuter, Func(func(*Cx) Element { return Div() })),
					OnContextMenu(cOuter, ErrorBoundary(func(*Cx) Element { return Div() }, func(error, func()) Element { return nil })),
				)
			case 1:
				// Partial withdrawal: keep only pInner on div and drop all wrapper/context callbacks.
				return Column(
					OnPointer(pInner, Div().OnClick(func(*Cx) {}).ID("d")),
					Text("txt").ID("txt"),
					Mount(func(*InitContext) *nilBodyComp { return &nilBodyComp{} }),
					Func(func(*Cx) Element { return Div() }),
					ErrorBoundary(func(*Cx) Element { return Div() }, func(error, func()) Element { return nil }),
				)
			case 2:
				// Full withdrawal: every node clears c.interact back to nil.
				return Column(
					Div().ID("d"),
					Text("txt").ID("txt"),
					Mount(func(*InitContext) *nilBodyComp { return &nilBodyComp{} }),
					Func(func(*Cx) Element { return Div() }),
					ErrorBoundary(func(*Cx) Element { return Div() }, func(error, func()) Element { return nil }),
				)
			default:
				return nil
			}
		})

		hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: root})
		defer hc.Close()
		col := hc.win.pipeline.tree.rootNode().children[0]
		if len(col.children) != 5 {
			t.Fatalf("expected 5 children, got %d", len(col.children))
		}
		divIC := col.children[0].cold.interact
		if divIC == nil || divIC.onClick == nil || divIC.onDoubleClick == nil || divIC.onPointer == nil ||
			divIC.onDrag == nil || divIC.onContextMenu == nil {
			t.Fatalf("div interact missing callbacks: %+v", divIC)
		}
		if len(divIC.wrapPointers) != 2 || len(divIC.wrapContextMenus) != 2 {
			t.Fatalf("div wrapper lens = (%d,%d), want (2,2)", len(divIC.wrapPointers), len(divIC.wrapContextMenus))
		}
		order = order[:0]
		for _, fn := range divIC.wrapPointers {
			fn(nil, PointerEvent{})
		}
		for _, fn := range divIC.wrapContextMenus {
			fn(nil, ContextMenuEvent{})
		}
		if len(order) != 4 || order[0] != "outer" || order[1] != "inner" || order[2] != "c-outer" || order[3] != "c-inner" {
			t.Fatalf("wrapper storage order = %v, want [outer inner c-outer c-inner]", order)
		}
		if col.children[1].cold.interact == nil || len(col.children[1].cold.interact.wrapPointers) != 1 ||
			col.children[2].cold.interact == nil || len(col.children[2].cold.interact.wrapContextMenus) != 1 ||
			col.children[3].cold.interact == nil || len(col.children[3].cold.interact.wrapPointers) != 1 ||
			col.children[4].cold.interact == nil || len(col.children[4].cold.interact.wrapContextMenus) != 1 {
			t.Fatal("expected wrappers to attach onto Text, Mount, Func, and ErrorBoundary nodes")
		}
		savedDiv := col.children[0]

		mode.Set(1)
		mustOracleFrame(t, hc)
		divIC = col.children[0].cold.interact
		if divIC == nil || divIC.onClick == nil || divIC.onDoubleClick != nil || divIC.onPointer != nil ||
			divIC.onDrag != nil || divIC.onContextMenu != nil || len(divIC.wrapPointers) != 1 || divIC.wrapContextMenus != nil {
			t.Fatalf("partial withdrawal left stale interact fields: %+v", divIC)
		}
		for i := 1; i < 5; i++ {
			if col.children[i].cold != nil && col.children[i].cold.interact != nil {
				t.Fatalf("child[%d] interact must be nil after wrapper removal", i)
			}
		}

		mode.Set(2)
		mustOracleFrame(t, hc)
		for i := range 5 {
			if col.children[i].cold != nil && col.children[i].cold.interact != nil {
				t.Fatalf("child[%d] interact must be nil after full callback withdrawal", i)
			}
		}

		// Restore callbacks and verify unmount clears c.interact via markNodeDead.
		mode.Set(0)
		mustOracleFrame(t, hc)
		if savedDiv.cold == nil || savedDiv.cold.interact == nil {
			t.Fatal("expected interact restored before unmount")
		}
		mode.Set(3)
		mustOracleFrame(t, hc)
		if savedDiv.cold != nil && savedDiv.cold.interact != nil {
			t.Fatal("markNodeDead must clear cold.interact on unmount")
		}
	})
}

func TestTransparentWrapperOracleWithSkippedComponent(t *testing.T) {
	t.Parallel()

	outerWrap := NewState(0)
	deepText := NewState("init")
	compBuilds := 0
	p1 := func(*Cx, PointerEvent) bool { return false }
	p2 := func(*Cx, PointerEvent) bool { return false }
	c1 := func(*Cx, ContextMenuEvent) bool { return false }

	root := Func(func(cx *Cx) Element {
		child := Mount(func(*InitContext) *oracleCompProbe {
			return &oracleCompProbe{buildFn: func(bcx *Cx) Element {
				if !IsVerifyReadOnly(bcx) {
					compBuilds++
				}
				return Text(deepText.Get(bcx)).ID("deep")
			}}
		})
		switch outerWrap.Get(cx) {
		case 1:
			return OnPointer(p1, child)
		case 2:
			return OnPointer(p1, OnPointer(p2, OnContextMenu(c1, child)))
		default:
			return child
		}
	})

	hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: root})
	defer hc.Close()
	b0 := compBuilds

	// Direction 1: mutate outer wrappers while inner Component skips Build.
	outerWrap.Set(1)
	mustOracleFrame(t, hc)
	if compBuilds != b0 {
		t.Fatalf("outer wrapper add rebuilt inner Component: %d -> %d", b0, compBuilds)
	}
	outerWrap.Set(2)
	mustOracleFrame(t, hc)
	if compBuilds != b0 {
		t.Fatalf("outer wrapper grow rebuilt inner Component: %d -> %d", b0, compBuilds)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after wrapper grow = %v", err)
	}
	outerWrap.Set(0)
	mustOracleFrame(t, hc)
	if compBuilds != b0 {
		t.Fatalf("outer wrapper remove rebuilt inner Component: %d -> %d", b0, compBuilds)
	}

	// Direction 2: keep wrappers on outer Component while only deep child state updates
	// so outer wrapped ancestor takes reconcileExistingNode and skips Phase 1.
	outerWrap.Set(2)
	mustOracleFrame(t, hc)
	b1 := compBuilds
	deepText.Set("updated")
	mustOracleFrame(t, hc)
	if compBuilds != b1+1 {
		t.Fatalf("expected inner Component rebuild once, got %d -> %d", b1, compBuilds)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after deep child update = %v", err)
	}
}

func TestDisabledMasksHoverAndActiveWithPaintBindings(t *testing.T) {
	t.Parallel()

	baseColor := RGB(0x202020)
	hoverColor := RGB(0xff0000)
	activeColor := RGB(0x00ff00)
	focusBorder := RGB(0x00aaff)

	disabled := NewState(true)
	num := NewState(1)
	opacityComp := NewComputed(func(rc ReadContext) float32 {
		if num.Get(rc)%2 == 0 {
			return 0.4
		}
		return 0.8
	})
	paintEvalCount := 0
	st := NewStyle().Width(80).Height(30).
		Background(baseColor).
		Hover(NewStyle().Background(hoverColor).Build()).
		Active(NewStyle().Background(activeColor).Build()).
		Focus(NewStyle().Border(2, focusBorder).Build()).
		Disabled(NewStyle().Radius(12).Build()).
		Build()

	root := Func(func(cx *Cx) Element {
		return Div().Style(st).Disabled(disabled.Get(cx)).Paint(PaintBindings{
			Style: func(fc FrameClock, ps *PaintStyleBuilder) {
				if !IsVerifyReadOnly(fc) {
					paintEvalCount++
				}
				ps.Opacity(opacityComp.Get(fc))
			},
		}).ID("box")
	})

	hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: root})
	defer hc.Close()
	box := hc.win.pipeline.tree.rootNode().children[0]
	box.flags |= flagHasHover | flagHasActive | flagHasFocus
	hc.win.pipeline.tree.markDirty(box, dirtyStyle|dirtySummary)
	mustOracleFrame(t, hc)

	wantBase := toSceneColor(baseColor.Resolve(hc.app.Theme()))
	wantFocus := toSceneColor(focusBorder.Resolve(hc.app.Theme()))
	wantBaseAtOpacity := wantBase
	wantBaseAtOpacity.A *= 0.8
	wantFocusAtOpacity := wantFocus
	wantFocusAtOpacity.A *= 0.8
	q := hc.win.pipeline.render.presentedScene().Quads[0]
	if box.cold.dynStyle.resolved.bg != baseColor.Resolve(hc.app.Theme()) || q.Fill != wantBaseAtOpacity {
		t.Fatalf("disabled fill = %+v (resolved=%+v), want base %+v at opacity 0.8 (hover/active must be masked)",
			q.Fill, box.cold.dynStyle.resolved.bg, wantBaseAtOpacity)
	}
	if box.cold.dynStyle.resolved.borderC != focusBorder.Resolve(hc.app.Theme()) || q.BorderColor != wantFocusAtOpacity {
		t.Fatalf("disabled focus border = %+v (resolved=%+v), want %+v at opacity 0.8 (focus must remain)",
			q.BorderColor, box.cold.dynStyle.resolved.borderC, wantFocusAtOpacity)
	}
	if q.Radii != ([4]float32{12, 12, 12, 12}) {
		t.Fatalf("disabled radii = %+v, want [12 12 12 12]", q.Radii)
	}
	if box.opacity != 0.8 {
		t.Fatalf("disabled opacity = %v, want 0.8", box.opacity)
	}
	if box.cold.dynStyle.lastStateFlags != (flagHasFocus | flagDisabled) {
		t.Fatalf("lastStateFlags = %#x, want %#x", box.cold.dynStyle.lastStateFlags, flagHasFocus|flagDisabled)
	}
	eval0 := paintEvalCount
	if eval0 != 2 {
		t.Fatalf("paintEvalCount after initial disabled+state frame = %d, want 2", eval0)
	}

	// Check-only Computed wake under disabled state must hit :393 zero-repaint short circuit
	// and skip evalNodePaintBindings entirely.
	p0, l0, r0 := hc.win.pipeline.counters.Paints, hc.win.pipeline.counters.Layouts, hc.win.pipeline.counters.Renders
	num.Set(3)
	box.flags &^= flagHasHover
	hc.win.pipeline.tree.markDirty(box, dirtyStyle)
	mustOracleFrame(t, hc)
	if paintEvalCount != eval0 {
		t.Fatalf("expected :393 short circuit to skip evalNodePaintBindings, got paintEvalCount %d -> %d", eval0, paintEvalCount)
	}
	if hc.win.pipeline.counters.Paints != p0 || hc.win.pipeline.counters.Layouts != l0 || hc.win.pipeline.counters.Renders != r0 {
		t.Fatalf("expected 0-repaint short circuit under disabled hover toggle, got Δ(R,L,P)=(%d,%d,%d)",
			hc.win.pipeline.counters.Renders-r0, hc.win.pipeline.counters.Layouts-l0, hc.win.pipeline.counters.Paints-p0)
	}

	// Re-enabling restores active state (which overrides hover), clears disabled radius, and updates lastStateFlags.
	disabled.Set(false)
	mustOracleFrame(t, hc)
	if paintEvalCount != eval0+1 {
		t.Fatalf("re-enabled paintEvalCount = %d, want %d", paintEvalCount, eval0+1)
	}
	wantActive := toSceneColor(activeColor.Resolve(hc.app.Theme()))
	wantActiveAtOpacity := wantActive
	wantActiveAtOpacity.A *= 0.8
	q = hc.win.pipeline.render.presentedScene().Quads[0]
	if box.cold.dynStyle.resolved.bg != activeColor.Resolve(hc.app.Theme()) || q.Fill != wantActiveAtOpacity {
		t.Fatalf("re-enabled fill = %+v (resolved=%+v), want active %+v at opacity 0.8",
			q.Fill, box.cold.dynStyle.resolved.bg, wantActiveAtOpacity)
	}
	if q.Radii != ([4]float32{}) {
		t.Fatalf("re-enabled radii = %+v, want zero", q.Radii)
	}
	if box.cold.dynStyle.resolved.borderC != focusBorder.Resolve(hc.app.Theme()) || q.BorderColor != wantFocusAtOpacity {
		t.Fatalf("re-enabled focus border = %+v (resolved=%+v), want %+v at opacity 0.8",
			q.BorderColor, box.cold.dynStyle.resolved.borderC, wantFocusAtOpacity)
	}
	if box.cold.dynStyle.lastStateFlags != (flagHasActive | flagHasFocus) {
		t.Fatalf("re-enabled lastStateFlags = %#x, want %#x", box.cold.dynStyle.lastStateFlags, flagHasActive|flagHasFocus)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental = %v", err)
	}
}

func TestHitTestGeometryMatrix(t *testing.T) {
	t.Parallel()

	absBox := func(id string, x, y, w, h float32, extra ...Style) *DivElement {
		b := NewStyle().Absolute().Left(x).Top(y).Width(w).Height(h)
		d := Div().Style(b.Build()).ID(id)
		if len(extra) > 0 {
			d.Style(extra...)
		}
		return d
	}

	t.Run("reverse_order_half_open_viewport_overflow_hidden_opacity_disabled", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  200,
			Height: 150,
			Scale:  1,
			Root: Div(
				absBox("back", 10, 10, 80, 80),
				absBox("front", 30, 30, 50, 50),
				absBox("hidden", 30, 30, 50, 50, NewStyle().Hidden(true).Build()),
				absBox("ghost", 100, 10, 40, 40, NewStyle().Opacity(0).Build()),
				absBox("under-dis", 100, 60, 40, 40),
				absBox("dis", 100, 60, 40, 40).Disabled(true),
				absBox("overflow-parent", 150, 10, 30, 30).Children(
					absBox("in-vp-child", 10, 0, 35, 20),  // 160..195 (inside viewport 200)
					absBox("out-vp-child", 40, 0, 40, 20), // 190..230 (crosses viewport edge 200)
				),
			).Style(NewStyle().Width(200).Height(150).Build()).ID("root"),
		})
		defer hc.Close()

		byID := func(id string) NodeID {
			t.Helper()
			nid, err := hc.win.pipeline.tree.lookupByID(id)
			if err != nil {
				t.Fatalf("lookupByID(%q): %v", id, err)
			}
			return nid
		}
		cases := []struct {
			name string
			pt   Point
			want NodeID
			ok   bool
		}{
			{"overlap_front", Point{X: 40, Y: 40}, byID("front"), true},
			{"front_right_edge_exclusive", Point{X: 80, Y: 40}, byID("back"), true},
			{"front_bottom_edge_exclusive", Point{X: 40, Y: 80}, byID("back"), true},
			{"back_left_top_inclusive", Point{X: 10, Y: 10}, byID("back"), true},
			{"opacity_zero_still_hits", Point{X: 120, Y: 30}, byID("ghost"), true},
			{"disabled_occludes_below", Point{X: 120, Y: 80}, byID("dis"), true},
			{"in_viewport_overflow_child", Point{X: 185, Y: 20}, byID("in-vp-child"), true},
			{"overflow_gap_hits_root", Point{X: 185, Y: 35}, byID("root"), true},
			{"outside_viewport_clipped", Point{X: 205, Y: 20}, 0, false},
			{"negative_outside_viewport", Point{X: -1, Y: 20}, 0, false},
			{"nan_x", Point{X: float32(math.NaN()), Y: 20}, 0, false},
			{"inf_y", Point{X: 20, Y: float32(math.Inf(1))}, 0, false},
			{"neg_inf_x", Point{X: float32(math.Inf(-1)), Y: 20}, 0, false},
		}
		for _, tc := range cases {
			got, ok := hc.win.hitTest(tc.pt)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("%s: hitTest(%+v) = (%d, %v), want (%d, %v)", tc.name, tc.pt, got, ok, tc.want, tc.ok)
			}
		}

		// Nil and closed window safety.
		if id, ok := (*Window)(nil).hitTest(Point{X: 10, Y: 10}); id != 0 || ok {
			t.Fatalf("nil Window hitTest = (%d, %v), want (0, false)", id, ok)
		}
		hc.Close()
		if id, ok := hc.HitTest(40, 40); id != 0 || ok {
			t.Fatalf("closed headless HitTest = (%d, %v), want (0, false)", id, ok)
		}
	})

	t.Run("self_radii_pill_asymmetric_and_rtl", func(t *testing.T) {
		t.Parallel()
		asymStyle := NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).
			RadiusTopLeft(80).RadiusTopRight(20).Build()
		allCorners := NewStyle().Absolute().Left(110).Top(0).Width(100).Height(100).
			RadiusTopLeft(20).RadiusTopRight(20).RadiusBottomRight(20).RadiusBottomLeft(20).Build()
		pillStyle := NewStyle().Absolute().Left(220).Top(0).Width(100).Height(40).
			Radius(999).Build()
		rtlStyle := NewStyle().Absolute().Left(0).Top(110).Width(100).Height(100).
			LayoutDirection(LayoutDirectionRightToLeft).
			RadiusTopStart(40).Build()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 240,
			Scale:  1,
			Root: Div(
				Div().Style(asymStyle).ID("asym"),
				Div().Style(allCorners).ID("four"),
				Div().Style(pillStyle).ID("pill"),
				Div().Style(rtlStyle).ID("rtl"),
			).Style(NewStyle().Width(400).Height(240).Build()).ID("root"),
		})
		defer hc.Close()

		byID := func(id string) NodeID {
			t.Helper()
			nid, err := hc.win.pipeline.tree.lookupByID(id)
			if err != nil {
				t.Fatalf("lookupByID(%q): %v", id, err)
			}
			return nid
		}
		rootID, asymID, fourID, pillID, rtlID := byID("root"), byID("asym"), byID("four"), byID("pill"), byID("rtl")

		cases := []struct {
			name string
			pt   Point
			want NodeID
		}{
			// Cross-midline asymmetric corner: 100x100 TL=80, TR=20 -> (60,2) lies inside TL arc box outside circle.
			{"asym_cross_midline_outside_TL", Point{X: 60, Y: 2}, rootID},
			{"asym_inside_TL", Point{X: 60, Y: 10}, asymID},
			{"asym_outside_TR", Point{X: 98, Y: 2}, rootID},
			{"asym_inside_TR", Point{X: 90, Y: 10}, asymID},
			{"four_outside_TL", Point{X: 111, Y: 1}, rootID},
			{"four_outside_TR", Point{X: 209, Y: 1}, rootID},
			{"four_outside_BR", Point{X: 209, Y: 99}, rootID},
			{"four_outside_BL", Point{X: 111, Y: 99}, rootID},
			{"four_inside_center", Point{X: 160, Y: 50}, fourID},
			{"pill_center_hit", Point{X: 270, Y: 20}, pillID},
			{"pill_corner_miss", Point{X: 221, Y: 1}, rootID},
			// RTL RadiusTopStart(40) resolves to top-right physical corner.
			{"rtl_top_left_square_hit", Point{X: 2, Y: 112}, rtlID},
			{"rtl_top_right_rounded_miss", Point{X: 98, Y: 112}, rootID},
		}
		for _, tc := range cases {
			got, ok := hc.win.hitTest(tc.pt)
			if !ok || got != tc.want {
				t.Fatalf("%s: hitTest(%+v) = (%d, %v), want (%d, true)", tc.name, tc.pt, got, ok, tc.want)
			}
		}
	})

	t.Run("overflow_hidden_rounded_and_inset_border_clips", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  440,
			Height: 260,
			Scale:  1,
			Root: Div(
				// Borderless rounded clip.
				Div(absBox("plain-child", 0, 0, 100, 100)).
					Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).OverflowHidden().Radius(25).Build()).
					ID("plain-clip"),
				// Inset bordered asymmetric clip: 100x100, TL=80, TR=20, border=4 -> TL inner rx=ry=76.
				Div(absBox("inset-child", -4, -4, 100, 100)).
					Style(NewStyle().Absolute().Left(110).Top(0).Width(100).Height(100).OverflowHidden().
						Border(4, RGB(0x333333)).RadiusTopLeft(80).RadiusTopRight(20).RadiusBottomRight(20).RadiusBottomLeft(20).Build()).
					ID("inset-clip"),
				// Pill with border: 100x40 Radius(999) Border(4) -> outer r=20, inner r=16.
				Div(absBox("pill-child", -4, -4, 100, 40)).
					Style(NewStyle().Absolute().Left(220).Top(0).Width(100).Height(40).OverflowHidden().
						Border(4, RGB(0x333333)).Radius(999).Build()).
					ID("pill-clip"),
				// Large border degenerating corner ellipse to square inner box (radius=10, border=12 -> er=-2).
				Div(absBox("deg-child", -12, -12, 80, 80)).
					Style(NewStyle().Absolute().Left(0).Top(120).Width(80).Height(80).OverflowHidden().
						Border(12, RGB(0x333333)).Radius(10).Build()).
					ID("deg-clip"),
				// Border consumes entire inner box (width=20, border=10 -> inner 0x0).
				Div(absBox("collapsed-child", -10, -10, 20, 20)).
					Style(NewStyle().Absolute().Left(100).Top(120).Width(20).Height(20).OverflowHidden().
						Border(10, RGB(0x333333)).Radius(4).Build()).
					ID("collapsed-clip"),
				// Rectangular clip with zero radius.
				Div(absBox("rect-child", -10, -10, 80, 80)).
					Style(NewStyle().Absolute().Left(140).Top(120).Width(60).Height(60).OverflowHidden().Build()).
					ID("rect-clip"),
				// Non-uniform border yielding true elliptical TL inner corner: rx=20, ry=36.
				Div(absBox("asym-border-child", -20, -4, 100, 100)).
					Style(NewStyle().Absolute().Left(220).Top(120).Width(100).Height(100).OverflowHidden().
						BorderTopWidth(4).BorderRightWidth(4).BorderBottomWidth(4).BorderLeftWidth(20).
						BorderColor(RGB(0x333333)).Radius(40).Build()).
					ID("asym-border-clip"),
				// RTL logical border and corner radius: Start maps to right (20), TopStart maps to TR (40).
				Div(absBox("rtl-clip-child", -4, -4, 100, 100)).
					Style(NewStyle().Absolute().Left(330).Top(0).Width(100).Height(100).OverflowHidden().
						LayoutDirection(LayoutDirectionRightToLeft).
						BorderTopWidth(4).BorderBottomWidth(4).BorderStartWidth(20).BorderEndWidth(4).
						BorderColor(RGB(0x333333)).RadiusTopStart(40).Build()).
					ID("rtl-clip"),
			).Style(NewStyle().Width(440).Height(260).Build()).ID("root"),
		})
		defer hc.Close()

		byID := func(id string) NodeID {
			t.Helper()
			nid, err := hc.win.pipeline.tree.lookupByID(id)
			if err != nil {
				t.Fatalf("lookupByID(%q): %v", id, err)
			}
			return nid
		}
		rootID := byID("root")
		plainChild := byID("plain-child")
		insetClip, insetChild := byID("inset-clip"), byID("inset-child")
		pillClip, pillChild := byID("pill-clip"), byID("pill-child")
		degClip, degChild := byID("deg-clip"), byID("deg-child")
		collapsedClip := byID("collapsed-clip")
		rectChild := byID("rect-child")
		asymBorderClip, asymBorderChild := byID("asym-border-clip"), byID("asym-border-child")
		rtlClip, rtlClipChild := byID("rtl-clip"), byID("rtl-clip-child")

		cases := []struct {
			name string
			pt   Point
			want NodeID
		}{
			{"plain_clip_corner_hits_outer_none", Point{X: 2, Y: 2}, rootID},
			{"plain_clip_inside_hits_child", Point{X: 50, Y: 50}, plainChild},
			// Inset asymmetric clip: outer box [110,0..210,100]; inner [114,4..206,96].
			// (170, 5) => local (60, 5) => TL toward=(20,75), rx=ry=76 -> outside inner ellipse, hits clip border/box.
			{"inset_asym_cross_midline_clipped_to_parent", Point{X: 170, Y: 5}, insetClip},
			// (112, 50) lies outside outer TL=80 arc (local (2,50): 78^2+30^2 > 80^2);
			// (112, 80) sits directly on the left straight border band.
			{"inset_asym_outer_TL_arc_misses_parent", Point{X: 112, Y: 50}, rootID},
			{"inset_asym_border_band_hits_parent", Point{X: 112, Y: 80}, insetClip},
			// (205,5) lies outside the TR=20 outer arc (15^2+15^2=450 > 400), hitting root.
			{"inset_asym_outside_TR_outer_arc", Point{X: 205, Y: 5}, rootID},
			// (203,7), (203,93), (117,93) lie inside outer r=20 (13^2+13^2=338 <= 400)
			// yet outside inner r=16 ellipse (338 > 256), so child is clipped and parent hits.
			{"inset_asym_inside_TR_corner_miss", Point{X: 203, Y: 7}, insetClip},
			{"inset_asym_inside_BR_corner_miss", Point{X: 203, Y: 93}, insetClip},
			{"inset_asym_inside_BL_corner_miss", Point{X: 117, Y: 93}, insetClip},
			{"inset_asym_center_hits_child", Point{X: 160, Y: 50}, insetChild},
			// Pill border clip: outer r=20, inner r=16.
			// (227, 7) => local (7,7): dx=dy=13 => inside outer r=20, outside inner r=16.
			{"pill_clip_center_hits_child", Point{X: 270, Y: 20}, pillChild},
			{"pill_clip_inner_corner_hits_parent", Point{X: 227, Y: 7}, pillClip},
			// Degenerated large border: inner box [12,132..68,188] is square, so corner hits child.
			{"deg_border_inner_corner_hits_child", Point{X: 13, Y: 133}, degChild},
			{"deg_border_ring_hits_parent", Point{X: 5, Y: 160}, degClip},
			// Collapsed inner box always hits parent box.
			{"collapsed_border_hits_parent", Point{X: 110, Y: 130}, collapsedClip},
			// Zero-radius rectangular clip passes interior and blocks exterior.
			{"rect_clip_interior_hits_child", Point{X: 170, Y: 150}, rectChild},
			{"rect_clip_exterior_hits_root", Point{X: 135, Y: 150}, rootID},
			// True non-uniform elliptical inner corner (rx=20, ry=36):
			// (246,130) => toward=(14,30) => (14/20)^2+(30/36)^2=1.184 > 1 (clips to parent).
			// (252,130) => toward=(8,30)  => (8/20)^2+(30/36)^2=0.854 <= 1 (hits child).
			{"asym_border_ellipse_outside_hits_parent", Point{X: 246, Y: 130}, asymBorderClip},
			{"asym_border_ellipse_inside_hits_child", Point{X: 252, Y: 130}, asymBorderChild},
			// RTL logical border (Start=right=20, End=left=4) and RadiusTopStart=TR=40 (inner rx=20, ry=36).
			{"rtl_clip_square_TL_hits_child", Point{X: 336, Y: 6}, rtlClipChild},
			{"rtl_clip_right_border_hits_parent", Point{X: 415, Y: 50}, rtlClip},
			{"rtl_clip_TR_ellipse_outside_hits_parent", Point{X: 404, Y: 10}, rtlClip},
			{"rtl_clip_TR_ellipse_inside_hits_child", Point{X: 398, Y: 10}, rtlClipChild},
			{"rtl_clip_TR_outer_arc_misses_to_root", Point{X: 428, Y: 2}, rootID},
		}
		for _, tc := range cases {
			got, ok := hc.win.hitTest(tc.pt)
			if !ok || got != tc.want {
				t.Fatalf("%s: hitTest(%+v) = (%d, %v), want (%d, true)", tc.name, tc.pt, got, ok, tc.want)
			}
		}
	})

	t.Run("transparent_hosts_never_self_hit", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  200,
			Height: 150,
			Scale:  1,
			Root: Column(
				Mount(func(*InitContext) *oracleCompProbe {
					return &oracleCompProbe{buildFn: func(*Cx) Element {
						return Div().Style(NewStyle().Width(50).Height(30).Build()).ID("comp-child")
					}}
				}),
				Func(func(*Cx) Element { return nil }),
				ErrorBoundary(func(*Cx) Element { return nil }, func(error, func()) Element { return nil }),
			).Style(NewStyle().Width(200).Height(150).Build()),
		})
		defer hc.Close()
		compChild, err := hc.win.pipeline.tree.lookupByID("comp-child")
		if err != nil {
			t.Fatalf("lookupByID(comp-child): %v", err)
		}
		if got, ok := hc.win.hitTest(Point{X: 25, Y: 15}); !ok || got != compChild {
			t.Fatalf("hitTest inside component child = (%d, %v), want (%d, true)", got, ok, compChild)
		}
		rootID := hc.win.pipeline.tree.rootNode().id
		if got, ok := hc.win.hitTest(Point{X: 100, Y: 100}); !ok || got != rootID {
			t.Fatalf("empty transparent hosts must not catch hits: got (%d, %v), want root (%d, true)", got, ok, rootID)
		}
		// Standalone empty transparent host returns (0, false).
		hcEmpty := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  100,
			Height: 100,
			Root:   Func(func(*Cx) Element { return nil }),
		})
		defer hcEmpty.Close()
		if got, ok := hcEmpty.win.hitTest(Point{X: 10, Y: 10}); got != 0 || ok {
			t.Fatalf("standalone empty Func hitTest = (%d, %v), want (0, false)", got, ok)
		}
	})
}

func TestCxNodeBounds(t *testing.T) {
	t.Parallel()

	divRef := NewRef()
	compRef := NewRef()
	hiddenRef := NewRef()
	trigger := NewState(0)
	var effectBounds Rect
	var effectOK bool
	var effectCalls int

	root := Column(
		Div().Ref(divRef).Style(NewStyle().Width(64).Height(32).Build()),
		WithID("comp-host", Mount(func(ic *InitContext) *oracleCompProbe {
			Effect(ic, func(cx *Cx) func() {
				_ = trigger.Get(cx)
				effectBounds, effectOK = cx.NodeBounds(compRef.NodeID())
				effectCalls++
				return nil
			})
			return &oracleCompProbe{buildFn: func(*Cx) Element {
				return Div().Ref(compRef).Style(NewStyle().Width(48).Height(24).Build())
			}}
		})),
		Keyed("empty", Func(func(*Cx) Element { return nil })),
		Div().Ref(hiddenRef).Style(NewStyle().Width(20).Height(20).Hidden(true).Build()),
		Keyed("hidden-child-host", Func(func(*Cx) Element {
			return Div().Style(NewStyle().Width(20).Height(20).Hidden(true).Build())
		})),
	)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:  300,
		Height: 200,
		Scale:  1,
		Root:   root,
	})
	defer hc.Close()

	// Locate transparent host nodes for direct NodeBounds assertions.
	col := hc.win.pipeline.tree.rootNode()
	compHostID := col.children[1].id
	emptyHostID := col.children[2].id
	hiddenChildHostID := col.children[4].id

	// Effect runs during phaseDraining via buildEffectCx (inheriting treeStore).
	if effectCalls == 0 || !effectOK || effectBounds != (Rect{X: 0, Y: 32, Width: 48, Height: 24}) {
		t.Fatalf("effect NodeBounds = (%+v, %v) calls=%d, want ({0 32 48 24}, true)", effectBounds, effectOK, effectCalls)
	}

	idleCx := hc.win.pipeline.tree.baseCx()
	if got, ok := idleCx.NodeBounds(divRef.NodeID()); !ok || got != (Rect{X: 0, Y: 0, Width: 64, Height: 32}) {
		t.Fatalf("idle div NodeBounds = (%+v, %v), want ({0 0 64 32}, true)", got, ok)
	}
	if got, ok := idleCx.NodeBounds(compHostID); !ok || got != (Rect{X: 0, Y: 32, Width: 48, Height: 24}) {
		t.Fatalf("transparent host NodeBounds = (%+v, %v), want ({0 32 48 24}, true)", got, ok)
	}
	if got, ok := idleCx.NodeBounds(emptyHostID); ok || got != (Rect{}) {
		t.Fatalf("empty transparent host NodeBounds = (%+v, %v), want ({}, false)", got, ok)
	}
	if got, ok := idleCx.NodeBounds(hiddenRef.NodeID()); ok || got != (Rect{}) {
		t.Fatalf("hidden NodeBounds = (%+v, %v), want ({}, false)", got, ok)
	}
	if got, ok := idleCx.NodeBounds(hiddenChildHostID); ok || got != (Rect{}) {
		t.Fatalf("host with hidden visual child NodeBounds = (%+v, %v), want ({}, false)", got, ok)
	}
	if got, ok := (*Cx)(nil).NodeBounds(divRef.NodeID()); ok || got != (Rect{}) {
		t.Fatalf("nil Cx NodeBounds = (%+v, %v), want ({}, false)", got, ok)
	}
	if got, ok := idleCx.NodeBounds(0); ok || got != (Rect{}) {
		t.Fatalf("invalid NodeID NodeBounds = (%+v, %v), want ({}, false)", got, ok)
	}

	// Re-run effect via trigger to confirm phaseDraining access.
	trigger.Set(1)
	hc.Frame()
	if effectCalls < 2 || !effectOK {
		t.Fatalf("effect rerun NodeBounds failed: calls=%d ok=%v", effectCalls, effectOK)
	}

	// Forbidden phases must fail-fast panic with exact op and phase.
	for _, ph := range []framePhase{phaseBuild, phaseComputed, phaseStyle, phasePaint, phaseMeasure, phaseVerifyReadOnly} {
		assertPanicsLifecyclePhase(t, "NodeBounds", ph.String(), func() {
			hc.app.withPhase(ph, func() {
				_, _ = idleCx.NodeBounds(divRef.NodeID())
			})
		})
	}
	// VerifyReadOnly guard triggers even while phase == phaseIdle and computedDepth == 0.
	assertPanicsLifecyclePhase(t, "NodeBounds", phaseVerifyReadOnly.String(), func() {
		hc.app.verifyCtx = &verifyReadContext{app: hc.app}
		defer func() {
			hc.app.verifyCtx = nil
		}()
		_, _ = idleCx.NodeBounds(divRef.NodeID())
	})
	// VerifyReadOnly takes precedence even when computedDepth > 0.
	assertPanicsLifecyclePhase(t, "NodeBounds", phaseVerifyReadOnly.String(), func() {
		vrc := &verifyReadContext{app: hc.app}
		hc.app.verifyCtx = vrc
		hc.app.computedDepth = 1
		defer func() {
			hc.app.verifyCtx = nil
			hc.app.computedDepth = 0
		}()
		_, _ = idleCx.NodeBounds(divRef.NodeID())
	})

	// After Close, former live NodeID resolves dead and returns ({}, false).
	oldID := divRef.NodeID()
	hc.Close()
	if got, ok := idleCx.NodeBounds(oldID); ok || got != (Rect{}) {
		t.Fatalf("closed NodeBounds = (%+v, %v), want ({}, false)", got, ok)
	}
}

func assertPanicsLifecyclePhase(t *testing.T, wantOp, wantPhase string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("%s/%s: expected lifecyclePhaseError panic", wantOp, wantPhase)
		}
		lpe, ok := r.(lifecyclePhaseError)
		if !ok {
			t.Fatalf("%s/%s: recovered %T (%v), want lifecyclePhaseError", wantOp, wantPhase, r, r)
		}
		if lpe.op != wantOp || lpe.phase != wantPhase {
			t.Fatalf("%s/%s: got lifecyclePhaseError{op:%q, phase:%q}", wantOp, wantPhase, lpe.op, lpe.phase)
		}
	}()
	fn()
}

type emptyTestComp struct{}

func (emptyTestComp) Build(*Cx) Element { return nil }

func TestIgnorePointerWrapperSubtreeAndRetire(t *testing.T) {
	t.Parallel()

	// Empty single-slot wrappers return emptySlotSingleton; typed-nil wrappedChild returns nil.
	if IgnorePointer(nil) != emptySlotSingleton || IgnorePointer(When(false, Div())) != emptySlotSingleton {
		t.Fatal("IgnorePointer empty slot must return emptySlotSingleton")
	}
	var nilIgn *ignorePointerElement
	if !nilIgn.isNilElem() || nilIgn.wrappedChild() != nil {
		t.Fatal("typed-nil ignorePointerElement guard failed")
	}

	// Static IgnorePointer(Div()) keeps cold == nil.
	tStatic := newTreeStore(NewApp())
	pStatic := newFramePipeline(tStatic, nil)
	pStatic.runSyncFrame(IgnorePointer(Div()), 100, 100, 1)
	if r := tStatic.rootNode(); r == nil || r.cold != nil || r.flags&flagIgnorePointer == 0 {
		t.Fatalf("static IgnorePointer(Div()) must set flagIgnorePointer with cold == nil: %+v", r)
	}

	// Dynamic toggle, hollow Row, Func/Component/ErrorBoundary empty transparent hosts,
	// active Overlay inside IgnorePointer + IgnorePointer inside Overlay + retireOnCommit.
	ignoreTop := NewState(true)
	showOv := NewState(true)
	underClicks := 0
	topClicks := 0
	ovClicks := 0
	topRef := NewRef()
	underRef := NewRef()

	boxStyle := func(x, y, w, h float32) Style {
		return NewStyle().Absolute().Left(x).Top(y).Width(w).Height(h).Build()
	}

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                220,
		Height:               180,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			ign := ignoreTop.Get(cx)
			topContent := Div(
				Row(
					Div().ID("left-btn").Style(NewStyle().Width(30).Height(30).Build()),
					Div().ID("gap").Style(NewStyle().Width(20).Height(30).Build()),
					Div().ID("right-btn").Style(NewStyle().Width(30).Height(30).Build()),
				),
				Text("pass-through"),
			).ID("top").Ref(topRef).Style(boxStyle(0, 0, 100, 80)).
				OnClick(func(*Cx) { topClicks++ })
			var topEl Element = topContent
			if ign {
				topEl = IgnorePointer(topContent)
			}
			var ovContent func(*Cx) Element
			if showOv.Get(cx) {
				ovContent = func(*Cx) Element {
					return Div(IgnorePointer(Div().ID("ov-ign").Style(NewStyle().Width(40).Height(20).Build()))).
						ID("ov-panel").Style(NewStyle().Width(60).Height(40).Build()).
						OnClick(func(*Cx) { ovClicks++ })
				}
			}
			return Div(
				Div().ID("under").Ref(underRef).Style(boxStyle(0, 0, 100, 80)).OnClick(func(*Cx) { underClicks++ }),
				topEl,
				// Empty transparent hosts wrapped in IgnorePointer must never panic in Oracle.
				IgnorePointer(Func(func(*Cx) Element { return nil })),
				IgnorePointer(Mount(func(*InitContext) emptyTestComp { return emptyTestComp{} })),
				IgnorePointer(ErrorBoundary(func(*Cx) Element { return nil }, func(error, func()) Element { return nil })),
				// D4465: IgnorePointer around Overlay is cleared on the overlay host slot;
				// nodeIgnorePointer stops at overlay host boundary so overlay content stays clickable.
				IgnorePointer(Overlay(OverlaySpec{
					Position: &Point{X: 120, Y: 10},
					Content:  ovContent,
				})),
			).Style(NewStyle().Width(220).Height(180).Build())
		}),
	})
	defer hc.Close()

	// Click at (15,15) passes through IgnorePointer(top) to under.
	clickAt := func(x, y float32) {
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: x, Y: y}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: x, Y: y}})
		hc.Frame()
	}
	clickAt(15, 15)
	if underClicks != 1 || topClicks != 0 {
		t.Fatalf("IgnorePointer click pass-through mismatch: under=%d top=%d, want 1/0", underClicks, topClicks)
	}

	// Click inside Overlay passes through ov-ign to ov-panel (nodeIgnorePointer stops at overlay host).
	clickAt(130, 20)
	if ovClicks != 1 {
		t.Fatalf("Overlay click mismatch (D4465 + inner IgnorePointer): ovClicks=%d, want 1", ovClicks)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental with IgnorePointer + empty transparent hosts + Overlay failed: %v", err)
	}

	// Turn off IgnorePointer, hover & press top, then dynamically enable IgnorePointer -> retireOnCommit clears hover & active.
	ignoreTop.Set(false)
	hc.Frame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 15, Y: 15}})
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 15, Y: 15}})
	hc.Frame()
	topNode := hc.win.pipeline.tree.arena.resolve(topRef.NodeID())
	if topNode == nil || topNode.flags&(flagHasHover|flagHasActive) != (flagHasHover|flagHasActive) {
		t.Fatalf("expected hover+active on top before dynamic IgnorePointer: flags=%#x", topNode.flags)
	}
	ignoreTop.Set(true)
	hc.Frame()
	if topNode.flags&(flagHasHover|flagHasActive) != 0 {
		t.Fatalf("dynamic IgnorePointer(true) must retire hover and active flags: flags=%#x", topNode.flags)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after dynamic IgnorePointer toggle failed: %v", err)
	}

	// White-box Oracle union sampling: tamper mainTree-only and refTree-only flagIgnorePointer
	// to verify compareIgnorePointerHitProjections catches both directions.
	mainTree := hc.win.pipeline.tree
	refTree := clonePreFrameTree(mainTree)
	mainToRef := refTree.verifyMainToRef
	for mid, rid := range mainToRef {
		mn := mainTree.arena.resolve(mid)
		rn := refTree.arena.resolve(rid)
		if mn != nil && rn != nil {
			rn.flags = mn.flags
			rn.bounds = mn.bounds
			rn.clipRect = mn.clipRect
			rn.hitExtent = mn.hitExtent
			rn.inkBounds = mn.inkBounds
			rn.sub = mn.sub
			rn.below = mn.below
		}
	}
	mainTop := mainTree.arena.resolve(topRef.NodeID())
	refTop := refTree.arena.resolve(mainToRef[topRef.NodeID()])
	// Baseline matches.
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err != nil {
		t.Fatalf("baseline compareIgnorePointerHitProjections failed: %v", err)
	}
	// Direction 1: main has flagIgnorePointer, ref does not.
	refTop.flags &^= flagIgnorePointer
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err == nil {
		t.Fatal("expected mismatch when main has flagIgnorePointer and ref does not")
	}
	// Direction 2: ref has flagIgnorePointer, main does not.
	refTop.flags |= flagIgnorePointer
	mainTop.flags &^= flagIgnorePointer
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err == nil {
		t.Fatal("expected mismatch when ref has flagIgnorePointer and main does not")
	}
	// Restore mainTop.
	mainTop.flags |= flagIgnorePointer
	if err := compareTabAndHitProjections(mainTree, refTree, mainToRef); err != nil {
		t.Fatalf("restored compareTabAndHitProjections failed: %v", err)
	}
}

func TestDivInteractionScopeAndInheritState(t *testing.T) {
	t.Parallel()

	// Nil receiver safety.
	var nilDiv *DivElement
	if nilDiv.InteractionScope(true) != nil || nilDiv.InheritInteractionState(true) != nil ||
		nilDiv.BlockActivation(true) != nil || nilDiv.ExcludeFocus(true) != nil {
		t.Fatal("nil DivElement flag setters must return nil")
	}

	hoverCol := RGB(0x11aa22)
	focusCol := RGB(0x2244cc)
	dragCol := RGB(0xcc5511)
	baseCol := RGB(0x333333)
	childStyle := NewStyle().Width(30).Height(30).Background(baseCol).
		Hover(NewStyle().Background(hoverCol).Build()).
		Focus(NewStyle().Background(focusCol).Build()).
		Dragging(NewStyle().Background(dragCol).Build()).
		Build()

	app := NewApp()
	scopeEnabled := NewState(true)
	inheritEnabled := NewState(true)
	hostHidden := NewState(false)
	hostDisabled := NewState(false)
	showOv := NewState(true)
	compTick := NewState(0)
	compBg := NewComputed(func(rc ReadContext) Color {
		_ = compTick.Get(rc)
		return baseCol
	})
	paintStyleCalls := 0

	scopeRef := NewRef()
	childRef := NewRef()
	nestedChildRef := NewRef()
	ovChildRef := NewRef()
	nonScopeChildRef := NewRef()
	paintScopeRef := NewRef()
	paintScopeChildRef := NewRef()

	paintChildStyle := NewStyle().Width(40).Height(20).Background(baseCol).
		Hover(NewStyle().Background(hoverCol).Build()).
		Build()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Width:                260,
		Height:               220,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			sc := scopeEnabled.Get(cx)
			inh := inheritEnabled.Get(cx)
			hid := hostHidden.Get(cx)
			dis := hostDisabled.Get(cx)
			hostStyle := NewStyle().Width(120).Height(80).Hidden(hid).Build()
			var ovContent func(*Cx) Element
			if showOv.Get(cx) {
				ovContent = func(*Cx) Element {
					return Div().ID("ov-child").Ref(ovChildRef).InheritInteractionState(true).Style(childStyle)
				}
			}
			return Column(
				// Static InteractionScope host (no state styles -> cold stays nil unless ref/interact attached).
				Div(
					Div().ID("inh-child").Ref(childRef).InheritInteractionState(inh).Style(childStyle),
					// Nested node with both InteractionScope + InheritInteractionState (co-existence publishing).
					Div(
						Div().ID("nested-child").Ref(nestedChildRef).InheritInteractionState(true).Style(childStyle),
					).ID("nested-scope").InteractionScope(true).InheritInteractionState(true).
						Style(NewStyle().Width(40).Height(40).Build()),
					Overlay(OverlaySpec{
						Position: &Point{X: 150, Y: 10},
						Content:  ovContent,
					}),
				).ID("scope-host").Ref(scopeRef).Focusable(true).InteractionScope(sc).Disabled(dis).Style(hostStyle),
				// Non-scope container must not broadcast hover to InheritInteractionState child (y in [80, 120)).
				Div().ID("plain-host").Style(NewStyle().Width(100).Height(40).Build()).Child(
					Div().ID("plain-child").Ref(nonScopeChildRef).InheritInteractionState(true).Style(childStyle),
				),
				// Independent InteractionScope paintSub host outside scope-host (y in [120, 160)) so
				// inCtx.interactionFlags == 0 -> outCtx.interactionFlags == flagHasHover on hover.
				Div(
					Div().ID("paint-scope-child").Ref(paintScopeChildRef).InheritInteractionState(true).Style(paintChildStyle),
				).ID("paint-scope").Ref(paintScopeRef).InteractionScope(true).
					Style(NewStyle().Width(100).Height(40).Build()).
					Paint(PaintBindings{
						Background: compBg,
						Style: func(_ FrameClock, _ *PaintStyleBuilder) {
							if !app.isVerifyReadOnly() {
								paintStyleCalls++
							}
						},
					}),
			)
		}),
	})
	defer hc.Close()
	if paintStyleCalls < 1 {
		t.Fatalf("expected initial frame to run PaintBindings.Style at least once, got %d", paintStyleCalls)
	}

	tree := hc.win.pipeline.tree
	childBg := func(r *Ref) ResolvedColor {
		n := tree.arena.resolve(r.NodeID())
		rs, _ := n.effectiveResolvedStyle()
		return rs.bg
	}
	wantHover := hoverCol.Resolve(hc.app.Theme())
	wantFocus := focusCol.Resolve(hc.app.Theme())
	wantBase := baseCol.Resolve(hc.app.Theme())
	wantDrag := dragCol.Resolve(hc.app.Theme())

	// 1. Hover on scope-host outside inh-child (at x=100, y=10) activates child :hover AND nested-child :hover,
	// while Overlay child stays isolated (Overlay clears interactionFlags).
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 100, Y: 10}})
	hc.Frame()
	if got := childBg(childRef); got != wantHover {
		t.Fatalf("inh-child bg on scope hover = %+v, want hover %+v", got, wantHover)
	}
	if got := childBg(nestedChildRef); got != wantHover {
		t.Fatalf("co-existing nested-child bg on outer scope hover = %+v, want hover %+v", got, wantHover)
	}
	if got := childBg(ovChildRef); got != wantBase {
		t.Fatalf("overlay child leaked outer scope hover: %+v", got)
	}

	// 2. Hit paintSub short-circuit on independent paint-scope outside scope-host
	// (inCtx.interactionFlags == 0 -> outCtx.interactionFlags == flagHasHover): hover inside
	// paint-scope (x=80, y=130) outside paint-scope-child (40x20), then dirty child + paintSub
	// and assert child re-derives wantHover while PaintBindings.Style does NOT re-run.
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 80, Y: 130}})
	hc.Frame()
	pNode := tree.arena.resolve(paintScopeRef.NodeID())
	if pNode == nil || pNode.cold == nil || pNode.cold.dynStyle == nil || pNode.cold.dynStyle.paintSub == nil {
		t.Fatalf("expected paint-scope paintSub node, got %+v", pNode)
	}
	pChild := tree.arena.resolve(paintScopeChildRef.NodeID())
	if pChild == nil || pChild.cold == nil || pChild.cold.dynStyle == nil {
		t.Fatalf("expected paint-scope-child dynStyle node, got %+v", pChild)
	}
	if pNode.flags&flagHasHover == 0 || pChild.flags&flagHasHover != 0 {
		t.Fatalf("unexpected pre-short-circuit hover flags: host=%#x child=%#x", pNode.flags, pChild.flags)
	}
	if got := childBg(paintScopeChildRef); got != wantHover {
		t.Fatalf("paint-scope-child pre-short-circuit bg = %+v, want hover %+v", got, wantHover)
	}
	beforeCalls := paintStyleCalls
	pChild.cold.dynStyle.lastStateFlags = 0
	pChild.cold.dynStyle.resolved.bg = wantBase
	tree.markDirty(pChild, dirtyStyle)
	pNode.cold.dynStyle.paintSub.state = computedCheck
	tree.markDirty(pNode, dirtyStyle)
	hc.Frame()
	if pNode.cold.dynStyle.paintSub.state != computedClean {
		t.Fatalf("expected paintSub short-circuit to settle computedClean, got %v", pNode.cold.dynStyle.paintSub.state)
	}
	if paintStyleCalls != beforeCalls {
		t.Fatalf("paintSub short-circuit unexpectedly fell back to full evalPaintBindings: calls %d -> %d", beforeCalls, paintStyleCalls)
	}
	if pChild.flags&flagHasHover != 0 {
		t.Fatalf("paint-scope-child unexpectedly gained own hover flag: %#x", pChild.flags)
	}
	if got := childBg(paintScopeChildRef); got != wantHover {
		t.Fatalf("paintSub short-circuit dropped interactionFlags: %+v, want %+v", got, wantHover)
	}
	// Return pointer to scope-host so step 3 tests leaving scope-host onto plain-host.
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 100, Y: 10}})
	hc.Frame()
	if got := childBg(childRef); got != wantHover {
		t.Fatalf("inh-child hover restore before step 3 failed: %+v, want %+v", got, wantHover)
	}

	// 3. Move pointer onto non-scope plain-host (at x=80, y=95): scope-host loses hover (needWake=true),
	// plain-host does NOT broadcast hover to plain-child.
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 80, Y: 95}})
	hc.Frame()
	if got := childBg(childRef); got != wantBase {
		t.Fatalf("inh-child did not clear hover on scope leave: %+v", got)
	}
	if got := childBg(nonScopeChildRef); got != wantBase {
		t.Fatalf("non-scope host unexpectedly broadcast hover: %+v", got)
	}

	// 4. Focus on scope-host propagates flagHasFocus via settleFocusOnCommit -> inhInteraction.
	hc.win.requestFocusRef(scopeRef)
	hc.Settle()
	if got := childBg(childRef); got != wantFocus {
		t.Fatalf("inh-child bg on scope focus = %+v, want focus %+v", got, wantFocus)
	}

	// 5. D4470 #4: disabled strips hover|active but preserves dragging on InteractionScope.
	scopeNode := tree.arena.resolve(scopeRef.NodeID())
	scopeNode.flags |= flagHasDragging
	scopeNode.addInhDirtyMask(inhInteraction)
	tree.markDirty(scopeNode, dirtyStyle)
	hostDisabled.Set(true)
	hc.Frame()
	if got := childBg(childRef); got != wantDrag {
		t.Fatalf("D4470 #4 dragging through disabled scope = %+v, want drag %+v", got, wantDrag)
	}
	scopeNode.flags &^= flagHasDragging
	hostDisabled.Set(false)
	hc.Frame()

	// 6. Hidden InteractionScope host strips transientPointerStateFlags in live Phase 2 and direct helper.
	hc.Blur()
	hc.Frame()
	scopeNode.flags |= flagHasHover
	scopeNode.addInhDirtyMask(inhInteraction)
	tree.markDirty(scopeNode, dirtyStyle)
	hc.Frame()
	if got := childBg(childRef); got != wantHover {
		t.Fatalf("pre-hide hover propagation failed: %+v, want %+v", got, wantHover)
	}
	hostHidden.Set(true)
	hc.Frame()
	childNode := tree.arena.resolve(childRef.NodeID())
	if got := childBg(childRef); got != wantBase {
		t.Fatalf("hidden InteractionScope leaked hover style to child: %+v, want %+v", got, wantBase)
	}
	if childNode.cold == nil || childNode.cold.dynStyle == nil || childNode.cold.dynStyle.lastStateFlags&transientPointerStateFlags != 0 {
		t.Fatalf("hidden InteractionScope leaked transient flags to child: %+v", childNode.cold)
	}
	if got := nodeScopeInteractionFlags(scopeNode, flagHasHover, false, true); got&transientPointerStateFlags != 0 {
		t.Fatalf("hidden scope must strip transientPointerStateFlags: got %#x", got)
	}
	scopeNode.flags &^= flagHasHover
	hostHidden.Set(false)
	hc.Frame()

	// 7. Dynamic toggle of InheritInteractionState and InteractionScope via syncDivFlags.
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 100, Y: 10}})
	hc.Frame()
	inheritEnabled.Set(false)
	hc.Frame()
	if got := childBg(childRef); got != wantBase {
		t.Fatalf("InheritInteractionState(false) did not clear inherited hover: %+v", got)
	}
	inheritEnabled.Set(true)
	scopeEnabled.Set(false)
	hc.Frame()
	if got := childBg(childRef); got != wantBase {
		t.Fatalf("InteractionScope(false) did not clear descendant inherited hover: %+v", got)
	}

	// 8. Direct white-box call to diffInheritedStyleCtx hits inhInteraction branch.
	m := diffInheritedStyleCtx(inheritedStyleCtx{interactionFlags: 0}, inheritedStyleCtx{interactionFlags: flagHasHover}, true)
	if m&inhInteraction == 0 {
		t.Fatalf("diffInheritedStyleCtx missed inhInteraction: %#x", m)
	}

	// 9. Static InteractionScope(true) host stays cold==nil and both clearHoverFlag and
	// syncInteractionFlags return needWake==true while marking dirtyStyle + inhInteraction.
	hcStatic := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  100,
		Height: 100,
		Root:   Div().InteractionScope(true).Style(NewStyle().Width(50).Height(50).Build()),
	})
	defer hcStatic.Close()
	staticRoot := hcStatic.win.pipeline.tree.rootNode()
	if staticRoot == nil || staticRoot.cold != nil {
		t.Fatalf("static InteractionScope(true) must stay cold == nil: %+v", staticRoot)
	}
	staticRoot.flags |= flagHasHover
	staticRoot.dirty = 0
	staticRoot.setInhDirtyMask(0)
	if !hcStatic.win.input.clearHoverFlag(staticRoot.id) {
		t.Fatal("clearHoverFlag on static InteractionScope(true) host must return needWake==true")
	}
	if staticRoot.dirty&dirtyStyle == 0 || staticRoot.inhDirtyMask()&inhInteraction == 0 {
		t.Fatalf("clearHoverFlag on static InteractionScope(true) missed dirty masks: dirty=%#x inh=%#x", staticRoot.dirty, staticRoot.inhDirtyMask())
	}
	staticRoot.flags |= flagHasActive
	staticRoot.dirty = 0
	staticRoot.setInhDirtyMask(0)
	if !hcStatic.win.input.syncInteractionFlags(staticRoot.id) {
		t.Fatal("syncInteractionFlags on static InteractionScope(true) host must return needWake==true")
	}
	if staticRoot.dirty&dirtyStyle == 0 || staticRoot.inhDirtyMask()&inhInteraction == 0 {
		t.Fatalf("syncInteractionFlags on static InteractionScope(true) missed dirty masks: dirty=%#x inh=%#x", staticRoot.dirty, staticRoot.inhDirtyMask())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after InteractionScope tests failed: %v", err)
	}
}

func TestVerifyIncrementalIgnorePointerInsideScrolledContainer(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	offscreenRef := NewRef()
	visibleOverlayRef := NewRef()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                120,
		Height:               100,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child: Div().Style(NewStyle().Width(100).Height(320).Build()).Children(
				// At y=[0..40]: will scroll completely offscreen once scrollY=140 (vis.Empty() == true).
				IgnorePointer(Div().Ref(offscreenRef).Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(40).Build())),
				// At y=[150..200]: local bounds.Center().Y=175 is outside window height 100,
				// but after scrolling by 140 its window visible rect is y=[10..60] (center y=35).
				Div().Style(NewStyle().Absolute().Left(0).Top(150).Width(80).Height(50).Build()),
				IgnorePointer(Div().Ref(visibleOverlayRef).Style(NewStyle().Absolute().Left(0).Top(150).Width(80).Height(50).Build())),
			),
		}).Style(NewStyle().Width(100).Height(80).Build()),
	})
	defer hc.Close()

	ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 140, ScrollOptions{})
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("baseline VerifyIncremental inside scrolled container failed: %v", err)
	}

	mainTree := hc.win.pipeline.tree
	refTree := clonePreFrameTree(mainTree)
	mainToRef := refTree.verifyMainToRef
	for mid, rid := range mainToRef {
		mn := mainTree.arena.resolve(mid)
		rn := refTree.arena.resolve(rid)
		if mn != nil && rn != nil {
			rn.flags = mn.flags
			rn.bounds = mn.bounds
			rn.clipRect = mn.clipRect
			rn.hitExtent = mn.hitExtent
			rn.inkBounds = mn.inkBounds
			rn.sub = mn.sub
			rn.below = mn.below
			if mn.cold != nil && mn.cold.scroll != nil && rn.cold != nil && rn.cold.scroll != nil {
				rn.cold.scroll.offset = mn.cold.scroll.offset
			}
		}
	}
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err != nil {
		t.Fatalf("baseline scrolled compareIgnorePointerHitProjections failed: %v", err)
	}
	// Tamper mainTree visible scrolled IgnorePointer node: removing flagIgnorePointer must be caught
	// via nodeWindowVisibleRect center (y=35), whereas local bounds.Center (y=175) would miss the viewport.
	mainVis := mainTree.arena.resolve(visibleOverlayRef.NodeID())
	mainVis.flags &^= flagIgnorePointer
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err == nil {
		t.Fatal("compareIgnorePointerHitProjections missed tampered IgnorePointer node inside scrolled viewport")
	}
	mainVis.flags |= flagIgnorePointer
}

func TestVerifyIncrementalIgnorePointerSkippedChildrenFallbackToSelf(t *testing.T) {
	t.Parallel()
	outerRef := NewRef()
	visualRef := NewRef()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  120,
		Height: 120,
		Root: Div().Style(NewStyle().Width(120).Height(120).Build()).Children(
			Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build()),
			IgnorePointer(
				Div().Ref(outerRef).Style(NewStyle().Absolute().Left(0).Top(0).Width(20).Height(20).Build()).Children(
					// Visual Div has only skipped children (Hidden + Overlay host) so len(children) > 0
					// while every child returns sampledAny == false; sampleIgnorePointerSubtreeLeaves
					// must fall back to sampling visualRef's own center (75, 75).
					Div().Ref(visualRef).Style(NewStyle().Absolute().Left(60).Top(60).Width(30).Height(30).Build()).Children(
						Div().Style(NewStyle().Width(40).Height(40).Hidden(true).Build()),
						Overlay(OverlaySpec{
							Position: &Point{X: 20, Y: 20},
							Content:  func(*Cx) Element { return Div().Style(NewStyle().Width(10).Height(10).Build()) },
						}),
					),
				),
			),
			// Non-ignored cover over outerRef's center (10,10) so eventGeometryNode sampling matches
			// and ONLY sampleIgnorePointerSubtreeLeaves's fallback to visualRef (75,75) catches the tamper.
			Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(20).Height(20).Build()),
		),
	})
	defer hc.Close()

	mainTree := hc.win.pipeline.tree
	refTree := clonePreFrameTree(mainTree)
	mainToRef := refTree.verifyMainToRef
	for mid, rid := range mainToRef {
		mn := mainTree.arena.resolve(mid)
		rn := refTree.arena.resolve(rid)
		if mn != nil && rn != nil {
			rn.flags = mn.flags
			rn.bounds = mn.bounds
			rn.clipRect = mn.clipRect
			rn.hitExtent = mn.hitExtent
			rn.inkBounds = mn.inkBounds
			rn.sub = mn.sub
			rn.below = mn.below
		}
	}
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err != nil {
		t.Fatalf("baseline compareIgnorePointerHitProjections failed: %v", err)
	}

	mainOuter := mainTree.arena.resolve(outerRef.NodeID())
	mainVis := mainTree.arena.resolve(visualRef.NodeID())
	ignNode := mainOuter.parentPtr
	origIgn := ignNode.flags
	origOuter := mainOuter.flags
	origVis := mainVis.flags
	ignNode.flags &^= flagIgnorePointer
	mainOuter.flags &^= flagIgnorePointer
	mainVis.flags &^= flagIgnorePointer
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err == nil {
		t.Fatal("sampleIgnorePointerSubtreeLeaves missed tampered visual node whose children were all skipped")
	}
	ignNode.flags = origIgn
	mainOuter.flags = origOuter
	mainVis.flags = origVis
}

func TestCompareIgnorePointerSubtreeEmptyVisibleChildFallsBackToParent(t *testing.T) {
	t.Parallel()

	outerRef := NewRef()
	visualRef := NewRef()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  120,
		Height: 120,
		Root: Div().Style(NewStyle().Width(120).Height(120).Build()).Children(
			Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build()),
			IgnorePointer(
				Div().Ref(outerRef).Style(NewStyle().Absolute().Left(0).Top(0).Width(20).Height(20).Build()).Children(
					// Visual Div has only non-hidden children whose visible rects are empty (0x0 and clipped-out).
					// sampleIgnorePointerSubtreeLeaves must propagate sampled=false so visualRef's center (75,75) is sampled.
					Div().Ref(visualRef).Style(NewStyle().Absolute().Left(60).Top(60).Width(30).Height(30).OverflowHidden().Build()).Children(
						Div().Style(NewStyle().Width(0).Height(0).Build()),
						Div().Style(NewStyle().Absolute().Left(80).Top(0).Width(10).Height(10).Build()),
					),
				),
			),
			Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(20).Height(20).Build()),
		),
	})
	defer hc.Close()

	mainTree := hc.win.pipeline.tree
	refTree := clonePreFrameTree(mainTree)
	mainToRef := refTree.verifyMainToRef
	for mid, rid := range mainToRef {
		mn := mainTree.arena.resolve(mid)
		rn := refTree.arena.resolve(rid)
		if mn != nil && rn != nil {
			rn.flags = mn.flags
			rn.bounds = mn.bounds
			rn.clipRect = mn.clipRect
			rn.hitExtent = mn.hitExtent
			rn.inkBounds = mn.inkBounds
			rn.sub = mn.sub
			rn.below = mn.below
		}
	}
	var sampled map[Point]struct{}
	if ok, err := sampleIgnorePointerNodeCenter(mainTree, refTree, nil, mainToRef, &sampled); ok || err != nil {
		t.Fatalf("sampleIgnorePointerNodeCenter(nil) = (%v, %v), want (false, nil)", ok, err)
	}
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err != nil {
		t.Fatalf("baseline compareIgnorePointerHitProjections failed: %v", err)
	}

	mainOuter := mainTree.arena.resolve(outerRef.NodeID())
	mainVis := mainTree.arena.resolve(visualRef.NodeID())
	ignNode := mainOuter.parentPtr
	origIgn := ignNode.flags
	origOuter := mainOuter.flags
	origVis := mainVis.flags
	ignNode.flags &^= flagIgnorePointer
	mainOuter.flags &^= flagIgnorePointer
	mainVis.flags &^= flagIgnorePointer
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err == nil {
		t.Fatal("sampleIgnorePointerSubtreeLeaves missed tampered visual parent whose children had empty visible rects")
	}
	ignNode.flags = origIgn
	mainOuter.flags = origOuter
	mainVis.flags = origVis
}
