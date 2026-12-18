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
		for _, btn := range []platform.MouseButton{platform.ButtonLeft, platform.ButtonMiddle, platform.ButtonRight} {
			var failMsg string
			h.do(func() {
				sheetOpen = false
				popOpen = false
				aOuterLeaves = 0
				h.w.invalidate(v)
				h.w.produceFrame(true)

				ph := (*platformHandler)(h.w)
				ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
				ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
				h.w.setTooltip("root/aWrap")

				// Open Sheet + Popover after wvA capture is armed so the initial press on wvA does not dismiss them.
				sheetOpen = true
				popOpen = true
				sheetDismisses = 0
				popDismisses = 0
				h.w.invalidate(v)
				h.w.produceFrame(true)
				cw.resetForwarded()

				plan := h.w.planPointerDown(h.w.presented, wvBPt, platform.PointerEvent{Kind: platform.PointerDown, Button: btn, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
				if !plan.hostConflict {
					failMsg = fmt.Sprintf("btn=%v: expected hostConflict=true, got plan=%+v", btn, plan)
					return
				}

				ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: btn, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})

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
				ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			})
			if failMsg != "" {
				t.Fatal(failMsg)
			}
			h.Settle()
		}

		// Non-conflict matrix while wvA still holds capture.
		type nonConflictCase struct {
			name         string
			button       platform.MouseButton
			point        func(f *frame) (Point, string)
			wantKind     pointerDownKind
			wantTitleBar bool
			verify       func() string
		}
		cases := []nonConflictCase{
			{
				name:     "RightContextMenu",
				button:   platform.ButtonRight,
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
				button:   platform.ButtonRight,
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
				button:   platform.ButtonLeft,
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
				button:   platform.ButtonMiddle,
				point:    func(*frame) (Point, string) { return midPt, "" },
				wantKind: downMiddleTarget,
				verify: func() string {
					if h.w.interact.middlePress != "root/midBox" {
						return fmt.Sprintf("middlePress = %q, want root/midBox", h.w.interact.middlePress)
					}
					(*platformHandler)(h.w).Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonMiddle, X: midPt.X, Y: midPt.Y, Clicks: 1})
					if midCalls != 1 {
						return fmt.Sprintf("midCalls = %d, want 1", midCalls)
					}
					return ""
				},
			},
			{
				name:         "LeftTitleBarDrag",
				button:       platform.ButtonLeft,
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
				button:   platform.ButtonRight,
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
				button: platform.ButtonLeft,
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
						for _, c := range n.children {
							if walk(c) {
								return true
							}
						}
						return false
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
					ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: aCenter.X, Y: aCenter.Y})
					ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: aCenter.X, Y: aCenter.Y, Clicks: 1})
					cw.resetForwarded()

					ev := platform.PointerEvent{Kind: platform.PointerDown, Button: tc.button, X: pt.X, Y: pt.Y, Clicks: 1}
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
					if tc.button == platform.ButtonLeft {
						ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
					}
					ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: aCenter.X, Y: aCenter.Y, Clicks: 1})
				})
				if failMsg != "" {
					t.Fatal(failMsg)
				}
				h.Settle()
			})
		}
		noErrors(t, h)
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
		ev := platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: btnPt.X, Y: btnPt.Y, Clicks: 1}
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
	cases := []struct {
		name           string
		btn            platform.MouseButton
		action         string // "close", "hide", "revoke", "frameswap", "cancel", "cancelOther", "normal"
		wantUnderCount int
	}{
		{"CloseTopLeft", platform.ButtonLeft, "close", 0},
		{"HideTopLeft", platform.ButtonLeft, "hide", 0},
		{"RevokeTopLeft", platform.ButtonLeft, "revoke", 0},
		{"FrameSwapTopLeft", platform.ButtonLeft, "frameswap", 0},
		{"CancelSameButtonLeft", platform.ButtonLeft, "cancel", 0},
		{"CancelOtherButtonLeft", platform.ButtonLeft, "cancelOther", 1},
		{"NormalBothDismissLeft", platform.ButtonLeft, "normal", 1},
		{"CloseTopRight", platform.ButtonRight, "close", 0},
		{"HideTopRight", platform.ButtonRight, "hide", 0},
		{"RevokeTopRight", platform.ButtonRight, "revoke", 0},
		{"FrameSwapTopRight", platform.ButtonRight, "frameswap", 0},
		{"CancelSameButtonRight", platform.ButtonRight, "cancel", 0},
		{"CancelOtherButtonRight", platform.ButtonRight, "cancelOther", 1},
		{"NormalBothDismissRight", platform.ButtonRight, "normal", 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			underDismisses := 0
			topDismisses := 0
			underOpen := true
			topOpen := true

			v := newView(func(*Cx) Element {
				root := Div().ID("root").Width(320).Height(240).Child(
					Div().ID("outside").Width(80).Height(40),
				)
				if underOpen {
					root.Child(Popover("under").AnchorRect(Rect{X: 120, Y: 20, Width: 80, Height: 60}).
						OnDismiss(func(*Cx) {
							underOpen = false
							underDismisses++
						}).
						Content(Div().ID("under-body").Width(80).Height(60)))
				}
				if topOpen {
					root.Child(Popover("top").AnchorRect(Rect{X: 120, Y: 100, Width: 80, Height: 60}).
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
									Kind:   platform.PointerCancel,
									Button: tc.btn,
								})
							case "cancelOther":
								other := platform.ButtonRight
								if tc.btn == platform.ButtonRight {
									other = platform.ButtonLeft
								}
								(*platformHandler)(cx.w).Pointer(platform.PointerEvent{
									Kind:   platform.PointerCancel,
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

			outsidePt := mustBounds(t, h, "root/outside").Center()
			h.do(func() {
				ph := (*platformHandler)(h.w)
				ph.Pointer(platform.PointerEvent{
					Kind:   platform.PointerDown,
					Button: tc.btn,
					X:      outsidePt.X,
					Y:      outsidePt.Y,
					Clicks: 1,
				})
			})
			if topDismisses != 1 {
				t.Fatalf("topDismisses = %d, want 1", topDismisses)
			}
			if underDismisses != tc.wantUnderCount {
				t.Fatalf("underDismisses = %d, want %d", underDismisses, tc.wantUnderCount)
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
		scSwapModal        scenario = "SwapNoMoveModal"
		scSwapTrayFreeze   scenario = "SwapNoMoveTrayFreeze"
		scSwapToNilModal   scenario = "SwapToNilNoMoveModal"
		scSwapNormalEnd    scenario = "SwapNormalDragEnd"
		scUnmountAfterSwap scenario = "UnmountAfterSwap"
		scReplaceNonSlider scenario = "ReplaceWithNonSliderFallback"
		scCandidatePanic   scenario = "CandidateBuildPanicPreservesCommitted"
		scHideSilent       scenario = "WindowHideRemainsSilent"
	)

	var cases []struct {
		kind ctrlKind
		sc   scenario
	}
	for _, k := range []ctrlKind{kindSingle, kindRange} {
		for _, sc := range []scenario{
			scSwapModal, scSwapTrayFreeze, scSwapToNilModal, scSwapNormalEnd,
			scUnmountAfterSwap, scReplaceNonSlider, scCandidatePanic, scHideSilent,
		} {
			if k == kindRange && sc == scReplaceNonSlider {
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
			var v1Calls, v2Calls, vBadCalls int
			var errs []error
			useV2 := false
			useNil := false
			useBad := false
			panicBuild := false
			unmount := false
			replaceColor := false
			val := float32(25)
			loVal, hiVal := float32(20), float32(70)

			var modalWin *Window
			v := newView(func(cx *Cx) Element {
				if unmount {
					return Div().ID("root").Width(280).Height(120)
				}
				if replaceColor {
					d := Div().ID("sl").Width(220).Height(28).Role(RoleSlider)
					d.slider = &sliderSpec{value: 10, min: 0, max: 100}
					return Div().ID("root").Width(280).Height(120).Child(d)
				}
				var ctrl Element
				if tc.kind == kindSingle {
					sl := Slider("sl", val, 0, 100).Width(220).Height(28).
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
					rs := RangeSlider("sl", loVal, hiVal, 0, 100).Width(220).Height(28).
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
				if panicBuild {
					panic("candidate build abort")
				}
				return Div().ID("root").Width(280).Height(120).Child(ctrl)
			})

			if tc.sc == scSwapTrayFreeze {
				app := stage1NewApp(t, &frameSpyPlatform{})
				defer app.shutdown()
				tr, err := app.NewTray(TrayOptions{
					Icon:  trayIcon(),
					Panel: &TrayPanelOptions{Width: 280, Height: 120, FitContent: false, Root: v},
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
				ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: startPt.X, Y: startPt.Y})
				ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: startPt.X, Y: startPt.Y, Clicks: 1})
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

			h := NewHeadless(v, HeadlessOptions{Width: 280, Height: 120})
			h.app.OnError(func(err error) { errs = append(errs, err) })
			defer func() {
				if modalWin != nil {
					modalWin.Close()
				}
				h.Close()
			}()

			slBounds := mustBounds(t, h, "root/sl")
			startPt := Point{X: slBounds.X + 40, Y: slBounds.Center().Y}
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
				ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: startPt.X, Y: startPt.Y})
				ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: startPt.X, Y: startPt.Y, Clicks: 1})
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
				case scSwapToNilModal:
					useNil = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					openModal()
				case scSwapNormalEnd:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: endPt.X, Y: endPt.Y, Clicks: 1})
				case scUnmountAfterSwap:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					unmount = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
				case scReplaceNonSlider:
					replaceColor = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					openModal()
				case scCandidatePanic:
					useBad = true
					panicBuild = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					if len(errs) != 1 {
						failMsg = fmt.Sprintf("expected 1 candidate panic error, got %v", errs)
						return
					}
					openModal()
				case scHideSilent:
					useV2 = true
					h.w.invalidate(v)
					h.w.produceFrame(true)
					h.w.hideSelf()
				}
			})
			if failMsg != "" {
				t.Fatal(failMsg)
			}

			switch tc.sc {
			case scSwapModal, scSwapNormalEnd, scUnmountAfterSwap:
				if v1Calls != 0 || v2Calls != 1 || vBadCalls != 0 {
					t.Fatalf("unexpected callback counts: v1=%d v2=%d vBad=%d (want 0, 1, 0)", v1Calls, v2Calls, vBadCalls)
				}
			case scSwapToNilModal, scHideSilent:
				if v1Calls != 0 || v2Calls != 0 || vBadCalls != 0 {
					t.Fatalf("expected suppressed callback, got v1=%d v2=%d vBad=%d", v1Calls, v2Calls, vBadCalls)
				}
			case scReplaceNonSlider, scCandidatePanic:
				if v1Calls != 1 || v2Calls != 0 || vBadCalls != 0 {
					t.Fatalf("expected preserved v1 callback, got v1=%d v2=%d vBad=%d", v1Calls, v2Calls, vBadCalls)
				}
			}
		})
	}
}
