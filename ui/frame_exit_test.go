package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestFrameExitFailedBuildAfterInterPassHide(t *testing.T) {
	plat := &pcTestPlatform{}
	app := newApp(plat, pcTestFonts(t))
	app.SetQuitOnLastWindowClosed(false)
	defer app.shutdown()

	pass := 0
	var win *Window
	var events []string
	dragLeaves := 0
	hoverLeaves := 0

	win = app.OpenWindow(WindowOptions{Title: "FailHide", Width: 240, Height: 160}, newView(func(*Cx) Element {
		boxH := float32(40)
		if pass == 1 {
			boxH = 80
		}
		d := Div().ID("root").Column().Width(240).Height(160).Child(
			Div().ID("drop").Width(120).Height(boxH).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						dragLeaves++
						events = append(events, "dragLeave")
					}
					return DropCopy
				}).
				OnPointerLeave(func(*Cx) {
					hoverLeaves++
					events = append(events, "hoverLeave")
				}).
				OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = 2
						events = append(events, "sizeChange:hide")
						cx.Window().Hide()
						if dragLeaves != 0 || hoverLeaves != 0 {
							t.Errorf("inter-pass Hide fired leaves synchronously: drag=%d hover=%d", dragLeaves, hoverLeaves)
						}
					}
				}),
		)
		if pass == 2 {
			d.Child(Div().ID("dup"), Div().ID("dup"))
		}
		return d
	}))
	defer win.Close()
	rt := win.rt
	rt.produceFrame(true)

	var errs []error
	app.OnError(func(err error) {
		errs = append(errs, err)
		events = append(events, "onError")
	})

	pt := stage1ElementCenter(t, rt, "root/drop")
	rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
	rt.interact.dnd = &dndState{
		active:     true,
		external:   true,
		over:       "root/drop",
		extFormats: DataFormatText,
		extAllowed: DropCopy,
	}
	rt.state("root/drop").setDragOver(true)

	pass = 1
	rt.invalidate(rt.root)
	rt.produceFrame(true)

	if !rt.hidden || !plat.windows[0].hidden {
		t.Fatalf("expected logical and platform hide after failed frame exit, got hidden=%v platHidden=%v", rt.hidden, plat.windows[0].hidden)
	}
	if rt.interact.dnd != nil || rt.captureID() != "" || len(rt.interact.hover.chain) != 0 {
		t.Fatalf("failed rollback revived retired interaction state: dnd=%+v cap=%q hover=%v", rt.interact.dnd, rt.captureID(), rt.interact.hover.chain)
	}
	if dragLeaves != 1 || hoverLeaves != 1 {
		t.Fatalf("expected exactly one dragLeave and one hoverLeave, got drag=%d hover=%d events=%v", dragLeaves, hoverLeaves, events)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "dup") {
		t.Fatalf("expected duplicate-ID build error drained at exit, got %v", errs)
	}
	wantPrefix := []string{"sizeChange:hide", "dragLeave", "hoverLeave", "onError"}
	if !slices.Equal(events, wantPrefix) {
		t.Fatalf("event order = %v, want %v", events, wantPrefix)
	}
}

func TestFrameExitInterPassHideThenPanicAndClose(t *testing.T) {
	t.Run("inter_pass_hide_then_panic_recovers_as_failed_exit", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		trigger := false
		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })
		hoverLeaves := 0
		win := app.OpenWindow(WindowOptions{Title: "HidePanic", Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(40)
			if trigger {
				h = 72
			}
			return Div().ID("root").Width(240).Height(160).Child(
				Div().ID("item").Width(120).Height(h).
					OnPointerLeave(func(*Cx) { hoverLeaves++ }).
					OnSizeChange(func(cx *Cx, _ Size) {
						if trigger {
							trigger = false
							cx.Window().Hide()
							panic("boom after hide")
						}
					}),
			)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		pt := stage1ElementCenter(t, rt, "root/item")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})

		trigger = true
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		if !rt.hidden || hoverLeaves != 1 || rt.inProduceFrame() || rt.commitPhase != phaseIdle || len(rt.postCommit) != 0 {
			t.Fatalf("inter-pass hide+panic left broken state: hidden=%v leaves=%d framePhase=%d phase=%d queue=%d",
				rt.hidden, hoverLeaves, rt.framePhase, rt.commitPhase, len(rt.postCommit))
		}
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "boom after hide") {
			t.Fatalf("expected recovered panic error, got %v", errs)
		}
	})

	t.Run("inter_pass_close_aborts_build_and_wakes_waiter", func(t *testing.T) {
		p := &frameSpyPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		trigger := false
		secondPassBuilt := false
		var win *Window
		win = app.OpenWindow(WindowOptions{Title: "SizeClose", Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(40)
			if trigger {
				h = 90
			}
			return Div().ID("root").Width(240).Height(160).Child(
				Div().ID("item").Width(120).Height(h).
					OnSizeChange(func(cx *Cx, _ Size) {
						if trigger {
							trigger = false
							cx.Window().Close()
						} else if win != nil && win.rt != nil && win.rt.closed {
							secondPassBuilt = true
						}
					}),
			)
		}))
		rt := win.rt
		rt.produceFrame(true)

		var woke bool
		rt.addWaiter(&waiter{
			afterRev: rt.semRev + 10,
			idle:     true,
			tasks:    true,
			done:     func(uint64, bool) { woke = true },
		}, 0)

		trigger = true
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		if !rt.closed || !woke || secondPassBuilt || rt.inProduceFrame() || rt.commitPhase != phaseIdle || len(rt.postCommit) != 0 {
			t.Fatalf("close exit mismatch: closed=%v woke=%v secondPass=%v framePhase=%d phase=%d queue=%d",
				rt.closed, woke, secondPassBuilt, rt.framePhase, rt.commitPhase, len(rt.postCommit))
		}
	})
}

func TestFrameExitNestedDrainAndAbortPreserveOuterState(t *testing.T) {
	t.Run("nested_non_commit_and_failed_exits_append_without_recursing_or_waking", func(t *testing.T) {
		var h *Headless
		var order []string
		failInner := false
		outerWokeEarly := false
		step := 0

		h = headless(t, newView(func(*Cx) Element {
			d := Div().ID("root").Column().Child(
				withTextBlur(TextField("a", ""), func(*Cx) bool {
					order = append(order, "blur:start")
					if step == 0 {
						step = 1
						h.w.addWaiter(&waiter{
							afterRev: 0,
							idle:     false,
							done: func(uint64, bool) {
								if h.w.commitPhase != phaseIdle || len(h.w.postCommit) != 0 {
									outerWokeEarly = true
								}
								order = append(order, "waiter")
							},
						}, 0)
						// Non-commit exit while an outer batch is active must not drain outer queue.
						h.w.postCommit = append(h.w.postCommit, postCommitEvent{
							kind: postCommitScroll,
							onScroll: func(*Cx, ScrollInfo) {
								order = append(order, "queued:before-noncommit")
							},
						})
						h.w.needsFrame = false
						h.w.produceFrame(true)
						if h.w.commitPhaseKind() != phaseDraining || len(h.w.postCommit) == 0 {
							t.Errorf("non-commit inner frame drained outer batch: phase=%d len=%d", h.w.commitPhase, len(h.w.postCommit))
						}
						// Failed inner build appends its error to the outer batch tail without recursing.
						failInner = true
						h.w.invalidate(h.w.root)
						h.w.produceFrame(true)
						if h.w.commitPhaseKind() != phaseDraining {
							t.Errorf("failed inner frame left outer phase = %d, want phaseDraining", h.w.commitPhase)
						}
						failInner = false
						h.w.invalidate(h.w.root)
					}
					order = append(order, "blur:end")
					return false
				}),
				Button("b", "B"),
			)
			if failInner {
				d.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return d
		}))
		var errs []string
		h.Run(func(a *App) {
			a.OnError(func(err error) {
				errs = append(errs, err.Error())
				order = append(order, "innerError")
			})
		})
		h.Focus("root/a")
		h.do(func() {
			order = nil
			errs = nil
			h.w.setFocus("root/b", false)
		})
		if outerWokeEarly {
			t.Fatalf("outer waiter resolved before outer drain finished: %v", order)
		}
		want := []string{"blur:start", "blur:end", "queued:before-noncommit", "innerError", "waiter"}
		if !slices.Equal(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}
		if len(errs) != 1 || !strings.Contains(errs[0], "dup") {
			t.Fatalf("expected inner error drained in outer batch, got %v", errs)
		}
	})

	t.Run("nested_produceFrame_panic_preserves_outer_pendingInputs_and_tray_state", func(t *testing.T) {
		triggerLeavePanic := false
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Width(200).Height(120).Child(
				Div().ID("box").Width(80).Height(40).Background(White).
					HoverStyle(func(s *Style) { s.Background(Black) }).
					OnPointerLeave(func(*Cx) {
						if triggerLeavePanic {
							panic("nested drain panic")
						}
					}),
			)
		}))
		if err := h.Hover("root/box"); err != nil {
			t.Fatalf("Hover root/box: %v", err)
		}
		h.do(func() {
			box := h.w.presentedNode("root/box")
			h.w.trayPanel = &trayPanel{rt: h.w, showPhase: trayShowPendingOpen}
			defer func() { h.w.trayPanel = nil }()
			h.w.deferredInputFrame = true
			h.w.pendingInputs = []pendingInput{
				{kind: pendingInputText, hideGen: h.w.hideGeneration, text: "keep-me"},
			}
			wantPhase := phaseDraining | phaseFocusDepthWarned
			h.w.commitPhase = phaseInternal | phaseFocusDepthWarned
			h.w.postCommitFocusDepth = 4
			followUpRan := false
			var recovered any
			h.w.postCommit = append(h.w.postCommit,
				postCommitEvent{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						triggerLeavePanic = true
						h.w.interact.pointerPos = Point{X: box.bounds.X + box.bounds.Width + 40, Y: box.bounds.Y + box.bounds.Height + 40}
						h.w.markPaintState("root/box")
						func() {
							defer func() { recovered = recover() }()
							h.w.produceFrame(true)
						}()
						triggerLeavePanic = false
						if recovered != "nested drain panic" {
							t.Fatalf("recovered = %v, want %q", recovered, "nested drain panic")
						}
						if h.w.inProduceFrame() {
							t.Fatal("nested produceFrame panic left framePhase active")
						}
						if h.w.commitPhase != wantPhase || h.w.postCommitFocusDepth != 4 {
							t.Fatalf("outer phase/depth corrupted: phase=%#x depth=%d", h.w.commitPhase, h.w.postCommitFocusDepth)
						}
						if !h.w.deferredInputFrame || len(h.w.pendingInputs) != 1 || h.w.pendingInputs[0].text != "keep-me" {
							t.Fatalf("nested produceFrame panic wiped outer pendingInputs: deferred=%v pending=%+v", h.w.deferredInputFrame, h.w.pendingInputs)
						}
						if h.w.trayPanel.showPhase != trayShowPendingOpen {
							t.Fatalf("nested produceFrame panic wiped outer tray showPhase: %v", h.w.trayPanel.showPhase)
						}
					},
				},
				postCommitEvent{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						followUpRan = true
					},
				},
			)
			h.w.drainPostCommit()
			if !followUpRan {
				t.Fatal("outer follow-up callback did not execute after nested produceFrame panic")
			}
			h.w.deferredInputFrame = false
			h.w.dropPendingInputs()
		})
	})

	t.Run("boundary3_callback_panic_cleans_without_running_tail", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
		h.do(func() {
			tailRan := false
			h.w.commitPhase = phaseInternal
			h.w.postCommitFocusDepth = 3
			h.w.postCommit = []postCommitEvent{
				{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						panic("boundary3 boom")
					},
				},
				{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						tailRan = true
					},
				},
			}
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				h.w.drainPostCommit()
			}()
			if recovered != "boundary3 boom" || tailRan || h.w.commitPhase != phaseIdle || h.w.postCommitFocusDepth != 0 || len(h.w.postCommit) != 0 {
				t.Fatalf("boundary3 panic cleanup mismatch: recovered=%v tailRan=%v phase=%d depth=%d len=%d",
					recovered, tailRan, h.w.commitPhase, h.w.postCommitFocusDepth, len(h.w.postCommit))
			}
		})
	})
}

func TestFrameExitFocusDoesNotDrainWhileProducingFrame(t *testing.T) {
	var events []string
	trigger := false
	h := headless(t, newView(func(*Cx) Element {
		boxH := float32(30)
		if trigger {
			boxH = 60
		}
		return Div().ID("root").Column().Width(240).Height(160).Child(
			withTextBlur(TextField("a", ""), func(*Cx) bool {
				events = append(events, "blur")
				return false
			}),
			Button("b", "B"),
			Div().ID("sizer").Width(120).Height(boxH).OnSizeChange(func(cx *Cx, _ Size) {
				if trigger {
					trigger = false
					events = append(events, "size:before-focus")
					cx.w.setFocus("root/b", false)
					cx.w.moveFocusTo(cx.w.presentedNode("root/b"))
					events = append(events, "size:after-focus")
				}
			}),
		)
	}))
	h.Focus("root/a")
	h.do(func() {
		events = nil
		trigger = true
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
	})
	want := []string{"size:before-focus", "size:after-focus", "blur"}
	if !slices.Equal(events, want) {
		t.Fatalf("focus inside inter-pass drained synchronously: got %v, want %v", events, want)
	}
}

func TestFrameExitRepaintLeaveReentrancyAndUnchangedCheckpoint(t *testing.T) {
	plat := &pcTestPlatform{supportsHost: true}
	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	defer a.shutdown()

	var events []string
	leaveAction := ""
	var win *Window
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Width(200).Height(120).Child(
			Div().ID("box").Width(80).Height(40).Background(White).
				HoverStyle(func(s *Style) { s.Background(Black) }).
				OnPointerLeave(func(cx *Cx) {
					events = append(events, "leave")
					switch leaveAction {
					case "hide":
						cx.Window().Hide()
					case "close":
						cx.Window().Close()
					}
					if cx.w != nil && !cx.w.closed {
						cx.w.addWaiter(&waiter{
							afterRev: 0,
							idle:     false,
							done:     func(uint64, bool) { events = append(events, "innerWaiter") },
						}, 0)
					}
				}),
		)
	})
	win = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, v)
	rt := win.rt
	rt.produceFrame(true)

	box := rt.presentedNode("root/box")
	pt := box.bounds.Center()
	rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})

	// Unchanged repaint exit checkpoint wakes waiting observer.
	var unchangedWoke bool
	rt.addWaiter(&waiter{
		afterRev: 0,
		idle:     true,
		done:     func(uint64, bool) { unchangedWoke = true },
	}, 0)
	rt.needsFrame = true
	rt.repaint = true
	rt.produceFrame(true)
	if !unchangedWoke {
		t.Fatal("unchanged repaint exit did not resolve waiter")
	}

	// Repaint hover leave re-entering Hide must wait until drain finishes before firing innerWaiter.
	leaveAction = "hide"
	events = nil
	rt.interact.pointerPos = Point{X: box.bounds.X + box.bounds.Width + 40, Y: box.bounds.Y + box.bounds.Height + 20}
	rt.markPaintState("root/box")
	rt.repaint = true
	rt.produceFrame(true)
	if !rt.hidden || !slices.Equal(events, []string{"leave", "innerWaiter"}) {
		t.Fatalf("repaint leave hide mismatch: hidden=%v events=%v", rt.hidden, events)
	}

	// Activate and verify repaint hover leave re-entering Close wakes close waiter cleanly.
	win.Activate()
	rt.produceFrame(true)
	rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
	leaveAction = "close"
	events = nil
	var closeWoke bool
	rt.addWaiter(&waiter{
		afterRev: rt.semRev + 5,
		idle:     true,
		tasks:    true,
		done:     func(uint64, bool) { closeWoke = true },
	}, 0)
	rt.interact.pointerPos = Point{X: box.bounds.X + box.bounds.Width + 40, Y: box.bounds.Y + box.bounds.Height + 20}
	rt.markPaintState("root/box")
	rt.repaint = true
	rt.produceFrame(true)
	if !rt.closed || !closeWoke || !slices.Equal(events, []string{"leave"}) {
		t.Fatalf("repaint leave close mismatch: closed=%v closeWoke=%v events=%v", rt.closed, closeWoke, events)
	}
}

func TestFrameExitInterPassHideActivateABAAndHiddenPresent(t *testing.T) {
	plat := &pcTestPlatform{}
	app := newApp(plat, pcTestFonts(t))
	app.SetQuitOnLastWindowClosed(false)
	defer app.shutdown()

	pass := 0
	dragLeaves := 0
	hoverLeaves := 0
	win := app.OpenWindow(WindowOptions{Title: "ABA", Width: 240, Height: 160}, newView(func(*Cx) Element {
		h := float32(40)
		if pass == 1 {
			h = 80
		}
		return Div().ID("root").Width(240).Height(160).Child(
			Div().ID("item").Width(120).Height(h).
				OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave {
						dragLeaves++
					}
					return DropCopy
				}).
				OnPointerLeave(func(*Cx) { hoverLeaves++ }).
				OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = 2
						cx.Window().Hide()
						cx.Window().Activate()
						cx.Window().Hide()
					}
				}),
		)
	}))
	defer win.Close()
	rt := win.rt
	rt.produceFrame(true)

	pt := stage1ElementCenter(t, rt, "root/item")
	rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
	rt.interact.dnd = &dndState{
		active:     true,
		external:   true,
		over:       "root/item",
		extFormats: DataFormatText,
		extAllowed: DropCopy,
	}
	rt.state("root/item").setDragOver(true)
	rt.pendingInputs = []pendingInput{{kind: pendingInputText, hideGen: rt.hideGeneration, text: "stale"}}

	pass = 1
	rt.invalidate(rt.root)
	rt.produceFrame(true)

	if !rt.hidden || !plat.windows[0].hidden {
		t.Fatalf("expected hidden state after Hide -> Activate -> Hide: hidden=%v platHidden=%v", rt.hidden, plat.windows[0].hidden)
	}
	if len(rt.pendingInputs) != 0 {
		t.Fatalf("stale pending input survived Hide -> Activate -> Hide: %+v", rt.pendingInputs)
	}
	if dragLeaves != 1 || hoverLeaves != 1 {
		t.Fatalf("retired session leaves must fire once across Hide -> Activate -> Hide: drag=%d hover=%d", dragLeaves, hoverLeaves)
	}

	// Verify Activate after inter-pass Hide cancels stale platform hide while still pairing leave once.
	win.Activate()
	rt.produceFrame(true)
	plat.windows[0].hidden = false
	hoverLeaves = 0
	rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
	rt.pendingInputs = nil
	oldPass := pass
	pass = 1
	// Switch callback to Hide -> Activate only.
	rt.root = newView(func(*Cx) Element {
		h := float32(40)
		if pass == 1 {
			h = 96
		}
		return Div().ID("root").Width(240).Height(160).Child(
			Div().ID("item").Width(120).Height(h).
				OnPointerLeave(func(*Cx) { hoverLeaves++ }).
				OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = oldPass
						cx.Window().Hide()
						cx.Window().Activate()
					}
				}),
		)
	})
	rt.invalidate(rt.root)
	rt.produceFrame(true)
	if rt.hidden || plat.windows[0].hidden || hoverLeaves != 1 {
		t.Fatalf("Hide -> Activate mismatch: hidden=%v platHidden=%v hoverLeaves=%d", rt.hidden, plat.windows[0].hidden, hoverLeaves)
	}

	// hidden == true while platHidden == false must still allow GPU presentation.
	rt.hidden = true
	rt.platHidden = false
	if rt.surface == nil {
		rt.surface = &spySurface{}
	}
	if !rt.canSubmitFrame(rt.presented, false) {
		t.Fatal("hidden && !platHidden unexpectedly blocked frame submission")
	}
}

type spySurface struct {
	onRender func()
}

func (*spySurface) Configure(int, int) error { return nil }
func (s *spySurface) Render(*scene.Scene, scene.GlyphRasterizer) error {
	if s.onRender != nil {
		s.onRender()
	}
	return nil
}
func (*spySurface) Close() {}

func TestFrameExitPostSubmitEffects(t *testing.T) {
	plat := &pcTestPlatform{}
	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	defer a.shutdown()

	win := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, emptyView())
	rt := win.rt
	postSubmitRan := 0
	rt.surface = &spySurface{
		onRender: func() {
			if postSubmitRan == 0 {
				rt.postCommit = append(rt.postCommit, postCommitEvent{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						postSubmitRan++
					},
				})
			}
		},
	}
	rt.produceFrame(true)
	if postSubmitRan != 1 || len(rt.postCommit) != 0 {
		t.Fatalf("top-level post-submit effect was not drained: ran=%d queue=%d", postSubmitRan, len(rt.postCommit))
	}
}

func TestFrameExitHostCommitPlanOrderAndCloseInSetAX(t *testing.T) {
	plat := &pcTestPlatform{supportsHost: true, compositedHost: true, publishesAX: true}
	var ops []string
	var wv1 *WebViewHandle
	closeOnAX := false

	plat.onSetAX = func(*platform.AXNode) {
		ops = append(ops, "setAX")
		if closeOnAX {
			closeOnAX = false
			wv1.Close()
		}
	}
	plat.onHostPointer = func(id string, e platform.PointerEvent) {
		ops = append(ops, fmt.Sprintf("ptr:%s:%d", id, e.Phase))
	}
	plat.onHostIME = func(id string, e platform.HostIMEEvent) {
		ops = append(ops, fmt.Sprintf("ime:%s:%d", id, e.Kind))
	}
	plat.onSyncHosts = func(specs []platform.HostSpec) {
		ops = append(ops, fmt.Sprintf("sync:%d", len(specs)))
	}
	plat.onHostCommand = func(id string, cmd platform.WebViewCommand) {
		ops = append(ops, fmt.Sprintf("cmd:%s:%d", id, cmd.Kind))
	}

	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	defer a.shutdown()

	label := "frame1"
	v := newView(func(cx *Cx) Element {
		wv1 = cx.WebView("wv1")
		return Div().ID("root").Column().
			Child(Text(label)).
			Child(WebView("wv1").Width(100).Height(50).URL("https://example.com/1")).
			Child(WebView("wv2").Width(100).Height(50).URL("https://example.com/2"))
	})
	win := a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
	rt := win.rt
	rt.produceFrame(true)
	// Trigger a second frame so wv1 resolves against the mounted host registry.
	label = "frame2"
	rt.invalidate(v)
	rt.produceFrame(true)

	// Subcase A: executeHostCommitPlan enforces releases -> leaves -> pendingHostIMEs -> syncs -> navigations.
	st2 := rt.hosts["root/wv2"]
	if st2 == nil {
		t.Fatal("missing host root/wv2")
	}
	ops = nil
	specs := slices.Clone(rt.lastHosts)
	specs[0].Rect.W += 1
	rt.pendingHostIMEs = []pendingHostIME{{id: "root/wv2", st: st2, ev: platform.HostIMEEvent{Kind: platform.HostIMEPreedit}}}
	plan := hostCommitPlan{
		specs:    specs,
		releases: []hostReleasePlan{{id: "root/wv2", st: st2, buttons: buttonLeftMask}},
		leaves:   []pendingHostLeave{{id: "root/wv2", st: st2}},
		navigations: []pendingHostNavigation{
			{st: st2, url: "https://example.com/next"},
		},
	}
	rt.executeHostCommitPlan(rt.presented, plan)
	want := []string{
		"ptr:root/wv2:" + fmt.Sprint(platform.PointerUp),
		"ptr:root/wv2:" + fmt.Sprint(platform.PointerLeave),
		"ime:root/wv2:" + fmt.Sprint(platform.HostIMEPreedit),
		"sync:2",
		"cmd:root/wv2:" + fmt.Sprint(platform.WebViewCmdNavigate),
	}
	if !slices.Equal(ops, want) {
		t.Fatalf("hostCommitPlan order = %v, want %v", ops, want)
	}
	if len(rt.pendingHostIMEs) != 0 {
		t.Fatalf("pendingHostIMEs leaked: %d", len(rt.pendingHostIMEs))
	}

	// Subcase B: WebViewHandle.Close inside SetAccessibility cancels stale release/leave/IME obligations.
	st1 := rt.hosts["root/wv1"]
	if st1 == nil {
		t.Fatal("missing host root/wv1")
	}
	ops = nil
	closeOnAX = true
	rt.republishAX = true
	rt.pendingHostIMEs = []pendingHostIME{{id: "root/wv1", st: st1, ev: platform.HostIMEEvent{Kind: platform.HostIMEPreedit}}}
	planClosed := hostCommitPlan{
		specs:    rt.lastHosts,
		releases: []hostReleasePlan{{id: "root/wv1", st: st1, buttons: buttonLeftMask}},
		leaves:   []pendingHostLeave{{id: "root/wv1", st: st1}},
	}
	rt.plat.SetAccessibility(rt.presented.ax)
	rt.executeHostCommitPlan(rt.presented, planClosed)
	for _, op := range ops {
		if strings.Contains(op, "ptr:root/wv1") || strings.Contains(op, "ime:root/wv1") {
			t.Fatalf("closed host root/wv1 leaked outbound event: %v", ops)
		}
	}
	if len(rt.pendingHostIMEs) != 0 {
		t.Fatalf("pendingHostIMEs leaked after closed host: %d", len(rt.pendingHostIMEs))
	}
}

func TestWaiterGatingStabilizeDerivedAndReentrantResolve(t *testing.T) {
	t.Run("stabilizeDerived_skips_producingFrame_window_and_wakes_idle_sibling", func(t *testing.T) {
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		var sig Value[int]
		sig.Set(1)
		der := Derive(func(at ReadContext) int { _ = sig.Get(at); return 42 })
		w1 := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, emptyView())
		w2 := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("%d", der.Get(cx)))
		}))
		w1.rt.produceFrame(true)
		w2.rt.produceFrame(true)

		sig.Set(2)
		if !a.values.hasPendingDerived() {
			t.Fatal("expected pending derived computation")
		}

		var w1Woke, w2Woke bool
		w1.rt.framePhase = framePreCommit
		w1.rt.addWaiter(&waiter{idle: true, done: func(uint64, bool) { w1Woke = true }}, 0)
		w2.rt.addWaiter(&waiter{idle: true, done: func(uint64, bool) { w2Woke = true }}, 0)
		if w1Woke || w2Woke {
			t.Fatalf("waiters fired before stabilization: w1=%v w2=%v", w1Woke, w2Woke)
		}

		w1.rt.stabilizeDerived()
		if w1Woke {
			t.Fatal("stabilizeDerived woke waiter on producingFrame window")
		}
		if !w2Woke {
			t.Fatal("stabilizeDerived failed to wake waiter on idle sibling window")
		}
		w1.rt.framePhase = frameIdle
		w1.rt.resolveWaiters()
		if !w1Woke {
			t.Fatal("w1 waiter did not resolve after producingFrame cleared")
		}
	})

	t.Run("reentrant_resolveWaiters_cap_and_overflow_never_drop_or_double_fire", func(t *testing.T) {
		for _, count := range []int{4, 5} {
			h := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
			h.do(func() {
				fired := make([]int, count+2)
				h.w.needsFrame = true
				for i := range count {
					idx := i
					h.w.addWaiter(&waiter{
						idle: true,
						done: func(uint64, bool) {
							fired[idx]++
							if idx == 0 {
								h.w.addWaiter(&waiter{
									idle: true,
									done: func(uint64, bool) { fired[count]++ },
								}, 0)
								h.w.resolveWaiters()
							}
							if idx == count-1 {
								h.w.addWaiter(&waiter{
									idle: true,
									done: func(uint64, bool) { fired[count+1]++ },
								}, 0)
							}
						},
					}, 0)
				}
				h.w.needsFrame = false
				h.w.resolveWaiters()
				for i, n := range fired {
					if n != 1 {
						t.Fatalf("count=%d waiter[%d] fired %d times, want 1", count, i, n)
					}
				}
				if len(h.w.waiters) != 0 {
					t.Fatalf("count=%d left %d unresolved waiters", count, len(h.w.waiters))
				}
			})
		}
	})

	t.Run("postCommit_nonempty_gates_stable_idle_and_resolveWaiters", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
		h.do(func() {
			var woke atomic.Bool
			h.w.postCommit = append(h.w.postCommit, postCommitEvent{kind: postCommitError, err: errors.New("pending")})
			if h.w.stable() || h.w.idle() {
				t.Fatal("stable/idle reported true with pending postCommit entries")
			}
			h.w.addWaiter(&waiter{idle: true, done: func(uint64, bool) { woke.Store(true) }}, 0)
			if woke.Load() {
				t.Fatal("waiter fired while postCommit queue was non-empty")
			}
			h.w.discardQueuedPostCommit()
			h.w.resolveWaiters()
			if !woke.Load() {
				t.Fatal("waiter did not wake after postCommit queue cleared")
			}
		})
	})

	t.Run("waiter_resolve_pass_cap_posts_continuation", func(t *testing.T) {
		for _, producing := range []bool{false, true} {
			h := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
			var total atomic.Int32
			h.do(func() {
				target := int32(maxWaiterResolvePasses + 3)
				var chain func()
				chain = func() {
					if total.Add(1) < target {
						h.w.addWaiter(&waiter{idle: false, done: func(uint64, bool) { chain() }}, 0)
					}
				}
				if producing {
					h.w.framePhase = framePostCommit
				} else {
					h.w.framePhase = frameIdle
				}
				h.w.waiters = append(h.w.waiters, &waiter{idle: true, done: func(uint64, bool) { chain() }})
				if producing {
					h.w.resolveWaitersAtFrameExit()
				} else {
					h.w.resolveWaiters()
				}
				if got := total.Load(); got != maxWaiterResolvePasses {
					t.Fatalf("producing=%v sync resolved = %d, want pass cap %d", producing, got, maxWaiterResolvePasses)
				}
				if len(h.w.waiters) != 1 {
					t.Fatalf("producing=%v expected 1 deferred waiter after pass cap, got %d", producing, len(h.w.waiters))
				}
				h.w.framePhase = frameIdle
			})
			h.Settle()
			if got, want := total.Load(), int32(maxWaiterResolvePasses+3); got != want {
				t.Fatalf("producing=%v chained waiters resolved = %d, want %d", producing, got, want)
			}
		}
	})

	t.Run("reentrant_resolveWaiters_strict_fifo_panic_rollback_and_close_continuation", func(t *testing.T) {
		// Strict FIFO across same-batch entries and newly added entries.
		h := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
		h.do(func() {
			var order []string
			h.w.needsFrame = true
			h.w.addWaiter(&waiter{
				idle: true,
				done: func(uint64, bool) {
					order = append(order, "wt0")
					h.w.addWaiter(&waiter{
						idle: true,
						done: func(uint64, bool) { order = append(order, "wt2") },
					}, 0)
				},
			}, 0)
			h.w.addWaiter(&waiter{
				idle: true,
				done: func(uint64, bool) { order = append(order, "wt1") },
			}, 0)
			h.w.needsFrame = false
			h.w.resolveWaiters()
			if !slices.Equal(order, []string{"wt0", "wt1", "wt2"}) {
				t.Fatalf("FIFO order = %v, want [wt0 wt1 wt2]", order)
			}

			// Panic in wt0 preserves wt1 in w.waiters (and overflow entries beyond 4) so all fire later.
			var fired [6]int
			h.w.needsFrame = true
			for i := range fired {
				idx := i
				h.w.addWaiter(&waiter{
					idle: true,
					done: func(uint64, bool) {
						fired[idx]++
						if idx == 0 && fired[0] == 1 {
							panic("waiter boom")
						}
					},
				}, 0)
			}
			h.w.needsFrame = false
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				h.w.resolveWaiters()
			}()
			if recovered != "waiter boom" {
				t.Fatalf("recovered = %v, want waiter boom", recovered)
			}
			if len(h.w.waiters) != 5 || h.w.waiters[0].resolved {
				t.Fatalf("unfired waiters were lost on wt0 panic: waiters=%d", len(h.w.waiters))
			}
			h.w.resolveWaiters()
			for i, n := range fired {
				if n != 1 {
					t.Fatalf("waiter[%d] fired %d times, want 1", i, n)
				}
			}
			if len(h.w.waiters) != 0 {
				t.Fatalf("left %d unresolved waiters after retry", len(h.w.waiters))
			}
		})

		// Closing a window with >64 chained waiters under default quitOnLast=true
		// must synchronously drain every waiter before onClosed runs.
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		defer a.shutdown()
		var closeEvents []string
		var closedTotal atomic.Int32
		target := int32(70)
		win := a.OpenWindow(WindowOptions{
			Width:  200,
			Height: 120,
			OnClosed: func() {
				closeEvents = append(closeEvents, fmt.Sprintf("onClosed:%d", closedTotal.Load()))
			},
		}, emptyView())
		rt := win.rt
		rt.produceFrame(true)

		var chain func()
		chain = func() {
			if closedTotal.Add(1) < target {
				rt.addWaiter(&waiter{idle: true, afterRev: rt.semRev + 100, done: func(uint64, bool) { chain() }}, 0)
			}
		}
		rt.addWaiter(&waiter{idle: true, afterRev: rt.semRev + 100, done: func(uint64, bool) { chain() }}, 0)
		rt.closeRuntime()
		if got := closedTotal.Load(); got != target {
			t.Fatalf("closed chained waiters resolved = %d, want %d before onClosed", got, target)
		}
		if !slices.Equal(closeEvents, []string{fmt.Sprintf("onClosed:%d", target)}) {
			t.Fatalf("closeEvents = %v, want onClosed after all waiters", closeEvents)
		}

		// Close inside wt0.done followed by panic still resolves wt1 and wtPending before onClosed.
		plat2 := &pcTestPlatform{}
		a2 := newApp(plat2, pcTestFonts(t))
		a2.SetQuitOnLastWindowClosed(false)
		defer a2.shutdown()
		var panicCloseOrder []string
		win2 := a2.OpenWindow(WindowOptions{
			Width:  200,
			Height: 120,
			OnClosed: func() {
				panicCloseOrder = append(panicCloseOrder, "onClosed")
			},
		}, emptyView())
		rt2 := win2.rt
		rt2.produceFrame(true)
		rt2.needsFrame = true
		rt2.addWaiter(&waiter{
			idle: true,
			done: func(uint64, bool) {
				panicCloseOrder = append(panicCloseOrder, "wt0")
				rt2.closeRuntime()
				panic("close then panic")
			},
		}, 0)
		rt2.addWaiter(&waiter{
			idle: true,
			done: func(uint64, bool) {
				panicCloseOrder = append(panicCloseOrder, "wt1")
			},
		}, 0)
		rt2.addWaiter(&waiter{
			idle:     true,
			afterRev: rt2.semRev + 50,
			done: func(uint64, bool) {
				panicCloseOrder = append(panicCloseOrder, "wtPending")
			},
		}, 0)
		rt2.needsFrame = false
		var rec any
		func() {
			defer func() { rec = recover() }()
			rt2.resolveWaiters()
		}()
		if rec != "close then panic" {
			t.Fatalf("recovered = %v, want close then panic", rec)
		}
		if !slices.Equal(panicCloseOrder, []string{"wt0", "wt1", "wtPending", "onClosed"}) {
			t.Fatalf("close+panic order = %v, want [wt0 wt1 wtPending onClosed]", panicCloseOrder)
		}

		// Closing wt1.session while wt0 registers wt2 and panics stops wt1's timer and keeps FIFO.
		h2 := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
		h2.do(func() {
			var fifo []string
			sess := &agentSession{}
			h2.w.needsFrame = true
			h2.w.addWaiter(&waiter{
				idle: true,
				done: func(uint64, bool) {
					fifo = append(fifo, "wt0")
					h2.w.addWaiter(&waiter{
						idle: true,
						done: func(uint64, bool) { fifo = append(fifo, "wt2") },
					}, 0)
					sess.closed.Store(true)
					h2.w.removeSessionWaiters(sess)
					panic("session panic")
				},
			}, 0)
			wt1 := &waiter{
				idle:    true,
				session: sess,
				done:    func(uint64, bool) { fifo = append(fifo, "wt1") },
			}
			h2.w.addWaiter(wt1, 5*time.Second)
			h2.w.needsFrame = false
			var rec2 any
			func() {
				defer func() { rec2 = recover() }()
				h2.w.resolveWaiters()
			}()
			if rec2 != "session panic" {
				t.Fatalf("recovered = %v, want session panic", rec2)
			}
			if !wt1.resolved || wt1.timer != nil {
				t.Fatalf("wt1 timer leaked after session close + panic: resolved=%v timer=%v", wt1.resolved, wt1.timer)
			}
			h2.w.resolveWaiters()
			if !slices.Equal(fifo, []string{"wt0", "wt2"}) {
				t.Fatalf("session close + panic FIFO = %v, want [wt0 wt2]", fifo)
			}
		})

		// Without closing wt1.session, panic after wt0 registers wt2 preserves wt1 -> wt2 FIFO.
		h3 := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
		h3.do(func() {
			var fifo []string
			h3.w.needsFrame = true
			h3.w.addWaiter(&waiter{
				idle: true,
				done: func(uint64, bool) {
					fifo = append(fifo, "wt0")
					h3.w.addWaiter(&waiter{
						idle: true,
						done: func(uint64, bool) { fifo = append(fifo, "wt2") },
					}, 0)
					panic("keep fifo panic")
				},
			}, 0)
			h3.w.addWaiter(&waiter{
				idle: true,
				done: func(uint64, bool) { fifo = append(fifo, "wt1") },
			}, 0)
			h3.w.needsFrame = false
			var rec3 any
			func() {
				defer func() { rec3 = recover() }()
				h3.w.resolveWaiters()
			}()
			if rec3 != "keep fifo panic" {
				t.Fatalf("recovered = %v, want keep fifo panic", rec3)
			}
			h3.w.resolveWaiters()
			if !slices.Equal(fifo, []string{"wt0", "wt1", "wt2"}) {
				t.Fatalf("panic retry FIFO = %v, want [wt0 wt1 wt2]", fifo)
			}
		})
	})
}

func TestFrameExitWaiterCallbacksDoNotStrandPostCommit(t *testing.T) {
	for _, exit := range []string{"unchanged_repaint", "failed_build", "committed_frame"} {
		t.Run(exit, func(t *testing.T) {
			plat := &pcTestPlatform{}
			a := newApp(plat, pcTestFonts(t))
			a.SetQuitOnLastWindowClosed(false)
			defer a.shutdown()

			fail := false
			blurCount := 0
			leaveCount := 0
			win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
				d := Div().ID("root").Column().Width(240).Height(160).Child(
					withTextBlur(TextField("a", ""), func(*Cx) bool {
						blurCount++
						return false
					}),
					Button("b", "B"),
					Div().ID("hover").Width(120).Height(40).
						OnPointerLeave(func(*Cx) { leaveCount++ }),
				)
				if fail {
					d.Child(Div().ID("dup"), Div().ID("dup"))
				}
				return d
			}))
			defer win.Close()
			rt := win.rt
			rt.produceFrame(true)

			pt := stage1ElementCenter(t, rt, "root/hover")
			rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X, Y: pt.Y})
			rt.setFocus("root/a", false)
			rt.produceFrame(true)

			var followUp bool
			rt.addWaiter(&waiter{
				idle: true,
				done: func(uint64, bool) {
					rt.setFocus("root/b", false)
					win.Hide()
				},
			}, 0)

			switch exit {
			case "unchanged_repaint":
				rt.needsFrame = true
				rt.repaint = true
			case "failed_build":
				fail = true
				rt.invalidate(rt.root)
			case "committed_frame":
				rt.invalidate(rt.root)
			}
			rt.produceFrame(true)
			fail = false

			if len(rt.postCommit) != 0 || rt.inProduceFrame() || rt.commitPhase != phaseIdle {
				t.Fatalf("%s stranded state: postCommit=%d framePhase=%d phase=%d", exit, len(rt.postCommit), rt.framePhase, rt.commitPhase)
			}
			if blurCount != 1 || leaveCount != 1 {
				t.Fatalf("%s missed waiter callback effects: blur=%d leave=%d", exit, blurCount, leaveCount)
			}
			rt.needsFrame = false
			if !rt.stable() || !rt.waitersReady(false) {
				t.Fatalf("%s left window unstable: stable=%v ready=%v", exit, rt.stable(), rt.waitersReady(false))
			}
			rt.addWaiter(&waiter{idle: true, done: func(uint64, bool) { followUp = true }}, 0)
			if !followUp {
				t.Fatalf("%s blocked follow-up waiter", exit)
			}
		})
	}
}

func TestFrameExitOuterQueueLenIsolation(t *testing.T) {
	t.Run("top_level_geometry_panic_clears_postCommit_and_unblocks_waiters", func(t *testing.T) {
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		win := a.OpenWindow(WindowOptions{
			Width:  240,
			Height: 160,
			OnGeometryChange: func(cx *Cx) {
				cx.w.postCommit = append(cx.w.postCommit, postCommitEvent{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						panic("should be discarded")
					},
				})
				panic("geometry boom")
			},
		}, emptyView())
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		rt.geometryDirty = true
		rt.needsFrame = true
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			rt.produceFrame(true)
		}()
		if recovered != "geometry boom" {
			t.Fatalf("recovered = %v, want geometry boom", recovered)
		}
		if len(rt.postCommit) != 0 || rt.inProduceFrame() || rt.commitPhase != phaseIdle {
			t.Fatalf("top-level panic stranded queue: len=%d framePhase=%d phase=%d", len(rt.postCommit), rt.framePhase, rt.commitPhase)
		}
		rt.needsFrame = false
		var woke bool
		rt.addWaiter(&waiter{idle: true, done: func(uint64, bool) { woke = true }}, 0)
		if !woke {
			t.Fatal("waiter blocked after top-level geometry panic")
		}
	})

	t.Run("nested_interpass_entries_slice_into_inner_commit_and_truncate_on_panic", func(t *testing.T) {
		var order []string
		step := 0
		h := headless(t, newView(func(*Cx) Element {
			boxH := float32(30)
			if step == 1 {
				boxH = 64
			}
			return Div().ID("root").Column().Width(240).Height(160).Child(
				Div().ID("sizer").Width(120).Height(boxH).OnSizeChange(func(cx *Cx, _ Size) {
					if step == 1 {
						step = 0
						cx.w.postCommit = append(cx.w.postCommit, postCommitEvent{
							kind:     postCommitScroll,
							onScroll: func(*Cx, ScrollInfo) { order = append(order, "inner_interpass") },
						})
					}
				}),
			)
		}))
		h.Run(func(a *App) {
			a.OnError(func(error) {
				order = append(order, "inner_commit")
			})
		})
		h.do(func() {
			order = nil
			h.w.commitPhase = phaseInternal
			h.w.postCommit = append(h.w.postCommit,
				postCommitEvent{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						step = 1
						h.w.focusAsked = "missing-for-inner-commit"
						h.w.invalidate(h.w.root)
						h.w.produceFrame(true)
					},
				},
				postCommitEvent{
					kind: postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) {
						order = append(order, "outer_remaining")
					},
				},
			)
			h.w.drainPostCommit()
		})
		want := []string{"inner_interpass", "inner_commit", "outer_remaining"}
		if !slices.Equal(order, want) {
			t.Fatalf("nested commit order = %v, want %v", order, want)
		}

		// Now verify nested frame enqueue outside build recovery followed by panic
		// truncates back to outerQueueLen.
		h.do(func() {
			order = nil
			h.w.commitPhase = phaseDraining
			h.w.postCommit = []postCommitEvent{
				{kind: postCommitScroll, onScroll: func(*Cx, ScrollInfo) { order = append(order, "outer0") }},
				{kind: postCommitScroll, onScroll: func(*Cx, ScrollInfo) { order = append(order, "outer1") }},
			}
			h.w.onGeometryChange = func(cx *Cx) {
				cx.w.postCommit = append(cx.w.postCommit, postCommitEvent{
					kind:     postCommitScroll,
					onScroll: func(*Cx, ScrollInfo) { order = append(order, "leaked_inner") },
				})
				panic("nested geometry boom")
			}
			h.w.geometryDirty = true
			h.w.needsFrame = true
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				h.w.produceFrame(true)
			}()
			h.w.onGeometryChange = nil
			if recovered != "nested geometry boom" {
				t.Fatalf("recovered = %v, want nested geometry boom", recovered)
			}
			if len(h.w.postCommit) != 2 {
				t.Fatalf("outer queue length corrupted: got %d, want 2", len(h.w.postCommit))
			}
			h.w.drainPostCommit()
			if !slices.Equal(order, []string{"outer0", "outer1"}) {
				t.Fatalf("outer queue entries corrupted: %v", order)
			}
		})
	})
}

func TestFrameExitDeferredInterPassIME(t *testing.T) {
	t.Run("textfield_onChange_defers_across_exits_and_handles_activate", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			failNext bool
			activate bool
		}{
			{"committed_exit", false, false},
			{"failed_exit", true, false},
			{"activate_inside_deferred_onChange", false, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				plat := &pcTestPlatform{commitsOnBlur: true}
				a := newApp(plat, pcTestFonts(t))
				a.SetQuitOnLastWindowClosed(false)
				defer a.shutdown()

				pass := 0
				var events []string
				win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
					h := float32(30)
					if pass == 1 {
						h = 64
					}
					d := Div().ID("root").Column().Width(240).Height(160).Child(
						TextField("tf", "").Height(30).OnChange(func(cx *Cx, s string) {
							events = append(events, "change:"+s)
							if tc.activate {
								cx.Window().Activate()
							}
						}),
						Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
							if pass == 1 {
								pass = 2
								events = append(events, "size:hide")
								cx.Window().Hide()
								events = append(events, "size:after")
							}
						}),
					)
					if pass == 2 && tc.failNext {
						d.Child(Div().ID("dup"), Div().ID("dup"))
					}
					return d
				}))
				defer win.Close()
				rt := win.rt
				rt.produceFrame(true)

				rt.setFocusID("root/tf")
				rt.composing = true
				rt.preedit = "hi"
				pass = 1
				rt.invalidate(rt.root)
				rt.produceFrame(true)

				want := []string{"size:hide", "size:after", "change:hi"}
				if !slices.Equal(events, want) {
					t.Fatalf("events = %v, want %v", events, want)
				}
				if tc.activate {
					if rt.hidden || plat.windows[0].hidden {
						t.Fatalf("Activate in deferred OnChange failed: hidden=%v platHidden=%v", rt.hidden, plat.windows[0].hidden)
					}
				} else if !rt.hidden {
					t.Fatal("expected window hidden after inter-pass Hide")
				}
			})
		}
	})

	t.Run("unchanged_repaint_exit_drains_deferred_onChange", func(t *testing.T) {
		plat := &pcTestPlatform{commitsOnBlur: true}
		var events []string
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		hideOnGeom := false
		win := a.OpenWindow(WindowOptions{
			Width:  240,
			Height: 160,
			OnGeometryChange: func(cx *Cx) {
				if hideOnGeom {
					hideOnGeom = false
					events = append(events, "geom:hide")
					cx.Window().Hide()
					events = append(events, "geom:after")
				}
			},
		}, newView(func(*Cx) Element {
			return Div().ID("root").Child(
				TextField("tf", "").Height(30).OnChange(func(_ *Cx, s string) {
					events = append(events, "change:"+s)
				}),
			)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		rt.composing = true
		rt.preedit = "np"
		hideOnGeom = true
		rt.geometryDirty = true
		rt.needsFrame = true
		rt.repaint = true
		rt.produceFrame(true)

		want := []string{"geom:hide", "geom:after", "change:np"}
		if !slices.Equal(events, want) {
			t.Fatalf("unchanged repaint IME events = %v, want %v", events, want)
		}
		if len(rt.postCommit) != 0 || !rt.hidden {
			t.Fatalf("unchanged repaint IME left inconsistent state: queue=%d hidden=%v", len(rt.postCommit), rt.hidden)
		}
	})

	t.Run("controlled_textfield_defers_without_premature_rollback_and_keeps_undo", func(t *testing.T) {
		for _, accept := range []bool{true, false} {
			name := "reject"
			if accept {
				name = "accept"
			}
			t.Run(name, func(t *testing.T) {
				plat := &pcTestPlatform{commitsOnBlur: true}
				a := newApp(plat, pcTestFonts(t))
				a.SetQuitOnLastWindowClosed(false)
				defer a.shutdown()

				prop := ""
				pass := 0
				var events []string
				win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
					h := float32(30)
					if pass == 1 {
						h = 64
					}
					return Div().ID("root").Column().Width(240).Height(160).Child(
						TextField("tf", prop).Height(30).OnChange(func(cx *Cx, s string) {
							events = append(events, "change:"+s)
							if accept {
								prop = s
								cx.Notify()
							}
						}),
						Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
							if pass == 1 {
								pass = 2
								events = append(events, "size:hide")
								cx.Window().Hide()
								events = append(events, "size:after")
							}
						}),
					)
				}))
				defer win.Close()
				rt := win.rt
				rt.produceFrame(true)

				rt.setFocusID("root/tf")
				rt.composing = true
				rt.preedit = "hi"
				pass = 1
				rt.invalidate(rt.root)
				rt.produceFrame(true)

				want := []string{"size:hide", "size:after", "change:hi"}
				if !slices.Equal(events, want) {
					t.Fatalf("events = %v, want %v", events, want)
				}
				ed := rt.states["root/tf"].edit
				if accept {
					rt.produceFrame(true)
					if ed.text != "hi" || len(ed.undo) == 0 {
						t.Fatalf("accepted controlled edit lost text or undo: text=%q undo=%d", ed.text, len(ed.undo))
					}
				} else {
					rt.produceFrame(true)
					if ed.text != "" {
						t.Fatalf("rejected controlled edit did not roll back after rebuild: text=%q", ed.text)
					}
				}
			})
		}
	})

	t.Run("commit_composition_defers_across_textfield_editor_and_webview", func(t *testing.T) {
		for _, kind := range []string{"textfield", "editor", "webview"} {
			t.Run(kind, func(t *testing.T) {
				plat := &commitCompTestPlatform{pcTestPlatform: &pcTestPlatform{supportsHost: true, compositedHost: true}}
				var events []string
				plat.onHostIME = func(id string, ev platform.HostIMEEvent) {
					events = append(events, fmt.Sprintf("hostIME:%s:%d:%s", id, ev.Kind, ev.Text))
				}
				a := newApp(plat, pcTestFonts(t))
				a.SetQuitOnLastWindowClosed(false)
				defer a.shutdown()

				pass := 0
				prop := ""
				var rt *windowRuntime
				plat.onCommitComp = func() {
					rt.preeditInput("", 0)
					rt.textInput("win")
				}
				win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
					h := float32(30)
					if pass == 1 {
						h = 64
					}
					var target Element
					switch kind {
					case "textfield":
						target = TextField("tf", prop).Height(30).OnChange(func(cx *Cx, s string) {
							events = append(events, "change:"+s)
							prop = s
							cx.Notify()
						})
					case "editor":
						target = Editor("tf", prop).Height(40).
							OnChange(func(cx *Cx, s string) {
								events = append(events, "change:"+s)
								prop = s
								cx.Notify()
							}).
							Complete(func(*Cx, *CompletionRequest) {
								events = append(events, "complete")
							})
					case "webview":
						target = WebView("wv").Width(120).Height(60)
					}
					return Div().ID("root").Column().Width(240).Height(160).Child(
						target,
						Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
							if pass == 1 {
								pass = 2
								events = append(events, "size:hide")
								cx.Window().Hide()
								events = append(events, "size:after")
							}
						}),
					)
				}))
				defer win.Close()
				rt = win.rt
				rt.produceFrame(true)

				targetID := "root/tf"
				if kind == "webview" {
					targetID = "root/wv"
				}
				rt.setFocusID(targetID)
				rt.composing = true
				rt.preedit = "win"
				pass = 1
				rt.invalidate(rt.root)
				rt.produceFrame(true)

				if len(events) < 3 || events[0] != "size:hide" || events[1] != "size:after" {
					t.Fatalf("%s emitted callbacks before size handler returned: %v", kind, events)
				}
				if kind == "webview" {
					want := fmt.Sprintf("hostIME:root/wv:%d:win", platform.HostIMECommit)
					if !slices.Contains(events[2:], want) {
						t.Fatalf("webview missing deferred HostIME commit %q: %v", want, events)
					}
				} else if !slices.Equal(events, []string{"size:hide", "size:after", "change:win"}) {
					t.Fatalf("%s events = %v, want [size:hide size:after change:win]", kind, events)
				}
			})
		}
	})

	t.Run("close_exit_discards_deferred_text_change_and_zeroes_counter", func(t *testing.T) {
		plat := &pcTestPlatform{commitsOnBlur: true}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		pass := 0
		changed := 0
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(30)
			if pass == 1 {
				h = 64
			}
			return Div().ID("root").Column().Width(240).Height(160).Child(
				TextField("tf", "").Height(30).OnChange(func(*Cx, string) { changed++ }),
				Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = 2
						cx.Window().Hide()
						cx.Window().Close()
					}
				}),
			)
		}))
		rt := win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		rt.composing = true
		rt.preedit = "drop"
		pass = 1
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		if changed != 0 || len(rt.postCommit) != 0 {
			t.Fatalf("close exit leaked deferred IME: changed=%d queue=%d", changed, len(rt.postCommit))
		}
	})

	t.Run("composited_webview_hostIME_defers_while_producingFrame", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, compositedHost: true, commitsOnBlur: true}
		var events []string
		plat.onHostIME = func(id string, ev platform.HostIMEEvent) {
			events = append(events, fmt.Sprintf("hostIME:%s:%d:%s", id, ev.Kind, ev.Text))
		}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		pass := 0
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(30)
			if pass == 1 {
				h = 64
			}
			return Div().ID("root").Column().Child(
				WebView("wv").Width(120).Height(60),
				Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = 2
						events = append(events, "size:hide")
						cx.Window().Hide()
						events = append(events, "size:after")
					}
				}),
			)
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/wv")
		rt.composing = true
		rt.preedit = "web"
		pass = 1
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		want := []string{"size:hide", "size:after", "hostIME:root/wv:" + fmt.Sprint(platform.HostIMECommit) + ":web"}
		if !slices.Equal(events, want) {
			t.Fatalf("end-to-end deferred HostIME = %v, want %v", events, want)
		}
	})
}

type commitCompTestPlatform struct {
	*pcTestPlatform
	onCommitComp func()
}

func (p *commitCompTestPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	w, err := p.pcTestPlatform.NewWindow(opts, h)
	if err != nil {
		return nil, err
	}
	return &commitCompTestWindow{pcTestWindow: w.(*pcTestWindow), onCommitComp: p.onCommitComp}, nil
}

type commitCompTestWindow struct {
	*pcTestWindow
	onCommitComp func()
}

func (w *commitCompTestWindow) CommitComposition() {
	if w.onCommitComp != nil {
		w.onCommitComp()
	}
}

func TestFrameExitHostRecreateOldRepliesClosedInSetAX(t *testing.T) {
	plat := &pcTestPlatform{supportsHost: true, compositedHost: true, publishesAX: true}
	var wv1 *WebViewHandle
	closeOnAX := false
	var leaked []string

	plat.onSetAX = func(*platform.AXNode) {
		if closeOnAX {
			closeOnAX = false
			wv1.Close()
		}
	}
	plat.onHostCommand = func(id string, cmd platform.WebViewCommand) {
		if id == "root/wv1" && cmd.Kind == platform.WebViewCmdReply {
			leaked = append(leaked, fmt.Sprintf("%s:%d", id, cmd.ReqID))
		}
	}

	a := newApp(plat, pcTestFonts(t))
	a.SetQuitOnLastWindowClosed(false)
	defer a.shutdown()

	label := "frame1"
	script := "console.log(1);"
	v := newView(func(cx *Cx) Element {
		wv1 = cx.WebView("wv1")
		return Div().ID("root").Column().
			Child(Text(label)).
			Child(WebView("wv1").Width(100).Height(50).Script(script)).
			Child(WebView("wv2").Width(100).Height(50).URL("https://example.com/2"))
	})
	win := a.OpenWindow(WindowOptions{Width: 300, Height: 200}, v)
	rt := win.rt
	rt.produceFrame(true)

	// Second frame resolves wv1 handle against mounted host registry.
	label = "frame2"
	rt.invalidate(v)
	rt.produceFrame(true)

	st1 := rt.hosts["root/wv1"]
	if st1 == nil {
		t.Fatal("missing host root/wv1")
	}
	st1.dialog = &WebDialog{Kind: WebDialogAlert, w: rt, st: st1, req: 42}

	closeOnAX = true
	label = "frame3"
	script = "console.log(2);"
	rt.invalidate(v)
	rt.produceFrame(true)

	if len(leaked) != 0 {
		t.Fatalf("closed host received oldReplies HostCommand after SetAccessibility close: %v", leaked)
	}
	if rt.hosts["root/wv1"] != nil {
		t.Fatal("closed host root/wv1 still registered")
	}

	// Normal recreate without Close delivers oldReplies while host remains in lastHosts,
	// and skips oldReplies when absent from lastHosts even if closedHosts is empty.
	st2 := rt.hosts["root/wv2"]
	if st2 == nil {
		t.Fatal("missing host root/wv2")
	}
	var gotWV2 []uint64
	plat.onHostCommand = func(id string, cmd platform.WebViewCommand) {
		if id == "root/wv2" && cmd.Kind == platform.WebViewCmdReply {
			gotWV2 = append(gotWV2, cmd.ReqID)
		}
	}
	rt.closedHosts = nil
	rt.executeHostReplies([]pendingHostReply{{st: st2, cmd: platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: 9}}}, false)
	if !slices.Equal(gotWV2, []uint64{9}) {
		t.Fatalf("live oldReply skipped unexpectedly: %v", gotWV2)
	}
	savedLast := rt.lastHosts
	rt.lastHosts = nil
	rt.executeHostReplies([]pendingHostReply{{st: st2, cmd: platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: 10}}}, false)
	mismatched := slices.Clone(savedLast)
	for i := range mismatched {
		if mismatched[i].ID == st2.id {
			mismatched[i].Config = platform.WebViewConfig{Script: "different"}
		}
	}
	rt.lastHosts = mismatched
	rt.executeHostReplies([]pendingHostReply{{st: st2, cmd: platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: 11}}}, false)
	rt.lastHosts = savedLast
	if len(gotWV2) != 1 {
		t.Fatalf("absent/mismatched-config oldReply leaked: %v", gotWV2)
	}
}

func TestThreeDimensionalInterruptScopes(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Width(240).Height(160)
	}))
	h.do(func() {
		rt := h.w
		tok := rt.interact.armCapture("root/a", Point{}, true)
		rt.interact.middlePress = "root/b"
		rt.interact.scroll = scrollbarDragState{id: "root/s"}
		rt.interact.setHostHover("root/hv", &hostState{id: "root/hv"})

		// Gesture scope with non-matching token leaves active gesture intact.
		rt.retireInterruptInternal(interruptRequest{
			reason:   retireCaptureLost,
			scope:    interruptScopeGesture,
			delivery: interruptSilent,
			token:    tok + 99,
		})
		if rt.captureID() != "root/a" {
			t.Fatalf("non-matching gesture scope cleared capture %q", rt.captureID())
		}

		// Target scope clears only matching target.
		rt.retireInterruptInternal(interruptRequest{
			reason:   retireCaptureLost,
			scope:    interruptScopeTarget,
			delivery: interruptSilent,
			targetID: "root/s",
		})
		if rt.interact.scroll.id != "" || rt.interact.middlePress != "root/b" || rt.captureID() != "root/a" {
			t.Fatalf("target scope touched unrelated owners: scroll=%q middle=%q cap=%q",
				rt.interact.scroll.id, rt.interact.middlePress, rt.captureID())
		}

		// Host scope clears only matching host session.
		rt.retireInterruptInternal(interruptRequest{
			reason:   retireCaptureLost,
			scope:    interruptScopeHost,
			delivery: interruptSilent,
			hostID:   "root/hv",
		})
		if rt.interact.hostHoverID() != "" || rt.captureID() != "root/a" {
			t.Fatalf("host scope mismatch: hostHover=%q cap=%q", rt.interact.hostHoverID(), rt.captureID())
		}

		// Matching gesture scope retires active capture and matching normalUp.
		rt.interact.normalUp = normalUpState{active: true, id: "root/a", token: tok}
		rt.retireInterruptInternal(interruptRequest{
			reason:   retireCaptureLost,
			scope:    interruptScopeGesture,
			delivery: interruptSilent,
			token:    tok,
		})
		if rt.captureID() != "" || rt.interact.normalUp.active {
			t.Fatalf("matching gesture scope did not clear capture/normalUp: cap=%q normalUp=%+v", rt.captureID(), rt.interact.normalUp)
		}

		// Target scope clears matching normalUp without touching other tokens.
		rt.interact.normalUp = normalUpState{active: true, id: "root/n", token: 77}
		rt.retireInterruptInternal(interruptRequest{
			reason:   retireCaptureLost,
			scope:    interruptScopeTarget,
			delivery: interruptSilent,
			targetID: "root/n",
			token:    77,
		})
		if rt.interact.normalUp.active {
			t.Fatalf("matching target scope did not clear normalUp: %+v", rt.interact.normalUp)
		}
	})
}

func TestWaiterClosedDrainCapAndPanicZeroCallback(t *testing.T) {
	t.Run("closed_drain_delivers_all_waiters_and_posts_reentrant_tail", func(t *testing.T) {
		// Subcase A: 1050 pre-existing waiters all fire synchronously in round 1 on close.
		platA := &pcTestPlatform{}
		aA := newApp(platA, pcTestFonts(t))
		aA.SetQuitOnLastWindowClosed(false)
		defer aA.shutdown()

		winA := aA.OpenWindow(WindowOptions{Width: 200, Height: 120}, emptyView())
		rtA := winA.rt
		rtA.produceFrame(true)
		const preTotal = maxClosedWaiterPasses + 26
		preCount := 0
		preOrderOK := true
		for i := range preTotal {
			idx := i
			rtA.addWaiter(&waiter{
				idle:     true,
				afterRev: rtA.semRev + 100,
				done: func(uint64, bool) {
					if preCount != idx {
						preOrderOK = false
					}
					preCount++
				},
			}, time.Hour)
		}
		rtA.closeRuntime()
		if preCount != preTotal || !preOrderOK || len(rtA.waiters) != 0 {
			t.Fatalf("pre-existing close waiters lost or reordered: count=%d/%d orderOK=%v left=%d",
				preCount, preTotal, preOrderOK, len(rtA.waiters))
		}

		// Subcase B: Reentrant chain > maxClosedWaiterPasses yields via app.post instead of dropping waiters.
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		win := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, emptyView())
		rt := win.rt
		rt.produceFrame(true)

		total := maxClosedWaiterPasses + 26
		var count int
		orderOK := true
		var last *waiter
		var register func(idx int)
		register = func(idx int) {
			wt := &waiter{
				idle:     true,
				afterRev: rt.semRev + 100,
				done: func(uint64, bool) {
					if count != idx {
						orderOK = false
					}
					count++
					if idx+1 < total {
						register(idx + 1)
					}
				},
			}
			last = wt
			rt.addWaiter(wt, time.Hour)
		}
		register(0)
		rt.closeRuntime()

		if count != maxClosedWaiterPasses || len(rt.waiters) != 1 {
			t.Fatalf("sync closed waiter passes = %d (left=%d), want %d (left=1)", count, len(rt.waiters), maxClosedWaiterPasses)
		}
		for range 8 {
			fn, ok := plat.popOne()
			if !ok {
				break
			}
			fn()
		}
		if count != total || !orderOK || len(rt.waiters) != 0 {
			t.Fatalf("continued closed waiters mismatch: count=%d/%d orderOK=%v left=%d",
				count, total, orderOK, len(rt.waiters))
		}
		if last == nil || !last.resolved || last.timer != nil {
			t.Fatalf("final resumed waiter was not resolved cleanly: %+v", last)
		}
	})

	t.Run("normal_panic_after_setting_closed_never_invokes_defer_callbacks", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element { return Div().ID("root") }))
		h.do(func() {
			wt1Calls := 0
			h.w.needsFrame = true
			h.w.addWaiter(&waiter{
				idle: true,
				done: func(uint64, bool) {
					h.w.closed = true
					panic("set closed then panic")
				},
			}, 0)
			h.w.addWaiter(&waiter{
				idle: true,
				done: func(uint64, bool) {
					wt1Calls++
				},
			}, 0)
			h.w.needsFrame = false

			var rec any
			func() {
				defer func() { rec = recover() }()
				h.w.resolveWaiters()
			}()
			if rec != "set closed then panic" {
				t.Fatalf("recovered = %v, want set closed then panic", rec)
			}
			if wt1Calls != 0 {
				t.Fatalf("defer invoked wt1 during panic unwind: calls=%d", wt1Calls)
			}
			if h.w.waiterDrain != waiterDrainIdle {
				t.Fatalf("waiterDrain = %d, want idle", h.w.waiterDrain)
			}
			if len(h.w.waiters) != 1 {
				t.Fatalf("expected wt1 preserved until next drain, got %d waiter(s)", len(h.w.waiters))
			}

			h.w.resolveWaiters()
			if wt1Calls != 1 || len(h.w.waiters) != 0 {
				t.Fatalf("subsequent drain did not resolve wt1: calls=%d remaining=%d", wt1Calls, len(h.w.waiters))
			}
		})
	})
}

func TestInterPassHostIMEOrdersBeforeSyncHostsAndNonCommitFlushes(t *testing.T) {
	t.Run("inter_pass_hide_commit_hostIME_precedes_syncHosts_same_instance", func(t *testing.T) {
		plat := &commitCompTestPlatform{pcTestPlatform: &pcTestPlatform{supportsHost: true, compositedHost: true, commitsOnBlur: true}}
		var order []string
		plat.onHostIME = func(id string, ev platform.HostIMEEvent) {
			order = append(order, fmt.Sprintf("hostIME:%s:%d:%s", id, ev.Kind, ev.Text))
		}
		plat.onSyncHosts = func(specs []platform.HostSpec) {
			order = append(order, fmt.Sprintf("syncHosts:%d", len(specs)))
		}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		pass := 0
		var rt *windowRuntime
		plat.onCommitComp = func() {
			rt.preeditInput("", 0)
			rt.textInput("ab")
		}
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(30)
			if pass == 1 {
				h = 64
			}
			return Div().ID("root").Column().Child(
				WebView("wv").Width(120).Height(60).Script("console.log(1);"),
				Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = 2
						cx.Window().Hide()
						if len(order) != 0 {
							t.Errorf("inter-pass HostIME fired synchronously: %v", order)
						}
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		order = nil
		rt.setFocusID("root/wv")
		rt.composing = true
		rt.preedit = "ab"
		pass = 1
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		want := []string{
			fmt.Sprintf("hostIME:root/wv:%d:", platform.HostIMEPreedit),
			fmt.Sprintf("hostIME:root/wv:%d:ab", platform.HostIMECommit),
			"syncHosts:1",
		}
		if !slices.Equal(order, want) {
			t.Fatalf("HostIME order = %v, want %v", order, want)
		}
		if len(rt.pendingHostIMEs) != 0 || len(rt.pendingInputs) != 0 {
			t.Fatalf("pending queues leaked: hostIME=%d inputs=%d", len(rt.pendingHostIMEs), len(rt.pendingInputs))
		}
	})

	t.Run("inter_pass_hide_hostIME_suppressed_on_recreate", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, compositedHost: true, commitsOnBlur: true}
		var order []string
		plat.onHostIME = func(id string, ev platform.HostIMEEvent) {
			order = append(order, fmt.Sprintf("hostIME:%s:%d:%s", id, ev.Kind, ev.Text))
		}
		plat.onSyncHosts = func(specs []platform.HostSpec) {
			order = append(order, fmt.Sprintf("syncHosts:%d", len(specs)))
		}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		pass := 0
		script := "console.log(1);"
		var rt *windowRuntime
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(30)
			if pass == 1 {
				h = 64
			}
			return Div().ID("root").Column().Child(
				WebView("wv").Width(120).Height(60).Script(script),
				Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = 2
						cx.Window().Hide()
						if len(order) != 0 {
							t.Errorf("inter-pass HostIME fired synchronously: %v", order)
						}
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		order = nil
		rt.setFocusID("root/wv")
		rt.composing = true
		rt.preedit = "ghost"
		pass = 1
		script = "console.log(2);"
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		if !slices.Equal(order, []string{"syncHosts:0", "syncHosts:1"}) {
			t.Fatalf("recreated host leaked stale HostIME: order=%v", order)
		}
		if len(rt.pendingHostIMEs) != 0 {
			t.Fatalf("pendingHostIMEs leaked: %d", len(rt.pendingHostIMEs))
		}
	})

	t.Run("setAX_reentrant_hide_hostIME_precedes_syncHosts", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, compositedHost: true, commitsOnBlur: true, publishesAX: true}
		var order []string
		hideOnAX := false
		var rt *windowRuntime
		plat.onSetAX = func(*platform.AXNode) {
			if hideOnAX {
				hideOnAX = false
				rt.handle.Hide()
			}
		}
		plat.onHostIME = func(id string, ev platform.HostIMEEvent) {
			order = append(order, fmt.Sprintf("hostIME:%s:%d:%s", id, ev.Kind, ev.Text))
		}
		plat.onSyncHosts = func(specs []platform.HostSpec) {
			order = append(order, fmt.Sprintf("syncHosts:%d", len(specs)))
		}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Child(WebView("wv").Width(120).Height(60))
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		order = nil
		rt.setFocusID("root/wv")
		rt.composing = true
		rt.preedit = "ax"
		rt.republishAX = true
		hideOnAX = true
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		want := []string{fmt.Sprintf("hostIME:root/wv:%d:ax", platform.HostIMECommit), "syncHosts:1"}
		if !slices.Equal(order, want) {
			t.Fatalf("SetAX reentrant HostIME order = %v, want %v", order, want)
		}
		if len(rt.pendingHostIMEs) != 0 {
			t.Fatalf("pendingHostIMEs leaked: %d", len(rt.pendingHostIMEs))
		}
	})

	t.Run("non_commit_exit_and_nested_non_commit_flush_pendingHostIMEs", func(t *testing.T) {
		plat := &pcTestPlatform{supportsHost: true, compositedHost: true, commitsOnBlur: true}
		var order []string
		plat.onHostIME = func(id string, ev platform.HostIMEEvent) {
			order = append(order, fmt.Sprintf("hostIME:%s:%d:%s", id, ev.Kind, ev.Text))
		}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		hideOnGeom := false
		win := a.OpenWindow(WindowOptions{
			Width:  240,
			Height: 160,
			OnGeometryChange: func(cx *Cx) {
				if hideOnGeom {
					hideOnGeom = false
					order = append(order, "geom:hide")
					cx.Window().Hide()
					order = append(order, "geom:after")
				}
			},
		}, newView(func(*Cx) Element {
			return Div().ID("root").Child(WebView("wv").Width(120).Height(60))
		}))
		defer win.Close()
		rt := win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/wv")
		rt.composing = true
		rt.preedit = "nc"
		hideOnGeom = true
		rt.geometryDirty = true
		rt.needsFrame = true
		rt.repaint = true
		rt.produceFrame(true)

		want := []string{"geom:hide", "geom:after", fmt.Sprintf("hostIME:root/wv:%d:nc", platform.HostIMECommit)}
		if !slices.Equal(order, want) {
			t.Fatalf("non-commit exit HostIME order = %v, want %v", order, want)
		}
		if len(rt.pendingHostIMEs) != 0 {
			t.Fatalf("pendingHostIMEs leaked on non-commit exit: %d", len(rt.pendingHostIMEs))
		}

		// Nested non-commit exit inside outer phaseDraining also flushes pendingHostIMEs.
		order = nil
		rt.hidden = false
		rt.composing = true
		rt.preedit = "nested"
		hideOnGeom = true
		rt.geometryDirty = true
		rt.needsFrame = false
		rt.commitPhase = phaseDraining
		rt.produceFrame(false)
		rt.commitPhase = phaseIdle

		wantNested := []string{"geom:hide", "geom:after", fmt.Sprintf("hostIME:root/wv:%d:nested", platform.HostIMECommit)}
		if !slices.Equal(order, wantNested) {
			t.Fatalf("nested non-commit exit HostIME order = %v, want %v", order, wantNested)
		}
		if len(rt.pendingHostIMEs) != 0 {
			t.Fatalf("pendingHostIMEs leaked on nested non-commit exit: %d", len(rt.pendingHostIMEs))
		}
	})
}

func TestInterPassDeferredIMEAtomicCommit(t *testing.T) {
	t.Run("pass1_sees_unmutated_edit_and_consistent_layout_text", func(t *testing.T) {
		plat := &pcTestPlatform{commitsOnBlur: true}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		prop := "init"
		pass := 0
		sawPass1Text := ""
		sawPass1Resolved := ""
		var events []string
		var rt *windowRuntime
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(30)
			if pass == 1 {
				h = 64
			}
			if pass == 2 {
				if st := rt.states["root/tf"]; st != nil && st.edit != nil {
					sawPass1Text = st.edit.text
				}
				if rt.presented != nil {
					sawPass1Resolved = rt.resolvedFieldText(rt.presented.byID.get("root/tf"))
				}
			}
			return Div().ID("root").Column().Width(240).Height(160).Child(
				TextField("tf", prop).Height(30).OnChange(func(cx *Cx, s string) {
					events = append(events, "change:"+s)
					prop = s
					cx.Notify()
				}),
				Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = 2
						events = append(events, "size:hide")
						cx.Window().Hide()
						events = append(events, "size:after")
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		ed := rt.states["root/tf"].edit
		ed.move(len(ed.text), false)
		rt.composing = true
		rt.preedit = "!"
		pass = 1
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		if sawPass1Text != "init" || sawPass1Resolved != "init" {
			t.Fatalf("pass 1 observed premature edit mutation: edit=%q resolved=%q", sawPass1Text, sawPass1Resolved)
		}
		if !slices.Equal(events, []string{"size:hide", "size:after", "change:init!"}) {
			t.Fatalf("events = %v, want [size:hide size:after change:init!]", events)
		}
		if ed.text != "init!" {
			t.Fatalf("final edit text = %q, want %q", ed.text, "init!")
		}
	})

	t.Run("external_ime_enqueues_pending_inputs_and_replays_in_order", func(t *testing.T) {
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		prop := "xy"
		pass := 0
		sawPass1 := ""
		var events []string
		var rt *windowRuntime
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(30)
			if pass == 1 {
				h = 64
			}
			if pass == 2 {
				if st := rt.states["root/tf"]; st != nil && st.edit != nil {
					sawPass1 = st.edit.text
				}
			}
			return Div().ID("root").Column().Width(240).Height(160).Child(
				Editor("tf", prop).Height(40).
					OnChange(func(cx *Cx, s string) {
						events = append(events, "change:"+s)
						prop = s
						cx.Notify()
					}).
					Complete(func(*Cx, *CompletionRequest) {
						events = append(events, "complete")
					}),
				Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(*Cx, Size) {
					if pass == 1 {
						pass = 2
						events = append(events, "size:before")
						ph := (*platformHandler)(rt)
						// External empty Preedit must enqueue with the rest of the batch instead of clearing early.
						ph.Preedit("", 0)
						ph.Preedit("z", 1)
						ph.Preedit("", 0)
						ph.Text("z")
						ph.ReplaceText(0, 2, "ab")
						ph.SelectText(1, 3)
						if !rt.composing {
							t.Errorf("external empty Preedit cleared composition prematurely during inter-pass")
						}
						if got := rt.states["root/tf"].edit.text; got != "xy" {
							t.Errorf("external IME mutated text synchronously during inter-pass: %q", got)
						}
						if len(rt.pendingInputs) != 6 {
							t.Errorf("expected 6 queued IME inputs, got %d", len(rt.pendingInputs))
						}
						events = append(events, "size:after")
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		ed := rt.states["root/tf"].edit
		ed.move(len(ed.text), false)
		rt.composing = true
		rt.preedit = "old"
		pass = 1
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		if sawPass1 != "xy" {
			t.Fatalf("pass 1 observed premature text: %q", sawPass1)
		}
		want := []string{"size:before", "size:after", "change:xyz", "complete", "change:abz", "complete"}
		if !slices.Equal(events, want) {
			t.Fatalf("events = %v, want %v", events, want)
		}
		if ed.text != "abz" || ed.anchor != 1 || ed.caret != 3 {
			t.Fatalf("replayed IME state = text:%q sel:[%d,%d], want abz [1,3]", ed.text, ed.anchor, ed.caret)
		}
	})

	t.Run("hide_ime_commit_validation_guards", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			run  func(t *testing.T, rt *windowRuntime)
		}{
			{
				name: "date_segment_swapped_to_plain_textfield",
				run: func(t *testing.T, rt *windowRuntime) {
					t.Helper()
					called := 0
					n := rt.presented.byID.get("root/tf")
					n.attrs = &semAttrs{dateSegment: &dateSegmentInput{text: func(*Cx, string) { called++ }}}
					rt.dispatchPostCommitHideIMECommit(postCommitEvent{kind: postCommitHideIMECommit, id: "root/tf", text: "9", isDateSegment: false, editEpoch: rt.states["root/tf"].edit.epoch})
					n.attrs = nil
					rt.dispatchPostCommitHideIMECommit(postCommitEvent{kind: postCommitHideIMECommit, id: "root/tf", text: "9", isDateSegment: true})
					if called != 0 || rt.states["root/tf"].edit.text != "init" {
						t.Fatalf("kind mismatch leaked: called=%d text=%q", called, rt.states["root/tf"].edit.text)
					}
				},
			},
			{
				name: "stale_edit_epoch_dropped",
				run: func(t *testing.T, rt *windowRuntime) {
					t.Helper()
					ed := rt.states["root/tf"].edit
					rt.dispatchPostCommitHideIMECommit(postCommitEvent{kind: postCommitHideIMECommit, id: "root/tf", text: "9", editEpoch: ed.epoch + 99})
					if ed.text != "init" {
						t.Fatalf("stale editEpoch committed: %q", ed.text)
					}
				},
			},
			{
				name: "hidden_node_and_modal_blocked_dropped",
				run: func(t *testing.T, rt *windowRuntime) {
					t.Helper()
					ed := rt.states["root/tf"].edit
					n := rt.presented.byID.get("root/tf")
					n.hidden = true
					rt.dispatchPostCommitHideIMECommit(postCommitEvent{kind: postCommitHideIMECommit, id: "root/tf", text: "9", editEpoch: ed.epoch})
					n.hidden = false
					rt.app.ownedModalFilePanels = 1
					rt.modalFilePanels = 1
					rt.dispatchPostCommitHideIMECommit(postCommitEvent{kind: postCommitHideIMECommit, id: "root/tf", text: "9", editEpoch: ed.epoch})
					rt.modalFilePanels = 0
					rt.app.ownedModalFilePanels = 0
					if ed.text != "init" {
						t.Fatalf("hidden/modal-blocked node committed: %q", ed.text)
					}
				},
			},
			{
				name: "hide_editor_commit_skips_completion",
				run: func(t *testing.T, rt *windowRuntime) {
					t.Helper()
					completed := 0
					win2 := rt.app.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
						return Div().ID("r2").Child(Editor("ed", "init").Height(40).Complete(func(*Cx, *CompletionRequest) {
							completed++
						}))
					}))
					defer win2.Close()
					rt2 := win2.rt
					rt2.produceFrame(true)
					rt2.setFocusID("r2/ed")
					ed2 := rt2.states["r2/ed"].edit
					rt2.dispatchPostCommitHideIMECommit(postCommitEvent{kind: postCommitHideIMECommit, id: "r2/ed", text: "!", editEpoch: ed2.epoch})
					if completed != 0 {
						t.Fatalf("postCommitHideIMECommit triggered Editor.Complete %d times", completed)
					}
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				plat := &pcTestPlatform{commitsOnBlur: true}
				a := newApp(plat, pcTestFonts(t))
				a.SetQuitOnLastWindowClosed(false)
				defer a.shutdown()
				win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
					return Div().ID("root").Child(TextField("tf", "init").Height(30))
				}))
				defer win.Close()
				rt := win.rt
				rt.produceFrame(true)
				rt.setFocusID("root/tf")
				tc.run(t, rt)
			})
		}
	})

	t.Run("b3_hide_runs_synchronously_and_direct_commit_keeps_framePhase_idle", func(t *testing.T) {
		plat := &pcTestPlatform{commitsOnBlur: true}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		var events []string
		var rt *windowRuntime
		hideInB3 := false
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Div().ID("hover").Width(80).Height(40).OnPointerLeave(func(*Cx) {
					events = append(events, "leave")
				}),
				TextField("tf", "init").Height(30).OnChange(func(*Cx, string) {
					if hideInB3 {
						hideInB3 = false
						events = append(events, "b3:hide")
						rt.handle.Hide()
						events = append(events, "b3:after")
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.interact.hover.chain = []string{"root/hover"}
		rt.framePhase = framePostCommit
		rt.commitPhase = phaseDraining
		hideInB3 = true
		rt.postCommit = append(rt.postCommit, postCommitEvent{
			kind:   postCommitTextChange,
			id:     "root/tf",
			owner:  rt.root,
			onText: rt.presented.byID.get("root/tf").tf.onChange,
		})
		rt.drainPostCommit()
		rt.framePhase = frameIdle
		if !slices.Equal(events, []string{"b3:hide", "leave", "b3:after"}) {
			t.Fatalf("B3 Hide did not run leaves synchronously: %v", events)
		}

		// Direct commit(f) keeps framePhase at frameIdle throughout.
		rt.hidden = false
		rt.commit(rt.presented)
		if rt.framePhase != frameIdle || rt.commitPhase != phaseIdle {
			t.Fatalf("direct commit mutated phases: framePhase=%d commitPhase=%d", rt.framePhase, rt.commitPhase)
		}

		// runInternalCommit panic clears pendingHostIMEs and postCommit.
		rt.pendingHostIMEs = []pendingHostIME{{id: "root/wv", ev: platform.HostIMEEvent{Kind: platform.HostIMEPreedit}}}
		var rec any
		func() {
			defer func() { rec = recover() }()
			rt.runInternalCommit(nil, func() {
				rt.enqueuePostCommitError(errors.New("drop"))
				panic("internal boom")
			})
		}()
		if rec != "internal boom" || len(rt.pendingHostIMEs) != 0 || len(rt.postCommit) != 0 || rt.commitPhase != phaseIdle {
			t.Fatalf("runInternalCommit panic leaked state: rec=%v hostIME=%d postCommit=%d phase=%d",
				rec, len(rt.pendingHostIMEs), len(rt.postCommit), rt.commitPhase)
		}
	})
}

func TestIMESourceConvergenceGuards(t *testing.T) {
	t.Run("inter_pass_external_preedit_clear_and_text_enqueue_whole_batch", func(t *testing.T) {
		// Subcase A: TextField keeps composition intact for same-turn Hide settlement.
		plat := &pcTestPlatform{commitsOnBlur: true}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		pass := 0
		var events []string
		var rt *windowRuntime
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(30)
			if pass == 1 {
				h = 64
			}
			return Div().ID("root").Column().Width(240).Height(160).Child(
				TextField("tf", "").Height(30).OnChange(func(_ *Cx, s string) {
					events = append(events, "change:"+s)
				}),
				Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(cx *Cx, _ Size) {
					if pass == 1 {
						pass = 2
						ph := (*platformHandler)(rt)
						ph.Preedit("", 0)
						ph.Text("你")
						if !rt.composing || len(rt.pendingInputs) != 2 {
							t.Errorf("external IME batch split: composing=%v pending=%d", rt.composing, len(rt.pendingInputs))
						}
						cx.Window().Hide()
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		rt.composing = true
		rt.preedit = "old"
		pass = 1
		rt.invalidate(rt.root)
		rt.produceFrame(true)

		if !slices.Equal(events, []string{"change:old"}) {
			t.Fatalf("same-turn Hide after queued external clear lost composition: %v", events)
		}

		// Subcase B: Composited WebView keeps Preedit("", 0) and Text("你") in the same pendingInputs queue.
		platWV := &pcTestPlatform{supportsHost: true, compositedHost: true}
		var hostOrder []string
		platWV.onHostIME = func(id string, ev platform.HostIMEEvent) {
			hostOrder = append(hostOrder, fmt.Sprintf("%s:%d:%s", id, ev.Kind, ev.Text))
		}
		aWV := newApp(platWV, pcTestFonts(t))
		aWV.SetQuitOnLastWindowClosed(false)
		defer aWV.shutdown()

		passWV := 0
		var rtWV *windowRuntime
		winWV := aWV.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			h := float32(30)
			if passWV == 1 {
				h = 64
			}
			return Div().ID("root").Column().Width(240).Height(160).Child(
				WebView("wv").Width(120).Height(60),
				Div().ID("sizer").Width(120).Height(h).OnSizeChange(func(*Cx, Size) {
					if passWV == 1 {
						passWV = 2
						ph := (*platformHandler)(rtWV)
						ph.Preedit("", 0)
						ph.Text("你")
						if len(rtWV.pendingInputs) != 2 || len(rtWV.pendingHostIMEs) != 0 {
							t.Errorf("composited WebView IME split across queues: inputs=%d hostIMEs=%d", len(rtWV.pendingInputs), len(rtWV.pendingHostIMEs))
						}
					}
				}),
			)
		}))
		defer winWV.Close()
		rtWV = winWV.rt
		rtWV.produceFrame(true)

		rtWV.setFocusID("root/wv")
		rtWV.composing = true
		rtWV.preedit = "old"
		passWV = 1
		rtWV.invalidate(rtWV.root)
		rtWV.produceFrame(true)

		wantWV := []string{
			fmt.Sprintf("root/wv:%d:", platform.HostIMEPreedit),
			fmt.Sprintf("root/wv:%d:你", platform.HostIMECommit),
		}
		if !slices.Equal(hostOrder, wantWV) {
			t.Fatalf("composited WebView replayed HostIME order = %v, want %v", hostOrder, wantWV)
		}
	})

	t.Run("internal_setPlatTextInput_preedit_clear_bypasses_pending_queue", func(t *testing.T) {
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		var rt *windowRuntime
		reentered := false
		plat.onSetTextInput = func(ti *platform.TextInput) {
			if ti == nil && rt != nil && rt.composing {
				reentered = true
				(*platformHandler)(rt).Preedit("", 0)
			}
		}
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Child(TextField("tf", "").Height(30))
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		rt.composing = true
		rt.preedit = "comp"
		rt.framePhase = framePreCommit
		rt.enqueuePendingText("queued")
		rt.setPlatTextInput(nil)
		rt.framePhase = frameIdle

		if !reentered || rt.composing || rt.imeCommitPending || len(rt.pendingInputs) != 1 || rt.pendingInputs[0].text != "queued" {
			t.Fatalf("internal SetTextInput clear misrouted: reentered=%v composing=%v commitPending=%v pending=%+v",
				reentered, rt.composing, rt.imeCommitPending, rt.pendingInputs)
		}
	})

	t.Run("commit_composition_defers_replace_and_select_text", func(t *testing.T) {
		plat := &commitCompTestPlatform{pcTestPlatform: &pcTestPlatform{commitsOnBlur: true}}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		var events []string
		var rt *windowRuntime
		plat.onCommitComp = func() {
			ph := (*platformHandler)(rt)
			ph.ReplaceText(0, 2, "zz")
			ph.SelectText(0, 1)
			if len(events) != 0 {
				t.Errorf("CommitComposition ran ReplaceText/SelectText synchronously: %v", events)
			}
			if len(rt.pendingInputs) != 2 {
				t.Errorf("expected ReplaceText and SelectText queued, got %d", len(rt.pendingInputs))
			}
		}
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Editor("tf", "xy").Height(40).
					OnChange(func(_ *Cx, s string) { events = append(events, "change:"+s) }).
					Complete(func(*Cx, *CompletionRequest) { events = append(events, "complete") }),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		rt.composing = true
		rt.preedit = "old"
		rt.framePhase = framePreCommit
		rt.settleCompositionBeforeHide(false)
		rt.framePhase = frameIdle

		if len(events) != 0 || rt.states["root/tf"].edit.text != "xy" {
			t.Fatalf("ReplaceText/SelectText during CommitComposition mutated synchronously: events=%v text=%q",
				events, rt.states["root/tf"].edit.text)
		}
	})

	t.Run("b3_with_pending_ime_preserves_fifo_without_preempting", func(t *testing.T) {
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		prop := ""
		var events []string
		var rt *windowRuntime
		inject := false
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Child(
				TextField("tf", prop).Height(30).OnChange(func(cx *Cx, s string) {
					events = append(events, "change:"+s)
					prop = s
					cx.Notify()
					if inject {
						inject = false
						ph := (*platformHandler)(rt)
						ph.Preedit("2", 1)
						ph.Preedit("", 0)
						ph.Text("2")
						ph.ReplaceText(0, 1, "9")
						ph.SelectText(0, 2)
						if len(rt.pendingInputs) != 6 {
							t.Errorf("B3 IME preempted pending queue: len=%d", len(rt.pendingInputs))
						}
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		rt.framePhase = framePostCommit
		rt.commitPhase = phaseDraining
		rt.enqueuePendingText("1")
		inject = true
		rt.postCommit = append(rt.postCommit, postCommitEvent{
			kind:   postCommitTextChange,
			id:     "root/tf",
			owner:  rt.root,
			onText: rt.presented.byID.get("root/tf").tf.onChange,
		})
		rt.drainPostCommit()
		rt.framePhase = frameIdle
		rt.runInputSafeExit()

		want := []string{"change:", "change:1", "change:12", "change:92"}
		if !slices.Equal(events, want) {
			t.Fatalf("B3 FIFO IME events = %v, want %v", events, want)
		}
		ed := rt.states["root/tf"].edit
		if ed.text != "92" || ed.anchor != 0 || ed.caret != 2 {
			t.Fatalf("B3 FIFO final state = text:%q sel:[%d,%d], want 92 [0,2]", ed.text, ed.anchor, ed.caret)
		}
	})

	t.Run("date_segment_leave_preedit_and_remount_epoch_guard", func(t *testing.T) {
		plat := &pcTestPlatform{commitsOnBlur: true}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		show := true
		var got []string
		var rt *windowRuntime
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			d := Div().ID("root").Width(240).Height(160)
			if show {
				d.Child(TextField("seg", "01").Height(30))
			}
			return d
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		attach := func() *editState {
			t.Helper()
			rt.setFocusID("root/seg")
			n := rt.presented.byID.get("root/seg")
			n.attrs = &semAttrs{dateSegment: &dateSegmentInput{
				text: func(_ *Cx, s string) { got = append(got, s) },
			}}
			return rt.fieldEdit(n)
		}

		// Live dateSegment commits via leavePreedit -> enqueueHideIMECommit.
		attach()
		rt.composing = true
		rt.preedit = "07"
		rt.framePhase = framePreCommit
		rt.leavePreedit("")
		rt.framePhase = frameIdle
		rt.drainPostCommit()
		if !slices.Equal(got, []string{"07"}) {
			t.Fatalf("live dateSegment leavePreedit got %v, want [07]", got)
		}

		// Unmount + remount under same ID advances editEpoch and drops stale hide IME commit.
		got = nil
		attach()
		rt.composing = true
		rt.preedit = "99"
		rt.framePhase = framePreCommit
		rt.leavePreedit("")
		rt.framePhase = frameIdle
		if len(rt.postCommit) != 1 {
			t.Fatalf("expected 1 queued hide IME commit, got %d", len(rt.postCommit))
		}
		staleEv := rt.postCommit[0]
		rt.postCommit = nil

		show = false
		rt.invalidate(rt.root)
		rt.produceFrame(true)
		show = true
		rt.invalidate(rt.root)
		rt.produceFrame(true)
		newEd := attach()
		if newEd.epoch == staleEv.editEpoch {
			t.Fatalf("remounted dateSegment reused stale editEpoch %d", newEd.epoch)
		}

		rt.dispatchPostCommitHideIMECommit(staleEv)
		if len(got) != 0 {
			t.Fatalf("stale hide IME commit leaked to remounted dateSegment: %v", got)
		}
	})

	t.Run("hide_commit_composition_with_queued_pending_in_b3_does_not_drop_text", func(t *testing.T) {
		plat := &commitCompTestPlatform{pcTestPlatform: &pcTestPlatform{commitsOnBlur: true}}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		var events []string
		var rt *windowRuntime
		plat.onCommitComp = func() {
			ph := (*platformHandler)(rt)
			ph.Preedit("", 0)
			ph.Text("kept")
		}
		hideInB3 := false
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Child(
				TextField("tf", "").Height(30).OnChange(func(_ *Cx, s string) {
					events = append(events, "change:"+s)
					if hideInB3 {
						hideInB3 = false
						rt.handle.Hide()
					}
				}),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		rt.composing = true
		rt.preedit = "kept"
		rt.framePhase = framePostCommit
		rt.commitPhase = phaseDraining
		rt.enqueuePendingText("queued")
		hideInB3 = true
		rt.postCommit = append(rt.postCommit, postCommitEvent{
			kind:   postCommitTextChange,
			id:     "root/tf",
			owner:  rt.root,
			onText: rt.presented.byID.get("root/tf").tf.onChange,
		})
		rt.drainPostCommit()
		rt.framePhase = frameIdle

		if !slices.Equal(events, []string{"change:", "change:kept"}) {
			t.Fatalf("B3 Hide CommitComposition with queued pending dropped text: %v", events)
		}
	})

	t.Run("safe_exit_replay_continuation_keeps_new_ime_in_fifo_order", func(t *testing.T) {
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		prop := ""
		var rt *windowRuntime
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Child(
				TextField("tf", prop).Height(30).OnChange(func(_ *Cx, s string) { prop = s }),
			)
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		rt.setFocusID("root/tf")
		// Queue more than maxPendingInputsPerTurn items so safe-exit schedules a continuation.
		for range maxPendingInputsPerTurn + 2 {
			rt.enqueuePendingText("a")
		}
		rt.runInputSafeExit()
		if !rt.pendingInputContinueQueued || len(rt.pendingInputs) != 2 {
			t.Fatalf("expected continuation queued with 2 remaining items, got queued=%v len=%d",
				rt.pendingInputContinueQueued, len(rt.pendingInputs))
		}
		// While continuation is pending, new external IME must enqueue behind the remaining items.
		ph := (*platformHandler)(rt)
		ph.Preedit("z", 1)
		ph.Preedit("", 0)
		ph.Text("z")
		if len(rt.pendingInputs) != 5 {
			t.Fatalf("IME preempted pending continuation queue: len=%d", len(rt.pendingInputs))
		}
		for range 8 {
			fn, ok := plat.popOne()
			if !ok {
				break
			}
			fn()
		}
		want := strings.Repeat("a", maxPendingInputsPerTurn+2) + "z"
		if got := rt.states["root/tf"].edit.text; got != want {
			t.Fatalf("continuation FIFO text = %q (len=%d), want len=%d ending in z", got, len(got), len(want))
		}
	})

	t.Run("cross_focus_pending_replace_text_and_epoch_drop_stale", func(t *testing.T) {
		plat := &pcTestPlatform{}
		a := newApp(plat, pcTestFonts(t))
		a.SetQuitOnLastWindowClosed(false)
		defer a.shutdown()

		showA := true
		propA, propB := "AA", "BB"
		var rt *windowRuntime
		win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			d := Div().ID("root").Column().Width(240).Height(160)
			if showA {
				d.Child(TextField("a", propA).Height(30).OnChange(func(_ *Cx, s string) { propA = s }))
			}
			d.Child(TextField("b", propB).Height(30).OnChange(func(_ *Cx, s string) { propB = s }))
			return d
		}))
		defer win.Close()
		rt = win.rt
		rt.produceFrame(true)

		// Enqueue offset/composition IME bound to A plus plain Text, then switch focus to B before replay.
		// Preedit/ReplaceText/SelectText are dropped on focus change while plain Text follows focus B.
		rt.setFocusID("root/a")
		rt.framePhase = framePreCommit
		ph := (*platformHandler)(rt)
		ph.Preedit("pp", 2)
		ph.ReplaceText(0, 2, "XX")
		ph.SelectText(0, 1)
		ph.Text("!")
		rt.framePhase = frameIdle
		rt.setFocusID("root/b")
		rt.states["root/b"].edit.move(len(rt.states["root/b"].edit.text), false)
		rt.runInputSafeExit()
		if gotB := rt.states["root/b"].edit.text; gotB != "BB!" {
			t.Fatalf("cross-focus replay mismatch for B: got %q, want %q", gotB, "BB!")
		}
		if rt.composing || rt.preedit != "" {
			t.Fatalf("stale Preedit leaked across focus change: composing=%v preedit=%q", rt.composing, rt.preedit)
		}
		if edB := rt.states["root/b"].edit; edB.anchor != len("BB!") || edB.caret != len("BB!") {
			t.Fatalf("stale SelectText leaked across focus change: sel=[%d,%d]", edB.anchor, edB.caret)
		}

		// Remount A under the same ID while input dispatch keeps pendingInputs intact:
		// stale queued ReplaceText/Preedit/SelectText with old editEpoch must be discarded.
		rt.setFocusID("root/a")
		oldEpoch := rt.states["root/a"].edit.epoch
		rt.framePhase = framePreCommit
		ph.Preedit("qq", 2)
		ph.ReplaceText(0, 2, "YY")
		ph.SelectText(0, 1)
		rt.framePhase = frameIdle
		scope := rt.enterInputDispatch(true)
		showA = false
		rt.invalidate(rt.root)
		rt.produceFrame(true)
		showA = true
		rt.invalidate(rt.root)
		rt.produceFrame(true)
		rt.setFocusID("root/a")
		newEd := rt.fieldEdit(rt.focusedNode())
		wantAnchor, wantCaret := newEd.anchor, newEd.caret
		if len(rt.pendingInputs) != 3 || newEd.epoch == oldEpoch || rt.focus != "root/a" {
			rt.finishInputDispatch(scope)
			t.Fatalf("remount test precondition failed: pending=%d oldEpoch=%d newEpoch=%d focus=%q",
				len(rt.pendingInputs), oldEpoch, newEd.epoch, rt.focus)
		}
		rt.finishInputDispatch(scope)
		if gotA := rt.states["root/a"].edit.text; gotA != "AA" {
			t.Fatalf("stale pending IME mutated remounted A: %q", gotA)
		}
		if rt.composing || rt.preedit != "" {
			t.Fatalf("stale Preedit leaked to remounted A: composing=%v preedit=%q", rt.composing, rt.preedit)
		}
		if edA := rt.states["root/a"].edit; edA.anchor != wantAnchor || edA.caret != wantCaret {
			t.Fatalf("stale SelectText leaked to remounted A: sel=[%d,%d], want [%d,%d]",
				edA.anchor, edA.caret, wantAnchor, wantCaret)
		}

		// Offset/composition IME enqueued with no focus must be dropped when B gains focus later.
		rt.setFocusID("")
		rt.framePhase = framePreCommit
		ph.Preedit("nf", 2)
		ph.ReplaceText(0, 2, "ZZ")
		ph.SelectText(0, 1)
		rt.framePhase = frameIdle
		if len(rt.pendingInputs) != 3 || rt.pendingInputs[0].targetID != "" {
			t.Fatalf("expected 3 focusless pending IME inputs, got %+v", rt.pendingInputs)
		}
		rt.setFocusID("root/b")
		edB := rt.states["root/b"].edit
		wantBText, wantBAnchor, wantBCaret := edB.text, edB.anchor, edB.caret
		rt.runInputSafeExit()
		if edB.text != wantBText || edB.anchor != wantBAnchor || edB.caret != wantBCaret || rt.composing || rt.preedit != "" {
			t.Fatalf("focusless pending IME leaked to B: text=%q sel=[%d,%d] composing=%v preedit=%q",
				edB.text, edB.anchor, edB.caret, rt.composing, rt.preedit)
		}
	})
}
