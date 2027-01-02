package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestRenderBridgeInitialAndZeroValueSafety(t *testing.T) {
	t.Run("unpresented_initial_bridge", func(t *testing.T) {
		rb := newRenderBridge()
		if rb.frontIdx != -1 {
			t.Fatalf("newRenderBridge().frontIdx = %d, want -1", rb.frontIdx)
		}
		if sc := rb.presentedScene(); sc != nil {
			t.Fatalf("presentedScene before first swap = %p, want nil", sc)
		}
		if slotIdx, leaseID := rb.pinPresented(); slotIdx != -1 || leaseID != 0 {
			t.Fatalf("pinPresented before first swap = (%d, %d), want (-1, 0)", slotIdx, leaseID)
		}
		// First two frames ping-pong between slots 0 and 1.
		s0 := rb.workBuffer()
		if s0 != rb.inlineSlots[0].scene {
			t.Fatal("first workBuffer did not select inline slot 0")
		}
		rb.swap()
		if rb.presentedScene() != s0 || rb.frontIdx != 0 {
			t.Fatalf("after first swap: presented=%p frontIdx=%d, want %p / 0", rb.presentedScene(), rb.frontIdx, s0)
		}
		s1 := rb.workBuffer()
		if s1 != rb.inlineSlots[1].scene {
			t.Fatal("second workBuffer did not select inline slot 1")
		}
		rb.swap()
		if rb.presentedScene() != s1 || rb.frontIdx != 1 {
			t.Fatalf("after second swap: presented=%p frontIdx=%d, want %p / 1", rb.presentedScene(), rb.frontIdx, s1)
		}
		if next := rb.workBuffer(); next != s0 {
			t.Fatal("third workBuffer did not reuse inline slot 0")
		}
	})

	t.Run("zero_value_bridge", func(t *testing.T) {
		var rb renderBridge
		if sc := rb.presentedScene(); sc != nil {
			t.Fatalf("zero-value presentedScene = %p, want nil", sc)
		}
		if slotIdx, leaseID := rb.pinPresented(); slotIdx != -1 || leaseID != 0 {
			t.Fatalf("zero-value pinPresented = (%d, %d), want (-1, 0)", slotIdx, leaseID)
		}
		if snap := rb.presentedScrollbars(); snap != &rb.scrollbarSnap[0] {
			t.Fatal("zero-value presentedScrollbars did not return slot 0")
		}
		if workSnap := rb.workScrollbarSnap(); workSnap != &rb.scrollbarSnap[1] {
			t.Fatal("zero-value workScrollbarSnap did not return slot 1")
		}
		rb.swap()
		if snap := rb.presentedScrollbars(); snap != &rb.scrollbarSnap[1] {
			t.Fatal("zero-value swap did not flip scrollbar snapshot")
		}
		sc := rb.workBuffer()
		if sc == nil {
			t.Fatal("zero-value workBuffer returned nil")
		}
		rb.swap()
		if rb.presentedScene() != sc {
			t.Fatal("zero-value presentedScene mismatch after swap")
		}
	})
}

func TestRenderBridgeWorkBufferReuseAndAbort(t *testing.T) {
	rb := newRenderBridge()
	s0 := rb.workBuffer()
	if again := rb.workBuffer(); again != s0 {
		t.Fatal("repeated workBuffer call before swap must reuse the active work slot")
	}
	rb.swap()

	// Force a degenerate stale workSlotPlusOne pointing at frontIdx and verify
	// the workSlotPlusOne-1 != frontIdx guard prevents overwriting the front slot.
	rb.workSlotPlusOne = rb.frontIdx + 1
	s1 := rb.workBuffer()
	if s1 == s0 {
		t.Fatal("workBuffer reused frontIdx despite workSlotPlusOne guard")
	}

	// abortWork clears the pending work slot cleanly.
	rb.abortWork()
	if rb.workSlotPlusOne != 0 || rb.workEphemeral != nil {
		t.Fatalf("abortWork did not clear work state: workSlotPlusOne=%d ephemeral=%v", rb.workSlotPlusOne, rb.workEphemeral)
	}
}

func TestRenderBridgeSingleConsumptionLeasesAndOverflow(t *testing.T) {
	rb := newRenderBridge()
	s0 := rb.workBuffer()
	rb.swap()

	// Issue 10 concurrent leases on the same slot (8 inline + 2 extra).
	const totalLeases = inlineSceneLeaseCap + 2
	type pinned struct {
		slotIdx int
		leaseID uint64
	}
	leases := make([]pinned, 0, totalLeases)
	for range totalLeases {
		idx, id := rb.pinPresented()
		if idx != 0 || id == 0 {
			t.Fatalf("pinPresented = (%d, %d), want (0, non-zero)", idx, id)
		}
		leases = append(leases, pinned{slotIdx: idx, leaseID: id})
	}
	if rb.inlineLeaseCount != inlineSceneLeaseCap || len(rb.extraLeases) != 2 {
		t.Fatalf("lease storage = inline:%d extra:%d, want %d/2", rb.inlineLeaseCount, len(rb.extraLeases), inlineSceneLeaseCap)
	}
	if rb.inlineSlots[0].pinCount != totalLeases {
		t.Fatalf("slot 0 pinCount = %d, want %d", rb.inlineSlots[0].pinCount, totalLeases)
	}

	// Invalid / zero unpin calls are no-ops.
	rb.unpin(-1, leases[0].leaseID)
	rb.unpin(0, 0)
	rb.unpin(0, 999999)
	if rb.inlineSlots[0].pinCount != totalLeases {
		t.Fatalf("invalid unpin mutated pinCount to %d", rb.inlineSlots[0].pinCount)
	}

	// Unpin one inline lease and one extra lease, then replay both: pinCount must
	// only drop once per lease.
	rb.unpin(leases[0].slotIdx, leases[0].leaseID)
	rb.unpin(leases[0].slotIdx, leases[0].leaseID)
	rb.unpin(leases[totalLeases-1].slotIdx, leases[totalLeases-1].leaseID)
	rb.unpin(leases[totalLeases-1].slotIdx, leases[totalLeases-1].leaseID)
	if rb.inlineSlots[0].pinCount != totalLeases-2 {
		t.Fatalf("after releasing 2 leases + replay, pinCount = %d, want %d", rb.inlineSlots[0].pinCount, totalLeases-2)
	}

	// While slot 0 stays pinned, subsequent workBuffer calls must not touch s0.
	s1 := rb.workBuffer()
	if s1 == s0 {
		t.Fatal("workBuffer overwrote pinned slot 0")
	}

	// Release remaining leases and confirm slot 0 becomes reusable again.
	for _, l := range leases[1 : totalLeases-1] {
		rb.unpin(l.slotIdx, l.leaseID)
	}
	if rb.inlineSlots[0].pinCount != 0 || rb.inlineLeaseCount != 0 || len(rb.extraLeases) != 0 {
		t.Fatalf("leases not fully drained: pinCount=%d inline=%d extra=%d",
			rb.inlineSlots[0].pinCount, rb.inlineLeaseCount, len(rb.extraLeases))
	}
	rb.swap()
	if reused := rb.workBuffer(); reused != s0 {
		t.Fatal("unpinned slot 0 was not reused")
	}
}

func TestRenderBridgePoolExpansionEphemeralOverflowAndRecovery(t *testing.T) {
	rb := newRenderBridge()
	const poolTotal = inlineSceneSlotCap + maxExtraSceneSlots

	type leaseRef struct {
		slotIdx int
		leaseID uint64
		sc      *scene.Scene
	}
	pinned := make([]leaseRef, 0, poolTotal)

	// Fill all 4 inline slots + 16 extra slots and pin every single one.
	for i := range poolTotal {
		sc := rb.workBuffer()
		if sc == nil {
			t.Fatalf("workBuffer returned nil at slot %d", i)
		}
		rb.swap()
		idx, id := rb.pinPresented()
		if idx < 0 || id == 0 {
			t.Fatalf("pinPresented failed at slot %d: (%d, %d)", i, idx, id)
		}
		pinned = append(pinned, leaseRef{slotIdx: idx, leaseID: id, sc: sc})
	}
	if len(rb.extraSlots) != maxExtraSceneSlots {
		t.Fatalf("extraSlots len = %d, want %d", len(rb.extraSlots), maxExtraSceneSlots)
	}

	// 21st concurrent frame overflows into a one-shot ephemeral scene.
	ephem := rb.workBuffer()
	if ephem == nil {
		t.Fatal("ephemeral workBuffer returned nil")
	}
	if ephem != rb.workEphemeral {
		t.Fatal("21st concurrent workBuffer did not allocate workEphemeral")
	}
	if again := rb.workBuffer(); again != ephem {
		t.Fatal("repeated workBuffer must reuse active workEphemeral before swap")
	}
	rb.swap()
	if rb.presentedScene() != ephem || rb.frontIdx != -1 {
		t.Fatalf("ephemeral swap mismatch: presented=%p frontIdx=%d", rb.presentedScene(), rb.frontIdx)
	}
	if idx, id := rb.pinPresented(); idx != -1 || id != 0 {
		t.Fatalf("pinPresented on ephemeral front = (%d, %d), want (-1, 0)", idx, id)
	}

	// Unpin slot 0 and an extra slot (index 4), verify both inline and extra pool
	// recovery paths work cleanly.
	rb.unpin(pinned[inlineSceneSlotCap].slotIdx, pinned[inlineSceneSlotCap].leaseID)
	recoveredExtra := rb.workBuffer()
	if recoveredExtra != pinned[inlineSceneSlotCap].sc {
		t.Fatal("pool did not recover freed extra slot after ephemeral overflow")
	}
	rb.swap()
	if rb.frontEphemeral != nil || rb.frontIdx != pinned[inlineSceneSlotCap].slotIdx {
		t.Fatalf("recovery swap did not clear frontEphemeral: frontEphemeral=%v frontIdx=%d", rb.frontEphemeral, rb.frontIdx)
	}
	rb.unpin(pinned[0].slotIdx, pinned[0].leaseID)
	recovered := rb.workBuffer()
	if recovered != pinned[0].sc {
		t.Fatal("pool did not recover to freed pooled slot 0 after ephemeral overflow")
	}
	rb.swap()
	if rb.frontEphemeral != nil || rb.frontIdx != pinned[0].slotIdx {
		t.Fatalf("second recovery swap mismatch: frontEphemeral=%v frontIdx=%d", rb.frontEphemeral, rb.frontIdx)
	}
}

func TestRenderBridgeAbandonedSlotsAndLimit(t *testing.T) {
	rb := newRenderBridge()

	// Abandon out-of-range slot is a no-op.
	rb.markSlotAbandoned(-1)
	rb.markSlotAbandoned(99)
	if rb.abandonedCount != 0 {
		t.Fatalf("out-of-range abandon incremented abandonedCount to %d", rb.abandonedCount)
	}

	// Keep one live pinned slot while abandoning another slot whose leases span
	// both inlineLeases and extraLeases, verifying surviving slot leases remain intact.
	_ = rb.workBuffer()
	rb.swap()
	liveIdx, liveID := rb.pinPresented()

	_ = rb.workBuffer()
	rb.swap()
	victimIdx, victimID := rb.pinPresented()
	for range inlineSceneLeaseCap + 2 {
		_, _ = rb.pinPresented()
	}
	// Also put one lease for liveIdx into extraLeases by pinning liveIdx? Instead
	// abandon victimIdx directly while liveIdx holds an inline lease.
	rb.workSlotPlusOne = victimIdx + 1
	rb.markSlotAbandoned(victimIdx)
	rb.markSlotAbandoned(victimIdx)
	rb.unpin(victimIdx, victimID)
	if pIdx, pID := rb.pinPresented(); pIdx != -1 || pID != 0 {
		t.Fatalf("pinPresented on abandoned front = (%d, %d), want (-1, 0)", pIdx, pID)
	}
	if rb.inlineLeaseCount != 1 || len(rb.extraLeases) != 0 {
		t.Fatalf("surviving live slot lease corrupted: inline=%d extra=%d", rb.inlineLeaseCount, len(rb.extraLeases))
	}
	rb.unpin(liveIdx, liveID)
	if rb.inlineLeaseCount != 0 {
		t.Fatalf("live slot lease did not unpin cleanly: inline=%d", rb.inlineLeaseCount)
	}

	// Abandon remaining slots to reach maxAbandonedSceneSlots.
	for rb.abandonedCount < maxAbandonedSceneSlots {
		_ = rb.workBuffer()
		rb.swap()
		idx, _ := rb.pinPresented()
		rb.markSlotAbandoned(idx)
	}
	if !rb.abandonedLimitReached() || rb.abandonedCount != maxAbandonedSceneSlots {
		t.Fatalf("abandonedLimitReached=%v count=%d, want true/%d", rb.abandonedLimitReached(), rb.abandonedCount, maxAbandonedSceneSlots)
	}
	if rb.inlineLeaseCount != 0 || len(rb.extraLeases) != 0 {
		t.Fatalf("abandoned slots left stale leases behind: inline=%d extra=%d", rb.inlineLeaseCount, len(rb.extraLeases))
	}
}

func TestRenderBridgeSteadyPinUnpinZeroAllocs(t *testing.T) {
	rb := newRenderBridge()
	// Warm slots 0 and 1.
	_ = rb.workBuffer()
	rb.swap()
	_ = rb.workBuffer()
	rb.swap()

	allocs := testing.AllocsPerRun(200, func() {
		_ = rb.workBuffer()
		rb.swap()
		slotIdx, leaseID := rb.pinPresented()
		if slotIdx < 0 || leaseID == 0 {
			t.Fatalf("unexpected failed pin: (%d, %d)", slotIdx, leaseID)
		}
		rb.unpin(slotIdx, leaseID)
	})
	if allocs != 0 {
		t.Fatalf("steady renderBridge pin/unpin allocated %v allocs/op, want 0", allocs)
	}
}
