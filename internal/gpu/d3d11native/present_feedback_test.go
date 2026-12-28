package d3d11native

import (
	"testing"
)

func TestPresentTrackerSettleAndWrap(t *testing.T) {
	var tr presentTracker
	var out [presentTrackerCap]RawPresentFeedback

	// Empty tracker produces nothing and ignores submitID == 0.
	if n := tr.settleOK(1, 1000, 1100, &out); n != 0 {
		t.Fatalf("empty settleOK = %d, want 0", n)
	}
	if _, evicted := tr.enqueue(0, 1, 1, 100); evicted || tr.count != 0 {
		t.Fatalf("submitID=0 enqueue mutated tracker: count=%d evicted=%v", tr.count, evicted)
	}

	// Exact match with valid timestamps settles once and suppresses duplicate statCount.
	if _, evicted := tr.enqueue(101, 10, 1, 1000); evicted {
		t.Fatal("unexpected eviction on enqueue 101")
	}
	if n := tr.settleOK(9, 900, 1000, &out); n != 0 || tr.count != 1 {
		t.Fatalf("future entry prematurely settled: n=%d count=%d", n, tr.count)
	}
	if n := tr.settleOK(10, 1050, 1100, &out); n != 1 {
		t.Fatalf("exact settleOK = %d, want 1", n)
	}
	want1 := RawPresentFeedback{SubmitID: 101, PresentCount: 10, SyncQPC: 1050, QPCNow: 1100, Disjoint: false}
	if out[0] != want1 {
		t.Fatalf("settled[0] = %+v, want %+v", out[0], want1)
	}
	// Duplicate statCount must remain a no-op even when another entry is queued.
	tr.enqueue(102, 10, 1, 1010)
	if n := tr.settleOK(10, 1050, 1200, &out); n != 0 || tr.count != 1 {
		t.Fatalf("duplicate statCount emitted %d samples (count=%d), want 0/1", n, tr.count)
	}
	tr.reset()

	// Skipped intermediate frame + 32-bit PresentCount wraparound (0xFFFFFFFF -> 0).
	tr.enqueue(201, 0xFFFFFFFE, 1, 2000)
	tr.enqueue(202, 0xFFFFFFFF, 1, 2010)
	tr.enqueue(203, 0, 1, 2020)
	if n := tr.settleOK(0, 3000, 3100, &out); n != 3 {
		t.Fatalf("wrap settleOK = %d, want 3", n)
	}
	if !out[0].Disjoint || out[0].SyncQPC != 0 || out[0].SubmitID != 201 {
		t.Fatalf("skipped frame 201 = %+v, want Disjoint with zero SyncQPC", out[0])
	}
	if !out[1].Disjoint || out[1].SyncQPC != 0 || out[1].SubmitID != 202 {
		t.Fatalf("skipped wrap frame 202 = %+v, want Disjoint with zero SyncQPC", out[1])
	}
	if out[2].Disjoint || out[2].SyncQPC != 3000 || out[2].QPCNow != 3100 || out[2].SubmitID != 203 {
		t.Fatalf("wrapped exact frame 203 = %+v, want valid SyncQPC=3000", out[2])
	}
}

func TestPresentTrackerZeroTimestampsEvictionAndDrain(t *testing.T) {
	var tr presentTracker
	var out [presentTrackerCap]RawPresentFeedback

	// Non-positive SyncQPC or QPCNow must never fabricate a valid timestamp.
	tr.enqueue(1, 5, 1, 100)
	if n := tr.settleOK(5, 0, 120, &out); n != 1 || !out[0].Disjoint || out[0].SyncQPC != 0 {
		t.Fatalf("zero SyncQPC = n:%d %+v, want Disjoint/zero", n, out[0])
	}
	tr.enqueue(2, 6, 1, 100)
	if n := tr.settleOK(6, 110, 0, &out); n != 1 || !out[0].Disjoint || out[0].SyncQPC != 0 {
		t.Fatalf("zero QPCNow = n:%d %+v, want Disjoint/zero", n, out[0])
	}

	// Overflow past presentTrackerCap (8) evicts the oldest entry as Disjoint.
	tr.reset()
	for i := range presentTrackerCap {
		if _, evicted := tr.enqueue(uint64(10+i), uint32(100+i), 1, 500); evicted {
			t.Fatalf("unexpected eviction at fill index %d", i)
		}
	}
	ev, evicted := tr.enqueue(99, 108, 1, 600)
	if !evicted || ev.SubmitID != 10 || ev.PresentCount != 100 || !ev.Disjoint || ev.SyncQPC != 0 || ev.QPCNow != 600 {
		t.Fatalf("cap+1 eviction = (%+v, %v), want oldest SubmitID=10 Disjoint", ev, evicted)
	}
	if tr.count != presentTrackerCap {
		t.Fatalf("count after eviction = %d, want %d", tr.count, presentTrackerCap)
	}

	// drainDisjoint pops all entries and clears duplicate suppression.
	n := tr.drainDisjoint(700, &out)
	if n != presentTrackerCap || tr.count != 0 || tr.hasSettled {
		t.Fatalf("drainDisjoint = n:%d count:%d hasSettled:%v", n, tr.count, tr.hasSettled)
	}
	if out[0].SubmitID != 11 || !out[0].Disjoint || out[0].SyncQPC != 0 || out[0].QPCNow != 700 {
		t.Fatalf("drainDisjoint[0] = %+v, want SubmitID=11 Disjoint", out[0])
	}
	if out[n-1].SubmitID != 99 {
		t.Fatalf("drainDisjoint[last] = %+v, want SubmitID=99", out[n-1])
	}

	// Constant PresentCount=0 (WARP stalled stats) evicts honestly without leaking.
	tr.reset()
	tr.enqueue(1, 0, 1, 800)
	if n := tr.settleOK(0, 0, 810, &out); n != 0 && !out[0].Disjoint {
		t.Fatalf("WARP zero stats produced valid sample: %+v", out[0])
	}
	for i := range presentTrackerCap {
		tr.enqueue(uint64(50+i), 0, 1, 820)
	}
	ev, evicted = tr.enqueue(90, 0, 1, 830)
	if !evicted || !ev.Disjoint || ev.SyncQPC != 0 {
		t.Fatalf("WARP stalled queue overflow = (%+v, %v), want Disjoint eviction", ev, evicted)
	}
}
