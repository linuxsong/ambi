//go:build windows && (amd64 || arm64)

package win32

import (
	"math"
	"runtime"
)

// procUiaRaiseNotificationEvent is intentionally kept outside requiredProcs
// because it was introduced in Windows 10 1709 (preserving 1703 startup).
var (
	procUiaRaiseNotificationEvent = uiautomationcore.NewProc("UiaRaiseNotificationEvent")

	// Optional process-level seams used by unit and VM tests to exercise the
	// Windows 10 1703 LiveRegionChanged fallback deterministically.
	uiaNotificationEventAvailableFn func() bool
	uiaRaiseNotificationEventFn     func(base uintptr, kind, processing int32, displayString, activityID string) uint32
)

func uiaHasNotificationEvent() bool {
	if uiaNotificationEventAvailableFn != nil {
		return uiaNotificationEventAvailableFn()
	}
	return procUiaRaiseNotificationEvent.Find() == nil
}

func uiaFreeBSTR(bstr uintptr) {
	if bstr != 0 && procUiaSysFreeString.Find() == nil {
		call(procUiaSysFreeString, bstr)
	}
}

func uiaRaiseNotificationEvent(base uintptr, message string, assertive bool) uint32 {
	if base == 0 {
		return uiaEPointer
	}
	kind, processing, activityID := uiaNotificationParams(assertive)
	if uiaRaiseNotificationEventFn != nil {
		return uiaRaiseNotificationEventFn(base, kind, processing, message, activityID)
	}
	if procUiaRaiseNotificationEvent.Find() != nil {
		return uiaENotImpl
	}
	displayBSTR := uiaAllocBSTR(message)
	if displayBSTR == 0 {
		return uiaEOutOfMemory
	}
	defer uiaFreeBSTR(displayBSTR)
	activityBSTR := uiaAllocBSTR(activityID)
	if activityBSTR == 0 {
		return uiaEOutOfMemory
	}
	defer uiaFreeBSTR(activityBSTR)
	hr := uint32(call(
		procUiaRaiseNotificationEvent,
		base,
		uintptr(uint32(kind)),
		uintptr(uint32(processing)),
		displayBSTR,
		activityBSTR,
	))
	runtime.KeepAlive(displayBSTR)
	runtime.KeepAlive(activityBSTR)
	return hr
}

func (b *uiaBridge) navigateRecord(rec *uiaNodeRecord, direction int32) *uiaNodeRecord {
	var slot *uiaNodeRecord
	if b.announce.fallbackSlotActive() {
		slot = b.announce.liveFallbackSlot
	}
	return uiaNavigateWithTrailingSlot(&b.tree, slot, rec, direction)
}

func (b *uiaBridge) allocLiveFallbackSlot() *uiaNodeRecord {
	if b.tree.root == nil || b.tree.root.retired {
		return nil
	}
	rid := b.tree.nextRuntimeID
	if rid <= 0 || rid == math.MaxInt32 {
		return nil
	}
	b.tree.nextRuntimeID++
	slot := &uiaNodeRecord{
		key:         uiaNodeKey{parentRuntimeID: uiaLiveFallbackParentKey, childIndex: int(rid)},
		runtimeID:   rid,
		treeGen:     b.tree.treeGen,
		parent:      b.tree.root,
		props:       uiaLiveFallbackProps("", uiaLiveSettingOff),
		patternMask: uiaNodeChildMask,
	}
	b.announce.liveFallbackSlot = slot
	b.announce.lastFallbackMsg = ""
	b.announce.retireSlotPending = false
	return slot
}

func (b *uiaBridge) retireLiveFallbackSlot() {
	slot := b.announce.liveFallbackSlot
	b.announce.liveFallbackSlot = nil
	b.announce.lastFallbackMsg = ""
	b.announce.retireSlotPending = false
	if slot == nil {
		return
	}
	slot.retired = true
	uiaResetNodeLinks(slot)
	slot.parent = nil
	b.retireNodeCOM(slot)
}

func (b *uiaBridge) canContinueAnnounceOutbound(w *window, kit *accessKitWindow) bool {
	if b == nil || w == nil || w.p == nil {
		return false
	}
	p := w.p
	return !w.closed && w.ax == kit && !w.inFrame && b.Publishes() &&
		p.uiBusy == 0 && !p.shuttingDown && !p.dead && !p.ffiTripped()
}

func (b *uiaBridge) fallbackSlotLive(w *window, kit *accessKitWindow, slot *uiaNodeRecord) bool {
	return b.canContinueAnnounceOutbound(w, kit) && b.announce.liveFallbackSlot == slot && !slot.retired
}

func (b *uiaBridge) raiseRootNotification(message string, assertive bool) {
	if b.tree.root == nil || b.tree.root.retired {
		return
	}
	rootBase, err := b.ensureCOM(b.tree.root)
	if err != nil || uiaNodeAddRefBase(rootBase) == 0 {
		return
	}
	defer uiaNodeReleaseBase(rootBase)
	_ = uiaRaiseNotificationEvent(rootBase, message, assertive)
}

func (b *uiaBridge) flushFallbackRetire() {
	slot := b.announce.liveFallbackSlot
	if slot == nil || slot.retired {
		b.announce.liveFallbackSlot = nil
		b.announce.lastFallbackMsg = ""
		b.announce.retireSlotPending = false
		return
	}
	removedRID := slot.runtimeID
	if b.tree.root != nil && !b.tree.root.retired {
		if rootBase, err := b.ensureCOM(b.tree.root); err == nil && uiaNodeAddRefBase(rootBase) != 0 {
			raiseUIAStructureChangedEvent(rootBase, uiaQueuedEvent{
				kind:       uiaEventStruct,
				structKind: uiaStructChildRemoved,
				removedRID: removedRID,
			})
			uiaNodeReleaseBase(rootBase)
		}
	}
	b.retireLiveFallbackSlot()
}

func (b *uiaBridge) flushFallbackAttach() {
	slot := b.allocLiveFallbackSlot()
	if slot == nil {
		b.announce.clearQueue()
		return
	}
	base, err := b.ensureCOM(slot)
	if err != nil || uiaNodeAddRefBase(base) == 0 {
		b.retireLiveFallbackSlot()
		b.announce.clearQueue()
		return
	}
	defer uiaNodeReleaseBase(base)
	raiseUIAStructureChangedEvent(base, uiaQueuedEvent{
		kind:       uiaEventStruct,
		structKind: uiaStructChildAdded,
	})
}

func (b *uiaBridge) flushFallbackClear(w *window, kit *accessKitWindow) {
	slot := b.announce.liveFallbackSlot
	if slot == nil || slot.retired {
		return
	}
	base, err := b.ensureCOM(slot)
	if err != nil || uiaNodeAddRefBase(base) == 0 {
		b.retireLiveFallbackSlot()
		return
	}
	defer uiaNodeReleaseBase(base)

	oldMsg := slot.props.name
	oldLive := slot.props.liveSetting
	slot.props = uiaLiveFallbackProps("", uiaLiveSettingOff)
	b.announce.lastFallbackMsg = ""

	if oldMsg != "" {
		raiseUIAPropertyChangedEvent(base, uiaPropName, uiaOptionalBSTRProp(oldMsg), uiaEmptyProp())
		if !b.fallbackSlotLive(w, kit, slot) {
			return
		}
	}
	if oldLive != uiaLiveSettingOff {
		raiseUIAPropertyChangedEvent(base, uiaPropLiveSetting, uiaI4Prop(oldLive), uiaI4Prop(uiaLiveSettingOff))
	}
}

func (b *uiaBridge) flushFallbackEmit(w *window, kit *accessKitWindow) {
	slot := b.announce.liveFallbackSlot
	if slot == nil || slot.retired {
		return
	}
	step, ok := b.announce.pop()
	if !ok {
		return
	}
	base, err := b.ensureCOM(slot)
	if err != nil || uiaNodeAddRefBase(base) == 0 {
		b.retireLiveFallbackSlot()
		return
	}
	defer uiaNodeReleaseBase(base)

	oldMsg := slot.props.name
	oldLive := slot.props.liveSetting
	targetLive := uiaLiveSettingForAssertive(step.assertive)
	slot.props = uiaLiveFallbackProps(step.message, targetLive)
	b.announce.lastFallbackMsg = step.message

	if oldMsg != step.message {
		raiseUIAPropertyChangedEvent(base, uiaPropName, uiaOptionalBSTRProp(oldMsg), uiaOptionalBSTRProp(step.message))
		if !b.fallbackSlotLive(w, kit, slot) {
			return
		}
	}
	if oldLive != targetLive {
		raiseUIAPropertyChangedEvent(base, uiaPropLiveSetting, uiaI4Prop(oldLive), uiaI4Prop(targetLive))
		if !b.fallbackSlotLive(w, kit, slot) {
			return
		}
	}
	raiseUIAAutomationEvent(base, uiaEventIDLiveRegionChanged)
}

func (b *uiaBridge) flushNextAnnouncement(w *window, kit *accessKitWindow) {
	if b.announce.needsFallbackRetire() {
		b.flushFallbackRetire()
		return
	}
	if len(b.announce.queue) == 0 {
		return
	}
	if b.tree.root == nil || b.tree.root.retired {
		b.announce.clearQueue()
		return
	}
	if uiaHasNotificationEvent() {
		step, ok := b.announce.pop()
		if !ok {
			return
		}
		b.raiseRootNotification(step.message, step.assertive)
		return
	}
	switch b.announce.planFallbackStep() {
	case uiaFallbackNone:
		return
	case uiaFallbackAttach:
		b.flushFallbackAttach()
	case uiaFallbackClear:
		b.flushFallbackClear(w, kit)
	case uiaFallbackEmit:
		b.flushFallbackEmit(w, kit)
	}
}
