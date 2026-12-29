//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestAnnouncementDirectAndFallbackLifecycle(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	clientConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	sigCh := make(chan *dbus.Signal, 128)
	clientConn.Signal(sigCh)
	defer clientConn.RemoveSignal(sigCh)
	if err := clientConn.AddMatchSignal(dbus.WithMatchInterface(cacheIface)); err != nil {
		t.Fatal(err)
	}
	if err := clientConn.AddMatchSignal(dbus.WithMatchInterface(eventObjectIface)); err != nil {
		t.Fatal(err)
	}

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
	})
	posted := make(chan func(), 128)
	post := func(fn func()) { posted <- fn }
	drainPosted := func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	}
	drainSignals := func() []*dbus.Signal {
		var out []*dbus.Signal
		for {
			select {
			case s := <-sigCh:
				out = append(out, s)
			default:
				return out
			}
		}
	}

	w := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w.Close()
	w.SetFocused(true)
	w.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "AnnWin", W: 200, H: 100, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Body", X: 5, Y: 5, W: 50, H: 20, Checked: -1},
		},
	})

	// 1) Start Active with HasAnnounceListener=false -> fallback high-bit Status slot.
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: false,
	})
	waitUntil(t, "w active without announce listener", func() bool {
		drainPosted()
		active, _, _ := mgr.windowTarget(w.winID)
		return active && w.Publishes()
	})
	w.Update()
	waitUntil(t, "initial cache ready", func() bool {
		for _, s := range drainSignals() {
			if s.Name == cacheIface+".AddAccessible" {
				return true
			}
		}
		return false
	})
	drainSignals()

	// Empty / invalid-only announcements are ignored.
	w.Announce("", false)
	w.Announce("\x00", false)
	if w.fallbackAnnounce.attached || len(w.announceQueue) != 0 {
		t.Fatalf("empty announcements mutated state: fallback=%+v queue=%v", w.fallbackAnnounce, w.announceQueue)
	}

	w.Announce("Saved", false)
	slotID := w.fallbackAnnounce.slotID
	if !w.fallbackAnnounce.attached || slotID < fallbackSlotBase {
		t.Fatalf("fallback slot invalid: attached=%v slotID=%d base=%d", w.fallbackAnnounce.attached, slotID, fallbackSlotBase)
	}
	// Verify GNOME Orca requirement: fallback Status node carries StateShowing while keeping zero extents.
	slotSnap := mgr.snapshot.Load().windows[w.winEpoch].nodes[slotID]
	if slotSnap == nil || !nodeHasState(slotSnap.states, StateShowing) || slotSnap.windowRect != (rectI32{}) {
		t.Fatalf("fallback slot states/rect invalid: %+v", slotSnap)
	}
	var sawSlotAdd bool
	waitUntil(t, "fallback slot AddAccessible", func() bool {
		for _, s := range drainSignals() {
			if s.Name == cacheIface+".AddAccessible" {
				sawSlotAdd = true
			}
			if s.Name == eventObjectIface+".Announcement" {
				t.Fatalf("unexpected direct Announcement while HasAnnounceListener=false: %+v", s)
			}
		}
		return sawSlotAdd
	})

	// Repeat identical message back-to-back: two-frame clear ("") then re-announce ("Saved")
	// MUST both be delivered without coalescing away the clear frame.
	w.Announce("Saved", true)
	drainPosted()
	var propNames []string
	waitUntil(t, "fallback two-frame clear then re-announce", func() bool {
		for _, s := range drainSignals() {
			if s.Name == eventObjectIface+".PropertyChange" && len(s.Body) >= 4 && s.Body[0] == "accessible-name" {
				v, _ := s.Body[3].(dbus.Variant)
				str, _ := v.Value().(string)
				propNames = append(propNames, str)
			}
		}
		return len(propNames) >= 2
	})
	if propNames[0] != "" || propNames[1] != "Saved" {
		t.Fatalf("fallback repeat sequence = %v, want ['', 'Saved']", propNames)
	}
	if w.fallbackAnnounce.slotID != slotID || w.fallbackAnnounce.liveMode != "assertive" {
		t.Fatalf("fallback state after assertive repeat = %+v", w.fallbackAnnounce)
	}

	// 2) Listener comes online: fallback slot must be detached automatically via syncFromManager.
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: true,
	})
	var sawSlotRemove bool
	waitUntil(t, "fallback slot removed when listener online", func() bool {
		drainPosted()
		for _, s := range drainSignals() {
			if s.Name == cacheIface+".RemoveAccessible" {
				sawSlotRemove = true
			}
		}
		return sawSlotRemove && !w.fallbackAnnounce.attached
	})

	// 3) Main path direct Event.Object.Announcement (polite=1, assertive=2).
	w.Announce("Polite note", false)
	w.Announce("Urgent note", true)
	var gotPolite, gotAssertive bool
	waitUntil(t, "direct Announcements received", func() bool {
		for _, s := range drainSignals() {
			if s.Name != eventObjectIface+".Announcement" || len(s.Body) != 5 {
				continue
			}
			pol, _ := s.Body[1].(int32)
			v, _ := s.Body[3].(dbus.Variant)
			msg, _ := v.Value().(string)
			if pol == int32(LivePolite) && msg == "Polite note" {
				gotPolite = true
			}
			if pol == int32(LiveAssertive) && msg == "Urgent note" {
				gotAssertive = true
			}
		}
		return gotPolite && gotAssertive
	})
	if w.fallbackAnnounce.attached {
		t.Fatal("fallback slot mounted on direct announcement path")
	}

	// 4) ClearAnnouncements detaches fallback slot immediately when listener goes offline.
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: false,
	})
	waitUntil(t, "hasAnnounceListener=false", func() bool {
		return !mgr.hasAnnounceListener.Load()
	})
	w.Announce("Temp", false)
	if !w.fallbackAnnounce.attached {
		t.Fatal("expected fallback slot attached")
	}
	w.ClearAnnouncements()
	if w.fallbackAnnounce.attached || len(w.announceQueue) != 0 {
		t.Fatalf("ClearAnnouncements did not reset state: fallback=%+v queue=%v", w.fallbackAnnounce, w.announceQueue)
	}
	// ClearAnnouncements while dirty marks dirty without premature publish.
	w.Announce("Temp2", false)
	if !w.fallbackAnnounce.attached {
		t.Fatal("expected second fallback slot attached")
	}
	w.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "AnnDirty", W: 200, H: 100, Checked: -1})
	w.ClearAnnouncements()
	if !w.dirty || w.fallbackAnnounce.attached {
		t.Fatalf("ClearAnnouncements while dirty = (dirty:%v attached:%v)", w.dirty, w.fallbackAnnounce.attached)
	}
	w.Update()

	// Listener coming online while dirty (wasDirty == true) must NOT preemptively
	// publish newRoot in syncFromManager; Update() flushes newRoot and detaches slot together.
	drainPosted()
	w.Announce("MountedBeforeDirty", false)
	if !w.fallbackAnnounce.attached {
		t.Fatal("expected fallback slot mounted before dirty listener transition")
	}
	prevSnap := mgr.snapshot.Load()
	w.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "AnnListenerWhileDirty", W: 200, H: 100, Checked: -1})
	if !w.dirty {
		t.Fatal("expected w.dirty=true after SetRoot")
	}
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: true,
	})
	waitUntil(t, "hasAnnounceListener=true while dirty", mgr.hasAnnounceListener.Load)
	waitUntil(t, "postSyncAll queued while dirty", func() bool { return len(posted) > 0 })
	drainPosted()
	if !w.dirty || !w.fallbackAnnounce.attached || mgr.snapshot.Load() != prevSnap {
		t.Fatalf("syncFromManager preemptively published while dirty: dirty=%v attached=%v snapChanged=%v",
			w.dirty, w.fallbackAnnounce.attached, mgr.snapshot.Load() != prevSnap)
	}
	w.Update()
	if w.dirty || w.fallbackAnnounce.attached {
		t.Fatalf("Update did not publish newRoot and detach fallback: dirty=%v attached=%v", w.dirty, w.fallbackAnnounce.attached)
	}
	wsAfter := mgr.snapshot.Load().windows[w.winEpoch]
	if wsAfter == nil || wsAfter.nodes[wsAfter.rootID].name != "AnnListenerWhileDirty" {
		t.Fatalf("snapshot missing newRoot after Update: %+v", wsAfter)
	}
	// Verify Update() falls back to publishCurrentTree() when hasAnnounceListener flipped false
	// with a queued item on a non-dirty adapter.
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: false,
	})
	waitUntil(t, "hasAnnounceListener=false for fallback Update", func() bool { return !mgr.hasAnnounceListener.Load() })
	w.enqueueAnnounceItem(announceItem{message: "FallbackFromUpdate", assertive: false})
	w.Update()
	if !w.fallbackAnnounce.attached || w.fallbackAnnounce.publishedMsg != "FallbackFromUpdate" {
		t.Fatalf("Update did not fall back to Status slot: %+v", w.fallbackAnnounce)
	}
	w.ClearAnnouncements()

	// 5) Dirty tree defers direct Announcement until Update() completes (phase 9 ordering).
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: true,
	})
	waitUntil(t, "hasAnnounceListener=true again", mgr.hasAnnounceListener.Load)
	drainPosted()
	drainSignals()
	w.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "AnnWin2", W: 200, H: 100, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "lbl", Role: "statictext", Label: "Body2", X: 5, Y: 5, W: 50, H: 20, Checked: -1},
		},
	})
	w.Announce("AfterRename", false)
	if len(w.announceQueue) != 1 {
		t.Fatalf("expected announcement deferred while dirty, queue=%v", w.announceQueue)
	}
	w.Update()
	var sawRename, sawAnnAfter bool
	waitUntil(t, "rename precedes Announcement", func() bool {
		for _, s := range drainSignals() {
			if s.Name == eventObjectIface+".PropertyChange" && len(s.Body) >= 4 && s.Body[0] == "accessible-name" {
				if v, ok := s.Body[3].(dbus.Variant); ok && v.Value() == "AnnWin2" {
					sawRename = true
				}
			}
			if s.Name == eventObjectIface+".Announcement" && len(s.Body) == 5 {
				if v, ok := s.Body[3].(dbus.Variant); ok && v.Value() == "AfterRename" {
					if !sawRename {
						t.Fatalf("Announcement fired before window PropertyChange")
					}
					sawAnnAfter = true
				}
			}
		}
		return sawRename && sawAnnAfter
	})

	// 6) Active -> Pending clears queue immediately; SetRoot(nil) rejects new Announce.
	w.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "AnnWin3", W: 200, H: 100, Checked: -1})
	w.Announce("PendingDrop", false)
	if len(w.announceQueue) != 1 {
		t.Fatalf("expected queued item before SetRoot(nil)")
	}
	w.SetRoot(nil)
	if len(w.announceQueue) != 0 || w.fallbackAnnounce.attached {
		t.Fatalf("SetRoot(nil) did not clear announcements")
	}
	w.Announce("IgnoredWhenRootNil", false)
	if len(w.announceQueue) != 0 || w.fallbackAnnounce.attached {
		t.Fatalf("Announce while root==nil mutated state: queue=%v fallback=%+v", w.announceQueue, w.fallbackAnnounce)
	}
	// 7) announceQueue stays strictly bounded by mgr.orderedCap (drops oldest).
	w.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "AnnBound", W: 200, H: 100, Checked: -1})
	for i := range mgr.orderedCap + 10 {
		w.Announce(string(rune('A'+(i%26))), false)
	}
	if len(w.announceQueue) != mgr.orderedCap {
		t.Fatalf("announceQueue len = %d, want bounded cap %d", len(w.announceQueue), mgr.orderedCap)
	}
	w.ClearAnnouncements()
	// 8) Active -> Pending clears queued announcements.
	w.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "AnnWin4", W: 200, H: 100, Checked: -1})
	w.Announce("DropOnDeactivate", false)
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 0,
	})
	waitUntil(t, "Active->Pending clears announce queue", func() bool {
		drainPosted()
		return !w.Publishes() && len(w.announceQueue) == 0 && !w.fallbackAnnounce.attached
	})
}
