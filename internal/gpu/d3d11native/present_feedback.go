package d3d11native

const presentTrackerCap = 8

// RawPresentFeedback carries one DXGI presentation timing sample paired with
// the originating UI submission ID and a same-domain QPC reading captured at
// poll time. Disjoint reports that no trustworthy hardware presentation
// timestamp exists (for example after a DXGI disjoint error, queue eviction,
// or skipped frame); callers must never substitute submit or poll time for
// SyncQPC.
type RawPresentFeedback struct {
	SubmitID     uint64
	PresentCount uint32
	SyncQPC      int64
	QPCNow       int64
	Disjoint     bool
}

type pendingPresentEntry struct {
	submitID     uint64
	presentCount uint32
}

// presentTracker correlates presented DXGI PresentCount values with pending UI
// submission IDs in a fixed-capacity ring independent of inFlightRing.
type presentTracker struct {
	entries     [presentTrackerCap]pendingPresentEntry
	head        int
	count       int
	hasSettled  bool
	lastSettled uint32
}

func (t *presentTracker) reset() {
	clear(t.entries[:])
	t.head = 0
	t.count = 0
	t.hasSettled = false
	t.lastSettled = 0
}

func (t *presentTracker) pop() pendingPresentEntry {
	e := t.entries[t.head]
	t.entries[t.head] = pendingPresentEntry{}
	t.head = (t.head + 1) % presentTrackerCap
	t.count--
	return e
}

func (t *presentTracker) enqueue(submitID uint64, presentCount uint32, qpcNow int64) (evicted RawPresentFeedback, hasEvicted bool) {
	if submitID == 0 {
		return RawPresentFeedback{}, false
	}
	if t.count == presentTrackerCap {
		old := t.pop()
		evicted = RawPresentFeedback{
			SubmitID:     old.submitID,
			PresentCount: old.presentCount,
			QPCNow:       qpcNow,
			Disjoint:     true,
		}
		hasEvicted = true
	}
	idx := (t.head + t.count) % presentTrackerCap
	t.entries[idx] = pendingPresentEntry{
		submitID:     submitID,
		presentCount: presentCount,
	}
	t.count++
	return evicted, hasEvicted
}

// settleOK matches pending entries against a successful GetFrameStatistics
// sample using wrap-safe 32-bit PresentCount arithmetic. Skipped frames emit
// Disjoint feedback instead of borrowing a newer frame's SyncQPC timestamp.
// A single GetFrameStatistics sample maps to at most one frame, so matching
// diff == 0 breaks immediately. Only a valid matched sample advances
// lastSettled so repeated invalid samples at the same PresentCount still drain
// pending entries as Disjoint instead of pinning them in the ring.
func (t *presentTracker) settleOK(statCount, syncRefreshCount uint32, syncQPC, qpcNow int64, out []RawPresentFeedback) int {
	if t.count == 0 {
		return 0
	}
	if t.hasSettled && statCount == t.lastSettled {
		return 0
	}
	n := 0
	for t.count > 0 && n < len(out) {
		e := t.entries[t.head]
		diff := int32(statCount - e.presentCount)
		if diff < 0 {
			break
		}
		t.pop()
		if diff > 0 {
			out[n] = RawPresentFeedback{
				SubmitID:     e.submitID,
				PresentCount: e.presentCount,
				QPCNow:       qpcNow,
				Disjoint:     true,
			}
			n++
			continue
		}
		valid := syncRefreshCount > 0 && syncQPC > 0 && qpcNow > 0
		sample := RawPresentFeedback{
			SubmitID:     e.submitID,
			PresentCount: e.presentCount,
			QPCNow:       qpcNow,
			Disjoint:     !valid,
		}
		if valid {
			sample.SyncQPC = syncQPC
			t.hasSettled = true
			t.lastSettled = statCount
		}
		out[n] = sample
		n++
		break
	}
	return n
}

// drainDisjoint pops every pending entry as Disjoint feedback and clears the
// duplicate-suppression cursor so subsequent valid frames settle cleanly.
func (t *presentTracker) drainDisjoint(qpcNow int64, out []RawPresentFeedback) int {
	n := 0
	for t.count > 0 && n < len(out) {
		e := t.pop()
		out[n] = RawPresentFeedback{
			SubmitID:     e.submitID,
			PresentCount: e.presentCount,
			QPCNow:       qpcNow,
			Disjoint:     true,
		}
		n++
	}
	t.hasSettled = false
	t.lastSettled = 0
	return n
}
