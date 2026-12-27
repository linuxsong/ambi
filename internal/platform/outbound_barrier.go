package platform

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type outboundPhase uint32

const (
	outboundOpen outboundPhase = iota
	outboundQuitting
	outboundShuttingDown
	outboundDead
)

type outboundHandleState uint8

const (
	handlePending outboundHandleState = iota
	handleSettled
	handleDelivered
)

var closedBarrierCh = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

var closedQuitCtx = &quitContext{ch: closedBarrierCh}

// quitContext is the shared epoch context returned for plain root contexts.
// It is always used as a pointer so qNil == qBG == qTODO holds without boxing issues.
type quitContext struct {
	ch chan struct{}
}

func (c *quitContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *quitContext) Done() <-chan struct{}       { return c.ch }
func (c *quitContext) Value(any) any               { return nil }
func (c *quitContext) Err() error {
	select {
	case <-c.ch:
		return context.Canceled
	default:
		return nil
	}
}

type closeEntry struct {
	ch   chan struct{}
	once sync.Once
	err  error
}

func (e *closeEntry) closeWith(err error) {
	if err == nil {
		err = context.Canceled
	}
	e.once.Do(func() {
		e.err = err
		close(e.ch)
	})
}

// barrierContext wraps a non-root parent context while using a pointer receiver
// so custom parent contexts holding uncomparable fields never panic on equality.
type barrierContext struct {
	parent context.Context
	done   <-chan struct{}
	entry  *closeEntry
}

func (c *barrierContext) Deadline() (time.Time, bool) { return c.parent.Deadline() }
func (c *barrierContext) Done() <-chan struct{}       { return c.done }
func (c *barrierContext) Value(key any) any           { return c.parent.Value(key) }
func (c *barrierContext) Err() error {
	if c.entry != nil {
		select {
		case <-c.entry.ch:
			return c.entry.err
		default:
			if err := c.parent.Err(); err != nil {
				c.entry.closeWith(err)
				return c.entry.err
			}
			select {
			case <-c.entry.ch:
				return c.entry.err
			default:
				return nil
			}
		}
	}
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

// OutboundBarrier coordinates outbound shell/launcher operations across
// platform quit and shutdown transitions. Its zero value is ready in Open phase.
// Its mutex is a pure leaf lock: no external context methods or user callbacks
// run while mu is held.
// While the platform is live, ctx cancellation follows ADR-083 (preserve the real
// host outcome past the irreversible point); during platform exit,
// DrainOnShutdown force-drains undelivered handles without blocking on remote
// host calls, preserving settled outcomes and canceling still-pending ones.
type OutboundBarrier struct {
	mu      sync.Mutex
	phase   atomic.Uint32 // mirrors locked phase for lock-free reads
	gen     uint64        // incremented on Reset() across Darwin Run cycles
	nextSeq uint64        // monotonic FIFO order for deterministic DrainOnShutdown
	quit    *quitContext
	closers map[*closeEntry]struct{}
	pending map[*OutboundHandle]struct{}
}

// OutboundHandle represents one tracked outbound operation admitted by an
// OutboundBarrier. A nil or zero-value handle is a safe no-op.
type OutboundHandle struct {
	barrier *OutboundBarrier
	gen     uint64
	seq     uint64
	done    func(error)
	err     error
	state   outboundHandleState // handlePending -> handleSettled -> handleDelivered
}

type drainedOutbound struct {
	seq  uint64
	done func(error)
	err  error
}

func noopStop() {}

func isPlainRootContext(ctx context.Context) bool {
	return ctx == nil || ctx == context.Background() || ctx == context.TODO()
}

func (b *OutboundBarrier) ensureQuitLocked() *quitContext {
	if b.quit == nil {
		b.quit = &quitContext{ch: make(chan struct{})}
	}
	return b.quit
}

func (b *OutboundBarrier) registerCloserLocked() *closeEntry {
	entry := &closeEntry{ch: make(chan struct{})}
	if b.closers == nil {
		b.closers = make(map[*closeEntry]struct{})
	}
	b.closers[entry] = struct{}{}
	return entry
}

// closeAllLocked closes the current epoch quit channel and every registered
// closeEntry without calling any external context or callback code.
func (b *OutboundBarrier) closeAllLocked() {
	if b.quit != nil && b.quit != closedQuitCtx {
		close(b.quit.ch)
	}
	for e := range b.closers {
		e.closeWith(context.Canceled)
	}
	b.closers = nil
}

func (b *OutboundBarrier) advanceLocked(target outboundPhase) {
	b.closeAllLocked()
	b.quit = closedQuitCtx
	if outboundPhase(b.phase.Load()) < target {
		b.phase.Store(uint32(target))
	}
}

func (b *OutboundBarrier) enqueueLocked(done func(error), state outboundHandleState, err error) *OutboundHandle {
	b.nextSeq++
	h := &OutboundHandle{
		barrier: b,
		gen:     b.gen,
		seq:     b.nextSeq,
		done:    done,
		err:     err,
		state:   state,
	}
	if b.pending == nil {
		b.pending = make(map[*OutboundHandle]struct{})
	}
	b.pending[h] = struct{}{}
	return h
}

func (b *OutboundBarrier) clearPendingLocked() {
	for h := range b.pending {
		h.state = handleDelivered
		h.done = nil
	}
	b.pending = nil
}

func (b *OutboundBarrier) isAbortedOrReset(drainGen uint64) bool {
	b.mu.Lock()
	aborted := outboundPhase(b.phase.Load()) == outboundDead || b.gen != drainGen
	b.mu.Unlock()
	return aborted
}

// BeginQuit advances the barrier to at least Quitting and closes every derived
// context channel. Safe from any goroutine and idempotent.
func (b *OutboundBarrier) BeginQuit() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.advanceLocked(outboundQuitting)
	b.mu.Unlock()
}

// BeginShutdown advances the barrier to at least ShuttingDown and closes every
// derived context channel. Safe from any goroutine and idempotent.
func (b *OutboundBarrier) BeginShutdown() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.advanceLocked(outboundShuttingDown)
	b.mu.Unlock()
}

// DrainOnShutdown advances to at least ShuttingDown, atomically claims all
// undelivered handles in FIFO sequence order, and invokes callbacks outside
// the lock. Unlike live ctx cancellation, it does not wait for unanswered
// remote host calls: settled handles preserve their real error, pending handles
// settle with ErrCanceled, and late settlements are discarded. Stop checks run
// before each callback; the currently executing callback runs outside mu so
// concurrent Abort/Reset is never blocked.
func (b *OutboundBarrier) DrainOnShutdown(stop func() bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if outboundPhase(b.phase.Load()) == outboundDead {
		b.closeAllLocked()
		b.clearPendingLocked()
		b.mu.Unlock()
		return
	}
	b.advanceLocked(outboundShuttingDown)
	drainGen := b.gen
	var items []drainedOutbound
	if len(b.pending) > 0 {
		items = make([]drainedOutbound, 0, len(b.pending))
		for h := range b.pending {
			err := h.err
			if h.state == handlePending {
				err = ErrCanceled
			}
			items = append(items, drainedOutbound{
				seq:  h.seq,
				done: h.done,
				err:  err,
			})
			h.state = handleDelivered
			h.done = nil
		}
		b.pending = nil
	}
	b.mu.Unlock()

	slices.SortFunc(items, func(a, c drainedOutbound) int {
		return cmp.Compare(a.seq, c.seq)
	})
	for _, it := range items {
		if (stop != nil && stop()) || b.isAbortedOrReset(drainGen) {
			break
		}
		it.done(it.err)
	}
}

// MarkDead advances the barrier to Dead, closes every derived context channel,
// and discards any remaining pending handles without invoking user callbacks.
func (b *OutboundBarrier) MarkDead() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.advanceLocked(outboundDead)
	b.clearPendingLocked()
	b.mu.Unlock()
}

// Abort immediately transitions to Dead, closes every derived context channel,
// and discards all pending handles without invoking user callbacks. Intended for
// FFI fatal abort and minimal teardown paths.
func (b *OutboundBarrier) Abort() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.advanceLocked(outboundDead)
	b.clearPendingLocked()
	b.mu.Unlock()
}

// Reset returns the barrier to Open in a new generation. Intended strictly for
// restarting a dead Darwin Run cycle.
func (b *OutboundBarrier) Reset() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closeAllLocked()
	b.quit = nil
	b.clearPendingLocked()
	b.gen++
	b.phase.Store(uint32(outboundOpen))
	b.mu.Unlock()
}

// Begin admits an outbound operation under the current barrier phase.
// In ShuttingDown/Dead it silently returns (nil, false).
// In Quitting or when ctx is already canceled it posts ErrCanceled when done != nil
// and returns (nil, false) without running side effects.
// In Open it returns (nil, true) for fire-and-forget calls (done == nil) and a
// tracked pending handle otherwise.
func (b *OutboundBarrier) Begin(ctx context.Context, post func(func()), done func(error)) (h *OutboundHandle, proceed bool) {
	if b == nil {
		return nil, false
	}
	userCanceled := ShellCanceled(ctx) != nil
	b.mu.Lock()
	phase := outboundPhase(b.phase.Load())
	if phase >= outboundShuttingDown {
		b.mu.Unlock()
		return nil, false
	}
	if phase == outboundQuitting || userCanceled {
		if done == nil {
			b.mu.Unlock()
			return nil, false
		}
		h = b.enqueueLocked(done, handleSettled, ErrCanceled)
		b.mu.Unlock()
		if post != nil {
			post(h.deliver)
		}
		return nil, false
	}
	if done == nil {
		b.mu.Unlock()
		return nil, true
	}
	h = b.enqueueLocked(done, handlePending, nil)
	b.mu.Unlock()
	return h, true
}

// SettleImmediate tracks and asynchronously delivers an immediate result.
// In ShuttingDown/Dead or when done == nil it returns silently; in Quitting or
// when ctx is already canceled it delivers ErrCanceled instead of openErr.
func (b *OutboundBarrier) SettleImmediate(ctx context.Context, post func(func()), done func(error), openErr error) {
	if b == nil || done == nil {
		return
	}
	userCanceled := ShellCanceled(ctx) != nil
	b.mu.Lock()
	phase := outboundPhase(b.phase.Load())
	if phase >= outboundShuttingDown {
		b.mu.Unlock()
		return
	}
	err := openErr
	if phase == outboundQuitting || userCanceled {
		err = ErrCanceled
	}
	h := b.enqueueLocked(done, handleSettled, err)
	b.mu.Unlock()
	if post != nil {
		post(h.deliver)
	}
}

func (b *OutboundBarrier) linkParentContext(userCtx context.Context, entry *closeEntry) (context.Context, func()) {
	opCtx := &barrierContext{parent: userCtx, done: entry.ch, entry: entry}
	select {
	case <-entry.ch:
		return opCtx, noopStop
	default:
	}
	stopUser := context.AfterFunc(userCtx, func() {
		entry.closeWith(userCtx.Err())
	})
	if err := userCtx.Err(); err != nil {
		entry.closeWith(err)
		stopUser()
	}
	stop := func() {
		stopUser()
		entry.closeWith(context.Canceled)
		b.mu.Lock()
		delete(b.closers, entry)
		b.mu.Unlock()
	}
	return opCtx, stop
}

func (b *OutboundBarrier) prepareOpenContextLocked(plainRoot bool, userCtx context.Context, userDone <-chan struct{}) (context.Context, *closeEntry) {
	if plainRoot {
		return b.ensureQuitLocked(), nil
	}
	if userDone == nil {
		return &barrierContext{parent: userCtx, done: b.ensureQuitLocked().ch}, nil
	}
	return nil, b.registerCloserLocked()
}

// OperationContext derives a context canceled synchronously by BeginQuit,
// BeginShutdown, Abort, MarkDead, Reset, or userCtx while preserving userCtx
// values and deadlines. Call stop when the operation finishes to release the
// barrier registration: for cancelable userCtx it cancels the derived context
// synchronously, while for contexts with a nil Done channel it is a no-op so
// sibling callers sharing the epoch channel remain unaffected.
func (b *OutboundBarrier) OperationContext(userCtx context.Context) (opCtx context.Context, stop func()) {
	if b == nil {
		if userCtx == nil {
			return context.Background(), noopStop
		}
		return userCtx, noopStop
	}
	plainRoot := isPlainRootContext(userCtx)
	var userDone <-chan struct{}
	if !plainRoot {
		if userCtx.Err() != nil {
			return userCtx, noopStop
		}
		userDone = userCtx.Done()
	}
	b.mu.Lock()
	if outboundPhase(b.phase.Load()) >= outboundQuitting {
		b.mu.Unlock()
		if plainRoot {
			return closedQuitCtx, noopStop
		}
		return &barrierContext{parent: userCtx, done: closedBarrierCh}, noopStop
	}
	opCtx, entry := b.prepareOpenContextLocked(plainRoot, userCtx, userDone)
	b.mu.Unlock()
	if entry == nil {
		return opCtx, noopStop
	}
	return b.linkParentContext(userCtx, entry)
}

// RunOperation atomically admits ctx, registers same-epoch cancellation and the
// handle under a single leaf-lock acquisition, links userCtx outside the lock,
// and settles the real result of op.
func (b *OutboundBarrier) RunOperation(ctx context.Context, post func(func()), done func(error), op func(opCtx context.Context) error) {
	if b == nil || op == nil {
		return
	}
	plainRoot := isPlainRootContext(ctx)
	userCanceled := false
	var userDone <-chan struct{}
	if !plainRoot {
		userCanceled = ctx.Err() != nil
		if !userCanceled {
			userDone = ctx.Done()
		}
	}

	b.mu.Lock()
	phase := outboundPhase(b.phase.Load())
	if phase >= outboundShuttingDown {
		b.mu.Unlock()
		return
	}
	if phase == outboundQuitting || userCanceled {
		if done == nil {
			b.mu.Unlock()
			return
		}
		h := b.enqueueLocked(done, handleSettled, ErrCanceled)
		b.mu.Unlock()
		if post != nil {
			post(h.deliver)
		}
		return
	}

	opCtx, entry := b.prepareOpenContextLocked(plainRoot, ctx, userDone)
	var h *OutboundHandle
	if done != nil {
		h = b.enqueueLocked(done, handlePending, nil)
	}
	b.mu.Unlock()

	stop := noopStop
	if entry != nil {
		opCtx, stop = b.linkParentContext(ctx, entry)
	}
	go func() {
		defer stop()
		h.Settle(op(opCtx), post)
	}()
}

// Settle records the real outcome of a pending operation. Before ShuttingDown
// it schedules delivery through post; during ShuttingDown it preserves the
// outcome for DrainOnShutdown to deliver on the UI thread.
func (h *OutboundHandle) Settle(err error, post func(func())) {
	if h == nil || h.barrier == nil {
		return
	}
	b := h.barrier
	b.mu.Lock()
	if h.gen != b.gen || h.state != handlePending {
		b.mu.Unlock()
		return
	}
	h.err = err
	h.state = handleSettled
	shouldPost := outboundPhase(b.phase.Load()) < outboundShuttingDown && post != nil
	b.mu.Unlock()
	if shouldPost {
		post(h.deliver)
	}
}

func (h *OutboundHandle) deliver() {
	if h == nil || h.barrier == nil {
		return
	}
	b := h.barrier
	b.mu.Lock()
	if h.gen != b.gen || h.state == handleDelivered || outboundPhase(b.phase.Load()) == outboundDead || h.done == nil {
		b.mu.Unlock()
		return
	}
	h.state = handleDelivered
	if b.pending != nil {
		delete(b.pending, h)
	}
	done, err := h.done, h.err
	h.done = nil
	b.mu.Unlock()
	done(err)
}

// PendingCount returns the number of undelivered handles in the current epoch.
func (b *OutboundBarrier) PendingCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	n := len(b.pending)
	b.mu.Unlock()
	return n
}

// IsQuitting reports whether the barrier has reached at least Quitting.
func (b *OutboundBarrier) IsQuitting() bool {
	if b == nil {
		return false
	}
	return outboundPhase(b.phase.Load()) >= outboundQuitting
}

// Canceled returns ErrCanceled when ctx has ended or the barrier has entered at
// least Quitting. ShellCanceled(ctx) is evaluated first so a ctx.Err() call
// that triggers Quit() synchronously before returning nil is still observed.
func (b *OutboundBarrier) Canceled(ctx context.Context) error {
	if ShellCanceled(ctx) != nil || b.IsQuitting() {
		return ErrCanceled
	}
	return nil
}

// IsShuttingDown reports whether the barrier has reached at least ShuttingDown.
func (b *OutboundBarrier) IsShuttingDown() bool {
	if b == nil {
		return false
	}
	return outboundPhase(b.phase.Load()) >= outboundShuttingDown
}
