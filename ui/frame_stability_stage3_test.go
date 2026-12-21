package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type stage3HostEvent struct {
	kind string
	id   string
	ev   platform.PointerEvent
	ime  platform.HostIMEEvent
}

type stage3TestWindow struct {
	fakeTrayPanelWindow
	frameRequests int
	events        []stage3HostEvent
	syncedHosts   [][]string
	textInputs    []*platform.TextInput
	onSetAX       func(*platform.AXNode)
	onHostPtr     func(string, platform.PointerEvent)
	onHostCmd     func(string, any)
}

func (w *stage3TestWindow) RequestFrame() {
	w.frameRequests++
}

func (w *stage3TestWindow) PublishesAccessibility() bool {
	return w.onSetAX != nil
}

func (w *stage3TestWindow) SetAccessibility(root *platform.AXNode) {
	if w.onSetAX != nil {
		w.onSetAX(root)
	}
}

func (w *stage3TestWindow) SetTextInput(s *platform.TextInput) {
	if s == nil {
		w.textInputs = append(w.textInputs, nil)
		return
	}
	cp := *s
	w.textInputs = append(w.textInputs, &cp)
}

func (w *stage3TestWindow) SupportsHost(kind platform.HostKind) bool {
	return kind == platform.HostWebView
}

func (w *stage3TestWindow) HostIsComposited(kind platform.HostKind) bool {
	return kind == platform.HostWebView
}

func (w *stage3TestWindow) SyncHosts(specs []platform.HostSpec) {
	ids := make([]string, len(specs))
	for i, s := range specs {
		ids[i] = s.ID
	}
	w.syncedHosts = append(w.syncedHosts, ids)
}

func (w *stage3TestWindow) HostPointer(id string, ev platform.PointerEvent) bool {
	w.events = append(w.events, stage3HostEvent{kind: "ptr", id: id, ev: ev})
	if w.onHostPtr != nil {
		w.onHostPtr(id, ev)
	}
	return true
}

func (w *stage3TestWindow) HostScroll(string, platform.ScrollEvent) bool { return false }

func (w *stage3TestWindow) HostKey(string, platform.KeyEvent) bool { return false }

func (w *stage3TestWindow) HostIME(id string, ev platform.HostIMEEvent) bool {
	w.events = append(w.events, stage3HostEvent{kind: "ime", id: id, ime: ev})
	return true
}

func (w *stage3TestWindow) HostCommand(id string, cmd any) error {
	if w.onHostCmd != nil {
		w.onHostCmd(id, cmd)
	}
	return nil
}

func (w *stage3TestWindow) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }

type stage3TestPlatform struct {
	fakeTrayPanelPlatform
	testWins []*stage3TestWindow
	nextWin  func(*stage3TestWindow)
}

func (p *stage3TestPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &stage3TestWindow{fakeTrayPanelWindow: fakeTrayPanelWindow{handler: h}}
	if p.nextWin != nil {
		p.nextWin(w)
	}
	p.testWins = append(p.testWins, w)
	p.wins = append(p.wins, &w.fakeTrayPanelWindow)
	return w, nil
}

func TestStage3InteractionLedgerAndButtonIsolation(t *testing.T) {
	t.Run("Coexisting_left_UI_and_right_Host_cancel_isolates_by_button", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		var dragPhases []DragPhase
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("drag").Width(120).Height(40).OnDrag(func(_ *Cx, e DragEvent) {
					dragPhases = append(dragPhases, e.Phase)
				}),
				WebView("wv").Width(120).Height(40),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, compositedHost: cw})
		defer h.Close()

		h.do(func() {
			dragPt := elementCenter(t, h.w, "root/drag")
			wvPt := elementCenter(t, h.w, "root/wv")

			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: dragPt.X, Y: dragPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: wvPt.X, Y: wvPt.Y, Button: platform.PointerButtonSecondary, Clicks: 1})

			if h.w.captureID() != "root/drag" || !h.w.interact.hasActiveHostCapture() ||
				h.w.interact.host.captureBtn != platform.PointerButtonSecondary ||
				!h.w.interact.primary.downButtons.has(platform.PointerButtonPrimary) ||
				!h.w.interact.primary.downButtons.has(platform.PointerButtonSecondary) {
				t.Fatalf("unexpected coexisting ledger state: cap=%q host=%+v down=%#x",
					h.w.captureID(), h.w.interact.host, h.w.interact.primary.downButtons)
			}

			// Canceling right button retires only right host capture while keeping left UI capture intact.
			planR := h.w.retireButtonCaptureInternal(platform.PointerButtonSecondary)
			h.w.applyTeardownPaintOnly(&planR)
			if h.w.captureID() != "root/drag" || h.w.interact.hasActiveHostCapture() ||
				h.w.interact.hostMatchedCaptureID() != "" {
				t.Fatalf("right button cancel damaged left UI or left stale host: cap=%q host=%+v",
					h.w.captureID(), h.w.interact.host)
			}

			// Re-establish right host capture, then retire left button cleanly without touching right host.
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: wvPt.X, Y: wvPt.Y, Button: platform.PointerButtonSecondary, Clicks: 1})
			planL := h.w.retireButtonCaptureInternal(platform.PointerButtonPrimary)
			h.w.applyTeardownPaintOnly(&planL)
			if h.w.captureID() != "" || !h.w.interact.hasActiveHostCapture() ||
				h.w.interact.host.captureID != "root/wv" || len(dragPhases) != 1 {
				t.Fatalf("left button cancel leaked capture or damaged host or fired DragEnd: cap=%q host=%+v phases=%v",
					h.w.captureID(), h.w.interact.host, dragPhases)
			}
		})
	})

	t.Run("Activate_after_flush_abort_hide_clears_retained_host_and_downButtons", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		step := 0
		errs := 0
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyF5 {
					step = 1
					return true
				}
				return false
			})
			if step == 0 {
				return col.Child(
					Div().ID("btn").Width(120).Height(40).OnClick(func(*Cx) {}),
					WebView("wv").Width(120).Height(40),
				)
			}
			return col.Child(Div().ID("dup"), Div().ID("dup"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, compositedHost: cw})
		defer h.Close()

		h.do(func() {
			btnPt := elementCenter(t, h.w, "root/btn")
			wvPt := elementCenter(t, h.w, "root/wv")
			h.app.OnError(func(error) {
				errs++
				h.Window().Hide()
			})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: wvPt.X, Y: wvPt.Y, Button: platform.PointerButtonSecondary, Clicks: 1})
			sendDiscreteKey(h.w, "f5", platform.ModCmd, false)
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})

			if errs == 0 || !h.w.hidden || h.w.interact.hostMatchedCaptureID() != "root/wv" ||
				h.w.interact.primary.downButtons.has(platform.PointerButtonPrimary) ||
				!h.w.interact.primary.downButtons.has(platform.PointerButtonSecondary) {
				t.Fatalf("flush-abort hide did not retain right host bit only: errs=%d hidden=%v host=%+v down=%#x",
					errs, h.w.hidden, h.w.interact.host, h.w.interact.primary.downButtons)
			}

			step = 0
			h.Window().Activate()
			if h.w.interact.hostMatchedCaptureID() != "" || h.w.interact.primary.downButtons != 0 {
				t.Fatalf("Activate did not clear retained host match / downButtons: host=%+v down=%#x",
					h.w.interact.host, h.w.interact.primary.downButtons)
			}
		})
	})
}

func TestStage3PureStage1RetireZeroSideEffectsAndDirectTeardown(t *testing.T) {
	reasons := []retireReason{
		retireHide,
		retireDeactivate,
		retireModalBlock,
		retireTrayFreeze,
		retireClose,
		retireCaptureLost,
		retireTitleBarTakeover,
		retireCompletionReplace,
	}

	for _, r := range reasons {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)

		var splitEnd, sliderEnd, dragEnd, leaveCalls int
		win := app.OpenWindow(WindowOptions{Title: "Stage1", Width: 400, Height: 300}, newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Width(400).Height(300).Child(
				Div().ID("hoverbox").Width(380).Height(40).
					OnPointerLeave(func(*Cx) { leaveCalls++ }).
					OnDrag(func(*Cx, DragEvent) { dragEnd++ }),
				Split("sp",
					Pane("a", Div().Width(100).Height(40)).OnResizeEnd(func(*Cx, float32) { splitEnd++ }),
					Pane("b", Div().Width(100).Height(40)).OnResizeEnd(func(*Cx, float32) { splitEnd++ }),
				).Width(380).Height(40),
				Slider("sl", 50, 0, 100).Width(200).OnChangeEnd(func(*Cx, float32) { sliderEnd++ }),
			)
		}))
		rt := win.rt
		sw := p.testWins[0]
		rt.produceFrame(true)

		// Arm slider gesture with token and active unlock lock.
		slNode := rt.presented.byID.get("root/sl")
		if slNode == nil {
			t.Fatal("missing slider node")
		}
		slPt := slNode.bounds.Center()
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X, Y: slPt.Y})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: slPt.X, Y: slPt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X + 10, Y: slPt.Y, Button: platform.PointerButtonPrimary})

		dragEnd = 0
		splitEnd = 0
		sliderEnd = 0
		leaveCalls = 0
		reqsBefore := sw.frameRequests
		eventsBefore := len(sw.events)

		_ = rt.retireAllInternal(r)

		if sw.frameRequests != reqsBefore || len(sw.events) != eventsBefore ||
			dragEnd != 0 || splitEnd != 0 || sliderEnd != 0 || leaveCalls != 0 {
			t.Fatalf("reason %d emitted side effects in Stage 1: reqs=%d->%d events=%d->%d callbacks=(%d,%d,%d,%d)",
				r, reqsBefore, sw.frameRequests, eventsBefore, len(sw.events), dragEnd, splitEnd, sliderEnd, leaveCalls)
		}
		if r != retireDeactivate {
			if rt.captureID() != "" {
				t.Fatalf("reason %d did not clear captureID in Stage 1: %q", r, rt.captureID())
			}
			if st := rt.states["root/sl"]; st != nil {
				if drag, ok := st.comp.(*sliderDragState); st.pressed || (ok && drag != nil) {
					t.Fatalf("reason %d did not unlock slider state in Stage 1: %+v", r, st)
				}
			}
		}

		win.Close()
		app.shutdown()
	}

	t.Run("App_shutdown_leftover_and_Headless_direct_pump_teardown", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)

		// Headless runtime (w.plat == nil) enters shutdown leftover path.
		var w *windowRuntime
		w = newWindowRuntime(app, "leftover", WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Div().ID("d").Width(100).Height(40).OnDrag(func(*Cx, DragEvent) {}),
			)
		}))
		app.windows = append(app.windows, w)
		w.produceFrame(true)
		dNode := w.presentedNode("root/d")
		w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dNode.bounds.X + 10, Y: dNode.bounds.Y + 10})
		w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: dNode.bounds.X + 10, Y: dNode.bounds.Y + 10, Clicks: 1})
		w.interact.textClick = pendingTextClick{
			id:   "root/d",
			stop: app.after(time.Hour, func() {}),
		}
		if app.pendingAfterTimerCount() == 0 || w.captureID() != "root/d" {
			t.Fatalf("precondition failed: timers=%d cap=%q", app.pendingAfterTimerCount(), w.captureID())
		}

		app.shutdown()
		if !w.closed || w.captureID() != "" || len(w.interact.hover.chain) != 0 ||
			w.interact.textClick.id != "" || app.pendingAfterTimerCount() != 0 {
			t.Fatalf("App.shutdown leftover teardown left stale state: closed=%v cap=%q hover=%v tc=%q timers=%d",
				w.closed, w.captureID(), w.interact.hover.chain, w.interact.textClick.id, app.pendingAfterTimerCount())
		}
	})
}

func TestStage3TrayHidePanelPureRetireAndFrozenPayload(t *testing.T) {
	t.Run("HidePanel_sees_completed_Stage1_without_early_callbacks_or_RequestFrame", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var dragEnds, sliderEnds, leaveCalls int
		panelView := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Width(300).Height(220).
				OnPointerLeave(func(*Cx) { leaveCalls++ }).
				Child(
					Div().ID("dragger").Width(280).Height(40).
						OnPointerLeave(func(*Cx) { leaveCalls++ }).
						OnDrag(func(_ *Cx, e DragEvent) {
							if e.Phase == DragEnd {
								dragEnds++
							}
						}),
					Slider("sl", 60, 0, 100).Width(200).
						OnChangeEnd(func(*Cx, float32) { sliderEnds++ }),
				)
		})

		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width: 300, Height: 220, Root: panelView,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.produceFrame(true)

		// Arm slider drag and hover before closing panel.
		slPt := stage1ElementCenter(t, rt, "root/sl")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X, Y: slPt.Y})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: slPt.X, Y: slPt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X + 20, Y: slPt.Y, Button: platform.PointerButtonPrimary})

		sawHideHook := false
		var capInHide, slCompNilInHide bool
		var hoverLenInHide, sliderEndsInHide, leaveInHide, dragEndsInHide int
		fp.onHide = func() {
			sawHideHook = true
			capInHide = rt.captureID() == ""
			st := rt.states["root/sl"]
			_, hasSliderDrag := func() (*sliderDragState, bool) {
				if st == nil {
					return nil, false
				}
				d, ok := st.comp.(*sliderDragState)
				return d, ok && d != nil
			}()
			slCompNilInHide = !hasSliderDrag
			hoverLenInHide = len(rt.interact.hover.chain)
			sliderEndsInHide = sliderEnds
			leaveInHide = leaveCalls
			dragEndsInHide = dragEnds
		}

		tr.ClosePanel()

		if !sawHideHook || !capInHide || !slCompNilInHide || hoverLenInHide != 0 {
			t.Fatalf("Stage 1 did not complete before HidePanel: hook=%v capClear=%v slNil=%v hoverLen=%d",
				sawHideHook, capInHide, slCompNilInHide, hoverLenInHide)
		}
		if sliderEndsInHide != 0 || leaveInHide != 0 || dragEndsInHide != 0 {
			t.Fatalf("Stage 2 callbacks ran prematurely before HidePanel: slEnd=%d leave=%d dragEnd=%d",
				sliderEndsInHide, leaveInHide, dragEndsInHide)
		}
		if sliderEnds != 1 || leaveCalls == 0 {
			t.Fatalf("Stage 2 did not deliver frozen endings after HidePanel: sliderEnds=%d leave=%d", sliderEnds, leaveCalls)
		}
	})

	t.Run("Busy_pendingTrayClose_consumes_frozen_payload_once_and_ignores_stale_reopen", func(t *testing.T) {
		for _, mode := range []string{"busy_consume", "reopen_cancels_payload", "destroy_in_leave_clears_payload", "panic_never_runs_reset"} {
			t.Run(mode, func(t *testing.T) {
				p := &stage3TestPlatform{}
				app := stage1NewApp(t, p)
				defer app.shutdown()

				var tr *Tray
				var gotSliderEnds []float32
				var leaveCalls int
				sliderVal := float32(70)
				triggerCloseInClick := true

				panelView := newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Width(300).Height(220).Child(
						Slider("sl", sliderVal, 0, 100).Step(10).Width(216).
							OnChangeEnd(func(_ *Cx, v float32) {
								gotSliderEnds = append(gotSliderEnds, v)
							}),
						Div().ID("act").Height(40).
							OnPointerLeave(func(*Cx) {
								leaveCalls++
								if mode == "destroy_in_leave_clears_payload" {
									tr.Close()
								}
							}).
							OnClick(func(cx *Cx) {
								if triggerCloseInClick {
									// Arm slider drag on the fly then close panel while busy inside input dispatch.
									slNode := cx.w.presentedNode("root/sl")
									drag := &sliderDragState{
										token:       cx.w.capturePress(slNode),
										values:      [2]float32{70, 0},
										onEndSingle: func(_ *Cx, v float32) { gotSliderEnds = append(gotSliderEnds, v) },
									}
									cx.w.state("root/sl").comp = drag
									cx.w.interact.primary.gesture.dragStarted = true
									cx.w.interact.bindSliderUnlock(drag.token, drag, false)
									cx.w.interact.hover.chain = []string{"root/act", "root"}

									tr.ClosePanel()
									// Change sliderVal AFTER close while still busy: frozen payload must deliver 70, never new val.
									sliderVal = 20
									switch mode {
									case "reopen_cancels_payload":
										tr.OpenPanel()
									case "panic_never_runs_reset":
										panic("tray-busy-boom")
									}
								}
							}),
					)
				})

				var err error
				tr, err = app.NewTray(TrayOptions{
					Icon: trayIcon(),
					Panel: &TrayPanelOptions{
						Width: 300, Height: 220, Root: panelView,
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				tr.OpenPanel()
				rt := tr.panel.rt
				rt.produceFrame(true)

				actPt := stage1ElementCenter(t, rt, "root/act")
				if mode == "panic_never_runs_reset" {
					var caught any
					func() {
						defer func() { caught = recover() }()
						rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: actPt.X, Y: actPt.Y, Clicks: 1})
						rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: actPt.X, Y: actPt.Y, Clicks: 1})
					}()
					if caught != "tray-busy-boom" {
						t.Fatalf("caught panic = %v, want tray-busy-boom", caught)
					}
					if tr.panel.pendingClose != nil ||
						len(gotSliderEnds) != 0 || leaveCalls != 0 {
						t.Fatalf("panic leaked pendingClose payload: close=%+v slEnds=%v leaves=%d",
							tr.panel.pendingClose, gotSliderEnds, leaveCalls)
					}
					return
				}

				rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: actPt.X, Y: actPt.Y, Clicks: 1})
				rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: actPt.X, Y: actPt.Y, Clicks: 1})

				switch mode {
				case "busy_consume":
					if !slices.Equal(gotSliderEnds, []float32{70}) || leaveCalls != 1 {
						t.Fatalf("busy consume delivered wrong frozen payload: slEnds=%v leaves=%d", gotSliderEnds, leaveCalls)
					}
					if tr.panel.pendingClose != nil {
						t.Fatalf("consumed tray close leaked payload: %+v", tr.panel.pendingClose)
					}
				case "reopen_cancels_payload":
					if !tr.PanelOpen() || !slices.Equal(gotSliderEnds, []float32{70}) || leaveCalls != 1 {
						t.Fatalf("reopen did not preserve open or deliver retired close payload: open=%v slEnds=%v leaves=%d",
							tr.PanelOpen(), gotSliderEnds, leaveCalls)
					}
					if tr.panel.pendingClose != nil {
						t.Fatalf("reopen left stale pendingClose payload: %+v", tr.panel.pendingClose)
					}
				case "destroy_in_leave_clears_payload":
					if !rt.closed || leaveCalls != 1 || len(gotSliderEnds) != 0 {
						t.Fatalf("destroy in OnPointerLeave did not truncate SliderEnd: closed=%v leaves=%d slEnds=%v",
							rt.closed, leaveCalls, gotSliderEnds)
					}
				}
			})
		}
	})
}

func TestStage3HostDeliveryModalRecreatedCloseAndPopups(t *testing.T) {
	t.Run("SetAccessibility_reentrant_Close_claims_pending_HostLeave_and_HostIME", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		showWV1 := true
		var wv1 *WebViewHandle
		closeInAX := false
		var win *Window

		p.nextWin = func(tw *stage3TestWindow) {
			tw.onSetAX = func(*platform.AXNode) {
				if closeInAX && wv1 != nil {
					closeInAX = false
					wv1.Close()
				}
			}
		}

		v := newView(func(cx *Cx) Element {
			wv1 = cx.WebView("wv1")
			col := Div().ID("root").Column().Child(Text("main"))
			if showWV1 {
				col.Child(WebView("wv1").Width(120).Height(60).URL("https://example.com/1"))
			}
			return col.Child(WebView("wv2").Width(120).Height(60).URL("https://example.com/2"))
		})
		win = app.OpenWindow(WindowOptions{Title: "Hosts", Width: 300, Height: 200}, v)
		rt := win.rt
		sw := p.testWins[0]
		rt.produceFrame(true)

		st1 := rt.hosts["root/wv1"]
		if st1 == nil {
			t.Fatal("missing host root/wv1")
		}
		rt.interact.setHostHover("root/wv1", st1)
		rt.setFocus("root/wv1", false)
		rt.composing = true
		rt.preedit = "ni"
		rt.preeditCaret = 2

		sw.events = nil
		sw.syncedHosts = nil
		showWV1 = false
		closeInAX = true
		rt.invalidate(v)
		rt.produceFrame(true)

		if rt.hosts["root/wv1"] != nil {
			t.Fatal("wv1 still in rt.hosts after Close inside SetAccessibility")
		}
		for _, ev := range sw.events {
			if ev.id == "root/wv1" {
				t.Fatalf("dead wv1 still received outbound host event after Close inside SetAccessibility: %+v", ev)
			}
		}
		if len(sw.syncedHosts) == 0 || !slices.Equal(sw.syncedHosts[len(sw.syncedHosts)-1], []string{"root/wv2"}) {
			t.Fatalf("SyncHosts after reentrant Close = %v, want final [root/wv2]", sw.syncedHosts)
		}
	})

	t.Run("CancelAllWebPopups_safe_against_reentrant_close_during_iteration", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win *Window
		var wv1, wv2 *WebViewHandle
		v := newView(func(cx *Cx) Element {
			wv1 = cx.WebView("wv1")
			wv2 = cx.WebView("wv2")
			return Div().ID("root").Column().
				Child(WebView("wv1").Width(120).Height(50)).
				Child(WebView("wv2").Width(120).Height(50))
		})
		win = app.OpenWindow(WindowOptions{Title: "Popups", Width: 300, Height: 200}, v)
		rt := win.rt
		sw := p.testWins[0]
		rt.produceFrame(true)
		wv1 = rt.nodeContext(rt.presented.byID.get("root")).WebView("wv1")
		wv2 = rt.nodeContext(rt.presented.byID.get("root")).WebView("wv2")

		// Arm option popups on both hosts; replying to host 1 triggers closing host 2 cleanly.
		st1 := rt.hosts["root/wv1"]
		st2 := rt.hosts["root/wv2"]
		st1.optMenu = &webOptionPopup{reqID: 1, menu: &platform.WebViewOptionMenu{Items: []platform.WebViewOptionItem{{Label: "A"}}}}
		st2.optMenu = &webOptionPopup{reqID: 2, menu: &platform.WebViewOptionMenu{Items: []platform.WebViewOptionItem{{Label: "B"}}}}
		sw.onHostCmd = func(id string, cmd any) {
			if id == "root/wv1" {
				wv2.Close()
			}
		}

		// Also keep wv1 hovered/captured so modal block verifies HostUp -> HostLeave ordering AND safe cancelAllWebPopups iteration.
		rt.interact.setHostHover("root/wv1", st1)
		rt.interact.setHostCapture("root/wv1", st1, platform.PointerButtonSecondary)
		rt.interact.pointerPos = Point{X: 20, Y: 25}
		sw.events = nil

		modal := app.OpenWindow(WindowOptions{Title: "M", Parent: win, Kind: WindowKindDialog, Modal: WindowModalityWindow}, emptyView())
		defer modal.Close()

		var wv1PtrKinds []platform.PointerPhase
		for _, ev := range sw.events {
			if ev.kind == "ptr" && ev.id == "root/wv1" {
				wv1PtrKinds = append(wv1PtrKinds, ev.ev.Phase)
			}
		}
		if len(wv1PtrKinds) < 2 || wv1PtrKinds[0] != platform.PointerUp || wv1PtrKinds[1] != platform.PointerLeave {
			t.Fatalf("modal host delivery order = %v, want PointerUp then PointerLeave", wv1PtrKinds)
		}
		if rt.hosts["root/wv2"] != nil || st1.optMenu != nil || st2.optMenu != nil {
			t.Fatalf("reentrant Close during cancelAllWebPopups left stale host/popup: wv2=%v opt1=%v opt2=%v",
				rt.hosts["root/wv2"], st1.optMenu, st2.optMenu)
		}
		_ = wv1
	})

	t.Run("SameID_config_recreation_silently_clears_hostSession_without_forwarding", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		script := "v1();"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(WebView("wv").Width(160).Height(80).Script(script))
		})
		win := app.OpenWindow(WindowOptions{Title: "Recreate", Width: 320, Height: 240}, v)
		rt := win.rt
		sw := p.testWins[0]
		rt.produceFrame(true)

		wvPt := stage1ElementCenter(t, rt, "root/wv")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvPt.X, Y: wvPt.Y})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvPt.X, Y: wvPt.Y, Clicks: 1})
		oldSt := rt.hosts["root/wv"]
		if !rt.interact.hasActiveHostCapture() || rt.interact.hostHoverID() != "root/wv" {
			t.Fatalf("precondition failed: host=%+v", rt.interact.host)
		}

		sw.events = nil
		script = "v2();"
		rt.invalidate(v)
		rt.produceFrame(true)

		if rt.hosts["root/wv"] == nil || rt.hosts["root/wv"] == oldSt {
			t.Fatalf("config change did not replace *hostState")
		}
		if rt.interact.hasActiveHostCapture() || rt.interact.hostHoverID() != "" {
			t.Fatalf("config recreation did not clear host session silently: host=%+v", rt.interact.host)
		}
		for _, ev := range sw.events {
			if ev.kind == "ptr" {
				t.Fatalf("config recreation forwarded unexpected HostPointer: %+v", ev)
			}
		}
	})
}

func TestStage3WithTempCancelStateAndVerificationClone(t *testing.T) {
	t.Run("withTempCancelState_adopts_on_nested_remount_and_cleans_on_panic", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		showTarget := true
		panicOnEnd := false
		remountOnEnd := false
		var win *Window
		var sawInside bool

		v := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Width(300).Height(200)
			if showTarget {
				col.Child(Div().ID("target").Width(120).Height(40).
					ActiveStyle(func(s *Style) { s.Background(RGB(0x112233)) }).
					OnDrag(func(cx *Cx, e DragEvent) {
						if e.Phase == DragEnd {
							sawInside = cx.w.states["root/target"] != nil && !cx.w.states["root/target"].pressed
							if remountOnEnd {
								showTarget = true
								cx.w.invalidate(cx.view)
								cx.w.produceFrame(true)
							}
							if panicOnEnd {
								panic("cancel-state-boom")
							}
						}
					}))
			}
			return col
		})
		win = app.OpenWindow(WindowOptions{Title: "TempCancel", Width: 300, Height: 200}, v)
		rt := win.rt
		rt.produceFrame(true)

		// 1. Panic path must still delete temporarily installed cancelState.
		pt := stage1ElementCenter(t, rt, "root/target")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X + 8, Y: pt.Y, Button: platform.PointerButtonPrimary})
		showTarget = false
		panicOnEnd = true
		sawInside = false
		rt.invalidate(v)
		var caught any
		func() {
			defer func() { caught = recover() }()
			rt.produceFrame(true)
		}()
		if caught != "cancel-state-boom" || !sawInside || rt.states["root/target"] != nil {
			t.Fatalf("panic path leaked cancelState: caught=%v saw=%v state=%v", caught, sawInside, rt.states["root/target"])
		}

		// 2. Out-of-frame nested commit re-adopting root/target retains states["root/target"]
		// across both dispatchPostCommitDragEnd (legacy path) and dispatchFrozenDragEnd.
		for _, useFrozen := range []bool{false, true} {
			showTarget = true
			panicOnEnd = false
			remountOnEnd = false
			rt.invalidate(v)
			rt.produceFrame(true)

			pt = stage1ElementCenter(t, rt, "root/target")
			rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
			rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X + 8, Y: pt.Y, Button: platform.PointerButtonPrimary})
			savedSt := rt.states["root/target"]
			if savedSt == nil {
				t.Fatal("missing saved element state before unmount")
			}

			showTarget = false
			rt.invalidate(v)
			rt.produceFrame(true)
			if rt.states["root/target"] != nil {
				t.Fatal("expected unmounted target state pruned before deferred cancel delivery")
			}

			remountOnEnd = true
			sawInside = false
			onEnd := func(cx *Cx, e DragEvent) {
				if e.Phase == DragEnd {
					sawInside = cx.w.states["root/target"] != nil && !cx.w.states["root/target"].pressed
					if remountOnEnd {
						showTarget = true
						cx.w.invalidate(v)
						cx.w.produceFrame(true)
					}
				}
			}
			if useFrozen {
				rt.dispatchFrozenDragEnd(frozenDragEnd{
					kind:        frozenDragNode,
					id:          "root/target",
					owner:       v,
					cancelState: savedSt,
					onDrag:      onEnd,
					drag:        DragEvent{Phase: DragEnd},
				}, 0, false)
			} else {
				rt.dispatchPostCommitDragEnd(postCommitEvent{
					kind:        postCommitDragEnd,
					id:          "root/target",
					owner:       v,
					cancelState: savedSt,
					onDrag:      onEnd,
					drag:        DragEvent{Phase: DragEnd},
				})
			}

			if !sawInside || rt.states["root/target"] == nil || rt.presented.byID.get("root/target") == nil {
				t.Fatalf("nested re-adoption (useFrozen=%v) dropped adopted cancelState: saw=%v st=%v presented=%v",
					useFrozen, sawInside, rt.states["root/target"], rt.presented.byID.get("root/target"))
			}
		}
	})

	t.Run("verificationClone_isolates_titleBar_interact_hostPtrs_and_drops_queue_authority", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		win := app.OpenWindow(WindowOptions{Title: "Clone", Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Child(
				WebView("wv").Width(120).Height(60),
				Div().ID("box").Width(80).Height(40),
			)
		}))
		rt := win.rt
		rt.produceFrame(true)

		origSplit := &splitState{drag: splitAdjustment{dividerID: "d", token: 99}}
		stHost := rt.hosts["root/wv"]
		if stHost == nil {
			t.Fatal("missing host state")
		}
		rt.titleBar = &titleBarState{
			moveArmed: true,
			drawn:     [2][]platform.WindowControl{{platform.WindowControlClose}, {platform.WindowControlMinimize}},
		}
		rt.interact.primary = pointerSlot{
			active:      true,
			id:          primaryPointerID,
			downButtons: buttonLeftMask,
			gesture: gestureState{
				token: 99,
				id:    "sp",
				unlock: gestureUnlock{
					kind:  unlockSplit,
					split: origSplit,
				},
			},
		}
		rt.interact.hover.chain = []string{"root/box", "root"}
		rt.interact.dnd = &dndState{src: "root/box", active: true}
		rt.interact.textClick = pendingTextClick{
			id:   "root/box",
			stop: app.after(time.Hour, func() {}),
		}
		rt.interact.setHostHover("root/wv", stHost)
		rt.interact.setHostCapture("root/wv", stHost, platform.PointerButtonPrimary)
		rt.interact.inputCtx = discreteInputCtx{active: true, inFlush: true}
		rt.pendingInputs = []pendingInput{{kind: pendingInputText, text: "abc"}}
		rt.inputDispatchDepth = 1
		rt.trayPanel = &trayPanel{
			tray:         &Tray{app: app},
			pendingClose: &trayCloseSettlement{closeGen: 3},
		}

		clone := rt.verificationClone()

		// Must clear non-observable unlocks, timer stop closures, inputCtx, and queue/dispatch authority.
		if clone.interact.primary.gesture.unlock != (gestureUnlock{}) ||
			clone.interact.textClick.stop != nil ||
			clone.interact.inputCtx != (discreteInputCtx{}) ||
			clone.pendingInputs != nil ||
			clone.inputDispatchDepth != 0 ||
			clone.trayPanel != nil {
			t.Fatalf("verificationClone leaked unlock/stop/authority: cloneInteract=%+v pending=%v depth=%d tray=%v",
				clone.interact, clone.pendingInputs, clone.inputDispatchDepth, clone.trayPanel)
		}

		// Host session pointers must point into clone.hosts, not original w.hosts.
		cloneSt := clone.hosts["root/wv"]
		if cloneSt == nil || cloneSt == stHost ||
			clone.interact.host.hoverSt != cloneSt ||
			clone.interact.host.captureSt != cloneSt {
			t.Fatalf("verificationClone did not remap host session pointers: orig=%p clone=%p hover=%p cap=%p",
				stHost, cloneSt, clone.interact.host.hoverSt, clone.interact.host.captureSt)
		}

		// Mutating clone interact/titleBar must NOT mutate original windowRuntime.
		clone.titleBar.moveArmed = false
		clone.titleBar.drawn[0][0] = platform.WindowControlMaximize
		clone.interact.hover.chain[0] = "mutated"
		clone.interact.dnd.src = "mutated"

		if !rt.titleBar.moveArmed || rt.titleBar.drawn[0][0] != platform.WindowControlClose ||
			rt.interact.hover.chain[0] != "root/box" || rt.interact.dnd.src != "root/box" {
			t.Fatalf("mutating verificationClone polluted original runtime: move=%v drawn=%v chain=%v dnd=%q",
				rt.titleBar.moveArmed, rt.titleBar.drawn, rt.interact.hover.chain, rt.interact.dnd.src)
		}

		if rt.interact.textClick.stop != nil {
			rt.interact.textClick.stop()
		}
		rt.pendingInputs = nil
		rt.inputDispatchDepth = 0
		rt.trayPanel = nil
	})
}
