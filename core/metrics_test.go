//go:build ambi_metrics

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type measuredFakeRenderSurface struct {
	*fakeRenderSurface
	onRenderMeasured func(sc *scene.Scene, raster scene.GlyphRasterizer, timing *gpu.RenderTiming) error
}

func (s *measuredFakeRenderSurface) RenderMeasured(sc *scene.Scene, raster scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
	s.mu.Lock()
	s.renderCnt++
	s.record("RenderMeasured")
	fn := s.onRenderMeasured
	s.mu.Unlock()
	if fn != nil {
		return fn(sc, raster, timing)
	}
	if timing != nil {
		timing.PresentReturned = time.Now()
	}
	return nil
}

type measuredFakeGPUBackend struct {
	surfaces []*measuredFakeRenderSurface
	setup    func(*measuredFakeRenderSurface)
}

func (b *measuredFakeGPUBackend) newSurface(platform.SurfaceTarget) (renderSurface, error) {
	s := &measuredFakeRenderSurface{fakeRenderSurface: &fakeRenderSurface{}}
	if b.setup != nil {
		b.setup(s)
	}
	b.surfaces = append(b.surfaces, s)
	return s, nil
}

func (b *measuredFakeGPUBackend) close() {}

func TestProfileSeparatesAcquire(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(profileEnv, dir)
	t.Setenv(profileSlowEnv, "20ms")

	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}

	var failRender bool
	gpuBE := &measuredFakeGPUBackend{
		setup: func(s *measuredFakeRenderSurface) {
			s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
				time.Sleep(25 * time.Millisecond)
				timing.Acquire = 15 * time.Millisecond
				timing.PresentReturned = time.Now()
				if failRender {
					return gpu.ErrSkipped
				}
				return nil
			}
		},
	}

	var recFrames []frameMetrics
	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		tick := NewState(0)
		w, err := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			return Div().Style(NewStyle().Width(240).Height(160).Build())
		}))
		if err != nil {
			return err
		}
		// Frame 1: real GPU acquire (15ms) + render (>=10ms) with tiny UI work.
		// Verify FrameTime excludes Acquire+Render while slow-frame threshold sees FrameTime+Acquire+Render.
		fw.h.Frame(platform.FrameInfo{Signal: time.Now(), Interval: 16666 * time.Microsecond})

		// Switch recorder to in-memory to inspect exact FrameTime/Phases on success and failure.
		rec := newMetricsRecorder(nil)
		w.metrics.bindRecorder(rec, w.metricWindowID())

		tick.Set(1)
		fw.h.Frame(platform.FrameInfo{Signal: time.Now()})

		// Frame 3: render fails after handoff; frozen FrameTime must not be overwritten.
		failRender = true
		tick.Set(2)
		fw.h.Frame(platform.FrameInfo{Signal: time.Now()})

		recFrames = rec.Drain()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}

	if len(recFrames) != 2 {
		t.Fatalf("recorded frames = %d, want 2", len(recFrames))
	}
	for i, f := range recFrames {
		if f.Phases[metricPhaseAcquire] < 10*time.Millisecond {
			t.Fatalf("frame[%d] acquire = %v, want >= 10ms", i, f.Phases[metricPhaseAcquire])
		}
		if f.Phases[metricPhaseRender] < 5*time.Millisecond {
			t.Fatalf("frame[%d] render = %v, want >= 5ms", i, f.Phases[metricPhaseRender])
		}
		if f.FrameTime >= 15*time.Millisecond {
			t.Fatalf("frame[%d] FrameTime = %v leaked GPU acquire/render time", i, f.FrameTime)
		}
		if f.Phases[metricPhaseOther] >= 15*time.Millisecond {
			t.Fatalf("frame[%d] phaseOther = %v leaked GPU acquire/render time", i, f.Phases[metricPhaseOther])
		}
	}

	// Slow trace from Frame 1 (triggered because FrameTime + Acquire + Render >= 20ms).
	matches, _ := filepath.Glob(filepath.Join(dir, "*", "slow-*.trace"))
	if len(matches) == 0 {
		t.Fatalf("expected slow-*.trace in %s when FrameTime+Acquire+Render >= slow threshold", dir)
	}
}

func TestMetricsFrameTimeExcludesConfigureAndPreparePresent(t *testing.T) {
	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	var prepDelay time.Duration
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{
			plat:   plat,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
			preparePresentFn: func() platform.PresentationFrame {
				if prepDelay > 0 {
					time.Sleep(prepDelay)
				}
				return &fakePresFrame{id: 1}
			},
		}
		return fakeRealWindowExtended{fw}, nil
	}

	var cfgDelay time.Duration
	var cfgErr error
	gpuBE := &measuredFakeGPUBackend{
		setup: func(s *measuredFakeRenderSurface) {
			s.onConfigure = func(int, int) error {
				if cfgDelay > 0 {
					time.Sleep(cfgDelay)
				}
				return cfgErr
			}
			s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
				timing.Acquire = time.Millisecond
				timing.PresentReturned = time.Now()
				return nil
			}
		},
	}

	app := NewApp()
	var frames []frameMetrics
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		tick := NewState(0)
		w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			return Div().Style(NewStyle().Width(200).Height(120).Build())
		}))
		if err != nil {
			return err
		}
		rec := w.enableMetrics()

		// Main frame with 15ms PreparePresent + 20ms Configure swapchain rebuild.
		prepDelay = 15 * time.Millisecond
		cfgDelay = 20 * time.Millisecond
		fw.h.Frame(platform.FrameInfo{Signal: time.Now()})
		fMain := rec.Drain()
		if len(fMain) != 1 {
			t.Fatalf("main frame count = %d, want 1", len(fMain))
		}
		if fMain[0].FrameTime >= 15*time.Millisecond || fMain[0].Phases[metricPhaseOther] >= 15*time.Millisecond {
			t.Fatalf("main frame leaked PreparePresent/Configure into UI time: FrameTime=%v other=%v",
				fMain[0].FrameTime, fMain[0].Phases[metricPhaseOther])
		}

		// Pipeline-less ContentLost resubmit with Configure error must NOT emit an empty resubmit row.
		w.host.presentDirty |= presentDirtySurfaceConfig
		cfgErr = gpu.ErrSkipped
		fw.h.Frame(platform.FrameInfo{ContentLost: true})
		if got := rec.Drain(); len(got) != 0 {
			t.Fatalf("failed Configure on pipeline-less resubmit emitted %d rows, want 0", len(got))
		}

		// Pipeline-less ContentLost resubmit succeeding after 20ms Configure must exclude Configure from FrameTime
		// and preserve real handoff timestamp for committedInput latency.
		cfgErr = nil
		inputAt := time.Now().Add(-5 * time.Millisecond)
		in := inputSample{active: true, discrete: true, events: 1, at: inputAt, wait: time.Millisecond, hasWait: true}
		w.metrics.committedInput.add(&in)
		w.host.presentDirty |= presentDirtySurfaceConfig
		fw.h.Frame(platform.FrameInfo{ContentLost: true})
		frames = rec.Drain()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("resubmit frames = %d, want 1", len(frames))
	}
	if frames[0].FrameTime >= 15*time.Millisecond {
		t.Fatalf("resubmit FrameTime = %v leaked Configure delay", frames[0].FrameTime)
	}
	if !frames[0].Input.HasDiscrete || frames[0].Input.Discrete < 30*time.Millisecond {
		t.Fatalf("resubmit input latency = (%v, %v), want real handoff >= 30ms",
			frames[0].Input.Discrete, frames[0].Input.HasDiscrete)
	}
}

func TestMetricsNoPaintFrameDoesNotContaminateCommittedInput(t *testing.T) {
	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}
	gpuBE := &fakeGPUBackend{}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		var w *Window
		var err error
		w, err = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()).
			OnPointer(func(_ *Cx, _ PointerEvent) bool {
				// Trigger a semantics-only frame invalidation during input dispatch without dirtying Paint.
				w.pipeline.tree.sem.dirty = true
				w.host.onNeedsFrame()
				return true
			}))
		if err != nil {
			return err
		}
		rec := w.enableMetrics()
		// Initial painted frame.
		fw.h.Frame(platform.FrameInfo{})
		_ = rec.Drain()

		// Trigger an input that invalidates a frame (reconcile/semantics only, zero Paint increment).
		oldTime := time.Now().Add(-10 * time.Second)
		fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 10, Y: 10, Time: oldTime})
		fw.h.Frame(platform.FrameInfo{})

		noPaintFrames := rec.Drain()
		if len(noPaintFrames) != 1 {
			t.Fatalf("no-paint frames = %d, want 1", len(noPaintFrames))
		}
		f := noPaintFrames[0]
		if f.Produced {
			t.Fatal("expected Produced == false when Counters.Paints did not advance")
		}
		if f.Input.Events != 1 || f.Input.HasDiscrete || f.Input.HasContinuous {
			t.Fatalf("no-paint frame input must be count-only with zero latency, got %+v", f.Input)
		}
		if w.metrics.committedInput.Events != 0 {
			t.Fatalf("no-paint frame contaminated committedInput: %+v", w.metrics.committedInput)
		}

		// Subsequent ContentLost resubmit must NOT report a forged 10s latency.
		fw.h.Frame(platform.FrameInfo{ContentLost: true})
		later := rec.Drain()
		if len(later) != 1 || later[0].Input.HasDiscrete || later[0].Input.Events != 0 {
			t.Fatalf("later resubmit saw contaminated input: %+v", later)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

func TestMetricsUnpresentedInputCausalReturnPaths(t *testing.T) {
	t.Run("path1_painted_but_render_fails_returns_to_committed", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		var renderErr error
		gpuBE := &fakeGPUBackend{
			configureSurf: func(s *fakeRenderSurface) {
				s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error { return renderErr }
			},
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			tick := NewState(0)
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				n := tick.Get(cx)
				return Div().Style(NewStyle().Width(200).Height(120).Build()).Child(Text(strings.Repeat("x", n+1))).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							tick.Set(n + 1)
						}
						return true
					})
			}))
			if err != nil {
				return err
			}
			rec := w.enableMetrics()
			fw.h.Frame(platform.FrameInfo{})
			_ = rec.Drain()

			renderErr = gpu.ErrSkipped
			inAt := time.Now().Add(-5 * time.Millisecond)
			fw.h.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 10, Y: 10, Time: inAt})
			fw.h.Frame(platform.FrameInfo{})

			failed := rec.Drain()
			if len(failed) != 1 || failed[0].Input.Events != 0 || failed[0].Input.HasDiscrete {
				t.Fatalf("failed present frame must emit 0 input events, got %+v", failed)
			}
			if w.metrics.committedInput.Events != 1 {
				t.Fatalf("committedInput.Events = %d, want 1", w.metrics.committedInput.Events)
			}

			// Next frame presents successfully and carries the returned input latency.
			renderErr = nil
			fw.h.Frame(platform.FrameInfo{ContentLost: true})
			okFrames := rec.Drain()
			if len(okFrames) != 1 || okFrames[0].Input.Events != 1 || !okFrames[0].Input.HasDiscrete {
				t.Fatalf("recovery present frame missing returned input: %+v", okFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("path2_resubmit_consumes_committed_and_render_panics_returns_to_committed", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		panicRender := false
		gpuBE := &fakeGPUBackend{
			configureSurf: func(s *fakeRenderSurface) {
				s.onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
					if panicRender {
						panic("render-boom")
					}
					return nil
				}
			},
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
			if err != nil {
				return err
			}
			rec := w.enableMetrics()
			fw.h.Frame(platform.FrameInfo{})
			_ = rec.Drain()

			in := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-3 * time.Millisecond), wait: time.Millisecond, hasWait: true}
			w.metrics.committedInput.add(&in)
			panicRender = true
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				fw.h.Frame(platform.FrameInfo{ContentLost: true})
			}()
			if recovered != "render-boom" {
				t.Fatalf("recovered = %v, want render-boom", recovered)
			}
			if w.metrics.committedInput.Events != 1 {
				t.Fatalf("committedInput lost on resubmit panic: %+v", w.metrics.committedInput)
			}
			frames := rec.Drain()
			if len(frames) != 1 || frames[0].Input.Events != 0 || frames[0].Input.HasDiscrete {
				t.Fatalf("panicked resubmit must emit 0 input events, got %+v", frames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("path3_pre_ponr_panic_returns_to_pending_not_committed", func(t *testing.T) {
		hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         NewApp(),
			Root:        Div().Style(NewStyle().Width(100).Height(100).Build()),
			Width:       100,
			Height:      100,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		defer hc.Close()
		w := hc.win
		rec := w.enableMetrics()

		in := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-2 * time.Millisecond), wait: time.Millisecond, hasWait: true}
		w.metrics.pending.Input.add(&in)

		// Begin main frame (absorbs pending.Input), then close without metricFrameCommit (simulating pre-PONR panic).
		saved := w.metricFrameBegin(false)
		w.metricFrameEndRestore(false, saved)

		if w.metrics.pending.Input.Events != 1 || w.metrics.committedInput.Events != 0 {
			t.Fatalf("pre-PONR failure routed wrongly: pending=%+v committed=%+v",
				w.metrics.pending.Input, w.metrics.committedInput)
		}
		frames := rec.Drain()
		if len(frames) != 1 || frames[0].Input.Events != 0 || frames[0].Committed {
			t.Fatalf("pre-PONR frame mismatch: %+v", frames)
		}
	})
}

func TestMetricsNestedDiscreteFlushAndPausedExclusion(t *testing.T) {
	hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
		App:         NewApp(),
		Root:        Div().Style(NewStyle().Width(120).Height(80).Build()),
		Width:       120,
		Height:      80,
		Scale:       1,
		ManualClock: true,
	}).(*headlessCore)
	defer hc.Close()
	w := hc.win

	// Verify bindRecorder preserves hasPresentationBinder.
	w.metricSetHasPresentationBinder(true)
	rec := newMetricsRecorder(nil)
	w.metrics.bindRecorder(rec, "w-nested")
	if !w.expectsPresentationFeedback() {
		t.Fatal("bindRecorder overwrote hasPresentationBinder")
	}
	w.metricSetHasPresentationBinder(false)

	// Nested F1 -> F2 -> F3 while F1 is NOT paused: F2/F3 time & allocs excluded from F1 symmetrically.
	var sink [][]byte
	s1 := w.metricFrameBegin(false)
	time.Sleep(2 * time.Millisecond)

	s2 := w.metricFrameBegin(true)
	time.Sleep(15 * time.Millisecond)
	sink = append(sink, make([]byte, 32<<10))

	s3 := w.metricFrameBegin(true)
	time.Sleep(15 * time.Millisecond)
	sink = append(sink, make([]byte, 32<<10))
	w.metricFrameCommit(false)
	w.metricFrameEndRestore(true, s3)

	w.metricFrameCommit(false)
	w.metricFrameEndRestore(true, s2)

	w.metricFrameCommit(true)
	w.metricFrameHandoff()
	w.metricFrameEndRestore(false, s1)

	frames := rec.Drain()
	if len(frames) != 3 {
		t.Fatalf("nested F1->F2->F3 frames = %d, want 3", len(frames))
	}
	f3, f2, f1 := frames[0], frames[1], frames[2]
	if !f3.DiscreteFlush || !f2.DiscreteFlush || f1.DiscreteFlush {
		t.Fatalf("unexpected DiscreteFlush flags: f3=%v f2=%v f1=%v", f3.DiscreteFlush, f2.DiscreteFlush, f1.DiscreteFlush)
	}
	if f1.FrameTime >= 15*time.Millisecond {
		t.Fatalf("F1 FrameTime = %v did not exclude nested F2/F3 durations", f1.FrameTime)
	}
	if f2.FrameTime >= 25*time.Millisecond {
		t.Fatalf("F2 FrameTime = %v did not exclude nested F3 duration", f2.FrameTime)
	}

	// Managed outer F1 paused -> nested F2 runs during pause: F2 must NOT be double-subtracted.
	w.metricManagedFrameBegin(time.Now(), 0)
	_ = w.metricFrameBegin(false)
	time.Sleep(5 * time.Millisecond)
	w.metricFrameCommit(true)
	w.metricPauseManagedUI()

	// Paused work + nested DiscreteFlush during pause.
	time.Sleep(10 * time.Millisecond)
	sink = append(sink, make([]byte, 32<<10))
	sNested := w.metricFrameBegin(true)
	time.Sleep(10 * time.Millisecond)
	sink = append(sink, make([]byte, 32<<10))
	w.metricFrameCommit(false)
	w.metricFrameEndRestore(true, sNested)
	time.Sleep(5 * time.Millisecond)

	w.metricPreparePresentHandoff(false)
	w.metricSurfaceSucceeded(nextPresentationSubmitID(), time.Now())
	w.metricManagedFrameEnd()

	pausedFrames := rec.Drain()
	if len(pausedFrames) != 2 {
		t.Fatalf("paused nested frames = %d, want 2", len(pausedFrames))
	}
	outer := pausedFrames[1]
	if outer.FrameTime < 3*time.Millisecond || outer.FrameTime >= 15*time.Millisecond {
		t.Fatalf("outer FrameTime = %v, want ~5ms (excluded 25ms pause without double-subtraction)", outer.FrameTime)
	}
	_ = sink
	_ = os.DevNull
}

func TestMetricsFrameKindAndNilGuards(t *testing.T) {
	if got := (&frameMetrics{ColorRepaint: true}).kind(); got != "color" {
		t.Fatalf("kind(color) = %q", got)
	}
	if got := (&frameMetrics{Repainted: true}).kind(); got != "repaint" {
		t.Fatalf("kind(repaint) = %q", got)
	}
	if got := (&frameMetrics{Produced: true}).kind(); got != "build" {
		t.Fatalf("kind(build) = %q", got)
	}
	if got := (&frameMetrics{}).kind(); got != "none" {
		t.Fatalf("kind(none) = %q", got)
	}
	// Nil window guards are safe no-ops.
	var nilWin *Window
	nilWin.metricSetHasPresentationBinder(true)
	nilWin.metricManagedFrameBegin(time.Now(), time.Millisecond)
	nilWin.metricManagedFrameEnd()
	_ = nilWin.metricFrameBegin(false)
	nilWin.metricFrameEndRestore(false, savedActiveFrame{})
	nilWin.metricFrameEnd()
	nilWin.metricFrameCommit(true)
	nilWin.metricFrameHandoff()
	nilWin.metricPauseManagedUI()
	nilWin.metricPipelineFinish(false)
	nilWin.metricLap(metricPhaseBuild)
	nilWin.metricResubmitStart(1)
	nilWin.metricPreparePresentHandoff(false)
	_ = nilWin.metricPrepareInlineSubmit(1, 1, false)
	nilWin.metricApplyInlineRenderTiming(renderMetricsReceipt{})
	nilWin.metricInlineSurfaceSucceeded(renderMetricsReceipt{})
	_ = nilWin.metricSnapshotRenderSubmit(1, 1)
	nilWin.metricCommitAsyncSubmit(1, false)
	nilWin.metricAsyncFramePresented(1, renderMetricsReceipt{})
	nilWin.metricAsyncFrameUnpresented(1, renderMetricsReceipt{}, false)
	nilWin.metricSurfaceSucceeded(1, time.Now())
	nilWin.metricSubmissionRejected()
	nilWin.metricPresentationFeedback(platform.PresentationFeedback{FrameID: 1})
	nilWin.metricExpireFeedback()
	nilWin.metricFlushPending()
	nilWin.metricDetachProfile(nil)
	if subClampedU64(5, 10) != 0 {
		t.Fatal("subClampedU64 did not clamp underflow")
	}
	if _, err := renderSurfaceFrame(&fakeRenderSurface{}, nil, nil, renderMetricsSubmit{}); err != nil {
		t.Fatalf("unmeasured renderSurfaceFrame error: %v", err)
	}
	if rec, err := renderSurfaceFrame(&fakeRenderSurface{}, nil, nil, renderMetricsSubmit{submitID: 1, measure: true}); err != nil || rec.presentReturned.IsZero() {
		t.Fatalf("measured fallback renderSurfaceFrame = (%+v, %v), want non-zero presentReturned and nil err", rec, err)
	}

	// Non-nil boundary paths: idempotent freezeFrameTime, DiscreteFlush input carry,
	// direct metricFrameEnd, and finishActiveFrame with m==nil restore & closed finalize.
	hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
		App:         NewApp(),
		Root:        Div().Style(NewStyle().Width(120).Height(80).Build()),
		Width:       120,
		Height:      80,
		Scale:       1,
		ManualClock: true,
	}).(*headlessCore)
	defer hc.Close()
	w := hc.win
	rec := w.enableMetrics()

	// freezeFrameTime with m==nil is a safe no-op; double freeze is idempotent.
	w.metrics.freezeFrameTime(time.Now())
	sOuter := w.metricFrameBegin(false)
	w.metrics.freezeFrameTime(time.Now())
	w.metrics.freezeFrameTime(time.Now())
	// Simulate nested frame whose recorder cleared (m==nil) restoring saved outer active frame.
	savedOuter := savedActiveFrame{valid: true, state: w.metrics.cur}
	w.metrics.cur = activeFrameState{}
	w.finishActiveFrame(savedOuter, false)
	if w.metrics.cur.active == nil {
		t.Fatal("finishActiveFrame did not restore saved outer frame when m==nil")
	}
	w.metricFrameEnd()
	_ = sOuter
	_ = rec.Drain()

	// DiscreteFlush frame carrying attributed input transfers input to committedInput.
	sIn := w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: time.Now()})
	w.metricInvalidated()
	w.metricInputEnd(sIn, true)
	sDF := w.metricFrameBegin(true)
	w.metricFrameCommit(false)
	if w.metrics.committedInput.Events != 1 {
		t.Fatalf("DiscreteFlush commit committedInput.Events = %d, want 1", w.metrics.committedInput.Events)
	}
	w.metricFrameEndRestore(true, sDF)

	// finishActiveFrame with m==nil on a closed window finalizes closed metrics.
	w.closed = true
	w.finishActiveFrame(savedActiveFrame{}, false)
	if w.metrics.recorder != nil {
		t.Fatal("finishActiveFrame(m==nil) on closed window did not finalize metrics")
	}
}
