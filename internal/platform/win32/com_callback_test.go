package win32

import (
	"math"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCOMRefCountPreventsUnderflowAndResurrection(t *testing.T) {
	var rc comRefCount
	rc.init()
	if got := rc.load(); got != 1 {
		t.Fatalf("init count = %d, want 1", got)
	}
	if got := rc.addRef(); got != 2 {
		t.Fatalf("addRef = %d, want 2", got)
	}
	if rem, freed := rc.release(); rem != 1 || freed {
		t.Fatalf("first release = (%d, %v), want (1, false)", rem, freed)
	}
	if rem, freed := rc.release(); rem != 0 || !freed {
		t.Fatalf("final release = (%d, %v), want (0, true)", rem, freed)
	}
	// This exercises the in-memory zero-underflow guard on comRefCount itself
	// (not post-CoTaskMemFree use-after-free): repeated releases at zero must
	// never wrap around or report freed a second time.
	for i := range 5 {
		if rem, freed := rc.release(); rem != 0 || freed || rc.load() != 0 {
			t.Fatalf("extra release #%d = (%d, %v) load=%d, want (0, false, 0)", i, rem, freed, rc.load())
		}
	}
	if got := rc.addRef(); got != 0 || rc.load() != 0 {
		t.Fatalf("addRef after zero = %d load=%d, want 0", got, rc.load())
	}

	// Saturation at math.MaxInt32 must fail addRef with 0 without incrementing
	// so QueryInterface does not return S_OK without taking a reference.
	rc.refs.Store(math.MaxInt32)
	if got := rc.addRef(); got != 0 || rc.load() != math.MaxInt32 {
		t.Fatalf("addRef at MaxInt32 = %d load=%d, want 0/%d", got, rc.load(), math.MaxInt32)
	}
}

func TestCOMRefCountConcurrentReleaseFreesExactlyOnce(t *testing.T) {
	const rounds = 200
	const workers = 8
	for round := range rounds {
		var rc comRefCount
		rc.init()
		for range workers - 1 {
			rc.addRef()
		}
		var freedCount atomic.Int32
		var start sync.WaitGroup
		start.Add(1)
		var wg sync.WaitGroup
		for range workers + 4 {
			wg.Go(func() {
				start.Wait()
				if _, freed := rc.release(); freed {
					freedCount.Add(1)
				}
			})
		}
		start.Done()
		wg.Wait()
		if got := freedCount.Load(); got != 1 {
			t.Fatalf("round %d: freedCount = %d, want 1", round, got)
		}
		if got := rc.load(); got != 0 {
			t.Fatalf("round %d: final count = %d, want 0", round, got)
		}
	}
}

func TestCOMSlotPoolReuseBoundsAndIdempotentFree(t *testing.T) {
	var pool comSlotPool[*int]
	v1, v2, v3 := 10, 20, 30

	s1 := pool.alloc(&v1)
	s2 := pool.alloc(&v2)
	if pool.activeCount() != 2 || pool.get(s1) != &v1 || pool.get(s2) != &v2 {
		t.Fatalf("unexpected initial pool state: active=%d s1=%v s2=%v", pool.activeCount(), pool.get(s1), pool.get(s2))
	}
	if pool.get(-1) != nil || pool.get(99) != nil {
		t.Fatal("out-of-range get returned non-nil")
	}

	pool.clear(s1)
	if pool.get(s1) != nil || pool.activeCount() != 2 {
		t.Fatalf("clear should drop value without recycling slot: val=%v active=%d", pool.get(s1), pool.activeCount())
	}

	got, ok := pool.takeAndFree(s1)
	if !ok || got != nil || pool.activeCount() != 1 {
		t.Fatalf("takeAndFree(cleared) = (%v, %v) active=%d", got, ok, pool.activeCount())
	}
	// Second free on the same slot must be a no-op and not corrupt the free list.
	if got2, ok2 := pool.takeAndFree(s1); ok2 || got2 != nil || pool.activeCount() != 1 {
		t.Fatalf("duplicate takeAndFree = (%v, %v) active=%d", got2, ok2, pool.activeCount())
	}

	s3 := pool.alloc(&v3)
	if s3 != s1 || pool.get(s3) != &v3 || pool.activeCount() != 2 {
		t.Fatalf("slot reuse failed: s3=%d want=%d val=%v active=%d", s3, s1, pool.get(s3), pool.activeCount())
	}

	if took, ok := pool.takeAndFree(s2); !ok || took != &v2 {
		t.Fatalf("takeAndFree(s2) = (%v, %v), want (&v2, true)", took, ok)
	}
	if took, ok := pool.takeAndFree(s3); !ok || took != &v3 {
		t.Fatalf("takeAndFree(s3) = (%v, %v), want (&v3, true)", took, ok)
	}
	if pool.activeCount() != 0 {
		t.Fatalf("activeCount after draining = %d, want 0", pool.activeCount())
	}
}

func TestCOMSlotPoolConcurrentRace(t *testing.T) {
	var pool comSlotPool[func() int]
	const workers = 16
	const iters = 200

	type fakeCOMObject struct {
		refs comRefCount
		slot int
	}
	releaseObj := func(obj *fakeCOMObject) bool {
		_, freed := obj.refs.release()
		if !freed {
			return false
		}
		_, ok := pool.takeAndFree(obj.slot)
		return ok
	}

	var wg sync.WaitGroup
	for id := range workers {
		wg.Go(func() {
			for i := range iters {
				want := id*1000 + i
				obj := &fakeCOMObject{
					slot: pool.alloc(func() int { return want }),
				}
				obj.refs.init()
				if got := obj.refs.addRef(); got != 2 {
					t.Errorf("worker %d iter %d: addRef = %d, want 2", id, i, got)
				}
				fn := pool.get(obj.slot)
				if fn == nil || fn() != want {
					t.Errorf("worker %d iter %d: unexpected callback from slot %d", id, i, obj.slot)
				}
				if i%3 == 0 {
					pool.clear(obj.slot)
					if pool.get(obj.slot) != nil {
						t.Errorf("worker %d iter %d: slot %d not cleared", id, i, obj.slot)
					}
				}
				// Race three goroutines releasing a refcount=2 object (including one
				// extra Release) to verify exactly one teardown without ABA corruption.
				var freed atomic.Int32
				var rwg sync.WaitGroup
				for range 3 {
					rwg.Go(func() {
						if releaseObj(obj) {
							freed.Add(1)
						}
					})
				}
				rwg.Wait()
				if got := freed.Load(); got != 1 {
					t.Errorf("worker %d iter %d: freed = %d, want 1", id, i, got)
				}
			}
		})
	}
	wg.Wait()
	if got := pool.activeCount(); got != 0 {
		t.Fatalf("activeCount after concurrent stress = %d, want 0", got)
	}
}

func TestCOMSlotPoolGenerationPreventsABAAndWrapsNonZero(t *testing.T) {
	var pool comSlotPool[*int]
	v1, v2 := 101, 202

	s1, g1 := pool.allocWithGen(&v1)
	if g1 != 1 {
		t.Fatalf("initial gen = %d, want 1", g1)
	}
	if got, ok := pool.getWithGen(s1, g1); !ok || got != &v1 {
		t.Fatalf("getWithGen(s1, g1) = (%v, %v), want (&v1, true)", got, ok)
	}
	if got, ok := pool.getWithGen(s1, 0); ok || got != nil {
		t.Fatalf("getWithGen(zero gen) = (%v, %v), want (nil, false)", got, ok)
	}
	if got, ok := pool.getWithGen(-1, g1); ok || got != nil {
		t.Fatalf("getWithGen(negative slot) = (%v, %v), want (nil, false)", got, ok)
	}
	if got, ok := pool.takeAndFreeWithGen(s1, 0); ok || got != nil {
		t.Fatalf("takeAndFreeWithGen(zero gen) = (%v, %v), want (nil, false)", got, ok)
	}
	if got, ok := pool.takeAndFreeWithGen(s1, g1+1); ok || got != nil {
		t.Fatalf("takeAndFreeWithGen(wrong gen) = (%v, %v), want (nil, false)", got, ok)
	}

	got, ok := pool.takeAndFreeWithGen(s1, g1)
	if !ok || got != &v1 || pool.activeCount() != 0 {
		t.Fatalf("takeAndFreeWithGen(s1, g1) = (%v, %v) active=%d", got, ok, pool.activeCount())
	}
	// Reusing the same slot must issue a strictly newer generation and reject stale handles.
	s2, g2 := pool.allocWithGen(&v2)
	if s2 != s1 || g2 != 2 {
		t.Fatalf("reused (slot, gen) = (%d, %d), want (%d, 2)", s2, g2, s1)
	}
	if stale, ok := pool.getWithGen(s1, g1); ok || stale != nil {
		t.Fatalf("stale getWithGen succeeded: (%v, %v)", stale, ok)
	}
	if stale, ok := pool.takeAndFreeWithGen(s1, g1); ok || stale != nil || pool.activeCount() != 1 {
		t.Fatalf("stale takeAndFreeWithGen succeeded: (%v, %v) active=%d", stale, ok, pool.activeCount())
	}

	// Verify uint32 wrap skips 0 and resumes at 1.
	pool.mu.Lock()
	pool.gens[s2] = math.MaxUint32
	pool.mu.Unlock()
	if _, ok := pool.takeAndFreeWithGen(s2, math.MaxUint32); !ok {
		t.Fatal("takeAndFreeWithGen(MaxUint32) failed")
	}
	s3, g3 := pool.allocWithGen(&v1)
	if s3 != s2 || g3 != 1 {
		t.Fatalf("wrapped (slot, gen) = (%d, %d), want (%d, 1)", s3, g3, s2)
	}
	// Exercise defensive zero-gen heal when reusing a free slot whose gen is 0.
	if _, ok := pool.takeAndFreeWithGen(s3, g3); !ok {
		t.Fatal("takeAndFreeWithGen(s3, g3) failed")
	}
	pool.mu.Lock()
	pool.gens[s3] = 0
	pool.mu.Unlock()
	if s4, g4 := pool.allocWithGen(&v2); s4 != s3 || g4 != 1 {
		t.Fatalf("healed (slot, gen) = (%d, %d), want (%d, 1)", s4, g4, s3)
	}
	if _, ok := pool.takeAndFreeWithGen(s3, 1); !ok || pool.activeCount() != 0 {
		t.Fatalf("final drain failed: ok=%v active=%d", ok, pool.activeCount())
	}
}

func TestCOMSlotPoolGenConcurrentRace(t *testing.T) {
	var pool comSlotPool[int]
	var wg sync.WaitGroup
	for id := range 12 {
		wg.Go(func() {
			for i := range 200 {
				want := id*1000 + i
				slot, gen := pool.allocWithGen(want)
				if got, ok := pool.getWithGen(slot, gen); !ok || got != want {
					t.Errorf("getWithGen(%d, %d) = (%d, %v), want (%d, true)", slot, gen, got, ok, want)
				}
				if got, ok := pool.getWithGen(slot, gen+1); ok || got != 0 {
					t.Errorf("wrong gen returned (%d, %v)", got, ok)
				}
				if got, ok := pool.takeAndFreeWithGen(slot, gen); !ok || got != want {
					t.Errorf("takeAndFreeWithGen(%d, %d) = (%d, %v), want (%d, true)", slot, gen, got, ok, want)
				}
			}
		})
	}
	wg.Wait()
	if got := pool.activeCount(); got != 0 {
		t.Fatalf("activeCount = %d, want 0", got)
	}
}

func TestCOMSlotPoolClearWithGenGuardsAndPreservesActiveCount(t *testing.T) {
	var pool comSlotPool[*int]
	v1, v2 := 11, 22

	s1, g1 := pool.allocWithGen(&v1)
	// Invalid slot or mismatched/zero generation must not clear the live entry.
	pool.clearWithGen(-1, g1)
	pool.clearWithGen(99, g1)
	pool.clearWithGen(s1, 0)
	pool.clearWithGen(s1, g1+1)
	if got, ok := pool.getWithGen(s1, g1); !ok || got != &v1 || pool.activeCount() != 1 {
		t.Fatalf("invalid clearWithGen mutated state: got=%v ok=%v active=%d", got, ok, pool.activeCount())
	}

	// Matching generation zeroes the Go pointer immediately while preserving
	// used=true, generation, and activeCount until takeAndFreeWithGen runs.
	pool.clearWithGen(s1, g1)
	if got, ok := pool.getWithGen(s1, g1); !ok || got != nil || pool.activeCount() != 1 {
		t.Fatalf("after clearWithGen: got=%v ok=%v active=%d, want (nil, true, 1)", got, ok, pool.activeCount())
	}
	// Repeating clearWithGen with the same generation is idempotent.
	pool.clearWithGen(s1, g1)
	if got, ok := pool.getWithGen(s1, g1); !ok || got != nil || pool.activeCount() != 1 {
		t.Fatalf("repeated clearWithGen: got=%v ok=%v active=%d", got, ok, pool.activeCount())
	}

	if took, ok := pool.takeAndFreeWithGen(s1, g1); !ok || took != nil || pool.activeCount() != 0 {
		t.Fatalf("takeAndFreeWithGen after clearWithGen: took=%v ok=%v active=%d", took, ok, pool.activeCount())
	}
	// Recycled slot gets next generation; stale clearWithGen must not affect it.
	s2, g2 := pool.allocWithGen(&v2)
	if s2 != s1 || g2 != g1+1 {
		t.Fatalf("reused (slot, gen) = (%d, %d), want (%d, %d)", s2, g2, s1, g1+1)
	}
	pool.clearWithGen(s1, g1)
	if got, ok := pool.getWithGen(s2, g2); !ok || got != &v2 || pool.activeCount() != 1 {
		t.Fatalf("stale clearWithGen cleared reused slot: got=%v ok=%v active=%d", got, ok, pool.activeCount())
	}
	if _, ok := pool.takeAndFreeWithGen(s2, g2); !ok || pool.activeCount() != 0 {
		t.Fatalf("final drain failed: ok=%v active=%d", ok, pool.activeCount())
	}
}

func TestCOMSlotPoolReplaceWithGenGuardsAndPreservesActiveCount(t *testing.T) {
	var pool comSlotPool[*int]
	v1, v2, v3 := 1, 2, 3

	s1, g1 := pool.allocWithGen(&v1)
	if pool.replaceWithGen(-1, g1, &v2) || pool.replaceWithGen(99, g1, &v2) ||
		pool.replaceWithGen(s1, 0, &v2) || pool.replaceWithGen(s1, g1+1, &v2) {
		t.Fatal("invalid replaceWithGen unexpectedly succeeded")
	}
	if got, ok := pool.getWithGen(s1, g1); !ok || got != &v1 || pool.activeCount() != 1 {
		t.Fatalf("invalid replaceWithGen mutated slot: got=%v ok=%v active=%d", got, ok, pool.activeCount())
	}
	if !pool.replaceWithGen(s1, g1, &v2) {
		t.Fatal("valid replaceWithGen returned false")
	}
	if got, ok := pool.getWithGen(s1, g1); !ok || got != &v2 || pool.activeCount() != 1 {
		t.Fatalf("after replaceWithGen: got=%v ok=%v active=%d", got, ok, pool.activeCount())
	}
	if took, ok := pool.takeAndFreeWithGen(s1, g1); !ok || took != &v2 || pool.activeCount() != 0 {
		t.Fatalf("takeAndFreeWithGen after replaceWithGen: took=%v ok=%v active=%d", took, ok, pool.activeCount())
	}
	s2, g2 := pool.allocWithGen(&v3)
	if pool.replaceWithGen(s1, g1, &v1) {
		t.Fatal("stale replaceWithGen mutated reused slot")
	}
	if got, ok := pool.getWithGen(s2, g2); !ok || got != &v3 || pool.activeCount() != 1 {
		t.Fatalf("reused slot corrupted: got=%v ok=%v active=%d", got, ok, pool.activeCount())
	}
	if _, ok := pool.takeAndFreeWithGen(s2, g2); !ok || pool.activeCount() != 0 {
		t.Fatalf("final drain failed: ok=%v active=%d", ok, pool.activeCount())
	}
}
