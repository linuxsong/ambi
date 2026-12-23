//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime"
	"slices"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

const wpeFocusWorld = "ambi-internal"

const wpeFocusScript = `document.addEventListener('keydown', event => {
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

type webRequestKind uint8

const (
	webRequestAlert webRequestKind = iota + 1
	webRequestConfirm
	webRequestPrompt
	webRequestFiles
)

type webRequest struct {
	kind webRequestKind
	obj  uintptr // retained WebKitScriptDialog* or WebKitFileChooserRequest*
}

type signalBinding struct {
	obj   uintptr
	sigID uintptr
}

type webViewHost struct {
	wh         *WindowHosts
	mgr        *Manager
	rt         *Runtime
	spec       platform.HostSpec
	wv         uintptr // WebKitWebView* (refcount=1, owned)
	wpeView    uintptr // WPEView* (borrowed from wv)
	toplevel   uintptr // WPEToplevel* (owned)
	ucm        uintptr // WebKitUserContentManager* (owned)
	msgNonce   string  // per-view top-frame secret authenticating window.ambi.postMessage
	worldCName []byte  // NUL-terminated wpeFocusWorld kept alive across registration

	sigIDs  []signalBinding
	cbClean []func()

	// Geometry and visibility state.
	width, height int32
	scale         float64
	visible       bool
	focused       bool

	// Frame staging and immutable *image.RGBA publication.
	frames FrameBuffer

	// Navigation, title, and termination recovery state.
	lastURL, lastTitle string
	pending            string // last Navigate URL until commit or provisional failure
	loading            bool
	loadFailed         bool
	terminated         bool

	// Pending async Eval callbacks (for cleanup/failure on destroy/termination).
	pendingEvals map[uintptr]uint64

	// Pending JS dialog and file chooser requests (ADR-014).
	requests    map[uint64]webRequest
	nextRequest uint64

	// Pending page <select> option menu and context menu (ADR-090 stage 3).
	optMenu *pendingOptionMenu
	ctxMenu *pendingContextMenu

	// Input method context (pure-Go WebKitInputMethodContext subclass).
	im *imContext

	// Pointer state for WPE enter/leave, delta, and modifier masks.
	pointerInside bool
	lastX, lastY  float64
	heldButtons   platform.PointerButtons

	destroyed bool
	soloLease nativeDispatchLease
}

func (h *webViewHost) lease() *nativeDispatchLease {
	if h.mgr != nil {
		return h.mgr.lease()
	}
	if h.wh != nil && h.wh.mgr != nil {
		return h.wh.mgr.lease()
	}
	return &h.soloLease
}

func (h *webViewHost) enterNative() *nativeDispatchLease {
	l := h.lease()
	l.enter()
	return l
}

func (h *webViewHost) nativeViewReady() bool {
	return h != nil && !h.destroyed && h.wv != 0 && h.rt != nil
}

func (h *webViewHost) nativeWPEViewReady() bool {
	return h != nil && !h.destroyed && h.wpeView != 0 && h.rt != nil
}

func (h *webViewHost) nativeToplevelReady() bool {
	return h != nil && !h.destroyed && h.toplevel != 0 && h.rt != nil
}

func generateMessageNonce() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func (wh *WindowHosts) createHost(s platform.HostSpec, scale float32) (*webViewHost, error) {
	if wh.mgr == nil {
		return nil, platform.ErrUnsupported
	}
	if err := wh.mgr.ensureInit(); err != nil {
		return nil, err
	}
	lease := wh.mgr.lease()
	lease.enter()
	defer lease.leave()

	stillLive := func() bool {
		return !wh.closed && wh.live() && !wh.mgr.closed
	}
	if !stillLive() {
		return nil, platform.ErrUnsupported
	}
	rt := wh.mgr.rt
	if rt == nil || wh.mgr.display == 0 {
		return nil, platform.ErrUnsupported
	}
	unref := func(obj uintptr) {
		if obj != 0 && rt.gObjectUnref != nil {
			rt.gObjectUnref(obj)
		}
	}
	cfg, _ := s.Config.(platform.WebViewConfig)

	var session uintptr
	if cfg.Ephemeral {
		session = rt.webkitNetworkSessionNewEphemeral()
		if session == 0 {
			return nil, fmt.Errorf("linuxwpe: webkit_network_session_new_ephemeral failed")
		}
		defer unref(session) // WebKitWebView retains its network-session property.
	} else {
		var err error
		session, err = wh.mgr.persistentSession()
		if err != nil {
			return nil, err
		}
	}
	if !stillLive() {
		return nil, platform.ErrUnsupported
	}

	ucm := rt.webkitUserContentManagerNew()
	if ucm == 0 {
		return nil, fmt.Errorf("linuxwpe: webkit_user_content_manager_new failed")
	}
	if !stillLive() {
		unref(ucm)
		return nil, platform.ErrUnsupported
	}

	nonce := generateMessageNonce()
	worldBytes := cStringBytes(wpeFocusWorld)
	rollbackUCM := func() {
		rt.unregisterScriptMessageHandler(ucm, "ambi", 0)
		if len(worldBytes) > 0 {
			rt.unregisterScriptMessageHandler(ucm, "ambiFocus", uintptr(unsafe.Pointer(&worldBytes[0])))
			runtime.KeepAlive(worldBytes)
		}
		if rt.webkitUserContentManagerRemoveScripts != nil {
			rt.webkitUserContentManagerRemoveScripts(ucm)
		}
		unref(ucm)
	}

	// Register main-world message bridge ("ambi") and isolated-world Tab focus handler ("ambiFocus").
	rt.registerScriptMessageHandler(ucm, "ambi", 0)
	if !stillLive() {
		rollbackUCM()
		return nil, platform.ErrUnsupported
	}
	rt.registerScriptMessageHandler(ucm, "ambiFocus", uintptr(unsafe.Pointer(&worldBytes[0])))
	runtime.KeepAlive(worldBytes)
	if !stillLive() {
		rollbackUCM()
		return nil, platform.ErrUnsupported
	}

	addTopScript := func(src string) bool {
		if src == "" {
			return true
		}
		us := rt.webkitUserScriptNew(src, webkitUserContentInjectTopFrame, webkitUserScriptInjectAtDocumentStart, 0, 0)
		if !stillLive() {
			if us != 0 && rt.webkitUserScriptUnref != nil {
				rt.webkitUserScriptUnref(us)
			}
			return false
		}
		if us != 0 {
			rt.webkitUserContentManagerAddScript(ucm, us)
			rt.webkitUserScriptUnref(us)
		}
		return stillLive()
	}
	if !addTopScript(makePageBridgeScript(nonce)) || !addTopScript(cfg.Script) {
		rollbackUCM()
		return nil, platform.ErrUnsupported
	}
	if us := rt.webkitUserScriptNewForWorld(wpeFocusScript, webkitUserContentInjectTopFrame, webkitUserScriptInjectAtDocumentStart, wpeFocusWorld, 0, 0); us != 0 {
		if !stillLive() {
			if rt.webkitUserScriptUnref != nil {
				rt.webkitUserScriptUnref(us)
			}
			rollbackUCM()
			return nil, platform.ErrUnsupported
		}
		rt.webkitUserContentManagerAddScript(ucm, us)
		rt.webkitUserScriptUnref(us)
	}
	if !stillLive() {
		rollbackUCM()
		return nil, platform.ErrUnsupported
	}

	wv := rt.newWebKitWebView(wh.mgr.display, wh.mgr.webCtx, session, ucm)
	// JSC may have initialized even if WebView construction failed.
	EnsureJSCSignalStacks()
	if wv == 0 {
		rollbackUCM()
		return nil, fmt.Errorf("linuxwpe: WebKitWebView creation failed")
	}
	if !stillLive() {
		unref(wv)
		rollbackUCM()
		return nil, platform.ErrUnsupported
	}

	if settings := rt.webkitWebViewGetSettings(wv); settings != 0 {
		rt.webkitSettingsSetJSCanOpenWindows(settings, 0)
		rt.webkitSettingsSetEnableDevExtras(settings, 0)
	}
	if !stillLive() {
		unref(wv)
		rollbackUCM()
		return nil, platform.ErrUnsupported
	}

	wpeView := rt.webkitWebViewGetWPEView(wv)
	if wpeView == 0 || !stillLive() {
		unref(wv)
		rollbackUCM()
		if wpeView == 0 {
			return nil, errors.New("linuxwpe: WPEView/WPEToplevel creation failed")
		}
		return nil, platform.ErrUnsupported
	}
	tl := rt.wpeDisplayCreateToplevel(wh.mgr.display, 1)
	if tl == 0 {
		unref(wv)
		rollbackUCM()
		return nil, errors.New("linuxwpe: WPEView/WPEToplevel creation failed")
	}
	if !stillLive() {
		unref(tl)
		unref(wv)
		rollbackUCM()
		return nil, platform.ErrUnsupported
	}

	// Publish host immediately before attaching IM/signals so any reentrant
	// destroy/Close transfers cleanup cleanly through WindowHosts.
	h := &webViewHost{
		wh:         wh,
		mgr:        wh.mgr,
		rt:         rt,
		spec:       s,
		wv:         wv,
		wpeView:    wpeView,
		toplevel:   tl,
		ucm:        ucm,
		msgNonce:   nonce,
		worldCName: worldBytes,
		scale:      1,
	}
	if wh.hosts == nil {
		wh.hosts = make(map[string]*webViewHost)
	}
	wh.hosts[s.ID] = h
	wh.mgr.activeViews++

	if rt.webkitWebViewSetIMContext != nil {
		if im := rt.newIMContext(h); im != nil {
			if h.destroyed {
				im.detach()
				im.unref()
				return h, nil
			}
			h.im = im
			rt.webkitWebViewSetIMContext(wv, im.obj)
		}
	}
	if h.destroyed {
		return h, nil
	}
	h.connectSignals()
	if h.destroyed {
		return h, nil
	}
	if h.nativeWPEViewReady() && h.nativeToplevelReady() && rt.wpeViewSetToplevel != nil {
		rt.wpeViewSetToplevel(wpeView, tl)
	}
	if h.destroyed {
		return h, nil
	}
	h.applyGeometry(s, scale)
	if h.destroyed {
		return h, nil
	}
	if h.nativeWPEViewReady() && rt.wpeViewMap != nil {
		rt.wpeViewMap(wpeView)
	}
	if h.destroyed {
		return h, nil
	}
	h.visible = s.Visible()
	if h.nativeWPEViewReady() && rt.wpeViewSetVisible != nil {
		rt.wpeViewSetVisible(wpeView, boolToInt32(h.visible))
	}
	return h, nil
}

func (h *webViewHost) connectSignals() {
	if h.rt == nil || h.rt.gSignalConnectData == nil {
		return
	}
	callbacks.ensureInit()

	// 1. WPEView::buffer-rendered & cursor vtable handler
	if h.wpeView != 0 {
		view := h.wpeView
		lease := h.lease()
		callbacks.mu.Lock()
		bufID := callbacks.allocIDLocked()
		callbacks.bufferHandlers[bufID] = func(_, buf uintptr) { h.onBufferRendered(buf) }
		callbacks.cursorHandlers[view] = func(name string) { h.onCursorChanged(name) }
		if lease != nil {
			callbacks.cursorLeases[view] = lease
		}
		callbacks.mu.Unlock()
		h.bindSignal(view, "buffer-rendered", callbacks.trampBuffer, bufID, func() {
			callbacks.mu.Lock()
			delete(callbacks.bufferHandlers, bufID)
			delete(callbacks.cursorHandlers, view)
			delete(callbacks.cursorLeases, view)
			callbacks.mu.Unlock()
		})
	}

	if h.wv != 0 {
		// 2. WebKitWebView::load-changed
		callbacks.mu.Lock()
		lcID := callbacks.allocIDLocked()
		callbacks.loadChangedHandlers[lcID] = func(_ uintptr, ev uint32) { h.onLoadChanged(ev) }
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "load-changed", callbacks.trampLoadChanged, lcID, func() {
			callbacks.mu.Lock()
			delete(callbacks.loadChangedHandlers, lcID)
			callbacks.mu.Unlock()
		})

		// 3. WebKitWebView::load-failed
		callbacks.mu.Lock()
		lfID := callbacks.allocIDLocked()
		callbacks.loadFailedHandlers[lfID] = func(_ uintptr, ev uint32, uri, gerr uintptr) bool {
			return h.onLoadFailed(ev, uri, gerr)
		}
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "load-failed", callbacks.trampLoadFailed, lfID, func() {
			callbacks.mu.Lock()
			delete(callbacks.loadFailedHandlers, lfID)
			callbacks.mu.Unlock()
		})

		// 4. WebKitWebView::notify::uri & notify::title
		callbacks.mu.Lock()
		uriID := callbacks.allocIDLocked()
		callbacks.notifyHandlers[uriID] = func(_, _ uintptr) { h.onNotifyURI() }
		titleID := callbacks.allocIDLocked()
		callbacks.notifyHandlers[titleID] = func(_, _ uintptr) { h.onNotifyTitle() }
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "notify::uri", callbacks.trampNotify, uriID, func() {
			callbacks.mu.Lock()
			delete(callbacks.notifyHandlers, uriID)
			callbacks.mu.Unlock()
		})
		h.bindSignal(h.wv, "notify::title", callbacks.trampNotify, titleID, func() {
			callbacks.mu.Lock()
			delete(callbacks.notifyHandlers, titleID)
			callbacks.mu.Unlock()
		})

		// 5. WebKitWebView::decide-policy
		callbacks.mu.Lock()
		polID := callbacks.allocIDLocked()
		callbacks.decidePolicyHandlers[polID] = func(_, decision uintptr, policyType uint32) bool {
			return h.onDecidePolicy(decision, policyType)
		}
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "decide-policy", callbacks.trampDecidePolicy, polID, func() {
			callbacks.mu.Lock()
			delete(callbacks.decidePolicyHandlers, polID)
			callbacks.mu.Unlock()
		})

		// 6. WebKitWebView::create (window.open)
		callbacks.mu.Lock()
		createID := callbacks.allocIDLocked()
		callbacks.createHandlers[createID] = func(_, navAction uintptr) uintptr {
			return h.onCreate(navAction)
		}
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "create", callbacks.trampCreate, createID, func() {
			callbacks.mu.Lock()
			delete(callbacks.createHandlers, createID)
			callbacks.mu.Unlock()
		})

		// 8. WebKitWebView::script-dialog
		callbacks.mu.Lock()
		dlgID := callbacks.allocIDLocked()
		callbacks.dialogHandlers[dlgID] = func(_, dialog uintptr) bool { return h.onScriptDialog(dialog) }
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "script-dialog", callbacks.trampDialog, dlgID, func() {
			callbacks.mu.Lock()
			delete(callbacks.dialogHandlers, dlgID)
			callbacks.mu.Unlock()
		})

		// 9. WebKitWebView::run-file-chooser
		callbacks.mu.Lock()
		fcID := callbacks.allocIDLocked()
		callbacks.fileChooserHandlers[fcID] = func(_, req uintptr) bool { return h.onFileChooser(req) }
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "run-file-chooser", callbacks.trampFileChooser, fcID, func() {
			callbacks.mu.Lock()
			delete(callbacks.fileChooserHandlers, fcID)
			callbacks.mu.Unlock()
		})

		// 10. WebKitWebView::web-process-terminated
		callbacks.mu.Lock()
		termID := callbacks.allocIDLocked()
		callbacks.terminatedHandlers[termID] = func(_ uintptr, reason uint32) { h.onProcessTerminated(reason) }
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "web-process-terminated", callbacks.trampTerminated, termID, func() {
			callbacks.mu.Lock()
			delete(callbacks.terminatedHandlers, termID)
			callbacks.mu.Unlock()
		})

		// 11. WebKitWebView::show-option-menu (<select> dropdowns)
		callbacks.mu.Lock()
		optID := callbacks.allocIDLocked()
		callbacks.optionMenuHandlers[optID] = func(_, menu, rect uintptr) bool { return h.onOptionMenu(menu, rect) }
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "show-option-menu", callbacks.trampOptionMenu, optID, func() {
			callbacks.mu.Lock()
			delete(callbacks.optionMenuHandlers, optID)
			callbacks.mu.Unlock()
		})

		// 12. WebKitWebView::context-menu (right-click context menus)
		callbacks.mu.Lock()
		ctxID := callbacks.allocIDLocked()
		callbacks.contextMenuHandlers[ctxID] = func(_, menu, hit uintptr) bool { return h.onContextMenu(menu, hit) }
		callbacks.mu.Unlock()
		h.bindSignal(h.wv, "context-menu", callbacks.trampContextMenu, ctxID, func() {
			callbacks.mu.Lock()
			delete(callbacks.contextMenuHandlers, ctxID)
			callbacks.mu.Unlock()
		})
	}

	if h.ucm != 0 {
		// 7. WebKitUserContentManager::script-message-received::ambi & ::ambiFocus
		callbacks.mu.Lock()
		msgID := callbacks.allocIDLocked()
		callbacks.scriptMsgHandlers[msgID] = func(_, jscVal uintptr) { h.onScriptMessage(jscVal, false) }
		focusMsgID := callbacks.allocIDLocked()
		callbacks.scriptMsgHandlers[focusMsgID] = func(_, jscVal uintptr) { h.onScriptMessage(jscVal, true) }
		callbacks.mu.Unlock()
		h.bindSignal(h.ucm, "script-message-received::ambi", callbacks.trampScriptMsg, msgID, func() {
			callbacks.mu.Lock()
			delete(callbacks.scriptMsgHandlers, msgID)
			callbacks.mu.Unlock()
		})
		h.bindSignal(h.ucm, "script-message-received::ambiFocus", callbacks.trampScriptMsg, focusMsgID, func() {
			callbacks.mu.Lock()
			delete(callbacks.scriptMsgHandlers, focusMsgID)
			callbacks.mu.Unlock()
		})
	}
}

func (h *webViewHost) bindSignal(obj uintptr, sig string, tramp, userData uintptr, clean func()) {
	if h.destroyed || obj == 0 || h.rt == nil || h.rt.gSignalConnectData == nil {
		if clean != nil {
			clean()
		}
		return
	}
	sigID := h.rt.gSignalConnectData(obj, sig, tramp, userData, 0, 0)
	if h.destroyed {
		if sigID != 0 && h.rt.gSignalDisconnect != nil {
			h.rt.gSignalDisconnect(obj, sigID)
		}
		if clean != nil {
			clean()
		}
		return
	}
	h.sigIDs = append(h.sigIDs, signalBinding{obj: obj, sigID: sigID})
	if clean != nil {
		h.cbClean = append(h.cbClean, clean)
	}
}

func (h *webViewHost) destroy() {
	if h.destroyed {
		return
	}
	h.destroyed = true
	lease := h.enterNative()
	var hasPanic bool
	var firstPanic any
	defer func() {
		runProtected(&hasPanic, &firstPanic, lease.leave)
		if hasPanic {
			panic(firstPanic)
		}
	}()

	rt := h.rt
	// Sever all inbound routes before canceling requests so any synchronous
	// callbacks fired during cancellation observe a disconnected host.
	sigIDs := h.sigIDs
	h.sigIDs = nil
	if rt != nil && rt.gSignalDisconnect != nil {
		for _, b := range sigIDs {
			if b.obj != 0 && b.sigID != 0 {
				runProtected(&hasPanic, &firstPanic, func() { rt.gSignalDisconnect(b.obj, b.sigID) })
			}
		}
	}
	cbClean := h.cbClean
	h.cbClean = nil
	for _, fn := range cbClean {
		runProtected(&hasPanic, &firstPanic, fn)
	}
	// Host is already marked destroyed, so pending evals only detach callbacks
	// without allocating an error or posting events.
	runProtected(&hasPanic, &firstPanic, func() { h.failPendingEvals(nil) })
	if h.im != nil {
		im := h.im
		runProtected(&hasPanic, &firstPanic, im.detach)
	}

	runProtected(&hasPanic, &firstPanic, h.cancelRequests)
	runProtected(&hasPanic, &firstPanic, h.frames.Reset)
	if h.mgr != nil && h.mgr.activeViews > 0 {
		h.mgr.activeViews--
	}

	lease.runOrDefer(h.releaseNativeResources)
}

func (h *webViewHost) releaseHostUCM(rt *Runtime, ucm uintptr, hasPanic *bool, firstPanic *any) {
	if ucm == 0 || rt == nil {
		return
	}
	runProtected(hasPanic, firstPanic, func() {
		rt.unregisterScriptMessageHandler(ucm, "ambi", 0)
	})
	if len(h.worldCName) > 0 {
		runProtected(hasPanic, firstPanic, func() {
			rt.unregisterScriptMessageHandler(ucm, "ambiFocus", uintptr(unsafe.Pointer(&h.worldCName[0])))
			runtime.KeepAlive(h.worldCName)
		})
	}
	if rt.webkitUserContentManagerRemoveScripts != nil {
		runProtected(hasPanic, firstPanic, func() {
			rt.webkitUserContentManagerRemoveScripts(ucm)
		})
	}
}

func releaseHostWPEView(rt *Runtime, wpeView uintptr, wasFocused bool, hasPanic *bool, firstPanic *any) {
	if wpeView == 0 || rt == nil {
		return
	}
	if wasFocused && rt.wpeViewFocusOut != nil {
		runProtected(hasPanic, firstPanic, func() { rt.wpeViewFocusOut(wpeView) })
	}
	if rt.wpeViewSetVisible != nil {
		runProtected(hasPanic, firstPanic, func() { rt.wpeViewSetVisible(wpeView, 0) })
	}
	if rt.wpeViewUnmap != nil {
		runProtected(hasPanic, firstPanic, func() { rt.wpeViewUnmap(wpeView) })
	}
	if rt.wpeViewSetToplevel != nil {
		runProtected(hasPanic, firstPanic, func() { rt.wpeViewSetToplevel(wpeView, 0) })
	}
}

func (h *webViewHost) releaseNativeResources() {
	rt := h.rt
	var hasPanic bool
	var firstPanic any

	// Snapshot and clear every owned handle up front so reentrancy or panics
	// never double-unref, and run each teardown stage under recover protection.
	ucm := h.ucm
	h.ucm = 0
	wv := h.wv
	h.wv = 0
	im := h.im
	h.im = nil
	wpeView := h.wpeView
	wasFocused := h.focused
	h.wpeView = 0
	h.focused = false
	toplevel := h.toplevel
	h.toplevel = 0

	h.releaseHostUCM(rt, ucm, &hasPanic, &firstPanic)
	if wv != 0 && rt != nil {
		if rt.webkitWebViewStopLoading != nil {
			runProtected(&hasPanic, &firstPanic, func() { rt.webkitWebViewStopLoading(wv) })
		}
		if im != nil && rt.webkitWebViewSetIMContext != nil {
			runProtected(&hasPanic, &firstPanic, func() { rt.webkitWebViewSetIMContext(wv, 0) })
		}
	}
	if im != nil {
		runProtected(&hasPanic, &firstPanic, im.unref)
	}
	releaseHostWPEView(rt, wpeView, wasFocused, &hasPanic, &firstPanic)
	if rt != nil && rt.gObjectUnref != nil {
		if wv != 0 {
			runProtected(&hasPanic, &firstPanic, func() { rt.gObjectUnref(wv) })
		}
		if toplevel != 0 {
			runProtected(&hasPanic, &firstPanic, func() { rt.gObjectUnref(toplevel) })
		}
		if ucm != 0 {
			runProtected(&hasPanic, &firstPanic, func() { rt.gObjectUnref(ucm) })
		}
	}
	if hasPanic {
		panic(firstPanic)
	}
}

func (h *webViewHost) sync(s platform.HostSpec, scale float32) {
	if h.destroyed {
		return
	}
	lease := h.enterNative()
	defer lease.leave()

	h.spec = s
	wasVisible := h.visible
	h.visible = s.Visible()
	h.applyGeometry(s, scale)
	if h.destroyed {
		return
	}

	if h.visible != wasVisible && h.nativeWPEViewReady() && h.rt.wpeViewSetVisible != nil {
		h.rt.wpeViewSetVisible(h.wpeView, boolToInt32(h.visible))
		if h.destroyed {
			return
		}
	}

	wantFocus := s.Focus && !s.Disabled && s.Mode == platform.HostLive && h.visible
	if wantFocus == h.focused {
		return
	}
	if !wantFocus {
		h.focused = false
		if h.nativeWPEViewReady() && h.rt.wpeViewFocusOut != nil {
			h.rt.wpeViewFocusOut(h.wpeView)
		}
		return
	}
	if h.nativeWPEViewReady() && h.rt.wpeViewFocusIn != nil {
		h.rt.wpeViewFocusIn(h.wpeView)
	}
	if !h.destroyed {
		h.focused = true
	}
}

func (h *webViewHost) applyScale(scale float32) {
	if h.destroyed {
		return
	}
	sc := float64(scale)
	if math.IsNaN(sc) || math.IsInf(sc, 0) || sc <= 0 {
		sc = 1
	}
	if sc == h.scale {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	if h.nativeToplevelReady() && h.rt.wpeToplevelScaleChanged != nil {
		h.rt.wpeToplevelScaleChanged(h.toplevel, sc)
	}
	if !h.destroyed {
		h.scale = sc
	}
}

func finitePositiveInt32(v float32) (int32, bool) {
	f := math.Round(float64(v))
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 1 || f > math.MaxInt32 {
		return 0, false
	}
	return int32(f), true
}

func (h *webViewHost) applyGeometry(s platform.HostSpec, scale float32) {
	if h.destroyed {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	h.applyScale(scale)
	if h.destroyed {
		return
	}
	w, okW := finitePositiveInt32(s.Rect.W)
	ht, okH := finitePositiveInt32(s.Rect.H)
	if !okW || !okH || (w == h.width && ht == h.height) {
		return
	}
	if h.nativeToplevelReady() && h.rt.wpeToplevelResize != nil {
		h.rt.wpeToplevelResize(h.toplevel, w, ht)
	}
	if !h.destroyed {
		h.width, h.height = w, ht
	}
}

func (h *webViewHost) snapshot() platform.HostImage {
	img, _ := h.frames.Front()
	if img == nil {
		return platform.HostImage{}
	}
	// Whole-frame composited snapshots leave Region empty so ui/webview.go
	// keeps the exact float layout box and preserves .Radius(...) corners.
	return platform.HostImage{
		Pixels: img,
	}
}

// bufferPixelFormat resolves the source pixel format of buf by checking its
// concrete WPEBuffer subtype before calling subtype-specific format getters
// (WPE's format getters return a default ARGB8888 value on type mismatch).
// Unsupported subtypes or formats are logged and rejected so frames are never
// interpreted with wrong channel or alpha semantics.
func (r *Runtime) bufferPixelFormat(buf uintptr) (PixelFormat, bool) {
	if r == nil || buf == 0 || r.gTypeCheckInstanceIsA == nil {
		slog.Debug("linuxwpe: cannot inspect WPEBuffer pixel format (missing type check)")
		return 0, false
	}
	if r.wpeBufferSHMGetType != nil {
		if shmType := r.wpeBufferSHMGetType(); shmType != 0 && r.gTypeCheckInstanceIsA(buf, shmType) != 0 {
			if r.wpeBufferSHMGetFormat == nil {
				slog.Debug("linuxwpe: missing wpe_buffer_shm_get_format binding")
				return 0, false
			}
			switch format := r.wpeBufferSHMGetFormat(buf); format {
			case wpePixelFormatARGB8888:
				return PixelFormatBGRA8888, true
			default:
				slog.Debug("linuxwpe: unsupported WPEBufferSHM pixel format", "format", format)
				return 0, false
			}
		}
	}
	if r.wpeBufferDMABufGetType != nil {
		if dmaType := r.wpeBufferDMABufGetType(); dmaType != 0 && r.gTypeCheckInstanceIsA(buf, dmaType) != 0 {
			if r.wpeBufferDMABufGetFormat == nil {
				slog.Debug("linuxwpe: missing wpe_buffer_dma_buf_get_format binding")
				return 0, false
			}
			switch fourcc := r.wpeBufferDMABufGetFormat(buf); fourcc {
			case drmFormatARGB8888:
				return PixelFormatBGRA8888, true
			case drmFormatXRGB8888:
				return PixelFormatBGRX8888, true
			default:
				slog.Debug("linuxwpe: unsupported WPEBufferDMABuf pixel format", "fourcc", fmt.Sprintf("0x%08x", fourcc))
				return 0, false
			}
		}
	}
	slog.Debug("linuxwpe: unsupported WPEBuffer subtype")
	return 0, false
}

func (h *webViewHost) onBufferRendered(buf uintptr) {
	rt := h.rt
	// WPE may finish a buffer after the view has been hidden or destroyed.
	if h.destroyed || !h.visible || buf == 0 || rt == nil ||
		rt.wpeBufferGetWidth == nil || rt.wpeBufferGetHeight == nil ||
		rt.wpeBufferImportToPixels == nil || rt.gBytesGetData == nil {
		return
	}
	lease := h.enterNative()
	defer lease.leave()

	w := int(rt.wpeBufferGetWidth(buf))
	ht := int(rt.wpeBufferGetHeight(buf))
	if h.destroyed || !h.visible || w <= 0 || ht <= 0 || w > math.MaxInt/4/ht {
		return
	}
	pixFmt, ok := rt.bufferPixelFormat(buf)
	if !ok || h.destroyed || !h.visible {
		return
	}

	var gerr *GError
	gbytes := rt.wpeBufferImportToPixels(buf, &gerr)
	if gerr != nil {
		slog.Debug("linuxwpe: wpe_buffer_import_to_pixels failed", "err", rt.takeGError(gerr))
		return
	}
	if gbytes == 0 || h.destroyed || !h.visible {
		return
	}
	// wpe_buffer_import_to_pixels returns transfer-none GBytes* owned by WPEBuffer;
	// do NOT call g_bytes_unref (ADR-090 section 4.4).
	// WPE WebKit 2.54.3+ guarantees tightly packed rows (width * 4 bytes/row) with no padding.
	var byteLen uintptr
	dataPtr := rt.gBytesGetData(gbytes, &byteLen)
	if h.destroyed || !h.visible || dataPtr == 0 || byteLen == 0 || byteLen > uintptr(math.MaxInt) {
		return
	}

	rowBytes := w * 4
	need := ht * rowBytes
	if int(byteLen) < need {
		slog.Debug("linuxwpe: short pixel buffer from wpe_buffer_import_to_pixels",
			"width", w, "height", ht, "got", int(byteLen), "need", need)
		return
	}
	raw := unsafe.Slice((*byte)(cPtr(dataPtr)), need)
	if _, ok := h.frames.CopyFrom(raw, w, ht, rowBytes, pixFmt); !ok {
		return
	}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventFrame})
}

func (h *webViewHost) onCursorChanged(name string) {
	if h.destroyed {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	h.postEvent(platform.WebViewEvent{
		Kind:   platform.WebViewEventCursor,
		Cursor: MapCursorName(name),
	})
}

func (h *webViewHost) url() string {
	if !h.nativeViewReady() || h.rt.webkitWebViewGetURI == nil {
		return ""
	}
	lease := h.enterNative()
	defer lease.leave()
	return goString(h.rt.webkitWebViewGetURI(h.wv))
}

func (h *webViewHost) allows(raw string) bool {
	if raw == "" || !h.nativeViewReady() || h.wh == nil {
		return false
	}
	if handler := h.wh.handler(); handler != nil {
		if policy, ok := handler.(platform.HostNavigationPolicy); ok {
			return policy.HostAllowNavigation(h.spec.ID, raw)
		}
	}
	return platform.DefaultWebNavigation(raw)
}

func (h *webViewHost) navigate(raw string) error {
	if !h.nativeViewReady() || h.rt.webkitWebViewLoadURI == nil {
		return platform.ErrUnsupported
	}
	lease := h.enterNative()
	defer lease.leave()
	if !h.allows(raw) {
		return fmt.Errorf("linuxwpe: WebView navigation denied")
	}
	if !h.nativeViewReady() || h.rt.webkitWebViewLoadURI == nil {
		return platform.ErrUnsupported
	}
	// A previous load can still commit before this command starts.
	h.pending, h.loading = raw, false
	h.rt.webkitWebViewLoadURI(h.wv, raw)
	return nil
}

func (h *webViewHost) back() {
	if !h.nativeViewReady() || h.rt.webkitWebViewGoBack == nil {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	h.rt.webkitWebViewGoBack(h.wv)
}

func (h *webViewHost) reload() error {
	if !h.nativeViewReady() || h.rt.webkitWebViewReload == nil {
		return platform.ErrUnsupported
	}
	lease := h.enterNative()
	defer lease.leave()
	if h.terminated {
		if h.pending != "" {
			return h.navigate(h.pending)
		}
		cur := h.url()
		if !h.nativeViewReady() || h.rt.webkitWebViewReload == nil {
			return platform.ErrUnsupported
		}
		if cur == "" && h.lastURL != "" {
			return h.navigate(h.lastURL)
		}
	}
	h.rt.webkitWebViewReload(h.wv)
	return nil
}

func (h *webViewHost) finishEvalCallback(cbID uintptr, reqID uint64, rt *Runtime, wv, res uintptr) {
	lease := h.enterNative()
	defer lease.leave()
	delete(h.pendingEvals, cbID)
	if h.destroyed {
		return
	}
	var gerr *GError
	val := rt.webkitWebViewEvaluateJSFinish(wv, res, &gerr)
	if gerr != nil {
		err := rt.takeGError(gerr)
		if val != 0 && rt.gObjectUnref != nil {
			rt.gObjectUnref(val)
		}
		if reqID != 0 && !h.destroyed {
			h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: reqID, Err: err})
		}
		return
	}
	if reqID == 0 || h.destroyed {
		if val != 0 && rt.gObjectUnref != nil {
			rt.gObjectUnref(val)
		}
		return
	}
	ev := platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: reqID}
	if val == 0 ||
		(rt.jscValueIsUndefined != nil && rt.jscValueIsUndefined(val) != 0) ||
		(rt.jscValueIsNull != nil && rt.jscValueIsNull(val) != 0) {
		ev.Result = "null"
	} else if rt.jscValueToJSON == nil {
		ev.Err = errors.New("linuxwpe: WebView result is not JSON")
	} else {
		jsonPtr := rt.jscValueToJSON(val, 0)
		if jsonPtr == 0 {
			ev.Err = errors.New("linuxwpe: WebView result is not JSON")
		} else {
			ev.Result = goString(jsonPtr)
			if rt.gFree != nil {
				rt.gFree(jsonPtr)
			}
		}
	}
	if val != 0 && rt.gObjectUnref != nil {
		rt.gObjectUnref(val)
	}
	if !h.destroyed {
		h.postEvent(ev)
	}
}

func (h *webViewHost) eval(js string, reqID uint64) error {
	if h.terminated || !h.nativeViewReady() || h.rt.webkitWebViewEvaluateJS == nil || h.rt.webkitWebViewEvaluateJSFinish == nil {
		return platform.ErrUnavailable
	}
	lease := h.enterNative()
	defer lease.leave()
	callbacks.ensureInit()
	rt := h.rt
	callbacks.mu.Lock()
	cbID := callbacks.allocIDLocked()
	if h.pendingEvals == nil {
		h.pendingEvals = make(map[uintptr]uint64)
	}
	h.pendingEvals[cbID] = reqID
	callbacks.evalAsyncHandlers[cbID] = func(wv, res uintptr) {
		h.finishEvalCallback(cbID, reqID, rt, wv, res)
	}
	callbacks.mu.Unlock()

	rt.webkitWebViewEvaluateJS(h.wv, js, int64(len(js)), 0, 0, 0, callbacks.trampEvalAsync, cbID)
	return nil
}

func (h *webViewHost) failPendingEvals(err error) {
	if len(h.pendingEvals) == 0 {
		return
	}
	callbacks.mu.Lock()
	ids := make([]uintptr, 0, len(h.pendingEvals))
	for cbID := range h.pendingEvals {
		ids = append(ids, cbID)
		delete(callbacks.evalAsyncHandlers, cbID)
	}
	callbacks.mu.Unlock()
	slices.Sort(ids)
	for _, cbID := range ids {
		reqID := h.pendingEvals[cbID]
		delete(h.pendingEvals, cbID)
		if reqID != 0 && err != nil && !h.destroyed {
			h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: reqID, Err: err})
		}
	}
}

func (h *webViewHost) postMessage(data string) {
	encoded, _ := json.Marshal(data)
	h.eval("void window.ambi?.onMessage?.("+string(encoded)+")", 0)
}

func (h *webViewHost) onLoadChanged(ev uint32) {
	if h.destroyed {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	switch ev {
	case webkitLoadStarted:
		h.terminated = false
		h.loading = true
		h.loadFailed = false
		h.closePopups()
		if h.destroyed {
			return
		}
		u := h.url()
		if h.destroyed {
			return
		}
		h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventLoadStart, URL: u})
	case webkitLoadCommitted:
		if h.loading {
			h.pending = ""
		}
	case webkitLoadFinished:
		failed := h.loadFailed
		h.loading = false
		h.loadFailed = false
		if !failed {
			u := h.url()
			if h.destroyed {
				return
			}
			h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: u})
		}
	}
}

func (h *webViewHost) onLoadFailed(_ uint32, failingURIPtr, gerrPtr uintptr) bool {
	if h.destroyed {
		return true
	}
	lease := h.enterNative()
	defer lease.leave()

	domain, code, msg := readGError(gerrPtr)
	failingURI := goString(failingURIPtr)
	// If a link navigation was rejected in decide-policy before LOAD_STARTED,
	// do not emit a spurious load error (matches darwin WebView navigation policy).
	if !h.loading && h.rt != nil && h.rt.webkitPolicyErrorQuark != nil &&
		domain == h.rt.webkitPolicyErrorQuark() && code == webkitPolicyErrorFrameLoadInterruptedByPolicy {
		return true
	}
	if h.destroyed {
		return true
	}
	// A provisional load canceled by a newer Navigate should not clear the newer pending URL.
	isCancelled := h.rt != nil && h.rt.webkitNetworkErrorQuark != nil &&
		domain == h.rt.webkitNetworkErrorQuark() && code == webkitNetworkErrorCancelled
	if h.destroyed {
		return true
	}
	// A missing failure URI cannot identify a command; the current URI
	// may already belong to a different navigation.
	if !isCancelled && failingURI == h.pending {
		h.pending = ""
	}
	if failingURI == "" {
		failingURI = h.url()
		if h.destroyed {
			return true
		}
	}
	h.loadFailed = true
	h.loading = false
	if msg == "" {
		msg = fmt.Sprintf("load failed (code %d)", code)
	}
	h.postEvent(platform.WebViewEvent{
		Kind: platform.WebViewEventLoad,
		URL:  failingURI,
		Err:  errors.New(msg),
	})
	return true
}

func (h *webViewHost) onNotifyURI() {
	if h.destroyed {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	u := h.url()
	if h.destroyed {
		return
	}
	if u != "" && u != h.lastURL {
		h.lastURL = u
		h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventNavigate, URL: u})
	}
}

func (h *webViewHost) onNotifyTitle() {
	if !h.nativeViewReady() || h.rt.webkitWebViewGetTitle == nil {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	title := goString(h.rt.webkitWebViewGetTitle(h.wv))
	if h.destroyed {
		return
	}
	if title != h.lastTitle {
		h.lastTitle = title
		h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventTitle, Title: title})
	}
}

func (h *webViewHost) onDecidePolicy(decision uintptr, policyType uint32) bool {
	rt := h.rt
	if !h.nativeViewReady() || decision == 0 ||
		rt.webkitPolicyDecisionUse == nil || rt.webkitPolicyDecisionIgnore == nil {
		return false
	}
	lease := h.enterNative()
	defer lease.leave()
	switch policyType {
	case webkitPolicyDecisionNavigationAction:
		if rt.webkitNavPolicyDecisionGetAction == nil || rt.webkitNavActionGetRequest == nil || rt.webkitURIRequestGetURI == nil {
			return false
		}
		var uri string
		if action := rt.webkitNavPolicyDecisionGetAction(decision); action != 0 {
			if req := rt.webkitNavActionGetRequest(action); req != 0 {
				uri = goString(rt.webkitURIRequestGetURI(req))
			}
		}
		if h.allows(uri) && h.nativeViewReady() {
			rt.webkitPolicyDecisionUse(decision)
		} else {
			rt.webkitPolicyDecisionIgnore(decision)
		}
		return true

	case webkitPolicyDecisionNewWindowAction:
		if rt.webkitNavPolicyDecisionGetAction == nil || rt.webkitNavActionGetRequest == nil || rt.webkitURIRequestGetURI == nil {
			return false
		}
		if action := rt.webkitNavPolicyDecisionGetAction(decision); action != 0 {
			if req := rt.webkitNavActionGetRequest(action); req != 0 {
				h.emitNewWindow(goString(rt.webkitURIRequestGetURI(req)))
			}
		}
		rt.webkitPolicyDecisionIgnore(decision)
		return true

	case webkitPolicyDecisionResponse:
		if rt.webkitRespPolicyDecisionIsMainFrame == nil || rt.webkitRespPolicyDecisionGetResponse == nil ||
			rt.webkitURIResponseGetURI == nil || rt.webkitRespPolicyDecisionIsMIMESupp == nil {
			return false
		}
		if rt.webkitRespPolicyDecisionIsMainFrame(decision) == 0 {
			rt.webkitPolicyDecisionUse(decision)
			return true
		}
		var uri string
		if resp := rt.webkitRespPolicyDecisionGetResponse(decision); resp != 0 {
			uri = goString(rt.webkitURIResponseGetURI(resp))
		}
		if h.allows(uri) && rt.webkitRespPolicyDecisionIsMIMESupp(decision) != 0 && h.nativeViewReady() {
			rt.webkitPolicyDecisionUse(decision)
		} else {
			rt.webkitPolicyDecisionIgnore(decision)
		}
		return true
	}
	return false
}

func (h *webViewHost) onCreate(navAction uintptr) uintptr {
	if h.destroyed || navAction == 0 || h.rt == nil ||
		h.rt.webkitNavActionGetRequest == nil || h.rt.webkitURIRequestGetURI == nil {
		return 0
	}
	lease := h.enterNative()
	defer lease.leave()
	req := h.rt.webkitNavActionGetRequest(navAction)
	if req == 0 || h.destroyed {
		return 0
	}
	u := goString(h.rt.webkitURIRequestGetURI(req))
	if h.destroyed {
		return 0
	}
	h.emitNewWindow(u)
	return 0 // never open a native popup window
}

func (h *webViewHost) emitNewWindow(u string) {
	if u == "" || u == "about:blank" {
		slog.Debug("linuxwpe: WebView ignored a new window without an address", "url", u)
		return
	}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventNewWindow, URL: u})
}

func (h *webViewHost) onScriptMessage(jscVal uintptr, isFocusWorld bool) {
	rt := h.rt
	if h.destroyed || jscVal == 0 || rt == nil ||
		rt.jscValueIsString == nil || rt.jscValueToString == nil {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	if rt.jscValueIsString(jscVal) == 0 {
		return
	}
	cstr := rt.jscValueToString(jscVal)
	if cstr == 0 {
		return
	}
	raw := goString(cstr)
	if rt.gFree != nil {
		rt.gFree(cstr)
	}
	if h.destroyed {
		return
	}

	if isFocusWorld {
		switch raw {
		case "previous":
			h.leaveFocus(-1)
		case "next":
			h.leaveFocus(1)
		}
		return
	}

	data, origin, ok := parsePageMessage(raw, h.msgNonce, h.url)
	if !ok || h.destroyed {
		return
	}
	h.postEvent(platform.WebViewEvent{
		Kind:   platform.WebViewEventMessage,
		Data:   data,
		Origin: origin,
	})
}

func (h *webViewHost) leaveFocus(delta int) {
	if h.destroyed || !h.focused {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	h.focused = false
	if h.nativeWPEViewReady() && h.rt.wpeViewFocusOut != nil {
		h.rt.wpeViewFocusOut(h.wpeView)
	}
	if !h.destroyed {
		h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventFocusOut, Delta: delta})
	}
}

func (h *webViewHost) onScriptDialog(dialog uintptr) bool {
	rt := h.rt
	if h.destroyed || dialog == 0 || rt == nil || rt.webkitScriptDialogGetType == nil {
		return false
	}
	lease := h.enterNative()
	defer lease.leave()
	kind := rt.webkitScriptDialogGetType(dialog)
	if h.destroyed {
		return true
	}
	if kind == webkitScriptDialogBeforeUnloadConfirm {
		if rt.webkitScriptDialogConfirmSet == nil {
			return false
		}
		rt.webkitScriptDialogConfirmSet(dialog, 1)
		return true
	}
	if h.terminated {
		return true // Handled synchronously without retaining the dialog.
	}
	if rt.webkitScriptDialogGetMessage == nil || rt.webkitScriptDialogRef == nil {
		return false
	}
	var reqKind webRequestKind
	var dlgKind platform.WebViewDialogKind
	var defText string

	switch kind {
	case webkitScriptDialogAlert:
		reqKind = webRequestAlert
		dlgKind = platform.WebViewDialogAlert
	case webkitScriptDialogConfirm:
		reqKind = webRequestConfirm
		dlgKind = platform.WebViewDialogConfirm
	case webkitScriptDialogPrompt:
		reqKind = webRequestPrompt
		dlgKind = platform.WebViewDialogPrompt
		if rt.webkitScriptDialogPromptDefaultText != nil {
			defText = goString(rt.webkitScriptDialogPromptDefaultText(dialog))
		}
	default:
		return false
	}
	if h.destroyed {
		return true
	}

	msg := goString(rt.webkitScriptDialogGetMessage(dialog))
	if h.destroyed {
		return true
	}
	rt.webkitScriptDialogRef(dialog)
	reqID := h.addRequest(reqKind, dialog)
	h.postEvent(platform.WebViewEvent{
		Kind:    platform.WebViewEventDialog,
		ReqID:   reqID,
		Dialog:  dlgKind,
		Data:    msg,
		Default: defText,
		// WebKitScriptDialog does not identify the initiating frame.
		Origin:    "null",
		MainFrame: false,
	})
	return true
}

func (h *webViewHost) onFileChooser(req uintptr) bool {
	rt := h.rt
	if h.destroyed || req == 0 || rt == nil ||
		rt.webkitFileChooserGetSelectMultiple == nil || rt.gObjectRef == nil {
		return false
	}
	lease := h.enterNative()
	defer lease.leave()
	if h.terminated {
		if rt.webkitFileChooserCancel != nil {
			rt.webkitFileChooserCancel(req)
		}
		return true
	}
	multiple := rt.webkitFileChooserGetSelectMultiple(req) != 0
	if h.destroyed {
		return true
	}
	rt.gObjectRef(req)
	reqID := h.addRequest(webRequestFiles, req)
	h.postEvent(platform.WebViewEvent{
		Kind:     platform.WebViewEventFileChooser,
		ReqID:    reqID,
		Multiple: multiple,
	})
	return true
}

func (h *webViewHost) onProcessTerminated(_ uint32) {
	if h.destroyed {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	h.terminated = true
	h.loading = false
	if h.im != nil {
		h.im.onFocusOut()
		if h.destroyed {
			return
		}
	}
	h.cancelRequests()
	if h.destroyed {
		return
	}
	h.failPendingEvals(errors.New("linuxwpe: web content process terminated"))
	if h.destroyed {
		return
	}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
}

func (h *webViewHost) addRequest(kind webRequestKind, obj uintptr) uint64 {
	if h.requests == nil {
		h.requests = make(map[uint64]webRequest)
	}
	h.nextRequest++
	h.requests[h.nextRequest] = webRequest{kind: kind, obj: obj}
	return h.nextRequest
}

func (h *webViewHost) reply(reqID uint64, ok bool, text string, paths []string) {
	if h.destroyed {
		return
	}
	r, found := h.requests[reqID]
	if !found {
		return
	}
	delete(h.requests, reqID)
	h.finishRequest(r, ok, text, paths)
}

func finishDialogRequest(rt *Runtime, r webRequest, ok bool, text string) {
	var hasPanic bool
	var firstPanic any
	switch r.kind {
	case webRequestConfirm:
		if rt.webkitScriptDialogConfirmSet != nil {
			runProtected(&hasPanic, &firstPanic, func() { rt.webkitScriptDialogConfirmSet(r.obj, boolToInt32(ok)) })
		}
	case webRequestPrompt:
		if ok && rt.webkitScriptDialogPromptSetText != nil {
			runProtected(&hasPanic, &firstPanic, func() { rt.webkitScriptDialogPromptSetText(r.obj, text) })
		}
	}
	if rt.webkitScriptDialogClose != nil {
		runProtected(&hasPanic, &firstPanic, func() { rt.webkitScriptDialogClose(r.obj) })
	}
	if rt.webkitScriptDialogUnref != nil {
		runProtected(&hasPanic, &firstPanic, func() { rt.webkitScriptDialogUnref(r.obj) })
	}
	if hasPanic {
		panic(firstPanic)
	}
}

func finishFileRequest(rt *Runtime, obj uintptr, ok bool, paths []string) {
	var hasPanic bool
	var firstPanic any
	if ok && len(paths) > 0 {
		if rt.webkitFileChooserSelectFiles != nil {
			runProtected(&hasPanic, &firstPanic, func() {
				cBufs := make([][]byte, len(paths))
				ptrs := make([]*byte, len(paths)+1)
				for i, p := range paths {
					cBufs[i] = cStringBytes(p)
					ptrs[i] = &cBufs[i][0]
				}
				rt.webkitFileChooserSelectFiles(obj, &ptrs[0])
				runtime.KeepAlive(cBufs)
				runtime.KeepAlive(ptrs)
			})
		}
	} else if rt.webkitFileChooserCancel != nil {
		runProtected(&hasPanic, &firstPanic, func() { rt.webkitFileChooserCancel(obj) })
	}
	if rt.gObjectUnref != nil {
		runProtected(&hasPanic, &firstPanic, func() { rt.gObjectUnref(obj) })
	}
	if hasPanic {
		panic(firstPanic)
	}
}

func (h *webViewHost) finishRequest(r webRequest, ok bool, text string, paths []string) {
	rt := h.rt
	if r.obj == 0 || rt == nil {
		return
	}
	lease := h.enterNative()
	defer lease.leave()
	switch r.kind {
	case webRequestAlert, webRequestConfirm, webRequestPrompt:
		finishDialogRequest(rt, r, ok, text)
	case webRequestFiles:
		finishFileRequest(rt, r.obj, ok, paths)
	}
}

func (h *webViewHost) cancelRequests() {
	lease := h.enterNative()
	var hasPanic bool
	var firstPanic any
	defer func() {
		runProtected(&hasPanic, &firstPanic, lease.leave)
		if hasPanic {
			panic(firstPanic)
		}
	}()
	runProtected(&hasPanic, &firstPanic, h.closePopups)
	if len(h.requests) == 0 {
		return
	}
	reqs := h.requests
	h.requests = nil
	ids := make([]uint64, 0, len(reqs))
	for id := range reqs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		r := reqs[id]
		runProtected(&hasPanic, &firstPanic, func() { h.finishRequest(r, false, "", nil) })
	}
}

func (h *webViewHost) dispatchWPEEvent(ev uintptr) {
	if ev == 0 || h.rt == nil {
		return
	}
	rt := h.rt
	lease := h.enterNative()
	defer lease.leave()
	if rt.wpeEventUnref != nil {
		defer rt.wpeEventUnref(ev)
	}
	if h.nativeWPEViewReady() && rt.wpeViewEvent != nil {
		rt.wpeViewEvent(h.wpeView, ev)
	}
}

func (h *webViewHost) pointer(ev platform.PointerEvent) bool {
	if !h.nativeWPEViewReady() {
		return false
	}
	rt := h.rt
	lease := h.enterNative()
	defer lease.leave()

	ts := wpeTimestamp()
	x, y := float64(ev.X), float64(ev.Y)
	ensureEnter := func(mods uint32) {
		if h.pointerInside {
			return
		}
		h.pointerInside = true
		h.lastX, h.lastY = x, y
		if rt.wpeEventPointerMoveNew != nil {
			h.dispatchWPEEvent(rt.wpeEventPointerMoveNew(wpeEventPointerEnter, h.wpeView, wpeInputSourceMouse, ts, mods, x, y, 0, 0))
		}
	}

	switch ev.Phase {
	case platform.PointerMove:
		if rt.wpeEventPointerMoveNew == nil {
			return false
		}
		mods := MapModifiers(ev.Mods, ButtonModifierMask(h.heldButtons))
		ensureEnter(mods)
		if !h.nativeWPEViewReady() {
			return true
		}
		dx, dy := x-h.lastX, y-h.lastY
		h.lastX, h.lastY = x, y
		h.dispatchWPEEvent(rt.wpeEventPointerMoveNew(wpeEventPointerMove, h.wpeView, wpeInputSourceMouse, ts, mods, x, y, dx, dy))
		return true

	case platform.PointerDown:
		btn := MapButton(ev.Button)
		bit, ok := ev.Button.Mask()
		if btn == 0 || !ok || rt.wpeEventPointerButtonNew == nil {
			return false
		}
		ensureEnter(MapModifiers(ev.Mods, ButtonModifierMask(h.heldButtons)))
		if !h.nativeWPEViewReady() {
			return true
		}
		h.lastX, h.lastY = x, y
		h.heldButtons |= bit
		pressCount := uint32(max(1, ev.Clicks))
		mods := MapModifiers(ev.Mods, ButtonModifierMask(h.heldButtons))
		h.dispatchWPEEvent(rt.wpeEventPointerButtonNew(wpeEventPointerDown, h.wpeView, wpeInputSourceMouse, ts, mods, btn, x, y, pressCount))
		return true

	case platform.PointerUp:
		btn := MapButton(ev.Button)
		bit, ok := ev.Button.Mask()
		if btn == 0 || !ok || rt.wpeEventPointerButtonNew == nil {
			return false
		}
		h.lastX, h.lastY = x, y
		h.heldButtons &^= bit
		mods := MapModifiers(ev.Mods, ButtonModifierMask(h.heldButtons))
		// WPEPlatform requires press_count=0 on WPE_EVENT_POINTER_UP.
		h.dispatchWPEEvent(rt.wpeEventPointerButtonNew(wpeEventPointerUp, h.wpeView, wpeInputSourceMouse, ts, mods, btn, x, y, 0))
		return true

	case platform.PointerCancel:
		wasHeld := h.heldButtons != 0
		if ev.Button == platform.PointerButtonNone {
			h.heldButtons = 0
		} else if bit, ok := ev.Button.Mask(); ok {
			h.heldButtons &^= bit
		}
		if h.pointerInside && (ev.Button == platform.PointerButtonNone || (wasHeld && h.heldButtons == 0)) {
			h.pointerInside = false
			if rt.wpeEventPointerMoveNew != nil {
				mods := MapModifiers(ev.Mods, ButtonModifierMask(h.heldButtons))
				h.dispatchWPEEvent(rt.wpeEventPointerMoveNew(wpeEventPointerLeave, h.wpeView, wpeInputSourceMouse, ts, mods, x, y, 0, 0))
			}
		}
		return true

	case platform.PointerLeave:
		if !h.pointerInside || rt.wpeEventPointerMoveNew == nil {
			return false
		}
		h.pointerInside = false
		h.heldButtons = 0
		mods := MapModifiers(ev.Mods, 0)
		h.dispatchWPEEvent(rt.wpeEventPointerMoveNew(wpeEventPointerLeave, h.wpeView, wpeInputSourceMouse, ts, mods, x, y, 0, 0))
		return true
	}
	return false
}

func (h *webViewHost) scroll(ev platform.ScrollEvent) bool {
	if ev.Pinch || !h.nativeWPEViewReady() || h.rt.wpeEventScrollNew == nil {
		return false
	}
	lease := h.enterNative()
	defer lease.leave()
	dx, dy, precise, isStop := ScrollDeltas(ev)
	src := wpeInputSourceMouse
	if ev.Precise {
		src = wpeInputSourceTouchpad
	}
	mods := MapModifiers(ev.Mods, ButtonModifierMask(h.heldButtons))
	se := h.rt.wpeEventScrollNew(h.wpeView, src, wpeTimestamp(), mods, dx, dy, boolToInt32(precise), boolToInt32(isStop), float64(ev.X), float64(ev.Y))
	if se == 0 {
		return false
	}
	h.dispatchWPEEvent(se)
	return true
}

func (h *webViewHost) key(ev platform.KeyEvent) bool {
	if !h.nativeWPEViewReady() || h.rt.wpeEventKeyboardNew == nil {
		return false
	}
	lease := h.enterNative()
	defer lease.leave()
	if IsPasteKey(ev) {
		h.mgr.syncExternalClipboardToWPE()
		if !h.nativeWPEViewReady() || h.rt.wpeEventKeyboardNew == nil {
			return true
		}
	}
	keyval, keycode, ok := MapKeyToKeysym(ev.Key, ev.Text, ev.Mods)
	if !ok {
		return false
	}
	evType := wpeEventKeyboardKeyUp
	if ev.Down {
		evType = wpeEventKeyboardKeyDown
	}
	mods := MapModifiers(ev.Mods, ButtonModifierMask(h.heldButtons))
	ke := h.rt.wpeEventKeyboardNew(evType, h.wpeView, wpeInputSourceKeyboard, wpeTimestamp(), mods, keycode, keyval)
	if ke == 0 {
		return false
	}
	h.dispatchWPEEvent(ke)
	return true
}

func (h *webViewHost) handleIME(ev platform.HostIMEEvent) bool {
	if h.destroyed || h.im == nil {
		return false
	}
	return h.im.handleIME(ev)
}

func (h *webViewHost) postEvent(ev platform.WebViewEvent) {
	if h.wh == nil {
		return
	}
	id := h.spec.ID
	h.wh.post(func() {
		if h.destroyed || h.wh.closed || !h.wh.live() {
			return
		}
		switch ev.Kind {
		case platform.WebViewEventDialog, platform.WebViewEventFileChooser:
			if _, pending := h.requests[ev.ReqID]; !pending || h.terminated {
				return
			}
		case platform.WebViewEventOptionMenu:
			if h.optMenu == nil || h.optMenu.reqID != ev.ReqID {
				return
			}
		case platform.WebViewEventContextMenu:
			if h.ctxMenu == nil || h.ctxMenu.reqID != ev.ReqID {
				return
			}
		}
		if handler := h.wh.handler(); handler != nil {
			handler.HostEvent(id, ev)
		}
	})
}

var monotonicOrigin = time.Now()

func wpeTimestamp() uint32 {
	return wpeTimestampSince(monotonicOrigin)
}

func wpeTimestampSince(origin time.Time) uint32 {
	ms := time.Since(origin).Milliseconds()
	if ms < 0 {
		return 0
	}
	return uint32(ms & 0x7fffffff)
}

func boolToInt32(b bool) int32 {
	if b {
		return 1
	}
	return 0
}
