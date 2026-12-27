//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"golang.org/x/sys/unix"
)

type waylandLifecycleSpyHandler struct {
	platform.Handler
	closedCount int
	onClosed    func()
	dragEvents  []platform.ExternalDragEvent
	onDrag      func(platform.ExternalDragEvent)
	pointers    []platform.PointerEvent
}

func (h *waylandLifecycleSpyHandler) Closed() {
	h.closedCount++
	if h.onClosed != nil {
		h.onClosed()
	}
}
func (h *waylandLifecycleSpyHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	h.dragEvents = append(h.dragEvents, e)
	if h.onDrag != nil {
		h.onDrag(e)
	}
	return platform.DragNone
}
func (h *waylandLifecycleSpyHandler) Pointer(e platform.PointerEvent) {
	h.pointers = append(h.pointers, e)
}

func TestWaylandShutdownCancelsPendingExternalActivationsAndStopsGoroutines(t *testing.T) {
	var nextID uintptr = 100
	var released []uintptr
	p := &Platform{
		activationManager: 40,
		proxies:           make(map[uintptr]struct{}),
		tokens:            make(map[uintptr]uintptr),
		wake:              [2]int{-1, -1},
		windows:           make(map[uintptr]*window),
		client: &client{
			version:       func(uintptr) uint32 { return 1 },
			addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
			flush:         func(uintptr) int32 { return 0 },
			marshal: func(proxy uintptr, op uint32, iface *wlInterface, _ uint32, flags uint32, _ *uintptr) uintptr {
				if proxy == 40 && op == 1 && iface != nil {
					nextID++
					return nextID
				}
				if op == 4 && flags == 1 {
					released = append(released, proxy)
				}
				return 0
			},
		},
	}
	p.Services = linuxdesktop.New("wayland", p.Post)
	p.Services.BindOutboundBarrier(&p.outbound)
	p.input = &input{p: p, seats: map[uint32]*inputSeat{}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var errs [3]error
	var dones [3]bool
	p.OpenURL(ctx, "https://example.com/a", nil, func(err error) { errs[0], dones[0] = err, true })
	p.OpenFile(ctx, "/tmp/b.txt", nil, func(err error) { errs[1], dones[1] = err, true })
	p.RevealFile(ctx, "/tmp/c.txt", nil, func(err error) { errs[2], dones[2] = err, true })

	if len(p.pendingExternal) != 3 {
		t.Fatalf("pendingExternal count = %d, want 3", len(p.pendingExternal))
	}
	stopChs := make([]chan struct{}, 0, 3)
	for req := range p.pendingExternal {
		stopChs = append(stopChs, req.stopCh)
	}

	// Simulate app shutdown discarding the Post queue before compositor done() arrives.
	beforeShutdownGoroutines := runtime.NumGoroutine()
	p.shutdown()

	for i, done := range dones {
		if !done || !errors.Is(errs[i], platform.ErrCanceled) {
			t.Fatalf("request %d after shutdown: done=%v err=%v, want (true, ErrCanceled)", i, done, errs[i])
		}
	}
	if len(p.pendingExternal) != 0 {
		t.Fatalf("pendingExternal not drained on shutdown: %d", len(p.pendingExternal))
	}
	if len(released) != 3 {
		t.Fatalf("activation token proxies released = %d, want 3", len(released))
	}
	for i, ch := range stopChs {
		select {
		case <-ch:
		default:
			t.Fatalf("request %d stopCh remained open after shutdown", i)
		}
	}

	// Verify spawned context watcher goroutines actually exited without waiting for ctx cancel.
	deadline := time.Now().Add(time.Second)
	for {
		if runtime.NumGoroutine() <= beforeShutdownGoroutines-3 {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("pending activation goroutines leaked after shutdown: before=%d after=%d",
				beforeShutdownGoroutines, runtime.NumGoroutine())
		}
		runtime.Gosched()
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWaylandCloseDragLeaveReentrancySingleCleanup(t *testing.T) {
	p := &Platform{
		windows: make(map[uintptr]*window),
		wake:    [2]int{-1, -1},
	}
	p.renderAbandoned.Store(true)
	h := &waylandLifecycleSpyHandler{}
	var w *window
	h.onDrag = func(e platform.ExternalDragEvent) {
		if e.Kind == platform.ExternalDragLeave {
			if !w.closed {
				t.Error("w.closed must already be true before ExternalDragLeave on close")
			}
			w.Close()
		}
	}
	w = &window{p: p, handler: h, surface: 11}
	inp := &input{p: p, seats: make(map[uint32]*inputSeat)}
	seat := &inputSeat{
		input: inp,
		proxy: 7,
	}
	seat.drag = seatDragState{window: w, serial: 9}
	inp.seats[1] = seat
	p.input = inp

	w.Close()
	w.Close()

	if h.closedCount != 1 {
		t.Fatalf("Closed called %d times, want 1", h.closedCount)
	}
	if len(h.dragEvents) != 1 || h.dragEvents[0].Kind != platform.ExternalDragLeave {
		t.Fatalf("drag events = %+v, want single ExternalDragLeave", h.dragEvents)
	}
}

func TestWaylandWindowClosedClearsMouseDownAndUnblocksTouch(t *testing.T) {
	p := &Platform{
		windows: make(map[uintptr]*window),
		wake:    [2]int{-1, -1},
	}
	p.renderAbandoned.Store(true)
	h1 := &waylandLifecycleSpyHandler{}
	h2 := &waylandLifecycleSpyHandler{}
	w1 := &window{p: p, handler: h1, surface: 21}
	w2 := &window{p: p, handler: h2, surface: 22}
	p.windows[w1.surface] = w1
	p.windows[w2.surface] = w2

	inp := &input{p: p, seats: make(map[uint32]*inputSeat)}
	seat := &inputSeat{input: inp, proxy: 7, pointed: w1}
	inp.seats[1] = seat
	p.input = inp

	// Hold primary mouse button down on w1, then close w1 before button release arrives.
	seat.pointerEvent(3, []uintptr{101, 10, 0x110, 1})
	if seat.pressedButtons != platform.PointerButtonsPrimary {
		t.Fatalf("pointerEvent button down pressedButtons=%v, want Primary", seat.pressedButtons)
	}
	w1.Close()
	if seat.pointed != nil || seat.pressedButtons != 0 {
		t.Fatalf("windowClosed left stale pointer state: pointed=%v pressedButtons=%v", seat.pointed, seat.pressedButtons)
	}

	// Late pointer enter and button press targeting a closed window still in p.windows
	// must neither re-attach s.pointed nor set s.pressedButtons.
	beforeLatePointers := len(h1.pointers)
	seat.pointerEvent(0, []uintptr{201, w1.surface, 2560, 2560})
	seat.pointerEvent(3, []uintptr{202, 12, 0x110, 1})
	if seat.pointed != nil || seat.pressedButtons != 0 || len(h1.pointers) != beforeLatePointers {
		t.Fatalf("late pointer events targeted closed window w1: pointed=%v pressedButtons=%v pointers=%d (want %d)",
			seat.pointed, seat.pressedButtons, len(h1.pointers), beforeLatePointers)
	}

	// Touch press on remaining window w2 must succeed instead of staying blocked by stale pressedButtons.
	seat.touchEvent(0, []uintptr{200, 11, w2.surface, 0, 5120, 5120})
	seat.touchEvent(3, nil)
	if !seat.hasDirectContactOn(w2) || len(h2.pointers) == 0 || h2.pointers[0].Phase != platform.PointerDown {
		t.Fatalf("touch press remained blocked after pointed window closed: contacts=%+v pointers=%+v", seat.touch.contacts, h2.pointers)
	}
}

type waylandLifecycleTraySpy struct{ platform.TrayHandler }

func (*waylandLifecycleTraySpy) Activated() {}

func TestWaylandShutdownRejectsWindowTrayAndPanelCreation(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(*Platform)
	}{
		{name: "shuttingDown", prep: func(p *Platform) { p.advanceLifecycle(lifecycleShuttingDown) }},
		{name: "quit", prep: func(p *Platform) { p.advanceLifecycle(lifecycleQuitting) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &Platform{
				display: 1,
				windows: make(map[uintptr]*window),
				wake:    [2]int{-1, -1},
			}
			tc.prep(p)
			tr := &waylandTray{p: p}
			if _, err := p.NewWindow(platform.WindowOptions{Width: 100, Height: 100}, &waylandLifecycleSpyHandler{}); err == nil {
				t.Fatal("NewWindow unexpectedly succeeded")
			}
			if _, err := p.NewTray(platform.TraySpec{}, &waylandLifecycleTraySpy{}); err == nil {
				t.Fatal("NewTray unexpectedly succeeded")
			}
			if _, err := p.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 100, Height: 100}, &waylandLifecycleSpyHandler{}); err == nil {
				t.Fatal("NewTrayPanel unexpectedly succeeded")
			}
		})
	}
}

func TestWaylandQuitAndShutdownSettleOutboundAsyncWithoutDeadlock(t *testing.T) {
	newTestPlat := func() *Platform {
		p := &Platform{
			activationManager: 40,
			proxies:           make(map[uintptr]struct{}),
			tokens:            make(map[uintptr]uintptr),
			wake:              [2]int{-1, -1},
			windows:           make(map[uintptr]*window),
			client: &client{
				version:       func(uintptr) uint32 { return 1 },
				addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
				flush:         func(uintptr) int32 { return 0 },
				marshal: func(proxy uintptr, op uint32, iface *wlInterface, _ uint32, _ uint32, _ *uintptr) uintptr {
					if proxy == 40 && op == 1 && iface != nil {
						return 501
					}
					return 0
				},
			},
		}
		p.Services = linuxdesktop.New("wayland", p.Post)
		p.Services.BindOutboundBarrier(&p.outbound)
		p.input = &input{p: p, seats: map[uint32]*inputSeat{}}
		return p
	}

	t.Run("quit-keeps-async-delivery-and-shutdown-flushes-outbound-barrier", func(t *testing.T) {
		p := newTestPlat()
		var urlErr, afterURLErr, afterFileErr, shareErr error
		var urlCalls, afterURLCalls, afterFileCalls, shareCalls int
		p.OpenURL(context.Background(), "https://example.com/quit", nil, func(err error) {
			urlCalls++
			urlErr = err
		})
		if len(p.pendingExternal) != 1 || p.outbound.PendingCount() != 1 {
			t.Fatalf("pending=(ext:%d out:%d), want (1,1)", len(p.pendingExternal), p.outbound.PendingCount())
		}
		var req *externalActivationRequest
		for r := range p.pendingExternal {
			req = r
		}

		// Quit() transitions to canceling, but UI async contract forbids synchronous
		// inline done() inside req.finish or outbound calls.
		p.Quit()
		req.finish("stale-token", false)
		p.OpenURL(context.Background(), "https://example.com/after-quit", nil, func(err error) {
			afterURLCalls++
			afterURLErr = err
		})
		p.OpenFile(context.Background(), "/tmp/after-quit.txt", nil, func(err error) {
			afterFileCalls++
			afterFileErr = err
		})
		p.Share(context.Background(), nil, platform.ShareData{Clipboard: platform.ClipboardData{Text: "hi"}}, platform.Rect{}, func(err error) {
			shareCalls++
			shareErr = err
		})

		if urlCalls != 0 || afterURLCalls != 0 || afterFileCalls != 0 || shareCalls != 0 {
			t.Fatalf("outbound callbacks invoked synchronously inline after Quit: (%d,%d,%d,%d)",
				urlCalls, afterURLCalls, afterFileCalls, shareCalls)
		}
		if len(p.pendingExternal) != 0 || p.outbound.PendingCount() != 4 {
			t.Fatalf("unexpected pending counts after Quit: ext=%d out=%d",
				len(p.pendingExternal), p.outbound.PendingCount())
		}
		p.mu.Lock()
		postedCount := len(p.posted)
		p.mu.Unlock()
		if postedCount < 4 {
			t.Fatalf("posted async settlement count = %d, want >= 4", postedCount)
		}

		// Emulate Run exiting without draining p.posted; shutdown() must still flush
		// every tracked outbound handle callback exactly once before marking dead.
		p.shutdown()
		if !p.isDead() || p.outbound.PendingCount() != 0 {
			t.Fatalf("shutdown did not flush outbound: dead=%v remaining=%d", p.isDead(), p.outbound.PendingCount())
		}
		for name, got := range map[string]struct {
			calls int
			err   error
		}{
			"pre-quit OpenURL":  {urlCalls, urlErr},
			"post-quit OpenURL": {afterURLCalls, afterURLErr},
			"post-quit File":    {afterFileCalls, afterFileErr},
			"post-quit Share":   {shareCalls, shareErr},
		} {
			if got.calls != 1 || !errors.Is(got.err, platform.ErrCanceled) {
				t.Fatalf("%s settlement = (calls=%d err=%v), want (1, ErrCanceled)", name, got.calls, got.err)
			}
		}
	})

	t.Run("reentrant-finish-inside-onDone-does-not-self-deadlock", func(t *testing.T) {
		p := newTestPlat()
		var doneCalls int
		p.OpenURL(context.Background(), "https://example.com/reentrant", nil, func(err error) {
			doneCalls++
		})
		var req *externalActivationRequest
		for r := range p.pendingExternal {
			req = r
		}
		origOnDone := req.onDone
		var nestedOutCalls int
		req.onDone = func(token string, canceled bool) {
			if len(p.pendingExternal) != 1 {
				t.Errorf("request removed from pendingExternal before onDone finished: len=%d", len(p.pendingExternal))
			}
			// Reentrant finish and cancelPendingExternalActivations must not block (no sync.Once deadlock),
			// and shuttingDown rejects new outbound barrier registrations instead of looping.
			req.finish("nested", false)
			p.cancelPendingExternalActivations()
			p.Share(context.Background(), nil, platform.ShareData{Clipboard: platform.ClipboardData{Text: "nested"}}, platform.Rect{}, func(err error) {
				nestedOutCalls++
			})
			origOnDone(token, canceled)
		}

		p.shutdown()
		if len(p.pendingExternal) != 0 || p.outbound.PendingCount() != 0 {
			t.Fatalf("pending maps not empty after shutdown: ext=%d out=%d",
				len(p.pendingExternal), p.outbound.PendingCount())
		}
		if doneCalls != 1 || nestedOutCalls != 0 {
			t.Fatalf("settlement counts = (%d,%d), want (1,0)", doneCalls, nestedOutCalls)
		}
	})

	t.Run("shutdown-callback-retry-openurl-never-retracks-or-loops", func(t *testing.T) {
		p := newTestPlat()
		var doneCalls int
		var retryFn func(error)
		retryFn = func(err error) {
			doneCalls++
			if !errors.Is(err, platform.ErrCanceled) {
				t.Errorf("shutdown err = %v, want ErrCanceled", err)
			}
			// Callback retrying OpenURL/Share during shutdown must not re-enter the outbound barrier or loop.
			p.OpenURL(context.Background(), "https://example.com/retry", nil, retryFn)
			p.Share(context.Background(), nil, platform.ShareData{Clipboard: platform.ClipboardData{Text: "retry"}}, platform.Rect{}, retryFn)
		}
		p.OpenURL(context.Background(), "https://example.com/first", nil, retryFn)
		p.shutdown()
		if doneCalls != 1 || p.outbound.PendingCount() != 0 || len(p.pendingExternal) != 0 {
			t.Fatalf("retry during shutdown broke termination: calls=%d out=%d ext=%d",
				doneCalls, p.outbound.PendingCount(), len(p.pendingExternal))
		}
	})

	waitServicesPosted := func(p *Platform, ready <-chan struct{}) []func() {
		t.Helper()
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			p.shutdown()
			t.Fatal("timed out waiting for Services Post callback")
			return nil
		}
		p.mu.Lock()
		posted := append([]func(){}, p.posted...)
		p.posted = nil
		p.mu.Unlock()
		return posted
	}

	t.Run("quit-preserves-successful-trashfile-result", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("XDG_DATA_HOME", tmp)
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
		t.Setenv("GIO_USE_PORTALS", "")
		target := filepath.Join(tmp, "trash-me.txt")
		if err := os.WriteFile(target, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		p := newTestPlat()
		servicesPosted := make(chan struct{}, 8)
		p.Services = linuxdesktop.New("wayland", func(fn func()) {
			p.Post(fn)
			servicesPosted <- struct{}{}
		})
		p.Services.BindOutboundBarrier(&p.outbound)
		var trashCalls, pendingCalls int
		trashErr := errors.New("unset")
		var pendingErr error

		p.TrashFile(context.Background(), target, nil, func(err error) {
			trashCalls++
			trashErr = err
		})
		if p.outbound.PendingCount() != 1 {
			t.Fatalf("TrashFile did not enter outbound barrier: len=%d, want 1", p.outbound.PendingCount())
		}
		p.OpenURL(context.Background(), "https://example.com/pending", nil, func(err error) {
			pendingCalls++
			pendingErr = err
		})
		if p.outbound.PendingCount() != 2 {
			t.Fatalf("pending outbound len=%d, want 2", p.outbound.PendingCount())
		}

		// Wait specifically for TrashFile settlement (ignoring 150ms activation timers).
		posted := waitServicesPosted(p, servicesPosted)

		p.Quit()
		for _, fn := range posted {
			fn()
		}
		p.shutdown()

		if trashCalls != 1 || trashErr != nil {
			t.Fatalf("TrashFile result overwritten across Quit/shutdown: calls=%d err=%v", trashCalls, trashErr)
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatalf("target still exists after TrashFile: stat=%v", statErr)
		}
		if pendingCalls != 1 || !errors.Is(pendingErr, platform.ErrCanceled) {
			t.Fatalf("unsettled OpenURL at shutdown = (calls=%d err=%v), want (1, ErrCanceled)", pendingCalls, pendingErr)
		}
	})

	t.Run("handoff-to-services-stays-tracked-and-preserves-real-result", func(t *testing.T) {
		p := newTestPlat()
		servicesPosted := make(chan struct{}, 8)
		p.Services = linuxdesktop.New("wayland", func(fn func()) {
			p.Post(fn)
			servicesPosted <- struct{}{}
		})
		p.Services.BindOutboundBarrier(&p.outbound)
		var revealCalls int
		var revealErr error
		p.RevealFile(context.Background(), "", nil, func(err error) {
			revealCalls++
			revealErr = err
		})
		if len(p.pendingExternal) != 1 || p.outbound.PendingCount() != 1 {
			t.Fatalf("initial pending=(ext:%d out:%d), want (1,1)", len(p.pendingExternal), p.outbound.PendingCount())
		}
		var req *externalActivationRequest
		for r := range p.pendingExternal {
			req = r
		}

		// Acquiring the token hands off while keeping the handle tracked so
		// DrainOnShutdown preserves real settled results and cancels unanswered ops.
		req.finish("tok-1", false)
		if p.outbound.PendingCount() != 1 {
			t.Fatalf("outbound handle dropped early after handoff: len=%d", p.outbound.PendingCount())
		}

		posted := waitServicesPosted(p, servicesPosted)

		p.Quit()
		for _, fn := range posted {
			fn()
		}
		p.shutdown()

		if revealCalls != 1 || revealErr == nil || errors.Is(revealErr, platform.ErrCanceled) {
			t.Fatalf("handoff RevealFile result = (calls=%d err=%v), want 1 real Services error", revealCalls, revealErr)
		}
	})

	t.Run("fire-and-forget-abort-and-closed-callback-barrier", func(t *testing.T) {
		tmp := t.TempDir()
		target := filepath.Join(tmp, "ff.txt")
		if err := os.WriteFile(target, []byte("ff"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(tmp, "no-bus"))

		// Fire-and-forget TrashFile in Open phase executes side effect.
		p := newTestPlat()
		p.TrashFile(context.Background(), target, nil, nil)
		deadline := time.Now().Add(3 * time.Second)
		for _, err := os.Stat(target); !os.IsNotExist(err); _, err = os.Stat(target) {
			if time.Now().After(deadline) {
				t.Fatalf("fire-and-forget TrashFile did not move file: err=%v", err)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if p.outbound.PendingCount() != 0 {
			t.Fatalf("fire-and-forget entered pending: %d", p.outbound.PendingCount())
		}

		// abortFromFFI discards pending handles with zero user callbacks.
		pAbort := newTestPlat()
		var abortRan bool
		pAbort.OpenURL(context.Background(), "https://example.com/abort", nil, func(error) { abortRan = true })
		pAbort.abortFromFFI()
		pAbort.minimalTeardownOnFatal()
		if abortRan || pAbort.outbound.PendingCount() != 0 || !pAbort.outbound.IsShuttingDown() {
			t.Fatalf("abortFromFFI leaked: ran=%v pending=%d shutting=%v",
				abortRan, pAbort.outbound.PendingCount(), pAbort.outbound.IsShuttingDown())
		}

		// Handler.Closed() invoked during shutdown sees BeginShutdown already active.
		pClose := newTestPlat()
		pClose.renderAbandoned.Store(true)
		var nestedCalls int
		w := &window{
			p:       pClose,
			surface: 88,
		}
		w.handler = &waylandLifecycleSpyHandler{onClosed: func() {
			pClose.OpenURL(context.Background(), "https://example.com/in-closed", nil, func(error) { nestedCalls++ })
			pClose.TrashFile(context.Background(), target, nil, func(error) { nestedCalls++ })
			pClose.Share(context.Background(), nil, platform.ShareData{}, platform.Rect{}, func(error) { nestedCalls++ })
		}}
		pClose.windows[w.surface] = w
		pClose.shutdown()
		if nestedCalls != 0 || pClose.outbound.PendingCount() != 0 {
			t.Fatalf("Handler.Closed() outbound was not blocked: calls=%d pending=%d",
				nestedCalls, pClose.outbound.PendingCount())
		}

		// Nil Services settles with ErrUnavailable asynchronously.
		pNoSvc := &Platform{wake: [2]int{-1, -1}, windows: make(map[uintptr]*window)}
		var noSvcErr [2]error
		pNoSvc.OpenURL(context.Background(), "https://example.com/no-svc", nil, func(err error) { noSvcErr[0] = err })
		pNoSvc.TrashFile(context.Background(), target, nil, func(err error) { noSvcErr[1] = err })
		pNoSvc.drainPostedForTest()
		for i, err := range noSvcErr {
			if !errors.Is(err, platform.ErrUnavailable) {
				t.Fatalf("nil Services[%d] = %v, want ErrUnavailable", i, err)
			}
		}
	})

	t.Run("hung-portal-openuri-cancels-on-quit-without-goroutine-leak", func(t *testing.T) {
		startPortalBus(t)
		conn, err := dbus.SessionBusPrivateNoAutoStartup()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if err := conn.Auth(nil); err != nil {
			t.Fatal(err)
		}
		if err := conn.Hello(); err != nil {
			t.Fatal(err)
		}
		portal := &waylandHangingOpenURIPortal{
			conn:   conn,
			called: make(chan struct{}, 2),
			closed: make(chan struct{}, 2),
		}
		if err := conn.Export(portal, portalPath, "org.freedesktop.portal.OpenURI"); err != nil {
			t.Fatal(err)
		}
		if err := conn.Export(waylandPortalVersionProp{version: 4}, portalPath, "org.freedesktop.DBus.Properties"); err != nil {
			t.Fatal(err)
		}
		reply, err := conn.RequestName(portalName, dbus.NameFlagDoNotQueue)
		if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
			t.Fatalf("RequestName(%s) = (%v, %v)", portalName, reply, err)
		}

		// Disable xdg-open fallback to prove Quit() cancels Portal instead of falling back.
		t.Setenv("PATH", t.TempDir())
		baseG := runtime.NumGoroutine()
		p := newTestPlat()
		// Clear activationManager so OpenURL proceeds straight to Portal without waiting 150ms.
		p.activationManager = 0
		var gotErr error
		doneCh := make(chan struct{}, 1)
		p.Services = linuxdesktop.New("wayland", func(fn func()) {
			go func() {
				fn()
				doneCh <- struct{}{}
			}()
		})
		p.Services.BindOutboundBarrier(&p.outbound)
		p.OpenURL(context.Background(), "https://example.com/hang", nil, func(err error) { gotErr = err })
		select {
		case <-portal.called:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for portal OpenURI call")
		}
		p.Quit()
		select {
		case <-portal.closed:
		case <-time.After(3 * time.Second):
			t.Fatal("Quit did not close hung portal request")
		}
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
			t.Fatal("Quit did not settle hung OpenURL")
		}
		if !errors.Is(gotErr, platform.ErrCanceled) {
			t.Fatalf("hung Portal OpenURL after Quit = %v, want ErrCanceled", gotErr)
		}
		p.shutdown()
		deadline := time.Now().Add(2 * time.Second)
		for runtime.NumGoroutine() > baseG+1 && time.Now().Before(deadline) {
			runtime.Gosched()
			time.Sleep(5 * time.Millisecond)
		}
		if got := runtime.NumGoroutine(); got > baseG+1 {
			t.Fatalf("goroutine leak after Quit on hung Portal: before=%d after=%d", baseG, got)
		}
	})

	t.Run("promoted-OpenExternalURL-shares-host-outbound-barrier", func(t *testing.T) {
		p := newTestPlat()
		p.Quit()
		var gotErr error
		p.OpenExternalURL(context.Background(), "https://example.com/promoted", "", "", func(err error) { gotErr = err })
		if p.outbound.PendingCount() != 1 {
			t.Fatalf("promoted OpenExternalURL did not use host barrier: pending=%d, want 1", p.outbound.PendingCount())
		}
		p.drainPostedForTest()
		if !errors.Is(gotErr, platform.ErrCanceled) {
			t.Fatalf("promoted OpenExternalURL after Quit = %v, want ErrCanceled", gotErr)
		}

		pAbort := newTestPlat()
		var abortRan bool
		pAbort.OpenExternalURL(context.Background(), "https://example.com/promoted-abort", "", "", func(error) { abortRan = true })
		pAbort.abortFromFFI()
		pAbort.minimalTeardownOnFatal()
		pAbort.drainPostedForTest()
		if abortRan || pAbort.outbound.PendingCount() != 0 {
			t.Fatalf("promoted OpenExternalURL leaked across abortFromFFI: ran=%v pending=%d",
				abortRan, pAbort.outbound.PendingCount())
		}
	})
}

type waylandPortalVersionProp struct{ version uint32 }

func (p waylandPortalVersionProp) Get(string, string) (dbus.Variant, *dbus.Error) {
	return dbus.MakeVariant(p.version), nil
}

type waylandHangingRequest struct{ closed chan struct{} }

func (r *waylandHangingRequest) Close() *dbus.Error {
	select {
	case r.closed <- struct{}{}:
	default:
	}
	return nil
}

type waylandHangingOpenURIPortal struct {
	conn   *dbus.Conn
	called chan struct{}
	closed chan struct{}
}

func (f *waylandHangingOpenURIPortal) OpenURI(sender dbus.Sender, _ string, _ string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	tok, _ := opts["handle_token"].Value().(string)
	senderName := strings.TrimPrefix(strings.ReplaceAll(string(sender), ".", "_"), ":")
	path := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + senderName + "/" + tok)
	_ = f.conn.Export(&waylandHangingRequest{closed: f.closed}, path, "org.freedesktop.portal.Request")
	select {
	case f.called <- struct{}{}:
	default:
	}
	return path, nil
}

func TestWaylandAbandoningIsStickyAndBlocksLateDestroy(t *testing.T) {
	var destroyCalls, marshalCalls, disconnectCalls, destroyWrapperCalls int
	p := &Platform{
		display: 1,
		wake:    [2]int{-1, -1},
		windows: make(map[uintptr]*window),
		proxies: make(map[uintptr]struct{}),
		tokens:  make(map[uintptr]uintptr),
		client: &client{
			version:        func(uintptr) uint32 { return 1 },
			destroyProxy:   func(uintptr) { destroyCalls++ },
			destroyWrapper: func(uintptr) { destroyWrapperCalls++ },
			marshal:        func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr { marshalCalls++; return 0 },
			disconnect:     func(uintptr) { disconnectCalls++ },
		},
	}
	w := &window{p: p, surface: 10, surfaceWrapper: 20, handler: &waylandLifecycleSpyHandler{}}
	p.windows[w.surface] = w

	release := w.HoldDestroy()
	if release == nil {
		t.Fatal("HoldDestroy returned nil on active window")
	}
	w.Close()
	if w.destroyed {
		t.Fatal("window destroyed while hold active")
	}

	// Cross shutdown's terminal decision point with the hold still active.
	p.shutdown()
	if !p.isAbandoning() || !p.isDead() {
		t.Fatalf("lifecycle after abandoned shutdown = %v, want >= Abandoning/Dead", p.lifecycleState())
	}
	release()
	if p.activeDestroyHolds.Load() != 0 {
		t.Fatalf("activeDestroyHolds = %d, want 0", p.activeDestroyHolds.Load())
	}
	if !p.skipNativeCleanup() {
		t.Fatal("skipNativeCleanup flipped false after hold released in Abandoning state")
	}
	w.finishDestroy()
	if destroyCalls != 0 || marshalCalls != 0 || disconnectCalls != 0 || destroyWrapperCalls != 0 {
		t.Fatalf("native cleanup ran after Abandoning: destroy=%d marshal=%d disconnect=%d wrapper=%d",
			destroyCalls, marshalCalls, disconnectCalls, destroyWrapperCalls)
	}

	// HoldDestroy must reject when FFI guard is tripped.
	g := platform.NewFFIGuard(func() {})
	defer g.DisarmWatchdog()
	p2 := &Platform{ffi: g, windows: make(map[uintptr]*window), wake: [2]int{-1, -1}}
	w2 := &window{p: p2}
	g.Catch("wayland-hold-ffi")
	if rel := w2.HoldDestroy(); rel != nil {
		t.Fatal("HoldDestroy succeeded while ffiTripped")
	}

	// Check recoverable window: hold cleared during ShuttingDown before terminal decision point.
	var recDestroy, recDisconnect int
	var releasedProxies []uintptr
	p3 := &Platform{
		display: 2,
		wake:    [2]int{-1, -1},
		windows: make(map[uintptr]*window),
		proxies: map[uintptr]struct{}{30: {}, 77: {}},
		tokens:  make(map[uintptr]uintptr),
		client: &client{
			version:      func(uintptr) uint32 { return 1 },
			destroyProxy: func(uintptr) { recDestroy++ },
			marshal: func(proxy uintptr, _ uint32, _ *wlInterface, _ uint32, flags uint32, _ *uintptr) uintptr {
				if flags == 1 {
					releasedProxies = append(releasedProxies, proxy)
				}
				return 0
			},
			disconnect: func(uintptr) { recDisconnect++ },
		},
	}
	w3 := &window{p: p3, surface: 30, handler: &waylandLifecycleSpyHandler{}}
	wSib := &window{p: p3, surface: 31, handler: &waylandLifecycleSpyHandler{}}
	p3.windows[w3.surface] = w3
	p3.windows[wSib.surface] = wSib
	rel3 := w3.HoldDestroy()
	relSib := wSib.HoldDestroy()
	p3.advanceLifecycle(lifecycleShuttingDown)
	w3.Close()
	if w3.destroyed {
		t.Fatal("w3 destroyed while its hold was active")
	}
	// Release w3's hold while sibling hold still keeps activeDestroyHolds > 0.
	rel3()
	p3.drainPostedForTest()
	p3.FlushPendingDestroys()
	if w3.destroyed || len(releasedProxies) != 0 {
		t.Fatalf("w3 destroyed prematurely with sibling hold active: destroyed=%v released=%v", w3.destroyed, releasedProxies)
	}
	// Clear sibling hold before shutdown crosses its terminal decision point.
	relSib()
	p3.drainPostedForTest()
	p3.FlushPendingDestroys()
	if !w3.destroyed || len(releasedProxies) != 1 || releasedProxies[0] != 30 {
		t.Fatalf("FlushPendingDestroys did not release w3.surface=30: destroyed=%v released=%v", w3.destroyed, releasedProxies)
	}
	p3.shutdown()
	if recDestroy != 1 || recDisconnect != 1 || !w3.destroyed || !wSib.destroyed {
		t.Fatalf("recoverable shutdown failed: destroy=%d disconnect=%d destroyed=(%v,%v)",
			recDestroy, recDisconnect, w3.destroyed, wSib.destroyed)
	}
}

func (p *Platform) drainPostedForTest() {
	p.mu.Lock()
	q := p.posted
	p.posted = nil
	p.mu.Unlock()
	for _, fn := range q {
		fn()
	}
}

func TestWaylandDispatchOwnedListenerUnlistenedClosesFD(t *testing.T) {
	sigBytes := []byte("hn\x00")
	sig := &sigBytes[0]

	makePipe := func(t *testing.T) int {
		t.Helper()
		var fds [2]int
		if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
			t.Fatalf("Pipe2: %v", err)
		}
		_ = unix.Close(fds[1])
		return fds[0]
	}

	var destroyCalls, marshalCalls int
	c := &client{
		version:       func(uintptr) uint32 { return 1 },
		addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
		destroyProxy:  func(uintptr) { destroyCalls++ },
		marshal:       func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr { marshalCalls++; return 0 },
	}
	p := &Platform{
		client:  c,
		proxies: map[uintptr]struct{}{900: {}},
		tokens:  make(map[uintptr]uintptr),
	}
	p.listen(900, func(uint32, []uintptr) {
		t.Fatal("unlistened callback unexpectedly ran")
	})
	id := p.tokens[900]
	if id == 0 {
		t.Fatal("missing listener token")
	}

	// Under renderAbandoned, release only unlistens and leaves proxy in p.proxies.
	p.renderAbandoned.Store(true)
	p.release(900, 1)
	if _, ok := p.proxies[900]; !ok {
		t.Fatal("release under renderAbandoned unexpectedly removed proxy from p.proxies")
	}
	if p.tokens[900] != 0 || marshalCalls != 0 {
		t.Fatalf("release under renderAbandoned state: token=%d marshal=%d", p.tokens[900], marshalCalls)
	}

	// Late "hn" event on unlistened id closes 'h' FD without calling destroyProxy.
	fd := makePipe(t)
	dispatchOwnedListener(c, id, 0, sig, []uintptr{uintptr(fd), 901})
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); !errors.Is(err, unix.EBADF) {
		_ = unix.Close(fd)
		t.Fatalf("late unlistened 'h' fd=%d not closed: err=%v", fd, err)
	}
	if destroyCalls != 0 {
		t.Fatalf("late unlistened 'n' called destroyProxy %d times", destroyCalls)
	}

	// listeners fallback runs without double-closing the FD it owns.
	fbID := nextListener.Add(1)
	fdFB := makePipe(t)
	var fbRan bool
	listeners.Store(fbID, listener(func(op uint32, args []uintptr) {
		fbRan = true
	}))
	defer listeners.Delete(fbID)
	dispatchOwnedListener(c, fbID, 0, sig, []uintptr{uintptr(fdFB), 902})
	if !fbRan {
		_ = unix.Close(fdFB)
		t.Fatal("fallback listener did not run")
	}
	if err := unix.Fstat(fdFB, &st); err != nil {
		t.Fatalf("fallback listener fd closed prematurely: %v", err)
	}
	_ = unix.Close(fdFB)

	// ownedListener with nil call still closes 'h' FD without calling destroyProxy.
	nilID := nextListener.Add(1)
	fdNil := makePipe(t)
	ownedListeners.Store(nilID, ownedListener{p: p, call: nil})
	defer ownedListeners.Delete(nilID)
	dispatchOwnedListener(c, nilID, 0, sig, []uintptr{uintptr(fdNil), 903})
	if err := unix.Fstat(fdNil, &st); !errors.Is(err, unix.EBADF) {
		_ = unix.Close(fdNil)
		t.Fatalf("nil ownedListener 'h' fd=%d not closed: err=%v", fdNil, err)
	}
	if destroyCalls != 0 {
		t.Fatalf("nil ownedListener called destroyProxy %d times", destroyCalls)
	}
}

func TestWaylandCentralizedReleaseUnderHoldDestroysOnRecovery(t *testing.T) {
	destroyed := make(map[uintptr]int)
	var marshalCalls, flushCalls, versionCalls, wrapperCalls atomic.Int32
	p := &Platform{
		display: 1,
		wake:    [2]int{-1, -1},
		windows: make(map[uintptr]*window),
		outputs: make(map[uintptr]*output),
		proxies: make(map[uintptr]struct{}),
		tokens:  make(map[uintptr]uintptr),
		client: &client{
			version:        func(uintptr) uint32 { versionCalls.Add(1); return 2 },
			destroyProxy:   func(proxy uintptr) { destroyed[proxy]++ },
			destroyWrapper: func(uintptr) { wrapperCalls.Add(1) },
			marshal:        func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr { marshalCalls.Add(1); return 0 },
			flush:          func(uintptr) int32 { flushCalls.Add(1); return 0 },
			disconnect:     func(uintptr) {},
		},
	}
	p.advanceLifecycle(lifecycleShuttingDown)
	p.activeDestroyHolds.Store(1)

	tracked := []uintptr{101, 102, 103, 104, 105, 106, 107, 108, 109, 110, 111, 112}
	for _, proxy := range tracked {
		p.proxies[proxy] = struct{}{}
		p.tokens[proxy] = nextListener.Add(1)
		listeners.Store(p.tokens[proxy], listener(func(uint32, []uintptr) {}))
	}

	// activation
	extReq := &externalActivationRequest{p: p, req: 101, stopCh: make(chan struct{})}
	extReq.finish("", true)
	w := &window{p: p, activationRequest: 102}
	w.cancelActivation()
	// modal
	expReq := &xdgForeignExportRequest{p: p, exported: 103, stopCh: make(chan struct{})}
	expReq.destroyExported()
	p.activeExports = map[uintptr]*window{104: w}
	p.releaseExportedHandle(104)
	// touch
	s := &inputSeat{input: &input{p: p}, touchProxy: 105, tabletObjects: map[uintptr]uint32{106: 0}, tabletSeat: 107}
	s.touchCapabilities(false)
	// tablet
	s.releaseTabletObject(106)
	s.closeTablet()
	// dnd
	offer := &selectionOffer{proxy: 108}
	s.releaseOffer(offer)
	// clipboard closeDataDevice must skip version() under skipNativeCleanup
	s.dataDevice = 109
	s.closeDataDevice()
	// platform globals
	p.outputs[110] = &output{id: 1, xdgOutput: 111, version: 3}
	p.removeOutputGlobal(1)
	p.xdgExporterID = 2
	p.xdgExporter = 112
	p.removeExporterGlobal(2)
	// destroyWrapper & flushDisplay
	p.destroyWrapper(200)
	p.flushDisplay()
	// destroyFeedbackLocked when feedbackTokens starts nil
	p.feedbackTokens = nil
	p.feedbackMu.Lock()
	p.destroyFeedbackLocked(301)
	p.feedbackMu.Unlock()
	if tok, ok := p.feedbackTokens[301]; !ok || tok != 0 {
		t.Fatalf("destroyFeedbackLocked(nil map) under hold = (%d, %v), want (0, true)", tok, ok)
	}

	if marshalCalls.Load() != 0 || flushCalls.Load() != 0 || versionCalls.Load() != 0 || wrapperCalls.Load() != 0 || len(destroyed) != 0 {
		t.Fatalf("native call leaked under hold: marshal=%d flush=%d version=%d wrapper=%d destroyed=%v",
			marshalCalls.Load(), flushCalls.Load(), versionCalls.Load(), wrapperCalls.Load(), destroyed)
	}
	for _, proxy := range tracked {
		if _, ok := p.proxies[proxy]; !ok {
			t.Fatalf("proxy %d lost from p.proxies under hold (bypass forget?)", proxy)
		}
		if p.tokens[proxy] != 0 {
			t.Fatalf("proxy %d retained listener token under hold", proxy)
		}
	}

	// Clearing the hold before the terminal decision point destroys every retained proxy exactly once.
	p.activeDestroyHolds.Store(0)
	p.releaseNativeResources(nil)
	for _, proxy := range append(tracked, 301) {
		if destroyed[proxy] != 1 {
			t.Fatalf("proxy %d destroyed %d times, want 1", proxy, destroyed[proxy])
		}
	}
}
