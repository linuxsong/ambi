//go:build darwin && !ios && arm64

package darwin

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGUIWebViewFocusAndWorldIsolation(t *testing.T) {
	requireVisibleGUI(t)
	handler := &webTestHandler{allow: func(s string) bool { return s == "about:blank" }}
	var w *window
	r := platform.Rect{W: 280, H: 180}
	spec := platform.HostSpec{ID: "web", Kind: platform.HostWebView, Rect: r, Clip: r, Mode: platform.HostLive, Focus: true,
		Config: platform.WebViewConfig{Ephemeral: true}}
	onMain(t, func() {
		var err error
		w, err = newWindow(gui, platform.WindowOptions{Title: "WebView focus test", Width: 320, Height: 240}, handler)
		if err != nil {
			panic(err)
		}
		w.SyncHosts([]platform.HostSpec{spec})
		h := w.webHosts["web"]
		if w.webResponder() != h {
			panic("host focus did not make WKWebView the first responder")
		}
		send(h.view, "loadHTMLString:baseURL:", nsString(`<!doctype html><input id="one"><input id="two">`), uintptr(0))
	})
	t.Cleanup(func() { onMain(t, w.Close) })

	await := func(what string, match func(platform.WebViewEvent) bool) {
		t.Helper()
		waitFor(t, what, 5*time.Second, func() bool {
			var seen bool
			onMain(t, func() {
				for _, event := range handler.events {
					seen = seen || match(event)
				}
			})
			return seen
		})
	}
	await("page load", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventLoad && e.Err == nil })
	onMain(t, func() {
		w.webHosts["web"].eval(`document.querySelector('#two').focus();
			document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'Tab',bubbles:true}));
			typeof window.webkit.messageHandlers.ambiFocus`, 1)
	})
	await("page cannot see internal bridge", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventEval && e.ReqID == 1 && e.Result == `"undefined"`
	})
	onMain(t, func() {
		if w.webResponder() == nil {
			panic("a page-generated Tab escaped from the web view")
		}
		postToWindow(w, keyEvent(t, w, evKeyDown, 48, "\t", 0, false))
	})
	await("trusted Tab leaves the final input", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventFocusOut && e.Delta == 1
	})
	onMain(t, func() {
		h := w.webHosts["web"]
		if w.webResponder() != nil {
			panic("Tab did not restore the content responder")
		}
		// A native responder change (as on a click) is observed by KVO.
		send(w.nsWindow, "makeFirstResponder:", h.view)
	})
	await("native focus observation", func(e platform.WebViewEvent) bool { return e.Kind == platform.WebViewEventFocusIn })
	onMain(t, func() {
		send(w.app.nsApp, "sendEvent:", keyEvent(t, w, evKeyDown, 48, "\x19", flagControl|flagShift, false))
	})
	await("Ctrl+Shift+Tab exits in reverse", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventFocusOut && e.Delta == -1
	})

	onMain(t, func() {
		handler.events = nil
		h := w.webHosts["web"]
		w.setWebResponder(h.view)
		h.eval(`document.querySelector('#one').focus(); document.activeElement.id`, 2)
	})
	await("focus at first input", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventEval && e.ReqID == 2 && e.Result == `"one"`
	})
	onMain(t, func() {
		postToWindow(w, keyEvent(t, w, evKeyDown, 48, "\x19", flagShift, false))
	})
	await("trusted Shift+Tab leaves first input", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventFocusOut && e.Delta == -1
	})
	onMain(t, func() {
		handler.events = nil
		h := w.webHosts["web"]
		w.setWebResponder(h.view)
		h.eval(`document.body.replaceChildren(); document.querySelectorAll('input').length`, 3)
	})
	await("page with no controls", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventEval && e.ReqID == 3 && e.Result == "0"
	})
	onMain(t, func() {
		send(w.app.nsApp, "sendEvent:", keyEvent(t, w, evKeyDown, 48, "\t", flagControl, false))
	})
	await("Ctrl+Tab exits without page controls", func(e platform.WebViewEvent) bool {
		return e.Kind == platform.WebViewEventFocusOut && e.Delta == 1
	})
}
