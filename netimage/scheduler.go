package netimage

import (
	"context"
	"sync"
	"sync/atomic"
)

const maxQueuedEncodedBytes int64 = 64 << 20 // 64 MiB decode-queue backpressure threshold

type waiterState uint8

const (
	waiterQueued waiterState = iota
	waiterGranted
	waiterCanceled
	waiterClosed
)

// netLease represents single-use ownership of an acquired network slot.
// ReleaseOnce guarantees that the slot is released at most once across normal
// handoff to the decode queue, immediate decode grant, read failure, and
// cancellation.
type netLease struct {
	sched    *slotScheduler
	origin   string
	released atomic.Bool
}

func (l *netLease) ReleaseOnce() {
	if l == nil || l.sched == nil {
		return
	}
	if l.released.CompareAndSwap(false, true) {
		l.sched.release(l.origin)
	}
}

type slotWaiter struct {
	host         string
	encodedBytes int64
	state        waiterState
	ch           chan struct{}
}

type bpWaiter struct {
	ch chan struct{}
}

type slotScheduler struct {
	mu                 sync.Mutex
	maxGlobal          int
	maxPerHost         int // 0 disables per-host limit
	activeGlobal       int
	activeByHost       map[string]int
	queue              []*slotWaiter
	queuedEncodedBytes int64
	bpQueue            []*bpWaiter
	closed             bool
}

func newSlotScheduler(maxGlobal, maxPerHost int) *slotScheduler {
	s := &slotScheduler{
		maxGlobal:  max(1, maxGlobal),
		maxPerHost: max(0, maxPerHost),
	}
	if s.maxPerHost > 0 {
		s.activeByHost = make(map[string]int)
	}
	return s
}

func (s *slotScheduler) canGrantLocked(host string) bool {
	if s.activeGlobal >= s.maxGlobal {
		return false
	}
	if s.maxPerHost > 0 && s.activeByHost[host] >= s.maxPerHost {
		return false
	}
	return true
}

func (s *slotScheduler) grantActiveLocked(host string) {
	s.activeGlobal++
	if s.maxPerHost > 0 {
		s.activeByHost[host]++
	}
}

func (s *slotScheduler) enqueueLocked(w *slotWaiter) {
	w.state = waiterQueued
	s.queue = append(s.queue, w)
	s.queuedEncodedBytes += w.encodedBytes
}

func (s *slotScheduler) removeQueuedLocked(w *slotWaiter, next waiterState) bool {
	if w == nil || w.state != waiterQueued {
		return false
	}
	for i, cur := range s.queue {
		if cur != w {
			continue
		}
		copy(s.queue[i:], s.queue[i+1:])
		s.queue[len(s.queue)-1] = nil
		s.queue = s.queue[:len(s.queue)-1]
		w.state = next
		s.queuedEncodedBytes -= w.encodedBytes
		return true
	}
	return false
}

func (s *slotScheduler) canAcceptNewFetchLocked() bool {
	return !s.closed && (s.activeGlobal < s.maxGlobal || s.queuedEncodedBytes < maxQueuedEncodedBytes)
}

func (s *slotScheduler) wakeBackpressureLocked() {
	if len(s.bpQueue) == 0 {
		return
	}
	bps := s.bpQueue
	s.bpQueue = nil
	for _, bw := range bps {
		close(bw.ch)
	}
}

func (s *slotScheduler) removeBPWaiter(bw *bpWaiter) {
	s.mu.Lock()
	for i, cur := range s.bpQueue {
		if cur != bw {
			continue
		}
		copy(s.bpQueue[i:], s.bpQueue[i+1:])
		s.bpQueue[len(s.bpQueue)-1] = nil
		s.bpQueue = s.bpQueue[:len(s.bpQueue)-1]
		break
	}
	s.mu.Unlock()
}

func (s *slotScheduler) cancelErrLocked(ctx context.Context) error {
	if s.closed {
		return ErrClosed
	}
	return ctx.Err()
}

func (s *slotScheduler) allowNewFetch() bool {
	s.mu.Lock()
	ok := s.canAcceptNewFetchLocked()
	s.mu.Unlock()
	return ok
}

func (s *slotScheduler) waitBackpressure(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return ErrClosed
		}
		if s.canAcceptNewFetchLocked() {
			s.mu.Unlock()
			return nil
		}
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return err
		}
		bw := &bpWaiter{ch: make(chan struct{})}
		s.bpQueue = append(s.bpQueue, bw)
		s.mu.Unlock()

		select {
		case <-bw.ch:
		case <-ctx.Done():
			s.removeBPWaiter(bw)
			s.mu.Lock()
			err := s.cancelErrLocked(ctx)
			s.mu.Unlock()
			return err
		}
	}
}

func (s *slotScheduler) acquire(ctx context.Context, host string) error {
	return s.acquireWithCallback(ctx, host, 0, nil)
}

func (s *slotScheduler) acquireAfter(ctx context.Context, encodedBytes int64, onEnqueued func()) error {
	return s.acquireWithCallback(ctx, "", encodedBytes, onEnqueued)
}

func callIfNonNil(fn func()) {
	if fn != nil {
		fn()
	}
}

func (s *slotScheduler) acquireWithCallback(ctx context.Context, host string, encodedBytes int64, onEnqueued func()) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		callIfNonNil(onEnqueued)
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		callIfNonNil(onEnqueued)
		return err
	}
	if s.canGrantLocked(host) {
		s.grantActiveLocked(host)
		s.mu.Unlock()
		callIfNonNil(onEnqueued)
		return nil
	}
	w := &slotWaiter{
		host:         host,
		encodedBytes: encodedBytes,
		ch:           make(chan struct{}),
	}
	s.enqueueLocked(w)
	s.mu.Unlock()
	callIfNonNil(onEnqueued)

	select {
	case <-w.ch:
		return s.finishGrantedWaiter(ctx, w)
	case <-ctx.Done():
		return s.finishCanceledWaiter(ctx, w)
	}
}

func (s *slotScheduler) finishGrantedWaiter(ctx context.Context, w *slotWaiter) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w.state == waiterGranted {
		if s.closed || ctx.Err() != nil {
			s.releaseLocked(w.host)
			return s.cancelErrLocked(ctx)
		}
		return nil
	}
	return ErrClosed
}

func (s *slotScheduler) finishCanceledWaiter(ctx context.Context, w *slotWaiter) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch w.state {
	case waiterGranted:
		s.releaseLocked(w.host)
	case waiterQueued:
		s.removeQueuedLocked(w, waiterCanceled)
		if s.canAcceptNewFetchLocked() {
			s.wakeBackpressureLocked()
		}
	case waiterCanceled, waiterClosed:
	}
	return s.cancelErrLocked(ctx)
}

func (s *slotScheduler) release(host string) {
	s.mu.Lock()
	s.releaseLocked(host)
	s.mu.Unlock()
}

func (s *slotScheduler) releaseLocked(host string) {
	if s.maxPerHost > 0 {
		if n := s.activeByHost[host] - 1; n <= 0 {
			delete(s.activeByHost, host)
		} else {
			s.activeByHost[host] = n
		}
	}
	if s.activeGlobal > 0 {
		s.activeGlobal--
	}
	if !s.closed {
		for _, w := range s.queue {
			if !s.canGrantLocked(w.host) {
				continue
			}
			s.removeQueuedLocked(w, waiterGranted)
			s.grantActiveLocked(w.host)
			close(w.ch)
			break
		}
	}
	if s.canAcceptNewFetchLocked() {
		s.wakeBackpressureLocked()
	}
}

func (s *slotScheduler) closeAll() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	waiters := s.queue
	s.queue = nil
	s.queuedEncodedBytes = 0
	for _, w := range waiters {
		w.state = waiterClosed
	}
	bps := s.bpQueue
	s.bpQueue = nil
	s.mu.Unlock()

	for _, w := range waiters {
		close(w.ch)
	}
	for _, bw := range bps {
		close(bw.ch)
	}
}

func acquireNetWithBackpressure(ctx context.Context, origin string, netSched, decodeSched *slotScheduler) (*netLease, error) {
	for {
		if err := decodeSched.waitBackpressure(ctx); err != nil {
			return nil, err
		}
		if err := netSched.acquire(ctx, origin); err != nil {
			return nil, err
		}
		if decodeSched.allowNewFetch() {
			return &netLease{sched: netSched, origin: origin}, nil
		}
		netSched.release(origin)
	}
}
