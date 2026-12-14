//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"errors"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
	"golang.org/x/sys/unix"
)

type webViewTestHandler struct {
	platform.Handler
	events []struct {
		id string
		ev any
	}
}

func (h *webViewTestHandler) HostEvent(id string, ev any) {
	h.events = append(h.events, struct {
		id string
		ev any
	}{id: id, ev: ev})
}

func TestWebViewLazyAndUnavailableFallback(t *testing.T) {
	t.Setenv("AMBI_WPE_DISABLE", "1")

	p := &plat{scale: 1, pipeW: -1}
	drainPosted := func() {
		p.mu.Lock()
		q := p.queue
		p.queue = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
	}
	h := &webViewTestHandler{}
	w := &window{p: p, h: h}

	// Without any WebView query or mount, WPE manager stays nil (zero overhead).
	w.SyncHosts(nil)
	if p.wpe != nil {
		t.Fatal("SyncHosts(nil) eagerly allocated p.wpe")
	}
	if w.webHosts != nil {
		t.Fatal("SyncHosts(nil) eagerly allocated w.webHosts")
	}
	if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("HostCommand before init = %v, want ErrUnsupported", err)
	}
	if snap := w.HostSnapshot("wv"); snap.Pixels != nil {
		t.Fatalf("HostSnapshot before init = %+v, want empty", snap)
	}
	if w.HostPointer("wv", platform.PointerEvent{}) || w.HostScroll("wv", platform.ScrollEvent{}) ||
		w.HostKey("wv", platform.KeyEvent{}) || w.HostIME("wv", platform.HostIMEEvent{}) {
		t.Fatal("Host input methods before init must return false")
	}

	// Non-WebView host kind never triggers WPE probing.
	if w.SupportsHost(platform.HostKind(99)) || w.HostIsComposited(platform.HostKind(99)) {
		t.Fatal("unknown HostKind must report unsupported")
	}
	if p.wpe != nil {
		t.Fatal("unknown HostKind eagerly allocated p.wpe")
	}

	// With AMBI_WPE_DISABLE=1, probing gracefully degrades to ErrUnsupported.
	if w.SupportsHost(platform.HostWebView) {
		t.Fatal("SupportsHost(HostWebView) = true with AMBI_WPE_DISABLE=1")
	}
	if w.HostIsComposited(platform.HostWebView) {
		t.Fatal("HostIsComposited(HostWebView) = true with AMBI_WPE_DISABLE=1")
	}
	if p.wpe == nil || p.wpe.Active() {
		t.Fatalf("p.wpe after fallback = %v (active=%v), want inactive manager", p.wpe, p.wpe != nil && p.wpe.Active())
	}

	spec := platform.HostSpec{
		ID:   "main/wv",
		Kind: platform.HostWebView,
		Rect: platform.Rect{X: 0, Y: 0, W: 300, H: 200},
		Clip: platform.Rect{X: 0, Y: 0, W: 300, H: 200},
		Mode: platform.HostLive,
	}
	w.SyncHosts([]platform.HostSpec{spec})
	w.SyncHosts([]platform.HostSpec{spec}) // duplicate sync must not emit duplicate error
	drainPosted()
	if len(h.events) != 1 {
		t.Fatalf("HostEvent count = %d, want 1", len(h.events))
	}
	ev, ok := h.events[0].ev.(platform.WebViewEvent)
	if !ok || h.events[0].id != "main/wv" || ev.Kind != platform.WebViewEventLoad || !errors.Is(ev.Err, platform.ErrUnsupported) {
		t.Fatalf("unexpected fallback event: %+v", h.events[0])
	}

	// Unmounting clears failure record so a future mount reports again cleanly.
	w.SyncHosts(nil)
	w.SyncHosts([]platform.HostSpec{spec})
	drainPosted()
	if len(h.events) != 2 {
		t.Fatalf("HostEvent count after remount = %d, want 2", len(h.events))
	}

	// ClearWebsiteData posts ErrUnsupported onto the platform queue.
	doneCh := make(chan error, 1)
	p.ClearWebsiteData(func(err error) { doneCh <- err })
	drainPosted()
	select {
	case err := <-doneCh:
		if !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("ClearWebsiteData err = %v, want ErrUnsupported", err)
		}
	default:
		t.Fatal("ClearWebsiteData did not post callback")
	}

	w.closeWebHosts()
	p.wpe.Close()
}

type fakeX11GLibOps struct {
	fd         int32
	onDispatch func()
}

func (f *fakeX11GLibOps) Acquire(uintptr) bool { return true }
func (f *fakeX11GLibOps) Prepare(uintptr, *int32) bool {
	return false
}
func (f *fakeX11GLibOps) Query(_ uintptr, _ int32, timeoutMs *int32, out *linuxwpe.GPollFD, nFDs int32) int32 {
	*timeoutMs = -1
	if nFDs > 0 {
		*out = linuxwpe.GPollFD{Fd: f.fd, Events: uint16(unix.POLLIN)}
	}
	return 1
}
func (f *fakeX11GLibOps) Check(_ uintptr, _ int32, fds *linuxwpe.GPollFD, nFDs int32) bool {
	if nFDs <= 0 || fds == nil {
		return false
	}
	s := unsafe.Slice(fds, int(nFDs))
	return s[0].Revents != 0
}
func (f *fakeX11GLibOps) Dispatch(uintptr) {
	if f.onDispatch != nil {
		f.onDispatch()
	}
}
func (f *fakeX11GLibOps) Release(uintptr) {}

func TestX11WPEWakePipeNoSpuriousPoll(t *testing.T) {
	var wake [2]int
	if err := syscall.Pipe2(wake[:], syscall.O_NONBLOCK|syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(wake[0])
	defer syscall.Close(wake[1])

	var xPipe [2]int
	if err := syscall.Pipe2(xPipe[:], syscall.O_NONBLOCK|syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(xPipe[0])
	defer syscall.Close(xPipe[1])

	var glibPipe [2]int
	if err := syscall.Pipe2(glibPipe[:], syscall.O_NONBLOCK|syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(glibPipe[0])
	defer syscall.Close(glibPipe[1])

	var p *plat
	postedRan := 0
	ops := &fakeX11GLibOps{
		fd: int32(glibPipe[0]),
		onDispatch: func() {
			var b [8]byte
			_, _ = syscall.Read(glibPipe[0], b[:])
			p.Post(func() { postedRan++ })
		},
	}
	p = &plat{
		x: &xlibAPI{
			pending:      func(uintptr) int32 { return 0 },
			eventsQueued: func(uintptr, int32) int32 { return 0 },
		},
		fd:    xPipe[0],
		pipeR: wake[0],
		pipeW: wake[1],
		scale: 1,
	}
	p.wpe = linuxwpe.NewTestManager(p.Post, ops)

	// 1. Trigger GLib event; wait() dispatches it and p.Post writes to p.pipeW.
	if _, err := syscall.Write(glibPipe[1], []byte{1}); err != nil {
		t.Fatal(err)
	}
	p.wait(50 * time.Millisecond)

	// 2. Next runPosted drains p.pipeR and runs the posted callback.
	p.runPosted()
	if postedRan != 1 {
		t.Fatalf("postedRan = %d, want 1", postedRan)
	}

	// 3. Subsequent wait() must time out cleanly with 0 wakeups (no stale pipe byte).
	beforeWakeups := p.wpe.Bridge().PpollWakeups
	p.wait(15 * time.Millisecond)
	if got := p.wpe.Bridge().PpollWakeups - beforeWakeups; got != 0 {
		t.Fatalf("spurious ppoll wakeups after WPE Post = %d, want 0", got)
	}
}
