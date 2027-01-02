//go:build windows && (amd64 || arm64)

package win32

import (
	"log"
	"math"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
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

func (w *window) axInactive() bool {
	return w == nil || w.closed || w.ax == nil
}

func (p *plat) hasPendingUIAEvents() bool {
	for _, w := range p.order {
		if w.axInactive() {
			continue
		}
		if b, ok := w.ax.adapter.(*uiaBridge); ok && b.hasEvents() {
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
	if p == nil || p.shuttingDown || p.dead {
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
	hasPending := p.uia.disconnectQueue.len() > 0 || p.hasPendingUIAEvents()
	if tok, sched := p.uia.retry.finish(eventsBlocked, disconnectBlocked, hasPending); sched {
		p.scheduleUIARetry(tok)
	}
}

func (p *plat) canFlushUIADisconnect(allowShuttingDown bool) bool {
	if p == nil || p.anyWindowInFrame() {
		return false
	}
	if allowShuttingDown {
		return p.uiBusy == 0 && !p.dead
	}
	return p.atUISafePoint()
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
	if p.uia.state != uiaPlatformActivated {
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

// uiaBridge implements accessKitBridge for native Windows UIA stage 2A
// (on-demand activation, 64-role tree, 27 properties, 6 interaction patterns,
// SetFocus, axplan/D4640 integration, and deferred outbound event queue).
type uiaBridge struct {
	w *window

	state                uiaBridgeState
	exposedPlaceholder   bool
	refuseNonClient      bool
	focused              bool
	focusDirty           bool
	lastNotifiedFocusRID int32
	scale                float64

	tree       uiaTree
	text       uiaTextBridgeState
	winState   uiaWindowSyncState
	announce   uiaAnnounceState
	stagedRoot *platform.AXNode
	stagedSeq  uint64
	appliedSeq uint64
	rootDirty  bool
	eventQueue []uiaQueuedEvent
}

var _ accessKitBridge = (*uiaBridge)(nil)

func newUIABridge(w *window) *uiaBridge {
	tree := newUIATree()
	tree.landmarks = resolveCurrentUIALandmarks()
	if w != nil && w.panel == nil {
		tree.rootPatternMask = uiaNodeRootMask | (1 << uiaSlotWindow)
		tree.root.patternMask = tree.rootPatternMask
	}
	return &uiaBridge{
		w:                    w,
		state:                uiaBridgeInactive,
		refuseNonClient:      w.overlay(),
		focused:              w.axFocused(),
		lastNotifiedFocusRID: -1,
		scale:                normalizeUIAScale(float64(w.scale())),
		tree:                 tree,
		text: uiaTextBridgeState{
			store:        newUIATextStore(),
			lastFocusRID: -1,
		},
	}
}

func (b *uiaBridge) lockWindowStateBaseline() {
	if b.w == nil || b.w.panel != nil {
		return
	}
	vis, inter := b.w.currentWindowUIAStates()
	b.winState.lockBaseline(vis, inter)
}

func (b *uiaBridge) flushWindowStateEvents() {
	if b.state != uiaBridgeActive || !b.winState.dirty {
		return
	}
	if b.w == nil || b.w.panel != nil || b.tree.root == nil || b.tree.root.retired {
		b.winState.dirty = false
		return
	}
	vis, inter := b.w.currentWindowUIAStates()
	if b.winState.synced {
		if b.winState.visual != vis {
			b.eventQueue = appendPropChangedEvent(b.eventQueue, b.tree.root, uiaPropWindowVisualState, uiaI4Prop(b.winState.visual), uiaI4Prop(vis))
		}
		if b.winState.interaction != inter {
			b.eventQueue = appendPropChangedEvent(b.eventQueue, b.tree.root, uiaPropWindowInteractionState, uiaI4Prop(b.winState.interaction), uiaI4Prop(inter))
		}
	}
	b.winState.lockBaseline(vis, inter)
}

func (b *uiaBridge) Publishes() bool {
	return b.state == uiaBridgePlaceholder || b.state == uiaBridgeActive
}

func (b *uiaBridge) hasEvents() bool {
	return len(b.eventQueue) > 0 || b.announce.hasPending()
}

func (b *uiaBridge) Pending() bool {
	if b.state == uiaBridgeClosed || b.state == uiaBridgeInactive {
		return false
	}
	if len(b.eventQueue) > 0 || b.announce.hasPending() {
		return true
	}
	if b.state == uiaBridgePlaceholder {
		return b.rootDirty && b.stagedRoot != nil
	}
	return b.rootDirty || b.focusDirty || b.winState.dirty || b.text.dirty != 0
}

func (b *uiaBridge) SetRoot(root *platform.AXNode) {
	b.setRootWithSeq(root, b.stagedSeq+1)
}

func (b *uiaBridge) setRootWithSeq(root *platform.AXNode, seq uint64) {
	if b.state == uiaBridgeClosed {
		return
	}
	b.stagedRoot = root
	b.stagedSeq = max(seq, b.stagedSeq+1)
	b.rootDirty = true
}

func (b *uiaBridge) Invalidate() bool {
	if !b.Publishes() || (b.currentTextFocusRID() <= 0 && b.text.lastFocusRID <= 0) {
		return false
	}
	b.markFocusedTextDirty()
	return true
}

func (b *uiaBridge) SetScale(scale float64) {
	if b.state == uiaBridgeClosed {
		return
	}
	b.scale = normalizeUIAScale(scale)
}

func (b *uiaBridge) refreshLandmarks(landmarks uiaLandmarkStrings) bool {
	if b.state == uiaBridgeClosed || !b.tree.setLandmarks(landmarks) || !b.Publishes() {
		return false
	}
	rootChanged := b.w != nil && b.w.ax != nil && b.w.ax.rootChanged
	if rootChanged || b.rootDirty {
		if b.w != nil && !b.w.closed {
			b.w.scheduleAccessibilityFlush()
		}
		return true
	}
	if b.state != uiaBridgeActive || !b.tree.hasCustomLandmark() {
		return false
	}
	rootSrc := b.activeRootSource()
	if rootSrc == nil {
		return false
	}
	b.setRootWithSeq(rootSrc, b.stagedSeq)
	if b.w != nil && !b.w.closed {
		b.w.scheduleAccessibilityFlush()
	}
	return true
}

func (b *uiaBridge) SetFocused(focused bool) {
	if b.state == uiaBridgeClosed {
		return
	}
	b.focused = focused
	b.text.focusEpoch++
	if !focused {
		b.lastNotifiedFocusRID = -1
		b.focusDirty = false
		b.dropQueuedFocusEvents()
		if b.Publishes() && b.text.lastFocusRID > 0 {
			b.markFocusedTextDirty()
		}
		return
	}
	b.focusDirty = true
}

func (b *uiaBridge) dropQueuedFocusEvents() {
	if len(b.eventQueue) == 0 {
		return
	}
	dst := b.eventQueue[:0]
	for _, ev := range b.eventQueue {
		if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged {
			continue
		}
		dst = append(dst, ev)
	}
	clear(b.eventQueue[len(dst):])
	b.eventQueue = dst
}

func (b *uiaBridge) Announce(message string, assertive bool) {
	if message == "" || !b.Publishes() {
		return
	}
	b.announce.enqueue(message, assertive)
}

func (b *uiaBridge) ClearAnnouncements() {
	b.announce.clearQueue()
	slot := b.announce.liveFallbackSlot
	if slot == nil || slot.retired {
		b.announce.liveFallbackSlot = nil
		b.announce.lastFallbackMsg = ""
		return
	}
	removedRID := slot.runtimeID
	exposed := slot.comBase != 0
	// Retire immediately into a *uiaRetiredNode tombstone (matching applyStagedRoot)
	// so inbound Navigate/GetPropertyValue see removal before ChildRemoved flushes.
	b.retireLiveFallbackSlot()
	if exposed && b.Publishes() && b.tree.root != nil && !b.tree.root.retired && b.w != nil && !b.w.closed {
		b.announce.pendingRemovedRID = removedRID
		if b.w.p != nil && !b.w.p.axFlushing {
			b.w.scheduleAccessibilityFlush()
		}
	}
}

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
	mask := rec.patternMask
	if rec == b.tree.root {
		mask = b.tree.rootPatternMask
	} else {
		mask |= uiaNodeChildMask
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

func (b *uiaBridge) effectiveFocused() bool {
	if b == nil || b.w == nil || b.w.closed {
		return false
	}
	if b.w.webFocused != nil || b.w.webMenuFocus != menuWebFocusIdle {
		return false
	}
	if b.w.ax != nil && b.w.ax.focusChanged {
		return b.w.axFocused()
	}
	return b.focused
}

type uiaWindowPos struct {
	hwnd            uintptr
	hwndInsertAfter uintptr
	x, y, cx, cy    int32
	flags           uint32
}

func webHostLiveVisibleForUIA(h *webHost) bool {
	// Mirror UIAutomationCore's child-HWND enumeration directly: placement.visible
	// already gates on session readiness during layoutWebHosts, while IsWindowVisible
	// tracks the actual WS_VISIBLE parent chain across hide/show and termination.
	if h == nil || h.container == 0 || !h.placement.visible || h.placement.container.empty() {
		return false
	}
	return call(procIsWindow, h.container) != 0 && call(procIsWindowVisible, h.container) != 0
}

func findWebHostByContainer(hosts map[string]*webHost, hwnd uintptr) *webHost {
	if hwnd == 0 {
		return nil
	}
	for _, h := range hosts {
		if h != nil && h.container == hwnd {
			return h
		}
	}
	return nil
}

func (b *uiaBridge) collectUIAWebHosts() []uiaWebHostSnapshot {
	if b == nil || b.w == nil || b.w.closed || len(b.w.webOrder) == 0 || len(b.w.webHosts) == 0 {
		return nil
	}
	var out []uiaWebHostSnapshot
	for _, hwnd := range b.w.webOrder {
		h := findWebHostByContainer(b.w.webHosts, hwnd)
		if !webHostLiveVisibleForUIA(h) {
			continue
		}
		out = append(out, uiaWebHostSnapshot{
			id:         h.spec.ID,
			boundsPx:   h.placement.container,
			holePx:     h.placement.hole,
			holeRadius: h.placement.radius,
			visible:    true,
		})
	}
	return out
}

func (b *uiaBridge) liveWebHostIDSet() map[string]bool {
	hosts := b.collectUIAWebHosts()
	if len(hosts) == 0 {
		return nil
	}
	ids := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		if h.id != "" {
			ids[h.id] = true
		}
	}
	return ids
}

func (b *uiaBridge) activeRootSource() *platform.AXNode {
	if b.tree.root == nil {
		return nil
	}
	return b.tree.root.source
}

func (w *window) notifyUIAWebHostsChanged() {
	if w.axInactive() {
		return
	}
	b, ok := w.ax.adapter.(*uiaBridge)
	if !ok || !b.Publishes() {
		return
	}
	if w.ax.rootChanged || b.rootDirty {
		w.scheduleAccessibilityFlush()
		return
	}
	rootSrc := b.activeRootSource()
	if !uiaWebViewNeedsResync(rootSrc, b.tree.nodes, b.liveWebHostIDSet()) {
		return
	}
	b.setRootWithSeq(rootSrc, b.stagedSeq)
	w.scheduleAccessibilityFlush()
}

func (w *window) notifyUIAWindowPosChanged(lParam uintptr) {
	if lParam == 0 {
		return
	}
	wp := (*uiaWindowPos)(addrPointer(lParam))
	if wp.flags&(swpShowWindow|swpHideWindow) != 0 {
		w.notifyUIAWebHostsChanged()
	}
}

func (w *window) syncUIAFocusState() {
	if w.axInactive() {
		return
	}
	b, ok := w.ax.adapter.(*uiaBridge)
	if !ok || !b.Publishes() {
		return
	}
	b.text.focusEpoch++
	if !b.effectiveFocused() {
		// Mirror SetFocused(false) synchronously so leave+return within one UI
		// turn (without an intervening Update) still re-emits FocusChanged.
		b.lastNotifiedFocusRID = -1
		b.focusDirty = false
		b.dropQueuedFocusEvents()
		if b.text.lastFocusRID > 0 {
			b.markFocusedTextDirty()
		}
		w.scheduleAccessibilityFlush()
		return
	}
	b.focusDirty = true
	w.scheduleAccessibilityFlush()
}

func (b *uiaBridge) applyStagedRoot(promoteInvalidate, suppressEvents bool) {
	root := b.stagedRoot
	b.stagedRoot = nil
	b.rootDirty = false
	b.appliedSeq = b.stagedSeq
	cw, ch := b.logicalClientSize()
	retired, events := b.tree.applyWithWebHosts(root, cw, ch, b.liveWebHostIDSet(), promoteInvalidate, suppressEvents)
	for _, rec := range retired {
		b.retireNodeCOM(rec)
	}
	b.syncTextFieldsOnTreeApply(retired)
	if len(events) > 0 {
		b.eventQueue = append(b.eventQueue, events...)
	}
}

// Update runs pure semantic diff and queues StructureChanged, PropertyChanged,
// and Automation events without invoking reentrant UIA outbound calls.
func (b *uiaBridge) Update() {
	if b.state != uiaBridgePlaceholder && b.state != uiaBridgeActive {
		return
	}
	if !b.rootDirty && !b.focusDirty && !(b.state == uiaBridgeActive && (b.winState.dirty || b.text.dirty != 0)) {
		return
	}
	startFocusEpoch := b.text.focusEpoch
	promoted := false
	if b.rootDirty {
		if b.state == uiaBridgePlaceholder {
			if b.stagedRoot == nil {
				b.rootDirty = false
				if b.text.focusEpoch == startFocusEpoch {
					b.focusDirty = false
				}
				return
			}
			promoteInvalidate := b.exposedPlaceholder
			b.exposedPlaceholder = false
			b.state = uiaBridgeActive
			b.lockWindowStateBaseline()
			promoted = true
			b.applyStagedRoot(promoteInvalidate, !promoteInvalidate)
		} else {
			b.applyStagedRoot(false, false)
		}
	}
	if b.state == uiaBridgeActive && !promoted && b.winState.dirty {
		b.flushWindowStateEvents()
	}
	if b.state == uiaBridgeActive {
		if b.effectiveFocused() {
			target := b.tree.focusTarget()
			if target != nil && target.runtimeID != b.lastNotifiedFocusRID {
				b.dropQueuedFocusEvents()
				b.eventQueue = append(b.eventQueue, uiaQueuedEvent{
					kind:            uiaEventAutomation,
					eventID:         uiaEventIDFocusChanged,
					sender:          target,
					senderRuntimeID: target.runtimeID,
				})
				b.lastNotifiedFocusRID = target.runtimeID
			}
		} else {
			b.lastNotifiedFocusRID = -1
			b.dropQueuedFocusEvents()
		}
		if b.text.dirty != 0 || b.currentTextFocusRID() != b.text.lastFocusRID {
			b.syncTextFields()
		}
	}
	if b.text.focusEpoch == startFocusEpoch {
		b.focusDirty = false
	}
}

func (b *uiaBridge) popEvent() uiaQueuedEvent {
	ev := b.eventQueue[0]
	n := len(b.eventQueue)
	if n <= 1 {
		b.eventQueue[0] = uiaQueuedEvent{}
		b.eventQueue = b.eventQueue[:0]
		return ev
	}
	copy(b.eventQueue, b.eventQueue[1:])
	b.eventQueue[n-1] = uiaQueuedEvent{}
	b.eventQueue = b.eventQueue[:n-1]
	return ev
}

func (b *uiaBridge) isLiveTreeNode(rec *uiaNodeRecord) bool {
	return rec != nil && !rec.retired && b.tree.nodes[rec.key] == rec
}

func (b *uiaBridge) isEventSenderAlive(ev uiaQueuedEvent) bool {
	rec := ev.sender
	if !b.isLiveTreeNode(rec) || rec.runtimeID != ev.senderRuntimeID {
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

func (b *uiaBridge) liveRelationTargets(targets []*uiaNodeRecord) []*uiaNodeRecord {
	var out []*uiaNodeRecord
	for _, t := range targets {
		if b.isLiveTreeNode(t) {
			out = append(out, t)
		}
	}
	return out
}

func (b *uiaBridge) fillRelationPropertyVariant(rec *uiaNodeRecord, propID int32, out *uiaVariant) uint32 {
	if out == nil {
		return uiaEPointer
	}
	*out = uiaVariant{}
	if b == nil || b.state == uiaBridgeClosed || !b.isLiveTreeNode(rec) || rec.relations == nil {
		return 0
	}
	if propID == uiaPropLabeledBy {
		if len(rec.relations.labeledBy) == 0 {
			return 0
		}
		target := rec.relations.labeledBy[0]
		if !b.isLiveTreeNode(target) {
			return 0
		}
		base, err := b.ensureCOM(target)
		if err != nil {
			return uiaEOutOfMemory
		}
		if uiaNodeAddRefBase(base) == 0 {
			return 0
		}
		*out = uiaVariant{vt: uiaVariantTypeUnknown}
		out.data[0] = uint64(base)
		return 0
	}
	live := b.liveRelationTargets(rec.relations.describedBy)
	if len(live) == 0 {
		return 0
	}
	var sa uintptr
	if hr := b.allocNodeListSafeArray(live, &sa); failed(hr) {
		return hr
	}
	*out = uiaVariant{vt: uiaVariantTypeArray | uiaVariantTypeUnknown}
	out.data[0] = uint64(sa)
	return 0
}

func raiseUIAStructureChangedEvent(base uintptr, ev uiaQueuedEvent) {
	if procUiaRaiseStructureChangedEvent.Find() != nil {
		return
	}
	if ev.structKind == uiaStructChildRemoved {
		rid := [2]int32{uiaAppendRuntimeID, ev.removedRID}
		call(procUiaRaiseStructureChangedEvent, base, uintptr(uiaStructChildRemoved), uintptr(unsafe.Pointer(&rid[0])), 2)
		runtime.KeepAlive(&rid)
		return
	}
	// Per Microsoft StructureChangeType remarks: ChildAdded passes the newly added
	// child provider with (nil, 0); ChildrenReordered/Invalidated pass parent with (nil, 0).
	call(procUiaRaiseStructureChangedEvent, base, uintptr(ev.structKind), 0, 0)
}

func raiseUIAAutomationEvent(base uintptr, eventID int32) {
	if procUiaRaiseAutomationEvent.Find() != nil {
		return
	}
	call(procUiaRaiseAutomationEvent, base, uintptr(uint32(eventID)))
}

func raiseUIAPropertyChangedEvent(base uintptr, propID int32, oldVal, newVal uiaPropValue) {
	if procUiaRaiseAutomationPropertyChangedEvent.Find() != nil {
		return
	}
	var oldVar, newVar uiaVariant
	defer uiaFreeVariant(&oldVar)
	defer uiaFreeVariant(&newVar)
	if failed(uiaFillVariant(oldVal, &oldVar)) || failed(uiaFillVariant(newVal, &newVar)) {
		return
	}
	call(procUiaRaiseAutomationPropertyChangedEvent, base, uintptr(uint32(propID)),
		uintptr(unsafe.Pointer(&oldVar)), uintptr(unsafe.Pointer(&newVar)))
	runtime.KeepAlive(&oldVar)
	runtime.KeepAlive(&newVar)
}

func (b *uiaBridge) raiseRelationPropertyChangedEvent(base uintptr, rec *uiaNodeRecord, propID int32) {
	if procUiaRaiseAutomationPropertyChangedEvent.Find() != nil {
		return
	}
	var oldVar, newVar uiaVariant
	defer uiaFreeVariant(&newVar)
	if failed(b.fillRelationPropertyVariant(rec, propID, &newVar)) {
		return
	}
	call(procUiaRaiseAutomationPropertyChangedEvent, base, uintptr(uint32(propID)),
		uintptr(unsafe.Pointer(&oldVar)), uintptr(unsafe.Pointer(&newVar)))
	runtime.KeepAlive(&oldVar)
	runtime.KeepAlive(&newVar)
}

func (b *uiaBridge) raiseUIAEvent(base uintptr, ev uiaQueuedEvent) {
	switch ev.kind {
	case uiaEventStruct:
		raiseUIAStructureChangedEvent(base, ev)
	case uiaEventProperty:
		if ev.propID == uiaPropLabeledBy || ev.propID == uiaPropDescribedBy {
			b.raiseRelationPropertyChangedEvent(base, ev.sender, ev.propID)
			return
		}
		raiseUIAPropertyChangedEvent(base, ev.propID, ev.oldVal, ev.newVal)
	case uiaEventAutomation:
		raiseUIAAutomationEvent(base, ev.eventID)
	}
}

func (w *window) flushUIAEvents(b *uiaBridge) (blocked bool) {
	if b == nil || !b.hasEvents() {
		return false
	}
	p := w.p
	kit := w.ax
	for b.hasEvents() {
		if !w.canFlushAccessibility() || w.ax != kit || !b.Publishes() {
			return false
		}
		if p.uiaInSendMessage() {
			return true
		}
		if !uiaClientsListening() {
			clear(b.eventQueue)
			b.eventQueue = b.eventQueue[:0]
			b.announce.clearQueue()
			b.announce.pendingRemovedRID = 0
			b.retireLiveFallbackSlot()
			return false
		}
		if b.announce.pendingRemovedRID != 0 {
			b.flushFallbackRetire()
			continue
		}
		if len(b.eventQueue) > 0 {
			ev := b.popEvent()
			if !b.isEventSenderAlive(ev) {
				continue
			}
			if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged {
				if !b.effectiveFocused() {
					b.lastNotifiedFocusRID = -1
					continue
				}
				if ev.sender != b.tree.focusTarget() {
					continue
				}
			}
			base, err := b.ensureCOM(ev.sender)
			if err != nil || uiaNodeAddRefBase(base) == 0 {
				continue
			}
			b.raiseUIAEvent(base, ev)
			uiaNodeReleaseBase(base)
			continue
		}
		if w.hidden {
			b.announce.clearQueue()
			return false
		}
		b.flushNextAnnouncement()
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
	if b.w.canFlushAccessibility() && b.rootDirty && b.stagedRoot != nil {
		promoteInvalidate := b.exposedPlaceholder
		b.exposedPlaceholder = false
		b.state = uiaBridgeActive
		b.lockWindowStateBaseline()
		b.applyStagedRoot(promoteInvalidate, !promoteInvalidate)
		if b.effectiveFocused() {
			b.lastNotifiedFocusRID = b.tree.focusTarget().runtimeID
		} else {
			b.lastNotifiedFocusRID = -1
		}
		b.focusDirty = false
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
	b.focusDirty = false
	b.text.focusEpoch++
	b.text.epoch++
	b.clearTextFields()
	b.winState = uiaWindowSyncState{}
	b.lastNotifiedFocusRID = -1
	b.stagedRoot = nil
	b.rootDirty = false
	clear(b.eventQueue)
	b.eventQueue = nil
	// Retire the 1703 fallback slot before tree.root so its tombstone retains
	// a live rootBase strong reference and pools drain cleanly child-first.
	b.announce.clearQueue()
	b.announce.pendingRemovedRID = 0
	b.retireLiveFallbackSlot()
	for key, rec := range b.tree.nodes {
		delete(b.tree.nodes, key)
		rec.retired = true
		uiaResetNodeLinks(rec)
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

type uiaPendingAction struct {
	key       uiaNodeKey
	runtimeID int32
	comGen    uint32
	source    *platform.AXNode
	intent    uiaPendingIntent
	value     string
	fromRange bool
	rangeVal  float64
}

func (w *window) isIMETargetComposing(targetID string) bool {
	return w != nil && targetID != "" && w.ime.field && w.ime.id == targetID && w.composing()
}

func (b *uiaBridge) knownFocusedFieldID() string {
	return b.knownFocusedFieldIDFor(b.effectiveFocused())
}

func (b *uiaBridge) knownFocusedFieldIDFor(windowFocused bool) string {
	if b.w != nil && b.w.ime.field && b.w.ime.id != "" {
		return b.w.ime.id
	}
	if windowFocused {
		if ft := b.tree.focusTarget(); ft != nil {
			return ft.key.id
		}
	}
	return ""
}

func (b *uiaBridge) postAction(rec *uiaNodeRecord, act uiaPendingAction) {
	act.key = rec.key
	act.runtimeID = rec.runtimeID
	act.comGen = rec.comGen
	act.source = rec.source
	b.w.p.Post(func() {
		b.executePostedAction(act)
	})
}

func (b *uiaBridge) executePostedAction(act uiaPendingAction) {
	w := b.w
	if w == nil || w.closed || w.ax == nil || w.ax.adapter != b || b.state != uiaBridgeActive || w.h == nil {
		return
	}
	rec := b.tree.nodes[act.key]
	if rec == nil || rec.retired || rec.runtimeID != act.runtimeID || rec.comGen != act.comGen {
		return
	}
	liveSrc, ok := uiaResolvePendingSourceForIntent(
		act.intent,
		act.key.id,
		act.source,
		rec.source,
		w.ax.rootChanged,
		w.ax.root,
		b.rootDirty,
		b.stagedRoot,
	)
	if !ok {
		return
	}
	liveTreeSeq := b.appliedSeq
	liveMask := rec.patternMask
	ctx := uiaPendingContext{
		found:         true,
		isRoot:        rec == b.tree.root,
		hasContainer:  rec.selContainer != nil,
		targetIsFocus: rec.key == b.tree.focusKey,
	}
	ctx.parentCtx.multiselectable = rec.pat.inMultiselectable
	if ctx.hasContainer {
		if rec.selContainer.canSelectMultiple {
			ctx.parentCtx.multiselectable = true
		}
		ctx.selectedCount = len(rec.selContainer.selectedItems)
	}
	if w.ax.rootChanged {
		liveTreeSeq = w.ax.rootSeq
		ctx = uiaPendingTargetContext(w.ax.root, liveSrc)
		if !ctx.found {
			return
		}
		liveMask = uiaComputePatternMask(liveSrc, ctx.isRoot, ctx.parentCtx)
	} else if b.rootDirty {
		liveTreeSeq = b.stagedSeq
		ctx = uiaPendingTargetContext(b.stagedRoot, liveSrc)
		if !ctx.found {
			return
		}
		liveMask = uiaComputePatternMask(liveSrc, ctx.isRoot, ctx.parentCtx)
	}
	windowFocused := b.effectiveFocused()
	wantSlot, slotOK := uiaSlotForIntent(act.intent, act.fromRange)
	if !slotOK || liveMask&(1<<wantSlot) == 0 {
		return
	}
	if act.intent == uiaIntentSetValue {
		vh, ok := w.h.(platform.AXValueHandler)
		if !ok || !axplan.CanAXSetValue(liveSrc) {
			return
		}
		if axplan.IsTextFieldLike(liveSrc) {
			knownID := ""
			if w.ime.field && w.ime.id != "" {
				knownID = w.ime.id
			} else if windowFocused && ctx.targetIsFocus {
				knownID = act.key.id
			}
			if w.isIMETargetComposing(act.key.id) || axplan.TargetIsComposing(act.key.id, w.h, knownID) {
				return
			}
		}
		if act.fromRange {
			if liveSrc.Role == "progressbar" || !axplan.IsRangedControl(liveSrc) || act.rangeVal < *liveSrc.Min || act.rangeVal > *liveSrc.Max {
				return
			}
		}
		vh.AXSetValue(act.key.id, act.value)
		return
	}
	b.executePostedIntent(act, rec, liveSrc, ctx, liveTreeSeq, windowFocused)
}

func (b *uiaBridge) executePostedIntent(act uiaPendingAction, rec *uiaNodeRecord, liveSrc *platform.AXNode, ctx uiaPendingContext, liveTreeSeq uint64, windowFocused bool) {
	w := b.w
	if rec.inflightFallbackGen == liveTreeSeq && uiaSameDirectedIntent(rec.inflightFallbackIntent, act.intent) {
		return
	}
	actionName, dispatch := uiaReplanIntentAction(
		act.intent,
		liveSrc,
		act.key.id,
		ctx.parentCtx.multiselectable,
		ctx.hasContainer,
		ctx.selectedCount,
		windowFocused,
		ctx.targetIsFocus,
	)
	if !dispatch {
		return
	}
	if uiaIsInflightFallback(act.intent, actionName) {
		rec.inflightFallbackIntent = act.intent
		rec.inflightFallbackGen = liveTreeSeq
	}
	w.h.AXAction(act.key.id, actionName)
	if act.intent != uiaIntentInvoke {
		return
	}
	if w.closed || w.ax == nil || w.ax.adapter != b || b.state != uiaBridgeActive {
		return
	}
	cur := b.tree.nodes[act.key]
	if cur == nil || cur.retired || cur.runtimeID != act.runtimeID {
		return
	}
	b.eventQueue = append(b.eventQueue, uiaQueuedEvent{
		kind:            uiaEventAutomation,
		eventID:         uiaEventIDInvokeInvoked,
		sender:          cur,
		senderRuntimeID: cur.runtimeID,
	})
	w.scheduleAccessibilityFlush()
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
	if propID == uiaPropLabeledBy || propID == uiaPropDescribedBy {
		b, rec, ok := n.liveReady()
		if !ok {
			return hrUIAElementNotAvailable
		}
		return b.fillRelationPropertyVariant(rec, propID, out)
	}
	windowFocused := b.effectiveFocused()
	isFocusTarget := n.rec != b.announce.liveFallbackSlot && n.rec.key == b.tree.focusKey
	forceOffscreen := b.w != nil && (b.w.hidden || b.w.minimized)
	val := n.rec.props.lookup(propID, uiaProcessID, windowFocused, isFocusTarget, forceOffscreen)
	return uiaFillVariant(val, out)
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
	return n.returnFragment(n.bridge.navigateRecord(n.rec, direction), uiaSlotFragment, out)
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

func (b *uiaBridge) allocNodeListSafeArray(items []*uiaNodeRecord, out *uintptr) uint32 {
	var bases []uintptr
	for _, rec := range items {
		if rec == nil || rec.retired {
			continue
		}
		base, err := b.ensureCOM(rec)
		if err != nil {
			return uiaEOutOfMemory
		}
		bases = append(bases, base)
	}
	sa, hr := uiaAllocNodeSimpleSafeArray(bases, uiaNodeAddRefBase)
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

func (b *uiaBridge) geometryVisible() bool {
	return b.w != nil && b.w.hwnd != 0 && !b.w.hidden && !b.w.minimized
}

func (n *uiaBridgeNode) boundingRect(out *uiaRect) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if !b.geometryVisible() {
		*out = uiaRect{}
		return 0
	}
	cb := rec.clientBounds
	if cb.empty() && rec == b.tree.root {
		var rc rect
		if call(procGetClientRect, b.w.hwnd, uintptr(unsafe.Pointer(&rc))) != 0 && rc.right > rc.left && rc.bottom > rc.top {
			var origin point
			if call(procClientToScreen, b.w.hwnd, uintptr(unsafe.Pointer(&origin))) == 0 {
				*out = uiaRect{}
				return 0
			}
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
	if call(procClientToScreen, b.w.hwnd, uintptr(unsafe.Pointer(&origin))) == 0 {
		*out = uiaRect{}
		return 0
	}
	left, top, width, height, ok := uiaClientToScreenRect(cb, origin.x, origin.y, b.scale)
	if !ok {
		*out = uiaRect{}
		return 0
	}
	*out = uiaRect{left: left, top: top, width: width, height: height}
	return 0
}

func (n *uiaBridgeNode) fragmentRoot(_ uintptr, out *uintptr) uint32 {
	return n.returnFragment(n.bridge.tree.root, uiaSlotFragmentRoot, out)
}

func (n *uiaBridgeNode) elementProviderFromPoint(_ uintptr, x, y float64, out *uintptr) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if !b.geometryVisible() {
		*out = 0
		return 0
	}
	var origin point
	if call(procClientToScreen, b.w.hwnd, uintptr(unsafe.Pointer(&origin))) == 0 {
		*out = 0
		return 0
	}
	cx, cy, ok := uiaScreenToClientPoint(x, y, origin.x, origin.y, b.scale)
	if !ok {
		*out = 0
		return 0
	}
	cw, ch := b.logicalClientSize()
	if cw <= 0 || ch <= 0 || !(uiaRectF{w: cw, h: ch}).contains(cx, cy) {
		*out = 0
		return 0
	}
	fx := math.Floor(x) - float64(origin.x)
	fy := math.Floor(y) - float64(origin.y)
	if fx >= math.MinInt32 && fx <= math.MaxInt32 && fy >= math.MinInt32 && fy <= math.MaxInt32 {
		if uiaAnyWebHostCoversPoint(b.collectUIAWebHosts(), int32(fx), int32(fy)) {
			*out = 0
			return 0
		}
	}
	hit := b.tree.hitTest(cx, cy)
	if hit == nil {
		*out = 0
		return 0
	}
	return n.returnFragment(hit, uiaSlotFragment, out)
}

func (n *uiaBridgeNode) getFocus(out *uintptr) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if !b.effectiveFocused() {
		*out = 0
		return 0
	}
	return n.returnFragment(b.tree.focusTarget(), uiaSlotFragment, out)
}

func (n *uiaBridgeNode) liveReady() (*uiaBridge, *uiaNodeRecord, bool) {
	b := n.bridge
	rec := n.rec
	if b == nil || b.w == nil || b.w.closed || (b.state != uiaBridgePlaceholder && b.state != uiaBridgeActive) || rec == nil || rec.retired {
		return nil, nil, false
	}
	return b, rec, true
}

func boolToCOM(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

func (n *uiaBridgeNode) fragmentSetFocus() uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec == b.announce.liveFallbackSlot {
		return uiaEInvalidOperation
	}
	dispatch, noop, hr := uiaPlanSetFocus(&rec.pat, rec.key.id, b.effectiveFocused(), rec.key == b.tree.focusKey)
	if hr != 0 || noop {
		return hr
	}
	if dispatch {
		if b.w.h == nil {
			return uiaEInvalidOperation
		}
		b.postAction(rec, uiaPendingAction{intent: uiaIntentFocus})
	}
	return 0
}

func (n *uiaBridgeNode) invoke() uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	_, hr := uiaPlanInvoke(&rec.pat, rec.key.id)
	if hr != 0 {
		return hr
	}
	if b.w.h == nil {
		return uiaEInvalidOperation
	}
	b.postAction(rec, uiaPendingAction{intent: uiaIntentInvoke})
	return 0
}

func (n *uiaBridgeNode) toggle() uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	_, hr := uiaPlanToggle(&rec.pat, rec.key.id)
	if hr != 0 {
		return hr
	}
	if b.w.h == nil {
		return uiaEInvalidOperation
	}
	b.postAction(rec, uiaPendingAction{intent: uiaIntentToggle})
	return 0
}

func (n *uiaBridgeNode) toggleGetState(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = rec.pat.toggleState()
	return 0
}

func (n *uiaBridgeNode) selectionGetSelection(out *uintptr) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	return b.allocNodeListSafeArray(rec.selectedItems, out)
}

func (n *uiaBridgeNode) selectionCanSelectMultiple(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = boolToCOM(rec.canSelectMultiple)
	return 0
}

func (n *uiaBridgeNode) selectionIsSelectionRequired(out *int32) uint32 {
	_, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = 0
	return 0
}

func (n *uiaBridgeNode) selectionItemSelect() uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	_, noop, hr := uiaPlanSelect(&rec.pat, rec.key.id)
	if hr != 0 || noop {
		return hr
	}
	if b.w.h == nil {
		return uiaEInvalidOperation
	}
	b.postAction(rec, uiaPendingAction{intent: uiaIntentSelect})
	return 0
}

func (n *uiaBridgeNode) selectionItemAddToSelection() uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	var hasContainer bool
	var selCount int
	pat := rec.pat
	if rec.selContainer != nil {
		hasContainer = true
		selCount = len(rec.selContainer.selectedItems)
		if rec.selContainer.canSelectMultiple {
			pat.inMultiselectable = true
		}
	}
	_, noop, hr := uiaPlanAddToSelection(&pat, rec.key.id, hasContainer, selCount)
	if hr != 0 || noop {
		return hr
	}
	if b.w.h == nil {
		return uiaEInvalidOperation
	}
	b.postAction(rec, uiaPendingAction{intent: uiaIntentAddSelection})
	return 0
}

func (n *uiaBridgeNode) selectionItemRemoveFromSelection() uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	_, noop, hr := uiaPlanRemoveFromSelection(&rec.pat, rec.key.id)
	if hr != 0 || noop {
		return hr
	}
	if b.w.h == nil {
		return uiaEInvalidOperation
	}
	b.postAction(rec, uiaPendingAction{intent: uiaIntentRemoveSelection})
	return 0
}

func (n *uiaBridgeNode) selectionItemGetIsSelected(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = boolToCOM(rec.pat.isSelected())
	return 0
}

func (n *uiaBridgeNode) selectionItemGetContainer(out *uintptr) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if c := rec.selContainer; c != nil && !c.retired && c.patternMask&(1<<uiaSlotSelection) != 0 {
		return n.returnFragment(c, uiaSlotSimple, out)
	}
	*out = 0
	return 0
}

func (n *uiaBridgeNode) expandCollapseExpand() uint32 {
	return n.expandCollapseOp(true)
}

func (n *uiaBridgeNode) expandCollapseCollapse() uint32 {
	return n.expandCollapseOp(false)
}

func (n *uiaBridgeNode) expandCollapseOp(expand bool) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	_, noop, hr := uiaPlanExpandCollapse(&rec.pat, rec.key.id, expand)
	if hr != 0 || noop {
		return hr
	}
	if b.w.h == nil {
		return uiaEInvalidOperation
	}
	intent := uiaIntentCollapse
	if expand {
		intent = uiaIntentExpand
	}
	b.postAction(rec, uiaPendingAction{intent: intent})
	return 0
}

func (n *uiaBridgeNode) expandCollapseGetState(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = rec.pat.expandCollapseState()
	return 0
}

func (n *uiaBridgeNode) rangeValueSetValue(val float64) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	_, hasVH := b.w.h.(platform.AXValueHandler)
	norm, formatted, hr := uiaPlanRangeSetValue(&rec.pat, rec.key.id, val, hasVH)
	if hr != 0 {
		return hr
	}
	b.postAction(rec, uiaPendingAction{
		intent:    uiaIntentSetValue,
		value:     formatted,
		fromRange: true,
		rangeVal:  norm,
	})
	return 0
}

func (n *uiaBridgeNode) rangeValueGetValue(out *float64) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = rec.pat.numVal
	return 0
}

func (n *uiaBridgeNode) rangeValueIsReadOnly(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = boolToCOM(rec.pat.rangeIsReadOnly())
	return 0
}

func (n *uiaBridgeNode) rangeValueGetMaximum(out *float64) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = rec.pat.maxVal
	return 0
}

func (n *uiaBridgeNode) rangeValueGetMinimum(out *float64) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = rec.pat.minVal
	return 0
}

func (n *uiaBridgeNode) rangeValueGetLargeChange(out *float64) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	_, large := uiaRangeSteps(rec.pat.role, rec.pat.minVal, rec.pat.maxVal)
	*out = large
	return 0
}

func (n *uiaBridgeNode) rangeValueGetSmallChange(out *float64) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	small, _ := uiaRangeSteps(rec.pat.role, rec.pat.minVal, rec.pat.maxVal)
	*out = small
	return 0
}

func (n *uiaBridgeNode) valueSetValue(val string, valid bool) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	w := b.w
	_, hasVH := w.h.(platform.AXValueHandler)
	if hr := uiaPlanSetValue(&rec.pat, rec.key.id, valid, hasVH); hr != 0 {
		return hr
	}
	if rec.pat.isTextFieldLike {
		if w.isIMETargetComposing(rec.key.id) {
			return uiaEInvalidOperation
		}
		if w.canQueryHandlerInUIA() {
			p := w.p
			windowFocused := b.effectiveFocused()
			p.enterUI()
			composing := axplan.TargetIsComposing(rec.key.id, w.h, b.knownFocusedFieldIDFor(windowFocused))
			p.leaveUI()
			if w.closed || b.state != uiaBridgeActive || rec.retired || w.ax == nil || w.ax.adapter != b {
				return hrUIAElementNotAvailable
			}
			if composing {
				return uiaEInvalidOperation
			}
		}
	}
	b.postAction(rec, uiaPendingAction{intent: uiaIntentSetValue, value: val})
	return 0
}

func (n *uiaBridgeNode) valueGetValue(out *uintptr) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	bstr := uiaAllocBSTR(rec.pat.effectiveValue())
	if bstr == 0 {
		return uiaEOutOfMemory
	}
	*out = bstr
	return 0
}

func (n *uiaBridgeNode) valueIsReadOnly(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = boolToCOM(rec.pat.valueIsReadOnly())
	return 0
}

func (n *uiaBridgeNode) gridGetItem(row, col int32, out *uintptr) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	item, hr := uiaPlanGridGetItem(rec.table, row, col)
	if failed(hr) {
		return hr
	}
	return n.returnFragment(item, uiaSlotSimple, out)
}

func (n *uiaBridgeNode) gridGetRowCount(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec.table != nil {
		*out = rec.table.rowCount
	} else {
		*out = 0
	}
	return 0
}

func (n *uiaBridgeNode) gridGetColumnCount(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec.table != nil {
		*out = rec.table.colCount
	} else {
		*out = 0
	}
	return 0
}

func (n *uiaBridgeNode) gridItemGetRow(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec.gridItem == nil {
		return hrUIAElementNotAvailable
	}
	*out = rec.gridItem.row
	return 0
}

func (n *uiaBridgeNode) gridItemGetColumn(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec.gridItem == nil {
		return hrUIAElementNotAvailable
	}
	*out = rec.gridItem.col
	return 0
}

func (n *uiaBridgeNode) gridItemGetRowSpan(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec.gridItem == nil {
		return hrUIAElementNotAvailable
	}
	*out = 1
	return 0
}

func (n *uiaBridgeNode) gridItemGetColumnSpan(out *int32) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec.gridItem == nil {
		return hrUIAElementNotAvailable
	}
	*out = 1
	return 0
}

func (n *uiaBridgeNode) gridItemGetContainingGrid(out *uintptr) uint32 {
	_, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec.gridItem == nil || rec.gridItem.table == nil || rec.gridItem.table.retired || rec.gridItem.table.patternMask&(1<<uiaSlotGrid) == 0 {
		return hrUIAElementNotAvailable
	}
	return n.returnFragment(rec.gridItem.table, uiaSlotSimple, out)
}

func (n *uiaBridgeNode) tableGetRowHeaders(out *uintptr) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	return b.allocNodeListSafeArray(nil, out)
}

func (n *uiaBridgeNode) tableGetColumnHeaders(out *uintptr) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	var headers []*uiaNodeRecord
	if rec.table != nil {
		headers = rec.table.colHeaders
	}
	return b.allocNodeListSafeArray(headers, out)
}

func (n *uiaBridgeNode) tableGetRowOrColumnMajor(out *int32) uint32 {
	_, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = 0 // RowOrColumnMajor_RowMajor
	return 0
}

func (n *uiaBridgeNode) tableItemGetRowHeaderItems(out *uintptr) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	return b.allocNodeListSafeArray(nil, out)
}

func (n *uiaBridgeNode) tableItemGetColumnHeaderItems(out *uintptr) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec.gridItem == nil || rec.gridItem.isHeader || rec.gridItem.table == nil || rec.gridItem.table.table == nil {
		return b.allocNodeListSafeArray(nil, out)
	}
	return b.allocNodeListSafeArray(rec.gridItem.table.table.colHeadersByCol[rec.gridItem.col], out)
}

func (w *window) currentWindowUIAStates() (visual, interaction int32) {
	st := w.currentState()
	visual = uiaWindowVisualState(
		st == platform.WindowStateMinimized,
		st == platform.WindowStateMaximized,
		st == platform.WindowStateFullScreen,
	)
	interaction = uiaWindowInteractionState(w.effectiveModalBlocked())
	return visual, interaction
}

func (b *uiaBridge) drainPendingWindowVisualState() {
	target, ok := b.winState.takePendingVisual()
	if !ok {
		return
	}
	b.applyWindowVisualState(target)
}

func (b *uiaBridge) applyWindowVisualState(target int32) {
	canRun := func() bool {
		return b.w != nil && !b.w.closed && !b.w.hidden && !b.w.effectiveModalBlocked() &&
			b.w.panel == nil && b.w.hwnd != 0 && b.Publishes() &&
			b.w.ax != nil && b.w.ax.adapter == b
	}
	if !canRun() {
		return
	}
	w := b.w
	if curVis, _ := w.currentWindowUIAStates(); curVis == target {
		return
	}
	switch target {
	case uiaWindowVisualMinimized:
		w.Minimize()
	case uiaWindowVisualMaximized:
		if call(procIsIconic, w.hwnd) != 0 {
			call(procShowWindow, w.hwnd, swRestore)
			if !canRun() {
				return
			}
		}
		if call(procIsZoomed, w.hwnd) == 0 {
			w.SetMaximized(true)
		}
	case uiaWindowVisualNormal:
		if call(procIsIconic, w.hwnd) != 0 {
			call(procShowWindow, w.hwnd, swRestore)
			if !canRun() {
				return
			}
		}
		if w.geomPhase.isFullScreen() {
			w.SetFullScreen(false)
			if !canRun() {
				return
			}
		}
		if call(procIsZoomed, w.hwnd) != 0 {
			w.SetMaximized(false)
		}
	}
}

func (n *uiaBridgeNode) windowSetVisualState(state int32) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if state < uiaWindowVisualNormal || state > uiaWindowVisualMinimized {
		return uiaEInvalidArg
	}
	if rec != b.tree.root || b.w.panel != nil {
		return uiaEInvalidOperation
	}
	curVis, _ := b.w.currentWindowUIAStates()
	effectiveCur := b.winState.effectiveVisual(curVis)
	noop, hr := uiaPlanWindowSetVisualState(
		state,
		b.w.panel != nil,
		b.w.hidden,
		b.w.effectiveModalBlocked(),
		effectiveCur,
		b.w.canMaximize(),
		b.w.style&wsMinimizeBox != 0,
	)
	if hr != 0 || noop {
		return hr
	}
	if b.winState.queueVisual(state) {
		b.w.p.Post(b.drainPendingWindowVisualState)
	}
	return 0
}

func (n *uiaBridgeNode) windowClose() uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	if rec != b.tree.root || b.w.panel != nil || b.w.hwnd == 0 {
		return uiaEInvalidOperation
	}
	if hr := uiaPlanWindowClose(b.w.effectiveModalBlocked()); hr != 0 {
		return hr
	}
	postMessage(b.w.hwnd, wmClose, 0, 0)
	return 0
}

func (n *uiaBridgeNode) windowWaitForInputIdle(milliseconds int32, out *int32) uint32 {
	b, rec, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	idle, hr := uiaPlanWindowWaitForInputIdle(milliseconds, b.w.inFrame)
	if hr != 0 {
		return hr
	}
	if rec != b.tree.root || b.w.panel != nil {
		return uiaEInvalidOperation
	}
	*out = boolToCOM(idle)
	return 0
}

func (n *uiaBridgeNode) windowCanMaximize(out *int32) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = boolToCOM(b.w.canMaximize())
	return 0
}

func (n *uiaBridgeNode) windowCanMinimize(out *int32) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = boolToCOM(b.w.style&wsMinimizeBox != 0)
	return 0
}

func (n *uiaBridgeNode) windowIsModal(out *int32) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = boolToCOM(b.w.modality != platform.WindowModalityNone)
	return 0
}

func (n *uiaBridgeNode) windowGetVisualState(out *int32) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	vis, _ := b.w.currentWindowUIAStates()
	*out = vis
	return 0
}

func (n *uiaBridgeNode) windowGetInteractionState(out *int32) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	_, inter := b.w.currentWindowUIAStates()
	*out = inter
	return 0
}

func (n *uiaBridgeNode) windowIsTopmost(out *int32) uint32 {
	b, _, ok := n.liveReady()
	if !ok {
		return hrUIAElementNotAvailable
	}
	*out = boolToCOM(b.w.hwnd != 0 && call(procGetWindowLongPtrW, b.w.hwnd, gwlExStyle)&wsExTopmost != 0)
	return 0
}
