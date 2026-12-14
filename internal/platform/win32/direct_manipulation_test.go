package win32

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDirectManipulationEnvToggle(t *testing.T) {
	t.Setenv(dmDisableEnv, "")
	if !directManipulationEnabled() {
		t.Fatal("DirectManipulation should be enabled by default")
	}
	t.Setenv(dmDisableEnv, "1")
	if !directManipulationEnabled() {
		t.Fatal("DirectManipulation should be enabled when set to 1")
	}
	t.Setenv(dmDisableEnv, "0")
	if directManipulationEnabled() {
		t.Fatal("DirectManipulation should be disabled when set to 0")
	}
}

func TestDirectManipulationScrollAndDPI(t *testing.T) {
	s := newDMState()
	mods := platform.ModShift

	if ev, ok, reset := s.onStatusChanged(dmStatusRunning, dmStatusEnabled, 120, 80, mods); ok || reset {
		t.Fatalf("unexpected event on ENABLED->RUNNING: ev=%+v ok=%v reset=%v", ev, ok, reset)
	}

	// Negative ty means content shifted up to reveal content further down -> positive DY.
	evs, n := s.onContentUpdated([6]float32{1, 0, 0, 1, -20, -40}, 120, 80, mods, 2.0)
	if n != 1 {
		t.Fatalf("first move count = %d, want 1", n)
	}
	want := platform.ScrollEvent{
		X: 120, Y: 80, DX: 10, DY: 20, Precise: true, Mods: mods, Phase: platform.ScrollBegin,
	}
	if evs[0] != want {
		t.Fatalf("ScrollBegin = %+v, want %+v", evs[0], want)
	}

	evs, n = s.onContentUpdated([6]float32{1, 0, 0, 1, -10, -70}, 122, 82, 0, 2.0)
	if n != 1 || evs[0].Phase != platform.ScrollUpdate || evs[0].DX != -5 || evs[0].DY != 15 {
		t.Fatalf("ScrollUpdate = %+v (n=%d), want Update DX=-5 DY=15", evs[0], n)
	}

	// Lifting fingers with no inertia -> READY emits ScrollEnd and asks for transform reset.
	ev, ok, reset := s.onStatusChanged(dmStatusReady, dmStatusRunning, 122, 82, 0)
	if !ok || !reset || ev.Phase != platform.ScrollEnd || ev.Pinch || !ev.Precise {
		t.Fatalf("RUNNING->READY = (%+v, ok=%v, reset=%v), want ScrollEnd + reset", ev, ok, reset)
	}

	// Second cycle caused by ZoomToRect reset must produce zero events and no second reset.
	if ev2, ok2, reset2 := s.onStatusChanged(dmStatusRunning, dmStatusReady, 122, 82, 0); ok2 || reset2 {
		t.Fatalf("reset cycle RUNNING: ev=%+v ok=%v reset=%v", ev2, ok2, reset2)
	}
	if evs2, n2 := s.onContentUpdated([6]float32{1, 0, 0, 1, 0, 0}, 122, 82, 0, 2.0); n2 != 0 {
		t.Fatalf("identity matrix after reset emitted %+v (n=%d)", evs2[:n2], n2)
	}
	if ev2, ok2, reset2 := s.onStatusChanged(dmStatusReady, dmStatusRunning, 122, 82, 0); ok2 || reset2 {
		t.Fatalf("second READY after reset must emit nothing: ev=%+v ok=%v reset=%v", ev2, ok2, reset2)
	}
}

func TestDirectManipulationInertiaAndInterrupt(t *testing.T) {
	s := newDMState()
	_, _, _ = s.onStatusChanged(dmStatusRunning, dmStatusEnabled, 10, 20, 0)
	evs, n := s.onContentUpdated([6]float32{1, 0, 0, 1, 0, -30}, 10, 20, 0, 1.0)
	if n != 1 || evs[0].Phase != platform.ScrollBegin || evs[0].DY != 30 {
		t.Fatalf("begin = %+v (n=%d)", evs[:n], n)
	}

	// Fingers lift -> inertia begins: emits ScrollEnd.
	ev, ok, reset := s.onStatusChanged(dmStatusInertia, dmStatusRunning, 10, 20, 0)
	if !ok || reset || ev.Phase != platform.ScrollEnd {
		t.Fatalf("RUNNING->INERTIA = (%+v, ok=%v, reset=%v)", ev, ok, reset)
	}

	// Inertia frame updates -> ScrollMomentum.
	evs, n = s.onContentUpdated([6]float32{1, 0, 0, 1, 0, -45}, 10, 20, 0, 1.0)
	if n != 1 || evs[0].Phase != platform.ScrollMomentum || evs[0].DY != 15 || !evs[0].Precise {
		t.Fatalf("momentum = %+v (n=%d)", evs[:n], n)
	}

	// Interrupt inertia with a new gesture (INERTIA -> RUNNING).
	ev, ok, reset = s.onStatusChanged(dmStatusRunning, dmStatusInertia, 12, 24, 0)
	if !ok || reset || ev.Phase != platform.ScrollMomentumEnd {
		t.Fatalf("INERTIA->RUNNING = (%+v, ok=%v, reset=%v), want ScrollMomentumEnd", ev, ok, reset)
	}

	// Baseline offset (-45) was NOT reset; new move to -55 must produce delta 10, not 55.
	evs, n = s.onContentUpdated([6]float32{1, 0, 0, 1, 0, -55}, 12, 24, 0, 1.0)
	if n != 1 || evs[0].Phase != platform.ScrollBegin || evs[0].DY != 10 {
		t.Fatalf("post-interrupt ScrollBegin = %+v (n=%d), want DY=10", evs[:n], n)
	}

	// Let natural inertia complete to READY.
	_, _, _ = s.onStatusChanged(dmStatusInertia, dmStatusRunning, 12, 24, 0)
	_, _ = s.onContentUpdated([6]float32{1, 0, 0, 1, 0, -60}, 12, 24, 0, 1.0)
	ev, ok, reset = s.onStatusChanged(dmStatusReady, dmStatusInertia, 12, 24, 0)
	if !ok || !reset || ev.Phase != platform.ScrollMomentumEnd {
		t.Fatalf("INERTIA->READY = (%+v, ok=%v, reset=%v), want ScrollMomentumEnd + reset", ev, ok, reset)
	}
}

func TestDirectManipulationScrollToPinchAndNoRevert(t *testing.T) {
	s := newDMState()
	_, _, _ = s.onStatusChanged(dmStatusRunning, dmStatusEnabled, 50, 60, 0)

	// Start with small scroll.
	evs, n := s.onContentUpdated([6]float32{1, 0, 0, 1, 0, -10}, 50, 60, 0, 1.0)
	if n != 1 || evs[0].Phase != platform.ScrollBegin {
		t.Fatalf("initial scroll = %+v (n=%d)", evs[:n], n)
	}

	// Transition into pinch: ends scroll first, then begins pinch with Magnify = 0.25.
	evs, n = s.onContentUpdated([6]float32{1.25, 0, 0, 1.25, -4, -12}, 50, 60, 0, 1.0)
	if n != 2 {
		t.Fatalf("scroll->pinch count = %d, want 2", n)
	}
	if evs[0].Phase != platform.ScrollEnd || evs[0].Pinch {
		t.Fatalf("first event on transition = %+v, want non-pinch ScrollEnd", evs[0])
	}
	if evs[1].Phase != platform.ScrollBegin || !evs[1].Pinch || !dmFloatEqual(evs[1].Magnify, 0.25) {
		t.Fatalf("second event on transition = %+v, want Pinch ScrollBegin Magnify=0.25", evs[1])
	}

	// Translation-only jitter while pinching must NOT revert to scroll or emit events.
	if evs2, n2 := s.onContentUpdated([6]float32{1.25, 0, 0, 1.25, -20, -30}, 50, 60, 0, 1.0); n2 != 0 {
		t.Fatalf("translation while pinching must be ignored, got %+v", evs2[:n2])
	}

	// Zooming back through scale=1.0 stays in pinch and computes 1.0/1.25 - 1 = -0.2.
	evs, n = s.onContentUpdated([6]float32{1.0, 0, 0, 1.0, -20, -30}, 50, 60, 0, 1.0)
	if n != 1 || evs[0].Phase != platform.ScrollUpdate || !evs[0].Pinch || !dmFloatEqual(evs[0].Magnify, -0.2) {
		t.Fatalf("pinch back through 1.0 = %+v (n=%d), want Pinch ScrollUpdate Magnify=-0.2", evs[:n], n)
	}

	// Transition to inertia after pinch ends pinch and suppresses residual scroll inertia.
	ev, ok, reset := s.onStatusChanged(dmStatusInertia, dmStatusRunning, 50, 60, 0)
	if !ok || reset || !ev.Pinch || ev.Phase != platform.ScrollEnd {
		t.Fatalf("pinch RUNNING->INERTIA = (%+v, ok=%v, reset=%v)", ev, ok, reset)
	}
	if evs2, n2 := s.onContentUpdated([6]float32{1.0, 0, 0, 1.0, -25, -35}, 50, 60, 0, 1.0); n2 != 0 {
		t.Fatalf("residual inertia after pinch emitted %+v", evs2[:n2])
	}
	if ev, ok, reset = s.onStatusChanged(dmStatusReady, dmStatusInertia, 50, 60, 0); ok || !reset {
		t.Fatalf("READY after already-ended pinch = (%+v, ok=%v, reset=%v), want no event + reset", ev, ok, reset)
	}
}

func TestDirectManipulationDegenerateAndNoOpCallbacks(t *testing.T) {
	s := newDMState()
	_, _, _ = s.onStatusChanged(dmStatusRunning, dmStatusEnabled, 0, 0, 0)

	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	for _, m := range [][6]float32{
		{0, 0, 0, 0, 10, 10},
		{-1, 0, 0, -1, 10, 10},
		{nan, 0, 0, nan, 10, 10},
		{inf, 0, 0, inf, 10, 10},
		{1, 0, 0, 1, nan, 0},
		{1, 0, 0, 1, 0, inf},
		{1 + 1e-6, 0, 0, 1 + 1e-6, 1e-6, -1e-6},
	} {
		if _, n := s.onContentUpdated(m, 0, 0, 0, 1.0); n != 0 {
			t.Fatalf("degenerate/tiny transform %v should emit 0 events, got %d", m, n)
		}
	}

	// Zero DPI scale falls back safely to 1 without producing NaN/Inf.
	evs, n := s.onContentUpdated([6]float32{1, 0, 0, 1, 0, -5}, 0, 0, 0, 0)
	if n != 1 || evs[0].DY != 5 {
		t.Fatalf("zero dpiScale fallback = %+v (n=%d), want DY=5", evs[:n], n)
	}
	ev, ok, reset := s.onStatusChanged(dmStatusReady, dmStatusRunning, 0, 0, 0)
	if !ok || !reset || ev.Phase != platform.ScrollEnd {
		t.Fatalf("cleanup READY = (%+v, ok=%v, reset=%v)", ev, ok, reset)
	}

	// Touch down and release with zero movement emits neither ScrollEnd nor MomentumEnd.
	_, _, _ = s.onStatusChanged(dmStatusRunning, dmStatusEnabled, 0, 0, 0)
	if ev, ok, reset := s.onStatusChanged(dmStatusReady, dmStatusRunning, 0, 0, 0); ok || reset {
		t.Fatalf("no-op tap emitted ev=%+v ok=%v reset=%v", ev, ok, reset)
	}
}

func TestDirectManipulationPumpLifecycle(t *testing.T) {
	s := newDMState()
	if !s.onInteraction(dmInteractionBegin) {
		t.Fatal("first BEGIN should request arming the frame clock")
	}
	if s.onInteraction(dmInteractionBegin) {
		t.Fatal("repeated BEGIN while pumping should not re-arm redundantly")
	}

	// 24 consecutive empty ticks stay active; activity resets the counter.
	for i := range dmMaxIdleTicks - 1 {
		s.beginPumpTick()
		if !s.endPumpTick() {
			t.Fatalf("pump stopped prematurely at empty tick %d", i+1)
		}
	}
	s.beginPumpTick()
	_, _ = s.onContentUpdated([6]float32{1, 0, 0, 1, 0, -10}, 0, 0, 0, 1.0)
	if !s.endPumpTick() {
		t.Fatal("active tick should keep pump alive and reset empty counter")
	}

	// Now 25 empty ticks must stop the pump.
	for i := range dmMaxIdleTicks - 1 {
		s.beginPumpTick()
		if !s.endPumpTick() {
			t.Fatalf("pump stopped early at empty tick %d", i+1)
		}
	}
	s.beginPumpTick()
	if s.endPumpTick() {
		t.Fatalf("pump still active after %d empty ticks", dmMaxIdleTicks)
	}

	// END immediately stops an active pump.
	if !s.onInteraction(dmInteractionBegin) {
		t.Fatal("second BEGIN should start pump again")
	}
	s.onInteraction(dmInteractionEnd)
	s.beginPumpTick()
	if s.endPumpTick() {
		t.Fatal("pump should stay stopped after OnInteraction(END)")
	}
	// Zero-value dmState activeScale() falls back to 1 and direct pinch from idle starts with ScrollBegin.
	var zeroDM dmState
	if ev, ok, reset := zeroDM.onStatusChanged(dmStatusRunning, dmStatusRunning, 0, 0, 0); ok || reset {
		t.Fatalf("duplicate status emitted ev=%+v ok=%v reset=%v", ev, ok, reset)
	}
	evs, n := zeroDM.onContentUpdated([6]float32{1.5, 0, 0, 1.5, 0, 0}, 30, 40, platform.ModShift, 1.0)
	if n != 1 || evs[0].Phase != platform.ScrollBegin || !evs[0].Pinch || !dmFloatEqual(evs[0].Magnify, 0.5) {
		t.Fatalf("direct pinch begin = %+v (n=%d), want Pinch ScrollBegin Magnify=0.5", evs[:n], n)
	}
	if ev, ok, reset := zeroDM.onStatusChanged(dmStatusSuspended, dmStatusRunning, 30, 40, 0); !ok || reset || !ev.Pinch || ev.Phase != platform.ScrollEnd {
		t.Fatalf("suspended while pinching = (%+v, ok=%v, reset=%v)", ev, ok, reset)
	}
}

func TestDirectManipulationIdleEndAndRebase(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pinch   bool
		inertia bool
		ready   bool
	}{
		{name: "scroll"},
		{name: "pinch", pinch: true},
		{name: "momentum", inertia: true},
		{name: "late READY", ready: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDMState()
			var ends []platform.ScrollEvent
			s.queueEnd = func(ev platform.ScrollEvent) { ends = append(ends, ev) }
			s.onInteraction(dmInteractionBegin)
			s.onStatusChanged(dmStatusRunning, dmStatusEnabled, 10, 20, 0)
			scale := float32(1)
			if tc.pinch {
				scale = 1.25
			}
			begin, n := s.onContentUpdated([6]float32{scale, 0, 0, scale, 0, -10}, 10, 20, 0, 1)
			if n != 1 || begin[0].Phase != platform.ScrollBegin || begin[0].Pinch != tc.pinch {
				t.Fatalf("begin = %+v", begin[:n])
			}
			want := platform.ScrollEnd
			if tc.inertia {
				if ev, ok, _ := s.onStatusChanged(dmStatusInertia, dmStatusRunning, 10, 20, 0); !ok || ev.Phase != platform.ScrollEnd {
					t.Fatalf("missing finger lift: %+v", ev)
				}
				want = platform.ScrollMomentumEnd
			}
			for tick := 1; tick <= 26; tick++ {
				s.beginPumpTick()
				running := s.endPumpTick()
				if running != (tick < 25) || len(ends) != min(1, tick/25) {
					t.Fatalf("tick %d: running=%v ends=%+v", tick, running, ends)
				}
			}
			if ends[0].Phase != want || ends[0].Pinch != tc.pinch || !ends[0].Precise || s.gesture != dmGestureNone || s.pinched {
				t.Fatalf("termination = %+v, state = %+v", ends, s)
			}
			if tc.ready {
				if ev, ok, reset := s.onStatusChanged(dmStatusReady, dmStatusRunning, 10, 20, 0); ok || !reset {
					t.Fatalf("late READY = %+v ok=%v reset=%v", ev, ok, reset)
				}
			}
			if !s.onInteraction(dmInteractionBegin) || len(ends) != 1 {
				t.Fatalf("restart: ends=%+v", ends)
			}
			// Without a viewport reset the first valid sample establishes all
			// three transform components, even if the driver retained a zoom.
			if !tc.ready {
				s.onContentUpdated([6]float32{}, 80, 90, 0, 1)
				scale = 1.5
				if evs, n := s.onContentUpdated([6]float32{scale, 0, 0, scale, 12, -3}, 80, 90, 0, 1); n != 0 {
					t.Fatalf("baseline jumped: %+v", evs[:n])
				}
			}
			m := [6]float32{scale, 0, 0, scale, 12, -7}
			if tc.ready {
				m[4], m[5] = 0, -4
			}
			evs, n := s.onContentUpdated(m, 80, 90, 0, 2)
			if n != 1 || evs[0] != (platform.ScrollEvent{X: 80, Y: 90, DY: 2, Phase: platform.ScrollBegin, Precise: true}) {
				t.Fatalf("new target = %+v", evs[:n])
			}
		})
	}
}

func TestDirectManipulationBeginWithoutTerminalStatus(t *testing.T) {
	s := newDMState()
	var ends []platform.ScrollEvent
	s.queueEnd = func(ev platform.ScrollEvent) { ends = append(ends, ev) }
	s.onInteraction(dmInteractionBegin)
	s.onContentUpdated([6]float32{1, 0, 0, 1, 0, -10}, 10, 20, 0, 1)
	s.onInteraction(dmInteractionEnd)
	s.onInteraction(dmInteractionBegin)
	s.onInteraction(dmInteractionBegin)
	if len(ends) != 1 || ends[0].Phase != platform.ScrollEnd {
		t.Fatalf("interrupted ends = %+v", ends)
	}
	if evs, n := s.onContentUpdated([6]float32{2, 0, 0, 2, 0, -3}, 80, 90, 0, 1); n != 0 {
		t.Fatalf("baseline emitted %+v", evs[:n])
	}
	evs, n := s.onContentUpdated([6]float32{2.5, 0, 0, 2.5, 0, -3}, 80, 90, 0, 1)
	if n != 1 || !evs[0].Pinch || evs[0].Phase != platform.ScrollBegin || evs[0].Magnify != 0.25 {
		t.Fatalf("rebased pinch = %+v", evs[:n])
	}
}

func TestDirectManipulationZeroAllocs(t *testing.T) {
	s := newDMState()
	allocs := testing.AllocsPerRun(100, func() {
		s.onInteraction(dmInteractionBegin)
		s.beginPumpTick()
		_, _, _ = s.onStatusChanged(dmStatusRunning, dmStatusEnabled, 10, 20, platform.ModCtrl)
		_, _ = s.onContentUpdated([6]float32{1, 0, 0, 1, -12, -24}, 10, 20, platform.ModCtrl, 1.5)
		_, _ = s.onContentUpdated([6]float32{1, 0, 0, 1, -24, -48}, 10, 20, platform.ModCtrl, 1.5)
		s.endPumpTick()

		s.beginPumpTick()
		_, _, _ = s.onStatusChanged(dmStatusInertia, dmStatusRunning, 10, 20, 0)
		_, _ = s.onContentUpdated([6]float32{1, 0, 0, 1, -28, -56}, 10, 20, 0, 1.5)
		_, _, _ = s.onStatusChanged(dmStatusRunning, dmStatusInertia, 10, 20, 0)
		_, _ = s.onContentUpdated([6]float32{1.2, 0, 0, 1.2, -30, -60}, 10, 20, 0, 1.5)
		_, _, _ = s.onStatusChanged(dmStatusReady, dmStatusRunning, 10, 20, 0)
		s.onInteraction(dmInteractionEnd)
		s.endPumpTick()
	})
	if allocs != 0 {
		t.Fatalf("AllocsPerRun = %v, want 0", allocs)
	}
}
