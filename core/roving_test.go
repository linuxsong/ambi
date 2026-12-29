package core

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

var _ func(RovingOptions, Element) Element = RovingGroup

func rovingBtn(ref *Ref, id string) Element {
	el := Div().Ref(ref).Focusable(true).Style(NewStyle().Width(20).Height(20).Build())
	if id != "" {
		el = el.ID(id)
	}
	return el
}

func sendKeyAndSettle(hc *headlessCore, ev KeyEvent) {
	hc.win.sendKey(ev)
	hc.Settle()
}

func sendMouseClickNode(t *testing.T, hc *headlessCore, ref *Ref) {
	t.Helper()
	n := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
	if n == nil {
		t.Fatalf("node for ref %p not found", ref)
	}
	pt := n.bounds.Center()
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
	hc.Settle()
}

func expectFocusNode(t *testing.T, hc *headlessCore, want *Ref, label string) {
	t.Helper()
	if got := hc.FocusedNode(); got != uint64(want.NodeID()) {
		t.Fatalf("%s: focused = %d, want %d", label, got, want.NodeID())
	}
}

func TestRovingWrapperContractAndEmptyShortCircuit(t *testing.T) {
	t.Parallel()

	// Option normalization.
	norm := normalizeRovingOptions(RovingOptions{
		Orientation: RovingOrientation(99),
		Boundary:    RovingBoundary(99),
		HomeEnd:     RovingHomeEnd(99),
	})
	if norm.Orientation != RovingHorizontal || norm.Boundary != RovingWrap || norm.HomeEnd != RovingHomeEndEnabled {
		t.Fatalf("normalizeRovingOptions = %+v, want zero-value defaults", norm)
	}

	// Nil receiver contract.
	var nilWrap *rovingGroupElement
	nilWrap.isElement()
	if !nilWrap.isNilElem() || nilWrap.wrappedChild() != nil {
		t.Fatal("nil *rovingGroupElement contract violated")
	}

	// Empty subtree short-circuits to emptySlotSingleton (including wrapped empty slot).
	opts := RovingOptions{Orientation: RovingHorizontal}
	if RovingGroup(opts, nil) != emptySlotSingleton ||
		RovingGroup(opts, When(false, Div())) != emptySlotSingleton ||
		RovingGroup(opts, &singleSlotGuard{child: nil}) != emptySlotSingleton ||
		OnKeyDown(func(*Cx, KeyEvent) bool { return false }, RovingGroup(opts, nil)) != emptySlotSingleton {
		t.Fatal("empty RovingGroup subtree must return emptySlotSingleton")
	}

	// Multi-element control flow rejected directly and through Keyed.
	for _, tc := range []struct {
		name string
		el   Element
	}{
		{name: "direct fragment", el: RovingGroup(opts, Fragment(Div(), Div()))},
		{name: "keyed fragment", el: Keyed("k", RovingGroup(opts, Fragment(Div(), Div())))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := NewApp()
			defer app.closeApp()
			tree := newTreeStore(app)
			defer func() {
				r := recover()
				err, ok := r.(error)
				if !ok || !errors.Is(err, errMultiElementInSingleSlot) {
					t.Fatalf("got panic %v, want %v", r, errMultiElementInSingleSlot)
				}
			}()
			tree.runRoot(Column(tc.el), true)
		})
	}

	// Cold isolation, inner-wins duplicate wrap, unwrap clearing, markNodeDead clearing, and Overlay host clearing.
	groupRef := NewRef()
	ovRef := NewRef()
	wrapped := NewState(true)
	showGroup := NewState(true)
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var g Element
			if showGroup.Get(cx) {
				target := Div().Ref(groupRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())
				if wrapped.Get(cx) {
					g = RovingGroup(
						RovingOptions{Orientation: RovingVertical},
						RovingGroup(RovingOptions{Orientation: RovingHorizontal, Boundary: RovingStop}, target),
					)
				} else {
					g = target
				}
			}
			ov := RovingGroup(opts, Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return Div().Ref(ovRef).Style(NewStyle().Width(20).Height(20).Build())
				},
			}))
			return Column(Div().Style(NewStyle().Width(10).Height(10).Build()), g, ov)
		}),
	})
	assertNoVerifyErr(t, hc)

	tree := hc.win.pipeline.tree
	if plain := tree.rootNode().children[0].children[0]; plain.cold != nil {
		t.Fatalf("plain static sibling must keep cold == nil, got %+v", plain.cold)
	}
	gn := tree.arena.resolve(groupRef.NodeID())
	if gn.cold == nil || gn.cold.roving == nil || gn.cold.roving.opts.Orientation != RovingHorizontal || gn.cold.roving.opts.Boundary != RovingStop {
		t.Fatalf("innermost duplicate RovingGroup must win, got %+v", gn.cold)
	}
	ovHost := findOverlayHost(tree.rootNode())
	if ovHost == nil || (ovHost.cold != nil && ovHost.cold.roving != nil) {
		t.Fatalf("Overlay host must drop RovingGroup metadata, got %+v", ovHost)
	}

	wrapped.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if gn = tree.arena.resolve(groupRef.NodeID()); gn.cold != nil && gn.cold.roving != nil {
		t.Fatal("unwrapping RovingGroup must clear cold.roving")
	}

	wrapped.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	gn = tree.arena.resolve(groupRef.NodeID())
	if gn.cold == nil || gn.cold.roving == nil {
		t.Fatal("re-wrapping RovingGroup must restore cold.roving")
	}
	showGroup.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if gn.cold != nil && gn.cold.roving != nil {
		t.Fatal("markNodeDead must clear cold.roving on unmount")
	}
}

func TestRovingOrientationsRTLBoundaryAndHomeEnd(t *testing.T) {
	t.Parallel()

	t.Run("horizontal_vertical_both_wrap_stop_home_end", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			opts   RovingOptions
			dir    LayoutDirection
			keys   []KeyEvent
			want   int
			bubble int
		}{
			{
				name: "horizontal wrap LTR",
				opts: RovingOptions{Orientation: RovingHorizontal, Boundary: RovingWrap},
				keys: []KeyEvent{{Key: KeyRight}, {Key: KeyRight}, {Key: KeyRight}, {Key: KeyLeft}},
				want: 2,
			},
			{
				name: "horizontal stop LTR",
				opts: RovingOptions{Orientation: RovingHorizontal, Boundary: RovingStop},
				keys: []KeyEvent{{Key: KeyLeft}, {Key: KeyRight}, {Key: KeyRight}, {Key: KeyRight}},
				want: 2,
			},
			{
				name: "horizontal RTL mirrored",
				opts: RovingOptions{Orientation: RovingHorizontal, Boundary: RovingWrap},
				dir:  LayoutDirectionRightToLeft,
				keys: []KeyEvent{{Key: KeyLeft}, {Key: KeyRight}, {Key: KeyRight}},
				want: 2,
			},
			{
				name: "vertical ignores horizontal keys",
				opts: RovingOptions{Orientation: RovingVertical, Boundary: RovingWrap},
				keys: []KeyEvent{{Key: KeyRight}, {Key: KeyDown}},
				want: 1, bubble: 1,
			},
			{
				name: "vertical stop top and bottom",
				opts: RovingOptions{Orientation: RovingVertical, Boundary: RovingStop},
				keys: []KeyEvent{{Key: KeyUp}, {Key: KeyDown}, {Key: KeyDown}, {Key: KeyDown}},
				want: 2,
			},
			{
				name: "both axes with RTL horizontal",
				opts: RovingOptions{Orientation: RovingBoth, Boundary: RovingWrap},
				dir:  LayoutDirectionRightToLeft,
				keys: []KeyEvent{{Key: KeyLeft}, {Key: KeyDown}},
				want: 2,
			},
			{
				name: "end enabled not mirrored in RTL",
				opts: RovingOptions{Orientation: RovingHorizontal, HomeEnd: RovingHomeEndEnabled},
				dir:  LayoutDirectionRightToLeft,
				keys: []KeyEvent{{Key: KeyEnd}},
				want: 2,
			},
			{
				name: "home enabled not mirrored in RTL",
				opts: RovingOptions{Orientation: RovingHorizontal, HomeEnd: RovingHomeEndEnabled},
				dir:  LayoutDirectionRightToLeft,
				keys: []KeyEvent{{Key: KeyLeft}, {Key: KeyLeft}, {Key: KeyHome}},
				want: 0,
			},
			{
				name: "home end disabled bubbles",
				opts: RovingOptions{Orientation: RovingHorizontal, HomeEnd: RovingHomeEndDisabled},
				keys: []KeyEvent{{Key: KeyEnd}, {Key: KeyHome}},
				want: 0, bubble: 2,
			},
			{
				name: "modified arrow bubbles",
				opts: RovingOptions{Orientation: RovingHorizontal},
				keys: []KeyEvent{{Key: KeyRight, Modifiers: ModifierShift}},
				want: 0, bubble: 1,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				refs := [3]*Ref{NewRef(), NewRef(), NewRef()}
				bubbled := 0
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Root: OnKeyDown(func(*Cx, KeyEvent) bool {
						bubbled++
						return true
					}, Column(RovingGroup(tc.opts, Div(
						rovingBtn(refs[0], ""),
						Div().Style(NewStyle().Hidden(true).Build()).Children(rovingBtn(NewRef(), "")),
						rovingBtn(refs[1], ""),
						Div().Disabled(true).Children(rovingBtn(NewRef(), "")),
						rovingBtn(refs[2], ""),
					).Style(NewStyle().LayoutDirection(tc.dir).Build())))),
				})
				assertNoVerifyErr(t, hc)
				hc.Focus(uint64(refs[0].NodeID()))
				hc.Settle()
				for _, ev := range tc.keys {
					sendKeyAndSettle(hc, ev)
				}
				assertNoVerifyErr(t, hc)
				expectFocusNode(t, hc, refs[tc.want], tc.name)
				if bubbled != tc.bubble {
					t.Fatalf("bubbled = %d, want %d", bubbled, tc.bubble)
				}
			})
		}
	})

	// Dynamic RTL <-> LTR on transparent Func host verifies resolveHostNodeStyle layoutDir propagation.
	t.Run("func_host_rtl_toggle", func(t *testing.T) {
		t.Parallel()
		rtl := NewState(true)
		refs := [2]*Ref{NewRef(), NewRef()}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				dir := LayoutDirectionLeftToRight
				if rtl.Get(cx) {
					dir = LayoutDirectionRightToLeft
				}
				return Div(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Func(func(*Cx) Element {
						return Row(rovingBtn(refs[0], ""), rovingBtn(refs[1], ""))
					})),
				).Style(NewStyle().LayoutDirection(dir).Build())
			}),
		})
		assertNoVerifyErr(t, hc)
		hc.Focus(uint64(refs[0].NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyLeft})
		expectFocusNode(t, hc, refs[1], "RTL KeyLeft moves forward")

		rtl.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		sendKeyAndSettle(hc, KeyEvent{Key: KeyLeft})
		expectFocusNode(t, hc, refs[0], "LTR KeyLeft moves backward")
	})
}

func TestRovingTabCollapseMemoryAndActiveRef(t *testing.T) {
	t.Parallel()

	// Basic Tab collapse, memory across Tab away and back, and mouse click memory.
	t.Run("tab_collapse_and_memory", func(t *testing.T) {
		t.Parallel()
		before, b0, b1, b2, after := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				rovingBtn(before, "before"),
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(
					rovingBtn(b0, "b0"),
					rovingBtn(b1, "b1"),
					rovingBtn(b2, "b2"),
				)),
				rovingBtn(after, "after"),
			),
		})
		assertNoVerifyErr(t, hc)
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, before, "first Tab")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, b0, "enter group at first item")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		expectFocusNode(t, hc, b1, "roved to b1")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, after, "Tab leaves entire group")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		expectFocusNode(t, hc, b1, "Shift+Tab re-enters remembered b1")

		// Mouse click updates memory as well.
		sendMouseClickNode(t, hc, b2)
		expectFocusNode(t, hc, b2, "mouse click b2")
		if hc.FocusVisible() {
			t.Fatal("mouse click should keep focusVisible=false")
		}
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, after, "Tab leaves after mouse click")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		expectFocusNode(t, hc, b2, "Shift+Tab re-enters mouse-remembered b2")
		assertNoVerifyErr(t, hc)
	})

	// ActiveRef priority, Tab escape from non-ActiveRef focus, and fallback when ActiveRef is invalid/hidden/outside/overlay.
	t.Run("active_ref_priority_tab_escape_and_fallback", func(t *testing.T) {
		t.Parallel()
		before, b0, b1, outside, after := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		ovItem := NewRef()
		hideB1 := NewState(false)
		useOutside := NewState(false)
		useOverlayRef := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				active := b1
				if useOutside.Get(cx) {
					active = outside
				} else if useOverlayRef.Get(cx) {
					active = ovItem
				}
				var b1El Element
				if hideB1.Get(cx) {
					b1El = Div().Ref(b1).Focusable(true).Style(NewStyle().Hidden(true).Build())
				} else {
					b1El = rovingBtn(b1, "b1")
				}
				return Column(
					rovingBtn(before, "before"),
					rovingBtn(outside, "outside"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: active}, Row(
						rovingBtn(b0, "b0"),
						b1El,
					)),
					rovingBtn(after, "after"),
					Overlay(OverlaySpec{
						Position: &Point{X: 200, Y: 10},
						Content: func(*Cx) Element {
							return rovingBtn(ovItem, "ovItem")
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		hc.Focus(uint64(outside.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, b1, "ActiveRef overrides first item")

		// Focus non-ActiveRef b0 via mouse; Tab leaves group to after, Shift+Tab returns to b1 then outside.
		sendMouseClickNode(t, hc, b0)
		expectFocusNode(t, hc, b0, "mouse focused b0")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, after, "Tab from non-ActiveRef leaves group")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		expectFocusNode(t, hc, b1, "Shift+Tab re-enters ActiveRef b1")
		sendMouseClickNode(t, hc, b0)
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		expectFocusNode(t, hc, outside, "Shift+Tab from non-ActiveRef goes before group")

		// Outside ActiveRef falls back to lastFocused (b0).
		useOutside.Set(true)
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, b0, "outside ActiveRef falls back to lastFocused b0")

		// Overlay ActiveRef falls back to lastFocused (b0) across layer boundary.
		useOutside.Set(false)
		useOverlayRef.Set(true)
		hc.Settle()
		hc.Focus(uint64(outside.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, b0, "overlay ActiveRef falls back to lastFocused b0")

		// Hidden ActiveRef falls back to first visible item (b0).
		useOverlayRef.Set(false)
		hideB1.Set(true)
		hc.Settle()
		hc.Focus(uint64(outside.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, b0, "hidden ActiveRef falls back to b0")
		assertNoVerifyErr(t, hc)
	})

	// recordRovingFocus runs before the early return when focus stays on the same node.
	t.Run("record_before_early_return_on_dynamic_wrap", func(t *testing.T) {
		t.Parallel()
		wrap := NewState(false)
		b0, b1 := NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				row := Row(rovingBtn(b0, "b0"), rovingBtn(b1, "b1"))
				if wrap.Get(cx) {
					return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, row)
				}
				return row
			}),
		})
		hc.Focus(uint64(b1.NodeID()))
		hc.Settle()
		wrap.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		var g *RenderNode
		for cur := hc.win.pipeline.tree.arena.resolve(b1.NodeID()); cur != nil; cur = cur.parentPtr {
			if isActiveRovingGroup(cur) {
				g = cur
				break
			}
		}
		if g == nil || g.cold.roving.lastFocused != b1.NodeID() {
			t.Fatalf("expected lastFocused=%d recorded before early return, got group=%v", b1.NodeID(), g)
		}
	})
}

func TestRovingNestingAndNegativePathMatrix(t *testing.T) {
	t.Parallel()

	// Co-axial auto-flattening vs independent orthogonal/Both/ActiveRef nesting.
	t.Run("coaxial_flatten_and_independent_nesting", func(t *testing.T) {
		t.Parallel()
		a, b, c, d := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(
				rovingBtn(a, "a"),
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(rovingBtn(b, "b"), rovingBtn(c, "c"))),
				RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: d}, Row(rovingBtn(d, "d"))),
			)),
		})
		assertNoVerifyErr(t, hc)
		hc.Focus(uint64(a.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		expectFocusNode(t, hc, b, "flattened into parent a->b")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		expectFocusNode(t, hc, c, "flattened into parent b->c")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		expectFocusNode(t, hc, d, "independent ActiveRef group slot c->d")
		assertNoVerifyErr(t, hc)
	})

	// Negative path 1: Unmount remembered focused item with Oracle enabled + option-only update preserves lastFocused.
	t.Run("np1_unmount_remembered_oracle_and_option_update", func(t *testing.T) {
		t.Parallel()
		dropB1 := NewState(false)
		boundary := NewState(RovingWrap)
		outside, b0, b1, b2 := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var mid Element
				if !dropB1.Get(cx) {
					mid = rovingBtn(b1, "b1")
				}
				return Column(
					rovingBtn(outside, "outside"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal, Boundary: boundary.Get(cx)}, Row(
						rovingBtn(b0, "b0"),
						mid,
						rovingBtn(b2, "b2"),
					)),
				)
			}),
		})
		hc.Focus(uint64(b1.NodeID()))
		hc.Settle()
		// Option-only change keeps lastFocused (b1).
		boundary.Set(RovingStop)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		hc.Focus(uint64(outside.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, b1, "option-only update preserved lastFocused b1")

		// Unmount remembered focused b1 under Oracle; recovers sequentially to b2.
		dropB1.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, b2, "unmount b1 recovers to successor b2")

		// Remember b2, move focus outside, then unmount b2 under Oracle so both main and ref resolve lastFocused to nil.
		dropB2 := NewState(false)
		rOut, r0, r2 := NewRef(), NewRef(), NewRef()
		hcDead := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var last Element
				if !dropB2.Get(cx) {
					last = rovingBtn(r2, "r2")
				}
				return Column(
					rovingBtn(rOut, "rOut"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(rovingBtn(r0, "r0"), last)),
				)
			}),
		})
		hcDead.Focus(uint64(r2.NodeID()))
		hcDead.Settle()
		hcDead.Focus(uint64(rOut.NodeID()))
		hcDead.Settle()
		dropB2.Set(true)
		hcDead.Settle()
		assertNoVerifyErr(t, hcDead)
		sendKeyAndSettle(hcDead, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hcDead, r0, "dead remembered target falls back to first live slot r0")
	})

	// Negative path 2: Focusable RovingGroup node itself (inclusive-self roving, memory, Tab escape, L1 priority, recovery).
	t.Run("np2_focusable_group_self", func(t *testing.T) {
		t.Parallel()
		before, grp, c1, c2, after := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hideGrp := NewState(false)
		l1Intercepted := false
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var g Element
				if !hideGrp.Get(cx) {
					g = RovingGroup(RovingOptions{Orientation: RovingHorizontal, Boundary: RovingWrap},
						Div().Ref(grp).Focusable(true).Style(NewStyle().Width(100).Height(30).Build()).
							OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
								if ev.Key == KeyEnd {
									l1Intercepted = true
									return true
								}
								return false
							}).
							Children(rovingBtn(c1, "c1"), rovingBtn(c2, "c2")),
					)
				}
				return Column(rovingBtn(before, "before"), g, rovingBtn(after, "after"))
			}),
		})
		hc.Focus(uint64(grp.NodeID()))
		hc.Settle()
		assertNoVerifyErr(t, hc)

		sendKeyAndSettle(hc, KeyEvent{Key: KeyEnd})
		if !l1Intercepted {
			t.Fatal("L1 OnKeyDown on focusable group root must run before self roving")
		}
		expectFocusNode(t, hc, grp, "L1 consumed KeyEnd")

		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		expectFocusNode(t, hc, c1, "self roving grp->c1")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyLeft})
		expectFocusNode(t, hc, grp, "self roving c1->grp")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyLeft})
		expectFocusNode(t, hc, c2, "self roving wrap grp->c2")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, after, "Tab leaves self-focusable group")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		expectFocusNode(t, hc, c2, "Shift+Tab re-enters remembered c2")

		hideGrp.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, after, "unmounting self-focusable group recovers to window neighbor")
	})

	// Negative path 3: Hidden/disabled inner subgroup falls back in Outer + 3-level G1->G2(ActiveRef)->G3 never bypasses G2.ActiveRef.
	t.Run("np3_empty_inner_fallback_and_three_level_active_ref", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{"hidden", "disabled"} {
			t.Run(mode, func(t *testing.T) {
				t.Parallel()
				suppressInner := NewState(false)
				before, inner1, g3a, g3b, g2Active, outerLast := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Root: Func(func(cx *Cx) Element {
						innerChild := rovingBtn(inner1, "inner1")
						if suppressInner.Get(cx) {
							if mode == "hidden" {
								innerChild = Div().Ref(inner1).Focusable(true).Style(NewStyle().Hidden(true).Build())
							} else {
								innerChild = Div().Ref(inner1).Focusable(true).Disabled(true).Style(NewStyle().Width(20).Height(20).Build())
							}
						}
						return Column(
							rovingBtn(before, "before"),
							RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
								RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(innerChild)),
								RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: g2Active}, Row(
									rovingBtn(g2Active, "g2Active"),
									RovingGroup(RovingOptions{Orientation: RovingBoth}, Row(
										rovingBtn(g3a, "g3a"),
										rovingBtn(g3b, "g3b"),
									)),
								)),
								rovingBtn(outerLast, "outerLast"),
							)),
						)
					}),
				})
				// 1) Remember inner1 in Outer, move focus outside to before, then hide/disable inner1 so rovingStop(Outer) falls back to firstRovingSlot (g2Active).
				hc.Focus(uint64(inner1.NodeID()))
				hc.Settle()
				hc.Focus(uint64(before.NodeID()))
				hc.Settle()
				suppressInner.Set(true)
				hc.Settle()
				assertNoVerifyErr(t, hc)
				stops := collectAllTabStops(hc.win.pipeline.tree, hc.win.pipeline.tree.rootNode(), nil)
				if !slices.Contains(stops, g2Active.NodeID()) {
					t.Fatalf("tabStops %v must include fallback stop g2Active=%d", stops, g2Active.NodeID())
				}
				sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
				expectFocusNode(t, hc, g2Active, "rovingStop(Outer) falls back past empty "+mode+" Inner to g2Active")

				// 2) Focus inner1 while active, then hide/disable it while focused to exercise recoverLostFocus escalation.
				suppressInner.Set(false)
				hc.Settle()
				hc.Focus(uint64(inner1.NodeID()))
				hc.Settle()
				suppressInner.Set(true)
				hc.Settle()
				assertNoVerifyErr(t, hc)
				expectFocusNode(t, hc, g2Active, "recoverLostFocus escapes empty "+mode+" Inner to g2Active")

				// 3) Focus g3b so G1.lastFocused = g3b; leaving and re-entering G1 must stop at G2.ActiveRef (g2Active), never bypassing to g3b.
				hc.Focus(uint64(g3b.NodeID()))
				hc.Settle()
				hc.Focus(uint64(before.NodeID()))
				hc.Settle()
				sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
				expectFocusNode(t, hc, g2Active, "G1->G2(ActiveRef)->G3 must respect G2.ActiveRef")
				assertNoVerifyErr(t, hc)
			})
		}
	})

	// Negative path 4: Outer(V, Stop/single slot) + Inner(H, ActiveRef: b1) focused on b2 preserves b2 and focusVisible=false with 0 extra frames.
	t.Run("np4_stop_edge_preserves_subgroup_focus_and_visibility", func(t *testing.T) {
		t.Parallel()
		b1, b2 := NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: RovingGroup(RovingOptions{Orientation: RovingVertical, Boundary: RovingStop}, Column(
				RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: b1}, Row(
					rovingBtn(b1, "b1"),
					rovingBtn(b2, "b2"),
				)),
			)),
		})
		sendMouseClickNode(t, hc, b2)
		expectFocusNode(t, hc, b2, "mouse clicked b2")
		if hc.FocusVisible() {
			t.Fatal("mouse focus must have focusVisible=false")
		}
		seqBefore := hc.win.focus.pendingSeq
		rendersBefore := hc.win.pipeline.counters.Renders
		sendKeyAndSettle(hc, KeyEvent{Key: KeyDown})
		expectFocusNode(t, hc, b2, "Outer Stop edge must not pull b2 back to b1")
		if hc.FocusVisible() {
			t.Fatal("in-place Stop consume must preserve focusVisible=false")
		}
		if hc.win.focus.pendingSeq != seqBefore || hc.win.pipeline.counters.Renders != rendersBefore {
			t.Fatalf("in-place Stop consume must queue no focus intent/frame: seq %d->%d renders %d->%d",
				seqBefore, hc.win.focus.pendingSeq, rendersBefore, hc.win.pipeline.counters.Renders)
		}
	})

	// Negative path 5: Unfocused root RovingGroup preserves unfocusedRootOrigin OnKeyDown bubble + tabAnchor on whole-group unmount + L3 intercept.
	t.Run("np5_unfocused_bubble_whole_group_unmount_and_l3_intercept", func(t *testing.T) {
		t.Parallel()
		unfocusedBubbles := 0
		rb0, rb1 := NewRef(), NewRef()
		hcRoot := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
					if ev.Key == KeyRight {
						unfocusedBubbles++
						return true
					}
					return false
				}, Row(rovingBtn(rb0, "rb0"), rovingBtn(rb1, "rb1"))),
			),
		})
		// Unfocused state still bubbles OnKeyDown to unfocusedRootOrigin without triggering roving.
		sendKeyAndSettle(hcRoot, KeyEvent{Key: KeyRight})
		if unfocusedBubbles != 1 || hcRoot.FocusedNode() != 0 {
			t.Fatalf("unfocused KeyRight bubbles=%d focus=%d, want (1,0)", unfocusedBubbles, hcRoot.FocusedNode())
		}
		assertNoVerifyErr(t, hcRoot)

		before, b0, b1, after := NewRef(), NewRef(), NewRef(), NewRef()
		dropGroup := NewState(false)
		blockRight := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var g Element
				if !dropGroup.Get(cx) {
					g = RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: b0},
						OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
							return ev.Key == KeyRight && blockRight.Get(cx)
						}, Row(rovingBtn(b0, "b0"), rovingBtn(b1, "b1"))),
					)
				}
				return Column(rovingBtn(before, "before"), g, rovingBtn(after, "after"))
			}),
		})

		// L3 OnKeyDown intercept stops roving.
		blockRight.Set(true)
		hc.Focus(uint64(b0.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		expectFocusNode(t, hc, b0, "L3 OnKeyDown intercepted KeyRight")

		// Whole-group unmount while focused on non-ActiveRef b1 uses tabAnchor (b0) to recover to window neighbor after.
		blockRight.Set(false)
		sendMouseClickNode(t, hc, b1)
		expectFocusNode(t, hc, b1, "focused non-ActiveRef b1")
		dropGroup.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, after, "whole-group unmount must recover to window neighbor after via tabAnchor")
		if hc.win.focus.snap.tabAnchor != 0 {
			t.Fatalf("tabAnchor must reset to 0 after settle, got %d", hc.win.focus.snap.tabAnchor)
		}
	})

	// Negative path 6: Overlay-embedded RovingGroup is strictly isolated from main-tree RovingGroup.
	t.Run("np6_overlay_isolation", func(t *testing.T) {
		t.Parallel()
		m0, m1, ov0, ov1 := NewRef(), NewRef(), NewRef(), NewRef()
		showOv := NewState(true)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if showOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position: &Point{X: 120, Y: 20},
						Content: func(*Cx) Element {
							return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(
								rovingBtn(ov0, "ov0"),
								rovingBtn(ov1, "ov1"),
							))
						},
					})
				}
				return RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
					rovingBtn(m0, "m0"),
					rovingBtn(m1, "m1"),
					ov,
				))
			}),
		})
		assertNoVerifyErr(t, hc)
		hc.Focus(uint64(ov0.NodeID()))
		hc.Settle()
		// Overlay inner group is Horizontal; vertical KeyDown must not cross overlay boundary into main Vertical group.
		sendKeyAndSettle(hc, KeyEvent{Key: KeyDown})
		expectFocusNode(t, hc, ov0, "overlay keyDown must not cross into main group")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		expectFocusNode(t, hc, ov1, "overlay roving moves ov0->ov1")

		// Main-tree Tab order keeps overlay roving collapsed as its own single stop.
		var stops []NodeID
		stops = collectAllTabStops(hc.win.pipeline.tree, hc.win.pipeline.tree.rootNode(), stops)
		if len(stops) != 2 || stops[0] != m0.NodeID() || stops[1] != ov1.NodeID() {
			t.Fatalf("tabStops = %v, want [%d %d]", stops, m0.NodeID(), ov1.NodeID())
		}
		// Tab and Shift+Tab escape overlay roving group to main-tree stop and back.
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, m0, "Tab escapes overlay roving group")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
		expectFocusNode(t, hc, ov1, "Shift+Tab re-enters overlay roving remembered stop")

		showOv.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, m0, "closing overlay recovers focus to main group stop")
	})

	// Reentrant guards (focusSeqBefore / dispatchRevoked returning false), Home/End bubbling across groups, orthogonal round-trip, and vertical flattening.
	t.Run("reentrant_focus_guards_home_end_bubble_and_vertical_flatten", func(t *testing.T) {
		t.Parallel()
		// L1 focusable group root calls cx.Focus(other) or cx.Blur() and returns false.
		for _, action := range []string{"focus_other", "blur"} {
			t.Run("l1_"+action, func(t *testing.T) {
				t.Parallel()
				grp, c1, other := NewRef(), NewRef(), NewRef()
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Root: Column(
						RovingGroup(RovingOptions{Orientation: RovingHorizontal},
							Div().Ref(grp).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()).
								OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
									if ev.Key == KeyRight {
										if action == "focus_other" {
											cx.Focus(other.NodeID())
										} else {
											cx.Blur()
										}
									}
									return false
								}).
								Children(rovingBtn(c1, "c1")),
						),
						rovingBtn(other, "other"),
					),
				})
				hc.Focus(uint64(grp.NodeID()))
				hc.Settle()
				sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
				if action == "focus_other" {
					expectFocusNode(t, hc, other, "L1 Focus+return false must block self roving")
				} else if hc.FocusedNode() != 0 {
					t.Fatalf("L1 Blur+return false must stay blurred, got %d", hc.FocusedNode())
				}
			})
		}

		// L3 ancestor calls cx.Focus(other) or revokes dispatch via hide(), returning false.
		for _, action := range []string{"focus_other", "hide_revoke"} {
			t.Run("l3_"+action, func(t *testing.T) {
				t.Parallel()
				b0, b1, other := NewRef(), NewRef(), NewRef()
				var hc *headlessCore
				hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Root: Column(
						RovingGroup(RovingOptions{Orientation: RovingHorizontal},
							OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
								if ev.Key == KeyRight {
									if action == "focus_other" {
										cx.Focus(other.NodeID())
									} else {
										hc.win.hide()
									}
								}
								return false
							}, Row(rovingBtn(b0, "b0"), rovingBtn(b1, "b1"))),
						),
						rovingBtn(other, "other"),
					),
				})
				hc.Focus(uint64(b0.NodeID()))
				hc.Settle()
				if action == "focus_other" {
					sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
					expectFocusNode(t, hc, other, "L3 Focus+return false must block group roving")
				} else {
					seqBefore := hc.win.focus.pendingSeq
					hc.win.sendKey(KeyEvent{Key: KeyRight})
					if hc.win.focus.pendingSeq != seqBefore {
						t.Fatalf("L3 hide revoke must block roving: seq %d -> %d", seqBefore, hc.win.focus.pendingSeq)
					}
				}
			})
		}

		// Inner HomeEndDisabled lets Home/End bubble to enclosing HomeEndEnabled group.
		t.Run("home_end_disabled_bubbles_to_outer", func(t *testing.T) {
			t.Parallel()
			top, b1, b2, bottom := NewRef(), NewRef(), NewRef(), NewRef()
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Root: RovingGroup(RovingOptions{Orientation: RovingVertical, HomeEnd: RovingHomeEndEnabled}, Column(
					rovingBtn(top, "top"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal, HomeEnd: RovingHomeEndDisabled}, Row(
						rovingBtn(b1, "b1"),
						rovingBtn(b2, "b2"),
					)),
					rovingBtn(bottom, "bottom"),
				)),
			})
			hc.Focus(uint64(b1.NodeID()))
			hc.Settle()
			sendKeyAndSettle(hc, KeyEvent{Key: KeyEnd})
			expectFocusNode(t, hc, bottom, "KeyEnd bubbles from disabled inner to outer")
			sendKeyAndSettle(hc, KeyEvent{Key: KeyHome})
			expectFocusNode(t, hc, top, "KeyHome jumps to outer first")
		})

		// Orthogonal nested group round-trip from non-ActiveRef focus to outer next slot and back to subgroup ActiveRef.
		t.Run("orthogonal_round_trip_and_vertical_flatten", func(t *testing.T) {
			t.Parallel()
			b1, b2, outerNext := NewRef(), NewRef(), NewRef()
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Root: RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: b1}, Row(
						rovingBtn(b1, "b1"),
						rovingBtn(b2, "b2"),
					)),
					rovingBtn(outerNext, "outerNext"),
				)),
			})
			sendMouseClickNode(t, hc, b2)
			expectFocusNode(t, hc, b2, "focused non-ActiveRef b2")
			sendKeyAndSettle(hc, KeyEvent{Key: KeyDown})
			expectFocusNode(t, hc, outerNext, "Down from b2 advances outer to outerNext")
			sendKeyAndSettle(hc, KeyEvent{Key: KeyUp})
			expectFocusNode(t, hc, b1, "Up from outerNext returns to subgroup ActiveRef b1")

			v0, v1, v2 := NewRef(), NewRef(), NewRef()
			hcV := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Root: RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
					rovingBtn(v0, "v0"),
					RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(rovingBtn(v1, "v1"), rovingBtn(v2, "v2"))),
				)),
			})
			hcV.Focus(uint64(v0.NodeID()))
			hcV.Settle()
			sendKeyAndSettle(hcV, KeyEvent{Key: KeyDown})
			expectFocusNode(t, hcV, v1, "vertical flatten v0->v1")
			sendKeyAndSettle(hcV, KeyEvent{Key: KeyDown})
			expectFocusNode(t, hcV, v2, "vertical flatten v1->v2")
			assertNoVerifyErr(t, hcV)
		})
	})

	// Multi-level lost-focus escalation: Inner -> Outer -> Window root.
	t.Run("nested_focus_loss_escalation", func(t *testing.T) {
		t.Parallel()
		stage := NewState(0) // 0=all, 1=drop i0, 2=drop inner, 3=drop outer
		before, i0, i1, outerNext, after := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				s := stage.Get(cx)
				var outer Element
				if s < 3 {
					var inner Element
					if s < 2 {
						var first Element
						if s < 1 {
							first = rovingBtn(i0, "i0")
						}
						inner = RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(first, rovingBtn(i1, "i1")))
					}
					outer = RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(inner, rovingBtn(outerNext, "outerNext")))
				}
				return Column(rovingBtn(before, "before"), outer, rovingBtn(after, "after"))
			}),
		})
		hc.Focus(uint64(i0.NodeID()))
		hc.Settle()
		stage.Set(1)
		hc.Settle()
		expectFocusNode(t, hc, i1, "level 1: Inner recovers i0->i1")
		stage.Set(2)
		hc.Settle()
		expectFocusNode(t, hc, outerNext, "level 2: Outer recovers inner->outerNext")
		stage.Set(3)
		hc.Settle()
		expectFocusNode(t, hc, after, "level 3: Window recovers outer->after")
		assertNoVerifyErr(t, hc)
	})
}

func TestRovingOracleHelpersAndUnitBranches(t *testing.T) {
	t.Parallel()

	app := NewApp()
	t.Cleanup(app.closeApp)
	mt := newTreeStore(app)
	rt := newTreeStore(app)
	mn := mt.arena.alloc()
	rn := rt.arena.alloc()
	mTarget := mt.arena.alloc()
	rTarget := rt.arena.alloc()
	otherRef := rt.arena.alloc()
	idMap := map[NodeID]NodeID{mn.id: rn.id, mTarget.id: rTarget.id}

	// nil vs nil
	if err := compareNodeRoving("p", mt, rt, mn, rn, idMap); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	// presence mismatch
	mn.ensureCold().roving = &rovingCold{opts: RovingOptions{Orientation: RovingHorizontal}}
	if err := compareNodeRoving("p", mt, rt, mn, rn, idMap); err == nil {
		t.Fatal("expected presence mismatch")
	}
	// opts mismatch
	rn.ensureCold().roving = &rovingCold{opts: RovingOptions{Orientation: RovingVertical}}
	if err := compareNodeRoving("p", mt, rt, mn, rn, idMap); err == nil {
		t.Fatal("expected opts mismatch")
	}
	// liveness mismatch
	rn.cold.roving.opts = mn.cold.roving.opts
	mn.cold.roving.lastFocused = mTarget.id
	if err := compareNodeRoving("p", mt, rt, mn, rn, idMap); err == nil {
		t.Fatal("expected liveness mismatch")
	}
	// mapped ID mismatch
	rn.cold.roving.lastFocused = otherRef.id
	if err := compareNodeRoving("p", mt, rt, mn, rn, idMap); err == nil {
		t.Fatal("expected mapped ID mismatch")
	}
	// exact match
	rn.cold.roving.lastFocused = rTarget.id
	if err := compareNodeRoving("p", mt, rt, mn, rn, idMap); err != nil {
		t.Fatalf("expected match, got %v", err)
	}

	// Direct defensive helper branches.
	if rovingStop(nil, mn) != nil || rovingStop(mt, nil) != nil {
		t.Fatal("rovingStop nil guards failed")
	}
	if pickRovingTarget(rovingArrowScan{}, rovingCmdNone, RovingWrap).node != nil {
		t.Fatal("pickRovingTarget default must return nil")
	}
	recordRovingFocus(nil, 0)
	if isActiveRovingGroup(nil) {
		t.Fatal("isActiveRovingGroup(nil) must be false")
	}
	if got := resolveRovingCommand(RovingOptions{Orientation: RovingHorizontal}, LayoutDirectionLeftToRight, KeyEvent{Key: KeyRight, Modifiers: ModifierControl}); got != rovingCmdNone {
		t.Fatalf("modified key must return rovingCmdNone, got %v", got)
	}
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Div().Style(NewStyle().Width(20).Height(20).Build())),
	})
	t.Cleanup(hc.Close)
	root := hc.win.pipeline.tree.rootNode()
	if hc.win.handleRovingGroupKey(hc.win.pipeline.tree, nil, nil, KeyEvent{Key: KeyRight}) {
		t.Fatal("handleRovingGroupKey(nil) must return false")
	}
	if hc.win.handleRovingGroupKey(hc.win.pipeline.tree, root, root, KeyEvent{Key: KeyRight}) {
		t.Fatal("unmatched roving focus must return false")
	}
	// Ensure rovingScopes cap release branch executes.
	hc.win.focus.snap.rovingScopes = make([]prevRovingScope, 2, maxPrevTabOrderRetain+1)
	hc.win.focus.snap.tabAnchor = root.id
	hc.win.releasePreFrameFocusSnapshot()
	if hc.win.focus.snap.rovingScopes != nil || hc.win.focus.snap.tabAnchor != 0 {
		t.Fatal("releasePreFrameFocusSnapshot must drop oversized rovingScopes and clear tabAnchor")
	}
	// Nested subgroup fallback variants: active child hit, then disabled/hidden/dead/overlay-blocked skip to sibling.
	for _, kind := range []string{"disabled", "hidden", "dead", "overlay_blocked"} {
		t.Run("subgroup_fallback_"+kind, func(t *testing.T) {
			t.Parallel()
			subApp := NewApp()
			defer subApp.closeApp()
			st := newTreeStore(subApp)
			outer := st.arena.alloc()
			outer.ensureCold().roving = &rovingCold{opts: RovingOptions{Orientation: RovingVertical}}
			sub := st.arena.alloc()
			sub.parentPtr = outer
			sub.ensureCold().roving = &rovingCold{opts: RovingOptions{Orientation: RovingHorizontal}}
			leaf := st.arena.alloc()
			leaf.parentPtr = sub
			leaf.flags = flagFocusable
			sib := st.arena.alloc()
			sib.parentPtr = outer
			sib.flags = flagFocusable
			sub.children = []*RenderNode{leaf}
			outer.children = []*RenderNode{sub, sib}

			if got := firstRovingSlot(st, outer, outer); got != leaf {
				t.Fatalf("active subgroup must resolve to leaf %d, got %v", leaf.id, got)
			}
			switch kind {
			case "disabled":
				leaf.flags |= flagDisabled
			case "hidden":
				leaf.flags |= flagHidden
			case "dead":
				leaf.flags |= flagDead
			case "overlay_blocked":
				ov := st.arena.alloc()
				ov.kind = kindOverlay
				ov.parentPtr = outer
				ovCold := &overlayCold{state: overlayActive}
				ov.ensureCold().overlay = ovCold
				sub.parentPtr = ov
				ov.children = []*RenderNode{sub}
				outer.children = []*RenderNode{ov, sib}

				if !isActiveRovingGroup(sub) || rovingStop(st, sub) != leaf || rovingTabOwner(leaf) != sub {
					t.Fatalf("active non-passThrough overlay must keep sub active with leaf=%d stop/owner", leaf.id)
				}
				ovCold.state = overlayInactive
				if isActiveRovingGroup(sub) || rovingStop(st, sub) != nil || rovingTabOwner(leaf) != nil {
					t.Fatal("inactive overlay must block sub from active/stop/owner")
				}
				ovCold.state = overlayActive
				ovCold.spec.passThrough = true
				if isActiveRovingGroup(sub) || rovingStop(st, sub) != nil || rovingTabOwner(leaf) != nil {
					t.Fatal("passThrough overlay must block sub from active/stop/owner")
				}
			}
			if got := firstRovingSlot(st, outer, outer); got != sib {
				t.Fatalf("%s subgroup must fall back to sibling %d, got %v", kind, sib.id, got)
			}
		})
	}
}

func TestRovingCrossSubsystemOracleRegressions(t *testing.T) {
	t.Parallel()

	// 1. GlobalKey node migrating across roving groups and back preserves Oracle parity.
	t.Run("global_key_migration", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		inSecond := NewState(false)
		g1a, moved, g2a := NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var slot1, slot2 Element
				if !inSecond.Get(cx) {
					slot1 = GlobalKeyed(gk, rovingBtn(moved, "moved"))
				} else {
					slot2 = GlobalKeyed(gk, rovingBtn(moved, "moved"))
				}
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(rovingBtn(g1a, "g1a"), slot1)),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(rovingBtn(g2a, "g2a"), slot2)),
				)
			}),
		})
		hc.Focus(uint64(moved.NodeID()))
		hc.Settle()
		inSecond.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, moved, "GlobalKey migration retains focus")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyLeft})
		expectFocusNode(t, hc, g2a, "migrated node roves inside destination group")
		assertNoVerifyErr(t, hc)

		hc.Focus(uint64(moved.NodeID()))
		hc.Settle()
		inSecond.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, moved, "GlobalKey migration back retains focus")
		sendKeyAndSettle(hc, KeyEvent{Key: KeyLeft})
		expectFocusNode(t, hc, g1a, "migrated-back node roves inside original group")
		assertNoVerifyErr(t, hc)
	})

	// 2. ErrorBoundary fallback replacing focused roving subtree under Oracle.
	t.Run("error_boundary_fallback_recovery", func(t *testing.T) {
		t.Parallel()
		fail := NewState(false)
		before, b0, fbBtn, after := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				rovingBtn(before, "before"),
				ErrorBoundary(func(cx *Cx) Element {
					if fail.Get(cx) {
						panic("boom")
					}
					return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(rovingBtn(b0, "b0")))
				}, func(error, func()) Element {
					return rovingBtn(fbBtn, "fbBtn")
				}),
				rovingBtn(after, "after"),
			),
		})
		hc.Focus(uint64(b0.NodeID()))
		hc.Settle()
		fail.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, fbBtn, "ErrorBoundary replacement recovers to fallback stop")
	})

	// 3. Unbound and cross-window ActiveRef never leak and fall back cleanly.
	t.Run("unbound_and_cross_window_active_ref", func(t *testing.T) {
		t.Parallel()
		otherRef := NewRef()
		hcOther := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: rovingBtn(otherRef, "otherRef"),
		})
		unboundRef := NewRef()
		useOther := NewState(false)
		before, b0, b1 := NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				active := unboundRef
				if useOther.Get(cx) {
					active = otherRef
				}
				return Column(
					rovingBtn(before, "before"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: active}, Row(
						rovingBtn(b0, "b0"),
						rovingBtn(b1, "b1"),
					)),
				)
			}),
		})
		hc.Focus(uint64(before.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, b0, "unbound ActiveRef falls back to b0")

		useOther.Set(true)
		hc.Settle()
		hc.Focus(uint64(before.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, b0, "cross-window ActiveRef does not leak and falls back to b0")
		if hcOther.FocusedNode() != 0 {
			t.Fatalf("other window focus unexpectedly changed to %d", hcOther.FocusedNode())
		}
		assertNoVerifyErr(t, hc)
	})

	// 4. Panic frame retains rovingScopes and tabAnchor for retry.
	t.Run("panic_frame_retains_roving_scopes_and_tab_anchor", func(t *testing.T) {
		t.Parallel()
		dropGroup := NewState(false)
		shouldPanic := NewState(false)
		before, b0, b1, after := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var g Element
				if !dropGroup.Get(cx) {
					g = RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: b0}, Row(
						rovingBtn(b0, "b0"),
						rovingBtn(b1, "b1"),
					))
				}
				if shouldPanic.Get(cx) {
					panic("transient build panic")
				}
				return Column(rovingBtn(before, "before"), g, rovingBtn(after, "after"))
			}),
		})
		sendMouseClickNode(t, hc, b1)
		expectFocusNode(t, hc, b1, "focused non-ActiveRef b1")
		dropGroup.Set(true)
		shouldPanic.Set(true)
		func() {
			defer func() { _ = recover() }()
			hc.Frame()
		}()
		if !hc.win.focus.snap.hasSnapshot || len(hc.win.focus.snap.rovingScopes) == 0 || hc.win.focus.snap.tabAnchor != b0.NodeID() {
			t.Fatalf("panic frame must retain snap: has=%v scopes=%d anchor=%d want=%d",
				hc.win.focus.snap.hasSnapshot, len(hc.win.focus.snap.rovingScopes), hc.win.focus.snap.tabAnchor, b0.NodeID())
		}
		shouldPanic.Set(false)
		hc.Settle()
		expectFocusNode(t, hc, after, "retry after panic recovers via retained tabAnchor")
	})

	// 5. Keyed children reorder keeps roving direction aligned with reconciled order under Oracle.
	t.Run("keyed_reorder_and_navigation", func(t *testing.T) {
		t.Parallel()
		swapped := NewState(false)
		ka, kb, kc := NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				a := Keyed("a", rovingBtn(ka, "a"))
				b := Keyed("b", rovingBtn(kb, "b"))
				c := Keyed("c", rovingBtn(kc, "c"))
				if swapped.Get(cx) {
					return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(c, b, a))
				}
				return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(a, b, c))
			}),
		})
		hc.Focus(uint64(kb.NodeID()))
		hc.Settle()
		swapped.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		expectFocusNode(t, hc, ka, "after reorder [c,b,a], Right from b moves to a")
		assertNoVerifyErr(t, hc)
	})

	// 6. Top-level empty RovingGroup is skipped cleanly by Tab, and Close() resets focus.snap.
	t.Run("empty_group_tab_skip_and_close_resets_snap", func(t *testing.T) {
		t.Parallel()
		before, after := NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				rovingBtn(before, "before"),
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(
					Div().Focusable(true).Style(NewStyle().Hidden(true).Build()),
					Div().Focusable(true).Disabled(true).Style(NewStyle().Width(10).Height(10).Build()),
				)),
				rovingBtn(after, "after"),
			),
		})
		hc.Focus(uint64(before.NodeID()))
		hc.Settle()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, after, "Tab skips empty top-level RovingGroup")
		assertNoVerifyErr(t, hc)

		hc.win.focus.snap = preFrameFocusSnapshot{
			hasSnapshot:  true,
			tabOrder:     []NodeID{before.NodeID()},
			rovingScopes: []prevRovingScope{{groupID: before.NodeID()}},
			tabAnchor:    before.NodeID(),
		}
		hc.Close()
		if s := hc.win.focus.snap; s.hasSnapshot || s.tabOrder != nil || s.rovingScopes != nil || s.tabAnchor != 0 {
			t.Fatalf("Close() must clear focus.snap, got %+v", s)
		}
	})
}

func BenchmarkRovingArrowZeroAllocs(b *testing.B) {
	for _, n := range []int{16, 17, 33, 260} {
		b.Run(fmt.Sprintf("items=%d", n), func(b *testing.B) {
			refs := make([]*Ref, n)
			kids := make([]Element, n)
			for i := range n {
				refs[i] = NewRef()
				kids[i] = rovingBtn(refs[i], "")
			}
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root:   RovingGroup(RovingOptions{Orientation: RovingHorizontal, Boundary: RovingWrap}, Row(kids...)),
				Width:  800,
				Height: 100,
			})
			defer hc.Close()
			hc.Focus(uint64(refs[0].NodeID()))
			hc.Settle()
			ev := KeyEvent{Key: KeyRight}
			seqBefore := hc.win.focus.pendingSeq
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				hc.win.sendKey(ev)
				hc.win.focus.pending = pendingFocusIntent{}
			}
			b.StopTimer()
			if got := hc.win.focus.pendingSeq - seqBefore; got != uint64(b.N) {
				b.Fatalf("expected %d roving focus transitions, got %d", b.N, got)
			}
		})
	}
}

func TestRovingActiveWrapperAndAsyncActivateOnMove(t *testing.T) {
	t.Parallel()

	t.Run("RovingActive_empty_typed_nil_scroll_priority_and_strict_encapsulation", func(t *testing.T) {
		t.Parallel()
		if RovingActive(nil) != emptySlotSingleton || RovingActive(When(false, Div())) != emptySlotSingleton {
			t.Fatal("RovingActive empty slot must return emptySlotSingleton")
		}
		var nilRA *rovingActiveElement
		if !nilRA.isNilElem() || nilRA.wrappedChild() != nil {
			t.Fatal("typed-nil rovingActiveElement guard failed")
		}

		// Priority chain (ActiveRef > RovingActive > lastFocused > first) + ScrollView subRovingActive propagation.
		useRef := NewState(false)
		refA, refB, refC := NewRef(), NewRef(), NewRef()
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                200,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				opts := RovingOptions{Orientation: RovingHorizontal}
				if useRef.Get(cx) {
					opts.ActiveRef = refC
				}
				return RovingGroup(opts,
					ScrollView(ScrollViewSpec{
						Child: Row(
							rovingBtn(refA, "a"),
							RovingActive(rovingBtn(refB, "b")),
							rovingBtn(refC, "c"),
						),
					}).Style(NewStyle().Width(160).Height(60).Build()),
				)
			}),
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		stops := collectAllTabStops(tree, tree.rootNode(), nil)
		if len(stops) != 1 || stops[0] != refB.NodeID() {
			t.Fatalf("RovingActive stop through ScrollView = %v, want [b=%d]", stops, refB.NodeID())
		}
		useRef.Set(true)
		hc.Frame()
		stops2 := collectAllTabStops(tree, tree.rootNode(), nil)
		if len(stops2) != 1 || stops2[0] != refC.NodeID() {
			t.Fatalf("ActiveRef must take precedence over RovingActive: got %v, want [c=%d]", stops2, refC.NodeID())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}

		// Strict subgroup encapsulation matrix (4 cases):
		// 1. Same-axis Outer(H) -> [Sub1(H, RovingActive(b)), a]: Outer's own stop is NOT hijacked by Sub1's internal RovingActive.
		// 2. Orthogonal Outer(V) -> [Sub1(H, RovingActive(btnC)), btnSave]: Outer's lastFocused(btnSave) is NOT hijacked.
		// 3. Outer(H) -> RovingActive(Sub1(H)): Outer delegates to rovingStop(Sub1), preserving Sub1.lastFocused.
		subB, subD, outerA, outerSave := NewRef(), NewRef(), NewRef(), NewRef()
		markSub1 := NewState(false)
		hcEnc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				sub1 := RovingGroup(RovingOptions{Orientation: RovingHorizontal},
					Row(rovingBtn(subD, "sub-d"), RovingActive(rovingBtn(subB, "sub-b"))),
				)
				firstChild := sub1
				if markSub1.Get(cx) {
					firstChild = RovingActive(sub1)
				}
				return RovingGroup(RovingOptions{Orientation: RovingVertical},
					Column(
						firstChild,
						rovingBtn(outerSave, "save"),
					),
				)
			}),
		})
		defer hcEnc.Close()
		// Focus outerSave so Outer.lastFocused = outerSave; Sub1's internal RovingActive(subB) must NOT hijack Outer!
		hcEnc.win.requestFocusRef(outerSave)
		hcEnc.Frame()
		encStops := collectAllTabStops(hcEnc.win.pipeline.tree, hcEnc.win.pipeline.tree.rootNode(), nil)
		if len(encStops) != 1 || encStops[0] != outerSave.NodeID() {
			t.Fatalf("subgroup internal RovingActive hijacked outer lastFocused: got %v, want [save=%d]", encStops, outerSave.NodeID())
		}
		// Explicitly wrapping Sub1 in RovingActive(sub1) delegates to rovingStop(sub1) == subB.
		markSub1.Set(true)
		hcEnc.Frame()
		encStops2 := collectAllTabStops(hcEnc.win.pipeline.tree, hcEnc.win.pipeline.tree.rootNode(), nil)
		if len(encStops2) != 1 || encStops2[0] != subB.NodeID() {
			t.Fatalf("outer RovingActive(sub1) did not delegate to rovingStop(sub1): got %v, want [subB=%d]", encStops2, subB.NodeID())
		}

		// Same-axis Outer(H) -> [Sub1(H, RovingActive(subB)), RovingActive(outerA)]: outer chooses outerA, not subB.
		subB2, outerA2 := NewRef(), NewRef()
		hcSame := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 80,
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				Row(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Row(RovingActive(rovingBtn(subB2, "sb2")))),
					RovingActive(rovingBtn(outerA2, "oa2")),
				),
			),
		})
		defer hcSame.Close()
		sameStops := collectAllTabStops(hcSame.win.pipeline.tree, hcSame.win.pipeline.tree.rootNode(), nil)
		if len(sameStops) != 1 || sameStops[0] != outerA2.NodeID() {
			t.Fatalf("same-axis subgroup internal RovingActive hijacked outer RovingActive: got %v, want [oa2=%d]", sameStops, outerA2.NodeID())
		}
		_ = outerA
	})

	t.Run("async_ActivateOnMove_three_stage_invalidation_and_guards", func(t *testing.T) {
		t.Parallel()
		activateOnMove := NewState(true)
		blockTarget := NewState(false)
		showPop := NewState(false)
		popDismissDeactivate := false
		popDismissBlock := false
		popDismissDisable := false
		popDismissed := 0
		var activated []string

		ref1, ref2, ref3, subRef := NewRef(), NewRef(), NewRef(), NewRef()
		var hc *headlessCore
		hc = newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               180,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				aom := activateOnMove.Get(cx)
				blk := blockTarget.Get(cx)
				var popContent func(*Cx) Element
				if showPop.Get(cx) {
					popContent = func(*Cx) Element { return Div().ID("pop").Style(NewStyle().Width(40).Height(30).Build()) }
				}
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActivateOnMove: aom},
						Row(
							Div().ID("t1").Ref(ref1).Focusable(true).Style(NewStyle().Width(30).Height(24).Build()).
								OnClick(func(*Cx) { activated = append(activated, "t1") }),
							Div().ID("t2").Ref(ref2).Focusable(true).BlockActivation(blk).Style(NewStyle().Width(30).Height(24).Build()).
								OnClick(func(*Cx) { activated = append(activated, "t2") }),
							// Subgroup with distinct ActivateOnMove=false stays an independent active subgroup (no flattening)
							// and moving onto it via outer arrow must NOT auto-activate subgroup slot.
							RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActivateOnMove: false},
								Row(
									Div().ID("sub1").Ref(subRef).Focusable(true).Style(NewStyle().Width(30).Height(24).Build()).
										OnClick(func(*Cx) { activated = append(activated, "sub1") }),
								),
							),
							Div().ID("t3").Ref(ref3).Focusable(true).Style(NewStyle().Width(30).Height(24).Build()).
								OnClick(func(*Cx) { activated = append(activated, "t3") }),
						),
					),
					Overlay(OverlaySpec{
						TriggerRef:            ref2,
						Position:              &Point{X: 100, Y: 60},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							popDismissed++
							if popDismissDeactivate {
								hc.win.setActive(false)
							}
							if popDismissBlock {
								blockTarget.Set(true)
								// White-box mutation simulating synchronous node state change to exercise
								// the post-dismiss resolvePendingRovingActivateTarget re-check (ADR-108 State.Set
								// takes effect on the next frame, not synchronously inside phaseDraining).
								if n := hc.win.pipeline.tree.arena.resolve(ref2.NodeID()); n != nil {
									n.flags |= flagBlockActivation
								}
							}
							if popDismissDisable {
								activateOnMove.Set(false)
								// White-box mutation for the same post-dismiss synchronous re-check guard.
								if n := hc.win.pipeline.tree.arena.resolve(ref2.NodeID()); n != nil {
									if g := rovingDirectOwner(n); g != nil && g.cold != nil && g.cold.roving != nil {
										g.cold.roving.opts.ActivateOnMove = false
									}
								}
							}
						},
						Content: popContent,
					}),
				)
			}),
		})
		defer hc.Close()

		// 1. Focus t1, press Right -> Stage 1 records pendingRovingActivate, Stage 2 settles focus on t2 and
		// enqueues Stage 3, Stage 3 activates t2 asynchronously in phaseDraining.
		hc.win.requestFocusRef(ref1)
		hc.Frame()
		hc.win.sendKey(KeyEvent{Key: KeyRight})
		if len(activated) != 0 {
			t.Fatalf("ActivateOnMove must NOT fire synchronously on KeyDown: %v", activated)
		}
		hc.Settle()
		if hc.win.focus.nodeID != ref2.NodeID() || !slices.Equal(activated, []string{"t2"}) {
			t.Fatalf("async ActivateOnMove t1->t2 mismatch: focus=%d activated=%v", hc.win.focus.nodeID, activated)
		}

		// 2. Move from t2 -> sub1 (fromSubGroup == true): focuses sub1 without auto-activating.
		activated = nil
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		if hc.win.focus.nodeID != subRef.NodeID() || len(activated) != 0 {
			t.Fatalf("moving into subgroup must not ActivateOnMove: focus=%d activated=%v", hc.win.focus.nodeID, activated)
		}

		// 2b. P1-1 regression: SendKey(Right) followed by SendKey(Home) before Frame() cancels
		// pending focus to t2 and pending ActivateOnMove, leaving focus on t1 with zero activation.
		hc.win.requestFocusRef(ref1)
		hc.Frame()
		activated = nil
		// No-pending in-place Home must preserve focusVisible and pendingSeq untouched.
		seqIdle := hc.win.focus.pendingSeq
		visIdle := hc.win.focus.focusVisible
		hc.win.sendKey(KeyEvent{Key: KeyHome})
		if hc.win.focus.pendingSeq != seqIdle || hc.win.focus.focusVisible != visIdle {
			t.Fatalf("idle in-place Home mutated focus state: seq %d->%d vis %v->%v", seqIdle, hc.win.focus.pendingSeq, visIdle, hc.win.focus.focusVisible)
		}
		// Now dispatch Right (queues pending focus to t2 + ActivateOnMove) followed immediately by
		// Home (resolves in place to committed slot t1) before Frame() runs.
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		hc.win.dispatchKeyEvent(KeyEvent{Key: KeyRight})
		if hc.win.focus.pending.kind == focusIntentNone || !hc.win.focus.pendingRovingActivate.active {
			t.Fatal("expected Right to queue pending focus and ActivateOnMove before Home")
		}
		hc.win.dispatchKeyEvent(KeyEvent{Key: KeyHome})
		if hc.win.focus.pending.kind != focusIntentNone || hc.win.focus.pendingRovingActivate.active {
			t.Fatal("in-place Home did not cancel pending focus and ActivateOnMove")
		}
		hc.win.finishInputDispatch(true)
		hc.Settle()
		if hc.win.focus.nodeID != ref1.NodeID() || len(activated) != 0 {
			t.Fatalf("SendKey(Right)->SendKey(Home) before Frame() failed to cancel pending focus/activation: focus=%d want=%d activated=%v",
				hc.win.focus.nodeID, ref1.NodeID(), activated)
		}

		// 3. Re-entrant setPendingFocus away and back to same targetID invalidates pendingRovingActivate.
		hc.win.requestFocusRef(ref1)
		hc.Frame()
		activated = nil
		hc.win.sendKey(KeyEvent{Key: KeyRight}) // targets ref2
		hc.win.requestFocusRef(ref3)            // invalidates gen & bumps seq
		hc.win.requestFocusRef(ref2)            // back to ref2, but new seq/gen
		hc.Settle()
		if hc.win.focus.nodeID != ref2.NodeID() || len(activated) != 0 {
			t.Fatalf("re-entrant setPendingFocus must cancel pending ActivateOnMove: focus=%d activated=%v", hc.win.focus.nodeID, activated)
		}

		// 4. hide()->show() and setActive(false)->setActive(true) before drain invalidate gen (without bumping hide pendingSeq).
		hc.win.requestFocusRef(ref1)
		hc.Frame()
		activated = nil
		hc.win.sendKey(KeyEvent{Key: KeyRight})
		seqBeforeHide := hc.win.focus.pendingSeq
		hc.win.hide()
		if hc.win.focus.pendingSeq != seqBeforeHide {
			t.Fatalf("Window.hide must not bump pendingSeq: %d -> %d", seqBeforeHide, hc.win.focus.pendingSeq)
		}
		hc.win.show()
		hc.Settle()
		if len(activated) != 0 {
			t.Fatalf("hide()->show() must cancel pending ActivateOnMove: %v", activated)
		}

		hc.win.requestFocusRef(ref1)
		hc.Frame()
		activated = nil
		hc.win.sendKey(KeyEvent{Key: KeyRight})
		hc.win.setActive(false)
		hc.win.setActive(true)
		hc.Settle()
		if len(activated) != 0 {
			t.Fatalf("setActive(false)->setActive(true) must cancel pending ActivateOnMove: %v", activated)
		}

		// 5. Non-modal overlay anchored on trigger ref2: dismissOverlaysForActivation returns suppress==true -> no activate,
		// and OnDismiss calling setActive(false) fires OnDismiss exactly once (pushActionEpoch).
		hc.win.requestFocusRef(ref1)
		showPop.Set(true)
		hc.Frame()
		activated = nil
		popDismissed = 0
		popDismissDeactivate = true
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		popDismissDeactivate = false
		hc.win.setActive(true)
		showPop.Set(false)
		hc.Frame()
		if len(activated) != 0 || popDismissed != 1 {
			t.Fatalf("overlay trigger suppress/OnDismiss mismatch: activated=%v popDismissed=%d", activated, popDismissed)
		}

		// 6. Dynamic ActivateOnMove=false before commit does not activate.
		hc.win.requestFocusRef(ref1)
		hc.Frame()
		activated = nil
		hc.win.sendKey(KeyEvent{Key: KeyRight})
		activateOnMove.Set(false)
		hc.Settle()
		if len(activated) != 0 {
			t.Fatalf("disabling ActivateOnMove before commit unexpectedly activated: %v", activated)
		}
		activateOnMove.Set(true)
		hc.Frame()

		// 7. White-box direct checks for resolvePendingRovingActivateTarget all 4 early-return branches
		// and Stage 3 inactive/hidden/revoked early returns.
		tree := hc.win.pipeline.tree
		t2Node := tree.arena.resolve(ref2.NodeID())
		gNode := rovingDirectOwner(t2Node)
		if gNode == nil {
			t.Fatal("rovingDirectOwner(t2) returned nil")
		}
		if resolvePendingRovingActivateTarget(nil, gNode.id, t2Node.id) != nil {
			t.Fatal("nil tree must return nil")
		}
		if resolvePendingRovingActivateTarget(tree, 0, t2Node.id) != nil {
			t.Fatal("invalid groupID must return nil")
		}
		if resolvePendingRovingActivateTarget(tree, t2Node.id, t2Node.id) != nil {
			t.Fatal("non-roving groupID must return nil")
		}
		if resolvePendingRovingActivateTarget(tree, gNode.id, subRef.NodeID()) != nil {
			t.Fatal("subgroup target owned by inner group must return nil")
		}
		blockTarget.Set(true)
		hc.Frame()
		if resolvePendingRovingActivateTarget(tree, gNode.id, ref2.NodeID()) != nil {
			t.Fatal("blocked target must return nil")
		}
		blockTarget.Set(false)
		hc.Frame()

		// Stage 3 early returns:
		// (a) expectedGen mismatch, (b) hidden window, (c) pre-dismiss target becomes ineligible
		// between Stage 2 and Stage 3, (d) post-dismiss target becomes ineligible inside non-trigger OnDismiss.
		hc.win.requestFocusRef(ref2)
		hc.Frame()
		curSeq := hc.win.focus.pendingSeq
		curGen := hc.win.focus.pendingRovingActivate.gen
		hc.win.runPendingRovingActivate(gNode.id, ref2.NodeID(), curSeq, curGen+99)
		hc.win.hide()
		hc.win.runPendingRovingActivate(gNode.id, ref2.NodeID(), curSeq, hc.win.focus.pendingRovingActivate.gen)
		hc.win.show()

		// (c) Target becomes activation-blocked before Stage 3 runs (first resolvePendingRovingActivateTarget == nil).
		activated = nil
		curSeq = hc.win.focus.pendingSeq
		curGen = hc.win.focus.pendingRovingActivate.gen
		t2Node.flags |= flagBlockActivation
		hc.win.runPendingRovingActivate(gNode.id, ref2.NodeID(), curSeq, curGen)
		t2Node.flags &^= flagBlockActivation
		if len(activated) != 0 {
			t.Fatalf("Stage 3 pre-dismiss blocked target unexpectedly activated: %v", activated)
		}

		// (d) Non-trigger overlay (suppress == false) disables ActivateOnMove / blocks target inside OnDismiss,
		// hitting the post-dismiss resolvePendingRovingActivateTarget == nil guard.
		showNonTrig := NewState(true)
		var nonTrigActivated []string
		ntRef1, ntRef2 := NewRef(), NewRef()
		var hcNT *headlessCore
		hcNT = newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				var ovContent func(*Cx) Element
				if showNonTrig.Get(cx) {
					ovContent = func(*Cx) Element { return Div().ID("nt-pop").Style(NewStyle().Width(30).Height(20).Build()) }
				}
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActivateOnMove: true},
						Row(
							Div().ID("nt1").Ref(ntRef1).Focusable(true).Style(NewStyle().Width(30).Height(24).Build()).
								OnClick(func(*Cx) { nonTrigActivated = append(nonTrigActivated, "nt1") }),
							Div().ID("nt2").Ref(ntRef2).Focusable(true).Style(NewStyle().Width(30).Height(24).Build()).
								OnClick(func(*Cx) { nonTrigActivated = append(nonTrigActivated, "nt2") }),
						),
					),
					Overlay(OverlaySpec{
						Position:              &Point{X: 120, Y: 60},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							showNonTrig.Set(false)
							// White-box mutation exercising core/roving.go:458 post-dismiss synchronous
							// resolvePendingRovingActivateTarget re-check guard under suppress==false.
							if n := hcNT.win.pipeline.tree.arena.resolve(ntRef2.NodeID()); n != nil {
								n.flags |= flagBlockActivation
							}
						},
						Content: ovContent,
					}),
				)
			}),
		})
		defer hcNT.Close()
		hcNT.win.requestFocusRef(ntRef1)
		hcNT.Frame()
		sendKeyAndSettle(hcNT, KeyEvent{Key: KeyRight})
		if len(nonTrigActivated) != 0 {
			t.Fatalf("post-dismiss blocked target must not activate: %v", nonTrigActivated)
		}

		// (e) Public API blocking inside non-trigger OnDismiss (Focus / Blur / hide):
		// each cancels Stage 3 activation via pendingSeq/gen/dispatchRevoked without white-box mutation.
		for _, mode := range []string{"focus", "blur", "hide"} {
			pubOpen := NewState(true)
			var pubActs []string
			pRef1, pRef2, pRef3 := NewRef(), NewRef(), NewRef()
			var hcPub *headlessCore
			hcPub = newTestHeadless(t, corebridge.HeadlessConfig{
				Width:  220,
				Height: 120,
				Root: Func(func(cx *Cx) Element {
					var ovContent func(*Cx) Element
					if pubOpen.Get(cx) {
						ovContent = func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) }
					}
					return Column(
						RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActivateOnMove: true},
							Row(
								Div().Ref(pRef1).Focusable(true).Style(NewStyle().Width(30).Height(24).Build()).OnClick(func(*Cx) { pubActs = append(pubActs, "p1") }),
								Div().Ref(pRef2).Focusable(true).Style(NewStyle().Width(30).Height(24).Build()).OnClick(func(*Cx) { pubActs = append(pubActs, "p2") }),
								Div().Ref(pRef3).Focusable(true).Style(NewStyle().Width(30).Height(24).Build()).OnClick(func(*Cx) { pubActs = append(pubActs, "p3") }),
							),
						),
						Overlay(OverlaySpec{
							Position:              &Point{X: 120, Y: 60},
							DismissOnOutsideClick: true,
							OnDismiss: func(dcx *Cx) {
								pubOpen.Set(false)
								switch mode {
								case "focus":
									pRef3.Focus(dcx)
								case "blur":
									dcx.Blur()
								case "hide":
									hcPub.win.hide()
								}
							},
							Content: ovContent,
						}),
					)
				}),
			})
			hcPub.win.requestFocusRef(pRef1)
			hcPub.Frame()
			sendKeyAndSettle(hcPub, KeyEvent{Key: KeyRight})
			if len(pubActs) != 0 {
				t.Fatalf("public API OnDismiss(%s) failed to cancel ActivateOnMove: %v", mode, pubActs)
			}
			hcPub.Close()
		}

		// Exercise popDismissBlock & popDismissDisable flags cleanly on trigger overlay too.
		popDismissBlock = true
		popDismissDisable = true
		showPop.Set(true)
		hc.win.requestFocusRef(ref1)
		hc.Frame()
		sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
		popDismissBlock = false
		popDismissDisable = false
		blockTarget.Set(false)
		activateOnMove.Set(true)
		showPop.Set(false)
		hc.Frame()

		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after ActivateOnMove tests failed: %v", err)
		}
	})

	t.Run("RovingActive_scoping_flattening_and_encapsulation", func(t *testing.T) {
		t.Parallel()

		// 1. Outer RovingActive(Inner) must NOT prevent same-axis flattening of Inner.
		btn0, btn1, btn2, btn3 := NewRef(), NewRef(), NewRef(), NewRef()
		hcOuterWrap := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 80,
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				Row(
					rovingBtn(btn0, "b0"),
					RovingActive(RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						Row(rovingBtn(btn1, "b1"), rovingBtn(btn2, "b2")),
					)),
					rovingBtn(btn3, "b3"),
				),
			),
		})
		defer hcOuterWrap.Close()
		stopsOuterWrap := collectAllTabStops(hcOuterWrap.win.pipeline.tree, hcOuterWrap.win.pipeline.tree.rootNode(), nil)
		if len(stopsOuterWrap) != 1 || stopsOuterWrap[0] != btn1.NodeID() {
			t.Fatalf("outer RovingActive(Inner) initial stop = %v, want [b1=%d]", stopsOuterWrap, btn1.NodeID())
		}
		hcOuterWrap.win.requestFocusRef(btn1)
		hcOuterWrap.Frame()
		sendKeyAndSettle(hcOuterWrap, KeyEvent{Key: KeyRight})
		if got := hcOuterWrap.win.focus.nodeID; got != btn2.NodeID() {
			t.Fatalf("RovingActive(Inner) Right from b1 = %d, want b2=%d", got, btn2.NodeID())
		}
		sendKeyAndSettle(hcOuterWrap, KeyEvent{Key: KeyRight})
		if got := hcOuterWrap.win.focus.nodeID; got != btn3.NodeID() {
			t.Fatalf("RovingActive(Inner) Right from b2 failed to traverse out of flattened Inner: got %d, want b3=%d", got, btn3.NodeID())
		}
		sendKeyAndSettle(hcOuterWrap, KeyEvent{Key: KeyLeft})
		sendKeyAndSettle(hcOuterWrap, KeyEvent{Key: KeyLeft})
		sendKeyAndSettle(hcOuterWrap, KeyEvent{Key: KeyLeft})
		if got := hcOuterWrap.win.focus.nodeID; got != btn0.NodeID() {
			t.Fatalf("RovingActive(Inner) Left back to b0 = %d, want b0=%d", got, btn0.NodeID())
		}

		// 2. Deep orthogonal subgroup's internal RovingActive(btn4) must NOT bubble up to activate outer same-axis Inner.
		dBtn0, dBtn1, dBtn4a, dBtn4b, dBtn3 := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hcDeep := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 100,
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				Row(
					rovingBtn(dBtn0, "db0"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						Row(
							rovingBtn(dBtn1, "db1"),
							RovingGroup(RovingOptions{Orientation: RovingVertical},
								Column(rovingBtn(dBtn4a, "db4a"), RovingActive(rovingBtn(dBtn4b, "db4b"))),
							),
						),
					),
					rovingBtn(dBtn3, "db3"),
				),
			),
		})
		defer hcDeep.Close()
		hcDeep.win.requestFocusRef(dBtn1)
		hcDeep.Frame()
		sendKeyAndSettle(hcDeep, KeyEvent{Key: KeyRight})
		if got := hcDeep.win.focus.nodeID; got != dBtn4b.NodeID() {
			t.Fatalf("deep orthogonal subgroup entry = %d, want db4b=%d", got, dBtn4b.NodeID())
		}
		sendKeyAndSettle(hcDeep, KeyEvent{Key: KeyRight})
		if got := hcDeep.win.focus.nodeID; got != dBtn3.NodeID() {
			t.Fatalf("deep orthogonal RovingActive leaked and trapped same-axis Inner: got %d, want db3=%d", got, dBtn3.NodeID())
		}

		// 3. Disabled / focus-excluded descendants (direct or wrapper-nested) under RovingActive must NOT activate same-axis Inner.
		iBtn0, iBtn1, iBtn2 := NewRef(), NewRef(), NewRef()
		hcInert := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 80,
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				Row(
					rovingBtn(iBtn0, "ib0"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						Row(
							RovingActive(Div().ID("dis").Focusable(true).Disabled(true).Style(NewStyle().Width(20).Height(20).Build())),
							RovingActive(Div().ID("exc").Focusable(true).ExcludeFocus(true).Style(NewStyle().Width(20).Height(20).Build())),
							RovingActive(Row(Div().ID("dis2").Focusable(true).Disabled(true).Style(NewStyle().Width(20).Height(20).Build()))),
							rovingBtn(iBtn1, "ib1"),
						),
					),
					rovingBtn(iBtn2, "ib2"),
				),
			),
		})
		defer hcInert.Close()
		stopsInert := collectAllTabStops(hcInert.win.pipeline.tree, hcInert.win.pipeline.tree.rootNode(), nil)
		if len(stopsInert) != 1 || stopsInert[0] != iBtn0.NodeID() {
			t.Fatalf("inert RovingActive initial stop = %v, want [ib0=%d]", stopsInert, iBtn0.NodeID())
		}
		hcInert.win.requestFocusRef(iBtn1)
		hcInert.Frame()
		sendKeyAndSettle(hcInert, KeyEvent{Key: KeyRight})
		if got := hcInert.win.focus.nodeID; got != iBtn2.NodeID() {
			t.Fatalf("inert RovingActive activated same-axis Inner and blocked Right to ib2: got %d, want ib2=%d", got, iBtn2.NodeID())
		}
		sendKeyAndSettle(hcInert, KeyEvent{Key: KeyLeft})
		sendKeyAndSettle(hcInert, KeyEvent{Key: KeyLeft})
		if got := hcInert.win.focus.nodeID; got != iBtn0.NodeID() {
			t.Fatalf("inert RovingActive Left to ib0 = %d, want ib0=%d", got, iBtn0.NodeID())
		}

		// 4. Same-axis Inner with a live descendant inside RovingActive(Row(liveBtn)) stays an independent active subgroup.
		oBtn0, oBtn1, oLive, oOuterA := NewRef(), NewRef(), NewRef(), NewRef()
		hcOwn := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 80,
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				Row(
					rovingBtn(oBtn0, "ob0"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						Row(
							rovingBtn(oBtn1, "ob1"),
							RovingActive(Row(rovingBtn(oLive, "olive"))),
						),
					),
					RovingActive(rovingBtn(oOuterA, "oa")),
				),
			),
		})
		defer hcOwn.Close()
		stopsOwn := collectAllTabStops(hcOwn.win.pipeline.tree, hcOwn.win.pipeline.tree.rootNode(), nil)
		if len(stopsOwn) != 1 || stopsOwn[0] != oOuterA.NodeID() {
			t.Fatalf("own live RovingActive subgroup leaked outer stop = %v, want [oa=%d]", stopsOwn, oOuterA.NodeID())
		}
		hcOwn.win.requestFocusRef(oLive)
		hcOwn.Frame()
		sendKeyAndSettle(hcOwn, KeyEvent{Key: KeyLeft})
		if got := hcOwn.win.focus.nodeID; got != oBtn1.NodeID() {
			t.Fatalf("independent subgroup Left from olive = %d, want ob1=%d", got, oBtn1.NodeID())
		}
		// Default RovingWrap wraps inside the independent subgroup back to olive instead of escaping to ob0.
		sendKeyAndSettle(hcOwn, KeyEvent{Key: KeyLeft})
		if got := hcOwn.win.focus.nodeID; got != oLive.NodeID() {
			t.Fatalf("independent subgroup escaped into outer group instead of wrapping internally: got %d, want olive=%d", got, oLive.NodeID())
		}
	})
}
