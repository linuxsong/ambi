//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

type x11LifecycleSpyHandler struct {
	platform.Handler
	closedCount int
	onClosed    func()
	dragEvents  []platform.ExternalDragEvent
	onDrag      func(platform.ExternalDragEvent)
}

func (h *x11LifecycleSpyHandler) Closed() {
	h.closedCount++
	if h.onClosed != nil {
		h.onClosed()
	}
}
func (h *x11LifecycleSpyHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	h.dragEvents = append(h.dragEvents, e)
	if h.onDrag != nil {
		h.onDrag(e)
	}
	return platform.DragNone
}

func TestX11CloseDragLeaveReentrancySingleRetire(t *testing.T) {
	p := &plat{windows: make(map[uint64]*window)}
	p.renderAbandoned.Store(true) // skip Xlib calls when closing synthetic window
	h := &x11LifecycleSpyHandler{}
	var w *window
	h.onDrag = func(e platform.ExternalDragEvent) {
		if e.Kind == platform.ExternalDragLeave {
			if !w.closed {
				t.Error("w.closed must already be true before ExternalDragLeave on close")
			}
			w.Close()
		}
	}
	w = &window{
		p:    p,
		h:    h,
		id:   0x9001,
		xdnd: xdndDragState{active: true, source: 0x77},
	}
	p.windows[w.id] = w
	p.order = []*window{w}

	w.Close()
	w.Close()

	if h.closedCount != 1 {
		t.Fatalf("Closed called %d times, want 1", h.closedCount)
	}
	if len(h.dragEvents) != 1 || h.dragEvents[0].Kind != platform.ExternalDragLeave {
		t.Fatalf("drag events = %+v, want single ExternalDragLeave", h.dragEvents)
	}
	if len(p.windows) != 0 || len(p.order) != 0 {
		t.Fatalf("window remained registered after Close: windows=%d order=%d", len(p.windows), len(p.order))
	}
}

type x11LifecycleTraySpy struct{ platform.TrayHandler }

func (*x11LifecycleTraySpy) Activated() {}

func TestX11ShutdownAndQuitRejectWindowTrayCreation(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(*plat)
	}{
		{name: "shuttingDown", prep: func(p *plat) { p.advanceLifecycle(lifecycleShuttingDown) }},
		{name: "quit", prep: func(p *plat) { p.advanceLifecycle(lifecycleQuitting) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &plat{dpy: 1, windows: make(map[uint64]*window)}
			tc.prep(p)
			tr := &x11Tray{p: p}
			winErr := error(nil)
			_, winErr = p.NewWindow(platform.WindowOptions{Width: 100, Height: 100}, &x11LifecycleSpyHandler{})
			if winErr == nil || !strings.Contains(winErr.Error(), "stopped") {
				t.Fatalf("NewWindow err = %v, want stopped error", winErr)
			}
			_, trayErr := p.NewTray(platform.TraySpec{}, &x11LifecycleTraySpy{})
			if trayErr == nil || !strings.Contains(trayErr.Error(), "stopped") {
				t.Fatalf("NewTray err = %v, want stopped error", trayErr)
			}
			_, panelErr := p.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 100, Height: 100}, &x11LifecycleSpyHandler{})
			if panelErr == nil || !strings.Contains(panelErr.Error(), "stopped") {
				t.Fatalf("NewTrayPanel err = %v, want stopped error", panelErr)
			}
		})
	}
}

func TestX11AbandoningIsStickyAndHoldDestroyFFIGuard(t *testing.T) {
	var destroyCalls, flushCalls, closeCalls, checkEventCalls int
	p := &plat{
		dpy:     1,
		pipeR:   -1,
		pipeW:   -1,
		windows: make(map[uint64]*window),
		x: &xlibAPI{
			unmapWindow:     func(uintptr, uint64) int32 { return 0 },
			destroyWindow:   func(uintptr, uint64) int32 { destroyCalls++; return 0 },
			flush:           func(uintptr) int32 { flushCalls++; return 0 },
			closeDisplay:    func(uintptr) int32 { closeCalls++; return 0 },
			checkTypedEvent: func(uintptr, int32, *xEvent) int32 { checkEventCalls++; return 0 },
		},
	}
	w := &window{p: p, id: 10, h: &x11LifecycleSpyHandler{}}
	p.windows[w.id] = w
	p.order = []*window{w}
	p.clipWaits = []clipWait{{req: selRequest{requestor: 1}}}

	rel := w.HoldDestroy()
	if rel == nil {
		t.Fatal("HoldDestroy returned nil on active window")
	}
	w.Close()
	flushCalls = 0
	p.shutdown()
	if !p.isAbandoning() || !p.isDead() {
		t.Fatalf("lifecycle after abandoned shutdown = %v, want >= Abandoning/Dead", p.lifecycleState())
	}
	if checkEventCalls != 0 {
		t.Fatalf("finishClipboard polled X events under hold: %d", checkEventCalls)
	}
	rel()
	if !p.skipNativeCleanup() {
		t.Fatal("skipNativeCleanup flipped false after hold released in Abandoning state")
	}
	w.finishDestroy()
	if destroyCalls != 0 || flushCalls != 0 || closeCalls != 0 {
		t.Fatalf("native cleanup ran after Abandoning: destroy=%d flush=%d close=%d", destroyCalls, flushCalls, closeCalls)
	}

	g := platform.NewFFIGuard(func() {})
	defer g.DisarmWatchdog()
	p2 := &plat{ffi: g, pipeR: -1, pipeW: -1, windows: make(map[uint64]*window)}
	w2 := &window{p: p2}
	g.Catch("x11-hold-ffi")
	if hold := w2.HoldDestroy(); hold != nil {
		t.Fatal("HoldDestroy succeeded while ffiTripped")
	}
}

func startX11TestSessionBus(t *testing.T) {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon unavailable")
	}
	cmd := exec.Command(bin, "--session", "--nofork", "--address=unix:tmpdir="+t.TempDir(), "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr[:len(addr)-1])
}

type x11PortalVersionProp struct{ version uint32 }

func (p x11PortalVersionProp) Get(string, string) (dbus.Variant, *dbus.Error) {
	return dbus.MakeVariant(p.version), nil
}

type x11HangingRequest struct{ closed chan struct{} }

func (r *x11HangingRequest) Close() *dbus.Error {
	select {
	case r.closed <- struct{}{}:
	default:
	}
	return nil
}

type x11HangingOpenURIPortal struct {
	conn   *dbus.Conn
	called chan struct{}
	closed chan struct{}
}

func (f *x11HangingOpenURIPortal) OpenURI(sender dbus.Sender, _ string, _ string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	tok, _ := opts["handle_token"].Value().(string)
	senderName := strings.TrimPrefix(strings.ReplaceAll(string(sender), ".", "_"), ":")
	path := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + senderName + "/" + tok)
	_ = f.conn.Export(&x11HangingRequest{closed: f.closed}, path, "org.freedesktop.portal.Request")
	select {
	case f.called <- struct{}{}:
	default:
	}
	return path, nil
}

func TestX11OutboundBarrierQuitShutdownAbortAndRace(t *testing.T) {
	newPlat := func() *plat {
		p := &plat{pipeR: -1, pipeW: -1, windows: make(map[uint64]*window)}
		p.Services = linuxdesktop.New("x11", p.Post)
		p.Services.BindOutboundBarrier(&p.outbound)
		return p
	}
	drain := func(p *plat) {
		p.mu.Lock()
		q := p.queue
		p.queue = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
	}

	t.Run("nil-services-and-fire-and-forget", func(t *testing.T) {
		pNoSvc := &plat{pipeR: -1, pipeW: -1, windows: make(map[uint64]*window)}
		var errs [4]error
		pNoSvc.OpenURL(context.Background(), "https://example.com", nil, func(err error) { errs[0] = err })
		pNoSvc.OpenFile(context.Background(), "/tmp/a", nil, func(err error) { errs[1] = err })
		pNoSvc.RevealFile(context.Background(), "/tmp/a", nil, func(err error) { errs[2] = err })
		pNoSvc.TrashFile(context.Background(), "/tmp/a", nil, func(err error) { errs[3] = err })
		drain(pNoSvc)
		for i, err := range errs {
			if !errors.Is(err, platform.ErrUnavailable) {
				t.Fatalf("nil Services[%d] = %v, want ErrUnavailable", i, err)
			}
		}

		tmp := t.TempDir()
		target := filepath.Join(tmp, "x11-ff.txt")
		if err := os.WriteFile(target, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(tmp, "no-bus"))
		p := newPlat()
		p.TrashFile(context.Background(), target, nil, nil)
		deadline := time.Now().Add(3 * time.Second)
		for _, err := os.Stat(target); !os.IsNotExist(err); _, err = os.Stat(target) {
			if time.Now().After(deadline) {
				t.Fatalf("fire-and-forget TrashFile did not move file: %v", err)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if p.outbound.PendingCount() != 0 {
			t.Fatalf("fire-and-forget entered pending: %d", p.outbound.PendingCount())
		}
	})

	t.Run("preserve-settled-result-abort-and-closed-callback-barrier", func(t *testing.T) {
		tmp := t.TempDir()
		target := filepath.Join(tmp, "keep-result.txt")
		if err := os.WriteFile(target, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(tmp, "no-bus"))

		posted := make(chan struct{}, 8)
		p := newPlat()
		p.Services = linuxdesktop.New("x11", func(fn func()) {
			p.Post(fn)
			posted <- struct{}{}
		})
		p.Services.BindOutboundBarrier(&p.outbound)
		trashErr := errors.New("unset")
		var trashCalls, shareCalls int
		var shareErr error
		p.TrashFile(context.Background(), target, nil, func(err error) {
			trashCalls++
			trashErr = err
		})
		// Wait for TrashFile itself to settle via Services post func before posting Share/Quit.
		select {
		case <-posted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for TrashFile settle")
		}
		p.Share(context.Background(), nil, platform.ShareData{}, platform.Rect{}, func(err error) {
			shareCalls++
			shareErr = err
		})
		p.Quit()
		// Quitting blocks fire-and-forget and cancels new calls.
		var postQuitErr error
		p.OpenURL(context.Background(), "https://example.com/q", nil, func(err error) { postQuitErr = err })
		p.OpenURL(context.Background(), "https://example.com/q-ff", nil, nil)
		// Run shutdown without draining p.queue: DrainOnShutdown must preserve settled TrashFile=nil and Share=ErrUnsupported.
		p.shutdown()
		if trashCalls != 1 || trashErr != nil {
			t.Fatalf("TrashFile across Quit/shutdown = (calls=%d err=%v), want (1, nil)", trashCalls, trashErr)
		}
		if shareCalls != 1 || !errors.Is(shareErr, platform.ErrUnsupported) {
			t.Fatalf("Share across Quit/shutdown = (calls=%d err=%v), want (1, ErrUnsupported)", shareCalls, shareErr)
		}
		if !errors.Is(postQuitErr, platform.ErrCanceled) {
			t.Fatalf("post-Quit OpenURL = %v, want ErrCanceled", postQuitErr)
		}

		// abortFromFFI discards pending handles silently.
		pAbort := newPlat()
		var abortRan bool
		pAbort.OpenURL(context.Background(), "https://example.com/abort", nil, func(error) { abortRan = true })
		pAbort.abortFromFFI()
		pAbort.minimalTeardownOnFatal()
		if abortRan || pAbort.outbound.PendingCount() != 0 || !pAbort.outbound.IsShuttingDown() {
			t.Fatalf("abortFromFFI leaked: ran=%v pending=%d", abortRan, pAbort.outbound.PendingCount())
		}

		// Handler.Closed() invoked during shutdown sees BeginShutdown already active.
		pClose := newPlat()
		pClose.renderAbandoned.Store(true)
		var nestedCalls int
		w := &window{p: pClose, id: 0x42}
		w.h = &x11LifecycleSpyHandler{onClosed: func() {
			pClose.OpenURL(context.Background(), "https://example.com/in-closed", nil, func(error) { nestedCalls++ })
			pClose.TrashFile(context.Background(), target, nil, func(error) { nestedCalls++ })
			pClose.Share(context.Background(), nil, platform.ShareData{}, platform.Rect{}, func(error) { nestedCalls++ })
		}}
		pClose.windows[w.id] = w
		pClose.order = []*window{w}
		pClose.shutdown()
		if nestedCalls != 0 || pClose.outbound.PendingCount() != 0 {
			t.Fatalf("Handler.Closed() outbound not blocked: calls=%d pending=%d",
				nestedCalls, pClose.outbound.PendingCount())
		}
	})

	t.Run("window-handle-evaluated-on-ui-thread-race-free", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(tmp, "no-bus"))
		t.Setenv("PATH", tmp)
		p := newPlat()
		w := &window{p: p, id: 0x1234}
		var wg sync.WaitGroup
		wg.Add(3)
		done := func(error) { wg.Done() }
		p.OpenURL(context.Background(), "https://example.com/r", w, done)
		p.OpenFile(context.Background(), "/tmp/r.txt", w, done)
		p.RevealFile(context.Background(), "/tmp/r.txt", w, done)
		// Mutate w.closed immediately after UI-thread dispatch; workers must not read w.
		w.closed = true
		p.Quit()
		p.shutdown()
		drain(p)
		wg.Wait()
	})

	t.Run("hung-portal-openuri-cancels-on-quit-without-goroutine-leak", func(t *testing.T) {
		startX11TestSessionBus(t)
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
		portal := &x11HangingOpenURIPortal{
			conn:   conn,
			called: make(chan struct{}, 2),
			closed: make(chan struct{}, 2),
		}
		portalPath := dbus.ObjectPath("/org/freedesktop/portal/desktop")
		if err := conn.Export(portal, portalPath, "org.freedesktop.portal.OpenURI"); err != nil {
			t.Fatal(err)
		}
		if err := conn.Export(x11PortalVersionProp{version: 4}, portalPath, "org.freedesktop.DBus.Properties"); err != nil {
			t.Fatal(err)
		}
		reply, err := conn.RequestName("org.freedesktop.portal.Desktop", dbus.NameFlagDoNotQueue)
		if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
			t.Fatalf("RequestName failed: (%v, %v)", reply, err)
		}
		t.Setenv("PATH", t.TempDir())
		baseG := runtime.NumGoroutine()
		p := newPlat()
		var gotErr error
		doneCh := make(chan struct{}, 1)
		p.Services = linuxdesktop.New("x11", func(fn func()) {
			go func() {
				fn()
				doneCh <- struct{}{}
			}()
		})
		p.Services.BindOutboundBarrier(&p.outbound)
		p.OpenURL(context.Background(), "https://example.com/x11-hang", nil, func(err error) { gotErr = err })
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
		p := newPlat()
		p.Quit()
		var gotErr error
		p.OpenExternalURL(context.Background(), "https://example.com/promoted", "", "", func(err error) { gotErr = err })
		if p.outbound.PendingCount() != 1 {
			t.Fatalf("promoted OpenExternalURL did not use host barrier: pending=%d, want 1", p.outbound.PendingCount())
		}
		drain(p)
		if !errors.Is(gotErr, platform.ErrCanceled) {
			t.Fatalf("promoted OpenExternalURL after Quit = %v, want ErrCanceled", gotErr)
		}

		pAbort := newPlat()
		var abortRan bool
		pAbort.OpenExternalURL(context.Background(), "https://example.com/promoted-abort", "", "", func(error) { abortRan = true })
		pAbort.abortFromFFI()
		pAbort.minimalTeardownOnFatal()
		drain(pAbort)
		if abortRan || pAbort.outbound.PendingCount() != 0 {
			t.Fatalf("promoted OpenExternalURL leaked across abortFromFFI: ran=%v pending=%d",
				abortRan, pAbort.outbound.PendingCount())
		}
	})
}
