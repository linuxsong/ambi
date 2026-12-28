//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	hrDXGIUnsupported uint32 = 0x887A0004
	hrEFail           uint32 = 0x80004005
)

type feedbackRig struct {
	*fakeSurfaceRig
	mu sync.Mutex

	statsHR     uint32
	stats       dxgiFrameStatistics
	statsCalls  int
	lastCountHR uint32
	lastCount   uint32
	lastCalls   int
	qpcOK       bool
	qpcVal      int64
	qpcCalls    int

	onStats func(call int, sc uintptr, out *dxgiFrameStatistics) uint32
	onLast  func(call int, sc uintptr, out *uint32) uint32
}

func newFeedbackRig() *feedbackRig {
	return &feedbackRig{
		fakeSurfaceRig: newFakeSurfaceRig(),
		qpcOK:          true,
		qpcVal:         10000,
	}
}

func (f *feedbackRig) hooks() *testRuntimeHooks {
	h := f.fakeSurfaceRig.hooks(nil)
	h.getFrameStatistics = func(sc uintptr, out *dxgiFrameStatistics) uint32 {
		f.mu.Lock()
		f.statsCalls++
		call := f.statsCalls
		onStats := f.onStats
		hr := f.statsHR
		st := f.stats
		f.mu.Unlock()
		if onStats != nil {
			return onStats(call, sc, out)
		}
		*out = st
		return hr
	}
	h.getLastPresentCount = func(sc uintptr, out *uint32) uint32 {
		f.mu.Lock()
		f.lastCalls++
		call := f.lastCalls
		onLast := f.onLast
		hr := f.lastCountHR
		cnt := f.lastCount
		f.mu.Unlock()
		if onLast != nil {
			return onLast(call, sc, out)
		}
		*out = cnt
		return hr
	}
	h.queryQPC = func(out *int64) bool {
		f.mu.Lock()
		f.qpcCalls++
		ok := f.qpcOK
		val := f.qpcVal
		f.mu.Unlock()
		if !ok {
			return false
		}
		*out = val
		return true
	}
	return h
}

func openFeedbackTestSurface(t *testing.T, f *feedbackRig, binder *PresentationBinder) (*Device, webgpu.Surface) {
	t.Helper()
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, f.hooks())
	f.attachDevice(dev)
	target := platform.SurfaceTarget{
		Kind:        platform.SurfaceWin32,
		Win32Window: fakeHWND1,
		Binder:      binder,
	}
	surf, err := dev.CreateSurface(target)
	if err != nil {
		t.Fatalf("CreateSurface: %v", err)
	}
	dev.ConfigureSurface(surf, defaultSurfaceCfg(128, 96))
	if ferr := dev.Fault(); ferr != nil {
		t.Fatalf("ConfigureSurface fault: %v", ferr)
	}
	return dev, surf
}

func TestPresentationBinderAtomicContract(t *testing.T) {
	var b *PresentationBinder
	b.PrepareAcquire(1)
	b.CancelAcquire(1)
	b.emit(nil)
	if b.takePendingAndMarkAcquired() != 0 || b.takeAcquired(1) != 0 {
		t.Fatal("nil PresentationBinder must be a safe no-op")
	}
	b.clearAcquired(1)

	b = NewPresentationBinder(nil)
	// PrepareAcquire(0) clears pending binding.
	b.PrepareAcquire(10)
	b.PrepareAcquire(0)
	if got := b.takePendingAndMarkAcquired(); got != 0 {
		t.Fatalf("PrepareAcquire(0) did not clear pending: got %d", got)
	}
	// Stale CancelAcquire(oldID) must never disturb a newer pending/acquired ID.
	b.PrepareAcquire(20)
	b.CancelAcquire(19)
	if got := b.takePendingAndMarkAcquired(); got != 20 {
		t.Fatalf("stale CancelAcquire cleared pending 20: got %d", got)
	}
	b.CancelAcquire(19)
	if got := b.takeAcquired(20); got != 20 {
		t.Fatalf("stale CancelAcquire cleared acquired 20: got %d", got)
	}
	// CancelAcquire(id) after acquire blocks Present from enqueueing a ghost frame.
	b.PrepareAcquire(30)
	if got := b.takePendingAndMarkAcquired(); got != 30 {
		t.Fatalf("expected acquired 30, got %d", got)
	}
	b.CancelAcquire(30)
	if got := b.takeAcquired(30); got != 0 {
		t.Fatalf("CancelAcquire(30) failed to block Present enqueue: got %d", got)
	}
}

func TestPresentationFeedbackNilBinderFastPath(t *testing.T) {
	f := newFeedbackRig()
	dev, surf := openFeedbackTestSurface(t, f, nil)
	defer dev.Close()
	defer dev.ReleaseSurface(surf)

	tex, st := dev.CurrentTexture(surf)
	if st != webgpu.SurfaceStatusOptimal || tex == 0 {
		t.Fatalf("CurrentTexture = (%d, %v)", tex, st)
	}
	if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present = %v", pst)
	}
	dev.PollPresentFeedback(surf)
	dev.PollPresentFeedback(0)
	var nilDev *Device
	nilDev.PollPresentFeedback(surf)

	f.mu.Lock()
	calls := f.statsCalls + f.lastCalls + f.qpcCalls
	f.mu.Unlock()
	if calls != 0 {
		t.Fatalf("nil binder invoked DXGI/QPC feedback calls: %d", calls)
	}
}

func TestPresentationFeedbackDisjointUnsupportedAndDeviceLost(t *testing.T) {
	t.Run("initial_disjoint_does_not_kill_new_frame", func(t *testing.T) {
		f := newFeedbackRig()
		var got []RawPresentFeedback
		binder := NewPresentationBinder(func(fb RawPresentFeedback) { got = append(got, fb) })
		dev, surf := openFeedbackTestSurface(t, f, binder)
		defer dev.Close()
		defer dev.ReleaseSurface(surf)

		// Frame 1 enqueues with PresentCount=1.
		f.mu.Lock()
		f.lastCount = 1
		f.mu.Unlock()
		binder.PrepareAcquire(1)
		if _, st := dev.CurrentTexture(surf); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("CurrentTexture 1 = %v", st)
		}
		if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present 1 = %v", pst)
		}

		// Frame 2: GetFrameStatistics returns DISJOINT during Present; old frame 1
		// drains as Disjoint, while newly enqueued frame 2 stays tracked and settles cleanly.
		f.mu.Lock()
		f.statsHR = dxgiErrorFrameStatisticsDisjoint
		f.lastCount = 2
		f.mu.Unlock()
		binder.PrepareAcquire(2)
		// CurrentTexture polls frame 1 -> DISJOINT.
		if _, st := dev.CurrentTexture(surf); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("CurrentTexture 2 = %v", st)
		}
		if len(got) != 1 || got[0].SubmitID != 1 || !got[0].Disjoint || got[0].SyncQPC != 0 {
			t.Fatalf("frame 1 disjoint = %+v", got)
		}
		// Present 2 enqueues frame 2, then stats recover on PollPresentFeedback.
		if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present 2 = %v", pst)
		}
		if dev.Fault() != nil || dev.DeviceLost() {
			t.Fatalf("DISJOINT poisoned device: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
		}
		f.mu.Lock()
		f.statsHR = 0
		f.stats = dxgiFrameStatistics{PresentCount: 2, SyncQPCTime: 12345}
		f.qpcVal = 12400
		f.mu.Unlock()
		dev.PollPresentFeedback(surf)
		if len(got) != 2 || got[1].SubmitID != 2 || got[1].Disjoint || got[1].SyncQPC != 12345 || got[1].QPCNow != 12400 {
			t.Fatalf("frame 2 recovery = %+v", got)
		}
	})

	t.Run("unsupported_and_efail_do_not_poison_fault", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			hr   uint32
		}{
			{"unsupported", hrDXGIUnsupported},
			{"e_fail", hrEFail},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newFeedbackRig()
				var got []RawPresentFeedback
				binder := NewPresentationBinder(func(fb RawPresentFeedback) { got = append(got, fb) })
				dev, surf := openFeedbackTestSurface(t, f, binder)
				defer dev.Close()
				defer dev.ReleaseSurface(surf)

				f.lastCount = 7
				binder.PrepareAcquire(70)
				_, _ = dev.CurrentTexture(surf)
				if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
					t.Fatalf("Present = %v", pst)
				}
				f.mu.Lock()
				f.statsHR = tc.hr
				f.qpcOK = false
				f.mu.Unlock()
				dev.PollPresentFeedback(surf)
				if dev.Fault() != nil || dev.DeviceLost() {
					t.Fatalf("%s poisoned device: fault=%v", tc.name, dev.Fault())
				}
				if len(got) != 1 || got[0].SubmitID != 70 || !got[0].Disjoint || got[0].SyncQPC != 0 || got[0].QPCNow != 0 {
					t.Fatalf("%s feedback = %+v", tc.name, got)
				}
			})
		}
	})

	t.Run("get_last_present_count_non_lost_error", func(t *testing.T) {
		f := newFeedbackRig()
		var got []RawPresentFeedback
		binder := NewPresentationBinder(func(fb RawPresentFeedback) { got = append(got, fb) })
		dev, surf := openFeedbackTestSurface(t, f, binder)
		defer dev.Close()
		defer dev.ReleaseSurface(surf)

		f.lastCountHR = hrEFail
		binder.PrepareAcquire(88)
		_, _ = dev.CurrentTexture(surf)
		if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present = %v", pst)
		}
		if dev.Fault() != nil || dev.DeviceLost() {
			t.Fatalf("GetLastPresentCount E_FAIL poisoned device: %v", dev.Fault())
		}
		if len(got) != 1 || got[0].SubmitID != 88 || !got[0].Disjoint || got[0].PresentCount != 0 || got[0].SyncQPC != 0 {
			t.Fatalf("GetLastPresentCount error feedback = %+v", got)
		}
	})

	t.Run("device_lost_in_stats_and_last_count", func(t *testing.T) {
		f1 := newFeedbackRig()
		binder1 := NewPresentationBinder(nil)
		dev1, surf1 := openFeedbackTestSurface(t, f1, binder1)
		f1.lastCount = 1
		binder1.PrepareAcquire(1)
		_, _ = dev1.CurrentTexture(surf1)
		_ = dev1.Present(surf1)
		f1.mu.Lock()
		f1.statsHR = dxgiErrorDeviceRemoved
		f1.mu.Unlock()
		dev1.PollPresentFeedback(surf1)
		if !dev1.DeviceLost() {
			t.Fatal("expected DeviceLost from GetFrameStatistics DXGI_ERROR_DEVICE_REMOVED")
		}
		dev1.ReleaseSurface(surf1)
		dev1.Close()

		f2 := newFeedbackRig()
		binder2 := NewPresentationBinder(nil)
		dev2, surf2 := openFeedbackTestSurface(t, f2, binder2)
		f2.lastCountHR = dxgiErrorDeviceRemoved
		binder2.PrepareAcquire(2)
		_, _ = dev2.CurrentTexture(surf2)
		if pst := dev2.Present(surf2); pst != webgpu.SurfaceStatusLost {
			t.Fatalf("Present with DEVICE_REMOVED in GetLastPresentCount = %v, want Lost", pst)
		}
		if !dev2.DeviceLost() {
			t.Fatal("expected DeviceLost from GetLastPresentCount DXGI_ERROR_DEVICE_REMOVED")
		}
		dev2.ReleaseSurface(surf2)
		dev2.Close()

		// Also cover DEVICE_REMOVED during Present1 post-frame stats poll.
		f3 := newFeedbackRig()
		binder3 := NewPresentationBinder(nil)
		dev3, surf3 := openFeedbackTestSurface(t, f3, binder3)
		f3.lastCount = 1
		binder3.PrepareAcquire(3)
		_, _ = dev3.CurrentTexture(surf3)
		_ = dev3.Present(surf3)
		f3.mu.Lock()
		f3.statsHR = dxgiErrorDeviceRemoved
		f3.mu.Unlock()
		binder3.PrepareAcquire(4)
		if _, st := dev3.CurrentTexture(surf3); st != webgpu.SurfaceStatusLost {
			t.Fatalf("CurrentTexture with DEVICE_REMOVED stats = %v, want Lost", st)
		}
		dev3.ReleaseSurface(surf3)
		dev3.Close()

		// Cover DEVICE_REMOVED in collectPostPresentFeedbackLocked (during Present).
		f4 := newFeedbackRig()
		binder4 := NewPresentationBinder(nil)
		dev4, surf4 := openFeedbackTestSurface(t, f4, binder4)
		f4.lastCount = 1
		binder4.PrepareAcquire(5)
		_, _ = dev4.CurrentTexture(surf4)
		_ = dev4.Present(surf4)
		binder4.PrepareAcquire(6)
		if _, st := dev4.CurrentTexture(surf4); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("CurrentTexture(6) = %v", st)
		}
		f4.mu.Lock()
		f4.statsHR = dxgiErrorDeviceRemoved
		f4.mu.Unlock()
		if pst := dev4.Present(surf4); pst != webgpu.SurfaceStatusLost {
			t.Fatalf("Present with DEVICE_REMOVED post-present stats = %v, want Lost", pst)
		}
		dev4.ReleaseSurface(surf4)
		dev4.Close()

		// Cover reentrant UnconfigureSurface during Present's GetLastPresentCount,
		// queryQPC failure on GetLastPresentCount, and 8-slot tracker eviction during Present.
		f5 := newFeedbackRig()
		var got5 []RawPresentFeedback
		binder5 := NewPresentationBinder(func(fb RawPresentFeedback) { got5 = append(got5, fb) })
		dev5, surf5 := openFeedbackTestSurface(t, f5, binder5)
		f5.stats = dxgiFrameStatistics{PresentCount: 0, SyncQPCTime: 0}
		for i := range presentTrackerCap + 1 {
			f5.mu.Lock()
			f5.lastCount = uint32(i + 1)
			f5.qpcOK = i != 0
			f5.mu.Unlock()
			binder5.PrepareAcquire(uint64(100 + i))
			if _, st := dev5.CurrentTexture(surf5); st != webgpu.SurfaceStatusOptimal {
				t.Fatalf("evict loop CurrentTexture(%d) = %v", i, st)
			}
			if pst := dev5.Present(surf5); pst != webgpu.SurfaceStatusOptimal {
				t.Fatalf("evict loop Present(%d) = %v", i, pst)
			}
		}
		if len(got5) == 0 || !got5[0].Disjoint {
			t.Fatalf("expected Disjoint eviction from Present loop, got %+v", got5)
		}
		// Present with submitID == 0 while tracker is non-empty settles without enqueueing.
		if _, st := dev5.CurrentTexture(surf5); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("submitID=0 CurrentTexture = %v", st)
		}
		if pst := dev5.Present(surf5); pst != webgpu.SurfaceStatusOptimal {
			t.Fatalf("submitID=0 Present = %v", pst)
		}
		// Reentrant UnconfigureSurface during GetLastPresentCount drops stale enqueue.
		f5.onLast = func(_ int, _ uintptr, out *uint32) uint32 {
			dev5.UnconfigureSurface(surf5)
			*out = 99
			return 0
		}
		binder5.PrepareAcquire(999)
		if _, st := dev5.CurrentTexture(surf5); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("reentrant lastCount CurrentTexture = %v", st)
		}
		if pst := dev5.Present(surf5); pst != webgpu.SurfaceStatusOptimal {
			t.Fatalf("reentrant lastCount Present = %v", pst)
		}
		dev5.ReleaseSurface(surf5)
		dev5.Close()
	})
}

func TestPresentationFeedbackLifecycleSkipOccludedAndResize(t *testing.T) {
	f := newFeedbackRig()
	var got []RawPresentFeedback
	binder := NewPresentationBinder(func(fb RawPresentFeedback) { got = append(got, fb) })
	dev, surf := openFeedbackTestSurface(t, f, binder)
	defer dev.Close()
	defer dev.ReleaseSurface(surf)

	// Skip Present via ReleaseTexture must clear acquired binding without enqueueing.
	binder.PrepareAcquire(10)
	tex, st := dev.CurrentTexture(surf)
	if st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("CurrentTexture = %v", st)
	}
	dev.ReleaseTexture(tex)
	if gotID := binder.takeAcquired(10); gotID != 0 {
		t.Fatalf("ReleaseTexture did not clear acquiredSubmitID: %d", gotID)
	}

	// Present returning Occluded must not enqueue; clear occluded via TEST probe
	// before testing Present returning Outdated.
	f.onPresent = func(_ uintptr, _, _ uint32, _ *dxgiPresentParameters) uint32 { return dxgiStatusOccluded }
	binder.PrepareAcquire(11)
	if _, st := dev.CurrentTexture(surf); st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("pre-occluded CurrentTexture = %v", st)
	}
	if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOccluded {
		t.Fatalf("expected Occluded, got %v", pst)
	}
	f.onPresent = func(_ uintptr, syncInterval, flags uint32, _ *dxgiPresentParameters) uint32 {
		if flags == dxgiPresentTest && syncInterval == 0 {
			return 0
		}
		return hrDXGIInvalid
	}
	binder.PrepareAcquire(12)
	if _, st := dev.CurrentTexture(surf); st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("post-occluded probe CurrentTexture = %v, want Optimal", st)
	}
	if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOutdated {
		t.Fatalf("expected Outdated, got %v", pst)
	}
	f.onPresent = nil
	dev.ConfigureSurface(surf, defaultSurfaceCfg(160, 120))

	// ResizeBuffers must advance configGen and clear pending tracker entries.
	f.lastCount = 1
	binder.PrepareAcquire(20)
	_, _ = dev.CurrentTexture(surf)
	if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present before resize = %v", pst)
	}
	dev.mu.Lock()
	s, _ := dev.lookupSurfaceLocked(surf)
	genBefore := s.configGen
	countBefore := s.tracker.count
	dev.mu.Unlock()
	if countBefore != 1 {
		t.Fatalf("expected 1 tracked frame before resize, got %d", countBefore)
	}
	dev.ConfigureSurface(surf, defaultSurfaceCfg(192, 144))
	dev.mu.Lock()
	genAfter := s.configGen
	countAfter := s.tracker.count
	dev.mu.Unlock()
	if genAfter <= genBefore || countAfter != 0 {
		t.Fatalf("ResizeBuffers did not advance configGen/clear tracker: gen %d->%d count=%d", genBefore, genAfter, countAfter)
	}

	// Reentrant UnconfigureSurface during off-lock GetFrameStatistics drops stale sample.
	f.lastCount = 5
	binder.PrepareAcquire(30)
	_, _ = dev.CurrentTexture(surf)
	_ = dev.Present(surf)
	f.onStats = func(_ int, _ uintptr, out *dxgiFrameStatistics) uint32 {
		dev.UnconfigureSurface(surf)
		*out = dxgiFrameStatistics{PresentCount: 5, SyncQPCTime: 5000}
		return 0
	}
	dev.PollPresentFeedback(surf)
	f.onStats = nil
	if len(got) != 0 {
		t.Fatalf("stale sample leaked across reentrant UnconfigureSurface: %+v", got)
	}
}

func TestPresentationFeedbackReentryZeroDeadlockAndZeroAllocs(t *testing.T) {
	t.Run("reenter_close_configure_and_poll_no_deadlock", func(t *testing.T) {
		f := newFeedbackRig()
		var dev *Device
		var surf webgpu.Surface
		var reentered atomic.Bool
		var got []RawPresentFeedback
		binder := NewPresentationBinder(func(fb RawPresentFeedback) {
			got = append(got, fb)
			if reentered.CompareAndSwap(false, true) {
				dev.PollPresentFeedback(surf)
				dev.ConfigureSurface(surf, defaultSurfaceCfg(160, 120))
				dev.Close()
			}
		})
		dev, surf = openFeedbackTestSurface(t, f, binder)

		f.lastCount = 1
		binder.PrepareAcquire(55)
		_, _ = dev.CurrentTexture(surf)
		if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present = %v", pst)
		}
		f.mu.Lock()
		f.stats = dxgiFrameStatistics{PresentCount: 1, SyncQPCTime: 9000}
		f.qpcVal = 9100
		f.mu.Unlock()
		dev.PollPresentFeedback(surf)
		if !reentered.Load() || len(got) != 1 || got[0].SubmitID != 55 {
			t.Fatalf("expected single reentrant callback for frame 55, reentered=%v got=%+v", reentered.Load(), got)
		}
	})

	t.Run("present_and_poll_zero_allocs", func(t *testing.T) {
		f := newFeedbackRig()
		var counter uint32
		f.onLast = func(_ int, _ uintptr, out *uint32) uint32 {
			counter++
			*out = counter
			return 0
		}
		f.onStats = func(_ int, _ uintptr, out *dxgiFrameStatistics) uint32 {
			*out = dxgiFrameStatistics{PresentCount: counter, SyncQPCTime: 10000 + int64(counter)}
			return 0
		}
		var lastFB RawPresentFeedback
		binder := NewPresentationBinder(func(fb RawPresentFeedback) { lastFB = fb })
		dev, surf := openFeedbackTestSurface(t, f, binder)
		defer dev.Close()
		defer dev.ReleaseSurface(surf)

		// Warm up once.
		binder.PrepareAcquire(1)
		tex, st := dev.CurrentTexture(surf)
		if st != webgpu.SurfaceStatusOptimal || tex == 0 {
			t.Fatalf("warmup CurrentTexture = (%d, %v)", tex, st)
		}
		_ = dev.Present(surf)
		dev.PollPresentFeedback(surf)

		pollAllocs := testing.AllocsPerRun(50, func() {
			dev.PollPresentFeedback(surf)
		})
		if testing.CoverMode() == "" && pollAllocs != 0 {
			t.Fatalf("PollPresentFeedback allocs/run = %v, want 0", pollAllocs)
		}
		// Measure Stage 3B feedback collection and emission directly with zero
		// allocations; Present itself inherits Stage 3A's completedCOMs slice.
		prevProcs := runtime.GOMAXPROCS(1)
		defer runtime.GOMAXPROCS(prevProcs)
		var frameID uint64 = 10
		var m0, m1 runtime.MemStats
		var fbAllocs, presentAllocs, nilPresentAllocs uint64
		var settled [presentTrackerCap]RawPresentFeedback

		// Baseline: nil-binder Present across 50 frames (Stage 3A).
		devNil, surfNil := openFeedbackTestSurface(t, newFeedbackRig(), nil)
		for range 50 {
			_, st := devNil.CurrentTexture(surfNil)
			if st != webgpu.SurfaceStatusOptimal {
				t.Fatalf("nil CurrentTexture = %v", st)
			}
			runtime.ReadMemStats(&m0)
			pst := devNil.Present(surfNil)
			runtime.ReadMemStats(&m1)
			if pst != webgpu.SurfaceStatusOptimal {
				t.Fatalf("nil Present = %v", pst)
			}
			nilPresentAllocs += m1.Mallocs - m0.Mallocs
		}
		devNil.ReleaseSurface(surfNil)
		devNil.Close()

		// Direct Stage 3B post-present feedback path across 50 frames.
		dev.mu.Lock()
		s, _ := dev.lookupSurfaceLocked(surf)
		b := s.bundle
		myGen := s.configGen
		s.dxgiInFlight = true
		dev.mu.Unlock()
		for range 50 {
			frameID++
			runtime.ReadMemStats(&m0)
			dev.mu.Lock()
			st, n := dev.collectPostPresentFeedbackLocked(s, b, myGen, frameID, &settled)
			dev.mu.Unlock()
			binder.emit(settled[:n])
			runtime.ReadMemStats(&m1)
			if st != webgpu.SurfaceStatusOptimal {
				t.Fatalf("collectPostPresentFeedbackLocked = %v", st)
			}
			fbAllocs += m1.Mallocs - m0.Mallocs
		}
		dev.mu.Lock()
		s.dxgiInFlight = false
		dev.mu.Unlock()

		// Full Present with binder across 50 frames (delta over Stage 3A baseline).
		for range 50 {
			frameID++
			binder.PrepareAcquire(frameID)
			_, st := dev.CurrentTexture(surf)
			if st != webgpu.SurfaceStatusOptimal {
				t.Fatalf("CurrentTexture = %v", st)
			}
			runtime.ReadMemStats(&m0)
			pst := dev.Present(surf)
			runtime.ReadMemStats(&m1)
			if pst != webgpu.SurfaceStatusOptimal {
				t.Fatalf("Present = %v", pst)
			}
			presentAllocs += m1.Mallocs - m0.Mallocs
		}
		if testing.CoverMode() == "" && fbAllocs != 0 {
			t.Fatalf("Stage 3B feedback collect+emit allocated %d times across 50 frames, want 0", fbAllocs)
		}
		if testing.CoverMode() == "" && presentAllocs > nilPresentAllocs {
			t.Fatalf("Present with binder allocated %d > nil-binder baseline %d across 50 frames", presentAllocs, nilPresentAllocs)
		}
		if lastFB.SubmitID == 0 {
			t.Fatal("expected presentation feedback samples during zero-alloc loop")
		}
		t.Logf("feedback zero-alloc check: pollAllocs=%v fbAllocs=%d presentAllocs=%d nilPresentAllocs=%d (coverMode=%q)",
			pollAllocs, fbAllocs, presentAllocs, nilPresentAllocs, testing.CoverMode())
	})
}

func TestPresentationFeedbackRealWindowSmoke(t *testing.T) {
	win, target := newRealTestWindow(t, 128, 96, false)
	var mu sync.Mutex
	var samples []RawPresentFeedback
	binder := NewPresentationBinder(func(fb RawPresentFeedback) {
		mu.Lock()
		samples = append(samples, fb)
		mu.Unlock()
	})
	target.Binder = binder

	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
	surf, err := dev.CreateSurface(target)
	if err != nil {
		t.Fatalf("CreateSurface: %v", err)
	}
	cw, ch := win.clientSize()
	swapchainEverCreated.Store(true)
	dev.ConfigureSurface(surf, defaultSurfaceCfg(cw, ch))
	for i := range 10 {
		binder.PrepareAcquire(uint64(i + 1))
		if st := clearAndPresentFrame(t, dev, surf, 0.1, float64(i)/10, 0.6); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("frame %d Present = %v", i+1, st)
		}
		win.pump()
	}
	dev.PollPresentFeedback(surf)
	dev.ReleaseSurface(surf)
	dev.Close()

	mu.Lock()
	got := append([]RawPresentFeedback(nil), samples...)
	mu.Unlock()
	valid, disjoint := 0, 0
	for _, s := range got {
		if s.Disjoint {
			disjoint++
			if s.SyncQPC != 0 {
				t.Fatalf("disjoint sample carried non-zero SyncQPC: %+v", s)
			}
			continue
		}
		valid++
		if s.SyncQPC <= 0 || s.QPCNow <= 0 {
			t.Fatalf("valid sample carried non-positive timestamps: %+v", s)
		}
	}
	t.Logf("d3d11native real-window smoke: settled=%d valid=%d disjoint=%d", len(got), valid, disjoint)
}
