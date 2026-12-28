package core

import (
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func sendMouseDown(w *Window, btn PointerButton, pt Point) {
	w.sendPointer(PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Button:    btn,
		Position:  pt,
	})
}

func sendMouseMove(w *Window, pt Point) {
	w.sendPointer(PointerEvent{
		Phase:     PointerMove,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Position:  pt,
	})
}

func sendMouseUp(w *Window, btn PointerButton, pt Point) {
	w.sendPointer(PointerEvent{
		Phase:     PointerUp,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Button:    btn,
		Position:  pt,
	})
}

func sendKey(w *Window, key KeyName, mods Modifiers, repeat bool) {
	w.sendKey(KeyEvent{
		Key:       key,
		Modifiers: mods,
		Repeat:    repeat,
	})
}

func TestOverlayInteractSpecValidationAndHotReload(t *testing.T) {
	t.Parallel()

	t.Run("passthrough_with_dismiss_allowed_and_hot_reload_on_dismiss", func(t *testing.T) {
		t.Parallel()
		trigRef := NewRef()
		version := NewState(1)
		var observed []int
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				v := version.Get(cx)
				return Column(
					Div().Ref(trigRef).Style(NewStyle().Width(80).Height(30).Build()),
					Overlay(OverlaySpec{
						AnchorRef:             trigRef,
						TriggerRef:            trigRef,
						Placement:             OverlayBelow,
						PassThrough:           true,
						DismissOnOutsideClick: true,
						DismissOnEscape:       true,
						OnDismiss: func(*Cx) {
							observed = append(observed, v)
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(30).Build())
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors for valid PassThrough dismiss overlay: %v", errs)
		}
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected 1 active overlay, got %d", len(hc.win.pipeline.tree.overlays))
		}
		// Trigger OnDismiss with version 1, then hot-reload closure to version 2.
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		version.Set(2)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		if !slices.Equal(observed, []int{1, 2}) {
			t.Fatalf("OnDismiss observed versions = %v, want [1 2]", observed)
		}
	})

	t.Run("trigger_does_not_require_on_dismiss_and_reject_detail_changes_report_again", func(t *testing.T) {
		t.Parallel()
		trigRef := NewRef()
		mode := NewState(0)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				m := mode.Get(cx)
				spec := OverlaySpec{
					AnchorRef:  trigRef,
					TriggerRef: trigRef,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(20).Build())
					},
				}
				switch m {
				case 1:
					spec.DismissOnOutsideClick = true
				case 2:
					spec.DismissOnEscape = true
				case 3:
					spec.PassThrough = true
					spec.FocusOnOpen = true
				case 4:
					spec.PassThrough = true
					spec.RestoreFocus = true
				}
				return Column(
					Div().Ref(trigRef).Style(NewStyle().Width(80).Height(24).Build()).Focusable(true),
					Overlay(spec),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		if len(hc.Errors()) != 0 {
			t.Fatalf("TriggerRef without OnDismiss must be valid, got %v", hc.Errors())
		}
		// Distinct invalid detail masks must each emit a diagnostic once.
		for _, nextMode := range []int{1, 2, 3, 4} {
			mode.Set(nextMode)
			hc.Frame()
			assertNoVerifyErr(t, hc)
		}
		if got := len(hc.Errors()); got != 4 {
			t.Fatalf("expected 4 distinct diagnostic errors across detail mask transitions, got %d (%v)", got, hc.Errors())
		}
	})

	t.Run("multi_violation_precedence_and_exact_diag_detail_masks", func(t *testing.T) {
		t.Parallel()
		trigRef := NewRef()
		noopDismiss := func(*Cx) {}
		cases := []struct {
			name       string
			spec       OverlaySpec
			wantCode   overlayRejectCode
			wantDetail uint64
			wantErr    error
		}{
			{
				name: "invalid_placement_beats_deferred_surface_policy",
				spec: OverlaySpec{
					Placement:     OverlayPlacement(9),
					SurfacePolicy: OverlayNativeIfAvailable,
				},
				wantCode:   ovRejectInvalidPlacement,
				wantDetail: 9,
				wantErr:    errOverlayInvalidPlacement,
			},
			{
				name: "deferred_surface_policy_beats_conflicting_trigger",
				spec: OverlaySpec{
					SurfacePolicy: OverlayNativeIfAvailable,
					TriggerRef:    trigRef,
					TriggerNode:   42,
				},
				wantCode:   ovRejectDeferredField,
				wantDetail: ovFieldSurfacePolicy,
				wantErr:    errOverlayDeferredField,
			},
			{
				name: "conflicting_trigger_beats_missing_on_dismiss",
				spec: OverlaySpec{
					TriggerRef:            trigRef,
					TriggerNode:           42,
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   true,
				},
				wantCode:   ovRejectConflictingTrigger,
				wantDetail: 0,
				wantErr:    errOverlayConflictingTrigger,
			},
			{
				name: "missing_on_dismiss_beats_passthrough_conflict_with_all_three_bits",
				spec: OverlaySpec{
					PassThrough:           true,
					DismissOnOutsideClick: true,
					DismissOnEscape:       true,
					ConsumeOutsideClick:   true,
					FocusOnOpen:           true,
				},
				wantCode:   ovRejectMissingOnDismiss,
				wantDetail: (1 << 0) | (1 << 1) | (1 << 2),
				wantErr:    errOverlayMissingOnDismiss,
			},
			{
				name: "passthrough_conflict_beats_invalid_consume_with_all_three_bits",
				spec: OverlaySpec{
					PassThrough:         true,
					FocusOnOpen:         true,
					RestoreFocus:        true,
					ConsumeOutsideClick: true,
					OnDismiss:           noopDismiss,
				},
				wantCode:   ovRejectPassThroughConflict,
				wantDetail: (1 << 0) | (1 << 1) | (1 << 2),
				wantErr:    errOverlayPassThroughConflict,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				sig, err := validateOverlaySpec(snapshotOverlaySpec(tc.spec))
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if sig.code != tc.wantCode || sig.detail != tc.wantDetail {
					t.Fatalf("diagSig = %+v, want {code:%d detail:0x%x}", sig, tc.wantCode, tc.wantDetail)
				}
			})
		}
	})
}

func TestOverlayInteractOutsideClickAndConsume(t *testing.T) {
	t.Parallel()

	t.Run("passthrough_outside_click_blurs_or_focuses_bg_without_step5_recovery", func(t *testing.T) {
		t.Parallel()
		for _, restore := range []bool{false, true} {
			t.Run(map[bool]string{false: "restore_false", true: "restore_true"}[restore], func(t *testing.T) {
				t.Parallel()
				open := NewState(true)
				trigRef, bgBtnRef, blankRef, itemRef := NewRef(), NewRef(), NewRef(), NewRef()
				bgClicks := 0
				blankConsumes := false
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Width:  400,
					Height: 300,
					Root: Func(func(cx *Cx) Element {
						isOpen := open.Get(cx)
						var ov Element
						if isOpen {
							ov = Overlay(OverlaySpec{
								AnchorRef:             trigRef,
								TriggerRef:            trigRef,
								Placement:             OverlayBelow,
								Gap:                   4,
								DismissOnOutsideClick: true,
								ConsumeOutsideClick:   false,
								FocusOnOpen:           true,
								RestoreFocus:          restore,
								OnDismiss:             func(*Cx) { open.Set(false) },
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(100).Height(40).Build()).Children(
										Div().Ref(itemRef).Style(NewStyle().Width(80).Height(30).Build()).Focusable(true),
									)
								},
							})
						}
						return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
							Div().Ref(trigRef).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(30).Build()).Focusable(true),
							Div().Ref(bgBtnRef).Style(NewStyle().Absolute().Left(200).Top(10).Width(80).Height(30).Build()).Focusable(true).OnClick(func(*Cx) {
								bgClicks++
							}),
							Div().Ref(blankRef).Style(NewStyle().Absolute().Left(200).Top(120).Width(100).Height(60).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
								return blankConsumes && ev.Phase == PointerDown
							}),
							ov,
						)
					}),
				})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if hc.win.focus.nodeID != itemRef.NodeID() {
					t.Fatalf("expected FocusOnOpen to focus item, got %d want %d", hc.win.focus.nodeID, itemRef.NodeID())
				}

				// 1. Click focusable background button: overlay closes, click passes through, bgBtn focused with visible=false.
				sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 220, Y: 25})
				sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 220, Y: 25})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if open.Peek() {
					t.Fatal("overlay should be closed")
				}
				if bgClicks != 1 {
					t.Fatalf("bgClicks = %d, want 1", bgClicks)
				}
				if hc.win.focus.nodeID != bgBtnRef.NodeID() || hc.win.focus.focusVisible {
					t.Fatalf("focus = (%d, visible=%v), want (%d, false)", hc.win.focus.nodeID, hc.win.focus.focusVisible, bgBtnRef.NodeID())
				}

				// 2. Reopen and click plain non-focusable blank (blankConsumes=false -> pointerHandled=true):
				// both restore=false and restore=true clear focus to 0 without Step 3 restore or Step 5 recovery.
				open.Set(true)
				hc.Settle()
				if hc.win.focus.nodeID != itemRef.NodeID() {
					t.Fatalf("reopened FocusOnOpen = %d, want %d", hc.win.focus.nodeID, itemRef.NodeID())
				}
				blankConsumes = false
				sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 230, Y: 140})
				sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 230, Y: 140})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if hc.win.focus.nodeID != 0 || hc.win.focus.focusVisible {
					t.Fatalf("passthrough click on plain blank must clear focus, got (%d, %v)", hc.win.focus.nodeID, hc.win.focus.focusVisible)
				}

				// 3. Reopen and click Down-consuming non-focusable area (blankConsumes=true -> pointerHandled=false):
				// restore=true restores trigRef via Step 3; restore=false falls back to Step 5 tab neighbor bgBtnRef.
				open.Set(true)
				hc.Settle()
				if hc.win.focus.nodeID != itemRef.NodeID() {
					t.Fatalf("reopened FocusOnOpen(3) = %d, want %d", hc.win.focus.nodeID, itemRef.NodeID())
				}
				blankConsumes = true
				sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 230, Y: 140})
				sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 230, Y: 140})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				wantConsumedFocus := bgBtnRef.NodeID()
				if restore {
					wantConsumedFocus = trigRef.NodeID()
				}
				if hc.win.focus.nodeID != wantConsumedFocus {
					t.Fatalf("Down-consuming non-focusable bg (restore=%v): focus = %d, want %d", restore, hc.win.focus.nodeID, wantConsumedFocus)
				}

				// 4. Reopen and consume Down while explicitly calling cx.Blur() -> programmaticHandled=true yields 0.
				openBlur := NewState(true)
				blurTrigRef, blurItemRef := NewRef(), NewRef()
				hcBlur := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Width:  400,
					Height: 300,
					Root: Func(func(cx *Cx) Element {
						var bOv Element
						if openBlur.Get(cx) {
							bOv = Overlay(OverlaySpec{
								AnchorRef:             blurTrigRef,
								TriggerRef:            blurTrigRef,
								Placement:             OverlayBelow,
								Gap:                   4,
								DismissOnOutsideClick: true,
								FocusOnOpen:           true,
								RestoreFocus:          restore,
								OnDismiss:             func(*Cx) { openBlur.Set(false) },
								Content: func(*Cx) Element {
									return Div().Ref(blurItemRef).Style(NewStyle().Width(80).Height(30).Build()).Focusable(true)
								},
							})
						}
						return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
							Div().Ref(blurTrigRef).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(30).Build()).Focusable(true),
							Div().Style(NewStyle().Absolute().Left(200).Top(120).Width(100).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
								if ev.Phase == PointerDown {
									cx.Blur()
									return true
								}
								return false
							}),
							bOv,
						)
					}),
				})
				defer hcBlur.Close()
				hcBlur.Settle()
				if hcBlur.win.focus.nodeID != blurItemRef.NodeID() {
					t.Fatalf("blur case initial focus = %d, want %d", hcBlur.win.focus.nodeID, blurItemRef.NodeID())
				}
				sendMouseDown(hcBlur.win, PointerButtonPrimary, Point{X: 230, Y: 140})
				sendMouseUp(hcBlur.win, PointerButtonPrimary, Point{X: 230, Y: 140})
				hcBlur.Settle()
				assertNoVerifyErr(t, hcBlur)
				if hcBlur.win.focus.nodeID != 0 || hcBlur.win.focus.focusVisible {
					t.Fatalf("explicit cx.Blur() inside Down-consuming bg must yield (0, false), got (%d, %v)", hcBlur.win.focus.nodeID, hcBlur.win.focus.focusVisible)
				}
			})
		}
	})

	t.Run("trigger_click_and_drag_suppressed_for_trigger_ref_and_trigger_node", func(t *testing.T) {
		t.Parallel()
		for _, useNode := range []bool{false, true} {
			t.Run(map[bool]string{false: "trigger_ref", true: "trigger_node"}[useNode], func(t *testing.T) {
				t.Parallel()
				open := NewState(false)
				trigRef := NewRef()
				trigClicks := 0
				dragStarts := 0
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Width:  300,
					Height: 200,
					Root: Func(func(cx *Cx) Element {
						isOpen := open.Get(cx)
						var ov Element
						if isOpen {
							spec := OverlaySpec{
								AnchorRef:             trigRef,
								Placement:             OverlayBelow,
								Gap:                   4,
								DismissOnOutsideClick: true,
								OnDismiss:             func(*Cx) { open.Set(false) },
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(80).Height(30).Build())
								},
							}
							if useNode {
								spec.TriggerNode = trigRef.NodeID()
							} else {
								spec.TriggerRef = trigRef
							}
							ov = Overlay(spec)
						}
						return Div().Style(NewStyle().Width(300).Height(200).Build()).Children(
							Div().Ref(trigRef).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(30).Build()).
								OnClick(func(*Cx) {
									trigClicks++
									open.Set(true)
								}).
								OnDrag(func(_ *Cx, ev DragEvent) {
									if ev.Phase == DragStart {
										dragStarts++
									}
								}),
							ov,
						)
					}),
				})
				assertNoVerifyErr(t, hc)
				// Open via clicking trigger.
				sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 30, Y: 20})
				sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 30, Y: 20})
				hc.Settle()
				if !open.Peek() || trigClicks != 1 {
					t.Fatalf("open=%v trigClicks=%d, want true and 1", open.Peek(), trigClicks)
				}
				// Click + drag on trigger while open: dismisses overlay, suppresses trigger click & drag.
				sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 30, Y: 20})
				sendMouseMove(hc.win, Point{X: 60, Y: 20})
				sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 30, Y: 20})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if open.Peek() || trigClicks != 1 || dragStarts != 0 {
					t.Fatalf("after trigger dismiss: open=%v trigClicks=%d dragStarts=%d, want false/1/0", open.Peek(), trigClicks, dragStarts)
				}
			})
		}
	})

	t.Run("consume_outside_click_survives_commit_chord_touch_pen_cancel_and_context_menu", func(t *testing.T) {
		t.Parallel()
		open := NewState(true)
		bgRef, itemRef := NewRef(), NewRef()
		var bgEvents []PointerPhase
		bgClicks := 0
		bgCtxMenus := 0
		var bgHoverEnters int
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				isOpen := open.Get(cx)
				var ov Element
				if isOpen {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   true,
						FocusOnOpen:           true,
						RestoreFocus:          true,
						OnDismiss:             func(*Cx) { open.Set(false) },
						Content: func(*Cx) Element {
							return Div().Ref(itemRef).Style(NewStyle().Width(80).Height(40).Build()).Focusable(true)
						},
					})
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(bgRef).Style(NewStyle().Absolute().Left(150).Top(50).Width(120).Height(80).Build()).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							bgEvents = append(bgEvents, ev.Phase)
							if ev.Phase == PointerEnter {
								bgHoverEnters++
							}
							return false
						}).
						OnClick(func(*Cx) { bgClicks++ }).
						OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
							bgCtxMenus++
							return true
						}),
					ov,
				)
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)

		// 1. Primary outside down is consumed; Frame() commits overlay close (retireSessionSecondary);
		// chord middle down + move + middle up + primary up must stay consumed until final release.
		bgEvents = nil
		bgHoverEnters = 0
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 180, Y: 70})
		hc.Frame() // runs retireSessionSecondary while Primary is held!
		assertNoVerifyErr(t, hc)
		if open.Peek() {
			t.Fatal("overlay should be closed after Frame")
		}
		// Chord middle press while Primary is fully consumed.
		sendMouseDown(hc.win, PointerButtonMiddle, Point{X: 185, Y: 75})
		sendMouseMove(hc.win, Point{X: 190, Y: 80})
		// Releasing Middle while Primary is still consumed must NOT leak hover via afterNonTouchUp.
		sendMouseUp(hc.win, PointerButtonMiddle, Point{X: 190, Y: 80})
		if len(bgEvents) != 0 || bgClicks != 0 {
			t.Fatalf("consumed gesture leaked events before final up: events=%v clicks=%d", bgEvents, bgClicks)
		}
		// Releasing Primary completes the gesture and restores normal hover via afterNonTouchUp.
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 195, Y: 85})
		if bgClicks != 0 || bgHoverEnters != 1 {
			t.Fatalf("after final release: bgClicks=%d bgHoverEnters=%d (events=%v)", bgClicks, bgHoverEnters, bgEvents)
		}

		// 2. Right-click (context menu trigger) is NOT consumed even when ConsumeOutsideClick=true.
		open.Set(true)
		hc.Settle()
		bgEvents = nil
		bgCtxMenus = 0
		sendMouseDown(hc.win, PointerButtonSecondary, Point{X: 180, Y: 70})
		sendMouseMove(hc.win, Point{X: 185, Y: 75})
		sendMouseUp(hc.win, PointerButtonSecondary, Point{X: 185, Y: 75})
		hc.Settle()
		if bgCtxMenus != 1 {
			t.Fatalf("right click must not be consumed by ConsumeOutsideClick; bgCtxMenus=%d", bgCtxMenus)
		}

		// 3. Touch consumed outside click cleans up touch session on PointerUp.
		open.Set(true)
		hc.Settle()
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 7, Button: PointerButtonPrimary, Position: Point{X: 180, Y: 70}})
		hc.Frame()
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 7, Button: PointerButtonPrimary, Position: Point{X: 180, Y: 70}})
		if idx := hc.win.input.findSessionIdx(7, PointerTouch); idx >= 0 {
			t.Fatalf("touch session leaked after consumed outside up: %+v", hc.win.input.pointers[idx])
		}

		// 4. Pen consumed outside click keeps isPenSessionIdle false until single-button Cancel clears it.
		open.Set(true)
		hc.Settle()
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerPen, PointerID: 9, Button: PointerButtonPrimary, Position: Point{X: 180, Y: 70}})
		penIdx := hc.win.input.findSessionIdx(9, PointerPen)
		if penIdx < 0 || isPenSessionIdle(&hc.win.input.pointers[penIdx]) {
			t.Fatal("pen session with consumedOutsideButtons must not be idle")
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerPen, PointerID: 9, Button: PointerButtonPrimary, Position: Point{X: 180, Y: 70}})
		penIdx = hc.win.input.findSessionIdx(9, PointerPen)
		if penIdx >= 0 && !isPenSessionIdle(&hc.win.input.pointers[penIdx]) {
			t.Fatalf("pen session should be idle after cancel: %+v", hc.win.input.pointers[penIdx])
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerPen, PointerID: 9})
		if hc.win.input.findSessionIdx(9, PointerPen) >= 0 {
			t.Fatal("idle pen session should be removed on PointerLeave")
		}

		// 5. Primary outside consume aborts an active drag cleanly.
		dragOpen := NewState(false)
		dragRef := NewRef()
		dragCancels := 0
		hcDrag := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if dragOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   true,
						OnDismiss:             func(*Cx) { dragOpen.Set(false) },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(50).Height(30).Build())
						},
					})
				}
				return Div().Style(NewStyle().Width(300).Height(200).Build()).Children(
					Div().Ref(dragRef).Style(NewStyle().Absolute().Left(100).Top(50).Width(100).Height(60).Build()).
						OnDrag(func(_ *Cx, ev DragEvent) {
							if ev.Phase == DragCancel {
								dragCancels++
							}
						}),
					ov,
				)
			}),
		})
		defer hcDrag.Close()
		sendMouseDown(hcDrag.win, PointerButtonPrimary, Point{X: 120, Y: 70})
		sendMouseMove(hcDrag.win, Point{X: 140, Y: 70}) // enters dragActive
		dragOpen.Set(true)
		hcDrag.Frame()
		// Re-press Primary outside while dragActive -> consumed outside must abort active drag.
		sendMouseDown(hcDrag.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		hcDrag.Settle()
		if dragCancels != 1 {
			t.Fatalf("expected active drag canceled on consumed outside down, got %d", dragCancels)
		}
	})

	t.Run("background_capture_chord_consume_hides_buttons_and_owning_btn_up_releases_capture", func(t *testing.T) {
		t.Parallel()
		open := NewState(false)
		bgRef := NewRef()
		var moveButtons []PointerButtons
		lostCount := 0
		attemptCaptureOnMove := false
		capAttempted := false
		capConsumedBtnOK := true
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if open.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   true,
						OnDismiss:             func(*Cx) { open.Set(false) },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(40).Build())
						},
					})
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(bgRef).Style(NewStyle().Absolute().Left(150).Top(50).Width(120).Height(80).Build()).
						OnPointer(func(cx *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerDown && ev.Button == PointerButtonPrimary {
								cx.CapturePointer(bgRef.NodeID(), ev.PointerID, func(*Cx) { lostCount++ })
							}
							if ev.Phase == PointerMove {
								moveButtons = append(moveButtons, ev.Buttons)
								if attemptCaptureOnMove {
									capAttempted = true
									capConsumedBtnOK = cx.CapturePointer(bgRef.NodeID(), ev.PointerID, nil).Valid()
								}
							}
							return false
						}),
					ov,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		// Press Primary on bg to acquire capture, then open overlay programmatically.
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 180, Y: 70})
		open.Set(true)
		hc.Frame()
		// Middle button down outside overlay is consumed while Primary holds capture.
		sendMouseDown(hc.win, PointerButtonMiddle, Point{X: 190, Y: 80})
		moveButtons = nil
		sendMouseMove(hc.win, Point{X: 200, Y: 85})
		if len(moveButtons) != 1 || moveButtons[0] != PointerButtonsPrimary {
			t.Fatalf("captured Move buttons = %v, want [Primary] without leaking consumed Middle", moveButtons)
		}
		// Release Middle (consumed) -> capture remains intact.
		sendMouseUp(hc.win, PointerButtonMiddle, Point{X: 200, Y: 85})
		if lostCount != 0 {
			t.Fatalf("lostCount = %d after releasing non-owning consumed button, want 0", lostCount)
		}
		// Reopen overlay and re-press Primary (owningBtn) outside so owningBtn itself enters consumedOutsideButtons
		// (downButtons == Primary, visibleButtons == 0 while capture is still held).
		open.Set(true)
		hc.Frame()
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 200, Y: 85})
		// While capture is still live and visButtons == 0, an active PointerMove callback calling
		// cx.CapturePointer must hit capturePointer's visButtons == 0 guard and return invalid handle.
		attemptCaptureOnMove = true
		sendMouseMove(hc.win, Point{X: 205, Y: 85})
		attemptCaptureOnMove = false
		if !capAttempted || capConsumedBtnOK {
			t.Fatalf("CapturePointer inside live Move with visButtons==0: attempted=%v valid=%v, want true/false", capAttempted, capConsumedBtnOK)
		}
		// Releasing owningBtn through consumedOutsideButtons must release capture and deliver onLost.
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 205, Y: 85})
		hc.Settle()
		if lostCount != 1 {
			t.Fatalf("owningBtn release via consumedOutsideButtons must fire onLost once, got %d", lostCount)
		}
		// Also verify non-consumed chord down while captured runs Step 6 (clears consumed mask + handleCapturedDown).
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 180, Y: 70})
		sendMouseDown(hc.win, PointerButtonSecondary, Point{X: 180, Y: 70})
		sendMouseUp(hc.win, PointerButtonSecondary, Point{X: 180, Y: 70})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 180, Y: 70})
		hc.Settle()
	})

	t.Run("mixed_consume_multi_overlay_sync_frame_in_top_dismiss_keeps_consume", func(t *testing.T) {
		t.Parallel()
		openBottom := NewState(true)
		openTop := NewState(true)
		trigRef, topItemRef := NewRef(), NewRef()
		var bgEvents []PointerPhase
		bgClicks := 0
		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var ovBottom, ovTop Element
				if openBottom.Get(cx) {
					ovBottom = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 60},
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   true,
						OnDismiss:             func(*Cx) { openBottom.Set(false) },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(40).Build())
						},
					})
				}
				if openTop.Get(cx) {
					ovTop = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 120},
						TriggerRef:            trigRef,
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   false,
						FocusOnOpen:           true,
						RestoreFocus:          true,
						OnDismiss: func(*Cx) {
							openTop.Set(false)
							// Synchronous Frame() before bottom overlay's OnDismiss runs!
							hc.Frame()
						},
						Content: func(*Cx) Element {
							return Div().Ref(topItemRef).Style(NewStyle().Width(80).Height(40).Build()).Focusable(true)
						},
					})
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(trigRef).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(30).Build()).Focusable(true),
					Div().Style(NewStyle().Absolute().Left(250).Top(200).Width(100).Height(80).Build()).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							bgEvents = append(bgEvents, ev.Phase)
							return false
						}).
						OnClick(func(*Cx) { bgClicks++ }),
					ovBottom,
					ovTop,
				)
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != topItemRef.NodeID() {
			t.Fatalf("expected top overlay item focused, got %d", hc.win.focus.nodeID)
		}
		// Outside click: pure planning sees bottom ConsumeOutsideClick=true so pointerHandled=false.
		// Even though top OnDismiss synchronously runs Frame():
		// 1. bottom overlay MUST still receive OnDismiss (dismissDispatchAborted ignores commitGen),
		// 2. top overlay restores focus to trigRef because ConsumeOutsideClick consumes Down (pointerHandled=false),
		// 3. handleDown still records consumedOutsideButtons so subsequent Move/chord/Up never leak to bg!
		bgEvents = nil
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		if openBottom.Peek() {
			t.Fatal("bottom overlay must still be dismissed even after top OnDismiss ran synchronous Frame()")
		}
		sendMouseMove(hc.win, Point{X: 310, Y: 255})
		sendMouseDown(hc.win, PointerButtonMiddle, Point{X: 310, Y: 255})
		sendMouseUp(hc.win, PointerButtonMiddle, Point{X: 310, Y: 255})
		if len(bgEvents) != 0 || bgClicks != 0 {
			t.Fatalf("consumed outside gesture after sync Frame() leaked to background: events=%v clicks=%d", bgEvents, bgClicks)
		}
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 310, Y: 255})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if bgClicks != 0 {
			t.Fatalf("bgClicks = %d after consumed outside release, want 0", bgClicks)
		}
		if hc.win.focus.nodeID != trigRef.NodeID() {
			t.Fatalf("expected top overlay to restore focus to trigger under ConsumeOutsideClick (pointerHandled=false), got %d want %d", hc.win.focus.nodeID, trigRef.NodeID())
		}
	})

	t.Run("sibling_sync_frame_skips_closed_overlay_and_restores_focus", func(t *testing.T) {
		t.Parallel()
		openO1, openO2 := NewState(true), NewState(true)
		o1TrigRef, o1ItemRef := NewRef(), NewRef()
		o1Calls := 0
		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var e1, e2 Element
				if openO1.Get(cx) {
					e1 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 60},
						TriggerRef:            o1TrigRef,
						DismissOnOutsideClick: true,
						FocusOnOpen:           true,
						RestoreFocus:          true,
						OnDismiss:             func(*Cx) { o1Calls++ },
						Content: func(*Cx) Element {
							return Div().Ref(o1ItemRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())
						},
					})
				}
				if openO2.Get(cx) {
					e2 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 110},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							openO2.Set(false)
							openO1.Set(false)
							// Synchronously commit O1's unmount before O1's own callback turn arrives!
							hc.Frame()
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(30).Build())
						},
					})
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(o1TrigRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(30).Build()),
					Div().Style(NewStyle().Absolute().Left(250).Top(200).Width(100).Height(80).Build()).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							return ev.Phase == PointerDown
						}),
					e1,
					e2,
				)
			}),
		})
		hc.Focus(uint64(o1ItemRef.NodeID()))
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != o1ItemRef.NodeID() {
			t.Fatalf("expected O1 item focused, got %d", hc.win.focus.nodeID)
		}
		// Outside click on Down-consuming non-focusable background (pointerHandled=false):
		// O2 closes O1 and calls Frame() synchronously; O1 is skipped on live recheck (0 calls)
		// and settles focus normally by restoring to o1TrigRef.
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 280, Y: 230})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 280, Y: 230})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if o1Calls != 0 {
			t.Fatalf("already-closed O1 should be skipped on recheck, got o1Calls=%d", o1Calls)
		}
		if hc.win.focus.nodeID != o1TrigRef.NodeID() {
			t.Fatalf("O1 closed inside O2 sync Frame() must restore focus to o1TrigRef %d, got %d", o1TrigRef.NodeID(), hc.win.focus.nodeID)
		}
	})

	t.Run("three_edge_hierarchy_and_cycle_safe_outside_click_with_lifo_order", func(t *testing.T) {
		t.Parallel()
		parentItemRef, anchorChildRef, trigChildRef, disabledInParentRef := NewRef(), NewRef(), NewRef(), NewRef()
		var dismissOrder []string
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  500,
			Height: 400,
			Root: Column(
				// Declare child overlays BEFORE parent to prove LIFO follows placement openSeq, not declaration index.
				Overlay(OverlaySpec{
					AnchorRef:             anchorChildRef,
					Placement:             OverlayBeside,
					Gap:                   4,
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { dismissOrder = append(dismissOrder, "anchor-child") },
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(80).Height(30).Build()).ID("anchor-child-box")
					},
				}),
				Overlay(OverlaySpec{
					Position:              &Point{X: 260, Y: 20},
					TriggerRef:            trigChildRef,
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { dismissOrder = append(dismissOrder, "trigger-child") },
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(80).Height(30).Build()).ID("trigger-child-box")
					},
				}),
				Overlay(OverlaySpec{
					Position:              &Point{X: 10, Y: 10},
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { dismissOrder = append(dismissOrder, "parent") },
					Content: func(*Cx) Element {
						return Column(
							Div().Ref(parentItemRef).Style(NewStyle().Width(100).Height(25).Build()),
							Div().Ref(anchorChildRef).Style(NewStyle().Width(100).Height(25).Build()),
							Div().Ref(trigChildRef).Style(NewStyle().Width(100).Height(25).Build()),
							Div().Ref(disabledInParentRef).Disabled(true).Style(NewStyle().Width(100).Height(25).Build()),
							Overlay(OverlaySpec{
								Position:              &Point{X: 10, Y: 140},
								DismissOnOutsideClick: true,
								OnDismiss:             func(*Cx) { dismissOrder = append(dismissOrder, "logical-child") },
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(80).Height(30).Build()).ID("logical-child-box")
								},
							}),
						).Style(NewStyle().Width(100).Height(110).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)

		// Click disabled node inside parent: parent must NOT dismiss, while sibling children outside parent may dismiss?
		// Wait: anchor-child / trigger-child / logical-child do not contain parent, so clicking parent dismisses children but NOT parent.
		dismissOrder = nil
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 50, Y: 95})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 50, Y: 95})
		if slices.Contains(dismissOrder, "parent") {
			t.Fatalf("clicking disabled child inside parent must not dismiss parent; got %v", dismissOrder)
		}

		// Clicking inside anchor-child must NOT dismiss parent (via anchorHostOverlay edge).
		dismissOrder = nil
		anchorInfo, _ := hc.Inspect("anchor-child-box")
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: anchorInfo.Bounds.X + 10, Y: anchorInfo.Bounds.Y + 10})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: anchorInfo.Bounds.X + 10, Y: anchorInfo.Bounds.Y + 10})
		if slices.Contains(dismissOrder, "parent") || slices.Contains(dismissOrder, "anchor-child") {
			t.Fatalf("clicking anchor-child must not dismiss parent or anchor-child; got %v", dismissOrder)
		}

		// Clicking inside trigger-child must NOT dismiss parent (via Trigger host overlay edge).
		dismissOrder = nil
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 280, Y: 30})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 280, Y: 30})
		if slices.Contains(dismissOrder, "parent") || slices.Contains(dismissOrder, "trigger-child") {
			t.Fatalf("clicking trigger-child must not dismiss parent or trigger-child; got %v", dismissOrder)
		}

		// Clicking inside logical-child must NOT dismiss parent (via logical parent edge).
		dismissOrder = nil
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 30, Y: 150})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 30, Y: 150})
		if slices.Contains(dismissOrder, "parent") || slices.Contains(dismissOrder, "logical-child") {
			t.Fatalf("clicking logical-child must not dismiss parent or logical-child; got %v", dismissOrder)
		}

		// Clicking completely outside must dismiss children before parent (openSeq LIFO).
		dismissOrder = nil
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 450, Y: 350})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 450, Y: 350})
		parentIdx := slices.Index(dismissOrder, "parent")
		anchorIdx := slices.Index(dismissOrder, "anchor-child")
		logicalIdx := slices.Index(dismissOrder, "logical-child")
		if parentIdx < 0 || anchorIdx < 0 || logicalIdx < 0 {
			t.Fatalf("expected all overlays notified on outside click, got %v", dismissOrder)
		}
		if anchorIdx > parentIdx || logicalIdx > parentIdx {
			t.Fatalf("expected placed children dismissed before parent in LIFO order, got %v", dismissOrder)
		}
	})

	t.Run("mutual_trigger_cycle_walk_terminates_cleanly", func(t *testing.T) {
		t.Parallel()
		refA, refB := NewRef(), NewRef()
		dismisses := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Position:              &Point{X: 10, Y: 10},
					TriggerRef:            refB,
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { dismisses++ },
					Content:               func(*Cx) Element { return Div().Ref(refA).Style(NewStyle().Width(60).Height(30).Build()) },
				}),
				Overlay(OverlaySpec{
					Position:              &Point{X: 100, Y: 10},
					TriggerRef:            refA,
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { dismisses++ },
					Content:               func(*Cx) Element { return Div().Ref(refB).Style(NewStyle().Width(60).Height(30).Build()) },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		// Clicking inside A reaches both A and B via mutual TriggerRef cycle -> 0 dismisses, zero hang.
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 20, Y: 20})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 20, Y: 20})
		if dismisses != 0 {
			t.Fatalf("mutual trigger cycle click inside A dismissed %d times, want 0", dismisses)
		}
		// Clicking outside dismisses both once.
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 350, Y: 250})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 350, Y: 250})
		if dismisses != 2 {
			t.Fatalf("outside click dismissed %d times, want 2", dismisses)
		}
	})
}

func TestOverlayInteractActionEpochReentrancyAndWake(t *testing.T) {
	t.Parallel()

	t.Run("same_action_on_dismiss_frame_and_hide_no_double_fire", func(t *testing.T) {
		t.Parallel()
		dismissCount := 0
		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Overlay(OverlaySpec{
				Position:              &Point{X: 10, Y: 10},
				DismissOnOutsideClick: true,
				OnDismiss: func(*Cx) {
					dismissCount++
					hc.Frame()
					hc.win.hide()
				},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(60).Height(30).Build())
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 200, Y: 150})
		hc.Settle()
		if dismissCount != 1 {
			t.Fatalf("OnDismiss -> Frame -> hide fired %d times, want 1", dismissCount)
		}

		// Two ConsumeOutsideClick overlays: top OnDismiss calls hide() -> dismissDispatchAborted()
		// aborts the synchronous outside-click loop before bottom runs, releases bottom's reserved
		// state via top-level defer, and skips session materialization; bottom then receives exactly
		// one post-event Deactivate dismiss at dispatchDepth == 0 (never double-fired).
		syncBottomCalls := 0
		postBottomCalls := 0
		var hcAbort *headlessCore
		hcAbort = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Column(
				Overlay(OverlaySpec{
					Position:              &Point{X: 10, Y: 10},
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   true,
					OnDismiss: func(*Cx) {
						if hcAbort.win.input.dispatchDepth > 0 {
							syncBottomCalls++
						} else {
							postBottomCalls++
						}
					},
					Content: func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(20).Build()) },
				}),
				Overlay(OverlaySpec{
					Position:              &Point{X: 10, Y: 50},
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   true,
					OnDismiss:             func(*Cx) { hcAbort.win.hide() },
					Content:               func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(20).Build()) },
				}),
			),
		})
		defer hcAbort.Close()
		sendMouseDown(hcAbort.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		if syncBottomCalls != 0 || postBottomCalls != 1 {
			t.Fatalf("hide() inside top OnDismiss: sync=%d post=%d, want 0/1",
				syncBottomCalls, postBottomCalls)
		}
		if len(hcAbort.win.input.pointers) != 0 {
			t.Fatalf("aborted consumed outside down must not materialize pointer session; pointers=%+v", hcAbort.win.input.pointers)
		}
		for _, id := range hcAbort.win.pipeline.tree.overlays {
			if st := hcAbort.win.pipeline.tree.arena.resolve(id).overlayCold().dismissState; st != overlayDismissIdle {
				t.Fatalf("overlay %d dismissState = %d after aborted hide, want idle", id, st)
			}
		}
	})

	t.Run("post_event_deactivate_callback_reentering_hide_no_double_fire", func(t *testing.T) {
		t.Parallel()
		dismissCount := 0
		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Overlay(OverlaySpec{
				Position:              &Point{X: 10, Y: 10},
				DismissOnOutsideClick: true,
				OnDismiss: func(*Cx) {
					dismissCount++
					// Re-activate then hide() so hide() observes wasVisibleActive=true and genuinely
					// enters enqueueDeactivateDismissOverlays(deactivateActionEpoch()), proving
					// activeActionEpoch reuse prevents duplicate dismissal within the same epoch.
					hc.win.setActive(true)
					hc.win.hide()
				},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(60).Height(30).Build())
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		hc.win.setActive(false)
		hc.Settle()
		if dismissCount != 1 {
			t.Fatalf("setActive(false) -> postEvent OnDismiss -> setActive(true)+hide() fired %d times, want 1", dismissCount)
		}
	})

	t.Run("hide_during_flush_running_enqueues_deactivate_and_wakes_host", func(t *testing.T) {
		t.Parallel()
		dismissCount := 0
		wakeCount := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Overlay(OverlaySpec{
				Position:              &Point{X: 10, Y: 10},
				DismissOnOutsideClick: true,
				OnDismiss:             func(*Cx) { dismissCount++ },
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(60).Height(30).Build())
				},
			}),
		})
		hc.win.setOnNeedsFrame(func() { wakeCount++ })
		// Simulate hide() arriving while discrete flush is running.
		hc.win.input.flush.phase = flushRunning
		hc.win.hide()
		hc.win.input.flush.phase = flushIdle
		if wakeCount == 0 {
			t.Fatal("hide() during flushRunning must call wakeIfPendingDeferredWork")
		}
		hc.win.flushPostEventsIfSafe()
		if dismissCount != 1 {
			t.Fatalf("expected 1 deactivate dismiss after flushRunning hide, got %d", dismissCount)
		}
	})

	t.Run("zero_frame_refusal_keeps_overlay_idle_and_allows_subsequent_restore", func(t *testing.T) {
		t.Parallel()
		open := NewState(true)
		refuse := true
		trigRef, itemRef := NewRef(), NewRef()
		dismissCalls := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if open.Get(cx) {
					ov = Overlay(OverlaySpec{
						AnchorRef:             trigRef,
						TriggerRef:            trigRef,
						Placement:             OverlayBelow,
						DismissOnOutsideClick: true,
						DismissOnEscape:       true,
						FocusOnOpen:           true,
						RestoreFocus:          true,
						OnDismiss: func(*Cx) {
							dismissCalls++
							if !refuse {
								open.Set(false)
							}
						},
						Content: func(*Cx) Element {
							return Div().Ref(itemRef).Style(NewStyle().Width(80).Height(30).Build()).Focusable(true).OnClick(func(*Cx) {
								open.Set(false)
							})
						},
					})
				}
				return Div().Style(NewStyle().Width(300).Height(200).Build()).Children(
					Div().Ref(trigRef).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(25).Build()).Focusable(true),
					ov,
				)
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)

		// 1. Outside passthrough click (right click keeps overlay focus intact without queueing pointer blur)
		// refused with zero tree dirtiness -> external close still restores focus cleanly.
		sendMouseDown(hc.win, PointerButtonSecondary, Point{X: 250, Y: 150})
		sendMouseUp(hc.win, PointerButtonSecondary, Point{X: 250, Y: 150})
		if dismissCalls != 1 {
			t.Fatalf("dismissCalls = %d, want 1", dismissCalls)
		}
		// Close externally without advancing actionEpoch -> pointerHandled=false so RestoreFocus runs cleanly.
		open.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != trigRef.NodeID() {
			t.Fatalf("expected RestoreFocus to trigger after refused passthrough + external close, got %d want %d", hc.win.focus.nodeID, trigRef.NodeID())
		}

		// 2. Reopen, refuse passthrough again, then press Enter on inner button to close -> RestoreFocus succeeds.
		open.Set(true)
		hc.Settle()
		sendMouseDown(hc.win, PointerButtonSecondary, Point{X: 250, Y: 150})
		sendMouseUp(hc.win, PointerButtonSecondary, Point{X: 250, Y: 150})
		sendKey(hc.win, KeyEnter, ModifierNone, false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != trigRef.NodeID() {
			t.Fatalf("expected RestoreFocus after refused passthrough + Enter close, got %d want %d", hc.win.focus.nodeID, trigRef.NodeID())
		}

		// 3. Reopen, refuse Escape once, then next independent Escape still fires OnDismiss.
		open.Set(true)
		hc.Settle()
		before := dismissCalls
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		refuse = false
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		hc.Settle()
		if dismissCalls != before+2 || open.Peek() {
			t.Fatalf("expected second independent Escape to fire and close: calls=%d before=%d open=%v", dismissCalls, before, open.Peek())
		}

		// 4. 3-overlay [o2, o1, o0] outside click & L2 activation:
		// o2 closes o1 and runs synchronous Frame() -> o1 is skipped by live recheck,
		// AND o0 MUST STILL receive OnDismiss (dismissDispatchAborted ignores commitGen),
		// AND o0 returns to overlayDismissIdle after its callback completes.
		o0Open, o1Open, o2Open := NewState(true), NewState(true), NewState(true)
		o0Calls, o1Calls, o2Calls := 0, 0, 0
		extRef := NewRef()
		var hcMulti *headlessCore
		hcMulti = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var e0, e1, e2 Element
				if o0Open.Get(cx) {
					e0 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 40},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { o0Calls++ }, // pure refusal
						Content:               func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(20).Build()) },
					})
				}
				if o1Open.Get(cx) {
					e1 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 70},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { o1Calls++ },
						Content:               func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(20).Build()) },
					})
				}
				if o2Open.Get(cx) {
					e2 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 100},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							o2Calls++
							o1Open.Set(false)
							hcMulti.Frame()
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(20).Build()) },
					})
				}
				return Column(
					Div().Ref(extRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()).OnClick(func(*Cx) {}),
					e0,
					e1,
					e2,
				)
			}),
		})
		defer hcMulti.Close()
		// Outside click: o2 closes o1 synchronously -> o1 skipped on live recheck, o0 still called and returns to idle.
		sendMouseDown(hcMulti.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		sendMouseUp(hcMulti.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		if o2Calls != 1 || o1Calls != 0 || o0Calls != 1 {
			t.Fatalf("outside sync close recheck failed: o2=%d o1=%d o0=%d, want 1/0/1", o2Calls, o1Calls, o0Calls)
		}
		if got := hcMulti.win.pipeline.tree.arena.resolve(hcMulti.win.focus.overlayStack[0].overlayID).overlayCold().dismissState; got != overlayDismissIdle {
			t.Fatalf("o0 dismissState after outside click = %d, want idle", got)
		}
		// Rebuild [o0, o1, o2] in ascending openSeq order so LIFO is [o2, o1, o0] again;
		// L2 Enter on extRef: o2 closes o1 synchronously -> o1 skipped on recheck, o0 still called and returns to idle.
		o2Open.Set(false)
		hcMulti.Settle()
		o1Open.Set(true)
		hcMulti.Settle()
		o2Open.Set(true)
		hcMulti.Focus(uint64(extRef.NodeID()))
		hcMulti.Settle()
		o0Calls, o1Calls, o2Calls = 0, 0, 0
		sendKey(hcMulti.win, KeyEnter, ModifierNone, false)
		if o2Calls != 1 || o1Calls != 0 || o0Calls != 1 {
			t.Fatalf("activation sync close recheck failed: o2=%d o1=%d o0=%d, want 1/0/1", o2Calls, o1Calls, o0Calls)
		}
		if got := hcMulti.win.pipeline.tree.arena.resolve(hcMulti.win.focus.overlayStack[0].overlayID).overlayCold().dismissState; got != overlayDismissIdle {
			t.Fatalf("o0 dismissState after activation = %d, want idle", got)
		}
	})

	t.Run("hide_and_set_active_edge_trigger_no_double_fire", func(t *testing.T) {
		t.Parallel()
		dismissCount := 0
		mode := 0
		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Div().Style(NewStyle().Width(300).Height(200).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if mode == 1 && ev.Phase == PointerUp {
						hc.win.hide()
						hc.win.setActive(false)
					}
					if mode == 2 && ev.Phase == PointerMove {
						hc.win.setActive(false)
						hc.win.hide()
					}
					return false
				}).
				Children(
					Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { dismissCount++ },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					}),
				),
		})
		assertNoVerifyErr(t, hc)

		// 1. PointerUp handler calls hide() then setActive(false) -> single edge transition -> 1 dismiss.
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 200, Y: 150})
		dismissCount = 0
		mode = 1
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 200, Y: 150})
		hc.Settle()
		if dismissCount != 1 {
			t.Fatalf("PointerUp hide()+setActive(false) fired %d times, want 1", dismissCount)
		}

		// Restore visible && active -> PointerMove handler calls setActive(false) then hide() -> 1 dismiss.
		mode = 0
		hc.win.show()
		hc.win.setActive(true)
		dismissCount = 0
		mode = 2
		sendMouseMove(hc.win, Point{X: 210, Y: 150})
		hc.Settle()
		if dismissCount != 1 {
			t.Fatalf("PointerMove setActive(false)+hide() fired %d times, want 1", dismissCount)
		}

		// Restore visible && active again -> next hide() fires 1 more time.
		mode = 0
		hc.win.show()
		hc.win.setActive(true)
		dismissCount = 0
		hc.win.hide()
		hc.Settle()
		if dismissCount != 1 {
			t.Fatalf("subsequent hide() after restore fired %d times, want 1", dismissCount)
		}
	})

	t.Run("on_dismiss_wakes_on_normal_return_and_panic_and_forbids_capture", func(t *testing.T) {
		t.Parallel()
		open := NewState(true)
		shouldPanic := false
		wakes := 0
		captureValid := true
		panelRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				if !open.Get(cx) {
					return Div().Style(NewStyle().Width(300).Height(200).Build())
				}
				return Div().Style(NewStyle().Width(300).Height(200).Build()).Children(
					Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(cx *Cx) {
							captureValid = cx.CapturePointer(panelRef.NodeID(), MousePointerID, nil).Valid()
							open.Set(false)
							if shouldPanic {
								panic("boom-in-dismiss")
							}
						},
						Content: func(*Cx) Element {
							return Div().Ref(panelRef).Style(NewStyle().Width(60).Height(30).Build())
						},
					}),
				)
			}),
		})
		hc.win.setOnNeedsFrame(func() { wakes++ })

		// Hold an already-visible button (Middle pressed inside panel) so sess.downButtons != 0 and
		// visibleButtons != 0 when Primary clicks outside; proves invokeOverlayDismiss clearing
		// r.activePhase/r.activeButton is strictly required to reject CapturePointer!
		sendMouseDown(hc.win, PointerButtonMiddle, Point{X: 25, Y: 20})
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		if captureValid {
			t.Fatal("CapturePointer inside OnDismiss with held visible button must return invalid handle")
		}
		if wakes == 0 {
			t.Fatal("OnDismiss mutating State must wake host via onNeedsFrame")
		}
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		sendMouseUp(hc.win, PointerButtonMiddle, Point{X: 250, Y: 150})
		hc.Settle()

		// Panic after mutating State still restores eventCxDepth/activePhase and wakes host.
		open.Set(true)
		hc.Settle()
		wakes = 0
		shouldPanic = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		}()
		if recovered != "boom-in-dismiss" {
			t.Fatalf("expected panic propagation, got %v", recovered)
		}
		if wakes == 0 {
			t.Fatal("panic inside OnDismiss after State mutation must still wake host")
		}
		if hc.win.input.eventCxDepth != 0 || hc.win.input.dispatchDepth != 0 || hc.win.input.activeActionEpoch != 0 {
			t.Fatalf("router state corrupted after OnDismiss panic: cxDepth=%d dispDepth=%d activeEpoch=%d",
				hc.win.input.eventCxDepth, hc.win.input.dispatchDepth, hc.win.input.activeActionEpoch)
		}
		hc.Settle()
		assertNoVerifyErr(t, hc)
	})
}

func TestOverlayInteractKeyboardActivationAndEscape(t *testing.T) {
	t.Parallel()

	t.Run("l2_activation_dismisses_outside_overlay_and_suppresses_trigger_only", func(t *testing.T) {
		t.Parallel()
		open := NewState(true)
		trigRef, extBtnRef := NewRef(), NewRef()
		trigClicks, extClicks := 0, 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if open.Get(cx) {
					ov = Overlay(OverlaySpec{
						AnchorRef:             trigRef,
						TriggerRef:            trigRef,
						Placement:             OverlayBelow,
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { open.Set(false) },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(30).Build())
						},
					})
				}
				return Column(
					Div().Ref(trigRef).Style(NewStyle().Width(80).Height(25).Build()).Focusable(true).OnClick(func(*Cx) {
						trigClicks++
						open.Set(true)
					}),
					Div().Ref(extBtnRef).Style(NewStyle().Width(80).Height(25).Build()).Focusable(true).OnClick(func(*Cx) {
						extClicks++
					}),
					ov,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		// Focus external button and press Enter: overlay dismisses AND external button still activates.
		hc.Focus(uint64(extBtnRef.NodeID()))
		hc.Frame()
		sendKey(hc.win, KeyEnter, ModifierNone, false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if open.Peek() || extClicks != 1 {
			t.Fatalf("ext activation: open=%v extClicks=%d, want false and 1", open.Peek(), extClicks)
		}

		// Reopen, focus Trigger, press Space: overlay dismisses AND trigger activation is suppressed.
		open.Set(true)
		hc.Focus(uint64(trigRef.NodeID()))
		hc.Settle()
		sendKey(hc.win, KeySpace, ModifierNone, false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if open.Peek() || trigClicks != 0 {
			t.Fatalf("trigger activation must be suppressed: open=%v trigClicks=%d", open.Peek(), trigClicks)
		}

		// If OnDismiss changes focus programmatically, external button activation is aborted.
		redirectOpen := NewState(true)
		extBtnRef2 := NewRef()
		extClicks2 := 0
		hc2 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if redirectOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 80},
						DismissOnOutsideClick: true,
						OnDismiss: func(cx *Cx) {
							redirectOpen.Set(false)
							cx.Blur()
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(30).Build())
						},
					})
				}
				return Column(
					Div().Ref(extBtnRef2).Style(NewStyle().Width(80).Height(25).Build()).Focusable(true).OnClick(func(*Cx) {
						extClicks2++
					}),
					ov,
				)
			}),
		})
		defer hc2.Close()
		hc2.Focus(uint64(extBtnRef2.NodeID()))
		hc2.Frame()
		sendKey(hc2.win, KeyEnter, ModifierNone, false)
		hc2.Settle()
		if extClicks2 != 0 {
			t.Fatalf("L2 activation must abort when OnDismiss changed focus intent; extClicks2=%d", extClicks2)
		}
	})

	t.Run("l35_escape_lifo_repeat_block_and_modifier_passthrough", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		escAction := NewAction("test.global_escape", Interact)
		l4Count := 0
		app.RegisterActions(escAction)
		app.On(escAction.Handle(func(*Cx) error {
			l4Count++
			return nil
		}))
		_ = app.BindKeys(Keystroke{Key: KeyEscape}.Bind(escAction))

		openA := NewState(true)
		openB := NewState(true)
		anchorA := NewRef()
		var order []string
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:                  app,
			Width:                300,
			Height:               200,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var ovB, ovA Element
				// Declare B before A while B anchors to A -> A placed first (seq 1), B placed second (seq 2).
				if openB.Get(cx) {
					ovB = Overlay(OverlaySpec{
						AnchorRef:       anchorA,
						Placement:       OverlayBelow,
						DismissOnEscape: true,
						OnDismiss: func(*Cx) {
							order = append(order, "B")
							openB.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(20).Build())
						},
					})
				}
				if openA.Get(cx) {
					ovA = Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnEscape: true,
						OnDismiss: func(*Cx) {
							order = append(order, "A")
							openA.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Ref(anchorA).Style(NewStyle().Width(80).Height(30).Build())
						},
					})
				}
				return Column(ovB, ovA)
			}),
		})
		defer hc.Close()
		assertNoVerifyErr(t, hc)

		// Shift+Escape is ignored by L3.5.
		sendKey(hc.win, KeyEscape, ModifierShift, false)
		if len(order) != 0 {
			t.Fatalf("Shift+Escape must not dismiss overlay; order=%v", order)
		}

		// 1st Escape dismisses top layer B (openSeq 2), NOT A.
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		hc.Settle()
		if !slices.Equal(order, []string{"B"}) || l4Count != 0 {
			t.Fatalf("1st Escape: order=%v l4Count=%d, want [B] and 0", order, l4Count)
		}

		// 2nd Escape dismisses remaining layer A, then commits A's unmount.
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		hc.Settle()
		if !slices.Equal(order, []string{"B", "A"}) || l4Count != 0 {
			t.Fatalf("2nd Escape: order=%v l4Count=%d, want [B A] and 0", order, l4Count)
		}

		// Repeat Escape after A already unmounted must STILL be blocked by escapeConsumedByOverlay (no leak to L4).
		sendKey(hc.win, KeyEscape, ModifierNone, true)
		if l4Count != 0 {
			t.Fatalf("Escape Repeat leaked to L4 binding after overlay unmount: l4Count=%d", l4Count)
		}

		// Fresh non-repeat Escape clears escapeConsumedByOverlay and reaches L4 global binding.
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		if l4Count != 1 {
			t.Fatalf("fresh Escape after overlays closed should reach L4; l4Count=%d", l4Count)
		}
	})
}

func TestOverlayInteractFocusLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("focus_on_open_variants_roving_visroot_modality_and_non_top_passthrough", func(t *testing.T) {
		t.Parallel()
		// 1. Subtree priority over focusable visRoot, empty roving skipped, ActiveRef roving honored, visRoot fallback.
		ovMode := NewState(0)
		rootBoxRef, childBtnRef, rovingBRef, afterEmptyRovingRef := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				m := ovMode.Get(cx)
				if m == 0 {
					return Div().Style(NewStyle().Width(100).Height(40).Build())
				}
				var content func(*Cx) Element
				switch m {
				case 1:
					// Focusable visRoot with nested overlay + empty roving + real child button.
					content = func(*Cx) Element {
						return Func(func(*Cx) Element {
							return Div().Ref(rootBoxRef).Focusable(true).Style(NewStyle().Width(120).Height(80).Build()).Children(
								Overlay(OverlaySpec{
									Position:    &Point{X: 200, Y: 10},
									PassThrough: true,
									Content: func(*Cx) Element {
										return Div().Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
									},
								}),
								RovingGroup(RovingOptions{}, Div().Style(NewStyle().Width(20).Height(10).Build())),
								Div().Ref(afterEmptyRovingRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
							)
						})
					}
				case 2:
					// visRoot itself wrapped in RovingGroup with ActiveRef pointing to second item.
					content = func(*Cx) Element {
						return RovingGroup(RovingOptions{ActiveRef: rovingBRef},
							Column(
								Div().Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
								Div().Ref(rovingBRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
							),
						)
					}
				case 3:
					// No focusable descendants -> falls back to focusable visRoot stripped of Func host.
					content = func(*Cx) Element {
						return Func(func(*Cx) Element {
							return Div().Ref(childBtnRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()).Children(
								Div().Style(NewStyle().Width(20).Height(10).Build()),
							)
						})
					}
				case 4:
					// Deep nested descendant inside non-focusable wrapper + non-empty child RovingGroup.
					content = func(*Cx) Element {
						return Div().Style(NewStyle().Width(100).Height(60).Build()).Children(
							Div().Style(NewStyle().Width(80).Height(20).Build()).Children(
								RovingGroup(RovingOptions{ActiveRef: rovingBRef}, Column(
									Div().Focusable(true).Style(NewStyle().Width(40).Height(10).Build()),
									Div().Ref(rovingBRef).Focusable(true).Style(NewStyle().Width(40).Height(10).Build()),
								)),
							),
						)
					}
				case 5:
					// Empty visRoot RovingGroup -> returns 0 without panic.
					content = func(*Cx) Element {
						return RovingGroup(RovingOptions{}, Div().Style(NewStyle().Width(60).Height(20).Build()))
					}
				case 6:
					// No focusable nodes anywhere -> returns 0 cleanly.
					content = func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(20).Build())
					}
				}
				return Overlay(OverlaySpec{
					Position:    &Point{X: 10, Y: 10},
					FocusOnOpen: true,
					Content:     content,
				})
			}),
		})
		assertNoVerifyErr(t, hc)

		// Open via keyboard modality -> focusVisible == true; skips nested overlay & empty roving, picks afterEmptyRovingRef.
		sendKey(hc.win, KeyName("a"), ModifierNone, false)
		ovMode.Set(1)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != afterEmptyRovingRef.NodeID() || !hc.win.focus.focusVisible {
			t.Fatalf("mode 1 focus = (%d, vis=%v), want (%d, true)", hc.win.focus.nodeID, hc.win.focus.focusVisible, afterEmptyRovingRef.NodeID())
		}

		// Close and reopen via mouse modality -> focusVisible == false; visRoot RovingGroup honors ActiveRef.
		ovMode.Set(0)
		hc.Settle()
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 5, Y: 5})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 5, Y: 5})
		ovMode.Set(2)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != rovingBRef.NodeID() || hc.win.focus.focusVisible {
			t.Fatalf("mode 2 focus = (%d, vis=%v), want (%d, false)", hc.win.focus.nodeID, hc.win.focus.focusVisible, rovingBRef.NodeID())
		}

		// Mode 3: fallback to focusable visRoot.
		ovMode.Set(0)
		hc.Settle()
		ovMode.Set(3)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != childBtnRef.NodeID() {
			t.Fatalf("mode 3 visRoot fallback focus = %d, want %d", hc.win.focus.nodeID, childBtnRef.NodeID())
		}

		// Mode 4: nested container + non-empty child RovingGroup resolves ActiveRef stop.
		ovMode.Set(0)
		hc.Settle()
		ovMode.Set(4)
		hc.Settle()
		if hc.win.focus.nodeID != rovingBRef.NodeID() {
			t.Fatalf("mode 4 child roving focus = %d, want %d", hc.win.focus.nodeID, rovingBRef.NodeID())
		}

		// Mode 5 & 6: empty visRoot RovingGroup and unfocusable overlay leave focus unset cleanly.
		for _, m := range []int{5, 6} {
			ovMode.Set(0)
			hc.Settle()
			ovMode.Set(m)
			hc.Settle()
			if hc.win.focus.nodeID != 0 {
				t.Fatalf("mode %d focus = %d, want 0", m, hc.win.focus.nodeID)
			}
		}

		// 2. Non-stack-top overlay flipping PassThrough true -> false must NOT steal FocusOnOpen from stack-top overlay.
		bottomPT := NewState(true)
		showTop := NewState(false)
		bottomBtnRef, topBtnRef := NewRef(), NewRef()
		hc2 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				pt := bottomPT.Get(cx)
				var topOv Element
				if showTop.Get(cx) {
					topOv = Overlay(OverlaySpec{
						Position:    &Point{X: 120, Y: 10},
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return Div().Ref(topBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(
					Overlay(OverlaySpec{
						Position:    &Point{X: 10, Y: 10},
						PassThrough: pt,
						FocusOnOpen: !pt,
						Content: func(*Cx) Element {
							return Div().Ref(bottomBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())
						},
					}),
					topOv,
				)
			}),
		})
		defer hc2.Close()
		// Open top overlay on frame 2 (openSeq 2 > bottom openSeq 1) -> focuses topBtnRef.
		showTop.Set(true)
		hc2.Settle()
		if hc2.win.focus.nodeID != topBtnRef.NodeID() {
			t.Fatalf("expected top overlay focused, got %d want %d", hc2.win.focus.nodeID, topBtnRef.NodeID())
		}
		// Now flip bottom overlay PassThrough true -> false (with FocusOnOpen=true).
		// Bottom has openSeq 1 < top openSeq 2, so it inserts below stack top and must NOT steal focus!
		bottomPT.Set(false)
		hc2.Settle()
		assertNoVerifyErr(t, hc2)
		if hc2.win.focus.nodeID != topBtnRef.NodeID() {
			t.Fatalf("non-top PassThrough->false stole focus: got %d, want %d", hc2.win.focus.nodeID, topBtnRef.NodeID())
		}
	})

	t.Run("restore_focus_roving_fallback_and_wo10_p1_cross_layer_inheritance", func(t *testing.T) {
		t.Parallel()
		// 1. Trigger inside RovingGroup: (a) disabled while live uses rovingTabOwner fallback,
		// (b) unmounted uses preserved triggerRovingGroup, (c) changing trigger spec resets triggerRovingGroup.
		open := NewState(false)
		showTrig := NewState(true)
		disableTrig := NewState(false)
		swapTrig := NewState(false)
		trigRef, siblingRef, altTrigRef, itemRef := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var trigEl Element
				if showTrig.Get(cx) {
					trigEl = Div().Ref(trigRef).Disabled(disableTrig.Get(cx)).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())
				}
				var ov Element
				if open.Get(cx) {
					curTrig := trigRef
					if swapTrig.Get(cx) {
						curTrig = altTrigRef
					}
					ov = Overlay(OverlaySpec{
						Position:     &Point{X: 10, Y: 80},
						TriggerRef:   curTrig,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().Ref(itemRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())
						},
					})
				}
				return Column(
					RovingGroup(RovingOptions{}, Column(
						trigEl,
						Div().Ref(siblingRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build()),
					)),
					Div().Ref(altTrigRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build()),
					ov,
				)
			}),
		})
		// (a) Disabled trigger while live -> rovingTabOwner(trig) fallback.
		hc.Focus(uint64(trigRef.NodeID()))
		hc.Frame()
		open.Set(true)
		hc.Settle()
		disableTrig.Set(true)
		hc.Frame()
		open.Set(false)
		hc.Settle()
		if hc.win.focus.nodeID != siblingRef.NodeID() {
			t.Fatalf("disabled roving trigger fallback = %d, want %d", hc.win.focus.nodeID, siblingRef.NodeID())
		}
		// (b) Unmounted trigger -> preserved triggerRovingGroup fallback.
		disableTrig.Set(false)
		hc.Frame()
		hc.Focus(uint64(trigRef.NodeID()))
		hc.Frame()
		open.Set(true)
		hc.Settle()
		showTrig.Set(false)
		hc.Frame()
		open.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != siblingRef.NodeID() || !hc.win.focus.focusVisible {
			t.Fatalf("roving trigger fallback = (%d, vis=%v), want (%d, true)", hc.win.focus.nodeID, hc.win.focus.focusVisible, siblingRef.NodeID())
		}
		// (c) Changing TriggerRef spec while open resets triggerRovingGroup to new trigger's group (0).
		showTrig.Set(true)
		hc.Frame()
		open.Set(true)
		hc.Settle()
		swapTrig.Set(true)
		hc.Frame()
		if got := hc.win.focus.overlayStack[0].triggerRovingGroup; got != 0 {
			t.Fatalf("specChanged must reset triggerRovingGroup to 0, got %d", got)
		}
		open.Set(false)
		hc.Settle()
		if hc.win.focus.nodeID != altTrigRef.NodeID() {
			t.Fatalf("restored after trigger swap = %d, want altTrig %d", hc.win.focus.nodeID, altTrigRef.NodeID())
		}

		// 2. Nested simultaneous close: O1 (RestoreFocus=false, returnFocus=mainBtn) + O2 (RestoreFocus=true)
		// -> O2 inherits mainBtn via inheritedFallback (WO10-P1).
		openO1 := NewState(false)
		openO2 := NewState(false)
		openO3 := NewState(false)
		mainBtnRef, o1BtnRef, o2BtnRef, o3BtnRef := NewRef(), NewRef(), NewRef(), NewRef()
		hc2 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var ov1, ov3 Element
				if openO1.Get(cx) {
					var ov2 Element
					if openO2.Get(cx) {
						ov2 = Overlay(OverlaySpec{
							AnchorRef:             o1BtnRef,
							TriggerRef:            o1BtnRef,
							Placement:             OverlayBelow,
							DismissOnOutsideClick: true,
							FocusOnOpen:           true,
							RestoreFocus:          true,
							OnDismiss:             func(*Cx) { openO2.Set(false) },
							Content: func(*Cx) Element {
								return Div().Ref(o2BtnRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())
							},
						})
					}
					ov1 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 50},
						DismissOnOutsideClick: true,
						FocusOnOpen:           true,
						RestoreFocus:          false,
						OnDismiss:             func(*Cx) { openO1.Set(false) },
						Content: func(*Cx) Element {
							return Column(
								Div().Ref(o1BtnRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build()),
								ov2,
							)
						},
					})
				}
				if openO3.Get(cx) {
					ov3 = Overlay(OverlaySpec{
						Position:     &Point{X: 150, Y: 50},
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().Ref(o3BtnRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())
						},
					})
				}
				return Column(
					Div().Ref(mainBtnRef).Focusable(true).Style(NewStyle().Width(80).Height(24).Build()),
					ov1,
					ov3,
				)
			}),
		})
		defer hc2.Close()
		hc2.Focus(uint64(mainBtnRef.NodeID()))
		hc2.Frame()
		openO1.Set(true)
		hc2.Settle()
		openO2.Set(true)
		hc2.Settle()
		if hc2.win.focus.nodeID != o2BtnRef.NodeID() {
			t.Fatalf("expected o2BtnRef focused, got %d", hc2.win.focus.nodeID)
		}
		// Close O1 and O2 simultaneously: O2's trigger o1BtnRef is dead, O1 has RestoreFocus=false,
		// so O2 restores via O1's inheritedFallback = mainBtnRef.
		openO1.Set(false)
		openO2.Set(false)
		hc2.Settle()
		assertNoVerifyErr(t, hc2)
		if hc2.win.focus.nodeID != mainBtnRef.NodeID() {
			t.Fatalf("expected cross-layer inheritedFallback to mainBtnRef, got %d want %d", hc2.win.focus.nodeID, mainBtnRef.NodeID())
		}

		// 3. Same-frame handoff: (a) pointer click opens O1 (source 1 pointerHandled returnFocus with visible=false),
		// (b) O1 (RestoreFocus=true) closes while O3 opens -> O3 inherits O1's restoreTarget (source 3),
		// (c) O1 (RestoreFocus=false) closes while O3 opens -> O3 inherits O1's inheritedFallback (source 4).
		mainClickOpen := NewState(false)
		ptrTrigRef, ptrItemRef := NewRef(), NewRef()
		hcPtrRet := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if mainClickOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:     &Point{X: 10, Y: 60},
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().Ref(ptrItemRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())
						},
					})
				}
				return Div().Style(NewStyle().Width(300).Height(200).Build()).Children(
					Div().Ref(ptrTrigRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(24).Build()).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerDown {
								mainClickOpen.Set(true)
							}
							return false
						}),
					ov,
				)
			}),
		})
		defer hcPtrRet.Close()
		sendMouseDown(hcPtrRet.win, PointerButtonPrimary, Point{X: 30, Y: 20})
		hcPtrRet.Settle() // pointerHandled focuses ptrTrigRef while overlay opens -> captures returnFocus=ptrTrigRef, visible=false!
		sendMouseUp(hcPtrRet.win, PointerButtonPrimary, Point{X: 30, Y: 20})
		mainClickOpen.Set(false)
		hcPtrRet.Settle()
		if hcPtrRet.win.focus.nodeID != ptrTrigRef.NodeID() || hcPtrRet.win.focus.focusVisible {
			t.Fatalf("pointer-opened overlay restore = (%d, vis=%v), want (%d, false)", hcPtrRet.win.focus.nodeID, hcPtrRet.win.focus.focusVisible, ptrTrigRef.NodeID())
		}

		// Same-frame handoff O1 closes while O3 opens -> O3 inherits mainBtnRef (source 4).
		openO1.Set(true)
		hc2.Settle()
		openO1.Set(false)
		openO3.Set(true)
		hc2.Settle()
		if hc2.win.focus.nodeID != o3BtnRef.NodeID() {
			t.Fatalf("expected o3BtnRef focused, got %d", hc2.win.focus.nodeID)
		}
		openO3.Set(false)
		hc2.Settle()
		if hc2.win.focus.nodeID != mainBtnRef.NodeID() {
			t.Fatalf("O3 closing must restore inherited mainBtnRef, got %d want %d", hc2.win.focus.nodeID, mainBtnRef.NodeID())
		}

		// Same-frame handoff O1 (RestoreFocus=true) closes while O3 opens -> O3 inherits O1's restoreTarget (source 3).
		openR1, openR2 := NewState(false), NewState(false)
		rTrigRef, r1Ref, r2Ref := NewRef(), NewRef(), NewRef()
		hcSrc3 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var e1, e2 Element
				if openR1.Get(cx) {
					e1 = Overlay(OverlaySpec{
						Position:     &Point{X: 10, Y: 50},
						TriggerRef:   rTrigRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().Ref(r1Ref).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
						},
					})
				}
				if openR2.Get(cx) {
					e2 = Overlay(OverlaySpec{
						Position:     &Point{X: 80, Y: 50},
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().Ref(r2Ref).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
						},
					})
				}
				return Column(
					Div().Ref(rTrigRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
					e1,
					e2,
				)
			}),
		})
		defer hcSrc3.Close()
		// Open R1 with no prior focus (so returnFocus=0, only TriggerRef=rTrigRef provides restoreTarget!).
		openR1.Set(true)
		hcSrc3.Settle()
		openR1.Set(false)
		openR2.Set(true)
		hcSrc3.Settle()
		openR2.Set(false)
		hcSrc3.Settle()
		if hcSrc3.win.focus.nodeID != rTrigRef.NodeID() {
			t.Fatalf("source-3 restoreTarget inheritance failed: got %d want %d", hcSrc3.win.focus.nodeID, rTrigRef.NodeID())
		}

		// 4. Plain blank primary click (pointerHandled==true) skips Step 3 RestoreFocus and clears focus to 0,
		// while a Down-consuming non-focusable background (pointerHandled==false) falls through to Step 3 and
		// restores focus to outerTrigRef.
		for _, bgConsumes := range []bool{false, true} {
			outerOpen := NewState(true)
			innerOpen := NewState(true)
			outerTrigRef, innerBtnRef := NewRef(), NewRef()
			bgDownConsumed := 0
			hc3 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:  400,
				Height: 300,
				Root: Func(func(cx *Cx) Element {
					var ovOut Element
					if outerOpen.Get(cx) {
						var ovIn Element
						if innerOpen.Get(cx) {
							ovIn = Overlay(OverlaySpec{
								Position:              &Point{X: 10, Y: 100},
								DismissOnOutsideClick: true,
								FocusOnOpen:           true,
								RestoreFocus:          false,
								OnDismiss: func(*Cx) {
									innerOpen.Set(false)
									outerOpen.Set(false)
								},
								Content: func(*Cx) Element {
									return Div().Ref(innerBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())
								},
							})
						}
						ovOut = Overlay(OverlaySpec{
							Position:     &Point{X: 10, Y: 50},
							TriggerRef:   outerTrigRef,
							RestoreFocus: true,
							Content: func(*Cx) Element {
								return Column(
									Div().Style(NewStyle().Width(60).Height(24).Build()),
									ovIn,
								)
							},
						})
					}
					return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
						Div().Ref(outerTrigRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(24).Build()),
						Div().Style(NewStyle().Absolute().Left(250).Top(200).Width(100).Height(80).Build()).
							OnPointer(func(_ *Cx, ev PointerEvent) bool {
								if bgConsumes && ev.Phase == PointerDown {
									bgDownConsumed++
									return true
								}
								return false
							}),
						ovOut,
					)
				}),
			})
			hc3.Settle()
			if hc3.win.focus.nodeID != innerBtnRef.NodeID() {
				hc3.Close()
				t.Fatalf("bgConsumes=%v: expected innerBtnRef focused, got %d", bgConsumes, hc3.win.focus.nodeID)
			}
			sendMouseDown(hc3.win, PointerButtonPrimary, Point{X: 300, Y: 250})
			sendMouseUp(hc3.win, PointerButtonPrimary, Point{X: 300, Y: 250})
			hc3.Settle()
			assertNoVerifyErr(t, hc3)
			if bgConsumes {
				if bgDownConsumed != 1 {
					hc3.Close()
					t.Fatalf("expected background Down handler to consume event, got %d", bgDownConsumed)
				}
				if hc3.win.focus.nodeID != outerTrigRef.NodeID() {
					hc3.Close()
					t.Fatalf("Down-consuming background (pointerHandled=false) must restore outerTrigRef %d, got %d", outerTrigRef.NodeID(), hc3.win.focus.nodeID)
				}
			} else if hc3.win.focus.nodeID != 0 {
				hc3.Close()
				t.Fatalf("plain blank click (pointerHandled=true) must clear focus to 0, got %d", hc3.win.focus.nodeID)
			}
			hc3.Close()
		}
	})

	t.Run("prev_focus_overlays_priority_order_for_restore_and_lost_focus", func(t *testing.T) {
		t.Parallel()
		// 3 overlays opened in sequence A (openSeq 1) -> nested B (openSeq 2) -> C (openSeq 3),
		// where C anchors to A and triggers from B. BFS discovers A via anchorHostOverlay before B
		// via Trigger, so sorting prevFocusOverlays[1:] by overlayHigherPriority keeps B ahead of A.
		openA, openB, openC := NewState(false), NewState(false), NewState(false)
		raRef, rbRef, aAnchorRef, aItemRef, bTrigRef, cItemRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  500,
			Height: 400,
			Root: Func(func(cx *Cx) Element {
				var ovA, ovC Element
				if openA.Get(cx) {
					var ovB Element
					if openB.Get(cx) {
						ovB = Overlay(OverlaySpec{
							Position:     &Point{X: 120, Y: 60},
							TriggerRef:   rbRef,
							RestoreFocus: true,
							Content: func(*Cx) Element {
								return Div().Ref(bTrigRef).Focusable(true).Style(NewStyle().Width(70).Height(24).Build())
							},
						})
					}
					ovA = Overlay(OverlaySpec{
						Position:     &Point{X: 10, Y: 60},
						TriggerRef:   raRef,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Column(
								Div().Ref(aAnchorRef).Style(NewStyle().Width(70).Height(20).Build()),
								Div().Ref(aItemRef).Focusable(true).Style(NewStyle().Width(70).Height(20).Build()),
								ovB,
							)
						},
					})
				}
				if openC.Get(cx) {
					ovC = Overlay(OverlaySpec{
						AnchorRef:    aAnchorRef,
						TriggerRef:   bTrigRef,
						Placement:    OverlayBelow,
						FocusOnOpen:  true,
						RestoreFocus: false,
						Content: func(*Cx) Element {
							return Div().Ref(cItemRef).Focusable(true).Style(NewStyle().Width(70).Height(24).Build())
						},
					})
				}
				return Column(
					Div().Ref(raRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
					Div().Ref(rbRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
					ovA,
					ovC,
				)
			}),
		})
		openA.Set(true)
		hc.Settle()
		openB.Set(true)
		hc.Settle()
		openC.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != cItemRef.NodeID() {
			t.Fatalf("expected cItemRef focused, got %d", hc.win.focus.nodeID)
		}

		// 1. Unmount C alone (RestoreFocus=false) -> recoverLostFocus must pick B's stop (bTrigRef) before A!
		openC.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != bTrigRef.NodeID() {
			t.Fatalf("recoverLostFocus after C unmount = %d, want B's item %d (not A's %d)", hc.win.focus.nodeID, bTrigRef.NodeID(), aItemRef.NodeID())
		}

		// 2. Reopen C, then close A, B, C simultaneously -> must restore to B's target R_B (not A's R_A)!
		openC.Set(true)
		hc.Settle()
		if hc.win.focus.nodeID != cItemRef.NodeID() {
			t.Fatalf("reopened C focus = %d, want %d", hc.win.focus.nodeID, cItemRef.NodeID())
		}
		openA.Set(false)
		openB.Set(false)
		openC.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != rbRef.NodeID() {
			t.Fatalf("simultaneous close restore = %d, want R_B %d (not R_A %d)", hc.win.focus.nodeID, rbRef.NodeID(), raRef.NodeID())
		}
	})

	t.Run("pointer_handled_return_focus_skips_closed_restore_and_respects_bg_target", func(t *testing.T) {
		t.Parallel()
		// 1. Plain blank primary click (pointerHandled=true, curFocus=0):
		// OvOuter closes, unloading OvInner and opening OvNew in the same frame.
		// selectOverlayReturnFocus sees pointerHandled=true and skips closed OvInner's restoreTarget (extTrigRef),
		// letting OvNew inherit inheritedFallback (mainBtnRef) instead.
		openOuter, openNew := NewState(false), NewState(false)
		mainBtnRef, bgBtnRef, extTrigRef, innerBtnRef, newBtnRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var ovOuter, ovNew Element
				if openOuter.Get(cx) {
					ovOuter = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 60},
						DismissOnOutsideClick: true,
						RestoreFocus:          false,
						OnDismiss: func(*Cx) {
							openOuter.Set(false)
							openNew.Set(true)
						},
						Content: func(*Cx) Element {
							return Column(
								Div().Style(NewStyle().Width(60).Height(20).Build()),
								Overlay(OverlaySpec{
									Position:              &Point{X: 10, Y: 110},
									TriggerRef:            extTrigRef,
									DismissOnOutsideClick: false,
									FocusOnOpen:           true,
									RestoreFocus:          true,
									Content: func(*Cx) Element {
										return Div().Ref(innerBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
									},
								}),
							)
						},
					})
				}
				if openNew.Get(cx) {
					ovNew = Overlay(OverlaySpec{
						Position:     &Point{X: 120, Y: 60},
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().Ref(newBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
						},
					})
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(mainBtnRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(24).Build()),
					Div().Ref(extTrigRef).Focusable(true).Style(NewStyle().Absolute().Left(110).Top(10).Width(80).Height(24).Build()),
					Div().Ref(bgBtnRef).Focusable(true).Style(NewStyle().Absolute().Left(220).Top(10).Width(80).Height(24).Build()),
					Div().Style(NewStyle().Absolute().Left(250).Top(200).Width(100).Height(80).Build()),
					ovOuter,
					ovNew,
				)
			}),
		})
		hc.Focus(uint64(mainBtnRef.NodeID()))
		hc.Settle()
		openOuter.Set(true)
		hc.Settle()
		if hc.win.focus.nodeID != innerBtnRef.NodeID() {
			t.Fatalf("expected innerBtnRef focused, got %d", hc.win.focus.nodeID)
		}
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 280, Y: 230})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 280, Y: 230})
		hc.Settle()
		if hc.win.focus.nodeID != newBtnRef.NodeID() {
			t.Fatalf("expected OvNew focused, got %d", hc.win.focus.nodeID)
		}
		openNew.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != mainBtnRef.NodeID() {
			t.Fatalf("OvNew restore after plain blank click = %d, want mainBtnRef %d (not closed extTrigRef %d)", hc.win.focus.nodeID, mainBtnRef.NodeID(), extTrigRef.NodeID())
		}

		// 2. Primary click on focusable background bgBtnRef (pointerHandled=true, curFocus=bgBtnRef)
		// closing OvOuter and opening OvNew in the same frame -> OvNew captures bgBtnRef as returnFocus
		// and restores to bgBtnRef with focusVisible=false when closed.
		hc.Focus(uint64(mainBtnRef.NodeID()))
		hc.Settle()
		openOuter.Set(true)
		hc.Settle()
		if hc.win.focus.nodeID != innerBtnRef.NodeID() {
			t.Fatalf("reopened innerBtnRef focus = %d, want %d", hc.win.focus.nodeID, innerBtnRef.NodeID())
		}
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 250, Y: 20})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 250, Y: 20})
		hc.Settle()
		if hc.win.focus.nodeID != newBtnRef.NodeID() {
			t.Fatalf("expected OvNew focused after bgBtn click, got %d", hc.win.focus.nodeID)
		}
		openNew.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != bgBtnRef.NodeID() || hc.win.focus.focusVisible {
			t.Fatalf("OvNew restore after bgBtn click = (%d, visible=%v), want (%d, false)", hc.win.focus.nodeID, hc.win.focus.focusVisible, bgBtnRef.NodeID())
		}

		// 3. Plain blank click with no surviving inheritedFallback (initial focus was 0) returns (0, false)
		// for selectOverlayReturnFocus's pointerHandled terminal return.
		hc.Blur()
		hc.Settle()
		openOuter.Set(true)
		hc.Settle()
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 280, Y: 230})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 280, Y: 230})
		hc.Settle()
		if hc.win.focus.nodeID != newBtnRef.NodeID() {
			t.Fatalf("expected OvNew focused when initial focus was 0, got %d", hc.win.focus.nodeID)
		}
		if len(hc.win.focus.overlayStack) != 1 || hc.win.focus.overlayStack[0].returnFocus != 0 {
			t.Fatalf("OvNew returnFocus with no fallback after plain blank click = %+v, want returnFocus=0", hc.win.focus.overlayStack)
		}
	})

	t.Run("step5_lost_focus_recovery_chain_inside_active_overlay", func(t *testing.T) {
		t.Parallel()
		stage := NewState(0)
		trigRef, rootContainerRef, btn1Ref, btn2Ref := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				st := stage.Get(cx)
				var items []Element
				switch st {
				case 0:
					items = []Element{
						Div().Ref(btn1Ref).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
						Div().Ref(btn2Ref).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
					}
				case 1:
					// Delete focused btn1 -> recovers single-layer neighbor btn2.
					items = []Element{
						Div().Ref(btn2Ref).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
					}
				case 2:
					// Delete btn2 too; focusable root container remains the sole tab stop in the layer.
					items = nil
				case 3:
					// Container no longer focusable either -> recovers overlayStack entry Trigger!
					items = nil
				}
				panel := Div().Ref(rootContainerRef).Style(NewStyle().Width(80).Height(60).Build()).Children(items...)
				if st < 3 {
					panel = panel.Focusable(true)
				}
				return Column(
					Div().Ref(trigRef).Focusable(true).Style(NewStyle().Width(80).Height(24).Build()),
					Overlay(OverlaySpec{
						AnchorRef:   trigRef,
						TriggerRef:  trigRef,
						Placement:   OverlayBelow,
						FocusOnOpen: true,
						Content:     func(*Cx) Element { return panel },
					}),
				)
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != btn1Ref.NodeID() {
			t.Fatalf("initial FocusOnOpen = %d, want btn1 %d", hc.win.focus.nodeID, btn1Ref.NodeID())
		}
		stage.Set(1)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != btn2Ref.NodeID() {
			t.Fatalf("stage 1 neighbor recovery = %d, want btn2 %d", hc.win.focus.nodeID, btn2Ref.NodeID())
		}
		stage.Set(2)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != rootContainerRef.NodeID() {
			t.Fatalf("stage 2 container recovery = %d, want container %d", hc.win.focus.nodeID, rootContainerRef.NodeID())
		}
		stage.Set(3)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != trigRef.NodeID() {
			t.Fatalf("stage 3 overlayStack trigger recovery = %d, want trig %d", hc.win.focus.nodeID, trigRef.NodeID())
		}
	})

	t.Run("live_overlay_lost_focus_excludes_self_descendant_trigger_in_nested_overlay", func(t *testing.T) {
		t.Parallel()
		openO1 := NewState(false)
		showO1Btn := NewState(true)
		mainBtnRef, o1BtnRef, innerO2BtnRef := NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var ov1 Element
				if openO1.Get(cx) {
					var btn Element
					if showO1Btn.Get(cx) {
						btn = Div().Ref(o1BtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
					}
					ov1 = Overlay(OverlaySpec{
						Position:     &Point{X: 10, Y: 50},
						TriggerRef:   innerO2BtnRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Column(
								btn,
								Overlay(OverlaySpec{
									Position: &Point{X: 100, Y: 50},
									Content: func(*Cx) Element {
										return Div().Ref(innerO2BtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
									},
								}),
							)
						},
					})
				}
				return Column(
					Div().Ref(mainBtnRef).Focusable(true).Style(NewStyle().Width(80).Height(24).Build()),
					ov1,
				)
			}),
		})
		hc.Focus(uint64(mainBtnRef.NodeID()))
		hc.Settle()
		openO1.Set(true)
		hc.Settle()
		hc.Focus(uint64(o1BtnRef.NodeID()))
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != o1BtnRef.NodeID() {
			t.Fatalf("expected o1BtnRef focused, got %d", hc.win.focus.nodeID)
		}
		// Unmount o1BtnRef while O1 and nested O2 remain live: resolveOverlayRestoreCandidate must
		// pass O1 as excludeOverlay so self-descendant innerO2BtnRef is rejected and returnFocus (mainBtnRef) wins.
		showO1Btn.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != mainBtnRef.NodeID() {
			t.Fatalf("live O1 lost-focus recovery = %d, want mainBtnRef %d (must exclude nested innerO2BtnRef %d)",
				hc.win.focus.nodeID, mainBtnRef.NodeID(), innerO2BtnRef.NodeID())
		}
	})
}

func TestOverlayInteractTabOrderAndOracle(t *testing.T) {
	t.Parallel()

	t.Run("roving_promoted_anchor_disabled_anchor_cycle_and_branch_match_oracle", func(t *testing.T) {
		t.Parallel()
		b1Ref, r1Ref, r2Ref, b2Ref, disRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		ovRovItemRef, ovDisItemRef := NewRef(), NewRef()
		ovAItemRef, ovBItemRef, ovCItemRef := NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  500,
			Height: 400,
			Root: Column(
				Div().Ref(b1Ref).Focusable(true).Style(NewStyle().Width(50).Height(20).Build()),
				RovingGroup(RovingOptions{ActiveRef: r2Ref}, Column(
					Div().Ref(r1Ref).Focusable(true).Style(NewStyle().Width(50).Height(20).Build()),
					Div().Ref(r2Ref).Focusable(true).Style(NewStyle().Width(50).Height(20).Build()),
				)),
				Div().Ref(disRef).Disabled(true).Focusable(true).Style(NewStyle().Width(50).Height(20).Build()),
				Div().Ref(b2Ref).Focusable(true).Style(NewStyle().Width(50).Height(20).Build()),
				// Overlay anchored to r1 inside RovingGroup -> promoted to RovingGroup owner, emitted right after rovingStop (r2).
				Overlay(OverlaySpec{
					AnchorRef: r1Ref,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return Div().Ref(ovRovItemRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
					},
				}),
				// Overlay anchored to disabled node -> falls back to Pass 1 root-end emission.
				Overlay(OverlaySpec{
					AnchorRef: disRef,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return Div().Ref(ovDisItemRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
					},
				}),
				// Branch C (Trigger inside B) declared BEFORE cycle A <-> B to verify Pass 2 cycle entry resolution!
				Overlay(OverlaySpec{
					Position:   &Point{X: 300, Y: 10},
					TriggerRef: ovBItemRef,
					Content: func(*Cx) Element {
						return Div().Ref(ovCItemRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
					},
				}),
				Overlay(OverlaySpec{
					Position:   &Point{X: 100, Y: 10},
					TriggerRef: ovBItemRef,
					Content: func(*Cx) Element {
						return Div().Ref(ovAItemRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
					},
				}),
				Overlay(OverlaySpec{
					Position:   &Point{X: 200, Y: 10},
					TriggerRef: ovAItemRef,
					Content: func(*Cx) Element {
						return Div().Ref(ovBItemRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)

		want := []uint64{
			uint64(b1Ref.NodeID()),
			uint64(r2Ref.NodeID()),
			uint64(ovRovItemRef.NodeID()),
			uint64(b2Ref.NodeID()),
			uint64(ovDisItemRef.NodeID()),
			// Pass 2: cycle {A, B} lowest index is A, emitting A -> B -> C deterministically.
			uint64(ovAItemRef.NodeID()),
			uint64(ovBItemRef.NodeID()),
			uint64(ovCItemRef.NodeID()),
		}
		got := hc.FocusOrder()
		if !slices.Equal(got, want) {
			t.Fatalf("FocusOrder = %v, want %v", got, want)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed on complex overlay tab order: %v", err)
		}
	})

	t.Run("explicit_trigger_overrides_anchor_and_implicit_ancestor_anchor_works", func(t *testing.T) {
		t.Parallel()
		aRef, bRef, ov1Ref, ov2Ref := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Div().Ref(aRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()).Children(
					// Implicit ancestor anchor (aRef).
					Overlay(OverlaySpec{
						Placement: OverlayBelow,
						Content: func(*Cx) Element {
							return Div().Ref(ov1Ref).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
						},
					}),
				),
				Div().Ref(bRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
				// Anchored to aRef visually, but TriggerRef is bRef -> Tab order inserts after bRef!
				Overlay(OverlaySpec{
					AnchorRef:  aRef,
					TriggerRef: bRef,
					Placement:  OverlayBelow,
					Content: func(*Cx) Element {
						return Div().Ref(ov2Ref).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		want := []uint64{
			uint64(aRef.NodeID()),
			uint64(ov1Ref.NodeID()),
			uint64(bRef.NodeID()),
			uint64(ov2Ref.NodeID()),
		}
		if got := hc.FocusOrder(); !slices.Equal(got, want) {
			t.Fatalf("FocusOrder = %v, want %v", got, want)
		}
	})

	t.Run("empty_root_and_zero_overlay_short_circuit_reset_open_seq_state", func(t *testing.T) {
		t.Parallel()
		showRoot := NewState(true)
		showOv := NewState(true)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				if !showRoot.Get(cx) {
					return nil
				}
				if !showOv.Get(cx) {
					return Div().Style(NewStyle().Width(50).Height(20).Build())
				}
				return Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(50).Height(20).Build())
					},
				})
			}),
		})
		assertNoVerifyErr(t, hc)
		firstSeq := hc.win.pipeline.tree.arena.resolve(hc.win.pipeline.tree.overlays[0]).overlayCold().openSeq
		if firstSeq == 0 {
			t.Fatal("expected non-zero openSeq after initial commit")
		}
		showOv.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		showRoot.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		showRoot.Set(true)
		showOv.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		secondSeq := hc.win.pipeline.tree.arena.resolve(hc.win.pipeline.tree.overlays[0]).overlayCold().openSeq
		if secondSeq <= firstSeq {
			t.Fatalf("reopened overlay openSeq = %d, want > %d", secondSeq, firstSeq)
		}
	})

	t.Run("anchor_node_only_and_self_trigger_rejected_verified_against_oracle", func(t *testing.T) {
		t.Parallel()
		anchorRef := NewRef()
		showOv := NewState(false)
		ovItemRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if showOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						AnchorNode: anchorRef.NodeID(),
						Placement:  OverlayBelow,
						Content: func(*Cx) Element {
							return Div().Ref(ovItemRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
						},
					})
				}
				return Column(
					Div().Ref(anchorRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
					ov,
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		showOv.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		want := []uint64{uint64(anchorRef.NodeID()), uint64(ovItemRef.NodeID())}
		if got := hc.FocusOrder(); !slices.Equal(got, want) {
			t.Fatalf("AnchorNode-only FocusOrder = %v, want %v", got, want)
		}

		// Descendant TriggerRef inside the overlay itself must be rejected by resolveOverlayTriggerNode.
		descRef := NewRef()
		hcSelf := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Overlay(OverlaySpec{
				Position:   &Point{X: 10, Y: 10},
				TriggerRef: descRef,
				Content: func(*Cx) Element {
					return Div().Ref(descRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
				},
			}),
		})
		defer hcSelf.Close()
		ovHost := hcSelf.win.pipeline.tree.arena.resolve(hcSelf.win.pipeline.tree.overlays[0])
		if got := resolveOverlayTriggerNode(hcSelf.win.pipeline.tree, ovHost); got != nil {
			t.Fatalf("descendant TriggerRef must be rejected, got %v", got)
		}
	})

	t.Run("validate_error_sentinels_distinct", func(t *testing.T) {
		t.Parallel()
		if errors.Is(errOverlayConflictingTrigger, errOverlayMissingOnDismiss) ||
			errors.Is(errOverlayPassThroughConflict, errOverlayInvalidConsumeOutsideClick) {
			t.Fatal("overlay validation sentinel errors must be distinct")
		}
	})
}

func TestOverlayInteractOptionZeroGuards(t *testing.T) {
	t.Parallel()

	catchPanic := func(fn func()) (caught bool) {
		defer func() {
			if recover() != nil {
				caught = true
			}
		}()
		fn()
		return false
	}

	t.Run("c1_inflight_reentrant_preserves_consume_and_trigger_suppress", func(t *testing.T) {
		t.Parallel()
		trigRef := NewRef()
		o1Calls := 0
		var sameConsumed, sameTrigSup, sameActSup bool
		var crossConsumed, crossTrigSup, crossActSup bool
		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
				Div().Ref(trigRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(30).Build()).OnClick(func(*Cx) {}),
				Overlay(OverlaySpec{
					AnchorRef:             trigRef,
					TriggerRef:            trigRef,
					Placement:             OverlayBelow,
					Gap:                   4,
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   true,
					OnDismiss: func(*Cx) {
						o1Calls++
						tree := hc.win.pipeline.tree
						ovID := tree.overlays[0]
						ovNode := tree.arena.resolve(ovID)
						curEpoch := hc.win.input.activeActionEpoch
						trigEv := PointerEvent{
							Phase:     PointerDown,
							PointerID: 1,
							Type:      PointerMouse,
							Button:    PointerButtonPrimary,
							Buttons:   PointerButtonsPrimary,
							Position:  Point{X: 30, Y: 20},
						}
						trigNode := tree.arena.resolve(trigRef.NodeID())
						sameConsumed, sameTrigSup = hc.win.input.dismissOverlaysOnPointerDown(trigEv, 0, curEpoch)
						sameActSup = hc.win.input.dismissOverlaysForActivation(tree, trigNode, curEpoch)

						crossEpoch := curEpoch + 99
						crossConsumed, crossTrigSup = hc.win.input.dismissOverlaysOnPointerDown(trigEv, 0, crossEpoch)
						crossActSup = hc.win.input.dismissOverlaysForActivation(tree, trigNode, crossEpoch)

						// Cross-epoch white-box reentry into runDeactivateDismissOverlay must hit
						// invokeMarkedOverlayDismiss's non-idle state guard without firing again.
						hc.win.runDeactivateDismissOverlay(ovID, ovNode.overlayCold().openSeq, crossEpoch+1)
					},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(80).Height(30).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)

		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 250, Y: 200})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 250, Y: 200})
		hc.Settle()
		if o1Calls != 1 {
			t.Fatalf("o1Calls = %d, want 1", o1Calls)
		}
		if !sameConsumed || !sameTrigSup || !sameActSup {
			t.Fatalf("same-epoch in-flight reentry lost consume/suppress: consumed=%v trigSup=%v actSup=%v",
				sameConsumed, sameTrigSup, sameActSup)
		}
		if !crossConsumed || !crossTrigSup || !crossActSup {
			t.Fatalf("cross-epoch in-flight reentry lost consume/suppress: consumed=%v trigSup=%v actSup=%v",
				crossConsumed, crossTrigSup, crossActSup)
		}
		ovID := hc.win.pipeline.tree.overlays[0]
		if st := hc.win.pipeline.tree.arena.resolve(ovID).overlayCold().dismissState; st != overlayDismissIdle {
			t.Fatalf("o1 dismissState after callback = %d, want idle", st)
		}
	})

	t.Run("c2_reserved_overlay_blocks_reentrant_preemption_and_guard_hit", func(t *testing.T) {
		t.Parallel()
		for _, passThrough := range []bool{false, true} {
			name := "interactive_o1"
			if passThrough {
				name = "passthrough_o1"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				openO1, openO2 := NewState(false), NewState(false)
				extBtnRef := NewRef()
				o1Calls, o2Calls, l4EscCalls := 0, 0, 0
				runPreemptionChecks := false
				var o1ID NodeID
				app := NewApp()
				defer app.closeApp()
				escAction := NewAction("test.overlay.r2.c2.esc", Interact)
				app.RegisterActions(escAction)
				app.On(escAction.Handle(func(*Cx) error {
					l4EscCalls++
					return nil
				}))
				_ = app.BindKeys(Keystroke{Key: KeyEscape}.Bind(escAction))
				var hc *headlessCore
				hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  400,
					Height: 300,
					Root: Func(func(cx *Cx) Element {
						var e1, e2 Element
						if openO1.Get(cx) {
							e1 = Overlay(OverlaySpec{
								Position:              &Point{X: 10, Y: 50},
								PassThrough:           passThrough,
								DismissOnOutsideClick: true,
								DismissOnEscape:       true,
								OnDismiss:             func(*Cx) { o1Calls++ },
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(80).Height(30).Build())
								},
							})
						}
						if openO2.Get(cx) {
							e2 = Overlay(OverlaySpec{
								Position:              &Point{X: 10, Y: 100},
								DismissOnOutsideClick: true,
								DismissOnEscape:       true,
								OnDismiss: func(*Cx) {
									o2Calls++
									if !runPreemptionChecks {
										return
									}
									tree := hc.win.pipeline.tree
									o1Node := tree.arena.resolve(o1ID)
									o1Cold := o1Node.overlayCold()
									if o1Cold.dismissState != overlayDismissReserved {
										t.Errorf("expected O1 reserved during O2.OnDismiss, got %d", o1Cold.dismissState)
									}
									prevEpoch := o1Cold.dismissedEpoch
									o1Seq := o1Cold.openSeq

									// 1. Reentrant Escape (full L1-L4 pipeline): L3.5 sees hasAnyEscape=true
									// so L4 never fires, and O1's reserved state prevents preemption.
									hc.win.dispatchKeyEvent(KeyEvent{Key: KeyEscape})
									if o1Calls != 0 || o1Cold.dismissedEpoch != prevEpoch || o1Cold.dismissState != overlayDismissReserved {
										t.Errorf("reentrant Escape preempted reserved O1: calls=%d epoch=%d->%d state=%d",
											o1Calls, prevEpoch, o1Cold.dismissedEpoch, o1Cold.dismissState)
									}

									// 2. Reentrant outside click with a fresh epoch.
									eOutside := hc.win.input.nextActionEpoch()
									hc.win.input.dismissOverlaysOnPointerDown(PointerEvent{
										Phase:     PointerDown,
										PointerID: 1,
										Type:      PointerMouse,
										Button:    PointerButtonPrimary,
										Buttons:   PointerButtonsPrimary,
										Position:  Point{X: 300, Y: 250},
									}, 0, eOutside)
									if o1Calls != 0 || o1Cold.dismissedEpoch != prevEpoch || o1Cold.dismissState != overlayDismissReserved {
										t.Errorf("reentrant outside click preempted reserved O1: calls=%d epoch=%d->%d state=%d",
											o1Calls, prevEpoch, o1Cold.dismissedEpoch, o1Cold.dismissState)
									}

									// 3. Reentrant L2 activation with a fresh epoch.
									eAct := hc.win.input.nextActionEpoch()
									hc.win.input.dismissOverlaysForActivation(tree, tree.arena.resolve(extBtnRef.NodeID()), eAct)
									if o1Calls != 0 || o1Cold.dismissedEpoch != prevEpoch || o1Cold.dismissState != overlayDismissReserved {
										t.Errorf("reentrant activation preempted reserved O1: calls=%d epoch=%d->%d state=%d",
											o1Calls, prevEpoch, o1Cold.dismissedEpoch, o1Cold.dismissState)
									}

									// 4. Reentrant deactivate with a fresh epoch hits invokeMarkedOverlayDismiss top guard.
									eDeact := hc.win.input.nextActionEpoch()
									hc.win.runDeactivateDismissOverlay(o1ID, o1Seq, eDeact)
									if o1Calls != 0 || o1Cold.dismissedEpoch != prevEpoch || o1Cold.dismissState != overlayDismissReserved {
										t.Errorf("reentrant deactivate preempted reserved O1: calls=%d epoch=%d->%d state=%d",
											o1Calls, prevEpoch, o1Cold.dismissedEpoch, o1Cold.dismissState)
									}
								},
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(80).Height(30).Build())
								},
							})
						}
						return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
							Div().Ref(extBtnRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(24).Build()).OnClick(func(*Cx) {}),
							e1,
							e2,
						)
					}),
				})
				openO1.Set(true)
				hc.Settle()
				o1ID = hc.win.pipeline.tree.overlays[0]
				openO2.Set(true)
				hc.Settle()
				assertNoVerifyErr(t, hc)

				// Path A: outside click E1 reserves [O2, O1].
				runPreemptionChecks = true
				sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
				sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
				hc.Settle()
				if o2Calls != 1 || o1Calls != 1 || l4EscCalls != 0 {
					t.Fatalf("outside click preemption test: o2=%d o1=%d l4Esc=%d, want 1/1/0", o2Calls, o1Calls, l4EscCalls)
				}
				if st := hc.win.pipeline.tree.arena.resolve(o1ID).overlayCold().dismissState; st != overlayDismissIdle {
					t.Fatalf("O1 dismissState after outside click = %d, want idle", st)
				}

				// Path B: L2 activation E1 reserves [O2, O1].
				o1Calls, o2Calls, l4EscCalls = 0, 0, 0
				hc.Focus(uint64(extBtnRef.NodeID()))
				hc.Settle()
				sendKey(hc.win, KeyEnter, ModifierNone, false)
				hc.Settle()
				if o2Calls != 1 || o1Calls != 1 || l4EscCalls != 0 {
					t.Fatalf("activation preemption test: o2=%d o1=%d l4Esc=%d, want 1/1/0", o2Calls, o1Calls, l4EscCalls)
				}
				if st := hc.win.pipeline.tree.arena.resolve(o1ID).overlayCold().dismissState; st != overlayDismissIdle {
					t.Fatalf("O1 dismissState after activation = %d, want idle", st)
				}
			})
		}
	})

	t.Run("same_host_reopen_during_dismiss_skips_new_generation", func(t *testing.T) {
		t.Parallel()
		o1HasContent := NewState(true)
		o2HasContent := NewState(false)
		extBtnRef := NewRef()
		o1Calls, o2Calls := 0, 0
		reopenO1 := false
		hideBeforeReopen := false
		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				o1Active := o1HasContent.Get(cx)
				o2Active := o2HasContent.Get(cx)
				var o1Content, o2Content func(*Cx) Element
				if o1Active {
					o1Content = func(*Cx) Element {
						return Div().Style(NewStyle().Width(80).Height(30).Build())
					}
				}
				if o2Active {
					o2Content = func(*Cx) Element {
						return Div().Style(NewStyle().Width(80).Height(30).Build())
					}
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(extBtnRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(24).Build()).OnClick(func(*Cx) {}),
					Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 50},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { o1Calls++ },
						Content:               o1Content,
					}),
					Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 100},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							o2Calls++
							if hideBeforeReopen {
								// Enqueue post-event Deactivate capturing O1's old openSeq while dispatchDepth > 0.
								hc.win.hide()
							}
							if reopenO1 {
								// Close and reopen O1 while keeping the same overlay host NodeID alive.
								o1HasContent.Set(false)
								hc.Frame()
								o1HasContent.Set(true)
								hc.Frame()
							}
						},
						Content: o2Content,
					}),
				)
			}),
		})
		hc.Settle()
		o1HostID := hc.win.pipeline.tree.overlays[0]
		o2HasContent.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)

		resequenceO2AboveO1 := func() uint64 {
			o2HasContent.Set(false)
			hc.Settle()
			o2HasContent.Set(true)
			hc.Settle()
			o1Node := hc.win.pipeline.tree.arena.resolve(o1HostID)
			if o1Node == nil || o1Node.flags&flagDead != 0 || o1Node.overlayCold() == nil || o1Node.overlayCold().openSeq == 0 {
				t.Fatalf("expected live reused O1 host %d with non-zero openSeq", o1HostID)
			}
			return o1Node.overlayCold().openSeq
		}

		// 1. Outside click path: hits ov.dismissState != overlayDismissReserved in dismissOverlaysOnPointerDown.
		reopenO1 = true
		seqBefore := resequenceO2AboveO1()
		o1Calls, o2Calls = 0, 0
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		hc.Settle()
		o1Cold := hc.win.pipeline.tree.arena.resolve(o1HostID).overlayCold()
		if o2Calls != 1 || o1Calls != 0 || o1Cold.openSeq <= seqBefore || o1Cold.dismissState != overlayDismissIdle {
			t.Fatalf("outside click same-host reopen: o2=%d o1=%d seq=%d->%d state=%d",
				o2Calls, o1Calls, seqBefore, o1Cold.openSeq, o1Cold.dismissState)
		}

		// 2. L2 activation path: hits ov.dismissState != overlayDismissReserved in dismissOverlaysForActivation.
		seqBefore = resequenceO2AboveO1()
		hc.Focus(uint64(extBtnRef.NodeID()))
		hc.Settle()
		o1Calls, o2Calls = 0, 0
		sendKey(hc.win, KeyEnter, ModifierNone, false)
		hc.Settle()
		o1Cold = hc.win.pipeline.tree.arena.resolve(o1HostID).overlayCold()
		if o2Calls != 1 || o1Calls != 0 || o1Cold.openSeq <= seqBefore || o1Cold.dismissState != overlayDismissIdle {
			t.Fatalf("activation same-host reopen: o2=%d o1=%d seq=%d->%d state=%d",
				o2Calls, o1Calls, seqBefore, o1Cold.openSeq, o1Cold.dismissState)
		}

		// 3. Deactivate path: O2 calls hide() (enqueueing O1 with old openSeq) then synchronously closes
		// and reopens O1 on the same host NodeID; draining postEvents hits ovNode.overlayCold().openSeq != openSeq.
		seqBefore = resequenceO2AboveO1()
		hideBeforeReopen = true
		o1Calls, o2Calls = 0, 0
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		hc.Settle()
		o1Cold = hc.win.pipeline.tree.arena.resolve(o1HostID).overlayCold()
		if o2Calls != 1 || o1Calls != 0 || o1Cold.openSeq <= seqBefore || o1Cold.dismissState != overlayDismissIdle {
			t.Fatalf("deactivate same-host reopen: o2=%d o1=%d seq=%d->%d state=%d",
				o2Calls, o1Calls, seqBefore, o1Cold.openSeq, o1Cold.dismissState)
		}
	})

	t.Run("live_overlay_disqualified_during_dismiss_releases_reserved_state", func(t *testing.T) {
		t.Parallel()
		o1Dismissable := NewState(true)
		o2Open := NewState(false)
		extBtnRef := NewRef()
		o1Calls, o2Calls := 0, 0
		disqualifyO1 := false
		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var e2 Element
				if o2Open.Get(cx) {
					e2 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 100},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							o2Calls++
							if disqualifyO1 {
								o1Dismissable.Set(false)
								hc.Frame()
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(30).Build())
						},
					})
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(extBtnRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(24).Build()).OnClick(func(*Cx) {}),
					Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 50},
						DismissOnOutsideClick: o1Dismissable.Get(cx),
						OnDismiss:             func(*Cx) { o1Calls++ },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(30).Build())
						},
					}),
					e2,
				)
			}),
		})
		hc.Settle()
		o1ID := hc.win.pipeline.tree.overlays[0]
		o2Open.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)

		// 1. Outside click: O2 disqualifies live O1 -> skip branch calls releaseReservedOverlay(ovNode).
		disqualifyO1 = true
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		hc.Settle()
		if o2Calls != 1 || o1Calls != 0 {
			t.Fatalf("outside disqualify: o2=%d o1=%d, want 1/0", o2Calls, o1Calls)
		}
		if st := hc.win.pipeline.tree.arena.resolve(o1ID).overlayCold().dismissState; st != overlayDismissIdle {
			t.Fatalf("O1 dismissState after outside disqualification = %d, want idle", st)
		}
		// Re-enable O1 and verify subsequent outside click fires normally.
		disqualifyO1 = false
		o1Dismissable.Set(true)
		hc.Settle()
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		hc.Settle()
		if o1Calls != 1 {
			t.Fatalf("O1 after re-enable outside click calls = %d, want 1", o1Calls)
		}

		// 2. L2 activation: O2 disqualifies live O1 -> skip branch calls releaseReservedOverlay(ovNode).
		disqualifyO1 = true
		o1Calls, o2Calls = 0, 0
		hc.Focus(uint64(extBtnRef.NodeID()))
		hc.Settle()
		sendKey(hc.win, KeyEnter, ModifierNone, false)
		hc.Settle()
		if o2Calls != 1 || o1Calls != 0 {
			t.Fatalf("activation disqualify: o2=%d o1=%d, want 1/0", o2Calls, o1Calls)
		}
		if st := hc.win.pipeline.tree.arena.resolve(o1ID).overlayCold().dismissState; st != overlayDismissIdle {
			t.Fatalf("O1 dismissState after activation disqualification = %d, want idle", st)
		}
		disqualifyO1 = false
		o1Dismissable.Set(true)
		hc.Settle()
		sendKey(hc.win, KeyEnter, ModifierNone, false)
		hc.Settle()
		if o1Calls != 1 {
			t.Fatalf("O1 after re-enable activation calls = %d, want 1", o1Calls)
		}
	})

	t.Run("panic_in_on_dismiss_leaves_zero_stale_dismiss_state_all_four_paths", func(t *testing.T) {
		t.Parallel()
		shouldPanic := true
		o1Calls, o2Calls := 0, 0
		openO2 := NewState(false)
		extBtnRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var e2 Element
				if openO2.Get(cx) {
					e2 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 100},
						DismissOnOutsideClick: true,
						DismissOnEscape:       true,
						OnDismiss: func(*Cx) {
							o2Calls++
							if shouldPanic {
								panic("overlay dismiss boom")
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(30).Build())
						},
					})
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(extBtnRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(24).Build()).OnClick(func(*Cx) {}),
					Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 50},
						DismissOnOutsideClick: true,
						DismissOnEscape:       true,
						OnDismiss:             func(*Cx) { o1Calls++ },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(30).Build())
						},
					}),
					e2,
				)
			}),
		})
		hc.Settle()
		openO2.Set(true)
		hc.Settle()
		assertAllIdle := func(phase string) {
			for _, id := range hc.win.pipeline.tree.overlays {
				if st := hc.win.pipeline.tree.arena.resolve(id).overlayCold().dismissState; st != overlayDismissIdle {
					t.Fatalf("%s: overlay %d dismissState = %d, want idle", phase, id, st)
				}
			}
		}

		// 1. Outside click panic on top overlay O2 -> O2 inFlight & O1 reserved both reset to idle.
		shouldPanic = true
		if !catchPanic(func() { sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250}) }) {
			t.Fatal("expected panic on outside click")
		}
		assertAllIdle("outside_click_panic")
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		shouldPanic = false
		o1Calls, o2Calls = 0, 0
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		if o2Calls != 1 || o1Calls != 1 {
			t.Fatalf("recovery after outside click panic: o2=%d o1=%d, want 1/1", o2Calls, o1Calls)
		}

		// 2. L2 activation panic on top overlay O2 -> both overlays reset to idle.
		hc.Focus(uint64(extBtnRef.NodeID()))
		hc.Settle()
		shouldPanic = true
		if !catchPanic(func() { sendKey(hc.win, KeyEnter, ModifierNone, false) }) {
			t.Fatal("expected panic on L2 activation")
		}
		assertAllIdle("activation_panic")
		shouldPanic = false
		o1Calls, o2Calls = 0, 0
		sendKey(hc.win, KeyEnter, ModifierNone, false)
		if o2Calls != 1 || o1Calls != 1 {
			t.Fatalf("recovery after activation panic: o2=%d o1=%d, want 1/1", o2Calls, o1Calls)
		}

		// 3. L3.5 Escape panic on top overlay O2 -> resets to idle and next Escape fires normally.
		shouldPanic = true
		if !catchPanic(func() { sendKey(hc.win, KeyEscape, ModifierNone, false) }) {
			t.Fatal("expected panic on Escape")
		}
		assertAllIdle("escape_panic")
		shouldPanic = false
		o2Calls = 0
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		if o2Calls != 1 {
			t.Fatalf("recovery after Escape panic: o2=%d, want 1", o2Calls)
		}

		// 4. Dual-overlay setActive(false) panic on top overlay O2 -> both overlays remain idle
		// and subsequent deactivate cycle delivers to both cleanly.
		shouldPanic = true
		if !catchPanic(func() { hc.win.setActive(false) }) {
			t.Fatal("expected panic on setActive(false)")
		}
		assertAllIdle("deactivate_panic")
		hc.win.flushPostEventsIfSafe()
		assertAllIdle("deactivate_panic_after_drain")
		shouldPanic = false
		hc.win.setActive(true)
		o1Calls, o2Calls = 0, 0
		hc.win.setActive(false)
		hc.Settle()
		if o2Calls != 1 || o1Calls != 1 {
			t.Fatalf("recovery after deactivate panic: o2=%d o1=%d, want 1/1", o2Calls, o1Calls)
		}
	})

	t.Run("consumed_outside_touch_up_with_implicit_chain_emits_touch_leaves", func(t *testing.T) {
		t.Parallel()
		open := NewState(false)
		bgRef := NewRef()
		bgLeaves := 0
		lostCount := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if open.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   true,
						OnDismiss:             func(*Cx) { open.Set(false) },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(40).Build())
						},
					})
				}
				return Div().Style(NewStyle().Width(400).Height(300).Build()).Children(
					Div().Ref(bgRef).Style(NewStyle().Absolute().Left(150).Top(50).Width(120).Height(80).Build()).
						OnPointer(func(cx *Cx, ev PointerEvent) bool {
							switch ev.Phase {
							case PointerDown:
								if ev.Type == PointerTouch {
									cx.CapturePointer(bgRef.NodeID(), ev.PointerID, func(*Cx) { lostCount++ })
								}
							case PointerLeave:
								bgLeaves++
							}
							return false
						}),
					ov,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		// 1. Touch down on bg establishes implicitChain + capture.
		hc.win.dispatchPointerSync(PointerEvent{
			Phase:     PointerDown,
			PointerID: 77,
			Type:      PointerTouch,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: 180, Y: 80},
			Primary:   true,
		})
		// 2. Open ConsumeOutsideClick overlay, then send a consumed outside down on the same touch pointer
		// so Primary enters consumedOutsideButtons while implicitChain remains populated.
		open.Set(true)
		hc.Frame()
		hc.win.dispatchPointerSync(PointerEvent{
			Phase:     PointerDown,
			PointerID: 77,
			Type:      PointerTouch,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: 190, Y: 85},
			Primary:   true,
		})
		// 3. Touch up releases capture and removes session -> hits handleConsumedOutsideUp enqueueTouchLeaves.
		hc.win.dispatchPointerSync(PointerEvent{
			Phase:     PointerUp,
			PointerID: 77,
			Type:      PointerTouch,
			Button:    PointerButtonPrimary,
			Buttons:   0,
			Position:  Point{X: 190, Y: 85},
			Primary:   true,
		})
		hc.Settle()
		if lostCount != 1 || bgLeaves != 1 || len(hc.win.input.pointers) != 0 {
			t.Fatalf("consumed outside touch up with implicitChain: lost=%d leaves=%d pointers=%d, want 1/1/0",
				lostCount, bgLeaves, len(hc.win.input.pointers))
		}
	})

	t.Run("escape_lifo_reentrant_does_not_bypass_inflight_top_overlay", func(t *testing.T) {
		t.Parallel()
		openO1, openO2 := NewState(false), NewState(false)
		o1Calls, o2Calls, l4EscCalls := 0, 0, 0
		var o2ID NodeID
		var observedState overlayDismissState
		app := NewApp()
		defer app.closeApp()
		escAction := NewAction("test.overlay.r3.lifo_esc", Interact)
		app.RegisterActions(escAction)
		app.On(escAction.Handle(func(*Cx) error {
			l4EscCalls++
			return nil
		}))
		_ = app.BindKeys(Keystroke{Key: KeyEscape}.Bind(escAction))

		var hc *headlessCore
		hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var e1, e2 Element
				if openO1.Get(cx) {
					e1 = Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 40},
						DismissOnEscape: true,
						OnDismiss:       func(*Cx) { o1Calls++ },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(30).Build()) },
					})
				}
				if openO2.Get(cx) {
					e2 = Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 90},
						DismissOnEscape: true,
						OnDismiss: func(*Cx) {
							o2Calls++
							o2Cold := hc.win.pipeline.tree.arena.resolve(o2ID).overlayCold()
							observedState = o2Cold.dismissState
							// Keep O2 live and synchronously reenter Escape: topEscapeOverlay must
							// stop at top O2 (inFlight) rather than bypassing it to dismiss O1 or leak to L4.
							hc.win.dispatchKeyEvent(KeyEvent{Key: KeyEscape})
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(30).Build()) },
					})
				}
				return Column(e1, e2)
			}),
		})
		openO1.Set(true)
		hc.Settle()
		openO2.Set(true)
		hc.Settle()
		o2ID = hc.win.pipeline.tree.overlays[1]
		assertNoVerifyErr(t, hc)

		sendKey(hc.win, KeyEscape, ModifierNone, false)
		hc.Settle()
		if o2Calls != 1 || o1Calls != 0 || l4EscCalls != 0 || observedState != overlayDismissInFlight {
			t.Fatalf("Escape LIFO reentry: o2=%d o1=%d l4=%d state=%d, want 1/0/0/inFlight",
				o2Calls, o1Calls, l4EscCalls, observedState)
		}
		if st := hc.win.pipeline.tree.arena.resolve(o2ID).overlayCold().dismissState; st != overlayDismissIdle {
			t.Fatalf("O2 dismissState after Escape = %d, want idle", st)
		}
	})

	t.Run("nested_key_dispatch_preserves_outer_escape_repeat_suppression", func(t *testing.T) {
		t.Parallel()
		for _, nestedKey := range []KeyName{KeyEscape, KeyTab} {
			name := "nested_escape"
			if nestedKey == KeyTab {
				name = "nested_non_escape"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				open := NewState(true)
				dismissCalls, l4EscCalls := 0, 0
				app := NewApp()
				defer app.closeApp()
				escAction := NewAction("test.overlay.r3.repeat."+name, Interact)
				app.RegisterActions(escAction)
				app.On(escAction.Handle(func(*Cx) error {
					l4EscCalls++
					return nil
				}))
				_ = app.BindKeys(Keystroke{Key: KeyEscape}.Bind(escAction))

				var hc *headlessCore
				hc = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  300,
					Height: 200,
					Root: Func(func(cx *Cx) Element {
						var ov Element
						if open.Get(cx) {
							ov = Overlay(OverlaySpec{
								Position:        &Point{X: 10, Y: 10},
								DismissOnEscape: true,
								OnDismiss: func(*Cx) {
									dismissCalls++
									// Synchronously reenter key dispatch (either non-repeat Escape with
									// top==nil && hasAny==true, or non-Escape key) before closing overlay.
									hc.win.dispatchKeyEvent(KeyEvent{Key: nestedKey})
									open.Set(false)
								},
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(60).Height(30).Build())
								},
							})
						}
						return Column(Div().Style(NewStyle().Width(60).Height(20).Build()), ov)
					}),
				})
				hc.Settle()
				assertNoVerifyErr(t, hc)

				sendKey(hc.win, KeyEscape, ModifierNone, false)
				hc.Settle()
				if dismissCalls != 1 || open.Peek() || l4EscCalls != 0 {
					t.Fatalf("after outer Escape: dismiss=%d open=%v l4=%d, want 1/false/0", dismissCalls, open.Peek(), l4EscCalls)
				}
				// Subsequent physical Repeat Escape must still be suppressed by L3.5 (never leak to L4).
				sendKey(hc.win, KeyEscape, ModifierNone, true)
				if l4EscCalls != 0 {
					t.Fatalf("Escape Repeat leaked to L4 after nested %v dispatch: l4=%d", nestedKey, l4EscCalls)
				}
				// Next independent non-repeat Escape clears suppression (activeActionEpoch == 0) and reaches L4.
				sendKey(hc.win, KeyEscape, ModifierNone, false)
				if l4EscCalls != 1 {
					t.Fatalf("fresh non-repeat Escape should reach L4, got %d", l4EscCalls)
				}
			})
		}
	})
}

func TestOverlayDismissOnHiddenContract(t *testing.T) {
	t.Parallel()

	t.Run("missingOnDismiss_passThrough_ancestor_hidden_and_overflow_collapse", func(t *testing.T) {
		t.Parallel()
		// missingOnDismissMask bit 3 rejects DismissOnHidden without OnDismiss.
		if mask := (overlaySnapshot{dismissOnHidden: true}).missingOnDismissMask(); mask != 1<<3 {
			t.Fatalf("missingOnDismissMask = %#x, want %#x", mask, uint64(1<<3))
		}
		if _, err := validateOverlaySpec(overlaySnapshot{dismissOnHidden: true}); !errors.Is(err, errOverlayMissingOnDismiss) {
			t.Fatalf("DismissOnHidden without OnDismiss err = %v, want errOverlayMissingOnDismiss", err)
		}
		// PassThrough + DismissOnHidden + OnDismiss != nil is allowed.
		if _, err := validateOverlaySpec(overlaySnapshot{
			passThrough:     true,
			dismissOnHidden: true,
			onDismiss:       func(*Cx) {},
		}); err != nil {
			t.Fatalf("PassThrough + DismissOnHidden + OnDismiss must validate, got %v", err)
		}

		// Ancestor hide -> DismissOnHidden fires once (with ADR-108 phaseDraining state write driving next frame).
		hostHidden := NewState(false)
		open := NewState(true)
		dismissCount := 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var content func(*Cx) Element
				if open.Get(cx) {
					content = func(*Cx) Element { return Div().ID("pop").Style(NewStyle().Width(50).Height(30).Build()) }
				}
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 40, Y: 20},
						PassThrough:     true,
						DismissOnHidden: true,
						OnDismiss: func(*Cx) {
							dismissCount++
							open.Set(false) // ADR-108 phaseDraining state write allowed
						},
						Content: content,
					}),
				).Style(NewStyle().Width(100).Height(40).Hidden(hostHidden.Get(cx)).Build())
			}),
		})
		defer hc.Close()

		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("initial active overlays = %d, want 1", len(hc.win.pipeline.tree.overlays))
		}
		hostHidden.Set(true)
		hc.Settle()
		if dismissCount != 1 || open.Peek() {
			t.Fatalf("ancestor hide DismissOnHidden: count=%d open=%v, want 1/false", dismissCount, open.Peek())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after ancestor hide failed: %v", err)
		}

		// Re-show + re-open + interactive outside click + hide -> fires strictly once (ticket prevents double dismiss).
		open2 := NewState(true)
		hidden2 := NewState(false)
		dismiss2 := 0
		hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var content func(*Cx) Element
				if open2.Get(cx) {
					content = func(*Cx) Element { return Div().ID("pop2").Style(NewStyle().Width(40).Height(30).Build()) }
				}
				return Div(
					Overlay(OverlaySpec{
						Position:              &Point{X: 100, Y: 60},
						DismissOnOutsideClick: true,
						DismissOnHidden:       true,
						OnDismiss:             func(*Cx) { dismiss2++ },
						Content:               content,
					}),
				).Style(NewStyle().Width(80).Height(40).Hidden(hidden2.Get(cx)).Build())
			}),
		})
		defer hc2.Close()

		// Interactive outside click claims ticket -> next frame hide must NOT fire OnDismiss a second time!
		sendMouseDown(hc2.win, PointerButtonPrimary, Point{X: 5, Y: 5})
		if dismiss2 != 1 {
			t.Fatalf("outside click dismiss2 = %d, want 1", dismiss2)
		}
		hidden2.Set(true)
		hc2.Settle()
		if dismiss2 != 1 {
			t.Fatalf("hide after interactive dismiss double-fired: dismiss2=%d, want 1", dismiss2)
		}
		// Re-open (Content=nil -> non-nil) allocates a fresh ticket -> subsequent hide fires once again.
		open2.Set(false)
		hidden2.Set(false)
		hc2.Settle()
		open2.Set(true)
		hc2.Settle()
		hidden2.Set(true)
		hc2.Settle()
		if dismiss2 != 2 {
			t.Fatalf("re-open fresh ticket hide dismiss2 = %d, want 2", dismiss2)
		}
		if err := hc2.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after re-open ticket failed: %v", err)
		}

		// OverflowRow collapse triggers DismissOnHidden via flagCollapsed -> flagHidden.
		ovRowWidth := NewState(float32(200))
		ovRowDismiss := 0
		hcRow := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  220,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				return OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{Child: Div().Style(NewStyle().Width(90).Height(30).Build())},
						{Child: Div(
							Overlay(OverlaySpec{
								Position:        &Point{X: 20, Y: 50},
								DismissOnHidden: true,
								OnDismiss:       func(*Cx) { ovRowDismiss++ },
								Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
							}),
						).Style(NewStyle().Width(90).Height(30).Build())},
					},
				}).Style(NewStyle().Width(ovRowWidth.Get(cx)).Height(40).Build())
			}),
		})
		defer hcRow.Close()
		ovRowWidth.Set(100)
		hcRow.Settle()
		if ovRowDismiss != 1 {
			t.Fatalf("OverflowRow collapse DismissOnHidden = %d, want 1", ovRowDismiss)
		}
	})

	t.Run("nested_tickets_parent_true_false_reshow_content_nil_and_unmount", func(t *testing.T) {
		t.Parallel()
		for _, parentDismiss := range []bool{true, false} {
			t.Run(map[bool]string{true: "parent_true", false: "parent_false"}[parentDismiss], func(t *testing.T) {
				t.Parallel()
				parentHidden := NewState(false)
				parentHits := 0
				childHits := 0

				hc := newTestHeadless(t, corebridge.HeadlessConfig{
					Width:                240,
					Height:               180,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
					Root: Func(func(cx *Cx) Element {
						return Div(
							Overlay(OverlaySpec{
								Position:        &Point{X: 20, Y: 20},
								DismissOnHidden: parentDismiss,
								OnDismiss:       func(*Cx) { parentHits++ },
								Content: func(*Cx) Element {
									return Div(
										Overlay(OverlaySpec{
											Position:        &Point{X: 80, Y: 40},
											DismissOnHidden: true,
											OnDismiss:       func(*Cx) { childHits++ },
											Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
										}),
									).Style(NewStyle().Width(50).Height(40).Build())
								},
							}),
						).Style(NewStyle().Width(100).Height(40).Hidden(parentHidden.Get(cx)).Build())
					}),
				})
				defer hc.Close()

				// Suppress post-event draining (simulating re-show before pending hidden dismiss drains).
				hc.win.input.dispatchDepth++
				parentHidden.Set(true)
				hc.Frame()
				// Re-show before draining: handleOverlayHiddenOrEmpty unconditionally invalidates nestedHiddenTickets
				// BEFORE early-returning on parent frozen state!
				parentHidden.Set(false)
				hc.Frame()
				hc.win.input.dispatchDepth--
				hc.Settle()

				wantParent := 0
				if parentDismiss {
					wantParent = 1
				}
				if childHits != 0 || parentHits != wantParent {
					t.Fatalf("parentDismiss=%v re-show before drain: parentHits=%d(want %d) childHits=%d(want 0)",
						parentDismiss, parentHits, wantParent, childHits)
				}
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("parentDismiss=%v VerifyIncremental failed: %v", parentDismiss, err)
				}
			})
		}

		// Same-batch hide with both parent and child DismissOnHidden=true (no re-show):
		// drains child (higher openSeq) before parent.
		pHide := NewState(false)
		var order []string
		hcOrder := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  240,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { order = append(order, "parent") },
						Content: func(*Cx) Element {
							return Div(
								Overlay(OverlaySpec{
									Position:        &Point{X: 70, Y: 30},
									DismissOnHidden: true,
									OnDismiss:       func(*Cx) { order = append(order, "child") },
									Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
								}),
							).Style(NewStyle().Width(50).Height(40).Build())
						},
					}),
				).Style(NewStyle().Width(100).Height(40).Hidden(pHide.Get(cx)).Build())
			}),
		})
		defer hcOrder.Close()
		pHide.Set(true)
		hcOrder.Settle()
		if !slices.Equal(order, []string{"child", "parent"}) {
			t.Fatalf("nested DismissOnHidden order = %v, want [child parent]", order)
		}

		// hide -> Content=nil and hide -> unmount before drain invalidate tickets (0 OnDismiss).
		hide2 := NewState(false)
		open2 := NewState(true)
		mount2 := NewState(true)
		hits2 := 0
		hcInv := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				if !mount2.Get(cx) {
					return Div()
				}
				var content func(*Cx) Element
				if open2.Get(cx) {
					content = func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) }
				}
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { hits2++ },
						Content:         content,
					}),
				).Style(NewStyle().Width(80).Height(40).Hidden(hide2.Get(cx)).Build())
			}),
		})
		defer hcInv.Close()
		hcInv.win.input.dispatchDepth++
		hide2.Set(true)
		hcInv.Frame()
		open2.Set(false)
		hcInv.Frame()
		hcInv.win.input.dispatchDepth--
		hcInv.Settle()
		if hits2 != 0 {
			t.Fatalf("hide->Content=nil before drain fired OnDismiss: %d", hits2)
		}
		// Re-open, hide then unmount before drain -> markNodeDead invalidates ticket.
		hide2.Set(false)
		open2.Set(true)
		hcInv.Settle()
		hcInv.win.input.dispatchDepth++
		hide2.Set(true)
		hcInv.Frame()
		mount2.Set(false)
		hcInv.Frame()
		hcInv.win.input.dispatchDepth--
		hcInv.Settle()
		if hits2 != 0 {
			t.Fatalf("hide->unmount before drain fired OnDismiss: %d", hits2)
		}

		// P2-4: hide parent overlay with captured nested child overlay, then unmount owner before drain ->
		// markNodeDead must call invalidateDismissTickets() marking the nested ticket Invalidated and 0 child OnDismiss.
		hideOwner := NewState(false)
		mountOwner := NewState(true)
		nestedChildHits := 0
		hcOwnerDead := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  220,
			Height: 160,
			Root: Func(func(cx *Cx) Element {
				if !mountOwner.Get(cx) {
					return Div()
				}
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: false,
						Content: func(*Cx) Element {
							return Div(
								Overlay(OverlaySpec{
									Position:        &Point{X: 30, Y: 30},
									DismissOnHidden: true,
									OnDismiss:       func(*Cx) { nestedChildHits++ },
									Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
								}),
							).Style(NewStyle().Width(60).Height(50).Build())
						},
					}),
				).Style(NewStyle().Width(100).Height(60).Hidden(hideOwner.Get(cx)).Build())
			}),
		})
		defer hcOwnerDead.Close()
		ownerTree := hcOwnerDead.win.pipeline.tree
		ownerOvID := ownerTree.overlays[0]
		ownerOv := ownerTree.arena.resolve(ownerOvID).overlayCold()
		hcOwnerDead.win.input.dispatchDepth++
		hideOwner.Set(true)
		hcOwnerDead.Frame()
		if len(ownerOv.nestedHiddenTickets) != 1 || ownerOv.nestedHiddenTickets[0].state != dismissTicketOpen {
			t.Fatalf("expected 1 open nestedHiddenTicket on owner, got %+v", ownerOv.nestedHiddenTickets)
		}
		capturedNestedTk := ownerOv.nestedHiddenTickets[0]
		mountOwner.Set(false)
		hcOwnerDead.Frame()
		if capturedNestedTk.state != dismissTicketInvalidated {
			t.Fatalf("markNodeDead did not invalidate captured nested ticket: state=%v", capturedNestedTk.state)
		}
		hcOwnerDead.win.input.dispatchDepth--
		hcOwnerDead.Settle()
		if nestedChildHits != 0 {
			t.Fatalf("unmounted owner fired nested child OnDismiss: %d", nestedChildHits)
		}
	})

	t.Run("live_snapshot_onDismiss_and_nil_callback_revive_visible_overlay", func(t *testing.T) {
		t.Parallel()
		// 1. Live deferred drain snapshots v1 at enqueue: mutating v1->v2 before drain still invokes v1.
		hidden := NewState(false)
		useV2 := NewState(false)
		v1Hits, v2Hits := 0, 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				cb := func(*Cx) { v1Hits++ }
				if useV2.Get(cx) {
					cb = func(*Cx) { v2Hits++ }
				}
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       cb,
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					}),
				).Style(NewStyle().Width(80).Height(40).Hidden(hidden.Get(cx)).Build())
			}),
		})
		defer hc.Close()
		hc.win.input.dispatchDepth++
		hidden.Set(true)
		hc.Frame() // enqueues live snapshot v1
		useV2.Set(true)
		hc.Frame() // swaps spec.onDismiss to v2 while still queued
		hc.win.input.dispatchDepth--
		hc.Settle()
		if v1Hits != 1 || v2Hits != 0 {
			t.Fatalf("live snapshot v1->v2 mismatch: v1=%d v2=%d, want 1/0", v1Hits, v2Hits)
		}

		// 1b. P2-5: Live Queued v1 -> nil (with DismissOnHidden=false) deferred drain still invokes snapshotted v1.
		hidNil := NewState(false)
		clearCB := NewState(false)
		v1NilHits := 0
		hcV1Nil := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				spec := OverlaySpec{
					Position:        &Point{X: 10, Y: 10},
					DismissOnHidden: true,
					OnDismiss:       func(*Cx) { v1NilHits++ },
					Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
				}
				if clearCB.Get(cx) {
					spec.DismissOnHidden = false
					spec.OnDismiss = nil
				}
				return Div(Overlay(spec)).Style(NewStyle().Width(80).Height(40).Hidden(hidNil.Get(cx)).Build())
			}),
		})
		defer hcV1Nil.Close()
		hcV1Nil.win.input.dispatchDepth++
		hidNil.Set(true)
		hcV1Nil.Frame() // live entry queued with snapshotted v1
		clearCB.Set(true)
		hcV1Nil.Frame() // clears spec.onDismiss -> nil & dismissOnHidden -> false while queued
		hcV1Nil.win.input.dispatchDepth--
		hcV1Nil.Settle()
		if v1NilHits != 1 {
			t.Fatalf("live Queued v1->nil deferred drain mismatch: v1NilHits=%d, want 1", v1NilHits)
		}

		// 2. Codex P1-1 regression: same-frame hide -> visible restore (frozen in Pending) while changing
		// spec to DismissOnHidden=false, OnDismiss=nil must consume ticket, fire 0 callbacks, and call
		// reviveHiddenDismissedOverlayIfVisible so overlay re-enters tree.overlays on the next frame!
		hcRev := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Div(
				Overlay(OverlaySpec{
					Position:        &Point{X: 10, Y: 10},
					DismissOnHidden: true,
					OnDismiss:       func(*Cx) { t.Error("nil-cleared onDismiss must not be called") },
					Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
				}),
			).Style(NewStyle().Width(80).Height(40).Build()),
		})
		defer hcRev.Close()
		tree := hcRev.win.pipeline.tree
		ovID := tree.overlays[0]
		ovNode := tree.arena.resolve(ovID)
		ov := ovNode.overlayCold()
		// White-box simulate same-frame transition: hid -> frozen in hiddenDismissPending, then restored visible
		// with spec mutated to DismissOnHidden=false, OnDismiss=nil before enqueueOverlayHiddenDismissEvents.
		ov.beginHiddenDismiss(snapshotOverlayPriorityKey(nil, tree, ovNode, ov))
		hcRev.win.pipeline.deactivateOverlay(ovNode, overlayInactive, nil, nil)
		ovNode.flags &^= flagHidden
		ov.spec.dismissOnHidden = false
		ov.spec.onDismiss = nil
		st := presentRestartState{deactivatedOverlays: []NodeID{ovID}}
		hcRev.win.pipeline.enqueueOverlayHiddenDismissEvents(&st, true)
		if ov.hiddenDismiss != hiddenDismissIdle || ov.dismissTicket.state != dismissTicketHiddenClaimed {
			t.Fatalf("nil onDismiss path did not consume ticket/reset phase: phase=%v ticket=%v", ov.hiddenDismiss, ov.dismissTicket.state)
		}
		if ov.ovDirty&ovDirtySpec == 0 {
			t.Fatal("nil onDismiss visible overlay did not mark ovDirtySpec via reviveHiddenDismissedOverlayIfVisible")
		}
		hcRev.Settle()
		if len(tree.overlays) != 1 || tree.overlays[0] != ovID {
			t.Fatalf("revived visible overlay failed to re-enter tree.overlays: %v", tree.overlays)
		}

		// 2b. Unwind path (allowWake=false) with onDismiss==nil marks ovDirtySpec without calling host wake.
		ov.beginHiddenDismiss(snapshotOverlayPriorityKey(nil, tree, ovNode, ov))
		hcRev.win.pipeline.deactivateOverlay(ovNode, overlayInactive, nil, nil)
		ovNode.flags &^= flagHidden
		ov.spec.dismissOnHidden = false
		ov.spec.onDismiss = nil
		ov.ovDirty = 0
		ov.dismissTicket = &overlayDismissTicket{state: dismissTicketOpen}
		stUnwind := presentRestartState{deactivatedOverlays: []NodeID{ovID}}
		hcRev.win.pipeline.enqueueOverlayHiddenDismissEvents(&stUnwind, false)
		if ov.hiddenDismiss != hiddenDismissIdle || ov.dismissTicket.state != dismissTicketHiddenClaimed || ov.ovDirty&ovDirtySpec == 0 {
			t.Fatalf("unwind nil-onDismiss revive failed: phase=%v ticket=%v dirty=%#x", ov.hiddenDismiss, ov.dismissTicket.state, ov.ovDirty)
		}
		hcRev.Settle()
		if len(tree.overlays) != 1 || tree.overlays[0] != ovID {
			t.Fatalf("unwind-revived visible overlay failed to re-enter tree.overlays: %v", tree.overlays)
		}
	})

	t.Run("four_key_priority_phaseDraining_panic_cross_frame_order_and_dead_app_guards", func(t *testing.T) {
		t.Parallel()
		// White-box declIdx tie-breaker when modalRank, attached, and openSeq match.
		if !overlayPriorityKeyHigher(
			overlayPriorityKey{modalRank: 0, attached: false, openSeq: 5, declIdx: 2},
			overlayPriorityKey{modalRank: 0, attached: false, openSeq: 5, declIdx: 1},
		) || overlayPriorityKeyHigher(
			overlayPriorityKey{modalRank: 0, attached: false, openSeq: 5, declIdx: 1},
			overlayPriorityKey{modalRank: 0, attached: false, openSeq: 5, declIdx: 2},
		) {
			t.Fatal("overlayPriorityKeyHigher declIdx tie-breaker failed")
		}

		// 1. 4-key strict weak ordering: modal(rank=1, seq=10) + attached child + non-modal(rank=0, seq=11).
		hideAll := NewState(false)
		openNonModalLate := NewState(false)
		var order []string
		hcPri := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				var lateContent func(*Cx) Element
				if openNonModalLate.Get(cx) {
					lateContent = func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) }
				}
				return Div(
					Overlay(OverlaySpec{
						Modal:           true,
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { order = append(order, "modal") },
						Content: func(*Cx) Element {
							return Div(
								Overlay(OverlaySpec{
									Position:        &Point{X: 80, Y: 40},
									DismissOnHidden: true,
									OnDismiss:       func(*Cx) { order = append(order, "attached") },
									Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
								}),
							).Style(NewStyle().Width(60).Height(50).Build())
						},
					}),
					Overlay(OverlaySpec{
						Position:        &Point{X: 140, Y: 20},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { order = append(order, "late-nonmodal") },
						Content:         lateContent,
					}),
				).Style(NewStyle().Width(100).Height(40).Hidden(hideAll.Get(cx)).Build())
			}),
		})
		defer hcPri.Close()
		// Open late-nonmodal on a later frame so its openSeq > modal.openSeq, yet modalRank(1) + attached wins!
		openNonModalLate.Set(true)
		hcPri.Frame()
		hideAll.Set(true)
		hcPri.Settle()
		if !slices.Equal(order, []string{"attached", "modal", "late-nonmodal"}) {
			t.Fatalf("4-key priority order = %v, want [attached modal late-nonmodal]", order)
		}

		// 1b. P2-5: Same-frame hide of two sibling overlays preserves non-drifting declIdx via
		// overlayScratch.prevOverlays (0 and 1, not both 0) and drains in declIdx desc when
		// (modalRank, attached, openSeq) match.
		hideSib := NewState(false)
		var sibOrder []string
		hcSib := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  220,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { sibOrder = append(sibOrder, "A") },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
					Overlay(OverlaySpec{
						Position:        &Point{X: 60, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { sibOrder = append(sibOrder, "B") },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
				).Style(NewStyle().Width(100).Height(40).Hidden(hideSib.Get(cx)).Build())
			}),
		})
		defer hcSib.Close()
		sibTree := hcSib.win.pipeline.tree
		ovAID, ovBID := sibTree.overlays[0], sibTree.overlays[1]
		hcSib.win.input.dispatchDepth++
		hideSib.Set(true)
		hcSib.Frame()
		ovA := sibTree.arena.resolve(ovAID).overlayCold()
		ovB := sibTree.arena.resolve(ovBID).overlayCold()
		if ovA.hiddenDismissKey.declIdx != 0 || ovB.hiddenDismissKey.declIdx != 1 {
			t.Fatalf("prevOverlays drifted same-frame declIdx: A=%d B=%d, want 0/1",
				ovA.hiddenDismissKey.declIdx, ovB.hiddenDismissKey.declIdx)
		}
		// Align openSeq on queued entries to isolate the 4th key (declIdx desc) under real drain.
		for i := range hcSib.win.pipeline.lifecycle.pendingHiddenDismissals {
			hcSib.win.pipeline.lifecycle.pendingHiddenDismissals[i].priority.openSeq = 42
		}
		hcSib.win.input.dispatchDepth--
		hcSib.Settle()
		if !slices.Equal(sibOrder, []string{"B", "A"}) {
			t.Fatalf("equal-(modalRank,attached,openSeq) declIdx drain order = %v, want [B A]", sibOrder)
		}

		// 1c. R8 P2-1: Same-frame needMainRestart after an earlier sibling overlay deactivates in pass 1
		// must preserve frame-start prevOverlays in presentRestartState so later sibling keeps declIdx=2.
		hideRest := NewState(false)
		crashMid := NewState(false)
		var restOrder []string
		hcRest := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				return Column(
					Div(
						Overlay(OverlaySpec{
							Position:        &Point{X: 10, Y: 10},
							DismissOnHidden: true,
							OnDismiss:       func(*Cx) { restOrder = append(restOrder, "A") },
							Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
						}),
					).Style(NewStyle().Width(60).Height(20).Hidden(hideRest.Get(cx)).Build()),
					ErrorBoundary(
						func(*Cx) Element {
							return Overlay(OverlaySpec{
								Position: &Point{X: 60, Y: 10},
								Content: func(ocx *Cx) Element {
									if crashMid.Get(ocx) {
										panic("r8-p2-1-restart-boom")
									}
									return Div().Style(NewStyle().Width(30).Height(20).Build())
								},
							})
						},
						func(error, func()) Element {
							return Div().ID("r8-p2-1-fb").Style(NewStyle().Width(30).Height(20).Build())
						},
					),
					Div(
						Overlay(OverlaySpec{
							Position:        &Point{X: 110, Y: 10},
							DismissOnHidden: true,
							OnDismiss:       func(*Cx) { restOrder = append(restOrder, "B") },
							Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
						}),
					).Style(NewStyle().Width(60).Height(20).Hidden(hideRest.Get(cx)).Build()),
				)
			}),
		})
		defer hcRest.Close()
		restTree := hcRest.win.pipeline.tree
		if len(restTree.overlays) != 3 {
			t.Fatalf("expected 3 initial overlays, got %d", len(restTree.overlays))
		}
		rOvAID, rOvBID := restTree.overlays[0], restTree.overlays[2]
		hcRest.win.input.dispatchDepth++
		hideRest.Set(true)
		crashMid.Set(true)
		hcRest.Frame()
		if _, err := hcRest.Inspect("r8-p2-1-fb"); err != nil {
			t.Fatalf("expected middle ErrorBoundary fallback mounted after needMainRestart: %v", err)
		}
		rOvA := restTree.arena.resolve(rOvAID).overlayCold()
		rOvB := restTree.arena.resolve(rOvBID).overlayCold()
		if rOvA.hiddenDismissKey.declIdx != 0 || rOvB.hiddenDismissKey.declIdx != 2 {
			t.Fatalf("same-frame needMainRestart drifted declIdx: A=%d B=%d, want 0/2",
				rOvA.hiddenDismissKey.declIdx, rOvB.hiddenDismissKey.declIdx)
		}
		for i := range hcRest.win.pipeline.lifecycle.pendingHiddenDismissals {
			hcRest.win.pipeline.lifecycle.pendingHiddenDismissals[i].priority.openSeq = 99
		}
		hcRest.win.input.dispatchDepth--
		hcRest.Settle()
		if !slices.Equal(restOrder, []string{"B", "A"}) {
			t.Fatalf("same-frame needMainRestart declIdx drain order = %v, want [B A]", restOrder)
		}

		// 2. ADR-108 phaseDraining contract: calling hc.Frame() synchronously inside DismissOnHidden OnDismiss
		// panics with lifecyclePhaseError, and defer re-enqueues remaining entries so second overlay still dismisses.
		hidePanic := NewState(false)
		secondRan := false
		var caughtPanic any
		var hcPanic *headlessCore
		hcPanic = newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  220,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { secondRan = true },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
					Overlay(OverlaySpec{
						Position:        &Point{X: 60, Y: 10},
						DismissOnHidden: true,
						OnDismiss: func(*Cx) {
							// Synchronous re-entrant Frame() during phaseDraining must Fail-Fast panic.
							hcPanic.Frame()
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
				).Style(NewStyle().Width(100).Height(40).Hidden(hidePanic.Get(cx)).Build())
			}),
		})
		defer hcPanic.Close()
		hidePanic.Set(true)
		caughtPanic = callRecover(func() { hcPanic.Frame() })
		lpe, ok := caughtPanic.(lifecyclePhaseError)
		if !ok || lpe.phase != phaseDraining.String() {
			t.Fatalf("re-entrant Frame() inside DismissOnHidden panic = %#v, want lifecyclePhaseError{phase:Draining}", caughtPanic)
		}
		// Remaining entry was re-enqueued by defer and runs cleanly on next settle.
		hcPanic.Settle()
		if !secondRan {
			t.Fatal("remaining hidden-dismiss entry was not re-enqueued after panic")
		}

		// 3. Cross-frame order & frameGen isolation:
		// While draining is suppressed, Frame 1 hides A, Frame 2 places C (onPlaced) and hides B ->
		// on release, C.onPlaced runs BEFORE B.OnDismiss and A.OnDismiss (B before A by priority).
		hideA := NewState(false)
		hideB := NewState(false)
		showC := NewState(false)
		var crossLog []string
		hcCross := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				var cContent func(*Cx) Element
				if showC.Get(cx) {
					cContent = func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) }
				}
				return Column(
					Div(Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { crossLog = append(crossLog, "A.dismiss") },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					})).Style(NewStyle().Width(40).Height(20).Hidden(hideA.Get(cx)).Build()),
					Div(Overlay(OverlaySpec{
						Position:        &Point{X: 60, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { crossLog = append(crossLog, "B.dismiss") },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					})).Style(NewStyle().Width(40).Height(20).Hidden(hideB.Get(cx)).Build()),
					Overlay(OverlaySpec{
						Position: &Point{X: 110, Y: 10},
						OnPlaced: func(*Cx, PlacedOverlay) { crossLog = append(crossLog, "C.placed") },
						Content:  cContent,
					}),
				)
			}),
		})
		defer hcCross.Close()

		hcCross.win.input.dispatchDepth++
		hideA.Set(true)
		hcCross.Frame() // Frame 1 hides A (gen=1)
		showC.Set(true)
		hideB.Set(true)
		hcCross.Frame() // Frame 2 places C + hides B (gen=2)
		hcCross.win.input.dispatchDepth--
		hcCross.Settle()
		if !slices.Equal(crossLog, []string{"C.placed", "B.dismiss", "A.dismiss"}) {
			t.Fatalf("cross-frame event order = %v, want [C.placed B.dismiss A.dismiss]", crossLog)
		}

		// White-box frameGen > targetGen isolation (syncing l.hiddenDismissFrameGen = 3 to preserve invariant).
		pipe := hcCross.win.pipeline
		l := &pipe.lifecycle
		futureRan := false
		futureTicket := &overlayDismissTicket{state: dismissTicketOpen}
		l.hiddenDismissFrameGen = 2
		l.pendingHiddenDismissals = []pendingHiddenDismiss{
			{
				frameGen: 2,
				priority: overlayPriorityKey{openSeq: 1},
				ticket:   &overlayDismissTicket{state: dismissTicketOpen},
				isLive:   false,
				onDismiss: func(*Cx) {
					// Inject future frameGen=3 entry while preserving entry.frameGen <= l.hiddenDismissFrameGen.
					l.hiddenDismissFrameGen = 3
					l.pendingHiddenDismissals = append(l.pendingHiddenDismissals, pendingHiddenDismiss{
						frameGen:  3,
						priority:  overlayPriorityKey{modalRank: 9, openSeq: 999},
						ticket:    futureTicket,
						isLive:    false,
						onDismiss: func(*Cx) { futureRan = true },
					})
				},
			},
		}
		pipe.drainPendingHiddenDismissals(2)
		if futureRan || len(l.pendingHiddenDismissals) != 1 {
			t.Fatalf("drain(2) ran future frameGen=3 entry: futureRan=%v rem=%d", futureRan, len(l.pendingHiddenDismissals))
		}
		pipe.drainPendingHiddenDismissals(3)
		if !futureRan || len(l.pendingHiddenDismissals) != 0 {
			t.Fatalf("drain(3) did not consume future entry: futureRan=%v rem=%d", futureRan, len(l.pendingHiddenDismissals))
		}

		// 4. High-priority callback closing window clears remaining pendingHiddenDismissals.
		hideClose := NewState(false)
		secondAfterClose := false
		var hcClose *headlessCore
		hcClose = newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { secondAfterClose = true },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
					Overlay(OverlaySpec{
						Position:        &Point{X: 60, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { hcClose.Close() },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
				).Style(NewStyle().Width(100).Height(40).Hidden(hideClose.Get(cx)).Build())
			}),
		})
		hideClose.Set(true)
		hcClose.Frame()
		if secondAfterClose || hcClose.win.pipeline.lifecycle.pendingHiddenDismissals != nil {
			t.Fatalf("closing window inside OnDismiss leaked queue: second=%v len=%d", secondAfterClose, len(hcClose.win.pipeline.lifecycle.pendingHiddenDismissals))
		}

		// 5. Windowed dead App + windowless live/dead App + nil guards + white-box compareNodeOverlay tamper.
		deadWinApp := NewApp()
		hcDeadWin := newTestHeadless(t, corebridge.HeadlessConfig{App: deadWinApp, Width: 80, Height: 80, Root: Div()})
		deadWinApp.postMu.Lock()
		deadWinApp.lifeState = appClosed
		deadWinApp.postMu.Unlock()
		deadWinCalled := false
		hcDeadWin.win.pipeline.runPendingHiddenDismiss(pendingHiddenDismiss{
			ticket:    &overlayDismissTicket{state: dismissTicketOpen},
			onDismiss: func(*Cx) { deadWinCalled = true },
		})
		if deadWinCalled {
			t.Fatal("windowed dead App must early-return in runPendingHiddenDismiss")
		}
		deadWinApp.postMu.Lock()
		deadWinApp.lifeState = appAlive
		deadWinApp.postMu.Unlock()
		hcDeadWin.Close()
		deadWinApp.closeApp()

		// Windowless live and dead App paths.
		wlApp := NewApp()
		wlTree := newTreeStore(wlApp)
		wlPipe := newFramePipeline(wlTree, nil)
		wlHide := NewState(false)
		wlCalled := 0
		wlRoot := Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:        &Point{X: 10, Y: 10},
					DismissOnHidden: true,
					OnDismiss:       func(*Cx) { wlCalled++ },
					Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
				}),
			).Style(NewStyle().Width(80).Height(40).Hidden(wlHide.Get(cx)).Build())
		})
		wlPipe.runSyncFrame(wlRoot, 160, 120, 1)
		wlHide.Set(true)
		wlPipe.runSyncFrame(wlRoot, 160, 120, 1)
		if wlCalled != 1 {
			t.Fatalf("windowless live DismissOnHidden called = %d, want 1", wlCalled)
		}
		// Windowless detached nested dismiss + dead App early return + nil guards.
		wlDetachedCalled := 0
		wlPipe.runPendingHiddenDismiss(pendingHiddenDismiss{
			ticket:    &overlayDismissTicket{state: dismissTicketOpen},
			isLive:    false,
			onDismiss: func(*Cx) { wlDetachedCalled++ },
			theme:     LightTheme(),
			layoutDir: LayoutDirectionRightToLeft,
		})
		if wlDetachedCalled != 1 {
			t.Fatalf("windowless detached dismiss called = %d, want 1", wlDetachedCalled)
		}
		wlPipe.invokeWindowlessOverlayDismiss(nil, nil, nil, 0)
		var nilPipe *framePipeline
		nilPipe.invokeWindowlessOverlayDismiss(nil, func(*Cx) {}, nil, 0)
		(&inputRouter{}).invokeDetachedOverlayDismiss(nil, nil, nil, 0)
		wlApp.closeApp()
		wlDeadCalled := false
		wlPipe.invokeWindowlessOverlayDismiss(nil, func(*Cx) { wlDeadCalled = true }, nil, 0)
		if wlDeadCalled {
			t.Fatal("windowless dead App must early-return in invokeWindowlessOverlayDismiss")
		}

		// White-box compareNodeOverlay tamper on hiddenDismiss & hiddenDismissKey.
		mn := &RenderNode{kind: kindOverlay, cold: &nodeCold{overlay: &overlayCold{hiddenDismiss: hiddenDismissPending, hiddenDismissKey: overlayPriorityKey{openSeq: 5}}}}
		rn := &RenderNode{kind: kindOverlay, cold: &nodeCold{overlay: &overlayCold{hiddenDismiss: hiddenDismissIdle}}}
		if err := compareNodeOverlay("/ov", wlTree, wlTree, mn, rn, nil, nil, nil, false); err == nil {
			t.Fatal("compareNodeOverlay must detect hiddenDismiss mismatch")
		}
		rn.cold.overlay.hiddenDismiss = hiddenDismissPending
		if err := compareNodeOverlay("/ov", wlTree, wlTree, mn, rn, nil, nil, nil, false); err == nil {
			t.Fatal("compareNodeOverlay must detect hiddenDismissKey mismatch")
		}
		// R8 P2-2: White-box compareNodeOverlay tamper on dismissTicket nil-ness and state.
		rn.cold.overlay.hiddenDismissKey = mn.cold.overlay.hiddenDismissKey
		mn.cold.overlay.dismissTicket = &overlayDismissTicket{state: dismissTicketOpen}
		if err := compareNodeOverlay("/ov", wlTree, wlTree, mn, rn, nil, nil, nil, false); err == nil {
			t.Fatal("compareNodeOverlay must detect dismissTicket nil vs non-nil mismatch")
		}
		rn.cold.overlay.dismissTicket = &overlayDismissTicket{state: dismissTicketHiddenClaimed}
		if err := compareNodeOverlay("/ov", wlTree, wlTree, mn, rn, nil, nil, nil, false); err == nil {
			t.Fatal("compareNodeOverlay must detect dismissTicket.state mismatch")
		}
		rn.cold.overlay.dismissTicket.state = dismissTicketOpen
		if err := compareNodeOverlay("/ov", wlTree, wlTree, mn, rn, nil, nil, nil, false); err != nil {
			t.Fatalf("compareNodeOverlay rejected matching dismissTicket: %v", err)
		}

		// R8 P2-4: Window close paths (headless hc.Close and bridge closeWindowResourcesCollectPanic)
		// must clear pendingHiddenDismissals so queued closures/tickets are not retained.
		hideDrop := NewState(false)
		hcDrop := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  120,
			Height: 80,
			Root: Func(func(cx *Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) {},
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(20).Height(20).Build()) },
					}),
				).Style(NewStyle().Width(40).Height(20).Hidden(hideDrop.Get(cx)).Build())
			}),
		})
		hcDrop.win.input.dispatchDepth++
		hideDrop.Set(true)
		hcDrop.Frame()
		hcDrop.win.input.dispatchDepth--
		if len(hcDrop.win.pipeline.lifecycle.pendingHiddenDismissals) != 1 {
			t.Fatalf("expected 1 queued pendingHiddenDismiss before hc.Close, got %d", len(hcDrop.win.pipeline.lifecycle.pendingHiddenDismissals))
		}
		hcDrop.Close()
		if hcDrop.win.pipeline.lifecycle.pendingHiddenDismissals != nil {
			t.Fatalf("hc.Close leaked pendingHiddenDismissals: len=%d", len(hcDrop.win.pipeline.lifecycle.pendingHiddenDismissals))
		}

		bareApp := NewApp()
		barePipe := newFramePipeline(newTreeStore(bareApp), nil)
		barePipe.lifecycle.pendingHiddenDismissals = []pendingHiddenDismiss{
			{ticket: &overlayDismissTicket{state: dismissTicketOpen}, onDismiss: func(*Cx) {}},
		}
		bareWin := &Window{app: bareApp, pipeline: barePipe}
		if pv := closeWindowResourcesCollectPanic(bareWin); pv != nil {
			t.Fatalf("closeWindowResourcesCollectPanic panicked: %v", pv)
		}
		if barePipe.lifecycle.pendingHiddenDismissals != nil {
			t.Fatalf("closeWindowResourcesCollectPanic leaked pendingHiddenDismissals: len=%d", len(barePipe.lifecycle.pendingHiddenDismissals))
		}
	})

	t.Run("uncaught_sibling_overlay_panic_unwind_preserves_hidden_dismiss_and_recovery", func(t *testing.T) {
		t.Parallel()

		// (a) executeFramePipeline path: Overlay A enters hiddenDismissPending when hidden, then sibling
		// Overlay B throws an uncaught panic (lifecyclePhaseError via State.Set during Content build).
		// Unwind must move A to hiddenDismissQueued without synchronously running OnDismiss; after
		// recovery, Settle delivers OnDismiss exactly once and re-showing A restores active interaction.
		hideA := NewState(false)
		panicB := NewState(false)
		aDismissed := 0
		aBtnClicks := 0

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 160,
			Root: Func(func(cx *Cx) Element {
				return Column(
					Div(
						Overlay(OverlaySpec{
							Position:        &Point{X: 10, Y: 10},
							DismissOnHidden: true,
							OnDismiss:       func(*Cx) { aDismissed++ },
							Content: func(*Cx) Element {
								return Div().ID("ov-a-btn").
									Style(NewStyle().Width(60).Height(30).Build()).
									OnClick(func(*Cx) { aBtnClicks++ })
							},
						}),
					).Style(NewStyle().Width(80).Height(40).Hidden(hideA.Get(cx)).Build()),
					Div(
						Overlay(OverlaySpec{
							Position: &Point{X: 120, Y: 10},
							Content: func(ocx *Cx) Element {
								if panicB.Get(ocx) {
									// Triggers uncatchable lifecyclePhaseError escaping Overlay B build (panicB is app-bound).
									panicB.Set(false)
								}
								return Div().Style(NewStyle().Width(40).Height(20).Build())
							},
						}),
					).Style(NewStyle().Width(80).Height(40).Build()),
				)
			}),
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		if len(tree.overlays) != 2 {
			t.Fatalf("expected 2 initial overlays, got %d", len(tree.overlays))
		}
		ovAID := tree.overlays[0]
		ovA := tree.arena.resolve(ovAID).overlayCold()

		hideA.Set(true)
		panicB.Set(true)
		pv := callRecover(hc.Frame)
		if pv == nil {
			t.Fatal("expected uncaught panic from sibling Overlay B Content")
		}
		if aDismissed != 0 {
			t.Fatalf("OnDismiss must NOT execute synchronously during panic unwind: got %d", aDismissed)
		}
		if ovA.hiddenDismiss != hiddenDismissQueued {
			t.Fatalf("Overlay A stuck after unwind: hiddenDismiss = %v, want hiddenDismissQueued", ovA.hiddenDismiss)
		}

		// Recover from panicB and settle: A receives exactly 1 OnDismiss and never duplicates.
		panicB.Set(false)
		hc.Settle()
		if aDismissed != 1 {
			t.Fatalf("Overlay A OnDismiss after recovery = %d, want 1", aDismissed)
		}
		if ovA.hiddenDismiss != hiddenDismissIdle {
			t.Fatalf("Overlay A hiddenDismiss after drain = %v, want hiddenDismissIdle", ovA.hiddenDismiss)
		}
		hc.Frame()
		hc.Settle()
		if aDismissed != 1 {
			t.Fatalf("Overlay A OnDismiss duplicated on subsequent frames: %d", aDismissed)
		}

		// Re-show Overlay A: must re-enter tree.overlays and respond to pointer click cleanly.
		hideA.Set(false)
		hc.Settle()
		if !slices.Contains(tree.overlays, ovAID) {
			t.Fatalf("Overlay A failed to re-activate after unwind recovery: overlays=%v", tree.overlays)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 25, Y: 20}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 25, Y: 20}})
		hc.Settle()
		if aBtnClicks != 1 {
			t.Fatalf("revived Overlay A button clicks = %d, want 1", aBtnClicks)
		}

		// (b) Nested hidden child dismissal captured in presentSt.nestedHiddenDismissals also survives sibling panic unwind.
		hideParent := NewState(false)
		panicSib2 := NewState(false)
		nestedDismissed := 0
		hcNested := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  240,
			Height: 160,
			Root: Func(func(cx *Cx) Element {
				return Column(
					Div(
						Overlay(OverlaySpec{
							Position:        &Point{X: 10, Y: 10},
							DismissOnHidden: false,
							Content: func(*Cx) Element {
								return Div(
									Overlay(OverlaySpec{
										Position:        &Point{X: 20, Y: 20},
										DismissOnHidden: true,
										OnDismiss:       func(*Cx) { nestedDismissed++ },
										Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
									}),
								).Style(NewStyle().Width(60).Height(40).Build())
							},
						}),
					).Style(NewStyle().Width(80).Height(40).Hidden(hideParent.Get(cx)).Build()),
					Div(
						Overlay(OverlaySpec{
							Position: &Point{X: 120, Y: 10},
							Content: func(ocx *Cx) Element {
								if panicSib2.Get(ocx) {
									panicSib2.Set(false)
								}
								return Div().Style(NewStyle().Width(30).Height(20).Build())
							},
						}),
					).Style(NewStyle().Width(80).Height(40).Build()),
				)
			}),
		})
		defer hcNested.Close()
		hideParent.Set(true)
		panicSib2.Set(true)
		if pv := callRecover(hcNested.Frame); pv == nil {
			t.Fatal("expected uncaught panic from sibling overlay in nested test")
		}
		if nestedDismissed != 0 {
			t.Fatalf("nested OnDismiss ran synchronously during panic unwind: %d", nestedDismissed)
		}
		panicSib2.Set(false)
		hcNested.Settle()
		if nestedDismissed != 1 {
			t.Fatalf("nested OnDismiss after unwind recovery = %d, want 1", nestedDismissed)
		}

		// (c) runSyncFrameBody path also runs cleanupFrameUnwind and drains OnDismiss on recovery.
		syncApp := NewApp()
		syncTree := newTreeStore(syncApp)
		syncPipe := newFramePipeline(syncTree, nil)
		syncHideA := NewState(false)
		syncPanicB := NewState(false)
		syncDismissed := 0
		syncRoot := Func(func(cx *Cx) Element {
			return Column(
				Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { syncDismissed++ },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
				).Style(NewStyle().Width(80).Height(40).Hidden(syncHideA.Get(cx)).Build()),
				Div(
					Overlay(OverlaySpec{
						Position: &Point{X: 100, Y: 10},
						Content: func(ocx *Cx) Element {
							if syncPanicB.Get(ocx) {
								syncPanicB.Set(false)
							}
							return Div().Style(NewStyle().Width(30).Height(20).Build())
						},
					}),
				).Style(NewStyle().Width(80).Height(40).Build()),
			)
		})
		syncPipe.runSyncFrame(syncRoot, 220, 140, 1)
		syncHideA.Set(true)
		syncPanicB.Set(true)
		if pv := callRecover(func() { syncPipe.runSyncFrame(syncRoot, 220, 140, 1) }); pv == nil {
			t.Fatal("expected uncaught panic in runSyncFrame sibling overlay")
		}
		if syncDismissed != 0 {
			t.Fatalf("runSyncFrame OnDismiss ran synchronously during unwind: %d", syncDismissed)
		}
		syncPanicB.Set(false)
		syncPipe.runSyncFrame(syncRoot, 220, 140, 1)
		if syncDismissed != 1 {
			t.Fatalf("runSyncFrame OnDismiss after unwind recovery = %d, want 1", syncDismissed)
		}
	})
}

func TestNestedHiddenDismissTransferFromInactiveChildOverlay(t *testing.T) {
	t.Parallel()

	t.Run("frame1_hide_child_frame2_hide_parent_preserves_child_dismiss_and_ctx", func(t *testing.T) {
		t.Parallel()
		parentHidden := NewState(false)
		childHidden := NewState(false)
		parentHits, childHits := 0, 0
		var childDir LayoutDirection
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { parentHits++ },
						Content: func(cx *Cx) Element {
							return Div(
								Overlay(OverlaySpec{
									Position:        &Point{X: 30, Y: 30},
									DismissOnHidden: true,
									OnDismiss: func(dcx *Cx) {
										childHits++
										childDir = dcx.LayoutDirection()
									},
									Content: func(*Cx) Element {
										return Div().Style(NewStyle().Width(40).Height(20).Build())
									},
								}),
							).Style(NewStyle().Width(100).Height(60).LayoutDirection(LayoutDirectionRightToLeft).Hidden(childHidden.Get(cx)).Build())
						},
					}),
				).Style(NewStyle().Width(120).Height(80).Hidden(parentHidden.Get(cx)).Build())
			}),
		})
		defer hc.Close()

		// Hold drain window open across Frame 1 (hide ChildOv) and Frame 2 (hide ParentOv).
		hc.win.input.dispatchDepth++
		childHidden.Set(true)
		hc.Frame()
		parentHidden.Set(true)
		hc.Frame()
		hc.win.input.dispatchDepth--
		hc.Settle()

		if childHits != 1 || parentHits != 1 || childDir != LayoutDirectionRightToLeft {
			t.Fatalf("transferred inactive child dismiss mismatch: childHits=%d parentHits=%d childDir=%v, want 1/1/RTL",
				childHits, parentHits, childDir)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("frame1_hide_nondismiss_child_with_grandchild_frame2_hide_parent_preserves_grandchild", func(t *testing.T) {
		t.Parallel()
		parentHidden := NewState(false)
		childHidden := NewState(false)
		parentHits, childHits, grandHits := 0, 0, 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: false,
						OnDismiss:       func(*Cx) { parentHits++ },
						Content: func(cx *Cx) Element {
							return Div(
								Overlay(OverlaySpec{
									Position:        &Point{X: 30, Y: 30},
									DismissOnHidden: false,
									OnDismiss:       func(*Cx) { childHits++ },
									Content: func(*Cx) Element {
										return Overlay(OverlaySpec{
											Position:        &Point{X: 50, Y: 50},
											DismissOnHidden: true,
											OnDismiss:       func(*Cx) { grandHits++ },
											Content: func(*Cx) Element {
												return Div().Style(NewStyle().Width(30).Height(20).Build())
											},
										})
									},
								}),
							).Style(NewStyle().Width(100).Height(60).Hidden(childHidden.Get(cx)).Build())
						},
					}),
				).Style(NewStyle().Width(120).Height(80).Hidden(parentHidden.Get(cx)).Build())
			}),
		})
		defer hc.Close()

		hc.win.input.dispatchDepth++
		childHidden.Set(true)
		hc.Frame()
		parentHidden.Set(true)
		hc.Frame()
		hc.win.input.dispatchDepth--
		hc.Settle()

		if grandHits != 1 || childHits != 0 || parentHits != 0 {
			t.Fatalf("transferred grandchild nestedHiddenTickets mismatch: grand=%d child=%d parent=%d, want 1/0/0",
				grandHits, childHits, parentHits)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("parent_reshow_before_drain_cancels_all_transferred_child_and_grandchild_tickets", func(t *testing.T) {
		t.Parallel()
		parentHidden := NewState(false)
		childHidden := NewState(false)
		childHits, grandHits := 0, 0
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: false,
						Content: func(cx *Cx) Element {
							return Div(
								Overlay(OverlaySpec{
									Position:        &Point{X: 30, Y: 30},
									DismissOnHidden: true,
									OnDismiss:       func(*Cx) { childHits++ },
									Content: func(*Cx) Element {
										return Overlay(OverlaySpec{
											Position:        &Point{X: 50, Y: 50},
											DismissOnHidden: true,
											OnDismiss:       func(*Cx) { grandHits++ },
											Content: func(*Cx) Element {
												return Div().Style(NewStyle().Width(30).Height(20).Build())
											},
										})
									},
								}),
							).Style(NewStyle().Width(100).Height(60).Hidden(childHidden.Get(cx)).Build())
						},
					}),
				).Style(NewStyle().Width(120).Height(80).Hidden(parentHidden.Get(cx)).Build())
			}),
		})
		defer hc.Close()

		hc.win.input.dispatchDepth++
		childHidden.Set(true)
		hc.Frame()
		parentHidden.Set(true)
		hc.Frame()
		parentHidden.Set(false)
		hc.Frame()
		hc.win.input.dispatchDepth--
		hc.Settle()

		if childHits != 0 || grandHits != 0 {
			t.Fatalf("parent re-show before drain failed to cancel transferred tickets: child=%d grand=%d, want 0/0",
				childHits, grandHits)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("same_frame_pending_inactive_child_transfers_to_owner_and_drains", func(t *testing.T) {
		t.Parallel()
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 120,
			Root:   Div(),
		})
		defer hc.Close()

		p := hc.win.pipeline
		ownerOv := &overlayCold{}
		pendingHits := 0
		pendingTk := &overlayDismissTicket{state: dismissTicketOpen}
		childOv := &overlayCold{
			state:            overlayInactive,
			hiddenDismiss:    hiddenDismissPending,
			hiddenDismissKey: overlayPriorityKey{openSeq: 7},
			dismissTicket:    pendingTk,
			spec: overlaySnapshot{
				dismissOnHidden: true,
				onDismiss:       func(*Cx) { pendingHits++ },
			},
		}
		var tx presentRestartState
		// Also cover detachQueuedHiddenDismiss returning false when queue has no matching entry.
		if p.detachQueuedHiddenDismiss(&overlayDismissTicket{state: dismissTicketOpen}, nil, LayoutDirectionLeftToRight) {
			t.Fatal("detachQueuedHiddenDismiss should return false for absent ticket")
		}
		// Verify verifyOnly/nil-tx guard does not mutate ownerOv or childOv, and nil-ticket returns cleanly.
		p.transferInactiveChildHiddenDismissals(ownerOv, childOv, nil)
		p.transferInactiveChildHiddenDismissals(ownerOv, &overlayCold{}, &tx)
		if len(ownerOv.nestedHiddenTickets) != 0 || childOv.dismissTicket != pendingTk {
			t.Fatal("nil-tx or nil-ticket guard mutated state unexpectedly")
		}
		p.transferInactiveChildHiddenDismissals(ownerOv, childOv, &tx)
		if len(ownerOv.nestedHiddenTickets) != 1 || ownerOv.nestedHiddenTickets[0] != pendingTk || childOv.dismissTicket != nil {
			t.Fatalf("pending transfer ownership mismatch: owner=%+v childTk=%v", ownerOv.nestedHiddenTickets, childOv.dismissTicket)
		}
		if len(tx.nestedHiddenDismissals) != 1 {
			t.Fatalf("expected 1 detached nested hidden dismiss in tx, got %d", len(tx.nestedHiddenDismissals))
		}
		p.enqueueOverlayHiddenDismissEvents(&tx, false)
		hc.Settle()
		if pendingHits != 1 {
			t.Fatalf("pending transferred hidden dismiss hits=%d, want 1", pendingHits)
		}
	})

	t.Run("explicit_close_child_with_active_grandchild_and_restart_hiding_parent_skips_grandchild", func(t *testing.T) {
		t.Parallel()
		childOpen := NewState(true)
		tripTrigger := NewState(false)
		anchorRef := NewRef()
		grandHits := 0

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				return OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{
							Child: ErrorBoundary(
								func(*Cx) Element {
									return Div(
										Overlay(OverlaySpec{
											AnchorRef: anchorRef,
											Content: func(ocx *Cx) Element {
												if tripTrigger.Get(ocx) {
													panic("trigger-restart-hide-parent")
												}
												return Div().Style(NewStyle().Width(20).Height(20).Build())
											},
										}),
									).Style(NewStyle().Width(40).Height(30).Build())
								},
								func(error, func()) Element {
									return Div().Style(NewStyle().Width(180).Height(30).Build())
								},
							),
						},
						{
							Child: Div(
								Overlay(OverlaySpec{
									Position: &Point{X: 10, Y: 50},
									Content: func(pcx *Cx) Element {
										var childContent func(*Cx) Element
										if childOpen.Get(pcx) {
											childContent = func(*Cx) Element {
												return Overlay(OverlaySpec{
													Position:        &Point{X: 50, Y: 50},
													DismissOnHidden: true,
													OnDismiss:       func(*Cx) { grandHits++ },
													Content: func(*Cx) Element {
														return Div().Style(NewStyle().Width(30).Height(20).Build())
													},
												})
											}
										}
										return Div(
											Div().Ref(anchorRef).Style(NewStyle().Width(20).Height(20).Build()),
											Overlay(OverlaySpec{
												Position: &Point{X: 30, Y: 50},
												Content:  childContent,
											}),
										).Style(NewStyle().Width(80).Height(40).Build())
									},
								}),
							).Style(NewStyle().Width(100).Height(30).Build()),
						},
					},
				}).Style(NewStyle().Width(200).Height(60).Build())
			}),
		})
		defer hc.Close()

		if got := len(hc.win.pipeline.tree.overlays); got != 4 {
			t.Fatalf("initial active overlays = %d, want 4", got)
		}
		childOpen.Set(false)
		tripTrigger.Set(true)
		hc.Settle()

		if got := len(hc.win.pipeline.tree.overlays); got != 0 {
			t.Fatalf("expected ParentOv to collapse and hide after restart, got %d active overlays", got)
		}
		if grandHits != 0 {
			t.Fatalf("explicitly closed child leaked grandchild DismissOnHidden on parent hide: grandHits=%d, want 0", grandHits)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("explicit_close_already_inactive_child_with_queued_tickets_and_restart_hiding_parent", func(t *testing.T) {
		t.Parallel()
		childOpen := NewState(true)
		childHidden := NewState(false)
		tripTrigger := NewState(false)
		anchorRef := NewRef()
		childHits, grandHits := 0, 0

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 180,
			Root: Func(func(cx *Cx) Element {
				return OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{
							Child: ErrorBoundary(
								func(*Cx) Element {
									return Div(
										Overlay(OverlaySpec{
											AnchorRef: anchorRef,
											Content: func(ocx *Cx) Element {
												if tripTrigger.Get(ocx) {
													panic("trigger-restart-hide-parent-inactive")
												}
												return Div().Style(NewStyle().Width(20).Height(20).Build())
											},
										}),
									).Style(NewStyle().Width(40).Height(30).Build())
								},
								func(error, func()) Element {
									return Div().Style(NewStyle().Width(180).Height(30).Build())
								},
							),
						},
						{
							Child: Div(
								Overlay(OverlaySpec{
									Position: &Point{X: 10, Y: 50},
									Content: func(pcx *Cx) Element {
										var childContent func(*Cx) Element
										if childOpen.Get(pcx) {
											childContent = func(*Cx) Element {
												return Overlay(OverlaySpec{
													Position:        &Point{X: 50, Y: 50},
													DismissOnHidden: true,
													OnDismiss:       func(*Cx) { grandHits++ },
													Content: func(*Cx) Element {
														return Div().Style(NewStyle().Width(30).Height(20).Build())
													},
												})
											}
										}
										return Div(
											Div().Ref(anchorRef).Style(NewStyle().Width(20).Height(20).Build()),
											Div(
												Overlay(OverlaySpec{
													Position:        &Point{X: 30, Y: 50},
													DismissOnHidden: true,
													OnDismiss:       func(*Cx) { childHits++ },
													Content:         childContent,
												}),
											).Style(NewStyle().Width(60).Height(30).Hidden(childHidden.Get(pcx)).Build()),
										).Style(NewStyle().Width(80).Height(40).Build())
									},
								}),
							).Style(NewStyle().Width(100).Height(30).Build()),
						},
					},
				}).Style(NewStyle().Width(200).Height(60).Build())
			}),
		})
		defer hc.Close()

		if got := len(hc.win.pipeline.tree.overlays); got != 4 {
			t.Fatalf("initial active overlays = %d, want 4", got)
		}
		hc.win.input.dispatchDepth++
		childHidden.Set(true)
		hc.Frame()
		if got := len(hc.win.pipeline.lifecycle.pendingHiddenDismissals); got != 2 {
			t.Fatalf("expected 2 queued hidden dismissals before explicit close, got %d", got)
		}
		childOpen.Set(false)
		tripTrigger.Set(true)
		hc.Frame()
		hc.win.input.dispatchDepth--
		hc.Settle()

		if got := len(hc.win.pipeline.tree.overlays); got != 0 {
			t.Fatalf("expected ParentOv to collapse and hide after restart, got %d active overlays", got)
		}
		if childHits != 0 || grandHits != 0 {
			t.Fatalf("explicitly closed inactive child transferred queued tickets: childHits=%d grandHits=%d, want 0/0", childHits, grandHits)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})
}

func TestTopologyBFaultModalDismissOnHidden(t *testing.T) {
	t.Parallel()
	// Verify normalizeFaultModalState clears dismissOnHidden when onDismiss is nil.
	fm := faultModalState{
		dismissOnOutsideClick: true,
		dismissOnEscape:       true,
		dismissOnHidden:       true,
		onDismiss:             nil,
	}
	normalizeFaultModalState(&fm)
	if fm.dismissOnOutsideClick || fm.dismissOnEscape || fm.dismissOnHidden {
		t.Fatalf("normalizeFaultModalState did not clear dismiss flags when onDismiss==nil: %+v", fm)
	}

	trip := NewState(false)
	hide := NewState(false)
	dismissHits := 0

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  220,
		Height: 160,
		Root: Func(func(cx *Cx) Element {
			return Div(
				ErrorBoundary(
					func(bcx *Cx) Element {
						if trip.Get(bcx) {
							panic("topology-b-hidden-dismiss")
						}
						return Overlay(OverlaySpec{
							Modal:           true,
							Scrim:           true,
							DismissOnHidden: true,
							OnDismiss:       func(*Cx) { dismissHits++ },
							Content: func(*Cx) Element {
								return Div().Style(NewStyle().Width(80).Height(40).Build())
							},
						})
					},
					func(error, func()) Element {
						return Div().Style(NewStyle().Width(90).Height(50).Build())
					},
				),
			).Style(NewStyle().Width(180).Height(120).Hidden(hide.Get(cx)).Build())
		}),
	})
	defer hc.Close()

	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental failed: %v", err)
	}
	// Trip ErrorBoundary to promote the modal into a Topology B fault modal.
	trip.Set(true)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("post-trip VerifyIncremental failed: %v", err)
	}
	if dismissHits != 0 {
		t.Fatalf("tripping boundary unexpectedly fired OnDismiss: %d", dismissHits)
	}
	if got := len(hc.win.pipeline.tree.overlays); got != 1 {
		t.Fatalf("expected 1 active Topology B fault modal overlay, got %d", got)
	}
	// Hide ancestor -> Topology B fault modal must honor forwarded DismissOnHidden once.
	hide.Set(true)
	hc.Frame()
	hc.Settle()
	if dismissHits != 1 {
		t.Fatalf("Topology B fault modal DismissOnHidden fired %d times, want 1", dismissHits)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("post-hide VerifyIncremental failed: %v", err)
	}
	// Repeated frame while still hidden must not fire OnDismiss again.
	hc.Frame()
	if dismissHits != 1 {
		t.Fatalf("Topology B fault modal DismissOnHidden re-fired while hidden: %d", dismissHits)
	}
}

func TestHiddenDismissUnwindAfterPresentBeforeEnqueue(t *testing.T) {
	t.Parallel()

	t.Run("executeFramePipeline_unwind_during_oracle_enqueues_hidden_dismiss", func(t *testing.T) {
		t.Parallel()
		hide := NewState(false)
		panicOracle := false
		dismissed := 0
		ctrl := NewScrollController()
		var settled []bool

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				if panicOracle && cx.app.isVerifyReadOnly() {
					panic("oracle-unwind-after-present")
				}
				return Div(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						Child:      Div().Style(NewStyle().Width(80).Height(400).Build()),
					}).Style(NewStyle().Width(80).Height(80).Build()),
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { dismissed++ },
						Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
				).Style(NewStyle().Width(80).Height(80).Hidden(hide.Get(cx)).Build())
			}),
		})
		defer hc.Close()
		hc.win.pipeline.verifyIncremental = true

		liveCx := &Cx{app: hc.app, win: hc.win}
		ctrl.ScrollTo(liveCx, Point{Y: 120}, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { settled = append(settled, ok) },
		})
		hide.Set(true)
		panicOracle = true
		if pv := callRecover(func() { hc.Frame() }); pv == nil {
			t.Fatal("expected uncaught oracle panic after runPresentStagesWithRestart")
		}
		if dismissed != 0 {
			t.Fatalf("OnDismiss ran synchronously during unwind: %d", dismissed)
		}
		if got := ctrl.Offset().Y; got != 120 {
			t.Fatalf("post-present unwind rolled back committed scroll offset: got %v, want 120", got)
		}
		panicOracle = false
		hc.Settle()
		if dismissed != 1 {
			t.Fatalf("OnDismiss after executeFramePipeline post-present unwind = %d, want 1", dismissed)
		}
		if len(settled) != 1 || !settled[0] {
			t.Fatalf("committed ScrollTo settlement after post-present unwind = %v, want [true]", settled)
		}
		// Unhide and issue a follow-up ScrollTo to prove pendingSettlements FIFO did not stall.
		hide.Set(false)
		hc.Frame()
		ctrl.ScrollTo(liveCx, Point{Y: 200}, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { settled = append(settled, ok) },
		})
		hc.Settle()
		if got := ctrl.Offset().Y; got != 200 || len(settled) != 2 || !settled[1] {
			t.Fatalf("follow-up ScrollTo after post-present unwind: off=%v settled=%v, want 200 [true true]", got, settled)
		}
	})

	t.Run("runSyncFrameBody_unwind_during_oracle_enqueues_hidden_dismiss", func(t *testing.T) {
		t.Parallel()
		syncApp := NewApp()
		syncTree := newTreeStore(syncApp)
		syncPipe := newFramePipeline(syncTree, nil)
		syncPipe.verifyIncremental = true
		hide := NewState(false)
		panicOracle := false
		dismissed := 0
		root := Func(func(cx *Cx) Element {
			if panicOracle && cx.app.isVerifyReadOnly() {
				panic("sync-oracle-unwind-after-present")
			}
			return Div(
				Overlay(OverlaySpec{
					Position:        &Point{X: 10, Y: 10},
					DismissOnHidden: true,
					OnDismiss:       func(*Cx) { dismissed++ },
					Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
				}),
			).Style(NewStyle().Width(80).Height(40).Hidden(hide.Get(cx)).Build())
		})

		syncPipe.runSyncFrame(root, 200, 140, 1)
		hide.Set(true)
		panicOracle = true
		if pv := callRecover(func() { syncPipe.runSyncFrame(root, 200, 140, 1) }); pv == nil {
			t.Fatal("expected uncaught sync oracle panic after runPresentStagesWithRestart")
		}
		if dismissed != 0 {
			t.Fatalf("runSyncFrame OnDismiss ran synchronously during unwind: %d", dismissed)
		}
		panicOracle = false
		syncPipe.runSyncFrame(root, 200, 140, 1)
		if dismissed != 1 {
			t.Fatalf("OnDismiss after runSyncFrameBody post-present unwind = %d, want 1", dismissed)
		}
	})
}
