package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestFlagHasDraggingBitUnique(t *testing.T) {
	if flagHasDragging != nodeFlags(1<<19) {
		t.Fatalf("flagHasDragging = %#x, want %#x", flagHasDragging, nodeFlags(1<<19))
	}
	known := []nodeFlags{
		flagMounted,
		flagOwnPrivate,
		flagDead,
		flagPrivate,
		flagHidden,
		flagOwnHidden,
		flagDisabled,
		flagOwnDisabled,
		flagOpaque,
		flagClips,
		flagHasHover,
		flagHasFocus,
		flagHasActive,
		flagRedacted,
		flagInErrorFallback,
		flagFocusable,
		flagScrollable,
		flagStyleHidden,
		flagCollapsed,
	}
	var all nodeFlags
	for _, f := range known {
		if f&flagHasDragging != 0 {
			t.Fatalf("flagHasDragging overlaps existing bit %#x", f)
		}
		all |= f
	}
	if all&flagHasDragging != 0 {
		t.Fatalf("flagHasDragging overlaps union %#x", all)
	}
}

func TestDraggingStyleFoldAndOwnHiddenStrip(t *testing.T) {
	t.Run("single_and_chain_specificity_and_oracle", func(t *testing.T) {
		dragColor := RGB(0xd2283c)
		activeColor := RGB(0x2878dc)
		hoverColor := RGB(0x50b450)

		sSingle := NewStyle().
			Width(100).Height(60).
			Hover(NewStyle().Background(hoverColor).Cursor(CursorPointer).Build()).
			Active(NewStyle().Background(activeColor).Cursor(CursorGrab).Build()).
			Dragging(NewStyle().Background(dragColor).Cursor(CursorGrabbing).Build()).
			Build()

		sChainA := NewStyle().Width(100).Height(60).Build()
		sChainB := NewStyle().Hover(NewStyle().Background(hoverColor).Cursor(CursorPointer).Build()).Build()
		sChainC := NewStyle().
			Active(NewStyle().Background(activeColor).Cursor(CursorGrab).Build()).
			Dragging(NewStyle().Background(dragColor).Cursor(CursorGrabbing).Build()).
			Build()

		for _, tc := range []struct {
			name  string
			chain bool
		}{
			{"single_style", false},
			{"style_chain", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var phases []DragPhase
				dragHandler := func(_ *Cx, ev DragEvent) {
					phases = append(phases, ev.Phase)
				}
				useChain := NewState(tc.chain)
				hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
					if useChain.Get(cx) {
						return Div().ID("target").Style(sChainA, sChainB, sChainC).OnDrag(dragHandler)
					}
					return Div().ID("target").Style(sSingle).OnDrag(dragHandler)
				}), 200, 120)
				defer hc.Close()

				w := hc.win
				w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
				w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
				hc.Frame()

				nid, err := w.pipeline.tree.lookupByID("target")
				if err != nil {
					t.Fatalf("lookup target: %v", err)
				}
				n := w.pipeline.tree.arena.resolve(nid)
				if n.flags&flagHasDragging == 0 {
					t.Fatal("expected flagHasDragging set while dragActive")
				}
				rs, resolved := n.effectiveResolvedStyle()
				if !resolved || rs.cursor != CursorGrabbing || rs.bg != dragColor.Resolve(LightTheme()) {
					t.Fatalf("resolved dragging style = (resolved=%v, cursor=%v, bg=%+v), want Grabbing & dragColor", resolved, rs.cursor, rs.bg)
				}
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("VerifyIncremental during drag: %v", err)
				}

				w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 30, Y: 20}})
				hc.Frame()
				n = w.pipeline.tree.arena.resolve(nid)
				if n.flags&flagHasDragging != 0 {
					t.Fatal("expected flagHasDragging cleared after DragEnd")
				}
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("VerifyIncremental after drag end: %v", err)
				}
			})
		}
	})

	t.Run("ctx_hidden_and_own_hidden_strip_transient_dragging", func(t *testing.T) {
		dragColor := RGB(0xc83232)
		baseColor := RGB(0x0a141e)

		// 1. Base ownHidden strips transient flagHasDragging; non-hidden base preserves .Dragging(Hidden(true)).
		parentHidden := NewState(false)
		baseHidden := NewState(true)
		var targetRef Ref
		hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			pStyle := NewStyle().Width(100).Height(100)
			if parentHidden.Get(cx) {
				pStyle.Hidden(true)
			}
			cStyle := NewStyle().Width(80).Height(60).Background(baseColor)
			if baseHidden.Get(cx) {
				cStyle.Hidden(true)
			}
			cStyle.Dragging(NewStyle().Hidden(true).Background(dragColor).Cursor(CursorGrabbing).Build())
			return Div(
				Div().Ref(&targetRef).Style(cStyle.Build()),
			).Style(pStyle.Build())
		}), 120, 120)
		defer hc.Close()

		n := hc.win.pipeline.tree.arena.resolve(targetRef.NodeID())
		n.flags |= flagHasDragging
		hc.win.pipeline.tree.markDirty(n, dirtyStyle)
		hc.Frame()
		if n.cold.dynStyle.lastStateFlags&flagHasDragging != 0 {
			t.Fatalf("base ownHidden must strip flagHasDragging, lastStateFlags=%#x", n.cold.dynStyle.lastStateFlags)
		}

		// Base visible + .Dragging(Hidden(true)) keeps flagHasDragging (two-pass fallback preserves transient hidden).
		baseHidden.Set(false)
		hc.Frame()
		n = hc.win.pipeline.tree.arena.resolve(targetRef.NodeID())
		if n.cold.dynStyle.lastStateFlags&flagHasDragging == 0 || n.flags&flagOwnHidden == 0 {
			t.Fatalf("transient .Dragging(Hidden(true)) must be preserved: lastStateFlags=%#x flags=%#x", n.cold.dynStyle.lastStateFlags, n.flags)
		}

		// Ancestor ctx.hidden strips flagHasDragging.
		parentHidden.Set(true)
		hc.Frame()
		n = hc.win.pipeline.tree.arena.resolve(targetRef.NodeID())
		if n.cold.dynStyle.lastStateFlags&flagHasDragging != 0 {
			t.Fatalf("ctx.hidden must strip flagHasDragging, lastStateFlags=%#x", n.cold.dynStyle.lastStateFlags)
		}
	})

	t.Run("syncInteractionFlags_independent_drag_clear_wakes_while_active_kept", func(t *testing.T) {
		var wakes int
		var capHandle CaptureHandle
		var targetID NodeID
		style := NewStyle().
			Width(100).Height(80).
			Active(NewStyle().Cursor(CursorGrab).Build()).
			Dragging(NewStyle().Cursor(CursorGrabbing).Build()).
			Build()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  160,
			Height: 120,
			Root: Div().ID("box").Style(style).
				OnDrag(func(*Cx, DragEvent) {}).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown && ev.Button == PointerButtonSecondary {
						capHandle = cx.CapturePointer(ev.Target, ev.PointerID, nil)
						return true
					}
					return false
				}),
		})
		defer hc.Close()

		w := hc.win
		w.setOnNeedsFrame(func() { wakes++ })
		nid, err := w.pipeline.tree.lookupByID("box")
		if err != nil {
			t.Fatalf("lookup box: %v", err)
		}
		targetID = nid

		// Primary drag starts on box (sets flagHasActive + flagHasDragging).
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
		// Resolve dynStyle so lastStateFlags records both flagHasActive and flagHasDragging.
		hc.Frame()
		// Pen secondary capture on the same node keeps flagHasActive == true after mouse drag ends.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerPen, PointerID: 7, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if !capHandle.Valid() {
			t.Fatal("expected pen secondary capture to succeed")
		}
		wakes = 0
		// End primary mouse drag via single-button primary cancel (or Up): flagHasActive remains true via pen capture,
		// while flagHasDragging clears 1 -> 0 and must mark dirtyStyle + wake host!
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 30, Y: 20}})
		n := w.pipeline.tree.arena.resolve(targetID)
		if n.flags&flagHasActive == 0 {
			t.Fatal("expected flagHasActive to remain set via pen capture")
		}
		if n.flags&flagHasDragging != 0 {
			t.Fatal("expected flagHasDragging cleared after primary Up")
		}
		if n.dirty&dirtyStyle == 0 {
			t.Fatal("expected dirtyStyle set when flagHasDragging cleared while flagHasActive remained true")
		}
		// Explicitly verify needWake == true from syncInteractionFlags on independent drag clear.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
		hc.Frame()
		wakes = 0
		// Abort drag directly via abortExistingDrag to exercise needWake -> wakeIfNeeded path.
		idx := w.input.findSessionIdx(MousePointerID, PointerMouse)
		w.input.abortExistingDrag(&w.input.pointers[idx])
		if wakes == 0 {
			t.Fatal("expected wakeOnNeedsFrame when flagHasDragging cleared independently while flagHasActive remained true")
		}
	})
}

func TestDisabledDuringDragHasSingleLifecycle(t *testing.T) {
	disabled := NewState(false)
	var phases []DragPhase
	var targetRef Ref

	hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
		return Div().Ref(&targetRef).
			Disabled(disabled.Get(cx)).
			Style(NewStyle().
				Width(100).Height(80).
				Disabled(NewStyle().Cursor(CursorDefault).Build()).
				Dragging(NewStyle().Cursor(CursorGrabbing).Build()).
				Build()).
			OnDrag(func(_ *Cx, ev DragEvent) {
				phases = append(phases, ev.Phase)
			})
	}), 160, 120)
	defer hc.Close()

	fp := newFakeCursorPlat()
	hc.win.plat = fp

	w := hc.win
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
	hc.Frame()

	if w.cursor.committed != CursorGrabbing {
		t.Fatalf("cursor during active drag = %v, want CursorGrabbing", w.cursor.committed)
	}

	// Verify effDisabled in style resolution does NOT strip flagHasDragging directly (D4470 #4):
	// single lifecycle truth is retireSessionDrag during commit.
	n := w.pipeline.tree.arena.resolve(targetRef.NodeID())
	desired := computeCursorDesiredFlags(n, true, false, 0, false)
	if desired&flagHasDragging == 0 {
		t.Fatalf("effDisabled must not strip flagHasDragging in desired flags: %#x", desired)
	}

	// Now toggle Disabled(true): commit retires active drag via retireSessionDrag,
	// clears flagHasDragging, emits DragCancel, and marks cursor dirty.
	disabled.Set(true)
	hc.Settle()

	n = w.pipeline.tree.arena.resolve(targetRef.NodeID())
	if n.flags&flagHasDragging != 0 {
		t.Fatal("expected flagHasDragging cleared after node became Disabled during drag")
	}
	if len(phases) == 0 || phases[len(phases)-1] != DragCancel {
		t.Fatalf("expected DragCancel when node disabled mid-drag, got phases=%+v", phases)
	}
	if w.cursor.committed != CursorDefault {
		t.Fatalf("cursor after disabled drag retire = %v, want CursorDefault", w.cursor.committed)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after disabled mid-drag: %v", err)
	}
}

func TestDraggingAbortOnMovePanic(t *testing.T) {
	var phases []DragPhase
	panicOnNextMove := false

	hc := newPointerTestHeadless(t, Div().
		Style(NewStyle().
			Width(100).Height(80).
			Cursor(CursorPointer).
			Dragging(NewStyle().Cursor(CursorGrabbing).Build()).
			Build()).
		OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerMove && panicOnNextMove {
				panic("move-boom")
			}
			return false
		}).
		OnDrag(func(_ *Cx, ev DragEvent) {
			phases = append(phases, ev.Phase)
		}), 160, 120)
	defer hc.Close()

	fp := newFakeCursorPlat()
	hc.win.plat = fp
	w := hc.win

	// Start drag.
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
	if w.cursor.committed != CursorGrabbing {
		t.Fatalf("cursor during drag = %v, want CursorGrabbing", w.cursor.committed)
	}

	// Trigger panic inside OnPointer(Move): abortDragOnMovePanic -> abortExistingDrag
	// must clear flagHasDragging, mark cursor dirty, enqueue DragCancel, and NOT flush SetCursor during unwind.
	fp.cursors = nil
	panicOnNextMove = true
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 35, Y: 20}})
	}()
	panicOnNextMove = false
	if gotPanic != "move-boom" {
		t.Fatalf("expected move-boom panic, got %v", gotPanic)
	}
	if len(fp.cursors) != 0 {
		t.Fatalf("must not flush SetCursor during panic unwind, got %+v", fp.cursors)
	}

	// Next safe exit settles DragCancel and restores CursorPointer.
	hc.Settle()
	if len(phases) == 0 || phases[len(phases)-1] != DragCancel {
		t.Fatalf("expected DragCancel after move panic, phases=%+v", phases)
	}
	if w.cursor.committed != CursorPointer {
		t.Fatalf("cursor after settle = %v, want CursorPointer", w.cursor.committed)
	}
	if len(fp.cursors) == 0 || fp.cursors[len(fp.cursors)-1] != platform.CursorPointer {
		t.Fatalf("expected platform SetCursor(Pointer), got %+v", fp.cursors)
	}

	// Secondary case: duplicate primary Down during active drag aborts existing drag cleanly.
	phases = nil
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
	if w.cursor.committed != CursorGrabbing {
		t.Fatalf("cursor during 2nd drag = %v, want CursorGrabbing", w.cursor.committed)
	}
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 32, Y: 20}})
	if w.cursor.committed != CursorPointer {
		t.Fatalf("cursor after duplicate Down abort = %v, want CursorPointer", w.cursor.committed)
	}
	if len(phases) == 0 || phases[len(phases)-1] != DragCancel {
		t.Fatalf("expected DragCancel on duplicate primary Down, phases=%+v", phases)
	}
}
