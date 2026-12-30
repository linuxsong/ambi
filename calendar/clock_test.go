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

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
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

func TestWithClockNilFallbacks(t *testing.T) {
	t.Parallel()

	h := dev.NewHeadless(
		core.Column(
			calendar.WithClock(nil, core.Text("default-clock")),
			calendar.WithClock(time.Now, nil),
		),
		dev.WithSize(200, 100),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	h.Settle()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}
