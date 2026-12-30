package core

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// Anchor #7: Busy key fallbackText single-tx, Alt+F4 system key passthrough, KeyUp false, overflow false.
func TestRealWindowBusyKeyFallbackAndSystemKeyPassthrough(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		state := NewTextFieldState("")
		var fieldRef Ref
		consumeKey := false
		w, err := a.OpenWindow(WindowOptions{Width: 300, Height: 120}, Div(
			EditableText(EditableTextSpec{State: state}).Ref(&fieldRef).
				Style(NewStyle().Width(200).Height(32).Build()).
				OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
					return consumeKey && ev.Key == "b"
				}),
		))
		if err != nil {
			return err
		}
		fw.h.Frame(platform.FrameInfo{})
		fw.h.FocusChanged(true)
		w.requestFocusNode(fieldRef.NodeID())
		fw.h.Frame(platform.FrameInfo{})

		// 1. KeyUp (!e.Down) always returns false.
		if fw.h.Key(platform.KeyEvent{Down: false, Key: "a", Text: "a", TextInputCandidate: true}) {
			t.Fatal("KeyUp must return false")
		}

		// 2. Sync printable key: L1.5 consumes "z" directly (returns true), so platform skips Handler.Text -> single "z".
		if !fw.h.Key(platform.KeyEvent{Down: true, Key: "z", Text: "z", TextInputCandidate: true}) {
			t.Fatal("sync printable key focused on EditableText must be consumed by L1.5")
		}
		if state.Text(nil) != "z" {
			t.Fatalf("sync text = %q, want %q", state.Text(nil), "z")
		}

		// Sync AltGr/Ctrl+Alt layout character: L1.5 declines modified chord (returns false),
		// so platform delivers Handler.Text("@") -> single "@".
		if fw.h.Key(platform.KeyEvent{Down: true, Key: "q", Text: "@", Mods: platform.ModCtrl | platform.ModAlt, TextInputCandidate: true}) {
			t.Fatal("sync Ctrl+Alt layout character must return false so platform delivers Handler.Text")
		}
		fw.h.Text("@")
		if state.Text(nil) != "z@" {
			t.Fatalf("after AltGr text = %q, want %q", state.Text(nil), "z@")
		}

		// 3. Busy state (simulated via dispatchDepth > 0):
		//    - printable "a" (TextInputCandidate=true) returns true and inserts once on drain.
		//    - AltGr "@" (TextInputCandidate=true, L1.5 declines) hits fromQueue && !consumed && fallbackText replay!
		//    - system chord Alt+F4 (TextInputCandidate=false) returns false (never swallows OS shortcuts).
		//    - consumed key "b" returns true and does NOT replay fallbackText on drain.
		consumeKey = true
		w.input.dispatchDepth = 1
		if !fw.h.Key(platform.KeyEvent{Down: true, Key: "a", Text: "a", TextInputCandidate: true}) {
			t.Fatal("busy printable key with TextInputCandidate=true must return true")
		}
		if !fw.h.Key(platform.KeyEvent{Down: true, Key: "q", Text: "@", Mods: platform.ModCtrl | platform.ModAlt, TextInputCandidate: true}) {
			t.Fatal("busy AltGr key with TextInputCandidate=true must return true")
		}
		if fw.h.Key(platform.KeyEvent{Down: true, Key: "f4", Mods: platform.ModAlt, TextInputCandidate: false}) {
			t.Fatal("busy Alt+F4 with TextInputCandidate=false must return false")
		}
		if !fw.h.Key(platform.KeyEvent{Down: true, Key: "b", Text: "b", TextInputCandidate: true}) {
			t.Fatal("busy printable key b must return true")
		}
		w.input.dispatchDepth = 0
		w.drainPendingInputsAtSafeExit()
		if got := state.Text(nil); got != "z@a@" {
			t.Fatalf("after busy drain text = %q, want %q (single 'a', single AltGr '@', no 'b' fallback)", got, "z@a@")
		}

		// 4. Queue overflow (M1.7a-P1-4 Option A): atomic overflow cancel contract.
		//    - Overflowing Handler.Key returns false.
		//    - Four desktop backends follow up with Handler.Text("q"); while queue.overflow
		//      is sticky, Handler.Text is also dropped without leaking partial characters.
		//    - Safe-exit drain records exactly 1 errPendingInputQueueOverflow diagnostic
		//      and drops canceled queued keys.
		//    - Subsequent normal input after drain resumes cleanly.
		w.input.dispatchDepth = 1
		for range maxPendingInputsCap {
			if !w.input.enqueuePendingInput(pendingInput{kind: inputKindKey, key: KeyEvent{Key: "x", Text: "x"}}) {
				t.Fatal("unexpected overflow before cap")
			}
		}
		if fw.h.Key(platform.KeyEvent{Down: true, Key: "q", Text: "q", TextInputCandidate: true}) {
			t.Fatal("overflowing Handler.Key must return false")
		}
		// Simulate platform fallback Handler.Text("q") after Handler.Key returned false.
		fw.h.Text("q")
		w.input.dispatchDepth = 0
		w.drainPendingInputsAtSafeExit()
		if got := state.Text(nil); got != "z@a@" {
			t.Fatalf("overflow leaked queued/fallback text: got %q, want %q", got, "z@a@")
		}
		assertPendingOverflowSingle(t, w.input.queue.diagnostics)

		// After overflow drain completes, normal Key/Text delivery resumes cleanly.
		if !fw.h.Key(platform.KeyEvent{Down: true, Key: "k", Text: "k", TextInputCandidate: true}) {
			t.Fatal("post-overflow printable key must be consumed normally")
		}
		fw.h.Text("!")
		if got := state.Text(nil); got != "z@a@k!" {
			t.Fatalf("post-overflow recovery text = %q, want %q", got, "z@a@k!")
		}

		// 5. P1-5: Window.sendText during producingFrame and phaseBuild queues/cancels cleanly without panicking.
		w.input.queue.diagnostics = nil
		w.pipeline.producingFrame = true
		for range maxPendingInputsCap {
			if !w.input.enqueuePendingInput(pendingInput{kind: inputKindKey, key: KeyEvent{Key: "p", Text: "p"}}) {
				t.Fatal("unexpected overflow before cap under producingFrame")
			}
		}
		if fw.h.Key(platform.KeyEvent{Down: true, Key: "q", Text: "q", TextInputCandidate: true}) {
			t.Fatal("producingFrame overflowing Handler.Key must return false")
		}
		fw.h.Text("q")
		w.pipeline.producingFrame = false
		w.drainPendingInputsAtSafeExit()
		if got := state.Text(nil); got != "z@a@k!" {
			t.Fatalf("producingFrame overflow leaked text: got %q, want %q", got, "z@a@k!")
		}
		assertPendingOverflowSingle(t, w.input.queue.diagnostics)

		w.input.queue.diagnostics = nil
		a.withPhase(phaseBuild, func() {
			for range maxPendingInputsCap {
				if !w.input.enqueuePendingInput(pendingInput{kind: inputKindKey, key: KeyEvent{Key: "b", Text: "b"}}) {
					t.Fatal("unexpected overflow before cap under phaseBuild")
				}
			}
			if fw.h.Key(platform.KeyEvent{Down: true, Key: "q", Text: "q", TextInputCandidate: true}) {
				t.Fatal("phaseBuild overflowing Handler.Key must return false")
			}
			fw.h.Text("q")
		})
		w.drainPendingInputsAtSafeExit()
		if got := state.Text(nil); got != "z@a@k!" {
			t.Fatalf("phaseBuild overflow leaked text: got %q, want %q", got, "z@a@k!")
		}
		assertPendingOverflowSingle(t, w.input.queue.diagnostics)

		// Unfocused window during producingFrame silently ignores Handler.Text without panicking.
		fw.h.FocusChanged(false)
		w.pipeline.producingFrame = true
		fw.h.Text("ignored-unfocused")
		w.pipeline.producingFrame = false
		if got := state.Text(nil); got != "z@a@k!" {
			t.Fatalf("unfocused producingFrame Handler.Text leaked: got %q", got)
		}

		// P2-2(b): Focused window non-overflow Handler.Text during producingFrame and phaseBuild
		// queues cleanly and delivers on drainPendingInputsAtSafeExit.
		fw.h.FocusChanged(true)
		w.requestFocusNode(fieldRef.NodeID())
		fw.h.Frame(platform.FrameInfo{})

		w.pipeline.producingFrame = true
		fw.h.Text("x")
		w.pipeline.producingFrame = false
		if got := state.Text(nil); got != "z@a@k!" {
			t.Fatalf("producingFrame Handler.Text ran synchronously instead of queuing: got %q", got)
		}
		w.drainPendingInputsAtSafeExit()
		if got := state.Text(nil); got != "z@a@k!x" {
			t.Fatalf("producingFrame queued Handler.Text not delivered on drain: got %q, want %q", got, "z@a@k!x")
		}

		a.withPhase(phaseBuild, func() {
			fw.h.Text("y")
		})
		if got := state.Text(nil); got != "z@a@k!x" {
			t.Fatalf("phaseBuild Handler.Text ran synchronously instead of queuing: got %q", got)
		}
		w.drainPendingInputsAtSafeExit()
		if got := state.Text(nil); got != "z@a@k!xy" {
			t.Fatalf("phaseBuild queued Handler.Text not delivered on drain: got %q, want %q", got, "z@a@k!xy")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

// Anchor #8: Q7 unfocused visible real window accepts Pointer/Scroll/Cursor, rejects Key/Text/Paste; headless unchanged.
func TestRealWindowUnfocusedPointerScrollAndCursorQ7(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		act := NewAction("q7.click", Interact)
		var clicked, actionHits, keyHits, wheelHits int
		state := NewTextFieldState("")
		var fieldRef Ref
		a.On(act.Handle(func(*Cx) error {
			actionHits++
			return nil
		}))
		w, err := a.OpenWindow(WindowOptions{Width: 300, Height: 200}, Column(
			Div().ID("q7-btn").Style(NewStyle().Width(120).Height(40).Cursor(CursorPointer).Build()).
				OnClick(func(*Cx) { clicked++ }).
				Action(act),
			Div().Style(NewStyle().Width(120).Height(40).Build()).OnWheel(func(_ *Cx, _ WheelEvent) bool {
				wheelHits++
				return true
			}),
			EditableText(EditableTextSpec{State: state}).Ref(&fieldRef).Style(NewStyle().Width(120).Height(40).Build()),
		).OnKeyDown(func(_ *Cx, _ KeyEvent) bool {
			keyHits++
			return true
		}))
		if err != nil {
			return err
		}
		fw.h.Frame(platform.FrameInfo{})

		// Real window starts unfocused (Active() == false) and visible.
		if w.Active() || !w.Visible() {
			t.Fatalf("expected unfocused visible real window: active=%v visible=%v", w.Active(), w.Visible())
		}

		// Hover cursor resolves to CursorPointer while unfocused (cursor.go:578).
		fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 20})
		if cur, ready := resolveWindowCursor(w); !ready || cur != CursorPointer || fw.lastCursor != platform.CursorPointer {
			t.Fatalf("unfocused hover cursor = (%v, %v, plat=%v), want CursorPointer", cur, ready, fw.lastCursor)
		}

		// Pointer click invokes both OnClick and bound .Action(act) while unfocused
		// per D4668 Q7=A; Accessibility semantic actions remain gated by isVisibleActive().
		fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Primary: true, X: 20, Y: 20})
		fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Primary: true, X: 20, Y: 20})
		if clicked != 1 || actionHits != 1 {
			t.Fatalf("unfocused real click/action = (%d, %d), want (1, 1)", clicked, actionHits)
		}
		if w.performSemanticAction("q7-btn", "activate", "") {
			t.Fatal("unfocused Accessibility semantic action must be rejected")
		}
		if clicked != 1 || actionHits != 1 {
			t.Fatalf("unfocused semantic action mutated counters = (%d, %d), want (1, 1)", clicked, actionHits)
		}

		// Scroll delivers while unfocused.
		fw.h.Scroll(platform.ScrollEvent{X: 20, Y: 60, DY: 24})
		if wheelHits != 1 {
			t.Fatalf("unfocused real scroll hits = %d, want 1", wheelHits)
		}

		// Key, Text, and Paste remain strictly gated by isVisibleActive() while unfocused.
		if fw.h.Key(platform.KeyEvent{Down: true, Key: "a", Text: "a", TextInputCandidate: true}) {
			t.Fatal("unfocused Key must be rejected")
		}
		fw.h.Text("blocked")
		w.deliverPaste(platform.PasteData{Text: "blocked", HasText: true})
		if keyHits != 0 || state.Text(nil) != "" {
			t.Fatalf("unfocused Key/Text/Paste leaked: keyHits=%d text=%q", keyHits, state.Text(nil))
		}

		// Once focused, pointer click, Accessibility semantic action, and Key/Text all deliver normally.
		fw.h.FocusChanged(true)
		fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Primary: true, X: 20, Y: 20})
		fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Primary: true, X: 20, Y: 20})
		if clicked != 2 || actionHits != 2 {
			t.Fatalf("focused real click/action = (%d, %d), want (2, 2)", clicked, actionHits)
		}
		if !w.performSemanticAction("q7-btn", "activate", "") || clicked != 3 || actionHits != 3 {
			t.Fatalf("focused semantic action mismatch: clicked=%d actionHits=%d, want 3/3", clicked, actionHits)
		}
		w.requestFocusNode(fieldRef.NodeID())
		fw.h.Frame(platform.FrameInfo{})
		fw.h.Text("ok")
		if state.Text(nil) != "ok" {
			t.Fatalf("focused Text = %q, want ok", state.Text(nil))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}

	// Control: headless unfocused window keeps rejecting Pointer/Scroll/Cursor.
	var headlessClicks, headlessWheels int
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  200,
		Height: 120,
		Root: Div().Style(NewStyle().Width(100).Height(100).Cursor(CursorPointer).Build()).
			OnClick(func(*Cx) { headlessClicks++ }).
			OnWheel(func(_ *Cx, _ WheelEvent) bool { headlessWheels++; return true }),
	})
	hc.win.setActive(false)
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Position: Point{X: 20, Y: 20}})
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Primary: true, Position: Point{X: 20, Y: 20}})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Button: PointerButtonPrimary, Primary: true, Position: Point{X: 20, Y: 20}})
	hc.win.sendWheel(WheelEvent{Position: Point{X: 20, Y: 20}, Delta: Point{Y: 20}})
	if cur, _ := resolveWindowCursor(hc.win); cur != CursorDefault || headlessClicks != 0 || headlessWheels != 0 {
		t.Fatalf("headless unfocused contract broken: cur=%v clicks=%d wheels=%d", cur, headlessClicks, headlessWheels)
	}
}

// Anchor #9: PointerEvent 15 fields + Leave/Cancel explicit phase mapping + NoteInputTime + Scroll Pinch/(0,0) filter.
func TestRealWindowPointerPhase15FieldsAndScrollFilter(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}

	// Verify explicit PointerPhase mapping directly (no Leave->Enter / Cancel->Leave off-by-one).
	if p, ok := mapPlatformPointerPhase(platform.PointerLeave); !ok || p != PointerLeave {
		t.Fatalf("PointerLeave map = (%v, %v), want (%v, true)", p, ok, PointerLeave)
	}
	if p, ok := mapPlatformPointerPhase(platform.PointerCancel); !ok || p != PointerCancel {
		t.Fatalf("PointerCancel map = (%v, %v), want (%v, true)", p, ok, PointerCancel)
	}
	if _, ok := mapPlatformPointerPhase(platform.PointerPhase(99)); ok {
		t.Fatal("unknown PointerPhase must be rejected")
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		var gotEvents []PointerEvent
		var gotWheels []WheelEvent
		w, err := a.OpenWindow(WindowOptions{Width: 300, Height: 200}, Div().Style(NewStyle().Width(300).Height(200).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				gotEvents = append(gotEvents, ev)
				return true
			}).
			OnWheel(func(_ *Cx, ev WheelEvent) bool {
				gotWheels = append(gotWheels, ev)
				return true
			}))
		if err != nil {
			return err
		}
		fw.h.Frame(platform.FrameInfo{})

		t0 := time.Unix(1700000000, 123456)
		fw.h.Pointer(platform.PointerEvent{
			Phase:         platform.PointerDown,
			Type:          platform.PointerPen,
			Primary:       true,
			Button:        platform.PointerButtonPrimary,
			Buttons:       platform.PointerButtonsPrimary | platform.PointerButtonsSecondary,
			Eraser:        true,
			PointerID:     7,
			X:             42,
			Y:             58,
			Clicks:        2,
			Mods:          platform.ModShift | platform.ModCtrl | platform.ModAlt | platform.ModCmd,
			Pressure:      0.75,
			TiltX:         15,
			TiltY:         -20,
			Twist:         90,
			ContactWidth:  12,
			ContactHeight: 14,
			Time:          t0,
		})
		fw.h.Pointer(platform.PointerEvent{
			Phase:     platform.PointerCancel,
			Type:      platform.PointerPen,
			Primary:   true,
			PointerID: 7,
			X:         42,
			Y:         58,
		})

		var down PointerEvent
		foundDown := false
		for _, ev := range gotEvents {
			if ev.Phase == PointerDown {
				down = ev
				foundDown = true
				break
			}
		}
		if !foundDown {
			t.Fatalf("missing PointerDown in %+v", gotEvents)
		}
		if down.Phase != PointerDown || down.Type != PointerPen || !down.Primary ||
			down.Button != PointerButtonPrimary || !down.Eraser || down.PointerID != 7 ||
			down.Position != (Point{X: 42, Y: 58}) || down.Pressure != 0.75 ||
			down.TiltX != 15 || down.TiltY != -20 || down.Twist != 90 ||
			down.ContactSize != (Size{Width: 12, Height: 14}) ||
			down.Modifiers != (ModifierShift|ModifierControl|ModifierAlt|ModifierCommand) {
			t.Fatalf("mapped PointerDown fields mismatch: %+v", down)
		}
		foundCancel := false
		for _, ev := range gotEvents {
			if ev.Phase == PointerCancel && ev.PointerID == 7 {
				foundCancel = true
				break
			}
		}
		if !foundCancel {
			t.Fatalf("missing mapped PointerCancel (PointerID=7) in %+v", gotEvents)
		}
		if !w.host.lastInputTime.Equal(t0) {
			t.Fatalf("lastInputTime = %v, want %v", w.host.lastInputTime, t0)
		}

		// Scroll filters Pinch and (0, 0), delivers valid deltas with NoteInputTime.
		fw.h.Scroll(platform.ScrollEvent{X: 10, Y: 10, Pinch: true, Magnify: 0.2})
		fw.h.Scroll(platform.ScrollEvent{X: 10, Y: 10, DX: 0, DY: 0})
		t1 := t0.Add(5 * time.Millisecond)
		fw.h.Scroll(platform.ScrollEvent{X: 10, Y: 10, DX: -4, DY: 12, Mods: platform.ModShift, Time: t1})
		if len(gotWheels) != 1 || gotWheels[0].Delta != (Point{X: -4, Y: 12}) || gotWheels[0].Modifiers != ModifierShift {
			t.Fatalf("scroll filter/mapping mismatch: %+v", gotWheels)
		}
		if !w.host.lastInputTime.Equal(t1) {
			t.Fatalf("scroll lastInputTime = %v, want %v", w.host.lastInputTime, t1)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

// Anchor #10: Wayland Present order & panic CompletePresent(false) + X11 Abandon + GPU error routing + BufferSizer + mixed font reject.
func TestRealWindowWaylandPresentOrderAndX11Abandon(t *testing.T) {
	t.Run("WaylandPresentOrderAndPanicCompleteFalse", func(t *testing.T) {
		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		var fw *fakeRealWindow
		var nextPres platform.PresentationFrame
		var onPreparePresent func()

		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{
				plat:   plat,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1.5,
				bufW:   301,
				bufH:   151,
				order:  &order,
				preparePresentFn: func() platform.PresentationFrame {
					if onPreparePresent != nil {
						onPreparePresent()
					}
					return nextPres
				},
			}
			return fakeRealWindowExtended{fw}, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 100}, Div())
			if err != nil {
				return err
			}
			// BufferSize queried once on OpenWindow, never re-queried during Render.
			if fw.bufSizeCalls != 1 || w.host.physWidth != 301 || w.host.physHeight != 151 {
				t.Fatalf("initial BufferSizer snapshot mismatch: calls=%d size=%dx%d", fw.bufSizeCalls, w.host.physWidth, w.host.physHeight)
			}

			// 1. PreparePresent() == nil -> zero Configure/SetNextPresentation/SetNextFrame/Render/CompletePresent,
			// preserving both presentDirtySurfaceConfig and presentDirtyFrame.
			nextPres = nil
			order = nil
			fw.h.Frame(platform.FrameInfo{})
			if !slices.Equal(order, []string{"PreparePresent"}) {
				t.Fatalf("pf==nil call order = %v, want [PreparePresent]", order)
			}
			wantBothDirty := presentDirtySurfaceConfig | presentDirtyFrame
			if w.host.presentDirty&wantBothDirty != wantBothDirty || w.host.nextSubID != 0 || w.host.presentedFrames != 0 {
				t.Fatalf("pf==nil lost dirty or advanced ids: dirty=%d nextSubID=%d presented=%d",
					w.host.presentDirty, w.host.nextSubID, w.host.presentedFrames)
			}

			// 2. pf != nil && Configure error -> paired CompletePresent(false) and preserves presentDirtySurfaceConfig.
			nextPres = &fakePresFrame{id: 40}
			gpuBE.surfaces[0].onConfigure = func(int, int) error {
				return webgpu.WrapStage(webgpu.StageSurface, errors.New("wayland-cfg-err"))
			}
			order = nil
			fw.h.Frame(platform.FrameInfo{})
			if !slices.Equal(order, []string{"PreparePresent", "Configure", "CompletePresent(false)"}) {
				t.Fatalf("pf!=nil Configure err order = %v, want [PreparePresent Configure CompletePresent(false)]", order)
			}
			if w.host.presentDirty&presentDirtySurfaceConfig == 0 || w.host.nextSubID != 0 || w.host.presentedFrames != 0 {
				t.Fatalf("Configure err state mismatch: dirty=%d nextSubID=%d presented=%d",
					w.host.presentDirty, w.host.nextSubID, w.host.presentedFrames)
			}
			gpuBE.surfaces[0].onConfigure = nil

			// 3. Reentrant abort during PreparePresent() skips Configure/Render and pairs CompletePresent(false).
			nextPres = &fakePresFrame{id: 41}
			onPreparePresent = func() {
				a.host.Load().stopPhase = hostTerminateDeferred
			}
			order = nil
			fw.h.Frame(platform.FrameInfo{})
			if !slices.Equal(order, []string{"PreparePresent", "CompletePresent(false)"}) {
				t.Fatalf("PreparePresent abort order = %v, want [PreparePresent CompletePresent(false)]", order)
			}
			if w.host.nextSubID != 0 || w.host.presentedFrames != 0 {
				t.Fatalf("PreparePresent abort advanced ids: nextSubID=%d presented=%d", w.host.nextSubID, w.host.presentedFrames)
			}
			onPreparePresent = nil
			a.host.Load().stopPhase = hostRunning

			// 4. PreparePresent() != nil -> strict PreparePresent -> Configure -> SetNextPresentation -> SetNextFrame -> Render -> CompletePresent(true).
			nextPres = &fakePresFrame{id: 42}
			order = nil
			fw.h.Frame(platform.FrameInfo{})
			want := []string{"PreparePresent", "Configure", "SetNextPresentation", "SetNextFrame", "Render", "CompletePresent(true)"}
			if !slices.Equal(order, want) || w.host.presentedFrames != 1 || fw.bufSizeCalls != 1 {
				t.Fatalf("pf!=nil order=%v want=%v presented=%d bufSizeCalls=%d", order, want, w.host.presentedFrames, fw.bufSizeCalls)
			}

			// 5. Resized snapshots BufferSize once more and reconfigures.
			fw.bufW, fw.bufH = 401, 201
			fw.h.Resized(267, 134, 1.5)
			if fw.bufSizeCalls != 2 || w.host.physWidth != 401 || w.host.physHeight != 201 {
				t.Fatalf("Resized BufferSizer snapshot mismatch: calls=%d size=%dx%d", fw.bufSizeCalls, w.host.physWidth, w.host.physHeight)
			}

			// 6. Render panic still runs CompletePresent(pf, false) and does NOT increment presentedFrames.
			order = nil
			gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				panic("render-panic-wayland")
			}
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				fw.h.Frame(platform.FrameInfo{})
			}()
			if gotPanic != "render-panic-wayland" {
				t.Fatalf("panic = %#v, want render-panic-wayland", gotPanic)
			}
			if !slices.Contains(order, "CompletePresent(false)") || w.host.presentedFrames != 1 {
				t.Fatalf("render panic cleanup mismatch: order=%v presented=%d", order, w.host.presentedFrames)
			}
			gpuBE.surfaces[0].onRender = nil

			// 5. System-font real App rejects attaching embedded-font headless window (D4668 Q6=A).
			var mixPanic any
			func() {
				defer func() { mixPanic = recover() }()
				_ = corebridge.NewHeadless(corebridge.HeadlessConfig{App: a, Root: Div()})
			}()
			if mixPanic == nil {
				t.Fatal("expected mixed embedded headless + system real-window App to fail")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("X11HoldDestroyNilAbandonAndNonNilCloseThenRelease", func(t *testing.T) {
		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		var winIdx int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			winIdx++
			fw := &fakeRealWindow{
				plat:           plat,
				opts:           opts,
				h:              h,
				width:          opts.Width,
				height:         opts.Height,
				scale:          1,
				target:         platform.SurfaceTarget{Kind: platform.SurfaceXlib},
				holdDestroyNil: winIdx == 1,
				order:          &order,
			}
			return fakeRealWindowExtended{fw}, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.SetQuitOnLastWindowClosed(false)
			w1, err := a.OpenWindow(WindowOptions{Width: 160, Height: 120}, Div())
			if err != nil {
				return err
			}
			w2, err := a.OpenWindow(WindowOptions{Width: 160, Height: 120}, Div())
			if err != nil {
				return err
			}

			// w1: HoldDestroy() == nil && SurfaceXlib -> Surface.Abandon(), 0 Surface.Close().
			w1.Close()
			if gpuBE.surfaces[0].abandonCnt != 1 || gpuBE.surfaces[0].closeCnt != 0 {
				t.Fatalf("X11 HoldDestroy==nil mismatch: abandon=%d close=%d",
					gpuBE.surfaces[0].abandonCnt, gpuBE.surfaces[0].closeCnt)
			}

			// w2: HoldDestroy() != nil -> Surface.Close() BEFORE DeferredDestroy.Release.
			order = nil
			w2.Close()
			closeIdx := slices.Index(order, "Surface.Close")
			relIdx := slices.Index(order, "DeferredDestroy.Release")
			if closeIdx < 0 || relIdx < 0 || closeIdx > relIdx {
				t.Fatalf("DeferredDestroy order = %v, want Surface.Close before Release", order)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("GPUErrorRoutingAndSkipBackoff", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		var reported []error
		app := NewApp()
		app.OnError(func(err error) { reported = append(reported, err) })
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 100}, Div())
			if err != nil {
				return err
			}
			surf := gpuBE.surfaces[0]

			// 1. Configure StageSurface keeps presentDirtySurfaceConfig and reports OnError without quitting.
			surf.onConfigure = func(int, int) error {
				return webgpu.WrapStage(webgpu.StageSurface, errors.New("cfg-surface-fail"))
			}
			fw.h.Frame(platform.FrameInfo{})
			if w.host.presentDirty&presentDirtySurfaceConfig == 0 || plat.quitCalls.Load() != 0 || len(reported) != 1 {
				t.Fatalf("Configure StageSurface handling mismatch: dirty=%d quit=%d errs=%v",
					w.host.presentDirty, plat.quitCalls.Load(), reported)
			}
			surf.onConfigure = nil

			// 2. ErrOccluded does NOT wake and does NOT increment skipStreak.
			surf.onRender = func(*scene.Scene, scene.GlyphRasterizer) error { return gpu.ErrOccluded }
			reqBefore := fw.requestFrameCnt
			fw.h.Frame(platform.FrameInfo{})
			if fw.requestFrameCnt != reqBefore || w.host.skipStreak != 0 {
				t.Fatalf("ErrOccluded mismatch: req=%d->%d skipStreak=%d", reqBefore, fw.requestFrameCnt, w.host.skipStreak)
			}

			// 3. ErrRevoked resets skipStreak and requests retry frame.
			surf.onRender = func(*scene.Scene, scene.GlyphRasterizer) error { return gpu.ErrRevoked }
			reqBefore = fw.requestFrameCnt
			fw.h.Frame(platform.FrameInfo{})
			if fw.requestFrameCnt != reqBefore+1 || w.host.skipStreak != 0 {
				t.Fatalf("ErrRevoked mismatch: req=%d->%d skipStreak=%d", reqBefore, fw.requestFrameCnt, w.host.skipStreak)
			}

			// 4. Sustained ErrSkipped hits bounded backoff (> maxConsecutiveSkipWake stops waking).
			surf.onRender = func(*scene.Scene, scene.GlyphRasterizer) error { return gpu.ErrSkipped }
			for range maxConsecutiveSkipWake {
				fw.h.Frame(platform.FrameInfo{})
			}
			reqAtLimit := fw.requestFrameCnt
			fw.h.Frame(platform.FrameInfo{})
			if fw.requestFrameCnt != reqAtLimit {
				t.Fatalf("ErrSkipped exceeded backoff without stopping: req %d -> %d", reqAtLimit, fw.requestFrameCnt)
			}

			// 5. ErrSceneContent reports OnError only; does NOT show fatal box or Quit.
			surf.onRender = func(*scene.Scene, scene.GlyphRasterizer) error { return gpu.ErrSceneContent }
			fw.h.Frame(platform.FrameInfo{})
			if plat.fatalCnt != 0 || plat.quitCalls.Load() != 0 || len(reported) != 2 {
				t.Fatalf("ErrSceneContent mismatch: fatal=%d quit=%d errs=%v", plat.fatalCnt, plat.quitCalls.Load(), reported)
			}

			// 6. StageDeviceLost reports OnError + ShowFatalMessage once + Quit, and blocks
			//    reentrant Frame/Post and pre-queued drainUIPump during ShowFatalMessage (P1-6, P2-2).
			var modalPostAccepted bool
			var preQueuedPostRan int
			var rendersBeforeModal, rendersAfterModal int
			var errsBeforeModal, errsAfterModal int
			plat.onShowFatal = func(_, _ string) {
				rendersBeforeModal = surf.renderCnt
				errsBeforeModal = len(reported)
				modalPostAccepted = a.Post(func() {})
				a.host.Load().drainUIPump()
				fw.h.Frame(platform.FrameInfo{ContentLost: true})
				rendersAfterModal = surf.renderCnt
				errsAfterModal = len(reported)
			}
			surf.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				// Enqueue a cross-thread Post right before StageDeviceLost enters ShowFatalMessage
				// (after handleFrame's drainAppWork), so it stays queued when the modal runs.
				if preQueuedPostRan == 0 && !a.Post(func() { preQueuedPostRan++ }) {
					t.Fatal("pre-modal Post during Render unexpectedly rejected")
				}
				return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("gpu-lost"))
			}
			fw.h.Frame(platform.FrameInfo{})
			fw.h.Frame(platform.FrameInfo{})
			if plat.fatalCnt != 1 || plat.quitCalls.Load() < 1 {
				t.Fatalf("StageDeviceLost mismatch: fatal=%d quit=%d", plat.fatalCnt, plat.quitCalls.Load())
			}
			if modalPostAccepted || preQueuedPostRan != 0 || rendersAfterModal != rendersBeforeModal || errsAfterModal != errsBeforeModal {
				t.Fatalf("ShowFatalMessage modal reentry leaked: post=%v preQueued=%d renders=%d->%d errs=%d->%d",
					modalPostAccepted, preQueuedPostRan, rendersBeforeModal, rendersAfterModal, errsBeforeModal, errsAfterModal)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	// P1-4: If App.OnError trips FFI guard during StageDeviceLost, handleFatalGPUError skips ShowFatalMessage and Quit.
	t.Run("OnErrorFFITripSkipsShowFatalMessage", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		app.OnError(func(error) {
			g.Catch("ffi-during-onerror")
		})
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			_, err := a.OpenWindow(WindowOptions{Width: 200, Height: 100}, Div())
			if err != nil {
				return err
			}
			gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("lost-with-onerror-trip"))
			}
			fw.h.Frame(platform.FrameInfo{})
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if plat.fatalCnt != 0 || plat.quitCalls.Load() != 0 {
			t.Fatalf("OnError FFI trip still showed fatal box or quit: fatal=%d quit=%d", plat.fatalCnt, plat.quitCalls.Load())
		}
	})

	// P1-2: FFI trip inside Render skips CompletePresent, handleRenderError, ShowFatalMessage, Quit, and presentedFrames++.
	t.Run("RenderFFITripSkipsCompletePresentAndErrorRouting", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			wayland   bool
			renderErr error
		}{
			{"WaylandRenderTripStageDeviceLost", true, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("trip-lost"))},
			{"GenericRenderTripNilErr", false, nil},
			{"GenericRenderTripPlainErr", false, errors.New("trip-plain")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var order []string
				plat := newFakeRealPlatform()
				gpuBE := &fakeGPUBackend{order: &order}
				var fw *fakeRealWindow
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw = &fakeRealWindow{
						plat:   plat,
						opts:   opts,
						h:      h,
						width:  opts.Width,
						height: opts.Height,
						scale:  1,
						order:  &order,
					}
					if tc.wayland {
						fw.preparePresentFn = func() platform.PresentationFrame { return &fakePresFrame{id: 99} }
						return fakeRealWindowExtended{fw}, nil
					}
					return fw, nil
				}

				defer platform.ResetProcessFFIFatalForTest()
				g := platform.NewFFIGuard(nil)
				defer g.DisarmWatchdog()
				platform.BeginActiveFFIGuard(g)
				defer platform.EndActiveFFIGuard(g)

				var reported []error
				app := NewApp()
				app.OnError(func(err error) { reported = append(reported, err) })
				err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 100}, Div())
					if err != nil {
						return err
					}
					gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
						g.Catch("ffi-render-trip")
						return tc.renderErr
					}
					fw.h.Frame(platform.FrameInfo{})
					if w.host.presentedFrames != 0 || len(reported) != 0 || plat.fatalCnt != 0 || plat.quitCalls.Load() != 0 {
						t.Fatalf("%s leaked post-trip effects: presented=%d errs=%v fatal=%d quit=%d",
							tc.name, w.host.presentedFrames, reported, plat.fatalCnt, plat.quitCalls.Load())
					}
					for _, ev := range order {
						if ev == "CompletePresent(true)" || ev == "CompletePresent(false)" {
							t.Fatalf("%s called CompletePresent after FFI trip: order=%v", tc.name, order)
						}
					}
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform: %v", err)
				}
			})
		}
	})
}

// Anchor #11: OnCloseRequest veto vs allow, Window.Close() bypass, single OnClosed, FFI tripped skips callbacks.
func TestRealWindowCloseNegotiationDE3(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fws []*fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		fws = append(fws, fw)
		return fw, nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		a.SetQuitOnLastWindowClosed(false)
		allowClose := false
		var reqCnt, closedCnt int
		w1, err := a.OpenWindow(WindowOptions{
			Width:  200,
			Height: 100,
			OnCloseRequest: func(cx *Cx) bool {
				if cx == nil {
					t.Fatal("OnCloseRequest received nil Cx")
				}
				reqCnt++
				return allowClose
			},
			OnClosed: func() { closedCnt++ },
		}, Div())
		if err != nil {
			return err
		}

		// User close vetoed when OnCloseRequest returns false.
		if fws[0].h.CloseRequested() {
			t.Fatal("CloseRequested must return false when OnCloseRequest vetoes")
		}
		if w1.Closed() || reqCnt != 1 || closedCnt != 0 {
			t.Fatalf("after veto: closed=%v req=%d closedCnt=%d", w1.Closed(), reqCnt, closedCnt)
		}

		// User close allowed when OnCloseRequest returns true -> platform closes -> OnClosed runs exactly once.
		allowClose = true
		if !fws[0].h.CloseRequested() {
			t.Fatal("CloseRequested must return true when OnCloseRequest allows")
		}
		fws[0].Close()
		fws[0].h.Closed() // duplicate native Closed() is idempotent
		if !w1.Closed() || closedCnt != 1 {
			t.Fatalf("after allowed close: closed=%v closedCnt=%d", w1.Closed(), closedCnt)
		}

		// Window.Close() bypasses OnCloseRequest unconditionally and invokes OnClosed once.
		var w2ReqCnt, w2ClosedCnt int
		w2, err := a.OpenWindow(WindowOptions{
			Width:          200,
			Height:         100,
			OnCloseRequest: func(*Cx) bool { w2ReqCnt++; return false },
			OnClosed:       func() { w2ClosedCnt++ },
		}, Div())
		if err != nil {
			return err
		}
		w2.Close()
		if !w2.Closed() || w2ReqCnt != 0 || w2ClosedCnt != 1 {
			t.Fatalf("Window.Close bypass mismatch: closed=%v req=%d closedCnt=%d", w2.Closed(), w2ReqCnt, w2ClosedCnt)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}

	// Sub-case: when FFI guard is tripped, Handler.Closed skips OnClosed and OnActiveChange.
	t.Run("FFITrippedSkipsCallbacks", func(t *testing.T) {
		func() {
			plat2 := newFakeRealPlatform()
			gpuBE2 := &fakeGPUBackend{}
			var fw *fakeRealWindow
			plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw = &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
				return fw, nil
			}
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			var activeCnt, closedCnt int
			app2 := NewApp()
			err := app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE2, nil }, func(a *App) error {
				_, err := a.OpenWindow(WindowOptions{
					Width:          200,
					Height:         100,
					OnActiveChange: func(*Cx, bool) { activeCnt++ },
					OnClosed:       func() { closedCnt++ },
				}, Div())
				if err != nil {
					return err
				}
				fw.h.FocusChanged(true)
				if activeCnt != 1 {
					t.Fatalf("activeCnt = %d, want 1", activeCnt)
				}
				g.Catch("ffi-tripped-skip-callbacks")
				fw.h.Closed()
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if activeCnt != 1 || closedCnt != 0 {
				t.Fatalf("FFI tripped invoked callbacks: active=%d closed=%d", activeCnt, closedCnt)
			}
		}()

		// P1-2: FFI trip during normal close Surface.Close still releases DeferredDestroy hold
		// while skipping destroyCore, OnClosed, and zero-window GPU release.
		t.Run("NormalCloseSurfaceCloseFFITrip", func(t *testing.T) {
			var order []string
			plat3 := newFakeRealPlatform()
			gpuBE3 := &fakeGPUBackend{order: &order}
			var fw3 *fakeRealWindow
			plat3.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw3 = &fakeRealWindow{plat: plat3, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}
				return fakeRealWindowExtended{fw3}, nil
			}
			defer platform.ResetProcessFFIFatalForTest()
			g3 := platform.NewFFIGuard(nil)
			defer g3.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g3)
			defer platform.EndActiveFFIGuard(g3)

			var closedCnt3 int
			var win3 *Window
			app3 := NewApp()
			err := app3.runWithPlatform(plat3, func() (gpuBackend, error) { return gpuBE3, nil }, func(a *App) error {
				var werr error
				win3, werr = a.OpenWindow(WindowOptions{
					Width:    200,
					Height:   100,
					OnClosed: func() { closedCnt3++ },
				}, Div())
				if werr != nil {
					return werr
				}
				gpuBE3.surfaces[0].onClose = func() {
					g3.Catch("ffi-normal-close-surf-close")
				}
				win3.Close()
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if fw3.holdReleasedCnt != 1 || win3.closed || closedCnt3 != 0 || gpuBE3.closeCnt != 0 || win3.host.state != realWinClosed {
				t.Fatalf("normal-close surf FFI trip mismatch: holdRel=%d winClosed=%v onClosed=%d gpuClose=%d state=%v",
					fw3.holdReleasedCnt, win3.closed, closedCnt3, gpuBE3.closeCnt, win3.host.state)
			}
		})

		// P1-2: FFI trip during setActive(false) inside handleClosed skips Surface.Close/destroyCore/OnClosed.
		t.Run("NormalCloseSetActiveFFITrip", func(t *testing.T) {
			plat4 := newFakeRealPlatform()
			gpuBE4 := &fakeGPUBackend{}
			var fw4 *fakeRealWindow
			plat4.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw4 = &fakeRealWindow{plat: plat4, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
				return fw4, nil
			}
			defer platform.ResetProcessFFIFatalForTest()
			g4 := platform.NewFFIGuard(nil)
			defer g4.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g4)
			defer platform.EndActiveFFIGuard(g4)

			var closedCnt4 int
			var win4 *Window
			app4 := NewApp()
			err := app4.runWithPlatform(plat4, func() (gpuBackend, error) { return gpuBE4, nil }, func(a *App) error {
				var werr error
				win4, werr = a.OpenWindow(WindowOptions{
					Width:  200,
					Height: 100,
					OnActiveChange: func(_ *Cx, active bool) {
						if !active {
							g4.Catch("ffi-normal-close-set-active")
						}
					},
					OnClosed: func() { closedCnt4++ },
				}, Div())
				if werr != nil {
					return werr
				}
				fw4.h.FocusChanged(true)
				win4.Close()
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if gpuBE4.surfaces[0].closeCnt != 0 || win4.closed || closedCnt4 != 0 || gpuBE4.closeCnt != 0 || win4.host.state != realWinClosed {
				t.Fatalf("setActive FFI trip mismatch: surfClose=%d winClosed=%v onClosed=%d gpuClose=%d state=%v",
					gpuBE4.surfaces[0].closeCnt, win4.closed, closedCnt4, gpuBE4.closeCnt, win4.host.state)
			}
		})

		// P1-3: FFI trip during zero-window GPU.Close skips raster.Close() and plat.Quit().
		t.Run("LastWindowGPUCloseFFITripSkipsRasterAndQuit", func(t *testing.T) {
			plat5 := newFakeRealPlatform()
			gpuBE5 := &fakeGPUBackend{}
			defer platform.ResetProcessFFIFatalForTest()
			g5 := platform.NewFFIGuard(nil)
			defer g5.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g5)
			defer platform.EndActiveFFIGuard(g5)

			var rasterKept bool
			app5 := NewApp()
			err := app5.runWithPlatform(plat5, func() (gpuBackend, error) { return gpuBE5, nil }, func(a *App) error {
				w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 100}, Div())
				if err != nil {
					return err
				}
				gpuBE5.onClose = func() {
					g5.Catch("ffi-during-gpu-close")
				}
				w.Close()
				rasterKept = a.host.Load().raster != nil
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if !rasterKept || plat5.quitCalls.Load() != 0 {
				t.Fatalf("GPU.Close FFI trip did not skip raster.Close/Quit: rasterKept=%v quit=%d", rasterKept, plat5.quitCalls.Load())
			}
		})

		// P1-4: Once FFI guard is tripped, Window.Activate/Hide/Close make zero native window calls.
		t.Run("ActiveFFITrippedSkipsWindowNativeCalls", func(t *testing.T) {
			plat6 := newFakeRealPlatform()
			gpuBE6 := &fakeGPUBackend{}
			var fw6 *fakeRealWindow
			plat6.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
				fw6 = &fakeRealWindow{plat: plat6, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
				return fw6, nil
			}
			defer platform.ResetProcessFFIFatalForTest()
			g6 := platform.NewFFIGuard(nil)
			defer g6.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g6)
			defer platform.EndActiveFFIGuard(g6)

			var w6 *Window
			app6 := NewApp()
			err := app6.runWithPlatform(plat6, func() (gpuBackend, error) { return gpuBE6, nil }, func(a *App) error {
				var werr error
				w6, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 100}, Div())
				if werr != nil {
					return werr
				}
				g6.Catch("ffi-before-window-calls")
				w6.Activate()
				w6.Hide()
				w6.Close()
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if fw6.activateCnt != 0 || fw6.hideCnt != 0 || fw6.closeCnt != 0 || w6.host.state != realWinClosed {
				t.Fatalf("FFI tripped window calls leaked to native plat: act=%d hide=%d close=%d state=%v",
					fw6.activateCnt, fw6.hideCnt, fw6.closeCnt, w6.host.state)
			}
		})
	})

	// P2-2: Window.Close() invoked inside PointerCancel (during setActive(false), after w.active=false
	// but before notifyOnActiveChange(false)) still emits paired OnActiveChange(false) before OnClosed.
	t.Run("PointerCancelCloseEmitsPairedOnActiveChangeFalseBeforeOnClosed", func(t *testing.T) {
		plat5 := newFakeRealPlatform()
		gpuBE5 := &fakeGPUBackend{}
		var fw5 *fakeRealWindow
		plat5.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw5 = &fakeRealWindow{plat: plat5, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw5, nil
		}

		var events []string
		app5 := NewApp()
		err := app5.runWithPlatform(plat5, func() (gpuBackend, error) { return gpuBE5, nil }, func(a *App) error {
			var w *Window
			var werr error
			w, werr = a.OpenWindow(WindowOptions{
				Width:  200,
				Height: 120,
				OnActiveChange: func(_ *Cx, active bool) {
					if active {
						events = append(events, "active:true")
					} else {
						events = append(events, "active:false")
					}
				},
				OnClosed: func() {
					events = append(events, "onClosed")
				},
			}, Div().Style(NewStyle().Width(200).Height(120).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel && w != nil {
					events = append(events, "pointer:cancel")
					w.Close()
				}
				return true
			}))
			if werr != nil {
				return werr
			}
			fw5.h.Frame(platform.FrameInfo{})
			fw5.h.FocusChanged(true)
			fw5.h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Primary: true, X: 20, Y: 20})
			// Losing focus triggers setActive(false) -> retireAll(PointerCancel) -> w.Close().
			fw5.h.FocusChanged(false)
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		want := []string{"active:true", "pointer:cancel", "active:false", "onClosed"}
		if !slices.Equal(events, want) {
			t.Fatalf("PointerCancel close event order = %v, want %v", events, want)
		}
	})
}

// Verify gpuContextBackend adapter against recording webgputest.Device.
func TestRealHostGPUContextBackendSmoke(t *testing.T) {
	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{
			plat:   plat,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
			target: platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 1},
		}
		return fw, nil
	}
	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) {
		return newGPUContextBackend(webgputest.New())
	}, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{Width: 128, Height: 96}, Div(Text("Hello")).Style(NewStyle().Width(128).Height(96).Build()))
		if err != nil {
			return err
		}
		fw.h.Frame(platform.FrameInfo{})
		if w.host.presentedFrames != 1 {
			t.Fatalf("gpuContextBackend presentedFrames = %d, want 1", w.host.presentedFrames)
		}
		w.Close()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform with webgputest: %v", err)
	}
}

// TestR1UnfocusedRealWindowPointerActionActivationQ7 verifies P1-1:
// visible unfocused real windows dispatch .Action(call) on pointer click
// (D4668 Q7=A) while keyboard activation still requires window focus.
func TestR1UnfocusedRealWindowPointerActionActivationQ7(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}

	act := NewAction("r1.q7.unfocused.click", Interact)
	actOnly := NewAction("r1.q7.unfocused.action_only", Interact)
	var actionCalls, clickCalls, actionOnlyCalls int
	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120},
			Column(
				Div().
					Focusable(true).
					Style(NewStyle().Width(200).Height(60).Build()).
					OnClick(func(*Cx) { clickCalls++ }).
					Action(act).
					On(act.Handle(func(*Cx) error {
						actionCalls++
						return nil
					})),
				Div().
					Style(NewStyle().Width(200).Height(60).Build()).
					Action(actOnly).
					On(actOnly.Handle(func(*Cx) error {
						actionOnlyCalls++
						return nil
					})),
			),
		)
		if err != nil {
			return err
		}
		fw.h.Frame(platform.FrameInfo{})
		if w.Active() {
			t.Fatal("expected newly opened real window to start unfocused")
		}

		// 1. Unfocused visible real window: keyboard Enter must NOT trigger Action.
		fw.h.Key(platform.KeyEvent{Key: "Enter", Down: true})
		if actionCalls != 0 {
			t.Fatalf("keyboard Enter triggered Action on unfocused real window: %d", actionCalls)
		}

		// 2. Unfocused visible real window: pointer click MUST trigger both OnClick and Action.
		fw.h.Pointer(platform.PointerEvent{
			Phase: platform.PointerDown, Type: platform.PointerMouse, Primary: true,
			Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 40, Y: 30,
		})
		fw.h.Pointer(platform.PointerEvent{
			Phase: platform.PointerUp, Type: platform.PointerMouse, Primary: true,
			Button: platform.PointerButtonPrimary, X: 40, Y: 30,
		})
		if clickCalls != 1 || actionCalls != 1 {
			t.Fatalf("unfocused real window pointer click mismatch: click=%d action=%d, want 1/1", clickCalls, actionCalls)
		}

		// 3. Action-only node (no OnClick) also activates on unfocused pointer click.
		fw.h.Pointer(platform.PointerEvent{
			Phase: platform.PointerDown, Type: platform.PointerMouse, Primary: true,
			Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 40, Y: 90,
		})
		fw.h.Pointer(platform.PointerEvent{
			Phase: platform.PointerUp, Type: platform.PointerMouse, Primary: true,
			Button: platform.PointerButtonPrimary, X: 40, Y: 90,
		})
		if actionOnlyCalls != 1 {
			t.Fatalf("unfocused real window action-only click mismatch: %d, want 1", actionOnlyCalls)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

// TestR1ConfigureResizedReconfigAndSyncAbortNoFatal verifies P1-2 and P1-3:
//   - P1-2: If physical size changes during Surface.Configure, presentDirtySurfaceConfig
//     is preserved, Render is skipped for the stale size, and the next Frame reconfigures.
//   - P1-3: If Surface.Configure or Surface.Render synchronously triggers Closed or
//     Terminate and returns a surface/device error, configureAndPresent exits on abort
//     WITHOUT calling handleFatalGPUError or killing healthy sibling windows.
func TestR1ConfigureResizedReconfigAndSyncAbortNoFatal(t *testing.T) {
	t.Run("P1_2_SizeChangedDuringConfigureDefersRenderAndReconfiguresNextFrame", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if err != nil {
				return err
			}
			surf := gpuBE.surfaces[0]
			resizedDuringCfg := false
			surf.onConfigure = func(width, height int) error {
				if !resizedDuringCfg {
					resizedDuringCfg = true
					// Synchronously resize during Configure so configured (200x120) is stale.
					fw.h.Resized(400, 300, 1)
				}
				return nil
			}
			reqBefore := fw.requestFrameCnt
			fw.h.Frame(platform.FrameInfo{})
			if !resizedDuringCfg {
				t.Fatal("expected onConfigure to run")
			}
			if surf.renderCnt != 0 || w.host.presentedFrames != 0 {
				t.Fatalf("stale-size Configure proceeded to Render: renderCnt=%d presented=%d",
					surf.renderCnt, w.host.presentedFrames)
			}
			if w.host.presentDirty&presentDirtySurfaceConfig == 0 {
				t.Fatal("presentDirtySurfaceConfig was cleared despite size changing during Configure")
			}
			if fw.requestFrameCnt != reqBefore+1 {
				t.Fatalf("reconfigNeeded did not schedule follow-up RequestFrame: %d -> %d", reqBefore, fw.requestFrameCnt)
			}

			// Next frame reconfigures at 400x300 and renders cleanly.
			fw.h.Frame(platform.FrameInfo{})
			if surf.configureCnt != 2 || surf.lastCfgW != 400 || surf.lastCfgH != 300 ||
				surf.renderCnt != 1 || w.host.presentedFrames != 1 ||
				w.host.presentDirty&presentDirtySurfaceConfig != 0 {
				t.Fatalf("next Frame after reconfigNeeded mismatch: cfgCnt=%d(%dx%d) render=%d presented=%d dirty=%v",
					surf.configureCnt, surf.lastCfgW, surf.lastCfgH, surf.renderCnt, w.host.presentedFrames, w.host.presentDirty)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("P1_3_SyncClosedInConfigureOrRenderErrorDoesNotFatalSiblingWindow", func(t *testing.T) {
		for _, stage := range []string{"configure-closed", "render-closed", "render-terminate"} {
			t.Run(stage, func(t *testing.T) {
				plat := newFakeRealPlatform()
				gpuBE := &fakeGPUBackend{}
				var fws []*fakeRealWindow
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
					fws = append(fws, fw)
					return fw, nil
				}

				app := NewApp()
				err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					wA, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
					if err != nil {
						return err
					}
					wB, err := a.OpenWindow(WindowOptions{Width: 240, Height: 140}, Div())
					if err != nil {
						return err
					}
					fwA, fwB := fws[0], fws[1]
					surfA := gpuBE.surfaces[0]
					fatalErr := webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("surface-lost-on-sync-close"))

					switch stage {
					case "configure-closed":
						surfA.onConfigure = func(int, int) error {
							fwA.h.Closed()
							return fatalErr
						}
					case "render-closed":
						surfA.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
							fwA.h.Closed()
							return fatalErr
						}
					case "render-terminate":
						surfA.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
							plat.getAppHandler().Terminate()
							return fatalErr
						}
					}

					fwA.h.Frame(platform.FrameInfo{})
					if plat.fatalCnt != 0 || a.host.Load().fatalShown {
						t.Fatalf("stage %s triggered handleFatalGPUError: fatalMsgs=%d fatalShown=%v",
							stage, plat.fatalCnt, a.host.Load().fatalShown)
					}
					if stage != "render-terminate" {
						if !wA.Closed() || wB.Closed() {
							t.Fatalf("stage %s window states mismatch: wA.Closed=%v wB.Closed=%v", stage, wA.Closed(), wB.Closed())
						}
						// Healthy sibling window B continues to render cleanly.
						fwB.h.Frame(platform.FrameInfo{})
						if wB.host.presentedFrames != 1 {
							t.Fatalf("stage %s sibling window B failed to present: %d", stage, wB.host.presentedFrames)
						}
					}
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform(%s): %v", stage, err)
				}
			})
		}
	})
}
