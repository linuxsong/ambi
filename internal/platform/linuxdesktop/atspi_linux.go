//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	a11yBusName         = "org.a11y.Bus"
	a11yBusPath         = "/org/a11y/bus"
	a11yStatusInterface = "org.a11y.Status"
	propsInterface      = "org.freedesktop.DBus.Properties"
	registryName        = "org.a11y.atspi.Registry"
	registryPath        = "/org/a11y/atspi/registry"
	dbusName            = "org.freedesktop.DBus"
	dbusPath            = "/org/freedesktop/DBus"
	dbusOwnerSignal     = dbusName + ".NameOwnerChanged"
	propsChangedSignal  = propsInterface + ".PropertiesChanged"
)

type registryListener struct{ Sender, Event string }

// ATSPIStatus is the atomic snapshot published by the shared AT-SPI monitor.
// SessionReady == false always implies IsEnabled == false.
type ATSPIStatus struct {
	SessionReady        bool
	IsEnabled           bool
	BusAddress          string
	RegistryReady       bool
	ListenerCount       int
	HasAnnounceListener bool
}

// SubscribeATSPIStatus blocks until ctx is cancelled, invoking onChange on the
// caller's goroutine with each coalesced status snapshot. Once it returns,
// onChange is never invoked again.
func SubscribeATSPIStatus(ctx context.Context, onChange func(ATSPIStatus)) {
	sharedATSPIWatcher.subscribe(ctx, false, onChange)
}

// ObserveATSPIListeners reports AT-SPI registry listener counts until the watch ends.
// It shares the process-wide AT-SPI monitor in registry-compatibility mode so
// callers without Session IsEnabled still observe active listeners.
func ObserveATSPIListeners(ctx context.Context, report func(int)) {
	if ctx == nil || report == nil || ctx.Err() != nil {
		return
	}
	var sent bool
	var lastCount int
	sharedATSPIWatcher.subscribe(ctx, true, func(status ATSPIStatus) {
		if !sent || status.ListenerCount != lastCount {
			sent = true
			lastCount = status.ListenerCount
			report(status.ListenerCount)
		}
	})
}

// HasAnnouncementEvent reports whether any AT-SPI registered event pattern
// matches object:announcement. Patterns are normalized by trimming whitespace,
// lowercasing, trimming trailing colons, and matching colon-separated segments.
func HasAnnouncementEvent(events []string) bool {
	return slices.ContainsFunc(events, matchesAnnouncementEvent)
}

func matchesAnnouncementEvent(ev string) bool {
	norm := strings.TrimRight(strings.ToLower(strings.TrimSpace(ev)), ":")
	if norm == "" {
		return false
	}
	first, rest, hasRest := strings.Cut(norm, ":")
	if first == "*" {
		return true
	}
	if first != "object" {
		return false
	}
	if !hasRest {
		return true
	}
	second, _, _ := strings.Cut(rest, ":")
	return second == "*" || second == "announcement"
}

func hasAnnouncementListener(events []registryListener) bool {
	for _, ev := range events {
		if matchesAnnouncementEvent(ev.Event) {
			return true
		}
	}
	return false
}

func handleATSPISignal(signal *dbus.Signal, afterSeq dbus.Sequence, report func(int)) (requery bool) {
	if signal == nil || signal.Sequence <= afterSeq {
		return false
	}
	if signal.Name == dbusOwnerSignal && len(signal.Body) >= 3 {
		name, ok1 := signal.Body[0].(string)
		newOwner, ok2 := signal.Body[2].(string)
		if ok1 && ok2 && name == registryName {
			if newOwner == "" {
				report(0)
				return false
			}
			return true
		}
		return false
	}
	return signal.Name == registryName+".EventListenerRegistered" ||
		signal.Name == registryName+".EventListenerDeregistered"
}

type watcherState uint8

const (
	watcherIdle watcherState = iota
	watcherRunning
	watcherStopping
)

type atspiSub struct {
	ctx                context.Context
	compatRegistryOnly bool
	wake               chan struct{}
	latest             ATSPIStatus
	hasLatest          bool
}

type atspiWatcher struct {
	mu        sync.Mutex
	state     watcherState
	runGen    uint64
	cancel    context.CancelFunc
	modeWake  chan struct{}
	hasStatus bool
	status    ATSPIStatus
	nextSubID uint64
	subs      map[uint64]*atspiSub

	// Test seams (nil in production).
	readEnvAddr    func() string
	dialSession    func(context.Context, *portalSignals) (*dbus.Conn, error)
	dialRegistry   func(context.Context, string, *portalSignals) (*dbus.Conn, error)
	backoffDelay   func(step int) time.Duration
	reqRetryDelay  func(step int) time.Duration
	onWatcherStart func(gen uint64)
	onWatcherExit  func(gen uint64)
}

var sharedATSPIWatcher = newATSPIWatcher()

func newATSPIWatcher() *atspiWatcher {
	return &atspiWatcher{
		modeWake: make(chan struct{}, 1),
		subs:     make(map[uint64]*atspiSub),
	}
}

func (w *atspiWatcher) envAddr() string {
	if w.readEnvAddr != nil {
		return w.readEnvAddr()
	}
	return os.Getenv("AT_SPI_BUS_ADDRESS")
}

func (w *atspiWatcher) connectSession(ctx context.Context, queue *portalSignals) (*dbus.Conn, error) {
	if w.dialSession != nil {
		return w.dialSession(ctx, queue)
	}
	conn, err := dbus.SessionBusPrivateNoAutoStartup(dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
	if err != nil {
		return nil, err
	}
	if err := conn.Auth(nil); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.Hello(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (w *atspiWatcher) connectRegistry(ctx context.Context, addr string, queue *portalSignals) (*dbus.Conn, error) {
	if w.dialRegistry != nil {
		return w.dialRegistry(ctx, addr, queue)
	}
	return dbus.Connect(addr, dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
}

func (w *atspiWatcher) reconnectDelay(step int) time.Duration {
	if w.backoffDelay != nil {
		return w.backoffDelay(step)
	}
	return defaultReconnectDelay(step)
}

func (w *atspiWatcher) sessionReqRetryDelay(step int) time.Duration {
	if w.reqRetryDelay != nil {
		return w.reqRetryDelay(step)
	}
	return defaultReqRetryDelay(step)
}

func defaultReconnectDelay(step int) time.Duration {
	d := 100 * time.Millisecond
	for range step {
		d *= 2
		if d >= 5*time.Second {
			return 5 * time.Second
		}
	}
	return d
}

func defaultReqRetryDelay(step int) time.Duration {
	switch step {
	case 0:
		return 250 * time.Millisecond
	case 1:
		return time.Second
	default:
		return 5 * time.Second
	}
}

func (w *atspiWatcher) subscribe(ctx context.Context, compatOnly bool, onChange func(ATSPIStatus)) {
	if ctx == nil || onChange == nil || ctx.Err() != nil {
		return
	}
	id, sub := w.registerSub(ctx, compatOnly)
	defer w.unregisterSub(id)
	for {
		if ctx.Err() != nil {
			return
		}
		if snap, ok := w.takeSubSnapshot(sub); ok {
			if ctx.Err() != nil {
				return
			}
			onChange(snap)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-sub.wake:
			if ctx.Err() != nil {
				return
			}
		}
	}
}

func (w *atspiWatcher) registerSub(ctx context.Context, compatOnly bool) (uint64, *atspiSub) {
	w.mu.Lock()
	defer w.mu.Unlock()
	prevFull, prevCompat := w.sweepAndModesLocked()
	if w.state == watcherRunning && !prevFull && !prevCompat {
		w.stopRunningLocked()
	}
	w.nextSubID++
	id := w.nextSubID
	sub := &atspiSub{
		ctx:                ctx,
		compatRegistryOnly: compatOnly,
		wake:               make(chan struct{}, 1),
	}
	w.subs[id] = sub
	switch w.state {
	case watcherIdle:
		w.state = watcherRunning
		w.hasStatus = false
		w.status = ATSPIStatus{}
		w.runGen++
		genCtx, cancel := context.WithCancel(context.Background())
		w.cancel = cancel
		go w.runWatcher(genCtx, w.runGen)
	case watcherRunning:
		if w.hasStatus {
			sub.latest = w.status
			sub.hasLatest = true
			signalWake(sub.wake)
		}
		signalWake(w.modeWake)
	case watcherStopping:
		// Wait for the exiting runWatcher generation to hand off cleanly.
	}
	return id, sub
}

func (w *atspiWatcher) unregisterSub(id uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.subs, id)
	hasFull, hasCompat := w.sweepAndModesLocked()
	if w.state != watcherRunning {
		return
	}
	if !hasFull && !hasCompat {
		w.stopRunningLocked()
		return
	}
	// Always wake the coordinator after deleting a subscriber: cancelling the
	// subscriber's context already flips modesLocked() before this lock runs,
	// so comparing prev vs new modes here can miss a mode transition.
	signalWake(w.modeWake)
}

func (w *atspiWatcher) stopRunningLocked() {
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
	w.state = watcherStopping
}

func (w *atspiWatcher) takeSubSnapshot(sub *atspiSub) (ATSPIStatus, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !sub.hasLatest {
		return ATSPIStatus{}, false
	}
	sub.hasLatest = false
	return sub.latest, true
}

func (w *atspiWatcher) currentModes() (hasFull, hasCompat bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sweepAndModesLocked()
}

func (w *atspiWatcher) sweepAndModesLocked() (hasFull, hasCompat bool) {
	for id, sub := range w.subs {
		if sub.ctx.Err() != nil {
			delete(w.subs, id)
			continue
		}
		if sub.compatRegistryOnly {
			hasCompat = true
		} else {
			hasFull = true
		}
	}
	return hasFull, hasCompat
}

func (w *atspiWatcher) publish(myGen uint64, snap ATSPIStatus) {
	if !snap.SessionReady {
		snap.IsEnabled = false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runGen != myGen || w.state != watcherRunning {
		return
	}
	if w.hasStatus && w.status == snap {
		return
	}
	w.hasStatus = true
	w.status = snap
	for _, sub := range w.subs {
		if sub.ctx.Err() != nil {
			continue
		}
		sub.latest = snap
		sub.hasLatest = true
		signalWake(sub.wake)
	}
}

func (w *atspiWatcher) finishWatcher(myGen uint64) (context.Context, uint64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runGen != myGen {
		return nil, 0, false
	}
	hasFull, hasCompat := w.sweepAndModesLocked()
	w.hasStatus = false
	w.status = ATSPIStatus{}
	if hasFull || hasCompat {
		w.state = watcherRunning
		w.runGen++
		genCtx, cancel := context.WithCancel(context.Background())
		w.cancel = cancel
		return genCtx, w.runGen, true
	}
	w.state = watcherIdle
	w.cancel = nil
	return nil, 0, false
}

type watcherGen struct {
	ctx context.Context
	id  uint64
}

func (w *atspiWatcher) runWatcher(genCtx context.Context, myGen uint64) {
	cur := watcherGen{ctx: genCtx, id: myGen}
	for {
		w.runWatcherGen(cur.ctx, cur.id)
		nextCtx, nextGen, restart := w.finishWatcher(cur.id)
		if !restart {
			return
		}
		cur = watcherGen{ctx: nextCtx, id: nextGen}
	}
}

func (w *atspiWatcher) runWatcherGen(genCtx context.Context, myGen uint64) {
	if w.onWatcherStart != nil {
		w.onWatcherStart(myGen)
	}
	loop := &watcherLoop{
		w:      w,
		genCtx: genCtx,
		myGen:  myGen,
	}
	defer func() {
		loop.sess.resetFull()
		loop.reg.resetFull()
		if w.onWatcherExit != nil {
			w.onWatcherExit(myGen)
		}
	}()
	loop.run()
}

func signalWake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

type retryTimer struct {
	timer *time.Timer
	ch    <-chan time.Time
}

func (t *retryTimer) start(d time.Duration) {
	t.stop()
	t.timer = time.NewTimer(d)
	t.ch = t.timer.C
}

func (t *retryTimer) stop() {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.ch = nil
}

func (t *retryTimer) fired() {
	t.timer = nil
	t.ch = nil
}

const (
	reqRetryProp uint8 = 1 << iota
	reqRetryAddr
)

type sessionWatcher struct {
	conn          *dbus.Conn
	queue         *portalSignals
	owner         string
	ownerSeq      dbus.Sequence
	propSeq       dbus.Sequence
	propCall      *dbus.Call
	cancelProp    context.CancelFunc
	addrCall      *dbus.Call
	cancelAddr    context.CancelFunc
	reqRetryTimer retryTimer
	reqRetryStep  int
	reqRetryMask  uint8
	backoffTimer  retryTimer
	backoffStep   int
	isEnabled     bool
	busAddr       string
	ready         bool
}

func (s *sessionWatcher) stopPropCall() {
	if s.cancelProp != nil {
		s.cancelProp()
		s.cancelProp = nil
	}
	s.propCall = nil
}

func (s *sessionWatcher) stopAddrCall() {
	if s.cancelAddr != nil {
		s.cancelAddr()
		s.cancelAddr = nil
	}
	s.addrCall = nil
}

func (s *sessionWatcher) clearOwnerState() {
	s.stopPropCall()
	s.stopAddrCall()
	s.reqRetryTimer.stop()
	s.reqRetryStep = 0
	s.reqRetryMask = 0
	s.owner = ""
	s.propSeq = 0
	s.isEnabled = false
	s.ready = false
	s.busAddr = ""
}

func (s *sessionWatcher) resetFull() {
	s.clearOwnerState()
	s.ownerSeq = 0
	s.backoffTimer.stop()
	s.backoffStep = 0
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
	s.queue = nil
}

func (s *sessionWatcher) scheduleReqRetry(bit uint8, delayFn func(int) time.Duration) {
	s.reqRetryMask |= bit
	if s.reqRetryTimer.ch != nil {
		return
	}
	d := delayFn(s.reqRetryStep)
	s.reqRetryStep++
	s.reqRetryTimer.start(d)
}

func (s *sessionWatcher) scheduleBackoff(delayFn func(int) time.Duration) {
	if s.backoffTimer.ch != nil {
		return
	}
	d := delayFn(s.backoffStep)
	s.backoffStep++
	s.backoffTimer.start(d)
}

func (s *sessionWatcher) propDone() <-chan *dbus.Call {
	if s.propCall == nil {
		return nil
	}
	return s.propCall.Done
}

func (s *sessionWatcher) addrDone() <-chan *dbus.Call {
	if s.addrCall == nil {
		return nil
	}
	return s.addrCall.Done
}

func (s *sessionWatcher) connDone() <-chan struct{} {
	if s.conn == nil {
		return nil
	}
	return s.conn.Context().Done()
}

func (s *sessionWatcher) wakeCh() <-chan struct{} {
	if s.queue == nil {
		return nil
	}
	return s.queue.wake
}

type registryWatcher struct {
	conn          *dbus.Conn
	queue         *portalSignals
	addr          string
	afterSeq      dbus.Sequence
	readCall      *dbus.Call
	cancelRead    context.CancelFunc
	ready         bool
	count         int
	hasAnnounce   bool
	retries       preferenceRetries
	retryTimer    retryTimer
	backoffTimer  retryTimer
	backoffStep   int
	backoffActive bool
}

func (r *registryWatcher) stopRead() {
	if r.cancelRead != nil {
		r.cancelRead()
		r.cancelRead = nil
	}
	r.readCall = nil
	r.retryTimer.stop()
}

func (r *registryWatcher) clearConn() {
	r.stopRead()
	if r.conn != nil {
		_ = r.conn.Close()
		r.conn = nil
	}
	r.queue = nil
	r.addr = ""
	r.afterSeq = 0
	r.ready = false
	r.count = 0
	r.hasAnnounce = false
	r.retries = 0
}

func (r *registryWatcher) resetFull() {
	r.clearConn()
	r.backoffTimer.stop()
	r.backoffStep = 0
	r.backoffActive = false
}

func (r *registryWatcher) scheduleBackoff(delayFn func(int) time.Duration) {
	r.clearConn()
	r.backoffActive = true
	d := delayFn(r.backoffStep)
	r.backoffStep++
	r.backoffTimer.start(d)
}

func (r *registryWatcher) readDone() <-chan *dbus.Call {
	if r.readCall == nil {
		return nil
	}
	return r.readCall.Done
}

func (r *registryWatcher) connDone() <-chan struct{} {
	if r.conn == nil {
		return nil
	}
	return r.conn.Context().Done()
}

func (r *registryWatcher) wakeCh() <-chan struct{} {
	if r.queue == nil {
		return nil
	}
	return r.queue.wake
}

type watcherLoop struct {
	w         *atspiWatcher
	genCtx    context.Context
	myGen     uint64
	envAddr   string
	hasFull   bool
	hasCompat bool
	sess      sessionWatcher
	reg       registryWatcher
}

func (l *watcherLoop) effectiveEnabled() bool {
	return l.sess.ready && l.sess.isEnabled
}

func (l *watcherLoop) needSession() bool {
	return l.hasFull || (l.hasCompat && l.envAddr == "")
}

func (l *watcherLoop) needAddr() bool {
	return l.envAddr == "" && (l.effectiveEnabled() || l.hasCompat)
}

func (l *watcherLoop) resolvedAddr() string {
	if l.envAddr != "" {
		return l.envAddr
	}
	return l.sess.busAddr
}

func (l *watcherLoop) needReg() bool {
	return (l.effectiveEnabled() || l.hasCompat) && l.resolvedAddr() != ""
}

func (l *watcherLoop) run() {
	l.reconcile()
	for {
		select {
		case <-l.genCtx.Done():
			return
		case <-l.w.modeWake:
			l.reconcile()
		case <-l.sess.connDone():
			l.handleSessionDisconnect()
		case <-l.sess.backoffTimer.ch:
			l.sess.backoffTimer.fired()
			l.reconcile()
		case <-l.sess.reqRetryTimer.ch:
			l.sess.reqRetryTimer.fired()
			l.handleSessionReqRetry()
		case <-l.sess.wakeCh():
			l.handleSessionSignals()
		case completed := <-l.sess.propDone():
			l.handlePropReply(completed)
		case completed := <-l.sess.addrDone():
			l.handleAddrReply(completed)
		case <-l.reg.connDone():
			l.handleRegDisconnect()
		case <-l.reg.backoffTimer.ch:
			l.reg.backoffTimer.fired()
			l.reg.backoffActive = false
			l.reconcile()
		case <-l.reg.retryTimer.ch:
			l.reg.retryTimer.fired()
			l.startRegQuery()
		case <-l.reg.wakeCh():
			l.handleRegSignals()
		case completed := <-l.reg.readDone():
			l.handleRegReply(completed)
		}
	}
}

func (l *watcherLoop) reconcile() {
	if l.genCtx.Err() != nil {
		return
	}
	l.hasFull, l.hasCompat = l.w.currentModes()
	l.envAddr = l.w.envAddr()
	l.reconcileSession()
	l.reconcileRegistry()
}

func (l *watcherLoop) reconcileSession() {
	if !l.needSession() {
		if l.sess.conn != nil || l.sess.backoffTimer.ch != nil {
			l.sess.resetFull()
			l.publishSnapshot()
		}
		return
	}
	if l.sess.conn == nil {
		if l.sess.backoffTimer.ch == nil {
			l.connectSession()
		}
		return
	}
	l.syncSessionReqRetry()
	l.maybeStartSessionRequests()
}

func (l *watcherLoop) reconcileRegistry() {
	active := l.effectiveEnabled() || l.hasCompat
	addr := l.resolvedAddr()
	if !active {
		if l.reg.conn != nil || l.reg.backoffActive {
			l.reg.resetFull()
			l.publishSnapshot()
		}
		return
	}
	if addr == "" {
		// Preserve reg backoff when disconnect/dial failure cleared sess.busAddr.
		if !l.reg.backoffActive && l.reg.conn != nil {
			l.reg.resetFull()
			l.publishSnapshot()
		}
		return
	}
	if l.reg.conn != nil && l.reg.addr != addr {
		l.reg.resetFull()
		l.publishSnapshot()
	}
	if l.reg.conn == nil && !l.reg.backoffActive {
		l.connectRegistry(addr)
	}
}

func (l *watcherLoop) connectSession() {
	queue := &portalSignals{wake: make(chan struct{}, 1)}
	conn, err := l.w.connectSession(l.genCtx, queue)
	if err != nil {
		l.handleSessionConnectFailure()
		return
	}
	owner, ownerSeq, err := setupSessionMatchesAndOwner(l.genCtx, conn)
	if err != nil && !ownerMissing(err) {
		_ = conn.Close()
		l.handleSessionConnectFailure()
		return
	}
	l.sess.conn = conn
	l.sess.queue = queue
	l.sess.ownerSeq = ownerSeq
	l.sess.backoffStep = 0
	if err != nil {
		l.sess.owner = ""
		l.publishSnapshot()
		return
	}
	l.sess.owner = owner
	l.handleSessionSignals()
	l.syncSessionReqRetry()
	l.maybeStartSessionRequests()
}

func setupSessionMatchesAndOwner(parent context.Context, conn *dbus.Conn) (string, dbus.Sequence, error) {
	setup, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := conn.AddMatchSignalContext(setup,
		dbus.WithMatchSender(dbusName),
		dbus.WithMatchObjectPath(dbusPath),
		dbus.WithMatchInterface(dbusName),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, a11yBusName)); err != nil {
		return "", 0, err
	}
	if err := conn.AddMatchSignalContext(setup,
		dbus.WithMatchSender(a11yBusName),
		dbus.WithMatchObjectPath(a11yBusPath),
		dbus.WithMatchInterface(propsInterface),
		dbus.WithMatchMember("PropertiesChanged"),
		dbus.WithMatchArg(0, a11yStatusInterface)); err != nil {
		return "", 0, err
	}
	initial := conn.BusObject().CallWithContext(setup, dbusName+".GetNameOwner", dbus.FlagNoAutoStart, a11yBusName)
	var owner string
	err := initial.Store(&owner)
	return owner, initial.ResponseSequence, err
}

func (l *watcherLoop) handleSessionConnectFailure() {
	if l.genCtx.Err() != nil {
		return
	}
	l.sess.scheduleBackoff(l.w.reconnectDelay)
	l.publishSnapshot()
}

func (l *watcherLoop) handleSessionDisconnect() {
	if l.genCtx.Err() != nil {
		return
	}
	l.sess.clearOwnerState()
	l.sess.ownerSeq = 0
	if l.sess.conn != nil {
		_ = l.sess.conn.Close()
		l.sess.conn = nil
	}
	l.sess.queue = nil
	l.resetRegOnSessionLoss()
	l.sess.scheduleBackoff(l.w.reconnectDelay)
	l.publishSnapshot()
}

func (l *watcherLoop) resetRegOnSessionLoss() {
	l.hasFull, l.hasCompat = l.w.currentModes()
	if l.envAddr == "" || !l.hasCompat {
		l.reg.resetFull()
	}
}

func (l *watcherLoop) shouldStartAddrRead() bool {
	return l.needAddr() && l.sess.busAddr == "" && l.sess.addrCall == nil && !l.reg.backoffActive
}

func (l *watcherLoop) syncSessionReqRetry() {
	if l.sess.ready {
		l.sess.reqRetryMask &^= reqRetryProp
	}
	if !l.needAddr() {
		l.sess.stopAddrCall()
		l.sess.reqRetryMask &^= reqRetryAddr
	} else if l.sess.busAddr != "" || l.reg.backoffActive {
		l.sess.reqRetryMask &^= reqRetryAddr
	}
	if l.sess.reqRetryMask == 0 {
		l.sess.reqRetryTimer.stop()
		l.sess.reqRetryStep = 0
	}
}

func (l *watcherLoop) maybeStartSessionRequests() {
	if l.sess.conn == nil || l.sess.owner == "" {
		return
	}
	if !l.sess.ready && l.sess.propCall == nil && l.sess.reqRetryMask&reqRetryProp == 0 {
		l.startPropRead()
	}
	if l.shouldStartAddrRead() && l.sess.reqRetryMask&reqRetryAddr == 0 {
		l.startAddrRead()
	}
}

func (l *watcherLoop) startPropRead() {
	if l.sess.conn == nil || l.sess.owner == "" {
		return
	}
	l.sess.stopPropCall()
	reqCtx, cancel := context.WithTimeout(l.genCtx, 5*time.Second)
	l.sess.cancelProp = cancel
	l.sess.propCall = l.sess.conn.Object(l.sess.owner, a11yBusPath).GoWithContext(
		reqCtx, propsInterface+".Get", dbus.FlagNoAutoStart, nil, a11yStatusInterface, "IsEnabled")
}

func (l *watcherLoop) startAddrRead() {
	if l.sess.conn == nil || l.sess.owner == "" {
		return
	}
	l.sess.stopAddrCall()
	reqCtx, cancel := context.WithTimeout(l.genCtx, 5*time.Second)
	l.sess.cancelAddr = cancel
	l.sess.addrCall = l.sess.conn.Object(l.sess.owner, a11yBusPath).GoWithContext(
		reqCtx, a11yBusName+".GetAddress", dbus.FlagNoAutoStart, nil)
}

func (l *watcherLoop) handleSessionReqRetry() {
	l.sess.reqRetryMask = 0
	l.maybeStartSessionRequests()
}

func (l *watcherLoop) handleSessionSignals() {
	if l.sess.queue == nil {
		return
	}
	signals := l.sess.queue.drain()
	// Consume ownership transitions before property updates from the same batch.
	for _, sig := range signals {
		if sig != nil && sig.Name == dbusOwnerSignal {
			l.handleOwnerChanged(sig)
		}
	}
	for _, sig := range signals {
		if sig != nil && sig.Name == propsChangedSignal {
			l.handlePropertiesChanged(sig)
		}
	}
}

func (l *watcherLoop) handleOwnerChanged(sig *dbus.Signal) {
	if sig.Sender != dbusName || sig.Sequence <= l.sess.ownerSeq || len(sig.Body) < 3 {
		return
	}
	name, okName := sig.Body[0].(string)
	newOwner, okOwner := sig.Body[2].(string)
	if !okName || !okOwner || name != a11yBusName {
		return
	}
	hadState := l.sess.ready || l.reg.ready || l.sess.busAddr != ""
	l.sess.ownerSeq = sig.Sequence
	l.sess.clearOwnerState()
	l.sess.owner = newOwner
	l.resetRegOnSessionLoss()
	if newOwner != "" {
		if hadState {
			l.publishSnapshot()
		}
		l.maybeStartSessionRequests()
		return
	}
	l.publishSnapshot()
}

func (l *watcherLoop) handlePropertiesChanged(sig *dbus.Signal) {
	if !l.isCurrentStatusSignal(sig) {
		return
	}
	iface, ok := sig.Body[0].(string)
	if !ok || iface != a11yStatusInterface {
		return
	}
	changed, _ := sig.Body[1].(map[string]dbus.Variant)
	if raw, exists := changed["IsEnabled"]; exists {
		enabled, okBool := raw.Value().(bool)
		if !okBool {
			return
		}
		l.applyIsEnabledChanged(sig.Sequence, enabled)
		return
	}
	invalidated, _ := sig.Body[2].([]string)
	if slices.Contains(invalidated, "IsEnabled") {
		l.applyIsEnabledInvalidated(sig.Sequence)
	}
}

func (l *watcherLoop) isCurrentStatusSignal(sig *dbus.Signal) bool {
	if l.sess.owner == "" || sig.Sender != l.sess.owner || sig.Path != a11yBusPath {
		return false
	}
	if sig.Sequence <= l.sess.ownerSeq || sig.Sequence <= l.sess.propSeq {
		return false
	}
	return len(sig.Body) == 3
}

func (l *watcherLoop) applyIsEnabledChanged(seq dbus.Sequence, enabled bool) {
	l.sess.stopPropCall()
	l.sess.propSeq = seq
	l.sess.isEnabled = enabled
	l.sess.ready = true
	l.hasFull, l.hasCompat = l.w.currentModes()
	if l.sess.owner != "" && l.shouldStartAddrRead() {
		l.sess.reqRetryMask &^= reqRetryAddr
		l.startAddrRead()
	}
	l.syncSessionReqRetry()
	l.reconcileRegistry()
	l.publishSnapshot()
}

func (l *watcherLoop) applyIsEnabledInvalidated(seq dbus.Sequence) {
	l.sess.propSeq = seq
	l.sess.reqRetryMask &^= reqRetryProp
	l.sess.stopPropCall()
	l.startPropRead()
}

func (l *watcherLoop) handlePropReply(completed *dbus.Call) {
	// Drain queued wire-order signals before inspecting the reply.
	l.handleSessionSignals()
	if completed == nil || completed != l.sess.propCall {
		return
	}
	l.sess.stopPropCall()
	var val dbus.Variant
	err := completed.Store(&val)
	if err != nil {
		l.handlePropError(err)
		return
	}
	enabled, ok := val.Value().(bool)
	if !ok {
		l.handlePropError(dbus.NewError(dbusName+".Error.InvalidArgs", nil))
		return
	}
	if completed.ResponseSequence > l.sess.propSeq {
		l.sess.propSeq = completed.ResponseSequence
		l.sess.isEnabled = enabled
		l.sess.ready = true
	}
	l.hasFull, l.hasCompat = l.w.currentModes()
	l.syncSessionReqRetry()
	l.reconcileRegistry()
	l.maybeStartSessionRequests()
	l.publishSnapshot()
}

func (l *watcherLoop) handlePropError(err error) {
	if ownerMissing(err) {
		l.sess.clearOwnerState()
		l.resetRegOnSessionLoss()
		l.publishSnapshot()
		return
	}
	l.sess.ready = false
	l.sess.isEnabled = false
	l.sess.scheduleReqRetry(reqRetryProp, l.w.sessionReqRetryDelay)
	l.hasFull, l.hasCompat = l.w.currentModes()
	l.syncSessionReqRetry()
	l.reconcileRegistry()
	l.publishSnapshot()
}

func (l *watcherLoop) handleAddrReply(completed *dbus.Call) {
	// Drain queued wire-order signals before inspecting the reply.
	l.handleSessionSignals()
	if completed == nil || completed != l.sess.addrCall {
		return
	}
	l.sess.stopAddrCall()
	var addr string
	err := completed.Store(&addr)
	if err != nil {
		if ownerMissing(err) {
			l.sess.clearOwnerState()
			l.resetRegOnSessionLoss()
			l.publishSnapshot()
			return
		}
		// GetAddress failures must never mutate sess.isEnabled or sess.ready.
		if l.needAddr() && l.sess.busAddr == "" && !l.reg.backoffActive {
			l.sess.scheduleReqRetry(reqRetryAddr, l.w.sessionReqRetryDelay)
		}
		l.publishSnapshot()
		return
	}
	if addr == "" {
		if l.needAddr() && !l.reg.backoffActive {
			l.sess.scheduleReqRetry(reqRetryAddr, l.w.sessionReqRetryDelay)
		}
		l.publishSnapshot()
		return
	}
	l.sess.busAddr = addr
	l.syncSessionReqRetry()
	l.reconcileRegistry()
	l.publishSnapshot()
}

func (l *watcherLoop) connectRegistry(addr string) {
	queue := &portalSignals{wake: make(chan struct{}, 1)}
	conn, err := l.w.connectRegistry(l.genCtx, addr, queue)
	if err != nil {
		l.handleRegConnectFailure()
		return
	}
	if err := setupRegistryMatches(l.genCtx, conn); err != nil {
		_ = conn.Close()
		l.handleRegConnectFailure()
		return
	}
	l.reg.conn = conn
	l.reg.queue = queue
	l.reg.addr = addr
	l.reg.afterSeq = 0
	l.reg.retries = 0
	l.startRegQuery()
}

func setupRegistryMatches(parent context.Context, conn *dbus.Conn) error {
	setup, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := conn.AddMatchSignalContext(setup,
		dbus.WithMatchSender(registryName),
		dbus.WithMatchObjectPath(registryPath),
		dbus.WithMatchInterface(registryName)); err != nil {
		return err
	}
	return conn.AddMatchSignalContext(setup,
		dbus.WithMatchSender(dbusName),
		dbus.WithMatchObjectPath(dbusPath),
		dbus.WithMatchInterface(dbusName),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, registryName))
}

func (l *watcherLoop) handleRegConnectFailure() {
	if l.genCtx.Err() != nil {
		return
	}
	if l.envAddr == "" {
		l.sess.busAddr = ""
	}
	l.reg.scheduleBackoff(l.w.reconnectDelay)
	l.publishSnapshot()
}

func (l *watcherLoop) handleRegDisconnect() {
	if l.genCtx.Err() != nil {
		return
	}
	l.envAddr = l.w.envAddr()
	if l.envAddr == "" {
		l.sess.busAddr = ""
	}
	l.reg.scheduleBackoff(l.w.reconnectDelay)
	l.publishSnapshot()
}

func (l *watcherLoop) startRegQuery() {
	if l.reg.conn == nil {
		return
	}
	l.reg.stopRead()
	reqCtx, cancel := context.WithTimeout(l.genCtx, 5*time.Second)
	l.reg.cancelRead = cancel
	l.reg.readCall = l.reg.conn.Object(registryName, registryPath).GoWithContext(
		reqCtx, registryName+".GetRegisteredEvents", 0, nil)
}

func nextRegistryRetryDelay(r *preferenceRetries) time.Duration {
	delays := [...]time.Duration{250 * time.Millisecond, time.Second}
	if int(*r) >= len(delays) {
		return 0
	}
	delay := delays[*r]
	*r += 1
	return delay
}

func (l *watcherLoop) handleRegSignals() {
	if l.reg.queue == nil {
		return
	}
	refresh := false
	for _, sig := range l.reg.queue.drain() {
		prevAfter := l.reg.afterSeq
		if isRegistryOwnerChanged(sig, prevAfter) {
			l.reg.afterSeq = sig.Sequence
		}
		if handleATSPISignal(sig, prevAfter, func(int) {
			l.reg.stopRead()
			l.reg.retries = 0
			l.reg.ready = false
			l.reg.count = 0
			l.reg.hasAnnounce = false
			refresh = false
			l.publishSnapshot()
		}) {
			refresh = true
		}
	}
	if refresh {
		l.reg.retries = 0
		l.startRegQuery()
	}
}

func isRegistryOwnerChanged(sig *dbus.Signal, afterSeq dbus.Sequence) bool {
	if sig == nil || sig.Sequence <= afterSeq || sig.Name != dbusOwnerSignal || len(sig.Body) < 3 {
		return false
	}
	name, ok1 := sig.Body[0].(string)
	_, ok2 := sig.Body[2].(string)
	return ok1 && ok2 && name == registryName
}

func (l *watcherLoop) handleRegReply(completed *dbus.Call) {
	// Drain queued wire-order signals before inspecting the reply.
	l.handleRegSignals()
	if completed == nil || completed != l.reg.readCall {
		return
	}
	l.reg.stopRead()
	var events []registryListener
	err := completed.Store(&events)
	if err == nil {
		l.reg.afterSeq = completed.ResponseSequence
		l.reg.retries = 0
		l.reg.backoffStep = 0
		l.reg.ready = true
		l.reg.count = len(events)
		l.reg.hasAnnounce = hasAnnouncementListener(events)
		l.publishSnapshot()
		return
	}
	if ownerMissing(err) {
		l.reg.retries = 0
		l.reg.backoffStep = 0
		l.reg.ready = false
		l.reg.count = 0
		l.reg.hasAnnounce = false
		l.publishSnapshot()
		return
	}
	if delay := nextRegistryRetryDelay(&l.reg.retries); delay > 0 {
		l.reg.retryTimer.start(delay)
		return
	}
	l.reg.ready = false
	l.reg.count = 0
	l.reg.hasAnnounce = false
	l.publishSnapshot()
}

func (l *watcherLoop) publishSnapshot() {
	snap := ATSPIStatus{
		SessionReady: l.sess.ready,
		IsEnabled:    l.effectiveEnabled(),
	}
	if l.needReg() {
		snap.BusAddress = l.resolvedAddr()
		snap.RegistryReady = l.reg.ready
		snap.ListenerCount = l.reg.count
		snap.HasAnnounceListener = l.reg.hasAnnounce
	}
	l.w.publish(l.myGen, snap)
}
