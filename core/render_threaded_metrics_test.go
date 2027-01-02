//go:build ambi_metrics && !wasm && !android && !ios

package core

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/idleprobe"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type measuredThreadedFakeSurface struct {
	*threadedFakeSurface
	mu               sync.Mutex
	onRenderMeasured func(sc *scene.Scene, raster scene.GlyphRasterizer, timing *gpu.RenderTiming) error
	measuredCalls    int
}

func (s *measuredThreadedFakeSurface) RenderMeasured(sc *scene.Scene, raster scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
	s.valMu.Lock()
	v := s.nextValid
	s.nextValid = nil
	check := s.callValidInRnd
	s.valMu.Unlock()
	if check && v != nil {
		s.valMu.Lock()
		s.validCalls++
		s.valMu.Unlock()
		if !v() {
			return gpu.ErrRevoked
		}
	}
	s.mu.Lock()
	s.measuredCalls++
	cb := s.onRenderMeasured
	s.mu.Unlock()
	if cb != nil {
		return cb(sc, raster, timing)
	}
	timing.Acquire = time.Millisecond
	timing.PresentReturned = time.Now()
	return s.fakeRenderSurface.Render(sc, raster)
}

type measuredThreadedGPUBackend struct {
	mu       sync.Mutex
	surfaces []*measuredThreadedFakeSurface
	setup    func(seq int, s *measuredThreadedFakeSurface) error
}

func (b *measuredThreadedGPUBackend) newSurface(platform.SurfaceTarget) (renderSurface, error) {
	b.mu.Lock()
	seq := len(b.surfaces) + 1
	s := &measuredThreadedFakeSurface{
		threadedFakeSurface: newThreadedFakeSurface(nil),
	}
	b.surfaces = append(b.surfaces, s)
	setup := b.setup
	b.mu.Unlock()
	if setup != nil {
		if err := setup(seq, s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (b *measuredThreadedGPUBackend) close() {}

func TestThreadedRendererMetricsAndPresentationFeedback(t *testing.T) {
	plat := newThreadedFakePlatform()
	var tw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := &fakeRealWindow{
			plat:   plat.fakeRealPlatform,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
			target: platform.SurfaceTarget{Binder: fakeBinder{}},
		}
		tw = &threadedFakeWindow{fakeRealWindow: fw}
		return tw, nil
	}

	var renderCount atomic.Int32
	earlyBlock := make(chan struct{})
	earlyRendered := make(chan uint64, 1)
	gpuBE := &measuredThreadedGPUBackend{
		setup: func(_ int, s *measuredThreadedFakeSurface) error {
			s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
				n := renderCount.Add(1)
				timing.Acquire = 2 * time.Millisecond
				timing.PresentReturned = time.Now()
				s.fakeRenderSurface.mu.Lock()
				id := s.fakeRenderSurface.lastSubID
				s.fakeRenderSurface.mu.Unlock()
				if n == 2 {
					earlyRendered <- id
					<-earlyBlock
				}
				return nil
			}
			return nil
		},
	}

	app := NewApp()
	var frames []frameMetrics
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		tick := NewState(0)
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			return Div().Style(NewStyle().Width(200).Height(120).Build())
		}))
		if err != nil {
			return err
		}
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
		rec := w.enableMetrics()

		// Frame 1: late presentation feedback arrives after render receipt.
		in1 := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-5 * time.Millisecond), wait: time.Millisecond, hasWait: true}
		w.metrics.committedInput.add(&in1)
		sig1 := time.Now().Add(-2 * time.Millisecond)
		tw.h.Frame(platform.FrameInfo{Signal: sig1, Interval: 16667 * time.Microsecond})
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.presentedFrames == 1 })
		if w.metrics.stagedCount != 1 {
			t.Fatalf("stagedCount before late feedback = %d, want 1", w.metrics.stagedCount)
		}
		id1 := w.host.nextSubID
		if id1 == 0 {
			t.Fatal("threaded presentation did not update nextSubID")
		}
		deliverFakePresented(tw.fakeRealWindow, platform.PresentationFeedback{
			FrameID:     id1,
			PresentedAt: time.Now().Add(4 * time.Millisecond),
		})
		if w.metrics.stagedCount != 0 {
			t.Fatalf("stagedCount after late feedback = %d, want 0", w.metrics.stagedCount)
		}

		// Frame 2: early presentation feedback arrives BEFORE render receipt drains.
		tick.Set(1)
		in2 := inputSample{active: true, discrete: false, events: 2, at: time.Now().Add(-5 * time.Millisecond), wait: time.Millisecond, hasWait: true}
		w.metrics.committedInput.add(&in2)
		sig2 := time.Now().Add(-2 * time.Millisecond)
		tw.h.Frame(platform.FrameInfo{Signal: sig2})
		id2 := <-earlyRendered
		if id2 <= id1 {
			t.Fatalf("frame2 ID = %d, want > %d", id2, id1)
		}
		deliverFakePresented(tw.fakeRealWindow, platform.PresentationFeedback{
			FrameID:     id2,
			PresentedAt: time.Now().Add(6 * time.Millisecond),
		})
		close(earlyBlock)
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.presentedFrames == 2 })
		if w.metrics.stagedCount != 0 {
			t.Fatalf("stagedCount after early feedback match = %d, want 0", w.metrics.stagedCount)
		}

		frames = rec.Drain()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("recorded frames = %d, want 2", len(frames))
	}
	for i, f := range frames {
		if f.NoFeedback || !f.HasLatency || !f.HasGlassLatency || !f.HasQueueLatency {
			t.Fatalf("frame[%d] missing latency/feedback: %+v", i, f)
		}
		if f.Phases[metricPhaseAcquire] < 2*time.Millisecond {
			t.Fatalf("frame[%d] acquire = %v, want >= 2ms", i, f.Phases[metricPhaseAcquire])
		}
	}
	if !frames[0].Input.HasDiscreteGlass || frames[0].Input.Events != 1 {
		t.Fatalf("frame[0] discrete input mismatch: %+v", frames[0].Input)
	}
	if !frames[1].Input.HasContinuousGlass || frames[1].Input.Events != 2 {
		t.Fatalf("frame[1] continuous input mismatch: %+v", frames[1].Input)
	}
}

func TestThreadedRendererSyncResizeMetricsSettlement(t *testing.T) {
	plat := newThreadedFakePlatform()
	var tw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := &fakeRealWindow{
			plat:   plat.fakeRealPlatform,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
		}
		tw = &threadedFakeWindow{fakeRealWindow: fw}
		return tw, nil
	}

	var failNext atomic.Bool
	gpuBE := &measuredThreadedGPUBackend{
		setup: func(_ int, s *measuredThreadedFakeSurface) error {
			s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
				timing.Acquire = time.Millisecond
				if failNext.Load() {
					return gpu.ErrSkipped
				}
				timing.PresentReturned = time.Now()
				return nil
			}
			return nil
		},
	}

	app := NewApp()
	var frames []frameMetrics
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		tick := NewState(0)
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			return Div().Style(NewStyle().Width(200).Height(120).Build())
		}))
		if err != nil {
			return err
		}
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
		rec := w.enableMetrics()

		// 1. SyncResize receipt arrives synchronously inside waitSyncResize -> settles s.cur directly.
		tw.h.Frame(platform.FrameInfo{
			Signal:     time.Now().Add(-time.Millisecond),
			Interval:   200 * time.Millisecond,
			SyncResize: true,
		})
		if w.host.presentedFrames != 1 || w.metrics.stagedCount != 0 {
			t.Fatalf("SyncResize success state: presented=%d staged=%d", w.host.presentedFrames, w.metrics.stagedCount)
		}

		// 2. SyncResize render failure inside waitSyncResize -> settles s.cur unpresented & returns input.
		failNext.Store(true)
		tick.Set(1)
		inFail := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-4 * time.Millisecond), wait: time.Millisecond, hasWait: true}
		w.metrics.committedInput.add(&inFail)
		tw.h.Frame(platform.FrameInfo{
			Signal:     time.Now(),
			Interval:   200 * time.Millisecond,
			SyncResize: true,
		})
		if w.metrics.committedInput.Events != 1 {
			t.Fatalf("SyncResize failure did not return committedInput: %+v", w.metrics.committedInput)
		}

		// 3. Subsequent SyncResize succeeds and absorbs the returned input.
		failNext.Store(false)
		tw.h.Frame(platform.FrameInfo{
			Signal:     time.Now(),
			Interval:   200 * time.Millisecond,
			SyncResize: true,
		})
		if w.metrics.committedInput.Events != 0 || w.host.presentedFrames != 2 {
			t.Fatalf("post-retry SyncResize state: committed=%d presented=%d", w.metrics.committedInput.Events, w.host.presentedFrames)
		}
		frames = rec.Drain()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("SyncResize frames = %d, want 3", len(frames))
	}
	if !frames[0].HasLatency || frames[0].Phases[metricPhaseAcquire] < time.Millisecond {
		t.Fatalf("SyncResize frame[0] missing timing/latency: %+v", frames[0])
	}
	if frames[1].HasLatency || frames[1].Input.Events != 0 {
		t.Fatalf("SyncResize failed frame[1] should not retain latency or input: %+v", frames[1])
	}
	if !frames[2].HasLatency || frames[2].Input.Events != 1 || !frames[2].Input.HasDiscrete {
		t.Fatalf("SyncResize retry frame[2] did not inherit returned input: %+v", frames[2])
	}
}

func TestThreadedRendererUnpresentedAndOrphanedMetrics(t *testing.T) {
	t.Run("replaced_pending_merges_input_and_failed_receipt_returns_input", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var tw *threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{
				plat:   plat.fakeRealPlatform,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
			}
			tw = &threadedFakeWindow{fakeRealWindow: fw}
			return tw, nil
		}

		frame1Entered := make(chan struct{})
		releaseFrame1 := make(chan struct{})
		var callNum atomic.Int32
		gpuBE := &measuredThreadedGPUBackend{
			setup: func(_ int, s *measuredThreadedFakeSurface) error {
				s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
					switch callNum.Add(1) {
					case 1:
						close(frame1Entered)
						<-releaseFrame1
						timing.PresentReturned = time.Now()
						return nil
					case 2:
						timing.Acquire = 500 * time.Microsecond
						return gpu.ErrSkipped
					default:
						timing.PresentReturned = time.Now()
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		var frames []frameMetrics
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			tick := NewState(0)
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Div().Style(NewStyle().Width(200).Height(120).Build())
			}))
			if err != nil {
				return err
			}
			plat.drainUntil(t, 2*time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
			rec := w.enableMetrics()

			// Frame 1 enters render thread and blocks.
			tw.h.Frame(platform.FrameInfo{Signal: time.Now()})
			<-frame1Entered

			// Frame 2 sits in slot.pending carrying discrete input.
			tick.Set(1)
			in2 := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-6 * time.Millisecond), wait: time.Millisecond, hasWait: true}
			w.metrics.committedInput.add(&in2)
			tw.h.Frame(platform.FrameInfo{Signal: time.Now()})

			// Frame 3 replaces Frame 2 in slot.pending -> Frame 2's input merges into Frame 3.
			tick.Set(2)
			tw.h.Frame(platform.FrameInfo{Signal: time.Now()})

			// Release Frame 1; Frame 3 runs next and returns ErrSkipped -> returns merged input to committedInput.
			close(releaseFrame1)
			plat.drainUntil(t, 2*time.Second, func() bool {
				return w.host.presentedFrames == 1 && w.host.lastAckedGen == w.host.submittedGen && w.metrics.stagedCount == 0
			})
			if w.metrics.committedInput.Events != 1 {
				t.Fatalf("failed threaded receipt did not return merged input: %+v", w.metrics.committedInput)
			}

			// Frame 4 presents and absorbs the returned input.
			tw.h.Frame(platform.FrameInfo{Signal: time.Now()})
			plat.drainUntil(t, 2*time.Second, func() bool {
				return w.host.presentedFrames == 2 && w.metrics.stagedCount == 0
			})
			frames = rec.Drain()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if len(frames) != 4 {
			t.Fatalf("frames = %d, want 4", len(frames))
		}
		// Frame 2 (index 1) was replaced; Frame 3 (index 2) failed with ErrSkipped; Frame 4 (index 3) presented input.
		if frames[1].Input.Events != 0 || frames[2].Input.Events != 0 {
			t.Fatalf("unpresented frames kept inputs: f1=%+v f2=%+v", frames[1].Input, frames[2].Input)
		}
		if frames[3].Input.Events != 1 || !frames[3].Input.HasDiscrete {
			t.Fatalf("final presented frame missing returned input: %+v", frames[3].Input)
		}
	})

	t.Run("orphan_executor_and_staged_overflow_and_close_paths", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var tw *threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{
				plat:   plat.fakeRealPlatform,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
			}
			tw = &threadedFakeWindow{fakeRealWindow: fw}
			return tw, nil
		}

		stuckEntered := make(chan struct{})
		releaseStuck := make(chan struct{})
		t.Cleanup(func() { close(releaseStuck) })

		gpuBE := &measuredThreadedGPUBackend{
			setup: func(_ int, s *measuredThreadedFakeSurface) error {
				s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, _ *gpu.RenderTiming) error {
					close(stuckEntered)
					<-releaseStuck
					return nil
				}
				return nil
			},
		}

		app := NewApp()
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			tick := NewState(0)
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Div().Style(NewStyle().Width(200).Height(120).Build())
			}))
			if err != nil {
				return err
			}
			plat.drainUntil(t, 2*time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
			exec := requireThreadedExec(t, a.host.Load())
			exec.fallbackTimeout = 30 * time.Millisecond
			rec := w.enableMetrics()

			// Frame 1 blocks in-flight; Frame 2 sits in pending.
			in1 := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-3 * time.Millisecond)}
			w.metrics.committedInput.add(&in1)
			tw.h.Frame(platform.FrameInfo{Signal: time.Now()})
			<-stuckEntered

			tick.Set(1)
			tw.h.Frame(platform.FrameInfo{Signal: time.Now()})

			// Inject a synthetic stale receipt into exec.receipts to cover staleReceipt abandonment too.
			staleID := nextPresentationSubmitID()
			w.metricManagedFrameBegin(time.Now(), 0)
			_ = w.metricFrameBegin(false)
			w.metricFrameCommit(true)
			_ = w.metricPrepareAsyncSubmit(staleID, false)
			w.metricManagedFrameEnd()
			exec.mu.Lock()
			exec.receipts = append(exec.receipts, renderReceipt{
				kind:    receiptFramePresented,
				wh:      w.host,
				frameID: staleID,
			})
			exec.mu.Unlock()

			// Fallback times out -> orphanThreadedExecutor settles in-flight, pending, and stale receipts.
			a.host.Load().fallbackToInline()
			if w.metrics.stagedCount != 0 {
				t.Fatalf("stagedCount after orphanThreadedExecutor = %d, want 0", w.metrics.stagedCount)
			}
			if w.metrics.committedInput.Events != 1 {
				t.Fatalf("orphaned frame input not returned: %+v", w.metrics.committedInput)
			}
			_ = rec.Drain()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
	})

	t.Run("staged_unready_overflow_uncommitted_return_and_closing_async_flush", func(t *testing.T) {
		hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         NewApp(),
			Root:        Div().Style(NewStyle().Width(100).Height(80).Build()),
			Width:       100,
			Height:      80,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		defer hc.Close()
		w := hc.win
		rec := w.enableMetrics()

		// Zero/unknown frameID no-op guards.
		w.metricAsyncFramePresented(0, renderMetricsReceipt{})
		w.metricAsyncFramePresented(999999, renderMetricsReceipt{})
		w.metricAsyncFrameUnpresented(0, renderMetricsReceipt{}, false)
		w.metricAsyncFrameUnpresented(999999, renderMetricsReceipt{}, false)

		// Uncommitted unready entry returns input to pending.Input on unpresented receipt.
		inUncommitted := inputSample{active: true, discrete: true, events: 1, at: time.Now()}
		w.metrics.pending.Input.add(&inUncommitted)
		uncommID := nextPresentationSubmitID()
		w.metricManagedFrameBegin(time.Now(), 0)
		_ = w.metricFrameBegin(false)
		// Deliberately skip metricFrameCommit so m.Committed == false.
		_ = w.metricPrepareAsyncSubmit(uncommID, false)
		w.metricManagedFrameEnd()
		w.metricAsyncFrameUnpresented(uncommID, renderMetricsReceipt{}, false)
		if w.metrics.pending.Input.Events != 1 {
			t.Fatalf("uncommitted unready frame did not return pending input: %+v", w.metrics.pending.Input)
		}
		w.metrics.pending.Input = inputMetrics{}
		_ = rec.Drain()

		// Fill staged queue to cap (32) + 1 with unready async entries to exercise enqueueStaged !head.ready eviction.
		for range maxStagedFeedbackQueue + 1 {
			id := nextPresentationSubmitID()
			w.metricManagedFrameBegin(time.Now(), 0)
			_ = w.metricFrameBegin(false)
			w.metricFrameCommit(true)
			_ = w.metricPrepareAsyncSubmit(id, false)
			w.metricManagedFrameEnd()
		}
		if w.metrics.stagedCount != maxStagedFeedbackQueue {
			t.Fatalf("stagedCount after cap+1 unready = %d, want %d", w.metrics.stagedCount, maxStagedFeedbackQueue)
		}
		if evicted := rec.Drain(); len(evicted) != 1 {
			t.Fatalf("expected 1 evicted unready frame, got %d", len(evicted))
		}

		// Closing while an asyncSubmitted active frame finishes covers emitOrStageActiveFrame closing path,
		// and metricFlushPending covers flushStagedForCloseOrDetach with !head.ready entries.
		w.metricManagedFrameBegin(time.Now(), 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		_ = w.metricPrepareAsyncSubmit(nextPresentationSubmitID(), false)
		w.metricFlushPending() // flushes 32 unready staged entries while s.cur is active
		w.metricManagedFrameEnd()
		if w.metrics.stagedCount != 0 {
			t.Fatalf("stagedCount after close flush = %d, want 0", w.metrics.stagedCount)
		}
	})
}

func TestThreadedRendererProfileStartupTimeline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(profileEnv, dir)

	plat := newThreadedFakePlatform()
	var tw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := &fakeRealWindow{
			plat:   plat.fakeRealPlatform,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
		}
		tw = &threadedFakeWindow{fakeRealWindow: fw}
		return tw, nil
	}
	gpuBE := &measuredThreadedGPUBackend{
		setup: func(_ int, s *measuredThreadedFakeSurface) error {
			s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
				timing.Acquire = time.Millisecond
				timing.PresentReturned = time.Now()
				return nil
			}
			return nil
		},
	}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
		if err != nil {
			return err
		}
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
		tw.h.Frame(platform.FrameInfo{Signal: time.Now(), Interval: 16667 * time.Microsecond})
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.presentedFrames == 1 && w.metrics.stagedCount == 0 })
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 profile run dir, got %d (err=%v)", len(entries), err)
	}
	runDir := filepath.Join(dir, entries[0].Name())
	info := parseRunTxt(t, runDir)
	if info["render_executor"] != "threaded" {
		t.Fatalf("run.txt render_executor = %q, want threaded", info["render_executor"])
	}
	for _, key := range []string{
		"startup_first_frame_ms",
		"startup_first_frame_ui_ms",
		"startup_first_frame_acquire_ms",
		"startup_first_frame_render_ms",
	} {
		if info[key] == "" {
			t.Fatalf("threaded run.txt missing %q: %+v", key, info)
		}
	}
	framesData, err := os.ReadFile(filepath.Join(runDir, "frames.csv"))
	if err != nil {
		t.Fatalf("read frames.csv: %v", err)
	}
	rows, err := csv.NewReader(bytes.NewReader(framesData)).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("threaded frames.csv rows = %d (err=%v), want 2", len(rows), err)
	}
	if emptyExec := runInfo(time.Now(), 0, ""); !bytes.Contains(emptyExec, []byte("render_executor=inline\n")) {
		t.Fatalf("runInfo empty executor fallback failed: %s", emptyExec)
	}
}

func TestThreadedRendererIdleProbeGatesAndFirstPresent(t *testing.T) {
	idleprobe.SetActive(true)
	defer idleprobe.SetActive(false)

	plat := newThreadedFakePlatform()
	var tw *threadedFakeWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := &fakeRealWindow{
			plat:   plat.fakeRealPlatform,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
		}
		tw = &threadedFakeWindow{fakeRealWindow: fw}
		return tw, nil
	}

	surfCreateGate := make(chan struct{})
	renderEntered := make(chan struct{})
	releaseRender := make(chan struct{})
	var renderCalls atomic.Int32
	gpuBE := &measuredThreadedGPUBackend{
		setup: func(_ int, s *measuredThreadedFakeSurface) error {
			<-surfCreateGate
			s.onRender = func(_ *scene.Scene, _ scene.GlyphRasterizer) error {
				if renderCalls.Add(1) == 1 {
					close(renderEntered)
					<-releaseRender
				}
				return nil
			}
			return nil
		},
	}

	app := NewApp()
	err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
		if err != nil {
			return err
		}

		// 1. While surface is still opening, ExecutorMode is "threaded" and Settled is false.
		stOpening, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stOpening.ExecutorMode != "threaded" || stOpening.Settled {
			t.Fatalf("opening threaded state = %+v, want ExecutorMode=threaded Settled=false", stOpening)
		}
		close(surfCreateGate)
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })

		// 2. While first frame is in-flight on render thread, Settled is false.
		beforeSnap := idleprobe.SnapshotNow()
		tw.h.Frame(platform.FrameInfo{Signal: time.Now()})
		<-renderEntered
		stInFlight, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stInFlight.ExecutorMode != "threaded" || stInFlight.Settled {
			t.Fatalf("in-flight threaded state = %+v, want ExecutorMode=threaded Settled=false", stInFlight)
		}

		// 3. Release render thread and drain receipts + effects -> WSI present counted & Settled becomes true.
		close(releaseRender)
		plat.drainUntil(t, 2*time.Second, func() bool {
			return w.host.presentedFrames == 1 && !a.host.Load().hasPendingEffects()
		})
		a.drainExternalPosts()

		stSettled, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if !stSettled.HasFirstPresent || !stSettled.Settled || stSettled.ExecutorMode != "threaded" {
			t.Fatalf("settled threaded state = %+v, want HasFirstPresent=true Settled=true ExecutorMode=threaded", stSettled)
		}
		d := idleprobe.Diff(beforeSnap, stSettled.Snapshot)
		if d.WSIPresents < 1 {
			t.Fatalf("threaded WSI presents delta = %d, want >= 1", d.WSIPresents)
		}

		// 4. Pending effects gate Settled=false and drainPendingEffects dispatches effectIdleProbeFirstPresent.
		h := a.host.Load()
		h.pendingEffects = append(h.pendingEffects, renderEffect{
			kind:        effectIdleProbeFirstPresent,
			deviceEpoch: h.currentDeviceEpoch(),
		})
		stEff, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stEff.Settled {
			t.Fatalf("pending effects threaded state = %+v, want Settled=false", stEff)
		}
		h.drainPendingEffects()
		a.drainExternalPosts()

		// 5. Pending animation backpressure keeps Settled=false.
		w.host.animBackpressured = true
		stBP, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stBP.Settled {
			t.Fatalf("animBackpressured threaded state = %+v, want Settled=false", stBP)
		}
		w.host.animBackpressured = false

		// 6. Execute frame with zero frameID falls back to submitGen cleanly.
		exec := requireThreadedExec(t, h)
		exec.mu.Lock()
		slot := exec.slots[w.host]
		slot.inFlight = true
		slot.inFlightSub = renderSubmission{
			submitGen:   w.host.presentGen + 1,
			surfaceGen:  w.host.surfaceGen,
			deviceEpoch: exec.deviceEpoch,
			permitGen:   slot.permitGen,
			physW:       w.host.physWidth,
			physH:       w.host.physHeight,
		}
		surf := slot.surf
		exec.mu.Unlock()
		presented, _, _, cfgErr, rndErr := exec.executeFrameBody(slot, surf, renderSubmission{
			sc:        w.pipeline.render.presentedScene(),
			submitGen: w.host.presentGen + 1,
			physW:     w.host.physWidth,
			physH:     w.host.physHeight,
		})
		exec.mu.Lock()
		slot.inFlight = false
		slot.inFlightSub = renderSubmission{}
		exec.mu.Unlock()
		if !presented || cfgErr != nil || rndErr != nil {
			t.Fatalf("fallback submitGen executeFrameBody = (%v, %v, %v)", presented, cfgErr, rndErr)
		}

		// 7. Trigger a second presented frame via stageWake path when first-present already noted.
		tw.h.Frame(platform.FrameInfo{ContentLost: true})
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.presentedFrames == 2 })
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}
