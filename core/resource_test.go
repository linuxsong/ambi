package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type ownedRes struct {
	id         int
	closeCount atomic.Int32
}

func (o *ownedRes) Close() error {
	if o != nil {
		o.closeCount.Add(1)
	}
	return nil
}

type ownedValStruct struct {
	id int
}

type resHostComp[K comparable, T any] struct {
	res      *Resource[T]
	onInit   func(ic *InitContext) *Resource[T]
	onMount  func(cx *Cx, r *Resource[T])
	onBuild  func(cx *Cx, r *Resource[T])
	onUnmnt  func()
	readInBd bool
}

func (c *resHostComp[K, T]) OnMount(cx *Cx) {
	if c.onMount != nil {
		c.onMount(cx, c.res)
	}
}

func (c *resHostComp[K, T]) OnUnmount() {
	if c.onUnmnt != nil {
		c.onUnmnt()
	}
}

func (c *resHostComp[K, T]) Build(cx *Cx) Element {
	if c.readInBd && c.res != nil {
		_ = c.res.Get(cx)
	}
	if c.onBuild != nil {
		c.onBuild(cx, c.res)
	}
	return Div().Style(NewStyle().Width(20).Height(20).Build())
}

func mountResHost[K comparable, T any](
	onInit func(ic *InitContext) *Resource[T],
	onMount func(cx *Cx, r *Resource[T]),
	onBuild func(cx *Cx, r *Resource[T]),
	onUnmnt func(),
	readInBuild bool,
) (Element, **Resource[T]) {
	var out *Resource[T]
	el := Mount(func(ic *InitContext) *resHostComp[K, T] {
		r := onInit(ic)
		out = r
		return &resHostComp[K, T]{
			res:      r,
			onInit:   onInit,
			onMount:  onMount,
			onBuild:  onBuild,
			onUnmnt:  onUnmnt,
			readInBd: readInBuild,
		}
	})
	return el, &out
}

func drainUntilIdle(t *testing.T, hc *headlessCore) {
	t.Helper()
	waitUntil(t, 3*time.Second, func() bool {
		hc.app.drainExternalPosts()
		hc.app.drainPost()
		return hc.win.async.pending.Load() == 0 && !hc.app.hasPendingExternalPostOrDraining()
	}, "resource async pending == 0")
	hc.Frame()
}

func TestResourceFivePhaseStateMachineAndProgressNormalization(t *testing.T) {
	// ResourcePhase.String() full switch coverage.
	wantStrings := map[ResourcePhase]string{
		ResourceIdle:      "Idle",
		ResourceLoading:   "Loading",
		ResourceReloading: "Reloading",
		ResourceReady:     "Ready",
		ResourceError:     "Error",
		ResourcePhase(99): "Unknown",
	}
	for ph, want := range wantStrings {
		if got := ph.String(); got != want {
			t.Fatalf("ResourcePhase(%d).String() = %q, want %q", ph, got, want)
		}
	}

	// Zero ResourceContext behaves like context.Background() and ignores ReportProgress.
	var zeroRC ResourceContext
	zeroRC.ReportProgress(0.5, "ignored")
	if dl, ok := zeroRC.Deadline(); !dl.IsZero() || ok {
		t.Fatalf("zero ResourceContext.Deadline() = (%v, %v), want (zero, false)", dl, ok)
	}
	if zeroRC.Done() != nil || zeroRC.Err() != nil || zeroRC.Value("k") != nil {
		t.Fatalf("zero ResourceContext context methods must return nil")
	}
	// Non-zero ResourceContext delegates all four context.Context methods.
	type ctxKey struct{}
	baseCtx, cancelBase := context.WithDeadline(context.WithValue(context.Background(), ctxKey{}, "v"), time.Now().Add(time.Minute))
	rcDeleg := ResourceContext{Context: baseCtx}
	if dl, ok := rcDeleg.Deadline(); !ok || dl.IsZero() {
		t.Fatalf("delegated ResourceContext.Deadline() = (%v, %v)", dl, ok)
	}
	if rcDeleg.Value(ctxKey{}) != "v" || rcDeleg.Done() == nil || rcDeleg.Err() != nil {
		t.Fatalf("delegated ResourceContext Value/Done/Err mismatch")
	}
	cancelBase()
	if !errors.Is(rcDeleg.Err(), context.Canceled) {
		t.Fatalf("delegated ResourceContext.Err() = %v, want context.Canceled", rcDeleg.Err())
	}

	// Direct normalizeProgress edge cases: NaN, -Inf, negative, -0.0, in-range, >1, +Inf.
	if got := normalizeProgress(float32(math.NaN())); got != -1 {
		t.Fatalf("normalizeProgress(NaN) = %v, want -1", got)
	}
	if got := normalizeProgress(float32(math.Inf(-1))); got != -1 {
		t.Fatalf("normalizeProgress(-Inf) = %v, want -1", got)
	}
	if got := normalizeProgress(-0.25); got != -1 {
		t.Fatalf("normalizeProgress(-0.25) = %v, want -1", got)
	}
	negZero := float32(math.Copysign(0, -1))
	if got := normalizeProgress(negZero); got != 0 || math.Signbit(float64(got)) {
		t.Fatalf("normalizeProgress(-0.0) = %v (signbit=%v), want +0.0", got, math.Signbit(float64(got)))
	}
	if got := normalizeProgress(0.5); got != 0.5 {
		t.Fatalf("normalizeProgress(0.5) = %v, want 0.5", got)
	}
	if got := normalizeProgress(2.5); got != 1 {
		t.Fatalf("normalizeProgress(2.5) = %v, want 1", got)
	}
	if got := normalizeProgress(float32(math.Inf(1))); got != 1 {
		t.Fatalf("normalizeProgress(+Inf) = %v, want 1", got)
	}

	keySt := NewState(0)
	enabled := NewState(false)
	gate := make(chan struct{})
	var fetchCalls atomic.Int32
	var failNext atomic.Bool
	var progressStep atomic.Int32
	progressSent := make(chan struct{}, 1)
	var disposed []int

	el, resPtr := mountResHost[int, *ownedRes](
		func(ic *InitContext) *Resource[*ownedRes] {
			return NewResource(
				ic,
				func(rc ReadContext) (int, bool) {
					if !enabled.Get(rc) {
						return 0, false
					}
					return keySt.Get(rc), true
				},
				func(ctx ResourceContext, key int) (*ownedRes, error) {
					call := fetchCalls.Add(1)
					if progressStep.Load() == 1 {
						ctx.ReportProgress(float32(math.NaN()), "indet")
						ctx.ReportProgress(1.8, "clamped")
						ctx.ReportProgress(0.75, "three-quarters")
						select {
						case progressSent <- struct{}{}:
						default:
						}
					}
					select {
					case <-gate:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
					if failNext.Load() {
						return nil, errors.New("fetch-failed")
					}
					return &ownedRes{id: int(call)*100 + key}, nil
				},
				WithDispose(func(v *ownedRes) {
					v.Close()
					disposed = append(disposed, v.id)
				}),
			)
		},
		nil, nil, nil, true,
	)

	hc := newAsyncTestHeadless(t, el, nil)
	res := *resPtr
	if snap := res.Peek(); snap.Phase != ResourceIdle || snap.HasData {
		t.Fatalf("initial snap = %+v, want Idle without data", snap)
	}
	// Cancel and Refetch in Idle with !hasKey are no-ops.
	res.Cancel()
	res.Refetch()
	if snap := res.Peek(); snap.Phase != ResourceIdle {
		t.Fatalf("Idle Cancel/Refetch snap = %+v, want Idle", snap)
	}

	// Idle -> Loading (with coalesced progress).
	progressStep.Store(1)
	keySt.Set(1)
	enabled.Set(true)
	hc.app.drainPost()
	if snap := res.Peek(); snap.Phase != ResourceLoading || snap.Progress != -1 || snap.HasData {
		t.Fatalf("after enable snap = %+v, want Loading progress=-1", snap)
	}
	<-progressSent
	waitUntil(t, 2*time.Second, func() bool {
		hc.app.drainExternalPosts()
		return res.Peek().Progress == 0.75 && res.Peek().Message == "three-quarters"
	}, "coalesced progress update")

	// Cancel from Loading -> Idle, preserving lastKey so Refetch retries.
	progressStep.Store(0)
	res.Cancel()
	if snap := res.Peek(); snap.Phase != ResourceIdle || snap.HasData {
		t.Fatalf("after Cancel(Loading) snap = %+v, want Idle", snap)
	}
	res.Refetch()
	if snap := res.Peek(); snap.Phase != ResourceLoading {
		t.Fatalf("after Refetch(canceled Loading) snap = %+v, want Loading", snap)
	}

	// Loading -> Ready.
	close(gate)
	drainUntilIdle(t, hc)
	first := res.Peek()
	if first.Phase != ResourceReady || !first.HasData || first.Data == nil || first.Err != nil {
		t.Fatalf("after fetch snap = %+v, want Ready", first)
	}
	// Cancel in Ready is a strict no-op (version must not advance).
	vBefore := res.src.version
	res.Cancel()
	if res.src.version != vBefore {
		t.Fatal("Cancel in Ready must be a no-op")
	}

	// Ready -> Reloading (preserves previous Data) -> Cancel back to Ready (preserves Data).
	gate = make(chan struct{})
	res.Refetch()
	reloading := res.Peek()
	if reloading.Phase != ResourceReloading || !reloading.HasData || reloading.Data != first.Data || reloading.Progress != -1 {
		t.Fatalf("Reloading snap = %+v, want Reloading with preserved Data", reloading)
	}
	res.Cancel()
	backReady := res.Peek()
	if backReady.Phase != ResourceReady || !backReady.HasData || backReady.Data != first.Data {
		t.Fatalf("after Cancel(Reloading) snap = %+v, want Ready with preserved Data", backReady)
	}

	// Ready -> Reloading -> Error (preserves previous Data); Cancel in Error is a no-op.
	failNext.Store(true)
	res.Refetch()
	close(gate)
	drainUntilIdle(t, hc)
	errSnap := res.Peek()
	if errSnap.Phase != ResourceError || !errSnap.HasData || errSnap.Data != first.Data || errSnap.Err == nil {
		t.Fatalf("Error snap = %+v, want Error preserving Data", errSnap)
	}
	vErr := res.src.version
	res.Cancel()
	if res.src.version != vErr {
		t.Fatal("Cancel in Error must be a no-op")
	}

	// Error -> Reloading -> Ready (replaces & disposes old Data).
	failNext.Store(false)
	keySt.Set(2)
	drainUntilIdle(t, hc)
	second := res.Peek()
	if second.Phase != ResourceReady || !second.HasData || second.Data == first.Data {
		t.Fatalf("second Ready snap = %+v, want fresh data", second)
	}
	if first.Data.closeCount.Load() != 1 {
		t.Fatalf("first.Data closeCount = %d, want 1", first.Data.closeCount.Load())
	}

	// source -> false transitions to Idle and disposes second.Data.
	enabled.Set(false)
	hc.app.drainPost()
	if snap := res.Peek(); snap.Phase != ResourceIdle || snap.HasData {
		t.Fatalf("after source->false snap = %+v, want Idle", snap)
	}
	if second.Data.closeCount.Load() != 1 {
		t.Fatalf("second.Data closeCount = %d, want 1", second.Data.closeCount.Load())
	}
}

func assertUnsafePointerOwnershipPanic(t *testing.T, pv any, ctx string) {
	t.Helper()
	if !isUncatchablePanic(pv) {
		t.Fatalf("%s: panic = %T (%v), want uncatchable resourceOwnershipError", ctx, pv, pv)
	}
	err, ok := pv.(error)
	if !ok || err.Error() != errUnsafePointerDisposeMsg {
		t.Fatalf("%s: panic error = %v, want %q", ctx, pv, errUnsafePointerDisposeMsg)
	}
}

func TestResourceD4469UniqueOwnershipAndZeroFalsePositives(t *testing.T) {
	// 1. WithDispose[unsafe.Pointer] rejected at construction time (§0.0 #1) as uncatchable ownership error.
	assertUnsafePointerOwnershipPanic(t, callRecover(func() {
		_ = WithDispose[unsafe.Pointer](func(unsafe.Pointer) {})
	}), "WithDispose[unsafe.Pointer]")

	// 2. Same live non-zero pointer via Mutate, active applyFetchSuccess, UI stale-success (canceled/replaced),
	//    and closed-but-not-yet-unmounted Mutate all panic with uncatchable resourceOwnershipError WITHOUT calling disposer.
	t.Run("pointer_fail_fast_all_paths", func(t *testing.T) {
		var shared *ownedRes
		var mode atomic.Int32
		staleEntered := make(chan struct{})
		staleGate := make(chan struct{})
		activeGate := make(chan struct{})
		fetchDone := make(chan struct{}, 4)

		keySt := NewState(1)
		var res *Resource[*ownedRes]
		var hc *headlessCore
		el, resPtr := mountResHost[int, *ownedRes](
			func(ic *InitContext) *Resource[*ownedRes] {
				return NewResource(
					ic,
					func(rc ReadContext) (int, bool) { return keySt.Get(rc), true },
					func(ctx ResourceContext, key int) (*ownedRes, error) {
						defer func() {
							select {
							case fetchDone <- struct{}{}:
							default:
							}
						}()
						switch mode.Load() {
						case 0:
							return &ownedRes{id: 1}, nil
						case 1:
							// Active Reloading returning same live pointer.
							<-activeGate
							return shared, nil
						case 2:
							// Stale canceled run returning same live pointer late on UI thread.
							close(staleEntered)
							<-staleGate
							return shared, nil
						default:
							return &ownedRes{id: key + 100}, nil
						}
					},
					WithDispose(func(v *ownedRes) { _ = v.Close() }),
				)
			},
			nil, nil,
			func() {
				// During hc.Close() step ② (window closed, resource already disposed by slot.commitUnmount
				// because resources run before OnUnmount), check another sibling below for closed-unmounted.
			},
			true,
		)
		hc = newAsyncTestHeadless(t, el, nil)
		res = *resPtr
		drainUntilIdle(t, hc)
		shared = res.Peek().Data
		if shared == nil {
			t.Fatal("expected initial ownedRes")
		}

		// 2a. Mutate(sameLivePtr) panics uncatchable resourceOwnershipError, never calls disposer.
		pvMut := callRecover(func() { res.Mutate(shared) })
		if !isUncatchablePanic(pvMut) {
			t.Fatalf("Mutate(sameLivePtr) panic = %T (%v), want uncatchable resourceOwnershipError", pvMut, pvMut)
		}
		if err, ok := pvMut.(error); !ok || !strings.Contains(err.Error(), "MutateInPlace") {
			t.Fatalf("resourceOwnershipError.Error() = %v, want hint mentioning MutateInPlace", pvMut)
		}
		if shared.closeCount.Load() != 0 {
			t.Fatalf("disposer called on Mutate ownership violation: closeCount=%d", shared.closeCount.Load())
		}

		// 2b. Active applyFetchSuccess(sameLivePtr) clears activeRun, settles Ready preserving Data, panics uncatchable without disposing.
		mode.Store(1)
		res.Refetch()
		if res.Peek().Phase != ResourceReloading {
			t.Fatalf("expected ResourceReloading, got %v", res.Peek().Phase)
		}
		close(activeGate)
		waitUntil(t, 2*time.Second, func() bool {
			return hc.app.hasPendingExternalPostOrDraining()
		}, "active same-ptr fetch enqueued")
		pvFetch := callRecover(func() { hc.app.drainExternalPosts() })
		if !isUncatchablePanic(pvFetch) {
			t.Fatalf("applyFetchSuccess(sameLivePtr) panic = %T (%v), want uncatchable resourceOwnershipError", pvFetch, pvFetch)
		}
		snapAfter := res.Peek()
		if snapAfter.Phase != ResourceReady || !snapAfter.HasData || snapAfter.Data != shared || res.activeRun != nil || hc.win.async.pending.Load() != 0 {
			t.Fatalf("post-violation invariant broken: snap=%+v activeRun=%v pending=%d", snapAfter, res.activeRun, hc.win.async.pending.Load())
		}
		if shared.closeCount.Load() != 0 {
			t.Fatalf("disposer called on applyFetchSuccess violation: closeCount=%d", shared.closeCount.Load())
		}

		// 2c. UI stale-success (canceled/replaced run returning sameLivePtr late):
		//     panics uncatchable resourceOwnershipError, never calls disposer, and NEVER touches new activeRun (§0.0 #1).
		mode.Store(2)
		res.Refetch() // run A (enters case 2, then gets canceled & replaced)
		<-staleEntered
		res.Cancel() // run A is canceled (stale)
		// Start a real active run B that stays active.
		activeGate2 := make(chan struct{})
		res.driver = &resourceKeyDriver[int, *ownedRes]{
			res:     res,
			source:  func(rc ReadContext) (int, bool) { return keySt.Get(rc), true },
			fetcher: func(ctx ResourceContext, key int) (*ownedRes, error) { <-activeGate2; return &ownedRes{id: 999}, nil },
			cmp:     classifyCmpKind[int](),
			hasKey:  true,
			lastKey: 1,
		}
		res.Refetch()
		runB := res.activeRun
		if runB == nil {
			t.Fatal("expected active runB")
		}
		// Release stale run A returning shared; drain its UI delivery.
		close(staleGate)
		waitUntil(t, 2*time.Second, func() bool {
			return hc.app.hasPendingExternalPostOrDraining()
		}, "stale same-ptr fetch enqueued")
		pvStale := callRecover(func() { hc.app.drainExternalPosts() })
		if !isUncatchablePanic(pvStale) {
			t.Fatalf("stale applyFetchSuccess(sameLivePtr) panic = %T (%v), want uncatchable resourceOwnershipError", pvStale, pvStale)
		}
		if res.activeRun != runB {
			t.Fatal("stale ownership check must NOT clobber new activeRun")
		}
		if shared.closeCount.Load() != 0 {
			t.Fatalf("disposer called on stale violation: closeCount=%d", shared.closeCount.Load())
		}
		// Let run B finish cleanly -> replaces shared and disposes shared exactly once.
		close(activeGate2)
		drainUntilIdle(t, hc)
		if shared.closeCount.Load() != 1 {
			t.Fatalf("original shared closeCount = %d after replacement, want 1", shared.closeCount.Load())
		}
	})

	// 2d. Closed-but-not-yet-unmounted window Mutate checks D4469 BEFORE disposing incoming value (§0.0 #1).
	t.Run("closed_unmounted_mutate_checks_d4469_first", func(t *testing.T) {
		var targetRes *Resource[*ownedRes]
		var samePtrPanic any
		fresh := &ownedRes{id: 77}

		elA, resAPtr := mountResHost[int, *ownedRes](
			func(ic *InitContext) *Resource[*ownedRes] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (*ownedRes, error) { return &ownedRes{id: 10}, nil },
					WithDispose(func(v *ownedRes) { _ = v.Close() }),
				)
			},
			nil, nil, nil, true,
		)
		// Child B unmounts BEFORE A (post-order LIFO): during B.OnUnmount, win.closed==true while A is NOT yet unmounted!
		elB := Mount(func(*InitContext) *orderUnmountComp {
			return &orderUnmountComp{onUnmount: func() {
				cur := targetRes.snap.Data
				samePtrPanic = callRecover(func() { targetRes.Mutate(cur) })
				targetRes.Mutate(fresh)
			}}
		})
		hc := newAsyncTestHeadless(t, Column(elA, elB), nil)
		targetRes = *resAPtr
		drainUntilIdle(t, hc)
		orig := targetRes.Peek().Data
		hc.Close()
		if !isUncatchablePanic(samePtrPanic) {
			t.Fatalf("closed-unmounted Mutate(samePtr) panic = %T (%v), want uncatchable resourceOwnershipError", samePtrPanic, samePtrPanic)
		}
		if fresh.closeCount.Load() != 1 {
			t.Fatalf("closed-unmounted Mutate(fresh) closeCount = %d, want 1", fresh.closeCount.Load())
		}
		if orig.closeCount.Load() != 1 {
			t.Fatalf("original data closeCount = %d after unmount, want 1", orig.closeCount.Load())
		}
	})

	// 3. Interface wrapping same live non-zero pointer triggers Fail-Fast; typed-nil interface & zero-sized pointers do NOT false-positive.
	t.Run("interface_typed_nil_zerobase_and_no_disposer", func(t *testing.T) {
		// 3a. io.Closer interface wrapping same live pointer -> Fail-Fast.
		shared := &ownedRes{id: 5}
		elIface, resIfacePtr := mountResHost[int, io.Closer](
			func(ic *InitContext) *Resource[io.Closer] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (io.Closer, error) { return &ownedRes{}, nil },
					WithDispose(func(v io.Closer) {
						if v != nil {
							_ = v.Close()
						}
					}),
				)
			},
			nil, nil, nil, false,
		)
		_ = newAsyncTestHeadless(t, elIface, nil)
		resIface := *resIfacePtr
		resIface.Mutate(shared)
		if pv := callRecover(func() { resIface.Mutate(shared) }); !isUncatchablePanic(pv) {
			t.Fatalf("interface same live pointer panic = %T (%v), want uncatchable", pv, pv)
		}
		if shared.closeCount.Load() != 0 {
			t.Fatal("disposer must not run on interface ownership violation")
		}
		// Typed-nil replacing typed-nil must NOT false-positive.
		var typedNil *ownedRes
		resIface.Mutate(typedNil) // replaces shared (disposing shared once)
		if shared.closeCount.Load() != 1 {
			t.Fatalf("shared closeCount = %d, want 1", shared.closeCount.Load())
		}
		resIface.Mutate(typedNil) // typed-nil -> typed-nil: no false positive!

		// 3b. Zero-sized allocations (*struct{} and *[0]int) must NOT false-positive (runtime.zerobase).
		var zeroDispCount int
		elZ1, resZ1Ptr := mountResHost[int, *struct{}](
			func(ic *InitContext) *Resource[*struct{}] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (*struct{}, error) { return new(struct{}), nil },
					WithDispose(func(*struct{}) { zeroDispCount++ }),
				)
			},
			nil, nil, nil, false,
		)
		_ = newAsyncTestHeadless(t, elZ1, nil)
		resZ1 := *resZ1Ptr
		resZ1.Mutate(new(struct{}))
		resZ1.Mutate(new(struct{}))
		if zeroDispCount != 1 {
			t.Fatalf("*struct{} zero-sized dispose count = %d, want 1", zeroDispCount)
		}

		var zeroArrDisp int
		elZ2, resZ2Ptr := mountResHost[int, *[0]int](
			func(ic *InitContext) *Resource[*[0]int] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (*[0]int, error) { return new([0]int), nil },
					WithDispose(func(*[0]int) { zeroArrDisp++ }),
				)
			},
			nil, nil, nil, false,
		)
		_ = newAsyncTestHeadless(t, elZ2, nil)
		resZ2 := *resZ2Ptr
		resZ2.Mutate(new([0]int))
		resZ2.Mutate(new([0]int))
		if zeroArrDisp != 1 {
			t.Fatalf("*[0]int zero-sized dispose count = %d, want 1", zeroArrDisp)
		}

		// 3c. Resource without WithDispose allows repeating shared pointer freely.
		elNoDisp, resNoDispPtr := mountResHost[int, *ownedRes](
			func(ic *InitContext) *Resource[*ownedRes] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (*ownedRes, error) { return shared, nil },
				)
			},
			nil, nil, nil, false,
		)
		_ = newAsyncTestHeadless(t, elNoDisp, nil)
		resNoDisp := *resNoDispPtr
		resNoDisp.Mutate(shared)
		resNoDisp.Mutate(shared)

		// 3d. Value struct skips pointer reflection (trackLivePtr == false) and disposes unconditionally.
		var valDisp []int
		elVal, resValPtr := mountResHost[int, ownedValStruct](
			func(ic *InitContext) *Resource[ownedValStruct] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (ownedValStruct, error) { return ownedValStruct{id: 1}, nil },
					WithDispose(func(v ownedValStruct) { valDisp = append(valDisp, v.id) }),
				)
			},
			nil, nil, nil, false,
		)
		hcVal := newAsyncTestHeadless(t, elVal, nil)
		resVal := *resValPtr
		if resVal.trackLivePtr {
			t.Fatal("value struct must have trackLivePtr == false")
		}
		resVal.Mutate(ownedValStruct{id: 1})
		resVal.Mutate(ownedValStruct{id: 2})
		hcVal.Close()
		if !slices.Equal(valDisp, []int{1, 2}) {
			t.Fatalf("valDisp = %v, want [1 2]", valDisp)
		}
	})

	// 3e. Dynamic unsafe.Pointer inside Resource[any] + WithDispose[any] is rejected across
	//     Mutate (active & disposed), active fetch (Loading & Reloading), stale fetch, onDrop, and 6c background.
	t.Run("dynamic_any_unsafe_pointer_rejected_all_paths", func(t *testing.T) {
		var x int
		rawPtr := unsafe.Pointer(&x)
		var disposeCalls atomic.Int32
		var mode atomic.Int32
		gate := make(chan struct{})
		staleEntered := make(chan struct{})
		staleGate := make(chan struct{})
		activeGate2 := make(chan struct{})

		el, resPtr := mountResHost[int, any](
			func(ic *InitContext) *Resource[any] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (any, error) {
						switch mode.Load() {
						case 0:
							<-gate
							return rawPtr, nil
						case 1:
							return &ownedRes{id: 10}, nil
						case 2:
							<-gate
							return rawPtr, nil
						case 3:
							close(staleEntered)
							<-staleGate
							return rawPtr, nil
						default:
							<-activeGate2
							return &ownedRes{id: 20}, nil
						}
					},
					WithDispose(func(v any) {
						disposeCalls.Add(1)
						if o, ok := v.(*ownedRes); ok {
							_ = o.Close()
						}
					}),
				)
			},
			nil, nil, nil, true,
		)
		hc := newAsyncTestHeadless(t, el, nil)
		res := *resPtr

		// Active Loading fetch returning unsafe.Pointer -> settles Idle, activeRun == nil, uncatchable panic, 0 dispose calls.
		close(gate)
		waitUntil(t, 2*time.Second, func() bool {
			return hc.app.hasPendingExternalPostOrDraining()
		}, "loading unsafe.Pointer fetch queued")
		assertUnsafePointerOwnershipPanic(t, callRecover(hc.app.drainExternalPosts), "Loading unsafe.Pointer")
		if snap := res.Peek(); snap.Phase != ResourceIdle || snap.HasData || res.activeRun != nil {
			t.Fatalf("after Loading unsafe.Pointer: snap=%+v activeRun=%v", snap, res.activeRun)
		}
		if disposeCalls.Load() != 0 {
			t.Fatalf("disposeCalls = %d, want 0", disposeCalls.Load())
		}

		// Active Mutate(unsafe.Pointer) -> uncatchable panic without calling disposer.
		assertUnsafePointerOwnershipPanic(t, callRecover(func() { res.Mutate(rawPtr) }), "Mutate(unsafe.Pointer)")
		if disposeCalls.Load() != 0 {
			t.Fatalf("disposeCalls after Mutate = %d, want 0", disposeCalls.Load())
		}

		// Populate valid owned data, then Reloading fetch returns unsafe.Pointer -> settles Ready preserving data.
		mode.Store(1)
		res.Refetch()
		drainUntilIdle(t, hc)
		orig := res.Peek().Data.(*ownedRes)

		mode.Store(2)
		gate = make(chan struct{})
		res.Refetch()
		close(gate)
		waitUntil(t, 2*time.Second, func() bool {
			return hc.app.hasPendingExternalPostOrDraining()
		}, "reloading unsafe.Pointer fetch queued")
		assertUnsafePointerOwnershipPanic(t, callRecover(hc.app.drainExternalPosts), "Reloading unsafe.Pointer")
		if snap := res.Peek(); snap.Phase != ResourceReady || !snap.HasData || snap.Data != orig || res.activeRun != nil {
			t.Fatalf("after Reloading unsafe.Pointer: snap=%+v activeRun=%v", snap, res.activeRun)
		}
		if disposeCalls.Load() != 0 {
			t.Fatalf("disposeCalls after Reloading violation = %d, want 0", disposeCalls.Load())
		}

		// Stale fetch returning unsafe.Pointer -> uncatchable panic without clobbering new activeRun or calling disposer.
		mode.Store(3)
		res.Refetch()
		<-staleEntered
		mode.Store(4)
		res.Refetch()
		runB := res.activeRun
		close(staleGate)
		waitUntil(t, 2*time.Second, func() bool {
			return hc.app.hasPendingExternalPostOrDraining()
		}, "stale unsafe.Pointer fetch queued")
		assertUnsafePointerOwnershipPanic(t, callRecover(hc.app.drainExternalPosts), "stale unsafe.Pointer")
		if res.activeRun != runB || disposeCalls.Load() != 0 {
			t.Fatalf("stale unsafe.Pointer corrupted state: sameRun=%v disposeCalls=%d", res.activeRun == runB, disposeCalls.Load())
		}
		close(activeGate2)
		drainUntilIdle(t, hc) // replaces orig -> disposeCalls becomes 1

		// Disposed Resource[any] Mutate(unsafe.Pointer) -> uncatchable panic without invoking disposer.
		hc.Close() // disposes id=20 -> disposeCalls becomes 2
		callsBeforeDisposedMut := disposeCalls.Load()
		assertUnsafePointerOwnershipPanic(t, callRecover(func() { res.Mutate(rawPtr) }), "disposed Mutate(unsafe.Pointer)")
		if disposeCalls.Load() != callsBeforeDisposedMut {
			t.Fatalf("disposer called on disposed Mutate(unsafe.Pointer)")
		}

		// onDrop (window closes after fetch queues) with preceding ordinary onDrop panic ->
		// uncatchable unsafe.Pointer ownership error MUST win via mergePanic!
		appBg := NewApp()
		defer appBg.closeApp()
		var bgErrs []error
		appBg.OnError(func(err error) { bgErrs = append(bgErrs, err) })
		hcSib := newAsyncTestHeadless(t, Div(), appBg)

		var dropDispCalls atomic.Int32
		dropGate := make(chan struct{})
		elDrop, _ := mountResHost[int, any](
			func(ic *InitContext) *Resource[any] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (any, error) { <-dropGate; return rawPtr, nil },
					WithDispose(func(any) { dropDispCalls.Add(1) }),
				)
			},
			nil, nil, nil, true,
		)
		hcDrop := newHeadlessCore(corebridge.HeadlessConfig{App: appBg, Root: elDrop})
		ordinaryDropCount := 0
		appBg.postExternalForWindow(hcDrop.win, func() {}, func() {
			ordinaryDropCount++
			panic("ordinary-drop-first")
		})
		close(dropGate)
		waitUntil(t, 2*time.Second, func() bool {
			appBg.postMu.Lock()
			n := len(appBg.extPosts.queue)
			appBg.postMu.Unlock()
			return n >= 2
		}, "ordinary + unsafe.Pointer onDrop queued")
		assertUnsafePointerOwnershipPanic(t, callRecover(hcDrop.Close), "onDrop ordinary + unsafe.Pointer")
		if ordinaryDropCount != 1 || dropDispCalls.Load() != 0 || hcDrop.win.async.pending.Load() != 0 {
			t.Fatalf("onDrop unsafe.Pointer: ordinaryCount=%d dispCalls=%d pending=%d", ordinaryDropCount, dropDispCalls.Load(), hcDrop.win.async.pending.Load())
		}

		bgGate := make(chan struct{})
		elBg, _ := mountResHost[int, any](
			func(ic *InitContext) *Resource[any] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (any, error) { <-bgGate; return rawPtr, nil },
					WithDispose(func(any) { dropDispCalls.Add(1) }),
				)
			},
			nil, nil, nil, true,
		)
		hcBg := newHeadlessCore(corebridge.HeadlessConfig{App: appBg, Root: elBg})
		hcBg.Close()
		close(bgGate)
		waitUntil(t, 2*time.Second, func() bool {
			hcSib.app.drainExternalPosts()
			return hcBg.win.async.pending.Load() == 0 && len(bgErrs) == 1
		}, "6c background unsafe.Pointer diagnostic")
		if dropDispCalls.Load() != 0 || !strings.Contains(bgErrs[0].Error(), errUnsafePointerDisposeMsg) {
			t.Fatalf("6c background unsafe.Pointer: dispCalls=%d errs=%v", dropDispCalls.Load(), bgErrs)
		}
	})

	// 4. 1,000 concurrent key changes / Refetch / Cancel / close under -race: exact 1-to-1 closeCount == 1 per created object.
	t.Run("stress_1000_exact_1to1_release", func(t *testing.T) {
		var mu sync.Mutex
		var created []*ownedRes
		keySt := NewState(0)
		var resPtr **Resource[*ownedRes]
		var el Element
		el, resPtr = mountResHost[int, *ownedRes](
			func(ic *InitContext) *Resource[*ownedRes] {
				return NewResource(
					ic,
					func(rc ReadContext) (int, bool) { return keySt.Get(rc), true },
					func(ctx ResourceContext, key int) (*ownedRes, error) {
						obj := &ownedRes{id: key}
						mu.Lock()
						created = append(created, obj)
						mu.Unlock()
						if key%5 == 0 {
							ctx.ReportProgress(0.5, "half")
						}
						return obj, nil
					},
					WithDispose(func(v *ownedRes) { _ = v.Close() }),
				)
			},
			nil, nil, nil, true,
		)
		hc := newAsyncTestHeadless(t, el, nil)
		res := *resPtr
		for i := 1; i <= 1000; i++ {
			switch i % 4 {
			case 0:
				res.Refetch()
			case 1:
				keySt.Set(i)
				hc.app.drainPost()
			case 2:
				res.Cancel()
			case 3:
				obj := &ownedRes{id: -i}
				mu.Lock()
				created = append(created, obj)
				mu.Unlock()
				res.Mutate(obj)
			}
			if i%25 == 0 {
				hc.app.drainExternalPosts()
			}
		}
		hc.Close()
		waitUntil(t, 5*time.Second, func() bool {
			return hc.win.async.pending.Load() == 0
		}, "1000 stress pending == 0")

		mu.Lock()
		defer mu.Unlock()
		if len(created) == 0 {
			t.Fatal("expected created objects")
		}
		for _, obj := range created {
			if c := obj.closeCount.Load(); c != 1 {
				t.Fatalf("object id=%d closeCount = %d, want 1", obj.id, c)
			}
		}
	})
}

func TestResourceInitBindingDisposingAndSlotEdgeCases(t *testing.T) {
	// 1. NewResource(ic) binds ownerApp immediately: Build write/Peek guards active before OnMount;
	//    OnMount preset Mutate(v1)+Mutate(v2) triggers phaseDisposing on v1's WithDispose and respects presetBeforeActivate.
	t.Run("init_binds_ownerApp_and_onmount_preset", func(t *testing.T) {
		var buildChecked, disposeChecked bool
		var fetchCount atomic.Int32
		st := NewState(1)
		v1 := &ownedRes{id: 1}
		v2 := &ownedRes{id: 2}
		var mountCx *Cx

		var resPtr **Resource[*ownedRes]
		var el Element
		el, resPtr = mountResHost[int, *ownedRes](
			func(ic *InitContext) *Resource[*ownedRes] {
				return NewResource(
					ic,
					func(rc ReadContext) (int, bool) { return st.Get(rc), true },
					func(ResourceContext, int) (*ownedRes, error) {
						fetchCount.Add(1)
						return &ownedRes{id: 99}, nil
					},
					WithDispose(func(v *ownedRes) {
						_ = v.Close()
						if v == v1 {
							disposeChecked = true
							assertLifecycleOpPhase(t, "Resource.Peek", phaseDisposing.String(), func() {
								_ = (*resPtr).Peek()
							})
							assertLifecycleOpPhase(t, "Resource.Get", phaseDisposing.String(), func() {
								_ = (*resPtr).Get(mountCx)
							})
							assertLifecycleOpPhase(t, "State.Get", phaseDisposing.String(), func() {
								_ = st.Get(mountCx)
							})
						}
					}),
				)
			},
			func(cx *Cx, r *Resource[*ownedRes]) {
				mountCx = cx
				r.Mutate(v1)
				r.Mutate(v2)
			},
			func(cx *Cx, r *Resource[*ownedRes]) {
				if IsVerifyReadOnly(cx) || buildChecked {
					return
				}
				buildChecked = true
				assertLifecycleOpPhase(t, "Resource.Peek", phaseBuild.String(), func() { _ = r.Peek() })
				assertLifecycleOpPhase(t, "Resource.Mutate", phaseBuild.String(), func() { r.Mutate(&ownedRes{}) })
				assertLifecycleOpPhase(t, "Resource.MutateInPlace", phaseBuild.String(), func() { r.MutateInPlace(func(**ownedRes) {}) })
				assertLifecycleOpPhase(t, "Resource.Refetch", phaseBuild.String(), func() { r.Refetch() })
				assertLifecycleOpPhase(t, "Resource.Cancel", phaseBuild.String(), func() { r.Cancel() })
			},
			nil, false,
		)
		hc := newAsyncTestHeadless(t, el, nil)
		res := *resPtr
		if !buildChecked || !disposeChecked {
			t.Fatalf("checks missed: build=%v dispose=%v", buildChecked, disposeChecked)
		}
		if fetchCount.Load() != 0 {
			t.Fatalf("presetBeforeActivate must suppress initial fetch, got %d", fetchCount.Load())
		}
		if snap := res.Peek(); snap.Phase != ResourceReady || snap.Data != v2 {
			t.Fatalf("after OnMount preset snap = %+v, want Ready v2", snap)
		}
		if v1.closeCount.Load() != 1 || v2.closeCount.Load() != 0 {
			t.Fatalf("closeCounts v1=%d v2=%d, want 1/0", v1.closeCount.Load(), v2.closeCount.Load())
		}
		// Subsequent key change triggers Reloading and replaces v2.
		st.Set(2)
		drainUntilIdle(t, hc)
		if fetchCount.Load() != 1 || v2.closeCount.Load() != 1 {
			t.Fatalf("after key change fetch=%d v2.close=%d, want 1/1", fetchCount.Load(), v2.closeCount.Load())
		}
	})

	// 2. Discarded slot releases preset value; dead slot NewResource(cx) & activate(cx) both short-circuit;
	//    unmounted live slot delays activation until commitMount; activate is idempotent; windowless cx logs error.
	t.Run("dead_slot_unmounted_delay_idempotent_activate_and_no_window", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })

		hc := newAsyncTestHeadless(t, Div(), app)
		var winCx *Cx
		hc.win.Run(func(cx *Cx) { winCx = cx })

		// 2a. Dead slot short-circuit at NewResource(cx) and activate(cx).
		deadSlot := &componentSlot{unmounted: true}
		var fetchDead atomic.Int32
		rDead := NewResource(
			winCx.withScope(deadSlot),
			func(ReadContext) (int, bool) { return 1, true },
			func(ResourceContext, int) (int, error) { fetchDead.Add(1); return 1, nil },
		)
		if !rDead.discarded || rDead.activated || fetchDead.Load() != 0 {
			t.Fatalf("dead slot NewResource did not short-circuit: discarded=%v activated=%v fetches=%d", rDead.discarded, rDead.activated, fetchDead.Load())
		}
		// Second guard at activate entry.
		rDead.activate(winCx)
		if rDead.activated || fetchDead.Load() != 0 {
			t.Fatal("activate on discarded resource must short-circuit")
		}

		// 2b. Unmounted live slot delays activation until commitMount, and repeated activate is idempotent (§0.0 #12).
		liveUnmounted := &componentSlot{}
		var fetchDelayed atomic.Int32
		rDelay := NewResource(
			winCx.withScope(liveUnmounted),
			func(ReadContext) (int, bool) { return 1, true },
			func(ResourceContext, int) (int, error) { fetchDelayed.Add(1); return 42, nil },
		)
		if rDelay.activated || fetchDelayed.Load() != 0 {
			t.Fatal("NewResource on unmounted live slot must delay activation")
		}
		// Preset before discard on another unmounted slot verifies discard() disposes preset value.
		discardSlot := &componentSlot{}
		preset := &ownedRes{id: 33}
		rDisc := NewResource(
			winCx.withScope(discardSlot),
			func(ReadContext) (int, bool) { return 1, true },
			func(ResourceContext, int) (*ownedRes, error) { return &ownedRes{}, nil },
			WithDispose(func(v *ownedRes) { _ = v.Close() }),
		)
		rDisc.Mutate(preset)
		discardSlot.discard()
		if preset.closeCount.Load() != 1 {
			t.Fatalf("discard() did not dispose preset value: closeCount=%d", preset.closeCount.Load())
		}

		// Mount liveUnmounted slot -> activates rDelay once; second activate is idempotent.
		liveUnmounted.commitMount(winCx)
		rDelay.activate(winCx)
		drainUntilIdle(t, hc)
		if fetchDelayed.Load() != 1 || rDelay.Peek().Data != 42 {
			t.Fatalf("delayed activation fetch=%d data=%d, want 1/42", fetchDelayed.Load(), rDelay.Peek().Data)
		}
		liveUnmounted.commitUnmount()

		// 2c. Windowless Cx records errNoWindowForResource.
		noWinSlot := &componentSlot{mounted: true}
		_ = NewResource(
			newCx(app).withScope(noWinSlot),
			func(ReadContext) (int, bool) { return 1, true },
			func(ResourceContext, int) (int, error) { return 1, nil },
		)
		if len(appErrs) != 1 || !errors.Is(appErrs[0], errNoWindowForResource) {
			t.Fatalf("windowless NewResource errors = %v, want errNoWindowForResource", appErrs)
		}
	})

	// 3. M1.6a-R2-DE-1 (Option A): under phaseVerifyReadOnly, *Cx registrations (Effect/NewResource)
	//    panic lifecyclePhaseError("VerifyReadOnly"), while *InitContext registrations remain purely
	//    lazy with zero side effects (including unrecorded verifyOnly pipeline mounts).
	t.Run("verify_read_only_cx_blocked_init_lazy_symmetry", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		hc := newAsyncTestHeadless(t, Div(), app)
		var winCx *Cx
		hc.win.Run(func(cx *Cx) { winCx = cx })

		var directFetchCount atomic.Int32
		var directRes *Resource[int]
		app.withPhase(phaseVerifyReadOnly, func() {
			assertLifecycleOpPhase(t, "Effect", phaseVerifyReadOnly.String(), func() {
				Effect(winCx, func(*Cx) func() { return nil })
			})
			assertLifecycleOpPhase(t, "NewResource", phaseVerifyReadOnly.String(), func() {
				_ = NewResource(
					winCx,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (int, error) { return 1, nil },
				)
			})

			ic := &InitContext{app: app}
			_ = Effect(ic, func(*Cx) func() {
				t.Error("lazy InitContext Effect under VerifyReadOnly must not run")
				return nil
			})
			directRes = NewResource(
				ic,
				func(ReadContext) (int, bool) { return 1, true },
				func(ResourceContext, int) (int, error) {
					directFetchCount.Add(1)
					return 1, nil
				},
			)
			if len(ic.effects) != 1 || len(ic.resources) != 1 {
				t.Fatalf("InitContext did not record lazy registrations: effects=%d resources=%d", len(ic.effects), len(ic.resources))
			}
			if directRes.app != app || directRes.activated {
				t.Fatalf("directRes bound/activated mismatch: appOK=%v activated=%v", directRes.app == app, directRes.activated)
			}
		})
		if directFetchCount.Load() != 0 || len(app.pendingEffects) != 0 {
			t.Fatalf("direct InitContext under VerifyReadOnly caused side effects: fetches=%d pendingEffects=%d", directFetchCount.Load(), len(app.pendingEffects))
		}

		// Unrecorded verifyOnly pipeline mounting a component with both Effect(ic) and NewResource(ic).
		verifyApp := NewApp()
		defer verifyApp.closeApp()
		vTree := newVerifyTreeStore(verifyApp)
		vPipe := newVerifyFramePipeline(vTree, nil)
		var vEffRuns atomic.Int32
		var vFetchRuns atomic.Int32
		var vRes *Resource[int]
		elVerify := Mount(func(ic *InitContext) *resHostComp[int, int] {
			Effect(ic, func(*Cx) func() {
				vEffRuns.Add(1)
				return nil
			})
			r := NewResource(
				ic,
				func(ReadContext) (int, bool) { return 1, true },
				func(ResourceContext, int) (int, error) {
					vFetchRuns.Add(1)
					return 7, nil
				},
			)
			vRes = r
			return &resHostComp[int, int]{res: r, readInBd: true}
		})
		verifyApp.withPhase(phaseVerifyReadOnly, func() {
			vPipe.runSyncFrame(elVerify, 200, 100, 1)
			if verifyApp.phase != phaseVerifyReadOnly {
				t.Fatalf("verifyOnly mutated app.phase to %v", verifyApp.phase)
			}
		})
		if vRes == nil || vRes.activated || vEffRuns.Load() != 0 || vFetchRuns.Load() != 0 || len(verifyApp.pendingEffects) != 0 {
			t.Fatalf("verifyOnly mount leaked side effects: res=%v activated=%v eff=%d fetch=%d pendingEffects=%d",
				vRes, vRes != nil && vRes.activated, vEffRuns.Load(), vFetchRuns.Load(), len(verifyApp.pendingEffects))
		}
		if snap := vRes.Peek(); snap.Phase != ResourceIdle || snap.HasData {
			t.Fatalf("verifyOnly resource snap = %+v, want ResourceIdle without data", snap)
		}
	})
}

func TestResourceMutateInPlaceAndEvalSourceExceptionSafety(t *testing.T) {
	// 1. MutateInPlace during Reloading: fn panics after editing field -> settles Ready, clears activeRun & guard,
	//    blocks hc.Close / closeApp / reentrant Resource methods via phaseMutatingInPlace (§0.0 #3).
	t.Run("mutate_in_place_panic_and_exclusive_phase", func(t *testing.T) {
		gate := make(chan struct{})
		el, resPtr := mountResHost[int, ownedValStruct](
			func(ic *InitContext) *Resource[ownedValStruct] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ctx ResourceContext, key int) (ownedValStruct, error) {
						<-gate
						return ownedValStruct{id: 10}, nil
					},
				)
			},
			nil, nil, nil, true,
		)
		hc := newAsyncTestHeadless(t, el, nil)
		res := *resPtr

		// !HasData MutateInPlace is a safe no-op; nil fn panics.
		calledEmpty := false
		res.MutateInPlace(func(*ownedValStruct) { calledEmpty = true })
		if calledEmpty {
			t.Fatal("MutateInPlace with !HasData must be a no-op")
		}
		if pv := callRecover(func() { res.MutateInPlace(nil) }); pv == nil {
			t.Fatal("MutateInPlace(nil) must panic")
		}

		close(gate)
		drainUntilIdle(t, hc)

		// Enter Reloading then run MutateInPlace whose fn tests exclusive protection and then panics.
		gate = make(chan struct{})
		res.Refetch()
		if res.Peek().Phase != ResourceReloading {
			t.Fatalf("expected Reloading, got %v", res.Peek().Phase)
		}
		stExcl := NewState(0)
		trExcl := NewReadTracker()
		var liveHandle *Handle
		hc.win.Run(func(cx *Cx) {
			liveHandle = cx.Handle()
			trExcl.Track(cx, func(rc ReadContext) { _ = stExcl.Get(rc) })
		})
		vBefore := res.src.version
		pv := callRecover(func() {
			res.MutateInPlace(func(v *ownedValStruct) {
				// §0.0 #3 + P2-6: Close, closeApp, State.Set, ReadTracker.Reset, Window.Post, Handle.Update,
				// and reentrant Resource writes are blocked during MutateInPlace.
				assertLifecycleOpPhase(t, "Window.Close", phaseMutatingInPlace.String(), func() { hc.Close() })
				assertLifecycleOpPhase(t, "App.Close", phaseMutatingInPlace.String(), func() { hc.app.closeApp() })
				assertLifecycleOpPhase(t, "State.Set", phaseMutatingInPlace.String(), func() { stExcl.Set(1) })
				assertLifecycleOpPhase(t, "ReadTracker.Reset", phaseMutatingInPlace.String(), func() { trExcl.Reset() })
				assertLifecycleOpPhase(t, "Window.Post", phaseMutatingInPlace.String(), func() { _ = hc.win.Post(func(*Cx) {}) })
				assertLifecycleOpPhase(t, "Handle.Update", phaseMutatingInPlace.String(), func() { _ = liveHandle.Update(func(*Cx) {}) })
				assertLifecycleOpPhase(t, "Resource.Mutate", phaseMutatingInPlace.String(), func() { res.Mutate(ownedValStruct{}) })
				assertLifecycleOpPhase(t, "Resource.MutateInPlace", phaseMutatingInPlace.String(), func() { res.MutateInPlace(func(*ownedValStruct) {}) })
				assertLifecycleOpPhase(t, "Resource.Refetch", phaseMutatingInPlace.String(), func() { res.Refetch() })
				assertLifecycleOpPhase(t, "Resource.Cancel", phaseMutatingInPlace.String(), func() { res.Cancel() })
				v.id = 777
				panic("inplace-boom")
			})
		})
		if pv != "inplace-boom" {
			t.Fatalf("MutateInPlace panic = %v, want inplace-boom", pv)
		}
		snap := res.Peek()
		if snap.Phase != ResourceReady || !snap.HasData || snap.Data.id != 777 || res.activeRun != nil || res.mutatingInPlace || res.src.version <= vBefore {
			t.Fatalf("after MutateInPlace panic: snap=%+v activeRun=%v guard=%v ver=%d->%d", snap, res.activeRun, res.mutatingInPlace, vBefore, res.src.version)
		}
		// Subsequent MutateInPlace works normally.
		res.MutateInPlace(func(v *ownedValStruct) { v.id = 888 })
		if res.Peek().Data.id != 888 {
			t.Fatalf("subsequent MutateInPlace data = %+v, want 888", res.Peek().Data)
		}
		close(gate)
		drainUntilIdle(t, hc)
	})

	// 1b. MutateInPlace under WithDispose forbids replacing top-level pointer/interface identity or storing unsafe.Pointer.
	t.Run("mutate_in_place_top_level_owned_identity_guard", func(t *testing.T) {
		orig := &ownedRes{id: 1}
		other := &ownedRes{id: 2}
		elPtr, resPtr := mountResHost[int, *ownedRes](
			func(ic *InitContext) *Resource[*ownedRes] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (*ownedRes, error) { return &ownedRes{}, nil },
					WithDispose(func(v *ownedRes) { _ = v.Close() }),
				)
			},
			nil, nil, nil, false,
		)
		hcPtr := newAsyncTestHeadless(t, elPtr, nil)
		res := *resPtr
		res.Mutate(orig)

		// Valid in-place field edit succeeds without calling disposer.
		res.MutateInPlace(func(v **ownedRes) { (*v).id = 42 })
		if res.Peek().Data != orig || orig.id != 42 || orig.closeCount.Load() != 0 {
			t.Fatalf("in-place edit failed: data=%v id=%d close=%d", res.Peek().Data, orig.id, orig.closeCount.Load())
		}

		// Replacing top-level pointer restores orig and panics uncatchable resourceOwnershipError.
		pvReplace := callRecover(func() {
			res.MutateInPlace(func(v **ownedRes) { *v = other })
		})
		if !isUncatchablePanic(pvReplace) {
			t.Fatalf("MutateInPlace replace panic = %T (%v), want uncatchable", pvReplace, pvReplace)
		}
		if err, ok := pvReplace.(error); !ok || !strings.Contains(err.Error(), "Resource.MutateInPlace") {
			t.Fatalf("unexpected error text: %v", pvReplace)
		}
		if res.Peek().Data != orig || orig.closeCount.Load() != 0 || other.closeCount.Load() != 0 {
			t.Fatalf("orig not preserved after replace violation: data=%v origClose=%d otherClose=%d", res.Peek().Data, orig.closeCount.Load(), other.closeCount.Load())
		}

		// Clearing top-level pointer to nil restores orig and panics uncatchable resourceOwnershipError.
		pvNil := callRecover(func() {
			res.MutateInPlace(func(v **ownedRes) { *v = nil })
		})
		if !isUncatchablePanic(pvNil) || res.Peek().Data != orig {
			t.Fatalf("MutateInPlace nil violation: panic=%T (%v) data=%v", pvNil, pvNil, res.Peek().Data)
		}

		// Unmount disposes orig exactly once (no leak).
		hcPtr.Close()
		if orig.closeCount.Load() != 1 || other.closeCount.Load() != 0 {
			t.Fatalf("close counts: orig=%d other=%d, want 1/0", orig.closeCount.Load(), other.closeCount.Load())
		}

		// Resource[any] + WithDispose[any]: storing unsafe.Pointer or replacing pointer identity both fail fast and restore.
		origAny := &ownedRes{id: 10}
		otherAny := &ownedRes{id: 20}
		var x int
		elAny, resAnyPtr := mountResHost[int, any](
			func(ic *InitContext) *Resource[any] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (any, error) { return nil, nil },
					WithDispose(func(v any) {
						if o, ok := v.(*ownedRes); ok {
							_ = o.Close()
						}
					}),
				)
			},
			nil, nil, nil, false,
		)
		hcAny := newAsyncTestHeadless(t, elAny, nil)
		resAny := *resAnyPtr
		resAny.Mutate(origAny)

		assertUnsafePointerOwnershipPanic(t, callRecover(func() {
			resAny.MutateInPlace(func(v *any) { *v = unsafe.Pointer(&x) })
		}), "MutateInPlace(unsafe.Pointer)")
		if resAny.Peek().Data != origAny {
			t.Fatalf("origAny not restored after unsafe.Pointer violation")
		}
		if pv := callRecover(func() {
			resAny.MutateInPlace(func(v *any) { *v = otherAny })
		}); !isUncatchablePanic(pv) || resAny.Peek().Data != origAny {
			t.Fatalf("MutateInPlace(any replace) panic=%T (%v) data=%v", pv, pv, resAny.Peek().Data)
		}
		// Combined violation + ordinary panic on a live window restores origAny and lets uncatchable win.
		if pv := callRecover(func() {
			resAny.MutateInPlace(func(v *any) {
				*v = otherAny
				panic("ordinary-in-live-window")
			})
		}); !isUncatchablePanic(pv) || resAny.Peek().Data != origAny {
			t.Fatalf("MutateInPlace(live replace+panic) panic=%T (%v) data=%v", pv, pv, resAny.Peek().Data)
		}
		assertUnsafePointerOwnershipPanic(t, callRecover(func() {
			resAny.MutateInPlace(func(v *any) {
				*v = unsafe.Pointer(&x)
				panic("ordinary-after-unsafe")
			})
		}), "MutateInPlace(live unsafe+panic)")
		if resAny.Peek().Data != origAny {
			t.Fatalf("origAny not restored after combined unsafe+panic")
		}
		hcAny.Close()
		if origAny.closeCount.Load() != 1 || otherAny.closeCount.Load() != 0 {
			t.Fatalf("any close counts: orig=%d other=%d, want 1/0", origAny.closeCount.Load(), otherAny.closeCount.Load())
		}

		// P1-1a: MutateInPlace replacing top-level pointer OR storing unsafe.Pointer followed by
		// an ordinary panic in fn during OnMount MUST let uncatchable resourceOwnershipError win
		// via mergePanic, while newHeadlessCore rollback disposes the restored orig exactly once
		// without touching other.
		for _, modeName := range []string{"replace_ptr_then_ordinary_panic", "unsafe_ptr_then_ordinary_panic"} {
			origRB := &ownedRes{id: 55}
			otherRB := &ownedRes{id: 66}
			var y int
			elRB, _ := mountResHost[int, any](
				func(ic *InitContext) *Resource[any] {
					return NewResource(
						ic,
						func(ReadContext) (int, bool) { return 0, false },
						func(ResourceContext, int) (any, error) { return nil, nil },
						WithDispose(func(v any) {
							if o, ok := v.(*ownedRes); ok {
								_ = o.Close()
							}
						}),
					)
				},
				func(_ *Cx, r *Resource[any]) {
					r.Mutate(origRB)
					r.MutateInPlace(func(v *any) {
						if modeName == "unsafe_ptr_then_ordinary_panic" {
							*v = unsafe.Pointer(&y)
						} else {
							*v = otherRB
						}
						panic("ordinary-user-boom")
					})
				},
				nil, nil, false,
			)
			pvRB := callRecover(func() {
				_ = newHeadlessCore(corebridge.HeadlessConfig{Root: elRB})
			})
			if !isUncatchablePanic(pvRB) {
				t.Fatalf("%s: panic = %T (%v), want uncatchable resourceOwnershipError", modeName, pvRB, pvRB)
			}
			if modeName == "unsafe_ptr_then_ordinary_panic" {
				assertUnsafePointerOwnershipPanic(t, pvRB, modeName)
			} else if err, ok := pvRB.(error); !ok || !strings.Contains(err.Error(), "Resource.MutateInPlace") {
				t.Fatalf("%s: unexpected error = %v", modeName, pvRB)
			}
			if origRB.closeCount.Load() != 1 || otherRB.closeCount.Load() != 0 {
				t.Fatalf("%s: rollback close counts orig=%d other=%d, want 1/0", modeName, origRB.closeCount.Load(), otherRB.closeCount.Load())
			}
		}

		// P1-1b (D3612): Verify ErrorBoundary callInBoundary during Phase 1 Build actually catches
		// an ordinary panic (positive control) while letting uncatchable resourceOwnershipError
		// variants pierce ErrorBoundary untouched (fallbackRan == false).
		controlFallbackRan := false
		hcControl := newAsyncTestHeadless(t, ErrorBoundary(
			func(*Cx) Element {
				panic("ordinary-build-boom")
			},
			func(error, func()) Element {
				controlFallbackRan = true
				return Text("caught-ordinary")
			},
		), nil)
		if !controlFallbackRan || hcControl.isClosed() {
			t.Fatalf("ErrorBoundary control failed: fallbackRan=%v closed=%v", controlFallbackRan, hcControl.isClosed())
		}

		pierceCases := []struct {
			name       string
			unsafeCase bool
			body       func(*Cx) Element
		}{
			{
				name:       "build_with_dispose_unsafe_pointer",
				unsafeCase: true,
				body: func(*Cx) Element {
					_ = WithDispose[unsafe.Pointer](func(unsafe.Pointer) {})
					return Div()
				},
			},
			{
				name:       "init_new_resource_with_dispose_unsafe_pointer",
				unsafeCase: true,
				body: func(*Cx) Element {
					return Mount(func(ic *InitContext) *resHostComp[int, unsafe.Pointer] {
						r := NewResource(
							ic,
							func(ReadContext) (int, bool) { return 0, false },
							func(ResourceContext, int) (unsafe.Pointer, error) { return nil, nil },
							WithDispose[unsafe.Pointer](func(unsafe.Pointer) {}),
						)
						return &resHostComp[int, unsafe.Pointer]{res: r}
					})
				},
			},
			{
				name:       "build_mutate_in_place_ownership_error",
				unsafeCase: false,
				body: func(*Cx) Element {
					panic(resourceOwnershipError{op: "Resource.MutateInPlace"})
				},
			},
		}
		for _, tc := range pierceCases {
			fallbackRan := false
			pvEB := callRecover(func() {
				_ = newHeadlessCore(corebridge.HeadlessConfig{
					Root: ErrorBoundary(
						tc.body,
						func(error, func()) Element {
							fallbackRan = true
							return Text("must-not-catch")
						},
					),
				})
			})
			if fallbackRan {
				t.Fatalf("%s: ErrorBoundary callInBoundary swallowed uncatchable resourceOwnershipError", tc.name)
			}
			if !isUncatchablePanic(pvEB) {
				t.Fatalf("%s: panic = %T (%v), want uncatchable resourceOwnershipError", tc.name, pvEB, pvEB)
			}
			if tc.unsafeCase {
				assertUnsafePointerOwnershipPanic(t, pvEB, tc.name)
			} else if err, ok := pvEB.(error); !ok || !strings.Contains(err.Error(), "Resource.MutateInPlace") {
				t.Fatalf("%s: unexpected error = %v", tc.name, pvEB)
			}
		}
	})

	// 2. evalSource panic safety: commits deps read before panic, resets running & computedDepth, recovers on next State update;
	//    covers Computed/Selector Check->Clean truncation, Check->Dirty refresh, and markSubscriberCheckOnly -> markCheckIfClean.
	t.Run("eval_source_panic_recovery_and_selector_check_path", func(t *testing.T) {
		keySt := NewState(0)
		bucketSt := NewState(0)
		boom := NewState(false)
		// Computed emits Check (dirty=false) to resourceSourceSub: bucketSt 0->1 keeps bucketSt/10 == 0 (Check->Clean),
		// while 1->10 changes bucketSt/10 to 1 (Check->Dirty).
		bucketComp := NewComputed(func(rc ReadContext) int { return bucketSt.Get(rc) / 10 })
		sel := NewSelector(func(rc ReadContext) int { return keySt.Get(rc) })
		var sourceCalls int

		el, resPtr := mountResHost[int, int](
			func(ic *InitContext) *Resource[int] {
				return NewResource(
					ic,
					func(rc ReadContext) (int, bool) {
						sourceCalls++
						isTwo := sel.Is(rc, 2)
						b := bucketComp.Get(rc)
						if boom.Get(rc) {
							panic("source-boom")
						}
						if isTwo {
							return 20 + b, true
						}
						return 10 + b, true
					},
					func(_ ResourceContext, k int) (int, error) { return k * 10, nil },
				)
			},
			nil, nil, nil, true,
		)
		hc := newAsyncTestHeadless(t, el, nil)
		res := *resPtr
		drainUntilIdle(t, hc)
		if res.Peek().Data != 100 {
			t.Fatalf("initial data = %d, want 100", res.Peek().Data)
		}

		// Computed Check->Clean truncation hits resourceSourceSub.checkDepsChanged() returning false.
		callsBefore := sourceCalls
		bucketSt.Set(1) // 1/10 == 0 (unchanged)
		hc.app.drainPost()
		if sourceCalls != callsBefore {
			t.Fatalf("Computed Check->Clean did not truncate unchanged dep: calls %d -> %d", callsBefore, sourceCalls)
		}

		// Computed Check->Dirty refresh hits resourceSourceSub.checkDepsChanged() returning true.
		bucketSt.Set(10) // 10/10 == 1 (changed)
		drainUntilIdle(t, hc)
		if res.Peek().Data != 110 {
			t.Fatalf("after Check->Dirty data = %d, want 110", res.Peek().Data)
		}

		// Selector markSubsCheckOnly hits selector.go:218 pendingReaction -> resourceSourceSub.markCheckIfClean().
		res.sourceSub.state = computedClean
		sel.sel.markSubsCheckOnly(nil)
		if res.sourceSub.state != computedCheck {
			t.Fatalf("markSubsCheckOnly did not transition resourceSourceSub to computedCheck: state=%v", res.sourceSub.state)
		}
		res.sourceSub.state = computedClean

		// Trigger source panic: must restore computedDepth == 0, s.running == false, and keep read deps.
		boom.Set(true)
		if pv := callRecover(hc.app.drainPost); pv != "source-boom" {
			t.Fatalf("source panic = %v, want source-boom", pv)
		}
		if hc.app.computedDepth != 0 || res.sourceSub.running {
			t.Fatalf("after source panic: computedDepth=%d running=%v", hc.app.computedDepth, res.sourceSub.running)
		}

		// Clearing boom and switching keySt to 2 recovers automatically!
		hc.app.Batch(func() {
			boom.Set(false)
			keySt.Set(2)
		})
		drainUntilIdle(t, hc)
		if res.Peek().Data != 210 {
			t.Fatalf("recovered data = %d, want 210", res.Peek().Data)
		}

		// Verify Source[ResourceSnapshot[T]] adapter methods (isNilSource / readSource).
		if res.isNilSource() {
			t.Fatal("non-nil Resource must report isNilSource() == false")
		}
		var winCx *Cx
		hc.win.Run(func(cx *Cx) { winCx = cx })
		if got := res.readSource(winCx); got.Data != 210 {
			t.Fatalf("readSource = %+v, want Data=210", got)
		}

		// After unmount, resourceSourceSub.dispose() unsubscribes all deps so source never runs again.
		callsAtEnd := sourceCalls
		hc.Close()
		keySt.Set(3)
		if sourceCalls != callsAtEnd {
			t.Fatalf("disposed resourceSourceSub still fired: %d -> %d", callsAtEnd, sourceCalls)
		}
	})
}

func TestResourceBatchUnmountAndBackground6cDiagnostics(t *testing.T) {
	// 1. Outer single beginBatch during multi-slot unmount holds slot A's Resource.dispose() notification
	//    until slot B's Resource.dispose() and OnUnmount() complete.
	t.Run("outer_batch_holds_sibling_effect_during_unmount", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var order []string
		var resA *Resource[int]

		elA, resAPtr := mountResHost[int, int](
			func(ic *InitContext) *Resource[int] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (int, error) { return 11, nil },
					WithDispose(func(int) { order = append(order, "dispose-A") }),
				)
			},
			nil, nil,
			func() { order = append(order, "unmount-A") },
			true,
		)
		elB, _ := mountResHost[int, int](
			func(ic *InitContext) *Resource[int] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (int, error) { return 22, nil },
					WithDispose(func(int) { order = append(order, "dispose-B") }),
				)
			},
			nil, nil,
			func() { order = append(order, "unmount-B") },
			true,
		)

		show := NewState(true)
		hc1 := newAsyncTestHeadless(t, Func(func(cx *Cx) Element {
			if show.Get(cx) {
				return Column(elA, elB)
			}
			return Div()
		}), app)
		resA = *resAPtr
		drainUntilIdle(t, hc1)

		// Sibling window effect subscribes to resA and records when it runs.
		app.postHook = func() { app.drainPost() }
		_ = newAsyncTestHeadless(t, Mount(func(ic *InitContext) *mountHookComp {
			Effect(ic, func(cx *Cx) func() {
				snap := resA.Get(cx)
				if snap.Phase == ResourceIdle {
					order = append(order, "sibling-effect-idle")
				}
				return nil
			})
			return &mountHookComp{}
		}), app)

		// Unmount both slots inside a frame commitUnmount batch.
		order = nil
		show.Set(false)
		hc1.Frame()

		idxEff := slices.Index(order, "sibling-effect-idle")
		idxUnmA := slices.Index(order, "unmount-A")
		idxUnmB := slices.Index(order, "unmount-B")
		if idxEff < 0 || idxEff < idxUnmA || idxEff < idxUnmB {
			t.Fatalf("sibling effect flushed mid-unmount batch: order=%v", order)
		}
	})

	// 2. Fetcher panic delivers to App.OnError for active run, suppressed for stale run, pending == 0.
	t.Run("fetcher_panic_active_vs_stale", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var gotErrs []error
		app.OnError(func(err error) { gotErrs = append(gotErrs, err) })

		staleGate := make(chan struct{})
		keySt := NewState(1)
		el, resPtr := mountResHost[int, int](
			func(ic *InitContext) *Resource[int] {
				return NewResource(
					ic,
					func(rc ReadContext) (int, bool) { return keySt.Get(rc), true },
					func(ctx ResourceContext, key int) (int, error) {
						if key == 1 {
							<-staleGate
							panic("stale-fetch-boom")
						}
						panic("active-fetch-boom")
					},
				)
			},
			nil, nil, nil, true,
		)
		hc := newAsyncTestHeadless(t, el, app)
		keySt.Set(2)
		close(staleGate)
		drainUntilIdle(t, hc)
		snap := (*resPtr).Peek()
		if snap.Phase != ResourceError || snap.Err == nil || !strings.Contains(snap.Err.Error(), "active-fetch-boom") {
			t.Fatalf("snap = %+v, want ResourceError(active-fetch-boom)", snap)
		}
		if len(gotErrs) != 1 || !strings.Contains(gotErrs[0].Error(), "active-fetch-boom") {
			t.Fatalf("OnError = %v, want single active-fetch-boom", gotErrs)
		}
	})

	// 2b. applyFetchError wraps notifyChanged + reportWindowError in beginBatch so a synchronous
	//     Effect closing the window on ResourceError cannot drop the fromPanic diagnostic.
	//     When Build does not read the Resource (background Effect), it closes synchronously in endBatch;
	//     when Build reads the Resource (UI-dirty), the commit barrier defers the mounted Effect until Frame commit.
	t.Run("apply_fetch_error_panic_batched_against_sync_close", func(t *testing.T) {
		for _, readInBuild := range []bool{false, true} {
			sub := "background_effect_sync_close"
			if readInBuild {
				sub = "ui_dirty_mounted_effect_closes_after_commit"
			}
			t.Run(sub, func(t *testing.T) {
				app := NewApp()
				defer app.closeApp()
				var gotErrs []error
				app.OnError(func(err error) { gotErrs = append(gotErrs, err) })
				app.postHook = func() { app.drainPost() }

				var hc *headlessCore
				gate := make(chan struct{})
				var resPtr **Resource[int]
				var el Element
				el, resPtr = mountResHost[int, int](
					func(ic *InitContext) *Resource[int] {
						r := NewResource(
							ic,
							func(ReadContext) (int, bool) { return 1, true },
							func(ResourceContext, int) (int, error) {
								<-gate
								panic("batch-err-boom")
							},
						)
						Effect(ic, func(cx *Cx) func() {
							if r.Get(cx).Phase == ResourceError && hc != nil {
								hc.Close()
							}
							return nil
						})
						return r
					},
					nil, nil, nil, readInBuild,
				)
				hc = newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: el})
				close(gate)
				if !readInBuild {
					waitUntil(t, 2*time.Second, func() bool {
						app.drainExternalPosts()
						return hc.isClosed()
					}, "sync effect closed window on ResourceError")
				} else {
					waitUntil(t, 2*time.Second, func() bool {
						app.drainExternalPosts()
						return (*resPtr).Peek().Phase == ResourceError
					}, "resource settled to ResourceError")
					if hc.isClosed() {
						t.Fatal("mounted Effect must wait for commit barrier when Build also reads Resource")
					}
					hc.Frame()
					if !hc.isClosed() {
						t.Fatal("mounted Effect did not close window after Frame commit")
					}
				}
				if len(gotErrs) != 1 || !strings.Contains(gotErrs[0].Error(), "batch-err-boom") {
					t.Fatalf("OnError = %v, want single batch-err-boom", gotErrs)
				}
				foundWinErr := false
				for _, err := range hc.Errors() {
					if strings.Contains(err.Error(), "batch-err-boom") {
						foundWinErr = true
					}
				}
				if !foundWinErr {
					t.Fatalf("closed hc.Errors() missing batch-err-boom: %v", hc.Errors())
				}
			})
		}
	})

	// 3. Background 6c disposer panic diagnostics — all 4 branches (§5.1 #6) + concurrent -race stderrWriter.
	t.Run("background_6c_disposer_panic_4_branches", func(t *testing.T) {
		// Branch 1: Shared App with live sibling window -> posts to App.OnError, sibling stays alive.
		app1 := NewApp()
		defer app1.closeApp()
		var onErrs []error
		app1.OnError(func(err error) { onErrs = append(onErrs, err) })
		gate1 := make(chan struct{})
		el1, _ := mountResHost[int, *ownedRes](
			func(ic *InitContext) *Resource[*ownedRes] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (*ownedRes, error) { <-gate1; return &ownedRes{id: 1}, nil },
					WithDispose(func(v *ownedRes) { _ = v.Close(); panic("bg-6c-branch1") }),
				)
			},
			nil, nil, nil, true,
		)
		hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app1, Root: el1})
		hcSib := newAsyncTestHeadless(t, Div(), app1)
		hc1.Close() // closes hc1 so fetch1 delivery fails -> 6c background dispose!
		close(gate1)
		waitUntil(t, 2*time.Second, func() bool {
			hcSib.app.drainExternalPosts()
			return len(onErrs) == 1
		}, "branch1 OnError delivery")
		if !strings.Contains(onErrs[0].Error(), "bg-6c-branch1") || hcSib.isClosed() {
			t.Fatalf("branch1: onErrs=%v sibClosed=%v", onErrs, hcSib.isClosed())
		}

		// Branch 2: Queued while sibling live, then sibling closes (drainableWinCount 1->0) -> onDrop writes stderr for non-headless, silent for headless.
		app2 := NewApp()
		defer app2.closeApp()
		var buf2 bytes.Buffer
		app2.setStderrOut(&buf2)
		gate2 := make(chan struct{})
		el2, _ := mountResHost[int, *ownedRes](
			func(ic *InitContext) *Resource[*ownedRes] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(ResourceContext, int) (*ownedRes, error) { <-gate2; return &ownedRes{id: 2}, nil },
					WithDispose(func(v *ownedRes) { _ = v.Close(); panic("bg-6c-branch2") }),
				)
			},
			nil, nil, nil, true,
		)
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{App: app2, Root: el2})
		hc2.win.headless = false // non-headless falls back to stderr on drop
		hc2Sib := newHeadlessCore(corebridge.HeadlessConfig{App: app2, Root: Div()})
		hc2.Close()
		close(gate2)
		waitUntil(t, 2*time.Second, func() bool {
			return app2.hasPendingExternalPostOrDraining()
		}, "branch2 bgDiagnostic queued")
		hc2Sib.Close() // drainableWinCount 1->0 triggers onDrop fallback to stderr!
		if !strings.Contains(buf2.String(), "bg-6c-branch2") {
			t.Fatalf("branch2 stderr = %q, want bg-6c-branch2", buf2.String())
		}

		// Branch 3 & 4: drainableWinCount == 0 (non-headless concurrent -race writes stderr; headless stays silent).
		app3 := NewApp()
		defer app3.closeApp()
		var buf3 bytes.Buffer
		app3.setStderrOut(&buf3)
		const workers = 8
		gates := make([]chan struct{}, workers)
		hcs := make([]*headlessCore, workers)
		for i := range workers {
			g := make(chan struct{})
			gates[i] = g
			idx := i
			el, _ := mountResHost[int, *ownedRes](
				func(ic *InitContext) *Resource[*ownedRes] {
					return NewResource(
						ic,
						func(ReadContext) (int, bool) { return 1, true },
						func(ResourceContext, int) (*ownedRes, error) { <-g; return &ownedRes{id: idx}, nil },
						WithDispose(func(v *ownedRes) { _ = v.Close(); panic("bg-6c-race") }),
					)
				},
				nil, nil, nil, true,
			)
			h := newHeadlessCore(corebridge.HeadlessConfig{App: app3, Root: el})
			if idx%2 == 0 {
				h.win.headless = false // non-headless logs
			}
			hcs[i] = h
		}
		for _, h := range hcs {
			h.Close()
		}
		for _, g := range gates {
			close(g)
		}
		for _, h := range hcs {
			waitUntil(t, 2*time.Second, func() bool {
				return h.win.async.pending.Load() == 0
			}, "branch3/4 worker finished")
		}
		bgStderrMu.Lock()
		gotLogs := strings.Count(buf3.String(), "bg-6c-race")
		bgStderrMu.Unlock()
		if gotLogs != workers/2 {
			t.Fatalf("non-headless concurrent 6c logs = %d, want %d (headless must stay silent)", gotLogs, workers/2)
		}
	})

	// 4. Concurrent finishWorker/cancelAndClear vs ReportProgress -race stress.
	t.Run("progress_vs_finish_cancel_race", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div(), nil)
		for range 50 {
			run := &resourceRunBase{
				win: hc.win,
				onDrainProgress: func() {
					// Drain slot safely.
				},
			}
			var wg sync.WaitGroup
			for range 4 {
				wg.Go(func() {
					for j := range 20 {
						run.reportProgress(hc.app, float32(j)/20, "msg")
					}
				})
			}
			time.Sleep(time.Microsecond)
			run.finishWorker()
			run.cancelAndClear()
			wg.Wait()
			hc.app.drainExternalPosts()
		}

		// Window close while a ReportProgress item is queued invokes clearProgressSlot onDrop.
		hcDrop := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
		dropRun := &resourceRunBase{
			win:             hcDrop.win,
			onDrainProgress: func() {},
		}
		dropRun.reportProgress(hcDrop.app, 0.5, "queued")
		hcDrop.Close()
		dropRun.mu.Lock()
		stillQueued := dropRun.progressQueued || dropRun.hasProgress
		dropRun.mu.Unlock()
		if stillQueued {
			t.Fatal("clearProgressSlot onDrop did not clear queued progress slot on window close")
		}
	})
}

func TestResourceBuiltinHandlesAndContainerOwnershipDE3(t *testing.T) {
	// 1. Default disposal for FileHandle, []FileHandle, and DataPackage without explicit WithDispose.
	t.Run("default_disposal_and_opt_out", func(t *testing.T) {
		hSingle := &spyFileHandle{name: "single"}
		elSingle, resSinglePtr := mountResHost[int, FileHandle](
			func(ic *InitContext) *Resource[FileHandle] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (FileHandle, error) { return nil, nil },
				)
			},
			nil, nil, nil, false,
		)
		hcSingle := newAsyncTestHeadless(t, elSingle, nil)
		(*resSinglePtr).Mutate(hSingle)
		hcSingle.Close()
		if hSingle.closeCalls.Load() != 1 {
			t.Fatalf("default FileHandle dispose count = %d, want 1", hSingle.closeCalls.Load())
		}

		// []FileHandle default disposal + panic isolation on close.
		hSlice1 := &spyFileHandle{name: "s1"}
		hSlice2 := &spyFileHandle{name: "s2"}
		elSlice, resSlicePtr := mountResHost[int, []FileHandle](
			func(ic *InitContext) *Resource[[]FileHandle] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) ([]FileHandle, error) { return nil, nil },
				)
			},
			nil, nil, nil, false,
		)
		hcSlice := newAsyncTestHeadless(t, elSlice, nil)
		(*resSlicePtr).Mutate([]FileHandle{hSlice1, hSlice2})
		hcSlice.Close()
		if hSlice1.closeCalls.Load() != 1 || hSlice2.closeCalls.Load() != 1 {
			t.Fatalf("default []FileHandle dispose counts = (%d,%d), want 1/1", hSlice1.closeCalls.Load(), hSlice2.closeCalls.Load())
		}

		// DataPackage default disposal.
		hPkg := &spyFileHandle{name: "pkg"}
		elPkg, resPkgPtr := mountResHost[int, DataPackage](
			func(ic *InitContext) *Resource[DataPackage] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (DataPackage, error) { return DataPackage{}, nil },
				)
			},
			nil, nil, nil, false,
		)
		hcPkg := newAsyncTestHeadless(t, elPkg, nil)
		(*resPkgPtr).Mutate(FilesPackage(hPkg))
		hcPkg.Close()
		if hPkg.closeCalls.Load() != 1 {
			t.Fatalf("default DataPackage dispose count = %d, want 1", hPkg.closeCalls.Load())
		}

		// Explicit WithDispose[T](nil) opts out of disposal AND ownership checks for all 3 builtin types.
		optSingle := &spyFileHandle{name: "opt-single"}
		optSlice := &spyFileHandle{name: "opt-slice"}
		optPkg := &spyFileHandle{name: "opt-pkg"}
		elOptS, rOptS := mountResHost[int, FileHandle](
			func(ic *InitContext) *Resource[FileHandle] {
				return NewResource(ic, func(ReadContext) (int, bool) { return 0, false }, func(ResourceContext, int) (FileHandle, error) { return nil, nil }, WithDispose[FileHandle](nil))
			},
			nil, nil, nil, false,
		)
		elOptL, rOptL := mountResHost[int, []FileHandle](
			func(ic *InitContext) *Resource[[]FileHandle] {
				return NewResource(ic, func(ReadContext) (int, bool) { return 0, false }, func(ResourceContext, int) ([]FileHandle, error) { return nil, nil }, WithDispose[[]FileHandle](nil))
			},
			nil, nil, nil, false,
		)
		elOptP, rOptP := mountResHost[int, DataPackage](
			func(ic *InitContext) *Resource[DataPackage] {
				return NewResource(ic, func(ReadContext) (int, bool) { return 0, false }, func(ResourceContext, int) (DataPackage, error) { return DataPackage{}, nil }, WithDispose[DataPackage](nil))
			},
			nil, nil, nil, false,
		)
		hcOpt := newAsyncTestHeadless(t, Column(elOptS, elOptL, elOptP), nil)
		(*rOptS).Mutate(optSingle)
		(*rOptS).Mutate(optSingle) // allowed when opted out
		(*rOptL).Mutate([]FileHandle{optSlice})
		(*rOptL).Mutate([]FileHandle{optSlice}) // allowed when opted out
		(*rOptP).Mutate(FilesPackage(optPkg))
		(*rOptP).MutateInPlace(func(p *DataPackage) { p.Files[0] = nil }) // allowed when opted out
		hcOpt.Close()
		if optSingle.closeCalls.Load() != 0 || optSlice.closeCalls.Load() != 0 || optPkg.closeCalls.Load() != 0 {
			t.Fatalf("WithDispose(nil) closed handles: %d %d %d", optSingle.closeCalls.Load(), optSlice.closeCalls.Load(), optPkg.closeCalls.Load())
		}
	})

	// 2. Container MutateInPlace overwrite/append/delete/duplicate-alias/panic restoration.
	t.Run("TestResourceBuiltinContainerMutateInPlaceOverwriteAndRestore", func(t *testing.T) {
		h1 := &spyFileHandle{name: "h1"}
		h2 := &spyFileHandle{name: "h2"}
		h3 := &spyFileHandle{name: "h3"}
		elPkg, resPkgPtr := mountResHost[int, DataPackage](
			func(ic *InitContext) *Resource[DataPackage] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) (DataPackage, error) { return DataPackage{}, nil },
				)
			},
			nil, nil, nil, false,
		)
		hc := newAsyncTestHeadless(t, elPkg, nil)
		res := *resPkgPtr
		res.Mutate(DataPackage{Text: "init", hasText: true, Files: []FileHandle{h1, h2, nil}})

		// Valid non-handle mutation succeeds.
		res.MutateInPlace(func(p *DataPackage) {
			p.Text = "edited"
			p.Sensitive = true
		})
		if res.Peek().Data.Text != "edited" || !res.Peek().Data.Sensitive {
			t.Fatalf("valid DataPackage MutateInPlace failed: %+v", res.Peek().Data)
		}

		// In-place slot overwrite (p.Files[0] = h3) MUST fail-fast AND restore original slice!
		if pv := callRecover(func() {
			res.MutateInPlace(func(p *DataPackage) { p.Files[0] = h3 })
		}); !isUncatchablePanic(pv) {
			t.Fatalf("p.Files[0]=h3 panic = %T (%v), want uncatchable", pv, pv)
		}
		if cur := res.Peek().Data.Files; len(cur) != 3 || cur[0] != h1 || cur[1] != h2 || cur[2] != nil {
			t.Fatalf("p.Files not restored after overwrite: %+v", cur)
		}

		// append(p.Files[:0], h3) mutates backing array AND length -> intercepted & restored.
		if pv := callRecover(func() {
			res.MutateInPlace(func(p *DataPackage) { p.Files = append(p.Files[:0], h3) })
		}); !isUncatchablePanic(pv) {
			t.Fatalf("append overwrite panic = %T (%v), want uncatchable", pv, pv)
		}
		if cur := res.Peek().Data.Files; len(cur) != 3 || cur[0] != h1 || cur[1] != h2 {
			t.Fatalf("p.Files not restored after append: %+v", cur)
		}

		// Duplicate alias replacement [h1, h2, nil] -> [h1, h1, nil] intercepted.
		if pv := callRecover(func() {
			res.MutateInPlace(func(p *DataPackage) { p.Files[1] = h1 })
		}); !isUncatchablePanic(pv) {
			t.Fatalf("duplicate alias panic = %T (%v)", pv, pv)
		}

		// Nil slot replaced with handle intercepted.
		if pv := callRecover(func() {
			res.MutateInPlace(func(p *DataPackage) { p.Files[2] = h3 })
		}); !isUncatchablePanic(pv) {
			t.Fatalf("nil-to-handle panic = %T (%v)", pv, pv)
		}

		// Tampering + ordinary panic lets uncatchable resourceOwnershipError win and restores h1/h2.
		if pv := callRecover(func() {
			res.MutateInPlace(func(p *DataPackage) {
				p.Files[0] = h3
				panic("user-boom")
			})
		}); !isUncatchablePanic(pv) {
			t.Fatalf("tamper+panic = %T (%v), want uncatchable", pv, pv)
		}
		if cur := res.Peek().Data.Files; len(cur) != 3 || cur[0] != h1 || cur[1] != h2 {
			t.Fatalf("p.Files not restored after tamper+panic: %+v", cur)
		}
		if h1.closeCalls.Load() != 0 || h2.closeCalls.Load() != 0 || h3.closeCalls.Load() != 0 {
			t.Fatalf("handles prematurely closed: %d %d %d", h1.closeCalls.Load(), h2.closeCalls.Load(), h3.closeCalls.Load())
		}
		hc.Close()
		if h1.closeCalls.Load() != 1 || h2.closeCalls.Load() != 1 || h3.closeCalls.Load() != 0 {
			t.Fatalf("dispose close counts: h1=%d h2=%d h3=%d, want 1/1/0", h1.closeCalls.Load(), h2.closeCalls.Load(), h3.closeCalls.Load())
		}

		// []FileHandle MutateInPlace zero-sized pointer same-slot allowed, replacement intercepted and restored.
		z1 := &zeroSizedFileHandle{}
		hSlice := &spyFileHandle{name: "hs"}
		elSl, resSlPtr := mountResHost[int, []FileHandle](
			func(ic *InitContext) *Resource[[]FileHandle] {
				return NewResource(
					ic,
					func(ReadContext) (int, bool) { return 0, false },
					func(ResourceContext, int) ([]FileHandle, error) { return nil, nil },
				)
			},
			nil, nil, nil, false,
		)
		hcSl := newAsyncTestHeadless(t, elSl, nil)
		(*resSlPtr).Mutate([]FileHandle{z1, hSlice})
		(*resSlPtr).MutateInPlace(func(s *[]FileHandle) { _ = len(*s) }) // unchanged z1 passes
		if pv := callRecover(func() {
			(*resSlPtr).MutateInPlace(func(s *[]FileHandle) { (*s)[0] = hSlice })
		}); !isUncatchablePanic(pv) {
			t.Fatalf("[]FileHandle MutateInPlace replace = %T (%v)", pv, pv)
		}
		if (*resSlPtr).Peek().Data[0] != z1 || (*resSlPtr).Peek().Data[1] != hSlice {
			t.Fatal("[]FileHandle not restored after MutateInPlace violation")
		}
		hcSl.Close()
		if hSlice.closeCalls.Load() != 1 {
			t.Fatalf("hSlice close count = %d, want 1", hSlice.closeCalls.Load())
		}
	})

	// 3. sharesLiveFileHandle: partial overlap closes unshared handles only, dynamic incomparable fail-closed,
	//    duplicate incoming container identities fail-fast & close once, zero-sized & comparable value handles
	//    0 false positives, cap=8 inline and cap+1=9 overflow map migration + cap+2=10 map append slow path.
	t.Run("TestResourceSharesLiveFileHandleNoFalsePositive", func(t *testing.T) {
		// Exact inline cap (8): stays on stack buffer (overflow == nil).
		inline8 := make([]FileHandle, livePtrInlineCap)
		for i := range inline8 {
			inline8[i] = &spyFileHandle{name: "in8"}
		}
		set8 := collectLiveFilePtrs(inline8)
		if set8.overflow != nil || set8.inlineN != livePtrInlineCap {
			t.Fatalf("cap=8 expected stack storage (overflow=%v inlineN=%d)", set8.overflow != nil, set8.inlineN)
		}
		if sharesLiveFileHandle(inline8, []FileHandle{&spyFileHandle{name: "fresh"}}) {
			t.Fatal("cap=8 non-overlapping reported shared")
		}
		if !sharesLiveFileHandle(inline8, []FileHandle{inline8[0]}) || !sharesLiveFileHandle(inline8, []FileHandle{inline8[livePtrInlineCap-1]}) {
			t.Fatal("cap=8 overlapping missed match")
		}

		// Exact cap+1 (9): triggers inline-to-map migration and preserves ALL first 8 items + 9th item!
		overflow9 := make([]FileHandle, livePtrInlineCap+1)
		for i := range overflow9 {
			overflow9[i] = &spyFileHandle{name: "ov9"}
		}
		set9 := collectLiveFilePtrs(overflow9)
		if set9.overflow == nil || len(set9.overflow) != livePtrInlineCap+1 {
			t.Fatalf("cap+1=9 expected overflow map len=9, got overflow=%v len=%d", set9.overflow != nil, len(set9.overflow))
		}
		for i := range overflow9 {
			if !sharesLiveFileHandle(overflow9, []FileHandle{overflow9[i]}) {
				t.Fatalf("cap+1=9 migrated map missed item[%d]", i)
			}
		}
		if sharesLiveFileHandle(overflow9, []FileHandle{&spyFileHandle{name: "fresh9"}}) {
			t.Fatal("cap+1=9 non-overlapping reported shared")
		}

		// cap+2 (10) exercises steady-state overflow != nil append + duplicate detection on overflow map.
		overflow10 := make([]FileHandle, livePtrInlineCap+2)
		for i := range overflow10 {
			overflow10[i] = &spyFileHandle{name: "ov10"}
		}
		if hasDuplicateLiveFileHandle(overflow10) {
			t.Fatal("distinct 10-element slice reported duplicate")
		}
		if !hasDuplicateLiveFileHandle(append(slices.Clone(overflow10), overflow10[0])) {
			t.Fatal("11-element slice with duplicate in overflow map missed duplicate")
		}
		if hasDuplicateLiveFileHandle([]FileHandle{overflow10[0]}) {
			t.Fatal("1-element slice reported duplicate")
		}
		if !hasDuplicateLiveFileHandle([]FileHandle{inline8[0], inline8[0]}) {
			t.Fatal("2-element inline duplicate missed")
		}
		// Empty and zero-sized / value-only containers never trigger false positives.
		z1, z2 := &zeroSizedFileHandle{}, &zeroSizedFileHandle{}
		v1 := comparableValueFileHandle{id: 7}
		if sharesLiveFileHandle(nil, inline8) || sharesLiveFileHandle([]FileHandle{z1, v1}, []FileHandle{z2, v1}) {
			t.Fatal("zero-sized or comparable value handles produced false positive")
		}
		if hasDuplicateLiveFileHandle([]FileHandle{z1, z2, v1, v1}) {
			t.Fatal("zero-sized or comparable value handles triggered duplicate live pointer false positive")
		}
		if unsharedIncomingFiles(nil, nil) != nil {
			t.Fatal("unsharedIncomingFiles(nil, nil) != nil")
		}
		if sameFileHandleSlot(dynamicIncomparableFileHandle{tag: []int{1}}, dynamicIncomparableFileHandle{tag: []int{1}}) {
			t.Fatal("dynamic incomparable non-pointer values must fail-closed in sameFileHandleSlot")
		}
		if extractBuiltinFiles(42) != nil {
			t.Fatal("extractBuiltinFiles(int) != nil")
		}
		if restoreBuiltinFiles(42, nil) != 42 {
			t.Fatal("restoreBuiltinFiles(int) != 42")
		}

		// Partial overlap in Mutate: current=[h1], incoming=[h1, h2] -> closes ONLY unshared h2, keeps h1 intact, panics Fail-Fast!
		h1 := &spyFileHandle{name: "shared"}
		h2 := &spyFileHandle{name: "unshared"}
		hDynUnshared := &spyFileHandle{name: "dyn-sibling"}
		var dynClosed atomic.Int32
		dynHandle := dynamicIncomparableFileHandle{tag: []int{1}, count: &dynClosed}

		keySt := NewState(0)
		var fetchResult []FileHandle
		elSl, resSlPtr := mountResHost[int, []FileHandle](
			func(ic *InitContext) *Resource[[]FileHandle] {
				return NewResource(
					ic,
					func(rc ReadContext) (int, bool) {
						k := keySt.Get(rc)
						return k, k > 0
					},
					func(ResourceContext, int) ([]FileHandle, error) {
						return fetchResult, nil
					},
				)
			},
			nil, nil, nil, false,
		)
		hc := newAsyncTestHeadless(t, elSl, nil)
		res := *resSlPtr
		res.Mutate([]FileHandle{h1})

		// Partial overlap via Mutate closes h2, leaves h1 alive, panics uncatchable.
		if pv := callRecover(func() {
			res.Mutate([]FileHandle{h1, h2})
		}); !isUncatchablePanic(pv) {
			t.Fatalf("partial overlap Mutate panic = %T (%v)", pv, pv)
		}
		if h1.closeCalls.Load() != 0 || h2.closeCalls.Load() != 1 {
			t.Fatalf("partial overlap close counts: h1=%d h2=%d, want 0/1", h1.closeCalls.Load(), h2.closeCalls.Load())
		}

		// Dynamic incomparable non-pointer handle fail-closed: closes unshared handles (dynHandle + hDynUnshared), preserves h1.
		if pv := callRecover(func() {
			res.Mutate([]FileHandle{h1, dynHandle, hDynUnshared})
		}); !isUncatchablePanic(pv) {
			t.Fatalf("dynamic incomparable Mutate panic = %T (%v)", pv, pv)
		}
		if h1.closeCalls.Load() != 0 || dynClosed.Load() != 1 || hDynUnshared.closeCalls.Load() != 1 {
			t.Fatalf("dynamic incomparable close counts: h1=%d dyn=%d sibling=%d, want 0/1/1", h1.closeCalls.Load(), dynClosed.Load(), hDynUnshared.closeCalls.Load())
		}

		// Active fetch returning partial overlap [h1, hFetchUnshared] settles phase, closes unshared only, panics uncatchable.
		hFetchUnshared := &spyFileHandle{name: "fetch-unshared"}
		fetchResult = []FileHandle{h1, hFetchUnshared}
		keySt.Set(1)
		hc.app.drainPost()
		// Wait for fetcher to post back to external queue, then drain and verify uncatchable panic.
		var fetchPanic any
		for range 1000 {
			fetchPanic = callRecover(hc.app.drainExternalPosts)
			if fetchPanic != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if !isUncatchablePanic(fetchPanic) {
			t.Fatalf("active fetch partial overlap panic = %T (%v)", fetchPanic, fetchPanic)
		}
		if h1.closeCalls.Load() != 0 || hFetchUnshared.closeCalls.Load() != 1 || res.Peek().Phase != ResourceReady {
			t.Fatalf("after active fetch violation: h1=%d unshared=%d phase=%v", h1.closeCalls.Load(), hFetchUnshared.closeCalls.Load(), res.Peek().Phase)
		}

		// Active fetch returning dynamic incomparable non-pointer handle fails closed, settles phase, closes unshared only.
		var fetchDynClosed atomic.Int32
		fetchDyn := dynamicIncomparableFileHandle{tag: []int{2}, count: &fetchDynClosed}
		fetchResult = []FileHandle{h1, fetchDyn}
		keySt.Set(2)
		hc.app.drainPost()
		var fetchDynPanic any
		for range 1000 {
			fetchDynPanic = callRecover(hc.app.drainExternalPosts)
			if fetchDynPanic != nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if !isUncatchablePanic(fetchDynPanic) {
			t.Fatalf("active fetch dynamic incomparable panic = %T (%v)", fetchDynPanic, fetchDynPanic)
		}
		if h1.closeCalls.Load() != 0 || fetchDynClosed.Load() != 1 || res.Peek().Phase != ResourceReady {
			t.Fatalf("after active fetch dyn violation: h1=%d dyn=%d phase=%v", h1.closeCalls.Load(), fetchDynClosed.Load(), res.Peek().Phase)
		}

		// Incoming container with duplicate live pointer identities fails fast AND closes each unshared handle exactly once (P1-6).
		hDupIn := &spyFileHandle{name: "dup-in"}
		if pv := callRecover(func() {
			res.Mutate([]FileHandle{hDupIn, hDupIn})
		}); !isUncatchablePanic(pv) {
			t.Fatalf("duplicate incoming Mutate panic = %T (%v), want uncatchable", pv, pv)
		}
		if hDupIn.closeCalls.Load() != 1 || h1.closeCalls.Load() != 0 {
			t.Fatalf("duplicate incoming close counts: hDupIn=%d h1=%d, want 1/0", hDupIn.closeCalls.Load(), h1.closeCalls.Load())
		}
		// Overwrite [h1] with fresh [hNext], verify overwrite closes h1 once, then zero-sized/value, then unmount closes once.
		hNext := &spyFileHandle{name: "next"}
		res.Mutate([]FileHandle{hNext})
		if h1.closeCalls.Load() != 1 || hNext.closeCalls.Load() != 0 {
			t.Fatalf("overwrite close counts: h1=%d hNext=%d, want 1/0", h1.closeCalls.Load(), hNext.closeCalls.Load())
		}
		// Zero-sized pointer and comparable value handle replacement succeeds with 0 false positives.
		res.Mutate([]FileHandle{z1, v1})
		if hNext.closeCalls.Load() != 1 {
			t.Fatalf("previous hNext not disposed on clean Mutate: %d", hNext.closeCalls.Load())
		}
		hUnmount := &spyFileHandle{name: "unmount"}
		res.Mutate([]FileHandle{z2, v1, hUnmount}) // zero-sized + comparable value MUST NOT false-positive!
		hc.Close()
		if h1.closeCalls.Load() != 1 || hNext.closeCalls.Load() != 1 || hUnmount.closeCalls.Load() != 1 {
			t.Fatalf("final close counts: h1=%d hNext=%d hUnmount=%d, want 1/1/1",
				h1.closeCalls.Load(), hNext.closeCalls.Load(), hUnmount.closeCalls.Load())
		}

		// Direct closeUnsharedFilesOnViolation with r.app == nil (non-mounted edge).
		hNoApp := &spyFileHandle{name: "noapp"}
		bare := &Resource[[]FileHandle]{builtinKind: builtinHandleSlice}
		bare.closeUnsharedFilesOnViolation([]FileHandle{hNoApp})
		if hNoApp.closeCalls.Load() != 1 {
			t.Fatalf("bare closeUnsharedFilesOnViolation count = %d, want 1", hNoApp.closeCalls.Load())
		}
		// All-shared incoming has len(unshared) == 0 -> early return without closing.
		hOnlyShared := &spyFileHandle{name: "only-shared"}
		bare.snap = ResourceSnapshot[[]FileHandle]{HasData: true, Data: []FileHandle{hOnlyShared}}
		bare.closeUnsharedFilesOnViolation([]FileHandle{hOnlyShared})
		if hOnlyShared.closeCalls.Load() != 0 {
			t.Fatalf("only-shared handle was closed: %d", hOnlyShared.closeCalls.Load())
		}
	})
}
