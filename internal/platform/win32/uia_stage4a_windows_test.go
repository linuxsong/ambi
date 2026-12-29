//go:build windows && (amd64 || arm64)

package win32

import (
	"runtime"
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
	uiaNotificationEventAvailableFn = func() bool { return false }
	t.Cleanup(func() { uiaNotificationEventAvailableFn = prevAvail })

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

	// Enqueue duplicate announcement to cover attach -> emit -> clear -> emit.
	if res := w.Announce("Saved", false); res != platform.AnnounceDelivered {
		t.Fatalf("first 1703 Announce = %v", res)
	}
	if res := w.Announce("Saved", true); res != platform.AnnounceDelivered {
		t.Fatalf("second 1703 Announce = %v", res)
	}
	p.axFlushPosted = false
	p.flushAccessibility()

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

	// Fallback slot must never claim keyboard focus even if focusKey happens to match.
	savedFocusKey := b.tree.focusKey
	b.tree.focusKey = slot.key
	var focusVar uiaVariant
	if hr := slotNode.propertyValue(uiaPropHasKeyboardFocus, &focusVar); hr != 0 || focusVar.vt != uiaVariantTypeBool || focusVar.data[0] != 0 {
		b.tree.focusKey = savedFocusKey
		t.Fatalf("fallback HasKeyboardFocus hr=%#x var=%+v, want false", hr, focusVar)
	}
	b.tree.focusKey = savedFocusKey

	// ClearAnnouncements drops only announcements and retires the slot, leaving eventQueue intact.
	b.eventQueue = append(b.eventQueue, uiaQueuedEvent{
		kind:            uiaEventAutomation,
		eventID:         uiaEventIDInvokeInvoked,
		sender:          btn1,
		senderRuntimeID: btn1.runtimeID,
	})
	b.ClearAnnouncements()
	if len(b.eventQueue) != 1 {
		t.Fatalf("ClearAnnouncements touched eventQueue: len=%d", len(b.eventQueue))
	}
	if !b.Pending() {
		t.Fatal("Pending() must stay true while fallback retirement is queued")
	}
	p.axFlushPosted = false
	p.flushAccessibility()
	if b.announce.liveFallbackSlot != nil || b.Pending() {
		t.Fatalf("expected fallback slot retired after flush: slot=%v pending=%v", b.announce.liveFallbackSlot, b.Pending())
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
	slot2Base := slot2.comBase
	slot2Obj := *(*uiaNodeCOM)(addrPointer(slot2Base))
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
