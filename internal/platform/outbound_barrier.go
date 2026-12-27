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
type OutboundBarrier struct {
	mu         sync.Mutex
	phase      atomic.Uint32 // mirrors locked phase for lock-free reads
	gen        uint64        // incremented on Reset() across Darwin Run cycles
	nextSeq    uint64        // monotonic FIFO order for deterministic DrainOnShutdown
	quitCtx    context.Context
	quitCancel context.CancelFunc
	pending    map[*OutboundHandle]struct{}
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

func (b *OutboundBarrier) ensureQuitCtxLocked() context.Context {
	if b.quitCtx == nil {
		b.quitCtx, b.quitCancel = context.WithCancel(context.Background())
		if outboundPhase(b.phase.Load()) >= outboundQuitting {
			b.quitCancel()
		}
	}
	return b.quitCtx
}

func (b *OutboundBarrier) advanceLocked(target outboundPhase) {
	if outboundPhase(b.phase.Load()) < target {
		b.phase.Store(uint32(target))
	}
	if b.quitCancel != nil {
		b.quitCancel()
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
// the lock. Settled handles preserve their real error; pending handles settle
// with ErrCanceled. Iteration stops before the next callback when stop returns true.
func (b *OutboundBarrier) DrainOnShutdown(stop func() bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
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

// MarkDead advances the barrier to Dead and cancels the current epoch quit
// context without invoking user callbacks.
func (b *OutboundBarrier) MarkDead() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.advanceLocked(outboundDead)
	b.mu.Unlock()
}

// Abort immediately transitions to Dead, cancels the quit context, and discards
// all pending handles without invoking user callbacks. Intended for FFI fatal
// abort and minimal teardown paths.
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
	if b.quitCancel != nil {
		b.quitCancel()
	}
	b.quitCtx = nil
	b.quitCancel = nil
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

func deriveOperationContext(userCtx, quitCtx context.Context, quitting bool) (context.Context, func()) {
	if userCtx == nil || userCtx == context.Background() || userCtx == context.TODO() {
		return quitCtx, noopStop
	}
	if userCtx.Err() != nil {
		return userCtx, noopStop
	}
	if quitting {
		opCtx, cancel := context.WithCancel(userCtx)
		cancel()
		return opCtx, noopStop
	}
	opCtx, cancel := context.WithCancel(userCtx)
	stopAfter := context.AfterFunc(quitCtx, cancel)
	if quitCtx.Err() != nil {
		stopAfter()
		cancel()
		return opCtx, noopStop
	}
	return opCtx, func() {
		stopAfter()
		cancel()
	}
}

// OperationContext derives a context canceled by either userCtx or the current
// epoch quit context while preserving userCtx values and deadlines.
// Call stop when the operation finishes to avoid retaining AfterFunc links.
func (b *OutboundBarrier) OperationContext(userCtx context.Context) (opCtx context.Context, stop func()) {
	if b == nil {
		if userCtx == nil {
			return context.Background(), noopStop
		}
		return userCtx, noopStop
	}
	b.mu.Lock()
	quitCtx := b.ensureQuitCtxLocked()
	quitting := outboundPhase(b.phase.Load()) >= outboundQuitting
	b.mu.Unlock()
	return deriveOperationContext(userCtx, quitCtx, quitting)
}

// RunOperation atomically admits ctx, captures the current epoch quit context
// before launching the worker goroutine, and settles the real result of op.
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
	quitCtx := b.ensureQuitCtxLocked()
	var h *OutboundHandle
	if done != nil {
		h = b.enqueueLocked(done, handlePending, nil)
	}
	b.mu.Unlock()

	opCtx, stop := deriveOperationContext(ctx, quitCtx, false)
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
	if h.state == handleDelivered {
		b.mu.Unlock()
		return
	}
	h.state = handleDelivered
	if h.gen == b.gen && b.pending != nil {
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
