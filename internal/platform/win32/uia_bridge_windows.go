//go:build windows && (amd64 || arm64)

package win32

import (
	"log"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type uiaPlatformActivationState uint8

const (
	uiaPlatformUnactivated uiaPlatformActivationState = iota
	uiaPlatformActivated
	uiaPlatformSTARejected
)

type uiaBridgeState uint8

const (
	uiaBridgeInactive uiaBridgeState = iota
	uiaBridgePlaceholder
	uiaBridgeActive
	uiaBridgeClosed
)

const (
	ismexNoSend uintptr = 0

	uiaNodeRootMask  uint32 = (1 << uiaSlotSimple) | (1 << uiaSlotFragment) | (1 << uiaSlotFragmentRoot)
	uiaNodeChildMask uint32 = (1 << uiaSlotSimple) | (1 << uiaSlotFragment)
)

var (
	uiaProcessID                = int32(os.Getpid())
	uiaSTARejectOnce            sync.Once
	uiaShutdownLogOnce          sync.Once
	uiaDisconnectAllProvidersFn func() uint32        // optional test seam
	uiaDisconnectProviderFn     func(uintptr) uint32 // optional test seam
)

// uiaPlatformState is the single value field added to plat for native UIA
// activation, platform-wide deferred disconnects, and shared backoff retries.
type uiaPlatformState struct {
	state           uiaPlatformActivationState
	disconnectQueue uiaDisconnectQueue
	disconnecting   bool
	retry           uiaRetryState

	// Optional unit-test seams for deterministic safe-point and backoff tests.
	inSendMessage func() bool
	scheduleRetry func(token uint64)
}

func (p *plat) uiaInSendMessage() bool {
	if p != nil && p.uia.inSendMessage != nil {
		return p.uia.inSendMessage()
	}
	if procInSendMessageEx.Find() != nil {
		// Fail closed when InSendMessageEx is unavailable; shutdown drains all.
		return true
	}
	return call(procInSendMessageEx, 0) != ismexNoSend
}

func (p *plat) anyWindowInFrame() bool {
	for _, w := range p.order {
		if w != nil && !w.closed && w.inFrame {
			return true
		}
	}
	return false
}

func (p *plat) hasPendingUIAStructEvents() bool {
	for _, w := range p.order {
		if w == nil || w.closed || w.ax == nil {
			continue
		}
		if b, ok := w.ax.adapter.(*uiaBridge); ok && b.hasStructEvents() {
			return true
		}
	}
	return false
}

func (p *plat) enqueueUIADisconnect(base uintptr) bool {
	if p == nil || !p.uia.disconnectQueue.enqueue(base, uiaNodeAddRefBase) {
		return false
	}
	p.maybeScheduleAccessibilityFlush()
	return true
}

func (p *plat) clearUIARetry() {
	if p != nil {
		p.uia.retry.clear()
	}
}

func (p *plat) scheduleUIARetry(tok uint64) {
	if p.uia.scheduleRetry != nil {
		p.uia.scheduleRetry(tok)
		return
	}
	interval := p.frameInterval
	if interval <= 0 {
		interval = frameInterval
	}
	time.AfterFunc(interval, func() {
		p.Post(func() {
			p.onUIARetry(tok)
		})
	})
}

func (p *plat) onUIARetry(tok uint64) {
	if p == nil || p.shuttingDown || p.dead || p.ffiTripped() {
		return
	}
	if !p.uia.retry.consume(tok) {
		return
	}
	p.maybeScheduleAccessibilityFlush()
}

func (p *plat) finishUIARetry(eventsBlocked, disconnectBlocked bool) {
	if p == nil || p.shuttingDown || p.dead {
		return
	}
	hasPending := p.uia.disconnectQueue.len() > 0 || p.hasPendingUIAStructEvents()
	if tok, sched := p.uia.retry.finish(eventsBlocked, disconnectBlocked, hasPending); sched {
		p.scheduleUIARetry(tok)
	}
}

func (p *plat) canFlushUIADisconnect(allowShuttingDown bool) bool {
	return p.uiBusy == 0 && !p.dead && !p.ffiTripped() && !p.anyWindowInFrame() && (allowShuttingDown || !p.shuttingDown)
}

func uiaRetiredHWNDDead(base uintptr) bool {
	_, h, ok := uiaLookupNode(base)
	if !ok {
		return false
	}
	rn, isRetired := h.(*uiaRetiredNode)
	if !isRetired {
		return false
	}
	if rn.isHWNDDead() {
		return true
	}
	if rn.rootBase == 0 {
		return false
	}
	_, rh, rok := uiaLookupNode(rn.rootBase)
	if !rok {
		return false
	}
	rootRetired, isRootRetired := rh.(*uiaRetiredNode)
	return isRootRetired && rootRetired.isHWNDDead()
}

func (p *plat) markUIADisconnectsHWNDDead(hwnd uintptr) {
	if p == nil || hwnd == 0 {
		return
	}
	if p.uia.disconnectQueue.len() == 0 && p.uia.disconnectQueue.quarantinedLen() == 0 {
		return
	}
	p.uia.disconnectQueue.visitAll(func(base uintptr) {
		_, h, ok := uiaLookupNode(base)
		if !ok {
			return
		}
		rn, isRetired := h.(*uiaRetiredNode)
		if !isRetired || rn.hwnd != hwnd {
			return
		}
		rn.hwndDead.Store(true)
		// Also mark the anchored root tombstone dead in case it has already been
		// popped from the queue while still retained by a quarantined child.
		if rn.rootBase == 0 {
			return
		}
		if _, rh, rok := uiaLookupNode(rn.rootBase); rok {
			if rootRetired, okRoot := rh.(*uiaRetiredNode); okRoot {
				rootRetired.hwndDead.Store(true)
			}
		}
	})
}

func (p *plat) drainUIADisconnectQueueCore(allowShuttingDown bool) (blocked bool) {
	if p.uia.disconnectQueue.len() == 0 || p.uia.disconnecting || !p.canFlushUIADisconnect(allowShuttingDown) {
		return false
	}
	if p.uiaInSendMessage() {
		return true
	}
	p.uia.disconnecting = true
	defer func() { p.uia.disconnecting = false }()

	var blockedBySyncOrHR bool
	_, deferred := p.uia.disconnectQueue.flush(
		func() bool {
			blockedBySyncOrHR = false
			if !p.canFlushUIADisconnect(allowShuttingDown) {
				return false
			}
			if p.uiaInSendMessage() {
				blockedBySyncOrHR = true
				return false
			}
			return true
		},
		func(base uintptr) uint32 {
			// Never invoke UiaDisconnectProvider after HWND destruction (avoids
			// E_INVALIDARG poisoning the STA thread in Windows 11 UIA core).
			if uiaRetiredHWNDDead(base) {
				return uiaEFail
			}
			var hr uint32
			if uiaDisconnectProviderFn != nil {
				hr = uiaDisconnectProviderFn(base)
			} else {
				if procUiaDisconnectProvider.Find() != nil {
					return uiaEFail
				}
				hr = uint32(call(procUiaDisconnectProvider, base))
			}
			if isUnboundedRetryableUIADisconnectHR(hr) || hr == hrUIACallRejected {
				blockedBySyncOrHR = true
			}
			return hr
		},
		uiaNodeReleaseBase,
	)
	return deferred && blockedBySyncOrHR
}

func (p *plat) drainUIADisconnectQueue() bool {
	return p.drainUIADisconnectQueueCore(false)
}

func (p *plat) drainUIADisconnectQueueForDestroy() bool {
	if p == nil || p.axFlushing {
		return false
	}
	blocked := p.drainUIADisconnectQueueCore(true)
	if blocked && !p.shuttingDown {
		p.finishUIARetry(false, true)
	}
	return blocked
}

func (p *plat) shutdownUIA() {
	p.clearUIARetry()
	if p.uia.state != uiaPlatformActivated || p.ffiTripped() {
		return
	}
	var hr uint32
	if uiaDisconnectAllProvidersFn != nil {
		hr = uiaDisconnectAllProvidersFn()
	} else {
		if procUiaDisconnectAllProviders.Find() != nil {
			uiaShutdownLogOnce.Do(func() {
				log.Printf("win32: UiaDisconnectAllProviders unavailable during shutdown; retaining %d provider(s)",
					p.uia.disconnectQueue.len()+p.uia.disconnectQueue.quarantinedLen())
			})
			return
		}
		hr = uint32(call(procUiaDisconnectAllProviders))
	}
	if failed(hr) {
		log.Printf("win32: UiaDisconnectAllProviders failed (%#x); retaining %d provider(s)",
			hr, p.uia.disconnectQueue.len()+p.uia.disconnectQueue.quarantinedLen())
		return
	}
	p.uia.disconnectQueue.drainAfterDisconnectAll(uiaNodeReleaseBase)
}

// uiaBridge implements accessKitBridge for native Windows UIA stage 1
// (on-demand activation, 64-role tree, 27 properties, StructureChanged events).
type uiaBridge struct {
	w *window

	state              uiaBridgeState
	exposedPlaceholder bool
	refuseNonClient    bool
	focused            bool
	scale              float64

	tree         uiaTree
	stagedRoot   *platform.AXNode
	rootDirty    bool
	structEvents []uiaStructEvent
}

var _ accessKitBridge = (*uiaBridge)(nil)

func newUIABridge(w *window) *uiaBridge {
	return &uiaBridge{
		w:               w,
		state:           uiaBridgeInactive,
		refuseNonClient: w.overlay(),
		focused:         w.axFocused(),
		scale:           normalizeUIAScale(float64(w.scale())),
		tree:            newUIATree(),
	}
}

func normalizeUIAScale(s float64) float64 {
	if s > 0 && s == s {
		return s
	}
	return 1
}

func (b *uiaBridge) Publishes() bool {
	return b.state == uiaBridgePlaceholder || b.state == uiaBridgeActive
}

func (b *uiaBridge) hasStructEvents() bool {
	return len(b.structEvents) > 0
}

func (b *uiaBridge) Pending() bool {
	if b.state == uiaBridgeClosed || b.state == uiaBridgeInactive {
		return false
	}
	if len(b.structEvents) > 0 {
		return true
	}
	if b.state == uiaBridgePlaceholder {
		return b.rootDirty && b.stagedRoot != nil
	}
	return b.rootDirty
}

func (b *uiaBridge) SetRoot(root *platform.AXNode) {
	if b.state == uiaBridgeClosed {
		return
	}
	b.stagedRoot = root
	b.rootDirty = true
}

func (b *uiaBridge) Invalidate() bool {
	return false
}

func (b *uiaBridge) SetScale(scale float64) {
	if b.state == uiaBridgeClosed {
		return
	}
	b.scale = normalizeUIAScale(scale)
}

func (b *uiaBridge) SetFocused(focused bool) {
	if b.state == uiaBridgeClosed {
		return
	}
	b.focused = focused
}

func (b *uiaBridge) Announce(string, bool) {}

func (b *uiaBridge) ClearAnnouncements() {}

func (b *uiaBridge) nodeProviderOptions(rec *uiaNodeRecord) int32 {
	if rec == b.tree.root && b.refuseNonClient {
		return uiaProviderOptionsOverlay
	}
	return uiaProviderOptionsStandard
}

func (b *uiaBridge) ensureCOM(rec *uiaNodeRecord) (uintptr, error) {
	if b.state == uiaBridgeClosed || rec == nil || rec.retired {
		return 0, hresultError("ensureCOM on closed or retired node", hrUIAElementNotAvailable)
	}
	if rec.comBase != 0 {
		return rec.comBase, nil
	}
	mask := uiaNodeChildMask
	if rec == b.tree.root {
		mask = uiaNodeRootMask
	}
	base, err := newUIANodeCOM(mask, &uiaBridgeNode{bridge: b, rec: rec})
	if err != nil {
		return 0, err
	}
	own := (*uiaNodeCOM)(addrPointer(base))
	rec.comBase = base
	rec.comSlot = own.slot
	rec.comGen = own.gen
	return base, nil
}

func (b *uiaBridge) retireNodeCOM(rec *uiaNodeRecord) {
	if rec == nil || rec.comBase == 0 {
		return
	}
	base, slot, gen := rec.comBase, int(rec.comSlot), rec.comGen
	rec.comBase, rec.comSlot, rec.comGen = 0, 0, 0

	var hwnd uintptr
	if b.w != nil {
		hwnd = b.w.hwnd
	}
	var rootBase uintptr
	if rec != b.tree.root && b.tree.root != nil && b.tree.root.comBase != 0 && uiaNodeAddRefBase(b.tree.root.comBase) != 0 {
		rootBase = b.tree.root.comBase
	}
	retired := &uiaRetiredNode{
		providerOpts: b.nodeProviderOptions(rec),
		runtimeID:    rec.runtimeID,
		hwnd:         hwnd,
		rootBase:     rootBase,
	}
	// Swap in the bridge-free tombstone first to sever Go GC references to
	// uiaBridge/window/plat while still answering UiaDisconnectProvider queries.
	if !uiaNodePool.replaceWithGen(slot, gen, retired) && rootBase != 0 {
		uiaNodeReleaseBase(rootBase)
	}
	if b.w != nil && b.w.p != nil {
		b.w.p.enqueueUIADisconnect(base)
	}
	uiaNodeReleaseBase(base)
}

func (b *uiaBridge) logicalClientSize() (float64, float64) {
	scale := normalizeUIAScale(b.scale)
	if b.w == nil {
		return 0, 0
	}
	return max(0, float64(b.w.width)/scale), max(0, float64(b.w.height)/scale)
}

func (b *uiaBridge) applyStagedRoot(promoteInvalidate, suppressEvents bool) {
	root := b.stagedRoot
	b.stagedRoot = nil
	b.rootDirty = false
	cw, ch := b.logicalClientSize()
	retired, events := b.tree.apply(root, cw, ch, promoteInvalidate, suppressEvents)
	for _, rec := range retired {
		b.retireNodeCOM(rec)
	}
	if len(events) > 0 {
		b.structEvents = append(b.structEvents, events...)
	}
}

// Update runs pure semantic diff and queues StructureChanged events without
// invoking reentrant UIA outbound calls.
func (b *uiaBridge) Update() {
	if b.state != uiaBridgePlaceholder && b.state != uiaBridgeActive {
		return
	}
	if !b.rootDirty {
		return
	}
	if b.state == uiaBridgePlaceholder {
		if b.stagedRoot == nil {
			b.rootDirty = false
			return
		}
		promoteInvalidate := b.exposedPlaceholder
		b.exposedPlaceholder = false
		b.state = uiaBridgeActive
		b.applyStagedRoot(promoteInvalidate, !promoteInvalidate)
		return
	}
	b.applyStagedRoot(false, false)
}

func (b *uiaBridge) popStructEvent() uiaStructEvent {
	ev := b.structEvents[0]
	n := len(b.structEvents)
	if n <= 1 {
		b.structEvents[0] = uiaStructEvent{}
		b.structEvents = b.structEvents[:0]
		return ev
	}
	copy(b.structEvents, b.structEvents[1:])
	b.structEvents[n-1] = uiaStructEvent{}
	b.structEvents = b.structEvents[:n-1]
	return ev
}

func (b *uiaBridge) isEventSenderAlive(ev uiaStructEvent) bool {
	rec := ev.sender
	if rec == nil || rec.retired || rec.runtimeID != ev.senderRuntimeID {
		return false
	}
	if b.tree.nodes[rec.key] != rec {
		return false
	}
	if rec.comBase != 0 {
		_, h, ok := uiaLookupLiveNode(rec.comBase)
		if !ok || h == nil {
			return false
		}
	}
	return true
}

func raiseUIAStructureChangedEvent(base uintptr, ev uiaStructEvent) {
	if procUiaRaiseStructureChangedEvent.Find() != nil {
		return
	}
	if ev.kind == uiaStructChildRemoved {
		rid := [2]int32{uiaAppendRuntimeID, ev.removedRuntimeID}
		call(procUiaRaiseStructureChangedEvent, base, uintptr(uiaStructChildRemoved), uintptr(unsafe.Pointer(&rid[0])), 2)
		runtime.KeepAlive(&rid)
		return
	}
	// Per Microsoft StructureChangeType remarks: ChildAdded passes the newly added
	// child provider with (nil, 0); ChildrenReordered/Invalidated pass parent with (nil, 0).
	call(procUiaRaiseStructureChangedEvent, base, uintptr(ev.kind), 0, 0)
}

func (w *window) flushUIAStructEvents(b *uiaBridge) (blocked bool) {
	if b == nil || !b.hasStructEvents() {
		return false
	}
	p := w.p
	kit := w.ax
	for b.hasStructEvents() {
		if w.closed || w.ax != kit || w.inFrame || p.uiBusy != 0 || p.shuttingDown || p.dead || p.ffiTripped() {
			return false
		}
		if p.uiaInSendMessage() {
			return true
		}
		if !uiaClientsListening() {
			clear(b.structEvents)
			b.structEvents = b.structEvents[:0]
			return false
		}
		ev := b.popStructEvent()
		if !b.isEventSenderAlive(ev) {
			continue
		}
		base, err := b.ensureCOM(ev.sender)
		if err != nil || uiaNodeAddRefBase(base) == 0 {
			continue
		}
		raiseUIAStructureChangedEvent(base, ev)
		uiaNodeReleaseBase(base)
	}
	return false
}

func (b *uiaBridge) returnRootProvider(wParam, lParam uintptr) (uintptr, bool) {
	if b.state == uiaBridgePlaceholder {
		b.exposedPlaceholder = true
	}
	if b.tree.root == nil || b.tree.root.comBase == 0 {
		return 0, false
	}
	rootBase := b.tree.root.comBase
	if uiaNodeAddRefBase(rootBase) == 0 {
		return 0, false
	}
	defer uiaNodeReleaseBase(rootBase)
	lres := call(procUiaReturnRawElementProvider, b.w.hwnd, wParam, lParam, rootBase)
	return lres, true
}

func (b *uiaBridge) activateOnWMGetObject(wParam, lParam uintptr) (uintptr, bool) {
	p := b.w.p
	// Step 1: verify STA COM ownership and UiaReturnRawElementProvider availability.
	if err := p.initCOM(); err != nil || !p.staReady() {
		p.uia.state = uiaPlatformSTARejected
		uiaSTARejectOnce.Do(func() {
			log.Printf("win32: native UIA disabled because UI thread is not an owned STA (%v)", err)
		})
		return 0, false
	}
	if err := procUiaReturnRawElementProvider.Find(); err != nil {
		p.uia.state = uiaPlatformSTARejected
		uiaSTARejectOnce.Do(func() {
			log.Printf("win32: native UIA disabled because UiaReturnRawElementProvider is unavailable (%v)", err)
		})
		return 0, false
	}
	// Step 2: allocate the stable root shell and register it in b.tree.nodes immediately.
	if _, err := b.ensureCOM(b.tree.root); err != nil {
		return 0, false
	}
	// Step 3: advance platform and bridge state before invoking activateAccessibility.
	p.uia.state = uiaPlatformActivated
	b.state = uiaBridgePlaceholder
	// Step 4: produce initial frame synchronously when safe and transfer staged root.
	b.w.activateAccessibility()
	// Step 5: if closed reentrantly, delegate secondary disconnect to
	// window.handleWMGetObject and never pass rootBase back to UIA.
	if b.state == uiaBridgeClosed || b.w.closed {
		return 0, true
	}
	// Step 6: promote Placeholder -> Active only at a top-level safe point.
	if !b.w.inFrame && p.uiBusy == 0 && b.rootDirty && b.stagedRoot != nil {
		promoteInvalidate := b.exposedPlaceholder
		b.exposedPlaceholder = false
		b.state = uiaBridgeActive
		b.applyStagedRoot(promoteInvalidate, !promoteInvalidate)
	}
	// Step 7 & 8: mark exposedPlaceholder if still Placeholder and return rootBase.
	return b.returnRootProvider(wParam, lParam)
}

func (b *uiaBridge) HandleWMGetObject(wParam, lParam uintptr) (uintptr, bool) {
	if b.state == uiaBridgeClosed || b.w == nil || b.w.closed || !b.w.ready {
		return 0, false
	}
	if int32(uint32(lParam)) != uiaRootObjectID {
		return 0, false
	}
	uiaEnter()
	if b.w.p.uia.state == uiaPlatformSTARejected {
		return 0, false
	}
	if b.state == uiaBridgeInactive {
		return b.activateOnWMGetObject(wParam, lParam)
	}
	return b.returnRootProvider(wParam, lParam)
}

// Close retires all COM node shells without calling UiaReturnRawElementProvider
// (which closeAccessibility performs uniformly for all bridges).
func (b *uiaBridge) Close() {
	if b.state == uiaBridgeClosed {
		return
	}
	b.state = uiaBridgeClosed
	b.exposedPlaceholder = false
	b.stagedRoot = nil
	b.rootDirty = false
	clear(b.structEvents)
	b.structEvents = nil
	for key, rec := range b.tree.nodes {
		delete(b.tree.nodes, key)
		rec.retired = true
		if rec == b.tree.root {
			continue
		}
		b.retireNodeCOM(rec)
	}
	if b.tree.root != nil {
		b.retireNodeCOM(b.tree.root)
	}
	b.tree.root = nil
}

type uiaBridgeNode struct {
	bridge *uiaBridge
	rec    *uiaNodeRecord
}

func (n *uiaBridgeNode) providerOptions() int32 {
	return n.bridge.nodeProviderOptions(n.rec)
}

func (n *uiaBridgeNode) propertyValue(propID int32, out *uiaVariant) uint32 {
	b := n.bridge
	windowFocused := b.focused
	isFocusTarget := n.rec.key == b.tree.focusKey
	forceOffscreen := b.w != nil && (b.w.hidden || b.w.minimized)
	val := n.rec.props.lookup(propID, uiaProcessID, windowFocused, isFocusTarget, forceOffscreen)
	switch val.kind {
	case uiaPropI4:
		out.vt = uiaVariantTypeI4
		out.data[0] = uint64(uint32(val.i4))
		out.data[1] = 0
	case uiaPropBool:
		out.vt = uiaVariantTypeBool
		if val.b {
			out.data[0] = 0xFFFF
		} else {
			out.data[0] = 0
		}
		out.data[1] = 0
	case uiaPropBSTR:
		bstr := uiaAllocBSTR(val.str)
		if bstr == 0 {
			return uiaEOutOfMemory
		}
		out.vt = uiaVariantTypeBSTR
		out.data[0] = uint64(bstr)
		out.data[1] = 0
	default:
		*out = uiaVariant{}
	}
	return 0
}

func (n *uiaBridgeNode) hostRawElementProvider(out *uintptr) uint32 {
	b := n.bridge
	if n.rec != b.tree.root || b.w == nil || b.w.hwnd == 0 || procUiaHostProviderFromHwnd.Find() != nil {
		*out = 0
		return 0
	}
	return uint32(call(procUiaHostProviderFromHwnd, b.w.hwnd, uintptr(unsafe.Pointer(out))))
}

func (n *uiaBridgeNode) returnFragment(target *uiaNodeRecord, slot int, out *uintptr) uint32 {
	if target == nil {
		*out = 0
		return 0
	}
	base, err := n.bridge.ensureCOM(target)
	if err != nil {
		return uiaEOutOfMemory
	}
	if uiaNodeAddRefBase(base) == 0 {
		return hrUIAElementNotAvailable
	}
	*out = base + uintptr(slot)*unsafe.Sizeof(uintptr(0))
	return 0
}

func (n *uiaBridgeNode) navigate(direction int32, out *uintptr) uint32 {
	return n.returnFragment(n.bridge.tree.navigate(n.rec, direction), uiaSlotFragment, out)
}

func (n *uiaBridgeNode) getRuntimeID(out *uintptr) uint32 {
	if n.rec == n.bridge.tree.root {
		*out = 0
		return 0
	}
	sa, hr := uiaAllocI4PairSafeArray(uiaAppendRuntimeID, n.rec.runtimeID)
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

func (n *uiaBridgeNode) boundingRect(out *uiaRect) uint32 {
	b := n.bridge
	if b.w == nil || b.w.hidden || b.w.minimized {
		*out = uiaRect{}
		return 0
	}
	cb := n.rec.clientBounds
	if cb.empty() && n.rec == b.tree.root && b.w.hwnd != 0 {
		var rc rect
		if call(procGetClientRect, b.w.hwnd, uintptr(unsafe.Pointer(&rc))) != 0 && rc.right > rc.left && rc.bottom > rc.top {
			var origin point
			call(procClientToScreen, b.w.hwnd, uintptr(unsafe.Pointer(&origin)))
			*out = uiaRect{
				left:   float64(origin.x + rc.left),
				top:    float64(origin.y + rc.top),
				width:  float64(rc.right - rc.left),
				height: float64(rc.bottom - rc.top),
			}
			return 0
		}
	}
	if cb.empty() {
		*out = uiaRect{}
		return 0
	}
	var origin point
	if b.w.hwnd != 0 {
		call(procClientToScreen, b.w.hwnd, uintptr(unsafe.Pointer(&origin)))
	}
	scale := normalizeUIAScale(b.scale)
	*out = uiaRect{
		left:   float64(origin.x) + cb.x*scale,
		top:    float64(origin.y) + cb.y*scale,
		width:  cb.w * scale,
		height: cb.h * scale,
	}
	return 0
}

func (n *uiaBridgeNode) fragmentRoot(_ uintptr, out *uintptr) uint32 {
	return n.returnFragment(n.bridge.tree.root, uiaSlotFragmentRoot, out)
}

func (n *uiaBridgeNode) elementProviderFromPoint(_ uintptr, _, _ float64, out *uintptr) uint32 {
	*out = 0
	return 0
}

func (n *uiaBridgeNode) getFocus(out *uintptr) uint32 {
	if !n.bridge.focused {
		*out = 0
		return 0
	}
	return n.returnFragment(n.bridge.tree.focusTarget(), uiaSlotFragment, out)
}

func (*uiaBridgeNode) rangeValueSetValue(float64) uint32  { return uiaENotImpl }
func (*uiaBridgeNode) rangeValueGetValue(*float64) uint32 { return uiaENotImpl }
func (*uiaBridgeNode) valueSetValue(string, bool) uint32  { return uiaENotImpl }
func (*uiaBridgeNode) valueGetValue(*uintptr) uint32      { return uiaENotImpl }
func (*uiaBridgeNode) textRangeFromPoint(float64, float64, *uintptr) uint32 {
	return uiaENotImpl
}
func (*uiaBridgeNode) textGetDocumentRange(*uintptr) uint32      { return uiaENotImpl }
func (*uiaBridgeNode) textGetCaretRange(*int32, *uintptr) uint32 { return uiaENotImpl }
