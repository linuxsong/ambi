//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

type testWindowHandler struct {
	platform.Handler
	allow  func(string) bool
	events []platform.WebViewEvent
}

func (h *testWindowHandler) HostAllowNavigation(_, u string) bool {
	if h.allow != nil {
		return h.allow(u)
	}
	return platform.DefaultWebNavigation(u)
}

func (h *testWindowHandler) HostEvent(_ string, ev any) {
	if wv, ok := ev.(platform.WebViewEvent); ok {
		h.events = append(h.events, wv)
	}
}

func TestManagerUnavailableFallback(t *testing.T) {
	t.Setenv("AMBI_WPE_DISABLE", "1")
	var posted []func()
	mgr := NewManager(func(fn func()) { posted = append(posted, fn) })
	defer mgr.Close()

	if mgr.Available() {
		t.Fatal("Available() = true when AMBI_WPE_DISABLE=1")
	}
	if mgr.Active() {
		t.Fatal("Active() = true when unavailable")
	}

	h := &testWindowHandler{}
	wh := mgr.NewWindowHosts(WindowCallbacks{
		Post:    func(fn func()) { posted = append(posted, fn) },
		Scale:   func() float32 { return 1 },
		Live:    func() bool { return true },
		Handler: func() platform.Handler { return h },
	})
	defer wh.Close()

	if wh.SupportsHost(platform.HostWebView) {
		t.Fatal("SupportsHost(HostWebView) = true when unavailable")
	}
	if wh.HostIsComposited(platform.HostWebView) {
		t.Fatal("HostIsComposited(HostWebView) = true when unavailable")
	}

	r := platform.Rect{W: 300, H: 200}
	wh.SyncHosts([]platform.HostSpec{{ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive}})
	for _, fn := range posted {
		fn()
	}
	posted = nil
	if len(h.events) != 1 || h.events[0].Kind != platform.WebViewEventLoad || !errors.Is(h.events[0].Err, platform.ErrUnsupported) {
		t.Fatalf("fallback events = %+v, want single Load(ErrUnsupported)", h.events)
	}

	// Second SyncHosts for the same failed ID must not emit a duplicate error.
	wh.SyncHosts([]platform.HostSpec{{ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive}})
	for _, fn := range posted {
		fn()
	}
	posted = nil
	if len(h.events) != 1 {
		t.Fatalf("duplicate fallback events = %+v", h.events)
	}

	if err := wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("HostCommand fallback = %v, want ErrUnsupported", err)
	}
	if snap := wh.HostSnapshot("web"); snap.Pixels != nil {
		t.Fatalf("HostSnapshot fallback = %+v, want zero", snap)
	}
	if wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerMove}) {
		t.Fatal("HostPointer returned true when unavailable")
	}
	if wh.HostScroll("web", platform.ScrollEvent{DY: 10}) {
		t.Fatal("HostScroll returned true when unavailable")
	}
	if wh.HostKey("web", platform.KeyEvent{Down: true, Key: "a"}) {
		t.Fatal("HostKey returned true when unavailable")
	}
	if wh.HostIME("web", platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: "a"}) {
		t.Fatal("HostIME returned true")
	}

	// ClearWebsiteData degrades cleanly and tolerates nil callback.
	mgr.ClearWebsiteData(nil)
	var clearErr error
	mgr.ClearWebsiteData(func(err error) { clearErr = err })
	for _, fn := range posted {
		fn()
	}
	if !errors.Is(clearErr, platform.ErrUnsupported) {
		t.Fatalf("ClearWebsiteData fallback err = %v, want ErrUnsupported", clearErr)
	}
}

// -----------------------------------------------------------------------------
// Real WPEPlatform 2.54.3+ Integration Tests (skipped when system WPE is absent)
// -----------------------------------------------------------------------------

// WebKit/WTF pins its main RunLoop to the first OS thread that initializes it.
// Real ambi apps run on Platform.Run's single locked UI thread; tests route all
// WPE/GLib calls through one dedicated locked OS thread so every test runs on
// WTF's main thread without calling runtime.Goexit inside that worker.
var (
	wpeThreadOnce sync.Once
	wpeThreadCh   chan func()
)

type wpeTestSkip struct{ msg string }
type wpeTestFail struct{ msg string }

func runOnWPEThread(t *testing.T, fn func()) {
	t.Helper()
	if _, err := LoadRuntime(); err != nil {
		t.Skipf("WPEPlatform 2.54.3+ runtime unavailable: %v", err)
	}
	wpeThreadOnce.Do(func() {
		wpeThreadCh = make(chan func())
		go func() {
			runtime.LockOSThread()
			for f := range wpeThreadCh {
				f()
			}
		}()
	})
	var recovered any
	done := make(chan struct{})
	wpeThreadCh <- func() {
		defer close(done)
		defer func() { recovered = recover() }()
		fn()
	}
	<-done
	switch v := recovered.(type) {
	case nil:
	case wpeTestSkip:
		t.Skip(v.msg)
	case wpeTestFail:
		t.Fatal(v.msg)
	default:
		panic(v)
	}
}

func wpeFailf(format string, args ...any) {
	panic(wpeTestFail{msg: fmt.Sprintf(format, args...)})
}

type wpeTestHarness struct {
	mgr    *Manager
	wh     *WindowHosts
	h      *testWindowHandler
	scale  float32
	posted []func()
}

func withWPEHarness(t *testing.T, allow func(string) bool, body func(*wpeTestHarness)) {
	t.Helper()
	runOnWPEThread(t, func() {
		th := &wpeTestHarness{
			h:     &testWindowHandler{allow: allow},
			scale: 1,
		}
		post := func(fn func()) { th.posted = append(th.posted, fn) }
		th.mgr = NewManager(post)
		if !th.mgr.Available() {
			th.mgr.Close()
			panic(wpeTestSkip{msg: "WPE headless display unavailable"})
		}
		th.wh = th.mgr.NewWindowHosts(WindowCallbacks{
			Post:    post,
			Scale:   func() float32 { return th.scale },
			Live:    func() bool { return true },
			Handler: func() platform.Handler { return th.h },
		})
		defer func() {
			th.wh.Close()
			th.mgr.Close()
		}()
		body(th)
	})
}

func (th *wpeTestHarness) drainPosted() {
	for len(th.posted) > 0 {
		q := th.posted
		th.posted = nil
		for _, fn := range q {
			fn()
		}
	}
}

func (th *wpeTestHarness) pumpFor(d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		th.drainPosted()
		rem := time.Until(deadline)
		if rem > 25*time.Millisecond {
			rem = 25 * time.Millisecond
		}
		if rem < 0 {
			rem = 0
		}
		if th.mgr.Active() {
			_, _ = th.mgr.Bridge().Iterate(nil, rem)
		} else {
			time.Sleep(rem)
		}
		th.drainPosted()
	}
}

func (th *wpeTestHarness) pumpUntil(timeout time.Duration, pred func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		th.drainPosted()
		if pred() {
			return true
		}
		rem := time.Until(deadline)
		if rem > 20*time.Millisecond {
			rem = 20 * time.Millisecond
		}
		if th.mgr.Active() {
			_, _ = th.mgr.Bridge().Iterate(nil, rem)
		} else {
			time.Sleep(rem)
		}
		th.drainPosted()
		if pred() {
			return true
		}
	}
	return pred()
}

func (th *wpeTestHarness) await(from int, what string, match func(platform.WebViewEvent) bool) platform.WebViewEvent {
	var found platform.WebViewEvent
	ok := th.pumpUntil(10*time.Second, func() bool {
		for _, ev := range th.h.events[from:] {
			if match(ev) {
				found = ev
				return true
			}
		}
		return false
	})
	if !ok {
		wpeFailf("timed out waiting for %s; events[%d:]=%+v", what, from, th.h.events[from:])
	}
	return found
}

func (th *wpeTestHarness) eval(id, js string, reqID uint64) platform.WebViewEvent {
	from := len(th.h.events)
	if err := th.wh.HostCommand(id, platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: js, ReqID: reqID}); err != nil {
		wpeFailf("Eval(%q) command err: %v", js, err)
	}
	return th.await(from, "eval "+js, func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventEval && e.ReqID == reqID
	})
}

func htmlServer(t *testing.T, pages map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestWPERenderPixelsAndHiDPI(t *testing.T) {
	srv := htmlServer(t, map[string]string{
		"/": `<!doctype html><style>
			html,body{margin:0;padding:0;width:100vw;height:100vh;overflow:hidden}
			.q{position:fixed;width:50vw;height:50vh}
			#q1{left:0;top:0;background:#ff0000}
			#q2{left:50vw;top:0;background:#00ff00}
			#q3{left:0;top:50vh;background:#0000ff}
			#q4{left:50vw;top:50vh;background:#ffff00}
		</style><div id=q1 class=q></div><div id=q2 class=q></div><div id=q3 class=q></div><div id=q4 class=q></div>`,
	})
	withWPEHarness(t, func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }, func(th *wpeTestHarness) {
		if !th.wh.SupportsHost(platform.HostWebView) || !th.wh.HostIsComposited(platform.HostWebView) {
			wpeFailf("expected SupportsHost and HostIsComposited to be true")
		}

		r := platform.Rect{W: 400, H: 300}
		spec := platform.HostSpec{
			ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive,
			Config: platform.WebViewConfig{Ephemeral: true},
		}
		th.wh.SyncHosts([]platform.HostSpec{spec})
		if !th.mgr.Active() {
			wpeFailf("mgr.Active() = false with live WebView")
		}

		from := len(th.h.events)
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"}); err != nil {
			wpeFailf("navigate err: %v", err)
		}
		th.await(from, "load", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil
		})
		ok := th.pumpUntil(5*time.Second, func() bool {
			snap := th.wh.HostSnapshot("web")
			rgba, ok := snap.Pixels.(*image.RGBA)
			if !ok || rgba.Rect.Dx() != 400 || rgba.Rect.Dy() != 300 {
				return false
			}
			c := rgba.RGBAAt(100, 75)
			return c.R > 240 && c.G < 15 && c.B < 15 && c.A == 255
		})
		if !ok {
			wpeFailf("1x frame never rendered expected red quadrant; snap=%+v", th.wh.HostSnapshot("web"))
		}
		snap := th.wh.HostSnapshot("web")
		rgba := snap.Pixels.(*image.RGBA)
		if snap.Region != (platform.Rect{}) {
			wpeFailf("1x Region = %+v, want zero", snap.Region)
		}
		if c := rgba.RGBAAt(300, 75); c.G < 240 || c.R > 15 || c.B > 15 {
			wpeFailf("Q2 pixel = %+v, want green", c)
		}
		if c := rgba.RGBAAt(100, 225); c.B < 240 || c.R > 15 || c.G > 15 {
			wpeFailf("Q3 pixel = %+v, want blue", c)
		}
		if c := rgba.RGBAAt(300, 225); c.R < 240 || c.G < 240 || c.B > 15 {
			wpeFailf("Q4 pixel = %+v, want yellow", c)
		}

		// Switch to 2x HiDPI and verify 800x600 physical buffer with 400x300 logical region.
		th.scale = 2
		th.wh.SyncHosts([]platform.HostSpec{spec})
		ok = th.pumpUntil(5*time.Second, func() bool {
			s2 := th.wh.HostSnapshot("web")
			img, ok := s2.Pixels.(*image.RGBA)
			if !ok || img.Rect.Dx() != 800 || img.Rect.Dy() != 600 {
				return false
			}
			c := img.RGBAAt(200, 150)
			return c.R > 240 && c.G < 15 && c.B < 15 && c.A == 255
		})
		if !ok {
			s2 := th.wh.HostSnapshot("web")
			var bounds image.Rectangle
			if s2.Pixels != nil {
				bounds = s2.Pixels.Bounds()
			}
			wpeFailf("2x HiDPI frame did not reach 800x600; bounds=%v region=%+v", bounds, s2.Region)
		}
	})
}

func TestWPENavigationPolicyAndBridge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<!doctype html><title>Original</title><script>
window.addEventListener('message', e => window.ambi.postMessage(e.data));
window.ambi.onMessage = m => window.ambi.postMessage('echo:' + m);
</script>
<iframe sandbox="allow-scripts" srcdoc="<script>
	if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.ambi) {
		window.webkit.messageHandlers.ambi.postMessage('iframe-spoof');
	}
	parent.postMessage('iframe-ran', '*');
</script>"></iframe>
<a id="denied" href="/denied">Denied</a>
<a id="page2" href="/page2">Page2</a>`)
		case "/page2":
			fmt.Fprint(w, `<!doctype html><title>Second</title>`)
		case "/sandbox":
			w.Header().Set("Content-Security-Policy", "sandbox allow-scripts")
			fmt.Fprint(w, `<script>
				window.webkit.messageHandlers.ambi.postMessage = () => {};
				window.String = () => "replaced";
				window.ambi.postMessage("sandbox");
			</script>`)
		case "/redirect-denied":
			http.Redirect(w, r, "/denied", http.StatusFound)
		case "/redirect-allowed":
			http.Redirect(w, r, "/allowed", http.StatusFound)
		case "/denied":
			fmt.Fprint(w, `<title>Denied</title><script>window.ambi.postMessage("denied-script")</script>`)
		case "/allowed":
			fmt.Fprint(w, `<title>Allowed</title>`)
		}
	}))
	t.Cleanup(srv.Close)

	deniedCount := 0
	withWPEHarness(t, func(raw string) bool {
		if raw == srv.URL+"/denied" {
			deniedCount++
			return false
		}
		return strings.HasPrefix(raw, srv.URL+"/") || raw == "about:srcdoc" || raw == "about:blank"
	}, func(th *wpeTestHarness) {
		r := platform.Rect{W: 320, H: 200}
		th.wh.SyncHosts([]platform.HostSpec{{
			ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive,
			Config: platform.WebViewConfig{Script: "window.injected = 41;", Ephemeral: true},
		}})

		from := len(th.h.events)
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"}); err != nil {
			wpeFailf("navigate / err: %v", err)
		}
		th.await(from, "load /", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == srv.URL+"/"
		})
		th.await(from, "title Original", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventTitle && e.Title == "Original"
		})
		th.await(from, "iframe-ran", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventMessage && e.Data == "iframe-ran" && e.Origin == srv.URL
		})
		checkWPEJSCSignalStacks("script message")

		from = len(th.h.events)
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdPostMessage, Data: "hello\n\"WPE\""}); err != nil {
			wpeFailf("postMessage err: %v", err)
		}
		th.await(from, "postMessage echo", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventMessage && e.Data == "echo:hello\n\"WPE\"" && e.Origin == srv.URL
		})

		ev := th.eval("web", "window.injected + 1", 1)
		if ev.Err != nil || ev.Result != "42" {
			wpeFailf("eval injected = (%q, %v), want (42, nil)", ev.Result, ev.Err)
		}
		checkWPEJSCSignalStacks("Eval")
		ev = th.eval("web", "undefined", 2)
		if ev.Err != nil || ev.Result != "null" {
			wpeFailf("eval undefined = (%q, %v), want (null, nil)", ev.Result, ev.Err)
		}
		ev = th.eval("web", "(() => { throw new Error('boom'); })()", 3)
		if ev.Err == nil {
			wpeFailf("eval exception returned nil error (result=%q)", ev.Result)
		}

		for _, e := range th.h.events {
			if e.Kind == platform.WebViewEventMessage && e.Data == "iframe-spoof" {
				wpeFailf("sandboxed iframe bypassed top-frame postMessage guard")
			}
		}

		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/denied"}); err == nil {
			wpeFailf("Navigate to denied URL unexpectedly succeeded")
		}

		beforeDenied := deniedCount
		th.h.events = nil
		th.eval("web", "document.querySelector('#denied').click()", 4)
		if !th.pumpUntil(3*time.Second, func() bool { return deniedCount > beforeDenied }) {
			wpeFailf("denied link did not consult policy")
		}
		th.pumpFor(200 * time.Millisecond)
		for _, e := range th.h.events {
			if e.Kind == platform.WebViewEventLoadStart || e.Kind == platform.WebViewEventLoad {
				wpeFailf("denied link emitted unexpected load event: %+v", e)
			}
			if e.Kind == platform.WebViewEventMessage && e.Data == "denied-script" {
				wpeFailf("denied page executed script")
			}
		}

		th.h.events = nil
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/redirect-denied"}); err != nil {
			wpeFailf("navigate /redirect-denied err: %v", err)
		}
		th.await(0, "denied redirect load error", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err != nil
		})
		var seq []string
		for _, e := range th.h.events {
			switch e.Kind {
			case platform.WebViewEventLoadStart:
				seq = append(seq, "start")
			case platform.WebViewEventLoad:
				if e.Err != nil {
					seq = append(seq, "error")
				} else {
					seq = append(seq, "load")
				}
			}
		}
		if !slices.Equal(seq, []string{"start", "error"}) {
			wpeFailf("denied redirect sequence = %v, want [start error]", seq)
		}

		th.h.events = nil
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/redirect-allowed"}); err != nil {
			wpeFailf("navigate /redirect-allowed err: %v", err)
		}
		th.await(0, "allowed redirect load", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == srv.URL+"/allowed"
		})

		from = len(th.h.events)
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdBack}); err != nil {
			wpeFailf("back err: %v", err)
		}
		th.await(from, "back to /", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == srv.URL+"/"
		})

		from = len(th.h.events)
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/sandbox"}); err != nil {
			wpeFailf("navigate /sandbox err: %v", err)
		}
		th.await(from, "opaque document message", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventMessage && e.Data == "sandbox" && e.Origin == "null"
		})
	})
}

func TestWPEDialogsFileChooserNewWindow(t *testing.T) {
	srv := htmlServer(t, map[string]string{
		"/": `<!doctype html><style>
			html,body{margin:0;padding:0}
			#file{position:fixed;left:10px;top:10px;width:120px;height:40px}
			#popup{position:fixed;left:10px;top:60px;width:120px;height:40px}
			#blank{position:fixed;left:10px;top:110px;width:120px;height:40px;display:block}
		</style>
		<input id="file" type="file" multiple>
		<button id="popup" onclick="window.open('/opened')">Open</button>
		<a id="blank" href="/blanktarget" target="_blank">Blank</a>
		<script>
			function later(fn) { setTimeout(() => window.ambi.postMessage(fn()), 0); }
			document.getElementById('file').addEventListener('change', e => {
				const names = Array.from(e.target.files).map(f => f.name).join(',');
				window.ambi.postMessage('files:' + names);
			});
		</script>`,
	})
	tmpFile := filepath.Join(t.TempDir(), "picked.txt")
	if err := os.WriteFile(tmpFile, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}

	withWPEHarness(t, func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }, func(th *wpeTestHarness) {
		r := platform.Rect{W: 320, H: 240}
		th.wh.SyncHosts([]platform.HostSpec{{
			ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive, Focus: true,
			Config: platform.WebViewConfig{Ephemeral: true},
		}})

		from := len(th.h.events)
		_ = th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"})
		th.await(from, "load", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventLoad && e.Err == nil })

		openDlg := func(js string, kind platform.WebViewDialogKind) platform.WebViewEvent {
			mark := len(th.h.events)
			_ = th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: js, ReqID: 99})
			return th.await(mark, "dialog", func(e platform.WebViewEvent) bool {
				return e.Kind == platform.WebViewEventDialog && e.Dialog == kind
			})
		}
		answerDlg := func(d platform.WebViewEvent, ok bool, text, wantMsg string) {
			mark := len(th.h.events)
			reply := platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: d.ReqID, OK: ok, Text: text}
			_ = th.wh.HostCommand("web", reply)
			_ = th.wh.HostCommand("web", reply) // duplicate ignored
			th.await(mark, "dialog result "+wantMsg, func(e platform.WebViewEvent) bool {
				return e.Kind == platform.WebViewEventMessage && e.Data == wantMsg
			})
		}

		d := openDlg(`later(() => { alert('hi'); return 'alert-ok'; })`, platform.WebViewDialogAlert)
		if d.Data != "hi" || d.Origin != "null" || d.MainFrame {
			wpeFailf("alert event = %+v", d)
		}
		answerDlg(d, true, "", "alert-ok")

		d = openDlg(`later(() => 'confirm:' + confirm('go?'))`, platform.WebViewDialogConfirm)
		answerDlg(d, false, "", "confirm:false")

		d = openDlg(`later(() => 'prompt:' + prompt('name?', 'alice'))`, platform.WebViewDialogPrompt)
		if d.Default != "alice" {
			wpeFailf("prompt default = %q, want alice", d.Default)
		}
		answerDlg(d, true, "bob", "prompt:bob")

		clickAt := func(x, y float32) {
			th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerMove, X: x, Y: y})
			th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerDown, X: x, Y: y, Button: platform.PointerButtonPrimary, Clicks: 1})
			th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerUp, X: x, Y: y, Button: platform.PointerButtonPrimary})
		}

		mark := len(th.h.events)
		clickAt(60, 30)
		fc := th.await(mark, "file chooser", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventFileChooser
		})
		if !fc.Multiple {
			wpeFailf("file chooser Multiple = false, want true")
		}
		mark = len(th.h.events)
		_ = th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: fc.ReqID, OK: true, Paths: []string{tmpFile}})
		th.await(mark, "file selected", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventMessage && e.Data == "files:picked.txt"
		})

		mark = len(th.h.events)
		clickAt(60, 80)
		th.await(mark, "window.open", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventNewWindow && e.URL == srv.URL+"/opened"
		})

		mark = len(th.h.events)
		clickAt(60, 130)
		th.await(mark, "target=_blank", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventNewWindow && e.URL == srv.URL+"/blanktarget"
		})
	})
}

func TestWPEInputScrollCursorAndKeepAlive(t *testing.T) {
	srv := htmlServer(t, map[string]string{
		"/": `<!doctype html><style>
			html,body{margin:0;padding:0;width:400px;height:300px;overflow:hidden}
			#btn{position:fixed;left:10px;top:10px;width:120px;height:40px;cursor:pointer}
			#inp{position:fixed;left:10px;top:60px;width:150px;height:36px;cursor:text}
			#scroller{position:fixed;left:200px;top:10px;width:180px;height:200px;overflow:auto}
			#inner{height:1200px;background:linear-gradient(#eee,#999)}
		</style>
		<button id="btn" onclick="window.ambi.postMessage('clicked')">Go</button>
		<input id="inp" type="text">
		<div id="scroller"><div id="inner"></div></div>`,
	})
	withWPEHarness(t, func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }, func(th *wpeTestHarness) {
		r := platform.Rect{W: 400, H: 300}
		spec := platform.HostSpec{
			ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive, Focus: true,
			Config: platform.WebViewConfig{Ephemeral: true},
		}
		th.wh.SyncHosts([]platform.HostSpec{spec})

		from := len(th.h.events)
		_ = th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"})
		th.await(from, "load", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventLoad && e.Err == nil })
		th.pumpFor(150 * time.Millisecond)

		mark := len(th.h.events)
		th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerMove, X: 60, Y: 30})
		th.await(mark, "CursorPointer", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventCursor && e.Cursor == platform.CursorPointer
		})

		mark = len(th.h.events)
		th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerDown, X: 60, Y: 30, Button: platform.PointerButtonPrimary, Clicks: 1})
		th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerUp, X: 60, Y: 30, Button: platform.PointerButtonPrimary})
		th.await(mark, "button click", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventMessage && e.Data == "clicked"
		})

		mark = len(th.h.events)
		th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerMove, X: 60, Y: 78})
		th.await(mark, "CursorText", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventCursor && e.Cursor == platform.CursorText
		})
		th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerDown, X: 60, Y: 78, Button: platform.PointerButtonPrimary, Clicks: 1})
		th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerUp, X: 60, Y: 78, Button: platform.PointerButtonPrimary})
		th.pumpFor(100 * time.Millisecond)

		typeKey := func(key, text string, mods platform.Modifiers) {
			th.wh.HostKey("web", platform.KeyEvent{Down: true, Key: key, Text: text, Mods: mods})
			th.wh.HostKey("web", platform.KeyEvent{Down: false, Key: key, Mods: mods})
		}
		typeKey("h", "H", platform.ModShift)
		typeKey("i", "i", 0)
		typeKey("1", "!", platform.ModShift)
		th.pumpFor(150 * time.Millisecond)
		ev := th.eval("web", "document.getElementById('inp').value", 10)
		if ev.Err != nil || ev.Result != `"Hi!"` {
			wpeFailf("typed input value = (%q, %v), want %q", ev.Result, ev.Err, `"Hi!"`)
		}

		mark = len(th.h.events)
		typeKey("tab", "", 0)
		th.await(mark, "Tab FocusOut", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventFocusOut && e.Delta == 1
		})

		th.wh.HostPointer("web", platform.PointerEvent{Phase: platform.PointerMove, X: 280, Y: 100})
		th.pumpFor(50 * time.Millisecond)
		th.wh.HostScroll("web", platform.ScrollEvent{X: 280, Y: 100, DY: 120, Phase: platform.ScrollUpdate})
		th.pumpFor(150 * time.Millisecond)
		ev = th.eval("web", "document.getElementById('scroller').scrollTop > 0", 11)
		if ev.Err != nil || ev.Result != "true" {
			wpeFailf("scroller scrollTop > 0 = (%q, %v), want true", ev.Result, ev.Err)
		}

		hiddenSpec := spec
		hiddenSpec.Mode = platform.HostHidden
		hiddenSpec.Focus = false
		th.wh.SyncHosts([]platform.HostSpec{hiddenSpec})
		th.pumpFor(100 * time.Millisecond)
		th.wh.SyncHosts([]platform.HostSpec{spec})
		ev = th.eval("web", "document.getElementById('inp').value", 12)
		if ev.Err != nil || ev.Result != `"Hi!"` {
			wpeFailf("after KeepAlive resume input value = (%q, %v), want %q", ev.Result, ev.Err, `"Hi!"`)
		}
	})
}

func TestWPEProcessTerminationAndReload(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	var slowHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		title := "page"
		if r.URL.Path == "/slow" {
			title = "slow"
			if slowHits.Add(1) == 1 {
				<-release
			}
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<!doctype html><title>%s</title>", title)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(unblock)

	withWPEHarness(t, func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }, func(th *wpeTestHarness) {
		r := platform.Rect{W: 300, H: 200}
		th.wh.SyncHosts([]platform.HostSpec{{
			ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive,
			Config: platform.WebViewConfig{Ephemeral: true},
		}})

		page, slow := srv.URL+"/page", srv.URL+"/slow"
		from := len(th.h.events)
		_ = th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: page})
		th.await(from, "load page", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == page
		})

		_ = th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: "for (;;) {}", ReqID: 1})
		th.pumpFor(150 * time.Millisecond)

		from = len(th.h.events)
		host := th.wh.hosts["web"]
		host.rt.webkitWebViewTerminateWebProcess(host.wv)
		th.await(from, "terminated", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventTerminated })
		th.await(from, "pending eval error", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventEval && e.ReqID == 1 && e.Err != nil
		})
		th.pumpFor(300 * time.Millisecond)
		for _, e := range th.h.events[from:] {
			if e.Kind == platform.WebViewEventLoadStart {
				wpeFailf("WPE automatically reloaded after process termination")
			}
		}

		from = len(th.h.events)
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); err != nil {
			wpeFailf("reload committed err: %v", err)
		}
		th.await(from, "reload committed page", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == page
		})

		from = len(th.h.events)
		_ = th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: slow})
		th.await(from, "slow start", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventLoadStart })
		if !th.pumpUntil(5*time.Second, func() bool { return slowHits.Load() > 0 }) {
			wpeFailf("slow request never hit server")
		}
		from = len(th.h.events)
		host.rt.webkitWebViewTerminateWebProcess(host.wv)
		th.await(from, "slow terminated", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventTerminated })
		unblock()

		from = len(th.h.events)
		if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); err != nil {
			wpeFailf("reload uncommitted err: %v", err)
		}
		th.await(from, "reload uncommitted slow page", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventLoad && e.Err == nil && e.URL == slow
		})
	})
}

func TestWPEPersistenceEphemeralAndClearWebsiteData(t *testing.T) {
	srv := htmlServer(t, map[string]string{"/": `<!doctype html><title>Storage</title>`})
	withWPEHarness(t, func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }, func(th *wpeTestHarness) {
		r := platform.Rect{W: 240, H: 160}

		clearData := func() {
			done := false
			var clearErr error
			th.mgr.ClearWebsiteData(func(err error) {
				clearErr = err
				done = true
			})
			if !th.pumpUntil(10*time.Second, func() bool { return done }) {
				wpeFailf("timed out waiting for ClearWebsiteData")
			}
			if clearErr != nil {
				wpeFailf("ClearWebsiteData err: %v", clearErr)
			}
		}

		clearData()

		mountAndLoad := func(cfg platform.WebViewConfig) {
			th.wh.SyncHosts([]platform.HostSpec{{
				ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive, Config: cfg,
			}})
			from := len(th.h.events)
			if err := th.wh.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"}); err != nil {
				wpeFailf("navigate err: %v", err)
			}
			th.await(from, "load storage page", func(e platform.WebViewEvent) bool {
				return e.Kind == platform.WebViewEventLoad && e.Err == nil
			})
		}

		mountAndLoad(platform.WebViewConfig{Ephemeral: false})
		if ev := th.eval("web", `localStorage.setItem('k','persisted'); localStorage.getItem('k')`, 1); ev.Err != nil || ev.Result != `"persisted"` {
			wpeFailf("set localStorage = (%q, %v)", ev.Result, ev.Err)
		}
		th.wh.SyncHosts(nil)

		mountAndLoad(platform.WebViewConfig{Ephemeral: false})
		if ev := th.eval("web", `localStorage.getItem('k')`, 2); ev.Err != nil || ev.Result != `"persisted"` {
			wpeFailf("persistent read after recreate = (%q, %v), want persisted", ev.Result, ev.Err)
		}

		mountAndLoad(platform.WebViewConfig{Ephemeral: true})
		if ev := th.eval("web", `localStorage.getItem('k')`, 3); ev.Err != nil || ev.Result != "null" {
			wpeFailf("ephemeral read = (%q, %v), want null", ev.Result, ev.Err)
		}
		th.wh.SyncHosts(nil)

		clearData()
		mountAndLoad(platform.WebViewConfig{Ephemeral: false})
		if ev := th.eval("web", `localStorage.getItem('k')`, 4); ev.Err != nil || ev.Result != "null" {
			wpeFailf("after ClearWebsiteData read = (%q, %v), want null", ev.Result, ev.Err)
		}
	})
}

func countWPEWebProcesses() int {
	out, err := exec.Command("pgrep", "-fc", "WPEWebProcess").Output()
	if err != nil {
		return 0
	}
	var n int
	_, _ = fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &n)
	return n
}

func checkWPEJSCSignalStacks(after string) {
	for _, sig := range []unix.Signal{unix.SIGUSR1, unix.SIGSEGV} {
		st, err := InspectSignal(sig, sig.String())
		if err != nil {
			wpeFailf("InspectSignal(%s): %v", sig, err)
		}
		if st.Handler > 1 && !st.OnStack {
			wpeFailf("%s lost SA_ONSTACK after %s: %+v", sig, after, st)
		}
	}
}

func TestWPESignalStacksLifecycle50xAndIdleZeroWakeup(t *testing.T) {
	srv := htmlServer(t, map[string]string{"/": `<!doctype html><body style="background:#336699">hello</body>`})
	beforeProcs := countWPEWebProcesses()

	runOnWPEThread(t, func() {
		var posted []func()
		mgr := NewManager(func(fn func()) { posted = append(posted, fn) })
		if !mgr.Available() {
			mgr.Close()
			panic(wpeTestSkip{msg: "WPE headless display unavailable"})
		}
		h := &testWindowHandler{allow: func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }}
		wh := mgr.NewWindowHosts(WindowCallbacks{
			Post:    func(fn func()) { posted = append(posted, fn) },
			Scale:   func() float32 { return 1 },
			Live:    func() bool { return true },
			Handler: func() platform.Handler { return h },
		})
		closed := false
		cleanup := func() {
			if !closed {
				closed = true
				wh.Close()
				mgr.Close()
			}
		}
		defer cleanup()

		drain := func() {
			for len(posted) > 0 {
				q := posted
				posted = nil
				for _, fn := range q {
					fn()
				}
			}
		}

		// 1. Static page load + SA_ONSTACK + nil-deref recover + 5s idle zero-wakeup check.
		r := platform.Rect{W: 320, H: 200}
		spec := platform.HostSpec{
			ID: "idle", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive,
			Config: platform.WebViewConfig{Ephemeral: true},
		}
		wh.SyncHosts([]platform.HostSpec{spec})
		_ = wh.HostCommand("idle", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"})
		deadline := time.Now().Add(10 * time.Second)
		loaded := false
		for time.Now().Before(deadline) && !loaded {
			_, _ = mgr.Bridge().Iterate(nil, 20*time.Millisecond)
			drain()
			for _, e := range h.events {
				if e.Kind == platform.WebViewEventLoad && e.Err == nil {
					loaded = true
				}
			}
		}
		if !loaded {
			wpeFailf("static page did not load")
		}

		checkWPEJSCSignalStacks("WPE init")
		recovered := false
		func() {
			defer func() {
				if recover() != nil {
					recovered = true
				}
			}()
			var p *int
			_ = *p
		}()
		if !recovered {
			wpeFailf("Go nil-dereference did not recover after WPE JSC init")
		}
		runtime.GC()

		// Settle initial paint/timers for 2s, then measure 5s static idle with full poll window.
		settleEnd := time.Now().Add(2 * time.Second)
		for time.Now().Before(settleEnd) {
			_, _ = mgr.Bridge().Iterate(nil, time.Until(settleEnd))
			drain()
		}
		startWakeups := mgr.Bridge().PpollWakeups
		h.events = nil
		idleEnd := time.Now().Add(5 * time.Second)
		for time.Now().Before(idleEnd) {
			rem := time.Until(idleEnd)
			if rem <= 0 {
				break
			}
			_, _ = mgr.Bridge().Iterate(nil, rem)
			drain()
		}
		idleWakeups := mgr.Bridge().PpollWakeups - startWakeups
		var idleFrames int
		for _, e := range h.events {
			if e.Kind == platform.WebViewEventFrame {
				idleFrames++
			}
		}
		if idleFrames != 0 || idleWakeups > 2 {
			wpeFailf("static idle failed: frames=%d wakeups=%d (want frames=0, wakeups<=2)", idleFrames, idleWakeups)
		}
		wh.SyncHosts(nil)

		// 2. 50 create/destroy cycles + Manager.Close leaves 0 leaked WPEWebProcess instances.
		for i := range 50 {
			id := fmt.Sprintf("cycle-%d", i)
			wh.SyncHosts([]platform.HostSpec{{
				ID: id, Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive,
				Config: platform.WebViewConfig{Ephemeral: true},
			}})
			_, _ = mgr.Bridge().Iterate(nil, 5*time.Millisecond)
			wh.SyncHosts(nil)
			_, _ = mgr.Bridge().Iterate(nil, 0)
		}
		cleanup()

		reaped := false
		for range 30 {
			if countWPEWebProcesses() <= beforeProcs {
				reaped = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !reaped {
			wpeFailf("leaked WPEWebProcess after 50 cycles: before=%d after=%d", beforeProcs, countWPEWebProcesses())
		}
	})
}

func TestWPEChineseIMEAndCaretRect(t *testing.T) {
	srv := htmlServer(t, map[string]string{
		"/": `<!doctype html><html><body style="margin:0;padding:0;background:#fff">
			<input id="txt" type="text" style="position:fixed;left:20px;top:30px;width:240px;height:36px;font-size:16px">
			<input id="pwd" type="password" style="position:fixed;left:20px;top:90px;width:240px;height:36px;font-size:16px">
			<div id="blank" style="position:fixed;left:300px;top:200px;width:80px;height:80px"></div>
		</body></html>`,
	})
	withWPEHarness(t, func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }, func(th *wpeTestHarness) {
		r := platform.Rect{W: 480, H: 320}
		th.wh.SyncHosts([]platform.HostSpec{{
			ID: "ime-wv", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive, Focus: true,
			Config: platform.WebViewConfig{Ephemeral: true},
		}})
		if err := th.wh.HostCommand("ime-wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"}); err != nil {
			wpeFailf("Navigate failed: %v", err)
		}
		th.await(0, "page load", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventLoad && e.Err == nil })

		lastTextInput := func() (platform.WebViewTextInput, bool) {
			for i := len(th.h.events) - 1; i >= 0; i-- {
				if th.h.events[i].Kind == platform.WebViewEventTextInput {
					return th.h.events[i].TextInput, true
				}
			}
			return platform.WebViewTextInput{}, false
		}

		// 1. Click text input at (60, 48): must report Active=true, Secure=false, caret inside [20..260, 30..66].
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerMove, X: 60, Y: 48})
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Clicks: 1, X: 60, Y: 48})
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Clicks: 1, X: 60, Y: 48})
		if !th.pumpUntil(3*time.Second, func() bool {
			ti, ok := lastTextInput()
			return ok && ti.Active && ti.Caret.H > 0
		}) {
			ti, ok := lastTextInput()
			wpeFailf("focusing #txt did not emit active WebViewEventTextInput with caret rect (ok=%v ti=%+v)", ok, ti)
		}
		ti, _ := lastTextInput()
		if ti.Secure {
			wpeFailf("#txt reported Secure=true, want false")
		}
		if ti.Caret.X < 15 || ti.Caret.X > 265 || ti.Caret.Y < 25 || ti.Caret.Y > 75 {
			wpeFailf("#txt caret rect %+v outside expected input bounds (20..260, 30..66)", ti.Caret)
		}

		// 2. Chinese IME preedit ("ni'hao") then commit ("你好世界") via HostIME.
		if !th.wh.HostIME("ime-wv", platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: "ni'hao", Caret: 6}) {
			wpeFailf("HostIME preedit returned false")
		}
		th.pumpFor(120 * time.Millisecond)
		if !th.wh.HostIME("ime-wv", platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: "你好世界"}) {
			wpeFailf("HostIME commit returned false")
		}
		th.pumpFor(120 * time.Millisecond)

		evRes := th.eval("ime-wv", `document.getElementById('txt').value`, 701)
		if !strings.Contains(evRes.Result, "你好世界") {
			wpeFailf("#txt DOM value = %q, want to contain 你好世界", evRes.Result)
		}

		// 2b. Wayland text-input-v3 sequence: Preedit -> Preedit("") -> Commit.
		th.wh.HostIME("ime-wv", platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: "pin'yin", Caret: 7})
		th.pumpFor(60 * time.Millisecond)
		th.wh.HostIME("ime-wv", platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: "", Caret: 0})
		th.wh.HostIME("ime-wv", platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: "拼音"})
		th.pumpFor(120 * time.Millisecond)

		evRes = th.eval("ime-wv", `document.getElementById('txt').value`, 702)
		if !strings.Contains(evRes.Result, "你好世界拼音") {
			wpeFailf("#txt DOM value after Wayland-style commit = %q, want to contain 你好世界拼音", evRes.Result)
		}

		// 3. Click password input at (60, 108): must report Active=true, Secure=true.
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerMove, X: 60, Y: 108})
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Clicks: 1, X: 60, Y: 108})
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Clicks: 1, X: 60, Y: 108})
		if !th.pumpUntil(3*time.Second, func() bool {
			ti, ok := lastTextInput()
			return ok && ti.Active && ti.Secure
		}) {
			ti, ok := lastTextInput()
			wpeFailf("focusing #pwd did not emit Secure=true WebViewEventTextInput (ok=%v ti=%+v)", ok, ti)
		}

		// 4. Blur by clicking non-editable div at (340, 240): must report Active=false.
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerMove, X: 340, Y: 240})
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Clicks: 1, X: 340, Y: 240})
		th.wh.HostPointer("ime-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Clicks: 1, X: 340, Y: 240})
		if !th.pumpUntil(3*time.Second, func() bool {
			ti, ok := lastTextInput()
			return ok && !ti.Active
		}) {
			ti, ok := lastTextInput()
			wpeFailf("blurring editable field did not emit Active=false (ok=%v ti=%+v)", ok, ti)
		}
	})
}

func TestWPEClipboardBidirectional(t *testing.T) {
	srv := htmlServer(t, map[string]string{
		"/": `<!doctype html><html><body style="margin:0;padding:0;background:#fff">
			<input id="src" type="text" value="copied-from-wpe" style="position:fixed;left:20px;top:20px;width:240px;height:36px">
			<input id="dst" type="text" value="" style="position:fixed;left:20px;top:80px;width:240px;height:36px">
		</body></html>`,
	})
	withWPEHarness(t, func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }, func(th *wpeTestHarness) {
		var hostClip string
		var writes []string
		th.mgr.SetClipboard(ClipboardCallbacks{
			ReadText:  func() (string, bool) { return hostClip, hostClip != "" },
			WriteText: func(s string) { hostClip = s; writes = append(writes, s) },
		})

		r := platform.Rect{W: 400, H: 240}
		th.wh.SyncHosts([]platform.HostSpec{{
			ID: "clip-wv", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive, Focus: true,
			Config: platform.WebViewConfig{Ephemeral: true},
		}})
		if err := th.wh.HostCommand("clip-wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"}); err != nil {
			wpeFailf("Navigate failed: %v", err)
		}
		th.await(0, "page load", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventLoad && e.Err == nil })

		// 1. Copy from WPE page (#src) via Ctrl+A, Ctrl+C -> must invoke WriteText("copied-from-wpe").
		th.wh.HostPointer("clip-wv", platform.PointerEvent{Phase: platform.PointerMove, X: 60, Y: 38})
		th.wh.HostPointer("clip-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Clicks: 1, X: 60, Y: 38})
		th.wh.HostPointer("clip-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Clicks: 1, X: 60, Y: 38})
		th.pumpFor(100 * time.Millisecond)

		th.wh.HostKey("clip-wv", platform.KeyEvent{Down: true, Key: "a", Mods: platform.ModCtrl})
		th.wh.HostKey("clip-wv", platform.KeyEvent{Down: false, Key: "a", Mods: platform.ModCtrl})
		th.wh.HostKey("clip-wv", platform.KeyEvent{Down: true, Key: "c", Mods: platform.ModCtrl})
		th.wh.HostKey("clip-wv", platform.KeyEvent{Down: false, Key: "c", Mods: platform.ModCtrl})

		if !th.pumpUntil(3*time.Second, func() bool { return hostClip == "copied-from-wpe" }) {
			wpeFailf("WPE Ctrl+C did not forward to host clipboard: hostClip=%q writes=%v", hostClip, writes)
		}

		// 2. Paste from external host clipboard into #dst via Ctrl+V (without echoing back to WriteText).
		hostClip = "pasted-from-linux-host-你好"
		writesBefore := len(writes)
		th.wh.HostPointer("clip-wv", platform.PointerEvent{Phase: platform.PointerMove, X: 60, Y: 98})
		th.wh.HostPointer("clip-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Clicks: 1, X: 60, Y: 98})
		th.wh.HostPointer("clip-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Clicks: 1, X: 60, Y: 98})
		th.pumpFor(100 * time.Millisecond)

		th.wh.HostKey("clip-wv", platform.KeyEvent{Down: true, Key: "v", Mods: platform.ModCtrl})
		th.wh.HostKey("clip-wv", platform.KeyEvent{Down: false, Key: "v", Mods: platform.ModCtrl})
		th.pumpFor(250 * time.Millisecond)

		if len(writes) != writesBefore {
			wpeFailf("external clipboard sync echoed back to WriteText: writes=%v", writes)
		}

		evRes := th.eval("clip-wv", `document.getElementById('dst').value`, 702)
		if !strings.Contains(evRes.Result, "pasted-from-linux-host-你好") {
			wpeFailf("#dst DOM value after Ctrl+V = %q, want pasted-from-linux-host-你好", evRes.Result)
		}
	})
}

func TestWPEOptionMenuAndContextMenu(t *testing.T) {
	srv := htmlServer(t, map[string]string{
		"/": `<!doctype html><html><body style="margin:0;padding:0;background:#fff">
			<select id="fruit" style="position:fixed;left:20px;top:20px;width:180px;height:36px">
				<option value="apple">Apple</option>
				<option value="banana" disabled>Banana</option>
				<option value="cherry">Cherry</option>
			</select>
			<a id="lnk" href="/linked" style="position:fixed;left:20px;top:90px;display:inline-block;padding:8px 14px;background:#eef">Linked Page</a>
			<input id="box" type="text" value="alpha" style="position:fixed;left:20px;top:150px;width:180px;height:36px">
		</body></html>`,
		"/linked": `<!doctype html><html><title>Linked</title><body>Linked OK</body></html>`,
	})
	withWPEHarness(t, func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }, func(th *wpeTestHarness) {
		var hostClip string
		th.mgr.SetClipboard(ClipboardCallbacks{
			ReadText:  func() (string, bool) { return hostClip, hostClip != "" },
			WriteText: func(s string) { hostClip = s },
		})

		r := platform.Rect{W: 400, H: 260}
		th.wh.SyncHosts([]platform.HostSpec{{
			ID: "pop-wv", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive, Focus: true,
			Config: platform.WebViewConfig{Ephemeral: true},
		}})
		if err := th.wh.HostCommand("pop-wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: srv.URL + "/"}); err != nil {
			wpeFailf("Navigate failed: %v", err)
		}
		th.await(0, "page load", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventLoad && e.Err == nil })

		// 1. Click <select id="fruit"> at (90, 38) -> must emit WebViewEventOptionMenu with 3 items and anchor near (20,20,180,36).
		optIdxStart := len(th.h.events)
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerMove, X: 90, Y: 38})
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Clicks: 1, X: 90, Y: 38})
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Clicks: 1, X: 90, Y: 38})

		optEv := th.await(optIdxStart, "show-option-menu", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventOptionMenu && e.OptionMenu != nil
		})
		om := optEv.OptionMenu
		if len(om.Items) != 3 {
			wpeFailf("option menu item count = %d (%+v), want 3", len(om.Items), om.Items)
		}
		if om.Items[0].Label != "Apple" || !om.Items[0].Selected || !om.Items[1].Disabled || om.Items[2].Label != "Cherry" {
			wpeFailf("unexpected option menu items: %+v", om.Items)
		}
		if om.Anchor.W <= 0 || om.Anchor.H <= 0 || om.Anchor.X < 10 || om.Anchor.Y < 10 {
			wpeFailf("unexpected option menu anchor: %+v", om.Anchor)
		}

		// Select index 2 ("Cherry") and verify DOM <select>.value becomes "cherry".
		if err := th.wh.HostCommand("pop-wv", platform.WebViewCommand{
			Kind:  platform.WebViewCmdOptionSelect,
			ReqID: optEv.ReqID,
			OK:    true,
			Index: 2,
		}); err != nil {
			wpeFailf("WebViewCmdOptionSelect failed: %v", err)
		}
		th.pumpFor(120 * time.Millisecond)
		evRes := th.eval("pop-wv", `document.getElementById('fruit').value`, 801)
		if !strings.Contains(evRes.Result, "cherry") {
			wpeFailf("<select> value after option select = %q, want cherry", evRes.Result)
		}

		// Open <select> again and dismiss with OK=false -> value must stay "cherry".
		optIdxStart = len(th.h.events)
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Clicks: 1, X: 90, Y: 38})
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Clicks: 1, X: 90, Y: 38})
		optEv2 := th.await(optIdxStart, "second show-option-menu", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventOptionMenu && e.OptionMenu != nil
		})
		_ = th.wh.HostCommand("pop-wv", platform.WebViewCommand{
			Kind:  platform.WebViewCmdOptionSelect,
			ReqID: optEv2.ReqID,
			OK:    false,
			Index: -1,
		})
		th.pumpFor(80 * time.Millisecond)
		evRes = th.eval("pop-wv", `document.getElementById('fruit').value`, 802)
		if !strings.Contains(evRes.Result, "cherry") {
			wpeFailf("<select> value after dismiss = %q, want cherry", evRes.Result)
		}

		// 2. Right-click link #lnk at (60, 105) -> must emit WebViewEventContextMenu with non-empty items (mnemonics stripped).
		ctxIdxStart := len(th.h.events)
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerMove, X: 60, Y: 105})
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonSecondary, Clicks: 1, X: 60, Y: 105})
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonSecondary, Clicks: 1, X: 60, Y: 105})

		ctxEv := th.await(ctxIdxStart, "context-menu on link", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventContextMenu && e.ContextMenu != nil
		})
		cm := ctxEv.ContextMenu
		if len(cm.Items) == 0 {
			wpeFailf("context menu on link had 0 items")
		}
		var copyLinkAction uint32
		for _, it := range cm.Items {
			if strings.Contains(it.Label, "_") {
				wpeFailf("context menu label %q still contains mnemonic underscore", it.Label)
			}
			low := strings.ToLower(it.Label)
			if strings.Contains(low, "copy link") {
				copyLinkAction = it.Action
			}
		}
		if copyLinkAction == 0 {
			wpeFailf("context menu on link missing Copy Link item: %+v", cm.Items)
		}
		if err := th.wh.HostCommand("pop-wv", platform.WebViewCommand{
			Kind:   platform.WebViewCmdContextAction,
			ReqID:  ctxEv.ReqID,
			OK:     true,
			Action: copyLinkAction,
		}); err != nil {
			wpeFailf("WebViewCmdContextAction failed: %v", err)
		}
		th.pumpFor(80 * time.Millisecond)
		if hostClip != srv.URL+"/linked" {
			wpeFailf("host clipboard after Copy Link = %q, want %q", hostClip, srv.URL+"/linked")
		}

		// 3. Right-click editable input #box and trigger Paste from external clipboard!
		hostClip = "from-context-paste"
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerMove, X: 80, Y: 168})
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, Clicks: 1, X: 80, Y: 168})
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, Clicks: 1, X: 80, Y: 168})
		th.pumpFor(80 * time.Millisecond)
		th.wh.HostKey("pop-wv", platform.KeyEvent{Down: true, Key: "a", Mods: platform.ModCtrl})
		th.wh.HostKey("pop-wv", platform.KeyEvent{Down: false, Key: "a", Mods: platform.ModCtrl})
		th.pumpFor(60 * time.Millisecond)

		ctxIdxStart = len(th.h.events)
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonSecondary, Clicks: 1, X: 80, Y: 168})
		th.wh.HostPointer("pop-wv", platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonSecondary, Clicks: 1, X: 80, Y: 168})
		ctxEv2 := th.await(ctxIdxStart, "context-menu on input", func(e platform.WebViewEvent) bool {
			return e.Kind == platform.WebViewEventContextMenu && e.ContextMenu != nil
		})
		var pasteAction uint32
		for _, it := range ctxEv2.ContextMenu.Items {
			if strings.EqualFold(strings.TrimSpace(it.Label), "Paste") {
				pasteAction = it.Action
			}
		}
		if pasteAction == 0 {
			wpeFailf("context menu on input missing Paste item: %+v", ctxEv2.ContextMenu.Items)
		}
		_ = th.wh.HostCommand("pop-wv", platform.WebViewCommand{
			Kind:   platform.WebViewCmdContextAction,
			ReqID:  ctxEv2.ReqID,
			OK:     true,
			Action: pasteAction,
		})
		th.pumpFor(160 * time.Millisecond)
		evRes = th.eval("pop-wv", `document.getElementById('box').value`, 803)
		if !strings.Contains(evRes.Result, "from-context-paste") {
			wpeFailf("#box value after context-menu Paste = %q, want from-context-paste", evRes.Result)
		}
	})
}
