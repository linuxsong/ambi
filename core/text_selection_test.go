package core

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// newROSelHC constructs a read-only selection headless core. allowVerify=true
// inherits AMBI_VERIFY_INCREMENTAL; allowVerify=false disables oracle checks.
func newROSelHC(root Element, w, h, scale float32, allowVerify bool) *headlessCore {
	cfg := corebridge.HeadlessConfig{
		Root:        root,
		Width:       w,
		Height:      h,
		Scale:       scale,
		ManualClock: true,
	}
	if !allowVerify {
		cfg.VerifyIncremental = false
		cfg.VerifyIncrementalSet = true
	}
	return newHeadlessCore(cfg)
}

func roLookupNode(t *testing.T, hc *headlessCore, id string) *RenderNode {
	t.Helper()
	nid, err := hc.win.pipeline.tree.lookupByID(id)
	if err != nil {
		t.Fatalf("node %q not found: %v", id, err)
	}
	n := hc.win.pipeline.tree.arena.resolve(nid)
	if n == nil {
		t.Fatalf("node %q (id=%d) resolved nil", id, nid)
	}
	return n
}

func roCenter(n *RenderNode) Point {
	return Point{X: n.bounds.X + n.bounds.Width/2, Y: n.bounds.Y + n.bounds.Height/2}
}

func roSendPointer(hc *headlessCore, ev PointerEvent) {
	hc.win.sendPointer(ev)
}

func roSendMouseDown(hc *headlessCore, pos Point, mods Modifiers, clicks int) {
	roSendPointer(hc, PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Button:    PointerButtonPrimary,
		Buttons:   PointerButtonsPrimary,
		Modifiers: mods,
		Clicks:    clicks,
		Position:  pos,
	})
}

func roSendMouseMove(hc *headlessCore, pos Point, buttons PointerButtons) {
	roSendPointer(hc, PointerEvent{
		Phase:     PointerMove,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Buttons:   buttons,
		Position:  pos,
	})
}

func roSendMouseUp(hc *headlessCore, pos Point) {
	roSendPointer(hc, PointerEvent{
		Phase:     PointerUp,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Button:    PointerButtonPrimary,
		Position:  pos,
	})
}

func roSendKey(hc *headlessCore, key KeyName, mods Modifiers, repeat bool) {
	hc.win.sendKey(KeyEvent{
		Key:       key,
		Modifiers: mods,
		Repeat:    repeat,
	})
}

func roFindMouseSession(hc *headlessCore) *pointerSession {
	idx := hc.win.input.findSessionIdx(MousePointerID, PointerMouse)
	if idx < 0 {
		return nil
	}
	return &hc.win.input.pointers[idx]
}

func assertExactSig[T any](T) {}

func roSemTree(hc *headlessCore) *SemanticTree {
	st, _ := hc.SemanticTree().(*SemanticTree)
	return st
}

// T02: SelectionScope/SelectionExcluded composition, 3 hard guards, transparent host geometry, and overlay interaction.
func TestReadOnlySelectionScopeCompositionAndOverlay(t *testing.T) {
	// 1. SelectionScope(nil) returns non-nil element preserving ADR-131 slot occupancy;
	// external typed-nil *SelectionScopeElement is safe and nilCheckable.
	nilChildScope := SelectionScope(nil)
	if nilChildScope == nil || nilChildScope.isNilElem() {
		t.Fatal("SelectionScope(nil) must return a non-nil *SelectionScopeElement")
	}
	var typedNilScope *SelectionScopeElement
	if !typedNilScope.isNilElem() || typedNilScope.wrappedChild() != nil {
		t.Fatal("typed-nil *SelectionScopeElement must report isNilElem()==true and wrappedChild()==nil")
	}
	var typedNilExcl *selectionExcludedElement
	if !typedNilExcl.isNilElem() || typedNilExcl.wrappedChild() != nil {
		t.Fatal("typed-nil *selectionExcludedElement must report isNilElem()==true and wrappedChild()==nil")
	}

	// Hard guard: *SelectionScopeElement intentionally exposes no Style/ID/Key/Ref/Focusable methods.
	scopeType := reflect.TypeFor[*SelectionScopeElement]()
	for _, forbidden := range []string{"Style", "ID", "Key", "Ref", "Focusable", "GlobalKey"} {
		if _, ok := scopeType.MethodByName(forbidden); ok {
			t.Fatalf("*SelectionScopeElement must not expose method %q", forbidden)
		}
	}

	// Hard guard: SelectionExcluded(nil) returns emptySlotSingleton with 0 allocations.
	if got := SelectionExcluded(nil); got != emptySlotSingleton {
		t.Fatalf("SelectionExcluded(nil) = %#v, want emptySlotSingleton", got)
	}
	if allocs := testing.AllocsPerRun(20, func() { _ = SelectionExcluded(nil) }); allocs != 0 {
		t.Fatalf("SelectionExcluded(nil) allocated %v, want 0", allocs)
	}

	// Slot occupancy check with SelectionScope(nil) and typedNilScope.
	hcSlot := newROSelHC(Div(SelectionScope(nil), typedNilScope, Text("after").ID("after_txt")), 200, 80, 1, true)
	afterNode := roLookupNode(t, hcSlot, "after_txt")
	if afterNode.cold == nil || !afterNode.cold.hasSlotIndex || afterNode.cold.slotIndex != 2 {
		t.Fatalf("slot occupancy broken: after_txt slotIndex=%+v", afterNode.cold)
	}
	hcSlot.Close()

	// Hard guard: transparentWrapper penetration panics on GlobalKeyed(SelectionScope(Fragment(...))).
	didPanic := false
	func() {
		defer func() {
			if recover() != nil {
				didPanic = true
			}
		}()
		hcBad := newROSelHC(
			GlobalKeyed(NewGlobalKey(), SelectionScope(Fragment(Text("a"), Text("b")))),
			200, 80, 1, false,
		)
		hcBad.Close()
	}()
	if !didPanic {
		t.Fatal("expected GlobalKeyed(SelectionScope(Fragment(...))) to panic")
	}

	// 2. Nested/interleaved SelectionExcluded + reconcileContainerChild swap + direct Overlay wrap ignored.
	toggle := NewState(false)
	showOv := NewState(true)
	hc := newROSelHC(Func(func(cx *Cx) Element {
		toggled := toggle.Get(cx)
		var dynChild Element = SelectionScope(Text("dyn_in").ID("dyn_txt"))
		if toggled {
			dynChild = SelectionExcluded(Text("dyn_out").ID("dyn_txt"))
		}
		return Column(
			SelectionScope(
				Column(
					Text("a").ID("t_a"),
					SelectionExcluded(
						Column(
							Text("b").ID("t_b"),
							SelectionScope(Text("c").ID("t_c")),
						),
					),
					Text("d").ID("t_d"),
				).ID("outer_scope"),
			),
			Div().ID("swap_host").Child(dynChild),
			SelectionScope(Div(Text("non_tab")).ID("scope_nontab")),
			SelectionScope(Div(Text("yes_tab")).ID("scope_tab").Focusable(true)),
			When(showOv.Get(cx), SelectionScope(Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return Div(Text("ov_plain")).ID("ov_body")
				},
			}))),
		)
	}), 400, 300, 1, true)
	defer hc.Close()

	tr := hc.win.pipeline.tree
	outer := roLookupNode(t, hc, "outer_scope")
	parts := collectScopeParticipants(tr, outer, nil)
	if len(parts) != 2 || parts[0].id != roLookupNode(t, hc, "t_a").id || parts[1].id != roLookupNode(t, hc, "t_d").id {
		t.Fatalf("outer scope participants mismatch: got %d", len(parts))
	}
	innerC := roLookupNode(t, hc, "t_c")
	if enc := enclosingSelectionScopeRoot(tr, innerC); enc == nil || enc.id != innerC.id {
		t.Fatalf("nested SelectionScope inside SelectionExcluded failed: enc=%v", enc)
	}
	if enclosingSelectionScopeRoot(tr, roLookupNode(t, hc, "t_b")) != nil {
		t.Fatal("excluded text t_b must not participate in any scope")
	}

	// Direct SelectionScope(Overlay(...)) must be ignored on the overlay host.
	if len(tr.overlays) != 1 {
		t.Fatalf("expected 1 overlay, got %d", len(tr.overlays))
	}
	ovHost := tr.arena.resolve(tr.overlays[0])
	if ovHost.flags&flagSelectionScope != 0 {
		t.Fatal("SelectionScope directly wrapping Overlay must be ignored on overlay host")
	}

	// SelectionScope(Div) is NOT in FocusOrder, whereas SelectionScope(Div.Focusable(true)) IS.
	order := hc.FocusOrder()
	nonTabID := uint64(roLookupNode(t, hc, "scope_nontab").id)
	yesTabID := uint64(roLookupNode(t, hc, "scope_tab").id)
	var hasNonTab, hasYesTab bool
	for _, id := range order {
		if id == nonTabID {
			hasNonTab = true
		}
		if id == yesTabID {
			hasYesTab = true
		}
	}
	if hasNonTab || !hasYesTab {
		t.Fatalf("FocusOrder mismatch: hasNonTab=%v hasYesTab=%v order=%v", hasNonTab, hasYesTab, order)
	}

	// reconcileContainerChild swap from SelectionScope to SelectionExcluded updates flags cleanly.
	if roLookupNode(t, hc, "dyn_txt").flags&flagSelectionScope == 0 {
		t.Fatal("dyn_txt expected flagSelectionScope before toggle")
	}
	toggle.Set(true)
	hc.Settle()
	dynAfter := roLookupNode(t, hc, "dyn_txt")
	if dynAfter.flags&flagSelectionScope != 0 || dynAfter.flags&flagSelectionExcluded == 0 {
		t.Fatalf("dyn_txt flags after toggle wrong: %b", dynAfter.flags)
	}

	// 3. Overlay-only SelectionScope sets treeHasSelectionScope via overlay subHasSelectionScope.
	hcOvOnly := newROSelHC(Div(
		Text("main_plain"),
		Overlay(OverlaySpec{
			Position: &Point{X: 20, Y: 20},
			Content: func(*Cx) Element {
				return SelectionScope(Column(Text("ov_selectable").ID("ov_sel_txt")).ID("ov_scope"))
			},
		}),
	), 300, 200, 1, true)
	defer hcOvOnly.Close()
	if !treeHasSelectionScope(hcOvOnly.win.pipeline.tree) {
		t.Fatal("overlay-only SelectionScope must make treeHasSelectionScope true")
	}
	if hcOvOnly.win.pipeline.tree.rootNode().sub&subHasSelectionScope != 0 {
		t.Fatal("main root must not claim subHasSelectionScope when scope lives only in overlay")
	}

	// 4. Transparent host (SelectionScope(Func)) inside a non-zero scrolled ScrollView + multi-child hidden-first union:
	// verify nodeVisualUnionWindowRect, nodeVisualUnionBounds, & private focus ring quad + mask.
	ctrl := NewScrollController()
	hcTrans := newROSelHC(Div(
		Div(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Column(
					Div().ID("hidden_lead").Style(NewStyle().Width(50).Height(50).Hidden(true).Build()),
					Div().Style(NewStyle().Width(120).Height(30).Build()),
					WithID("trans_host", SelectionScope(
						Func(func(*Cx) Element {
							return Column(
								Text("line1").ID("sv_t1").Style(NewStyle().Width(120).Height(40).Build()),
								Text("line2").ID("sv_t2").Style(NewStyle().Width(120).Height(40).Build()),
							).ID("trans_body")
						}),
					)),
				),
			}).ID("trans_sv").Style(NewStyle().Width(140).Height(60).Build()),
		).Private().Style(NewStyle().Padding(10).Build()),
	).Style(NewStyle().SizeFull().Build()), 260, 160, 1, true)
	defer hcTrans.Close()

	ctrl.ScrollTo(&Cx{app: hcTrans.win.app, win: hcTrans.win}, Point{Y: 20}, ScrollOptions{})
	hcTrans.Settle()

	hostNode := roLookupNode(t, hcTrans, "trans_host")
	bodyNode := roLookupNode(t, hcTrans, "trans_body")
	hiddenLead := &RenderNode{kind: kindDiv, flags: flagHidden, bounds: Rect{X: 0, Y: 0, Width: 50, Height: 50}}
	unionWin := nodeVisualUnionWindowRect(hcTrans.win.pipeline.tree, hostNode)
	wantBodyWin := nodeWindowVisibleRect(hcTrans.win.pipeline.tree, bodyNode)
	if unionWin.Empty() || unionWin != wantBodyWin {
		t.Fatalf("transparent host union window rect = %+v, want scrolled body visible rect %+v", unionWin, wantBodyWin)
	}
	// Multi-child transparent host with hidden first child skips hidden child cleanly.
	synthHost := &RenderNode{kind: kindFunc, children: []*RenderNode{hiddenLead, bodyNode}}
	if got := nodeVisualUnionBounds(synthHost); got != bodyNode.bounds {
		t.Fatalf("multi-child transparent host union bounds = %+v, want %+v", got, bodyNode.bounds)
	}
	if gotWin := nodeVisualUnionWindowRect(hcTrans.win.pipeline.tree, synthHost); gotWin != wantBodyWin {
		t.Fatalf("multi-child transparent host union window rect = %+v, want %+v", gotWin, wantBodyWin)
	}

	// Programmatically focus transparent host (focusVisible=true) and verify:
	// 1. unredacted scene contains the focus ring quad;
	// 2. redacted scene removes all unmasked focus ring quads and replaces with opaque black redaction mask quads.
	hcTrans.Focus(uint64(hostNode.id))
	hcTrans.Settle()
	sc := hcTrans.win.pipeline.render.presentedScene()
	red := sc.Redacted()
	if red == nil || !sc.HasRedaction() {
		t.Fatal("expected redacted scene for private transparent host")
	}
	foundRing := false
	for _, q := range sc.Quads {
		if q.BorderWidth == focusRingWidth && q.Bounds.W >= bodyNode.bounds.Width {
			foundRing = true
			break
		}
	}
	if !foundRing {
		t.Fatal("expected transparent host focus ring quad in presented scene")
	}
	foundRedactedMask := false
	for _, q := range red.Quads {
		if q.BorderWidth == focusRingWidth {
			t.Fatalf("redacted scene leaked unmasked focus ring quad: %+v", q)
		}
		if q.Fill == (scene.Color{R: 0, G: 0, B: 0, A: 1}) && q.Bounds.W >= bodyNode.bounds.Width {
			foundRedactedMask = true
		}
	}
	if !foundRedactedMask {
		t.Fatalf("redacted scene missing opaque black mask covering private transparent host: %+v", red.Quads)
	}
}

// T03: Focus isolation across RovingGroup, Overlay/Fault close, 3-path Tab cursor, lost-focus recovery, and semActFocusEligible.
func TestReadOnlySelectionFocusRovingOverlayFaultAndAXIsolation(t *testing.T) {
	// 1. RovingGroup ignores SelectionScope; recordRovingFocus does not record read-only scope.
	hcRov := newROSelHC(
		RovingGroup(RovingOptions{Orientation: RovingHorizontal},
			Row(
				Div(Text("R1")).ID("r1").Focusable(true).Style(NewStyle().Width(40).Height(24).Build()),
				SelectionScope(Div(Text("Mid")).ID("r_mid").Style(NewStyle().Width(40).Height(24).Build())),
				Div(Text("R2")).ID("r2").Focusable(true).Style(NewStyle().Width(40).Height(24).Build()),
			),
		),
		300, 120, 1, true,
	)
	defer hcRov.Close()
	r1 := roLookupNode(t, hcRov, "r1")
	rMid := roLookupNode(t, hcRov, "r_mid")
	r2 := roLookupNode(t, hcRov, "r2")

	// Focus r1 then ArrowRight -> must jump directly to r2, skipping r_mid.
	hcRov.Focus(uint64(r1.id))
	hcRov.Settle()
	roSendKey(hcRov, KeyRight, ModifierNone, false)
	hcRov.Settle()
	if hcRov.FocusedNode() != uint64(r2.id) {
		t.Fatalf("RovingGroup ArrowRight = %d, want r2 (%d), skipping r_mid (%d)", hcRov.FocusedNode(), r2.id, rMid.id)
	}
	// Focusing r_mid must not overwrite RovingGroup.lastFocused with non-tab-stop r_mid.
	hcRov.Focus(uint64(rMid.id))
	hcRov.Settle()
	rovingNode := r1.parentPtr
	if rovingNode == nil || rovingNode.cold == nil || rovingNode.cold.roving == nil {
		t.Fatalf("expected rovingNode with cold.roving on r1.parentPtr, got %+v", rovingNode)
	}
	if rovingNode.cold.roving.lastFocused != r2.id {
		t.Fatalf("recordRovingFocus lastFocused = %d, want r2 (%d) (not r_mid %d)",
			rovingNode.cold.roving.lastFocused, r2.id, rMid.id)
	}

	// 2. firstOverlayDescendantFocusTarget(tabStopOnly=true) prefers real controls & fault close over read-only scope;
	// pure read-only overlay falls back to tabStopOnly=false.
	hcOv := newROSelHC(
		Column(
			Div(Text("Main")).ID("main_btn").Focusable(true),
			Overlay(OverlaySpec{
				Position:    &Point{X: 10, Y: 10},
				FocusOnOpen: true,
				Content: func(*Cx) Element {
					return SelectionScope(Column(
						Text("Read-only intro"),
						Div(Text("DeepAction")).ID("deep_btn").Focusable(true),
					).ID("ov_scope_with_btn"))
				},
			}),
		),
		300, 200, 1, true,
	)
	deepBtn := roLookupNode(t, hcOv, "deep_btn")
	if hcOv.FocusedNode() != uint64(deepBtn.id) {
		t.Fatalf("FocusOnOpen with nested Focusable inside SelectionScope focused %d, want deep_btn (%d)", hcOv.FocusedNode(), deepBtn.id)
	}
	hcOv.Close()

	// Pure read-only Overlay without Focusable descendants falls back to SelectionScope (tabStopOnly=false).
	hcOvPure := newROSelHC(
		Column(
			Div(Text("Main")).ID("main_btn").Focusable(true),
			Overlay(OverlaySpec{
				Position:    &Point{X: 10, Y: 10},
				FocusOnOpen: true,
				Content: func(*Cx) Element {
					return SelectionScope(Column(Text("Only read-only")).ID("ov_pure_scope"))
				},
			}),
		),
		300, 200, 1, true,
	)
	pureScope := roLookupNode(t, hcOvPure, "ov_pure_scope")
	if hcOvPure.FocusedNode() != uint64(pureScope.id) {
		t.Fatalf("FocusOnOpen on pure read-only overlay focused %d, want ov_pure_scope (%d)", hcOvPure.FocusedNode(), pureScope.id)
	}
	hcOvPure.Close()

	// Fault modal overlay (Topology A: failed ErrorBoundary inside Modal content) containing only
	// a non-tab-stop SelectionScope must synthesize the fault escape close button and prefer it.
	hcFault := newROSelHC(
		Column(
			Div(Text("Main")).ID("main_btn").Focusable(true),
			Overlay(OverlaySpec{
				Modal:       true,
				FocusOnOpen: true,
				Position:    &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { panic("trigger-fault-modal") },
						func(error, func()) Element {
							return SelectionScope(Column(Text("Fault modal without real controls")).ID("fault_scope"))
						},
					)
				},
			}),
		),
		300, 200, 1, true,
	)
	faultOv := hcFault.win.pipeline.tree.arena.resolve(hcFault.win.pipeline.tree.overlays[0])
	faultClose := overlayFaultCloseChild(faultOv)
	if faultClose == nil {
		t.Fatal("fault modal overlay containing only non-tab-stop SelectionScope must synthesize fault close button")
	}
	if first := firstOverlayFocusTarget(hcFault.win.pipeline.tree, faultOv, nil); first != faultClose.id {
		t.Fatalf("firstOverlayFocusTarget on fault modal = %d, want faultClose (%d)", first, faultClose.id)
	}
	hcFault.Close()

	// 3. 3-path Tab cursor: plain / overlayTabPlan / Modal, matchedIdx, insertIdx, and double -1 fallback.
	showPop := NewState(false)
	showModal := NewState(false)
	var trigRef Ref
	hcTab := newROSelHC(Func(func(cx *Cx) Element {
		return Column(
			Div(Text("A")).ID("tab_a").Focusable(true),
			SelectionScope(Div(Text("S")).ID("tab_s")),
			Div(Text("B")).ID("tab_b").Focusable(true).Ref(&trigRef),
			When(showPop.Get(cx), Overlay(OverlaySpec{
				Position:   &Point{X: 10, Y: 80},
				TriggerRef: &trigRef,
				Content: func(*Cx) Element {
					return Column(
						SelectionScope(Div(Text("PopS")).ID("pop_s")),
						Div(Text("PopBtn")).ID("pop_btn").Focusable(true),
					)
				},
			})),
			When(showModal.Get(cx), Overlay(OverlaySpec{
				Modal:    true,
				Position: &Point{X: 10, Y: 120},
				Content: func(*Cx) Element {
					return Column(
						Div(Text("M1")).ID("m1").Focusable(true),
						SelectionScope(Div(Text("MS")).ID("m_s")),
						Div(Text("M2")).ID("m2").Focusable(true),
					)
				},
			})),
		)
	}), 320, 240, 1, true)
	defer hcTab.Close()

	tabA := roLookupNode(t, hcTab, "tab_a")
	tabS := roLookupNode(t, hcTab, "tab_s")
	tabB := roLookupNode(t, hcTab, "tab_b")

	// Plain path: matchedIdx A -> B -> A.
	hcTab.Focus(uint64(tabA.id))
	hcTab.Settle()
	roSendKey(hcTab, KeyTab, ModifierNone, false)
	hcTab.Settle()
	if hcTab.FocusedNode() != uint64(tabB.id) {
		t.Fatalf("Tab from A focused %d, want B (%d)", hcTab.FocusedNode(), tabB.id)
	}
	// Plain path: insertIdx from non-tab-stop S -> Tab to B, Shift+Tab to A.
	hcTab.Focus(uint64(tabS.id))
	hcTab.Settle()
	roSendKey(hcTab, KeyTab, ModifierNone, false)
	hcTab.Settle()
	if hcTab.FocusedNode() != uint64(tabB.id) {
		t.Fatalf("Tab from non-tab-stop S focused %d, want B (%d)", hcTab.FocusedNode(), tabB.id)
	}
	hcTab.Focus(uint64(tabS.id))
	hcTab.Settle()
	roSendKey(hcTab, KeyTab, ModifierShift, false)
	hcTab.Settle()
	if hcTab.FocusedNode() != uint64(tabA.id) {
		t.Fatalf("Shift+Tab from non-tab-stop S focused %d, want A (%d)", hcTab.FocusedNode(), tabA.id)
	}
	// Double -1 fallback when no focus (or unmapped cursorID): Tab -> first (A), Shift+Tab -> last (B).
	hcTab.Blur()
	hcTab.Settle()
	roSendKey(hcTab, KeyTab, ModifierNone, false)
	hcTab.Settle()
	if hcTab.FocusedNode() != uint64(tabA.id) {
		t.Fatalf("Tab with no focus focused %d, want first A (%d)", hcTab.FocusedNode(), tabA.id)
	}
	hcTab.Blur()
	hcTab.Settle()
	roSendKey(hcTab, KeyTab, ModifierShift, false)
	hcTab.Settle()
	if hcTab.FocusedNode() != uint64(tabB.id) {
		t.Fatalf("Shift+Tab with no focus focused %d, want last B (%d)", hcTab.FocusedNode(), tabB.id)
	}

	// overlayTabPlan path: focus PopS inside anchored non-modal overlay -> Tab reaches PopBtn.
	showPop.Set(true)
	hcTab.Settle()
	popS := roLookupNode(t, hcTab, "pop_s")
	popBtn := roLookupNode(t, hcTab, "pop_btn")
	hcTab.Focus(uint64(popS.id))
	hcTab.Settle()
	roSendKey(hcTab, KeyTab, ModifierNone, false)
	hcTab.Settle()
	if hcTab.FocusedNode() != uint64(popBtn.id) {
		t.Fatalf("overlayTabPlan Tab from pop_s focused %d, want pop_btn (%d)", hcTab.FocusedNode(), popBtn.id)
	}
	showPop.Set(false)
	hcTab.Settle()

	// Modal path: focus M_S -> Tab to M2, Shift+Tab to M1.
	showModal.Set(true)
	hcTab.Settle()
	m1 := roLookupNode(t, hcTab, "m1")
	mS := roLookupNode(t, hcTab, "m_s")
	m2 := roLookupNode(t, hcTab, "m2")
	hcTab.Focus(uint64(mS.id))
	hcTab.Settle()
	roSendKey(hcTab, KeyTab, ModifierNone, false)
	hcTab.Settle()
	if hcTab.FocusedNode() != uint64(m2.id) {
		t.Fatalf("modal Tab from m_s focused %d, want m2 (%d)", hcTab.FocusedNode(), m2.id)
	}
	hcTab.Focus(uint64(mS.id))
	hcTab.Settle()
	roSendKey(hcTab, KeyTab, ModifierShift, false)
	hcTab.Settle()
	if hcTab.FocusedNode() != uint64(m1.id) {
		t.Fatalf("modal Shift+Tab from m_s focused %d, want m1 (%d)", hcTab.FocusedNode(), m1.id)
	}
	showModal.Set(false)
	hcTab.Settle()

	// 4. recoverSequentialNeighborAt exact truth table for [A, B, C] at 4 insertion slots -> [A, B, C, C].
	A, B, C := NodeID(11), NodeID(22), NodeID(33)
	prev := []NodeID{A, B, C}
	cur := []NodeID{A, B, C}
	wantByInsert := []NodeID{A, B, C, C}
	for idx, want := range wantByInsert {
		if got := recoverSequentialNeighborAt(prev, cur, NodeID(999), idx); got != want {
			t.Fatalf("recoverSequentialNeighborAt([A,B,C], insertIdx=%d) = %d, want %d", idx, got, want)
		}
	}

	// Live lost-focus recovery for main tree, Overlay, and RovingGroup when a focused SelectionScope unmounts.
	showLostScope := NewState(true)
	hcLost := newROSelHC(Func(func(cx *Cx) Element {
		return Column(
			Div(Text("L1")).ID("l1").Focusable(true),
			When(showLostScope.Get(cx), SelectionScope(Div(Text("LostS")).ID("lost_s"))),
			Div(Text("L2")).ID("l2").Focusable(true),
		)
	}), 240, 120, 1, true)
	defer hcLost.Close()
	lostS := roLookupNode(t, hcLost, "lost_s")
	l2 := roLookupNode(t, hcLost, "l2")
	hcLost.Focus(uint64(lostS.id))
	hcLost.Settle()
	showLostScope.Set(false)
	hcLost.Settle()
	if hcLost.FocusedNode() != uint64(l2.id) {
		t.Fatalf("lost non-tab-stop scope recovery focused %d, want next neighbor l2 (%d)", hcLost.FocusedNode(), l2.id)
	}

	// 5. semActFocusEligible: bit2-only, bit9-only, and bit2|bit9 all export single "focus";
	// bit9-only leaves AXTree axHash unchanged.
	hcAX := newROSelHC(
		Column(
			Div(Text("OnlyBit2")).ID("only_b2").Focusable(true),
			SelectionScope(Div(Text("OnlyBit9")).ID("only_b9")),
			SelectionScope(Div(Text("BothBits")).ID("both_b2_b9").Focusable(true)),
		),
		300, 200, 1, true,
	)
	defer hcAX.Close()
	_ = hcAX.win.pipeline.tree.ensureAXExported()
	st := roSemTree(hcAX)
	for _, id := range []string{"only_b2", "only_b9", "both_b2_b9"} {
		sn, ok := st.Find(id)
		if !ok {
			t.Fatalf("semantic node %q missing", id)
		}
		acts := sn.Actions()
		focusCount := 0
		for a := range acts {
			if a == "focus" {
				focusCount++
			}
		}
		if focusCount != 1 {
			t.Fatalf("node %q Actions()=%v, want exactly 1 \"focus\"", id, acts)
		}
	}
	// Compare AX export hash of identical plain Div vs SelectionScope(Div) (pure bit9 must not change axHash).
	hcAXPlain := newROSelHC(Div(Text("Same")).ID("ax_same"), 200, 100, 1, true)
	defer hcAXPlain.Close()
	_ = hcAXPlain.win.pipeline.tree.ensureAXExported()
	hcAXScoped := newROSelHC(SelectionScope(Div(Text("Same")).ID("ax_same")), 200, 100, 1, true)
	defer hcAXScoped.Close()
	_ = hcAXScoped.win.pipeline.tree.ensureAXExported()
	if hcAXPlain.win.pipeline.tree.sem.axHash != hcAXScoped.win.pipeline.tree.sem.axHash {
		t.Fatalf("pure bit9 changed axHash: plain=%d scoped=%d",
			hcAXPlain.win.pipeline.tree.sem.axHash, hcAXScoped.win.pipeline.tree.sem.axHash)
	}
}

// T04: Frame transaction focus prediction, 2-frame settle, 4a fallback topology restart, empty root, shallow clone, and waiters.
func TestReadOnlySelectionFrameTxFocusPredictionRestartAndWaiters(t *testing.T) {
	// 1. Same-frame mutual exclusion zero split-brain across 3 entry points:
	// (a) Cx.Focus(editable), (b) newly mounted EditableText().Ref(r)+r.Focus(cx), (c) Overlay FocusOnOpen(editable).
	mode := NewState(0)
	edExistState := NewTextFieldState("edit exist")
	edNewState := NewTextFieldState("edit new")
	edOvState := NewTextFieldState("edit ov")
	var edNewRef Ref
	var scopeRef Ref
	var trigger func(*Cx)
	hc := newROSelHC(Func(func(cx *Cx) Element {
		m := mode.Get(cx)
		return Column(
			SelectionScope(Column(
				Text("Alpha beta gamma").ID("t1").Style(NewStyle().Height(22).Build()),
			).ID("scope").Ref(&scopeRef)),
			EditableText(EditableTextSpec{State: edExistState}).ID("ed_exist").Style(NewStyle().Width(140).Height(26).Build()),
			Div(Text("OtherBtn")).ID("other_btn").Focusable(true).Style(NewStyle().Height(22).Build()),
			Div(Text("Run")).ID("run_btn").Focusable(true).OnClick(func(cx *Cx) {
				if trigger != nil {
					trigger(cx)
				}
			}),
			When(m == 1, EditableText(EditableTextSpec{State: edNewState}).ID("ed_new").Ref(&edNewRef).Style(NewStyle().Width(140).Height(26).Build())),
			When(m == 2, Overlay(OverlaySpec{
				FocusOnOpen: true,
				Position:    &Point{X: 10, Y: 100},
				Content: func(*Cx) Element {
					return EditableText(EditableTextSpec{State: edOvState}).ID("ed_ov").Style(NewStyle().Width(140).Height(26).Build())
				},
			})),
		)
	}), 360, 260, 1, true)
	defer hc.Close()

	checkClearedSingleFrame := func(label string) {
		t.Helper()
		hc.Frame()
		if hc.win.textSel.active {
			t.Fatalf("%s: w.textSel.active still true after single Frame()", label)
		}
		if _, ok := roSemTree(hc).TextSelection(); ok {
			t.Fatalf("%s: SemanticTree.TextSelection still active after single Frame()", label)
		}
		if _, ok := roSemTree(hc).Redacted().TextSelection(); ok {
			t.Fatalf("%s: Redacted.TextSelection still active after single Frame()", label)
		}
		for _, sess := range hc.win.input.pointers {
			if sess.capture.isReadOnlySelection() {
				t.Fatalf("%s: read-only selection capture leaked after clearing", label)
			}
		}
	}

	// (a) Cx.Focus(existing editable) while read-only drag capture is also active.
	t1 := roLookupNode(t, hc, "t1")
	roSendMouseDown(hc, Point{X: t1.bounds.X + 4, Y: t1.bounds.Y + 8}, ModifierNone, 1)
	roSendMouseMove(hc, Point{X: t1.bounds.X + 50, Y: t1.bounds.Y + 8}, PointerButtonsPrimary)
	hc.Frame()
	if !hc.win.textSel.active {
		t.Fatal("expected active selection from drag before focusing editable")
	}
	edExist := roLookupNode(t, hc, "ed_exist")
	hc.Focus(uint64(edExist.id))
	checkClearedSingleFrame("Cx.Focus(editable)")

	// (b) Same-frame newly mounted EditableText().Ref(&edNewRef) + edNewRef.Focus(cx).
	hc.Run(func(any) {
		cx := &Cx{app: hc.win.app, win: hc.win}
		scopeRef.SelectAllText(cx)
	})
	hc.Settle()
	hc.Run(func(any) {
		mode.Set(1)
		edNewRef.Focus(&Cx{app: hc.win.app, win: hc.win})
	})
	checkClearedSingleFrame("same-frame new EditableText().Ref + r.Focus")
	mode.Set(0)
	hc.Settle()

	// (c) Overlay FocusOnOpen(editable).
	hc.Run(func(any) {
		scopeRef.SelectAllText(&Cx{app: hc.win.app, win: hc.win})
	})
	hc.Settle()
	mode.Set(2)
	checkClearedSingleFrame("Overlay FocusOnOpen(editable)")
	mode.Set(0)
	hc.Settle()

	// 2. Cx.Focus(otherBtn) obeys ADR-100 §12 Q7 2-frame settle:
	// Frame 1 keeps old committed focus for paintActive & semFlagFocused; Frame 2 switches both together.
	scopeNode := roLookupNode(t, hc, "scope")
	otherBtn := roLookupNode(t, hc, "other_btn")
	hc.Focus(uint64(scopeNode.id))
	hc.Settle()
	hc.Run(func(any) {
		scopeRef.SelectAllText(&Cx{app: hc.win.app, win: hc.win})
	})
	hc.Settle()
	if !hc.win.pipeline.resolveIdleMainTextSelection().paintActive {
		t.Fatal("expected paintActive=true while scope focused")
	}
	hc.Focus(uint64(otherBtn.id))
	// Frame 1: committed focus during paint/semantics was scopeNode; settleFocusOnCommit updates to otherBtn and marks visualStale.
	hc.Frame()
	if sn, ok := roSemTree(hc).Find("scope"); !ok || !sn.Focused() {
		t.Fatalf("Frame 1 semantic focus must still match committed focus (scope): ok=%v focused=%v", ok, sn.Focused())
	}
	if !hc.win.pipeline.render.visualStale {
		t.Fatal("Frame 1 focus settlement with active selection must mark visualStale=true for Frame 2")
	}
	// Frame 2: converged to otherBtn focused & paintActive=false.
	hc.Frame()
	if sn, ok := roSemTree(hc).Find("other_btn"); !ok || !sn.Focused() {
		t.Fatalf("Frame 2 semantic focus must converge to other_btn: ok=%v focused=%v", ok, sn.Focused())
	}
	if hc.win.pipeline.resolveIdleMainTextSelection().paintActive {
		t.Fatal("Frame 2 must report paintActive=false after focus moved to otherBtn")
	}

	// 3. cloneSemanticTreeForSelection shares semNode pointers (0 AX rebuild) and clones exported Segments.
	_ = hc.win.pipeline.tree.ensureAXExported()
	stBefore := roSemTree(hc)
	t1Before, _ := stBefore.Find("t1")
	hc.Run(func(any) {
		cx := &Cx{app: hc.win.app, win: hc.win}
		scopeRef.SetReadOnlyTextSelection(cx,
			TextSelectionBoundary{NodeID: t1.id, Offset: 0},
			TextSelectionBoundary{NodeID: t1.id, Offset: 5},
		)
	})
	hc.Frame()
	stAfter := roSemTree(hc)
	if stAfter == stBefore {
		t.Fatal("selection-only change must publish a new *SemanticTree")
	}
	t1After, _ := stAfter.Find("t1")
	if t1Before.n != t1After.n {
		t.Fatal("cloneSemanticTreeForSelection must share unchanged semNode pointers")
	}
	snap1, ok := stAfter.TextSelection()
	if !ok || len(snap1.Segments) != 1 || snap1.Segments[0].Text != "Alpha" {
		t.Fatalf("unexpected selection snapshot: %+v ok=%v", snap1, ok)
	}
	snap1.Segments[0].Text = "TAMPERED"
	snap2, _ := stAfter.TextSelection()
	if snap2.Segments[0].Text != "Alpha" {
		t.Fatal("SemanticTree.TextSelection must clone Segments slice")
	}

	// 4. 4a fallback topology restart: paint panic inside ErrorBoundary replaces B with C and clears stale selection.
	failPaint := false
	hc4a := newROSelHC(Func(func(*Cx) Element {
		return SelectionScope(
			Column(
				Text("Head").ID("fb_head"),
				ErrorBoundary(
					func(*Cx) Element {
						return Div(Text("FragileB").ID("fb_b")).ID("fb_box")
					},
					func(error, func()) Element {
						return Div(Text("SafeC").ID("fb_c"))
					},
				),
			).ID("fb_scope"),
		)
	}), 300, 160, 1, false)
	defer hc4a.Close()
	fbScope := roLookupNode(t, hc4a, "fb_scope")
	fbB := roLookupNode(t, hc4a, "fb_b")
	fbBox := roLookupNode(t, hc4a, "fb_box")
	hc4a.Run(func(any) {
		(&Cx{app: hc4a.win.app, win: hc4a.win}).SetReadOnlyTextSelection(fbScope.id,
			TextSelectionBoundary{NodeID: fbB.id, Offset: 0},
			TextSelectionBoundary{NodeID: fbB.id, Offset: 5},
		)
	})
	hc4a.Settle()
	hc4a.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if failPaint && n.id == fbBox.id {
			panic("boom-in-paint")
		}
	}
	failPaint = true
	hc4a.win.pipeline.tree.markDirty(fbBox, dirtyPaint)
	hc4a.Frame()
	if hc4a.win.textSel.active {
		t.Fatal("selection referencing replaced node B must clear after 4a fallback restart")
	}
	hc4a.win.pipeline.tree.beforePaintNode = nil
	if err := hc4a.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after 4a fallback failed: %v", err)
	}

	// 5. Empty root clears w.textSel and resets lastPaintedSelSig = 0.
	showRoot := NewState(true)
	hcEmpty := newROSelHC(Func(func(cx *Cx) Element {
		if !showRoot.Get(cx) {
			return nil
		}
		return SelectionScope(Column(Text("Ephemeral").ID("eph_t")).ID("eph_s"))
	}), 240, 120, 1, true)
	defer hcEmpty.Close()
	ephS := roLookupNode(t, hcEmpty, "eph_s")
	hcEmpty.Run(func(any) {
		(&Cx{app: hcEmpty.win.app, win: hcEmpty.win}).SelectAllText(ephS.id)
	})
	hcEmpty.Settle()
	if hcEmpty.win.pipeline.lastPaintedSelSig == 0 {
		t.Fatal("expected non-zero lastPaintedSelSig when selection is painted")
	}
	showRoot.Set(false)
	hcEmpty.Frame()
	if hcEmpty.win.textSel.active || hcEmpty.win.pipeline.lastPaintedSelSig != 0 {
		t.Fatalf("empty root must clear selection and lastPaintedSelSig: active=%v sig=%d",
			hcEmpty.win.textSel.active, hcEmpty.win.pipeline.lastPaintedSelSig)
	}

	// 6. Out-of-batch waiters: runSyncFrame notifies on selection publish; runFrameWithTimerBudget skipPaint does 0 spurious wakes.
	hcWait := newROSelHC(SelectionScope(Column(Text("Waiter text").ID("w_t")).ID("w_s")), 240, 100, 1, true)
	defer hcWait.Close()
	waiterHook := &oracleTestWaiterHook{}
	detachWaiter, err := corebridge.AppBridge(hcWait.win.app).AttachAgentHook(waiterHook)
	if err != nil {
		t.Fatalf("AttachAgentHook: %v", err)
	}
	defer detachWaiter()
	wS := roLookupNode(t, hcWait, "w_s")
	resolvesBefore := waiterHook.resolves
	hcWait.win.selectAllTextProgrammatic(wS.id)
	hcWait.Frame() // runSyncFrame publishes selection -> notifies waiter
	if waiterHook.resolves <= resolvesBefore {
		t.Fatal("runSyncFrame failed to notify resolveWaiters after selection publishSeq bump")
	}
	// Hidden window skipPaint with no selection/tree changes must cause 0 spurious wakes in runFrameWithTimerBudget.
	hcWait.win.hide()
	hcWait.Settle()
	resolvesBefore = waiterHook.resolves
	hcWait.win.pipeline.runFrameWithTimerBudget(nil, false)
	if waiterHook.resolves != resolvesBefore {
		t.Fatalf("runFrameWithTimerBudget skipPaint caused %d spurious waiter wakes, want 0", waiterHook.resolves-resolvesBefore)
	}
}

// T05: 4-path Oracle (normal frame, skipPaint, runIdleOracleCheck, VerifyIncremental) with AX on/off,
// empty-root transitions, mainID != refID, skipPaint unmount preSelUnmappable, verify=false commit, and broken candidate.
func TestReadOnlySelectionOracleFourPathsAndBrokenCandidate(t *testing.T) {
	for _, axOn := range []bool{false, true} {
		name := "ax_off"
		if axOn {
			name = "ax_on"
		}
		t.Run(name, func(t *testing.T) {
			phase := NewState(0) // 0=normal, 1=empty, 2=rebuilt (shifts mainID != refID), 3=unmount scopeA
			hc := newTestCore(t, Func(func(cx *Cx) Element {
				p := phase.Get(cx)
				if p == 1 {
					return nil
				}
				if p == 3 {
					return Column(Text("Fallback only").ID("only_txt"))
				}
				var extra Element
				if p == 2 {
					extra = Div(Text("Filler1"), Text("Filler2"), Text("Filler3"))
				}
				return Column(
					extra,
					SelectionScope(Column(
						Text("Oracle line one").ID("o1"),
						Text("Oracle line two").ID("o2"),
					).ID("o_scope")),
				)
			}), withSize(320, 200), withVerifyIncremental(true))
			defer hc.Close()
			assertInFrameVerifyClean(t, hc)

			if axOn {
				_ = hc.win.pipeline.tree.ensureAXExported()
			}
			// Path 4: VerifyIncremental on first frame.
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("first frame VerifyIncremental: %v", err)
			}

			// Select and exercise normal frame + runIdleOracleCheck + VerifyIncremental.
			oScope := roLookupNode(t, hc, "o_scope")
			hc.Run(func(any) {
				(&Cx{app: hc.win.app, win: hc.win}).SelectAllText(oScope.id)
			})
			hc.Frame()
			// Path 3: runIdleOracleCheck via Advance with no visual changes.
			hc.Advance(100 * time.Millisecond)
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("active selection VerifyIncremental: %v", err)
			}

			// Non-empty -> empty root -> idle VerifyIncremental -> non-empty (forces mainID != refID).
			phase.Set(1)
			hc.Frame()
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("empty root idle VerifyIncremental: %v", err)
			}
			phase.Set(2)
			hc.Frame()
			oScope2 := roLookupNode(t, hc, "o_scope")
			hc.Run(func(any) {
				(&Cx{app: hc.win.app, win: hc.win}).SelectAllText(oScope2.id)
			})
			hc.Frame()
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("rebuilt mainID!=refID VerifyIncremental: %v", err)
			}

			// Path 2: skipPaint unmount of scope A while hidden, then show & paint next frame (preSelUnmappable = zero false positives).
			hc.win.hide()
			phase.Set(3)
			hc.Frame() // skipPaint frame unmounts scope A while pre-frame selection existed
			hc.win.show()
			hc.Frame() // painted frame after unmapped pre-selection
			if hc.win.textSel.active {
				t.Fatal("selection must be cleared after scope A unmounted during skipPaint")
			}
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("post-skipPaint-unmount VerifyIncremental: %v", err)
			}
		})
	}

	// Verify=false: commitTextSelectionAfterOracle still runs outside `if verify` in both runSyncFrame and runFrameWithTimerBudget.
	showScope := NewState(true)
	hcNoVer := newROSelHC(Func(func(cx *Cx) Element {
		if !showScope.Get(cx) {
			return Div(Text("Gone"))
		}
		return SelectionScope(Column(Text("Alive").ID("nv_t")).ID("nv_s"))
	}), 240, 120, 1, false)
	defer hcNoVer.Close()
	nvS := roLookupNode(t, hcNoVer, "nv_s")
	hcNoVer.Run(func(any) {
		(&Cx{app: hcNoVer.win.app, win: hcNoVer.win}).SelectAllText(nvS.id)
	})
	hcNoVer.Frame()
	if !hcNoVer.win.textSel.active {
		t.Fatal("expected active selection with verify=false")
	}
	showScope.Set(false)
	hcNoVer.Frame()
	if hcNoVer.win.textSel.active {
		t.Fatal("verify=false runSyncFrame failed to commit cleared selection")
	}
	// Repeat via runFrameWithTimerBudget.
	showScope.Set(true)
	hcNoVer.Frame()
	nvS2 := roLookupNode(t, hcNoVer, "nv_s")
	hcNoVer.Run(func(any) {
		(&Cx{app: hcNoVer.win.app, win: hcNoVer.win}).SelectAllText(nvS2.id)
	})
	hcNoVer.Frame()
	showScope.Set(false)
	hcNoVer.win.pipeline.runFrameWithTimerBudget(nil, false)
	if hcNoVer.win.textSel.active {
		t.Fatal("verify=false runFrameWithTimerBudget failed to commit cleared selection")
	}

	// Broken candidate must be detected as a mismatch by compareResolvedTextSelection and compareSemanticExportsWithIdle.
	hcBroken := newROSelHC(SelectionScope(Column(Text("Check").ID("bk_t")).ID("bk_s")), 240, 120, 1, true)
	defer hcBroken.Close()
	bkS := roLookupNode(t, hcBroken, "bk_s")
	bkT := roLookupNode(t, hcBroken, "bk_t")
	hcBroken.Run(func(any) {
		(&Cx{app: hcBroken.win.app, win: hcBroken.win}).SelectAllText(bkS.id)
	})
	hcBroken.Settle()
	good := hcBroken.win.pipeline.resolveIdleMainTextSelection()
	bad := *good
	bad.plainText = "CORRUPTED"
	idMap := map[NodeID]NodeID{bkS.id: bkS.id, bkT.id: bkT.id}
	if err := compareResolvedTextSelection(good, &bad, idMap); err == nil {
		t.Fatal("compareResolvedTextSelection failed to detect corrupted plainText candidate")
	}
	badEvolved := *good
	badEvolved.evolvedBaseline = !good.evolvedBaseline
	if err := compareResolvedTextSelection(good, &badEvolved, idMap); err == nil {
		t.Fatal("compareResolvedTextSelection failed to detect evolvedBaseline mismatch")
	}
	// Verify compareSemanticExportsWithIdle rejects a tampered semantic text selection snapshot.
	refPipe := &framePipeline{tree: clonePreFrameTree(hcBroken.win.pipeline.tree)}
	refPipe.tree.sem = hcBroken.win.pipeline.tree.sem
	tamperedSel := *hcBroken.win.pipeline.tree.sem.tree.textSelection
	tamperedSel.plainText = "TAMPERED_SEM_SEL"
	refPipe.tree.sem.tree = cloneSemanticTreeForSelection(hcBroken.win.pipeline.tree.sem.tree, hcBroken.win.pipeline.tree.sem.rev, hcBroken.win.pipeline.tree.sem.tree.needsRedaction, &tamperedSel)
	fullMap := make(map[NodeID]NodeID)
	var collectIDs func(*RenderNode)
	collectIDs = func(n *RenderNode) {
		if n == nil {
			return
		}
		fullMap[n.id] = n.id
		for _, ch := range n.children {
			collectIDs(ch)
		}
	}
	collectIDs(hcBroken.win.pipeline.tree.rootNode())
	if err := compareSemanticExportsWithIdle(hcBroken.win.pipeline, refPipe, fullMap, false); err == nil {
		t.Fatal("compareSemanticExportsWithIdle failed to detect tampered semantic textSelection")
	}
}

// T06: Multi-click separation, link 1/2/3-click, cross-frame 4px promotion, Move-consumed guard,
// cancelDownNotifiedForReadOnlyCapture, nested Text.Selectable focus redirect, macOS Ctrl+Click, EditableText clear.
func TestReadOnlySelectionMultiClickLink4pxCrossFrameAndDragArbitration(t *testing.T) {
	var btnClicks, btnDblClicks int
	var linkAClicks, linkBClicks int
	var outerClicks, outerDrags, outerDowns, outerCancels int
	edState := NewTextFieldState("editable box")
	consumeNextMove := false

	hc := newROSelHC(
		Column(
			Div(Text("RegularBtn")).ID("reg_btn").Focusable(true).
				Style(NewStyle().Width(120).Height(24).Build()).
				OnClick(func(*Cx) { btnClicks++ }).
				OnDoubleClick(func(*Cx) { btnDblClicks++ }),
			Div(
				SelectionScope(
					Column(
						Rich(
							Span("LinkA").Link(func(*Cx) { linkAClicks++ }),
							Span(" "),
							Span("LinkB").Link(func(*Cx) { linkBClicks++ }),
						).ID("links_line").Style(NewStyle().Height(24).Build()),
						Text("Hello world paragraph").ID("plain_para").Style(NewStyle().Height(24).Build()),
						Text("Nested selectable child").Selectable().ID("nested_sel").Style(NewStyle().Height(24).Build()),
					).ID("arb_scope"),
				),
			).ID("outer_wrap").
				Style(NewStyle().Width(280).Padding(4).Build()).
				OnClick(func(*Cx) { outerClicks++ }).
				OnDrag(func(*Cx, DragEvent) { outerDrags++ }).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					switch ev.Phase {
					case PointerDown:
						outerDowns++
					case PointerCancel:
						outerCancels++
					case PointerMove:
						if consumeNextMove {
							return true
						}
					}
					return false
				}),
			EditableText(EditableTextSpec{State: edState}).ID("ed_box").Style(NewStyle().Width(160).Height(26).Build()),
		),
		340, 260, 1, true,
	)
	defer hc.Close()

	// 1. Regular button OnClick / OnDoubleClick zero regression.
	regBtn := roLookupNode(t, hc, "reg_btn")
	ptBtn := roCenter(regBtn)
	roSendMouseDown(hc, ptBtn, ModifierNone, 0)
	roSendMouseUp(hc, ptBtn)
	roSendMouseDown(hc, ptBtn, ModifierNone, 0)
	roSendMouseUp(hc, ptBtn)
	hc.Settle()
	if btnClicks != 2 || btnDblClicks != 1 {
		t.Fatalf("regular button regression: clicks=%d dbl=%d, want 2/1", btnClicks, btnDblClicks)
	}

	// Locate LinkA, LinkB, plain_para, nested_sel, ed_box.
	linksNode := roLookupNode(t, hc, "links_line")
	if len(linksNode.children) < 2 {
		t.Fatalf("expected 2 link children, got %d", len(linksNode.children))
	}
	linkANode := linksNode.children[0]
	linkBNode := linksNode.children[1]
	ptA := Point{X: linksNode.bounds.X + 10, Y: linksNode.bounds.Y + 10}
	ptB := Point{X: linksNode.bounds.X + 60, Y: linksNode.bounds.Y + 10}
	// Resolve center hit coordinates for LinkA and LinkB so small drags stay inside bounds.
	var aMinX, aMaxX, bMinX, bMaxX float32
	for x := linksNode.bounds.X + 1; x < linksNode.bounds.X+linksNode.bounds.Width; x++ {
		if id, ok := hc.HitTest(x, linksNode.bounds.Y+10); ok {
			if NodeID(id) == linkANode.id {
				if aMinX == 0 {
					aMinX = x
				}
				aMaxX = x
			}
			if NodeID(id) == linkBNode.id {
				if bMinX == 0 {
					bMinX = x
				}
				bMaxX = x
			}
		}
	}
	if aMaxX > aMinX {
		ptA = Point{X: (aMinX + aMaxX) * 0.5, Y: linksNode.bounds.Y + 10}
	}
	if bMaxX > bMinX {
		ptB = Point{X: (bMinX + bMaxX) * 0.5, Y: linksNode.bounds.Y + 10}
	}

	// 2. Adjacent link A -> B rapid clicks do not cross-chain as double-click (both fire 1st-click link activation).
	hc.Advance(600 * time.Millisecond)
	roSendMouseDown(hc, ptA, ModifierNone, 0)
	roSendMouseUp(hc, ptA)
	roSendMouseDown(hc, ptB, ModifierNone, 0)
	roSendMouseUp(hc, ptB)
	hc.Settle()
	if linkAClicks != 1 || linkBClicks != 1 {
		t.Fatalf("adjacent link click chaining bug: linkA=%d linkB=%d, want 1/1", linkAClicks, linkBClicks)
	}

	// Plain text -> LinkA rapid clicks also do not cross-chain (LinkA still fires 1st click).
	plainPara := roLookupNode(t, hc, "plain_para")
	ptPlain := Point{X: plainPara.bounds.X + 12, Y: plainPara.bounds.Y + 10}
	hc.Advance(600 * time.Millisecond)
	roSendMouseDown(hc, ptPlain, ModifierNone, 0)
	roSendMouseUp(hc, ptPlain)
	roSendMouseDown(hc, ptA, ModifierNone, 0)
	roSendMouseUp(hc, ptA)
	hc.Settle()
	if linkAClicks != 2 {
		t.Fatalf("plain->link click chained unexpectedly: linkAClicks=%d, want 2", linkAClicks)
	}

	// 3. Same link 1/2/3-click: 1st activates link, 2nd selects word (no link), 3rd selects paragraph (no link).
	hc.Advance(600 * time.Millisecond)
	roSendMouseDown(hc, ptA, ModifierNone, 0)
	roSendMouseUp(hc, ptA) // 1st
	hc.Frame()
	if linkAClicks != 3 {
		t.Fatalf("same link 1st click did not fire: %d", linkAClicks)
	}
	roSendMouseDown(hc, ptA, ModifierNone, 0)
	roSendMouseUp(hc, ptA) // 2nd -> word select
	hc.Frame()
	if linkAClicks != 3 {
		t.Fatalf("same link 2nd click erroneously fired link: %d", linkAClicks)
	}
	snap2, ok2 := roSemTree(hc).TextSelection()
	if !ok2 || snap2.PlainText != "LinkA" {
		t.Fatalf("same link 2nd click selection = %q (ok=%v), want LinkA", snap2.PlainText, ok2)
	}
	roSendMouseDown(hc, ptA, ModifierNone, 0)
	roSendMouseUp(hc, ptA) // 3rd -> paragraph select
	hc.Frame()
	if linkAClicks != 3 {
		t.Fatalf("same link 3rd click erroneously fired link: %d", linkAClicks)
	}
	snap3, ok3 := roSemTree(hc).TextSelection()
	if !ok3 || snap3.PlainText != "LinkA LinkB" {
		t.Fatalf("same link 3rd click selection = %q (ok=%v), want 'LinkA LinkB'", snap3.PlainText, ok3)
	}

	// 4. Plain text cross-frame triple-click (with Frame() between clicks) selects full paragraph.
	hc.Advance(600 * time.Millisecond)
	roSendMouseDown(hc, ptPlain, ModifierNone, 0)
	roSendMouseUp(hc, ptPlain)
	hc.Frame()
	roSendMouseDown(hc, ptPlain, ModifierNone, 0)
	roSendMouseUp(hc, ptPlain)
	hc.Frame()
	snapW, okW := roSemTree(hc).TextSelection()
	if !okW || snapW.PlainText != "Hello" {
		t.Fatalf("plain cross-frame 2nd click = %q (ok=%v), want Hello", snapW.PlainText, okW)
	}
	roSendMouseDown(hc, ptPlain, ModifierNone, 0)
	roSendMouseUp(hc, ptPlain)
	hc.Frame()
	snapP, okP := roSemTree(hc).TextSelection()
	if !okP || snapP.PlainText != "Hello world paragraph" {
		t.Fatalf("plain cross-frame 3rd click = %q (ok=%v), want full paragraph", snapP.PlainText, okP)
	}

	// 5. SelectionScope wrapping Text.Selectable(): drag redirects focus to scopeID (not child) & blocks outer OnClick/OnDrag/:active.
	outerClicks, outerDrags, outerDowns, outerCancels = 0, 0, 0, 0
	nestedSel := roLookupNode(t, hc, "nested_sel")
	arbScope := roLookupNode(t, hc, "arb_scope")
	outerWrap := roLookupNode(t, hc, "outer_wrap")
	hc.Advance(600 * time.Millisecond)
	roSendMouseDown(hc, Point{X: nestedSel.bounds.X + 4, Y: nestedSel.bounds.Y + 10}, ModifierNone, 0)
	roSendMouseMove(hc, Point{X: nestedSel.bounds.X + 60, Y: nestedSel.bounds.Y + 10}, PointerButtonsPrimary)
	roSendMouseUp(hc, Point{X: nestedSel.bounds.X + 60, Y: nestedSel.bounds.Y + 10})
	hc.Settle()
	if hc.FocusedNode() != uint64(arbScope.id) {
		t.Fatalf("nested Text.Selectable drag focused %d, want arb_scope (%d)", hc.FocusedNode(), arbScope.id)
	}
	if outerClicks != 0 || outerDrags != 0 {
		t.Fatalf("outer OnClick/OnDrag leaked during read-only capture: clicks=%d drags=%d", outerClicks, outerDrags)
	}
	if outerWrap.flags&flagHasActive != 0 {
		t.Fatal("outer wrapper retained :active after read-only capture")
	}
	if outerDowns == 0 || outerCancels != outerDowns {
		t.Fatalf("downNotified cancel contract broken on direct install: downs=%d cancels=%d", outerDowns, outerCancels)
	}

	// 6. Cross-frame 4px link lock:
	// (a) distSq < 16 (dx=3, dy=2 -> 13) across Frame() activates link.
	hc.Advance(600 * time.Millisecond)
	beforeLinkA := linkAClicks
	roSendMouseDown(hc, ptA, ModifierNone, 0)
	hc.Frame()
	roSendMouseMove(hc, Point{X: ptA.X + 3, Y: ptA.Y + 2}, PointerButtonsPrimary)
	hc.Frame()
	roSendMouseUp(hc, Point{X: ptA.X + 3, Y: ptA.Y + 2})
	hc.Settle()
	if linkAClicks != beforeLinkA+1 {
		t.Fatalf("link drag distSq=13 (<16) failed to activate link: got %d want %d", linkAClicks, beforeLinkA+1)
	}

	// (b) distSq == 16 (dx=4, dy=0) promotes to read-only capture, cancels downNotified, does NOT activate link.
	hc.Advance(600 * time.Millisecond)
	outerDowns, outerCancels = 0, 0
	beforeLinkA = linkAClicks
	roSendMouseDown(hc, ptA, ModifierNone, 0)
	hc.Frame()
	roSendMouseMove(hc, Point{X: ptA.X + 4, Y: ptA.Y}, PointerButtonsPrimary)
	roSendMouseMove(hc, Point{X: ptA.X + 40, Y: ptA.Y}, PointerButtonsPrimary)
	roSendMouseUp(hc, Point{X: ptA.X + 40, Y: ptA.Y})
	hc.Settle()
	if linkAClicks != beforeLinkA {
		t.Fatalf("link drag distSq=16 erroneously activated link: %d -> %d", beforeLinkA, linkAClicks)
	}
	if outerDowns == 0 || outerCancels != outerDowns {
		t.Fatalf("downNotified cancel contract broken on 4px promotion: downs=%d cancels=%d", outerDowns, outerCancels)
	}
	if !hc.win.textSel.active {
		t.Fatal("expected active selection after 4px link drag promotion")
	}

	// (c) Move consumed by outer handler while crossing >=4px, then Up unconsumed: must NOT activate link!
	hc.Advance(600 * time.Millisecond)
	beforeLinkA = linkAClicks
	consumeNextMove = true
	roSendMouseDown(hc, ptA, ModifierNone, 0)
	roSendMouseMove(hc, Point{X: ptA.X + 10, Y: ptA.Y}, PointerButtonsPrimary)
	consumeNextMove = false
	roSendMouseUp(hc, Point{X: ptA.X + 10, Y: ptA.Y})
	hc.Settle()
	if linkAClicks != beforeLinkA {
		t.Fatalf("consumed Move past 4px must prevent Up from activating link: %d -> %d", beforeLinkA, linkAClicks)
	}

	// 7. macOS Ctrl+Click yields to context menu (no read-only capture installed).
	hc.Advance(600 * time.Millisecond)
	hc.win.clearTextSelection()
	hc.Settle()
	hc.win.input.ctrlPrimaryContextMenu = true
	roSendMouseDown(hc, ptPlain, ModifierControl, 0)
	for _, sess := range hc.win.input.pointers {
		if sess.capture.isReadOnlySelection() {
			t.Fatal("macOS Ctrl+Click must yield to context menu instead of installing read-only capture")
		}
	}
	roSendMouseUp(hc, ptPlain)
	hc.win.input.ctrlPrimaryContextMenu = false
	hc.Settle()

	// 8. Clicking EditableText immediately clears active read-only selection.
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SelectAllText(arbScope.id)
	})
	hc.Settle()
	if !hc.win.textSel.active {
		t.Fatal("expected active selection before clicking EditableText")
	}
	edBox := roLookupNode(t, hc, "ed_box")
	roSendMouseDown(hc, roCenter(edBox), ModifierNone, 0)
	if hc.win.textSel.active {
		t.Fatal("clicking EditableText must clear active read-only selection immediately")
	}
	roSendMouseUp(hc, roCenter(edBox))
	hc.Settle()
}

// T07: Every clearSessionCapture exit reason, capturePointer non-overwrite & pending link cleanup,
// secondary button non-interference, multi-pointer T1/T2 conflict, panic retention, and Escape/Clear capture cleanup.
func TestReadOnlySelectionEveryCaptureExitMultiPointerAndPanicRetention(t *testing.T) {
	showScope := NewState(true)
	showConsumeOv := NewState(false)
	var linkClicks int
	var outerDowns, outerCancels int
	panicOnMove := false

	var hc *headlessCore
	hc = newROSelHC(Func(func(cx *Cx) Element {
		return Column(
			When(showScope.Get(cx),
				Div(
					SelectionScope(Column(
						Rich(Span("CapLink").Link(func(*Cx) { linkClicks++ })).ID("cap_link").Style(NewStyle().Height(24).Build()),
						Text("Capture body text here").ID("cap_txt").Style(NewStyle().Height(24).Build()),
					).ID("cap_scope")),
				).ID("cap_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						outerDowns++
					}
					if ev.Phase == PointerCancel {
						outerCancels++
					}
					if ev.Phase == PointerMove && panicOnMove {
						panic("move-panic-test")
					}
					return false
				}),
			),
			Div(Text("ExplicitBox")).ID("exp_box").Style(NewStyle().Width(100).Height(24).Build()).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						cx.CapturePointer(roLookupNode(t, hc, "exp_box").id, ev.PointerID, nil)
						return true
					}
					if ev.Phase == PointerMove && panicOnMove {
						panic("explicit-move-panic")
					}
					return false
				}),
			When(showConsumeOv.Get(cx), Overlay(OverlaySpec{
				Position:              &Point{X: 200, Y: 10},
				DismissOnOutsideClick: true,
				ConsumeOutsideClick:   true,
				OnDismiss:             func(*Cx) { showConsumeOv.Set(false) },
				Content: func(*Cx) Element {
					return Div(Text("Pop")).Style(NewStyle().Width(60).Height(30).Build())
				},
			})),
		)
	}), 340, 220, 1, true)
	defer hc.Close()

	capTxt := roLookupNode(t, hc, "cap_txt")
	capLink := roLookupNode(t, hc, "cap_link")
	ptTxt := Point{X: capTxt.bounds.X + 8, Y: capTxt.bounds.Y + 10}
	ptLink := Point{X: capLink.bounds.X + 8, Y: capLink.bounds.Y + 10}

	hasROCapture := func() bool {
		for _, s := range hc.win.input.pointers {
			if s.capture.isReadOnlySelection() {
				return true
			}
		}
		return false
	}

	// Reason 1: captureClearUp.
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	if !hasROCapture() {
		t.Fatal("expected read-only capture on Down")
	}
	roSendMouseMove(hc, Point{X: ptTxt.X + 40, Y: ptTxt.Y}, PointerButtonsPrimary)
	roSendMouseUp(hc, Point{X: ptTxt.X + 40, Y: ptTxt.Y})
	if hasROCapture() {
		t.Fatal("captureClearUp failed to clear read-only capture")
	}

	// Reason 2: captureClearConsumedOutsideUp via genuine consumedOutsideButtons -> handleConsumedOutsideUp.
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	showConsumeOv.Set(true)
	hc.Settle()
	// Re-pressing Primary outside the ConsumeOutsideClick overlay records Primary in consumedOutsideButtons
	// while keeping the active read-only capture alive, so releasing Primary routes through handleConsumedOutsideUp.
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	if sess := roFindMouseSession(hc); sess == nil || !sess.secondary.consumedOutsideButtons.Has(PointerButtonPrimary) || !hasROCapture() {
		t.Fatalf("expected consumedOutsideButtons=Primary with live RO capture before Up: sess=%+v hasRO=%v", sess, hasROCapture())
	}
	roSendMouseUp(hc, ptTxt)
	if hasROCapture() {
		t.Fatal("captureClearConsumedOutsideUp failed to clear read-only capture")
	}
	showConsumeOv.Set(false)
	hc.Settle()

	// Reason 3: captureClearFullCancel (operates on real session, refreshes cursor from CursorText back to default, clears pendingReadOnlyLink).
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	if Cursor(hc.Cursor()) != CursorText {
		t.Fatalf("cursor during RO capture = %v, want CursorText", Cursor(hc.Cursor()))
	}
	roSendPointer(hc, PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Primary: true})
	if hasROCapture() || Cursor(hc.Cursor()) == CursorText {
		t.Fatalf("captureClearFullCancel broken: hasRO=%v cursor=%v", hasROCapture(), Cursor(hc.Cursor()))
	}

	// Reason 4: captureClearSingleButtonCancel (for both read-only capture and pendingReadOnlyLink).
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	// Move mouse out of text bounds while still captured so cursor stays CursorText only because of capture.
	roSendMouseMove(hc, Point{X: 330, Y: 210}, PointerButtonsPrimary)
	if Cursor(hc.Cursor()) != CursorText {
		t.Fatalf("cursor while RO captured outside text = %v, want CursorText", Cursor(hc.Cursor()))
	}
	roSendPointer(hc, PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary})
	if hasROCapture() || Cursor(hc.Cursor()) == CursorText {
		t.Fatalf("captureClearSingleButtonCancel (RO capture) broken: hasRO=%v cursor=%v", hasROCapture(), Cursor(hc.Cursor()))
	}
	roSendMouseDown(hc, ptLink, ModifierNone, 1)
	if !hc.win.input.pointers[0].pendingReadOnlyLink.active {
		t.Fatal("expected pendingReadOnlyLink on link Down")
	}
	roSendPointer(hc, PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary})
	if hc.win.input.pointers[0].pendingReadOnlyLink.active {
		t.Fatal("captureClearSingleButtonCancel failed to clear pendingReadOnlyLink")
	}

	// Reason 5: commit-phase scope unmount reclaims RO capture via evolveLiveReadOnlySelectionDrag
	// (captureClearSelectionCleared); retireSessionCapture's !alive fallback is tested directly in R3.
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	showScope.Set(false)
	hc.Settle()
	if hasROCapture() {
		t.Fatal("commit-phase scope unmount failed to clear capture when scope unmounted")
	}
	showScope.Set(true)
	hc.Settle()
	capTxt = roLookupNode(t, hc, "cap_txt")
	capLink = roLookupNode(t, hc, "cap_link")
	ptTxt = Point{X: capTxt.bounds.X + 8, Y: capTxt.bounds.Y + 10}
	ptLink = Point{X: capLink.bounds.X + 8, Y: capLink.bounds.Y + 10}

	// Reason 6: captureClearRetireAll (window deactivate).
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	hc.SetWindowActive(false)
	if hasROCapture() {
		t.Fatal("captureClearRetireAll failed to clear capture on window deactivate")
	}
	hc.SetWindowActive(true)

	// Reason 7: captureClearFlushAbort.
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	hc.win.input.retireForFlushAbort()
	if hasROCapture() {
		t.Fatal("captureClearFlushAbort failed to clear read-only capture")
	}

	// Reason 8: abortDragOnMovePanic -> captureClearMovePanic clears read-only capture ONLY, preserving explicit capture!
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	roSendMouseMove(hc, Point{X: 330, Y: 210}, PointerButtonsPrimary)
	if Cursor(hc.Cursor()) != CursorText {
		t.Fatalf("expected CursorText during RO drag before move panic, got %v", Cursor(hc.Cursor()))
	}
	hc.win.input.abortDragOnMovePanic(MousePointerID, PointerMouse)
	if hasROCapture() || !hc.win.cursor.dirty {
		t.Fatalf("abortDragOnMovePanic failed to clear RO capture and dirty cursor: hasRO=%v dirty=%v", hasROCapture(), hc.win.cursor.dirty)
	}
	roSendMouseUp(hc, Point{X: 330, Y: 210})
	// Explicit capture must survive move panic!
	expBox := roLookupNode(t, hc, "exp_box")
	ptExp := roCenter(expBox)
	roSendMouseDown(hc, ptExp, ModifierNone, 1)
	panicOnMove = true
	func() {
		defer func() { _ = recover() }()
		roSendMouseMove(hc, Point{X: ptExp.X + 10, Y: ptExp.Y}, PointerButtonsPrimary)
	}()
	panicOnMove = false
	if sess := roFindMouseSession(hc); sess == nil || !sess.capture.isExplicit() {
		t.Fatal("explicit capture must be preserved on move panic")
	}
	// Reason 9: captureClearExplicitRelease.
	if sess := roFindMouseSession(hc); sess != nil {
		hc.win.input.clearSessionCapture(sess, captureClearExplicitRelease)
	}
	roSendMouseUp(hc, ptExp)

	// Reason 10: captureClearSelectionCleared via Escape & ClearTextSelection resets capture and cursor.
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	roSendMouseMove(hc, Point{X: ptTxt.X + 40, Y: ptTxt.Y}, PointerButtonsPrimary)
	hc.Frame()
	if Cursor(hc.Cursor()) != CursorText {
		t.Fatalf("cursor during RO drag = %v, want CursorText", Cursor(hc.Cursor()))
	}
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).ClearTextSelection()
	})
	if hasROCapture() {
		t.Fatal("ClearTextSelection must clear active read-only capture")
	}
	roSendMouseUp(hc, Point{X: ptTxt.X + 40, Y: ptTxt.Y})

	// capturePointer refuses to overwrite active read-only capture, AND clears pendingReadOnlyLink when installing explicit capture.
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	hc.win.input.enterInputDispatch(MousePointerID, PointerMouse, PointerMove, PointerButtonPrimary)
	hRefused := hc.win.capturePointer(roLookupNode(t, hc, "cap_outer").id, MousePointerID, nil)
	hc.win.input.leaveInputDispatch()
	if hRefused.Valid() {
		t.Fatal("capturePointer must refuse to overwrite active read-only capture")
	}
	roSendMouseUp(hc, ptTxt)

	roSendMouseDown(hc, ptLink, ModifierNone, 1)
	sess0 := roFindMouseSession(hc)
	if sess0 == nil || !sess0.pendingReadOnlyLink.active {
		t.Fatal("expected pendingReadOnlyLink before explicit capture test")
	}
	hc.win.input.enterInputDispatch(MousePointerID, PointerMouse, PointerMove, PointerButtonPrimary)
	hExp := hc.win.capturePointer(roLookupNode(t, hc, "cap_outer").id, MousePointerID, nil)
	hc.win.input.leaveInputDispatch()
	if !hExp.Valid() {
		t.Fatal("expected explicit capturePointer to succeed while only pendingReadOnlyLink was active")
	}
	if sess0.pendingReadOnlyLink.active {
		t.Fatal("capturePointer installing explicit capture must clear pendingReadOnlyLink")
	}
	hc.win.input.clearSessionCapture(sess0, captureClearExplicitRelease)
	roSendMouseUp(hc, ptLink)

	// Secondary button consumedOutside / suppressedUp must not clear primary pendingReadOnlyLink.
	roSendMouseDown(hc, ptLink, ModifierNone, 1)
	roSendPointer(hc, PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
		Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptLink,
	})
	roSendPointer(hc, PointerEvent{
		Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
		Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary, Position: ptLink,
	})
	if !roFindMouseSession(hc).pendingReadOnlyLink.active {
		t.Fatal("secondary button Up must not clear primary pendingReadOnlyLink")
	}
	roSendMouseUp(hc, ptLink)
	hc.Settle()

	// Multi-pointer T1/T2 conflict (concurrent primary mouse + primary touch competing for single w.textSel.drag):
	// (a) T1 holds read-only drag; T2 down on scope text is rejected AND cancels downNotified (0 unpaired Down).
	outerDowns, outerCancels = 0, 0
	roSendMouseDown(hc, ptTxt, ModifierNone, 1)
	roSendPointer(hc, PointerEvent{
		Phase: PointerDown, Type: PointerTouch, PointerID: 102, Primary: true,
		Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: ptTxt,
	})
	if outerDowns != 2 || outerCancels != 2 {
		t.Fatalf("multi-pointer T2 rejection leaked unpaired Down: downs=%d cancels=%d", outerDowns, outerCancels)
	}
	roSendPointer(hc, PointerEvent{
		Phase: PointerUp, Type: PointerTouch, PointerID: 102, Primary: true,
		Button: PointerButtonPrimary, Position: ptTxt,
	})
	roSendMouseUp(hc, ptTxt)

	// (b) T1 (mouse) presses link (pendingReadOnlyLink), T2 (touch) grabs read-only drag on plain text,
	// then T1 moves > 4px and releases -> T1 must NOT activate link!
	beforeLinks := linkClicks
	roSendMouseDown(hc, ptLink, ModifierNone, 1)
	roSendPointer(hc, PointerEvent{
		Phase: PointerDown, Type: PointerTouch, PointerID: 202, Primary: true,
		Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: ptTxt,
	})
	roSendMouseMove(hc, Point{X: ptLink.X + 12, Y: ptLink.Y}, PointerButtonsPrimary)
	roSendMouseUp(hc, Point{X: ptLink.X + 12, Y: ptLink.Y})
	roSendPointer(hc, PointerEvent{
		Phase: PointerUp, Type: PointerTouch, PointerID: 202, Primary: true,
		Button: PointerButtonPrimary, Position: ptTxt,
	})
	hc.Settle()
	if linkClicks != beforeLinks {
		t.Fatalf("T1 link moved past 4px while T2 held drag erroneously fired link: %d -> %d", beforeLinks, linkClicks)
	}
}

// T08: Single-node loIdx==hiIdx==0, nested Disabled pruning, bidirectional prefix append,
// strict-mid mutation clear, non-prefix clear+stale, combining-mark inward collapse, and AlternativeText.
func TestReadOnlySelectionSingleNodeDisabledPrefixAppendStrictMidAndAltText(t *testing.T) {
	// 1. Single node loIdx == hiIdx == 0 + bidirectional prefix append + combining-mark collapse.
	singleText := NewState("Hello")
	hcSingle := newROSelHC(Func(func(cx *Cx) Element {
		return SelectionScope(Column(
			Text(singleText.Get(cx)).ID("s_txt"),
		).ID("s_scope"))
	}), 260, 100, 1, true)
	defer hcSingle.Close()
	sScope := roLookupNode(t, hcSingle, "s_scope")
	sTxt := roLookupNode(t, hcSingle, "s_txt")
	hcSingle.Run(func(any) {
		(&Cx{app: hcSingle.win.app, win: hcSingle.win}).SetReadOnlyTextSelection(sScope.id,
			TextSelectionBoundary{NodeID: sTxt.id, Offset: 0},
			TextSelectionBoundary{NodeID: sTxt.id, Offset: 5},
		)
	})
	hcSingle.Settle()
	// Forward pure prefix append survives without setting drag.stale.
	hcSingle.win.textSel.drag = readOnlySelectionDrag{
		active:          true,
		scopeID:         sScope.id,
		anchorUnitStart: makeReadOnlySelectionPoint(sTxt, 0),
		anchorUnitEnd:   makeReadOnlySelectionPoint(sTxt, 0),
	}
	singleText.Set("Hello world")
	hcSingle.Settle()
	snap, ok := roSemTree(hcSingle).TextSelection()
	if !ok || snap.PlainText != "Hello" || hcSingle.win.textSel.drag.stale {
		t.Fatalf("forward single-node prefix append broken: snap=%+v ok=%v stale=%v", snap, ok, hcSingle.win.textSel.drag.stale)
	}
	// Reversed single-node selection [5 -> 0] also survives pure prefix append.
	hcSingle.Run(func(any) {
		(&Cx{app: hcSingle.win.app, win: hcSingle.win}).SetReadOnlyTextSelection(sScope.id,
			TextSelectionBoundary{NodeID: sTxt.id, Offset: 5},
			TextSelectionBoundary{NodeID: sTxt.id, Offset: 0},
		)
	})
	hcSingle.Settle()
	singleText.Set("Hello world!!!")
	hcSingle.Settle()
	snapRev, okRev := roSemTree(hcSingle).TextSelection()
	if !okRev || snapRev.PlainText != "Hello" {
		t.Fatalf("reversed single-node prefix append broken: snap=%+v ok=%v", snapRev, okRev)
	}

	// Trailing combining mark collapses [0, 1] on "a" when appended with U+0301 -> "a\u0301" (single grapheme).
	singleText.Set("a")
	hcSingle.Settle()
	hcSingle.Run(func(any) {
		(&Cx{app: hcSingle.win.app, win: hcSingle.win}).SetReadOnlyTextSelection(sScope.id,
			TextSelectionBoundary{NodeID: sTxt.id, Offset: 0},
			TextSelectionBoundary{NodeID: sTxt.id, Offset: 1},
		)
	})
	hcSingle.Settle()
	singleText.Set("a\u0301")
	hcSingle.Settle()
	if hcSingle.win.textSel.active {
		t.Fatal("trailing combining mark collapsing selection to empty must clear selection safely")
	}

	// 2. Multi-node: nested Disabled pruning, bidirectional high-end prefix append, strict-mid change, non-prefix clear+stale.
	loTxt := NewState("First")
	midTxt := NewState("Middle")
	hiTxt := NewState("Tail")
	showMid := NewState(true)
	hcMulti := newROSelHC(Func(func(cx *Cx) Element {
		return SelectionScope(Column(
			Text(loTxt.Get(cx)).ID("m_lo"),
			Div(Text("DisabledInsideDiv").ID("m_dis_div")).Disabled(true),
			Div(Text("DisabledText").ID("m_dis_txt")).Disabled(true),
			When(showMid.Get(cx), Text(midTxt.Get(cx)).ID("m_mid")),
			Text(hiTxt.Get(cx)).ID("m_hi"),
		).ID("m_scope"))
	}), 280, 160, 1, true)
	defer hcMulti.Close()

	mScope := roLookupNode(t, hcMulti, "m_scope")
	parts := collectScopeParticipants(hcMulti.win.pipeline.tree, mScope, nil)
	if len(parts) != 3 {
		t.Fatalf("Disabled nodes not pruned: got %d participants, want 3", len(parts))
	}
	mLo := roLookupNode(t, hcMulti, "m_lo")
	mHi := roLookupNode(t, hcMulti, "m_hi")

	// Forward multi-node [m_lo@1 -> m_hi@4] survives pure prefix append on m_hi without drag.stale.
	hcMulti.Run(func(any) {
		(&Cx{app: hcMulti.win.app, win: hcMulti.win}).SetReadOnlyTextSelection(mScope.id,
			TextSelectionBoundary{NodeID: mLo.id, Offset: 1},
			TextSelectionBoundary{NodeID: mHi.id, Offset: 4},
		)
	})
	hcMulti.Settle()
	hcMulti.win.textSel.drag = readOnlySelectionDrag{
		active:          true,
		scopeID:         mScope.id,
		anchorUnitStart: makeReadOnlySelectionPoint(mLo, 1),
		anchorUnitEnd:   makeReadOnlySelectionPoint(mLo, 1),
	}
	hiTxt.Set("Tail+more")
	hcMulti.Settle()
	if snapM, okM := roSemTree(hcMulti).TextSelection(); !okM || snapM.PlainText != "irst\nMiddle\nTail" || hcMulti.win.textSel.drag.stale {
		t.Fatalf("forward multi-node high-end prefix append failed: snap=%+v ok=%v stale=%v", snapM, okM, hcMulti.win.textSel.drag.stale)
	}

	// Reversed multi-node [m_hi@4 -> m_lo@1] also survives high-end prefix append on m_hi.
	hcMulti.Run(func(any) {
		(&Cx{app: hcMulti.win.app, win: hcMulti.win}).SetReadOnlyTextSelection(mScope.id,
			TextSelectionBoundary{NodeID: mHi.id, Offset: 4},
			TextSelectionBoundary{NodeID: mLo.id, Offset: 1},
		)
	})
	hcMulti.Settle()
	hiTxt.Set("Tail+more+evenmore")
	hcMulti.Settle()
	if snapMR, okMR := roSemTree(hcMulti).TextSelection(); !okMR || snapMR.PlainText != "irst\nMiddle\nTail" {
		t.Fatalf("reversed multi-node high-end prefix append failed: snap=%+v ok=%v", snapMR, okMR)
	}

	// Strict middle node text change clears selection.
	midTxt.Set("MiddleChanged")
	hcMulti.Settle()
	if hcMulti.win.textSel.active {
		t.Fatal("strict-mid text change must clear selection")
	}

	// Strict middle node removal also clears selection.
	hcMulti.Run(func(any) {
		(&Cx{app: hcMulti.win.app, win: hcMulti.win}).SelectAllText(mScope.id)
	})
	hcMulti.Settle()
	showMid.Set(false)
	hcMulti.Settle()
	if hcMulti.win.textSel.active {
		t.Fatal("strict-mid node removal must clear selection")
	}

	// Non-prefix mutation on low node clears selection and marks drag.stale = true.
	hcMulti.Run(func(any) {
		(&Cx{app: hcMulti.win.app, win: hcMulti.win}).SelectAllText(mScope.id)
	})
	hcMulti.Settle()
	hcMulti.win.textSel.drag = readOnlySelectionDrag{
		active:          true,
		scopeID:         mScope.id,
		anchorUnitStart: makeReadOnlySelectionPoint(mLo, 0),
		anchorUnitEnd:   makeReadOnlySelectionPoint(mLo, 0),
	}
	loTxt.Set("First+appended") // low node does not allow prefix append in multi-node selection
	hcMulti.Settle()
	if hcMulti.win.textSel.active || !hcMulti.win.textSel.drag.stale {
		t.Fatalf("non-prefix / low-node mutation must clear and set stale: active=%v stale=%v",
			hcMulti.win.textSel.active, hcMulti.win.textSel.drag.stale)
	}

	// 3. AlternativeText projection: partial front/mid/back cut vs full inclusion, plus literal U+FFFC without AlternativeText.
	hcAlt := newROSelHC(
		SelectionScope(Column(
			Rich(
				Span("A"),
				Span("1234").AlternativeText("[ALT]"),
				Span("B"),
				Span("\uFFFC").AlternativeText("[IMG]"),
				Span("C"),
				Span("\uFFFC"),
			).ID("alt_rich"),
		).ID("alt_scope")),
		300, 120, 1, true,
	)
	defer hcAlt.Close()
	altScope := roLookupNode(t, hcAlt, "alt_scope")
	altNode := roLookupNode(t, hcAlt, "alt_rich")
	// Content layout: "A"(0..1), "1234"(1..5, alt="[ALT]"), "B"(5..6), "\uFFFC"(6..9, alt="[IMG]"), "C"(9..10), "\uFFFC"(10..13, no alt)
	altCases := []struct {
		name string
		sa   int
		sb   int
		want string
	}{
		{"front_cut_alt_span", 0, 3, "A12"},
		{"mid_cut_alt_span", 2, 4, "23"},
		{"back_cut_alt_span", 3, 6, "34B"},
		{"full_alt_span", 1, 5, "[ALT]"},
		{"full_img_alt", 5, 10, "B[IMG]C"},
		{"literal_obj_without_alt", 9, 13, "C\uFFFC"},
		{"full_all", 0, 13, "A[ALT]B[IMG]C\uFFFC"},
	}
	for _, tc := range altCases {
		hcAlt.Run(func(any) {
			(&Cx{app: hcAlt.win.app, win: hcAlt.win}).SetReadOnlyTextSelection(altScope.id,
				TextSelectionBoundary{NodeID: altNode.id, Offset: tc.sa},
				TextSelectionBoundary{NodeID: altNode.id, Offset: tc.sb},
			)
		})
		hcAlt.Settle()
		gotSnap, gotOK := roSemTree(hcAlt).TextSelection()
		if !gotOK || gotSnap.PlainText != tc.want {
			t.Fatalf("AlternativeText case %s [%d,%d]: got %q (ok=%v), want %q", tc.name, tc.sa, tc.sb, gotSnap.PlainText, gotOK, tc.want)
		}
	}
}

// T09: Content-coordinate geometry (Padding+Border+Align+scale+RTL+nested ScrollView),
// transparent text col.A==0 highlight, rounded clip & cross-gap drag, Q6=A opacity<=0,
// non-bottomed wheel scroll drag extension, and Cursor FSM.
func TestReadOnlySelectionGeometryCoordsScaleClipZeroOpacityScrollAndCursor(t *testing.T) {
	// 1. Padding(16)+Border(4)+Center/Right+scale=1.5/2.0+RTL+nested ScrollView hit-testing.
	for _, sc := range []float32{1.5, 2.0} {
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		hcGeom := newROSelHC(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrl,
				Child: SelectionScope(Column(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: innerCtrl,
						Child: Column(
							Text("Centered Alpha Beta").ID("g_center").
								Style(NewStyle().Width(240).Padding(16).Border(4, ColorBorder).TextAlign(Center).Build()),
							Text("RightAligned Gamma").ID("g_right").
								Style(NewStyle().Width(240).Padding(16).Border(4, ColorBorder).TextAlign(End).Build()),
							Text("مرحبا بالعالم").ID("g_rtl").
								Style(NewStyle().Width(240).Padding(16).Border(4, ColorBorder).LayoutDirection(LayoutDirectionRightToLeft).Build()),
							Div().Style(NewStyle().Height(120).Build()),
						),
					}).Style(NewStyle().Width(260).Height(180).Build()),
					Div().Style(NewStyle().Height(120).Build()),
				).ID("g_scope")),
			}).Style(NewStyle().Width(280).Height(200).Build()),
			320, 240, sc, true,
		)
		outerCtrl.ScrollTo(&Cx{app: hcGeom.win.app, win: hcGeom.win}, Point{Y: 12}, ScrollOptions{})
		innerCtrl.ScrollTo(&Cx{app: hcGeom.win.app, win: hcGeom.win}, Point{Y: 10}, ScrollOptions{})
		hcGeom.Settle()

		gScope := roLookupNode(t, hcGeom, "g_scope")
		for _, id := range []string{"g_center", "g_right", "g_rtl"} {
			n := roLookupNode(t, hcGeom, id)
			rects := textSelectionLineRectsInContentCoords(n, 0, len(n.cold.text.content), sc, nil)
			if len(rects) == 0 {
				t.Fatalf("scale=%v %s produced 0 line rects", sc, id)
			}
			shift := nodeScrollShiftFromAncestors(hcGeom.win.pipeline.tree, n, sc)
			r := rects[0]
			// Convert content-space line midpoint to window coordinates and verify hit lands on n with interior offset.
			winPt := Point{X: r.X + r.Width*0.5 - shift.X, Y: r.Y + r.Height*0.5 - shift.Y}
			hit := hcGeom.win.pipeline.hitTestScopeParticipants(gScope, winPt)
			if !hit.found || hit.node.id != n.id || hit.offset <= 0 || hit.offset >= len(n.cold.text.content) {
				t.Fatalf("scale=%v %s midpoint hit wrong: found=%v node=%v(want %v) off=%d len=%d",
					sc, id, hit.found, hit.node, n.id, hit.offset, len(n.cold.text.content))
			}
		}
		hcGeom.Close()
	}

	// 2. Transparent text (col.A == 0) still paints selection highlight quad; Q6=A opacity<=0 denies standalone Text.Selectable().
	hcVis := newROSelHC(
		Column(
			SelectionScope(
				Div(
					Text("Invisible ink text").ID("alpha0_txt").
						Style(NewStyle().Width(180).Height(26).TextColor(RGBA(0x000000, 0)).Build()),
					Div().Style(NewStyle().Height(20).Build()), // cross-gap spacing
					Text("Second clipped block").ID("gap_txt").
						Style(NewStyle().Width(180).Height(26).Build()),
				).ID("round_clip_box").Style(NewStyle().Width(200).OverflowHidden().Radius(16).Build()),
			),
			Text("SelfZero").Selectable().ID("self_op0").Style(NewStyle().Opacity(0).Build()),
			Div(
				Text("AncZero").Selectable().ID("anc_op0"),
			).Style(NewStyle().Opacity(0).Build()),
		),
		280, 200, 1, true,
	)
	defer hcVis.Close()

	clipScope := roLookupNode(t, hcVis, "round_clip_box")
	alpha0Txt := roLookupNode(t, hcVis, "alpha0_txt")
	quadsBefore := len(hcVis.win.pipeline.render.presentedScene().Quads)
	hcVis.Run(func(any) {
		(&Cx{app: hcVis.win.app, win: hcVis.win}).SetReadOnlyTextSelection(clipScope.id,
			TextSelectionBoundary{NodeID: alpha0Txt.id, Offset: 0},
			TextSelectionBoundary{NodeID: alpha0Txt.id, Offset: len("Invisible")},
		)
	})
	hcVis.Settle()
	quadsAfter := len(hcVis.win.pipeline.render.presentedScene().Quads)
	if quadsAfter <= quadsBefore {
		t.Fatalf("transparent text (col.A==0) did not paint selection highlight quad: before=%d after=%d", quadsBefore, quadsAfter)
	}

	// Rounded corner outside point is rejected by hitTestTree + Step 1B and falls back to Pass 2 continuous projection.
	cornerOutside := Point{X: clipScope.bounds.X + 0.5, Y: clipScope.bounds.Y + 0.5}
	if raw := hitTestTree(hcVis.win.pipeline.tree, cornerOutside); raw == alpha0Txt {
		t.Fatal("corner point outside rounded clip must not directly hit alpha0Txt in hitTestTree")
	}
	var cornerChainBuf [nodeChainStackCap]*RenderNode
	cornerChain, cornerHas25D := appendSameLayerChain(cornerChainBuf[:0], alpha0Txt)
	if _, ok := tryDirectHitTextParticipant(hcVis.win.pipeline, alpha0Txt, cornerChain, cornerHas25D, cornerHas25D, cornerOutside, 1, true, false); ok {
		t.Fatal("corner point outside rounded clip must be rejected by Step 1B direct hit")
	}
	if hitCorner := hcVis.win.pipeline.hitTestScopeParticipants(clipScope, cornerOutside); !hitCorner.found || hitCorner.node != alpha0Txt {
		t.Fatalf("rounded corner outside Pass 2 probe = %+v, want continuous projection onto alpha0Txt", hitCorner)
	}
	gapPt := Point{X: alpha0Txt.bounds.X + 20, Y: alpha0Txt.bounds.Y + alpha0Txt.bounds.Height + 10}
	gapHit := hcVis.win.pipeline.hitTestScopeParticipants(clipScope, gapPt)
	if !gapHit.found {
		t.Fatal("cross-gap Pass 2 continuous hit test failed to find nearest visible line")
	}

	// Q6=A: standalone Text.Selectable() with self opacity<=0 or ancestor opacity<=0 is rejected.
	selfOp0 := roLookupNode(t, hcVis, "self_op0")
	ancOp0 := roLookupNode(t, hcVis, "anc_op0")
	if isValidSelectionScopeRoot(hcVis.win.pipeline.tree, selfOp0) || enclosingSelectionScopeRoot(hcVis.win.pipeline.tree, selfOp0) != nil {
		t.Fatal("Q6=A: standalone Text.Selectable with self opacity<=0 must be rejected")
	}
	if isValidSelectionScopeRoot(hcVis.win.pipeline.tree, ancOp0) || enclosingSelectionScopeRoot(hcVis.win.pipeline.tree, ancOp0) != nil {
		t.Fatal("Q6=A: standalone Text.Selectable with ancestor opacity<=0 must be rejected")
	}

	// 3. Wheel scroll during active read-only drag (without hitting bottom -> hits scroll_input.go break) extends selection immediately.
	wheelCtrl := NewScrollController()
	var lines []Element
	for i := range 20 {
		lines = append(lines, Text(fmt.Sprintf("Scrollable line number %02d here", i)).
			ID(fmt.Sprintf("wl_%02d", i)).Style(NewStyle().Width(240).Height(22).Build()))
	}
	hcWheel := newROSelHC(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: wheelCtrl,
			Child:      SelectionScope(Column(lines...).ID("w_scope")),
		}).ID("w_sv").Style(NewStyle().Width(260).Height(100).Build()),
		280, 140, 1, true,
	)
	defer hcWheel.Close()

	// Focus w_scope first and reset scroll to Y=0 so pointer down does not enqueue RevealFocus
	// jumping the tall scope to max.Y before SendWheel (same pattern as editable_pointer_test.go).
	wScope := roLookupNode(t, hcWheel, "w_scope")
	hcWheel.Focus(uint64(wScope.id))
	hcWheel.Settle()
	wheelCtrl.ScrollTo(&Cx{app: hcWheel.win.app, win: hcWheel.win}, Point{Y: 0}, ScrollOptions{})
	hcWheel.Settle()

	wl0 := roLookupNode(t, hcWheel, "wl_00")
	wl2 := roLookupNode(t, hcWheel, "wl_02")
	startPt := Point{X: wl0.bounds.X + 6, Y: wl0.bounds.Y + 8}
	dragPt := Point{X: wl2.bounds.X + 40, Y: wl2.bounds.Y + 8}
	roSendMouseDown(hcWheel, startPt, ModifierNone, 1)
	roSendMouseMove(hcWheel, dragPt, PointerButtonsPrimary)
	hcWheel.Settle()
	snapPreWheel, okPre := roSemTree(hcWheel).TextSelection()
	if !okPre {
		t.Fatal("expected active selection before wheel")
	}
	// Wheel down (partial scroll 66 < max.Y 340, hitting break path in dispatchWheelEvent).
	hcWheel.SendWheel(corebridge.WheelInput{PositionX: dragPt.X, PositionY: dragPt.Y, DeltaY: 66})
	hcWheel.Settle()
	svSc := roLookupNode(t, hcWheel, "w_sv").scrollCold()
	if svSc.offset.Y != 66 {
		t.Fatalf("expected non-bottomed scroll offset 66, got %v (max=%v)", svSc.offset.Y, svSc.max.Y)
	}
	snapPostWheel, okPost := roSemTree(hcWheel).TextSelection()
	if !okPost || snapPostWheel.Focus.ParticipantIndex <= snapPreWheel.Focus.ParticipantIndex {
		t.Fatalf("wheel scroll during drag did not extend selection: before=%+v after=%+v offset=%+v max=%+v",
			snapPreWheel.Focus, snapPostWheel.Focus, svSc.offset, svSc.max)
	}
	roSendMouseUp(hcWheel, dragPt)
	hcWheel.Settle()

	// 4. Cursor FSM: participating text -> CursorText, link -> CursorPointer, disabled -> CursorDefault.
	hcCur := newROSelHC(
		SelectionScope(Column(
			Text("Hover selectable").ID("c_txt").Style(NewStyle().Width(160).Height(24).Build()),
			Rich(Span("HoverLink").Link(func(*Cx) {})).ID("c_link").Style(NewStyle().Width(160).Height(24).Build()),
			Div(Text("Hover disabled").ID("c_dis").Style(NewStyle().Width(160).Height(24).Build())).Disabled(true),
		).ID("c_scope")),
		220, 120, 1, true,
	)
	defer hcCur.Close()

	cTxt := roLookupNode(t, hcCur, "c_txt")
	cLink := roLookupNode(t, hcCur, "c_link")
	cDis := roLookupNode(t, hcCur, "c_dis")

	roSendMouseMove(hcCur, Point{X: cTxt.bounds.X + 10, Y: cTxt.bounds.Y + 10}, PointerButtonsNone)
	hcCur.Settle()
	if Cursor(hcCur.Cursor()) != CursorText {
		t.Fatalf("hover participating text cursor = %v, want CursorText", Cursor(hcCur.Cursor()))
	}
	roSendMouseMove(hcCur, Point{X: cLink.bounds.X + 10, Y: cLink.bounds.Y + 10}, PointerButtonsNone)
	hcCur.Settle()
	if Cursor(hcCur.Cursor()) != CursorPointer {
		t.Fatalf("hover link inside SelectionScope cursor = %v, want CursorPointer", Cursor(hcCur.Cursor()))
	}
	roSendMouseMove(hcCur, Point{X: cDis.bounds.X + 10, Y: cDis.bounds.Y + 10}, PointerButtonsNone)
	hcCur.Settle()
	if Cursor(hcCur.Cursor()) != CursorDefault {
		t.Fatalf("hover disabled text cursor = %v, want CursorDefault", Cursor(hcCur.Cursor()))
	}
}

// T10: Keyboard L16 (scopeRoot / kindTextLink / flagSelectableText, no-anchor start at 0,
// Repeat filter, empty plain no-overwrite, SelectionInactive no-steal), 100 soft-line reveal + scrollUndo, and stateless L5 Escape.
func TestReadOnlySelectionKeyboardL16L5EscapeAndLineBoxReveal(t *testing.T) {
	// 1. L16 across scopeRoot, same-scope kindTextLink, and same-scope flagSelectableText + L5 Escape + L3.5 Overlay priority.
	showEscOv := NewState(false)
	hc := newROSelHC(Func(func(cx *Cx) Element {
		return Column(
			SelectionScope(Column(
				Text("Alpha beta gamma").ID("k_t1").Style(NewStyle().Width(240).Height(24).Build()),
				Rich(Span("MidLink").Link(func(*Cx) {})).ID("k_link_txt").Style(NewStyle().Width(240).Height(24).Build()),
				Text("Delta epsilon").Selectable().ID("k_sel_child").Style(NewStyle().Width(240).Height(24).Build()),
			).ID("k_scope")),
			Div(Text("OutsideBtn")).ID("k_other").Focusable(true).Style(NewStyle().Height(24).Build()),
			When(showEscOv.Get(cx), Overlay(OverlaySpec{
				Position:        &Point{X: 10, Y: 100},
				DismissOnEscape: true,
				OnDismiss:       func(*Cx) { showEscOv.Set(false) },
				Content: func(*Cx) Element {
					return Div(Text("EscOv"))
				},
			})),
		)
	}), 300, 200, 1, true)
	defer hc.Close()

	kScope := roLookupNode(t, hc, "k_scope")
	kLink := roLookupNode(t, hc, "k_link_txt").children[0]
	kSelChild := roLookupNode(t, hc, "k_sel_child")
	kOther := roLookupNode(t, hc, "k_other")
	mod := modKeyForOS(runtime.GOOS)

	// (a) Focus on scopeRoot: no-anchor Shift+Right starts at (parts[0], 0) -> selects "A".
	hc.Focus(uint64(kScope.id))
	hc.Settle()
	roSendKey(hc, KeyRight, ModifierShift, false)
	hc.Settle()
	if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "A" {
		t.Fatalf("no-anchor Shift+Right = %q (ok=%v), want 'A'", snap.PlainText, ok)
	}
	// Word & line/doc extend for both darwin and linux keymaps via dispatchKeyL16ReadOnlySelectionForOS.
	tr := hc.win.pipeline.tree
	dispatchL16OS := func(ev KeyEvent, goos string) bool {
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		defer hc.win.input.leaveInputDispatch()
		return hc.win.dispatchKeyL16ReadOnlySelectionForOS(tr, kScope.id, hc.win.focus.pendingSeq, ev, goos)
	}
	if !dispatchL16OS(KeyEvent{Key: KeyRight, Modifiers: ModifierAlt | ModifierShift}, "darwin") {
		t.Fatal("darwin Alt+Shift+Right not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyEnd, Modifiers: ModifierShift}, "linux") {
		t.Fatal("linux Shift+End not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyLeft, Modifiers: ModifierControl | ModifierShift}, "linux") {
		t.Fatal("linux Ctrl+Shift+Left not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyDown, Modifiers: ModifierShift}, "linux") {
		t.Fatal("Shift+Down not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyUp, Modifiers: ModifierShift}, "linux") {
		t.Fatal("Shift+Up not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyHome, Modifiers: ModifierShift}, "linux") {
		t.Fatal("Shift+Home not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyDown, Modifiers: ModifierCommand | ModifierShift}, "darwin") {
		t.Fatal("darwin Cmd+Shift+Down (doc end) not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyUp, Modifiers: ModifierCommand | ModifierShift}, "darwin") {
		t.Fatal("darwin Cmd+Shift+Up (doc start) not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyRight, Modifiers: ModifierCommand | ModifierShift}, "darwin") {
		t.Fatal("darwin Cmd+Shift+Right (line end) not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyLeft, Modifiers: ModifierCommand | ModifierShift}, "darwin") {
		t.Fatal("darwin Cmd+Shift+Left (line start) not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyEnd, Modifiers: ModifierControl | ModifierShift}, "linux") {
		t.Fatal("linux Ctrl+Shift+End (doc end) not handled")
	}
	if !dispatchL16OS(KeyEvent{Key: KeyHome, Modifiers: ModifierControl | ModifierShift}, "linux") {
		t.Fatal("linux Ctrl+Shift+Home (doc start) not handled")
	}
	hc.Settle()

	// (b) Mod+A Repeat=true is filtered; Repeat=false selects all.
	hc.win.clearTextSelection()
	hc.Settle()
	roSendKey(hc, "a", mod, true) // Repeat must not select
	hc.Settle()
	if hc.win.textSel.active {
		t.Fatal("Mod+A with Repeat=true must be ignored")
	}
	roSendKey(hc, "a", mod, false)
	hc.Settle()
	if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "Alpha beta gamma\nMidLink\nDelta epsilon" {
		t.Fatalf("Mod+A PlainText = %q (ok=%v)", snap.PlainText, ok)
	}

	// (c) Mod+C Repeat=true does not overwrite clipboard; Repeat=false copies.
	_ = hc.SetClipboardData(corebridge.ClipboardDataDTO{Text: "KEEP_ME", HasText: true})
	roSendKey(hc, "c", mod, true)
	hc.Settle()
	if got := hc.ClipboardData().Text; got != "KEEP_ME" {
		t.Fatalf("Mod+C Repeat=true overwrote clipboard: %q", got)
	}
	roSendKey(hc, "c", mod, false)
	hc.Settle()
	if got := hc.ClipboardData().Text; got != "Alpha beta gamma\nMidLink\nDelta epsilon" {
		t.Fatalf("Mod+C failed to copy selection: %q", got)
	}

	// (d) Focus on same-scope kindTextLink & flagSelectableText both keep L16 working.
	hc.Focus(uint64(kLink.id))
	hc.Settle()
	hc.win.clearTextSelection()
	hc.Settle()
	roSendKey(hc, "a", mod, false)
	hc.Settle()
	if !hc.win.textSel.active {
		t.Fatal("L16 Mod+A failed while focus was on same-scope kindTextLink")
	}
	hc.Focus(uint64(kSelChild.id))
	hc.Settle()
	hc.win.clearTextSelection()
	hc.Settle()
	roSendKey(hc, "a", mod, false)
	hc.Settle()
	if !hc.win.textSel.active {
		t.Fatal("L16 Mod+A failed while focus was on same-scope flagSelectableText")
	}

	// (e) SelectionInactive (focus on k_other) must NOT steal Mod+C.
	hc.Focus(uint64(kOther.id))
	hc.Settle()
	_ = hc.SetClipboardData(corebridge.ClipboardDataDTO{Text: "STILL_KEEP", HasText: true})
	roSendKey(hc, "c", mod, false)
	hc.Settle()
	if got := hc.ClipboardData().Text; got != "STILL_KEEP" {
		t.Fatalf("SelectionInactive stole Mod+C: clipboard became %q", got)
	}

	// (f) Plain == "" (e.g. AlternativeText("")) must NOT overwrite clipboard on Mod+C.
	hcEmptyPlain := newROSelHC(
		SelectionScope(Column(
			Rich(Span("x").AlternativeText("")).ID("ep_t"),
		).ID("ep_s")),
		200, 100, 1, true,
	)
	epS := roLookupNode(t, hcEmptyPlain, "ep_s")
	hcEmptyPlain.Focus(uint64(epS.id))
	hcEmptyPlain.Settle()
	_ = hcEmptyPlain.SetClipboardData(corebridge.ClipboardDataDTO{Text: "DO_NOT_OVERWRITE", HasText: true})
	roSendKey(hcEmptyPlain, "a", mod, false)
	hcEmptyPlain.Settle()
	roSendKey(hcEmptyPlain, "c", mod, false)
	hcEmptyPlain.Settle()
	if got := hcEmptyPlain.ClipboardData().Text; got != "DO_NOT_OVERWRITE" {
		t.Fatalf("empty projected PlainText overwrote clipboard with %q", got)
	}
	hcEmptyPlain.Close()

	// (g) Stateless L5 Escape two-step + L3.5 Overlay DismissOnEscape priority.
	hc.Focus(uint64(kScope.id))
	hc.Settle()
	roSendKey(hc, "a", mod, false)
	hc.Settle()
	showEscOv.Set(true)
	hc.Settle()
	// Escape #1 dismisses L3.5 overlay first without clearing selection.
	roSendKey(hc, KeyEscape, ModifierNone, false)
	hc.Settle()
	if showEscOv.Get(nil) || !hc.win.textSel.active || hc.FocusedNode() != uint64(kScope.id) {
		t.Fatalf("L3.5 overlay Escape priority broken: ov=%v sel=%v focus=%d", showEscOv.Get(nil), hc.win.textSel.active, hc.FocusedNode())
	}
	// Escape #2 (L5 step 1): clears selection, keeps focus on k_scope.
	roSendKey(hc, KeyEscape, ModifierNone, false)
	hc.Settle()
	if hc.win.textSel.active || hc.FocusedNode() != uint64(kScope.id) {
		t.Fatalf("L5 Escape step 1 broken: sel=%v focus=%d(want %d)", hc.win.textSel.active, hc.FocusedNode(), kScope.id)
	}
	// Escape #3 (L5 step 2): blurs k_scope.
	roSendKey(hc, KeyEscape, ModifierNone, false)
	hc.Settle()
	if hc.FocusedNode() != 0 {
		t.Fatalf("L5 Escape step 2 failed to blur: focus=%d", hc.FocusedNode())
	}

	// 2. 100 soft-line reveal + Padding/Border + scale=2 + empty text fallback + OnScroll panic scrollUndo.
	var sb strings.Builder
	for i := range 100 {
		fmt.Fprintf(&sb, "Soft line %03d with enough words to wrap cleanly.\n", i)
	}
	svCtrl := NewScrollController()
	hcScroll := newROSelHC(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: svCtrl,
			Child: SelectionScope(Column(
				Text("").ID("empty_line_txt").Style(NewStyle().Width(180).Build()),
				Text(sb.String()).ID("long_100_txt").
					Style(NewStyle().Width(180).Padding(12).Border(4, ColorBorder).Build()),
			).ID("sv_scope")),
		}).ID("sv_100").Style(NewStyle().Width(220).Height(90).Build()),
		260, 140, 2.0, true,
	)
	defer hcScroll.Close()

	svScope := roLookupNode(t, hcScroll, "sv_scope")
	emptyLineTxt := roLookupNode(t, hcScroll, "empty_line_txt")
	longTxt := roLookupNode(t, hcScroll, "long_100_txt")

	// Empty text line-box fallback produces finite positive height (both with normal empty paragraph and nil/0-line fallback).
	if r, ok := hcScroll.win.pipeline.textOffsetLineRectInContentCoords(emptyLineTxt, 0, text.AffinityStrong, false, 2.0); !ok || r.Height <= 0 {
		t.Fatalf("empty text soft-line fallback failed: rect=%+v ok=%v", r, ok)
	}
	origPara := emptyLineTxt.cold.text.para
	emptyLineTxt.cold.text.para = &text.Paragraph{} // 0-line paragraph exercises fallbackEmptyTextLineHeight directly
	if r, ok := hcScroll.win.pipeline.textOffsetLineRectInContentCoords(emptyLineTxt, 0, text.AffinityStrong, false, 2.0); !ok || r.Height <= 0 {
		t.Fatalf("0-line paragraph fallbackEmptyTextLineHeight failed: rect=%+v ok=%v", r, ok)
	}
	emptyLineTxt.cold.text.para = origPara

	// Reveal bottom soft line via Mod+Shift+End (Linux) -> scrolls viewport down.
	hcScroll.Focus(uint64(svScope.id))
	hcScroll.Settle()
	hcScroll.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	handledEnd := hcScroll.win.dispatchKeyL16ReadOnlySelectionForOS(hcScroll.win.pipeline.tree, svScope.id, hcScroll.win.focus.pendingSeq, KeyEvent{Key: KeyEnd, Modifiers: ModifierControl | ModifierShift}, "linux")
	hcScroll.win.input.leaveInputDispatch()
	if !handledEnd {
		t.Fatal("expected Ctrl+Shift+End handled")
	}
	hcScroll.Settle()
	svNode := roLookupNode(t, hcScroll, "sv_100")
	scrolledY := svNode.scrollCold().offset.Y
	if scrolledY <= 100 {
		t.Fatalf("100-soft-line reveal did not scroll sufficiently: scrollY=%v", scrolledY)
	}

	// Frame-pipeline panic after Phase 3b reveal must roll back scrollOffset via scrollUndo!
	svCtrl.ScrollTo(&Cx{app: hcScroll.win.app, win: hcScroll.win}, Point{Y: 0}, ScrollOptions{})
	hcScroll.Settle()
	hcScroll.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.id == longTxt.id {
			panic("paint-panic-rollback-scroll")
		}
	}
	func() {
		defer func() { _ = recover() }()
		hcScroll.win.enqueueRevealTextSelectionFocusRect(longTxt.id, len(longTxt.cold.text.content), text.AffinityBefore, false)
		hcScroll.Frame()
	}()
	hcScroll.win.pipeline.tree.beforePaintNode = nil
	if gotY := svNode.scrollCold().offset.Y; gotY != 0 {
		t.Fatalf("scrollUndo failed to roll back scrollY after pre-commit paint panic: got %v want 0", gotY)
	}
}

// T11: Local redaction across [Public A, Private P, Redacted R, Public B], zero-width private endpoint
// redaction, rich platform Sensitive propagation, and plain fallback independent `if prep.sensitive` ErrUnsupported.
func TestReadOnlySelectionLocalRedactionThreePlanesAndClipboard(t *testing.T) {
	// 1. Mixed [Public A, Private P, Redacted R (via ErrorBoundary under Private), Public B].
	hc := newROSelHC(
		SelectionScope(Column(
			Text("PublicA").ID("pub_a"),
			Text("SecretP").Private().ID("priv_p"),
			Div(
				ErrorBoundary(
					func(*Cx) Element { panic("trigger-private-redacted") },
					func(error, func()) Element { return Text("RedactedR").ID("red_r") },
				),
			).Private(),
			Text("PublicB").ID("pub_b"),
		).ID("mix_scope")),
		300, 180, 1, true,
	)
	defer hc.Close()

	mixScope := roLookupNode(t, hc, "mix_scope")
	pubA := roLookupNode(t, hc, "pub_a")
	privP := roLookupNode(t, hc, "priv_p")
	redR := roLookupNode(t, hc, "red_r")
	pubB := roLookupNode(t, hc, "pub_b")

	// (i) Redacted R is excluded from participants.
	parts := collectScopeParticipants(hc.win.pipeline.tree, mixScope, nil)
	for _, p := range parts {
		if p.id == redR.id {
			t.Fatal("Redacted node R must not participate in selection")
		}
	}

	// (ii) Selecting ONLY Public A while Private P exists in the same window: Redacted() keeps A and Redacted==false.
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(mixScope.id,
			TextSelectionBoundary{NodeID: pubA.id, Offset: 0},
			TextSelectionBoundary{NodeID: pubA.id, Offset: len("PublicA")},
		)
	})
	hc.Settle()
	redOnlyA, okA := roSemTree(hc).Redacted().TextSelection()
	if !okA || redOnlyA.PlainText != "PublicA" || redOnlyA.Redacted || redOnlyA.HasPrivate {
		t.Fatalf("public-only selection in window with unselected Private broken: %+v ok=%v", redOnlyA, okA)
	}

	// (iii) Zero-width private endpoint [P@len, B@end]: raw HasPrivate==false,
	// Redacted() MUST scrub Anchor to {Offset:0, Redacted:true} and set Redacted==true, HasPrivate==false!
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(mixScope.id,
			TextSelectionBoundary{NodeID: privP.id, Offset: len("SecretP")},
			TextSelectionBoundary{NodeID: pubB.id, Offset: len("PublicB")},
		)
	})
	hc.Settle()
	rawZW, okRawZW := roSemTree(hc).TextSelection()
	if !okRawZW || rawZW.HasPrivate || rawZW.Anchor.Offset != len("SecretP") {
		t.Fatalf("raw zero-width private endpoint wrong: %+v ok=%v", rawZW, okRawZW)
	}
	redZW, okRedZW := roSemTree(hc).Redacted().TextSelection()
	if !okRedZW || !redZW.Redacted || redZW.HasPrivate ||
		redZW.Anchor.Offset != 0 || !redZW.Anchor.Redacted ||
		redZW.Focus.Offset != len("PublicB") || redZW.Focus.Redacted ||
		redZW.PlainText != "PublicB" {
		t.Fatalf("Redacted zero-width private endpoint leaked or mis-scrubbed: %+v ok=%v", redZW, okRedZW)
	}

	// Reversed zero-width private endpoint [B@end -> P@len] scrubs Focus to {Offset:0, Redacted:true} too.
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(mixScope.id,
			TextSelectionBoundary{NodeID: pubB.id, Offset: len("PublicB")},
			TextSelectionBoundary{NodeID: privP.id, Offset: len("SecretP")},
		)
	})
	hc.Settle()
	redZWRev, okRedZWRev := roSemTree(hc).Redacted().TextSelection()
	if !okRedZWRev || !redZWRev.Redacted || redZWRev.HasPrivate ||
		redZWRev.Focus.Offset != 0 || !redZWRev.Focus.Redacted ||
		redZWRev.Anchor.Offset != len("PublicB") || redZWRev.Anchor.Redacted ||
		redZWRev.PlainText != "PublicB" {
		t.Fatalf("Redacted reversed zero-width private Focus endpoint leaked or mis-scrubbed: %+v ok=%v", redZWRev, okRedZWRev)
	}

	// (iv) Spanning A + P + B: Redacted keeps A & B, scrubs P segment to {0,0,"",false,Private:true,Redacted:true}, PlainText="PublicA\nPublicB".
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SelectAllText(mixScope.id)
	})
	hc.Settle()
	rawAll, okRawAll := roSemTree(hc).TextSelection()
	if !okRawAll || !rawAll.HasPrivate || rawAll.Redacted || rawAll.PlainText != "PublicA\nSecretP\nPublicB" {
		t.Fatalf("raw A+P+B selection wrong: %+v ok=%v", rawAll, okRawAll)
	}
	redAll, okRedAll := roSemTree(hc).Redacted().TextSelection()
	// D4663 #S5: Redacted and HasPrivate coexist orthogonally (spanning Private P has both Redacted=true and HasPrivate=true).
	if !okRedAll || !redAll.Redacted || !redAll.HasPrivate || redAll.PlainText != "PublicA\nPublicB" || len(redAll.Segments) != 3 {
		t.Fatalf("Redacted A+P+B selection wrong: %+v ok=%v", redAll, okRedAll)
	}
	pSeg := redAll.Segments[1]
	if pSeg.Start != 0 || pSeg.End != 0 || pSeg.Text != "" || pSeg.Full || !pSeg.Private || !pSeg.Redacted {
		t.Fatalf("Redacted private segment P wrong: %+v", pSeg)
	}

	// (v) Rich platform clipboard preserves Sensitive=true/false accurately;
	// plain fallback stubPlainPlatform hits independent `if prep.sensitive` -> ErrUnsupported & WriteClipboard 0 calls!
	richPlat := &stubRichPlatform{}
	richApp := NewApp()
	richApp.attachPlatform(richPlat)
	pkgPub := TextPackage("public-copy")
	if err := richApp.writeClipboardInternal(pkgPub); err != nil {
		t.Fatalf("rich platform public copy failed: %v", err)
	}
	if richPlat.lastWriteData.Sensitive {
		t.Fatal("rich platform public copy erroneously set Sensitive=true")
	}
	pkgSens := TextPackage("secret-copy")
	pkgSens.Sensitive = true
	if err := richApp.writeClipboardInternal(pkgSens); err != nil {
		t.Fatalf("rich platform sensitive copy failed: %v", err)
	}
	if !richPlat.lastWriteData.Sensitive {
		t.Fatal("rich platform sensitive copy failed to forward Sensitive=true")
	}

	plainPlat := &stubPlainPlatform{}
	plainApp := NewApp()
	plainApp.attachPlatform(plainPlat)
	if err := plainApp.writeClipboardInternal(pkgSens); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("plain fallback sensitive write err = %v, want ErrUnsupported", err)
	}
	if plainPlat.writeCalls.Load() != 0 {
		t.Fatalf("plain fallback sensitive write called WriteClipboard %d times, want 0", plainPlat.writeCalls.Load())
	}
	// Non-sensitive plain text succeeds on plain fallback (confirming only prep.sensitive rejected above).
	if err := plainApp.writeClipboardInternal(pkgPub); err != nil {
		t.Fatalf("plain fallback public write failed: %v", err)
	}
	if plainPlat.writeCalls.Load() != 1 || plainPlat.text != "public-copy" {
		t.Fatalf("plain fallback public write wrong: calls=%d text=%q", plainPlat.writeCalls.Load(), plainPlat.text)
	}
}

// T12: Programmatic Cx/Ref API compile-time signature assertions, dual-return, cross-scope Ref.ClearTextSelection no-op,
// standalone Text.Selectable(), phase guard, invalid offset retention, and Segments clone safety.
func TestReadOnlySelectionProgrammaticAPIsAndCloneSafety(t *testing.T) {
	// Compile-time exact public signature assertions (D4663 / D4665).
	assertExactSig[func(*Cx) (TextSelectionSnapshot, bool)]((*Cx).TextSelectionSnapshot)
	assertExactSig[func(*Cx, NodeID) string]((*Cx).SelectedText)
	assertExactSig[func(*Cx, NodeID)]((*Cx).SelectAllText)
	assertExactSig[func(*Cx)]((*Cx).ClearTextSelection)
	assertExactSig[func(*Cx, NodeID, TextSelectionBoundary, TextSelectionBoundary)]((*Cx).SetReadOnlyTextSelection)

	assertExactSig[func(*Ref, *Cx) string]((*Ref).SelectedText)
	assertExactSig[func(*Ref, *Cx)]((*Ref).SelectAllText)
	assertExactSig[func(*Ref, *Cx)]((*Ref).ClearTextSelection)
	assertExactSig[func(*Ref, *Cx, TextSelectionBoundary, TextSelectionBoundary)]((*Ref).SetReadOnlyTextSelection)

	var scopeARef, scopeBRef, soloRef, a1Ref, a2Ref Ref
	var phaseGuardPanicked bool
	checkRenderPhaseGuard := false
	rerenderTick := NewState(0)

	hc := newROSelHC(Func(func(cx *Cx) Element {
		_ = rerenderTick.Get(cx)
		if checkRenderPhaseGuard {
			func() {
				defer func() {
					if recover() != nil {
						phaseGuardPanicked = true
					}
				}()
				cx.ClearTextSelection()
			}()
		}
		return Column(
			SelectionScope(Column(
				Text("Hello 世界").ID("p_a1").Ref(&a1Ref),
				Text("Second").ID("p_a2").Ref(&a2Ref),
			).ID("p_scope_a").Ref(&scopeARef)),
			SelectionScope(Column(
				Text("Other scope").ID("p_b1"),
			).ID("p_scope_b").Ref(&scopeBRef)),
			Text("Standalone selectable").Selectable().ID("p_solo").Ref(&soloRef),
		)
	}), 320, 180, 1, true)
	defer hc.Close()

	scopeA := roLookupNode(t, hc, "p_scope_a")
	a1 := roLookupNode(t, hc, "p_a1")
	a2 := roLookupNode(t, hc, "p_a2")
	b1 := roLookupNode(t, hc, "p_b1")
	solo := roLookupNode(t, hc, "p_solo")

	cx := &Cx{app: hc.win.app, win: hc.win}
	if _, ok := cx.TextSelectionSnapshot(); ok {
		t.Fatal("expected initial TextSelectionSnapshot ok=false")
	}

	// Set selection on scope A via Cx & verify Cx/Ref getters.
	hc.Run(func(any) {
		cx.SetReadOnlyTextSelection(scopeA.id,
			TextSelectionBoundary{NodeID: a1.id, Offset: 0},
			TextSelectionBoundary{NodeID: a2.id, Offset: 3},
		)
	})
	hc.Settle()

	snap, ok := cx.TextSelectionSnapshot()
	if !ok || snap.PlainText != "Hello 世界\nSec" || snap.Redacted {
		t.Fatalf("Cx.TextSelectionSnapshot = %+v ok=%v", snap, ok)
	}
	if got := cx.SelectedText(a1.id); got != "Hello 世界" {
		t.Fatalf("Cx.SelectedText(a1) = %q", got)
	}
	if got := cx.SelectedText(scopeA.id); got != "Hello 世界\nSec" {
		t.Fatalf("Cx.SelectedText(scopeA) = %q", got)
	}
	if got := a2Ref.SelectedText(cx); got != "Sec" {
		t.Fatalf("Ref.SelectedText(a2) = %q", got)
	}
	if got := scopeARef.SelectedText(cx); got != "Hello 世界\nSec" {
		t.Fatalf("Ref.SelectedText(scopeA) = %q", got)
	}

	// Clone safety on Cx.TextSelectionSnapshot.
	snap.Segments[0].Text = "MUTATED"
	snapCheck, _ := cx.TextSelectionSnapshot()
	if snapCheck.Segments[0].Text != "Hello 世界" {
		t.Fatal("Cx.TextSelectionSnapshot failed to isolate Segments slice")
	}

	// Cross-scope Ref.ClearTextSelection must be a no-op!
	hc.Run(func(any) {
		scopeBRef.ClearTextSelection(cx)
	})
	hc.Settle()
	if _, okStill := cx.TextSelectionSnapshot(); !okStill {
		t.Fatal("cross-scope Ref.ClearTextSelection erroneously cleared scope A selection")
	}

	// Invalid offsets (out of range, mid-UTF8 rune in "世", cross-scope endpoint) report ErrInvalidInput and preserve existing selection.
	for _, tc := range []struct {
		name string
		anc  TextSelectionBoundary
		foc  TextSelectionBoundary
	}{
		{"negative_offset", TextSelectionBoundary{NodeID: a1.id, Offset: -1}, TextSelectionBoundary{NodeID: a1.id, Offset: 3}},
		{"beyond_len", TextSelectionBoundary{NodeID: a1.id, Offset: 0}, TextSelectionBoundary{NodeID: a1.id, Offset: 999}},
		{"mid_utf8_rune", TextSelectionBoundary{NodeID: a1.id, Offset: 7}, TextSelectionBoundary{NodeID: a1.id, Offset: len("Hello 世界")}},
		{"cross_scope_endpoint", TextSelectionBoundary{NodeID: a1.id, Offset: 0}, TextSelectionBoundary{NodeID: b1.id, Offset: 3}},
	} {
		errBefore := len(hc.Errors())
		hc.Run(func(any) {
			cx.SetReadOnlyTextSelection(scopeA.id, tc.anc, tc.foc)
		})
		hc.Settle()
		errs := hc.Errors()
		if len(errs) <= errBefore || !errors.Is(errs[len(errs)-1], ErrInvalidInput) {
			t.Fatalf("invalid case %s did not report ErrInvalidInput: errs=%v", tc.name, errs)
		}
		if cur, okCur := cx.TextSelectionSnapshot(); !okCur || cur.PlainText != "Hello 世界\nSec" {
			t.Fatalf("invalid case %s corrupted existing selection: %+v ok=%v", tc.name, cur, okCur)
		}
	}

	// Standalone Text.Selectable() supports full programmatic Cx/Ref lifecycle.
	hc.Run(func(any) {
		soloRef.SelectAllText(cx)
	})
	hc.Settle()
	if got := soloRef.SelectedText(cx); got != "Standalone selectable" {
		t.Fatalf("standalone Ref.SelectAllText got %q", got)
	}
	hc.Run(func(any) {
		soloRef.SetReadOnlyTextSelection(cx,
			TextSelectionBoundary{NodeID: solo.id, Offset: 0},
			TextSelectionBoundary{NodeID: solo.id, Offset: 10},
		)
	})
	hc.Settle()
	if got := cx.SelectedText(solo.id); got != "Standalone" {
		t.Fatalf("standalone SetReadOnlyTextSelection got %q", got)
	}
	hc.Run(func(any) {
		soloRef.ClearTextSelection(cx)
	})
	hc.Settle()
	if _, ok := cx.TextSelectionSnapshot(); ok {
		t.Fatal("standalone Ref.ClearTextSelection failed to clear")
	}

	// Phase guard: calling write API during render phase is rejected via panic without extra window errors.
	errBefore := len(hc.Errors())
	checkRenderPhaseGuard = true
	rerenderTick.Set(1)
	hc.Frame()
	checkRenderPhaseGuard = false
	if !phaseGuardPanicked || len(hc.Errors()) != errBefore {
		t.Fatalf("expected phase guard panic without extra errors: panicked=%v errs=%d (want %d)",
			phaseGuardPanicked, len(hc.Errors()), errBefore)
	}
}

// T13: D3612 inline cap slow-path boundaries (participants 32 vs 33, segments 16 vs 17, cross-frame reuse),
// and >=8 nested BiDi levels producing >=9 visual fragments for AppendRangeExtents growth.
func TestReadOnlySelectionInlineCapSlowPathsAndBiDiExtents(t *testing.T) {
	// 1. Participants cap=32 vs 33 & segments cap=16 vs 17 & cross-frame reuse without leakage.
	countSig := NewState(32)
	hc := newROSelHC(Func(func(cx *Cx) Element {
		n := countSig.Get(cx)
		items := make([]Element, n)
		for i := range n {
			items[i] = Text(fmt.Sprintf("P%02d", i)).ID(fmt.Sprintf("p_%02d", i)).Style(NewStyle().Height(14).Build())
		}
		return SelectionScope(Column(items...).ID("cap_scope"))
	}), 240, 600, 1, true)
	defer hc.Close()

	// Exactly 32 participants (hits cap=32 boundary) and 16 segments (hits cap=16 boundary).
	capScope := roLookupNode(t, hc, "cap_scope")
	p00 := roLookupNode(t, hc, "p_00")
	p15 := roLookupNode(t, hc, "p_15")
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(capScope.id,
			TextSelectionBoundary{NodeID: p00.id, Offset: 0},
			TextSelectionBoundary{NodeID: p15.id, Offset: 3},
		)
	})
	hc.Settle()
	if snap16, ok := roSemTree(hc).TextSelection(); !ok || len(snap16.Segments) != 16 {
		t.Fatalf("16-segment boundary failed: len=%d ok=%v", len(snap16.Segments), ok)
	}

	// Grow to 33 participants (hits appendSelectionParticipant heap fallback > 32)
	// and select 17 segments (hits appendResolvedSegment heap fallback > 16), then all 33.
	countSig.Set(33)
	hc.Settle()
	p00 = roLookupNode(t, hc, "p_00")
	p16 := roLookupNode(t, hc, "p_16")
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(capScope.id,
			TextSelectionBoundary{NodeID: p00.id, Offset: 0},
			TextSelectionBoundary{NodeID: p16.id, Offset: 3},
		)
	})
	hc.Settle()
	if snap17, ok := roSemTree(hc).TextSelection(); !ok || len(snap17.Segments) != 17 {
		t.Fatalf("17-segment slow path failed: len=%d ok=%v", len(snap17.Segments), ok)
	}

	// Select all 33 participants.
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SelectAllText(capScope.id)
	})
	hc.Settle()
	if snap33, ok := roSemTree(hc).TextSelection(); !ok || len(snap33.Segments) != 33 || snap33.Segments[32].Text != "P32" {
		t.Fatalf("33-participant slow path failed: len=%d ok=%v", len(snap33.Segments), ok)
	}

	// Cross-frame reuse: shrink to 2 segments then expand back to 17 with 0 stale segments.
	p01 := roLookupNode(t, hc, "p_01")
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(capScope.id,
			TextSelectionBoundary{NodeID: p00.id, Offset: 0},
			TextSelectionBoundary{NodeID: p01.id, Offset: 3},
		)
	})
	hc.Settle()
	if snap2, ok := roSemTree(hc).TextSelection(); !ok || len(snap2.Segments) != 2 {
		t.Fatalf("cross-frame shrink to 2 failed: len=%d ok=%v", len(snap2.Segments), ok)
	}
	hc.Run(func(any) {
		(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(capScope.id,
			TextSelectionBoundary{NodeID: p00.id, Offset: 0},
			TextSelectionBoundary{NodeID: p16.id, Offset: 3},
		)
	})
	hc.Settle()
	if snap17Again, ok := roSemTree(hc).TextSelection(); !ok || len(snap17Again.Segments) != 17 {
		t.Fatalf("cross-frame re-expand to 17 failed: len=%d ok=%v", len(snap17Again.Segments), ok)
	}

	// 2. >=8 nested BiDi embeddings producing >=9 disjoint visual fragments on one line (AppendRangeExtents > [8]text.Extent).
	// Selecting the logical prefix [0..endOf(M)] through 5 nested (RLI, LRI) pairs yields 11 disjoint visual runs.
	const (
		rli = "\u2067"
		lri = "\u2066"
		pdi = "\u2069"
	)
	rtlPre := []string{"ب", "ث", "ح", "د", "ر"}
	rtlSuf := []string{"ت", "ج", "خ", "ذ", "ز"}
	ltrPre := []string{"A", "B", "C", "D", "E"}
	ltrSuf := []string{"v", "w", "x", "y", "z"}
	inner := "M"
	for i := 4; i >= 0; i-- {
		inner = lri + ltrPre[i] + " " + inner + " " + ltrSuf[i] + pdi
		inner = rli + rtlPre[i] + " " + inner + " " + rtlSuf[i] + pdi
	}
	bidi := "S " + inner + " e"
	hcBiDi := newROSelHC(
		SelectionScope(Column(
			Text(bidi).ID("bidi_txt").Style(NewStyle().Width(800).Build()),
		).ID("bidi_scope")),
		840, 120, 1, true,
	)
	defer hcBiDi.Close()
	bidiNode := roLookupNode(t, hcBiDi, "bidi_txt")
	bidiScope := roLookupNode(t, hcBiDi, "bidi_scope")
	startIdx := 0
	endIdx := strings.Index(bidi, "M") + 1
	hcBiDi.Run(func(any) {
		(&Cx{app: hcBiDi.win.app, win: hcBiDi.win}).SetReadOnlyTextSelection(bidiScope.id,
			TextSelectionBoundary{NodeID: bidiNode.id, Offset: startIdx},
			TextSelectionBoundary{NodeID: bidiNode.id, Offset: endIdx},
		)
	})
	hcBiDi.Settle()
	bidiSnap, bidiOK := roSemTree(hcBiDi).TextSelection()
	if !bidiOK || bidiSnap.Anchor.Offset != startIdx || bidiSnap.Focus.Offset != endIdx || bidiSnap.PlainText != bidi[startIdx:endIdx] {
		t.Fatalf("BiDi TextSelectionSnapshot mismatch: snap=%+v ok=%v", bidiSnap, bidiOK)
	}
	rects := textSelectionLineRectsInContentCoords(bidiNode, startIdx, endIdx, 1, nil)
	if len(rects) < 9 {
		t.Fatalf("expected >= 9 visual BiDi fragments to exercise AppendRangeExtents growth, got %d", len(rects))
	}
	for i, r := range rects {
		if r.Width <= 0 || r.Height <= 0 || math.IsNaN(float64(r.X)) || math.IsNaN(float64(r.Width)) {
			t.Fatalf("BiDi fragment %d has invalid geometry: %+v", i, r)
		}
		if i > 0 && rects[i-1].X+rects[i-1].Width > r.X+0.01 {
			t.Fatalf("BiDi fragments %d and %d out of order or overlapping: prev=%+v cur=%+v", i-1, i, rects[i-1], r)
		}
	}
}

// R1 Regressions: targeted end-to-end and branch-level regressions for P1-1 through P1-9.
func TestReadOnlySelectionR1Regressions(t *testing.T) {
	t.Run("P1_1_OraclePreFrameFocusSnapshotEditableRecovery", func(t *testing.T) {
		showF := NewState(true)
		edState := NewTextFieldState("editable neighbor")
		var scopeRef Ref
		hc := newTestCore(t, Func(func(cx *Cx) Element {
			return Column(
				SelectionScope(Column(
					Text("Selected text before focus recovery").ID("r1_p1_txt").Style(NewStyle().Height(22).Build()),
				).ID("r1_p1_scope").Ref(&scopeRef)),
				Div(Text("B")).ID("r1_p1_b").Focusable(true).Style(NewStyle().Height(22).Build()),
				When(showF.Get(cx), Div(Text("F")).ID("r1_p1_f").Focusable(true).Style(NewStyle().Height(22).Build())),
				EditableText(EditableTextSpec{State: edState}).ID("r1_p1_e").Style(NewStyle().Width(160).Height(26).Build()),
			)
		}), withSize(300, 200), withVerifyIncremental(true))
		defer hc.Close()

		fNode := roLookupNode(t, hc, "r1_p1_f")
		eNode := roLookupNode(t, hc, "r1_p1_e")
		hc.Focus(uint64(fNode.id))
		hc.Settle()
		hc.Run(func(any) {
			scopeRef.SelectAllText(&Cx{app: hc.win.app, win: hc.win})
		})
		hc.Settle()
		if !hc.win.textSel.active {
			t.Fatal("expected active selection before removing F")
		}
		// Remove F so lost-focus sequential neighbor recovery lands on EditableText E.
		// Main and reference Oracle must BOTH predict EditableText focus via pre-frame snapshot
		// and clear selection on the very same Frame() with zero Oracle divergence.
		showF.Set(false)
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
		if hc.win.textSel.active {
			t.Fatal("selection must be cleared in the same frame when lost-focus recovery lands on EditableText E")
		}
		if hc.FocusedNode() != uint64(eNode.id) {
			t.Fatalf("lost-focus recovery focused %d, want EditableText E (%d)", hc.FocusedNode(), eNode.id)
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("settled Oracle mismatch after lost-focus recovery to EditableText: %v", err)
		}
	})

	t.Run("P1_2_TextNodeOwnBlockingInteraction", func(t *testing.T) {
		hc := newROSelHC(
			SelectionScope(Column(
				Text("Selectable normal text").ID("r1_p2_norm").Style(NewStyle().Width(180).Height(24).Build()),
				WithSemantics(NewSemantics().Role(RoleButton).Build(),
					Text("Semantic button text").ID("r1_p2_btn").Style(NewStyle().Width(180).Height(24).Build()),
				),
			).ID("r1_p2_scope")),
			260, 120, 1, true,
		)
		defer hc.Close()

		tr := hc.win.pipeline.tree
		normNode := roLookupNode(t, hc, "r1_p2_norm")
		btnNode := roLookupNode(t, hc, "r1_p2_btn")
		scopeNode := roLookupNode(t, hc, "r1_p2_scope")

		if got := enclosingSelectionScopeRoot(tr, normNode); got == nil || got.id != scopeNode.id {
			t.Fatalf("normal text enclosing scope = %v, want %d", got, scopeNode.id)
		}
		if got := enclosingSelectionScopeRoot(tr, btnNode); got != nil {
			t.Fatalf("RoleButton text must NOT resolve enclosingSelectionScopeRoot: got %+v", got)
		}
		// Hovering RoleButton text must NOT show CursorText, and clicking it must NOT install RO capture.
		ptBtn := Point{X: btnNode.bounds.X + 10, Y: btnNode.bounds.Y + 10}
		roSendMouseMove(hc, ptBtn, PointerButtonsNone)
		hc.Settle()
		if Cursor(hc.Cursor()) == CursorText {
			t.Fatal("hovering RoleButton text inside SelectionScope must not show CursorText")
		}
		roSendMouseDown(hc, ptBtn, ModifierNone, 1)
		if sess := roFindMouseSession(hc); sess != nil && sess.capture.isReadOnlySelection() {
			t.Fatal("clicking RoleButton text inside SelectionScope must not install read-only capture")
		}
		roSendMouseUp(hc, ptBtn)
		hc.Settle()
	})

	t.Run("P1_3_CrossNodeEmptySlicePreservesLiveDrag", func(t *testing.T) {
		hc := newROSelHC(
			SelectionScope(Column(
				Text("abc").ID("r1_p3_a").Style(NewStyle().Width(120).Height(24).Build()),
				Text("").ID("r1_p3_empty").Style(NewStyle().Width(120).Height(12).Build()),
				Text("def").ID("r1_p3_b").Style(NewStyle().Width(120).Height(24).Build()),
			).ID("r1_p3_scope")),
			220, 120, 1, true,
		)
		defer hc.Close()

		scopeNode := roLookupNode(t, hc, "r1_p3_scope")
		pA := roLookupNode(t, hc, "r1_p3_a")
		pB := roLookupNode(t, hc, "r1_p3_b")

		// Start live drag on pA.
		ptEndA := Point{X: pA.bounds.X + pA.bounds.Width - 2, Y: pA.bounds.Y + 10}
		roSendMouseDown(hc, ptEndA, ModifierNone, 1)
		if sess := roFindMouseSession(hc); sess == nil || !sess.capture.isReadOnlySelection() || !hc.win.textSel.drag.active {
			t.Fatal("expected active RO capture & drag on Down")
		}
		// Apply cross-node zero-byte slice [pA@len(3) -> pB@0] while dragging, then run Frame().
		// Must NOT set active=true and must NOT kill the live drag capture!
		hc.win.applyReadOnlySelectionEndpoints(scopeNode,
			makeReadOnlySelectionPoint(pA, len("abc")),
			makeReadOnlySelectionPoint(pB, 0),
		)
		if hc.win.textSel.active {
			t.Fatal("cross-node zero-byte slice [pA@len, pB@0] must not set textSel.active=true")
		}
		hc.Frame()
		sess := roFindMouseSession(hc)
		if sess == nil || !sess.capture.isReadOnlySelection() || !hc.win.textSel.drag.active {
			t.Fatalf("intermediate Frame() with cross-node zero-byte slice killed live drag: sess=%+v drag=%+v", sess, hc.win.textSel.drag)
		}
		// Continuing drag into pB produces a valid selection cleanly.
		hc.win.applyReadOnlySelectionEndpoints(scopeNode,
			makeReadOnlySelectionPoint(pA, len("abc")),
			makeReadOnlySelectionPoint(pB, 2),
		)
		hc.Frame()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "de" {
			t.Fatalf("drag continuation after zero-byte slice = %q (ok=%v), want 'de'", snap.PlainText, ok)
		}
		roSendMouseUp(hc, ptEndA)

		// Programmatic API with cross-node zero-byte slice [pA@len, pB@0] clears selection cleanly.
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scopeNode.id,
				TextSelectionBoundary{NodeID: pA.id, Offset: len("abc")},
				TextSelectionBoundary{NodeID: pB.id, Offset: 0},
			)
		})
		hc.Settle()
		if hc.win.textSel.active {
			t.Fatal("programmatic cross-node zero-byte slice must clear selection")
		}
	})

	t.Run("P1_4_HardNewlineEndAndSoftWrapFocusAffinity", func(t *testing.T) {
		hc := newROSelHC(
			SelectionScope(Column(
				Text("line1\nline2\nline3").ID("r1_p4_hard").Style(NewStyle().Width(220).Build()),
				Text("alpha beta gamma delta epsilon zeta").ID("r1_p4_soft").Style(NewStyle().Width(90).Build()),
			).ID("r1_p4_scope")),
			260, 220, 1, true,
		)
		defer hc.Close()

		scopeNode := roLookupNode(t, hc, "r1_p4_scope")
		hardNode := roLookupNode(t, hc, "r1_p4_hard")
		softNode := roLookupNode(t, hc, "r1_p4_soft")
		tr := hc.win.pipeline.tree

		// 1. Hard newline end offset (5 == len("line1")) with AffinityStrong stays on line 0, NOT line 1!
		hc.win.pipeline.ensureTextParagraphForBounds(hardNode, 1)
		if len(hardNode.cold.text.para.Lines) < 3 {
			t.Fatalf("expected >=3 lines for hard-newline text, got %d", len(hardNode.cold.text.para.Lines))
		}
		if li := textSoftLineIndexForOffset(hardNode.cold.text.para, len("line1"), text.AffinityStrong, false); li != 0 {
			t.Fatalf("hard-newline end offset mapped to line %d with AffinityStrong, want 0", li)
		}
		// Shift+Home from offset 5 (end of "line1") must go to line 0 start (0), not line 1 start (6).
		if edge, _, _ := hc.win.pipeline.readOnlyLineEdge(hardNode, len("line1"), text.AffinityStrong, false, false); edge != 0 {
			t.Fatalf("readOnlyLineEdge(start) at hard-newline end = %d, want 0", edge)
		}

		// 2. Soft-wrap boundary: Shift+End reaches soft line 0 end with AffinityBefore;
		// immediate Shift+Home must return to soft line 0 start (0), NOT soft line 1 start!
		hc.win.pipeline.ensureTextParagraphForBounds(softNode, 1)
		if len(softNode.cold.text.para.Lines) < 2 {
			t.Fatalf("expected >=2 soft-wrapped lines for narrow text, got %d", len(softNode.cold.text.para.Lines))
		}
		softLine0End := softNode.cold.text.para.Lines[0].End
		hc.Focus(uint64(scopeNode.id))
		hc.Settle()
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scopeNode.id,
				TextSelectionBoundary{NodeID: softNode.id, Offset: 0},
				TextSelectionBoundary{NodeID: softNode.id, Offset: 1},
			)
		})
		hc.Settle()

		dispatchOS := func(ev KeyEvent) {
			hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
			defer hc.win.input.leaveInputDispatch()
			if !hc.win.dispatchKeyL16ReadOnlySelectionForOS(tr, scopeNode.id, hc.win.focus.pendingSeq, ev, "linux") {
				t.Fatalf("expected L16 to handle %+v", ev)
			}
		}
		// Shift+End -> softLine0End with AffinityBefore.
		dispatchOS(KeyEvent{Key: KeyEnd, Modifiers: ModifierShift})
		if hc.win.textSel.focus.offset != softLine0End || hc.win.textSel.focusAffinity != text.AffinityBefore {
			t.Fatalf("after Shift+End: off=%d(want %d) aff=%v(want AffinityBefore)",
				hc.win.textSel.focus.offset, softLine0End, hc.win.textSel.focusAffinity)
		}
		// Shift+Down from soft line 0 end (with AffinityBefore) must land on soft line 1, NOT skip to line 2!
		dispatchOS(KeyEvent{Key: KeyDown, Modifiers: ModifierShift})
		line1 := softNode.cold.text.para.Lines[1]
		if hc.win.textSel.focus.offset < line1.Start || hc.win.textSel.focus.offset > line1.End {
			t.Fatalf("Shift+Down from soft line 0 end landed at %d, outside line 1 [%d,%d]",
				hc.win.textSel.focus.offset, line1.Start, line1.End)
		}
		// Go back to line 0 end via Shift+Up then verify Shift+Home returns to line 0 start (0).
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scopeNode.id,
				TextSelectionBoundary{NodeID: softNode.id, Offset: 2},
				TextSelectionBoundary{NodeID: softNode.id, Offset: 3},
			)
		})
		hc.Settle()
		dispatchOS(KeyEvent{Key: KeyEnd, Modifiers: ModifierShift})
		dispatchOS(KeyEvent{Key: KeyHome, Modifiers: ModifierShift})
		if hc.win.textSel.focus.offset != 0 {
			t.Fatalf("Shift+Home after Shift+End at soft-wrap boundary landed at %d, want 0 (soft line 0 start)",
				hc.win.textSel.focus.offset)
		}
	})

	t.Run("P1_5_PureStyleAndPaintBindingsSelTopoGenInvalidation", func(t *testing.T) {
		opSig := NewState(float32(0))
		hc := newROSelHC(
			SelectionScope(Column(
				Text("AlwaysVisible").ID("r1_p5_a").Style(NewStyle().Width(160).Height(22).Build()),
				Text("PaintOpacityB").ID("r1_p5_b").Style(NewStyle().Width(160).Height(22).Build()).
					Paint(PaintBindings{Opacity: opSig}),
			).ID("r1_p5_scope")),
			220, 100, 1, true,
		)
		defer hc.Close()

		scopeNode := roLookupNode(t, hc, "r1_p5_scope")
		// Initially PaintOpacityB has opacity == 0 (only 1 participant).
		if parts := collectScopeParticipants(hc.win.pipeline.tree, scopeNode, nil); len(parts) != 1 {
			t.Fatalf("initial participants with opacity=0: got %d, want 1", len(parts))
		}
		rendersBefore := hc.Counters().Renders

		// Pure PaintBindings Opacity 0 -> 1 (ZERO Phase 1 rebuilds!).
		opSig.Set(1)
		hc.Settle()
		if hc.Counters().Renders != rendersBefore {
			t.Fatalf("expected 0 Phase 1 rebuilds on PaintBindings opacity change, got %d -> %d", rendersBefore, hc.Counters().Renders)
		}
		if parts := collectScopeParticipants(hc.win.pipeline.tree, scopeNode, nil); len(parts) != 2 {
			t.Fatalf("participants after opacity 0->1 = %d, want 2", len(parts))
		}
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SelectAllText(scopeNode.id)
		})
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "AlwaysVisible\nPaintOpacityB" {
			t.Fatalf("SelectAllText after opacity 0->1 = %q (ok=%v)", snap.PlainText, ok)
		}

		// Cross back 1 -> 0: participants drop to 1 and selection clears cleanly.
		opSig.Set(0)
		hc.Settle()
		if parts := collectScopeParticipants(hc.win.pipeline.tree, scopeNode, nil); len(parts) != 1 {
			t.Fatalf("participants after opacity 1->0 = %d, want 1", len(parts))
		}
		if hc.win.textSel.active {
			t.Fatal("selection anchored on newly opacity-0 participant must clear")
		}

		// End-to-end Hidden / Disabled / Redacted / Collapsed style transitions reflect live eligibility immediately.
		hideB := NewState(false)
		disB := NewState(false)
		failPriv := NewState(false)
		hcFlags := newROSelHC(Func(func(cx *Cx) Element {
			return SelectionScope(Column(
				Text("Base").ID("r1_p5f_a"),
				Div(Text("HiddenB").ID("r1_p5f_h")).Style(NewStyle().Hidden(hideB.Get(cx)).Build()),
				Div(Text("DisabledC").ID("r1_p5f_d")).Disabled(disB.Get(cx)),
				Div(ErrorBoundary(
					func(cx *Cx) Element {
						if failPriv.Get(cx) {
							panic("redact-in-private")
						}
						return Text("PrivD").ID("r1_p5f_r")
					},
					func(error, func()) Element { return Text("RedactedFallback").ID("r1_p5f_rfb") },
				)).Private(),
			).ID("r1_p5f_scope"))
		}), 240, 160, 1, true)
		defer hcFlags.Close()
		fScope := roLookupNode(t, hcFlags, "r1_p5f_scope")
		if got := len(collectScopeParticipants(hcFlags.win.pipeline.tree, fScope, nil)); got != 4 {
			t.Fatalf("initial flag-eligibility participants = %d, want 4", got)
		}
		hideB.Set(true)
		hcFlags.Settle()
		if got := len(collectScopeParticipants(hcFlags.win.pipeline.tree, fScope, nil)); got != 3 {
			t.Fatalf("after Hidden=true participants = %d, want 3", got)
		}
		disB.Set(true)
		hcFlags.Settle()
		if got := len(collectScopeParticipants(hcFlags.win.pipeline.tree, fScope, nil)); got != 2 {
			t.Fatalf("after Disabled=true participants = %d, want 2", got)
		}
		failPriv.Set(true)
		hcFlags.Settle()
		if got := len(collectScopeParticipants(hcFlags.win.pipeline.tree, fScope, nil)); got != 1 {
			t.Fatalf("after Private fallback flagRedacted participants = %d, want 1", got)
		}
		aNode := roLookupNode(t, hcFlags, "r1_p5f_a")
		hcFlags.win.pipeline.syncNodeCollapsed(aNode, true)
		if got := len(collectScopeParticipants(hcFlags.win.pipeline.tree, fScope, nil)); got != 0 {
			t.Fatalf("after syncNodeCollapsed(true) participants = %d, want 0", got)
		}
		hcFlags.win.pipeline.syncNodeCollapsed(aNode, false)
		if got := len(collectScopeParticipants(hcFlags.win.pipeline.tree, fScope, nil)); got != 1 {
			t.Fatalf("after syncNodeCollapsed(false) participants = %d, want 1", got)
		}
	})

	t.Run("P1_6_OracleUnmappableSameHashAndMonotonicRev", func(t *testing.T) {
		// 1. Direct unit check on compareSemRevBaseline monotonicity and preSelUnmappable same-hash tolerance.
		msRegress := &semExportState{rev: 4, semHash: 100, lastSelHash: 200}
		rsSame := &semExportState{rev: 4, semHash: 100, lastSelHash: 200}
		pre := verifyPreSemBaseline{
			hasBaseline:   true,
			preSemRev:     5,
			preSemHash:    100,
			preSelHash:    200,
			preSelState:   preSelKnown,
			refPreSelHash: 200,
		}
		if err := compareSemRevBaseline(msRegress, rsSame, pre, false); err == nil {
			t.Fatal("compareSemRevBaseline failed to reject ms.rev < pre.preSemRev")
		}
		// Unmappable pre-frame selection re-selected with identical content hash must NOT fail.
		msSameHash := &semExportState{rev: 5, semHash: 100, lastSelHash: 200}
		preUnmap := verifyPreSemBaseline{
			hasBaseline:   true,
			preSemRev:     5,
			preSemHash:    100,
			preSelHash:    200,
			preSelState:   preSelUnmappable,
			refPreSelHash: 200,
		}
		if err := compareSemRevBaseline(msSameHash, rsSame, preUnmap, false); err != nil {
			t.Fatalf("compareSemRevBaseline falsely rejected unmappable same-hash reselection: %v", err)
		}
		// Unmappable pre-frame selection where selection DID change must require ms.rev > pre.preSemRev.
		msChangedNoRev := &semExportState{rev: 5, semHash: 100, lastSelHash: 0}
		rsChanged := &semExportState{rev: 5, semHash: 100, lastSelHash: 0}
		if err := compareSemRevBaseline(msChangedNoRev, rsChanged, preUnmap, false); err == nil {
			t.Fatal("compareSemRevBaseline failed to reject unmappable changed selection without rev advance")
		}

		// 2. End-to-end skipPaint unmount + remount + re-select identical text with VerifyIncremental=true.
		gen := NewState(0)
		hc := newTestCore(t, Func(func(cx *Cx) Element {
			g := gen.Get(cx)
			return Div(
				SelectionScope(Column(
					Text("Identical").ID("r1_p6_t"),
				).ID("r1_p6_s").Key(fmt.Sprintf("k%d", g))),
			)
		}), withSize(240, 100), withVerifyIncremental(true))
		defer hc.Close()
		assertInFrameVerifyClean(t, hc)

		s0 := roLookupNode(t, hc, "r1_p6_s")
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SelectAllText(s0.id)
		})
		hc.Settle()

		// Hide window (skipPaint), swap key (unmount old scope & mount new scope with new NodeIDs),
		// re-select identical text, then show and paint -> preSelUnmappable with identical selHash!
		hc.win.hide()
		gen.Set(1)
		hc.Frame()
		s1 := roLookupNode(t, hc, "r1_p6_s")
		hc.win.selectAllTextProgrammatic(s1.id)
		hc.win.show()
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("skipPaint remount + identical reselect triggered Oracle mismatch: %v", err)
		}
	})

	t.Run("P1_7_SecondaryChordNoClickKeyPollutionAndLinkPromotionCleanup", func(t *testing.T) {
		var outerDowns, outerCancels int
		hc := newROSelHC(
			Div(
				SelectionScope(Column(
					Rich(Span("ChordLink").Link(func(*Cx) {})).ID("r1_p7_link").Style(NewStyle().Height(24).Build()),
					Text("ChordBody").ID("r1_p7_body").Style(NewStyle().Height(24).Build()),
				).ID("r1_p7_scope")),
			).ID("r1_p7_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerDown:
					outerDowns++
				case PointerCancel:
					outerCancels++
				}
				return false
			}),
			260, 120, 1, true,
		)
		defer hc.Close()

		// 1. Chord press (Secondary already held when Primary goes down) must NOT probe RO selection or pollute clickKey.
		bodyNode := roLookupNode(t, hc, "r1_p7_body")
		ptBody := Point{X: bodyNode.bounds.X + 10, Y: bodyNode.bounds.Y + 10}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsSecondary, Position: ptBody,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary | PointerButtonsPrimary, Position: ptBody,
		})
		if hc.win.input.lastClick.targetID == roLookupNode(t, hc, "r1_p7_scope").id {
			t.Fatal("chorded Primary press while Secondary held polluted lastClick with RO scope clickKey")
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptBody,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptBody,
		})

		// 2. Link promotion cleans up ALL pressed buttons' downNotified AND clears secondary.pending.
		hc.win.input.contextMenuPolicy = contextMenuOnUp
		linkNode := roLookupNode(t, hc, "r1_p7_link")
		ptLink := Point{X: linkNode.bounds.X + 10, Y: linkNode.bounds.Y + 10}
		outerDowns, outerCancels = 0, 0
		roSendMouseDown(hc, ptLink, ModifierNone, 1) // Primary down -> pendingReadOnlyLink
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptLink,
		}) // Secondary chord down -> secondary.pending + secondary downNotified
		if sess := roFindMouseSession(hc); sess == nil || !sess.secondary.hasForButton(PointerButtonSecondary) {
			t.Fatal("expected pending secondary context menu before link promotion")
		}
		// Drag >= 4px to trigger promotePendingReadOnlyLink.
		roSendMouseMove(hc, Point{X: ptLink.X + 12, Y: ptLink.Y}, PointerButtonsPrimary|PointerButtonsSecondary)
		if outerDowns != 2 || outerCancels != 2 {
			t.Fatalf("promotePendingReadOnlyLink failed to cancel all pressed buttons' downNotified: downs=%d cancels=%d", outerDowns, outerCancels)
		}
		if sess := roFindMouseSession(hc); sess == nil || sess.secondary.hasAnyPending() || !sess.secondary.suppressedUpButtons.Has(PointerButtonSecondary) {
			t.Fatalf("promotePendingReadOnlyLink secondary state wrong: sess=%+v", sess)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary, Position: Point{X: ptLink.X + 12, Y: ptLink.Y},
		})
		roSendMouseUp(hc, Point{X: ptLink.X + 12, Y: ptLink.Y})
	})

	t.Run("P1_9_ZeroWidthLiveDragEscapeAndEditableMutex", func(t *testing.T) {
		edState := NewTextFieldState("editor")
		hc := newTestCore(t,
			Column(
				SelectionScope(Column(
					Text("Zero width live drag target").ID("r1_p9_txt").Style(NewStyle().Width(200).Height(24).Build()),
				).ID("r1_p9_scope")),
				Div(Text("OtherBtn")).ID("r1_p9_btn").Focusable(true).Style(NewStyle().Height(24).Build()),
				EditableText(EditableTextSpec{State: edState}).ID("r1_p9_ed").Style(NewStyle().Width(160).Height(26).Build()),
			),
			withSize(280, 160),
			withVerifyIncremental(true),
		)
		defer hc.Close()

		scopeNode := roLookupNode(t, hc, "r1_p9_scope")
		txtNode := roLookupNode(t, hc, "r1_p9_txt")
		btnNode := roLookupNode(t, hc, "r1_p9_btn")
		edNode := roLookupNode(t, hc, "r1_p9_ed")
		pt := Point{X: txtNode.bounds.X + 12, Y: txtNode.bounds.Y + 10}

		hasROCap := func() bool {
			sess := roFindMouseSession(hc)
			return sess != nil && sess.capture.isReadOnlySelection()
		}

		// (a) Zero-width press (no Move -> textSel.active==false, drag.active==true, RO capture active):
		// Escape #1 cancels live drag & RO capture while KEEPING focus on scope; Escape #2 blurs scope.
		roSendMouseDown(hc, pt, ModifierNone, 1)
		hc.Settle() // settle pointer focus onto scope while mouse button remains held with zero-width selection
		if hc.win.textSel.active || !hc.win.textSel.drag.active || !hasROCap() || hc.FocusedNode() != uint64(scopeNode.id) {
			t.Fatalf("unexpected zero-width live drag setup: active=%v drag=%v cap=%v focus=%d",
				hc.win.textSel.active, hc.win.textSel.drag.active, hasROCap(), hc.FocusedNode())
		}
		roSendKey(hc, KeyEscape, ModifierNone, false)
		hc.Settle()
		if hc.win.textSel.drag.active || hasROCap() {
			t.Fatalf("Escape #1 on zero-width live drag failed to cancel drag/capture: drag=%v cap=%v", hc.win.textSel.drag.active, hasROCap())
		}
		if hc.FocusedNode() != uint64(scopeNode.id) {
			t.Fatalf("Escape #1 on zero-width live drag erroneously blurred scope: focus=%d want %d", hc.FocusedNode(), scopeNode.id)
		}
		roSendKey(hc, KeyEscape, ModifierNone, false)
		hc.Settle()
		if hc.FocusedNode() != 0 {
			t.Fatalf("Escape #2 failed to blur scope: focus=%d", hc.FocusedNode())
		}
		roSendMouseUp(hc, pt)

		// (b) Zero-width live drag survives focus settlement onto non-editable button,
		// and is cancelled immediately on Frame() when focus settles onto EditableText!
		roSendMouseDown(hc, pt, ModifierNone, 1)
		hc.Settle()
		hc.Focus(uint64(btnNode.id))
		hc.Frame()
		if !hc.win.textSel.drag.active || !hasROCap() {
			t.Fatalf("focusing non-editable button must preserve zero-width live drag: drag=%v cap=%v", hc.win.textSel.drag.active, hasROCap())
		}
		hc.Focus(uint64(edNode.id))
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
		if hc.win.textSel.drag.active || hasROCap() {
			t.Fatalf("focusing EditableText must cancel zero-width live drag and capture in same frame: drag=%v cap=%v",
				hc.win.textSel.drag.active, hasROCap())
		}
		roSendMouseUp(hc, pt)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("settled Oracle mismatch after zero-width drag editable mutex: %v", err)
		}
	})
}

// R2 Regressions: P0-1 fresh participant collection across Overlay / 4a / Modal (zero dangling UAF),
// P1-1 suppressedUpButtons orphan PointerUp prevention, P1-2 leading/mid empty text keyboard unlock,
// P1-3 focus-away/blurred Escape live drag cancel, P1-4 soft-wrap right-edge affinity normalization,
// and P2-1..P2-4 polish invariants.
func TestReadOnlySelectionR2Regressions(t *testing.T) {
	t.Run("P0_1_FreshScopeParticipantsNoUAFAcrossOverlay4aAndModal", func(t *testing.T) {
		// Path A: Overlay-only content rebuild unmounts old Text and frees arena slot;
		// live stack collection always yields the fresh node with zero dangling *RenderNode UAF.
		ovVer := NewState(0)
		hcOv := newROSelHC(
			Div(
				Text("Main static"),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(cx *Cx) Element {
						v := ovVer.Get(cx)
						return SelectionScope(Column(
							Text(fmt.Sprintf("OvText-%d", v)).ID("r2_ov_t").Key(fmt.Sprintf("ovk-%d", v)),
						).ID("r2_ov_scope"))
					},
				}),
			),
			260, 140, 1, true,
		)
		defer hcOv.Close()

		ovScope := roLookupNode(t, hcOv, "r2_ov_scope")
		if parts := collectScopeParticipants(hcOv.win.pipeline.tree, ovScope, nil); len(parts) != 1 || parts[0].cold.text.content != "OvText-0" {
			t.Fatalf("initial overlay participants mismatch: %+v", parts)
		}
		// Rebuild ONLY the overlay content (main root has no dirtyReconcile!).
		ovVer.Set(1)
		hcOv.Settle()
		// Must not panic (nil pointer dereference on freed slot) and must select fresh text!
		hcOv.Run(func(any) {
			(&Cx{app: hcOv.win.app, win: hcOv.win}).SelectAllText(ovScope.id)
		})
		hcOv.Settle()
		if snap, ok := roSemTree(hcOv).TextSelection(); !ok || snap.PlainText != "OvText-1" {
			t.Fatalf("selection after overlay rebuild = %q (ok=%v), want OvText-1", snap.PlainText, ok)
		}

		// Path B: 4a ErrorBoundary Paint fallback with NO active selection.
		failPaint := false
		hc4a := newROSelHC(Func(func(*Cx) Element {
			return SelectionScope(Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Div(Text("OldFragile").ID("r2_4a_old")).ID("r2_4a_box")
					},
					func(error, func()) Element {
						return Div(Text("FreshFallback").ID("r2_4a_fb"))
					},
				),
			).ID("r2_4a_scope"))
		}), 240, 120, 1, false)
		defer hc4a.Close()

		fbScope := roLookupNode(t, hc4a, "r2_4a_scope")
		fbBox := roLookupNode(t, hc4a, "r2_4a_box")
		if parts := collectScopeParticipants(hc4a.win.pipeline.tree, fbScope, nil); len(parts) != 1 || parts[0].cold.text.content != "OldFragile" {
			t.Fatalf("initial 4a participants mismatch: %+v", parts)
		}
		hc4a.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if failPaint && n.id == fbBox.id {
				panic("r2-4a-paint-boom")
			}
		}
		failPaint = true
		hc4a.win.pipeline.tree.markDirty(fbBox, dirtyPaint)
		hc4a.Frame()
		hc4a.win.pipeline.tree.beforePaintNode = nil
		// SelectAllText must read fresh fallback text without UAF panic.
		hc4a.Run(func(any) {
			(&Cx{app: hc4a.win.app, win: hc4a.win}).SelectAllText(fbScope.id)
		})
		hc4a.Settle()
		if snap, ok := roSemTree(hc4a).TextSelection(); !ok || snap.PlainText != "FreshFallback" {
			t.Fatalf("selection after 4a fallback = %q (ok=%v), want FreshFallback", snap.PlainText, ok)
		}

		// Path C: publishOverlayOrder modal show/hide blocks and restores background scope participants.
		showModal := NewState(false)
		hcMod := newROSelHC(Func(func(cx *Cx) Element {
			open := showModal.Get(cx)
			return Div(
				SelectionScope(Column(Text("BehindModal").ID("r2_m_t")).ID("r2_m_scope")),
				Div(
					Overlay(OverlaySpec{
						Modal:    true,
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return Div(Text("ModalCard")).Focusable(true).Style(NewStyle().Width(100).Height(50).Build())
						},
					}),
				).Style(NewStyle().Hidden(!open).Build()),
			)
		}), 240, 120, 1, true)
		defer hcMod.Close()

		mScope := roLookupNode(t, hcMod, "r2_m_scope")
		if parts := collectScopeParticipants(hcMod.win.pipeline.tree, mScope, nil); len(parts) != 1 {
			t.Fatalf("expected 1 participant before modal, got %d", len(parts))
		}
		showModal.Set(true)
		hcMod.Settle()
		if parts := collectScopeParticipants(hcMod.win.pipeline.tree, mScope, nil); len(parts) != 0 {
			t.Fatalf("modal overlay must block background scope participants, got %d", len(parts))
		}
		showModal.Set(false)
		hcMod.Settle()
		if parts := collectScopeParticipants(hcMod.win.pipeline.tree, mScope, nil); len(parts) != 1 {
			t.Fatalf("expected 1 participant restored after modal close, got %d", len(parts))
		}
	})

	t.Run("P1_1_SuppressedUpButtonsNoOrphanPointerUpLeak", func(t *testing.T) {
		var outerUps int
		var outerCancels int
		hc := newROSelHC(
			Div(
				SelectionScope(Column(
					Rich(Span("PromoLink").Link(func(*Cx) {})).ID("r2_p1_link").Style(NewStyle().Height(24).Build()),
					Text("ReadOnlyBody").ID("r2_p1_body").Style(NewStyle().Height(24).Build()),
				).ID("r2_p1_scope")),
			).ID("r2_p1_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerUp:
					outerUps++
				case PointerCancel:
					outerCancels++
				}
				return false
			}),
			260, 120, 1, true,
		)
		defer hc.Close()

		body := roLookupNode(t, hc, "r2_p1_body")
		link := roLookupNode(t, hc, "r2_p1_link")
		ptBody := Point{X: body.bounds.X + 10, Y: body.bounds.Y + 10}
		ptLink := Point{X: link.bounds.X + 10, Y: link.bounds.Y + 10}

		// Case 1: RO drag aborted mid-press via Escape -> releasing Primary must NOT leak orphan PointerUp to outer.
		outerUps, outerCancels = 0, 0
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		hc.Settle()
		roSendKey(hc, KeyEscape, ModifierNone, false)
		roSendMouseUp(hc, ptBody)
		if outerCancels != 1 || outerUps != 0 {
			t.Fatalf("aborted RO drag leaked orphan PointerUp: cancels=%d ups=%d", outerCancels, outerUps)
		}

		// Case 2: Secondary pressed DURING RO capture (absorbed by handleCapturedDown),
		// Primary released FIRST, then Secondary released -> 0 orphan PointerUp!
		outerUps = 0
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptBody,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptBody,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptBody,
		})
		if outerUps != 0 {
			t.Fatalf("secondary absorbed during RO capture leaked %d orphan PointerUp(s)", outerUps)
		}

		// Case 3: Link promotion cancels chorded Secondary, then Primary released FIRST, then Secondary released -> 0 orphan PointerUp!
		outerUps, outerCancels = 0, 0
		roSendMouseDown(hc, ptLink, ModifierNone, 1)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptLink,
		})
		roSendMouseMove(hc, Point{X: ptLink.X + 12, Y: ptLink.Y}, PointerButtonsPrimary|PointerButtonsSecondary)
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: Point{X: ptLink.X + 12, Y: ptLink.Y},
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: Point{X: ptLink.X + 12, Y: ptLink.Y},
		})
		if outerCancels != 2 || outerUps != 0 {
			t.Fatalf("link promotion chord leaked orphan PointerUp: cancels=%d ups=%d", outerCancels, outerUps)
		}

		// Case 4: Second primary pointer rejected while first holds RO drag -> releasing second pointer leaks 0 orphan PointerUp!
		outerUps, outerCancels = 0, 0
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerTouch, PointerID: 302, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: ptBody,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerTouch, PointerID: 302, Primary: true,
			Button: PointerButtonPrimary, Position: ptBody,
		})
		roSendMouseUp(hc, ptBody)
		if outerCancels != 2 || outerUps != 0 {
			t.Fatalf("rejected 2nd pointer leaked orphan PointerUp: cancels=%d ups=%d", outerCancels, outerUps)
		}

		// Case 5 (R3 P1-1): Duplicate PointerDown(Primary) under active RO capture (mouse + touch) must NOT
		// mark owningBtn suppressed or deadlock capture/drag on matching PointerUp(Primary).
		outerUps = 0
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		roSendMouseDown(hc, ptBody, ModifierNone, 1) // duplicate owningBtn down
		roSendMouseUp(hc, ptBody)
		sessDup := roFindMouseSession(hc)
		if sessDup == nil {
			t.Fatal("expected live mouse session after duplicate Primary down/up")
		}
		if sessDup.capture.isActive() || sessDup.downButtons != 0 || sessDup.secondary.suppressedUpButtons != 0 || sessDup.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("duplicate mouse Primary down deadlocked RO capture: cap=%v down=%v suppUp=%v suppMove=%v",
				sessDup.capture.isActive(), sessDup.downButtons, sessDup.secondary.suppressedUpButtons, sessDup.secondary.suppressedMoveButtons)
		}
		if hc.win.hasLiveReadOnlySelectionDrag() || outerUps != 0 {
			t.Fatalf("duplicate mouse Primary down left drag=%v outerUps=%d", hc.win.hasLiveReadOnlySelectionDrag(), outerUps)
		}
		// Touch duplicate Primary down -> up clears capture, drag, and touch session cleanly.
		outerUps = 0
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerTouch, PointerID: 305, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: ptBody,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerTouch, PointerID: 305, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: ptBody,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerTouch, PointerID: 305, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptBody,
		})
		if hc.win.hasLiveReadOnlySelectionDrag() || outerUps != 0 || hc.win.input.findSessionIdx(305, PointerTouch) >= 0 {
			t.Fatalf("duplicate touch Primary down deadlocked capture: drag=%v outerUps=%d sessIdx=%d",
				hc.win.hasLiveReadOnlySelectionDrag(), outerUps, hc.win.input.findSessionIdx(305, PointerTouch))
		}

		// Case 6 (R3 P1-1 priorDown guard): Non-owning button already in priorDown (not suppressed) receives
		// duplicate down under active RO capture -> must NOT newly mark suppressedUpButtons.
		outerUps = 0
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		sess := roFindMouseSession(hc)
		if sess == nil || !sess.capture.isReadOnlySelection() {
			t.Fatal("expected active RO capture for Case 6")
		}
		// Simulate a non-owning button already down before RO capture (e.g. hidden via consumedOutsideButtons)
		// without suppressedUpButtons set, then deliver duplicate Secondary PointerDown under RO capture.
		sess.downButtons |= PointerButtonsSecondary
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptBody,
		})
		if sess.secondary.suppressedUpButtons.Has(PointerButtonSecondary) {
			t.Fatal("priorDown non-owning Secondary was wrongly marked suppressedUpButtons")
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptBody,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptBody,
		})
		if outerUps != 1 {
			t.Fatalf("priorDown non-owning Secondary up should deliver once to outer, got outerUps=%d", outerUps)
		}

		// Case 7 (R3 P2-3): captureClearMovePanic teardown suppresses matching PointerUp with 0 leak.
		outerUps = 0
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		hc.win.input.abortDragOnMovePanic(MousePointerID, PointerMouse)
		roSendMouseUp(hc, ptBody)
		sessPanic := roFindMouseSession(hc)
		if sessPanic == nil {
			t.Fatal("expected live mouse session after MovePanic teardown")
		}
		if sessPanic.downButtons != 0 || sessPanic.secondary.suppressedUpButtons != 0 || sessPanic.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("MovePanic teardown left dirty button state: down=%v suppUp=%v suppMove=%v",
				sessPanic.downButtons, sessPanic.secondary.suppressedUpButtons, sessPanic.secondary.suppressedMoveButtons)
		}
		if outerUps != 0 {
			t.Fatalf("MovePanic teardown leaked %d orphan PointerUp(s)", outerUps)
		}

		// Case 8 (R3 P2-3): scope unmount mid-drag (reclaimed on commit via evolveLiveReadOnlySelectionDrag)
		// suppresses matching PointerUp with 0 leak and clears both suppression masks.
		showRetireScope := NewState(true)
		var retireOuterUps int
		hcRet := newROSelHC(Func(func(cx *Cx) Element {
			var child Element
			if showRetireScope.Get(cx) {
				child = SelectionScope(Column(Text("RetireBody").ID("r3_ret_body").Style(NewStyle().Height(24).Build())).ID("r3_ret_scope"))
			}
			return Div(child).ID("r3_ret_outer").Style(NewStyle().Width(200).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerUp {
					retireOuterUps++
				}
				return false
			})
		}), 220, 100, 1, true)
		defer hcRet.Close()
		retBody := roLookupNode(t, hcRet, "r3_ret_body")
		ptRet := Point{X: retBody.bounds.X + 8, Y: retBody.bounds.Y + 8}
		roSendMouseDown(hcRet, ptRet, ModifierNone, 1)
		showRetireScope.Set(false)
		hcRet.Settle()
		roSendMouseUp(hcRet, ptRet)
		sessRet := roFindMouseSession(hcRet)
		if sessRet == nil {
			t.Fatal("expected live mouse session after commit-phase scope unmount teardown")
		}
		if sessRet.downButtons != 0 || sessRet.secondary.suppressedUpButtons != 0 || sessRet.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("scope unmount teardown left dirty button state: down=%v suppUp=%v suppMove=%v",
				sessRet.downButtons, sessRet.secondary.suppressedUpButtons, sessRet.secondary.suppressedMoveButtons)
		}
		if retireOuterUps != 0 {
			t.Fatalf("scope unmount teardown leaked %d orphan PointerUp(s)", retireOuterUps)
		}
	})

	t.Run("P1_2_LeadingAndMiddleEmptyTextKeyboardExtend", func(t *testing.T) {
		hc := newROSelHC(
			SelectionScope(Column(
				Text("").ID("r2_p2_e0"),
				Text("hi").ID("r2_p2_t1"),
				Text("").ID("r2_p2_e2"),
				Text("yo").ID("r2_p2_t3"),
			).ID("r2_p2_scope")),
			240, 140, 1, true,
		)
		defer hc.Close()

		scope := roLookupNode(t, hc, "r2_p2_scope")
		hc.Focus(uint64(scope.id))
		hc.Settle()

		// Starting from no selection with leading empty Text(""): single Shift+Right selects "h" (no deadlock!).
		roSendKey(hc, KeyRight, ModifierShift, false)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "h" {
			t.Fatalf("Shift+Right with leading empty text = %q (ok=%v), want 'h'", snap.PlainText, ok)
		}
		// Continue Shift+Right through "i", skipping middle empty Text(""), into "yo" and past end (hits nextNonEmptySelectionParticipant == -1).
		roSendKey(hc, KeyRight, ModifierShift, false) // "hi"
		roSendKey(hc, KeyRight, ModifierShift, false) // crosses to t3@0 (skipping empty e2)
		roSendKey(hc, KeyRight, ModifierShift, false) // selects "y"
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "hi\ny" {
			t.Fatalf("Shift+Right across middle empty text = %q (ok=%v), want 'hi\\ny'", snap.PlainText, ok)
		}
		roSendKey(hc, KeyRight, ModifierShift, false) // selects "yo"
		roSendKey(hc, KeyRight, ModifierShift, false) // clamped at end (nextNonEmptySelectionParticipant == -1)
		// Shift+Left back skips middle empty e2 cleanly.
		roSendKey(hc, KeyLeft, ModifierShift, false) // "y"
		roSendKey(hc, KeyLeft, ModifierShift, false) // t3@0
		roSendKey(hc, KeyLeft, ModifierShift, false) // t1@2 (skipping e2)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "hi" {
			t.Fatalf("Shift+Left across middle empty text = %q (ok=%v), want 'hi'", snap.PlainText, ok)
		}

		// Word-step (Shift+Ctrl+Right/Left via linux keymap) skips middle empty node and clamps at ends.
		dispatchWord := func(k KeyName) {
			hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
			defer hc.win.input.leaveInputDispatch()
			if !hc.win.dispatchKeyL16ReadOnlySelectionForOS(
				hc.win.pipeline.tree, scope.id, hc.win.focus.pendingSeq,
				KeyEvent{Key: k, Modifiers: ModifierControl | ModifierShift}, "linux",
			) {
				t.Fatalf("word-step key %q not handled", k)
			}
		}
		dispatchWord(KeyRight) // from t1@2 crosses empty e2 -> t3@"yo" end
		dispatchWord(KeyRight) // clamped at t3 end
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "hi\nyo" {
			t.Fatalf("Shift+Ctrl+Right across middle empty text = %q (ok=%v), want 'hi\\nyo'", snap.PlainText, ok)
		}
		dispatchWord(KeyLeft) // t3@0
		dispatchWord(KeyLeft) // crosses empty e2 -> t1@0
		dispatchWord(KeyLeft) // clamped at t1@0 (leading empty e1 not entered)
		hc.Settle()
		if hc.win.textSel.active {
			t.Fatal("Shift+Ctrl+Left back to anchor must collapse to empty selection")
		}

		// Vertical-step (Shift+Down/Up) skips middle empty node and clamps at first/last non-empty nodes.
		roSendKey(hc, KeyRight, ModifierShift, false) // "h"
		roSendKey(hc, KeyDown, ModifierShift, false)  // crosses empty e2 -> t3
		roSendKey(hc, KeyDown, ModifierShift, false)  // clamped at t3 end
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "hi\nyo" {
			t.Fatalf("Shift+Down across middle empty text = %q (ok=%v), want 'hi\\nyo'", snap.PlainText, ok)
		}
		roSendKey(hc, KeyUp, ModifierShift, false) // crosses empty e2 -> t1
		roSendKey(hc, KeyUp, ModifierShift, false) // clamped at t1@0
		hc.Settle()
		if hc.win.textSel.active {
			t.Fatal("Shift+Up clamped to t1@0 (anchor) must collapse cleanly without entering leading empty node")
		}

		// All-empty scope must gracefully no-op without panic (both Shift+Right and Mod+A selectAllInScope).
		hcAllEmpty := newROSelHC(SelectionScope(Column(Text(""), Text("")).ID("r2_p2_all_empty")), 200, 80, 1, true)
		defer hcAllEmpty.Close()
		allEmptyScope := roLookupNode(t, hcAllEmpty, "r2_p2_all_empty")
		hcAllEmpty.Focus(uint64(allEmptyScope.id))
		hcAllEmpty.Settle()
		roSendKey(hcAllEmpty, KeyRight, ModifierShift, false)
		hcAllEmpty.Settle()
		if hcAllEmpty.win.textSel.active {
			t.Fatal("all-empty scope must not activate selection")
		}
		hcAllEmpty.win.selectAllInScope(allEmptyScope)
		if hcAllEmpty.win.textSel.active {
			t.Fatal("selectAllInScope on all-empty scope must leave selection inactive")
		}

		// R3 P1-2: Leading & trailing empty text nodes [Text(""), Text("Alpha\nBeta"), Text("")]:
		// Mod+A, DocEnd + Shift+Home/Shift+Up, and DocStart + Shift+End must all land on non-empty node.
		hcPad := newROSelHC(
			SelectionScope(Column(
				Text("").ID("r3_pad_e0"),
				Text("Alpha\nBeta").ID("r3_pad_mid"),
				Text("").ID("r3_pad_e2"),
			).ID("r3_pad_scope")),
			240, 140, 1, true,
		)
		defer hcPad.Close()
		padScope := roLookupNode(t, hcPad, "r3_pad_scope")
		padMid := roLookupNode(t, hcPad, "r3_pad_mid")
		hcPad.Focus(uint64(padScope.id))
		hcPad.Settle()
		dispatchPadOS := func(ev KeyEvent) {
			hcPad.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
			defer hcPad.win.input.leaveInputDispatch()
			if !hcPad.win.dispatchKeyL16ReadOnlySelectionForOS(
				hcPad.win.pipeline.tree, padScope.id, hcPad.win.focus.pendingSeq, ev, "linux",
			) {
				t.Fatalf("expected L16 to handle %+v on padded scope", ev)
			}
		}
		// Mod+A selects mid@0..len("Alpha\nBeta") directly without parking on leading/trailing empty nodes.
		dispatchPadOS(KeyEvent{Key: "a", Modifiers: ModifierControl})
		if hcPad.win.textSel.anchor.nodeID != padMid.id || hcPad.win.textSel.anchor.offset != 0 ||
			hcPad.win.textSel.focus.nodeID != padMid.id || hcPad.win.textSel.focus.offset != len("Alpha\nBeta") {
			t.Fatalf("Mod+A on padded scope parked on empty node: anchor=%+v focus=%+v want mid=%d",
				hcPad.win.textSel.anchor, hcPad.win.textSel.focus, padMid.id)
		}
		// DocEnd parks at padMid end (not trailing empty e2); immediate Shift+Home moves to "Beta" start (6).
		hcPad.win.clearTextSelection()
		dispatchPadOS(KeyEvent{Key: KeyEnd, Modifiers: ModifierControl | ModifierShift})
		if hcPad.win.textSel.focus.nodeID != padMid.id || hcPad.win.textSel.focus.offset != len("Alpha\nBeta") {
			t.Fatalf("DocEnd parked on empty node: focus=%+v want mid@%d", hcPad.win.textSel.focus, len("Alpha\nBeta"))
		}
		dispatchPadOS(KeyEvent{Key: KeyHome, Modifiers: ModifierShift})
		if hcPad.win.textSel.focus.nodeID != padMid.id || hcPad.win.textSel.focus.offset != len("Alpha\n") {
			t.Fatalf("Shift+Home after DocEnd = %+v, want mid@%d", hcPad.win.textSel.focus, len("Alpha\n"))
		}
		// DocEnd then Shift+Up lands on line 0 ("Alpha") of padMid.
		dispatchPadOS(KeyEvent{Key: KeyEnd, Modifiers: ModifierControl | ModifierShift})
		dispatchPadOS(KeyEvent{Key: KeyUp, Modifiers: ModifierShift})
		if hcPad.win.textSel.focus.nodeID != padMid.id || hcPad.win.textSel.focus.offset > len("Alpha") {
			t.Fatalf("Shift+Up after DocEnd = %+v, want inside line 0 of mid", hcPad.win.textSel.focus)
		}
		// DocStart from non-zero anchor parks at padMid@0 (not leading empty e0); Shift+End reaches "Alpha" end.
		hcPad.Run(func(any) {
			(&Cx{app: hcPad.win.app, win: hcPad.win}).SetReadOnlyTextSelection(padScope.id,
				TextSelectionBoundary{NodeID: padMid.id, Offset: len("Alpha\nBeta")},
				TextSelectionBoundary{NodeID: padMid.id, Offset: len("Alpha\n")},
			)
		})
		hcPad.Settle()
		dispatchPadOS(KeyEvent{Key: KeyHome, Modifiers: ModifierControl | ModifierShift})
		if hcPad.win.textSel.focus.nodeID != padMid.id || hcPad.win.textSel.focus.offset != 0 {
			t.Fatalf("DocStart parked on empty node: focus=%+v want mid@0", hcPad.win.textSel.focus)
		}
		dispatchPadOS(KeyEvent{Key: KeyEnd, Modifiers: ModifierShift})
		if hcPad.win.textSel.focus.nodeID != padMid.id || hcPad.win.textSel.focus.offset != len("Alpha") {
			t.Fatalf("Shift+End after DocStart = %+v, want mid@%d", hcPad.win.textSel.focus, len("Alpha"))
		}
	})

	t.Run("P1_3_EscapeCancelsLiveZeroWidthDragWhenFocusMovedOrBlurred", func(t *testing.T) {
		hc := newROSelHC(
			Column(
				SelectionScope(Column(
					Text("Drag here").ID("r2_p3_txt").Style(NewStyle().Width(160).Height(24).Build()),
				).ID("r2_p3_scope")),
				Div(Text("OtherBtn")).ID("r2_p3_btn").Focusable(true).Style(NewStyle().Height(24).Build()),
			),
			240, 120, 1, true,
		)
		defer hc.Close()

		txt := roLookupNode(t, hc, "r2_p3_txt")
		btn := roLookupNode(t, hc, "r2_p3_btn")
		pt := Point{X: txt.bounds.X + 8, Y: txt.bounds.Y + 10}
		hasROCap := func() bool {
			sess := roFindMouseSession(hc)
			return sess != nil && sess.capture.isReadOnlySelection()
		}

		// (a) Focus moved to another non-editable button while zero-width drag is live -> Escape cancels drag & keeps btn focused!
		roSendMouseDown(hc, pt, ModifierNone, 1)
		hc.Settle()
		hc.Focus(uint64(btn.id))
		hc.Settle()
		if !hc.win.hasLiveReadOnlySelectionDrag() || !hasROCap() || hc.FocusedNode() != uint64(btn.id) {
			t.Fatalf("setup failed: drag=%v cap=%v focus=%d", hc.win.hasLiveReadOnlySelectionDrag(), hasROCap(), hc.FocusedNode())
		}
		roSendKey(hc, KeyEscape, ModifierNone, false)
		hc.Settle()
		if hc.win.hasLiveReadOnlySelectionDrag() || hasROCap() {
			t.Fatalf("Escape with focus on other button failed to cancel live zero-width drag: drag=%v cap=%v",
				hc.win.hasLiveReadOnlySelectionDrag(), hasROCap())
		}
		if hc.FocusedNode() != uint64(btn.id) {
			t.Fatalf("Escape cancelling live drag erroneously blurred other button: focus=%d want %d", hc.FocusedNode(), btn.id)
		}
		roSendMouseUp(hc, pt)

		// (b) Window focus completely blurred (focusedID == 0) while zero-width drag is live -> Escape STILL cancels drag!
		roSendMouseDown(hc, pt, ModifierNone, 1)
		hc.Settle()
		hc.Blur()
		hc.Settle()
		if !hc.win.hasLiveReadOnlySelectionDrag() || !hasROCap() || hc.FocusedNode() != 0 {
			t.Fatalf("blurred setup failed: drag=%v cap=%v focus=%d", hc.win.hasLiveReadOnlySelectionDrag(), hasROCap(), hc.FocusedNode())
		}
		roSendKey(hc, KeyEscape, ModifierNone, false)
		hc.Settle()
		if hc.win.hasLiveReadOnlySelectionDrag() || hasROCap() {
			t.Fatalf("Escape with blurred focus failed to cancel live zero-width drag: drag=%v cap=%v",
				hc.win.hasLiveReadOnlySelectionDrag(), hasROCap())
		}
		roSendMouseUp(hc, pt)
	})

	t.Run("P1_4_SoftWrapRightEdgeAffinityNormalization", func(t *testing.T) {
		hc := newROSelHC(
			SelectionScope(Column(
				Text("alpha beta gamma delta epsilon zeta").ID("r2_p4_soft").Style(NewStyle().Width(90).Build()),
			).ID("r2_p4_scope")),
			200, 160, 1, true,
		)
		defer hc.Close()

		scope := roLookupNode(t, hc, "r2_p4_scope")
		soft := roLookupNode(t, hc, "r2_p4_soft")
		hc.win.pipeline.ensureTextParagraphForBounds(soft, 1)
		if len(soft.cold.text.para.Lines) < 2 {
			t.Fatalf("expected >=2 soft-wrapped lines, got %d", len(soft.cold.text.para.Lines))
		}
		line0 := &soft.cold.text.para.Lines[0]
		contentX, contentY, availW := textContentBox(soft)
		originX, lineTop, lineH, _ := richLineMetrics(soft.cold.text, line0, contentX, contentY, availW, 1)

		// Click far right edge of soft-wrapped line 0 -> hitTestScopeParticipants normalizes Strong->Before.
		rightEdgeWin := Point{X: originX + line0.Width + 40, Y: lineTop + lineH*0.5}
		hit := hc.win.pipeline.hitTestScopeParticipants(scope, rightEdgeWin)
		if !hit.found || hit.offset != line0.End || hit.affinity != text.AffinityBefore || !hit.softLineEnd {
			t.Fatalf("soft-wrap right-edge hit = (found=%v off=%d want %d aff=%v want AffinityBefore softEnd=%v)",
				hit.found, hit.offset, line0.End, hit.affinity, hit.softLineEnd)
		}
		// readOnlyLineOffsetAtFlowX at far right edge of line 0 also normalizes Strong->Before.
		offAtX, affAtX, softEndAtX := hc.win.pipeline.readOnlyLineOffsetAtFlowX(soft, 0, originX+line0.Width+40)
		if offAtX != line0.End || affAtX != text.AffinityBefore || !softEndAtX {
			t.Fatalf("readOnlyLineOffsetAtFlowX right edge = (%d, %v, %v), want (%d, AffinityBefore, true)",
				offAtX, affAtX, softEndAtX, line0.End)
		}
		// Subsequent Shift+Home from that normalized line-0-end point stays on line 0 (returns to 0, NOT line 1 start).
		if edge, _, _ := hc.win.pipeline.readOnlyLineEdge(soft, hit.offset, hit.affinity, hit.softLineEnd, false); edge != 0 {
			t.Fatalf("readOnlyLineEdge(start) after right-edge hit = %d, want 0", edge)
		}

		// R3 P1-3: Mixed-BiDi soft wrap where line 0 ends with an RTL word inside an LTR paragraph.
		// Before X != Strong X at line0.End: normalizeSoftWrapLineEnd preserves Strong + softLineEnd=true
		// so CaretXAffinity stays on the clicked outer right edge while keeping line 0 ownership and full bytes.
		bidiText := "abשלוםשלוםשלום"
		hcBidi := newROSelHC(
			SelectionScope(Column(
				Text(bidiText).ID("r3_bidi_soft").Style(NewStyle().Width(55).OverflowWrap(OverflowWrapBreakWord).Build()),
			).ID("r3_bidi_scope")),
			200, 160, 1, true,
		)
		defer hcBidi.Close()
		bidiScope := roLookupNode(t, hcBidi, "r3_bidi_scope")
		bidiSoft := roLookupNode(t, hcBidi, "r3_bidi_soft")
		hcBidi.win.pipeline.ensureTextParagraphForBounds(bidiSoft, 1)
		bidiPara := bidiSoft.cold.text.para
		if bidiPara == nil || len(bidiPara.Lines) < 2 {
			t.Fatalf("expected >=2 soft-wrapped lines for mixed-BiDi text, got %v", bidiPara)
		}
		bLine0 := &bidiPara.Lines[0]
		bLine1 := &bidiPara.Lines[1]
		if bLine1.Start != bLine0.End {
			t.Fatalf("expected soft wrap at line 0 end (%d), got line 1 start (%d)", bLine0.End, bLine1.Start)
		}
		strongX := bLine0.CaretXAffinity(bLine0.End, text.AffinityStrong)
		beforeX := bLine0.CaretXAffinity(bLine0.End, text.AffinityBefore)
		if strongX == beforeX {
			t.Fatalf("mixed-BiDi precondition failed: line0=%q strongX=%v == beforeX=%v",
				bidiText[bLine0.Start:bLine0.End], strongX, beforeX)
		}
		bContentX, bContentY, bAvailW := textContentBox(bidiSoft)
		bOriginX, bLineTop, bLineH, _ := richLineMetrics(bidiSoft.cold.text, bLine0, bContentX, bContentY, bAvailW, 1)
		bRightEdge := Point{X: bOriginX + bLine0.Width + 40, Y: bLineTop + bLineH*0.5}
		bHit := hcBidi.win.pipeline.hitTestScopeParticipants(bidiScope, bRightEdge)
		if !bHit.found || bHit.offset != bLine0.End || bHit.affinity != text.AffinityStrong || !bHit.softLineEnd {
			t.Fatalf("mixed-BiDi right-edge hit = (%+v), want off=%d aff=Strong softLineEnd=true", bHit, bLine0.End)
		}
		if li := textSoftLineIndexForOffset(bidiPara, bHit.offset, bHit.affinity, bHit.softLineEnd); li != 0 {
			t.Fatalf("mixed-BiDi softLineEnd mapped to line %d, want 0", li)
		}
		// readOnlyCaretFlowX stays at outer right edge (strongX), NOT inner edge (beforeX).
		wantWinX := bOriginX + strongX
		if gotWinX := hcBidi.win.pipeline.readOnlyCaretFlowX(bidiSoft, bHit.offset, bHit.affinity, bHit.softLineEnd); math.Abs(float64(gotWinX-wantWinX)) > 0.5 {
			t.Fatalf("mixed-BiDi readOnlyCaretFlowX = %v, want outer edge %v (beforeX=%v)", gotWinX, wantWinX, bOriginX+beforeX)
		}
		// textOffsetLineRectInContentCoords reveals line 0 (not line 1) at outer edge X.
		if revealR, ok := hcBidi.win.pipeline.textOffsetLineRectInContentCoords(bidiSoft, bHit.offset, bHit.affinity, bHit.softLineEnd, 1); !ok || math.Abs(float64(revealR.Y-bLineTop)) > 0.5 || math.Abs(float64(revealR.X-wantWinX)) > 0.5 {
			t.Fatalf("mixed-BiDi reveal rect = %+v (ok=%v), want X=%v Y=%v", revealR, ok, wantWinX, bLineTop)
		}
		// Drag from start of line 0 to outer right edge -> full trailing RTL word selected + Shift+Down tracks outer column into line 1.
		hcBidi.Focus(uint64(bidiScope.id))
		hcBidi.Settle()
		roSendMouseDown(hcBidi, Point{X: bOriginX + 1, Y: bLineTop + bLineH*0.5}, ModifierNone, 1)
		roSendMouseMove(hcBidi, bRightEdge, PointerButtonsPrimary)
		roSendMouseUp(hcBidi, bRightEdge)
		hcBidi.Settle()
		if snap, ok := roSemTree(hcBidi).TextSelection(); !ok || snap.PlainText != bidiText[bLine0.Start:bLine0.End] {
			t.Fatalf("mixed-BiDi drag selection = %q (ok=%v), want full line 0 %q", snap.PlainText, ok, bidiText[bLine0.Start:bLine0.End])
		}
		if !hcBidi.win.textSel.focusSoftLineEnd || hcBidi.win.textSel.focusAffinity != text.AffinityStrong {
			t.Fatalf("mixed-BiDi drag state: aff=%v softEnd=%v, want Strong/true",
				hcBidi.win.textSel.focusAffinity, hcBidi.win.textSel.focusSoftLineEnd)
		}
		roSendKey(hcBidi, KeyDown, ModifierShift, false)
		hcBidi.Settle()
		wantLine1Off, _, _ := hcBidi.win.pipeline.readOnlyLineOffsetAtFlowX(bidiSoft, 1, wantWinX)
		innerLine1Off, _, _ := hcBidi.win.pipeline.readOnlyLineOffsetAtFlowX(bidiSoft, 1, bOriginX+beforeX)
		if wantLine1Off == innerLine1Off {
			t.Fatalf("mixed-BiDi Shift+Down column discrimination failed: outer=%d == inner=%d", wantLine1Off, innerLine1Off)
		}
		if hcBidi.win.textSel.focus.offset != wantLine1Off {
			t.Fatalf("mixed-BiDi Shift+Down from outer right edge landed at %d, want outer-column offset %d (inner=%d)",
				hcBidi.win.textSel.focus.offset, wantLine1Off, innerLine1Off)
		}
		// readOnlyLineEdge(end=true) on mixed-BiDi line 0 preserves AffinityStrong + softLineEnd=true.
		if endOff, endAff, endSoft := hcBidi.win.pipeline.readOnlyLineEdge(bidiSoft, 0, text.AffinityStrong, false, true); endOff != bLine0.End || endAff != text.AffinityStrong || !endSoft {
			t.Fatalf("mixed-BiDi readOnlyLineEdge(end) = (%d, %v, %v), want (%d, Strong, true)",
				endOff, endAff, endSoft, bLine0.End)
		}
	})

	t.Run("P2_Polish_KeepGoalRefClearCrossHScrollGoalXAndTransparentHostOpacity0", func(t *testing.T) {
		// P2-1: keepGoal && w.textSel.active — vertical key collapsing selection to empty must NOT retain stale hasGoalX.
		var scopeRef Ref
		hc := newROSelHC(
			SelectionScope(Column(
				Text("first line").ID("r2_p21_t1").Style(NewStyle().Width(140).Height(22).Build()),
				Text("second line").ID("r2_p21_t2").Style(NewStyle().Width(140).Height(22).Build()),
			).ID("r2_p21_scope").Ref(&scopeRef)),
			220, 120, 1, true,
		)
		defer hc.Close()
		sNode := roLookupNode(t, hc, "r2_p21_scope")
		t1 := roLookupNode(t, hc, "r2_p21_t1")
		t2 := roLookupNode(t, hc, "r2_p21_t2")
		hc.Focus(uint64(sNode.id))
		hc.Settle()
		// Select [t1@0 -> t2@0] then press Shift+Up -> focus lands on t1@0 (collapses to empty) -> hasGoalX must stay false!
		hc.Run(func(any) {
			scopeRef.SetReadOnlyTextSelection(&Cx{app: hc.win.app, win: hc.win},
				TextSelectionBoundary{NodeID: t1.id, Offset: 0},
				TextSelectionBoundary{NodeID: t2.id, Offset: 0},
			)
		})
		hc.Settle()
		roSendKey(hc, KeyUp, ModifierShift, false)
		hc.Settle()
		if hc.win.textSel.active || hc.win.textSel.hasGoalX {
			t.Fatalf("P2-1: collapsed vertical selection retained active=%v hasGoalX=%v", hc.win.textSel.active, hc.win.textSel.hasGoalX)
		}

		// P2-2: Ref.ClearTextSelection clears live zero-width drag belonging to scopeRef.
		roSendMouseDown(hc, Point{X: t1.bounds.X + 6, Y: t1.bounds.Y + 8}, ModifierNone, 1)
		hc.Settle()
		if !hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatal("expected live zero-width drag before Ref.ClearTextSelection")
		}
		hc.Run(func(any) {
			scopeRef.ClearTextSelection(&Cx{app: hc.win.app, win: hc.win})
		})
		if hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatal("P2-2: Ref.ClearTextSelection failed to clear live zero-width drag for its scope")
		}
		roSendMouseUp(hc, Point{X: t1.bounds.X + 6, Y: t1.bounds.Y + 8})

		// P2-3: Vertical navigation goalX subtracts horizontal ScrollView shift when crossing scrolled containers,
		// verified both via projection helpers and end-to-end Shift+Down / Shift+Up across h-scroll + soft-wrap.
		hCtrl := NewScrollController()
		hcH := newROSelHC(
			SelectionScope(Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: hCtrl,
					Child:      Text("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ").ID("r2_h_top").Style(NewStyle().Width(360).Height(22).Build()),
				}).Style(NewStyle().Width(120).Height(28).Build()),
				Text("alpha beta gamma delta epsilon zeta eta theta").ID("r2_h_bot").Style(NewStyle().Width(120).Build()),
			).ID("r2_h_scope")),
			260, 140, 1, true,
		)
		defer hcH.Close()
		hCtrl.ScrollTo(&Cx{app: hcH.win.app, win: hcH.win}, Point{X: 80}, ScrollOptions{})
		hcH.Settle()
		hScope := roLookupNode(t, hcH, "r2_h_scope")
		topNode := roLookupNode(t, hcH, "r2_h_top")
		botNode := roLookupNode(t, hcH, "r2_h_bot")
		hcH.win.pipeline.ensureTextParagraphForBounds(botNode, 1)
		if len(botNode.cold.text.para.Lines) < 2 {
			t.Fatalf("expected >=2 soft-wrapped lines in r2_h_bot, got %d", len(botNode.cold.text.para.Lines))
		}
		// Caret at offset 15 inside h-scrolled topNode maps to a smaller flow X than unscrolled content X.
		winX := hcH.win.pipeline.readOnlyCaretFlowX(topNode, 15, text.AffinityStrong, false)
		botOff, _, _ := hcH.win.pipeline.readOnlyLineOffsetAtFlowX(botNode, 0, winX)
		if botOff >= 15 {
			t.Fatalf("P2-3: vertical goalX did not subtract horizontal scroll shift: winX=%v botOff=%d (want < 15)", winX, botOff)
		}
		// End-to-end keyboard Shift+Down across h-scrolled topNode into soft-wrapped botNode line 0 -> line 1 -> Shift+Up back to topNode.
		hcH.Focus(uint64(hScope.id))
		hcH.Settle()
		hcH.Run(func(any) {
			(&Cx{app: hcH.win.app, win: hcH.win}).SetReadOnlyTextSelection(hScope.id,
				TextSelectionBoundary{NodeID: topNode.id, Offset: 10},
				TextSelectionBoundary{NodeID: topNode.id, Offset: 15},
			)
		})
		hcH.Settle()
		roSendKey(hcH, KeyDown, ModifierShift, false) // topNode@15 (h-scrolled) -> botNode line 0 at visual winX
		hcH.Settle()
		if hcH.win.textSel.focus.nodeID != botNode.id || hcH.win.textSel.focus.offset != botOff {
			t.Fatalf("P2-3 e2e Shift+Down across h-scroll: focus=%+v, want botNode@%d", hcH.win.textSel.focus, botOff)
		}
		roSendKey(hcH, KeyDown, ModifierShift, false) // botNode line 0 -> soft-wrapped line 1 preserving goalXPx
		hcH.Settle()
		bLine1 := botNode.cold.text.para.Lines[1]
		if hcH.win.textSel.focus.nodeID != botNode.id || hcH.win.textSel.focus.offset < bLine1.Start || hcH.win.textSel.focus.offset > bLine1.End {
			t.Fatalf("P2-3 e2e Shift+Down into soft-wrap line 1: focus=%+v, want in [%d,%d]", hcH.win.textSel.focus, bLine1.Start, bLine1.End)
		}
		roSendKey(hcH, KeyUp, ModifierShift, false) // back to botNode line 0
		roSendKey(hcH, KeyUp, ModifierShift, false) // back into h-scrolled topNode near offset 15 (not unscrolled column!)
		hcH.Settle()
		if hcH.win.textSel.focus.nodeID != topNode.id || hcH.win.textSel.focus.offset < 13 || hcH.win.textSel.focus.offset > 17 {
			t.Fatalf("P2-3 e2e Shift+Up back to h-scrolled topNode: focus=%+v, want near offset 15", hcH.win.textSel.focus)
		}

		// P2-4: Transparent host union bounds / window rect ignore Opacity(0) descendants.
		hcOp := newROSelHC(
			WithID("r2_op_host", SelectionScope(Func(func(*Cx) Element {
				return Column(
					Div().ID("r2_op_zero").Style(NewStyle().Width(200).Height(40).Opacity(0).Build()),
					Div().ID("r2_op_vis").Style(NewStyle().Width(80).Height(20).Build()),
				)
			}))),
			240, 100, 1, true,
		)
		defer hcOp.Close()
		zeroN := roLookupNode(t, hcOp, "r2_op_zero")
		visN := roLookupNode(t, hcOp, "r2_op_vis")
		synth := &RenderNode{kind: kindFunc, children: []*RenderNode{zeroN, visN}}
		if got := nodeVisualUnionBounds(synth); got != visN.bounds {
			t.Fatalf("P2-4: nodeVisualUnionBounds included Opacity(0) child: got=%+v want=%+v", got, visN.bounds)
		}
		if gotWin := nodeVisualUnionWindowRect(hcOp.win.pipeline.tree, synth); gotWin != nodeWindowVisibleRect(hcOp.win.pipeline.tree, visN) {
			t.Fatalf("P2-4: nodeVisualUnionWindowRect included Opacity(0) child: got=%+v", gotWin)
		}
	})
}

func TestReadOnlySelectionR4Regressions(t *testing.T) {
	t.Run("P1_1_InboundExternalDragAbortsROCaptureAndPendingLink", func(t *testing.T) {
		var outerUps int
		hc := newROSelHC(
			Div(
				SelectionScope(Column(
					Text("DragAbortBody").ID("r4_p11_body").Style(NewStyle().Width(180).Height(24).Build()),
					Rich(Span("DragAbortLink").Link(func(*Cx) {})).ID("r4_p11_link").Style(NewStyle().Width(180).Height(24).Build()),
				).ID("r4_p11_scope")),
			).ID("r4_p11_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerUp {
					outerUps++
				}
				return false
			}).OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return false }),
			240, 120, 1, true,
		)
		defer hc.Close()

		body := roLookupNode(t, hc, "r4_p11_body")
		link := roLookupNode(t, hc, "r4_p11_link")
		ptBody := Point{X: body.bounds.X + 10, Y: body.bounds.Y + 10}
		ptLink := Point{X: link.bounds.X + 10, Y: link.bounds.Y + 10}

		// Case A: Inbound OS external drag aborts live read-only selection capture & drag without leaking PointerUp.
		outerUps = 0
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		if sess := roFindMouseSession(hc); sess == nil || !sess.capture.isReadOnlySelection() || !hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatal("expected active RO capture and live drag before inbound external drag")
		}
		_ = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
			Kind:       platform.ExternalDragMove,
			X:          ptBody.X,
			Y:          ptBody.Y,
			Formats:    platform.ClipboardText,
			Allowed:    platform.DragCopy,
			AllowedSet: true,
		})
		if sess := roFindMouseSession(hc); sess != nil && sess.capture.isActive() {
			t.Fatal("inbound external drag failed to clear active RO capture")
		}
		if hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatal("inbound external drag failed to clear live RO selection drag")
		}
		_ = hc.win.deliverExternalDrag(platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
		roSendMouseUp(hc, ptBody)
		if outerUps != 0 {
			t.Fatalf("aborted RO capture after inbound external drag leaked %d PointerUp(s)", outerUps)
		}

		// Case B: Inbound OS external drag clears pendingReadOnlyLink on the pointer session.
		roSendMouseDown(hc, ptLink, ModifierNone, 1)
		if sess := roFindMouseSession(hc); sess == nil || !sess.pendingReadOnlyLink.active {
			t.Fatal("expected pendingReadOnlyLink armed before inbound external drag")
		}
		_ = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
			Kind:       platform.ExternalDragMove,
			X:          ptLink.X,
			Y:          ptLink.Y,
			Formats:    platform.ClipboardText,
			Allowed:    platform.DragCopy,
			AllowedSet: true,
		})
		if sess := roFindMouseSession(hc); sess != nil && sess.pendingReadOnlyLink.active {
			t.Fatal("inbound external drag failed to clear pendingReadOnlyLink")
		}
		_ = hc.win.deliverExternalDrag(platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
		roSendMouseUp(hc, ptLink)
	})

	t.Run("P1_2_ExternalDraggableNotHijackedWhileExternalDropOnlyAllowsSelection", func(t *testing.T) {
		plat := &extDragMockPlatform{}
		root := SelectionScope(Column(
			Div(
				Text("DraggableCard").ID("r4_p12_drag_txt").Style(NewStyle().Width(160).Height(24).Build()),
			).ID("r4_p12_drag_box").Style(NewStyle().Width(180).Height(28).Build()).ExternalDraggable(
				func(*Cx) (DataPackage, DropOperation) {
					return DataPackage{Text: "card", hasText: true}, DropCopy
				}, nil,
			),
			Div(
				Text("DropTargetSelectable").ID("r4_p12_drop_txt").Style(NewStyle().Width(180).Height(24).Build()),
			).ID("r4_p12_drop_box").Style(NewStyle().Width(200).Height(28).Build()).OnExternalDrop(
				DataFormatText, func(*Cx, ExternalDropEvent) bool { return false },
			),
		).ID("r4_p12_scope"))
		hc, _, _ := newExtDragOutTestHC(t, plat, root)

		dragTxt := roLookupNode(t, hc, "r4_p12_drag_txt")
		dropTxt := roLookupNode(t, hc, "r4_p12_drop_txt")

		// Dragging inside ExternalDraggable child starts external drag-out and is NOT hijacked by RO selection.
		startDrag := Point{X: dragTxt.bounds.X + 8, Y: dragTxt.bounds.Y + 10}
		endDrag := Point{X: dragTxt.bounds.X + 40, Y: dragTxt.bounds.Y + 10}
		roSendMouseDown(hc, startDrag, ModifierNone, 1)
		if sess := roFindMouseSession(hc); sess != nil && sess.capture.isReadOnlySelection() {
			t.Fatal("ExternalDraggable child was hijacked by RO selection capture")
		}
		roSendMouseMove(hc, endDrag, PointerButtonsPrimary)
		if plat.calls != 1 {
			t.Fatalf("ExternalDraggable StartExternalDrag calls = %d, want 1", plat.calls)
		}
		if hc.win.textSel.active {
			t.Fatal("ExternalDraggable drag unexpectedly activated RO text selection")
		}
		plat.lastDone(platform.DragCopy)
		roSendMouseUp(hc, endDrag)
		hc.Settle()

		// Control: OnExternalDrop-only container inside SelectionScope MUST still allow normal RO text selection.
		startDrop := Point{X: dropTxt.bounds.X + 2, Y: dropTxt.bounds.Y + 10}
		endDrop := Point{X: dropTxt.bounds.X + 120, Y: dropTxt.bounds.Y + 10}
		roSendMouseDown(hc, startDrop, ModifierNone, 1)
		roSendMouseMove(hc, endDrop, PointerButtonsPrimary)
		roSendMouseUp(hc, endDrop)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText == "" {
			t.Fatalf("OnExternalDrop-only container blocked RO text selection: snap=%+v ok=%v", snap, ok)
		}
	})

	t.Run("P2_1_MixedBiDiNonSoftLineEndAndDocEndSelectAllPreserveStrongAffinity", func(t *testing.T) {
		bidiHard := "abשלום\ncd"
		bidiTail := "efשלום"
		hCtrl := NewScrollController()
		hc := newROSelHC(
			SelectionScope(Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: hCtrl,
					Child: Column(
						Text(bidiHard).ID("r4_bidi_hard").Style(NewStyle().Width(240).Build()),
						Text(bidiTail).ID("r4_bidi_tail").Style(NewStyle().Width(240).Build()),
					),
				}).Style(NewStyle().Width(160).Height(90).Build()),
				Text("").ID("r4_bidi_empty").Style(NewStyle().Width(80).Height(20).Build()),
			).ID("r4_bidi_scope")),
			260, 140, 1, true,
		)
		defer hc.Close()

		scope := roLookupNode(t, hc, "r4_bidi_scope")
		hardNode := roLookupNode(t, hc, "r4_bidi_hard")
		tailNode := roLookupNode(t, hc, "r4_bidi_tail")
		emptyNode := roLookupNode(t, hc, "r4_bidi_empty")
		hc.win.pipeline.ensureTextParagraphForBounds(hardNode, 1)
		hc.win.pipeline.ensureTextParagraphForBounds(tailNode, 1)

		// Preconditions: both hard-break line 0 and single-line tail have Strong X != Before X at line.End.
		hLine0 := &hardNode.cold.text.para.Lines[0]
		tLine0 := &tailNode.cold.text.para.Lines[0]
		hStrongX := hLine0.CaretXAffinity(hLine0.End, text.AffinityStrong)
		hBeforeX := hLine0.CaretXAffinity(hLine0.End, text.AffinityBefore)
		tStrongX := tLine0.CaretXAffinity(tLine0.End, text.AffinityStrong)
		tBeforeX := tLine0.CaretXAffinity(tLine0.End, text.AffinityBefore)
		if hStrongX == hBeforeX || tStrongX == tBeforeX {
			t.Fatalf("mixed-BiDi non-soft precondition failed: hard(%v vs %v) tail(%v vs %v)",
				hStrongX, hBeforeX, tStrongX, tBeforeX)
		}

		// 1. readOnlyLineEdge(end=true) on hard-break line 0 returns AffinityStrong (outer edge, no bounce inward).
		endOff, endAff, endSoft := hc.win.pipeline.readOnlyLineEdge(hardNode, 0, text.AffinityStrong, false, true)
		if endOff != hLine0.End || endAff != text.AffinityStrong || endSoft {
			t.Fatalf("hard-break readOnlyLineEdge(end) = (%d, %v, %v), want (%d, Strong, false)",
				endOff, endAff, endSoft, hLine0.End)
		}
		hContentX, hContentY, hAvailW := textContentBox(hardNode)
		hOriginX, _, _, _ := richLineMetrics(hardNode.cold.text, hLine0, hContentX, hContentY, hAvailW, 1)
		if gotX := hc.win.pipeline.readOnlyCaretFlowX(hardNode, endOff, endAff, endSoft); math.Abs(float64(gotX-(hOriginX+hStrongX))) > 0.5 {
			t.Fatalf("hard-break end CaretFlowX = %v, want outer %v (before=%v)", gotX, hOriginX+hStrongX, hOriginX+hBeforeX)
		}

		// 2. Empty 0-line paragraph readOnlyLineEdge(end=true) also returns AffinityStrong.
		origEmptyPara := emptyNode.cold.text.para
		emptyNode.cold.text.para = &text.Paragraph{}
		if eOff, eAff, eSoft := hc.win.pipeline.readOnlyLineEdge(emptyNode, 0, text.AffinityStrong, false, true); eOff != 0 || eAff != text.AffinityStrong || eSoft {
			t.Fatalf("empty paragraph readOnlyLineEdge(end) = (%d, %v, %v), want (0, Strong, false)", eOff, eAff, eSoft)
		}
		emptyNode.cold.text.para = origEmptyPara

		hc.Focus(uint64(scope.id))
		hc.Settle()
		dispatchLinux := func(ev KeyEvent) {
			hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
			defer hc.win.input.leaveInputDispatch()
			if !hc.win.dispatchKeyL16ReadOnlySelectionForOS(hc.win.pipeline.tree, scope.id, hc.win.focus.pendingSeq, ev, "linux") {
				t.Fatalf("expected L16 to handle %+v", ev)
			}
		}

		tContentX, tContentY, tAvailW := textContentBox(tailNode)
		tOriginX, _, _, _ := richLineMetrics(tailNode.cold.text, tLine0, tContentX, tContentY, tAvailW, 1)
		wantTailOuterX := tOriginX + tStrongX

		// 3. selectAllInScope (Mod+A) sets focusAffinity=AffinityStrong -> outer edge X.
		dispatchLinux(KeyEvent{Key: "a", Modifiers: ModifierControl})
		if hc.win.textSel.focus.nodeID != tailNode.id || hc.win.textSel.focusAffinity != text.AffinityStrong {
			t.Fatalf("selectAllInScope mixed-BiDi focus=(%d, %v), want (%d, Strong)",
				hc.win.textSel.focus.nodeID, hc.win.textSel.focusAffinity, tailNode.id)
		}
		if revealR, ok := hc.win.pipeline.textOffsetLineRectInContentCoords(tailNode, hc.win.textSel.focus.offset, hc.win.textSel.focusAffinity, hc.win.textSel.focusSoftLineEnd, 1); !ok || math.Abs(float64(revealR.X-wantTailOuterX)) > 0.5 {
			t.Fatalf("selectAllInScope reveal X = %v (ok=%v), want outer %v (before=%v)", revealR.X, ok, wantTailOuterX, tOriginX+tBeforeX)
		}

		// 4. roKeyMoveDocEnd (Ctrl+Shift+End) preserves AffinityStrong and outer edge reveal/goalX.
		hc.win.clearTextSelection()
		dispatchLinux(KeyEvent{Key: KeyEnd, Modifiers: ModifierControl | ModifierShift})
		if hc.win.textSel.focus.nodeID != tailNode.id || hc.win.textSel.focusAffinity != text.AffinityStrong {
			t.Fatalf("DocEnd mixed-BiDi focus=(%d, %v), want (%d, Strong)",
				hc.win.textSel.focus.nodeID, hc.win.textSel.focusAffinity, tailNode.id)
		}
		// 5. stepReadOnlyVerticalLine clamping downward at last non-empty participant keeps AffinityStrong & outer goalX.
		dispatchLinux(KeyEvent{Key: KeyDown, Modifiers: ModifierShift})
		if hc.win.textSel.focus.nodeID != tailNode.id || hc.win.textSel.focusAffinity != text.AffinityStrong {
			t.Fatalf("Shift+Down clamp at mixed-BiDi DocEnd focus=(%d, %v), want (%d, Strong)",
				hc.win.textSel.focus.nodeID, hc.win.textSel.focusAffinity, tailNode.id)
		}
		if math.Abs(float64(hc.win.textSel.goalXPx-wantTailOuterX)) > 0.5 {
			t.Fatalf("Shift+Down clamp mixed-BiDi goalXPx = %v, want outer %v (before=%v)",
				hc.win.textSel.goalXPx, wantTailOuterX, tOriginX+tBeforeX)
		}
	})

	t.Run("P2_2_MovePanicClearsPendingReadOnlyLink", func(t *testing.T) {
		panicOnMove := false
		hc := newROSelHC(
			Div(
				SelectionScope(Column(
					Rich(Span("PanicLink").Link(func(*Cx) {})).ID("r4_p22_link").Style(NewStyle().Width(160).Height(24).Build()),
				).ID("r4_p22_scope")),
			).ID("r4_p22_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if panicOnMove && ev.Phase == PointerMove {
					panic("r4-move-panic-boom")
				}
				return false
			}),
			240, 100, 1, true,
		)
		defer hc.Close()

		link := roLookupNode(t, hc, "r4_p22_link")
		ptLink := Point{X: link.bounds.X + 8, Y: link.bounds.Y + 10}
		roSendMouseDown(hc, ptLink, ModifierNone, 1)
		if sess := roFindMouseSession(hc); sess == nil || !sess.pendingReadOnlyLink.active {
			t.Fatal("expected pendingReadOnlyLink active before PointerMove panic")
		}
		panicOnMove = true
		var caught any
		func() {
			defer func() { caught = recover() }()
			roSendMouseMove(hc, Point{X: ptLink.X + 2, Y: ptLink.Y}, PointerButtonsPrimary)
		}()
		panicOnMove = false
		if caught == nil {
			t.Fatal("expected PointerMove callback panic to propagate")
		}
		if sess := roFindMouseSession(hc); sess != nil && sess.pendingReadOnlyLink.active {
			t.Fatal("abortDragOnMovePanic failed to clear pendingReadOnlyLink")
		}
		// Further movement past 4px threshold must NOT promote the cleared link into RO selection capture.
		roSendMouseMove(hc, Point{X: ptLink.X + 24, Y: ptLink.Y}, PointerButtonsPrimary)
		if sess := roFindMouseSession(hc); sess != nil && sess.capture.isReadOnlySelection() {
			t.Fatal("stale pendingReadOnlyLink promoted into RO capture after move panic")
		}
		roSendMouseUp(hc, Point{X: ptLink.X + 24, Y: ptLink.Y})
	})
}

func TestReadOnlySelectionM14f25DSeamRegressions(t *testing.T) {
	t.Run("P1_1_Scale2RightHalfAndRotation90VisualDragAndFailClosedZeroScaleAndClip05AndPass2Arbitration", func(t *testing.T) {
		// (a) ScaleEffect(2.0).EffectOrigin(0, 0): clicking/dragging in the visually scaled right half
		// (window X well beyond layout bounds.Width) selects the right half of the text accurately.
		hcScale := newROSelHC(
			WithID("f25d_s2_scope", SelectionScope(
				Div(
					Text("0123456789").ID("f25d_s2_txt").Style(NewStyle().Width(100).Height(24).Build()),
				).Style(NewStyle().Width(100).Height(24).ScaleEffect(2.0).EffectOrigin(0, 0).Build()),
			)),
			260, 100, 1, true,
		)
		defer hcScale.Close()
		s2Txt := roLookupNode(t, hcScale, "f25d_s2_txt")
		hcScale.win.pipeline.ensureTextParagraphForBounds(s2Txt, 1)
		s2Line := &s2Txt.cold.text.para.Lines[0]
		// Visual width is 2x layout line width; pick start at ~50% visual and end near ~95% visual.
		cX, cY, cW := textContentBox(s2Txt)
		oX, lTop, lH, _ := richLineMetrics(s2Txt.cold.text, s2Line, cX, cY, cW, 1)
		xf2 := nodeSameLayerAffine2D(hcScale.win.pipeline.tree, s2Txt)
		midWin, ok1 := xf2.apply(Point{X: oX + s2Line.Width*0.5, Y: lTop + lH*0.5})
		endWin, ok2 := xf2.apply(Point{X: oX + s2Line.Width*0.95, Y: lTop + lH*0.5})
		if !ok1 || !ok2 {
			t.Fatal("failed to project ScaleEffect(2) endpoints")
		}
		if endWin.X <= s2Txt.bounds.X+s2Line.Width {
			t.Fatalf("expected scaled right-half win X (%v) beyond unscaled text end (%v)", endWin.X, s2Txt.bounds.X+s2Line.Width)
		}
		roSendMouseDown(hcScale, midWin, ModifierNone, 1)
		roSendMouseMove(hcScale, endWin, PointerButtonsPrimary)
		roSendMouseUp(hcScale, endWin)
		hcScale.Settle()
		snap2, okSnap2 := roSemTree(hcScale).TextSelection()
		if !okSnap2 || !strings.Contains(snap2.PlainText, "678") {
			t.Fatalf("ScaleEffect(2) right-half drag = %q (ok=%v), want substring '678'", snap2.PlainText, okSnap2)
		}
		// Non-finite window point under 2.5D must Fail-Closed in both Pass 1 and Pass 2.
		if hit := hcScale.win.pipeline.hitTestScopeParticipants(roLookupNode(t, hcScale, "f25d_s2_scope"), Point{X: float32(math.NaN()), Y: 0}); hit.found {
			t.Fatalf("non-finite point under 2.5D must fail closed, got %+v", hit)
		}

		// (b) RotationEffect(math.Pi/2): text laid out horizontally runs vertically in window space;
		// dragging vertically along the visual baseline selects the text cleanly.
		hcRot := newROSelHC(
			WithID("f25d_rot_scope", SelectionScope(
				Div(
					Text("ABCDEFGH").ID("f25d_rot_txt").Style(NewStyle().Width(100).Height(24).Build()),
				).Style(NewStyle().MarginLeft(80).MarginTop(60).Width(100).Height(24).RotationEffect(float32(math.Pi/2)).Build()),
			)),
			260, 220, 1, true,
		)
		defer hcRot.Close()
		rotTxt := roLookupNode(t, hcRot, "f25d_rot_txt")
		hcRot.win.pipeline.ensureTextParagraphForBounds(rotTxt, 1)
		rotLine := &rotTxt.cold.text.para.Lines[0]
		rcX, rcY, rcW := textContentBox(rotTxt)
		roX, rlTop, rlH, _ := richLineMetrics(rotTxt.cold.text, rotLine, rcX, rcY, rcW, 1)
		xfRot := nodeSameLayerAffine2D(hcRot.win.pipeline.tree, rotTxt)
		rotStartWin, okR1 := xfRot.apply(Point{X: roX + 2, Y: rlTop + rlH*0.5})
		rotEndWin, okR2 := xfRot.apply(Point{X: roX + rotLine.Width - 2, Y: rlTop + rlH*0.5})
		if !okR1 || !okR2 {
			t.Fatal("failed to project RotationEffect(pi/2) endpoints")
		}
		if math.Abs(float64(rotEndWin.Y-rotStartWin.Y)) <= math.Abs(float64(rotEndWin.X-rotStartWin.X)) {
			t.Fatalf("expected vertical visual axis after pi/2 rotation: start=%+v end=%+v", rotStartWin, rotEndWin)
		}
		roSendMouseDown(hcRot, rotStartWin, ModifierNone, 1)
		roSendMouseMove(hcRot, rotEndWin, PointerButtonsPrimary)
		roSendMouseUp(hcRot, rotEndWin)
		hcRot.Settle()
		snapRot, okRot := roSemTree(hcRot).TextSelection()
		if !okRot || len(snapRot.PlainText) < 4 {
			t.Fatalf("RotationEffect(pi/2) vertical drag = %q (ok=%v), want >=4 chars", snapRot.PlainText, okRot)
		}

		// (c) ScaleEffect(0) sibling Fail-Closed in BOTH Pass 1 and Pass 2 (plus clipped & scrollable 2.5D ancestor coverage).
		hcZero := newROSelHC(
			SelectionScope(Column(
				Div(
					Text("ZeroCollapsed").ID("f25d_z_txt").Style(NewStyle().Width(100).Height(24).Build()),
				).Style(NewStyle().Width(100).Height(24).ScaleEffect(0).Build()),
				Div(
					Text("LiveSibling").ID("f25d_live_txt").Style(NewStyle().Width(100).Height(24).Build()),
				).Style(NewStyle().MarginTop(30).Width(100).Height(24).Build()),
			).ID("f25d_z_scope")),
			220, 140, 1, true,
		)
		defer hcZero.Close()
		zScope := roLookupNode(t, hcZero, "f25d_z_scope")
		zTxt := roLookupNode(t, hcZero, "f25d_z_txt")
		liveTxt := roLookupNode(t, hcZero, "f25d_live_txt")
		// ScaleEffect(0) must Fail-Closed in hitTestTree and windowToNodeHitPoint.
		if raw := hitTestTree(hcZero.win.pipeline.tree, Point{X: 20, Y: 10}); raw == zTxt {
			t.Fatal("ScaleEffect(0) node must Fail-Closed in hitTestTree")
		}
		if _, ok := windowToNodeHitPoint(hcZero.win.pipeline.tree, zTxt, Point{X: 20, Y: 10}); ok {
			t.Fatal("ScaleEffect(0) node must Fail-Closed in windowToNodeHitPoint")
		}
		// Pass 2 nearest projection right at zTxt's layout origin must skip zTxt and resolve to liveTxt.
		if hit := hcZero.win.pipeline.hitTestScopeParticipants(zScope, Point{X: 20, Y: 10}); !hit.found || hit.node != liveTxt {
			t.Fatalf("Pass 2 must skip ScaleEffect(0) sibling: got hit=%+v want liveTxt(%d)", hit, liveTxt.id)
		}
		// Solo ScaleEffect(0) scope returns found=false (never selects collapsed node).
		hcSoloZero := newROSelHC(
			WithID("f25d_sz_scope", SelectionScope(
				Div(
					Text("SoloZero").ID("f25d_sz_txt").Style(NewStyle().Width(100).Height(24).Build()),
				).Style(NewStyle().Width(100).Height(24).ScaleEffect(0).Build()),
			)),
			200, 100, 1, true,
		)
		defer hcSoloZero.Close()
		szScope := roLookupNode(t, hcSoloZero, "f25d_sz_scope")
		if hit := hcSoloZero.win.pipeline.hitTestScopeParticipants(szScope, Point{X: 20, Y: 10}); hit.found {
			t.Fatalf("solo ScaleEffect(0) scope must fail closed, got %+v", hit)
		}

		// (d) ScaleEffect(0.5) viewport clipping + scrollable 2.5D ancestor clip check:
		// ScrollView viewport width 300 with wider child width 420 fits inside viewport 200 when scaled 0.5x
		// from origin (0,0) -> visual width 150, while real horizontal scroll offset > 0 tests scroll shift.
		sCtrl := NewScrollController()
		hcHalf := newROSelHC(
			WithID("f25d_half_scope", SelectionScope(
				Div(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: sCtrl,
						Child:      Text("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ").ID("f25d_half_txt").Style(NewStyle().Width(420).Height(24).Build()),
					}).Style(NewStyle().Width(300).Height(30).Build()),
				).Style(NewStyle().Width(300).Height(30).ScaleEffect(0.5).EffectOrigin(0, 0).Build()),
			)),
			200, 100, 1, true,
		)
		defer hcHalf.Close()
		sCtrl.ScrollTo(&Cx{app: hcHalf.win.app, win: hcHalf.win}, Point{X: 40}, ScrollOptions{})
		hcHalf.Settle()
		if sCtrl.Offset().X <= 0 {
			t.Fatalf("ScaleEffect(0.5) horizontal scroll precondition failed: offset=%+v (want X > 0)", sCtrl.Offset())
		}
		halfScope := roLookupNode(t, hcHalf, "f25d_half_scope")
		halfTxt := roLookupNode(t, hcHalf, "f25d_half_txt")
		var halfChainBuf [nodeChainStackCap]*RenderNode
		halfChain, has25D := appendSameLayerChain(halfChainBuf[:0], halfTxt)
		visBox, _, okVis := textParticipantVisibleContentBox(hcHalf.win.pipeline.tree, halfChain, has25D, 1)
		if !okVis || !has25D || visBox.Width < 250 || visBox.Width > 305 || visBox.X < 35 {
			t.Fatalf("ScaleEffect(0.5) visible content box should span scrolled 300px viewport (~X=40..340), got %+v has25D=%v ok=%v", visBox, has25D, okVis)
		}
		// Point outside ancestor clip (Y=40 > scaled height 15) must fail hitTestTree and Step 1B direct hit.
		if raw := hitTestTree(hcHalf.win.pipeline.tree, Point{X: 50, Y: 40}); raw == halfTxt {
			t.Fatal("point outside clipped 2.5D ScrollView must not directly hit halfTxt")
		}
		// Non-finite pointer coordinates must fail closed without NaN selection.
		if hit := hcHalf.win.pipeline.hitTestScopeParticipants(halfScope, Point{X: float32(math.NaN()), Y: 6}); hit.found {
			t.Fatalf("NaN pointer must fail closed, got %+v", hit)
		}
		if hit := hcHalf.win.pipeline.hitTestScopeParticipants(halfScope, Point{X: float32(math.Inf(1)), Y: 6}); hit.found {
			t.Fatalf("Inf pointer must fail closed, got %+v", hit)
		}
		// Visual X=120 corresponds to local X=240+40=280 -> compute exact expected offset at 280 and verify it differs from 240.
		hcHalf.win.pipeline.ensureTextParagraphForBounds(halfTxt, 1)
		if halfTxt.cold.text.para == nil || len(halfTxt.cold.text.para.Lines) == 0 {
			t.Fatal("halfTxt paragraph not shaped")
		}
		hContentX, _, hAvailW := textContentBox(halfTxt)
		hOriginX, _, _, _ := richLineMetrics(halfTxt.cold.text, &halfTxt.cold.text.para.Lines[0], hContentX, 0, hAvailW, 1)
		wantOff280, _ := halfTxt.cold.text.para.Lines[0].IndexAtX(280 - hOriginX)
		off240, _ := halfTxt.cold.text.para.Lines[0].IndexAtX(240 - hOriginX)
		if wantOff280 <= off240 {
			t.Fatalf("ScaleEffect(0.5) scroll discrimination precondition failed: wantOff280=%d <= off240=%d", wantOff280, off240)
		}
		if hit := hcHalf.win.pipeline.hitTestScopeParticipants(halfScope, Point{X: 120, Y: 6}); !hit.found || hit.node != halfTxt || hit.offset != wantOff280 {
			t.Fatalf("ScaleEffect(0.5) hit at visual X=120 = %+v, want halfTxt offset=%d (unscrolled X=240 would be %d)", hit, wantOff280, off240)
		}
		// Out-of-clip 2.5D node (positioned completely beyond viewport even after ScaleEffect(0.5)) fails visBox cleanly.
		hcOff := newROSelHC(
			WithID("f25d_off_scope", SelectionScope(
				Div(
					Text("Offscreen25D").ID("f25d_off_txt").Style(NewStyle().Width(80).Height(24).Build()),
				).Style(NewStyle().MarginLeft(500).Width(80).Height(24).ScaleEffect(0.5).EffectOrigin(0, 0).Build()),
			)),
			160, 100, 1, true,
		)
		defer hcOff.Close()
		offTxt := roLookupNode(t, hcOff, "f25d_off_txt")
		var offChainBuf [nodeChainStackCap]*RenderNode
		offChain, offHas25D := appendSameLayerChain(offChainBuf[:0], offTxt)
		if _, _, okOff := textParticipantVisibleContentBox(hcOff.win.pipeline.tree, offChain, offHas25D, 1); okOff {
			t.Fatal("offscreen 2.5D node must have empty clipped visible box")
		}

		// (e) Pass 2 cross-sibling window-space arbitration: ScaleEffect(1.0) vs ScaleEffect(10.0).
		// Gap point is 8px in window Y from the 1.0x sibling, and 22px in window Y from the 10.0x sibling
		// (whose local distance would falsely look like 2.2px < 8px without window-space projection!).
		hcArb := newROSelHC(
			SelectionScope(Column(
				Div(
					Text("NormalOneX").ID("f25d_arb_1x").Style(NewStyle().Width(120).Height(20).Build()),
				).Style(NewStyle().Width(120).Height(20).Build()),
				Div(
					Text("BigTenX").ID("f25d_arb_10x").Style(NewStyle().Width(30).Height(10).Build()),
				).Style(NewStyle().MarginTop(30).Width(30).Height(10).ScaleEffect(10.0).EffectOrigin(0, 0).Build()),
			).ID("f25d_arb_scope")),
			400, 260, 1, true,
		)
		defer hcArb.Close()
		arbScope := roLookupNode(t, hcArb, "f25d_arb_scope")
		arb1x := roLookupNode(t, hcArb, "f25d_arb_1x")
		arb10x := roLookupNode(t, hcArb, "f25d_arb_10x")
		// 1x bottom is Y=20; 10x top is Y=50. Gap point Y=28 is 8px from 1x and 22px from 10x (2.2px local!).
		if hit := hcArb.win.pipeline.hitTestScopeParticipants(arbScope, Point{X: 15, Y: 28}); !hit.found || hit.node != arb1x {
			t.Fatalf("Pass 2 window-space arbitration at Y=28 picked %v (want 1x=%d, not 10x=%d)", hit.node, arb1x.id, arb10x.id)
		}
		// Gap point Y=46 is 26px from 1x and 4px from 10x -> must pick 10x in unified window space.
		if hit := hcArb.win.pipeline.hitTestScopeParticipants(arbScope, Point{X: 15, Y: 46}); !hit.found || hit.node != arb10x {
			t.Fatalf("Pass 2 window-space arbitration at Y=46 picked %v (want 10x=%d)", hit.node, arb10x.id)
		}
	})

	t.Run("P1_1_PrePONRRollbackInvalidatesTextParaAndMarksLayoutDirtyBothDirections", func(t *testing.T) {
		privState := NewState(false)
		opaState := NewState[float32](1.0)
		// Auto-sized text (no fixed Width/Height) with incremental oracle verification enabled:
		// proves restoreRolledBackDynEntry's p.tree.layout.MarkDirty(n.layoutID) actually recomputes
		// plaintext intrinsic bounds on the subsequent clean frame (deleting MarkDirty fails width/oracle).
		hc := newTestCore(t,
			ErrorBoundary(
				func(*Cx) Element {
					panic("enter-fallback-for-redaction-tx")
				},
				func(error, func()) Element {
					return Func(func(cx *Cx) Element {
						txt := Text("TopSecretPayload").ID("f25d_red_txt").
							Paint(PaintBindings{Opacity: opaState})
						if privState.Get(cx) {
							txt = txt.Private()
						}
						return WithID("f25d_red_scope", SelectionScope(Row(txt)))
					})
				},
			),
			withSize(240, 100),
			withVerifyIncremental(true),
		)
		defer hc.Close()
		assertInFrameVerifyClean(t, hc)

		redTxt := roLookupNode(t, hc, "f25d_red_txt")
		redScope := roLookupNode(t, hc, "f25d_red_scope")
		if redTxt.flags&flagInErrorFallback == 0 || redTxt.flags&flagRedacted != 0 || redTxt.cold.text.redacted {
			t.Fatalf("initial fallback state mismatch: flags=%#x tc.redacted=%v", redTxt.flags, redTxt.cold.text.redacted)
		}
		origWidth := redTxt.bounds.Width
		if origWidth < 60 {
			t.Fatalf("auto-sized plaintext width precondition failed: got %v, want >= 60", origWidth)
		}

		// Direction 1: Private false -> true rolls back at beforePublishStepHook(2) ->
		// tc.redacted reverts to false, stale redacted empty para is cleared (nil), and layout is marked dirty
		// so subsequent frame with privState reverted to false restores full intrinsic plaintext width
		// with zero incremental oracle mismatch, and hit-testing right half yields offset > 3.
		privState.Set(true)
		opaState.Set(0.8)
		hc.win.pipeline.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("f25d-pre-ponr-abort-1")
			}
		}
		func() {
			defer func() { _ = recover() }()
			hc.Frame()
		}()
		hc.win.pipeline.beforePublishStepHook = nil
		if (redTxt.flags&flagRedacted != 0) != redTxt.cold.text.redacted || redTxt.cold.text.redacted {
			t.Fatalf("rollback false->true desynced redacted: flagRedacted=%v tc.redacted=%v",
				redTxt.flags&flagRedacted != 0, redTxt.cold.text.redacted)
		}
		if redTxt.cold.text.para != nil {
			t.Fatalf("rollback false->true retained stale redacted empty para: %+v", redTxt.cold.text.para)
		}
		// Revert privState back to false so reconcile sees no prop change on redTxt; only layout.MarkDirty
		// from restoreRolledBackDynEntry triggers re-measurement back to origWidth.
		privState.Set(false)
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
		if math.Abs(float64(redTxt.bounds.Width-origWidth)) > 0.5 {
			t.Fatalf("layout after false->true rollback did not restore plaintext width: got %v, want %v", redTxt.bounds.Width, origWidth)
		}
		// Hit-test right half of text -> must rebuild full plaintext paragraph and yield offset > 3 (not 0).
		if hit := hc.win.pipeline.hitTestScopeParticipants(redScope, Point{X: redTxt.bounds.X + origWidth*0.6, Y: redTxt.bounds.Y + 8}); !hit.found || hit.node != redTxt || hit.offset <= 3 {
			t.Fatalf("hitTest right half after false->true rollback = %+v, want redTxt offset > 3", hit)
		}

		// Commit Private=true cleanly.
		privState.Set(true)
		hc.Settle()
		assertInFrameVerifyClean(t, hc)
		if redTxt.flags&flagRedacted == 0 || !redTxt.cold.text.redacted {
			t.Fatalf("expected committed redacted=true: flag=%v tc=%v", redTxt.flags&flagRedacted != 0, redTxt.cold.text.redacted)
		}

		// Direction 2: Private true -> false rolls back at beforePublishStepHook(2) ->
		// tc.redacted reverts to true, leaked plaintext para is cleared (nil), Inspect stays redacted, and hit-test fails.
		privState.Set(false)
		opaState.Set(0.9)
		hc.win.pipeline.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("f25d-pre-ponr-abort-2")
			}
		}
		func() {
			defer func() { _ = recover() }()
			hc.Frame()
		}()
		hc.win.pipeline.beforePublishStepHook = nil
		if (redTxt.flags&flagRedacted != 0) != redTxt.cold.text.redacted || !redTxt.cold.text.redacted {
			t.Fatalf("rollback true->false desynced redacted: flagRedacted=%v tc.redacted=%v",
				redTxt.flags&flagRedacted != 0, redTxt.cold.text.redacted)
		}
		if redTxt.cold.text.para != nil {
			t.Fatalf("rollback true->false retained leaked plaintext para: %+v", redTxt.cold.text.para)
		}
		info, err := hc.Inspect("f25d_red_txt")
		if err != nil {
			t.Fatalf("Inspect(f25d_red_txt) failed: %v", err)
		}
		if info.Text == nil || !info.Text.Redacted || strings.Contains(info.Text.Content, "TopSecretPayload") {
			t.Fatalf("Inspect leaked plaintext after true->false rollback: %+v text=%+v", info, info.Text)
		}
		if hit := hc.win.pipeline.hitTestScopeParticipants(redScope, Point{X: redTxt.bounds.X + origWidth*0.6, Y: redTxt.bounds.Y + 8}); hit.found {
			t.Fatalf("hitTest after true->false rollback leaked redacted text: %+v", hit)
		}
		// Keep Private=true and run a clean frame to confirm incremental oracle stays 0 mismatch after direction-2 rollback.
		privState.Set(true)
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
	})

	t.Run("P1_2_OverflowHiddenVisibleClipClampsHitAndIndexAtX", func(t *testing.T) {
		longText := "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdefghijklmnopqrstuvwxyz"
		// Long single-line Text (Width 320) clipped by an OverflowHidden parent of Width 80.
		hc := newROSelHC(
			WithID("f25d_ov_scope", SelectionScope(
				Div(
					Text(longText).ID("f25d_ov_txt").Style(NewStyle().Width(320).Height(22).Build()),
				).Style(NewStyle().Width(80).Height(24).OverflowHidden().Build()),
			)),
			360, 100, 1, true,
		)
		defer hc.Close()
		ovScope := roLookupNode(t, hc, "f25d_ov_scope")
		ovTxt := roLookupNode(t, hc, "f25d_ov_txt")
		hc.win.pipeline.ensureTextParagraphForBounds(ovTxt, 1)
		if len(ovTxt.cold.text.para.Lines) != 1 || ovTxt.cold.text.para.Lines[0].Width <= 160 {
			t.Fatalf("OverflowHidden precondition failed: lines=%d width=%v", len(ovTxt.cold.text.para.Lines), ovTxt.cold.text.para.Lines[0].Width)
		}
		// Compute exact visible right-edge offset at X=80 (end of clipped container).
		contentX, _, availW := textContentBox(ovTxt)
		originX, _, _, _ := richLineMetrics(ovTxt.cold.text, &ovTxt.cold.text.para.Lines[0], contentX, 0, availW, 1)
		maxVisOff, _ := ovTxt.cold.text.para.Lines[0].IndexAtX(80 - originX)
		if maxVisOff <= 2 || maxVisOff >= len(longText)-10 {
			t.Fatalf("unexpected visible right edge offset %d for %d-byte text", maxVisOff, len(longText))
		}

		// Pass 2 drag far beyond the clipped box (X=260) MUST clamp to the visible right edge (<= maxVisOff),
		// never selecting invisible clipped tail bytes!
		hitFarRight := hc.win.pipeline.hitTestScopeParticipants(ovScope, Point{X: 260, Y: 10})
		if !hitFarRight.found || hitFarRight.node != ovTxt || hitFarRight.offset > maxVisOff {
			t.Fatalf("OverflowHidden far-right hit = %+v, want ovTxt offset <= %d (must not select clipped tail)", hitFarRight, maxVisOff)
		}
		// Also check end-to-end drag from X=2 to X=260 only selects visible prefix.
		hc.Focus(uint64(ovScope.id))
		hc.Settle()
		roSendMouseDown(hc, Point{X: 2, Y: 10}, ModifierNone, 1)
		roSendMouseMove(hc, Point{X: 260, Y: 10}, PointerButtonsPrimary)
		roSendMouseUp(hc, Point{X: 260, Y: 10})
		hc.Settle()
		snap, ok := roSemTree(hc).TextSelection()
		if !ok || len(snap.PlainText) == 0 || len(snap.PlainText) > maxVisOff {
			t.Fatalf("OverflowHidden drag selected %q (len=%d), want non-empty prefix <= %d bytes", snap.PlainText, len(snap.PlainText), maxVisOff)
		}

		// Empty-line (lineW == 0) branch in clipLineBoxToVisible: inside vs outside horizontal visible box,
		// plus vertical clip-out and self OverflowHidden+BorderWidth padding-box clipping.
		visRect := Rect{X: 10, Y: 10, Width: 60, Height: 20}
		if l, r, _, _, _, _, ok := clipLineBoxToVisible(nil, 25, 12, 0, 14, visRect, nil, false, false, 0, 1); !ok || l != 25 || r != 25 {
			t.Fatalf("empty line inside visible box = (%v,%v,ok=%v), want (25,25,true)", l, r, ok)
		}
		if _, _, _, _, _, _, ok := clipLineBoxToVisible(nil, 80, 12, 0, 14, visRect, nil, false, false, 0, 1); ok {
			t.Fatal("empty line outside visible X box must be clipped out")
		}
		if _, _, _, _, _, _, ok := clipLineBoxToVisible(nil, 25, 40, 20, 14, visRect, nil, false, false, 0, 1); ok {
			t.Fatal("line outside visible Y box must be clipped out")
		}
		if _, _, _, _, _, _, ok := clipLineBoxToVisible(nil, 85, 12, 20, 14, visRect, nil, false, false, 0, 1); ok {
			t.Fatal("non-empty line completely beyond visible right edge must be clipped out")
		}
		if _, _, _, _, _, _, ok := clipLineBoxToVisible(nil, 25, 12, 20, 0, visRect, nil, false, false, 0, 1); ok {
			t.Fatal("zero-height line must be rejected")
		}

		// Text node with self OverflowHidden + BorderWidth clips its own visible content box to paddingBox
		// (both regular and 2.5D paths, plus regular offscreen visWin.Empty() and border-collapsed empty box).
		hcSelf := newROSelHC(
			WithID("f25d_selfclip_scope", SelectionScope(
				Column(
					Text(longText).ID("f25d_selfclip_txt").Style(NewStyle().
						Width(80).Height(24).BorderWidth(10).OverflowHidden().Build()),
					Div(
						Text(longText).ID("f25d_selfclip_25d").Style(NewStyle().
							Width(80).Height(24).BorderWidth(10).OverflowHidden().Build()),
					).Style(NewStyle().Width(80).Height(24).ScaleEffect(1.2).EffectOrigin(0, 0).Build()),
					Text(longText).ID("f25d_selfclip_zero").Style(NewStyle().
						Width(20).Height(20).BorderWidth(12).OverflowHidden().Build()),
					Text("OffReg").ID("f25d_selfclip_off").Style(NewStyle().
						MarginLeft(260).Width(60).Height(20).Build()),
				),
			)),
			200, 140, 1, true,
		)
		defer hcSelf.Close()
		var selfChainBuf [nodeChainStackCap]*RenderNode
		selfTxt := roLookupNode(t, hcSelf, "f25d_selfclip_txt")
		selfChain, selfHas25D := appendSameLayerChain(selfChainBuf[:0], selfTxt)
		selfVis, selfClip, okSelf := textParticipantVisibleContentBox(hcSelf.win.pipeline.tree, selfChain, selfHas25D, 1)
		if !okSelf || selfVis.Width > 60.5 || selfClip != selfVis {
			t.Fatalf("self OverflowHidden+BorderWidth(10) visible/clip width = %+v / %+v (ok=%v), want <= 60", selfVis, selfClip, okSelf)
		}
		self25D := roLookupNode(t, hcSelf, "f25d_selfclip_25d")
		s25Chain, s25Has := appendSameLayerChain(selfChainBuf[:0], self25D)
		s25Vis, s25Clip, okS25 := textParticipantVisibleContentBox(hcSelf.win.pipeline.tree, s25Chain, s25Has, 1)
		if !okS25 || !s25Has || s25Vis.Width > 60.5 || s25Clip != s25Vis {
			t.Fatalf("2.5D self OverflowHidden+BorderWidth(10) = %+v / %+v (ok=%v)", s25Vis, s25Clip, okS25)
		}
		selfZero := roLookupNode(t, hcSelf, "f25d_selfclip_zero")
		szChain, szHas := appendSameLayerChain(selfChainBuf[:0], selfZero)
		if _, _, okSZ := textParticipantVisibleContentBox(hcSelf.win.pipeline.tree, szChain, szHas, 1); okSZ {
			t.Fatal("self OverflowHidden with border >= size/2 must return ok=false")
		}
		selfOff := roLookupNode(t, hcSelf, "f25d_selfclip_off")
		soChain, soHas := appendSameLayerChain(selfChainBuf[:0], selfOff)
		if _, _, okSO := textParticipantVisibleContentBox(hcSelf.win.pipeline.tree, soChain, soHas, 1); okSO {
			t.Fatal("offscreen regular text must return ok=false")
		}
	})

	t.Run("P1_3_HitExtentAndClipRectRejectOffscreenPass1", func(t *testing.T) {
		// Regular (non-2.5D) node placed past viewport right edge: bounds/rounded rect contains winPos,
		// yet viewport clip rejects it across hitTestTree, Step 1B, and Pass 2.
		hcReg := newROSelHC(
			WithID("f25d_p13_reg_scope", SelectionScope(
				Div(
					Text("OffscreenRegular").ID("f25d_p13_reg_txt").Style(NewStyle().MarginLeft(240).Width(100).Height(24).Build()),
				).Style(NewStyle().Width(360).Height(30).Build()),
			)),
			160, 80, 1, true,
		)
		defer hcReg.Close()
		regScope := roLookupNode(t, hcReg, "f25d_p13_reg_scope")
		regTxt := roLookupNode(t, hcReg, "f25d_p13_reg_txt")
		offPt := Point{X: regTxt.bounds.X + 10, Y: regTxt.bounds.Y + 10}
		if !regTxt.bounds.Contains(offPt) {
			t.Fatalf("precondition failed: %+v not inside bounds %+v", offPt, regTxt.bounds)
		}
		if raw := hitTestTree(hcReg.win.pipeline.tree, offPt); raw == regTxt {
			t.Fatal("P1-3 regular: off-viewport point inside node bounds must be rejected by hitTestTree")
		}
		if hit := hcReg.win.pipeline.hitTestScopeParticipants(regScope, offPt); hit.found {
			t.Fatalf("P1-3 regular: off-viewport point must not hit offscreen participant, got %+v", hit)
		}

		// 2.5D transformed node outside viewport must equally fail closed across hitTestTree and hitTestScopeParticipants.
		hc25 := newROSelHC(
			WithID("f25d_p13_25d_scope", SelectionScope(
				Div(
					Text("Offscreen25D").ID("f25d_p13_25d_txt").Style(NewStyle().Width(80).Height(24).Build()),
				).Style(NewStyle().MarginLeft(240).Width(80).Height(24).ScaleEffect(1.2).EffectOrigin(0, 0).Build()),
			)),
			160, 80, 1, true,
		)
		defer hc25.Close()
		s25 := roLookupNode(t, hc25, "f25d_p13_25d_scope")
		n25 := roLookupNode(t, hc25, "f25d_p13_25d_txt")
		off25Pt := Point{X: n25.bounds.X + 10, Y: n25.bounds.Y + 10}
		if raw := hitTestTree(hc25.win.pipeline.tree, off25Pt); raw == n25 {
			t.Fatal("P1-3 2.5D: off-viewport point must be rejected by hitTestTree")
		}
		if hit := hc25.win.pipeline.hitTestScopeParticipants(s25, off25Pt); hit.found {
			t.Fatalf("P1-3 2.5D: off-viewport point must fail closed, got %+v", hit)
		}
	})

	t.Run("P1_4_RoundedClip1DSegmentShrinkHorizontalAndRotated25D", func(t *testing.T) {
		// (a) Horizontal rounded-clip ancestor (Radius 40, BorderWidth 2, Width 200, Height 100):
		// Line 0 spans y≈0..18 where TL/TR rounded arcs carve away both left and right corners,
		// while the center span remains visible!
		// Dragging/probing at the cut-off top-left corner (X=2, Y=6) must NOT kill line 0 and must clamp
		// into the arc-visible inner X (offset > 0), while a short text sitting purely inside the cut-off corner is skipped!
		hcRound := newROSelHC(
			WithID("f25d_rnd_scope", SelectionScope(
				Div(
					Column(
						Text("I").ID("f25d_rnd_corner_only").Style(NewStyle().Width(10).Height(10).Build()),
						Text("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ").ID("f25d_rnd_wide").Style(NewStyle().Width(196).Height(18).Build()),
					),
				).Style(NewStyle().
					Width(200).Height(100).
					BorderWidth(2).
					Radius(48).
					OverflowHidden().Build()),
			)),
			240, 140, 1, true,
		)
		defer hcRound.Close()
		rndScope := roLookupNode(t, hcRound, "f25d_rnd_scope")
		cornerOnly := roLookupNode(t, hcRound, "f25d_rnd_corner_only")
		wideTxt := roLookupNode(t, hcRound, "f25d_rnd_wide")
		// Verify cornerOnly is completely cut off by the TL radius=48 arc (yMid ≈ 7 => horizontal inset ≈ 29px > width 10px).
		var cBuf [nodeChainStackCap]*RenderNode
		cChain, cHas25D := appendSameLayerChain(cBuf[:0], cornerOnly)
		cVis, cClip, okCVis := textParticipantVisibleContentBox(hcRound.win.pipeline.tree, cChain, cHas25D, 1)
		if !okCVis {
			t.Fatal("cornerOnly precondition failed: axis-aligned vis box should be non-empty before rounded shrink")
		}
		if _, _, _, _, _, _, okHit := hitTestTextNodeLines(hcRound.win.pipeline, cornerOnly, cChain, chainNeedsSegmentClip(cChain, cHas25D), false, Point{X: 4, Y: 6}, cVis, cClip, 1); okHit {
			t.Fatal("cornerOnly line completely outside rounded arc must be skipped by 1D rounded shrink")
		}
		// Wide line at top-left corner outside arc (X=2, Y=wideTxt.bounds.Y+4): hits wideTxt (NOT killed!)
		// and clamps X inward past the rounded arc so offset > 0!
		wideY := wideTxt.bounds.Y + 4
		hitArc := hcRound.win.pipeline.hitTestScopeParticipants(rndScope, Point{X: 2, Y: wideY})
		if !hitArc.found || hitArc.node != wideTxt || hitArc.offset <= 0 {
			t.Fatalf("rounded-clip wide line corner hit = %+v, want wideTxt with arc-clamped offset > 0", hitArc)
		}
		// Center of wide line at Y=wideY stays directly hit-testable inside the arc.
		hitMid := hcRound.win.pipeline.hitTestScopeParticipants(rndScope, Point{X: 100, Y: wideY})
		if !hitMid.found || hitMid.node != wideTxt || hitMid.offset <= hitArc.offset {
			t.Fatalf("rounded-clip wide line center hit = %+v, want wideTxt offset > %d", hitMid, hitArc.offset)
		}

		// (b) 0-line empty paragraph inside rounded clip: corner-only empty text is clipped out,
		// while center empty text survives rounded shrink cleanly.
		hcEmpty := newROSelHC(
			WithID("f25d_rnd_empty_scope", SelectionScope(
				Div(
					Column(
						Text("").ID("f25d_rnd_empty_corner").Style(NewStyle().Width(14).Height(10).Build()),
						Text("").ID("f25d_rnd_empty_center").Style(NewStyle().MarginTop(35).MarginLeft(40).Width(20).Height(12).Build()),
					),
				).Style(NewStyle().Width(100).Height(100).Radius(45).OverflowHidden().Build()),
			)),
			140, 140, 1, true,
		)
		defer hcEmpty.Close()
		emptyCorner := roLookupNode(t, hcEmpty, "f25d_rnd_empty_corner")
		emptyCenter := roLookupNode(t, hcEmpty, "f25d_rnd_empty_center")
		// Force true 0-line paragraphs to exercise the len(para.Lines)==0 rounded-clip path.
		emptyCorner.cold.text.para = &text.Paragraph{}
		emptyCenter.cold.text.para = &text.Paragraph{}
		var eBuf [nodeChainStackCap]*RenderNode
		eChain, eHas25D := appendSameLayerChain(eBuf[:0], emptyCorner)
		eVis, eClip, okEVis := textParticipantVisibleContentBox(hcEmpty.win.pipeline.tree, eChain, eHas25D, 1)
		if !okEVis {
			t.Fatal("emptyCorner precondition failed")
		}
		if _, _, _, _, _, _, okHit := hitTestTextNodeLines(hcEmpty.win.pipeline, emptyCorner, eChain, chainNeedsSegmentClip(eChain, eHas25D), false, Point{X: 2, Y: 2}, eVis, eClip, 1); okHit {
			t.Fatal("0-line empty text completely in cut-off rounded corner must fail closed")
		}
		ecChain, ecHas25D := appendSameLayerChain(eBuf[:0], emptyCenter)
		ecVis, ecClip, okECVis := textParticipantVisibleContentBox(hcEmpty.win.pipeline.tree, ecChain, ecHas25D, 1)
		if !okECVis {
			t.Fatal("emptyCenter precondition failed")
		}
		if _, _, _, _, _, _, okHit := hitTestTextNodeLines(hcEmpty.win.pipeline, emptyCenter, ecChain, chainNeedsSegmentClip(ecChain, ecHas25D), true, Point{X: 50, Y: 50}, ecVis, ecClip, 1); !okHit {
			t.Fatal("0-line empty text at center of rounded container must succeed")
		}
		// Non-empty line whose entire horizontal clip band is cut off (y in rounded corner tip via clipped box)
		// exercises clipLineBoxToVisible -> clipLineSegmentByClips returning false.
		if _, _, _, _, _, _, okClipOut := clipLineBoxToVisible(hcEmpty.win.pipeline.tree, 2, 2, 10, 4, Rect{X: 0, Y: 0, Width: 10, Height: 10}, eChain, true, false, 0, 1); okClipOut {
			t.Fatal("line inside corner-only clip band must fail clipLineBoxToVisible")
		}

		// (c) Scrollable rounded ancestor + child 2.5D RotationEffect(pi/4): ScrollView child has height 260 > 160
		// so ScrollTo(Y: 20) yields real non-zero scroll offset (exercising ptA.Sub(sh) in clipLineSegmentByClips),
		// and probing outside the cut-off top-left corner clamps inward strictly between 0 and center offset.
		rScroll := NewScrollController()
		hcRotRnd := newROSelHC(
			WithID("f25d_rotrnd_scope", SelectionScope(
				Div(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: rScroll,
						Child: Div(
							Div(
								Text("RotatedInsideRoundedContainer123456").ID("f25d_rotrnd_txt").Style(NewStyle().Width(220).Height(20).Build()),
							).Style(NewStyle().MarginTop(56).Width(220).Height(20).RotationEffect(float32(math.Pi/4)).EffectOrigin(0.5, 0.5).Build()),
						).Style(NewStyle().Width(220).Height(260).Build()),
					}).Style(NewStyle().Width(160).Height(160).Build()),
				).Style(NewStyle().Width(160).Height(160).Radius(50).OverflowHidden().Build()),
			)),
			220, 220, 1, true,
		)
		defer hcRotRnd.Close()
		rScroll.ScrollTo(&Cx{app: hcRotRnd.win.app, win: hcRotRnd.win}, Point{Y: 20}, ScrollOptions{})
		hcRotRnd.Settle()
		if rScroll.Offset().Y <= 0 {
			t.Fatalf("P1_4(c) vertical scroll precondition failed: offset=%+v (want Y > 0)", rScroll.Offset())
		}
		rotRndScope := roLookupNode(t, hcRotRnd, "f25d_rotrnd_scope")
		rotRndTxt := roLookupNode(t, hcRotRnd, "f25d_rotrnd_txt")
		// Center of rotated text (visual ~(110, 46)) hits rotRndTxt directly.
		hitRotCenter := hcRotRnd.win.pipeline.hitTestScopeParticipants(rotRndScope, Point{X: 110, Y: 46})
		if !hitRotCenter.found || hitRotCenter.node != rotRndTxt || hitRotCenter.offset < 6 {
			t.Fatalf("rotated text inside scrolled rounded container failed center hit: %+v", hitRotCenter)
		}
		// Far outside top-left rounded corner (X=2, Y=2) clamps onto the arc-shrunk visible start (strictly > 0 and < center).
		hitRotCorner := hcRotRnd.win.pipeline.hitTestScopeParticipants(rotRndScope, Point{X: 2, Y: 2})
		if !hitRotCorner.found || hitRotCorner.node != rotRndTxt || hitRotCorner.offset <= 0 || hitRotCorner.offset >= hitRotCenter.offset {
			t.Fatalf("rotated text inside scrolled rounded container corner probe = %+v, want 0 < offset < %d", hitRotCorner, hitRotCenter.offset)
		}

		// (c2) P1-1: Non-rounded OverflowHidden + RotationEffect(pi/4):
		// 1) Long rotated line extending beyond unrounded OverflowHidden(120x120) must clamp invisible tail;
		// 2) Short rotated text inside conservative AABB but completely outside unrounded OverflowHidden must return found=false.
		rotLongStr := "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdefghijklmnopqrstuvwxyz"
		hcRotRect := newROSelHC(
			WithID("f25d_rotrect_scope", SelectionScope(
				Div(
					Div(
						Text(rotLongStr).ID("f25d_rotrect_txt").Style(NewStyle().Width(280).Height(18).Build()),
					).Style(NewStyle().MarginTop(20).Width(280).Height(18).RotationEffect(float32(math.Pi/4)).EffectOrigin(0, 0).Build()),
				).Style(NewStyle().Width(120).Height(120).OverflowHidden().Build()),
			)),
			300, 300, 1, true,
		)
		defer hcRotRect.Close()
		rotRectScope := roLookupNode(t, hcRotRect, "f25d_rotrect_scope")
		rotRectTxt := roLookupNode(t, hcRotRect, "f25d_rotrect_txt")
		// Far outside bottom-right of unrounded 120x120 clip box: clipped tail (around local x > 141px) must never be selected.
		hcRotRect.win.pipeline.ensureTextParagraphForBounds(rotRectTxt, 1)
		rrContentX, _, rrAvailW := textContentBox(rotRectTxt)
		rrOriginX, _, _, _ := richLineMetrics(rotRectTxt.cold.text, &rotRectTxt.cold.text.para.Lines[0], rrContentX, 0, rrAvailW, 1)
		// At y=29, rotating around (0,20) by +pi/4 exits bottom y=120 at local x ≈ (100 - 9*cos45)/sin45 ≈ 132.4px.
		maxRotRectOff, _ := rotRectTxt.cold.text.para.Lines[0].IndexAtX(136 - rrOriginX)
		hitRotTail := hcRotRect.win.pipeline.hitTestScopeParticipants(rotRectScope, Point{X: 260, Y: 260})
		if !hitRotTail.found || hitRotTail.node != rotRectTxt || hitRotTail.offset > maxRotRectOff || hitRotTail.offset >= len(rotLongStr)-10 {
			t.Fatalf("unrounded OverflowHidden + RotationEffect(pi/4) tail hit = %+v, want offset <= %d (len=%d)", hitRotTail, maxRotRectOff, len(rotLongStr))
		}

		// Short rotated text whose unmapped conservative AABB intersects its bounds (okVis == true),
		// yet the actual rotated line segment lies completely outside unrounded OverflowHidden(120x120) -> found=false.
		hcRotOut := newROSelHC(
			WithID("f25d_rotout_scope", SelectionScope(
				Div(
					Div(
						Text("Ghost").ID("f25d_rotout_txt").Style(NewStyle().MarginLeft(10).MarginTop(55).Width(25).Height(15).Build()),
					).Style(NewStyle().Width(120).Height(120).RotationEffect(float32(math.Pi/4)).EffectOrigin(0, 0).Build()),
				).Style(NewStyle().Width(120).Height(120).OverflowHidden().Build()),
			)),
			200, 200, 1, true,
		)
		defer hcRotOut.Close()
		rotOutScope := roLookupNode(t, hcRotOut, "f25d_rotout_scope")
		rotOutTxt := roLookupNode(t, hcRotOut, "f25d_rotout_txt")
		var roBuf [nodeChainStackCap]*RenderNode
		roChain, roHas25D := appendSameLayerChain(roBuf[:0], rotOutTxt)
		if _, _, okROVis := textParticipantVisibleContentBox(hcRotOut.win.pipeline.tree, roChain, roHas25D, 1); !okROVis {
			t.Fatal("unrounded rotated-out precondition failed: conservative AABB should pass before exact 1D clip")
		}
		if hit := hcRotOut.win.pipeline.hitTestScopeParticipants(rotOutScope, Point{X: 40, Y: 40}); hit.found {
			t.Fatalf("rotated text completely outside unrounded OverflowHidden must fail closed, got %+v", hit)
		}

		// (c3) P1-1 Counterexample B: Top-level node (chain[len-1]) has rounded OverflowHidden + RotationEffect(pi/4);
		// child text sits strictly inside the container's inner rounded box and conservative AABB,
		// yet top-level rotation places the entire [0,55] horizontal clip band at window x' < 0 outside
		// layerRootViewport(120x120) -> exercises vp clip rejection and fails closed (found=false).
		hcTopRot := newROSelHC(
			WithID("f25d_toprot_scope", SelectionScope(
				Div(
					Text("OutVP").ID("f25d_toprot_txt").Style(NewStyle().MarginLeft(10).MarginTop(62).Width(25).Height(15).Build()),
				).Style(NewStyle().Width(55).Height(120).Radius(16).OverflowHidden().RotationEffect(float32(math.Pi/4)).EffectOrigin(0, 0).Build()),
			)),
			120, 120, 1, true,
		)
		defer hcTopRot.Close()
		topRotScope := roLookupNode(t, hcTopRot, "f25d_toprot_scope")
		topRotTxt := roLookupNode(t, hcTopRot, "f25d_toprot_txt")
		var trBuf [nodeChainStackCap]*RenderNode
		trChain, trHas25D := appendSameLayerChain(trBuf[:0], topRotTxt)
		if _, _, okTRVis := textParticipantVisibleContentBox(hcTopRot.win.pipeline.tree, trChain, trHas25D, 1); !okTRVis {
			t.Fatal("top-level rotated viewport counterexample precondition failed: conservative AABB should pass")
		}
		if hit := hcTopRot.win.pipeline.hitTestScopeParticipants(topRotScope, Point{X: 20, Y: 60}); hit.found {
			t.Fatalf("top-level rotated text outside layerRootViewport must fail closed, got %+v", hit)
		}

		// (c4) P2-2: Direct click (Pass 1) inside a tall corner-adjacent line (FontSize 28, lineH≈32, lineW≈18)
		// whose yMid (~16) is carved out by the radius=64 arc (xArc≈21.7 > lineW), while its lower line area
		// at y=30 lies inside the arc (xArc≈9.8 < x=14 < lineW) -> Pass 1 must hit directly!
		hcTall := newROSelHC(
			WithID("f25d_tall_scope", SelectionScope(
				Div(
					Text("A").ID("f25d_tall_txt").Style(NewStyle().Width(20).Height(36).FontSize(28).Build()),
				).Style(NewStyle().Width(140).Height(140).Radius(64).OverflowHidden().Build()),
			)),
			160, 160, 1, true,
		)
		defer hcTall.Close()
		tallScope := roLookupNode(t, hcTall, "f25d_tall_scope")
		tallTxt := roLookupNode(t, hcTall, "f25d_tall_txt")
		var tlBuf [nodeChainStackCap]*RenderNode
		tlChain, tlHas25D := appendSameLayerChain(tlBuf[:0], tallTxt)
		tlVis, tlClip, okTLVis := textParticipantVisibleContentBox(hcTall.win.pipeline.tree, tlChain, tlHas25D, 1)
		if !okTLVis {
			t.Fatal("P2-2 tall corner text precondition failed")
		}
		if _, _, _, _, _, _, okMid := hitTestTextNodeLines(hcTall.win.pipeline, tallTxt, tlChain, chainNeedsSegmentClip(tlChain, tlHas25D), false, Point{X: 14, Y: 30}, tlVis, tlClip, 1); okMid {
			t.Fatal("P2-2 precondition failed: midline sampling (directHit=false) should clip out yMid")
		}
		if hit := hcTall.win.pipeline.hitTestScopeParticipants(tallScope, Point{X: 14, Y: 30}); !hit.found || hit.node != tallTxt {
			t.Fatalf("P2-2 Pass 1 direct click at visible lower line point (14,30) = %+v, want tallTxt", hit)
		}

		// (d) Direct unit verification of clipSegmentToInsetRoundedRect analytical primitives:
		// covers inner.Empty(), empty chain, horizontal dx>0 / dx<0 / dx==0 / y-out,
		// P1-2 degenerate t0==t1 grazing corner rejection & inside acceptance,
		// P2-1 tiny radius 1e-7 reparameterization (no catastrophic cancellation) & qa==0 guard,
		// and general sloped segments across all 4 quadrants.
		if _, _, ok := clipLineSegmentByClips(nil, nil, 1, 0, 10, 5); ok {
			t.Fatal("empty chain must fail clipLineSegmentByClips")
		}
		boxOuter := Rect{X: 0, Y: 0, Width: 100, Height: 100}
		boxRadii := [4]float32{30, 30, 30, 30}
		boxBorder := [4]float32{2, 2, 2, 2}
		// P1-2: Sloped segment shrunk by linear edges to single grazing corner point (0,0) (t0 == t1 == 0.5) must fail!
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, [4]float32{}, boxRadii, Point{X: -10, Y: 10}, Point{X: 10, Y: -10}, 0, 1); ok {
			t.Fatal("P1-2: degenerate t0==t1 grazing TL corner outside arc must return ok=false")
		}
		// P1-2 positive: degenerate t0==t1 point inside TL corner quadrant ellipse must pass!
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, [4]float32{}, boxRadii, Point{X: 15, Y: 10}, Point{X: 25, Y: 20}, 0.5, 0.5); !ok {
			t.Fatal("P1-2: degenerate t0==t1 point strictly inside TL corner arc must return ok=true")
		}
		// P2-1: Tiny radius 1e-7 with >200px rotated segment through inner arc point (0.5r, 0.5r) succeeds
		// without catastrophic cancellation, while outer chord through (0.25r, 0.25r) fails cleanly.
		tinyBox := Rect{X: 0, Y: 0, Width: 200, Height: 200}
		tinyRadii := [4]float32{1e-7, 1e-7, 1e-7, 1e-7}
		if _, _, ok := clipSegmentToInsetRoundedRect(tinyBox, [4]float32{}, tinyRadii, Point{X: -0.5e-7, Y: 1.5e-7}, Point{X: 200, Y: -200}, 0, 1); !ok {
			t.Fatal("P2-1: 282px segment crossing tiny-radius (1e-7) arc interior (0.5r,0.5r) must return ok=true")
		}
		if _, _, ok := clipSegmentToInsetRoundedRect(tinyBox, [4]float32{}, tinyRadii, Point{X: -0.25e-7, Y: 0.75e-7}, Point{X: 200, Y: -200}, 0, 1); ok {
			t.Fatal("P2-1: 282px outer chord past tiny-radius (1e-7) arc must return ok=false")
		}
		// P2-1 qa==0 underflow guard (outside vs inside corner ellipse).
		if _, _, ok := clipSegmentToCornerQuadrant(0.1, 0.1, 1e-200, 1e-200, 10, 10, 10, 10, -1, -1, 0, 1); ok {
			t.Fatal("P2-1: qa==0 underflow outside corner ellipse must return ok=false")
		}
		if _, _, ok := clipSegmentToCornerQuadrant(8, 8, 1e-200, 1e-200, 10, 10, 10, 10, -1, -1, 0, 1); !ok {
			t.Fatal("P2-1: qa==0 underflow inside corner ellipse must return ok=true")
		}
		// Empty inner box (border >= size/2) fails closed.
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, [4]float32{60, 60, 60, 60}, boxRadii, Point{X: 10, Y: 50}, Point{X: 90, Y: 50}, 0, 1); ok {
			t.Fatal("empty inner box must return ok=false")
		}
		// Horizontal y outside [sy, ey] fails closed.
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 10, Y: 1}, Point{X: 90, Y: 1}, 0, 1); ok {
			t.Fatal("horizontal segment above inner sy must return ok=false")
		}
		// Horizontal forward (dx > 0) near top edge (y=6, inside TL/TR arcs) shrinks symmetrically from both ends.
		ft0, ft1, okF := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 0, Y: 6}, Point{X: 100, Y: 6}, 0, 1)
		if !okF || ft0 <= 0.12 || ft1 >= 0.88 || math.Abs((ft0+ft1)-1.0) > 1e-6 {
			t.Fatalf("horizontal forward arc clip = [%v, %v] (ok=%v), want symmetric inner interval", ft0, ft1, okF)
		}
		// Horizontal reverse (dx < 0) at same y produces exact mirror interval.
		rt0, rt1, okR := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 100, Y: 6}, Point{X: 0, Y: 6}, 0, 1)
		if !okR || math.Abs(rt0-ft0) > 1e-6 || math.Abs(rt1-ft1) > 1e-6 {
			t.Fatalf("horizontal reverse arc clip = [%v, %v] (ok=%v), want [%v, %v]", rt0, rt1, okR, ft0, ft1)
		}
		// Degenerate point (dx == 0): inside passes, in cut-off corner fails.
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 50, Y: 6}, Point{X: 50, Y: 6}, 0, 1); !ok {
			t.Fatal("horizontal point inside rounded rect must pass")
		}
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 4, Y: 4}, Point{X: 4, Y: 4}, 0, 1); ok {
			t.Fatal("horizontal point in cut-off corner must fail")
		}
		// Horizontal tangent at exact top edge y == box.sy (u >= 1 in cornerHorizontalInset).
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 0, Y: 2}, Point{X: 100, Y: 2}, 0, 1); !ok {
			t.Fatal("horizontal segment at top tangent y=sy must survive flat middle edge")
		}
		// Sloped segment grazing purely through cut-off TL/TR/BR corners outside ellipse fails closed:
		// TL with disc < 0; TL with disc >= 0 but roots outside [q0, q1] (r1 < q0 / r0 > q1); TR fail; BR fail.
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 2, Y: 8}, Point{X: 8, Y: 2}, 0, 1); ok {
			t.Fatal("sloped segment purely outside TL arc (disc<0) must fail closed")
		}
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 5, Y: 3}, Point{X: 5.1, Y: 8}, 0, 1); ok {
			t.Fatal("short sloped segment in TL outer corner whose line intersects circle outside [q0,q1] must fail closed")
		}
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 92, Y: 2}, Point{X: 98, Y: 8}, 0, 1); ok {
			t.Fatal("sloped segment purely outside TR arc must fail closed")
		}
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 92, Y: 98}, Point{X: 98, Y: 92}, 0, 1); ok {
			t.Fatal("sloped segment purely outside BR arc must fail closed")
		}
		// Sloped diagonal from (-10,-10) to (110,110) trims both TL and BR corners symmetrically.
		dt0, dt1, okD := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: -10, Y: -10}, Point{X: 110, Y: 110}, 0, 1)
		if !okD || dt0 <= 0.14 || dt1 >= 0.86 || math.Abs((dt0+dt1)-1.0) > 1e-6 {
			t.Fatalf("TL->BR diagonal rounded clip = [%v, %v] (ok=%v), want symmetric arc-trimmed interval", dt0, dt1, okD)
		}
		// Anti-diagonal from (110,-10) to (-10,110) trims TR and BL corners symmetrically.
		at0, at1, okA := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 110, Y: -10}, Point{X: -10, Y: 110}, 0, 1)
		if !okA || math.Abs(at0-dt0) > 1e-6 || math.Abs(at1-dt1) > 1e-6 {
			t.Fatalf("TR->BL anti-diagonal rounded clip = [%v, %v] (ok=%v), want [%v, %v]", at0, at1, okA, dt0, dt1)
		}
		// Vertical segment (dx == 0, dy != 0) near left edge hits clipLinearLE(da==0) and trims TL+BL arcs.
		vt0, vt1, okV := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 6, Y: 0}, Point{X: 6, Y: 100}, 0, 1)
		if !okV || vt0 <= 0.12 || vt1 >= 0.88 {
			t.Fatalf("vertical segment near left arc = [%v, %v] (ok=%v), want trimmed top & bottom", vt0, vt1, okV)
		}
		// Vertical segment completely outside left border fails clipLinearLE(da==0).
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 1, Y: 0}, Point{X: 1, Y: 100}, 0, 1); ok {
			t.Fatal("vertical segment outside left border must fail")
		}
		// Sloped segment outside right/top/bottom linear bounds exercises remaining clipLinearLE failure exits.
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 99, Y: 0}, Point{X: 99, Y: 100}, 0, 1); ok {
			t.Fatal("vertical segment outside right border must fail")
		}
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 0, Y: -10}, Point{X: 100, Y: -5}, 0, 1); ok {
			t.Fatal("sloped segment above top border must fail")
		}
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, boxBorder, boxRadii, Point{X: 0, Y: 105}, Point{X: 100, Y: 110}, 0, 1); ok {
			t.Fatal("sloped segment below bottom border must fail")
		}
		// Segment with thick border exceeding corner radius (rx<=0) hits early pass-through in clipSegmentToCornerQuadrant.
		if _, _, ok := clipSegmentToInsetRoundedRect(boxOuter, [4]float32{35, 35, 35, 35}, boxRadii, Point{X: 40, Y: 40}, Point{X: 60, Y: 60}, 0, 1); !ok {
			t.Fatal("thick border (rx<=0) interior segment must pass")
		}
		// Segment whose horizontal span starts inside TL corner cut-off and ends outside left-side clip
		// exercises excludeCornerSubinterval partial left/right trimming.
		if q0, q1, ok := excludeCornerSubinterval(0, 1, 0, 0.3); !ok || q0 != 0.3 || q1 != 1 {
			t.Fatalf("excludeCornerSubinterval left trim = (%v,%v,%v), want (0.3,1,true)", q0, q1, ok)
		}
		if q0, q1, ok := excludeCornerSubinterval(0, 1, 0.7, 1); !ok || q0 != 0 || q1 != 0.7 {
			t.Fatalf("excludeCornerSubinterval right trim = (%v,%v,%v), want (0,0.7,true)", q0, q1, ok)
		}
	})

	t.Run("P2_2_VerticalGoalXLayoutFlowSymmetricAcrossScaleAndRotation", func(t *testing.T) {
		// Plan B: vertical keyboard Shift+Up/Down operates strictly in 2D layout-flow coordinates
		// (ignoring ScaleEffect / RotationEffect). Stepping across ScaleEffect(2.0) -> 1.0x ->
		// RotationEffect(pi/4) -> RotationEffect(pi/2) and back lands symmetrically at layout offset 5
		// with zero jump and strictly finite goalXPx.
		hc := newROSelHC(
			SelectionScope(Column(
				Div(
					Text("0123456789abcdefghij").ID("f25d_g_top").Style(NewStyle().Width(200).Height(22).Build()),
				).Style(NewStyle().Width(200).Height(22).ScaleEffect(2.0).EffectOrigin(0, 0).Build()),
				Text("0123456789abcdefghij").ID("f25d_g_mid").Style(NewStyle().MarginTop(24).Width(200).Height(22).Build()),
				Div(
					Text("0123456789abcdefghij").ID("f25d_g_rot45").Style(NewStyle().Width(200).Height(22).Build()),
				).Style(NewStyle().MarginTop(24).Width(200).Height(22).RotationEffect(float32(math.Pi/4)).Build()),
				Div(
					Text("0123456789abcdefghij").ID("f25d_g_rot90").Style(NewStyle().Width(200).Height(22).Build()),
				).Style(NewStyle().MarginTop(24).Width(200).Height(22).RotationEffect(float32(math.Pi/2)).Build()),
			).ID("f25d_g_scope")),
			400, 320, 1, true,
		)
		defer hc.Close()

		scope := roLookupNode(t, hc, "f25d_g_scope")
		topNode := roLookupNode(t, hc, "f25d_g_top")
		midNode := roLookupNode(t, hc, "f25d_g_mid")
		rot45Node := roLookupNode(t, hc, "f25d_g_rot45")
		rot90Node := roLookupNode(t, hc, "f25d_g_rot90")

		hc.Focus(uint64(scope.id))
		hc.Settle()
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scope.id,
				TextSelectionBoundary{NodeID: topNode.id, Offset: 0},
				TextSelectionBoundary{NodeID: topNode.id, Offset: 5},
			)
		})
		hc.Settle()

		// Step Down: ScaleEffect(2.0) -> 1.0x -> RotationEffect(pi/4) -> RotationEffect(pi/2)
		for _, want := range []*RenderNode{midNode, rot45Node, rot90Node} {
			roSendKey(hc, KeyDown, ModifierShift, false)
			hc.Settle()
			if !isFinite(hc.win.textSel.goalXPx) {
				t.Fatalf("goalXPx became non-finite: %v", hc.win.textSel.goalXPx)
			}
			if hc.win.textSel.focus.nodeID != want.id || hc.win.textSel.focus.offset != 5 {
				t.Fatalf("Shift+Down landed at %+v, want node=%d offset=5 (layout-flow symmetry)", hc.win.textSel.focus, want.id)
			}
		}
		// Step Up back: RotationEffect(pi/2) -> RotationEffect(pi/4) -> 1.0x -> ScaleEffect(2.0)
		for _, want := range []*RenderNode{rot45Node, midNode, topNode} {
			roSendKey(hc, KeyUp, ModifierShift, false)
			hc.Settle()
			if !isFinite(hc.win.textSel.goalXPx) {
				t.Fatalf("goalXPx became non-finite on Shift+Up: %v", hc.win.textSel.goalXPx)
			}
			if hc.win.textSel.focus.nodeID != want.id || hc.win.textSel.focus.offset != 5 {
				t.Fatalf("Shift+Up landed at %+v, want node=%d offset=5 (layout-flow symmetry)", hc.win.textSel.focus, want.id)
			}
		}

		// Direct helper check on RotationEffect(pi/2): finite flow X round-trips cleanly to offset 5.
		rotFlowX := hc.win.pipeline.readOnlyCaretFlowX(rot90Node, 5, text.AffinityStrong, false)
		if !isFinite(rotFlowX) {
			t.Fatalf("RotationEffect(pi/2) readOnlyCaretFlowX returned non-finite %v", rotFlowX)
		}
		rotOff, _, _ := hc.win.pipeline.readOnlyLineOffsetAtFlowX(rot90Node, 0, rotFlowX)
		if rotOff != 5 {
			t.Fatalf("RotationEffect(pi/2) readOnlyLineOffsetAtFlowX = %d, want 5", rotOff)
		}
	})

	t.Run("PinnedRow_SelectionScope_HorizontalScrollHitClipRoundedAndVerticalFlowX", func(t *testing.T) {
		centerStr := "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
		scrollRef := NewRef()
		scrollCtrl := NewScrollController()
		hc := newROSelHC(
			SelectionScope(Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: scrollCtrl,
					Child: PinnedRow(
						PinnedRowSpec{
							ScrollSource: scrollRef,
							StartCount:   1,
							EndCount:     1,
							PinSurface:   ColorSurface,
						},
						Div(Text("LEFT01234").ID("pin_left_txt").Style(NewStyle().Width(80).Height(30).Build())).Style(NewStyle().Width(80).Height(36).Build()),
						Div(Text(centerStr).ID("pin_center_txt").Style(NewStyle().Width(500).Height(30).Build())).Style(NewStyle().Width(500).Height(36).Build()),
						Div(Text("RGT987654").ID("pin_right_txt").Style(NewStyle().Width(80).Height(30).Build())).Style(NewStyle().Width(80).Height(36).Build()),
					).ID("pin_row").Style(NewStyle().Width(660).Height(36).Build()),
				}).ID("pin_sv").Ref(scrollRef).Style(NewStyle().Width(400).Height(44).Build()),
				Text("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz").ID("pin_below_txt").Style(NewStyle().MarginTop(20).Width(400).Height(24).Build()),
			).ID("pin_scope")),
			400, 160, 1, true,
		)
		defer hc.Close()

		scrollCtrl.ScrollTo(&Cx{app: hc.win.app, win: hc.win}, Point{X: 120}, ScrollOptions{})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if scrollCtrl.Offset().X != 120 {
			t.Fatalf("PinnedRow scroll precondition failed: offset=%+v, want X=120", scrollCtrl.Offset())
		}

		tree := hc.win.pipeline.tree
		scope := roLookupNode(t, hc, "pin_scope")
		leftTxt := roLookupNode(t, hc, "pin_left_txt")
		centerTxt := roLookupNode(t, hc, "pin_center_txt")
		rightTxt := roLookupNode(t, hc, "pin_right_txt")
		belowTxt := roLookupNode(t, hc, "pin_below_txt")

		// (a) Pass 1 clicks on sticky Left (visual X=0..80) and Right (visual X=320..400) hit exact text + offset.
		hitLeft := hc.win.pipeline.hitTestScopeParticipants(scope, Point{X: 35, Y: 12})
		if !hitLeft.found || hitLeft.node != leftTxt || hitLeft.offset < 2 {
			t.Fatalf("PinnedRow Left Pass 1 hit = %+v, want leftTxt offset>=2", hitLeft)
		}
		hitRight := hc.win.pipeline.hitTestScopeParticipants(scope, Point{X: 355, Y: 12})
		if !hitRight.found || hitRight.node != rightTxt || hitRight.offset < 2 {
			t.Fatalf("PinnedRow Right Pass 1 hit = %+v, want rightTxt offset>=2", hitRight)
		}

		// (b) Points under Left (X=35) and Right (X=355) MUST NOT punch through to occluded Center text
		// in either Step 1A (hitTestTree) or Step 1B (tryDirectHitTextParticipant requireInLineBox=true).
		var cChainBuf [nodeChainStackCap]*RenderNode
		cChain, cHas25D := appendSameLayerChain(cChainBuf[:0], centerTxt)
		if raw := hitTestTree(tree, Point{X: 35, Y: 12}); raw != leftTxt {
			t.Fatalf("PinnedRow Left-occluded hitTestTree = %v, want leftTxt (%d)", raw, leftTxt.id)
		}
		if raw := hitTestTree(tree, Point{X: 355, Y: 12}); raw != rightTxt {
			t.Fatalf("PinnedRow Right-occluded hitTestTree = %v, want rightTxt (%d)", raw, rightTxt.id)
		}
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, centerTxt, cChain, cHas25D, true, Point{X: 35, Y: 12}, 1, true, false); ok {
			t.Fatal("PinnedRow Left-occluded coordinate must reject Center in Step 1B direct hit")
		}
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, centerTxt, cChain, cHas25D, true, Point{X: 355, Y: 12}, 1, true, false); ok {
			t.Fatal("PinnedRow Right-occluded coordinate must reject Center in Step 1B direct hit")
		}

		// (c) Pass 2 cross-gap projection & Center channel clipping never select Left/Right-occluded chars.
		hc.win.pipeline.ensureTextParagraphForBounds(centerTxt, 1)
		cContentX, _, cAvailW := textContentBox(centerTxt)
		cOriginX, _, _, _ := richLineMetrics(centerTxt.cold.text, &centerTxt.cold.text.para.Lines[0], cContentX, 0, cAvailW, 1)
		// Scroll X=120 => visible center channel is window X in [80, 320] => row/center local X in [200, 440].
		minVisOff, _ := centerTxt.cold.text.para.Lines[0].IndexAtX(200 - cOriginX)
		maxVisOff, _ := centerTxt.cold.text.para.Lines[0].IndexAtX(440 - cOriginX)
		if minVisOff <= 5 || maxVisOff >= len(centerStr)-5 || minVisOff >= maxVisOff {
			t.Fatalf("PinnedRow Center channel offset precondition failed: min=%d max=%d len=%d", minVisOff, maxVisOff, len(centerStr))
		}
		// Pass 2 probes in gap just below Center text box (Y=32, outside centerTxt.bounds Y=[0,30] and much closer
		// to centerTxt's line than belowTxt at Y=64) near Left edge (X=82) and Right edge (X=318).
		hitGapL := hc.win.pipeline.hitTestScopeParticipants(scope, Point{X: 82, Y: 32})
		if !hitGapL.found || hitGapL.node != centerTxt || hitGapL.offset < minVisOff {
			t.Fatalf("PinnedRow Pass 2 gap near Left edge = %+v (center=%d below=%d), want centerTxt offset>=%d", hitGapL, centerTxt.id, belowTxt.id, minVisOff)
		}
		hitGapR := hc.win.pipeline.hitTestScopeParticipants(scope, Point{X: 318, Y: 32})
		if !hitGapR.found || hitGapR.node != centerTxt || hitGapR.offset > maxVisOff {
			t.Fatalf("PinnedRow Pass 2 gap near Right edge = %+v (center=%d below=%d), want centerTxt offset<=%d", hitGapR, centerTxt.id, belowTxt.id, maxVisOff)
		}

		// Isolate Center as sole participant (Left & Right SelectionExcluded) so probes at X=20 & X=380
		// exercise Pass 2 windowToNodeHitPoint + Center channel clamping strictly inside [minVisOff, maxVisOff].
		isoRef := NewRef()
		isoCtrl := NewScrollController()
		hcIso := newROSelHC(
			WithID("pin_iso_scope", SelectionScope(
				Div(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: isoCtrl,
						Child: PinnedRow(
							PinnedRowSpec{
								ScrollSource: isoRef,
								StartCount:   1,
								EndCount:     1,
								PinSurface:   ColorSurface,
							},
							SelectionExcluded(Div(Text("LEFT01234").Style(NewStyle().Width(80).Height(30).Build())).Style(NewStyle().Width(80).Height(36).Build())),
							Div(Text(centerStr).ID("pin_iso_center").Style(NewStyle().Width(500).Height(30).Build())).Style(NewStyle().Width(500).Height(36).Build()),
							SelectionExcluded(Div(Text("RGT987654").Style(NewStyle().Width(80).Height(30).Build())).Style(NewStyle().Width(80).Height(36).Build())),
						).Style(NewStyle().Width(660).Height(36).Build()),
					}).ID("pin_iso_sv").Ref(isoRef).Style(NewStyle().Width(400).Height(44).Build()),
				),
			)),
			400, 100, 1, true,
		)
		defer hcIso.Close()
		isoCtrl.ScrollTo(&Cx{app: hcIso.win.app, win: hcIso.win}, Point{X: 120}, ScrollOptions{})
		hcIso.Settle()
		isoScope := roLookupNode(t, hcIso, "pin_iso_scope")
		isoCenter := roLookupNode(t, hcIso, "pin_iso_center")
		if hL := hcIso.win.pipeline.hitTestScopeParticipants(isoScope, Point{X: 20, Y: 12}); !hL.found || hL.node != isoCenter || hL.offset < minVisOff {
			t.Fatalf("PinnedRow Pass 2 probe under Left col = %+v, want isoCenter offset>=%d", hL, minVisOff)
		}
		if hR := hcIso.win.pipeline.hitTestScopeParticipants(isoScope, Point{X: 380, Y: 12}); !hR.found || hR.node != isoCenter || hR.offset > maxVisOff {
			t.Fatalf("PinnedRow Pass 2 probe under Right col = %+v, want isoCenter offset<=%d", hR, maxVisOff)
		}

		// (d) PinnedRow inside rounded OverflowHidden + child RotationEffect(0.05) exercises BOTH
		// has25D && chainHasActivePinnedRow(chain) simultaneously through clipLineSegmentByClips
		// forward stepping (Left/Right dx translation + Center channel clipping), plus D3612 slow-path
		// test for collectPinnedBaseXFX (> nodeChainStackCap) and collapsed center channel.
		rndRef := NewRef()
		rndCtrl := NewScrollController()
		hcRndPin := newROSelHC(
			WithID("pin_rnd_scope", SelectionScope(
				Div(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: rndCtrl,
						Child: PinnedRow(
							PinnedRowSpec{
								ScrollSource: rndRef,
								StartCount:   1,
								EndCount:     1,
								PinSurface:   ColorSurface,
							},
							Div(
								Div(Text("LEFT01234").ID("pin_rnd_left").Style(NewStyle().Width(80).Height(30).Build())).
									Style(NewStyle().Width(80).Height(30).RotationEffect(0.05).EffectOrigin(0.5, 0.5).Build()),
							).Style(NewStyle().Width(80).Height(36).Build()),
							Div(
								Div(Text(centerStr).ID("pin_rnd_center").Style(NewStyle().Width(500).Height(30).Build())).
									Style(NewStyle().Width(500).Height(30).RotationEffect(0.05).EffectOrigin(0.5, 0.5).Build()),
							).Style(NewStyle().Width(500).Height(36).Build()),
							Div(Text("RGT987654").ID("pin_rnd_right").Style(NewStyle().Width(80).Height(30).Build())).Style(NewStyle().Width(80).Height(36).Build()),
						).ID("pin_rnd_row").Style(NewStyle().Width(660).Height(36).Build()),
					}).ID("pin_rnd_sv").Ref(rndRef).Style(NewStyle().Width(400).Height(44).Build()),
				).Style(NewStyle().Width(400).Height(44).Radius(16).OverflowHidden().Build()),
			)),
			400, 100, 1, true,
		)
		defer hcRndPin.Close()
		rndCtrl.ScrollTo(&Cx{app: hcRndPin.win.app, win: hcRndPin.win}, Point{X: 120}, ScrollOptions{})
		hcRndPin.Settle()
		rndTree := hcRndPin.win.pipeline.tree
		rndScope := roLookupNode(t, hcRndPin, "pin_rnd_scope")
		rndLeft := roLookupNode(t, hcRndPin, "pin_rnd_left")
		rndCenter := roLookupNode(t, hcRndPin, "pin_rnd_center")
		rndRight := roLookupNode(t, hcRndPin, "pin_rnd_right")
		rndRow := roLookupNode(t, hcRndPin, "pin_rnd_row")
		var rcBuf [nodeChainStackCap]*RenderNode
		rcChain, rcHas25D := appendSameLayerChain(rcBuf[:0], rndCenter)
		if !rcHas25D || !chainHasActivePinnedRow(rcChain) {
			t.Fatalf("expected combined has25D && chainHasActivePinnedRow on pin_rnd_center: has25D=%v hasPinned=%v", rcHas25D, chainHasActivePinnedRow(rcChain))
		}
		var rlBuf [nodeChainStackCap]*RenderNode
		rlChain, rlHas25D := appendSameLayerChain(rlBuf[:0], rndLeft)
		if !rlHas25D || !chainHasActivePinnedRow(rlChain) {
			t.Fatalf("expected combined has25D && chainHasActivePinnedRow on pin_rnd_left: has25D=%v hasPinned=%v", rlHas25D, chainHasActivePinnedRow(rlChain))
		}
		if h := hcRndPin.win.pipeline.hitTestScopeParticipants(rndScope, Point{X: 40, Y: 18}); !h.found || h.node != rndLeft || h.offset < 2 {
			t.Fatalf("Rounded+Rotated PinnedRow Left hit = %+v, want rndLeft offset>=2", h)
		}
		if h := hcRndPin.win.pipeline.hitTestScopeParticipants(rndScope, Point{X: 200, Y: 18}); !h.found || h.node != rndCenter || h.offset < minVisOff || h.offset > maxVisOff {
			t.Fatalf("Rounded+Rotated PinnedRow Center hit = %+v, want rndCenter in [%d,%d]", h, minVisOff, maxVisOff)
		}
		if h := hcRndPin.win.pipeline.hitTestScopeParticipants(rndScope, Point{X: 360, Y: 18}); !h.found || h.node != rndRight || h.offset < 2 {
			t.Fatalf("Rounded PinnedRow Right hit = %+v, want rndRight offset>=2", h)
		}
		// Center segment completely outside Center channel (left of m.centerClipLeft / right of m.centerClipRight) fails clipLineSegmentByClips.
		if _, _, ok := clipLineSegmentByClips(rndTree, rcChain, 1, 90, 150, 18); ok {
			t.Fatal("Center segment entirely left of PinnedRow centerClipLeft must fail clipLineSegmentByClips")
		}
		if _, _, ok := clipLineSegmentByClips(rndTree, rcChain, 1, 460, 520, 18); ok {
			t.Fatal("Center segment entirely right of PinnedRow centerClipRight must fail clipLineSegmentByClips")
		}
		// D3612 slow-path check: collectPinnedBaseXFX with len(chain) > nodeChainStackCap allocates fallback slice cleanly.
		longChain := make([]*RenderNode, 0, nodeChainStackCap+2)
		longChain = append(longChain, rcChain...)
		for len(longChain) < nodeChainStackCap+2 {
			longChain = append(longChain, rcChain[len(rcChain)-1])
		}
		var smallBuf [nodeChainStackCap]float32
		gotLong := collectPinnedBaseXFX(rndTree, longChain, 1, smallBuf[:])
		if len(gotLong) != nodeChainStackCap+2 {
			t.Fatalf("collectPinnedBaseXFX slow path len = %d, want %d", len(gotLong), nodeChainStackCap+2)
		}
		// Active PinnedRow partially scrolled off the right edge of its ScrollView: Left(70)+Right(70) < viewport(200)
		// so the row stays active, while MarginLeft(160) places leftInner(230) > visRight(200) ->
		// m.centerClipRight <= m.centerClipLeft fail-closed branch in stepClipSegmentThroughPinnedRow!
		colRef := NewRef()
		colCtrl := NewScrollController()
		hcColPin := newROSelHC(
			WithID("pin_col_scope", SelectionScope(
				Div(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: colCtrl,
						Child: Div(
							PinnedRow(
								PinnedRowSpec{
									ScrollSource: colRef,
									StartCount:   1,
									EndCount:     1,
									PinSurface:   ColorSurface,
								},
								Div(Text("L").Style(NewStyle().Width(50).Height(30).Build())).Style(NewStyle().Width(50).Height(36).Build()),
								Div(Text("CENTER").ID("pin_col_center").Style(NewStyle().Width(100).Height(30).Build())).Style(NewStyle().Width(100).Height(36).Build()),
								Div(Text("R").Style(NewStyle().Width(50).Height(30).Build())).Style(NewStyle().Width(50).Height(36).Build()),
							).ID("pin_col_row").Style(NewStyle().MarginLeft(170).Width(200).Height(36).Build()),
						).Style(NewStyle().Width(500).Height(44).Build()),
					}).ID("pin_col_sv").Ref(colRef).Style(NewStyle().Width(200).Height(44).Build()),
				).Style(NewStyle().Width(200).Height(44).Radius(12).OverflowHidden().Build()),
			)),
			200, 100, 1, true,
		)
		defer hcColPin.Close()
		colCenter := roLookupNode(t, hcColPin, "pin_col_center")
		colRow := roLookupNode(t, hcColPin, "pin_col_row")
		if !isPinnedRowActive(colRow) {
			t.Fatal("pin_col_row precondition failed: expected active PinnedRow")
		}
		if _, _, _, _, ok := stepClipSegmentThroughPinnedRow(hcColPin.win.pipeline.tree, colRow, colCenter.parentPtr, 1, 0, Point{X: 235, Y: 18}, Point{X: 280, Y: 18}, 0, 1); ok {
			t.Fatal("collapsed PinnedRow center channel must fail stepClipSegmentThroughPinnedRow")
		}
		if _, _, _, _, ok := stepClipSegmentThroughPinnedRow(nil, rndRow, rndCenter.parentPtr, 1, 0, Point{X: 110, Y: 18}, Point{X: 150, Y: 18}, 0, 1); !ok {
			t.Fatal("inactive/nil-tree stepClipSegmentThroughPinnedRow should pass through")
		}

		// (e) Cross-row Shift+Down / Shift+Up between PinnedRow sticky Right col / scrolled Center col and normal below row:
		// goalFlowX aligns with true visual window X (not unshifted local X).
		hc.Focus(uint64(scope.id))
		hc.Settle()
		// Start on Right fixed column at offset 3 (visual X ≈ 344, whereas local X ≈ 604).
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scope.id,
				TextSelectionBoundary{NodeID: rightTxt.id, Offset: 0},
				TextSelectionBoundary{NodeID: rightTxt.id, Offset: 3},
			)
		})
		hc.Settle()
		rightFlowX := hc.win.pipeline.readOnlyCaretFlowX(rightTxt, 3, text.AffinityStrong, false)
		if rightFlowX < 320 || rightFlowX > 380 {
			t.Fatalf("PinnedRow Right flowX = %v, want in visual [320, 380] (not unshifted ~604)", rightFlowX)
		}
		wantBelowRightOff, _, _ := hc.win.pipeline.readOnlyLineOffsetAtFlowX(belowTxt, 0, rightFlowX)
		roSendKey(hc, KeyDown, ModifierShift, false)
		hc.Settle()
		if hc.win.textSel.focus.nodeID != belowTxt.id || hc.win.textSel.focus.offset != wantBelowRightOff || wantBelowRightOff >= len(belowTxt.cold.text.content)-2 {
			t.Fatalf("Shift+Down from PinnedRow Right col landed at %+v, want belowTxt offset=%d (< line end)", hc.win.textSel.focus, wantBelowRightOff)
		}
		roSendKey(hc, KeyUp, ModifierShift, false)
		hc.Settle()
		if hc.win.textSel.focus.nodeID != rightTxt.id || hc.win.textSel.focus.offset != 3 {
			t.Fatalf("Shift+Up back to PinnedRow Right col landed at %+v, want rightTxt offset=3", hc.win.textSel.focus)
		}

		// Also verify readOnlyFlowXShift nil guard and Center col vertical alignment round-trip.
		if dx := readOnlyFlowXShift(nil, nil); dx != 0 {
			t.Fatalf("readOnlyFlowXShift(nil,nil) = %v, want 0", dx)
		}
		centerStartOff := minVisOff + 5
		centerFlowX := hc.win.pipeline.readOnlyCaretFlowX(centerTxt, centerStartOff, text.AffinityStrong, false)
		if centerFlowX < 80 || centerFlowX > 320 {
			t.Fatalf("PinnedRow Center flowX = %v, want in visual channel [80, 320]", centerFlowX)
		}
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scope.id,
				TextSelectionBoundary{NodeID: centerTxt.id, Offset: minVisOff},
				TextSelectionBoundary{NodeID: centerTxt.id, Offset: centerStartOff},
			)
		})
		hc.Settle()
		// Participants in document order are [leftTxt, centerTxt, rightTxt, belowTxt]:
		// two Shift+Down steps from centerTxt cross rightTxt into belowTxt while preserving centerFlowX,
		// and two Shift+Up steps return symmetrically to centerTxt at centerStartOff.
		roSendKey(hc, KeyDown, ModifierShift, false)
		hc.Settle()
		roSendKey(hc, KeyDown, ModifierShift, false)
		hc.Settle()
		if hc.win.textSel.focus.nodeID != belowTxt.id {
			t.Fatalf("Shift+Down x2 from PinnedRow Center col landed at %+v, want belowTxt", hc.win.textSel.focus)
		}
		belowX := hc.win.pipeline.readOnlyCaretFlowX(belowTxt, hc.win.textSel.focus.offset, hc.win.textSel.focusAffinity, hc.win.textSel.focusSoftLineEnd)
		if math.Abs(float64(belowX-centerFlowX)) > 10 {
			t.Fatalf("Shift+Down x2 from PinnedRow Center col misaligned: belowX=%v want≈%v", belowX, centerFlowX)
		}
		roSendKey(hc, KeyUp, ModifierShift, false)
		hc.Settle()
		roSendKey(hc, KeyUp, ModifierShift, false)
		hc.Settle()
		if hc.win.textSel.focus.nodeID != centerTxt.id || hc.win.textSel.focus.offset != centerStartOff {
			t.Fatalf("Shift+Up x2 back to PinnedRow Center col landed at %+v, want centerTxt offset=%d", hc.win.textSel.focus, centerStartOff)
		}
	})
}

func TestReadOnlySelectionFinalZeroingRegressions(t *testing.T) {
	t.Run("Pass1B_OverlayDivAndSelectionExcludedOverTallRoundedText", func(t *testing.T) {
		// Tall narrow text inside Radius(64) OverflowHidden containers (same geometry as :4973) where
		// midline sampling (directHit=false) clips out yMid completely (!okMid), while the lower band
		// at (14, 30) is visible. An overlaying plain Div and SelectionExcluded Div intercept hitTestTree,
		// so Step 1B must resolve the exact visible character during drag and Shift+Click while rejecting
		// corner-clipped coordinates and self-clipping border bands.
		hc := newROSelHC(
			SelectionScope(Column(
				Text("AnchorLead").ID("fz_lead_txt").Style(NewStyle().Width(120).Height(22).Build()),
				Row(
					Div(
						Text("A").ID("fz_tall_plain_txt").Style(NewStyle().Width(20).Height(36).FontSize(28).Build()),
						Div().ID("fz_plain_cover").Style(NewStyle().Absolute().Top(0).Left(0).Width(24).Height(40).Build()),
					).ID("fz_round_plain").Style(NewStyle().Width(140).Height(140).Radius(64).OverflowHidden().Build()),
					Div(
						Text("B").ID("fz_tall_excl_txt").Style(NewStyle().Width(20).Height(36).FontSize(28).Build()),
						SelectionExcluded(Div().ID("fz_excl_cover").Style(NewStyle().Absolute().Top(0).Left(0).Width(24).Height(40).Build())),
					).ID("fz_round_excl").Style(NewStyle().Width(140).Height(140).Radius(64).OverflowHidden().Build()),
				),
				Text("SelfClippedText").ID("fz_self_clip").
					Style(NewStyle().Width(180).Height(40).BorderWidth(10).OverflowHidden().Build()),
			).ID("fz_p1b_scope")),
			320, 240, 1, true,
		)
		defer hc.Close()

		scope := roLookupNode(t, hc, "fz_p1b_scope")
		leadTxt := roLookupNode(t, hc, "fz_lead_txt")
		tallPlain := roLookupNode(t, hc, "fz_tall_plain_txt")
		tallExcl := roLookupNode(t, hc, "fz_tall_excl_txt")
		selfClip := roLookupNode(t, hc, "fz_self_clip")

		var chainBuf [nodeChainStackCap]*RenderNode
		plainChain, plainHas25D := appendSameLayerChain(chainBuf[:0], tallPlain)
		plainVis, plainClip, okPV := textParticipantVisibleContentBox(hc.win.pipeline.tree, plainChain, plainHas25D, 1)
		if !okPV {
			t.Fatal("precondition failed: tallPlain visible content box empty")
		}
		plainCoverPt := Point{X: tallPlain.bounds.X + 14, Y: tallPlain.bounds.Y + 30}
		if _, _, _, _, _, _, okMid := hitTestTextNodeLines(hc.win.pipeline, tallPlain, plainChain, chainNeedsSegmentClip(plainChain, plainHas25D), false, plainCoverPt, plainVis, plainClip, 1); okMid {
			t.Fatal("precondition failed: directHit=false midline sampling must clip out yMid for tallPlain")
		}

		exclChain, exclHas25D := appendSameLayerChain(chainBuf[:0], tallExcl)
		exclVis, exclClip, okEV := textParticipantVisibleContentBox(hc.win.pipeline.tree, exclChain, exclHas25D, 1)
		if !okEV {
			t.Fatal("precondition failed: tallExcl visible content box empty")
		}
		exclCoverPt := Point{X: tallExcl.bounds.X + 14, Y: tallExcl.bounds.Y + 30}
		if _, _, _, _, _, _, okMid := hitTestTextNodeLines(hc.win.pipeline, tallExcl, exclChain, chainNeedsSegmentClip(exclChain, exclHas25D), false, exclCoverPt, exclVis, exclClip, 1); okMid {
			t.Fatal("precondition failed: directHit=false midline sampling must clip out yMid for tallExcl")
		}

		// Corner-clipped point (x=4, y=6) is outside Radius(64) arc and must fail Step 1B direct hit.
		cornerPt := Point{X: tallPlain.bounds.X + 4, Y: tallPlain.bounds.Y + 6}
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, tallPlain, plainChain, plainHas25D, plainHas25D, cornerPt, 1, true, false); ok {
			t.Fatal("Step 1B direct hit must reject corner-clipped coordinate outside Radius(64)")
		}

		// hitTestTree hits the covers (not tallPlain / tallExcl), yet Step 1B resolves exact visible glyph.
		if raw := hitTestTree(hc.win.pipeline.tree, plainCoverPt); raw == tallPlain {
			t.Fatal("precondition failed: plain cover Div should intercept hitTestTree at plainCoverPt")
		}
		if raw := hitTestTree(hc.win.pipeline.tree, exclCoverPt); raw == tallExcl {
			t.Fatal("precondition failed: SelectionExcluded cover Div should intercept hitTestTree at exclCoverPt")
		}
		hitPlain := hc.win.pipeline.hitTestScopeParticipants(scope, plainCoverPt)
		hitExcl := hc.win.pipeline.hitTestScopeParticipants(scope, exclCoverPt)
		if !hitPlain.found || hitPlain.node != tallPlain || hitPlain.offset != 1 {
			t.Fatalf("Step 1B plain-cover hit = %+v, want tallPlain@1", hitPlain)
		}
		if !hitExcl.found || hitExcl.node != tallExcl || hitExcl.offset != 1 {
			t.Fatalf("Step 1B excl-cover hit = %+v, want tallExcl@1", hitExcl)
		}

		// Drag from leadTxt across plain-covered "A" and SelectionExcluded-covered "B".
		leadStartPt := Point{X: leadTxt.bounds.X + 1, Y: leadTxt.bounds.Y + 10}
		roSendMouseDown(hc, leadStartPt, ModifierNone, 1)
		roSendMouseMove(hc, plainCoverPt, PointerButtonsPrimary)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.Focus.NodeID != tallPlain.id || snap.Focus.Offset != 1 || snap.PlainText != "AnchorLead\nA" {
			t.Fatalf("Step 1B drag over plain cover = %+v (ok=%v), want AnchorLead\\nA", snap, ok)
		}
		roSendMouseMove(hc, exclCoverPt, PointerButtonsPrimary)
		roSendMouseUp(hc, exclCoverPt)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.Focus.NodeID != tallExcl.id || snap.Focus.Offset != 1 || snap.PlainText != "AnchorLead\nA\nB" {
			t.Fatalf("Step 1B drag over SelectionExcluded cover = %+v (ok=%v), want AnchorLead\\nA\\nB", snap, ok)
		}
		// Shift+Click over the plain cover (ro.blankHit + Shift) retracts focus cleanly to tallPlain@1.
		roSendMouseDown(hc, plainCoverPt, ModifierShift, 1)
		roSendMouseUp(hc, plainCoverPt)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.Focus.NodeID != tallPlain.id || snap.Focus.Offset != 1 || snap.PlainText != "AnchorLead\nA" {
			t.Fatalf("Step 1B Shift+Click over plain cover = %+v (ok=%v), want AnchorLead\\nA", snap, ok)
		}

		// Self-clipping Text with BorderWidth(10): border band (X=4) must fail Step 1A/1B mapWindowPointToNode clip
		// while hitTestScopeParticipants projects onto selfClip's own nearest visible line.
		borderPt := Point{X: selfClip.bounds.X + 4, Y: selfClip.bounds.Y + 20}
		selfChain, selfHas25D := appendSameLayerChain(chainBuf[:0], selfClip)
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, selfClip, selfChain, selfHas25D, selfHas25D, borderPt, 1, false, false); ok {
			t.Fatal("Step 1A direct hit must reject self-clipping border band via mapWindowPointToNode clip")
		}
		// Inside selfClip's inner box but strictly to the right of its rendered line box must fail Step 1B requireInLineBox.
		innerBlankPt := Point{X: selfClip.bounds.X + selfClip.bounds.Width - 14, Y: selfClip.bounds.Y + 20}
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, selfClip, selfChain, selfHas25D, selfHas25D, innerBlankPt, 1, true, false); ok {
			t.Fatal("Step 1B direct hit (requireInLineBox=true) must reject blank area outside line box inside node bounds")
		}
		if h := hc.win.pipeline.hitTestScopeParticipants(scope, borderPt); !h.found || h.node != selfClip {
			t.Fatalf("topmost self-clipping border band hit = %+v, want selfClip", h)
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("ScopeRootRecursionGuardAndOnDoubleClickExemption", func(t *testing.T) {
		var childDblClicks int
		hc := newROSelHC(
			Column(
				SelectionScope(Column(
					Text("NestedSelectable").Selectable().ID("fz_nested_sel").Style(NewStyle().Width(160).Height(22).Build()),
					Div(Text("DblBlocked").ID("fz_dbl_txt").Style(NewStyle().Width(140).Height(22).Build())).
						ID("fz_dbl_child").OnDoubleClick(func(*Cx) { childDblClicks++ }),
					Text("AllowedBody").ID("fz_allowed_txt").Style(NewStyle().Width(140).Height(22).Build()),
				).ID("fz_outer_dbl_scope").OnDoubleClick(func(*Cx) {})),
				Text("SoloSelectable").Selectable().ID("fz_solo_sel").Style(NewStyle().Width(140).Height(22).Build()),
			),
			240, 140, 1, true,
		)
		defer hc.Close()

		tree := hc.win.pipeline.tree
		outer := roLookupNode(t, hc, "fz_outer_dbl_scope")
		nested := roLookupNode(t, hc, "fz_nested_sel")
		dblTxt := roLookupNode(t, hc, "fz_dbl_txt")
		allowed := roLookupNode(t, hc, "fz_allowed_txt")
		solo := roLookupNode(t, hc, "fz_solo_sel")

		// Nested Text.Selectable() inside an explicit SelectionScope is NOT an independent scope root;
		// enclosingSelectionScopeRoot resolves outer without recursion, and standalone Solo IS valid.
		if isValidSelectionScopeRoot(tree, nested) {
			t.Fatal("nested Text.Selectable inside SelectionScope must not be an independent scope root")
		}
		if got := enclosingSelectionScopeRoot(tree, nested); got != outer {
			t.Fatalf("enclosingSelectionScopeRoot(nested) = %v, want outer (%v)", got, outer)
		}
		if !isValidSelectionScopeRoot(tree, solo) || enclosingSelectionScopeRoot(tree, solo) != solo {
			t.Fatal("standalone Text.Selectable must be a valid scope root owning itself")
		}

		// Child OnDoubleClick blocks selection participation, while explicit SelectionScope root keeps
		// its n == scopeRoot exemption despite having OnDoubleClick.
		parts := collectScopeParticipants(tree, outer, nil)
		if len(parts) != 2 || parts[0] != nested || parts[1] != allowed {
			t.Fatalf("outer participants = %v, want [nested, allowed] (excluding dblTxt=%v)", parts, dblTxt)
		}
		if enclosingSelectionScopeRoot(tree, dblTxt) != nil {
			t.Fatal("text inside child OnDoubleClick subtree must be excluded from selection scope")
		}

		// Double-clicking dblTxt fires child OnDoubleClick without starting read-only selection.
		dblPt := Point{X: dblTxt.bounds.X + 10, Y: dblTxt.bounds.Y + 10}
		roSendMouseDown(hc, dblPt, ModifierNone, 1)
		roSendMouseUp(hc, dblPt)
		roSendMouseDown(hc, dblPt, ModifierNone, 2)
		roSendMouseUp(hc, dblPt)
		hc.Settle()
		if childDblClicks != 1 {
			t.Fatalf("child OnDoubleClick fired %d times, want 1", childDblClicks)
		}
		if hc.win.textSel.active {
			t.Fatal("double-clicking child OnDoubleClick subtree must not activate read-only selection")
		}

		// Dragging AllowedBody inside OnDoubleClick scope root selects normally.
		roSendMouseDown(hc, Point{X: allowed.bounds.X + 2, Y: allowed.bounds.Y + 10}, ModifierNone, 1)
		roSendMouseMove(hc, Point{X: allowed.bounds.X + 120, Y: allowed.bounds.Y + 10}, PointerButtonsPrimary)
		roSendMouseUp(hc, Point{X: allowed.bounds.X + 120, Y: allowed.bounds.Y + 10})
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText == "" {
			t.Fatalf("dragging AllowedBody inside OnDoubleClick scope root failed: snap=%+v ok=%v", snap, ok)
		}
	})

	t.Run("D4721_ParagraphAroundTripleClickAndDragTable", func(t *testing.T) {
		// Table-driven parity check between selectionUnitBounds(..., roSelectParagraph) and text.ParagraphAround.
		cases := []struct {
			name string
			s    string
			offs []int
		}{
			{name: "empty", s: "", offs: []int{-1, 0, 5}},
			{name: "single", s: "hello", offs: []int{-2, 0, 2, 5, 9}},
			{name: "lf", s: "a\nb\nc", offs: []int{0, 1, 2, 3, 4, 5}},
			{name: "crlf", s: "a\r\nb\r\nc", offs: []int{0, 1, 2, 3, 4, 5, 6, 7}},
			{name: "trailing_lf", s: "a\nb\n", offs: []int{0, 1, 2, 3, 4}},
		}
		for _, tc := range cases {
			node := &RenderNode{kind: kindText, cold: &nodeCold{text: &textCold{content: tc.s}}}
			for _, off := range tc.offs {
				gotS, gotE := selectionUnitBounds(node, off, roSelectParagraph)
				wantS, wantE := 0, 0
				if len(tc.s) > 0 {
					wantS, wantE = text.ParagraphAround(tc.s, max(0, min(off, len(tc.s))))
				}
				if gotS != wantS || gotE != wantE {
					t.Fatalf("case %s off=%d: selectionUnitBounds=(%d,%d), want text.ParagraphAround=(%d,%d)",
						tc.name, off, gotS, gotE, wantS, wantE)
				}
			}
		}

		// End-to-end triple-click on middle paragraph + drag backward, forward, and back to anchor paragraph.
		const multiPara = "alpha\nbeta\ngamma"
		hc := newROSelHC(
			SelectionScope(Div(
				Text(multiPara).ID("fz_para_txt").Style(NewStyle().Width(200).Build()),
			).ID("fz_para_scope")),
			240, 120, 1, true,
		)
		defer hc.Close()

		pNode := roLookupNode(t, hc, "fz_para_txt")
		hc.win.pipeline.ensureTextParagraphForBounds(pNode, 1)
		if pNode.cold.text.para == nil || len(pNode.cold.text.para.Lines) < 3 {
			t.Fatalf("expected >=3 lines for multiPara, got %v", pNode.cold.text.para)
		}
		linePt := func(li int) Point {
			cx, cy, aw := textContentBox(pNode)
			ox, top, lh, _ := richLineMetrics(pNode.cold.text, &pNode.cold.text.para.Lines[li], cx, cy, aw, 1)
			return Point{X: ox + 10, Y: top + lh*0.5}
		}
		pt0, pt1, pt2 := linePt(0), linePt(1), linePt(2)

		// Triple-click line 1 ("beta") -> selects "beta\n" (matching text.ParagraphAround).
		roSendMouseDown(hc, pt1, ModifierNone, 3)
		hc.Settle()
		wantMidS, wantMidE := text.ParagraphAround(multiPara, len("alpha\n")+1)
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != multiPara[wantMidS:wantMidE] {
			t.Fatalf("triple-click middle paragraph = %q (ok=%v), want %q", snap.PlainText, ok, multiPara[wantMidS:wantMidE])
		}
		// Drag backward to line 0 ("alpha") -> selects "alpha\nbeta\n".
		roSendMouseMove(hc, pt0, PointerButtonsPrimary)
		hc.Settle()
		wantBackS, _ := text.ParagraphAround(multiPara, 1)
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != multiPara[wantBackS:wantMidE] {
			t.Fatalf("triple-click drag backward = %q (ok=%v), want %q", snap.PlainText, ok, multiPara[wantBackS:wantMidE])
		}
		// Drag forward to line 2 ("gamma") -> selects "beta\ngamma".
		roSendMouseMove(hc, pt2, PointerButtonsPrimary)
		hc.Settle()
		_, wantFwdE := text.ParagraphAround(multiPara, len("alpha\nbeta\n")+1)
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != multiPara[wantMidS:wantFwdE] {
			t.Fatalf("triple-click drag forward = %q (ok=%v), want %q", snap.PlainText, ok, multiPara[wantMidS:wantFwdE])
		}
		// Drag back to anchor paragraph ("beta") -> shrinks back to "beta\n".
		roSendMouseMove(hc, pt1, PointerButtonsPrimary)
		roSendMouseUp(hc, pt1)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != multiPara[wantMidS:wantMidE] {
			t.Fatalf("triple-click drag back to anchor = %q (ok=%v), want %q", snap.PlainText, ok, multiPara[wantMidS:wantMidE])
		}
	})

	t.Run("NoHitCaptureBlock_LinkPromotionNoHit_SecondPointerLeaveAndMoveSwallow", func(t *testing.T) {
		// Case A: beginReadOnlySelectionCapture with !hit.found must clear prior selection,
		// decline installing capture/drag, and swallow subsequent Move until matching Up.
		var outerMoves, outerUps int
		hcA := newROSelHC(
			Div(Column(
				SelectionScope(Div(
					Text("ExistingSelection").ID("fz_nh_existing").Style(NewStyle().Width(180).Height(24).Build()),
				).ID("fz_nh_scope_good")),
				SelectionScope(Div(
					Text("BorderOccluded").ID("fz_nh_zero").
						Style(NewStyle().Width(24).Height(24).BorderWidth(12).OverflowHidden().Build()),
				).ID("fz_nh_scope_empty").Style(NewStyle().Width(180).Height(40).Build())),
			)).ID("fz_nh_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerMove:
					outerMoves++
				case PointerUp:
					outerUps++
				}
				return false
			}),
			240, 120, 1, true,
		)
		defer hcA.Close()

		goodScope := roLookupNode(t, hcA, "fz_nh_scope_good")
		goodTxt := roLookupNode(t, hcA, "fz_nh_existing")
		zeroTxt := roLookupNode(t, hcA, "fz_nh_zero")
		hcA.Run(func(any) {
			(&Cx{app: hcA.win.app, win: hcA.win}).SetReadOnlyTextSelection(goodScope.id,
				TextSelectionBoundary{NodeID: goodTxt.id, Offset: 0},
				TextSelectionBoundary{NodeID: goodTxt.id, Offset: 8},
			)
		})
		hcA.Settle()
		if !hcA.win.textSel.active {
			t.Fatal("precondition failed: expected active selection in goodScope")
		}
		outerMoves, outerUps = 0, 0
		ptEmpty := Point{X: zeroTxt.bounds.X + 12, Y: zeroTxt.bounds.Y + 12}
		if raw := hitTestTree(hcA.win.pipeline.tree, ptEmpty); raw != zeroTxt {
			t.Fatalf("precondition failed: expected hitTestTree to hit zeroTxt (%v), got %v", zeroTxt, raw)
		}
		roSendMouseDown(hcA, ptEmpty, ModifierNone, 1)
		if hcA.win.textSel.active || hcA.win.textSel.drag.active {
			t.Fatalf("!hit.found down left active=%v drag=%v, want false/false", hcA.win.textSel.active, hcA.win.textSel.drag.active)
		}
		if sess := roFindMouseSession(hcA); sess == nil || sess.capture.isActive() {
			t.Fatal("!hit.found down must not install pointer capture")
		}
		roSendMouseMove(hcA, Point{X: ptEmpty.X + 12, Y: ptEmpty.Y}, PointerButtonsPrimary)
		roSendMouseMove(hcA, Point{X: ptEmpty.X + 24, Y: ptEmpty.Y}, PointerButtonsPrimary)
		roSendMouseUp(hcA, Point{X: ptEmpty.X + 24, Y: ptEmpty.Y})
		if outerMoves != 0 || outerUps != 0 {
			t.Fatalf("!hit.found canceled gesture leaked moves=%d ups=%d, want 0/0", outerMoves, outerUps)
		}

		// Case B: promotePendingReadOnlyLink where both startPos and ev.Position return !hit.found
		// must NOT install a zero-anchor drag or capture, and must swallow subsequent Move/Up until Up.
		var linkCancels, linkMovesAfterCancel, linkUps int
		hcB := newROSelHC(
			Div(
				SelectionScope(Div(
					Rich(Span("PromoLinkText").Link(func(*Cx) {})).ID("fz_promo_link").
						Style(NewStyle().Width(180).Height(28).Build()),
				).ID("fz_promo_scope")),
			).ID("fz_promo_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerCancel:
					linkCancels++
				case PointerMove:
					linkMovesAfterCancel++
				case PointerUp:
					linkUps++
				}
				return false
			}),
			240, 100, 1, true,
		)
		defer hcB.Close()

		promoLink := roLookupNode(t, hcB, "fz_promo_link")
		ptLinkStart := Point{X: promoLink.bounds.X + 10, Y: promoLink.bounds.Y + 12}
		roSendMouseDown(hcB, ptLinkStart, ModifierNone, 1)
		if sess := roFindMouseSession(hcB); sess == nil || !sess.pendingReadOnlyLink.active {
			t.Fatal("precondition failed: expected pendingReadOnlyLink armed")
		}
		// Simulate participant becoming un-hittable before drag promotion threshold is crossed.
		promoLink.cold.text.redacted = true
		ptLinkDrag := Point{X: ptLinkStart.X + 30, Y: ptLinkStart.Y}
		roSendMouseMove(hcB, ptLinkDrag, PointerButtonsPrimary)
		if hcB.win.textSel.drag.active || hcB.win.textSel.active {
			t.Fatalf("promotePendingReadOnlyLink !hit.found installed drag=%v active=%v", hcB.win.textSel.drag.active, hcB.win.textSel.active)
		}
		if sess := roFindMouseSession(hcB); sess == nil || sess.capture.isActive() {
			t.Fatal("promotePendingReadOnlyLink !hit.found must not install capture")
		}
		if linkCancels == 0 {
			t.Fatal("promotePendingReadOnlyLink !hit.found expected PointerCancel delivery")
		}
		// Reset counter after the threshold-crossing move that triggered promotion cancellation:
		// every subsequent Move and the matching Up must be fully swallowed.
		linkMovesAfterCancel, linkUps = 0, 0
		roSendMouseMove(hcB, Point{X: ptLinkDrag.X + 15, Y: ptLinkDrag.Y}, PointerButtonsPrimary)
		roSendMouseMove(hcB, Point{X: ptLinkDrag.X + 30, Y: ptLinkDrag.Y}, PointerButtonsPrimary)
		roSendMouseUp(hcB, Point{X: ptLinkDrag.X + 30, Y: ptLinkDrag.Y})
		if linkMovesAfterCancel != 0 || linkUps != 0 {
			t.Fatalf("promotePendingReadOnlyLink !hit.found leaked post-cancel moves=%d ups=%d, want 0/0", linkMovesAfterCancel, linkUps)
		}

		// Case C: Rejected second primary Touch pointer while Mouse holds live RO drag:
		// keeps Mouse selection & focus intact, emits Cancel + Leave for Touch implicitChain,
		// and swallows all Touch Move/Up (and prevents re-Enter) until matching Up.
		var touchCancels, touchLeaves, touchMovesAfterCancel, touchUps, touchEntersAfterCancel int
		var sawTouchCancel bool
		hcC := newROSelHC(
			Div(
				SelectionScope(Column(
					Text("PrimaryDragText").ID("fz_p1_txt").Style(NewStyle().Width(200).Height(28).Build()),
					Div(
						Text("SecondPointerTarget").ID("fz_p2_txt").Style(NewStyle().Width(200).Height(28).Build()),
					).ID("fz_p2_box").OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.PointerID != 42 {
							return false
						}
						switch ev.Phase {
						case PointerCancel:
							touchCancels++
							sawTouchCancel = true
						case PointerLeave:
							touchLeaves++
						case PointerMove:
							if sawTouchCancel {
								touchMovesAfterCancel++
							}
						case PointerEnter:
							if sawTouchCancel {
								touchEntersAfterCancel++
							}
						case PointerUp:
							touchUps++
						}
						return false
					}),
				).ID("fz_p2_scope")),
			).ID("fz_p2_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.PointerID == 42 {
					switch ev.Phase {
					case PointerMove:
						if sawTouchCancel {
							touchMovesAfterCancel++
						}
					case PointerUp:
						touchUps++
					}
				}
				return false
			}),
			260, 120, 1, true,
		)
		defer hcC.Close()

		p1Txt := roLookupNode(t, hcC, "fz_p1_txt")
		p2Txt := roLookupNode(t, hcC, "fz_p2_txt")
		p2Scope := roLookupNode(t, hcC, "fz_p2_scope")

		// Primary mouse starts dragging and establishes active selection.
		roSendMouseDown(hcC, Point{X: p1Txt.bounds.X + 4, Y: p1Txt.bounds.Y + 12}, ModifierNone, 1)
		roSendMouseMove(hcC, Point{X: p1Txt.bounds.X + 90, Y: p1Txt.bounds.Y + 12}, PointerButtonsPrimary)
		hcC.Settle()
		snapBefore, ok := roSemTree(hcC).TextSelection()
		if !ok || snapBefore.PlainText == "" {
			t.Fatal("precondition failed: expected active Mouse RO drag selection")
		}
		focusBefore := hcC.FocusedNode()

		// Second primary Touch pointer presses on p2Txt inside scope -> rejected immediately.
		touchPos1 := Point{X: p2Txt.bounds.X + 12, Y: p2Txt.bounds.Y + 12}
		roSendPointer(hcC, PointerEvent{
			Phase:     PointerDown,
			Type:      PointerTouch,
			PointerID: 42,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Clicks:    1,
			Position:  touchPos1,
		})
		if touchCancels == 0 || touchLeaves == 0 {
			t.Fatalf("rejected second Touch pointer expected Cancel & Leave, got cancels=%d leaves=%d", touchCancels, touchLeaves)
		}
		if tIdx := hcC.win.input.findSessionIdx(42, PointerTouch); tIdx >= 0 && len(hcC.win.input.pointers[tIdx].implicitChain) != 0 {
			t.Fatalf("rejected second Touch pointer retained non-empty implicitChain: %v", hcC.win.input.pointers[tIdx].implicitChain)
		}
		// Subsequent Touch Move across p2Txt and p1Txt must be swallowed without re-Enter or Move delivery.
		roSendPointer(hcC, PointerEvent{
			Phase:     PointerMove,
			Type:      PointerTouch,
			PointerID: 42,
			Primary:   true,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: p2Txt.bounds.X + 50, Y: p2Txt.bounds.Y + 12},
		})
		roSendPointer(hcC, PointerEvent{
			Phase:     PointerMove,
			Type:      PointerTouch,
			PointerID: 42,
			Primary:   true,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: p1Txt.bounds.X + 10, Y: p1Txt.bounds.Y + 12},
		})
		roSendPointer(hcC, PointerEvent{
			Phase:     PointerUp,
			Type:      PointerTouch,
			PointerID: 42,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Position:  Point{X: p1Txt.bounds.X + 10, Y: p1Txt.bounds.Y + 12},
		})
		hcC.Settle()
		if touchMovesAfterCancel != 0 || touchEntersAfterCancel != 0 || touchUps != 0 {
			t.Fatalf("rejected second Touch pointer leaked post-cancel moves=%d enters=%d ups=%d, want 0/0/0",
				touchMovesAfterCancel, touchEntersAfterCancel, touchUps)
		}
		// Mouse selection and focus remain completely intact.
		if snapAfter, ok := roSemTree(hcC).TextSelection(); !ok || snapAfter.PlainText != snapBefore.PlainText {
			t.Fatalf("rejected second Touch corrupted Mouse selection: before=%q after=%q (ok=%v)", snapBefore.PlainText, snapAfter.PlainText, ok)
		}
		if hcC.FocusedNode() != focusBefore || hcC.FocusedNode() != uint64(p2Scope.id) {
			t.Fatalf("rejected second Touch altered focus: got=%d want=%d", hcC.FocusedNode(), focusBefore)
		}
		roSendMouseUp(hcC, Point{X: p1Txt.bounds.X + 90, Y: p1Txt.bounds.Y + 12})
	})

	t.Run("DarwinExtendKeyClassifierAndCaptureClearPlacement", func(t *testing.T) {
		cases := []struct {
			name string
			goos string
			key  KeyName
			mods Modifiers
			want roKeyMoveKind
		}{
			{"darwin_shift_home", "darwin", KeyHome, ModifierShift, roKeyMoveDocStart},
			{"darwin_shift_end", "darwin", KeyEnd, ModifierShift, roKeyMoveDocEnd},
			{"darwin_cmd_shift_home_none", "darwin", KeyHome, ModifierCommand | ModifierShift, roKeyMoveNone},
			{"darwin_cmd_shift_end_none", "darwin", KeyEnd, ModifierCommand | ModifierShift, roKeyMoveNone},
			{"darwin_opt_shift_home_none", "darwin", KeyHome, ModifierAlt | ModifierShift, roKeyMoveNone},
			{"darwin_cmd_shift_left", "darwin", KeyLeft, ModifierCommand | ModifierShift, roKeyMoveLineStart},
			{"darwin_cmd_shift_right", "darwin", KeyRight, ModifierCommand | ModifierShift, roKeyMoveLineEnd},
			{"darwin_cmd_shift_up", "darwin", KeyUp, ModifierCommand | ModifierShift, roKeyMoveDocStart},
			{"darwin_cmd_shift_down", "darwin", KeyDown, ModifierCommand | ModifierShift, roKeyMoveDocEnd},
			{"darwin_opt_shift_left", "darwin", KeyLeft, ModifierAlt | ModifierShift, roKeyMoveWordLeft},
			{"darwin_opt_shift_right", "darwin", KeyRight, ModifierAlt | ModifierShift, roKeyMoveWordRight},
			{"darwin_shift_unknown", "darwin", KeyName("x"), ModifierShift, roKeyMoveNone},
			{"darwin_extra_mods_none", "darwin", KeyLeft, ModifierControl | ModifierAlt | ModifierShift, roKeyMoveNone},
			{"linux_shift_home", "linux", KeyHome, ModifierShift, roKeyMoveLineStart},
			{"linux_shift_end", "linux", KeyEnd, ModifierShift, roKeyMoveLineEnd},
			{"linux_ctrl_shift_home", "linux", KeyHome, ModifierControl | ModifierShift, roKeyMoveDocStart},
			{"linux_ctrl_shift_end", "linux", KeyEnd, ModifierControl | ModifierShift, roKeyMoveDocEnd},
			{"linux_ctrl_shift_left", "linux", KeyLeft, ModifierControl | ModifierShift, roKeyMoveWordLeft},
			{"linux_ctrl_shift_right", "linux", KeyRight, ModifierControl | ModifierShift, roKeyMoveWordRight},
			{"linux_ctrl_shift_up_none", "linux", KeyUp, ModifierControl | ModifierShift, roKeyMoveNone},
		}
		for _, tc := range cases {
			mod := modKeyForOS(tc.goos)
			word := wordModForOS(tc.goos)
			got := classifyReadOnlyExtendKey(KeyEvent{Key: tc.key, Modifiers: tc.mods}, mod, word, tc.goos)
			if got != tc.want {
				t.Fatalf("case %s: classifyReadOnlyExtendKey = %v, want %v", tc.name, got, tc.want)
			}
		}

		// End-to-end capture clear placement: unrecognized Shift+X keeps live RO capture,
		// valid Shift+Right clears it, and Mod+A (selectAllInScope) clears it immediately.
		hc := newROSelHC(
			SelectionScope(Div(
				Text("CaptureClearCheck").ID("fz_cap_txt").Style(NewStyle().Width(200).Height(24).Build()),
			).ID("fz_cap_scope")),
			240, 100, 1, true,
		)
		defer hc.Close()

		scope := roLookupNode(t, hc, "fz_cap_scope")
		txt := roLookupNode(t, hc, "fz_cap_txt")
		pt := Point{X: txt.bounds.X + 8, Y: txt.bounds.Y + 10}

		roSendMouseDown(hc, pt, ModifierNone, 1)
		hc.Settle()
		if sess := roFindMouseSession(hc); sess == nil || !sess.capture.isReadOnlySelection() {
			t.Fatal("precondition failed: expected active RO capture")
		}
		// Unrecognized Shift+X (roKeyMoveNone) must NOT drop live RO capture.
		roSendKey(hc, KeyName("x"), ModifierShift, false)
		if sess := roFindMouseSession(hc); sess == nil || !sess.capture.isReadOnlySelection() {
			t.Fatal("unrecognized Shift+X must not clear active RO selection capture")
		}
		// Valid Shift+Right MUST clear active RO capture.
		roSendKey(hc, KeyRight, ModifierShift, false)
		if sess := roFindMouseSession(hc); sess != nil && sess.capture.isActive() {
			t.Fatal("valid Shift+Right failed to clear active RO selection capture")
		}
		roSendMouseUp(hc, pt)
		hc.Settle()

		// Re-arm live RO capture and trigger selectAllInScope via Mod+A.
		roSendMouseDown(hc, pt, ModifierNone, 1)
		hc.Settle()
		if sess := roFindMouseSession(hc); sess == nil || !sess.capture.isReadOnlySelection() {
			t.Fatal("precondition failed: expected re-armed RO capture before Mod+A")
		}
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		handled := hc.win.dispatchKeyL16ReadOnlySelectionForOS(hc.win.pipeline.tree, scope.id, hc.win.focus.pendingSeq,
			KeyEvent{Key: "a", Modifiers: ModifierCommand}, "darwin")
		hc.win.input.leaveInputDispatch()
		if !handled {
			t.Fatal("Cmd+A on darwin failed to dispatch selectAllInScope")
		}
		if sess := roFindMouseSession(hc); sess != nil && sess.capture.isActive() {
			t.Fatal("selectAllInScope (Mod+A) failed to clear active RO selection capture")
		}
		roSendMouseUp(hc, pt)
	})

	t.Run("InlineCap32_33SlowPathAndIdleColdResolution", func(t *testing.T) {
		for _, count := range []int{selectionParticipantsInlineCap, selectionParticipantsInlineCap + 1} {
			children := make([]Element, count)
			for i := range count {
				children[i] = Text(fmt.Sprintf("P%02d", i)).ID(fmt.Sprintf("fz_cap_%d_%02d", count, i)).
					Style(NewStyle().Width(80).Height(16).Build())
			}
			hc := newROSelHC(
				SelectionScope(Column(children...).ID(fmt.Sprintf("fz_cap_scope_%d", count))),
				160, float32(count*16+20), 1, true,
			)
			scope := roLookupNode(t, hc, fmt.Sprintf("fz_cap_scope_%d", count))
			first := roLookupNode(t, hc, fmt.Sprintf("fz_cap_%d_00", count))
			last := roLookupNode(t, hc, fmt.Sprintf("fz_cap_%d_%02d", count, count-1))

			var buf [selectionParticipantsInlineCap]*RenderNode
			parts := collectScopeParticipants(hc.win.pipeline.tree, scope, buf[:0])
			if len(parts) != count {
				hc.Close()
				t.Fatalf("count=%d: collectScopeParticipants len = %d, want %d", count, len(parts), count)
			}
			// Drag from first to last participant via single-pass updateReadOnlySelectionDragAt.
			startPt := Point{X: first.bounds.X + 1, Y: first.bounds.Y + 8}
			endPt := Point{X: last.bounds.X + 70, Y: last.bounds.Y + 8}
			roSendMouseDown(hc, startPt, ModifierNone, 1)
			roSendMouseMove(hc, endPt, PointerButtonsPrimary)
			roSendMouseUp(hc, endPt)
			hc.Settle()

			// Exercise cold entry #8 (resolveIdleMainTextSelection with st == nil).
			res := hc.win.pipeline.resolveIdleMainTextSelection()
			if !res.active || len(res.segments) != count {
				hc.Close()
				t.Fatalf("count=%d: resolveIdleMainTextSelection active=%v segs=%d, want true/%d", count, res.active, len(res.segments), count)
			}
			assertNoVerifyErr(t, hc)
			hc.Close()
		}
	})

	t.Run("RunFallbackInPaintTxUnifiedRestartGateWithActiveSelAndPinnedRow", func(t *testing.T) {
		// Case 1: Active read-only selection + PinnedRow child ErrorBoundary paint panic
		// exercises activeSelRestart && pinnedRestart unified dirty-mark restart gate.
		failPin := NewState(false)
		pinRef := NewRef()
		pinCtrl := NewScrollController()
		hcPin := newROSelHC(
			Column(
				SelectionScope(Div(
					Text("PinnedRestartSel").ID("fz_eb_pin_sel").Style(NewStyle().Width(180).Height(22).Build()),
				).ID("fz_eb_pin_scope")),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: pinCtrl,
					Child: PinnedRow(
						PinnedRowSpec{
							ScrollSource: pinRef,
							StartCount:   1,
							EndCount:     1,
							PinSurface:   ColorSurface,
						},
						Div(Text("L")).Style(NewStyle().Width(60).Height(24).Build()),
						ErrorBoundary(
							func(*Cx) Element {
								return Canvas(func(p *Painter) {
									if failPin.Get(p) {
										panic(errors.New("pinned-row-paint-panic"))
									}
									p.FillRect(0, 0, 40, 20, RGB(0x2266aa))
								}).Style(NewStyle().Width(160).Height(24).Build())
							},
							func(error, func()) Element {
								return Div(Text("pin-fb")).ID("fz_eb_pin_fb").Style(NewStyle().Width(160).Height(24).Build())
							},
						),
						Div(Text("R")).Style(NewStyle().Width(60).Height(24).Build()),
					).Style(NewStyle().Width(280).Height(28).Build()),
				}).Ref(pinRef).Style(NewStyle().Width(200).Height(34).Build()),
			),
			240, 120, 1, true,
		)
		defer hcPin.Close()

		pinScope := roLookupNode(t, hcPin, "fz_eb_pin_scope")
		pinSelTxt := roLookupNode(t, hcPin, "fz_eb_pin_sel")
		hcPin.Run(func(any) {
			(&Cx{app: hcPin.win.app, win: hcPin.win}).SetReadOnlyTextSelection(pinScope.id,
				TextSelectionBoundary{NodeID: pinSelTxt.id, Offset: 0},
				TextSelectionBoundary{NodeID: pinSelTxt.id, Offset: 6},
			)
		})
		hcPin.Settle()
		if !hcPin.win.textSel.active || len(hcPin.Errors()) != 0 {
			t.Fatalf("Case 1 precondition failed: active=%v errs=%v", hcPin.win.textSel.active, hcPin.Errors())
		}
		failPin.Set(true)
		hcPin.Settle()
		if _, err := hcPin.Inspect("fz_eb_pin_fb"); err != nil {
			t.Fatalf("expected PinnedRow paint fallback mounted: %v", err)
		}
		assertNoVerifyErr(t, hcPin)

		// Case 2: Active read-only selection inside Modal Overlay + Modal Overlay ErrorBoundary paint panic
		// genuinely hits BOTH activeSelRestart && modalOrOvRootRestart in runFallbackInPaintTx.
		failModal := NewState(false)
		hcModal := newROSelHC(
			Column(
				Div(Text("Main")).Style(NewStyle().Width(80).Height(20).Build()),
				Overlay(OverlaySpec{
					Modal:    true,
					Position: &Point{X: 10, Y: 20},
					Content: func(*Cx) Element {
						return Column(
							SelectionScope(Div(
								Text("ModalRestartSel").ID("fz_eb_mod_sel").Style(NewStyle().Width(180).Height(22).Build()),
							).ID("fz_eb_mod_scope")),
							ErrorBoundary(
								func(*Cx) Element {
									return Canvas(func(p *Painter) {
										if failModal.Get(p) {
											panic(errors.New("modal-paint-panic"))
										}
										p.FillRect(0, 0, 40, 20, RGB(0x22aa66))
									}).Style(NewStyle().Width(100).Height(28).Build())
								},
								func(error, func()) Element {
									return Div(Text("modal-fb")).ID("fz_eb_mod_fb").Style(NewStyle().Width(100).Height(28).Build())
								},
							),
						)
					},
				}),
			),
			240, 140, 1, true,
		)
		defer hcModal.Close()

		modScope := roLookupNode(t, hcModal, "fz_eb_mod_scope")
		modSelTxt := roLookupNode(t, hcModal, "fz_eb_mod_sel")
		hcModal.Run(func(any) {
			(&Cx{app: hcModal.win.app, win: hcModal.win}).SetReadOnlyTextSelection(modScope.id,
				TextSelectionBoundary{NodeID: modSelTxt.id, Offset: 0},
				TextSelectionBoundary{NodeID: modSelTxt.id, Offset: 5},
			)
		})
		hcModal.Settle()
		if !hcModal.win.textSel.active || len(hcModal.Errors()) != 0 {
			t.Fatalf("Case 2 precondition failed: active=%v errs=%v", hcModal.win.textSel.active, hcModal.Errors())
		}
		failModal.Set(true)
		hcModal.Settle()
		if _, err := hcModal.Inspect("fz_eb_mod_fb"); err != nil {
			t.Fatalf("expected Modal overlay paint fallback mounted: %v", err)
		}
		assertNoVerifyErr(t, hcModal)

		// Case 3: Active read-only selection on main tree + non-modal Overlay root (vp == nil) ErrorBoundary
		// paint panic genuinely hits BOTH activeSelRestart && modalOrOvRootRestart (vp == nil branch).
		failNonMod := NewState(false)
		hcNonMod := newROSelHC(
			Column(
				SelectionScope(Div(
					Text("NonModalMainSel").ID("fz_eb_nm_sel").Style(NewStyle().Width(180).Height(22).Build()),
				).ID("fz_eb_nm_scope")),
				Overlay(OverlaySpec{
					Modal:    false,
					Position: &Point{X: 10, Y: 40},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Canvas(func(p *Painter) {
									if failNonMod.Get(p) {
										panic(errors.New("nonmodal-ov-root-paint-panic"))
									}
									p.FillRect(0, 0, 40, 20, RGB(0x4488cc))
								}).Style(NewStyle().Width(100).Height(28).Build())
							},
							func(error, func()) Element {
								return Div(Text("nonmodal-fb")).ID("fz_eb_nm_fb").Style(NewStyle().Width(100).Height(28).Build())
							},
						)
					},
				}),
			),
			240, 140, 1, true,
		)
		defer hcNonMod.Close()

		nmScope := roLookupNode(t, hcNonMod, "fz_eb_nm_scope")
		nmSelTxt := roLookupNode(t, hcNonMod, "fz_eb_nm_sel")
		hcNonMod.Run(func(any) {
			(&Cx{app: hcNonMod.win.app, win: hcNonMod.win}).SetReadOnlyTextSelection(nmScope.id,
				TextSelectionBoundary{NodeID: nmSelTxt.id, Offset: 0},
				TextSelectionBoundary{NodeID: nmSelTxt.id, Offset: 8},
			)
		})
		hcNonMod.Settle()
		if !hcNonMod.win.textSel.active || len(hcNonMod.Errors()) != 0 {
			t.Fatalf("Case 3 precondition failed: active=%v errs=%v", hcNonMod.win.textSel.active, hcNonMod.Errors())
		}
		failNonMod.Set(true)
		hcNonMod.Settle()
		if _, err := hcNonMod.Inspect("fz_eb_nm_fb"); err != nil {
			t.Fatalf("expected non-modal overlay root paint fallback mounted: %v", err)
		}
		assertNoVerifyErr(t, hcNonMod)
	})
}

func TestReadOnlySelectionR1DualReviewRegressions(t *testing.T) {
	t.Run("P1_1_StreamingAltTextAppendedAfterSelectionPreservesActiveSelection", func(t *testing.T) {
		// Single-node & multi-node high-endpoint: streaming an AlternativeText span strictly AFTER
		// the active selection must preserve the selection (richAltTextFingerprint returns 0 when
		// no altText span overlaps [0, uptoEnd)), whereas mutating an altText span INSIDE [0, uptoEnd)
		// produces a non-zero fingerprint and invalidates as expected.
		streamStep := NewState(0)
		hc := newROSelHC(Func(func(cx *Cx) Element {
			step := streamStep.Get(cx)
			var spansA, spansB []TextSpan
			switch step {
			case 0:
				spansA = []TextSpan{Span("Hello world")}
				spansB = []TextSpan{Span("Second node")}
			case 1:
				// Single-node: append AlternativeText span strictly after "Hello" (offset >= 5).
				spansA = []TextSpan{Span("Hello world"), Span(" [img]").AlternativeText("IMAGE")}
				spansB = []TextSpan{Span("Second node")}
			case 2:
				// Multi-node high-endpoint B: keep low endpoint A unchanged and append AlternativeText strictly after B@3.
				spansA = []TextSpan{Span("Hello world")}
				spansB = []TextSpan{Span("Second node"), Span(" [tag]").AlternativeText("TAG")}
			default:
				// Replace prefix inside [0, uptoEnd) with AlternativeText -> must invalidate.
				spansA = []TextSpan{Span("Hello").AlternativeText("HI"), Span(" world")}
				spansB = []TextSpan{Span("Second node")}
			}
			return SelectionScope(Column(
				Rich(spansA...).ID("r1d_p11_a").Style(NewStyle().Width(200).Height(22).Build()),
				Rich(spansB...).ID("r1d_p11_b").Style(NewStyle().Width(200).Height(22).Build()),
			).ID("r1d_p11_scope"))
		}), 240, 100, 1, true)
		defer hc.Close()

		scope := roLookupNode(t, hc, "r1d_p11_scope")
		nodeA := roLookupNode(t, hc, "r1d_p11_a")
		nodeB := roLookupNode(t, hc, "r1d_p11_b")

		// 1. Single-node selection [0..5] ("Hello") survives trailing AlternativeText append.
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scope.id,
				TextSelectionBoundary{NodeID: nodeA.id, Offset: 0},
				TextSelectionBoundary{NodeID: nodeA.id, Offset: 5},
			)
		})
		hc.Settle()
		streamStep.Set(1)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "Hello" {
			t.Fatalf("single-node selection cleared after trailing AlternativeText append: snap=%+v ok=%v", snap, ok)
		}
		if fp := richAltTextFingerprint(nodeA.cold.text, 5); fp != 0 {
			t.Fatalf("richAltTextFingerprint outside altText range = %d, want 0", fp)
		}

		// 2. Multi-node selection A@0..B@3 survives trailing AlternativeText append on high endpoint B.
		streamStep.Set(0)
		hc.Settle()
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scope.id,
				TextSelectionBoundary{NodeID: nodeA.id, Offset: 0},
				TextSelectionBoundary{NodeID: nodeB.id, Offset: 3},
			)
		})
		hc.Settle()
		streamStep.Set(2)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "Hello world\nSec" {
			t.Fatalf("multi-node selection cleared after trailing AlternativeText append on high endpoint: snap=%+v ok=%v", snap, ok)
		}

		// 3. Control: adding AlternativeText INSIDE [0, uptoEnd) returns non-zero fingerprint and clears selection.
		streamStep.Set(3)
		hc.Settle()
		if fp := richAltTextFingerprint(nodeA.cold.text, 5); fp == 0 {
			t.Fatal("richAltTextFingerprint inside altText range must be non-zero")
		}
		if hc.win.textSel.active {
			t.Fatal("mutating AlternativeText inside active selection range must invalidate selection")
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("R2_P1_StreamingLiveDragAnchorEvolutionAndDestructiveInvalidation", func(t *testing.T) {
		// (1) Active single-node drag on nodeA -> streaming prefix append " world" -> continue dragging
		// into nodeB preserves active selection ("Hello world\nWor") and live drag (!stale).
		textA := NewState("Hello")
		hc := newROSelHC(Func(func(cx *Cx) Element {
			return SelectionScope(Column(
				Text(textA.Get(cx)).ID("r2_p1_a").Style(NewStyle().Width(200).Height(24).Build()),
				Text("World").ID("r2_p1_b").Style(NewStyle().Width(200).Height(24).Build()),
			).ID("r2_p1_scope"))
		}), 240, 100, 1, true)
		defer hc.Close()

		nodeA := roLookupNode(t, hc, "r2_p1_a")
		nodeB := roLookupNode(t, hc, "r2_p1_b")
		hc.win.pipeline.ensureTextParagraphForBounds(nodeA, 1)
		hc.win.pipeline.ensureTextParagraphForBounds(nodeB, 1)
		bLine := &nodeB.cold.text.para.Lines[0]
		bCX, bCY, bAW := textContentBox(nodeB)
		bOX, bTop, bH, _ := richLineMetrics(nodeB.cold.text, bLine, bCX, bCY, bAW, 1)
		ptB3 := Point{X: bOX + bLine.CaretXAffinity(3, text.AffinityStrong), Y: bTop + bH*0.5}

		// Start drag on nodeA [0..5] ("Hello").
		ptA0 := Point{X: nodeA.bounds.X + 1, Y: nodeA.bounds.Y + 10}
		ptAEnd := Point{X: nodeA.bounds.X + 150, Y: nodeA.bounds.Y + 10}
		roSendMouseDown(hc, ptA0, ModifierNone, 1)
		roSendMouseMove(hc, ptAEnd, PointerButtonsPrimary)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "Hello" {
			t.Fatalf("case 1 initial drag = %q (ok=%v), want Hello", snap.PlainText, ok)
		}
		// Stream-append " world" while drag is held, then continue dragging into nodeB@3.
		textA.Set("Hello world")
		hc.Settle()
		if !hc.win.textSel.drag.active || hc.win.textSel.drag.stale {
			t.Fatalf("case 1 live drag unexpectedly invalidated on streaming append: %+v", hc.win.textSel.drag)
		}
		roSendMouseMove(hc, ptB3, PointerButtonsPrimary)
		hc.Settle()
		if !hc.win.textSel.drag.active || hc.win.textSel.drag.stale {
			t.Fatalf("case 1 live drag killed after continuing into nodeB: %+v", hc.win.textSel.drag)
		}
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "Hello world\nWor" {
			t.Fatalf("case 1 post-stream cross-node drag = %q (ok=%v), want \"Hello world\\nWor\"", snap.PlainText, ok)
		}
		roSendMouseUp(hc, ptB3)
		hc.Settle()

		// (2) Collapsed pointer down at a@0 (inactive selection, live drag) -> stream append -> drag into b.
		textA.Set("Hello")
		hc.Settle()
		roSendMouseDown(hc, ptA0, ModifierNone, 1)
		hc.Settle()
		if hc.win.textSel.active || !hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatalf("case 2 precondition failed: active=%v liveDrag=%v", hc.win.textSel.active, hc.win.hasLiveReadOnlySelectionDrag())
		}
		textA.Set("Hello world")
		hc.Settle()
		if !hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatalf("case 2 collapsed drag stale after streaming append: %+v", hc.win.textSel.drag)
		}
		roSendMouseMove(hc, ptB3, PointerButtonsPrimary)
		hc.Settle()
		if !hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatalf("case 2 live drag killed after continuing from collapsed append into nodeB: %+v", hc.win.textSel.drag)
		}
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "Hello world\nWor" {
			t.Fatalf("case 2 collapsed->append->drag = %q (ok=%v), want \"Hello world\\nWor\"", snap.PlainText, ok)
		}
		roSendMouseUp(hc, ptB3)
		hc.Settle()

		// (3) Double-click word drag on "cafe" -> streaming combining mark "\u0301" -> inward grapheme snap
		// evolves anchorUnitEnd cleanly and subsequent drag into nodeB survives; plus unit collapse (sOff>=eOff)
		// when reversed drag over "a e" loses single-rune anchor word "e" to combining mark "\u0301".
		textA.Set("cafe")
		hc.Settle()
		roSendMouseDown(hc, Point{X: nodeA.bounds.X + 8, Y: nodeA.bounds.Y + 10}, ModifierNone, 2)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "cafe" {
			t.Fatalf("case 3a double-click = %q (ok=%v), want cafe", snap.PlainText, ok)
		}
		textA.Set("cafe\u0301")
		hc.Settle()
		if !hc.win.hasLiveReadOnlySelectionDrag() || hc.win.textSel.drag.anchorUnitEnd.offset != 3 {
			t.Fatalf("case 3a combining mark append did not evolve anchorUnitEnd to 3: %+v", hc.win.textSel.drag)
		}
		roSendMouseMove(hc, ptB3, PointerButtonsPrimary)
		hc.Settle()
		if !hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatalf("case 3a live word drag killed after continuing into nodeB: %+v", hc.win.textSel.drag)
		}
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "cafe\u0301\nWorld" {
			t.Fatalf("case 3a word drag after combining mark = %q (ok=%v), want \"cafe\\u0301\\nWorld\"", snap.PlainText, ok)
		}
		roSendMouseUp(hc, ptB3)
		hc.Settle()

		// Case 3b: Double-click single-rune word "e" in "a e", drag backward to "a", then append "\u0301":
		// active selection shrinks to "a " while anchor word [2,3) collapses (sOff==eOff==2) -> drag marked stale.
		textA.Set("a e")
		hc.Settle()
		hc.win.pipeline.ensureTextParagraphForBounds(nodeA, 1)
		aLine := &nodeA.cold.text.para.Lines[0]
		aCX, aCY, aAW := textContentBox(nodeA)
		aOX, aTop, aH, _ := richLineMetrics(nodeA.cold.text, aLine, aCX, aCY, aAW, 1)
		ptWordE := Point{X: aOX + aLine.CaretXAffinity(2, text.AffinityStrong) + 2, Y: aTop + aH*0.5}
		roSendMouseDown(hc, ptWordE, ModifierNone, 2)
		roSendMouseMove(hc, ptA0, PointerButtonsPrimary)
		hc.Settle()
		if snap, ok := roSemTree(hc).TextSelection(); !ok || snap.PlainText != "a e" {
			t.Fatalf("case 3b reversed word drag = %q (ok=%v), want \"a e\"", snap.PlainText, ok)
		}
		textA.Set("a e\u0301")
		hc.Settle()
		if !hc.win.textSel.drag.stale {
			t.Fatalf("case 3b collapsed anchor unit (sOff>=eOff) must mark live drag stale: %+v", hc.win.textSel.drag)
		}
		if sess := roFindMouseSession(hc); sess != nil && sess.capture.isActive() {
			t.Fatal("case 3b collapsed anchor unit must clear active RO selection capture")
		}
		roSendMouseUp(hc, ptA0)
		hc.Settle()

		// (4) Collapsed pointer down at a@0 -> destructive shrink ("Hello" -> "Hi"), hiding nodeA,
		// and moving nodeA into SelectionExcluded all mark drag.stale = true and clear capture on that exact frame.
		text4A := NewState("Hello")
		hideA := NewState(false)
		exclA := NewState(false)
		hc4 := newROSelHC(Func(func(cx *Cx) Element {
			var aEl Element = Text(text4A.Get(cx)).ID("r2_p1_4a").Style(NewStyle().Width(200).Height(24).Hidden(hideA.Get(cx)).Build())
			if exclA.Get(cx) {
				aEl = SelectionExcluded(aEl)
			}
			return SelectionScope(Column(
				aEl,
				Text("World").ID("r2_p1_4b").Style(NewStyle().Width(200).Height(24).Build()),
			).ID("r2_p1_4scope"))
		}), 240, 100, 1, true)
		defer hc4.Close()

		// 4a: destructive text shrink
		node4A := roLookupNode(t, hc4, "r2_p1_4a")
		pt4A0 := Point{X: node4A.bounds.X + 1, Y: node4A.bounds.Y + 10}
		roSendMouseDown(hc4, pt4A0, ModifierNone, 1)
		hc4.Settle()
		if !hc4.win.hasLiveReadOnlySelectionDrag() {
			t.Fatal("case 4a precondition failed: expected live collapsed drag")
		}
		text4A.Set("Hi")
		hc4.Settle()
		if !hc4.win.textSel.drag.stale {
			t.Fatalf("case 4a destructive shrink failed to mark collapsed drag stale on same frame: %+v", hc4.win.textSel.drag)
		}
		if sess := roFindMouseSession(hc4); sess != nil && sess.capture.isActive() {
			t.Fatal("case 4a destructive shrink must clear active RO selection capture")
		}
		roSendMouseUp(hc4, pt4A0)
		hc4.Settle()

		// 4b: hiding nodeA mid-drag marks drag.stale = true and clears capture on same frame.
		text4A.Set("Hello")
		hc4.Settle()
		roSendMouseDown(hc4, pt4A0, ModifierNone, 1)
		hc4.Settle()
		if !hc4.win.hasLiveReadOnlySelectionDrag() {
			t.Fatal("case 4b precondition failed: expected live collapsed drag before hiding nodeA")
		}
		hideA.Set(true)
		hc4.Settle()
		if !hc4.win.textSel.drag.stale {
			t.Fatalf("case 4b hiding nodeA failed to mark drag stale: %+v", hc4.win.textSel.drag)
		}
		if sess := roFindMouseSession(hc4); sess != nil && sess.capture.isActive() {
			t.Fatal("case 4b hiding nodeA must clear active RO selection capture")
		}
		roSendMouseUp(hc4, pt4A0)
		hideA.Set(false)
		hc4.Settle()

		// 4c: moving nodeA into SelectionExcluded mid-drag marks drag.stale = true and clears capture on same frame.
		roSendMouseDown(hc4, pt4A0, ModifierNone, 1)
		hc4.Settle()
		if !hc4.win.hasLiveReadOnlySelectionDrag() {
			t.Fatal("case 4c precondition failed: expected live collapsed drag before excluding nodeA")
		}
		exclA.Set(true)
		hc4.Settle()
		if !hc4.win.textSel.drag.stale {
			t.Fatalf("case 4c excluding nodeA failed to mark drag stale: %+v", hc4.win.textSel.drag)
		}
		if sess := roFindMouseSession(hc4); sess != nil && sess.capture.isActive() {
			t.Fatal("case 4c excluding nodeA must clear active RO selection capture")
		}
		roSendMouseUp(hc4, pt4A0)
		hc4.Settle()
		assertNoVerifyErr(t, hc4)
		assertNoVerifyErr(t, hc)
	})

	t.Run("R2_P2A_CrossScopeFocusSwitchResetsGoalXPx", func(t *testing.T) {
		// Two side-by-side columns with separate SelectionScopes: establish a high goalXPx in the
		// right-hand scope via Shift+Down, switch focus to the left-hand scope, and press Shift+Down.
		// Left scope must compute its own column-0 goalXPx (landing near offset 0 on line 2), NOT
		// reuse the right scope's high goalXPx (which would snap to the end of line 2).
		hc := newROSelHC(
			Row(
				SelectionScope(Column(
					Text("LeftLineZero123456").ID("r2_p2a_l1").Style(NewStyle().Width(150).Height(22).Build()),
					Text("LeftLineOne1234567").ID("r2_p2a_l2").Style(NewStyle().Width(150).Height(22).Build()),
				).ID("r2_p2a_scope_l").Style(NewStyle().Width(160).Build())),
				SelectionScope(Column(
					Text("RightLineZero12345").ID("r2_p2a_r1").Style(NewStyle().Width(150).Height(22).Build()),
					Text("RightLineOne123456").ID("r2_p2a_r2").Style(NewStyle().Width(150).Height(22).Build()),
				).ID("r2_p2a_scope_r").Style(NewStyle().Width(160).Build())),
			),
			360, 100, 1, true,
		)
		defer hc.Close()

		scopeL := roLookupNode(t, hc, "r2_p2a_scope_l")
		scopeR := roLookupNode(t, hc, "r2_p2a_scope_r")
		l2 := roLookupNode(t, hc, "r2_p2a_l2")
		r1 := roLookupNode(t, hc, "r2_p2a_r1")

		// Seed high goalXPx in right scope (X >= 160 + caret near end of RightLineZero12345).
		hc.Focus(uint64(scopeR.id))
		hc.Settle()
		hc.Run(func(any) {
			(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scopeR.id,
				TextSelectionBoundary{NodeID: r1.id, Offset: 0},
				TextSelectionBoundary{NodeID: r1.id, Offset: len("RightLineZero12345")},
			)
		})
		hc.Settle()
		roSendKey(hc, KeyDown, ModifierShift, false)
		hc.Settle()
		if !hc.win.textSel.hasGoalX || hc.win.textSel.goalXPx < 200 {
			t.Fatalf("precondition failed: expected right-scope hasGoalX=true goalXPx>=200, got %v/%v",
				hc.win.textSel.hasGoalX, hc.win.textSel.goalXPx)
		}

		// Switch focus to left scope while right scope's selection & high goalXPx are still present,
		// then press Shift+Down -> left scope must reset goalXPx to left scope's col-0 X and land at l2@0.
		hc.Focus(uint64(scopeL.id))
		hc.Settle()
		roSendKey(hc, KeyDown, ModifierShift, false)
		hc.Settle()
		if hc.win.textSel.scopeID != scopeL.id || hc.win.textSel.focus.nodeID != l2.id || hc.win.textSel.focus.offset != 0 {
			t.Fatalf("R2 P2-A: cross-scope Shift+Down reused stale goalXPx: scope=%d focus=%+v goalX=%v (want l2@0)",
				hc.win.textSel.scopeID, hc.win.textSel.focus, hc.win.textSel.goalXPx)
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("P1_2_ChordedAndLinkPromoSuppressedMovesAndPrimaryFirstRelease", func(t *testing.T) {
		// Case A: Captured-down chorded Secondary absorbed under RO capture -> Primary released first ->
		// held Secondary Move must be swallowed with zero Move leak and zero hover/scrollbar hover sync,
		// and releasing Secondary clears both suppressedUpButtons and suppressedMoveButtons.
		var outerMoves, hoverEnters, outerUps int
		ctrl := NewScrollController()
		var items []Element
		for i := range 12 {
			items = append(items, Text(fmt.Sprintf("ScrollRow %02d", i)).Style(NewStyle().Width(120).Height(20).Build()))
		}
		hc := newROSelHC(
			Div(Row(
				SelectionScope(Column(
					Text("ChordBodyText").ID("r1d_p12_body").Style(NewStyle().Width(140).Height(26).Build()),
					Rich(Span("ChordLinkText").Link(func(*Cx) {})).ID("r1d_p12_link").Style(NewStyle().Width(140).Height(26).Build()),
				).ID("r1d_p12_scope")),
				Div(Text("HoverBox")).ID("r1d_p12_hover").Style(NewStyle().Width(60).Height(26).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerEnter {
							hoverEnters++
						}
						return false
					}),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					Child:      Column(items...),
				}).ID("r1d_p12_sv").Style(NewStyle().Width(80).Height(60).Build()),
			)).ID("r1d_p12_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerMove:
					outerMoves++
				case PointerUp:
					outerUps++
				}
				return false
			}),
			320, 100, 1, true,
		)
		defer hc.Close()

		body := roLookupNode(t, hc, "r1d_p12_body")
		link := roLookupNode(t, hc, "r1d_p12_link")
		hoverBox := roLookupNode(t, hc, "r1d_p12_hover")
		sv := roLookupNode(t, hc, "r1d_p12_sv")
		ptBody := Point{X: body.bounds.X + 10, Y: body.bounds.Y + 10}
		ptHover := Point{X: hoverBox.bounds.X + 20, Y: hoverBox.bounds.Y + 10}
		ptTrack := Point{X: sv.bounds.X + sv.bounds.Width - 4, Y: sv.bounds.Y + 20}

		// A1: Primary down starts RO capture; chorded Secondary down absorbed via suppressCanceledGesture.
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptBody,
		})
		sess := roFindMouseSession(hc)
		if sess == nil || !sess.secondary.suppressedMoveButtons.Has(PointerButtonSecondary) {
			t.Fatalf("expected Secondary move-suppressed after captured-down absorption, sess=%+v", sess)
		}
		outerMoves, hoverEnters, outerUps = 0, 0, 0
		// Release Primary first (exiting RO capture) over hoverBox / scrollbar track while Secondary stays down.
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptHover,
		})
		if hoverEnters != 0 {
			t.Fatalf("afterNonTouchUp synced hover while Secondary remained move-suppressed: hoverEnters=%d", hoverEnters)
		}
		// Explicitly call reevaluateScrollbarHoverAfterSuppressionExit while Secondary stays move-suppressed.
		sess.lastPos = ptTrack
		hc.win.input.reevaluateScrollbarHoverAfterSuppressionExit(MousePointerID, PointerMouse)
		if hc.win.scroll.hover.target.nodeID.Valid() {
			t.Fatalf("reevaluateScrollbarHoverAfterSuppressionExit activated scrollbar hover while Secondary was move-suppressed")
		}
		// Subsequent Move while Secondary is held must be completely swallowed.
		roSendMouseMove(hc, ptHover, PointerButtonsSecondary)
		roSendMouseMove(hc, ptTrack, PointerButtonsSecondary)
		// Release Secondary -> no Up leak, both suppression masks cleared.
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptTrack,
		})
		if outerMoves != 0 || hoverEnters != 0 || outerUps != 0 {
			t.Fatalf("chorded RO capture leaked moves=%d hovers=%d ups=%d, want 0/0/0", outerMoves, hoverEnters, outerUps)
		}
		if sess.secondary.suppressedUpButtons != 0 || sess.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("masks not cleared after Secondary up: up=%v move=%v",
				sess.secondary.suppressedUpButtons, sess.secondary.suppressedMoveButtons)
		}

		// Case B1: Link promotion (hit.found) with chorded Secondary down -> Primary released first ->
		// Secondary moves swallowed with zero leak until Secondary up.
		ptLink := Point{X: link.bounds.X + 8, Y: link.bounds.Y + 10}
		roSendMouseDown(hc, ptLink, ModifierNone, 1)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptLink,
		})
		roSendMouseMove(hc, Point{X: ptLink.X + 35, Y: ptLink.Y}, PointerButtonsPrimary|PointerButtonsSecondary)
		if !sess.capture.isReadOnlySelection() || !sess.secondary.suppressedMoveButtons.Has(PointerButtonSecondary) {
			t.Fatalf("link promotion (hit.found) failed to capture or suppress chorded Secondary: cap=%+v suppMove=%v",
				sess.capture, sess.secondary.suppressedMoveButtons)
		}
		outerMoves, hoverEnters, outerUps = 0, 0, 0
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptHover,
		})
		roSendMouseMove(hc, ptHover, PointerButtonsSecondary)
		if outerMoves != 0 || hoverEnters != 0 || outerUps != 0 {
			t.Fatalf("link promotion (hit.found) suppressed Secondary leaked before release: moves=%d hovers=%d ups=%d", outerMoves, hoverEnters, outerUps)
		}
		// Release Secondary on ptHover -> Up suppressed (outerUps==0), masks cleared, and normal hover resumes (hoverEnters==1).
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptHover,
		})
		if outerMoves != 0 || outerUps != 0 || hoverEnters != 1 {
			t.Fatalf("link promotion (hit.found) post-Secondary-up state = moves:%d ups:%d hovers:%d, want 0/0/1", outerMoves, outerUps, hoverEnters)
		}
		if sess.secondary.suppressedUpButtons != 0 || sess.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("link promotion (hit.found) left dirty masks: up=%v move=%v",
				sess.secondary.suppressedUpButtons, sess.secondary.suppressedMoveButtons)
		}

		// Case B2: Link promotion (!hit.found) with chorded Secondary down -> both buttons suppressed cleanly.
		roSendMouseDown(hc, ptLink, ModifierNone, 1)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptLink,
		})
		link.cold.text.redacted = true
		roSendMouseMove(hc, Point{X: ptLink.X + 35, Y: ptLink.Y}, PointerButtonsPrimary|PointerButtonsSecondary)
		link.cold.text.redacted = false
		outerMoves, hoverEnters, outerUps = 0, 0, 0
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptHover,
		})
		roSendMouseMove(hc, ptHover, PointerButtonsSecondary)
		if outerMoves != 0 || hoverEnters != 0 || outerUps != 0 {
			t.Fatalf("link promotion (!hit.found) suppressed Secondary leaked before release: moves=%d hovers=%d ups=%d", outerMoves, hoverEnters, outerUps)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptHover,
		})
		if outerMoves != 0 || outerUps != 0 || hoverEnters != 1 {
			t.Fatalf("link promotion (!hit.found) post-Secondary-up state = moves:%d ups:%d hovers:%d, want 0/0/1", outerMoves, outerUps, hoverEnters)
		}
		if sess.secondary.suppressedUpButtons != 0 || sess.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("link promotion (!hit.found) left dirty masks: up=%v move=%v",
				sess.secondary.suppressedUpButtons, sess.secondary.suppressedMoveButtons)
		}
	})

	t.Run("P1_3_P2_1_RejectedSecondPenPointerExactEventsAndZeroButtons", func(t *testing.T) {
		var penEnters, penCancels, penLeaves, penUps, penMovesAfterCancel int
		var sawPenCancel bool
		penCancelButtons, touchLeaveButtons := PointerButtonsPrimary, PointerButtonsPrimary
		hc := newROSelHC(
			Column(
				SelectionScope(Column(
					Text("ActiveMouseDrag").ID("r1d_p13_a").Style(NewStyle().Width(180).Height(26).Build()),
					Div(Text("PenAndTouchTarget").ID("r1d_p13_b").Style(NewStyle().Width(180).Height(26).Build())).
						ID("r1d_p13_box").OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.PointerID == 77 {
							switch ev.Phase {
							case PointerEnter:
								penEnters++
							case PointerCancel:
								penCancels++
								sawPenCancel = true
								penCancelButtons = ev.Buttons
							case PointerLeave:
								penLeaves++
							case PointerUp:
								penUps++
							case PointerMove:
								if sawPenCancel {
									penMovesAfterCancel++
								}
							}
						}
						if ev.PointerID == 88 && ev.Phase == PointerLeave {
							touchLeaveButtons = ev.Buttons
						}
						return false
					}),
				).ID("r1d_p13_scope")),
				Div(Text("Outside")).ID("r1d_p13_out").Style(NewStyle().Width(180).Height(26).Build()),
			),
			240, 120, 1, true,
		)
		defer hc.Close()

		a := roLookupNode(t, hc, "r1d_p13_a")
		b := roLookupNode(t, hc, "r1d_p13_b")
		out := roLookupNode(t, hc, "r1d_p13_out")

		// Mouse holds live RO drag.
		roSendMouseDown(hc, Point{X: a.bounds.X + 4, Y: a.bounds.Y + 10}, ModifierNone, 1)
		roSendMouseMove(hc, Point{X: a.bounds.X + 60, Y: a.bounds.Y + 10}, PointerButtonsPrimary)

		// Second primary Pen presses on b -> exact 1 Enter, 1 Cancel (Buttons==None), 0 premature Leave.
		ptB := Point{X: b.bounds.X + 12, Y: b.bounds.Y + 10}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: 77, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptB,
		})
		if penEnters != 1 || penCancels != 1 || penLeaves != 0 {
			t.Fatalf("rejected Pen down events: enters=%d cancels=%d leaves=%d, want 1/1/0", penEnters, penCancels, penLeaves)
		}
		if penCancelButtons != PointerButtonsNone {
			t.Fatalf("P2-1: rejected Pen PointerCancel Buttons = %v, want PointerButtonsNone", penCancelButtons)
		}
		// Pen Move while suppressed -> swallowed; Pen Up -> suppressed; Pen moves outside -> exact 1 Leave (no double Leave).
		roSendPointer(hc, PointerEvent{
			Phase: PointerMove, Type: PointerPen, PointerID: 77, Primary: true,
			Buttons: PointerButtonsPrimary, Position: Point{X: ptB.X + 20, Y: ptB.Y},
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: 77, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: Point{X: ptB.X + 20, Y: ptB.Y},
		})
		if penLeaves != 0 || penUps != 0 || penMovesAfterCancel != 0 {
			t.Fatalf("rejected Pen up/move leaked: leaves=%d ups=%d moves=%d, want 0/0/0", penLeaves, penUps, penMovesAfterCancel)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerMove, Type: PointerPen, PointerID: 77, Primary: true,
			Buttons: PointerButtonsNone, Position: Point{X: out.bounds.X + 10, Y: out.bounds.Y + 10},
		})
		if penEnters != 1 || penCancels != 1 || penLeaves != 1 {
			t.Fatalf("rejected Pen final events after exit: enters=%d cancels=%d leaves=%d, want 1/1/1", penEnters, penCancels, penLeaves)
		}

		// Touch rejected second pointer emits PointerLeave with ev.Buttons == PointerButtonsNone.
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerTouch, PointerID: 88, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptB,
		})
		if touchLeaveButtons != PointerButtonsNone {
			t.Fatalf("P1-3: rejected Touch PointerLeave Buttons = %v, want PointerButtonsNone", touchLeaveButtons)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerTouch, PointerID: 88, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptB,
		})
		roSendMouseUp(hc, Point{X: a.bounds.X + 60, Y: a.bounds.Y + 10})
	})

	t.Run("P1_4_RejectedSecondPointerPreservesActiveScopeFocus", func(t *testing.T) {
		editState := NewTextFieldState("Editable")
		hc := newROSelHC(
			Column(
				SelectionScope(Div(Text("ScopeA").ID("r1d_p14_a").Style(NewStyle().Width(160).Height(24).Build())).ID("r1d_p14_scope_a")),
				SelectionScope(Div(Text("ScopeB").ID("r1d_p14_b").Style(NewStyle().Width(160).Height(24).Build())).ID("r1d_p14_scope_b").Focusable(true)),
				SelectionScope(Div(Text("ScopeC").ID("r1d_p14_c").Style(NewStyle().Width(160).Height(24).Build())).ID("r1d_p14_scope_c").ExcludeFocus(true)),
				EditableText(EditableTextSpec{State: editState}).ID("r1d_p14_edit").Style(NewStyle().Width(160).Height(28).Build()),
			),
			220, 140, 1, true,
		)
		defer hc.Close()

		scopeA := roLookupNode(t, hc, "r1d_p14_scope_a")
		a := roLookupNode(t, hc, "r1d_p14_a")
		b := roLookupNode(t, hc, "r1d_p14_b")
		c := roLookupNode(t, hc, "r1d_p14_c")
		ed := roLookupNode(t, hc, "r1d_p14_edit")

		// Mouse starts RO drag on Scope A -> Scope A is focused.
		roSendMouseDown(hc, Point{X: a.bounds.X + 4, Y: a.bounds.Y + 10}, ModifierNone, 1)
		roSendMouseMove(hc, Point{X: a.bounds.X + 50, Y: a.bounds.Y + 10}, PointerButtonsPrimary)
		hc.Settle()
		if hc.FocusedNode() != uint64(scopeA.id) {
			t.Fatalf("precondition failed: focused=%d, want scopeA (%d)", hc.FocusedNode(), scopeA.id)
		}

		// Touch presses on focusable Scope B -> rejected without stealing focus from Scope A.
		ptB := Point{X: b.bounds.X + 10, Y: b.bounds.Y + 10}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerTouch, PointerID: 91, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptB,
		})
		hc.Settle()
		if hc.FocusedNode() != uint64(scopeA.id) {
			t.Fatalf("rejected Touch on Scope B stole focus: got=%d want scopeA (%d)", hc.FocusedNode(), scopeA.id)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerTouch, PointerID: 91, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptB,
		})

		// Pen presses on FocusExcluded Scope C -> rejected without blurring Scope A.
		ptC := Point{X: c.bounds.X + 10, Y: c.bounds.Y + 10}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: 92, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptC,
		})
		hc.Settle()
		if hc.FocusedNode() != uint64(scopeA.id) {
			t.Fatalf("rejected Pen on FocusExcluded Scope C blurred Scope A: got=%d want scopeA (%d)", hc.FocusedNode(), scopeA.id)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: 92, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptC,
		})

		// Control: pressing EditableText while RO drag is active is NOT rejected (editTarget != nil) and focuses editor.
		ptEd := Point{X: ed.bounds.X + 10, Y: ed.bounds.Y + 12}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerTouch, PointerID: 93, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptEd,
		})
		hc.Settle()
		if hc.FocusedNode() != uint64(ed.id) {
			t.Fatalf("EditableText press failed to receive focus: got=%d want ed (%d)", hc.FocusedNode(), ed.id)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerTouch, PointerID: 93, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptEd,
		})
		roSendMouseUp(hc, Point{X: a.bounds.X + 50, Y: a.bounds.Y + 10})
	})

	t.Run("P1_5_PendingLinkClearedAcrossDragThresholdReuseAndConsumeOutside", func(t *testing.T) {
		// Case A: While Mouse holds live RO drag, Touch presses TextLink and crosses drag threshold ->
		// handleMoveBody invokes promotePendingReadOnlyLink which immediately clears pendingReadOnlyLink
		// so releasing Mouse drag cannot revive a stale link drag later.
		showOv := NewState(false)
		hc := newROSelHC(Func(func(cx *Cx) Element {
			return Column(
				SelectionScope(Column(
					Text("ActiveBody").ID("r1d_p15_body").Style(NewStyle().Width(180).Height(26).Build()),
					Rich(Span("PendingLink").Link(func(*Cx) {})).ID("r1d_p15_link").Style(NewStyle().Width(180).Height(26).Build()),
				).ID("r1d_p15_scope")),
				When(showOv.Get(cx), Overlay(OverlaySpec{
					Position:              &Point{X: 160, Y: 70},
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   true,
					OnDismiss:             func(*Cx) { showOv.Set(false) },
					Content: func(*Cx) Element {
						return Div(Text("Pop")).Style(NewStyle().Width(60).Height(30).Build())
					},
				})),
			)
		}), 240, 120, 1, true)
		defer hc.Close()

		body := roLookupNode(t, hc, "r1d_p15_body")
		link := roLookupNode(t, hc, "r1d_p15_link")
		ptBody := Point{X: body.bounds.X + 6, Y: body.bounds.Y + 10}
		ptLink := Point{X: link.bounds.X + 8, Y: link.bounds.Y + 10}

		// Mouse starts active RO drag; Touch presses link -> pendingReadOnlyLink armed; Touch crosses threshold.
		roSendMouseDown(hc, ptBody, ModifierNone, 1)
		roSendMouseMove(hc, Point{X: ptBody.X + 40, Y: ptBody.Y}, PointerButtonsPrimary)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerTouch, PointerID: 101, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptLink,
		})
		tIdx := hc.win.input.findSessionIdx(101, PointerTouch)
		if tIdx < 0 || !hc.win.input.pointers[tIdx].pendingReadOnlyLink.active {
			t.Fatal("precondition failed: expected pendingReadOnlyLink armed on Touch")
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerMove, Type: PointerTouch, PointerID: 101, Primary: true,
			Buttons: PointerButtonsPrimary, Position: Point{X: ptLink.X + 30, Y: ptLink.Y},
		})
		if tIdx = hc.win.input.findSessionIdx(101, PointerTouch); tIdx >= 0 && hc.win.input.pointers[tIdx].pendingReadOnlyLink.active {
			t.Fatal("P1-5: crossing threshold during active RO drag failed to clear pendingReadOnlyLink immediately")
		}
		// Release Mouse drag -> subsequent Touch Move must NOT revive a read-only selection drag.
		roSendMouseUp(hc, Point{X: ptBody.X + 40, Y: ptBody.Y})
		roSendPointer(hc, PointerEvent{
			Phase: PointerMove, Type: PointerTouch, PointerID: 101, Primary: true,
			Buttons: PointerButtonsPrimary, Position: Point{X: ptLink.X + 55, Y: ptLink.Y},
		})
		if hc.win.textSel.drag.active {
			t.Fatal("P1-5: stale pendingReadOnlyLink revived RO selection drag after prior drag ended")
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerTouch, PointerID: 101, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: Point{X: ptLink.X + 55, Y: ptLink.Y},
		})

		// Case B: ConsumeOutsideClick clears pendingReadOnlyLink on the reused button via recordConsumedOutsideDown.
		roSendMouseDown(hc, ptLink, ModifierNone, 1)
		sess := roFindMouseSession(hc)
		if sess == nil || !sess.pendingReadOnlyLink.active {
			t.Fatal("precondition failed: expected Mouse pendingReadOnlyLink armed before ConsumeOutsideClick")
		}
		showOv.Set(true)
		hc.Settle()
		roSendMouseDown(hc, Point{X: 10, Y: 90}, ModifierNone, 1)
		if sess.pendingReadOnlyLink.active {
			t.Fatal("P1-5: recordConsumedOutsideDown failed to clear pendingReadOnlyLink for reused button")
		}
		roSendMouseUp(hc, Point{X: 10, Y: 90})

		// Case C: Uncaptured handleDown on the reused button clears stale pendingReadOnlyLink.
		roSendMouseDown(hc, ptLink, ModifierNone, 1)
		if !sess.pendingReadOnlyLink.active {
			t.Fatal("precondition failed: expected Mouse pendingReadOnlyLink armed before button reuse")
		}
		roSendMouseDown(hc, Point{X: 10, Y: 90}, ModifierNone, 1)
		if sess.pendingReadOnlyLink.active {
			t.Fatal("P1-5: uncaptured handleDown failed to clear stale pendingReadOnlyLink for reused button")
		}
		roSendMouseUp(hc, Point{X: 10, Y: 90})
	})

	t.Run("P1_6_DirectHitTopPaddingRoundedDoesNotDropVisibleFirstLine", func(t *testing.T) {
		// Two-line text inside a Radius(64) OverflowHidden container with PaddingTop(12):
		// line 0's top edge (visTop=12) has xArc(12) ≈ 26.8px > lineW("A") ≈ 18px, while line 0's
		// midline (yMid ≈ 28) has xArc(28) ≈ 11px < 18px (so line 0 IS visible at yMid!).
		// Clicking inside the top padding band (contentPt.Y = 6 < visTop) with directHit=true must
		// keep sampleY = yMid (NOT clamp to visTop=12) and resolve line 0 instead of dropping it to line 1.
		hc := newROSelHC(
			SelectionScope(
				Column(
					Text("A\nBBBBBB").ID("r1d_p16_txt").Style(NewStyle().Width(100).Height(76).FontSize(24).PaddingTop(12).Build()),
					Text("").ID("r1d_p16_empty").Style(NewStyle().Width(20).Height(60).Build()),
				).ID("r1d_p16_round").Style(NewStyle().Width(140).Height(140).Radius(64).OverflowHidden().Build()),
			),
			180, 180, 1, true,
		)
		defer hc.Close()

		txt := roLookupNode(t, hc, "r1d_p16_txt")
		emptyTxt := roLookupNode(t, hc, "r1d_p16_empty")
		hc.win.pipeline.ensureTextParagraphForBounds(txt, 1)
		if txt.cold.text.para == nil || len(txt.cold.text.para.Lines) < 2 {
			t.Fatalf("expected 2 lines for r1d_p16_txt, got %v", txt.cold.text.para)
		}
		var chainBuf [nodeChainStackCap]*RenderNode
		chain, has25D := appendSameLayerChain(chainBuf[:0], txt)
		visBox, clipBox, okVis := textParticipantVisibleContentBox(hc.win.pipeline.tree, chain, has25D, 1)
		if !okVis {
			t.Fatal("precondition failed: visible box empty for r1d_p16_txt")
		}
		// Precondition: sampling at visTop (y=12) clips out line 0 ("A"), while yMid keeps line 0 visible.
		line0 := &txt.cold.text.para.Lines[0]
		cx, cy, aw := textContentBox(txt)
		ox, l0Top, l0H, _ := richLineMetrics(txt.cold.text, line0, cx, cy, aw, 1)
		if _, _, _, _, _, _, okAtTop := clipLineBoxToVisible(hc.win.pipeline.tree, ox, l0Top, line0.Width, l0H, clipBox, chain, true, true, l0Top, 1); okAtTop {
			t.Fatalf("precondition failed: line 0 at visTop=%v should be clipped out by Radius(64) (w=%v)", l0Top, line0.Width)
		}
		// Probe in top padding (Y = l0Top - 4 < visTop) with directHit=true -> must resolve line 0 (offset <= len("A")), NOT line 1!
		off, _, _, _, _, _, ok := hitTestTextNodeLines(hc.win.pipeline, txt, chain, true, true, Point{X: 16, Y: l0Top - 4}, visBox, clipBox, 1)
		if !ok || off > 1 {
			t.Fatalf("P1-6: directHit in top padding dropped visible line 0: ok=%v off=%d (want <=1)", ok, off)
		}

		// Empty paragraph (0 shaped lines) with directHit=true: sampling at visBottom (Y=136) is clipped out
		// by the bottom Radius(64) arc (xArc≈41.7 > Width=20 => okAtBottom == false), while probing strictly
		// below visBottom keeps sampleY = yMid (Y=106, xArc≈7.4 < 20 => okBelow == true).
		emptyTxt.cold.text.para = &text.Paragraph{}
		eChain, eHas25D := appendSameLayerChain(chainBuf[:0], emptyTxt)
		eVis, eClip, okEV := textParticipantVisibleContentBox(hc.win.pipeline.tree, eChain, eHas25D, 1)
		if !okEV {
			t.Fatal("precondition failed: visible box empty for r1d_p16_empty")
		}
		eBottomY := eVis.Y + eVis.Height
		if _, _, _, _, _, _, okAtBottom := hitTestTextNodeLines(hc.win.pipeline, emptyTxt, eChain, true, true, Point{X: eVis.X + 10, Y: eBottomY}, eVis, eClip, 1); okAtBottom {
			t.Fatalf("precondition failed: empty paragraph at visBottom=%v should be clipped out by Radius(64)", eBottomY)
		}
		if _, _, _, _, _, _, okBelow := hitTestTextNodeLines(hc.win.pipeline, emptyTxt, eChain, true, true, Point{X: eVis.X + 10, Y: eBottomY + 4}, eVis, eClip, 1); !okBelow {
			t.Fatalf("P1-6: empty paragraph directHit below visBottom must retain yMid instead of clamping to visBottom (eVis=%+v)", eVis)
		}
	})

	t.Run("P1_7_HalfOpenBoundsViewportAndPinnedRowCenterClipRightBoundary", func(t *testing.T) {
		pinRef := NewRef()
		pinCtrl := NewScrollController()
		hc := newROSelHC(
			SelectionScope(Column(
				Div(
					Text("ClippedRight").ID("r1d_p17_clip_txt").Style(NewStyle().Width(140).Height(24).Build()),
				).ID("r1d_p17_clip_box").Style(NewStyle().Width(80).Height(24).OverflowHidden().Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: pinCtrl,
					Child: PinnedRow(
						PinnedRowSpec{
							ScrollSource: pinRef,
							StartCount:   1,
							EndCount:     1,
							PinSurface:   ColorSurface,
						},
						Div(Text("LEFT").Style(NewStyle().Width(60).Height(24).Build())).Style(NewStyle().Width(60).Height(28).Build()),
						Div(Text("CENTER0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ").ID("r1d_p17_center").Style(NewStyle().Width(360).Height(24).Build())).Style(NewStyle().Width(360).Height(28).Build()),
						Div(Text("RGHT").Style(NewStyle().Width(60).Height(24).Build())).Style(NewStyle().Width(60).Height(28).Build()),
					).ID("r1d_p17_row").Style(NewStyle().Width(480).Height(28).Build()),
				}).Ref(pinRef).Style(NewStyle().Width(240).Height(34).Build()),
			).ID("r1d_p17_scope")),
			240, 80, 1, true,
		)
		defer hc.Close()
		pinCtrl.ScrollTo(&Cx{app: hc.win.app, win: hc.win}, Point{X: 80}, ScrollOptions{})
		hc.Settle()

		clipBox := roLookupNode(t, hc, "r1d_p17_clip_box")
		clipTxt := roLookupNode(t, hc, "r1d_p17_clip_txt")
		centerTxt := roLookupNode(t, hc, "r1d_p17_center")
		rowNode := roLookupNode(t, hc, "r1d_p17_row")

		var chainBuf [nodeChainStackCap]*RenderNode
		cChain, cHas25D := appendSameLayerChain(chainBuf[:0], clipTxt)
		// Half-open ancestor clip right/bottom boundaries must reject direct hit.
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, clipTxt, cChain, cHas25D, cHas25D, Point{X: clipBox.bounds.X + clipBox.bounds.Width, Y: clipBox.bounds.Y + 10}, 1, true, false); ok {
			t.Fatal("P1-7: half-open ancestor clip right boundary must fail tryDirectHitTextParticipant")
		}
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, clipTxt, cChain, cHas25D, cHas25D, Point{X: clipBox.bounds.X + 10, Y: clipBox.bounds.Y + clipBox.bounds.Height}, 1, true, false); ok {
			t.Fatal("P1-7: half-open ancestor clip bottom boundary must fail tryDirectHitTextParticipant")
		}
		// Layer root viewport half-open right/bottom boundaries must reject direct hit.
		vp := layerRootViewport(cChain[len(cChain)-1])
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, clipTxt, cChain, cHas25D, cHas25D, Point{X: vp.X + vp.Width, Y: clipBox.bounds.Y + 10}, 1, true, false); ok {
			t.Fatal("P1-7: half-open viewport right boundary must fail tryDirectHitTextParticipant")
		}

		// PinnedRow End column left edge X == m.centerClipRight must reject Center in tryDirectHitTextParticipant.
		m := computePinnedRowMetrics(hc.win.pipeline.tree, rowNode, 1)
		if !m.active {
			t.Fatal("precondition failed: PinnedRow not active")
		}
		pChain, pHas25D := appendSameLayerChain(chainBuf[:0], centerTxt)
		if _, ok := tryDirectHitTextParticipant(hc.win.pipeline, centerTxt, pChain, pHas25D, true, Point{X: m.centerClipRight, Y: centerTxt.bounds.Y + 10}, 1, true, false); ok {
			t.Fatalf("P1-7: PinnedRow X==centerClipRight (%v) must fail half-open tryDirectHitTextParticipant on Center", m.centerClipRight)
		}
	})

	t.Run("P1_8_OpaqueTopSelfClipBorderBandNoBleedAndOverflowingTextLink", func(t *testing.T) {
		// Case A: Same-layer topmost self-clipping T2 covers T1; clicking T2's border band must project
		// onto T2 itself and NEVER bleed through Pass 1B onto covered T1.
		hcA := newROSelHC(
			SelectionScope(Div(
				Text("UnderneathT1Text").ID("r1d_p18_t1").Style(NewStyle().Width(200).Height(44).Build()),
				Text("TopSelfClipT2").ID("r1d_p18_t2").
					Style(NewStyle().Absolute().Top(0).Left(0).Width(180).Height(44).BorderWidth(10).OverflowHidden().Background(RGB(0xffffff)).Build()),
			).ID("r1d_p18_scope_a").Style(NewStyle().Width(200).Height(50).Build())),
			240, 80, 1, true,
		)
		defer hcA.Close()

		scopeA := roLookupNode(t, hcA, "r1d_p18_scope_a")
		t2 := roLookupNode(t, hcA, "r1d_p18_t2")
		borderPt := Point{X: t2.bounds.X + 4, Y: t2.bounds.Y + 12}
		if raw := hitTestTree(hcA.win.pipeline.tree, borderPt); raw != t2 {
			t.Fatalf("precondition failed: hitTestTree at T2 border band = %v, want t2 (%v)", raw, t2)
		}
		if hit := hcA.win.pipeline.hitTestScopeParticipants(scopeA, borderPt); !hit.found || hit.node != t2 {
			t.Fatalf("P1-8: T2 border band bled through to %+v, want t2 (%d)", hit, t2.id)
		}

		// Case B: Non-clipping narrow Text with horizontally overflowing kindTextLink:
		// clicking the overflowing link region hits parent Text via fromLink=true, and dragging past
		// threshold promotes pendingReadOnlyLink cleanly without failing !hit.found.
		hcB := newROSelHC(
			SelectionScope(Div(
				Rich(Span("LongOverflowingClickableLinkText").Link(func(*Cx) {})).ID("r1d_p18_ovlink").
					Style(NewStyle().Width(40).Height(26).MaxLines(1).Build()),
			).ID("r1d_p18_scope_b").Style(NewStyle().Width(260).Height(40).Build())),
			280, 80, 1, true,
		)
		defer hcB.Close()

		scopeB := roLookupNode(t, hcB, "r1d_p18_scope_b")
		ovLinkTxt := roLookupNode(t, hcB, "r1d_p18_ovlink")
		// Probe past ovLinkTxt.bounds.Width (40) into overflowing link hit box (e.g. X = 80).
		overflowPt := Point{X: ovLinkTxt.bounds.X + 80, Y: ovLinkTxt.bounds.Y + 10}
		rawOv := hitTestTree(hcB.win.pipeline.tree, overflowPt)
		if rawOv == nil || rawOv.kind != kindTextLink || rawOv.parentPtr != ovLinkTxt {
			t.Fatalf("precondition failed: expected kindTextLink hit past narrow bounds, got %+v", rawOv)
		}
		if hit := hcB.win.pipeline.hitTestScopeParticipants(scopeB, overflowPt); !hit.found || hit.node != ovLinkTxt || hit.offset <= 0 {
			t.Fatalf("P1-8: overflowing kindTextLink hit = %+v, want ovLinkTxt offset > 0", hit)
		}
		// End-to-end promotePendingReadOnlyLink from overflowing link region -> establishes live RO drag & selection.
		roSendMouseDown(hcB, overflowPt, ModifierNone, 1)
		roSendMouseMove(hcB, Point{X: overflowPt.X + 35, Y: overflowPt.Y}, PointerButtonsPrimary)
		roSendMouseUp(hcB, Point{X: overflowPt.X + 35, Y: overflowPt.Y})
		hcB.Settle()
		if snap, ok := roSemTree(hcB).TextSelection(); !ok || snap.PlainText == "" {
			t.Fatalf("P1-8: promotePendingReadOnlyLink on overflowing link failed: snap=%+v ok=%v", snap, ok)
		}
		assertNoVerifyErr(t, hcB)
	})

	t.Run("R3_P1_1_VisibleButtonsUnifiedSuppressionCounterexamplesAAndB", func(t *testing.T) {
		// Counterexample A: Under RO capture, chord Secondary (move+up suppressed), release Primary,
		// then while holding Secondary down click a button, an EditableText, a scrollbar, and selectable
		// text. Each fresh Primary press must see prevVisibleButtons==0, hide the suppressed Secondary bit,
		// work normally (click/focus/scroll/select), and releasing Secondary leaves zero ghost masks.
		var btnClicks int
		var btnSawButtons PointerButtons
		editState := NewTextFieldState("EditMe")
		svCtrl := NewScrollController()
		var svRows []Element
		for i := range 16 {
			svRows = append(svRows, Text(fmt.Sprintf("Row %02d", i)).Style(NewStyle().Width(90).Height(20).Build()))
		}
		hcA := newROSelHC(
			Column(
				SelectionScope(Column(
					Text("PrimaryScopeText").ID("r3_ca_txt").Style(NewStyle().Width(180).Height(24).Build()),
				).ID("r3_ca_scope")),
				Row(
					Div(Text("ActBtn")).ID("r3_ca_btn").Focusable(true).Style(NewStyle().Width(70).Height(24).Build()).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerDown {
								btnSawButtons = ev.Buttons
							}
							return false
						}).
						OnClick(func(*Cx) { btnClicks++ }),
					EditableText(EditableTextSpec{State: editState}).ID("r3_ca_edit").Style(NewStyle().Width(90).Height(24).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: svCtrl,
						Child:      Column(svRows...),
					}).ID("r3_ca_sv").Style(NewStyle().Width(80).Height(50).Build()),
				),
			),
			280, 120, 1, true,
		)
		defer hcA.Close()

		txtA := roLookupNode(t, hcA, "r3_ca_txt")
		btnA := roLookupNode(t, hcA, "r3_ca_btn")
		edA := roLookupNode(t, hcA, "r3_ca_edit")
		svA := roLookupNode(t, hcA, "r3_ca_sv")
		ptTxt := Point{X: txtA.bounds.X + 8, Y: txtA.bounds.Y + 10}
		ptBtn := Point{X: btnA.bounds.X + 12, Y: btnA.bounds.Y + 10}
		ptEd := Point{X: edA.bounds.X + 12, Y: edA.bounds.Y + 10}
		ptTrack := Point{X: svA.bounds.X + svA.bounds.Width - 4, Y: svA.bounds.Y + svA.bounds.Height - 6}

		// Arm RO capture -> chord Secondary -> release Primary (Secondary stays held & suppressed).
		roSendMouseDown(hcA, ptTxt, ModifierNone, 1)
		roSendPointer(hcA, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptTxt,
		})
		roSendPointer(hcA, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptTxt,
		})
		sessA := roFindMouseSession(hcA)
		if sessA == nil || !sessA.secondary.suppressedMoveButtons.Has(PointerButtonSecondary) || visibleButtons(sessA) != PointerButtonsNone {
			t.Fatalf("Counterexample A precondition failed: sess=%+v vis=%v", sessA, visibleButtons(sessA))
		}

		// A1: Click button with fresh Primary while Secondary remains held & suppressed.
		roSendPointer(hcA, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptBtn,
		})
		roSendPointer(hcA, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptBtn,
		})
		hcA.Settle()
		if btnClicks != 1 || btnSawButtons != PointerButtonsPrimary || hcA.FocusedNode() != uint64(btnA.id) {
			t.Fatalf("Counterexample A1 button click failed: clicks=%d sawButtons=%v focused=%d (want 1/Primary/%d)",
				btnClicks, btnSawButtons, hcA.FocusedNode(), btnA.id)
		}

		// A2: Click EditableText with fresh Primary while Secondary stays suppressed -> focuses editor cleanly.
		roSendPointer(hcA, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptEd,
		})
		roSendPointer(hcA, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptEd,
		})
		hcA.Settle()
		if hcA.FocusedNode() != uint64(edA.id) {
			t.Fatalf("Counterexample A2 EditableText focus failed: got=%d want=%d", hcA.FocusedNode(), edA.id)
		}

		// A3: Queue programmatic ScrollTo then click presented scrollbar thumb with fresh Primary
		// while Secondary stays suppressed -> preInterruptPresentedScrollbarScroll must interrupt the
		// queued ScrollTo BEFORE logical flush (settled=true, settledOK=false, offsetY stays 0)
		// and start dragging the thumb cleanly.
		ptThumb := Point{X: svA.bounds.X + svA.bounds.Width - 4, Y: svA.bounds.Y + 6}
		var scrollSettled, scrollSettledOK bool
		svCtrl.ScrollTo(&Cx{app: hcA.win.app, win: hcA.win}, Point{Y: 200}, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) {
				scrollSettled = true
				scrollSettledOK = ok
			},
		})
		if len(hcA.win.scroll.commands) == 0 {
			t.Fatal("Counterexample A3 precondition failed: expected queued ScrollTo command")
		}
		roSendPointer(hcA, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptThumb,
		})
		if !hcA.win.scroll.drag.active() || svA.scrollCold().offset.Y != 0 {
			t.Fatalf("Counterexample A3 thumb down after pre-interrupt failed: drag=%v offsetY=%v",
				hcA.win.scroll.drag.active(), svA.scrollCold().offset.Y)
		}
		roSendPointer(hcA, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptThumb,
		})
		hcA.Settle()
		if !scrollSettled || scrollSettledOK || svA.scrollCold().offset.Y != 0 {
			t.Fatalf("Counterexample A3 queued ScrollTo(200) was not pre-interrupted: settled=%v ok=%v offsetY=%v (want true/false/0)",
				scrollSettled, scrollSettledOK, svA.scrollCold().offset.Y)
		}
		roSendPointer(hcA, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptTrack,
		})
		roSendPointer(hcA, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptTrack,
		})
		hcA.Settle()
		if svA.scrollCold().offset.Y <= 0 {
			t.Fatalf("Counterexample A3 scrollbar track page failed: offsetY=%v", svA.scrollCold().offset.Y)
		}
		// Control: when a button is held via consumedOutsideButtons != 0, preInterruptPresentedScrollbarScroll
		// must return early without interrupting the queued ScrollTo.
		sessA.secondary.consumedOutsideButtons |= PointerButtonsSecondary
		var ctrlSettled, ctrlSettledOK bool
		svCtrl.ScrollTo(&Cx{app: hcA.win.app, win: hcA.win}, Point{Y: 0}, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) {
				ctrlSettled = true
				ctrlSettledOK = ok
			},
		})
		roSendPointer(hcA, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptThumb,
		})
		roSendPointer(hcA, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptThumb,
		})
		hcA.Settle()
		sessA.secondary.consumedOutsideButtons &^= PointerButtonsSecondary
		if !ctrlSettled || !ctrlSettledOK || svA.scrollCold().offset.Y != 0 {
			t.Fatalf("Counterexample A3 consumedOutside guard unexpectedly interrupted ScrollTo(0): settled=%v ok=%v offsetY=%v",
				ctrlSettled, ctrlSettledOK, svA.scrollCold().offset.Y)
		}

		// A4: Drag selectable text with fresh Primary while Secondary stays suppressed -> selects cleanly.
		roSendPointer(hcA, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptTxt,
		})
		roSendPointer(hcA, PointerEvent{
			Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: Point{X: ptTxt.X + 80, Y: ptTxt.Y},
		})
		roSendPointer(hcA, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: Point{X: ptTxt.X + 80, Y: ptTxt.Y},
		})
		hcA.Settle()
		if snap, ok := roSemTree(hcA).TextSelection(); !ok || snap.PlainText == "" {
			t.Fatalf("Counterexample A4 selectable text drag failed: snap=%+v ok=%v", snap, ok)
		}

		// Release suppressed Secondary -> zero ghost state.
		roSendPointer(hcA, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptTxt,
		})
		if sessA.downButtons != 0 || sessA.secondary.suppressedUpButtons != 0 || sessA.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("Counterexample A left ghost state after Secondary up: down=%v up=%v move=%v",
				sessA.downButtons, sessA.secondary.suppressedUpButtons, sessA.secondary.suppressedMoveButtons)
		}

		// Counterexample B: Primary canceled & move-suppressed via !hit.found, then chord Secondary & Auxiliary:
		// delivered PointerDown events must NEVER leak the canceled Primary bit in ev.Buttons.
		var sawSecButtons, sawAuxButtons PointerButtons
		hcB := newROSelHC(
			Div(
				SelectionScope(Div(
					Text("ZeroInner").ID("r3_cb_zero").
						Style(NewStyle().Width(24).Height(24).BorderWidth(12).OverflowHidden().Build()),
				).ID("r3_cb_scope").Style(NewStyle().Width(60).Height(40).Build())),
			).ID("r3_cb_obs").Style(NewStyle().Width(120).Height(60).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown {
					switch ev.Button {
					case PointerButtonSecondary:
						sawSecButtons = ev.Buttons
					case PointerButtonMiddle:
						sawAuxButtons = ev.Buttons
					}
				}
				return false
			}),
			160, 80, 1, true,
		)
		defer hcB.Close()

		zeroNode := roLookupNode(t, hcB, "r3_cb_zero")
		ptZero := Point{X: zeroNode.bounds.X + 12, Y: zeroNode.bounds.Y + 12}
		roSendMouseDown(hcB, ptZero, ModifierNone, 1) // !hit.found -> suppresses Primary
		roSendPointer(hcB, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptZero,
		})
		roSendPointer(hcB, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonMiddle, Buttons: PointerButtonsPrimary | PointerButtonsSecondary | PointerButtonsMiddle, Position: ptZero,
		})
		if sawSecButtons != PointerButtonsSecondary {
			t.Fatalf("Counterexample B Secondary Down leaked canceled Primary bit: got=%v want=Secondary", sawSecButtons)
		}
		if sawAuxButtons != (PointerButtonsSecondary | PointerButtonsMiddle) {
			t.Fatalf("Counterexample B Auxiliary Down leaked canceled Primary bit: got=%v want=Secondary|Auxiliary", sawAuxButtons)
		}
		roSendPointer(hcB, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonMiddle, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptZero,
		})
		roSendPointer(hcB, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary, Position: ptZero,
		})
		roSendMouseUp(hcB, ptZero)
	})

	t.Run("R3_P1_2_ChordedLinkPromotionCancelOrderNeverRevivesCanceledBits", func(t *testing.T) {
		type cancelRecord struct {
			btn      PointerButton
			buttons  PointerButtons
			pressure float32
		}
		var cancels []cancelRecord
		hc := newROSelHC(
			Div(
				SelectionScope(Div(
					Rich(Span("ChordPromoLink").Link(func(*Cx) {})).ID("r3_p12_link").
						Style(NewStyle().Width(180).Height(26).Build()),
				).ID("r3_p12_scope")),
			).ID("r3_p12_obs").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel {
					cancels = append(cancels, cancelRecord{btn: ev.Button, buttons: ev.Buttons, pressure: ev.Pressure})
				}
				return false
			}),
			240, 80, 1, true,
		)
		defer hc.Close()

		linkNode := roLookupNode(t, hc, "r3_p12_link")
		ptLink := Point{X: linkNode.bounds.X + 8, Y: linkNode.bounds.Y + 10}
		// Press Primary (arms pendingReadOnlyLink), chord Secondary & Auxiliary, then drag past 4px threshold.
		roSendMouseDown(hc, ptLink, ModifierNone, 1)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptLink,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonMiddle, Buttons: PointerButtonsPrimary | PointerButtonsSecondary | PointerButtonsMiddle, Position: ptLink,
		})
		roSendMouseMove(hc, Point{X: ptLink.X + 32, Y: ptLink.Y}, PointerButtonsPrimary|PointerButtonsSecondary|PointerButtonsMiddle)

		if len(cancels) != 3 {
			t.Fatalf("expected 3 PointerCancel events (Secondary, Middle, Primary), got %d: %+v", len(cancels), cancels)
		}
		wantOrder := []struct {
			btn     PointerButton
			buttons PointerButtons
		}{
			{PointerButtonSecondary, PointerButtonsPrimary | PointerButtonsMiddle},
			{PointerButtonMiddle, PointerButtonsPrimary},
			{PointerButtonPrimary, PointerButtonsNone},
		}
		var seenCanceled PointerButtons
		for i, rec := range cancels {
			mask, ok := rec.btn.Mask()
			if !ok {
				t.Fatalf("cancel[%d] invalid button: %+v", i, rec)
			}
			if rec.btn != wantOrder[i].btn || rec.buttons != wantOrder[i].buttons {
				t.Fatalf("cancel[%d] = (%v, buttons=%v), want (%v, buttons=%v)",
					i, rec.btn, rec.buttons, wantOrder[i].btn, wantOrder[i].buttons)
			}
			if rec.buttons&mask != 0 {
				t.Fatalf("cancel[%d] included self button bit: %+v", i, rec)
			}
			if rec.buttons&seenCanceled != 0 {
				t.Fatalf("cancel[%d] revived previously canceled button bit (seen=%v): %+v", i, seenCanceled, rec)
			}
			if rec.pressure != 0 {
				t.Fatalf("cancel[%d] pressure=%v, want 0 for synthetic PointerCancel", i, rec.pressure)
			}
			seenCanceled |= mask
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonMiddle, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: Point{X: ptLink.X + 32, Y: ptLink.Y},
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary, Position: Point{X: ptLink.X + 32, Y: ptLink.Y},
		})
		roSendMouseUp(hc, Point{X: ptLink.X + 32, Y: ptLink.Y})
	})

	t.Run("R3_P1_3_FocusedTransparentHostThemeFocusColorToggle", func(t *testing.T) {
		// VerifyIncremental=true: focused SelectionScope(Func(...)) with focusVisible=true toggles
		// Theme.Focus.A between 0 and >0; resolveHostNodeStyle marks dirtyPaint|dirtySummary so
		// inkBounds and focus ring quads strictly match Cold Oracle with zero clip/verify error.
		showFocusRing := NewState(false)
		hc := newTestCore(t, Func(func(cx *Cx) Element {
			th := *LightTheme()
			if showFocusRing.Get(cx) {
				th.Focus = RGBA(0x3366ff, 1)
			} else {
				th.Focus = RGBA(0x3366ff, 0)
			}
			return WithTheme(&th, Div(
				WithID("r3_theme_host", SelectionScope(Func(func(*Cx) Element {
					return Column(
						Text("TransparentHostThemeCheck").ID("r3_theme_body").Style(NewStyle().Width(180).Height(24).Build()),
					)
				}))),
			).Style(NewStyle().Padding(10).Build()))
		}), withSize(240, 80), withVerifyIncremental(true))
		defer hc.Close()

		host := roLookupNode(t, hc, "r3_theme_host")
		body := roLookupNode(t, hc, "r3_theme_body")
		hc.Focus(uint64(host.id))
		hc.Settle()
		assertInFrameVerifyClean(t, hc)

		hasFocusRingQuad := func() bool {
			for _, q := range hc.win.pipeline.render.presentedScene().Quads {
				if q.BorderWidth == focusRingWidth && q.Bounds.W >= body.bounds.Width {
					return true
				}
			}
			return false
		}
		if hasFocusRingQuad() {
			t.Fatal("expected no focus ring quad when Theme.Focus.A == 0")
		}
		// 0 -> >0: transparent host must repaint and expand inkBounds cleanly.
		showFocusRing.Set(true)
		hc.Settle()
		assertInFrameVerifyClean(t, hc)
		if !hasFocusRingQuad() {
			t.Fatal("expected focus ring quad after Theme.Focus.A toggled 0 -> 1")
		}
		// >0 -> 0: transparent host must shrink inkBounds and remove ring cleanly.
		showFocusRing.Set(false)
		hc.Settle()
		assertInFrameVerifyClean(t, hc)
		if hasFocusRingQuad() {
			t.Fatal("expected focus ring quad removed after Theme.Focus.A toggled 1 -> 0")
		}
	})

	t.Run("R3_P1_4_RetireSessionCaptureFallbackDirectHit", func(t *testing.T) {
		// Directly construct a desynchronized state (active captureReadOnlySelection with stale drag,
		// bypassing evolveLiveReadOnlySelectionDrag) and invoke retireOnCommit so retireSessionCapture's
		// !alive fallback path (captureClearRetireCommit) is genuinely executed and verified.
		hc := newROSelHC(
			SelectionScope(Div(
				Text("RetireFallbackBody").ID("r3_p14_ret_body").Style(NewStyle().Width(180).Height(26).Build()),
			).ID("r3_p14_ret_scope")),
			220, 80, 1, true,
		)
		defer hc.Close()

		body := roLookupNode(t, hc, "r3_p14_ret_body")
		pt := Point{X: body.bounds.X + 8, Y: body.bounds.Y + 10}
		roSendMouseDown(hc, pt, ModifierNone, 1)
		sess := roFindMouseSession(hc)
		if sess == nil || !sess.capture.isReadOnlySelection() {
			t.Fatal("precondition failed: expected active captureReadOnlySelection")
		}
		// Desynchronize drag state without clearing capture, then run retireOnCommit directly.
		hc.win.textSel.drag.stale = true
		hc.win.input.retireOnCommit(hc.win.pipeline.tree.rootNode())
		if sess.capture.isActive() {
			t.Fatal("retireSessionCapture !alive fallback failed to clear stale captureReadOnlySelection")
		}
		if !sess.secondary.suppressedUpButtons.Has(PointerButtonPrimary) || !sess.secondary.suppressedMoveButtons.Has(PointerButtonPrimary) {
			t.Fatalf("retireSessionCapture !alive fallback must suppress Primary up+move: up=%v move=%v",
				sess.secondary.suppressedUpButtons, sess.secondary.suppressedMoveButtons)
		}
		roSendMouseUp(hc, pt)
		if sess.downButtons != 0 || sess.secondary.suppressedUpButtons != 0 || sess.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("post-retire Primary up left dirty masks: down=%v up=%v move=%v",
				sess.downButtons, sess.secondary.suppressedUpButtons, sess.secondary.suppressedMoveButtons)
		}
	})

	t.Run("R3_P2_BlankSecondPointerPreservesDragAndEmptyScopeShiftClearsPrior", func(t *testing.T) {
		// P2-1: While Mouse holds live RO drag in Scope A, Touch clicking blank area in Scope A/B
		// must NOT clear Mouse's active selection or mark Mouse drag stale.
		hc := newROSelHC(
			Column(
				SelectionScope(Column(
					Text("ActiveDragKeep").ID("r3_p2_a").Style(NewStyle().Width(180).Height(24).Build()),
					Div().ID("r3_p2_blank").Style(NewStyle().Width(180).Height(24).Build()),
				).ID("r3_p2_scope_a")),
				SelectionScope(Div().ID("r3_p2_empty_scope").Style(NewStyle().Width(180).Height(20).Build())),
				SelectionScope(Div(Text("").ID("r3_p2_empty_txt")).ID("r3_p2_all_empty_scope").Style(NewStyle().Width(180).Height(20).Build())),
			),
			240, 120, 1, true,
		)
		defer hc.Close()

		txtA := roLookupNode(t, hc, "r3_p2_a")
		blankA := roLookupNode(t, hc, "r3_p2_blank")
		scopeA := roLookupNode(t, hc, "r3_p2_scope_a")
		emptyScope := roLookupNode(t, hc, "r3_p2_empty_scope")
		allEmptyScope := roLookupNode(t, hc, "r3_p2_all_empty_scope")

		ptA0 := Point{X: txtA.bounds.X + 2, Y: txtA.bounds.Y + 10}
		ptAEnd := Point{X: txtA.bounds.X + 100, Y: txtA.bounds.Y + 10}
		roSendMouseDown(hc, ptA0, ModifierNone, 1)
		roSendMouseMove(hc, ptAEnd, PointerButtonsPrimary)
		hc.Settle()
		snapBefore, ok := roSemTree(hc).TextSelection()
		if !ok || snapBefore.PlainText == "" || !hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatalf("precondition failed: active drag selection missing: snap=%+v ok=%v live=%v", snapBefore, ok, hc.win.hasLiveReadOnlySelectionDrag())
		}
		// Touch taps blank area inside Scope A -> must NOT kill Mouse drag or selection.
		ptBlank := Point{X: blankA.bounds.X + 20, Y: blankA.bounds.Y + 10}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerTouch, PointerID: 211, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptBlank,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerTouch, PointerID: 211, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptBlank,
		})
		hc.Settle()
		if !hc.win.hasLiveReadOnlySelectionDrag() {
			t.Fatal("R3 P2: Touch tap on blank area killed Mouse live RO drag")
		}
		if snapAfter, okAfter := roSemTree(hc).TextSelection(); !okAfter || snapAfter.PlainText != snapBefore.PlainText {
			t.Fatalf("R3 P2: Touch tap on blank area cleared Mouse selection: before=%q after=%q (ok=%v)", snapBefore.PlainText, snapAfter.PlainText, okAfter)
		}
		roSendMouseUp(hc, ptAEnd)
		hc.Settle()

		// Control: once Mouse drag has ended (!drag.active), clicking blank area clears selection cleanly.
		roSendMouseDown(hc, ptBlank, ModifierNone, 1)
		roSendMouseUp(hc, ptBlank)
		hc.Settle()
		if hc.win.textSel.active {
			t.Fatal("R3 P2 control: clicking blank area when no RO drag is active must clear selection")
		}

		// P2-2: Focus empty scope (0 participants) and all-empty-text scope (firstIdx < 0),
		// press Shift+Right -> both must clear prior Scope A selection.
		for _, tc := range []struct {
			name  string
			scope *RenderNode
		}{
			{"zero_participants", emptyScope},
			{"all_empty_text", allEmptyScope},
		} {
			hc.Run(func(any) {
				(&Cx{app: hc.win.app, win: hc.win}).SetReadOnlyTextSelection(scopeA.id,
					TextSelectionBoundary{NodeID: txtA.id, Offset: 0},
					TextSelectionBoundary{NodeID: txtA.id, Offset: 6},
				)
			})
			hc.Settle()
			if !hc.win.textSel.active {
				t.Fatalf("%s precondition failed: expected active selection in scopeA", tc.name)
			}
			hc.Focus(uint64(tc.scope.id))
			hc.Settle()
			roSendKey(hc, KeyRight, ModifierShift, false)
			hc.Settle()
			if hc.win.textSel.active {
				t.Fatalf("R3 P2 (%s): Shift+Right on empty scope failed to clear prior scope selection", tc.name)
			}
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("R4_PenImplicitChainAlignmentAndConsumedOutsideDuplicateDown", func(t *testing.T) {
		// Pen Counterexample A: RO capture chords Secondary -> release Primary (afterNonTouchUp clears
		// Pen implicitChain because visibleButtons==0) -> pen tip taps external Button and EditableText
		// while Secondary stays suppressed -> must hit new targets via fresh hitTestTree (not stale chain).
		var btnClicks int
		var secDownOnBtn int
		editState := NewTextFieldState("PenEdit")
		textHide := NewState("PenShrinkBody")
		hc := newROSelHC(Func(func(cx *Cx) Element {
			return Column(
				SelectionScope(Div(
					Text(textHide.Get(cx)).ID("r4_pen_txt").Style(NewStyle().Width(180).Height(24).Build()),
				).ID("r4_pen_scope")),
				SelectionScope(Div(
					Text("ZeroInner").ID("r4_pen_zero").Style(NewStyle().Width(24).Height(24).BorderWidth(12).OverflowHidden().Build()),
				).ID("r4_pen_zero_scope")),
				Row(
					Div(Text("ExtBtn")).ID("r4_pen_btn").Focusable(true).Style(NewStyle().Width(80).Height(24).Build()).
						OnClick(func(*Cx) { btnClicks++ }).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerDown && ev.Button == PointerButtonSecondary {
								secDownOnBtn++
							}
							return false
						}),
					EditableText(EditableTextSpec{State: editState}).ID("r4_pen_edit").Style(NewStyle().Width(90).Height(24).Build()),
				),
			)
		}), 240, 120, 1, true)
		defer hc.Close()

		penTxt := roLookupNode(t, hc, "r4_pen_txt")
		penZero := roLookupNode(t, hc, "r4_pen_zero")
		penBtn := roLookupNode(t, hc, "r4_pen_btn")
		penEdit := roLookupNode(t, hc, "r4_pen_edit")
		ptTxt := Point{X: penTxt.bounds.X + 8, Y: penTxt.bounds.Y + 10}
		ptZero := Point{X: penZero.bounds.X + 12, Y: penZero.bounds.Y + 12}
		ptBtn := Point{X: penBtn.bounds.X + 12, Y: penBtn.bounds.Y + 10}
		ptEdit := Point{X: penEdit.bounds.X + 12, Y: penEdit.bounds.Y + 10}

		// Pen A: RO capture -> chord Secondary -> release Primary -> tap external Button & EditableText.
		const penID = PointerID(401)
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptTxt,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Clicks: 1, Position: ptTxt,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptTxt,
		})
		if idx := hc.win.input.findSessionIdx(penID, PointerPen); idx < 0 || len(hc.win.input.pointers[idx].implicitChain) != 0 {
			t.Fatalf("Pen A: afterNonTouchUp must clear Pen implicitChain when visibleButtons==0")
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Clicks: 1, Position: ptBtn,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptBtn,
		})
		hc.Settle()
		if btnClicks != 1 || hc.FocusedNode() != uint64(penBtn.id) {
			t.Fatalf("Pen A button click failed: clicks=%d focused=%d (want 1/%d)", btnClicks, hc.FocusedNode(), penBtn.id)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Clicks: 1, Position: ptEdit,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptEdit,
		})
		hc.Settle()
		if hc.FocusedNode() != uint64(penEdit.id) {
			t.Fatalf("Pen A EditableText focus failed: got=%d want=%d", hc.FocusedNode(), penEdit.id)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptEdit,
		})

		// Pen B: Pen !hit.found rejected -> cancelRejectedReadOnlyPointerGesture clears Pen implicitChain ->
		// pressing Secondary on external Button hits Button cleanly (not stale zero-inner chain).
		secDownOnBtn = 0
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptZero,
		})
		if idx := hc.win.input.findSessionIdx(penID, PointerPen); idx < 0 || len(hc.win.input.pointers[idx].implicitChain) != 0 {
			t.Fatalf("Pen B: cancelRejectedReadOnlyPointerGesture must clear Pen implicitChain when visibleButtons==0")
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Clicks: 1, Position: ptBtn,
		})
		if secDownOnBtn != 1 {
			t.Fatalf("Pen B Secondary on external Button = %d, want 1", secDownOnBtn)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary, Position: ptBtn,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptBtn,
		})

		// Pen C: Pen RO capture cleared via destructive shrink (clearSessionCapture -> suppressCanceledGesture)
		// clears Pen implicitChain -> pressing Secondary on external Button hits Button cleanly.
		secDownOnBtn = 0
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptTxt,
		})
		textHide.Set("Hi")
		hc.Settle()
		if idx := hc.win.input.findSessionIdx(penID, PointerPen); idx < 0 || len(hc.win.input.pointers[idx].implicitChain) != 0 {
			t.Fatalf("Pen C: clearSessionCapture must clear Pen implicitChain when visibleButtons==0")
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Clicks: 1, Position: ptBtn,
		})
		if secDownOnBtn != 1 {
			t.Fatalf("Pen C Secondary on external Button = %d, want 1", secDownOnBtn)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary, Position: ptBtn,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptBtn,
		})

		// Pen chord control: with a visible button still held (prevButtons != 0), Pen chord down
		// at another coordinate reuses the active implicitChain (prepareUnCapturedDownChain true branch).
		secDownOnBtn = 0
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Clicks: 1, Position: ptBtn,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerDown, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Clicks: 1, Position: ptEdit,
		})
		if secDownOnBtn != 1 {
			t.Fatalf("Pen chord control (prevButtons!=0) did not reuse implicitChain for penBtn: secDownOnBtn=%d", secDownOnBtn)
		}
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary, Position: ptEdit,
		})
		roSendPointer(hc, PointerEvent{
			Phase: PointerUp, Type: PointerPen, PointerID: penID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsNone, Position: ptEdit,
		})

		// P2: Non-owning button previously hidden by consumedOutsideButtons receives duplicate PointerDown
		// under active RO capture -> handleCapturedDown sees prevVisibleButtons&mask == 0 and suppresses its Move/Up.
		var outerUps int
		hcDup := newROSelHC(
			Div(
				SelectionScope(Div(Text("ConsumedDupBody").ID("r4_dup_body").Style(NewStyle().Width(160).Height(24).Build())).ID("r4_dup_scope")),
			).ID("r4_dup_outer").OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerUp {
					outerUps++
				}
				return false
			}),
			200, 80, 1, true,
		)
		defer hcDup.Close()
		dupBody := roLookupNode(t, hcDup, "r4_dup_body")
		ptDup := Point{X: dupBody.bounds.X + 8, Y: dupBody.bounds.Y + 10}
		roSendMouseDown(hcDup, ptDup, ModifierNone, 1)
		sessDup := roFindMouseSession(hcDup)
		if sessDup == nil || !sessDup.capture.isReadOnlySelection() {
			t.Fatal("P2 dup precondition failed: expected active RO capture")
		}
		// Secondary is down but hidden via consumedOutsideButtons (so prevVisibleButtons does NOT contain Secondary).
		sessDup.downButtons |= PointerButtonsSecondary
		sessDup.secondary.consumedOutsideButtons |= PointerButtonsSecondary
		roSendPointer(hcDup, PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary, Position: ptDup,
		})
		if !sessDup.secondary.suppressedUpButtons.Has(PointerButtonSecondary) || !sessDup.secondary.suppressedMoveButtons.Has(PointerButtonSecondary) {
			t.Fatalf("P2 dup: consumedOutside Secondary re-pressed under RO capture must be suppressed: up=%v move=%v",
				sessDup.secondary.suppressedUpButtons, sessDup.secondary.suppressedMoveButtons)
		}
		roSendPointer(hcDup, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonPrimary, Buttons: PointerButtonsSecondary, Position: ptDup,
		})
		roSendPointer(hcDup, PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true,
			Button: PointerButtonSecondary, Buttons: PointerButtonsNone, Position: ptDup,
		})
		if outerUps != 0 || sessDup.downButtons != 0 || sessDup.secondary.suppressedUpButtons != 0 || sessDup.secondary.suppressedMoveButtons != 0 {
			t.Fatalf("P2 dup leaked up or left dirty state: outerUps=%d down=%v up=%v move=%v",
				outerUps, sessDup.downButtons, sessDup.secondary.suppressedUpButtons, sessDup.secondary.suppressedMoveButtons)
		}
		hc.Settle()
		assertNoVerifyErr(t, hc)
	})
}
