package core

import (
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

func countScrimQuads(sc *scene.Scene, vp Rect, scrimCol scene.Color) (count int, indices []int) {
	vpRect := toSceneRect(vp)
	for i, q := range sc.Quads {
		if q.Bounds == vpRect && q.Fill == scrimCol && q.BorderWidth == 0 {
			count++
			indices = append(indices, i)
		}
	}
	return count, indices
}

func dispatchUnflushedKey(w *Window, ev KeyEvent) {
	r := &w.input
	r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	defer r.leaveInputDispatch()
	w.dispatchKeyEvent(ev)
}

func dispatchUnflushedPointerClick(w *Window, pt Point) {
	r := &w.input
	r.enterInputDispatch(MousePointerID, PointerMouse, PointerDown, PointerButtonPrimary)
	r.dispatchPointerDown(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
	r.leaveInputDispatch()

	r.enterInputDispatch(MousePointerID, PointerMouse, PointerUp, PointerButtonPrimary)
	r.handleUp(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
	r.leaveInputDispatch()
}

func TestOverlayModalSpecOrderCenterAndSingleScrim(t *testing.T) {
	t.Parallel()

	t.Run("spec_modal_scrim_and_consume_exempt", func(t *testing.T) {
		t.Parallel()
		tick := NewState(0)
		// Scrim without Modal fails closed and deduplicates diagnostics across frames.
		hcScrim := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Overlay(OverlaySpec{
					Scrim: true,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build())
					},
				})
			}),
		})
		assertNoVerifyErr(t, hcScrim)
		if len(hcScrim.Errors()) != 1 || !errors.Is(hcScrim.Errors()[0], errOverlayScrimRequiresModal) {
			t.Fatalf("scrim without modal errors = %v, want 1 errOverlayScrimRequiresModal", hcScrim.Errors())
		}
		tick.Set(1)
		hcScrim.Frame()
		assertNoVerifyErr(t, hcScrim)
		if len(hcScrim.Errors()) != 1 {
			t.Fatalf("expected deduplicated scrim error count 1, got %d", len(hcScrim.Errors()))
		}

		// Modal + ConsumeOutsideClick + OnDismiss==nil activates cleanly (exempt from missing OnDismiss).
		hcExempt := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Modal:               true,
				ConsumeOutsideClick: true,
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(60).Height(30).Build()).ID("modal-exempt")
				},
			}),
		})
		assertNoVerifyErr(t, hcExempt)
		if len(hcExempt.Errors()) != 0 {
			t.Fatalf("Modal+ConsumeOutsideClick+nil OnDismiss errors = %v, want none", hcExempt.Errors())
		}
		if !hcExempt.ModalActive() {
			t.Fatal("ModalActive() must be true for Modal+ConsumeOutsideClick")
		}
		if _, err := hcExempt.Inspect("modal-exempt"); err != nil {
			t.Fatalf("Inspect(modal-exempt): %v", err)
		}
	})

	t.Run("six_order_open_seq_viewport_center_and_explicit_anchor", func(t *testing.T) {
		t.Parallel()
		openA := NewState(false)
		openB := NewState(true)
		anchorRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				a := openA.Get(cx)
				b := openB.Get(cx)
				var ovA, ovB Element
				if a {
					ovA = Overlay(OverlaySpec{
						Modal: true,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("modal-a")
						},
					})
				}
				if b {
					ovB = Overlay(OverlaySpec{
						Modal:     true,
						AnchorRef: anchorRef,
						Placement: OverlayBelow,
						Gap:       6,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(40).Build()).ID("modal-b")
						},
					})
				}
				return Column(
					Div().Ref(anchorRef).Style(NewStyle().Width(80).Height(20).Build()),
					ovA,
					ovB,
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		infoB, err := hc.Inspect("modal-b")
		if err != nil {
			t.Fatalf("Inspect(modal-b): %v", err)
		}
		// Explicit AnchorRef modal is placed below anchor (0,20+6=26), not centered.
		if infoB.Bounds.X != 0 || infoB.Bounds.Y != 26 {
			t.Fatalf("anchored modal-b bounds = %+v, want (0,26)", infoB.Bounds)
		}
		// Now open A (declared before B) on frame 2 -> A.openSeq > B.openSeq -> A wins top rank and centers at (150, 120).
		openA.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		infoA, err := hc.Inspect("modal-a")
		if err != nil {
			t.Fatalf("Inspect(modal-a): %v", err)
		}
		if infoA.Bounds.X != 150 || infoA.Bounds.Y != 120 {
			t.Fatalf("centered modal-a bounds = %+v, want (150,120)", infoA.Bounds)
		}
		tree := hc.win.pipeline.tree
		if len(tree.overlays) != 2 {
			t.Fatalf("overlays len = %d, want 2", len(tree.overlays))
		}
		ovTop := tree.arena.resolve(tree.overlays[1])
		ovBot := tree.arena.resolve(tree.overlays[0])
		if ovTop.id != tree.activeModalID {
			t.Fatalf("top overlay %d != activeModalID %d", ovTop.id, tree.activeModalID)
		}
		if ovTop.overlayCold().openSeq <= ovBot.overlayCold().openSeq {
			t.Fatalf("expected top openSeq > bottom openSeq: %d vs %d", ovTop.overlayCold().openSeq, ovBot.overlayCold().openSeq)
		}
	})

	t.Run("single_scrim_quad_prev_scrim_host_and_theme_switch", func(t *testing.T) {
		t.Parallel()
		topOpen := NewState(true)
		topScrim := NewState(true)
		botScrim := NewState(true)
		app := NewApp()
		vp := Rect{Width: 400, Height: 300}
		panelStyleA := NewStyle().Width(120).Height(80).Background(RGB(0x112233)).Build()
		panelStyleB := NewStyle().Width(100).Height(60).Background(RGB(0x445566)).Build()

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  vp.Width,
			Height: vp.Height,
			Root: Func(func(cx *Cx) Element {
				tOpen := topOpen.Get(cx)
				tScrim := topScrim.Get(cx)
				bScrim := botScrim.Get(cx)
				var topEl Element
				if tOpen {
					topEl = Overlay(OverlaySpec{
						Modal: true,
						Scrim: tScrim,
						Content: func(*Cx) Element {
							return Div().Style(panelStyleB).ID("scrim-top")
						},
					})
				}
				return Column(
					Overlay(OverlaySpec{
						Modal: true,
						Scrim: bScrim,
						Content: func(*Cx) Element {
							return Div().Style(panelStyleA).ID("scrim-bot")
						},
					}),
					topEl,
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		sc := hc.win.pipeline.render.presentedScene()
		lightScrim := toSceneColor(app.Theme().Scrim.Resolve(app.Theme()))
		cnt, idxs := countScrimQuads(sc, vp, lightScrim)
		if cnt != 1 {
			t.Fatalf("scrim quad count with 2 scrim modals = %d, want 1", cnt)
		}
		// Verify scrim quad appears AFTER bottom modal quad and BEFORE top modal quad.
		botFill := toSceneColor(RGB(0x112233).Resolve(app.Theme()))
		topFill := toSceneColor(RGB(0x445566).Resolve(app.Theme()))
		botIdx, topIdx := -1, -1
		for i, q := range sc.Quads {
			if q.Fill == botFill {
				botIdx = i
			}
			if q.Fill == topFill {
				topIdx = i
			}
		}
		if !(botIdx >= 0 && botIdx < idxs[0] && idxs[0] < topIdx) {
			t.Fatalf("scrim z-order mismatch: botIdx=%d scrimIdx=%d topIdx=%d", botIdx, idxs[0], topIdx)
		}

		// Disable Scrim on top modal (same overlay order!) -> prevScrimHost changes -> repaint moves scrim below bot modal.
		paintsBefore := hc.Counters().Paints
		topScrim.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if hc.Counters().Paints != paintsBefore+1 {
			t.Fatalf("expected repaint when top modal scrim toggled off: paints %d -> %d", paintsBefore, hc.Counters().Paints)
		}
		sc2 := hc.win.pipeline.render.presentedScene()
		cnt2, idxs2 := countScrimQuads(sc2, vp, lightScrim)
		if cnt2 != 1 {
			t.Fatalf("scrim quad count after top scrim off = %d, want 1", cnt2)
		}
		botIdx2 := -1
		for i, q := range sc2.Quads {
			if q.Fill == botFill {
				botIdx2 = i
			}
		}
		if !(idxs2[0] < botIdx2) {
			t.Fatalf("expected single scrim now below bot modal: scrimIdx=%d botIdx=%d", idxs2[0], botIdx2)
		}

		// Unmount top modal while botScrim stays true; toggle theme Scrim color -> repaint + Oracle clean.
		topOpen.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		customTheme := *LightTheme()
		customTheme.Scrim = RGBA(0x123456, 0.5)
		paintsBefore = hc.Counters().Paints
		app.SetTheme(&customTheme)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if hc.Counters().Paints != paintsBefore+1 {
			t.Fatalf("expected repaint on Theme.Scrim change")
		}
		customCol := toSceneColor(customTheme.Scrim.Resolve(&customTheme))
		if cnt3, _ := countScrimQuads(hc.win.pipeline.render.presentedScene(), vp, customCol); cnt3 != 1 {
			t.Fatalf("scrim quad count after theme switch = %d, want 1", cnt3)
		}
	})
}

func TestOverlayModalBlockingQ3AAndFollowup103(t *testing.T) {
	t.Parallel()

	t.Run("background_pointer_hover_drag_context_key_blocked_and_window_deactivate_keeps_modal", func(t *testing.T) {
		t.Parallel()
		bgClicks, bgDrags, bgMenus, bgKeys, bgDismiss := 0, 0, 0, 0, 0
		modalDismiss := 0
		bgRef := NewRef()
		modalRef := NewRef()

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
				Div().Ref(bgRef).Focusable(true).ID("bg").
					Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(40).Background(RGB(0x222222)).
						Hover(NewStyle().Background(RGB(0x333333)).Build()).Build()).
					OnClick(func(*Cx) { bgClicks++ }).
					OnDrag(func(*Cx, DragEvent) { bgDrags++ }).
					OnContextMenu(func(*Cx, ContextMenuEvent) bool { bgMenus++; return true }).
					OnKeyDown(func(*Cx, KeyEvent) bool { bgKeys++; return true }),
				Overlay(OverlaySpec{
					Position:              &Point{X: 10, Y: 70},
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { bgDismiss++ },
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(30).Build()).ID("lower-non-modal")
					},
				}),
				Overlay(OverlaySpec{
					Modal:                 true,
					Scrim:                 true,
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { modalDismiss++ },
					Content: func(*Cx) Element {
						return Div().Ref(modalRef).Focusable(true).Style(NewStyle().Width(100).Height(60).Build()).ID("top-modal")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		w := hc.win

		// Pointer hover/click/drag/right-click over background area are blocked; right-click scrim consumes outside without triggering bg context menu.
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 25}})
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 30, Y: 25}})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 50, Y: 25}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 25}})
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 30, Y: 25}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 30, Y: 25}})
		w.sendKey(KeyEvent{Key: KeyEnter})
		hc.Settle()

		if bgClicks != 0 || bgDrags != 0 || bgMenus != 0 || bgKeys != 0 {
			t.Fatalf("background received events through modal: clicks=%d drags=%d menus=%d keys=%d", bgClicks, bgDrags, bgMenus, bgKeys)
		}
		if bgDismiss != 0 {
			t.Fatalf("underlying non-modal overlay dismissed while modal active: %d", bgDismiss)
		}
		if modalDismiss != 2 {
			t.Fatalf("expected 2 modal outside dismisses (primary+secondary scrim clicks), got %d", modalDismiss)
		}

		// Window deactivation and hide must NOT dismiss modal overlay.
		modalDismiss = 0
		w.setActive(false)
		hc.Settle()
		w.setActive(true)
		w.hide()
		hc.Settle()
		if modalDismiss != 0 {
			t.Fatalf("modal must not dismiss on window deactivate/hide, got %d", modalDismiss)
		}
	})

	t.Run("attached_child_absorbs_outside_click_q3a_and_no_bare_consume_deadlock", func(t *testing.T) {
		t.Parallel()
		popOpen := NewState(true)
		modalDismiss := 0
		popDismiss := 0
		innerAnchor := NewRef()

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				pOpen := popOpen.Get(cx)
				var popEl Element
				if pOpen {
					popEl = Overlay(OverlaySpec{
						AnchorRef:             innerAnchor,
						Placement:             OverlayBelow,
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							popDismiss++
							popOpen.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(20).Build())
						},
					})
				}
				return Overlay(OverlaySpec{
					Modal:                 true,
					Scrim:                 true,
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { modalDismiss++ },
					Content: func(*Cx) Element {
						return Column(
							Div().Ref(innerAnchor).Style(NewStyle().Width(100).Height(40).Build()),
							popEl,
						)
					},
				})
			}),
		})
		assertNoVerifyErr(t, hc)
		// 1st click on scrim closes attached popover only, NOT topModal.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hc.Settle()
		if popDismiss != 1 || modalDismiss != 0 {
			t.Fatalf("1st scrim click: popDismiss=%d modalDismiss=%d, want 1 and 0", popDismiss, modalDismiss)
		}
		// 2nd click on scrim closes topModal.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hc.Settle()
		if modalDismiss != 1 {
			t.Fatalf("2nd scrim click: modalDismiss=%d, want 1", modalDismiss)
		}

		// C-04 regression: non-dismissible attached child with ConsumeOutsideClick:true (suppressed nested modal)
		// must NOT absorb outside click and deadlock outer fault modal's DismissOnOutsideClick.
		outerDismiss := 0
		hcDeadlock := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Overlay(OverlaySpec{
				Modal:                 true,
				Scrim:                 true,
				DismissOnOutsideClick: true,
				OnDismiss:             func(*Cx) { outerDismiss++ },
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { panic("outer-fault") },
						func(error, func()) Element {
							return Column(
								Div().Focusable(true).Style(NewStyle().Width(100).Height(40).Build()),
								Overlay(OverlaySpec{
									Modal:               true,
									ConsumeOutsideClick: true, // OnDismiss == nil, suppressed under fault modal
									Position:            &Point{X: 250, Y: 10},
									Content: func(*Cx) Element {
										return Div().Style(NewStyle().Width(40).Height(20).Build())
									},
								}),
							)
						},
					)
				},
			}),
		})
		assertNoVerifyErr(t, hcDeadlock)
		hcDeadlock.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hcDeadlock.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hcDeadlock.Settle()
		if outerDismiss != 1 {
			t.Fatalf("suppressed ConsumeOutsideClick child must not swallow outer modal outside-click: outerDismiss=%d, want 1", outerDismiss)
		}
	})

	t.Run("outer_disabled_and_passthrough_semantics", func(t *testing.T) {
		t.Parallel()
		clicks := 0
		ptClicks := 0
		modalBtnRef := NewRef()
		ptModalBtnRef := NewRef()

		// §0.0 item 7a: Modal declared under Disabled(true) background ancestor does NOT inherit disabled.
		hcDis := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Div().Disabled(true).Style(NewStyle().Width(320).Height(240).Build()).Child(
				Overlay(OverlaySpec{
					Modal:       true,
					FocusOnOpen: true,
					Content: func(*Cx) Element {
						return Div().Ref(modalBtnRef).Focusable(true).ID("modal-under-disabled").
							Style(NewStyle().Width(100).Height(40).Build()).
							OnClick(func(*Cx) { clicks++ })
					},
				}),
			),
		})
		hcDis.Settle()
		assertNoVerifyErr(t, hcDis)
		if hcDis.FocusedNode() != uint64(modalBtnRef.NodeID()) {
			t.Fatalf("modal under Disabled ancestor FocusOnOpen = %d, want %d", hcDis.FocusedNode(), modalBtnRef.NodeID())
		}
		info, err := hcDis.Inspect("modal-under-disabled")
		if err != nil {
			t.Fatal(err)
		}
		if info.Disabled {
			t.Fatal("modal content must not inherit Disabled from declaration background ancestor")
		}
		cx, cy := info.Bounds.X+info.Bounds.Width/2, info.Bounds.Y+info.Bounds.Height/2
		hcDis.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: cx, Y: cy}})
		hcDis.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: cx, Y: cy}})
		hcDis.Settle()
		if clicks != 1 {
			t.Fatalf("modal button clicks = %d, want 1", clicks)
		}

		// §0.0 item 7b: Active independent Modal nested inside PassThrough overlay is NOT blocked by outer passThrough.
		hcPT := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				PassThrough: true,
				Position:    &Point{X: 0, Y: 0},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(200).Height(100).Build()).Child(
						Overlay(OverlaySpec{
							Modal:       true,
							FocusOnOpen: true,
							Content: func(*Cx) Element {
								return Div().Ref(ptModalBtnRef).Focusable(true).ID("modal-in-pt").
									Style(NewStyle().Width(100).Height(40).Build()).
									OnClick(func(*Cx) { ptClicks++ })
							},
						}),
					)
				},
			}),
		})
		hcPT.Settle()
		assertNoVerifyErr(t, hcPT)
		if hcPT.FocusedNode() != uint64(ptModalBtnRef.NodeID()) {
			t.Fatalf("independent modal inside PassThrough overlay FocusOnOpen = %d, want %d", hcPT.FocusedNode(), ptModalBtnRef.NodeID())
		}
		ptInfo, err := hcPT.Inspect("modal-in-pt")
		if err != nil {
			t.Fatal(err)
		}
		px, py := ptInfo.Bounds.X+ptInfo.Bounds.Width/2, ptInfo.Bounds.Y+ptInfo.Bounds.Height/2
		hcPT.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: px, Y: py}})
		hcPT.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: px, Y: py}})
		hcPT.Settle()
		if ptClicks != 1 {
			t.Fatalf("independent modal button inside PassThrough clicks = %d, want 1", ptClicks)
		}
	})

	t.Run("followup_103_pointer_invalid_focus_silent_and_nested_pointer_preserves_escape_repeat", func(t *testing.T) {
		t.Parallel()
		// #103 A: focusSourcePointer target disappearing same-frame is silent; programmatic Focus still reports errInvalidFocusTarget.
		alive := NewState(true)
		btnRef := NewRef()
		hcA := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				if !alive.Get(cx) {
					return Div().Style(NewStyle().Width(200).Height(120).Build())
				}
				return Div().Ref(btnRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							alive.Set(false)
						}
						return false
					})
			}),
		})
		assertNoVerifyErr(t, hcA)
		hcA.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 15}})
		hcA.Settle()
		if len(hcA.Errors()) != 0 {
			t.Fatalf("pointer focus to same-frame unmounted node must be silent, got %v", hcA.Errors())
		}
		hcA.Focus(999999)
		hcA.Frame()
		if !slices.ContainsFunc(hcA.Errors(), func(e error) bool { return errors.Is(e, errInvalidFocusTarget) }) {
			t.Fatalf("programmatic invalid Focus must report errInvalidFocusTarget, got %v", hcA.Errors())
		}

		// #103 B: Nested sync PointerDown inside OnDismiss does NOT clear outer escapeConsumedByOverlay; Repeat Escape does not leak to L4.
		app := NewApp()
		escAct := NewAction("modal.103b.esc", Interact)
		escActHits := 0
		app.RegisterActions(escAct)
		app.On(escAct.Handle(func(*Cx) error { escActHits++; return nil }))
		_ = app.BindKeys(Keystroke{Key: KeyEscape}.Bind(escAct))
		open := NewState(true)
		var win *Window
		hcB := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				if !open.Get(cx) {
					return Div().Focusable(true).Style(NewStyle().Width(100).Height(40).Build())
				}
				return Overlay(OverlaySpec{
					DismissOnEscape: true,
					Position:        &Point{X: 10, Y: 10},
					OnDismiss: func(*Cx) {
						open.Set(false)
						// Synchronous nested PointerDown inside active Escape epoch.
						win.input.dispatchPointerDown(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 150, Y: 90}})
					},
					Content: func(*Cx) Element {
						return Div().Focusable(true).Style(NewStyle().Width(60).Height(30).Build())
					},
				})
			}),
		})
		win = hcB.win
		win.sendKey(KeyEvent{Key: KeyEscape})
		hcB.Settle()
		win.sendKey(KeyEvent{Key: KeyEscape, Repeat: true})
		hcB.Settle()
		if escActHits != 0 {
			t.Fatalf("Repeat Escape leaked to L4 after nested sync PointerDown: escActHits=%d", escActHits)
		}
	})
}

func TestOverlayModalFocusIsolationMultiLevelL4AndZeroFocusRestore(t *testing.T) {
	t.Parallel()

	t.Run("multi_level_attached_l4_routing_and_penetration", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		actBubble := NewAction("modal.l4.bubble", Interact)
		actPenetrate := NewAction("modal.l4.penetrate", Interact)
		actBlocked := NewAction("modal.l4.blocked", Interact)
		app.RegisterActions(actBubble, actPenetrate, actBlocked)

		var trace []string
		penetrateOuterHits := 0
		blockedOuterHits := 0
		app.On(actPenetrate.Handle(func(*Cx) error { penetrateOuterHits++; return nil }))
		app.On(actBlocked.Handle(func(*Cx) error { blockedOuterHits++; return nil }))
		_ = app.BindKeys(
			Keystroke{Key: KeyF3}.Bind(actBubble),
			Keystroke{Key: KeyF4}.Bind(actPenetrate),
			Keystroke{Key: KeyF5}.Bind(actBlocked),
		)

		modalItemRef := NewRef()
		child1TrigRef := NewRef()
		child2ItemRef := NewRef()

		// Sibling-declared multi-level attached overlays: child2 -> child1 -> modal.
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  400,
			Height: 300,
			Root: Column(
				Div().Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
				Overlay(OverlaySpec{
					Modal: true,
					Content: func(*Cx) Element {
						return OnAction(actBubble.Handle(func(*Cx) error {
							trace = append(trace, "modal")
							return nil
						}), Div().Ref(modalItemRef).Style(NewStyle().Width(140).Height(80).Build()))
					},
				}),
				Overlay(OverlaySpec{
					AnchorRef:  modalItemRef,
					TriggerRef: modalItemRef,
					Position:   &Point{X: 20, Y: 20},
					Content: func(*Cx) Element {
						return Div().Ref(child1TrigRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())
					},
				}),
				Overlay(OverlaySpec{
					TriggerRef: child1TrigRef,
					Position:   &Point{X: 30, Y: 60},
					Content: func(*Cx) Element {
						return Div().Ref(child2ItemRef).Focusable(true).Action(actPenetrate).
							Style(NewStyle().Width(80).Height(30).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		hc.Focus(uint64(child2ItemRef.NodeID()))
		hc.Settle()

		// F3 bubbles from child2 -> child1 -> modal handler.
		hc.win.sendKey(KeyEvent{Key: KeyF3})
		hc.Settle()
		if !slices.Equal(trace, []string{"modal"}) {
			t.Fatalf("multi-level L4 bubble trace = %v, want [modal]", trace)
		}
		// F4 is bound on attached child2 -> modalScopeHasActionBinding permits penetration to app handler.
		hc.win.sendKey(KeyEvent{Key: KeyF4})
		hc.Settle()
		if penetrateOuterHits != 1 {
			t.Fatalf("expected attached child action binding to penetrate to outer app handler, got %d", penetrateOuterHits)
		}
		// F5 is NOT bound anywhere inside modal scope -> blocked with errModalBlockedAction.
		hc.win.sendKey(KeyEvent{Key: KeyF5})
		hc.Settle()
		if blockedOuterHits != 0 {
			t.Fatalf("unbound background action must stay blocked by modal, got %d", blockedOuterHits)
		}
		// Tab stops stay strictly inside topModal + attached children (never bg).
		stops := hc.FocusOrder()
		if len(stops) != 2 || stops[0] != uint64(child1TrigRef.NodeID()) || stops[1] != uint64(child2ItemRef.NodeID()) {
			t.Fatalf("modal FocusOrder = %v, want [%d %d]", stops, child1TrigRef.NodeID(), child2ItemRef.NodeID())
		}
	})

	t.Run("zero_focus_multi_modal_same_frame_close_restore_and_stack_reorder", func(t *testing.T) {
		t.Parallel()
		m1Open := NewState(false)
		m2Open := NewState(false)
		nonModalOpen := NewState(false)
		promoteModal := NewState(false)
		bgBtnRef := NewRef()
		lowerNonModalRef := NewRef()

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				o1 := m1Open.Get(cx)
				o2 := m2Open.Get(cx)
				onm := nonModalOpen.Get(cx)
				prom := promoteModal.Get(cx)
				var e1, e2, enm Element
				if onm {
					enm = Overlay(OverlaySpec{
						Modal:        prom,
						RestoreFocus: true,
						Position:     &Point{X: 10, Y: 60},
						Content: func(*Cx) Element {
							return Div().Ref(lowerNonModalRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
						},
					})
				}
				if o1 {
					e1 = Overlay(OverlaySpec{
						Modal:        true,
						FocusOnOpen:  false,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(120).Height(60).Build()) // non-focusable
						},
					})
				}
				if o2 {
					e2 = Overlay(OverlaySpec{
						Modal:        true,
						FocusOnOpen:  false,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(100).Height(50).Build()) // non-focusable
						},
					})
				}
				return Column(
					Div().Ref(bgBtnRef).Focusable(true).Style(NewStyle().Width(80).Height(24).Build()),
					enm,
					e1,
					e2,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		// Focus bg button, then open M1 (FocusOnOpen:false -> focus cleared because bg is blocked) and M2 + nonModal.
		hc.Focus(uint64(bgBtnRef.NodeID()))
		hc.Settle()
		if hc.FocusedNode() != uint64(bgBtnRef.NodeID()) {
			t.Fatalf("expected bgBtn focused, got %d", hc.FocusedNode())
		}
		m1Open.Set(true)
		nonModalOpen.Set(true)
		hc.Settle()
		if hc.FocusedNode() != 0 {
			t.Fatalf("expected focus cleared while zero-focus M1 active, got %d", hc.FocusedNode())
		}
		m2Open.Set(true)
		hc.Settle()
		// Dynamically promote nonModal -> Modal with newCount == 0 (exercises overlayStack reorder on newCount==0).
		promoteModal.Set(true)
		hc.Settle()
		promoteModal.Set(false)
		hc.Settle()

		// Close M1, M2, and nonModal all in the same frame -> must restore focus back to bgBtnRef via prevActiveModalID + e.isModal!
		hc.app.Batch(func() {
			m2Open.Set(false)
			m1Open.Set(false)
			nonModalOpen.Set(false)
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.FocusedNode() != uint64(bgBtnRef.NodeID()) {
			t.Fatalf("zero-focus multi-modal same-frame close restore = %d, want bgBtn (%d)", hc.FocusedNode(), bgBtnRef.NodeID())
		}
	})
}

func TestOverlayFaultModalZeroFrameIdempotencyAndEscapePreempt(t *testing.T) {
	t.Parallel()

	t.Run("escape_preempts_l1_focusable_consumer", func(t *testing.T) {
		t.Parallel()
		l1EscHits := 0
		dismissHits := 0
		focusRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal:       true,
				FocusOnOpen: true,
				OnDismiss:   func(*Cx) { dismissHits++ },
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { panic("boom-l1-preempt") },
						func(error, func()) Element {
							return Div().Ref(focusRef).Focusable(true).Style(NewStyle().Width(120).Height(40).Build()).
								OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
									if ev.Key == KeyEscape {
										l1EscHits++
										return true // tries to swallow Escape!
									}
									return false
								})
						},
					)
				},
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.FocusedNode() != uint64(focusRef.NodeID()) {
			t.Fatalf("expected fallback node focused, got %d", hc.FocusedNode())
		}
		// §0.0 item 2: Fault modal Escape preempts L1 before invokeNodeKeyDown.
		hc.win.sendKey(KeyEvent{Key: KeyEscape})
		hc.Settle()
		if l1EscHits != 0 {
			t.Fatalf("L1 key handler must not steal Escape from fault modal: l1EscHits=%d", l1EscHits)
		}
		if dismissHits != 1 || hc.ModalActive() {
			t.Fatalf("fault modal must escape cleanly: dismissHits=%d active=%v", dismissHits, hc.ModalActive())
		}
	})

	t.Run("whitebox_unflushed_zero_frame_idempotency_topology_a_and_b", func(t *testing.T) {
		t.Parallel()
		for _, topoB := range []bool{false, true} {
			name := "topology_a"
			if topoB {
				name = "topology_b"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				app := NewApp()
				l4EscHits := 0
				escAct := NewAction("modal.zeroframe."+name, Interact)
				app.RegisterActions(escAct)
				app.On(escAct.Handle(func(*Cx) error { l4EscHits++; return nil }))
				_ = app.BindKeys(Keystroke{Key: KeyEscape}.Bind(escAct))

				dismissHits := 0
				bgClicks := 0
				makeRoot := func() Element {
					if topoB {
						return Div().Style(NewStyle().Width(320).Height(240).Build()).Children(
							Div().Style(NewStyle().Width(320).Height(240).Build()).OnClick(func(*Cx) { bgClicks++ }),
							ErrorBoundary(
								func(*Cx) Element {
									return Overlay(OverlaySpec{
										Modal:                 true,
										Scrim:                 true,
										DismissOnOutsideClick: true,
										DismissOnEscape:       true,
										OnDismiss:             func(*Cx) { dismissHits++ },
										Content: func(*Cx) Element {
											panic("boom-zf-b")
										},
									})
								},
								func(error, func()) Element { return Div().Style(NewStyle().Width(100).Height(40).Build()) },
							),
						)
					}
					return Div().Style(NewStyle().Width(320).Height(240).Build()).Children(
						Div().Style(NewStyle().Width(320).Height(240).Build()).OnClick(func(*Cx) { bgClicks++ }),
						Overlay(OverlaySpec{
							Modal:                 true,
							Scrim:                 true,
							DismissOnOutsideClick: true,
							DismissOnEscape:       true,
							OnDismiss:             func(*Cx) { dismissHits++ },
							Content: func(*Cx) Element {
								return ErrorBoundary(
									func(*Cx) Element { panic("boom-zf-a") },
									func(error, func()) Element { return Div().Style(NewStyle().Width(100).Height(40).Build()) },
								)
							},
						}),
					)
				}

				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  320,
					Height: 240,
					Root:   makeRoot(),
				})
				assertNoVerifyErr(t, hc)
				_, closeBtn := activeFaultEscapeCloseNode(hc.win.pipeline.tree)
				if closeBtn == nil {
					t.Fatal("expected shell closeBtn on non-focusable fault fallback")
				}
				closePt := closeBtn.bounds.Center()
				scrimPt := Point{X: 5, Y: 5}

				// Whitebox unflushed zero-frame rapid inputs (no Frame between events):
				// 1) Escape + Escape + Repeat Escape + Scrim click + double closeBtn click -> OnDismiss strictly == 1!
				dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
				dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
				dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape, Repeat: true})
				dispatchUnflushedPointerClick(hc.win, scrimPt)
				dispatchUnflushedPointerClick(hc.win, closePt)
				dispatchUnflushedPointerClick(hc.win, closePt)
				if dismissHits != 1 {
					t.Fatalf("zero-frame repeated inputs invoked OnDismiss %d times, want 1", dismissHits)
				}
				if l4EscHits != 0 || bgClicks != 0 {
					t.Fatalf("zero-frame blocked events leaked: l4Esc=%d bgClicks=%d", l4EscHits, bgClicks)
				}
				// Next frame commits forced dismissal and lifts modal blocking.
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if hc.ModalActive() {
					t.Fatal("fault modal must be force-dismissed on next frame")
				}

				// Contrast with top-level SendKey/SendPointer ADR-092 discrete flush:
				// 1st SendKey sets Pending, 2nd SendKey flushes the dirty frame first (forcing dismissal),
				// so OnDismiss is still strictly == 1 and modal is closed cleanly.
				dismissHits = 0
				hcFlush := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  320,
					Height: 240,
					Root:   makeRoot(),
				})
				assertNoVerifyErr(t, hcFlush)
				hcFlush.SendKey(corebridge.KeyInput{Key: string(KeyEscape)})
				hcFlush.SendKey(corebridge.KeyInput{Key: string(KeyEscape)})
				hcFlush.Settle()
				if dismissHits != 1 || hcFlush.ModalActive() {
					t.Fatalf("ADR-092 discrete flush SendKey: dismissHits=%d active=%v, want 1/false", dismissHits, hcFlush.ModalActive())
				}
			})
		}
	})

	t.Run("retry_keeps_zero_frame_pending_lock_until_next_frame_commit", func(t *testing.T) {
		t.Parallel()
		for _, topoB := range []bool{false, true} {
			for _, stayBroken := range []bool{false, true} {
				name := "topoA"
				if topoB {
					name = "topoB"
				}
				if stayBroken {
					name += "_still_broken"
				} else {
					name += "_recovers"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					crash := NewState(true)
					dismissHits := 0
					var retryRef func()
					makeRoot := func() Element {
						if topoB {
							return ErrorBoundary(
								func(cx *Cx) Element {
									c := crash.Get(cx)
									return Overlay(OverlaySpec{
										Modal:           true,
										Scrim:           true,
										DismissOnEscape: true,
										OnDismiss: func(*Cx) {
											dismissHits++
											if !stayBroken {
												crash.Set(false)
											}
											if retryRef != nil {
												retryRef()
											}
										},
										Content: func(*Cx) Element {
											if c {
												panic("retry-boom-b")
											}
											return Div().Focusable(true).ID("recovered-b").Style(NewStyle().Width(100).Height(40).Build())
										},
									})
								},
								func(_ error, retry func()) Element {
									if retryRef == nil {
										retryRef = retry
									}
									return Div().Style(NewStyle().Width(100).Height(40).Build())
								},
							)
						}
						return Overlay(OverlaySpec{
							Modal:           true,
							Scrim:           true,
							DismissOnEscape: true,
							OnDismiss: func(*Cx) {
								dismissHits++
								if !stayBroken {
									crash.Set(false)
								}
								if retryRef != nil {
									retryRef()
								}
							},
							Content: func(cx *Cx) Element {
								return ErrorBoundary(
									func(cx2 *Cx) Element {
										if crash.Get(cx2) {
											panic("retry-boom-a")
										}
										return Div().Focusable(true).ID("recovered-a").Style(NewStyle().Width(100).Height(40).Build())
									},
									func(_ error, retry func()) Element {
										if retryRef == nil {
											retryRef = retry
										}
										return Div().Style(NewStyle().Width(100).Height(40).Build())
									},
								)
							},
						})
					}
					hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
						Width:  320,
						Height: 240,
						Root:   makeRoot(),
					})
					assertNoVerifyErr(t, hc)
					_, closeBtn := activeFaultEscapeCloseNode(hc.win.pipeline.tree)
					if closeBtn == nil {
						t.Fatal("expected closeBtn before retry")
					}
					closePt := closeBtn.bounds.Center()

					// §0.0 item 4: 1st Escape triggers OnDismiss -> calls retry(), keeping Pending lock in zero-frame.
					dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
					// Zero-frame 2nd Escape + closeBtn click MUST still be idempotently short-circuited (OnDismiss == 1)!
					dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
					dispatchUnflushedPointerClick(hc.win, closePt)
					if dismissHits != 1 {
						t.Fatalf("retry() must keep zero-frame Pending lock: dismissHits=%d, want 1", dismissHits)
					}

					// Next frame commits recovery or advances to Forced.
					hc.Settle()
					assertNoVerifyErr(t, hc)
					if stayBroken {
						if hc.ModalActive() {
							t.Fatal("when retry() still fails on next frame, fault modal must advance to Forced and close")
						}
					} else {
						if !hc.ModalActive() {
							t.Fatal("when retry() succeeds on next frame, modal must stay active and healthy")
						}
						ov := hc.win.pipeline.tree.arena.resolve(hc.win.pipeline.tree.activeModalID).overlayCold()
						if ov.faultActive || ov.faultDismiss != faultDismissIdle {
							t.Fatalf("recovered modal must clear faultActive/faultDismiss: active=%v phase=%d", ov.faultActive, ov.faultDismiss)
						}
					}
				})
			}
		}
	})
}

func TestOverlayFaultModalThreeEdgeClosureTombstoneAndGlobalChrome(t *testing.T) {
	t.Parallel()

	t.Run("three_edge_closure_and_mutual_cycle_tiebreak", func(t *testing.T) {
		t.Parallel()
		fbRef := NewRef()
		trigPos := Point{X: 220, Y: 20}
		dismissed := false
		open := NewState(true)

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				if !open.Get(cx) {
					return Div().Style(NewStyle().Width(400).Height(300).Build())
				}
				return Column(
					// F1: fault modal with fbRef inside fallback and nested failing modal M_nested.
					Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						OnDismiss: func(*Cx) {
							dismissed = true
							open.Set(false)
						},
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element { panic("f1-boom") },
								func(error, func()) Element {
									return Column(
										Div().Ref(fbRef).Style(NewStyle().Width(100).Height(40).Build()),
										Overlay(OverlaySpec{
											Modal: true,
											Scrim: true,
											Content: func(*Cx) Element {
												return ErrorBoundary(
													func(*Cx) Element { panic("nested-boom") },
													func(error, func()) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
												)
											},
										}),
									)
								},
							)
						},
					}),
					// Root-level sibling M_anchor anchored to fbRef inside F1.
					Overlay(OverlaySpec{
						Modal:     true,
						Scrim:     true,
						AnchorRef: fbRef,
						Placement: OverlayBelow,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(20).Build()).ID("sib-anchor-modal")
						},
					}),
					// Root-level sibling M_trigger pointing TriggerRef into F1 with explicit Position.
					Overlay(OverlaySpec{
						Modal:      true,
						Scrim:      true,
						TriggerRef: fbRef,
						Position:   &trigPos,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(20).Build()).ID("sib-trigger-modal")
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		tree := hc.win.pipeline.tree
		if len(tree.overlays) != 4 {
			t.Fatalf("expected 4 active overlays (F1 + nested + 2 root siblings), got %d", len(tree.overlays))
		}
		topModal := activeModalNode(tree)
		if topModal == nil || !topModal.overlayCold().faultActive {
			t.Fatalf("expected F1 as sole active independent fault modal, got %v", topModal)
		}
		independentCount := 0
		faultActiveCount := 0
		closeBtnCount := 0
		for _, id := range tree.overlays {
			n := tree.arena.resolve(id)
			ov := n.overlayCold()
			if ov.isIndependentModal() {
				independentCount++
			}
			if ov.faultActive {
				faultActiveCount++
			}
			if ov.faultCloseID.Valid() {
				closeBtnCount++
			}
		}
		if independentCount != 1 || faultActiveCount != 1 || closeBtnCount != 1 {
			t.Fatalf("three-edge suppression mismatch: independent=%d faultActive=%d closeBtn=%d, want 1/1/1", independentCount, faultActiveCount, closeBtnCount)
		}
		// One Escape dismisses F1.
		hc.win.sendKey(KeyEvent{Key: KeyEscape})
		hc.Settle()
		if !dismissed || hc.ModalActive() {
			t.Fatalf("Escape must dismiss F1 cleanly: dismissed=%v active=%v", dismissed, hc.ModalActive())
		}

		// Mutual cycle tie-break: two fault modals pointing TriggerRef at each other's fallback content.
		// Verify deterministic winner ID by (openSeq ASC, declIdx ASC), and loser recovery after winner removal.
		ref1, ref2 := NewRef(), NewRef()
		p1, p2 := Point{X: 20, Y: 20}, Point{X: 180, Y: 20}
		showCycleFirst := NewState(true)
		hcCycle := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var first Element
				if showCycleFirst.Get(cx) {
					first = Overlay(OverlaySpec{
						Modal:      true,
						Position:   &p1,
						TriggerRef: ref2,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element { panic("cyc1") },
								func(error, func()) Element {
									return Div().Ref(ref1).ID("cyc1-fb").Style(NewStyle().Width(60).Height(30).Build())
								},
							)
						},
					})
				}
				return Column(
					first,
					Overlay(OverlaySpec{
						Modal:      true,
						Position:   &p2,
						TriggerRef: ref1,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element { panic("cyc2") },
								func(error, func()) Element {
									return Div().Ref(ref2).ID("cyc2-fb").Style(NewStyle().Width(60).Height(30).Build())
								},
							)
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hcCycle)
		cTree := hcCycle.win.pipeline.tree
		c1Info, err := hcCycle.Inspect("cyc1-fb")
		if err != nil {
			t.Fatal(err)
		}
		c2Info, err := hcCycle.Inspect("cyc2-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1Node := enclosingOverlay(cTree.arena.resolve(NodeID(c1Info.NodeID)))
		m2Node := enclosingOverlay(cTree.arena.resolve(NodeID(c2Info.NodeID)))
		if m1Node == nil || m2Node == nil {
			t.Fatalf("expected both mutual cycle overlay hosts, got %v %v", m1Node, m2Node)
		}
		if cTree.activeModalID != m1Node.id {
			t.Fatalf("deterministic cycle winner mismatch: active=%d want m1=%d (m2=%d)", cTree.activeModalID, m1Node.id, m2Node.id)
		}
		if !m1Node.overlayCold().faultActive || m2Node.overlayCold().faultActive || m2Node.overlayCold().ownerModalID != m1Node.id {
			t.Fatalf("expected m1 winner and m2 attached to m1: m1=%+v m2=%+v", m1Node.overlayCold(), m2Node.overlayCold())
		}
		showCycleFirst.Set(false)
		hcCycle.Frame()
		assertNoVerifyErr(t, hcCycle)
		if cTree.activeModalID != m2Node.id || !m2Node.overlayCold().faultActive || m2Node.overlayCold().ownerModalID != 0 {
			t.Fatalf("after removing winner, loser m2 must become independent fault modal: active=%d m2.fault=%v m2.owner=%d",
				cTree.activeModalID, m2Node.overlayCold().faultActive, m2Node.overlayCold().ownerModalID)
		}

		// Healthy outer modal containing a Topology B child modal that crashes does NOT mark outer faultActive.
		hcHealthyOuter := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Overlay(OverlaySpec{
				Modal: true,
				Content: func(*Cx) Element {
					return Column(
						Div().Focusable(true).Style(NewStyle().Width(100).Height(40).Build()),
						ErrorBoundary(
							func(*Cx) Element {
								return Overlay(OverlaySpec{
									Modal: true,
									Content: func(*Cx) Element {
										panic("inner-topo-b")
									},
								})
							},
							func(error, func()) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
						),
					)
				},
			}),
		})
		assertNoVerifyErr(t, hcHealthyOuter)
		outerHost := findOverlayHost(hcHealthyOuter.win.pipeline.tree.rootNode())
		if outerHost.overlayCold().faultActive {
			t.Fatal("healthy outer modal must not become faultActive when inner Topology B modal crashes")
		}
	})

	t.Run("same_frame_and_cross_frame_unmounted_trigger_preserves_fault_ownership", func(t *testing.T) {
		t.Parallel()
		// 1. Cross-frame: sibling modal owned by fault modal F1 keeps ownership when F1 unmounts TriggerRef target;
		// healthy owner losing TriggerRef target MUST NOT stick!
		faultRef := NewRef()
		mountRef := NewState(true)
		f1Crash := NewState(true)
		sibPos := Point{X: 220, Y: 20}

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				keepRef := mountRef.Get(cx)
				crash := f1Crash.Get(cx)
				return Column(
					Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									if crash {
										panic("f1-owner-boom")
									}
									if keepRef {
										return Div().Ref(faultRef).Focusable(true).Style(NewStyle().Width(100).Height(40).Build())
									}
									return Div().Focusable(true).Style(NewStyle().Width(100).Height(40).Build())
								},
								func(error, func()) Element {
									if keepRef {
										return Div().Ref(faultRef).Style(NewStyle().Width(100).Height(40).Build())
									}
									return Div().Style(NewStyle().Width(100).Height(40).Build())
								},
							).ResetKey(crash)
						},
					}),
					Overlay(OverlaySpec{
						Modal:      true,
						Scrim:      true,
						TriggerRef: faultRef,
						Position:   &sibPos,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(20).Build()).ID("sib-sticky-check")
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		tree := hc.win.pipeline.tree
		f1ID := tree.activeModalID
		// Unmount faultRef target while F1 stays faultActive -> sibling MUST retain ownerModalID == f1ID!
		mountRef.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if tree.activeModalID != f1ID {
			t.Fatalf("sibling hijacked activeModalID after faultRef unmounted: got %d want %d", tree.activeModalID, f1ID)
		}
		// Now recover F1 (healthy) with faultRef still unmounted -> healthy owner MUST NOT stick; sibling becomes independent!
		f1Crash.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		indepAfterHealthy := 0
		for _, id := range tree.overlays {
			if tree.arena.resolve(id).overlayCold().isIndependentModal() {
				indepAfterHealthy++
			}
		}
		if indepAfterHealthy != 2 {
			t.Fatalf("healthy owner must not stick lost TriggerRef: independent modals = %d, want 2", indepAfterHealthy)
		}

		// 2. Same-frame tombstone: healthy F1 contains paintRef; on frame 2 a PaintBinding inside F1's boundary crashes
		// (triggering recoverBoundaryTx which unmounts paintRef in the SAME frame), sibling with TriggerRef:paintRef
		// MUST still be suppressed under F1 via frame host tombstone!
		paintRef := NewRef()
		triggerPaintCrash := NewState(false)
		paintCrashColor := NewComputed(func(rc ReadContext) Color {
			if triggerPaintCrash.Get(rc) {
				panic("same-frame-tombstone-boom")
			}
			return ColorSurface
		})
		sibPos2 := Point{X: 250, Y: 20}
		hcTomb := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Ref(paintRef).Style(NewStyle().Width(100).Height(40).Build()).
									Paint(PaintBindings{Background: paintCrashColor})
							},
							func(error, func()) Element {
								return Div().Style(NewStyle().Width(100).Height(40).Build())
							},
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					Scrim:      true,
					TriggerRef: paintRef,
					Position:   &sibPos2,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(20).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcTomb)
		tombTree := hcTomb.win.pipeline.tree
		f1TombID := tombTree.overlays[0]
		triggerPaintCrash.Set(true)
		hcTomb.Frame()
		assertNoVerifyErr(t, hcTomb)
		if tombTree.activeModalID != f1TombID {
			t.Fatalf("same-frame tombstone failed to suppress sibling modal: activeModalID=%d want F1=%d", tombTree.activeModalID, f1TombID)
		}
	})

	t.Run("global_topmost_escape_chrome_over_fullscreen_attached_overlay", func(t *testing.T) {
		t.Parallel()
		bgRef := NewRef()
		fullFill := RGB(0x224466)
		tipFill := RGB(0x664422)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Column(
				Div().Ref(bgRef).Focusable(true).Style(NewStyle().Width(80).Height(24).Build()),
				Overlay(OverlaySpec{
					Modal:        true,
					Scrim:        true,
					RestoreFocus: true,
					TriggerRef:   bgRef,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element { panic("chrome-boom") },
							func(error, func()) Element {
								return Column(
									Div().Style(NewStyle().Width(120).Height(40).Build()),
									// Full-viewport attached overlay with ConsumeOutsideClick.
									Overlay(OverlaySpec{
										Position:              &Point{X: 0, Y: 0},
										DismissOnOutsideClick: true,
										ConsumeOutsideClick:   true,
										OnDismiss:             func(*Cx) {},
										Content: func(*Cx) Element {
											return Div().Style(NewStyle().Width(320).Height(240).Background(fullFill).Build())
										},
									}),
									// Harmless attached tooltip overlay (must still paint normally).
									Overlay(OverlaySpec{
										Position: &Point{X: 10, Y: 10},
										Content: func(*Cx) Element {
											return Div().Style(NewStyle().Width(50).Height(20).Background(tipFill).Build())
										},
									}),
								)
							},
						)
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		tree := hc.win.pipeline.tree
		_, closeBtn := activeFaultEscapeCloseNode(tree)
		if closeBtn == nil {
			t.Fatal("expected activeFaultEscapeCloseNode to return closeBtn")
		}
		// 1. Verify paint z-order: closeBtn quad paints AFTER both fullscreen attached overlay and tooltip overlay.
		sc := hc.win.pipeline.render.presentedScene()
		fullSceneCol := toSceneColor(fullFill.Resolve(hc.app.Theme()))
		tipSceneCol := toSceneColor(tipFill.Resolve(hc.app.Theme()))
		closeRect := toSceneRect(closeBtn.bounds)
		fullIdx, tipIdx, closeIdx := -1, -1, -1
		for i, q := range sc.Quads {
			if q.Fill == fullSceneCol {
				fullIdx = i
			}
			if q.Fill == tipSceneCol {
				tipIdx = i
			}
			if q.Bounds == closeRect {
				closeIdx = i
			}
		}
		if !(fullIdx >= 0 && tipIdx >= 0 && closeIdx > fullIdx && closeIdx > tipIdx) {
			t.Fatalf("escape chrome z-order mismatch: fullIdx=%d tipIdx=%d closeIdx=%d", fullIdx, tipIdx, closeIdx)
		}
		// 2. HitTest at closeBtn center hits closeBtn (NOT fullscreen attached overlay).
		hit := hitTestTree(tree, closeBtn.bounds.Center())
		if hit == nil || !isSameLayerDescendantOrSelf(hit, closeBtn) {
			t.Fatalf("HitTest at closeBtn center = %v, want closeBtn %d", hit, closeBtn.id)
		}
		// 3. Clicking closeBtn center bypasses attached overlay ConsumeOutsideClick and escapes fault modal cleanly.
		pt := closeBtn.bounds.Center()
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.ModalActive() {
			t.Fatal("clicking global escape chrome closeBtn must dismiss fault modal")
		}

		// 4. L2 keyboard Enter activation on closeBtn bypasses attached overlay dismissOverlaysForActivation and escapes cleanly.
		hcKey := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal:       true,
				FocusOnOpen: true,
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { panic("chrome-l2-boom") },
						func(error, func()) Element {
							return Column(
								Div().Style(NewStyle().Width(120).Height(40).Build()),
								Overlay(OverlaySpec{
									Position:              &Point{X: 0, Y: 0},
									DismissOnOutsideClick: true,
									ConsumeOutsideClick:   true,
									OnDismiss:             func(*Cx) {},
									Content:               func(*Cx) Element { return Div().Style(NewStyle().Width(320).Height(240).Build()) },
								}),
							)
						},
					)
				},
			}),
		})
		hcKey.Settle()
		_, keyCloseBtn := activeFaultEscapeCloseNode(hcKey.win.pipeline.tree)
		if keyCloseBtn == nil {
			t.Fatal("expected closeBtn on fault modal with fullscreen attached overlay")
		}
		// Tab focuses the sole Tab stop (shell closeBtn), then L2 Enter activates it bypassing attached overlay dismissOverlaysForActivation.
		hcKey.win.sendKey(KeyEvent{Key: KeyTab})
		hcKey.Settle()
		if hcKey.FocusedNode() != uint64(keyCloseBtn.id) {
			t.Fatalf("expected Tab to focus closeBtn %d, got %d", keyCloseBtn.id, hcKey.FocusedNode())
		}
		hcKey.win.sendKey(KeyEvent{Key: KeyEnter})
		hcKey.Settle()
		assertNoVerifyErr(t, hcKey)
		if hcKey.ModalActive() {
			t.Fatal("L2 Enter activation on global escape closeBtn must dismiss fault modal")
		}
	})

	t.Run("ancestor_hidden_pollution_empty_bounds_invalid_layout_and_oracle_reuse", func(t *testing.T) {
		t.Parallel()
		hideContent := NewState(false)
		focusableContent := NewState(false)
		badLayout := NewState(false)
		badStyle := NewStyle().Grid().GridColumns(TrackMinMax(TrackFixed(10), TrackFixed(5))).Build()
		app := NewApp()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  320,
			Height: 240,
			Root: Func(func(cx *Cx) Element {
				hidden := hideContent.Get(cx)
				foc := focusableContent.Get(cx)
				bad := badLayout.Get(cx)
				return Overlay(OverlaySpec{
					Modal: true,
					Content: func(*Cx) Element {
						var style Style
						if bad {
							style = badStyle
						} else {
							st := NewStyle().Width(120).Height(50)
							if hidden {
								st = st.Hidden(true)
							}
							style = st.Build()
						}
						box := Div().Style(style).ID("fault-content-box").Child(
							ErrorBoundary(
								func(*Cx) Element { panic("bounds-boom") },
								func(error, func()) Element { return Text("failed") },
							),
						)
						if foc {
							box = box.Focusable(true)
						}
						return box
					},
				})
			}),
		})
		assertNoVerifyErr(t, hc)
		tree := hc.win.pipeline.tree
		topModal, closeBtn := activeFaultEscapeCloseNode(tree)
		if closeBtn == nil {
			t.Fatal("expected closeBtn on fault modal")
		}
		// Multi-frame hover + theme switch + RTL switch reuse with Oracle enabled.
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: closeBtn.bounds.Center()})
		hc.Frame()
		assertNoVerifyErr(t, hc)
		app.SetTheme(DarkTheme())
		hc.Frame()
		assertNoVerifyErr(t, hc)
		app.SetLayoutDirection(LayoutDirectionRightToLeft)
		hc.Frame()
		assertNoVerifyErr(t, hc)

		// Switch content root to Hidden(true) -> content bounds cleared to Rect{}, closeBtn centered in viewport.
		hideContent.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		contentNode := overlayContentChildren(topModal)[0]
		if contentNode.bounds != (Rect{}) {
			t.Fatalf("hidden business content bounds must be cleared, got %+v", contentNode.bounds)
		}
		_, closeBtn2 := activeFaultEscapeCloseNode(tree)
		if closeBtn2 == nil || closeBtn2.bounds.Empty() {
			t.Fatalf("closeBtn must remain placed and centered when content hidden: %+v", closeBtn2)
		}
		expectedCX := float32(320) / 2
		gotCX := closeBtn2.bounds.X + closeBtn2.bounds.Width/2
		if gotCX < expectedCX-2 || gotCX > expectedCX+2 {
			t.Fatalf("closeBtn not centered on empty content: bounds=%+v", closeBtn2.bounds)
		}

		// First restore non-hidden Focusable(true) visible content -> valid panel removes closeBtn.
		hideContent.Set(false)
		focusableContent.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, btn := activeFaultEscapeCloseNode(tree); btn != nil {
			t.Fatalf("valid usable Focusable content should remove closeBtn, got %v", btn)
		}

		// Real frame-pipeline degradation via layoutAndPlaceOverlayCore (non-hidden + Focusable(true) + invalid layout style):
		// transitions from valid non-empty PanelRect to failed layout, hitting overlay_phase.go layout degradation block
		// (including dirty summary/paint transition) and Step E mounts centered hittable closeBtn.
		badLayout.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if contentNode.flags&flagHidden != 0 {
			t.Fatal("contentNode must be non-hidden for layout degradation check")
		}
		if !overlayContentHasFocusableRoot(topModal) {
			t.Fatal("contentNode must expose Focusable(true) for Step E degradation check")
		}
		_, closeBtnBad := activeFaultEscapeCloseNode(tree)
		if closeBtnBad == nil || closeBtnBad.bounds.Empty() {
			t.Fatalf("Step E must mount/keep closeBtn when Focusable content fails layout: %+v", closeBtnBad)
		}
		if hit := hitTestTree(tree, closeBtnBad.bounds.Center()); hit == nil || !isDescendantOrSelf(hit, closeBtnBad) {
			t.Fatalf("closeBtn under failed Focusable layout must be hittable, got %v", hit)
		}
		// Second frame with same invalid layout keeps existing closeBtn intact (not removed).
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, stillBtn := activeFaultEscapeCloseNode(tree); stillBtn != closeBtnBad {
			t.Fatalf("existing closeBtn must not be removed across frames: got %v want %v", stillBtn, closeBtnBad)
		}

		// Heal layout with Focusable(true) visible content -> normal valid panel removes closeBtn.
		badLayout.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, btn := activeFaultEscapeCloseNode(tree); btn != nil {
			t.Fatalf("valid usable Focusable content should remove closeBtn, got %v", btn)
		}
		// Non-hidden visRoot with non-empty PanelRect but layoutID == invalidLayoutID:
		// directly hits visRoot != nil && visRoot.layoutID == invalidLayoutID in hasUsableOverlayContent via Step E!
		ov := topModal.overlayCold()
		visRoot := firstVisibleOverlayContentNode(topModal)
		if visRoot == nil || visRoot.flags&flagHidden != 0 || ov.placed.PanelRect.Empty() {
			t.Fatalf("expected non-hidden visRoot with non-empty PanelRect, got vis=%v panel=%+v", visRoot, ov.placed.PanelRect)
		}
		savedLID := visRoot.layoutID
		visRoot.layoutID = invalidLayoutID
		ctx := &overlayRunCtx{baseTheme: app.Theme(), baseDir: LayoutDirectionLeftToRight, width: 320, height: 240, scale: 1, viewport: Rect{Width: 320, Height: 240}}
		hc.win.pipeline.syncOverlayFaultCloseSlots(ctx)
		_, closeBtnInvalidLID := activeFaultEscapeCloseNode(tree)
		if closeBtnInvalidLID == nil || closeBtnInvalidLID.bounds.Empty() || topModal.bounds != closeBtnInvalidLID.bounds {
			t.Fatalf("invalidLayoutID degradation on Focusable content must mount centered closeBtn: btn=%+v ov=%+v", closeBtnInvalidLID, topModal.bounds)
		}
		gotCX2 := closeBtnInvalidLID.bounds.X + closeBtnInvalidLID.bounds.Width/2
		if gotCX2 < expectedCX-2 || gotCX2 > expectedCX+2 {
			t.Fatalf("invalidLayoutID closeBtn not centered: bounds=%+v", closeBtnInvalidLID.bounds)
		}
		if hit := hitTestTree(tree, closeBtnInvalidLID.bounds.Center()); hit == nil || !isDescendantOrSelf(hit, closeBtnInvalidLID) {
			t.Fatalf("invalidLayoutID closeBtn must be hittable, got %v", hit)
		}
		// Re-running syncOverlayFaultCloseSlots must retain the already-mounted closeBtn.
		hc.win.pipeline.syncOverlayFaultCloseSlots(ctx)
		if _, retained := activeFaultEscapeCloseNode(tree); retained != closeBtnInvalidLID {
			t.Fatalf("existing invalidLayoutID closeBtn must be retained, got %v want %v", retained, closeBtnInvalidLID)
		}
		visRoot.layoutID = savedLID
	})
}

func TestOverlayFaultModalAllPhaseCapturePrivateUnionProbeAndCommitMergeOnPanic(t *testing.T) {
	t.Parallel()

	t.Run("all_six_crash_entry_points_and_phase1_migration_capture", func(t *testing.T) {
		t.Parallel()
		plain := NewStyle().Width(100).Height(40).Build()

		// 1. Phase 3c Content build crash.
		hc1 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{Modal: true, Scrim: true, Content: func(*Cx) Element { panic("content-boom") }})
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hc1)
		if !hc1.ModalActive() {
			t.Fatal("content crash must activate synthetic fault modal")
		}

		// 2. Phase 3c Conflict scan crash (duplicate Ref in reused overlay vs main tree).
		dupRef := NewRef()
		triggerDup := NewState(false)
		hc2 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					dup := triggerDup.Get(cx)
					var mainDup Element
					if dup {
						mainDup = Div().Ref(dupRef).Style(plain)
					}
					return Column(
						mainDup,
						Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(*Cx) Element {
								return Div().Ref(dupRef).Style(plain)
							},
						}),
					)
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hc2)
		triggerDup.Set(true)
		hc2.Frame()
		assertNoVerifyErr(t, hc2)
		if !hc2.ModalActive() {
			t.Fatal("conflict scan crash must activate synthetic fault modal")
		}

		// 3. Phase 2 Style (PaintBindings) crash inside new modal.
		hc3 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return Div().Style(plain).Paint(PaintBindings{Style: func(FrameClock, *PaintStyleBuilder) { panic("style-boom") }})
						},
					})
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hc3)
		if !hc3.ModalActive() {
			t.Fatal("style PaintBindings crash must activate synthetic fault modal")
		}

		// 4. Phase 3a Layout (Leaf.Measure) crash inside new modal.
		measureCrash := NewState(false)
		hc4 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					_ = measureCrash.Get(cx)
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return Text("measure-me").ID("measure-target")
						},
					})
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hc4)
		hc4.win.pipeline.tree.leafMeasureHook = func(_ NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			if measureCrash.Peek() {
				panic("layout-measure-boom")
			}
			return layout.Size[float32]{}, false
		}
		measureCrash.Set(true)
		hc4.Frame()
		if !hc4.ModalActive() {
			t.Fatal("layout Measure crash must activate synthetic fault modal")
		}

		// 5. Phase 4a Paint (beforePaintNode) crash inside modal.
		paintCrash := NewState(false)
		hc5 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					_ = paintCrash.Get(cx)
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return Div().Style(plain).ID("paint-target")
						},
					})
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hc5)
		targetInfo, err := hc5.Inspect("paint-target")
		if err != nil {
			t.Fatal(err)
		}
		hc5.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if paintCrash.Peek() && n.id == NodeID(targetInfo.NodeID) {
				panic("paint-boom")
			}
		}
		paintCrash.Set(true)
		hc5.Frame()
		if !hc5.ModalActive() {
			t.Fatal("paint crash must activate synthetic fault modal")
		}

		// 6. Same-frame Round-1 sibling crash + Phase 1 callInBoundary migrating active modal capture.
		phase1Crash := NewState(false)
		gk := NewGlobalKey()
		hc6 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					if phase1Crash.Get(cx) {
						return Column(
							Div().Child(Keyed("moved", GlobalKeyed(gk, Overlay(OverlaySpec{
								Modal:   true,
								Scrim:   true,
								Content: func(*Cx) Element { return Div().Style(plain) },
							})))),
							Func(func(*Cx) Element { panic("phase1-migrating-boom") }),
						)
					}
					return Column(
						GlobalKeyed(gk, Overlay(OverlaySpec{
							Modal:   true,
							Scrim:   true,
							Content: func(*Cx) Element { return Div().Style(plain) },
						})),
					)
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hc6)
		phase1Crash.Set(true)
		hc6.Frame()
		assertNoVerifyErr(t, hc6)
		if !hc6.ModalActive() {
			t.Fatal("Phase 1 migrating modal crash must activate synthetic fault modal")
		}

		// 7. Same-frame Round-1 sibling crash (modal 1 placedReady, sibling overlay crashes in same round).
		hc7 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Overlay(OverlaySpec{
							Modal:   true,
							Scrim:   true,
							Content: func(*Cx) Element { return Div().Style(plain) },
						}),
						Overlay(OverlaySpec{
							Position: &Point{X: 10, Y: 10},
							Content:  func(*Cx) Element { panic("round1-sibling-boom") },
						}),
					)
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hc7)
		if !hc7.ModalActive() {
			t.Fatal("Round-1 sibling crash must capture placedReady modal into synthetic fault modal")
		}
	})

	t.Run("deep_content_private_multi_candidate_union_pending_migration_and_normalize", func(t *testing.T) {
		t.Parallel()
		plain := NewStyle().Width(100).Height(40).Build()

		// 1. Whitebox normalizeFaultModalState clears conflicting triggerNode and onDismiss==nil flags WITHOUT touching dismissPhase.
		r := NewRef()
		fm := faultModalState{
			triggerRef:            r,
			triggerNode:           NodeID(77),
			dismissOnOutsideClick: true,
			dismissOnEscape:       true,
			onDismiss:             nil,
			dismissPhase:          faultDismissPending,
		}
		normalizeFaultModalState(&fm)
		if fm.triggerNode != 0 || fm.dismissOnOutsideClick || fm.dismissOnEscape {
			t.Fatalf("normalizeFaultModalState failed: %+v", fm)
		}
		if fm.dismissPhase != faultDismissPending {
			t.Fatalf("normalizeFaultModalState must NOT overwrite dismissPhase, got %d", fm.dismissPhase)
		}

		// 2. Deep content .Private() + multi-candidate union (M1 Scrim:true, Private:false + M2 Scrim:false, Private:true, OnDismiss:nil).
		crashOuter := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					if crashOuter.Get(cx) {
						panic("outer-union-boom")
					}
					return Column(
						Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(*Cx) Element {
								return Div().Style(plain)
							},
						}),
						Overlay(OverlaySpec{
							Modal: true,
							Scrim: false,
							Content: func(*Cx) Element {
								return Div().Style(plain).Child(Div().Private().Style(plain))
							},
						}),
					)
				},
				func(error, func()) Element {
					return Div().Style(plain).ID("union-fb")
				},
			),
		})
		assertNoVerifyErr(t, hc)
		crashOuter.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if !hc.ModalActive() {
			t.Fatal("multi-candidate union must activate synthetic fault modal")
		}
		bn := hc.win.pipeline.tree.rootNode()
		gotFM := bn.boundaryCold().faultModal
		if gotFM == nil || !gotFM.scrim || !gotFM.private {
			t.Fatalf("expected scrim && private union, got %+v", gotFM)
		}
		// closeBtn on private fault modal must preserve flagPrivate and NEVER be redacted!
		_, closeBtn := activeFaultEscapeCloseNode(hc.win.pipeline.tree)
		if closeBtn == nil || closeBtn.flags&flagPrivate == 0 || closeBtn.flags&flagRedacted != 0 {
			t.Fatalf("closeBtn private/redacted flags = 0x%x, want private=true redacted=false", closeBtn.flags)
		}

		// 3. Cross-boundary migration preserves Pending: inner Topology A modal gets Pending, then outer boundary crashes -> migrates Pending -> advances to Forced!
		crashOuterMig := NewState(false)
		hcMig := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					if crashOuterMig.Get(cx) {
						panic("outer-migrate-pending")
					}
					return Overlay(OverlaySpec{
						Modal: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element { panic("inner-fault") },
								func(error, func()) Element { return Div().Style(plain) },
							)
						},
					})
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hcMig)
		// Trigger Escape (sets inner ov.faultDismiss = Pending) and immediately trigger outer crash in same turn.
		dispatchUnflushedKey(hcMig.win, KeyEvent{Key: KeyEscape})
		crashOuterMig.Set(true)
		hcMig.Settle()
		assertNoVerifyErr(t, hcMig)
		if hcMig.ModalActive() {
			t.Fatal("migrated Pending fault modal must advance to Forced and close on outer boundary fallback")
		}

		// 4. Active independent modal crashes during frame-2 reconcileOverlayContent AFTER allocating a .Private() child
		// in localSt.claimedOrder -> hits both claimedNodesHavePrivate and same-NodeID merge in faultModalCollector.addOverlay!
		crashContentPriv := NewState(false)
		hcMerge := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(cx *Cx) Element {
							if crashContentPriv.Get(cx) {
								return Column(
									Div().Private().Style(plain),
									Func(func(*Cx) Element { panic("claimed-private-boom") }),
								)
							}
							return Div().Style(plain)
						},
					})
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hcMerge)
		crashContentPriv.Set(true)
		hcMerge.Frame()
		assertNoVerifyErr(t, hcMerge)
		gotMergeFM := hcMerge.win.pipeline.tree.rootNode().boundaryCold().faultModal
		if gotMergeFM == nil || !gotMergeFM.private || !gotMergeFM.scrim {
			t.Fatalf("same-NodeID merge must capture failingPrivate from claimedOrder: got %+v", gotMergeFM)
		}

		// 5. Phase 1 callInBoundary detaches a subtree containing an active modal AND an inner Topology-B sub-boundary
		// into st.detachedRoots before a later sibling panics -> hits st.detachedRoots scan + candidate ③ addBoundary!
		detachAndCrash := NewState(false)
		hcDet := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					if detachAndCrash.Get(cx) {
						return Column(
							Div().Style(plain), // replaces previous child -> queues old subtree into st.detachedRoots!
							Func(func(*Cx) Element { panic("after-detach-boom") }),
						)
					}
					return Column(
						ErrorBoundary(
							func(*Cx) Element {
								return Overlay(OverlaySpec{
									Modal:   true,
									Scrim:   true,
									Content: func(*Cx) Element { panic("sub-boundary-topo-b") },
								})
							},
							func(error, func()) Element { return Div().Style(plain) },
						),
					)
				},
				func(error, func()) Element { return Div().Style(plain) },
			),
		})
		assertNoVerifyErr(t, hcDet)
		detachAndCrash.Set(true)
		hcDet.Frame()
		assertNoVerifyErr(t, hcDet)
		if !hcDet.ModalActive() {
			t.Fatal("detached sub-boundary faultModal must migrate to outer boundary via st.detachedRoots")
		}
		outerFM := hcDet.win.pipeline.tree.rootNode().boundaryCold().faultModal
		if outerFM == nil || !outerFM.scrim {
			t.Fatalf("expected migrated scrim from detached sub-boundary, got %+v", outerFM)
		}

		// 6. Topology B same-frame tombstone (matches hostBoundaryID) + TriggerNode tombstone + narrow viewport closeBtn clamp + resolveSingleOverlayLogicalWork Forced/Pending!
		tombRefB := NewRef()
		crashTopoBTomb := NewState(false)
		sibPosB := Point{X: 10, Y: 10}
		hcTombB := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  40, // narrow viewport triggers closeBtn width clamp branch
			Height: 120,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(*Cx) Element {
								return Div().Ref(tombRefB).Style(NewStyle().Width(20).Height(20).Build()).
									Paint(PaintBindings{Background: NewComputed(func(rc ReadContext) Color {
										if crashTopoBTomb.Get(rc) {
											panic("topo-b-tomb-boom")
										}
										return ColorSurface
									})})
							},
						})
					},
					func(error, func()) Element { return Div().Style(NewStyle().Width(20).Height(20).Build()) },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					Scrim:      true,
					TriggerRef: tombRefB,
					Position:   &sibPosB,
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(20).Height(20).Build()) },
				}),
			),
		})
		assertNoVerifyErr(t, hcTombB)
		crashTopoBTomb.Set(true)
		hcTombB.Frame()
		assertNoVerifyErr(t, hcTombB)
		topBTomb := activeModalNode(hcTombB.win.pipeline.tree)
		if topBTomb == nil || !topBTomb.overlayCold().faultBoundaryID.Valid() {
			t.Fatalf("Topology B hostBoundaryID tombstone must suppress sibling modal: active=%v", topBTomb)
		}
	})

	t.Run("topology_a_2c_de_2_probe_commit_merge_on_panic_safe_needs_run_and_explicit_exit", func(t *testing.T) {
		t.Parallel()
		plain := NewStyle().Width(100).Height(40).Build()

		// 1. Panicking Computed kept subscribed across forced dismiss via skip clearDeps + commitRecordMergeOnPanic + ovHostSubNeedsRunSafe.
		compBroken := NewState(true)
		showContent := NewState(true)
		probeCount := 0
		comp := NewComputed(func(rc ReadContext) bool {
			if compBroken.Get(rc) {
				panic("computed-still-panicking")
			}
			return showContent.Get(rc)
		})
		contentMode := NewState(0) // 0=computed, 1=When(false), 2=Fragment(), 3=Each(empty), 4=Keyed(nil), 5=WithTheme(nil)
		nestedFuncRuns := 0
		hideHost := NewState(false)
		isModal := NewState(true)
		nilContent := NewState(false)

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Func(func(cx *Cx) Element {
				hidden := hideHost.Get(cx)
				modal := isModal.Get(cx)
				noContent := nilContent.Get(cx)
				var contentFn func(*Cx) Element
				if !noContent {
					contentFn = func(cx2 *Cx) Element {
						if !cx2.app.isVerifyReadOnly() {
							probeCount++
						}
						mode := contentMode.Get(cx2)
						switch mode {
						case 1:
							return When(false, Div().Style(plain))
						case 2:
							return Fragment(Func(func(*Cx) Element { nestedFuncRuns++; return nil }))
						case 3:
							return Each([]int{}, func(int) string { return "" }, func(*Cx, int, int) Element { return Div() })
						case 4:
							return Keyed("k", nil)
						case 5:
							return WithTheme(DarkTheme(), nil)
						default:
							return ErrorBoundary(
								func(cx3 *Cx) Element {
									_ = comp.Get(cx3)
									return Div().Style(plain)
								},
								func(error, func()) Element { return Div().Style(plain) },
							)
						}
					}
				}
				el := Overlay(OverlaySpec{
					Modal:   modal,
					Content: contentFn,
				})
				wrapStyle := NewStyle()
				if hidden {
					wrapStyle = wrapStyle.Hidden(true)
				}
				return Div().Style(wrapStyle.Build()).Child(el)
			}),
		})
		assertNoVerifyErr(t, hc)
		if !hc.ModalActive() {
			t.Fatal("expected Topology A fault modal active")
		}

		// Subscribe the overlay host directly to comp via a first read in contentMode=0 before Escape:
		// To test Computed.depPull panic during ovHostSubNeedsRunSafe directly on ovNode.buildSub,
		// trigger a content func that reads comp directly before returning ErrorBoundary.
		comp2Broken := NewState(true)
		comp2Empty := NewState(false)
		comp2 := NewComputed(func(rc ReadContext) bool {
			if comp2Broken.Get(rc) {
				panic("computed-direct-panic")
			}
			return comp2Empty.Get(rc)
		})
		mode2 := NewState(0) // 0=healthy-with-inner-eb, 1=read-panicking-computed
		probe2Count := 0
		hc2 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				Content: func(cx *Cx) Element {
					if !cx.app.isVerifyReadOnly() {
						probe2Count++
					}
					if mode2.Get(cx) == 0 {
						// Initial frame: subscribe ovNode.buildSub to comp2 via a safe branch, then crash inside inner ErrorBoundary.
						_ = comp2Empty.Get(cx)
						return ErrorBoundary(
							func(*Cx) Element { panic("inner-eb-crash") },
							func(error, func()) Element { return Div().Style(plain) },
						)
					}
					// During forced dismiss probe: read comp2 which panics!
					if comp2.Get(cx) {
						return nil
					}
					return Div().Style(plain)
				},
			}),
		})
		assertNoVerifyErr(t, hc2)
		// First subscribe ovNode.buildSub to comp2 by making comp2 succeed once in a separate dedicated test below;
		// here verify forced dismiss with panicking probe keeps Forced, clean frame skips probe (0 probes), and fixing state wakes to Idle!
		ovNode2 := findOverlayHost(hc2.win.pipeline.tree.rootNode())
		mode2.Set(1)
		dispatchUnflushedKey(hc2.win, KeyEvent{Key: KeyEscape})
		hc2.Settle()
		assertNoVerifyErr(t, hc2)
		if hc2.ModalActive() || ovNode2.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("expected faultDismissForced after panicking probe: active=%v phase=%d", hc2.ModalActive(), ovNode2.overlayCold().faultDismiss)
		}
		// Unrelated clean frame must NOT re-run probe!
		beforeProbe := probe2Count
		hc2.Frame()
		assertNoVerifyErr(t, hc2)
		if probe2Count != beforeProbe {
			t.Fatalf("clean forced frame must skip probe: %d -> %d", beforeProbe, probe2Count)
		}
		// Now verify Fragment() and Each(empty) stay non-empty without executing nested Func!
		contentMode.Set(2)
		dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
		if ovNode.overlayCold().faultDismiss != faultDismissForced || nestedFuncRuns != 0 {
			t.Fatalf("Fragment() must stay Forced without running nested Func: phase=%d nestedFuncRuns=%d", ovNode.overlayCold().faultDismiss, nestedFuncRuns)
		}
		contentMode.Set(3)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if ovNode.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("Each(empty) must stay Forced, got %d", ovNode.overlayCold().faultDismiss)
		}
		// Empty single slots (When(false), Keyed(nil), WithTheme(nil)) reset Forced -> Idle!
		contentMode.Set(1)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if ovNode.overlayCold().faultDismiss != faultDismissIdle {
			t.Fatalf("When(false) must reset Forced -> Idle, got %d", ovNode.overlayCold().faultDismiss)
		}
		// Explicit exits clear Forced unconditionally with 0 probes (Hidden, Modal=false, Content=nil),
		// and Keyed("k", nil) / WithTheme(nil) also reset Forced -> Idle.
		for _, emptyMode := range []int{4, 5} {
			contentMode.Set(0)
			hc.Settle()
			dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
			hc.Settle()
			if ovNode.overlayCold().faultDismiss != faultDismissForced {
				t.Fatalf("expected Forced before emptyMode=%d, got %d", emptyMode, ovNode.overlayCold().faultDismiss)
			}
			contentMode.Set(emptyMode)
			hc.Settle()
			assertNoVerifyErr(t, hc)
			if ovNode.overlayCold().faultDismiss != faultDismissIdle {
				t.Fatalf("emptyMode=%d must reset Forced -> Idle, got %d", emptyMode, ovNode.overlayCold().faultDismiss)
			}
		}
		contentMode.Set(0)
		hc.Settle()
		dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
		hc.Settle()
		if ovNode.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("expected Forced before explicit Hidden exit test, got %d", ovNode.overlayCold().faultDismiss)
		}
		beforeExitProbes := probeCount
		hideHost.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if ovNode.overlayCold().faultDismiss != faultDismissIdle || probeCount != beforeExitProbes {
			t.Fatalf("explicit Hidden exit must clear Forced with 0 probes: phase=%d probes %d->%d", ovNode.overlayCold().faultDismiss, beforeExitProbes, probeCount)
		}
		// Explicit Content==nil and Modal:false exits also clear Forced with 0 probes.
		hideHost.Set(false)
		hc.Settle()
		dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
		hc.Settle()
		beforeExitProbes = probeCount
		nilContent.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if ovNode.overlayCold().faultDismiss != faultDismissIdle || probeCount != beforeExitProbes {
			t.Fatalf("explicit Content==nil exit must clear Forced with 0 probes: phase=%d probes %d->%d", ovNode.overlayCold().faultDismiss, beforeExitProbes, probeCount)
		}
		nilContent.Set(false)
		hc.Settle()
		dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
		hc.Settle()
		isModal.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if ovNode.overlayCold().faultDismiss != faultDismissIdle {
			t.Fatalf("explicit Modal:false exit must clear Forced, got %d", ovNode.overlayCold().faultDismiss)
		}

		// Dedicated D4468 test: Computed panicking inside depPull during ovHostSubNeedsRunSafe + commitRecordMergeOnPanic!
		src := NewState(0)
		panicComp := NewComputed(func(rc ReadContext) int {
			v := src.Get(rc)
			if v == 1 {
				panic("computed-dep-pull-boom")
			}
			return v
		})
		hcComp := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				Content: func(cx *Cx) Element {
					v := panicComp.Get(cx)
					if v == 2 {
						return nil // empty slot releases Forced -> Idle
					}
					return ErrorBoundary(
						func(*Cx) Element { panic("trigger-fault") },
						func(error, func()) Element { return Div().Style(plain) },
					)
				},
			}),
		})
		assertNoVerifyErr(t, hcComp)
		ovComp := findOverlayHost(hcComp.win.pipeline.tree.rootNode())
		// Frame 1 subscribed ovComp.buildSub -> panicComp (version at src=0).
		// Now set src=1 (panicComp will panic on pull!) AND Escape in same turn!
		// processSingleOverlay step 4 skips clearDeps() -> probe calls panicComp.Get -> panics -> commitRecordMergeOnPanic() preserves subscription to panicComp!
		src.Set(1)
		dispatchUnflushedKey(hcComp.win, KeyEvent{Key: KeyEscape})
		hcComp.Settle()
		assertNoVerifyErr(t, hcComp)
		if ovComp.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("expected Forced when probe panics on Computed, got %d", ovComp.overlayCold().faultDismiss)
		}
		// Trigger src=1 -> dirty check on panicComp while still panicking (set a second check via another state or force check):
		// Verify resolveOverlayLogicalWork and ovHostSubNeedsRunSafe safely catch depPull panic without crashing window!
		ovComp.cold.buildSub.state = computedCheck
		if !nodeBuildSubNeedsRunSafe(ovComp, hcComp.app) {
			t.Fatal("nodeBuildSubNeedsRunSafe must return true on catchable depPull panic")
		}
		if !hcComp.win.pipeline.ovHostSubNeedsRunSafe(ovComp) {
			t.Fatal("ovHostSubNeedsRunSafe must return true on catchable depPull panic")
		}
		// Exercise resolveOverlayLogicalWork on Forced clean (returns false & clears subDirtyOverlay) and Forced dirty/check-panic (returns true).
		ovComp.dirty |= subDirtyOverlay
		ovComp.cold.buildSub.state = computedClean
		if resolveOverlayLogicalWork(hcComp.win.pipeline.tree, ovComp) {
			t.Fatal("clean Forced overlay must report false in resolveOverlayLogicalWork")
		}
		ovComp.dirty |= subDirtyOverlay
		ovComp.cold.buildSub.state = computedCheck
		if !resolveOverlayLogicalWork(hcComp.win.pipeline.tree, ovComp) {
			t.Fatal("dirty/panicking Forced overlay must report true in resolveOverlayLogicalWork")
		}
		// Exercise resolveOverlayLogicalWork on Pending overlay (returns true).
		ovComp.overlayCold().faultDismiss = faultDismissPending
		if !resolveOverlayLogicalWork(hcComp.win.pipeline.tree, ovComp) {
			t.Fatal("Pending overlay must report true in resolveOverlayLogicalWork")
		}
		ovComp.overlayCold().faultDismiss = faultDismissForced
		// Fix src=2 so panicComp stops panicking and returns empty slot -> wakes ovComp via preserved subscription and resets Forced -> Idle!
		src.Set(2)
		hcComp.Settle()
		assertNoVerifyErr(t, hcComp)
		if ovComp.overlayCold().faultDismiss != faultDismissIdle {
			t.Fatalf("preserving panicComp subscription via commitRecordMergeOnPanic must wake and reset Forced -> Idle, got %d", ovComp.overlayCold().faultDismiss)
		}
		// Now set src=0 -> modal reopens cleanly!
		src.Set(0)
		hcComp.Settle()
		assertNoVerifyErr(t, hcComp)
		if !hcComp.ModalActive() {
			t.Fatal("modal must reopen after returning to Idle")
		}

		// Verify isUncatchablePanic propagates intact from probeOverlayContentEmpty and nodeBuildSubNeedsRunSafe.
		uncatchableComp := NewComputed(func(rc ReadContext) int {
			_ = src.Get(rc)
			panic(lifecyclePhaseError{op: "test", phase: "build"})
		})
		hcUnc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Modal:   true,
				Content: func(*Cx) Element { return Div().Style(plain) },
			}),
		})
		ovUnc := findOverlayHost(hcUnc.win.pipeline.tree.rootNode())
		ovUnc.overlayCold().spec.content = func(*Cx) Element {
			panic(lifecyclePhaseError{op: "probe", phase: "build"})
		}
		func() {
			defer func() {
				r := recover()
				if r == nil || !isUncatchablePanic(r) {
					t.Fatalf("probeOverlayContentEmpty must propagate uncatchable panic, got %v", r)
				}
			}()
			hcUnc.win.pipeline.probeOverlayContentEmpty(ovUnc, ovUnc.overlayCold(), &overlayRunCtx{baseTheme: hcUnc.app.Theme(), baseDir: LayoutDirectionLeftToRight})
		}()
		ovUnc.cold.buildSub.deps = []depRecord{{dep: &uncatchableComp.core, version: 0}}
		ovUnc.cold.buildSub.state = computedCheck
		func() {
			defer func() {
				r := recover()
				if r == nil || !isUncatchablePanic(r) {
					t.Fatalf("nodeBuildSubNeedsRunSafe must propagate uncatchable panic, got %v", r)
				}
			}()
			nodeBuildSubNeedsRunSafe(ovUnc, hcUnc.app)
		}()
	})
}

func TestOverlayModalR1ReviewRegressions(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("p1_1_topology_a_retry_anchor_defer_sibling_restart_and_phase3_4_refail", func(t *testing.T) {
		t.Parallel()

		// 1. Anchor Defer (Round 1 -> Round 2): modal M declared BEFORE anchor host overlay A.
		// Round 1 defers M (anchorDeferUnbound), builds A, then Round 2 resolves M's anchor.
		anchorRef := NewRef()
		brokenDefer := NewState(true)
		var retryDefer func()
		hostPt := Point{X: 20, Y: 20}
		hcDefer := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal:     true,
					AnchorRef: anchorRef,
					OnDismiss: func(*Cx) {
						brokenDefer.Set(false)
						if retryDefer != nil {
							retryDefer()
						}
					},
					Content: func(cx *Cx) Element {
						return ErrorBoundary(
							func(cx2 *Cx) Element {
								if brokenDefer.Get(cx2) {
									panic("defer-modal-boom")
								}
								return Div().Style(plain).ID("defer-healed")
							},
							func(_ error, retry func()) Element {
								if retryDefer == nil {
									retryDefer = retry
								}
								return Div().Style(plain).ID("defer-fb")
							},
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &hostPt,
					Content: func(*Cx) Element {
						return Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcDefer)
		if !hcDefer.ModalActive() || !activeModalNode(hcDefer.win.pipeline.tree).overlayCold().faultActive {
			t.Fatal("expected deferred-anchor Topology A fault modal active")
		}
		hcDefer.win.sendKey(KeyEvent{Key: KeyEscape})
		hcDefer.Settle()
		assertNoVerifyErr(t, hcDefer)
		if err := hcDefer.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after anchor-defer retry: %v", err)
		}
		topDefer := activeModalNode(hcDefer.win.pipeline.tree)
		if !hcDefer.ModalActive() || topDefer == nil {
			t.Fatal("healed Topology A modal must stay open across Round 1->2 anchor defer")
		}
		if ov := topDefer.overlayCold(); ov.faultActive || ov.faultDismiss != faultDismissIdle {
			t.Fatalf("expected clean idle healthy modal after defer retry, got fault=%v phase=%d",
				ov.faultActive, ov.faultDismiss)
		}
		if _, err := hcDefer.Inspect("defer-healed"); err != nil {
			t.Fatalf("expected healed content mounted: %v", err)
		}

		// 2. Same-frame sibling overlay crash causing needMainRestart after Topology A retry succeeds.
		brokenSib := NewState(true)
		crashSibling := NewState(false)
		var retrySib func()
		sibPt := Point{X: 12, Y: 12}
		hcSib := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					OnDismiss: func(*Cx) {
						brokenSib.Set(false)
						crashSibling.Set(true)
						if retrySib != nil {
							retrySib()
						}
					},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(cx *Cx) Element {
								if brokenSib.Get(cx) {
									panic("sib-modal-boom")
								}
								return Div().Style(plain).ID("sib-modal-healed")
							},
							func(_ error, retry func()) Element {
								if retrySib == nil {
									retrySib = retry
								}
								return Div().Style(plain)
							},
						)
					},
				}),
				ErrorBoundary(
					func(cx *Cx) Element {
						return Overlay(OverlaySpec{
							Position: &sibPt,
							Content: func(cx2 *Cx) Element {
								if crashSibling.Get(cx2) {
									panic("sibling-restart-boom")
								}
								return Div().Style(NewStyle().Width(30).Height(20).Build())
							},
						})
					},
					func(error, func()) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("sib-fb") },
				),
			),
		})
		assertNoVerifyErr(t, hcSib)
		hcSib.win.sendKey(KeyEvent{Key: KeyEscape})
		hcSib.Settle()
		assertNoVerifyErr(t, hcSib)
		if err := hcSib.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after sibling-restart retry: %v", err)
		}
		topSib := activeModalNode(hcSib.win.pipeline.tree)
		if !hcSib.ModalActive() || topSib == nil || topSib.overlayCold().faultActive || topSib.overlayCold().faultDismiss != faultDismissIdle {
			t.Fatalf("healthy retried modal must survive sibling needMainRestart: active=%v top=%v", hcSib.ModalActive(), topSib)
		}
		if _, err := hcSib.Inspect("sib-modal-healed"); err != nil {
			t.Fatalf("expected healed modal content after sibling restart: %v", err)
		}

		// 3a. Topology A retry fails again in Phase 3a Layout (Leaf.Measure panic) -> advances to Forced!
		var retryLay func()
		armLay := NewState(false)
		hcLay := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				OnDismiss: func(*Cx) {
					if retryLay != nil {
						retryLay()
					}
				},
				Content: func(*Cx) Element {
					return Div().Style(plain).Child(
						ErrorBoundary(
							func(cx *Cx) Element {
								if armLay.Get(cx) {
									return Text("lay-retry-crash-armed").ID("lay-retry-leaf")
								}
								return Text("lay-retry-init").ID("lay-retry-leaf")
							},
							func(_ error, retry func()) Element {
								if retryLay == nil {
									retryLay = retry
								}
								return Div().Style(plain)
							},
						),
					)
				},
			}),
		})
		t.Cleanup(hcLay.Close)
		hcLay.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hcLay.win.pipeline.tree.arena.resolve(id)
			if armLay.Peek() && n != nil && n.cold != nil && n.cold.text != nil && n.cold.text.content == "lay-retry-crash-armed" {
				panic("topo-a-layout-refail")
			}
			return layout.Size[float32]{}, false
		}
		armLay.Set(true)
		hcLay.Frame()
		if !hcLay.ModalActive() || !activeModalNode(hcLay.win.pipeline.tree).overlayCold().faultActive {
			t.Fatal("expected Topology A fault modal active after Phase 3a layout crash")
		}
		ovLay := findOverlayHost(hcLay.win.pipeline.tree.rootNode())
		hcLay.win.sendKey(KeyEvent{Key: KeyEscape})
		hcLay.Settle()
		if hcLay.ModalActive() || ovLay.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("Phase 3a layout refail on retry must force-dismiss: active=%v phase=%d",
				hcLay.ModalActive(), ovLay.overlayCold().faultDismiss)
		}

		// 3b. Topology A (Modal -> Div -> ErrorBoundary) Phase 4a Paint crash hits paint_phase.go:670-676,
		// activates Topology A fault modal, and retry refail in Phase 4a advances cleanly to Forced!
		var retryPaint func()
		paintCrashOn := NewState(false)
		paintLeafRef := NewRef()
		hcPaint := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				OnDismiss: func(*Cx) {
					if retryPaint != nil {
						retryPaint()
					}
				},
				Content: func(*Cx) Element {
					return Div().Style(plain).Child(
						ErrorBoundary(
							func(cx *Cx) Element {
								_ = paintCrashOn.Get(cx)
								return Div().Ref(paintLeafRef).Style(NewStyle().Width(60).Height(24).Build()).ID("topo-a-paint-leaf")
							},
							func(_ error, retry func()) Element {
								if retryPaint == nil {
									retryPaint = retry
								}
								return Text("paint-fb")
							},
						),
					)
				},
			}),
		})
		t.Cleanup(hcPaint.Close)
		hcPaint.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if paintCrashOn.Peek() && n.cold != nil && n.cold.ref == paintLeafRef {
				panic("topo-a-paint-boom")
			}
		}
		paintCrashOn.Set(true)
		hcPaint.Frame()
		topPaint := activeModalNode(hcPaint.win.pipeline.tree)
		if !hcPaint.ModalActive() || topPaint == nil || !topPaint.overlayCold().faultActive {
			t.Fatalf("Topology A Phase 4a paint crash must restart and activate fault modal: active=%v top=%v", hcPaint.ModalActive(), topPaint)
		}
		if _, btn := activeFaultEscapeCloseNode(hcPaint.win.pipeline.tree); btn == nil {
			t.Fatal("Topology A Phase 4a fault modal must mount closeBtn")
		}
		hcPaint.win.sendKey(KeyEvent{Key: KeyEscape})
		hcPaint.Settle()
		if hcPaint.ModalActive() || topPaint.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("Phase 4a paint refail on retry must force-dismiss: active=%v phase=%d",
				hcPaint.ModalActive(), topPaint.overlayCold().faultDismiss)
		}
	})

	t.Run("p1_2_reconcile_overlay_content_crash_preserves_tombstone", func(t *testing.T) {
		t.Parallel()
		r1 := NewRef()
		crashM1 := NewState(false)
		m2Pt := Point{X: 16, Y: 16}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(cx *Cx) Element {
								if crashM1.Get(cx) {
									panic("m1-frame2-content-boom")
								}
								return Div().Ref(r1).Style(plain)
							},
						})
					},
					func(error, func()) Element { return Div().Style(plain).ID("m1-synth-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					Scrim:      true,
					TriggerRef: r1,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("m2-sib") },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		crashM1.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
		tree := hc.win.pipeline.tree
		top := activeModalNode(tree)
		if top == nil || !top.overlayCold().faultBoundaryID.Valid() || !top.overlayCold().faultActive {
			t.Fatalf("expected outer EB synthetic fault modal active, got %v", top)
		}
		m2Info, err := hc.Inspect("m2-sib")
		if err != nil {
			t.Fatal(err)
		}
		m2Host := enclosingOverlay(tree.arena.resolve(NodeID(m2Info.NodeID)))
		if m2Host == nil || m2Host.overlayCold().isIndependentModal() || m2Host.overlayCold().ownerModalID != top.id {
			t.Fatalf("M2 must be suppressed by synthetic fault modal %d, got m2=%+v", top.id, m2Host.overlayCold())
		}
	})

	t.Run("p1_3_nested_overlay_surviving_host_and_double_error_boundary_remap", func(t *testing.T) {
		t.Parallel()

		// 1. Topology A: M1 -> EB -> nestedOverlay(rP) crashes -> M1 suppresses root sibling M2(TriggerRef: rP).
		rP := NewRef()
		crashNested := NewState(false)
		nestedPt := Point{X: 10, Y: 10}
		m2Pt := Point{X: 120, Y: 20}
		hcA := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(cx *Cx) Element {
								if crashNested.Get(cx) {
									panic("nested-topo-a-boom")
								}
								return Overlay(OverlaySpec{
									Position: &nestedPt,
									Content:  func(*Cx) Element { return Div().Ref(rP).Style(plain) },
								})
							},
							func(error, func()) Element { return Div().Style(plain).ID("m1-inner-fb") },
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rP,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("m2-topo-a-sib") },
				}),
			),
		})
		assertNoVerifyErr(t, hcA)
		crashNested.Set(true)
		hcA.Frame()
		assertNoVerifyErr(t, hcA)
		if err := hcA.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental Topo A nested tombstone: %v", err)
		}
		treeA := hcA.win.pipeline.tree
		fbInfoA, err := hcA.Inspect("m1-inner-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1Host := enclosingOverlay(treeA.arena.resolve(NodeID(fbInfoA.NodeID)))
		m2InfoA, err := hcA.Inspect("m2-topo-a-sib")
		if err != nil {
			t.Fatal(err)
		}
		m2HostA := enclosingOverlay(treeA.arena.resolve(NodeID(m2InfoA.NodeID)))
		if treeA.activeModalID != m1Host.id || !m1Host.overlayCold().faultActive || m2HostA.overlayCold().ownerModalID != m1Host.id {
			t.Fatalf("surviving host M1 must suppress M2: active=%d m1=%d m2.owner=%d",
				treeA.activeModalID, m1Host.id, m2HostA.overlayCold().ownerModalID)
		}

		// 2a. Topology B double-error cascade in Phase 1 (callInBoundary): OuterEB -> InnerEB -> M1(r1)
		// InnerEB body panics AND InnerEB fallback panics -> remaps tombstone hostBoundaryID to OuterEB!
		r1P1 := NewRef()
		crashDoubleP1 := NewState(false)
		hcP1 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(cx *Cx) Element {
								if crashDoubleP1.Get(cx) {
									panic("inner-p1-boom")
								}
								return Overlay(OverlaySpec{
									Modal:   true,
									Scrim:   true,
									Content: func(*Cx) Element { return Div().Ref(r1P1).Style(plain) },
								})
							},
							func(error, func()) Element { panic("inner-p1-fallback-boom") },
						)
					},
					func(error, func()) Element { return Div().Style(plain).ID("outer-p1-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: r1P1,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("m2-p1-sib") },
				}),
			),
		})
		assertNoVerifyErr(t, hcP1)
		crashDoubleP1.Set(true)
		hcP1.Frame()
		assertNoVerifyErr(t, hcP1)
		if err := hcP1.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental Phase 1 double-error remap: %v", err)
		}
		treeP1 := hcP1.win.pipeline.tree
		outerTopP1 := activeModalNode(treeP1)
		m2InfoP1, err := hcP1.Inspect("m2-p1-sib")
		if err != nil {
			t.Fatal(err)
		}
		m2HostP1 := enclosingOverlay(treeP1.arena.resolve(NodeID(m2InfoP1.NodeID)))
		if outerTopP1 == nil || !outerTopP1.overlayCold().faultBoundaryID.Valid() || m2HostP1.overlayCold().ownerModalID != outerTopP1.id {
			t.Fatalf("Phase 1 double-error remap must suppress M2 via OuterEB: top=%v m2.owner=%d",
				outerTopP1, m2HostP1.overlayCold().ownerModalID)
		}

		// 2b. Topology B double-error cascade in Phase 3c (recoverBoundaryTx) + P1-8 multi-element Fragment fallback:
		// M1.Content panics -> InnerEB fallback returns Fragment(Div, Div) -> unwrapSingleSlot panics -> bubbles to OuterEB!
		r1P3 := NewRef()
		crashDoubleP3 := NewState(false)
		hcP3 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Overlay(OverlaySpec{
									Modal: true,
									Scrim: true,
									Content: func(cx *Cx) Element {
										if crashDoubleP3.Get(cx) {
											panic("inner-p3-content-boom")
										}
										return Div().Ref(r1P3).Style(plain)
									},
								})
							},
							func(error, func()) Element {
								return Fragment(Div().Style(plain), Div().Style(plain))
							},
						)
					},
					func(error, func()) Element { return Div().Style(plain).ID("outer-p3-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: r1P3,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("m2-p3-sib") },
				}),
			),
		})
		assertNoVerifyErr(t, hcP3)
		crashDoubleP3.Set(true)
		hcP3.Frame()
		assertNoVerifyErr(t, hcP3)
		if err := hcP3.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental Phase 3c double-error Fragment remap: %v", err)
		}
		treeP3 := hcP3.win.pipeline.tree
		outerTopP3 := activeModalNode(treeP3)
		m2InfoP3, err := hcP3.Inspect("m2-p3-sib")
		if err != nil {
			t.Fatal(err)
		}
		m2HostP3 := enclosingOverlay(treeP3.arena.resolve(NodeID(m2InfoP3.NodeID)))
		if outerTopP3 == nil || !outerTopP3.overlayCold().faultBoundaryID.Valid() || m2HostP3.overlayCold().ownerModalID != outerTopP3.id {
			t.Fatalf("Phase 3c double-error remap must suppress M2 via OuterEB: top=%v m2.owner=%d",
				outerTopP3, m2HostP3.overlayCold().ownerModalID)
		}
	})

	t.Run("p1_4_transitive_sticky_fault_closure_and_decl_order_invariance", func(t *testing.T) {
		t.Parallel()

		// 1. Multi-hop transitive chain: B(Modal, TriggerRef: refA) -> A(Modal, TriggerRef: ref1) -> F1(fault unmounts ref1).
		// On frame 3 (steady state, empty frame tombstones), B's refA is still live, so B relies on single-pass BFS
		// expanding B -> A -> stickyFaultEdge[A](F1).
		ref1, refA := NewRef(), NewRef()
		crashF1 := NewState(false)
		tick := NewState(0)
		pA, pB := Point{X: 20, Y: 20}, Point{X: 140, Y: 20}
		hcChain := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Column(
					Overlay(OverlaySpec{
						Modal:      true,
						TriggerRef: refA,
						Position:   &pB,
						Content:    func(*Cx) Element { return Div().Style(plain).ID("chain-b") },
					}),
					Overlay(OverlaySpec{
						Modal:      true,
						TriggerRef: ref1,
						Position:   &pA,
						Content:    func(*Cx) Element { return Div().Ref(refA).Style(plain).ID("chain-a") },
					}),
					Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(cx2 *Cx) Element {
									if crashF1.Get(cx2) {
										panic("f1-chain-boom")
									}
									return Div().Ref(ref1).Style(plain)
								},
								func(error, func()) Element { return Div().Style(plain).ID("chain-f1") },
							)
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hcChain)
		crashF1.Set(true)
		hcChain.Frame()
		assertNoVerifyErr(t, hcChain)
		// Frame 3: steady-state frame with no tombstones; trigger slow path via root rebuild.
		tick.Set(1)
		hcChain.Frame()
		assertNoVerifyErr(t, hcChain)
		if err := hcChain.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental on frame 3 chain: %v", err)
		}
		tChain := hcChain.win.pipeline.tree
		f1Info, _ := hcChain.Inspect("chain-f1")
		aInfo, _ := hcChain.Inspect("chain-a")
		bInfo, _ := hcChain.Inspect("chain-b")
		f1Ov := enclosingOverlay(tChain.arena.resolve(NodeID(f1Info.NodeID)))
		aOv := enclosingOverlay(tChain.arena.resolve(NodeID(aInfo.NodeID)))
		bOv := enclosingOverlay(tChain.arena.resolve(NodeID(bInfo.NodeID)))
		if tChain.activeModalID != f1Ov.id || aOv.overlayCold().ownerModalID != f1Ov.id || bOv.overlayCold().ownerModalID != f1Ov.id || bOv.overlayCold().isIndependentModal() {
			t.Fatalf("transitive sticky closure B->A->F1 failed: active=%d f1=%d a.owner=%d b.owner=%d b.indep=%v",
				tChain.activeModalID, f1Ov.id, aOv.overlayCold().ownerModalID, bOv.overlayCold().ownerModalID, bOv.overlayCold().isIndependentModal())
		}

		// 2. Declaration order [C, F2, F1] with staggered crashes:
		// Frame 2: F2 crashes (unmounts refF2) -> C owned by F2.
		// Frame 3: F1 crashes (unmounts ref1) -> F2 suppressed by F1 via tombstone, and C (declared first!)
		// traverses C -> stickyFaultEdge[C](F2) -> tombstone(F1) to attach to F1 without escaping!
		refF1, refF2 := NewRef(), NewRef()
		crashOrdF2 := NewState(false)
		crashOrdF1 := NewState(false)
		pC, pF2 := Point{X: 10, Y: 10}, Point{X: 130, Y: 10}
		hcOrd := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: refF2,
					Position:   &pC,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("ord-c") },
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: refF1,
					Position:   &pF2,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(cx *Cx) Element {
								if crashOrdF2.Get(cx) {
									panic("ord-f2-boom")
								}
								return Div().Ref(refF2).Style(plain)
							},
							func(error, func()) Element { return Div().Style(plain).ID("ord-f2") },
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(cx *Cx) Element {
								if crashOrdF1.Get(cx) {
									panic("ord-f1-boom")
								}
								return Div().Ref(refF1).Style(plain)
							},
							func(error, func()) Element { return Div().Style(plain).ID("ord-f1") },
						)
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcOrd)
		crashOrdF2.Set(true)
		hcOrd.Frame()
		assertNoVerifyErr(t, hcOrd)
		crashOrdF1.Set(true)
		hcOrd.Frame()
		assertNoVerifyErr(t, hcOrd)
		if err := hcOrd.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental on [C, F2, F1] staggered crash: %v", err)
		}
		tOrd := hcOrd.win.pipeline.tree
		cOrdInfo, _ := hcOrd.Inspect("ord-c")
		f2OrdInfo, _ := hcOrd.Inspect("ord-f2")
		f1OrdInfo, _ := hcOrd.Inspect("ord-f1")
		cOrdOv := enclosingOverlay(tOrd.arena.resolve(NodeID(cOrdInfo.NodeID)))
		f2OrdOv := enclosingOverlay(tOrd.arena.resolve(NodeID(f2OrdInfo.NodeID)))
		f1OrdOv := enclosingOverlay(tOrd.arena.resolve(NodeID(f1OrdInfo.NodeID)))
		if tOrd.activeModalID != f1OrdOv.id || !f1OrdOv.overlayCold().faultActive ||
			f2OrdOv.overlayCold().faultActive || f2OrdOv.overlayCold().ownerModalID != f1OrdOv.id ||
			cOrdOv.overlayCold().isIndependentModal() || cOrdOv.overlayCold().ownerModalID != f1OrdOv.id {
			t.Fatalf("[C, F2, F1] order-invariance failed: active=%d f1=%d f2=(fault=%v owner=%d) c=(indep=%v owner=%d)",
				tOrd.activeModalID, f1OrdOv.id,
				f2OrdOv.overlayCold().faultActive, f2OrdOv.overlayCold().ownerModalID,
				cOrdOv.overlayCold().isIndependentModal(), cOrdOv.overlayCold().ownerModalID)
		}
	})

	t.Run("p1_6_topology_b_ondismiss_sync_hidden_clears_forced_lock", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		hideOuter := NewState(false)
		hideOnDismiss := NewState(true)
		fallbackCalls := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  320,
			Height: 240,
			Root: Func(func(cx *Cx) Element {
				wrap := NewStyle()
				if hideOuter.Get(cx) {
					wrap = wrap.Hidden(true)
				}
				return Div().Style(wrap.Build()).Child(
					ErrorBoundary(
						func(*Cx) Element {
							return Overlay(OverlaySpec{
								Modal: true,
								Scrim: true,
								OnDismiss: func(*Cx) {
									if hideOnDismiss.Peek() {
										hideOuter.Set(true)
									}
								},
								Content: func(*Cx) Element { panic("topo-b-hide-boom") },
							})
						},
						func(error, func()) Element {
							if !app.isVerifyReadOnly() {
								fallbackCalls++
							}
							return Div().Style(plain).ID("topo-b-hide-fb")
						},
					),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		if !hc.ModalActive() || fallbackCalls != 1 {
			t.Fatalf("expected Topology B fault modal active with 1 fallback call, got active=%v calls=%d", hc.ModalActive(), fallbackCalls)
		}
		bn := findFirstKind(hc.win.pipeline.tree.rootNode(), kindErrorBoundary)
		if bn == nil || bn.boundaryCold().faultModal == nil {
			t.Fatal("expected boundary with faultModal")
		}
		// Escape invokes onDismiss -> synchronously sets outer ancestor Hidden(true).
		// Must settle in a single frame without rerunning fallback or leaving dirty bits!
		hc.win.sendKey(KeyEvent{Key: KeyEscape})
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if hc.win.pipeline.hasFrameWork() {
			t.Fatal("Topology B sync hidden exit must converge in 1 frame (!hasFrameWork)")
		}
		if fallbackCalls != 1 {
			t.Fatalf("Pending -> Hidden explicit exit must not rerun fallback: calls=%d want 1", fallbackCalls)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after Topology B sync hidden exit: %v", err)
		}
		if hc.ModalActive() {
			t.Fatal("hidden Topology B fault modal must be inactive")
		}
		if got := bn.boundaryCold().faultModal.dismissPhase; got != faultDismissIdle {
			t.Fatalf("sync Hidden(true) inside onDismiss must clear dismissPhase to Idle, got %d", got)
		}
		// Unhiding outer ancestor must restore Topology B fault modal via lazy fallback rebuild!
		hideOuter.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after unhiding Topology B modal: %v", err)
		}
		if !hc.ModalActive() || fallbackCalls != 2 {
			t.Fatalf("unhiding outer ancestor must rebuild fallback (calls=%d want 2) and restore modal (active=%v)", fallbackCalls, hc.ModalActive())
		}
		if _, btn := activeFaultEscapeCloseNode(hc.win.pipeline.tree); btn == nil || btn.bounds.Empty() {
			t.Fatalf("restored Topology B fault modal must mount closeBtn, got %v", btn)
		}
		// Now escape with no-op onDismiss -> Pending -> Forced must NOT rerun fallback and keeps a 0-child inactive synth host.
		hideOnDismiss.Set(false)
		hc.win.sendKey(KeyEvent{Key: KeyEscape})
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if hc.win.pipeline.hasFrameWork() {
			t.Fatal("Topology B Pending -> Forced must converge in 1 frame (!hasFrameWork)")
		}
		if fallbackCalls != 2 {
			t.Fatalf("Pending -> Forced must not rerun fallback: calls=%d want 2", fallbackCalls)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after Topology B Forced dismiss: %v", err)
		}
		if hc.ModalActive() || bn.boundaryCold().faultModal.dismissPhase != faultDismissForced || len(bn.children) != 1 {
			t.Fatalf("no-op onDismiss must force-dismiss and keep 0-child inactive synth host: active=%v phase=%d children=%d",
				hc.ModalActive(), bn.boundaryCold().faultModal.dismissPhase, len(bn.children))
		}
		forcedSynth := bn.children[0]
		if !forcedSynth.isOverlayHost() || forcedSynth.overlayCold().state != overlayInactive || len(forcedSynth.children) != 0 {
			t.Fatalf("expected 0-child overlayInactive synthetic host under bn.children[0], got kind=%v state=%v children=%d",
				forcedSynth.kind, forcedSynth.overlayCold().state, len(forcedSynth.children))
		}
	})

	t.Run("p1_8_commit_record_merge_new_dep_and_trigger_node_anchor_ref_tombstones", func(t *testing.T) {
		t.Parallel()

		// 1. commitRecordMergeOnPanic subscribes a brand-new State read BEFORE panic (hits tree.go:146-149)
		// and updating that new State wakes the forced probe back to Idle!
		enterProbe := NewState(false)
		newWakeDep := NewState(false)
		hcMerge := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				Content: func(cx *Cx) Element {
					if !enterProbe.Get(cx) {
						return ErrorBoundary(
							func(*Cx) Element { panic("initial-topo-a-fault") },
							func(error, func()) Element { return Div().Style(plain) },
						)
					}
					// Only read newWakeDep during probe (NOT read during frame 1) -> hits !updated branch!
					if newWakeDep.Get(cx) {
						return nil
					}
					panic("probe-boom-after-new-state")
				},
			}),
		})
		assertNoVerifyErr(t, hcMerge)
		ovMerge := findOverlayHost(hcMerge.win.pipeline.tree.rootNode())
		enterProbe.Set(true)
		dispatchUnflushedKey(hcMerge.win, KeyEvent{Key: KeyEscape})
		hcMerge.Settle()
		assertNoVerifyErr(t, hcMerge)
		if ovMerge.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("expected Forced after panicking probe, got %d", ovMerge.overlayCold().faultDismiss)
		}
		// Now mutate ONLY the newly-subscribed State -> must wake probe and reset Forced -> Idle!
		newWakeDep.Set(true)
		hcMerge.Settle()
		assertNoVerifyErr(t, hcMerge)
		if ovMerge.overlayCold().faultDismiss != faultDismissIdle {
			t.Fatalf("modifying new State merged on panic must wake probe to Idle, got %d", ovMerge.overlayCold().faultDismiss)
		}

		// 2. TriggerNode + AnchorRef + AnchorNode same-frame tombstones (hits overlay_phase.go:1692-1698, 1712-1725, 1750-1770).
		anchorTombRef := NewRef()
		crashHost := NewState(false)
		trigNodeID := NewState(NodeID(0))
		anchorNodeID := NewState(NodeID(0))
		pTN := Point{X: 10, Y: 10}
		pAR := Point{X: 120, Y: 10}
		pAN := Point{X: 230, Y: 10}
		hcTomb := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				tn := trigNodeID.Get(cx)
				an := anchorNodeID.Get(cx)
				var sibTN, sibAN Element
				if tn.Valid() {
					sibTN = Overlay(OverlaySpec{
						Modal:       true,
						TriggerNode: tn,
						Position:    &pTN,
						Content:     func(*Cx) Element { return Div().Style(plain).ID("sib-trig-node") },
					})
				}
				if an.Valid() {
					sibAN = Overlay(OverlaySpec{
						Modal:      true,
						AnchorNode: an,
						Position:   &pAN,
						Content:    func(*Cx) Element { return Div().Style(plain).ID("sib-anchor-node") },
					})
				}
				return Column(
					Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(cx2 *Cx) Element {
									if crashHost.Get(cx2) {
										panic("tomb-host-boom")
									}
									return Column(
										Div().Style(plain).ID("tomb-trig-target"),
										Div().Ref(anchorTombRef).Style(plain).ID("tomb-anchor-target"),
									)
								},
								func(error, func()) Element { return Div().Style(plain).ID("tomb-host-fb") },
							)
						},
					}),
					sibTN,
					Overlay(OverlaySpec{
						Modal:     true,
						AnchorRef: anchorTombRef,
						Position:  &pAR,
						Content:   func(*Cx) Element { return Div().Style(plain).ID("sib-anchor-ref") },
					}),
					sibAN,
				)
			}),
		})
		assertNoVerifyErr(t, hcTomb)
		tnInfo, err := hcTomb.Inspect("tomb-trig-target")
		if err != nil {
			t.Fatal(err)
		}
		anInfo, err := hcTomb.Inspect("tomb-anchor-target")
		if err != nil {
			t.Fatal(err)
		}
		trigNodeID.Set(NodeID(tnInfo.NodeID))
		anchorNodeID.Set(NodeID(anInfo.NodeID))
		hcTomb.Frame()
		assertNoVerifyErr(t, hcTomb)
		// Crash host -> unmounts tomb-trig-target & tomb-anchor-target; all three siblings must attach via tombstones!
		crashHost.Set(true)
		hcTomb.Frame()
		assertNoVerifyErr(t, hcTomb)
		if err := hcTomb.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental on TriggerNode/AnchorRef/AnchorNode tombstones: %v", err)
		}
		tTomb := hcTomb.win.pipeline.tree
		hostFBInfo, _ := hcTomb.Inspect("tomb-host-fb")
		hostOv := enclosingOverlay(tTomb.arena.resolve(NodeID(hostFBInfo.NodeID)))
		for _, idName := range []string{"sib-trig-node", "sib-anchor-ref", "sib-anchor-node"} {
			info, err := hcTomb.Inspect(idName)
			if err != nil {
				t.Fatalf("inspect %s: %v", idName, err)
			}
			sibOv := enclosingOverlay(tTomb.arena.resolve(NodeID(info.NodeID)))
			if sibOv.overlayCold().isIndependentModal() || sibOv.overlayCold().ownerModalID != hostOv.id {
				t.Fatalf("sibling %s must be suppressed by host %d via tombstone, got indep=%v owner=%d",
					idName, hostOv.id, sibOv.overlayCold().isIndependentModal(), sibOv.overlayCold().ownerModalID)
			}
		}
	})

	t.Run("p2_1_p2_4_p2_5_sync_frame_no_paint_pingpong_and_retried_sub_boundary", func(t *testing.T) {
		t.Parallel()

		// P2-1: runSyncFrame imports Phase 1 fault tracking (both purgedRefHosts tombstone AND recoveredFaultBoundaries).
		syncRef := NewRef()
		syncCrash := NewState(false)
		var syncRetry func()
		sibPt := Point{X: 10, Y: 10}
		appSync := NewApp()
		treeSync := newTreeStore(appSync)
		pipeSync := newFramePipeline(treeSync, nil)
		rootSync := Column(
			ErrorBoundary(
				func(cx *Cx) Element {
					if syncCrash.Get(cx) {
						panic("sync-frame-p1-boom")
					}
					return Overlay(OverlaySpec{
						Modal:   true,
						Scrim:   true,
						Content: func(*Cx) Element { return Div().Ref(syncRef).Style(plain) },
					})
				},
				func(_ error, retry func()) Element {
					if syncRetry == nil {
						syncRetry = retry
					}
					return Div().Style(plain)
				},
			),
			Overlay(OverlaySpec{
				Modal:      true,
				TriggerRef: syncRef,
				Position:   &sibPt,
				Content:    func(*Cx) Element { return Div().Style(plain).ID("sync-sib") },
			}),
		)
		pipeSync.runSyncFrame(rootSync, 400, 300, 1)
		syncCrash.Set(true)
		pipeSync.runSyncFrame(rootSync, 400, 300, 1)
		topSync := activeModalNode(treeSync)
		if topSync == nil || !topSync.overlayCold().faultBoundaryID.Valid() {
			t.Fatalf("runSyncFrame must activate synthetic fault modal, got %v", topSync)
		}
		sibSyncNode := treeSync.arena.resolve(treeSync.ids.resolveByPath("sync-sib"))
		sibSyncOv := enclosingOverlay(sibSyncNode)
		if sibSyncOv == nil || sibSyncOv.overlayCold().ownerModalID != topSync.id {
			t.Fatalf("runSyncFrame must import Phase 1 purgedRefHosts to suppress sibling, got owner=%v want %d", sibSyncOv, topSync.id)
		}
		// Now heal via retry() under runSyncFrame -> recoveredFaultBoundaries must clear b.faultModal to nil!
		syncCrash.Set(false)
		syncRetry()
		pipeSync.runSyncFrame(rootSync, 400, 300, 1)
		syncBN := findFirstKind(treeSync.rootNode(), kindErrorBoundary)
		if syncBN.boundaryCold().faultModal != nil {
			t.Fatalf("runSyncFrame must import recoveredFaultBoundaries and clear faultModal, got %+v", syncBN.boundaryCold().faultModal)
		}

		// P2-4: empty-content (nil fallback) fault modal must NOT trigger cross-frame paint ping-pong
		// even when an unrelated sibling overlay change forces runOverlaySlowPath + layoutAndPlaceOverlayCore!
		unrelated := NewState(0)
		hcPing := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal:   true,
							Scrim:   true,
							Content: func(*Cx) Element { panic("empty-fb-boom") },
						})
					},
					func(error, func()) Element { return nil },
				),
				Func(func(cx *Cx) Element {
					_ = unrelated.Get(cx)
					// Inactive sibling overlay forces runOverlaySlowPath without visually modifying the scene.
					return Overlay(OverlaySpec{Content: nil})
				}),
			),
		})
		assertNoVerifyErr(t, hcPing)
		if _, btn := activeFaultEscapeCloseNode(hcPing.win.pipeline.tree); btn == nil || btn.bounds.Empty() {
			t.Fatalf("expected centered closeBtn on nil-fallback fault modal, got %v", btn)
		}
		paintsBefore := hcPing.Counters().Paints
		unrelated.Set(1)
		hcPing.Frame()
		assertNoVerifyErr(t, hcPing)
		unrelated.Set(2)
		hcPing.Frame()
		assertNoVerifyErr(t, hcPing)
		if paintsAfter := hcPing.Counters().Paints; paintsAfter != paintsBefore {
			t.Fatalf("empty-content fault modal must not ping-pong repaints on unrelated frames: %d -> %d", paintsBefore, paintsAfter)
		}

		// P2-5: nested sub-boundary retries to healthy non-modal in same frame as sibling crashes outer boundary
		// -> OuterEB must NOT recapture stale subB.faultModal because subB.failed == false!
		innerBroken := NewState(true)
		outerSibCrash := NewState(false)
		var innerRetry func()
		hcSub := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					sibCrash := outerSibCrash.Get(cx)
					return Column(
						ErrorBoundary(
							func(cx2 *Cx) Element {
								if innerBroken.Get(cx2) {
									return Overlay(OverlaySpec{
										Modal:   true,
										Scrim:   true,
										Content: func(*Cx) Element { panic("inner-sub-boom") },
									})
								}
								return Div().Style(plain)
							},
							func(_ error, retry func()) Element {
								if innerRetry == nil {
									innerRetry = retry
								}
								return Div().Style(plain)
							},
						),
						Func(func(*Cx) Element {
							if sibCrash {
								panic("outer-sibling-boom")
							}
							return Div().Style(plain)
						}),
					)
				},
				func(error, func()) Element { return Div().Style(plain).ID("outer-plain-fb") },
			),
		})
		assertNoVerifyErr(t, hcSub)
		if !hcSub.ModalActive() {
			t.Fatal("expected inner sub-boundary fault modal active initially")
		}
		innerBroken.Set(false)
		innerRetry()
		outerSibCrash.Set(true)
		hcSub.Frame()
		assertNoVerifyErr(t, hcSub)
		if err := hcSub.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental on P2-5 retried sub-boundary: %v", err)
		}
		outerBN := hcSub.win.pipeline.tree.rootNode()
		if outerBN.boundaryCold().faultModal != nil || hcSub.ModalActive() {
			t.Fatalf("outer boundary must NOT recapture stale faultModal from retried healthy sub-boundary: fm=%+v active=%v",
				outerBN.boundaryCold().faultModal, hcSub.ModalActive())
		}
	})
}
