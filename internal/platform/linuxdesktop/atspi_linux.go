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
	"github.com/linuxsong/ambi/internal/platform/dbusconn"
)

const (
	dbusHandshakeTimeout = 5 * time.Second
	dbusWriteTimeout     = 2 * time.Second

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
// RegistryReady == true always implies RegistryOwner != "".
type ATSPIStatus struct {
	SessionReady        bool
	IsEnabled           bool
	BusAddress          string
	RegistryReady       bool
	RegistryOwner       string
	ListenerCount       int
	HasAnnounceListener bool
}

func normalizeATSPIStatus(snap ATSPIStatus) ATSPIStatus {
	if !snap.SessionReady {
		snap.IsEnabled = false
	}
	if !snap.RegistryReady || snap.RegistryOwner == "" {
		snap.RegistryReady = false
		snap.RegistryOwner = ""
		snap.ListenerCount = 0
		snap.HasAnnounceListener = false
	}
	return snap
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
	observeATSPIListeners(sharedATSPIWatcher, ctx, report)
}

func observeATSPIListeners(w *atspiWatcher, ctx context.Context, report func(int)) {
	if ctx == nil || report == nil || ctx.Err() != nil {
		return
	}
	var sent bool
	var lastCount int
	w.subscribe(ctx, true, func(status ATSPIStatus) {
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
	if first != "object" && first != "*" {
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

func isRegistryListenerSignal(name string) bool {
	return name == registryName+".EventListenerRegistered" ||
		name == registryName+".EventListenerDeregistered"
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
	delivered          bool
}

type atspiWatcher struct {
	mu           sync.Mutex
	state        watcherState
	runGen       uint64
	cancel       context.CancelFunc
	modeWake     chan struct{}
	hasStatus    bool
	fullProbed   bool
	compatProbed bool
	status       ATSPIStatus
	nextSubID    uint64
	subs         map[uint64]*atspiSub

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

type managedDBusConn struct {
	conn        *dbus.Conn
	mc          *dbusconn.ManagedConn
	stopCtx     func() bool
	writeFailCh chan struct{}
}

func newManagedDBusConn(ctx context.Context, mc *dbusconn.ManagedConn, writeFailCh chan struct{}) *managedDBusConn {
	return &managedDBusConn{
		conn:        mc.Conn(),
		mc:          mc,
		stopCtx:     mc.CloseOnContext(ctx),
		writeFailCh: writeFailCh,
	}
}

func (c *managedDBusConn) close() {
	if c == nil {
		return
	}
	if c.stopCtx != nil {
		c.stopCtx()
		c.stopCtx = nil
	}
	c.writeFailCh = nil
	if c.mc != nil {
		_ = c.mc.Close()
		c.mc = nil
		c.conn = nil
		return
	}
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
}

func (c *managedDBusConn) dbusConn() *dbus.Conn {
	if c == nil {
		return nil
	}
	return c.conn
}

func (c *managedDBusConn) connDone() <-chan struct{} {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Context().Done()
}

func (c *managedDBusConn) failCh() <-chan struct{} {
	if c == nil {
		return nil
	}
	return c.writeFailCh
}

func dialManagedConn(ctx context.Context, queue *portalSignals, dial func(context.Context, dbusconn.DialOptions) (*dbusconn.ManagedConn, error)) (*managedDBusConn, error) {
	writeFailCh := make(chan struct{}, 1)
	opts := dbusconn.DialOptions{
		SignalHandler: queue,
		WriteTimeout:  dbusWriteTimeout,
		OnWriteFail: func() {
			signalWake(writeFailCh)
		},
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, dbusHandshakeTimeout)
	defer cancel()
	mc, err := dial(handshakeCtx, opts)
	if err != nil {
		return nil, err
	}
	return newManagedDBusConn(ctx, mc, writeFailCh), nil
}

func (w *atspiWatcher) connectSession(ctx context.Context, queue *portalSignals) (*managedDBusConn, error) {
	if w.dialSession != nil {
		conn, err := w.dialSession(ctx, queue)
		if err != nil {
			return nil, err
		}
		return &managedDBusConn{conn: conn}, nil
	}
	return dialManagedConn(ctx, queue, dbusconn.DialManagedSessionBus)
}

func (w *atspiWatcher) connectRegistry(ctx context.Context, addr string, queue *portalSignals) (*managedDBusConn, error) {
	if w.dialRegistry != nil {
		conn, err := w.dialRegistry(ctx, addr, queue)
		if err != nil {
			return nil, err
		}
		return &managedDBusConn{conn: conn}, nil
	}
	return dialManagedConn(ctx, queue, func(handshakeCtx context.Context, opts dbusconn.DialOptions) (*dbusconn.ManagedConn, error) {
		return dbusconn.DialManagedUnix(handshakeCtx, addr, opts)
	})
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
		w.fullProbed = false
		w.compatProbed = false
		w.status = ATSPIStatus{}
		w.runGen++
		genCtx, cancel := context.WithCancel(context.Background())
		w.cancel = cancel
		go w.runWatcher(genCtx, w.runGen)
	case watcherRunning:
		if w.hasStatus && w.modeProbedLocked(compatOnly) {
			sub.latest = w.status
			sub.hasLatest = true
			sub.delivered = true
			signalWake(sub.wake)
		}
		signalWake(w.modeWake)
	case watcherStopping:
		// Wait for the exiting runWatcher generation to hand off cleanly.
	}
	return id, sub
}

func (w *atspiWatcher) modeProbedLocked(compatOnly bool) bool {
	if compatOnly {
		return w.compatProbed
	}
	return w.fullProbed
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
	// subscriber's context already flips sweepAndModesLocked() before this lock
	// runs, so comparing prev vs new modes here can miss a mode transition.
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
	if !hasFull {
		w.fullProbed = false
	}
	if !hasCompat {
		w.compatProbed = false
	}
	return hasFull, hasCompat
}

func (w *atspiWatcher) publish(myGen uint64, snap ATSPIStatus, fullProbed, compatProbed bool) {
	snap = normalizeATSPIStatus(snap)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runGen != myGen || w.state != watcherRunning {
		return
	}
	hasFull, hasCompat := w.sweepAndModesLocked()
	w.fullProbed = fullProbed && hasFull
	w.compatProbed = compatProbed && hasCompat
	if !w.fullProbed && !w.compatProbed {
		return
	}
	changed := !w.hasStatus || w.status != snap
	w.hasStatus = true
	w.status = snap
	for _, sub := range w.subs {
		if sub.ctx.Err() != nil || !w.modeProbedLocked(sub.compatRegistryOnly) {
			continue
		}
		if !changed && sub.delivered {
			continue
		}
		sub.latest = snap
		sub.hasLatest = true
		sub.delivered = true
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
	w.fullProbed = false
	w.compatProbed = false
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

func (t *retryTimer) active() bool { return t.ch != nil }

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

// rpcRetrySlot manages one independent in-flight D-Bus call and its retry
// backoff timer. Invariants: call != nil <=> cancel != nil; call != nil => !retry.active().
type rpcRetrySlot struct {
	call      *dbus.Call
	cancel    context.CancelFunc
	retry     retryTimer
	retryStep int
}

func (s *rpcRetrySlot) stopCall() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.call = nil
}

func (s *rpcRetrySlot) clearRetry() {
	s.retry.stop()
	s.retryStep = 0
}

func (s *rpcRetrySlot) reset() {
	s.stopCall()
	s.clearRetry()
}

func (s *rpcRetrySlot) start(parent context.Context, timeout time.Duration, issue func(context.Context) *dbus.Call) {
	s.stopCall()
	// Keep retryStep so natural retry exhaustion advances backoff normally.
	s.retry.stop()
	if issue == nil {
		return
	}
	reqCtx, cancel := context.WithTimeout(parent, timeout)
	call := issue(reqCtx)
	if call == nil {
		cancel()
		return
	}
	s.cancel = cancel
	s.call = call
}

func (s *rpcRetrySlot) scheduleRetry(delayFn func(int) time.Duration) {
	s.stopCall()
	if s.retry.active() {
		return
	}
	d := delayFn(s.retryStep)
	s.retryStep++
	s.retry.start(d)
}

func (s *rpcRetrySlot) canStart() bool            { return s.call == nil && !s.retry.active() }
func (s *rpcRetrySlot) inFlight() bool            { return s.call != nil }
func (s *rpcRetrySlot) retryPending() bool        { return s.retry.active() }
func (s *rpcRetrySlot) retryCh() <-chan time.Time { return s.retry.ch }

func (s *rpcRetrySlot) doneCh() <-chan *dbus.Call {
	if s.call == nil {
		return nil
	}
	return s.call.Done
}

type sessionWatcher struct {
	conn         *managedDBusConn
	queue        *portalSignals
	owner        string
	ownerSeq     dbus.Sequence
	propSeq      dbus.Sequence
	prop         rpcRetrySlot
	addr         rpcRetrySlot
	backoffTimer retryTimer
	backoffStep  int
	isEnabled    bool
	busAddr      string
	ready        bool
	propDirty    bool
}

func (s *sessionWatcher) clearOwnerState() {
	s.prop.reset()
	s.addr.reset()
	s.owner = ""
	s.propSeq = 0
	s.isEnabled = false
	s.ready = false
	s.propDirty = false
	s.busAddr = ""
}

func (s *sessionWatcher) resetFull() {
	s.clearOwnerState()
	s.ownerSeq = 0
	s.backoffTimer.stop()
	s.backoffStep = 0
	if s.conn != nil {
		s.conn.close()
		s.conn = nil
	}
	s.queue = nil
}

func (s *sessionWatcher) scheduleBackoff(delayFn func(int) time.Duration) {
	if s.backoffTimer.active() {
		return
	}
	d := delayFn(s.backoffStep)
	s.backoffStep++
	s.backoffTimer.start(d)
}

func (s *sessionWatcher) connDone() <-chan struct{} {
	return s.conn.connDone()
}

func (s *sessionWatcher) writeFailCh() <-chan struct{} {
	return s.conn.failCh()
}

func (s *sessionWatcher) wakeCh() <-chan struct{} {
	if s.queue == nil {
		return nil
	}
	return s.queue.wake
}

type registryWatcher struct {
	conn         *managedDBusConn
	queue        *portalSignals
	addr         string
	owner        string
	ownerSeq     dbus.Sequence
	eventsSeq    dbus.Sequence
	readCall     *dbus.Call
	cancelRead   context.CancelFunc
	ready        bool
	count        int
	hasAnnounce  bool
	retries      preferenceRetries
	retryTimer   retryTimer
	backoffTimer retryTimer
	backoffStep  int
	backoffAddr  string
	dirty        bool
}

func (r *registryWatcher) stopRead() {
	if r.cancelRead != nil {
		r.cancelRead()
		r.cancelRead = nil
	}
	r.readCall = nil
	r.retryTimer.stop()
}

func (r *registryWatcher) clearOwnerState() {
	r.stopRead()
	r.owner = ""
	r.eventsSeq = 0
	r.ready = false
	r.count = 0
	r.hasAnnounce = false
	r.retries = 0
	r.dirty = false
}

func (r *registryWatcher) clearConn() {
	r.clearOwnerState()
	r.ownerSeq = 0
	if r.conn != nil {
		r.conn.close()
		r.conn = nil
	}
	r.queue = nil
	r.addr = ""
}

func (r *registryWatcher) clearBackoff() {
	r.backoffTimer.stop()
	r.backoffStep = 0
	r.backoffAddr = ""
}

func (r *registryWatcher) resetFull() {
	r.clearConn()
	r.clearBackoff()
}

func (r *registryWatcher) scheduleBackoff(addr string, delayFn func(int) time.Duration) {
	r.clearConn()
	if r.backoffTimer.active() {
		return
	}
	r.backoffAddr = addr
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
	return r.conn.connDone()
}

func (r *registryWatcher) writeFailCh() <-chan struct{} {
	return r.conn.failCh()
}

func (r *registryWatcher) wakeCh() <-chan struct{} {
	if r.queue == nil {
		return nil
	}
	return r.queue.wake
}

type watcherLoop struct {
	w            *atspiWatcher
	genCtx       context.Context
	myGen        uint64
	envAddr      string
	hasFull      bool
	hasCompat    bool
	fullProbed   bool
	compatProbed bool
	sess         sessionWatcher
	reg          registryWatcher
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

func (l *watcherLoop) refreshInputs() {
	l.hasFull, l.hasCompat = l.w.currentModes()
	l.envAddr = l.w.envAddr()
}

func (l *watcherLoop) run() {
	l.reconcileAndPublish()
	for {
		select {
		case <-l.genCtx.Done():
			return
		case <-l.w.modeWake:
		case <-l.sess.connDone():
			l.onSessionDisconnect()
		case <-l.sess.writeFailCh():
			l.onSessionDisconnect()
		case <-l.sess.backoffTimer.ch:
			l.sess.backoffTimer.fired()
		case <-l.sess.prop.retryCh():
			l.sess.prop.retry.fired()
		case <-l.sess.addr.retryCh():
			l.sess.addr.retry.fired()
		case <-l.sess.wakeCh():
			l.drainSessionSignals()
		case completed := <-l.sess.prop.doneCh():
			l.onPropReply(completed)
		case completed := <-l.sess.addr.doneCh():
			l.onAddrReply(completed)
		case <-l.reg.connDone():
			l.onRegDisconnect()
		case <-l.reg.writeFailCh():
			l.onRegDisconnect()
		case <-l.reg.backoffTimer.ch:
			l.reg.backoffTimer.fired()
			l.reg.backoffAddr = ""
		case <-l.reg.retryTimer.ch:
			l.reg.retryTimer.fired()
		case <-l.reg.wakeCh():
			l.drainRegSignals()
		case completed := <-l.reg.readDone():
			l.onRegReply(completed)
		}
		if l.genCtx.Err() != nil {
			return
		}
		l.reconcileAndPublish()
	}
}

func (l *watcherLoop) reconcileAndPublish() {
	if l.genCtx.Err() != nil {
		return
	}
	l.refreshInputs()
	l.reconcileSession()
	l.reconcileRegistry()
	l.maybePublish()
}

func (l *watcherLoop) reconcileSession() {
	if !l.needSession() {
		l.sess.resetFull()
		return
	}
	if l.sess.conn == nil {
		if !l.sess.backoffTimer.active() {
			l.connectSession()
		}
		if l.sess.conn == nil {
			return
		}
	}
	if l.sess.owner == "" {
		return
	}
	l.reconcileSessionProp()
	l.reconcileSessionAddr()
}

func (l *watcherLoop) reconcileSessionProp() {
	if l.sess.ready && !l.sess.propDirty {
		l.sess.prop.reset()
		return
	}
	if l.sess.prop.canStart() {
		l.startPropRead()
	}
}

func (l *watcherLoop) reconcileSessionAddr() {
	if !l.needAddr() {
		l.sess.busAddr = ""
		l.sess.addr.reset()
		return
	}
	if l.sess.busAddr != "" || l.reg.backoffTimer.active() {
		l.sess.addr.reset()
		return
	}
	if l.sess.addr.canStart() {
		l.startAddrRead()
	}
}

func (l *watcherLoop) reconcileRegistry() {
	active := l.effectiveEnabled() || l.hasCompat
	addr := l.resolvedAddr()
	if !active {
		l.reg.resetFull()
		return
	}
	if addr == "" {
		// Preserve reg backoff when disconnect or dial failure cleared sess.busAddr.
		if !l.reg.backoffTimer.active() && l.reg.conn != nil {
			l.reg.resetFull()
		}
		return
	}
	if l.reg.conn != nil && l.reg.addr != addr {
		l.reg.resetFull()
	}
	if l.reg.conn == nil && l.reg.backoffTimer.active() && l.reg.backoffAddr != "" && l.reg.backoffAddr != addr {
		l.reg.clearBackoff()
	}
	if l.reg.conn == nil && !l.reg.backoffTimer.active() {
		l.connectRegistry(addr)
	}
	if l.reg.conn != nil && l.reg.owner != "" && l.reg.dirty && l.reg.readCall == nil && !l.reg.retryTimer.active() {
		l.startRegQuery()
	}
}

func (l *watcherLoop) fullProbePending() bool {
	return l.sess.conn != nil && l.sess.owner != "" && !l.sess.ready && l.sess.prop.inFlight()
}

func (l *watcherLoop) compatProbePending() bool {
	if l.reg.ready {
		return false
	}
	addrPending := l.needAddr() && l.sess.conn != nil && l.sess.owner != "" && l.sess.busAddr == "" && l.sess.addr.inFlight()
	regPending := l.reg.conn != nil && (l.reg.readCall != nil || l.reg.retryTimer.active())
	return addrPending || regPending
}

func (l *watcherLoop) maybePublish() {
	if !l.hasFull {
		l.fullProbed = false
	} else if !l.fullProbed && !l.fullProbePending() {
		l.fullProbed = true
	}
	if !l.hasCompat {
		l.compatProbed = false
	} else if !l.compatProbed && !l.compatProbePending() {
		l.compatProbed = true
	}
	if !l.fullProbed && !l.compatProbed {
		return
	}
	l.publishSnapshot(l.fullProbed, l.compatProbed)
}

func (l *watcherLoop) connectSession() {
	queue := &portalSignals{wake: make(chan struct{}, 1)}
	conn, err := l.w.connectSession(l.genCtx, queue)
	if err != nil {
		if l.genCtx.Err() != nil {
			return
		}
		l.sess.scheduleBackoff(l.w.reconnectDelay)
		return
	}
	owner, ownerSeq, err := setupSessionMatchesAndOwner(l.genCtx, conn.dbusConn())
	if err != nil && !ownerMissing(err) {
		conn.close()
		if l.genCtx.Err() != nil {
			return
		}
		l.sess.scheduleBackoff(l.w.reconnectDelay)
		return
	}
	l.sess.conn = conn
	l.sess.queue = queue
	l.sess.ownerSeq = ownerSeq
	l.sess.backoffStep = 0
	if err != nil {
		l.sess.owner = ""
	} else {
		l.sess.owner = owner
	}
	// Always drain queued signals (including on ownerMissing) to capture
	// ownership changes delivered between AddMatchSignal and GetNameOwner.
	l.drainSessionSignals()
}

func setupSessionMatchesAndOwner(parent context.Context, conn *dbus.Conn) (string, dbus.Sequence, error) {
	setup, cancel := context.WithTimeout(parent, dbusHandshakeTimeout)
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

func (l *watcherLoop) onSessionDisconnect() {
	if l.genCtx.Err() != nil {
		return
	}
	l.clearSessionOwner()
	l.sess.ownerSeq = 0
	if l.sess.conn != nil {
		l.sess.conn.close()
		l.sess.conn = nil
	}
	l.sess.queue = nil
	l.sess.scheduleBackoff(l.w.reconnectDelay)
}

func (l *watcherLoop) clearSessionOwner() {
	l.sess.clearOwnerState()
	if l.w.envAddr() == "" {
		l.reg.clearBackoff()
	}
}

func (l *watcherLoop) startPropRead() {
	if l.sess.conn == nil || l.sess.owner == "" {
		return
	}
	conn, owner := l.sess.conn.dbusConn(), l.sess.owner
	l.sess.prop.start(l.genCtx, 5*time.Second, func(reqCtx context.Context) *dbus.Call {
		return conn.Object(owner, a11yBusPath).GoWithContext(
			reqCtx, propsInterface+".Get", dbus.FlagNoAutoStart, nil, a11yStatusInterface, "IsEnabled")
	})
}

func (l *watcherLoop) startAddrRead() {
	if l.sess.conn == nil || l.sess.owner == "" {
		return
	}
	conn, owner := l.sess.conn.dbusConn(), l.sess.owner
	l.sess.addr.start(l.genCtx, 5*time.Second, func(reqCtx context.Context) *dbus.Call {
		return conn.Object(owner, a11yBusPath).GoWithContext(
			reqCtx, a11yBusName+".GetAddress", dbus.FlagNoAutoStart, nil)
	})
}

func (l *watcherLoop) drainSessionSignals() {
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
	l.sess.ownerSeq = sig.Sequence
	l.clearSessionOwner()
	l.sess.owner = newOwner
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
	l.sess.prop.reset()
	l.sess.propSeq = seq
	l.sess.isEnabled = enabled
	l.sess.ready = true
	l.sess.propDirty = false
	if enabled {
		l.sess.addr.clearRetry()
	}
}

func (l *watcherLoop) applyIsEnabledInvalidated(seq dbus.Sequence) {
	l.sess.propSeq = seq
	l.sess.propDirty = true
	l.sess.prop.reset()
}

func (l *watcherLoop) onPropReply(completed *dbus.Call) {
	if l.genCtx.Err() != nil {
		return
	}
	// Drain queued wire-order signals before inspecting the reply.
	l.drainSessionSignals()
	if completed == nil || completed != l.sess.prop.call {
		return
	}
	l.sess.prop.stopCall()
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
		l.sess.propDirty = false
		l.sess.prop.clearRetry()
		return
	}
	l.sess.propDirty = false
	if l.sess.ready {
		l.sess.prop.clearRetry()
		return
	}
	l.refreshInputs()
	if l.needSession() && l.sess.owner != "" {
		l.sess.prop.scheduleRetry(l.w.sessionReqRetryDelay)
	}
}

func (l *watcherLoop) handlePropError(err error) {
	if ownerMissing(err) {
		l.clearSessionOwner()
		return
	}
	l.sess.ready = false
	l.sess.isEnabled = false
	l.sess.propDirty = false
	l.refreshInputs()
	if l.needSession() && l.sess.owner != "" {
		l.sess.prop.scheduleRetry(l.w.sessionReqRetryDelay)
	}
}

func (l *watcherLoop) onAddrReply(completed *dbus.Call) {
	if l.genCtx.Err() != nil {
		return
	}
	// Drain queued wire-order signals before inspecting the reply.
	l.drainSessionSignals()
	if completed == nil || completed != l.sess.addr.call {
		return
	}
	l.sess.addr.stopCall()
	var addr string
	err := completed.Store(&addr)
	if err != nil && ownerMissing(err) {
		l.clearSessionOwner()
		return
	}
	if err == nil && addr != "" {
		l.sess.busAddr = addr
		l.sess.addr.clearRetry()
		return
	}
	// GetAddress failures and empty addresses must never mutate sess.isEnabled or sess.ready.
	l.refreshInputs()
	if l.needAddr() && l.sess.busAddr == "" && !l.reg.backoffTimer.active() {
		l.sess.addr.scheduleRetry(l.w.sessionReqRetryDelay)
	}
}

func (l *watcherLoop) connectRegistry(addr string) {
	queue := &portalSignals{wake: make(chan struct{}, 1)}
	conn, err := l.w.connectRegistry(l.genCtx, addr, queue)
	if err != nil {
		l.onRegConnectFailure(addr)
		return
	}
	owner, ownerSeq, err := setupRegistryMatchesAndOwner(l.genCtx, conn.dbusConn())
	if err != nil && !ownerMissing(err) {
		conn.close()
		l.onRegConnectFailure(addr)
		return
	}
	l.reg.conn = conn
	l.reg.queue = queue
	l.reg.addr = addr
	l.reg.ownerSeq = ownerSeq
	l.reg.eventsSeq = 0
	l.reg.retries = 0
	if err != nil || owner == "" {
		l.reg.owner = ""
		l.reg.dirty = false
	} else {
		l.reg.owner = owner
		l.reg.dirty = true
	}
	// Always drain queued signals (including on ownerMissing) to capture
	// ownership changes delivered between AddMatchSignal and GetNameOwner.
	l.drainRegSignals()
}

func setupRegistryMatchesAndOwner(parent context.Context, conn *dbus.Conn) (string, dbus.Sequence, error) {
	setup, cancel := context.WithTimeout(parent, dbusHandshakeTimeout)
	defer cancel()
	if err := conn.AddMatchSignalContext(setup,
		dbus.WithMatchSender(registryName),
		dbus.WithMatchObjectPath(registryPath),
		dbus.WithMatchInterface(registryName)); err != nil {
		return "", 0, err
	}
	if err := conn.AddMatchSignalContext(setup,
		dbus.WithMatchSender(dbusName),
		dbus.WithMatchObjectPath(dbusPath),
		dbus.WithMatchInterface(dbusName),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, registryName)); err != nil {
		return "", 0, err
	}
	initial := conn.BusObject().CallWithContext(setup, dbusName+".GetNameOwner", dbus.FlagNoAutoStart, registryName)
	var owner string
	err := initial.Store(&owner)
	return owner, initial.ResponseSequence, err
}

func (l *watcherLoop) onRegConnectFailure(addr string) {
	if l.genCtx.Err() != nil {
		return
	}
	if l.envAddr == "" {
		l.sess.busAddr = ""
	}
	l.reg.scheduleBackoff(addr, l.w.reconnectDelay)
	l.sess.addr.reset()
}

func (l *watcherLoop) onRegDisconnect() {
	if l.genCtx.Err() != nil {
		return
	}
	failedAddr := l.reg.addr
	l.envAddr = l.w.envAddr()
	if l.envAddr == "" {
		l.sess.busAddr = ""
	}
	l.reg.scheduleBackoff(failedAddr, l.w.reconnectDelay)
}

func (l *watcherLoop) startRegQuery() {
	if l.reg.conn == nil || l.reg.owner == "" {
		return
	}
	l.reg.stopRead()
	reqCtx, cancel := context.WithTimeout(l.genCtx, 5*time.Second)
	l.reg.cancelRead = cancel
	l.reg.readCall = l.reg.conn.dbusConn().Object(l.reg.owner, registryPath).GoWithContext(
		reqCtx, registryName+".GetRegisteredEvents", dbus.FlagNoAutoStart, nil)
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

func (l *watcherLoop) drainRegSignals() {
	if l.reg.queue == nil {
		return
	}
	signals := l.reg.queue.drain()
	// Consume ownership transitions before listener updates from the same batch.
	for _, sig := range signals {
		if sig != nil && sig.Name == dbusOwnerSignal {
			l.handleRegOwnerChanged(sig)
		}
	}
	for _, sig := range signals {
		if sig != nil && isRegistryListenerSignal(sig.Name) {
			l.handleRegListenerChanged(sig)
		}
	}
}

func (l *watcherLoop) handleRegOwnerChanged(sig *dbus.Signal) {
	if sig.Sender != dbusName || sig.Sequence <= l.reg.ownerSeq || len(sig.Body) < 3 {
		return
	}
	name, okName := sig.Body[0].(string)
	newOwner, okOwner := sig.Body[2].(string)
	if !okName || !okOwner || name != registryName {
		return
	}
	l.reg.ownerSeq = sig.Sequence
	l.reg.clearOwnerState()
	l.reg.owner = newOwner
	if newOwner != "" {
		l.reg.dirty = true
	}
}

func (l *watcherLoop) handleRegListenerChanged(sig *dbus.Signal) {
	if l.reg.owner == "" || sig.Sender != l.reg.owner || sig.Path != registryPath {
		return
	}
	if sig.Sequence <= l.reg.ownerSeq || sig.Sequence <= l.reg.eventsSeq {
		return
	}
	l.reg.stopRead()
	l.reg.retries = 0
	l.reg.dirty = true
}

func (l *watcherLoop) onRegReply(completed *dbus.Call) {
	if l.genCtx.Err() != nil {
		return
	}
	// Drain queued wire-order signals before inspecting the reply.
	l.drainRegSignals()
	if completed == nil || completed != l.reg.readCall {
		return
	}
	l.reg.stopRead()
	var events []registryListener
	err := completed.Store(&events)
	if err == nil {
		if l.reg.owner != "" && completed.ResponseSequence > l.reg.eventsSeq {
			l.reg.eventsSeq = completed.ResponseSequence
			l.reg.retries = 0
			l.reg.backoffStep = 0
			l.reg.ready = true
			l.reg.count = len(events)
			l.reg.hasAnnounce = hasAnnouncementListener(events)
			l.reg.dirty = false
		} else {
			l.reg.dirty = false
		}
		return
	}
	if ownerMissing(err) {
		l.reg.backoffStep = 0
		l.reg.clearOwnerState()
		return
	}
	if delay := nextRegistryRetryDelay(&l.reg.retries); delay > 0 {
		l.reg.retryTimer.start(delay)
		return
	}
	l.reg.ready = false
	l.reg.count = 0
	l.reg.hasAnnounce = false
	l.reg.dirty = false
}

func (l *watcherLoop) publishSnapshot(fullProbed, compatProbed bool) {
	snap := ATSPIStatus{
		SessionReady: l.sess.ready,
		IsEnabled:    l.effectiveEnabled(),
	}
	if l.needReg() {
		snap.BusAddress = l.resolvedAddr()
		if l.reg.ready && l.reg.owner != "" {
			snap.RegistryReady = true
			snap.RegistryOwner = l.reg.owner
			snap.ListenerCount = l.reg.count
			snap.HasAnnounceListener = l.reg.hasAnnounce
		}
	}
	snap = normalizeATSPIStatus(snap)
	l.w.publish(l.myGen, snap, fullProbed, compatProbed)
}
