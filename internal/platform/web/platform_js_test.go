//go:build js && wasm

package web

import (
	"context"
	"errors"
	"math"
	"syscall/js"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type mockHost struct {
	obj        js.Value
	onMessage  js.Value
	onRAF      js.Value
	rafCalls   []uint64
	cancels    int
	titles     []string
	cursors    []string
	visibles   []bool
	focusCalls int
	policies   [][2]uint64
	fatals     [][2]string
	disposed   int
	funcs      []js.Func
}

func newMockHost(initObj map[string]any) *mockHost {
	m := &mockHost{}
	obj := js.Global().Get("Object").New()
	add := func(name string, fn func(args []js.Value) any) {
		f := js.FuncOf(func(_ js.Value, args []js.Value) any {
			return fn(args)
		})
		m.funcs = append(m.funcs, f)
		obj.Set(name, f)
	}
	add("attach", func(args []js.Value) any {
		m.onMessage = args[0]
		m.onRAF = args[1]
		return nil
	})
	add("initialState", func(_ []js.Value) any {
		return js.ValueOf(initObj)
	})
	add("requestRAF", func(args []js.Value) any {
		m.rafCalls = append(m.rafCalls, uint64(args[0].Float()))
		return nil
	})
	add("cancelRAF", func(_ []js.Value) any {
		m.cancels++
		return nil
	})
	add("setTitle", func(args []js.Value) any {
		m.titles = append(m.titles, args[0].String())
		return nil
	})
	add("setCursor", func(args []js.Value) any {
		m.cursors = append(m.cursors, args[0].String())
		return nil
	})
	add("setVisible", func(args []js.Value) any {
		m.visibles = append(m.visibles, args[0].Bool())
		return nil
	})
	add("focus", func(_ []js.Value) any {
		m.focusCalls++
		return nil
	})
	add("setSyncPolicy", func(args []js.Value) any {
		m.policies = append(m.policies, [2]uint64{uint64(args[0].Float()), uint64(args[1].Float())})
		return nil
	})
	add("showFatal", func(args []js.Value) any {
		m.fatals = append(m.fatals, [2]string{args[0].String(), args[1].String()})
		return nil
	})
	add("dispose", func(_ []js.Value) any {
		m.disposed++
		return nil
	})
	m.obj = obj
	return m
}

func (m *mockHost) release() {
	for _, fn := range m.funcs {
		fn.Release()
	}
	m.funcs = nil
}

func (m *mockHost) sendBytes(data []byte) {
	u8 := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(u8, data)
	m.onMessage.Invoke(u8)
}

type recordingHandler struct {
	frames        []platform.FrameInfo
	resizes       [][3]float32
	pointers      []platform.PointerEvent
	scrolls       []platform.ScrollEvent
	keys          []platform.KeyEvent
	texts         []string
	textTimes     []time.Time
	notedTime     time.Time
	order         []string
	focuses       []bool
	visibles      []bool
	closedCnt     int
	closeReqCnt   int
	closePanicMsg string
	keyConsume    bool
	onPointer     func(platform.PointerEvent)
	onScroll      func(platform.ScrollEvent)
	onKey         func(platform.KeyEvent) bool
}

func (h *recordingHandler) NoteInputTime(t time.Time) { h.notedTime = t }

func (h *recordingHandler) Frame(info platform.FrameInfo) { h.frames = append(h.frames, info) }
func (h *recordingHandler) Resized(w, ht, s float32) {
	h.resizes = append(h.resizes, [3]float32{w, ht, s})
}
func (h *recordingHandler) StateChanged()    {}
func (h *recordingHandler) Moved()           {}
func (h *recordingHandler) TitleBarChanged() {}
func (h *recordingHandler) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (h *recordingHandler) Pointer(ev platform.PointerEvent) {
	h.pointers = append(h.pointers, ev)
	if ev.Phase == platform.PointerCancel {
		h.order = append(h.order, "ptrCancel")
	}
	if h.onPointer != nil {
		h.onPointer(ev)
	}
}
func (h *recordingHandler) Scroll(ev platform.ScrollEvent) {
	h.scrolls = append(h.scrolls, ev)
	if ev.Pinch && ev.Phase == platform.ScrollEnd {
		h.order = append(h.order, "pinchEnd")
	}
	if h.onScroll != nil {
		h.onScroll(ev)
	}
}
func (h *recordingHandler) Key(ev platform.KeyEvent) bool {
	h.keys = append(h.keys, ev)
	if h.onKey != nil {
		return h.onKey(ev)
	}
	return h.keyConsume
}
func (h *recordingHandler) Text(s string) {
	h.texts = append(h.texts, s)
	h.textTimes = append(h.textTimes, h.notedTime)
}
func (h *recordingHandler) Preedit(string, int)          {}
func (h *recordingHandler) ReplaceText(int, int, string) {}
func (h *recordingHandler) SelectText(int, int)          {}
func (h *recordingHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (h *recordingHandler) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (h *recordingHandler) TextIndexAt(float32, float32) int { return -1 }
func (h *recordingHandler) FocusChanged(f bool) {
	h.focuses = append(h.focuses, f)
	if !f {
		h.order = append(h.order, "focusFalse")
	}
}
func (h *recordingHandler) VisibilityChanged(v bool) { h.visibles = append(h.visibles, v) }
func (h *recordingHandler) CloseRequested() bool {
	h.closeReqCnt++
	return true
}
func (h *recordingHandler) Closed() {
	h.closedCnt++
	if h.closePanicMsg != "" {
		panic(h.closePanicMsg)
	}
}
func (h *recordingHandler) AXAction(string, string) {}
func (h *recordingHandler) HostEvent(string, any)   {}

type recordingAppHandler struct {
	terminated int
	panicMsg   string
}

func (a *recordingAppHandler) QuitRequested() {}
func (a *recordingAppHandler) Terminate() {
	a.terminated++
	if a.panicMsg != "" {
		panic(a.panicMsg)
	}
}
func (a *recordingAppHandler) Reopen(bool) bool          { return false }
func (a *recordingAppHandler) TrayAvailableChanged(bool) {}

func TestPlatformNewWindowAndRunLifecycle(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width":         800,
		"height":        600,
		"scale":         2,
		"physWidth":     1600,
		"physHeight":    1200,
		"focused":       true,
		"docVisible":    true,
		"dark":          true,
		"reducedMotion": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}

	// Invalid NewWindow before Run must not consume winCreated.
	if w, err := p.NewWindow(platform.WindowOptions{}, h); w != nil || !errors.Is(err, errNotRunning) {
		t.Fatalf("NewWindow before Run = (%v, %v), want errNotRunning", w, err)
	}

	var order []string
	p.Post(nil) // ignored
	p.Post(func() { order = append(order, "pre1") })
	p.Post(func() { order = append(order, "pre2") })

	err := p.Run(func() {
		// Nil handler must not consume winCreated.
		if _, err := p.NewWindow(platform.WindowOptions{}, nil); !errors.Is(err, errNilHandler) {
			t.Fatalf("NewWindow(nil) = %v, want errNilHandler", err)
		}
		w, err := p.NewWindow(platform.WindowOptions{Title: "First", Hidden: false}, h)
		if err != nil {
			t.Fatalf("first NewWindow failed: %v", err)
		}
		// FocusChanged must NOT run synchronously before NewWindow returns.
		if len(h.focuses) != 0 {
			t.Fatalf("FocusChanged fired synchronously: %v", h.focuses)
		}
		if _, err := p.NewWindow(platform.WindowOptions{}, h); !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("second active NewWindow = %v, want ErrUnsupported", err)
		}
		if !p.DarkAppearance() || p.MotionMode(false) != platform.MotionWithoutMovement {
			t.Fatalf("unexpected initial preferences: dark=%v motion=%v", p.DarkAppearance(), p.MotionMode(false))
		}
		if got := w.Target(); got.Kind != platform.SurfaceCanvas || got.CanvasID != DefaultCanvasID {
			t.Fatalf("unexpected target: %+v", got)
		}
		p.Post(func() {
			order = append(order, "post")
			if len(h.focuses) != 1 || !h.focuses[0] {
				t.Fatalf("expected deferred initial FocusChanged(true), got %v", h.focuses)
			}
			w.Close()
			w.Close() // idempotent
			if h.closedCnt != 1 || h.closeReqCnt != 0 {
				t.Fatalf("Closed=%d CloseRequested=%d, want 1 and 0", h.closedCnt, h.closeReqCnt)
			}
			if _, err := p.NewWindow(platform.WindowOptions{}, h); !errors.Is(err, platform.ErrUnsupported) {
				t.Fatalf("second NewWindow after Close = %v, want ErrUnsupported", err)
			}
			p.Quit()
		})
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if p.LiveJSFuncs() != 0 || mh.disposed != 1 {
		t.Fatalf("teardown mismatch: live=%d disposed=%d", p.LiveJSFuncs(), mh.disposed)
	}
	if len(order) != 3 || order[0] != "pre1" || order[1] != "pre2" || order[2] != "post" {
		t.Fatalf("FIFO order = %v", order)
	}
	// Re-running must fail cleanly.
	if err := p.Run(nil); !errors.Is(err, errAlreadyRunning) {
		t.Fatalf("second Run = %v, want errAlreadyRunning", err)
	}
	// Post after closed is dropped.
	p.Post(func() { t.Fatal("Post after closed must be dropped") })
}

func TestPlatformInvalidJSInputsAreDroppedSafely(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	err := p.Run(func() {
		if _, err := p.NewWindow(platform.WindowOptions{}, h); err != nil {
			t.Fatal(err)
		}
		// Malformed onMessage inputs: no args, null, plain object, empty Uint8Array, oversized Uint8Array.
		mh.onMessage.Invoke()
		mh.onMessage.Invoke(js.Null())
		mh.onMessage.Invoke(js.ValueOf(map[string]any{"byteLength": 4}))
		mh.onMessage.Invoke(js.Global().Get("Uint8Array").New(0))
		mh.onMessage.Invoke(js.Global().Get("Uint8Array").New(MaxControlBatchBytes + 1))

		// Valid Uint8ClampedArray must be accepted.
		msg := EncodeResize(640, 480, 1, 640, 480)
		clamped := js.Global().Get("Uint8ClampedArray").New(len(msg))
		js.CopyBytesToJS(clamped, msg)
		mh.onMessage.Invoke(clamped)

		// Malformed onRAF inputs must be ignored without panicking.
		mh.onRAF.Invoke()
		mh.onRAF.Invoke("bad", 12)
		mh.onRAF.Invoke(1, "bad")
		mh.onRAF.Invoke(-1, 12)
		mh.onRAF.Invoke(1.5, 12)

		p.Post(p.Quit)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.resizes) != 1 || h.resizes[0][0] != 640 || h.resizes[0][1] != 480 {
		t.Fatalf("expected single resize from Uint8ClampedArray, got %v", h.resizes)
	}
}

func TestWindowFrameStateAndOrthogonalOcclusion(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 500, "height": 400, "scale": 1, "physWidth": 500, "physHeight": 400, "focused": true, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	err := p.Run(func() {
		win, err := p.NewWindow(platform.WindowOptions{Hidden: true}, h)
		if err != nil {
			t.Fatal(err)
		}
		w := win.(*Window)
		if w.Occluded() {
			t.Fatal("initial docVisible=true must not be occluded even when Hidden=true")
		}

		// Activate while idle and no pending resume: must not emit a ghost frame.
		w.Activate()
		if len(mh.rafCalls) != 0 {
			t.Fatalf("Activate without deferred/resume work scheduled rAF: %v", mh.rafCalls)
		}
		// Activate while already shown only focuses.
		beforeFocus := mh.focusCalls
		w.Activate()
		if mh.focusCalls != beforeFocus+1 {
			t.Fatalf("Activate while shown did not focus")
		}

		// Coalesce RequestFrame while scheduled.
		w.RequestFrame()
		w.RequestFrame()
		if len(mh.rafCalls) != 1 {
			t.Fatalf("RequestFrame not coalesced: %v", mh.rafCalls)
		}
		staleTicket := mh.rafCalls[0]

		// Hide cancels rAF without changing Occluded().
		w.Hide()
		if w.Occluded() || mh.cancels != 1 {
			t.Fatalf("Hide state invalid: occluded=%t cancels=%d", w.Occluded(), mh.cancels)
		}
		// Stale rAF ticket after Hide must be dropped.
		mh.onRAF.Invoke(staleTicket, 100.0)
		// Document becomes hidden then visible while window stays Hidden: stage pendingResumeFrame.
		p.setDocVisible(false)
		if !w.Occluded() {
			t.Fatal("docVisible=false must report Occluded()=true")
		}
		p.setDocVisible(true)
		if w.Occluded() || !w.pendingResumeFrame || len(mh.rafCalls) != 1 {
			t.Fatalf("docVisible true while hidden invalid: occ=%t pending=%t rafs=%v", w.Occluded(), w.pendingResumeFrame, mh.rafCalls)
		}

		// Activate now must fulfill staged pendingResumeFrame with ContentLost && ResetPrediction.
		w.Activate()
		if len(mh.rafCalls) != 2 {
			t.Fatalf("expected resume rAF after Activate, got %v", mh.rafCalls)
		}
		p.handleRAF(mh.rafCalls[1], 250.0)
		if len(h.frames) != 1 || !h.frames[0].ContentLost || !h.frames[0].ResetPrediction {
			t.Fatalf("unexpected resume frame: %+v", h.frames)
		}

		// Drive live onRAF through the event loop so takePendingRAF executes.
		w.RequestFrame()
		mh.onRAF.Invoke(mh.rafCalls[2], math.NaN())
		for p.dispatchOnce() {
		}
		w.RequestFrame()
		p.handleRAF(mh.rafCalls[3], 10.0)
		w.RequestFrame()
		p.handleRAF(mh.rafCalls[4], 5.0)
		if len(h.frames) < 4 || h.frames[3].Target.Before(h.frames[2].Target) {
			t.Fatalf("frame target moved backwards or missing: %+v", h.frames)
		}

		// Exercise MsgVisibility, MsgFocus, and LifecycleSuspend/Resume wire paths.
		visBefore := len(h.visibles)
		mh.sendBytes(EncodeVisibility(false))
		mh.sendBytes(EncodeVisibility(true))
		mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false))
		mh.sendBytes(EncodePageLifecycle(LifecycleResume, true))
		mh.sendBytes(EncodeFocus(false))
		mh.sendBytes(EncodeFocus(true))
		p.Post(func() {
			if len(h.visibles) != visBefore {
				t.Fatalf("docVisible toggle emitted VisibilityChanged: %v", h.visibles)
			}
			if w.Occluded() {
				t.Fatal("expected unoccluded after resume(true)")
			}
			lw, lh, sc := w.Size()
			pw, ph := w.BufferSize()
			if lw != 500 || lh != 400 || sc != 1 || pw != 500 || ph != 400 {
				t.Fatalf("unexpected Size/BufferSize: %.0fx%.0f@%.0f %dx%d", lw, lh, sc, pw, ph)
			}
			w.SetTitle("Updated")
			w.SetTitle("Updated") // duplicate suppressed
			w.SetCursor(platform.CursorGrab)
			w.SetCursor(platform.CursorGrab) // duplicate suppressed
			if len(mh.rafCalls) < 6 {
				t.Fatalf("expected resume rAF after visibility/lifecycle resume, got %v", mh.rafCalls)
			}
			p.handleRAF(mh.rafCalls[len(mh.rafCalls)-1], 300.0)
			if len(h.frames) < 5 || !h.frames[4].ContentLost || !h.frames[4].ResetPrediction {
				t.Fatalf("expected ContentLost+ResetPrediction on visibility resume, got %+v", h.frames)
			}

			// Check deferred RequestFrame while hidden.
			p.setDocVisible(false)
			w.RequestFrame()
			w.RequestFrame()
			if w.frameState != frameDeferredHidden {
				t.Fatalf("expected frameDeferredHidden, got %d", w.frameState)
			}
			for i, fr := range h.frames {
				if fr.Signal.IsZero() == platform.MeasureFrameSignal {
					t.Fatalf("frame[%d].Signal.IsZero() = %t, want %t (MeasureFrameSignal=%t)",
						i, fr.Signal.IsZero(), !platform.MeasureFrameSignal, platform.MeasureFrameSignal)
				}
			}
			p.Quit()
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.closeReqCnt != 0 {
		t.Fatalf("CloseRequested called %d times, want 0 (DE-1)", h.closeReqCnt)
	}
}

func TestWindowInputRoutingSyncPolicyAndReentry(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	err := p.Run(func() {
		win, err := p.NewWindow(platform.WindowOptions{}, h)
		if err != nil {
			t.Fatal(err)
		}
		w := win.(*Window)

		// Sticky SetKeyCapture survives Hide/Focus(false)/docVisible(false) (A1).
		w.SetKeyCapture(true)
		w.SetKeyCapture(true) // duplicate ignored
		if len(mh.policies) != 1 || mh.policies[0] != [2]uint64{uint64(SyncPolicyKeyCapture), 1} {
			t.Fatalf("unexpected policies after SetKeyCapture(true): %v", mh.policies)
		}
		w.Hide()
		w.Activate()
		p.setDocVisible(false)
		p.setDocVisible(true)
		p.applyControlMessage(ControlMessage{Type: MsgFocus, Focused: false})
		p.applyControlMessage(ControlMessage{Type: MsgFocus, Focused: true})
		if !w.input.keyCapture || len(mh.policies) != 1 {
			t.Fatalf("A1 violated: keyCapture=%t policies=%v", w.input.keyCapture, mh.policies)
		}

		// Input dropped while occluded.
		p.setDocVisible(false)
		p.applyControlMessage(ControlMessage{Type: MsgKey, KeyDown: true, Key: "a", KeyCode: "KeyA"})
		if len(h.keys) != 0 {
			t.Fatalf("input delivered while occluded: %+v", h.keys)
		}
		p.setDocVisible(true)

		// Activate inside Hide's cancelActiveInput aborts the pending Hide via visGen.
		p.applyControlMessage(ControlMessage{
			Type: MsgPointer, PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
			Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 10, Y: 20,
		})
		h.onPointer = func(ev platform.PointerEvent) {
			if ev.Phase == platform.PointerCancel {
				w.Activate()
			}
		}
		w.Hide()
		h.onPointer = nil
		if !w.shown {
			t.Fatal("Activate during Hide cancelActiveInput must abort Hide via visGen")
		}

		// MsgFocus(false) cancels active pointer + pinch BEFORE FocusChanged(false),
		// even when PointerCancel re-entrantly calls Hide().
		h.order = nil
		p.applyControlMessage(ControlMessage{
			Type: MsgPointer, PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch,
			PointerID: 42, X: 10, Y: 20,
		})
		p.applyControlMessage(ControlMessage{
			Type: MsgScroll, ScrollPhase: platform.ScrollBegin, Pinch: true, Precise: true, X: 10, Y: 20,
		})
		sawTouchLeave := false
		h.onPointer = func(ev platform.PointerEvent) {
			if ev.Phase == platform.PointerCancel && ev.Type == platform.PointerTouch {
				w.Hide()
			}
			if ev.Phase == platform.PointerLeave && ev.Type == platform.PointerTouch {
				sawTouchLeave = true
				h.order = append(h.order, "touchLeave")
			}
		}
		p.applyControlMessage(ControlMessage{Type: MsgFocus, Focused: false})
		h.onPointer = nil
		if !sawTouchLeave || w.shown {
			t.Fatalf("reentrant Hide in cancelActiveInput truncated Leave or left shown: leave=%t shown=%t order=%v", sawTouchLeave, w.shown, h.order)
		}
		// Hide() inside cancelActiveInput fires focusFalse once synchronously; the
		// detached Leave and ScrollEnd pairs must still drain completely, and the
		// outer syncFocus() must remain idempotent.
		if len(h.order) != 4 || h.order[0] != "ptrCancel" || h.order[1] != "focusFalse" || h.order[2] != "touchLeave" || h.order[3] != "pinchEnd" {
			t.Fatalf("MsgFocus(false) reentrant order = %v, want [ptrCancel focusFalse touchLeave pinchEnd]", h.order)
		}
		w.Activate()

		// setDocVisible(false) commits docVisible=false and still emits active Cancel + ScrollEnd.
		p.applyControlMessage(ControlMessage{
			Type: MsgPointer, PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
			Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 10, Y: 20,
		})
		p.applyControlMessage(ControlMessage{
			Type: MsgScroll, ScrollPhase: platform.ScrollBegin, Pinch: true, Precise: true, X: 10, Y: 20,
		})
		h.order = nil
		p.setDocVisible(false)
		if len(h.order) != 2 || h.order[0] != "ptrCancel" || h.order[1] != "pinchEnd" {
			t.Fatalf("setDocVisible(false) cancel order = %v, want [ptrCancel pinchEnd]", h.order)
		}
		p.setDocVisible(true)

		// Two-phase pointer conflict retirement aborts step() if retirement hides the window.
		p.applyControlMessage(ControlMessage{
			Type: MsgPointer, PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: 5, X: 1, Y: 2,
		})
		ptrBefore := len(h.pointers)
		h.onPointer = func(ev platform.PointerEvent) {
			if ev.Phase == platform.PointerCancel {
				w.Hide()
			}
		}
		p.applyControlMessage(ControlMessage{
			Type: MsgPointer, PointerPhase: platform.PointerDown, PointerType: platform.PointerPen, PointerID: 5, X: 3, Y: 4,
		})
		h.onPointer = nil
		// Only Cancel from retirement ran; Leave and new Pen Down were aborted.
		if len(h.pointers) != ptrBefore+1 {
			t.Fatalf("expected retirement abort after Cancel, delta=%d", len(h.pointers)-ptrBefore)
		}
		w.Activate()

		// Two-phase pinch retirement aborts incoming wheel if ScrollEnd hides the window.
		p.applyControlMessage(ControlMessage{
			Type: MsgScroll, ScrollPhase: platform.ScrollBegin, Pinch: true, Precise: true, X: 5, Y: 6,
		})
		scrollBefore := len(h.scrolls)
		h.onScroll = func(ev platform.ScrollEvent) {
			if ev.Pinch && ev.Phase == platform.ScrollEnd {
				w.Hide()
			}
		}
		p.applyControlMessage(ControlMessage{Type: MsgScroll, ScrollPhase: platform.ScrollNoPhase, DY: 40})
		h.onScroll = nil
		if len(h.scrolls) != scrollBefore+1 {
			t.Fatalf("expected scroll abort after pinch retire, delta=%d", len(h.scrolls)-scrollBefore)
		}
		w.Activate()

		// handleKey delivers Text via deliverText only when unconsumed and not aborted.
		nowMs := p.workerNowEpochMs()
		h.texts = nil
		h.textTimes = nil
		p.applyControlMessage(ControlMessage{
			Type: MsgKey, KeyDown: true, Key: "A", KeyCode: "KeyA", Mods: platform.ModShift, TimestampMs: nowMs,
		})
		if len(h.texts) != 1 || h.texts[0] != "A" {
			t.Fatalf("expected delivered Text \"A\", got %v", h.texts)
		}
		if platform.MeasureInputTime {
			if h.keys[len(h.keys)-1].Time.IsZero() || h.textTimes[0].IsZero() {
				t.Fatalf("expected non-zero input time under ambi_metrics: key=%v text=%v", h.keys[len(h.keys)-1].Time, h.textTimes[0])
			}
			if !h.notedTime.IsZero() {
				t.Fatalf("NoteInputTime was not cleared after deliverText: %v", h.notedTime)
			}
			// Out-of-range timestamps must produce zero Event.Time.
			if got := p.inputEventTime(nowMs - 70000); !got.IsZero() {
				t.Fatalf("stale ts returned non-zero time: %v", got)
			}
			if got := p.inputEventTime(0); !got.IsZero() {
				t.Fatalf("zero ts returned non-zero time: %v", got)
			}
		} else if !h.keys[len(h.keys)-1].Time.IsZero() {
			t.Fatalf("expected zero Event.Time without ambi_metrics, got %v", h.keys[len(h.keys)-1].Time)
		}

		// Consumed key suppresses Text delivery.
		h.keyConsume = true
		p.applyControlMessage(ControlMessage{Type: MsgKey, KeyDown: true, Key: "b", KeyCode: "KeyB"})
		h.keyConsume = false
		if len(h.texts) != 1 {
			t.Fatalf("consumed key must not deliver Text: %v", h.texts)
		}

		// SetKeyCapture(false), Close resets keyCapture and sends gen=3 policy 0.
		w.SetKeyCapture(false)
		if len(mh.policies) != 2 || mh.policies[1] != [2]uint64{0, 2} {
			t.Fatalf("unexpected policy after SetKeyCapture(false): %v", mh.policies)
		}
		w.input.syncPolicyGen = maxSafeJSInt
		w.pushSyncPolicy(SyncPolicyKeyCapture) // fail-closed guard
		if len(mh.policies) != 2 {
			t.Fatalf("syncPolicyGen overflow emitted policy: %v", mh.policies)
		}
		w.input.syncPolicyGen = 2
		w.Close()
		if len(mh.policies) != 3 || mh.policies[2] != [2]uint64{0, 3} {
			t.Fatalf("Close did not reset SyncPolicy: %v", mh.policies)
		}
		p.Quit()
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestShowFatalBeforeRunSkipsReady(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	p.ShowFatalMessage("Fatal", "Boom")
	readyCalled := false
	if err := p.Run(func() { readyCalled = true }); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if readyCalled {
		t.Fatal("ready must not run after ShowFatalMessage")
	}
	if len(mh.fatals) != 1 || p.LiveJSFuncs() != 0 {
		t.Fatalf("fatals=%v live=%d", mh.fatals, p.LiveJSFuncs())
	}
}

func TestAppearanceLifecycleUnloadAndDialogs(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	ah := &recordingAppHandler{panicMsg: "boom-on-terminate"}
	p.SetAppHandler(ah)

	appearanceCalls := 0
	p.WatchAppearance(func() { appearanceCalls++ })

	var openErr, saveErr error
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = p.Run(func() {
			p.OpenFiles(context.Background(), platform.OpenOptions{}, func(_ []string, err error) {
				openErr = err
			})
			p.SaveFile(ctx, platform.SaveOptions{}, func(_ string, err error) {
				saveErr = err
			})
			mh.sendBytes(EncodeAppearance(true, false))
			mh.sendBytes(EncodeAppearance(true, false)) // duplicate ignored
			p.Post(func() {
				mh.sendBytes(EncodePageLifecycle(LifecycleUnload, false))
			})
		})
	}()

	if recovered != "boom-on-terminate" {
		t.Fatalf("expected rethrown Terminate panic, got %v", recovered)
	}
	if ah.terminated != 1 || appearanceCalls != 1 {
		t.Fatalf("terminated=%d appearanceCalls=%d", ah.terminated, appearanceCalls)
	}
	if !errors.Is(openErr, platform.ErrUnsupported) || !errors.Is(saveErr, platform.ErrCanceled) {
		t.Fatalf("openErr=%v saveErr=%v", openErr, saveErr)
	}
	if p.LiveJSFuncs() != 0 || mh.disposed != 1 {
		t.Fatalf("teardown after panic failed: live=%d disposed=%d", p.LiveJSFuncs(), mh.disposed)
	}
}

func TestTimerSleepAfterQuitDoesNotHang(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	if err := p.Run(func() {
		p.Quit()
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		time.Sleep(15 * time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Go timer stalled after Platform.Run teardown")
	}
}

func TestRunTeardownPreservesFirstPanicWhenCloseAlsoPanics(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{closePanicMsg: "secondary-close-panic"}
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = p.Run(func() {
			if _, err := p.NewWindow(platform.WindowOptions{}, h); err != nil {
				t.Fatal(err)
			}
			panic("primary-run-panic")
		})
	}()

	if recovered != "primary-run-panic" {
		t.Fatalf("recovered = %v, want primary-run-panic", recovered)
	}
	if mh.disposed != 1 || p.LiveJSFuncs() != 0 || p.state.Load() != platClosed {
		t.Fatalf("teardown state invalid: disposed=%d live=%d state=%d", mh.disposed, p.LiveJSFuncs(), p.state.Load())
	}
	if h.closedCnt != 1 || h.closeReqCnt != 0 {
		t.Fatalf("Closed=%d CloseRequested=%d, want 1 and 0", h.closedCnt, h.closeReqCnt)
	}
}

func TestResolveFrameTargetResetAndOverflowGuard(t *testing.T) {
	w := &Window{}
	t0 := time.Unix(1000, 0)
	t1 := t0.Add(250 * time.Millisecond)
	t2 := t1.Add(50 * time.Millisecond)
	t3 := t2.Add(16 * time.Millisecond)

	// Establish initial anchor.
	got := w.resolveFrameTarget(100.0, t0, false)
	if !got.Equal(t0) || !w.hasRAFAnchor {
		t.Fatalf("initial target = %v hasAnchor=%t, want %v true", got, w.hasRAFAnchor, t0)
	}
	w.lastFrameTarget = got

	// reset=true with NaN clears anchor.
	got = w.resolveFrameTarget(math.NaN(), t1, true)
	if !got.Equal(t1) || w.hasRAFAnchor {
		t.Fatalf("reset+NaN target = %v hasAnchor=%t, want %v false", got, w.hasRAFAnchor, t1)
	}
	// reset=true with 0 also clears anchor.
	got = w.resolveFrameTarget(0, t1, true)
	if !got.Equal(t1) || w.hasRAFAnchor {
		t.Fatalf("reset+0 target = %v hasAnchor=%t, want %v false", got, w.hasRAFAnchor, t1)
	}

	// Next valid frame must re-anchor at t2 instead of using old t0 + 400ms.
	got = w.resolveFrameTarget(500.0, t2, false)
	if !got.Equal(t2) || !w.hasRAFAnchor {
		t.Fatalf("post-reset valid target = %v hasAnchor=%t, want %v true", got, w.hasRAFAnchor, t2)
	}
	w.lastFrameTarget = got

	// Overflow guard: |deltaMs| > 1e12 falls back to now and re-anchors.
	got = w.resolveFrameTarget(2e12, t3, false)
	if !got.Equal(t3) || w.rafAnchorTsMs != 2e12 {
		t.Fatalf("overflow guard target = %v anchorTs=%v, want %v 2e12", got, w.rafAnchorTsMs, t3)
	}
}
