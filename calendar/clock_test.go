package calendar_test

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestWithClockMidnightRefreshAndCleanup(t *testing.T) {
	t.Parallel()

	current := time.Date(2026, time.December, 30, 23, 59, 50, 0, time.UTC)
	calls := 0
	fakeNow := func() time.Time {
		calls++
		return current
	}
	mounted := core.NewState(true)
	tick := core.NewState(0)

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			_ = tick.Get(cx)
			if !mounted.Get(cx) {
				return core.Text("unmounted")
			}
			return calendar.WithClock(fakeNow, core.Text("clocked"))
		}),
		dev.WithSize(200, 100),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	if calls != 1 {
		t.Fatalf("initial now calls = %d, want 1", calls)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental: %v", err)
	}

	// Just before midnight: timer must not fire yet.
	current = current.Add(9 * time.Second)
	h.Advance(9 * time.Second)
	if calls != 1 {
		t.Fatalf("now calls before midnight = %d, want 1", calls)
	}

	// Crossing midnight triggers exactly one refresh and arms the next day's timer.
	current = time.Date(2026, time.December, 31, 0, 0, 1, 0, time.UTC)
	h.Advance(2 * time.Second)
	if calls != 2 {
		t.Fatalf("now calls after first midnight = %d, want 2", calls)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("after midnight VerifyIncremental: %v", err)
	}

	// Advance across the second day boundary into 2027-01-01.
	current = time.Date(2027, time.January, 1, 0, 0, 2, 0, time.UTC)
	h.Advance(24 * time.Hour)
	if calls != 3 {
		t.Fatalf("now calls after second midnight = %d, want 3", calls)
	}

	// Unmounting stops the scheduled midnight timer cleanly.
	mounted.Set(false)
	h.Settle()
	current = current.Add(48 * time.Hour)
	h.Advance(48 * time.Hour)
	if calls != 3 {
		t.Fatalf("now calls after unmount = %d, want 3", calls)
	}
}

func TestWithClockWindowReactivationSwitchAndFrozenBackoff(t *testing.T) {
	t.Parallel()

	t.Run("window_reactivation_and_clock_replacement", func(t *testing.T) {
		t.Parallel()

		curA := time.Date(2026, time.December, 30, 23, 0, 0, 0, time.UTC)
		curB := time.Date(2027, time.January, 2, 12, 0, 0, 0, time.UTC)
		callsA, callsB := 0, 0
		useB := core.NewState(false)
		tick := core.NewState(0)

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				_ = tick.Get(cx)
				nowFn := func() time.Time {
					callsA++
					return curA
				}
				if useB.Get(cx) {
					nowFn = func() time.Time {
						callsB++
						return curB
					}
				}
				return calendar.WithClock(nowFn, core.Text("clocked"))
			}),
			dev.WithSize(200, 100),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		h.Settle()
		if callsA != 1 || callsB != 0 {
			t.Fatalf("initial calls = (%d, %d), want (1, 0)", callsA, callsB)
		}

		// Inactive window crosses midnight (system sleep), then reactivates -> resamples immediately.
		h.SetWindowActive(false)
		h.Settle()
		curA = time.Date(2026, time.December, 31, 8, 0, 0, 0, time.UTC)
		h.SetWindowActive(true)
		h.Settle()
		beforeSwitch := callsA
		if beforeSwitch < 2 {
			t.Fatalf("expected reactivation resample, callsA=%d", beforeSwitch)
		}

		// Replace clockA with clockB (different day/deadline) -> stops invoking clockA.
		useB.Set(true)
		h.Settle()
		if callsB == 0 {
			t.Fatal("expected clockB to be sampled after replacement")
		}
		callsAfterSwitchA := callsA
		curB = time.Date(2027, time.January, 3, 0, 0, 1, 0, time.UTC)
		h.Advance(13 * time.Hour)
		if callsA != callsAfterSwitchA || callsB < 2 {
			t.Fatalf("after clockB midnight: callsA=%d (was %d) callsB=%d", callsA, callsAfterSwitchA, callsB)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("frozen_clock_exponential_backoff_stays_bounded", func(t *testing.T) {
		t.Parallel()

		frozen := time.Date(2026, time.December, 30, 23, 59, 50, 0, time.UTC)
		calls := 0
		h := dev.NewHeadless(
			calendar.WithClock(func() time.Time {
				calls++
				return frozen
			}, core.Text("frozen")),
			dev.WithSize(200, 100),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.Settle()
		h.Advance(48 * time.Hour)
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("frozen clock hit errors: %v", errs)
		}
		if calls < 10 || calls > 100 {
			t.Fatalf("frozen clock 48h calls = %d, expected bounded exponential backoff (10..100)", calls)
		}
	})

	t.Run("same_day_reactivation_and_clock_switch_rearm", func(t *testing.T) {
		t.Parallel()

		curA := time.Date(2026, time.December, 30, 8, 0, 0, 0, time.UTC)
		curB := time.Date(2026, time.December, 30, 23, 59, 50, 0, time.UTC)
		callsA, callsB := 0, 0
		useB := core.NewState(false)

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				nowFn := func() time.Time {
					callsA++
					return curA
				}
				if useB.Get(cx) {
					nowFn = func() time.Time {
						callsB++
						return curB
					}
				}
				return calendar.WithClock(nowFn, core.Text("clocked"))
			}),
			dev.WithSize(200, 100),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		h.Settle()
		if callsA != 1 || callsB != 0 {
			t.Fatalf("initial calls = (%d, %d), want (1, 0)", callsA, callsB)
		}

		// Same-day sleep/wake: jump to 23:59:50 while inactive, reactivate, and advance 15s.
		h.SetWindowActive(false)
		h.Settle()
		curA = time.Date(2026, time.December, 30, 23, 59, 50, 0, time.UTC)
		h.SetWindowActive(true)
		h.Settle()
		beforeMidnight := callsA
		curA = time.Date(2026, time.December, 31, 0, 0, 5, 0, time.UTC)
		h.Advance(15 * time.Second)
		if callsA <= beforeMidnight {
			t.Fatalf("same-day reactivation did not rearm timer: callsA=%d (was %d)", callsA, beforeMidnight)
		}

		// Reset curA to 08:00 on 2026-12-30, switch to same-day clockB at 23:59:50, and advance 15s.
		curA = time.Date(2026, time.December, 30, 8, 0, 0, 0, time.UTC)
		useB.Set(true)
		h.Settle()
		beforeSwitchMidnight := callsB
		if beforeSwitchMidnight == 0 {
			t.Fatal("expected clockB sample on same-day switch")
		}
		curB = time.Date(2026, time.December, 31, 0, 0, 5, 0, time.UTC)
		h.Advance(15 * time.Second)
		if callsB <= beforeSwitchMidnight {
			t.Fatalf("same-day clockA->clockB switch did not rearm timer: callsB=%d (was %d)", callsB, beforeSwitchMidnight)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("frozen_clock_to_nil_clears_backoff", func(t *testing.T) {
		t.Parallel()

		frozen := time.Date(2026, time.December, 30, 23, 59, 50, 0, time.UTC)
		mode := core.NewState(0) // 0=frozen, 1=nil, 2=fresh custom
		frozenCalls, freshCalls := 0, 0
		freshNow := time.Date(2026, time.December, 30, 23, 59, 50, 0, time.UTC)

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				switch mode.Get(cx) {
				case 1:
					return calendar.WithClock(nil, core.Text("nil"))
				case 2:
					return calendar.WithClock(func() time.Time {
						freshCalls++
						return freshNow
					}, core.Text("fresh"))
				default:
					return calendar.WithClock(func() time.Time {
						frozenCalls++
						return frozen
					}, core.Text("frozen"))
				}
			}),
			dev.WithSize(200, 100),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		h.Settle()
		// Drive frozen clock deep into exponential backoff (several hours).
		h.Advance(4 * time.Hour)
		if frozenCalls < 8 {
			t.Fatalf("expected frozen backoff firings, got %d", frozenCalls)
		}
		// Switch customNow -> nil, which must reset backoff via armAt(!fromFire).
		mode.Set(1)
		h.Settle()
		// Switch back to a fresh frozen clock and verify backoff restarts from zero
		// (first fire at 10s, next retry at +max(10s, 1s) = 20s, not old multi-hour cap).
		mode.Set(2)
		h.Settle()
		baseFresh := freshCalls
		h.Advance(25 * time.Second)
		if freshCalls-baseFresh < 2 {
			t.Fatalf("expected backoff cleared after custom->nil->custom, delta=%d", freshCalls-baseFresh)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("nil_clock_unrelated_rebuild_and_nil_child", func(t *testing.T) {
		t.Parallel()

		tick := core.NewState(0)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				_ = tick.Get(cx)
				return core.Column(
					calendar.WithClock(nil, core.Text("default-clock")),
					calendar.WithClock(time.Now, nil),
				)
			}),
			dev.WithSize(200, 100),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		h.Settle()
		tick.Set(1)
		h.Settle()
		tick.Set(2)
		h.Settle()
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors: %v", errs)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("frozen_clock_to_nil_resets_backoff_before_advance", func(t *testing.T) {
		t.Parallel()

		var probe calendar.ClockProbe
		frozen := time.Date(2026, time.December, 30, 23, 59, 50, 0, time.UTC)
		useNil := core.NewState(false)

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				var nowFn func() time.Time
				if !useNil.Get(cx) {
					nowFn = func() time.Time { return frozen }
				}
				return probe.Mount(nowFn, core.Text("probed"))
			}),
			dev.WithSize(200, 100),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		h.Settle()
		if probe.InitCount() != 1 {
			t.Fatalf("initial initCount = %d, want 1", probe.InitCount())
		}
		h.Advance(4 * time.Hour)
		if probe.Backoff() <= 0 {
			t.Fatalf("expected positive backoff after 4h frozen clock, got %v", probe.Backoff())
		}
		useNil.Set(true)
		h.Settle()
		if probe.InitCount() != 1 {
			t.Fatalf("initCount after switching to nil = %d, want 1 (same component instance)", probe.InitCount())
		}
		if got := probe.Backoff(); got != 0 {
			t.Fatalf("backoff immediately after custom->nil Settle = %v, want 0", got)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}
