//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"errors"
	"slices"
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

	p := &Platform{wake: [2]int{-1, -1}}
	drainPosted := func() {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
	}
	// Without any WebView query or mount, WPE manager stays nil (zero overhead).
	h := &webViewTestHandler{}
	w := &window{p: p, handler: h, scale: 1}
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

type webViewTextLinesHandler struct {
	webViewTestHandler
	known map[string]bool
}

func (h *webViewTextLinesHandler) TextLines(id string) (platform.AccessibleText, bool) {
	return platform.AccessibleText{}, h.known[id]
}

func TestWaylandIMECurrentTextFieldForWebView(t *testing.T) {
	t.Setenv("AMBI_WPE_DISABLE", "1")
	p := &Platform{wake: [2]int{-1, -1}}
	h := &webViewTextLinesHandler{known: map[string]bool{"root/editor": true}}
	w := &window{p: p, handler: h, scale: 1}
	seat := &inputSeat{input: &input{p: p}, seatTextInput: seatTextInput{textWindow: w}}

	isCurrent := func() bool {
		return seat.matchesTextField(seat.textWindow, seat.session(), seat.field, false)
	}

	// Regular self-drawn text field works via TextLinesHandler.
	seat.field = "root/editor"
	if !isCurrent() {
		t.Fatal("matchesTextField = false for known TextLines field")
	}
	// Unknown ID is rejected when not a live WebView host.
	seat.field = "root/wv"
	w.textInput = &platform.TextInput{ID: "root/wv"}
	if isCurrent() {
		t.Fatal("matchesTextField = true before WebView host exists")
	}
	// Live WebView host matching seat.field and w.textInput.ID is accepted.
	w.ensureWebHosts().AddTestScaleHost("root/wv", 1, nil)
	if !isCurrent() {
		t.Fatal("matchesTextField = false for live matching WebView host")
	}
	// Mismatched field ID is rejected even when WebView host exists.
	seat.field = "root/other"
	if isCurrent() {
		t.Fatal("matchesTextField = true for mismatched field ID")
	}
	seat.field = "root/wv"
	// Closed window is always rejected.
	w.closed = true
	if w.hasWebHost("root/wv") || isCurrent() {
		t.Fatal("closed window must report false for hasWebHost/matchesTextField")
	}
}

type fakeWaylandGLibOps struct {
	fd         int32
	onDispatch func()
}

func (f *fakeWaylandGLibOps) Acquire(uintptr) bool { return true }
func (f *fakeWaylandGLibOps) Prepare(uintptr, *int32) bool {
	return false
}
func (f *fakeWaylandGLibOps) Query(_ uintptr, _ int32, timeoutMs *int32, out *linuxwpe.GPollFD, nFDs int32) int32 {
	*timeoutMs = -1
	if nFDs > 0 {
		*out = linuxwpe.GPollFD{Fd: f.fd, Events: uint16(unix.POLLIN)}
	}
	return 1
}
func (f *fakeWaylandGLibOps) Check(_ uintptr, _ int32, fds *linuxwpe.GPollFD, nFDs int32) bool {
	if nFDs <= 0 || fds == nil {
		return false
	}
	s := unsafe.Slice(fds, int(nFDs))
	return s[0].Revents != 0
}
func (f *fakeWaylandGLibOps) Dispatch(uintptr) {
	if f.onDispatch != nil {
		f.onDispatch()
	}
}
func (f *fakeWaylandGLibOps) Release(uintptr) {}

func TestWaylandWPEWakePipeNoSpuriousPoll(t *testing.T) {
	var wake [2]int
	if err := unix.Pipe2(wake[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(wake[0])
	defer unix.Close(wake[1])

	var dpyPipe [2]int
	if err := unix.Pipe2(dpyPipe[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dpyPipe[0])
	defer unix.Close(dpyPipe[1])

	var glibPipe [2]int
	if err := unix.Pipe2(glibPipe[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(glibPipe[0])
	defer unix.Close(glibPipe[1])

	var p *Platform
	postedRan := 0
	ops := &fakeWaylandGLibOps{
		fd: int32(glibPipe[0]),
		onDispatch: func() {
			var b [8]byte
			_, _ = unix.Read(glibPipe[0], b[:])
			p.Post(func() { postedRan++ })
		},
	}
	p = &Platform{
		client: &client{
			fd:              func(uintptr) int32 { return int32(dpyPipe[0]) },
			dispatchPending: func(uintptr) int32 { return 0 },
			prepareRead:     func(uintptr) int32 { return 0 },
			cancelRead:      func(uintptr) {},
			flush:           func(uintptr) int32 { return 0 },
		},
		wake:    wake,
		windows: make(map[uintptr]*window),
	}
	p.wpe = linuxwpe.NewTestManager(p.Post, ops)

	// Trigger one WPE GLib event; CheckAndDispatch posts onto p, which writes to p.wake[1].
	if _, err := unix.Write(glibPipe[1], []byte{1}); err != nil {
		t.Fatal(err)
	}
	p.iterate()
	if p.err != nil {
		t.Fatalf("first iterate err: %v", p.err)
	}

	// Next iterate executes the posted callback and enters PrepareAndPoll with a short window.
	// Wake pipe must already be drained so ppoll does not immediately wake spuriously.
	w := &window{p: p, handler: &webViewTestHandler{}, scale: 1}
	w.pacing.configured = true
	w.pacing.callbackDue = time.Now().Add(20 * time.Millisecond)
	p.windows[1] = w
	beforeWakeups := p.wpe.Bridge().PpollWakeups
	p.iterate()
	if p.err != nil {
		t.Fatalf("second iterate err: %v", p.err)
	}
	if postedRan != 1 {
		t.Fatalf("postedRan = %d, want 1", postedRan)
	}
	if got := p.wpe.Bridge().PpollWakeups - beforeWakeups; got != 0 {
		t.Fatalf("spurious ppoll wakeups after WPE Post = %d, want 0", got)
	}
}

func TestWaylandScaleChangeSyncsWebHosts(t *testing.T) {
	h := new(resizeRecorder)
	bound := uint32(6)
	p := &Platform{
		client:  &client{version: func(uintptr) uint32 { return bound }},
		outputs: map[uintptr]*output{90: {scale: 2}},
		wake:    [2]int{-1, -1},
	}
	w := &window{
		p:          p,
		handler:    h,
		width:      400,
		height:     300,
		scale:      1,
		fractional: 31,
		scale120:   120,
		outputs:    make(map[uintptr]bool),
	}
	var gotScales []float64
	w.webHosts = linuxwpe.NewManager(p.Post).NewWindowHosts(linuxwpe.WindowCallbacks{
		Scale: func() float32 { return w.scale },
		Live:  func() bool { return !w.closed },
	})
	w.webHosts.AddTestScaleHost("wv", 1, func(sc float64) {
		gotScales = append(gotScales, sc)
	})

	// Scale changes 1 -> 2 -> 1.5 -> 1 with logical size 400x300 unchanged.
	for _, s120 := range []int32{240, 180, 120, 120} {
		w.scale120 = s120
		w.updateSize()
	}

	want := []float64{2, 1.5, 1}
	if !slices.Equal(gotScales, want) {
		t.Fatalf("SyncScale notifications = %v, want %v", gotScales, want)
	}
}
