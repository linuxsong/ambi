package ui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestInputStage2APointerDownPlanAndHostConflictMatrix(t *testing.T) {
	t.Run("HostConflictPreservesStateAndRoutesNonConflictTargets", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		tb := &headlessTitleBar{
			controlStyle: platform.WindowControlStyleGNOME,
			right:        []platform.WindowControl{platform.WindowControlClose},
		}

		var aOuterLeaves, bCtxCalls, midCalls, popDismisses, sheetDismisses int
		popOpen := false
		sheetOpen := false

		v := newView(func(*Cx) Element {
			root := Div().ID("root").Width(440).Height(460).Column().Child(
				Div().ID("titlebar").Width(440).Height(40).Row().MovesWindow().
					Child(Div().Grow(1), WindowControlsRight()),
				Div().ID("aWrap").Width(300).Height(80).
					Tooltip("Host A Tip").
					OnPointerLeave(func(*Cx) { aOuterLeaves++ }).
					Child(WebView("wvA").Width(280).Height(70)),
				Div().ID("bWrap").Width(300).Height(80).
					Child(WebView("wvB").Width(280).Height(70)),
				Div().ID("ctxBox").Width(240).Height(36).
					OnContextMenu(func(*Cx, float32, float32) { bCtxCalls++ }).
					Child(Text("Context").ID("ctxText")),
				Text("Selectable Text").ID("selText").Selectable().Width(200).Height(28),
				Div().ID("scrollWrap").Column().Width(220).Height(60).Shrink(0).OverflowYScroll().ScrollbarVisibility(ScrollbarVisibilityVisible).
					Child(Div().ID("scrollInner").Width(180).Height(200).Shrink(0)),
				func() Element {
					d := Div().ID("midBox").Width(180).Height(30)
					d.onMiddle = func(*Cx) { midCalls++ }
					return d
				}(),
			)
			if sheetOpen {
				root.Child(Sheet("sh").Edge(SheetEdgeEnd).Size(80).Modal(false).DismissOnBackdrop(true).FocusOnOpen(false).
					OnDismiss(func(*Cx) {
						sheetOpen = false
						sheetDismisses++
					}).
					Child(Div().ID("sh-body").Width(60).Height(80)))
			}
			if popOpen {
				root.Child(Popover("pop").AnchorRect(Rect{X: 340, Y: 320, Width: 70, Height: 60}).
					OnDismiss(func(*Cx) {
						popOpen = false
						popDismisses++
					}).
					Content(Div().ID("pop-body").Width(60).Height(40)))
			}
			return root
		})

		h := NewHeadless(v, HeadlessOptions{
			Width:               440,
			Height:              460,
			TitleBar:            TitleBarOverlay,
			PlaceWindowControls: true,
			TitleBarArea:        TitleBarArea{Height: 40},
			titleBar:            tb,
			compositedHost:      cw,
		})
		defer h.Close()

		wvAPt := mustBounds(t, h, "root/aWrap/wvA").Center()
		wvBPt := mustBounds(t, h, "root/bWrap/wvB").Center()
		ctxPt := mustBounds(t, h, "root/ctxBox").Center()
		selPt := mustBounds(t, h, "root/selText").Center()
		midPt := mustBounds(t, h, "root/midBox").Center()
		var scrollTrackPt Point
		h.do(func() {
			n := h.w.presented.byID.get("root/scrollWrap")
			scrollTrackPt = h.w.presented.windowThumb(n).Center()
		})

		// Conflict matrix: Left/Middle/Right on wvB with Popover+Sheet open, tooltip active, and wvA captured.
		for _, btn := range []platform.PointerButton{platform.PointerButtonPrimary, platform.PointerButtonMiddle, platform.PointerButtonSecondary} {
			var failMsg string
			h.do(func() {
				sheetOpen = false
				popOpen = false
				aOuterLeaves = 0
				h.w.invalidate(v)
				h.w.produceFrame(true)

				ph := (*platformHandler)(h.w)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
				h.w.setTooltip("root/aWrap")

				sheetOpen = true
				popOpen = true
				sheetDismisses = 0
				popDismisses = 0
				h.w.invalidate(v)
				h.w.produceFrame(true)
				cw.resetForwarded()

				plan := h.w.planPointerDown(h.w.presented, wvBPt, platform.PointerEvent{Phase: platform.PointerDown, Button: btn, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
				if !plan.hostConflict {
					failMsg = fmt.Sprintf("btn=%v: expected hostConflict=true, got plan=%+v", btn, plan)
					return
				}

				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: btn, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})

				switch {
				case popDismisses != 1 || popOpen:
					failMsg = fmt.Sprintf("btn=%v: expected top popover dismissed once, got count=%d open=%v", btn, popDismisses, popOpen)
				case sheetDismisses != 0 || !sheetOpen:
					failMsg = fmt.Sprintf("btn=%v: expected underlying sheet preserved, got count=%d open=%v", btn, sheetDismisses, sheetOpen)
				case h.w.interact.pointerPos != wvAPt:
					failMsg = fmt.Sprintf("btn=%v: conflict mutated pointerPos to %v, want %v", btn, h.w.interact.pointerPos, wvAPt)
				case aOuterLeaves != 0 || !slices.Contains(h.w.interact.hover.chain, "root/aWrap/wvA"):
					failMsg = fmt.Sprintf("btn=%v: conflict dirtied hover chain=%v leaves=%d", btn, h.w.interact.hover.chain, aOuterLeaves)
				case h.w.focus != "root/aWrap/wvA" || h.w.tooltip != "root/aWrap":
					failMsg = fmt.Sprintf("btn=%v: conflict dirtied focus=%q tooltip=%q", btn, h.w.focus, h.w.tooltip)
				}
				for _, ev := range cw.pointers {
					if ev.id == "root/bWrap/wvB" {
						failMsg = fmt.Sprintf("btn=%v: conflicted press leaked to wvB: %+v", btn, ev)
						break
					}
				}
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			})
			if failMsg != "" {
				t.Fatal(failMsg)
			}
			h.Settle()
		}

		// Same-host multi-button chords: Right/Middle on wvA while wvA owns Left capture must forward cleanly.
		for _, btn := range []platform.PointerButton{platform.PointerButtonSecondary, platform.PointerButtonMiddle} {
			var failMsg string
			h.do(func() {
				sheetOpen = false
				popOpen = false
				h.w.invalidate(v)
				h.w.produceFrame(true)

				ph := (*platformHandler)(h.w)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
				cw.resetForwarded()

				ev := platform.PointerEvent{Phase: platform.PointerDown, Button: btn, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1}
				plan := h.w.planPointerDown(h.w.presented, wvAPt, ev)
				if plan.hostConflict {
					failMsg = fmt.Sprintf("same-host btn=%v unexpectedly conflicted: %+v", btn, plan)
					return
				}
				ph.Pointer(ev)
				sawDown := false
				for _, fwd := range cw.pointers {
					if fwd.id == "root/aWrap/wvA" && fwd.ev.Phase == platform.PointerDown && fwd.ev.Button == btn {
						sawDown = true
					}
				}
				if !sawDown {
					failMsg = fmt.Sprintf("same-host btn=%v did not forward to wvA: %+v", btn, cw.pointers)
				}
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: btn, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			})
			if failMsg != "" {
				t.Fatal(failMsg)
			}
			h.Settle()
		}

		// Non-conflict matrix while wvA still holds capture.
		type nonConflictCase struct {
			name         string
			button       platform.PointerButton
			point        func(f *frame) (Point, string)
			wantKind     pointerDownKind
			wantTitleBar bool
			verify       func() string
		}
		cases := []nonConflictCase{
			{
				name:     "RightContextMenu",
				button:   platform.PointerButtonSecondary,
				point:    func(*frame) (Point, string) { return ctxPt, "" },
				wantKind: downRightContextMenu,
				verify: func() string {
					if bCtxCalls != 1 {
						return fmt.Sprintf("bCtxCalls = %d, want 1", bCtxCalls)
					}
					return ""
				},
			},
			{
				name:     "RightSelectableMenu",
				button:   platform.PointerButtonSecondary,
				point:    func(*frame) (Point, string) { return selPt, "" },
				wantKind: downRightSelectableMenu,
				verify: func() string {
					if len(h.w.openSelectableTextMenus()) == 0 {
						return "expected builtin selectable text menu to open"
					}
					h.w.produceFrame(true)
					h.w.dismissAllLayers()
					h.w.produceFrame(true)
					return ""
				},
			},
			{
				name:     "LeftScrollbar",
				button:   platform.PointerButtonPrimary,
				point:    func(*frame) (Point, string) { return scrollTrackPt, "" },
				wantKind: downLeftScrollbar,
				verify: func() string {
					if h.w.interact.scroll.id != "root/scrollWrap" {
						return fmt.Sprintf("scroll.id = %q, want root/scrollWrap", h.w.interact.scroll.id)
					}
					return ""
				},
			},
			{
				name:     "MiddleTarget",
				button:   platform.PointerButtonMiddle,
				point:    func(*frame) (Point, string) { return midPt, "" },
				wantKind: downMiddleTarget,
				verify: func() string {
					if h.w.interact.middlePress != "root/midBox" {
						return fmt.Sprintf("middlePress = %q, want root/midBox", h.w.interact.middlePress)
					}
					(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonMiddle, X: midPt.X, Y: midPt.Y, Clicks: 1})
					if midCalls != 1 {
						return fmt.Sprintf("midCalls = %d, want 1", midCalls)
					}
					return ""
				},
			},
			{
				name:         "LeftTitleBarDrag",
				button:       platform.PointerButtonPrimary,
				point:        func(*frame) (Point, string) { return Point{X: 120, Y: 20}, "" },
				wantKind:     downLeftPassive,
				wantTitleBar: true,
				verify: func() string {
					if h.w.titleBar == nil || !h.w.titleBar.moveArmed {
						return "expected titleBar.moveArmed=true"
					}
					return ""
				},
			},
			{
				name:     "RightTitleBar",
				button:   platform.PointerButtonSecondary,
				point:    func(*frame) (Point, string) { return Point{X: 120, Y: 20}, "" },
				wantKind: downRightTitleBar,
				verify: func() string {
					if len(tb.gestures) == 0 || tb.gestures[len(tb.gestures)-1].kind != platform.TitleBarSecondaryClick {
						return fmt.Sprintf("expected TitleBarSecondaryClick, got %+v", tb.gestures)
					}
					return ""
				},
			},
			{
				name:   "LeftWindowControl",
				button: platform.PointerButtonPrimary,
				point: func(f *frame) (Point, string) {
					var rect Rect
					var found bool
					var walk func(*node) bool
					walk = func(n *node) bool {
						if n.windowControl == platform.WindowControlClose {
							g := f.window(n)
							rect = g.rect(n.bounds).Intersect(g.clip)
							found = !rect.Empty()
							return found
						}
						return slices.ContainsFunc(n.children, walk)
					}
					walk(f.root)
					if !found {
						return Point{}, "missing close window control"
					}
					return rect.Center(), ""
				},
				wantKind: downWindowControl,
				verify: func() string {
					if capID := h.w.captureID(); capID == "" {
						return "expected windowControl capture armed"
					}
					return ""
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var failMsg string
				h.do(func() {
					sheetOpen = false
					popOpen = false
					bCtxCalls = 0
					midCalls = 0
					tb.gestures = nil
					h.w.invalidate(v)
					h.w.produceFrame(true)

					aCenter := h.w.presented.windowBounds(h.w.presented.byID.get("root/aWrap/wvA")).Center()
					pt, ptErr := tc.point(h.w.presented)
					if ptErr != "" {
						failMsg = ptErr
						return
					}
					ph := (*platformHandler)(h.w)
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: aCenter.X, Y: aCenter.Y})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: aCenter.X, Y: aCenter.Y, Clicks: 1})
					cw.resetForwarded()

					ev := platform.PointerEvent{Phase: platform.PointerDown, Button: tc.button, X: pt.X, Y: pt.Y, Clicks: 1}
					plan := h.w.planPointerDown(h.w.presented, pt, ev)
					if plan.hostConflict || plan.kind != tc.wantKind || plan.titleBarDrag != tc.wantTitleBar {
						failMsg = fmt.Sprintf("plan = %+v, want kind=%v titleBarDrag=%v hostConflict=false", plan, tc.wantKind, tc.wantTitleBar)
						return
					}
					ph.Pointer(ev)
					if msg := tc.verify(); msg != "" {
						failMsg = msg
						return
					}
					for _, fwd := range cw.pointers {
						if fwd.id == "root/bWrap/wvB" {
							failMsg = fmt.Sprintf("unexpected forward to wvB: %+v", fwd)
							return
						}
					}
					if tc.button == platform.PointerButtonPrimary {
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
					}
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: aCenter.X, Y: aCenter.Y, Clicks: 1})
				})
				if failMsg != "" {
					t.Fatal(failMsg)
				}
				h.Settle()
			})
		}
		noErrors(t, h)
	})

	t.Run("HostStGenerationGuardOnLeftMiddleRight", func(t *testing.T) {
		for _, btn := range []platform.PointerButton{platform.PointerButtonPrimary, platform.PointerButtonMiddle, platform.PointerButtonSecondary} {
			t.Run(fmt.Sprintf("btn_%d", btn), func(t *testing.T) {
				cw := newHeadlessCompositedWindow()
				popOpen := true
				v := newView(func(*Cx) Element {
					root := Div().ID("root").Width(300).Height(220).Column().Child(
						WebView("wv").Width(240).Height(100),
					)
					if popOpen {
						root.Child(Popover("pop").AnchorRect(Rect{X: 250, Y: 10, Width: 40, Height: 40}).
							OnDismiss(func(cx *Cx) {
								popOpen = false
								// Simulate host state replacement while OnDismiss runs.
								cx.w.hosts["root/wv"] = &hostState{id: "root/wv"}
							}).
							Content(Div().ID("pop-body").Width(40).Height(40)))
					}
					return root
				})
				h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 220, compositedHost: cw})
				defer h.Close()

				wvPt := mustBounds(t, h, "root/wv").Center()
				var fwdCount int
				h.do(func() {
					cw.resetForwarded()
					(*platformHandler)(h.w).Pointer(platform.PointerEvent{
						Phase: platform.PointerDown, Button: btn, X: wvPt.X, Y: wvPt.Y, Clicks: 1,
					})
					fwdCount = len(cw.pointers)
				})
				if popOpen || fwdCount != 0 {
					t.Fatalf("replaced hostSt still forwarded press: popOpen=%v fwdCount=%d", popOpen, fwdCount)
				}
			})
		}
	})

	t.Run("LeavePreeditGuardsAgainstRevokeCancelAndFrameSwap", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			btn    platform.PointerButton
			action string
		}{
			{"LeftToField_Hide", platform.PointerButtonPrimary, "hide"},
			{"LeftToField_Close", platform.PointerButtonPrimary, "close"},
			{"LeftToField_Cancel", platform.PointerButtonPrimary, "cancel"},
			{"LeftToField_FrameSwap", platform.PointerButtonPrimary, "frameswap"},
			{"RightToHost_Hide", platform.PointerButtonSecondary, "hide"},
			{"RightToHost_Cancel", platform.PointerButtonSecondary, "cancel"},
			{"RightToHost_FrameSwap", platform.PointerButtonSecondary, "frameswap"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cw := newHeadlessCompositedWindow()
				cw.commitsOnBlur = true
				txt := ""
				var modalWin *Window
				v := newView(func(*Cx) Element {
					return Div().ID("root").Width(320).Height(220).Column().Child(
						TextField("tf", txt).Width(200).Height(32).OnChange(func(cx *Cx, s string) {
							txt = s
							switch tc.action {
							case "hide":
								cx.Window().Hide()
							case "close":
								cx.Window().Close()
							case "cancel":
								(*platformHandler)(cx.w).Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: tc.btn})
							case "frameswap":
								next := *cx.w.presented
								cx.w.presented = &next
							}
						}),
						Button("other", "Other").Width(120).Height(32).OnClick(func(*Cx) {}),
						WebView("wv").Width(240).Height(80),
					)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 220, compositedHost: cw})
				defer func() {
					if modalWin != nil {
						modalWin.Close()
					}
					if !h.w.closed {
						h.Close()
					}
				}()

				h.Focus("root/tf")
				h.do(func() {
					h.w.preeditInput("abc", 3)
				})
				targetID := "root/other"
				if tc.btn == platform.PointerButtonSecondary {
					targetID = "root/wv"
				}
				pt := mustBounds(t, h, targetID).Center()
				var focusAfter string
				var capAfter string
				var fwdCount int
				h.do(func() {
					cw.resetForwarded()
					(*platformHandler)(h.w).Pointer(platform.PointerEvent{
						Phase: platform.PointerDown, Button: tc.btn, X: pt.X, Y: pt.Y, Clicks: 1,
					})
					focusAfter = h.w.focus
					capAfter = h.w.captureID()
					fwdCount = len(cw.pointers)
				})
				if focusAfter == targetID || capAfter != "" || fwdCount != 0 {
					t.Fatalf("leavePreedit abort leaked setFocus/capture/forward: focus=%q cap=%q fwd=%d", focusAfter, capAfter, fwdCount)
				}
			})
		}
	})

	t.Run("TitleBarDragSuppressedByTriggerDismiss", func(t *testing.T) {
		var tbTrig Ref
		popOpen := true
		popDismisses := 0
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Width(360).Height(200).Column().Child(
				Div().ID("tb").Width(360).Height(40).Row().MovesWindow().Child(
					Div().ID("tb-trig").Ref(&tbTrig).Width(80).Height(30).MovesWindow(),
					Div().Grow(1),
					WindowControlsRight(),
				),
			)
			if popOpen {
				root.Child(Popover("pop").Trigger(&tbTrig).AnchorRect(Rect{X: 10, Y: 50, Width: 120, Height: 60}).
					OnDismiss(func(cx *Cx) {
						popOpen = false
						popDismisses++
						cx.Notify()
					}).
					Content(Div().ID("pop-body").Width(100).Height(40)))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{
			Width:               360,
			Height:              200,
			TitleBar:            TitleBarOverlay,
			PlaceWindowControls: true,
			TitleBarArea:        TitleBarArea{Height: 40},
			titleBar: &headlessTitleBar{
				controlStyle: platform.WindowControlStyleGNOME,
				right:        []platform.WindowControl{platform.WindowControlClose},
			},
		})
		defer h.Close()

		trigPt := mustBounds(t, h, "root/tb/tb-trig").Center()
		var moveArmedSuppressed, suppressFirst, moveArmedNormal bool
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{
				Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: trigPt.X, Y: trigPt.Y, Clicks: 1,
			})
			moveArmedSuppressed = h.w.titleBar != nil && h.w.titleBar.moveArmed
			suppressFirst = h.w.interact.primary.gesture.suppressPress
			ph.Pointer(platform.PointerEvent{
				Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: trigPt.X, Y: trigPt.Y, Clicks: 1,
			})

			// Rebuild with popover closed: clicking the same trigger region now arms titlebar drag.
			h.w.invalidate(v)
			h.w.produceFrame(true)
			ph.Pointer(platform.PointerEvent{
				Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: trigPt.X, Y: trigPt.Y, Clicks: 1,
			})
			moveArmedNormal = h.w.titleBar != nil && h.w.titleBar.moveArmed
			ph.Pointer(platform.PointerEvent{
				Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: trigPt.X, Y: trigPt.Y, Clicks: 1,
			})
		})
		if popOpen || popDismisses != 1 || !suppressFirst || moveArmedSuppressed || !moveArmedNormal {
			t.Fatalf("suppressed titlebar trigger check failed: popOpen=%v dis=%d suppress=%v armedSup=%v armedNormal=%v",
				popOpen, popDismisses, suppressFirst, moveArmedSuppressed, moveArmedNormal)
		}
		noErrors(t, h)
	})

	t.Run("WindowControlCancelDragGuardsBeforeCapturePress", func(t *testing.T) {
		for _, action := range []string{"hide", "close", "modal", "cancel", "frameswap"} {
			t.Run(action, func(t *testing.T) {
				var modalWin *Window
				leaveCalls := 0
				v := newView(func(*Cx) Element {
					return Div().ID("root").Width(360).Height(220).Column().Child(
						Div().ID("tb").Width(360).Height(40).Row().MovesWindow().
							Child(Div().Grow(1), WindowControlsRight()),
						Div().ID("src").Width(120).Height(40).Draggable("item"),
						Div().ID("dst").Width(120).Height(60).
							OnDrop(func(*Cx, DropEvent) {}).
							OnDragOver(func(cx *Cx, e DropEvent) {
								if !e.Leave {
									return
								}
								leaveCalls++
								switch action {
								case "hide":
									cx.Window().Hide()
								case "close":
									cx.Window().Close()
								case "modal":
									modalWin = cx.App().OpenWindow(WindowOptions{
										Title: "WCModal", Width: 160, Height: 100,
										Kind: WindowKindDialog, Modal: WindowModalityApplication,
									}, emptyView())
								case "cancel":
									(*platformHandler)(cx.w).Pointer(platform.PointerEvent{
										Phase: platform.PointerCancel, Button: platform.PointerButtonPrimary,
									})
								case "frameswap":
									next := *cx.w.presented
									cx.w.presented = &next
								}
							}),
					)
				})
				h := NewHeadless(v, HeadlessOptions{
					Width:               360,
					Height:              220,
					TitleBar:            TitleBarOverlay,
					PlaceWindowControls: true,
					TitleBarArea:        TitleBarArea{Height: 40},
					titleBar: &headlessTitleBar{
						controlStyle: platform.WindowControlStyleGNOME,
						right:        []platform.WindowControl{platform.WindowControlClose},
					},
				})
				defer func() {
					if modalWin != nil {
						modalWin.Close()
					}
					if !h.w.closed {
						h.Close()
					}
				}()

				srcPt := mustBounds(t, h, "root/src").Center()
				dstPt := mustBounds(t, h, "root/dst").Center()
				wcRect, ok := findNodeRect(h, func(n *node) bool { return n.windowControl == platform.WindowControlClose })
				if !ok {
					t.Fatal("missing close window control")
				}
				wcPt := wcRect.Center()

				var capAfter, failMsg string
				h.do(func() {
					ph := (*platformHandler)(h.w)
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: srcPt.X, Y: srcPt.Y, Clicks: 1})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dstPt.X, Y: dstPt.Y})
					if h.w.interact.dnd == nil || !h.w.interact.dnd.active || h.w.interact.dnd.over != "root/dst" {
						failMsg = fmt.Sprintf("expected active drag over dst, got dnd=%+v", h.w.interact.dnd)
						return
					}
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wcPt.X, Y: wcPt.Y, Clicks: 1})
					capAfter = h.w.captureID()
				})
				if failMsg != "" {
					t.Fatal(failMsg)
				}
				if leaveCalls != 1 || capAfter != "" {
					t.Fatalf("action=%s: leaveCalls=%d capAfter=%q (want 1, empty)", action, leaveCalls, capAfter)
				}
			})
		}
	})

	t.Run("PlanPointerDownZeroAllocs", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		v := newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200).Column().Child(
				WebView("wvA").Width(240).Height(80),
				Button("btn", "OK").Width(100).Height(32).OnClick(func(*Cx) {}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, compositedHost: cw})
		defer h.Close()

		btnPt := mustBounds(t, h, "root/btn").Center()
		ev := platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1}
		var allocs float64
		var badPlan bool
		h.do(func() {
			allocs = testing.AllocsPerRun(20, func() {
				plan := h.w.planPointerDown(h.w.presented, btnPt, ev)
				if plan.kind != downLeftElement || plan.hostConflict {
					badPlan = true
				}
			})
		})
		if badPlan {
			t.Fatalf("unexpected plan from planPointerDown")
		}
		if allocs != 0 {
			t.Fatalf("planPointerDown allocs = %v, want 0", allocs)
		}
	})
}

func TestInputStage2ADismissLayersTruncationMatrix(t *testing.T) {
	popoverDismissKindFor := func(w *windowRuntime, id string) popoverDismissKind {
		for _, entry := range w.popoverFocus {
			if entry.id == id {
				return entry.dismissKind
			}
		}
		return popoverDismissNone
	}

	cases := []struct {
		name           string
		btn            platform.PointerButton
		action         string // "close", "hide", "revoke", "frameswap", "cancel", "cancelOther", "normal"
		wantUnderCount int
		wantTopKind    popoverDismissKind
		wantUnderKind  popoverDismissKind
	}{
		{"CloseTopLeft", platform.PointerButtonPrimary, "close", 0, popoverDismissNone, popoverDismissNone},
		{"HideTopLeft", platform.PointerButtonPrimary, "hide", 0, popoverDismissPointer, popoverDismissNone},
		{"RevokeTopLeft", platform.PointerButtonPrimary, "revoke", 0, popoverDismissPointer, popoverDismissNone},
		{"FrameSwapTopLeft", platform.PointerButtonPrimary, "frameswap", 0, popoverDismissPointer, popoverDismissNone},
		{"CancelSameButtonLeft", platform.PointerButtonPrimary, "cancel", 0, popoverDismissPointer, popoverDismissNone},
		{"CancelOtherButtonLeft", platform.PointerButtonPrimary, "cancelOther", 1, popoverDismissPointer, popoverDismissPointer},
		{"NormalBothDismissLeft", platform.PointerButtonPrimary, "normal", 1, popoverDismissPointer, popoverDismissPointer},
		{"CloseTopRight", platform.PointerButtonSecondary, "close", 0, popoverDismissNone, popoverDismissNone},
		{"HideTopRight", platform.PointerButtonSecondary, "hide", 0, popoverDismissPointer, popoverDismissNone},
		{"RevokeTopRight", platform.PointerButtonSecondary, "revoke", 0, popoverDismissPointer, popoverDismissNone},
		{"FrameSwapTopRight", platform.PointerButtonSecondary, "frameswap", 0, popoverDismissPointer, popoverDismissNone},
		{"CancelSameButtonRight", platform.PointerButtonSecondary, "cancel", 0, popoverDismissPointer, popoverDismissNone},
		{"CancelOtherButtonRight", platform.PointerButtonSecondary, "cancelOther", 1, popoverDismissPointer, popoverDismissPointer},
		{"NormalBothDismissRight", platform.PointerButtonSecondary, "normal", 1, popoverDismissPointer, popoverDismissPointer},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			underDismisses := 0
			topDismisses := 0
			btnClicks := 0
			ctxCalls := 0
			underOpen := true
			topOpen := true

			v := newView(func(*Cx) Element {
				root := Div().ID("root").Width(320).Height(240).Column().Child(
					Button("targetBtn", "T").Width(100).Height(32).
						OnClick(func(*Cx) { btnClicks++ }),
					Div().ID("ctxTarget").Width(100).Height(32).
						OnContextMenu(func(*Cx, float32, float32) { ctxCalls++ }),
				)
				if underOpen {
					root.Child(Popover("under").AnchorRect(Rect{X: 160, Y: 20, Width: 80, Height: 60}).
						OnDismiss(func(*Cx) {
							underOpen = false
							underDismisses++
						}).
						Content(Div().ID("under-body").Width(80).Height(60)))
				}
				if topOpen {
					root.Child(Popover("top").AnchorRect(Rect{X: 160, Y: 100, Width: 80, Height: 60}).
						OnDismiss(func(cx *Cx) {
							topOpen = false
							topDismisses++
							cx.Notify()
							switch tc.action {
							case "close":
								cx.Window().Close()
							case "hide":
								cx.Window().Hide()
							case "revoke":
								cx.w.activeDispatchAborted = true
							case "frameswap":
								next := *cx.w.presented
								cx.w.presented = &next
							case "cancel":
								(*platformHandler)(cx.w).Pointer(platform.PointerEvent{
									Phase:  platform.PointerCancel,
									Button: tc.btn,
								})
							case "cancelOther":
								other := platform.PointerButtonSecondary
								if tc.btn == platform.PointerButtonSecondary {
									other = platform.PointerButtonPrimary
								}
								(*platformHandler)(cx.w).Pointer(platform.PointerEvent{
									Phase:  platform.PointerCancel,
									Button: other,
								})
							}
						}).
						Content(Div().ID("top-body").Width(80).Height(60)))
				}
				return root
			})

			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240})
			defer func() {
				if !h.w.closed {
					h.Close()
				}
			}()

			hitID := "root/targetBtn"
			if tc.btn == platform.PointerButtonSecondary {
				hitID = "root/ctxTarget"
			}
			hitPt := mustBounds(t, h, hitID).Center()
			var focusAfter, capAfter string
			var gotTopKind, gotUnderKind popoverDismissKind
			h.do(func() {
				ph := (*platformHandler)(h.w)
				ph.Pointer(platform.PointerEvent{
					Phase:  platform.PointerDown,
					Button: tc.btn,
					X:      hitPt.X,
					Y:      hitPt.Y,
					Clicks: 1,
				})
				gotTopKind = popoverDismissKindFor(h.w, "root/top")
				gotUnderKind = popoverDismissKindFor(h.w, "root/under")
				if tc.action == "frameswap" && tc.btn == platform.PointerButtonPrimary {
					ph.Pointer(platform.PointerEvent{
						Phase:  platform.PointerUp,
						Button: tc.btn,
						X:      hitPt.X,
						Y:      hitPt.Y,
						Clicks: 1,
					})
				}
				focusAfter = h.w.focus
				capAfter = h.w.captureID()
			})
			if topDismisses != 1 {
				t.Fatalf("topDismisses = %d, want 1", topDismisses)
			}
			if underDismisses != tc.wantUnderCount {
				t.Fatalf("underDismisses = %d, want %d", underDismisses, tc.wantUnderCount)
			}
			if gotTopKind != tc.wantTopKind || gotUnderKind != tc.wantUnderKind {
				t.Fatalf("markPopoverDismiss mismatch: top=%v (want %v) under=%v (want %v)",
					gotTopKind, tc.wantTopKind, gotUnderKind, tc.wantUnderKind)
			}
			if tc.action == "frameswap" && (btnClicks != 0 || ctxCalls != 0 || focusAfter != "" || capAfter != "") {
				t.Fatalf("FrameSwap continued executing stale plan: clicks=%d ctx=%d focus=%q cap=%q",
					btnClicks, ctxCalls, focusAfter, capAfter)
			}
		})
	}

	// Modal backdrop scrim on top of an earlier non-modal Popover must also truncate
	// subsequent layers once scrim.OnDismiss triggers abort/cancel/close/hide/frameswap.
	for _, tc := range []struct {
		name      string
		action    string
		wantUnder int
	}{
		{"ScrimCloseTruncatesUnder", "close", 0},
		{"ScrimHideTruncatesUnder", "hide", 0},
		{"ScrimRevokeTruncatesUnder", "revoke", 0},
		{"ScrimFrameSwapTruncatesUnder", "frameswap", 0},
		{"ScrimCancelTruncatesUnder", "cancel", 0},
		{"ScrimNormalFallsThroughToUnder", "normal", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scrimDismisses := 0
			underDismisses := 0
			dlgOpen := true
			underOpen := true

			v := newView(func(*Cx) Element {
				root := Div().ID("root").Width(360).Height(260)
				if underOpen {
					root.Child(Anchored(Div().ID("under-body").Width(80).Height(40)).Position(20, 180).
						OnDismiss(func(*Cx) {
							underOpen = false
							underDismisses++
						}))
				}
				if dlgOpen {
					root.Child(Dialog("dlg").Title("Base").DismissOnBackdrop(true).
						Confirm("OK", nil).
						OnDismiss(func(cx *Cx) {
							dlgOpen = false
							scrimDismisses++
							cx.Notify()
							switch tc.action {
							case "close":
								cx.Window().Close()
							case "hide":
								cx.Window().Hide()
							case "revoke":
								cx.w.activeDispatchAborted = true
							case "frameswap":
								next := *cx.w.presented
								cx.w.presented = &next
							case "cancel":
								(*platformHandler)(cx.w).Pointer(platform.PointerEvent{
									Phase:  platform.PointerCancel,
									Button: platform.PointerButtonPrimary,
								})
							}
						}).
						Content(Text("Modal Body")))
				}
				return root
			})

			h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 260})
			defer func() {
				if !h.w.closed {
					h.Close()
				}
			}()

			h.do(func() {
				(*platformHandler)(h.w).Pointer(platform.PointerEvent{
					Phase:  platform.PointerDown,
					Button: platform.PointerButtonPrimary,
					X:      10,
					Y:      10,
					Clicks: 1,
				})
			})
			if scrimDismisses != 1 {
				t.Fatalf("scrimDismisses = %d, want 1", scrimDismisses)
			}
			if underDismisses != tc.wantUnder {
				t.Fatalf("underDismisses = %d, want %d", underDismisses, tc.wantUnder)
			}
		})
	}
}

func TestInputStage2ASliderClosureRefreshAndCandidateIsolation(t *testing.T) {
	type ctrlKind string
	const (
		kindSingle ctrlKind = "Slider"
		kindRange  ctrlKind = "RangeSlider"
	)
	type scenario string
	const (
		scSwapModal             scenario = "SwapNoMoveModal"
		scSwapTrayFreeze        scenario = "SwapNoMoveTrayFreeze"
		scSwapMoveModal         scenario = "SwapDragMoveModal"
		scSwapMoveUnmount       scenario = "SwapDragMoveUnmount"
		scSwapToNilModal        scenario = "SwapToNilNoMoveModal"
		scSwapNormalEnd         scenario = "SwapNormalDragEnd"
		scUnmountAfterSwap      scenario = "UnmountAfterSwap"
		scSwapThenDisable       scenario = "SwapThenDisableCommit"
		scSwapAndDisableDirect  scenario = "SwapAndDisableSameCommit"
		scReplaceRealColorPick  scenario = "ReplaceWithRealColorPicker"
		scReplaceGroupWithDrag  scenario = "ReplaceRangeWithRoleGroupDrag"
		scCandidatePanic        scenario = "CandidateBuildPanicPreservesCommitted"
		scCandidatePanicThenEnd scenario = "CandidateBuildPanicThenNormalDragEnd"
		scHideSilent            scenario = "WindowHideRemainsSilent"
	)

	var cases []struct {
		kind ctrlKind
		sc   scenario
	}
	for _, k := range []ctrlKind{kindSingle, kindRange} {
		for _, sc := range []scenario{
			scSwapModal, scSwapTrayFreeze, scSwapMoveModal, scSwapMoveUnmount,
			scSwapToNilModal, scSwapNormalEnd, scUnmountAfterSwap,
			scSwapThenDisable, scSwapAndDisableDirect,
			scReplaceRealColorPick, scReplaceGroupWithDrag,
			scCandidatePanic, scCandidatePanicThenEnd, scHideSilent,
		} {
			if k == kindRange && sc == scReplaceRealColorPick {
				continue
			}
			if k == kindSingle && sc == scReplaceGroupWithDrag {
				continue
			}
			cases = append(cases, struct {
				kind ctrlKind
				sc   scenario
			}{k, sc})
		}
	}

	for _, tc := range cases {
		t.Run(string(tc.kind)+"/"+string(tc.sc), func(t *testing.T) {
			var v1Calls, v2Calls, vBadCalls, fakeGroupDrags int
			var errs []error
			useV2 := false
			useNil := false
			useBad := false
			disabled := false
			panicBuild := false
			unmount := false
			replaceColor := false
			replaceGroup := false
			val := float32(25)
			loVal, hiVal := float32(20), float32(70)
			cpCol := RGB(0xff0000)

			var modalWin *Window
			panicSibling := newView(func(*Cx) Element {
				if panicBuild {
					panic("candidate build abort")
				}
				return Div().ID("sib").Width(10).Height(10)
			})

			v := newView(func(cx *Cx) Element {
				if unmount {
					return Div().ID("root").Width(280).Height(260)
				}
				if replaceColor {
					return Div().ID("root").Width(280).Height(260).Child(
						ColorPicker("cp", cpCol).OnChange(func(_ *Cx, c Color) { cpCol = c }),
					)
				}
				if replaceGroup {
					return Div().ID("root").Width(280).Height(260).Child(
						Div().ID("sl").Width(220).Height(28).Role(RoleGroup).
							OnDrag(func(*Cx, DragEvent) { fakeGroupDrags++ }),
					)
				}
				var ctrl Element
				if tc.kind == kindSingle {
					id := "sl"
					if tc.sc == scReplaceRealColorPick {
						id = "hue"
					}
					sl := Slider(id, val, 0, 100).Width(220).Height(28).Disabled(disabled).
						OnChange(func(_ *Cx, next float32) { val = next })
					switch {
					case useBad:
						sl.OnChangeEnd(func(*Cx, float32) { vBadCalls++ })
					case useNil:
						sl.OnChangeEnd(nil)
					case useV2:
						sl.OnChangeEnd(func(*Cx, float32) { v2Calls++ })
					default:
						sl.OnChangeEnd(func(*Cx, float32) { v1Calls++ })
					}
					ctrl = sl
				} else {
					rs := RangeSlider("sl", loVal, hiVal, 0, 100).Width(220).Height(28).Disabled(disabled).
						OnChange(func(_ *Cx, s, e float32) { loVal, hiVal = s, e })
					switch {
					case useBad:
						rs.OnChangeEnd(func(*Cx, float32, float32) { vBadCalls++ })
					case useNil:
						rs.OnChangeEnd(nil)
					case useV2:
						rs.OnChangeEnd(func(*Cx, float32, float32) { v2Calls++ })
					default:
						rs.OnChangeEnd(func(*Cx, float32, float32) { v1Calls++ })
					}
					ctrl = rs
				}
				if tc.sc == scReplaceRealColorPick {
					return Div().ID("root").Width(280).Height(260).Child(
						Div().ID("cp").Width(240).Height(40).Child(ctrl),
						Embed(panicSibling),
					)
				}
				return Div().ID("root").Width(280).Height(260).Child(ctrl, Embed(panicSibling))
			})

			if tc.sc == scSwapTrayFreeze {
				app := stage1NewApp(t, &frameSpyPlatform{})
				defer app.shutdown()
				tr, err := app.NewTray(TrayOptions{
					Icon:  trayIcon(),
					Panel: &TrayPanelOptions{Width: 280, Height: 260, FitContent: false, Root: v},
				})
				if err != nil {
					t.Fatal(err)
				}
				tr.OpenPanel()
				rt := tr.panel.rt
				rt.produceFrame(true)

				slBounds := rt.presented.windowBounds(rt.presented.byID.get("root/sl"))
				startPt := Point{X: slBounds.X + 40, Y: slBounds.Center().Y}
				ph := (*platformHandler)(rt)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: startPt.X, Y: startPt.Y})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: startPt.X, Y: startPt.Y, Clicks: 1})
				if !rt.interact.primary.gesture.dragStarted {
					t.Fatalf("expected dragStarted=true in tray panel")
				}
				useV2 = true
				rt.invalidate(v)
				rt.produceFrame(true)
				tr.ClosePanel()
				if v1Calls != 0 || v2Calls != 1 || vBadCalls != 0 {
					t.Fatalf("tray close counts = (%d,%d,%d), want (0,1,0)", v1Calls, v2Calls, vBadCalls)
				}
				return
			}

			h := NewHeadless(v, HeadlessOptions{Width: 280, Height: 260})
			h.app.OnError(func(err error) { errs = append(errs, err) })
			defer func() {
				if modalWin != nil {
					modalWin.Close()
				}
				h.Close()
			}()

			targetID := "root/sl"
			if tc.sc == scReplaceRealColorPick {
				targetID = "root/cp/hue"
			}
			slBounds := mustBounds(t, h, targetID)
			startPt := Point{X: slBounds.X + 40, Y: slBounds.Center().Y}
			movePt := Point{X: slBounds.X + 90, Y: slBounds.Center().Y}
			endPt := Point{X: slBounds.X + 120, Y: slBounds.Center().Y}
			openModal := func() {
				modalWin = h.app.OpenWindow(WindowOptions{
					Title: "SliderModal", Width: 160, Height: 100,
					Kind: WindowKindDialog, Modal: WindowModalityApplication,
				}, emptyView())
			}

			var failMsg string
			h.do(func() {
				ph := (*platformHandler)(h.w)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: startPt.X, Y: startPt.Y})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: startPt.X, Y: startPt.Y, Clicks: 1})
				if !h.w.interact.primary.gesture.dragStarted {
					failMsg = fmt.Sprintf("expected dragStarted=true after PointerDown on %s", tc.kind)
					return
				}

				switch tc.sc {
				case scSwapModal:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					openModal()
				case scSwapMoveModal:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: movePt.X, Y: movePt.Y})
					// Verify fallback freeze (prevFrame == nil) invokes the DragMove-refreshed callback (v2).
					frozen, ok, handled := h.w.freezeDragEndForUnlock(targetID, h.w.interact.primary.gesture, nil, nil, false)
					if !ok || !handled {
						failMsg = fmt.Sprintf("expected fallback freeze after DragMove, got ok=%v handled=%v", ok, handled)
						return
					}
					h.w.dispatchFrozenDragEnd(frozen, 0, false)
					if v1Calls != 0 || v2Calls != 1 {
						failMsg = fmt.Sprintf("DragMove fallback freeze invoked wrong callback: v1=%d v2=%d", v1Calls, v2Calls)
						return
					}
					v2Calls = 0
					openModal()
				case scSwapMoveUnmount:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: movePt.X, Y: movePt.Y})
					unmount = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
				case scSwapToNilModal:
					useNil = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					openModal()
				case scSwapNormalEnd:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: endPt.X, Y: endPt.Y, Clicks: 1})
				case scUnmountAfterSwap:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					unmount = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
				case scSwapThenDisable:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					disabled = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
				case scSwapAndDisableDirect:
					useV2 = true
					disabled = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
				case scReplaceRealColorPick:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					replaceColor = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					if h.w.captureID() != "" {
						failMsg = fmt.Sprintf("ColorPicker replacement retained captureID %q", h.w.captureID())
						return
					}
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: movePt.X, Y: movePt.Y})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: endPt.X, Y: endPt.Y, Clicks: 1})
				case scReplaceGroupWithDrag:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					replaceGroup = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					if h.w.captureID() != "" {
						failMsg = fmt.Sprintf("RoleGroup replacement retained captureID %q", h.w.captureID())
						return
					}
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: movePt.X, Y: movePt.Y})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: endPt.X, Y: endPt.Y, Clicks: 1})
				case scCandidatePanic, scCandidatePanicThenEnd:
					useBad = true
					panicBuild = true
					h.w.invalidate(v)
					h.w.invalidate(panicSibling)
					h.w.produceFrame(true)
					if len(errs) != 1 {
						failMsg = fmt.Sprintf("expected 1 candidate panic error, got %v", errs)
						return
					}
					// Verify committed frame did not mutate to vBad during failed candidate lowerSlider/lowerRange.
					n := h.w.presented.byID.get(targetID)
					if tc.kind == kindSingle && n.slider.onEndSingle == nil {
						failMsg = "missing committed slider.onEndSingle"
						return
					}
					if tc.sc == scCandidatePanic {
						openModal()
					} else {
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: movePt.X, Y: movePt.Y})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: endPt.X, Y: endPt.Y, Clicks: 1})
					}
				case scHideSilent:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					h.Window().Hide()
				}
			})
			if failMsg != "" {
				t.Fatal(failMsg)
			}

			switch tc.sc {
			case scSwapModal, scSwapMoveModal, scSwapMoveUnmount, scSwapNormalEnd,
				scUnmountAfterSwap, scSwapThenDisable, scReplaceRealColorPick, scReplaceGroupWithDrag:
				if v1Calls != 0 || v2Calls != 1 || vBadCalls != 0 || fakeGroupDrags != 0 {
					t.Fatalf("unexpected callback counts: v1=%d v2=%d vBad=%d fakeGroup=%d (want 0, 1, 0, 0)",
						v1Calls, v2Calls, vBadCalls, fakeGroupDrags)
				}
			case scSwapToNilModal, scHideSilent:
				if v1Calls != 0 || v2Calls != 0 || vBadCalls != 0 {
					t.Fatalf("expected suppressed callback, got v1=%d v2=%d vBad=%d", v1Calls, v2Calls, vBadCalls)
				}
			case scSwapAndDisableDirect, scCandidatePanic, scCandidatePanicThenEnd:
				if v1Calls != 1 || v2Calls != 0 || vBadCalls != 0 {
					t.Fatalf("expected preserved v1 callback, got v1=%d v2=%d vBad=%d", v1Calls, v2Calls, vBadCalls)
				}
			}
		})
	}
}
