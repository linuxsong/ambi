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

				// 2. Reopen and click non-focusable area where OnPointer consumes Down (pointerHandled=false):
				// clearedByPassthrough must still clear focus instead of falling into Step 5 recovery or RestoreFocus.
				open.Set(true)
				hc.Settle()
				if hc.win.focus.nodeID != itemRef.NodeID() {
					t.Fatalf("reopened FocusOnOpen = %d, want %d", hc.win.focus.nodeID, itemRef.NodeID())
				}
				blankConsumes = true
				sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 230, Y: 140})
				sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 230, Y: 140})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if hc.win.focus.nodeID != 0 || hc.win.focus.focusVisible {
					t.Fatalf("passthrough click on consuming non-focusable bg must clear focus, got (%d, %v)", hc.win.focus.nodeID, hc.win.focus.focusVisible)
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
		var capConsumedBtnOK bool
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
		// Reopen overlay and re-press Primary (owningBtn) outside so owningBtn itself enters consumedOutsideButtons.
		open.Set(true)
		hc.Frame()
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 200, Y: 85})
		// Releasing owningBtn through consumedOutsideButtons must release capture and deliver onLost.
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 200, Y: 85})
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

		// Also verify CapturePointer rejects a session whose only pressed button is consumed.
		open.Set(true)
		hc.Frame()
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 180, Y: 70})
		capConsumedBtnOK = hc.win.capturePointer(bgRef.NodeID(), MousePointerID, nil).Valid()
		if capConsumedBtnOK {
			t.Fatal("CapturePointer must reject consumedOutsideButtons")
		}
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 180, Y: 70})
	})

	t.Run("mixed_consume_multi_overlay_sync_frame_in_top_dismiss_keeps_consume_cause", func(t *testing.T) {
		t.Parallel()
		openBottom := NewState(true)
		openTop := NewState(true)
		trigRef, topItemRef := NewRef(), NewRef()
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
		// Outside click: pure planning sees bottom ConsumeOutsideClick=true so unified cause is PointerConsume.
		// Even though top OnDismiss synchronously runs Frame(), top restores focus to trigRef instead of clearing!
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.nodeID != trigRef.NodeID() {
			t.Fatalf("expected top overlay to restore focus to trigger under unified PointerConsume, got %d want %d", hc.win.focus.nodeID, trigRef.NodeID())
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
			t.Fatalf("setActive(false) -> postEvent OnDismiss -> hide() fired %d times, want 1", dismissCount)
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
		hc.win.onNeedsFrame = func() { wakeCount++ }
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

	t.Run("zero_frame_refusal_resets_dismiss_cause_and_allows_subsequent_restore", func(t *testing.T) {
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
		// refused with zero tree dirtiness -> dismissCause must be reset immediately!
		sendMouseDown(hc.win, PointerButtonSecondary, Point{X: 250, Y: 150})
		sendMouseUp(hc.win, PointerButtonSecondary, Point{X: 250, Y: 150})
		if dismissCalls != 1 {
			t.Fatalf("dismissCalls = %d, want 1", dismissCalls)
		}
		// Close externally without advancing actionEpoch (still same epoch) -> must NOT be treated as passthrough!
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

		// 4. Multi-overlay outside click & L2 activation: top OnDismiss closes bottom synchronously -> bottom recheck skips;
		// plus L2 activation zero-frame refusal resets dismissCause.
		o1Open, o2Open := NewState(true), NewState(true)
		o1Calls, o2Calls := 0, 0
		extRef := NewRef()
		var hcMulti *headlessCore
		hcMulti = newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var e1, e2 Element
				if o1Open.Get(cx) {
					e1 = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 60},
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
					e1,
					e2,
				)
			}),
		})
		defer hcMulti.Close()
		// Outside click: o2 closes o1 synchronously -> o1 recheck skips o1's OnDismiss!
		sendMouseDown(hcMulti.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		sendMouseUp(hcMulti.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		if o2Calls != 1 || o1Calls != 0 {
			t.Fatalf("sync close recheck failed: o2Calls=%d o1Calls=%d, want 1/0", o2Calls, o1Calls)
		}
		// Reopen o1 then o2 so o2 sits on top of LIFO again; L2 Enter on extRef closes o1 synchronously -> o1 skipped!
		o2Open.Set(false)
		hcMulti.Settle()
		o1Open.Set(true)
		hcMulti.Settle()
		o2Open.Set(true)
		hcMulti.Focus(uint64(extRef.NodeID()))
		hcMulti.Settle()
		o1Calls, o2Calls = 0, 0
		sendKey(hcMulti.win, KeyEnter, ModifierNone, false)
		if o2Calls != 1 || o1Calls != 0 {
			t.Fatalf("activation sync close recheck failed: o2Calls=%d o1Calls=%d, want 1/0", o2Calls, o1Calls)
		}
		// Pure refusal during L2 activation resets dismissCause.
		refuseOv := NewState(true)
		refuseExtRef := NewRef()
		hcRefAct := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if refuseOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 60},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) {},
						Content:               func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(20).Build()) },
					})
				}
				return Column(
					Div().Ref(refuseExtRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()).OnClick(func(*Cx) {}),
					ov,
				)
			}),
		})
		defer hcRefAct.Close()
		hcRefAct.Focus(uint64(refuseExtRef.NodeID()))
		hcRefAct.Settle()
		sendKey(hcRefAct.win, KeyEnter, ModifierNone, false)
		if got := hcRefAct.win.focus.overlayStack[0].dismissCause; got != overlayDismissNone {
			t.Fatalf("L2 activation refusal must reset dismissCause, got %v", got)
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
					return Div().Style(NewStyle().Width(100).Height(50).Build())
				}
				return Overlay(OverlaySpec{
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
				})
			}),
		})
		hc.win.onNeedsFrame = func() { wakes++ }

		// Normal return wakes host and rejects CapturePointer inside OnDismiss.
		sendMouseDown(hc.win, PointerButtonPrimary, Point{X: 250, Y: 150})
		if captureValid {
			t.Fatal("CapturePointer inside OnDismiss must return invalid handle")
		}
		if wakes == 0 {
			t.Fatal("OnDismiss mutating State must wake host via onNeedsFrame")
		}
		sendMouseUp(hc.win, PointerButtonPrimary, Point{X: 250, Y: 150})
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

		// 4. Inner passthrough (even with RestoreFocus=false) blocks outer RestoreFocus=true latch!
		outerOpen := NewState(true)
		innerOpen := NewState(true)
		outerTrigRef, innerBtnRef := NewRef(), NewRef()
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
					ovOut,
				)
			}),
		})
		defer hc3.Close()
		if hc3.win.focus.nodeID != innerBtnRef.NodeID() {
			t.Fatalf("expected innerBtnRef focused, got %d", hc3.win.focus.nodeID)
		}
		// Click empty background -> inner dismissed by PointerPassthrough and closes outer too;
		// outer's RestoreFocus must be blocked by inner's clearedByPassthrough.
		sendMouseDown(hc3.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		sendMouseUp(hc3.win, PointerButtonPrimary, Point{X: 300, Y: 250})
		hc3.Settle()
		assertNoVerifyErr(t, hc3)
		if hc3.win.focus.nodeID != 0 {
			t.Fatalf("inner passthrough must block outer RestoreFocus latch, got focus %d", hc3.win.focus.nodeID)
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
					// Delete btn2 too, container itself is focusable -> recovers focusable content root container.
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
