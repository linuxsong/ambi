//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"context"
	"errors"
	"fmt"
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
		nil,
		":1.10",
		defaultOrderedEventCap,
		func(uint64, string) { overflowCalls.Add(1) },
		func(uint64) { writeFailCalls.Add(1) },
	)
	s.emitFn = func(_ dbus.ObjectPath, _ string, _ ...any) error {
		select {
		case enteredCh <- struct{}{}:
		default:
		}
		<-blockCh
		emitted.Add(1)
		return nil
	}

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
	// Post-overflow enqueues and publishSnapshot are rejected cleanly.
	if ok2, ov2 := s.enqueueOrdered(makeAnnouncementSignal(1, appRootPath, "after", false)); ok2 || ov2 {
		t.Fatalf("post-overflow enqueue = (%v, %v), want (false, false)", ok2, ov2)
	}
	s.publishSnapshot(&busSnapshot{connGen: 1})
	close(blockCh)
	s.waitDone()

	// 2) Snapshot coalescing under slow consumer + publishOrderedSnapshot overflow boundary.
	block2 := make(chan struct{})
	entered2 := make(chan struct{}, 1)
	var snapEmits atomic.Int64
	s2 := newSignalSender(
		2,
		nil,
		nil,
		":1.11",
		4,
		func(uint64, string) { overflowCalls.Add(1) },
		func(uint64) { writeFailCalls.Add(1) },
	)
	s2.emitFn = func(_ dbus.ObjectPath, name string, _ ...any) error {
		if name == eventObjectIface+".Announcement" {
			select {
			case entered2 <- struct{}{}:
			default:
			}
			<-block2
		}
		snapEmits.Add(1)
		return nil
	}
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
		nil,
		":1.11",
		4,
		func(uint64, string) { overflowCalls.Add(1) },
		func(uint64) { writeFailCalls.Add(1) },
	)
	s2b.emitFn = func(_ dbus.ObjectPath, _ string, _ ...any) error {
		select {
		case entered3 <- struct{}{}:
		default:
		}
		<-block3
		return nil
	}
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
	s3 := newSignalSender(3, nil, nil, ":1.12", 4, nil, func(uint64) { writeFailCalls.Add(1) })
	s3.emitFn = func(_ dbus.ObjectPath, _ string, _ ...any) error { return errors.New("broken pipe") }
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
	sSync.cancelWindowAnnouncements(1)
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
