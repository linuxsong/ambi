package platform

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"sync/atomic"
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

// OutboundBarrier coordinates outbound shell/launcher operations across
// platform quit and shutdown transitions. Its zero value is ready in Open phase.
// While the platform is live, ctx cancellation follows ADR-083 (preserve the real
// host outcome past the irreversible point); during platform exit,
// DrainOnShutdown force-drains undelivered handles without blocking on remote
// host calls, preserving settled outcomes and canceling still-pending ones.
type OutboundBarrier struct {
	mu         sync.Mutex
	phase      atomic.Uint32 // mirrors locked phase for lock-free reads
	gen        uint64        // incremented on Reset() across Darwin Run cycles
	nextSeq    uint64        // monotonic FIFO order for deterministic DrainOnShutdown
	quitCtx    context.Context
	quitCancel context.CancelFunc
	cancels    map[*cancelEntry]struct{}
	pending    map[*OutboundHandle]struct{}
}

type cancelEntry struct {
	cancel context.CancelFunc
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

func (b *OutboundBarrier) ensureQuitCtxLocked() context.Context {
	if b.quitCtx == nil {
		ctx, cancel := context.WithCancel(context.Background())
		if outboundPhase(b.phase.Load()) >= outboundQuitting {
			cancel()
			b.quitCtx = ctx
			return ctx
		}
		b.quitCtx = ctx
		b.quitCancel = cancel
	}
	return b.quitCtx
}

// cancelAllLocked synchronously cancels the epoch quit context and every
// derived operation context while holding b.mu. stdlib context.WithCancel's
// cancel func only touches its internal leaf lock and runs AfterFunc listeners
// on new goroutines, so it never re-enters barrier or platform locks.
func (b *OutboundBarrier) cancelAllLocked() {
	if b.quitCancel != nil {
		b.quitCancel()
		b.quitCancel = nil
	}
	for e := range b.cancels {
		e.cancel()
	}
	b.cancels = nil
}

func (b *OutboundBarrier) advanceLocked(target outboundPhase) {
	if outboundPhase(b.phase.Load()) < target {
		b.phase.Store(uint32(target))
	}
	b.cancelAllLocked()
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

// BeginQuit advances the barrier to at least Quitting and cancels the current
// epoch quit context. Safe from any goroutine and idempotent.
func (b *OutboundBarrier) BeginQuit() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.advanceLocked(outboundQuitting)
	b.mu.Unlock()
}

// BeginShutdown advances the barrier to at least ShuttingDown and cancels the
// current epoch quit context. Safe from any goroutine and idempotent.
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
// settle with ErrCanceled, and late settlements are discarded. Iteration stops
// before the next callback when stop returns true.
func (b *OutboundBarrier) DrainOnShutdown(stop func() bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if outboundPhase(b.phase.Load()) == outboundDead {
		b.cancelAllLocked()
		b.clearPendingLocked()
		b.mu.Unlock()
		return
	}
	b.advanceLocked(outboundShuttingDown)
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
		if stop != nil && stop() {
			break
		}
		it.done(it.err)
	}
}

// MarkDead advances the barrier to Dead, cancels every derived context, and
// discards any remaining pending handles without invoking user callbacks.
func (b *OutboundBarrier) MarkDead() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.advanceLocked(outboundDead)
	b.clearPendingLocked()
	b.mu.Unlock()
}

// Abort immediately transitions to Dead, cancels every derived context, and
// discards all pending handles without invoking user callbacks. Intended for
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
	b.cancelAllLocked()
	b.quitCtx = nil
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
	b.mu.Lock()
	phase := outboundPhase(b.phase.Load())
	if phase >= outboundShuttingDown {
		b.mu.Unlock()
		return nil, false
	}
	if phase == outboundQuitting || ShellCanceled(ctx) != nil {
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
	b.mu.Lock()
	phase := outboundPhase(b.phase.Load())
	if phase >= outboundShuttingDown {
		b.mu.Unlock()
		return
	}
	err := openErr
	if phase == outboundQuitting || ShellCanceled(ctx) != nil {
		err = ErrCanceled
	}
	h := b.enqueueLocked(done, handleSettled, err)
	b.mu.Unlock()
	if post != nil {
		post(h.deliver)
	}
}

// deriveOpenOperationContextLocked must be called with b.mu held while in
// outboundOpen, and after the caller has checked that any non-root userCtx has
// Err() == nil.
func (b *OutboundBarrier) deriveOpenOperationContextLocked(userCtx context.Context) (context.Context, func()) {
	if isPlainRootContext(userCtx) {
		return b.ensureQuitCtxLocked(), noopStop
	}
	opCtx, cancel := context.WithCancel(userCtx)
	entry := &cancelEntry{cancel: cancel}
	if b.cancels == nil {
		b.cancels = make(map[*cancelEntry]struct{})
	}
	b.cancels[entry] = struct{}{}
	stop := func() {
		b.mu.Lock()
		delete(b.cancels, entry)
		b.mu.Unlock()
		cancel()
	}
	return opCtx, stop
}

// OperationContext derives a context canceled synchronously by BeginQuit,
// BeginShutdown, Abort, MarkDead, Reset, or userCtx while preserving userCtx
// values and deadlines. Call stop when the operation finishes to release entry.
func (b *OutboundBarrier) OperationContext(userCtx context.Context) (opCtx context.Context, stop func()) {
	if b == nil {
		if userCtx == nil {
			return context.Background(), noopStop
		}
		return userCtx, noopStop
	}
	if !isPlainRootContext(userCtx) && userCtx.Err() != nil {
		return userCtx, noopStop
	}
	b.mu.Lock()
	if outboundPhase(b.phase.Load()) >= outboundQuitting {
		if isPlainRootContext(userCtx) {
			ctx := b.ensureQuitCtxLocked()
			b.mu.Unlock()
			return ctx, noopStop
		}
		b.mu.Unlock()
		opCtx, cancel := context.WithCancel(userCtx)
		cancel()
		return opCtx, noopStop
	}
	opCtx, stop = b.deriveOpenOperationContextLocked(userCtx)
	b.mu.Unlock()
	return opCtx, stop
}

// RunOperation atomically admits ctx, derives the same-epoch operation context,
// and registers the handle under one lock acquisition before launching the
// worker goroutine.
func (b *OutboundBarrier) RunOperation(ctx context.Context, post func(func()), done func(error), op func(opCtx context.Context) error) {
	if b == nil || op == nil {
		return
	}
	b.mu.Lock()
	phase := outboundPhase(b.phase.Load())
	if phase >= outboundShuttingDown {
		b.mu.Unlock()
		return
	}
	if phase == outboundQuitting || ShellCanceled(ctx) != nil {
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
	opCtx, stop := b.deriveOpenOperationContextLocked(ctx)
	var h *OutboundHandle
	if done != nil {
		h = b.enqueueLocked(done, handlePending, nil)
	}
	b.mu.Unlock()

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

// IsShuttingDown reports whether the barrier has reached at least ShuttingDown.
func (b *OutboundBarrier) IsShuttingDown() bool {
	if b == nil {
		return false
	}
	return outboundPhase(b.phase.Load()) >= outboundShuttingDown
}
