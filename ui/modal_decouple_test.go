package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type modalAuditPlatform struct {
	s5ModalPlat
	app         *App
	violations  []string
	phaseAHints []string
	auditWins   []*modalAuditWindow
	auditPanels []*modalAuditTrayPanel
}

type modalAuditWindow struct {
	s5ModalWin
	plat *modalAuditPlatform
	name string
}

type modalAuditTrayPanel struct {
	fakeTrayPanel
	plat *modalAuditPlatform
}

func (p *modalAuditPlatform) notePhaseB(op string) {
	if p.app != nil && p.app.syncingModal {
		p.violations = append(p.violations, op+" ran during syncingModal Phase A")
	}
}

func (p *modalAuditPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &modalAuditWindow{
		plat: p,
		name: opts.Title,
	}
	w.handler = h
	p.auditWins = append(p.auditWins, w)
	p.s5Wins = append(p.s5Wins, &w.s5ModalWin)
	p.wins = append(p.wins, &w.stage5ModalFrameSpyWindow)
	p.fakeTrayPanelPlatform.wins = append(p.fakeTrayPanelPlatform.wins, &w.fakeTrayPanelWindow)
	return w, nil
}

func (p *modalAuditPlatform) NewTrayPanel(_ platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	tp := &modalAuditTrayPanel{plat: p}
	tp.handler = h
	tp.opts = opts
	p.auditPanels = append(p.auditPanels, tp)
	p.panels = append(p.panels, &tp.fakeTrayPanel)
	return tp, nil
}

func (w *modalAuditWindow) SetModalBlocked(blocked bool) {
	if w.plat.app != nil && w.plat.app.syncingModal {
		w.plat.phaseAHints = append(w.plat.phaseAHints, "SetModalBlocked:"+w.name)
	}
	w.s5ModalWin.SetModalBlocked(blocked)
}

func (w *modalAuditWindow) SetKeyCapture(on bool) {
	if !on && w.plat.app != nil && w.plat.app.syncingModal {
		w.plat.phaseAHints = append(w.plat.phaseAHints, "SetKeyCapture(false):"+w.name)
	}
	w.s5ModalWin.SetKeyCapture(on)
}

func (w *modalAuditWindow) SetCursor(c platform.Cursor) {
	if c == platform.CursorDefault && w.plat.app != nil && w.plat.app.syncingModal {
		w.plat.phaseAHints = append(w.plat.phaseAHints, "SetCursor(default):"+w.name)
	}
	w.s5ModalWin.SetCursor(c)
}

func (w *modalAuditWindow) SyncHosts(specs []platform.HostSpec) {
	w.plat.notePhaseB("SyncHosts:" + w.name)
	w.s5ModalWin.SyncHosts(specs)
}

func (w *modalAuditWindow) SetTextInput(ti *platform.TextInput) {
	w.plat.notePhaseB("SetTextInput:" + w.name)
	w.s5ModalWin.SetTextInput(ti)
}

func (w *modalAuditWindow) HostPointer(id string, ev platform.PointerEvent) bool {
	w.plat.notePhaseB("HostPointer:" + w.name)
	return true
}

func (w *modalAuditWindow) HostIME(id string, ev platform.HostIMEEvent) bool {
	w.plat.notePhaseB("HostIME:" + w.name)
	return true
}

func (w *modalAuditWindow) HostCommand(id string, cmd any) error {
	w.plat.notePhaseB("HostCommand:" + w.name)
	return nil
}

func (p *modalAuditTrayPanel) HidePanel() {
	p.plat.notePhaseB("HidePanel")
	p.fakeTrayPanel.HidePanel()
}

func TestWindowModalityPhaseDecouple_PhaseAAllowlistNeverCallsProhibitedOutbound(t *testing.T) {
	p := &modalAuditPlatform{}
	app := stage1NewApp(t, p)
	p.app = app
	defer app.shutdown()

	var trayClosedInPhaseA, trayFrozenDuringBlock bool
	var trayDepthDuringBlock int
	var winCaptureDuringBlock string
	popOpen := true

	tr, err := app.NewTray(TrayOptions{
		Icon: trayIcon(),
		Panel: &TrayPanelOptions{
			Width:  220,
			Height: 140,
			Root:   emptyView(),
			OnOpenChange: func(open bool) {
				if !open {
					p.notePhaseB("Tray.OnOpenChange(false)")
				}
			},
		},
	})
	must(t, err)
	tr.OpenPanel()

	win := app.OpenWindow(WindowOptions{Title: "Main", Width: 360, Height: 240}, newView(func(*Cx) Element {
		col := Div().ID("root").Width(360).Height(240).Column().Child(
			Div().ID("rec").RecordKeys(func(*Cx, Keystroke) {}).Child(
				TextField("tf", "hello").Width(160),
			),
			WebView("wv").Width(180).Height(60),
			Slider("sl", 25, 0, 100).Width(180).OnChangeEnd(func(*Cx, float32) {
				p.notePhaseB("Slider.OnChangeEnd")
			}),
		)
		if popOpen {
			col.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 10, Width: 100, Height: 40}).
				OnDismiss(func(*Cx) {
					popOpen = false
					p.notePhaseB("Popover.OnDismiss")
				}).Content(Text("Pop")))
		}
		return col
	}))
	auditWin := p.auditWins[0]
	win.rt.produceFrame(true)

	// Arm focus (TextInput + KeyCapture), active host capture/hover/popup, and slider drag.
	tfPt := stage1ElementCenter(t, win.rt, "root/rec/tf")
	ph := (*platformHandler)(win.rt)
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: tfPt.X, Y: tfPt.Y})
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: tfPt.X, Y: tfPt.Y, Clicks: 1})
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: tfPt.X, Y: tfPt.Y, Clicks: 1})
	win.rt.produceFrame(true)

	slPt := stage1ElementCenter(t, win.rt, "root/sl")
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: slPt.X, Y: slPt.Y})
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: slPt.X, Y: slPt.Y, Clicks: 1})
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: slPt.X + 20, Y: slPt.Y})

	wvSt := win.rt.hosts["root/wv"]
	if wvSt != nil {
		wvSt.optMenu = &webOptionPopup{reqID: 77}
		win.rt.interact.host.hoverID = "root/wv"
		win.rt.interact.host.hoverSt = wvSt
		win.rt.interact.host.captureID = "root/wv"
		win.rt.interact.host.captureSt = wvSt
		win.rt.interact.host.captureBtn = platform.ButtonRight
		win.rt.interact.host.buttons = buttonRightMask
	}

	// Verify in-memory pre-freeze and tray transitionDepth during Phase A SetModalBlocked.
	auditWin.onModalBlocked = func(blocked bool) {
		if blocked {
			trayClosedInPhaseA = !tr.PanelOpen()
			trayFrozenDuringBlock = tr.panel.rt != nil && tr.panel.rt.hidden
			trayDepthDuringBlock = tr.panel.transitionDepth
			winCaptureDuringBlock = win.rt.captureID()
		}
	}

	p.violations = nil
	p.phaseAHints = nil
	m := app.OpenWindow(WindowOptions{Title: "AppModal", Modal: WindowModalityApplication, Width: 200, Height: 120}, emptyView())
	defer m.Close()

	if len(p.violations) > 0 {
		t.Fatalf("Phase A allowlist violated: %v", p.violations)
	}
	if !trayClosedInPhaseA || !trayFrozenDuringBlock || trayDepthDuringBlock <= 0 || winCaptureDuringBlock != "" {
		t.Fatalf("Phase A pre-freeze invariant failed: trayClosed=%v trayFrozen=%v transDepth=%d cap=%q",
			trayClosedInPhaseA, trayFrozenDuringBlock, trayDepthDuringBlock, winCaptureDuringBlock)
	}
	if !slices.Contains(p.phaseAHints, "SetModalBlocked:Main") ||
		!slices.Contains(p.phaseAHints, "SetKeyCapture(false):Main") ||
		!slices.Contains(p.phaseAHints, "SetCursor(default):Main") {
		t.Fatalf("expected Phase A allowlist hints on Main, got %v", p.phaseAHints)
	}
	if tr.panel.transitionDepth != 0 || popOpen || !win.rt.modalBlocked || app.syncingModal || app.modalSync.phaseBActive {
		t.Fatalf("post-sync state mismatch: transDepth=%d popOpen=%v blocked=%v syncing=%v phaseB=%v",
			tr.panel.transitionDepth, popOpen, win.rt.modalBlocked, app.syncingModal, app.modalSync.phaseBActive)
	}
}

func TestWindowModalityPhaseDecouple_CrossWindowNestedCallbacks_1A_1C(t *testing.T) {
	t.Run("OnDragEnd_CloseModal_ProduceFrame_OpenModal", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win1, win2, m1, m2 *Window
		var v1 View
		w1PopOpen := false
		w1PopDismissed := 0
		w2Leaves := 0
		midFrameUnblocked := false
		dragNestedDone := false

		v1 = newView(func(*Cx) Element {
			col := Div().ID("root").Width(280).Height(180).Column().Child(
				Div().ID("drag").Width(160).Height(40).OnDrag(func(_ *Cx, ev DragEvent) {
					if ev.Phase != DragEnd || dragNestedDone {
						return
					}
					dragNestedDone = true
					m1.Close()
					midFrameUnblocked = !win1.rt.modalBlocked && !win1.rt.isModalBlocked()
					w1PopOpen = true
					win1.rt.invalidate(v1)
					win1.rt.produceFrame(true)
					m2 = app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Width: 180, Height: 120}, emptyView())
				}),
			)
			if w1PopOpen {
				col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 60, Width: 100, Height: 40}).
					OnDismiss(func(*Cx) { w1PopOpen = false; w1PopDismissed++ }).
					Content(Text("LatePop")))
			}
			return col
		})
		win1 = app.OpenWindow(WindowOptions{Title: "W1", Width: 280, Height: 180}, v1)
		win2 = app.OpenWindow(WindowOptions{Title: "W2", Width: 280, Height: 180}, newView(func(*Cx) Element {
			return Div().ID("root").Width(280).Height(180).Column().Child(
				Div().ID("hov").Width(120).Height(40).OnPointerLeave(func(*Cx) { w2Leaves++ }),
				WebView("wv").Width(180).Height(80),
			)
		}))
		spy1, spy2 := p.s5Wins[0], p.s5Wins[1]
		win1.rt.produceFrame(true)
		win2.rt.produceFrame(true)

		// Arm drag on W1 and hover on W2.
		dPt := stage1ElementCenter(t, win1.rt, "root/drag")
		ph1 := (*platformHandler)(win1.rt)
		ph1.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dPt.X, Y: dPt.Y})
		ph1.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: dPt.X, Y: dPt.Y, Clicks: 1})
		ph1.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dPt.X + 18, Y: dPt.Y})

		hPt := stage1ElementCenter(t, win2.rt, "root/hov")
		(*platformHandler)(win2.rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: hPt.X, Y: hPt.Y})

		m1 = app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Hidden: true, Width: 180, Height: 120}, emptyView())
		spy1.blockedCalls, spy2.blockedCalls = nil, nil
		m1.Activate()

		if !dragNestedDone || !midFrameUnblocked || m2 == nil {
			t.Fatalf("nested 1A/1C drag flow failed: done=%v midUnblocked=%v m2=%v", dragNestedDone, midFrameUnblocked, m2 != nil)
		}
		if !slices.Equal(spy1.blockedCalls, []bool{true, false, true}) || !slices.Equal(spy2.blockedCalls, []bool{true, false, true}) {
			t.Fatalf("real modal edges not preserved: W1=%v W2=%v, want [true false true]", spy1.blockedCalls, spy2.blockedCalls)
		}
		if w1PopOpen || w1PopDismissed != 1 || w2Leaves != 1 || !win2.rt.lastHosts[0].Disabled {
			t.Fatalf("post-M2 convergence failed: popOpen=%v dis=%d w2Leaves=%d w2HostDisabled=%v",
				w1PopOpen, w1PopDismissed, w2Leaves, win2.rt.lastHosts[0].Disabled)
		}

		m2.Close()
		if !slices.Equal(spy1.blockedCalls, []bool{true, false, true, false}) ||
			!slices.Equal(spy2.blockedCalls, []bool{true, false, true, false}) ||
			win2.rt.lastHosts[0].Disabled {
			t.Fatalf("M2 close unblock mismatch: W1=%v W2=%v hostDisabled=%v",
				spy1.blockedCalls, spy2.blockedCalls, win2.rt.lastHosts[0].Disabled)
		}
	})

	t.Run("OnBlur_Draining_CloseModal_ProduceFrame_OpenModal", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win1, m2 *Window
		var v1 View
		popOpen := false
		popDismissed := 0
		blurRan := false
		phaseInBlur := phaseIdle

		v1 = newView(func(*Cx) Element {
			col := Div().ID("root").Width(280).Height(180).Column().Child(
				TextField("tf1", "a").Width(160),
				TextField("tf2", "b").Width(160),
			)
			if popOpen {
				col.Child(Popover("blur-pop").AnchorRect(Rect{X: 10, Y: 90, Width: 100, Height: 40}).
					OnDismiss(func(*Cx) { popOpen = false; popDismissed++ }).
					Content(Text("BlurPop")))
			}
			return col
		})
		win1 = app.OpenWindow(WindowOptions{Title: "BlurWin", Width: 280, Height: 180}, v1)
		spy1 := p.s5Wins[0]
		win1.rt.produceFrame(true)
		tf1Node := win1.rt.presented.byID.get("root/tf1")
		if tf1Node == nil || tf1Node.tf == nil {
			t.Fatal("missing root/tf1 node")
		}
		tf1Node.tf.onBlur = func(*Cx) bool {
			if blurRan {
				return false
			}
			blurRan = true
			phaseInBlur = win1.rt.commitPhaseKind()
			m1 := app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
			m1.Close()
			popOpen = true
			win1.rt.invalidate(v1)
			win1.rt.produceFrame(true)
			m2 = app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
			return false
		}
		win1.rt.setFocus("root/tf1", false)
		spy1.blockedCalls = nil

		// Moving focus triggers runInternalCommit -> phaseDraining -> OnBlur.
		win1.rt.setFocus("root/tf2", true)
		if m2 != nil {
			defer m2.Close()
		}

		if !blurRan || phaseInBlur != phaseDraining {
			t.Fatalf("OnBlur did not execute in phaseDraining: ran=%v phase=%d", blurRan, phaseInBlur)
		}
		if !slices.Equal(spy1.blockedCalls, []bool{true, false, true}) {
			t.Fatalf("OnBlur nested modal edges = %v, want [true false true]", spy1.blockedCalls)
		}
		if popOpen || popDismissed != 1 || win1.rt.commitPhase != phaseIdle || win1.rt.hasPendingModalSync() {
			t.Fatalf("OnBlur post-commit modal convergence failed: popOpen=%v dis=%d phase=%d pendingQ=%v",
				popOpen, popDismissed, win1.rt.commitPhase, win1.rt.hasPendingModalSync())
		}
	})
}

func TestWindowModalityPhaseDecouple_FIFOOrderNoLIFOInversionAndEpochABA(t *testing.T) {
	t.Run("CloseThenReopen_NoLIFOInversion_SkipsStaleUnblockABA", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var trace []string
		var m1, m2 *Window
		var v2 View
		w2PopOpen := false
		w1Fired := false

		win1 := app.OpenWindow(WindowOptions{Title: "W1", Width: 260, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(160).Child(
				Slider("sl1", 20, 0, 100).Width(200).OnChangeEnd(func(*Cx, float32) {
					trace = append(trace, "W1:dragEnd")
					if w1Fired {
						return
					}
					w1Fired = true
					m1.Close()
					m2 = app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Width: 180, Height: 120}, emptyView())
				}),
			)
		}))
		v2 = newView(func(*Cx) Element {
			col := Div().ID("root").Width(260).Height(160).Column().Child(
				Slider("sl2", 40, 0, 100).Width(200).OnChangeEnd(func(*Cx, float32) {
					trace = append(trace, "W2:dragEnd")
				}),
				WebView("wv2").Width(180).Height(60),
			)
			if w2PopOpen {
				col.Child(Popover("p2").AnchorRect(Rect{X: 10, Y: 10, Width: 90, Height: 30}).
					OnDismiss(func(*Cx) {
						w2PopOpen = false
						trace = append(trace, "W2:dismiss")
					}).Content(Text("P2")))
			}
			return col
		})
		win2 := app.OpenWindow(WindowOptions{Title: "W2", Width: 260, Height: 160}, v2)
		spy2 := p.s5Wins[1]
		win1.rt.produceFrame(true)
		win2.rt.produceFrame(true)

		armSlider := func(rt *windowRuntime, id string) {
			pt := stage1ElementCenter(t, rt, id)
			ph := (*platformHandler)(rt)
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 20, Y: pt.Y})
		}
		armSlider(win1.rt, "root/sl1")
		armSlider(win2.rt, "root/sl2")

		// Mount popover on W2 while drag capture is armed so M1 retires drag and M2 suppresses popover.
		w2PopOpen = true
		win2.rt.invalidate(v2)
		win2.rt.produceFrame(true)

		m1 = app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Hidden: true, Width: 180, Height: 120}, emptyView())
		spy2.syncedHosts = nil
		m1.Activate()
		if m2 != nil {
			defer m2.Close()
		}

		// W2's retirement from M1 must precede W2's suppression under M2, and stale epoch2 unblock must NOT re-enable hosts.
		wantTrace := []string{"W1:dragEnd", "W2:dragEnd", "W2:dismiss"}
		if !slices.Equal(trace, wantTrace) {
			t.Fatalf("FIFO ordering violated: got %v, want %v", trace, wantTrace)
		}
		if hasEnabledHostSync(spy2.syncedHosts) || len(win2.rt.lastHosts) != 1 || !win2.rt.lastHosts[0].Disabled {
			t.Fatalf("stale unblock epoch caused host ABA: synced=%+v last=%+v", spy2.syncedHosts, win2.rt.lastHosts)
		}
		if w2PopOpen || win2.rt.hasPendingModalSync() {
			t.Fatalf("W2 did not settle cleanly: popOpen=%v pending=%v", w2PopOpen, win2.rt.hasPendingModalSync())
		}
	})

	t.Run("CloseOnly_RetireAlwaysRunsBeforeUnblockRestore", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var trace []string
		var m1 *Window
		var v2 View
		w2PopOpen := false

		win1 := app.OpenWindow(WindowOptions{Title: "W1", Width: 260, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(160).Child(
				Slider("sl1", 20, 0, 100).Width(200).OnChangeEnd(func(*Cx, float32) {
					trace = append(trace, "W1:dragEnd")
					m1.Close()
				}),
			)
		}))
		v2 = newView(func(*Cx) Element {
			col := Div().ID("root").Width(260).Height(160).Column().Child(
				Slider("sl2", 40, 0, 100).Width(200).OnChangeEnd(func(*Cx, float32) {
					trace = append(trace, "W2:dragEnd")
				}),
				WebView("wv2").Width(180).Height(60),
			)
			if w2PopOpen {
				col.Child(Popover("p2").AnchorRect(Rect{X: 10, Y: 10, Width: 90, Height: 30}).
					OnDismiss(func(*Cx) {
						w2PopOpen = false
						trace = append(trace, "W2:dismiss")
					}).Content(Text("P2")))
			}
			return col
		})
		win2 := app.OpenWindow(WindowOptions{Title: "W2", Width: 260, Height: 160}, v2)
		win1.rt.produceFrame(true)
		win2.rt.produceFrame(true)

		for _, item := range []struct {
			rt *windowRuntime
			id string
		}{{win1.rt, "root/sl1"}, {win2.rt, "root/sl2"}} {
			pt := stage1ElementCenter(t, item.rt, item.id)
			ph := (*platformHandler)(item.rt)
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 20, Y: pt.Y})
		}

		w2PopOpen = true
		win2.rt.invalidate(v2)
		win2.rt.produceFrame(true)

		m1 = app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Hidden: true, Width: 180, Height: 120}, emptyView())
		m1.Activate()

		// W2's frozen dragEnd still runs unconditionally while stale suppress is skipped (popover stays open).
		if !slices.Equal(trace, []string{"W1:dragEnd", "W2:dragEnd"}) {
			t.Fatalf("transient modal close FIFO mismatch: got %v, want [W1:dragEnd W2:dragEnd]", trace)
		}
		if !w2PopOpen || win2.rt.modalBlocked || win2.rt.lastHosts[0].Disabled {
			t.Fatalf("W2 stale suppress or unblock mismatch: popOpen=%v blocked=%v hostDisabled=%v",
				w2PopOpen, win2.rt.modalBlocked, win2.rt.lastHosts[0].Disabled)
		}
	})
}

func TestWindowModalityPhaseDecouple_InFrameAndHeadlessDeactivateRouting(t *testing.T) {
	t.Run("InterPassOnSizeChange_DefersModalEffectsAndHeadlessSetActive", func(t *testing.T) {
		var m *Window
		var activeEvents []bool
		var activeMidOnSize, leaveMidOnSize, dismissMidOnSize int
		var modalBlockedMidOnSize bool
		popOpen := true
		leaves := 0
		dismisses := 0
		boxW := float32(120)
		opened := false

		v := newView(func(*Cx) Element {
			col := Div().ID("root").Width(280).Height(180).Column().Child(
				Div().ID("sized").Width(boxW).Height(40).
					OnPointerLeave(func(*Cx) { leaves++ }).
					OnSizeChange(func(cx *Cx, _ Size) {
						if opened || boxW < 180 {
							return
						}
						opened = true
						m = cx.App().OpenWindow(WindowOptions{
							Title: "ModalFromSize", Modal: WindowModalityApplication, Width: 180, Height: 120,
						}, emptyView())
						activeMidOnSize = len(activeEvents)
						leaveMidOnSize = leaves
						dismissMidOnSize = dismisses
						modalBlockedMidOnSize = cx.w.modalBlocked
					}),
			)
			if popOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 60, Width: 90, Height: 30}).
					OnDismiss(func(*Cx) { popOpen = false; dismisses++ }).
					Content(Text("P")))
			}
			return col
		})
		h := NewHeadless(v, HeadlessOptions{
			Width:  280,
			Height: 180,
			OnActiveChange: func(cx *Cx) {
				activeEvents = append(activeEvents, cx.Window().Active())
			},
		})
		defer h.Close()

		// Activate the headless window first so modal opening must deactivate it.
		h.do(func() { h.Window().Activate() })
		h.Settle()

		// Arm hover on sized element, then trigger a size change so OnSizeChange opens modal mid-frame.
		pt := mustBounds(t, h, "root/sized").Center()
		h.MoveAt(pt.X, pt.Y)
		h.do(func() {
			activeEvents = nil
			boxW = 200
			h.w.invalidate(v)
		})
		h.Settle()

		if !opened || m == nil {
			t.Fatal("OnSizeChange did not open modal")
		}
		if !modalBlockedMidOnSize || activeMidOnSize != 0 || leaveMidOnSize != 0 || dismissMidOnSize != 0 {
			t.Fatalf("in-frame modal effects ran synchronously inside OnSizeChange: blocked=%v active=%d leave=%d dismiss=%d",
				modalBlockedMidOnSize, activeMidOnSize, leaveMidOnSize, dismissMidOnSize)
		}
		if leaves != 1 || dismisses != 1 || popOpen || h.Active() || !m.rt.winActive.value {
			t.Fatalf("post-commit modal convergence failed: leaves=%d dis=%d popOpen=%v wActive=%v mActive=%v",
				leaves, dismisses, popOpen, h.Active(), m.rt.winActive.value)
		}
		if !slices.Equal(activeEvents, []bool{false}) {
			t.Fatalf("unexpected OnActiveChange sequence: %v, want [false]", activeEvents)
		}
		noErrors(t, h)
	})

	t.Run("BuildingAndDrainingGuardsRouteToPostCommit", func(t *testing.T) {
		for _, mode := range []string{"building", "phaseDraining"} {
			t.Run(mode, func(t *testing.T) {
				var activeEvents []bool
				popOpen := true
				dismisses := 0
				h := NewHeadless(newView(func(*Cx) Element {
					col := Div().ID("root").Width(240).Height(160)
					if popOpen {
						col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
							OnDismiss(func(*Cx) { popOpen = false; dismisses++ }).
							Content(Text("P")))
					}
					return col
				}), HeadlessOptions{
					Width:  240,
					Height: 160,
					OnActiveChange: func(cx *Cx) {
						activeEvents = append(activeEvents, cx.Window().Active())
					},
				})
				defer h.Close()

				h.do(func() { h.Window().Activate() })
				h.Settle()

				var m *Window
				var midDismiss, midActive int
				var midQueued bool
				h.do(func() {
					activeEvents = nil
					m = h.app.OpenWindow(WindowOptions{
						Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100,
					}, emptyView())
					if mode == "building" {
						h.w.building = true
					} else {
						h.w.commitPhase = phaseDraining
					}
					m.Activate()
					midDismiss = dismisses
					midActive = len(activeEvents)
					midQueued = h.w.hasPendingModalSync() && len(h.w.postCommit) > 0
					if mode == "building" {
						h.w.building = false
					} else {
						h.w.commitPhase = phaseIdle
					}
					h.w.drainPostCommit()
				})
				h.Settle()

				if !midQueued || midDismiss != 0 || midActive != 0 {
					t.Fatalf("%s did not defer modal effects to postCommit: queued=%v dis=%d active=%d",
						mode, midQueued, midDismiss, midActive)
				}
				if dismisses != 1 || popOpen || h.Active() || !slices.Equal(activeEvents, []bool{false}) {
					t.Fatalf("%s failed to drain deferred modal effects: dis=%d popOpen=%v active=%v events=%v",
						mode, dismisses, popOpen, h.Active(), activeEvents)
				}
			})
		}
	})
}

func TestWindowModalityPhaseDecouple_ZeroLayerPendingDirtyConverges(t *testing.T) {
	for _, viaDerived := range []bool{false, true} {
		name := "needsFrame"
		if viaDerived {
			name = "pendingDerived"
		}
		t.Run(name, func(t *testing.T) {
			p := &s5ModalPlat{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			var openVal Value[bool]
			derivedOpen := Derive(openVal.Get)
			plainOpen := false
			dismissed := 0
			var m *Window
			var win *Window
			var sawPendingMid bool
			var midRequests int

			win = app.OpenWindow(WindowOptions{Title: "ZeroLayer", Width: 260, Height: 180}, newView(func(cx *Cx) Element {
				showPop := plainOpen
				if viaDerived {
					showPop = derivedOpen.Get(cx)
				}
				col := Div().ID("root").Width(260).Height(180).Child(
					Button("go", "Go").Width(120).Height(36).OnClick(func(cx *Cx) {
						if viaDerived {
							openVal.Set(true)
						} else {
							plainOpen = true
							cx.Notify()
						}
						p.s5Wins[0].frameRequests = 0
						m.Activate()
						sawPendingMid = win.rt.pendingModalDismiss
						midRequests = p.s5Wins[0].frameRequests
					}),
				)
				if showPop {
					col.Child(Popover("late").AnchorRect(Rect{X: 10, Y: 60, Width: 100, Height: 40}).
						OnDismiss(func(*Cx) {
							dismissed++
							plainOpen = false
							openVal.Set(false)
						}).Content(Text("Late")))
				}
				return col
			}))
			spy := p.s5Wins[0]
			win.rt.produceFrame(true)
			if len(win.rt.presented.root.children) != 1 {
				t.Fatalf("expected 0 initial layers, got %d", len(win.rt.presented.root.children)-1)
			}

			m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())
			defer m.Close()

			btnPt := stage1ElementCenter(t, win.rt, "root/go")
			ph := (*platformHandler)(win.rt)
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: btnPt.X, Y: btnPt.Y})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: btnPt.X, Y: btnPt.Y, Clicks: 1})

			if !sawPendingMid || midRequests != 0 {
				t.Fatalf("zero-layer pending dirty did not arm pendingModalDismiss cleanly: pendingMid=%v midReq=%d (totalReq=%d)",
					sawPendingMid, midRequests, spy.frameRequests)
			}
			if dismissed != 1 || win.rt.pendingModalDismiss || len(win.rt.presented.root.children) != 1 {
				t.Fatalf("safe exit did not converge deferred layer: dismissed=%d pending=%v layers=%d",
					dismissed, win.rt.pendingModalDismiss, len(win.rt.presented.root.children)-1)
			}
		})
	}
}

func TestWindowModalityPhaseDecouple_ShowSelfWithoutFocusAlignment(t *testing.T) {
	t.Run("InFrameShowSelfDefersSuppressToPostCommit", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		popOpen := true
		dismissed := 0
		parent := app.OpenWindow(WindowOptions{Title: "P", Width: 260, Height: 160}, emptyView())
		child := app.OpenWindow(WindowOptions{Title: "C", Parent: parent, Width: 220, Height: 140}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(220).Height(140).Child(WebView("wv").Width(160).Height(60))
			if popOpen {
				col.Child(Popover("cp").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) { popOpen = false; dismissed++ }).
					Content(Text("CP")))
			}
			return col
		}))
		parent.rt.produceFrame(true)
		child.rt.produceFrame(true)
		child.Hide()

		m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		defer m.Close()

		child.rt.commitPhase = phaseDraining
		child.rt.showSelfWithoutFocus()
		if dismissed != 0 || !child.rt.hasPendingModalSync() || len(child.rt.postCommit) == 0 {
			t.Fatalf("in-frame showSelfWithoutFocus did not defer suppress: dis=%d hasQ=%v pc=%d",
				dismissed, child.rt.hasPendingModalSync(), len(child.rt.postCommit))
		}
		child.rt.commitPhase = phaseIdle
		child.rt.drainPostCommit()

		if dismissed != 1 || popOpen || child.rt.hasPendingModalSync() || !child.rt.lastHosts[0].Disabled {
			t.Fatalf("showSelfWithoutFocus postCommit drain failed: dis=%d popOpen=%v hasQ=%v hostDisabled=%v",
				dismissed, popOpen, child.rt.hasPendingModalSync(), child.rt.lastHosts[0].Disabled)
		}
	})

	t.Run("DuringSyncingModalPhaseA_RespectsAllowlist", func(t *testing.T) {
		p := &modalAuditPlatform{}
		app := stage1NewApp(t, p)
		p.app = app
		defer app.shutdown()

		popOpen := true
		dismissed := 0
		win := app.OpenWindow(WindowOptions{Title: "W", Width: 220, Height: 140}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(220).Height(140).Child(WebView("wv").Width(160).Height(60))
			if popOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						popOpen = false
						dismissed++
						p.notePhaseB("showSelf.OnDismiss")
					}).Content(Text("P")))
			}
			return col
		}))
		win.rt.produceFrame(true)
		win.Hide()
		m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		defer m.Close()

		p.violations = nil
		app.syncingModal = true
		win.rt.showSelfWithoutFocus()
		app.syncingModal = false
		if len(p.violations) != 0 || dismissed != 0 || !win.rt.hasPendingModalSync() {
			t.Fatalf("showSelfWithoutFocus during syncingModal violated Phase A allowlist: violations=%v dis=%d hasQ=%v",
				p.violations, dismissed, win.rt.hasPendingModalSync())
		}
		app.syncModalState()
		if dismissed != 1 || popOpen || win.rt.hasPendingModalSync() {
			t.Fatalf("subsequent syncModalState did not drain queued showSelf suppress: dis=%d popOpen=%v hasQ=%v",
				dismissed, popOpen, win.rt.hasPendingModalSync())
		}
	})

	t.Run("IdleShowSelfSuppressesImmediately", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		popOpen := true
		dismissed := 0
		win := app.OpenWindow(WindowOptions{Title: "W", Width: 220, Height: 140}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(220).Height(140).Child(WebView("wv").Width(160).Height(60))
			if popOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) { popOpen = false; dismissed++ }).
					Content(Text("P")))
			}
			return col
		}))
		win.rt.produceFrame(true)
		win.Hide()
		m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		defer m.Close()

		win.rt.showSelfWithoutFocus()
		if dismissed != 1 || popOpen || win.rt.hasPendingModalSync() || !win.rt.lastHosts[0].Disabled {
			t.Fatalf("idle showSelfWithoutFocus did not converge immediately: dis=%d popOpen=%v hasQ=%v hostDisabled=%v",
				dismissed, popOpen, win.rt.hasPendingModalSync(), win.rt.lastHosts[0].Disabled)
		}
	})
}

func TestWindowModalityPhaseDecouple_BurstStepsCapFanoutAndLosslessFallback(t *testing.T) {
	p := &s5ModalPlat{}
	app := stage1NewApp(t, p)
	defer app.shutdown()

	var appErrs []error
	app.OnError(func(err error) { appErrs = append(appErrs, err) })

	var m *Window
	var winA, winB *Window
	var vA View
	popAOpen, popBOpen := true, true
	popADismisses, popBDismisses := 0, 0
	keepFanning := true

	vA = newView(func(*Cx) Element {
		col := Div().ID("root").Width(240).Height(160)
		if popAOpen {
			col.Child(Popover("pa").AnchorRect(Rect{X: 10, Y: 10, Width: 90, Height: 30}).
				OnDismiss(func(*Cx) {
					popAOpen = false
					popADismisses++
					if !keepFanning {
						return
					}
					// Shallow-depth fan-out (2x syncModalState per callback) tests burstSteps cap.
					m.Hide()
					m.Activate()
					m.Hide()
					popAOpen = true
					winA.rt.invalidate(vA)
					winA.rt.produceFrame(true)
					m.Activate()
				}).Content(Text("PA")))
		}
		return col
	})
	winA = app.OpenWindow(WindowOptions{Title: "A", Width: 240, Height: 160}, vA)
	winB = app.OpenWindow(WindowOptions{Title: "B", Width: 240, Height: 160}, newView(func(*Cx) Element {
		col := Div().ID("root").Width(240).Height(160)
		if popBOpen {
			col.Child(Popover("pb").AnchorRect(Rect{X: 10, Y: 10, Width: 90, Height: 30}).
				OnDismiss(func(*Cx) {
					popBOpen = false
					popBDismisses++
				}).Content(Text("PB")))
		}
		return col
	}))
	spyA, spyB := p.s5Wins[0], p.s5Wins[1]
	winA.rt.produceFrame(true)
	winB.rt.produceFrame(true)

	m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())
	defer m.Close()

	p.posts = nil
	m.Activate()

	if popADismisses == 0 || popADismisses > maxModalBurstSteps {
		t.Fatalf("fan-out was not bounded by burstSteps: popADismisses=%d", popADismisses)
	}
	if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), "modal state sync exceeded") {
		t.Fatalf("expected exactly 1 deduplicated cap error, got %d: %v", len(appErrs), appErrs)
	}
	if !app.modalSync.drainPosted || len(p.posts) != 1 {
		t.Fatalf("expected exactly 1 deduplicated fallback Post: drainPosted=%v posts=%d",
			app.modalSync.drainPosted, len(p.posts))
	}
	// Phase A still committed modalBlocked atomically on the capped step.
	if !winA.rt.modalBlocked || !spyA.modalBlocked || !winB.rt.modalBlocked || !spyB.modalBlocked {
		t.Fatalf("capped step did not preserve Phase A atomic block state: A=(%v,%v) B=(%v,%v)",
			winA.rt.modalBlocked, spyA.modalBlocked, winB.rt.modalBlocked, spyB.modalBlocked)
	}
	if !winA.rt.pendingModalDismiss || !winB.rt.pendingModalDismiss {
		t.Fatalf("capped fallback did not arm pendingModalDismiss: A=%v B=%v",
			winA.rt.pendingModalDismiss, winB.rt.pendingModalDismiss)
	}
	if app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 || app.modalSync.burstWarned {
		t.Fatalf("outermost burst counters did not reset: depth=%d steps=%d warned=%v",
			app.modalSync.burstDepth, app.modalSync.burstSteps, app.modalSync.burstWarned)
	}

	// Running the posted fallback converges all deferred layers and clears drainPosted.
	keepFanning = false
	posts := slices.Clone(p.posts)
	p.posts = nil
	for _, fn := range posts {
		fn()
	}
	if app.modalSync.drainPosted || popAOpen || popBOpen || popBDismisses != 1 ||
		winA.rt.pendingModalDismiss || winB.rt.pendingModalDismiss ||
		winA.rt.hasPendingModalSync() || winB.rt.hasPendingModalSync() {
		t.Fatalf("fallback Post failed to converge losslessly: posted=%v popOpen=(%v,%v) bDis=%d pending=(%v,%v) q=(%v,%v)",
			app.modalSync.drainPosted, popAOpen, popBOpen, popBDismisses,
			winA.rt.pendingModalDismiss, winB.rt.pendingModalDismiss,
			winA.rt.hasPendingModalSync(), winB.rt.hasPendingModalSync())
	}
}

func TestWindowModalityPhaseDecouple_PreRetiredStackCapAndSlowPathSpill(t *testing.T) {
	for _, count := range []int{16, 17} {
		name := "cap_16"
		if count == 17 {
			name = "spill_17"
		}
		t.Run(name, func(t *testing.T) {
			p := &s5ModalPlat{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			wins := make([]*Window, count)
			leaves := 0
			for i := range count {
				wins[i] = app.OpenWindow(WindowOptions{Title: "W", Width: 160, Height: 100}, newView(func(*Cx) Element {
					return Div().ID("root").Width(160).Height(100).Child(
						Div().ID("hov").Width(80).Height(40).OnPointerLeave(func(*Cx) { leaves++ }),
					)
				}))
				wins[i].rt.produceFrame(true)
				pt := stage1ElementCenter(t, wins[i].rt, "root/hov")
				(*platformHandler)(wins[i].rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
			}

			m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
			for i, w := range wins {
				if !w.rt.modalBlocked || !p.s5Wins[i].modalBlocked {
					t.Fatalf("win %d not blocked: rt=%v spy=%v", i, w.rt.modalBlocked, p.s5Wins[i].modalBlocked)
				}
			}
			if leaves != count {
				t.Fatalf("retired hover leaves = %d, want %d", leaves, count)
			}
			m.Close()
			for i, w := range wins {
				if w.rt.modalBlocked || p.s5Wins[i].modalBlocked {
					t.Fatalf("win %d still blocked after close: rt=%v spy=%v", i, w.rt.modalBlocked, p.s5Wins[i].modalBlocked)
				}
			}
		})
	}
}

func TestWindowModalityPhaseDecouple_PanicRecoveryMatrix(t *testing.T) {
	t.Run("PhaseA_SetModalBlocked_Panic", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		win := app.OpenWindow(WindowOptions{Title: "W", Width: 200, Height: 140}, emptyView())
		spy := p.s5Wins[0]
		win.rt.produceFrame(true)
		spy.onModalBlocked = func(blocked bool) {
			if blocked {
				panic("phaseA-boom")
			}
		}

		var caught any
		func() {
			defer func() { caught = recover() }()
			app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		}()
		spy.onModalBlocked = nil

		if caught != "phaseA-boom" || app.syncingModal || app.modalSync.phaseBActive ||
			app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 || win.rt.hasPendingModalSync() {
			t.Fatalf("Phase A panic left dirty state: caught=%v syncing=%v phaseB=%v depth=%d steps=%d hasQ=%v",
				caught, app.syncingModal, app.modalSync.phaseBActive, app.modalSync.burstDepth, app.modalSync.burstSteps, win.rt.hasPendingModalSync())
		}
		// Closing modal recovers full normal modal operation.
		app.windows[len(app.windows)-1].handle.Close()
		if win.rt.modalBlocked || spy.modalBlocked {
			t.Fatalf("window remained blocked after modal close: rt=%v spy=%v", win.rt.modalBlocked, spy.modalBlocked)
		}
	})

	t.Run("PhaseB_OnChangeEnd_Panic", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		win := app.OpenWindow(WindowOptions{Title: "W", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Slider("sl", 30, 0, 100).Width(180).OnChangeEnd(func(*Cx, float32) {
					panic("phaseB-drag-boom")
				}),
			)
		}))
		spy := p.s5Wins[0]
		win.rt.produceFrame(true)
		pt := stage1ElementCenter(t, win.rt, "root/sl")
		ph := (*platformHandler)(win.rt)
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 20, Y: pt.Y})

		var caught any
		func() {
			defer func() { caught = recover() }()
			app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		}()

		if caught != "phaseB-drag-boom" || !win.rt.modalBlocked || !spy.modalBlocked ||
			app.syncingModal || app.modalSync.phaseBActive ||
			app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 || win.rt.hasPendingModalSync() {
			t.Fatalf("Phase B panic left dirty state: caught=%v blk=(%v,%v) syncing=%v phaseB=%v depth=%d steps=%d hasQ=%v",
				caught, win.rt.modalBlocked, spy.modalBlocked, app.syncingModal, app.modalSync.phaseBActive,
				app.modalSync.burstDepth, app.modalSync.burstSteps, win.rt.hasPendingModalSync())
		}
		app.windows[len(app.windows)-1].handle.Close()
		if win.rt.modalBlocked || spy.modalBlocked {
			t.Fatalf("window remained blocked after modal close: rt=%v spy=%v", win.rt.modalBlocked, spy.modalBlocked)
		}
	})

	t.Run("PhaseB_HeadlessOnActiveChange_Panic", func(t *testing.T) {
		app := newApp(nil, testFonts(t))
		app.SetQuitOnLastWindowClosed(false)
		defer app.shutdown()

		shouldPanic := false
		win := app.OpenWindow(WindowOptions{
			Title:  "H",
			Width:  200,
			Height: 140,
			OnActiveChange: func(cx *Cx) {
				if shouldPanic && !cx.Window().Active() {
					panic("headless-active-boom")
				}
			},
		}, emptyView())
		app.activateRuntime(win.rt)
		shouldPanic = true

		var caught any
		func() {
			defer func() { caught = recover() }()
			app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		}()
		shouldPanic = false

		if caught != "headless-active-boom" || !win.rt.modalBlocked ||
			app.syncingModal || app.modalSync.phaseBActive ||
			app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 || win.rt.hasPendingModalSync() {
			t.Fatalf("Headless OnActiveChange panic left dirty state: caught=%v blk=%v syncing=%v phaseB=%v depth=%d steps=%d hasQ=%v",
				caught, win.rt.modalBlocked, app.syncingModal, app.modalSync.phaseBActive,
				app.modalSync.burstDepth, app.modalSync.burstSteps, win.rt.hasPendingModalSync())
		}
		app.windows[len(app.windows)-1].handle.Close()
		if win.rt.modalBlocked {
			t.Fatalf("headless window remained blocked after modal close")
		}
	})
}
