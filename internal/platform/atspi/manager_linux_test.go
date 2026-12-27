//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"bufio"
	"context"
	"image"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func startIsolatedBus(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_ATSPI_CONSTANTS") == "1" {
			t.Fatalf("dbus-daemon required when AMBI_REQUIRE_ATSPI_CONSTANTS=1: %v", err)
		}
		t.Skip("dbus-daemon unavailable")
	}
	cmd := exec.Command(bin, "--session", "--nofork", "--address=unix:tmpdir="+t.TempDir(), "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return addr[:len(addr)-1]
}

func dialPrivateBus(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	c, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

type fakeSocketRegistry struct {
	mu      sync.Mutex
	embeds  []objectRef
	onEmbed func(plug objectRef) (objectRef, *dbus.Error)
}

func (f *fakeSocketRegistry) Embed(plug objectRef) (objectRef, *dbus.Error) {
	f.mu.Lock()
	f.embeds = append(f.embeds, plug)
	cb := f.onEmbed
	f.mu.Unlock()
	if cb != nil {
		return cb(plug)
	}
	return objectRef{Name: "org.a11y.atspi.Registry", Path: appRootPath}, nil
}

func (f *fakeSocketRegistry) embedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.embeds)
}

func waitUntil(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

type fakeStatusBus struct {
	mu      sync.Mutex
	reports []func(linuxdesktop.ATSPIStatus)
	latest  linuxdesktop.ATSPIStatus
	has     bool
}

func (b *fakeStatusBus) observe(ctx context.Context, onChange func(linuxdesktop.ATSPIStatus)) {
	b.mu.Lock()
	b.reports = append(b.reports, onChange)
	has, latest := b.has, b.latest
	b.mu.Unlock()
	if has {
		onChange(latest)
	}
	<-ctx.Done()
}

func (b *fakeStatusBus) push(s linuxdesktop.ATSPIStatus) {
	b.mu.Lock()
	b.latest = s
	b.has = true
	cbs := append([]func(linuxdesktop.ATSPIStatus){}, b.reports...)
	b.mu.Unlock()
	for _, cb := range cbs {
		cb(s)
	}
}

func TestManagerLifecycleMultiWindowAndRecovery(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	clientConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner1 := regConn.Names()[0]

	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		onExternal:    func() {},
	})

	posted := make(chan func(), 64)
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
	waitPosted := func(desc string, cond func() bool) {
		t.Helper()
		waitUntil(t, desc, func() bool {
			drainPosted()
			return cond()
		})
	}
	var changes atomic.Int32
	post := func(fn func()) { posted <- fn }
	changed := func() { changes.Add(1) }

	w1 := newWindowAdapter(mgr, nil, 1, post, changed)
	w1.SetRoot(&platform.AXNode{ID: "w1", Role: "window", Label: "Win1", W: 200, H: 150, Checked: -1, Children: []*platform.AXNode{
		{ID: "b1", Role: "button", Label: "B1", X: 10, Y: 10, W: 50, H: 20, Checked: -1},
	}})

	// Pending state: Embed executes once against unique name targetOwner, GetChildren() == [].
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner1, ListenerCount: 0,
	})
	waitUntil(t, "Embed in Pending", func() bool { return regSrv.embedCount() == 1 })
	drainPosted()
	if w1.Publishes() {
		t.Fatal("window must not publish in Pending")
	}
	regSrv.mu.Lock()
	appRef := regSrv.embeds[0]
	regSrv.mu.Unlock()
	var kids []objectRef
	if err := clientConn.Object(appRef.Name, appRootPath).Call(accessibleIface+".GetChildren", 0).Store(&kids); err != nil || len(kids) != 0 {
		t.Fatalf("Pending GetChildren = (%v, %v), want empty", kids, err)
	}

	// Pending -> Active -> Pending -> Active must reuse the same connection without re-embedding.
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner1, ListenerCount: 1,
	})
	waitPosted("w1 target active", func() bool {
		active, _, _ := mgr.windowTarget(w1.winID)
		return active && w1.Publishes()
	})
	w1.Update()
	if !w1.Publishes() || regSrv.embedCount() != 1 {
		t.Fatalf("Pending->Active publishes=%v embeds=%d", w1.Publishes(), regSrv.embedCount())
	}
	if err := clientConn.Object(appRef.Name, appRootPath).Call(accessibleIface+".GetChildren", 0).Store(&kids); err != nil || len(kids) != 1 {
		t.Fatalf("Active GetChildren = (%v, %v), want 1 window", kids, err)
	}
	w1Path := kids[0].Path
	w1Epoch := w1.winEpoch

	// Open second window while w1 is active: w1 keeps its epoch and continues publishing updates.
	w2 := newWindowAdapter(mgr, nil, 1, post, changed)
	w2.SetRoot(&platform.AXNode{ID: "w2", Role: "window", Label: "Win2", W: 100, H: 100, Checked: -1})
	waitPosted("w2 target active", func() bool {
		active, _, _ := mgr.windowTarget(w2.winID)
		return active && w2.Publishes()
	})
	w2.Update()
	if w1.winEpoch != w1Epoch {
		t.Fatalf("opening w2 changed w1 epoch: %d -> %d", w1Epoch, w1.winEpoch)
	}
	// Verify w1 can still commit updates after sibling w2 joined.
	w1.SetWindowBounds(image.Rect(10, 20, 210, 170), image.Rect(10, 20, 210, 170))
	var ext rectWire
	if err := clientConn.Object(appRef.Name, w1Path).Call(componentIface+".GetExtents", 0, uint32(CoordScreen)).Store(&ext); err != nil || ext != (rectWire{10, 20, 200, 150}) {
		t.Fatalf("w1 SetWindowBounds after w2 join = (%+v, %v)", ext, err)
	}

	// Close w1: its old path immediately returns UnknownObject; w2 remains healthy.
	if err := clientConn.Object(appRef.Name, appRootPath).Call(accessibleIface+".GetChildren", 0).Store(&kids); err != nil || len(kids) != 2 {
		t.Fatalf("two-window GetChildren = (%v, %v)", kids, err)
	}
	w2Path := kids[1].Path
	w1.Close()
	if err := dbusErrName(clientConn.Object(appRef.Name, w1Path).Call(accessibleIface+".GetRole", 0).Err); err != errUnknownObject {
		t.Fatalf("closed w1 path err = %s, want UnknownObject", err)
	}
	if err := clientConn.Object(appRef.Name, w2Path).Call(accessibleIface+".GetRole", 0).Err; err != nil {
		t.Fatalf("surviving w2 broken after w1 close: %v", err)
	}

	// Active -> Pending -> Active must NOT re-embed.
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner1, ListenerCount: 0,
	})
	waitPosted("Pending after listener drop", func() bool {
		active, _, _ := mgr.windowTarget(w2.winID)
		return !active && !w2.Publishes() && w2.root == nil
	})
	if w2.Publishes() || regSrv.embedCount() != 1 || w2.root != nil {
		t.Fatalf("Active->Pending publishes=%v embeds=%d root=%v", w2.Publishes(), regSrv.embedCount(), w2.root)
	}
	// Deactivation must have cleared w2.root so reactivation never republishes a stale tree.
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner1, ListenerCount: 1,
	})
	waitPosted("Active restored", func() bool {
		active, _, _ := mgr.windowTarget(w2.winID)
		return active && w2.Publishes()
	})
	w2.Update()
	if err := clientConn.Object(appRef.Name, appRootPath).Call(accessibleIface+".GetChildren", 0).Store(&kids); err != nil || len(kids) != 0 {
		t.Fatalf("reactivation without SetRoot published stale tree: (%v, %v)", kids, err)
	}
	w2.SetRoot(&platform.AXNode{ID: "w2", Role: "window", Label: "Win2-Re", W: 100, H: 100, Checked: -1})
	w2.Update()
	if err := clientConn.Object(appRef.Name, appRootPath).Call(accessibleIface+".GetChildren", 0).Store(&kids); err != nil || len(kids) != 1 {
		t.Fatalf("reactivation after SetRoot GetChildren = (%v, %v), want 1", kids, err)
	}
	if regSrv.embedCount() != 1 {
		t.Fatalf("Pending<->Active re-embedded: count=%d", regSrv.embedCount())
	}

	// Registry owner switch recovers surviving w2 onto a new connection and new winEpoch.
	regConn2 := dialPrivateBus(t, addr)
	regSrv2 := &fakeSocketRegistry{}
	if err := regConn2.Export(regSrv2, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner2 := regConn2.Names()[0]
	oldW2Epoch := w2.winEpoch
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner2, ListenerCount: 1,
	})
	waitUntil(t, "Embed on new registry owner", func() bool { return regSrv2.embedCount() == 1 })
	waitPosted("w2 recovered active on new epoch", func() bool {
		active, ep, _ := mgr.windowTarget(w2.winID)
		return active && ep > oldW2Epoch && w2.Publishes() && w2.winEpoch > oldW2Epoch
	})
	// Coalesced registry switch may either enter the deactivation branch (clearing
	// w2.root) or the same-state epoch-swap branch (preserving w2.root). Re-stage
	// explicitly and verify publication onto the new registry owner and epoch.
	w2.SetRoot(&platform.AXNode{ID: "w2", Role: "window", Label: "Win2-Recovered", W: 100, H: 100, Checked: -1})
	w2.Update()
	regSrv2.mu.Lock()
	appRef2 := regSrv2.embeds[0]
	regSrv2.mu.Unlock()
	if err := clientConn.Object(appRef2.Name, appRootPath).Call(accessibleIface+".GetChildren", 0).Store(&kids); err != nil || len(kids) != 1 {
		t.Fatalf("registry recovery GetChildren = (%v, %v), want 1", kids, err)
	}
	if w2.winEpoch <= oldW2Epoch || !w2.Publishes() {
		t.Fatalf("registry recovery epoch=%d (old=%d) publishes=%v", w2.winEpoch, oldW2Epoch, w2.Publishes())
	}

	// Closing the last window stops the manager cleanly.
	w2.Close()
	waitUntil(t, "manager returns to idle", func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return mgr.state == mgrIdle
	})
}

func TestWindowAdapterSameStateEpochSwapAndCloseUnsynced(t *testing.T) {
	mgr := newBusManager(busManagerConfig{
		observeStatus: func(ctx context.Context, _ func(linuxdesktop.ATSPIStatus)) { <-ctx.Done() },
		onExternal:    func() {},
	})
	var changedCount atomic.Int32
	// Construct adapters without spawning a competing coordinator loop so this
	// unit test deterministically exercises epoch swaps and unsynced Close.
	newDetached := func(changed func()) *WindowAdapter {
		a := &WindowAdapter{
			mgr:     mgr,
			winID:   mgr.nextWinID.Add(1),
			order:   mgr.nextOrder.Add(1),
			post:    func(func()) {},
			changed: changed,
			scale:   1,
		}
		mgr.mu.Lock()
		mgr.pubMu.Lock()
		mgr.registrationVersion++
		mgr.windows[a.winID] = a
		mgr.pubMu.Unlock()
		mgr.mu.Unlock()
		return a
	}
	a := newDetached(func() { changedCount.Add(1) })
	a.SetRoot(&platform.AXNode{ID: "r", Role: "window", Label: "Swap", W: 50, H: 50, Checked: -1})

	// Seed active epoch 100 and sync.
	mgr.mu.Lock()
	mgr.pubMu.Lock()
	q1 := newEpochWriteQueue(1, 100)
	mgr.pubState = PubActive
	mgr.pubConnGen = 1
	mgr.policyGen = 1
	mgr.allowedEpochs[100] = &epochBinding{winID: a.winID, winEpoch: 100, order: a.order, queue: q1}
	mgr.winEpochByWinID[a.winID] = 100
	mgr.storeSnapshotLocked(1, map[uint64]*winSnapshot{100: {winID: a.winID, winEpoch: 100, queue: q1}})
	mgr.pubMu.Unlock()
	mgr.mu.Unlock()

	a.syncFromManager()
	a.Update()
	if !a.active || a.winEpoch != 100 || len(a.byKey) == 0 {
		t.Fatalf("initial sync/update failed: active=%v epoch=%d keys=%d", a.active, a.winEpoch, len(a.byKey))
	}
	prevPubEpoch := a.pubEpoch
	prevChanged := changedCount.Load()

	// Swap to epoch 101 while staying active: syncFromManager must clear byKey,
	// bump pubEpoch, update policyGen, set dirty=true, and invoke changed().
	mgr.mu.Lock()
	mgr.pubMu.Lock()
	q2 := newEpochWriteQueue(2, 101)
	mgr.pubConnGen = 2
	mgr.policyGen = 2
	delete(mgr.allowedEpochs, 100)
	mgr.allowedEpochs[101] = &epochBinding{winID: a.winID, winEpoch: 101, order: a.order, queue: q2}
	mgr.winEpochByWinID[a.winID] = 101
	mgr.storeSnapshotLocked(2, map[uint64]*winSnapshot{101: {winID: a.winID, winEpoch: 101, queue: q2}})
	mgr.pubMu.Unlock()
	mgr.mu.Unlock()

	a.syncFromManager()
	if a.winEpoch != 101 || a.policyGen != 2 || a.pubEpoch <= prevPubEpoch || !a.dirty || len(a.byKey) != 0 || changedCount.Load() <= prevChanged {
		t.Fatalf("same-state epoch swap incomplete: epoch=%d policy=%d pubEpoch=%d dirty=%v keys=%d changed=%d",
			a.winEpoch, a.policyGen, a.pubEpoch, a.dirty, len(a.byKey), changedCount.Load())
	}
	// Running Update() alone (without SetRoot) rebuilds onto epoch 101.
	a.Update()
	snap := mgr.snapshot.Load()
	if snap == nil || snap.windows[101] == nil || snap.windows[101].rootID == 0 {
		t.Fatalf("Update after epoch swap did not publish epoch 101: %+v", snap)
	}
	// Focus toggle on a static window refreshes StateActive immediately without Update(),
	// SetWindowBounds skips eager rebuild while dirty=true, and findAXNodeByID skips webview subtrees.
	a.SetFocused(true)
	snapFocused := mgr.snapshot.Load()
	if snapFocused == nil || snapFocused.windows[101] == nil {
		t.Fatalf("SetFocused snapshot missing epoch 101: %+v", snapFocused)
	}
	rootNode := snapFocused.windows[101].nodes[snapFocused.windows[101].rootID]
	if rootNode == nil || (rootNode.states[0]&(1<<uint32(StateActive))) == 0 {
		t.Fatalf("SetFocused(true) did not immediately publish StateActive: %+v", rootNode)
	}
	a.SetFocused(false)
	rootNode = mgr.snapshot.Load().windows[101].nodes[mgr.snapshot.Load().windows[101].rootID]
	if rootNode == nil || (rootNode.states[0]&(1<<uint32(StateActive))) != 0 {
		t.Fatalf("SetFocused(false) did not immediately clear StateActive: %+v", rootNode)
	}
	a.SetRoot(&platform.AXNode{ID: "r2", Role: "window", Label: "BoundsDirty", W: 60, H: 60, Checked: -1})
	if !a.dirty {
		t.Fatal("expected SetRoot to mark dirty=true")
	}
	prevSnap := mgr.snapshot.Load()
	a.SetWindowBounds(image.Rect(5, 6, 65, 66), image.Rect(5, 6, 65, 66))
	if mgr.snapshot.Load() != prevSnap || !a.dirty {
		t.Fatal("SetWindowBounds eagerly published while dirty=true")
	}
	a.Update()
	if a.dirty || mgr.snapshot.Load() == prevSnap {
		t.Fatal("Update did not flush dirty bounds snapshot")
	}
	// findUniqueAXNodeByID must skip nodes inside webview subtrees.
	webRoot := &platform.AXNode{
		ID: "w", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "wv", Role: "webview", Checked: -1, Children: []*platform.AXNode{{ID: "dup", Role: "button", Checked: -1}}},
		},
	}
	if got := findUniqueAXNodeByID(webRoot, "dup"); got != nil {
		t.Fatalf("findUniqueAXNodeByID leaked into webview subtree: %+v", got)
	}
	a.SetRoot(nil)
	a.Update()
	snapCleared := mgr.snapshot.Load()
	if snapCleared == nil || snapCleared.windows[101] == nil || snapCleared.windows[101].rootID != 0 {
		t.Fatalf("SetRoot(nil)+Update did not clear window tree: %+v", snapCleared)
	}

	// Register a second window with an unsynchronized winEpoch in winEpochByWinID,
	// then Close it before syncFromManager runs: Close must remove it immediately.
	b := newDetached(func() {})
	mgr.mu.Lock()
	mgr.pubMu.Lock()
	q3 := newEpochWriteQueue(2, 102)
	mgr.allowedEpochs[102] = &epochBinding{winID: b.winID, winEpoch: 102, order: b.order, queue: q3}
	mgr.winEpochByWinID[b.winID] = 102
	regBefore := mgr.registrationVersion
	mgr.pubMu.Unlock()
	mgr.mu.Unlock()

	b.Close()
	mgr.mu.Lock()
	mgr.pubMu.Lock()
	_, stillAllowed := mgr.allowedEpochs[102]
	_, stillMapped := mgr.winEpochByWinID[b.winID]
	regAfter := mgr.registrationVersion
	mgr.pubMu.Unlock()
	mgr.mu.Unlock()
	if stillAllowed || stillMapped || regAfter <= regBefore {
		t.Fatalf("Close did not remove unsynced epoch or bump registrationVersion: allowed=%v mapped=%v reg=%d->%d",
			stillAllowed, stillMapped, regBefore, regAfter)
	}
	if _, _, ok := q3.reserve(); ok {
		t.Fatal("unsynced window queue was not retired by Close")
	}
	a.Close()
}

func TestManagerStaleWriteFailDoesNotKillNewSession(t *testing.T) {
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]

	var failMu sync.Mutex
	var failFns []func()
	statusBus := &fakeStatusBus{}
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 10 * time.Millisecond },
		onExternal:    func() {},
		dialFn: func(ctx context.Context, rawAddr string, opts DialOptions) (*ManagedConn, error) {
			failMu.Lock()
			failFns = append(failFns, opts.OnWriteFail)
			failMu.Unlock()
			return DialManagedUnix(ctx, rawAddr, opts)
		},
	})
	w := newWindowAdapter(mgr, nil, 1, func(func()) {}, func() {})
	defer w.Close()
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "first session embedded", func() bool { return regSrv.embedCount() == 1 })

	// Trigger write failure on session 1 to force reconnect to session 2.
	failMu.Lock()
	fail1 := failFns[0]
	failMu.Unlock()
	fail1()
	waitUntil(t, "second session embedded", func() bool { return regSrv.embedCount() == 2 })

	gen2 := mgr.nextConnGen.Load()
	// Re-firing session 1's exclusive write-fail callback must NOT kill session 2.
	fail1()
	time.Sleep(80 * time.Millisecond)
	if mgr.nextConnGen.Load() != gen2 || regSrv.embedCount() != 2 {
		t.Fatalf("stale writeFailCh killed healthy session 2: gen=%d (want %d) embeds=%d", mgr.nextConnGen.Load(), gen2, regSrv.embedCount())
	}
}
