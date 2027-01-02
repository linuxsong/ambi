//go:build ambi_metrics

package core

import (
	"bytes"
	"context"
	"runtime/trace"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type fakeBinder struct{}

func (fakeBinder) PrepareAcquire(uint64) {}
func (fakeBinder) CancelAcquire(uint64)  {}

func deliverFakePresented(fw *fakeRealWindow, fb platform.PresentationFeedback) {
	fw.h.(platform.PresentationHandler).Presented(fb)
}

func TestMetricsSurfaceSucceededSurvivesCleanupPanic(t *testing.T) {
	t.Run("complete_present_panic_preserves_presented_state_and_feedback", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		var deliveredSubID uint64
		var panicOnComplete bool
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{
				plat:   plat,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
				target: platform.SurfaceTarget{Binder: fakeBinder{}},
				preparePresentFn: func() platform.PresentationFrame {
					return &fakePresFrame{id: 1}
				},
				completePresentFn: func(_ platform.PresentationFrame, presented bool) {
					if panicOnComplete {
						if !presented {
							t.Error("expected presented == true in CompletePresent")
						}
						panic("complete-present-boom")
					}
				},
			}
			return fakeRealWindowExtended{fw}, nil
		}

		var renderedSignal time.Time
		gpuBE := &measuredFakeGPUBackend{
			setup: func(s *measuredFakeRenderSurface) {
				s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
					now := time.Now()
					timing.PresentReturned = now
					s.mu.Lock()
					deliveredSubID = s.lastSubID
					s.mu.Unlock()
					if panicOnComplete {
						// Deliver synchronous presentation feedback before CompletePresent panics.
						deliverFakePresented(fw, platform.PresentationFeedback{
							FrameID:     deliveredSubID,
							PresentedAt: now.Add(4 * time.Millisecond),
						})
					}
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
			// Seed committedInput and trigger Render success followed by CompletePresent panic.
			in := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-5 * time.Millisecond), wait: time.Millisecond, hasWait: true}
			w.metrics.committedInput.add(&in)
			panicOnComplete = true
			renderedSignal = time.Now().Add(-2 * time.Millisecond)

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				fw.h.Frame(platform.FrameInfo{Signal: renderedSignal})
			}()
			if recovered != "complete-present-boom" {
				t.Fatalf("recovered = %v, want complete-present-boom", recovered)
			}
			if w.metrics.committedInput.Events != 0 {
				t.Fatalf("presented frame wrongly returned input on cleanup panic: %+v", w.metrics.committedInput)
			}
			frames = rec.Drain()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if len(frames) != 1 {
			t.Fatalf("frames = %d, want 1", len(frames))
		}
		f := frames[0]
		if f.NoFeedback || !f.HasGlassLatency || !f.HasQueueLatency || !f.Input.HasDiscreteGlass {
			t.Fatalf("cleanup panic lost presented feedback/latency: %+v", f)
		}
	})

	t.Run("managed_handoff_without_surface_success_returns_unpresented_input", func(t *testing.T) {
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

		w.metricManagedFrameBegin(time.Now(), 0)
		_ = w.metricFrameBegin(false)
		in := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-2 * time.Millisecond), wait: time.Millisecond, hasWait: true}
		w.metrics.cur.frame.Input.add(&in)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		// Close managed frame WITHOUT calling metricSurfaceSucceeded -> wasManaged must route returnUnpresentedInput.
		w.metricManagedFrameEnd()

		if w.metrics.committedInput.Events != 1 {
			t.Fatalf("wasManaged failed to return unpresented input: %+v", w.metrics.committedInput)
		}
		frames := rec.Drain()
		if len(frames) != 1 || frames[0].Input.Events != 0 {
			t.Fatalf("expected 0 input events on unpresented frame, got %+v", frames)
		}
	})
}

func TestProfileCloseLifecycle(t *testing.T) {
	t.Run("close_after_ponr_before_render_not_no_feedback", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{
				plat:   plat,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
				target: platform.SurfaceTarget{Binder: fakeBinder{}},
				preparePresentFn: func() platform.PresentationFrame {
					// Synchronously close window after PONR, before Render.
					fw.h.Closed()
					return nil
				},
			}
			return fakeRealWindowExtended{fw}, nil
		}
		gpuBE := &fakeGPUBackend{}

		var rec *metricsRecorder
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
			if err != nil {
				return err
			}
			rec = w.enableMetrics()
			in := inputSample{active: true, discrete: true, events: 1, at: time.Now().Add(-3 * time.Millisecond), wait: time.Millisecond, hasWait: true}
			w.metrics.pending.Input.add(&in)
			fw.h.Frame(platform.FrameInfo{Signal: time.Now()})
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		frames := rec.Drain()
		// Expect 2 rows: unpresented frame (NoFeedback=false, 0 events) + final count-only row (1 event, 0 latency).
		if len(frames) != 2 {
			t.Fatalf("frames = %d (%+v), want 2", len(frames), frames)
		}
		if frames[0].NoFeedback || frames[0].Input.Events != 0 {
			t.Fatalf("frame[0] = %+v, want NoFeedback=false Events=0", frames[0])
		}
		if frames[1].NoFeedback || frames[1].Input.Events != 1 || frames[1].Input.HasDiscrete {
			t.Fatalf("frame[1] = %+v, want count-only row with 1 event and no latency", frames[1])
		}
	})

	t.Run("close_during_nested_discrete_flush_keeps_early_feedback_for_outer", func(t *testing.T) {
		hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         NewApp(),
			Root:        Div().Style(NewStyle().Width(100).Height(100).Build()),
			Width:       100,
			Height:      100,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		w := hc.win
		w.metricSetHasPresentationBinder(true)
		rec := w.enableMetrics()

		subID := nextPresentationSubmitID()
		sig := time.Now().Add(-10 * time.Millisecond)
		w.metricManagedFrameBegin(sig, 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		presRet := time.Now().Add(-5 * time.Millisecond)
		w.metricSurfaceSucceeded(subID, presRet)
		// Early feedback arrives before nested DiscreteFlush closes the window.
		w.metricPresentationFeedback(platform.PresentationFeedback{
			FrameID:     subID,
			PresentedAt: presRet.Add(3 * time.Millisecond),
		})

		s2 := w.metricFrameBegin(true)
		w.closed = true
		w.metricFlushPending() // Phase 1: must NOT clear earlyFeedback or recorder!
		w.metricFrameEndRestore(true, s2)
		if w.metrics.recorder == nil || w.metrics.earlyCount != 1 {
			t.Fatalf("nested close cleared recorder/earlyFeedback prematurely: rec=%v early=%d",
				w.metrics.recorder != nil, w.metrics.earlyCount)
		}

		// Outermost frame closes (Phase 2): consumes earlyFeedback and then detaches.
		w.metricManagedFrameEnd()
		if w.metrics.recorder != nil || w.metrics.earlyCount != 0 {
			t.Fatalf("outer close did not finalize metrics: rec=%v early=%d", w.metrics.recorder != nil, w.metrics.earlyCount)
		}
		frames := rec.Drain()
		if len(frames) != 2 {
			t.Fatalf("frames = %d, want 2", len(frames))
		}
		if frames[0].NoFeedback || !frames[0].DiscreteFlush {
			t.Fatalf("nested F2 = %+v, want DiscreteFlush=true NoFeedback=false", frames[0])
		}
		if frames[1].NoFeedback || !frames[1].HasGlassLatency {
			t.Fatalf("outer F1 = %+v, want real GlassLatency and NoFeedback=false", frames[1])
		}
		hc.Close()
	})

	t.Run("close_in_complete_present_after_sync_feedback_consumes_early_feedback", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		var deliveredSubID uint64
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{
				plat:   plat,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
				target: platform.SurfaceTarget{Binder: fakeBinder{}},
				preparePresentFn: func() platform.PresentationFrame {
					return &fakePresFrame{id: 1}
				},
				completePresentFn: func(platform.PresentationFrame, bool) {
					fw.h.Closed()
				},
			}
			return fakeRealWindowExtended{fw}, nil
		}
		gpuBE := &measuredFakeGPUBackend{
			setup: func(s *measuredFakeRenderSurface) {
				s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
					now := time.Now()
					timing.PresentReturned = now
					s.mu.Lock()
					deliveredSubID = s.lastSubID
					s.mu.Unlock()
					deliverFakePresented(fw, platform.PresentationFeedback{
						FrameID:     deliveredSubID,
						PresentedAt: now.Add(4 * time.Millisecond),
					})
					return nil
				}
			},
		}

		var rec *metricsRecorder
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
			if err != nil {
				return err
			}
			rec = w.enableMetrics()
			fw.h.Frame(platform.FrameInfo{Signal: time.Now().Add(-2 * time.Millisecond)})
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		frames := rec.Drain()
		if len(frames) != 1 || frames[0].NoFeedback || !frames[0].HasGlassLatency {
			t.Fatalf("sync feedback + close in CompletePresent = %+v, want GlassLatency & NoFeedback=false", frames)
		}
	})

	t.Run("close_after_presented_without_feedback_marks_no_feedback", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{
				plat:   plat,
				opts:   opts,
				h:      h,
				width:  opts.Width,
				height: opts.Height,
				scale:  1,
				target: platform.SurfaceTarget{Binder: fakeBinder{}},
				preparePresentFn: func() platform.PresentationFrame {
					return &fakePresFrame{id: 1}
				},
				completePresentFn: func(platform.PresentationFrame, bool) {
					fw.h.Closed()
				},
			}
			return fakeRealWindowExtended{fw}, nil
		}
		gpuBE := &measuredFakeGPUBackend{}

		var rec *metricsRecorder
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()))
			if err != nil {
				return err
			}
			rec = w.enableMetrics()
			fw.h.Frame(platform.FrameInfo{Signal: time.Now()})
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		frames := rec.Drain()
		if len(frames) != 1 || !frames[0].NoFeedback {
			t.Fatalf("presented without feedback before close = %+v, want NoFeedback=true", frames)
		}
	})

	t.Run("stop_profile_detaches_live_windows_and_releases_trace_on_unwind", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(profileEnv, dir)

		var traceBuf bytes.Buffer
		if err := trace.Start(&traceBuf); err != nil {
			t.Fatalf("trace.Start: %v", err)
		}
		defer trace.Stop()

		a := NewApp()
		a.startProfile()
		if a.appProfile.profile == nil {
			t.Fatal("expected active profile session")
		}
		hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         a,
			Root:        Div().Style(NewStyle().Width(100).Height(100).Build()),
			Width:       100,
			Height:      100,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		w := hc.win
		a.profileAttachWindow(w, time.Now())

		// Open an active frame (creates trace.Task & trace.Region under trace.Start).
		saved := w.metricFrameBegin(false)
		if w.metrics.cur.task == nil || w.metrics.cur.region == nil {
			t.Fatal("expected active trace task and region")
		}

		// Simulate abnormal unwind calling stopProfile while window and active frame remain live.
		a.stopProfile()
		if w.metrics.recorder != nil {
			t.Fatal("stopProfile must detach live window recorder before closing files")
		}
		// Closing the active frame after recorder detachment must not write closed files,
		// must release task/region, and must zero s.cur.
		w.metricFrameEndRestore(false, saved)
		if w.metrics.cur.active != nil || w.metrics.cur.task != nil || w.metrics.cur.region != nil {
			t.Fatalf("activeFrameState not zeroed after detached frame end: %+v", w.metrics.cur)
		}
		hc.Close()

		// Detaching with a mismatched session is a no-op; detaching with idle
		// committedInput flushes it before clearing recorder.
		p1, err := startProfileSessionWithInterval(t.TempDir(), 0, time.Hour, "inline")
		if err != nil {
			t.Fatalf("startProfileSessionWithInterval p1: %v", err)
		}
		defer func() { _ = p1.stop() }()
		p2, err := startProfileSessionWithInterval(t.TempDir(), 0, time.Hour, "inline")
		if err != nil {
			t.Fatalf("startProfileSessionWithInterval p2: %v", err)
		}
		defer func() { _ = p2.stop() }()
		hc2 := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         NewApp(),
			Root:        Div().Style(NewStyle().Width(100).Height(100).Build()),
			Width:       100,
			Height:      100,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		defer hc2.Close()
		w2 := hc2.win
		w2.metrics.bindRecorder(newMetricsRecorder(p1), "w2")
		w2.metrics.committedInput = inputMetrics{Events: 1}
		// Mismatched profile session must leave recorder intact.
		w2.metricDetachProfile(p2)
		if w2.metrics.recorder == nil {
			t.Fatal("metricDetachProfile detached mismatched profile session")
		}
		// Matching profile session with no active frame flushes committedInput and detaches.
		w2.metricDetachProfile(p1)
		if w2.metrics.recorder != nil || w2.metrics.committedInput.Events != 0 {
			t.Fatalf("metricDetachProfile did not flush committedInput and detach: rec=%v ev=%d", w2.metrics.recorder, w2.metrics.committedInput.Events)
		}

		// metricFlushPending absorbs queued pending inputs still sitting in w.input.queue.
		w2.enableMetrics()
		w2.input.queue.events = append(w2.input.queue.events, pendingInput{
			kind:   inputKindKey,
			metric: pendingInputMetric{valid: true, events: 1, at: time.Now()},
		})
		w2.metricFlushPending()
		if w2.input.queue.events[0].metric.valid {
			t.Fatal("metricFlushPending did not clear queued input metric")
		}
	})

	t.Run("flush_pending_finalizes_without_closed_flag", func(t *testing.T) {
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
		w.metricSetHasPresentationBinder(true)

		// 1. Idle window with w.closed == false: direct metricFlushPending finalizes immediately.
		rec := w.enableMetrics()
		subID := nextPresentationSubmitID()
		w.metricManagedFrameBegin(time.Now().Add(-4*time.Millisecond), 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(subID, time.Now().Add(-2*time.Millisecond))
		w.metricManagedFrameEnd()
		w.metrics.committedInput = inputMetrics{Events: 1, HasWait: true, Wait: time.Millisecond}

		if w.closed {
			t.Fatal("expected w.closed == false before direct metricFlushPending")
		}
		w.metricFlushPending()
		if w.metrics.recorder != nil || w.metrics.flushPending || w.metrics.stagedCount != 0 || w.metrics.committedInput.Events != 0 {
			t.Fatalf("metricFlushPending with w.closed==false did not finalize: rec=%v flushPending=%v staged=%d ev=%d",
				w.metrics.recorder != nil, w.metrics.flushPending, w.metrics.stagedCount, w.metrics.committedInput.Events)
		}
		frames := rec.Drain()
		if len(frames) != 2 || !frames[0].NoFeedback || frames[1].Input.Events != 1 || frames[1].Input.HasDiscrete {
			t.Fatalf("direct metricFlushPending frames = %+v, want [NoFeedback staged frame, count-only Events=1]", frames)
		}

		// 2. Active input dispatch with w.closed == false throughout: phase 1 sets flushPending
		// and defers finalize; phase 2 in metricInputEnd finalizes without setting w.closed.
		rec2 := w.enableMetrics()
		sIn := w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: time.Now().Add(-3 * time.Millisecond)})
		w.metricInvalidated()
		w.metricFlushPending()
		if w.closed || w.metrics.recorder == nil || !w.metrics.flushPending {
			t.Fatalf("phase 1 under active input mismatch: closed=%v rec=%v flushPending=%v",
				w.closed, w.metrics.recorder != nil, w.metrics.flushPending)
		}
		// Preflush finish while flushPending == true (w.closed == false) must count-only absorb
		// rather than restoring s.input.cur.
		sPref := w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: time.Now().Add(-2 * time.Millisecond)})
		tokPref := w.metricSuspendPendingInputForPreflush()
		w.metricFinishPreflushInput(tokPref, true)
		if w.metrics.input.cur.active {
			t.Fatal("metricFinishPreflushInput restored active input while flushPending == true")
		}
		w.metricInputEnd(sPref, true)
		if w.metrics.recorder == nil || !w.metrics.flushPending {
			t.Fatal("inner metricInputEnd finalized prematurely while outer input remained active")
		}
		w.metricInputEnd(sIn, true)
		if w.closed || w.metrics.recorder != nil || w.metrics.flushPending {
			t.Fatalf("outer metricInputEnd with w.closed==false did not finalize: closed=%v rec=%v flushPending=%v",
				w.closed, w.metrics.recorder != nil, w.metrics.flushPending)
		}
		frames2 := rec2.Drain()
		if len(frames2) != 1 || frames2[0].Input.Events != 2 || frames2[0].Input.HasDiscrete {
			t.Fatalf("deferred input finalize frames = %+v, want 1 count-only row with Events=2", frames2)
		}

		// 3. Active awaiting-feedback frame with w.closed == false throughout: phase 1 sets
		// flushPending; subsequent feedback/expire/timer paths short-circuit; frame end emits
		// NoFeedback directly without staging and finalizes.
		rec3 := w.enableMetrics()
		subID3 := nextPresentationSubmitID()
		w.metricManagedFrameBegin(time.Now().Add(-5*time.Millisecond), 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(subID3, time.Now().Add(-2*time.Millisecond))
		w.metricFlushPending()
		if w.closed || w.metrics.recorder == nil || !w.metrics.flushPending {
			t.Fatalf("phase 1 under active frame mismatch: closed=%v rec=%v flushPending=%v",
				w.closed, w.metrics.recorder != nil, w.metrics.flushPending)
		}
		w.metricPresentationFeedback(platform.PresentationFeedback{
			FrameID:     subID3,
			PresentedAt: time.Now(),
		})
		w.metricExpireFeedback()
		w.scheduleFeedbackExpireTimer()
		if w.metrics.earlyCount != 0 || w.timers.hasInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey) {
			t.Fatalf("closing window accepted feedback or armed timer: early=%d timer=%v",
				w.metrics.earlyCount, w.timers.hasInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey))
		}
		w.metricManagedFrameEnd()
		if w.closed || w.metrics.recorder != nil || w.metrics.flushPending || w.metrics.stagedCount != 0 {
			t.Fatalf("active frame end with w.closed==false did not finalize cleanly: closed=%v rec=%v flushPending=%v staged=%d",
				w.closed, w.metrics.recorder != nil, w.metrics.flushPending, w.metrics.stagedCount)
		}
		frames3 := rec3.Drain()
		if len(frames3) != 1 || !frames3[0].NoFeedback {
			t.Fatalf("active frame flushPending frames = %+v, want 1 NoFeedback frame", frames3)
		}

		// 4. Nested active frames with w.closed == false throughout: inner DiscreteFlush end
		// emits without finalizing; outer frame end finalizes cleanly.
		rec4 := w.enableMetrics()
		subID4 := nextPresentationSubmitID()
		w.metricManagedFrameBegin(time.Now().Add(-5*time.Millisecond), 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(subID4, time.Now().Add(-2*time.Millisecond))
		sNested := w.metricFrameBegin(true)
		w.metricFlushPending()
		w.metricFrameEndRestore(true, sNested)
		if w.closed || w.metrics.recorder == nil || !w.metrics.flushPending {
			t.Fatalf("nested inner frame end finalized prematurely: closed=%v rec=%v flushPending=%v",
				w.closed, w.metrics.recorder != nil, w.metrics.flushPending)
		}
		w.metricManagedFrameEnd()
		if w.closed || w.metrics.recorder != nil || w.metrics.flushPending || w.metrics.stagedCount != 0 {
			t.Fatalf("nested outer frame end did not finalize: closed=%v rec=%v flushPending=%v staged=%d",
				w.closed, w.metrics.recorder != nil, w.metrics.flushPending, w.metrics.stagedCount)
		}
		frames4 := rec4.Drain()
		if len(frames4) != 2 || !frames4[0].DiscreteFlush || !frames4[1].NoFeedback {
			t.Fatalf("nested flushPending frames = %+v, want [DiscreteFlush, NoFeedback]", frames4)
		}

		// 5. Rebinding a new recorder clears any stale flushPending and restores normal staging.
		w.metrics.flushPending = true
		rec5 := w.enableMetrics()
		if w.metrics.flushPending {
			t.Fatal("bindRecorder did not clear stale flushPending")
		}
		subID5 := nextPresentationSubmitID()
		w.metricManagedFrameBegin(time.Now().Add(-3*time.Millisecond), 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(subID5, time.Now().Add(-1*time.Millisecond))
		w.metricManagedFrameEnd()
		if w.metrics.stagedCount != 1 || w.metrics.recorder == nil {
			t.Fatalf("rebound recorder failed to stage normally: staged=%d rec=%v", w.metrics.stagedCount, w.metrics.recorder != nil)
		}
		w.metricFlushPending()
		_ = rec5.Drain()
	})
}

func TestProfileQueueBounded(t *testing.T) {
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
	w.metricSetHasPresentationBinder(true)
	rec := w.enableMetrics()

	// 1. Exact cap=32 and cap+1=33 staged queue boundary: 33rd evicts oldest with NoFeedback=true
	// and ends any trace.Task held by the evicted head.
	var traceBuf bytes.Buffer
	tracing := trace.Start(&traceBuf) == nil
	ids := make([]uint64, maxStagedFeedbackQueue+1)
	for i := range ids {
		id := nextPresentationSubmitID()
		ids[i] = id
		w.metricManagedFrameBegin(time.Now(), 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(id, time.Now())
		w.metricManagedFrameEnd()
	}
	if tracing {
		trace.Stop()
	}
	if w.metrics.stagedCount != maxStagedFeedbackQueue {
		t.Fatalf("stagedCount = %d, want %d", w.metrics.stagedCount, maxStagedFeedbackQueue)
	}
	evicted := rec.Drain()
	if len(evicted) != 1 || !evicted[0].NoFeedback {
		t.Fatalf("33rd staged frame must evict oldest with NoFeedback=true, got %+v", evicted)
	}

	// Evict one more with a matching earlyFeedback pre-loaded to cover early match on eviction.
	nextID := nextPresentationSubmitID()
	w.metrics.pushEarlyFeedback(platform.PresentationFeedback{
		FrameID:     ids[1],
		PresentedAt: time.Now().Add(2 * time.Millisecond),
	})
	w.metricManagedFrameBegin(time.Now(), 0)
	_ = w.metricFrameBegin(false)
	w.metricFrameCommit(true)
	w.metricFrameHandoff()
	w.metricSurfaceSucceeded(nextID, time.Now())
	w.metricManagedFrameEnd()
	evicted2 := rec.Drain()
	if len(evicted2) != 1 || evicted2[0].NoFeedback || !evicted2[0].HasGlassLatency {
		t.Fatalf("evicted frame with early feedback should consume feedback, got %+v", evicted2)
	}

	// Flush remaining via close phase 1.
	w.metricFlushPending()
	_ = rec.Drain()

	// 2. Exact cap=8 and cap+1=9 earlyFeedback ring buffer boundary + duplicate FrameID update.
	rec2 := w.enableMetrics()
	baseID := nextPresentationSubmitID()
	for i := range maxEarlyFeedbackSlots + 1 {
		w.metricPresentationFeedback(platform.PresentationFeedback{
			FrameID:     baseID + uint64(i),
			PresentedAt: time.Now().Add(time.Duration(i+1) * time.Millisecond),
		})
	}
	// Duplicate FrameID updates in place without growing count.
	w.metricPresentationFeedback(platform.PresentationFeedback{
		FrameID:     baseID + uint64(maxEarlyFeedbackSlots),
		PresentedAt: time.Now().Add(20 * time.Millisecond),
	})
	if w.metrics.earlyCount != maxEarlyFeedbackSlots {
		t.Fatalf("earlyCount = %d, want %d", w.metrics.earlyCount, maxEarlyFeedbackSlots)
	}
	// Oldest (baseID) was overwritten by 9th entry; baseID+1..baseID+8 survive.
	if _, ok := w.metrics.takeEarlyFeedback(baseID); ok {
		t.Fatal("oldest earlyFeedback slot was not evicted on 9th insert")
	}
	if _, ok := w.metrics.takeEarlyFeedback(baseID + 1); !ok {
		t.Fatal("second earlyFeedback slot missing")
	}
	_ = rec2
}

func TestProfileFeedbackTimerLifecycle(t *testing.T) {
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
	w.metricSetHasPresentationBinder(true)
	rec := w.enableMetrics()

	baseNow := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	w.pipeline.now = baseNow

	// 1. Frame awaiting feedback arms internalTimerMetricsFeedback; receiving feedback cancels timer immediately.
	id1 := nextPresentationSubmitID()
	w.metricManagedFrameBegin(baseNow, 0)
	_ = w.metricFrameBegin(false)
	w.metricFrameCommit(true)
	w.metricFrameHandoff()
	w.metricSurfaceSucceeded(id1, baseNow.Add(time.Millisecond))
	w.metricManagedFrameEnd()

	if !w.timers.hasInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey) {
		t.Fatal("expected internalTimerMetricsFeedback armed while awaiting feedback")
	}
	// Non-waiting frame (e.g., DiscreteFlush) while stagedCount > 0 stages in order without arming extra waiting.
	sDF := w.metricFrameBegin(true)
	w.metricFrameCommit(false)
	w.metricFrameEndRestore(true, sDF)
	if w.metrics.stagedCount != 2 {
		t.Fatalf("stagedCount = %d, want 2", w.metrics.stagedCount)
	}

	w.metricPresentationFeedback(platform.PresentationFeedback{
		FrameID:     id1,
		PresentedAt: baseNow.Add(5 * time.Millisecond),
	})
	if w.metrics.stagedCount != 0 {
		t.Fatalf("stagedCount after feedback = %d, want 0", w.metrics.stagedCount)
	}
	if w.timers.hasInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey) {
		t.Fatal("internalTimerMetricsFeedback must be cancelled immediately when staged drains to 0")
	}
	got := rec.Drain()
	if len(got) != 2 || got[0].NoFeedback || !got[0].HasGlassLatency || !got[1].DiscreteFlush {
		t.Fatalf("ordered flush after feedback mismatch: %+v", got)
	}

	// 2. Discarded feedback sets NoFeedback=true immediately.
	idDisc := nextPresentationSubmitID()
	w.metricManagedFrameBegin(baseNow, 0)
	_ = w.metricFrameBegin(false)
	w.metricFrameCommit(true)
	w.metricFrameHandoff()
	w.metricSurfaceSucceeded(idDisc, baseNow.Add(time.Millisecond))
	w.metricManagedFrameEnd()
	w.metricPresentationFeedback(platform.PresentationFeedback{FrameID: idDisc, Discarded: true})
	discFrames := rec.Drain()
	if len(discFrames) != 1 || !discFrames[0].NoFeedback {
		t.Fatalf("discarded feedback mismatch: %+v", discFrames)
	}

	// 3. Out-of-order: 2 newer valid feedbacks expire skipped older frame as NoFeedback.
	idA := nextPresentationSubmitID()
	idB := nextPresentationSubmitID()
	idC := nextPresentationSubmitID()
	for _, id := range []uint64{idA, idB, idC} {
		w.metricManagedFrameBegin(baseNow, 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(id, baseNow.Add(time.Millisecond))
		w.metricManagedFrameEnd()
	}
	w.metricPresentationFeedback(platform.PresentationFeedback{FrameID: idB, PresentedAt: baseNow.Add(4 * time.Millisecond)})
	w.metricPresentationFeedback(platform.PresentationFeedback{FrameID: idC, PresentedAt: baseNow.Add(6 * time.Millisecond)})
	ooo := rec.Drain()
	if len(ooo) != 3 || !ooo[0].NoFeedback || ooo[1].NoFeedback || ooo[2].NoFeedback {
		t.Fatalf("out-of-order expiration mismatch: %+v", ooo)
	}

	// 4. 250ms timeout fires via internalTimerMetricsFeedback and flushes with NoFeedback=true.
	idTimeout := nextPresentationSubmitID()
	w.metricManagedFrameBegin(baseNow, 0)
	_ = w.metricFrameBegin(false)
	w.metricFrameCommit(true)
	w.metricFrameHandoff()
	w.metricSurfaceSucceeded(idTimeout, baseNow.Add(time.Millisecond))
	w.metricManagedFrameEnd()

	hc.Advance(feedbackWaitTimeout)
	timedOut := rec.Drain()
	if len(timedOut) != 1 || !timedOut[0].NoFeedback {
		t.Fatalf("250ms feedback timeout mismatch: %+v", timedOut)
	}
	if w.timers.hasInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey) {
		t.Fatal("timer remained armed after timeout drain")
	}

	// 5. Feedback with PresentedAt before signal & presentReturned yields NoFeedback=true
	// and must not forge Input.ContinuousGlass or Input.DiscreteGlass.
	idEarlyTs := nextPresentationSubmitID()
	w.metricManagedFrameBegin(baseNow.Add(10*time.Millisecond), 0)
	_ = w.metricFrameBegin(false)
	w.metrics.cur.frame.Input.add(&inputSample{
		active:   true,
		discrete: true,
		events:   1,
		at:       baseNow.Add(-5 * time.Millisecond),
		wait:     time.Millisecond,
		hasWait:  true,
	})
	w.metrics.cur.frame.Input.add(&inputSample{
		active:   true,
		discrete: false,
		events:   1,
		at:       baseNow.Add(-4 * time.Millisecond),
		wait:     time.Millisecond,
		hasWait:  true,
	})
	w.metricFrameCommit(true)
	w.metricFrameHandoff()
	w.metricSurfaceSucceeded(idEarlyTs, baseNow.Add(12*time.Millisecond))
	w.metricManagedFrameEnd()
	w.metricPresentationFeedback(platform.PresentationFeedback{FrameID: idEarlyTs, PresentedAt: baseNow})
	earlyTsFrames := rec.Drain()
	if len(earlyTsFrames) != 1 || !earlyTsFrames[0].NoFeedback ||
		earlyTsFrames[0].Input.HasContinuousGlass || earlyTsFrames[0].Input.HasDiscreteGlass {
		t.Fatalf("non-monotonic feedback timestamp should set NoFeedback=true and clear input glass latencies, got %+v", earlyTsFrames)
	}

	// 6. Frame without submission on binder-enabled window never arms timer or sets NoFeedback.
	w.metricManagedFrameBegin(baseNow, 0)
	_ = w.metricFrameBegin(false)
	w.metricFrameCommit(true)
	w.metricManagedFrameEnd()
	if w.timers.hasInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey) || w.metrics.stagedCount != 0 {
		t.Fatal("unsubmitted frame must not stage or arm feedback timer")
	}
	unsub := rec.Drain()
	if len(unsub) != 1 || unsub[0].NoFeedback {
		t.Fatalf("unsubmitted frame mismatch: %+v", unsub)
	}

	// 7. Non-monotonic submitID order in staged queue exercises max2 update (id < max1 && id > max2)
	// and expires earlier missing frames.
	ooA := nextPresentationSubmitID()
	ooB := nextPresentationSubmitID()
	ooC := nextPresentationSubmitID()
	ooD := nextPresentationSubmitID()
	// Enqueue order: ooA (missing), ooD (max1), ooC (max2 < max1), ooB (missing).
	for i, sid := range []uint64{ooA, ooD, ooC, ooB} {
		w.metricManagedFrameBegin(baseNow.Add(time.Duration(i)*time.Millisecond), 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(sid, baseNow.Add(time.Duration(i+1)*time.Millisecond))
		w.metricManagedFrameEnd()
	}
	// Deliver feedback for ooD first, then ooC -> loop sees ooD (max1) before ooC (max2 < max1),
	// expiring ooA (< max2) while ooB (< max2) also expires.
	w.metricPresentationFeedback(platform.PresentationFeedback{FrameID: ooD, PresentedAt: baseNow.Add(20 * time.Millisecond)})
	w.metricPresentationFeedback(platform.PresentationFeedback{FrameID: ooC, PresentedAt: baseNow.Add(15 * time.Millisecond)})
	ooFrames := rec.Drain()
	if len(ooFrames) != 4 || !ooFrames[0].NoFeedback || ooFrames[1].NoFeedback || ooFrames[2].NoFeedback || !ooFrames[3].NoFeedback {
		t.Fatalf("non-monotonic out-of-order feedback expiry mismatch: %+v", ooFrames)
	}

	// 8. Early feedback consumed in emitOrStageActiveFrame carries hasFeedback/feedbackDiscarded
	// so two newer synchronous feedbacks unblock a stalled head immediately while discarded ones do not.
	earlyHeadID := nextPresentationSubmitID()
	w.metricManagedFrameBegin(baseNow, 0)
	_ = w.metricFrameBegin(false)
	w.metricFrameCommit(true)
	w.metricFrameHandoff()
	w.metricSurfaceSucceeded(earlyHeadID, baseNow.Add(time.Millisecond))
	w.metricManagedFrameEnd()

	for _, delta := range []time.Duration{4 * time.Millisecond, 6 * time.Millisecond} {
		sid := nextPresentationSubmitID()
		w.metricManagedFrameBegin(baseNow, 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(sid, baseNow.Add(time.Millisecond))
		// Synchronous feedback arrives during Render before emitOrStageActiveFrame runs.
		w.metricPresentationFeedback(platform.PresentationFeedback{
			FrameID:     sid,
			PresentedAt: baseNow.Add(delta),
		})
		w.metricManagedFrameEnd()
	}
	if w.metrics.stagedCount != 0 {
		t.Fatalf("stagedCount after two valid early feedbacks = %d, want 0", w.metrics.stagedCount)
	}
	if w.timers.hasInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey) {
		t.Fatal("feedback timer remained armed after early-feedback out-of-order unblock")
	}
	earlyOOO := rec.Drain()
	if len(earlyOOO) != 3 || !earlyOOO[0].NoFeedback || earlyOOO[1].NoFeedback || earlyOOO[2].NoFeedback {
		t.Fatalf("early-feedback out-of-order unblock mismatch: %+v", earlyOOO)
	}

	// Discarded early feedbacks must NOT unblock a stalled head.
	discHeadID := nextPresentationSubmitID()
	w.metricManagedFrameBegin(baseNow, 0)
	_ = w.metricFrameBegin(false)
	w.metricFrameCommit(true)
	w.metricFrameHandoff()
	w.metricSurfaceSucceeded(discHeadID, baseNow.Add(time.Millisecond))
	w.metricManagedFrameEnd()
	for range feedbackOutOfOrderFrames {
		sid := nextPresentationSubmitID()
		w.metricManagedFrameBegin(baseNow, 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(sid, baseNow.Add(time.Millisecond))
		w.metricPresentationFeedback(platform.PresentationFeedback{
			FrameID:   sid,
			Discarded: true,
		})
		w.metricManagedFrameEnd()
	}
	if w.metrics.stagedCount != 3 {
		t.Fatalf("discarded early feedbacks wrongly unblocked head: stagedCount=%d, want 3", w.metrics.stagedCount)
	}
	if !w.timers.hasInternalTimer(internalTimerMetricsFeedback, metricsFeedbackTimerKey) {
		t.Fatal("feedback timer should remain armed when newer early feedbacks are discarded")
	}
	w.metricPresentationFeedback(platform.PresentationFeedback{
		FrameID:     discHeadID,
		PresentedAt: baseNow.Add(8 * time.Millisecond),
	})
	discDrain := rec.Drain()
	if len(discDrain) != 3 || discDrain[0].NoFeedback || !discDrain[1].NoFeedback || !discDrain[2].NoFeedback {
		t.Fatalf("drain after head feedback mismatch: %+v", discDrain)
	}

	// Ensure context.Background() trace task handoff path is covered when task != nil.
	var traceBuf bytes.Buffer
	if err := trace.Start(&traceBuf); err == nil {
		idTr := nextPresentationSubmitID()
		w.metricManagedFrameBegin(baseNow, 0)
		_ = w.metricFrameBegin(false)
		w.metricFrameCommit(true)
		w.metricFrameHandoff()
		w.metricSurfaceSucceeded(idTr, baseNow.Add(time.Millisecond))
		w.metricManagedFrameEnd()
		// Ready non-waiting frame with task ends its task immediately on stage.
		sTr := w.metricFrameBegin(true)
		w.metricFrameCommit(false)
		w.metricFrameEndRestore(true, sTr)
		w.metricPresentationFeedback(platform.PresentationFeedback{FrameID: idTr, PresentedAt: baseNow.Add(3 * time.Millisecond)})
		trace.Stop()
		_ = context.Background()
	}
}
