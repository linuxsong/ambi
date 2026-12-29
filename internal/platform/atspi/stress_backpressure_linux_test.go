//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestOrderedQueueCapOverflowAndSnapshotCoalescing(t *testing.T) {
	// 1) Exact cap / cap+1 boundary on enqueueOrdered (defaultOrderedEventCap = 256).
	blockCh := make(chan struct{})
	enteredCh := make(chan struct{}, 1)
	var emitted atomic.Int64
	var overflowCalls atomic.Int64
	var writeFailCalls atomic.Int64

	s := newSignalSender(
		1,
		nil,
		func(_ dbus.ObjectPath, _ string, _ ...any) error {
			select {
			case enteredCh <- struct{}{}:
			default:
			}
			<-blockCh
			emitted.Add(1)
			return nil
		},
		":1.10",
		defaultOrderedEventCap,
		func(uint64, string) { overflowCalls.Add(1) },
		func(uint64) { writeFailCalls.Add(1) },
	)

	// Block the sender goroutine inside emitFn using one initial announcement.
	if ok, ov := s.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, "blocker", false)); !ok || ov {
		t.Fatalf("blocker enqueue = (%v, %v)", ok, ov)
	}
	<-enteredCh

	// Fill ordered queue to exact cap (256) without overflow.
	for i := range defaultOrderedEventCap {
		ok, ov := s.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, fmt.Sprintf("m%d", i), false))
		if !ok || ov {
			t.Fatalf("enqueue %d/%d = (%v, %v), want (true, false)", i+1, defaultOrderedEventCap, ok, ov)
		}
	}
	if overflowCalls.Load() != 0 {
		t.Fatalf("overflow triggered prematurely at exact cap: %d", overflowCalls.Load())
	}

	// cap+1 MUST trigger overflow immediately without blocking.
	ok, ov := s.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, "overflow", false))
	if ok || !ov {
		t.Fatalf("cap+1 enqueue = (%v, %v), want (false, true)", ok, ov)
	}
	if overflowCalls.Load() != 1 {
		t.Fatalf("overflowCalls = %d, want 1", overflowCalls.Load())
	}
	// Post-overflow enqueues, markReady, and publishSnapshot are rejected cleanly with !hasLatestSnap.
	if ok2, ov2 := s.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, "after", false)); ok2 || ov2 {
		t.Fatalf("post-overflow enqueue = (%v, %v), want (false, false)", ok2, ov2)
	}
	s.markReady()
	s.publishSnapshot(&busSnapshot{connGen: 1})
	s.mu.Lock()
	hasSnapAfterOverflow := s.hasLatestSnap
	readyAfterOverflow := s.readyPending
	s.mu.Unlock()
	if hasSnapAfterOverflow || readyAfterOverflow {
		t.Fatalf("post-overflow state mutated: hasLatestSnap=%v readyPending=%v", hasSnapAfterOverflow, readyAfterOverflow)
	}
	close(blockCh)
	s.waitDone()

	// 2) Snapshot coalescing under slow consumer + publishOrderedSnapshot overflow boundary.
	block2 := make(chan struct{})
	entered2 := make(chan struct{}, 1)
	var snapEmits atomic.Int64
	s2 := newSignalSender(
		2,
		nil,
		func(_ dbus.ObjectPath, name string, _ ...any) error {
			if name == eventObjectIface+".Announcement" {
				select {
				case entered2 <- struct{}{}:
				default:
				}
				<-block2
			}
			snapEmits.Add(1)
			return nil
		},
		":1.11",
		4,
		func(uint64, string) { overflowCalls.Add(1) },
		func(uint64) { writeFailCalls.Add(1) },
	)
	s2.enqueueOrdered(makeAnnouncementSignal(2, appRootPath, "hold", false))
	<-entered2
	for i := range 200 {
		root := &pubNode{id: 1, role: RoleFrame, name: fmt.Sprintf("V%d", i)}
		s2.publishSnapshot(&busSnapshot{
			connGen: 2, rootEpochs: []uint64{1},
			windows: map[uint64]*winSnapshot{1: {winEpoch: 1, rootID: 1, nodes: map[uint64]*pubNode{1: root}}},
		})
	}
	close(block2)
	waitUntil(t, "coalesced latestSnap flushed", func() bool {
		return snapEmits.Load() >= 3 // hold + AddAccessible + ChildrenChanged:add
	})
	if snapEmits.Load() > 10 {
		t.Fatalf("snapshots were not coalesced: snapEmits=%d", snapEmits.Load())
	}

	// publishOrderedSnapshot cap+1 overflow path on a dedicated sender to avoid mutating emitFn concurrently.
	block3 := make(chan struct{})
	entered3 := make(chan struct{}, 1)
	s2b := newSignalSender(
		22,
		nil,
		func(_ dbus.ObjectPath, _ string, _ ...any) error {
			select {
			case entered3 <- struct{}{}:
			default:
			}
			<-block3
			return nil
		},
		":1.11",
		4,
		func(uint64, string) { overflowCalls.Add(1) },
		func(uint64) { writeFailCalls.Add(1) },
	)
	s2b.enqueueOrdered(makeAnnouncementSignal(22, appRootPath, "hold2", false))
	<-entered3
	for range 4 {
		s2b.publishOrderedSnapshot(&busSnapshot{connGen: 22})
	}
	// Next ordered snapshot exceeds orderedCap=4 and latches overflow.
	s2b.publishOrderedSnapshot(&busSnapshot{connGen: 22})
	if overflowCalls.Load() != 2 {
		t.Fatalf("publishOrderedSnapshot overflowCalls = %d, want 2", overflowCalls.Load())
	}
	close(block3)
	s2b.waitDone()
	s2.beginClose()
	s2.waitDone()

	// 3) Write failure invokes onWriteFail and exits cleanly.
	s3 := newSignalSender(3, nil, func(_ dbus.ObjectPath, _ string, _ ...any) error { return errors.New("broken pipe") }, ":1.12", 4, nil, func(uint64) { writeFailCalls.Add(1) })
	s3.markReady()
	s3.waitDone()
	if writeFailCalls.Load() != 1 {
		t.Fatalf("writeFailCalls = %d, want 1", writeFailCalls.Load())
	}
}

func TestSenderReadyCausalOrderTextSequenceAndCancel(t *testing.T) {
	// 1) markReady() + publishSnapshot(fullSnap) in the SAME batch MUST emit
	// Cache.Ready followed by full AddAccessible/ChildrenChanged:add/Activate/StateChanged:focused.
	root := &pubNode{id: 1, role: RoleFrame, name: "R", states: StateBitmask(StateVisible, StateFocused)}
	fullSnap := &busSnapshot{
		connGen: 1, rootEpochs: []uint64{1},
		windows: map[uint64]*winSnapshot{1: {winEpoch: 1, rootID: 1, windowActive: true, nodes: map[uint64]*pubNode{1: root}}},
	}
	var emitted []string
	sSync := &signalSender{connGen: 1, busName: ":1.20", orderedCap: 16}
	sSync.emitFn = func(_ dbus.ObjectPath, name string, values ...any) error {
		entry := name
		if len(values) > 0 {
			if det, ok := values[0].(string); ok && det != "" {
				entry += ":" + det
			}
		}
		if name == eventObjectIface+".Announcement" && len(values) >= 4 {
			if v, ok := values[3].(dbus.Variant); ok {
				entry += "=" + fmt.Sprint(v.Value())
			}
		}
		emitted = append(emitted, entry)
		return nil
	}
	sSync.markReady()
	sSync.publishSnapshot(fullSnap)
	batch, ok, closed := sSync.takeBatch()
	if !ok || closed || !batch.readyPending || !batch.hasSnap {
		t.Fatalf("unexpected batch: ok=%v closed=%v batch=%+v", ok, closed, batch)
	}
	if !sSync.processBatch(batch) {
		t.Fatal("processBatch failed")
	}
	wantReadySeq := []string{
		cacheIface + ".Ready",
		cacheIface + ".AddAccessible",
		eventObjectIface + ".ChildrenChanged:add",
		eventWindowIface + ".Activate",
		eventObjectIface + ".StateChanged:focused",
	}
	if !reflectEqualStrings(emitted, wantReadySeq) {
		t.Fatalf("Ready+fullSnap seq = %v, want %v", emitted, wantReadySeq)
	}

	// 2) Update -> Announce -> Close causal order in the same batch:
	// snap1 MUST emit before Announcement, which MUST emit before snapEmpty.
	emitted = nil
	sSync2 := &signalSender{connGen: 1, busName: ":1.20", orderedCap: 16, sent: &busSnapshot{connGen: 1}, emitFn: sSync.emitFn}
	snapEmpty := &busSnapshot{connGen: 1}
	sSync2.publishSnapshot(fullSnap)
	sSync2.enqueueOrdered(makeAnnouncementSignal(1, formatNodePath(1, 1), "BeforeClose", false))
	sSync2.publishSnapshot(snapEmpty)
	batch2, ok2, _ := sSync2.takeBatch()
	if !ok2 || !sSync2.processBatch(batch2) {
		t.Fatal("processBatch causal order failed")
	}
	idxAct, idxAnn, idxRem := -1, -1, -1
	for i, e := range emitted {
		if e == eventWindowIface+".Activate" && idxAct < 0 {
			idxAct = i
		}
		if e == eventObjectIface+".Announcement=BeforeClose" {
			idxAnn = i
		}
		if e == cacheIface+".RemoveAccessible" {
			idxRem = i
		}
	}
	if idxAct < 0 || idxAnn <= idxAct || idxRem <= idxAnn {
		t.Fatalf("Update->Announce->Close order broken: act=%d ann=%d rem=%d seq=%v", idxAct, idxAnn, idxRem, emitted)
	}

	// 3) cancelWindowAnnouncements cancels only win1 while preserving win2.
	emitted = nil
	sSync.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, "drop-w1", false))
	sSync.enqueueOrdered(makeAnnouncementSignal(2, appRootPath, "keep-w2", false))
	sSync.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, "drop-w1-b", false))
	sSync.cancelWindowAnnouncements(1, fallbackSlotBase)
	batch3, ok3, _ := sSync.takeBatch()
	if !ok3 || !sSync.processBatch(batch3) {
		t.Fatal("processBatch cancel failed")
	}
	if !reflectEqualStrings(emitted, []string{eventObjectIface + ".Announcement=keep-w2"}) {
		t.Fatalf("cancelWindowAnnouncements seq = %v, want only keep-w2", emitted)
	}

	// 4) Continuous text edits "a" -> "ab" -> "a" through busManager.commitWindowSnapshot
	// while emitFn is blocked MUST emit both insert 'b' and delete 'b' without coalescing.
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	var textLog []string
	var textMu sync.Mutex
	sText := newSignalSender(7, nil, func(_ dbus.ObjectPath, name string, values ...any) error {
		if name == eventObjectIface+".Announcement" {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-gate
			return nil
		}
		if name == eventObjectIface+".TextChanged" && len(values) >= 4 {
			det, _ := values[0].(string)
			v, _ := values[3].(dbus.Variant)
			textMu.Lock()
			textLog = append(textLog, det+":"+fmt.Sprint(v.Value()))
			textMu.Unlock()
		}
		return nil
	}, ":1.21", 16, nil, nil)
	mgr := newBusManager(busManagerConfig{
		observeStatus: func(ctx context.Context, _ func(linuxdesktop.ATSPIStatus)) { <-ctx.Done() },
		onExternal:    func() {},
	})
	mgr.pubMu.Lock()
	mgr.pubState = PubActive
	mgr.pubConnGen = 7
	mgr.pubSender = sText
	mgr.policyGen = 1
	mgr.allowedEpochs[1] = &epochBinding{winID: 1, winEpoch: 1, order: 1, queue: newEpochWriteQueue(7, 1)}
	mgr.pubMu.Unlock()
	makeTextWS := func(txt string) *winSnapshot {
		return &winSnapshot{
			winID: 1, winEpoch: 1, rootID: 1, sortedIDs: []uint64{1},
			nodes: map[uint64]*pubNode{1: {
				id: 1, role: RoleEntry, ifaces: ifaceAccessible | ifaceComponent | ifaceText,
				text: &pubText{text: txt, runeCount: len(txt)},
			}},
		}
	}
	mgr.commitWindowSnapshot(1, 1, 1, makeTextWS("a"))
	waitUntil(t, "initial text snapshot flushed", func() bool {
		sText.mu.Lock()
		defer sText.mu.Unlock()
		return !sText.hasLatestSnap && len(sText.ordered) == 0
	})
	sText.enqueueOrdered(makeAnnouncementSignal(99, appRootPath, "hold", false))
	<-entered
	mgr.commitWindowSnapshot(1, 1, 1, makeTextWS("ab"))
	mgr.commitWindowSnapshot(1, 1, 1, makeTextWS("a"))
	close(gate)
	waitUntil(t, "both discrete TextChanged emitted", func() bool {
		textMu.Lock()
		defer textMu.Unlock()
		return len(textLog) >= 2
	})
	textMu.Lock()
	gotText := append([]string(nil), textLog...)
	textMu.Unlock()
	if !reflectEqualStrings(gotText, []string{"insert:b", "delete:b"}) {
		t.Fatalf("continuous text edits coalesced/lost: got=%v, want [insert:b delete:b]", gotText)
	}
	sText.beginClose()
	sText.waitDone()
}

func reflectEqualStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestManagerOverflowTriggersTrueReconnectRecovery(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	clientConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	var gateOnce sync.Once
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		orderedCap:    4,
		backoffFn:     func(int) time.Duration { return 15 * time.Millisecond },
		onExternal:    func() {},
		wrapSenderEmit: func(connGen uint64, orig func(dbus.ObjectPath, string, ...any) error) func(dbus.ObjectPath, string, ...any) error {
			return func(path dbus.ObjectPath, name string, values ...any) error {
				if connGen == 1 && name == eventObjectIface+".Announcement" {
					gateOnce.Do(func() {
						entered <- struct{}{}
						<-release
					})
				}
				return orig(path, name, values...)
			}
		},
	})
	posted := make(chan func(), 64)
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

	w1 := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w1.Close()
	w2 := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w2.Close()
	w1.SetRoot(&platform.AXNode{ID: "win1", Role: "window", Label: "OverflowWin1", W: 100, H: 80, Checked: -1})
	w2.SetRoot(&platform.AXNode{ID: "win2", Role: "window", Label: "OverflowWin2", W: 100, H: 80, Checked: -1})
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: true,
	})
	waitUntil(t, "both windows active", func() bool {
		drainPosted()
		a1, _, _ := mgr.windowTarget(w1.winID)
		a2, _, _ := mgr.windowTarget(w2.winID)
		return a1 && a2 && w1.Publishes() && w2.Publishes()
	})
	w1.Update()
	w2.Update()
	oldEpoch1, oldEpoch2 := w1.winEpoch, w2.winEpoch
	oldPath1 := formatNodePath(oldEpoch1, mgr.snapshot.Load().windows[oldEpoch1].rootID)
	oldPath2 := formatNodePath(oldEpoch2, mgr.snapshot.Load().windows[oldEpoch2].rootID)
	regSrv.mu.Lock()
	appBus1 := regSrv.embeds[0].Name
	regSrv.mu.Unlock()

	// Deterministically block connGen=1 inside emitFn using a real Announcement,
	// then flood announcements past orderedCap=4 without touching private sender.mu.
	w1.Announce("hold", false)
	<-entered
	for i := range 8 {
		w1.Announce(fmt.Sprintf("burst-%d", i), false)
	}
	close(release)
	waitUntil(t, "overflow triggers reconnect recovery", func() bool {
		drainPosted()
		return mgr.overflowRecoveries.Load() >= 1 && regSrv.embedCount() >= 2
	})
	waitUntil(t, "both windows reattached with new winEpoch", func() bool {
		drainPosted()
		a1, ep1, _ := mgr.windowTarget(w1.winID)
		a2, ep2, _ := mgr.windowTarget(w2.winID)
		return a1 && a2 && ep1 > oldEpoch1 && ep2 > oldEpoch2 && w1.Publishes() && w2.Publishes()
	})
	// Re-stage trees after reconnect deactivation and confirm new Cache.GetItems & old paths invalid.
	w1.SetRoot(&platform.AXNode{ID: "win1", Role: "window", Label: "Recovered1", W: 100, H: 80, Checked: -1})
	w2.SetRoot(&platform.AXNode{ID: "win2", Role: "window", Label: "Recovered2", W: 100, H: 80, Checked: -1})
	w1.Update()
	w2.Update()
	regSrv.mu.Lock()
	appBus2 := regSrv.embeds[len(regSrv.embeds)-1].Name
	regSrv.mu.Unlock()
	for _, oldP := range []dbus.ObjectPath{oldPath1, oldPath2} {
		if got := dbusErrName(clientConn.Object(appBus1, oldP).Call(accessibleIface+".GetRole", 0).Err); got != errUnknownObject && got != "org.freedesktop.DBus.Error.ServiceUnknown" {
			t.Fatalf("old epoch path %s after reconnect err = %s", oldP, got)
		}
	}
	var items []cacheItem
	if err := clientConn.Object(appBus2, cachePath).Call(cacheIface+".GetItems", 0).Store(&items); err != nil || len(items) != 3 {
		t.Fatalf("recovered Cache.GetItems = (%+v, %v), want 3 items (App+2 windows)", items, err)
	}
}

func TestFiveThousandNodeConcurrentMultiClient60Hz(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	const childCount = 4999 // 1 root + 4999 children = 5000 nodes
	children := make([]*platform.AXNode, childCount)
	for i := range childCount {
		children[i] = &platform.AXNode{
			ID: fmt.Sprintf("n%d", i), Role: "statictext", Label: fmt.Sprintf("Item %d", i),
			X: 0, Y: float32(i * 10), W: 100, H: 10, Checked: -1,
		}
	}
	root := &platform.AXNode{ID: "win", Role: "window", Label: "BigTree", W: 200, H: 600, Checked: -1, Children: children}

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
	})
	posted := make(chan func(), 64)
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

	w := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w.Close()
	w.SetFocused(true)
	w.SetRoot(root)
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "5000-node window active", func() bool {
		drainPosted()
		active, _, _ := mgr.windowTarget(w.winID)
		return active && w.Publishes()
	})
	w.Update()

	regSrv.mu.Lock()
	appBus := regSrv.embeds[0].Name
	regSrv.mu.Unlock()
	snap := mgr.snapshot.Load()
	ws := snap.windows[w.winEpoch]
	if len(ws.nodes) != 5000 {
		t.Fatalf("node count = %d, want 5000", len(ws.nodes))
	}

	// Verify Cache.GetItems returns all 5001 entries (Application + 5000 nodes)
	// while 3 concurrent D-Bus clients query alongside 60Hz UI updates.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	clientErr := make(chan error, 3)
	for c := range 3 {
		conn := dialPrivateBus(t, addr)
		wg.Add(1)
		go func(id int, cc *dbus.Conn) {
			defer wg.Done()
			cacheObj := cc.Object(appBus, cachePath)
			rootObj := cc.Object(appBus, appRootPath)
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				if id == 0 && i == 0 {
					var items []cacheItem
					if err := cacheObj.Call(cacheIface+".GetItems", 0).Store(&items); err != nil {
						clientErr <- err
						return
					}
					if len(items) != 5001 {
						clientErr <- fmt.Errorf("GetItems len=%d, want 5001", len(items))
						return
					}
					continue
				}
				var kids []objectRef
				if err := rootObj.Call(accessibleIface+".GetChildren", 0).Store(&kids); err != nil {
					clientErr <- err
					return
				}
				if len(kids) == 1 {
					var nm dbus.Variant
					if err := cc.Object(appBus, kids[0].Path).Call(propsIface+".Get", 0, accessibleIface, "Name").Store(&nm); err != nil {
						clientErr <- err
						return
					}
				}
			}
		}(c, conn)
	}
	for tick := range 12 {
		updated := *root
		updated.Label = fmt.Sprintf("BigTree-%d", tick)
		w.SetRoot(&updated)
		w.Update()
		time.Sleep(16 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	close(clientErr)
	for err := range clientErr {
		t.Fatalf("concurrent client failed: %v", err)
	}
	if got := mgr.overflowRecoveries.Load(); got != 0 {
		t.Fatalf("5000-node 60Hz run triggered unexpected overflow recoveries: %d", got)
	}
}

func TestCancelInFlightDirectAndFallbackAnnouncements(t *testing.T) {
	// 1) In-flight batch direct Announcement cancellation via cancelGen while sender is blocked.
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	var mu sync.Mutex
	var log []string
	s := newSignalSender(1, nil, func(_ dbus.ObjectPath, name string, values ...any) error {
		if name == eventObjectIface+".Announcement" && len(values) >= 4 {
			v, _ := values[3].(dbus.Variant)
			msg := fmt.Sprint(v.Value())
			if msg == "hold" {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-gate
				return nil
			}
			mu.Lock()
			log = append(log, "ann:"+msg)
			mu.Unlock()
			return nil
		}
		if name == eventObjectIface+".PropertyChange" && len(values) >= 4 && values[0] == "accessible-name" {
			v, _ := values[3].(dbus.Variant)
			mu.Lock()
			log = append(log, "name:"+fmt.Sprint(v.Value()))
			mu.Unlock()
		}
		if name == eventObjectIface+".TextChanged" && len(values) >= 4 {
			det, _ := values[0].(string)
			v, _ := values[3].(dbus.Variant)
			mu.Lock()
			log = append(log, "text:"+det+":"+fmt.Sprint(v.Value()))
			mu.Unlock()
		}
		return nil
	}, ":1.30", 16, nil, nil)

	const slotID = fallbackSlotBase + 77
	makeSnap := func(label, txt, slotMsg string) *busSnapshot {
		nodes := map[uint64]*pubNode{
			1: {id: 1, children: []uint64{2, slotID}, role: RoleFrame, name: label},
			2: {id: 2, parentID: 1, indexInParent: 0, role: RoleEntry, ifaces: ifaceAccessible | ifaceText, text: &pubText{text: txt, runeCount: len(txt)}},
			slotID: buildFallbackStatusNode(slotID, 1, 1, slotMsg, func() string {
				if slotMsg == "" {
					return "off"
				}
				return "polite"
			}()),
		}
		return &busSnapshot{
			connGen: 1, rootEpochs: []uint64{1}, sortedEpochs: []uint64{1},
			windows: map[uint64]*winSnapshot{1: {winID: 1, winEpoch: 1, rootID: 1, fallbackSlotID: slotID, nodes: nodes, sortedIDs: []uint64{1, 2, slotID}}},
		}
	}
	baseSnap := makeSnap("W", "a", "")
	// Seed initial baseline snapshot.
	s.publishSnapshot(baseSnap)
	waitUntil(t, "baseline flushed", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.hasLatestSnap && len(s.ordered) == 0
	})
	mu.Lock()
	log = nil
	mu.Unlock()

	// Block sender inside an in-flight batch containing:
	// hold -> canceled direct Announcement (win1) -> kept direct Announcement (win2)
	// -> fallback-only barrier (win1, slot stripped) -> mixed fallback+text barrier (win1, slot stripped, TextChanged kept).
	s.enqueueOrdered(makeAnnouncementSignal(99, appRootPath, "hold", false))
	<-entered
	s.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, "cancel-w1", false))
	s.enqueueOrdered(makeAnnouncementSignal(2, appRootPath, "keep-w2", false))
	s.publishOrderedSnapshot(makeSnap("W", "a", "stale-only"))
	s.publishOrderedSnapshot(makeSnap("W", "ab", "stale-mixed"))
	s.cancelWindowAnnouncements(1, slotID)
	close(gate)
	waitUntil(t, "mixed text change emitted", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(log, "text:insert:b")
	})
	mu.Lock()
	gotLog := append([]string(nil), log...)
	mu.Unlock()
	if !slices.Contains(gotLog, "ann:keep-w2") {
		t.Fatalf("kept win2 announcement missing: %v", gotLog)
	}
	for _, entry := range gotLog {
		if entry == "ann:cancel-w1" || entry == "name:stale-only" || entry == "name:stale-mixed" {
			t.Fatalf("canceled announcement leaked: %v", gotLog)
		}
	}
	s.beginClose()
	s.waitDone()

	// 2) Cancel AFTER takeBatch already drained s.ordered (in-flight batch).
	var inFlightLog []string
	sIF := &signalSender{connGen: 1, busName: ":1.31", orderedCap: 16, cancelGen: make(map[uint64]uint64), sent: baseSnap}
	sIF.emitFn = func(_ dbus.ObjectPath, name string, values ...any) error {
		if name == eventObjectIface+".Announcement" && len(values) >= 4 {
			v, _ := values[3].(dbus.Variant)
			inFlightLog = append(inFlightLog, "ann:"+fmt.Sprint(v.Value()))
		}
		if name == eventObjectIface+".PropertyChange" && len(values) >= 4 && values[0] == "accessible-name" {
			v, _ := values[3].(dbus.Variant)
			inFlightLog = append(inFlightLog, "name:"+fmt.Sprint(v.Value()))
		}
		if name == eventObjectIface+".TextChanged" && len(values) >= 4 {
			det, _ := values[0].(string)
			v, _ := values[3].(dbus.Variant)
			inFlightLog = append(inFlightLog, "text:"+det+":"+fmt.Sprint(v.Value()))
		}
		return nil
	}
	sIF.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, "drop-inflight", false))
	sIF.publishOrderedSnapshot(makeSnap("W", "a", "drop-fb-only"))
	sIF.publishOrderedSnapshot(makeSnap("W", "ac", "drop-fb-mixed"))
	batch, ok, _ := sIF.takeBatch()
	if !ok {
		t.Fatal("expected non-empty batch")
	}
	// Cancel win1 AFTER takeBatch popped the batch from sIF.ordered.
	sIF.cancelWindowAnnouncements(1, slotID)
	if !sIF.processBatch(batch) {
		t.Fatal("processBatch failed")
	}
	if !reflectEqualStrings(inFlightLog, []string{"text:insert:c"}) {
		t.Fatalf("in-flight cancel log = %v, want [text:insert:c]", inFlightLog)
	}
}

func TestFallbackCancelRealPaths(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	var mu sync.Mutex
	var log []string
	var holdGate chan struct{}
	var holdEntered chan struct{}
	recordEmit := func(name string, values []any) {
		switch name {
		case eventObjectIface + ".Announcement":
			if len(values) >= 4 {
				v, _ := values[3].(dbus.Variant)
				msg := fmt.Sprint(v.Value())
				if msg == "hold" {
					mu.Lock()
					g := holdGate
					e := holdEntered
					mu.Unlock()
					if e != nil {
						select {
						case e <- struct{}{}:
						default:
						}
					}
					if g != nil {
						<-g
					}
					return
				}
				mu.Lock()
				log = append(log, "ann:"+msg)
				mu.Unlock()
			}
		case eventObjectIface + ".PropertyChange":
			if len(values) >= 4 && values[0] == "accessible-name" {
				v, _ := values[3].(dbus.Variant)
				mu.Lock()
				log = append(log, "name:"+fmt.Sprint(v.Value()))
				mu.Unlock()
			}
		case eventObjectIface + ".TextChanged":
			if len(values) >= 4 {
				det, _ := values[0].(string)
				v, _ := values[3].(dbus.Variant)
				mu.Lock()
				log = append(log, "text:"+det+":"+fmt.Sprint(v.Value()))
				mu.Unlock()
			}
		}
	}

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
		wrapSenderEmit: func(_ uint64, orig func(dbus.ObjectPath, string, ...any) error) func(dbus.ObjectPath, string, ...any) error {
			return func(path dbus.ObjectPath, name string, values ...any) error {
				recordEmit(name, values)
				return orig(path, name, values...)
			}
		},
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
	clearLog := func() {
		mu.Lock()
		log = nil
		mu.Unlock()
	}
	snapshotLog := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), log...)
	}
	holdSender := func(w *WindowAdapter) func() {
		g := make(chan struct{})
		e := make(chan struct{}, 1)
		mu.Lock()
		holdGate = g
		holdEntered = e
		mu.Unlock()
		mgr.enqueueAnnouncement(w.winID, w.policyGen, w.winEpoch, "hold", false)
		<-e
		return func() { close(g) }
	}
	hasEntry := func(want string) func() bool {
		return func() bool {
			return slices.Contains(snapshotLog(), want)
		}
	}

	h1 := newTextTestHandler()
	h1.fields["ed"] = &textTestField{
		text:     "a",
		lines:    []platform.TextLine{makeSimpleLine("a", 0, 0, 20, false)},
		returnOK: true,
	}
	w1Root := func(title string) *platform.AXNode {
		return &platform.AXNode{
			ID: "w1", Role: "window", Label: title, W: 200, H: 120, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "ed", Role: "textfield", Label: "Editor", X: 5, Y: 5, W: 100, H: 20, Checked: -1},
			},
		}
	}
	w2Root := func(title string) *platform.AXNode {
		return &platform.AXNode{ID: "w2", Role: "window", Label: title, W: 200, H: 120, Checked: -1}
	}

	w1 := newWindowAdapter(mgr, h1, 1, post, func() {})
	defer w1.Close()
	w2 := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w2.Close()
	w1.SetRoot(w1Root("W1"))
	w2.SetRoot(w2Root("W2"))
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: false,
	})
	waitUntil(t, "w1 and w2 active", func() bool {
		drainPosted()
		a1, _, _ := mgr.windowTarget(w1.winID)
		a2, _, _ := mgr.windowTarget(w2.winID)
		return a1 && a2 && w1.Publishes() && w2.Publishes()
	})
	w1.Update()
	w2.Update()
	waitUntil(t, "initial snapshots flushed", func() bool {
		mgr.pubMu.Lock()
		s := mgr.pubSender
		mgr.pubMu.Unlock()
		if s == nil {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.hasLatestSnap && len(s.ordered) == 0 && !s.readyPending
	})

	// Path 1: single-window refreshTextSnapshots() shallow-copy barrier inheriting fallbackSlotID.
	clearLog()
	release := holdSender(w1)
	w1.Announce("stale-text-fb", false)
	h1.mu.Lock()
	h1.fields["ed"].text = "ab"
	h1.fields["ed"].lines = []platform.TextLine{makeSimpleLine("ab", 0, 0, 20, false)}
	h1.mu.Unlock()
	w1.Update() // !dirty && len(textCache)>0 -> refreshTextSnapshots() shallow copies *ws with fallbackSlotID.
	if ws := mgr.snapshot.Load().windows[w1.winEpoch]; ws == nil || ws.fallbackSlotID == 0 {
		release()
		t.Fatalf("expected fallbackSlotID retained on refreshTextSnapshots snapshot: %+v", ws)
	}
	w1.ClearAnnouncements()
	release()
	waitUntil(t, "refreshTextSnapshots TextChanged emitted", hasEntry("text:insert:b"))
	if got := snapshotLog(); slices.Contains(got, "name:stale-text-fb") {
		t.Fatalf("path 1 leaked canceled fallback via refreshTextSnapshots barrier: %v", got)
	}

	// Path 2: single-window non-preserveStep tree update carrying fallbackSlotID in latestSnap / batch.snap.
	clearLog()
	release = holdSender(w1)
	w1.Announce("stale-latest-fb", false)
	w1.SetRoot(w1Root("W1Renamed"))
	w1.Update()
	w1.mgr.cancelWindowAnnouncements(w1.winID)
	release()
	waitUntil(t, "non-preserveStep rename emitted", hasEntry("name:W1Renamed"))
	if got := snapshotLog(); slices.Contains(got, "name:stale-latest-fb") {
		t.Fatalf("path 2 leaked canceled fallback via latestSnap: %v", got)
	}
	w1.ClearAnnouncements()

	// Path 3: multi-window maps.Copy carries w1's fallbackSlotID into w2's update.
	clearLog()
	release = holdSender(w1)
	w1.Announce("stale-w1-fb", false)
	w2.SetRoot(w2Root("W2Renamed"))
	w2.Update()
	w1.ClearAnnouncements()
	release()
	waitUntil(t, "w2 rename emitted", hasEntry("name:W2Renamed"))
	if got := snapshotLog(); slices.Contains(got, "name:stale-w1-fb") {
		t.Fatalf("path 3 leaked canceled w1 fallback via w2 update: %v", got)
	}

	// Deterministic unit assertions for both latestSnap freeze-to-barrier and batch.snap post-takeBatch cancel.
	const slotID = fallbackSlotBase + 88
	makeSingleSnap := func(label, slotMsg string) *busSnapshot {
		nodes := map[uint64]*pubNode{
			1:      {id: 1, children: []uint64{slotID}, role: RoleFrame, name: label},
			slotID: buildFallbackStatusNode(slotID, 1, 0, slotMsg, "polite"),
		}
		return &busSnapshot{
			connGen: 1, rootEpochs: []uint64{1}, sortedEpochs: []uint64{1},
			windows: map[uint64]*winSnapshot{1: {winID: 1, winEpoch: 1, rootID: 1, fallbackSlotID: slotID, nodes: nodes, sortedIDs: []uint64{1, slotID}}},
		}
	}
	baseSnap := makeSingleSnap("Base", "")
	newSyncSender := func(out *[]string) *signalSender {
		ss := &signalSender{connGen: 1, busName: ":1.32", orderedCap: 16, cancelGen: make(map[uint64]uint64), sent: baseSnap}
		ss.emitFn = func(_ dbus.ObjectPath, name string, values ...any) error {
			if name == eventObjectIface+".Announcement" && len(values) >= 4 {
				v, _ := values[3].(dbus.Variant)
				*out = append(*out, "ann:"+fmt.Sprint(v.Value()))
			}
			if name == eventObjectIface+".PropertyChange" && len(values) >= 4 && values[0] == "accessible-name" {
				v, _ := values[3].(dbus.Variant)
				*out = append(*out, "name:"+fmt.Sprint(v.Value()))
			}
			return nil
		}
		return ss
	}

	var frozenLog []string
	sFrozen := newSyncSender(&frozenLog)
	sFrozen.publishSnapshot(makeSingleSnap("FrozenRename", "stale-freeze-fb"))
	sFrozen.enqueueOrdered(makeAnnouncementSignal(2, appRootPath, "keep-after-freeze", false))
	sFrozen.cancelWindowAnnouncements(1, slotID)
	b1, ok1, _ := sFrozen.takeBatch()
	if !ok1 || !sFrozen.processBatch(b1) {
		t.Fatalf("frozen batch failed: ok=%v", ok1)
	}
	if !reflectEqualStrings(frozenLog, []string{"name:FrozenRename", "ann:keep-after-freeze"}) {
		t.Fatalf("frozen latestSnap cancel log = %v, want [name:FrozenRename ann:keep-after-freeze]", frozenLog)
	}

	var batchSnapLog []string
	sBatch := newSyncSender(&batchSnapLog)
	sBatch.publishSnapshot(makeSingleSnap("BatchSnapRename", "stale-batch-fb"))
	b2, ok2, _ := sBatch.takeBatch()
	if !ok2 || !b2.hasSnap {
		t.Fatalf("expected batch.hasSnap: ok=%v hasSnap=%v", ok2, b2.hasSnap)
	}
	sBatch.cancelWindowAnnouncements(1, slotID)
	if !sBatch.processBatch(b2) {
		t.Fatal("batch.snap processBatch failed")
	}
	if !reflectEqualStrings(batchSnapLog, []string{"name:BatchSnapRename"}) {
		t.Fatalf("batch.snap cancel log = %v, want [name:BatchSnapRename]", batchSnapLog)
	}
}

func TestFallbackCancelMonotonicWatermarkAndDeactivate(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	clientConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	var mu sync.Mutex
	var log []string
	var holdGate chan struct{}
	var holdEntered chan struct{}
	recordEmit := func(name string, values []any) {
		switch name {
		case eventObjectIface + ".Announcement":
			if len(values) >= 4 {
				v, _ := values[3].(dbus.Variant)
				msg := fmt.Sprint(v.Value())
				if msg == "hold" {
					mu.Lock()
					g := holdGate
					e := holdEntered
					mu.Unlock()
					if e != nil {
						select {
						case e <- struct{}{}:
						default:
						}
					}
					if g != nil {
						<-g
					}
					return
				}
				mu.Lock()
				log = append(log, "ann:"+msg)
				mu.Unlock()
			}
		case eventObjectIface + ".PropertyChange":
			if len(values) >= 4 && values[0] == "accessible-name" {
				v, _ := values[3].(dbus.Variant)
				mu.Lock()
				log = append(log, "name:"+fmt.Sprint(v.Value()))
				mu.Unlock()
			}
		case cacheIface + ".AddAccessible":
			if len(values) >= 1 {
				if item, ok := values[0].(cacheItem); ok {
					mu.Lock()
					log = append(log, "add:"+string(item.Node.Path))
					if item.Name != "" {
						log = append(log, "addName:"+item.Name)
					}
					mu.Unlock()
				}
			}
		case eventObjectIface + ".ChildrenChanged":
			if len(values) >= 4 && values[0] == "add" {
				if v, ok := values[3].(dbus.Variant); ok {
					if ref, ok := v.Value().(objectRef); ok {
						mu.Lock()
						log = append(log, "childAdd:"+string(ref.Path))
						mu.Unlock()
					}
				}
			}
		case cacheIface + ".RemoveAccessible":
			if len(values) >= 1 {
				if ref, ok := values[0].(objectRef); ok {
					mu.Lock()
					log = append(log, "rem:"+string(ref.Path))
					mu.Unlock()
				}
			}
		}
	}

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
		wrapSenderEmit: func(_ uint64, orig func(dbus.ObjectPath, string, ...any) error) func(dbus.ObjectPath, string, ...any) error {
			return func(path dbus.ObjectPath, name string, values ...any) error {
				recordEmit(name, values)
				return orig(path, name, values...)
			}
		},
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
	clearLog := func() {
		mu.Lock()
		log = nil
		mu.Unlock()
	}
	snapshotLog := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), log...)
	}
	holdSender := func(w *WindowAdapter) func() {
		g := make(chan struct{})
		e := make(chan struct{}, 1)
		mu.Lock()
		holdGate = g
		holdEntered = e
		mu.Unlock()
		mgr.enqueueAnnouncement(w.winID, w.policyGen, w.winEpoch, "hold", false)
		<-e
		return func() { close(g) }
	}
	waitSenderIdle := func() {
		waitUntil(t, "sender idle", func() bool {
			mgr.pubMu.Lock()
			s := mgr.pubSender
			mgr.pubMu.Unlock()
			if s == nil {
				return true
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return !s.hasLatestSnap && len(s.ordered) == 0 && !s.readyPending
		})
	}
	hasEntry := func(want string) func() bool {
		return func() bool {
			return slices.Contains(snapshotLog(), want)
		}
	}
	cacheContainsPath := func(appBus string, target dbus.ObjectPath) bool {
		var items []cacheItem
		if err := clientConn.Object(appBus, cachePath).Call(cacheIface+".GetItems", 0).Store(&items); err != nil {
			t.Fatalf("Cache.GetItems failed: %v", err)
		}
		for _, item := range items {
			if item.Node.Path == target {
				return true
			}
		}
		return false
	}

	w1Root := func(title string) *platform.AXNode {
		return &platform.AXNode{ID: "w1", Role: "window", Label: title, W: 200, H: 120, Checked: -1}
	}
	w2Root := func(title string) *platform.AXNode {
		return &platform.AXNode{ID: "w2", Role: "window", Label: title, W: 200, H: 120, Checked: -1}
	}

	w1 := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w1.Close()
	w2 := newWindowAdapter(mgr, nil, 1, post, func() {})
	defer w2.Close()
	w1.SetRoot(w1Root("W1"))
	w2.SetRoot(w2Root("W2"))
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: false,
	})
	waitUntil(t, "w1 and w2 active", func() bool {
		drainPosted()
		a1, _, _ := mgr.windowTarget(w1.winID)
		a2, _, _ := mgr.windowTarget(w2.winID)
		return a1 && a2 && w1.Publishes() && w2.Publishes()
	})
	w1.Update()
	w2.Update()
	waitSenderIdle()
	regSrv.mu.Lock()
	appBus := regSrv.embeds[0].Name
	regSrv.mu.Unlock()

	// 1) Dirty ClearAnnouncements followed by cross-window maps.Copy: canceled slot
	// must be stripped from m.snapshot immediately and never resurrected on w2 update,
	// while a subsequent announcement with a higher monotonic slotID still emits.
	clearLog()
	release := holdSender(w1)
	w1.Announce("stale-dirty-clear", false)
	canceledSlot := w1.fallbackAnnounce.slotID
	canceledPath := formatNodePath(w1.winEpoch, canceledSlot)
	w1.SetRoot(w1Root("W1DirtyAfterClear"))
	w1.ClearAnnouncements()
	if cacheContainsPath(appBus, canceledPath) {
		release()
		t.Fatalf("canceled slot %s still present in Cache.GetItems after ClearAnnouncements", canceledPath)
	}
	w2.SetRoot(w2Root("W2AfterDirtyClear"))
	w2.Update()
	release()
	waitUntil(t, "w2 update after dirty clear", hasEntry("name:W2AfterDirtyClear"))
	waitSenderIdle()
	got1 := snapshotLog()
	for _, banned := range []string{"add:" + string(canceledPath), "childAdd:" + string(canceledPath), "addName:stale-dirty-clear", "name:stale-dirty-clear"} {
		if slices.Contains(got1, banned) {
			t.Fatalf("dirty ClearAnnouncements resurrected %s: %v", banned, got1)
		}
	}
	if cacheContainsPath(appBus, canceledPath) {
		t.Fatalf("canceled slot %s still present in Cache.GetItems after release", canceledPath)
	}
	clearLog()
	w1.Update()
	w1.Announce("fresh-after-clear", false)
	freshSlot := w1.fallbackAnnounce.slotID
	if freshSlot <= canceledSlot {
		t.Fatalf("new slotID %d did not exceed canceledSlot %d", freshSlot, canceledSlot)
	}
	freshPath := formatNodePath(w1.winEpoch, freshSlot)
	waitUntil(t, "fresh announcement after clear", hasEntry("addName:fresh-after-clear"))
	if gotFresh := snapshotLog(); !slices.Contains(gotFresh, "add:"+string(freshPath)) {
		t.Fatalf("fresh slot %s Cache.AddAccessible missing: %v", freshPath, gotFresh)
	}
	w1.ClearAnnouncements()
	waitSenderIdle()

	// 2) SetRoot(nil) followed by cross-window maps.Copy must never resurrect stale fallback.
	clearLog()
	release = holdSender(w1)
	w1.Announce("stale-nil-root", false)
	nilSlotPath := formatNodePath(w1.winEpoch, w1.fallbackAnnounce.slotID)
	w1.SetRoot(nil)
	w2.SetRoot(w2Root("W2AfterNilRoot"))
	w2.Update()
	release()
	waitUntil(t, "w2 update after w1 SetRoot(nil)", hasEntry("name:W2AfterNilRoot"))
	waitSenderIdle()
	got2 := snapshotLog()
	for _, banned := range []string{"add:" + string(nilSlotPath), "childAdd:" + string(nilSlotPath), "addName:stale-nil-root", "name:stale-nil-root"} {
		if slices.Contains(got2, banned) {
			t.Fatalf("SetRoot(nil) resurrected %s: %v", banned, got2)
		}
	}
	w1.SetRoot(w1Root("W1Restored"))
	w1.Update()
	waitSenderIdle()

	// 3a) Deactivation PubActive -> PubPending cancels queued fallback WITHOUT drainPosted().
	clearLog()
	release = holdSender(w1)
	w1.Announce("drop-on-pending-fb", false)
	pendingFBPath := formatNodePath(w1.winEpoch, w1.fallbackAnnounce.slotID)
	w1RootPath := formatNodePath(w1.winEpoch, mgr.snapshot.Load().windows[w1.winEpoch].rootID)
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 0,
	})
	waitUntil(t, "manager entered PubPending (fallback)", func() bool {
		mgr.pubMu.Lock()
		st := mgr.pubState
		mgr.pubMu.Unlock()
		return st == PubPending
	})
	release()
	waitUntil(t, "w1 removed on PubPending (fallback)", hasEntry("rem:"+string(w1RootPath)))
	waitSenderIdle()
	got3a := snapshotLog()
	for _, banned := range []string{"add:" + string(pendingFBPath), "childAdd:" + string(pendingFBPath), "addName:drop-on-pending-fb", "name:drop-on-pending-fb"} {
		if slices.Contains(got3a, banned) {
			t.Fatalf("PubPending leaked fallback %s: %v", banned, got3a)
		}
	}
	drainPosted()

	// 3b) Deactivation PubActive -> PubPending cancels queued direct Announcement WITHOUT drainPosted().
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: true,
	})
	waitUntil(t, "w1 and w2 reactivated with direct listener", func() bool {
		drainPosted()
		a1, _, _ := mgr.windowTarget(w1.winID)
		a2, _, _ := mgr.windowTarget(w2.winID)
		return a1 && a2 && w1.Publishes() && w2.Publishes() && mgr.hasAnnounceListener.Load()
	})
	w1.SetRoot(w1Root("W1Direct"))
	w2.SetRoot(w2Root("W2Direct"))
	w1.Update()
	w2.Update()
	waitSenderIdle()
	clearLog()
	release = holdSender(w1)
	w1.Announce("drop-on-pending-direct", false)
	w1DirectRootPath := formatNodePath(w1.winEpoch, mgr.snapshot.Load().windows[w1.winEpoch].rootID)
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 0,
	})
	waitUntil(t, "manager entered PubPending (direct)", func() bool {
		mgr.pubMu.Lock()
		st := mgr.pubState
		mgr.pubMu.Unlock()
		return st == PubPending
	})
	release()
	waitUntil(t, "w1 removed on PubPending (direct)", hasEntry("rem:"+string(w1DirectRootPath)))
	waitSenderIdle()
	if got3b := snapshotLog(); slices.Contains(got3b, "ann:drop-on-pending-direct") {
		t.Fatalf("PubPending leaked direct announcement: %v", got3b)
	}
	drainPosted()

	// 4) Single-window removal via syncActiveEpochsLocked else branch cancels queued fallback WITHOUT drainPosted().
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: false,
	})
	waitUntil(t, "w1 and w2 reactivated without direct listener", func() bool {
		drainPosted()
		a1, _, _ := mgr.windowTarget(w1.winID)
		a2, _, _ := mgr.windowTarget(w2.winID)
		return a1 && a2 && w1.Publishes() && w2.Publishes() && !mgr.hasAnnounceListener.Load()
	})
	w1.SetRoot(w1Root("W1Stay"))
	w2.SetRoot(w2Root("W2Leave"))
	w1.Update()
	w2.Update()
	waitSenderIdle()
	clearLog()
	release = holdSender(w1)
	w2.Announce("drop-on-window-remove", false)
	w2SlotPath := formatNodePath(w2.winEpoch, w2.fallbackAnnounce.slotID)
	w2LeaveRootPath := formatNodePath(w2.winEpoch, mgr.snapshot.Load().windows[w2.winEpoch].rootID)
	mgr.mu.Lock()
	mgr.pubMu.Lock()
	delete(mgr.windows, w2.winID)
	mgr.registrationVersion++
	mgr.pubMu.Unlock()
	mgr.mu.Unlock()
	notifyWake(mgr.wakeCh)
	waitUntil(t, "w2 removed while w1 stays active", func() bool {
		a1, _, _ := mgr.windowTarget(w1.winID)
		a2, _, _ := mgr.windowTarget(w2.winID)
		return a1 && !a2
	})
	release()
	waitUntil(t, "w2 RemoveAccessible emitted", hasEntry("rem:"+string(w2LeaveRootPath)))
	waitSenderIdle()
	got4 := snapshotLog()
	for _, banned := range []string{"add:" + string(w2SlotPath), "childAdd:" + string(w2SlotPath), "addName:drop-on-window-remove", "name:drop-on-window-remove"} {
		if slices.Contains(got4, banned) {
			t.Fatalf("single-window removal leaked fallback %s: %v", banned, got4)
		}
	}
}

func TestStaleSessionOverflowDoesNotAffectNewSession(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	var mu sync.Mutex
	var overflowFns []func(uint64, string)
	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		orderedCap:    4,
		backoffFn:     func(int) time.Duration { return 10 * time.Millisecond },
		onExternal:    func() {},
		dialFn:        DialManagedUnix,
	})
	posted := make(chan func(), 64)
	w := newWindowAdapter(mgr, nil, 1, func(fn func()) { posted <- fn }, func() {})
	defer w.Close()
	w.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "StaleOv", W: 100, H: 80, Checked: -1})
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: true,
	})
	waitUntil(t, "session 1 embedded", func() bool { return regSrv.embedCount() == 1 })
	mgr.pubMu.Lock()
	s1 := mgr.pubSender
	mgr.pubMu.Unlock()
	if s1 == nil {
		t.Fatal("expected session 1 sender")
	}
	mu.Lock()
	overflowFns = append(overflowFns, s1.onOverflow)
	mu.Unlock()

	// Trigger overflow on session 1 to move manager onto session 2.
	s1.onOverflow(1, "s1 overflow")
	waitUntil(t, "session 2 embedded", func() bool { return regSrv.embedCount() == 2 })
	waitUntil(t, "session 1 recovery counted", func() bool { return mgr.overflowRecoveries.Load() == 1 })
	gen2 := mgr.nextConnGen.Load()

	// Re-invoke retired session 1's overflow callback (writes into retired s1.overflowCh):
	// session 2 MUST stay healthy with overflowRecoveries == 1.
	mu.Lock()
	staleFn := overflowFns[0]
	mu.Unlock()
	staleFn(1, "late s1 overflow")
	staleFn(gen2, "late spoofed gen")
	time.Sleep(80 * time.Millisecond)
	if mgr.nextConnGen.Load() != gen2 || mgr.overflowRecoveries.Load() != 1 || regSrv.embedCount() != 2 {
		t.Fatalf("stale session overflow disturbed session 2: gen=%d/%d recoveries=%d embeds=%d",
			mgr.nextConnGen.Load(), gen2, mgr.overflowRecoveries.Load(), regSrv.embedCount())
	}

	// Verify session 2's own overflowCh is still empty and triggers recovery cleanly.
	mgr.pubMu.Lock()
	s2 := mgr.pubSender
	mgr.pubMu.Unlock()
	if s2 == nil {
		t.Fatal("expected session 2 sender")
	}
	s2.onOverflow(s2.connGen, "s2 overflow")
	waitUntil(t, "session 2 overflow triggers recovery", func() bool {
		return mgr.overflowRecoveries.Load() == 2 && regSrv.embedCount() == 3
	})
}
