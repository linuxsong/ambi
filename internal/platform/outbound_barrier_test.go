package platform

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOutboundBarrierNilSafety(t *testing.T) {
	var b *OutboundBarrier
	var h *OutboundHandle

	b.BeginQuit()
	b.BeginShutdown()
	b.DrainOnShutdown(nil)
	b.MarkDead()
	b.Abort()
	b.Reset()
	b.SettleImmediate(context.Background(), nil, func(error) { t.Fatal("unexpected callback") }, nil)
	b.RunOperation(context.Background(), nil, func(error) { t.Fatal("unexpected callback") }, func(context.Context) error {
		t.Fatal("unexpected op")
		return nil
	})
	if gotH, ok := b.Begin(context.Background(), nil, func(error) {}); gotH != nil || ok {
		t.Fatalf("nil Begin = (%v, %v), want (nil, false)", gotH, ok)
	}
	if b.PendingCount() != 0 || b.IsQuitting() || b.IsShuttingDown() {
		t.Fatalf("nil queries unexpected: pending=%d quitting=%v shutting=%v",
			b.PendingCount(), b.IsQuitting(), b.IsShuttingDown())
	}
	opCtx, stop := b.OperationContext(nil) //nolint:staticcheck // verify nil context handling
	if opCtx == nil || opCtx.Err() != nil {
		t.Fatalf("nil OperationContext(nil) = %v", opCtx)
	}
	stop()
	type ctxKey struct{}
	valCtx := context.WithValue(context.Background(), ctxKey{}, "keep")
	opCtx2, stop2 := b.OperationContext(valCtx)
	if opCtx2 != valCtx || opCtx2.Value(ctxKey{}) != "keep" {
		t.Fatalf("nil OperationContext(valCtx) = %v", opCtx2)
	}
	stop2()

	h.Settle(errors.New("boom"), func(fn func()) { t.Fatal("unexpected post") })
	h.deliver()
	zeroH := &OutboundHandle{}
	zeroH.Settle(errors.New("boom"), func(fn func()) { t.Fatal("unexpected post") })
	zeroH.deliver()
}

func TestOutboundBarrierPhasesAndFireAndForget(t *testing.T) {
	var b OutboundBarrier
	var posted []func()
	post := func(fn func()) { posted = append(posted, fn) }
	drain := func() {
		q := posted
		posted = nil
		for _, fn := range q {
			fn()
		}
	}

	// Open: done == nil proceeds without entering pending.
	if h, ok := b.Begin(context.Background(), post, nil); h != nil || !ok || b.PendingCount() != 0 {
		t.Fatalf("Open Begin(nil) = (%v, %v, pending=%d), want (nil, true, 0)", h, ok, b.PendingCount())
	}
	// Open: done != nil enters pending and settles asynchronously once.
	sentinel := errors.New("real-err")
	var gotCalls int
	var gotErr error
	h, ok := b.Begin(context.Background(), post, func(err error) {
		gotCalls++
		gotErr = err
	})
	if h == nil || !ok || b.PendingCount() != 1 {
		t.Fatalf("Open Begin(done) = (%v, %v, pending=%d), want (handle, true, 1)", h, ok, b.PendingCount())
	}
	h.Settle(sentinel, post)
	h.Settle(errors.New("ignored-second"), post)
	if gotCalls != 0 || len(posted) != 1 || b.PendingCount() != 1 {
		t.Fatalf("after Settle before drain: calls=%d posted=%d pending=%d", gotCalls, len(posted), b.PendingCount())
	}
	drain()
	// Repeated deliver must be a safe no-op.
	h.deliver()
	if gotCalls != 1 || !errors.Is(gotErr, sentinel) || b.PendingCount() != 0 {
		t.Fatalf("after deliver: calls=%d err=%v pending=%d", gotCalls, gotErr, b.PendingCount())
	}

	// Open with canceled ctx: no side effect, async ErrCanceled for done != nil, silent for done == nil.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if hNil, ok := b.Begin(canceledCtx, post, nil); hNil != nil || ok || len(posted) != 0 {
		t.Fatalf("Open canceled Begin(nil) = (%v, %v, posted=%d)", hNil, ok, len(posted))
	}
	var cancelErr error
	if hC, ok := b.Begin(canceledCtx, post, func(err error) { cancelErr = err }); hC != nil || ok || b.PendingCount() != 1 {
		t.Fatalf("Open canceled Begin(done) = (%v, %v, pending=%d)", hC, ok, b.PendingCount())
	}
	drain()
	if !errors.Is(cancelErr, ErrCanceled) || b.PendingCount() != 0 {
		t.Fatalf("Open canceled err=%v pending=%d", cancelErr, b.PendingCount())
	}

	// SettleImmediate in Open preserves openErr; canceled ctx overrides to ErrCanceled; nil done is silent.
	b.SettleImmediate(context.Background(), post, nil, ErrUnsupported)
	var immOpen, immCancel error
	b.SettleImmediate(context.Background(), post, func(err error) { immOpen = err }, ErrUnsupported)
	b.SettleImmediate(canceledCtx, post, func(err error) { immCancel = err }, ErrUnsupported)
	if len(posted) != 2 || b.PendingCount() != 2 {
		t.Fatalf("SettleImmediate Open: posted=%d pending=%d", len(posted), b.PendingCount())
	}
	drain()
	if !errors.Is(immOpen, ErrUnsupported) || !errors.Is(immCancel, ErrCanceled) {
		t.Fatalf("SettleImmediate errs = (%v, %v)", immOpen, immCancel)
	}

	// RunOperation nil op is a safe no-op.
	b.RunOperation(context.Background(), post, func(error) { t.Fatal("unexpected") }, nil)

	// Transition to Quitting: done == nil silently blocked, done != nil posts ErrCanceled.
	b.BeginQuit()
	if !b.IsQuitting() || b.IsShuttingDown() {
		t.Fatalf("after BeginQuit: quitting=%v shutting=%v", b.IsQuitting(), b.IsShuttingDown())
	}
	if hQ, ok := b.Begin(context.Background(), post, nil); hQ != nil || ok || b.PendingCount() != 0 {
		t.Fatalf("Quitting Begin(nil) = (%v, %v, pending=%d)", hQ, ok, b.PendingCount())
	}
	var qBegin, qImm, qRun error
	b.Begin(context.Background(), post, func(err error) { qBegin = err })
	b.SettleImmediate(context.Background(), post, func(err error) { qImm = err }, ErrUnsupported)
	b.RunOperation(context.Background(), post, func(err error) { qRun = err }, func(context.Context) error {
		t.Fatal("op ran during Quitting")
		return nil
	})
	b.RunOperation(context.Background(), post, nil, func(context.Context) error {
		t.Fatal("fire-and-forget op ran during Quitting")
		return nil
	})
	if len(posted) != 3 || b.PendingCount() != 3 {
		t.Fatalf("Quitting posted=%d pending=%d, want 3/3", len(posted), b.PendingCount())
	}
	drain()
	if !errors.Is(qBegin, ErrCanceled) || !errors.Is(qImm, ErrCanceled) || !errors.Is(qRun, ErrCanceled) {
		t.Fatalf("Quitting errs = (%v, %v, %v)", qBegin, qImm, qRun)
	}

	// Transition to ShuttingDown: all admissions silently rejected with zero post/done/pending.
	b.BeginShutdown()
	if !b.IsQuitting() || !b.IsShuttingDown() {
		t.Fatalf("after BeginShutdown: quitting=%v shutting=%v", b.IsQuitting(), b.IsShuttingDown())
	}
	if hS, ok := b.Begin(context.Background(), post, func(error) { t.Fatal("unexpected") }); hS != nil || ok {
		t.Fatalf("ShuttingDown Begin = (%v, %v)", hS, ok)
	}
	b.SettleImmediate(context.Background(), post, func(error) { t.Fatal("unexpected") }, ErrUnsupported)
	b.RunOperation(context.Background(), post, func(error) { t.Fatal("unexpected") }, func(context.Context) error {
		t.Fatal("unexpected op")
		return nil
	})
	if len(posted) != 0 || b.PendingCount() != 0 {
		t.Fatalf("ShuttingDown posted=%d pending=%d, want 0/0", len(posted), b.PendingCount())
	}
}

func TestOutboundBarrierOperationContextAllPaths(t *testing.T) {
	type key struct{}
	var b OutboundBarrier

	// 1. Plain root contexts fast-return the epoch quitCtx.
	qNil, sNil := b.OperationContext(nil) //nolint:staticcheck // verify nil context handling
	qBG, sBG := b.OperationContext(context.Background())
	qTODO, sTODO := b.OperationContext(context.TODO())
	if qNil != qBG || qBG != qTODO || qBG.Err() != nil {
		t.Fatalf("root contexts did not share live quitCtx")
	}
	sNil()
	sBG()
	sTODO()

	// 2. WithValue(Background(), k, v) must preserve values and cancel on BeginQuit.
	valCtx := context.WithValue(context.Background(), key{}, "payload")
	opVal, stopVal := b.OperationContext(valCtx)
	if opVal.Value(key{}) != "payload" || opVal.Err() != nil {
		t.Fatalf("WithValue opCtx = (val=%v err=%v)", opVal.Value(key{}), opVal.Err())
	}

	// 3. Already-canceled userCtx returns itself with zero extra wrapping.
	deadCtx, cancelDead := context.WithCancel(context.WithValue(context.Background(), key{}, "dead"))
	cancelDead()
	opDead, stopDead := b.OperationContext(deadCtx)
	if opDead != deadCtx || opDead.Value(key{}) != "dead" || !errors.Is(opDead.Err(), context.Canceled) {
		t.Fatalf("canceled userCtx = (%v, %v)", opDead, opDead.Err())
	}
	stopDead()

	// 4. Synchronous race double-check path inside deriveOperationContext.
	preQuit, cancelPreQuit := context.WithCancel(context.Background())
	cancelPreQuit()
	dl := time.Now().Add(time.Minute)
	userWithDL, cancelDL := context.WithDeadline(context.WithValue(context.Background(), key{}, "race"), dl)
	defer cancelDL()
	opRace, stopRace := deriveOperationContext(userWithDL, preQuit, false)
	if opRace.Err() == nil || opRace.Value(key{}) != "race" {
		t.Fatalf("double-check race path failed: err=%v val=%v", opRace.Err(), opRace.Value(key{}))
	}
	if gotDL, ok := opRace.Deadline(); !ok || !gotDL.Equal(dl) {
		t.Fatalf("double-check deadline = (%v, %v), want %v", gotDL, ok, dl)
	}
	stopRace()

	// 5. Normal path cancels synchronously when BeginQuit runs, and stop unregisters cleanly.
	b.BeginQuit()
	deadline := time.Now().Add(2 * time.Second)
	for opVal.Err() == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if opVal.Err() == nil {
		t.Fatal("opVal was not canceled by BeginQuit")
	}
	stopVal()

	// 6. Calling OperationContext after BeginQuit returns synchronously canceled ctx preserving Value + Deadline.
	opAfter, stopAfter := b.OperationContext(userWithDL)
	if opAfter.Err() == nil || opAfter.Value(key{}) != "race" {
		t.Fatalf("quitting opCtx = (err=%v val=%v)", opAfter.Err(), opAfter.Value(key{}))
	}
	if gotDL, ok := opAfter.Deadline(); !ok || !gotDL.Equal(dl) {
		t.Fatalf("quitting deadline = (%v, %v), want %v", gotDL, ok, dl)
	}
	stopAfter()

	// 7. ensureQuitCtxLocked called first while already Quitting creates a pre-canceled quitCtx.
	var late OutboundBarrier
	late.BeginQuit()
	opLate, stopLate := late.OperationContext(context.Background())
	if opLate.Err() == nil {
		t.Fatal("ensureQuitCtxLocked after BeginQuit returned uncanceled ctx")
	}
	stopLate()

	// 8. Normal stop path before BeginQuit must keep quitCtx unaffected.
	var live OutboundBarrier
	opLive, stopLive := live.OperationContext(context.WithValue(context.Background(), key{}, "clean"))
	stopLive()
	if opLive.Err() == nil || live.IsQuitting() {
		t.Fatalf("stopLive state unexpected: opErr=%v quitting=%v", opLive.Err(), live.IsQuitting())
	}
}

func TestOutboundBarrierDrainOrderPreserveRealResultAndStop(t *testing.T) {
	var b OutboundBarrier
	var order []string
	var errs []error
	post := func(fn func()) { t.Fatal("Settle during ShuttingDown must not post") }

	h1, _ := b.Begin(context.Background(), nil, func(err error) {
		order = append(order, "h1")
		errs = append(errs, err)
	})
	h2, _ := b.Begin(context.Background(), nil, func(err error) {
		order = append(order, "h2")
		errs = append(errs, err)
	})
	h3, _ := b.Begin(context.Background(), nil, func(err error) {
		order = append(order, "h3")
		errs = append(errs, err)
	})

	realErr := errors.New("real-io-error")
	// Settle h1 before shutdown; h2 during ShuttingDown (must store without posting); h3 stays pending.
	h1.Settle(nil, nil)
	b.BeginShutdown()
	h2.Settle(realErr, post)

	stopAfterFirst := false
	b.DrainOnShutdown(func() bool { return stopAfterFirst })
	// First test FIFO order and real-vs-canceled results without stop aborting early.
	if !slices.Equal(order, []string{"h1", "h2", "h3"}) {
		t.Fatalf("DrainOnShutdown FIFO order = %v, want [h1 h2 h3]", order)
	}
	if errs[0] != nil || !errors.Is(errs[1], realErr) || !errors.Is(errs[2], ErrCanceled) {
		t.Fatalf("DrainOnShutdown errs = %v, want [nil, real-io-error, ErrCanceled]", errs)
	}
	if b.PendingCount() != 0 {
		t.Fatalf("PendingCount after drain = %d, want 0", b.PendingCount())
	}
	// Late settle after DrainOnShutdown is dropped.
	h3.Settle(errors.New("too-late"), post)

	// Verify stop() halts before invoking subsequent callbacks.
	var b2 OutboundBarrier
	var called []string
	b2.Begin(context.Background(), nil, func(error) { called = append(called, "a") })
	b2.Begin(context.Background(), nil, func(error) { called = append(called, "b") })
	calls := 0
	b2.DrainOnShutdown(func() bool {
		calls++
		return calls > 1
	})
	if !slices.Equal(called, []string{"a"}) {
		t.Fatalf("DrainOnShutdown stop() called = %v, want [a]", called)
	}
}

func TestOutboundBarrierAbortMarkDeadAndResetGenIsolation(t *testing.T) {
	var b OutboundBarrier
	var callbackRan atomic.Bool
	hOld, _ := b.Begin(context.Background(), nil, func(error) { callbackRan.Store(true) })
	oldCtx, stopOld := b.OperationContext(context.Background())
	defer stopOld()

	b.Abort()
	if oldCtx.Err() == nil || b.PendingCount() != 0 || !b.IsShuttingDown() {
		t.Fatalf("after Abort: ctxErr=%v pending=%d shutting=%v", oldCtx.Err(), b.PendingCount(), b.IsShuttingDown())
	}
	hOld.Settle(nil, func(func()) { callbackRan.Store(true) })
	hOld.deliver()
	if callbackRan.Load() {
		t.Fatal("Abort delivered a user callback")
	}

	// MarkDead sets dead phase and cancels quitCtx without invoking callbacks.
	var m OutboundBarrier
	var mRan atomic.Bool
	m.Begin(context.Background(), nil, func(error) { mRan.Store(true) })
	mCtx, stopM := m.OperationContext(context.Background())
	defer stopM()
	m.MarkDead()
	if mCtx.Err() == nil || !m.IsShuttingDown() || mRan.Load() {
		t.Fatalf("after MarkDead: ctxErr=%v shutting=%v ran=%v", mCtx.Err(), m.IsShuttingDown(), mRan.Load())
	}

	// Reset increments gen, cancels previous quitCtx, clears stale pending, and reopens barrier.
	hGen1, _ := m.Begin(context.Background(), nil, func(error) { mRan.Store(true) })
	_ = hGen1
	m.Reset()
	if m.IsQuitting() || m.IsShuttingDown() || m.PendingCount() != 0 {
		t.Fatalf("after Reset: quitting=%v shutting=%v pending=%d", m.IsQuitting(), m.IsShuttingDown(), m.PendingCount())
	}
	// Stale handle from gen 1 cannot settle or enter gen 2.
	hOld.Settle(nil, func(func()) { callbackRan.Store(true) })
	var gen2Err error
	hGen2, ok := m.Begin(context.Background(), nil, func(err error) { gen2Err = err })
	if hGen2 == nil || !ok || m.PendingCount() != 1 {
		t.Fatalf("gen2 Begin = (%v, %v, pending=%d)", hGen2, ok, m.PendingCount())
	}
	// Reset clears pending gen2 handles silently too.
	m.Reset()
	if m.PendingCount() != 0 || gen2Err != nil || mRan.Load() || callbackRan.Load() {
		t.Fatalf("second Reset leaked callback or pending: pending=%d", m.PendingCount())
	}

	// Reset on a fresh barrier with a live quitCtx cancels it cleanly.
	var r OutboundBarrier
	rCtx, stopR := r.OperationContext(context.Background())
	defer stopR()
	r.Reset()
	if rCtx.Err() == nil {
		t.Fatal("Reset did not cancel old quitCtx")
	}
}

func TestOutboundBarrierRunOperationAndConcurrentRace(t *testing.T) {
	var b OutboundBarrier
	var wg sync.WaitGroup
	var fired atomic.Int32
	postedCh := make(chan func(), 128)
	post := func(fn func()) { postedCh <- fn }

	// Fire-and-forget RunOperation runs op in Open phase.
	ffDone := make(chan struct{})
	b.RunOperation(context.Background(), post, nil, func(opCtx context.Context) error {
		if opCtx.Err() != nil {
			t.Errorf("fire-and-forget opCtx canceled in Open phase")
		}
		fired.Add(1)
		close(ffDone)
		return nil
	})
	<-ffDone
	if fired.Load() != 1 || b.PendingCount() != 0 {
		t.Fatalf("fire-and-forget fired=%d pending=%d", fired.Load(), b.PendingCount())
	}

	// Concurrent RunOperation + BeginQuit + DrainOnShutdown must never race or double-deliver.
	const n = 32
	var delivered [n]atomic.Int32
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			b.RunOperation(context.Background(), post, func(error) {
				delivered[idx].Add(1)
			}, func(opCtx context.Context) error {
				select {
				case <-opCtx.Done():
					return ErrCanceled
				case <-time.After(15 * time.Millisecond):
					return nil
				}
			})
		}(i)
	}
	time.Sleep(2 * time.Millisecond)
	b.BeginQuit()
	wg.Wait()
	b.DrainOnShutdown(nil)

	close(postedCh)
	for fn := range postedCh {
		fn()
	}
	for i := range n {
		if c := delivered[i].Load(); c > 1 {
			t.Fatalf("op %d delivered %d times, want <= 1", i, c)
		}
	}
	if b.PendingCount() != 0 {
		t.Fatalf("PendingCount after concurrent drain = %d, want 0", b.PendingCount())
	}
}
