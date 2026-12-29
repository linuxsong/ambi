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

	t.Run("whitebox_unflushed_zero_frame_idempotency_topology_a", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		l4EscHits := 0
		escAct := NewAction("modal.zeroframe.topology_a", Interact)
		app.RegisterActions(escAct)
		app.On(escAct.Handle(func(*Cx) error { l4EscHits++; return nil }))
		_ = app.BindKeys(Keystroke{Key: KeyEscape}.Bind(escAct))

		dismissHits := 0
		bgClicks := 0
		makeRoot := func() Element {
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

	t.Run("retry_keeps_zero_frame_pending_lock_until_next_frame_commit", func(t *testing.T) {
		t.Parallel()
		for _, stayBroken := range []bool{false, true} {
			name := "topoA_recovers"
			if stayBroken {
				name = "topoA_still_broken"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				crash := NewState(true)
				dismissHits := 0
				var retryRef func()
				makeRoot := func() Element {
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

func TestOverlayFaultModalTopologyAProbeAndCommitMergeOnPanic(t *testing.T) {
	t.Parallel()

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

	t.Run("p1_3_nested_overlay_surviving_host_tombstone", func(t *testing.T) {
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
}

func TestEnclosingErrorBoundaryUnmountsInnerModalRestoresFocusAndRendersFallback(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	type phaseCase struct {
		name      string
		useHook   bool
		hookLabel string
	}
	cases := []phaseCase{
		{name: "phase1_eb_body"},
		{name: "phase1_overlay_content"},
		{name: "phase2_main_style"},
		{name: "phase2_style"},
		{name: "phase3a_main_layout", useHook: true, hookLabel: "outer-eb-main-measure-armed"},
		{name: "phase3c_overlay_layout", useHook: true, hookLabel: "outer-eb-modal-measure-armed"},
		{name: "phase4a_main_paint"},
		{name: "phase4a_paint"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			makeCaseRoot := func(
				showModal, crash *State[bool],
				tick *State[int],
				triggerRef *Ref,
				bgScrollCtrl *ScrollController,
				onBgClick func(),
				onBgSpace func(),
				onDismiss func(),
			) Element {
				styleCrashBg := NewComputed(func(rc ReadContext) Color {
					if crash.Get(rc) {
						panic("outer-eb-phase2-style-boom")
					}
					return ColorSurface
				})
				return Func(func(cx *Cx) Element {
					_ = tick.Get(cx)
					open := showModal.Get(cx)
					return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
						Div().Ref(triggerRef).Focusable(true).ID("bg-trigger").
							Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(28).Build()).
							OnClick(func(*Cx) { onBgClick() }).
							OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
								if ev.Key == KeySpace {
									onBgSpace()
									return true
								}
								return false
							}),
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: bgScrollCtrl,
							Child:      Div().Style(NewStyle().Width(80).Height(320).Build()),
						}).ID("bg-scroll").Style(NewStyle().Absolute().Left(10).Top(50).Width(80).Height(80).Build()),
						Div().ID("eb-slot").Style(NewStyle().Absolute().Left(120).Top(10).Width(140).Height(60).Build()).Child(
							ErrorBoundary(
								func(ebCx *Cx) Element {
									if tc.name == "phase1_eb_body" && crash.Get(ebCx) {
										panic("outer-eb-phase1-body-boom")
									}
									var mainProbe Element
									switch tc.name {
									case "phase2_main_style":
										mainProbe = Div().Style(NewStyle().Width(20).Height(20).Build()).
											Paint(PaintBindings{Background: styleCrashBg})
									case "phase3a_main_layout":
										label := "outer-eb-main-measure-init"
										if crash.Get(ebCx) {
											label = tc.hookLabel
										}
										mainProbe = Text(label).ID("main-measure-probe")
									case "phase4a_main_paint":
										mainProbe = Canvas(func(p *Painter) {
											if crash.Get(p) {
												panic("outer-eb-phase4a-main-canvas-boom")
											}
										}).Style(NewStyle().Width(20).Height(20).Build())
									}
									var modalEl Element
									if open {
										modalEl = Overlay(OverlaySpec{
											Modal:        true,
											Scrim:        true,
											FocusOnOpen:  true,
											RestoreFocus: true,
											TriggerRef:   triggerRef,
											OnDismiss: func(*Cx) {
												onDismiss()
											},
											Content: func(ovCx *Cx) Element {
												if tc.name == "phase1_overlay_content" && crash.Get(ovCx) {
													panic("outer-eb-phase1-overlay-content-boom")
												}
												btn := Div().Focusable(true).ID("modal-inner-btn").Style(plain)
												switch tc.name {
												case "phase2_style":
													return Column(
														btn,
														Div().Style(plain).Paint(PaintBindings{Background: styleCrashBg}),
													)
												case "phase3c_overlay_layout":
													label := "outer-eb-modal-measure-init"
													if crash.Get(ovCx) {
														label = tc.hookLabel
													}
													return Column(btn, Text(label).ID("modal-measure-probe"))
												case "phase4a_paint":
													return Column(
														btn,
														Canvas(func(p *Painter) {
															if crash.Get(p) {
																panic("outer-eb-phase4a-canvas-boom")
															}
														}).Style(NewStyle().Width(40).Height(20).Build()),
													)
												default:
													return btn
												}
											},
										})
									}
									return Column(mainProbe, modalEl)
								},
								func(error, func()) Element {
									return Div().ID("outer-eb-fallback").Style(NewStyle().Width(120).Height(40).Build())
								},
							),
						),
					)
				})
			}

			showModal := NewState(false)
			crash := NewState(false)
			tick := NewState(0)

			triggerRef := NewRef()
			bgScrollCtrl := NewScrollController()
			bgClicks := 0
			bgKeys := 0
			dismissCalls := 0

			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:  400,
				Height: 300,
				Root: makeCaseRoot(
					showModal, crash, tick, triggerRef, bgScrollCtrl,
					func() { bgClicks++ },
					func() { bgKeys++ },
					func() { dismissCalls++ },
				),
			})
			assertNoVerifyErr(t, hc)

			// 1. Focus background trigger and open inner modal.
			trigInfo, err := hc.Inspect("bg-trigger")
			if err != nil {
				t.Fatal(err)
			}
			hc.win.sendKey(KeyEvent{Key: KeyTab})
			hc.Settle()
			assertNoVerifyErr(t, hc)
			if hc.FocusedNode() != trigInfo.NodeID {
				t.Fatalf("expected bg-trigger %d focused before modal open, got %d", trigInfo.NodeID, hc.FocusedNode())
			}

			showModal.Set(true)
			hc.Settle()
			assertNoVerifyErr(t, hc)
			if !hc.ModalActive() {
				t.Fatal("expected inner modal active before outer boundary crash")
			}
			modalBtnInfo, err := hc.Inspect("modal-inner-btn")
			if err != nil {
				t.Fatal(err)
			}
			if hc.FocusedNode() != modalBtnInfo.NodeID {
				t.Fatalf("expected FocusOnOpen to move focus to modal-inner-btn %d, got %d", modalBtnInfo.NodeID, hc.FocusedNode())
			}

			// Verify modal blocks background click and scroll while active.
			scrollInfo, err := hc.Inspect("bg-scroll")
			if err != nil {
				t.Fatal(err)
			}
			hc.SendWheel(corebridge.WheelInput{
				PositionX: scrollInfo.Bounds.X + 10,
				PositionY: scrollInfo.Bounds.Y + 10,
				DeltaY:    40,
			})
			hc.Settle()
			if bgScrollCtrl.Offset().Y != 0 {
				t.Fatalf("active modal must block background scroll, got offset=%+v", bgScrollCtrl.Offset())
			}

			// 2. Trigger outer ErrorBoundary failure across the target phase.
			if tc.useHook {
				// Whitebox crash-frame Oracle parity: capture pre-crash tree snapshot, inject equivalent
				// leafMeasureHook on both the incremental main pipeline and the full-rebuild reference
				// pipeline, and verify zero compareTreesAndScenesWithMode mismatch on the crash frame itself.
				wbShow := NewState(false)
				wbCrash := NewState(false)
				wbTick := NewState(0)
				wbTrigRef := NewRef()
				wbScroll := NewScrollController()
				hcWB := newTestHeadless(t, corebridge.HeadlessConfig{
					Width:                400,
					Height:               300,
					Scale:                1,
					ManualClock:          true,
					VerifyIncremental:    false,
					VerifyIncrementalSet: true,
					Root: makeCaseRoot(
						wbShow, wbCrash, wbTick, wbTrigRef, wbScroll,
						func() {}, func() {}, func() {},
					),
				})
				t.Cleanup(hcWB.Close)
				hcWB.win.sendKey(KeyEvent{Key: KeyTab})
				hcWB.Settle()
				wbShow.Set(true)
				hcWB.Settle()

				wbPipe := hcWB.win.pipeline
				preTree := clonePreFrameTree(wbPipe.tree)
				wbMainTripped := false
				wbPipe.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
					n := wbPipe.tree.arena.resolve(id)
					if wbCrash.Peek() && n != nil && n.cold != nil && n.cold.text != nil && n.cold.text.content == tc.hookLabel {
						wbMainTripped = true
						panic("outer-eb-" + tc.name + "-boom")
					}
					return layout.Size[float32]{}, false
				}
				wbRefTripped := false
				preTree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
					n := preTree.arena.resolve(id)
					if wbCrash.Peek() && n != nil && n.cold != nil && n.cold.text != nil && n.cold.text.content == tc.hookLabel {
						wbRefTripped = true
						panic("outer-eb-" + tc.name + "-boom")
					}
					return layout.Size[float32]{}, false
				}

				wbScale := normalizeScale(wbPipe.viewScale)
				wbNow := wbPipe.oracleNow()
				wbApp := wbPipe.tree.app
				wbCrash.Set(true)
				wbPipe.prepareFrameRecoveryState()
				wbPipe.now = wbNow
				wbTape := newVerifyBuildTape()
				wbPipe.oracle = &frameOracleRun{tape: wbTape}
				mainPresentSt := presentRestartState{
					width:     wbPipe.viewWidth,
					height:    wbPipe.viewHeight,
					scale:     wbScale,
					baseTheme: wbApp.Theme(),
					baseDir:   wbPipe.tree.effectiveLayoutDir(),
				}
				if root := wbPipe.tree.rootNode(); root == nil || wbPipe.tree.rootSub.needsRun(wbApp) || root.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
					mainBaseCx := wbPipe.tree.baseCx()
					mainBaseCx.now = wbNow
					stMain := wbPipe.tree.runRootPhase1WithOracle(wbPipe.rootEl, mainBaseCx, false, wbPipe.enqueueBoundaryError, wbPipe.oracle, false)
					mainPresentSt.importPhase1Tombstones(stMain.seenGlobalKeys)
					mainPresentSt.phase1Refs = stMain.seenRefs
					mainPresentSt.phase1RefsPending = true
					mainPresentSt.phase1TextStates = stMain.seenTextStates
					mainPresentSt.phase1TextPending = true
					mainPresentSt.phase1ScrollControllers = stMain.seenScrollControllers
					mainPresentSt.phase1ScrollPending = true
					wbPipe.appendLifecycleFromPhase1(stMain)
					mainPresentSt.phase1Ran = true
					mainPresentSt.hadPhase1 = true
				}
				mainRoot := wbPipe.runPresentStagesWithRestart(&mainPresentSt)
				wbPipe.oracle = nil
				if wbPipe.tree.ids.dirty {
					wbPipe.tree.rebuildIDIndex()
				}
				wbPipe.runSemanticsExportPhase(mainRoot, wbPipe.viewWidth, wbPipe.viewHeight, wbPipe.tree.sem.axEnabled)
				if !wbMainTripped {
					t.Fatalf("%s: expected main whitebox leafMeasureHook to fire", tc.name)
				}

				refPipe := newVerifyFramePipeline(preTree, wbPipe.fonts)
				seedVerifyScrollbarState(refPipe, wbNow)
				refPipe.now = wbNow
				refPipe.viewWidth = wbPipe.viewWidth
				refPipe.viewHeight = wbPipe.viewHeight
				refPipe.viewScale = wbScale
				refPipe.rootEl = wbPipe.rootEl
				vrc := &verifyReadContext{
					app:               wbApp,
					now:               wbNow,
					motionModeVal:     preTree.verifyMotionMode,
					motionEpochVal:    preTree.verifyMotionEpoch,
					hasMotionSnapshot: true,
					noAnimClock:       preTree.verifyNoAnimClock,
				}
				replayTape := wbTape.cloneForReplay()
				refPipe.oracle = &frameOracleRun{
					tape:                   replayTape,
					vrc:                    vrc,
					canvasRecordingEnabled: true,
					committedCanvas:        wbPipe.committedCanvasTape,
					mainCanvasImages:       &wbPipe.canvasImages,
				}
				var wbCmpErr error
				wbApp.withVerifyReadOnly(vrc, func() {
					refPipe.beginStyleAnimTx()
					refPipe.beginOverlayPublishTx()
					refBaseCx := preTree.baseCx()
					refBaseCx.now = wbNow
					stRef := preTree.runRootPhase1WithOracle(wbPipe.rootEl, refBaseCx, true, refPipe.enqueueBoundaryError, refPipe.oracle, false)
					if len(stRef.pendingUnmount) > 0 {
						refPipe.stageUnmountNodes(stRef.pendingUnmount)
						stRef.pendingUnmount = stRef.pendingUnmount[:0]
					}
					refPresentSt := presentRestartState{
						forceStyleAndLayout:     true,
						forceSummary:            true,
						forceOverlays:           true,
						phase1Ran:               true,
						hadPhase1:               true,
						phase1Refs:              stRef.seenRefs,
						phase1RefsPending:       true,
						phase1TextStates:        stRef.seenTextStates,
						phase1TextPending:       true,
						phase1ScrollControllers: stRef.seenScrollControllers,
						phase1ScrollPending:     true,
						width:                   wbPipe.viewWidth,
						height:                  wbPipe.viewHeight,
						scale:                   wbScale,
						baseTheme:               refBaseCx.theme,
						baseDir:                 refBaseCx.layoutDir,
						trackOracle:             true,
					}
					refPresentSt.importPhase1Tombstones(stRef.seenGlobalKeys)
					refRoot := refPipe.runPresentStagesWithRestart(&refPresentSt)
					if preTree.ids.dirty {
						preTree.rebuildIDIndex()
					}
					refPipe.runSemanticsExportPhase(refRoot, wbPipe.viewWidth, wbPipe.viewHeight, wbPipe.tree.sem.axEnabled)
					if rem := replayTape.unconsumedSummary(); rem != "" {
						wbCmpErr = mismatchf("%s", rem)
						return
					}
					wbCmpErr = compareTreesAndScenesWithMode(wbPipe, refPipe, vrc, false)
				})
				if !wbRefTripped {
					t.Fatalf("%s: expected reference whitebox leafMeasureHook to fire", tc.name)
				}
				if wbCmpErr != nil {
					t.Fatalf("%s: crash-frame whitebox Oracle mismatch: %v", tc.name, wbCmpErr)
				}
				if wbPipe.tree.activeModalID != 0 || len(wbPipe.tree.overlays) != 0 {
					t.Fatalf("%s: whitebox crash frame did not unmount modal: active=%d overlays=%d",
						tc.name, wbPipe.tree.activeModalID, len(wbPipe.tree.overlays))
				}

				hc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
					n := hc.win.pipeline.tree.arena.resolve(id)
					if crash.Peek() && n != nil && n.cold != nil && n.cold.text != nil && n.cold.text.content == tc.hookLabel {
						panic("outer-eb-" + tc.name + "-boom")
					}
					return layout.Size[float32]{}, false
				}
				hc.win.pipeline.verifyIncremental = false
			}
			crash.Set(true)
			hc.Frame()
			if tc.useHook {
				hc.win.pipeline.tree.leafMeasureHook = nil
				hc.win.pipeline.verifyIncremental = true
			} else if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("crash frame VerifyIncremental failed: %v", err)
			}

			// 3. Verify normal modal unmount, activeModalID rollback, in-place fallback, focus restore, and no OnDismiss.
			tree := hc.win.pipeline.tree
			if hc.ModalActive() || tree.activeModalID != 0 || len(tree.overlays) != 0 {
				t.Fatalf("outer ErrorBoundary unmount must clear modal state: active=%v activeModalID=%d overlays=%d",
					hc.ModalActive(), tree.activeModalID, len(tree.overlays))
			}
			if dismissCalls != 0 {
				t.Fatalf("outer ErrorBoundary unmount must not call OnDismiss, got %d", dismissCalls)
			}
			if hc.FocusedNode() != trigInfo.NodeID {
				t.Fatalf("RestoreFocus must return focus to bg-trigger %d, got %d", trigInfo.NodeID, hc.FocusedNode())
			}
			slotInfo, err := hc.Inspect("eb-slot")
			if err != nil {
				t.Fatal(err)
			}
			fbInfo, err := hc.Inspect("outer-eb-fallback")
			if err != nil {
				t.Fatalf("expected outer-eb-fallback rendered in place: %v", err)
			}
			fbNode := tree.arena.resolve(NodeID(fbInfo.NodeID))
			if enclosingOverlay(fbNode) != nil {
				t.Fatalf("outer-eb-fallback must render in main flow, not inside an overlay: %v", enclosingOverlay(fbNode))
			}
			if fbInfo.Bounds.X != slotInfo.Bounds.X || fbInfo.Bounds.Y != slotInfo.Bounds.Y {
				t.Fatalf("outer-eb-fallback must render in place at eb-slot (%v,%v), got bounds=%+v",
					slotInfo.Bounds.X, slotInfo.Bounds.Y, fbInfo.Bounds)
			}
			// Settle focus-ring style update scheduled by RestoreFocus and verify full Oracle parity.
			hc.Settle()
			assertNoVerifyErr(t, hc)

			// 4. Verify background hit-test, click, keyboard, scroll restoration, and next normal frame Oracle parity.
			trigCenter := Point{X: trigInfo.Bounds.X + trigInfo.Bounds.Width/2, Y: trigInfo.Bounds.Y + trigInfo.Bounds.Height/2}
			hit := hitTestTree(tree, trigCenter)
			if hit == nil || hit.id != NodeID(trigInfo.NodeID) {
				t.Fatalf("background trigger HitTest after modal unmount = %v, want %d", hit, trigInfo.NodeID)
			}
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: trigCenter})
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: trigCenter})
			hc.win.sendKey(KeyEvent{Key: KeySpace})
			hc.SendWheel(corebridge.WheelInput{
				PositionX: scrollInfo.Bounds.X + 10,
				PositionY: scrollInfo.Bounds.Y + 10,
				DeltaY:    60,
			})
			tick.Set(1)
			hc.Settle()
			assertNoVerifyErr(t, hc)
			if bgClicks != 1 || bgKeys != 1 || bgScrollCtrl.Offset().Y <= 0 {
				t.Fatalf("background interaction must recover cleanly: clicks=%d keys=%d scrollY=%v",
					bgClicks, bgKeys, bgScrollCtrl.Offset().Y)
			}
		})
	}

	t.Run("restores_previous_outer_modal_when_enclosing_eb_unmounts_second_modal", func(t *testing.T) {
		t.Parallel()
		openM1 := NewState(false)
		crashM1 := NewState(false)
		tick := NewState(0)
		m0TrigRef := NewRef()
		m1DismissCalls := 0

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				showM1 := openM1.Get(cx)
				return Column(
					Overlay(OverlaySpec{
						Modal:       true,
						Scrim:       true,
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return Column(
								Div().Ref(m0TrigRef).Focusable(true).ID("m0-trigger").Style(plain),
								ErrorBoundary(
									func(ebCx *Cx) Element {
										if !showM1 {
											return Div().Style(plain)
										}
										return Overlay(OverlaySpec{
											Modal:        true,
											Scrim:        true,
											FocusOnOpen:  true,
											RestoreFocus: true,
											TriggerRef:   m0TrigRef,
											OnDismiss:    func(*Cx) { m1DismissCalls++ },
											Content: func(ovCx *Cx) Element {
												if crashM1.Get(ovCx) {
													panic("m1-outer-eb-unmount-boom")
												}
												return Div().Focusable(true).ID("m1-btn").Style(plain)
											},
										})
									},
									func(error, func()) Element {
										return Div().ID("m0-inline-fb").Style(plain)
									},
								),
							)
						},
					}),
				)
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)

		tree := hc.win.pipeline.tree
		m0Trig, err := hc.Inspect("m0-trigger")
		if err != nil {
			t.Fatal(err)
		}
		m0Host := enclosingOverlay(tree.arena.resolve(NodeID(m0Trig.NodeID)))
		if tree.activeModalID != m0Host.id || hc.FocusedNode() != m0Trig.NodeID {
			t.Fatalf("expected M0 (%d) active with m0-trigger (%d) focused, got active=%d focused=%d",
				m0Host.id, m0Trig.NodeID, tree.activeModalID, hc.FocusedNode())
		}

		openM1.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		m1Btn, err := hc.Inspect("m1-btn")
		if err != nil {
			t.Fatal(err)
		}
		m1Host := enclosingOverlay(tree.arena.resolve(NodeID(m1Btn.NodeID)))
		if tree.activeModalID != m1Host.id || hc.FocusedNode() != m1Btn.NodeID {
			t.Fatalf("expected M1 (%d) active with m1-btn (%d) focused, got active=%d focused=%d",
				m1Host.id, m1Btn.NodeID, tree.activeModalID, hc.FocusedNode())
		}

		// Crash M1 -> ErrorBoundary inside M0 unmounts M1; activeModalID rolls back to M0 and focus returns to m0-trigger.
		crashM1.Set(true)
		hc.Frame()
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("crash frame VerifyIncremental failed: %v", err)
		}
		if !hc.ModalActive() || tree.activeModalID != m0Host.id {
			t.Fatalf("activeModalID must roll back to M0 (%d), got active=%v id=%d", m0Host.id, hc.ModalActive(), tree.activeModalID)
		}
		if hc.FocusedNode() != m0Trig.NodeID {
			t.Fatalf("RestoreFocus must return focus to m0-trigger (%d), got %d", m0Trig.NodeID, hc.FocusedNode())
		}
		if m1DismissCalls != 0 {
			t.Fatalf("unmounted M1 must not call OnDismiss, got %d", m1DismissCalls)
		}
		if _, err := hc.Inspect("m0-inline-fb"); err != nil {
			t.Fatalf("expected m0-inline-fb rendered in place: %v", err)
		}
		hc.Settle()
		assertNoVerifyErr(t, hc)

		// Next normal frame keeps Oracle parity.
		tick.Set(1)
		hc.Frame()
		assertNoVerifyErr(t, hc)
	})

	t.Run("nested_eb_phase4a_cascade_unmounts_inner_modal_and_orphan_sibling_popover", func(t *testing.T) {
		t.Parallel()
		crashPaint := NewState(false)
		tick := NewState(0)
		anchorRef := NewRef()

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Column(
					ErrorBoundary(
						func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Column(
										Canvas(func(p *Painter) {
											if crashPaint.Get(p) {
												panic("nested-eb-inner-canvas-paint-boom")
											}
										}).Style(NewStyle().Width(40).Height(20).Build()),
										Overlay(OverlaySpec{
											Modal: true,
											Scrim: true,
											Content: func(*Cx) Element {
												return Div().Ref(anchorRef).ID("cascade-m1-body").Style(plain)
											},
										}),
									)
								},
								func(error, func()) Element {
									panic("nested-eb-inner-fallback-boom")
								},
							)
						},
						func(error, func()) Element {
							return Div().ID("nested-cascade-outer-fb").Style(plain)
						},
					),
					Overlay(OverlaySpec{
						AnchorRef: anchorRef,
						Placement: OverlayBelow,
						Content: func(*Cx) Element {
							return Div().ID("cascade-sib-pop").Style(NewStyle().Width(60).Height(24).Build())
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		tree := hc.win.pipeline.tree
		if !hc.ModalActive() || len(tree.overlays) != 2 {
			t.Fatalf("expected M1 and anchored sibling popover active before crash: active=%v overlays=%d",
				hc.ModalActive(), len(tree.overlays))
		}
		if _, err := hc.Inspect("cascade-sib-pop"); err != nil {
			t.Fatalf("expected cascade-sib-pop active before crash: %v", err)
		}

		// Frame 2: inner Canvas panics in Phase 4a -> EB_inner sets overlayUnmountedInPaint=true and unmounts M1,
		// then EB_inner fallback panics -> EB_outer takes over with hadOverlay==false && overlayUnmountedInPaint==true
		// and restarts overlay topology so orphaned sibling popover P closes cleanly without dangling NodeIDs.
		crashPaint.Set(true)
		hc.Frame()
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("crash frame VerifyIncremental failed: %v", err)
		}
		if hc.ModalActive() || tree.activeModalID != 0 || len(tree.overlays) != 0 {
			t.Fatalf("nested Phase 4a cascade must unmount M1 and close orphaned sibling popover: active=%v activeModalID=%d overlays=%d",
				hc.ModalActive(), tree.activeModalID, len(tree.overlays))
		}
		if _, err := hc.Inspect("cascade-sib-pop"); err == nil {
			t.Fatal("orphaned sibling popover must be closed after nested Phase 4a cascade unmounts M1")
		}
		fbInfo, err := hc.Inspect("nested-cascade-outer-fb")
		if err != nil {
			t.Fatalf("expected nested-cascade-outer-fb rendered in place: %v", err)
		}
		if enclosingOverlay(tree.arena.resolve(NodeID(fbInfo.NodeID))) != nil {
			t.Fatal("nested-cascade-outer-fb must render in main flow, not inside an overlay")
		}
		hc.Settle()
		assertNoVerifyErr(t, hc)

		// Next normal frame keeps full Oracle parity with zero dangling NodeIDs.
		tick.Set(1)
		hc.Frame()
		assertNoVerifyErr(t, hc)
	})
}

func TestTopologyARetainedFaultSeams(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("orphaned_external_popover_plain_closes_vs_explicit_position_stays_owned", func(t *testing.T) {
		t.Parallel()
		anchorRef := NewRef()
		crashM1 := NewState(false)
		tick := NewState(0)
		explicitPt := Point{X: 220, Y: 20}

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Column(
					Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(ebCx *Cx) Element {
									if crashM1.Get(ebCx) {
										panic("topo-a-orphan-popover-boom")
									}
									return Div().Ref(anchorRef).ID("m1-anchor-body").Style(plain)
								},
								func(error, func()) Element {
									return Div().ID("m1-fault-fb").Style(plain)
								},
							)
						},
					}),
					// Plain external popover without explicit Position/AnchorRect: must close normally on orphan anchor.
					Overlay(OverlaySpec{
						AnchorRef: anchorRef,
						Placement: OverlayBelow,
						Content: func(*Cx) Element {
							return Div().ID("pop-plain-body").Style(NewStyle().Width(60).Height(20).Build())
						},
					}),
					// Positioned external popover with AnchorRef: survives orphan anchor and stays owned by fault modal M1.
					Overlay(OverlaySpec{
						AnchorRef: anchorRef,
						Position:  &explicitPt,
						Content: func(*Cx) Element {
							return Div().ID("pop-positioned-body").Style(NewStyle().Width(60).Height(20).Build())
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		tree := hc.win.pipeline.tree
		m1Anchor, err := hc.Inspect("m1-anchor-body")
		if err != nil {
			t.Fatal(err)
		}
		m1Host := enclosingOverlay(tree.arena.resolve(NodeID(m1Anchor.NodeID)))
		if _, err := hc.Inspect("pop-plain-body"); err != nil {
			t.Fatalf("expected pop-plain-body active before crash: %v", err)
		}
		posInit, err := hc.Inspect("pop-positioned-body")
		if err != nil {
			t.Fatalf("expected pop-positioned-body active before crash: %v", err)
		}
		posHost := enclosingOverlay(tree.arena.resolve(NodeID(posInit.NodeID)))
		if posHost.overlayCold().state != overlayActive {
			t.Fatalf("expected pop-positioned active initially, got state=%v", posHost.overlayCold().state)
		}

		// Crash M1 inner ErrorBoundary: unmounts anchorRef.
		crashM1.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if !hc.ModalActive() || tree.activeModalID != m1Host.id || !m1Host.overlayCold().faultActive {
			t.Fatalf("expected M1 (%d) active Topology A fault modal, got active=%v id=%d", m1Host.id, hc.ModalActive(), tree.activeModalID)
		}
		if _, err := hc.Inspect("pop-plain-body"); err == nil {
			t.Fatal("external popover without explicit position must close normally when anchorRef is unmounted")
		}
		if posHost.overlayCold().state != overlayActive || posHost.overlayCold().ownerModalID != m1Host.id {
			t.Fatalf("explicit-position external popover must stay active and owned by M1 (%d) via purged tombstone, got state=%v owner=%d",
				m1Host.id, posHost.overlayCold().state, posHost.overlayCold().ownerModalID)
		}

		// Next steady-state frame (empty frame tombstones): stickyFaultEdge preserves M1 ownership.
		tick.Set(1)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if posHost.overlayCold().state != overlayActive || posHost.overlayCold().ownerModalID != m1Host.id {
			t.Fatalf("explicit-position external popover must retain M1 (%d) ownership via stickyFaultEdge, got state=%v owner=%d",
				m1Host.id, posHost.overlayCold().state, posHost.overlayCold().ownerModalID)
		}

		// Escape force-dismisses M1 (OnDismiss==nil) -> releases M1 ownership cleanly.
		hc.win.sendKey(KeyEvent{Key: KeyEscape})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.ModalActive() || posHost.overlayCold().ownerModalID != 0 {
			t.Fatalf("after M1 escape, modal must close and positioned popover owner must clear: active=%v owner=%d",
				hc.ModalActive(), posHost.overlayCold().ownerModalID)
		}
	})

	t.Run("retry_refail_pending_retrying_forced_convergence", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{"content_build_refail", "phase4a_paint_refail"} {
			t.Run(mode, func(t *testing.T) {
				t.Parallel()
				refailPaint := NewState(false)
				var retryFn func()
				var phaseAfterRetry faultDismissPhase

				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Width:  320,
					Height: 240,
					Root: Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						OnDismiss: func(*Cx) {
							if mode == "phase4a_paint_refail" {
								refailPaint.Set(true)
							}
							if retryFn != nil {
								retryFn()
							}
						},
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(cx *Cx) Element {
									if mode == "phase4a_paint_refail" && refailPaint.Get(cx) {
										return Canvas(func(p *Painter) {
											if refailPaint.Get(p) {
												panic("topo-a-retry-paint-refail")
											}
										}).Style(plain)
									}
									panic("topo-a-initial-or-content-refail")
								},
								func(_ error, retry func()) Element {
									if retryFn == nil {
										retryFn = retry
									}
									return Div().ID("retry-refail-fb").Style(plain)
								},
							)
						},
					}),
				})
				assertNoVerifyErr(t, hc)

				ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
				if !hc.ModalActive() || !ovNode.overlayCold().faultActive || ovNode.overlayCold().faultDismiss != faultDismissIdle {
					t.Fatalf("expected initial Topology A fault modal in Idle, got active=%v fault=%v phase=%d",
						hc.ModalActive(), ovNode.overlayCold().faultActive, ovNode.overlayCold().faultDismiss)
				}

				// Unflushed Escape invokes dismissFaultModal (Idle -> Pending) and OnDismiss calls retry() (Pending -> Retrying).
				dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
				phaseAfterRetry = ovNode.overlayCold().faultDismiss
				if phaseAfterRetry != faultDismissRetrying {
					t.Fatalf("expected Pending -> Retrying after Escape+retry(), got %d", phaseAfterRetry)
				}

				// Next frame records retriedFaultOverlays and re-fails -> converges to Forced!
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if hc.ModalActive() || ovNode.overlayCold().faultDismiss != faultDismissForced {
					t.Fatalf("expected %s to converge Retrying -> Forced: active=%v phase=%d",
						mode, hc.ModalActive(), ovNode.overlayCold().faultDismiss)
				}
			})
		}
	})

	t.Run("nested_overlay_content_crash_and_paint_defer_extra_purged_tombstone", func(t *testing.T) {
		t.Parallel()
		// 1. Live Topology A M1 -> EB -> nested non-modal overlay P1(rNested, inner failed EB with rInner).
		// P1.Content crashes on frame 2 -> rollbackOverlayBuild collects extraPurged (including localSt.purgedRefHosts
		// and deadOverlayIDs) and passes it to recoverBoundaryCascadeTx -> recoverBoundaryTx(EB) under M1!
		rNested := NewRef()
		rInner := NewRef()
		crashP1 := NewState(false)
		p1Pt := Point{X: 16, Y: 16}
		m2Pt := Point{X: 140, Y: 16}
		m3Pt := Point{X: 260, Y: 16}

		hcExtra := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Overlay(OverlaySpec{
									Position: &p1Pt,
									Content: func(cx *Cx) Element {
										if crashP1.Get(cx) {
											return Column(
												Keyed("new-nested", Div().Style(plain)),
												ErrorBoundary(
													func(*Cx) Element { panic("p1-inner-eb-boom") },
													func(error, func()) Element { return Div().Style(plain) },
												),
												Func(func(*Cx) Element { panic("p1-content-rollback-boom") }),
											)
										}
										return Column(
											Keyed("old-nested", Div().Ref(rNested).Style(plain)),
											ErrorBoundary(
												func(*Cx) Element { return Div().Ref(rInner).Style(plain) },
												func(error, func()) Element { return Div().Style(plain) },
											),
										)
									},
								})
							},
							func(error, func()) Element { return Div().ID("m1-extra-purged-fb").Style(plain) },
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rNested,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().ID("sib-extra-nested").Style(plain) },
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rInner,
					Position:   &m3Pt,
					Content:    func(*Cx) Element { return Div().ID("sib-extra-inner").Style(plain) },
				}),
			),
		})
		assertNoVerifyErr(t, hcExtra)
		crashP1.Set(true)
		hcExtra.Frame()
		assertNoVerifyErr(t, hcExtra)

		tExtra := hcExtra.win.pipeline.tree
		fbInfo, err := hcExtra.Inspect("m1-extra-purged-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1Ov := enclosingOverlay(tExtra.arena.resolve(NodeID(fbInfo.NodeID)))
		for _, idName := range []string{"sib-extra-nested", "sib-extra-inner"} {
			info, err := hcExtra.Inspect(idName)
			if err != nil {
				t.Fatalf("inspect %s: %v", idName, err)
			}
			sibOv := enclosingOverlay(tExtra.arena.resolve(NodeID(info.NodeID)))
			if sibOv.overlayCold().isIndependentModal() || sibOv.overlayCold().ownerModalID != m1Ov.id {
				t.Fatalf("%s must remain suppressed by live M1 (%d) via extraPurged remap, got indep=%v owner=%d",
					idName, m1Ov.id, sibOv.overlayCold().isIndependentModal(), sibOv.overlayCold().ownerModalID)
			}
		}

		// 2. Live Topology A M1 -> OuterEB -> InnerEB(Canvas paint crash) whose fallback builds rPaintFb
		// and fails in Style -> hits runFallbackInPaintTx defer (enclosingOverlay(n) != nil) + recordAndRemapPurgedSubtree!
		rPaintFb := NewRef()
		crashPaintInner := NewState(false)
		m4Pt := Point{X: 20, Y: 20}
		hcPaintDefer := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(plain).Child(
									ErrorBoundary(
										func(*Cx) Element {
											return Canvas(func(p *Painter) {
												if crashPaintInner.Get(p) {
													panic("inner-canvas-paint-boom")
												}
											}).Style(plain)
										},
										func(error, func()) Element {
											return Div().Ref(rPaintFb).Style(plain).Paint(PaintBindings{
												Style: func(FrameClock, *PaintStyleBuilder) {
													panic("inner-paint-fb-style-boom")
												},
											})
										},
									),
								)
							},
							func(error, func()) Element { return Div().ID("m1-paint-defer-fb").Style(plain) },
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rPaintFb,
					Position:   &m4Pt,
					Content:    func(*Cx) Element { return Div().ID("sib-paint-defer").Style(plain) },
				}),
			),
		})
		assertNoVerifyErr(t, hcPaintDefer)
		crashPaintInner.Set(true)
		hcPaintDefer.Frame()
		assertNoVerifyErr(t, hcPaintDefer)

		tPD := hcPaintDefer.win.pipeline.tree
		pdFBInfo, err := hcPaintDefer.Inspect("m1-paint-defer-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1PDOv := enclosingOverlay(tPD.arena.resolve(NodeID(pdFBInfo.NodeID)))
		sibPDInfo, err := hcPaintDefer.Inspect("sib-paint-defer")
		if err != nil {
			t.Fatal(err)
		}
		sibPDOv := enclosingOverlay(tPD.arena.resolve(NodeID(sibPDInfo.NodeID)))
		if sibPDOv.overlayCold().isIndependentModal() || sibPDOv.overlayCold().ownerModalID != m1PDOv.id {
			t.Fatalf("sib-paint-defer must stay suppressed by live M1 (%d) via runFallbackInPaintTx defer remap, got indep=%v owner=%d",
				m1PDOv.id, sibPDOv.overlayCold().isIndependentModal(), sibPDOv.overlayCold().ownerModalID)
		}

		// 3. Overlay-only remapPurgedHosts (deadOverlayIDs -> survivingHostOvID) on both refsMap and nodesMap:
		// Live M1 -> OuterEB -> [P1(InnerEB fails & records hostOverlayID=P1 for rRemap & nodeID),
		// P2(crashes in same frame into OuterEB destroying P1 -> remaps P1 entries to M1)].
		rRemap := NewRef()
		remapNodeID := NewState(NodeID(0))
		triggerRemap := NewState(false)
		p1RemapPt := Point{X: 12, Y: 12}
		p2RemapPt := Point{X: 80, Y: 12}
		mRemapRefPt := Point{X: 180, Y: 12}
		mRemapNodePt := Point{X: 280, Y: 12}
		hcRemap := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				nid := remapNodeID.Get(cx)
				var sibNode Element
				if nid.Valid() {
					sibNode = Overlay(OverlaySpec{
						Modal:       true,
						TriggerNode: nid,
						Position:    &mRemapNodePt,
						Content:     func(*Cx) Element { return Div().ID("sib-remap-node").Style(plain) },
					})
				}
				return Column(
					Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Column(
										Overlay(OverlaySpec{
											Position: &p1RemapPt,
											Content: func(*Cx) Element {
												return ErrorBoundary(
													func(cx2 *Cx) Element {
														if triggerRemap.Get(cx2) {
															panic("p1-inner-eb-record-p1-host")
														}
														return Div().Ref(rRemap).ID("remap-target-leaf").Style(plain)
													},
													func(error, func()) Element { return Div().Style(plain) },
												)
											},
										}),
										Overlay(OverlaySpec{
											Position: &p2RemapPt,
											Content: func(cx2 *Cx) Element {
												if triggerRemap.Get(cx2) {
													panic("p2-bubbles-to-outer-eb-under-m1")
												}
												return Div().Style(plain)
											},
										}),
									)
								},
								func(error, func()) Element { return Div().ID("m1-remap-fb").Style(plain) },
							)
						},
					}),
					Overlay(OverlaySpec{
						Modal:      true,
						TriggerRef: rRemap,
						Position:   &mRemapRefPt,
						Content:    func(*Cx) Element { return Div().ID("sib-remap-ref").Style(plain) },
					}),
					sibNode,
				)
			}),
		})
		assertNoVerifyErr(t, hcRemap)
		remapLeaf, err := hcRemap.Inspect("remap-target-leaf")
		if err != nil {
			t.Fatal(err)
		}
		remapNodeID.Set(NodeID(remapLeaf.NodeID))
		hcRemap.Frame()
		assertNoVerifyErr(t, hcRemap)
		triggerRemap.Set(true)
		hcRemap.Frame()
		assertNoVerifyErr(t, hcRemap)

		tRemap := hcRemap.win.pipeline.tree
		remapFB, err := hcRemap.Inspect("m1-remap-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1RemapOv := enclosingOverlay(tRemap.arena.resolve(NodeID(remapFB.NodeID)))
		for _, idName := range []string{"sib-remap-ref", "sib-remap-node"} {
			info, err := hcRemap.Inspect(idName)
			if err != nil {
				t.Fatalf("inspect %s: %v", idName, err)
			}
			sibOv := enclosingOverlay(tRemap.arena.resolve(NodeID(info.NodeID)))
			if sibOv.overlayCold().isIndependentModal() || sibOv.overlayCold().ownerModalID != m1RemapOv.id {
				t.Fatalf("%s must remain suppressed by live M1 (%d) after deadOverlayIDs remap, got indep=%v owner=%d",
					idName, m1RemapOv.id, sibOv.overlayCold().isIndependentModal(), sibOv.overlayCold().ownerModalID)
			}
		}

		// 4. recoverBoundaryTx defer (enclosingOverlay(bn) != nil && len(st.detachedRoots) > 0):
		// Live M1 -> OuterEB -> InnerEB(Style crash -> fallback builds rDeferDet + panic -> cascades to OuterEB).
		rDeferDet := NewRef()
		crashDeferDet := NewState(false)
		mDeferPt := Point{X: 20, Y: 100}
		hcDeferDet := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return ErrorBoundary(
									func(*Cx) Element {
										return Div().Style(plain).Paint(PaintBindings{
											Background: NewComputed(func(rc ReadContext) Color {
												if crashDeferDet.Get(rc) {
													panic("inner-style-defer-det-boom")
												}
												return ColorSurface
											}),
										})
									},
									func(error, func()) Element {
										return Column(
											Div().Ref(rDeferDet).Style(plain),
											Func(func(*Cx) Element { panic("inner-fb-defer-det-boom") }),
										)
									},
								)
							},
							func(error, func()) Element { return Div().ID("m1-defer-det-fb").Style(plain) },
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rDeferDet,
					Position:   &mDeferPt,
					Content:    func(*Cx) Element { return Div().ID("sib-defer-det").Style(plain) },
				}),
			),
		})
		assertNoVerifyErr(t, hcDeferDet)
		crashDeferDet.Set(true)
		hcDeferDet.Frame()
		assertNoVerifyErr(t, hcDeferDet)

		tDD := hcDeferDet.win.pipeline.tree
		ddFB, err := hcDeferDet.Inspect("m1-defer-det-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1DDOv := enclosingOverlay(tDD.arena.resolve(NodeID(ddFB.NodeID)))
		sibDD, err := hcDeferDet.Inspect("sib-defer-det")
		if err != nil {
			t.Fatal(err)
		}
		sibDDOv := enclosingOverlay(tDD.arena.resolve(NodeID(sibDD.NodeID)))
		if sibDDOv.overlayCold().isIndependentModal() || sibDDOv.overlayCold().ownerModalID != m1DDOv.id {
			t.Fatalf("sib-defer-det must remain suppressed by live M1 (%d) via recoverBoundaryTx defer, got indep=%v owner=%d",
				m1DDOv.id, sibDDOv.overlayCold().isIndependentModal(), sibDDOv.overlayCold().ownerModalID)
		}
	})

	t.Run("phase1_detached_roots_and_sync_frame_purged_hosts", func(t *testing.T) {
		t.Parallel()
		// 1. Topology A Phase 1 reused container detaches Keyed("old", Div().Ref(rDet)) into
		// st.detachedRoots[detachMark:] before a later sibling panics (hits core/reconcile.go detachedRoots loop).
		rDet := NewRef()
		phase2 := NewState(false)
		m2Pt := Point{X: 20, Y: 20}
		hcDet := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(cx *Cx) Element {
								if phase2.Get(cx) {
									// Reuse the inner Div container so Keyed("old", rDet) is pushed into
									// st.detachedRoots[detachMark:] during slot 0 before slot 1 panics!
									return Column(
										Div(Keyed("new", Div().Style(plain))),
										Func(func(*Cx) Element { panic("topo-a-detached-root-boom") }),
									)
								}
								return Column(
									Div(Keyed("old", Div().Ref(rDet).Style(plain))),
									Div().Style(plain),
								)
							},
							func(error, func()) Element { return Div().ID("topo-a-det-fb").Style(plain) },
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rDet,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().ID("topo-a-det-m2").Style(plain) },
				}),
			),
		})
		assertNoVerifyErr(t, hcDet)
		phase2.Set(true)
		hcDet.Frame()
		assertNoVerifyErr(t, hcDet)
		tDet := hcDet.win.pipeline.tree
		fbDet, err := hcDet.Inspect("topo-a-det-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1Det := enclosingOverlay(tDet.arena.resolve(NodeID(fbDet.NodeID)))
		m2DetInfo, err := hcDet.Inspect("topo-a-det-m2")
		if err != nil {
			t.Fatal(err)
		}
		m2Det := enclosingOverlay(tDet.arena.resolve(NodeID(m2DetInfo.NodeID)))
		if tDet.activeModalID != m1Det.id || !m1Det.overlayCold().faultActive ||
			m2Det.overlayCold().isIndependentModal() || m2Det.overlayCold().ownerModalID != m1Det.id {
			t.Fatalf("Topology A st.detachedRoots tombstone must keep M2 owned by M1 (%d): active=%d m2=(indep=%v owner=%d)",
				m1Det.id, tDet.activeModalID, m2Det.overlayCold().isIndependentModal(), m2Det.overlayCold().ownerModalID)
		}

		// 2. Topology A under runSyncFrame imports Phase 3c localSt purgedRefHosts cleanly.
		syncRef := NewRef()
		syncCrash := NewState(false)
		syncSibPt := Point{X: 16, Y: 16}
		treeSync := newTreeStore(NewApp())
		pipeSync := newFramePipeline(treeSync, nil)
		rootSync := Func(func(cx *Cx) Element {
			doCrash := syncCrash.Get(cx)
			return Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								if doCrash {
									panic("topo-a-sync-frame-boom")
								}
								return Div().Ref(syncRef).Style(plain)
							},
							func(error, func()) Element { return Div().ID("topo-a-sync-fb").Style(plain) },
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: syncRef,
					Position:   &syncSibPt,
					Content:    func(*Cx) Element { return Div().ID("topo-a-sync-sib").Style(plain) },
				}),
			)
		})
		pipeSync.runSyncFrame(rootSync, 400, 300, 1)
		syncCrash.Set(true)
		pipeSync.runSyncFrame(rootSync, 400, 300, 1)
		m1Sync := enclosingOverlay(treeSync.arena.resolve(treeSync.ids.resolveByPath("topo-a-sync-fb")))
		m2Sync := enclosingOverlay(treeSync.arena.resolve(treeSync.ids.resolveByPath("topo-a-sync-sib")))
		if m1Sync == nil || m2Sync == nil || treeSync.activeModalID != m1Sync.id || !m1Sync.overlayCold().faultActive ||
			m2Sync.overlayCold().isIndependentModal() || m2Sync.overlayCold().ownerModalID != m1Sync.id {
			t.Fatalf("runSyncFrame Topology A purgedRefHosts failed: active=%d m1=%v m2=%v",
				treeSync.activeModalID, m1Sync, m2Sync)
		}
	})
}
