//go:build ambi_metrics

package ui

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type revokeOnConfigureSurface struct {
	onConfigure func()
	rendered    int
}

func currentPresentationSubmitID() uint64 { return uint64(nextPresentationSubmitSeq.Load()) }

func (d *spyAcquireDevice) lastAcquiredID() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.acquired) == 0 {
		return 0
	}
	return d.acquired[len(d.acquired)-1]
}

func enableMetricsForPresentationTest(w *windowRuntime) {
	if w != nil && w.metricsState.recorder == nil {
		w.metricsState.recorder = newMetricsRecorder(nil)
	}
}

func (s *revokeOnConfigureSurface) Configure(int, int) error {
	if s.onConfigure != nil {
		s.onConfigure()
	}
	return nil
}

func (s *revokeOnConfigureSurface) Render(*scene.Scene, scene.GlyphRasterizer) error {
	s.rendered++
	return nil
}

func (*revokeOnConfigureSurface) Close() {}

func setupFeedbackMetricsWindow(t *testing.T, withBinder bool) (*Headless, *platformHandler, *spyAcquireDevice, *spyPresentationBinder) {
	t.Helper()
	return setupFeedbackMetricsView(t, withBinder, newView(func(*Cx) Element { return Div().ID("root").Size(320) }))
}

func setupFeedbackMetricsView(t *testing.T, withBinder bool, v View) (*Headless, *platformHandler, *spyAcquireDevice, *spyPresentationBinder) {
	t.Helper()
	binder := &spyPresentationBinder{}
	dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
	backend := newWebGPUTestBackend(dev)

	h := NewHeadless(v, HeadlessOptions{ManualClock: true})
	t.Cleanup(h.Close)

	w := h.w
	var target platform.SurfaceTarget
	if withBinder {
		target.Binder = binder
	}
	pw := &fakeThreadedWindow{target: target}
	w.plat = pw
	var err error
	w.surface, err = backend.newSurface(pw.Target())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.surface.Configure(320, 240); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.surface.Close)
	w.metricsState.recorder = newMetricsRecorder(nil)
	return h, (*platformHandler)(w), dev, binder
}

func TestPresentationFeedbackMetricsScenarios(t *testing.T) {
	t.Run("normal and late feedback populate glass_ms and queue_ms", func(t *testing.T) {
		h, handler, dev, _ := setupFeedbackMetricsWindow(t, true)
		w := h.w
		rec := w.metricsState.recorder

		sig1 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig1})
		if w.visualGen == 0 {
			t.Fatal("expected first frame to commit a nonzero visualGen")
		}
		// Nothing drained yet because feedback has not arrived.
		if got := rec.Drain(); len(got) != 0 {
			t.Fatalf("expected row to wait for feedback, drained %d", len(got))
		}
		gen1 := w.visualGen
		sub1 := dev.lastAcquiredID()
		if sub1 == 0 {
			t.Fatal("expected nonzero submitID")
		}

		// Deliver feedback 25ms after signal (still within 250ms timeout).
		h.Advance(100 * time.Millisecond)
		handler.Presented(platform.PresentationFeedback{
			FrameID:     sub1,
			PresentedAt: sig1.Add(25 * time.Millisecond),
		})
		rows := rec.Drain()
		if len(rows) != 1 || rows[0].Gen != gen1 {
			t.Fatalf("expected 1 drained row for gen %d, got %+v", gen1, rows)
		}
		m := rows[0]
		if !m.HasGlassLatency || m.GlassLatency != 25*time.Millisecond {
			t.Fatalf("GlassLatency = %v (has=%v), want 25ms", m.GlassLatency, m.HasGlassLatency)
		}
		if !m.HasQueueLatency || m.QueueLatency <= 0 {
			t.Fatalf("QueueLatency = %v (has=%v), want positive queue latency", m.QueueLatency, m.HasQueueLatency)
		}
		if m.NoFeedback {
			t.Fatal("expected NoFeedback=false when valid feedback arrived")
		}
	})

	t.Run("out-of-order within tolerance matches without marking missing", func(t *testing.T) {
		h, handler, dev, _ := setupFeedbackMetricsWindow(t, true)
		w := h.w
		rec := w.metricsState.recorder

		sig1 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig1})
		gen1 := w.visualGen
		sub1 := dev.lastAcquiredID()

		h.Advance(16 * time.Millisecond)
		sig2 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig2})
		gen2 := w.visualGen
		sub2 := dev.lastAcquiredID()

		// Frame 2 feedback arrives before frame 1.
		handler.Presented(platform.PresentationFeedback{
			FrameID:     sub2,
			PresentedAt: sig2.Add(22 * time.Millisecond),
		})
		if got := rec.Drain(); len(got) != 0 {
			t.Fatalf("expected head gen %d to stay queued awaiting gen %d, got %d rows", gen2, gen1, len(got))
		}

		// Frame 1 feedback arrives shortly after.
		handler.Presented(platform.PresentationFeedback{
			FrameID:     sub1,
			PresentedAt: sig1.Add(30 * time.Millisecond),
		})
		rows := rec.Drain()
		if len(rows) != 2 || rows[0].Gen != gen1 || rows[1].Gen != gen2 {
			t.Fatalf("expected ordered rows [%d, %d], got %+v", gen1, gen2, rows)
		}
		if rows[0].NoFeedback || !rows[0].HasGlassLatency || rows[1].NoFeedback || !rows[1].HasGlassLatency {
			t.Fatalf("unexpected feedback flags on out-of-order pair: %+v", rows)
		}
	})

	t.Run("discarded and timer-driven timeout and multi-frame skip emit NoFeedback", func(t *testing.T) {
		h, handler, dev, _ := setupFeedbackMetricsWindow(t, true)
		w := h.w
		rec := w.metricsState.recorder

		// 1. Discarded frame flushes immediately as NoFeedback.
		sig1 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig1})
		gen1 := w.visualGen
		sub1 := dev.lastAcquiredID()
		handler.Presented(platform.PresentationFeedback{FrameID: sub1, Discarded: true})
		rows := rec.Drain()
		if len(rows) != 1 || rows[0].Gen != gen1 || !rows[0].NoFeedback || rows[0].HasGlassLatency || rows[0].HasQueueLatency {
			t.Fatalf("discarded frame = %+v, want NoFeedback with empty latencies", rows)
		}

		// 2. Missing frame expires after feedbackWaitTimeout (250ms) automatically via real timer without manual call.
		sig2 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig2})
		gen2 := w.visualGen
		h.Advance(feedbackWaitTimeout - 50*time.Millisecond)
		if got := rec.Drain(); len(got) != 0 {
			t.Fatalf("tail frame flushed prematurely before 250ms timeout: %+v", got)
		}
		h.Advance(50 * time.Millisecond)
		rows = rec.Drain()
		if len(rows) != 1 || rows[0].Gen != gen2 || !rows[0].NoFeedback {
			t.Fatalf("timed out frame = %+v, want NoFeedback", rows)
		}
		h.do(func() {
			if w.metricsState.feedbackExpireTimer != nil {
				t.Fatal("expected feedbackExpireTimer to stop once staged queue drained")
			}
		})

		// 3. Missing frame followed by >= 2 valid feedbacks flushes automatically.
		sig3 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig3})
		gen3 := w.visualGen

		sig4 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig4})
		gen4 := w.visualGen
		sub4 := dev.lastAcquiredID()

		sig5 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig5})
		gen5 := w.visualGen
		sub5 := dev.lastAcquiredID()

		handler.Presented(platform.PresentationFeedback{FrameID: sub4, PresentedAt: sig4.Add(18 * time.Millisecond)})
		if got := rec.Drain(); len(got) != 0 {
			t.Fatalf("after 1 later feedback, expected wait to continue, got %d rows", len(got))
		}
		handler.Presented(platform.PresentationFeedback{FrameID: sub5, PresentedAt: sig5.Add(19 * time.Millisecond)})
		rows = rec.Drain()
		if len(rows) != 3 {
			t.Fatalf("after 2 later feedbacks, expected 3 flushed rows, got %d", len(rows))
		}
		if rows[0].Gen != gen3 || !rows[0].NoFeedback {
			t.Fatalf("row[0] = %+v, want gen %d marked NoFeedback", rows[0], gen3)
		}
		if rows[1].Gen != gen4 || rows[1].NoFeedback || rows[2].Gen != gen5 || rows[2].NoFeedback {
			t.Fatalf("following rows should have valid feedback: %+v", rows[1:])
		}
	})

	t.Run("popup or non-binder surface is isolated and does not block", func(t *testing.T) {
		h, handler, _, _ := setupFeedbackMetricsWindow(t, false)
		w := h.w
		rec := w.metricsState.recorder

		sig := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig})
		rows := rec.Drain()
		if len(rows) != 1 || rows[0].NoFeedback || rows[0].HasGlassLatency || rows[0].HasQueueLatency {
			t.Fatalf("non-binder frame = %+v, want immediate row without feedback fields", rows)
		}
	})

	t.Run("negative queue skew marks NoFeedback cleanly without blank hole", func(t *testing.T) {
		h, handler, dev, _ := setupFeedbackMetricsWindow(t, true)
		w := h.w
		rec := w.metricsState.recorder

		sig := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig})
		sub := dev.lastAcquiredID()
		// PresentedAt precedes presentReturned (clock skew).
		handler.Presented(platform.PresentationFeedback{
			FrameID:     sub,
			PresentedAt: sig.Add(-time.Millisecond),
		})
		rows := rec.Drain()
		if len(rows) != 1 || !rows[0].NoFeedback || rows[0].HasQueueLatency || rows[0].HasGlassLatency {
			t.Fatalf("skewed feedback = %+v, want NoFeedback with cleared latencies", rows)
		}
	})

	t.Run("same logical generation replay uses distinct submitIDs without cross-contamination", func(t *testing.T) {
		h, handler, dev, binder := setupFeedbackMetricsWindow(t, true)
		w := h.w
		rec := w.metricsState.recorder

		// 1st attempt fails on Acquire (Timeout -> ErrSkipped -> CancelAcquire).
		dev.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusTimeout}}
		sig1 := time.Now()
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig1})
		binder.mu.Lock()
		cancels := slices.Clone(binder.cancels)
		binder.mu.Unlock()
		if len(cancels) != 1 || cancels[0] == 0 {
			t.Fatalf("expected failed acquire to cancel submitID, cancels=%v", cancels)
		}
		staleID := cancels[0]

		// 2nd attempt replays the same logical generation without committing a new frame.
		sig2 := time.Now()
		subSeq := nextNonZeroSubmitSeq()
		sub2 := uint64(subSeq)
		var presentedTime time.Time
		h.do(func() {
			w.visualStale = true
			w.metricFrameStart(false)
			w.metricFrameOutput(w.presented)
			w.metricFrameHandoff()
			timing := w.metricRenderTiming()
			sub := w.submission(w.presented)
			sub.submitSeq = subSeq
			sub.setFlag(submitTrackFeedback, true)
			sub.metrics.submitID = sub2
			err := inlineRenderExecutor{}.render(sub, timing).err
			if err != nil {
				t.Fatalf("replay render err = %v", err)
			}
			presentedTime = timing.PresentReturned
			w.metricSurfaceEnd(timing, sub.metrics.submitID, sig2, nil)
			w.metricFrameEnd()
		})
		if sub2 == staleID {
			t.Fatalf("replay reused stale submitID %d", sub2)
		}
		// Late feedback for canceled staleID must NOT resolve replay sub2.
		handler.Presented(platform.PresentationFeedback{
			FrameID:     staleID,
			PresentedAt: presentedTime.Add(5 * time.Millisecond),
		})
		// Drain the failed initial attempt first; replay sub2 must still be waiting.
		rows := rec.Drain()
		if len(rows) != 1 || rows[0].Gen != w.presented.gen || rows[0].HasQueueLatency {
			t.Fatalf("expected only initial failed row drained while replay waits, got %+v", rows)
		}

		handler.Presented(platform.PresentationFeedback{
			FrameID:     sub2,
			PresentedAt: presentedTime.Add(12 * time.Millisecond),
		})
		rows = rec.Drain()
		if len(rows) != 1 {
			t.Fatalf("expected 1 replay row after valid feedback, got %d", len(rows))
		}
		replay := rows[0]
		if replay.Gen != w.presented.gen || replay.NoFeedback || !replay.HasQueueLatency || replay.QueueLatency != 12*time.Millisecond {
			t.Fatalf("replay row = %+v, want Gen=%d QueueLatency=12ms NoFeedback=false", replay, w.presented.gen)
		}
	})

	t.Run("inline single-window close flushes staged CSV rows before App.Quit", func(t *testing.T) {
		dir := t.TempDir()
		p, err := startProfileSession(dir, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		app := newApp(nil, nil)
		app.gpu = backend
		app.profile = p
		app.executor = inlineRenderExecutor{}

		pw1 := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
		w1 := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("box1").Size(40)
		}))
		w1.plat = pw1
		var sErr error
		w1.surface, sErr = backend.newSurface(pw1.Target())
		if sErr != nil {
			t.Fatal(sErr)
		}
		_ = w1.surface.Configure(320, 240)
		app.windows = append(app.windows, w1)
		app.profileWindow(w1)

		pw2 := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
		w2 := newWindowRuntime(app, "w2", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("box2").Size(40)
		}))
		w2.plat = pw2
		app.windows = append(app.windows, w2)
		app.profileWindow(w2)

		w1.metricsState.setFrameSignal(time.Now())
		w1.markDirty()
		w1.produceFrame(true)

		// Closing w1 alone (while w2 stays open and App is not quitting) must flush w1's staged row.
		w1.closeRuntime()
		app.finishProfile()

		header, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
		if len(rows) != 1 {
			t.Fatalf("after closing single inline window, frames.csv has %d rows, want 1", len(rows))
		}
		if got := rows[0][slices.Index(header, "no_feedback")]; got != "1" {
			t.Fatalf("no_feedback = %q, want 1", got)
		}
	})

	t.Run("profileSession writes glass_ms queue_ms and no_feedback on flush", func(t *testing.T) {
		dir := t.TempDir()
		p, err := startProfileSession(dir, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		app.gpu = backend
		app.profile = p
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec

		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1, Binder: binder}}
		w := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("box").Size(40)
		}))
		app.windows = append(app.windows, w)
		app.profileWindow(w)
		w.plat = pw
		exec.registerWindow(w, pw.Target())

		// Gen 1 gets valid feedback; Gen 2 stays pending until finishProfile.
		sig1 := time.Now()
		w.metricsState.setFrameSignal(sig1)
		w.markDirty()
		w.produceFrame(true)
		waitForCond(t, "gen 1 submitted", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= 1
		})
		sub1 := dev.lastAcquiredID()
		handler := (*platformHandler)(w)
		handler.Presented(platform.PresentationFeedback{
			FrameID:     sub1,
			PresentedAt: time.Now().Add(20 * time.Millisecond),
		})

		sig2 := time.Now()
		w.metricsState.setFrameSignal(sig2)
		w.markDirty()
		w.produceFrame(true)
		waitForCond(t, "gen 2 submitted", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= 2
		})

		app.finishProfile()
		exec.shutdown(nil)

		header, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
		if !slices.Equal(header, frameColumns[:]) {
			t.Fatalf("header = %v, want %v", header, frameColumns[:])
		}
		if len(rows) != 2 {
			t.Fatalf("got %d rows, want 2", len(rows))
		}
		col := func(name string) int { return slices.Index(header, name) }
		if rows[0][col("glass_ms")] == "" || rows[0][col("queue_ms")] == "" {
			t.Fatalf("row 0 missing glass_ms or queue_ms: %v", rows[0])
		}
		if g, err := strconv.ParseFloat(rows[0][col("glass_ms")], 64); err != nil || g <= 0 {
			t.Fatalf("row 0 invalid glass_ms %q (%v)", rows[0][col("glass_ms")], err)
		}
		if q, err := strconv.ParseFloat(rows[0][col("queue_ms")], 64); err != nil || q <= 0 {
			t.Fatalf("row 0 invalid queue_ms %q (%v)", rows[0][col("queue_ms")], err)
		}
		if rows[0][col("no_feedback")] != "0" {
			t.Fatalf("row 0 with feedback should have no_feedback=0: %v", rows[0])
		}
		if rows[1][col("glass_ms")] != "" || rows[1][col("queue_ms")] != "" || rows[1][col("no_feedback")] != "1" {
			t.Fatalf("row 1 without feedback should have empty glass_ms/queue_ms and no_feedback=1: %v", rows[1])
		}
	})

	t.Run("earlyFeedback ring cap+1 wraparound and stagedOverflow queue cap+1 eviction", func(t *testing.T) {
		h, handler, dev, _ := setupFeedbackMetricsWindow(t, true)
		w := h.w
		rec := w.metricsState.recorder

		// 1. Exercise earlyFeedback (cap=8): duplicate update + cap+1 ring wraparound + takeEarlyFeedback hit.
		baseID := uint64(nextPresentationSubmitSeq.Load()) + 100
		t0 := time.Now()
		for i := range len(w.metricsState.earlyFeedback) {
			handler.Presented(platform.PresentationFeedback{
				FrameID:     baseID + uint64(i),
				PresentedAt: t0.Add(10 * time.Millisecond),
			})
		}
		// Update an existing slot in place before overflowing.
		handler.Presented(platform.PresentationFeedback{
			FrameID:     baseID + 2,
			PresentedAt: t0.Add(15 * time.Millisecond),
		})
		// Cap+1 (9th) distinct ID overwrites the oldest entry (baseID).
		handler.Presented(platform.PresentationFeedback{
			FrameID:     baseID + uint64(len(w.metricsState.earlyFeedback)),
			PresentedAt: t0.Add(12 * time.Millisecond),
		})
		h.do(func() {
			if _, ok := w.metricsState.takeEarlyFeedback(baseID); ok {
				t.Fatal("expected oldest earlyFeedback slot to be evicted on cap+1")
			}
			fb, ok := w.metricsState.takeEarlyFeedback(baseID + 2)
			if !ok || !fb.PresentedAt.Equal(t0.Add(15*time.Millisecond)) {
				t.Fatalf("expected updated mid-ring earlyFeedback entry, got ok=%v fb=%+v", ok, fb)
			}
			// Drain remaining early slots cleanly before queueing staged overflow frames.
			for i := 1; i <= len(w.metricsState.earlyFeedback); i++ {
				if i == 2 {
					continue
				}
				if _, ok := w.metricsState.takeEarlyFeedback(baseID + uint64(i)); !ok {
					t.Fatalf("expected earlyFeedback slot %d to remain retained", i)
				}
			}
		})

		// 2. Exercise stagedOverflow past maxStagedFeedbackQueue (32) -> 33rd (cap+1) evicts head.
		submitIDs := make([]uint64, 0, maxStagedFeedbackQueue+1)
		for range maxStagedFeedbackQueue {
			w.markDirty()
			handler.Frame(platform.FrameInfo{Signal: time.Now()})
			submitIDs = append(submitIDs, dev.lastAcquiredID())
		}
		if got := rec.Drain(); len(got) != 0 {
			t.Fatalf("at exact staged queue cap=%d, expected 0 evicted rows, got %d", maxStagedFeedbackQueue, len(got))
		}

		// Cap+1 submission evicts slot 0 with NoFeedback=true.
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: time.Now()})
		submitIDs = append(submitIDs, dev.lastAcquiredID())
		evicted := rec.Drain()
		if len(evicted) != 1 || !evicted[0].NoFeedback {
			t.Fatalf("at queue cap+1, expected 1 evicted NoFeedback row, got %+v", evicted)
		}

		// Deliver feedback matching an entry inside stagedOverflow (index >= 2) to verify overflow lookup.
		tailID := submitIDs[len(submitIDs)-1]
		handler.Presented(platform.PresentationFeedback{
			FrameID:     tailID,
			PresentedAt: time.Now().Add(8 * time.Millisecond),
		})
		h.do(func() {
			e := w.metricsState.findStagedByFeedbackID(tailID)
			if e == nil || !e.hasFeedback || e.awaitingFeedback {
				t.Fatalf("expected overflow tail %d resolved via findStagedByFeedbackID, got %+v", tailID, e)
			}
		})
	})

	t.Run("lagged presentReturned retains glass_ms without marking NoFeedback", func(t *testing.T) {
		dir := t.TempDir()
		p, err := startProfileSession(dir, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		app.gpu = backend
		app.profile = p
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec

		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1, Binder: binder}}
		w := newWindowRuntime(app, "w-glass", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("box").Size(40)
		}))
		app.windows = append(app.windows, w)
		app.profileWindow(w)
		w.plat = pw
		exec.registerWindow(w, pw.Target())

		// signal <= feedbackAt < presentReturned: queue_ms must stay unset,
		// glass_ms must be preserved, and NoFeedback stays 0.
		sig := time.Now().Add(-50 * time.Millisecond)
		w.metricsState.setFrameSignal(sig)
		w.markDirty()
		w.produceFrame(true)
		waitForCond(t, "frame presented", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= 1
		})
		subID := dev.lastAcquiredID()
		handler := (*platformHandler)(w)
		handler.Presented(platform.PresentationFeedback{
			FrameID:     subID,
			PresentedAt: sig.Add(10 * time.Millisecond),
		})

		app.finishProfile()
		exec.shutdown(nil)

		header, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
		col := func(name string) int { return slices.Index(header, name) }
		if len(rows) != 1 {
			t.Fatalf("got %d rows, want 1", len(rows))
		}
		if rows[0][col("glass_ms")] == "" {
			t.Fatalf("expected non-empty glass_ms when signal <= feedbackAt < presentReturned: %v", rows[0])
		}
		if g, err := strconv.ParseFloat(rows[0][col("glass_ms")], 64); err != nil || g < 9.0 {
			t.Fatalf("glass_ms = %q (%v), want ~10ms", rows[0][col("glass_ms")], err)
		}
		if rows[0][col("queue_ms")] != "" {
			t.Fatalf("expected empty queue_ms when feedbackAt < presentReturned, got %q", rows[0][col("queue_ms")])
		}
		if rows[0][col("no_feedback")] != "0" {
			t.Fatalf("expected no_feedback=0 when glass_ms is valid, got %q", rows[0][col("no_feedback")])
		}
	})

	t.Run("feedbackAt preceding signal marks NoFeedback", func(t *testing.T) {
		dir := t.TempDir()
		p, err := startProfileSession(dir, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		app.gpu = backend
		app.profile = p
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec

		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1, Binder: binder}}
		w := newWindowRuntime(app, "w-skew", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("box").Size(40)
		}))
		app.windows = append(app.windows, w)
		app.profileWindow(w)
		w.plat = pw
		exec.registerWindow(w, pw.Target())

		// feedbackAt < signal (and < presentReturned): both latencies unusable -> NoFeedback=true.
		sig := time.Now().Add(-10 * time.Millisecond)
		w.metricsState.setFrameSignal(sig)
		w.markDirty()
		w.produceFrame(true)
		waitForCond(t, "frame presented", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= 1
		})
		subID := dev.lastAcquiredID()
		handler := (*platformHandler)(w)
		handler.Presented(platform.PresentationFeedback{
			FrameID:     subID,
			PresentedAt: sig.Add(-20 * time.Millisecond),
		})

		app.finishProfile()
		exec.shutdown(nil)

		header, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
		col := func(name string) int { return slices.Index(header, name) }
		if len(rows) != 1 {
			t.Fatalf("got %d rows, want 1", len(rows))
		}
		if rows[0][col("glass_ms")] != "" || rows[0][col("queue_ms")] != "" || rows[0][col("no_feedback")] != "1" {
			t.Fatalf("expected empty latencies and no_feedback=1, got %v", rows[0])
		}
	})
}

func TestRevokedReceiptPreservesSubmitIDAgainstDeferredFailedReceipt(t *testing.T) {
	setupWindow := func(t *testing.T, startRenderThread bool) (*App, *threadedRenderExecutor, *windowRuntime, *metricsRecorder) {
		t.Helper()
		app := newApp(nil, nil)
		app.gpuState = gpuStateReady
		app.OnError(func(error) {})
		backend := newWebGPUTestBackend(webgputest.New())
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec

		w := newWindowRuntime(app, "w-revoke-id", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("box").Size(40)
		}))
		w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{}}
		rec := newMetricsRecorder(nil)
		w.metricsState.recorder = rec
		app.windows = append(app.windows, w)
		if startRenderThread {
			exec.registerWindow(w, w.plat.Target())
			t.Cleanup(func() {
				w.stopSurfaceRetry()
				exec.shutdown(nil)
			})
		} else {
			slot := &renderWindowSlot{window: w, permitted: true, permitGen: 1}
			exec.slots[w] = slot
			exec.slotList = append(exec.slotList, slot)
			t.Cleanup(func() {
				w.stopSurfaceRetry()
				if exec.signal != nil {
					exec.signal.Close()
				}
			})
		}
		return app, exec, w, rec
	}

	stagePair := func(w *windowRuntime, gen, id1, id2 uint64) {
		sig := time.Now()
		for _, id := range []uint64{id1, id2} {
			w.metricFrameStart(false)
			w.metricsState.active.Gen = gen
			w.metricsState.active.Produced = true
			w.metricMarkAsyncSubmission(gen, id, sig)
			w.metricFrameEnd()
		}
		if w.metricsState.stagedCount != 2 {
			t.Fatalf("stagedCount = %d, want 2", w.metricsState.stagedCount)
		}
	}

	t.Run("revokePendingReceiptLocked preserves submitID", func(t *testing.T) {
		_, exec, w, rec := setupWindow(t, true)
		const (
			gen = uint64(7)
			id1 = uint64(1001)
			id2 = uint64(1002)
		)
		stagePair(w, gen, id1, id2)

		exec.mu.Lock()
		slot := exec.slots[w]
		exec.pushReceiptLocked(renderReceipt{
			window:      w,
			generation:  gen,
			metrics:     renderMetricsReceipt{submitID: id1},
			deviceEpoch: exec.deviceEpoch,
			outcome:     renderFailed,
			err:         errors.New("deferred sync fail"),
		})
		slot.pending = renderSubmission{
			window:     w,
			generation: gen,
			metrics:    renderMetricsSubmit{submitID: id2},
		}
		slot.hasPending = true
		exec.revokePendingReceiptLocked(slot, exec.deviceEpoch)
		exec.mu.Unlock()

		// While inSyncWait, renderFailed (id1) is deferred while renderRevoked (id2) runs immediately.
		// Because renderRevoked preserves submitID=id2, staged[0] (id1) must remain awaiting=true.
		exec.drainReceiptsMode(true)
		if w.metricsState.stagedCount != 2 || !w.metricsState.staged[0].awaiting || w.metricsState.staged[0].submitID != id1 {
			t.Fatalf("staged[0] (id1=%d) settled prematurely during sync wait: count=%d awaiting=%v id=%d",
				id1, w.metricsState.stagedCount, w.metricsState.staged[0].awaiting, w.metricsState.staged[0].submitID)
		}
		if w.metricsState.staged[1].awaiting || !w.metricsState.staged[1].ready || w.metricsState.staged[1].submitID != id2 {
			t.Fatalf("staged[1] (id2=%d) not settled cleanly: awaiting=%v ready=%v id=%d",
				id2, w.metricsState.staged[1].awaiting, w.metricsState.staged[1].ready, w.metricsState.staged[1].submitID)
		}
		if rows := rec.Drain(); len(rows) != 0 {
			t.Fatalf("expected 0 drained rows while deferred failed head %d is awaiting, got %+v", id1, rows)
		}

		// Leaving sync wait flushes deferred renderFailed (id1) and completes both entries cleanly.
		exec.drainReceipts()
		rows := rec.Drain()
		if len(rows) != 2 {
			t.Fatalf("drained %d rows after deferred failed flush, want 2", len(rows))
		}
	})

	t.Run("cmdShutdown preserves submitID", func(t *testing.T) {
		_, exec, w, rec := setupWindow(t, false)
		const (
			gen = uint64(8)
			id1 = uint64(2001)
			id2 = uint64(2002)
		)
		stagePair(w, gen, id1, id2)

		exec.mu.Lock()
		slot := exec.slots[w]
		exec.pushReceiptLocked(renderReceipt{
			window:      w,
			generation:  gen,
			metrics:     renderMetricsReceipt{submitID: id1},
			deviceEpoch: exec.deviceEpoch,
			outcome:     renderFailed,
			err:         errors.New("deferred sync fail before shutdown"),
		})
		slot.pending = renderSubmission{
			window:     w,
			generation: gen,
			metrics:    renderMetricsSubmit{submitID: id2},
		}
		slot.hasPending = true
		exec.mu.Unlock()

		if stop := exec.executeCommand(renderCommand{kind: cmdShutdown}); !stop {
			t.Fatal("cmdShutdown did not return stop=true")
		}
		exec.drainReceiptsMode(true)
		if w.metricsState.stagedCount != 2 || !w.metricsState.staged[0].awaiting || w.metricsState.staged[0].submitID != id1 {
			t.Fatalf("cmdShutdown settled deferred failed entry (id1=%d) prematurely: count=%d awaiting=%v",
				id1, w.metricsState.stagedCount, w.metricsState.staged[0].awaiting)
		}
		if w.metricsState.staged[1].awaiting || !w.metricsState.staged[1].ready || w.metricsState.staged[1].submitID != id2 {
			t.Fatalf("cmdShutdown did not settle id2=%d cleanly: awaiting=%v ready=%v",
				id2, w.metricsState.staged[1].awaiting, w.metricsState.staged[1].ready)
		}

		exec.drainReceipts()
		rows := rec.Drain()
		if len(rows) != 2 {
			t.Fatalf("drained %d rows after cmdShutdown deferred flush, want 2", len(rows))
		}
	})

	t.Run("executeFrame revoked before render preserves submitID", func(t *testing.T) {
		_, exec, w, rec := setupWindow(t, false)
		const (
			gen = uint64(9)
			id1 = uint64(3001)
			id2 = uint64(3002)
		)
		stagePair(w, gen, id1, id2)

		exec.mu.Lock()
		slot := exec.slots[w]
		slot.surface = &revokeOnConfigureSurface{}
		slot.permitted = false
		slot.permitGen++
		slot.inFlight = true
		slot.inFlightGen = gen
		slot.inFlightPermitGen = slot.permitGen
		slot.inFlightSurfaceGen = slot.surfaceGen
		slot.inFlightEpoch = exec.deviceEpoch
		slot.inFlightW = 320
		slot.inFlightH = 240
		exec.pushReceiptLocked(renderReceipt{
			window:      w,
			generation:  gen,
			metrics:     renderMetricsReceipt{submitID: id1},
			deviceEpoch: exec.deviceEpoch,
			outcome:     renderFailed,
			err:         errors.New("deferred sync fail before pre-render revoke"),
		})
		epoch := exec.deviceEpoch
		exec.mu.Unlock()

		exec.executeFrame(slot, renderSubmission{
			window:     w,
			generation: gen,
			width:      320,
			height:     240,
			metrics:    renderMetricsSubmit{submitID: id2},
		}, epoch)

		exec.drainReceiptsMode(true)
		if w.metricsState.stagedCount != 2 || !w.metricsState.staged[0].awaiting || w.metricsState.staged[0].submitID != id1 {
			t.Fatalf("staged[0] (id1=%d) settled prematurely on pre-render revoke: count=%d awaiting=%v id=%d",
				id1, w.metricsState.stagedCount, w.metricsState.staged[0].awaiting, w.metricsState.staged[0].submitID)
		}
		if w.metricsState.staged[1].awaiting || !w.metricsState.staged[1].ready || w.metricsState.staged[1].submitID != id2 {
			t.Fatalf("staged[1] (id2=%d) not settled cleanly after pre-render revoke: awaiting=%v ready=%v id=%d",
				id2, w.metricsState.staged[1].awaiting, w.metricsState.staged[1].ready, w.metricsState.staged[1].submitID)
		}
		if rows := rec.Drain(); len(rows) != 0 {
			t.Fatalf("expected 0 drained rows while deferred failed head %d awaits, got %+v", id1, rows)
		}

		exec.drainReceipts()
		if rows := rec.Drain(); len(rows) != 2 {
			t.Fatalf("drained %d rows after deferred failed flush, want 2", len(rows))
		}
	})

	t.Run("executeFrame revoked after Configure preserves submitID", func(t *testing.T) {
		_, exec, w, rec := setupWindow(t, false)
		const (
			gen = uint64(10)
			id1 = uint64(4001)
			id2 = uint64(4002)
		)
		stagePair(w, gen, id1, id2)

		var surf *revokeOnConfigureSurface
		exec.mu.Lock()
		slot := exec.slots[w]
		surf = &revokeOnConfigureSurface{
			onConfigure: func() {
				exec.mu.Lock()
				slot.hasExpectedSize = true
				slot.expectedW = 640
				slot.expectedH = 480
				exec.mu.Unlock()
			},
		}
		slot.surface = surf
		slot.inFlight = true
		slot.inFlightGen = gen
		slot.inFlightPermitGen = slot.permitGen
		slot.inFlightSurfaceGen = slot.surfaceGen
		slot.inFlightEpoch = exec.deviceEpoch
		slot.inFlightW = 320
		slot.inFlightH = 240
		exec.pushReceiptLocked(renderReceipt{
			window:      w,
			generation:  gen,
			metrics:     renderMetricsReceipt{submitID: id1},
			deviceEpoch: exec.deviceEpoch,
			outcome:     renderFailed,
			err:         errors.New("deferred sync fail before configure revoke"),
		})
		epoch := exec.deviceEpoch
		exec.mu.Unlock()

		exec.executeFrame(slot, renderSubmission{
			window:     w,
			generation: gen,
			width:      320,
			height:     240,
			metrics:    renderMetricsSubmit{submitID: id2},
		}, epoch)
		if surf.rendered != 0 {
			t.Fatalf("expected Render not to run after post-Configure revoke, rendered=%d", surf.rendered)
		}

		exec.drainReceiptsMode(true)
		if w.metricsState.stagedCount != 2 || !w.metricsState.staged[0].awaiting || w.metricsState.staged[0].submitID != id1 {
			t.Fatalf("staged[0] (id1=%d) settled prematurely on post-Configure revoke: count=%d awaiting=%v id=%d",
				id1, w.metricsState.stagedCount, w.metricsState.staged[0].awaiting, w.metricsState.staged[0].submitID)
		}
		if w.metricsState.staged[1].awaiting || !w.metricsState.staged[1].ready || w.metricsState.staged[1].submitID != id2 {
			t.Fatalf("staged[1] (id2=%d) not settled cleanly after post-Configure revoke: awaiting=%v ready=%v id=%d",
				id2, w.metricsState.staged[1].awaiting, w.metricsState.staged[1].ready, w.metricsState.staged[1].submitID)
		}
		if rows := rec.Drain(); len(rows) != 0 {
			t.Fatalf("expected 0 drained rows while deferred failed head %d awaits, got %+v", id1, rows)
		}

		exec.drainReceipts()
		if rows := rec.Drain(); len(rows) != 2 {
			t.Fatalf("drained %d rows after deferred failed flush, want 2", len(rows))
		}
	})
}

func TestFrameSchedulerMetricsSubmitIDSeparation(t *testing.T) {
	// 1. With PresentationBinder: metrics.submitID reuses submitSeq and feedback populates glass_ms.
	h, handler, _, _ := setupFeedbackMetricsWindow(t, true)
	w := h.w
	rec := w.metricsState.recorder
	var boundSeq uint32
	var boundMetricID uint64
	sig := time.Now()
	h.do(func() {
		w.markDirty()
		handler.Frame(platform.FrameInfo{Target: sig.Add(10 * time.Millisecond), Interval: 16 * time.Millisecond, Signal: sig})
		boundSeq = w.frameSched.lastSubmitSeq
		boundMetricID = w.metricsState.staged[0].submitID
	})
	if boundSeq == 0 || boundMetricID != uint64(boundSeq) {
		t.Fatalf("binder staged submitID mismatch: boundSeq=%d boundMetricID=%d", boundSeq, boundMetricID)
	}
	handler.Presented(platform.PresentationFeedback{
		FrameID:     uint64(boundSeq),
		PresentedAt: sig.Add(20 * time.Millisecond),
	})
	rows := rec.Drain()
	var matched bool
	for _, row := range rows {
		if row.HasGlassLatency && row.GlassLatency > 0 {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("expected binder submission to match glass_ms row (boundSeq=%d rows=%+v)", boundSeq, rows)
	}

	// 2. Without Binder: metrics.submitID comes from nextMetricsSubmitID and trackFeedback stays false.
	h2, handler2, _, _ := setupFeedbackMetricsWindow(t, false)
	h2.do(func() {
		w2 := h2.w
		w2.markDirty()
		handler2.Frame(platform.FrameInfo{Interval: 16 * time.Millisecond})
		beforeMetric := nextMetricsSubmitID.Load()
		beforeSchedCount := w2.frameSched.count
		sub := w2.submission(w2.presented)
		if sub.trackFeedback() || sub.submitSeq == 0 {
			t.Fatalf("no-binder submission unexpected flags: track=%v seq=%d", sub.trackFeedback(), sub.submitSeq)
		}
		if sub.metrics.submitID != beforeMetric+1 {
			t.Fatalf("no-binder metricID=%d, want %d (nextMetricsSubmitID)", sub.metrics.submitID, beforeMetric+1)
		}
		if w2.frameSched.count != beforeSchedCount {
			t.Fatalf("no-binder submission polluted scheduler ring: count %d->%d", beforeSchedCount, w2.frameSched.count)
		}
	})

	// 3. Tray panel: submitSeq is 0, trackFeedback is false, scheduler untouched.
	h.do(func() {
		w.trayPanel = &trayPanel{}
		defer func() { w.trayPanel = nil }()
		beforeCount := w.frameSched.count
		sub := w.submission(w.presented)
		if sub.trackFeedback() || sub.submitSeq != 0 {
			t.Fatalf("trayPanel submission leaked tracking: track=%v seq=%d", sub.trackFeedback(), sub.submitSeq)
		}
		if w.frameSched.count != beforeCount {
			t.Fatalf("trayPanel submission polluted scheduler ring: count %d->%d", beforeCount, w.frameSched.count)
		}
	})
}
