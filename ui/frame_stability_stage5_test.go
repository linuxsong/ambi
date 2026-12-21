package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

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

type stage5CompAXWindow struct {
	*headlessCompositedWindow
	publishesAX bool
	onAX        func()
}

func (w *stage5CompAXWindow) PublishesAccessibility() bool { return w.publishesAX }
func (w *stage5CompAXWindow) SetAccessibility(ax *platform.AXNode) {
	w.headlessCompositedWindow.SetAccessibility(ax)
	if w.onAX != nil {
		w.onAX()
	}
}

type stage5CompIMEWindow struct {
	*headlessCompositedWindow
	onHostIME func(id string, ev platform.HostIMEEvent)
}

func (w *stage5CompIMEWindow) HostIME(id string, ev platform.HostIMEEvent) bool {
	ok := w.headlessCompositedWindow.HostIME(id, ev)
	if w.onHostIME != nil {
		w.onHostIME(id, ev)
	}
	return ok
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
	ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
	ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
	ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		fp.requests = 0
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})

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
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
			fp.requests = 0
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})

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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		fp.requests = 0
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})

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
		var sawSiblingRevokedBeforeOutbound, blockedMidMain, blockedMidSibling, pendingModalMidClick bool
		var busyKeyDownRet, busyKeyUpRet bool
		var mBtn2Pt Point

		pop1Open, pop2Open := true, false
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
		sibPH.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X, Y: slPt.Y})
		sibPH.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: slPt.X, Y: slPt.Y, Clicks: 1})

		winMain = app.OpenWindow(WindowOptions{Title: "Main", Width: 360, Height: 240}, newView(func(*Cx) Element {
			col := Div().ID("main-root").Width(360).Height(240).Column()
			if pop1Open {
				col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 20, Width: 200, Height: 100}).
					OnDismiss(func(*Cx) {
						pop1Open = false
						pop1Dismissed = true
						pop2Open = true
					}).
					Content(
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
							pendingModalMidClick = winMain.rt.pendingModalDismiss

							// Modal-blocked window key events keep Up=true / Down=true without queueing.
							busyKeyDownRet = (*platformHandler)(winMain.rt).Key(platform.KeyEvent{Down: true, Key: "x"})
							busyKeyUpRet = (*platformHandler)(winMain.rt).Key(platform.KeyEvent{Down: false, Key: "x"})

							// Reentrant pointer events into modalWin while winMain is mid-callback: queued in FIFO order.
							m1 := stage1ElementCenter(t, modalWin.rt, "m-root/m-first")
							mBtn2Pt = stage1ElementCenter(t, modalWin.rt, "m-root/m-second")
							mph := (*platformHandler)(modalWin.rt)
							modalWin.rt.inputDispatchDepth++
							modalWin.rt.inputHitLocked = true
							mph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: m1.X, Y: m1.Y, Clicks: 1})
							mph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: m1.X, Y: m1.Y, Clicks: 1})
							mph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: mBtn2Pt.X, Y: mBtn2Pt.Y, Clicks: 1})
							mph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: mBtn2Pt.X, Y: mBtn2Pt.Y, Clicks: 1})
							modalWin.rt.inputHitLocked = false
							modalWin.rt.inputDispatchDepth--
							modalWin.rt.runInputSafeExit()
						}),
					))
			}
			if pop2Open {
				col.Child(Popover("p2").AnchorRect(Rect{X: 120, Y: 140, Width: 90, Height: 28}).
					OnDismiss(func(*Cx) { pop2Open = false; pop2Dismissed = true }).Content(Text("P2")))
			}
			return col
		}))
		defer winMain.Close()
		mainSpy = p.wins[1]
		winMain.rt.produceFrame(true)

		// First finish sliding movement on sibling so capture & dragStarted are both active.
		sibPH.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X + 12, Y: slPt.Y})

		modalBtnPt := stage1ElementCenter(t, winMain.rt, "open-modal")
		mainPH := (*platformHandler)(winMain.rt)
		mainPH.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: modalBtnPt.X, Y: modalBtnPt.Y})
		mainPH.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: modalBtnPt.X, Y: modalBtnPt.Y, Clicks: 1})
		if pop1Dismissed || pop2Dismissed {
			t.Fatalf("PointerDown inside Popover dismissed layers before OnClick: pop1=%v pop2=%v", pop1Dismissed, pop2Dismissed)
		}
		mainPH.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: modalBtnPt.X, Y: modalBtnPt.Y, Clicks: 1})
		if modalWin != nil {
			defer modalWin.Close()
		}

		if midReqMain != 0 || midReqSibling != 0 {
			t.Fatalf("RequestFrame leaked during modal open callback: main=%d sibling=%d", midReqMain, midReqSibling)
		}
		if !blockedMidMain || !blockedMidSibling || !sawSiblingRevokedBeforeOutbound || !pendingModalMidClick {
			t.Fatalf("cross-window modal block / batch revocation mismatch: main=%v sibling=%v beforeOutbound=%v pendingMid=%v",
				blockedMidMain, blockedMidSibling, sawSiblingRevokedBeforeOutbound, pendingModalMidClick)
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
			stillHasClosePayload = tray.panel.pendingClose != nil && tray.panel.pendingClose.plan.hasDragEnd
			th.w.inputHitLocked = false
			th.w.inputDispatchDepth = 0

			// Also verify Agent reject during producingFrame before any action/flush.
			th.w.framePhase = framePreCommit
			respDuringFrame = stage5InvokeAgentAct(th.w, "t-root/act-btn")
			th.w.framePhase = frameIdle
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
		fh1 := &dndCloseFileHandle{path: "stage5_one.txt"}
		fh2 := &dndCloseFileHandle{path: "stage5_two.txt"}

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
		fhKeep := &dndCloseFileHandle{path: "stage5_keep.txt"}
		_ = winRT.externalDragMove(dstPt, DataFormatFiles, DropCopy)
		op := winRT.externalDragDrop(dstPt, DataFormatFiles, DropCopy, FilesPackage(fhKeep))
		if op != DropCopy || drops != 1 || leaves != 1 || fhKeep.closed != 0 || !winRT.hidden {
			t.Fatalf("accepted drop+Hide double-closed or failed: op=%v drops=%d leaves=%d closed=%d hidden=%v",
				op, drops, leaves, fhKeep.closed, winRT.hidden)
		}
	})
}

func TestStage5MatrixIntegration(t *testing.T) {
	t.Run("Modal_ClearsKeyCapture_And_PostCommitReentrancyGates", func(t *testing.T) {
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
		beforeGen := rt.gen
		rt.framePhase = framePreCommit
		rt.produceFrame(true)
		rt.framePhase = frameIdle
		if !rt.reentrantFrameAsked || rt.gen != beforeGen {
			t.Fatalf("producingFrame guard failed: reentrant=%v gen=%d->%d", rt.reentrantFrameAsked, beforeGen, rt.gen)
		}
		rt.reentrantFrameAsked = false
		rt.inputDispatchDepth = 1
		rt.inputHitLocked = true
		rt.produceFrame(true)
		rt.inputHitLocked = false
		rt.inputDispatchDepth = 0
		if !rt.deferredInputFrame || rt.gen != beforeGen {
			t.Fatalf("hit-locked produceFrame guard failed: deferred=%v gen=%d->%d", rt.deferredInputFrame, beforeGen, rt.gen)
		}
		rt.deferredInputFrame = false
	})

	t.Run("HiddenPresented_VisiblePlatform_And_PostCommitNestedCommit", func(t *testing.T) {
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

	t.Run("WrongButtonUpIgnored_And_DuplicateSameButtonUpDeduplicated", func(t *testing.T) {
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
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: divPt.X, Y: divPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: divPt.X + 20, Y: divPt.Y, Button: platform.PointerButtonPrimary})
			// Non-initiating right button Up MUST NOT unlock active left Split drag.
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonSecondary, X: divPt.X + 20, Y: divPt.Y, Clicks: 1})
			if h.w.captureID() != "sp/a-divider" {
				t.Fatalf("wrong button Up unlocked active Split drag: capture=%q", h.w.captureID())
			}
			// Normal left Up triggers once; a second spurious left Up is ignored cleanly.
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: divPt.X + 20, Y: divPt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: divPt.X + 20, Y: divPt.Y, Clicks: 1})
			if endCalls != 1 || h.w.captureID() != "" || h.w.interact.normalUp.active {
				t.Fatalf("Split duplicate Up contract failed: endCalls=%d capture=%q normalUp=%+v",
					endCalls, h.w.captureID(), h.w.interact.normalUp)
			}
		})
		noErrors(t, h)
	})

	t.Run("Scrollbar_Slider_TextSelect_UnitArea_ComboCleanup", func(t *testing.T) {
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
				TextArea("ta", "l1\nl2\nl3\nl4\nl5\nl6\nl7\nl8\nl9\nl10").Width(200).Height(70),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240})
		defer h.Close()

		// 1. Start TextArea unit selection AND area drag, then remove all controls on tree rebuild.
		bTA := mustBounds(t, h, "root/ta")
		var hadSelectUnit, hadAreaDrag bool
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: bTA.X + 8, Y: bTA.Y + 8, Clicks: 2})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, Button: platform.PointerButtonPrimary, X: bTA.X + 8, Y: bTA.Y + bTA.Height + 24})
			hadSelectUnit = h.w.interact.matchesSelectUnit("root/ta")
			hadAreaDrag = h.w.interact.areaDrag.token != 0
			showControls = false
			h.w.invalidate(v)
		})
		if !hadSelectUnit || !hadAreaDrag {
			t.Fatalf("expected active selectUnit and areaDrag before removal: unit=%v areaDrag=%v",
				hadSelectUnit, hadAreaDrag)
		}
		h.nextFrame()
		h.ReleaseAt(bTA.X+8, bTA.Y+bTA.Height+24)
		h.do(func() {
			if h.w.interact.captureID() != "" || h.w.interact.selectUnit.token != 0 || h.w.interact.areaDrag.token != 0 {
				t.Fatalf("control removal left text select ledger dirty: cap=%q unit=%+v area=%+v",
					h.w.interact.captureID(), h.w.interact.selectUnit, h.w.interact.areaDrag)
			}
		})

		// 2. Remount, verify Slider End callback and unmount cleanup, then drag scrollbar thumb and unmount.
		update(h, v, func() { showControls = true })
		bSL := mustBounds(t, h, "root/sl")
		h.PressAt(bSL.X+10, bSL.Y+bSL.Height/2)
		h.MoveAt(bSL.X+80, bSL.Y+bSL.Height/2)
		h.ReleaseAt(bSL.X+80, bSL.Y+bSL.Height/2)
		if sliderEnds != 1 {
			t.Fatalf("Slider normal release expected 1 OnChangeEnd, got %d", sliderEnds)
		}
		h.PressAt(bSL.X+80, bSL.Y+bSL.Height/2)
		h.MoveAt(bSL.X+120, bSL.Y+bSL.Height/2)
		update(h, v, func() { showControls = false })
		h.do(func() {
			if st := h.w.state("root/sl"); st != nil && st.comp != nil {
				t.Fatalf("Slider unmount left locked drag state: %+v", st.comp)
			}
		})
		if sliderEnds != 2 {
			t.Fatalf("Slider unmount interrupted drag expected total 2 OnChangeEnd deliveries, got %d", sliderEnds)
		}

		// 3. Remount, drag scrollbar thumb, then remove while dragging.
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
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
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
		noErrors(t, h)
	})

	t.Run("Tabs_SameID_Replacement_MidPress_And_KeyboardDeleteLayerClose", func(t *testing.T) {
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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: closePt.X, Y: closePt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: closePt.X, Y: closePt.Y, Clicks: 1})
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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: closePt.X, Y: closePt.Y, Clicks: 1})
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

	t.Run("CascadeHide_IME_ActivateAbort_And_TwicePreeditRecheck", func(t *testing.T) {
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

	t.Run("WebView_ScrollLatch_Modal_And_BlurCleanup", func(t *testing.T) {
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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvPt.X, Y: wvPt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvPt.X, Y: wvPt.Y, Clicks: 1})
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

	t.Run("AllBoundaries_Combined", func(t *testing.T) {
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
						(*platformHandler)(rt).Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonPrimary})
					}
				}),
			)
		})
		win = app.OpenWindow(WindowOptions{Title: "CombinedBoundaries", Width: 280, Height: 180}, v)
		defer win.Close()
		rt = win.rt
		spy := p.spyWins[0]
		rt.produceFrame(true)

		bPt := stage1ElementCenter(t, rt, "rt-root/b1")
		ph := (*platformHandler)(rt)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: bPt.X, Y: bPt.Y})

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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: bPt.X, Y: bPt.Y, Clicks: 1})
		if builds-buildsBefore != 1 {
			t.Fatalf("pre-hit flush looped instead of single-shot flush: builds=%d->%d", buildsBefore, builds)
		}
		if spyMid != 0 || spy.frameRequests != 1 {
			t.Fatalf("pre-hit frame scheduling mismatch: mid=%d afterSafeExit=%d", spyMid, spy.frameRequests)
		}

		// Complete click with mid-callback RequestFrame isolation.
		spy.frameRequests = 0
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: bPt.X, Y: bPt.Y, Clicks: 1})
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
		if !panicRecovered || rt.inputDispatchDepth != 0 || rt.inputHitLocked || rt.inputExitPhase != inputExitIdle {
			t.Fatalf("callback panic left input dispatch state jammed: rec=%v depth=%d locked=%v exit=%d",
				panicRecovered, rt.inputDispatchDepth, rt.inputHitLocked, rt.inputExitPhase)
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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X + 20, Y: pt.Y, Button: platform.PointerButtonPrimary})
		// Hidden window drops/aborts follow-up Up cleanly.
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X + 20, Y: pt.Y, Clicks: 1})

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
		fh := &dndCloseFileHandle{path: "cat2.txt"}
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
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		spy.frameRequests = 0
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})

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
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: b2Pt.X, Y: b2Pt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: b2Pt.X, Y: b2Pt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: b3Pt.X, Y: b3Pt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: b3Pt.X, Y: b3Pt.Y, Clicks: 1})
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
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pa.X, Y: pa.Y})
			sameMoveAllocs = testing.AllocsPerRun(50, func() {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pa.X + 1, Y: pa.Y})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pa.X, Y: pa.Y})
			})
			hoverSwitchAllocs = testing.AllocsPerRun(20, func() {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pb.X, Y: pb.Y})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pa.X, Y: pa.Y})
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
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: sx, Y: sy})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: sx, Y: sy, Clicks: 1})
			allocs = testing.AllocsPerRun(40, func() {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: sx, Y: sy + 18})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: sx, Y: sy + 8})
			})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: sx, Y: sy + 8})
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
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
			moveAllocs = testing.AllocsPerRun(20, func() {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X + 10, Y: pt.Y})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X + 20, Y: pt.Y})
			})
			splitSt := h.w.states["w"].comp.(*splitState)
			tok := h.w.interact.activeTokenFor("w/a-divider")
			unlockAllocs = testing.AllocsPerRun(20, func() {
				h.w.interact.bindSplitUnlock(tok, splitSt)
			})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X + 20, Y: pt.Y})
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

func TestStage5CloseSettlementAndRefitCounterexamples(t *testing.T) {
	t.Run("CanceledReopenDeliversFrozenDragAndLeave", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var tr *Tray
		var mode string
		var sliderVal float32 = 10
		var cancelSliderOnChange, canceledSliderOnce bool
		var openEvents []bool
		var hoverLeaves, sliderEnds int

		panelView := newView(func(*Cx) Element {
			return Div().ID("panel-root").Width(280).Column().Padding(8).Gap(6).Child(
				Div().ID("hover-zone").Width(220).Height(34).
					OnPointerLeave(func(*Cx) { hoverLeaves++ }).
					Child(
						Button("hover-btn", "HoverAction").Width(220).Height(34).OnClick(func(*Cx) {
							tr.ClosePanel()
							tr.OpenPanel()
							switch mode {
							case "cancel-close":
								tr.ClosePanel()
							case "cancel-toggle":
								tr.TogglePanel()
							}
						}),
					),
				Slider("sl", sliderVal, 0, 100).Width(220).Height(28).
					OnChange(func(_ *Cx, val float32) {
						sliderVal = val
						if cancelSliderOnChange && !canceledSliderOnce {
							canceledSliderOnce = true
							tr.ClosePanel()
							tr.OpenPanel()
							switch mode {
							case "cancel-close":
								tr.ClosePanel()
							case "cancel-toggle":
								tr.TogglePanel()
							}
						}
					}).
					OnChangeEnd(func(*Cx, float32) { sliderEnds++ }),
			)
		})

		var err error
		tr, err = app.NewTray(TrayOptions{Icon: trayIcon()})
		if err != nil {
			t.Fatal(err)
		}
		if err := tr.SetPanel(&TrayPanelOptions{
			Width:      280,
			FitContent: true,
			Root:       panelView,
			OnOpenChange: func(open bool) {
				openEvents = append(openEvents, open)
			},
		}); err != nil {
			t.Fatal(err)
		}

		// Subcase A: active hover + Click(ClosePanel -> OpenPanel -> cancel) delivers exactly 1 leave.
		for _, cancelMode := range []string{"cancel-close", "cancel-toggle"} {
			mode = cancelMode
			tr.OpenPanel()
			if !tr.PanelOpen() {
				t.Fatalf("%s: expected tray panel open before hover test", cancelMode)
			}
			rt := tr.panel.rt
			fp := p.panels[0]
			leavesBefore := hoverLeaves
			showsBefore := len(fp.shows)
			eventsBefore := len(openEvents)

			pt := stage1ElementCenter(t, rt, "panel-root/hover-zone/hover-btn")
			ph := (*platformHandler)(rt)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})

			if tr.PanelOpen() || len(fp.shows) != showsBefore {
				t.Fatalf("%s hover cancel failed: open=%v shows=%d->%d",
					cancelMode, tr.PanelOpen(), showsBefore, len(fp.shows))
			}
			if hoverLeaves != leavesBefore+1 {
				t.Fatalf("%s hover cancel expected 1 frozen leave, got %d->%d",
					cancelMode, leavesBefore, hoverLeaves)
			}
			if got := openEvents[eventsBefore:]; !slices.Equal(got, []bool{false}) {
				t.Fatalf("%s hover cancel openEvents=%v, want [false]", cancelMode, got)
			}
			tr.OpenPanel()
			if !tr.PanelOpen() {
				t.Fatalf("%s hover cancel left tray unable to reopen", cancelMode)
			}
			tr.ClosePanel()
		}

		// Subcase B: active Slider drag + OnChange(ClosePanel -> OpenPanel -> cancel)
		// freezes the drag and delivers OnChangeEnd exactly once on safe exit.
		for _, cancelMode := range []string{"cancel-close", "cancel-toggle"} {
			mode = cancelMode
			sliderVal = 10
			cancelSliderOnChange = false
			canceledSliderOnce = false
			tr.OpenPanel()
			rt := tr.panel.rt
			rt.invalidate(panelView)
			rt.produceFrame(true)

			fp := p.panels[0]
			endsBefore := sliderEnds
			showsBefore := len(fp.shows)
			eventsBefore := len(openEvents)

			slPt := stage1ElementCenter(t, rt, "panel-root/sl")
			ph := (*platformHandler)(rt)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X, Y: slPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: slPt.X, Y: slPt.Y, Clicks: 1})
			if rt.captureID() != "panel-root/sl" {
				t.Fatalf("%s expected slider capture, got %q", cancelMode, rt.captureID())
			}

			cancelSliderOnChange = true
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X + 28, Y: slPt.Y})
			cancelSliderOnChange = false

			if tr.PanelOpen() || len(fp.shows) != showsBefore {
				t.Fatalf("%s slider drag cancel failed: open=%v shows=%d->%d",
					cancelMode, tr.PanelOpen(), showsBefore, len(fp.shows))
			}
			if sliderEnds != endsBefore+1 || rt.captureID() != "" {
				t.Fatalf("%s slider drag cancel expected 1 OnChangeEnd and cleared capture, ends=%d->%d cap=%q",
					cancelMode, endsBefore, sliderEnds, rt.captureID())
			}
			if got := openEvents[eventsBefore:]; !slices.Equal(got, []bool{false}) {
				t.Fatalf("%s slider drag cancel openEvents=%v, want [false]", cancelMode, got)
			}

			// Trailing PointerUp after close must not emit a duplicate OnChangeEnd.
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: slPt.X + 28, Y: slPt.Y, Clicks: 1})
			if sliderEnds != endsBefore+1 {
				t.Fatalf("%s trailing PointerUp emitted duplicate OnChangeEnd: ends=%d->%d",
					cancelMode, endsBefore, sliderEnds)
			}

			tr.OpenPanel()
			if !tr.PanelOpen() {
				t.Fatalf("%s slider drag cancel left tray unable to reopen", cancelMode)
			}
			tr.ClosePanel()
		}
	})

	t.Run("FrozenTrayPopoverModalClearsPendingDismiss", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()

		var tr *Tray
		var modalWin *Window
		popOpen := true
		pop2Open := false
		var clicked, midPendingDismiss bool

		panelView := newView(func(*Cx) Element {
			col := Div().ID("panel-root").Width(280).Height(220).Column()
			if popOpen {
				col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 8, Width: 80, Height: 12}).
					OnDismiss(func(cx *Cx) {
						popOpen = false
						pop2Open = true
						cx.Notify()
					}).
					Content(
						Button("open-modal", "OpenModal").Width(140).Height(36).OnClick(func(cx *Cx) {
							clicked = true
							modalWin = cx.App().OpenWindow(WindowOptions{
								Title: "ModalFromTray", Width: 200, Height: 120,
								Kind: WindowKindDialog, Modal: WindowModalityApplication,
							}, emptyView())
							tr.ClosePanel()
							midPendingDismiss = tr.panel.rt.pendingModalDismiss
						}),
					))
			}
			if pop2Open {
				col.Child(Popover("p2").AnchorRect(Rect{X: 12, Y: 10, Width: 80, Height: 12}).
					OnDismiss(func(*Cx) { pop2Open = false }).
					Content(Div().ID("p2-body").Width(80).Height(30).Child(Text("P2"))))
			}
			return col
		})

		var pw *Headless
		h.Run(func(a *App) {
			var err error
			tr, err = a.NewTray(TrayOptions{Icon: trayIcon()})
			if err != nil {
				panic(err)
			}
			if err := tr.SetPanel(&TrayPanelOptions{Width: 280, Height: 220, Root: panelView}); err != nil {
				panic(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		var err error
		pw, err = h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		h.Settle()

		var clickErr string
		pw.do(func() {
			if pw.w.presented == nil {
				clickErr = "tray panel missing presented frame"
				return
			}
			n := pw.w.presented.byID.get("panel-root/p1/open-modal")
			if n == nil {
				clickErr = "missing panel-root/p1/open-modal node"
				return
			}
			g := pw.w.presented.window(n)
			vis := g.rect(n.bounds).Intersect(g.clip)
			if vis.Empty() {
				clickErr = "panel-root/p1/open-modal is clipped out"
				return
			}
			pt := vis.Center()
			ph := (*platformHandler)(pw.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		})
		if clickErr != "" {
			t.Fatal(clickErr)
		}
		h.Settle()

		var wasClicked, hasModal, midPending, afterPending, gated, busy, frozen, p1Left, p2Left bool
		pw.do(func() {
			wasClicked = clicked
			hasModal = modalWin != nil
			midPending = midPendingDismiss
			afterPending = pw.w.pendingModalDismiss
			gated = pw.w.waiterGated()
			busy = pw.w.isBusyForAgent()
			frozen = pw.w.frozenTrayPanel()
			p1Left = popOpen
			p2Left = pop2Open
		})
		if !wasClicked || !hasModal {
			t.Fatalf("expected open-modal click to open modal: clicked=%v modal=%v", wasClicked, hasModal)
		}
		if midPending || afterPending || gated || busy || !frozen || p1Left || p2Left {
			t.Fatalf("frozen tray modal left stale modal dismiss, layer or busy gate: mid=%v pending=%v gated=%v busy=%v frozen=%v pop=(%v,%v)",
				midPending, afterPending, gated, busy, frozen, p1Left, p2Left)
		}

		h.do(func() {
			if modalWin != nil {
				modalWin.Close()
			}
		})
		h.Settle()
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		h.Settle()
		var p2Residual bool
		pw.do(func() {
			p2Residual = pw.w.presented != nil && pw.w.presented.byID.get("panel-root/p2/p2-body") != nil
		})
		if p2Residual {
			t.Fatal("reopened tray panel left residual second-layer popover p2")
		}
		noErrors(t, h)
	})

	t.Run("FitContentBusyCrossScreenShrinkRefits", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		workH := float32(900)
		anchorA := platform.TrayAnchor{Rect: platform.Rect{X: 100, Y: 0, W: 24, H: 24}, HasPoint: true}
		anchorB := platform.TrayAnchor{Rect: platform.Rect{X: 2000, Y: 0, W: 24, H: 24}, HasPoint: true}

		var tr *Tray
		var midPhase trayShowPhase
		var midShows int

		panelView := newView(func(*Cx) Element {
			col := Div().ID("panel-root").Width(240).Column().Padding(8).Gap(4).Child(
				Button("refit-btn", "Refit").Height(40).OnClick(func(*Cx) {
					showsBefore := len(p.panels[0].shows)
					tr.panel.openAt(&anchorB)
					midPhase = tr.panel.showPhase
					midShows = len(p.panels[0].shows) - showsBefore
				}),
			)
			for i := range 20 {
				col.Child(Div().Height(22).Child(Text("row-" + string(rune('a'+i)))))
			}
			return col
		})

		tr, err := app.NewTray(TrayOptions{Icon: trayIcon()})
		if err != nil {
			t.Fatal(err)
		}
		if err := tr.SetPanel(&TrayPanelOptions{Width: 240, FitContent: true, Root: panelView}); err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		tr.ClosePanel()

		fp := p.panels[0]
		fp.workAreaFn = func(*platform.TrayAnchor) (float32, float32, bool) {
			return 1200, workH, true
		}
		fp.shows = nil
		fp.showSizes = nil

		workH = 900
		tr.panel.openAt(&anchorA)
		if len(fp.showSizes) != 1 || fp.showSizes[0].H < 450 {
			t.Fatalf("expected tall fitContent open on 900px screen, got shows=%+v", fp.showSizes)
		}

		// Move to smaller screen while clicking inside the panel so openAt runs mid-callback.
		workH = 360
		stage5DispatchClick(t, tr.panel.rt, "panel-root/refit-btn")

		if midPhase != trayShowPendingRefit || midShows != 0 {
			t.Fatalf("busy cross-screen openAt did not defer refit: phase=%v midShows=%d", midPhase, midShows)
		}
		if tr.panel.showPhase != trayShowIdle {
			t.Fatalf("safe exit did not consume pendingRefit: phase=%v", tr.panel.showPhase)
		}
		if len(fp.showSizes) != 2 || fp.showSizes[1].H > 288 {
			t.Fatalf("cross-screen busy refit did not clamp height <= 288: sizes=%+v", fp.showSizes)
		}
	})

	t.Run("HiddenAndModalFIFOGatesAndOverflowAndDropPanicClose", func(t *testing.T) {
		// Subcase A: hidden, modal, and frozen-tray gates drop Pointer & Scroll synchronously inside callback.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			var win *Window
			var modalWin *Window
			var bClicks, cClicks, scrollCalls int
			hideMidQueueLen, modalMidQueueLen := -1, -1
			var bPt, sPt Point

			win = app.OpenWindow(WindowOptions{Title: "GateFIFO", Width: 320, Height: 240}, newView(func(*Cx) Element {
				return Div().ID("root").Width(320).Height(240).Column().Child(
					Button("btn-hide", "Hide").Width(100).Height(32).OnClick(func(*Cx) {
						win.Hide()
						ph := (*platformHandler)(win.rt)
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: bPt.X, Y: bPt.Y})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: bPt.X, Y: bPt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: bPt.X, Y: bPt.Y, Clicks: 1})
						ph.Scroll(platform.ScrollEvent{X: sPt.X, Y: sPt.Y, DY: 30})
						hideMidQueueLen = len(win.rt.pendingInputs)
					}),
					Button("btn-modal", "Modal").Width(100).Height(32).OnClick(func(*Cx) {
						modalWin = app.OpenWindow(WindowOptions{
							Title: "BlockModal", Width: 200, Height: 100,
							Kind: WindowKindDialog, Modal: WindowModalityApplication,
						}, emptyView())
						ph := (*platformHandler)(win.rt)
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: bPt.X, Y: bPt.Y})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: bPt.X, Y: bPt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: bPt.X, Y: bPt.Y, Clicks: 1})
						ph.Scroll(platform.ScrollEvent{X: sPt.X, Y: sPt.Y, DY: 30})
						modalMidQueueLen = len(win.rt.pendingInputs)
					}),
					Button("btn-b", "B").Width(100).Height(32).OnClick(func(*Cx) { bClicks++ }),
					Button("btn-c", "C").Width(100).Height(32).OnClick(func(*Cx) { cClicks++ }),
					Div().ID("scroll-box").Width(200).Height(60).OverflowYScroll().
						OnScroll(func(*Cx, ScrollInfo) { scrollCalls++ }).
						Child(Div().Width(180).Height(180)),
				)
			}))
			defer win.Close()
			rt := win.rt
			rt.produceFrame(true)
			scrollCalls = 0

			bPt = stage1ElementCenter(t, rt, "root/btn-b")
			sPt = stage1ElementCenter(t, rt, "root/scroll-box")
			ph := (*platformHandler)(rt)

			stage5DispatchClick(t, rt, "root/btn-hide")
			if !rt.hidden || hideMidQueueLen != 0 || bClicks != 0 || scrollCalls != 0 || len(rt.pendingInputs) != 0 {
				t.Fatalf("hidden gate leaked queued input, click or scroll: hidden=%v midQ=%d b=%d sc=%d q=%d",
					rt.hidden, hideMidQueueLen, bClicks, scrollCalls, len(rt.pendingInputs))
			}
			win.Activate()
			if rt.hidden {
				t.Fatal("expected window active after Activate")
			}
			rt.produceFrame(true)
			scrollCalls = 0
			stage5DispatchClick(t, rt, "root/btn-c")
			ph.Scroll(platform.ScrollEvent{X: sPt.X, Y: sPt.Y, DY: 20})
			rt.produceFrame(true)
			if bClicks != 0 || cClicks != 1 || scrollCalls != 1 {
				t.Fatalf("after unhide expected b=0 c=1 sc=1, got b=%d c=%d sc=%d", bClicks, cClicks, scrollCalls)
			}

			bClicks, cClicks, scrollCalls = 0, 0, 0
			stage5DispatchClick(t, rt, "root/btn-modal")
			if !rt.isModalBlocked() || modalMidQueueLen != 0 || bClicks != 0 || scrollCalls != 0 || len(rt.pendingInputs) != 0 {
				t.Fatalf("modal gate leaked queued input, click or scroll: blocked=%v midQ=%d b=%d sc=%d q=%d",
					rt.isModalBlocked(), modalMidQueueLen, bClicks, scrollCalls, len(rt.pendingInputs))
			}
			modalWin.Close()
			rt.produceFrame(true)
			scrollCalls = 0
			stage5DispatchClick(t, rt, "root/btn-c")
			ph.Scroll(platform.ScrollEvent{X: sPt.X, Y: sPt.Y, DY: 20})
			rt.produceFrame(true)
			if bClicks != 0 || cClicks != 1 || scrollCalls != 1 {
				t.Fatalf("after modal close expected b=0 c=1 sc=1, got b=%d c=%d sc=%d", bClicks, cClicks, scrollCalls)
			}

			// Frozen tray panel drops deferred Pointer & Scroll synchronously.
			var tr *Tray
			var tBClicks, tScrolls int
			frozenMidQueueLen := -1
			var tBPt, tSPt Point
			trayView := newView(func(*Cx) Element {
				return Div().ID("tray-root").Width(240).Height(180).Column().Child(
					Button("tray-freeze", "Freeze").Width(120).Height(32).OnClick(func(*Cx) {
						tr.ClosePanel()
						ph := (*platformHandler)(tr.panel.rt)
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: tBPt.X, Y: tBPt.Y})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: tBPt.X, Y: tBPt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: tBPt.X, Y: tBPt.Y, Clicks: 1})
						ph.Scroll(platform.ScrollEvent{X: tSPt.X, Y: tSPt.Y, DY: 30})
						frozenMidQueueLen = len(tr.panel.rt.pendingInputs)
					}),
					Button("tray-b", "TB").Width(120).Height(32).OnClick(func(*Cx) { tBClicks++ }),
					Div().ID("tray-scroll").Width(200).Height(60).OverflowYScroll().
						OnScroll(func(*Cx, ScrollInfo) { tScrolls++ }).
						Child(Div().Width(180).Height(180)),
				)
			})
			var err error
			tr, err = app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 240, Height: 180, Root: trayView},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			prt := tr.panel.rt
			prt.produceFrame(true)
			tScrolls = 0
			tBPt = stage1ElementCenter(t, prt, "tray-root/tray-b")
			tSPt = stage1ElementCenter(t, prt, "tray-root/tray-scroll")
			stage5DispatchClick(t, prt, "tray-root/tray-freeze")
			if !prt.frozenTrayPanel() || frozenMidQueueLen != 0 || tBClicks != 0 || tScrolls != 0 || len(prt.pendingInputs) != 0 {
				t.Fatalf("frozen tray gate leaked input: frozen=%v midQ=%d clicks=%d scrolls=%d q=%d",
					prt.frozenTrayPanel(), frozenMidQueueLen, tBClicks, tScrolls, len(prt.pendingInputs))
			}
		}

		// Subcase B: overflow preserves deferredFrame scheduling & RequestFrame while clearing capture.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			var errs int
			app.OnError(func(error) { errs++ })

			var sig Value[int]
			var boxPt Point
			var rt *windowRuntime
			triggered := false

			win := app.OpenWindow(WindowOptions{Title: "OverflowFrame", Width: 240, Height: 160}, newView(func(cx *Cx) Element {
				label := "clean"
				if sig.Get(cx) > 0 {
					label = "dirty"
				}
				return Div().ID("root").Width(240).Height(160).Column().Child(
					Div().ID("drag-box").Width(120).Height(80).
						OnClick(func(*Cx) {}).
						OnPointerMove(func(cx *Cx, _ PointerEvent) {
							if rt != nil && rt.captureID() == "root/drag-box" && !triggered {
								triggered = true
								sig.Set(1)
								ph := (*platformHandler)(rt)
								for range maxPendingInputsCap + 1 {
									ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: boxPt.X + 2, Y: boxPt.Y + 2})
								}
							}
						}),
					Text(label).ID("lbl"),
				)
			}))
			defer win.Close()
			rt = win.rt
			rt.produceFrame(true)

			boxPt = stage1ElementCenter(t, rt, "root/drag-box")
			ph := (*platformHandler)(rt)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: boxPt.X, Y: boxPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: boxPt.X, Y: boxPt.Y, Clicks: 1})
			if rt.captureID() != "root/drag-box" {
				t.Fatalf("expected capture before overflow, got %q", rt.captureID())
			}
			// Consume press-dirty frame so the next Move observes !needsFrame before overflowing.
			rt.produceFrame(true)

			spyWin := p.spyWins[0]
			spyWin.frameRequests = 0
			errs = 0
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: boxPt.X + 4, Y: boxPt.Y + 4})

			if !triggered || errs != 1 || rt.captureID() != "" || !rt.needsFrame || spyWin.frameRequests != 1 {
				t.Fatalf("overflow swallowed deferred frame or left capture: triggered=%v errs=%d cap=%q needsFrame=%v reqs=%d",
					triggered, errs, rt.captureID(), rt.needsFrame, spyWin.frameRequests)
			}
		}

		// Subcase C: overflow OnError panic during busy externalDragDrop still closes FilesPackage.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			app.OnError(func(error) { panic("overflow-boom") })

			var rt *windowRuntime
			var dstPt Point
			fhDrop := &dndCloseFileHandle{path: "stage5_panic_drop.txt"}
			var panicVal any
			var dropOp DropOperation
			ranBusyDrop := false

			win := app.OpenWindow(WindowOptions{Title: "DropOverflowPanic", Width: 240, Height: 160}, newView(func(*Cx) Element {
				return Div().ID("root").Width(240).Height(160).Child(
					Div().ID("dst").Width(180).Height(120).
						OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
							if !e.Leave && !ranBusyDrop {
								ranBusyDrop = true
								ph := (*platformHandler)(rt)
								for range maxPendingInputsCap {
									ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dstPt.X + 1, Y: dstPt.Y + 1})
								}
								func() {
									defer func() { panicVal = recover() }()
									dropOp = rt.externalDragDrop(dstPt, DataFormatFiles, DropCopy, FilesPackage(fhDrop))
								}()
							}
							return DropCopy
						}).
						OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return false }),
				)
			}))
			defer win.Close()
			rt = win.rt
			rt.produceFrame(true)

			dstPt = stage1ElementCenter(t, rt, "root/dst")
			_ = rt.externalDragMove(dstPt, DataFormatFiles, DropCopy)

			if !ranBusyDrop || panicVal == nil || dropOp != DropNone || fhDrop.closed != 1 {
				t.Fatalf("busy externalDragDrop leaked FilesPackage across overflow panic: ran=%v panic=%v op=%v closed=%d",
					ranBusyDrop, panicVal, dropOp, fhDrop.closed)
			}
		}
	})

	t.Run("BusyExternalDragLeaveSameIDReplaceAndUnmount", func(t *testing.T) {
		for _, mode := range []string{"replace-same-id", "unmount"} {
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)

			gen := 1
			showDst := true
			leaveInBuild := false
			leaveRanInBuild := false
			var leavesG1, leavesG2 int
			var rt *windowRuntime

			var v View
			v = newView(func(*Cx) Element {
				if leaveInBuild {
					leaveInBuild = false
					leaveRanInBuild = true
					rt.externalDragLeave()
				}
				root := Div().ID("root").Width(260).Height(160).Column()
				if showDst {
					curGen := gen
					root.Child(
						Div().ID("dst").Width(180).Height(90).
							OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
								if e.Leave {
									if curGen == 1 {
										leavesG1++
									} else {
										leavesG2++
									}
									return DropNone
								}
								return DropCopy
							}).
							OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return false }),
					)
				}
				return root
			})
			win := app.OpenWindow(WindowOptions{Title: "ExtLeaveFreeze", Width: 260, Height: 160}, v)
			rt = win.rt
			rt.produceFrame(true)

			dstPt := stage1ElementCenter(t, rt, "root/dst")
			_ = rt.externalDragMove(dstPt, DataFormatFiles, DropCopy)

			if mode == "replace-same-id" {
				gen = 2
			} else {
				showDst = false
			}
			leaveInBuild = true
			rt.invalidate(v)
			rt.discreteInputPending = true

			ph := (*platformHandler)(rt)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 250, Y: 150, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: 250, Y: 150, Clicks: 1})

			if !leaveRanInBuild || leavesG1 != 1 || leavesG2 != 0 || rt.interact.dnd != nil {
				t.Fatalf("%s busy externalDragLeave delivery mismatch: buildLeave=%v leavesG1=%d leavesG2=%d dnd=%+v",
					mode, leaveRanInBuild, leavesG1, leavesG2, rt.interact.dnd)
			}
			win.Close()
			app.shutdown()
		}
	})

	t.Run("ModalRetiresWebViewCompositionPureZeroOutbound", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		var modalWin *Window
		armTrigger := false
		movedToTrigger := false

		v := newView(func(*Cx) Element {
			return Div().ID("root").Size(360).
				OnPointerMove(func(cx *Cx, _ PointerEvent) {
					if armTrigger && !movedToTrigger {
						movedToTrigger = true
						modalWin = cx.App().OpenWindow(WindowOptions{
							Title: "WebModal", Width: 180, Height: 100,
							Kind: WindowKindDialog, Modal: WindowModalityApplication,
						}, emptyView())
					}
				}).
				Child(WebView("wv").Width(240).Height(160))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 360, verifyIncremental: true, compositedHost: cw})
		defer h.Close()

		h.Focus("root/wv")
		wvPt := mustBounds(t, h, "root/wv").Center()
		var queriesDuringPureRetire, imesDuringPureRetire, ptrsDuringPureRetire int
		var planCompID, planHoverID, planReleaseID string
		var planReleaseSt *hostState
		var planReleaseBtns buttonMask
		h.do(func() {
			(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvPt.X, Y: wvPt.Y})
			h.w.preeditInput("中文", 6)
			(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvPt.X, Y: wvPt.Y, Clicks: 1})
			cw.resetForwarded()
			cw.supportQueries = 0
			cw.compositedQueries = 0
			plan := h.w.retireAllInternal(retireModalBlock)
			queriesDuringPureRetire = cw.supportQueries + cw.compositedQueries
			imesDuringPureRetire = len(cw.imes)
			ptrsDuringPureRetire = len(cw.pointers)
			planCompID = plan.hostCompositionID
			planHoverID = plan.hostLeaveID
			planReleaseID = plan.hostRelease.id
			planReleaseSt = plan.hostRelease.st
			planReleaseBtns = plan.hostRelease.buttons
			h.w.deliverTeardownHostIMEAndTextInput(&plan, 0)
			h.w.deliverHostReleasePlan(plan.hostRelease)
			h.w.deliverHostLeavePlan(&plan, 0, 0)
		})
		if queriesDuringPureRetire != 0 || imesDuringPureRetire != 0 || ptrsDuringPureRetire != 0 {
			t.Fatalf("retireAllInternal made outbound calls during pure retirement: queries=%d imes=%d ptrs=%d",
				queriesDuringPureRetire, imesDuringPureRetire, ptrsDuringPureRetire)
		}
		if planCompID != "root/wv" || planHoverID != "root/wv" || planReleaseID != "root/wv" || planReleaseSt == nil || planReleaseBtns == 0 {
			t.Fatalf("retireAllInternal did not freeze full host plans: comp=%q hover=%q rel=(%q,%p,%v)",
				planCompID, planHoverID, planReleaseID, planReleaseSt, planReleaseBtns)
		}

		// Re-establish WebView focus, hover and preedit, then open a real modal mid-input.
		h.Focus("root/wv")
		h.do(func() {
			(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvPt.X, Y: wvPt.Y})
			h.w.preeditInput("中文", 6)
			cw.resetForwarded()
			armTrigger = true
			(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvPt.X + 4, Y: wvPt.Y})
		})
		h.nextFrame()

		var didTrigger, stillComposing bool
		var gotIMEs []headlessHostIME
		h.do(func() {
			didTrigger = movedToTrigger
			stillComposing = h.w.composing
			gotIMEs = append([]headlessHostIME(nil), cw.imes...)
		})

		if !didTrigger {
			t.Fatal("OnPointerMove trigger did not fire")
		}
		if stillComposing {
			t.Fatal("w.composing stayed true after modal block")
		}
		if len(gotIMEs) != 1 || gotIMEs[0].id != "root/wv" || gotIMEs[0].ev.Kind != platform.HostIMEPreedit || gotIMEs[0].ev.Text != "" {
			t.Fatalf("expected HostIMEPreedit end on root/wv, got %+v", gotIMEs)
		}

		h.do(func() {
			if modalWin != nil {
				modalWin.Close()
			}
		})
		h.Settle()

		// ContextMenu focus handoff walks leavePreeditTo(menu, &hostIMEs): replacing w.hosts[id]
		// during commit before pendingHostIMEs drains must suppress stale HostIME delivery to the new host.
		axWin := &stage5CompAXWindow{headlessCompositedWindow: cw, publishesAX: true}
		h.do(func() {
			h.w.plat = axWin
			h.w.republishAX = true
		})
		h.nextFrame()
		h.Focus("root/wv")
		h.do(func() {
			h.w.preeditInput("中文", 6)
			cw.resetForwarded()
			origSt := h.w.hosts["root/wv"]
			axWin.onAX = func() {
				if cur := h.w.hosts["root/wv"]; cur == origSt && cur != nil {
					h.w.hosts["root/wv"] = &hostState{}
				}
			}
		})
		h.emitHostEvent("root/wv", platform.WebViewEvent{
			Kind:  platform.WebViewEventContextMenu,
			ReqID: 88,
			ContextMenu: &platform.WebViewContextMenu{
				X: 30, Y: 30,
				Items: []platform.WebViewContextMenuItem{{Action: 1, Label: "Inspect"}},
			},
		})
		h.nextFrame()
		var replacedIMEs []headlessHostIME
		h.do(func() {
			replacedIMEs = append([]headlessHostIME(nil), cw.imes...)
			axWin.onAX = nil
			h.w.plat = cw
		})
		if len(replacedIMEs) != 0 {
			t.Fatalf("replaced host identity received stale leavePreeditTo HostIME: %+v", replacedIMEs)
		}
		noErrors(t, h)
	})

	t.Run("HiddenWindowSplitAgentResizeAndMidCancel", func(t *testing.T) {
		var size float32 = 100
		var resizeEnds int
		var hideInResize, modalInResize bool
		var modalWin *Window

		v := newView(func(*Cx) Element {
			return Split("w",
				Pane("a", nil).Size(size).MinSize(40).MaxSize(200).
					OnResize(func(cx *Cx, val float32) {
						size = val
						if hideInResize {
							hideInResize = false
							cx.Window().Hide()
						}
						if modalInResize {
							modalInResize = false
							modalWin = cx.App().OpenWindow(WindowOptions{
								Title: "SplitModal", Width: 180, Height: 100,
								Kind: WindowKindDialog, Modal: WindowModalityApplication,
							}, emptyView())
						}
					}).
					OnResizeEnd(func(*Cx, float32) { resizeEnds++ }),
				Pane("b", nil),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 120})
		defer h.Close()

		h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Mutate) })
		h.Window().Hide()
		h.Settle()

		runSetValue := func(px string) *agent.Error {
			var actErr *agent.Error
			h.do(func() {
				sess := &agentSession{app: h.app, granted: Mutate, hello: true, out: func(agent.Response) {}}
				_, actErr = sess.act(h.w, agent.ActParams{
					Window: h.w.id,
					Rev:    h.w.semRev,
					Target: "w/a-divider",
					Op:     agent.OpSetValue,
					Value:  json.RawMessage(px),
				})
			})
			h.Settle()
			return actErr
		}

		if err := runSetValue(`"140"`); err != nil {
			t.Fatalf("hidden idle split OpSetValue failed: %v", err)
		}
		if size != 140 || resizeEnds != 1 {
			t.Fatalf("hidden idle split OpSetValue size=%v ends=%d, want 140 and 1", size, resizeEnds)
		}

		// Opening a modal inside OnResize while hidden must cancel OnResizeEnd.
		modalInResize = true
		if err := runSetValue(`"160"`); err != nil {
			t.Fatalf("hidden split modal-interrupt OpSetValue failed: %v", err)
		}
		if resizeEnds != 1 {
			t.Fatalf("expected OnResizeEnd canceled on modal block during split adjustment, ends=%d", resizeEnds)
		}
		h.do(func() {
			if modalWin != nil {
				modalWin.Close()
			}
		})
		h.Settle()

		// Hiding a visible window inside OnResize must cancel OnResizeEnd via hideGeneration.
		h.Window().Activate()
		h.Settle()
		hideInResize = true
		if err := runSetValue(`"120"`); err != nil {
			t.Fatalf("visible split hide-interrupt OpSetValue failed: %v", err)
		}
		if resizeEnds != 1 {
			t.Fatalf("expected OnResizeEnd canceled on window Hide during split adjustment, ends=%d", resizeEnds)
		}
		noErrors(t, h)
	})

	t.Run("IdleClosePanelDateFieldBlurPanicClearsPendingClose", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()

		var tr *Tray
		date := DateOf(2026, 2, 1)
		panicOnBlur := false

		panelView := newView(func(*Cx) Element {
			return Div().ID("panel-root").Width(280).Height(180).Column().Child(
				DateField("df", date).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, val Date) {
						date = val
						if panicOnBlur {
							panic("df-blur-boom")
						}
					}),
			)
		})

		h.Run(func(a *App) {
			var err error
			tr, err = a.NewTray(TrayOptions{Icon: trayIcon()})
			if err != nil {
				panic(err)
			}
			if err := tr.SetPanel(&TrayPanelOptions{Width: 280, Height: 180, Root: panelView}); err != nil {
				panic(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		h.Settle()

		var caught any
		var gotPendingNil, gotGated, gotBusy bool
		pw.do(func() {
			pw.w.setActive(true)
			pw.w.setFocus("panel-root/df/year", false)
			(*platformHandler)(pw.w).Text("27")
			panicOnBlur = true
			func() {
				defer func() { caught = recover() }()
				tr.ClosePanel()
			}()
			gotPendingNil = tr.panel.pendingClose == nil
			gotGated = pw.w.waiterGated()
			gotBusy = pw.w.isBusyForAgent()
		})
		h.Settle()

		if caught != "df-blur-boom" || !gotPendingNil || gotGated || gotBusy {
			t.Fatalf("idle ClosePanel DateField blur panic left stale close state: caught=%v pendingNil=%v gated=%v busy=%v",
				caught, gotPendingNil, gotGated, gotBusy)
		}
		noErrors(t, h)
	})

	t.Run("NonInputScrollCloseThenOpenWithOnDismissPanicResetsPhase", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var tr *Tray
		rowCount := 10
		armBounce := false
		tripped := false
		popOpen := true

		panelView := newView(func(*Cx) Element {
			list := Div().ID("list").Column().OverflowYScroll().Height(80).
				OnScroll(func(*Cx, ScrollInfo) {
					if armBounce && !tripped {
						tripped = true
						tr.ClosePanel()
						tr.OpenPanel()
					}
				})
			for i := range rowCount {
				list.Child(Div().ID("row-" + string(rune('a'+i))).Height(30).Shrink(0))
			}
			root := Div().ID("root").Width(280).Column().Child(list)
			if popOpen {
				root.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 10, Width: 60, Height: 20}).
					OnDismiss(func(*Cx) {
						popOpen = false
						panic("dismiss-boom")
					}).
					Content(Div().ID("pop-body").Width(80).Height(30).Child(Text("Pop"))))
			}
			return root
		})

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 280, FitContent: true, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		listPt := stage1ElementCenter(t, rt, "root/list")
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{X: listPt.X, Y: listPt.Y, DY: 120})
		rt.produceFrame(true)

		// Shrink content so clamping fires postCommitScroll inside non-input produceFrame().
		rowCount = 2
		armBounce = true
		rt.invalidate(panelView)
		var caught any
		func() {
			defer func() { caught = recover() }()
			rt.produceFrame(true)
		}()

		if !tripped || caught != "dismiss-boom" {
			t.Fatalf("expected non-input OnScroll close->open with OnDismiss panic: tripped=%v caught=%v", tripped, caught)
		}
		if tr.panel.showPhase != trayShowIdle || tr.panel.pendingClose != nil || rt.isBusyForAgent() || rt.waiterGated() {
			t.Fatalf("non-input OnDismiss panic left stuck tray/busy state: phase=%v pending=%+v busy=%v gated=%v",
				tr.panel.showPhase, tr.panel.pendingClose, rt.isBusyForAgent(), rt.waiterGated())
		}
	})

	t.Run("FrozenTrayModalConvergesTwoLayerPopoversWithNotify", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()

		var tr *Tray
		var modalWin *Window
		popAOpen := true
		popBOpen := false

		panelView := newView(func(*Cx) Element {
			col := Div().ID("panel-root").Width(280).Height(220).Column()
			if popAOpen {
				col.Child(Popover("popA").AnchorRect(Rect{X: 10, Y: 8, Width: 80, Height: 12}).
					OnDismiss(func(cx *Cx) {
						popAOpen = false
						popBOpen = true
						cx.Notify()
					}).
					Content(Div().ID("a-body").Width(80).Height(28).Child(Text("A"))))
			}
			if popBOpen {
				col.Child(Popover("popB").AnchorRect(Rect{X: 12, Y: 10, Width: 80, Height: 12}).
					OnDismiss(func(*Cx) { popBOpen = false }).
					Content(Div().ID("b-body").Width(80).Height(28).Child(Text("B"))))
			}
			col.Child(Button("trigger", "Trigger").Height(32).OnClick(func(cx *Cx) {
				tr.ClosePanel()
				modalWin = cx.App().OpenWindow(WindowOptions{
					Title: "ModalOverFrozen", Width: 200, Height: 120,
					Kind: WindowKindDialog, Modal: WindowModalityApplication,
				}, emptyView())
			}))
			return col
		})

		h.Run(func(a *App) {
			var err error
			tr, err = a.NewTray(TrayOptions{Icon: trayIcon()})
			if err != nil {
				panic(err)
			}
			if err := tr.SetPanel(&TrayPanelOptions{Width: 280, Height: 220, Root: panelView}); err != nil {
				panic(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		h.Settle()

		var clickErr string
		pw.do(func() {
			n := pw.w.presented.byID.get("panel-root/trigger")
			if n == nil {
				clickErr = "missing panel-root/trigger"
				return
			}
			g := pw.w.presented.window(n)
			pt := g.rect(n.bounds).Intersect(g.clip).Center()
			ph := (*platformHandler)(pw.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		})
		if clickErr != "" {
			t.Fatal(clickErr)
		}
		h.Settle()

		var aOpen, bOpen, gated, busy bool
		var pendingNil bool
		pw.do(func() {
			aOpen, bOpen = popAOpen, popBOpen
			pendingNil = tr.panel.pendingClose == nil
			gated = pw.w.waiterGated()
			busy = pw.w.isBusyForAgent()
		})
		if aOpen || bOpen || !pendingNil || gated || busy {
			t.Fatalf("frozen tray modal failed to converge nested popovers: A=%v B=%v pendingNil=%v gated=%v busy=%v",
				aOpen, bOpen, pendingNil, gated, busy)
		}

		h.do(func() {
			if modalWin != nil {
				modalWin.Close()
			}
		})
		h.Settle()
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		h.Settle()

		var bResidual bool
		pw.do(func() {
			bResidual = pw.w.presented != nil && pw.w.presented.byID.get("panel-root/popB/b-body") != nil
		})
		if bResidual {
			t.Fatal("nested popover B survived frozen close + modal settle into reopen")
		}
		noErrors(t, h)
	})

	t.Run("NonFitContentReopenDeliversRetiredPayloadsPreservingPopover", func(t *testing.T) {
		// Part A: FitContent: false busy ClosePanel -> OpenPanel with active Slider, Hover, Popover.
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var tr *Tray
		var trig Ref
		popOpen := true
		popDismisses, sliderEnds, hoverLeaves := 0, 0, 0
		sliderVal := float32(25)

		panelView := newView(func(*Cx) Element {
			root := Div().ID("panel-root").Width(280).Height(220).Column().Child(
				Button("trig", "T").Ref(&trig).Width(100).Height(32),
				Slider("sl", sliderVal, 0, 100).Width(220).Height(28).
					OnChangeEnd(func(*Cx, float32) { sliderEnds++ }),
			)
			if popOpen {
				root.Child(Popover("pop").Trigger(&trig).AnchorRect(Rect{X: 10, Y: 40, Width: 260, Height: 120}).
					OnDismiss(func(*Cx) {
						popOpen = false
						popDismisses++
					}).
					Content(
						Div().ID("hover-wrap").Width(220).Height(36).
							OnPointerLeave(func(*Cx) { hoverLeaves++ }).
							Child(
								Button("run-btn", "Run").Width(120).Height(32).OnClick(func(cx *Cx) {
									slNode := cx.w.presentedNode("panel-root/sl")
									drag := &sliderDragState{
										token:       cx.w.capturePress(slNode),
										values:      [2]float32{65, 0},
										onEndSingle: func(*Cx, float32) { sliderEnds++ },
									}
									cx.w.state("panel-root/sl").comp = drag
									cx.w.interact.primary.gesture.dragStarted = true
									cx.w.interact.bindSliderUnlock(drag.token, drag, false)
									tr.ClosePanel()
									tr.OpenPanel()
								}),
							),
					))
			}
			return root
		})

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 280, Height: 220, FitContent: false, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		stage5DispatchClick(t, rt, "panel-root/pop/hover-wrap/run-btn")
		if !tr.PanelOpen() || tr.panel.pendingClose != nil {
			t.Fatalf("FitContent:false reopen left wrong state: open=%v pending=%+v", tr.PanelOpen(), tr.panel.pendingClose)
		}
		if sliderEnds != 1 || hoverLeaves != 1 || !popOpen || popDismisses != 0 {
			t.Fatalf("FitContent:false reopen failed retired delivery or popover preservation: sl=%d leave=%d popOpen=%v popDis=%d",
				sliderEnds, hoverLeaves, popOpen, popDismisses)
		}

		// Part B: WebView composited host inside FitContent:false tray receives retired HostIME on busy reopen.
		cw := newHeadlessCompositedWindow()
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 320, Height: 240})
		defer h.Close()

		var trWV *Tray
		wvView := newView(func(*Cx) Element {
			return Div().ID("panel-root").Width(280).Height(220).Column().Child(
				WebView("wv").Width(220).Height(120),
			)
		})
		h.Run(func(a *App) {
			var err error
			trWV, err = a.NewTray(TrayOptions{Icon: trayIcon()})
			if err != nil {
				panic(err)
			}
			if err := trWV.SetPanel(&TrayPanelOptions{Width: 280, Height: 220, FitContent: false, Root: wvView}); err != nil {
				panic(err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatal(err)
		}
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		pw.do(func() {
			cw.width, cw.height, cw.scale = pw.w.width, pw.w.height, pw.w.scale
			pw.w.plat = cw
		})
		h.Settle()

		var wvIMEs []headlessHostIME
		var wvStillComposing bool
		var wvPendingNil bool
		pw.do(func() {
			pw.w.setFocus("panel-root/wv", false)
			pw.w.preeditInput("中文", 6)
			cw.resetForwarded()
			scope := pw.w.enterInputDispatch(false)
			pw.w.lockInputAfterFlush()
			trWV.ClosePanel()
			trWV.OpenPanel()
			pw.w.finishInputDispatch(scope)
			wvIMEs = append([]headlessHostIME(nil), cw.imes...)
			wvStillComposing = pw.w.composing
			wvPendingNil = trWV.panel.pendingClose == nil
		})
		if wvStillComposing || !wvPendingNil || len(wvIMEs) != 1 || wvIMEs[0].id != "panel-root/wv" || wvIMEs[0].ev.Text != "" {
			t.Fatalf("FitContent:false busy reopen HostIME delivery mismatch: composing=%v pendingNil=%v imes=%+v",
				wvStillComposing, wvPendingNil, wvIMEs)
		}

		// Part C: FitContent:true steady natural height must flush pendingClose without dropping retirement,
		// and activeAppModal early return must not strand pendingClose.
		pFit := &frameSpyPlatform{}
		appFit := stage1NewApp(t, pFit)
		defer appFit.shutdown()

		var trFit *Tray
		var fitLeaves int
		triggerFitModal := false
		var modalWinFit *Window
		boxH := float32(160)
		fitView := newView(func(*Cx) Element {
			return Div().ID("panel-root").Width(240).Column().Child(
				Div().ID("hover-item").Height(boxH).
					OnSizeChange(func(cx *Cx, _ Size) {
						if triggerFitModal {
							triggerFitModal = false
							modalWinFit = cx.App().OpenWindow(WindowOptions{
								Title: "FitModal", Width: 180, Height: 100,
								Kind: WindowKindDialog, Modal: WindowModalityApplication,
							}, emptyView())
						}
					}).
					OnPointerLeave(func(*Cx) { fitLeaves++ }),
			)
		})
		trFit, err = appFit.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 240, FitContent: true, Root: fitView},
		})
		if err != nil {
			t.Fatal(err)
		}
		trFit.OpenPanel()
		fitRT := trFit.panel.rt
		fitRT.produceFrame(true)

		// Establish hover then defer a close settlement and reopen when already measured.
		hPt := stage1ElementCenter(t, fitRT, "panel-root/hover-item")
		phFit := (*platformHandler)(fitRT)
		phFit.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: hPt.X, Y: hPt.Y})
		lockClose := func() {
			scope := fitRT.enterInputDispatch(false)
			fitRT.lockInputAfterFlush()
			trFit.ClosePanel()
			fitRT.inputHitLocked = scope.prevLocked
			if fitRT.inputDispatchDepth >= scope.entryDepth {
				fitRT.inputDispatchDepth = scope.entryDepth - 1
			}
			fitRT.deferredInputFrame = false
		}
		lockClose()
		if trFit.panel.pendingClose == nil {
			t.Fatal("expected deferred pendingClose while busy")
		}
		trFit.OpenPanel()
		if fitLeaves != 1 || trFit.panel.pendingClose != nil || !trFit.PanelOpen() {
			t.Fatalf("FitContent:true non-refit open failed to drain close: leaves=%d pending=%+v open=%v",
				fitLeaves, trFit.panel.pendingClose, trFit.PanelOpen())
		}

		// Case 1: pendingClose + activeAppModal at OpenPanel entry must settle pendingClose cleanly.
		lockClose()
		modalWinFit = appFit.OpenWindow(WindowOptions{
			Title: "EntryModal", Width: 180, Height: 100,
			Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())
		trFit.OpenPanel()
		if trFit.panel.pendingClose != nil || trFit.PanelOpen() || fitRT.isBusyForAgent() {
			t.Fatalf("FitContent:true entry modal early return stranded pendingClose: pending=%+v open=%v busy=%v",
				trFit.panel.pendingClose, trFit.PanelOpen(), fitRT.isBusyForAgent())
		}
		modalWinFit.Close()
		modalWinFit = nil

		// Case 2: busy close leaves pendingClose non-nil before pre-show resize opens modal -> must settle cleanly.
		trFit.OpenPanel()
		fitRT.produceFrame(true)
		phFit.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: hPt.X, Y: hPt.Y})
		lockClose()
		if trFit.panel.pendingClose == nil {
			t.Fatal("Case 2 expected non-nil pendingClose before modal reopen")
		}
		boxH = 220
		triggerFitModal = true
		fitRT.invalidate(fitView)
		trFit.OpenPanel()
		if trFit.panel.pendingClose != nil || trFit.PanelOpen() || fitRT.isBusyForAgent() || modalWinFit == nil || fitLeaves != 2 {
			t.Fatalf("FitContent:true OnSizeChange modal return failed: pending=%+v open=%v busy=%v modal=%v leaves=%d",
				trFit.panel.pendingClose, trFit.PanelOpen(), fitRT.isBusyForAgent(), modalWinFit != nil, fitLeaves)
		}
		modalWinFit.Close()
	})

	t.Run("NativeIMEPreeditAndReplaceTextSafeExitOrder", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		text := "X"
		onChangeHook := false
		depthInClick := -1
		var rt *windowRuntime
		var btnPt Point

		win := app.OpenWindow(WindowOptions{Title: "NativeIMEOrder", Width: 300, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(160).Column().Child(
				TextField("tf", text).Width(200).Height(32).OnChange(func(_ *Cx, v string) {
					text = v
					if onChangeHook {
						onChangeHook = false
						ph := (*platformHandler)(rt)
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: btnPt.X, Y: btnPt.Y})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
						rt.pendingInputs = append(rt.pendingInputs, pendingInput{
							kind:    pendingInputText,
							hideGen: rt.hideGeneration,
							text:    "1",
						})
					}
				}),
				Button("btn", "B").Width(100).Height(32).OnClick(func(*Cx) {
					depthInClick = rt.nativeEditDepth
					rt.setFocus("root/tf", false)
					(*platformHandler)(rt).Text("2")
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		btnPt = stage1ElementCenter(t, rt, "root/btn")
		rt.setFocus("root/tf", false)
		ph := (*platformHandler)(rt)

		// Subcase A: ReplaceText sets nativeEditDepth=1 inside dispatch; safe-exit replay must run with depth=0
		// so OnClick Text("2") enters FIFO after queued Text("1").
		onChangeHook = true
		ph.ReplaceText(1, 1, "A")
		if depthInClick != 0 || text != "XA12" || rt.nativeEditDepth != 0 {
			t.Fatalf("ReplaceText safe-exit replay broke FIFO ordering: depth=%d text=%q finalDepth=%d",
				depthInClick, text, rt.nativeEditDepth)
		}

		// Subcase B: Preedit("", 0) sets imeCommitPending=true and exits native edit before running safe-exit
		// queued Pointer(Click -> Text("2")) and Text("1"), consuming imeCommitPending in causal order.
		text = "Y"
		rt.invalidate(win.rt.root)
		rt.produceFrame(true)
		rt.setFocus("root/tf", false)
		ph.Preedit("拼", 3)
		rt.pendingInputs = append(rt.pendingInputs,
			pendingInput{kind: pendingInputPointer, hideGen: rt.hideGeneration, pointer: platform.PointerEvent{Phase: platform.PointerMove, X: btnPt.X, Y: btnPt.Y}},
			pendingInput{kind: pendingInputPointer, hideGen: rt.hideGeneration, pointer: platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1}},
			pendingInput{kind: pendingInputPointer, hideGen: rt.hideGeneration, pointer: platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1}},
			pendingInput{kind: pendingInputText, hideGen: rt.hideGeneration, text: "1"},
		)
		depthInClick = -1
		ph.Preedit("", 0)
		if depthInClick != 0 || text != "Y12" || rt.imeCommitPending || rt.nativeEditDepth != 0 {
			t.Fatalf("Preedit('',0) safe-exit replay leaked commit or broke order: depth=%d text=%q commitPending=%v finalDepth=%d",
				depthInClick, text, rt.imeCommitPending, rt.nativeEditDepth)
		}

		// Subcase C: Preedit("", 0) with only Text("1") queued clears imeCommitPending directly via nativeEditDepth==0.
		text = "Z"
		rt.invalidate(win.rt.root)
		rt.produceFrame(true)
		rt.setFocus("root/tf", false)
		ph.Preedit("拼", 3)
		rt.pendingInputs = append(rt.pendingInputs,
			pendingInput{kind: pendingInputText, hideGen: rt.hideGeneration, text: "1"},
		)
		ph.Preedit("", 0)
		if text != "Z1" || rt.imeCommitPending || rt.nativeEditDepth != 0 {
			t.Fatalf("Preedit('',0) safe-exit Text replay left imeCommitPending stuck: text=%q commitPending=%v depth=%d",
				text, rt.imeCommitPending, rt.nativeEditDepth)
		}
	})

	t.Run("WebViewPointerDownDestroyInBlurAndCaptureDeniedKeepsHover", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		showWVA := true
		replaceLiveHost := false
		replacedLiveOK := false
		numVal := 1.0
		var h *Headless

		v := newView(func(*Cx) Element {
			col := Div().ID("root").Width(360).Height(320).Column().Child(
				NumberField("nf", numVal).Width(160).Height(32).OnChange(func(cx *Cx, v float64) {
					numVal = v
					if replaceLiveHost {
						replaceLiveHost = false
						origSt := cx.w.hosts["root/wvA"]
						cx.w.hosts["root/wvA"] = &hostState{}
						replacedLiveOK = origSt != nil && cx.w.hosts["root/wvA"] != origSt && !cx.w.closedHosts["root/wvA"]
						return
					}
					showWVA = false
					// Simulate closing/destroying the composited host inside blur OnChange before PointerDown forwards.
					if cx.w.closedHosts == nil {
						cx.w.closedHosts = map[string]bool{}
					}
					cx.w.closedHosts["root/wvA"] = true
					delete(cx.w.hosts, "root/wvA")
				}),
				WebView("wvB").Width(240).Height(100),
			)
			if showWVA {
				col.Child(WebView("wvA").Width(240).Height(100))
			}
			return col
		})
		h = NewHeadless(v, HeadlessOptions{Width: 360, Height: 320, compositedHost: cw})
		defer h.Close()

		// Case A: NumberField blur OnChange destroys wvA before right-click forwarding; must neither forward nor capture.
		h.Focus("root/nf")
		h.Type("42")
		wvAPt := mustBounds(t, h, "root/wvA").Center()
		var gotPtrsAfterDestroy []headlessHostPointer
		var capAfterDestroy string
		h.do(func() {
			cw.resetForwarded()
			(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonSecondary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			gotPtrsAfterDestroy = append([]headlessHostPointer(nil), cw.pointers...)
			capAfterDestroy = h.w.interact.host.captureID
		})
		if len(gotPtrsAfterDestroy) != 0 || capAfterDestroy != "" {
			t.Fatalf("destroyed WebView after blur OnChange still forwarded or captured: ptrs=%+v cap=%q",
				gotPtrsAfterDestroy, capAfterDestroy)
		}

		// Case C: NumberField blur OnChange replaces live wvA with a new *hostState (without closedHosts);
		// origSt matching must reject forwarding the old PointerDown to the new live host.
		h.do(func() {
			showWVA = true
			delete(h.w.closedHosts, "root/wvA")
			h.w.invalidate(v)
		})
		h.Settle()
		h.Focus("root/nf")
		h.Type("77")
		wvAPt = mustBounds(t, h, "root/wvA").Center()
		var gotPtrsAfterReplace []headlessHostPointer
		var capAfterReplace string
		var liveReplaceOK, isClosed bool
		h.do(func() {
			replaceLiveHost = true
			cw.resetForwarded()
			(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonSecondary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			gotPtrsAfterReplace = append([]headlessHostPointer(nil), cw.pointers...)
			capAfterReplace = h.w.interact.host.captureID
			liveReplaceOK = replacedLiveOK
			isClosed = h.w.closedHosts["root/wvA"]
		})
		if !liveReplaceOK || isClosed || len(gotPtrsAfterReplace) != 0 || capAfterReplace != "" {
			t.Fatalf("live same-ID host replacement leaked old PointerDown: replaced=%v closed=%v ptrs=%+v cap=%q",
				liveReplaceOK, isClosed, gotPtrsAfterReplace, capAfterReplace)
		}

		// Case B: left capture on live wvA denies middle press on wvB and keeps hover on wvA for PointerLeave.
		h.do(func() {
			showWVA = true
			delete(h.w.closedHosts, "root/wvA")
			h.w.invalidate(v)
		})
		h.Settle()

		wvAPt = mustBounds(t, h, "root/wvA").Center()
		wvBPt := mustBounds(t, h, "root/wvB").Center()
		var leavePtrs []headlessHostPointer
		var hoverID string
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvBPt.X, Y: wvBPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonMiddle, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
			hoverID = h.w.interact.host.hoverID
			cw.resetForwarded()
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerLeave, X: -1, Y: -1})
			leavePtrs = append([]headlessHostPointer(nil), cw.pointers...)
		})
		if hoverID != "root/wvA" {
			t.Fatalf("denied middle capture on wvB overwrote host hoverID=%q, want root/wvA", hoverID)
		}
		if len(leavePtrs) != 1 || leavePtrs[0].id != "root/wvA" || leavePtrs[0].ev.Phase != platform.PointerLeave {
			t.Fatalf("expected PointerLeave routed to wvA, got %+v", leavePtrs)
		}
		noErrors(t, h)
	})

	t.Run("NormalExternalDropOverflowPanicClosesFilesPackage", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		panicOnOverflow := false
		app.OnError(func(error) {
			if panicOnOverflow {
				panic("normal-drop-overflow-boom")
			}
		})

		var rt *windowRuntime
		var dstPt Point
		triggerOverflow := false
		acceptFiles := false

		win := app.OpenWindow(WindowOptions{Title: "NormalDropPanic", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Div().ID("dst").Width(180).Height(120).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if !e.Leave && triggerOverflow {
							triggerOverflow = false
							ph := (*platformHandler)(rt)
							for range maxPendingInputsCap + 1 {
								ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dstPt.X + 1, Y: dstPt.Y + 1})
							}
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool {
						return acceptFiles
					}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		dstPt = stage1ElementCenter(t, rt, "root/dst")
		fhOverflow := &dndCloseFileHandle{path: "normal_overflow.txt"}
		panicOnOverflow = true
		triggerOverflow = true
		var caught any
		var op DropOperation
		func() {
			defer func() { caught = recover() }()
			op = rt.externalDragDrop(dstPt, DataFormatFiles, DropCopy, FilesPackage(fhOverflow))
		}()
		if caught != "normal-drop-overflow-boom" || op != DropNone || fhOverflow.closed != 1 {
			t.Fatalf("normal externalDragDrop leaked handle across overflow panic: caught=%v op=%v closed=%d",
				caught, op, fhOverflow.closed)
		}

		// Accepted normal drop still hands off ownership without closing handle.
		panicOnOverflow = false
		triggerOverflow = false
		acceptFiles = true
		fhKeep := &dndCloseFileHandle{path: "normal_keep.txt"}
		op = rt.externalDragDrop(dstPt, DataFormatFiles, DropCopy, FilesPackage(fhKeep))
		if op != DropCopy || fhKeep.closed != 0 {
			t.Fatalf("normal accepted drop failed or closed transferred handle: op=%v closed=%d", op, fhKeep.closed)
		}
	})

	t.Run("InternalDnDReleaseButtonCancelGuards", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			cancelBtn platform.PointerButton
			wantDrops int
		}{
			{name: "left_cancel_aborts_drop", cancelBtn: platform.PointerButtonPrimary, wantDrops: 0},
			{name: "right_cancel_keeps_left_drop", cancelBtn: platform.PointerButtonSecondary, wantDrops: 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := &frameSpyPlatform{}
				app := stage1NewApp(t, p)
				defer app.shutdown()

				var rt *windowRuntime
				drops := 0
				armedCancel := true

				win := app.OpenWindow(WindowOptions{Title: "InternalDnDCancel", Width: 260, Height: 220}, newView(func(*Cx) Element {
					return Div().ID("root").Width(260).Height(220).Column().Child(
						Div().ID("src").Width(120).Height(60).Draggable("item"),
						Div().ID("dst").Width(120).Height(80).
							OnDragOver(func(_ *Cx, e DropEvent) {
								if e.Leave && armedCancel {
									armedCancel = false
									(*platformHandler)(rt).Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: tc.cancelBtn})
								}
							}).
							OnDrop(func(*Cx, DropEvent) { drops++ }),
					)
				}))
				defer win.Close()
				rt = win.rt
				rt.produceFrame(true)

				srcPt := stage1ElementCenter(t, rt, "root/src")
				dstPt := stage1ElementCenter(t, rt, "root/dst")
				ph := (*platformHandler)(rt)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: srcPt.X, Y: srcPt.Y})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: srcPt.X, Y: srcPt.Y, Clicks: 1})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dstPt.X, Y: dstPt.Y})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: dstPt.X, Y: dstPt.Y, Clicks: 1})

				if armedCancel {
					t.Fatalf("%s: OnDragOver(Leave) never consumed armedCancel", tc.name)
				}
				if drops != tc.wantDrops {
					t.Fatalf("%s drops=%d, want %d", tc.name, drops, tc.wantDrops)
				}
			})
		}
	})

	t.Run("SplitKeyboardAndInputModalBlinkCancelsResizeEnd", func(t *testing.T) {
		size := float32(100)
		resizeEnds := 0
		blinkModal := false

		h := NewHeadless(newView(func(*Cx) Element {
			return Split("w",
				Pane("a", nil).Size(size).MinSize(40).MaxSize(200).
					OnResize(func(cx *Cx, v float32) {
						size = v
						if blinkModal {
							blinkModal = false
							m := cx.App().OpenWindow(WindowOptions{
								Title: "BlinkModal", Width: 160, Height: 90,
								Kind: WindowKindDialog, Modal: WindowModalityApplication,
							}, emptyView())
							m.Close()
						}
					}).
					OnResizeEnd(func(*Cx, float32) { resizeEnds++ }),
				Pane("b", nil),
			)
		}), HeadlessOptions{Width: 300, Height: 120})
		defer h.Close()

		h.Focus("w/a-divider")
		h.Settle()

		blinkModal = true
		must(t, h.Press("right"))
		h.Settle()

		if blinkModal {
			t.Fatal("blinkModal was not consumed inside OnResize")
		}
		if size <= 100 {
			t.Fatalf("expected keyboard Split right press to grow pane size > 100, got %v", size)
		}
		if resizeEnds != 0 {
			t.Fatalf("transient modal blink inside keyboard split OnResize still fired OnResizeEnd: ends=%d", resizeEnds)
		}
		noErrors(t, h)
	})

	t.Run("NonFitContentReopenModalConvergesRemainingPopovers", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var tr *Tray
		var trig Ref
		var modalWin *Window
		popAOpen := true
		popBOpen := false
		popADismisses, popBDismisses := 0, 0
		sliderEnds, hoverLeaves := 0, 0
		onSliderEnd := func(cx *Cx, _ float32) {
			sliderEnds++
			if modalWin == nil {
				modalWin = cx.App().OpenWindow(WindowOptions{
					Title: "CloseModal", Width: 180, Height: 100,
					Kind: WindowKindDialog, Modal: WindowModalityApplication,
				}, emptyView())
			}
		}

		panelView := newView(func(*Cx) Element {
			root := Div().ID("panel-root").Width(280).Height(220).Column().Child(
				Button("trig", "T").Ref(&trig).Width(100).Height(32),
				Slider("sl", 25, 0, 100).Width(220).Height(28).OnChangeEnd(onSliderEnd),
			)
			if popAOpen {
				root.Child(Popover("popA").Trigger(&trig).AnchorRect(Rect{X: 10, Y: 40, Width: 260, Height: 120}).
					OnDismiss(func(cx *Cx) {
						popAOpen = false
						popADismisses++
						popBOpen = true
						cx.Notify()
					}).
					Content(
						Div().ID("hover-wrap").Width(220).Height(36).
							OnPointerLeave(func(*Cx) { hoverLeaves++ }).
							Child(
								Button("run-btn", "Run").Width(120).Height(32).OnClick(func(cx *Cx) {
									slNode := cx.w.presentedNode("panel-root/sl")
									drag := &sliderDragState{
										token:       cx.w.capturePress(slNode),
										values:      [2]float32{65, 0},
										onEndSingle: onSliderEnd,
									}
									cx.w.state("panel-root/sl").comp = drag
									cx.w.interact.primary.gesture.dragStarted = true
									cx.w.interact.bindSliderUnlock(drag.token, drag, false)
									tr.ClosePanel()
									tr.OpenPanel()
								}),
							),
					))
			}
			if popBOpen {
				root.Child(Popover("popB").AnchorRect(Rect{X: 16, Y: 48, Width: 200, Height: 80}).
					OnDismiss(func(*Cx) {
						popBOpen = false
						popBDismisses++
					}).
					Content(Div().ID("b-body").Width(160).Height(40).Child(Text("B"))))
			}
			return root
		})

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 280, Height: 220, FitContent: false, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		stage5DispatchClick(t, rt, "panel-root/popA/hover-wrap/run-btn")
		if modalWin == nil {
			t.Fatal("expected slider drag-end callback inside frozen reopen to open modal")
		}
		if tr.PanelOpen() || tr.panel.pendingClose != nil || tr.panel.showPhase != trayShowIdle || rt.waiterGated() || rt.isBusyForAgent() {
			t.Fatalf("modal-interrupted frozen reopen leaked tray state: open=%v pending=%+v phase=%v gated=%v busy=%v",
				tr.PanelOpen(), tr.panel.pendingClose, tr.panel.showPhase, rt.waiterGated(), rt.isBusyForAgent())
		}
		if popAOpen || popBOpen || popADismisses != 1 || popBDismisses != 1 {
			t.Fatalf("two-layer popovers did not converge on modal close: aOpen=%v bOpen=%v aDis=%d bDis=%d",
				popAOpen, popBOpen, popADismisses, popBDismisses)
		}
		if sliderEnds != 1 || hoverLeaves != 1 {
			t.Fatalf("retired hover/drag callbacks duplicated or missed: sliderEnds=%d hoverLeaves=%d",
				sliderEnds, hoverLeaves)
		}

		modalWin.Close()
		tr.OpenPanel()
		rt.produceFrame(true)
		if rt.presented == nil || rt.presented.byID.get("panel-root/popA") != nil || rt.presented.byID.get("panel-root/popB") != nil {
			t.Fatal("residual popover survived into panel reopen")
		}
	})

	t.Run("FitContentDrainReopenThenClosePreservesLatestClose", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var tr *Tray
		date := DateOf(2026, 2, 1)
		popOpen := true
		openOnBlurOnce := true
		bounceDismissOnce := true
		var openEvents []bool

		panelView := newView(func(*Cx) Element {
			col := Div().ID("panel-root").Width(260).Column().Padding(8).Child(
				DateField("df", date).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, val Date) {
						date = val
						if openOnBlurOnce {
							openOnBlurOnce = false
							tr.OpenPanel()
						}
					}),
			)
			if popOpen {
				col.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 60, Width: 180, Height: 60}).
					OnDismiss(func(*Cx) {
						popOpen = false
						if bounceDismissOnce {
							bounceDismissOnce = false
							tr.OpenPanel()
							tr.ClosePanel()
						}
					}).
					Content(Div().ID("pop-body").Width(140).Height(32).Child(Text("Pop"))))
			}
			return col
		})

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      260,
				FitContent: true,
				Root:       panelView,
				OnOpenChange: func(open bool) {
					openEvents = append(openEvents, open)
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		openEvents = nil
		rt.setActive(true)
		rt.setFocus("panel-root/df/year", false)
		(*platformHandler)(rt).Text("27")
		tr.ClosePanel()

		if openOnBlurOnce || bounceDismissOnce || popOpen {
			t.Fatalf("expected DateField blur and Popover dismiss hooks to fire: blurPending=%v dismissPending=%v popOpen=%v",
				openOnBlurOnce, bounceDismissOnce, popOpen)
		}
		if tr.PanelOpen() || tr.panel.pendingClose != nil || tr.panel.showPhase != trayShowIdle {
			t.Fatalf("stale outer FitContent open overrode latest ClosePanel: open=%v pending=%+v phase=%v",
				tr.PanelOpen(), tr.panel.pendingClose, tr.panel.showPhase)
		}
		if len(openEvents) != 2 || !openEvents[0] || openEvents[1] {
			t.Fatalf("unexpected openEvents sequence = %v, want [true false]", openEvents)
		}
	})

	t.Run("NativeIMENestedCommitAndFIFOReplayIsolation", func(t *testing.T) {
		// Subcase A1: self-drawn TextField nested Preedit("",0) -> Text inside ReplaceText clears imeCommitPending.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			text := ""
			step := 0
			commitPendingAfterNestedText := true
			var rt *windowRuntime

			win := app.OpenWindow(WindowOptions{Title: "NestedTextIME", Width: 280, Height: 160}, newView(func(*Cx) Element {
				return Div().ID("root").Width(280).Height(160).
					OnKeyDown(func(_ *Cx, e KeyEvent) bool {
						if e.Key == KeyF2 {
							ph := (*platformHandler)(rt)
							ph.Text("1")
							ph.ReplaceText(0, 0, "A")
							ph.Text("2")
							return true
						}
						return false
					}).
					Child(
						TextField("tf", text).Width(200).Height(32).OnChange(func(_ *Cx, v string) {
							text = v
							step++
							if step == 1 {
								ph := (*platformHandler)(rt)
								ph.Preedit("ni", 2)
								ph.Preedit("", 0)
								ph.Text("你")
								commitPendingAfterNestedText = rt.imeCommitPending
							}
						}),
					)
			}))
			defer win.Close()
			rt = win.rt
			rt.produceFrame(true)

			rt.setFocus("root/tf", false)
			(*platformHandler)(rt).Key(platform.KeyEvent{Key: string(KeyF2), Down: true})
			if commitPendingAfterNestedText || rt.imeCommitPending || text != "A你12" {
				t.Fatalf("nested IME commit left imeCommitPending=%v (final=%v) or broke FIFO order text=%q, want A你12",
					commitPendingAfterNestedText, rt.imeCommitPending, text)
			}
		}

		// Subcase A2: composited WebView HostIME synchronous Text delivery clears imeCommitPending and preserves FIFO order.
		{
			baseCW := newHeadlessCompositedWindow()
			var rt *windowRuntime
			var h *Headless
			commitPendingAfterHostText := true
			hostTextFired := false
			trace := []string{}
			armHostIMECommit := false
			armedKeySequence := false
			armScrollHook := false
			var scrollPt Point

			imeWin := &stage5CompIMEWindow{
				headlessCompositedWindow: baseCW,
				onHostIME: func(_ string, ev platform.HostIMEEvent) {
					if ev.Kind == platform.HostIMEPreedit && ev.Text == "" && armHostIMECommit {
						armHostIMECommit = false
						hostTextFired = true
						(*platformHandler)(rt).Text("中文")
						commitPendingAfterHostText = rt.imeCommitPending
					}
				},
			}

			v := newView(func(*Cx) Element {
				return Div().ID("root").Width(320).Height(240).
					OnKeyDown(func(_ *Cx, e KeyEvent) bool {
						if e.Key == KeyF2 && e.Mods == ModCtrl && !armedKeySequence {
							armedKeySequence = true
							ph := (*platformHandler)(rt)
							ph.Text("1")
							ph.Preedit("py", 2)
							armHostIMECommit = true
							ph.Preedit("", 0)
							armScrollHook = true
							ph.Scroll(platform.ScrollEvent{X: scrollPt.X, Y: scrollPt.Y, DY: 20})
							ph.Text("X")
							return true
						}
						return false
					}).
					Child(
						Div().ID("scroller").Width(320).Height(240).Column().
							OnPointerMove(func(*Cx, PointerEvent) {
								if len(trace) > 0 && trace[len(trace)-1] == "scroll" {
									trace = append(trace, "move")
								}
							}).
							Child(
								WebView("wv").Width(240).Height(80).Shrink(0),
								Div().ID("below-pad").Width(240).Height(140).Shrink(0).
									OnWheel(func(cx *Cx, _ WheelEvent) bool {
										if !armScrollHook {
											return false
										}
										armScrollHook = false
										trace = append(trace, "scroll")
										(*platformHandler)(cx.w).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: scrollPt.X + 4, Y: scrollPt.Y + 4})
										return true
									}),
							),
					)
			})
			h = NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, compositedHost: baseCW})
			defer h.Close()
			h.do(func() {
				rt = h.w
				rt.plat = imeWin
				rt.setFocus("root/scroller/wv", false)
				baseCW.resetForwarded()
			})
			sb := mustBounds(t, h, "root/scroller/below-pad")
			scrollPt = Point{X: sb.X + sb.Width/2, Y: sb.Y + 60}
			h.do(func() {
				(*platformHandler)(rt).Key(platform.KeyEvent{Key: string(KeyF2), Mods: platform.ModCtrl, Down: true})
			})
			h.Settle()
			h.do(func() {
				rt.plat = baseCW
			})

			var committed []string
			h.do(func() {
				for _, ev := range baseCW.imes {
					if ev.ev.Kind == platform.HostIMECommit {
						committed = append(committed, ev.ev.Text)
					}
				}
			})
			if !hostTextFired || commitPendingAfterHostText || rt.imeCommitPending {
				t.Fatalf("composited WebView synchronous Text inside Preedit('',0) failed to clear imeCommitPending: fired=%v mid=%v final=%v",
					hostTextFired, commitPendingAfterHostText, rt.imeCommitPending)
			}
			if !slices.Equal(committed, []string{"中文", "1", "X"}) || !slices.Equal(trace, []string{"scroll", "move"}) {
				t.Fatalf("composited IME + scroll + Text FIFO order mismatch: commits=%v trace=%v", committed, trace)
			}
			noErrors(t, h)
		}

		// Subcase B: non-Text queued items (Scroll / Pointer) clear stale imeCommitPending before invoking callbacks,
		// while an empty queue still allows immediate two-step Preedit("",0) -> Text("拼").
		for _, headKind := range []string{"scroll", "pointer"} {
			t.Run("fifo_head_"+headKind, func(t *testing.T) {
				p := &frameSpyPlatform{}
				app := stage1NewApp(t, p)
				defer app.shutdown()

				text := ""
				armCallback := false
				var rt *windowRuntime
				var movePt, scrollPt Point

				win := app.OpenWindow(WindowOptions{Title: "QueueNonTextIME", Width: 300, Height: 200}, newView(func(*Cx) Element {
					return Div().ID("root").Width(300).Height(200).Column().
						Child(
							TextField("tf", text).Width(200).Height(32).OnChange(func(_ *Cx, v string) {
								text = v
							}),
							Div().ID("scroller").Width(240).Height(60).
								OnWheel(func(*Cx, WheelEvent) bool {
									if armCallback {
										armCallback = false
										(*platformHandler)(rt).Text("2")
									}
									return true
								}),
							Div().ID("mover").Width(240).Height(60).
								OnPointerMove(func(*Cx, PointerEvent) {
									if armCallback {
										armCallback = false
										(*platformHandler)(rt).Text("2")
									}
								}),
						)
				}))
				defer win.Close()
				rt = win.rt
				rt.produceFrame(true)

				scrollPt = stage1ElementCenter(t, rt, "root/scroller")
				movePt = stage1ElementCenter(t, rt, "root/mover")
				ph := (*platformHandler)(rt)
				rt.setFocus("root/tf", false)
				ph.Preedit("拼", 3)

				if headKind == "scroll" {
					rt.pendingInputs = append(rt.pendingInputs, pendingInput{
						kind:    pendingInputScroll,
						hideGen: rt.hideGeneration,
						scroll:  platform.ScrollEvent{X: scrollPt.X, Y: scrollPt.Y, DY: 24},
					})
				} else {
					rt.pendingInputs = append(rt.pendingInputs, pendingInput{
						kind:    pendingInputPointer,
						hideGen: rt.hideGeneration,
						pointer: platform.PointerEvent{Phase: platform.PointerMove, X: movePt.X, Y: movePt.Y},
					})
				}
				rt.pendingInputs = append(rt.pendingInputs, pendingInput{
					kind:    pendingInputText,
					hideGen: rt.hideGeneration,
					text:    "1",
				})
				armCallback = true
				ph.Preedit("", 0)

				if text != "12" || rt.imeCommitPending {
					t.Fatalf("head %s leaked imeCommitPending into callback: text=%q commitPending=%v",
						headKind, text, rt.imeCommitPending)
				}

				// Same-stack normal two-step Preedit("", 0) -> Text("拼") still commits when queue is empty.
				text = ""
				rt.invalidate(win.rt.root)
				rt.produceFrame(true)
				rt.setFocus("root/tf", false)
				ph.Preedit("py", 2)
				ph.Preedit("", 0)
				if !rt.imeCommitPending {
					t.Fatal("expected imeCommitPending=true after normal Preedit('',0) with empty queue")
				}
				ph.Text("拼")
				if text != "拼" || rt.imeCommitPending {
					t.Fatalf("normal two-step IME commit broken: text=%q commitPending=%v", text, rt.imeCommitPending)
				}
			})
		}

		// Subcase C: direct idle non-text inputs (Scroll / PointerMove) with empty queue clear stale
		// imeCommitPending at dispatch entry so nested callbacks cannot bypass queued inputs.
		for _, directKind := range []string{"scroll", "pointer"} {
			t.Run("direct_non_text_"+directKind, func(t *testing.T) {
				p := &frameSpyPlatform{}
				app := stage1NewApp(t, p)
				defer app.shutdown()

				text1, text2 := "", ""
				armEntry := false
				armFollower := false
				sawMidPending := true
				sawTextAtMove := "unset"
				var rt *windowRuntime
				var wheelPt, movePt Point

				win := app.OpenWindow(WindowOptions{Title: "DirectNonTextIME", Width: 300, Height: 220}, newView(func(*Cx) Element {
					return Div().ID("root").Width(300).Height(220).Column().Child(
						TextField("tf1", text1).Width(200).Height(32).OnChange(func(_ *Cx, v string) { text1 = v }),
						TextField("tf2", text2).Width(200).Height(32).OnChange(func(_ *Cx, v string) { text2 = v }),
						Div().ID("wheel-box").Width(240).Height(60).
							OnWheel(func(*Cx, WheelEvent) bool {
								if directKind == "scroll" && armEntry {
									armEntry = false
									armFollower = true
									sawMidPending = rt.imeCommitPending
									(*platformHandler)(rt).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: movePt.X, Y: movePt.Y})
									(*platformHandler)(rt).Text("2")
									return true
								}
								if directKind == "pointer" && armFollower {
									armFollower = false
									rt.setFocus("root/tf2", false)
									return true
								}
								return false
							}),
						Div().ID("move-box").Width(240).Height(60).
							OnPointerMove(func(*Cx, PointerEvent) {
								if directKind == "pointer" && armEntry {
									armEntry = false
									armFollower = true
									sawMidPending = rt.imeCommitPending
									(*platformHandler)(rt).Scroll(platform.ScrollEvent{X: wheelPt.X, Y: wheelPt.Y, DY: 20})
									(*platformHandler)(rt).Text("2")
									return
								}
								if directKind == "scroll" && armFollower {
									armFollower = false
									sawTextAtMove = text1
									rt.setFocus("root/tf2", false)
								}
							}),
					)
				}))
				defer win.Close()
				rt = win.rt
				rt.produceFrame(true)

				wheelPt = stage1ElementCenter(t, rt, "root/wheel-box")
				movePt = stage1ElementCenter(t, rt, "root/move-box")
				ph := (*platformHandler)(rt)
				rt.setFocus("root/tf1", false)
				ph.Preedit("py", 2)
				ph.Preedit("", 0)
				if !rt.imeCommitPending {
					t.Fatal("expected imeCommitPending=true after canceled Preedit('',0)")
				}

				armEntry = true
				if directKind == "scroll" {
					ph.Scroll(platform.ScrollEvent{X: wheelPt.X, Y: wheelPt.Y, DY: 20})
				} else {
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: movePt.X, Y: movePt.Y})
				}
				if armEntry || armFollower || sawMidPending || rt.imeCommitPending || text1 != "" || text2 != "2" {
					t.Fatalf("direct %s leaked stale imeCommitPending: entry=%v follower=%v mid=%v final=%v text1=%q text2=%q moveSaw=%q",
						directKind, armEntry, armFollower, sawMidPending, rt.imeCommitPending, text1, text2, sawTextAtMove)
				}
				if directKind == "scroll" && sawTextAtMove != "" {
					t.Fatalf("Text bypassed queued PointerMove during %s: sawTextAtMove=%q", directKind, sawTextAtMove)
				}

				// Same-stack two-step Preedit("",0) -> Text("拼") still succeeds when queue is empty.
				text1 = ""
				rt.invalidate(win.rt.root)
				rt.produceFrame(true)
				rt.setFocus("root/tf1", false)
				ph.Preedit("py", 2)
				ph.Preedit("", 0)
				if !rt.imeCommitPending {
					t.Fatal("expected imeCommitPending=true before adjacent two-step Text commit")
				}
				ph.Text("拼")
				if text1 != "拼" || rt.imeCommitPending {
					t.Fatalf("two-step IME commit failed after direct non-text run: text1=%q commitPending=%v",
						text1, rt.imeCommitPending)
				}
			})
		}

		// Subcase D: queued PointerDown and rejected busy KeyDown inside a native IME turn
		// do not pre-clear imeCommitPending; test both when enclosed by an outer Key dispatch
		// and when top-level Preedit("",0) itself is the outer dispatch.
		for _, outerMode := range []string{"outer_key_dispatch", "top_level_preedit_outer_dispatch"} {
			for _, busyAction := range []string{"queued_pointer_down", "busy_key_down"} {
				t.Run(outerMode+"_"+busyAction+"_preserves_ime", func(t *testing.T) {
					baseCW := newHeadlessCompositedWindow()
					var rt *windowRuntime
					var h *Headless
					tfBText := ""
					armKey := false
					armHostHook := false
					hookRan := false
					pendingInsideHook := false
					pendingAfterPreedit := false
					var tfBPt Point

					imeWin := &stage5CompIMEWindow{
						headlessCompositedWindow: baseCW,
						onHostIME: func(_ string, ev platform.HostIMEEvent) {
							if ev.Kind == platform.HostIMEPreedit && ev.Text == "" && armHostHook {
								armHostHook = false
								hookRan = true
								ph := (*platformHandler)(rt)
								if busyAction == "queued_pointer_down" {
									ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: tfBPt.X, Y: tfBPt.Y})
									ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: tfBPt.X, Y: tfBPt.Y, Clicks: 1})
									ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: tfBPt.X, Y: tfBPt.Y, Clicks: 1})
								} else {
									ph.Key(platform.KeyEvent{Key: "x", Down: true, Text: "x", TextInputCandidate: true})
								}
								pendingInsideHook = rt.imeCommitPending
								if outerMode == "top_level_preedit_outer_dispatch" && busyAction == "queued_pointer_down" {
									// Commit inside the active preedit dispatch before outer safe-exit replays tfB click.
									ph.Text("拼")
								}
							}
						},
					}

					v := newView(func(*Cx) Element {
						return Div().ID("root").Width(320).Height(220).Column().
							OnKeyDown(func(_ *Cx, e KeyEvent) bool {
								if outerMode == "outer_key_dispatch" && e.Key == KeyF2 && e.Mods == ModCtrl && armKey {
									armKey = false
									ph := (*platformHandler)(rt)
									ph.Preedit("py", 2)
									armHostHook = true
									ph.Preedit("", 0)
									ph.Text("拼")
									return true
								}
								return false
							}).
							Child(
								WebView("wv").Width(240).Height(80),
								TextField("tfB", tfBText).Width(200).Height(32).OnChange(func(_ *Cx, v string) {
									tfBText = v
								}),
							)
					})
					h = NewHeadless(v, HeadlessOptions{Width: 320, Height: 220, compositedHost: baseCW})
					defer h.Close()

					tfBPt = mustBounds(t, h, "root/tfB").Center()
					h.do(func() {
						rt = h.w
						rt.plat = imeWin
						rt.setFocus("root/wv", false)
						baseCW.resetForwarded()
						ph := (*platformHandler)(rt)
						if outerMode == "outer_key_dispatch" {
							armKey = true
							ph.Key(platform.KeyEvent{Key: string(KeyF2), Mods: platform.ModCtrl, Down: true})
						} else {
							ph.Preedit("py", 2)
							armHostHook = true
							ph.Preedit("", 0)
							pendingAfterPreedit = rt.imeCommitPending
							if busyAction == "busy_key_down" {
								ph.Text("拼")
							}
						}
					})
					h.Settle()

					var committedA []string
					h.do(func() {
						rt.plat = baseCW
						for _, ev := range baseCW.imes {
							if ev.id == "root/wv" && ev.ev.Kind == platform.HostIMECommit {
								committedA = append(committedA, ev.ev.Text)
							}
						}
					})
					if !hookRan || !pendingInsideHook || !slices.Equal(committedA, []string{"拼"}) || tfBText != "" || rt.imeCommitPending {
						t.Fatalf("%s/%s broke two-step IME preservation: hook=%v midPending=%v commitsA=%v tfB=%q finalPending=%v",
							outerMode, busyAction, hookRan, pendingInsideHook, committedA, tfBText, rt.imeCommitPending)
					}
					if outerMode == "top_level_preedit_outer_dispatch" && busyAction == "busy_key_down" && !pendingAfterPreedit {
						t.Fatal("busy KeyDown cleared imeCommitPending before top-level Preedit('',0) returned")
					}
					noErrors(t, h)
				})
			}
		}
	})

	t.Run("WebViewCrossHostCaptureConflictZeroSideEffects", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		aOuterLeaves := 0
		ctxCCount := 0

		v := newView(func(*Cx) Element {
			return Div().ID("root").Width(360).Height(340).Column().Child(
				Div().ID("aWrap").Width(320).Height(100).
					OnPointerLeave(func(*Cx) { aOuterLeaves++ }).
					Child(WebView("wvA").Width(280).Height(80)),
				Div().ID("bWrap").Width(320).Height(100).
					Child(WebView("wvB").Width(280).Height(80)),
				Div().ID("cWrap").Width(320).Height(100).Column().
					OnContextMenu(func(*Cx, float32, float32) { ctxCCount++ }).
					Child(WebView("wvC").Width(280).Height(60)),
			)
		})

		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 340, compositedHost: cw})
		defer h.Close()

		wvAPt := mustBounds(t, h, "root/aWrap/wvA").Center()
		wvBPt := mustBounds(t, h, "root/bWrap/wvB").Center()
		cBounds := mustBounds(t, h, "root/cWrap")
		cMenuPt := Point{X: cBounds.X + 20, Y: cBounds.Y + 80}

		var capAfter, focusAfter string
		var composingAfter, hoverHasA, imesSentToA bool
		var leavesBeforeC int
		var rejectedDownsB []headlessHostPointer
		var cHostPointers []headlessHostPointer

		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			ph.Preedit("拼", 3)
			cw.resetForwarded()

			for _, btn := range []platform.PointerButton{platform.PointerButtonSecondary, platform.PointerButtonMiddle, platform.PointerButtonPrimary} {
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: btn, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
				if aOuterLeaves != 0 {
					return
				}
				if !slices.Contains(h.w.interact.hover.chain, "root/aWrap/wvA") || h.w.focus != "root/aWrap/wvA" || !h.w.composing {
					return
				}
			}

			for _, ev := range cw.pointers {
				if ev.id == "root/bWrap/wvB" {
					rejectedDownsB = append(rejectedDownsB, ev)
				}
			}

			ph.Text("字")
			for _, ev := range cw.imes {
				if ev.id == "root/aWrap/wvA" && ev.ev.Kind == platform.HostIMECommit && ev.ev.Text == "字" {
					imesSentToA = true
				}
			}

			leavesBeforeC = aOuterLeaves
			capAfter = h.w.interact.host.captureID
			focusAfter = h.w.focus
			composingAfter = h.w.composing
			hoverHasA = slices.Contains(h.w.interact.hover.chain, "root/aWrap/wvA")

			cw.resetForwarded()
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonSecondary, X: cMenuPt.X, Y: cMenuPt.Y, Clicks: 1})
			for _, ev := range cw.pointers {
				if ev.id == "root/cWrap/wvC" {
					cHostPointers = append(cHostPointers, ev)
				}
			}
		})

		if leavesBeforeC != 0 || !hoverHasA || focusAfter != "root/aWrap/wvA" || composingAfter || capAfter != "root/aWrap/wvA" {
			t.Fatalf("cross-host capture conflict caused side effects: leaves=%d hoverHasA=%v focus=%q composing=%v cap=%q",
				leavesBeforeC, hoverHasA, focusAfter, composingAfter, capAfter)
		}
		if len(rejectedDownsB) != 0 {
			t.Fatalf("denied cross-host presses reached wvB: %+v", rejectedDownsB)
		}
		if !imesSentToA {
			t.Fatalf("committed IME text did not reach captured wvA: imes=%+v", cw.imes)
		}
		if ctxCCount != 1 || len(cHostPointers) != 0 {
			t.Fatalf("context menu priority regression on cWrap: ctxCCount=%d cHostPointers=%+v",
				ctxCCount, cHostPointers)
		}
		noErrors(t, h)
	})

	t.Run("WebViewCrossHostConflictLayerDismissAndPaintOnly", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		aOuterLeaves := 0
		popOpen := true
		popDismisses := 0
		sheetOpen := false
		sheetDismisses := 0

		v := newView(func(*Cx) Element {
			root := Div().ID("root").Width(360).Height(320).Column().Child(
				Div().ID("aWrap").Width(240).Height(100).
					OnPointerLeave(func(*Cx) { aOuterLeaves++ }).
					Child(WebView("wvA").Width(240).Height(80)),
				Div().ID("bWrap").Width(240).Height(100).
					Child(WebView("wvB").Width(240).Height(80)),
				Div().ID("badge").Width(120).Height(30).Background(RGB(0x222222)),
			)
			if sheetOpen {
				root.Child(Sheet("sh").Edge(SheetEdgeEnd).Size(80).Modal(false).DismissOnBackdrop(true).FocusOnOpen(false).
					OnDismiss(func(*Cx) {
						sheetOpen = false
						sheetDismisses++
					}).
					Child(Div().ID("sh-body").Width(60).Height(80).Child(Text("S"))))
			}
			if popOpen {
				root.Child(Popover("pop").AnchorRect(Rect{X: 250, Y: 220, Width: 70, Height: 60}).
					OnDismiss(func(cx *Cx) {
						popOpen = false
						popDismisses++
						cx.Notify()
					}).
					Content(Div().ID("pop-body").Width(60).Height(40).Child(Text("P"))))
			}
			return root
		})

		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 320, compositedHost: cw})
		defer h.Close()

		wvAPt := mustBounds(t, h, "root/aWrap/wvA").Center()
		wvBPt := mustBounds(t, h, "root/bWrap/wvB").Center()

		// Case A: layer already dismissed on the same presented frame while composing skips flush
		// must still reject cross-host presses on wvB with zero side effects.
		var caseAOK bool
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			ph.Preedit("拼", 3)
			h.w.dismissLayers(h.w.presented.byID.get("root/aWrap/wvA"), wvAPt, platform.PointerButtonPrimary)
			if popDismisses != 1 {
				return
			}
			cw.resetForwarded()
			for _, btn := range []platform.PointerButton{platform.PointerButtonSecondary, platform.PointerButtonPrimary} {
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: btn, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
			}
			bHits := 0
			for _, ev := range cw.pointers {
				if ev.id == "root/bWrap/wvB" {
					bHits++
				}
			}
			caseAOK = aOuterLeaves == 0 &&
				slices.Contains(h.w.interact.hover.chain, "root/aWrap/wvA") &&
				h.w.composing &&
				h.w.focus == "root/aWrap/wvA" &&
				bHits == 0
			ph.Text("消")
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
		})
		if !caseAOK {
			t.Fatalf("already-dismissed layer broke cross-host conflict guard: leaves=%d composing=%v focus=%q",
				aOuterLeaves, h.w.composing, h.w.focus)
		}
		h.Settle()

		// Case B: establish wvA left capture + preedit first, then mount an open Popover,
		// then click wvB: Popover dismisses while pointerPos stays wvAPt, aOuterLeaves stays 0
		// (even after a subsequent paint-only frame), and wvA composition/focus remain intact.
		h.do(func() {
			popOpen = false
			popDismisses = 0
			aOuterLeaves = 0
			h.w.invalidate(v)
		})
		h.Settle()

		var caseBOK, imeKeptOnA, repaintedCaseB bool
		var posAfterClickB, posAfterPaintB Point
		var leavesAfterPaintB int
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			ph.Preedit("拼", 3)

			popOpen = true
			popDismisses = 0
			h.w.invalidate(v)
			h.w.produceFrame(true)
			if h.w.presented.byID.get("root/pop") == nil || !popOpen || popDismisses != 0 {
				return
			}

			cw.resetForwarded()
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
			bHits := 0
			for _, ev := range cw.pointers {
				if ev.id == "root/bWrap/wvB" {
					bHits++
				}
			}
			posAfterClickB = h.w.interact.pointerPos
			caseBOK = popDismisses == 1 && !popOpen &&
				aOuterLeaves == 0 &&
				posAfterClickB == wvAPt &&
				h.w.composing &&
				h.w.focus == "root/aWrap/wvA" &&
				h.w.interact.host.captureID == "root/aWrap/wvA" &&
				bHits == 0

			h.w.produceFrame(true)
			caseBOK = caseBOK &&
				h.w.presented.byID.get("root/pop") == nil &&
				h.w.interact.pointerPos == wvAPt &&
				aOuterLeaves == 0 &&
				h.w.composing &&
				h.w.focus == "root/aWrap/wvA" &&
				h.w.interact.host.captureID == "root/aWrap/wvA"

			prevF := h.w.presented
			h.w.values.repaint = true
			h.w.repaint = true
			h.w.needsFrame = true
			h.w.produceFrame(true)
			repaintedCaseB = h.w.presented != prevF && h.w.presented.repainted
			posAfterPaintB = h.w.interact.pointerPos
			leavesAfterPaintB = aOuterLeaves

			ph.Text("字")
			for _, ev := range cw.imes {
				if ev.id == "root/aWrap/wvA" && ev.ev.Kind == platform.HostIMECommit && ev.ev.Text == "字" {
					imeKeptOnA = true
				}
			}
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
		})
		if !caseBOK || !repaintedCaseB || posAfterPaintB != wvAPt || leavesAfterPaintB != 0 || !imeKeptOnA {
			t.Fatalf("first click on wvB dismissing popover broke conflict invariants: ok=%v repainted=%v posB=%v->%v want=%v leaves=%d imeKept=%v dismisses=%d",
				caseBOK, repaintedCaseB, posAfterClickB, posAfterPaintB, wvAPt, leavesAfterPaintB, imeKeptOnA, popDismisses)
		}
		h.Settle()

		// Case C: denied cross-host Down keeps pointerPos at wvAPt so a subsequent paint-only frame
		// triggers updateHover without leaving aWrap.
		h.do(func() {
			popOpen = false
			aOuterLeaves = 0
			h.w.invalidate(v)
		})
		h.Settle()

		var posBeforePaint, posAfterPaint Point
		var repainted, sameFrame bool
		var leavesBeforePaint, leavesAfterPaint int
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			h.w.produceFrame(true)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
			posBeforePaint = h.w.interact.pointerPos
			leavesBeforePaint = aOuterLeaves

			prevF := h.w.presented
			h.w.values.repaint = true
			h.w.repaint = true
			h.w.needsFrame = true
			h.w.produceFrame(true)
			sameFrame = h.w.presented == prevF
			repainted = !sameFrame && h.w.presented.repainted
			posAfterPaint = h.w.interact.pointerPos
			leavesAfterPaint = aOuterLeaves
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
		})
		if !repainted || posBeforePaint != wvAPt || posAfterPaint != wvAPt || leavesBeforePaint != 0 || leavesAfterPaint != 0 {
			t.Fatalf("denied cross-host press mutated pointerPos or leaked leave on paint-only frame: repainted=%v same=%v pos=%v->%v want=%v leaves=%d->%d",
				repainted, sameFrame, posBeforePaint, posAfterPaint, wvAPt, leavesBeforePaint, leavesAfterPaint)
		}
		h.Settle()

		// Case D: two open layers (non-modal Sheet + topmost Popover) on cross-host Down to wvB
		// must dismiss Popover, keep Sheet open, and preserve wvA capture, composition, hover, and focus.
		for _, btn := range []platform.PointerButton{platform.PointerButtonPrimary, platform.PointerButtonSecondary} {
			h.do(func() {
				sheetOpen = false
				popOpen = false
				aOuterLeaves = 0
				h.w.invalidate(v)
			})
			h.Settle()

			var caseDOK, imeKeptD bool
			h.do(func() {
				ph := (*platformHandler)(h.w)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
				ph.Preedit("拼", 3)

				sheetOpen = true
				sheetDismisses = 0
				popOpen = true
				popDismisses = 0
				h.w.invalidate(v)
				h.w.produceFrame(true)
				if h.w.presented.byID.get("root/sh") == nil || h.w.presented.byID.get("root/pop") == nil {
					return
				}

				cw.resetForwarded()
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: btn, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
				bHits := 0
				for _, ev := range cw.pointers {
					if ev.id == "root/bWrap/wvB" {
						bHits++
					}
				}
				caseDOK = popDismisses == 1 && !popOpen &&
					sheetDismisses == 0 && sheetOpen &&
					aOuterLeaves == 0 &&
					h.w.interact.pointerPos == wvAPt &&
					h.w.composing &&
					h.w.focus == "root/aWrap/wvA" &&
					h.w.interact.host.captureID == "root/aWrap/wvA" &&
					bHits == 0

				// A second same-frame external press dismisses the underlying Sheet while
				// continuing to isolate wvA capture, composition, hover, and focus.
				frameBeforeSecond := h.w.presented
				cw.resetForwarded()
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: btn, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
				bHits2 := 0
				for _, ev := range cw.pointers {
					if ev.id == "root/bWrap/wvB" {
						bHits2++
					}
				}
				caseDOK = caseDOK &&
					h.w.presented == frameBeforeSecond &&
					popDismisses == 1 && !popOpen &&
					sheetDismisses == 1 && !sheetOpen &&
					aOuterLeaves == 0 &&
					h.w.interact.pointerPos == wvAPt &&
					h.w.composing &&
					h.w.focus == "root/aWrap/wvA" &&
					h.w.interact.host.captureID == "root/aWrap/wvA" &&
					bHits2 == 0

				ph.Text("字")
				for _, ev := range cw.imes {
					if ev.id == "root/aWrap/wvA" && ev.ev.Kind == platform.HostIMECommit && ev.ev.Text == "字" {
						imeKeptD = true
					}
				}
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			})
			if !caseDOK || !imeKeptD {
				t.Fatalf("Sheet+Popover cross-host click (btn=%v) failed: ok=%v imeKept=%v popDis=%d shDis=%d leaves=%d composing=%v focus=%q",
					btn, caseDOK, imeKeptD, popDismisses, sheetDismisses, aOuterLeaves, h.w.composing, h.w.focus)
			}
			h.Settle()
		}
		noErrors(t, h)
	})

	t.Run("WebViewClosedHostCaptureDoesNotBlockCrossHost", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		v := newView(func(*Cx) Element {
			return Div().ID("root").Width(320).Height(220).Column().Child(
				Div().ID("aWrap").Width(240).Height(100).Child(WebView("wvA").Width(240).Height(80)),
				Div().ID("bWrap").Width(240).Height(100).Child(WebView("wvB").Width(240).Height(80)),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 220, compositedHost: cw})
		defer h.Close()

		wvAPt := mustBounds(t, h, "root/aWrap/wvA").Center()
		wvBPt := mustBounds(t, h, "root/bWrap/wvB").Center()

		var acqOK, conflictAfterClosed, fwdOK bool
		var capAfterCanAcq, capAfterDown, focusAfterDown string
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvAPt.X, Y: wvAPt.Y})
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvAPt.X, Y: wvAPt.Y, Clicks: 1})
			// Keep wvA hostState present in w.hosts while marking closedHosts[A] = true.
			if h.w.closedHosts == nil {
				h.w.closedHosts = map[string]bool{}
			}
			h.w.closedHosts["root/aWrap/wvA"] = true
			stB := h.w.hosts["root/bWrap/wvB"]
			acqOK = h.w.canAcquireHostCapture("root/bWrap/wvB", stB)
			capAfterCanAcq = h.w.interact.host.captureID

			// Re-arm capture on closed A and verify PointerDown on B is neither conflict-blocked nor denied.
			h.w.interact.setHostCapture("root/aWrap/wvA", h.w.hosts["root/aWrap/wvA"], platform.PointerButtonPrimary)
			cw.resetForwarded()
			plan := h.w.planPointerDown(h.w.presented, wvBPt, platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary})
			conflictAfterClosed = plan.hostConflict || plan.kind != downLeftHostForward
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvBPt.X, Y: wvBPt.Y, Clicks: 1})
			for _, ev := range cw.pointers {
				if ev.id == "root/bWrap/wvB" && ev.ev.Phase == platform.PointerDown {
					fwdOK = true
				}
			}
			capAfterDown = h.w.interact.host.captureID
			focusAfterDown = h.w.focus
		})
		if !acqOK || capAfterCanAcq != "" || conflictAfterClosed || !fwdOK || capAfterDown != "root/bWrap/wvB" || focusAfterDown != "root/bWrap/wvB" {
			t.Fatalf("closedHosts[A] still blocked cross-host B: acq=%v capClear=%q conflict=%v fwd=%v capAfter=%q focus=%q",
				acqOK, capAfterCanAcq, conflictAfterClosed, fwdOK, capAfterDown, focusAfterDown)
		}
		noErrors(t, h)
	})

	t.Run("HiddenWindowSplitAgentModalBlinkCancelsResizeEnd", func(t *testing.T) {
		var size float32 = 100
		resizeEnds := 0
		blinkModal := false

		v := newView(func(*Cx) Element {
			return Split("w",
				Pane("a", nil).Size(size).MinSize(40).MaxSize(200).
					OnResize(func(cx *Cx, val float32) {
						size = val
						if blinkModal {
							blinkModal = false
							m := cx.App().OpenWindow(WindowOptions{
								Title: "SplitBlinkModal", Width: 180, Height: 100,
								Kind: WindowKindDialog, Modal: WindowModalityApplication,
							}, emptyView())
							m.Close()
						}
					}).
					OnResizeEnd(func(*Cx, float32) { resizeEnds++ }),
				Pane("b", nil),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 120})
		defer h.Close()

		h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Mutate) })
		h.Window().Hide()
		h.Settle()

		runSetValue := func(px string) *agent.Error {
			var actErr *agent.Error
			h.do(func() {
				sess := &agentSession{app: h.app, granted: Mutate, hello: true, out: func(agent.Response) {}}
				_, actErr = sess.act(h.w, agent.ActParams{
					Window: h.w.id,
					Rev:    h.w.semRev,
					Target: "w/a-divider",
					Op:     agent.OpSetValue,
					Value:  json.RawMessage(px),
				})
			})
			h.Settle()
			return actErr
		}

		blinkModal = true
		if err := runSetValue(`"140"`); err != nil {
			t.Fatalf("hidden split modal-blink OpSetValue failed: %v", err)
		}
		if blinkModal || size != 140 || resizeEnds != 0 {
			t.Fatalf("modal blink during agent hidden split resize wrong state: blinkLeft=%v size=%v ends=%d",
				blinkModal, size, resizeEnds)
		}

		if err := runSetValue(`"160"`); err != nil {
			t.Fatalf("hidden normal split OpSetValue failed: %v", err)
		}
		if size != 160 || resizeEnds != 1 {
			t.Fatalf("hidden normal split OpSetValue size=%v ends=%d, want 160 and 1", size, resizeEnds)
		}
		noErrors(t, h)
	})

	t.Run("OverflowClearsNormalUpInOnError", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var rt *windowRuntime
		var errCount int
		var activeInErr, clickEnteredActive, sliderEnteredActive bool
		var btnPt, sliderPt Point

		app.OnError(func(error) {
			errCount++
			activeInErr = rt.interact.normalUp.active
		})

		overflowMoves := func(pt Point) {
			ph := (*platformHandler)(rt)
			for range maxPendingInputsCap + 1 {
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X + 1, Y: pt.Y + 1})
			}
		}

		win := app.OpenWindow(WindowOptions{Title: "NormalUpOverflow", Width: 300, Height: 200}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200).Column().Child(
				Button("btn", "Go").Width(120).Height(32).OnClick(func(*Cx) {
					clickEnteredActive = rt.interact.normalUp.active
					overflowMoves(btnPt)
				}),
				Slider("sl", 20, 0, 100).Width(200).Height(28).OnChangeEnd(func(*Cx, float32) {
					sliderEnteredActive = rt.interact.normalUp.active
					overflowMoves(sliderPt)
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		btnPt = stage1ElementCenter(t, rt, "root/btn")
		sliderPt = stage1ElementCenter(t, rt, "root/sl")

		stage5DispatchClick(t, rt, "root/btn")
		if !clickEnteredActive || errCount != 1 || activeInErr || rt.interact.normalUp.active {
			t.Fatalf("Button.OnClick overflow failed to clear normalUp before OnError: entered=%v errs=%d inErr=%v after=%v",
				clickEnteredActive, errCount, activeInErr, rt.interact.normalUp.active)
		}

		// Re-establish clean frame then overflow inside Slider.OnChangeEnd on PointerUp.
		rt.produceFrame(true)
		errCount = 0
		activeInErr = true
		ph := (*platformHandler)(rt)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: sliderPt.X, Y: sliderPt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: sliderPt.X, Y: sliderPt.Y, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: sliderPt.X + 20, Y: sliderPt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: sliderPt.X + 20, Y: sliderPt.Y, Clicks: 1})
		if !sliderEnteredActive || errCount != 1 || activeInErr || rt.interact.normalUp.active {
			t.Fatalf("Slider.OnChangeEnd overflow failed to clear normalUp before OnError: entered=%v errs=%d inErr=%v after=%v",
				sliderEnteredActive, errCount, activeInErr, rt.interact.normalUp.active)
		}
	})

	t.Run("PrepareFitBeforeShowPanicResetsShowPhase", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		boxH := float32(100)
		rowCount := 10
		workH := float32(900)
		panicMsg := ""
		var tr *Tray

		panelView := newView(func(*Cx) Element {
			list := Div().ID("sc").Width(200).Height(60).Column().OverflowYScroll().
				OnScroll(func(*Cx, ScrollInfo) {
					if panicMsg != "" {
						msg := panicMsg
						panicMsg = ""
						panic(msg)
					}
				})
			for i := range rowCount {
				list.Child(Div().ID("row-" + string(rune('a'+i))).Height(30).Shrink(0))
			}
			return Div().ID("panel-root").Width(240).Column().Child(
				Div().ID("box").Height(boxH),
				list,
			)
		})

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 240, FitContent: true, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Arm scroll offset on initial open so shrinking rowCount fires unrecovered postCommitScroll panic in produceFrame.
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)
		scPt := stage1ElementCenter(t, rt, "panel-root/sc")
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 120})
		rt.produceFrame(true)
		tr.ClosePanel()

		fp := p.panels[0]
		fp.workAreaFn = func(*platform.TrayAnchor) (float32, float32, bool) {
			return 1200, workH, true
		}

		// Case 1: panic during closed-state pre-show FitContent measurement.
		boxH = 150
		rowCount = 1
		rt.invalidate(panelView)
		panicMsg = "fit-open-boom"
		var caught any
		func() {
			defer func() { caught = recover() }()
			tr.OpenPanel()
		}()
		if caught != "fit-open-boom" || tr.panel.showPhase != trayShowIdle || tr.PanelOpen() {
			t.Fatalf("closed-state prepareFitBeforeShow panic left stuck phase: caught=%v phase=%v open=%v",
				caught, tr.panel.showPhase, tr.PanelOpen())
		}

		rt.invalidate(panelView)
		tr.OpenPanel()
		if !tr.PanelOpen() || tr.panel.showPhase != trayShowIdle || rt.height != 210 {
			t.Fatalf("tray panel did not recover after open-fit panic: open=%v phase=%v h=%v",
				tr.PanelOpen(), tr.panel.showPhase, rt.height)
		}

		// Re-arm scroll offset before open-state refit panic.
		rowCount = 10
		rt.invalidate(panelView)
		rt.produceFrame(true)
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 120})
		rt.produceFrame(true)

		// Case 2: panic during open-state refit FitContent measurement.
		workH = 500
		boxH = 180
		rowCount = 1
		rt.invalidate(panelView)
		panicMsg = "fit-refit-boom"
		caught = nil
		func() {
			defer func() { caught = recover() }()
			tr.OpenPanel()
		}()
		if caught != "fit-refit-boom" || tr.panel.showPhase != trayShowIdle || !tr.PanelOpen() {
			t.Fatalf("open-state prepareFitBeforeShow panic left stuck phase: caught=%v phase=%v open=%v",
				caught, tr.panel.showPhase, tr.PanelOpen())
		}

		rt.invalidate(panelView)
		tr.OpenPanel()
		if !tr.PanelOpen() || tr.panel.showPhase != trayShowIdle || rt.height != 240 {
			t.Fatalf("tray panel did not recover after refit panic: open=%v phase=%v h=%v",
				tr.PanelOpen(), tr.panel.showPhase, rt.height)
		}

		// Re-arm scroll offset before unlocked dispatch open panic.
		workH = 900
		rowCount = 10
		rt.invalidate(panelView)
		rt.produceFrame(true)
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 120})
		rt.produceFrame(true)

		// Case 3: closed-state panic inside unlocked enterInputDispatch(true) isolates abortProduceFrame()
		// so showPhase must be reset to trayShowIdle strictly by runPrepareFitBeforeShow's local defer.
		tr.ClosePanel()
		boxH = 200
		rowCount = 1
		rt.invalidate(panelView)
		panicMsg = "fit-open-dispatch-boom"
		caught = nil
		scope := rt.enterInputDispatch(true)
		func() {
			defer func() { caught = recover() }()
			tr.OpenPanel()
		}()
		phaseBeforeScopeExit := tr.panel.showPhase
		rt.abortInputDispatch(scope)
		if caught != "fit-open-dispatch-boom" || phaseBeforeScopeExit != trayShowIdle || tr.PanelOpen() {
			t.Fatalf("unlocked input-dispatch open panic relied on abortProduceFrame: caught=%v phase=%v open=%v",
				caught, phaseBeforeScopeExit, tr.PanelOpen())
		}
		tr.OpenPanel()
		if !tr.PanelOpen() || tr.panel.showPhase != trayShowIdle || rt.height != 260 {
			t.Fatalf("tray panel failed to reopen cleanly after Case 3: open=%v phase=%v h=%v",
				tr.PanelOpen(), tr.panel.showPhase, rt.height)
		}

		// Re-arm scroll offset before Case 4.
		rowCount = 10
		rt.invalidate(panelView)
		rt.produceFrame(true)
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 120})
		rt.produceFrame(true)

		// Case 4: open-state refit panic inside unlocked enterInputDispatch(true) before abortInputDispatch().
		workH = 480
		boxH = 220
		rowCount = 1
		rt.invalidate(panelView)
		panicMsg = "fit-refit-dispatch-boom"
		caught = nil
		scope = rt.enterInputDispatch(true)
		func() {
			defer func() { caught = recover() }()
			tr.OpenPanel()
		}()
		phaseBeforeScopeExit = tr.panel.showPhase
		rt.abortInputDispatch(scope)
		if caught != "fit-refit-dispatch-boom" || phaseBeforeScopeExit != trayShowIdle || !tr.PanelOpen() {
			t.Fatalf("unlocked input-dispatch refit panic relied on abortProduceFrame: caught=%v phase=%v open=%v",
				caught, phaseBeforeScopeExit, tr.PanelOpen())
		}
		rt.invalidate(panelView)
		tr.OpenPanel()
		if !tr.PanelOpen() || tr.panel.showPhase != trayShowIdle || rt.height != 280 {
			t.Fatalf("tray panel failed refit recovery after Case 4: open=%v phase=%v h=%v",
				tr.PanelOpen(), tr.panel.showPhase, rt.height)
		}
	})

	t.Run("RunInputSafeExitBusyGuards", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		textVal := ""
		var rt *windowRuntime
		win := app.OpenWindow(WindowOptions{Title: "SafeExitBusy", Width: 260, Height: 140}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(140).Child(
				TextField("tf", textVal).Width(180).Height(32).OnChange(func(_ *Cx, v string) {
					textVal = v
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)
		rt.setFocus("root/tf", false)

		sw := p.spyWins[0]
		rt.needsFrame = true
		rt.deferredInputFrame = true
		rt.pendingInputs = []pendingInput{{kind: pendingInputText, hideGen: rt.hideGeneration, text: "Q"}}
		reqsBefore := sw.frameRequests

		for _, tc := range []struct {
			name  string
			set   func()
			clear func()
		}{
			{name: "producingFrame", set: func() { rt.framePhase = framePreCommit }, clear: func() { rt.framePhase = frameIdle }},
			{name: "building", set: func() { rt.building = true }, clear: func() { rt.building = false }},
			{name: "phasePrePublish", set: func() { rt.commitPhase = phasePrePublish }, clear: func() { rt.commitPhase = phaseIdle }},
		} {
			tc.set()
			rt.runInputSafeExit()
			tc.clear()
			if !rt.deferredInputFrame || len(rt.pendingInputs) != 1 || sw.frameRequests != reqsBefore || textVal != "" {
				t.Fatalf("runInputSafeExit fired early during %s: deferred=%v queue=%d reqs=%d->%d text=%q",
					tc.name, rt.deferredInputFrame, len(rt.pendingInputs), reqsBefore, sw.frameRequests, textVal)
			}
		}

		rt.runInputSafeExit()
		if rt.deferredInputFrame || len(rt.pendingInputs) != 0 || sw.frameRequests != reqsBefore+1 || textVal != "Q" {
			t.Fatalf("idle runInputSafeExit did not consume deferred work once: deferred=%v queue=%d reqs=%d->%d text=%q",
				rt.deferredInputFrame, len(rt.pendingInputs), reqsBefore, sw.frameRequests, textVal)
		}
	})

	t.Run("NonFitContentReopenDismissesSecondLayerBuiltDuringCloseFlush", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var tr *Tray
		var modalWin *Window
		popAOpen := true
		popBOpen := false
		popADismisses, popBDismisses, hoverLeaves := 0, 0, 0
		var bUnmountedBeforeClose bool

		var rt *windowRuntime
		panelView := newView(func(*Cx) Element {
			root := Div().ID("panel-root").Width(280).Height(220).Column().Child(
				Div().ID("hover-wrap").Width(200).Height(44).
					OnPointerLeave(func(cx *Cx) {
						hoverLeaves++
						popBOpen = true
						cx.Notify()
						if modalWin == nil {
							modalWin = cx.App().OpenWindow(WindowOptions{
								Title: "CloseBounceModal", Width: 180, Height: 100,
								Kind: WindowKindDialog, Modal: WindowModalityApplication,
							}, emptyView())
						}
					}).
					Child(Button("outer-btn", "Out").Width(120).Height(32).OnClick(func(*Cx) {
						bUnmountedBeforeClose = rt.presented != nil &&
							rt.presented.byID.get("panel-root/popA") == nil &&
							rt.presented.byID.get("panel-root/popB") == nil
						tr.ClosePanel()
						tr.OpenPanel()
					})),
			)
			if popAOpen {
				root.Child(Popover("popA").AnchorRect(Rect{X: 10, Y: 100, Width: 200, Height: 60}).
					OnDismiss(func(cx *Cx) {
						popAOpen = false
						popADismisses++
						cx.Notify()
					}).
					Content(Div().ID("a-body").Width(160).Height(36).Child(Text("A"))))
			}
			if popBOpen {
				root.Child(Popover("popB").AnchorRect(Rect{X: 16, Y: 110, Width: 200, Height: 60}).
					OnDismiss(func(*Cx) {
						popBOpen = false
						popBDismisses++
					}).
					Content(Div().ID("b-body").Width(160).Height(36).Child(Text("B"))))
			}
			return root
		})

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 280, Height: 220, FitContent: false, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt = tr.panel.rt
		rt.produceFrame(true)

		stage5DispatchClick(t, rt, "panel-root/hover-wrap/outer-btn")
		if modalWin == nil || !bUnmountedBeforeClose {
			t.Fatalf("precondition mismatch before close settlement: modal=%v bUnmounted=%v",
				modalWin != nil, bUnmountedBeforeClose)
		}
		if hoverLeaves != 1 || popADismisses != 1 || popBDismisses != 1 || popAOpen || popBOpen {
			t.Fatalf("second-layer popover built during close flush was not dismissed cleanly: leaves=%d aDis=%d bDis=%d aOpen=%v bOpen=%v",
				hoverLeaves, popADismisses, popBDismisses, popAOpen, popBOpen)
		}
		if tr.PanelOpen() || tr.panel.pendingClose != nil || rt.waiterGated() || rt.isBusyForAgent() {
			t.Fatalf("stale tray or busy gate survived modal close: open=%v pending=%+v gated=%v busy=%v",
				tr.PanelOpen(), tr.panel.pendingClose, rt.waiterGated(), rt.isBusyForAgent())
		}

		modalWin.Close()
		tr.OpenPanel()
		rt.produceFrame(true)
		if rt.presented == nil || rt.presented.byID.get("panel-root/popA") != nil || rt.presented.byID.get("panel-root/popB") != nil {
			t.Fatal("residual popover survived into panel reopen after second-layer close convergence")
		}
	})

	t.Run("FitContentSyncRefitResolvesAfterRevWaiter", func(t *testing.T) {
		// Case 1: open-state sync FitContent refit resolves afterRev, idle: true waiter upon completion.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			boxH := float32(160)
			workH := float32(900)
			label := "Initial"
			var tr *Tray

			panelView := newView(func(*Cx) Element {
				return Div().ID("panel-root").Width(240).Column().Child(
					Button("lbl", label).Height(boxH),
				)
			})

			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 240, FitContent: true, Root: panelView},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			fp := p.panels[0]
			fp.workAreaFn = func(*platform.TrayAnchor) (float32, float32, bool) {
				return 1200, workH, true
			}
			rt := tr.panel.rt
			rt.produceFrame(true)

			label = "Updated"
			boxH = 220
			workH = 500
			rt.invalidate(panelView)

			beforeRev := rt.semRev
			resolved := false
			resolvedRev := uint64(0)
			rt.addWaiter(&waiter{
				afterRev: beforeRev,
				idle:     true,
				done: func(rev uint64, timedOut bool) {
					resolved = !timedOut
					resolvedRev = rev
				},
			}, 0)
			if resolved {
				t.Fatal("waiter resolved unexpectedly before sync refit")
			}

			tr.OpenPanel()
			if !resolved || resolvedRev <= beforeRev || rt.semRev <= beforeRev || tr.panel.showPhase != trayShowIdle || rt.needsFrame {
				t.Fatalf("sync FitContent refit did not resolve afterRev waiter upon clearing showPhase: resolved=%v rev=%d->%d(waiter=%d) phase=%v needsFrame=%v",
					resolved, beforeRev, rt.semRev, resolvedRev, tr.panel.showPhase, rt.needsFrame)
			}
		}

		// Case 2: closed-state FitContent OpenPanel must NOT resolve afterRev, idle: true waiter
		// before ShowAtTray / OnOpenChange(true) completes; when OnOpenChange dirties, waiter resolves
		// only after the dirty frame settles, and when OnOpenChange is nil it resolves on OpenPanel return
		// with PanelOpen() == true && !rt.hidden.
		for _, withOnOpenChange := range []bool{true, false} {
			name := "closed_no_onOpenChange"
			if withOnOpenChange {
				name = "closed_with_onOpenChange"
			}
			t.Run(name, func(t *testing.T) {
				p := &frameSpyPlatform{}
				app := stage1NewApp(t, p)
				defer app.shutdown()

				boxH := float32(160)
				label := "One"
				var tr *Tray
				waiterResolved := false
				resolvedInOnOpen := true
				resolvedOpen, resolvedVisible := false, false
				onOpenFired := false

				panelView := newView(func(*Cx) Element {
					return Div().ID("panel-root").Width(240).Column().Child(
						Button("lbl", label).Height(boxH),
					)
				})
				opts := &TrayPanelOptions{Width: 240, FitContent: true, Root: panelView}
				if withOnOpenChange {
					opts.OnOpenChange = func(open bool) {
						if open && onOpenFired {
							resolvedInOnOpen = waiterResolved
						}
					}
				}
				tr, err := app.NewTray(TrayOptions{Icon: trayIcon(), Panel: opts})
				if err != nil {
					t.Fatal(err)
				}
				tr.OpenPanel()
				tr.ClosePanel()
				rt := tr.panel.rt

				label = "Two"
				boxH = 190
				rt.invalidate(panelView)
				onOpenFired = true
				beforeRev := rt.semRev
				rt.addWaiter(&waiter{
					afterRev: beforeRev,
					idle:     true,
					done: func(_ uint64, timedOut bool) {
						waiterResolved = !timedOut
						resolvedOpen = tr.PanelOpen()
						resolvedVisible = !rt.hidden
					},
				}, 0)

				tr.OpenPanel()
				if withOnOpenChange {
					if resolvedInOnOpen || waiterResolved {
						t.Fatalf("closed FitContent OpenPanel resolved waiter prematurely before OnOpenChange/dirty settle: inOnOpen=%v afterOpen=%v",
							resolvedInOnOpen, waiterResolved)
					}
					rt.produceFrame(true)
				}
				if !waiterResolved || !resolvedOpen || !resolvedVisible || !tr.PanelOpen() || rt.hidden {
					t.Fatalf("closed FitContent OpenPanel waiter wrong final state: resolved=%v resOpen=%v resVisible=%v open=%v hidden=%v",
						waiterResolved, resolvedOpen, resolvedVisible, tr.PanelOpen(), rt.hidden)
				}
			})
		}
	})

	t.Run("WheelStartModalBlinkBlocksLatchAndMove", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var rt *windowRuntime
		starts, moves := 0, 0
		blinkOnStart := true

		win := app.OpenWindow(WindowOptions{Title: "WheelModalBlink", Width: 280, Height: 220}, newView(func(*Cx) Element {
			return Div().ID("root").Width(280).Height(220).Child(
				Popover("pop").AnchorRect(Rect{X: 20, Y: 20, Width: 220, Height: 160}).
					Content(
						Div().ID("wheel-box").Width(200).Height(120).
							OnWheel(func(cx *Cx, e WheelEvent) bool {
								switch e.Phase {
								case WheelStart:
									starts++
									if blinkOnStart {
										blinkOnStart = false
										m := cx.App().OpenWindow(WindowOptions{
											Title: "WheelBlinkModal", Width: 160, Height: 90,
											Kind: WindowKindDialog, Modal: WindowModalityApplication,
										}, emptyView())
										m.Close()
									}
									return true
								case WheelMove:
									moves++
									return true
								}
								return false
							}),
					),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		boxPt := stage1ElementCenter(t, rt, "root/pop/wheel-box")
		ph := (*platformHandler)(rt)
		ph.Scroll(platform.ScrollEvent{X: boxPt.X, Y: boxPt.Y, DY: 24, Phase: platform.ScrollBegin})
		if blinkOnStart || starts != 1 || moves != 0 || rt.interact.wheelLatch[gestureScroll] != "" {
			t.Fatalf("WheelStart modal blink leaked wheelLatch or WheelMove: blinkLeft=%v starts=%d moves=%d latch=%q",
				blinkOnStart, starts, moves, rt.interact.wheelLatch[gestureScroll])
		}

		// Without modal blink, ScrollBegin establishes latch and dispatches WheelMove normally.
		ph.Scroll(platform.ScrollEvent{X: boxPt.X, Y: boxPt.Y, DY: 24, Phase: platform.ScrollBegin})
		if starts != 2 || moves != 1 || rt.interact.wheelLatch[gestureScroll] != "root/pop/wheel-box" {
			t.Fatalf("normal ScrollBegin failed to latch or dispatch WheelMove: starts=%d moves=%d latch=%q",
				starts, moves, rt.interact.wheelLatch[gestureScroll])
		}
	})
}

type stage5LockingPostSpyPlatform struct {
	frameSpyPlatform
	mu     sync.Mutex
	posted []func()
}

func (p *stage5LockingPostSpyPlatform) Post(fn func()) {
	p.mu.Lock()
	p.posted = append(p.posted, fn)
	p.mu.Unlock()
}

func TestFrameStabilityTrayTransitionAndIMEClosure(t *testing.T) {
	t.Run("ClosePanelAndModalSettleGateWaitersAcrossCallbacks", func(t *testing.T) {
		p := &stage5LockingPostSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var tr *Tray
		var panelRT *windowRuntime
		startTask := false
		taskRelease := make(chan struct{})
		defer close(taskRelease)
		popOpen := true
		prePlainRes, cbPlainRes, stableRes, idleTaskRes, genRes := false, false, false, false, false
		wokeInCb := false
		cbCount := 0
		leaves := 0
		dismisses := 0
		armCbChecks := false

		onTransitionCb := func(cx *Cx) {
			if !armCbChecks {
				return
			}
			if cbCount == 0 {
				panelRT.addWaiter(&waiter{afterRev: 0, idle: false, done: func(uint64, bool) { cbPlainRes = true }}, 0)
			}
			cbCount++
			cx.CancelTask("bg")
			cx.w.setFocus("panel-root/btn", false)
			if prePlainRes || cbPlainRes || stableRes || idleTaskRes || genRes {
				wokeInCb = true
			}
		}

		panelView := newView(func(cx *Cx) Element {
			if startTask {
				startTask = false
				cx.Task("bg", func(ctx context.Context) func(*Cx) {
					select {
					case <-ctx.Done():
					case <-taskRelease:
					}
					return nil
				})
			}
			root := Div().ID("panel-root").Width(280).Height(220).Column().Child(
				Div().ID("hov").Width(160).Height(40).
					OnPointerLeave(func(cx *Cx) {
						leaves++
						onTransitionCb(cx)
					}),
				Button("btn", "B").Width(120).Height(32),
				TextField("tf", "").Width(180).Height(32),
			)
			if popOpen {
				root.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 120, Width: 140, Height: 40}).
					OnDismiss(func(cx *Cx) {
						popOpen = false
						dismisses++
						onTransitionCb(cx)
					}).
					Content(Div().ID("pbody").Width(100).Height(30).Child(Text("P"))))
			}
			return root
		})

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 280, Height: 220, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}

		installWaiters := func(withPrePlain bool, revTarget uint64, genTarget uint64) {
			prePlainRes, cbPlainRes, stableRes, idleTaskRes, genRes = false, false, false, false, false
			wokeInCb, cbCount = false, 0
			if withPrePlain {
				panelRT.addWaiter(&waiter{afterRev: 0, idle: false, done: func(uint64, bool) { prePlainRes = true }}, 0)
			}
			panelRT.addWaiter(&waiter{afterRev: 0, idle: true, done: func(uint64, bool) { stableRes = true }}, 0)
			panelRT.addWaiter(&waiter{afterRev: 0, idle: true, tasks: true, done: func(uint64, bool) { idleTaskRes = true }}, 0)
			panelRT.addWaiter(&waiter{afterRev: revTarget, idle: true, afterGen: genTarget, done: func(uint64, bool) { genRes = true }}, 0)
		}

		// Part 1: independent ClosePanel() gates waiters across OnPointerLeave / OnDismiss even when
		// callbacks trigger CancelTask + setFocus + addWaiter(plain).
		tr.OpenPanel()
		panelRT = tr.panel.rt
		startTask = true
		panelRT.invalidate(panelView)
		panelRT.produceFrame(true)
		hovPt := stage1ElementCenter(t, panelRT, "panel-root/hov")
		(*platformHandler)(panelRT).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: hovPt.X, Y: hovPt.Y})

		gen0 := panelRT.presented.gen
		panelRT.needsFrame = true
		// Idle ClosePanel flushes once when needsFrame=true (popOpen->false bumps semRev once), so
		// waiting on afterRev = semRev+1 stays unsatisfied until reopen renders a semantic change.
		installWaiters(false, panelRT.semRev+1, gen0+2)
		if stableRes || idleTaskRes || genRes {
			t.Fatalf("installWaiters resolved before ClosePanel: stable=%v idle=%v gen=%v", stableRes, idleTaskRes, genRes)
		}
		armCbChecks = true
		tr.ClosePanel()
		armCbChecks = false
		if leaves != 1 || dismisses != 1 || cbCount != 2 || wokeInCb {
			t.Fatalf("callbacks inside ClosePanel woke waiters prematurely: leaves=%d dis=%d cbs=%d wokeInCb=%v",
				leaves, dismisses, cbCount, wokeInCb)
		}
		if !cbPlainRes || !stableRes || !idleTaskRes || genRes {
			t.Fatalf("ClosePanel exit waiter states wrong: cbPlain=%v stable=%v idleTask=%v gen=%v",
				cbPlainRes, stableRes, idleTaskRes, genRes)
		}
		popOpen = true
		tr.OpenPanel()
		panelRT.invalidate(panelView)
		panelRT.produceFrame(true)
		if !genRes {
			t.Fatalf("afterGen+afterRev waiter did not resolve after reopen build: genRes=%v gen=%d target=%d",
				genRes, panelRT.presented.gen, gen0+2)
		}

		// Part 2: settlePendingCloseForModal() via OpenPanel() under activeAppModal gates waiters inside
		// drainPendingTrayCloses callbacks too.
		popOpen = true
		startTask = true
		panelRT.invalidate(panelView)
		panelRT.produceFrame(true)
		(*platformHandler)(panelRT).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: hovPt.X, Y: hovPt.Y})

		scope := panelRT.enterInputDispatch(false)
		panelRT.lockInputAfterFlush()
		tr.ClosePanel()
		panelRT.inputHitLocked = scope.prevLocked
		if panelRT.inputDispatchDepth >= scope.entryDepth {
			panelRT.inputDispatchDepth = scope.entryDepth - 1
		}
		panelRT.deferredInputFrame = false

		modalWin := app.OpenWindow(WindowOptions{
			Title: "ModalSettle", Width: 160, Height: 90,
			Kind: WindowKindDialog, Modal: WindowModalityApplication,
		}, emptyView())
		genBeforeModal := panelRT.presented.gen
		installWaiters(true, panelRT.semRev+1, genBeforeModal+2)
		if prePlainRes || stableRes || idleTaskRes || genRes {
			t.Fatalf("installWaiters resolved prematurely while pendingClose gated: [%v %v %v %v]",
				prePlainRes, stableRes, idleTaskRes, genRes)
		}
		armCbChecks = true
		tr.OpenPanel()
		armCbChecks = false
		if cbCount != 2 || wokeInCb {
			t.Fatalf("callbacks inside settlePendingCloseForModal woke waiters prematurely: cbs=%d wokeInCb=%v",
				cbCount, wokeInCb)
		}
		if !prePlainRes || !cbPlainRes || !stableRes || !idleTaskRes || genRes {
			t.Fatalf("settlePendingCloseForModal exit waiter states wrong: prePlain=%v cbPlain=%v stable=%v idleTask=%v gen=%v",
				prePlainRes, cbPlainRes, stableRes, idleTaskRes, genRes)
		}
		modalWin.Close()
		popOpen = true
		tr.OpenPanel()
		panelRT.invalidate(panelView)
		panelRT.produceFrame(true)
		if !genRes {
			t.Fatalf("afterGen+afterRev waiter did not resolve after modal reopen: genRes=%v", genRes)
		}
	})

	t.Run("BusyClickDerivedChangeBeforeAndAfterClosePanelAvoidsMidCallbackStabilize", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var valA, valB Value[int]
		var obs [][2]int
		d := Derive(func(at ReadContext) int {
			a, b := valA.Get(at), valB.Get(at)
			obs = append(obs, [2]int{a, b})
			return a + b
		})

		var tr *Tray
		panelView := newView(func(cx *Cx) Element {
			return Div().ID("panel-root").Width(240).Height(160).Column().Child(
				Text(fmt.Sprintf("%d", d.Get(cx))).ID("sum"),
				Button("btn", "Go").Width(120).Height(32).OnClick(func(*Cx) {
					valA.Set(1)
					tr.ClosePanel()
					valB.Set(2)
				}),
			)
		})
		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 240, Height: 160, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		obs = nil
		stage5DispatchClick(t, rt, "panel-root/btn")
		for _, pair := range obs {
			if pair == [2]int{1, 0} {
				t.Fatalf("derived observed intermediate [1, 0] mid-callback during ClosePanel: obs=%v", obs)
			}
		}
		if tr.PanelOpen() || app.values.hasPendingDerived() || d.Get(rt.nodeContext(rt.presented.root)) != 3 {
			t.Fatalf("expected closed frozen panel with converged derived=3: open=%v pending=%v obs=%v",
				tr.PanelOpen(), app.values.hasPendingDerived(), obs)
		}
	})

	t.Run("SetPanelNilAndProgrammaticWindowCloseGateWaiters", func(t *testing.T) {
		// Subcase 1: SetPanel(nil) destroys open panel cleanly without hanging waiters.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			var tr *Tray
			woke := false
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 220, Height: 140, Root: emptyView()},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			rt := tr.panel.rt
			rt.produceFrame(true)
			rt.addWaiter(&waiter{afterRev: rt.semRev, idle: true, done: func(uint64, bool) { woke = true }}, 0)
			if err := tr.SetPanel(nil); err != nil {
				t.Fatal(err)
			}
			if !woke || !rt.closed {
				t.Fatalf("SetPanel(nil) did not close runtime and resolve waiters: woke=%v closed=%v", woke, rt.closed)
			}
		}

		// Subcase 2: programmatic Window.Close() sets parent.closing=true before closing children;
		// child OnClosed calling parent.resolveWaiters() must stay gated until parent.closed becomes true.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			parent := app.OpenWindow(WindowOptions{Title: "Parent", Width: 260, Height: 180}, emptyView())
			parent.rt.produceFrame(true)

			parentWoke := false
			wokeInChildClosed := true
			wokeAfterResolveInChild := true
			parentClosingInChild := false
			parentClosedInChild := true

			app.OpenWindow(WindowOptions{
				Title:  "Child",
				Width:  160,
				Height: 100,
				Parent: parent,
				OnClosed: func() {
					parentClosingInChild = parent.rt.closing
					parentClosedInChild = parent.rt.closed
					parent.rt.addWaiter(&waiter{afterRev: 0, idle: false, done: func(uint64, bool) { parentWoke = true }}, 0)
					wokeInChildClosed = parentWoke
					parent.rt.resolveWaiters()
					wokeAfterResolveInChild = parentWoke
				},
			}, emptyView())

			parent.Close()
			if !parentClosingInChild || parentClosedInChild || wokeInChildClosed || wokeAfterResolveInChild || !parentWoke || !parent.rt.closed {
				t.Fatalf("programmatic Window.Close waiter gating mismatch: closingInChild=%v closedInChild=%v wokeInChild=%v afterResolve=%v finalWoke=%v closed=%v",
					parentClosingInChild, parentClosedInChild, wokeInChildClosed, wokeAfterResolveInChild, parentWoke, parent.rt.closed)
			}
		}
	})

	t.Run("FitContentOpenMoveResizeAndOnOpenChangeNoPrematureWake", func(t *testing.T) {
		for _, fit := range []bool{true, false} {
			name := "non_fit"
			if fit {
				name = "fit_content"
			}
			t.Run(name, func(t *testing.T) {
				p := &frameSpyPlatform{}
				app := stage1NewApp(t, p)
				defer app.shutdown()

				boxH := float32(160)
				var tr *Tray
				var rt *windowRuntime
				plainRes, stableRes, idleRes, genRes := false, false, false, false
				inShowRes, inOnOpenRes := [4]bool{true, true, true, true}, [4]bool{true, true, true, true}
				armed := false

				panelView := newView(func(*Cx) Element {
					return Div().ID("panel-root").Width(240).Column().Child(
						Button("b", "Btn").Height(boxH),
					)
				})
				tr, err := app.NewTray(TrayOptions{
					Icon: trayIcon(),
					Panel: &TrayPanelOptions{
						Width:      240,
						Height:     180,
						FitContent: fit,
						Root:       panelView,
						OnOpenChange: func(open bool) {
							if open && armed {
								inOnOpenRes = [4]bool{plainRes, stableRes, idleRes, genRes}
								rt.resolveWaiters()
							}
						},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				tr.OpenPanel()
				rt = tr.panel.rt
				rt.produceFrame(true)
				tr.ClosePanel()
				fp := p.panels[0]
				boxH = 200
				rt.invalidate(panelView)
				genBefore := rt.presented.gen
				fp.onShow = func(*platform.TrayAnchor) {
					if armed {
						rt.addWaiter(&waiter{afterRev: 0, idle: false, done: func(uint64, bool) { plainRes = true }}, 0)
						rt.addWaiter(&waiter{afterRev: 0, idle: true, done: func(uint64, bool) { stableRes = true }}, 0)
						rt.addWaiter(&waiter{afterRev: 0, idle: true, tasks: true, done: func(uint64, bool) { idleRes = true }}, 0)
						rt.addWaiter(&waiter{afterRev: 0, idle: true, afterGen: genBefore + 2, done: func(uint64, bool) { genRes = true }}, 0)
						fp.handler.Moved()
						fp.handler.Resized(240, boxH, 1)
						inShowRes = [4]bool{plainRes, stableRes, idleRes, genRes}
						rt.resolveWaiters()
					}
				}

				armed = true
				tr.OpenPanel()
				armed = false
				if inShowRes != [4]bool{} || inOnOpenRes != [4]bool{} {
					t.Fatalf("%s woke waiters inside ShowAtTray or OnOpenChange(true): show=%v onOpen=%v",
						name, inShowRes, inOnOpenRes)
				}
				rt.produceFrame(true)
				if !plainRes || !stableRes || !idleRes || !genRes {
					t.Fatalf("%s waiters failed to settle after open+frame: plain=%v stable=%v idle=%v gen=%v",
						name, plainRes, stableRes, idleRes, genRes)
				}

				// Clean reopen (!needsFrame before OpenPanel): ShowAtTray + OnOpenChange(true) must gate
				// even plain/stable/idle mid-transition; OpenPanel exit wakes plain immediately (while
				// OnOpenChange(true)'s trailing invalidateRoots marks needsFrame until produceFrame).
				tr.ClosePanel()
				plainRes, stableRes, idleRes, genRes = false, false, false, false
				inShowRes, inOnOpenRes = [4]bool{true, true, true, true}, [4]bool{true, true, true, true}
				fp.onShow = func(*platform.TrayAnchor) {
					if armed {
						rt.addWaiter(&waiter{afterRev: 0, idle: false, done: func(uint64, bool) { plainRes = true }}, 0)
						rt.addWaiter(&waiter{afterRev: 0, idle: true, done: func(uint64, bool) { stableRes = true }}, 0)
						rt.addWaiter(&waiter{afterRev: 0, idle: true, tasks: true, done: func(uint64, bool) { idleRes = true }}, 0)
						rt.resolveWaiters()
						inShowRes = [4]bool{plainRes, stableRes, idleRes, false}
					}
				}
				armed = true
				tr.OpenPanel()
				armed = false
				if inShowRes != [4]bool{} || inOnOpenRes != [4]bool{} {
					t.Fatalf("%s clean reopen woke waiters mid-transition: show=%v onOpen=%v", name, inShowRes, inOnOpenRes)
				}
				if !plainRes {
					t.Fatalf("%s clean reopen failed to wake plain waiter upon OpenPanel exit", name)
				}
				rt.produceFrame(true)
				if !stableRes || !idleRes {
					t.Fatalf("%s clean reopen failed to wake waiters after frame: stable=%v idle=%v",
						name, stableRes, idleRes)
				}
			})
		}
	})

	t.Run("OnOpenChangeTrueClosePanelNoReopenTextInputOnceAndDerivedConverged", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var valX Value[int]
		valX.Set(10)
		dX := Derive(func(at ReadContext) int { return valX.Get(at) * 2 })

		var tr *Tray
		textVal := ""
		armCloseInOpen := false
		closedInOpenOnce := false
		waiterDone := false
		panelView := newView(func(cx *Cx) Element {
			return Div().ID("panel-root").Width(240).Column().Child(
				Text(fmt.Sprintf("%d", dX.Get(cx))).ID("dx"),
				TextField("tf", textVal).Width(180).Height(32),
			)
		})

		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      240,
				FitContent: true,
				Root:       panelView,
				OnOpenChange: func(open bool) {
					if open && armCloseInOpen {
						armCloseInOpen = false
						closedInOpenOnce = true
						rt := tr.panel.rt
						rt.addWaiter(&waiter{afterRev: 0, idle: true, done: func(_ uint64, timedOut bool) {
							waiterDone = !timedOut
						}}, 0)
						tr.ClosePanel()
					} else if !open && closedInOpenOnce {
						valX.Set(21)
					}
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.setFocus("panel-root/tf", false)
		rt.produceFrame(true)
		tr.ClosePanel()
		fp.textInputs = nil

		armCloseInOpen = true
		tr.OpenPanel()
		if armCloseInOpen || !closedInOpenOnce || tr.PanelOpen() || !waiterDone {
			t.Fatalf("OnOpenChange(true) synchronous ClosePanel wrong state: arm=%v once=%v open=%v waiter=%v",
				armCloseInOpen, closedInOpenOnce, tr.PanelOpen(), waiterDone)
		}
		activeSyncs := 0
		for _, ti := range fp.textInputs {
			if ti != nil {
				activeSyncs++
			}
		}
		if activeSyncs > 1 || rt.lastTextInput.active || (len(fp.textInputs) > 0 && fp.textInputs[len(fp.textInputs)-1] != nil) {
			t.Fatalf("unexpected TextInput sync jitter while OnOpenChange closed tray: activeSyncs=%d lastActive=%v inputs=%+v",
				activeSyncs, rt.lastTextInput.active, fp.textInputs)
		}
		if app.values.hasPendingDerived() {
			t.Fatal("OnOpenChange(false) global Derived mutation remained unsettled with zero main windows")
		}

		tr.OpenPanel()
		rt.produceFrame(true)
		if !tr.PanelOpen() || rt.presented.byID.get("panel-root/dx").text != "42" {
			t.Fatalf("reopen did not render updated Derived=42: open=%v dx=%q",
				tr.PanelOpen(), rt.presented.byID.get("panel-root/dx").text)
		}
	})

	t.Run("PrepareFitBeforeShowAndOnOpenChangePanicPreservePanicAndPostWaiterOnce", func(t *testing.T) {
		// Case A: postCommitScroll panic in PrepareFitBeforeShow preserves panic; posts waiter once only when waiters exist.
		for _, withWaiter := range []bool{true, false} {
			p := &postSpyPlatform{}
			app := stage1NewApp(t, p)

			boxH := float32(100)
			rowCount := 10
			panicOnScroll := false
			var tr *Tray
			woke := false
			panelView := newView(func(*Cx) Element {
				list := Div().ID("sc").Width(200).Height(60).Column().OverflowYScroll().
					OnScroll(func(*Cx, ScrollInfo) {
						if panicOnScroll {
							panicOnScroll = false
							if withWaiter {
								tr.panel.rt.addWaiter(&waiter{afterRev: 0, idle: true, done: func(uint64, bool) { woke = true }}, 0)
							}
							panic("fit-panic")
						}
					})
				for i := range rowCount {
					list.Child(Div().ID("row-" + string(rune('a'+i))).Height(30).Shrink(0))
				}
				return Div().ID("panel-root").Width(240).Column().Child(
					Div().ID("box").Height(boxH),
					list,
				)
			})
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 240, FitContent: true, Root: panelView},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			rt := tr.panel.rt
			rt.produceFrame(true)
			scPt := stage1ElementCenter(t, rt, "panel-root/sc")
			(*platformHandler)(rt).Scroll(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 120})
			rt.produceFrame(true)
			tr.ClosePanel()

			boxH = 150
			rowCount = 1
			rt.invalidate(panelView)
			panicOnScroll = true
			p.posted = nil

			var caught any
			func() {
				defer func() { caught = recover() }()
				tr.OpenPanel()
			}()
			if caught != "fit-panic" || tr.panel.showPhase != trayShowIdle {
				t.Fatalf("withWaiter=%v wrong panic unwind: caught=%v phase=%v", withWaiter, caught, tr.panel.showPhase)
			}
			if withWaiter {
				if len(p.posted) != 1 || woke {
					t.Fatalf("expected 1 posted waiter check after panic: posted=%d woke=%v", len(p.posted), woke)
				}
				p.posted[0]()
				if !woke {
					t.Fatal("posted waiter check failed to wake waiter after PrepareFitBeforeShow panic")
				}
			} else if len(p.posted) != 0 {
				t.Fatalf("posted unexpected waiter check with zero waiters: %d", len(p.posted))
			}
			app.shutdown()
		}

		// Case B: OnOpenChange(true) calls ClosePanel(); panic("open-change-boom") with postSpyPlatform.
		for _, withWaiter := range []bool{true, false} {
			p := &postSpyPlatform{}
			app := stage1NewApp(t, p)

			var tr *Tray
			woke := false
			armPanic := false
			tr, err := app.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Width: 240,
					Root:  emptyView(),
					OnOpenChange: func(open bool) {
						if open && armPanic {
							armPanic = false
							if withWaiter {
								tr.panel.rt.addWaiter(&waiter{afterRev: 0, idle: true, done: func(uint64, bool) { woke = true }}, 0)
							}
							tr.ClosePanel()
							panic("open-change-boom")
						}
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			tr.ClosePanel()

			armPanic = true
			p.posted = nil

			var caught any
			func() {
				defer func() { caught = recover() }()
				tr.OpenPanel()
			}()
			if caught != "open-change-boom" || tr.PanelOpen() || tr.panel.pendingClose != nil {
				t.Fatalf("withWaiter=%v OnOpenChange close+panic leaked state: caught=%v open=%v pending=%+v",
					withWaiter, caught, tr.PanelOpen(), tr.panel.pendingClose)
			}
			if withWaiter {
				if len(p.posted) == 0 || len(p.posted) > 2 || woke {
					t.Fatalf("expected 1..2 bounded posted waiter checks after OnOpenChange panic: posted=%d woke=%v", len(p.posted), woke)
				}
				for _, fn := range p.posted {
					fn()
				}
				if !woke {
					t.Fatal("posted check failed to wake waiter after OnOpenChange close+panic")
				}
			} else if len(p.posted) != 0 {
				t.Fatalf("posted unexpected waiter check with zero waiters: %d", len(p.posted))
			}
			app.shutdown()
		}
	})

	t.Run("IdleClosePanelOuterCallbackPanicPostsWaiterCheck", func(t *testing.T) {
		p := &postSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 240, Height: 160, Root: emptyView()},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		woke := false
		var caught any
		func() {
			defer func() { caught = recover() }()
			scope := rt.enterInputDispatch(true)
			defer rt.abortInputDispatch(scope)
			rt.addWaiter(&waiter{afterRev: 0, idle: true, done: func(uint64, bool) { woke = true }}, 0)
			p.posted = nil
			tr.ClosePanel()
			panic("outer-boom")
		}()
		if caught != "outer-boom" || woke || len(p.posted) != 1 {
			t.Fatalf("outer panic after ClosePanel wrong post state: caught=%v woke=%v posted=%d",
				caught, woke, len(p.posted))
		}
		p.posted[0]()
		if !woke {
			t.Fatal("posted waiter check failed to wake waiter after outer callback panic")
		}
	})

	t.Run("OnNextFrameCloseTraySkipsFrameBodyAndFrozenAgentSyncDerivedBlocksWaiter", func(t *testing.T) {
		// Part 1: OnNextFrame closing tray panel skips frameBody without producing a hidden frame.
		{
			p := &postSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			var hdl *Handle
			var tr *Tray
			panelView := newView(func(cx *Cx) Element {
				hdl = cx.Handle()
				return Div().ID("panel-root").Width(240).Height(160)
			})
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 240, Height: 160, Root: panelView},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			rt := tr.panel.rt
			fp := p.panels[0]
			rt.produceFrame(true)

			rendersBefore := rt.renders
			hdl.OnNextFrame(func(time.Time) {
				tr.ClosePanel()
			})
			rt.flushFrameCallbacks()
			reqsBefore := fp.requests
			fp.handler.Frame(platform.FrameInfo{})
			if tr.PanelOpen() || rt.renders != rendersBefore || tr.panel.pendingClose != nil || fp.requests != reqsBefore {
				t.Fatalf("OnNextFrame close did not skip hidden frameBody cleanly: open=%v renders=%d->%d pending=%+v reqs=%d->%d",
					tr.PanelOpen(), rendersBefore, rt.renders, tr.panel.pendingClose, reqsBefore, fp.requests)
			}
		}

		// Part 2: frozen tray sync produceFrame converging Derived keeps stable() false while producingFrame==true.
		{
			p := &postSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			var valA Value[int]
			d := Derive(func(at ReadContext) int { return valA.Get(at) * 3 })
			var rt *windowRuntime
			stableDuringProduce := true
			woke := false
			wokeDuringBuild := true

			panelView := newView(func(cx *Cx) Element {
				if rt != nil && rt.inProduceFrame() && rt.frozenTrayPanel() {
					stableDuringProduce = rt.stable()
					rt.resolveWaiters()
					wokeDuringBuild = woke
				}
				return Div().ID("panel-root").Width(240).Height(160).Child(
					Text(fmt.Sprintf("%d", d.Get(cx))).ID("v"),
				)
			})
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 240, Height: 160, Root: panelView},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			rt = tr.panel.rt
			rt.produceFrame(true)
			tr.ClosePanel()

			valA.Set(5)
			rt.invalidate(panelView)
			rt.addWaiter(&waiter{afterRev: rt.semRev, idle: true, done: func(uint64, bool) { woke = true }}, 0)
			if woke {
				t.Fatal("afterRev waiter resolved before frozen produceFrame")
			}
			rt.framePhase = framePreCommit
			stableNonBuild := rt.stable()
			wokeNonBuild := false
			rt.addWaiter(&waiter{afterRev: 0, idle: true, done: func(uint64, bool) { wokeNonBuild = true }}, 0)
			rt.resolveWaiters()
			rt.framePhase = frameIdle
			if stableNonBuild || wokeNonBuild {
				t.Fatalf("producingFrame=true && !building leaked stable/waiter: stable=%v woke=%v", stableNonBuild, wokeNonBuild)
			}
			rt.produceFrame(true)
			if stableDuringProduce || !woke || wokeDuringBuild || !wokeNonBuild || !rt.stable() || rt.presented.byID.get("panel-root/v").text != "15" {
				t.Fatalf("frozen produceFrame Derived convergence wrong stable/waiter state: stableMid=%v woke=%v wokeMid=%v nonBuildWoke=%v finalStable=%v text=%q",
					stableDuringProduce, woke, wokeDuringBuild, wokeNonBuild, rt.stable(), rt.presented.byID.get("panel-root/v").text)
			}
		}
	})

	t.Run("SetFocusIDAndIdleFocusClearIMEPending", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		pendingInBlur := true
		var rt *windowRuntime
		var n2 *node
		win := app.OpenWindow(WindowOptions{Title: "FocusIMEClear", Width: 280, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(280).Height(160).Column().Child(
				withTextBlur(TextField("tf1", ""), func(*Cx) bool {
					pendingInBlur = rt.imeCommitPending
					return false
				}),
				TextField("tf2", "").Width(180).Height(32),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)
		n2 = rt.presented.byID.get("root/tf2")
		ph := (*platformHandler)(rt)

		// Same-ID setFocusID preserves imeCommitPending; different-ID clears it even when !composing.
		rt.setFocus("root/tf1", false)
		ph.Preedit("py", 2)
		ph.Preedit("", 0)
		rt.setFocusID("root/tf1")
		if !rt.imeCommitPending {
			t.Fatal("same-ID setFocusID cleared imeCommitPending")
		}
		rt.setFocusID("root/tf2")
		if rt.imeCommitPending {
			t.Fatal("different-ID setFocusID left stale imeCommitPending")
		}

		// Idle setFocus clears imeCommitPending before entering phaseInternal / OnBlur.
		rt.setFocus("root/tf1", false)
		ph.Preedit("py", 2)
		ph.Preedit("", 0)
		pendingInBlur = true
		rt.setFocus("root/tf2", false)
		if pendingInBlur || rt.imeCommitPending {
			t.Fatalf("idle setFocus leaked imeCommitPending into blur: inBlur=%v final=%v", pendingInBlur, rt.imeCommitPending)
		}

		// Idle focusSemantic clears imeCommitPending before entering phaseInternal / OnBlur.
		rt.setFocus("root/tf1", false)
		ph.Preedit("py", 2)
		ph.Preedit("", 0)
		pendingInBlur = true
		if err := rt.focusSemantic(n2); err != nil {
			t.Fatal(err)
		}
		if pendingInBlur || rt.imeCommitPending {
			t.Fatalf("idle focusSemantic leaked imeCommitPending into blur: inBlur=%v final=%v", pendingInBlur, rt.imeCommitPending)
		}
	})

	t.Run("WebViewFocusOutMoveFocusToOnDismissClearsIMEPending", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		pendingInDismiss := true
		inTxInDismiss := true
		queuedLenInDismiss := -1
		wvCommitInDismiss := -1
		dismissed := false
		tfText := ""
		popOpen := false
		var h *Headless

		v := newView(func(*Cx) Element {
			hostBox := Div().ID("popHost").Width(10).Height(10)
			if popOpen {
				hostBox.Child(Anchored(Div().ID("pb").Width(80).Height(30).Child(Text("P"))).
					Position(10, 10).
					OnDismiss(func(*Cx) {
						popOpen = false
						dismissed = true
						pendingInDismiss = h.w.imeCommitPending
						inTxInDismiss = h.w.inNativeIMETransaction()
						beforeCommits := 0
						for _, ev := range cw.imes {
							if ev.id == "root/wv" && ev.ev.Kind == platform.HostIMECommit {
								beforeCommits++
							}
						}
						(*platformHandler)(h.w).Text("x")
						queuedLenInDismiss = len(h.w.pendingInputs)
						afterCommits := 0
						for _, ev := range cw.imes {
							if ev.id == "root/wv" && ev.ev.Kind == platform.HostIMECommit {
								afterCommits++
							}
						}
						wvCommitInDismiss = afterCommits - beforeCommits
					}))
			}
			return Div().ID("root").Width(320).Height(220).Column().Child(
				WebView("wv").Width(240).Height(80),
				TextField("tf", tfText).Width(200).Height(32).OnChange(func(_ *Cx, v string) {
					tfText = v
				}),
				hostBox,
			)
		})
		h = NewHeadless(v, HeadlessOptions{Width: 320, Height: 220, compositedHost: cw})
		defer h.Close()

		h.Focus("root/wv")
		h.Settle()
		h.do(func() { popOpen = true })
		h.nextFrame()
		var gotPending bool
		countWVCommits := func() int {
			n := 0
			for _, ev := range cw.imes {
				if ev.id == "root/wv" && ev.ev.Kind == platform.HostIMECommit {
					n++
				}
			}
			return n
		}
		var commitsBeforeFocusOut, commitsAfterFocusOut int
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Preedit("py", 2)
			ph.Preedit("", 0)
			gotPending = h.w.imeCommitPending
			if !gotPending {
				return
			}
			commitsBeforeFocusOut = countWVCommits()
			h.w.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventFocusOut, Delta: 1})
		})
		if !gotPending {
			t.Fatal("expected imeCommitPending true after WebView empty Preedit")
		}
		h.Settle()
		h.do(func() { commitsAfterFocusOut = countWVCommits() })
		if !dismissed || popOpen || pendingInDismiss || inTxInDismiss || queuedLenInDismiss != 1 || wvCommitInDismiss != 0 || h.w.imeCommitPending || h.Focused() != "root/tf" || tfText != "x" || commitsAfterFocusOut != commitsBeforeFocusOut {
			t.Fatalf("WebViewEventFocusOut -> moveFocusTo -> OnDismiss leaked or misrouted imeCommitPending: dismissed=%v popOpen=%v inDismiss=%v inTx=%v queuedInDis=%d commitInDis=%d finalPending=%v focusFinal=%q tfText=%q commits=%d->%d",
				dismissed, popOpen, pendingInDismiss, inTxInDismiss, queuedLenInDismiss, wvCommitInDismiss, h.w.imeCommitPending, h.Focused(), tfText, commitsBeforeFocusOut, commitsAfterFocusOut)
		}
		noErrors(t, h)
	})

	t.Run("BusyDeactivateClearsIMEPendingBeforeOnActiveChange", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		pendingInActive := true
		gotPendingBeforeDeact := false
		firedOnce := false
		var rt *windowRuntime
		win := app.OpenWindow(WindowOptions{
			Title:  "BusyDeactivate",
			Width:  260,
			Height: 160,
			OnActiveChange: func(cx *Cx) {
				if !cx.Window().Active() {
					pendingInActive = rt.imeCommitPending
				}
			},
		}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(160).Column().Child(
				TextField("tf", "").Width(180).Height(32),
				Div().ID("trig").Width(120).Height(32).OnPointerMove(func(*Cx, PointerEvent) {
					if firedOnce {
						return
					}
					firedOnce = true
					ph := (*platformHandler)(rt)
					ph.Preedit("py", 2)
					ph.Preedit("", 0)
					gotPendingBeforeDeact = rt.imeCommitPending
					ph.FocusChanged(false)
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)
		rt.setActive(true)
		rt.setFocus("root/tf", false)

		trigPt := stage1ElementCenter(t, rt, "root/trig")
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: trigPt.X, Y: trigPt.Y})
		if !firedOnce || !gotPendingBeforeDeact || rt.focus != "root/tf" || pendingInActive || rt.imeCommitPending {
			t.Fatalf("busy FocusChanged(false) leaked imeCommitPending before OnActiveChange: fired=%v prePending=%v focus=%q inActive=%v final=%v",
				firedOnce, gotPendingBeforeDeact, rt.focus, pendingInActive, rt.imeCommitPending)
		}
	})

	t.Run("DrainPendingInputsTurnBudgetExhaustionClearsIMEPending", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var rt *windowRuntime
		var boxPt Point
		armPreeditOnLast := false
		moves := 0
		win := app.OpenWindow(WindowOptions{Title: "TurnBudgetIME", Width: 260, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(160).Column().Child(
				TextField("tf", "").Width(180).Height(32),
				Div().ID("box").Width(180).Height(60).OnPointerMove(func(*Cx, PointerEvent) {
					moves++
					if moves == maxPendingInputsPerTurn && armPreeditOnLast {
						armPreeditOnLast = false
						// New platform Preedit calls arriving during safe-exit replay defer into
						// the FIFO queue instead of running inline; set imeCommitPending directly
						// to exercise turn-budget clearing when the turn stops before item 65.
						rt.imeCommitPending = true
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)
		rt.setFocus("root/tf", false)
		boxPt = stage1ElementCenter(t, rt, "root/box")

		// Pre-set pendingInputContinueQueued=true so re-hitting maxPendingInputsPerTurn yields without re-posting,
		// and verify imeCommitPending set on item 64 is still cleared.
		rt.pendingInputContinueQueued = true
		rt.deferredInputFrame = true
		for range maxPendingInputsPerTurn + 1 {
			rt.pendingInputs = append(rt.pendingInputs, pendingInput{
				kind:    pendingInputPointer,
				hideGen: rt.hideGeneration,
				pointer: platform.PointerEvent{Phase: platform.PointerMove, X: boxPt.X, Y: boxPt.Y},
			})
		}
		armPreeditOnLast = true
		rt.runInputSafeExit()
		if len(rt.pendingInputs) != 1 || rt.imeCommitPending || armPreeditOnLast {
			t.Fatalf("turn budget exhaustion leaked imeCommitPending: rem=%d pending=%v armLeft=%v",
				len(rt.pendingInputs), rt.imeCommitPending, armPreeditOnLast)
		}
	})

	t.Run("HiddenOrFrozenTrayPreeditDoesNotCreateIMEPending", func(t *testing.T) {
		// Subcase A: hidden Window.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			win := app.OpenWindow(WindowOptions{Title: "HiddenPreedit", Width: 260, Height: 160}, newView(func(*Cx) Element {
				return Div().ID("root").Width(260).Height(160).Child(TextField("tf", "").Width(180).Height(32))
			}))
			defer win.Close()
			rt := win.rt
			rt.produceFrame(true)
			rt.setFocus("root/tf", false)
			win.Hide()
			ph := (*platformHandler)(rt)
			ph.Preedit("拼", 3)
			ph.Preedit("", 0)
			if rt.composing || rt.imeCommitPending {
				t.Fatalf("hidden Window Preedit created composing/imeCommitPending: composing=%v pending=%v",
					rt.composing, rt.imeCommitPending)
			}
		}

		// Subcase B: frozen closed Tray.
		{
			p := &frameSpyPlatform{}
			app := stage1NewApp(t, p)
			defer app.shutdown()

			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 260, Height: 160, Root: newView(func(*Cx) Element { return Div().ID("root").Child(TextField("tf", "").Width(180).Height(32)) })},
			})
			if err != nil {
				t.Fatal(err)
			}
			tr.OpenPanel()
			rt := tr.panel.rt
			rt.produceFrame(true)
			rt.setFocus("root/tf", false)
			tr.ClosePanel()
			ph := (*platformHandler)(rt)
			ph.Preedit("拼", 3)
			ph.Preedit("", 0)
			if rt.composing || rt.imeCommitPending {
				t.Fatalf("frozen Tray Preedit created composing/imeCommitPending: composing=%v pending=%v",
					rt.composing, rt.imeCommitPending)
			}
		}
	})

	t.Run("SameIDWebViewAndFieldInvalidationClearIMEPending", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		h := NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(220).Column().Child(
				WebView("wv").Width(240).Height(80),
				TextField("tf", "").Width(200).Height(32),
			)
		}), HeadlessOptions{Width: 300, Height: 220, compositedHost: cw})
		defer h.Close()

		h.Focus("root/wv")
		h.Settle()

		// 1. WebViewEventTextInput{Active: false} when !composing && imeCommitPending clears pending without bumping compRevision
		// (both from Active:true -> false transition and when st.textInput.Active was already false).
		var revBefore, revAfter, revTransBefore, revTransAfter uint64
		var pendingAfterTI, pendingAfterTITrans, pendingAfterTerm, pendingAfterRetire, pendingAfterFieldDiscard bool
		h.do(func() {
			ph := (*platformHandler)(h.w)
			ph.Preedit("py", 2)
			ph.Preedit("", 0)
			revBefore = h.w.compRevision
			h.w.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventTextInput, TextInput: platform.WebViewTextInput{Active: false}})
			revAfter = h.w.compRevision
			pendingAfterTI = h.w.imeCommitPending

			h.w.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventTextInput, TextInput: platform.WebViewTextInput{Active: true}})
			ph.Preedit("py", 2)
			ph.Preedit("", 0)
			revTransBefore = h.w.compRevision
			h.w.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventTextInput, TextInput: platform.WebViewTextInput{Active: false}})
			revTransAfter = h.w.compRevision
			pendingAfterTITrans = h.w.imeCommitPending

			// 2. hostTerminated on focused WebView clears imeCommitPending.
			ph.Preedit("py", 2)
			ph.Preedit("", 0)
			h.w.hostTerminated(h.w.hosts["root/wv"])
			pendingAfterTerm = h.w.imeCommitPending

			// 3. Same-ID host invalidation / clearHostInteraction clears imeCommitPending.
			st := h.w.hosts["root/wv"]
			st.stopped = false
			ph.Preedit("py", 2)
			ph.Preedit("", 0)
			h.w.clearHostInteraction("root/wv")
			pendingAfterRetire = h.w.imeCommitPending

			// 4. TextField discardFieldPreedit clears !composing && imeCommitPending.
			h.w.setFocus("root/tf", false)
			ph.Preedit("py", 2)
			ph.Preedit("", 0)
			h.w.discardFieldPreedit(h.w.presented.byID.get("root/tf"))
			pendingAfterFieldDiscard = h.w.imeCommitPending
		})
		if revAfter != revBefore || revTransAfter != revTransBefore || pendingAfterTI || pendingAfterTITrans || pendingAfterTerm || pendingAfterRetire || pendingAfterFieldDiscard {
			t.Fatalf("same-ID target invalidation failed to clear !composing && imeCommitPending: rev=%d->%d/%d->%d ti=%v tiTrans=%v term=%v retire=%v field=%v",
				revBefore, revAfter, revTransBefore, revTransAfter, pendingAfterTI, pendingAfterTITrans, pendingAfterTerm, pendingAfterRetire, pendingAfterFieldDiscard)
		}
		noErrors(t, h)
	})
}

type s5TP struct {
	*fakeTrayPanel
	ups  int
	onUp func()
}

func (p *s5TP) SupportsHost(k platform.HostKind) bool        { return k == platform.HostWebView }
func (p *s5TP) HostIsComposited(k platform.HostKind) bool    { return k == platform.HostWebView }
func (p *s5TP) HostScroll(string, platform.ScrollEvent) bool { return false }
func (p *s5TP) HostKey(string, platform.KeyEvent) bool       { return false }
func (p *s5TP) HostIME(string, platform.HostIMEEvent) bool   { return false }
func (p *s5TP) HostPointer(_ string, ev platform.PointerEvent) bool {
	if ev.Phase == platform.PointerUp && p.onUp != nil {
		p.ups++
		p.onUp()
	}
	return true
}

type s5Plat struct {
	frameSpyPlatform
	panel *s5TP
}

func (p *s5Plat) NewTrayPanel(tr platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	b, err := p.frameSpyPlatform.NewTrayPanel(tr, opts, h)
	if err != nil {
		return nil, err
	}
	p.panel = &s5TP{fakeTrayPanel: b.(*fakeTrayPanel)}
	return p.panel, nil
}

func stage5OpenWin(t *testing.T, app *App, title string, w, h float32, v View) (*Window, *windowRuntime, *platformHandler) {
	win := app.OpenWindow(WindowOptions{Title: title, Width: w, Height: h}, v)
	t.Cleanup(func() { win.Close() })
	win.rt.produceFrame(true)
	return win, win.rt, (*platformHandler)(win.rt)
}

func stage5Tray(t *testing.T, app *App, root View, onClose func()) (*Tray, *windowRuntime, *platformHandler) {
	tr, err := app.NewTray(TrayOptions{Icon: trayIcon(), Panel: &TrayPanelOptions{Width: 200, Height: 140, Root: root, OnOpenChange: func(open bool) {
		if !open && onClose != nil {
			onClose()
		}
	}}})
	if err != nil {
		t.Fatal(err)
	}
	tr.OpenPanel()
	tr.panel.rt.produceFrame(true)
	return tr, tr.panel.rt, (*platformHandler)(tr.panel.rt)
}

func stage5Recover(fn func()) (caught any) {
	defer func() { caught = recover() }()
	fn()
	return nil
}

func TestFrameStabilityInputRevokeAndModalityClosure(t *testing.T) {
	t.Run("RunInternalCommitDrainPanicClearsQueuedState", func(t *testing.T) {
		for _, mode := range []string{"setFocus", "moveFocusTo"} {
			t.Run(mode, func(t *testing.T) {
				app := stage1NewApp(t, &frameSpyPlatform{})
				t.Cleanup(app.shutdown)
				var rt *windowRuntime
				armed, tfText := true, ""
				trip := func(on bool, msg string) bool {
					if on && armed {
						armed = false
						(*platformHandler)(rt).Text("q")
						rt.deferredInputFrame = true
						panic(msg)
					}
					return false
				}
				_, rt, ph := stage5OpenWin(t, app, "CommitPanic", 280, 180, newView(func(*Cx) Element {
					root := Div().ID("root").Width(280).Height(180).Column().Child(
						withTextBlur(TextField("tf1", tfText).Width(160).Height(28).OnChange(func(_ *Cx, s string) { tfText = s }), func(*Cx) bool { return trip(mode == "setFocus", "blur-boom") }),
						TextField("tf2", tfText).Width(160).Height(28).OnChange(func(_ *Cx, s string) { tfText = s }),
					)
					if mode == "moveFocusTo" {
						root.Child(Div().ID("popHost").Width(10).Height(10).Child(Anchored(Div().ID("pb").Width(40).Height(20)).Position(10, 10).OnDismiss(func(*Cx) { trip(true, "dismiss-boom") })))
					}
					return root
				}))
				rt.setFocus("root/tf1", false)
				ph.Preedit("py", 2)
				ph.Preedit("", 0)
				fn := func() { rt.setFocus("root/tf2", false) }
				if mode == "moveFocusTo" {
					fn = func() { rt.moveFocusTo(rt.presented.byID.get("root/tf2")) }
				}
				caught := stage5Recover(fn)
				woke := false
				rt.addWaiter(&waiter{afterRev: 0, done: func(uint64, bool) { woke = true }}, 0)
				ph.Text("ok")
				if caught == nil || rt.commitPhase != phaseIdle || len(rt.postCommit) != 0 || rt.deferredInputFrame || len(rt.pendingInputs) != 0 || rt.imeCommitPending || !woke || tfText != "ok" {
					t.Fatalf("%s panic stuck: caught=%v phase=%d post=%d def=%v q=%d ime=%v woke=%v text=%q", mode, caught, rt.commitPhase, len(rt.postCommit), rt.deferredInputFrame, len(rt.pendingInputs), rt.imeCommitPending, woke, tfText)
				}
			})
		}
	})

	t.Run("PreparePointerDiscreteInputAbortedGuardsAndFlushUp", func(t *testing.T) {
		app := stage1NewApp(t, &frameSpyPlatform{})
		app.OnError(func(error) {})
		t.Cleanup(app.shutdown)
		var onFlush func()
		rowH, clicks, newClicks, keyHits := float32(160), 0, 0, 0
		v := newView(func(*Cx) Element {
			sc := Div().ID("sc").Width(160).Height(40).Column().OverflowYScroll().OnScroll(func(*Cx, ScrollInfo) {
				if fn := onFlush; fn != nil {
					onFlush = nil
					fn()
				}
			}).Child(Div().ID("row").Height(rowH).Shrink(0))
			return Div().ID("root").Width(240).Height(180).Column().Child(sc, Button("btn", "B").Width(100).Height(28).OnClick(func(*Cx) { clicks++ }), Button("btn2", "B2").Width(100).Height(28).OnClick(func(*Cx) { newClicks++ }), Div().ID("key").Width(100).Height(24).Focusable().OnKeyDown(func(*Cx, KeyEvent) bool { keyHits++; return true }))
		})
		win, rt, ph := stage5OpenWin(t, app, "PreFlushAbort", 240, 180, v)
		scPt, btnPt := stage1ElementCenter(t, rt, "root/sc"), stage1ElementCenter(t, rt, "root/btn")
		rearm := func(fn func()) {
			rowH = 160
			rt.invalidate(v)
			rt.produceFrame(true)
			ph.Scroll(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 90})
			rt.produceFrame(true)
			rowH, rt.discreteInputPending, onFlush = 20, true, fn
			rt.invalidate(v)
		}
		for _, tc := range []struct {
			name string
			fn   func()
		}{
			{"hide_activate", func() { win.Hide(); win.Activate() }},
			{"modal_unblock", func() {
				app.OpenWindow(WindowOptions{Title: "M", Width: 100, Height: 80, Kind: WindowKindDialog, Modal: WindowModalityApplication}, emptyView()).Close()
			}},
			{"overflow", func() {
				for range maxPendingInputsCap + 1 {
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove})
				}
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rearm(tc.fn)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
				rearm(tc.fn)
				rt.setFocus("root/key", false)
				ph.Key(platform.KeyEvent{Down: true, Key: "return"})
				rearm(tc.fn)
				ph.AXAction("root/btn", "press")
				if clicks != 0 || keyHits != 0 || rt.captureID() != "" {
					t.Fatalf("%s leaked discrete dispatch: clicks=%d keys=%d cap=%q", tc.name, clicks, keyHits, rt.captureID())
				}
				if tc.name == "hide_activate" {
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
					rearm(func() {
						tc.fn()
						tok := rt.interact.armCapture("root/btn2", Point{}, false)
						rt.interact.normalUp = normalUpState{active: true, token: tok, id: "root/btn2"}
					})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
					if rt.interact.normalUp.id != "root/btn2" || !rt.interact.normalUp.active || rt.captureID() != "root/btn2" || newClicks != 0 {
						t.Fatalf("flushAbortReleaseUp clobbered fresh gesture: up=%+v cap=%q newClicks=%d", rt.interact.normalUp, rt.captureID(), newClicks)
					}
					tc.fn()
				}
			})
		}
	})

	t.Run("TransientModalPreRetiresAndDeliversFrozenSliderEnd", func(t *testing.T) {
		for _, via := range []string{"tray_close", "multi_window_deltas0"} {
			t.Run(via, func(t *testing.T) {
				app := stage1NewApp(t, &frameSpyPlatform{})
				t.Cleanup(app.shutdown)
				closeModal := func() {
					if m := app.activeAppModal(); m != nil && m.handle != nil {
						m.handle.Close()
					}
				}
				if via == "multi_window_deltas0" {
					stage5OpenWin(t, app, "B", 200, 140, newView(func(*Cx) Element {
						return Div().ID("root").Width(200).Height(140).Child(Anchored(Div().ID("p").Width(40).Height(20)).Position(10, 10).OnDismiss(func(*Cx) { closeModal() }))
					}))
				} else {
					stage5Tray(t, app, emptyView(), closeModal)
				}
				slVal, ends := float32(20), 0
				_, rt, ph := stage5OpenWin(t, app, "A", 260, 140, newView(func(*Cx) Element {
					return Div().ID("root").Width(260).Height(140).Child(Slider("sl", slVal, 0, 100).Width(200).Height(28).OnChange(func(_ *Cx, v float32) { slVal = v }).OnChangeEnd(func(*Cx, float32) { ends++ }))
				}))
				slNode := rt.presented.byID.get("root/sl")
				r := rt.presented.window(slNode).rect(slNode.bounds)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: r.X + r.Width*0.25, Y: r.Y + r.Height*0.5, Clicks: 1})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: r.X + r.Width*0.75, Y: r.Y + r.Height*0.5})
				beforeVal := slVal
				if rt.captureID() != "root/sl" || ends != 0 || beforeVal <= 20 {
					t.Fatalf("slider drag did not arm: cap=%q ends=%d val=%v", rt.captureID(), ends, beforeVal)
				}
				app.OpenWindow(WindowOptions{Title: "M", Width: 120, Height: 80, Kind: WindowKindDialog, Modal: WindowModalityApplication}, emptyView()).Close()
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: r.X + r.Width*0.1, Y: r.Y + r.Height*0.5})
				if rt.modalBlocked || rt.captureID() != "" || ends != 1 || slVal != beforeVal {
					t.Fatalf("%s leaked transient modal slider: blocked=%v cap=%q ends=%d val=%v->%v", via, rt.modalBlocked, rt.captureID(), ends, beforeVal, slVal)
				}
			})
		}
	})

	t.Run("PointerMoveAndHoverRevokeGuards", func(t *testing.T) {
		p := &s5Plat{}
		app := stage1NewApp(t, p)
		t.Cleanup(app.shutdown)
		var win, winD *Window
		parentMoves, dismisses := 0, 0
		win, _, _ = stage5OpenWin(t, app, "MoveHide", 240, 140, newView(func(*Cx) Element {
			return Div().ID("parent").Width(240).Height(140).OnPointerMove(func(*Cx, PointerEvent) { parentMoves++ }).Child(
				Div().ID("child").Width(120).Height(60).OnPointerMove(func(*Cx, PointerEvent) { win.Hide() }),
			)
		}))
		pt := stage1ElementCenter(t, win.rt, "parent/child")
		(*platformHandler)(win.rt).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		if parentMoves != 0 || len(win.rt.interact.hover.chain) != 0 || win.rt.tipCancel != nil {
			t.Fatalf("child Move Hide() leaked parent Move/hover: moves=%d hover=%v", parentMoves, win.rt.interact.hover.chain)
		}
		tr, trt, tph := stage5Tray(t, app, newView(func(*Cx) Element {
			return Div().ID("root").Width(200).Height(140).Child(WebView("wv").Width(160).Height(100))
		}), nil)
		p.panel.onUp = tr.ClosePanel
		wvPt := stage1ElementCenter(t, trt, "root/wv")
		tph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: wvPt.X, Y: wvPt.Y})
		tph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: wvPt.X, Y: wvPt.Y, Clicks: 1})
		tph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: wvPt.X, Y: wvPt.Y, Clicks: 1})
		if st := trt.states["root/wv"]; p.panel.ups != 1 || tr.PanelOpen() || len(trt.interact.hover.chain) != 0 || (st != nil && st.hovered) || trt.tipCancel != nil {
			t.Fatalf("frozen tray kept hover/tip after HostPointer(Up): ups=%d open=%v chain=%v hovered=%v", p.panel.ups, tr.PanelOpen(), trt.interact.hover.chain, st != nil && st.hovered)
		}
		winD, _, _ = stage5OpenWin(t, app, "DownLeave", 260, 160, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(160).Column().Child(
				Div().ID("hov").Width(100).Height(40).OnPointerLeave(func(*Cx) { winD.Hide() }),
				Button("btn", "B").Width(100).Height(40).Tooltip("tip"),
				Anchored(Div().ID("p").Width(30).Height(20)).Position(10, 10).OnDismiss(func(*Cx) { dismisses++ }),
			)
		}))
		drt, dph := winD.rt, (*platformHandler)(winD.rt)
		hovPt, btnPt := stage1ElementCenter(t, drt, "root/hov"), stage1ElementCenter(t, drt, "root/btn")
		dph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: hovPt.X, Y: hovPt.Y})
		dph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
		if dismisses != 0 || drt.tipCancel != nil || drt.tipCandidate != "" || drt.captureID() != "" {
			t.Fatalf("PointerDown OnPointerLeave Hide() revived tooltip or dismissed layer: dis=%d tip=%v/%q cap=%q", dismisses, drt.tipCancel != nil, drt.tipCandidate, drt.captureID())
		}
	})

	t.Run("HostTerminatedClearsIMEPendingBeforeCancelEvals", func(t *testing.T) {
		for _, mode := range []string{"reentrant_text", "eval_panic"} {
			t.Run(mode, func(t *testing.T) {
				h := NewHeadless(newView(func(*Cx) Element {
					return Div().ID("root").Width(300).Height(180).Column().Child(WebView("wv").Width(240).Height(80), TextField("tf", "").Width(200).Height(32))
				}), HeadlessOptions{Width: 300, Height: 180, compositedHost: newHeadlessCompositedWindow()})
				defer h.Close()
				h.Focus("root/wv")
				h.Settle()
				h.do(func() {
					ph := (*platformHandler)(h.w)
					ph.Preedit("py", 2)
					ph.Preedit("", 0)
					rev0, pendingInCb, txInCb := h.w.compRevision, true, true
					st := h.w.hosts["root/wv"]
					st.evals = map[uint64]func(string, error){1: func(string, error) {
						pendingInCb, txInCb = h.w.imeCommitPending, h.w.inNativeIMETransaction()
						if mode == "eval_panic" {
							panic("eval-boom")
						}
						ph.Text("z")
					}}
					caught := stage5Recover(func() { h.w.hostTerminated(st) })
					if pendingInCb || txInCb || h.w.imeCommitPending || h.w.compRevision != rev0 || (mode == "eval_panic") != (caught == "eval-boom") {
						t.Fatalf("%s hostTerminated eval IME state wrong: inCb=%v tx=%v final=%v rev=%d->%d caught=%v", mode, pendingInCb, txInCb, h.w.imeCommitPending, rev0, h.w.compRevision, caught)
					}
				})
				noErrors(t, h)
			})
		}
	})
}

type s5ModalPlat struct {
	stage5ModalFrameSpyPlatform
	posts         []func()
	openFilesHook func(ctx context.Context, opts platform.OpenOptions, done func([]string, error))
	nextWin       func(*s5ModalWin)
	s5Wins        []*s5ModalWin
}

type s5ModalWin struct {
	stage5ModalFrameSpyWindow
	blockedCalls []bool
	syncedHosts  [][]platform.HostSpec
	activated    int
	onActivate   func()
}

func (p *s5ModalPlat) Post(fn func()) { p.posts = append(p.posts, fn) }

func (p *s5ModalPlat) OpenFiles(ctx context.Context, opts platform.OpenOptions, done func([]string, error)) {
	if p.openFilesHook != nil {
		p.openFilesHook(ctx, opts, done)
	}
}

func (p *s5ModalPlat) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &s5ModalWin{stage5ModalFrameSpyWindow: stage5ModalFrameSpyWindow{fakeTrayPanelWindow: fakeTrayPanelWindow{handler: h}}}
	if p.nextWin != nil {
		p.nextWin(w)
		p.nextWin = nil
	}
	p.s5Wins = append(p.s5Wins, w)
	p.wins = append(p.wins, &w.stage5ModalFrameSpyWindow)
	p.fakeTrayPanelPlatform.wins = append(p.fakeTrayPanelPlatform.wins, &w.fakeTrayPanelWindow)
	return w, nil
}

func (w *s5ModalWin) SupportsHost(kind platform.HostKind) bool { return kind == platform.HostWebView }
func (w *s5ModalWin) HostIsComposited(kind platform.HostKind) bool {
	return kind == platform.HostWebView
}

func (w *s5ModalWin) SetModalBlocked(blocked bool) {
	w.blockedCalls = append(w.blockedCalls, blocked)
	w.stage5ModalFrameSpyWindow.SetModalBlocked(blocked)
}

func (w *s5ModalWin) SyncHosts(specs []platform.HostSpec) {
	w.syncedHosts = append(w.syncedHosts, slices.Clone(specs))
}

func (w *s5ModalWin) Activate() {
	w.activated++
	if w.onActivate != nil {
		w.onActivate()
	}
}

func TestFrameStabilityModalOrthogonalClosure(t *testing.T) {
	t.Run("TransientModalAndTrayHide_NoOldCallbacksOrRequestFrame_AndKeepsDirty", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		sliderEnds, ptrLeaves, dragLeaves := 0, 0, 0
		hideInTray := false
		var m, w1, w2, w3 *Window

		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open && hideInTray {
						m.Hide()
						w1.Hide()
						w2.Hide()
						w3.Hide()
					}
				},
			},
		})
		must(t, err)
		tr.OpenPanel()

		w1 = app.OpenWindow(WindowOptions{Title: "W1", Width: 260, Height: 180}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(180).Child(
				Div().ID("box").Width(220).Height(60).
					OnPointerLeave(func(*Cx) { ptrLeaves++ }).
					Child(Slider("sl", 25, 0, 100).Width(200).OnChangeEnd(func(*Cx, float32) { sliderEnds++ })),
			)
		}))
		w2 = app.OpenWindow(WindowOptions{Title: "W2", Width: 260, Height: 180}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(180).Child(TextField("tf", "hi").Width(160))
		}))
		w3 = app.OpenWindow(WindowOptions{Title: "W3", Width: 260, Height: 180}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(180).Column().Child(
				Div().ID("src").Width(100).Height(40).Draggable("item"),
				Div().ID("dst").Width(100).Height(60).
					OnPointerLeave(func(*Cx) { ptrLeaves++ }).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave {
							dragLeaves++
						}
					}),
			)
		}))
		spy1, spy2, spy3 := p.s5Wins[0], p.s5Wins[1], p.s5Wins[2]
		w1.rt.produceFrame(true)
		w2.rt.produceFrame(true)
		w3.rt.produceFrame(true)

		slPt := stage1ElementCenter(t, w1.rt, "root/box/sl")
		ph1 := (*platformHandler)(w1.rt)
		ph1.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X, Y: slPt.Y})
		ph1.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: slPt.X, Y: slPt.Y, Clicks: 1})
		ph1.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X + 20, Y: slPt.Y})

		tfPt := stage1ElementCenter(t, w2.rt, "root/tf")
		ph2 := (*platformHandler)(w2.rt)
		ph2.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: tfPt.X, Y: tfPt.Y})
		ph2.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: tfPt.X, Y: tfPt.Y, Clicks: 1})
		ph2.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: tfPt.X, Y: tfPt.Y, Clicks: 1})

		srcPt := stage1ElementCenter(t, w3.rt, "root/src")
		dstPt := stage1ElementCenter(t, w3.rt, "root/dst")
		ph3 := (*platformHandler)(w3.rt)
		ph3.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: srcPt.X, Y: srcPt.Y})
		ph3.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: srcPt.X, Y: srcPt.Y, Clicks: 1})
		ph3.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dstPt.X, Y: dstPt.Y})

		spy1.frameRequests, spy2.frameRequests, spy3.frameRequests = 0, 0, 0
		spy2.inputs = nil
		m = app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Hidden: true, Width: 180, Height: 120}, emptyView())
		hideInTray = true
		m.Activate()

		if sliderEnds != 0 || ptrLeaves != 0 || dragLeaves != 0 || len(spy2.inputs) != 0 {
			t.Fatalf("transient modal + hide delivered old teardown: sliderEnds=%d ptrLeaves=%d dragLeaves=%d inputs=%+v",
				sliderEnds, ptrLeaves, dragLeaves, spy2.inputs)
		}
		for idx, rt := range []*windowRuntime{w1.rt, w2.rt, w3.rt} {
			spy := p.s5Wins[idx]
			if spy.frameRequests != 0 || !rt.needsFrame || rt.paintOnly {
				t.Fatalf("win%d transient hide frame state: req=%d needsFrame=%v paintOnly=%v",
					idx+1, spy.frameRequests, rt.needsFrame, rt.paintOnly)
			}
		}
	})

	t.Run("Stage1_VisibleTooltip_InInputCallback_ClearsImmediateWithoutRequestFrame", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var wA *Window
		var spyA *s5ModalWin
		checkStage1 := false
		stage1Req := -1
		stage1Tip := "unset"
		stage1HasCancel := true

		trTip, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open && checkStage1 {
						checkStage1 = false
						stage1Req = spyA.frameRequests
						stage1Tip = wA.rt.tooltip
						stage1HasCancel = wA.rt.tipCancel != nil
					}
				},
			},
		})
		must(t, err)

		wA = app.OpenWindow(WindowOptions{Title: "TipWin", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Column().Child(
				Div().ID("rec").Focusable().Width(100).Height(32).RecordKeys(func(*Cx, Keystroke) {
					checkStage1 = true
					spyA.frameRequests = 0
					app.OpenWindow(WindowOptions{Title: "Modal", Modal: WindowModalityApplication, Width: 180, Height: 120}, emptyView())
				}),
				Button("tip", "Tip").Width(100).Height(32).Tooltip("tip-info"),
			)
		}))
		spyA = p.s5Wins[0]
		wA.rt.produceFrame(true)

		recPt := stage1ElementCenter(t, wA.rt, "root/rec")
		ph := (*platformHandler)(wA.rt)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: recPt.X, Y: recPt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: recPt.X, Y: recPt.Y, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: recPt.X, Y: recPt.Y, Clicks: 1})

		trTip.OpenPanel()

		tipPt := stage1ElementCenter(t, wA.rt, "root/tip")
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: tipPt.X, Y: tipPt.Y})
		wA.rt.setTooltip("root/tip")
		if wA.rt.tooltip != "root/tip" || wA.rt.tipCancel == nil {
			t.Fatalf("expected visible tooltip and armed tipCancel before key modal: tip=%q cancel=%v",
				wA.rt.tooltip, wA.rt.tipCancel != nil)
		}

		spyA.frameRequests = 0
		ph.Key(platform.KeyEvent{Down: true, Key: "a"})

		if checkStage1 || stage1Req != 0 || stage1Tip != "" || stage1HasCancel {
			t.Fatalf("Stage 1 tooltip retirement leaked: unchecked=%v req=%d tip=%q hasCancel=%v",
				checkStage1, stage1Req, stage1Tip, stage1HasCancel)
		}
	})

	t.Run("HiddenChildFilePanel_SuppressBeforeActivate_And_UnblockedHiddenActivateRestoresInput", func(t *testing.T) {
		var fileDone func([]string, error)
		p := &s5ModalPlat{
			openFilesHook: func(_ context.Context, _ platform.OpenOptions, done func([]string, error)) {
				fileDone = done
			},
		}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		winA := app.OpenWindow(WindowOptions{Title: "ParentA", Width: 300, Height: 200}, emptyView())
		popOpen := true
		popDismissed := 0
		winB := app.OpenWindow(WindowOptions{Title: "ChildB", Parent: winA, Width: 260, Height: 180}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(260).Height(180).Child(WebView("wv").Width(160).Height(80))
			if popOpen {
				col.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 10, Width: 100, Height: 50}).
					OnDismiss(func(*Cx) { popOpen = false; popDismissed++ }).
					Content(Text("Pop")))
			}
			return col
		}))
		spyB := p.s5Wins[1]
		winA.rt.produceFrame(true)
		winB.rt.produceFrame(true)
		if len(winB.rt.presented.root.children) != 2 || len(winB.rt.lastHosts) != 1 {
			t.Fatalf("ChildB setup layers=%d hosts=%d", len(winB.rt.presented.root.children)-1, len(winB.rt.lastHosts))
		}

		winA.Hide()
		if !winB.rt.hidden || !winB.rt.hiddenByParent {
			t.Fatalf("Parent hide did not cascade-hide child: hidden=%v byParent=%v", winB.rt.hidden, winB.rt.hiddenByParent)
		}
		spyB.syncedHosts = nil
		spyB.blockedCalls = nil

		app.OpenFiles(context.Background(), OpenFileOptions{Parent: winB}, nil)
		if fileDone == nil {
			t.Fatal("expected OpenFiles platform hook to capture callback")
		}
		if len(winB.rt.lastHosts) != 1 || !winB.rt.lastHosts[0].Disabled || winB.rt.lastHosts[0].Focus {
			t.Fatalf("hidden ChildB lastHosts not immediately disabled/unfocused: %+v", winB.rt.lastHosts)
		}

		var popOpenAtActivate bool
		var popDismissedAtActivate int
		var spyBlockedAtActivate, rtBlockedAtActivate bool
		var hostsAtActivate []platform.HostSpec
		spyB.onActivate = func() {
			popOpenAtActivate = popOpen
			popDismissedAtActivate = popDismissed
			spyBlockedAtActivate = spyB.modalBlocked
			rtBlockedAtActivate = winB.rt.modalBlocked
			hostsAtActivate = slices.Clone(winB.rt.lastHosts)
		}

		winA.Activate()
		if spyB.activated != 1 || popOpenAtActivate || popDismissedAtActivate != 1 ||
			!spyBlockedAtActivate || !rtBlockedAtActivate ||
			len(hostsAtActivate) != 1 || !hostsAtActivate[0].Disabled || hostsAtActivate[0].Focus {
			t.Fatalf("restoreChildrenHiddenByParent did not suppress B before Activate: act=%d popOpen=%v popDis=%d spyBlk=%v rtBlk=%v hosts=%+v",
				spyB.activated, popOpenAtActivate, popDismissedAtActivate, spyBlockedAtActivate, rtBlockedAtActivate, hostsAtActivate)
		}
		fileDone(nil, nil)

		// Unblocking during hidden state restores syncTextInput + syncKeyCapture on subsequent Activate.
		winC := app.OpenWindow(WindowOptions{Title: "WinC", Width: 260, Height: 180}, newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(180).Child(
				Div().ID("wrap").RecordKeys(func(*Cx, Keystroke) {}).Child(TextField("tf", "abc").Width(160)),
			)
		}))
		spyC := p.s5Wins[len(p.s5Wins)-1]
		winC.rt.produceFrame(true)

		tfPt := stage1ElementCenter(t, winC.rt, "root/wrap/tf")
		phC := (*platformHandler)(winC.rt)
		phC.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: tfPt.X, Y: tfPt.Y})
		phC.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: tfPt.X, Y: tfPt.Y, Clicks: 1})
		phC.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: tfPt.X, Y: tfPt.Y, Clicks: 1})
		if spyC.last() == nil || spyC.last().ID != "root/wrap/tf" || len(spyC.captures) == 0 || !spyC.captures[len(spyC.captures)-1] {
			t.Fatalf("WinC initial TextInput/KeyCapture not active: last=%+v captures=%v", spyC.last(), spyC.captures)
		}

		m2 := app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Width: 180, Height: 120}, emptyView())
		if spyC.last() != nil || spyC.captures[len(spyC.captures)-1] {
			t.Fatalf("WinC modal block did not clear TextInput/KeyCapture: last=%+v captures=%v", spyC.last(), spyC.captures)
		}
		winC.Hide()
		m2.Close()
		spyC.inputs = nil
		spyC.captures = nil

		winC.Activate()
		if len(spyC.inputs) == 0 || spyC.last() == nil || spyC.last().ID != "root/wrap/tf" ||
			len(spyC.captures) == 0 || !spyC.captures[len(spyC.captures)-1] {
			t.Fatalf("Activate after hidden unblock did not restore TextInput/KeyCapture: inputs=%+v captures=%v",
				spyC.inputs, spyC.captures)
		}
	})

	t.Run("MidDeliveryABA_And_SiblingCallbackOpensWindowModal_ConvergesSingleFalse", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var winW, winV, winS, m1, m2, sChild, sChild2 *Window
		var vW, vS View
		wPopOpen, sPopOpen := false, false
		abaDone, sibDone1, sibDone2 := false, false, false

		vW = newView(func(*Cx) Element {
			col := Div().ID("root").Width(260).Height(180).Child(
				Slider("sl", 25, 0, 100).Width(200).OnChangeEnd(func(*Cx, float32) {
					if abaDone {
						return
					}
					abaDone = true
					m1.Hide()
					winW.Hide()
					winW.Activate()
					wPopOpen = true
					winW.rt.invalidate(vW)
					winW.rt.produceFrame(true)
					m1.Activate()
				}),
			)
			if wPopOpen {
				col.Child(Popover("wpop").AnchorRect(Rect{X: 10, Y: 60, Width: 100, Height: 40}).
					OnDismiss(func(*Cx) { wPopOpen = false }).
					Content(Text("WPop")))
			}
			return col
		})
		winW = app.OpenWindow(WindowOptions{Title: "W", Width: 260, Height: 180}, vW)
		winV = app.OpenWindow(WindowOptions{Title: "V", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Div().ID("vhov").Width(120).Height(50).OnPointerLeave(func(*Cx) {
					if !sibDone1 {
						sibDone1 = true
						sChild = app.OpenWindow(WindowOptions{
							Title: "SChild1", Parent: winS, Modal: WindowModalityWindow, Width: 140, Height: 100,
						}, emptyView())
						return
					}
					if !sibDone2 {
						sibDone2 = true
						m2.Close()
						sPopOpen = true
						winS.rt.invalidate(vS)
						winS.rt.produceFrame(true)
						sChild2 = app.OpenWindow(WindowOptions{
							Title: "SChild2", Parent: winS, Modal: WindowModalityWindow, Width: 140, Height: 100,
						}, emptyView())
					}
				}),
			)
		}))
		vS = newView(func(*Cx) Element {
			col := Div().ID("root").Width(240).Height(160)
			if sPopOpen {
				col.Child(Popover("spop").AnchorRect(Rect{X: 10, Y: 10, Width: 100, Height: 40}).
					OnDismiss(func(*Cx) { sPopOpen = false }).
					Content(Text("SPop")))
			}
			return col
		})
		winS = app.OpenWindow(WindowOptions{Title: "S", Width: 240, Height: 160}, vS)

		spyW, spyV, spyS := p.s5Wins[0], p.s5Wins[1], p.s5Wins[2]
		winW.rt.produceFrame(true)
		winV.rt.produceFrame(true)
		winS.rt.produceFrame(true)

		slPt := stage1ElementCenter(t, winW.rt, "root/sl")
		phW := (*platformHandler)(winW.rt)
		phW.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X, Y: slPt.Y})
		phW.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: slPt.X, Y: slPt.Y, Clicks: 1})
		phW.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X + 20, Y: slPt.Y})

		vhPt := stage1ElementCenter(t, winV.rt, "root/vhov")
		phV := (*platformHandler)(winV.rt)
		phV.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: vhPt.X, Y: vhPt.Y})

		m1 = app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Hidden: true, Width: 180, Height: 120}, emptyView())
		spyW.blockedCalls, spyV.blockedCalls, spyS.blockedCalls = nil, nil, nil
		m1.Activate()

		if !abaDone || !sibDone1 || sChild == nil {
			t.Fatalf("callbacks did not run: aba=%v sib1=%v sChild=%v", abaDone, sibDone1, sChild != nil)
		}
		if !slices.Equal(spyW.blockedCalls, []bool{true, false, true}) {
			t.Fatalf("ABA emitted unexpected blockedCalls on W: %v, want [true false true]", spyW.blockedCalls)
		}
		if !winW.rt.modalBlocked || !spyW.modalBlocked || wPopOpen {
			t.Fatalf("W new generation not suppressed: rtBlk=%v spyBlk=%v wPopOpen=%v",
				winW.rt.modalBlocked, spyW.modalBlocked, wPopOpen)
		}
		if !slices.Equal(spyS.blockedCalls, []bool{true, false, true}) {
			t.Fatalf("S blockedCalls = %v, want [true false true]", spyS.blockedCalls)
		}

		m1.Close()
		if !slices.Equal(spyW.blockedCalls, []bool{true, false, true, false}) {
			t.Fatalf("W after M1 close blockedCalls = %v, want [true false true false]", spyW.blockedCalls)
		}
		if !slices.Equal(spyV.blockedCalls, []bool{true, false, true, false}) {
			t.Fatalf("V after M1 close blockedCalls = %v, want [true false true false]", spyV.blockedCalls)
		}
		if !slices.Equal(spyS.blockedCalls, []bool{true, false, true}) {
			t.Fatalf("S unblocked prematurely while SChild active: %v", spyS.blockedCalls)
		}
		sChild.Close()
		if !slices.Equal(spyS.blockedCalls, []bool{true, false, true, false}) {
			t.Fatalf("S after SChild close blockedCalls = %v, want [true false true false]", spyS.blockedCalls)
		}

		// Sibling callback closes M2 while opening WindowModalityWindow on S -> V unblocks cleanly, S tracks real unblock/reblock edges.
		phV.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: vhPt.X, Y: vhPt.Y})
		m2 = app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Hidden: true, Width: 180, Height: 120}, emptyView())
		spyV.blockedCalls, spyS.blockedCalls = nil, nil
		m2.Activate()
		if !sibDone2 || sChild2 == nil {
			t.Fatalf("second sibling callback did not open SChild2: sib2=%v", sibDone2)
		}
		if !slices.Equal(spyV.blockedCalls, []bool{true, false}) {
			t.Fatalf("V after M2 close blockedCalls = %v, want [true false]", spyV.blockedCalls)
		}
		if !slices.Equal(spyS.blockedCalls, []bool{true, false, true}) || !winS.rt.modalBlocked || sPopOpen {
			t.Fatalf("S dropped modal block, left popover open, or missed edge: calls=%v rtBlk=%v sPopOpen=%v",
				spyS.blockedCalls, winS.rt.modalBlocked, sPopOpen)
		}
		sChild2.Close()
		if !slices.Equal(spyS.blockedCalls, []bool{true, false, true, false}) {
			t.Fatalf("S after SChild2 close blockedCalls = %v, want [true false true false]", spyS.blockedCalls)
		}
	})

	t.Run("BatchStepTruncation_Popovers_SplitPanes_And_TrayPanicNoBlockOrPost", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		// 1. Multi-popover: top layer OnDismiss closes modal -> second layer must remain open.
		pop1Open, pop2Open := true, true
		pop1Dismissed, pop2Dismissed := 0, 0
		var mPop *Window
		winPop := app.OpenWindow(WindowOptions{Title: "PopWin", Width: 260, Height: 180}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(260).Height(180)
			if pop1Open {
				col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 10, Width: 90, Height: 40}).
					OnDismiss(func(*Cx) { pop1Open = false; pop1Dismissed++ }).
					Content(Text("P1")))
			}
			if pop2Open {
				col.Child(Popover("p2").AnchorRect(Rect{X: 30, Y: 60, Width: 90, Height: 40}).
					OnDismiss(func(*Cx) { pop2Open = false; pop2Dismissed++; mPop.Close() }).
					Content(Text("P2")))
			}
			return col
		}))
		spyPop := p.s5Wins[0]
		winPop.rt.produceFrame(true)
		if len(winPop.rt.presented.root.children) != 3 {
			t.Fatalf("expected 2 open popovers, got %d", len(winPop.rt.presented.root.children)-1)
		}
		mPop = app.OpenWindow(WindowOptions{Title: "MPop", Modal: WindowModalityApplication, Hidden: true, Width: 180, Height: 120}, emptyView())
		mPop.Activate()
		if pop2Open || !pop1Open || pop2Dismissed != 1 || pop1Dismissed != 0 || spyPop.modalBlocked {
			t.Fatalf("popover truncation failed: open=(%v,%v) dis=(%d,%d) blocked=%v",
				pop1Open, pop2Open, pop1Dismissed, pop2Dismissed, spyPop.modalBlocked)
		}
		winPop.rt.produceFrame(true)
		if len(winPop.rt.presented.root.children) != 2 {
			t.Fatalf("expected remaining first popover after produceFrame, got layers=%d", len(winPop.rt.presented.root.children)-1)
		}
		winPop.Close()

		// 2. Multi-pane split: first pane OnResizeEnd calls Hide() -> second pane must NOT receive OnResizeEnd.
		endsA, endsB := 0, 0
		var winSp *Window
		winSp = app.OpenWindow(WindowOptions{Title: "SplitWin", Width: 300, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(160).Child(
				Split("sp",
					Pane("a", nil).Size(120).MinSize(40).OnResizeEnd(func(*Cx, float32) {
						endsA++
						winSp.Hide()
					}),
					Pane("b", nil).MinSize(40).OnResizeEnd(func(*Cx, float32) {
						endsB++
					}),
				).Width(280).Height(100),
			)
		}))
		winSp.rt.produceFrame(true)
		divPt := stage1ElementCenter(t, winSp.rt, "root/sp/a-divider")
		phSp := (*platformHandler)(winSp.rt)
		phSp.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: divPt.X, Y: divPt.Y})
		phSp.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
		phSp.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: divPt.X + 20, Y: divPt.Y})

		mSp := app.OpenWindow(WindowOptions{Title: "MSp", Modal: WindowModalityApplication, Width: 180, Height: 120}, emptyView())
		if endsA != 1 || endsB != 0 || !winSp.rt.hidden {
			t.Fatalf("split pane Hide truncation failed: endsA=%d endsB=%d hidden=%v", endsA, endsB, winSp.rt.hidden)
		}
		mSp.Close()
		winSp.Close()

		// 3. Tray OnOpenChange panic in Phase B preserves Phase A's atomic
		// SetModalBlocked(true), releases the panicking tray's transitionDepth,
		// retains surviving window queues, and schedules one deduplicated
		// fallback drain that converges winT cleanly.
		p2 := &s5ModalPlat{}
		app2 := stage1NewApp(t, p2)
		defer app2.shutdown()

		winTPopOpen := true
		winTDismisses := 0
		winT := app2.OpenWindow(WindowOptions{Title: "WinT", Width: 240, Height: 160}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(240).Height(160).Column().Child(
				WebView("wv").Width(160).Height(60),
			)
			if winTPopOpen {
				col.Child(Popover("p").AnchorRect(Rect{X: 10, Y: 10, Width: 80, Height: 30}).
					OnDismiss(func(*Cx) {
						winTPopOpen = false
						winTDismisses++
					}).Content(Text("WinTPop")))
			}
			return col
		}))
		spyT := p2.s5Wins[0]
		winT.rt.produceFrame(true)

		tr, err := app2.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Root: emptyView(),
				OnOpenChange: func(open bool) {
					if !open {
						panic("tray-boom")
					}
				},
			},
		})
		must(t, err)
		tr.OpenPanel()

		spyT.blockedCalls = nil
		p2.posts = nil
		var caught any
		var mTray *Window
		func() {
			defer func() { caught = recover() }()
			mTray = app2.OpenWindow(WindowOptions{Title: "MTray", Modal: WindowModalityApplication, Width: 180, Height: 120}, emptyView())
		}()
		if caught != "tray-boom" || !slices.Equal(spyT.blockedCalls, []bool{true}) || !winT.rt.modalBlocked || !spyT.modalBlocked || len(p2.posts) != 1 {
			t.Fatalf("tray panic Phase A/B state mismatch: caught=%v blocked=%v rtBlk=%v spyBlk=%v posts=%d",
				caught, spyT.blockedCalls, winT.rt.modalBlocked, spyT.modalBlocked, len(p2.posts))
		}
		if app2.syncingModal || app2.modalSync.phaseBActive || app2.modalSync.burstDepth != 0 ||
			app2.modalSync.burstSteps != 0 || app2.modalSync.burstCapped || app2.modalSync.burstWarned ||
			!app2.modalSync.drainPosted || tr.panel.transitionDepth != 0 || tr.panel.pendingClose != nil ||
			!winT.rt.hasPendingModalSync() {
			t.Fatalf("tray panic left lock/queue state wrong: syncing=%v phaseB=%v depth=%d steps=%d cap=%v warn=%v posted=%v trans=%d pendingClose=%v q=(%v,%v)",
				app2.syncingModal, app2.modalSync.phaseBActive, app2.modalSync.burstDepth, app2.modalSync.burstSteps,
				app2.modalSync.burstCapped, app2.modalSync.burstWarned, app2.modalSync.drainPosted,
				tr.panel.transitionDepth, tr.panel.pendingClose != nil,
				winT.rt.hasPendingModalSync(), tr.panel.rt.hasPendingModalSync())
		}
		posts := slices.Clone(p2.posts)
		p2.posts = nil
		for _, fn := range posts {
			fn()
		}
		if app2.modalSync.drainPosted || winT.rt.hasPendingModalSync() || tr.panel.rt.hasPendingModalSync() ||
			winT.rt.pendingModalDismiss || winTPopOpen || winTDismisses != 1 ||
			len(winT.rt.lastHosts) != 1 || !winT.rt.lastHosts[0].Disabled {
			t.Fatalf("tray panic fallback failed to converge winT: posted=%v q=(%v,%v) pending=%v popOpen=%v dis=%d hosts=%+v",
				app2.modalSync.drainPosted, winT.rt.hasPendingModalSync(), tr.panel.rt.hasPendingModalSync(),
				winT.rt.pendingModalDismiss, winTPopOpen, winTDismisses, winT.rt.lastHosts)
		}
		if mTray == nil && len(app2.windows) > 1 {
			mTray = app2.windows[len(app2.windows)-1].handle
		}
		if mTray != nil {
			mTray.Close()
		}
		if !slices.Equal(spyT.blockedCalls, []bool{true, false}) || winT.rt.modalBlocked || spyT.modalBlocked || winT.rt.lastHosts[0].Disabled {
			t.Fatalf("winT failed to unblock cleanly after modal close: blocked=%v rtBlk=%v spyBlk=%v hostDisabled=%v",
				spyT.blockedCalls, winT.rt.modalBlocked, spyT.modalBlocked, winT.rt.lastHosts[0].Disabled)
		}
	})

	t.Run("WebViewTrayPanel_AcrossAppModalCloseAndReopen", func(t *testing.T) {
		p := &s5Plat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		tr, tpRT, _ := stage5Tray(t, app, newView(func(*Cx) Element {
			return Div().ID("root").Width(200).Height(140).Child(WebView("wv").Width(160).Height(80))
		}), nil)
		st := tpRT.hosts["root/wv"]
		if len(tpRT.lastHosts) != 1 || tpRT.lastHosts[0].Disabled || st == nil || st.lastSpec.Disabled {
			t.Fatalf("initial tray WebView state wrong: last=%+v host=%+v", tpRT.lastHosts, st)
		}

		p.panel.requests = 0
		m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 180, Height: 120}, emptyView())
		if tr.PanelOpen() || p.panel.requests != 0 || len(tpRT.lastHosts) != 1 || !tpRT.lastHosts[0].Disabled || !st.lastSpec.Disabled {
			t.Fatalf("modal open did not disable hidden tray host cleanly: open=%v req=%d last=%+v spec=%+v",
				tr.PanelOpen(), p.panel.requests, tpRT.lastHosts, st.lastSpec)
		}

		p.panel.requests = 0
		m.Close()
		if p.panel.requests != 0 {
			t.Fatalf("unblocking frozen tray sent unexpected RequestFrame: req=%d", p.panel.requests)
		}

		tr.OpenPanel()
		if !tr.PanelOpen() || tpRT.lastHosts[0].Disabled || st.lastSpec.Disabled {
			t.Fatalf("reopened tray kept disabled host: open=%v last=%+v spec=%+v",
				tr.PanelOpen(), tpRT.lastHosts, st.lastSpec)
		}
	})

	t.Run("ConvergeModalDismiss_PredicateTruncation_And_HiddenGuard", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		// 1. Busy modal sets pendingModalDismiss=true, then same callback calls W.Hide() -> zero hidden frame/request.
		p0Open1 := true
		sawPending := false
		var w1, m1 *Window
		w1 = app.OpenWindow(WindowOptions{Title: "HideInBusy", Width: 240, Height: 160}, &observedTestView{viewFunc: newView(func(*Cx) Element {
			col := Div().ID("root").Width(240).Height(160)
			if p0Open1 {
				col.Child(Popover("p0").AnchorRect(Rect{X: 10, Y: 10, Width: 140, Height: 60}).
					OnDismiss(func(*Cx) { p0Open1 = false }).
					Content(Div().ID("go").Focusable().Width(100).Height(32).OnKeyDown(func(*Cx, KeyEvent) bool {
						m1.Activate()
						sawPending = w1.rt.pendingModalDismiss
						w1.Hide()
						return true
					})))
			}
			return col
		})})
		spy1 := p.s5Wins[0]
		w1.rt.produceFrame(true)
		m1 = app.OpenWindow(WindowOptions{Title: "M1", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())

		goPt := stage1ElementCenter(t, w1.rt, "root/p0/go")
		ph1 := (*platformHandler)(w1.rt)
		ph1.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: goPt.X, Y: goPt.Y})
		ph1.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: goPt.X, Y: goPt.Y, Clicks: 1})
		ph1.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: goPt.X, Y: goPt.Y, Clicks: 1})
		w1.rt.produceFrame(true)
		if w1.rt.focus != "root/p0/go" || w1.rt.needsFrame {
			t.Fatalf("HideInBusy initial focus not settled: focus=%q nf=%v", w1.rt.focus, w1.rt.needsFrame)
		}

		spy1.frameRequests = 0
		genBefore := w1.rt.gen
		ph1.Key(platform.KeyEvent{Down: true, Key: "a"})
		if !sawPending || w1.rt.pendingModalDismiss || w1.rt.gen != genBefore {
			t.Fatalf("pendingModalDismiss/hide guard failed: sawPending=%v pending=%v gen=%d->%d",
				sawPending, w1.rt.pendingModalDismiss, genBefore, w1.rt.gen)
		}
		reqBefore := spy1.frameRequests
		w1.rt.convergeModalDismiss()
		if w1.rt.gen != genBefore || spy1.frameRequests != reqBefore {
			t.Fatalf("direct hidden convergeModalDismiss leaked frame/request: gen=%d->%d req=%d->%d",
				genBefore, w1.rt.gen, reqBefore, spy1.frameRequests)
		}
		m1.Close()

		// 2. Deferred busy dismissal converges inside convergeModalDismiss and truncates after top OnDismiss closes modal.
		p0Open2, p1Open, p2Open := true, false, false
		p1Dis, p2Dis := 0, 0
		var w2, m2 *Window
		w2 = app.OpenWindow(WindowOptions{Title: "TruncConverge", Width: 260, Height: 180}, newView(func(*Cx) Element {
			col := Div().ID("root").Width(260).Height(180)
			if p0Open2 {
				col.Child(Popover("p0").AnchorRect(Rect{X: 10, Y: 10, Width: 140, Height: 60}).
					OnDismiss(func(*Cx) { p0Open2 = false }).
					Content(Button("go", "Go").Width(100).Height(32).OnClick(func(cx *Cx) {
						p1Open, p2Open = true, true
						cx.Notify()
						m2.Activate()
					})))
			}
			if p1Open {
				col.Child(Popover("p1").AnchorRect(Rect{X: 10, Y: 80, Width: 90, Height: 40}).
					OnDismiss(func(*Cx) { p1Open = false; p1Dis++ }).
					Content(Text("P1")))
			}
			if p2Open {
				col.Child(Popover("p2").AnchorRect(Rect{X: 110, Y: 80, Width: 90, Height: 40}).
					OnDismiss(func(*Cx) { p2Open = false; p2Dis++; m2.Close() }).
					Content(Text("P2")))
			}
			return col
		}))
		w2.rt.produceFrame(true)
		m2 = app.OpenWindow(WindowOptions{Title: "M2", Modal: WindowModalityApplication, Hidden: true, Width: 160, Height: 100}, emptyView())

		goPt2 := stage1ElementCenter(t, w2.rt, "root/p0/go")
		ph2 := (*platformHandler)(w2.rt)
		ph2.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: goPt2.X, Y: goPt2.Y})
		ph2.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: goPt2.X, Y: goPt2.Y, Clicks: 1})
		ph2.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: goPt2.X, Y: goPt2.Y, Clicks: 1})
		if p2Open || !p1Open || p2Dis != 1 || p1Dis != 0 || w2.rt.pendingModalDismiss || w2.rt.isModalBlocked() {
			t.Fatalf("convergeModalDismiss predicate truncation failed: pOpen=(%v,%v) dis=(%d,%d) pending=%v blk=%v",
				p1Open, p2Open, p1Dis, p2Dis, w2.rt.pendingModalDismiss, w2.rt.isModalBlocked())
		}
	})

	t.Run("ModalSelfOnChangeEndHide_DisablesHiddenHostsWithoutRequestFrame", func(t *testing.T) {
		p := &s5ModalPlat{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		sliderEnds := 0
		var win *Window
		var spy *s5ModalWin
		win = app.OpenWindow(WindowOptions{Title: "SelfHideHost", Width: 260, Height: 180}, &observedTestView{viewFunc: newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(180).Column().Child(
				WebView("wv").Width(160).Height(80),
				Slider("sl", 25, 0, 100).Width(180).OnChangeEnd(func(*Cx, float32) {
					sliderEnds++
					win.Hide()
				}),
			)
		})})
		spy = p.s5Wins[0]
		win.rt.produceFrame(true)

		slPt := stage1ElementCenter(t, win.rt, "root/sl")
		ph := (*platformHandler)(win.rt)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X, Y: slPt.Y})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: slPt.X, Y: slPt.Y, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: slPt.X + 20, Y: slPt.Y})
		win.rt.produceFrame(true)

		spy.frameRequests = 0
		genBefore := win.rt.gen
		m := app.OpenWindow(WindowOptions{Title: "M", Modal: WindowModalityApplication, Width: 180, Height: 120}, emptyView())
		defer m.Close()

		if sliderEnds != 1 || !win.rt.hidden || !win.rt.modalBlocked || !spy.modalBlocked ||
			win.rt.gen != genBefore || !win.rt.needsFrame || (!win.rt.verifyNotify && spy.frameRequests != 0) ||
			len(win.rt.lastHosts) != 1 || !win.rt.lastHosts[0].Disabled || win.rt.lastHosts[0].Focus {
			t.Fatalf("self-hide in OnChangeEnd failed: ends=%d hidden=%v blk=(%v,%v) gen=%d->%d req=%d verifyNotify=%v nf=%v hosts=%+v",
				sliderEnds, win.rt.hidden, win.rt.modalBlocked, spy.modalBlocked, genBefore, win.rt.gen, spy.frameRequests, win.rt.verifyNotify, win.rt.needsFrame, win.rt.lastHosts)
		}
	})
}
