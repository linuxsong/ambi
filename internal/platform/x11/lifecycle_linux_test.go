//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"golang.org/x/sys/unix"
)

const (
	evMapRequest             = 20
	maskSubstructureNotify   = 1 << 19
	maskSubstructureRedirect = 1 << 20
	isUnmapped               = 0 // XWindowAttributes.map_state
	isViewable               = 2
)

func (tx *testX) mapState(w uint64) int32 {
	var attrs xWindowAttributes
	if tx.x.getWindowAttributes(tx.dpy, w, &attrs) == 0 {
		return -1
	}
	return attrs.MapState
}

// waitEvent waits for an event of type typ on the test connection that
// match accepts; other events of that type are dropped.
func (tx *testX) waitEvent(typ int32, match func(*xEvent) bool) bool {
	var ev xEvent
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		tx.sync()
		for tx.x.checkTypedEvent(tx.dpy, typ, &ev) != 0 {
			if match(&ev) {
				return true
			}
		}
	}
	return false
}

// eventWindow returns the window field of an XUnmapEvent or
// XMapRequestEvent, which share the layout of XDestroyWindowEvent.
func eventWindow(ev *xEvent) uint64 { return eventAs[xDestroyWindowEvent](ev).Window }

// Hide withdraws the window: it is unmapped, the synthetic UnmapNotify a
// window manager watches for reaches the root window (ICCCM 4.1.4) and the
// server reports the lost focus. Frames are still delivered. Activate maps
// it again; each change is reported once.
func TestX11HideActivate(t *testing.T) {
	runHarness(t, func(h *harness) {
		tx := h.tx
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "hide", Width: 200, Height: 100}, r)
		tx.setFocus(tx.dpy, w.id, 2 /* RevertToParent */, 0)
		tx.sync()
		h.waitFor("FocusChanged(true)", func() bool { return slices.Equal(r.focus, []bool{true}) })
		tx.x.selectInput(tx.dpy, tx.root, maskSubstructureNotify)
		tx.sync()

		h.do(func() {
			w.Hide()
			w.Hide() // already hidden
			if !slices.Equal(r.visibility, []bool{false}) {
				t.Errorf("after Hide: visibility %v", r.visibility)
			}
		})
		h.waitFor("UnmapNotify", func() bool { return !w.isMapped() })
		if s := tx.mapState(w.id); s != isUnmapped {
			t.Errorf("hidden window: map state %d", s)
		}
		if !tx.waitEvent(evUnmapNotify, func(ev *xEvent) bool { return ev.any().SendEvent != 0 && eventWindow(ev) == w.id }) {
			t.Errorf("no synthetic UnmapNotify on the root window")
		}
		tx.x.selectInput(tx.dpy, tx.root, 0)
		h.waitFor("FocusChanged(false)", func() bool { return slices.Equal(r.focus, []bool{true, false}) },
			func() string { return fmt.Sprintf("focus %v", r.focus) })

		var frames int
		h.do(func() { frames = r.frames; w.RequestFrame() })
		h.waitFor("frame while hidden", func() bool { return r.frames > frames })

		h.do(func() {
			frames = r.frames
			w.Activate()
			w.Activate() // already shown
			if !slices.Equal(r.visibility, []bool{false, true}) {
				t.Errorf("after Activate: visibility %v", r.visibility)
			}
		})
		h.waitFor("MapNotify", func() bool { return w.isMapped() })
		if s := tx.mapState(w.id); s != isViewable {
			t.Errorf("activated window: map state %d", s)
		}
		h.waitFor("Expose frame", func() bool { return r.frames > frames })

		// Hidden windows close normally; closed ones ignore both calls.
		h.do(func() {
			w.Hide()
			w.Close()
			w.Hide()
			w.Activate()
			if !slices.Equal(r.visibility, []bool{false, true, false}) || r.closed != 1 {
				t.Errorf("hide and close: visibility %v, closed %d", r.visibility, r.closed)
			}
		})
	})
}

// A window opened with Hidden stays unmapped, and gets the frames it
// requests, until Activate shows it.
func TestX11HiddenWindow(t *testing.T) {
	runHarness(t, func(h *harness) {
		tx := h.tx
		r := &recorder{}
		var pw platform.Window
		var err error
		h.do(func() {
			pw, err = h.p.NewWindow(platform.WindowOptions{Title: "hidden", Width: 200, Height: 100, Hidden: true}, r)
		})
		if err != nil {
			h.fatalf("NewWindow: %v", err)
		}
		w := pw.(*window)
		h.do(func() {
			w.Hide() // already hidden
			w.RequestFrame()
		})
		h.waitFor("frame while hidden", func() bool { return r.frames > 0 })
		h.do(func() {
			if w.isMapped() || r.visibility != nil {
				t.Errorf("hidden window: mapped %v, visibility %v", w.isMapped(), r.visibility)
			}
		})
		if s := tx.mapState(w.id); s != isUnmapped {
			t.Errorf("hidden window: map state %d", s)
		}
		h.do(func() {
			w.Activate()
			if !slices.Equal(r.visibility, []bool{true}) {
				t.Errorf("after Activate: visibility %v", r.visibility)
			}
		})
		h.waitFor("MapNotify", func() bool { return w.isMapped() })
		if s := tx.mapState(w.id); s != isViewable {
			t.Errorf("activated window: map state %d", s)
		}
	})
}

// Activate restores an iconified window. The test server has no window
// manager, so the test plays one: it redirects the root window's
// substructure and iconifies the window by unmapping it, as window
// managers do. Activate must then send the MapRequest that returns the
// window to NormalState (ICCCM 4.1.4) and a _NET_ACTIVE_WINDOW request from
// an application; iconifying is not a visibility change.
func TestX11ActivateIconic(t *testing.T) {
	requireX11(t)
	x, err := loadXlib()
	if err != nil {
		t.Fatal(err)
	}
	wm := openTestX(t, x)
	runHarness(t, func(h *harness) {
		p := h.p
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "iconic", Width: 200, Height: 100}, r)
		wm.x.selectInput(wm.dpy, wm.root, maskSubstructureRedirect|maskSubstructureNotify)
		defer func() {
			wm.x.selectInput(wm.dpy, wm.root, 0)
			wm.sync()
		}()
		wm.x.unmapWindow(wm.dpy, w.id)
		wm.sync()
		h.waitFor("UnmapNotify", func() bool { return !w.isMapped() })

		h.do(func() { w.Activate() })
		if !wm.waitEvent(evMapRequest, func(ev *xEvent) bool { return eventWindow(ev) == w.id }) {
			h.fatalf("window manager got no MapRequest")
		}
		if !wm.waitEvent(evClientMessage, func(ev *xEvent) bool {
			m := eventAs[xClientMessageEvent](ev)
			return m.Window == w.id && m.MessageType == p.atoms.netActiveWindow && m.Data[0] == 1
		}) {
			t.Errorf("window manager got no _NET_ACTIVE_WINDOW request")
		}
		wm.x.mapWindow(wm.dpy, w.id)
		wm.sync()
		h.waitFor("MapNotify", func() bool { return w.isMapped() })
		h.do(func() {
			if r.visibility != nil {
				t.Errorf("iconify reported as visibility %v", r.visibility)
			}
		})
	})
}

// With no window manager on the test display, check the requests it would
// receive on the root window and simulate iconification by unmapping.
func TestX11MinimizeAndToggleMaximize(t *testing.T) {
	runHarness(t, func(h *harness) {
		wm := h.tx
		w := h.open(platform.WindowOptions{
			Title: "window state", Width: 200, Height: 100, Resizable: true,
			TitleBar: platform.TitleBarOverlay,
		}, &recorder{})
		h.do(func() {
			if w.TitleBarArea() != (platform.TitleBarArea{}) {
				t.Error("X11 should fall back to the standard title bar")
			}
		})
		wm.x.selectInput(wm.dpy, wm.root, maskSubstructureNotify)
		atom := func(name string) uint64 { return wm.x.internAtom(wm.dpy, name, 1) }
		type request struct {
			window, message uint64
			format          int32
			data            [5]int64
		}
		maximizeAdd := request{w.id, atom("_NET_WM_STATE"), 32, [5]int64{
			netWMStateAdd, int64(atom("_NET_WM_STATE_MAXIMIZED_VERT")), int64(atom("_NET_WM_STATE_MAXIMIZED_HORZ")), 1,
		}}
		maximizeRemove := request{w.id, atom("_NET_WM_STATE"), 32, [5]int64{
			netWMStateRemove, int64(atom("_NET_WM_STATE_MAXIMIZED_VERT")), int64(atom("_NET_WM_STATE_MAXIMIZED_HORZ")), 1,
		}}
		iconify := request{w.id, atom("WM_CHANGE_STATE"), 32, [5]int64{3}}
		check := func(fn func(), want ...request) {
			t.Helper()
			h.do(func() {
				fn()
				h.p.x.sync(h.p.dpy, 0)
			})
			wm.sync()
			var got []request
			var ev xEvent
			for wm.x.checkTypedEvent(wm.dpy, evClientMessage, &ev) != 0 {
				m := eventAs[xClientMessageEvent](&ev)
				got = append(got, request{m.Window, m.MessageType, m.Format, m.Data})
			}
			if !slices.Equal(got, want) {
				t.Errorf("window manager requests = %+v, want %+v", got, want)
			}
		}

		check(func() {
			w.ToggleMaximize()
			w.ToggleMaximize()
			w.Minimize()
		}, maximizeAdd, maximizeRemove, iconify)

		wm.x.unmapWindow(wm.dpy, w.id)
		wm.sync()
		h.waitFor("UnmapNotify", func() bool { return !w.isMapped() })
		hidden := h.open(platform.WindowOptions{Title: "hidden", Width: 200, Height: 100, Resizable: true}, &recorder{})
		check(func() {
			w.Minimize()
			w.ToggleMaximize()
			hidden.Hide()
			hidden.Minimize()
			hidden.ToggleMaximize()
		})

		fixed := h.open(platform.WindowOptions{Title: "fixed", Width: 200, Height: 100}, &recorder{})
		iconify.window = fixed.id
		check(func() {
			fixed.ToggleMaximize()
			fixed.Minimize()
		}, iconify)
	})
}

// fakeApp is a platform.AppHandler whose Terminate calls terminate and
// that records TrayAvailableChanged (on the UI thread).
type fakeApp struct {
	terminate     func()
	trayAvailable []bool
}

func (a *fakeApp) QuitRequested()               {}
func (a *fakeApp) Terminate()                   { a.terminate() }
func (a *fakeApp) Reopen(bool) bool             { return false }
func (a *fakeApp) TrayAvailableChanged(on bool) { a.trayAvailable = append(a.trayAvailable, on) }

// sigterm sends SIGTERM to this process and waits until the platform quits.
func sigterm(h *harness) {
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		h.fatalf("kill: %v", err)
	}
	for deadline := time.Now().Add(20 * time.Second); !h.p.isQuitting(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			h.fatalf("SIGTERM did not quit")
		}
	}
}

// SIGTERM calls AppHandler.Terminate on the UI thread while the windows are
// still open, then quits (also when Terminate does not); Run then returns
// and closes the windows. Without a handler it just quits.
func TestX11SIGTERM(t *testing.T) {
	r := &recorder{}
	var uiThread, termThread, terminations, closedAtTerminate int
	runHarness(t, func(h *harness) {
		h.open(platform.WindowOptions{Title: "sigterm", Width: 200, Height: 100}, r)
		h.do(func() {
			uiThread = syscall.Gettid()
			h.p.SetAppHandler(&fakeApp{terminate: func() {
				terminations++
				termThread, closedAtTerminate = syscall.Gettid(), r.closed
			}})
		})
		sigterm(h)
	})
	if terminations != 1 || termThread != uiThread || closedAtTerminate != 0 || r.closed != 1 {
		t.Errorf("Terminate: %d calls on thread %d (UI thread %d), %d windows closed before, %d after Run",
			terminations, termThread, uiThread, closedAtTerminate, r.closed)
	}

	runHarness(t, func(h *harness) {
		h.do(func() {}) // Run is active
		sigterm(h)
	})
}

// A second SIGTERM kills a process whose Terminate hangs, and once Run has
// returned SIGTERM has its default action again. Both run in a child
// process (this test binary), which the signal must kill.
func TestX11SIGTERMDefaultAction(t *testing.T) {
	requireX11(t)
	if mode := os.Getenv("AMBI_X11_SIGTERM_CHILD"); mode != "" {
		sigtermChild(t, mode)
		return
	}
	for _, mode := range []string{"hang", "returned"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestX11SIGTERMDefaultAction$")
			cmd.Env = append(os.Environ(), "AMBI_X11_SIGTERM_CHILD="+mode)
			cmd.Stderr = os.Stderr
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			lines := bufio.NewScanner(out)
			expect := func(want string) {
				t.Helper()
				for lines.Scan() {
					if lines.Text() == want {
						return
					}
				}
				t.Fatalf("child did not print %q", want)
			}
			expect("ready")
			if mode == "hang" {
				cmd.Process.Signal(syscall.SIGTERM)
				expect("terminating")
			}
			cmd.Process.Signal(syscall.SIGTERM)
			for lines.Scan() {
			}
			cmd.Wait()
			if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
				t.Errorf("child: %v, want killed by SIGTERM", cmd.ProcessState)
			}
		})
	}
}

// sigtermChild prints "ready" once SIGTERM has its final disposition for
// mode: while Run is active with a Terminate that hangs ("hang"), or after
// Run returned ("returned"). It then waits to be killed.
func sigtermChild(t *testing.T, mode string) {
	pl, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p := pl.(*plat)
	p.SetAppHandler(&fakeApp{terminate: func() {
		fmt.Println("terminating")
		time.Sleep(30 * time.Second)
	}})
	err = p.Run(func() {
		if mode == "returned" {
			p.Quit()
			return
		}
		fmt.Println("ready")
	})
	if err != nil {
		t.Fatal(err)
	}
	if mode == "returned" {
		fmt.Println("ready")
	}
	time.Sleep(30 * time.Second)
	t.Errorf("not killed by SIGTERM")
}

type shutdownCloseHandler struct {
	recorder
	onClosed func()
}

func (h *shutdownCloseHandler) Closed() {
	h.recorder.Closed()
	if h.onClosed != nil {
		h.onClosed()
	}
}

func TestX11ShutdownSafetyHoldDestroyAndAbandonedDisplay(t *testing.T) {
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	var closeDisplays, destroys int
	api := &xlibAPI{
		unmapWindow:   func(uintptr, uint64) int32 { return 0 },
		flush:         func(uintptr) int32 { return 0 },
		destroyWindow: func(uintptr, uint64) int32 { destroys++; return 0 },
		closeDisplay:  func(uintptr) int32 { closeDisplays++; return 0 },
	}
	var holdNilDuringClose bool
	p := &plat{
		x:        api,
		dpy:      1,
		helper:   99,
		pipeR:    fds[0],
		pipeW:    fds[1],
		windows:  make(map[uint64]*window),
		Services: &linuxdesktop.Services{},
	}
	var w *window
	h := &shutdownCloseHandler{onClosed: func() {
		holdNilDuringClose = w.HoldDestroy() == nil
	}}
	w = &window{p: p, id: 100, h: h}
	p.windows[w.id] = w
	p.order = []*window{w}

	var ss platform.ShutdownSafety = p
	ss.MarkRenderThreadAbandoned()
	p.shutdown()

	if !holdNilDuringClose {
		t.Fatal("HoldDestroy must return nil during X11 platform.shutdown")
	}
	if len(p.windows) != 0 {
		t.Fatalf("p.windows still has %d entries after shutdown", len(p.windows))
	}
	if destroys != 0 {
		t.Fatalf("destroyWindow count = %d while render thread abandoned, want 0", destroys)
	}
	if closeDisplays != 0 {
		t.Fatalf("closeDisplay called %d times while render thread abandoned, want 0", closeDisplays)
	}
}

func TestX11ShutdownSkipsDisplayCloseWhileRetiredWindowHoldsDestroy(t *testing.T) {
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	var closeDisplays, destroys int
	api := &xlibAPI{
		unmapWindow:   func(uintptr, uint64) int32 { return 0 },
		flush:         func(uintptr) int32 { return 0 },
		destroyWindow: func(uintptr, uint64) int32 { destroys++; return 0 },
		closeDisplay:  func(uintptr) int32 { closeDisplays++; return 0 },
	}
	p := &plat{
		x:        api,
		dpy:      1,
		helper:   99,
		pipeR:    fds[0],
		pipeW:    fds[1],
		windows:  make(map[uint64]*window),
		Services: &linuxdesktop.Services{},
	}
	w1 := &window{p: p, id: 101, h: &recorder{}}
	w2 := &window{p: p, id: 102, h: &recorder{}}
	p.windows[w1.id] = w1
	p.windows[w2.id] = w2
	p.order = []*window{w1, w2}

	rel := w1.HoldDestroy()
	if rel == nil {
		t.Fatal("HoldDestroy returned nil before shutdown")
	}
	if p.activeDestroyHolds.Load() != 1 {
		t.Fatalf("activeDestroyHolds = %d, want 1", p.activeDestroyHolds.Load())
	}
	w1.Close()

	p.shutdown()

	if closeDisplays != 0 || destroys != 0 {
		t.Fatalf("shutdown destroyed X11 resources while activeDestroyHolds=1: closeDisplay=%d destroyWindow=%d", closeDisplays, destroys)
	}
	if len(p.windows) != 0 {
		t.Fatalf("p.windows still has %d entries after shutdown", len(p.windows))
	}
	rel()
	rel()
	if p.activeDestroyHolds.Load() != 0 {
		t.Fatalf("activeDestroyHolds = %d after double release, want 0", p.activeDestroyHolds.Load())
	}
}

func TestX11ShutdownSkipsDestroyICAndUnmapDuringAbandonOrHold(t *testing.T) {
	for _, mode := range []string{"renderAbandoned", "activeDestroyHold"} {
		t.Run(mode, func(t *testing.T) {
			var fds [2]int
			if err := unix.Pipe(fds[:]); err != nil {
				t.Fatal(err)
			}
			var destroyICCalls, unmapCalls, flushCalls, destroys, closeDisplays int
			api := &xlibAPI{
				destroyIC:     func(uintptr) { destroyICCalls++ },
				unmapWindow:   func(uintptr, uint64) int32 { unmapCalls++; return 0 },
				flush:         func(uintptr) int32 { flushCalls++; return 0 },
				destroyWindow: func(uintptr, uint64) int32 { destroys++; return 0 },
				closeDisplay:  func(uintptr) int32 { closeDisplays++; return 0 },
			}
			p := &plat{
				x:        api,
				dpy:      1,
				helper:   99,
				pipeR:    fds[0],
				pipeW:    fds[1],
				windows:  make(map[uint64]*window),
				Services: &linuxdesktop.Services{},
			}
			w := &window{
				p:            p,
				id:           101,
				ic:           0x1234,
				icFocused:    true,
				spotValid:    true,
				focusPending: true,
				resetPending: true,
				spotPending:  true,
				preedit:      []rune("abc"),
				preeditDirty: true,
				h:            &recorder{},
			}
			p.windows[w.id] = w
			p.order = []*window{w}

			var rel func()
			if mode == "renderAbandoned" {
				var ss platform.ShutdownSafety = p
				ss.MarkRenderThreadAbandoned()
				w.Close()
			} else {
				holder := &window{p: p, id: 102, ic: 0x5678, h: &recorder{}}
				p.windows[holder.id] = holder
				p.order = append(p.order, holder)
				rel = holder.HoldDestroy()
				if rel == nil {
					t.Fatal("HoldDestroy returned nil before shutdown")
				}
				defer rel()
			}

			p.shutdown()

			if destroyICCalls != 0 || unmapCalls != 0 || flushCalls != 0 || destroys != 0 || closeDisplays != 0 {
				t.Fatalf("%s: unexpected Xlib calls: destroyIC=%d unmap=%d flush=%d destroyWindow=%d closeDisplay=%d",
					mode, destroyICCalls, unmapCalls, flushCalls, destroys, closeDisplays)
			}
			if w.ic != 0 || w.icFocused || w.spotValid || w.focusPending || w.resetPending || w.spotPending || len(w.preedit) != 0 {
				t.Fatalf("%s: window IC/preedit state not cleared locally: ic=%#x focused=%v spot=%v pending=%v/%v/%v preedit=%v",
					mode, w.ic, w.icFocused, w.spotValid, w.focusPending, w.resetPending, w.spotPending, w.preedit)
			}
		})
	}
}

func TestX11WindowOcclusionEventsAndWake(t *testing.T) {
	const (
		atomNetWMState       uint64 = 1001
		atomNetWMStateHidden uint64 = 1002
		atomWMState          uint64 = 1003
	)
	var netStateVals []uint64
	var icccmStateVals []uint64

	api := &xlibAPI{
		getWindowProperty: func(_ uintptr, _, prop uint64, _, _ int64, _ int32, reqType uint64, actualType *uint64, actualFormat *int32, nitems, after *uint64, data **byte) int32 {
			*after = 0
			*actualFormat = 32
			*actualType = reqType
			switch {
			case prop == atomNetWMState && reqType == xaAtom && len(netStateVals) > 0:
				*nitems = uint64(len(netStateVals))
				*data = (*byte)(unsafe.Pointer(&netStateVals[0]))
			case prop == atomWMState && reqType == atomWMState && len(icccmStateVals) > 0:
				*nitems = uint64(len(icccmStateVals))
				*data = (*byte)(unsafe.Pointer(&icccmStateVals[0]))
			default:
				*nitems = 0
				*data = nil
			}
			return 0
		},
		free: func(unsafe.Pointer) int32 { return 0 },
	}
	p := &plat{
		x:   api,
		dpy: 1,
		atoms: atoms{
			netWMState:       atomNetWMState,
			netWMStateHidden: atomNetWMStateHidden,
			wmState:          atomWMState,
		},
		windows: make(map[uint64]*window),
	}
	// Verify standard window without w.decoration still updates _NET_WM_STATE_HIDDEN and WM_STATE.
	h := &recorder{}
	w := &window{p: p, id: 77, h: h}
	h.onFrame = func() {
		if !w.Occluded() || !h.info.ContentLost {
			t.Fatalf("permit invalidation before occlusion: occluded=%v info=%+v", w.Occluded(), h.info)
		}
	}
	p.windows[w.id] = w

	if w.Occluded() {
		t.Fatal("initial unmapped window before MapNotify should not be occluded")
	}

	sendMap := func(typ int32) {
		var ev xEvent
		a := (*xAnyEvent)(unsafe.Pointer(&ev))
		a.Type = typ
		a.Window = w.id
		w.handle(&ev)
	}
	sendVisibility := func(state int32) {
		var ev xEvent
		v := (*xVisibilityEvent)(unsafe.Pointer(&ev))
		v.Type = evVisibilityNotify
		v.Window = w.id
		v.State = state
		w.handle(&ev)
	}
	sendProp := func(atom uint64) {
		var ev xEvent
		pe := (*xPropertyEvent)(unsafe.Pointer(&ev))
		pe.Type = evPropertyNotify
		pe.Window = w.id
		pe.Atom = atom
		w.handle(&ev)
	}

	sendMap(evMapNotify)
	if w.Occluded() || !w.occlusion.everMapped || !w.isMapped() {
		t.Fatalf("after MapNotify: occluded=%v everMapped=%v mapped=%v", w.Occluded(), w.occlusion.everMapped, w.isMapped())
	}

	// 1. VisibilityNotify fully obscured -> unobscured wakes frame.
	sendVisibility(visibilityFullyObscured)
	sendVisibility(visibilityFullyObscured)
	if !w.Occluded() || w.frameRequested || h.frames != 1 || len(h.visibility) != 0 {
		t.Fatalf("after VisibilityFullyObscured: occluded=%v req=%v frames=%d visibility=%v", w.Occluded(), w.frameRequested, h.frames, h.visibility)
	}
	sendVisibility(visibilityUnobscured)
	if w.Occluded() || !w.frameRequested {
		t.Fatalf("after VisibilityUnobscured: occluded=%v req=%v, want false & true", w.Occluded(), w.frameRequested)
	}
	w.frameRequested = false

	// 2. _NET_WM_STATE_HIDDEN without decoration -> cleared wakes frame.
	netStateVals = []uint64{atomNetWMStateHidden}
	sendProp(atomNetWMState)
	if !w.Occluded() || w.frameRequested {
		t.Fatalf("after _NET_WM_STATE_HIDDEN: occluded=%v req=%v", w.Occluded(), w.frameRequested)
	}
	netStateVals = nil
	sendProp(atomNetWMState)
	if w.Occluded() || !w.frameRequested {
		t.Fatalf("after clearing _NET_WM_STATE_HIDDEN: occluded=%v req=%v, want false & true", w.Occluded(), w.frameRequested)
	}
	w.frameRequested = false

	// 3. ICCCM WM_STATE IconicState -> NormalState wakes frame.
	icccmStateVals = []uint64{icccmIconicState}
	sendProp(atomWMState)
	if !w.Occluded() || w.frameRequested {
		t.Fatalf("after IconicState: occluded=%v req=%v", w.Occluded(), w.frameRequested)
	}
	icccmStateVals = []uint64{1} // NormalState
	sendProp(atomWMState)
	if w.Occluded() || !w.frameRequested {
		t.Fatalf("after NormalState: occluded=%v req=%v, want false & true", w.Occluded(), w.frameRequested)
	}
	w.frameRequested = false

	// 4. UnmapNotify after everMapped -> MapNotify clears occlusion and wakes frame.
	sendMap(evUnmapNotify)
	if !w.Occluded() || w.frameRequested {
		t.Fatalf("after UnmapNotify: occluded=%v req=%v", w.Occluded(), w.frameRequested)
	}
	sendMap(evMapNotify)
	if w.Occluded() || !w.frameRequested {
		t.Fatalf("after MapNotify restore: occluded=%v req=%v, want false & true", w.Occluded(), w.frameRequested)
	}
	if h.frames != 4 {
		t.Fatalf("got %d invalidations for four occlusion transitions", h.frames)
	}
	w.frameRequested = false

	// 5. Compositor detection (_NET_WM_CM_S0) ignores VisibilityFullyObscured while
	// preserving _NET_WM_STATE_HIDDEN occlusion and dynamic CM exit/entry wakes.
	const atomCM uint64 = 1004
	const atomManager uint64 = 1005
	p.root = 1
	p.atoms.netWMCMSelection = atomCM
	p.atoms.manager = atomManager
	var cmOwner uint64
	var selectedCMMask int64
	var selectedCMWin uint64
	var ownerQueries int
	api.getSelectionOwner = func(_ uintptr, atom uint64) uint64 {
		if atom == atomCM {
			ownerQueries++
			return cmOwner
		}
		return 0
	}
	origSelectInput := api.selectInput
	api.selectInput = func(dpy uintptr, win uint64, mask int64) int32 {
		if win == 999 || win == 1000 {
			selectedCMWin = win
			selectedCMMask = mask
		}
		if origSelectInput != nil {
			return origSelectInput(dpy, win, mask)
		}
		return 1
	}
	sendManager := func() {
		var ev xEvent
		cm := (*xClientMessageEvent)(unsafe.Pointer(&ev))
		cm.Type = evClientMessage
		cm.Window = p.root
		cm.MessageType = atomManager
		cm.Format = 32
		cm.Data[1] = int64(atomCM)
		if !p.xsettingsEvent(&ev) {
			t.Fatal("expected MANAGER event to be handled")
		}
	}
	sendOwnerDestroyed := func(owner uint64) {
		var ev xEvent
		de := (*xAnyEvent)(unsafe.Pointer(&ev))
		de.Type = evDestroyNotify
		de.Window = owner
		if !p.xsettingsEvent(&ev) {
			t.Fatal("expected DestroyNotify for the compositor owner to be handled")
		}
	}

	// A compositor announced via MANAGER makes VisibilityFullyObscured irrelevant.
	cmOwner = 999
	sendManager()
	if p.cmOwner != 999 || selectedCMWin != 999 || selectedCMMask&maskStructure == 0 {
		t.Fatalf("did not watch compositor owner 999 for DestroyNotify: owner=%d win=%d mask=%#x", p.cmOwner, selectedCMWin, selectedCMMask)
	}
	w.frameRequested = false
	sendVisibility(visibilityFullyObscured)
	if w.Occluded() || w.frameRequested {
		t.Fatalf("composited VisibilityFullyObscured: occluded=%v req=%v, want false/false", w.Occluded(), w.frameRequested)
	}
	// Compositor keeps wmHidden as occluded.
	netStateVals = []uint64{atomNetWMStateHidden}
	sendProp(atomNetWMState)
	if !w.Occluded() {
		t.Fatal("composited _NET_WM_STATE_HIDDEN should remain occluded")
	}
	netStateVals = nil
	sendProp(atomNetWMState)
	w.frameRequested = false

	// Occlusion queries and window events never ask the server for the owner.
	queries := ownerQueries
	for range 3 {
		w.Occluded()
		sendVisibility(visibilityFullyObscured)
	}
	if ownerQueries != queries {
		t.Fatalf("Occluded/VisibilityNotify queried the compositor selection %d times", ownerQueries-queries)
	}

	// The owner's DestroyNotify drops compositing: the obscured window occludes.
	cmOwner = 0
	sendOwnerDestroyed(999)
	if p.composited || p.cmOwner != 0 || w.occlusion.composited || !w.Occluded() {
		t.Fatalf("owner DestroyNotify did not occlude: p.composited=%v owner=%d w.composited=%v occluded=%v",
			p.composited, p.cmOwner, w.occlusion.composited, w.Occluded())
	}
	// A restart announced via MANAGER wakes the window.
	cmOwner = 1000
	sendManager()
	if w.Occluded() || !w.frameRequested || p.cmOwner != 1000 || selectedCMWin != 1000 {
		t.Fatalf("compositor restart via MANAGER: occluded=%v req=%v owner=%d watched=%d", w.Occluded(), w.frameRequested, p.cmOwner, selectedCMWin)
	}
	cmOwner = 0
	sendOwnerDestroyed(1000)

	// 6. Compositor changes reach every window, including ones without events.
	w2 := &window{
		p:  p,
		id: 78,
		h:  &recorder{},
		occlusion: x11OcclusionState{
			everMapped:         true,
			mapped:             true,
			visibilityObscured: true,
		},
	}
	p.windows[w2.id] = w2

	// XFixes reports acquisition and a release without window destruction.
	p.xfixes = &xFixesAPI{}
	p.xfixesEventBase = 90
	p.x.filterEvent = func(*xEvent, uint64) int32 { return 0 }
	p.x.pending = func(uintptr) int32 { return 0 }
	p.x.eventsQueued = func(uintptr, int32) int32 { return 0 }

	cmOwner = 1002
	w.frameRequested, w2.frameRequested = false, false
	var xfEv xEvent
	xf := (*xFixesSelectionNotifyEvent)(unsafe.Pointer(&xfEv))
	xf.Type = p.xfixesEventBase + xFixesSelectionNotify
	xf.Window = p.root
	xf.Selection = atomCM
	xf.Owner = cmOwner
	p.dispatch(&xfEv)
	if !p.composited || p.cmOwner != 1002 || w.Occluded() || w2.Occluded() || !w.frameRequested || !w2.frameRequested {
		t.Fatalf("XFixes acquire did not wake both windows: p=(comp=%v owner=%d) w=(occ=%v req=%v) w2=(occ=%v req=%v)",
			p.composited, p.cmOwner, w.Occluded(), w.frameRequested, w2.Occluded(), w2.frameRequested)
	}

	cmOwner = 0
	xf.Owner = 0
	p.dispatch(&xfEv)
	if p.composited || p.cmOwner != 0 || w.occlusion.composited || w2.occlusion.composited || !w.Occluded() || !w2.Occluded() {
		t.Fatalf("XFixes release did not occlude both windows: p=(comp=%v owner=%d) w=(comp=%v occ=%v) w2=(comp=%v occ=%v)",
			p.composited, p.cmOwner, w.occlusion.composited, w.Occluded(), w2.occlusion.composited, w2.Occluded())
	}
}

func TestX11ShutdownCoordinatorOrderAndPackageMapCleanup(t *testing.T) {
	newTestPlat := func(t *testing.T, log *[]string) *plat {
		t.Helper()
		var fds [2]int
		if err := unix.Pipe2(fds[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
			t.Fatal(err)
		}
		api := &xlibAPI{
			unmapWindow: func(uintptr, uint64) int32 { return 0 },
			flush:       func(uintptr) int32 { return 0 },
			destroyWindow: func(_ uintptr, id uint64) int32 {
				*log = append(*log, fmt.Sprintf("destroy:%d", id))
				return 0
			},
			closeDisplay: func(uintptr) int32 {
				*log = append(*log, "closeDisplay")
				return 0
			},
		}
		dpy := uintptr(0x51100)
		p := &plat{
			x:        api,
			dpy:      dpy,
			pipeR:    fds[0],
			pipeW:    fds[1],
			windows:  make(map[uint64]*window),
			Services: &linuxdesktop.Services{},
		}
		imPlatsMu.Lock()
		imPlats[dpy] = p
		imPlatsMu.Unlock()
		t.Cleanup(func() {
			imPlatsMu.Lock()
			if imPlats[dpy] == p {
				delete(imPlats, dpy)
			}
			imPlatsMu.Unlock()
		})
		return p
	}

	t.Run("withoutHoldDestroy", func(t *testing.T) {
		var log []string
		p := newTestPlat(t, &log)
		var coord platform.ShutdownCoordinator = p

		parent := &window{p: p, id: 10, h: &shutdownCloseHandler{onClosed: func() { log = append(log, "closed:parent") }}}
		child := &window{p: p, id: 11, h: &shutdownCloseHandler{onClosed: func() { log = append(log, "closed:child") }}}
		child.attachToParentModel(parent)
		p.windows[parent.id] = parent
		p.windows[child.id] = child
		p.order = []*window{parent, child}

		var hookSawShuttingDown, hookSawRunning bool
		coord.SetShutdownHook(func() {
			hookSawShuttingDown = p.isShuttingDown()
			hookSawRunning = p.running
			log = append(log, "hook")
			child.Close()
			parent.Close()
			coord.FlushPendingDestroys()
		})

		if err := p.Run(func() { p.Quit() }); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if hookSawShuttingDown || hookSawRunning {
			t.Fatalf("shutdownHook saw shuttingDown=%v running=%v, want false/false", hookSawShuttingDown, hookSawRunning)
		}
		want := []string{"hook", "closed:child", "destroy:11", "closed:parent", "destroy:10", "closeDisplay"}
		if !slices.Equal(log, want) {
			t.Fatalf("shutdown order = %v, want %v", log, want)
		}
		imPlatsMu.Lock()
		_, leaked := imPlats[p.dpy]
		imPlatsMu.Unlock()
		if leaked {
			t.Fatal("imPlats retained platform entry after shutdown without HoldDestroy")
		}
	})

	t.Run("withHoldDestroyReleasedInHook", func(t *testing.T) {
		var log []string
		p := newTestPlat(t, &log)
		var coord platform.ShutdownCoordinator = p

		var rel func()
		var w *window
		w = &window{p: p, id: 20, h: &shutdownCloseHandler{onClosed: func() {
			log = append(log, "closed:20")
			rel = w.HoldDestroy()
		}}}
		p.windows[w.id] = w
		p.order = []*window{w}

		coord.SetShutdownHook(func() {
			log = append(log, "hook")
			w.Close()
			if rel == nil {
				t.Error("HoldDestroy returned nil inside shutdownHook")
				return
			}
			if w.destroyed {
				t.Error("window destroyed before HoldDestroy release")
			}
			rel()
			log = append(log, "flush")
			coord.FlushPendingDestroys()
			if !w.destroyed {
				t.Error("FlushPendingDestroys did not finalize released window")
			}
		})

		if err := p.Run(func() { p.Quit() }); err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := []string{"hook", "closed:20", "flush", "destroy:20", "closeDisplay"}
		if !slices.Equal(log, want) {
			t.Fatalf("held shutdown order = %v, want %v", log, want)
		}
		imPlatsMu.Lock()
		_, leaked := imPlats[p.dpy]
		imPlatsMu.Unlock()
		if leaked {
			t.Fatal("imPlats retained platform entry after held shutdown")
		}
	})

	t.Run("activeHoldSkipsNativeCleanupAndClearsIMPlats", func(t *testing.T) {
		var log []string
		p := newTestPlat(t, &log)
		w := &window{p: p, id: 30, h: &recorder{}}
		p.windows[w.id] = w
		p.order = []*window{w}

		rel := w.HoldDestroy()
		if rel == nil {
			t.Fatal("HoldDestroy returned nil before shutdown")
		}
		defer rel()
		w.Close()
		p.shutdown()

		if len(log) != 0 {
			t.Fatalf("native cleanup ran while HoldDestroy remained active: %v", log)
		}
		imPlatsMu.Lock()
		_, leaked := imPlats[p.dpy]
		imPlatsMu.Unlock()
		if leaked {
			t.Fatal("imPlats leaked platform entry when native cleanup was skipped")
		}
	})

	t.Run("fallbackShutdownClosesChildrenBeforeParents", func(t *testing.T) {
		var log []string
		p := newTestPlat(t, &log)
		root := &window{p: p, id: 40, h: &shutdownCloseHandler{onClosed: func() { log = append(log, "closed:root") }}}
		mid := &window{p: p, id: 41, h: &shutdownCloseHandler{onClosed: func() { log = append(log, "closed:mid") }}}
		leaf := &window{p: p, id: 42, h: &shutdownCloseHandler{onClosed: func() { log = append(log, "closed:leaf") }}}
		mid.attachToParentModel(root)
		leaf.attachToParentModel(mid)
		p.windows[root.id] = root
		p.windows[mid.id] = mid
		p.windows[leaf.id] = leaf
		p.order = []*window{root, mid, leaf}

		p.shutdown()

		idxLeaf := slices.Index(log, "closed:leaf")
		idxMid := slices.Index(log, "closed:mid")
		idxRoot := slices.Index(log, "closed:root")
		if idxLeaf < 0 || idxMid < 0 || idxRoot < 0 || !(idxLeaf < idxMid && idxMid < idxRoot) {
			t.Fatalf("fallback shutdown did not close children before parents: %v", log)
		}
	})

	t.Run("flushPendingDestroysDefersWhileRunning", func(t *testing.T) {
		var log []string
		p := newTestPlat(t, &log)
		defer func() {
			_ = syscall.Close(p.pipeR)
			_ = syscall.Close(p.pipeW)
		}()
		var coord platform.ShutdownCoordinator = p

		w := &window{p: p, id: 50, h: &recorder{}}
		p.windows[w.id] = w
		p.order = []*window{w}
		rel := w.HoldDestroy()
		if rel == nil {
			t.Fatal("HoldDestroy returned nil")
		}
		w.Close()
		rel()
		// Drain the Post queued by rel() so FlushPendingDestroys is tested in isolation.
		p.mu.Lock()
		p.queue = nil
		p.mu.Unlock()

		p.running = true
		coord.FlushPendingDestroys()
		if w.destroyed || len(log) != 0 {
			t.Fatalf("FlushPendingDestroys destroyed synchronously while running: destroyed=%v log=%v", w.destroyed, log)
		}
		p.mu.Lock()
		queued := len(p.queue)
		p.mu.Unlock()
		if queued != 1 {
			t.Fatalf("FlushPendingDestroys while running queued %d callbacks, want 1", queued)
		}
		p.runPosted()
		if !w.destroyed || !slices.Equal(log, []string{"destroy:50"}) {
			t.Fatalf("posted flush did not finalize window: destroyed=%v log=%v", w.destroyed, log)
		}
	})

	t.Run("preClosedHoldReleasedAfterFirstFlushStillDestroysBeforeCloseDisplay", func(t *testing.T) {
		var log []string
		p := newTestPlat(t, &log)
		p.shutdownHook = func() {}

		preClosed := &window{p: p, id: 60, h: &recorder{}}
		p.windows[preClosed.id] = preClosed
		p.order = []*window{preClosed}
		rel := preClosed.HoldDestroy()
		if rel == nil {
			t.Fatal("HoldDestroy returned nil")
		}
		preClosed.Close()

		// Release the hold during finishClipboard (after shutdown's first FlushPendingDestroys
		// and before skipNativeCleanup is evaluated).
		p.clipWaits = []clipWait{{image: &shutdownCancelImage{onCancel: rel}}}

		p.shutdown()

		if !preClosed.destroyed {
			t.Fatal("pre-closed window was not destroyed before closeDisplay")
		}
		if p.shutdownHook != nil {
			t.Fatal("shutdown did not clear shutdownHook")
		}
		want := []string{"destroy:60", "closeDisplay"}
		if !slices.Equal(log, want) {
			t.Fatalf("late-released shutdown order = %v, want %v", log, want)
		}
	})
}

type shutdownCancelImage struct {
	platform.PendingImage
	onCancel func()
}

func (i *shutdownCancelImage) Cancel() {
	if i.onCancel != nil {
		i.onCancel()
	}
}
