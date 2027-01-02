//go:build js && wasm

package web

import (
	"errors"
	"strings"
	"syscall/js"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type mockHostWebView struct {
	*mockHost
	onHost      js.Value
	syncPatches []js.Value
	commands    []js.Value
}

func newMockHostWebView() *mockHostWebView {
	base := newMockHost(map[string]any{
		"width":      640,
		"height":     480,
		"scale":      1,
		"physWidth":  640,
		"physHeight": 480,
		"focused":    true,
		"docVisible": true,
	})
	m := &mockHostWebView{mockHost: base}
	add := func(name string, fn func(args []js.Value) any) {
		f := js.FuncOf(func(_ js.Value, args []js.Value) any { return fn(args) })
		m.funcs = append(m.funcs, f)
		m.obj.Set(name, f)
	}
	add("setHostHandler", func(args []js.Value) any {
		m.onHost = args[0]
		return nil
	})
	add("syncHosts", func(args []js.Value) any {
		m.syncPatches = append(m.syncPatches, args[0])
		return nil
	})
	add("hostCommand", func(args []js.Value) any {
		m.commands = append(m.commands, args[0])
		return nil
	})
	return m
}

type navPolicyHandler struct {
	recordingHandler
	allowFn func(id, url string) bool
	hostEvs []struct {
		id string
		ev any
	}
}

func (h *navPolicyHandler) HostAllowNavigation(id, raw string) bool {
	if h.allowFn != nil {
		return h.allowFn(id, raw)
	}
	return platform.DefaultWebNavigation(raw)
}

func (h *navPolicyHandler) HostEvent(id string, ev any) {
	h.hostEvs = append(h.hostEvs, struct {
		id string
		ev any
	}{id: id, ev: ev})
}

func jsHostEv(id string, gen uint64, kind platform.WebViewEventKind, url, data, origin string, delta int) js.Value {
	obj := js.Global().Get("Object").New()
	obj.Set("hostID", id)
	obj.Set("gen", float64(gen))
	obj.Set("kind", float64(kind))
	obj.Set("url", url)
	obj.Set("data", data)
	obj.Set("origin", origin)
	obj.Set("delta", float64(delta))
	return obj
}

func drainPlatform(p *Platform) {
	for p.dispatchOnce() {
	}
}

func TestPlatformHostWebViewWasm(t *testing.T) {
	mh := newMockHostWebView()
	defer mh.release()

	p := newWithHost(mh.obj)
	var win *Window
	h := &navPolicyHandler{}

	err := p.Run(func() {
		if mh.onHost.Type() != js.TypeFunction {
			t.Fatal("expected setHostHandler callback during Run")
		}
		if p.LiveJSFuncs() != 7 {
			t.Fatalf("LiveJSFuncs during Run = %d, want 7", p.LiveJSFuncs())
		}
		w, err := p.NewWindow(platform.WindowOptions{Title: "HostWebView"}, h)
		if err != nil {
			t.Fatal(err)
		}
		win = w.(*Window)

		if !win.SupportsHost(platform.HostWebView) || win.SupportsHost(0) {
			t.Fatal("unexpected SupportsHost answers")
		}
		if win.HostIsComposited(platform.HostWebView) {
			t.Fatal("HostIsComposited must be false on Web")
		}
		if snap := win.HostSnapshot("wv"); snap != (platform.HostImage{}) {
			t.Fatalf("HostSnapshot = %+v, want zero", snap)
		}

		// Sync one valid host and one rejected host (Script); rejected event must be queued via Post.
		win.SyncHosts([]platform.HostSpec{
			{ID: "wv", Kind: platform.HostWebView, Rect: platform.Rect{X: 10, Y: 20, W: 200, H: 120}, Clip: platform.Rect{X: 10, Y: 20, W: 180, H: 100}, Mode: platform.HostLive, Order: 2, Focus: true},
			{ID: "bad", Kind: platform.HostWebView, Config: platform.WebViewConfig{Script: "x()"}},
		})
		if len(h.hostEvs) != 0 {
			t.Fatalf("rejected event must not fire synchronously inside SyncHosts, got %+v", h.hostEvs)
		}
		if len(mh.syncPatches) != 1 {
			t.Fatalf("syncPatches = %d, want 1", len(mh.syncPatches))
		}
		firstUpsert := mh.syncPatches[0].Get("upserts").Index(0)
		if !firstUpsert.Get("focus").Bool() {
			t.Fatal("expected level field focus=true in syncHosts wire patch")
		}
		drainPlatform(p)
		if len(h.hostEvs) != 1 {
			t.Fatalf("expected 1 rejected HostEvent after Post drain, got %+v", h.hostEvs)
		}
		rejEv, ok := h.hostEvs[0].ev.(platform.WebViewEvent)
		if !ok || !errors.Is(rejEv.Err, platform.ErrUnsupported) {
			t.Fatalf("unexpected rejected event: %#v", h.hostEvs[0].ev)
		}

		// Stale rejected event is dropped if host is removed before Post drains.
		win.SyncHosts([]platform.HostSpec{
			{ID: "wv", Kind: platform.HostWebView, Rect: platform.Rect{X: 10, Y: 20, W: 200, H: 120}, Clip: platform.Rect{X: 10, Y: 20, W: 180, H: 100}, Mode: platform.HostLive, Order: 2},
			{ID: "bad2", Kind: platform.HostWebView, Config: platform.WebViewConfig{Ephemeral: true}},
		})
		win.SyncHosts([]platform.HostSpec{
			{ID: "wv", Kind: platform.HostWebView, Rect: platform.Rect{X: 10, Y: 20, W: 200, H: 120}, Clip: platform.Rect{X: 10, Y: 20, W: 180, H: 100}, Mode: platform.HostLive, Order: 2},
		})
		drainPlatform(p)
		if len(h.hostEvs) != 1 {
			t.Fatalf("stale rejected event should have been dropped, got %+v", h.hostEvs)
		}

		// All unsupported commands return ErrUnsupported.
		for _, cmd := range []any{
			nil,
			"bad",
			platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: "1+1"},
			platform.WebViewCommand{Kind: platform.WebViewCmdBack},
			platform.WebViewCommand{Kind: platform.WebViewCmdReload},
			platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: 1},
			platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 1},
			platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 1},
			platform.WebViewCommand{Kind: 255},
		} {
			if err := win.HostCommand("wv", cmd); !errors.Is(err, platform.ErrUnsupported) {
				t.Fatalf("HostCommand(%#v) = %v, want ErrUnsupported", cmd, err)
			}
		}

		// Dangerous URL rejected; valid Navigate allowed.
		if err := win.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "javascript:alert(1)"}); err == nil {
			t.Fatal("javascript URL must fail")
		}
		if err := win.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "http://127.0.0.1:8080/child.html"}); err != nil {
			t.Fatalf("valid navigate failed: %v", err)
		}
		if len(mh.commands) != 1 || mh.commands[0].Get("cmd").String() != "navigate" {
			t.Fatalf("unexpected navigate commands: %d", len(mh.commands))
		}
		gen := uint64(mh.commands[0].Get("gen").Float())

		// PostMessage emits exact targetOrigin.
		if err := win.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdPostMessage, Data: "hello"}); err != nil {
			t.Fatalf("valid postMessage failed: %v", err)
		}
		if len(mh.commands) != 2 || mh.commands[1].Get("targetOrigin").String() != "http://127.0.0.1:8080" {
			t.Fatalf("unexpected postMessage cmd")
		}

		// Inbound events are queued via p.inQueue and must NOT fire synchronously in handleJSHost.
		mh.onHost.Invoke()
		mh.onHost.Invoke(js.ValueOf(123))
		mh.onHost.Invoke(jsHostEv("wv", 0, platform.WebViewEventFocusIn, "", "", "", 0))
		mh.onHost.Invoke(jsHostEv("other", gen, platform.WebViewEventFocusIn, "", "", "", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, 0, "", "", "", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventFocusOut, "", "", "", 2))
		mh.onHost.Invoke(jsHostEv("wv", gen+9, platform.WebViewEventFocusIn, "", "", "", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventMessage, "", "bad", "http://evil.example", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventLoad, "about:blank", "", "", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventMessage, "", "ok", "http://127.0.0.1:8080", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventLoad, "http://127.0.0.1:8080/child.html", "", "", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventFocusIn, "", "", "", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventFocusOut, "", "", "", 0))
		if len(h.hostEvs) != 1 {
			t.Fatalf("handleJSHost must enqueue instead of invoking Handler directly, got %d", len(h.hostEvs))
		}
		drainPlatform(p)
		if len(h.hostEvs) != 5 {
			t.Fatalf("hostEvs = %d, want 5: %+v", len(h.hostEvs), h.hostEvs)
		}

		// Go-side p.inQueue backpressure: byte cap (5 x 60 KiB -> 4 accepted) and count cap (270 -> 256).
		beforeBP := len(h.hostEvs)
		bigMsg := strings.Repeat("m", 60*1024)
		mh.onHost.Invoke(jsHostEv(strings.Repeat("x", MaxHostIDBytes+1), gen, platform.WebViewEventFocusIn, "", "", "", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventLoad, strings.Repeat("u", MaxWebViewURLBytes+1), "", "", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventMessage, "", strings.Repeat("d", MaxWebViewMessageBytes+1), "http://127.0.0.1:8080", 0))
		mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventMessage, "", "ok", strings.Repeat("o", MaxWebViewURLBytes+1), 0))
		for range 5 {
			mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventMessage, "", bigMsg, "http://127.0.0.1:8080", 0))
		}
		p.mu.Lock()
		gotCnt, gotBytes := p.hostQueueCount, p.hostQueueBytes
		p.mu.Unlock()
		if gotCnt != 4 || gotBytes > MaxHostEventQueueBytes {
			t.Fatalf("byte backpressure failed: count=%d bytes=%d cap=%d", gotCnt, gotBytes, MaxHostEventQueueBytes)
		}
		drainPlatform(p)
		p.mu.Lock()
		gotCnt, gotBytes = p.hostQueueCount, p.hostQueueBytes
		p.mu.Unlock()
		if gotCnt != 0 || gotBytes != 0 || len(h.hostEvs) != beforeBP+4 {
			t.Fatalf("post-drain byte backpressure mismatch: count=%d bytes=%d delivered=%d", gotCnt, gotBytes, len(h.hostEvs)-beforeBP)
		}
		beforeCntBP := len(h.hostEvs)
		for range 270 {
			mh.onHost.Invoke(jsHostEv("wv", gen, platform.WebViewEventFocusIn, "", "", "", 0))
		}
		p.mu.Lock()
		gotCnt = p.hostQueueCount
		p.mu.Unlock()
		if gotCnt != MaxHostEventQueueLen {
			t.Fatalf("count backpressure failed: count=%d want=%d", gotCnt, MaxHostEventQueueLen)
		}
		drainPlatform(p)
		if len(h.hostEvs) != beforeCntBP+MaxHostEventQueueLen {
			t.Fatalf("post-drain count mismatch: delivered=%d want=%d", len(h.hostEvs)-beforeCntBP, MaxHostEventQueueLen)
		}

		// Window Hide/Activate and doc visibility emit lightweight windowVisible patches without mutating item.visible.
		beforeVis := len(mh.syncPatches)
		win.Hide()
		win.Activate()
		p.setDocVisible(false)
		p.setDocVisible(true)
		if len(mh.syncPatches) != beforeVis+4 {
			t.Fatalf("expected 4 visibility patches, got %d", len(mh.syncPatches)-beforeVis)
		}
		wantWinVis := []bool{false, true, false, true}
		for i, want := range wantWinVis {
			sp := mh.syncPatches[beforeVis+i]
			if sp.Get("windowVisible").Bool() != want || sp.Get("upserts").Length() != 0 || sp.Get("removes").Length() != 0 {
				t.Fatalf("visibility patch[%d] unexpected: windowVisible=%t upserts=%d removes=%d",
					i, sp.Get("windowVisible").Bool(), sp.Get("upserts").Length(), sp.Get("removes").Length())
			}
		}
		if err := win.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
			t.Fatalf("close command failed: %v", err)
		}
		if err := win.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com"}); err == nil {
			t.Fatal("navigate after close must fail")
		}
		// Recreate host and verify re-entrant HostAllowNavigation closing window cancels commitNavigate
		// and emits the final clearAll patch.
		win.SyncHosts([]platform.HostSpec{
			{ID: "wv", Kind: platform.HostWebView, Rect: platform.Rect{W: 100, H: 100}, Clip: platform.Rect{W: 100, H: 100}, Mode: platform.HostLive},
		})
		h.allowFn = func(id, raw string) bool {
			win.Close()
			return true
		}
		if err := win.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/a"}); !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("reentrant close navigate err = %v, want ErrCanceled", err)
		}
		if len(mh.syncPatches) == 0 || !mh.syncPatches[len(mh.syncPatches)-1].Get("clearAll").Bool() {
			t.Fatalf("expected final clearAll patch on Window.Close")
		}
		p.Quit()
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs after Run = %d, want 0", p.LiveJSFuncs())
	}
	if err := win.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("closed HostCommand err = %v, want ErrCanceled", err)
	}
}

func TestPlatformHostWebViewBFCacheRecoveryEpochWasm(t *testing.T) {
	mh := newMockHostWebView()
	defer mh.release()

	p := newWithHost(mh.obj)
	h := &navPolicyHandler{}

	assertPatch := func(idx int, wantVis bool, wantEpoch uint32, wantClearAll bool) {
		t.Helper()
		sp := mh.syncPatches[idx]
		if gotVis := sp.Get("windowVisible").Bool(); gotVis != wantVis {
			t.Fatalf("patch[%d].windowVisible = %t, want %t", idx, gotVis, wantVis)
		}
		if gotEpoch := uint32(sp.Get("recoveryEpoch").Float()); gotEpoch != wantEpoch {
			t.Fatalf("patch[%d].recoveryEpoch = %d, want %d", idx, gotEpoch, wantEpoch)
		}
		if gotClear := sp.Get("clearAll").Bool(); gotClear != wantClearAll {
			t.Fatalf("patch[%d].clearAll = %t, want %t", idx, gotClear, wantClearAll)
		}
	}

	err := p.Run(func() {
		w, err := p.NewWindow(platform.WindowOptions{Title: "BFCacheEpoch"}, h)
		if err != nil {
			t.Fatal(err)
		}
		win := w.(*Window)

		// Initial sync carries recoveryEpoch=0.
		win.SyncHosts([]platform.HostSpec{
			{ID: "wv", Kind: platform.HostWebView, Rect: platform.Rect{W: 120, H: 80}, Clip: platform.Rect{W: 120, H: 80}, Mode: platform.HostLive, Focus: true},
		})
		if len(mh.syncPatches) != 1 {
			t.Fatalf("syncPatches = %d, want 1", len(mh.syncPatches))
		}
		assertPatch(0, true, 0, false)

		// Normal BFCache cycle: suspend(0) emits (false, 0); resume(true, 1) emits exactly one (true, 1).
		mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 0))
		drainPlatform(p)
		if len(mh.syncPatches) != 2 {
			t.Fatalf("after suspend syncPatches = %d, want 2", len(mh.syncPatches))
		}
		assertPatch(1, false, 0, false)

		mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 1))
		drainPlatform(p)
		if len(mh.syncPatches) != 3 {
			t.Fatalf("after resume(1) syncPatches = %d, want 3 (deduplicated)", len(mh.syncPatches))
		}
		assertPatch(2, true, 1, false)

		// Out-of-order stale suspend(0) must never regress p.recoveryEpoch below 1.
		mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 0))
		drainPlatform(p)
		if p.recoveryEpoch != 1 || len(mh.syncPatches) != 4 {
			t.Fatalf("stale suspend regressed epoch=%d patches=%d", p.recoveryEpoch, len(mh.syncPatches))
		}
		assertPatch(3, false, 1, false)

		// 11-step drift / prev==visible: MsgVisibility(true) flips docVisible first, then
		// LifecycleResume(true, 2) must still emit a lightweight patch carrying recoveryEpoch=2.
		mh.sendBytes(EncodeVisibility(true))
		drainPlatform(p)
		if len(mh.syncPatches) != 5 {
			t.Fatalf("after visibility(true) syncPatches = %d, want 5", len(mh.syncPatches))
		}
		assertPatch(4, true, 1, false)

		mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 2))
		drainPlatform(p)
		if len(mh.syncPatches) != 6 {
			t.Fatalf("prev==visible resume(2) must emit epoch patch, got patches=%d", len(mh.syncPatches))
		}
		assertPatch(5, true, 2, false)

		// Hidden window (Hide): LifecycleResume must still emit (false, 3) and (false, 4) even though
		// w.acceptsInput() stays false across suspend/resume.
		win.Hide()
		if len(mh.syncPatches) != 7 {
			t.Fatalf("after Hide syncPatches = %d, want 7", len(mh.syncPatches))
		}
		assertPatch(6, false, 2, false)

		mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 2))
		drainPlatform(p)
		if len(mh.syncPatches) != 7 {
			t.Fatalf("hidden suspend with unchanged (false, 2) should deduplicate, got %d", len(mh.syncPatches))
		}

		mh.sendBytes(EncodePageLifecycle(LifecycleResume, true, 3))
		drainPlatform(p)
		if len(mh.syncPatches) != 8 {
			t.Fatalf("hidden resume(true, 3) must emit (false, 3), got %d", len(mh.syncPatches))
		}
		assertPatch(7, false, 3, false)

		// Even when docVisible stays false (prev==visible==false) and window is hidden, resume(false, 4) emits (false, 4).
		mh.sendBytes(EncodePageLifecycle(LifecycleSuspend, false, 3))
		drainPlatform(p)
		mh.sendBytes(EncodePageLifecycle(LifecycleResume, false, 4))
		drainPlatform(p)
		if len(mh.syncPatches) != 9 {
			t.Fatalf("hidden resume(false, 4) must emit (false, 4), got %d", len(mh.syncPatches))
		}
		assertPatch(8, false, 4, false)

		// Window.Close emits clearAll with recoveryEpoch=4.
		win.Close()
		if len(mh.syncPatches) != 10 {
			t.Fatalf("after Close syncPatches = %d, want 10", len(mh.syncPatches))
		}
		assertPatch(9, false, 4, true)
		p.Quit()
	})
	if err != nil {
		t.Fatal(err)
	}
}
