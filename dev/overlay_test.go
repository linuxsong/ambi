package dev_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestOverlayBlackBoxGeometryCutoffAndReject(t *testing.T) {
	t.Parallel()

	t.Run("anchor_ref_hit_test_and_spatial_cutoff", func(t *testing.T) {
		t.Parallel()
		btnRef := core.NewRef()
		bgClicks := 0
		panelClicks := 0
		h := dev.NewHeadless(
			core.Div().Style(core.NewStyle().Width(200).Height(200).Build()).OnClick(func(*core.Cx) {
				bgClicks++
			}).Children(
				core.Div().Ref(btnRef).Style(core.NewStyle().Width(80).Height(24).Build()).ID("trigger"),
				core.Overlay(core.OverlaySpec{
					AnchorRef: btnRef,
					Placement: core.OverlayBelow,
					Gap:       4,
					Content: func(*core.Cx) core.Element {
						return core.Div().Style(core.NewStyle().Width(100).Height(40).Build()).
							Focusable(true).
							OnClick(func(*core.Cx) { panelClicks++ }).
							ID("menu-panel")
					},
				}),
			),
			dev.WithSize(400, 300),
		)
		defer h.Close()

		panel, err := dev.Inspect(h, "menu-panel")
		if err != nil {
			t.Fatalf("Inspect(menu-panel): %v", err)
		}
		if panel.Bounds.X != 0 || panel.Bounds.Y != 28 {
			t.Fatalf("panel bounds = %+v, want (0,28)", panel.Bounds)
		}
		hitID, ok := h.HitTest(core.Point{X: 20, Y: 40})
		if !ok || hitID != panel.NodeID {
			t.Fatalf("HitTest = (%d,%v), want (%d,true)", hitID, ok, panel.NodeID)
		}
		h.ClickAt(core.Point{X: 20, Y: 40})
		if panelClicks != 1 || bgClicks != 0 {
			t.Fatalf("panelClicks=%d bgClicks=%d, want 1 and 0", panelClicks, bgClicks)
		}
		if got := h.FocusOrder(); len(got) != 1 || got[0] != panel.NodeID {
			t.Fatalf("FocusOrder = %v, want [%d]", got, panel.NodeID)
		}
	})

	t.Run("deferred_fields_rejected_fail_closed", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Overlay(core.OverlaySpec{
				SurfacePolicy: core.OverlayNativeIfAvailable,
				Content: func(*core.Cx) core.Element {
					return core.Div().Style(core.NewStyle().Width(40).Height(20).Build()).ID("must-not-exist")
				},
			}),
			dev.WithSize(200, 120),
		)
		defer h.Close()
		if _, err := dev.Inspect(h, "must-not-exist"); err == nil {
			t.Fatal("rejected overlay must not expose content node")
		}
		if len(h.Errors()) == 0 {
			t.Fatal("expected diagnostic error for rejected native surface policy overlay")
		}
	})
}

func TestOverlayBlackBoxInteractWorkflowAndLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("anchored_menu_focus_tab_order_trigger_suppress_outside_consume_and_escape_lifo", func(t *testing.T) {
		t.Parallel()
		app := core.NewApp()
		globalEsc := core.NewAction("dev.overlay.global_escape", core.Interact)
		globalEscHits := 0
		app.RegisterActions(globalEsc)
		app.On(globalEsc.Handle(func(*core.Cx) error {
			globalEscHits++
			return nil
		}))
		_ = app.BindKeys(core.Keystroke{Key: core.KeyEscape}.Bind(globalEsc))

		menuOpen := core.NewState(false)
		subOpen := core.NewState(false)
		consumeOutside := core.NewState(false)
		trigRef, afterRef, item1Ref, subTrigRef, subItemRef := core.NewRef(), core.NewRef(), core.NewRef(), core.NewRef(), core.NewRef()
		trigClicks := 0
		bgClicks := 0

		root := core.Func(func(cx *core.Cx) core.Element {
			isMenu := menuOpen.Get(cx)
			isSub := subOpen.Get(cx)
			consume := consumeOutside.Get(cx)

			var subOv core.Element
			if isMenu && isSub {
				subOv = core.Overlay(core.OverlaySpec{
					AnchorRef:             subTrigRef,
					TriggerRef:            subTrigRef,
					Placement:             core.OverlayBeside,
					Gap:                   4,
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   consume,
					DismissOnEscape:       true,
					FocusOnOpen:           true,
					RestoreFocus:          true,
					OnDismiss:             func(*core.Cx) { subOpen.Set(false) },
					Content: func(*core.Cx) core.Element {
						return core.Div().Ref(subItemRef).Focusable(true).ID("sub-item").
							Style(core.NewStyle().Width(80).Height(28).Build())
					},
				})
			}

			var menuOv core.Element
			if isMenu {
				menuOv = core.Overlay(core.OverlaySpec{
					AnchorRef:             trigRef,
					TriggerRef:            trigRef,
					Placement:             core.OverlayBelow,
					Gap:                   4,
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   consume,
					DismissOnEscape:       true,
					FocusOnOpen:           true,
					RestoreFocus:          true,
					OnDismiss:             func(*core.Cx) { menuOpen.Set(false) },
					Content: func(*core.Cx) core.Element {
						return core.Column(
							core.Div().Ref(item1Ref).Focusable(true).ID("menu-item-1").
								Style(core.NewStyle().Width(90).Height(28).Build()),
							core.Div().Ref(subTrigRef).Focusable(true).ID("menu-sub-trigger").
								Style(core.NewStyle().Width(90).Height(28).Build()).
								OnClick(func(*core.Cx) { subOpen.Set(true) }),
							subOv,
						)
					},
				})
			}

			return core.Div().Style(core.NewStyle().Width(480).Height(320).Build()).Children(
				core.Div().Ref(trigRef).Focusable(true).ID("menu-trigger").
					Style(core.NewStyle().Absolute().Left(10).Top(10).Width(90).Height(28).Build()).
					OnClick(func(*core.Cx) {
						trigClicks++
						menuOpen.Set(true)
					}),
				core.Div().Ref(afterRef).Focusable(true).ID("after-button").
					Style(core.NewStyle().Absolute().Left(260).Top(10).Width(90).Height(28).Build()).
					OnClick(func(*core.Cx) { bgClicks++ }),
				menuOv,
			)
		})

		h := dev.NewHeadlessApp(app, dev.WithRoot(root), dev.WithSize(480, 320))
		defer h.Close()

		// 1. Click trigger to open menu -> FocusOnOpen selects item1 with pointer modality (focusVisible=false).
		if err := h.Click("menu-trigger"); err != nil {
			t.Fatalf("Click(menu-trigger): %v", err)
		}
		if !menuOpen.Peek() || trigClicks != 1 {
			t.Fatalf("menuOpen=%v trigClicks=%d, want true and 1", menuOpen.Peek(), trigClicks)
		}
		if h.FocusedNode() != item1Ref.NodeID() || h.FocusVisible() {
			t.Fatalf("FocusOnOpen via click = (%d, vis=%v), want (%d, false)", h.FocusedNode(), h.FocusVisible(), item1Ref.NodeID())
		}

		// 2. Semantic Tab order inserts menu items right after trigger, before after-button.
		wantOrder := []core.NodeID{trigRef.NodeID(), item1Ref.NodeID(), subTrigRef.NodeID(), afterRef.NodeID()}
		if got := h.FocusOrder(); !slices.Equal(got, wantOrder) {
			t.Fatalf("FocusOrder = %v, want %v", got, wantOrder)
		}

		// 3. Clicking trigger while open dismisses menu and suppresses trigger reopen click.
		if err := h.Click("menu-trigger"); err != nil {
			t.Fatalf("Click(menu-trigger) to dismiss: %v", err)
		}
		if menuOpen.Peek() || trigClicks != 1 {
			t.Fatalf("trigger click while open: menuOpen=%v trigClicks=%d, want false and 1", menuOpen.Peek(), trigClicks)
		}

		// 4. Open menu + submenu via keyboard -> FocusOnOpen uses keyboard modality (focusVisible=true),
		// then Escape LIFO closes submenu first (restoring subTrig), then menu (restoring trigger),
		// and Repeat Escape stays blocked from global L4 action.
		h.Focus(trigRef.NodeID())
		h.Settle()
		h.Press(core.KeyEnter)
		if !menuOpen.Peek() || h.FocusedNode() != item1Ref.NodeID() || !h.FocusVisible() {
			t.Fatalf("keyboard open menu = (open=%v focus=%d vis=%v)", menuOpen.Peek(), h.FocusedNode(), h.FocusVisible())
		}
		h.Press(core.KeyTab)
		h.Press(core.KeyEnter)
		if !subOpen.Peek() || h.FocusedNode() != subItemRef.NodeID() || !h.FocusVisible() {
			t.Fatalf("keyboard open submenu = (open=%v focus=%d vis=%v)", subOpen.Peek(), h.FocusedNode(), h.FocusVisible())
		}
		// Escape 1: closes submenu, restores focus to subTrigRef.
		h.Press(core.KeyEscape)
		if subOpen.Peek() || !menuOpen.Peek() || h.FocusedNode() != subTrigRef.NodeID() {
			t.Fatalf("1st Escape: sub=%v menu=%v focus=%d want false/true/%d", subOpen.Peek(), menuOpen.Peek(), h.FocusedNode(), subTrigRef.NodeID())
		}
		// Escape 2: closes menu, restores focus to trigRef.
		h.Press(core.KeyEscape)
		if menuOpen.Peek() || h.FocusedNode() != trigRef.NodeID() {
			t.Fatalf("2nd Escape: menu=%v focus=%d want false/%d", menuOpen.Peek(), h.FocusedNode(), trigRef.NodeID())
		}
		// Repeat Escape after commit must NOT leak to global L4 binding.
		h.SendKey(core.KeyEvent{Key: core.KeyEscape, Repeat: true})
		h.Settle()
		if globalEscHits != 0 {
			t.Fatalf("Escape Repeat leaked to L4 binding: %d", globalEscHits)
		}

		// 5. ConsumeOutsideClick blocks background click and restores focus; SetWindowActive(false) dismisses too.
		consumeOutside.Set(true)
		menuOpen.Set(true)
		h.Settle()
		if err := h.Click("after-button"); err != nil {
			t.Fatalf("Click(after-button): %v", err)
		}
		if menuOpen.Peek() || bgClicks != 0 || h.FocusedNode() != trigRef.NodeID() {
			t.Fatalf("ConsumeOutsideClick: menu=%v bgClicks=%d focus=%d, want false/0/%d", menuOpen.Peek(), bgClicks, h.FocusedNode(), trigRef.NodeID())
		}

		menuOpen.Set(true)
		h.Settle()
		h.SetWindowActive(false)
		h.Settle()
		if menuOpen.Peek() || h.FocusedNode() != trigRef.NodeID() {
			t.Fatalf("SetWindowActive(false): menu=%v focus=%d, want false/%d", menuOpen.Peek(), h.FocusedNode(), trigRef.NodeID())
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("cross_layer_restore_focus_inheritance_and_pointer_leave_liveness", func(t *testing.T) {
		t.Parallel()
		openOuter := core.NewState(false)
		openInner := core.NewState(false)
		mainBtnRef, outerItemRef, innerItemRef := core.NewRef(), core.NewRef(), core.NewRef()
		leftCount := 0

		root := core.Func(func(cx *core.Cx) core.Element {
			var ovOuter core.Element
			if openOuter.Get(cx) {
				var ovInner core.Element
				if openInner.Get(cx) {
					ovInner = core.Overlay(core.OverlaySpec{
						AnchorRef:       outerItemRef,
						TriggerRef:      outerItemRef,
						Placement:       core.OverlayBeside,
						DismissOnEscape: true,
						FocusOnOpen:     true,
						RestoreFocus:    true,
						OnDismiss: func(*core.Cx) {
							openInner.Set(false)
							openOuter.Set(false)
						},
						Content: func(*core.Cx) core.Element {
							return core.Div().Ref(innerItemRef).Focusable(true).ID("inner-item").
								Style(core.NewStyle().Width(80).Height(28).Build()).
								OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
									if ev.Phase == core.PointerLeave {
										leftCount++
									}
									return false
								})
						},
					})
				}
				ovOuter = core.Overlay(core.OverlaySpec{
					AnchorRef:    mainBtnRef,
					Placement:    core.OverlayBelow,
					FocusOnOpen:  true,
					RestoreFocus: false,
					Content: func(*core.Cx) core.Element {
						return core.Column(
							core.Div().Ref(outerItemRef).Focusable(true).ID("outer-item").
								Style(core.NewStyle().Width(80).Height(28).Build()),
							ovInner,
						)
					},
				})
			}
			return core.Column(
				core.Div().Ref(mainBtnRef).Focusable(true).ID("main-btn").
					Style(core.NewStyle().Width(90).Height(28).Build()),
				ovOuter,
			)
		})

		h := dev.NewHeadless(root, dev.WithSize(400, 300))
		defer h.Close()

		h.Focus(mainBtnRef.NodeID())
		h.Settle()
		openOuter.Set(true)
		h.Settle()
		openInner.Set(true)
		h.Settle()
		if err := h.Hover("inner-item"); err != nil {
			t.Fatalf("Hover(inner-item): %v", err)
		}
		// Escape closes both inner and outer at once: inner inherits mainBtnRef across outer (WO10-P1),
		// and hovered inner-item cleanly receives offline PointerLeave on unmount (WO1-A1).
		h.Press(core.KeyEscape)
		if openOuter.Peek() || openInner.Peek() {
			t.Fatal("both overlays should be closed")
		}
		if h.FocusedNode() != mainBtnRef.NodeID() {
			t.Fatalf("cross-layer restore = %d, want mainBtn %d", h.FocusedNode(), mainBtnRef.NodeID())
		}
		if leftCount != 1 {
			t.Fatalf("hovered overlay item offline PointerLeave count = %d, want 1", leftCount)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})
}
