//go:build windows

package win32

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	wmActivate = 0x0006

	// ICoreWebView2Controller.
	webMoveFocus         = 12
	webAddMoveFocus      = 13
	webAddGotFocus       = 15
	webAddLostFocus      = 17
	webAddAcceleratorKey = 19

	// ICoreWebView2MoveFocusRequestedEventArgs.
	webGetMoveFocusReason = 3
	webHandleMoveFocus    = 5

	// ICoreWebView2AcceleratorKeyPressedEventArgs.
	webGetKeyKind    = 3
	webGetVirtualKey = 4
	webGetKeyLParam  = 5
	webHandleKey     = 8
)

var (
	procWebGetFocus         = user32.NewProc("GetFocus")
	procWebSetFocus         = user32.NewProc("SetFocus")
	procWebIsChild          = user32.NewProc("IsChild")
	procWebGetForeground    = user32.NewProc("GetForegroundWindow")
	procWebGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")

	iidWebMoveFocus = windows.GUID{Data1: 0x69035451, Data2: 0x6dc7, Data3: 0x4cb8,
		Data4: [8]byte{0x9b, 0xce, 0xb2, 0xbd, 0x70, 0xad, 0x28, 0x9f}}
	iidWebFocusChanged = windows.GUID{Data1: 0x05ea24bd, Data2: 0x6452, Data3: 0x4926,
		Data4: [8]byte{0x90, 0x14, 0x4b, 0x82, 0xb4, 0x98, 0x13, 0x5d}}
	iidWebAccelerator = windows.GUID{Data1: 0xb29c7e28, Data2: 0xfa79, Data3: 0x41a8,
		Data4: [8]byte{0x8e, 0x44, 0x65, 0x81, 0x1c, 0x76, 0xdc, 0xb2}}
)

type webKey struct {
	name    string
	handled bool
}

type webMenuFocusState uint8

const (
	menuWebFocusIdle webMenuFocusState = iota
	menuWebFocusBorrowed
	menuWebFocusRestoring
)

type webMenuRequest struct {
	seq      uintptr
	host     *webHost
	epoch    uint64
	mnemonic uintptr
}

func (w *window) clearWebMenuRequest(host *webHost) {
	if host == nil || w.webMenuReq.host == host {
		w.webMenuReq = webMenuRequest{}
	}
}

func (h *webHost) installWebInputEvents(startEpoch uint64) error {
	events := []webEventBinding{
		{webAddMoveFocus, webAddMoveFocus + 1, iidWebMoveFocus, "MoveFocusRequested", webEventActiveOnly,
			h.moveFocusRequested, nil},
		{webAddGotFocus, webAddGotFocus + 1, iidWebFocusChanged, "GotFocus", webEventFallbackOnInactive,
			func(*webEventGroup, comObject) { h.gotWebFocus() },
			func(comObject) { h.returnMenuFocusToOwner() }},
		{webAddLostFocus, webAddLostFocus + 1, iidWebFocusChanged, "LostFocus", webEventLifecycle,
			func(*webEventGroup, comObject) { h.lostWebFocus() }, nil},
		{webAddAcceleratorKey, webAddAcceleratorKey + 1, iidWebAccelerator, "AcceleratorKeyPressed", webEventActiveOnly,
			h.webAccelerator, nil},
	}
	return h.bindWebEvents(startEpoch, h.controller, events)
}

func (w *window) webOwnsFocus(hwnd uintptr) bool {
	for _, h := range w.webHosts {
		if h.ownsFocus(hwnd) {
			return true
		}
	}
	return false
}

func ownsContainerFocus(container, hwnd uintptr) bool {
	return container != 0 && hwnd != 0 &&
		(hwnd == container || call(procWebIsChild, container, hwnd) != 0)
}

func (h *webHost) ownsFocus(hwnd uintptr) bool {
	return ownsContainerFocus(h.container, hwnd)
}

func (h *webHost) returnMenuFocusToOwner() {
	if h.w.webMenuActive() && h.ownsFocus(call(procWebGetFocus)) && !h.w.closed &&
		call(procWebGetForeground) == h.w.hwnd {
		call(procWebSetFocus, h.w.hwnd)
	}
}

func (w *window) webMenuActive() bool {
	return w.p.menuWindow == w || w.menuHolds != 0 || w.webMenuFocus == menuWebFocusBorrowed
}

func (w *window) webActivation(active bool) {
	if len(w.webHosts) == 0 {
		return
	}
	if !active {
		w.clearWebMenuRequest(nil)
		if w.webMenuFocus != menuWebFocusIdle {
			w.webMenuFocus = menuWebFocusIdle
			w.syncUIAFocusState()
		}
		if h := w.webFocused; h != nil {
			w.focusChanged(false)
			h.webAltTap = false
		}
		w.webKeys, w.webTabUp = nil, false
		return
	}
	// WM_ACTIVATE precedes the default WM_SETFOCUS. Restore after that
	// message, if the current host still owns the app's focus.
	w.p.Post(func() {
		if w.closed || w.webMenuActive() || call(procWebGetForeground) != w.hwnd {
			return
		}
		if h := w.webFocused; h != nil && h.live() && h.session.isReady() && h.placement.interactive {
			if !h.ownsFocus(call(procWebGetFocus)) {
				h.controller.call(webMoveFocus, 0) // PROGRAMMATIC
			}
			w.focusChanged(true)
			return
		}
		for _, host := range w.webHosts {
			host.syncWebFocus()
		}
	})
}

func (h *webHost) syncWebFocus() {
	wants := h.session.isReady() && h.applied.Focus && h.placement.interactive
	if !wants {
		if h.focusRequested {
			h.returnWebFocus(0)
		}
		h.focusRequested = false
		return
	}
	if !h.focusRequested && !h.w.webMenuActive() && call(procWebGetForeground) == h.w.hwnd {
		h.focusRequested = true
		if h.w.webFocused != h || !h.ownsFocus(call(procWebGetFocus)) {
			h.controller.call(webMoveFocus, 0) // PROGRAMMATIC
		}
	}
}

func (w *window) releaseWebCaptureForMenu() {
	var gi guiThreadInfo
	gi.size = uint32(unsafe.Sizeof(gi))
	if call(procGetGUIThreadInfo, uintptr(w.p.thread.Load()), uintptr(unsafe.Pointer(&gi))) == 0 || gi.capture == 0 {
		return
	}
	if gi.capture == w.hwnd {
		w.releaseOwnCapture()
		return
	}
	if !w.webOwnsFocus(gi.capture) || call(procWebGetForeground) != w.hwnd {
		return
	}
	call(procSendMessageW, gi.capture, wmCancelMode, 0, 0)
	if w.closed || call(procWebGetForeground) != w.hwnd {
		return
	}
	gi = guiThreadInfo{size: uint32(unsafe.Sizeof(gi))}
	if call(procGetGUIThreadInfo, uintptr(w.p.thread.Load()), uintptr(unsafe.Pointer(&gi))) != 0 && w.webOwnsFocus(gi.capture) {
		call(procSetCapture, w.hwnd)
		if !w.closed {
			w.releaseOwnCapture()
		}
	}
}

// borrowWebFocusForMenu pulls OS keyboard focus back onto the UI-thread owner
// HWND before Win32 enters a modal menu loop. While a cross-process WebView2
// child retains GetFocus(), Windows shares hardware key routing with the child
// thread so keys like Esc or modifier releases can be delivered to WebView2
// instead of the menu modal loop.
func (w *window) borrowWebFocusForMenu() {
	if w.closed {
		return
	}
	for _, h := range w.webHosts {
		h.webAltTap = false
	}
	if w.webMenuFocus == menuWebFocusRestoring {
		// Another menu started before async MoveFocus finished restoring
		// WebView focus; stay borrowed so GotFocus keeps focus off WebView2.
		w.webMenuFocus = menuWebFocusBorrowed
		w.syncUIAFocusState()
	}
	w.releaseWebCaptureForMenu()
	if w.closed {
		return
	}
	focus := call(procWebGetFocus)
	if !w.webOwnsFocus(focus) || call(procWebGetForeground) != w.hwnd {
		return
	}
	w.webMenuFocus = menuWebFocusBorrowed
	w.syncUIAFocusState()
	call(procWebSetFocus, w.hwnd)
	if w.closed {
		w.webMenuFocus = menuWebFocusIdle
	}
}

func (w *window) finishWebMenuFocus() {
	defer w.syncUIAFocusState()
	for _, h := range w.webHosts {
		h.webAltTap = false
	}
	borrowed := w.webMenuFocus == menuWebFocusBorrowed
	w.webMenuFocus = menuWebFocusIdle
	if w.closed || w.p.menuWindow != nil || w.p.menuTray != nil ||
		call(procWebGetForeground) != w.hwnd || call(procWebGetFocus) != w.hwnd {
		return
	}
	h := w.webFocused
	var pending *webHost
	for _, host := range w.webHosts {
		if host.session.isReady() && !host.focusRequested && host.applied.Focus && host.placement.interactive {
			pending = host
			break
		}
	}
	if h != nil && h.live() && h.session.isReady() && h.placement.interactive && (pending == nil || pending == h) {
		w.webMenuFocus = menuWebFocusRestoring
		if hr := h.controller.call(webMoveFocus, 0); !failed(hr) {
			if h.applied.Focus {
				h.focusRequested = true
			}
			return
		}
		w.webMenuFocus = menuWebFocusIdle
	}
	if h != nil {
		h.clearWebFocus(0)
	}
	if pending != nil && pending != h {
		pending.syncWebFocus()
	} else if borrowed {
		w.restoreFrameworkFocus()
	}
}

func (w *window) restoreFrameworkFocus() {
	if w.closed || call(procWebGetForeground) != w.hwnd || call(procWebGetFocus) != w.hwnd {
		return
	}
	w.ime.focused = true
	if w.syncIMEContext() {
		w.placeIME()
	}
	w.focusChanged(true)
	w.syncAccessibilityFocus()
}

func (h *webHost) gotWebFocus() {
	if h.w.webMenuActive() {
		h.returnMenuFocusToOwner()
		if h.applied.Focus && h.placement.interactive {
			h.focusRequested = false
		}
		return
	}
	if h.w.webMenuFocus == menuWebFocusRestoring && h.w.webFocused == h {
		h.w.webMenuFocus = menuWebFocusIdle
		h.w.syncUIAFocusState()
		return
	}
	if !h.placement.interactive || h.w.webFocused == h {
		return
	}
	if h.w.webMenuFocus == menuWebFocusRestoring {
		h.w.webMenuFocus = menuWebFocusIdle
	}
	if old := h.w.webFocused; old != nil {
		old.clearWebFocus(0)
	}
	h.w.webFocused = h
	h.w.syncUIAFocusState()
	h.w.p.Post(func() {
		if h.live() && h.session.eventAction(webEventFallbackOnInactive) == webEventDeliver && h.w.webFocused == h {
			h.w.focusChanged(true)
			h.w.h.HostEvent(h.spec.ID, platform.WebViewEvent{Kind: platform.WebViewEventFocusIn})
		}
	})
}

func (h *webHost) lostWebFocus() {
	if h.w.webMenuFocus != menuWebFocusIdle || h.w.webMenuActive() ||
		call(procWebGetForeground) != h.w.hwnd {
		return
	}
	// A switch to another top-level window should leave the app's
	// logical focus on this WebView for reactivation.
	h.w.p.Post(func() {
		if h.live() && h.w.webFocused == h && h.w.webMenuFocus == menuWebFocusIdle &&
			!h.w.webMenuActive() &&
			call(procWebGetForeground) == h.w.hwnd &&
			!h.ownsFocus(call(procWebGetFocus)) {
			h.clearWebFocus(0)
		}
	})
}

func (h *webHost) clearWebFocus(delta int) {
	if h.w.webFocused == h {
		restoring := h.w.webMenuFocus == menuWebFocusRestoring
		if restoring {
			h.w.webMenuFocus = menuWebFocusIdle
		}
		h.w.webFocused = nil
		h.w.syncUIAFocusState()
		h.webAltTap = false
		h.postFocusOut(delta)
		if restoring {
			h.w.restoreFrameworkFocus()
		}
	}
}

// postFocusOut settles a completed WebView focus loss on the owning host even
// if a same-turn Terminated -> Reload advances epoch before delivery.
func (h *webHost) postFocusOut(delta int) {
	h.w.p.Post(func() {
		if h.live() && h.w.webFocused != h {
			h.w.h.HostEvent(h.spec.ID, platform.WebViewEvent{Kind: platform.WebViewEventFocusOut, Delta: delta})
		}
	})
}

func (h *webHost) returnWebFocus(delta int) {
	if h.w.webFocused == h {
		h.clearWebFocus(delta)
		if h.ownsFocus(call(procWebGetFocus)) && !h.w.closed && call(procWebGetForeground) == h.w.hwnd {
			call(procWebSetFocus, h.w.hwnd)
		}
	}
}

func (h *webHost) moveFocusRequested(group *webEventGroup, args comObject) {
	reason, ok := webUint(args, webGetMoveFocusReason)
	if !ok || !h.isGroupDelivering(group, webEventActiveOnly) || reason != 1 && reason != 2 {
		return
	}
	args.call(webHandleMoveFocus, 1)
	if !h.isGroupDelivering(group, webEventActiveOnly) {
		return
	}
	delta := 1
	if reason == 2 {
		delta = -1
	}
	h.w.p.Post(func() {
		if h.live() {
			h.returnWebFocus(delta)
		}
	})
}

func webModifierDown(vk uint32) bool {
	return int16(call(procWebGetAsyncKeyState, uintptr(vk))) < 0
}

func normalizedWebAltVK(vk uint32, lparam uintptr) uint32 {
	if vk == vkRMenu || vk == vkMenu && lparam&kfExtended != 0 {
		return vkRMenu
	}
	if vk == vkLMenu || vk == vkMenu {
		return vkLMenu
	}
	return 0
}

func (w *window) setWebKey(vk uint32, key webKey) {
	if w.webKeys == nil {
		w.webKeys = make(map[uint32]webKey)
	}
	w.webKeys[vk] = key
}

func (w *window) consumeWebAltUp(altVK uint32) bool {
	key := w.webKeys[altVK]
	delete(w.webKeys, altVK)
	return key.name == "" && key.handled
}

func (w *window) consumeWebTab(vk uint32, down, repeat bool) bool {
	if vk != vkTab || !w.webTabUp {
		return false
	}
	if down {
		w.webTabUp = repeat
		return repeat
	}
	w.webTabUp = false
	return true
}

func (h *webHost) webAccelerator(group *webEventGroup, args comObject) {
	vk, ok := webUint(args, webGetVirtualKey)
	kind, kindOK := webUint(args, webGetKeyKind)
	lparam, paramOK := webUint(args, webGetKeyLParam)
	if !ok || !kindOK || !paramOK || !h.isGroupDelivering(group, webEventActiveOnly) || !h.placement.interactive {
		return
	}
	down := kind == 0 || kind == 2
	repeat := uintptr(lparam)&kfRepeat != 0
	altKey := vk == vkMenu || vk == vkLMenu || vk == vkRMenu
	altGr := webModifierDown(vkRMenu) && webModifierDown(vkControl)
	mods := modifiers(webModifierDown, altGr)
	if !altGr && lparam&(1<<29) != 0 { // the native key's Alt context
		mods |= platform.ModAlt
	}
	if altKey {
		altVK := normalizedWebAltVK(vk, uintptr(lparam))
		if down {
			if !repeat && altVK != 0 {
				if altGr {
					delete(h.w.webKeys, altVK)
				} else {
					h.w.setWebKey(altVK, webKey{})
				}
			}
			h.webAltTap = h.w.menu != 0 && !repeat && !altGr && mods&^platform.ModAlt == 0
		} else if h.w.consumeWebAltUp(altVK) {
			h.webAltTap = false
			args.call(webHandleKey, 1)
		} else if h.webAltTap {
			h.webAltTap = false
			h.webMenuAccelerator(args, 0)
		}
		return
	}
	h.webAltTap = false

	if h.w.consumeWebTab(vk, down, repeat) ||
		vk == vkTab && down && mods&platform.ModCtrl != 0 && mods&(platform.ModAlt|platform.ModCmd) == 0 {
		args.call(webHandleKey, 1)
		h.w.webTabUp = down
		if down && !repeat {
			delta := 1
			if mods&platform.ModShift != 0 {
				delta = -1
			}
			h.w.p.Post(func() {
				if h.live() {
					h.returnWebFocus(delta)
				}
			})
		}
		return
	}

	key := h.w.webKeys[vk]
	if down && !repeat {
		delete(h.w.webKeys, vk)
	} else if !down {
		if reported, handled := h.w.releaseWebKey(vk, mods); reported {
			if handled {
				args.call(webHandleKey, 1)
			}
			return
		}
	}
	if vk == vkF10 && h.w.menu != 0 && mods == 0 {
		if !down {
			entry, ok := h.w.webKeys[vkF10]
			delete(h.w.webKeys, vkF10)
			if ok && entry.name == "" && entry.handled {
				h.webMenuAccelerator(args, 0)
			}
		} else {
			if !repeat {
				h.w.setWebKey(vkF10, webKey{handled: true})
			}
			args.call(webHandleKey, 1)
		}
		return
	}
	if !down || altGr || mods&(platform.ModCtrl|platform.ModAlt) == 0 || isModifierVK(vk) {
		return
	}
	name := keyName(vk, vkToChar)
	if name == "" {
		return
	}
	handled := h.w.reportWebKey(platform.KeyEvent{Key: name, Mods: mods, Down: true, Repeat: repeat})
	if !h.isGroupDelivering(group, webEventActiveOnly) {
		return
	}
	if !handled && h.w.menu != 0 && mods == platform.ModAlt && vk >= 'A' && vk <= 'Z' {
		if !repeat {
			h.webMenuAccelerator(args, uintptr(vk))
		}
		handled = true
	}
	handled = handled || repeat && key.handled
	h.w.setWebKey(vk, webKey{name, handled})
	if handled {
		if mods&platform.ModAlt != 0 && !altGr {
			for _, altVK := range [...]uint32{vkLMenu, vkRMenu} {
				if _, seen := h.w.webKeys[altVK]; seen || webModifierDown(altVK) {
					h.w.setWebKey(altVK, webKey{handled: true})
				}
			}
		}
		args.call(webHandleKey, 1)
	}
}

func (w *window) releaseWebKey(vk uint32, mods platform.Modifiers) (reported, handled bool) {
	key, ok := w.webKeys[vk]
	if !ok || key.name == "" {
		return false, false
	}
	delete(w.webKeys, vk)
	w.reportWebKey(platform.KeyEvent{Key: key.name, Mods: mods})
	return true, key.handled
}

func (w *window) reportWebKey(event platform.KeyEvent) bool {
	p := w.p
	p.enterUI()
	defer p.leaveUI()
	return w.h.Key(event)
}

func (h *webHost) canOpenWebMenu(epoch uint64) bool {
	if h == nil || !h.live() || !h.session.canOpenMenu(epoch) ||
		!h.placement.interactive || h.w.webFocused != h || !h.ownsFocus(call(procWebGetFocus)) {
		return false
	}
	w := h.w
	return w.menu != 0 && w.p.menuWindow == nil && w.p.menuTray == nil &&
		!w.webMenuActive() && w.canOpenMenu() && call(procIsIconic, w.hwnd) == 0
}

func (w *window) handleWebMenuRequest(seq uintptr) uintptr {
	req := w.webMenuReq
	if req.seq == 0 || req.seq != seq {
		return 0
	}
	w.webMenuReq = webMenuRequest{}
	if !req.host.canOpenWebMenu(req.epoch) {
		return 0
	}
	return w.trackMenu(scKeyMenu, req.mnemonic)
}

func (h *webHost) webMenuAccelerator(args comObject, mnemonic uintptr) {
	args.call(webHandleKey, 1)
	if !h.live() || !h.session.isReady() {
		return
	}
	epoch := h.session.epoch
	// Menus run a modal loop and must start after the synchronous COM event.
	h.w.p.Post(func() {
		if !h.canOpenWebMenu(epoch) {
			return
		}
		w := h.w
		w.webMenuReqSeq++
		if w.webMenuReqSeq == 0 {
			w.webMenuReqSeq = 1
		}
		seq := w.webMenuReqSeq
		w.webMenuReq = webMenuRequest{
			seq:      seq,
			host:     h,
			epoch:    epoch,
			mnemonic: mnemonic,
		}
		if !postMessage(w.hwnd, wmAmbiWebMenu, seq, 0) {
			w.webMenuReq = webMenuRequest{}
		}
	})
}
