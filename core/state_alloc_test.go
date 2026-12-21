//go:build !ambi_dev && !race

package core

import "testing"

func TestStateSetCmpDirectZeroAllocs(t *testing.T) {
	s := NewState(0)
	toggle := false
	allocs := testing.AllocsPerRun(100, func() {
		toggle = !toggle
		if toggle {
			s.Set(1)
		} else {
			s.Set(2)
		}
	})
	if allocs != 0 {
		t.Fatalf("cmpDirect State.Set allocated %v allocs/op, want 0", allocs)
	}
}

func TestEscapePathSegmentFastPathZeroAllocs(t *testing.T) {
	const seg = "plain-segment-without-special-chars"
	allocs := testing.AllocsPerRun(100, func() {
		_ = EscapePathSegment(seg)
	})
	if allocs != 0 {
		t.Fatalf("EscapePathSegment fast path allocated %v allocs/op, want 0", allocs)
	}
}
