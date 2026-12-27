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
	if err := b.Canceled(context.Background()); err != nil {
		t.Fatalf("nil Canceled(Background) = %v, want nil", err)
	}
	canceledCtx, cancelNil := context.WithCancel(context.Background())
	cancelNil()
	if err := b.Canceled(canceledCtx); !errors.Is(err, ErrCanceled) {
		t.Fatalf("nil Canceled(canceled) = %v, want ErrCanceled", err)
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

	// 4. Normal path cancels synchronously when BeginQuit runs (no polling), and
	// stop removes the entry from b.cancels cleanly.
	dl := time.Now().Add(time.Minute)
	userWithDL, cancelDL := context.WithDeadline(context.WithValue(context.Background(), key{}, "race"), dl)
	defer cancelDL()
	opDL, stopDL := b.OperationContext(userWithDL)
	if opDL.Err() != nil || opDL.Value(key{}) != "race" {
		t.Fatalf("open deadline opCtx = (err=%v val=%v)", opDL.Err(), opDL.Value(key{}))
	}
	if gotDL, ok := opDL.Deadline(); !ok || !gotDL.Equal(dl) {
		t.Fatalf("open deadline = (%v, %v), want %v", gotDL, ok, dl)
	}
	b.BeginQuit()
	if opVal.Err() == nil || opDL.Err() == nil {
		t.Fatalf("BeginQuit did not synchronously cancel derived contexts: val=%v dl=%v", opVal.Err(), opDL.Err())
	}
	stopVal()
	stopDL()

	// 5. BeginShutdown, Abort, and Reset also cancel synchronously.
	for name, trigger := range map[string]func(*OutboundBarrier){
		"BeginShutdown": func(ob *OutboundBarrier) { ob.BeginShutdown() },
		"Abort":         func(ob *OutboundBarrier) { ob.Abort() },
		"Reset":         func(ob *OutboundBarrier) { ob.Reset() },
	} {
		var ob OutboundBarrier
		ctx, stop := ob.OperationContext(context.WithValue(context.Background(), key{}, name))
		trigger(&ob)
		if ctx.Err() == nil {
			t.Fatalf("%s did not synchronously cancel derived context", name)
		}
		stop()
	}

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

	// 8. Normal stop path on a cancelable userCtx cancels only that derived
	// context synchronously and leaves quitCtx unaffected.
	var live OutboundBarrier
	cancelParent, cancelLiveParent := context.WithCancel(context.WithValue(context.Background(), key{}, "clean"))
	defer cancelLiveParent()
	opLive, stopLive := live.OperationContext(cancelParent)
	stopLive()
	if opLive.Err() == nil || live.IsQuitting() {
		t.Fatalf("stopLive state unexpected: opErr=%v quitting=%v", opLive.Err(), live.IsQuitting())
	}

	// 9. stop() on a nil-Done context (WithValue(Background)) is a no-op so
	// sibling callers sharing the epoch quit channel remain live.
	opValA, stopValA := live.OperationContext(context.WithValue(context.Background(), key{}, "a"))
	opValB, stopValB := live.OperationContext(context.WithValue(context.Background(), key{}, "b"))
	stopValA()
	if opValA.Err() != nil || opValB.Err() != nil || live.IsQuitting() {
		t.Fatalf("stop on nil-Done ctx affected siblings: a=%v b=%v quitting=%v",
			opValA.Err(), opValB.Err(), live.IsQuitting())
	}
	stopValB()

	// 10. Calling parent Err() directly cancels barrierContext without waiting
	// for AfterFunc, and preserves custom error values (including uncomparable structs).
	uncompParent := uncomparableTestCtx{
		Context: cancelParent,
		tags:    []string{"uncomparable"},
	}
	opUncomp, stopUncomp := live.OperationContext(uncompParent)
	defer stopUncomp()
	cancelLiveParent()
	if !errors.Is(opUncomp.Err(), context.Canceled) {
		t.Fatalf("uncomparable parent ctx did not propagate cancel: %v", opUncomp.Err())
	}
	// Equality comparison on pointer barrierContext must never panic.
	if opUncomp == opValA {
		t.Fatal("distinct barrierContext pointers unexpectedly equal")
	}

	// 11a. Re-entrant parent.Err() triggers BeginShutdown and returns nil; the
	// second select in barrierContext.Err() must still observe cancellation
	// synchronously without deadlocking.
	var leaf OutboundBarrier
	reentParent := &reentrantLockTestCtx{
		ch: make(chan struct{}),
		onErr: func() {
			leaf.BeginShutdown()
		},
	}
	opLeaf, stopLeaf := leaf.OperationContext(reentParent)
	defer stopLeaf()
	reentParent.armed.Store(true)
	if !errors.Is(opLeaf.Err(), context.Canceled) || !leaf.IsShuttingDown() {
		t.Fatalf("reentrant Err() failed: err=%v shutting=%v", opLeaf.Err(), leaf.IsShuttingDown())
	}

	// 11b. True AB-BA lock inversion check: opInv.Err() enters invParent.Err()
	// and blocks on extMu (proving leaf.mu is not held across parent.Err()),
	// while the main goroutine holds extMu and calls BeginQuit(). Once extMu is
	// released, barrierContext.Err()'s second select returns context.Canceled.
	var inv OutboundBarrier
	var extMu sync.Mutex
	inParentErr := make(chan struct{})
	var invQuittingSeen bool
	invParent := &reentrantLockTestCtx{
		ch: make(chan struct{}),
		onErr: func() {
			close(inParentErr)
			extMu.Lock()
			invQuittingSeen = inv.IsQuitting()
			extMu.Unlock()
		},
	}
	opInv, stopInv := inv.OperationContext(invParent)
	defer stopInv()
	invParent.armed.Store(true)
	extMu.Lock()
	errResult := make(chan error, 1)
	go func() {
		errResult <- opInv.Err()
	}()
	<-inParentErr
	inv.BeginQuit()
	if !inv.IsQuitting() {
		extMu.Unlock()
		t.Fatal("BeginQuit while holding extMu did not enter Quitting")
	}
	extMu.Unlock()
	if got := <-errResult; !errors.Is(got, context.Canceled) {
		t.Fatalf("opInv.Err() after concurrent BeginQuit = %v, want context.Canceled", got)
	}
	if !invQuittingSeen {
		t.Fatal("invParent.Err() did not observe Quitting after lock inversion release")
	}

	// 11c. AfterFunc callback contending on afMu while the main goroutine holds
	// afMu and invokes BeginQuit() and stop() must never deadlock.
	var af OutboundBarrier
	var afMu sync.Mutex
	enteredAF := make(chan struct{})
	afDone := make(chan struct{})
	var mainFinishedStop bool
	var afSawStop bool
	afParent, cancelAF := context.WithCancel(context.Background())
	defer cancelAF()
	opAF, stopAF := af.OperationContext(afParent)
	stopUserAF := context.AfterFunc(opAF, func() {
		close(enteredAF)
		afMu.Lock()
		afSawStop = mainFinishedStop
		afMu.Unlock()
		close(afDone)
	})
	defer stopUserAF()
	afMu.Lock()
	af.BeginQuit()
	<-enteredAF
	stopAF()
	mainFinishedStop = true
	afMu.Unlock()
	<-afDone
	if !afSawStop {
		t.Fatal("AfterFunc bypassed afMu lock exclusion")
	}

	// 12. linkParentContext short-circuits when entry.ch is already closed and
	// handles parent canceling before AfterFunc runs.
	var short OutboundBarrier
	preClosed := short.registerCloserLocked()
	preClosed.closeWith(nil)
	shortCtx, shortStop := short.linkParentContext(context.Background(), preClosed)
	if !errors.Is(shortCtx.Err(), context.Canceled) {
		t.Fatalf("pre-closed linkParentContext err = %v, want context.Canceled", shortCtx.Err())
	}
	shortStop()

	preDoneCtx, cancelPreDone := context.WithCancel(context.Background())
	cancelPreDone()
	liveEntry := short.registerCloserLocked()
	doneCtx, doneStop := short.linkParentContext(preDoneCtx, liveEntry)
	if !errors.Is(doneCtx.Err(), context.Canceled) {
		t.Fatalf("pre-canceled parent linkParentContext err = %v, want context.Canceled", doneCtx.Err())
	}
	doneStop()

	// 13. Non-root nil-Done parent in Quitting preserves values and is already closed.
	var qNilDone OutboundBarrier
	qNilDone.BeginQuit()
	qVal, qStop := qNilDone.OperationContext(context.WithValue(context.Background(), key{}, "qval"))
	if qVal.Value(key{}) != "qval" || !errors.Is(qVal.Err(), context.Canceled) {
		t.Fatalf("quitting nil-Done ctx = (val=%v err=%v)", qVal.Value(key{}), qVal.Err())
	}
	qStop()

	// 14. Plain root in Quitting returns closedQuitCtx directly.
	qRoot, qRootStop := qNilDone.OperationContext(context.Background())
	if qRoot != closedQuitCtx || !errors.Is(qRoot.Err(), context.Canceled) {
		t.Fatalf("quitting plain root ctx = (%v, %v)", qRoot, qRoot.Err())
	}
	qRootStop()
}

type uncomparableTestCtx struct {
	context.Context
	tags []string
}

type reentrantLockTestCtx struct {
	ch    chan struct{}
	armed atomic.Bool
	once  sync.Once
	onErr func()
}

func (c *reentrantLockTestCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *reentrantLockTestCtx) Done() <-chan struct{}       { return c.ch }
func (c *reentrantLockTestCtx) Value(any) any               { return nil }
func (c *reentrantLockTestCtx) Err() error {
	if c.armed.Load() && c.onErr != nil {
		c.once.Do(c.onErr)
	}
	select {
	case <-c.ch:
		return context.Canceled
	default:
		return nil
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

	// Verify Abort() and Reset() invoked inside a DrainOnShutdown callback halt remaining items.
	for name, interrupt := range map[string]func(*OutboundBarrier){
		"Abort": func(ob *OutboundBarrier) { ob.Abort() },
		"Reset": func(ob *OutboundBarrier) { ob.Reset() },
	} {
		var ob OutboundBarrier
		var seen []string
		ob.Begin(context.Background(), nil, func(error) {
			seen = append(seen, "first")
			interrupt(&ob)
		})
		ob.Begin(context.Background(), nil, func(error) {
			seen = append(seen, "second")
		})
		ob.DrainOnShutdown(nil)
		if !slices.Equal(seen, []string{"first"}) {
			t.Fatalf("DrainOnShutdown %s inside callback ran = %v, want [first]", name, seen)
		}
	}

	// Verify concurrent Abort()/Reset() never blocks on a blocked stop callback
	// and stops subsequent callbacks even when stop returns false.
	for name, interrupt := range map[string]func(*OutboundBarrier){
		"Abort": func(ob *OutboundBarrier) { ob.Abort() },
		"Reset": func(ob *OutboundBarrier) { ob.Reset() },
	} {
		var ob OutboundBarrier
		var seen []string
		ob.Begin(context.Background(), nil, func(error) { seen = append(seen, "first") })
		ob.Begin(context.Background(), nil, func(error) { seen = append(seen, "second") })
		enteredStop := make(chan struct{})
		releaseStop := make(chan struct{})
		interrupted := make(chan struct{})
		go func() {
			<-enteredStop
			interrupt(&ob)
			close(interrupted)
			close(releaseStop)
		}()
		stopCalls := 0
		ob.DrainOnShutdown(func() bool {
			stopCalls++
			if stopCalls == 2 {
				close(enteredStop)
				<-releaseStop
			}
			return false
		})
		<-interrupted
		if !slices.Equal(seen, []string{"first"}) {
			t.Fatalf("DrainOnShutdown %s during blocked stop ran = %v, want [first]", name, seen)
		}
	}

	// Verify Abort() triggered directly inside stop() halts even when stop returns false.
	var b3 OutboundBarrier
	var seen3 []string
	b3.Begin(context.Background(), nil, func(error) { seen3 = append(seen3, "first") })
	b3.Begin(context.Background(), nil, func(error) { seen3 = append(seen3, "second") })
	stopCalls3 := 0
	b3.DrainOnShutdown(func() bool {
		stopCalls3++
		if stopCalls3 == 2 {
			b3.Abort()
		}
		return false
	})
	if !slices.Equal(seen3, []string{"first"}) {
		t.Fatalf("DrainOnShutdown Abort inside stop ran = %v, want [first]", seen3)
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

	// MarkDead sets dead phase, cancels derived contexts, clears pending, and
	// suppresses deliver and DrainOnShutdown without invoking callbacks.
	var m OutboundBarrier
	var mRan atomic.Bool
	hGen0, ok0 := m.Begin(context.Background(), nil, func(error) { mRan.Store(true) })
	if hGen0 == nil || !ok0 {
		t.Fatalf("gen0 Begin = (%v, %v), want (handle, true)", hGen0, ok0)
	}
	mCtx, stopM := m.OperationContext(context.Background())
	defer stopM()
	m.MarkDead()
	if mCtx.Err() == nil || !m.IsShuttingDown() || m.PendingCount() != 0 || mRan.Load() {
		t.Fatalf("after MarkDead: ctxErr=%v shutting=%v pending=%d ran=%v",
			mCtx.Err(), m.IsShuttingDown(), m.PendingCount(), mRan.Load())
	}
	hGen0.deliver()
	m.DrainOnShutdown(nil)
	if mRan.Load() || m.PendingCount() != 0 {
		t.Fatalf("MarkDead allowed late deliver or DrainOnShutdown: ran=%v pending=%d", mRan.Load(), m.PendingCount())
	}

	// Reset increments gen, cancels previous quitCtx, clears stale pending, and reopens barrier.
	m.Reset()
	if m.IsQuitting() || m.IsShuttingDown() || m.PendingCount() != 0 {
		t.Fatalf("after Reset: quitting=%v shutting=%v pending=%d", m.IsQuitting(), m.IsShuttingDown(), m.PendingCount())
	}
	// Real gen-0 handle must neither settle nor deliver nor affect gen-1 pending count.
	hGen0.Settle(nil, func(func()) { mRan.Store(true) })
	hGen0.deliver()
	if mRan.Load() || m.PendingCount() != 0 {
		t.Fatalf("stale gen0 handle leaked into gen1: ran=%v pending=%d", mRan.Load(), m.PendingCount())
	}

	var gen1Err error
	hGen1, ok1 := m.Begin(context.Background(), nil, func(err error) { gen1Err = err })
	if hGen1 == nil || !ok1 || m.PendingCount() != 1 {
		t.Fatalf("gen1 Begin = (%v, %v, pending=%d)", hGen1, ok1, m.PendingCount())
	}
	// Reset clears pending gen1 handles silently and isolates gen1 from gen2.
	m.Reset()
	hGen1.Settle(nil, func(func()) { mRan.Store(true) })
	hGen1.deliver()
	if m.PendingCount() != 0 || gen1Err != nil || mRan.Load() || callbackRan.Load() {
		t.Fatalf("second Reset leaked callback or pending: pending=%d", m.PendingCount())
	}
	hGen2, ok2 := m.Begin(context.Background(), nil, func(error) {})
	if hGen2 == nil || !ok2 || m.PendingCount() != 1 {
		t.Fatalf("gen2 Begin = (%v, %v, pending=%d)", hGen2, ok2, m.PendingCount())
	}
	// Stale gen0/gen1 handles must not disturb gen2's pending entry.
	hGen0.Settle(nil, func(func()) { mRan.Store(true) })
	hGen1.deliver()
	if m.PendingCount() != 1 || mRan.Load() {
		t.Fatalf("stale handle disturbed gen2: pending=%d ran=%v", m.PendingCount(), mRan.Load())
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
	var postMu sync.Mutex
	var posted []func()
	post := func(fn func()) {
		postMu.Lock()
		posted = append(posted, fn)
		postMu.Unlock()
	}

	// Fire-and-forget RunOperation runs op in Open phase.
	type rKey struct{}
	var fired atomic.Int32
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

	// Non-root nil-Done context preserves values and executes in Open phase;
	// non-root cancelable context links through linkParentContext; already-canceled
	// non-root context settles ErrCanceled without running op.
	valDone := make(chan struct{})
	b.RunOperation(context.WithValue(context.Background(), rKey{}, "rv"), post, nil, func(opCtx context.Context) error {
		if opCtx.Value(rKey{}) != "rv" || opCtx.Err() != nil {
			t.Errorf("RunOperation WithValue ctx = (val=%v err=%v)", opCtx.Value(rKey{}), opCtx.Err())
		}
		close(valDone)
		return nil
	})
	<-valDone

	parentRun, cancelParentRun := context.WithCancel(context.WithValue(context.Background(), rKey{}, "rc"))
	linkDone := make(chan struct{})
	b.RunOperation(parentRun, post, nil, func(opCtx context.Context) error {
		if opCtx.Value(rKey{}) != "rc" || opCtx.Err() != nil {
			t.Errorf("RunOperation cancelable ctx = (val=%v err=%v)", opCtx.Value(rKey{}), opCtx.Err())
		}
		close(linkDone)
		return nil
	})
	<-linkDone
	cancelParentRun()

	var preRunErr error
	b.RunOperation(parentRun, post, func(err error) { preRunErr = err }, func(context.Context) error {
		t.Fatal("op ran with canceled non-root ctx")
		return nil
	})
	postMu.Lock()
	pq := posted
	posted = nil
	postMu.Unlock()
	for _, fn := range pq {
		fn()
	}
	if !errors.Is(preRunErr, ErrCanceled) {
		t.Fatalf("RunOperation pre-canceled non-root err = %v, want ErrCanceled", preRunErr)
	}

	// Group A: started in Open phase so op is guaranteed to enter before BeginQuit.
	const nOpen = 8
	const nRace = 32
	var delivered [nOpen + nRace]atomic.Int32
	var enteredWG, opWG sync.WaitGroup
	enteredWG.Add(nOpen)
	opWG.Add(nOpen)
	for i := range nOpen {
		b.RunOperation(context.Background(), post, func(error) {
			delivered[i].Add(1)
		}, func(opCtx context.Context) error {
			defer opWG.Done()
			enteredWG.Done()
			select {
			case <-opCtx.Done():
				return ErrCanceled
			case <-time.After(time.Second):
				return nil
			}
		})
	}
	enteredWG.Wait()

	// Group B: launched concurrently with BeginQuit; all calls finish before DrainOnShutdown.
	var raceWG sync.WaitGroup
	for i := range nRace {
		idx := nOpen + i
		raceWG.Go(func() {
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
		})
	}
	b.BeginQuit()
	raceWG.Wait()
	opWG.Wait()
	b.DrainOnShutdown(nil)

	postMu.Lock()
	queue := posted
	posted = nil
	postMu.Unlock()
	for _, fn := range queue {
		fn()
	}
	for i := range nOpen + nRace {
		if c := delivered[i].Load(); c != 1 {
			t.Fatalf("op %d delivered %d times, want 1", i, c)
		}
	}
	if b.PendingCount() != 0 {
		t.Fatalf("PendingCount after concurrent drain = %d, want 0", b.PendingCount())
	}
}
