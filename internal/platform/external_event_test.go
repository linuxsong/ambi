//go:build ambi_metrics

package platform

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestExternalEventObserverZeroAllocAndConcurrent(t *testing.T) {
	prev := externalEventObserver.Load()
	t.Cleanup(func() { externalEventObserver.Store(prev) })

	var sysCount, lifeCount, visCount atomic.Uint64
	RegisterExternalEventObserver(func(kind ExternalEventKind) {
		switch kind {
		case ExternalEventSystemPref:
			sysCount.Add(1)
		case ExternalEventAppLifecycle:
			lifeCount.Add(1)
		case ExternalEventVisibility:
			visCount.Add(1)
		}
	})

	if allocs := testing.AllocsPerRun(100, func() {
		NoteExternalEvent(ExternalEventSystemPref)
		NoteExternalEvent(ExternalEventAppLifecycle)
		NoteExternalEvent(ExternalEventVisibility)
	}); allocs != 0 {
		t.Fatalf("NoteExternalEvent allocated %.2f times per run, want 0", allocs)
	}
	if sysCount.Load() == 0 || lifeCount.Load() == 0 || visCount.Load() == 0 {
		t.Fatalf("observer counts = (%d, %d, %d), want all > 0",
			sysCount.Load(), lifeCount.Load(), visCount.Load())
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				NoteExternalEvent(ExternalEventSystemPref)
			}
		}()
	}
	wg.Wait()

	RegisterExternalEventObserver(nil)
	before := sysCount.Load()
	NoteExternalEvent(ExternalEventSystemPref)
	if sysCount.Load() != before {
		t.Fatalf("observer still called after RegisterExternalEventObserver(nil)")
	}
}
