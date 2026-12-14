package ui

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
)

type spyPresentationBinder struct {
	mu      sync.Mutex
	pending uint64
	calls   []uint64
	cancels []uint64
}

func (b *spyPresentationBinder) PrepareAcquire(frameID uint64) {
	b.mu.Lock()
	b.pending = frameID
	b.calls = append(b.calls, frameID)
	b.mu.Unlock()
}

func (b *spyPresentationBinder) CancelAcquire(submitID uint64) {
	b.mu.Lock()
	if b.pending == submitID {
		b.pending = 0
	}
	b.cancels = append(b.cancels, submitID)
	b.mu.Unlock()
}

type spyAcquireDevice struct {
	*webgputest.Device
	binder   *spyPresentationBinder
	mu       sync.Mutex
	acquired []uint64
}

func (d *spyAcquireDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	d.binder.mu.Lock()
	id := d.binder.pending
	d.binder.pending = 0
	d.binder.mu.Unlock()
	d.mu.Lock()
	d.acquired = append(d.acquired, id)
	d.mu.Unlock()
	return d.Device.CurrentTexture(s)
}

func (d *spyAcquireDevice) acquiredIDs() []uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.acquired)
}

func (d *spyAcquireDevice) lastAcquiredID() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.acquired) == 0 {
		return 0
	}
	return d.acquired[len(d.acquired)-1]
}

func TestPresentationBinderInlineAndThreadedPropagation(t *testing.T) {
	t.Run("inline executor passes frame generation before acquire and resets on exit", func(t *testing.T) {
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		w := newApp(nil, nil).openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
		enableMetricsForPresentationTest(w)
		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
		w.plat = pw
		var err error
		w.surface, err = backend.newSurface(pw.Target())
		if err != nil {
			t.Fatal(err)
		}
		if err := w.surface.Configure(320, 240); err != nil {
			t.Fatal(err)
		}
		defer w.surface.Close()

		beforeSubmit := currentPresentationSubmitID()
		w.markDirty()
		w.produceFrame(true)
		h := (*platformHandler)(w)
		h.Presented(platform.PresentationFeedback{FrameID: beforeSubmit + 1, PresentedAt: time.Now()})

		binder.mu.Lock()
		defer binder.mu.Unlock()
		acquired := dev.acquiredIDs()
		if frameMetricsEnabled {
			wantID := beforeSubmit + 1
			if !slices.Equal(acquired, []uint64{wantID}) {
				t.Fatalf("acquired frame IDs = %v, want [%d]", acquired, wantID)
			}
			wantCalls := []uint64{wantID}
			if !slices.Equal(binder.calls, wantCalls) {
				t.Fatalf("PrepareAcquire calls = %v, want %v", binder.calls, wantCalls)
			}
			if len(binder.cancels) != 0 {
				t.Fatalf("unexpected CancelAcquire calls = %v", binder.cancels)
			}
		} else {
			if !slices.Equal(acquired, []uint64{0}) {
				t.Fatalf("default build acquired frame IDs = %v, want [0]", acquired)
			}
			if len(binder.calls) != 0 || len(binder.cancels) != 0 {
				t.Fatalf("default build touched binder: calls=%v cancels=%v", binder.calls, binder.cancels)
			}
		}
	})

	t.Run("default build strips surface binder during open and zero-allocates on feedback", func(t *testing.T) {
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		app := newApp(nil, nil)
		app.gpu = backend
		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
		w := newWindowRuntime(app, "w-sanitize", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element { return Div() }))
		enableMetricsForPresentationTest(w)
		app.windows = append(app.windows, w)
		w.plat = pw
		app.beginWindowSurfaceOpen(w, pw.Target())
		if w.surface == nil {
			t.Fatal("expected surface to open")
		}
		defer w.surface.Close()

		w.markDirty()
		w.produceFrame(true)
		h := (*platformHandler)(w)
		fb := platform.PresentationFeedback{FrameID: 1, PresentedAt: time.Now()}
		allocs := testing.AllocsPerRun(50, func() {
			h.Presented(fb)
		})

		binder.mu.Lock()
		calls := slices.Clone(binder.calls)
		cancels := slices.Clone(binder.cancels)
		binder.mu.Unlock()
		if frameMetricsEnabled {
			if len(calls) != 1 || calls[0] == 0 {
				t.Fatalf("metrics build binder calls = %v, want [id]", calls)
			}
		} else {
			if len(calls) != 0 || len(cancels) != 0 {
				t.Fatalf("default build kept binder active: calls=%v cancels=%v", calls, cancels)
			}
			if allocs != 0 {
				t.Fatalf("Presented in default build allocated %.1f allocs/run, want 0", allocs)
			}
		}
	})

	t.Run("threaded executor passes submitID before acquire and handles Presented safely", func(t *testing.T) {
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		app.gpu = backend
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec
		defer exec.shutdown(nil)

		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1, Binder: binder}}
		w := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("box").Size(40)
		}))
		enableMetricsForPresentationTest(w)
		app.windows = append(app.windows, w)
		w.plat = pw
		exec.registerWindow(w, pw.Target())

		beforeSubmit := currentPresentationSubmitID()
		wantGen := w.gen + 1
		w.markDirty()
		w.produceFrame(true)

		waitForCond(t, "threaded frame acquired with binder gen", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= wantGen
		})
		h := (*platformHandler)(w)
		h.Presented(platform.PresentationFeedback{FrameID: beforeSubmit + 1, PresentedAt: time.Now()})

		binder.mu.Lock()
		defer binder.mu.Unlock()
		acquired := dev.acquiredIDs()
		if frameMetricsEnabled {
			wantID := beforeSubmit + 1
			if !slices.Equal(acquired, []uint64{wantID}) {
				t.Fatalf("threaded acquired frame IDs = %v, want [%d]", acquired, wantID)
			}
			wantCalls := []uint64{wantID}
			if !slices.Equal(binder.calls, wantCalls) {
				t.Fatalf("threaded PrepareAcquire calls = %v, want %v", binder.calls, wantCalls)
			}
			if len(binder.cancels) != 0 {
				t.Fatalf("unexpected threaded CancelAcquire calls = %v", binder.cancels)
			}
		} else {
			if !slices.Equal(acquired, []uint64{0}) {
				t.Fatalf("default threaded acquired frame IDs = %v, want [0]", acquired)
			}
			if len(binder.calls) != 0 || len(binder.cancels) != 0 {
				t.Fatalf("default threaded touched binder: calls=%v cancels=%v", binder.calls, binder.cancels)
			}
		}
	})

	t.Run("metrics build skips binder when neither profiler nor present probe is active", func(t *testing.T) {
		t.Setenv("AMBI_PRESENT_PROBE", "")
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		w := newApp(nil, nil).openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
		w.plat = pw
		var err error
		w.surface, err = backend.newSurface(pw.Target())
		if err != nil {
			t.Fatal(err)
		}
		if err := w.surface.Configure(320, 240); err != nil {
			t.Fatal(err)
		}
		defer w.surface.Close()

		w.markDirty()
		w.produceFrame(true)

		binder.mu.Lock()
		defer binder.mu.Unlock()
		if acquired := dev.acquiredIDs(); !slices.Equal(acquired, []uint64{0}) {
			t.Fatalf("unprofiled acquired frame IDs = %v, want [0]", acquired)
		}
		if len(binder.calls) != 0 || len(binder.cancels) != 0 {
			t.Fatalf("unprofiled build touched binder: calls=%v cancels=%v", binder.calls, binder.cancels)
		}
	})
}
