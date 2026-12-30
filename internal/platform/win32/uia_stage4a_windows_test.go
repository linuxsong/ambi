//go:build windows && (amd64 || arm64)

package win32

import (
	"runtime"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type recordedNotifCall struct {
	base       uintptr
	kind       int32
	processing int32
	msg        string
	activityID string
}

func TestWin32UIAStage4ANotificationPrimaryAndPlaceholder(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	var calls []recordedNotifCall
	prevAvail := uiaNotificationEventAvailableFn
	prevRaise := uiaRaiseNotificationEventFn
	uiaNotificationEventAvailableFn = func() bool { return true }
	uiaRaiseNotificationEventFn = func(base uintptr, kind, processing int32, msg, actID string) uint32 {
		calls = append(calls, recordedNotifCall{base: base, kind: kind, processing: processing, msg: msg, activityID: actID})
		return 0
	}
	t.Cleanup(func() {
		uiaNotificationEventAvailableFn = prevAvail
		uiaRaiseNotificationEventFn = prevRaise
	})

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "Stage4A Primary", Width: 320, Height: 200}, &recorder{})
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	b := w.ax.adapter.(*uiaBridge)

	// Unactivated Announce returns AnnounceNoListener without allocating or posting.
	w.hidden = false
	if res := w.Announce("too early", false); res != platform.AnnounceNoListener {
		t.Fatalf("unactivated Announce = %v, want AnnounceNoListener", res)
	}
	if b.Pending() || len(b.announce.queue) != 0 {
		t.Fatalf("unactivated Announce mutated state: pending=%v queue=%d", b.Pending(), len(b.announce.queue))
	}

	// Empty message returns AnnounceNoListener; nil adapter path returns AnnounceUnsupported.
	if res := w.Announce("", false); res != platform.AnnounceNoListener {
		t.Fatalf("empty Announce = %v, want AnnounceNoListener", res)
	}
	savedAX := w.ax
	w.ax = nil
	if res := w.Announce("no bridge", false); res != platform.AnnounceUnsupported {
		w.ax = savedAX
		t.Fatalf("nil ax Announce = %v, want AnnounceUnsupported", res)
	}
	w.ax = savedAX

	// Activate in Placeholder state while uiBusy == 1 and verify queueing + flush.
	p.enterUI()
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("real WM_GETOBJECT(-25) failed: %v", err)
	}
	if b.state != uiaBridgePlaceholder || !b.Publishes() {
		t.Fatalf("expected Placeholder/Publishes, got state=%d pub=%v", b.state, b.Publishes())
	}
	if res := w.Announce("polite你好", false); res != platform.AnnounceDelivered {
		t.Fatalf("placeholder polite Announce = %v, want AnnounceDelivered", res)
	}
	if res := w.Announce("urgent", true); res != platform.AnnounceDelivered {
		t.Fatalf("placeholder assertive Announce = %v, want AnnounceDelivered", res)
	}
	if !b.Pending() {
		t.Fatal("Pending() must reflect queued announcements")
	}
	p.leaveUI()

	// InSendMessageEx blocks flush and leaves announcements queued for retry.
	var retryArmed bool
	p.uia.inSendMessage = func() bool { return true }
	p.uia.scheduleRetry = func(uint64) { retryArmed = true }
	p.axFlushPosted = false
	p.flushAccessibility()
	if len(calls) != 0 || !b.Pending() || !retryArmed {
		t.Fatalf("InSendMessageEx should defer announce: calls=%d pending=%v retry=%v", len(calls), b.Pending(), retryArmed)
	}
	p.uia.inSendMessage = nil
	p.uia.scheduleRetry = nil
	p.clearUIARetry()

	p.axFlushPosted = false
	p.flushAccessibility()
	if len(calls) != 2 {
		t.Fatalf("got %d notification calls, want 2: %+v", len(calls), calls)
	}
	if calls[0].base != b.tree.root.comBase || calls[0].kind != uiaNotificationKindActionCompleted ||
		calls[0].processing != uiaNotificationProcessingCurrentThenMostRecent ||
		calls[0].activityID != uiaAnnounceActivityID || calls[0].msg != "polite你好" {
		t.Fatalf("call[0] mismatch: %+v", calls[0])
	}
	if calls[1].kind != uiaNotificationKindActionCompleted ||
		calls[1].processing != uiaNotificationProcessingImportantMostRecent ||
		calls[1].activityID != uiaAnnounceActivityID || calls[1].msg != "urgent" {
		t.Fatalf("call[1] mismatch: %+v", calls[1])
	}

	// Exercise the real BSTR allocation and SysFreeString path with empty, CJK, and embedded NUL.
	prevRaiseSeam := uiaRaiseNotificationEventFn
	uiaRaiseNotificationEventFn = nil
	if hr := uiaRaiseNotificationEvent(0, "x", false); hr != uiaEPointer {
		uiaRaiseNotificationEventFn = prevRaiseSeam
		t.Fatalf("null base hr = %#x, want E_POINTER", hr)
	}
	for _, msg := range []string{"", "保存成功", "a\x00b"} {
		if hr := uiaRaiseNotificationEvent(b.tree.root.comBase, msg, false); failed(hr) {
			uiaRaiseNotificationEventFn = prevRaiseSeam
			t.Fatalf("real uiaRaiseNotificationEvent(%q) hr=%#x", msg, hr)
		}
	}
	uiaRaiseNotificationEventFn = prevRaiseSeam

	// No active listener drops queued announcements cleanly.
	if res := w.Announce("drop me", false); res != platform.AnnounceDelivered {
		t.Fatalf("enqueue before listener drop = %v", res)
	}
	uiaClientsListening = func() bool { return false }
	p.axFlushPosted = false
	p.flushAccessibility()
	if b.Pending() || len(b.announce.queue) != 0 || len(calls) != 2 {
		t.Fatalf("expected drop when !listening: pending=%v queue=%d calls=%d",
			b.Pending(), len(b.announce.queue), len(calls))
	}

	// Reentrant close inside notification callback unwinds safely with zero leaks.
	uiaClientsListening = func() bool { return true }
	uiaRaiseNotificationEventFn = func(base uintptr, kind, processing int32, msg, actID string) uint32 {
		calls = append(calls, recordedNotifCall{base: base, kind: kind, processing: processing, msg: msg, activityID: actID})
		w.Close()
		return 0
	}
	if res := w.Announce("first-close", false); res != platform.AnnounceDelivered {
		t.Fatalf("first-close Announce = %v", res)
	}
	if res := w.Announce("second-dropped", true); res != platform.AnnounceDelivered {
		t.Fatalf("second-dropped Announce = %v", res)
	}
	p.axFlushPosted = false
	p.flushAccessibility()
	if len(calls) != 3 {
		t.Fatalf("expected reentrant Close to abort second announcement, got %d calls", len(calls))
	}

	p.flushPendingDestroys()
	p.flushAccessibility()
	uiaDrainPools(t)
	stop()
	uiaAssertPoolsEmpty(t)
}

func TestWin32UIAStage4AFallback1703AndCleanup(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	prevAvail := uiaNotificationEventAvailableFn
	prevStruct := uiaAnnounceRaiseStructFn
	prevProp := uiaAnnounceRaisePropFn
	prevAuto := uiaAnnounceRaiseAutoFn
	uiaNotificationEventAvailableFn = func() bool { return false }
	var trace []string
	uiaAnnounceRaiseStructFn = func(base uintptr, ev uiaQueuedEvent) {
		switch ev.structKind {
		case uiaStructChildAdded:
			trace = append(trace, "ChildAdded")
		case uiaStructChildRemoved:
			trace = append(trace, "ChildRemoved")
		}
		raiseUIAStructureChangedEvent(base, ev)
	}
	uiaAnnounceRaisePropFn = func(base uintptr, propID int32, oldVal, newVal uiaPropValue) {
		switch propID {
		case uiaPropName:
			if newVal.kind == uiaPropEmpty {
				trace = append(trace, "ClearName")
			} else {
				trace = append(trace, "EmitName:"+newVal.str)
			}
		case uiaPropLiveSetting:
			if newVal.i4 == uiaLiveSettingOff {
				trace = append(trace, "ClearLive")
			} else {
				trace = append(trace, "EmitLive")
			}
		}
		raiseUIAPropertyChangedEvent(base, propID, oldVal, newVal)
	}
	uiaAnnounceRaiseAutoFn = func(base uintptr, eventID int32) {
		if eventID == uiaEventIDLiveRegionChanged {
			trace = append(trace, "EmitRegion")
		}
		raiseUIAAutomationEvent(base, eventID)
	}
	t.Cleanup(func() {
		uiaNotificationEventAvailableFn = prevAvail
		uiaAnnounceRaiseStructFn = prevStruct
		uiaAnnounceRaisePropFn = prevProp
		uiaAnnounceRaiseAutoFn = prevAuto
	})

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "Stage4A 1703", Width: 320, Height: 200}, &recorder{})
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	b := w.ax.adapter.(*uiaBridge)
	w.hidden = false
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("real WM_GETOBJECT(-25) failed: %v", err)
	}
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", Label: "Host", W: 320, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn1", Role: "button", Label: "First", X: 10, Y: 10, W: 80, H: 28, Checked: -1, Focused: true},
		},
	})
	p.axFlushPosted = false
	p.flushAccessibility()

	// Duplicate announcement must trace exact single-step transitions.
	if res := w.Announce("Saved", false); res != platform.AnnounceDelivered {
		t.Fatalf("first 1703 Announce = %v", res)
	}
	if res := w.Announce("Saved", true); res != platform.AnnounceDelivered {
		t.Fatalf("second 1703 Announce = %v", res)
	}
	p.axFlushPosted = false
	p.flushAccessibility()

	wantTrace := []string{
		"ChildAdded", "EmitName:Saved", "EmitLive", "EmitRegion",
		"ClearName", "ClearLive", "EmitName:Saved", "EmitLive", "EmitRegion",
	}
	if !slices.Equal(trace, wantTrace) {
		t.Fatalf("1703 trace = %v, want %v", trace, wantTrace)
	}

	slot := b.announce.liveFallbackSlot
	if slot == nil || slot.retired || slot.parent != b.tree.root {
		t.Fatalf("expected live fallback slot parented at root, got %+v", slot)
	}
	if _, inNodes := b.tree.nodes[slot.key]; inNodes {
		t.Fatal("fallback slot must not enter b.tree.nodes")
	}
	if len(b.tree.root.children) != 1 || b.tree.root.children[0].key.id != "btn1" {
		t.Fatalf("fallback slot polluted root.children: %+v", b.tree.root.children)
	}
	if slot.props.name != "Saved" || slot.props.liveSetting != uiaLiveSettingAssertive {
		t.Fatalf("unexpected fallback final props: %+v", slot.props)
	}

	// Verify symmetric RawView navigation through uiaBridgeNode.navigate.
	btn1 := b.tree.nodes[uiaNodeKey{id: "btn1"}]
	rootNode := &uiaBridgeNode{bridge: b, rec: b.tree.root}
	btnNode := &uiaBridgeNode{bridge: b, rec: btn1}
	slotNode := &uiaBridgeNode{bridge: b, rec: slot}

	var got uintptr
	if hr := rootNode.navigate(uiaNavLastChild, &got); hr != 0 || uiaNodeBase(got, uiaSlotFragment) != slot.comBase {
		t.Fatalf("root LastChild hr=%#x got=%#x want=%#x", hr, got, slot.comBase)
	}
	uiaNodeReleaseBase(uiaNodeBase(got, uiaSlotFragment))
	if hr := btnNode.navigate(uiaNavNextSibling, &got); hr != 0 || uiaNodeBase(got, uiaSlotFragment) != slot.comBase {
		t.Fatalf("btn1 NextSibling hr=%#x got=%#x want=%#x", hr, got, slot.comBase)
	}
	uiaNodeReleaseBase(uiaNodeBase(got, uiaSlotFragment))
	if hr := slotNode.navigate(uiaNavPreviousSibling, &got); hr != 0 || uiaNodeBase(got, uiaSlotFragment) != btn1.comBase {
		t.Fatalf("slot PreviousSibling hr=%#x got=%#x want=%#x", hr, got, btn1.comBase)
	}
	uiaNodeReleaseBase(uiaNodeBase(got, uiaSlotFragment))
	if hr := slotNode.navigate(uiaNavParent, &got); hr != 0 || uiaNodeBase(got, uiaSlotFragment) != b.tree.root.comBase {
		t.Fatalf("slot Parent hr=%#x got=%#x want=%#x", hr, got, b.tree.root.comBase)
	}
	uiaNodeReleaseBase(uiaNodeBase(got, uiaSlotFragment))

	// Live fallback slot rejects SetFocus and never claims keyboard focus.
	if hr := slotNode.fragmentSetFocus(); hr != uiaEInvalidOperation {
		t.Fatalf("live fallback fragmentSetFocus hr = %#x, want UIA_E_INVALIDOPERATION", hr)
	}
	savedFocusKey := b.tree.focusKey
	b.tree.focusKey = slot.key
	var focusVar uiaVariant
	if hr := slotNode.propertyValue(uiaPropHasKeyboardFocus, &focusVar); hr != 0 || focusVar.vt != uiaVariantTypeBool || focusVar.data[0] != 0 {
		b.tree.focusKey = savedFocusKey
		t.Fatalf("fallback HasKeyboardFocus hr=%#x var=%+v, want false", hr, focusVar)
	}
	b.tree.focusKey = savedFocusKey

	// ClearAnnouncements retires slot immediately into a tombstone before flush,
	// and queues ChildRemoved ahead of existing eventQueue entries.
	slotBase := slot.comBase
	slotObj := *(*uiaNodeCOM)(addrPointer(slotBase))
	slotRID := slot.runtimeID
	b.eventQueue = append(b.eventQueue, uiaQueuedEvent{
		kind:            uiaEventAutomation,
		eventID:         uiaEventIDInvokeInvoked,
		sender:          btn1,
		senderRuntimeID: btn1.runtimeID,
	})
	var retireOrder []string
	uiaAnnounceRaiseStructFn = func(base uintptr, ev uiaQueuedEvent) {
		if ev.structKind == uiaStructChildRemoved && ev.removedRID == slotRID && len(b.eventQueue) == 1 {
			retireOrder = append(retireOrder, "ChildRemovedBeforeEventQueue")
		}
		raiseUIAStructureChangedEvent(base, ev)
	}
	b.ClearAnnouncements()
	if b.announce.liveFallbackSlot != nil || b.announce.pendingRemovedRID != slotRID || !b.Pending() {
		t.Fatalf("ClearAnnouncements state unexpected: slot=%v pendingRID=%d pending=%v",
			b.announce.liveFallbackSlot, b.announce.pendingRemovedRID, b.Pending())
	}
	if len(b.eventQueue) != 1 {
		t.Fatalf("ClearAnnouncements touched eventQueue: len=%d", len(b.eventQueue))
	}
	tombHandler, ok := uiaNodePool.getWithGen(int(slotObj.slot), slotObj.gen)
	if !ok {
		t.Fatal("expected tombstone in pool immediately after ClearAnnouncements")
	}
	var tombNav uintptr
	if hr := tombHandler.navigate(uiaNavParent, &tombNav); hr != 0 || tombNav != 0 {
		t.Fatalf("tombstone Navigate(Parent) = (%#x, %#x), want (0, 0)", hr, tombNav)
	}
	if hr := tombHandler.navigate(uiaNavPreviousSibling, &tombNav); hr != 0 || tombNav != 0 {
		t.Fatalf("tombstone Navigate(PreviousSibling) = (%#x, %#x), want (0, 0)", hr, tombNav)
	}
	var tombName uiaVariant
	if hr := tombHandler.propertyValue(uiaPropName, &tombName); hr != hrUIAElementNotAvailable {
		t.Fatalf("tombstone propertyValue(Name) hr = %#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if hr := tombHandler.fragmentSetFocus(); hr != hrUIAElementNotAvailable {
		t.Fatalf("tombstone fragmentSetFocus hr = %#x, want ELEMENTNOTAVAILABLE", hr)
	}

	p.axFlushPosted = false
	p.flushAccessibility()
	if !slices.Equal(retireOrder, []string{"ChildRemovedBeforeEventQueue"}) {
		t.Fatalf("retireOrder = %v, want ChildRemovedBeforeEventQueue", retireOrder)
	}
	if b.announce.pendingRemovedRID != 0 || b.Pending() {
		t.Fatalf("expected retired state drained after flush: rid=%d pending=%v", b.announce.pendingRemovedRID, b.Pending())
	}

	// Re-create fallback slot and close directly to verify Close retires slot before tree.root.
	if res := w.Announce("BeforeClose", false); res != platform.AnnounceDelivered {
		t.Fatalf("BeforeClose Announce = %v", res)
	}
	p.axFlushPosted = false
	p.flushAccessibility()
	slot2 := b.announce.liveFallbackSlot
	if slot2 == nil || slot2.comBase == 0 {
		t.Fatal("expected second fallback slot before Close")
	}
	slot2Obj := *(*uiaNodeCOM)(addrPointer(slot2.comBase))
	w.Close()
	if h, ok := uiaNodePool.getWithGen(int(slot2Obj.slot), slot2Obj.gen); !ok {
		t.Fatal("expected retired tombstone in pool before disconnect drain")
	} else if rn, isRetired := h.(*uiaRetiredNode); !isRetired || rn.rootBase == 0 {
		t.Fatalf("fallback tombstone missing live rootBase: %T %+v", h, rn)
	}

	p.flushPendingDestroys()
	p.flushAccessibility()
	uiaDrainPools(t)
	stop()
	uiaAssertPoolsEmpty(t)
}

func TestWin32UIAStage4AFallback1703StepReentrancy(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	newHarness := func(t *testing.T) (*plat, *window, *uiaBridge, func()) {
		t.Helper()
		uiaClientsListening = func() bool { return true }
		uiaNotificationEventAvailableFn = func() bool { return false }
		uiaAnnounceRaiseStructFn = nil
		uiaAnnounceRaisePropFn = nil
		uiaAnnounceRaiseAutoFn = nil
		p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "Stage4A Reentry", Width: 240, Height: 160}, &recorder{})
		installSkipDisconnectAllGuard(t, p)
		w.hidden = false
		if err := triggerRealWMGetObject(w.hwnd); err != nil {
			stop()
			t.Fatalf("real WM_GETOBJECT(-25) failed: %v", err)
		}
		b := w.ax.adapter.(*uiaBridge)
		t.Cleanup(stop)
		return p, w, b, func() {
			uiaDrainPools(t)
			stop()
			uiaAssertPoolsEmpty(t)
		}
	}

	t.Cleanup(func() {
		uiaNotificationEventAvailableFn = nil
		uiaAnnounceRaiseStructFn = nil
		uiaAnnounceRaisePropFn = nil
		uiaAnnounceRaiseAutoFn = nil
	})

	// Case 1: Hide during Attach stops EmitName/EmitLive/EmitRegion and retires slot.
	t.Run("HideDuringAttach", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		prevListen := uiaClientsListening
		t.Cleanup(func() { uiaClientsListening = prevListen })
		p, w, b, cleanup := newHarness(t)
		defer cleanup()
		var propOrAuto int
		uiaAnnounceRaiseStructFn = func(_ uintptr, ev uiaQueuedEvent) {
			if ev.structKind == uiaStructChildAdded {
				w.hidden = true
				w.clearAccessibilityAnnouncements()
			}
		}
		uiaAnnounceRaisePropFn = func(uintptr, int32, uiaPropValue, uiaPropValue) { propOrAuto++ }
		uiaAnnounceRaiseAutoFn = func(uintptr, int32) { propOrAuto++ }
		if res := w.Announce("HiddenMsg", false); res != platform.AnnounceDelivered {
			t.Fatalf("Announce = %v", res)
		}
		p.axFlushPosted = false
		p.flushAccessibility()
		if propOrAuto != 0 || b.announce.liveFallbackSlot != nil || b.Pending() {
			t.Fatalf("HideDuringAttach leaked outbound calls: propOrAuto=%d slot=%v pending=%v",
				propOrAuto, b.announce.liveFallbackSlot, b.Pending())
		}
		w.Close()
		p.flushPendingDestroys()
		p.flushAccessibility()
	})

	// Case 2: ClearAnnouncements + Announce("C") during ClearName of duplicate "B".
	t.Run("ClearAndReannounceDuringClearName", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		prevListen := uiaClientsListening
		t.Cleanup(func() { uiaClientsListening = prevListen })
		p, w, b, cleanup := newHarness(t)
		defer cleanup()
		var steps []string
		uiaAnnounceRaiseStructFn = func(uintptr, uiaQueuedEvent) {}
		uiaAnnounceRaisePropFn = func(_ uintptr, propID int32, _ uiaPropValue, newVal uiaPropValue) {
			switch propID {
			case uiaPropName:
				if newVal.kind == uiaPropEmpty {
					steps = append(steps, "ClearName")
					b.ClearAnnouncements()
					_ = w.Announce("C", false)
				} else {
					steps = append(steps, "EmitName:"+newVal.str)
				}
			case uiaPropLiveSetting:
				if newVal.i4 == uiaLiveSettingOff {
					steps = append(steps, "ClearLive")
				} else {
					steps = append(steps, "EmitLive")
				}
			}
		}
		uiaAnnounceRaiseAutoFn = func(_ uintptr, eventID int32) {
			if eventID == uiaEventIDLiveRegionChanged {
				steps = append(steps, "EmitRegion:"+b.announce.lastFallbackMsg)
			}
		}
		_ = w.Announce("B", false)
		p.axFlushPosted = false
		p.flushAccessibility()
		steps = nil
		_ = w.Announce("B", true)
		p.axFlushPosted = false
		p.flushAccessibility()
		want := []string{"ClearName", "EmitName:C", "EmitLive", "EmitRegion:C"}
		if !slices.Equal(steps, want) {
			t.Fatalf("steps = %v, want %v", steps, want)
		}
		w.Close()
		p.flushPendingDestroys()
		p.flushAccessibility()
	})

	// Case 3: Listener disconnects during EmitName aborts EmitLive/EmitRegion and retires slot.
	t.Run("ListenerDroppedDuringEmitName", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		prevListen := uiaClientsListening
		t.Cleanup(func() { uiaClientsListening = prevListen })
		p, w, b, cleanup := newHarness(t)
		defer cleanup()
		var extra int
		uiaAnnounceRaiseStructFn = func(uintptr, uiaQueuedEvent) {}
		uiaAnnounceRaisePropFn = func(_ uintptr, propID int32, _ uiaPropValue, _ uiaPropValue) {
			if propID == uiaPropName {
				uiaClientsListening = func() bool { return false }
				return
			}
			extra++
		}
		uiaAnnounceRaiseAutoFn = func(uintptr, int32) { extra++ }
		_ = w.Announce("Drop", false)
		p.axFlushPosted = false
		p.flushAccessibility()
		if extra != 0 || b.announce.liveFallbackSlot != nil || b.Pending() {
			t.Fatalf("ListenerDropped leaked calls: extra=%d slot=%v pending=%v",
				extra, b.announce.liveFallbackSlot, b.Pending())
		}
		w.Close()
		p.flushPendingDestroys()
		p.flushAccessibility()
	})

	// Case 4: InSendMessageEx toggles true during ClearLive, pauses cleanly, and resumes once.
	t.Run("InSendMessageDuringClearLive", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		prevListen := uiaClientsListening
		t.Cleanup(func() { uiaClientsListening = prevListen })
		p, w, b, cleanup := newHarness(t)
		defer cleanup()
		var steps []string
		uiaAnnounceRaiseStructFn = func(uintptr, uiaQueuedEvent) {}
		uiaAnnounceRaisePropFn = func(_ uintptr, propID int32, _ uiaPropValue, newVal uiaPropValue) {
			if propID == uiaPropLiveSetting && newVal.i4 == uiaLiveSettingOff {
				steps = append(steps, "ClearLive")
				p.uia.inSendMessage = func() bool { return true }
			} else if propID == uiaPropName && newVal.kind == uiaPropBSTR {
				steps = append(steps, "EmitName:"+newVal.str)
			} else if propID == uiaPropLiveSetting {
				steps = append(steps, "EmitLive")
			}
		}
		uiaAnnounceRaiseAutoFn = func(_ uintptr, eventID int32) {
			if eventID == uiaEventIDLiveRegionChanged {
				steps = append(steps, "EmitRegion:"+b.announce.lastFallbackMsg)
			}
		}
		_ = w.Announce("Repeat", false)
		p.axFlushPosted = false
		p.flushAccessibility()
		steps = nil
		var retried bool
		p.uia.scheduleRetry = func(uint64) { retried = true }
		_ = w.Announce("Repeat", true)
		p.axFlushPosted = false
		p.flushAccessibility()
		if !slices.Equal(steps, []string{"ClearLive"}) || !retried || !b.Pending() {
			t.Fatalf("expected pause after ClearLive: steps=%v retried=%v pending=%v", steps, retried, b.Pending())
		}
		p.uia.inSendMessage = nil
		p.uia.scheduleRetry = nil
		p.clearUIARetry()
		p.axFlushPosted = false
		p.flushAccessibility()
		want := []string{"ClearLive", "EmitName:Repeat", "EmitLive", "EmitRegion:Repeat"}
		if !slices.Equal(steps, want) {
			t.Fatalf("resumed steps = %v, want %v", steps, want)
		}
		w.Close()
		p.flushPendingDestroys()
		p.flushAccessibility()
	})
}

func TestWin32UIAStage4APlaceholderSetRootNilAndENotImplFallback(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	prevAvail := uiaNotificationEventAvailableFn
	prevRaise := uiaRaiseNotificationEventFn
	prevStruct := uiaAnnounceRaiseStructFn
	prevProp := uiaAnnounceRaisePropFn
	prevAuto := uiaAnnounceRaiseAutoFn
	t.Cleanup(func() {
		uiaClientsListening = prevListen
		uiaNotificationEventAvailableFn = prevAvail
		uiaRaiseNotificationEventFn = prevRaise
		uiaAnnounceRaiseStructFn = prevStruct
		uiaAnnounceRaisePropFn = prevProp
		uiaAnnounceRaiseAutoFn = prevAuto
	})
	uiaClientsListening = func() bool { return true }
	uiaNotificationEventAvailableFn = func() bool { return true }
	var primaryCalls int
	uiaRaiseNotificationEventFn = func(uintptr, int32, int32, string, string) uint32 {
		primaryCalls++
		return uiaENotImpl
	}
	var regions []string
	uiaAnnounceRaiseStructFn = func(uintptr, uiaQueuedEvent) {}
	uiaAnnounceRaisePropFn = func(uintptr, int32, uiaPropValue, uiaPropValue) {}
	var bRef *uiaBridge
	uiaAnnounceRaiseAutoFn = func(_ uintptr, eventID int32) {
		if eventID == uiaEventIDLiveRegionChanged && bRef != nil {
			regions = append(regions, bRef.announce.lastFallbackMsg)
		}
	}

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "Stage4A E_NOTIMPL", Width: 300, Height: 200}, &recorder{})
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	b := w.ax.adapter.(*uiaBridge)
	bRef = b
	w.hidden = false
	p.enterUI()
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("real WM_GETOBJECT(-25) failed: %v", err)
	}
	if b.state != uiaBridgePlaceholder {
		t.Fatalf("expected Placeholder, got %d", b.state)
	}
	if res := w.Announce("FallbackMsg", false); res != platform.AnnounceDelivered {
		t.Fatalf("Announce = %v", res)
	}
	p.leaveUI()

	// Flushing while still Placeholder triggers E_NOTIMPL -> forceFallback=true -> 1703 slot delivery without losing msg.
	p.axFlushPosted = false
	p.flushAccessibility()
	if primaryCalls != 1 || !b.announce.forceFallback || !slices.Equal(regions, []string{"FallbackMsg"}) {
		t.Fatalf("E_NOTIMPL fallback unexpected: primary=%d force=%v regions=%v",
			primaryCalls, b.announce.forceFallback, regions)
	}

	// Promote Placeholder -> Active with SetRoot and then clear via SetRoot(nil),
	// verifying the trailing fallback slot stays symmetric at root.
	w.SetAccessibility(&platform.AXNode{ID: "win", Role: "window", W: 300, H: 200, Checked: -1})
	p.axFlushPosted = false
	p.flushAccessibility()
	if b.state != uiaBridgeActive || b.announce.liveFallbackSlot == nil {
		t.Fatalf("expected Active with fallback slot, got state=%d slot=%v", b.state, b.announce.liveFallbackSlot)
	}
	w.SetAccessibility(nil)
	p.axFlushPosted = false
	p.flushAccessibility()
	slot := b.announce.liveFallbackSlot
	if got := b.navigateRecord(b.tree.root, uiaNavFirstChild); got != slot {
		t.Fatalf("SetRoot(nil) root.FirstChild = %v, want slot", got)
	}
	if got := b.navigateRecord(b.tree.root, uiaNavLastChild); got != slot {
		t.Fatalf("SetRoot(nil) root.LastChild = %v, want slot", got)
	}
	if got := b.navigateRecord(slot, uiaNavParent); got != b.tree.root {
		t.Fatalf("SetRoot(nil) slot.Parent = %v, want root", got)
	}
	// Second announcement skips primary API completely because forceFallback is sticky.
	_ = w.Announce("Second", false)
	p.axFlushPosted = false
	p.flushAccessibility()
	if primaryCalls != 1 || !slices.Equal(regions, []string{"FallbackMsg", "Second"}) {
		t.Fatalf("sticky forceFallback unexpected: primary=%d regions=%v", primaryCalls, regions)
	}

	w.Close()
	p.flushPendingDestroys()
	p.flushAccessibility()
	uiaDrainPools(t)
	stop()
	uiaAssertPoolsEmpty(t)
}

func TestWin32UIAStage4APrimaryReentrancyAndENotImpl(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")
	newHarness := func(t *testing.T) (*plat, *window, *uiaBridge, func()) {
		t.Helper()
		prevListen := uiaClientsListening
		prevAvail := uiaNotificationEventAvailableFn
		prevRaise := uiaRaiseNotificationEventFn
		prevStruct := uiaAnnounceRaiseStructFn
		prevProp := uiaAnnounceRaisePropFn
		prevAuto := uiaAnnounceRaiseAutoFn
		t.Cleanup(func() {
			uiaClientsListening = prevListen
			uiaNotificationEventAvailableFn = prevAvail
			uiaRaiseNotificationEventFn = prevRaise
			uiaAnnounceRaiseStructFn = prevStruct
			uiaAnnounceRaisePropFn = prevProp
			uiaAnnounceRaiseAutoFn = prevAuto
		})
		uiaClientsListening = func() bool { return true }
		uiaNotificationEventAvailableFn = func() bool { return true }
		uiaAnnounceRaiseStructFn = func(uintptr, uiaQueuedEvent) {}
		uiaAnnounceRaisePropFn = func(uintptr, int32, uiaPropValue, uiaPropValue) {}
		uiaAnnounceRaiseAutoFn = func(uintptr, int32) {}

		p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "Stage4A PrimaryReentry", Width: 240, Height: 160}, &recorder{})
		installSkipDisconnectAllGuard(t, p)
		w.hidden = false
		if err := triggerRealWMGetObject(w.hwnd); err != nil {
			stop()
			t.Fatalf("real WM_GETOBJECT(-25) failed: %v", err)
		}
		t.Cleanup(stop)
		return p, w, w.ax.adapter.(*uiaBridge), func() {
			uiaDrainPools(t)
			stop()
			uiaAssertPoolsEmpty(t)
		}
	}

	// Case 1: ClearAnnouncements + Announce("C") re-entering during S_OK keeps "C".
	t.Run("ClearAndReannounceDuringPrimarySuccess", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p, w, _, cleanup := newHarness(t)
		defer cleanup()
		var sent []string
		uiaRaiseNotificationEventFn = func(_ uintptr, _, _ int32, msg, _ string) uint32 {
			sent = append(sent, msg)
			if msg == "A" {
				w.clearAccessibilityAnnouncements()
				if res := w.Announce("C", false); res != platform.AnnounceDelivered {
					t.Errorf("re-entrant Announce(C) = %v", res)
				}
			}
			return 0
		}
		if res := w.Announce("A", false); res != platform.AnnounceDelivered {
			t.Fatalf("Announce(A) = %v", res)
		}
		p.axFlushPosted = false
		p.flushAccessibility()
		want := []string{"A", "C"}
		if !slices.Equal(sent, want) {
			t.Fatalf("primary sent = %v, want %v", sent, want)
		}
		w.Close()
		p.flushPendingDestroys()
		p.flushAccessibility()
	})

	// Case 2: ClearAnnouncements during E_NOTIMPL on an already-empty queue bumps
	// clearGen so the popped item is not resurrected into the 1703 fallback.
	t.Run("ClearDuringPrimaryENotImpl", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p, w, b, cleanup := newHarness(t)
		defer cleanup()
		var primaryCalls, fallbackCalls int
		uiaRaiseNotificationEventFn = func(_ uintptr, _, _ int32, _, _ string) uint32 {
			primaryCalls++
			w.clearAccessibilityAnnouncements()
			return uiaENotImpl
		}
		uiaAnnounceRaiseAutoFn = func(_ uintptr, eventID int32) {
			if eventID == uiaEventIDLiveRegionChanged {
				fallbackCalls++
			}
		}
		if res := w.Announce("Stale", false); res != platform.AnnounceDelivered {
			t.Fatalf("Announce(Stale) = %v", res)
		}
		p.axFlushPosted = false
		p.flushAccessibility()
		if primaryCalls != 1 || fallbackCalls != 0 || !b.announce.forceFallback || b.Pending() {
			t.Fatalf("ClearDuringPrimaryENotImpl unexpected: primary=%d fallback=%d force=%v pending=%v",
				primaryCalls, fallbackCalls, b.announce.forceFallback, b.Pending())
		}
		w.Close()
		p.flushPendingDestroys()
		p.flushAccessibility()
	})

	// Case 3: E_NOTIMPL without ClearAnnouncements pushes the item back ahead of
	// queued announcements and delivers both in order via the 1703 fallback slot.
	t.Run("ENotImplWithoutClearRequeuesFront", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p, w, b, cleanup := newHarness(t)
		defer cleanup()
		var availCalls, primaryCalls int
		var regions []string
		uiaNotificationEventAvailableFn = func() bool {
			availCalls++
			return true
		}
		uiaRaiseNotificationEventFn = func(_ uintptr, _, _ int32, _, _ string) uint32 {
			primaryCalls++
			return uiaENotImpl
		}
		uiaAnnounceRaiseAutoFn = func(_ uintptr, eventID int32) {
			if eventID == uiaEventIDLiveRegionChanged {
				regions = append(regions, b.announce.lastFallbackMsg)
			}
		}
		if res := w.Announce("A", false); res != platform.AnnounceDelivered {
			t.Fatalf("Announce(A) = %v", res)
		}
		if res := w.Announce("B", false); res != platform.AnnounceDelivered {
			t.Fatalf("Announce(B) = %v", res)
		}
		p.axFlushPosted = false
		p.flushAccessibility()
		want := []string{"A", "B"}
		if availCalls != 1 || primaryCalls != 1 || !b.announce.forceFallback || !slices.Equal(regions, want) {
			t.Fatalf("ENotImplWithoutClearRequeuesFront unexpected: avail=%d primary=%d force=%v regions=%v want=%v",
				availCalls, primaryCalls, b.announce.forceFallback, regions, want)
		}
		// Subsequent flush after forceFallback=true must short-circuit before probing availability.
		if res := w.Announce("C", false); res != platform.AnnounceDelivered {
			t.Fatalf("Announce(C) = %v", res)
		}
		p.axFlushPosted = false
		p.flushAccessibility()
		if availCalls != 1 || primaryCalls != 1 || !slices.Equal(regions, []string{"A", "B", "C"}) {
			t.Fatalf("sticky forceFallback failed to short-circuit probe: avail=%d primary=%d regions=%v",
				availCalls, primaryCalls, regions)
		}
		w.Close()
		p.flushPendingDestroys()
		p.flushAccessibility()
	})
}
