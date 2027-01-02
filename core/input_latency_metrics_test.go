//go:build ambi_metrics

package core

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func enableTestInputLatencyMetrics(w *Window) {
	if w != nil {
		w.enableMetrics()
	}
}

func TestInputLatencyAttribution(t *testing.T) {
	t.Run("mark_translation_and_callback_steal_guard", func(t *testing.T) {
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
		w.enableMetrics()

		// Outer input e1 does not directly invalidate.
		t1 := time.Now().Add(-20 * time.Millisecond)
		s1 := w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: t1})

		// Nested queued event e2 (with valid metric) invalidates during e1's dispatch.
		t2 := time.Now().Add(-10 * time.Millisecond)
		s2 := w.metricResumeQueuedInput(inputKindKey, pendingInputMetric{
			valid:    true,
			discrete: true,
			events:   1,
			at:       t2,
			wait:     2 * time.Millisecond,
			hasWait:  true,
		})
		w.metricInvalidated()
		w.metricInputEnd(s2, true)

		// Nested queued event e3 without sample (e.g., asyncPaste/IME) clears cur and invalidates.
		s3 := w.metricResumeQueuedInput(inputKindAsyncPaste, pendingInputMetric{})
		if w.metrics.input.cur.active {
			t.Fatal("metricResumeQueuedInput with !valid must clear cur")
		}
		w.metricInvalidated()
		w.metricInputEnd(s3, true)

		// While inside callback dispatchDepth > enterDepth, metricTakeCurForQueue must refuse to steal outer cur.
		w.input.dispatchDepth = 1
		if stolen := w.metricTakeCurForQueue(inputKindPointer, pendingInputMetric{}); stolen.valid {
			t.Fatalf("callback at deeper dispatchDepth stole outer cur: %+v", stolen)
		}
		w.input.dispatchDepth = 0

		// e1 itself did not invalidate -> translated mark equals current invalidations -> e1 NOT attributed.
		w.metricInputEnd(s1, true)
		if w.metrics.pending.Input.Events != 1 || !w.metrics.pending.Input.firstAt.Equal(t2) {
			t.Fatalf("expected only e2 attributed (not e1): %+v", w.metrics.pending.Input)
		}
	})

	t.Run("preflush_suspended_stack_cap_and_overflow_slow_path", func(t *testing.T) {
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
		w.enableMetrics()

		// Fill all 4 suspended slots (cap=4) plus 5th (cap+1 slow path -> immediate count-only absorb).
		tokens := make([]preflushSuspendToken, maxSuspendedPreflushSlots)
		base := time.Now().Add(-30 * time.Millisecond)
		for i := range maxSuspendedPreflushSlots {
			_ = w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: base.Add(time.Duration(i) * time.Millisecond)})
			tokens[i] = w.metricSuspendPendingInputForPreflush()
			if tokens[i].epoch == 0 {
				t.Fatalf("slot %d failed to suspend", i)
			}
		}
		if w.metrics.input.suspendedLen != maxSuspendedPreflushSlots {
			t.Fatalf("suspendedLen = %d, want %d", w.metrics.input.suspendedLen, maxSuspendedPreflushSlots)
		}
		// 5th suspend hits cap+1 overflow slow path.
		_ = w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: base.Add(4 * time.Millisecond)})
		tokOverflow := w.metricSuspendPendingInputForPreflush()
		if tokOverflow.epoch != 0 {
			t.Fatalf("5th suspend returned non-zero token %+v", tokOverflow)
		}
		if w.metrics.committedInput.Events != 1 || !w.metrics.committedInput.HasWait {
			t.Fatalf("5th suspend overflow slow path did not absorb count-only with Wait: %+v", w.metrics.committedInput)
		}

		// Finish slot 3 with ready=false -> count-only absorb.
		w.metricFinishPreflushInput(tokens[3], false)
		if w.metrics.committedInput.Events != 2 {
			t.Fatalf("ready=false preflush did not count-only absorb: %+v", w.metrics.committedInput)
		}
		// Finish slot 2 with ready=true after invalidation during flush -> restores cur with reset mark.
		w.metricInvalidated()
		w.metricFinishPreflushInput(tokens[2], true)
		if !w.metrics.input.cur.active || w.metrics.input.cur.mark != w.metrics.input.invalidations {
			t.Fatalf("ready=true preflush did not reset mark: cur=%+v inv=%d",
				w.metrics.input.cur, w.metrics.input.invalidations)
		}
		// Close phase 1 consumes remaining slots 0 and 1; subsequent finish calls are idempotent no-ops.
		w.closed = true
		w.metricFlushPending()
		if w.metrics.input.suspendedLen != 0 {
			t.Fatalf("suspendedLen after close flush = %d, want 0", w.metrics.input.suspendedLen)
		}
		w.metricFinishPreflushInput(tokens[1], true)
		w.metricFinishPreflushInput(tokens[0], false)
	})

	t.Run("discarded_queued_input_preserves_wait_without_latency", func(t *testing.T) {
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
		w.enableMetrics()

		at := time.Now().Add(-8 * time.Millisecond)
		w.metricDiscardQueuedInput(pendingInputMetric{
			valid:     true,
			discrete:  true,
			hasWait:   true,
			events:    2,
			fallbacks: 1,
			at:        at,
			wait:      7 * time.Millisecond,
		})
		ci := w.metrics.committedInput
		if ci.Events != 2 || ci.Fallbacks != 1 || !ci.HasWait || ci.Wait != 7*time.Millisecond {
			t.Fatalf("discarded queued input lost Wait/counts: %+v", ci)
		}
		if !ci.continuousAt.IsZero() || !ci.discreteAt.IsZero() {
			t.Fatalf("discarded queued input must not preserve latency timestamps: %+v", ci)
		}
		// Merging into a fresh inputMetrics preserves Wait because firstAt == at.
		var dst inputMetrics
		dst.merge(&ci)
		if !dst.HasWait || dst.Wait != 7*time.Millisecond || dst.Events != 2 {
			t.Fatalf("merge dropped Wait from discarded queued input: %+v", dst)
		}
		dst.handoff(time.Now())
		if dst.HasContinuous || dst.HasDiscrete {
			t.Fatalf("discarded queued input forged handoff latency: %+v", dst)
		}
	})

	t.Run("hidden_retained_release_and_trailing_pointer_move_coalesce", func(t *testing.T) {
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
		w.enableMetrics()
		hc.Frame()

		// Coalesce two trailing PointerMove events preserving earlier timestamp and summing events/fallbacks.
		tEarly := time.Now().Add(-15 * time.Millisecond)
		tLate := time.Now().Add(-5 * time.Millisecond)
		m1 := pendingInputMetric{valid: true, events: 1, fallbacks: 0, at: tEarly, wait: 3 * time.Millisecond, hasWait: true}
		m2 := pendingInputMetric{valid: true, events: 1, fallbacks: 1, at: tLate, wait: 0, hasWait: false}
		merged := mergePendingInputMetric(m2, m1)
		if merged.events != 2 || merged.fallbacks != 1 || !merged.at.Equal(tEarly) || !merged.hasWait || merged.wait != 3*time.Millisecond {
			t.Fatalf("mergePendingInputMetric mismatch: %+v", merged)
		}
		if got := mergePendingInputMetric(pendingInputMetric{}, m1); got != m1 {
			t.Fatalf("merge with invalid a mismatch: %+v", got)
		}
		if got := mergePendingInputMetric(m1, pendingInputMetric{}); got != m1 {
			t.Fatalf("merge with invalid b mismatch: %+v", got)
		}

		// Enqueue pointer move coalescing through inputRouter.
		sA := w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerMove, Time: tEarly})
		_ = w.input.enqueuePendingInput(pendingInput{
			kind:    inputKindPointer,
			pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Position: Point{X: 1, Y: 1}},
		})
		w.metricInputEnd(sA, true)
		sB := w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerMove, Time: tLate})
		_ = w.input.enqueuePendingInput(pendingInput{
			kind:    inputKindPointer,
			pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Position: Point{X: 2, Y: 2}},
		})
		w.metricInputEnd(sB, true)
		if len(w.input.queue.events) != 1 || w.input.queue.events[0].metric.events != 2 {
			t.Fatalf("trailing PointerMove did not coalesce metrics: %+v", w.input.queue.events)
		}

		// Drain while hidden absorbs count-only without dropping events.
		w.hidden = true
		w.input.pointers = append(w.input.pointers, pointerSession{
			id:              MousePointerID,
			typ:             PointerMouse,
			retainedButtons: PointerButtonsPrimary,
		})
		w.drainPendingInputsAtSafeExit()
		if w.metrics.committedInput.Events != 2 {
			t.Fatalf("hidden drain lost queued input counts: %+v", w.metrics.committedInput)
		}

		// Disallowed kind (unfocused key on a visible real window) also absorbs count-only.
		w.hidden = false
		w.headless = false
		w.active = false
		w.input.queue.events = append(w.input.queue.events, pendingInput{
			kind:   inputKindKey,
			metric: m1,
			key:    KeyEvent{Key: KeyEnter},
		})
		w.drainPendingInputsAtSafeExit()
		w.headless = true
		if w.metrics.committedInput.Events != 3 {
			t.Fatalf("disallowed input kind drain lost counts: %+v", w.metrics.committedInput)
		}
	})

	t.Run("continuous_add_and_nil_boundary_guards", func(t *testing.T) {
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
		w.enableMetrics()

		// inputMetrics.add with continuous sample and zero-events normalization.
		t0 := time.Now().Add(-10 * time.Millisecond)
		var im inputMetrics
		im.add(&inputSample{active: true, discrete: false, events: 0, at: t0, wait: 3 * time.Millisecond, hasWait: true})
		if im.Events != 1 || !im.continuousAt.Equal(t0) {
			t.Fatalf("continuous zero-event add mismatch: %+v", im)
		}

		// Nil / invalid / stale-epoch guards across queue & pre-flush helpers.
		var nilWin *Window
		nilWin.metricInputEnd(savedInputState{}, true)
		nilWin.metricKeyReclassify(KeyEvent{Key: KeyEnter})
		if got := nilWin.metricTakeCurForQueue(inputKindKey, pendingInputMetric{}); got.valid {
			t.Fatalf("nil metricTakeCurForQueue = %+v", got)
		}
		preset := pendingInputMetric{valid: true, events: 2, at: t0}
		if got := w.metricTakeCurForQueue(inputKindKey, preset); !got.valid || got.events != 2 {
			t.Fatalf("metricTakeCurForQueue did not preserve existing metric: %+v", got)
		}
		if got := w.metricTakeCurForQueue(inputKindKey, pendingInputMetric{}); got.valid {
			t.Fatalf("inactive metricTakeCurForQueue = %+v", got)
		}
		_ = nilWin.metricResumeQueuedInput(inputKindKey, pendingInputMetric{})
		savedZero := w.metricResumeQueuedInput(inputKindKey, pendingInputMetric{valid: true, events: 0, at: t0})
		if w.metrics.input.cur.events != 1 {
			t.Fatalf("metricResumeQueuedInput zero-event normalization = %d, want 1", w.metrics.input.cur.events)
		}
		w.metricInputEnd(savedZero, true)

		nilWin.metricDiscardQueuedInput(pendingInputMetric{})
		beforeEv := w.metrics.committedInput.Events
		w.metricDiscardQueuedInput(pendingInputMetric{valid: true, events: 0, at: t0})
		if w.metrics.committedInput.Events != beforeEv+1 {
			t.Fatalf("metricDiscardQueuedInput zero-event normalization failed: %d -> %d", beforeEv, w.metrics.committedInput.Events)
		}

		// Pre-flush suspend/finish nil, inactive, epoch wraparound, and stale token paths.
		if tok := nilWin.metricSuspendPendingInputForPreflush(); tok.epoch != 0 {
			t.Fatalf("nil metricSuspendPendingInputForPreflush = %+v", tok)
		}
		if tok := w.metricSuspendPendingInputForPreflush(); tok.epoch != 0 {
			t.Fatalf("inactive metricSuspendPendingInputForPreflush = %+v", tok)
		}
		sKey := w.metricKeyInputBegin(platform.KeyEvent{Key: "a", Down: true, Time: t0})
		w.metrics.input.suspendEpoch = ^uint32(0)
		wrapTok := w.metricSuspendPendingInputForPreflush()
		if wrapTok.epoch != 1 {
			t.Fatalf("suspendEpoch wraparound = %+v, want epoch=1", wrapTok)
		}
		nilWin.metricFinishPreflushInput(wrapTok, true)
		// Stale epoch token is ignored without disturbing slot.
		staleTok := wrapTok
		staleTok.epoch = 999
		w.metricFinishPreflushInput(staleTok, true)
		w.metricFinishPreflushInput(wrapTok, true)
		w.metricInputEnd(sKey, true)
	})

	t.Run("sync_close_inside_input_callback_preserves_counts", func(t *testing.T) {
		// 1. Real window pointer callback mutates state and synchronously calls w.Close().
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		gpuBE := &fakeGPUBackend{}

		var rec *metricsRecorder
		var closedWin *Window
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			clicks := NewState(0)
			var w *Window
			var openErr error
			w, openErr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Func(func(cx *Cx) Element {
				_ = clicks.Get(cx)
				return Div().Style(NewStyle().Width(200).Height(120).Build()).OnPointer(func(_ *Cx, e PointerEvent) bool {
					if e.Phase == PointerDown {
						clicks.Set(1)
						w.Close()
					}
					return true
				})
			}))
			if openErr != nil {
				return openErr
			}
			closedWin = w
			fw.h.Frame(platform.FrameInfo{Signal: time.Now()})
			rec = w.enableMetrics()
			fw.h.Pointer(platform.PointerEvent{
				Phase:   platform.PointerDown,
				Type:    platform.PointerMouse,
				Button:  platform.PointerButtonPrimary,
				Buttons: platform.PointerButtonsPrimary,
				Primary: true,
				X:       50,
				Y:       50,
				Time:    time.Now().Add(-3 * time.Millisecond),
			})
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if closedWin.metrics.recorder != nil {
			t.Fatal("recorder not finalized after pointer callback exited following sync close")
		}
		if closedWin.metrics.input.activeDepth != 0 {
			t.Fatalf("input.activeDepth = %d, want 0", closedWin.metrics.input.activeDepth)
		}
		frames := rec.Drain()
		if len(frames) != 1 || frames[0].Input.Events != 1 || frames[0].Input.HasDiscrete || frames[0].Input.HasDiscreteGlass || !frames[0].Input.HasWait {
			t.Fatalf("sync close in pointer callback frames = %+v, want 1 count-only row with Events=1", frames)
		}

		// 2. Nested input dispatches closing synchronously inside inner input preserve both outer and inner counts.
		hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         NewApp(),
			Root:        Div().Style(NewStyle().Width(100).Height(100).Build()),
			Width:       100,
			Height:      100,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		w2 := hc.win
		rec2 := w2.enableMetrics()

		sOuter := w2.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: time.Now().Add(-6 * time.Millisecond)})
		w2.metricInvalidated()
		sInner := w2.metricResumeQueuedInput(inputKindKey, pendingInputMetric{
			valid:    true,
			discrete: true,
			events:   1,
			at:       time.Now().Add(-2 * time.Millisecond),
			wait:     time.Millisecond,
			hasWait:  true,
		})
		w2.metricInvalidated()
		w2.closed = true
		w2.metricFlushPending()
		if w2.metrics.recorder == nil {
			t.Fatal("metricFlushPending finalized recorder while nested input dispatches were still active")
		}
		w2.metricInputEnd(sInner, true)
		if w2.metrics.recorder == nil {
			t.Fatal("inner metricInputEnd finalized recorder while outer input dispatch was still active")
		}
		w2.metricInputEnd(sOuter, true)
		if w2.metrics.recorder != nil || w2.metrics.input.activeDepth != 0 {
			t.Fatalf("outer metricInputEnd failed to finalize closed window: rec=%v depth=%d",
				w2.metrics.recorder != nil, w2.metrics.input.activeDepth)
		}
		frames2 := rec2.Drain()
		if len(frames2) != 1 || frames2[0].Input.Events != 2 || frames2[0].Input.HasDiscrete {
			t.Fatalf("nested sync-close frames = %+v, want 1 count-only row with Events=2", frames2)
		}
		hc.Close()

		// 3. Nested DiscreteFlush frame closing synchronously inside an active input defers finalize until outer input ends.
		hc3 := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         NewApp(),
			Root:        Div().Style(NewStyle().Width(100).Height(100).Build()),
			Width:       100,
			Height:      100,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		w3 := hc3.win
		rec3 := w3.enableMetrics()

		sIn := w3.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: time.Now().Add(-4 * time.Millisecond)})
		sDF := w3.metricFrameBegin(true)
		w3.closed = true
		w3.metricFlushPending()
		w3.metricFrameEndRestore(true, sDF)
		if w3.metrics.recorder == nil {
			t.Fatal("DiscreteFlush finishActiveFrame finalized recorder while outer input was still active")
		}
		w3.metricInvalidated()
		w3.metricInputEnd(sIn, true)
		if w3.metrics.recorder != nil {
			t.Fatal("outer metricInputEnd did not finalize after nested DiscreteFlush sync close")
		}
		frames3 := rec3.Drain()
		if len(frames3) != 2 || !frames3[0].DiscreteFlush || frames3[1].Input.Events != 1 {
			t.Fatalf("input + nested DiscreteFlush sync-close frames = %+v, want [DiscreteFlush, count-only Events=1]", frames3)
		}
		hc3.Close()
	})
}

func TestKeyReclassifyAfterPreflush(t *testing.T) {
	st := NewTextFieldState("abc")
	hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
		App: NewApp(),
		Root: Column(
			EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()),
		).Style(NewStyle().Width(240).Height(120).Build()),
		Width:       240,
		Height:      120,
		Scale:       1,
		ManualClock: true,
	}).(*headlessCore)
	defer hc.Close()
	w := hc.win
	w.enableMetrics()
	hc.Frame()

	// Before focusing EditableText, typing 'a' is classified discrete.
	s := w.metricKeyInputBegin(platform.KeyEvent{Key: "a", Down: true, Time: time.Now()})
	if !w.metrics.input.cur.discrete {
		t.Fatal("expected discrete=true before focusing EditableText")
	}

	// Focus EditableText and reclassify -> continuous (discrete=false).
	edID, err := w.pipeline.tree.lookupByID("ed")
	if err != nil || edID == 0 {
		t.Fatalf("missing EditableText node: id=%d err=%v", edID, err)
	}
	w.focus.nodeID = edID
	w.metricKeyReclassify(KeyEvent{Key: "a"})
	if w.metrics.input.cur.discrete {
		t.Fatal("expected discrete=false after focusing EditableText")
	}

	// Special keys, primary shortcut modifier, and auto-repeat classifications.
	w.metricKeyReclassify(KeyEvent{Key: KeyEnter})
	if !w.metrics.input.cur.discrete {
		t.Fatal("KeyEnter must be discrete")
	}
	w.metricKeyReclassify(KeyEvent{Key: "a", Modifiers: modKey()})
	if !w.metrics.input.cur.discrete {
		t.Fatal("shortcut with modKey must be discrete")
	}
	w.metricKeyReclassify(KeyEvent{Key: KeyEnter, Repeat: true})
	if w.metrics.input.cur.discrete {
		t.Fatal("auto-repeat key must be continuous")
	}
	w.metricInputEnd(s, true)
}

func TestInputNotedLifecycle(t *testing.T) {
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
	h := &realWindowHandler{win: w}

	// 1. Even with recorder == nil, panic unwind out of outermost dispatch clears noted.
	notedAt := time.Now().Add(-5 * time.Millisecond)
	h.NoteInputTime(notedAt)
	saved := w.metricTextInputBegin()
	w.metricInputEnd(saved, false) // completed=false -> panic unwind
	if !w.metrics.input.noted.IsZero() {
		t.Fatalf("noted timestamp survived panic unwind with recorder==nil: %v", w.metrics.input.noted)
	}

	// 2. Normal completion preserves noted for paired Key -> Text delivery; Text reads noted without consuming.
	w.enableMetrics()
	h.NoteInputTime(notedAt)
	sKey := w.metricKeyInputBegin(platform.KeyEvent{Key: "a", Down: true})
	if !w.metrics.input.cur.at.Equal(notedAt) || w.metrics.input.cur.fallbacks != 0 {
		t.Fatalf("key with zero Time did not adopt noted time: %+v", w.metrics.input.cur)
	}
	w.metricInputEnd(sKey, true)
	if !w.metrics.input.noted.Equal(notedAt) {
		t.Fatal("normal completion cleared noted before paired Text delivery")
	}
	sText := w.metricTextInputBegin()
	if !w.metrics.input.cur.at.Equal(notedAt) {
		t.Fatalf("text did not read noted time: %+v", w.metrics.input.cur)
	}
	w.metricInputEnd(sText, true)

	// 3. Zero noted + zero event time triggers fallback count.
	h.NoteInputTime(time.Time{})
	sScroll := w.metricScrollInputBegin(platform.ScrollEvent{DX: 1})
	if w.metrics.input.cur.fallbacks != 1 || w.metrics.input.cur.hasWait {
		t.Fatalf("zero-time scroll should record fallback=1 hasWait=false: %+v", w.metrics.input.cur)
	}
	w.metricInputEnd(sScroll, true)
}
