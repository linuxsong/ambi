//go:build linux && !android && (amd64 || arm64)

package atspi

import (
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
	if ok, ov := s.enqueueOrdered(makeAnnouncementSignal(appRootPath, "blocker", false)); !ok || ov {
		t.Fatalf("blocker enqueue = (%v, %v)", ok, ov)
	}
	<-enteredCh

	// Fill ordered queue to exact cap (256) without overflow.
	for i := range defaultOrderedEventCap {
		ok, ov := s.enqueueOrdered(makeAnnouncementSignal(appRootPath, fmt.Sprintf("m%d", i), false))
		if !ok || ov {
			t.Fatalf("enqueue %d/%d = (%v, %v), want (true, false)", i+1, defaultOrderedEventCap, ok, ov)
		}
	}
	if overflowCalls.Load() != 0 {
		t.Fatalf("overflow triggered prematurely at exact cap: %d", overflowCalls.Load())
	}

	// cap+1 MUST trigger overflow immediately without blocking.
	ok, ov := s.enqueueOrdered(makeAnnouncementSignal(appRootPath, "overflow", false))
	if ok || !ov {
		t.Fatalf("cap+1 enqueue = (%v, %v), want (false, true)", ok, ov)
	}
	if overflowCalls.Load() != 1 {
		t.Fatalf("overflowCalls = %d, want 1", overflowCalls.Load())
	}
	// Post-overflow enqueues are rejected cleanly.
	if ok2, ov2 := s.enqueueOrdered(makeAnnouncementSignal(appRootPath, "after", false)); ok2 || ov2 {
		t.Fatalf("post-overflow enqueue = (%v, %v), want (false, false)", ok2, ov2)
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
	s2.enqueueOrdered(makeAnnouncementSignal(appRootPath, "hold", false))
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
	s2b.enqueueOrdered(makeAnnouncementSignal(appRootPath, "hold2", false))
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
	s3 := newSignalSender(3, nil, ":1.12", 4, nil, func(uint64) { writeFailCalls.Add(1) })
	s3.emitFn = func(_ dbus.ObjectPath, _ string, _ ...any) error { return errors.New("broken pipe") }
	s3.markReady()
	s3.waitDone()
	if writeFailCalls.Load() != 1 {
		t.Fatalf("writeFailCalls = %d, want 1", writeFailCalls.Load())
	}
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

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		orderedCap:    4,
		backoffFn:     func(int) time.Duration { return 15 * time.Millisecond },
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
	w.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "OverflowWin", W: 100, H: 80, Checked: -1})
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1, HasAnnounceListener: true,
	})
	waitUntil(t, "initial active", func() bool {
		drainPosted()
		active, _, _ := mgr.windowTarget(w.winID)
		return active && w.Publishes()
	})
	w.Update()
	oldEpoch := w.winEpoch
	oldPath := formatNodePath(oldEpoch, mgr.snapshot.Load().windows[oldEpoch].rootID)
	regSrv.mu.Lock()
	appBus1 := regSrv.embeds[0].Name
	regSrv.mu.Unlock()

	// Deterministically fill the active sender's ordered queue to exact cap (4)
	// under sender.mu so the next enqueueOrdered hits cap+1 regardless of bus speed.
	mgr.pubMu.Lock()
	sender := mgr.pubSender
	mgr.pubMu.Unlock()
	if sender == nil {
		t.Fatal("expected active sender")
	}
	sender.mu.Lock()
	for len(sender.ordered) < sender.orderedCap {
		sender.ordered = append(sender.ordered, makeAnnouncementSignal(appRootPath, "fill", false))
	}
	sender.mu.Unlock()
	accepted, overflowed := sender.enqueueOrdered(makeAnnouncementSignal(appRootPath, "overflow", false))
	if accepted || !overflowed {
		t.Fatalf("cap+1 enqueueOrdered = (%v, %v), want (false, true)", accepted, overflowed)
	}
	waitUntil(t, "overflow triggers reconnect recovery", func() bool {
		drainPosted()
		return mgr.overflowRecoveries.Load() >= 1 && regSrv.embedCount() >= 2
	})
	waitUntil(t, "window reattached with new winEpoch", func() bool {
		drainPosted()
		active, ep, _ := mgr.windowTarget(w.winID)
		return active && ep > oldEpoch && w.Publishes()
	})
	// Re-stage tree after reconnect deactivation and confirm new Cache.GetItems & old path UnknownObject.
	w.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "OverflowRecovered", W: 100, H: 80, Checked: -1})
	w.Update()
	regSrv.mu.Lock()
	appBus2 := regSrv.embeds[len(regSrv.embeds)-1].Name
	regSrv.mu.Unlock()
	if got := dbusErrName(clientConn.Object(appBus1, oldPath).Call(accessibleIface+".GetRole", 0).Err); got != errUnknownObject && got != "org.freedesktop.DBus.Error.ServiceUnknown" {
		t.Fatalf("old epoch path after reconnect err = %s", got)
	}
	var items []cacheItem
	if err := clientConn.Object(appBus2, cachePath).Call(cacheIface+".GetItems", 0).Store(&items); err != nil || len(items) != 2 || items[1].Name != "OverflowRecovered" {
		t.Fatalf("recovered Cache.GetItems = (%+v, %v)", items, err)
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
			for i := range 6 {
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
}
