//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"context"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

const (
	defaultWriteTimeout = 2 * time.Second
	defaultEmbedTimeout = 5 * time.Second
)

type mgrState uint8

const (
	mgrIdle mgrState = iota
	mgrRunning
	mgrStopping
)

type embedState uint8

const (
	embedNone embedState = iota
	embedInFlight
	embedDone
)

type epochBinding struct {
	winID    uint64
	winEpoch uint64
	order    uint64
	queue    *epochWriteQueue
}

type registrationState struct {
	connGen       uint64
	busAddr       string
	embedState    embedState
	embeddedOwner string
}

type embedResult struct {
	connGen uint64
	owner   string
	err     error
}

type connSession struct {
	connGen     uint64
	busAddr     string
	mc          *ManagedConn
	router      *connRouter
	sender      *signalSender
	writeFailCh chan struct{}
	overflowCh  chan overflowEvent
	embedDoneCh chan embedResult
	embedCancel context.CancelFunc
	embedTimer  *time.Timer
}

type overflowEvent struct {
	connGen uint64
	reason  string
}

type windowSample struct {
	adapter *WindowAdapter
	winID   uint64
	order   uint64
}

// busManager coordinates one exported AT-SPI2 connection across all windows.
// Lock order: mu -> pubMu -> sender.mu. pendingMu -> queue.mu. embedMu and
// deadlineMu are independent leaf locks. No D-Bus I/O or UI Post runs while
// holding any lock.
type busManager struct {
	nextID              atomic.Uint64
	nextFallbackID      atomic.Uint64
	nextWinEpoch        atomic.Uint64
	nextIncarnation     atomic.Uint64
	nextConnGen         atomic.Uint64
	nextWinID           atomic.Uint64
	nextOrder           atomic.Uint64
	hasAnnounceListener atomic.Bool
	overflowRecoveries  atomic.Uint64

	mu      sync.Mutex
	state   mgrState
	windows map[uint64]*WindowAdapter
	cancel  context.CancelFunc
	wakeCh  chan struct{}

	pubMu               sync.Mutex
	policyGen           uint64
	pubState            PubState
	pubConnGen          uint64
	pubSender           *signalSender
	registrationVersion uint64
	allowedEpochs       map[uint64]*epochBinding
	winEpochByWinID     map[uint64]uint64

	snapshot atomic.Pointer[busSnapshot]

	// Coordinator-exclusive state.
	reg         registrationState
	session     *connSession
	backoff     *time.Timer
	backoffCh   <-chan time.Time
	backoffStep int

	observeStatus  func(context.Context, func(linuxdesktop.ATSPIStatus))
	dialFn         func(context.Context, string, DialOptions) (*ManagedConn, error)
	writeTimeout   time.Duration
	embedTimeout   time.Duration
	callTimeout    time.Duration
	orderedCap     int
	backoffFn      func(step int) time.Duration
	onExternal     func()
	wrapSenderEmit func(connGen uint64, orig func(dbus.ObjectPath, string, ...any) error) func(dbus.ObjectPath, string, ...any) error
}

var sharedBusManager = newBusManager(busManagerConfig{})

type busManagerConfig struct {
	observeStatus  func(context.Context, func(linuxdesktop.ATSPIStatus))
	dialFn         func(context.Context, string, DialOptions) (*ManagedConn, error)
	writeTimeout   time.Duration
	embedTimeout   time.Duration
	callTimeout    time.Duration
	orderedCap     int
	backoffFn      func(step int) time.Duration
	onExternal     func()
	wrapSenderEmit func(connGen uint64, orig func(dbus.ObjectPath, string, ...any) error) func(dbus.ObjectPath, string, ...any) error
}

func newBusManager(cfg busManagerConfig) *busManager {
	if cfg.observeStatus == nil {
		cfg.observeStatus = linuxdesktop.SubscribeATSPIStatus
	}
	if cfg.dialFn == nil {
		cfg.dialFn = DialManagedUnix
	}
	if cfg.writeTimeout <= 0 {
		cfg.writeTimeout = defaultWriteTimeout
	}
	if cfg.embedTimeout <= 0 {
		cfg.embedTimeout = defaultEmbedTimeout
	}
	if cfg.callTimeout <= 0 {
		cfg.callTimeout = defaultCallTimeout
	}
	if cfg.orderedCap <= 0 {
		cfg.orderedCap = defaultOrderedEventCap
	}
	if cfg.backoffFn == nil {
		cfg.backoffFn = defaultManagerBackoff
	}
	if cfg.onExternal == nil {
		cfg.onExternal = func() {
			platform.NoteExternalEvent(platform.ExternalEventAccessibility)
		}
	}
	m := &busManager{
		windows:         make(map[uint64]*WindowAdapter),
		wakeCh:          make(chan struct{}, 1),
		allowedEpochs:   make(map[uint64]*epochBinding),
		winEpochByWinID: make(map[uint64]uint64),
		observeStatus:   cfg.observeStatus,
		dialFn:          cfg.dialFn,
		writeTimeout:    cfg.writeTimeout,
		embedTimeout:    cfg.embedTimeout,
		callTimeout:     cfg.callTimeout,
		orderedCap:      cfg.orderedCap,
		backoffFn:       cfg.backoffFn,
		onExternal:      cfg.onExternal,
		wrapSenderEmit:  cfg.wrapSenderEmit,
	}
	m.snapshot.Store(&busSnapshot{})
	return m
}

func (m *busManager) allocFallbackID() uint64 {
	return fallbackSlotBase + m.nextFallbackID.Add(1)
}

func (m *busManager) enqueueAnnouncement(winID, policyGen, winEpoch uint64, message string, assertive bool) {
	m.pubMu.Lock()
	b, ok := m.allowedEpochs[winEpoch]
	if m.pubState != PubActive || m.policyGen != policyGen || !ok || b.winID != winID || m.pubSender == nil {
		m.pubMu.Unlock()
		return
	}
	sender := m.pubSender
	snap := m.snapshot.Load()
	path := appRootPath
	if snap != nil && snap.connGen == m.pubConnGen {
		if ws := snap.windows[winEpoch]; ws != nil && ws.rootID != 0 {
			path = formatNodePath(winEpoch, ws.rootID)
		}
	}
	// Hold pubMu across enqueueOrdered (lock order mu -> pubMu -> sender.mu) so
	// announcements never land after a concurrent withdrawPublication snapshot.
	sender.enqueueOrdered(makeAnnouncementSignal(winID, path, message, assertive))
	m.pubMu.Unlock()
}

func (m *busManager) cancelWindowAnnouncements(winID uint64) {
	if m == nil || winID == 0 {
		return
	}
	m.pubMu.Lock()
	cutoff := fallbackSlotBase + m.nextFallbackID.Load()
	// Strip the canceled fallback slot from m.snapshot in place without pushing
	// a snapshot to pubSender, keeping GetItems()/reconnect clean without
	// preemptively publishing a dirty root.
	if cur := m.snapshot.Load(); cur != nil && cur.connGen == m.pubConnGen {
		if ep, ok := m.winEpochByWinID[winID]; ok {
			if ws := cur.windows[ep]; ws != nil && ws.fallbackSlotID != 0 && ws.fallbackSlotID <= cutoff {
				m.snapshot.Store(cloneSnapshotWithoutFallbackNode(cur, ep, ws.fallbackSlotID))
			}
		}
	}
	m.pubSender.cancelWindowAnnouncements(winID, cutoff)
	m.pubMu.Unlock()
}

func defaultManagerBackoff(step int) time.Duration {
	d := 100 * time.Millisecond
	for range step {
		d *= 2
		if d >= 5*time.Second {
			return 5 * time.Second
		}
	}
	return d
}

func notifyWake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (m *busManager) noteExternal() {
	if m.onExternal != nil {
		m.onExternal()
	}
}

func (m *busManager) registerWindow(a *WindowAdapter) {
	m.mu.Lock()
	m.pubMu.Lock()
	m.registrationVersion++
	m.windows[a.winID] = a
	if m.state == mgrIdle {
		m.state = mgrRunning
		ctx, cancel := context.WithCancel(context.Background())
		m.cancel = cancel
		go m.run(ctx)
	}
	m.pubMu.Unlock()
	m.mu.Unlock()
	notifyWake(m.wakeCh)
}

func (m *busManager) unregisterWindow(a *WindowAdapter) {
	var retireQueues []*epochWriteQueue
	var cancel context.CancelFunc

	m.mu.Lock()
	m.pubMu.Lock()
	delete(m.windows, a.winID)
	m.registrationVersion++
	removedEpochs := m.removeWindowEpochsLocked(a.winID, a.winEpoch, &retireQueues)
	if len(removedEpochs) > 0 {
		m.storeSnapshotWithoutEpochsLocked(removedEpochs)
	}
	if len(m.windows) == 0 && m.state == mgrRunning {
		m.state = mgrStopping
		cancel = m.cancel
		m.cancel = nil
	}
	m.pubMu.Unlock()
	m.mu.Unlock()

	for _, q := range retireQueues {
		q.retire()
	}
	if cancel != nil {
		cancel()
		return
	}
	notifyWake(m.wakeCh)
}

func (m *busManager) removeWindowEpochsLocked(winID, knownEpoch uint64, retireQueues *[]*epochWriteQueue) []uint64 {
	var removed []uint64
	if knownEpoch != 0 {
		if b, ok := m.allowedEpochs[knownEpoch]; ok {
			*retireQueues = append(*retireQueues, b.queue)
			delete(m.allowedEpochs, knownEpoch)
			removed = append(removed, knownEpoch)
		}
	}
	if mappedEpoch, ok := m.winEpochByWinID[winID]; ok {
		if b, exists := m.allowedEpochs[mappedEpoch]; exists {
			*retireQueues = append(*retireQueues, b.queue)
			delete(m.allowedEpochs, mappedEpoch)
			removed = append(removed, mappedEpoch)
		}
		delete(m.winEpochByWinID, winID)
	}
	return removed
}

func (m *busManager) storeSnapshotWithoutEpochsLocked(removed []uint64) {
	cur := m.snapshot.Load()
	if cur == nil || len(cur.windows) == 0 {
		return
	}
	nextWindows := make(map[uint64]*winSnapshot, len(cur.windows))
	for ep, ws := range cur.windows {
		if slices.Contains(removed, ep) {
			continue
		}
		nextWindows[ep] = ws
	}
	m.storeSnapshotLocked(cur.connGen, nextWindows)
}

func (m *busManager) storeSnapshotLocked(connGen uint64, windows map[uint64]*winSnapshot) {
	m.storeSnapshotModeLocked(connGen, windows, false)
}

func (m *busManager) storeSnapshotModeLocked(connGen uint64, windows map[uint64]*winSnapshot, preserveStep bool) {
	rootEpochs, sortedEpochs := computeSnapshotOrders(windows)
	nextSnap := &busSnapshot{
		connGen:      connGen,
		windows:      windows,
		rootEpochs:   rootEpochs,
		sortedEpochs: sortedEpochs,
	}
	m.snapshot.Store(nextSnap)
	if m.pubSender == nil || m.pubSender.connGen != connGen {
		return
	}
	if preserveStep {
		m.pubSender.publishOrderedSnapshot(nextSnap)
		return
	}
	m.pubSender.publishSnapshot(nextSnap)
}

func computeSnapshotOrders(windows map[uint64]*winSnapshot) (rootEpochs, sortedEpochs []uint64) {
	if len(windows) == 0 {
		return nil, nil
	}
	sortedEpochs = make([]uint64, 0, len(windows))
	type rootEntry struct {
		epoch uint64
		order uint64
	}
	roots := make([]rootEntry, 0, len(windows))
	for ep, ws := range windows {
		sortedEpochs = append(sortedEpochs, ep)
		if ws != nil && ws.rootID != 0 {
			roots = append(roots, rootEntry{epoch: ep, order: ws.order})
		}
	}
	slices.Sort(sortedEpochs)
	slices.SortFunc(roots, func(a, b rootEntry) int {
		if a.order < b.order {
			return -1
		}
		if a.order > b.order {
			return 1
		}
		if a.epoch < b.epoch {
			return -1
		}
		if a.epoch > b.epoch {
			return 1
		}
		return 0
	})
	rootEpochs = make([]uint64, len(roots))
	for i, r := range roots {
		rootEpochs[i] = r.epoch
	}
	return rootEpochs, sortedEpochs
}

func (m *busManager) windowTarget(winID uint64) (active bool, winEpoch, policyGen uint64) {
	m.pubMu.Lock()
	defer m.pubMu.Unlock()
	if m.pubState != PubActive {
		return false, 0, m.policyGen
	}
	ep, ok := m.winEpochByWinID[winID]
	if !ok || m.allowedEpochs[ep] == nil {
		return false, 0, m.policyGen
	}
	return true, ep, m.policyGen
}

func (m *busManager) commitWindowSnapshot(winID, policyGen, winEpoch uint64, ws *winSnapshot) bool {
	return m.commitWindowSnapshotMode(winID, policyGen, winEpoch, ws, false)
}

func (m *busManager) commitWindowSnapshotMode(winID, policyGen, winEpoch uint64, ws *winSnapshot, preserveStep bool) bool {
	m.pubMu.Lock()
	defer m.pubMu.Unlock()
	b, ok := m.allowedEpochs[winEpoch]
	if m.pubState != PubActive || m.policyGen != policyGen || !ok || b.winID != winID {
		return false
	}
	ws.queue = b.queue
	ws.order = b.order
	cur := m.snapshot.Load()
	nextWindows := make(map[uint64]*winSnapshot, len(m.allowedEpochs))
	var prevWS *winSnapshot
	if cur != nil && cur.connGen == m.pubConnGen {
		maps.Copy(nextWindows, cur.windows)
		prevWS = cur.windows[winEpoch]
	}
	if !preserveStep && windowHasTextChange(prevWS, ws) {
		preserveStep = true
	}
	nextWindows[winEpoch] = ws
	m.storeSnapshotModeLocked(m.pubConnGen, nextWindows, preserveStep)
	return true
}

func (m *busManager) clearWindowTree(winID, policyGen, winEpoch uint64) bool {
	return m.commitWindowSnapshot(winID, policyGen, winEpoch, &winSnapshot{
		winID:    winID,
		winEpoch: winEpoch,
	})
}

func (m *busManager) postDrainForEpoch(winEpoch uint64, q *epochWriteQueue) {
	m.mu.Lock()
	m.pubMu.Lock()
	b := m.allowedEpochs[winEpoch]
	var a *WindowAdapter
	if b != nil && b.queue == q {
		a = m.windows[b.winID]
	}
	m.pubMu.Unlock()
	m.mu.Unlock()
	if a == nil || a.post == nil {
		q.retire()
		return
	}
	a.post(func() {
		a.drainWriteQueue(q)
	})
}

type managerGen struct {
	ctx context.Context
}

func (m *busManager) run(initialCtx context.Context) {
	cur := managerGen{ctx: initialCtx}
	for {
		m.runGen(cur.ctx)
		nextCtx, restart := m.finishGen()
		if !restart {
			return
		}
		cur = managerGen{ctx: nextCtx}
	}
}

func (m *busManager) finishGen() (context.Context, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.windows) > 0 {
		m.state = mgrRunning
		ctx, cancel := context.WithCancel(context.Background())
		m.cancel = cancel
		return ctx, true
	}
	m.state = mgrIdle
	m.cancel = nil
	return nil, false
}

func (m *busManager) runGen(ctx context.Context) {
	obsCtx, cancelObs := context.WithCancel(ctx)
	statusWake := make(chan struct{}, 1)
	var latestStatus atomic.Pointer[linuxdesktop.ATSPIStatus]
	obsDone := make(chan struct{})
	go func() {
		defer close(obsDone)
		m.observeStatus(obsCtx, func(s linuxdesktop.ATSPIStatus) {
			cp := s
			latestStatus.Store(&cp)
			notifyWake(statusWake)
		})
	}()
	defer func() {
		cancelObs()
		m.stopBackoff()
		m.withdrawPublication(PubDisconnected)
		m.destroySession()
		<-obsDone
	}()

	loadStatus := func() linuxdesktop.ATSPIStatus {
		if p := latestStatus.Load(); p != nil {
			return *p
		}
		return linuxdesktop.ATSPIStatus{}
	}

	for {
		m.reconcile(ctx, loadStatus())
		select {
		case <-ctx.Done():
			return
		case <-m.wakeCh:
		case <-statusWake:
		case <-m.backoffCh:
			m.backoffCh = nil
			m.backoff = nil
		case <-m.sessionConnDone():
			m.handleSessionFailure()
		case <-m.sessionWriteFailCh():
			m.handleSessionFailure()
		case ev := <-m.sessionOverflowCh():
			if m.session != nil && ev.connGen == m.session.connGen {
				m.overflowRecoveries.Add(1)
				m.handleSessionFailure()
			}
		case res := <-m.sessionEmbedDoneCh():
			m.handleEmbedResult(res)
		}
	}
}

func (m *busManager) sessionConnDone() <-chan struct{} {
	if m.session == nil || m.session.mc == nil || m.session.mc.Conn() == nil {
		return nil
	}
	return m.session.mc.Conn().Context().Done()
}

func (m *busManager) sessionWriteFailCh() <-chan struct{} {
	if m.session == nil {
		return nil
	}
	return m.session.writeFailCh
}

func (m *busManager) sessionOverflowCh() <-chan overflowEvent {
	if m.session == nil {
		return nil
	}
	return m.session.overflowCh
}

func (m *busManager) sessionEmbedDoneCh() <-chan embedResult {
	if m.session == nil || m.reg.embedState != embedInFlight {
		return nil
	}
	return m.session.embedDoneCh
}

func (m *busManager) stopBackoff() {
	if m.backoff != nil {
		m.backoff.Stop()
		m.backoff = nil
	}
	m.backoffCh = nil
}

func (m *busManager) scheduleBackoff() {
	if m.backoff != nil {
		return
	}
	d := m.backoffFn(m.backoffStep)
	m.backoffStep++
	m.backoff = time.NewTimer(d)
	m.backoffCh = m.backoff.C
}

func (m *busManager) handleSessionFailure() {
	m.withdrawPublication(PubDisconnected)
	m.destroySession()
	m.scheduleBackoff()
}

func (m *busManager) handleEmbedResult(res embedResult) {
	if m.session == nil || res.connGen != m.session.connGen || m.reg.embedState != embedInFlight {
		return
	}
	if m.session.embedTimer != nil {
		m.session.embedTimer.Stop()
		m.session.embedTimer = nil
	}
	if m.session.embedCancel != nil {
		m.session.embedCancel()
		m.session.embedCancel = nil
	}
	if res.err != nil {
		// Ambiguous Embed state: destroy the session and reconnect cleanly.
		m.handleSessionFailure()
		return
	}
	m.reg.embedState = embedDone
	m.reg.embeddedOwner = res.owner
	m.backoffStep = 0
	if m.session.sender != nil {
		m.session.sender.markReady()
	}
}

func (m *busManager) destroySession() {
	sess := m.session
	m.session = nil
	m.reg = registrationState{}
	m.pubMu.Lock()
	if sess != nil && m.pubSender == sess.sender {
		m.pubSender = nil
	}
	m.pubMu.Unlock()
	if sess == nil {
		return
	}
	if sess.embedTimer != nil {
		sess.embedTimer.Stop()
	}
	if sess.embedCancel != nil {
		sess.embedCancel()
	}
	if sess.sender != nil {
		sess.sender.beginClose()
	}
	if sess.router != nil {
		sess.router.Terminate()
	}
	if sess.mc != nil {
		_ = sess.mc.Close()
	}
	if sess.sender != nil {
		sess.sender.waitDone()
	}
}

func (m *busManager) sampleWindows() ([]windowSample, uint64) {
	m.mu.Lock()
	m.pubMu.Lock()
	regVer := m.registrationVersion
	samples := make([]windowSample, 0, len(m.windows))
	for id, a := range m.windows {
		samples = append(samples, windowSample{adapter: a, winID: id, order: a.order})
	}
	m.pubMu.Unlock()
	m.mu.Unlock()
	slices.SortFunc(samples, func(a, b windowSample) int {
		if a.order < b.order {
			return -1
		}
		if a.order > b.order {
			return 1
		}
		return 0
	})
	return samples, regVer
}

func (m *busManager) reconcile(ctx context.Context, status linuxdesktop.ATSPIStatus) {
	samples, regVer := m.sampleWindows()
	target := TargetPubState(len(samples) > 0, status)
	nextHasAnnounce := target == PubActive && status.HasAnnounceListener
	prevHasAnnounce := m.hasAnnounceListener.Swap(nextHasAnnounce)
	if target == PubDisconnected {
		m.stopBackoff()
		m.backoffStep = 0
		m.withdrawPublication(PubDisconnected)
		m.destroySession()
		return
	}
	if prevHasAnnounce != nextHasAnnounce && nextHasAnnounce {
		adapters := make([]*WindowAdapter, len(samples))
		for i, s := range samples {
			adapters[i] = s.adapter
		}
		postSyncAll(adapters)
	}
	if m.session != nil && m.session.busAddr != status.BusAddress {
		m.withdrawPublication(PubDisconnected)
		m.destroySession()
	}
	if m.session != nil && m.reg.embedState != embedNone && m.reg.embeddedOwner != status.RegistryOwner {
		m.withdrawPublication(PubDisconnected)
		m.destroySession()
	}
	if m.session == nil {
		if m.backoff != nil {
			return
		}
		if !m.openSession(ctx, status.BusAddress) {
			m.scheduleBackoff()
			return
		}
	}
	if m.reg.embedState == embedNone {
		m.startEmbed(ctx, status.RegistryOwner)
		return
	}
	if m.reg.embedState != embedDone {
		return
	}
	if target == PubPending {
		m.applyPending(samples)
		return
	}
	m.applyActive(samples, regVer)
}

func (m *busManager) openSession(ctx context.Context, busAddr string) bool {
	connGen := m.nextConnGen.Add(1)
	writeFailCh := make(chan struct{}, 1)
	overflowCh := make(chan overflowEvent, 1)
	router := newConnRouter(connGen, &m.snapshot, m.postDrainForEpoch, m.callTimeout, m.onExternal)
	m.pubMu.Lock()
	m.storeSnapshotLocked(connGen, nil)
	m.pubMu.Unlock()
	mc, err := m.dialFn(ctx, busAddr, DialOptions{
		Handler:             router,
		IncomingInterceptor: router.IncomingInterceptor,
		WriteTimeout:        m.writeTimeout,
		OnWriteFail: func() {
			notifyWake(writeFailCh)
		},
	})
	if err != nil {
		router.Terminate()
		return false
	}
	var busName string
	if names := mc.Conn().Names(); len(names) > 0 {
		busName = names[0]
		router.setBusName(busName)
	}
	var emitFn func(dbus.ObjectPath, string, ...any) error
	if m.wrapSenderEmit != nil {
		emitFn = m.wrapSenderEmit(connGen, mc.Conn().Emit)
	}
	sender := newSignalSender(
		connGen,
		mc.Conn(),
		emitFn,
		busName,
		m.orderedCap,
		func(gen uint64, reason string) {
			select {
			case overflowCh <- overflowEvent{connGen: gen, reason: reason}:
			default:
			}
			notifyWake(m.wakeCh)
		},
		func(uint64) {
			notifyWake(writeFailCh)
		},
	)
	m.pubMu.Lock()
	m.pubSender = sender
	m.pubMu.Unlock()
	m.session = &connSession{
		connGen:     connGen,
		busAddr:     busAddr,
		mc:          mc,
		router:      router,
		sender:      sender,
		writeFailCh: writeFailCh,
		overflowCh:  overflowCh,
		embedDoneCh: make(chan embedResult, 1),
	}
	m.reg = registrationState{
		connGen:    connGen,
		busAddr:    busAddr,
		embedState: embedNone,
	}
	return true
}

func (m *busManager) startEmbed(ctx context.Context, targetOwner string) {
	sess := m.session
	if sess == nil || targetOwner == "" {
		return
	}
	// Authorize RegistryOwner before Embed so immediate Set("Id") callbacks pass.
	sess.router.setExpectedRegistryOwner(targetOwner)
	m.reg.embedState = embedInFlight
	m.reg.embeddedOwner = targetOwner

	embedCtx, embedCancel := context.WithCancel(ctx)
	sess.embedCancel = embedCancel
	sess.embedTimer = time.AfterFunc(m.embedTimeout, func() {
		_ = sess.mc.Close()
	})

	conn := sess.mc.Conn()
	connGen := sess.connGen
	busName := sess.router.busNameString()
	doneCh := sess.embedDoneCh
	go func() {
		var reply objectRef
		err := conn.Object(targetOwner, appRootPath).
			CallWithContext(embedCtx, socketIface+".Embed", dbus.FlagNoAutoStart, objectRef{Name: busName, Path: appRootPath}).
			Store(&reply)
		doneCh <- embedResult{connGen: connGen, owner: targetOwner, err: err}
	}()
}

func (m *busManager) withdrawPublication(nextState PubState) {
	if nextState == PubDisconnected {
		m.hasAnnounceListener.Store(false)
	}
	var connGen uint64
	if nextState == PubPending && m.session != nil {
		connGen = m.session.connGen
	}
	var retireQueues []*epochWriteQueue
	var adapters []*WindowAdapter

	m.mu.Lock()
	m.pubMu.Lock()
	if m.pubState == nextState && m.pubConnGen == connGen && len(m.allowedEpochs) == 0 && len(m.winEpochByWinID) == 0 {
		m.pubMu.Unlock()
		m.mu.Unlock()
		return
	}
	m.policyGen++
	m.pubState = nextState
	m.pubConnGen = connGen
	cutoff := fallbackSlotBase + m.nextFallbackID.Load()
	for _, b := range m.allowedEpochs {
		if m.pubSender != nil {
			m.pubSender.cancelWindowAnnouncements(b.winID, cutoff)
		}
		retireQueues = append(retireQueues, b.queue)
	}
	clear(m.allowedEpochs)
	clear(m.winEpochByWinID)
	m.storeSnapshotLocked(connGen, nil)
	for _, a := range m.windows {
		adapters = append(adapters, a)
	}
	m.pubMu.Unlock()
	m.mu.Unlock()

	for _, q := range retireQueues {
		q.retire()
	}
	postSyncAll(adapters)
}

func (m *busManager) applyPending(samples []windowSample) {
	_ = samples
	m.withdrawPublication(PubPending)
}

func (m *busManager) applyActive(samples []windowSample, regVer uint64) {
	sess := m.session
	if sess == nil {
		return
	}
	var retireQueues []*epochWriteQueue
	var notify []*WindowAdapter

	m.mu.Lock()
	m.pubMu.Lock()
	if m.registrationVersion != regVer {
		m.pubMu.Unlock()
		m.mu.Unlock()
		notifyWake(m.wakeCh)
		return
	}
	changed, curWindows := m.syncActiveEpochsLocked(sess.connGen, samples, &retireQueues, &notify)
	if changed {
		m.storeSnapshotLocked(sess.connGen, curWindows)
	}
	m.pubMu.Unlock()
	m.mu.Unlock()

	for _, q := range retireQueues {
		q.retire()
	}
	postSyncAll(notify)
}

func (m *busManager) syncActiveEpochsLocked(
	connGen uint64,
	samples []windowSample,
	retireQueues *[]*epochWriteQueue,
	notify *[]*WindowAdapter,
) (bool, map[uint64]*winSnapshot) {
	freshConn := m.pubState != PubActive || m.pubConnGen != connGen
	changed := freshConn
	liveIDs := make(map[uint64]windowSample, len(samples))
	for _, s := range samples {
		liveIDs[s.winID] = s
	}
	cur := m.snapshot.Load()
	nextWindows := make(map[uint64]*winSnapshot, len(samples))
	if !freshConn && cur != nil && cur.connGen == connGen {
		maps.Copy(nextWindows, cur.windows)
	}
	if freshConn {
		for _, b := range m.allowedEpochs {
			*retireQueues = append(*retireQueues, b.queue)
		}
		clear(m.allowedEpochs)
		clear(m.winEpochByWinID)
	} else {
		cutoff := fallbackSlotBase + m.nextFallbackID.Load()
		for ep, b := range m.allowedEpochs {
			if _, ok := liveIDs[b.winID]; ok {
				continue
			}
			if m.pubSender != nil {
				m.pubSender.cancelWindowAnnouncements(b.winID, cutoff)
			}
			*retireQueues = append(*retireQueues, b.queue)
			delete(m.allowedEpochs, ep)
			delete(m.winEpochByWinID, b.winID)
			delete(nextWindows, ep)
			changed = true
		}
	}
	for _, s := range samples {
		if existingEp, ok := m.winEpochByWinID[s.winID]; ok && m.allowedEpochs[existingEp] != nil {
			continue
		}
		ep := m.nextWinEpoch.Add(1)
		q := newEpochWriteQueue(connGen, ep)
		m.allowedEpochs[ep] = &epochBinding{winID: s.winID, winEpoch: ep, order: s.order, queue: q}
		m.winEpochByWinID[s.winID] = ep
		nextWindows[ep] = &winSnapshot{winID: s.winID, winEpoch: ep, order: s.order, queue: q}
		*notify = append(*notify, s.adapter)
		changed = true
	}
	if freshConn {
		m.policyGen++
		m.pubState = PubActive
		m.pubConnGen = connGen
	}
	return changed, nextWindows
}

func postSyncAll(adapters []*WindowAdapter) {
	for _, a := range adapters {
		if a == nil || a.post == nil {
			continue
		}
		a.post(a.syncFromManager)
	}
}
