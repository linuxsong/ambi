//go:build windows

package win32

import (
	"log"
	"os"
	"slices"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
)

// accessKitBridge abstracts *accesskit.WindowsAdapter for unit testing
// flush timing (uiBusy == 0) and synchronous teardown in window.retire.
type accessKitBridge interface {
	Publishes() bool
	Pending() bool
	SetRoot(*platform.AXNode)
	Invalidate() bool
	SetScale(float64)
	SetFocused(bool)
	Announce(message string, assertive bool)
	ClearAnnouncements()
	Update()
	HandleWMGetObject(wParam, lParam uintptr) (uintptr, bool)
	Close()
}

var (
	_ platform.Announcer = (*window)(nil)
	_ accessKitBridge    = (*accesskit.WindowsAdapter)(nil)
)

var uiaClientsListening = defaultUiaClientsListening

func defaultUiaClientsListening() bool {
	if procUiaClientsAreListening.Find() != nil {
		return false
	}
	return call(procUiaClientsAreListening) != 0
}

type accessKitWindow struct {
	adapter      accessKitBridge
	root         *platform.AXNode
	rootChanged  bool
	rootSeq      uint64
	focusChanged bool
	inMenuLoop   bool
	updateNeeded bool
	activated    bool
}

var (
	accessKitUnavailableOnce  sync.Once
	accessKitDisabledByBundle = accesskit.DisabledByBundle
	loadAccessKitLibrary      = accesskit.Load
)

func accessibilityDisabled() bool {
	return os.Getenv("AMBI_A11Y") == "0" || os.Getenv("AMBI_ACCESSKIT") == "0"
}

func logAccessKitUnavailable(err error) {
	accessKitUnavailableOnce.Do(func() {
		log.Printf("win32: AccessKit unavailable: %v", err)
	})
}

func loadWindowAccessKit() *accesskit.Library {
	return loadWindowAccessKitForRequest(os.Getenv("AMBI_ACCESSKIT") == "1")
}

func loadWindowAccessKitForRequest(explicitAccessKit bool) *accesskit.Library {
	if accessibilityDisabled() {
		return nil
	}
	if accessKitDisabledByBundle() {
		if explicitAccessKit {
			logAccessKitUnavailable(accesskit.ErrDisabled)
		}
		return nil
	}
	lib, err := loadAccessKitLibrary()
	if err != nil {
		logAccessKitUnavailable(err)
		return nil
	}
	return lib
}

func (w *window) initAccessibility() {
	if w.closed || w.hwnd == 0 {
		return
	}
	accessKit := os.Getenv("AMBI_ACCESSKIT")
	switch selectWin32A11yBackend(os.Getenv("AMBI_A11Y"), accessKit, os.Getenv("AMBI_WIN32_UIA")) {
	case win32A11yDisabled:
		return
	case win32A11yNativeUIA:
		w.ax = &accessKitWindow{adapter: newUIABridge(w)}
		return
	case win32A11yAccessKit:
		lib := loadWindowAccessKitForRequest(accessKit == "1")
		if lib == nil {
			return
		}
		w.ax = &accessKitWindow{}
		w.ax.adapter = lib.NewWindowsAdapter(
			w.hwnd,
			w.axFocused(),
			float64(w.scale()),
			accesskit.WindowsAdapterOptions{RefuseNonClientSupport: w.overlay()},
			w.h,
			w.p.Post,
			w.activateAccessibility,
		)
	}
}

// PublishesAccessibility implements platform.Window.
// It remains false until a UIA/MSAA client sends WM_GETOBJECT and activates
// the window's AccessKit adapter, keeping non-AT frames zero-overhead.
func (w *window) PublishesAccessibility() bool {
	return !w.closed && w.ax != nil && w.ax.adapter.Publishes()
}

// SetAccessibility implements platform.Window.
// The tree root is staged and flushed asynchronously at a top-level UI safe
// point (wmAmbiAX when uiBusy == 0) so UIA event raising never reenters a
// running Handler, Frame, or Post callback.
func (w *window) SetAccessibility(root *platform.AXNode) {
	if w.closed || w.ax == nil {
		return
	}
	nextSeq := w.ax.rootSeq + 1
	if uia, ok := w.ax.adapter.(*uiaBridge); ok && uia.stagedSeq >= nextSeq {
		nextSeq = uia.stagedSeq + 1
	}
	w.ax.root, w.ax.rootChanged, w.ax.rootSeq = root, true, nextSeq
	w.scheduleAccessibilityFlush()
}

// Announce implements platform.Announcer, gating on UIA client listeners and
// queueing through the active bridge flushed at the uiBusy == 0 safe point.
func (w *window) Announce(message string, assertive bool) platform.AnnounceResult {
	if message == "" || w.closed || w.hidden || !uiaClientsListening() {
		return platform.AnnounceNoListener
	}
	if w.ax == nil {
		return platform.AnnounceUnsupported
	}
	if !w.ax.adapter.Publishes() {
		return platform.AnnounceNoListener
	}
	w.ax.adapter.Announce(message, assertive)
	w.scheduleAccessibilityFlush()
	return platform.AnnounceDelivered
}

func (w *window) axFocused() bool {
	return !w.closed && w.ime.focused && !w.inSizeMove && !(w.ax != nil && w.ax.inMenuLoop)
}

func (w *window) syncAccessibilityFocus() {
	if w.closed || w.ax == nil {
		return
	}
	w.ax.focusChanged = true
	w.scheduleAccessibilityFlush()
}

func (w *window) setAccessibilityMenuLoop(active bool) {
	if w.closed || w.ax == nil || w.ax.inMenuLoop == active {
		return
	}
	w.ax.inMenuLoop = active
	w.syncAccessibilityFocus()
}

func (w *window) accessibilityScaleChanged() {
	if w.closed || w.ax == nil {
		return
	}
	if uia, ok := w.ax.adapter.(*uiaBridge); ok {
		uia.SetScale(float64(w.scale()))
	}
	w.scheduleAccessibilityFlush()
}

func (w *window) syncAccessibilityWindowState() {
	if w == nil || w.closed || w.panel != nil || w.ax == nil {
		return
	}
	b, ok := w.ax.adapter.(*uiaBridge)
	if !ok || b.state != uiaBridgeActive {
		return
	}
	vis, inter := w.currentWindowUIAStates()
	if b.winState.markDirtyIfChanged(vis, inter) {
		w.scheduleAccessibilityFlush()
	}
}

func (p *plat) syncAccessibilityWindowStates() {
	if p == nil {
		return
	}
	for _, w := range p.order {
		w.syncAccessibilityWindowState()
	}
}

func (p *plat) refreshAccessibilityLandmarks() {
	if p == nil {
		return
	}
	var resolved bool
	var landmarks uiaLandmarkStrings
	for _, w := range p.order {
		if w == nil || w.closed || w.ax == nil {
			continue
		}
		b, ok := w.ax.adapter.(*uiaBridge)
		if !ok {
			continue
		}
		if !resolved {
			landmarks = resolveCurrentUIALandmarks()
			resolved = true
		}
		b.refreshLandmarks(landmarks)
	}
}

func (p *plat) atUISafePoint() bool {
	return p != nil && p.uiBusy == 0 && !p.shuttingDown && !p.dead
}

func (p *plat) canFlushAccessibility() bool {
	return p.atUISafePoint() && !p.axFlushing
}

func (p *plat) canScheduleAccessibilityFlush() bool {
	return p.canFlushAccessibility() && !p.axFlushPosted && !p.uia.retry.armed && (p.helper != 0 || p.postAX != nil)
}

// canFlushAccessibility reports whether w is at a top-level UI safe point
// outside Frame. It deliberately omits !w.p.axFlushing so both per-window
// flushes inside plat.flushAccessibility and activateOnWMGetObject Step 6
// can share it.
func (w *window) canFlushAccessibility() bool {
	return w.atUISafePointOutsideFrame()
}

func (w *window) canQueryHandlerInUIA() bool {
	return w.canFlushAccessibility() && !w.p.axFlushing && w.h != nil
}

func (w *window) scheduleAccessibilityFlush() {
	if w.closed || w.ax == nil {
		return
	}
	if uia, ok := w.ax.adapter.(*uiaBridge); ok && !uia.Publishes() {
		return
	}
	w.ax.updateNeeded = true
	if !w.inFrame {
		w.p.scheduleAccessibilityFlush()
	}
}

func (p *plat) scheduleAccessibilityFlush() {
	if !p.canScheduleAccessibilityFlush() {
		return
	}
	if p.postAX != nil {
		p.axFlushPosted = p.postAX()
		return
	}
	p.axFlushPosted = postMessage(p.helper, wmAmbiAX, 0, 0)
}

func (w *window) needsAccessibilityFlush() bool {
	return !w.closed && !w.inFrame && w.ax != nil && (w.ax.updateNeeded || w.ax.adapter.Pending())
}

func (p *plat) hasPendingWindowFlush() bool {
	for _, w := range p.order {
		if w.needsAccessibilityFlush() {
			return true
		}
	}
	return false
}

func (p *plat) hasPendingDisconnectFlush() bool {
	return p.uia.disconnectQueue.len() > 0 && !p.uia.disconnecting && !p.anyWindowInFrame()
}

func (p *plat) maybeScheduleAccessibilityFlush() {
	if !p.canScheduleAccessibilityFlush() {
		return
	}
	if p.hasPendingDisconnectFlush() || p.hasPendingWindowFlush() {
		p.scheduleAccessibilityFlush()
	}
}

func (p *plat) flushAccessibility() {
	if !p.canFlushAccessibility() {
		return
	}
	hasWindowWork := p.hasPendingWindowFlush()
	if !hasWindowWork && !p.hasPendingDisconnectFlush() {
		if p.uia.retry.armed {
			p.finishUIARetry(false, false)
		}
		return
	}
	p.axFlushing = true
	defer func() {
		p.axFlushing = false
		p.maybeScheduleAccessibilityFlush()
	}()
	var eventsBlocked bool
	if hasWindowWork {
		for _, w := range slices.Clone(p.order) {
			if !w.needsAccessibilityFlush() {
				continue
			}
			if w.flushAccessibility() {
				eventsBlocked = true
			}
			if !p.atUISafePoint() {
				break
			}
		}
	}
	disconnectBlocked := p.drainUIADisconnectQueue()
	p.finishUIARetry(eventsBlocked, disconnectBlocked)
}

func (w *window) syncAccessKitStagedState() {
	kit := w.ax
	if kit == nil {
		return
	}
	if kit.rootChanged {
		if uia, ok := kit.adapter.(*uiaBridge); ok {
			uia.setRootWithSeq(kit.root, kit.rootSeq)
		} else {
			kit.adapter.SetRoot(kit.root)
		}
		kit.root, kit.rootChanged = nil, false
	}
	kit.adapter.SetScale(float64(w.scale()))
	if kit.focusChanged {
		kit.focusChanged = false
		kit.adapter.SetFocused(w.axFocused())
	}
}

func (w *window) clearAccessibilityAnnouncements() {
	if w.ax != nil {
		w.ax.adapter.ClearAnnouncements()
	}
}

func (w *window) flushAccessibility() bool {
	if !w.canFlushAccessibility() || w.ax == nil {
		return false
	}
	kit := w.ax
	if w.hidden {
		kit.adapter.ClearAnnouncements()
	}
	kit.updateNeeded = false
	w.syncAccessKitStagedState()
	kit.adapter.Update()
	var eventsBlocked bool
	if uia, ok := kit.adapter.(*uiaBridge); ok && !w.closed && w.ax == kit {
		eventsBlocked = w.flushUIAEvents(uia)
	}
	if !w.closed && w.ax == kit && (kit.rootChanged || kit.focusChanged || kit.adapter.Pending()) {
		kit.updateNeeded = true
	}
	return eventsBlocked
}

var onClosedWMGetObject func(hwnd uintptr) // optional test seam

// interceptClosedWMGetObject disconnects UIA on root WM_GETOBJECT(-25) for
// closed windows (including HoldDestroy-kept HWNDs) and reports handled so
// DefWindowProcW cannot re-attach a default provider.
func (w *window) interceptClosedWMGetObject(hwnd uintptr, m uint32, lParam uintptr) bool {
	if w == nil || w.destroyed || hwnd == 0 || m != wmGetObject || int32(uint32(lParam)) != uiaRootObjectID {
		return false
	}
	if onClosedWMGetObject != nil {
		onClosedWMGetObject(hwnd)
	}
	if procUiaReturnRawElementProvider.Find() == nil {
		call(procUiaReturnRawElementProvider, hwnd, 0, 0, 0)
	}
	return true
}

func (w *window) handleWMGetObject(wParam, lParam uintptr) (uintptr, bool) {
	kit := w.ax
	if w.closed || !w.ready || kit == nil {
		return 0, false
	}
	if kit.focusChanged && !kit.adapter.Publishes() {
		kit.focusChanged = false
		kit.adapter.SetFocused(w.axFocused())
	}
	lres, ok := kit.adapter.HandleWMGetObject(wParam, lParam)
	if w.closed || w.ax != kit {
		// The window closed reentrantly inside onActivate/Frame. Now that the
		// HandleWMGetObject call has unwound, disconnect UIA again on root
		// WM_GETOBJECT(-25) and return (0, true) so DefWindowProcW cannot
		// re-attach a default HWND provider (D4622).
		isRoot := int32(uint32(lParam)) == uiaRootObjectID
		if isRoot && !w.destroyed && w.hwnd != 0 && procUiaReturnRawElementProvider.Find() == nil {
			call(procUiaReturnRawElementProvider, w.hwnd, 0, 0, 0)
		}
		if isRoot {
			return 0, true
		}
		return 0, false
	}
	if kit.rootChanged || kit.focusChanged || kit.adapter.Pending() {
		w.scheduleAccessibilityFlush()
	}
	return lres, ok
}

// activateAccessibility runs synchronously inside the first WM_GETOBJECT
// activation callback on the UI thread. When safe (uiBusy == 0 and outside
// Frame), it produces one frame synchronously so the very first UIA client
// query receives the complete initial semantic tree immediately (D3181).
func (w *window) activateAccessibility() {
	if w.closed || w.ax == nil {
		return
	}
	w.ax.activated = true
	if notifier, ok := w.h.(interface{ AccessibilityPublicationChanged() }); ok {
		w.p.enterUI()
		notifier.AccessibilityPublicationChanged()
		w.p.leaveUI()
	} else {
		w.RequestFrame()
	}
	if w.canDeliverSyncFrame() {
		w.frameRequested = false
		w.deliverFrame(platform.FrameInfo{})
	}
	if w.closed || w.ax == nil {
		return
	}
	w.ax.focusChanged = true
	w.syncAccessKitStagedState()
}

// closeAccessibility tears down the window's AccessKit adapter synchronously
// during window.retire while hwnd is still valid, never waiting for the
// potentially deferred DestroyWindow in finishDestroy (ADR-040 stage 2).
func (w *window) closeAccessibility() {
	kit := w.ax
	if kit == nil {
		return
	}
	w.ax = nil
	activated := kit.activated || kit.adapter.Publishes()
	kit.adapter.Close()
	if activated && w.hwnd != 0 && procUiaReturnRawElementProvider.Find() == nil {
		call(procUiaReturnRawElementProvider, w.hwnd, 0, 0, 0)
	}
}
