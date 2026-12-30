//go:build windows && (amd64 || arm64)

package win32

import "math"

// procUiaRaiseNotificationEvent is intentionally kept outside requiredProcs
// because it was introduced in Windows 10 1709 (preserving 1703 startup).
var (
	procUiaRaiseNotificationEvent = uiautomationcore.NewProc("UiaRaiseNotificationEvent")

	// Optional process-level seams used by unit and VM tests to exercise
	// 1703 fallback steps and reentrancy deterministically.
	uiaNotificationEventAvailableFn func() bool
	uiaRaiseNotificationEventFn     func(base uintptr, kind, processing int32, displayString, activityID string) uint32
	uiaAnnounceRaiseStructFn        func(base uintptr, ev uiaQueuedEvent)
	uiaAnnounceRaisePropFn          func(base uintptr, propID int32, oldVal, newVal uiaPropValue)
	uiaAnnounceRaiseAutoFn          func(base uintptr, eventID int32)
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
	return uint32(call(
		procUiaRaiseNotificationEvent,
		base,
		uintptr(uint32(kind)),
		uintptr(uint32(processing)),
		displayBSTR,
		activityBSTR,
	))
}

func uiaEmitAnnounceStruct(base uintptr, ev uiaQueuedEvent) {
	if uiaAnnounceRaiseStructFn != nil {
		uiaAnnounceRaiseStructFn(base, ev)
		return
	}
	raiseUIAStructureChangedEvent(base, ev)
}

func uiaEmitAnnounceProp(base uintptr, propID int32, oldVal, newVal uiaPropValue) {
	if uiaAnnounceRaisePropFn != nil {
		uiaAnnounceRaisePropFn(base, propID, oldVal, newVal)
		return
	}
	raiseUIAPropertyChangedEvent(base, propID, oldVal, newVal)
}

func uiaEmitAnnounceAuto(base uintptr, eventID int32) {
	if uiaAnnounceRaiseAutoFn != nil {
		uiaAnnounceRaiseAutoFn(base, eventID)
		return
	}
	raiseUIAAutomationEvent(base, eventID)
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
	return slot
}

func (b *uiaBridge) retireLiveFallbackSlot() {
	slot := b.announce.liveFallbackSlot
	b.announce.liveFallbackSlot = nil
	b.announce.lastFallbackMsg = ""
	if slot == nil {
		return
	}
	slot.retired = true
	uiaResetNodeLinks(slot)
	slot.parent = nil
	b.retireNodeCOM(slot)
}

func (b *uiaBridge) raiseRootNotification(message string, assertive bool) uint32 {
	if b.tree.root == nil || b.tree.root.retired {
		return hrUIAElementNotAvailable
	}
	rootBase, err := b.ensureCOM(b.tree.root)
	if err != nil || uiaNodeAddRefBase(rootBase) == 0 {
		return hrUIAElementNotAvailable
	}
	defer uiaNodeReleaseBase(rootBase)
	return uiaRaiseNotificationEvent(rootBase, message, assertive)
}

func (b *uiaBridge) flushFallbackRetire() {
	removedRID := b.announce.pendingRemovedRID
	b.announce.pendingRemovedRID = 0
	if removedRID == 0 || b.tree.root == nil || b.tree.root.retired {
		return
	}
	rootBase, err := b.ensureCOM(b.tree.root)
	if err != nil || uiaNodeAddRefBase(rootBase) == 0 {
		return
	}
	defer uiaNodeReleaseBase(rootBase)
	uiaEmitAnnounceStruct(rootBase, uiaQueuedEvent{
		kind:       uiaEventStruct,
		structKind: uiaStructChildRemoved,
		removedRID: removedRID,
	})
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
	uiaEmitAnnounceStruct(base, uiaQueuedEvent{
		kind:       uiaEventStruct,
		structKind: uiaStructChildAdded,
	})
}

func (b *uiaBridge) withLiveFallbackBase(fn func(slot *uiaNodeRecord, base uintptr)) {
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
	fn(slot, base)
}

// flushNextAnnouncement executes at most one outbound UIA call per invocation
// so flushUIAEvents re-validates every safety guard after each STA call.
func (b *uiaBridge) flushNextAnnouncement() {
	if len(b.announce.queue) == 0 {
		return
	}
	if b.tree.root == nil || b.tree.root.retired {
		b.announce.clearQueue()
		return
	}
	if !b.announce.forceFallback && uiaHasNotificationEvent() {
		step, ok := b.announce.pop()
		if !ok {
			return
		}
		gen := b.announce.clearGen
		if b.raiseRootNotification(step.message, step.assertive) == uiaENotImpl {
			b.announce.forceFallback = true
			if b.announce.clearGen == gen {
				b.announce.pushFront(step)
			}
		}
		return
	}
	switch b.announce.planFallbackStep() {
	case uiaFallbackNone:
		return
	case uiaFallbackAttach:
		b.flushFallbackAttach()
	case uiaFallbackClearName:
		b.withLiveFallbackBase(func(slot *uiaNodeRecord, base uintptr) {
			oldMsg := slot.props.name
			slot.props.name = ""
			uiaEmitAnnounceProp(base, uiaPropName, uiaOptionalBSTRProp(oldMsg), uiaEmptyProp())
		})
	case uiaFallbackClearLive:
		b.withLiveFallbackBase(func(slot *uiaNodeRecord, base uintptr) {
			oldLive := slot.props.liveSetting
			slot.props.liveSetting = uiaLiveSettingOff
			b.announce.lastFallbackMsg = ""
			uiaEmitAnnounceProp(base, uiaPropLiveSetting, uiaI4Prop(oldLive), uiaI4Prop(uiaLiveSettingOff))
		})
	case uiaFallbackEmitName:
		cur := b.announce.queue[0]
		b.withLiveFallbackBase(func(slot *uiaNodeRecord, base uintptr) {
			oldMsg := slot.props.name
			if b.announce.lastFallbackMsg == cur.message {
				b.announce.lastFallbackMsg = ""
			}
			slot.props.name = cur.message
			uiaEmitAnnounceProp(base, uiaPropName, uiaOptionalBSTRProp(oldMsg), uiaOptionalBSTRProp(cur.message))
		})
	case uiaFallbackEmitLive:
		cur := b.announce.queue[0]
		targetLive := uiaLiveSettingForAssertive(cur.assertive)
		b.withLiveFallbackBase(func(slot *uiaNodeRecord, base uintptr) {
			oldLive := slot.props.liveSetting
			slot.props.liveSetting = targetLive
			uiaEmitAnnounceProp(base, uiaPropLiveSetting, uiaI4Prop(oldLive), uiaI4Prop(targetLive))
		})
	case uiaFallbackEmitRegion:
		cur, ok := b.announce.pop()
		if !ok {
			return
		}
		b.withLiveFallbackBase(func(_ *uiaNodeRecord, base uintptr) {
			b.announce.lastFallbackMsg = cur.message
			uiaEmitAnnounceAuto(base, uiaEventIDLiveRegionChanged)
		})
	}
}
