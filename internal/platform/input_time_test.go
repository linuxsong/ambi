package platform

import (
	"testing"
	"time"
)

func TestEventTimeFromAge(t *testing.T) {
	now := time.Now()
	cases := []struct {
		age  time.Duration
		want time.Time
	}{
		{0, now},
		{5 * time.Millisecond, now.Add(-5 * time.Millisecond)},
		{maxInputAge, now.Add(-maxInputAge)},
		{maxInputAge + time.Millisecond, time.Time{}},
		{-time.Millisecond, now},
		{-inputClockSkew, now},
		{-inputClockSkew - time.Nanosecond, time.Time{}},
	}
	for _, c := range cases {
		if got := EventTimeFromAge(now, c.age); !got.Equal(c.want) || got.IsZero() != c.want.IsZero() {
			t.Errorf("EventTimeFromAge(now, %v) = %v, want %v", c.age, got, c.want)
		}
	}
}

func TestMillisEventTimeWrapsAndRejectsUnknown(t *testing.T) {
	now := time.Now()
	if got := MillisEventTime(now, 3, 0xffff_fffe); !got.Equal(now.Add(-5 * time.Millisecond)) {
		t.Fatalf("wrapped age: got %v, want now-5ms", now.Sub(got))
	}
	if got := MillisEventTime(now, 100, 101); !got.Equal(now) {
		t.Fatalf("1ms ahead: got %v, want clamped to now", now.Sub(got))
	}
	if got := MillisEventTime(now, 100, 103); !got.IsZero() {
		t.Fatalf("3ms ahead: got %v, want zero", got)
	}
	if got := MillisEventTime(now, 100, 0); !got.IsZero() {
		t.Fatalf("zero timestamp: got %v, want zero", got)
	}
	if got := MillisEventTime(now, 61_000+50, 50); !got.IsZero() {
		t.Fatalf("61s old: got %v, want zero", got)
	}
}
