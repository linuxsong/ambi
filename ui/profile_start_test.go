//go:build ambi_metrics && (darwin || linux || windows) && !ios && !android

package ui

import (
	"math"
	"testing"
	"time"
)

var testProcessInitialized = time.Now()

func TestProfileProcessStartTime(t *testing.T) {
	start := processStartTime()
	if start.IsZero() || !start.Before(time.Now()) {
		t.Fatalf("OS process start %v is missing or not before now", start)
	}
	if delay := testProcessInitialized.Sub(start); delay < -time.Millisecond || delay > 30*time.Second {
		t.Errorf("OS process start %v and test process initialization %v differ by %v", start, testProcessInitialized, delay)
	}
	if processInitTime.IsZero() || processInitTime.After(time.Now()) {
		t.Errorf("ui package init time %v is missing or after now", processInitTime)
	}
}

func TestProfileAnchorProcessStart(t *testing.T) {
	now := time.Now()
	initAnchor := now.Add(-150 * time.Millisecond)
	sessionStart := now

	t.Run("normal", func(t *testing.T) {
		created := initAnchor.Add(-25 * time.Millisecond).Round(0) // strip monotonic reading like darwin/windows
		ps := anchorProcessStart(created, initAnchor, sessionStart)
		if ps.IsZero() {
			t.Fatal("expected anchored process start time")
		}
		if got := sessionStart.Sub(ps); got < 174*time.Millisecond || got > 176*time.Millisecond {
			t.Fatalf("anchored delta = %v, want ~175ms", got)
		}
	})

	t.Run("between_init_and_session", func(t *testing.T) {
		created := initAnchor.Add(5 * time.Millisecond).Round(0)
		ps := anchorProcessStart(created, initAnchor, sessionStart)
		if ps.IsZero() || ps.After(sessionStart) {
			t.Fatalf("expected valid anchored start <= sessionStart, got %v", ps)
		}
	})

	t.Run("rollback_or_zero", func(t *testing.T) {
		if ps := anchorProcessStart(time.Time{}, initAnchor, sessionStart); !ps.IsZero() {
			t.Fatalf("zero created should stay zero, got %v", ps)
		}
		future := sessionStart.Add(10 * time.Millisecond).Round(0)
		if ps := anchorProcessStart(future, initAnchor, sessionStart); !ps.IsZero() {
			t.Fatalf("created after session start should be rejected, got %v", ps)
		}
	})
}

func TestProfileWindowsFiletimeToTime(t *testing.T) {
	splitTicks := func(ticks uint64) (low, high uint32) {
		return uint32(ticks), uint32(ticks >> 32)
	}

	if got := filetimeToTime(0, 0); !got.IsZero() {
		t.Fatalf("zero FILETIME = %v, want zero time", got)
	}
	for _, tc := range []struct {
		name  string
		ticks uint64
	}{
		{name: "before_unix_epoch", ticks: windowsEpochTicks - 1},
		{name: "at_unix_epoch", ticks: windowsEpochTicks},
	} {
		low, high := splitTicks(tc.ticks)
		if got := filetimeToTime(low, high); !got.IsZero() {
			t.Fatalf("%s: filetimeToTime(%#x, %#x) = %v, want zero time", tc.name, low, high, got)
		}
	}

	epochPlusOneLow, epochPlusOneHigh := splitTicks(windowsEpochTicks + 1)
	epochPlusOne := filetimeToTime(epochPlusOneLow, epochPlusOneHigh)
	wantEpochPlusOne := time.Unix(0, 100)
	if epochPlusOne.IsZero() || !epochPlusOne.Equal(wantEpochPlusOne) {
		t.Fatalf("epoch+1 = %v, want %v", epochPlusOne, wantEpochPlusOne)
	}

	want2026 := time.Date(2026, 12, 3, 10, 0, 0, 123456700, time.UTC)
	ticks2026 := windowsEpochTicks + uint64(want2026.Unix())*windowsTicksPerSec + uint64(want2026.Nanosecond()/100)
	low2026, high2026 := splitTicks(ticks2026)
	got2026 := filetimeToTime(low2026, high2026)
	if !got2026.Equal(want2026) {
		t.Fatalf("2026 timestamp = %v, want %v", got2026, want2026)
	}
	initAnchor := want2026.Add(10 * time.Millisecond)
	sessionStart := want2026.Add(50 * time.Millisecond)
	if anchored := anchorProcessStart(got2026, initAnchor, sessionStart); anchored.IsZero() || !anchored.Equal(want2026) {
		t.Fatalf("anchored 2026 timestamp = %v, want %v", anchored, want2026)
	}

	highBit := filetimeToTime(0, 0x80000000)
	maxTime := filetimeToTime(math.MaxUint32, math.MaxUint32)
	if highBit.IsZero() || maxTime.IsZero() {
		t.Fatalf("expected non-zero future times for large FILETIME, got highBit=%v max=%v", highBit, maxTime)
	}
	if !got2026.After(epochPlusOne) || !highBit.After(got2026) || !maxTime.After(highBit) {
		t.Fatalf("FILETIME conversion not strictly monotonic: epoch+1=%v 2026=%v highBit=%v max=%v",
			epochPlusOne, got2026, highBit, maxTime)
	}
	if ps := anchorProcessStart(highBit, initAnchor, sessionStart); !ps.IsZero() {
		t.Fatalf("high-bit FILETIME wrapped or penetrated anchorProcessStart: %v", ps)
	}
	if ps := anchorProcessStart(maxTime, initAnchor, sessionStart); !ps.IsZero() {
		t.Fatalf("max FILETIME wrapped or penetrated anchorProcessStart: %v", ps)
	}
}
