package ui

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type countedFileHandle struct {
	name   string
	closes int
}

func (f *countedFileHandle) Name() string                       { return f.name }
func (f *countedFileHandle) MIMEType() string                   { return "text/plain" }
func (f *countedFileHandle) Size() int64                        { return 4 }
func (f *countedFileHandle) Path() string                       { return "" }
func (f *countedFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, io.EOF }
func (f *countedFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, io.ErrUnexpectedEOF }
func (f *countedFileHandle) Close() error {
	f.closes++
	return nil
}

type occlusionSpyWindow struct {
	frameSpyWindow
	occludedNow bool
}

func (w *occlusionSpyWindow) Occluded() bool               { return w.occludedNow }
func (w *occlusionSpyWindow) StartOcclusionRetries()       {}
func (w *occlusionSpyWindow) SetModalBlocked(blocked bool) {}

type occlusionSpyPlatform struct {
	fakeTrayPanelPlatform
	spy *occlusionSpyWindow
}

func (p *occlusionSpyPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &occlusionSpyWindow{
		frameSpyWindow: frameSpyWindow{fakeTrayPanelWindow: fakeTrayPanelWindow{handler: h}},
	}
	p.spy = w
	p.wins = append(p.wins, &w.fakeTrayPanelWindow)
	return w, nil
}

type modalSpyPlatformWindow struct {
	fakeTrayPanelWindow
	onModalBlocked func(blocked bool)
	modalCalls     []bool
	commits        int
}

func (w *modalSpyPlatformWindow) SetModalBlocked(blocked bool) {
	w.modalCalls = append(w.modalCalls, blocked)
	if w.onModalBlocked != nil {
		w.onModalBlocked(blocked)
	}
}

func (w *modalSpyPlatformWindow) ModalAttention() {}

func (w *modalSpyPlatformWindow) CommitComposition() {
	w.commits++
}

type modalSpyPlatform struct {
	fakeTrayPanelPlatform
	nextHook func(*modalSpyPlatformWindow)
	spyWins  []*modalSpyPlatformWindow
}

func (p *modalSpyPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w := &modalSpyPlatformWindow{
		fakeTrayPanelWindow: fakeTrayPanelWindow{handler: h},
	}
	if p.nextHook != nil {
		p.nextHook(w)
		p.nextHook = nil
	}
	p.spyWins = append(p.spyWins, w)
	p.wins = append(p.wins, &w.fakeTrayPanelWindow)
	return w, nil
}

func TestInputQueueCausalityAndPreHitOrder(t *testing.T) {
	t.Run("QueueReplayOrderWithNestedInterruptAndNewInput", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		var trace []string
		var winRT *windowRuntime
		tray, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:      200,
				FitContent: true,
				OnOpenChange: func(open bool) {
					trace = append(trace, fmt.Sprintf("Interrupt:trayOpen(%v)", open))
				},
				Root: newView(func(*Cx) Element {
					return Div().ID("panel").Width(200).Height(90)
				}),
			},
		})
		if err != nil {
			t.Fatalf("NewTray: %v", err)
		}
		defer tray.Close()

		armedOuter := false
		bQueuedD := false
		var bPt, cPt, dPt Point

		win := app.OpenWindow(WindowOptions{Title: "Main", Width: 400, Height: 300}, newView(func(*Cx) Element {
			return Div().ID("root").Width(400).Height(300).Column().Child(
				Div().ID("a").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "Outer:A")
					if armedOuter {
						armedOuter = false
						ph := (*platformHandler)(winRT)
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: cPt.X, Y: cPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: cPt.X, Y: cPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
						if len(winRT.pendingInputs) != 4 {
							t.Fatalf("expected 4 queued pointer inputs mid-callback, got %d", len(winRT.pendingInputs))
						}
						if len(trace) != 1 {
							t.Fatalf("queued inputs ran eagerly during outer callback: trace=%v", trace)
						}
					}
				}),
				Div().ID("b").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "Replay:B")
					if !bQueuedD {
						bQueuedD = true
						tray.OpenPanel()
						ph := (*platformHandler)(winRT)
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: dPt.X, Y: dPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: dPt.X, Y: dPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					}
				}),
				Div().ID("c").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "Replay:C")
				}),
				Div().ID("d").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "Replay:D")
				}),
			)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		aPt := stage1ElementCenter(t, winRT, "root/a")
		bPt = stage1ElementCenter(t, winRT, "root/b")
		cPt = stage1ElementCenter(t, winRT, "root/c")
		dPt = stage1ElementCenter(t, winRT, "root/d")

		ph := (*platformHandler)(winRT)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		armedOuter = true
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})

		want := []string{
			"Outer:A",
			"Replay:B",
			"Interrupt:trayOpen(true)",
			"Replay:C",
			"Replay:D",
		}
		if !slices.Equal(trace, want) {
			t.Fatalf("replay order mismatch:\ngot:  %v\nwant: %v", trace, want)
		}
		if len(winRT.pendingInputs) != 0 || winRT.inputExitPhase != inputExitIdle || winRT.inInputDispatch() {
			t.Fatalf("queue/dispatch state leaked: pending=%d exitPhase=%d depth=%d",
				len(winRT.pendingInputs), winRT.inputExitPhase, winRT.inputDispatchDepth)
		}
	})

	t.Run("PointerUpFlushBeforeQueuedPointerDown", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		var trace []string
		var winRT *windowRuntime
		var aPt, bPt Point
		var dirty Value[int]

		win := app.OpenWindow(WindowOptions{Title: "Main", Width: 400, Height: 300}, newView(func(cx *Cx) Element {
			v := dirty.Get(cx)
			return Div().ID("root").Width(400).Height(300).Column().Child(
				Div().ID("a").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, fmt.Sprintf("ClickA(v=%d)", v))
					ph := (*platformHandler)(winRT)
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					if len(trace) != 1 {
						t.Fatalf("B executed out-of-order inside A click: trace=%v", trace)
					}
				}),
				Div().ID("b").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, fmt.Sprintf("ClickB(v=%d)", v))
				}),
			)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		aPt = stage1ElementCenter(t, winRT, "root/a")
		bPt = stage1ElementCenter(t, winRT, "root/b")

		ph := (*platformHandler)(winRT)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		dirty.Set(1)
		winRT.discreteInputPending = true
		p.spyWins[0].frameRequests = 0

		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})

		want := []string{"ClickA(v=1)", "ClickB(v=1)"}
		if !slices.Equal(trace, want) {
			t.Fatalf("flush + queue causality mismatch: got %v, want %v", trace, want)
		}
		if len(winRT.pendingInputs) != 0 {
			t.Fatalf("pendingInputs not drained: %d", len(winRT.pendingInputs))
		}
	})

	t.Run("IdleZeroQueueAllocAndBusySkipsWakeVisualUntilReplay", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		win := app.OpenWindow(WindowOptions{Title: "ZeroAlloc", Width: 200, Height: 120}, newView(func(*Cx) Element {
			return Div().Width(200).Height(120)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		ph := (*platformHandler)(rt)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 20})
		step := 0
		allocs := testing.AllocsPerRun(50, func() {
			x := float32(20 + (step & 1))
			step++
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: x, Y: 20})
		})
		if allocs != 0 {
			t.Fatalf("idle PointerMove allocated %.1f times/op, want 0", allocs)
		}
		if rt.pendingInputs != nil {
			t.Fatalf("idle path allocated pendingInputs slice: cap=%d", cap(rt.pendingInputs))
		}

		p2 := &occlusionSpyPlatform{}
		app2 := stage1NewApp(t, p2)
		win2 := app2.OpenWindow(WindowOptions{Title: "W", Width: 200, Height: 120}, newView(func(*Cx) Element {
			return Div().ID("box").Width(100).Height(50)
		}))
		defer win2.Close()
		rt2 := win2.rt
		rt2.produceFrame(true)
		p2.spy.occludedNow = true
		rt2.visualStale = true
		p2.spy.frameRequests = 0

		// While busy, enqueue does NOT trigger RequestFrame or occlusion wake retries.
		rt2.inputDispatchDepth = 1
		rt2.inputHitLocked = true
		(*platformHandler)(rt2).Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 10, Y: 10})
		if p2.spy.frameRequests != 0 || rt2.cancelOcclusionRetry != nil || len(rt2.pendingInputs) != 1 {
			t.Fatalf("busy enqueue triggered side effects: reqs=%d retry=%v len=%d",
				p2.spy.frameRequests, rt2.cancelOcclusionRetry != nil, len(rt2.pendingInputs))
		}
		rt2.inputDispatchDepth = 0
		rt2.inputHitLocked = false
		rt2.stopOcclusionRetries()
		rt2.dropPendingInputs()
	})
}

func TestInputQueueHideGenerationAndFlushAbortABA(t *testing.T) {
	t.Run("HideInvalidatesStaleQueuedInputsAcrossActivate", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		var trace []string
		var winRT *windowRuntime
		var bPt, cPt Point

		win := app.OpenWindow(WindowOptions{Title: "ABA", Width: 400, Height: 300}, newView(func(*Cx) Element {
			return Div().ID("root").Width(400).Height(300).Column().Child(
				Div().ID("a").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "Outer:A")
					ph := (*platformHandler)(winRT)
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					ph.Scroll(platform.ScrollEvent{X: bPt.X, Y: bPt.Y, DY: 24, Precise: true})
					ph.Text("stale")

					winRT.handle.Hide()
					winRT.handle.Activate()

					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: cPt.X, Y: cPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: cPt.X, Y: cPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				}),
				Div().ID("b").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "Stale:B")
				}),
				Div().ID("c").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "Fresh:C")
				}),
			)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		aPt := stage1ElementCenter(t, winRT, "root/a")
		bPt = stage1ElementCenter(t, winRT, "root/b")
		cPt = stage1ElementCenter(t, winRT, "root/c")

		ph := (*platformHandler)(winRT)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})

		want := []string{"Outer:A", "Fresh:C"}
		if !slices.Equal(trace, want) {
			t.Fatalf("Hide -> Activate ABA isolation failed: got %v, want %v", trace, want)
		}
	})

	t.Run("FlushAbortHideThenActivatePreservesNewGesture", func(t *testing.T) {
		step := 0
		s1Clicks := 0
		s2Clicks := 0
		errs := 0
		var s2Pt Point
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Width(300).Height(200).Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyF5 {
					step = 1
					return true
				}
				return false
			})
			if step == 0 {
				return col.Child(
					Div().ID("s1").Width(100).Height(40).OnClick(func(*Cx) { s1Clicks++ }),
					Div().ID("s2").Width(100).Height(40).OnClick(func(*Cx) { s2Clicks++ }),
				)
			}
			return col.Child(Div().ID("dup"), Div().ID("dup"))
		})
		h := headless(t, v)

		h.do(func() {
			s1Pt := elementCenter(t, h.w, "root/s1")
			s2Pt = elementCenter(t, h.w, "root/s2")
			h.app.OnError(func(error) {
				errs++
				step = 0
				h.Window().Hide()
				h.Window().Activate()
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: s2Pt.X, Y: s2Pt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			})

			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: s1Pt.X, Y: s1Pt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			sendDiscreteKey(h.w, "f5", 0, false)
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: s1Pt.X, Y: s1Pt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})

			if errs != 1 || s1Clicks != 0 || h.w.hidden || h.w.captureID() != "root/s2" {
				t.Fatalf("flush Hide -> Activate damaged new S2 gesture: errs=%d s1=%d hidden=%v capture=%q",
					errs, s1Clicks, h.w.hidden, h.w.captureID())
			}
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: s2Pt.X, Y: s2Pt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			if s2Clicks != 1 || h.w.captureID() != "" {
				t.Fatalf("S2 click failed after preserving post-Activate gesture: s2=%d capture=%q", s2Clicks, h.w.captureID())
			}
		})
	})

	t.Run("ClosingRejectsAllNewInputsAndClosesDropPackage", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		clicks := 0
		win := app.OpenWindow(WindowOptions{Title: "Closing", Width: 300, Height: 200}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200).Child(
				Div().ID("btn").Width(100).Height(40).OnClick(func(*Cx) { clicks++ }),
			)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		btnPt := stage1ElementCenter(t, rt, "root/btn")
		rt.unblockingForClose = true
		ph := (*platformHandler)(rt)

		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		if ph.Key(platform.KeyEvent{Down: true, Key: "enter"}) {
			t.Fatal("closing window must reject KeyDown with false")
		}
		if ph.Key(platform.KeyEvent{Down: false, Key: "enter"}) {
			t.Fatal("closing window must reject KeyUp with false")
		}
		ph.Scroll(platform.ScrollEvent{X: btnPt.X, Y: btnPt.Y, DY: 20, Precise: true})
		ph.Text("ignored")
		fh := &countedFileHandle{name: "drop.txt"}
		if op := rt.externalDragDrop(btnPt, DataFormatFiles, DropCopy, FilesPackage(fh)); op != DropNone {
			t.Fatalf("closing window ExternalDragDrop = %v, want DropNone", op)
		}
		if clicks != 0 || len(rt.pendingInputs) != 0 || fh.closes != 1 {
			t.Fatalf("closing window leaked execution/queue/package close: clicks=%d pending=%d closes=%d",
				clicks, len(rt.pendingInputs), fh.closes)
		}
	})
}

func TestInputQueuePointerCancelSemantics(t *testing.T) {
	t.Run("CallbackCancelStopsTitleBarMoveAndDoubleClick", func(t *testing.T) {
		for _, doubleClick := range []bool{false, true} {
			var h *Headless
			armHoverCancel := false
			armDndCancel := false
			leaves := 0
			h = NewHeadless(newView(func(*Cx) Element {
				return Div().ID("root").Width(300).Height(200).Column().Child(
					Div().ID("headerWrap").Width(270).Height(40).
						OnPointerLeave(func(*Cx) {
							leaves++
							if armHoverCancel {
								armHoverCancel = false
								(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonPrimary})
							}
						}).
						Child(Div().ID("header").Height(40).MovesWindow()),
					Div().ID("dst").Width(120).Height(60).
						OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
							if e.Leave && armDndCancel {
								armDndCancel = false
								(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonPrimary})
								return DropNone
							}
							return DropCopy
						}).
						OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
				)
			}), HeadlessOptions{Width: 300, Height: 200, TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}})
			defer h.Close()

			if doubleClick {
				dp := mustBounds(t, h, "root/dst").Center()
				h.PressAt(260, 10)
				h.ReleaseAt(260, 10)
				h.DragExternalAt(dp.X, dp.Y, DataFormatText, DropCopy)
				h.do(func() {
					armDndCancel = true
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 260, Y: 10, Clicks: 2, Time: h.w.now().Add(10 * time.Millisecond)})
				})
				if len(h.w.headlessTitleBar().gestures) != 0 || h.w.headlessTitleBar().moves != 0 {
					t.Fatalf("double-click gesture fired after callback PointerCancel: %+v", h.w.headlessTitleBar().gestures)
				}
				continue
			}

			h.HoverAt(260, 10)
			h.PressAt(260, 10)
			h.do(func() { armHoverCancel = true })
			h.MoveAt(280, 10)
			h.do(func() {
				if leaves != 1 || h.w.headlessTitleBar().moves != 0 || h.w.titleBar.moveArmed {
					t.Fatalf("BeginMove fired after OnPointerLeave PointerCancel: leaves=%d moves=%d armed=%v",
						leaves, h.w.headlessTitleBar().moves, h.w.titleBar.moveArmed)
				}
			})
		}
	})

	t.Run("BusyCancelPreservesCausalOrderWithQueuedDown", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		var trace []string
		var winRT *windowRuntime
		var aPt, bPt Point
		armed := false

		win := app.OpenWindow(WindowOptions{Title: "CancelOrder", Width: 400, Height: 300}, newView(func(*Cx) Element {
			return Div().ID("root").Width(400).Height(300).Column().Child(
				Div().ID("outer").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "Outer")
					if !armed {
						return
					}
					armed = false
					ph := (*platformHandler)(winRT)
					// First press A is in queue BEFORE Cancel; B arrives AFTER Cancel.
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonPrimary})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				}),
				Div().ID("a").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "ClickA")
				}),
				Div().ID("b").Width(100).Height(40).OnClick(func(*Cx) {
					trace = append(trace, "ClickB")
				}),
			)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		oPt := stage1ElementCenter(t, winRT, "root/outer")
		aPt = stage1ElementCenter(t, winRT, "root/a")
		bPt = stage1ElementCenter(t, winRT, "root/b")

		ph := (*platformHandler)(winRT)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: oPt.X, Y: oPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		armed = true
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: oPt.X, Y: oPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		// A later standalone Up on A must not trigger ClickA because the queued Down(A) was canceled in order.
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})

		want := []string{"Outer", "ClickB"}
		if !slices.Equal(trace, want) {
			t.Fatalf("busy cancel causal order mismatch: got %v, want %v", trace, want)
		}
		if winRT.captureID() != "" {
			t.Fatalf("capture leaked after cancel + B click: %q", winRT.captureID())
		}
	})
}

func TestInputQueueModalBatchRevocationBeforeOutbound(t *testing.T) {
	p := &modalSpyPlatform{}
	app := stage1NewApp(t, p)

	var winA, winB *Window
	sawBRevokedInAOutbound := false
	sawBQueuePurgedInAOutbound := false

	p.nextHook = func(w *modalSpyPlatformWindow) {
		w.onModalBlocked = func(blocked bool) {
			if blocked && winB != nil {
				sawBRevokedInAOutbound = winB.rt.activeDispatchAborted
				sawBQueuePurgedInAOutbound = len(winB.rt.pendingInputs) == 0
				// Attempt unsafe re-entrant input into B while syncModalState is still notifying A.
				(*platformHandler)(winB.rt).Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: 20, Y: 20, Button: platform.PointerButtonPrimary, Clicks: 1})
			}
		}
	}
	winA = app.OpenWindow(WindowOptions{Title: "A", Width: 200, Height: 120}, newView(func(*Cx) Element {
		return Div().ID("a").Width(200).Height(120)
	}))
	defer winA.Close()

	bClicks := 0
	winB = app.OpenWindow(WindowOptions{Title: "B", Width: 200, Height: 120}, newView(func(*Cx) Element {
		return Div().ID("b").Width(200).Height(120).OnClick(func(*Cx) { bClicks++ })
	}))
	defer winB.Close()
	winA.rt.produceFrame(true)
	winB.rt.produceFrame(true)

	// Simulate both A and B actively dispatching with queued inputs prior to modal reveal.
	winA.rt.inputDispatchDepth = 1
	winA.rt.pendingInputs = []pendingInput{{kind: pendingInputPointer, hideGen: winA.rt.hideGeneration}}
	winB.rt.inputDispatchDepth = 1
	winB.rt.pendingInputs = []pendingInput{{kind: pendingInputPointer, hideGen: winB.rt.hideGeneration}}

	winM := app.OpenWindow(WindowOptions{Title: "Modal", Width: 180, Height: 100, Kind: WindowKindDialog, Modal: WindowModalityApplication}, newView(func(*Cx) Element {
		return Div().ID("m").Width(180).Height(100)
	}))
	defer winM.Close()

	winA.rt.inputDispatchDepth = 0
	winB.rt.inputDispatchDepth = 0

	if !sawBRevokedInAOutbound || !sawBQueuePurgedInAOutbound {
		t.Fatalf("sibling B was not batch-revoked before A outbound: revoked=%v queuePurged=%v",
			sawBRevokedInAOutbound, sawBQueuePurgedInAOutbound)
	}
	if !winA.rt.activeDispatchAborted || !winB.rt.activeDispatchAborted || bClicks != 0 {
		t.Fatalf("unexpected post-modal dispatch state: A.aborted=%v B.aborted=%v bClicks=%d",
			winA.rt.activeDispatchAborted, winB.rt.activeDispatchAborted, bClicks)
	}
}

func TestInputQueueExternalDragBusyContracts(t *testing.T) {
	t.Run("BusyMoveDoesNotPreemptActiveSession", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		var winRT *windowRuntime
		var dstPt Point
		overs := 0
		leaves := 0
		nestedMove := false
		var nestedOp DropOperation

		win := app.OpenWindow(WindowOptions{Title: "DnD", Width: 300, Height: 200}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200).Child(
				Div().ID("dst").Width(140).Height(80).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							leaves++
							return DropNone
						}
						overs++
						if !nestedMove {
							nestedMove = true
							nestedOp = winRT.externalDragMove(Point{X: dstPt.X + 5, Y: dstPt.Y + 5}, DataFormatText, DropCopy)
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		dstPt = stage1ElementCenter(t, winRT, "root/dst")
		op := winRT.externalDragMove(dstPt, DataFormatText, DropCopy)
		if op != DropCopy || nestedOp != DropNone || overs != 1 || leaves != 0 || winRT.interact.dnd == nil || !winRT.interact.dnd.external {
			t.Fatalf("busy ExternalDragMove failed contract: op=%v nestedOp=%v overs=%d leaves=%d dnd=%+v",
				op, nestedOp, overs, leaves, winRT.interact.dnd)
		}
		winRT.externalDragLeave()
		if leaves != 1 || winRT.interact.dnd != nil {
			t.Fatalf("leave cleanup failed: leaves=%d dnd=%+v", leaves, winRT.interact.dnd)
		}
	})

	t.Run("BusyDropReturnsNoneLeavesOnceAndClosesPackageOnce", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		var winRT *windowRuntime
		var dstPt Point
		leaves := 0
		drops := 0
		fh1 := &countedFileHandle{name: "one.txt"}
		fh2 := &countedFileHandle{name: "two.txt"}
		nestedAttempted := false
		var nestedDropOp DropOperation
		var dndDuringBusy DropOperation

		win := app.OpenWindow(WindowOptions{Title: "BusyDrop", Width: 300, Height: 200}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200).Child(
				Div().ID("dst").Width(140).Height(80).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							leaves++
							return DropNone
						}
						if !nestedAttempted {
							nestedAttempted = true
							nestedDropOp = winRT.externalDragDrop(dstPt, DataFormatFiles, DropCopy, FilesPackage(fh1, fh2))
							if winRT.interact.dnd != nil {
								dndDuringBusy = DropCopy
							}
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
		winRT = win.rt
		winRT.produceFrame(true)

		dstPt = stage1ElementCenter(t, winRT, "root/dst")
		_ = winRT.externalDragMove(dstPt, DataFormatFiles, DropCopy)

		if nestedDropOp != DropNone || dndDuringBusy == DropCopy || leaves != 1 || drops != 0 || fh1.closes != 1 || fh2.closes != 1 {
			t.Fatalf("busy ExternalDragDrop failed contract: nestedOp=%v dndActiveAfter=%v leaves=%d drops=%d closes=%d/%d",
				nestedDropOp, dndDuringBusy == DropCopy, leaves, drops, fh1.closes, fh2.closes)
		}
		if winRT.interact.dnd != nil || len(winRT.pendingInputs) != 0 {
			t.Fatalf("post-exit external drag or queue not clean: dnd=%+v pending=%d", winRT.interact.dnd, len(winRT.pendingInputs))
		}
	})

	t.Run("HideInsideOnExternalDropDoesNotDoubleClosePackageOrLeave", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		var winRT *windowRuntime
		leaves := 0
		drops := 0
		fh := &countedFileHandle{name: "payload.txt"}

		win := app.OpenWindow(WindowOptions{Title: "DropHide", Width: 300, Height: 200}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200).Child(
				Div().ID("dst").Width(140).Height(80).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							leaves++
							return DropNone
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(cx *Cx, e ExternalDropEvent) bool {
						drops++
						cx.Window().Hide()
						return true
					}),
			)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		dstPt := stage1ElementCenter(t, winRT, "root/dst")
		_ = winRT.externalDragMove(dstPt, DataFormatFiles, DropCopy)
		op := winRT.externalDragDrop(dstPt, DataFormatFiles, DropCopy, FilesPackage(fh))
		if op != DropCopy || drops != 1 || leaves != 1 || fh.closes != 0 || !winRT.hidden {
			t.Fatalf("OnExternalDrop Hide contract mismatch: op=%v drops=%d leaves=%d closes=%d hidden=%v",
				op, drops, leaves, fh.closes, winRT.hidden)
		}
	})
}

func TestInputQueueKeyPriorityAndNativeIMEBatches(t *testing.T) {
	t.Run("KeyDownKeyUpPriorityMatrix", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Width(200).Height(120)
		}))
		h.do(func() {
			ph := (*platformHandler)(h.w)

			// Priority 3: busy non-blocked window returns Down=true, Up=false without queueing.
			h.w.inputDispatchDepth = 1
			h.w.inputHitLocked = true
			if !ph.Key(platform.KeyEvent{Down: true, Key: "a"}) {
				t.Fatal("busy KeyDown must return true")
			}
			if ph.Key(platform.KeyEvent{Down: false, Key: "a"}) {
				t.Fatal("busy KeyUp must return false")
			}
			if len(h.w.pendingInputs) != 0 {
				t.Fatalf("busy Key unexpectedly queued entries: %d", len(h.w.pendingInputs))
			}

			// Priority 2: modal-blocked returns true for both Down and Up even while busy.
			mw := h.app.OpenWindow(WindowOptions{Title: "M", Width: 100, Height: 80, Kind: WindowKindDialog, Modal: WindowModalityApplication}, emptyView())
			defer mw.Close()
			if !ph.Key(platform.KeyEvent{Down: true, Key: "a"}) || !ph.Key(platform.KeyEvent{Down: false, Key: "a"}) {
				t.Fatal("modal-blocked KeyDown and KeyUp must both return true")
			}

			// Priority 1: closing/closed or nil presented returns false even when modal or busy.
			h.w.unblockingForClose = true
			if ph.Key(platform.KeyEvent{Down: true, Key: "a"}) || ph.Key(platform.KeyEvent{Down: false, Key: "a"}) {
				t.Fatal("closing window KeyDown and KeyUp must both return false")
			}
			h.w.unblockingForClose = false
			h.w.inputDispatchDepth = 0
			h.w.inputHitLocked = false
		})
	})

	t.Run("NativeIMEPreeditEmptyThenTextAndReplaceTextDoNotSplit", func(t *testing.T) {
		p := &modalSpyPlatform{}
		app := stage1NewApp(t, p)

		var winRT *windowRuntime
		var textVal Value[string]
		var trace []string

		win := app.OpenWindow(WindowOptions{Title: "IME", Width: 320, Height: 200}, newView(func(cx *Cx) Element {
			return Div().ID("root").Width(320).Height(200).Column().
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key != KeyF2 {
						return false
					}
					ph := (*platformHandler)(winRT)
					// Start and immediately clear Preedit followed by synchronous Text (Darwin/Wayland batch).
					ph.Preedit("ni", 2)
					ph.Preedit("", 0)
					ph.Text("你")
					// Read immediate TextState within the same busy input batch.
					st, ok := ph.TextState()
					if !ok || st.Text != "你" {
						t.Fatalf("synchronous native IME commit lost or delayed: ok=%v st=%+v", ok, st)
					}
					// ReplaceText/SelectText stay on synchronous native path without enqueueing.
					ph.ReplaceText(0, len("你"), "好")
					ph.SelectText(0, len("好"))
					st2, ok2 := ph.TextState()
					if !ok2 || st2.Text != "好" || st2.SelStart != 0 || st2.SelEnd != len("好") {
						t.Fatalf("ReplaceText/SelectText inconsistent in batch: ok=%v st=%+v", ok2, st2)
					}
					if len(winRT.pendingInputs) != 0 {
						t.Fatalf("native IME batch leaked into pendingInputs: %d", len(winRT.pendingInputs))
					}

					// Ordinary standalone Text outside an active native IME transaction enters FIFO.
					ph.Text("!")
					if len(winRT.pendingInputs) != 1 || winRT.pendingInputs[0].kind != pendingInputText {
						t.Fatalf("ordinary Text during busy dispatch did not enter FIFO: %+v", winRT.pendingInputs)
					}
					return true
				}).
				Child(
					TextField("tf", textVal.Get(cx)).OnChange(func(_ *Cx, v string) {
						textVal.Set(v)
						trace = append(trace, "change:"+v)
					}).Width(200),
				)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		winRT.setFocus("root/tf", true)
		winRT.produceFrame(true)

		// Verify ordinary Text queued after native batch runs strictly at safe exit.
		ph := (*platformHandler)(winRT)
		ph.Key(platform.KeyEvent{Down: true, Key: string(KeyF2)})

		want := []string{"change:你", "change:好", "change:!"}
		if !slices.Equal(trace, want) {
			t.Fatalf("IME sync vs ordinary queued Text mismatch: got %v, want %v", trace, want)
		}

		// Verify Hide -> CommitComposition keeps synchronous Text commit without splitting to FIFO.
		winRT.setFocus("root/tf", true)
		winRT.preeditInput("abc", 3)
		cc := &commitCompSpyWindow{
			fakeTrayPanelWindow: p.spyWins[0].fakeTrayPanelWindow,
			onCommit: func() {
				ph.Preedit("", 0)
				ph.Text("XYZ")
			},
		}
		origPlat := winRT.plat
		winRT.plat = cc
		win.Hide()
		winRT.plat = origPlat
		if cc.commits != 1 {
			t.Fatalf("expected 1 CommitComposition call on Hide, got %d", cc.commits)
		}
		if st, ok := winRT.imeState(); !ok || !strings.Contains(st.Text, "XYZ") {
			t.Fatalf("Hide CommitComposition text lost or deferred: ok=%v st=%+v", ok, st)
		}
	})

	t.Run("BusyMacMenuAndAXRejectedWithoutMutation", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		menuRuns := 0
		axClicks := 0
		textEdits := 0
		var val Value[string]
		val.Set("init")

		win := app.OpenWindow(WindowOptions{Title: "MenuAX", Width: 300, Height: 200}, newView(func(cx *Cx) Element {
			return Div().ID("root").Width(300).Height(200).Column().Child(
				Button("btn", "Go").OnClick(func(*Cx) { axClicks++ }),
				TextField("tf", val.Get(cx)).OnChange(func(_ *Cx, s string) {
					textEdits++
					val.Set(s)
				}),
			)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		rt.inputDispatchDepth = 1
		rt.inputHitLocked = true
		rt.dispatchMacMenu(func() { menuRuns++ })
		ph := (*platformHandler)(rt)
		ph.AXAction("btn", "press")
		ph.AXSetValue("tf", "changed")
		rt.inputDispatchDepth = 0
		rt.inputHitLocked = false

		if menuRuns != 0 || axClicks != 0 || textEdits != 0 {
			t.Fatalf("busy MacMenu or AX mutated state: menuRuns=%d axClicks=%d textEdits=%d", menuRuns, axClicks, textEdits)
		}
	})
}

type commitCompSpyWindow struct {
	fakeTrayPanelWindow
	commits  int
	onCommit func()
}

func (w *commitCompSpyWindow) CommitComposition() {
	w.commits++
	if w.onCommit != nil {
		w.onCommit()
	}
}

type postSpyPlatform struct {
	frameSpyPlatform
	posted []func()
}

func (p *postSpyPlatform) Post(fn func()) {
	p.posted = append(p.posted, fn)
}

func TestInputQueueSafeExitsPanicBudgetOverflowAndWaiters(t *testing.T) {
	t.Run("SafeExitFromProduceFrameCommitAndFocusExits", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		clicks := 0
		var winRT *windowRuntime
		var btnPt Point
		queueOnBuild := false
		queueOnBlur := false

		v := newView(func(*Cx) Element {
			if queueOnBuild {
				queueOnBuild = false
				ph := (*platformHandler)(winRT)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
			}
			return Div().ID("root").Width(300).Height(200).Column().Child(
				withTextBlur(TextField("f1", ""), func(*Cx) bool {
					if queueOnBlur {
						queueOnBlur = false
						ph := (*platformHandler)(winRT)
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					}
					return false
				}),
				Div().ID("f2").Width(100).Height(30).Focusable(),
				Div().ID("btn").Width(100).Height(40).OnClick(func(*Cx) { clicks++ }),
			)
		})
		win := app.OpenWindow(WindowOptions{Title: "SafeExits", Width: 300, Height: 200}, v)
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		btnPt = stage1ElementCenter(t, winRT, "root/btn")

		// Exit path 2: produceFrame exit drains inputs queued during build/produceFrame.
		queueOnBuild = true
		winRT.invalidate(v)
		winRT.produceFrame(true)
		if clicks != 1 || len(winRT.pendingInputs) != 0 {
			t.Fatalf("produceFrame exit did not drain queued input: clicks=%d pending=%d", clicks, len(winRT.pendingInputs))
		}

		// Exit path 3a: out-of-frame commit exit drains queued inputs.
		f, err := winRT.buildFrame()
		if err != nil {
			t.Fatalf("buildFrame: %v", err)
		}
		f.buildPostCommit = append(f.buildPostCommit, postCommitEvent{
			kind: postCommitFocusBlur,
			onBlur: func(*Cx) bool {
				ph := (*platformHandler)(winRT)
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				return false
			},
		})
		winRT.commit(f)
		if clicks != 2 || len(winRT.pendingInputs) != 0 {
			t.Fatalf("out-of-frame commit exit did not drain queued input: clicks=%d pending=%d", clicks, len(winRT.pendingInputs))
		}

		// Exit path 3b: setFocus/moveFocusTo out-of-frame drain exit drains queued inputs.
		winRT.setFocus("root/f1", true)
		queueOnBlur = true
		winRT.setFocus("root/f2", true)
		if clicks != 3 || len(winRT.pendingInputs) != 0 {
			t.Fatalf("setFocus exit did not drain queued input: clicks=%d pending=%d", clicks, len(winRT.pendingInputs))
		}
	})

	t.Run("PanicNeverDrainsQueueOrRunsCallbacks", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		bClicks := 0
		cClicks := 0
		dragEnds := 0
		onSliderEnd := func(*Cx, float32) { dragEnds++ }
		var rt *windowRuntime
		var aPt, bPt, cPt Point
		var tray *Tray
		doPanicOuter := false
		doPanicReplay := false
		sawOuterFrozenEnd := false
		sawReplayFrozenEnd := false

		tray, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width:  300,
				Height: 220,
				Root: newView(func(*Cx) Element {
					return Div().ID("root").Width(300).Height(220).Column().Child(
						Div().ID("a").Width(100).Height(40).OnClick(func(*Cx) {
							ph := (*platformHandler)(rt)
							ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
							ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: bPt.X, Y: bPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
							ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: cPt.X, Y: cPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
							ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: cPt.X, Y: cPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
							if doPanicOuter {
								// Arm active drag inside the same tray panel runtime before ClosePanel() so
								// pendingClose holds a real frozen DragEnd callback that panic must abort.
								slNode := rt.presentedNode("root/sl")
								drag := &sliderDragState{
									token:       rt.capturePress(slNode),
									values:      [2]float32{40, 0},
									onEndSingle: onSliderEnd,
								}
								rt.state("root/sl").comp = drag
								rt.interact.primary.gesture.dragStarted = true
								rt.interact.bindSliderUnlock(drag.token, drag, false)
								tray.ClosePanel()
								sawOuterFrozenEnd = tray.panel.pendingClose != nil &&
									tray.panel.pendingClose.plan.hasDragEnd &&
									tray.panel.pendingClose.plan.dragEnd.onSliderEnd != nil
								panic("outer boom")
							}
						}),
						Div().ID("b").Width(100).Height(40).OnClick(func(*Cx) {
							if doPanicReplay {
								slNode := rt.presentedNode("root/sl")
								drag := &sliderDragState{
									token:       rt.capturePress(slNode),
									values:      [2]float32{40, 0},
									onEndSingle: onSliderEnd,
								}
								rt.state("root/sl").comp = drag
								rt.interact.primary.gesture.dragStarted = true
								rt.interact.bindSliderUnlock(drag.token, drag, false)
								tray.ClosePanel()
								sawReplayFrozenEnd = tray.panel.pendingClose != nil &&
									tray.panel.pendingClose.plan.hasDragEnd &&
									tray.panel.pendingClose.plan.dragEnd.onSliderEnd != nil
								panic("replay boom")
							}
							bClicks++
						}),
						Div().ID("c").Width(100).Height(40).OnClick(func(*Cx) {
							cClicks++
						}),
						Slider("sl", 40, 0, 100).Width(200).OnChangeEnd(onSliderEnd),
					)
				}),
			},
		})
		if err != nil {
			t.Fatalf("NewTray: %v", err)
		}
		defer tray.Close()
		tray.OpenPanel()
		rt = tray.panel.rt
		rt.produceFrame(true)

		aPt = stage1ElementCenter(t, rt, "root/a")
		bPt = stage1ElementCenter(t, rt, "root/b")
		cPt = stage1ElementCenter(t, rt, "root/c")
		ph := (*platformHandler)(rt)

		// 1. Panic in outer dispatch on tray runtime must NOT drain queued B/C or run pendingClose frozen callbacks.
		doPanicOuter = true
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		var recoveredOuter any
		func() {
			defer func() { recoveredOuter = recover() }()
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		}()
		doPanicOuter = false
		if !sawOuterFrozenEnd || recoveredOuter != "outer boom" || bClicks != 0 || cClicks != 0 || dragEnds != 0 ||
			len(rt.pendingInputs) != 0 || rt.inputDispatchDepth != 0 ||
			rt.inputExitPhase != inputExitIdle || tray.panel.pendingClose != nil {
			t.Fatalf("outer panic leaked drain/state: frozen=%v r=%v b=%d c=%d ends=%d pending=%d depth=%d exit=%d close=%+v",
				sawOuterFrozenEnd, recoveredOuter, bClicks, cClicks, dragEnds, len(rt.pendingInputs), rt.inputDispatchDepth,
				rt.inputExitPhase, tray.panel.pendingClose)
		}

		// 2. Reopen same tray panel, queue B (panics during replay after closing panel) and trailing C;
		// panic unwind must NOT drain C or execute frozen close DragEnd callbacks.
		tray.OpenPanel()
		rt.produceFrame(true)
		doPanicReplay = true
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		var recoveredReplay any
		func() {
			defer func() { recoveredReplay = recover() }()
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: aPt.X, Y: aPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		}()
		doPanicReplay = false
		if !sawReplayFrozenEnd || recoveredReplay != "replay boom" || bClicks != 0 || cClicks != 0 || dragEnds != 0 ||
			len(rt.pendingInputs) != 0 || rt.inputDispatchDepth != 0 ||
			rt.inputExitPhase != inputExitIdle || tray.panel.pendingClose != nil {
			t.Fatalf("replay panic leaked drain/state: frozen=%v r=%v b=%d c=%d ends=%d pending=%d depth=%d exit=%d close=%+v",
				sawReplayFrozenEnd, recoveredReplay, bClicks, cClicks, dragEnds, len(rt.pendingInputs), rt.inputDispatchDepth,
				rt.inputExitPhase, tray.panel.pendingClose)
		}
	})

	t.Run("TurnBudgetYieldsAt64AndPreservesTailOrder", func(t *testing.T) {
		p := &postSpyPlatform{}
		app := stage1NewApp(t, p)

		var winRT *windowRuntime
		var b0Pt, b1Pt, tailPt Point
		var seen []string
		armed := false
		// 35 clicks = 70 pointer events (> maxPendingInputsPerTurn = 64).
		const queuedClicks = 35
		expectedID := func(i int) string {
			if i%3 == 0 {
				return "b0"
			}
			return "b1"
		}
		win := app.OpenWindow(WindowOptions{Title: "Budget", Width: 300, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(240).Column().Child(
				Div().ID("start").Width(100).Height(40).OnClick(func(*Cx) {
					if !armed {
						return
					}
					armed = false
					ph := (*platformHandler)(winRT)
					for i := range queuedClicks {
						pt := b1Pt
						if i%3 == 0 {
							pt = b0Pt
						}
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: pt.X, Y: pt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
						ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: pt.X, Y: pt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
					}
				}),
				Div().ID("b0").Width(100).Height(40).OnClick(func(*Cx) {
					seen = append(seen, "b0")
				}),
				Div().ID("b1").Width(100).Height(40).OnClick(func(*Cx) {
					seen = append(seen, "b1")
				}),
				Div().ID("tail").Width(100).Height(40).OnClick(func(*Cx) {
					seen = append(seen, "tail")
				}),
			)
		}))
		defer win.Close()
		winRT = win.rt
		winRT.produceFrame(true)

		startPt := stage1ElementCenter(t, winRT, "root/start")
		b0Pt = stage1ElementCenter(t, winRT, "root/b0")
		b1Pt = stage1ElementCenter(t, winRT, "root/b1")
		tailPt = stage1ElementCenter(t, winRT, "root/tail")

		ph := (*platformHandler)(winRT)
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: startPt.X, Y: startPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		armed = true
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: startPt.X, Y: startPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})

		// First turn must replay at most 64 items (32 pairs = 64 events) and schedule continuation.
		if len(seen) != 32 || !winRT.pendingInputContinueQueued || len(winRT.pendingInputs) != 6 || len(p.posted) != 1 {
			t.Fatalf("64-item turn budget did not pause/yield cleanly: seen=%d continue=%v remaining=%d posted=%d",
				len(seen), winRT.pendingInputContinueQueued, len(winRT.pendingInputs), len(p.posted))
		}

		// A fresh distinct input arriving while continuation is armed MUST queue behind existing tail.
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: tailPt.X, Y: tailPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: tailPt.X, Y: tailPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		if len(seen) != 32 || len(winRT.pendingInputs) != 8 {
			t.Fatalf("new input jumped ahead of pending continuation queue: seen=%d remaining=%d",
				len(seen), len(winRT.pendingInputs))
		}

		for len(p.posted) > 0 {
			fn := p.posted[0]
			p.posted = p.posted[1:]
			fn()
		}
		if len(seen) != queuedClicks+1 || len(winRT.pendingInputs) != 0 || winRT.pendingInputContinueQueued {
			t.Fatalf("continuation pump did not converge cleanly: seen=%d want=%d pending=%d continue=%v",
				len(seen), queuedClicks+1, len(winRT.pendingInputs), winRT.pendingInputContinueQueued)
		}
		for i := range queuedClicks {
			if seen[i] != expectedID(i) {
				t.Fatalf("FIFO sequence mismatch at index %d: got %q, want %q", i, seen[i], expectedID(i))
			}
		}
		if seen[queuedClicks] != "tail" {
			t.Fatalf("trailing click jumped queue: last=%q, want tail", seen[queuedClicks])
		}
	})

	t.Run("OverflowCancelsActiveStreamReportsErrorWithoutSilentDrop", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		var errs []string
		app.OnError(func(err error) {
			errs = append(errs, err.Error())
		})

		win := app.OpenWindow(WindowOptions{Title: "Overflow", Width: 300, Height: 200}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200).Child(
				Div().ID("btn").Width(100).Height(40).OnClick(func(*Cx) {}),
			)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		btnPt := stage1ElementCenter(t, rt, "root/btn")
		ph := (*platformHandler)(rt)
		// Hold active press capture while busy so overflow must revoke active capture & queue cleanly.
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		rt.inputDispatchDepth = 1
		rt.inputHitLocked = true
		for range maxPendingInputsCap {
			ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: btnPt.X + 1, Y: btnPt.Y})
		}
		if len(errs) != 0 || len(rt.pendingInputs) != maxPendingInputsCap || rt.captureID() != "root/btn" {
			t.Fatalf("unexpected pre-overflow state: errs=%v pending=%d capture=%q", errs, len(rt.pendingInputs), rt.captureID())
		}

		// Exceeding cap triggers explicit fault path, clears capture/queue, and reports error.
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		rt.inputDispatchDepth = 0
		rt.inputHitLocked = false

		if len(errs) != 1 || len(rt.pendingInputs) != 0 || rt.captureID() != "" || !rt.activeDispatchAborted {
			t.Fatalf("overflow cleanup failed: errs=%v pending=%d capture=%q aborted=%v",
				errs, len(rt.pendingInputs), rt.captureID(), rt.activeDispatchAborted)
		}
	})

	t.Run("WaiterGatedAcrossAllModesAndCloseExempt", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		win := app.OpenWindow(WindowOptions{Title: "WaiterGate", Width: 300, Height: 200}, newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		resolved := [4]bool{}
		mkWaiter := func(idx int, idle, tasks bool, afterGen uint64) *waiter {
			wt := &waiter{
				idle:     idle,
				tasks:    tasks,
				afterGen: afterGen,
				done:     func(uint64, bool) { resolved[idx] = true },
			}
			rt.waiters = append(rt.waiters, wt)
			return wt
		}

		// Test 1: pendingInputs / inputDispatch gates ALL 4 modes (plain, stable, idle, afterGen).
		rt.inputDispatchDepth = 1
		rt.pendingInputs = []pendingInput{{kind: pendingInputPointer, hideGen: rt.hideGeneration}}
		mkWaiter(0, false, false, 0)     // plain
		mkWaiter(1, true, false, 0)      // stable
		mkWaiter(2, true, true, 0)       // idle
		mkWaiter(3, true, false, rt.gen) // afterGen (already presented, still must wait!)
		rt.resolveWaiters()
		if resolved != [4]bool{} {
			t.Fatalf("waiters resolved prematurely while input/queue active: %v", resolved)
		}

		// Even outside inputDispatch, pending FitHeight mismatch gates all 4 modes.
		rt.inputDispatchDepth = 0
		rt.dropPendingInputs()
		rt.trayPanel = &trayPanel{
			opts:      TrayPanelOptions{FitContent: true},
			open:      true,
			showPhase: trayShowPendingRefit,
		}
		if rt.stable() {
			t.Fatal("stable() must be false while FitHeight refit is pending")
		}
		rt.resolveWaiters()
		if resolved != [4]bool{} {
			t.Fatalf("waiters resolved prematurely while FitHeight pending: %v", resolved)
		}

		// Clearing gate resolves all 4 waiters.
		rt.trayPanel = nil
		rt.resolveWaiters()
		if resolved != [4]bool{true, true, true, true} {
			t.Fatalf("waiters failed to resolve once settled: %v", resolved)
		}

		// Test 2: window closure immediately exempts and wakes all blocked waiters.
		resolved = [4]bool{}
		rt.inputDispatchDepth = 1
		rt.pendingInputs = []pendingInput{{kind: pendingInputPointer, hideGen: rt.hideGeneration}}
		mkWaiter(0, false, false, 0)
		mkWaiter(1, true, false, 0)
		mkWaiter(2, true, true, 0)
		mkWaiter(3, true, false, rt.gen+10)
		rt.closeRuntime()
		rt.inputDispatchDepth = 0
		if resolved != [4]bool{true, true, true, true} {
			t.Fatalf("closed window failed to exempt and wake waiters: %v", resolved)
		}
	})

	t.Run("VerificationCloneDoesNotShareQueueOrOwnership", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)

		win := app.OpenWindow(WindowOptions{Title: "Clone", Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		rt.inputDispatchDepth = 1
		rt.inputHitLocked = true
		rt.deferredInputFrame = true
		rt.pendingInputs = []pendingInput{{kind: pendingInputPointer, hideGen: rt.hideGeneration, pointer: platform.PointerEvent{Phase: platform.PointerMove, X: 10, Y: 10}}}
		defer func() {
			rt.inputDispatchDepth = 0
			rt.inputHitLocked = false
			rt.deferredInputFrame = false
			rt.dropPendingInputs()
		}()

		clone := rt.verificationClone()
		if len(clone.pendingInputs) != 0 || clone.inInputDispatch() || clone.deferredInputFrame ||
			clone.inputExitPhase != inputExitIdle {
			t.Fatalf("verificationClone inherited input queue or ownership: pending=%d depth=%d def=%v exit=%d",
				len(clone.pendingInputs), clone.inputDispatchDepth, clone.deferredInputFrame,
				clone.inputExitPhase)
		}
		clone.pendingInputs = append(clone.pendingInputs, pendingInput{kind: pendingInputText, text: "clone"})
		if len(rt.pendingInputs) != 1 || rt.pendingInputs[0].kind != pendingInputPointer {
			t.Fatalf("mutating clone queue affected source runtime: %+v", rt.pendingInputs)
		}
	})
}
