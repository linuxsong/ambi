//go:build darwin && !ios && arm64

package darwin

import (
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

const webFocusScript = `document.addEventListener('keydown', event => {
	if (!event.isTrusted || event.key !== 'Tab' || event.ctrlKey || event.metaKey ||
		event.altKey || event.isComposing || event.defaultPrevented) return;
	const tabbable = Array.from(document.querySelectorAll(
		'a[href], area[href], button, input, select, textarea, iframe, summary, [tabindex], [contenteditable]'
	)).filter(el => el.tabIndex >= 0 && !el.matches(':disabled') && !el.closest('[inert]') &&
		el.getClientRects().length && getComputedStyle(el).visibility === 'visible');
	tabbable.sort((a, b) => (a.tabIndex || Infinity) - (b.tabIndex || Infinity));
	if (!tabbable.length) return;
	const boundary = tabbable[event.shiftKey ? 0 : tabbable.length - 1];
	if (boundary === document.activeElement) {
		event.preventDefault();
		window.webkit.messageHandlers.ambiFocus.postMessage(event.shiftKey ? 'previous' : 'next');
	}
}, true);`

func webInternalWorld() objc.ID {
	return send(class("WKContentWorld"), "worldWithName:", nsString("ambi-internal"))
}

func (h *webHost) installFocusScript() {
	world := webInternalWorld()
	if world == 0 {
		return
	}
	send(h.content, "addScriptMessageHandler:contentWorld:name:", h.delegate, world, nsString("ambiFocus"))
	script := send(send(class("WKUserScript"), "alloc"), "initWithSource:injectionTime:forMainFrameOnly:inContentWorld:",
		nsString(webFocusScript), int64(0), true, world)
	send(h.content, "addUserScript:", script)
	send(script, "release")
}

func (h *webHost) removeFocusScript() {
	if world := webInternalWorld(); world != 0 {
		send(h.content, "removeScriptMessageHandlerForName:contentWorld:", nsString("ambiFocus"), world)
	}
}

func (w *window) watchWebFocus(watch bool) {
	if w.watchingWebFocus == watch {
		return
	}
	w.watchingWebFocus = watch
	key := nsString("firstResponder")
	if watch {
		send(w.nsWindow, "addObserver:forKeyPath:options:context:", w.delegate, key, uint64(0), uintptr(0))
	} else {
		send(w.nsWindow, "removeObserver:forKeyPath:", w.delegate, key)
		w.observedWebFocus = nil
	}
}

func (w *window) webResponder() *webHost {
	first := send(w.nsWindow, "firstResponder")
	if first == 0 || first == w.view || !sendBool(first, "isKindOfClass:", class("NSView")) {
		return nil
	}
	for _, h := range w.webHosts {
		if first == h.view || sendBool(first, "isDescendantOf:", h.view) {
			return h
		}
	}
	return nil
}

// isFirstResponder reports whether h's WKWebView (or one of its subviews) is
// currently the window's first responder without relying on w.webHosts, so
// destroy can still restore focus after the caller has detached h from w.webHosts.
func (h *webHost) isFirstResponder() bool {
	if h == nil || h.w == nil || h.w.nsWindow == 0 || h.view == 0 {
		return false
	}
	first := send(h.w.nsWindow, "firstResponder")
	if first == 0 || first == h.w.view || !sendBool(first, "isKindOfClass:", class("NSView")) {
		return false
	}
	return first == h.view || sendBool(first, "isDescendantOf:", h.view)
}

func observeWebFocus(self objc.ID, _ objc.SEL, key, _, _ objc.ID, _ uintptr) {
	w := delegateWindow(self)
	if w == nil {
		return
	}
	if w.app != nil {
		w.app.enterCallback()
		defer w.app.leaveCallback()
	}
	if !w.live() || !w.webActive() || goString(key) != "firstResponder" {
		return
	}
	before, after := w.observedWebFocus, w.webResponder()
	w.observedWebFocus = after
	if w.settingWebFocus || before == after {
		return
	}
	if after != nil && after.webInteractive() {
		after.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventFocusIn})
	} else if before != nil {
		before.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventFocusOut})
	}
}

func (h *webHost) webInteractive() bool {
	return webInteractive(&h.spec)
}

func webInteractive(spec *platform.HostSpec) bool {
	return spec.Mode == platform.HostLive && !spec.Disabled && spec.Cutout.Empty()
}

func (w *window) setWebResponder(view objc.ID) {
	w.settingWebFocus = true
	defer func() { w.settingWebFocus = false }()
	send(w.nsWindow, "makeFirstResponder:", view)
	w.observedWebFocus = w.webResponder()
}

func (w *window) syncWebFocus() {
	current := w.webResponder()
	for _, h := range w.webOrder {
		if h.spec.Focus && h.webInteractive() {
			if current != h {
				w.setWebResponder(h.view)
			}
			return
		}
	}
	if current != nil {
		w.setWebResponder(w.view)
	}
}

func (h *webHost) leaveWebFocus(delta int) {
	if !h.webInteractive() || h.w.webResponder() != h {
		return
	}
	h.w.setWebResponder(h.w.view)
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventFocusOut, Delta: delta})
}

func (w *window) webKeyEquivalent(event objc.ID) bool {
	if !w.live() || !w.webActive() || len(w.webHosts) == 0 || send(event, "type") != eventTypeKeyDown {
		return false
	}
	h := w.webResponder()
	if h == nil || !h.webInteractive() {
		return false
	}
	e := keyEventFrom(event, true)
	if e.Key == "tab" && (e.Mods == platform.ModCtrl || e.Mods == platform.ModCtrl|platform.ModShift) {
		delta := 1
		if e.Mods&platform.ModShift != 0 {
			delta = -1
		}
		h.leaveWebFocus(delta)
		return true
	}
	if e.Mods&(platform.ModCmd|platform.ModCtrl) == 0 {
		return false
	}
	// Keep native menu shortcuts ahead of application key bindings.
	menu := send(w.app.nsApp, "mainMenu")
	return sendBool(menu, "performKeyEquivalent:", event) || w.h.Key(e)
}

func (w *window) invalidateWebIME() {
	if len(w.webHosts) != 0 && w.webResponder() != nil {
		first := send(w.nsWindow, "firstResponder")
		send(send(first, "inputContext"), "invalidateCharacterCoordinates")
	}
}
