package uibridge

import (
	"math/bits"
	"testing"
)

func kindIndex(m ExternalEventMask) int { return bits.TrailingZeros64(uint64(m)) }

// Events seen while the app started (focus, visibility, resize) stay in the
// running per-kind counts; the window must report only the kinds that grew.
func TestDiffIdleProbeSnapshotsExternalKindsFromWindowOnly(t *testing.T) {
	var start IdleProbeSnapshot
	for _, k := range []ExternalEventMask{ExtEventFocus, ExtEventVisibility, ExtEventResizeMove} {
		start.ExternalEventKinds[kindIndex(k)] = 1
		start.ExternalEvents++
	}
	end := start
	end.ExternalEventKinds[kindIndex(ExtEventPointer)] += 2
	end.ExternalEventKinds[kindIndex(ExtEventFocus)] += 1
	end.ExternalEvents += 3

	d := DiffIdleProbeSnapshots(start, end)
	if want := ExtEventPointer | ExtEventFocus; ExternalEventMask(d.ExternalEventMask) != want ||
		d.ExternalEventNames != "pointer,focus" || d.ExternalEvents != 3 {
		t.Fatalf("delta mask %#x %q, %d events; want %#x \"pointer,focus\", 3 events",
			d.ExternalEventMask, d.ExternalEventNames, d.ExternalEvents, uint64(want))
	}
}
