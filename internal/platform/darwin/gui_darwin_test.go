//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/testexcl"
)

// GUI tests open real windows. They run only with AMBI_GUI_TESTS=1; TestMain
// then runs the platform loop on the main thread and the tests on another
// goroutine, reaching the UI thread through Post.

var gui *app

// AMBI_GUI_TEST_SCOPE splits the GUI tests between a step that runs while
// the Mac is in use and one that waits for a quiet window (D3620). "hidden"
// runs the tests that keep every window off screen, "visible" the ones marked
// with requireVisibleGUI; unset runs both.
const (
	guiTestScopeEnv     = "AMBI_GUI_TEST_SCOPE"
	guiTestScopeHidden  = "hidden"
	guiTestScopeVisible = "visible"
)

var (
	guiTestScope    = os.Getenv(guiTestScopeEnv)
	nonGUIMainQueue = make(chan func(), 64)
	nonGUIMainStop  = make(chan struct{})
	mainPumpDead    atomic.Bool
)

// mainAbort is the typed panic sentinel used by mainFail and mainFatalf so
// dispatchMain can report an immediate test failure without calling
// runtime.Goexit on the main thread.
type mainAbort struct {
	msg string
}

func (a mainAbort) String() string {
	return a.msg
}

func newMainAbort(skip int, msg string) mainAbort {
	if _, file, line, ok := runtime.Caller(skip); ok {
		return mainAbort{msg: fmt.Sprintf("%s:%d: %s", filepath.Base(file), line, msg)}
	}
	return mainAbort{msg: msg}
}

// mainFail fails the enclosing dispatchMain test immediately without terminating
// the main-thread event loop via runtime.Goexit. Only call inside onMain or
// onAnyMain closures.
func mainFail(args ...any) {
	panic(newMainAbort(2, fmt.Sprint(args...)))
}

// mainFatalf formats and fails the enclosing dispatchMain test immediately
// without terminating the main-thread event loop via runtime.Goexit. Only call
// inside onMain or onAnyMain closures.
func mainFatalf(format string, args ...any) {
	panic(newMainAbort(2, fmt.Sprintf(format, args...)))
}

type dispatchOutcome struct {
	abort    *mainAbort
	panicked bool
	panicVal any
	goexit   bool
	shown    string
}

func dispatchMain(tb testing.TB, dead *atomic.Bool, enqueue func(func()), timeout time.Duration, checkHidden bool, label string, fn func()) {
	tb.Helper()
	if dead.Load() {
		tb.Fatalf("%s: main-thread pump already exited via runtime.Goexit", label)
		return
	}
	done := make(chan dispatchOutcome, 1)
	enqueue(func() {
		completed := false
		var out dispatchOutcome
		defer func() {
			r := recover()
			switch {
			case r != nil:
				if a, ok := r.(mainAbort); ok {
					out.abort = &a
				} else {
					out.panicked = true
					out.panicVal = r
				}
			case !completed:
				dead.Store(true)
				fmt.Fprintf(os.Stderr, "darwin: %s exited via runtime.Goexit; marking main-thread pump dead\n", label)
				out.goexit = true
			}
			done <- out
		}()
		fn()
		if checkHidden && guiTestScope == guiTestScopeHidden {
			out.shown = shownTestWindow()
		}
		completed = true
	})

	var out dispatchOutcome
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case out = <-done:
		case <-timer.C:
			tb.Fatalf("timed out waiting for the %s", label)
			return
		}
	} else {
		out = <-done
	}

	switch {
	case out.abort != nil:
		tb.Fatal(out.abort.msg)
	case out.panicked:
		tb.Fatalf("panic on %s: %v", label, out.panicVal)
	case out.goexit:
		tb.Fatalf("%s exited via runtime.Goexit", label)
	case out.shown != "":
		tb.Fatalf("%s=%s but window %q is on screen; open it Hidden or mark the test with requireVisibleGUI", guiTestScopeEnv, guiTestScopeHidden, out.shown)
	}
}

func onAnyMain(t *testing.T, fn func()) {
	t.Helper()
	if isMainThread() {
		fn()
		return
	}
	if gui != nil {
		onMain(t, fn)
		return
	}
	dispatchMain(t, &mainPumpDead, func(work func()) {
		nonGUIMainQueue <- work
	}, 0, false, "non-GUI main thread", fn)
}

func TestMain(m *testing.M) {
	// Clear AMBI_A11Y and AMBI_ACCESSKIT up front so outer shells cannot leak
	// override state into unit tests, helper subprocesses, or the default GUI suite.
	for _, key := range []string{"AMBI_A11Y", "AMBI_ACCESSKIT"} {
		if err := os.Unsetenv(key); err != nil {
			fmt.Fprintf(os.Stderr, "darwin: clearing %s for tests: %v\n", key, err)
			os.Exit(1)
		}
	}
	if scenario := os.Getenv(ffiFailFastChildEnv); scenario != "" {
		os.Exit(runFFIFailFastChild(scenario))
	}
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		codes := make(chan int, 1)
		go func() {
			code := m.Run()
			if mainPumpDead.Load() {
				if code == 0 {
					code = 1
				}
				os.Exit(code)
			}
			codes <- code
			close(nonGUIMainStop)
		}()
		for {
			select {
			case fn := <-nonGUIMainQueue:
				fn()
			case <-nonGUIMainStop:
				for {
					select {
					case fn := <-nonGUIMainQueue:
						fn()
					default:
						os.Exit(<-codes)
					}
				}
			}
		}
	}
	switch guiTestScope {
	case "", guiTestScopeHidden, guiTestScopeVisible:
	default:
		fmt.Fprintf(os.Stderr, "darwin: %s=%q, want %q, %q or unset\n", guiTestScopeEnv, guiTestScope, guiTestScopeHidden, guiTestScopeVisible)
		os.Exit(1)
	}
	p, err := New()
	if err != nil {
		fmt.Fprintln(os.Stderr, "darwin: New:", err)
		os.Exit(1)
	}
	gui = p.(*app)
	gui.suppressWorkspacePrompts = true
	codes := make(chan int, 1)
	runErr := p.Run(func() {
		if !isMainThread() {
			panic("ready not on main thread")
		}
		go func() {
			code := m.Run()
			if mainPumpDead.Load() {
				if code == 0 {
					code = 1
				}
				os.Exit(code)
			}
			codes <- code
			p.Quit() // Quit from a non-UI goroutine must stop Run
		}()
	})
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "darwin: Run:", runErr)
		os.Exit(1)
	}
	select {
	case code := <-codes:
		os.Exit(code)
	default:
		fmt.Fprintln(os.Stderr, "darwin: Run returned before tests finished")
		os.Exit(1)
	}
}

// requireGUI marks a GUI test that keeps its windows off screen (Hidden) and
// so does not need the user away from the Mac.
func requireGUI(t *testing.T) {
	t.Helper()
	requireGUIScope(t, false)
}

// requireVisibleGUI marks a GUI test that needs an on-screen window, the key
// window or app activation, the display link, presented frames, real input
// routing or a system panel; it runs in the quiet-window step.
func requireVisibleGUI(t *testing.T) {
	t.Helper()
	requireGUIScope(t, true)
}

func requireGUIScope(t *testing.T, visible bool) {
	t.Helper()
	if gui == nil {
		t.Skip("set AMBI_GUI_TESTS=1 to run tests that open real windows")
	}
	switch {
	case visible && guiTestScope == guiTestScopeHidden:
		t.Skipf("needs an on-screen window; runs with %s=%s", guiTestScopeEnv, guiTestScopeVisible)
	case !visible && guiTestScope == guiTestScopeVisible:
		t.Skipf("runs hidden; runs with %s=%s", guiTestScopeEnv, guiTestScopeHidden)
	}
}

// onMain runs fn on the UI thread and waits for it. In the hidden scope it
// then fails the test if a window the tests made is on screen.
func onMain(t *testing.T, fn func()) {
	t.Helper()
	dispatchMain(t, &mainPumpDead, gui.Post, 10*time.Second, true, "UI thread", fn)
}

// shownTestWindow returns the title of a visible platform window, tray panel
// or file panel. Status items and menus are not covered.
func shownTestWindow() string {
	windows := send(gui.nsApp, "windows")
	for i := range uint64(send(windows, "count")) {
		w := send(windows, "objectAtIndex:", i)
		if !sendBool(w, "isVisible") {
			continue
		}
		if sendBool(send(w, "contentView"), "isKindOfClass:", objc.ID(clsView)) ||
			sendBool(w, "isKindOfClass:", objc.ID(clsTrayPanel)) ||
			sendBool(w, "isKindOfClass:", class("NSSavePanel")) {
			return goString(send(w, "title"))
		}
	}
	return ""
}

// TestGUIHiddenScopeGuard checks that a Hidden window keeps the hidden-scope
// guard quiet.
func TestGUIHiddenScopeGuard(t *testing.T) {
	requireGUI(t)
	const title = "ambi hidden scope guard"
	openWindow(t, platform.WindowOptions{Title: title, Width: 120, Height: 80, Hidden: true}, &recorder{})
	onMain(t, func() {
		if got := shownTestWindow(); got != "" {
			t.Errorf("shownTestWindow with only a Hidden window = %q, want none", got)
		}
	})
}

// TestGUIHiddenScopeGuardDetects checks that the guard sees an ordered-in
// window. It needs the visible scope: ordering a window in makes the test
// app the active app even with alpha 0, which would take the user's focus
// in the hidden step.
func TestGUIHiddenScopeGuardDetects(t *testing.T) {
	requireVisibleGUI(t)
	const title = "ambi hidden scope guard detects"
	w := openWindow(t, platform.WindowOptions{Title: title, Width: 120, Height: 80, Hidden: true}, &recorder{})
	onMain(t, func() {
		if got := shownTestWindow(); got != "" {
			t.Errorf("shownTestWindow with only a Hidden window = %q, want none", got)
		}
		send(w.nsWindow, "setAlphaValue:", float64(0))
		send(w.nsWindow, "setIgnoresMouseEvents:", true)
		send(w.nsWindow, "orderFront:", objc.ID(0))
		got := shownTestWindow()
		send(w.nsWindow, "orderOut:", objc.ID(0))
		if got != title {
			t.Errorf("shownTestWindow with an ordered-in window = %q, want %q", got, title)
		}
	})
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// settleFrames waits until the frames a new window gets without asking
// have stopped, then zeroes the count. Key focus, app activation and a
// visible occlusion change each request a frame (see doc.go), and AppKit
// delivers them a few loop turns after the window opens.
func settleFrames(t *testing.T, rec *recorder) {
	t.Helper()
	const quiet = 300 * time.Millisecond
	deadline := time.Now().Add(5 * time.Second)
	last, since := -1, time.Now()
	for {
		var n int
		rec.get(func() { n = rec.frames })
		if n != last {
			last, since = n, time.Now()
		} else if time.Since(since) >= quiet {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("frames still arriving 5s after the window opened (%d so far)", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	rec.get(func() { rec.frames = 0 })
}

// recorder is a platform.Handler that records everything it receives.
type recorder struct {
	mu         sync.Mutex
	frames     int
	info       platform.FrameInfo // of the last Frame
	resized    [][3]float32
	pointers   []platform.PointerEvent
	scrolls    []platform.ScrollEvent
	keys       []platform.KeyEvent
	texts      []string
	focus      []bool
	visibility []bool
	closeReqs  int
	closed     int
	afterClose int
	axActions  []string

	titleBarChanges int
	stateChanges    int
	moves           int

	// doc is the focused self-drawn field for input method tests (nil:
	// none); log lists, in order, what the platform reported about it
	// (preedits, texts, replacements, pointer presses, focus changes).
	doc           *fakeDoc
	activeSession uint64 // optional expected Session for TextInputSessionReader (0 accepts any non-zero)
	log           []string

	consumeKeys bool
	allowClose  bool
	onFrame     func() // runs on the UI thread inside Frame
	onResized   func()
	onFocus     func(focused bool) // runs on the UI thread inside FocusChanged
}

func (r *recorder) note(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed > 0 {
		r.afterClose++
	}
	fn()
}

func (r *recorder) Frame(info platform.FrameInfo) {
	r.note(func() { r.frames++; r.info = info })
	r.mu.Lock()
	f := r.onFrame
	r.mu.Unlock()
	if f != nil {
		f()
	}
}
func (r *recorder) Resized(w, h, s float32) {
	r.note(func() { r.resized = append(r.resized, [3]float32{w, h, s}) })
	r.mu.Lock()
	f := r.onResized
	r.mu.Unlock()
	if f != nil {
		f()
	}
}
func (r *recorder) StateChanged() {
	r.note(func() { r.stateChanges++ })
}
func (r *recorder) Moved() {
	r.note(func() { r.moves++ })
}
func (r *recorder) TitleBarChanged() {
	r.note(func() { r.titleBarChanges++ })
}
func (r *recorder) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (r *recorder) Pointer(e platform.PointerEvent) {
	r.note(func() {
		r.pointers = append(r.pointers, e)
		if e.Phase == platform.PointerDown {
			r.log = append(r.log, "pointer-down")
		}
	})
}
func (r *recorder) Scroll(e platform.ScrollEvent) {
	r.note(func() { r.scrolls = append(r.scrolls, e) })
}
func (r *recorder) Key(e platform.KeyEvent) bool {
	var consume bool
	r.note(func() { r.keys = append(r.keys, e); consume = r.consumeKeys })
	return consume
}
func (r *recorder) Text(s string) {
	r.note(func() {
		r.texts = append(r.texts, s)
		r.log = append(r.log, "text:"+s)
		if r.doc != nil {
			r.doc.insert(s)
		}
	})
}
func (r *recorder) Preedit(e platform.PreeditEvent) {
	r.note(func() {
		prefix := "preedit:"
		if e.HasReplaceRange {
			prefix = fmt.Sprintf("preedit:%d-%d:", e.ReplaceStart, e.ReplaceEnd)
		}
		switch {
		case e.Text == "":
			r.log = append(r.log, prefix+"@0")
		case !e.HasSelection:
			r.log = append(r.log, fmt.Sprintf("%s%s@none", prefix, e.Text))
		case e.SelStart != e.SelEnd:
			r.log = append(r.log, fmt.Sprintf("%s%s@%d-%d", prefix, e.Text, e.SelStart, e.SelEnd))
		default:
			r.log = append(r.log, fmt.Sprintf("%s%s@%d", prefix, e.Text, e.SelEnd))
		}
		if r.doc != nil {
			if e.HasReplaceRange {
				r.doc.caret, r.doc.selected = e.ReplaceEnd, e.ReplaceEnd-e.ReplaceStart
			}
			r.doc.preedit, r.doc.preeditCaret = e.Text, e.SelEnd
		}
	})
}
func (r *recorder) IMECommit(e platform.IMECommitEvent) {
	r.note(func() {
		if e.HasReplaceRange {
			r.log = append(r.log, fmt.Sprintf("imecommit:%d-%d:%s", e.ReplaceStart, e.ReplaceEnd, e.Text))
		} else {
			r.log = append(r.log, "imecommit:"+e.Text)
		}
		if r.doc != nil {
			r.doc.preedit, r.doc.preeditCaret = "", 0
			if e.HasReplaceRange {
				r.doc.replace(e.ReplaceStart, e.ReplaceEnd, e.Text)
			} else if e.Text != "" {
				r.doc.insert(e.Text)
			}
			if e.HasNextPreedit {
				r.doc.preedit, r.doc.preeditCaret = e.NextPreedit.Text, e.NextPreedit.SelEnd
			}
		}
	})
}
func (r *recorder) ReplaceText(start, end int, s string) {
	r.note(func() {
		r.log = append(r.log, fmt.Sprintf("replace:%d-%d:%s", start, end, s))
		if r.doc != nil {
			r.doc.replace(start, end, s)
		}
	})
}
func (r *recorder) SelectText(start, end int) {
	r.note(func() {
		r.log = append(r.log, fmt.Sprintf("select:%d-%d", start, end))
		if r.doc != nil {
			r.doc.caret, r.doc.selected = end, end-start
		}
	})
}
func (r *recorder) TextState() (platform.TextState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.doc == nil {
		return platform.TextState{}, false
	}
	return r.doc.state(), true
}
func (r *recorder) TextRect(start, end int) (x, y, w, h float32, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.doc == nil {
		return 0, 0, 0, 0, false
	}
	return r.doc.rect(start, end)
}
func (r *recorder) TextIndexAt(x, y float32) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.doc == nil {
		return -1
	}
	return r.doc.indexAt(x, y)
}
func (r *recorder) sessionMatchesLocked(session uint64) bool {
	if session == 0 || r.doc == nil {
		return false
	}
	return r.activeSession == 0 || r.activeSession == session
}
func (r *recorder) TextStateFor(session uint64) (platform.TextState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.sessionMatchesLocked(session) {
		return platform.TextState{}, false
	}
	return r.doc.state(), true
}
func (r *recorder) TextRectFor(session uint64, start, end int) (x, y, w, h float32, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.sessionMatchesLocked(session) {
		return 0, 0, 0, 0, false
	}
	return r.doc.rect(start, end)
}
func (r *recorder) TextIndexAtFor(session uint64, x, y float32) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.sessionMatchesLocked(session) {
		return -1
	}
	return r.doc.indexAt(x, y)
}
func (r *recorder) FocusChanged(f bool) {
	r.note(func() {
		r.focus = append(r.focus, f)
		r.log = append(r.log, fmt.Sprintf("focus:%v", f))
	})
	r.mu.Lock()
	fn := r.onFocus
	r.mu.Unlock()
	if fn != nil {
		fn(f)
	}
}

func (r *recorder) VisibilityChanged(v bool) {
	r.note(func() { r.visibility = append(r.visibility, v) })
}
func (r *recorder) CloseRequested() bool {
	var allow bool
	r.note(func() { r.closeReqs++; allow = r.allowClose })
	return allow
}
func (r *recorder) Closed() {
	r.mu.Lock()
	r.closed++
	r.mu.Unlock()
}
func (r *recorder) AXAction(id, action string) {
	r.note(func() { r.axActions = append(r.axActions, id+":"+action) })
}
func (r *recorder) HostEvent(id string, ev any) {}

func (r *recorder) get(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn()
}

func openWindow(t *testing.T, opts platform.WindowOptions, rec *recorder) *window {
	t.Helper()
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(opts, rec)
		if err != nil {
			panic(err)
		}
		w = pw.(*window)
	})
	t.Cleanup(func() { onMain(t, w.Close) })
	return w
}

// --- synthetic native events (UI thread only) ---

const (
	evLeftDown    = 1
	evLeftUp      = 2
	evRightDown   = 3
	evRightUp     = 4
	evMouseMoved  = 5
	evLeftDragged = 6
	evKeyDown     = 10
	evKeyUp       = 11
	evFlags       = 12
	evOtherDown   = 25
	evOtherUp     = 26
)

// mouseEvent builds an NSEvent at (x, y) in top-left logical content
// coordinates. The window-space location is derived independently with
// flipY (AppKit window coordinates have a bottom-left origin).
func mouseEvent(w *window, typ uint64, x, y float64, flags uint64, clicks int64) objc.ID {
	h := msgRect(w.view, sel("bounds")).Size.H
	return send(class("NSEvent"), "mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
		typ, nsPoint{X: x, Y: flipY(y, h)}, flags, float64(0), int64(send(w.nsWindow, "windowNumber")),
		objc.ID(0), int64(0), clicks, float32(1))
}

func keyEvent(t *testing.T, w *window, typ uint64, code uint16, chars string, flags uint64, repeat bool) objc.ID {
	ns := nsString(chars)
	ev := msgKeyEvent(class("NSEvent"), sel("keyEventWithType:location:modifierFlags:timestamp:windowNumber:context:characters:charactersIgnoringModifiers:isARepeat:keyCode:"),
		typ, nsPoint{}, flags, 0, int64(send(w.nsWindow, "windowNumber")), 0, ns, ns, repeat, code)
	if ev == 0 || uint16(send(ev, "keyCode")) != code || uint64(send(ev, "modifierFlags")) != flags {
		panic(fmt.Sprintf("synthetic key event ABI mismatch: code %d", code))
	}
	if typ != evFlags && sendBool(ev, "isARepeat") != repeat {
		panic("synthetic key event ABI mismatch: isARepeat")
	}
	return ev
}

func postToWindow(w *window, ev objc.ID) { send(w.nsWindow, "sendEvent:", ev) }

func approx(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }

// --- tests ---

func TestGUIWindowSizeAndResize(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi resize", Width: 320, Height: 240, Resizable: true, Hidden: true}, rec)
	var width, height, scale float32
	var target platform.SurfaceTarget
	onMain(t, func() {
		width, height, scale = w.Size()
		target = w.Target()
	})
	if !approx(width, 320) || !approx(height, 240) || scale < 1 {
		t.Fatalf("Size = %v,%v,%v", width, height, scale)
	}
	if target.Kind != platform.SurfaceMetalLayer || target.MetalLayer == 0 {
		t.Fatalf("Target = %+v", target)
	}
	var drawable nsSize
	var contentsScale float64
	onMain(t, func() {
		send(w.nsWindow, "setContentSize:", nsSize{W: 400, H: 300})
		drawable = msgSize(w.layer, sel("drawableSize"))
		contentsScale = msgF64(w.layer, sel("contentsScale"))
	})
	var resized [][3]float32
	rec.get(func() { resized = append(resized, rec.resized...) })
	if len(resized) != 1 || !approx(resized[0][0], 400) || !approx(resized[0][1], 300) || !approx(resized[0][2], scale) {
		t.Fatalf("Resized = %v (want one 400x300@%v)", resized, scale)
	}
	if contentsScale != float64(scale) || drawable.W != math.Round(400*float64(scale)) || drawable.H != math.Round(300*float64(scale)) {
		t.Fatalf("layer scale %v drawable %+v for scale %v", contentsScale, drawable, scale)
	}
	// Same size again: no report.
	onMain(t, func() { send(w.nsWindow, "setContentSize:", nsSize{W: 400, H: 300}) })
	rec.get(func() {
		if len(rec.resized) != 1 {
			t.Errorf("duplicate Resized: %v", rec.resized)
		}
	})
}

// A window moved partly off its screen reports only the part on screen.
func TestGUIVisibleRect(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi visible", Width: 320, Height: 240, Resizable: true, Hidden: true}, &recorder{})
	type vis struct {
		x, y, w, h float32
		ok         bool
	}
	var shown, below, left vis
	onMain(t, func() {
		vf := msgRect(send(w.nsWindow, "screen"), sel("visibleFrame"))
		get := func() (v vis) { v.x, v.y, v.w, v.h, v.ok = w.VisibleRect(); return }
		f := msgRect(w.nsWindow, sel("frame"))
		send(w.nsWindow, "setFrameOrigin:", nsPoint{X: vf.Origin.X + 40, Y: vf.Origin.Y + 40})
		shown = get()
		// AppKit's frame origin is the bottom left: the bottom 100pt of the
		// content go below the usable area of the screen.
		send(w.nsWindow, "setFrameOrigin:", nsPoint{X: vf.Origin.X + 40, Y: vf.Origin.Y - 100})
		below = get()
		send(w.nsWindow, "setFrameOrigin:", nsPoint{X: vf.Origin.X - 50, Y: vf.Origin.Y + 40})
		left = get()
		send(w.nsWindow, "setFrameOrigin:", f.Origin)
	})
	if (shown != vis{0, 0, 320, 240, true}) {
		t.Errorf("on screen: %+v", shown)
	}
	if (below != vis{0, 0, 320, 140, true}) {
		t.Errorf("bottom off screen: %+v", below)
	}
	if (left != vis{50, 0, 270, 240, true}) {
		t.Errorf("left off screen: %+v", left)
	}
}

func TestGUIPointerEvents(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi pointer", Width: 300, Height: 200}, rec)
	onMain(t, func() {
		postToWindow(w, mouseEvent(w, evLeftDown, 50, 60, flagShift, 1))
		postToWindow(w, mouseEvent(w, evLeftDragged, 55, 64, 0, 0))
		postToWindow(w, mouseEvent(w, evLeftUp, 55, 64, 0, 1))
		postToWindow(w, mouseEvent(w, evLeftDown, 55, 64, 0, 2))
		postToWindow(w, mouseEvent(w, evLeftUp, 55, 64, 0, 2))
		postToWindow(w, mouseEvent(w, evRightDown, 10, 190, flagCommand, 1))
		postToWindow(w, mouseEvent(w, evRightUp, 10, 190, 0, 1))
		// Deliver moved/exited to the view directly: AppKit routes real
		// ones through the tracking area.
		send(w.view, "mouseMoved:", mouseEvent(w, evMouseMoved, 120, 30, 0, 0))
		send(w.view, "mouseExited:", mouseEvent(w, evMouseMoved, 400, 30, 0, 0))
	})
	want := []platform.PointerEvent{
		{Phase: platform.PointerDown, Primary: true, X: 50, Y: 60, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Clicks: 1, Mods: platform.ModShift},
		{Phase: platform.PointerMove, Primary: true, X: 55, Y: 64, Button: platform.PointerButtonNone, Buttons: platform.PointerButtonsPrimary},
		{Phase: platform.PointerUp, Primary: true, X: 55, Y: 64, Button: platform.PointerButtonPrimary, Buttons: 0, Clicks: 1},
		{Phase: platform.PointerDown, Primary: true, X: 55, Y: 64, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Clicks: 2},
		{Phase: platform.PointerUp, Primary: true, X: 55, Y: 64, Button: platform.PointerButtonPrimary, Buttons: 0, Clicks: 2},
		{Phase: platform.PointerDown, Primary: true, X: 10, Y: 190, Button: platform.PointerButtonSecondary, Buttons: platform.PointerButtonsSecondary, Clicks: 1, Mods: platform.ModCmd},
		{Phase: platform.PointerUp, Primary: true, X: 10, Y: 190, Button: platform.PointerButtonSecondary, Buttons: 0, Clicks: 1},
		{Phase: platform.PointerMove, Primary: true, X: 120, Y: 30, Button: platform.PointerButtonNone, Buttons: 0},
		{Phase: platform.PointerLeave, Primary: true, X: 400, Y: 30, Button: platform.PointerButtonNone, Buttons: 0},
	}
	rec.get(func() {
		if len(rec.pointers) != len(want) {
			t.Fatalf("got %d pointer events: %+v", len(rec.pointers), rec.pointers)
		}
		for i := range want {
			g := rec.pointers[i]
			if g.Phase != want[i].Phase || g.Primary != want[i].Primary || !approx(g.X, want[i].X) || !approx(g.Y, want[i].Y) || g.Button != want[i].Button || g.Buttons != want[i].Buttons || g.Clicks != want[i].Clicks || g.Mods != want[i].Mods {
				t.Errorf("event %d = %+v, want %+v", i, g, want[i])
			}
		}
	})
}

var (
	cgScrollOnce   sync.Once
	cgCreateScroll func(source uintptr, units uint32, count uint32, w1, w2, w3 int32) uintptr
	cgSetField     func(event uintptr, field uint32, value int64)
	cgSetFlags     func(event uintptr, flags uint64)
	cfRelease      func(uintptr)
)

func loadScrollEvents() {
	cgScrollOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		purego.RegisterLibFunc(&cgCreateScroll, cg, "CGEventCreateScrollWheelEvent2")
		purego.RegisterLibFunc(&cgSetField, cg, "CGEventSetIntegerValueField")
		purego.RegisterLibFunc(&cgSetFlags, cg, "CGEventSetFlags")
		cf, err := purego.Dlopen(pathCF, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
	})
}

func scrollEvent(t *testing.T, pixels bool, dy, dx int32) objc.ID {
	loadScrollEvents()
	units := uint32(1) // kCGScrollEventUnitLine
	if pixels {
		units = 0
	}
	cgEv := cgCreateScroll(0, units, 2, dy, dx, 0)
	if cgEv == 0 {
		panic("CGEventCreateScrollWheelEvent2 failed")
	}
	ev := send(class("NSEvent"), "eventWithCGEvent:", cgEv)
	cfRelease(cgEv)
	return ev
}

func TestGUIScroll(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi scroll", Width: 300, Height: 200, Hidden: true}, rec)
	var nsDY [2]float64
	var precise [2]bool
	var scrolledDown, scrollViewMoved bool
	var scrollView, scrollDoc objc.ID
	var scrollBefore float64
	onMain(t, func() {
		for i, pixels := range []bool{true, false} {
			ev := scrollEvent(t, pixels, -6, 0)
			nsDY[i] = msgF64(ev, sel("scrollingDeltaY"))
			precise[i] = sendBool(ev, "hasPreciseScrollingDeltas")
			send(w.view, "scrollWheel:", ev)
		}
		// Semantic check: feed the same pixel event to an NSScrollView
		// showing the top of a tall flipped document and observe which way
		// AppKit itself scrolls.
		sv := send(send(class("NSScrollView"), "alloc"), "initWithFrame:", nsRect{Size: nsSize{W: 200, H: 100}})
		doc := send(send(objc.ID(clsView), "alloc"), "initWithFrame:", nsRect{Size: nsSize{W: 200, H: 2000}})
		send(sv, "setDocumentView:", doc)
		send(sv, "setHasVerticalScroller:", true)
		send(w.view, "addSubview:", sv)
		scrollView = sv
		scrollDoc = doc
		scrollBefore = msgRect(send(sv, "contentView"), sel("bounds")).Origin.Y
		send(sv, "scrollWheel:", scrollEvent(t, true, -6, 0))
	})
	// NSScrollView may apply the delta asynchronously (responsive scrolling).
	deadline := time.Now().Add(time.Second)
	for !scrollViewMoved && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		onMain(t, func() {
			after := msgRect(send(scrollView, "contentView"), sel("bounds")).Origin.Y
			scrollViewMoved = after != scrollBefore
			scrolledDown = after > scrollBefore // flipped document: larger y = further down
		})
	}
	onMain(t, func() {
		send(scrollView, "removeFromSuperview")
		send(scrollDoc, "release")
		send(scrollView, "release")
	})
	var scrolls []platform.ScrollEvent
	rec.get(func() { scrolls = append(scrolls, rec.scrolls...) })
	if len(scrolls) != 2 {
		t.Fatalf("got %d scroll events: %+v", len(scrolls), scrolls)
	}
	if !precise[0] || !scrolls[0].Precise || !approx(scrolls[0].DY, float32(-nsDY[0])) || scrolls[0].DY == 0 {
		t.Errorf("pixel scroll: NSEvent dy=%v precise=%v -> %+v", nsDY[0], precise[0], scrolls[0])
	}
	if precise[1] || scrolls[1].Precise || !approx(scrolls[1].DY, float32(-nsDY[1]*lineScrollPixels)) || scrolls[1].DY == 0 {
		t.Errorf("line scroll: NSEvent dy=%v precise=%v -> %+v", nsDY[1], precise[1], scrolls[1])
	}
	if !scrollViewMoved {
		t.Errorf("NSScrollView did not move within 1s (initial y=%v, pixel delta=%v)", scrollBefore, nsDY[0])
	} else if scrolledDown != (scrolls[0].DY > 0) {
		t.Errorf("sign mismatch: NSScrollView scrolled down=%v but DY=%v", scrolledDown, scrolls[0].DY)
	} else {
		t.Logf("direction cross-check: NSScrollView scrolled down=%v, DY=%v", scrolledDown, scrolls[0].DY)
	}
}

// gestureScroll is a pixel scroll event of a trackpad gesture: dy with a
// CGScrollPhase or a CGMomentumScrollPhase, and CGEventFlags.
func gestureScroll(dy int32, phase, momentum int64, flags uint64) objc.ID {
	loadScrollEvents()
	cgEv := cgCreateScroll(0, 0, 1, dy, 0, 0) // kCGScrollEventUnitPixel
	if cgEv == 0 {
		panic("CGEventCreateScrollWheelEvent2 failed")
	}
	cgSetField(cgEv, 99, phase)     // kCGScrollWheelEventScrollPhase
	cgSetField(cgEv, 123, momentum) // kCGScrollWheelEventMomentumPhase
	cgSetFlags(cgEv, flags)
	ev := send(class("NSEvent"), "eventWithCGEvent:", cgEv)
	cfRelease(cgEv)
	return ev
}

// TestGUIScrollGesture sends AppKit a two-finger scroll with momentum while
// Command is held, as a zoomable view gets it: the phases come through in
// order and every event carries the modifier.
func TestGUIScrollGesture(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi scroll gesture", Width: 300, Height: 200, Hidden: true}, rec)
	const command = 1 << 20 // kCGEventFlagMaskCommand
	steps := []struct {
		dy              int32
		phase, momentum int64
		want            platform.ScrollPhase
	}{
		{0, 1, 0, platform.ScrollBegin},       // kCGScrollPhaseBegan
		{-6, 2, 0, platform.ScrollUpdate},     // kCGScrollPhaseChanged
		{0, 4, 0, platform.ScrollEnd},         // kCGScrollPhaseEnded
		{-3, 0, 1, platform.ScrollMomentum},   // kCGMomentumScrollPhaseBegin
		{-2, 0, 2, platform.ScrollMomentum},   // kCGMomentumScrollPhaseContinue
		{0, 0, 3, platform.ScrollMomentumEnd}, // kCGMomentumScrollPhaseEnd
	}
	onMain(t, func() {
		for _, s := range steps {
			ev := gestureScroll(s.dy, s.phase, s.momentum, command)
			t.Logf("dy %d: NSEvent phase %#x momentumPhase %#x", s.dy, uint64(send(ev, "phase")), uint64(send(ev, "momentumPhase")))
			send(w.view, "scrollWheel:", ev)
		}
	})
	var scrolls []platform.ScrollEvent
	rec.get(func() { scrolls = append(scrolls, rec.scrolls...) })
	if len(scrolls) != len(steps) {
		t.Fatalf("got %d scroll events, want %d: %+v", len(scrolls), len(steps), scrolls)
	}
	for i, s := range steps {
		e := scrolls[i]
		if e.Phase != s.want || e.Mods != platform.ModCmd || !e.Precise || (e.DY != 0) != (s.dy != 0) {
			t.Errorf("event %d = %+v, want phase %v with Cmd and a delta iff dy %d", i, e, s.want, s.dy)
		}
	}
}

func TestGUIKeyEvents(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi keys", Width: 300, Height: 200, Hidden: true}, rec)
	onMain(t, func() {
		send(w.nsWindow, "makeFirstResponder:", w.view)
		postToWindow(w, keyEvent(t, w, evKeyDown, 0, "a", 0, false))
		postToWindow(w, keyEvent(t, w, evKeyUp, 0, "a", 0, false))
		postToWindow(w, keyEvent(t, w, evKeyDown, 18, "!", flagShift, true))
		postToWindow(w, keyEvent(t, w, evKeyDown, 40, "˚", flagOption, false))
		postToWindow(w, keyEvent(t, w, evKeyDown, 123, "\uF702", 0, false))
		postToWindow(w, keyEvent(t, w, evKeyDown, 36, "\r", 0, false))
		postToWindow(w, keyEvent(t, w, evKeyDown, 7, "x", flagControl, false))
		postToWindow(w, keyEvent(t, w, evFlags, 56, "", flagShift, false))
		postToWindow(w, keyEvent(t, w, evFlags, 56, "", 0, false))
	})
	want := []platform.KeyEvent{
		{Down: true, Key: "a", Text: "a", TextInputCandidate: true},
		{Down: false, Key: "a"},
		{Down: true, Key: "1", Text: "!", Mods: platform.ModShift, Repeat: true, TextInputCandidate: true},
		{Down: true, Key: "k", Text: "˚", Mods: platform.ModAlt, TextInputCandidate: true},
		{Down: true, Key: "left"},
		{Down: true, Key: "enter"},
		{Down: true, Key: "x", Text: "x", Mods: platform.ModCtrl},
		{Down: true, Key: "shift", Mods: platform.ModShift},
		{Down: false, Key: "shift"},
	}
	rec.get(func() {
		if len(rec.keys) != len(want) {
			t.Fatalf("got %d key events: %+v", len(rec.keys), rec.keys)
		}
		for i := range want {
			if rec.keys[i] != want[i] {
				t.Errorf("key %d = %+v, want %+v", i, rec.keys[i], want[i])
			}
		}
		// Unconsumed printable keys without Cmd/Ctrl become Text.
		if strings.Join(rec.texts, "|") != "a|!|˚" {
			t.Errorf("texts = %q", rec.texts)
		}
	})
	// Consumed keys produce no Text.
	rec.get(func() { rec.consumeKeys = true; rec.texts = nil })
	onMain(t, func() { postToWindow(w, keyEvent(t, w, evKeyDown, 11, "b", 0, false)) })
	rec.get(func() {
		if len(rec.texts) != 0 {
			t.Errorf("consumed key produced text %q", rec.texts)
		}
	})
}

// Run-loop wakeup counting (kCFRunLoopAfterWaiting) to prove the idle loop
// sleeps instead of polling.
var (
	observerOnce    sync.Once
	observerCreate  func(alloc uintptr, activities uint64, repeats bool, order int64, callout uintptr, ctx uintptr) uintptr
	observerAdd     func(rl, obs, mode uintptr)
	observerInval   func(obs uintptr)
	cfCopyDesc      func(cf uintptr) uintptr
	observerWakeups atomic.Int64
	observerCB      uintptr
)

func TestGUIPostWakeups(t *testing.T) {
	testexcl.Exclusive(t)
	requireGUI(t)
	// FIFO from many goroutines, each run on the main thread.
	const producers, per = 8, 50
	var mu sync.Mutex
	seen := map[int][]int{}
	offMain := 0
	var wg sync.WaitGroup
	done := make(chan struct{})
	var count atomic.Int64
	for p := 0; p < producers; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				gui.Post(func() {
					mu.Lock()
					seen[p] = append(seen[p], i)
					if !isMainThread() {
						offMain++
					}
					mu.Unlock()
					if count.Add(1) == producers*per {
						close(done)
					}
				})
			}
		}(p)
	}
	wg.Wait()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("posted functions did not all run")
	}
	mu.Lock()
	for p, got := range seen {
		for i, v := range got {
			if v != i {
				t.Fatalf("producer %d out of order: %v", p, got)
			}
		}
	}
	if offMain != 0 {
		t.Fatalf("%d posted functions ran off the main thread", offMain)
	}
	mu.Unlock()

	// Idle: count run-loop wakeups while nothing is posted or requested.
	observerOnce.Do(func() {
		cf, err := purego.Dlopen(pathCF, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		purego.RegisterLibFunc(&observerCreate, cf, "CFRunLoopObserverCreate")
		purego.RegisterLibFunc(&observerAdd, cf, "CFRunLoopAddObserver")
		purego.RegisterLibFunc(&observerInval, cf, "CFRunLoopObserverInvalidate")
		purego.RegisterLibFunc(&cfCopyDesc, cf, "CFCopyDescription")
		observerCB = purego.NewCallback(func(obs uintptr, activity uint64, info uintptr) { observerWakeups.Add(1) })
	})
	var obs uintptr
	onMain(t, func() {
		obs = observerCreate(0, 1<<6, true, 0, observerCB, 0) // kCFRunLoopAfterWaiting
		observerAdd(gui.mainLoop, obs, kCFRunLoopCommonModes)
	})
	var buckets []int64
	for i := 0; i < 8; i++ {
		observerWakeups.Store(0)
		time.Sleep(250 * time.Millisecond)
		buckets = append(buckets, observerWakeups.Load())
	}
	t.Logf("wakeups per 250ms: %v", buckets)
	// Polling wakes the loop in every period; software injected into all
	// processes (seen locally: an endpoint agent's run-loop tap) causes
	// occasional bursts. Count the quietest of the last four periods,
	// doubled to a 500ms figure.
	idle := 2 * min(buckets[4], buckets[5], buckets[6], buckets[7])
	// One Post after the idle period: measure wake latency.
	start := time.Now()
	woke := make(chan time.Duration, 1)
	gui.Post(func() { woke <- time.Since(start) })
	var latency time.Duration
	select {
	case latency = <-woke:
	case <-time.After(2 * time.Second):
		t.Fatal("Post did not wake the idle loop")
	}
	onMain(t, func() { observerInval(obs) })
	// The first buckets include the burst above and window-close
	// animations of earlier tests; the settled tail must not keep waking.
	t.Logf("settled idle run-loop wakeups in 500ms: %d; Post wake latency: %v", idle, latency)
	if idle > 5 && os.Getenv("CI") != "" {
		// GitHub's macOS runners wake every process's main loop ~200 times
		// a second through Mach port sources (window server, text services);
		// their run loop shows no timer of ours due sooner than 1.8s. Local
		// runs keep the strict check.
		t.Logf("CI: %d idle wakeups in 500ms, not checked", idle)
	} else if idle > 5 {
		// The main run loop's description lists its sources and timers
		// (with fire dates), which tells what keeps waking it.
		var desc string
		onMain(t, func() {
			d := cfCopyDesc(uintptr(gui.mainLoop))
			desc = goString(objc.ID(d))
			send(objc.ID(d), "release")
		})
		t.Errorf("run loop woke %d times in 500ms while idle (polling?); main run loop:\n%s", idle, desc)
	}
	if latency > 200*time.Millisecond {
		t.Errorf("Post wake latency %v", latency)
	}
}

func testFrames(t *testing.T, timer bool) {
	rec := &recorder{}
	onMain(t, func() { forceTimerFrames = timer })
	w := openWindow(t, platform.WindowOptions{Title: "ambi frames", Width: 200, Height: 120, Hidden: timer}, rec)
	onMain(t, func() { forceTimerFrames = false })
	var usesLink bool
	onMain(t, func() { usesLink = w.link != 0 })
	if usesLink == timer {
		t.Fatalf("display link in use = %v, want %v", usesLink, !timer)
	}
	frames := func() (n int) { rec.get(func() { n = rec.frames }); return }
	settleFrames(t, rec)

	// Coalescing: three requests, one frame.
	onMain(t, func() { w.RequestFrame(); w.RequestFrame(); w.RequestFrame() })
	deadline := time.Now().Add(3 * time.Second)
	for frames() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if frames() == 0 {
		var visible bool
		onMain(t, func() {
			visible = uint64(send(w.nsWindow, "occlusionState"))&(1<<1) != 0
		})
		if !visible {
			t.Skip("window is occluded (display asleep or screen locked); display-driven frames cannot fire")
		}
		t.Fatal("RequestFrame produced no Frame")
	}
	time.Sleep(150 * time.Millisecond)
	if n := frames(); n != 1 {
		var key, active, occluded bool
		onMain(t, func() {
			key = sendBool(w.nsWindow, "isKeyWindow")
			active = sendBool(send(class("NSApplication"), "sharedApplication"), "isActive")
			occluded = w.occluded()
		})
		t.Fatalf("coalesced requests produced %d frames (key=%v appActive=%v occluded=%v)", n, key, active, occluded)
	}
	if usesLink {
		var paused bool
		onMain(t, func() { paused = sendBool(w.link, "isPaused") })
		if !paused {
			t.Error("display link still running with no frame requested")
		}
	}
	// Continuous: the handler re-requests until 10 frames, then stops.
	rec.get(func() {
		rec.frames = 0
		rec.onFrame = func() {
			var n int
			rec.get(func() { n = rec.frames })
			if n < 10 {
				w.RequestFrame()
			}
		}
	})
	start := time.Now()
	onMain(t, w.RequestFrame)
	waitFor(t, "10 frames", 5*time.Second, func() bool { return frames() >= 10 })
	elapsed := time.Since(start)
	time.Sleep(200 * time.Millisecond)
	if n := frames(); n != 10 {
		t.Fatalf("frames kept coming after requests stopped: %d", n)
	}
	t.Logf("10 chained frames in %v (timer=%v)", elapsed, timer)
	if usesLink {
		var paused bool
		onMain(t, func() { paused = sendBool(w.link, "isPaused") })
		if !paused {
			t.Error("display link not paused after requests stopped")
		}
	}
	// A pending request never fires after Close.
	onMain(t, func() { w.RequestFrame(); w.Close() })
	time.Sleep(100 * time.Millisecond)
	rec.get(func() {
		if rec.closed != 1 || rec.afterClose != 0 {
			t.Errorf("closed=%d events after close=%d", rec.closed, rec.afterClose)
		}
	})
}

func TestGUIRequestFrameDisplayLink(t *testing.T) {
	requireVisibleGUI(t)
	testFrames(t, false)
}

func TestGUIRequestFrameTimerFallback(t *testing.T) {
	requireGUI(t)
	testFrames(t, true)
}

// TestGUIFrameTiming measures continuous display link frames on this Mac
// (ADR-021 2.4, D1084). Its log tells whether frames already run at the
// display's full rate (8.3 ms on ProMotion) without
// preferredFrameRateRange, and how far ahead the predicted Targets are.
func TestGUIFrameTiming(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi frame timing", Width: 300, Height: 200}, rec)
	var usesLink bool
	onMain(t, func() { usesLink = w.link != 0 })
	if !usesLink {
		t.Skip("no view display link (macOS < 14)")
	}
	settleFrames(t, rec)

	const n = 240
	var calls []time.Time
	var infos []platform.FrameInfo
	var sawVisible, sawLinkTick bool
	count := func() (k int) { rec.get(func() { k = len(calls) }); return }
	rec.get(func() {
		rec.onFrame = func() {
			now := time.Now()
			vis := !w.occluded()
			link := w.linkFiring
			var k int
			rec.get(func() {
				calls, infos = append(calls, now), append(infos, rec.info)
				sawVisible = sawVisible || vis
				sawLinkTick = sawLinkTick || link
				k = len(calls)
			})
			if k < n {
				w.RequestFrame()
			}
		}
	})
	onMain(t, func() {
		vis := !w.occluded()
		rec.get(func() { sawVisible = sawVisible || vis })
		w.RequestFrame()
	})
	deadline := time.Now().Add(3 * time.Second)
	for count() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if count() == 0 {
		var occluded, vis, link bool
		onMain(t, func() { occluded = w.occluded() })
		rec.get(func() { vis, link = sawVisible, sawLinkTick })
		if !vis && !link && occluded {
			t.Skip("window remained occluded with no display link ticks (display asleep or screen locked); display-driven frames cannot fire")
		}
		t.Fatal("RequestFrame produced no Frame")
	}
	waitFor(t, "timed frames", 20*time.Second, func() bool { return count() >= n })
	rec.get(func() { rec.onFrame = nil })

	median := func(d []time.Duration) time.Duration {
		if len(d) == 0 {
			return 0
		}
		d = slices.Clone(d)
		slices.Sort(d)
		return d[len(d)/2]
	}
	var callSteps, targetSteps, intervals, ahead []time.Duration
	predicted, decreasing := 0, 0
	var prev time.Time
	for i, info := range infos[:n] {
		if i > 0 {
			callSteps = append(callSteps, calls[i].Sub(calls[i-1]))
		}
		if info.Target.IsZero() {
			continue
		}
		predicted++
		intervals = append(intervals, info.Interval)
		ahead = append(ahead, info.Target.Sub(calls[i]))
		if !prev.IsZero() {
			if info.Target.Before(prev) {
				decreasing++
			}
			targetSteps = append(targetSteps, info.Target.Sub(prev))
		}
		prev = info.Target
	}
	mc := median(callSteps)
	t.Logf("%d frames: median callback interval %v (%.1f Hz), median Target step %v, median Interval %v",
		n, mc, float64(time.Second)/float64(mc), median(targetSteps), median(intervals))
	if len(ahead) > 0 {
		slices.Sort(ahead)
		t.Logf("Target ahead of the callback: median %v, min %v, max %v", median(ahead), ahead[0], ahead[len(ahead)-1])
		if median(ahead) <= 0 {
			t.Errorf("Targets are mostly before their callbacks (median %v)", median(ahead))
		}
	}
	if predicted == 0 {
		var endOccluded, vis, link bool
		onMain(t, func() { endOccluded = w.occluded() })
		rec.get(func() { vis, link = sawVisible, sawLinkTick })
		if !vis && !link && endOccluded {
			t.Skip("window stayed continuously occluded with zero display link ticks (display asleep or screen locked); fallback timer frames carry no Target")
		}
	}
	if predicted < n*9/10 {
		t.Errorf("only %d of %d display link frames carry a Target", predicted, n)
	}
	if decreasing > 0 {
		t.Errorf("Target went back %d times", decreasing)
	}
}

func TestGUIResizeDeliversFrameSynchronously(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi live resize", Width: 200, Height: 150, Resizable: true, Hidden: true}, rec)
	rec.get(func() { rec.onResized = func() { w.RequestFrame() } })
	var frames int
	onMain(t, func() {
		send(w.nsWindow, "setContentSize:", nsSize{W: 260, H: 170})
		rec.get(func() { frames = rec.frames }) // still inside the same UI turn
	})
	if frames != 1 {
		t.Fatalf("Resized+RequestFrame produced %d synchronous frames, want 1", frames)
	}
}

func TestGUICloseFlows(t *testing.T) {
	requireGUI(t)
	// Programmatic Close: Closed exactly once, repeated Close is a no-op.
	rec := &recorder{}
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi close", Hidden: true}, rec)
		if err != nil {
			panic(err)
		}
		w = pw.(*window)
		w.Close()
		w.Close()
	})
	onMain(t, func() {}) // let the deferred release run
	rec.get(func() {
		if rec.closed != 1 || rec.closeReqs != 0 {
			t.Errorf("Close: closed=%d closeRequests=%d", rec.closed, rec.closeReqs)
		}
	})
	onMain(t, func() {
		if w.nsWindow != 0 || w.view != 0 {
			panic("native objects not released after close")
		}
		for _, m := range []map[objc.ID]*window{viewWindows, delegateWindows} {
			for _, v := range m {
				if v == w {
					panic("closed window still registered")
				}
			}
		}
		w.Close() // after release: still a no-op
		w.RequestFrame()
		w.SetTitle("x")
	})

	// User close (performClose:) asks CloseRequested; refusal keeps it.
	rec2 := &recorder{}
	w2 := openWindow(t, platform.WindowOptions{Title: "ambi close request", Hidden: true}, rec2)
	onMain(t, func() { send(w2.nsWindow, "performClose:", objc.ID(0)) })
	rec2.get(func() {
		if rec2.closeReqs != 1 || rec2.closed != 0 {
			t.Errorf("refused close: requests=%d closed=%d", rec2.closeReqs, rec2.closed)
		}
	})
	rec2.get(func() { rec2.allowClose = true })
	onMain(t, func() { send(w2.nsWindow, "performClose:", objc.ID(0)) })
	onMain(t, func() {})
	rec2.get(func() {
		if rec2.closeReqs != 2 || rec2.closed != 1 || rec2.afterClose != 0 {
			t.Errorf("accepted close: requests=%d closed=%d after=%d", rec2.closeReqs, rec2.closed, rec2.afterClose)
		}
	})
}

func waitForKeyWindow(t *testing.T, w *window) {
	t.Helper()
	waitFor(t, "the test window to become key", 3*time.Second, func() (key bool) {
		onMain(t, func() { key = sendBool(w.nsWindow, "isKeyWindow") })
		return key
	})
}

func TestGUIFocusNotificationsDeduplicated(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi focus notifications", Hidden: true}, rec)
	onMain(t, func() {
		center := send(class("NSNotificationCenter"), "defaultCenter")
		post := func(name string) {
			send(center, "postNotificationName:object:", nsString(name), w.nsWindow)
		}
		post("NSWindowDidBecomeKeyNotification")
		post("NSWindowDidBecomeKeyNotification")
		post("NSWindowDidResignKeyNotification")
	})
	rec.get(func() {
		if !slices.Equal(rec.focus, []bool{true, false}) {
			t.Errorf("focus reports = %v, want [true false]", rec.focus)
		}
	})
}

func TestGUIFocusChanged(t *testing.T) {
	requireVisibleGUI(t)
	rec1, rec2 := &recorder{}, &recorder{}
	w1 := openWindow(t, platform.WindowOptions{Title: "ambi focus 1"}, rec1)
	waitForKeyWindow(t, w1)
	w2 := openWindow(t, platform.WindowOptions{Title: "ambi focus 2"}, rec2)
	waitForKeyWindow(t, w2)
	rec1.get(func() {
		if len(rec1.focus) < 2 || !rec1.focus[0] || rec1.focus[len(rec1.focus)-1] {
			t.Errorf("window 1 focus = %v, want [true ... false]", rec1.focus)
		}
	})
	rec2.get(func() {
		if len(rec2.focus) == 0 || !rec2.focus[len(rec2.focus)-1] {
			t.Errorf("window 2 focus = %v, want [... true]", rec2.focus)
		}
	})
	onMain(t, func() { send(w1.nsWindow, "makeKeyAndOrderFront:", objc.ID(0)) })
	waitForKeyWindow(t, w1)
	rec1.get(func() {
		if len(rec1.focus) < 3 || !rec1.focus[len(rec1.focus)-1] {
			t.Errorf("window 1 did not regain focus: %v", rec1.focus)
		}
	})
	rec2.get(func() {
		if len(rec2.focus) < 2 || rec2.focus[len(rec2.focus)-1] {
			t.Errorf("window 2 did not lose focus: %v", rec2.focus)
		}
	})
}

func TestGUIClipboard(t *testing.T) {
	requireGUI(t)
	// A private named pasteboard keeps the user's clipboard untouched.
	var pb objc.ID
	onMain(t, func() {
		name := fmt.Sprintf("dev.ambi.test.%d", os.Getpid())
		pb = send(class("NSPasteboard"), "pasteboardWithName:", nsString(name))
		send(pb, "retain")
		gui.pasteboard = func() objc.ID { return pb }
	})
	defer onMain(t, func() {
		gui.pasteboard = func() objc.ID { return send(class("NSPasteboard"), "generalPasteboard") }
		send(pb, "releaseGlobally")
		send(pb, "release")
	})
	const text = "ambi ✓ 剪贴板\nline2"
	var got string
	var ok, emptyOK bool
	onMain(t, func() {
		send(pb, "clearContents")
		_, emptyOK = gui.ReadClipboard()
		gui.WriteClipboard(text)
		got, ok = gui.ReadClipboard()
	})
	if emptyOK {
		t.Error("empty pasteboard reported a string")
	}
	if !ok || got != text {
		t.Fatalf("clipboard round trip = %q, %v", got, ok)
	}
}

func axArray(arr objc.ID) []objc.ID {
	n := int(send(arr, "count"))
	out := make([]objc.ID, n)
	for i := range out {
		out[i] = send(arr, "objectAtIndex:", uint64(i))
	}
	return out
}

func TestGUIAccessibility(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax", Width: 300, Height: 200, Hidden: true}, rec)
	tree := &platform.AXNode{ID: "root", Role: "window", Label: "Todo", Children: []*platform.AXNode{
		{ID: "add", Role: "button", Label: "Add", X: 10, Y: 20, W: 80, H: 24, Checked: -1, Actions: []string{"press", "focus"}},
		{ID: "done", Role: "checkbox", Label: "Done", X: 10, Y: 50, W: 80, H: 20, Checked: 1, Actions: []string{"toggle", "focus"}},
		{ID: "title", Role: "statictext", Label: "Hello", X: 100, Y: 20, W: 100, H: 20, Checked: -1},
		{ID: "items", Role: "list", Label: "Items", X: 0, Y: 80, W: 300, H: 100, Checked: -1, Children: []*platform.AXNode{
			{ID: "items/1", Role: "row", Label: "Milk", X: 0, Y: 80, W: 300, H: 20, Checked: -1, Selected: true, Actions: []string{"press"}},
			{ID: "items/2", Role: "row", Label: "Eggs", X: 0, Y: 100, W: 300, H: 20, Checked: -1, Disabled: true, Actions: []string{"press"}},
		}},
	}}
	type info struct {
		id, role, label string
		frame           nsRect
		children        int
	}
	var top []info
	var rows []info
	var label string
	var expectFrame nsRect
	var checkValue int64
	var pressOK, disabledPressOK bool
	onMain(t, func() {
		w.SetAccessibility(tree)
		read := func(el objc.ID) info {
			return info{
				id:       goString(send(el, "accessibilityIdentifier")),
				role:     goString(send(el, "accessibilityRole")),
				label:    goString(send(el, "accessibilityLabel")),
				frame:    msgRect(el, sel("accessibilityFrame")),
				children: int(send(send(el, "accessibilityChildren"), "count")),
			}
		}
		readName := func(el objc.ID, useTitle bool) string {
			if useTitle {
				return goString(send(el, "accessibilityTitle"))
			}
			return goString(send(el, "accessibilityLabel"))
		}
		kids := axArray(send(w.view, "accessibilityChildren"))
		label = goString(send(w.view, "accessibilityLabel"))
		for i, el := range kids {
			r := read(el)
			switch i {
			case 0, 1:
				r.label = readName(el, true)
			case 2:
				if r.label != "" {
					panic("statictext duplicated fallback value into accessibilityLabel: " + r.label)
				}
				r.label = goString(send(el, "accessibilityValue"))
			}
			top = append(top, r)
		}
		if len(kids) == 4 {
			for _, el := range axArray(send(kids[3], "accessibilityChildren")) {
				rows = append(rows, read(el))
				if send(el, "accessibilityParent") != kids[3] {
					panic("row parent is not the list")
				}
			}
			checkValue = int64(send(send(kids[1], "accessibilityValue"), "integerValue"))
			// Press only enqueues: no handler call inside the AX callback.
			pressOK = sendBool(kids[0], "accessibilityPerformPress")
			rec.get(func() {
				if len(rec.axActions) != 0 {
					panic("AXAction ran synchronously inside the AX callback")
				}
			})
			sendBool(kids[1], "accessibilityPerformPress")
			send(kids[0], "setAccessibilityFocused:", true)
			rowEls := axArray(send(kids[3], "accessibilityChildren"))
			disabledPressOK = sendBool(rowEls[1], "accessibilityPerformPress")
		}
		inWin := msgConvRect(w.view, sel("convertRect:toView:"), nsRect{Origin: nsPoint{X: 10, Y: 20}, Size: nsSize{W: 80, H: 24}}, 0)
		expectFrame = msgRectToRect(w.nsWindow, sel("convertRectToScreen:"), inWin)
	})
	if label != "Todo" || len(top) != 4 {
		t.Fatalf("content view label %q children %+v", label, top)
	}
	wantTop := []info{{"add", "AXButton", "Add", nsRect{}, 0}, {"done", "AXCheckBox", "Done", nsRect{}, 0},
		{"title", "AXStaticText", "Hello", nsRect{}, 0}, {"items", "AXList", "Items", nsRect{}, 2}}
	for i, want := range wantTop {
		g := top[i]
		if g.id != want.id || g.role != want.role || g.label != want.label || g.children != want.children {
			t.Errorf("element %d = %+v, want %+v", i, g, want)
		}
	}
	if len(rows) != 2 || rows[0].role != "AXRow" || rows[1].label != "Eggs" {
		t.Errorf("rows = %+v", rows)
	}
	if top[0].frame != expectFrame {
		t.Errorf("button frame %+v, want screen rect %+v", top[0].frame, expectFrame)
	}
	// Screen coordinates are bottom-left based: the y-flip must place a
	// lower element (larger top-left y) at a smaller screen y.
	if !(top[1].frame.Origin.Y < top[0].frame.Origin.Y) {
		t.Errorf("screen y not flipped: button %+v checkbox %+v", top[0].frame, top[1].frame)
	}
	if checkValue != 1 {
		t.Errorf("checkbox AXValue = %d", checkValue)
	}
	if !pressOK || disabledPressOK {
		t.Errorf("press accepted=%v, disabled press accepted=%v", pressOK, disabledPressOK)
	}
	waitFor(t, "AX actions", 2*time.Second, func() (ok bool) {
		rec.get(func() { ok = len(rec.axActions) >= 3 })
		return
	})
	rec.get(func() {
		if strings.Join(rec.axActions, ",") != "add:press,done:toggle,add:focus" {
			t.Errorf("AX actions = %v", rec.axActions)
		}
	})
	// Republish: element identity is reused, removed nodes retire, and
	// frames follow window moves. Published trees are read-only: the
	// changed node is a new one.
	var sameElement bool
	var count int
	var newLabel string
	var moved, expected nsRect
	onMain(t, func() {
		before := axArray(send(w.view, "accessibilityChildren"))[0]
		add := *tree.Children[0]
		add.Label = "Add item"
		tree = &platform.AXNode{ID: "root", Role: "window", Label: "Todo", Children: []*platform.AXNode{&add}}
		w.SetAccessibility(tree)
		after := axArray(send(w.view, "accessibilityChildren"))
		count = len(after)
		sameElement = after[0] == before
		newLabel = goString(send(after[0], "accessibilityTitle"))
		f := msgRect(w.nsWindow, sel("frame"))
		send(w.nsWindow, "setFrameOrigin:", nsPoint{X: f.Origin.X + 30, Y: f.Origin.Y - 20})
		moved = msgRect(after[0], sel("accessibilityFrame"))
		inWin := msgConvRect(w.view, sel("convertRect:toView:"), nsRect{Origin: nsPoint{X: 10, Y: 20}, Size: nsSize{W: 80, H: 24}}, 0)
		expected = msgRectToRect(w.nsWindow, sel("convertRectToScreen:"), inWin)
		axRegistry.Lock()
		n := len(axRegistry.m)
		axRegistry.Unlock()
		if n < 1 {
			panic("registry empty")
		}
	})
	if count != 1 || !sameElement || newLabel != "Add item" {
		t.Errorf("republish: count=%d sameElement=%v label=%q", count, sameElement, newLabel)
	}
	if moved != expected {
		t.Errorf("frame after move %+v, want %+v", moved, expected)
	}
}

// TestGUIAccessibilitySlider checks a range control: a number value
// between published bounds, and increment and decrement enqueued as
// actions only on the adjustable element.
func TestGUIAccessibilitySlider(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax slider", Width: 300, Height: 200, Hidden: true}, rec)
	low, high := 0.0, 10.0
	slider := &platform.AXNode{ID: "volume", Role: "slider", Label: "Volume", Value: "2.5", Min: &low, Max: &high,
		X: 10, Y: 20, W: 200, H: 20, Checked: -1, Actions: []string{"focus", "set_value", "increment", "decrement"}}
	button := &platform.AXNode{ID: "ok", Role: "button", Label: "OK", X: 10, Y: 50, W: 80, H: 24, Checked: -1,
		Actions: []string{"press", "focus"}}
	type numbers struct {
		isNumber                bool
		value, minimum, maximum string
	}
	read := func(el objc.ID) numbers {
		v := send(el, "accessibilityValue")
		return numbers{
			isNumber: sendBool(v, "isKindOfClass:", class("NSNumber")),
			value:    goString(send(v, "stringValue")),
			minimum:  goString(send(send(el, "accessibilityMinValue"), "stringValue")),
			maximum:  goString(send(send(el, "accessibilityMaxValue"), "stringValue")),
		}
	}
	var first, second numbers
	var incremented, decremented, buttonSteps, sameElement, disabledStep bool
	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{slider, button}})
		kids := axArray(send(w.view, "accessibilityChildren"))
		if len(kids) != 2 {
			panic("want 2 elements")
		}
		first = read(kids[0])
		incremented = sendBool(kids[0], "accessibilityPerformIncrement")
		decremented = sendBool(kids[0], "accessibilityPerformDecrement")
		// AppKit can supply a fallback selector even on elements that
		// don't advertise AXIncrement. Check whether we override it.
		step := sel("accessibilityPerformIncrement")
		buttonSteps = send(kids[1], "methodForSelector:", step) != send(class("NSAccessibilityElement"), "instanceMethodForSelector:", step)

		// Republished with a new value and range: the same element.
		changed := *slider
		low2 := 1.0
		changed.Value, changed.Min, changed.Max = "4", &low2, nil
		w.SetAccessibility(&platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{&changed, button}})
		after := axArray(send(w.view, "accessibilityChildren"))
		sameElement = after[0] == kids[0]
		second = read(after[0])
	})
	waitFor(t, "AX actions", 2*time.Second, func() (ok bool) {
		rec.get(func() { ok = len(rec.axActions) >= 2 })
		return
	})
	onMain(t, func() {
		disabled := *slider
		low2 := 1.0
		disabled.Value, disabled.Min, disabled.Max = "4", &low2, nil
		disabled.Disabled = true
		w.SetAccessibility(&platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{&disabled, button}})
		disabledStep = sendBool(axArray(send(w.view, "accessibilityChildren"))[0], "accessibilityPerformIncrement")
	})
	if want := (numbers{true, "2.5", "0", "10"}); first != want {
		t.Errorf("slider = %+v, want %+v", first, want)
	}
	if want := (numbers{true, "4", "1", ""}); second != want || !sameElement {
		t.Errorf("republished slider = %+v (same element %v), want %+v", second, sameElement, want)
	}
	if !incremented || !decremented || buttonSteps || disabledStep {
		t.Errorf("increment %v, decrement %v, button steps %v, disabled step %v", incremented, decremented, buttonSteps, disabledStep)
	}
	rec.get(func() {
		if got := strings.Join(rec.axActions, ","); got != "volume:increment,volume:decrement" {
			t.Errorf("AX actions = %v", got)
		}
	})
}

func TestGUIMenus(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "Menu test", Hidden: true}, &recorder{})
	defer onMain(t, func() { gui.SetMenus(nil, nil) })
	var selected []string
	var keyEq string
	var mask uint64
	var roleAction objc.SEL
	var enabled, disabledEnabled bool
	onMain(t, func() {
		gui.SetMenus([]platform.Menu{
			{Title: "App", Role: platform.MenuRoleApplication, Items: []platform.MenuItem{
				{Title: "About App", Role: platform.MenuItemRoleAbout},
				{Separator: true},
				{Title: "Services", Role: platform.MenuItemRoleServices},
				{Separator: true},
				{Title: "Hide App", Key: "mod-h", Role: platform.MenuItemRoleHide},
				{Title: "Hide Others", Key: "mod-alt-h", Role: platform.MenuItemRoleHideOthers},
				{Title: "Show All", Role: platform.MenuItemRoleShowAll},
				{Separator: true},
				{Title: "Quit App", Key: "mod-q", Role: platform.MenuItemRoleQuit},
			}},
			{Title: "File", Items: []platform.MenuItem{
				{ID: "file.new", Title: "New", Key: "mod-shift-n"},
				{Separator: true},
				{ID: "file.locked", Title: "Locked", Disabled: true, Key: "cmd-2"},
				{ID: "file.box.on", Title: "Wrap", Kind: platform.MenuItemCheckbox, Checked: true},
				{ID: "file.box.off", Title: "Grid", Kind: platform.MenuItemCheckbox},
				{ID: "file.radio.on", Title: "All", Kind: platform.MenuItemRadio, Checked: true},
				{ID: "file.radio.off", Title: "Active", Kind: platform.MenuItemRadio},
			}},
			{Title: "Edit", Role: platform.MenuRoleEdit, Items: []platform.MenuItem{
				{Title: "Undo", Key: "mod-z", Role: platform.MenuItemRoleUndo},
				{Title: "Copy Text", Key: "mod-c", Role: platform.MenuItemRoleCopy},
				{Title: "Paste", Key: "mod-v", Role: platform.MenuItemRolePaste},
			}},
			{Title: "Window", Role: platform.MenuRoleWindow, Items: []platform.MenuItem{
				{Title: "Close Window", Key: "mod-w", Role: platform.MenuItemRoleCloseWindow},
				{Title: "Bring All to Front", Role: platform.MenuItemRoleBringAllToFront},
				{Title: "Enter Full Screen", Key: "ctrl-cmd-f", Role: platform.MenuItemRoleFullScreen},
			}},
		}, func(id string) { selected = append(selected, id) })
		mainMenu := send(gui.nsApp, "mainMenu")
		if n := int(send(mainMenu, "numberOfItems")); n != 4 {
			panic(fmt.Sprintf("main menu has %d items, want app+File+Edit+Window", n))
		}
		win := send(send(mainMenu, "itemAtIndex:", int64(3)), "submenu")
		if send(gui.nsApp, "windowsMenu") != win {
			panic("Window menu is not the windows menu")
		}
		for _, selector := range []string{"performClose:", "arrangeInFront:", "toggleFullScreen:"} {
			var found int
			for i := int64(0); i < int64(send(win, "numberOfItems")); i++ {
				item := send(win, "itemAtIndex:", i)
				if objc.SEL(send(item, "action")) != sel(selector) {
					continue
				}
				if selector != "toggleFullScreen:" || (goString(send(item, "keyEquivalent")) == "f" &&
					uint64(send(item, "keyEquivalentModifierMask")) == flagControl|flagCommand) {
					found++
				}
			}
			if found != 1 {
				t.Errorf("Window menu has %d entries for %s, want one", found, selector)
			}
		}
		appMenu := send(send(mainMenu, "itemAtIndex:", int64(0)), "submenu")
		checkGUIAppMenu(t, appMenu, []string{
			"orderFrontStandardAboutPanel:", "-", "Services", "-", "hide:", "hideOtherApplications:",
			"unhideAllApplications:", "-", "terminate:",
		})
		if send(send(appMenu, "itemAtIndex:", int64(0)), "target") != 0 {
			t.Error("standard About item has an explicit target")
		}
		if send(gui.nsApp, "helpMenu") != 0 {
			t.Error("registered a Help menu without a user Help menu")
		}
		file := send(send(mainMenu, "itemAtIndex:", int64(1)), "submenu")
		item := send(file, "itemAtIndex:", int64(0))
		keyEq = goString(send(item, "keyEquivalent"))
		mask = uint64(send(item, "keyEquivalentModifierMask"))
		send(file, "update")
		enabled = sendBool(item, "isEnabled")
		disabled := send(file, "itemAtIndex:", int64(2))
		disabledEnabled = sendBool(disabled, "isEnabled")
		if goString(send(disabled, "keyEquivalent")) != "2" ||
			!sendBool(mainMenu, "performKeyEquivalent:", keyEvent(t, w, evKeyDown, 19, "2", flagCommand, false)) {
			t.Error("disabled item did not keep and consume Command+2")
		}
		send(file, "performActionForItemAtIndex:", int64(0))
		send(file, "performActionForItemAtIndex:", int64(2)) // disabled: ignored
		for _, tc := range []struct {
			idx   int64
			state int64
		}{
			{0, 0},
			{3, controlStateOn},
			{4, 0},
			{5, controlStateOn},
			{6, 0},
		} {
			if got := int64(send(send(file, "itemAtIndex:", tc.idx), "state")); got != tc.state {
				t.Errorf("File item %d state = %d, want %d", tc.idx, got, tc.state)
			}
		}
		send(file, "performActionForItemAtIndex:", int64(3))
		send(file, "performActionForItemAtIndex:", int64(5))
		edit := send(send(mainMenu, "itemAtIndex:", int64(2)), "submenu")
		roleAction = objc.SEL(send(send(edit, "itemAtIndex:", int64(1)), "action"))
		if goString(send(send(edit, "itemAtIndex:", int64(1)), "title")) != "Copy Text" {
			panic("role item title")
		}
	})
	if strings.Join(selected, ",") != "file.new,file.box.on,file.radio.on" {
		t.Errorf("onSelect calls = %v", selected)
	}
	// Shift is carried by the capital letter (AppKit ignores the Shift bit
	// for printable key equivalents).
	if keyEq != "N" || mask != flagCommand {
		t.Errorf("key equivalent %q mask %#x", keyEq, mask)
	}
	if !enabled || disabledEnabled {
		t.Errorf("validation: enabled=%v disabledItemEnabled=%v", enabled, disabledEnabled)
	}
	if roleAction != sel("copy:") {
		t.Errorf("Copy selector = %v", roleAction)
	}
}

// checkGUIAppMenu checks the visible group boundaries and standard actions.
func checkGUIAppMenu(t *testing.T, menu objc.ID, want []string) {
	t.Helper()
	if got := int(send(menu, "numberOfItems")); got != len(want) {
		t.Errorf("app menu has %d entries, want %d", got, len(want))
		return
	}
	for i, expected := range want {
		item := send(menu, "itemAtIndex:", int64(i))
		switch {
		case expected == "-":
			if !sendBool(item, "isSeparatorItem") {
				t.Errorf("app menu index %d is not a separator", i)
			}
		case expected == "Services" || expected == "服务":
			if goString(send(item, "title")) != expected || send(item, "submenu") == 0 ||
				send(item, "submenu") != send(gui.nsApp, "servicesMenu") {
				t.Errorf("Services item title %q submenu %#x; registered submenu %#x",
					goString(send(item, "title")), send(item, "submenu"), send(gui.nsApp, "servicesMenu"))
			}
		default:
			if got := objc.SEL(send(item, "action")); got != sel(expected) {
				t.Errorf("app menu index %d action = %v, want %s", i, got, expected)
			}
		}
	}
}

func TestGUIApplicationMenuRoles(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "Application menu test", Hidden: true}, &recorder{})
	defer onMain(t, func() { gui.SetMenus(nil, nil) })
	var selected []string
	onMain(t, func() {
		gui.SetMenus([]platform.Menu{
			{Title: "应用", Role: platform.MenuRoleApplication, Items: []platform.MenuItem{
				{ID: "roles.about", Role: platform.MenuItemRoleAbout, Title: "关于自定义", Checked: true, Key: "mod-9"},
				{Separator: true},
				{ID: "roles.settings", Role: platform.MenuItemRoleSettings, Title: "偏好设置…", Key: "mod-,"},
				{Separator: true},
				{Role: platform.MenuItemRoleServices, Title: "服务"},
				{Separator: true},
				{Role: platform.MenuItemRoleHide, Title: "隐藏", Key: "mod-h"},
				{Role: platform.MenuItemRoleHideOthers, Title: "隐藏其他", Key: "mod-alt-h"},
				{Role: platform.MenuItemRoleShowAll, Title: "全部显示"},
				{Separator: true},
				{ID: "roles.quit", Role: platform.MenuItemRoleQuit, Title: "自定义退出", Key: "mod-q"},
			}},
			{Title: "文件", Items: []platform.MenuItem{
				{Separator: true}, {ID: "file.one", Title: "新建", Key: "mod-n"},
				{Separator: true}, {Separator: true}, {ID: "file.two", Title: "保存"}, {Separator: true},
			}},
			{Title: "窗口", Role: platform.MenuRoleWindow, Items: []platform.MenuItem{
				{Role: platform.MenuItemRoleMinimize, Title: "最小化", Key: "mod-m"},
			}},
			{Title: "帮助", Role: platform.MenuRoleHelp},
		}, func(id string) { selected = append(selected, id) })
		main := send(gui.nsApp, "mainMenu")
		if n := int(send(main, "numberOfItems")); n != 4 {
			t.Errorf("main menu has %d titles, want 4", n)
			return
		}
		for i, title := range []string{"文件", "窗口", "帮助"} {
			if got := goString(send(send(main, "itemAtIndex:", int64(i+1)), "title")); got != title {
				t.Errorf("main menu index %d = %q, want %q", i+1, got, title)
			}
		}
		file := send(send(main, "itemAtIndex:", int64(1)), "submenu")
		if n := int(send(file, "numberOfItems")); n != 3 ||
			!sendBool(send(file, "itemAtIndex:", int64(1)), "isSeparatorItem") {
			t.Errorf("File separators were not cleaned up, %d items", n)
		}
		win := send(send(main, "itemAtIndex:", int64(2)), "submenu")
		if send(gui.nsApp, "windowsMenu") != win {
			t.Error("localized Window menu was not registered with AppKit")
		}
		help := send(send(main, "itemAtIndex:", int64(3)), "submenu")
		if send(gui.nsApp, "helpMenu") != help || send(help, "numberOfItems") != 0 {
			t.Error("empty localized Help menu was not retained and registered with AppKit")
		}
		appMenu := send(send(main, "itemAtIndex:", int64(0)), "submenu")
		checkGUIAppMenu(t, appMenu, []string{
			"ambiMenuItemSelected:", "-", "ambiMenuItemSelected:", "-", "服务", "-",
			"hide:", "hideOtherApplications:", "unhideAllApplications:", "-", "ambiMenuItemSelected:",
		})
		about, settings := send(appMenu, "itemAtIndex:", int64(0)), send(appMenu, "itemAtIndex:", int64(2))
		if goString(send(about, "title")) != "关于自定义" || int64(send(about, "state")) != controlStateOn ||
			goString(send(about, "keyEquivalent")) != "9" || goString(send(settings, "title")) != "偏好设置…" ||
			goString(send(settings, "keyEquivalent")) != "," {
			t.Error("app role items lost title, key equivalent or checked state")
		}
		send(appMenu, "performActionForItemAtIndex:", int64(0))
		if !sendBool(main, "performKeyEquivalent:", keyEvent(t, w, evKeyDown, 43, ",", flagCommand, false)) {
			t.Error("Settings key equivalent was not handled")
		}
		send(appMenu, "performActionForItemAtIndex:", int64(10))

		// English titles without MenuRole must not trigger heuristic registration,
		// and disabled standard role items route through ambiMenuItemSelected: for validation.
		gui.SetMenus([]platform.Menu{
			{Title: "Window", Items: []platform.MenuItem{
				{ID: "disabled", Title: "Disabled Quit", Role: platform.MenuItemRoleQuit, Key: "mod-,", Disabled: true},
			}},
			{Title: "Help"},
		}, func(id string) { selected = append(selected, id) })
		main = send(gui.nsApp, "mainMenu")
		winMenu := send(send(main, "itemAtIndex:", int64(0)), "submenu")
		disabledQuit := send(winMenu, "itemAtIndex:", int64(0))
		send(winMenu, "update")
		if sendBool(disabledQuit, "isEnabled") || goString(send(disabledQuit, "keyEquivalent")) != "," ||
			!sendBool(main, "performKeyEquivalent:", keyEvent(t, w, evKeyDown, 43, ",", flagCommand, false)) {
			t.Error("disabled role item did not keep its disabled state and shortcut")
		}
		// AppKit ignores setWindowsMenu:nil once set, so verify the plain-titled
		// "Window" submenu itself was not registered as NSApp.windowsMenu.
		if send(gui.nsApp, "helpMenu") != 0 || send(gui.nsApp, "windowsMenu") == winMenu {
			t.Errorf("English titles without MenuRole registered helpMenu=%#x windowsMenu=%#x (winMenu=%#x)",
				send(gui.nsApp, "helpMenu"), send(gui.nsApp, "windowsMenu"), winMenu)
		}
	})
	if !slices.Equal(selected, []string{"roles.about", "roles.settings", "roles.quit"}) {
		t.Errorf("selected IDs = %v", selected)
	}
}

func TestGUISubmenus(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "Submenu test", Hidden: true}, &recorder{})
	var selected []string
	onMain(t, func() {
		gui.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{
			{Title: "Recent", Items: []platform.MenuItem{
				{ID: "recent.open", Title: "Open", Checked: true, Key: "cmd-1"},
				{ID: "recent.locked", Title: "Locked", Disabled: true, Key: "cmd-2"},
			}},
			{Title: "Unavailable", Disabled: true, Items: []platform.MenuItem{
				{ID: "unavailable.item", Title: "Hidden", Disabled: true, Key: "cmd-3"},
			}},
			{Title: "Empty", Disabled: true, Items: []platform.MenuItem{}},
		}}}, func(id string) { selected = append(selected, id) })
		mainMenu := send(gui.nsApp, "mainMenu")
		file := send(send(mainMenu, "itemAtIndex:", int64(0)), "submenu")
		send(file, "update")
		for i, want := range []struct {
			title string
			count int
		}{{"Recent", 2}, {"Unavailable", 1}, {"Empty", 0}} {
			item := send(file, "itemAtIndex:", int64(i))
			sub := send(item, "submenu")
			if sub == 0 || int(send(sub, "numberOfItems")) != want.count ||
				goString(send(sub, "title")) != want.title || goString(send(item, "keyEquivalent")) != "" {
				t.Errorf("submenu %q has incorrect title, contents or parent key equivalent", want.title)
			}
			if enabled := sendBool(item, "isEnabled"); enabled != (i == 0) {
				t.Errorf("parent %q enabled after update = %v", want.title, enabled)
			}
			if i > 1 {
				continue
			}
			send(sub, "update")
			first := send(sub, "itemAtIndex:", int64(0))
			if sendBool(first, "isEnabled") != (i == 0) {
				t.Errorf("%q first child has incorrect enabled state", want.title)
			}
			if i == 0 {
				locked := send(sub, "itemAtIndex:", int64(1))
				if int64(send(first, "state")) != controlStateOn || sendBool(locked, "isEnabled") ||
					goString(send(locked, "keyEquivalent")) != "2" {
					t.Error("Recent children have incorrect checked state, enabled state or key equivalent")
				}
				send(sub, "performActionForItemAtIndex:", int64(0))
				send(sub, "performActionForItemAtIndex:", int64(1))
			} else if goString(send(first, "keyEquivalent")) != "3" {
				t.Error("child of disabled parent lost its key equivalent")
			}
		}
		for i, key := range []string{"1", "2", "3"} {
			ev := keyEvent(t, w, evKeyDown, [...]uint16{18, 19, 20}[i], key, flagCommand, false)
			if !sendBool(mainMenu, "performKeyEquivalent:", ev) {
				t.Errorf("Command+%s was not consumed", key)
			}
		}
		gui.SetMenus(nil, nil)
	})
	if !slices.Equal(selected, []string{"recent.open", "recent.open"}) {
		t.Errorf("selected IDs = %v", selected)
	}
}

func TestGUIMenuTrackingReplacement(t *testing.T) {
	requireGUI(t)
	var oldMain objc.ID
	var selected []string
	setMenu := func(id string) {
		gui.SetMenus([]platform.Menu{{Title: id, Items: []platform.MenuItem{
			{ID: id, Title: id},
		}}}, func(item string) { selected = append(selected, id+":"+item) })
	}
	onMain(t, func() {
		setMenu("Original")
		oldMain = send(gui.nsApp, "mainMenu")
		original := send(send(oldMain, "itemAtIndex:", int64(0)), "submenu")
		center := send(class("NSNotificationCenter"), "defaultCenter")
		// Exercise the observers with AppKit notifications without relying
		// on the system menu bar having input focus during the test run.
		send(center, "postNotificationName:object:", nsString("NSMenuDidBeginTrackingNotification"), original)
		if gui.menu.tracking {
			t.Error("tracking a popup must not defer changes to the main menu")
		}
		send(center, "postNotificationName:object:", nsString("NSMenuDidBeginTrackingNotification"), oldMain)
		setMenu("Intermediate")
		setMenu("Latest")
		send(center, "postNotificationName:object:", nsString("NSMenuDidEndTrackingNotification"), oldMain)
		if send(gui.nsApp, "mainMenu") != oldMain {
			t.Error("SetMenus replaced the menu before AppKit finished dispatching its action")
		}
		send(original, "performActionForItemAtIndex:", int64(0))
	})
	waitFor(t, "deferred menu replacement", 2*time.Second, func() bool {
		var installed bool
		onMain(t, func() { installed = send(gui.nsApp, "mainMenu") != oldMain })
		return installed
	})
	onMain(t, func() {
		mainMenu := send(gui.nsApp, "mainMenu")
		menu := send(send(mainMenu, "itemAtIndex:", int64(0)), "submenu")
		send(menu, "performActionForItemAtIndex:", int64(0))
		gui.SetMenus(nil, nil)
	})
	if !slices.Equal(selected, []string{"Original:Original", "Latest:Latest"}) {
		t.Errorf("tracking callbacks = %v", selected)
	}
}

func TestGUIOpenFilesCancel(t *testing.T) {
	requireVisibleGUI(t)
	type result struct {
		paths []string
		err   error
		main  bool
	}
	results := make(chan result, 1)
	var shown bool
	onMain(t, func() {
		gui.OpenFiles(nil, platform.OpenOptions{Title: "ambi test", Multiple: true, AllowedSuffixes: []string{".log", "txt"}},
			func(paths []string, err error) { results <- result{paths, err, isMainThread()} })
		shown = gui.activeFilePanel(0) != 0
	})
	if !shown {
		t.Fatal("open panel not shown")
	}
	time.Sleep(300 * time.Millisecond)
	onMain(t, func() {
		if p := gui.activeFilePanel(0); p != 0 {
			send(p, "cancel:", objc.ID(0))
		}
	})
	select {
	case r := <-results:
		if r.paths != nil || r.err != nil || !r.main {
			t.Errorf("cancel result = %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OpenFiles completion did not run after cancel")
	}
}

type saveResult struct {
	path string
	err  error
	main bool
}

// showSavePanel calls SaveFile for a .csv file in a new temporary
// directory (symlinks resolved) and returns the directory and the result
// channel.
func showSavePanel(t *testing.T, name string) (string, chan saveResult) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan saveResult, 1)
	onMain(t, func() {
		gui.SaveFile(nil, platform.SaveOptions{Title: "ambi test", Name: name, Directory: dir, AllowedSuffixes: []string{".csv"}},
			func(path string, err error) { results <- saveResult{path, err, isMainThread()} })
	})
	return dir, results
}

// waitSave waits for the SaveFile completion; on timeout it cancels the
// panel so later tests can show one.
func waitSave(t *testing.T, results chan saveResult, timeout time.Duration) saveResult {
	t.Helper()
	select {
	case r := <-results:
		return r
	case <-time.After(timeout):
		onMain(t, func() {
			if p := gui.activeFilePanel(0); p != 0 {
				send(p, "cancel:", objc.ID(0))
			}
		})
		t.Fatalf("SaveFile completion did not run within %v", timeout)
	}
	return saveResult{}
}

// SaveFile shows an NSSavePanel with the proposed name and directory,
// refuses a second file panel, and returns "" on cancel. The save panel
// runs out of process and does not implement ok:, so accepting it is
// covered by TestGUISaveFileInteractive.
func TestGUISaveFile(t *testing.T) {
	requireVisibleGUI(t)
	dir, results := showSavePanel(t, "export.csv")
	var isSave, isOpen bool
	var name, panelDir string
	onMain(t, func() {
		if p := gui.activeFilePanel(0); p != 0 {
			isSave = sendBool(p, "isKindOfClass:", class("NSSavePanel"))
			isOpen = sendBool(p, "isKindOfClass:", class("NSOpenPanel"))
			name = goString(send(p, "nameFieldStringValue"))
			panelDir = goString(send(send(p, "directoryURL"), "path"))
		}
	})
	if !isSave || isOpen {
		t.Fatalf("save panel not shown (save %v, open %v)", isSave, isOpen)
	}
	if real, err := filepath.EvalSymlinks(panelDir); err == nil {
		panelDir = real
	}
	if name != "export.csv" || panelDir != dir {
		t.Errorf("panel name %q in %q, want export.csv in %q", name, panelDir, dir)
	}
	busy := make(chan error, 1)
	onMain(t, func() {
		gui.OpenFiles(nil, platform.OpenOptions{}, func(paths []string, err error) { busy <- err })
	})
	select {
	case err := <-busy:
		if err == nil {
			t.Error("OpenFiles while the save panel is shown: no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OpenFiles completion did not run while the save panel was shown")
	}
	time.Sleep(300 * time.Millisecond)
	onMain(t, func() {
		if p := gui.activeFilePanel(0); p != 0 {
			send(p, "cancel:", objc.ID(0))
		}
	})
	if r := waitSave(t, results, 5*time.Second); r.path != "" || r.err != nil || !r.main {
		t.Errorf("cancel result = %+v", r)
	}
}

// TestGUISaveFileInteractive needs a person to press Save (Return) in the
// panel, which proposes "export": the result is the path with the allowed
// suffix appended, and no file is created.
func TestGUISaveFileInteractive(t *testing.T) {
	requireVisibleGUI(t)
	if os.Getenv("AMBI_GUI_INTERACTIVE") != "1" {
		t.Skip("set AMBI_GUI_INTERACTIVE=1 and press Save in the panel")
	}
	dir, results := showSavePanel(t, "export")
	t.Log("press Save in the panel")
	r := waitSave(t, results, time.Minute)
	if real, err := filepath.EvalSymlinks(filepath.Dir(r.path)); err == nil {
		r.path = filepath.Join(real, filepath.Base(r.path))
	}
	if want := filepath.Join(dir, "export.csv"); r.path != want || r.err != nil || !r.main {
		t.Errorf("save result = %+v, want %s", r, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "export.csv")); !os.IsNotExist(err) {
		t.Errorf("SaveFile created the file (stat: %v)", err)
	}
}

func TestGUICursorTitleMotion(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi misc", Width: 200, Height: 100, MinWidth: 150, MinHeight: 80, Hidden: true}, rec)
	var title string
	var minSize nsSize
	onMain(t, func() {
		for _, c := range []platform.Cursor{platform.CursorPointer, platform.CursorText, platform.CursorResizeEW, platform.CursorResizeNS,
			platform.CursorGrab, platform.CursorGrabbing, platform.CursorDefault} {
			w.SetCursor(c)
		}
		w.SetTitle("ambi ✓ 标题")
		title = goString(send(w.nsWindow, "title"))
		minSize = msgSize(w.nsWindow, sel("contentMinSize"))
		_ = gui.MotionMode(false)
	})
	if title != "ambi ✓ 标题" {
		t.Errorf("title = %q", title)
	}
	if minSize != (nsSize{W: 150, H: 80}) {
		t.Errorf("contentMinSize = %+v", minSize)
	}
}

func TestGUIMainThreadAssertions(t *testing.T) {
	requireGUI(t)
	defer func() {
		if recover() == nil {
			t.Error("ReadClipboard off the main thread did not panic")
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	gui.ReadClipboard()
}

func TestMainThreadDispatchGuard(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	liveEnqueue := func(work func()) {
		if gui != nil {
			gui.Post(work)
			return
		}
		nonGUIMainQueue <- work
	}
	liveLabel := "non-GUI main thread"
	if gui != nil {
		liveLabel = "UI thread"
	}

	runCaptured := func(dead *atomic.Bool, enqueue func(func()), timeout time.Duration, label string, fn func()) *fakeTB {
		t.Helper()
		tb := &fakeTB{}
		func() {
			defer func() {
				r := recover()
				if r == nil {
					return
				}
				if _, ok := r.(fakeTBStop); !ok {
					panic(r)
				}
			}()
			dispatchMain(tb, dead, enqueue, timeout, false, label, fn)
		}()
		return tb
	}

	assertPumpAlive := func(stage string) {
		t.Helper()
		var alive bool
		onAnyMain(t, func() { alive = true })
		if !alive {
			t.Fatalf("%s: main-thread pump did not execute follow-up closure", stage)
		}
	}

	// 1. Normal return branch.
	var ran bool
	tb := runCaptured(&mainPumpDead, liveEnqueue, 5*time.Second, liveLabel, func() {
		ran = true
	})
	if !ran || tb.fataled {
		t.Fatalf("normal branch: ran=%v fataled=%v msg=%q", ran, tb.fataled, tb.msg)
	}

	// 2. mainFatalf and mainFail sentinel branches keep the pump alive.
	if got := (mainAbort{msg: "sentinel-msg"}).String(); got != "sentinel-msg" {
		t.Fatalf("mainAbort.String() = %q, want %q", got, "sentinel-msg")
	}
	callerLine := func() int {
		_, _, ln, _ := runtime.Caller(1)
		return ln
	}
	var wantLine int
	tb = runCaptured(&mainPumpDead, liveEnqueue, 5*time.Second, liveLabel, func() {
		wantLine = callerLine() + 1
		mainFatalf("formatted %s=%d", "x", 7)
	})
	wantMsg := fmt.Sprintf("gui_darwin_test.go:%d: formatted x=7", wantLine)
	if !tb.fataled || tb.msg != wantMsg || strings.Contains(tb.msg, "panic on") {
		t.Fatalf("mainFatalf branch: fataled=%v msg=%q, want %q", tb.fataled, tb.msg, wantMsg)
	}
	assertPumpAlive("after mainFatalf")

	tb = runCaptured(&mainPumpDead, liveEnqueue, 5*time.Second, liveLabel, func() {
		wantLine = callerLine() + 1
		mainFail("plain", "-", 42)
	})
	wantMsg = fmt.Sprintf("gui_darwin_test.go:%d: plain-42", wantLine)
	if !tb.fataled || tb.msg != wantMsg || strings.Contains(tb.msg, "panic on") {
		t.Fatalf("mainFail branch: fataled=%v msg=%q, want %q", tb.fataled, tb.msg, wantMsg)
	}
	assertPumpAlive("after mainFail")

	// 2b. Reentrant onAnyMain inside an outer main-thread closure executes inline
	// without deadlocking and propagates mainAbort to the outermost dispatchMain.
	tb = runCaptured(&mainPumpDead, liveEnqueue, 5*time.Second, liveLabel, func() {
		onAnyMain(t, func() {
			wantLine = callerLine() + 1
			mainFatalf("reentrant %d", 99)
		})
	})
	wantMsg = fmt.Sprintf("gui_darwin_test.go:%d: reentrant 99", wantLine)
	if !tb.fataled || tb.msg != wantMsg || strings.Contains(tb.msg, "panic on") || strings.Contains(tb.msg, "timed out") {
		t.Fatalf("reentrant onAnyMain branch: fataled=%v msg=%q, want %q", tb.fataled, tb.msg, wantMsg)
	}
	assertPumpAlive("after reentrant onAnyMain mainFatalf")

	// 3. Unexpected panic branches (ordinary value and nil panic) keep the pump alive.
	tb = runCaptured(&mainPumpDead, liveEnqueue, 5*time.Second, liveLabel, func() {
		panic("unexpected-boom")
	})
	if !tb.fataled || !strings.Contains(tb.msg, "panic on "+liveLabel) || !strings.Contains(tb.msg, "unexpected-boom") {
		t.Fatalf("panic branch: fataled=%v msg=%q", tb.fataled, tb.msg)
	}
	assertPumpAlive("after panic")

	tb = runCaptured(&mainPumpDead, liveEnqueue, 5*time.Second, liveLabel, func() {
		triggerPanic := func(v any) { panic(v) }
		triggerPanic(nil)
	})
	if !tb.fataled || !strings.Contains(tb.msg, "panic on "+liveLabel) || !strings.Contains(tb.msg, "panic called with nil argument") {
		t.Fatalf("panic(nil) branch: fataled=%v msg=%q", tb.fataled, tb.msg)
	}
	assertPumpAlive("after panic(nil)")

	// 4. runtime.Goexit capture and dead-pump fail-fast fuse on an isolated worker.
	var dead atomic.Bool
	workerCh := make(chan func(), 1)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		work := <-workerCh
		work()
	}()
	enqueued := 0
	oneShotEnqueue := func(work func()) {
		enqueued++
		workerCh <- work
	}
	tb = &fakeTB{}
	func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			if _, ok := r.(fakeTBStop); !ok {
				panic(r)
			}
		}()
		dispatchMain(tb, &dead, oneShotEnqueue, 5*time.Second, false, "isolated worker", func() {
			runtime.Goexit()
		})
	}()
	<-workerDone
	if !tb.fataled || !dead.Load() || !strings.Contains(tb.msg, "runtime.Goexit") {
		t.Fatalf("goexit branch: fataled=%v dead=%v msg=%q", tb.fataled, dead.Load(), tb.msg)
	}
	if enqueued != 1 {
		t.Fatalf("goexit branch enqueued %d times, want 1", enqueued)
	}

	start := time.Now()
	tb = runCaptured(&dead, oneShotEnqueue, 5*time.Second, "isolated worker", func() {
		t.Error("unreachable closure ran after Goexit fuse tripped")
	})
	elapsed := time.Since(start)
	if !tb.fataled || enqueued != 1 || elapsed >= 100*time.Millisecond || !strings.Contains(tb.msg, "already exited via runtime.Goexit") {
		t.Fatalf("dead-fuse branch: fataled=%v enqueued=%d elapsed=%v msg=%q", tb.fataled, enqueued, elapsed, tb.msg)
	}

	// 5. Timeout branch with a dropping enqueue.
	var timeoutDead atomic.Bool
	tb = &fakeTB{}
	func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			if _, ok := r.(fakeTBStop); !ok {
				panic(r)
			}
		}()
		dispatchMain(tb, &timeoutDead, func(func()) {}, 20*time.Millisecond, false, "drop worker", func() {})
	}()
	if !tb.fataled || timeoutDead.Load() || !strings.Contains(tb.msg, "timed out waiting for the drop worker") {
		t.Fatalf("timeout branch: fataled=%v dead=%v msg=%q", tb.fataled, timeoutDead.Load(), tb.msg)
	}
}
