//go:build ambi_metrics

package core

import (
	"runtime"
	"testing"
	"time"
)

func TestFiletimeToTime(t *testing.T) {
	// Before or at Unix epoch returns zero time.
	if got := filetimeToTime(0, 0); !got.IsZero() {
		t.Fatalf("filetimeToTime(0, 0) = %v, want zero", got)
	}
	epochTicks := windowsEpochTicks
	epochLow := uint32(epochTicks)
	epochHigh := uint32(epochTicks >> 32)
	if got := filetimeToTime(epochLow, epochHigh); !got.IsZero() {
		t.Fatalf("filetimeToTime(epoch) = %v, want zero", got)
	}

	// 2026-01-01T00:00:00.123456700Z -> exact 100ns precision without int64 overflow.
	want := time.Date(2026, 1, 1, 0, 0, 0, 123456700, time.UTC)
	ticks := windowsEpochTicks + uint64(want.Unix())*windowsTicksPerSec + uint64(want.Nanosecond()/100)
	got := filetimeToTime(uint32(ticks), uint32(ticks>>32))
	if !got.Equal(want) {
		t.Fatalf("filetimeToTime(2026) = %v, want %v", got, want)
	}

	// Far-future year 2300 (beyond int64 nanosecond span from 1601) must not overflow.
	far := time.Date(2300, 6, 15, 12, 0, 0, 0, time.UTC)
	farTicks := windowsEpochTicks + uint64(far.Unix())*windowsTicksPerSec
	if gotFar := filetimeToTime(uint32(farTicks), uint32(farTicks>>32)); !gotFar.Equal(far) {
		t.Fatalf("filetimeToTime(2300) = %v, want %v", gotFar, far)
	}
}

func TestAnchorProcessStartAndProcessStartTime(t *testing.T) {
	now := time.Now()
	if got := anchorProcessStart(time.Time{}, now.Add(-time.Second), now); !got.IsZero() {
		t.Fatalf("zero created returned %v, want zero", got)
	}
	if got := anchorProcessStart(now.Add(time.Second), now, now); !got.IsZero() {
		t.Fatalf("future created returned %v, want zero", got)
	}
	created := now.Add(-2 * time.Second)
	anchored := anchorProcessStart(created, now.Add(-time.Second), now)
	if anchored.IsZero() || anchored.After(now) {
		t.Fatalf("anchored = %v, want non-zero <= %v", anchored, now)
	}
	// Fallback when initAnchor is zero or after sessionStart.
	anchoredNoInit := anchorProcessStart(created, time.Time{}, now)
	if anchoredNoInit.IsZero() || anchoredNoInit.After(now) {
		t.Fatalf("anchoredNoInit = %v, want non-zero <= %v", anchoredNoInit, now)
	}

	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		ps := processStartTime()
		if ps.IsZero() || ps.After(time.Now().Add(time.Second)) {
			t.Fatalf("processStartTime() = %v on %s, want valid past timestamp", ps, runtime.GOOS)
		}
	}
}
