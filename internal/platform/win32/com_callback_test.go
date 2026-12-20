package win32

import (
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
	// Repeated releases must never underflow or report freed a second time.
	for i := range 5 {
		if rem, freed := rc.release(); rem != 0 || freed || rc.load() != 0 {
			t.Fatalf("extra release #%d = (%d, %v) load=%d, want (0, false, 0)", i, rem, freed, rc.load())
		}
	}
	if got := rc.addRef(); got != 0 || rc.load() != 0 {
		t.Fatalf("addRef after zero = %d load=%d, want 0", got, rc.load())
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
			wg.Add(1)
			go func() {
				defer wg.Done()
				start.Wait()
				if _, freed := rc.release(); freed {
					freedCount.Add(1)
				}
			}()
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
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := range iters {
				want := workerID*1000 + i
				obj := &fakeCOMObject{
					slot: pool.alloc(func() int { return want }),
				}
				obj.refs.init()
				if got := obj.refs.addRef(); got != 2 {
					t.Errorf("worker %d iter %d: addRef = %d, want 2", workerID, i, got)
				}
				fn := pool.get(obj.slot)
				if fn == nil || fn() != want {
					t.Errorf("worker %d iter %d: unexpected callback from slot %d", workerID, i, obj.slot)
				}
				if i%3 == 0 {
					pool.clear(obj.slot)
					if pool.get(obj.slot) != nil {
						t.Errorf("worker %d iter %d: slot %d not cleared", workerID, i, obj.slot)
					}
				}
				// Race three goroutines releasing a refcount=2 object (including one
				// extra Release) to verify exactly one teardown without ABA corruption.
				var freed atomic.Int32
				var rwg sync.WaitGroup
				for range 3 {
					rwg.Add(1)
					go func() {
						defer rwg.Done()
						if releaseObj(obj) {
							freed.Add(1)
						}
					}()
				}
				rwg.Wait()
				if got := freed.Load(); got != 1 {
					t.Errorf("worker %d iter %d: freed = %d, want 1", workerID, i, got)
				}
			}
		}(id)
	}
	wg.Wait()
	if got := pool.activeCount(); got != 0 {
		t.Fatalf("activeCount after concurrent stress = %d, want 0", got)
	}
}
