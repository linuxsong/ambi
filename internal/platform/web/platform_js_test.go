//go:build js && wasm

package web

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"syscall/js"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

type mockOpenURLCall struct {
	reqID uint64
	url   string
	epoch uint32
}

type mockHost struct {
	obj               js.Value
	onMessage         js.Value
	onRAF             js.Value
	onClip            js.Value
	onFile            js.Value
	onOpenURL         js.Value
	rafCalls          []uint64
	cancels           int
	titles            []string
	cursors           []string
	visibles          []bool
	focusCalls        int
	policies          [][2]uint64
	textInputs        []map[string]any
	clipWrites        []js.Value
	clipClears        []uint64
	clipReads         [][2]uint64
	fileOpens         []uint64
	fileSaves         []uint64
	fileCancels       [][2]uint64
	fileReleases      []uint64
	fileAborts        []uint64
	openURLCalls      []mockOpenURLCall
	openURLCancels    []uint64
	openURLRetFalse   bool
	openURLAutoOK     bool
	onOpenURLDispatch func(reqID uint64, rawURL string, epoch uint32)
	onOpenURLCancel   func(reqID uint64)
	axPatches         []js.Value
	axClears          []uint64
	axClearLinks      []uint64
	axAnnounces       []struct {
		msg       string
		assertive bool
	}
	onAXClear      func(seq, link uint64)
	onSetTextInput func(snap map[string]any)
	onFileRead     func(opID, workerFileID, offset, maxBytes uint64)
	onFileWOpen    func(opID, reqID uint64)
	onFileWChunk   func(opID, reqID uint64, data []byte)
	onFileWClose   func(opID, reqID uint64)
	fileRetFalse   bool
	fatals         [][2]string
	disposed       int
	funcs          []js.Func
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
	add("axApplyPatch", func(args []js.Value) any {
		m.axPatches = append(m.axPatches, args[0])
		return nil
	})
	add("axClear", func(args []js.Value) any {
		seq := uint64(args[0].Float())
		m.axClears = append(m.axClears, seq)
		var link uint64
		if len(args) > 1 {
			link = uint64(args[1].Float())
		}
		m.axClearLinks = append(m.axClearLinks, link)
		if m.onAXClear != nil {
			m.onAXClear(seq, link)
		}
		return nil
	})
	add("axAnnounce", func(args []js.Value) any {
		m.axAnnounces = append(m.axAnnounces, struct {
			msg       string
			assertive bool
		}{msg: args[0].String(), assertive: args[1].Bool()})
		return nil
	})
	add("setTextInput", func(args []js.Value) any {
		v := args[0]
		snap := map[string]any{
			"active":            v.Get("active").Bool(),
			"multiline":         v.Get("multiline").Bool(),
			"sessionGen":        uint64(v.Get("sessionGen").Float()),
			"textBridgeNodeID":  uint32(v.Get("textBridgeNodeID").Float()),
			"textBridgeLinkSeq": uint64(v.Get("textBridgeLinkSeq").Float()),
			"x":                 float32(v.Get("x").Float()),
			"y":                 float32(v.Get("y").Float()),
			"w":                 float32(v.Get("w").Float()),
			"h":                 float32(v.Get("h").Float()),
			"caretX":            float32(v.Get("caretX").Float()),
			"caretY":            float32(v.Get("caretY").Float()),
			"caretH":            float32(v.Get("caretH").Float()),
		}
		m.textInputs = append(m.textInputs, snap)
		if m.onSetTextInput != nil {
			m.onSetTextInput(snap)
		}
		return nil
	})
	add("setClipboardHandler", func(args []js.Value) any {
		m.onClip = args[0]
		return nil
	})
	add("writeClipboard", func(args []js.Value) any {
		m.clipWrites = append(m.clipWrites, args[1])
		return nil
	})
	add("clearClipboard", func(args []js.Value) any {
		m.clipClears = append(m.clipClears, uint64(args[0].Float()))
		return nil
	})
	add("readClipboard", func(args []js.Value) any {
		m.clipReads = append(m.clipReads, [2]uint64{uint64(args[0].Float()), uint64(args[1].Float())})
		return nil
	})
	add("setFileHandler", func(args []js.Value) any {
		m.onFile = args[0]
		return nil
	})
	add("openFileDialog", func(args []js.Value) any {
		if m.fileRetFalse {
			return false
		}
		m.fileOpens = append(m.fileOpens, uint64(args[0].Float()))
		return true
	})
	add("saveFileDialog", func(args []js.Value) any {
		if m.fileRetFalse {
			return false
		}
		m.fileSaves = append(m.fileSaves, uint64(args[0].Float()))
		return true
	})
	add("cancelFileDialog", func(args []js.Value) any {
		flag := uint64(0)
		if len(args) > 1 && args[1].Bool() {
			flag = 1
		}
		m.fileCancels = append(m.fileCancels, [2]uint64{uint64(args[0].Float()), flag})
		return nil
	})
	add("fileReadChunk", func(args []js.Value) any {
		if m.fileRetFalse {
			return false
		}
		if m.onFileRead != nil {
			m.onFileRead(uint64(args[0].Float()), uint64(args[1].Float()), uint64(args[2].Float()), uint64(args[3].Float()))
		}
		return true
	})
	add("fileRelease", func(args []js.Value) any {
		m.fileReleases = append(m.fileReleases, uint64(args[0].Float()))
		return nil
	})
	add("fileWriteOpen", func(args []js.Value) any {
		if m.fileRetFalse {
			return false
		}
		if m.onFileWOpen != nil {
			m.onFileWOpen(uint64(args[0].Float()), uint64(args[1].Float()))
		}
		return true
	})
	add("fileWriteChunk", func(args []js.Value) any {
		if m.fileRetFalse {
			return false
		}
		u8 := args[2]
		buf := make([]byte, u8.Get("byteLength").Int())
		js.CopyBytesToGo(buf, u8)
		if m.onFileWChunk != nil {
			m.onFileWChunk(uint64(args[0].Float()), uint64(args[1].Float()), buf)
		}
		return true
	})
	add("fileWriteCommit", func(args []js.Value) any {
		if m.fileRetFalse {
			return false
		}
		if m.onFileWClose != nil {
			m.onFileWClose(uint64(args[0].Float()), uint64(args[1].Float()))
		}
		return true
	})
	add("fileWriteAbort", func(args []js.Value) any {
		m.fileAborts = append(m.fileAborts, uint64(args[0].Float()))
		return nil
	})
	add("setOpenURLHandler", func(args []js.Value) any {
		m.onOpenURL = args[0]
		return nil
	})
	add("openURL", func(args []js.Value) any {
		if m.openURLRetFalse {
			return false
		}
		reqID := uint64(args[0].Float())
		rawURL := args[1].String()
		var epoch uint32
		if len(args) > 2 && args[2].Type() == js.TypeNumber {
			epoch = uint32(args[2].Float())
		}
		m.openURLCalls = append(m.openURLCalls, mockOpenURLCall{reqID: reqID, url: rawURL, epoch: epoch})
		if m.onOpenURLDispatch != nil {
			m.onOpenURLDispatch(reqID, rawURL, epoch)
		}
		if m.openURLAutoOK && m.onOpenURL.Type() == js.TypeFunction {
			m.sendOpenURLResult(reqID, OpenURLErrNone)
		}
		return true
	})
	add("cancelOpenURL", func(args []js.Value) any {
		reqID := uint64(args[0].Float())
		m.openURLCancels = append(m.openURLCancels, reqID)
		if m.onOpenURLCancel != nil {
			m.onOpenURLCancel(reqID)
		}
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

func (m *mockHost) sendOpenURLResult(reqID uint64, errCode uint8) {
	obj := js.Global().Get("Object").New()
	obj.Set("type", "openURLResult")
	obj.Set("reqID", float64(reqID))
	obj.Set("errCode", float64(errCode))
	m.onOpenURL.Invoke(obj)
}

type recordingHandler struct {
	frames         []platform.FrameInfo
	resizes        [][3]float32
	pointers       []platform.PointerEvent
	scrolls        []platform.ScrollEvent
	keys           []platform.KeyEvent
	texts          []string
	textTimes      []time.Time
	imeCommits     []platform.IMECommitEvent
	imeCommitTimes []time.Time
	preedits       []string
	preeditCarets  []int
	preeditTimes   []time.Time
	pastes         []platform.PasteData
	notedTime      time.Time
	order          []string
	focuses        []bool
	visibles       []bool
	closedCnt      int
	closeReqCnt    int
	closePanicMsg  string
	keyConsume     bool
	onPointer      func(platform.PointerEvent)
	onScroll       func(platform.ScrollEvent)
	onKey          func(platform.KeyEvent) bool
	onPreedit      func(string, int)
	onTextFocused  func(string) bool
	onClosed       func()
}

func (h *recordingHandler) Paste(d platform.PasteData) {
	h.pastes = append(h.pastes, d.Clone())
}

func (h *recordingHandler) TextInputFocused(id string) bool {
	if h.onTextFocused != nil {
		return h.onTextFocused(id)
	}
	return true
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
func (h *recordingHandler) Preedit(e platform.PreeditEvent) {
	h.preedits = append(h.preedits, e.Text)
	h.preeditCarets = append(h.preeditCarets, e.SelEnd)
	h.preeditTimes = append(h.preeditTimes, h.notedTime)
	if h.onPreedit != nil {
		h.onPreedit(e.Text, e.SelEnd)
	}
}
func (h *recordingHandler) IMECommit(e platform.IMECommitEvent) {
	h.imeCommits = append(h.imeCommits, e)
	h.imeCommitTimes = append(h.imeCommitTimes, h.notedTime)
}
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
	if h.onClosed != nil {
		h.onClosed()
	}
	if h.closePanicMsg != "" {
		panic(h.closePanicMsg)
	}
}
func (h *recordingHandler) AXAction(string, string) {}
func (h *recordingHandler) HostEvent(string, any)   {}

type recordingAppHandler struct {
	terminated  int
	panicMsg    string
	onTerminate func()
}

func (a *recordingAppHandler) QuitRequested() {}
func (a *recordingAppHandler) Terminate() {
	a.terminated++
	if a.onTerminate != nil {
		a.onTerminate()
	}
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
		mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 0))
		mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 1))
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
				mh.sendBytes(EncodePageLifecycle(LifecycleUnload, false, 0))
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
	if p.LiveJSFuncs() != 0 || mh.disposed != 1 || p.state.Load() != platClosed {
		t.Fatalf("teardown after panic failed: live=%d disposed=%d state=%d", p.LiveJSFuncs(), mh.disposed, p.state.Load())
	}
}

func TestRunMissingHostNormalExitError(t *testing.T) {
	p := newWithHost(js.Undefined())
	err := p.Run(func() {
		t.Fatal("ready must not run when host is missing")
	})
	if err == nil {
		t.Fatal("expected error when host is missing")
	}
	if p.state.Load() != platClosed || p.LiveJSFuncs() != 0 {
		t.Fatalf("missing-host normal exit state=%d live=%d, want closed/0", p.state.Load(), p.LiveJSFuncs())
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

func TestRunFailFastOnPanicSkipsWindowClose(t *testing.T) {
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
	if h.closedCnt != 0 || h.closeReqCnt != 0 {
		t.Fatalf("Closed=%d CloseRequested=%d, want 0 and 0 under fail-fast teardown", h.closedCnt, h.closeReqCnt)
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

func TestWindowTextBridgeLifecycleAndReentry(t *testing.T) {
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

		// 1. Activate fieldA (Session=1) and confirm Secure never emits packets.
		w.SetTextInput(&platform.TextInput{ID: "pw", X: 1, Y: 2, W: 3, H: 4, Secure: true, Text: "secret"})
		if len(mh.textInputs) != 0 {
			t.Fatalf("Secure emitted setTextInput: %+v", mh.textInputs)
		}
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "fieldA", X: 10, Y: 20, W: 120, H: 30, CaretX: 14, CaretY: 24, CaretH: 18})
		if len(mh.textInputs) != 1 || !mh.textInputs[0]["active"].(bool) || mh.textInputs[0]["sessionGen"].(uint64) != 2 {
			t.Fatalf("fieldA snap unexpected: %+v", mh.textInputs)
		}
		genA := mh.textInputs[0]["sessionGen"].(uint64)

		// 2. Same-session coordinate update must NOT emit Preedit("") while composing.
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: genA, TextCaretU16: 2, TextData: "ni"})
		if len(h.preedits) != 1 || h.preedits[0] != "ni" || !w.text.composing {
			t.Fatalf("preedit failed: %v composing=%t", h.preedits, w.text.composing)
		}
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "fieldA", X: 25, Y: 20, W: 120, H: 30, CaretX: 29, CaretY: 24, CaretH: 18})
		if len(h.preedits) != 1 || !w.text.composing || mh.textInputs[len(mh.textInputs)-1]["sessionGen"].(uint64) != genA {
			t.Fatalf("coord update broke composition: preedits=%v composing=%t snaps=%+v", h.preedits, w.text.composing, mh.textInputs)
		}

		// 3. Idempotent Preedit("") after already cleared.
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: genA, TextData: ""})
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: genA, TextData: ""})
		if len(h.preedits) != 2 || h.preedits[1] != "" {
			t.Fatalf("Preedit(\"\") not idempotent: %v", h.preedits)
		}

		// 4. Stale sessionGen is rejected without consulting TextInputFocusHandler (D4676).
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: genA + 99, TextData: "bad"})
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: genA + 99, TextData: "bad"})
		if len(h.preedits) != 2 || len(h.imeCommits) != 0 || len(h.texts) != 0 {
			t.Fatalf("stale text leaked: preedits=%v imeCommits=%+v texts=%v", h.preedits, h.imeCommits, h.texts)
		}

		// 5. Commit while composing delivers single atomic IMECommit{Session, FromComposition: true}, strips controls, and clears composing.
		preBeforeCommit := len(h.preedits)
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: genA, TextCaretU16: 1, TextData: "你"})
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: genA, TextData: "你\x7f好\r\n"})
		if len(h.preedits) != preBeforeCommit+1 || w.text.composing ||
			len(h.imeCommits) != 1 || h.imeCommits[0].Session != 1 || !h.imeCommits[0].FromComposition || h.imeCommits[0].Text != "你好" || len(h.texts) != 0 {
			t.Fatalf("atomic commit while composing unexpected: preedits=%v imeCommits=%+v texts=%v composing=%t",
				h.preedits, h.imeCommits, h.texts, w.text.composing)
		}

		// 6. Control-only commit while composing clears preedit via Preedit({Session}) without emitting IMECommit/Text.
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: genA, TextData: "x"})
		preBeforeCtrlComp := len(h.preedits)
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: genA, TextData: "\x00\x7f"})
		if len(h.preedits) != preBeforeCtrlComp+1 || h.preedits[preBeforeCtrlComp] != "" || w.text.composing || len(h.imeCommits) != 1 {
			t.Fatalf("control-only composing commit mismatch: preedits=%v imeCommits=%+v composing=%t",
				h.preedits, h.imeCommits, w.text.composing)
		}
		// All MsgTextCommit payloads route via Handler.IMECommit with Session and accurate FromComposition (D4676).
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: genA, OriginKeySeq: 77, TextData: "k"})
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: genA, OriginKeySeq: 0, TextFromComposition: false, TextData: "v"})
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: genA, OriginKeySeq: 0, TextFromComposition: true, TextData: "词"})
		if len(h.texts) != 0 || len(h.imeCommits) != 4 ||
			h.imeCommits[1].Session != 1 || h.imeCommits[1].FromComposition || h.imeCommits[1].Text != "k" ||
			h.imeCommits[2].Session != 1 || h.imeCommits[2].FromComposition || h.imeCommits[2].Text != "v" ||
			h.imeCommits[3].Session != 1 || !h.imeCommits[3].FromComposition || h.imeCommits[3].Text != "词" {
			t.Fatalf("MsgTextCommit routing mismatch: texts=%v imeCommits=%+v", h.texts, h.imeCommits)
		}

		// 7. SetTextInput session switch retires previous composition silently without echoing Preedit("") (D4676).
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: genA, TextData: "z"})
		preBeforeSwitch := len(h.preedits)
		w.SetTextInput(&platform.TextInput{Session: 2, ID: "fieldB", X: 1, Y: 1, W: 50, H: 20})
		if len(h.preedits) != preBeforeSwitch || w.text.composing || w.text.session != 2 {
			t.Fatalf("SetTextInput switch echoed Preedit or kept composing: pre=%v composing=%t sess=%d",
				h.preedits[preBeforeSwitch:], w.text.composing, w.text.session)
		}

		// 8. Blur (Focus=false) while composing emits Preedit({Session}) and allows re-entrant SetTextInput.
		genB := w.text.sessionGen
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: genB, TextData: "q"})
		h.onPreedit = func(s string, _ int) {
			if s == "" {
				w.SetTextInput(&platform.TextInput{Session: 3, ID: "fieldC", X: 5, Y: 5, W: 50, H: 20, Multiline: true})
			}
		}
		p.applyControlMessage(ControlMessage{Type: MsgFocus, Focused: false})
		h.onPreedit = nil
		p.applyControlMessage(ControlMessage{Type: MsgFocus, Focused: true})
		if w.text.session != 3 || w.text.fieldID != "fieldC" || w.text.mode != textModeIME {
			t.Fatalf("reentrant SetTextInput on blur Preedit failed: sess=%d field=%q mode=%d", w.text.session, w.text.fieldID, w.text.mode)
		}
		w.SetTextInput(&platform.TextInput{Session: 4, ID: "fieldD", X: 1, Y: 1, W: 50, H: 20})
		genD := w.text.sessionGen

		// 9. handleKey 3-step ordering:
		//    a) bridgeMatchedBefore && consumed && stillSameSession -> records ring, suppresses commit.
		//    b) bridgeMatchedBefore && !consumed && stillSameSession -> clears stale seq, skips deliverText.
		//    c) bridgeMatchedBefore && consumed && !stillSameSession -> never pollutes new session ring.
		//    d) bridgeMatchedBefore && !consumed && !stillSameSession -> never falls back to deliverText.
		//    e) !bridgeMatchedBefore (in-flight Tab to fieldE) -> falls back to 1B-2 deliverText.
		h.texts = nil
		imeBefore9 := len(h.imeCommits)
		h.keyConsume = true
		p.applyControlMessage(ControlMessage{Type: MsgKey, KeyDown: true, KeyTextBridgeActive: true, KeySeq: 11, KeySessionGen: genD, Key: "a", KeyCode: "KeyA"})
		h.keyConsume = false
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: genD, OriginKeySeq: 11, TextData: "a"})
		if len(h.texts) != 0 || len(h.imeCommits) != imeBefore9 {
			t.Fatalf("consumed bridge key commit was not suppressed: texts=%v imeCommits=%+v", h.texts, h.imeCommits[imeBefore9:])
		}
		w.text.recordSuppressedKey(12)
		p.applyControlMessage(ControlMessage{Type: MsgKey, KeyDown: true, KeyTextBridgeActive: true, KeySeq: 12, KeySessionGen: genD, Key: "b", KeyCode: "KeyB"})
		if len(h.texts) != 0 || w.text.consumeSuppressedKey(12) {
			t.Fatalf("unconsumed bridge key did not clear stale seq or delivered text: texts=%v", h.texts)
		}
		h.onKey = func(platform.KeyEvent) bool {
			w.SetTextInput(&platform.TextInput{Session: 5, ID: "fieldE", X: 1, Y: 1, W: 50, H: 20})
			return true
		}
		p.applyControlMessage(ControlMessage{Type: MsgKey, KeyDown: true, KeyTextBridgeActive: true, KeySeq: 13, KeySessionGen: genD, Key: "c", KeyCode: "KeyC"})
		genE := w.text.sessionGen
		if w.text.consumeSuppressedKey(13) {
			t.Fatal("consumed reentrant key polluted new session ring")
		}
		h.onKey = func(platform.KeyEvent) bool {
			w.SetTextInput(&platform.TextInput{Session: 6, ID: "fieldF", X: 1, Y: 1, W: 50, H: 20})
			return false
		}
		p.applyControlMessage(ControlMessage{Type: MsgKey, KeyDown: true, KeyTextBridgeActive: true, KeySeq: 14, KeySessionGen: genE, Key: "d", KeyCode: "KeyD"})
		h.onKey = nil
		if len(h.texts) != 0 {
			t.Fatalf("unconsumed reentrant bridge key wrongly fell back to deliverText: %v", h.texts)
		}
		// In-flight Tab key carrying stale genD arrives on active fieldF -> falls back to 1B-2 deliverText!
		p.applyControlMessage(ControlMessage{Type: MsgKey, KeyDown: true, KeyTextBridgeActive: true, KeySeq: 15, KeySessionGen: genD, Key: "e", KeyCode: "KeyE"})
		if len(h.texts) != 1 || h.texts[0] != "e" {
			t.Fatalf("in-flight cross-field Tab key lost first char: %v", h.texts)
		}
		// KeyCapture + IME delivers compositionend commit cleanly via IMECommit with Session & FromComposition.
		imeBeforeKC := len(h.imeCommits)
		w.SetKeyCapture(true)
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: w.text.sessionGen, OriginKeySeq: 0, TextFromComposition: true, TextData: "中"})
		w.SetKeyCapture(false)
		if len(h.imeCommits) != imeBeforeKC+1 || h.imeCommits[imeBeforeKC].Session != 6 || !h.imeCommits[imeBeforeKC].FromComposition || h.imeCommits[imeBeforeKC].Text != "中" {
			t.Fatalf("KeyCapture + IME commit failed: %+v", h.imeCommits)
		}

		// 10. Focus(false)->Focus(true), Hide()->Activate(), Visibility(false)->Visibility(true) auto-revive.
		p.applyControlMessage(ControlMessage{Type: MsgFocus, Focused: false})
		if w.text.mode != textModeOff || !w.text.declared {
			t.Fatalf("Focus(false) lost declared state: mode=%d decl=%t", w.text.mode, w.text.declared)
		}
		p.applyControlMessage(ControlMessage{Type: MsgFocus, Focused: true})
		if w.text.mode != textModeIME {
			t.Fatalf("Focus(true) did not revive IME: mode=%d", w.text.mode)
		}
		p.setDocVisible(false)
		if w.text.mode != textModeOff {
			t.Fatalf("docVisible(false) did not deactivate IME: mode=%d", w.text.mode)
		}
		p.setDocVisible(true)
		if w.text.mode != textModeIME {
			t.Fatalf("docVisible(true) did not revive IME: mode=%d", w.text.mode)
		}

		// 11. Control-only commit sanitizes to empty and skips Handler.IMECommit / Handler.Text.
		textCountBeforeCtrl := len(h.texts)
		imeCountBeforeCtrl := len(h.imeCommits)
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: w.text.sessionGen, TextData: "\x00\x7f"})
		if len(h.texts) != textCountBeforeCtrl || len(h.imeCommits) != imeCountBeforeCtrl {
			t.Fatalf("control-only commit delivered text: texts=%v imeCommits=%+v", h.texts, h.imeCommits[imeCountBeforeCtrl:])
		}

		// 8c. Hide() with re-entrant Activate() inside cancelActiveInput aborts Hide and keeps IME active.
		p.applyControlMessage(ControlMessage{
			Type: MsgPointer, PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
			Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 10, Y: 10,
		})
		h.onPointer = func(ev platform.PointerEvent) {
			if ev.Phase == platform.PointerCancel {
				w.Activate()
			}
		}
		w.Hide()
		h.onPointer = nil
		if !w.shown || w.text.mode != textModeIME {
			t.Fatalf("reentrant Activate inside Hide broke IME: shown=%t mode=%d", w.shown, w.text.mode)
		}

		// 8d. Under -tags ambi_metrics, deliverPreedit and deliverIMECommit propagate NoteInputTime and clear it afterward.
		nowMs := p.workerNowEpochMs()
		preTimesBefore := len(h.preeditTimes)
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: w.text.sessionGen, TextCaretU16: 1, TextData: "m", TimestampMs: nowMs})
		imeTimesBefore := len(h.imeCommitTimes)
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: w.text.sessionGen, OriginKeySeq: 0, TextData: "好", TimestampMs: nowMs})
		if platform.MeasureInputTime {
			if len(h.preeditTimes) != preTimesBefore+1 || h.preeditTimes[preTimesBefore].IsZero() {
				t.Fatalf("deliverPreedit lost NoteInputTime under ambi_metrics: %v", h.preeditTimes[preTimesBefore:])
			}
			if len(h.imeCommitTimes) != imeTimesBefore+1 || h.imeCommitTimes[imeTimesBefore].IsZero() {
				t.Fatalf("deliverIMECommit lost NoteInputTime under ambi_metrics: %v", h.imeCommitTimes[imeTimesBefore:])
			}
			if !h.notedTime.IsZero() {
				t.Fatalf("NoteInputTime was not cleared after deliverIMECommit: %v", h.notedTime)
			}
		}

		// 12. Close clears declared state and deactivates without emitting Preedit.
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: w.text.sessionGen, TextData: "bye"})
		preBeforeClose := len(h.preedits)
		snapsBeforeClose := len(mh.textInputs)
		w.Close()
		if w.text.declared || w.text.mode != textModeOff || len(h.preedits) != preBeforeClose {
			t.Fatalf("Close left text state or emitted Preedit: decl=%t mode=%d pre=%v",
				w.text.declared, w.text.mode, h.preedits[preBeforeClose:])
		}
		if len(mh.textInputs) != snapsBeforeClose+1 || mh.textInputs[len(mh.textInputs)-1]["active"].(bool) {
			t.Fatalf("Close did not send deactivate snapshot: %+v", mh.textInputs[snapsBeforeClose:])
		}
		w.SetTextInput(&platform.TextInput{Session: 99, ID: "after-close", X: 1, Y: 1, W: 10, H: 10})
		p.Quit()
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs = %d, want 0", p.LiveJSFuncs())
	}
}

func TestPlatformTextInputSessionAndMultilineRebuild(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 400, "height": 300, "scale": 1, "physWidth": 400, "physHeight": 300, "focused": true, "docVisible": true,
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

		// Anonymous Session=55 activates cleanly even with ID=="".
		w.SetTextInput(&platform.TextInput{Session: 55, ID: "", X: 10, Y: 20, W: 120, H: 30})
		gen1 := w.text.sessionGen
		if w.text.mode != textModeIME || gen1 == 0 {
			t.Fatalf("anonymous Session failed to activate: mode=%d gen=%d", w.text.mode, gen1)
		}

		// Selection-only update preserves sessionGen and composition.
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: gen1, TextCaretU16: 1, TextData: "你"})
		w.SetTextInput(&platform.TextInput{Session: 55, ID: "", X: 10, Y: 20, W: 120, H: 30, SelStart: 1, SelEnd: 2, TextRev: 3})
		if w.text.sessionGen != gen1 || !w.text.composing {
			t.Fatalf("selection update rotated session: gen=%d want=%d composing=%t", w.text.sessionGen, gen1, w.text.composing)
		}

		// Defensive fallback for an unlawful in-place Multiline flip under the same
		// Session (Multiline is immutable per non-zero Session per D4679): Web
		// silently rotates sessionGen to rebuild the EditHost without leaking Preedit.
		preBefore := len(h.preedits)
		w.SetTextInput(&platform.TextInput{Session: 55, ID: "", X: 10, Y: 20, W: 120, H: 30, Multiline: true})
		gen2 := w.text.sessionGen
		if gen2 <= gen1 || w.text.composing || len(h.preedits) != preBefore {
			t.Fatalf("defensive in-place Multiline fallback failed: gen=%d->%d composing=%t pre=%v", gen1, gen2, w.text.composing, h.preedits[preBefore:])
		}

		// Attaching an AX ID to the same Session refreshes textBridgeNodeID under the same sessionGen
		// without interrupting an active composition (D4676).
		p.applyControlMessage(ControlMessage{Type: MsgAXActivate, AXActive: true})
		w.SetAccessibility(&platform.AXNode{
			ID: "root", Role: "window",
			Children: []*platform.AXNode{{ID: "ax-55", Role: "textfield", Focused: true, Actions: []string{"set_value"}, X: 10, Y: 20, W: 120, H: 30}},
		})
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: gen2, TextCaretU16: 1, TextData: "好"})
		snapsBeforeAX := len(mh.textInputs)
		w.SetTextInput(&platform.TextInput{Session: 55, ID: "ax-55", X: 10, Y: 20, W: 120, H: 30, Multiline: true})
		if w.text.sessionGen != gen2 || !w.text.composing || len(mh.textInputs) != snapsBeforeAX+1 ||
			mh.textInputs[snapsBeforeAX]["textBridgeNodeID"].(uint32) == 0 {
			t.Fatalf("AX ID attach broke session or missed link push: gen=%d composing=%t snaps=%+v",
				w.text.sessionGen, w.text.composing, mh.textInputs[snapsBeforeAX:])
		}
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: gen2, TextFromComposition: true, TextData: "好"})
		if len(h.imeCommits) != 1 || h.imeCommits[0].Session != 55 || !h.imeCommits[0].FromComposition || h.imeCommits[0].Text != "好" {
			t.Fatalf("AX ID change within same Session dropped valid commit: %+v", h.imeCommits)
		}

		// handlePaste authorizes by (session, sessionGen) completely decoupled from AX fieldID / TextInputFocusHandler (P1-4).
		h.onTextFocused = func(string) bool { return false }
		w.handlePaste(webPasteMsg{sessionGen: gen2, policyGen: w.input.syncPolicyGen, async: true, text: "pasted-55"})
		w.handlePaste(webPasteMsg{sessionGen: gen1, policyGen: w.input.syncPolicyGen, async: true, text: "stale-gen"})
		h.onTextFocused = nil
		if len(h.pastes) != 1 || h.pastes[0].Text != "pasted-55" {
			t.Fatalf("handlePaste session/sessionGen authorization mismatch: %+v", h.pastes)
		}

		// Switching Session (55 -> 99) retires composition silently.
		p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: gen2, TextCaretU16: 1, TextData: "再"})
		preBeforeSwitch := len(h.preedits)
		w.SetTextInput(&platform.TextInput{Session: 99, ID: "", X: 10, Y: 20, W: 120, H: 30})
		if len(h.preedits) != preBeforeSwitch || w.text.session != 99 {
			t.Fatalf("Session switch leaked Preedit: pre=%v sess=%d", h.preedits[preBeforeSwitch:], w.text.session)
		}
		// Late commit carrying old gen2 is rejected.
		p.applyControlMessage(ControlMessage{Type: MsgTextCommit, TextSessionGen: gen2, OriginKeySeq: 0, TextFromComposition: true, TextData: "stale"})
		if len(h.imeCommits) != 1 {
			t.Fatalf("stale gen2 commit leaked into session 99: %+v", h.imeCommits)
		}

		w.Close()
		p.Quit()
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPlatformPrefsLocaleClipboardPasteAndFairness(t *testing.T) {
	prefsBytes := EncodeSystemPrefs(ControlMessage{
		Dark:         true,
		HighContrast: true,
		TextScale:    1.25,
	})
	localeBytes := EncodeLocale(webLocaleWire{
		HourCycle:      24,
		FirstWeekday:   2,
		GroupingKind:   platform.NumberGroupingPattern,
		GroupingCount:  1,
		GroupingSizes:  [8]uint8{3},
		RegionalFormat: "zh-CN",
		DecimalSep:     ".",
		GroupingSep:    ",",
		Languages:      []string{"zh-CN", "en-US"},
	})
	prefsU8 := js.Global().Get("Uint8Array").New(len(prefsBytes))
	js.CopyBytesToJS(prefsU8, prefsBytes)
	localeU8 := js.Global().Get("Uint8Array").New(len(localeBytes))
	js.CopyBytesToJS(localeU8, localeBytes)

	mh := newMockHost(map[string]any{
		"width":        640,
		"height":       480,
		"scale":        1,
		"physWidth":    640,
		"physHeight":   480,
		"focused":      true,
		"docVisible":   true,
		"prefsPacket":  prefsU8,
		"localePacket": localeU8,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	var readGot platform.ClipboardData
	var readErr error
	var canceledErr error
	var order []string

	err := p.Run(func() {
		if p.LiveJSFuncs() != 7 {
			t.Fatalf("LiveJSFuncs during Run = %d, want 7", p.LiveJSFuncs())
		}
		if _, err := p.NewWindow(platform.WindowOptions{}, h); err != nil {
			t.Fatal(err)
		}
		sp := p.SystemPreferences()
		if !sp.Dark || !sp.HighContrast || sp.TextScale != 1.25 {
			t.Fatalf("unexpected initial SystemPreferences: %+v", sp)
		}
		loc := p.SystemLocale()
		if loc.RegionalFormat != "zh-CN" || len(loc.Languages) != 2 {
			t.Fatalf("unexpected initial SystemLocale: %+v", loc)
		}
		if dp := p.DatePreferences(); dp.HourCycle != 24 || dp.FirstWeekday == nil || *dp.FirstWeekday != time.Monday {
			t.Fatalf("unexpected initial DatePreferences: %+v", dp)
		}

		// WriteClipboardText + ReadClipboardData + ClearClipboard.
		if err := p.WriteClipboardText("alpha"); err != nil {
			t.Fatal(err)
		}
		if len(mh.clipWrites) != 1 {
			t.Fatalf("expected 1 writeClipboard call, got %d", len(mh.clipWrites))
		}
		mh.onClip.Invoke(map[string]any{
			"type":        "clipboardWriteResult",
			"writeGen":    1,
			"ok":          true,
			"writtenMask": float64(platform.ClipboardText),
			"errCode":     0,
		})
		p.ReadClipboardData(platform.ClipboardText|platform.ClipboardImage, func(d platform.ClipboardData, err error) {
			readGot = d
			readErr = err
		})
		if len(mh.clipReads) != 1 {
			t.Fatalf("expected 1 readClipboard call, got %d", len(mh.clipReads))
		}
		mh.onClip.Invoke(map[string]any{
			"type":          "clipboardReadResult",
			"reqID":         1,
			"errCode":       0,
			"text":          "beta",
			"html":          "",
			"imageType":     "",
			"imageBytes":    nil,
			"customEntries": []any{},
		})
		for p.dispatchOnce() {
		}
		if !p.OwnsClipboard() || p.ClipboardFormats() != platform.ClipboardText {
			t.Fatalf("expected owned text clipboard after write receipt: owns=%t fmt=%d", p.OwnsClipboard(), p.ClipboardFormats())
		}

		// Fairness: enqueue 6 clipResults + 1 inbound ControlBatch; dispatchOnce
		// must yield to inbound after K=4 clipResults.
		if p.clip.readReqs == nil {
			p.clip.readReqs = make(map[uint64]clipReadReq)
		}
		for i := range 6 {
			id := uint64(i + 10)
			p.clip.readReqs[id] = clipReadReq{
				id:   id,
				want: platform.ClipboardText,
				done: func(platform.ClipboardData, error) { order = append(order, "clip") },
			}
			p.enqueueClipResult(webClipResult{kind: clipResRead, reqID: id, errCode: ClipErrNone, text: "x", estBytes: 64})
		}
		p.mu.Lock()
		p.inQueue = append(p.inQueue, inboundItem{
			kind: inboundControl,
			batch: EncodeSystemPrefs(ControlMessage{
				Dark:         true,
				HighContrast: true,
				ForcedColors: true,
				TextScale:    1.25,
			}),
		})
		p.mu.Unlock()
		p.WatchSystemPreferences(func() { order = append(order, "prefs") })
		for range 7 {
			p.dispatchOnce()
		}
		if len(order) != 7 || order[4] != "prefs" {
			t.Fatalf("dispatchOnce fairness violated: %v", order)
		}

		// Paste in textModeOff delivers PasteData.
		mh.onClip.Invoke(map[string]any{
			"type":       "paste",
			"seq":        1,
			"sessionGen": 0,
			"policyGen":  0,
			"async":      false,
			"text":       "pasted-text",
			"html":       "<b>p</b>",
			"urls":       []any{"https://example.com"},
			"imageType":  "",
			"imageBytes": nil,
		})

		// Unresolved read at teardown must settle with ErrCanceled.
		p.ReadClipboardData(platform.ClipboardText, func(_ platform.ClipboardData, err error) {
			canceledErr = err
		})
		p.Post(p.Quit)
	})
	if err != nil {
		t.Fatal(err)
	}
	if readErr != nil || readGot.Text != "beta" {
		t.Fatalf("ReadClipboardData = (%+v, %v), want beta nil", readGot, readErr)
	}
	if !errors.Is(canceledErr, platform.ErrCanceled) {
		t.Fatalf("teardown read err = %v, want ErrCanceled", canceledErr)
	}
	if len(h.pastes) != 1 || h.pastes[0].Text != "pasted-text" || h.pastes[0].HTML != "<b>p</b>" {
		t.Fatalf("unexpected delivered pastes: %+v", h.pastes)
	}
	if p.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs after Run = %d, want 0", p.LiveJSFuncs())
	}
}

func TestPlatformR1LazyDeliveriesCustomSkipAndSecurePaste(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	var sameFrameErr error
	var retErr1, retErr2 error
	var customGot platform.ClipboardData
	var customErr error

	err := p.Run(func() {
		win, err := p.NewWindow(platform.WindowOptions{}, h)
		if err != nil {
			t.Fatal(err)
		}
		w := win.(*Window)

		// 1. parseJSCustomEntries skips external reserved key ("png") without
		//    dropping valid Text or sibling custom entries (P1-5).
		p.ReadClipboardData(platform.ClipboardText|platform.ClipboardCustom, func(d platform.ClipboardData, err error) {
			customGot = d
			customErr = err
		})
		validBytes := js.Global().Get("Uint8Array").New(2)
		js.CopyBytesToJS(validBytes, []byte{9, 8})
		reservedBytes := js.Global().Get("Uint8Array").New(1)
		js.CopyBytesToJS(reservedBytes, []byte{1})
		mh.onClip.Invoke(map[string]any{
			"type":       "clipboardReadResult",
			"reqID":      1,
			"errCode":    0,
			"text":       "keep-text",
			"html":       "",
			"imageType":  "",
			"imageBytes": nil,
			"customEntries": []any{
				map[string]any{"mime": "png", "bytes": reservedBytes},
				map[string]any{"mime": "application/x-kept", "bytes": validBytes},
			},
		})
		for p.dispatchOnce() {
		}

		// 2. Secure field rejects sync paste carrying imageBytes and rejects when unfocused.
		w.SetTextInput(&platform.TextInput{ID: "pw", X: 1, Y: 1, W: 50, H: 20, Secure: true})
		w.handlePaste(webPasteMsg{sessionGen: 0, policyGen: 0, async: false, text: "x", imageType: "image/png", imageBytes: []byte{1}})
		p.latestGeom.focused = false
		w.handlePaste(webPasteMsg{sessionGen: 0, policyGen: 0, async: false, text: "y"})
		p.latestGeom.focused = true
		if len(h.pastes) != 0 {
			t.Fatalf("Secure accepted forbidden paste: %+v", h.pastes)
		}
		w.handlePaste(webPasteMsg{sessionGen: 0, policyGen: 0, async: false, text: "ok-sec"})
		if len(h.pastes) != 1 || h.pastes[0].Text != "ok-sec" {
			t.Fatalf("Secure rejected valid sync text paste: %+v", h.pastes)
		}

		// 3. Retired 2-way read where first callback calls Quit() must still settle
		//    the second callback with ErrCanceled (P1-2).
		retImg := newFakePendingImage(false, []byte{1, 2, 3})
		st, err := p.clip.prepareWrite(platform.ClipboardData{Text: "r", Image: retImg}, true)
		if err != nil {
			t.Fatal(err)
		}
		p.ReadClipboardData(platform.ClipboardText, func(_ platform.ClipboardData, err error) {
			retErr1 = err
			p.Quit()
		})
		p.ReadClipboardData(platform.ClipboardImage, func(_ platform.ClipboardData, err error) {
			retErr2 = err
		})
		if err := p.WriteClipboardText("replace"); err != nil {
			t.Fatal(err)
		}
		p.applyEncodeSettlement(p.clip.settleStagingEncode(st.gen, []byte{1, 2, 3}))
	})
	if err != nil {
		t.Fatal(err)
	}
	if customErr != nil || customGot.Text != "keep-text" || len(customGot.Custom) != 1 || len(customGot.Custom["application/x-kept"]) != 2 {
		t.Fatalf("reserved custom skip failed: (%+v, %v)", customGot, customErr)
	}
	if retErr1 != nil || !errors.Is(retErr2, platform.ErrCanceled) {
		t.Fatalf("retired Quit propagation failed: err1=%v err2=%v", retErr1, retErr2)
	}

	// 4. Same-frame ReadClipboardData(ClipboardURLs) followed immediately by Quit()
	//    must settle exactly once with ErrCanceled.
	mh2 := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh2.release()
	p2 := newWithHost(mh2.obj)
	sameFrameCalls := 0
	if err := p2.Run(func() {
		p2.ReadClipboardData(platform.ClipboardURLs, func(_ platform.ClipboardData, err error) {
			sameFrameCalls++
			sameFrameErr = err
		})
		p2.Quit()
	}); err != nil {
		t.Fatal(err)
	}
	if sameFrameCalls != 1 || !errors.Is(sameFrameErr, platform.ErrCanceled) {
		t.Fatalf("same-frame ReadClipboardData(URLs)+Quit got calls=%d err=%v, want calls=1 ErrCanceled", sameFrameCalls, sameFrameErr)
	}
}

func TestPlatformR2BoundedDrainSingleTokenAndPanicPropagation(t *testing.T) {
	// 1a. 64-way continuous re-entrancy stays bounded per dispatchOnce with a single
	//     scheduled drain token and yields fairly to queued inQueue and Post work.
	mh := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh.release()
	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	if err := p.Run(func() {
		if _, err := p.NewWindow(platform.WindowOptions{}, h); err != nil {
			t.Fatal(err)
		}
		for p.dispatchOnce() {
		}
		var order []string
		round1Calls := 0
		round2Calls := 0
		for i := range maxClipReads {
			idx := i
			p.ReadClipboardData(platform.ClipboardURLs, func(platform.ClipboardData, error) {
				round1Calls++
				if idx == 0 {
					// Multi re-entry within one callback must still enqueue only one drain token.
					for range 2 {
						p.ReadClipboardData(platform.ClipboardURLs, func(platform.ClipboardData, error) {
							round2Calls++
						})
					}
					return
				}
				p.ReadClipboardData(platform.ClipboardURLs, func(platform.ClipboardData, error) {
					round2Calls++
				})
			})
		}
		if len(p.postQueue) != 1 || !p.clip.pendingDrainScheduled {
			t.Fatalf("after 64 enqueues: postQueue=%d scheduled=%t, want 1 true", len(p.postQueue), p.clip.pendingDrainScheduled)
		}
		p.Post(func() { order = append(order, "post") })
		p.mu.Lock()
		p.inQueue = append(p.inQueue, inboundItem{kind: inboundControl, batch: EncodeFocus(true)})
		p.mu.Unlock()

		// Focus (inQueue) runs before postQueue.
		if !p.dispatchOnce() {
			t.Fatal("expected focus dispatch")
		}
		order = append(order, "focus")
		// Single dispatchOnce runs exactly round 1 (64 items) and re-schedules 1 drain token.
		if !p.dispatchOnce() {
			t.Fatal("expected batch 1 drain")
		}
		if round1Calls != maxClipReads || round2Calls != 0 {
			t.Fatalf("after single drain: round1=%d round2=%d, want %d 0", round1Calls, round2Calls, maxClipReads)
		}
		if len(p.postQueue) != 2 || !p.clip.pendingDrainScheduled {
			t.Fatalf("expected [post, drain2]: postQueue=%d scheduled=%t", len(p.postQueue), p.clip.pendingDrainScheduled)
		}
		// Interleaved Post runs strictly before round 2 drain.
		if !p.dispatchOnce() {
			t.Fatal("expected interleaved post")
		}
		if len(order) != 2 || order[0] != "focus" || order[1] != "post" || round2Calls != 0 {
			t.Fatalf("unfair ordering: order=%v round2=%d", order, round2Calls)
		}
		if !p.dispatchOnce() {
			t.Fatal("expected batch 2 drain")
		}
		if round2Calls != maxClipReads+1 || p.clip.pendingDrainScheduled || len(p.clip.pendingDeliveries) != 0 {
			t.Fatalf("after batch 2: round2=%d scheduled=%t pending=%d", round2Calls, p.clip.pendingDrainScheduled, len(p.clip.pendingDeliveries))
		}

		// 1b. applyEncodeSettlement while pendingDrainScheduled==true drains directly
		//     without clearing the flag or enqueueing a duplicate drain token.
		p.ReadClipboardData(platform.ClipboardURLs, func(platform.ClipboardData, error) {})
		postBefore := len(p.postQueue)
		if !p.clip.pendingDrainScheduled || postBefore != 1 {
			t.Fatalf("setup 1b failed: scheduled=%t postQueue=%d", p.clip.pendingDrainScheduled, postBefore)
		}
		retImg := newFakePendingImage(false, []byte{1, 2})
		st, err := p.clip.prepareWrite(platform.ClipboardData{Text: "s", Image: retImg}, true)
		if err != nil {
			t.Fatal(err)
		}
		reentrantCalls := 0
		p.ReadClipboardData(platform.ClipboardText, func(platform.ClipboardData, error) {
			p.ReadClipboardData(platform.ClipboardURLs, func(platform.ClipboardData, error) {
				reentrantCalls++
			})
		})
		if err := p.WriteClipboardText("replace"); err != nil {
			t.Fatal(err)
		}
		p.applyEncodeSettlement(p.clip.settleStagingEncode(st.gen, []byte{1, 2}))
		if !p.clip.pendingDrainScheduled || len(p.postQueue) != postBefore {
			t.Fatalf("applyEncodeSettlement broke single-token invariant: scheduled=%t postQueue=%d want=%d", p.clip.pendingDrainScheduled, len(p.postQueue), postBefore)
		}
		if !p.dispatchOnce() {
			t.Fatal("expected scheduled drain after applyEncodeSettlement")
		}
		if reentrantCalls != 1 || p.clip.pendingDrainScheduled {
			t.Fatalf("scheduled drain mismatch: reentrant=%d scheduled=%t", reentrantCalls, p.clip.pendingDrainScheduled)
		}
		p.Quit()
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Callback panic propagates fail-fast through Platform.Run minimal
	//    teardown: cb1 runs once, cb2 is not invoked during panic unwind,
	//    and JS host/callbacks are still released.
	mh2 := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh2.release()
	p2 := newWithHost(mh2.obj)
	cb1Calls, cb2Calls := 0, 0
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = p2.Run(func() {
			retImg := newFakePendingImage(false, []byte{9, 8, 7, 6})
			st, err := p2.clip.prepareWrite(platform.ClipboardData{Text: "p", Image: retImg}, true)
			if err != nil {
				t.Fatal(err)
			}
			p2.ReadClipboardData(platform.ClipboardText, func(platform.ClipboardData, error) {
				cb1Calls++
				panic("boom-first")
			})
			p2.ReadClipboardData(platform.ClipboardImage, func(platform.ClipboardData, error) {
				cb2Calls++
				panic("boom-second")
			})
			if err := p2.WriteClipboardText("replace"); err != nil {
				t.Fatal(err)
			}
			p2.Post(func() {
				p2.applyEncodeSettlement(p2.clip.settleStagingEncode(st.gen, []byte{9, 8, 7, 6}))
			})
		})
	}()
	if recovered != "boom-first" {
		t.Fatalf("recovered panic = %v, want boom-first", recovered)
	}
	if cb1Calls != 1 || cb2Calls != 0 || p2.LiveJSFuncs() != 0 || mh2.disposed != 1 || p2.state.Load() != platClosed {
		t.Fatalf("fail-fast panic teardown mismatch: cb1=%d cb2=%d live=%d disposed=%d state=%d", cb1Calls, cb2Calls, p2.LiveJSFuncs(), mh2.disposed, p2.state.Load())
	}

	// 3. platIdle delivers ErrUnavailable once after Run starts; platRunning &&
	//    quitRequested settles once via beginTeardown; platClosed drops silently.
	mh3 := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh3.release()
	p3 := newWithHost(mh3.obj)
	idleCalls := 0
	var idleErr error
	p3.ReadClipboardData(platform.ClipboardText, func(_ platform.ClipboardData, err error) {
		idleCalls++
		idleErr = err
	})
	quitReadCalls := 0
	var quitReadErr error
	if err := p3.Run(func() {
		if !p3.dispatchOnce() {
			t.Fatal("expected platIdle scheduled drain")
		}
		if idleCalls != 1 || !errors.Is(idleErr, platform.ErrUnavailable) || p3.clip.pendingDrainScheduled {
			t.Fatalf("platIdle ReadClipboardData got calls=%d err=%v scheduled=%t", idleCalls, idleErr, p3.clip.pendingDrainScheduled)
		}
		p3.Quit()
		p3.ReadClipboardData(platform.ClipboardText, func(_ platform.ClipboardData, err error) {
			quitReadCalls++
			quitReadErr = err
		})
	}); err != nil {
		t.Fatal(err)
	}
	if quitReadCalls != 1 || !errors.Is(quitReadErr, platform.ErrCanceled) {
		t.Fatalf("quitRequested ReadClipboardData got calls=%d err=%v, want 1 ErrCanceled", quitReadCalls, quitReadErr)
	}
	closedCalls := 0
	p3.ReadClipboardData(platform.ClipboardText, func(platform.ClipboardData, error) {
		closedCalls++
	})
	if closedCalls != 0 || len(p3.clip.pendingDeliveries) != 0 {
		t.Fatalf("platClosed ReadClipboardData got calls=%d pending=%d, want 0 0", closedCalls, len(p3.clip.pendingDeliveries))
	}
}

func TestStreamFileDialogsNoDeadlockInDoneAndLifecycle(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 640, "height": 480, "scale": 1, "physWidth": 640, "physHeight": 480, "focused": true, "docVisible": true,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}

	// Schedule async JS callback replies via Promise.resolve().then(...) so the
	// real syscall/js eventHandler stack delivers IO replies while G_ui is
	// synchronously blocked inside done -> r.Read() (Go Wasm lock_js.go regression).
	scheduleReply := func(payload map[string]any) {
		jsVal := js.ValueOf(payload)
		var cb js.Func
		cb = js.FuncOf(func(_ js.Value, _ []js.Value) any {
			defer cb.Release()
			mh.onFile.Invoke(jsVal)
			return nil
		})
		js.Global().Get("Promise").Call("resolve").Call("then", cb)
	}

	readChunks := 0
	payload := []byte("hello-stream-wasm")
	mh.onFileRead = func(opID, _, offset, _ uint64) {
		readChunks++
		if offset >= uint64(len(payload)) {
			scheduleReply(map[string]any{
				"type":    "fileReadResult",
				"opID":    float64(opID),
				"errCode": float64(FileErrNone),
				"data":    js.Global().Get("Uint8Array").New(0),
			})
			return
		}
		u8 := js.Global().Get("Uint8Array").New(len(payload) - int(offset))
		js.CopyBytesToJS(u8, payload[offset:])
		scheduleReply(map[string]any{
			"type":    "fileReadResult",
			"opID":    float64(opID),
			"errCode": float64(FileErrNone),
			"data":    u8,
		})
	}
	var savedBytes []byte
	mh.onFileWOpen = func(opID, _ uint64) {
		scheduleReply(map[string]any{"type": "fileWriteOpenResult", "opID": float64(opID), "errCode": float64(FileErrNone)})
	}
	mh.onFileWChunk = func(opID, _ uint64, data []byte) {
		savedBytes = append(savedBytes, data...)
		scheduleReply(map[string]any{"type": "fileWriteChunkResult", "opID": float64(opID), "errCode": float64(FileErrNone)})
	}
	mh.onFileWClose = func(opID, _ uint64) {
		scheduleReply(map[string]any{"type": "fileWriteCommitResult", "opID": float64(opID), "errCode": float64(FileErrNone)})
	}

	var readOut []byte
	var saveErr error
	var dirErr, canceledErr, idleErr, idleCancelOpenErr, idleCancelSaveErr, quitErr error

	// platIdle queues ErrUnavailable, while an already-canceled ctx takes precedence with ErrCanceled.
	//nolint:staticcheck // intentionally testing nil ctx handling per D2929.
	p.OpenFileHandles(nil, platform.OpenOptions{}, func(_ []platform.FileHandle, err error) {
		idleErr = err
	})
	idleCanceledCtx, cancelIdle := context.WithCancel(context.Background())
	cancelIdle()
	p.OpenFileHandles(idleCanceledCtx, platform.OpenOptions{}, func(_ []platform.FileHandle, err error) {
		idleCancelOpenErr = err
	})
	p.SaveFileHandle(idleCanceledCtx, platform.SaveOptions{}, func(_ platform.FileHandle, err error) {
		idleCancelSaveErr = err
	})

	err := p.Run(func() {
		win, err := p.NewWindow(platform.WindowOptions{}, h)
		if err != nil {
			t.Fatal(err)
		}
		p.Post(func() {
			// Verify nil-ctx Directories fail-closed and already-canceled ctx precedence.
			//nolint:staticcheck // intentionally testing nil ctx handling per D2929.
			p.OpenFileHandles(nil, platform.OpenOptions{Directories: true}, func(_ []platform.FileHandle, err error) {
				dirErr = err
			})
			cctx, cancel := context.WithCancel(context.Background())
			cancel()
			p.OpenFileHandles(cctx, platform.OpenOptions{Directories: true}, func(_ []platform.FileHandle, err error) {
				canceledErr = err
			})
			// Live dialog -> done synchronously opens & reads entire file without deadlock!
			p.OpenFileHandles(context.Background(), platform.OpenOptions{Multiple: true}, func(hs []platform.FileHandle, err error) {
				if err != nil || len(hs) != 1 {
					t.Errorf("open callback = (%d, %v)", len(hs), err)
					p.Quit()
					return
				}
				fh := hs[0]
				defer fh.Close()
				r, rErr := fh.OpenRead()
				if rErr != nil {
					t.Errorf("OpenRead = %v", rErr)
					p.Quit()
					return
				}
				defer r.Close()
				buf := make([]byte, 64)
				for {
					n, err := r.Read(buf)
					if n > 0 {
						readOut = append(readOut, buf[:n]...)
					}
					if err != nil {
						break
					}
				}
				// Next chain SaveFileHandle synchronously inside Post.
				p.SaveFileHandle(context.Background(), platform.SaveOptions{Name: "out.txt"}, func(sfh platform.FileHandle, sErr error) {
					if sErr != nil {
						saveErr = sErr
						p.Quit()
						return
					}
					defer sfh.Close()
					w, wErr := sfh.OpenWrite()
					if wErr != nil {
						saveErr = wErr
						p.Quit()
						return
					}
					if _, wErr = w.Write([]byte("saved-via-wasm")); wErr != nil {
						saveErr = wErr
						_ = w.Close()
						p.Quit()
						return
					}
					saveErr = w.Close()
					// Verify Hide/Close emit relayOnly cancel when dialog active.
					p.OpenFileHandles(context.Background(), platform.OpenOptions{Parent: win}, func(_ []platform.FileHandle, _ error) {})
					win.Hide()
					// Trigger fileAbortAll via real JS callback and quit.
					mh.onFile.Invoke(map[string]any{"type": "fileAbortAll"})
					p.Quit()
					p.SaveFileHandle(context.Background(), platform.SaveOptions{}, func(_ platform.FileHandle, err error) {
						quitErr = err
					})
				})
				scheduleReply(map[string]any{
					"type":     "fileDialogResult",
					"reqID":    float64(mh.fileSaves[len(mh.fileSaves)-1]),
					"kind":     "save",
					"errCode":  float64(FileErrNone),
					"saveName": "out.txt",
					"saveMIME": "text/plain",
				})
			})
			scheduleReply(map[string]any{
				"type":    "fileDialogResult",
				"reqID":   float64(mh.fileOpens[len(mh.fileOpens)-1]),
				"kind":    "open",
				"errCode": float64(FileErrNone),
				"files": []any{
					map[string]any{
						"workerFileID": float64(1),
						"name":         "hello.txt",
						"mimeType":     "text/plain",
						"size":         float64(len(payload)),
					},
				},
			})
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(idleErr, platform.ErrUnavailable) || !errors.Is(idleCancelOpenErr, platform.ErrCanceled) || !errors.Is(idleCancelSaveErr, platform.ErrCanceled) || !errors.Is(dirErr, platform.ErrUnsupported) || !errors.Is(canceledErr, platform.ErrCanceled) || !errors.Is(quitErr, platform.ErrCanceled) {
		t.Fatalf("unexpected dialog errs: idle=%v idleCancelOpen=%v idleCancelSave=%v dir=%v canceled=%v quit=%v",
			idleErr, idleCancelOpenErr, idleCancelSaveErr, dirErr, canceledErr, quitErr)
	}
	if !bytes.Equal(readOut, payload) || readChunks != 2 {
		t.Fatalf("readOut=%q chunks=%d, want %q 2", string(readOut), readChunks, string(payload))
	}
	if saveErr != nil || string(savedBytes) != "saved-via-wasm" {
		t.Fatalf("saveErr=%v savedBytes=%q", saveErr, string(savedBytes))
	}
	if len(mh.fileReleases) == 0 {
		t.Fatal("expected fileRelease call after closing read handle")
	}
	if len(mh.fileCancels) == 0 || mh.fileCancels[0][1] != 1 {
		t.Fatalf("expected relayOnly=1 cancel on Hide, got %v", mh.fileCancels)
	}
	if p.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs after Run = %d, want 0", p.LiveJSFuncs())
	}

	// Verify fileRetFalse settles unstarted dialog cleanly without hanging, and
	// malformed onFile payloads are safely dropped.
	mh2 := newMockHost(map[string]any{
		"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
	})
	defer mh2.release()
	mh2.fileRetFalse = true
	p2 := newWithHost(mh2.obj)
	var failOpenErr, failSaveErr error
	if err := p2.Run(func() {
		mh2.onFile.Invoke()
		mh2.onFile.Invoke(js.Null())
		mh2.onFile.Invoke(map[string]any{"type": "unknown"})
		mh2.onFile.Invoke(map[string]any{"type": "fileDialogResult", "reqID": 0})
		mh2.onFile.Invoke(map[string]any{"type": "fileDialogResult", "reqID": 1, "kind": "bad"})
		mh2.onFile.Invoke(map[string]any{"type": "fileDialogResult", "reqID": 1, "kind": "open", "errCode": 0, "files": []any{map[string]any{"workerFileID": 0}}})
		// Malformed saveName (over maxFileNameBytes*4) must still abort remote save reqID=777.
		mh2.onFile.Invoke(map[string]any{
			"type":     "fileDialogResult",
			"reqID":    float64(777),
			"kind":     "save",
			"errCode":  float64(FileErrNone),
			"saveName": strings.Repeat("s", maxFileNameBytes*4+1),
			"saveMIME": "text/plain",
		})
		// Partially malformed open list must still release valid workerFileID 1 and 88.
		mh2.onFile.Invoke(map[string]any{
			"type":    "fileDialogResult",
			"reqID":   float64(778),
			"kind":    "open",
			"errCode": float64(FileErrNone),
			"files": []any{
				map[string]any{"workerFileID": float64(1), "name": strings.Repeat("x", maxFileNameBytes*4+1), "mimeType": "text/plain", "size": float64(1)},
				"not-an-object",
				map[string]any{"workerFileID": float64(88), "name": "ok.bin", "mimeType": "application/octet-stream", "size": float64(2)},
			},
		})
		mh2.onFile.Invoke(map[string]any{"type": "fileReadResult", "opID": 99, "errCode": 0, "data": "bad"})
		mh2.onFile.Invoke(map[string]any{"type": "fileWriteChunkResult", "opID": 99, "errCode": 0})
		p2.OpenFileHandles(context.Background(), platform.OpenOptions{}, func(_ []platform.FileHandle, err error) {
			failOpenErr = err
		})
		p2.Post(func() {
			p2.SaveFileHandle(context.Background(), platform.SaveOptions{}, func(_ platform.FileHandle, err error) {
				failSaveErr = err
			})
			p2.Post(p2.Quit)
		})
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(failOpenErr, platform.ErrUnavailable) || !errors.Is(failSaveErr, platform.ErrUnavailable) {
		t.Fatalf("unstarted dialog errs: open=%v save=%v", failOpenErr, failSaveErr)
	}
	foundAbort777 := false
	for _, id := range mh2.fileAborts {
		if id == 777 {
			foundAbort777 = true
		}
	}
	if !foundAbort777 {
		t.Fatalf("malformed saveName result did not emit fileWriteAbort(777): %v", mh2.fileAborts)
	}
	var gotRel1, gotRel88 bool
	for _, id := range mh2.fileReleases {
		switch id {
		case 1:
			gotRel1 = true
		case 88:
			gotRel88 = true
		}
	}
	if !gotRel1 || !gotRel88 {
		t.Fatalf("partially malformed open list did not release IDs 1 and 88: %v", mh2.fileReleases)
	}
}

type axTestHandler struct {
	recordingHandler
	pubChanges int
	actions    []string
	values     []string
	allowText  bool
}

func (h *axTestHandler) AccessibilityPublicationChanged() { h.pubChanges++ }
func (h *axTestHandler) AXAction(id, action string)       { h.actions = append(h.actions, id+":"+action) }
func (h *axTestHandler) AXSetValue(id, value string)      { h.values = append(h.values, id+"="+value) }
func (h *axTestHandler) AXTextTarget(id string) bool      { return h.allowText && id == "tf" }

func TestWindowAXLifecycleAndAnnounce(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240,
		"focused": true, "docVisible": true,
	})
	defer mh.release()
	p := newWithHost(mh.obj)
	h := &axTestHandler{allowText: true}

	var w platform.Window
	var annResBefore, annResEmpty, annResAfter, annResClip platform.AnnounceResult
	if err := p.Run(func() {
		var err error
		w, err = p.NewWindow(platform.WindowOptions{Title: "AX"}, h)
		if err != nil {
			t.Fatal(err)
		}
		ann := w.(platform.Announcer)
		if w.PublishesAccessibility() {
			t.Fatal("must be inactive initially")
		}
		annResBefore = ann.Announce("hi", false)

		// Activate via wire MsgAXActivate(1).
		mh.sendBytes(EncodeAXActivate(true))
		p.Post(func() {
			if !w.PublishesAccessibility() || h.pubChanges != 1 {
				t.Fatalf("PublishesAccessibility=%t pubChanges=%d", w.PublishesAccessibility(), h.pubChanges)
			}
			// Re-activating must not re-fire AccessibilityPublicationChanged.
			mh.sendBytes(EncodeAXActivate(true))

			btn := &platform.AXNode{ID: "btn", Role: "button", Label: "Go", Actions: []string{"press"}}
			sl := &platform.AXNode{ID: "sl", Role: "slider", Value: "5", Min: new(0.0), Max: new(10.0), Actions: []string{"set_value"}}
			tf := &platform.AXNode{ID: "tf", Role: "textfield", Value: "old", Actions: []string{"set_value"}}
			root := &platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{btn, sl, tf}}
			w.SetAccessibility(root)

			annResEmpty = ann.Announce("", false)
			annResAfter = ann.Announce("Ready", true)
			annResClip = ann.Announce(strings.Repeat("你", MaxAXValueBytes), false)

			// Exercise inbound MsgAXAction and MsgAXSetValue.
			ww := w.(*Window)
			btnE := ww.ax.bySemanticID["btn"]
			slE := ww.ax.bySemanticID["sl"]
			tfE := ww.ax.bySemanticID["tf"]
			mh.sendBytes(EncodeAXAction(AXActionClick, btnE.id, btnE.actionEpoch))
			mh.sendBytes(EncodeAXSetValue(slE.id, slE.actionEpoch, "8"))
			mh.sendBytes(EncodeAXSetValue(tfE.id, tfE.actionEpoch, "new"))

			// Hide emits axClear and sets needsFullReset=true.
			p.Post(func() {
				w.Hide()
				// Activate restores fullReset=true patch.
				w.Activate()
				// Visibility(true) before LifecycleResume(true) must still force fullReset=true (no short-circuit).
				mh.sendBytes(EncodeVisibility(true))
				mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 1))
				p.Post(func() {
					w.Close()
					p.Quit()
				})
			})
		})
	}); err != nil {
		t.Fatal(err)
	}

	if annResBefore != platform.AnnounceNoListener || annResEmpty != platform.AnnounceNoListener ||
		annResAfter != platform.AnnounceDelivered || annResClip != platform.AnnounceDelivered {
		t.Fatalf("announce results = %d,%d,%d,%d", annResBefore, annResEmpty, annResAfter, annResClip)
	}
	if len(mh.axAnnounces) != 2 || !mh.axAnnounces[0].assertive || len(mh.axAnnounces[1].msg) > MaxAXValueBytes {
		t.Fatalf("axAnnounces = %+v", mh.axAnnounces)
	}
	if len(h.actions) != 1 || h.actions[0] != "btn:press" {
		t.Fatalf("AXAction = %v, want [btn:press]", h.actions)
	}
	if len(h.values) != 2 || h.values[0] != "sl=8" || h.values[1] != "tf=new" {
		t.Fatalf("AXSetValue = %v, want [sl=8 tf=new]", h.values)
	}
	if len(mh.axClears) < 2 {
		t.Fatalf("expected axClear on Hide and Close, got %v", mh.axClears)
	}
	// Last patch after LifecycleResume(true) must carry fullReset=true.
	if len(mh.axPatches) < 3 || !mh.axPatches[len(mh.axPatches)-1].Get("fullReset").Bool() {
		t.Fatalf("expected final patch after LifecycleResume(true) to be fullReset=true (patches=%d)", len(mh.axPatches))
	}

	// Cover hidden SetAccessibility(root/nil), handleAXActivate(false), and Announce 0-alloc when inactive.
	mh2 := newMockHost(map[string]any{
		"width": 200, "height": 200, "scale": 1, "physWidth": 200, "physHeight": 200,
		"focused": true, "docVisible": true,
	})
	defer mh2.release()
	p2 := newWithHost(mh2.obj)
	h2 := &axTestHandler{allowText: true}
	var allocs float64
	if err := p2.Run(func() {
		w2, err := p2.NewWindow(platform.WindowOptions{Hidden: true}, h2)
		if err != nil {
			t.Fatal(err)
		}
		ann2 := w2.(platform.Announcer)
		allocs = testing.AllocsPerRun(50, func() {
			if ann2.Announce("msg", false) != platform.AnnounceNoListener {
				t.Fatal("expected AnnounceNoListener")
			}
		})
		mh2.sendBytes(EncodeAXActivate(true))
		p2.Post(func() {
			w2.SetAccessibility(&platform.AXNode{ID: "r2", Role: "window"})
			w2.SetAccessibility(nil)
			w2.Activate()
			mh2.sendBytes(EncodeAXActivate(false))
			p2.Post(func() {
				if w2.PublishesAccessibility() {
					t.Fatal("expected inactive after MsgAXActivate(0)")
				}
				p2.Quit()
			})
		})
	}); err != nil {
		t.Fatal(err)
	}
	if allocs != 0 {
		t.Fatalf("inactive Announce allocs = %v, want 0", allocs)
	}
	if len(mh2.axClears) < 2 {
		t.Fatalf("expected pendingClear + deactivate axClear, got %v", mh2.axClears)
	}

	// P1-1: MsgAXActivate(false) -> MsgAXActivate(true) must keep monotonic patchSeq (strictly increasing).
	mh3 := newMockHost(map[string]any{
		"width": 200, "height": 200, "scale": 1, "physWidth": 200, "physHeight": 200,
		"focused": true, "docVisible": true,
	})
	defer mh3.release()
	p3 := newWithHost(mh3.obj)
	h3 := &axTestHandler{allowText: true}
	var seqBefore, seqAfter uint64
	if err := p3.Run(func() {
		w3, err := p3.NewWindow(platform.WindowOptions{}, h3)
		if err != nil {
			t.Fatal(err)
		}
		mh3.sendBytes(EncodeAXActivate(true))
		p3.Post(func() {
			w3.SetAccessibility(&platform.AXNode{ID: "k1", Role: "window"})
			ann3 := w3.(platform.Announcer)
			if ann3.Announce(strings.Repeat("😀", MaxAXValueBytes/2), false) != platform.AnnounceDelivered {
				t.Fatal("expected AnnounceDelivered")
			}
			seqBefore = w3.(*Window).ax.patchSeq
			mh3.sendBytes(EncodeAXActivate(false))
			mh3.sendBytes(EncodeAXActivate(true))
			p3.Post(func() {
				w3.SetAccessibility(&platform.AXNode{ID: "k2", Role: "window"})
				seqAfter = w3.(*Window).ax.patchSeq
				p3.Quit()
			})
		})
	}); err != nil {
		t.Fatal(err)
	}
	if seqAfter <= seqBefore {
		t.Fatalf("patchSeq regressed across deactivate/reactivate: %d -> %d", seqBefore, seqAfter)
	}
	if len(mh3.axAnnounces) != 1 || !utf8.ValidString(mh3.axAnnounces[0].msg) || len(mh3.axAnnounces[0].msg) > MaxAXValueBytes {
		t.Fatalf("announced UTF-8 invalid or oversized: %d bytes", len(mh3.axAnnounces[0].msg))
	}
}

type axD4640Handler struct {
	recordingHandler
	focusedField string
	markStart    int
	values       []string
	focusCalls   int
	onFocusCheck func(id string)
}

func (h *axD4640Handler) TextInputFocused(id string) bool {
	h.focusCalls++
	if h.onFocusCheck != nil {
		h.onFocusCheck(id)
	}
	return id == h.focusedField
}
func (h *axD4640Handler) TextState() (platform.TextState, bool) {
	return platform.TextState{MarkStart: h.markStart}, true
}
func (h *axD4640Handler) AXSetValue(id, value string) { h.values = append(h.values, id+"="+value) }

func TestWindowTextBridgeAXLinkLightweightPatchAndTerminalClear(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240,
		"focused": true, "docVisible": true,
	})
	defer mh.release()
	p := newWithHost(mh.obj)
	h := &axD4640Handler{focusedField: "tf1", markStart: -1}

	var idBefore, idAfter uint32
	var lightPatch js.Value
	if err := p.Run(func() {
		w, err := p.NewWindow(platform.WindowOptions{Title: "Link"}, h)
		if err != nil {
			t.Fatal(err)
		}
		ww := w.(*Window)
		mh.sendBytes(EncodeAXActivate(true))
		p.Post(func() {
			tf1 := &platform.AXNode{ID: "tf1", Role: "textfield", Value: "v1", Focused: true, Actions: []string{"set_value"}}
			tf2 := &platform.AXNode{ID: "tf2", Role: "textfield", Value: "v2", Actions: []string{"set_value"}}
			semDis := &platform.AXNode{ID: "sem-dis", Role: "textfield", Disabled: true, Actions: []string{"focus"}}
			ro := &platform.AXNode{ID: "ro", Role: "textfield", ReadOnly: true, Value: "ro"}
			dlg := &platform.AXNode{ID: "dlg", Role: "dialog", Modal: true, Children: []*platform.AXNode{tf2, semDis, ro}}
			root := &platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{tf1, dlg}}
			w.SetAccessibility(root)

			// 7-gate resolveTextBridgeNodeID checks.
			ww.text.setDeclared(&platform.TextInput{Session: 1, ID: "tf1", X: 1, Y: 2, W: 80, H: 24})
			ww.text.mode = textModeIME
			if got := ww.resolveTextBridgeNodeID(textModeIME); got != 0 {
				t.Fatalf("modal-blocked tf1 should resolve to 0, got %d", got)
			}
			ww.text.fieldID = "missing"
			if got := ww.resolveTextBridgeNodeID(textModeIME); got != 0 {
				t.Fatalf("missing field should resolve to 0, got %d", got)
			}
			ww.text.fieldID = "tf2"
			if got := ww.resolveTextBridgeNodeID(textModeSecure); got != 0 {
				t.Fatalf("secure mode should resolve to 0, got %d", got)
			}
			// Writability is owned by the Core session, so a live IME session links any
			// non-secure text field and mirrors its aria-disabled/aria-readonly state.
			for _, id := range []string{"sem-dis", "ro"} {
				ww.text.fieldID = id
				if got := ww.resolveTextBridgeNodeID(textModeOff); got != 0 {
					t.Fatalf("%s without a text session should resolve to 0, got %d", id, got)
				}
				if got := ww.resolveTextBridgeNodeID(textModeIME); got == 0 || got != ww.ax.bySemanticID[id].id {
					t.Fatalf("%s with an IME session resolved to %d, want %d", id, got, ww.ax.bySemanticID[id].id)
				}
			}
			ww.text.fieldID = "tf2"
			if idBefore = ww.resolveTextBridgeNodeID(textModeIME); idBefore == 0 {
				t.Fatal("modal-allowed tf2 should resolve to nonzero nodeID")
			}
			ww.ax.bySemanticID["tf2"].gen--
			if got := ww.resolveTextBridgeNodeID(textModeIME); got != 0 {
				t.Fatalf("stale gen entry should resolve to 0, got %d", got)
			}
			ww.ax.bySemanticID["tf2"].gen++
			ww.ax.needsFullReset = true
			if got := ww.resolveTextBridgeNodeID(textModeIME); got != 0 {
				t.Fatalf("needsFullReset should resolve to 0, got %d", got)
			}
			ww.ax.needsFullReset = false

			// Lightweight patch when sync emits send=false but wantID changed: preserves focusNodeID and modalNodeID.
			ww.flushAX(false)
			idAfter = idBefore
			lightPatch = mh.axPatches[len(mh.axPatches)-1]

			// D4640: no AXTextTargetHandler needed; unfocused tf2 allowed while tf1 is composing in app TextState.
			h.markStart = 0
			tf2E := ww.ax.bySemanticID["tf2"]
			mh.sendBytes(EncodeAXSetValue(tf2E.id, tf2E.actionEpoch, "updated"))

			p.Post(func() {
				// Set focusedField to tf2 while composing -> rejected by target-scoped guard.
				h.focusedField = "tf2"
				mh.sendBytes(EncodeAXSetValue(tf2E.id, tf2E.actionEpoch, "blocked"))

				p.Post(func() {
					// Emit non-terminal clear near exhaustion upgrades to terminal and clears tree.
					ww.ax.patchSeq = maxSafeJSInt - 1
					ww.emitAXClear()
					if ww.ax.active || len(ww.ax.byID) != 0 {
						t.Fatal("exhausted emitAXClear must clearTree and deactivate before terminal emit")
					}
					// Duplicate terminal emit is idempotent skip.
					clearsBefore := len(mh.axClears)
					ww.emitAXClearTerminal()
					if len(mh.axClears) != clearsBefore {
						t.Fatal("duplicate emitAXClearTerminal must be skipped")
					}
					w.Close()
					p.Quit()
				})
			})
		})
	}); err != nil {
		t.Fatal(err)
	}
	if lightPatch.Get("textBridgeNodeID").Int() != int(idAfter) ||
		lightPatch.Get("focusNodeID").Int() == 0 ||
		lightPatch.Get("modalNodeID").Int() == 0 ||
		len(mh.axPatches) < 2 {
		t.Fatalf("lightweight patch lost focus/modal/link: nodeID=%d focus=%d modal=%d",
			lightPatch.Get("textBridgeNodeID").Int(), lightPatch.Get("focusNodeID").Int(), lightPatch.Get("modalNodeID").Int())
	}
	if len(h.values) != 1 || h.values[0] != "tf2=updated" {
		t.Fatalf("D4640 AXSetValue = %v, want [tf2=updated]", h.values)
	}
	if len(mh.axClears) == 0 || mh.axClears[len(mh.axClears)-1] != maxSafeJSInt || mh.axClearLinks[len(mh.axClearLinks)-1] != maxSafeJSInt {
		t.Fatalf("terminal axClear missing maxSafeJSInt pair: clears=%v links=%v", mh.axClears, mh.axClearLinks)
	}

	// reconcileTextInput linkOverflow path: clears AX terminally before sending setTextInput(0, maxSafeJSInt).
	mh2 := newMockHost(map[string]any{
		"width": 200, "height": 200, "scale": 1, "physWidth": 200, "physHeight": 200,
		"focused": true, "docVisible": true,
	})
	defer mh2.release()
	p2 := newWithHost(mh2.obj)
	if err := p2.Run(func() {
		w2, err := p2.NewWindow(platform.WindowOptions{Title: "LinkOv"}, &axD4640Handler{})
		if err != nil {
			t.Fatal(err)
		}
		ww2 := w2.(*Window)
		mh2.sendBytes(EncodeAXActivate(true))
		p2.Post(func() {
			w2.SetAccessibility(&platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{{ID: "tf", Role: "textfield", Actions: []string{"set_value"}}}})
			ww2.ax.textBridgeLinkSeq = maxSafeJSInt - 1
			ww2.ax.lastSentTextLinkNodeID = 999
			w2.SetTextInput(&platform.TextInput{Session: 1, ID: "tf", X: 1, Y: 1, W: 50, H: 20})
			if ww2.ax.active {
				t.Fatal("linkOverflow must deactivate AX")
			}
			w2.Close()
			p2.Quit()
		})
	}); err != nil {
		t.Fatal(err)
	}
	if len(mh2.axClears) == 0 || mh2.axClears[0] != maxSafeJSInt || mh2.axClearLinks[0] != maxSafeJSInt {
		t.Fatalf("linkOverflow did not emit terminal axClear: %v / %v", mh2.axClears, mh2.axClearLinks)
	}
	lastTI := mh2.textInputs[len(mh2.textInputs)-1]
	if lastTI["textBridgeNodeID"].(uint32) != 0 || lastTI["textBridgeLinkSeq"].(uint64) != maxSafeJSInt {
		t.Fatalf("linkOverflow setTextInput mismatch: %+v", lastTI)
	}

	// Cover all three flushAX terminal overflow upgrades + handleAXSetValue in active IME mode.
	for _, scenario := range []string{"sync_overflow", "light_overflow", "normal_link_overflow"} {
		mh3 := newMockHost(map[string]any{
			"width": 200, "height": 200, "scale": 1, "physWidth": 200, "physHeight": 200,
			"focused": true, "docVisible": true,
		})
		p3 := newWithHost(mh3.obj)
		h3 := &axD4640Handler{focusedField: "tf", markStart: -1}
		if err := p3.Run(func() {
			w3, err := p3.NewWindow(platform.WindowOptions{Title: scenario}, h3)
			if err != nil {
				t.Fatal(err)
			}
			ww3 := w3.(*Window)
			mh3.sendBytes(EncodeAXActivate(true))
			p3.Post(func() {
				root := &platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{{ID: "tf", Role: "textfield", Actions: []string{"set_value"}}}}
				w3.SetAccessibility(root)
				ww3.text.setDeclared(&platform.TextInput{Session: 1, ID: "tf", X: 1, Y: 1, W: 50, H: 20})
				ww3.text.mode = textModeIME
				ww3.text.composing = true
				tfE := ww3.ax.bySemanticID["tf"]
				mh3.sendBytes(EncodeAXSetValue(tfE.id, tfE.actionEpoch, "blocked-ime"))
				switch scenario {
				case "sync_overflow":
					ww3.ax.patchSeq = maxSafeJSInt - 1
					ww3.flushAX(true)
				case "light_overflow":
					ww3.ax.lastSentTextLinkNodeID = 999
					ww3.ax.patchSeq = maxSafeJSInt - 1
					ww3.flushAX(false)
				case "normal_link_overflow":
					ww3.ax.lastSentTextLinkNodeID = 999
					ww3.ax.textBridgeLinkSeq = maxSafeJSInt - 1
					ww3.flushAX(true)
				}
				if ww3.ax.active {
					t.Fatalf("%s did not deactivate AX", scenario)
				}
				w3.Close()
				p3.Quit()
			})
		}); err != nil {
			t.Fatal(err)
		}
		if len(mh3.axClears) == 0 || mh3.axClears[0] != maxSafeJSInt || mh3.axClearLinks[0] != maxSafeJSInt {
			t.Fatalf("%s missing terminal clear: %v / %v", scenario, mh3.axClears, mh3.axClearLinks)
		}
		if len(h3.values) != 0 {
			t.Fatalf("%s allowed composing AXSetValue: %v", scenario, h3.values)
		}
		mh3.release()
	}

	// R1 P1-3 & P1-4: spinbutton composing guard + single TextInputFocused call + reentrant Hide/Secure-or-Modal TOCTOU.
	for _, scenario := range []string{"spin_composing", "reentrant_hide", "reentrant_secure", "reentrant_modal"} {
		mh4 := newMockHost(map[string]any{
			"width": 200, "height": 200, "scale": 1, "physWidth": 200, "physHeight": 200,
			"focused": true, "docVisible": true,
		})
		p4 := newWithHost(mh4.obj)
		h4 := &axD4640Handler{focusedField: "none", markStart: -1}
		if err := p4.Run(func() {
			w4, err := p4.NewWindow(platform.WindowOptions{Title: scenario}, h4)
			if err != nil {
				t.Fatal(err)
			}
			ww4 := w4.(*Window)
			mh4.sendBytes(EncodeAXActivate(true))
			p4.Post(func() {
				sp := &platform.AXNode{ID: "sp", Role: "spinbutton", Value: "1", Min: new(0.0), Max: new(10.0), Actions: []string{"set_value"}}
				tf := &platform.AXNode{ID: "tf", Role: "textfield", Value: "a", Actions: []string{"set_value"}}
				w4.SetAccessibility(&platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{tf, sp}})
				targetID := "tf"
				switch scenario {
				case "spin_composing":
					targetID = "sp"
					h4.focusedField = "sp"
					h4.markStart = 0
				case "reentrant_hide":
					h4.onFocusCheck = func(string) { w4.Hide() }
				case "reentrant_secure":
					h4.onFocusCheck = func(string) {
						sec := &platform.AXNode{ID: "tf", Role: "textfield", Secure: true, Actions: []string{"set_value"}}
						w4.SetAccessibility(&platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{sec, sp}})
					}
				case "reentrant_modal":
					h4.onFocusCheck = func(string) {
						dlg := &platform.AXNode{ID: "dlg", Role: "dialog", Modal: true}
						w4.SetAccessibility(&platform.AXNode{ID: "r", Role: "window", Children: []*platform.AXNode{tf, sp, dlg}})
					}
				}
				te := ww4.ax.bySemanticID[targetID]
				mh4.sendBytes(EncodeAXSetValue(te.id, te.actionEpoch, "5"))
				p4.Post(func() {
					w4.Close()
					p4.Quit()
				})
			})
		}); err != nil {
			t.Fatal(err)
		}
		if h4.focusCalls != 1 {
			t.Fatalf("%s TextInputFocused calls = %d, want 1", scenario, h4.focusCalls)
		}
		if len(h4.values) != 0 {
			t.Fatalf("%s allowed AXSetValue after guard/reentry: %v", scenario, h4.values)
		}
		mh4.release()
	}
}

func TestWebFileDialogDoneOnce(t *testing.T) {
	mh := newMockHost(map[string]any{
		"width": 200, "height": 200, "scale": 1, "physWidth": 200, "physHeight": 200,
		"focused": true, "docVisible": true,
	})
	defer mh.release()
	scheduleReply := func(payload map[string]any) {
		jsVal := js.ValueOf(payload)
		var cb js.Func
		cb = js.FuncOf(func(_ js.Value, _ []js.Value) any {
			defer cb.Release()
			mh.onFile.Invoke(jsVal)
			return nil
		})
		js.Global().Get("Promise").Call("resolve").Call("then", cb)
	}
	var savedBytes []byte
	mh.onFileWOpen = func(opID, reqID uint64) {
		code := FileErrNone
		if slices.Contains(mh.fileAborts, reqID) {
			code = FileErrAborted
		}
		scheduleReply(map[string]any{"type": "fileWriteOpenResult", "opID": float64(opID), "errCode": float64(code)})
	}
	mh.onFileWChunk = func(opID, reqID uint64, data []byte) {
		code := FileErrNone
		if slices.Contains(mh.fileAborts, reqID) {
			code = FileErrAborted
		} else {
			savedBytes = append(savedBytes, data...)
		}
		scheduleReply(map[string]any{"type": "fileWriteChunkResult", "opID": float64(opID), "errCode": float64(code)})
	}
	mh.onFileWClose = func(opID, reqID uint64) {
		code := FileErrNone
		if slices.Contains(mh.fileAborts, reqID) {
			code = FileErrAborted
		}
		scheduleReply(map[string]any{"type": "fileWriteCommitResult", "opID": float64(opID), "errCode": float64(code)})
	}
	p := newWithHost(mh.obj)
	var openCalls, saveCalls int
	var savedHandle platform.FileHandle
	var writeErr error
	if err := p.Run(func() {
		p.Post(func() {
			p.OpenFileHandles(context.Background(), platform.OpenOptions{}, func(hs []platform.FileHandle, _ error) {
				openCalls++
				for _, fh := range hs {
					_ = fh.Close()
				}
				var saveMsg map[string]any
				p.SaveFileHandle(context.Background(), platform.SaveOptions{Name: "once.txt"}, func(fh platform.FileHandle, err error) {
					saveCalls++
					if err != nil || fh == nil {
						writeErr = err
						p.Quit()
						return
					}
					savedHandle = fh
					mh.onFile.Invoke(saveMsg)
					p.Post(func() {
						if len(mh.fileAborts) != 0 {
							writeErr = errors.New("unexpected fileWriteAbort after duplicate fileDialogResult")
							_ = savedHandle.Close()
							p.Quit()
							return
						}
						writer, err := savedHandle.OpenWrite()
						if err == nil {
							_, err = writer.Write([]byte("saved-once"))
						}
						if err == nil {
							err = writer.Close()
						}
						if closeErr := savedHandle.Close(); err == nil {
							err = closeErr
						}
						writeErr = err
						p.Quit()
					})
				})
				saveReq := mh.fileSaves[len(mh.fileSaves)-1]
				saveMsg = map[string]any{
					"type":     "fileDialogResult",
					"reqID":    float64(saveReq),
					"kind":     "save",
					"errCode":  float64(FileErrNone),
					"saveName": "once.txt",
					"saveMIME": "text/plain",
				}
				mh.onFile.Invoke(saveMsg)
				mh.onFile.Invoke(saveMsg)
			})
			openReq := mh.fileOpens[len(mh.fileOpens)-1]
			openMsg := map[string]any{
				"type":    "fileDialogResult",
				"reqID":   float64(openReq),
				"kind":    "open",
				"errCode": float64(FileErrNone),
				"files":   []any{},
			}
			mh.onFile.Invoke(openMsg)
			mh.onFile.Invoke(openMsg)
		})
	}); err != nil {
		t.Fatal(err)
	}
	if openCalls != 1 || saveCalls != 1 {
		t.Fatalf("web file dialog doneOnce calls = (open=%d, save=%d), want (1, 1)", openCalls, saveCalls)
	}
	if len(mh.fileAborts) != 0 {
		t.Fatalf("duplicate save fileDialogResult emitted fileWriteAbort: %v", mh.fileAborts)
	}
	if writeErr != nil {
		t.Fatalf("write on first save handle after duplicate result failed: %v", writeErr)
	}
	if string(savedBytes) != "saved-once" {
		t.Fatalf("savedBytes = %q, want %q", string(savedBytes), "saved-once")
	}
}

func TestWindowBFCacheEarlyVisibilityRepush(t *testing.T) {
	t.Run("with_ax_and_ime", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240,
			"focused": true, "docVisible": true,
		})
		defer mh.release()

		var wireOrder []string
		prevPatch := mh.obj.Get("axApplyPatch")
		prevTI := mh.obj.Get("setTextInput")
		wrapPatch := js.FuncOf(func(_ js.Value, args []js.Value) any {
			if args[0].Get("fullReset").Bool() {
				wireOrder = append(wireOrder, "axApplyPatch:fullReset=true")
			} else {
				wireOrder = append(wireOrder, "axApplyPatch:fullReset=false")
			}
			return prevPatch.Invoke(args[0])
		})
		defer wrapPatch.Release()
		wrapTI := js.FuncOf(func(_ js.Value, args []js.Value) any {
			if args[0].Get("active").Bool() {
				wireOrder = append(wireOrder, "setTextInput:active=true")
			} else {
				wireOrder = append(wireOrder, "setTextInput:active=false")
			}
			return prevTI.Invoke(args[0])
		})
		defer wrapTI.Release()
		mh.obj.Set("axApplyPatch", wrapPatch)
		mh.obj.Set("setTextInput", wrapTI)

		p := newWithHost(mh.obj)
		h := &axTestHandler{allowText: true}
		var genBefore, genAfterSuspend, genAfterVis, genAfterResume, genAfterFocus uint64
		var nodeID uint32
		var linkBefore, linkAfterVis uint64
		var resumeWireOrder []string
		var resumeTI map[string]any
		var preeditsOnSuspend, preeditsAfterSuspend int

		if err := p.Run(func() {
			w, err := p.NewWindow(platform.WindowOptions{Title: "BFCache"}, h)
			if err != nil {
				t.Fatal(err)
			}
			ww := w.(*Window)
			mh.sendBytes(EncodeAXActivate(true))
			p.Post(func() {
				w.SetAccessibility(&platform.AXNode{
					ID:   "root",
					Role: "window",
					Children: []*platform.AXNode{
						{ID: "tf", Role: "textfield", Value: "hi", Focused: true, Actions: []string{"set_value"}},
					},
				})
				nodeID = ww.ax.bySemanticID["tf"].id
				w.SetTextInput(&platform.TextInput{Session: 1, ID: "tf", X: 10, Y: 20, W: 120, H: 28, CaretX: 14, CaretY: 22, CaretH: 18})
				genBefore = ww.text.sessionGen
				linkBefore = ww.ax.textBridgeLinkSeq
				ww.text.composing = true
				ww.text.preedit = "n"

				mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 0))
				p.Post(func() {
					genAfterSuspend = ww.text.sessionGen
					preeditsOnSuspend = len(h.preedits)
					mh.sendBytes(EncodeVisibility(true))
					p.Post(func() {
						genAfterVis = ww.text.sessionGen
						linkAfterVis = uint64(mh.axPatches[len(mh.axPatches)-1].Get("textBridgeLinkSeq").Float())
						orderBefore := len(wireOrder)
						mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 1))
						p.Post(func() {
							genAfterResume = ww.text.sessionGen
							resumeWireOrder = append([]string(nil), wireOrder[orderBefore:]...)
							resumeTI = mh.textInputs[len(mh.textInputs)-1]
							mh.sendBytes(EncodeFocus(true))
							p.Post(func() {
								genAfterFocus = ww.text.sessionGen
								preeditsAfterSuspend = len(h.preedits) - preeditsOnSuspend
								w.Close()
								p.Quit()
							})
						})
					})
				})
			})
		}); err != nil {
			t.Fatal(err)
		}

		if nodeID == 0 {
			t.Fatal("expected non-zero AX nodeID for tf")
		}
		if genAfterSuspend != genBefore+1 || genAfterVis != genBefore+2 || genAfterResume != genBefore+2 || genAfterFocus != genBefore+2 {
			t.Fatalf("sessionGen progression mismatch: before=%d suspend=%d vis=%d resume=%d focus=%d",
				genBefore, genAfterSuspend, genAfterVis, genAfterResume, genAfterFocus)
		}
		if len(resumeWireOrder) != 2 || resumeWireOrder[0] != "axApplyPatch:fullReset=true" || resumeWireOrder[1] != "setTextInput:active=true" {
			t.Fatalf("resume wire order = %v, want [axApplyPatch:fullReset=true setTextInput:active=true]", resumeWireOrder)
		}
		if !resumeTI["active"].(bool) ||
			resumeTI["sessionGen"].(uint64) != genBefore+2 ||
			resumeTI["textBridgeNodeID"].(uint32) != nodeID ||
			resumeTI["textBridgeLinkSeq"].(uint64) != linkAfterVis ||
			linkAfterVis <= linkBefore {
			t.Fatalf("repushed setTextInput mismatch: %+v (want nodeID=%d linkSeq=%d > %d)", resumeTI, nodeID, linkAfterVis, linkBefore)
		}
		if preeditsOnSuspend != 1 || preeditsAfterSuspend != 0 {
			t.Fatalf("preedit clears mismatch: onSuspend=%d afterSuspend=%d (want 1, 0)", preeditsOnSuspend, preeditsAfterSuspend)
		}
	})

	t.Run("without_ax_still_repush_ime", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240,
			"focused": true, "docVisible": true,
		})
		defer mh.release()
		p := newWithHost(mh.obj)
		h := &recordingHandler{}
		var genBefore uint64
		var resumeTI map[string]any
		var tiCountBeforeResume, tiCountAfterResume int

		if err := p.Run(func() {
			w, err := p.NewWindow(platform.WindowOptions{Title: "BFCacheNoAX"}, h)
			if err != nil {
				t.Fatal(err)
			}
			ww := w.(*Window)
			w.SetTextInput(&platform.TextInput{Session: 1, ID: "tf", X: 4, Y: 6, W: 80, H: 20})
			genBefore = ww.text.sessionGen
			mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 0))
			mh.sendBytes(EncodeVisibility(true))
			p.Post(func() {
				tiCountBeforeResume = len(mh.textInputs)
				mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 1))
				p.Post(func() {
					tiCountAfterResume = len(mh.textInputs)
					resumeTI = mh.textInputs[len(mh.textInputs)-1]
					w.Close()
					p.Quit()
				})
			})
		}); err != nil {
			t.Fatal(err)
		}
		if len(mh.axPatches) != 0 || len(h.preedits) != 0 {
			t.Fatalf("unexpected axPatches=%d preedits=%d", len(mh.axPatches), len(h.preedits))
		}
		if tiCountAfterResume != tiCountBeforeResume+1 || !resumeTI["active"].(bool) || resumeTI["sessionGen"].(uint64) != genBefore+2 {
			t.Fatalf("expected single repush setTextInput(gen=%d), count %d->%d snap=%+v",
				genBefore+2, tiCountBeforeResume, tiCountAfterResume, resumeTI)
		}
	})

	t.Run("secure_and_off_no_repush", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			secure    bool
			unfocused bool
		}{
			{name: "off", secure: false},
			{name: "secure", secure: true},
			{name: "unfocused", unfocused: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mh := newMockHost(map[string]any{
					"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240,
					"focused": !tc.unfocused, "docVisible": true,
				})
				defer mh.release()
				p := newWithHost(mh.obj)
				if err := p.Run(func() {
					w, err := p.NewWindow(platform.WindowOptions{Title: tc.name}, &recordingHandler{})
					if err != nil {
						t.Fatal(err)
					}
					if tc.secure {
						w.SetTextInput(&platform.TextInput{ID: "pw", X: 1, Y: 2, W: 50, H: 20, Secure: true})
					} else if tc.unfocused {
						w.SetTextInput(&platform.TextInput{Session: 1, ID: "tf", X: 1, Y: 2, W: 50, H: 20})
					}
					mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 0))
					mh.sendBytes(EncodeVisibility(true))
					mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 1))
					p.Post(func() {
						w.Close()
						p.Quit()
					})
				}); err != nil {
					t.Fatal(err)
				}
				if len(mh.textInputs) != 0 {
					t.Fatalf("%s unexpectedly emitted setTextInput: %+v", tc.name, mh.textInputs)
				}
			})
		}
	})
}

func TestWebTextTransitionSyncReentrancy(t *testing.T) {
	t.Run("S0ToS1SyncReenterRestoresS0WithoutDedupBlindspot", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240,
			"focused": true, "docVisible": true,
		})
		defer mh.release()
		p := newWithHost(mh.obj)
		h := &recordingHandler{}
		if err := p.Run(func() {
			win, err := p.NewWindow(platform.WindowOptions{Title: "reenter-s0"}, h)
			if err != nil {
				t.Fatal(err)
			}
			w := win.(*Window)
			s0 := &platform.TextInput{Session: 10, X: 10, Y: 20, W: 100, H: 24, CaretX: 12, CaretY: 22, CaretH: 18}
			s1 := &platform.TextInput{Session: 10, X: 50, Y: 20, W: 100, H: 24, CaretX: 52, CaretY: 22, CaretH: 18}
			w.SetTextInput(s0)
			if len(mh.textInputs) != 1 || !w.text.lastSentValid || w.text.lastSentSnap.x != 10 {
				t.Fatalf("initial S0 state mismatch: sent=%d valid=%v snap=%+v", len(mh.textInputs), w.text.lastSentValid, w.text.lastSentSnap)
			}

			// Reenter S0 synchronously while host processes S1: lastSentValid=false
			// must prevent S0 from being deduplicated against the pre-S1 lastSentSnap.
			reentered := false
			mh.onSetTextInput = func(snap map[string]any) {
				if !reentered && snap["x"].(float32) == 50 {
					reentered = true
					w.SetTextInput(s0)
				}
			}
			w.SetTextInput(s1)
			mh.onSetTextInput = nil

			if !reentered || len(mh.textInputs) != 3 {
				t.Fatalf("reentrant S0 restore was dropped by dedup: reentered=%v snaps=%+v", reentered, mh.textInputs)
			}
			if mh.textInputs[1]["x"].(float32) != 50 || mh.textInputs[2]["x"].(float32) != 10 {
				t.Fatalf("unexpected wire order: %+v", mh.textInputs)
			}
			if !w.text.lastSentValid || w.text.lastSentSnap.x != 10 {
				t.Fatalf("outer S1 overwrote inner S0 lastSentSnap: valid=%v snap=%+v", w.text.lastSentValid, w.text.lastSentSnap)
			}
			// Subsequent identical S0 now deduplicates cleanly.
			w.SetTextInput(s0)
			if len(mh.textInputs) != 3 {
				t.Fatalf("post-reenter identical S0 was not deduplicated: len=%d", len(mh.textInputs))
			}

			p.Post(func() {
				w.Close()
				p.Quit()
			})
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("axClearSyncReenterRestoresActiveAbortsStaleDeactivate", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240,
			"focused": true, "docVisible": true,
		})
		defer mh.release()
		p := newWithHost(mh.obj)
		h := &recordingHandler{}
		if err := p.Run(func() {
			win, err := p.NewWindow(platform.WindowOptions{Title: "reenter-axclear"}, h)
			if err != nil {
				t.Fatal(err)
			}
			w := win.(*Window)
			p.applyControlMessage(ControlMessage{Type: MsgAXActivate, AXActive: true})
			w.SetAccessibility(&platform.AXNode{
				ID: "root", Role: "window",
				Children: []*platform.AXNode{{ID: "ed", Role: "textfield", Focused: true, Actions: []string{"set_value"}, X: 10, Y: 20, W: 100, H: 24}},
			})
			w.SetTextInput(&platform.TextInput{Session: 20, ID: "ed", X: 10, Y: 20, W: 100, H: 24})
			gen1 := w.text.sessionGen
			p.applyControlMessage(ControlMessage{Type: MsgTextPreedit, TextSessionGen: gen1, TextCaretU16: 1, TextData: "拼"})
			if !w.text.composing {
				t.Fatal("expected composing=true before blur")
			}

			// Force textBridgeLinkSeq overflow so deactivating (wantID=0 != lastSentTextLinkNodeID) invokes axClear first.
			w.ax.textBridgeLinkSeq = maxSafeJSInt - 1
			preBefore := len(h.preedits)
			reentered := false
			mh.onAXClear = func(seq, link uint64) {
				if !reentered {
					reentered = true
					// Synchronously restore focus and activate a new IME session during axClear.
					p.latestGeom.focused = true
					w.SetTextInput(&platform.TextInput{Session: 21, ID: "ed2", X: 15, Y: 25, W: 120, H: 28})
				}
			}
			// Simulate blur deactivation with emitPreeditClear=true.
			p.latestGeom.focused = false
			w.reconcileTextInput(true, false, w.text.session)
			mh.onAXClear = nil

			if !reentered {
				t.Fatal("axClear hook did not fire on linkOverflow")
			}
			last := mh.textInputs[len(mh.textInputs)-1]
			if !last["active"].(bool) || last["x"].(float32) != 15 {
				t.Fatalf("stale outer deactivate overwrote reentered active session: snaps=%+v", mh.textInputs)
			}
			if w.text.mode != textModeIME || w.text.session != 21 || !w.text.lastSentValid || !w.text.lastSentSnap.active {
				t.Fatalf("final state mismatch: mode=%d sess=%d valid=%v snap=%+v",
					w.text.mode, w.text.session, w.text.lastSentValid, w.text.lastSentSnap)
			}
			if len(h.preedits) != preBefore {
				t.Fatalf("stale outer deactivate leaked empty PreeditEvent: %+v", h.preedits[preBefore:])
			}

			p.Post(func() {
				w.Close()
				p.Quit()
			})
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPlatformDisplayManagerAndWindowDisplay(t *testing.T) {
	// Nil safety for Platform and Window display helpers.
	var nilPlat *Platform
	if ds := nilPlat.Displays(); len(ds) != 1 || ds[0].ID != webDisplayID || ds[0].Scale != 1 {
		t.Fatalf("(*Platform)(nil).Displays() = %+v", ds)
	}
	nilPlat.WatchDisplays(func() {})
	var nilWin *Window
	if id := nilWin.DisplayID(); id != "" {
		t.Fatalf("(*Window)(nil).DisplayID() = %q, want empty", id)
	}

	initDisplayBytes := EncodeDisplay(true, platform.ColorGamutDisplayP3, 2560, 1440)
	displayU8 := js.Global().Get("Uint8Array").New(len(initDisplayBytes))
	js.CopyBytesToJS(displayU8, initDisplayBytes)

	mh := newMockHost(map[string]any{
		"width":         800,
		"height":        600,
		"scale":         2,
		"physWidth":     1600,
		"physHeight":    1200,
		"focused":       true,
		"docVisible":    true,
		"displayPacket": displayU8,
	})
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &recordingHandler{}
	watchCalls := 0
	var liveDisplayID, closedDisplayID string

	if err := p.Run(func() {
		w, err := p.NewWindow(platform.WindowOptions{}, h)
		if err != nil {
			t.Fatal(err)
		}
		wd, ok := w.(platform.WindowDisplay)
		if !ok {
			t.Fatal("Window does not implement platform.WindowDisplay")
		}
		liveDisplayID = wd.DisplayID()

		dm, ok := platform.Platform(p).(platform.DisplayManager)
		if !ok {
			t.Fatal("Platform does not implement platform.DisplayManager")
		}
		ds := dm.Displays()
		wantBounds := platform.Rect{W: 2560, H: 1440}
		if len(ds) != 1 || ds[0].ID != webDisplayID || ds[0].Name != webDisplayName ||
			!ds[0].Primary || ds[0].HasBounds || ds[0].HasWorkArea ||
			ds[0].Bounds != wantBounds || ds[0].WorkArea != wantBounds ||
			ds[0].Scale != 2 || !ds[0].HDR || ds[0].ColorGamut != platform.ColorGamutDisplayP3 ||
			ds[0].HDRHeadroom != 1.0 || ds[0].SDRWhiteNits != 0 {
			t.Fatalf("initial Displays() = %+v", ds)
		}

		dm.WatchDisplays(func() { watchCalls++ })

		// Identical MsgDisplay must not notify.
		p.handleInboundBatch(EncodeDisplay(true, platform.ColorGamutDisplayP3, 2560, 1440))
		if watchCalls != 0 {
			t.Fatalf("duplicate MsgDisplay notified: %d", watchCalls)
		}

		// Changed MsgDisplay updates snapshot and notifies once.
		p.handleInboundBatch(EncodeDisplay(false, platform.ColorGamutRec2020, 3840, 2160))
		if watchCalls != 1 {
			t.Fatalf("changed MsgDisplay watchCalls = %d, want 1", watchCalls)
		}
		ds = dm.Displays()
		if ds[0].HDR || ds[0].ColorGamut != platform.ColorGamutRec2020 ||
			ds[0].Bounds.W != 3840 || ds[0].Bounds.H != 2160 {
			t.Fatalf("updated Displays() = %+v", ds)
		}

		// Pure width/height resize (same scale) must NOT trigger WatchDisplays.
		resizesBefore := len(h.resizes)
		p.handleInboundBatch(EncodeResize(900, 700, 2, 1800, 1400))
		if len(h.resizes) != resizesBefore+1 {
			t.Fatalf("pure resize did not invoke Handler.Resized")
		}
		if watchCalls != 1 {
			t.Fatalf("pure width/height resize spuriously triggered WatchDisplays: %d", watchCalls)
		}

		// Scale change resize triggers both Handler.Resized and WatchDisplays once.
		p.handleInboundBatch(EncodeResize(900, 700, 1.5, 1350, 1050))
		if watchCalls != 2 {
			t.Fatalf("scale change watchCalls = %d, want 2", watchCalls)
		}
		if gotScale := dm.Displays()[0].Scale; gotScale != 1.5 {
			t.Fatalf("Displays()[0].Scale = %v, want 1.5", gotScale)
		}

		// WatchDisplays(nil) stops further notifications.
		dm.WatchDisplays(nil)
		p.handleInboundBatch(EncodeDisplay(true, platform.ColorGamutSRGB, 1920, 1080))
		p.handleInboundBatch(EncodeResize(900, 700, 3, 2700, 2100))
		if watchCalls != 2 {
			t.Fatalf("WatchDisplays(nil) still notified: %d", watchCalls)
		}

		// Re-install watcher so teardown verifies clearWatcher().
		dm.WatchDisplays(func() { watchCalls++ })
		w.Close()
		closedDisplayID = wd.DisplayID()
		p.Quit()
	}); err != nil {
		t.Fatal(err)
	}

	if liveDisplayID != webDisplayID {
		t.Fatalf("live DisplayID = %q, want %q", liveDisplayID, webDisplayID)
	}
	if closedDisplayID != "" {
		t.Fatalf("closed DisplayID = %q, want empty", closedDisplayID)
	}
	if p.display.displayWatch != nil {
		t.Fatal("teardown did not clear displayWatch")
	}

	// Verify minimalTeardownOnFatal also clears displayWatch.
	pFatal := newWithHost(js.Undefined())
	pFatal.WatchDisplays(func() {})
	pFatal.minimalTeardownOnFatal()
	if pFatal.display.displayWatch != nil {
		t.Fatal("minimalTeardownOnFatal did not clear displayWatch")
	}
}

func TestWebOutboundBarrierLifecycleAndBFCacheOrthogonality(t *testing.T) {
	t.Run("nil-receiver-and-interface-contract", func(t *testing.T) {
		var nilPlat *Platform
		var called int
		cb := func(error) { called++ }
		nilPlat.Quit()
		nilPlat.ShowFatalMessage("t", "m")
		nilPlat.OpenURL(context.Background(), "https://example.com", nil, cb)
		nilPlat.OpenFile(context.Background(), "/tmp/a", nil, cb)
		nilPlat.RevealFile(context.Background(), "/tmp/a", nil, cb)
		nilPlat.TrashFile(context.Background(), "/tmp/a", nil, cb)
		if called != 0 {
			t.Fatalf("nil Platform invoked outbound callback %d times", called)
		}

		p := newWithHost(js.Undefined())
		if _, ok := platform.Platform(p).(platform.Launcher); !ok {
			t.Fatal("Platform does not implement platform.Launcher")
		}
		if _, ok := platform.Platform(p).(platform.ShellFiles); !ok {
			t.Fatal("Platform does not implement platform.ShellFiles")
		}
	})

	t.Run("open-canceled-done-nil-and-bfcache-suspend-resume", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 320, "height": 240, "scale": 1, "physWidth": 320, "physHeight": 240,
			"focused": true, "docVisible": true,
		})
		defer mh.release()
		mh.openURLAutoOK = true

		p := newWithHost(mh.obj)
		h := &recordingHandler{}
		var openErrs, cancelErrs, suspendErrs, resumeErrs [4]error
		var inflightSuspendErr error
		var openSyncCalls int

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := p.Run(func() {
			w, err := p.NewWindow(platform.WindowOptions{Title: "outbound"}, h)
			if err != nil {
				t.Fatal(err)
			}

			// done == nil must not enqueue any pending handle in OutboundBarrier.
			p.OpenURL(context.Background(), "https://example.com/nil", w, nil)
			p.OpenFile(context.Background(), "/tmp/nil", w, nil)
			p.RevealFile(context.Background(), "/tmp/nil", w, nil)
			p.TrashFile(context.Background(), "/tmp/nil", w, nil)
			if p.outbound.PendingCount() != 0 {
				t.Fatalf("done==nil entered pending: %d", p.outbound.PendingCount())
			}

			// Open phase: OpenURL succeeds via host bridge; shell/file calls stay ErrUnsupported;
			// already-canceled ctx yields ErrCanceled asynchronously for all four.
			p.OpenURL(context.Background(), "https://example.com/a", w, func(err error) { openSyncCalls++; openErrs[0] = err })
			p.OpenFile(context.Background(), "/tmp/a", w, func(err error) { openSyncCalls++; openErrs[1] = err })
			p.RevealFile(context.Background(), "/tmp/a", w, func(err error) { openSyncCalls++; openErrs[2] = err })
			p.TrashFile(context.Background(), "/tmp/a", w, func(err error) { openSyncCalls++; openErrs[3] = err })
			if openSyncCalls != 0 {
				t.Fatalf("outbound callbacks ran synchronously: %d", openSyncCalls)
			}

			p.OpenURL(canceledCtx, "https://example.com/c", w, func(err error) { cancelErrs[0] = err })
			p.OpenFile(canceledCtx, "/tmp/c", w, func(err error) { cancelErrs[1] = err })
			p.RevealFile(canceledCtx, "/tmp/c", w, func(err error) { cancelErrs[2] = err })
			p.TrashFile(canceledCtx, "/tmp/c", w, func(err error) { cancelErrs[3] = err })

			// BFCache suspend must NOT advance outbound phase or quitRequested; it only
			// cancels in-flight and suspended OpenURL calls while resume restores availability.
			p.Post(func() {
				mh.openURLAutoOK = false
				p.OpenURL(context.Background(), "https://example.com/inflight-suspend", w, func(err error) {
					inflightSuspendErr = err
				})
				mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 0))
				p.Post(func() {
					if p.outbound.IsQuitting() || p.outbound.IsShuttingDown() || p.quitRequested.Load() {
						t.Errorf("LifecycleSuspend advanced exit barrier: quitting=%v shutting=%v quit=%v",
							p.outbound.IsQuitting(), p.outbound.IsShuttingDown(), p.quitRequested.Load())
					}
					if p.openURL.pendingCount() != 0 {
						t.Errorf("LifecycleSuspend left pending OpenURL: %d", p.openURL.pendingCount())
					}
					p.OpenURL(context.Background(), "https://example.com/s", w, func(err error) { suspendErrs[0] = err })
					p.OpenFile(context.Background(), "/tmp/s", w, func(err error) { suspendErrs[1] = err })
					p.RevealFile(context.Background(), "/tmp/s", w, func(err error) { suspendErrs[2] = err })
					p.TrashFile(context.Background(), "/tmp/s", w, func(err error) { suspendErrs[3] = err })

					// BFCache resume with recoveryEpoch=1 keeps outbound Open and restores OpenURL.
					mh.openURLAutoOK = true
					mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 1))
					p.Post(func() {
						if p.recoveryEpoch != 1 || p.outbound.IsQuitting() || p.outbound.IsShuttingDown() {
							t.Errorf("LifecycleResume corrupted state: epoch=%d quitting=%v shutting=%v",
								p.recoveryEpoch, p.outbound.IsQuitting(), p.outbound.IsShuttingDown())
						}
						p.OpenURL(context.Background(), "https://example.com/r", w, func(err error) { resumeErrs[0] = err })
						if last := mh.openURLCalls[len(mh.openURLCalls)-1]; last.epoch != 1 {
							t.Errorf("post-resume OpenURL epoch = %d, want 1", last.epoch)
						}
						p.OpenFile(context.Background(), "/tmp/r", w, func(err error) { resumeErrs[1] = err })
						p.RevealFile(context.Background(), "/tmp/r", w, func(err error) { resumeErrs[2] = err })
						p.TrashFile(context.Background(), "/tmp/r", w, func(err error) { resumeErrs[3] = err })
						p.Post(func() {
							p.Quit()
						})
					})
				})
			})
		}); err != nil {
			t.Fatal(err)
		}

		if openErrs[0] != nil {
			t.Fatalf("openErrs[0] (OpenURL) = %v, want nil", openErrs[0])
		}
		if !errors.Is(inflightSuspendErr, platform.ErrCanceled) {
			t.Fatalf("inflightSuspendErr = %v, want ErrCanceled", inflightSuspendErr)
		}
		if !errors.Is(suspendErrs[0], platform.ErrCanceled) {
			t.Fatalf("suspendErrs[0] (OpenURL during suspend) = %v, want ErrCanceled", suspendErrs[0])
		}
		if resumeErrs[0] != nil {
			t.Fatalf("resumeErrs[0] (OpenURL after resume) = %v, want nil", resumeErrs[0])
		}
		if !errors.Is(cancelErrs[0], platform.ErrCanceled) {
			t.Fatalf("cancelErrs[0] (OpenURL canceled) = %v, want ErrCanceled", cancelErrs[0])
		}
		for i := 1; i < 4; i++ {
			if !errors.Is(openErrs[i], platform.ErrUnsupported) {
				t.Fatalf("openErrs[%d] = %v, want ErrUnsupported", i, openErrs[i])
			}
			if !errors.Is(cancelErrs[i], platform.ErrCanceled) {
				t.Fatalf("cancelErrs[%d] = %v, want ErrCanceled", i, cancelErrs[i])
			}
			if !errors.Is(suspendErrs[i], platform.ErrUnsupported) {
				t.Fatalf("suspendErrs[%d] = %v, want ErrUnsupported", i, suspendErrs[i])
			}
			if !errors.Is(resumeErrs[i], platform.ErrUnsupported) {
				t.Fatalf("resumeErrs[%d] = %v, want ErrUnsupported", i, resumeErrs[i])
			}
		}
	})

	t.Run("quit-fatal-and-unload-begin-quit-paths", func(t *testing.T) {
		// 1. Quit() path.
		pQuit := newWithHost(js.Undefined())
		pQuit.Quit()
		if !pQuit.outbound.IsQuitting() || !pQuit.quitRequested.Load() {
			t.Fatalf("Quit did not call beginQuit: quitting=%v quit=%v", pQuit.outbound.IsQuitting(), pQuit.quitRequested.Load())
		}
		var qErrs [4]error
		pQuit.OpenURL(context.Background(), "https://example.com/q", nil, func(err error) { qErrs[0] = err })
		pQuit.OpenFile(context.Background(), "/tmp/q", nil, func(err error) { qErrs[1] = err })
		pQuit.RevealFile(context.Background(), "/tmp/q", nil, func(err error) { qErrs[2] = err })
		pQuit.TrashFile(context.Background(), "/tmp/q", nil, func(err error) { qErrs[3] = err })
		pQuit.OpenURL(context.Background(), "https://example.com/q-nil", nil, nil)
		for pQuit.dispatchOnce() {
		}
		for i, err := range qErrs {
			if !errors.Is(err, platform.ErrCanceled) {
				t.Fatalf("Quit path err[%d] = %v, want ErrCanceled", i, err)
			}
		}

		// 2. ShowFatalMessage() path.
		mhFatal := newMockHost(map[string]any{
			"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
		})
		defer mhFatal.release()
		pFatal := newWithHost(mhFatal.obj)
		pFatal.ShowFatalMessage("Fatal", "Stopped")
		if !pFatal.outbound.IsQuitting() || !pFatal.fatalShown.Load() || !pFatal.quitRequested.Load() {
			t.Fatalf("ShowFatalMessage did not call beginQuit: quitting=%v fatal=%v quit=%v",
				pFatal.outbound.IsQuitting(), pFatal.fatalShown.Load(), pFatal.quitRequested.Load())
		}
		var fErrs [4]error
		pFatal.OpenURL(context.Background(), "https://example.com/f", nil, func(err error) { fErrs[0] = err })
		pFatal.OpenFile(context.Background(), "/tmp/f", nil, func(err error) { fErrs[1] = err })
		pFatal.RevealFile(context.Background(), "/tmp/f", nil, func(err error) { fErrs[2] = err })
		pFatal.TrashFile(context.Background(), "/tmp/f", nil, func(err error) { fErrs[3] = err })
		if err := pFatal.Run(func() { t.Error("ready ran after ShowFatalMessage") }); err != nil {
			t.Fatal(err)
		}
		for i, err := range fErrs {
			if !errors.Is(err, platform.ErrCanceled) {
				t.Fatalf("ShowFatalMessage path err[%d] = %v, want ErrCanceled", i, err)
			}
		}

		// 3. handleUnload() with appHandler == nil calls Quit() -> beginQuit().
		pUnloadNil := newWithHost(js.Undefined())
		pUnloadNil.handleUnload()
		if !pUnloadNil.outbound.IsQuitting() || !pUnloadNil.quitRequested.Load() {
			t.Fatalf("handleUnload(nil handler) did not advance barrier: quitting=%v quit=%v",
				pUnloadNil.outbound.IsQuitting(), pUnloadNil.quitRequested.Load())
		}

		// 4. handleUnload() with appHandler != nil runs defer beginQuit() even when
		// Terminate() does not call Quit() itself.
		mhUnload := newMockHost(map[string]any{
			"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
		})
		defer mhUnload.release()
		mhUnload.openURLAutoOK = true
		pUnload := newWithHost(mhUnload.obj)
		var duringTerminateErr error
		var sawOpenInTerminate bool
		ah := &recordingAppHandler{
			onTerminate: func() {
				sawOpenInTerminate = !pUnload.outbound.IsQuitting()
				pUnload.OpenURL(context.Background(), "https://example.com/in-term", nil, func(err error) {
					duringTerminateErr = err
				})
			},
		}
		pUnload.SetAppHandler(ah)
		if err := pUnload.Run(func() {
			mhUnload.sendBytes(EncodePageLifecycle(LifecycleUnload, false, 0))
		}); err != nil {
			t.Fatal(err)
		}
		if ah.terminated != 1 || !sawOpenInTerminate || duringTerminateErr != nil ||
			!pUnload.outbound.IsShuttingDown() || pUnload.outbound.PendingCount() != 0 {
			t.Fatalf("handleUnload(appHandler) state: term=%d openInTerm=%v err=%v shutting=%v pending=%d",
				ah.terminated, sawOpenInTerminate, duringTerminateErr,
				pUnload.outbound.IsShuttingDown(), pUnload.outbound.PendingCount())
		}

		// Verify the defer beginQuit() directly before teardown runs.
		pUnloadDirect := newWithHost(js.Undefined())
		pUnloadDirect.SetAppHandler(&recordingAppHandler{})
		pUnloadDirect.handleUnload()
		if !pUnloadDirect.outbound.IsQuitting() || pUnloadDirect.outbound.IsShuttingDown() {
			t.Fatalf("handleUnload defer did not transition to Quitting: quitting=%v shutting=%v",
				pUnloadDirect.outbound.IsQuitting(), pUnloadDirect.outbound.IsShuttingDown())
		}
		var afterUnloadErr error
		pUnloadDirect.TrashFile(context.Background(), "/tmp/after-unload", nil, func(err error) {
			afterUnloadErr = err
		})
		for pUnloadDirect.dispatchOnce() {
		}
		if !errors.Is(afterUnloadErr, platform.ErrCanceled) {
			t.Fatalf("TrashFile after handleUnload defer = %v, want ErrCanceled", afterUnloadErr)
		}
	})

	t.Run("teardown-blocks-closed-drains-fifo-and-marks-dead", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 200, "height": 150, "scale": 1, "physWidth": 200, "physHeight": 150,
			"focused": true, "docVisible": true,
		})
		defer mh.release()

		p := newWithHost(mh.obj)
		var closedCalls, reentrantCalls, deadCalls int
		var order []int
		var results [5]error

		h := &recordingHandler{
			onClosed: func() {
				// BeginShutdown must already be active before Handler.Closed().
				p.OpenURL(context.Background(), "https://example.com/closed", nil, func(error) { closedCalls++ })
				p.OpenFile(context.Background(), "/tmp/closed", nil, func(error) { closedCalls++ })
				p.RevealFile(context.Background(), "/tmp/closed", nil, func(error) { closedCalls++ })
				p.TrashFile(context.Background(), "/tmp/closed", nil, func(error) { closedCalls++ })
			},
		}

		if err := p.Run(func() {
			if _, err := p.NewWindow(platform.WindowOptions{Title: "td"}, h); err != nil {
				t.Fatal(err)
			}
			// Enqueue 4 Open calls, then Quit() immediately without draining postQueue,
			// then enqueue 1 Quitting call. teardown() must drain all 5 in FIFO order.
			p.OpenURL(context.Background(), "https://example.com/1", nil, func(err error) {
				order = append(order, 0)
				results[0] = err
				// Reentrant calls during DrainOnShutdown must be ignored silently.
				p.OpenURL(context.Background(), "https://example.com/reenter", nil, func(error) { reentrantCalls++ })
			})
			p.OpenFile(context.Background(), "/tmp/2", nil, func(err error) {
				order = append(order, 1)
				results[1] = err
			})
			p.RevealFile(context.Background(), "/tmp/3", nil, func(err error) {
				order = append(order, 2)
				results[2] = err
			})
			p.TrashFile(context.Background(), "/tmp/4", nil, func(err error) {
				order = append(order, 3)
				results[3] = err
			})
			p.Quit()
			p.OpenURL(context.Background(), "https://example.com/5", nil, func(err error) {
				order = append(order, 4)
				results[4] = err
			})
		}); err != nil {
			t.Fatal(err)
		}

		// After teardown MarkDead(), all 4 methods are silent no-ops with zero queue writes.
		p.OpenURL(context.Background(), "https://example.com/dead", nil, func(error) { deadCalls++ })
		p.OpenFile(context.Background(), "/tmp/dead", nil, func(error) { deadCalls++ })
		p.RevealFile(context.Background(), "/tmp/dead", nil, func(error) { deadCalls++ })
		p.TrashFile(context.Background(), "/tmp/dead", nil, func(error) { deadCalls++ })

		if h.closedCnt != 1 || closedCalls != 0 || reentrantCalls != 0 || deadCalls != 0 {
			t.Fatalf("teardown suppression mismatch: closedCnt=%d closedCalls=%d reentrant=%d dead=%d",
				h.closedCnt, closedCalls, reentrantCalls, deadCalls)
		}
		if !slices.Equal(order, []int{0, 1, 2, 3, 4}) {
			t.Fatalf("DrainOnShutdown order = %v, want [0 1 2 3 4]", order)
		}
		if !errors.Is(results[0], platform.ErrCanceled) {
			t.Fatalf("drained pending OpenURL result[0] = %v, want ErrCanceled", results[0])
		}
		for i := 1; i < 4; i++ {
			if !errors.Is(results[i], platform.ErrUnsupported) {
				t.Fatalf("drained open result[%d] = %v, want ErrUnsupported", i, results[i])
			}
		}
		if !errors.Is(results[4], platform.ErrCanceled) {
			t.Fatalf("drained quitting result[4] = %v, want ErrCanceled", results[4])
		}
		if p.outbound.PendingCount() != 0 || p.openURL.pendingCount() != 0 || !p.outbound.IsShuttingDown() || len(p.postQueue) != 0 {
			t.Fatalf("post-teardown state: pending=%d openURLPending=%d shutting=%v postQueue=%d",
				p.outbound.PendingCount(), p.openURL.pendingCount(), p.outbound.IsShuttingDown(), len(p.postQueue))
		}
	})

	t.Run("minimal-teardown-on-fatal-drops-pending-with-zero-callbacks", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
		})
		defer mh.release()

		p := newWithHost(mh.obj)
		var callbacks int
		var recovered any
		fatalCtx, fatalCancel := context.WithCancel(context.Background())
		defer fatalCancel()
		func() {
			defer func() { recovered = recover() }()
			_ = p.Run(func() {
				p.OpenURL(fatalCtx, "https://example.com/abort", nil, func(error) { callbacks++ })
				p.OpenFile(context.Background(), "/tmp/abort", nil, func(error) { callbacks++ })
				p.RevealFile(context.Background(), "/tmp/abort", nil, func(error) { callbacks++ })
				p.TrashFile(context.Background(), "/tmp/abort", nil, func(error) { callbacks++ })
				panic("fatal-abort-outbound")
			})
		}()

		if recovered != "fatal-abort-outbound" {
			t.Fatalf("recovered = %v, want fatal-abort-outbound", recovered)
		}
		// Post-abort calls remain silent.
		p.OpenURL(context.Background(), "https://example.com/after-abort", nil, func(error) { callbacks++ })
		p.TrashFile(context.Background(), "/tmp/after-abort", nil, func(error) { callbacks++ })
		if callbacks != 0 || p.outbound.PendingCount() != 0 || p.openURL.pendingCount() != 0 || !p.outbound.IsShuttingDown() || len(p.postQueue) != 0 {
			t.Fatalf("minimalTeardownOnFatal leaked: callbacks=%d pending=%d openURLPending=%d shutting=%v postQueue=%d",
				callbacks, p.outbound.PendingCount(), p.openURL.pendingCount(), p.outbound.IsShuttingDown(), len(p.postQueue))
		}
	})
}

type flipCancelContext struct {
	context.Context
	errCalls int
}

func (c *flipCancelContext) Err() error {
	c.errCalls++
	if c.errCalls >= 2 {
		return context.Canceled
	}
	return nil
}

func TestWebOpenURLBridgeLifecycleAndErrors(t *testing.T) {
	t.Run("idle_platform_returns_unavailable_without_dispatch", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 100, "height": 100, "scale": 1, "physWidth": 100, "physHeight": 100, "docVisible": true,
		})
		defer mh.release()
		p := newWithHost(mh.obj)
		var got error
		p.OpenURL(context.Background(), "https://example.com/idle", nil, func(err error) { got = err })
		for p.dispatchOnce() {
		}
		if !errors.Is(got, platform.ErrUnavailable) || len(mh.openURLCalls) != 0 {
			t.Fatalf("idle OpenURL = (err=%v, calls=%d), want (ErrUnavailable, 0)", got, len(mh.openURLCalls))
		}
	})

	t.Run("schemes_error_codes_cancel_host_fail_and_capacity", func(t *testing.T) {
		mh := newMockHost(map[string]any{
			"width": 200, "height": 150, "scale": 1, "physWidth": 200, "physHeight": 150,
			"focused": true, "docVisible": true,
		})
		defer mh.release()

		p := newWithHost(mh.obj)
		var (
			validErrs        [4]error
			badScheme        error
			customErr        error
			codeErrs         [6]error
			cancelErr        error
			cancelCount      int
			directLateErr    error
			directLateCount  int
			retryInDoneErr   error
			retryInDoneOrder []string
			syncRaceCount    int
			syncRaceErr      error
			lateCancelCount  int
			lateCancelErr    error
			flipErr          error
			hostFailErr      error
			capErr           error
		)
		runtimeCtx, runtimeCancel := context.WithCancel(context.Background())
		directLateCtx, directLateCancel := context.WithCancel(context.Background())
		ffCtx, ffCancel := context.WithCancel(context.Background())

		// Simulate main-thread relay slots for cancelOpenURL settlement ordering checks.
		hostRelaySlots := make(map[uint64]struct{})
		mh.onOpenURLCancel = func(reqID uint64) {
			if _, pending := hostRelaySlots[reqID]; pending {
				delete(hostRelaySlots, reqID)
				retryInDoneOrder = append(retryInDoneOrder, "host_cancel_freed")
				mh.sendOpenURLResult(reqID, OpenURLErrAborted)
			}
		}

		if err := p.Run(func() {
			if mh.onOpenURL.Type() != js.TypeFunction {
				t.Fatal("setOpenURLHandler not registered during Run")
			}

			// Invalid and custom schemes settle asynchronously without dispatching to host.
			p.OpenURL(context.Background(), "javascript:alert(1)", nil, func(err error) { badScheme = err })
			p.OpenURL(context.Background(), "slack://open", nil, func(err error) { customErr = err })
			if len(mh.openURLCalls) != 0 {
				t.Fatalf("rejected URLs dispatched to host: %+v", mh.openURLCalls)
			}

			// Valid allowlisted schemes dispatch to host with epoch=0 and settle on openURLResult(OK).
			mh.openURLAutoOK = true
			urls := [4]string{
				"http://127.0.0.1:8080/a",
				"https://example.com/b?x=1",
				"mailto:user@example.com?subject=hi",
				"tel:+1-555-0100",
			}
			for i, u := range urls {
				idx := i
				p.OpenURL(context.Background(), u, nil, func(err error) { validErrs[idx] = err })
			}
			mh.openURLAutoOK = false

			// Host error code mapping including malformed errCode.
			codes := [5]uint8{
				OpenURLErrNone,
				OpenURLErrAborted,
				OpenURLErrUnavailable,
				OpenURLErrInvalid,
				OpenURLErrUnsupported,
			}
			for i, code := range codes {
				idx := i
				before := len(mh.openURLCalls)
				p.OpenURL(context.Background(), "https://example.com/code", nil, func(err error) { codeErrs[idx] = err })
				mh.sendOpenURLResult(mh.openURLCalls[before].reqID, code)
			}
			badCodeStart := len(mh.openURLCalls)
			p.OpenURL(context.Background(), "https://example.com/bad-code", nil, func(err error) { codeErrs[5] = err })
			badCodeObj := js.Global().Get("Object").New()
			badCodeObj.Set("type", "openURLResult")
			badCodeObj.Set("reqID", float64(mh.openURLCalls[badCodeStart].reqID))
			badCodeObj.Set("errCode", "bad-code")
			mh.onOpenURL.Invoke(badCodeObj)

			// Malformed inbound JS messages and unknown reqID are safely ignored.
			mh.onOpenURL.Invoke()
			mh.onOpenURL.Invoke(js.ValueOf("not-an-object"))
			badType := js.Global().Get("Object").New()
			badType.Set("type", "other")
			mh.onOpenURL.Invoke(badType)
			badReq := js.Global().Get("Object").New()
			badReq.Set("type", "openURLResult")
			badReq.Set("reqID", 0)
			mh.onOpenURL.Invoke(badReq)
			mh.sendOpenURLResult(999999, OpenURLErrNone)

			// Runtime ctx cancellation sends cancelOpenURL; host openURLResult(Aborted)
			// is the single settlement authority so main-thread slot is freed before done runs.
			cancelStart := len(mh.openURLCalls)
			p.OpenURL(runtimeCtx, "https://example.com/cancel-live", nil, func(err error) {
				cancelCount++
				cancelErr = err
			})
			canceledReqID := mh.openURLCalls[cancelStart].reqID
			hostRelaySlots[canceledReqID] = struct{}{}
			runtimeCancel()

			// Direct-open success followed by a late ctx cancel must preserve OK (nil),
			// never overwrite it with ErrCanceled even when cancel arrives before result delivery.
			directStart := len(mh.openURLCalls)
			p.OpenURL(directLateCtx, "https://example.com/direct-late-cancel", nil, func(err error) {
				directLateCount++
				directLateErr = err
			})
			directReqID := mh.openURLCalls[directStart].reqID
			// Host already launched directly (not in hostRelaySlots), cancel fires first, then host replies OK.
			directLateCancel()

			// Fire-and-forget with cancelable ctx also dispatches cancelOpenURL on cancel.
			ffStart := len(mh.openURLCalls)
			p.OpenURL(ffCtx, "https://example.com/ff-cancel", nil, nil)
			ffReqID := mh.openURLCalls[ffStart].reqID
			hostRelaySlots[ffReqID] = struct{}{}
			ffCancel()

			// Context flipping to canceled right before irreversible host call dispatches nothing.
			beforeFlip := len(mh.openURLCalls)
			p.OpenURL(&flipCancelContext{Context: context.Background()}, "https://example.com/flip", nil, func(err error) {
				flipErr = err
			})
			if len(mh.openURLCalls) != beforeFlip {
				t.Fatalf("pre-dispatch canceled ctx called host openURL")
			}

			// If host settles synchronously during dispatch while ctx cancels concurrently,
			// callback fires exactly once with nil and cancelOpenURL is never emitted for it.
			raceCtx, raceCancel := context.WithCancel(context.Background())
			var syncRaceReqID uint64
			mh.onOpenURLDispatch = func(reqID uint64, _ string, _ uint32) {
				mh.onOpenURLDispatch = nil
				syncRaceReqID = reqID
				mh.sendOpenURLResult(reqID, OpenURLErrNone)
				raceCancel()
			}
			p.OpenURL(raceCtx, "https://example.com/sync-settle-race", nil, func(err error) {
				syncRaceCount++
				syncRaceErr = err
			})

			// If ctx cancels after AfterFunc is registered and entry is already taken by host,
			// the posted closure observes has(reqID)==false and skips cancelOpenURL cleanly.
			lateCtx, lateCancel := context.WithCancel(context.Background())
			lateStart := len(mh.openURLCalls)
			p.OpenURL(lateCtx, "https://example.com/late-cancel", nil, func(err error) {
				lateCancelCount++
				lateCancelErr = err
			})
			lateReqID := mh.openURLCalls[lateStart].reqID
			p.openURL.mu.Lock()
			if e := p.openURL.pending[lateReqID]; e != nil {
				e.stopCancel = nil
			}
			p.openURL.mu.Unlock()
			mh.sendOpenURLResult(lateReqID, OpenURLErrNone)
			lateCancel()

			// Host bridge returning false rolls back pending entry and settles ErrUnavailable.
			mh.openURLRetFalse = true
			p.OpenURL(context.Background(), "https://example.com/host-false", nil, func(err error) {
				hostFailErr = err
			})
			mh.openURLRetFalse = false

			// Fill pending capacity to 64 (1 cancelable + 63 fire-and-forget); verify 65th fails
			// with ErrUnavailable, then cancel slot 0 and retry inside its done(ErrCanceled):
			// cancelOpenURL must free the host slot before done runs so the retry succeeds.
			p.Post(func() {
				// Deliver authoritative OK for directReqID after its late cancelOpenURL ran.
				mh.sendOpenURLResult(directReqID, OpenURLErrNone)
				// Late result for already-aborted canceledReqID must not double-invoke callback.
				mh.sendOpenURLResult(canceledReqID, OpenURLErrNone)
				if !slices.Contains(mh.openURLCancels, canceledReqID) || !slices.Contains(mh.openURLCancels, ffReqID) {
					t.Errorf("missing cancelOpenURL calls: got=%v want=%d,%d", mh.openURLCancels, canceledReqID, ffReqID)
				}
				if slices.Contains(mh.openURLCancels, syncRaceReqID) || slices.Contains(mh.openURLCancels, lateReqID) {
					t.Errorf("unexpected cancelOpenURL for already-settled reqs: got=%v bad=%d,%d", mh.openURLCancels, syncRaceReqID, lateReqID)
				}

				retryInDoneOrder = nil
				retryCtx, retryCancel := context.WithCancel(context.Background())
				capStart := len(mh.openURLCalls)
				p.OpenURL(retryCtx, "https://example.com/cap-slot-0", nil, func(err error) {
					if !errors.Is(err, platform.ErrCanceled) {
						t.Errorf("cap slot 0 err = %v, want ErrCanceled", err)
						return
					}
					retryInDoneOrder = append(retryInDoneOrder, "done_canceled")
					if len(hostRelaySlots) >= maxPendingOpenURL {
						t.Errorf("host relay slots still full (%d) inside done(ErrCanceled)", len(hostRelaySlots))
					}
					mh.openURLAutoOK = true
					p.OpenURL(context.Background(), "https://example.com/retry-in-done", nil, func(rErr error) {
						retryInDoneErr = rErr
						retryInDoneOrder = append(retryInDoneOrder, "retry_ok")
						p.Post(func() {
							p.Quit()
						})
					})
					mh.openURLAutoOK = false
				})
				slot0ReqID := mh.openURLCalls[capStart].reqID
				hostRelaySlots[slot0ReqID] = struct{}{}
				for range maxPendingOpenURL - 1 {
					idx := len(mh.openURLCalls)
					p.OpenURL(context.Background(), "https://example.com/cap", nil, nil)
					hostRelaySlots[mh.openURLCalls[idx].reqID] = struct{}{}
				}
				p.OpenURL(context.Background(), "https://example.com/cap-overflow", nil, func(err error) {
					capErr = err
				})
				// Cancel slot 0 while all 64 slots are occupied; host frees slot 0 before done runs.
				retryCancel()
				// Resolve the remaining 63 slots cleanly once retry schedules.
				for _, call := range mh.openURLCalls[capStart+1:] {
					delete(hostRelaySlots, call.reqID)
					mh.sendOpenURLResult(call.reqID, OpenURLErrNone)
				}
			})
		}); err != nil {
			t.Fatal(err)
		}

		// Inbound result after platClosed is silently ignored.
		mh.sendOpenURLResult(1, OpenURLErrNone)

		if badScheme == nil || errors.Is(badScheme, platform.ErrUnsupported) {
			t.Fatalf("javascript: err = %v, want explicit rejection", badScheme)
		}
		if !errors.Is(customErr, platform.ErrUnsupported) {
			t.Fatalf("slack:// err = %v, want ErrUnsupported", customErr)
		}
		for i, err := range validErrs {
			if err != nil {
				t.Fatalf("validErrs[%d] = %v, want nil", i, err)
			}
		}
		if codeErrs[0] != nil ||
			!errors.Is(codeErrs[1], platform.ErrCanceled) ||
			!errors.Is(codeErrs[2], platform.ErrUnavailable) ||
			!errors.Is(codeErrs[3], errOpenURLRejected) ||
			!errors.Is(codeErrs[4], platform.ErrUnsupported) ||
			!errors.Is(codeErrs[5], platform.ErrUnavailable) {
			t.Fatalf("unexpected codeErrs: %+v", codeErrs)
		}
		if cancelCount != 1 || !errors.Is(cancelErr, platform.ErrCanceled) {
			t.Fatalf("runtime cancel = (count=%d, err=%v), want (1, ErrCanceled)", cancelCount, cancelErr)
		}
		if directLateCount != 1 || directLateErr != nil {
			t.Fatalf("direct-open late cancel = (count=%d, err=%v), want (1, nil)", directLateCount, directLateErr)
		}
		if syncRaceCount != 1 || syncRaceErr != nil {
			t.Fatalf("sync-settle-race = (count=%d, err=%v), want (1, nil)", syncRaceCount, syncRaceErr)
		}
		if lateCancelCount != 1 || lateCancelErr != nil {
			t.Fatalf("late-cancel = (count=%d, err=%v), want (1, nil)", lateCancelCount, lateCancelErr)
		}
		if retryInDoneErr != nil || !slices.Equal(retryInDoneOrder, []string{"host_cancel_freed", "done_canceled", "retry_ok"}) {
			t.Fatalf("retry-in-done = (err=%v, order=%v), want (nil, [host_cancel_freed done_canceled retry_ok])", retryInDoneErr, retryInDoneOrder)
		}
		if !errors.Is(flipErr, platform.ErrCanceled) {
			t.Fatalf("flipCancelContext err = %v, want ErrCanceled", flipErr)
		}
		if !errors.Is(hostFailErr, platform.ErrUnavailable) {
			t.Fatalf("host openURL false err = %v, want ErrUnavailable", hostFailErr)
		}
		if !errors.Is(capErr, platform.ErrUnavailable) {
			t.Fatalf("capacity overflow err = %v, want ErrUnavailable", capErr)
		}
		if p.LiveJSFuncs() != 0 || p.openURL.pendingCount() != 0 {
			t.Fatalf("post-Run leak: live=%d pending=%d", p.LiveJSFuncs(), p.openURL.pendingCount())
		}
	})
}
