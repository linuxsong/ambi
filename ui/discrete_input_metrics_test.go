//go:build ambi_metrics

package ui

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestDiscreteInputMetricsFlushCSVAndD1168(t *testing.T) {
	dir := t.TempDir()
	p, err := startProfileSession(dir, 0, false)
	if err != nil {
		t.Fatal(err)
	}

	binder := &spyPresentationBinder{}
	dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
	backend := newWebGPUTestBackend(dev)

	step := 0
	v := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Div().ID("panel").Width(200).Height(60).Focusable().
				HoverStyle(func(s *Style) { s.Background(RGB(0x223344)) }).
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "right" {
						step++
						return true
					}
					return false
				}).
				Child(Text(fmt.Sprintf("step=%d", step)).ID("label")),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	t.Cleanup(h.Close)
	h.Focus("root/panel")

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
	var handler *platformHandler
	h.do(func() {
		w := h.w
		w.plat = pw
		surf, err := backend.newSurface(pw.Target())
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(320, 240); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(surf.Close)
		w.surface = surf
		h.app.profile = p
		h.app.profileWindow(w)
		handler = (*platformHandler)(w)
	})

	// Continuous move first -> must NOT trigger flush.
	// Then two state-changing discrete key events in the same tick -> 1 flush + 1 final build.
	const age1 = 25 * time.Millisecond
	const age2 = 8 * time.Millisecond
	var presentedAt time.Time
	h.do(func() {
		now := time.Now()
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 20, Time: now})
		handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age1)})
		handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age2)})
		handler.Frame(platform.FrameInfo{Signal: now})
		presentedAt = now.Add(40 * time.Millisecond)
		handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: presentedAt})
	})
	if step != 2 {
		t.Fatalf("step = %d, want 2", step)
	}

	h.do(func() {
		h.w.metricFlushPending()
		h.app.stopProfile()
	})
	noErrors(t, h)

	header, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
	if !slices.Equal(header, frameColumns[:]) {
		t.Fatalf("frames.csv header = %v", header)
	}
	col := func(name string) int { return slices.Index(header, name) }
	if len(rows) != 2 {
		t.Fatalf("frames.csv rows = %d, want 2 (1 flush + 1 presented): %v", len(rows), rows)
	}

	flushRow, presentRow := rows[0], rows[1]
	if flushRow[col("discrete_flush")] != "1" || flushRow[col("kind")] != "build" ||
		flushRow[col("committed")] != "1" || flushRow[col("input_events")] != "0" ||
		flushRow[col("input_discrete_ms")] != "" || flushRow[col("input_discrete_glass_ms")] != "" {
		t.Fatalf("unexpected flush row in frames.csv: %v", flushRow)
	}
	if presentRow[col("discrete_flush")] != "0" || presentRow[col("kind")] != "build" ||
		presentRow[col("committed")] != "1" || presentRow[col("input_events")] != "3" {
		t.Fatalf("unexpected present row in frames.csv: %v", presentRow)
	}
	var discreteMS, glassMS float64
	if _, err := fmt.Sscan(presentRow[col("input_discrete_ms")], &discreteMS); err != nil || discreteMS < float64(age1.Milliseconds()) {
		t.Fatalf("input_discrete_ms = %q (err=%v), want >= %.1f", presentRow[col("input_discrete_ms")], err, float64(age1.Milliseconds()))
	}
	if _, err := fmt.Sscan(presentRow[col("input_discrete_glass_ms")], &glassMS); err != nil || glassMS < float64((age1+40*time.Millisecond).Milliseconds()) {
		t.Fatalf("input_discrete_glass_ms = %q (err=%v), want >= %.1f", presentRow[col("input_discrete_glass_ms")], err, float64((age1 + 40*time.Millisecond).Milliseconds()))
	}
}

func TestDiscreteInputMetricsResubmitOwnsFlushedInput(t *testing.T) {
	binder := &spyPresentationBinder{}
	dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
	backend := newWebGPUTestBackend(dev)

	count := 0
	renders := 0
	v := newView(func(*Cx) Element {
		renders++
		return Div().ID("root").Column().Child(
			Button("inc", fmt.Sprintf("Inc %d", count)).Transition(0).Width(80).Height(30).OnClick(func(*Cx) { count++ }),
			Div().ID("blank").Width(80).Height(30),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	t.Cleanup(h.Close)

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
	var handler *platformHandler
	var rec *metricsRecorder
	h.do(func() {
		w := h.w
		w.plat = pw
		surf, err := backend.newSurface(pw.Target())
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(320, 240); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(surf.Close)
		w.surface = surf
		rec = w.enableMetrics()
		handler = (*platformHandler)(w)
	})
	drainFrameMetrics(h, rec)

	const age = 20 * time.Millisecond
	var rendersAfterFlush int
	h.do(func() {
		w := h.w
		now := time.Now()
		incPt := elementCenter(t, w, "root/inc")

		// Focus button with pointer first so PointerDown only sets pressed state and PointerUp mutates count on click.
		w.setFocus("root/inc", false)
		w.produceFrame(true)
		handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: now})
		rec.Drain()

		handler.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: incPt.X, Y: incPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1, Time: now.Add(-age)})
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: incPt.X, Y: incPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1, Time: now.Add(-age)})
		// Unbound key F12 triggers flush of count=1 without making the window dirty again.
		handler.Key(platform.KeyEvent{Down: true, Key: "f12", Time: now.Add(-5 * time.Millisecond)})
		rendersAfterFlush = renders

		if count != 1 || w.needsFrame || !w.visualStale {
			t.Fatalf("after flush+noop: count=%d needsFrame=%v visualStale=%v", count, w.needsFrame, w.visualStale)
		}
		flushRows := rec.Drain()
		if len(flushRows) != 1 || !flushRows[0].DiscreteFlush || !flushRows[0].Committed || flushRows[0].Input.Events != 0 {
			t.Fatalf("expected 1 flush row with 0 attributed input events, got %+v", flushRows)
		}
		if !w.metricHasPendingInput() {
			t.Fatal("expected flushed input to stay in pending until resubmit")
		}

		// Next VSync Frame resubmits the already-committed frame and receives presentation feedback.
		sig := time.Now()
		handler.Frame(platform.FrameInfo{Signal: sig})
		handler.Presented(platform.PresentationFeedback{
			FrameID:     dev.lastAcquiredID(),
			PresentedAt: sig.Add(15 * time.Millisecond),
		})
	})

	if renders != rendersAfterFlush {
		t.Fatalf("resubmit unexpectedly rebuilt UI: renders %d -> %d", rendersAfterFlush, renders)
	}
	resubmitRows := rec.Drain()
	if len(resubmitRows) != 1 {
		t.Fatalf("want 1 resubmit metrics row, got %+v", resubmitRows)
	}
	m := resubmitRows[0]
	if m.DiscreteFlush || m.Produced || m.Committed {
		t.Fatalf("unexpected resubmit flags: flush=%v produced=%v committed=%v", m.DiscreteFlush, m.Produced, m.Committed)
	}
	if m.Input.Events != 2 || !m.Input.HasDiscrete || m.Input.Discrete < age {
		t.Fatalf("resubmit handoff discrete latency invalid: %+v", m.Input)
	}
	if !m.Input.HasDiscreteGlass || m.Input.DiscreteGlass < age+15*time.Millisecond {
		t.Fatalf("resubmit glass discrete latency invalid: %+v", m.Input)
	}
	noErrors(t, h)
}

func TestDiscreteInputMetricsFailedCandidateKeepsCommittedInput(t *testing.T) {
	binder := &spyPresentationBinder{}
	dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
	backend := newWebGPUTestBackend(dev)

	step := 0
	v := newView(func(*Cx) Element {
		col := Div().ID("root").Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
			if e.Key == "x" {
				step = 2
				return true
			}
			return false
		})
		if step == 2 {
			return col.Child(Div().ID("dup"), Div().ID("dup"))
		}
		return col.Child(
			Button("btn", fmt.Sprintf("step=%d", step)).Width(100).Height(30).OnClick(func(*Cx) { step = 1 }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	t.Cleanup(h.Close)
	var appErrs []error
	h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
	var handler *platformHandler
	var rec *metricsRecorder
	h.do(func() {
		w := h.w
		w.plat = pw
		surf, err := backend.newSurface(pw.Target())
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(320, 240); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(surf.Close)
		w.surface = surf
		rec = w.enableMetrics()
		handler = (*platformHandler)(w)
	})
	drainFrameMetrics(h, rec)

	const age1 = 30 * time.Millisecond
	const age2 = 10 * time.Millisecond
	h.do(func() {
		w := h.w
		now := time.Now()
		w.setFocus("root/btn", false)
		w.produceFrame(true)
		handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: now})
		rec.Drain()

		// Discrete event 1 sets step=1; discrete key 2 flushes step=1 and dirties step=2 (broken build).
		btnPt := elementCenter(t, w, "root/btn")
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1, Time: now.Add(-age1)})
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerUp, X: btnPt.X, Y: btnPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1, Time: now.Add(-age1)})
		handler.Key(platform.KeyEvent{Down: true, Key: "x", Time: now.Add(-age2)})

		// Failed build of step=2 must not drop step=1's committed discrete input.
		handler.Frame(platform.FrameInfo{Signal: now})
		if !w.metricHasPendingInput() {
			t.Fatal("expected committed discrete input to survive failed candidate build")
		}
		// Follow-up Frame resubmits committed step=1 and delivers feedback.
		sig := time.Now()
		handler.Frame(platform.FrameInfo{Signal: sig})
		handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: sig.Add(30 * time.Millisecond)})
	})

	if len(appErrs) != 1 {
		t.Fatalf("expected 1 build error, got %v", appErrs)
	}
	rows := rec.Drain()
	if len(rows) != 3 {
		t.Fatalf("want 3 metrics rows [flush, failed candidate, resubmit], got %+v", rows)
	}
	if !rows[0].DiscreteFlush || !rows[0].Committed || rows[0].Input.Events != 0 {
		t.Fatalf("unexpected row[0] flush metrics: %+v", rows[0])
	}
	if rows[1].Committed || rows[1].Input.Events != 1 || rows[1].Input.HasDiscrete {
		t.Fatalf("unexpected row[1] failed candidate metrics: %+v", rows[1])
	}
	res := rows[2]
	if res.DiscreteFlush || res.Committed || res.Input.Events != 2 || !res.Input.HasDiscrete || res.Input.Discrete < age1 {
		t.Fatalf("resubmit lost committed flush input latency: %+v", res)
	}
	if !res.Input.HasDiscreteGlass || res.Input.DiscreteGlass < age1+30*time.Millisecond {
		t.Fatalf("resubmit lost committed flush glass discrete latency: %+v", res.Input)
	}
}

func TestDiscreteInputMetricsKeyReclassifiesAfterFocusTypeChange(t *testing.T) {
	binder := &spyPresentationBinder{}
	dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
	backend := newWebGPUTestBackend(dev)

	isNav := false
	navText := "nav=0"
	v := newView(func(*Cx) Element {
		if !isNav {
			return Div().ID("root").Child(
				TextField("target", "").Width(180).OnSubmit(func(*Cx) {
					isNav = true
				}),
			)
		}
		return Div().ID("root").Child(
			Div().ID("target").Focusable().Width(180).Height(32).OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyDown {
					navText = "nav=1"
					return true
				}
				return false
			}).Child(Text(navText)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	t.Cleanup(h.Close)
	h.Focus("root/target")

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
	var handler *platformHandler
	var rec *metricsRecorder
	h.do(func() {
		w := h.w
		w.plat = pw
		surf, err := backend.newSurface(pw.Target())
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(320, 240); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(surf.Close)
		w.surface = surf
		rec = w.enableMetrics()
		handler = (*platformHandler)(w)
		w.produceFrame(true)
		handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
	})
	rec.Drain()

	h.do(func() {
		now := time.Now()
		// Enter switches focus target from TextField to Button with the same ID.
		// Non-repeating Down must be reclassified as discrete after flush instead of continuous TextField navigation.
		handler.Key(platform.KeyEvent{Down: true, Key: string(KeyEnter), Time: now.Add(-40 * time.Millisecond)})
		handler.Key(platform.KeyEvent{Down: true, Key: string(KeyDown), Repeat: false, Time: now.Add(-20 * time.Millisecond)})
		handler.Frame(platform.FrameInfo{Signal: now})
		handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: now.Add(15 * time.Millisecond)})
	})

	if !isNav || navText != "nav=1" {
		t.Fatalf("unexpected state after Enter+Down: isNav=%v navText=%q", isNav, navText)
	}
	rows := rec.Drain()
	if len(rows) != 2 {
		t.Fatalf("want 2 metrics rows [flush, present], got %+v", rows)
	}
	pres := rows[1]
	if pres.Input.HasContinuous || !pres.Input.HasDiscrete || pres.Input.Events != 2 {
		t.Fatalf("non-repeating Down after TextField->Button swap misclassified: %+v", pres.Input)
	}
	if !pres.Input.HasDiscreteGlass || pres.Input.Discrete < 40*time.Millisecond {
		t.Fatalf("discrete latency missing after key reclassify: %+v", pres.Input)
	}
	noErrors(t, h)
}

func TestDiscreteInputMetricsChainedDerivedSameWaveRedirty(t *testing.T) {
	t.Run("Two_level_and_single_level_derived_same_wave", func(t *testing.T) {
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)

		var chainedSrc, singleSrc Value[int]
		inner := Derive(func(cx ReadContext) int { return chainedSrc.Get(cx) * 2 })
		outer := Derive(func(cx ReadContext) int { return inner.Get(cx) * 5 })
		single := Derive(func(cx ReadContext) int { return singleSrc.Get(cx) * 100 })
		observedChained, observedSingle := "", ""
		v := &discreteObservedView{render: func(cx *Cx) Element {
			return Div().ID("root").Column().Focusable().
				OnKeyDown(func(cx *Cx, e KeyEvent) bool {
					switch e.Key {
					case "a":
						chainedSrc.Set(2)
						return true
					case "b":
						observedChained = cx.Window().rt.presented.sem.Find("root/chained").Label
						return true
					case "c":
						singleSrc.Set(2)
						return true
					case "d":
						observedSingle = cx.Window().rt.presented.sem.Find("root/single").Label
						return true
					default:
						return false
					}
				}).
				Child(
					Text(fmt.Sprintf("outer=%d", outer.Get(cx))).ID("chained"),
					Text(fmt.Sprintf("single=%d", single.Get(cx))).ID("single"),
				)
		}}
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
		t.Cleanup(h.Close)
		h.Focus("root")

		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
		var handler *platformHandler
		var rec *metricsRecorder
		h.do(func() {
			w := h.w
			w.plat = pw
			surf, err := backend.newSurface(pw.Target())
			if err != nil {
				t.Fatal(err)
			}
			if err := surf.Configure(320, 240); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(surf.Close)
			w.surface = surf
			rec = w.enableMetrics()
			handler = (*platformHandler)(w)
			w.produceFrame(true)
			handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
		})
		rec.Drain()

		const age1 = 30 * time.Millisecond
		const age2 = 10 * time.Millisecond
		// 1. Two-level chain: non-discrete dirty -> same-wave discrete redirty -> second discrete event flushes -> Frame presents.
		h.do(func() {
			w := h.w
			now := time.Now()
			chainedSrc.Set(1) // background dirty in current wave
			reqsBeforeKey := pw.requests.Load()
			handler.Key(platform.KeyEvent{Down: true, Key: "a", Time: now.Add(-age1)})
			if !w.discreteInputPending || w.metricsState.input.parked.Events != 1 {
				t.Fatalf("two-level discrete derived input not parked/armed: pending=%v parked=%+v",
					w.discreteInputPending, w.metricsState.input.parked)
			}
			if pw.requests.Load() != reqsBeforeKey {
				t.Fatalf("same-wave derived short-circuit metrics unexpectedly called RequestFrame: %d->%d",
					reqsBeforeKey, pw.requests.Load())
			}
			handler.Key(platform.KeyEvent{Down: true, Key: "b", Time: now.Add(-age2)})
			if observedChained != "outer=20" {
				t.Fatalf("key b observed %q, want outer=20", observedChained)
			}
			handler.Frame(platform.FrameInfo{Signal: now})
			handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: now.Add(15 * time.Millisecond)})
		})

		rows := rec.Drain()
		if len(rows) != 2 {
			t.Fatalf("two-level: want 2 metrics rows [flush, present], got %+v", rows)
		}
		if !rows[0].DiscreteFlush || !rows[0].Committed || rows[0].Input.Events != 0 {
			t.Fatalf("two-level unexpected flush row: %+v", rows[0])
		}
		pres := rows[1]
		if pres.DiscreteFlush || pres.Committed || pres.Produced || pres.Input.Events != 1 || !pres.Input.HasDiscrete || pres.Input.Discrete < age1 || !pres.Input.HasDiscreteGlass || pres.Input.DiscreteGlass < age1+15*time.Millisecond {
			t.Fatalf("two-level present row lost D1168 derived input latency: committed=%v produced=%v input=%+v",
				pres.Committed, pres.Produced, pres.Input)
		}

		// 2. Single-level chain: non-discrete dirty -> same-wave discrete redirty -> second discrete event flushes -> Frame presents.
		h.do(func() {
			w := h.w
			now := time.Now()
			singleSrc.Set(1)
			reqsBeforeKey := pw.requests.Load()
			handler.Key(platform.KeyEvent{Down: true, Key: "c", Time: now.Add(-age1)})
			if !w.discreteInputPending || w.metricsState.input.parked.Events != 1 {
				t.Fatalf("single-level discrete derived input not parked/armed: pending=%v parked=%+v",
					w.discreteInputPending, w.metricsState.input.parked)
			}
			if pw.requests.Load() != reqsBeforeKey {
				t.Fatalf("single-level derived short-circuit metrics unexpectedly called RequestFrame: %d->%d",
					reqsBeforeKey, pw.requests.Load())
			}
			handler.Key(platform.KeyEvent{Down: true, Key: "d", Time: now.Add(-age2)})
			if observedSingle != "single=200" {
				t.Fatalf("key d observed %q, want single=200", observedSingle)
			}
			handler.Frame(platform.FrameInfo{Signal: now})
			handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: now.Add(15 * time.Millisecond)})
		})

		rows = rec.Drain()
		if len(rows) != 2 {
			t.Fatalf("single-level: want 2 metrics rows [flush, present], got %+v", rows)
		}
		pres = rows[1]
		if pres.DiscreteFlush || pres.Committed || pres.Produced || pres.Input.Events != 1 || !pres.Input.HasDiscrete || pres.Input.Discrete < age1 || !pres.Input.HasDiscreteGlass || pres.Input.DiscreteGlass < age1+15*time.Millisecond {
			t.Fatalf("single-level present row lost D1168 derived input latency: committed=%v produced=%v input=%+v",
				pres.Committed, pres.Produced, pres.Input)
		}
		noErrors(t, h)
	})

	t.Run("Unrelated_window_does_not_record_derived_request", func(t *testing.T) {
		var sharedSrc Value[int]
		inner := Derive(func(cx ReadContext) int { return sharedSrc.Get(cx) * 2 })
		outer := Derive(func(cx ReadContext) int { return inner.Get(cx) + 1 })

		readerObserved := 0
		vReader := &discreteObservedView{render: func(cx *Cx) Element {
			return Div().ID("readerRoot").Focusable().
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "r" {
						sharedSrc.Set(3)
						readerObserved++
						return true
					}
					return false
				}).
				Child(Text(fmt.Sprintf("outer=%d", outer.Get(cx))))
		}}
		h := NewHeadless(vReader, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
		t.Cleanup(h.Close)
		h.Focus("readerRoot")

		var wOther *windowRuntime
		var recOther *metricsRecorder
		h.do(func() {
			vOther := newView(func(*Cx) Element {
				return Div().ID("otherRoot").Focusable().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "x" {
						// Writes sharedSrc read only by h.w, not wOther.
						sharedSrc.Set(2)
						return true
					}
					return false
				})
			})
			wOther = newWindowRuntime(h.app, "wOther", WindowOptions{Width: 200, Height: 120}, vOther)
			t.Cleanup(func() { h.do(func() { wOther.closeRuntime() }) })
			recOther = wOther.enableMetrics()
			wOther.produceFrame(true)
			recOther.Drain()
			wOther.setFocus("otherRoot", false)
			wOther.produceFrame(true)
			recOther.Drain()

			sharedSrc.Set(1) // background dirty marks outer (subscribed only by h.w)
			beforeOther := wOther.metricsState.input.derivedRequests
			(*platformHandler)(wOther).Key(platform.KeyEvent{Down: true, Key: "x", Time: time.Now().Add(-15 * time.Millisecond)})
			if wOther.metricsState.input.derivedRequests != beforeOther || wOther.metricsState.input.parked.Events != 0 {
				t.Fatalf("unrelated window misattributed downstream Derived request: req %d->%d parked=%+v",
					beforeOther, wOther.metricsState.input.derivedRequests, wOther.metricsState.input.parked)
			}

			// Positive contrast: subscribed reader window dispatching in the same wave DOES record the short-circuit Derived request.
			recReader := h.w.enableMetrics()
			recReader.Drain()
			beforeReader := h.w.metricsState.input.derivedRequests
			(*platformHandler)(h.w).Key(platform.KeyEvent{Down: true, Key: "r", Time: time.Now().Add(-20 * time.Millisecond)})
			if readerObserved != 1 || h.w.metricsState.input.derivedRequests == beforeReader || h.w.metricsState.input.parked.Events != 1 {
				t.Fatalf("subscribed reader window failed to attribute same-wave Derived request: obs=%d req %d->%d parked=%+v",
					readerObserved, beforeReader, h.w.metricsState.input.derivedRequests, h.w.metricsState.input.parked)
			}
		})
		noErrors(t, h)
	})
}

func TestDiscreteInputMetricsHiddenAndOccludedKeepCommittedInput(t *testing.T) {
	run := func(t *testing.T, setHiddenOrOccluded func(w *windowRuntime, pw *fakeThreadedWindow, hide bool)) {
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)

		count := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Focusable().
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "right" {
						count++
						return true
					}
					return false
				}).
				Child(Text(fmt.Sprintf("count=%d", count)).ID("label"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
		t.Cleanup(h.Close)
		h.Focus("root")

		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
		var handler *platformHandler
		var rec *metricsRecorder
		h.do(func() {
			w := h.w
			w.plat = pw
			surf, err := backend.newSurface(pw.Target())
			if err != nil {
				t.Fatal(err)
			}
			if err := surf.Configure(320, 240); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(surf.Close)
			w.surface = surf
			rec = w.enableMetrics()
			handler = (*platformHandler)(w)
			w.produceFrame(true)
			handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
		})
		rec.Drain()

		const age1 = 40 * time.Millisecond
		const age2 = 15 * time.Millisecond
		var submitsBefore uint64
		h.do(func() {
			w := h.w
			now := time.Now()
			// Key 1 sets count=1; Key 2 flushes Key 1 into s.committedInput and marks count=2.
			handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age1)})
			handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age2)})

			// Window becomes hidden/occluded before VSync Frame() runs: count=2 commits logically
			// and skips executor.submit, so committedInput + count=2's input must stay preserved.
			submitsBefore = dev.lastAcquiredID()
			setHiddenOrOccluded(w, pw, true)
			handler.Frame(platform.FrameInfo{Signal: now})
			if dev.lastAcquiredID() != submitsBefore {
				t.Fatalf("hidden/occluded Frame submitted to surface: acquired %d->%d", submitsBefore, dev.lastAcquiredID())
			}
			if w.presented.sem.Find("root/label").Label != "count=2" || !w.visualStale {
				t.Fatalf("expected committed count=2 with visualStale=true, got label=%q stale=%v",
					w.presented.sem.Find("root/label").Label, w.visualStale)
			}
			if !w.metricHasPendingInput() {
				t.Fatal("expected committedInput to survive hidden/occluded logical commit")
			}
			rows := rec.Drain()
			if len(rows) != 2 {
				t.Fatalf("want 2 rows [flush, hidden/occluded commit], got %+v", rows)
			}
			if !rows[0].DiscreteFlush || rows[0].Input.Events != 0 || rows[1].DiscreteFlush || !rows[1].Committed || rows[1].Input.Events != 0 {
				t.Fatalf("hidden/occluded logical commits consumed or lost input prematurely: %+v", rows)
			}

			// Restore visibility and resubmit: must attribute both keys and compute discrete handoff + glass latency.
			setHiddenOrOccluded(w, pw, false)
			sig := time.Now()
			handler.Frame(platform.FrameInfo{Signal: sig})
			handler.Presented(platform.PresentationFeedback{
				FrameID:     dev.lastAcquiredID(),
				PresentedAt: sig.Add(20 * time.Millisecond),
			})
			w.stopOcclusionRetries()
		})

		rows := rec.Drain()
		if len(rows) != 1 {
			t.Fatalf("want 1 resubmit row after visibility restored, got %+v", rows)
		}
		res := rows[0]
		if res.DiscreteFlush || res.Committed || res.Produced {
			t.Fatalf("unexpected resubmit flags: flush=%v committed=%v produced=%v",
				res.DiscreteFlush, res.Committed, res.Produced)
		}
		if res.Input.Events != 2 || !res.Input.HasDiscrete || res.Input.Discrete < age1 {
			t.Fatalf("resubmit lost discrete handoff latency: %+v", res.Input)
		}
		if !res.Input.HasDiscreteGlass || res.Input.DiscreteGlass < age1+20*time.Millisecond {
			t.Fatalf("resubmit lost discrete glass latency: %+v", res.Input)
		}
		noErrors(t, h)
	}

	t.Run("Hidden_surface_skips_submit_and_resubmits", func(t *testing.T) {
		run(t, func(w *windowRuntime, _ *fakeThreadedWindow, hide bool) {
			w.platHidden = hide
		})
	})
	t.Run("Occluded_surface_skips_submit_and_resubmits", func(t *testing.T) {
		run(t, func(_ *windowRuntime, pw *fakeThreadedWindow, hide bool) {
			pw.occluded.Store(hide)
		})
	})
}

func TestDiscreteInputMetricsCommittedInputLifecycle(t *testing.T) {
	setupSurfaceWindow := func(t *testing.T, v View, focusID string) (*Headless, *platformHandler, *metricsRecorder, *spyAcquireDevice, gpuSurface) {
		t.Helper()
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)

		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
		t.Cleanup(h.Close)

		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
		var handler *platformHandler
		var rec *metricsRecorder
		var surf gpuSurface
		h.do(func() {
			w := h.w
			w.plat = pw
			var err error
			surf, err = backend.newSurface(pw.Target())
			if err != nil {
				t.Fatal(err)
			}
			if err := surf.Configure(320, 240); err != nil {
				t.Fatal(err)
			}
			w.surface = surf
			rec = w.enableMetrics()
			handler = (*platformHandler)(w)
			if focusID != "" {
				w.setFocus(focusID, false)
			} else {
				w.markDirty()
			}
			w.produceFrame(true)
			handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
		})
		t.Cleanup(surf.Close)
		rec.Drain()
		return h, handler, rec, dev, surf
	}

	t.Run("GPU_recovery_no_surface_and_inline_fallback_keep_committed_input", func(t *testing.T) {
		count := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Focusable().
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "right" {
						count++
						return true
					}
					return false
				}).
				Child(Text(fmt.Sprintf("count=%d", count)).ID("label"))
		})
		h, handler, rec, dev, surf := setupSurfaceWindow(t, v, "root")

		const age1 = 40 * time.Millisecond
		const age2 = 15 * time.Millisecond
		h.do(func() {
			w := h.w
			now := time.Now()
			handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age1)})
			handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age2)})

			// Simulate temporary surface loss during GPU recovery while w.plat stays present.
			submitsBefore := dev.lastAcquiredID()
			w.surface = nil
			w.visualStale = true
			handler.Frame(platform.FrameInfo{Signal: now})
			if dev.lastAcquiredID() != submitsBefore {
				t.Fatalf("no-surface recovery Frame submitted to GPU: %d->%d", submitsBefore, dev.lastAcquiredID())
			}
			if w.presented.sem.Find("root/label").Label != "count=2" || !w.metricHasPendingInput() {
				t.Fatalf("after no-surface commit: label=%q pending=%v",
					w.presented.sem.Find("root/label").Label, w.metricHasPendingInput())
			}
			rows := rec.Drain()
			if len(rows) != 2 || !rows[0].DiscreteFlush || rows[0].Input.Events != 0 ||
				rows[1].DiscreteFlush || !rows[1].Committed || rows[1].Input.Events != 0 ||
				rows[1].Input.HasDiscrete {
				t.Fatalf("unexpected rows before recovery: %+v", rows)
			}

			// Switching live windows back to inline calls metricFlushPending (app.go): must NOT clear committedInput!
			w.metricFlushPending()
			if got := rec.Drain(); len(got) != 0 || !w.metricHasPendingInput() {
				t.Fatalf("metricFlushPending dropped or emitted live committedInput: rows=%+v pending=%v",
					got, w.metricHasPendingInput())
			}

			// Recover surface and resubmit: must settle both events with handoff + glass latencies.
			w.surface = surf
			sig := time.Now()
			handler.Frame(platform.FrameInfo{Signal: sig})
			handler.Presented(platform.PresentationFeedback{
				FrameID:     dev.lastAcquiredID(),
				PresentedAt: sig.Add(20 * time.Millisecond),
			})
		})

		rows := rec.Drain()
		if len(rows) != 1 {
			t.Fatalf("want 1 resubmit row after surface recovery, got %+v", rows)
		}
		res := rows[0]
		if res.DiscreteFlush || res.Committed || res.Produced || res.Input.Events != 2 ||
			!res.Input.HasDiscrete || res.Input.Discrete < age1 ||
			!res.Input.HasDiscreteGlass || res.Input.DiscreteGlass < age1+20*time.Millisecond {
			t.Fatalf("surface recovery resubmit lost committed input latencies: %+v", res)
		}
		noErrors(t, h)
	})

	t.Run("Commit_callback_sync_close_settles_committed_input_once", func(t *testing.T) {
		step := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Focusable().
				OnKeyDown(func(cx *Cx, e KeyEvent) bool {
					if e.Key == "right" {
						step++
						if step == 2 {
							// Synchronous Focus error fires w.app.reportError inside commit() after w.presented publishes.
							cx.Focus("missing-focus-target")
						}
						return true
					}
					return false
				}).
				Child(Text(fmt.Sprintf("step=%d", step)).ID("label"))
		})
		h, handler, rec, dev, _ := setupSurfaceWindow(t, v, "root")

		var appErrs []error
		h.app.OnError(func(err error) {
			appErrs = append(appErrs, err)
			h.w.closeRuntime()
		})

		const age1 = 35 * time.Millisecond
		const age2 = 15 * time.Millisecond
		h.do(func() {
			w := h.w
			now := time.Now()
			submitsBefore := dev.lastAcquiredID()
			handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age1)})
			handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age2)})
			handler.Frame(platform.FrameInfo{Signal: now})

			if len(appErrs) != 1 || !w.closed || dev.lastAcquiredID() != submitsBefore || w.metricHasPendingInput() {
				t.Fatalf("unexpected close state: errs=%v closed=%v submits=%d->%d pending=%v",
					appErrs, w.closed, submitsBefore, dev.lastAcquiredID(), w.metricHasPendingInput())
			}
		})

		rows := rec.Drain()
		if len(rows) != 3 {
			t.Fatalf("want 3 rows [flush, committed, close settlement], got %+v", rows)
		}
		if !rows[0].DiscreteFlush || !rows[0].Committed || rows[0].Input.Events != 0 {
			t.Fatalf("unexpected row[0] flush: %+v", rows[0])
		}
		if rows[1].DiscreteFlush || !rows[1].Committed || rows[1].Input.Events != 0 || rows[1].Input.HasDiscrete {
			t.Fatalf("unexpected row[1] commit: %+v", rows[1])
		}
		closeRow := rows[2]
		if closeRow.DiscreteFlush || closeRow.Committed || closeRow.Produced ||
			closeRow.Input.Events != 2 || closeRow.Input.HasDiscrete || closeRow.Input.HasContinuous ||
			closeRow.Input.HasDiscreteGlass || closeRow.Input.HasContinuousGlass {
			t.Fatalf("unexpected row[2] sync-close settlement: %+v", closeRow)
		}
	})

	t.Run("Normal_close_settles_remaining_committed_input_events", func(t *testing.T) {
		step := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Focusable().
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "right" {
						step++
						return true
					}
					return false
				}).
				Child(Text(fmt.Sprintf("step=%d", step)))
		})
		h, handler, rec, _, _ := setupSurfaceWindow(t, v, "root")

		h.do(func() {
			w := h.w
			now := time.Now()
			handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-30 * time.Millisecond)})
			handler.Key(platform.KeyEvent{Down: true, Key: "f12", Time: now.Add(-10 * time.Millisecond)})
			if !w.metricHasPendingInput() {
				t.Fatal("expected flushed input in committedInput before close")
			}
			w.closeRuntime()
			if w.metricHasPendingInput() {
				t.Fatal("expected closeRuntime to settle committedInput")
			}
		})

		rows := rec.Drain()
		if len(rows) != 2 {
			t.Fatalf("want 2 rows [flush, close settlement], got %+v", rows)
		}
		if !rows[0].DiscreteFlush || rows[0].Input.Events != 0 {
			t.Fatalf("unexpected flush row: %+v", rows[0])
		}
		closeRow := rows[1]
		if closeRow.DiscreteFlush || closeRow.Committed || closeRow.Produced ||
			closeRow.Input.Events != 1 || closeRow.Input.HasDiscrete || closeRow.Input.HasContinuous ||
			closeRow.Input.HasDiscreteGlass || closeRow.Input.HasContinuousGlass {
			t.Fatalf("unexpected normal-close settlement row: %+v", closeRow)
		}
		noErrors(t, h)
	})

	t.Run("Headless_close_settles_committed_input_events", func(t *testing.T) {
		step := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Focusable().
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "right" {
						step++
						return true
					}
					return false
				}).
				Child(Text(fmt.Sprintf("step=%d", step)))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
		h.Focus("root")
		var rec *metricsRecorder
		h.do(func() {
			rec = h.w.enableMetrics()
		})
		rec.Drain()

		h.do(func() {
			w := h.w
			(*platformHandler)(w).Key(platform.KeyEvent{Down: true, Key: "right", Time: time.Now().Add(-20 * time.Millisecond)})
			w.produceFrame(true) // no surface -> stored in committedInput without handoff
			if !w.metricHasPendingInput() {
				t.Fatal("expected surfaceless headless commit in committedInput")
			}
		})
		rows := rec.Drain()
		if len(rows) != 1 || !rows[0].Committed || rows[0].Input.Events != 0 || rows[0].Input.HasDiscrete {
			t.Fatalf("unexpected rows before headless Close: %+v", rows)
		}

		h.Close()
		rows = rec.Drain()
		if len(rows) != 1 || rows[0].Committed || rows[0].DiscreteFlush ||
			rows[0].Input.Events != 1 || rows[0].Input.HasDiscrete || rows[0].Input.HasDiscreteGlass {
			t.Fatalf("Headless.Close failed to settle committedInput: %+v", rows)
		}
		noErrors(t, h)
	})

	t.Run("Threaded_submit_rejected_preserves_committed_input_until_close", func(t *testing.T) {
		dev := newOrderedMetricsDevice()
		backend := newWebGPUTestBackend(dev)
		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		app.gpu = backend
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec
		t.Cleanup(func() {
			exec.shutdown(nil)
			drainFakePlatform(plat)
		})

		step := 0
		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		w := newWindowRuntime(app, "w-threaded", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Focusable().
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == "right" {
						step++
						return true
					}
					return false
				})
		}))
		app.windows = append(app.windows, w)
		w.plat = pw
		rec := w.enableMetrics()
		exec.registerWindow(w, pw.Target())

		// Produce and present gen 1 so slot is active on the render thread.
		w.markDirty()
		w.produceFrame(true)
		waitForCond(t, "gen 1 presented", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= 1
		})
		rec.Drain()
		w.setFocus("root", false)
		w.produceFrame(true)
		waitForCond(t, "gen 2 presented", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= 2
		})
		rec.Drain()

		// Trigger discrete key -> flush (leaves committedInput + visualStale).
		now := time.Now()
		(*platformHandler)(w).Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-30 * time.Millisecond)})
		(*platformHandler)(w).Key(platform.KeyEvent{Down: true, Key: "f12", Time: now.Add(-10 * time.Millisecond)})
		if step != 1 || !w.metricHasPendingInput() || !w.visualStale {
			t.Fatalf("expected step=1 + committedInput + visualStale after flush: step=%d pending=%v stale=%v",
				step, w.metricHasPendingInput(), w.visualStale)
		}

		// Force threaded submit rejection via slot.suspended while w.offThreadSurface remains true.
		exec.mu.Lock()
		exec.slots[w].suspended = true
		exec.mu.Unlock()
		(*platformHandler)(w).Frame(platform.FrameInfo{Signal: time.Now()})
		if !w.metricHasPendingInput() {
			t.Fatal("rejected threaded submit dropped committedInput")
		}
		rows := rec.Drain()
		if len(rows) != 2 || !rows[0].DiscreteFlush || rows[0].Input.Events != 0 ||
			rows[1].DiscreteFlush || rows[1].Committed || rows[1].Input.Events != 0 || rows[1].Input.HasDiscrete {
			t.Fatalf("rejected threaded submit logged wrong metrics rows: %+v", rows)
		}

		// Close window cleanly and drain teardown receipts: close settlement must preserve Events.
		w.closeRuntime()
		app.Quit()
		waitForCond(t, "threaded window closed and quit settled", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			plat.mu.Lock()
			quits := plat.quits
			plat.mu.Unlock()
			return quits == 1
		})

		rows = rec.Drain()
		if len(rows) != 1 || rows[0].Committed || rows[0].DiscreteFlush ||
			rows[0].Input.Events != 1 || rows[0].Input.HasDiscrete || rows[0].Input.HasDiscreteGlass {
			t.Fatalf("close after rejected threaded submit did not settle committedInput cleanly: %+v", rows)
		}
		if w.metricHasPendingInput() {
			t.Fatal("committedInput remained after close")
		}
	})

	t.Run("ScrollbarFlash_OnError_sync_hide_preserves_committed_input", func(t *testing.T) {
		binder := &spyPresentationBinder{}
		dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
		backend := newWebGPUTestBackend(dev)
		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		app.gpu = backend
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec
		t.Cleanup(func() {
			exec.shutdown(nil)
			drainFakePlatform(plat)
		})

		step := 0
		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1, Binder: binder}}
		w := newWindowRuntime(app, "w-flash-hide", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Focusable().
				OnKeyDown(func(cx *Cx, e KeyEvent) bool {
					if e.Key == "right" {
						step++
						if step == 1 {
							cx.FlashScrollbars("missing-scroll")
						}
						return true
					}
					return false
				})
		}))
		app.windows = append(app.windows, w)
		w.plat = pw
		rec := w.enableMetrics()
		exec.registerWindow(w, pw.Target())

		var appErrs []error
		app.OnError(func(err error) {
			appErrs = append(appErrs, err)
			(*platformHandler)(w).VisibilityChanged(false)
		})

		// Present gen 1 and focused gen 2.
		w.markDirty()
		w.produceFrame(true)
		waitForCond(t, "gen 1 acquire", 2*time.Second, func() bool {
			return len(dev.acquiredIDs()) >= 1
		})
		(*platformHandler)(w).Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
		waitForCond(t, "gen 1 presented", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= 1
		})
		w.setFocus("root", false)
		w.produceFrame(true)
		waitForCond(t, "gen 2 acquire", 2*time.Second, func() bool {
			return len(dev.acquiredIDs()) >= 2
		})
		(*platformHandler)(w).Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
		waitForCond(t, "gen 2 presented", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= 2
		})
		rec.Drain()

		const age1 = 35 * time.Millisecond
		const age2 = 15 * time.Millisecond
		now := time.Now()
		acquiresBefore := len(dev.acquiredIDs())
		(*platformHandler)(w).Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age1)})
		(*platformHandler)(w).Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age2)})

		// Frame() commits gen 4, then async consumeScrollbarFlashes fires OnError -> synchronous Hide().
		// Post-callback re-check must skip submit AND preserve both events in committedInput.
		(*platformHandler)(w).Frame(platform.FrameInfo{Signal: now})
		exec.drainReceipts()
		if len(appErrs) != 1 || !w.platHidden || !w.metricHasPendingInput() || len(dev.acquiredIDs()) != acquiresBefore {
			t.Fatalf("sync Hide in consumeScrollbarFlashes: errs=%v hidden=%v pending=%v acquires=%d->%d",
				appErrs, w.platHidden, w.metricHasPendingInput(), acquiresBefore, len(dev.acquiredIDs()))
		}
		rows := rec.Drain()
		if len(rows) != 2 || !rows[0].DiscreteFlush || rows[0].Input.Events != 0 ||
			rows[1].DiscreteFlush || !rows[1].Committed || rows[1].Input.Events != 0 || rows[1].Input.HasDiscrete {
			t.Fatalf("unexpected rows before re-show resubmit: %+v", rows)
		}

		// Re-show and present: must settle both committed events with handoff & glass latencies.
		sig := time.Now()
		(*platformHandler)(w).VisibilityChanged(true)
		(*platformHandler)(w).Frame(platform.FrameInfo{Signal: sig})
		waitForCond(t, "resubmit acquire after show", 2*time.Second, func() bool {
			return len(dev.acquiredIDs()) > acquiresBefore
		})
		(*platformHandler)(w).Presented(platform.PresentationFeedback{
			FrameID:     dev.lastAcquiredID(),
			PresentedAt: sig.Add(20 * time.Millisecond),
		})
		waitForCond(t, "resubmit presented after show", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen == w.presented.gen && !w.metricHasPendingInput()
		})
		rows = rec.Drain()
		if len(rows) != 1 || rows[0].Input.Events != 2 || !rows[0].Input.HasDiscrete || rows[0].Input.Discrete < age1 ||
			!rows[0].Input.HasDiscreteGlass || rows[0].Input.DiscreteGlass < age1+20*time.Millisecond {
			t.Fatalf("resubmit after sync Hide did not settle committedInput latencies: %+v", rows)
		}
	})

	t.Run("DeferredDestroy_shutdown_timeout_settles_committed_input", func(t *testing.T) {
		dev := newOrderedMetricsDevice()
		backend := newWebGPUTestBackend(dev)
		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		app.gpu = backend
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec

		var gate chan struct{}
		var closeGate sync.Once
		unlockGate := func() {
			closeGate.Do(func() {
				if gate != nil {
					close(gate)
				}
			})
		}
		t.Cleanup(func() {
			unlockGate()
			exec.shutdown(nil)
			drainFakePlatform(plat)
		})

		newWin := func(id string, surfID uintptr) (*windowRuntime, *metricsRecorder) {
			pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: surfID}}
			w := newWindowRuntime(app, id, WindowOptions{Width: 240, Height: 180}, newView(func(*Cx) Element {
				return Div().ID("root").Focusable().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					return e.Key == "right"
				})
			}))
			app.windows = append(app.windows, w)
			w.plat = pw
			rec := w.enableMetrics()
			exec.registerWindow(w, pw.Target())
			w.markDirty()
			w.produceFrame(true)
			waitForCond(t, id+" gen 1", 2*time.Second, func() bool {
				drainFakePlatform(plat)
				return w.visualGen >= 1
			})
			w.setFocus("root", false)
			w.produceFrame(true)
			waitForCond(t, id+" gen 2", 2*time.Second, func() bool {
				drainFakePlatform(plat)
				return w.visualGen >= 2
			})
			rec.Drain()
			return w, rec
		}

		w1, rec1 := newWin("w-dd-1", 1)
		w2, rec2 := newWin("w-dd-2", 2)
		wBlock, _ := newWin("w-block", 3)

		now := time.Now()
		for _, w := range []*windowRuntime{w1, w2} {
			(*platformHandler)(w).Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-30 * time.Millisecond)})
			(*platformHandler)(w).Key(platform.KeyEvent{Down: true, Key: "f12", Time: now.Add(-10 * time.Millisecond)})
			if !w.metricHasPendingInput() {
				t.Fatalf("%s missing committedInput after flush", w.id)
			}
		}
		rec1.Drain()
		rec2.Drain()

		// Wedge the render thread on wBlock before DeferredDestroy closes w1.
		gate = dev.armNextAcquire()
		wBlock.markDirty()
		wBlock.produceFrame(true)
		select {
		case <-dev.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for render thread to block in CurrentTexture")
		}

		// Close w1 with DeferredDestroy hold while render thread is wedged.
		w1.closeRuntime()
		if !w1.metricHasPendingInput() {
			t.Fatal("expected w1 committedInput to remain queued before shutdown timeout")
		}
		if rows := rec1.Drain(); len(rows) != 0 {
			t.Fatalf("unexpected rows on w1 before shutdown timeout: %+v", rows)
		}

		// Force shutdown(nil) timeout -> shutdownTimedOut must settle w1 immediately.
		base := time.Unix(24000, 0)
		var ticks atomic.Int64
		exec.nowFn = func() time.Time {
			return base.Add(time.Duration(ticks.Add(1)) * (threadedShutdownTimeout + time.Millisecond))
		}
		exec.shutdown(nil)

		rows1 := rec1.Drain()
		if len(rows1) != 1 || rows1[0].Committed || rows1[0].DiscreteFlush ||
			rows1[0].Input.Events != 1 || rows1[0].Input.HasDiscrete || rows1[0].Input.HasDiscreteGlass {
			t.Fatalf("shutdown timeout did not settle w1 DeferredDestroy committedInput: %+v", rows1)
		}
		if w1.metricHasPendingInput() {
			t.Fatal("w1 committedInput leaked after shutdown timeout")
		}

		// Closing w2 after shutdownTimedOut is already true must settle immediately in closeWindow.
		w2.closeRuntime()
		rows2 := rec2.Drain()
		if len(rows2) != 1 || rows2[0].Committed || rows2[0].DiscreteFlush ||
			rows2[0].Input.Events != 1 || rows2[0].Input.HasDiscrete || rows2[0].Input.HasDiscreteGlass {
			t.Fatalf("closeRuntime after shutdownTimedOut did not settle w2 DeferredDestroy committedInput: %+v", rows2)
		}
		if w2.metricHasPendingInput() {
			t.Fatal("w2 committedInput leaked after shutdownTimedOut close")
		}

		unlockGate()
	})

	t.Run("Inline_surfaceConfigPending_failure_preserves_and_sync_close_settles", func(t *testing.T) {
		// Case 1: Recoverable surfaceConfigPending failure returns submit=false without calling Render,
		// preserves committedInput, and settles latencies on the next successful submit.
		t.Run("Recoverable_preserves_until_next_submit", func(t *testing.T) {
			binder := &spyPresentationBinder{}
			dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
			backend := newWebGPUTestBackend(dev)
			count := 0
			v := newView(func(*Cx) Element {
				return Div().ID("root").Focusable().
					OnKeyDown(func(_ *Cx, e KeyEvent) bool {
						if e.Key == "right" {
							count++
							return true
						}
						return false
					}).
					Child(Text(fmt.Sprintf("count=%d", count)).ID("label"))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
			t.Cleanup(h.Close)

			pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
			var handler *platformHandler
			var rec *metricsRecorder
			var cfgErr error
			var renders int
			var baseSurf gpuSurface
			h.do(func() {
				w := h.w
				w.plat = pw
				s, err := backend.newSurface(pw.Target())
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Configure(320, 240); err != nil {
					t.Fatal(err)
				}
				baseSurf = s
				wrapped := &testConfigFailSurface{gpuSurface: s, configErr: &cfgErr, renders: &renders}
				w.surface = wrapped
				rec = w.enableMetrics()
				handler = (*platformHandler)(w)
				w.setFocus("root", false)
				w.produceFrame(true)
				handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
			})
			t.Cleanup(baseSurf.Close)
			rec.Drain()

			const age1 = 40 * time.Millisecond
			const age2 = 15 * time.Millisecond
			rendersBefore := renders
			h.do(func() {
				w := h.w
				now := time.Now()
				handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age1)})
				handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-age2)})

				cfgErr = errSkipped
				w.surfaceConfigPending = true
				handler.Frame(platform.FrameInfo{Signal: now})
				if renders != rendersBefore {
					t.Fatalf("surfaceConfigPending failure still entered Render: %d->%d", rendersBefore, renders)
				}
				if !w.metricHasPendingInput() || !w.surfaceConfigPending {
					t.Fatalf("after surfaceConfigPending reject: pending=%v cfgPending=%v",
						w.metricHasPendingInput(), w.surfaceConfigPending)
				}
				rows := rec.Drain()
				if len(rows) != 2 || !rows[0].DiscreteFlush || rows[0].Input.Events != 0 ||
					rows[1].DiscreteFlush || !rows[1].Committed || rows[1].Input.Events != 0 ||
					rows[1].Input.HasDiscrete || rows[1].HasLatency {
					t.Fatalf("unexpected rows after surfaceConfigPending failure: %+v", rows)
				}

				cfgErr = nil
				sig := time.Now()
				handler.Frame(platform.FrameInfo{Signal: sig})
				if renders != rendersBefore+1 || w.surfaceConfigPending {
					t.Fatalf("recovery frame did not configure & render: renders=%d->%d cfgPending=%v",
						rendersBefore, renders, w.surfaceConfigPending)
				}
				handler.Presented(platform.PresentationFeedback{
					FrameID:     dev.lastAcquiredID(),
					PresentedAt: sig.Add(20 * time.Millisecond),
				})
			})
			rows := rec.Drain()
			if len(rows) != 1 || rows[0].Input.Events != 2 || !rows[0].Input.HasDiscrete || rows[0].Input.Discrete < age1 ||
				!rows[0].Input.HasDiscreteGlass || rows[0].Input.DiscreteGlass < age1+20*time.Millisecond {
				t.Fatalf("recovery submit lost committedInput latencies: %+v", rows)
			}
			noErrors(t, h)
		})

		// Case 2: surfaceConfigPending failure triggers applyRenderReceipt -> OnError synchronous close:
		// must restore committedInput BEFORE applyRenderReceipt so close settles Events=2 with 0 false handoff.
		t.Run("Sync_close_in_OnError_settles_without_false_handoff", func(t *testing.T) {
			binder := &spyPresentationBinder{}
			dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
			backend := newWebGPUTestBackend(dev)
			count := 0
			v := newView(func(*Cx) Element {
				return Div().ID("root").Focusable().
					OnKeyDown(func(_ *Cx, e KeyEvent) bool {
						if e.Key == "right" {
							count++
							return true
						}
						return false
					}).
					Child(Text(fmt.Sprintf("count=%d", count)).ID("label"))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
			t.Cleanup(h.Close)

			pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
			var handler *platformHandler
			var rec *metricsRecorder
			var cfgErr error
			var renders int
			var baseSurf gpuSurface
			h.do(func() {
				w := h.w
				w.plat = pw
				s, err := backend.newSurface(pw.Target())
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Configure(320, 240); err != nil {
					t.Fatal(err)
				}
				baseSurf = s
				w.surface = &testConfigFailSurface{gpuSurface: s, configErr: &cfgErr, renders: &renders}
				rec = w.enableMetrics()
				handler = (*platformHandler)(w)
				w.setFocus("root", false)
				w.produceFrame(true)
				handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
			})
			t.Cleanup(baseSurf.Close)
			rec.Drain()

			var appErrs []error
			h.app.OnError(func(err error) {
				appErrs = append(appErrs, err)
				h.w.closeRuntime()
			})

			rendersBefore := renders
			h.do(func() {
				w := h.w
				now := time.Now()
				handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-35 * time.Millisecond)})
				handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: now.Add(-15 * time.Millisecond)})

				cfgErr = errors.New("configure failed")
				w.surfaceConfigPending = true
				handler.Frame(platform.FrameInfo{Signal: now})
				if len(appErrs) != 1 || !w.closed || renders != rendersBefore || w.metricHasPendingInput() {
					t.Fatalf("unexpected sync-close state: errs=%v closed=%v renders=%d->%d pending=%v",
						appErrs, w.closed, rendersBefore, renders, w.metricHasPendingInput())
				}
			})

			rows := rec.Drain()
			if len(rows) != 3 {
				t.Fatalf("want 3 rows [flush, rejected config, close settlement], got %+v", rows)
			}
			if !rows[0].DiscreteFlush || rows[0].Input.Events != 0 {
				t.Fatalf("unexpected flush row[0]: %+v", rows[0])
			}
			if rows[1].DiscreteFlush || !rows[1].Committed || rows[1].Input.Events != 0 || rows[1].Input.HasDiscrete {
				t.Fatalf("rejected config row[1] falsely recorded handoff: %+v", rows[1])
			}
			if rows[2].DiscreteFlush || rows[2].Committed || rows[2].Produced ||
				rows[2].Input.Events != 2 || rows[2].Input.HasDiscrete || rows[2].Input.HasDiscreteGlass {
				t.Fatalf("sync-close settlement row[2] lost events or kept latency: %+v", rows[2])
			}
		})
	})
}

type testConfigFailSurface struct {
	gpuSurface
	configErr *error
	renders   *int
}

func (s *testConfigFailSurface) Configure(w, h int) error {
	if s.configErr != nil && *s.configErr != nil {
		return *s.configErr
	}
	return s.gpuSurface.Configure(w, h)
}

func (s *testConfigFailSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	if s.renders != nil {
		*s.renders++
	}
	return s.gpuSurface.Render(sc, r)
}

func (s *testConfigFailSurface) SetNextPresentation(pf platform.PresentationFrame) {
	if ps, ok := s.gpuSurface.(presentationSurface); ok {
		ps.SetNextPresentation(pf)
	}
}

func (s *testConfigFailSurface) SetNextFrame(id uint64) {
	if fs, ok := s.gpuSurface.(frameIDSurface); ok {
		fs.SetNextFrame(id)
	}
}

func (s *testConfigFailSurface) renderMeasured(sc *scene.Scene, r scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
	if s.renders != nil {
		*s.renders++
	}
	if ms, ok := s.gpuSurface.(interface {
		renderMeasured(*scene.Scene, scene.GlyphRasterizer, *gpu.RenderTiming) error
	}); ok {
		return ms.renderMeasured(sc, r, timing)
	}
	return s.gpuSurface.Render(sc, r)
}

func TestDiscreteInputMetricsFeedbackSurvivesDiscreteFlushes(t *testing.T) {
	binder := &spyPresentationBinder{}
	dev := &spyAcquireDevice{Device: webgputest.New(), binder: binder}
	backend := newWebGPUTestBackend(dev)

	step := 0
	v := newView(func(*Cx) Element {
		return Div().ID("root").Focusable().
			OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				if e.Key == "right" {
					step++
					return true
				}
				return false
			}).
			Child(Text(fmt.Sprintf("step=%d", step)).ID("label"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	t.Cleanup(h.Close)

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Binder: binder}}
	var handler *platformHandler
	var rec *metricsRecorder
	var surf gpuSurface
	h.do(func() {
		w := h.w
		w.plat = pw
		var err error
		surf, err = backend.newSurface(pw.Target())
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(320, 240); err != nil {
			t.Fatal(err)
		}
		w.surface = surf
		rec = w.enableMetrics()
		handler = (*platformHandler)(w)
		w.setFocus("root", false)
		w.produceFrame(true)
		handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: time.Now()})
	})
	t.Cleanup(surf.Close)
	rec.Drain()

	var realGen uint64
	var realSub uint64
	sig1 := time.Now()
	const flushBursts = 34 // > maxStagedFeedbackQueue (32)
	h.do(func() {
		w := h.w
		w.markDirty()
		handler.Frame(platform.FrameInfo{Signal: sig1})
		realGen = w.presented.gen
		realSub = dev.lastAcquiredID()
		if w.metricsState.stagedCount != 1 || !w.metricsState.staged[0].awaitingFeedback {
			t.Fatalf("expected real frame gen %d awaiting feedback in staged[0], got count=%d staged0=%+v",
				realGen, w.metricsState.stagedCount, w.metricsState.staged[0])
		}

		// Fire >= 33 consecutive discrete flushes while gen realGen awaits presentation feedback.
		for range flushBursts {
			handler.Key(platform.KeyEvent{Down: true, Key: "right", Time: time.Now()})
		}
		handler.Key(platform.KeyEvent{Down: true, Key: "f12", Time: time.Now()})

		if w.metricsState.stagedCount != 2 || len(w.metricsState.stagedOverflow) != flushBursts-1 ||
			w.metricsState.staged[0].frame.Gen != realGen ||
			!w.metricsState.staged[0].awaitingFeedback || w.metricsState.staged[0].frame.NoFeedback {
			t.Fatalf("discrete flushes corrupted/evicted head awaiting feedback: count=%d overflow=%d staged0=%+v",
				w.metricsState.stagedCount, len(w.metricsState.stagedOverflow), w.metricsState.staged[0])
		}
	})

	// Maintain strict gen ordering in frames.csv: discrete flushes must not emit ahead of realGen.
	if early := rec.Drain(); len(early) != 0 {
		t.Fatalf("expected 0 out-of-order rows before realGen feedback, got %d: %+v", len(early), early)
	}

	// Late presentation feedback for realGen resolves GlassLatency cleanly without NoFeedback,
	// then flushes realGen followed by all queued discrete_flush rows in monotonic Gen order.
	h.do(func() {
		handler.Presented(platform.PresentationFeedback{
			FrameID:     realSub,
			PresentedAt: sig1.Add(18 * time.Millisecond),
		})
		if h.w.metricsState.stagedCount != 0 || len(h.w.metricsState.stagedOverflow) != 0 {
			t.Fatalf("staged queue not drained after feedback: count=%d overflow=%d",
				h.w.metricsState.stagedCount, len(h.w.metricsState.stagedOverflow))
		}
	})
	rows := rec.Drain()
	if len(rows) != 1+flushBursts {
		t.Fatalf("expected %d ordered rows [realGen + %d flushes], got %d", 1+flushBursts, flushBursts, len(rows))
	}
	if rows[0].Gen != realGen || rows[0].DiscreteFlush || rows[0].NoFeedback ||
		!rows[0].HasGlassLatency || rows[0].GlassLatency != 18*time.Millisecond {
		t.Fatalf("real frame feedback corrupted after >=33 discrete flushes: %+v", rows[0])
	}
	prevGen := rows[0].Gen
	for i := 1; i < len(rows); i++ {
		if !rows[i].DiscreteFlush || rows[i].NoFeedback || rows[i].Gen <= prevGen {
			t.Fatalf("flush row[%d] out of order or corrupted: prevGen=%d row=%+v", i, prevGen, rows[i])
		}
		prevGen = rows[i].Gen
	}
	noErrors(t, h)
}
