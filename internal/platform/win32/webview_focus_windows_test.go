//go:build windows

package win32

import (
	"runtime"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

type fakeWebAccel struct {
	vtable  uintptr
	vt      [9]uintptr
	kind    uint32
	vk      uint32
	lparam  uint32
	handled bool
	pinner  runtime.Pinner
}

func newFakeWebAccel() *fakeWebAccel {
	a := &fakeWebAccel{}
	a.vt[webGetKeyKind] = windows.NewCallback(func(this, out uintptr) uintptr {
		f := (*fakeWebAccel)(addrPointer(this))
		*(*uint32)(addrPointer(out)) = f.kind
		return 0
	})
	a.vt[webGetVirtualKey] = windows.NewCallback(func(this, out uintptr) uintptr {
		f := (*fakeWebAccel)(addrPointer(this))
		*(*uint32)(addrPointer(out)) = f.vk
		return 0
	})
	a.vt[webGetKeyLParam] = windows.NewCallback(func(this, out uintptr) uintptr {
		f := (*fakeWebAccel)(addrPointer(this))
		*(*uint32)(addrPointer(out)) = f.lparam
		return 0
	})
	a.vt[webHandleKey] = windows.NewCallback(func(this, v uintptr) uintptr {
		f := (*fakeWebAccel)(addrPointer(this))
		f.handled = v != 0
		return 0
	})
	a.pinner.Pin(&a.vt[0])
	a.pinner.Pin(a)
	a.vtable = uintptr(unsafe.Pointer(&a.vt[0]))
	return a
}

func (a *fakeWebAccel) close() { a.pinner.Unpin() }

func (a *fakeWebAccel) send(h *webHost, kind, vk, lparam uint32) bool {
	a.kind, a.vk, a.lparam, a.handled = kind, vk, lparam, false
	h.webAccelerator(h.events, comObject(uintptr(unsafe.Pointer(a))))
	return a.handled
}

type fakeWebController struct {
	vtable uintptr
	vt     [28]uintptr
	moves  int
	pinner runtime.Pinner
}

func newFakeWebController() *fakeWebController {
	c := &fakeWebController{}
	c.vt[webMoveFocus] = windows.NewCallback(func(this, reason uintptr) uintptr {
		f := (*fakeWebController)(addrPointer(this))
		f.moves++
		return 0
	})
	c.pinner.Pin(&c.vt[0])
	c.pinner.Pin(c)
	c.vtable = uintptr(unsafe.Pointer(&c.vt[0]))
	return c
}

func (c *fakeWebController) obj() comObject { return comObject(uintptr(unsafe.Pointer(c))) }
func (c *fakeWebController) close()         { c.pinner.Unpin() }

func TestWebMenuFocusBorrowState(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	rec := &webViewRecorder{}
	bridge := &fakeAccessKitBridge{publishes: true}
	w := &window{
		p:     p,
		h:     rec,
		dpi:   96,
		ready: true,
		ax:    &accessKitWindow{adapter: bridge},
	}
	const containerHWND = uintptr(0x1111)
	const childHWND = uintptr(0x2222)
	host := &webHost{
		w:         w,
		spec:      platform.HostSpec{ID: "web"},
		container: containerHWND,
		webAltTap: true,
	}
	w.webHosts = map[string]*webHost{"web": host}
	w.webFocused = host
	w.webKeys = map[uint32]webKey{
		'F':     {name: "f", handled: true},
		vkLMenu: {handled: true},
	}
	w.webTabUp = true

	// Borrowing OS focus to w.hwnd for a native menu loop must not turn on
	// framework IME or UIA focus while WebView holds logical focus.
	w.webMenuFocus = menuWebFocusBorrowed
	w.handle(wmSetFocus, 0, 0)
	if w.ime.focused || w.axFocused() {
		t.Fatalf("borrowed wmSetFocus enabled ime=%v ax=%v", w.ime.focused, w.axFocused())
	}
	if !w.focused {
		t.Fatal("borrowed wmSetFocus did not keep window focus=true")
	}

	// Returning to WebView via container HWND keeps menuWebFocusRestoring
	// until the WebView child itself or GotFocus completes the transition.
	w.webMenuFocus = menuWebFocusRestoring
	w.handle(wmKillFocus, containerHWND, 0)
	if w.webMenuFocus != menuWebFocusRestoring {
		t.Fatalf("wmKillFocus(container) left webMenuFocus=%v, want restoring", w.webMenuFocus)
	}
	w.handle(wmKillFocus, childHWND, 0)
	if w.webMenuFocus != menuWebFocusIdle {
		t.Fatalf("wmKillFocus(non-container) left webMenuFocus=%v, want idle", w.webMenuFocus)
	}

	// Host switches keep pending release pairings for late UP delivery.
	w.webMenuFocus = menuWebFocusRestoring
	host.clearWebFocus(0)
	if w.webMenuFocus != menuWebFocusIdle || w.webFocused != nil || host.webAltTap {
		t.Fatalf("clearWebFocus left state menuFocus=%v focused=%v altTap=%v",
			w.webMenuFocus, w.webFocused, host.webAltTap)
	}
	if len(w.webKeys) != 2 || !w.webTabUp {
		t.Fatalf("clearWebFocus discarded pending key pairings: keys=%v tabUp=%v", w.webKeys, w.webTabUp)
	}

	// Window deactivation cleans up Borrowed, webAltTap, webKeys, and webTabUp.
	w.webMenuFocus = menuWebFocusBorrowed
	w.webFocused = host
	host.webAltTap = true
	w.webActivation(false)
	if w.webMenuFocus != menuWebFocusIdle || host.webAltTap || w.webKeys != nil || w.webTabUp {
		t.Fatalf("webActivation(false) left state menuFocus=%v altTap=%v keys=%v tabUp=%v",
			w.webMenuFocus, host.webAltTap, w.webKeys, w.webTabUp)
	}

	// Normal wmSetFocus restores framework IME and UIA focus.
	w.webFocused = nil
	w.handle(wmSetFocus, 0, 0)
	if !w.ime.focused || !w.axFocused() {
		t.Fatalf("idle wmSetFocus did not enable ime=%v ax=%v", w.ime.focused, w.axFocused())
	}

	w.webMenuFocus = menuWebFocusBorrowed
	w.webKeys = map[uint32]webKey{'F': {name: "f", handled: true}, vkRMenu: {handled: true}}
	w.webTabUp = true
	w.closeWebHosts()
	if w.webMenuFocus != menuWebFocusIdle || w.webKeys != nil || w.webTabUp {
		t.Fatalf("closeWebHosts left state menuFocus=%v keys=%v tabUp=%v", w.webMenuFocus, w.webKeys, w.webTabUp)
	}
}

func TestWebMenuReentrantSysCommandGuard(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	w := &window{
		p:     p,
		ready: true,
		menu:  uintptr(0x1234),
	}

	p.menuWindow = w
	for _, cmd := range []uintptr{scKeyMenu, scMouseMenu} {
		if got := w.handle(wmSysCommand, cmd, 0); got != 0 {
			t.Fatalf("reentrant wmSysCommand(%#x) while menuWindow active = %d, want 0", cmd, got)
		}
	}
	p.menuWindow = nil

	p.menuTray = &tray{}
	for _, cmd := range []uintptr{scKeyMenu, scMouseMenu} {
		if got := w.handle(wmSysCommand, cmd, 'F'); got != 0 {
			t.Fatalf("reentrant wmSysCommand(%#x) while menuTray active = %d, want 0", cmd, got)
		}
	}
	p.menuTray = nil

	// Real non-zero HWND: menuHolds > 0 and Borrowed gap (with p.menuWindow == nil) still block re-entry.
	const wsMinimize = 0x20000000
	hwndNormal := call(procCreateWindowExW, 0, uintptr(unsafe.Pointer(utf16Ptr("STATIC"))), 0,
		wsOverlappedWindow, 0, 0, 120, 80, 0, 0, 0, 0)
	if hwndNormal == 0 {
		t.Fatal("CreateWindowExW(normal) failed")
	}
	defer call(procDestroyWindow, hwndNormal)
	w.hwnd = hwndNormal
	w.menuHolds = 1
	for _, args := range [][2]uintptr{{scKeyMenu, 0}, {scKeyMenu, 'F'}, {scKeyMenu, ' '}, {scMouseMenu, 0}} {
		if got := w.handle(wmSysCommand, args[0], args[1]); got != 0 {
			t.Fatalf("menuHolds gap wmSysCommand(%#x, %#x) = %d, want 0", args[0], args[1], got)
		}
	}
	w.showSystemMenu(0, 0)
	if w.menuHolds != 1 || p.menuWindow != nil {
		t.Fatalf("menuHolds gap mutated state: holds=%d menuWindow=%v", w.menuHolds, p.menuWindow)
	}
	w.menuHolds = 0
	w.webMenuFocus = menuWebFocusBorrowed
	for _, args := range [][2]uintptr{{scKeyMenu, 0}, {scKeyMenu, 'F'}, {scMouseMenu, 0}} {
		if got := w.handle(wmSysCommand, args[0], args[1]); got != 0 {
			t.Fatalf("borrowed gap wmSysCommand(%#x, %#x) = %d, want 0", args[0], args[1], got)
		}
	}
	w.showSystemMenu(0, 0)
	w.webMenuFocus = menuWebFocusIdle

	// Minimized HWND: blocks menu-bar commands and showSystemMenu without entering tracking.
	hwndMin := call(procCreateWindowExW, 0, uintptr(unsafe.Pointer(utf16Ptr("STATIC"))), 0,
		wsOverlappedWindow|wsMinimize, 0, 0, 120, 80, 0, 0, 0, 0)
	if hwndMin == 0 || call(procIsIconic, hwndMin) == 0 {
		if hwndMin != 0 {
			call(procDestroyWindow, hwndMin)
		}
		t.Fatalf("CreateWindowExW(minimized) failed or not iconic: hwnd=%#x", hwndMin)
	}
	defer call(procDestroyWindow, hwndMin)
	w.hwnd = hwndMin
	for _, args := range [][2]uintptr{{scKeyMenu, 0}, {scKeyMenu, 'F'}, {scMouseMenu, 0}} {
		if got := w.handle(wmSysCommand, args[0], args[1]); got != 0 {
			t.Fatalf("minimized menu bar wmSysCommand(%#x, %#x) = %d, want 0", args[0], args[1], got)
		}
	}
	w.showSystemMenu(0, 0)
	if w.menuHolds != 0 || p.menuWindow != nil {
		t.Fatalf("minimized menu bar call entered tracking: holds=%d menuWindow=%v", w.menuHolds, p.menuWindow)
	}
}

func TestWebMenuTrackingGatesAndSettlement(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	recA := &webViewRecorder{}
	recB := &webViewRecorder{}
	wA := &window{p: p, h: recA, dpi: 96, ready: true, menu: 1}
	wB := &window{p: p, h: recB, dpi: 96, ready: true, menu: 1}
	host1 := &webHost{
		w:         wA,
		spec:      platform.HostSpec{ID: "h1", Kind: platform.HostWebView},
		applied:   platform.HostSpec{ID: "h1", Kind: platform.HostWebView, Focus: true},
		placement: webPlacement{visible: true, interactive: true},
		session:   webSession{phase: webPhaseReady, epoch: 1},
		container: 0x1001,
	}
	host2 := &webHost{
		w:              wA,
		spec:           platform.HostSpec{ID: "h2", Kind: platform.HostWebView},
		applied:        platform.HostSpec{ID: "h2", Kind: platform.HostWebView, Focus: true},
		placement:      webPlacement{visible: true, interactive: true},
		session:        webSession{phase: webPhaseReady, epoch: 1},
		focusRequested: true,
		container:      0x1002,
	}
	wA.webHosts = map[string]*webHost{"h1": host1, "h2": host2}
	wA.webFocused = host1

	// [P1-1] Menu active gate spans menuWindow, menuHolds, and Borrowed.
	p.menuWindow = wA
	if !wA.webMenuActive() {
		t.Fatal("webMenuActive() = false while p.menuWindow == wA")
	}
	// Late GotFocus on host2 during active menu must not switch w.webFocused or emit FocusIn,
	// and must re-arm focusRequested when host2 wants programmatic focus.
	host2.gotWebFocus()
	p.runPosted()
	if wA.webFocused != host1 || host2.focusRequested || recA.saw(platform.WebViewEventFocusIn, nil) {
		t.Fatalf("gotWebFocus leaked during menu: focused=%v h2Req=%v events=%+v",
			wA.webFocused, host2.focusRequested, recA.events)
	}
	// syncWebFocus blocks forward focus when webMenuActive() is true.
	host2.syncWebFocus()
	if host2.focusRequested {
		t.Fatal("syncWebFocus set focusRequested while webMenuActive")
	}
	// lostWebFocus ignores temporary menu borrow without queueing Post.
	host1.lostWebFocus()
	p.runPosted()
	if wA.webFocused != host1 {
		t.Fatalf("lostWebFocus cleared w.webFocused during active menu")
	}
	p.menuWindow = nil

	// [P1-1] syncWebFocus still clears focus when applied.Focus turns false during menuHolds.
	wA.menuHolds = 1
	host1.focusRequested = true
	host1.applied.Focus = false
	host1.syncWebFocus()
	p.runPosted()
	if wA.webFocused != nil || host1.focusRequested || !recA.saw(platform.WebViewEventFocusOut, nil) {
		t.Fatalf("syncWebFocus failed to blur during menuHolds: focused=%v req=%v events=%+v",
			wA.webFocused, host1.focusRequested, recA.events)
	}
	wA.menuHolds = 0

	// [P1-2] SyncHosts recognizes Focus true -> false on a borrowed host even when focusRequested == false.
	recA.events = nil
	wA.webFocused = host1
	wA.webMenuFocus = menuWebFocusBorrowed
	host1.spec.Focus = true
	host1.applied.Focus = true
	host1.focusRequested = false
	wA.SyncHosts([]platform.HostSpec{
		{ID: "h1", Kind: platform.HostWebView, Focus: false},
		{ID: "h2", Kind: platform.HostWebView, Focus: false},
	})
	p.runPosted()
	if wA.webFocused != nil || !recA.saw(platform.WebViewEventFocusOut, nil) {
		t.Fatalf("SyncHosts Focus true->false did not clear borrowed host: focused=%v events=%+v",
			wA.webFocused, recA.events)
	}

	// [P1-2] wmCommand adds a temporary hold so pumping wmAmbiMenuDone inside onSelect does not settle early.
	var holdsInSelect int
	var stateInSelect webMenuFocusState
	wA.webMenuFocus = menuWebFocusBorrowed
	wA.menuHolds = 1
	wA.menuDef = newMenuDefinition([]platform.Menu{{Title: "F", Items: []platform.MenuItem{{ID: "act", Title: "Act"}}}}, func(id string) {
		wA.handle(wmAmbiMenuDone, 0, 0) // simulate pumped wmAmbiMenuDone inside onSelect
		holdsInSelect = wA.menuHolds
		stateInSelect = wA.webMenuFocus
	})
	wA.handle(wmCommand, 1, 0)
	if holdsInSelect != 1 || stateInSelect != menuWebFocusBorrowed {
		t.Fatalf("wmAmbiMenuDone settled inside wmCommand callback: holds=%d state=%v", holdsInSelect, stateInSelect)
	}
	if wA.menuHolds != 0 || wA.webMenuFocus != menuWebFocusIdle {
		t.Fatalf("wmCommand return did not finish hold/borrow: holds=%d state=%v", wA.menuHolds, wA.webMenuFocus)
	}

	// [P1-3] Cross-window settlement clears wA Borrowed when p.menuWindow belongs to wB, preserving logical host.
	wA.webFocused = host1
	wA.webMenuFocus = menuWebFocusBorrowed
	wA.menuHolds = 1
	p.menuWindow = wB
	wA.handle(wmAmbiMenuDone, 0, 0)
	if wA.menuHolds != 0 || wA.webMenuFocus != menuWebFocusIdle || wA.webFocused != host1 {
		t.Fatalf("cross-window wmAmbiMenuDone failed: holds=%d state=%v focused=%v",
			wA.menuHolds, wA.webMenuFocus, wA.webFocused)
	}
	p.menuWindow = nil

	// [P2] trackMenu when window cannot track skips native modal call and drops its hold cleanly.
	wA.trackMenu(scKeyMenu, 'F')
	if wA.menuHolds != 0 || p.menuWindow != nil {
		t.Fatalf("skipped trackMenu leaked menuHolds=%d menuWindow=%v", wA.menuHolds, p.menuWindow)
	}

	// [P1-3] Late LostFocus while B is foreground does not queue clearWebFocus onto A,
	// and webActivation(true) Post re-reads current w.webFocused rather than using a stale capture.
	fg := call(procWebGetForeground)
	wA.hwnd = fg ^ 1 // B is foreground
	wA.webFocused = host1
	wA.webMenuFocus = menuWebFocusIdle
	wA.menuHolds = 0
	p.menuWindow = nil
	p.queue = nil
	host1.lostWebFocus()
	if len(p.queue) != 0 {
		t.Fatalf("late LostFocus while B is foreground queued %d tasks, want 0", len(p.queue))
	}
	ctrl1 := newFakeWebController()
	defer ctrl1.close()
	ctrl2 := newFakeWebController()
	defer ctrl2.close()
	host1.controller, host1.applied.Focus = ctrl1.obj(), false
	host2.controller, host2.applied.Focus = ctrl2.obj(), false
	host1.placement = webPlacement{visible: true, interactive: true}
	host2.placement = webPlacement{visible: true, interactive: true}
	wA.hwnd = fg
	wA.focused = false
	wA.webActivation(true) // queued while wA.webFocused == host1
	wA.webFocused = host2  // switched before restore closure runs
	p.runPosted()
	if ctrl1.moves != 0 || ctrl2.moves != 1 || wA.webFocused != host2 || !wA.focused {
		t.Fatalf("webActivation(true) used stale capture: moves=(%d,%d) focusedHost=%v wFocused=%v",
			ctrl1.moves, ctrl2.moves, wA.webFocused, wA.focused)
	}
	ctrl2.moves = 0
	wA.focused = false
	wA.webActivation(true) // queued while wA.webFocused == host2
	wA.webFocused = nil
	p.runPosted()
	if ctrl2.moves != 0 || wA.webFocused != nil {
		t.Fatalf("webActivation(true) revived cleared host: ctrl2Moves=%d focused=%v", ctrl2.moves, wA.webFocused)
	}
	host1.controller, host2.controller = 0, 0
}

func TestWebMenuLateKeyReleasePairing(t *testing.T) {
	if got := normalizedWebAltVK(vkMenu, 0); got != vkLMenu {
		t.Fatalf("normalizedWebAltVK(vkMenu, 0) = %#x, want vkLMenu", got)
	}
	if got := normalizedWebAltVK(vkMenu, kfExtended); got != vkRMenu {
		t.Fatalf("normalizedWebAltVK(vkMenu, ext) = %#x, want vkRMenu", got)
	}
	if got := normalizedWebAltVK('F', 0); got != 0 {
		t.Fatalf("normalizedWebAltVK('F', 0) = %#x, want 0", got)
	}

	p := &plat{windows: make(map[uintptr]*window)}
	rec := &recorder{}
	w := &window{
		p:       p,
		h:       rec,
		dpi:     96,
		ready:   true,
		menu:    1,
		pressed: make(map[uint32]string),
	}
	host := &webHost{
		w:         w,
		spec:      platform.HostSpec{ID: "web"},
		placement: webPlacement{visible: true, interactive: true},
		session:   webSession{phase: webPhaseReady, epoch: 1},
		events:    &webEventGroup{},
	}
	w.webHosts = map[string]*webHost{"web": host}
	w.webFocused = host

	accel := newFakeWebAccel()
	defer accel.close()

	// 1. Left Alt+F in WebView2, borrow+finish keeps webKeys, late 'F' UP and left Alt UP arrive at parent HWND.
	if handled := accel.send(host, 2, vkMenu, 0); handled { // WM_SYSKEYDOWN LMenu
		t.Fatal("bare Alt down handled unexpectedly")
	}
	if handled := accel.send(host, 2, 'F', 1<<29); !handled { // WM_SYSKEYDOWN 'F' with KF_ALTDOWN
		t.Fatal("Alt+F down was not handled")
	}
	if len(rec.keys) != 1 || !rec.keys[0].Down || rec.keys[0].Key != "f" {
		t.Fatalf("Alt+F down key events = %+v, want single f press", rec.keys)
	}
	rec.keys = nil
	w.borrowWebFocusForMenu()
	w.finishWebMenuFocus()
	if w.webKeys['F'].name != "f" || !w.webKeys[vkLMenu].handled {
		t.Fatalf("menu exit cleared webKeys prematurely: %+v", w.webKeys)
	}
	w.key(wmKeyUp, 'F', 0)
	if len(rec.keys) != 1 || rec.keys[0].Down || rec.keys[0].Key != "f" {
		t.Fatalf("late F UP on parent HWND = %+v, want single f release", rec.keys)
	}
	rec.keys = nil
	w.altTap = true
	w.key(wmSysKeyUp, vkMenu, 0)
	if w.altTap || len(rec.keys) != 0 || w.webKeys[vkLMenu].handled {
		t.Fatalf("late left Alt UP on parent HWND leaked or stayed armed: altTap=%v keys=%+v webKeys=%+v",
			w.altTap, rec.keys, w.webKeys)
	}

	// 2. Right Alt (with AltGr cleared first) consumed UP on parent HWND.
	w.setWebKey(vkRMenu, webKey{handled: true})
	w.altGr = true
	w.key(wmSysKeyUp, vkMenu, kfExtended)
	if w.altGr || len(rec.keys) != 0 || len(w.webKeys) != 0 {
		t.Fatalf("late right Alt UP failed AltGr/consume: altGr=%v keys=%+v webKeys=%+v",
			w.altGr, rec.keys, w.webKeys)
	}

	// 3. Ctrl+F10 consumed UP via WebView2 does not retrigger plain F10 menu accelerator.
	w.setWebKey(vkF10, webKey{name: "f10", handled: true})
	w.setWebKey(vkLMenu, webKey{handled: true})
	if !accel.send(host, 1, vkF10, 0) {
		t.Fatal("late Ctrl+F10 UP in webAccelerator was not handled")
	}
	if !accel.send(host, 3, vkMenu, 0) {
		t.Fatal("late left Alt UP in webAccelerator was not handled")
	}
	if len(rec.keys) != 1 || rec.keys[0].Key != "f10" || rec.keys[0].Down {
		t.Fatalf("late F10 release key events = %+v", rec.keys)
	}

	// 4. Non-repeat DOWN retires stale pairings in both webAccelerator and window.key.
	rec.keys = nil
	w.setWebKey('F', webKey{name: "f", handled: true})
	w.setWebKey(vkF10, webKey{name: "f10", handled: true})
	w.webTabUp = true
	// Plain 'F' down (non-repeat) in webAccelerator clears stale 'F' so UP does not leak "f".
	accel.send(host, 0, 'F', 0)
	accel.send(host, 1, 'F', 0)
	if slices.ContainsFunc(rec.keys, func(e platform.KeyEvent) bool { return e.Key == "f" }) {
		t.Fatalf("plain F leaked after stale DOWN cleanup: %+v", rec.keys)
	}
	// Non-repeat plain F10 down clears stale vkF10 and arms sentinel; repeat keeps it; UP consumes and posts menu.
	p.queue = nil
	accel.send(host, 0, vkF10, 0)
	if k, ok := w.webKeys[vkF10]; !ok || k.name != "" || !k.handled {
		t.Fatalf("non-repeat plain F10 DOWN = (%+v, %v), want empty-name handled sentinel", k, ok)
	}
	if !accel.send(host, 0, vkF10, kfRepeat) || len(p.queue) != 0 {
		t.Fatalf("repeat F10 DOWN should eat without posting menu: queue=%d", len(p.queue))
	}
	if !accel.send(host, 1, vkF10, 0) || len(p.queue) != 1 {
		t.Fatalf("paired F10 UP failed to post menu: queue=%d", len(p.queue))
	}
	if _, ok := w.webKeys[vkF10]; ok {
		t.Fatalf("paired F10 UP left vkF10 sentinel: %+v", w.webKeys)
	}
	p.queue = nil
	// Repeat Tab eats; non-repeat plain Tab retires webTabUp.
	if !accel.send(host, 0, vkTab, kfRepeat) || !w.webTabUp {
		t.Fatal("repeat Tab DOWN should keep eating while webTabUp is armed")
	}
	if accel.send(host, 0, vkTab, 0) || w.webTabUp {
		t.Fatalf("non-repeat plain Tab DOWN should retire webTabUp without eating: webTabUp=%v", w.webTabUp)
	}
	// Parent HWND: non-repeat Tab DOWN retires webTabUp and dispatches normally.
	w.webTabUp = true
	if w.consumeWebTab(vkTab, true, true) != true || !w.webTabUp {
		t.Fatal("parent repeat Tab DOWN did not eat")
	}
	w.key(wmKeyDown, vkTab, 0)
	if w.webTabUp || !slices.ContainsFunc(rec.keys, func(e platform.KeyEvent) bool { return e.Down && e.Key == "tab" }) {
		t.Fatalf("parent non-repeat Tab DOWN failed to retire pairing: webTabUp=%v keys=%+v", w.webTabUp, rec.keys)
	}

	// 5. Orphan plain F10 UP in WebView2 must not open menu; parent HWND repeat DOWN keeps webKeys.
	p.queue = nil
	if accel.send(host, 1, vkF10, 0) || len(p.queue) != 0 {
		t.Fatalf("orphan F10 UP unexpectedly triggered menu: queue=%d", len(p.queue))
	}
	rec.keys = nil
	w.setWebKey('F', webKey{name: "f", handled: true})
	w.key(wmKeyDown, 'F', kfRepeat)
	if k := w.webKeys['F']; k.name != "f" || !k.handled {
		t.Fatalf("parent repeat F DOWN cleared webKeys prematurely: %+v", w.webKeys)
	}
	rec.keys = nil
	w.key(wmKeyUp, 'F', 0)
	if len(rec.keys) != 1 || rec.keys[0].Down || rec.keys[0].Key != "f" {
		t.Fatalf("F UP after parent repeat DOWN = %+v, want single f release", rec.keys)
	}
	w.setWebKey('F', webKey{name: "f", handled: true})
	w.key(wmKeyDown, 'F', 0) // non-repeat DOWN clears stale pairing
	if _, ok := w.webKeys['F']; ok {
		t.Fatalf("parent non-repeat F DOWN kept stale pairing: %+v", w.webKeys)
	}
}

func TestWebKeyReleaseClearsPressedAndModifierState(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	rec := &recorder{}
	w := &window{
		p:       p,
		h:       rec,
		dpi:     96,
		ready:   true,
		pressed: make(map[uint32]string),
	}
	const sc = 0x21 // scan code for 'F'
	lparam := uintptr(sc) << 16
	w.pressed[sc] = "f"
	w.setWebKey('F', webKey{name: "f", handled: true})
	w.altTap = true
	w.ctrlPending = true

	if got := w.key(wmKeyUp, 'F', lparam); got != 0 {
		t.Fatalf("w.key(wmKeyUp, 'F') = %d, want 0", got)
	}
	if len(rec.keys) != 1 || rec.keys[0].Down || rec.keys[0].Key != "f" {
		t.Fatalf("released keys = %+v, want single f release", rec.keys)
	}
	if len(w.pressed) != 0 || w.altTap || w.ctrlPending {
		t.Fatalf("early webKey release left stale state: pressed=%+v altTap=%v ctrlPending=%v",
			w.pressed, w.altTap, w.ctrlPending)
	}

	// Clearing w.pressed ensures a subsequent Alt tap is not poisoned by an orphaned scan code.
	rec.keys = nil
	w.key(wmSysKeyDown, vkMenu, 0)
	w.key(wmSysKeyUp, vkMenu, 0)
	if !slices.ContainsFunc(rec.keys, func(e platform.KeyEvent) bool { return e.Down && e.Key == "alt" }) {
		t.Fatalf("subsequent Alt tap failed after webKey release: keys=%+v pressed=%+v", rec.keys, w.pressed)
	}
}

func TestWebFocusOutSurvivesTerminatedReloadAndDropsIfRefocused(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	rec := &webViewRecorder{}
	w := &window{
		p:     p,
		h:     rec,
		dpi:   96,
		ready: true,
	}
	host := &webHost{
		w:       w,
		spec:    platform.HostSpec{ID: "web"},
		session: webSession{phase: webPhaseReady, epoch: 1},
	}
	w.webHosts = map[string]*webHost{"web": host}
	w.webFocused = host
	w.webMenuFocus = menuWebFocusBorrowed

	// 1. Focus loss queued during termination/menu borrow must survive a same-turn
	// Reload advancing epoch so UI focus does not stay stuck on the WebView.
	host.clearWebFocus(0)
	if w.webFocused != nil {
		t.Fatalf("clearWebFocus left w.webFocused=%v", w.webFocused)
	}
	host.session.bumpEpoch() // simulates same-turn Terminated -> Reload
	p.runPosted()
	if !rec.saw(platform.WebViewEventFocusOut, func(ev platform.WebViewEvent) bool { return ev.Delta == 0 }) {
		t.Fatalf("FocusOut was dropped after epoch bump: %s", rec.dump())
	}

	// 2. If the same host regains focus before the queued FocusOut runs, drop the stale FocusOut.
	rec.events = nil
	w.webFocused = host
	host.clearWebFocus(1)
	w.webFocused = host // refocused before delivery
	p.runPosted()
	if rec.saw(platform.WebViewEventFocusOut, nil) {
		t.Fatalf("stale FocusOut delivered after refocus: %s", rec.dump())
	}

	// 3. If the host is replaced under the same ID before delivery, old host's FocusOut is ignored.
	rec.events = nil
	w.webFocused = host
	host.clearWebFocus(0)
	w.webHosts["web"] = &webHost{w: w, spec: platform.HostSpec{ID: "web"}}
	p.runPosted()
	if rec.saw(platform.WebViewEventFocusOut, nil) {
		t.Fatalf("replaced host delivered stale FocusOut: %s", rec.dump())
	}
}

func TestWebMenuAcceleratorBlockedAcrossTerminationAndStaleDispatch(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	rec := &webViewRecorder{}
	w := &window{
		p:     p,
		h:     rec,
		dpi:   96,
		ready: true,
		menu:  1,
	}
	host := &webHost{
		w:         w,
		spec:      platform.HostSpec{ID: "web"},
		placement: webPlacement{visible: true, interactive: true},
		session:   webSession{phase: webPhaseReady, epoch: 2},
	}
	w.webHosts = map[string]*webHost{"web": host}
	w.webFocused = host

	accel := newFakeWebAccel()
	defer accel.close()

	// 1. Terminated host must not enqueue a menu accelerator callback at all.
	host.session.phase = webPhaseTerminated
	p.queue = nil
	host.webMenuAccelerator(comObject(uintptr(unsafe.Pointer(accel))), 'F')
	if len(p.queue) != 0 || w.webMenuReq.seq != 0 {
		t.Fatalf("terminated host queued menu accelerator: queue=%d req=%+v", len(p.queue), w.webMenuReq)
	}

	// 2. Queued accelerator callback before markTerminated cleanup must be rejected
	// once markTerminated advances epoch and enters Terminated.
	host.session.phase = webPhaseReady
	p.queue = nil
	host.webMenuAccelerator(comObject(uintptr(unsafe.Pointer(accel))), 'F')
	if len(p.queue) != 1 {
		t.Fatalf("expected 1 queued menu accelerator callback, got %d", len(p.queue))
	}
	host.markTerminated(false)
	// Run only the queued menu accelerator callback (before markTerminated's cleanup runs).
	first := p.queue[0]
	p.queue = p.queue[1:]
	first()
	if w.webMenuReq.seq != 0 || w.menuHolds != 0 || p.menuWindow != nil {
		t.Fatalf("stale accelerator crossed termination boundary: req=%+v holds=%d menuWindow=%v",
			w.webMenuReq, w.menuHolds, p.menuWindow)
	}

	// 3. Posted wmAmbiWebMenu request is invalidated by markTerminated, epoch bump,
	// focus loss, or mismatched sequence before trackMenu runs.
	host.session = webSession{phase: webPhaseReady, epoch: 10}
	w.webMenuReq = webMenuRequest{
		seq:      7,
		host:     host,
		epoch:    host.session.epoch,
		mnemonic: 'F',
	}
	// Mismatched sequence does not consume or open.
	w.handle(wmAmbiWebMenu, 6, 0)
	if w.webMenuReq.seq != 7 || w.menuHolds != 0 {
		t.Fatalf("mismatched wmAmbiWebMenu mutated state: req=%+v holds=%d", w.webMenuReq, w.menuHolds)
	}
	// markTerminated clears pending webMenuReq immediately.
	host.markTerminated(false)
	if w.webMenuReq.seq != 0 {
		t.Fatalf("markTerminated did not clear pending webMenuReq: %+v", w.webMenuReq)
	}
	w.handle(wmAmbiWebMenu, 7, 0)
	if w.menuHolds != 0 || p.menuWindow != nil {
		t.Fatalf("terminated wmAmbiWebMenu opened menu: holds=%d menuWindow=%v", w.menuHolds, p.menuWindow)
	}
	// Stale epoch on matching seq consumes the slot without opening menu.
	host.session.phase = webPhaseReady
	w.webMenuReq = webMenuRequest{
		seq:      8,
		host:     host,
		epoch:    host.session.epoch - 1,
		mnemonic: 'F',
	}
	w.handle(wmAmbiWebMenu, 8, 0)
	if w.webMenuReq.seq != 0 || w.menuHolds != 0 || p.menuWindow != nil {
		t.Fatalf("stale-generation wmAmbiWebMenu opened or leaked req: req=%+v holds=%d", w.webMenuReq, w.menuHolds)
	}
}
