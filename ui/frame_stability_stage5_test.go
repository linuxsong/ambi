package ui

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

// stage5ModalFrameSpyPlatform records both platform frame requests and outbound
// modal block transitions so tests can check mid-callback invariants together
// with multi-window batch revocation.
type stage5ModalFrameSpyPlatform struct {
	fakeTrayPanelPlatform
	wins          []*stage5ModalFrameSpyWindow
	nextModalHook func(*stage5ModalFrameSpyWindow)
}

type stage5ModalFrameSpyWindow struct {
	fakeTrayPanelWindow
	frameRequests  int
	modalBlocked   bool
	onModalBlocked func(bool)
}

func (w *stage5ModalFrameSpyWindow) RequestFrame() {
	w.frameRequests++
}

func (w *stage5ModalFrameSpyWindow) SetModalBlocked(blocked bool) {
	w.modalBlocked = blocked
	if w.onModalBlocked != nil {
		w.onModalBlocked(blocked)
	}
}

func (w *stage5ModalFrameSpyWindow) ModalAttention() {}

type stage5CommitCompWindow struct {
	*headlessCompositedWindow
	commits  int
	onCommit func()
}

func (w *stage5CommitCompWindow) CommitComposition() {
	w.commits++
	if w.onCommit != nil {
		w.onCommit()
	}
}

func (p *stage5ModalFrameSpyPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &stage5ModalFrameSpyWindow{fakeTrayPanelWindow: fakeTrayPanelWindow{handler: h}}
	if p.nextModalHook != nil {
		p.nextModalHook(w)
		p.nextModalHook = nil
	}
	p.wins = append(p.wins, w)
	p.fakeTrayPanelPlatform.wins = append(p.fakeTrayPanelPlatform.wins, &w.fakeTrayPanelWindow)
	return w, nil
}

type stage5HostScrollWindow struct {
	stage3TestWindow
	scrollHandled bool
}

func (w *stage5HostScrollWindow) HostScroll(id string, ev platform.ScrollEvent) bool {
	w.events = append(w.events, stage3HostEvent{kind: "scroll", id: id})
	return w.scrollHandled
}

type stage5HostScrollPlatform struct {
	stage3TestPlatform
	scrollWins []*stage5HostScrollWindow
}

func (p *stage5HostScrollPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &stage5HostScrollWindow{
		stage3TestWindow: stage3TestWindow{fakeTrayPanelWindow: fakeTrayPanelWindow{handler: h}},
		scrollHandled:    true,
	}
	p.scrollWins = append(p.scrollWins, w)
	p.testWins = append(p.testWins, &w.stage3TestWindow)
	p.fakeTrayPanelPlatform.wins = append(p.fakeTrayPanelPlatform.wins, &w.fakeTrayPanelWindow)
	return w, nil
}

func stage5DispatchClick(t *testing.T, rt *windowRuntime, targetID string) {
	t.Helper()
	pt := stage1ElementCenter(t, rt, targetID)
	ph := (*platformHandler)(rt)
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
	ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
}

func stage5InvokeAgentAct(w *windowRuntime, target string) agent.Response {
	var out agent.Response
	s := &agentSession{
		app:     w.app,
		granted: Mutate,
		hello:   true,
		out:     func(r agent.Response) { out = r },
	}
	raw, _ := json.Marshal(agent.ActParams{
		Window: w.id,
		Rev:    w.semRev,
		Target: target,
		Op:     agent.OpActivate,
	})
	s.handle(agent.Request{ID: 1, Method: "act", Params: raw})
	return out
}

func TestStage5CoreCompositionCounterexamples(t *testing.T) {
	t.Run("OnClick_ClosePanel_OpenPanel_FitContent_MeasureAndCancelMatrix", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var itemCount Value[int]
		itemCount.Set(1)

		var mode string
		var openEvents []bool
		var tr *Tray
		var panelReqMid, showsMid int
		var panelOpenMid, frameSwappedMid bool

		panelView := newView(func(cx *Cx) Element {
			n := itemCount.Get(cx)
			col := Div().ID("panel-root").Width(280).Column().Padding(8).Gap(4).Child(
				Button("run-btn", "Run").Height(30).OnClick(func(*Cx) {
					beforeFrame := tr.panel.rt.presented
					beforeGen := tr.panel.rt.gen
					fp := p.panels[0]
					switch mode {
					case "reopen-taller":
						itemCount.Set(6)
						tr.ClosePanel()
						tr.OpenPanel()
					case "cancel-close":
						tr.ClosePanel()
						tr.OpenPanel()
						tr.ClosePanel()
					case "cancel-toggle":
						tr.ClosePanel()
						tr.OpenPanel()
						tr.TogglePanel()
					case "cancel-destroy":
						tr.ClosePanel()
						tr.OpenPanel()
						tr.Close()
					}
					panelReqMid = fp.requests
					showsMid = len(fp.shows)
					panelOpenMid = tr.PanelOpen()
					frameSwappedMid = tr.panel == nil || tr.panel.rt.presented != beforeFrame || tr.panel.rt.gen != beforeGen
				}),
			)
			for i := range n {
				col.Child(Div().Height(22).Child(Text("row-" + string(rune('a'+i)))))
			}
			return col
		})

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:        280,
				Height:       420,
				FitContent:   true,
				OnOpenChange: func(open bool) { openEvents = append(openEvents, open) },
				Root:         panelView,
			},
		})
		must(t, err)

		// Subcase A: OnClick -> itemCount grows + ClosePanel + OpenPanel(FitContent).
		mode = "reopen-taller"
		tr.OpenPanel()
		fp := p.panels[0]
		h1 := fp.showSizes[0].H
		initialShows := len(fp.shows)

		rt := tr.panel.rt
		pt := stage1ElementCenter(t, rt, "panel-root/run-btn")
		ph := (*platformHandler)(rt)
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
		fp.requests = 0
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})

		if panelReqMid != 0 || showsMid != initialShows || panelOpenMid || frameSwappedMid {
			t.Fatalf("FitContent pendingOpen leaked synchronously mid-input: req=%d shows=%d->%d open=%v swapped=%v",
				panelReqMid, initialShows, showsMid, panelOpenMid, frameSwappedMid)
		}
		if !tr.PanelOpen() || len(fp.shows) != initialShows+1 || fp.showSizes[len(fp.showSizes)-1].H <= h1 {
			t.Fatalf("safe exit FitContent reopen mismatch: open=%v shows=%d->%d sizes=%+v (h1=%v)",
				tr.PanelOpen(), initialShows, len(fp.shows), fp.showSizes, h1)
		}
		if !slices.Equal(openEvents, []bool{true, false, true}) {
			t.Fatalf("OnOpenChange sequence = %v, want [true false true]", openEvents)
		}

		// Subcase B & C: cancel pendingOpen via ClosePanel, then TogglePanel.
		for _, cancelMode := range []string{"cancel-close", "cancel-toggle"} {
			mode = cancelMode
			showsBefore := len(fp.shows)
			eventsBefore := len(openEvents)
			pt = stage1ElementCenter(t, rt, "panel-root/run-btn")
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
			fp.requests = 0
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})

			if tr.PanelOpen() || len(fp.shows) != showsBefore {
				t.Fatalf("%s failed to cancel pendingOpen cleanly: open=%v shows=%d->%d",
					cancelMode, tr.PanelOpen(), showsBefore, len(fp.shows))
			}
			gotTail := openEvents[eventsBefore:]
			if !slices.Equal(gotTail, []bool{false}) {
				t.Fatalf("%s emitted spurious OnOpenChange: %v, want [false]", cancelMode, gotTail)
			}
			// Subsequent idle OpenPanel must still succeed normally.
			tr.OpenPanel()
			if !tr.PanelOpen() {
				t.Fatalf("%s left tray unable to reopen", cancelMode)
			}
		}

		// Subcase D: Destroy inside same callback after ClosePanel + OpenPanel.
		mode = "cancel-destroy"
		showsBeforeDestroy := len(fp.shows)
		eventsBeforeDestroy := len(openEvents)
		pt = stage1ElementCenter(t, rt, "panel-root/run-btn")
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
		fp.requests = 0
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})

		if tr.PanelOpen() || len(fp.shows) != showsBeforeDestroy {
			t.Fatalf("Destroy after pendingOpen showed ghost tray: open=%v shows=%d->%d",
				tr.PanelOpen(), showsBeforeDestroy, len(fp.shows))
		}
		if !slices.Equal(openEvents[eventsBeforeDestroy:], []bool{false}) {
			t.Fatalf("Destroy emitted wrong OnOpenChange tail: %v", openEvents[eventsBeforeDestroy:])
		}
	})

	t.Run("OnClick_Opens_Modal_CrossWindow_BatchRevocation_Convergence_And_FIFO", func(t *testing.T) {
		p := &stage5ModalFrameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var winMain, winSibling, modalWin *Window
		var pop1Dismissed, pop2Dismissed bool
		var siblingDragEnded bool
		var trace []string
		var mainSpy, siblingSpy *stage5ModalFrameSpyWindow
		var midReqMain, midReqSibling int
		var sawSiblingRevokedBeforeOutbound, blockedMidMain, blockedMidSibling bool
		var busyKeyDownRet, busyKeyUpRet bool
		var mBtn2Pt Point

		pop1Open, pop2Open := true, true
		winSibling = app.OpenWindow(WindowOptions{Title: "Sibling", Width: 300, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("sib-root").Width(300).Height(160).Child(
				Slider("sl", 30, 0, 100).Width(200).
					OnChangeEnd(func(*Cx, float32) { siblingDragEnded = true }),
			)
		}))
		defer winSibling.Close()
		siblingSpy = p.wins[0]
		winSibling.rt.produceFrame(true)

		// Establish an active drag session on sibling window before opening the modal.
		slPt := stage1ElementCenter(t, winSibling.rt, "sib-root/sl")
		sibPH := (*platformHandler)(winSibling.rt)
		sibPH.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: slPt.X, Y: slPt.Y})
		sibPH.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: slPt.X, Y: slPt.Y, Clicks: 1})

		winMain = app.OpenWindow(WindowOptions{Title: "Main", Width: 360, Height: 240}, newView(func(*Cx) Element {
			col := Div().ID("main-root").Width(360).Height(240).Column().Child(
				Button("open-modal", "Open Modal").Width(140).Height(40).OnClick(func(*Cx) {
					mainSpy.frameRequests = 0
					siblingSpy.frameRequests = 0
					// Simulate sibling actively dispatching with a queued stale input prior to modal reveal.
					winSibling.rt.inputDispatchDepth = 1
					winSibling.rt.pendingInputs = append(winSibling.rt.pendingInputs, pendingInput{
						kind:    pendingInputPointer,
						hideGen: winSibling.rt.hideGeneration,
					})
					p.nextModalHook = func(*stage5ModalFrameSpyWindow) {}
					siblingSpy.onModalBlocked = func(blocked bool) {
						if blocked {
							sawSiblingRevokedBeforeOutbound = winSibling.rt.activeDispatchAborted && len(winSibling.rt.pendingInputs) == 0
						}
					}

					modalWin = app.OpenWindow(WindowOptions{
						Title:  "Modal",
						Width:  260,
						Height: 160,
						Kind:   WindowKindDialog,
						Modal:  WindowModalityApplication,
					}, newView(func(*Cx) Element {
						return Div().ID("m-root").Width(260).Height(160).Column().Child(
							Button("m-first", "First").Height(32).OnClick(func(*Cx) { trace = append(trace, "m-first") }),
							Button("m-second", "Second").Height(32).OnClick(func(*Cx) { trace = append(trace, "m-second") }),
						)
					}))
					winSibling.rt.inputDispatchDepth = 0
					modalWin.rt.produceFrame(true)

					midReqMain = mainSpy.frameRequests
					midReqSibling = siblingSpy.frameRequests
					blockedMidMain = winMain.rt.isModalBlocked()
					blockedMidSibling = winSibling.rt.isModalBlocked()

					// Modal-blocked window key events keep Up=true / Down=true without queueing.
					busyKeyDownRet = (*platformHandler)(winMain.rt).Key(platform.KeyEvent{Down: true, Key: "x"})
					busyKeyUpRet = (*platformHandler)(winMain.rt).Key(platform.KeyEvent{Down: false, Key: "x"})

					// Reentrant pointer events into modalWin while winMain is mid-callback: queued in FIFO order.
					m1 := stage1ElementCenter(t, modalWin.rt, "m-root/m-first")
					mBtn2Pt = stage1ElementCenter(t, modalWin.rt, "m-root/m-second")
					mph := (*platformHandler)(modalWin.rt)
					modalWin.rt.inputDispatchDepth++
					modalWin.rt.inputHitLocked = true
					mph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: m1.X, Y: m1.Y, Clicks: 1})
					mph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: m1.X, Y: m1.Y, Clicks: 1})
					mph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: mBtn2Pt.X, Y: mBtn2Pt.Y, Clicks: 1})
					mph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: mBtn2Pt.X, Y: mBtn2Pt.Y, Clicks: 1})
					modalWin.rt.inputHitLocked = false
					modalWin.rt.inputDispatchDepth--
					modalWin.rt.runInputSafeExit()
				}),
			)
			if pop1Open {
				col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 100, Width: 90, Height: 28}).
					OnDismiss(func(*Cx) { pop1Open = false; pop1Dismissed = true }).Content(Text("P1")))
			}
			if pop2Open {
				col.Child(Popover("p2").AnchorRect(Rect{X: 120, Y: 100, Width: 90, Height: 28}).
					OnDismiss(func(*Cx) { pop2Open = false; pop2Dismissed = true }).Content(Text("P2")))
			}
			return col
		}))
		defer winMain.Close()
		mainSpy = p.wins[1]
		winMain.rt.produceFrame(true)

		// First finish sliding movement on sibling so capture & dragStarted are both active.
		sibPH.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: slPt.X + 12, Y: slPt.Y})

		stage5DispatchClick(t, winMain.rt, "main-root/open-modal")
		if modalWin != nil {
			defer modalWin.Close()
		}

		if midReqMain != 0 || midReqSibling != 0 {
			t.Fatalf("RequestFrame leaked during modal open callback: main=%d sibling=%d", midReqMain, midReqSibling)
		}
		if !blockedMidMain || !blockedMidSibling || !sawSiblingRevokedBeforeOutbound {
			t.Fatalf("cross-window modal block / batch revocation mismatch: main=%v sibling=%v beforeOutbound=%v",
				blockedMidMain, blockedMidSibling, sawSiblingRevokedBeforeOutbound)
		}
		if !busyKeyDownRet || !busyKeyUpRet || len(winMain.rt.pendingInputs) != 0 {
			t.Fatalf("blocked Key contract mismatch: down=%v up=%v pending=%d",
				busyKeyDownRet, busyKeyUpRet, len(winMain.rt.pendingInputs))
		}
		if !siblingDragEnded || winSibling.rt.captureID() != "" {
			t.Fatalf("sibling drag cleanup mismatch: ended=%v capture=%q", siblingDragEnded, winSibling.rt.captureID())
		}
		if !pop1Dismissed || !pop2Dismissed || winMain.rt.pendingModalDismiss {
			t.Fatalf("multi-layer dismissal did not converge cleanly: pop1=%v pop2=%v pending=%v",
				pop1Dismissed, pop2Dismissed, winMain.rt.pendingModalDismiss)
		}
		if !slices.Equal(trace, []string{"m-first", "m-second"}) {
			t.Fatalf("modal FIFO order mismatch: got %v, want [m-first m-second]", trace)
		}
	})

	t.Run("FrozenTray_ActiveSplitDrag_AgentBusyRejectsAndPreservesClosePayload", func(t *testing.T) {
		var resizeEnds, btnClicks int
		h := headless(t, emptyView())
		var tray *Tray
		var err error
		h.Run(func(a *App) {
			a.SetAgentHiddenWindowCapability(Mutate)
			tray, err = a.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Width:  320,
					Height: 200,
					Root: newView(func(*Cx) Element {
						return Div().ID("t-root").Width(320).Height(200).Column().Child(
							Split("sp",
								Pane("a", nil).Size(120).MinSize(40).
									OnResizeEnd(func(*Cx, float32) { resizeEnds++ }),
								Pane("b", nil).MinSize(40),
							).Width(300).Height(90),
							Button("act-btn", "Act").Height(32).OnClick(func(*Cx) { btnClicks++ }),
						)
					}),
				},
			})
		})
		must(t, err)
		must(t, h.OpenTrayPanel(0))
		th, err := h.TrayPanelWindow(0)
		must(t, err)

		divPt := mustBounds(t, th, "t-root/sp/a-divider").Center()
		th.PressAt(divPt.X, divPt.Y)
		th.MoveAt(divPt.X+20, divPt.Y)

		var respDuringInput, respDuringFrame agent.Response
		var genFreeze uint64
		var stillFrozen, hasNeedsFrame, stillHasClosePayload bool
		var clicksMid, resizeEndsMid int

		th.do(func() {
			// Freeze tray while split drag is active, then dirty window so close payload remains pending.
			th.w.inputDispatchDepth = 1
			th.w.inputHitLocked = true
			tray.ClosePanel()
			th.w.needsFrame = true
			genFreeze = th.w.gen

			respDuringInput = stage5InvokeAgentAct(th.w, "t-root/act-btn")
			clicksMid = btnClicks
			resizeEndsMid = resizeEnds
			stillFrozen = th.w.frozenTrayPanel()
			hasNeedsFrame = th.w.needsFrame
			stillHasClosePayload = th.w.pendingTrayClose || th.w.pendingTrayClosePayload.plan.hasDragEnd
			th.w.inputHitLocked = false
			th.w.inputDispatchDepth = 0

			// Also verify Agent reject during producingFrame before any action/flush.
			th.w.producingFrame = true
			respDuringFrame = stage5InvokeAgentAct(th.w, "t-root/act-btn")
			th.w.producingFrame = false
		})

		if respDuringInput.Error == nil || respDuringInput.Error.Code != agent.ErrFailed {
			t.Fatalf("input-busy frozen agent act = %+v, want ErrFailed", respDuringInput)
		}
		if respDuringFrame.Error == nil || respDuringFrame.Error.Code != agent.ErrFailed {
			t.Fatalf("producingFrame frozen agent act = %+v, want ErrFailed", respDuringFrame)
		}
		if clicksMid != 0 || resizeEndsMid != 0 || !stillFrozen || !hasNeedsFrame || !stillHasClosePayload {
			t.Fatalf("frozen agent rejection disturbed pending close/payload: clicks=%d ends=%d frozen=%v nf=%v closePending=%v gen=%d",
				clicksMid, resizeEndsMid, stillFrozen, hasNeedsFrame, stillHasClosePayload, genFreeze)
		}

		// Leaving input busy / running safe exit + next frame converges pending close cleanly once.
		th.do(func() {
			th.w.runInputSafeExit()
		})
		th.Settle()
		th.do(func() {
			if resizeEnds != 1 {
				t.Fatalf("frozen split OnResizeEnd expected 1 delivery, got %d", resizeEnds)
			}
		})

		// Reopening tray later starts a new open generation and is not killed by stale close state.
		must(t, h.OpenTrayPanel(0))
		th.do(func() {
			if !tray.PanelOpen() || th.w.frozenTrayPanel() {
				t.Fatalf("reopened tray failed after stale close settle: open=%v frozen=%v", tray.PanelOpen(), th.w.frozenTrayPanel())
			}
		})
		noErrors(t, th)
		noErrors(t, h)
	})

	t.Run("Busy_ExternalDragDrop_CountedFileHandle_And_DropHide_NoDoubleClose", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var winRT *windowRuntime
		var dstPt Point
		var leaves, drops, overCalls int
		var nestedMoveOp, nestedDropOp DropOperation
		var midRequests int
		attemptedBusy := false
		fh1 := &dndCloseFileHandle{path: "/tmp/stage5_one.txt"}
		fh2 := &dndCloseFileHandle{path: "/tmp/stage5_two.txt"}

		win := app.OpenWindow(WindowOptions{Title: "ExtDnDBusy", Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("scroller").Width(320).Height(240).OverflowYScroll().Child(
				Div().ID("tall").Width(300).Height(600).Column().Child(
					Div().ID("dst").Width(200).Height(120).
						OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
							if e.Leave {
								leaves++
								return DropNone
							}
							overCalls++
							if !attemptedBusy {
								attemptedBusy = true
								nestedMoveOp = winRT.externalDragMove(Point{X: dstPt.X + 4, Y: dstPt.Y + 4}, DataFormatText, DropCopy)
								nestedDropOp = winRT.externalDragDrop(dstPt, DataFormatFiles, DropCopy, FilesPackage(fh1, fh2))
								midRequests = p.spyWins[0].frameRequests
							}
							return DropCopy
						}).
						OnExternalDrop(DataFormatFiles, func(cx *Cx, _ ExternalDropEvent) bool {
							drops++
							cx.Window().Hide()
							return true
						}),
				),
			)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		dstPt = stage1ElementCenter(t, winRT, "scroller/tall/dst")
		p.spyWins[0].frameRequests = 0
		_ = winRT.externalDragMove(dstPt, DataFormatFiles, DropCopy)

		if nestedMoveOp != DropNone || nestedDropOp != DropNone || midRequests != 0 {
			t.Fatalf("busy external DnD leaked op or RequestFrame: move=%v drop=%v req=%d",
				nestedMoveOp, nestedDropOp, midRequests)
		}
		if winRT.interact.dnd != nil || leaves != 1 || drops != 0 || fh1.closed != 1 || fh2.closed != 1 || overCalls != 1 {
			t.Fatalf("busy drop state/close mismatch: dnd=%+v leaves=%d drops=%d closed=(%d,%d) over=%d",
				winRT.interact.dnd, leaves, drops, fh1.closed, fh2.closed, overCalls)
		}

		// Subcase B: Delivered OnExternalDrop accepts package and hides window; package must NOT be double-closed.
		attemptedBusy = true
		leaves, drops = 0, 0
		fhKeep := &dndCloseFileHandle{path: "/tmp/stage5_keep.txt"}
		_ = winRT.externalDragMove(dstPt, DataFormatFiles, DropCopy)
		op := winRT.externalDragDrop(dstPt, DataFormatFiles, DropCopy, FilesPackage(fhKeep))
		if op != DropCopy || drops != 1 || leaves != 1 || fhKeep.closed != 0 || !winRT.hidden {
			t.Fatalf("accepted drop+Hide double-closed or failed: op=%v drops=%d leaves=%d closed=%d hidden=%v",
				op, drops, leaves, fhKeep.closed, winRT.hidden)
		}
	})
}

func TestStage5MatrixAndRedTeamIntegration(t *testing.T) {
	t.Run("M7_Modal_ClearsKeyCapture_And_PostCommitReentrancyGates", func(t *testing.T) {
		p := &stage5ModalFrameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		win := app.OpenWindow(WindowOptions{Title: "HostKC", Width: 320, Height: 200}, newView(func(*Cx) Element {
			return Div().ID("root").Width(320).Height(200).Child(
				Button("b", "Btn").Width(100).Height(32),
			)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		// Enable key capture, then open an application modal -> keyCapture cleared synchronously and input blocked.
		rt.keyCapture = true
		mw := app.OpenWindow(WindowOptions{Title: "Modal", Width: 200, Height: 120, Kind: WindowKindDialog, Modal: WindowModalityApplication}, emptyView())
		defer mw.Close()

		if rt.keyCapture || !rt.isModalBlocked() {
			t.Fatalf("modal open failed to clear keyCapture or block parent: keyCapture=%v blocked=%v",
				rt.keyCapture, rt.isModalBlocked())
		}

		// Verify producingFrame and hit-locked reentrancy guards defer cleanly without swapping frame.
		beforeGenM7 := rt.gen
		rt.producingFrame = true
		rt.produceFrame(true)
		rt.producingFrame = false
		if !rt.reentrantFrameAsked || rt.gen != beforeGenM7 {
			t.Fatalf("producingFrame guard failed: reentrant=%v gen=%d->%d", rt.reentrantFrameAsked, beforeGenM7, rt.gen)
		}
		rt.reentrantFrameAsked = false
		rt.inputDispatchDepth = 1
		rt.inputHitLocked = true
		rt.produceFrame(true)
		rt.inputHitLocked = false
		rt.inputDispatchDepth = 0
		if !rt.deferredInputFrame || rt.gen != beforeGenM7 {
			t.Fatalf("hit-locked produceFrame guard failed: deferred=%v gen=%d->%d", rt.deferredInputFrame, beforeGenM7, rt.gen)
		}
		rt.deferredInputFrame = false
	})

	t.Run("M8_HiddenPresented_VisiblePlatform_And_PostCommitNestedCommit", func(t *testing.T) {
		p := &stage5ModalFrameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		count := 0
		nestedRan := false
		var v View
		var rt *windowRuntime
		v = newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Button("trigger", "Trigger").Height(32).OnClick(func(*Cx) {
					count++
				}),
			)
		})
		win := app.OpenWindow(WindowOptions{Title: "HiddenGPU", Width: 240, Height: 160}, v)
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		// Contract: hidden==true && !platHidden still renders updated presented frame when requested.
		win.Hide()
		rt.platHidden = false
		beforeGen := rt.gen
		count++
		rt.invalidate(v)
		rt.produceFrame(true)
		if rt.gen == beforeGen {
			t.Fatalf("hidden && !platHidden skipped GPU frame production: gen stayed %d", rt.gen)
		}

		// Legitimate out-of-frame nested commit inside phaseDraining postCommit callback.
		win.Activate()
		rt.postCommit = append(rt.postCommit, postCommitEvent{
			kind:  postCommitPointerLeave,
			id:    "root/trigger",
			owner: v,
			onSimple: func(*Cx) {
				nestedRan = true
				rt.invalidate(v)
				rt.produceFrame(true)
			},
		})
		genBeforeNested := rt.gen
		rt.drainPostCommit()
		if !nestedRan || rt.gen <= genBeforeNested || rt.commitPhase != phaseIdle {
			t.Fatalf("postCommit nested produceFrame mismatch: ran=%v gen=%d->%d phase=%d",
				nestedRan, genBeforeNested, rt.gen, rt.commitPhase)
		}
	})

	t.Run("M9_WrongButtonUpIgnored_And_DuplicateSameButtonUpDeduplicated", func(t *testing.T) {
		var endCalls int
		w0 := float32(120)
		h := headless(t, newView(func(*Cx) Element {
			return Split("sp",
				Pane("a", nil).Size(w0).MinSize(40).
					OnResizeEnd(func(_ *Cx, v float32) {
						endCalls++
						w0 = v
					}),
				Pane("b", nil).MinSize(40),
			).Width(300).Height(100)
		}))

		divPt := mustBounds(t, h, "sp/a-divider").Center()
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: divPt.X, Y: divPt.Y})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: divPt.X, Y: divPt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: divPt.X + 20, Y: divPt.Y, Button: platform.ButtonLeft})
			// Non-initiating right button Up MUST NOT unlock active left Split drag.
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonRight, X: divPt.X + 20, Y: divPt.Y, Clicks: 1})
			if h.w.captureID() != "sp/a-divider" {
				t.Fatalf("wrong button Up unlocked active Split drag: capture=%q", h.w.captureID())
			}
			// Normal left Up triggers once; a second spurious left Up is ignored cleanly.
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: divPt.X + 20, Y: divPt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: divPt.X + 20, Y: divPt.Y, Clicks: 1})
			if endCalls != 1 || h.w.captureID() != "" || h.w.interact.normalUp.active {
				t.Fatalf("Split duplicate Up contract failed: endCalls=%d capture=%q normalUp=%+v",
					endCalls, h.w.captureID(), h.w.interact.normalUp)
			}
		})
		noErrors(t, h)
	})

	t.Run("M10_Scrollbar_Slider_TextSelect_UnitArea_ComboCleanup", func(t *testing.T) {
		showControls := true
		var sliderEnds int
		v := newView(func(*Cx) Element {
			if !showControls {
				return Div().ID("empty").Width(320).Height(240)
			}
			return Div().ID("root").Width(320).Height(240).Column().Gap(6).Child(
				Div().ID("scroller").Width(200).Height(80).OverflowYScroll().
					Child(Div().Width(180).Height(320).Shrink(0)),
				Slider("sl", 25, 0, 100).Width(200).OnChangeEnd(func(*Cx, float32) { sliderEnds++ }),
				TextArea("ta", "first line\nsecond line\nthird line").Width(200).Height(70),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240})
		defer h.Close()

		// 1. Start TextArea unit selection + area drag, then remove all controls on tree rebuild.
		bTA := mustBounds(t, h, "root/ta")
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: bTA.X + 8, Y: bTA.Y + 8, Clicks: 2})
			if !h.w.interact.matchesSelectUnit("root/ta") {
				t.Fatalf("expected active selectUnit before removal, got %+v", h.w.interact.selectUnit)
			}
			showControls = false
			h.w.invalidate(v)
		})
		h.nextFrame()
		h.ReleaseAt(bTA.X+8, bTA.Y+8)
		h.do(func() {
			if h.w.interact.captureID() != "" || h.w.interact.selectUnit.token != 0 || h.w.interact.areaDrag.token != 0 {
				t.Fatalf("control removal left text select ledger dirty: cap=%q unit=%+v area=%+v",
					h.w.interact.captureID(), h.w.interact.selectUnit, h.w.interact.areaDrag)
			}
		})

		// 2. Remount, drag scrollbar thumb, then remove while dragging.
		update(h, v, func() { showControls = true })
		h.do(func() {
			n := h.w.presented.byID.get("root/scroller")
			if n == nil {
				t.Fatal("missing root/scroller")
			}
			track, ok := n.scrollbar(h.w.presented.window(n).visible())
			if !ok {
				t.Fatal("missing vertical scrollbar track")
			}
			pt := h.w.presented.window(n).point(track.Center())
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
			if h.w.interact.scroll.id != "root/scroller" || h.w.interact.scroll.token == 0 {
				t.Fatalf("scrollbar drag did not start: %+v", h.w.interact.scroll)
			}
		})
		update(h, v, func() { showControls = false })
		h.do(func() {
			if h.w.interact.scroll.id != "" || h.w.interact.captureID() != "" {
				t.Fatalf("scrollbar drag survived container unmount: scroll=%+v cap=%q",
					h.w.interact.scroll, h.w.interact.captureID())
			}
		})
		_ = sliderEnds
		noErrors(t, h)
	})

	t.Run("M12_Tabs_SameID_Replacement_MidPress_And_KeyboardDeleteLayerClose", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		active := "a"
		includeA := true
		gen := 1
		var closesG1, closesG2 int
		var openModalOnDelete bool
		var modalWin *Window

		var tabsView View
		tabsView = newView(func(*Cx) Element {
			curGen := gen
			tb := Tabs("tabs", active).Width(280).
				OnSelect(func(_ *Cx, key string) { active = key }).
				OnClose(func(_ *Cx, key string) {
					if curGen == 1 {
						closesG1++
					} else {
						closesG2++
					}
					if openModalOnDelete {
						openModalOnDelete = false
						includeA = false
						modalWin = app.OpenWindow(WindowOptions{
							Title: "TabModal", Width: 200, Height: 100, Kind: WindowKindDialog, Modal: WindowModalityApplication,
						}, emptyView())
					}
				})
			if includeA {
				tb.Tab("a", "TabA")
			}
			tb.Tab("b", "TabB")
			return Div().ID("root").Width(320).Height(120).Column().Child(tb)
		})
		win := app.OpenWindow(WindowOptions{Title: "TabsSameID", Width: 320, Height: 120}, tabsView)
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		// Press tabs/a/close, unmount tab "a", rebuild next frame restoring same key "a" with gen=2, then release.
		closePt := stage1ElementCenter(t, rt, "root/tabs/a/close")
		ph := (*platformHandler)(rt)
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: closePt.X, Y: closePt.Y})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: closePt.X, Y: closePt.Y, Clicks: 1})
		if rt.captureID() != "root/tabs/a/close" {
			t.Fatalf("expected close button capture, got %q", rt.captureID())
		}

		includeA = false
		rt.invalidate(tabsView)
		rt.produceFrame(true)
		if rt.captureID() != "" {
			t.Fatalf("unmounting captured tab did not clear capture: %q", rt.captureID())
		}

		includeA = true
		gen = 2
		rt.invalidate(tabsView)
		rt.produceFrame(true)
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: closePt.X, Y: closePt.Y, Clicks: 1})
		if closesG1 != 0 || closesG2 != 0 {
			t.Fatalf("same-ID recreated tab fired stale close callback: g1=%d g2=%d", closesG1, closesG2)
		}

		// Keyboard Delete on focused tab bar opens Modal cleanly; next frame commit clears tabClose.
		rt.setFocus("root/tabs", false)
		openModalOnDelete = true
		_ = ph.Key(platform.KeyEvent{Down: true, Key: string(KeyDelete)})
		rt.invalidate(tabsView)
		rt.produceFrame(true)
		if modalWin != nil {
			defer modalWin.Close()
		}
		if closesG2 != 1 || !rt.isModalBlocked() || rt.tabClose.tabID != "" {
			t.Fatalf("keyboard tab close+modal mismatch: closesG2=%d blocked=%v tabClose=%+v",
				closesG2, rt.isModalBlocked(), rt.tabClose)
		}
	})

	t.Run("M13_CascadeHide_IME_ActivateAbort_And_TwicePreeditRecheck", func(t *testing.T) {
		// Subcase A: Child IME OnChange calls parent.Activate() -> entire cascade kept visible.
		cwParent := newHeadlessCompositedWindow()
		cwParent.commitsOnBlur = true
		cwChild := &stage5CommitCompWindow{headlessCompositedWindow: newHeadlessCompositedWindow()}
		cwChild.commitsOnBlur = true
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 320, Height: 240, compositedHost: cwParent})
		t.Cleanup(h.Close)

		var child1, child2, grandchild *Window
		tfText := ""
		changes := 0
		mode := "activate"

		h.Run(func(a *App) {
			parent := h.Window()
			child1 = a.OpenWindow(WindowOptions{Title: "C1", Parent: parent}, newView(func(*Cx) Element {
				return Div().ID("root").Child(
					TextField("tf", tfText).Width(200).OnChange(func(_ *Cx, s string) {
						tfText = s
						changes++
						if mode == "activate" {
							parent.Activate()
						}
					}),
				)
			}))
			grandchild = a.OpenWindow(WindowOptions{Title: "GC", Parent: child1}, emptyView())
			child2 = a.OpenWindow(WindowOptions{Title: "C2", Parent: parent}, emptyView())
		})

		h.do(func() {
			child1.rt.plat = cwChild
			defer func() {
				if child1 != nil && child1.rt != nil {
					child1.rt.plat = nil
				}
			}()
			for _, w := range []*windowRuntime{child1.rt, grandchild.rt, child2.rt} {
				if w.presented == nil {
					w.produceFrame(true)
				}
			}

			// First check: CommitComposition commits via native Text + Preedit and calls Activate -> 1st recheck skips leavePreedit & aborts hide.
			child1.rt.setFocus("root/tf", false)
			cwChild.onCommit = func() {
				ph := (*platformHandler)(child1.rt)
				ph.Text("第一查")
				ph.Preedit("", 0)
			}
			child1.rt.preeditInput("第一查", len("第一查"))
			h.Window().Hide()
			if cwChild.commits != 1 || changes != 1 || tfText != "第一查" || h.w.hidden || child1.rt.hiddenByParent || grandchild.rt.hiddenByParent || child2.rt.hiddenByParent {
				t.Fatalf("CommitComposition IME recheck did not preserve cascade: commits=%d changes=%d tf=%q hidden=%v/%v/%v/%v",
					cwChild.commits, changes, tfText, h.w.hidden, child1.rt.hiddenByParent, grandchild.rt.hiddenByParent, child2.rt.hiddenByParent)
			}

			// Second check: CommitComposition leaves composing true -> leavePreedit commits -> OnChange calls Activate -> 2nd recheck aborts hide.
			changes = 0
			tfText = ""
			child1.rt.invalidate(child1.rt.root)
			child1.rt.produceFrame(true)
			cwChild.onCommit = nil
			child1.rt.preeditInput("初始", len("初始"))
			h.Window().Hide()

			if cwChild.commits != 2 || changes != 1 || tfText != "初始" || h.w.hidden || child1.rt.hiddenByParent || grandchild.rt.hiddenByParent || child2.rt.hiddenByParent {
				t.Fatalf("child IME leavePreedit Activate did not keep cascade visible: commits=%d changes=%d tf=%q hidden=%v/%v/%v/%v",
					cwChild.commits, changes, tfText, h.w.hidden, child1.rt.hiddenByParent, grandchild.rt.hiddenByParent, child2.rt.hiddenByParent)
			}

			// Subcase C: Normal completion without Activate flushes preedit cleanly and hides entire cascade.
			changes = 0
			tfText = ""
			mode = "allow-hide"
			child1.rt.invalidate(child1.rt.root)
			child1.rt.produceFrame(true)
			child1.rt.preeditInput("补充", len("补充"))
			h.Window().Hide()

			if changes != 1 || tfText != "补充" || child1.rt.composing {
				t.Fatalf("cascade hide IME finalize mismatch: changes=%d tf=%q composing=%v", changes, tfText, child1.rt.composing)
			}
			for _, tc := range []*windowRuntime{h.w, child1.rt, grandchild.rt, child2.rt} {
				if !tc.hidden && !tc.hiddenByParent {
					t.Fatalf("cascade hide did not hide window %s", tc.id)
				}
			}
		})
		noErrors(t, h)
	})

	t.Run("M14_M15_WebView_ScrollLatch_Modal_And_BlurCleanup", func(t *testing.T) {
		p := &stage5HostScrollPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		win := app.OpenWindow(WindowOptions{Title: "HostLatch", Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Width(320).Height(240).OverflowYScroll().Column().Child(
				Div().Width(240).Height(120).Shrink(0).Child(
					WebView("wv").Width(240).Height(120),
				),
				Div().ID("spacer").Width(240).Height(320).Shrink(0),
			)
		}))
		defer win.Close()
		rt := win.rt
		sw := p.scrollWins[0]
		rt.produceFrame(true)

		wvPt := stage1ElementCenter(t, rt, "root/wv")
		ph := (*platformHandler)(rt)
		// Establish host hover, host capture, and host scrollLatch.
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: wvPt.X, Y: wvPt.Y})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: wvPt.X, Y: wvPt.Y, Clicks: 1})
		ph.Scroll(platform.ScrollEvent{X: wvPt.X, Y: wvPt.Y, DY: 10, Phase: platform.ScrollBegin, Precise: true})
		if rt.interact.host.captureID != "root/wv" || rt.interact.hostHoverID() != "root/wv" || rt.interact.host.scrollLatch[gestureScroll] != "root/wv" {
			t.Fatalf("expected active host capture/hover/scrollLatch, got %+v", rt.interact.host)
		}

		// Opening a modal revokes all three and sends bounded host release + leave without stray post-modal scrolls.
		mw := app.OpenWindow(WindowOptions{Title: "HostModal", Width: 200, Height: 120, Kind: WindowKindDialog, Modal: WindowModalityApplication}, emptyView())
		defer mw.Close()

		if rt.interact.host.captureID != "" || rt.interact.hostHoverID() != "" ||
			rt.interact.host.scrollLatch[gestureScroll] != "" || rt.interact.wheelLatch[gestureScroll] != "" {
			t.Fatalf("modal failed to clear host session/scrollLatch: host=%+v wheel=%v", rt.interact.host, rt.interact.wheelLatch)
		}

		// Re-establish scrollLatch after modal closes; FocusChanged(false) clears wheelScrolled while Hide clears host/wheel latches.
		mw.Close()
		sw.events = nil
		ph.Scroll(platform.ScrollEvent{X: wvPt.X, Y: wvPt.Y, DY: 8, Phase: platform.ScrollBegin, Precise: true})
		rt.interact.wheelScrolled = true
		ph.FocusChanged(false)
		if rt.interact.wheelScrolled {
			t.Fatal("blur leaked wheelScrolled")
		}
		win.Hide()
		if rt.interact.host.scrollLatch[gestureScroll] != "" || rt.interact.wheelLatch[gestureScroll] != "" ||
			rt.interact.host.captureID != "" || rt.interact.hostHoverID() != "" {
			t.Fatalf("Hide leaked host/wheel session: host=%+v wheel=%v", rt.interact.host, rt.interact.wheelLatch)
		}
	})

	t.Run("RedTeam_AllTenBoundaries_Combined", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var dirty Value[int]
		builds := 0
		var rt *windowRuntime
		var win *Window
		var btnClicks int
		var panicRecovered bool
		var spyMid int
		armPanic := false

		var v View
		v = newView(func(cx *Cx) Element {
			if cx.w == nil || (!cx.w.rechecking && !cx.w.verifying()) {
				builds++
			}
			_ = dirty.Get(cx)
			return Div().ID("rt-root").Width(280).Height(180).Column().Child(
				Button("b1", "B1").Height(36).OnClick(func(*Cx) {
					btnClicks++
					if armPanic {
						armPanic = false
						panic("simulated callback panic")
					}
					dirty.Set(3)
					// Synchronous state churn: multi-mutation must converge without mid-input RequestFrame.
					if btnClicks == 1 {
						(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})
					}
				}),
			)
		})
		win = app.OpenWindow(WindowOptions{Title: "RedTeam10", Width: 280, Height: 180}, v)
		defer win.Close()
		rt = win.rt
		spy := p.spyWins[0]
		rt.produceFrame(true)

		bPt := stage1ElementCenter(t, rt, "rt-root/b1")
		ph := (*platformHandler)(rt)
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: bPt.X, Y: bPt.Y})

		// Bound 9: pending needsFrame triggers AT MOST ONE pre-hit flush even if postCommit re-dirties Value.
		dirty.Set(1)
		rt.needsFrame = true
		rt.discreteInputPending = true
		rt.postCommit = append(rt.postCommit, postCommitEvent{
			kind:  postCommitPointerLeave,
			id:    "rt-root/b1",
			owner: v,
			onSimple: func(*Cx) {
				dirty.Set(2)
				spyMid = spy.frameRequests
			},
		})
		buildsBefore := builds
		spy.frameRequests = 0
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: bPt.X, Y: bPt.Y, Clicks: 1})
		if builds-buildsBefore != 1 {
			t.Fatalf("pre-hit flush looped instead of single-shot flush: builds=%d->%d", buildsBefore, builds)
		}
		if spyMid != 0 || spy.frameRequests != 1 {
			t.Fatalf("pre-hit frame scheduling mismatch: mid=%d afterSafeExit=%d", spyMid, spy.frameRequests)
		}

		// Complete click with mid-callback RequestFrame isolation.
		spy.frameRequests = 0
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: bPt.X, Y: bPt.Y, Clicks: 1})
		if btnClicks != 1 || spy.frameRequests != 1 {
			t.Fatalf("safe-exit coalesced RequestFrame contract mismatch: clicks=%d reqs=%d", btnClicks, spy.frameRequests)
		}

		// Callback panic clears inputDispatchDepth / inputHitLocked so subsequent input is not deadlocked.
		rt.produceFrame(true)
		armPanic = true
		func() {
			defer func() {
				if recover() != nil {
					panicRecovered = true
				}
			}()
			stage5DispatchClick(t, rt, "rt-root/b1")
		}()
		if !panicRecovered || rt.inputDispatchDepth != 0 || rt.inputHitLocked || rt.runningInputSafeExit {
			t.Fatalf("callback panic left input dispatch state jammed: rec=%v depth=%d locked=%v exit=%v",
				panicRecovered, rt.inputDispatchDepth, rt.inputHitLocked, rt.runningInputSafeExit)
		}

		// Post-panic window must still respond normally.
		stage5DispatchClick(t, rt, "rt-root/b1")
		if btnClicks != 3 {
			t.Fatalf("window wedged after callback panic: clicks=%d, want 3", btnClicks)
		}
	})
}

func TestStage5SnapshotFiveStubCategoriesEquivalence(t *testing.T) {
	t.Run("Cat1_CallbackRealHideAndCloseRetiresCaptureWithoutMidFrame", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		dragEnds := 0
		var win *Window
		var reqMid int
		win = app.OpenWindow(WindowOptions{Title: "RealHide", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Div().ID("box").Width(120).Height(60).
					OnDrag(func(_ *Cx, e DragEvent) {
						if e.Phase == DragEnd {
							dragEnds++
						} else if e.Phase == DragStart {
							p.spyWins[0].frameRequests = 0
							win.Hide()
							reqMid = p.spyWins[0].frameRequests
						}
					}),
			)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		pt := stage1ElementCenter(t, rt, "root/box")
		ph := (*platformHandler)(rt)
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 20, Y: pt.Y, Button: platform.ButtonLeft})
		// Hidden window drops/aborts follow-up Up cleanly.
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: pt.X + 20, Y: pt.Y, Clicks: 1})

		if reqMid != 0 || dragEnds != 0 || rt.captureID() != "" || !rt.hidden {
			t.Fatalf("real Hide inside OnDragStart mismatch: reqMid=%d dragEnds=%d cap=%q hidden=%v",
				reqMid, dragEnds, rt.captureID(), rt.hidden)
		}
	})

	t.Run("Cat2_BusyExternalDragNoPreemptionSingleLeaveSingleClose", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var rt *windowRuntime
		var pt Point
		leaves, drops := 0, 0
		fh := &dndCloseFileHandle{path: "/tmp/cat2.txt"}
		reentered := false
		var moveOp, dropOp DropOperation

		win := app.OpenWindow(WindowOptions{Title: "Cat2", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Div().ID("dst").Width(120).Height(80).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							leaves++
							return DropNone
						}
						if !reentered {
							reentered = true
							moveOp = rt.externalDragMove(pt, DataFormatText, DropCopy)
							dropOp = rt.externalDragDrop(pt, DataFormatFiles, DropCopy, FilesPackage(fh))
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool {
						drops++
						return true
					}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		pt = stage1ElementCenter(t, rt, "root/dst")
		_ = rt.externalDragMove(pt, DataFormatFiles, DropCopy)
		if moveOp != DropNone || dropOp != DropNone || leaves != 1 || drops != 0 || fh.closed != 1 || rt.interact.dnd != nil {
			t.Fatalf("Cat2 external DnD contract failed: move=%v drop=%v leaves=%d drops=%d closed=%d dnd=%+v",
				moveOp, dropOp, leaves, drops, fh.closed, rt.interact.dnd)
		}
	})

	t.Run("Cat3_DirtyInsideCallbackPreservesHitFrameUntilSafeExit", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var val Value[int]
		var rt *windowRuntime
		var frameSame bool
		var reqDuring int

		win := app.OpenWindow(WindowOptions{Title: "Cat3", Width: 240, Height: 140}, newView(func(cx *Cx) Element {
			v := val.Get(cx)
			return Div().ID("root").Width(240).Height(140).Child(
				Button("btn", "Mutate").Height(36).OnClick(func(*Cx) {
					beforeF, beforeG := rt.presented, rt.gen
					val.Set(v + 1)
					frameSame = rt.presented == beforeF && rt.gen == beforeG
					reqDuring = p.spyWins[0].frameRequests
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		spy := p.spyWins[0]
		rt.produceFrame(true)

		pt := stage1ElementCenter(t, rt, "root/btn")
		ph := (*platformHandler)(rt)
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
		spy.frameRequests = 0
		ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})

		if !frameSame || reqDuring != 0 || spy.frameRequests != 1 || !rt.needsFrame {
			t.Fatalf("Cat3 frame stability contract failed: frameSame=%v reqDuring=%d reqAfter=%d needsFrame=%v",
				frameSame, reqDuring, spy.frameRequests, rt.needsFrame)
		}
	})

	t.Run("Cat4_ReentrantInputsStrictlyPreserveFIFOCausalOrderAndOuterOwnership", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var trace []string
		var rt *windowRuntime
		var b2Pt, b3Pt Point
		armed := true

		win := app.OpenWindow(WindowOptions{Title: "Cat4", Width: 300, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(160).Row().Gap(8).Child(
				Button("b1", "One").Height(36).OnClick(func(*Cx) {
					trace = append(trace, "b1")
					if armed {
						armed = false
						ph := (*platformHandler)(rt)
						ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: b2Pt.X, Y: b2Pt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: b2Pt.X, Y: b2Pt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: b3Pt.X, Y: b3Pt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: b3Pt.X, Y: b3Pt.Y, Clicks: 1})
						ph.Scroll(platform.ScrollEvent{X: 250, Y: 80, DY: 10, Phase: platform.ScrollNoPhase})
					}
				}),
				Button("b2", "Two").Height(36).OnClick(func(*Cx) { trace = append(trace, "b2") }),
				Button("b3", "Three").Height(36).OnClick(func(*Cx) { trace = append(trace, "b3") }),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		b2Pt = stage1ElementCenter(t, rt, "root/b2")
		b3Pt = stage1ElementCenter(t, rt, "root/b3")
		stage5DispatchClick(t, rt, "root/b1")
		if !slices.Equal(trace, []string{"b1", "b2", "b3"}) {
			t.Fatalf("Cat4 FIFO causality mismatch: got %v, want [b1 b2 b3]", trace)
		}
	})

	t.Run("Cat5_PublicEntrypointsCannotCorruptActiveDnDOrTokenLedger", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var rt *windowRuntime
		var dstPt Point
		var dndBefore, dndAfter *dndState
		checked := false

		win := app.OpenWindow(WindowOptions{Title: "Cat5", Width: 260, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(160).Child(
				Div().ID("dst").Width(160).Height(100).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if !e.Leave && !checked {
							checked = true
							dndBefore = rt.interact.dnd
							// Reentrant handler move attempt MUST NOT replace or mutate active dnd session.
							_ = (*platformHandler)(rt).ExternalDrag(nil, platform.ExternalDragEvent{
								Kind:    platform.ExternalDragMove,
								X:       dstPt.X + 10,
								Y:       dstPt.Y + 10,
								Formats: platform.ClipboardFormat(DataFormatText),
								Allowed: platform.DragOperation(DropMove),
							})
							dndAfter = rt.interact.dnd
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool {
						return false
					}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		dstPt = stage1ElementCenter(t, rt, "root/dst")
		_ = rt.externalDragMove(dstPt, DataFormatFiles, DropCopy)
		if !checked || dndBefore == nil || dndBefore != dndAfter || dndAfter.extFormats != DataFormatFiles {
			t.Fatalf("Cat5 active DnD session was hijacked: checked=%v before=%p after=%p dnd=%+v",
				checked, dndBefore, dndAfter, dndAfter)
		}
		rt.externalDragLeave()
	})
}

func TestStage5ReCaptureZeroLeaks(t *testing.T) {
	show := true
	mode := 0
	var v View
	v = newView(func(*Cx) Element {
		if !show {
			return Div().ID("empty").Size(260)
		}
		switch mode % 4 {
		case 0:
			return Slider("ctrl", 20, 0, 100).Width(216).OnChangeEnd(func(*Cx, float32) {})
		case 1:
			return Split("split", Pane("a", nil).Size(100).OnResizeEnd(func(*Cx, float32) {}), Pane("b", nil))
		case 2:
			return Div().ID("scroll").Width(160).Height(100).OverflowYScroll().
				Child(Div().Width(140).Height(400).Shrink(0))
		default:
			return Button("btn", "Act").Width(120).Height(36).OnClick(func(*Cx) {})
		}
	})
	h := headless(t, v)

	for i := range 100 {
		mode = i
		show = true
		h.do(func() { h.w.invalidate(v) })
		h.nextFrame()

		var pressPt Point
		switch i % 4 {
		case 0:
			pressPt = mustBounds(t, h, "ctrl").Center()
		case 1:
			pressPt = mustBounds(t, h, "split/a-divider").Center()
		case 2:
			h.do(func() {
				n := h.w.presented.byID.get("scroll")
				if n != nil {
					if bar, ok := n.scrollbar(h.w.presented.window(n).visible()); ok {
						pressPt = h.w.presented.window(n).point(bar.Center())
					} else {
						pressPt = Point{155, 25}
					}
				} else {
					pressPt = Point{155, 25}
				}
			})
		default:
			pressPt = mustBounds(t, h, "btn").Center()
		}

		h.PressAt(pressPt.X, pressPt.Y)
		h.MoveAt(pressPt.X+12, pressPt.Y+12)
		update(h, v, func() { show = false })
		h.ReleaseAt(pressPt.X+12, pressPt.Y+12)
	}

	h.do(func() {
		if len(h.w.postCommit) != 0 || len(h.w.pendingInputs) != 0 {
			t.Fatalf("100 recapture cycles leaked queues: postCommit=%d pendingInputs=%d",
				len(h.w.postCommit), len(h.w.pendingInputs))
		}
		if h.w.interact.captureID() != "" || h.w.interact.normalUp.active || h.w.interact.scroll.id != "" {
			t.Fatalf("100 recapture cycles leaked interaction ledger: cap=%q normalUp=%+v scroll=%+v",
				h.w.interact.captureID(), h.w.interact.normalUp, h.w.interact.scroll)
		}
		if h.w.inputDispatchDepth != 0 || h.w.inputHitLocked || len(h.w.interact.hover.chain) > 2 {
			t.Fatalf("100 recapture cycles leaked dispatch/hover: depth=%d locked=%v hover=%v",
				h.w.inputDispatchDepth, h.w.inputHitLocked, h.w.interact.hover.chain)
		}
	})
	noErrors(t, h)
}

func TestStage5SteadyAllocBaselines(t *testing.T) {
	if frameMetricsEnabled || verifyBuildMode() {
		t.Skip("alloc guard targets standard non-metric non-verification builds")
	}

	t.Run("PointerMoveAndHoverSwitch", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Row().Gap(10).Padding(10).Child(
				Div().ID("a").Size(60).HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }),
				Div().ID("b").Size(60).HoverStyle(func(s *Style) { s.Background(RGB(0xdddddd)) }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		if h.w.verifyIncremental || h.w.verifyNotify {
			t.Skip("alloc guard targets non-verification runs")
		}
		pa := mustBounds(t, h, "root/a").Center()
		pb := mustBounds(t, h, "root/b").Center()

		var sameMoveAllocs, hoverSwitchAllocs float64
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X, Y: pa.Y})
			sameMoveAllocs = testing.AllocsPerRun(50, func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X + 1, Y: pa.Y})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X, Y: pa.Y})
			})
			hoverSwitchAllocs = testing.AllocsPerRun(20, func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pb.X, Y: pb.Y})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X, Y: pa.Y})
			})
		})
		if sameMoveAllocs != 0 {
			t.Fatalf("steady pointer move allocs = %v, want 0", sameMoveAllocs)
		}
		if hoverSwitchAllocs > 8 {
			t.Fatalf("hover switch allocs = %v, exceeds baseline cap", hoverSwitchAllocs)
		}
	})

	t.Run("ScrollbarDragMove", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("scroll").Column().Width(140).Height(100).Shrink(0).OverflowYScroll().
				Child(Div().Width(120).Height(500).Shrink(0))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 140})
		defer h.Close()
		if h.w.verifyIncremental || h.w.verifyNotify {
			t.Skip("alloc guard targets non-verification runs")
		}
		var allocs float64
		var barFound bool
		h.do(func() {
			n := h.w.presented.byID.get("scroll")
			if n == nil {
				return
			}
			bar, ok := n.scrollbar(h.w.presented.window(n).visible())
			if !ok {
				return
			}
			barFound = true
			sx := bar.X + bar.Width/2
			sy := bar.Y + 12
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: sx, Y: sy})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: sx, Y: sy, Clicks: 1})
			allocs = testing.AllocsPerRun(40, func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: sx, Y: sy + 18})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: sx, Y: sy + 8})
			})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: sx, Y: sy + 8})
		})
		if !barFound {
			t.Fatal("missing scrollbar track")
		}
		if allocs > 1 {
			t.Fatalf("scrollbar drag move allocs = %v, want <= 1", allocs)
		}
	})

	t.Run("SplitDragSteadyCommitAndUnlock", func(t *testing.T) {
		size := float32(100)
		v := newView(func(*Cx) Element {
			return Split("w",
				Pane("a", nil).Size(size).MinSize(40).MaxSize(180).
					OnResize(func(_ *Cx, val float32) { size = val }).
					OnResizeEnd(func(*Cx, float32) {}),
				Pane("b", nil),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 120})
		defer h.Close()
		if h.w.verifyIncremental || h.w.verifyNotify {
			t.Skip("alloc guard targets non-verification runs")
		}
		pt := mustBounds(t, h, "w/a-divider").Center()
		var moveAllocs, unlockAllocs, commitAllocs float64
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 1})
			moveAllocs = testing.AllocsPerRun(20, func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 10, Y: pt.Y})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X + 20, Y: pt.Y})
			})
			splitSt := h.w.states["w"].comp.(*splitState)
			tok := h.w.interact.activeTokenFor("w/a-divider")
			unlockAllocs = testing.AllocsPerRun(20, func() {
				h.w.interact.bindSplitUnlock(tok, splitSt)
			})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: pt.X + 20, Y: pt.Y})
		})
		h.Settle()
		h.do(func() {
			h.w.repaint = true
			h.w.needsFrame = true
			h.w.produceFrame(true)
			f := h.w.presented
			commitAllocs = testing.AllocsPerRun(20, func() {
				f.repainted = true
				h.w.commit(f)
			})
		})
		if moveAllocs > 8 {
			t.Fatalf("split continuous drag move allocs = %v, exceeds baseline cap", moveAllocs)
		}
		if unlockAllocs != 0 {
			t.Fatalf("bindSplitUnlock allocs = %v, want 0", unlockAllocs)
		}
		if commitAllocs != 0 {
			t.Fatalf("no-interrupt commit allocs = %v, want 0", commitAllocs)
		}
	})

	t.Run("ColdInterruptAndDrainReuse", func(t *testing.T) {
		show := true
		var v View
		v = newView(func(*Cx) Element {
			if !show {
				return Div().ID("empty").Size(200)
			}
			return Div().ID("dragger").Size(100).OnDrag(func(*Cx, DragEvent) {})
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		if h.w.verifyIncremental || h.w.verifyNotify {
			t.Skip("alloc guard targets non-verification runs")
		}
		for range 5 {
			show = true
			h.do(func() { h.w.invalidate(v) })
			h.nextFrame()
			pt := mustBounds(t, h, "dragger").Center()
			h.PressAt(pt.X, pt.Y)
			update(h, v, func() { show = false })
			h.ReleaseAt(pt.X, pt.Y)
		}
		h.do(func() {
			if cap(h.w.postCommit) > postQueueShrinkCap || len(h.w.postCommit) != 0 {
				t.Fatalf("postCommit capacity/len abnormal after cancel drains: len=%d cap=%d",
					len(h.w.postCommit), cap(h.w.postCommit))
			}
		})
	})
}
