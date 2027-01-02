package core

import (
	"math"
	"sync"
	"testing"
)

func TestNextPresentationSubmitID(t *testing.T) {
	t.Run("monotonic_and_concurrent_unique", func(t *testing.T) {
		a := nextPresentationSubmitID()
		b := nextPresentationSubmitID()
		if a == 0 || b <= a {
			t.Fatalf("non-monotonic IDs: a=%d b=%d", a, b)
		}

		const workers = 8
		const perWorker = 64
		ids := make([]uint64, workers*perWorker)
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := range workers {
			go func(base int) {
				defer wg.Done()
				for i := range perWorker {
					ids[base+i] = nextPresentationSubmitID()
				}
			}(w * perWorker)
		}
		wg.Wait()

		seen := make(map[uint64]struct{}, len(ids))
		for _, id := range ids {
			if id == 0 {
				t.Fatal("allocated zero submission ID")
			}
			if _, dup := seen[id]; dup {
				t.Fatalf("duplicate submission ID %d", id)
			}
			seen[id] = struct{}{}
		}
	})

	t.Run("wraparound_skips_zero", func(t *testing.T) {
		saved := nextPresentationSubmitSeq.Load()
		t.Cleanup(func() { nextPresentationSubmitSeq.Store(saved) })

		nextPresentationSubmitSeq.Store(math.MaxUint64 - 1)
		if got := nextPresentationSubmitID(); got != math.MaxUint64 {
			t.Fatalf("pre-wrap ID = %d, want MaxUint64", got)
		}
		if got := nextPresentationSubmitID(); got != 1 {
			t.Fatalf("wraparound ID = %d, want 1 (skipping 0)", got)
		}
		if got := nextPresentationSubmitID(); got != 2 {
			t.Fatalf("post-wrap ID = %d, want 2", got)
		}
	})
}
