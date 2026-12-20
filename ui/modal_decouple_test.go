package ui

import (
	"slices"
	"strings"
	"sync"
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
	plat            *modalAuditPlatform
	name            string
	hides           int
	onSetTextInput  func(*platform.TextInput)
	onSetKeyCapture func(bool)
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
	if w.onSetKeyCapture != nil {
		w.onSetKeyCapture(on)
	}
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
	if w.onSetTextInput != nil {
		w.onSetTextInput(ti)
	}
}

func (w *modalAuditWindow) Hide() {
	w.hides++
	w.s5ModalWin.Hide()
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
	if app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 ||
		!app.modalSync.burstCapped || !app.modalSync.burstWarned || !app.modalSync.drainPosted {
		t.Fatalf("burst cap latch must stay armed until async fallback drains: %+v", app.modalSync)
	}

	// Running the posted fallback converges all deferred layers and clears the burst latch.
	keepFanning = false
	posts := slices.Clone(p.posts)
	p.posts = nil
	for _, fn := range posts {
		fn()
	}
	if app.modalSync.drainPosted || app.modalSync.burstCapped || app.modalSync.burstWarned ||
		app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 ||
		popAOpen || popBOpen || popBDismisses != 1 ||
		winA.rt.pendingModalDismiss || winB.rt.pendingModalDismiss ||
		winA.rt.hasPendingModalSync() || winB.rt.hasPendingModalSync() {
		t.Fatalf("fallback Post failed to converge losslessly: sync=%+v popOpen=(%v,%v) bDis=%d pending=(%v,%v) q=(%v,%v)",
			app.modalSync, popAOpen, popBOpen, popBDismisses,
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

		p.posts = nil
		var caught any
		func() {
			defer func() { caught = recover() }()
			app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		}()

		if caught != "phaseB-drag-boom" || !win.rt.modalBlocked || !spy.modalBlocked ||
			app.syncingModal || app.modalSync.phaseBActive ||
			app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 ||
			!win.rt.hasPendingModalSync() || !app.modalSync.drainPosted || len(p.posts) != 1 {
			t.Fatalf("Phase B panic state wrong: caught=%v blk=(%v,%v) syncing=%v phaseB=%v depth=%d steps=%d hasQ=%v posted=%v posts=%d",
				caught, win.rt.modalBlocked, spy.modalBlocked, app.syncingModal, app.modalSync.phaseBActive,
				app.modalSync.burstDepth, app.modalSync.burstSteps, win.rt.hasPendingModalSync(),
				app.modalSync.drainPosted, len(p.posts))
		}
		for _, fn := range slices.Clone(p.posts) {
			fn()
		}
		if app.modalSync.drainPosted || win.rt.hasPendingModalSync() {
			t.Fatalf("Phase B panic fallback did not drain retained queue: posted=%v hasQ=%v",
				app.modalSync.drainPosted, win.rt.hasPendingModalSync())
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

func TestWindowModalityPhaseDecouple_ThreadedTrayPhaseAZeroNotifyUI(t *testing.T) {
	p := &s5ModalPlat{}
	app := stage1NewApp(t, p)
	defer app.shutdown()

	win := app.OpenWindow(WindowOptions{Title: "Main", Width: 240, Height: 160}, emptyView())
	spyMain := p.s5Wins[0]
	win.rt.produceFrame(true)

	tr, err := app.NewTray(TrayOptions{
		Icon: trayIcon(),
		Panel: &TrayPanelOptions{
			Root: emptyView(),
		},
	})
	must(t, err)
	tr.OpenPanel()
	tpRT := tr.panel.rt
	tpRT.produceFrame(true)

	m := app.OpenWindow(WindowOptions{Title: "AppModal", Modal: WindowModalityApplication, Hidden: true, Width: 180, Height: 120}, emptyView())
	defer m.Close()

	wakeCalls := 0
	exec := &threadedRenderExecutor{
		app:       app,
		slots:     map[*windowRuntime]*renderWindowSlot{},
		postDrain: func() { wakeCalls++ },
	}
	exec.cond = sync.NewCond(&exec.mu)
	slot := &renderWindowSlot{
		window:     tpRT,
		permitted:  true,
		hasPending: true,
		pending:    renderSubmission{window: tpRT, generation: 1},
	}
	exec.slots[tpRT] = slot
	app.executor = exec
	defer func() { app.executor = inlineRenderExecutor{} }()

	sawPhaseA := false
	phaseAPermitted := true
	phaseAHasPending := false
	phaseAReceipts := -1
	phaseADrainSched := true
	phaseAPosts := -1
	spyMain.onModalBlocked = func(blocked bool) {
		if !blocked || !app.syncingModal {
			return
		}
		sawPhaseA = true
		exec.mu.Lock()
		phaseAPermitted = slot.permitted
		phaseAHasPending = slot.hasPending
		phaseAReceipts = len(exec.receipts)
		phaseADrainSched = exec.uiDrainScheduled
		exec.mu.Unlock()
		phaseAPosts = len(p.posts)
	}

	p.posts = nil
	m.Activate()
	app.executor = inlineRenderExecutor{}

	if !sawPhaseA || phaseAPermitted || !phaseAHasPending || phaseAReceipts != 0 || phaseADrainSched || phaseAPosts != 0 {
		t.Fatalf("Phase A disallowWindowPresent leaked outbound/receipt: saw=%v perm=%v pending=%v receipts=%d sched=%v posts=%d",
			sawPhaseA, phaseAPermitted, phaseAHasPending, phaseAReceipts, phaseADrainSched, phaseAPosts)
	}
	exec.mu.Lock()
	afterPending := slot.hasPending
	afterReceipts := slices.Clone(exec.receipts)
	afterSched := exec.uiDrainScheduled
	exec.mu.Unlock()
	if afterPending || len(afterReceipts) != 1 || afterReceipts[0].outcome != renderRevoked || !afterSched || len(p.posts) != 1 {
		t.Fatalf("Phase B revokeWindow did not complete cleanly: pending=%v receipts=%+v sched=%v posts=%d",
			afterPending, afterReceipts, afterSched, len(p.posts))
	}
	p.posts[0]()
	if wakeCalls != 1 {
		t.Fatalf("Phase B notifyUI postDrain did not invoke wake callback: wakeCalls=%d", wakeCalls)
	}
}

func TestWindowModalityPhaseDecouple_TrayTransitionHandoffOnCapAndClose(t *testing.T) {
	t.Run("CappedBurstHoldsTransitionUntilAsyncDrain", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()
		app.OnError(func(error) {})

		var m *Window
		var win *Window
		var v View
		var tr *Tray
		popOpen := true
		trayClosedCB := 0
		armedCap := true

		v = newView(func(*Cx) Element {
			col := Div().ID("root").Width(240).Height(160)
			if popOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						popOpen = false
						if !armedCap {
							return
						}
						// Drive burstSteps to the cap while leaving tray open on the capped step.
						for range 15 {
							m.Hide()
							m.Activate()
						}
						m.Hide()
						tr.OpenPanel()
						popOpen = true
						win.rt.invalidate(v)
						win.rt.produceFrame(true)
						armedCap = false
						m.Activate()
					}).Content(Text("P")))
			}
			return col
		})
		win = app.OpenWindow(WindowOptions{Title: "W", Width: 240, Height: 160}, v)
		win.rt.produceFrame(true)

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open {
						trayClosedCB++
					}
				},
			},
		})
		must(t, err)

		m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())
		defer m.Close()
		p.posts = nil
		m.Activate()

		if !tr.panel.rt.hasPendingModalSync() || tr.panel.transitionDepth != 1 || trayClosedCB != 0 {
			t.Fatalf("capped tray close must keep transitionDepth=1 until Phase B runs: q=%v depth=%d cb=%d",
				tr.panel.rt.hasPendingModalSync(), tr.panel.transitionDepth, trayClosedCB)
		}
		if len(p.posts) != 1 || !app.modalSync.drainPosted {
			t.Fatalf("expected 1 deduplicated fallback post, got posts=%d drainPosted=%v", len(p.posts), app.modalSync.drainPosted)
		}

		posts := slices.Clone(p.posts)
		p.posts = nil
		for _, fn := range posts {
			fn()
		}
		if tr.panel.transitionDepth != 0 || tr.panel.rt.hasPendingModalSync() || trayClosedCB != 1 || popOpen {
			t.Fatalf("async fallback did not release tray transition cleanly: depth=%d q=%v cb=%d popOpen=%v",
				tr.panel.transitionDepth, tr.panel.rt.hasPendingModalSync(), trayClosedCB, popOpen)
		}
	})

	t.Run("CloseWhileTrayEffectQueuedReleasesTransition", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Root: emptyView()},
		})
		must(t, err)
		tr.OpenPanel()
		tpRT := tr.panel.rt
		tpRT.produceFrame(true)

		// Enqueue modalEffectTrayClose via Phase A while tpRT is in-frame so it stays queued.
		tpRT.building = true
		m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		defer m.Close()
		tpRT.building = false

		if !tpRT.hasPendingModalSync() || tr.panel.transitionDepth != 1 {
			t.Fatalf("expected queued trayClose holding transitionDepth=1: q=%v depth=%d",
				tpRT.hasPendingModalSync(), tr.panel.transitionDepth)
		}
		tpRT.closeRuntime()
		if tr.panel.transitionDepth != 0 || tpRT.hasPendingModalSync() {
			t.Fatalf("closing queued tray window leaked transitionDepth: depth=%d q=%v",
				tr.panel.transitionDepth, tpRT.hasPendingModalSync())
		}
	})
}

func TestWindowModalityPhaseDecouple_ExactSixteenStepBudgetAndPostCommitSelfLoop(t *testing.T) {
	t.Run("ExactSixteenStepsSucceed_SeventeenthCaps", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })

		var m *Window
		win := app.OpenWindow(WindowOptions{Title: "W", Width: 220, Height: 140}, newView(func(*Cx) Element {
			return Div().ID("root").Width(220).Height(140).Child(
				Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						// Outer m.Activate is step 1; run 15 more syncModalState calls = 16 total.
						for range 7 {
							m.Hide()
							m.Activate()
						}
						m.Hide()
					}).Content(Text("P")),
			)
		}))
		win.rt.produceFrame(true)

		m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())
		defer m.Close()
		p.posts = nil
		m.Activate()

		if len(errs) != 0 || len(p.posts) != 0 || app.modalSync.drainPosted {
			t.Fatalf("exact 16-step burst must not cap: errs=%v posts=%d drainPosted=%v", errs, len(p.posts), app.modalSync.drainPosted)
		}
		win.Close()

		// Now verify 17th attempt in one burst caps with 1 error and 1 post.
		errs = nil
		p.posts = nil
		win2 := app.OpenWindow(WindowOptions{Title: "W2", Width: 220, Height: 140}, newView(func(*Cx) Element {
			return Div().ID("root").Width(220).Height(140).Child(
				Popover("p2").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						// Outer step 1 + 16 nested calls = 17th attempt triggers cap.
						for range 8 {
							m.Hide()
							m.Activate()
						}
					}).Content(Text("P2")),
			)
		}))
		win2.rt.produceFrame(true)
		m.Activate()

		if len(errs) != 1 || len(p.posts) != 1 || !app.modalSync.drainPosted {
			t.Fatalf("17th step in one burst must cap once: errs=%d posts=%d drainPosted=%v", len(errs), len(p.posts), app.modalSync.drainPosted)
		}
	})

	t.Run("DrainPostCommitSelfLoopCapsWithoutSecondBurst", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })

		var m *Window
		var win *Window
		var v View
		boxW := float32(100)
		openedFromSize := false
		popOpen := true
		dismisses := 0
		inDrainDismisses := 0
		safeExitDismisses := 0
		keepLooping := true

		v = newView(func(*Cx) Element {
			col := Div().ID("root").Width(240).Height(160).Column().Child(
				Div().ID("sized").Width(boxW).Height(32).OnSizeChange(func(*Cx, Size) {
					if openedFromSize || boxW < 150 {
						return
					}
					openedFromSize = true
					m.Activate()
				}),
			)
			if popOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 60, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						popOpen = false
						dismisses++
						if win.rt.commitPhaseKind() == phaseDraining {
							inDrainDismisses++
						} else {
							safeExitDismisses++
						}
						if !keepLooping {
							return
						}
						m.Hide()
						popOpen = true
						win.rt.invalidate(v)
						win.rt.produceFrame(true)
						m.Activate()
					}).Content(Text("P")))
			}
			return col
		})
		win = app.OpenWindow(WindowOptions{Title: "SelfLoop", Width: 240, Height: 160}, v)
		win.rt.produceFrame(true)
		m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())
		defer m.Close()

		p.posts = nil
		boxW = 180
		win.rt.invalidate(v)
		win.rt.produceFrame(true)

		// Exact budget accounting: 1 dismiss in drainPostCommit (2 steps, uncapped), then 9 dismisses
		// in safe-exit convergeModalDismiss (16 steps before 17th caps on 9th dismiss), zero 2nd burst.
		if inDrainDismisses != 1 || safeExitDismisses != maxModalBurstSteps/2+1 {
			t.Fatalf("safe-exit convergeModalDismiss self-loop budget mismatch: inDrain=%d safeExit=%d (total=%d)",
				inDrainDismisses, safeExitDismisses, dismisses)
		}
		if len(errs) != 1 || len(p.posts) != 1 || !app.modalSync.drainPosted {
			t.Fatalf("drainPostCommit cap diagnostics wrong: errs=%d posts=%d drainPosted=%v", len(errs), len(p.posts), app.modalSync.drainPosted)
		}
		if app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 ||
			!app.modalSync.burstCapped || !app.modalSync.burstWarned || !app.modalSync.drainPosted {
			t.Fatalf("burst latch must stay armed until async fallback after capped frame exit: %+v", app.modalSync)
		}

		keepLooping = false
		posts := slices.Clone(p.posts)
		p.posts = nil
		for _, fn := range posts {
			fn()
		}
		if app.modalSync.drainPosted || app.modalSync.burstCapped || app.modalSync.burstWarned ||
			app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 ||
			popOpen || win.rt.hasPendingModalSync() || win.rt.pendingModalDismiss {
			t.Fatalf("async fallback failed to converge capped postCommit loop: sync=%+v popOpen=%v q=%v pending=%v",
				app.modalSync, popOpen, win.rt.hasPendingModalSync(), win.rt.pendingModalDismiss)
		}
	})

	t.Run("OnBlur_SameDrainPostCommitBatchSelfLoopCapsAt16", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })

		var m *Window
		var win *Window
		var v View
		popOpen := true
		dismisses := 0
		keepLooping := true

		v = newView(func(*Cx) Element {
			col := Div().ID("root").Width(240).Height(160).Column().Child(
				TextField("tf1", "a").Width(160),
				TextField("tf2", "b").Width(160),
			)
			if popOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 90, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						popOpen = false
						dismisses++
						if !keepLooping {
							return
						}
						// Inside runInternalCommit -> drainPostCommit (framePhase == frameIdle, commitPhase == phaseDraining):
						// nested produceFrame rebuilds the popover, and m.Activate appends a new postCommitModalStep into the same batch.
						m.Hide()
						popOpen = true
						win.rt.invalidate(v)
						win.rt.produceFrame(true)
						m.Activate()
					}).Content(Text("P")))
			}
			return col
		})
		win = app.OpenWindow(WindowOptions{Title: "BlurLoop", Width: 240, Height: 160}, v)
		win.rt.produceFrame(true)
		m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())
		defer m.Close()

		tf1Node := win.rt.presented.byID.get("root/tf1")
		if tf1Node == nil || tf1Node.tf == nil {
			t.Fatal("missing root/tf1")
		}
		blurFired := false
		tf1Node.tf.onBlur = func(*Cx) bool {
			if !blurFired {
				blurFired = true
				m.Activate()
			}
			return false
		}
		win.rt.setFocus("root/tf1", false)
		p.posts = nil

		// Moving focus triggers runInternalCommit -> phaseDraining -> OnBlur -> same-batch postCommitModalStep self-loop.
		win.rt.setFocus("root/tf2", true)

		// OnBlur uses step 1 inside drainPostCommit's modalScope; 7 full OnDismiss pairs use steps 2..15,
		// and the 8th OnDismiss uses step 16 (Hide) then caps on the 17th attempt (Activate).
		if !blurFired || dismisses != maxModalBurstSteps/2 {
			t.Fatalf("same-batch drainPostCommit self-loop budget mismatch: blur=%v dismisses=%d want=%d",
				blurFired, dismisses, maxModalBurstSteps/2)
		}
		if len(errs) != 1 || len(p.posts) != 1 || !app.modalSync.drainPosted {
			t.Fatalf("same-batch drainPostCommit cap diagnostics wrong: errs=%d posts=%d drainPosted=%v", len(errs), len(p.posts), app.modalSync.drainPosted)
		}
		if app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 ||
			!app.modalSync.burstCapped || !app.modalSync.burstWarned || !app.modalSync.drainPosted {
			t.Fatalf("burst latch must stay armed until async fallback after capped runInternalCommit: %+v", app.modalSync)
		}

		keepLooping = false
		posts := slices.Clone(p.posts)
		p.posts = nil
		for _, fn := range posts {
			fn()
		}
		if app.modalSync.drainPosted || app.modalSync.burstCapped || app.modalSync.burstWarned ||
			app.modalSync.burstDepth != 0 || app.modalSync.burstSteps != 0 ||
			popOpen || win.rt.hasPendingModalSync() || win.rt.pendingModalDismiss {
			t.Fatalf("async fallback failed to converge same-batch postCommit loop: sync=%+v popOpen=%v q=%v pending=%v",
				app.modalSync, popOpen, win.rt.hasPendingModalSync(), win.rt.pendingModalDismiss)
		}
	})
}

func TestWindowModalityPhaseDecouple_SafeExitPriorityAndOpenAtGuards(t *testing.T) {
	p := &s5ModalPlat{}
	app := stage1NewApp(t, p)
	defer app.shutdown()

	var trace []string
	popOpen := true
	tr, err := app.NewTray(TrayOptions{
		Icon: trayIcon(),
		Panel: &TrayPanelOptions{
			Root: newView(func(*Cx) Element {
				col := Div().ID("root").Width(200).Height(120)
				if popOpen {
					col.Child(Popover("tp").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
						OnDismiss(func(*Cx) {
							popOpen = false
							trace = append(trace, "popover:dismiss")
						}).Content(Text("TP")))
				}
				return col
			}),
			OnOpenChange: func(open bool) {
				if !open {
					trace = append(trace, "tray:onOpenChange(false)")
				}
			},
		},
	})
	must(t, err)
	tr.OpenPanel()
	tpRT := tr.panel.rt
	tpRT.produceFrame(true)

	// Open modal while tpRT is in-frame so modalEffectTrayClose stays queued alongside p.pendingClose.
	tpRT.building = true
	m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
	defer m.Close()

	// While tray has pending modal work, openAtBody must defer rather than racing pendingClose.
	tr.panel.openAtBody(nil, false)
	if !tpRT.hasPendingModalSync() || len(trace) != 0 {
		t.Fatalf("openAtBody raced queued modal tray close: q=%v trace=%v", tpRT.hasPendingModalSync(), trace)
	}
	tpRT.building = false

	// Safe exit must drain modalEffectTrayClose before drainPendingTrayCloses.
	tpRT.discardQueuedPostCommit()
	tpRT.drainPrioritySafeExitInterrupts()

	if popOpen || tpRT.hasPendingModalSync() || tr.panel.pendingClose != nil || tr.panel.transitionDepth != 0 {
		t.Fatalf("safe exit did not converge modal tray close cleanly: popOpen=%v q=%v pendingClose=%v depth=%d",
			popOpen, tpRT.hasPendingModalSync(), tr.panel.pendingClose != nil, tr.panel.transitionDepth)
	}
	if !slices.Equal(trace, []string{"popover:dismiss", "tray:onOpenChange(false)"}) {
		t.Fatalf("unexpected tray close order (pendingClose preempted modalEffectTrayClose?): %v", trace)
	}
}

func TestWindowModalityPhaseDecouple_SuppressBeforeActivateUnderPhaseB(t *testing.T) {
	p := &s5ModalPlat{}
	app := stage1NewApp(t, p)
	defer app.shutdown()

	var trace []string
	childPopOpen := true
	parent := app.OpenWindow(WindowOptions{Title: "Parent", Width: 240, Height: 160}, newView(func(*Cx) Element {
		return Div().ID("root").Width(240).Height(160).Child(
			Slider("sl", 20, 0, 100).Width(180),
		)
	}))
	child := app.OpenWindow(WindowOptions{Title: "Child", Parent: parent, Width: 200, Height: 120}, newView(func(*Cx) Element {
		col := Div().ID("root").Width(200).Height(120)
		if childPopOpen {
			col.Child(Popover("cp").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					childPopOpen = false
					trace = append(trace, "child:dismiss")
				}).Content(Text("CP")))
		}
		return col
	}))
	childSpy := p.s5Wins[1]
	childSpy.onActivate = func() {
		trace = append(trace, "child:activate")
	}
	parent.rt.produceFrame(true)
	child.rt.produceFrame(true)
	child.Hide()

	tr, err := app.NewTray(TrayOptions{
		Icon: trayIcon(),
		Panel: &TrayPanelOptions{
			Root: emptyView(),
			OnOpenChange: func(open bool) {
				if !open {
					trace = append(trace, "tray:close")
					if !app.modalSync.phaseBActive {
						t.Errorf("expected phaseBActive during tray OnOpenChange(false)")
					}
					child.rt.showSelfWithoutFocus()
				}
			},
		},
	})
	must(t, err)
	tr.OpenPanel()

	m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
	defer m.Close()

	want := []string{"tray:close", "child:dismiss", "child:activate"}
	if !slices.Equal(trace, want) {
		t.Fatalf("SuppressBeforeActivate violated under active Phase B: got %v, want %v", trace, want)
	}
}

func TestWindowModalityPhaseDecouple_EpochABAGuardsSuppressAndUnblock(t *testing.T) {
	t.Run("SuppressAbortsOnMidCallbackEpochChange", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var m1, m2 *Window
		pop1Open, pop2Open := true, true
		pop1Dis, pop2Dis := 0, 0
		abaDone := false

		win := app.OpenWindow(WindowOptions{Title: "W", Width: 260, Height: 160}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(260).Height(160)
			if pop1Open {
				col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						pop1Open = false
						pop1Dis++
					}).Content(Text("P1")))
			}
			if pop2Open {
				col.Child(Popover("p2").AnchorRect(Rect{X: 10, Y: 50, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						pop2Open = false
						pop2Dis++
						if abaDone {
							return
						}
						abaDone = true
						// Close M1 (epoch 2) and immediately open M2 (epoch 3): old epoch 1 suppress must abort.
						m1.Close()
						m2 = app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
					}).Content(Text("P2")))
			}
			return col
		}))
		win.rt.produceFrame(true)

		m1 = app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())
		m1.Activate()
		if m2 != nil {
			defer m2.Close()
		}
		if !abaDone || pop1Open || pop2Open || pop1Dis != 1 || pop2Dis != 1 || win.rt.hasPendingModalSync() {
			t.Fatalf("epoch ABA during suppress did not cleanly hand off to latest epoch: aba=%v pop=(%v,%v) dis=(%d,%d) q=%v",
				abaDone, pop1Open, pop2Open, pop1Dis, pop2Dis, win.rt.hasPendingModalSync())
		}
	})

	t.Run("UnblockAbortsAfterSetTextInputReblockABA", func(t *testing.T) {
		p := &modalAuditPlatform{}
		app := stage1NewApp(t, p)
		p.app = app
		defer app.shutdown()

		var m2 *Window
		reblocked := false
		keyCapturesAfterReblock := 0

		win := app.OpenWindow(WindowOptions{Title: "W", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Column().Child(
				TextField("tf", "hi").Width(160),
				WebView("wv").Width(160).Height(60),
			)
		}))
		spy := p.auditWins[0]
		win.rt.produceFrame(true)
		win.rt.setFocus("root/tf", false)

		m1 := app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())

		spy.onSetTextInput = func(ti *platform.TextInput) {
			if ti != nil && !reblocked {
				reblocked = true
				m2 = app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
			}
		}
		spy.onSetKeyCapture = func(bool) {
			if reblocked {
				keyCapturesAfterReblock++
			}
		}

		m1.Close()
		if m2 != nil {
			defer m2.Close()
		}

		if !reblocked || !win.rt.modalBlocked || !spy.modalBlocked || len(win.rt.lastHosts) != 1 || !win.rt.lastHosts[0].Disabled {
			t.Fatalf("unblock ABA reblock state wrong: reblocked=%v rtBlk=%v spyBlk=%v hosts=%+v",
				reblocked, win.rt.modalBlocked, spy.modalBlocked, win.rt.lastHosts)
		}
		if keyCapturesAfterReblock != 0 {
			t.Fatalf("stale restoreAfterModalUnblock continued to SetKeyCapture after ABA reblock: count=%d", keyCapturesAfterReblock)
		}
	})
}

func TestWindowModalityPhaseDecouple_ZeroLayerSyncFlushAndPaintOnlySplit(t *testing.T) {
	t.Run("CanProduceSyncFrameFlushesAndDismissesNestedLayers", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		stage := 0
		dis1, dis2 := 0, 0
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Width(260).Height(180)
			switch stage {
			case 1:
				col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(cx *Cx) {
						dis1++
						stage = 2
						cx.Notify()
					}).Content(Text("P1")))
			case 2:
				col.Child(Popover("p2").AnchorRect(Rect{X: 10, Y: 50, Width: 80, Height: 30}).
					OnDismiss(func(cx *Cx) {
						dis2++
						stage = 0
						cx.Notify()
					}).Content(Text("P2")))
			}
			return col
		})
		win := app.OpenWindow(WindowOptions{Title: "W", Width: 260, Height: 180}, v)
		win.rt.produceFrame(true)

		// Dirty window with 0 presented layers outside input/frame: modal open must flush and cascade-dismiss both layers.
		stage = 1
		win.rt.invalidate(v)
		m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		defer m.Close()

		if dis1 != 1 || dis2 != 1 || stage != 0 || win.rt.pendingModalDismiss || len(win.rt.presented.root.children) != 1 {
			t.Fatalf("zero-layer sync flush did not converge cascading layers: dis=(%d,%d) stage=%d pending=%v layers=%d",
				dis1, dis2, stage, win.rt.pendingModalDismiss, len(win.rt.presented.root.children)-1)
		}
	})

	t.Run("PaintOnlyDirtySkipsRedundantSyncProduceFrame", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		win := app.OpenWindow(WindowOptions{Title: "W", Width: 220, Height: 140}, emptyView())
		win.rt.produceFrame(true)
		genBefore := win.rt.gen

		win.rt.needsFrame = true
		win.rt.paintOnly = true
		m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		defer m.Close()

		if win.rt.gen != genBefore || win.rt.pendingModalDismiss {
			t.Fatalf("paintOnly dirty triggered unexpected sync produceFrame or pendingModalDismiss: gen=%d->%d pending=%v",
				genBefore, win.rt.gen, win.rt.pendingModalDismiss)
		}
	})
}

func TestWindowModalityPhaseDecouple_PanicRetainsLiveWindowQueuesAndPendingClose(t *testing.T) {
	t.Run("PhaseBPanicRetainsSiblingRetireAndRequestsFrameOnFallback", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		w2Leaves := 0
		w2PopOpen := true
		w2Dis := 0

		win1 := app.OpenWindow(WindowOptions{Title: "W1", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Slider("sl1", 30, 0, 100).Width(180).OnChangeEnd(func(*Cx, float32) {
					panic("w1-boom")
				}),
			)
		}))
		win2 := app.OpenWindow(WindowOptions{Title: "W2", Width: 240, Height: 160}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(240).Height(160).Column().Child(
				Div().ID("hov").Width(120).Height(40).OnPointerLeave(func(*Cx) { w2Leaves++ }),
			)
			if w2PopOpen {
				col.Child(Popover("p2").AnchorRect(Rect{X: 10, Y: 60, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						w2PopOpen = false
						w2Dis++
					}).Content(Text("P2")))
			}
			return col
		}))
		spy2 := p.s5Wins[1]
		win1.rt.produceFrame(true)
		win2.rt.produceFrame(true)

		slPt := stage1ElementCenter(t, win1.rt, "root/sl1")
		ph1 := (*platformHandler)(win1.rt)
		ph1.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: slPt.X, Y: slPt.Y})
		ph1.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: slPt.X, Y: slPt.Y, Clicks: 1})
		ph1.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: slPt.X + 20, Y: slPt.Y})

		hovPt := stage1ElementCenter(t, win2.rt, "root/hov")
		(*platformHandler)(win2.rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: hovPt.X, Y: hovPt.Y})

		spy2.frameRequests = 0
		p.posts = nil
		var caught any
		func() {
			defer func() { caught = recover() }()
			app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		}()

		if caught != "w1-boom" || !win2.rt.hasPendingModalSync() || spy2.frameRequests != 0 || len(p.posts) != 1 || !win2.rt.needsFrame {
			t.Fatalf("panic unwind did not retain W2 queue cleanly with zero RequestFrame: caught=%v q=%v req=%d posts=%d needsFrame=%v",
				caught, win2.rt.hasPendingModalSync(), spy2.frameRequests, len(p.posts), win2.rt.needsFrame)
		}
		if !win2.rt.modalSync.queue[0].planDirtyCommitted {
			t.Fatalf("expected W2 retained modalEffectRetire to mark planDirtyCommitted=true")
		}

		posts := slices.Clone(p.posts)
		p.posts = nil
		for _, fn := range posts {
			fn()
		}
		if w2Leaves != 1 || w2Dis != 1 || w2PopOpen || win2.rt.hasPendingModalSync() || spy2.frameRequests == 0 {
			t.Fatalf("fallback drain did not converge W2 and request frame: leaves=%d dis=%d popOpen=%v q=%v req=%d",
				w2Leaves, w2Dis, w2PopOpen, win2.rt.hasPendingModalSync(), spy2.frameRequests)
		}
		app.windows[len(app.windows)-1].handle.Close()
	})

	t.Run("AbortProduceFrameRetainsTrayPendingCloseAndQueues", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		trayClosed := 0
		tpView := emptyView()
		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: tpView,
				OnOpenChange: func(open bool) {
					if !open {
						trayClosed++
					}
				},
			},
		})
		must(t, err)
		tr.OpenPanel()
		tpRT := tr.panel.rt
		tpRT.produceFrame(true)

		p.posts = nil
		tpRT.invalidate(tpView)
		tpRT.postCommit = append(tpRT.postCommit, postCommitEvent{
			kind:  postCommitPointerLeave,
			owner: tpView,
			onSimple: func(*Cx) {
				// Runs inside drainPostCommit while produceFrame is active:
				// Phase A queues modalEffectTrayClose + pendingClose, then panic hits abortProduceFrame.
				app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
				panic("in-frame-boom")
			},
		})
		var caught any
		func() {
			defer func() { caught = recover() }()
			tpRT.produceFrame(true)
		}()

		if caught != "in-frame-boom" || !tpRT.hasPendingModalSync() || tr.panel.pendingClose == nil ||
			tr.panel.transitionDepth != 1 || len(p.posts) != 1 {
			t.Fatalf("abortProduceFrame dropped queued tray modal work: caught=%v q=%v pendingClose=%v depth=%d posts=%d",
				caught, tpRT.hasPendingModalSync(), tr.panel.pendingClose != nil, tr.panel.transitionDepth, len(p.posts))
		}

		posts := slices.Clone(p.posts)
		p.posts = nil
		for _, fn := range posts {
			fn()
		}
		if tpRT.hasPendingModalSync() || tr.panel.pendingClose != nil || tr.panel.transitionDepth != 0 || trayClosed != 1 {
			t.Fatalf("fallback drain did not finish retained tray close: q=%v pendingClose=%v depth=%d closed=%d",
				tpRT.hasPendingModalSync(), tr.panel.pendingClose != nil, tr.panel.transitionDepth, trayClosed)
		}
		app.windows[len(app.windows)-1].handle.Close()
	})
}

func TestWindowModalityPhaseDecouple_HeadlessPendingActivationLWWAndLifecycle(t *testing.T) {
	t.Run("MultiTargetLWW_ModalWindowsZero_AndSettle", func(t *testing.T) {
		boxW := float32(100)
		fired := false
		var w2, w3 *Window
		var midActive [3]bool
		v := newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(140).Child(
				Div().ID("sized").Width(boxW).Height(32).OnSizeChange(func(*Cx, Size) {
					if fired || boxW < 150 {
						return
					}
					fired = true
					w2.Activate()
					w3.Activate()
					midActive = [3]bool{true, w2.rt.winActive.value, w3.rt.winActive.value}
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 140})
		defer h.Close()

		h.do(func() {
			w2 = h.app.OpenWindow(WindowOptions{Title: "W2", Width: 180, Height: 100}, emptyView())
			w3 = h.app.OpenWindow(WindowOptions{Title: "W3", Width: 180, Height: 100}, emptyView())
			h.Window().Activate()
		})
		h.Settle()

		h.do(func() {
			boxW = 180
			h.w.invalidate(v)
		})
		h.Settle()

		if !fired || midActive[1] || midActive[2] {
			t.Fatalf("in-frame headless Activate ran synchronously: fired=%v midActive=%v", fired, midActive)
		}
		var a1, a2, a3 bool
		var pendingNil bool
		h.do(func() {
			a1, a2, a3 = h.w.winActive.value, w2.rt.winActive.value, w3.rt.winActive.value
			pendingNil = h.app.modalSync.pendingHeadlessActivate == nil
		})
		if a1 || a2 || !a3 || !pendingNil {
			t.Fatalf("LWW pendingHeadlessActivate failed with modalWindows==0: active=(%v,%v,%v) pendingNil=%v",
				a1, a2, a3, pendingNil)
		}
	})

	t.Run("TargetInFrameDeferredAndSettled", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 220, Height: 120})
		defer h.Close()

		var w2 *Window
		var deferred bool
		h.do(func() {
			w2 = h.app.OpenWindow(WindowOptions{Title: "W2", Width: 180, Height: 100}, emptyView())
			h.Window().Activate()
			w2.rt.building = true
			w2.Activate()
			deferred = h.app.modalSync.pendingHeadlessActivate == w2.rt && h.w.winActive.value && !w2.rt.winActive.value
			w2.rt.building = false
		})
		h.Settle()

		var w1Act, w2Act, cleared bool
		h.do(func() {
			w1Act, w2Act = h.w.winActive.value, w2.rt.winActive.value
			cleared = h.app.modalSync.pendingHeadlessActivate == nil
		})
		if !deferred || w1Act || !w2Act || !cleared {
			t.Fatalf("target in-frame headless Activate did not defer and settle: deferred=%v active=(%v,%v) cleared=%v",
				deferred, w1Act, w2Act, cleared)
		}
	})

	t.Run("HideAndCloseClearPendingHeadlessActivate", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 220, Height: 120})
		defer h.Close()

		var clearedOnHide, clearedOnClose bool
		h.do(func() {
			w2 := h.app.OpenWindow(WindowOptions{Title: "W2", Width: 180, Height: 100}, emptyView())
			w3 := h.app.OpenWindow(WindowOptions{Title: "W3", Width: 180, Height: 100}, emptyView())
			h.Window().Activate()

			h.w.building = true
			w2.Activate()
			w2.Hide()
			clearedOnHide = h.app.modalSync.pendingHeadlessActivate == nil

			w3.Activate()
			w3.Close()
			clearedOnClose = h.app.modalSync.pendingHeadlessActivate == nil
			h.w.building = false
		})
		h.Settle()

		if !clearedOnHide || !clearedOnClose || !h.Active() {
			t.Fatalf("Hide/Close did not clear pendingHeadlessActivate: hide=%v close=%v hActive=%v",
				clearedOnHide, clearedOnClose, h.Active())
		}
	})
}

func TestWindowModalityPhaseDecouple_DrainDeferredSnapshotClosesSiblingSafely(t *testing.T) {
	p := &s5ModalPlat{}
	app := stage1NewApp(t, p)
	defer app.shutdown()

	var w1, w2, w3 *Window
	p1Open, p2Open, p3Open := true, true, true
	dis1, dis2, dis3 := 0, 0, 0

	w1 = app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, newView(func(*Cx) Element {
		col := Div().ID("root").Width(200).Height(120)
		if p1Open {
			col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					p1Open = false
					dis1++
					// Close W1 mid-drain to shrink app.windows in place; W2 and W3 must not be skipped.
					w1.Close()
				}).Content(Text("P1")))
		}
		return col
	}))
	w2 = app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, newView(func(*Cx) Element {
		col := Div().ID("root").Width(200).Height(120)
		if p2Open {
			col.Child(Popover("p2").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					p2Open = false
					dis2++
				}).Content(Text("P2")))
		}
		return col
	}))
	w3 = app.OpenWindow(WindowOptions{Title: "W3", Width: 200, Height: 120}, newView(func(*Cx) Element {
		col := Div().ID("root").Width(200).Height(120)
		if p3Open {
			col.Child(Popover("p3").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					p3Open = false
					dis3++
				}).Content(Text("P3")))
		}
		return col
	}))
	w1.rt.produceFrame(true)
	w2.rt.produceFrame(true)
	w3.rt.produceFrame(true)

	// Open modal while all 3 windows are marked in-frame so they stay queued, then arm pendingModalDismiss
	// and drive drainDeferredModalWork directly.
	w1.rt.building, w2.rt.building, w3.rt.building = true, true, true
	m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
	defer m.Close()
	w1.rt.building, w2.rt.building, w3.rt.building = false, false, false
	w1.rt.clearModalQueue()
	w2.rt.clearModalQueue()
	w3.rt.clearModalQueue()
	w1.rt.pendingModalDismiss, w2.rt.pendingModalDismiss, w3.rt.pendingModalDismiss = true, true, true

	app.drainDeferredModalWork()

	if dis1 != 1 || dis2 != 1 || dis3 != 1 || p2Open || p3Open || w2.rt.pendingModalDismiss || w3.rt.pendingModalDismiss {
		t.Fatalf("drainDeferredModalWork skipped sibling after W1.Close(): dis=(%d,%d,%d) open=(%v,%v) pending=(%v,%v)",
			dis1, dis2, dis3, p2Open, p3Open, w2.rt.pendingModalDismiss, w3.rt.pendingModalDismiss)
	}
}

func TestWindowModalityPhaseDecouple_HeadCallbackCapBlocksSameBatchAndSafeExit(t *testing.T) {
	p := &s5ModalPlat{}
	app := stage1NewApp(t, p)
	defer app.shutdown()

	var errs []error
	app.OnError(func(err error) { errs = append(errs, err) })

	popOpen := true
	dismisses := 0
	v := newView(func(*Cx) Element {
		col := Div().ID("root").Width(240).Height(160)
		if popOpen {
			col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					popOpen = false
					dismisses++
				}).Content(Text("P")))
		}
		return col
	})
	win := app.OpenWindow(WindowOptions{Title: "W", Width: 240, Height: 160}, v)
	win.rt.produceFrame(true)

	m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())
	defer m.Close()

	// Head non-modal postCommit callback exhausts all 16 modal steps and hits the 17th cap.
	// Neither trailing postCommitModalStep in the same drain batch nor safe-exit may run a 2nd burst.
	win.rt.invalidate(v)
	win.rt.postCommit = append(win.rt.postCommit, postCommitEvent{
		kind:  postCommitPointerLeave,
		owner: v,
		onSimple: func(*Cx) {
			for range 8 {
				m.Activate()
				m.Hide()
			}
			m.Activate() // 17th step caps inside drainPostCommit's modalScope.
		},
	})
	p.posts = nil
	win.rt.produceFrame(true)

	if dismisses != 0 || !popOpen || len(errs) != 1 || len(p.posts) != 1 || !app.modalSync.drainPosted {
		t.Fatalf("head callback cap leaked 2nd burst into same batch or safe-exit: dis=%d popOpen=%v errs=%d posts=%d posted=%v",
			dismisses, popOpen, len(errs), len(p.posts), app.modalSync.drainPosted)
	}
	for _, fn := range slices.Clone(p.posts) {
		fn()
	}
	if dismisses != 1 || popOpen || app.modalSync.drainPosted || win.rt.hasPendingModalSync() || win.rt.pendingModalDismiss {
		t.Fatalf("async fallback failed to converge after head callback cap: dis=%d popOpen=%v posted=%v q=%v pending=%v",
			dismisses, popOpen, app.modalSync.drainPosted, win.rt.hasPendingModalSync(), win.rt.pendingModalDismiss)
	}
}

func TestWindowModalityPhaseDecouple_TruncatedPropagationAcrossSafeExitFrameBodyAndHeadlessPump(t *testing.T) {
	t.Run("SafeExitLoopSharesSingleSixteenStepBudget", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })

		var m *Window
		winPopOpen := true
		winDismisses := 0
		trayPopOpen := true
		trayDismisses := 0

		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: newView(func(*Cx) Element {
					col := Div().ID("root").Width(200).Height(120)
					if trayPopOpen {
						col.Child(Popover("tp").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
							OnDismiss(func(*Cx) {
								trayPopOpen = false
								trayDismisses++
								// Consume 15 steps inside safe-exit's first step.
								for range 7 {
									m.Hide()
									m.Activate()
								}
								m.Hide()
								m.Activate() // 16th step total; next step in same safe-exit loop must cap immediately.
							}).Content(Text("TP")))
					}
					return col
				}),
			},
		})
		must(t, err)
		tr.OpenPanel()
		tpRT := tr.panel.rt
		tpRT.produceFrame(true)

		win := app.OpenWindow(WindowOptions{Title: "W", Width: 220, Height: 140}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(220).Height(140)
			if winPopOpen {
				col.Child(Popover("wp").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						winPopOpen = false
						winDismisses++
						m.Hide()
						m.Activate()
					}).Content(Text("WP")))
			}
			return col
		}))
		win.rt.produceFrame(true)

		// Queue tray close + win suppress while both are in-frame, then drain via safe exit.
		tpRT.building = true
		win.rt.building = true
		m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		defer m.Close()
		tpRT.building = false
		win.rt.building = false
		tpRT.discardQueuedPostCommit()
		win.rt.discardQueuedPostCommit()

		p.posts = nil
		tpRT.drainPrioritySafeExitInterrupts()
		if !app.modalBurstCapped() || trayDismisses != 1 || winDismisses != 1 || len(errs) != 1 || len(p.posts) != 1 {
			t.Fatalf("safe-exit loop did not share single 16-step budget: capped=%v trayDis=%d winDis=%d errs=%d posts=%d",
				app.modalBurstCapped(), trayDismisses, winDismisses, len(errs), len(p.posts))
		}
	})

	t.Run("FrameBodyConvergeCapSkipsProduceFrame", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })

		var m *Window
		popOpen := true
		dismisses := 0
		win := app.OpenWindow(WindowOptions{Title: "W", Width: 220, Height: 140}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(220).Height(140)
			if popOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						popOpen = false
						dismisses++
						for range 8 {
							m.Hide()
							m.Activate()
						}
						m.Hide()
						m.Activate() // exceed 16 steps inside frameBody -> convergeModalDismiss.
					}).Content(Text("P")))
			}
			return col
		}))
		win.rt.produceFrame(true)

		win.rt.building = true
		m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
		defer m.Close()
		win.rt.building = false
		win.rt.clearModalQueue()
		win.rt.discardQueuedPostCommit()
		win.rt.pendingModalDismiss = true
		genBefore := win.rt.gen
		p.posts = nil

		// convergeModalDismiss caps inside OnDismiss (which marks win dirty via fallback);
		// frameBody must return immediately on truncated==true without running produceFrame.
		(*platformHandler)(win.rt).Frame(platform.FrameInfo{})

		if win.rt.gen != genBefore || !win.rt.needsFrame || dismisses != 1 || len(errs) != 1 || len(p.posts) != 1 {
			t.Fatalf("frameBody did not stop after truncated convergeModalDismiss: gen=%d->%d dirty=%v dis=%d errs=%d posts=%d",
				genBefore, win.rt.gen, win.rt.needsFrame, dismisses, len(errs), len(p.posts))
		}
	})

	t.Run("HeadlessPumpTruncatedSkipsImmediateProduceFrameAndConverges", func(t *testing.T) {
		var m *Window
		popOpen := true
		dismisses := 0
		burstOnce := true
		renders := 0

		h := NewHeadless(newView(func(*Cx) Element {
			renders++
			col := Div().ID("root").Width(220).Height(140)
			if popOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						popOpen = false
						dismisses++
						if !burstOnce {
							return
						}
						burstOnce = false
						for range 9 {
							m.Hide()
							m.Activate()
						}
					}).Content(Text("P")))
			}
			return col
		}), HeadlessOptions{Width: 220, Height: 140})
		defer h.Close()

		h.do(func() {
			h.w.building = true
			m = h.app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
			h.w.building = false
			h.w.clearModalQueue()
			h.w.discardQueuedPostCommit()
			h.w.pendingModalDismiss = true
			h.w.needsFrame = true
		})
		h.Settle()

		var pending, hasQ, drainPosted bool
		h.do(func() {
			pending = h.w.pendingModalDismiss
			hasQ = h.w.hasPendingModalSync()
			drainPosted = h.app.modalSync.drainPosted
		})
		if dismisses != 1 || popOpen || pending || hasQ || drainPosted || renders == 0 {
			t.Fatalf("Headless.pump did not converge cleanly after truncated modal step: dis=%d popOpen=%v pending=%v q=%v posted=%v renders=%d",
				dismisses, popOpen, pending, hasQ, drainPosted, renders)
		}
	})
}

func TestWindowModalityPhaseDecouple_PostCommitStepDrainsWindowFIFOWithoutInterleaving(t *testing.T) {
	p := &s5ModalPlat{}
	app := stage1NewApp(t, p)
	defer app.shutdown()

	var trace []string
	w1PopOpen, w2PopOpen := false, true
	v1 := newView(func(*Cx) Element {
		col := Div().ID("root").Width(240).Height(160).Column().Child(
			Slider("sl1", 30, 0, 100).Width(180).OnChangeEnd(func(*Cx, float32) {
				trace = append(trace, "W1:dragEnd")
			}),
		)
		if w1PopOpen {
			col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 60, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					w1PopOpen = false
					trace = append(trace, "W1:dismiss")
				}).Content(Text("W1Pop")))
		}
		return col
	})
	win1 := app.OpenWindow(WindowOptions{Title: "W1", Width: 240, Height: 160}, v1)
	win2 := app.OpenWindow(WindowOptions{Title: "W2", Width: 240, Height: 160}, newView(func(*Cx) Element {
		col := Div().ID("root").Width(240).Height(160)
		if w2PopOpen {
			col.Child(Popover("p2").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					w2PopOpen = false
					trace = append(trace, "W2:dismiss")
				}).Content(Text("W2Pop")))
		}
		return col
	}))
	win1.rt.produceFrame(true)
	win2.rt.produceFrame(true)

	// Arm drag capture on W1, then mount popover on W1 so modal open queues [Retire, Suppress] on W1.
	pt := stage1ElementCenter(t, win1.rt, "root/sl1")
	ph1 := (*platformHandler)(win1.rt)
	ph1.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
	ph1.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
	ph1.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 20, Y: pt.Y})
	w1PopOpen = true
	win1.rt.invalidate(v1)
	win1.rt.produceFrame(true)

	tr, err := app.NewTray(TrayOptions{
		Icon: trayIcon(),
		Panel: &TrayPanelOptions{
			Root: emptyView(),
			OnOpenChange: func(open bool) {
				if !open {
					trace = append(trace, "tray:close")
				}
			},
		},
	})
	must(t, err)
	tr.OpenPanel()

	// Keep W1, W2, and tray all queued at modal open, then release W2 and tray so W1's postCommit
	// must drain tray first, then W1's entire [Retire, Suppress] FIFO without W2 interleaving, then W2.
	win1.rt.building = true
	win2.rt.building = true
	tr.panel.rt.building = true
	m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
	defer m.Close()
	win1.rt.building = false
	win2.rt.building = false
	tr.panel.rt.building = false

	win1.rt.drainPostCommit()

	want := []string{"tray:close", "W1:dragEnd", "W1:dismiss", "W2:dismiss"}
	if !slices.Equal(trace, want) {
		t.Fatalf("dispatchPostCommitModalStep violated tray -> W1 FIFO -> W2 order: got %v, want %v", trace, want)
	}
	if win1.rt.hasPendingModalSync() || win2.rt.hasPendingModalSync() || tr.panel.rt.hasPendingModalSync() {
		t.Fatalf("queues not empty after drainPostCommit: q=(%v,%v,%v)",
			win1.rt.hasPendingModalSync(), win2.rt.hasPendingModalSync(), tr.panel.rt.hasPendingModalSync())
	}
}

func TestWindowModalityPhaseDecouple_ConvergeModalDismissAbortsOnEpochABA(t *testing.T) {
	p := &s5ModalPlat{}
	app := stage1NewApp(t, p)
	defer app.shutdown()

	var m1, m2 *Window
	pop1Open, pop2Open := true, true
	dis1, dis2 := 0, 0

	win := app.OpenWindow(WindowOptions{Title: "W", Width: 240, Height: 160}, newView(func(*Cx) Element {
		col := Div().ID("root").Width(240).Height(160)
		if pop1Open {
			col.Child(Popover("lower").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					pop1Open = false
					dis1++
				}).Content(Text("Lower")))
		}
		if pop2Open {
			col.Child(Popover("upper").AnchorRect(Rect{X: 10, Y: 50, Width: 80, Height: 30}).
				OnDismiss(func(*Cx) {
					pop2Open = false
					dis2++
					// Close M1 and open M2 inside active outer Phase B so M2's suppress stays queued
					// while win's modal epoch advances; stale convergeModalDismiss must abort before lower.
					m1.Close()
					m2 = app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
				}).Content(Text("Upper")))
		}
		return col
	}))
	win.rt.produceFrame(true)

	win.rt.building = true
	m1 = app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
	win.rt.building = false
	win.rt.clearModalQueue()
	win.rt.discardQueuedPostCommit()

	// Hold phaseBActive so M2's Phase A advances epoch and enqueues suppress without running Phase B inline.
	app.modalSync.phaseBActive = true
	win.rt.convergeModalDismiss()
	app.modalSync.phaseBActive = false
	if m2 != nil {
		defer m2.Close()
	}

	if dis2 != 1 || dis1 != 0 || !pop1Open || !win.rt.hasPendingModalSync() {
		t.Fatalf("convergeModalDismiss ignored epoch ABA and kept dismissing lower layer: dis=(%d,%d) lowerOpen=%v q=%v",
			dis1, dis2, pop1Open, win.rt.hasPendingModalSync())
	}
	app.syncModalState()
	if dis1 != 1 || pop1Open || win.rt.hasPendingModalSync() {
		t.Fatalf("queued M2 suppress did not finish dismissing lower layer: dis1=%d lowerOpen=%v q=%v",
			dis1, pop1Open, win.rt.hasPendingModalSync())
	}
}

func TestWindowModalityPhaseDecouple_PhaseBPanicRestoresPendingPlatformHides(t *testing.T) {
	p := &modalAuditPlatform{}
	app := stage1NewApp(t, p)
	p.app = app
	defer app.shutdown()

	winDrag := app.OpenWindow(WindowOptions{Title: "Drag", Width: 240, Height: 160}, newView(func(*Cx) Element {
		return Div().ID("root").Width(240).Height(160).Child(
			Slider("sl", 25, 0, 100).Width(180).OnChangeEnd(func(*Cx, float32) {
				panic("phaseB-hide-boom")
			}),
		)
	}))
	winHide := app.OpenWindow(WindowOptions{Title: "ToHide", Width: 200, Height: 120}, emptyView())
	dragSpy := p.auditWins[0]
	hideSpy := p.auditWins[1]
	winDrag.rt.produceFrame(true)
	winHide.rt.produceFrame(true)

	pt := stage1ElementCenter(t, winDrag.rt, "root/sl")
	ph := (*platformHandler)(winDrag.rt)
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 20, Y: pt.Y})

	// Hide winHide inside Phase A so its platform Hide is deferred in syncModalState's local hides batch.
	hidInPhaseA := false
	dragSpy.onModalBlocked = func(blocked bool) {
		if blocked && !hidInPhaseA {
			hidInPhaseA = true
			winHide.Hide()
		}
	}

	p.posts = nil
	var caught any
	func() {
		defer func() { caught = recover() }()
		app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 160, Height: 100}, emptyView())
	}()

	if caught != "phaseB-hide-boom" || !hidInPhaseA || hideSpy.hides != 0 ||
		len(app.pendingPlatformHides) != 1 || len(p.posts) != 1 || !app.modalSync.drainPosted {
		t.Fatalf("Phase B panic lost pendingPlatformHides: caught=%v hidA=%v hides=%d pendingHides=%d posts=%d posted=%v",
			caught, hidInPhaseA, hideSpy.hides, len(app.pendingPlatformHides), len(p.posts), app.modalSync.drainPosted)
	}

	for _, fn := range slices.Clone(p.posts) {
		fn()
	}
	if hideSpy.hides != 1 || len(app.pendingPlatformHides) != 0 || app.modalSync.drainPosted {
		t.Fatalf("fallback drain did not deliver restored platform Hide: hides=%d pendingHides=%d posted=%v",
			hideSpy.hides, len(app.pendingPlatformHides), app.modalSync.drainPosted)
	}
	app.windows[len(app.windows)-1].handle.Close()
}

func TestWindowModalityPhaseDecouple_HeadlessTrayOpenAndSetWindowActiveOverridePendingLWW(t *testing.T) {
	t.Run("TrayOpenPanelOverridesStalePendingHeadlessActivate", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 220, Height: 120})
		defer h.Close()

		var w2 *Window
		var tr *Tray
		h.do(func() {
			w2 = h.app.OpenWindow(WindowOptions{Title: "W2", Width: 180, Height: 100}, emptyView())
			var err error
			tr, err = h.app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Root: emptyView()},
			})
			must(t, err)
			h.Window().Activate()

			// Defer W2 activation while h.w is building, then exit building and open tray panel before pump.
			h.w.building = true
			w2.Activate()
			h.w.building = false
			tr.OpenPanel()
		})
		h.Settle()

		var trayActive, w2Active, pendingNil bool
		h.do(func() {
			trayActive = tr.panel.rt.winActive.value
			w2Active = w2.rt.winActive.value
			pendingNil = h.app.modalSync.pendingHeadlessActivate == nil
		})
		if !trayActive || w2Active || !pendingNil {
			t.Fatalf("stale pendingHeadlessActivate stole focus from newly opened tray panel: tray=%v w2=%v pendingNil=%v",
				trayActive, w2Active, pendingNil)
		}
	})

	t.Run("SetWindowActiveOverridesStalePendingHeadlessActivate", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 220, Height: 120})
		defer h.Close()

		var w2, w3 *Window
		h.do(func() {
			w2 = h.app.OpenWindow(WindowOptions{Title: "W2", Width: 180, Height: 100}, emptyView())
			w3 = h.app.OpenWindow(WindowOptions{Title: "W3", Width: 180, Height: 100}, emptyView())
			h.Window().Activate()

			h.w.building = true
			w2.Activate()
			h.w.building = false
		})
		h3 := &Headless{headlessApp: h.headlessApp, w: w3.rt}
		h3.SetWindowActive(true)
		h.Settle()

		var w2Active, w3Active, pendingNil bool
		h.do(func() {
			w2Active = w2.rt.winActive.value
			w3Active = w3.rt.winActive.value
			pendingNil = h.app.modalSync.pendingHeadlessActivate == nil
		})
		if w2Active || !w3Active || !pendingNil {
			t.Fatalf("stale pendingHeadlessActivate stole focus from SetWindowActive(true): w2=%v w3=%v pendingNil=%v",
				w2Active, w3Active, pendingNil)
		}
	})
}
