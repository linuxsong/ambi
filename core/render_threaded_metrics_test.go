//go:build ambi_metrics && !wasm && !android && !ios

package core

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"strconv"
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
	t.Run("inline_receipt_and_retry_on_failure", func(t *testing.T) {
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
	})

	t.Run("rejected_submit_inline_retry_preserves_input_and_handoff_latency", func(t *testing.T) {
		plat := newThreadedFakePlatform()
		var tw *threadedFakeWindow
		var triggerFallbackInPrepare atomic.Bool
		var hostRef *realAppHost
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{
				plat:   plat.fakeRealPlatform,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
				preparePresentFn: func() platform.PresentationFrame {
					if triggerFallbackInPrepare.CompareAndSwap(true, false) && hostRef != nil {
						// Reentrant fallbackToInline during PreparePresent makes L3 reject
						// the threaded submission and route SyncResize into tryRetrySyncResizeInline.
						hostRef.fallbackToInline()
					}
					return sharedThreadedPresFrame
				},
			}
			tw = &threadedFakeWindow{fakeRealWindow: fw}
			return tw, nil
		}

		gpuBE := &measuredThreadedGPUBackend{
			setup: func(_ int, s *measuredThreadedFakeSurface) error {
				s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
					timing.Acquire = 2 * time.Millisecond
					timing.PresentReturned = time.Now()
					return nil
				}
				return nil
			},
		}

		app := NewApp()
		var frames []frameMetrics
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			hostRef = a.host.Load()
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
			if err != nil {
				return err
			}
			plat.drainUntil(t, 2*time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
			rec := w.enableMetrics()

			// Carry discrete input through a SyncResize frame whose threaded submit
			// is rejected after reentrant fallbackToInline and retried inline.
			in := inputSample{
				active:   true,
				discrete: true,
				events:   1,
				at:       time.Now().Add(-8 * time.Millisecond),
				wait:     time.Millisecond,
				hasWait:  true,
			}
			w.metrics.committedInput.add(&in)
			triggerFallbackInPrepare.Store(true)
			tw.h.Frame(platform.FrameInfo{
				Signal:     time.Now().Add(-2 * time.Millisecond),
				Interval:   16 * time.Millisecond,
				SyncResize: true,
			})
			if a.host.Load().executor().isThreadedActive() {
				t.Fatal("expected fallbackToInline to switch executor to inline")
			}
			if w.host.presentedFrames != 1 || w.metrics.committedInput.Events != 0 {
				t.Fatalf("inline retry state: presented=%d committedInput=%+v", w.host.presentedFrames, w.metrics.committedInput)
			}
			frames = rec.Drain()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if len(frames) != 1 {
			t.Fatalf("inline retry frames = %d, want 1", len(frames))
		}
		f := frames[0]
		if !f.HasLatency || f.Phases[metricPhaseAcquire] < 2*time.Millisecond {
			t.Fatalf("inline retry lost GPU timing/latency: %+v", f)
		}
		if f.Input.Events != 1 || !f.Input.HasDiscrete || f.Input.Discrete < 5*time.Millisecond {
			t.Fatalf("inline retry lost input attribution or handoff latency: %+v", f.Input)
		}
	})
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
		if frames[1].Input.Events != 0 || frames[2].Input.Events != 0 {
			t.Fatalf("unpresented frames kept inputs: f1=%+v f2=%+v", frames[1].Input, frames[2].Input)
		}
		if frames[3].Input.Events != 1 || !frames[3].Input.HasDiscrete {
			t.Fatalf("final presented frame missing returned input: %+v", frames[3].Input)
		}
	})

	t.Run("clean_fallback_preserves_physically_presented_receipt_metrics", func(t *testing.T) {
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

		renderEntered := make(chan struct{})
		releaseRender := make(chan struct{})
		gpuBE := &measuredThreadedGPUBackend{
			setup: func(_ int, s *measuredThreadedFakeSurface) error {
				s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
					close(renderEntered)
					<-releaseRender
					timing.Acquire = 3 * time.Millisecond
					timing.PresentReturned = time.Now()
					return nil
				}
				return nil
			},
		}

		app := NewApp()
		var frames []frameMetrics
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
			if err != nil {
				return err
			}
			plat.drainUntil(t, 2*time.Second, func() bool { return w.host.surfaceState == realSurfaceReady })
			rec := w.enableMetrics()

			// Frame 1 carries discrete input and blocks on the render thread.
			in := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-6 * time.Millisecond), wait: time.Millisecond, hasWait: true}
			w.metrics.committedInput.add(&in)
			tw.h.Frame(platform.FrameInfo{Signal: time.Now().Add(-2 * time.Millisecond)})
			<-renderEntered

			// Release Frame 1 as fallbackToInline waits for clean stop so its presented
			// receipt settles inside finalizeStopped (terminal=true, new epoch/surfaceGen).
			var releaseOnce sync.Once
			plat.lastSignal().onWait = func() {
				releaseOnce.Do(func() { close(releaseRender) })
			}
			prevSubID := w.host.nextSubID
			a.host.Load().fallbackToInline()

			if w.metrics.stagedCount != 0 {
				t.Fatalf("stagedCount after clean fallback = %d, want 0", w.metrics.stagedCount)
			}
			if w.metrics.committedInput.Events != 0 {
				t.Fatalf("physically presented frame during clean fallback wrongly returned input: %+v", w.metrics.committedInput)
			}
			if w.host.nextSubID != prevSubID {
				t.Fatalf("terminal fallback receipt overwrote live nextSubID mirror: got %d want %d", w.host.nextSubID, prevSubID)
			}
			frames = rec.Drain()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}
		if len(frames) != 1 {
			t.Fatalf("clean fallback frames = %d, want 1", len(frames))
		}
		f := frames[0]
		if !f.HasLatency || f.Phases[metricPhaseAcquire] < 3*time.Millisecond || f.Input.Events != 1 || !f.Input.HasDiscrete {
			t.Fatalf("clean fallback physically presented frame lost metrics/input: %+v", f)
		}
	})

	t.Run("orphan_executor_settles_abandoned_frames_and_allows_zero_window_settle", func(t *testing.T) {
		idleprobe.SetActive(true)
		defer idleprobe.SetActive(false)

		plat := newThreadedFakePlatform()
		var wins []*threadedFakeWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{
				plat:   plat.fakeRealPlatform,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
			}
			tw := &threadedFakeWindow{fakeRealWindow: fw}
			wins = append(wins, tw)
			return tw, nil
		}

		stuckEntered := make(chan struct{})
		releaseStuck := make(chan struct{})
		t.Cleanup(func() { close(releaseStuck) })

		gpuBE := &measuredThreadedGPUBackend{
			setup: func(seq int, s *measuredThreadedFakeSurface) error {
				if seq == 1 {
					s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, _ *gpu.RenderTiming) error {
						close(stuckEntered)
						<-releaseStuck
						return nil
					}
				}
				return nil
			},
		}

		app := NewApp()
		app.SetQuitOnLastWindowClosed(false)
		err := app.runWithPlatformWithMode(plat, func() (gpuBackend, error) { return gpuBE, nil }, renderExecThreaded, func(a *App) error {
			tick := NewState(0)
			w1, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Div().Style(NewStyle().Width(200).Height(120).Build())
			}))
			if err != nil {
				return err
			}
			w2, err := a.OpenWindow(WindowOptions{Width: 160, Height: 100}, Div().Style(NewStyle().Width(160).Height(100).Build()))
			if err != nil {
				return err
			}
			plat.drainUntil(t, 2*time.Second, func() bool {
				return w1.host.surfaceState == realSurfaceReady && w2.host.surfaceState == realSurfaceReady
			})
			h := a.host.Load()
			exec := requireThreadedExec(t, h)
			exec.fallbackTimeout = 30 * time.Millisecond
			rec := w1.enableMetrics()

			// Frame 1 blocks in-flight; Frame 2 sits in pending.
			in1 := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-3 * time.Millisecond)}
			w1.metrics.committedInput.add(&in1)
			wins[0].h.Frame(platform.FrameInfo{Signal: time.Now()})
			<-stuckEntered

			tick.Set(1)
			wins[0].h.Frame(platform.FrameInfo{Signal: time.Now()})

			// Close w2 asynchronously while w1 holds the render thread -> counted destroy lease stays unsettled on exec.
			w2.Close()
			if exec.pendingAsyncCloses() != 1 || h.executor().pendingAsyncCloses() != 1 {
				t.Fatalf("pendingAsyncCloses before orphan = (%d, %d), want (1, 1)", exec.pendingAsyncCloses(), h.executor().pendingAsyncCloses())
			}

			// Inject both an unpresented stale receipt and a physically presented stale receipt.
			staleUnpresID := nextPresentationSubmitID()
			w1.metricManagedFrameBegin(time.Now(), 0)
			_ = w1.metricFrameBegin(false)
			w1.metricFrameCommit(true)
			_ = w1.metricSnapshotRenderSubmit(staleUnpresID, 0)
			w1.metricCommitAsyncSubmit(staleUnpresID, false)
			w1.metricManagedFrameEnd()

			stalePresID := nextPresentationSubmitID()
			w1.metricManagedFrameBegin(time.Now().Add(-time.Millisecond), 0)
			_ = w1.metricFrameBegin(false)
			w1.metricFrameCommit(true)
			_ = w1.metricSnapshotRenderSubmit(stalePresID, 0)
			w1.metricCommitAsyncSubmit(stalePresID, false)
			w1.metricManagedFrameEnd()

			exec.mu.Lock()
			exec.receipts = append(exec.receipts,
				renderReceipt{kind: receiptFramePresented, wh: w1.host, frameID: staleUnpresID, presented: false},
				renderReceipt{
					kind:      receiptFramePresented,
					wh:        w1.host,
					frameID:   stalePresID,
					presented: true,
					metrics:   renderMetricsReceipt{submitID: stalePresID, acquireDur: time.Millisecond, presentReturned: time.Now()},
				},
			)
			exec.mu.Unlock()

			// Fallback times out -> orphanThreadedExecutor detaches exec. Active inline executor
			// must not deadlock zero-window settle/quitOnLast on frozen orphaned asyncCloses,
			// while hasAbandonedExecutor and realSurfaceOrphaned keep idleprobe Settled=false.
			h.fallbackToInline()
			if w1.metrics.stagedCount != 0 {
				t.Fatalf("stagedCount after orphanThreadedExecutor = %d, want 0", w1.metrics.stagedCount)
			}
			if w1.metrics.committedInput.Events != 1 {
				t.Fatalf("orphaned frame input not returned: %+v", w1.metrics.committedInput)
			}
			if h.executor().pendingAsyncCloses() != 0 {
				t.Fatalf("active inline executor pendingAsyncCloses = %d, want 0", h.executor().pendingAsyncCloses())
			}
			if !h.hasAbandonedExecutor() {
				t.Fatal("expected hasAbandonedExecutor() == true after orphanThreadedExecutor")
			}
			if !h.canRunZeroWindowSettleNow() {
				t.Fatal("canRunZeroWindowSettleNow must remain true after orphan so quitOnLast and inline GPU release never deadlock")
			}
			// Orphaned window and orphaned executor must never report Settled=true.
			if w1.host.surfaceState != realSurfaceOrphaned {
				t.Fatalf("w1 surfaceState = %v, want realSurfaceOrphaned", w1.host.surfaceState)
			}
			if isRealWindowSettledForIdleProbe(w1) {
				t.Fatal("orphaned window reported isRealWindowSettledForIdleProbe == true")
			}
			st, err := idleprobe.QueryAppState()
			if err != nil {
				return err
			}
			if st.Settled {
				t.Fatalf("QueryAppState reported Settled=true after executor orphan: %+v", st)
			}
			if st.LastError == "" {
				t.Fatalf("expected non-empty LastError after executor orphan: %+v", st)
			}
			drained := rec.Drain()
			foundPresented := false
			for _, f := range drained {
				if f.Phases[metricPhaseAcquire] >= time.Millisecond && f.HasLatency {
					foundPresented = true
					break
				}
			}
			if !foundPresented {
				t.Fatalf("expected physically presented stale receipt with acquire>=1ms and HasLatency in drained frames: %+v", drained)
			}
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
		_ = w.metricSnapshotRenderSubmit(uncommID, 0)
		w.metricCommitAsyncSubmit(uncommID, false)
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
			_ = w.metricSnapshotRenderSubmit(id, 0)
			w.metricCommitAsyncSubmit(id, false)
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
		closeID := nextPresentationSubmitID()
		_ = w.metricSnapshotRenderSubmit(closeID, 0)
		w.metricCommitAsyncSubmit(closeID, false)
		w.metricFlushPending() // flushes 32 unready staged entries while s.cur is active
		w.metricManagedFrameEnd()
		if w.metrics.stagedCount != 0 {
			t.Fatalf("stagedCount after close flush = %d, want 0", w.metrics.stagedCount)
		}
	})
}

func TestThreadedRendererProfileStartupTimeline(t *testing.T) {
	t.Run("startup_timeline_and_frames_csv_consistency", func(t *testing.T) {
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
					timing.Acquire = 2 * time.Millisecond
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
			tw.h.Frame(platform.FrameInfo{Signal: time.Now().Add(-time.Millisecond), Interval: 16667 * time.Microsecond})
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
			"startup_first_frame_build_ms",
			"startup_first_frame_layout_ms",
			"startup_first_frame_paint_ms",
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
		if err != nil || len(rows) != 2 || len(rows[0]) != 42 || len(rows[1]) != 42 {
			t.Fatalf("threaded frames.csv shape = %d rows (err=%v), want 2 x 42", len(rows), err)
		}
		colIdx := make(map[string]int, len(rows[0]))
		for i, col := range rows[0] {
			colIdx[col] = i
		}
		row := rows[1]
		for _, col := range []string{"frame_ms", "latency_ms", "acquire_ms", "render_ms"} {
			v, perr := strconv.ParseFloat(row[colIdx[col]], 64)
			if perr != nil || v < 0 {
				t.Fatalf("frames.csv %s = %q (err=%v), want non-negative float", col, row[colIdx[col]], perr)
			}
		}
		acqMS, _ := strconv.ParseFloat(row[colIdx["acquire_ms"]], 64)
		if acqMS < 2.0 {
			t.Fatalf("frames.csv acquire_ms = %v, want >= 2.0", acqMS)
		}
		if row[colIdx["acquire_ms"]] != info["startup_first_frame_acquire_ms"] {
			t.Fatalf("acquire_ms mismatch between frames.csv (%s) and run.txt (%s)",
				row[colIdx["acquire_ms"]], info["startup_first_frame_acquire_ms"])
		}
		if row[colIdx["render_ms"]] != info["startup_first_frame_render_ms"] {
			t.Fatalf("render_ms mismatch between frames.csv (%s) and run.txt (%s)",
				row[colIdx["render_ms"]], info["startup_first_frame_render_ms"])
		}
		if emptyExec := runInfo(time.Now(), 0, ""); !bytes.Contains(emptyExec, []byte("render_executor=inline\n")) {
			t.Fatalf("runInfo empty executor fallback failed: %s", emptyExec)
		}
	})

	t.Run("same_frame_gen_resubmit_does_not_clobber_first_frame_metrics", func(t *testing.T) {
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

		frame1Entered := make(chan struct{})
		releaseFrame1 := make(chan struct{})
		var calls atomic.Int32
		gpuBE := &measuredThreadedGPUBackend{
			setup: func(_ int, s *measuredThreadedFakeSurface) error {
				s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
					if calls.Add(1) == 1 {
						close(frame1Entered)
						<-releaseFrame1
						timing.Acquire = 2 * time.Millisecond
					} else {
						timing.Acquire = time.Millisecond
					}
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

			// Frame 1 (Produced=true, frameGen=1) enters render thread and blocks.
			tw.h.Frame(platform.FrameInfo{Signal: time.Now().Add(-time.Millisecond)})
			<-frame1Entered

			// Trigger a same-frameGen ContentLost+SyncResize resubmission (Produced=false).
			// While waitSyncResize waits with s.cur.active == resubmit frame, release Frame 1
			// so Frame 1's receipt arrives first and settles profileFirstSubmitReceipt.
			var releaseOnce sync.Once
			plat.lastSignal().onWait = func() {
				releaseOnce.Do(func() { close(releaseFrame1) })
			}
			tw.h.Frame(platform.FrameInfo{
				Signal:      time.Now(),
				Interval:    200 * time.Millisecond,
				ContentLost: true,
				SyncResize:  true,
			})
			plat.drainUntil(t, 2*time.Second, func() bool { return w.host.presentedFrames >= 2 && w.metrics.stagedCount == 0 })
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatformWithMode: %v", err)
		}

		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("expected 1 profile run dir, got %d (err=%v)", len(entries), err)
		}
		info := parseRunTxt(t, filepath.Join(dir, entries[0].Name()))
		for _, key := range []string{
			"startup_first_frame_ms",
			"startup_first_frame_ui_ms",
			"startup_first_frame_build_ms",
			"startup_first_frame_layout_ms",
			"startup_first_frame_paint_ms",
			"startup_first_frame_acquire_ms",
			"startup_first_frame_render_ms",
		} {
			if info[key] == "" {
				t.Fatalf("same-gen resubmit clobbered run.txt %q: %+v", key, info)
			}
		}
		acqMS, perr := strconv.ParseFloat(info["startup_first_frame_acquire_ms"], 64)
		if perr != nil || acqMS < 2.0 {
			t.Fatalf("startup_first_frame_acquire_ms = %q (err=%v), want >= 2.0 from Frame 1",
				info["startup_first_frame_acquire_ms"], perr)
		}
	})
}

func TestThreadedRendererIdleProbeGatesAndFirstPresent(t *testing.T) {
	idleprobe.ResetFirstPresentForTest()
	idleprobe.SetActive(true)
	defer func() {
		idleprobe.OnFirstPresent(nil)
		idleprobe.SetActive(false)
	}()

	var firstPresentCalls atomic.Int32
	idleprobe.OnFirstPresent(func() {
		firstPresentCalls.Add(1)
	})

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

		// 2. While first frame is in-flight on render thread, Settled is false and callback has not fired.
		beforeSnap := idleprobe.SnapshotNow()
		tw.h.Frame(platform.FrameInfo{Signal: time.Now()})
		<-renderEntered
		stInFlight, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stInFlight.ExecutorMode != "threaded" || stInFlight.Settled || stInFlight.HasFirstPresent {
			t.Fatalf("in-flight threaded state = %+v, want ExecutorMode=threaded Settled=false HasFirstPresent=false", stInFlight)
		}
		if firstPresentCalls.Load() != 0 {
			t.Fatalf("OnFirstPresent fired before presentation: %d", firstPresentCalls.Load())
		}

		// 3. Release render thread and wait for receipt to enqueue, then run Step A1 only (inSyncWait=true):
		// HasFirstPresent must flip true and effectIdleProbeFirstPresent must be staged, while
		// OnFirstPresent must NOT have executed yet during Step A1.
		h := a.host.Load()
		exec := requireThreadedExec(t, h)
		close(releaseRender)
		deadline := time.Now().Add(2 * time.Second)
		for {
			exec.mu.Lock()
			hasRec := len(exec.receipts) > 0
			exec.mu.Unlock()
			if hasRec {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for first-present receipt")
			}
			time.Sleep(time.Millisecond)
		}
		exec.drainReceipts(h, true)
		if !idleprobe.HasFirstPresent() {
			t.Fatal("Step A1 did not mark HasFirstPresent == true")
		}
		if !h.hasPendingEffects() {
			t.Fatal("Step A1 did not stage effectIdleProbeFirstPresent")
		}
		if firstPresentCalls.Load() != 0 {
			t.Fatalf("OnFirstPresent fired prematurely during Step A1: %d", firstPresentCalls.Load())
		}
		stPendingEff, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stPendingEff.Settled {
			t.Fatalf("pending effectIdleProbeFirstPresent must keep Settled=false: %+v", stPendingEff)
		}

		// 4. Draining pending effects + UI external posts dispatches OnFirstPresent exactly once.
		h.drainPendingEffects()
		plat.drainPosts()
		a.drainExternalPosts()
		if firstPresentCalls.Load() != 1 {
			t.Fatalf("OnFirstPresent call count after drainPendingEffects = %d, want 1", firstPresentCalls.Load())
		}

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

		// 5. Pending animation backpressure and realSurfaceOrphaned both keep Settled=false.
		w.host.animBackpressured = true
		stBP, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stBP.Settled {
			t.Fatalf("animBackpressured threaded state = %+v, want Settled=false", stBP)
		}
		w.host.animBackpressured = false

		w.host.surfaceState = realSurfaceOrphaned
		stOrph, err := idleprobe.QueryAppState()
		if err != nil {
			return err
		}
		if stOrph.Settled {
			t.Fatalf("orphaned surfaceState must keep Settled=false: %+v", stOrph)
		}
		w.host.surfaceState = realSurfaceReady

		// 6. Execute frame with zero frameID falls back to submitGen cleanly.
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

		// 7. Second presented frame via stageWake path must NOT re-fire OnFirstPresent.
		tw.h.Frame(platform.FrameInfo{ContentLost: true})
		plat.drainUntil(t, 2*time.Second, func() bool { return w.host.presentedFrames == 2 })
		a.drainExternalPosts()
		if firstPresentCalls.Load() != 1 {
			t.Fatalf("second frame re-fired OnFirstPresent: count=%d, want 1", firstPresentCalls.Load())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatformWithMode: %v", err)
	}
}
