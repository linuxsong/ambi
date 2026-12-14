package gpu

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestAbandonedSurfaceQuotaCapAndCapPlusOne(t *testing.T) {
	c, d := recordingContext(t)

	// Mark MaxAbandonedSurfaces (cap=8) surfaces abandoned via Present failure.
	for i := range MaxAbandonedSurfaces {
		s := recordingSurface(t, c, 32, 32)
		d.PresentStatus = webgpu.SurfaceStatusError
		err := s.Render(surfaceFrame(), nil)
		if err == nil {
			t.Fatalf("surface %d: Render with PresentStatus=Error succeeded", i)
		}
		if !s.Abandoned() {
			t.Fatalf("surface %d: not marked abandoned after failed present", i)
		}
		if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageSurface {
			t.Fatalf("surface %d: stage = (%v, %v), want surface", i, stage, ok)
		}
		// Calling Abandon() or Close() after already abandoned must not double-count.
		s.Abandon()
		s.Close()
		if got := c.AbandonedSurfaces(); got != i+1 {
			t.Fatalf("after surface %d: AbandonedSurfaces = %d, want %d", i, got, i+1)
		}
		if c.AbandonedOverflow() {
			t.Fatalf("at cap (%d/%d): AbandonedOverflow = true, want false", i+1, MaxAbandonedSurfaces)
		}
		d.PresentStatus = webgpu.SurfaceStatusOptimal
	}

	// cap+1 (9th) abandoned surface triggers AbandonedOverflow().
	extra := recordingSurface(t, c, 32, 32)
	d.PresentStatus = webgpu.SurfaceStatusError
	if err := extra.Render(surfaceFrame(), nil); err == nil {
		t.Fatal("cap+1 surface: Render succeeded")
	}
	extra.Close()
	if got := c.AbandonedSurfaces(); got != MaxAbandonedSurfaces+1 {
		t.Fatalf("cap+1: AbandonedSurfaces = %d, want %d", got, MaxAbandonedSurfaces+1)
	}
	if !c.AbandonedOverflow() {
		t.Fatalf("cap+1 (%d > %d): AbandonedOverflow = false, want true", c.AbandonedSurfaces(), MaxAbandonedSurfaces)
	}

	// Closing Context after abandoned overflow must produce zero Strict violations.
	c.Close()
	if len(d.Violations) != 0 {
		t.Fatalf("Strict violations after abandoned overflow Close: %v", d.Violations)
	}
}

func TestSurfaceExternalAbandonQuotaAndStrictContract(t *testing.T) {
	d := webgputest.New()
	d.Strict = true
	c, err := NewContextWithQuota(d, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}

	var abandonedHandles []webgpu.Surface
	for i := range MaxAbandonedSurfaces + 1 {
		s := recordingSurface(t, c, 32, 32)
		abandonedHandles = append(abandonedHandles, s.nativeHandle())
		s.Abandon()
		// Repeated Abandon/Close is idempotent and never touches native handle.
		s.Abandon()
		s.Close()
		if got := c.AbandonedSurfaces(); got != i+1 {
			t.Fatalf("external abandon %d: count = %d, want %d", i, got, i+1)
		}
	}
	if !c.AbandonedOverflow() {
		t.Fatal("expected AbandonedOverflow after cap+1 external abandons")
	}
	c.Close()

	// Verify UnconfigureSurface / ReleaseSurface were never called on abandoned handles.
	abandonedSet := make(map[uint64]bool, len(abandonedHandles))
	for _, h := range abandonedHandles {
		abandonedSet[uint64(h)] = true
	}
	for _, call := range d.Calls {
		if !abandonedSet[call.Handle] {
			continue
		}
		if call.Method == "UnconfigureSurface" || call.Method == "ReleaseSurface" {
			t.Fatalf("abandoned surface handle %d received forbidden %s", call.Handle, call.Method)
		}
	}
	for _, v := range d.Violations {
		allowed := false
		for _, h := range abandonedHandles {
			if v.Error() == fmt.Sprintf("webgputest: leaked Surface handle %d", h) {
				allowed = true
				break
			}
		}
		if !allowed {
			t.Fatalf("unexpected Strict violation: %v", v)
		}
	}
}

func TestSurfaceErrorStages(t *testing.T) {
	c, d := recordingContext(t)
	s := recordingSurface(t, c, 32, 32)

	// Oversized surface -> StageSurface.
	if err := s.Configure(maxImageSize+1, 32); err == nil {
		t.Fatal("oversized Configure succeeded")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
		t.Fatalf("oversized Configure stage = (%v, %v), want surface", st, ok)
	}

	// Repeated outdated failures beyond maxSurfaceFailures -> StageSurface.
	d.Acquisitions = []webgputest.Acquisition{
		{Status: webgpu.SurfaceStatusOutdated},
		{Status: webgpu.SurfaceStatusOutdated},
		{Status: webgpu.SurfaceStatusOutdated},
		{Status: webgpu.SurfaceStatusOutdated},
	}
	var lastErr error
	for range 3 {
		lastErr = s.Render(surfaceFrame(), nil)
		if lastErr != nil && !errors.Is(lastErr, ErrSkipped) {
			break
		}
	}
	if lastErr == nil || errors.Is(lastErr, ErrSkipped) {
		t.Fatalf("expected surface failure after >%d outdated retries, got %v", maxSurfaceFailures, lastErr)
	}
	if st, ok := webgpu.StageOf(lastErr); !ok || st != webgpu.StageSurface {
		t.Fatalf("repeated outdated stage = (%v, %v), want surface", st, ok)
	}

	// Device loss -> StageDeviceLost.
	d.LoseDevice()
	if err := s.Render(surfaceFrame(), nil); err == nil {
		t.Fatal("Render after LoseDevice succeeded")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("Render after LoseDevice stage = (%v, %v), want device-lost", st, ok)
	}

	// Closed surface still returns ErrClosed.
	s.Close()
	if err := s.Configure(32, 32); !errors.Is(err, ErrClosed) {
		t.Fatalf("Configure after Close = %v, want ErrClosed", err)
	}

	// Nil device -> StageDevice.
	if _, err := NewContext(nil); err == nil {
		t.Fatal("NewContext(nil) succeeded")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("NewContext(nil) stage = (%v, %v), want device", st, ok)
	}

	// Failed viewport creation during NewContext -> StageDevice.
	badDev := webgputest.New()
	badDev.FailCreation = 1
	if _, err := NewContext(badDev); err == nil {
		t.Fatal("NewContext on failing device succeeded")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("NewContext(FailCreation=1) stage = (%v, %v), want device", st, ok)
	}

	// Already-lost device during NewContext -> StageDeviceLost.
	lostDev := webgputest.New()
	lostDev.LoseDevice()
	if _, err := NewContext(lostDev); err == nil {
		t.Fatal("NewContext on lost device succeeded")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("NewContext(lost) stage = (%v, %v), want device-lost", st, ok)
	}
	_ = platform.SurfaceTarget{}
}

func TestAbandonedSurfaceQuotaPersistsAcrossDeviceGenerationsAndExhausts(t *testing.T) {
	t.Run("process_quota_persists_across_rebuilds_and_isolates", func(t *testing.T) {
		q := NewAbandonedQuota()

		abandonViaFailedPresent := func(c *Context, d *webgputest.Device) webgpu.Surface {
			t.Helper()
			s := recordingSurface(t, c, 32, 32)
			h := s.nativeHandle()
			d.PresentStatus = webgpu.SurfaceStatusError
			err := s.Render(surfaceFrame(), nil)
			if err == nil {
				t.Fatal("Render with PresentStatus=Error succeeded")
			}
			d.PresentStatus = webgpu.SurfaceStatusOptimal
			s.Close()
			return h
		}

		// Generation 1: abandon 5 surfaces (below MaxAbandonedSurfaces=8) and close Context.
		c1, d1 := recordingContextWithQuota(t, q)
		var g1Handles []webgpu.Surface
		for range 5 {
			g1Handles = append(g1Handles, abandonViaFailedPresent(c1, d1))
		}
		if got := c1.AbandonedSurfaces(); got != 5 {
			t.Fatalf("gen1 AbandonedSurfaces = %d, want 5", got)
		}
		if c1.AbandonedOverflow() {
			t.Fatal("gen1 unexpectedly overflowed at 5")
		}
		c1.Close()
		if got := c1.AbandonedSurfaces(); got != 5 {
			t.Fatalf("gen1 after Close AbandonedSurfaces = %d, want 5", got)
		}

		// Generation 2: inherits count=5 without resetting to zero.
		c2, d2 := recordingContextWithQuota(t, q)
		if got := c2.AbandonedSurfaces(); got != 5 {
			t.Fatalf("gen2 initial AbandonedSurfaces = %d, want 5 (must persist across rebuild)", got)
		}
		for i := range 3 {
			abandonViaFailedPresent(c2, d2)
			if c2.AbandonedOverflow() {
				t.Fatalf("gen2 at total %d unexpectedly overflowed", 6+i)
			}
		}
		if got := c2.AbandonedSurfaces(); got != MaxAbandonedSurfaces {
			t.Fatalf("gen2 at cap: AbandonedSurfaces = %d, want %d", got, MaxAbandonedSurfaces)
		}
		// 9th abandoned handle across generations overflows MaxAbandonedSurfaces.
		abandonViaFailedPresent(c2, d2)
		if !c2.AbandonedOverflow() || !q.Overflow() {
			t.Fatal("expected AbandonedOverflow after 9th cross-generation abandoned surface")
		}
		if c2.AbandonedExhausted() {
			t.Fatal("unexpected AbandonedExhausted at 9")
		}
		c2.Close()

		// Generation 3: inherits count=9 and hits MaxProcessAbandonedSurfaces (cap=16, cap+1=17).
		c3, d3 := recordingContextWithQuota(t, q)
		if got := c3.AbandonedSurfaces(); got != MaxAbandonedSurfaces+1 {
			t.Fatalf("gen3 initial AbandonedSurfaces = %d, want %d", got, MaxAbandonedSurfaces+1)
		}
		if !c3.AbandonedOverflow() {
			t.Fatal("gen3 must preserve AbandonedOverflow=true")
		}
		healthy := recordingSurface(t, c3, 32, 32)
		for c3.AbandonedSurfaces() < MaxProcessAbandonedSurfaces {
			abandonViaFailedPresent(c3, d3)
		}
		if c3.AbandonedExhausted() || q.Exhausted() {
			t.Fatalf("at process cap (%d/%d): Exhausted=true, want false", c3.AbandonedSurfaces(), MaxProcessAbandonedSurfaces)
		}

		// cap+1 (17th) reaches process limit and forces StageDeviceLost.
		extra := recordingSurface(t, c3, 32, 32)
		d3.PresentStatus = webgpu.SurfaceStatusError
		err := extra.Render(surfaceFrame(), nil)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("cap+1 Render stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
		}
		extra.Close()
		if !c3.AbandonedExhausted() || !q.Exhausted() {
			t.Fatal("expected AbandonedExhausted after MaxProcessAbandonedSurfaces+1")
		}

		// Existing context refuses NewSurface, Configure, and Render once exhausted.
		if _, err := c3.NewSurface(platform.SurfaceTarget{}); err == nil {
			t.Fatal("NewSurface succeeded after process abandoned limit exhausted")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("NewSurface after exhaustion stage = (%v, %v), want StageDeviceLost", st, ok)
		}
		if err := healthy.Configure(64, 64); err == nil {
			t.Fatal("Configure succeeded after process abandoned limit exhausted")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("Configure after exhaustion stage = (%v, %v), want StageDeviceLost", st, ok)
		}
		if err := healthy.Render(surfaceFrame(), nil); err == nil {
			t.Fatal("Render succeeded after process abandoned limit exhausted")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("Render after exhaustion stage = (%v, %v), want StageDeviceLost", st, ok)
		}
		healthy.Close()
		c3.Close()

		// Generation 4: NewContextWithQuota itself refuses recreation once exhausted and closes device cleanly.
		d4 := webgputest.New()
		d4.Strict = true
		if _, err := NewContextWithQuota(d4, q); err == nil {
			t.Fatal("NewContextWithQuota succeeded after process abandoned limit exhausted")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("NewContextWithQuota after exhaustion stage = (%v, %v), want StageDeviceLost", st, ok)
		}
		if ProcessAbandonedSurfaces() != 0 || ProcessAbandonedOverflow() || ProcessAbandonedExhausted() {
			t.Fatalf("isolated quota leaked into process quota: count=%d", ProcessAbandonedSurfaces())
		}
		if len(d4.Violations) != 0 {
			t.Fatalf("d4 Strict violations: %v", d4.Violations)
		}

		// ADR-056 contract check: abandoned handles in gen1 must never receive UnconfigureSurface/ReleaseSurface.
		abandonedG1 := make(map[uint64]bool, len(g1Handles))
		for _, h := range g1Handles {
			abandonedG1[uint64(h)] = true
		}
		for _, call := range d1.Calls {
			if abandonedG1[call.Handle] && (call.Method == "UnconfigureSurface" || call.Method == "ReleaseSurface") {
				t.Fatalf("abandoned handle %d received forbidden %s", call.Handle, call.Method)
			}
		}
	})

	t.Run("injected_quota_concurrent_isolation_and_cap_boundaries", func(t *testing.T) {
		qA := NewAbandonedQuota()
		qB := NewAbandonedQuota()

		const workers = 4
		const perWorker = 4 // 4*4 = 16 == MaxProcessAbandonedSurfaces
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for range perWorker {
					qA.Add(1)
				}
			}()
		}
		wg.Wait()
		if qA.Count() != MaxProcessAbandonedSurfaces || qA.Exhausted() {
			t.Fatalf("qA at cap: count=%d exhausted=%v", qA.Count(), qA.Exhausted())
		}
		qA.Add(1)
		if !qA.Exhausted() {
			t.Fatal("qA at cap+1 must report Exhausted")
		}

		dA := webgputest.New()
		dA.Strict = true
		if _, err := NewContextWithQuota(dA, qA); err == nil {
			t.Fatal("NewContextWithQuota succeeded on exhausted quota")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("stage = (%v, %v), want StageDeviceLost", st, ok)
		}
		if len(dA.Violations) != 0 {
			t.Fatalf("dA Strict violations: %v", dA.Violations)
		}

		// Unrelated quota qB remains unaffected.
		if qB.Count() != 0 || qB.Overflow() || qB.Exhausted() {
			t.Fatalf("qB contaminated: count=%d overflow=%v exhausted=%v", qB.Count(), qB.Overflow(), qB.Exhausted())
		}
		dB := webgputest.New()
		dB.Strict = true
		cB, err := NewContextWithQuota(dB, qB)
		if err != nil {
			t.Fatalf("NewContextWithQuota(qB) = %v", err)
		}
		cB.Close()
		if len(dB.Violations) != 0 {
			t.Fatalf("dB Strict violations: %v", dB.Violations)
		}
	})
}
