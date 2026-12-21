package ui

import (
	"encoding/json"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func stage1NewApp(t *testing.T, p platform.Platform) *App {
	t.Helper()
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(p, fonts)
	app.gpu = &fakeGPUBackend{}
	app.SetQuitOnLastWindowClosed(false)
	return app
}

type frameSpyWindow struct {
	fakeTrayPanelWindow
	frameRequests int
}

func (w *frameSpyWindow) RequestFrame() {
	w.frameRequests++
}

type frameSpyPlatform struct {
	fakeTrayPanelPlatform
	spyWins []*frameSpyWindow
}

func (p *frameSpyPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &frameSpyWindow{fakeTrayPanelWindow: fakeTrayPanelWindow{handler: h}}
	p.spyWins = append(p.spyWins, w)
	p.wins = append(p.wins, &w.fakeTrayPanelWindow)
	return w, nil
}

func stage1ElementCenter(t *testing.T, rt *windowRuntime, id string) Point {
	t.Helper()
	if rt == nil || rt.presented == nil {
		t.Fatalf("missing presented frame looking up %q", id)
	}
	n := rt.presented.byID.get(id)
	if n == nil {
		matchSuffix := func(cand *node, id string) bool {
			return cand != nil && len(cand.id) > len(id)+1 && cand.id[len(cand.id)-len(id)-1] == '/' && cand.id[len(cand.id)-len(id):] == id
		}
		for _, cand := range rt.presented.byID.over {
			if matchSuffix(cand, id) {
				n = cand
				break
			}
		}
		if n == nil {
			for _, cand := range rt.presented.byID.base {
				if matchSuffix(cand, id) {
					n = cand
					break
				}
			}
		}
	}
	if n == nil {
		t.Fatalf("element %q not found in presented frame", id)
	}
	g := rt.presented.window(n)
	vis := g.rect(n.bounds).Intersect(g.clip)
	if vis.Empty() {
		t.Fatalf("element %q is clipped out (%+v)", id, n.bounds)
	}
	return vis.Center()
}

func TestFrameStabilityNoUnboundRequestFrameAndPointerZeroAllocs(t *testing.T) {
	t.Run("InboundInputDefersRequestFrameAndPreservesContentLost", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		var labelVal Value[string]
		labelVal.Set("ready")
		var hoverVal Value[int]
		hoverSawRequests := -1
		downSawRequests := -1
		clickSawRequests := -1
		var frameDuringDown, frameDuringClick *frame
		var frameGenDuringDown, frameGenDuringClick uint64
		var staleDuringDown bool

		var winRT *windowRuntime
		win := app.OpenWindow(WindowOptions{Title: "Main", Width: 400, Height: 300}, newView(func(cx *Cx) Element {
			_ = hoverVal.Get(cx)
			return Div().ID("root").Width(400).Height(300).Column().Child(
				Div().ID("hover-box").Width(160).Height(40).
					OnPointerMove(func(cx *Cx, e PointerEvent) {
						if hoverSawRequests < 0 {
							hoverSawRequests = p.spyWins[0].frameRequests
							hoverVal.Set(1)
						}
					}),
				Div().ID("drag-box").Width(160).Height(40).
					OnDrag(func(cx *Cx, e DragEvent) {
						if e.Phase == DragStart {
							downSawRequests = p.spyWins[0].frameRequests
							winRT.markDirty()
							(*platformHandler)(winRT).Frame(platform.FrameInfo{ContentLost: true})
							frameDuringDown = winRT.presented
							frameGenDuringDown = winRT.gen
							staleDuringDown = winRT.visualStale
						}
					}),
				Div().ID("click-box").Width(160).Height(40).
					Child(Text(labelVal.Get(cx)).ID("click-lbl")).
					OnClick(func(cx *Cx) {
						clickSawRequests = p.spyWins[0].frameRequests
						labelVal.Set("clicked")
						frameDuringClick = winRT.presented
						frameGenDuringClick = winRT.gen
					}),
			)
		}))
		if win == nil {
			t.Fatal("OpenWindow failed")
		}
		winRT = win.rt
		spy := p.spyWins[0]
		winRT.produceFrame(true)
		initialFrame := winRT.presented
		if initialFrame == nil {
			t.Fatal("expected initial presented frame")
		}
		spy.frameRequests = 0

		// 1. Hover dirtying defers RequestFrame until safe exit.
		hoverPt := stage1ElementCenter(t, winRT, "root/hover-box")
		(*platformHandler)(winRT).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: hoverPt.X, Y: hoverPt.Y})
		if hoverSawRequests != 0 {
			t.Fatalf("RequestFrame leaked mid-hover: count=%d", hoverSawRequests)
		}
		if spy.frameRequests != 1 {
			t.Fatalf("RequestFrame count after hover safe exit = %d, want 1", spy.frameRequests)
		}
		if winRT.inInputDispatch() || winRT.isInputFrameLocked() {
			t.Fatal("input dispatch flags leaked past PointerMove exit")
		}
		(*platformHandler)(winRT).Frame(platform.FrameInfo{})
		spy.frameRequests = 0

		// 2. CapturePress + reentrant Frame(ContentLost: true) must stabilize
		// presented frame and preserve visualStale without mid-event RequestFrame.
		dragPt := stage1ElementCenter(t, winRT, "root/drag-box")
		(*platformHandler)(winRT).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dragPt.X, Y: dragPt.Y})
		spy.frameRequests = 0
		beforeDownFrame := winRT.presented
		beforeDownGen := winRT.gen
		(*platformHandler)(winRT).Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: dragPt.X, Y: dragPt.Y, Clicks: 1})
		if downSawRequests != 0 {
			t.Fatalf("RequestFrame leaked mid-CapturePress: count=%d", downSawRequests)
		}
		if frameDuringDown != beforeDownFrame || frameGenDuringDown != beforeDownGen {
			t.Fatalf("CapturePress mutated frame: gen %d->%d, frame same=%v", beforeDownGen, frameGenDuringDown, frameDuringDown == beforeDownFrame)
		}
		if !staleDuringDown || !winRT.visualStale {
			t.Fatal("ContentLost receipt lost across reentrant Frame during input")
		}
		if spy.frameRequests != 1 {
			t.Fatalf("RequestFrame count after CapturePress safe exit = %d, want 1", spy.frameRequests)
		}
		(*platformHandler)(winRT).Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: dragPt.X, Y: dragPt.Y, Clicks: 1})
		(*platformHandler)(winRT).Frame(platform.FrameInfo{})
		spy.frameRequests = 0

		// 3. NormalUp / OnClick mutates Value without mid-event frame swap or RequestFrame.
		btnPt := stage1ElementCenter(t, winRT, "root/click-box")
		(*platformHandler)(winRT).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: btnPt.X, Y: btnPt.Y})
		(*platformHandler)(winRT).Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
		(*platformHandler)(winRT).Frame(platform.FrameInfo{})
		if winRT.needsFrame {
			t.Fatalf("expected settled frame before NormalUp, got needsFrame=true paintOnly=%v animOnly=%v", winRT.paintOnly, winRT.animOnly)
		}
		beforeClickFrame := winRT.presented
		beforeClickGen := winRT.gen
		spy.frameRequests = 0
		(*platformHandler)(winRT).Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
		if clickSawRequests != 0 {
			t.Fatalf("RequestFrame leaked mid-NormalUp: count=%d", clickSawRequests)
		}
		if frameDuringClick != beforeClickFrame || frameGenDuringClick != beforeClickGen {
			t.Fatalf("NormalUp replaced hit frame mid-event: gen %d->%d", beforeClickGen, frameGenDuringClick)
		}
		if winRT.presented != beforeClickFrame || winRT.gen != beforeClickGen {
			t.Fatalf("NormalUp replaced frame at exit before Frame delivery: gen %d->%d", beforeClickGen, winRT.gen)
		}
		if spy.frameRequests != 1 {
			t.Fatalf("RequestFrame count after NormalUp safe exit = %d, want 1", spy.frameRequests)
		}

		// 4. Subsequent frame delivery applies pending ContentLost and clicked Value.
		(*platformHandler)(winRT).Frame(platform.FrameInfo{})
		if winRT.presented == beforeClickFrame || winRT.visualStale {
			t.Fatalf("delayed frame failed to settle: same=%v visualStale=%v", winRT.presented == beforeClickFrame, winRT.visualStale)
		}
		lbl := winRT.presented.byID.get("root/click-box/click-lbl")
		if lbl == nil || lbl.text != "clicked" {
			t.Fatalf("clicked label in settled frame = %+v, want text=%q", lbl, "clicked")
		}
	})

	t.Run("PointerMoveZeroHeapAllocs", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		win := app.OpenWindow(WindowOptions{Title: "Alloc", Width: 300, Height: 200}, newView(func(cx *Cx) Element {
			return Div().Width(300).Height(200)
		}))
		winRT := win.rt
		winRT.produceFrame(true)

		h := (*platformHandler)(winRT)
		h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 20})
		step := 0
		allocs := testing.AllocsPerRun(50, func() {
			x := float32(20 + (step & 1))
			step++
			h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: x, Y: 20})
		})
		if allocs != 0 {
			t.Fatalf("steady PointerMove allocated %.2f times per call, want 0", allocs)
		}
	})

	t.Run("InputCallbackPanicSkipsSafeExitAndRestoresState", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		shouldPanic := true
		var clicks int
		var winRT *windowRuntime
		win := app.OpenWindow(WindowOptions{Title: "Panic", Width: 300, Height: 200}, newView(func(cx *Cx) Element {
			return Div().ID("root").Width(300).Height(200).Child(
				Button("btn", "Boom").Width(120).Height(40).OnClick(func(cx *Cx) {
					if shouldPanic {
						winRT.markDirty()
						winRT.pendingModalDismiss = true
						panic("simulated input panic")
					}
					clicks++
				}),
			)
		}))
		winRT = win.rt
		spy := p.spyWins[0]
		winRT.produceFrame(true)
		spy.frameRequests = 0
		pt := stage1ElementCenter(t, winRT, "root/btn")

		h := (*platformHandler)(winRT)
		h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		spy.frameRequests = 0

		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Fatal("expected panic from OnClick")
				}
			}()
			h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		}()

		if spy.frameRequests != 0 {
			t.Fatalf("panic path ran safe-exit RequestFrame: count=%d", spy.frameRequests)
		}
		if winRT.inInputDispatch() || winRT.isInputFrameLocked() || winRT.deferredInputFrame || winRT.pendingModalDismiss || winRT.inputExitPhase != inputExitIdle {
			t.Fatalf("panic left dirty dispatch flags: depth=%d hitLock=%v defer=%v modal=%v exitPhase=%d",
				winRT.inputDispatchDepth, winRT.inputHitLocked, winRT.deferredInputFrame, winRT.pendingModalDismiss, winRT.inputExitPhase)
		}

		// Subsequent normal click still works cleanly.
		shouldPanic = false
		h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		if clicks != 1 {
			t.Fatalf("clicks after panic recovery = %d, want 1", clicks)
		}
	})
}

func TestFrameStabilityTrayDelayedFitMeasureOnOpen(t *testing.T) {
	p := &frameSpyPlatform{}
	app := stage1NewApp(t, p)

	var itemCount Value[int]
	itemCount.Set(1)

	var openEvents []bool
	var showsInsideClick, requestsInsideClick int
	var openStateInsideClick, frameSwappedInsideClick bool

	var tr *Tray
	panelView := newView(func(cx *Cx) Element {
		n := itemCount.Get(cx)
		col := Div().ID("panel-root").Width(300).Column().Padding(8).Gap(4).Child(
			Button("reopen-btn", "Reopen Taller").Height(32).OnClick(func(cx *Cx) {
				beforeFrame := tr.panel.rt.presented
				beforeGen := tr.panel.rt.gen
				itemCount.Set(5)
				tr.ClosePanel()
				tr.OpenPanel()
				fp := p.panels[0]
				showsInsideClick = len(fp.shows)
				requestsInsideClick = fp.requests
				openStateInsideClick = tr.PanelOpen()
				frameSwappedInsideClick = tr.panel.rt.presented != beforeFrame || tr.panel.rt.gen != beforeGen
			}),
		)
		for i := range n {
			col.Child(Div().Height(24).Child(Text("row-" + string(rune('a'+i)))))
		}
		return col
	})

	var err error
	tr, err = app.NewTray(TrayOptions{
		Icon: trayIcon(),
		Panel: &TrayPanelOptions{
			Width:        300,
			Height:       420,
			FitContent:   true,
			OnOpenChange: func(open bool) { openEvents = append(openEvents, open) },
			Root:         panelView,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Open once with 1 item to establish fitted height H1.
	tr.OpenPanel()
	fp := p.panels[0]
	if len(fp.showSizes) != 1 || fp.showSizes[0].H >= 200 {
		t.Fatalf("initial FitContent ShowAtTray sizes = %+v", fp.showSizes)
	}
	h1 := fp.showSizes[0].H
	initialShows := len(fp.shows)

	// Measure target taller height H2 expectation by resetting items cleanly if needed,
	// or verifying H2 > H1 after safe exit completes.
	pt := stage1ElementCenter(t, tr.panel.rt, "panel-root/reopen-btn")
	h := (*platformHandler)(tr.panel.rt)
	h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
	h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
	fp.requests = 0
	h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})

	if showsInsideClick != initialShows {
		t.Fatalf("ShowAtTray fired prematurely inside OnClick: got %d shows, want %d", showsInsideClick, initialShows)
	}
	if requestsInsideClick != 0 {
		t.Fatalf("RequestFrame leaked inside OnClick: %d", requestsInsideClick)
	}
	if openStateInsideClick {
		t.Fatal("PanelOpen turned true prematurely inside OnClick before FitContent measurement")
	}
	if frameSwappedInsideClick {
		t.Fatal("panel replaced hit frame synchronously inside OnClick")
	}

	if !tr.PanelOpen() {
		t.Fatal("panel failed to reopen at input safe exit")
	}
	if len(fp.shows) != initialShows+1 {
		t.Fatalf("ShowAtTray count after safe exit = %d, want %d", len(fp.shows), initialShows+1)
	}
	h2 := fp.showSizes[len(fp.showSizes)-1].H
	if h2 <= h1+40 {
		t.Fatalf("safe-exit FitContent measurement used stale height: H1=%v -> H2=%v (sizes=%+v)", h1, h2, fp.showSizes)
	}
	if len(openEvents) != 3 || !openEvents[0] || openEvents[1] || !openEvents[2] {
		t.Fatalf("OnOpenChange sequence = %v, want [true false true]", openEvents)
	}
	if tr.panel.rt.frozenTrayPanel() {
		t.Fatal("stale ClosePanel froze panel despite subsequent OpenPanel")
	}
}

func TestFrameStabilityTrayPendingOpenCancelAndBusyClose(t *testing.T) {
	setup := func(t *testing.T, onAction func(cx *Cx, tr *Tray, rt *windowRuntime, trigger *Ref, dirty *Value[int], dismissCount *int)) (
		app *App, tr *Tray, fp *fakeTrayPanel, openEvents *[]bool, dismissCount *int,
	) {
		t.Helper()
		p := &frameSpyPlatform{}
		app = stage1NewApp(t, p)

		var dirty Value[int]
		var trigger Ref
		var events []bool
		dismisses := 0
		popOpen := true

		view := newView(func(cx *Cx) Element {
			v := dirty.Get(cx)
			col := Div().ID("root").Width(280).Height(200).Column().Padding(8).Child(
				Text("v=" + string(rune('0'+v))).ID("state-txt"),
			)
			if popOpen {
				col.Child(Popover("pop").AnchorRect(Rect{X: 10, Y: 40, Width: 200, Height: 80}).
					OnDismiss(func(*Cx) {
						popOpen = false
						dismisses++
					}).
					Content(
						Button("act-btn", "Act").Ref(&trigger).Height(32).OnClick(func(cx *Cx) {
							onAction(cx, tr, tr.panel.rt, &trigger, &dirty, &dismisses)
						}),
					))
			}
			return col
		})

		var err error
		tr, err = app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:        280,
				Height:       320,
				FitContent:   true,
				OnOpenChange: func(open bool) { events = append(events, open) },
				Root:         view,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
		return app, tr, p.panels[0], &events, &dismisses
	}

	triggerClick := func(t *testing.T, rt *windowRuntime, id string) {
		t.Helper()
		pt := stage1ElementCenter(t, rt, id)
		h := (*platformHandler)(rt)
		h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
		h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
	}

	t.Run("CloseThenOpenThenClose", func(t *testing.T) {
		_, tr, fp, openEvents, dismisses := setup(t, func(_ *Cx, tr *Tray, _ *windowRuntime, _ *Ref, dirty *Value[int], _ *int) {
			dirty.Set(1)
			tr.ClosePanel()
			tr.OpenPanel()
			tr.ClosePanel()
		})
		triggerClick(t, tr.panel.rt, "act-btn")

		if tr.PanelOpen() {
			t.Fatal("panel unexpectedly reopened after Close->Open->Close")
		}
		if len(fp.shows) != 1 {
			t.Fatalf("ghost ShowAtTray calls = %d, want 1", len(fp.shows))
		}
		if len(*openEvents) != 2 || !(*openEvents)[0] || (*openEvents)[1] {
			t.Fatalf("OnOpenChange = %v, want [true false]", *openEvents)
		}
		if *dismisses != 1 {
			t.Fatalf("layer dismiss count = %d, want 1", *dismisses)
		}
		if !tr.panel.rt.frozenTrayPanel() || tr.panel.rt.needsFrame {
			t.Fatalf("close freeze/flush incomplete: frozen=%v needsFrame=%v", tr.panel.rt.frozenTrayPanel(), tr.panel.rt.needsFrame)
		}
	})

	t.Run("CloseThenOpenThenToggle", func(t *testing.T) {
		_, tr, fp, openEvents, dismisses := setup(t, func(_ *Cx, tr *Tray, _ *windowRuntime, _ *Ref, dirty *Value[int], _ *int) {
			dirty.Set(2)
			tr.ClosePanel()
			tr.OpenPanel()
			tr.TogglePanel() // cancels logical pendingOpen
		})
		triggerClick(t, tr.panel.rt, "act-btn")

		if tr.PanelOpen() {
			t.Fatal("panel reopened after TogglePanel canceled pendingOpen")
		}
		if len(fp.shows) != 1 {
			t.Fatalf("ghost ShowAtTray calls = %d, want 1", len(fp.shows))
		}
		if len(*openEvents) != 2 || !(*openEvents)[0] || (*openEvents)[1] {
			t.Fatalf("OnOpenChange = %v, want [true false]", *openEvents)
		}
		if *dismisses != 1 {
			t.Fatalf("layer dismiss count = %d, want 1", *dismisses)
		}
		if !tr.panel.rt.frozenTrayPanel() || tr.panel.rt.needsFrame {
			t.Fatalf("close freeze/flush incomplete after toggle cancel: frozen=%v needsFrame=%v", tr.panel.rt.frozenTrayPanel(), tr.panel.rt.needsFrame)
		}
	})

	t.Run("CloseThenOpenThenDestroy", func(t *testing.T) {
		_, tr, fp, openEvents, _ := setup(t, func(_ *Cx, tr *Tray, _ *windowRuntime, _ *Ref, dirty *Value[int], _ *int) {
			dirty.Set(3)
			tr.ClosePanel()
			tr.OpenPanel()
			tr.Close()
		})
		panelRT := tr.panel.rt
		triggerClick(t, panelRT, "act-btn")

		if len(fp.shows) != 1 {
			t.Fatalf("ghost ShowAtTray after Destroy = %d, want 1", len(fp.shows))
		}
		if len(*openEvents) != 2 || !(*openEvents)[0] || (*openEvents)[1] {
			t.Fatalf("OnOpenChange after Destroy = %v, want [true false]", *openEvents)
		}
	})

	t.Run("BusyInputCloseDefersResetAndFreezeUntilSafeExit", func(t *testing.T) {
		var needsFrameInsideClick, pendingCloseInsideClick bool
		var dismissesInsideClick int
		_, tr, fp, _, dismisses := setup(t, func(_ *Cx, tr *Tray, rt *windowRuntime, _ *Ref, dirty *Value[int], curDismisses *int) {
			dirty.Set(4)
			tr.ClosePanel()
			needsFrameInsideClick = rt.needsFrame
			pendingCloseInsideClick = tr.panel.pendingClose != nil && tr.panel.pendingClose.closeGen == tr.panel.closeGen
			dismissesInsideClick = *curDismisses
		})
		rt := tr.panel.rt
		triggerClick(t, rt, "act-btn")

		if !needsFrameInsideClick || !pendingCloseInsideClick {
			t.Fatalf("busy ClosePanel cleared needsFrame or skipped deferral mid-input: needsFrame=%v pendingClose=%v",
				needsFrameInsideClick, pendingCloseInsideClick)
		}
		if dismissesInsideClick != 0 {
			t.Fatalf("dismissAllLayers flushed mid-input: %d", dismissesInsideClick)
		}
		if len(fp.shows) != 1 || *dismisses != 1 {
			t.Fatalf("safe exit close settle unexpected: shows=%d dismisses=%d", len(fp.shows), *dismisses)
		}
		if !rt.frozenTrayPanel() || rt.needsFrame || tr.panel.pendingClose != nil {
			t.Fatalf("close not settled at safe exit: frozen=%v needsFrame=%v pendingClose=%+v",
				rt.frozenTrayPanel(), rt.needsFrame, tr.panel.pendingClose)
		}
	})
}

func TestFrameStabilityModalConvergenceInsideInputCallback(t *testing.T) {
	p := &frameSpyPlatform{}
	app := stage1NewApp(t, p)

	pop1Open := true
	pop2Open := false
	var pop1Dismissed, pop2Dismissed bool
	var blockedInsideClick, frameStableInsideClick, pendingModalMidClick bool
	var requestsInsideClick int
	var modalWin *Window
	var parentWin *Window
	var parentRT *windowRuntime

	parentWin = app.OpenWindow(WindowOptions{Title: "Parent", Width: 400, Height: 300}, newView(func(cx *Cx) Element {
		col := Div().ID("root").Width(400).Height(300)
		if pop1Open {
			col.Child(Popover("pop1").AnchorRect(Rect{X: 10, Y: 40, Width: 200, Height: 120}).
				OnDismiss(func(*Cx) {
					pop1Open = false
					pop1Dismissed = true
					pop2Open = true
				}).
				Content(
					Button("open-modal", "Open Modal").Width(140).Height(40).OnClick(func(cx *Cx) {
						beforeFrame := parentRT.presented
						beforeGen := parentRT.gen
						modalWin = app.OpenWindow(WindowOptions{Title: "Modal", Width: 240, Height: 160, Kind: WindowKindDialog, Modal: WindowModalityWindow, Parent: parentWin}, emptyView())
						blockedInsideClick = parentRT.isModalBlocked()
						pendingModalMidClick = parentRT.pendingModalDismiss
						frameStableInsideClick = parentRT.presented == beforeFrame && parentRT.gen == beforeGen
						requestsInsideClick = p.spyWins[0].frameRequests
					}),
				))
		}
		if pop2Open {
			col.Child(Popover("pop2").AnchorRect(Rect{X: 130, Y: 180, Width: 100, Height: 30}).
				OnDismiss(func(*Cx) { pop2Open = false; pop2Dismissed = true }).
				Content(Text("Pop2")))
		}
		return col
	}))
	if parentWin == nil {
		t.Fatal("OpenWindow failed")
	}
	parentRT = parentWin.rt
	spy := p.spyWins[0]
	parentRT.produceFrame(true)

	pt := stage1ElementCenter(t, parentRT, "open-modal")
	h := (*platformHandler)(parentRT)
	h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
	h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
	if pop1Dismissed || pop2Dismissed {
		t.Fatalf("PointerDown inside Popover closed layers prematurely: pop1=%v pop2=%v", pop1Dismissed, pop2Dismissed)
	}
	spy.frameRequests = 0
	h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})

	if modalWin == nil || !blockedInsideClick || !pendingModalMidClick {
		t.Fatalf("modal block/pending dismissal not active mid-callback: modal=%v blocked=%v pendingMid=%v",
			modalWin != nil, blockedInsideClick, pendingModalMidClick)
	}
	if !frameStableInsideClick || requestsInsideClick != 0 {
		t.Fatalf("modal interrupt mutated hit frame or issued RequestFrame mid-callback: stable=%v req=%d",
			frameStableInsideClick, requestsInsideClick)
	}
	if !pop1Dismissed || !pop2Dismissed || parentRT.pendingModalDismiss {
		t.Fatalf("safe exit did not converge multi-layer modal dismissal: pop1=%v pop2=%v pending=%v",
			pop1Dismissed, pop2Dismissed, parentRT.pendingModalDismiss)
	}
	if !parentRT.isModalBlocked() {
		t.Fatal("parent lost modal block after convergence")
	}
}

func TestFrameStabilityFrozenTrayAgentBusyReject(t *testing.T) {
	setupFrozenTray := func(t *testing.T) (*Headless, *windowRuntime, *Tray, *int) {
		t.Helper()
		clicks := 0
		h := headless(t, emptyView())
		var tray *Tray
		var err error
		h.Run(func(a *App) {
			a.SetAgentHiddenWindowCapability(Mutate)
			tray, err = a.NewTray(TrayOptions{
				Icon: trayIcon(),
				Panel: &TrayPanelOptions{
					Root: newView(func(cx *Cx) Element {
						return Button("btn", "Run").OnClick(func(cx *Cx) {
							clicks++
						})
					}),
				},
			})
		})
		must(t, err)
		must(t, h.OpenTrayPanel(0))
		th, err := h.TrayPanelWindow(0)
		must(t, err)
		h.Run(func(*App) { tray.ClosePanel() })
		if !th.w.frozenTrayPanel() {
			t.Fatal("expected frozen tray panel")
		}
		return th, th.w, tray, &clicks
	}

	invokeSyncAct := func(w *windowRuntime) agent.Response {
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
			Target: "btn",
			Op:     agent.OpActivate,
		})
		s.handle(agent.Request{ID: 1, Method: "act", Params: raw})
		return out
	}

	t.Run("RejectsWhileInputBusyBeforeActionAndFlush", func(t *testing.T) {
		th, w, _, clicks := setupFrozenTray(t)
		var resp agent.Response
		var beforeGen, afterGen uint64
		var needsFrame bool
		th.do(func() {
			beforeGen = w.gen
			w.inputDispatchDepth = 1
			w.inputHitLocked = true
			w.needsFrame = true
			resp = invokeSyncAct(w)
			w.inputDispatchDepth = 0
			w.inputHitLocked = false
			afterGen = w.gen
			needsFrame = w.needsFrame
		})

		if resp.Error == nil || resp.Error.Code != agent.ErrFailed {
			t.Fatalf("response = %+v, want ErrFailed", resp)
		}
		if *clicks != 0 || afterGen != beforeGen || !needsFrame {
			t.Fatalf("busy agent act leaked action/flush/freeze: clicks=%d gen=%d->%d needsFrame=%v",
				*clicks, beforeGen, afterGen, needsFrame)
		}
	})

	t.Run("RejectsWhileProducingFrameBeforeActionAndFlush", func(t *testing.T) {
		th, w, _, clicks := setupFrozenTray(t)
		var resp agent.Response
		var beforeGen, afterGen uint64
		var needsFrame bool
		th.do(func() {
			beforeGen = w.gen
			w.framePhase = framePreCommit
			w.needsFrame = true
			resp = invokeSyncAct(w)
			w.framePhase = frameIdle
			afterGen = w.gen
			needsFrame = w.needsFrame
		})

		if resp.Error == nil || resp.Error.Code != agent.ErrFailed {
			t.Fatalf("response = %+v, want ErrFailed", resp)
		}
		if *clicks != 0 || afterGen != beforeGen || !needsFrame {
			t.Fatalf("producingFrame agent act leaked action/flush/freeze: clicks=%d gen=%d->%d needsFrame=%v",
				*clicks, beforeGen, afterGen, needsFrame)
		}
	})
}

func TestFrameStabilityHotStructSizesUnchanged(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size check")
	}
	if got := unsafe.Sizeof(nodeBuild{}); got != 872 {
		t.Fatalf("unsafe.Sizeof(nodeBuild{}) = %d, want 872", got)
	}
	if got := unsafe.Sizeof(DivElement{}); got != 992 {
		t.Fatalf("unsafe.Sizeof(DivElement{}) = %d, want 992", got)
	}
	if got := unsafe.Sizeof(Style{}); got != 312 {
		t.Fatalf("unsafe.Sizeof(Style{}) = %d, want 312", got)
	}
	if frameMetricsEnabled {
		return
	}
	if got := unsafe.Sizeof(node{}); got != 232 {
		t.Fatalf("unsafe.Sizeof(node{}) = %d, want 232", got)
	}
	if got := unsafe.Sizeof(elemState{}); got != 160 {
		t.Fatalf("unsafe.Sizeof(elemState{}) = %d, want 160", got)
	}
}
