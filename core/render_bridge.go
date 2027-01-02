package core

import "github.com/linuxsong/ambi/internal/scene"

const (
	inlineSceneSlotCap     = 4
	maxExtraSceneSlots     = 16
	maxAbandonedSceneSlots = 8
	inlineSceneLeaseCap    = 8
)

type renderSceneSlot struct {
	scene     *scene.Scene
	pinCount  int32
	abandoned bool
}

type sceneLease struct {
	id      uint64
	slotIdx int
}

// renderBridge owns the UI-thread scene slot pool, active single-consumption
// pin leases, and the UI-private two-slot scrollbar snapshot.
//
// Concurrency contract: all fields are mutated exclusively on the UI thread.
// Cross-thread safety relies on exec.mu happens-before ensuring the render
// thread stops reading a pinned scene before the UI thread calls unpin.
type renderBridge struct {
	inlineSlots      [inlineSceneSlotCap]renderSceneSlot
	extraSlots       []*renderSceneSlot
	scrollbarSnap    [2]presentedScrollbarSnapshot
	inlineLeases     [inlineSceneLeaseCap]sceneLease
	extraLeases      []sceneLease
	nextLeaseID      uint64
	frontIdx         int
	workSlotPlusOne  int
	workEphemeral    *scene.Scene
	frontEphemeral   *scene.Scene
	inlineLeaseCount int
	abandonedCount   int
	scrollbarFront   uint8
	visualStale      bool
	hasPresented     bool
}

func newRenderBridge() renderBridge {
	rb := renderBridge{
		frontIdx:    -1,
		visualStale: true,
	}
	rb.inlineSlots[0].scene = &scene.Scene{}
	rb.inlineSlots[1].scene = &scene.Scene{}
	return rb
}

func (rb *renderBridge) slotAt(idx int) *renderSceneSlot {
	if idx < 0 {
		return nil
	}
	if idx < len(rb.inlineSlots) {
		return &rb.inlineSlots[idx]
	}
	extraIdx := idx - len(rb.inlineSlots)
	if extraIdx < len(rb.extraSlots) {
		return rb.extraSlots[extraIdx]
	}
	return nil
}

func (rb *renderBridge) isSlotReusable(idx int, slot *renderSceneSlot) bool {
	return idx != rb.frontIdx && slot != nil && !slot.abandoned && slot.pinCount == 0
}

func (rb *renderBridge) workBuffer() *scene.Scene {
	if rb.workEphemeral != nil {
		return rb.workEphemeral
	}
	if rb.workSlotPlusOne > 0 {
		idx := rb.workSlotPlusOne - 1
		if slot := rb.slotAt(idx); rb.isSlotReusable(idx, slot) {
			if slot.scene == nil {
				slot.scene = &scene.Scene{}
			}
			return slot.scene
		}
		rb.workSlotPlusOne = 0
	}
	for i := range rb.inlineSlots {
		slot := &rb.inlineSlots[i]
		if !rb.isSlotReusable(i, slot) {
			continue
		}
		if slot.scene == nil {
			slot.scene = &scene.Scene{}
		}
		rb.workSlotPlusOne = i + 1
		return slot.scene
	}
	for i, slot := range rb.extraSlots {
		idx := len(rb.inlineSlots) + i
		if !rb.isSlotReusable(idx, slot) {
			continue
		}
		if slot.scene == nil {
			slot.scene = &scene.Scene{}
		}
		rb.workSlotPlusOne = idx + 1
		return slot.scene
	}
	if len(rb.extraSlots) < maxExtraSceneSlots {
		slot := &renderSceneSlot{scene: &scene.Scene{}}
		idx := len(rb.inlineSlots) + len(rb.extraSlots)
		rb.extraSlots = append(rb.extraSlots, slot)
		rb.workSlotPlusOne = idx + 1
		return slot.scene
	}
	// Pool hard cap exhausted (4 inline + 16 extra): return a one-shot
	// non-pooled scene so paint callers never observe a nil work buffer.
	rb.workEphemeral = &scene.Scene{}
	rb.workSlotPlusOne = 0
	return rb.workEphemeral
}

func (rb *renderBridge) abortWork() {
	rb.workSlotPlusOne = 0
	rb.workEphemeral = nil
}

func (rb *renderBridge) presentedScene() *scene.Scene {
	if rb.frontEphemeral != nil {
		return rb.frontEphemeral
	}
	if rb.frontIdx < 0 {
		return nil
	}
	slot := rb.slotAt(rb.frontIdx)
	if slot == nil {
		return nil
	}
	return slot.scene
}

func (rb *renderBridge) workScrollbarSnap() *presentedScrollbarSnapshot {
	return &rb.scrollbarSnap[1-rb.scrollbarFront]
}

func (rb *renderBridge) presentedScrollbars() *presentedScrollbarSnapshot {
	return &rb.scrollbarSnap[rb.scrollbarFront]
}

func (rb *renderBridge) swap() {
	rb.scrollbarFront ^= 1
	rb.visualStale = false
	if rb.workEphemeral != nil {
		rb.frontEphemeral = rb.workEphemeral
		rb.workEphemeral = nil
		rb.frontIdx = -1
		rb.workSlotPlusOne = 0
		return
	}
	if rb.workSlotPlusOne > 0 {
		rb.frontIdx = rb.workSlotPlusOne - 1
		rb.workSlotPlusOne = 0
		rb.frontEphemeral = nil
		return
	}
	rb.frontEphemeral = nil
}

// pinPresented issues a single-consumption lease pinning the current front
// pooled scene so subsequent workBuffer calls cannot overwrite it. Ephemeral
// or unpresented fronts return (-1, 0) and require no unpin.
func (rb *renderBridge) pinPresented() (slotIdx int, leaseID uint64) {
	if rb.frontEphemeral != nil || rb.frontIdx < 0 {
		return -1, 0
	}
	slot := rb.slotAt(rb.frontIdx)
	if slot == nil || slot.scene == nil || slot.abandoned {
		return -1, 0
	}
	rb.nextLeaseID++
	if rb.nextLeaseID == 0 {
		rb.nextLeaseID = 1
	}
	lease := sceneLease{id: rb.nextLeaseID, slotIdx: rb.frontIdx}
	if rb.inlineLeaseCount < len(rb.inlineLeases) {
		rb.inlineLeases[rb.inlineLeaseCount] = lease
		rb.inlineLeaseCount++
	} else {
		rb.extraLeases = append(rb.extraLeases, lease)
	}
	slot.pinCount++
	return rb.frontIdx, lease.id
}

func (rb *renderBridge) removeLease(slotIdx int, leaseID uint64) bool {
	for i := range rb.inlineLeaseCount {
		l := rb.inlineLeases[i]
		if l.id == leaseID && l.slotIdx == slotIdx {
			last := rb.inlineLeaseCount - 1
			rb.inlineLeases[i] = rb.inlineLeases[last]
			rb.inlineLeases[last] = sceneLease{}
			rb.inlineLeaseCount = last
			return true
		}
	}
	for i, l := range rb.extraLeases {
		if l.id == leaseID && l.slotIdx == slotIdx {
			last := len(rb.extraLeases) - 1
			rb.extraLeases[i] = rb.extraLeases[last]
			rb.extraLeases[last] = sceneLease{}
			rb.extraLeases = rb.extraLeases[:last]
			return true
		}
	}
	return false
}

// unpin consumes the active lease (slotIdx, leaseID) and decrements the slot's
// pinCount. Unknown, already-consumed, or abandoned leases are idempotent no-ops.
func (rb *renderBridge) unpin(slotIdx int, leaseID uint64) {
	if slotIdx < 0 || leaseID == 0 {
		return
	}
	if !rb.removeLease(slotIdx, leaseID) {
		return
	}
	slot := rb.slotAt(slotIdx)
	if slot != nil && !slot.abandoned && slot.pinCount > 0 {
		slot.pinCount--
	}
}

func (rb *renderBridge) removeLeasesForSlot(slotIdx int) {
	writeIdx := 0
	for i := range rb.inlineLeaseCount {
		if rb.inlineLeases[i].slotIdx != slotIdx {
			rb.inlineLeases[writeIdx] = rb.inlineLeases[i]
			writeIdx++
		}
	}
	for i := writeIdx; i < rb.inlineLeaseCount; i++ {
		rb.inlineLeases[i] = sceneLease{}
	}
	rb.inlineLeaseCount = writeIdx

	extraWrite := 0
	for i := range rb.extraLeases {
		if rb.extraLeases[i].slotIdx != slotIdx {
			rb.extraLeases[extraWrite] = rb.extraLeases[i]
			extraWrite++
		}
	}
	for i := extraWrite; i < len(rb.extraLeases); i++ {
		rb.extraLeases[i] = sceneLease{}
	}
	rb.extraLeases = rb.extraLeases[:extraWrite]
}

// markSlotAbandoned permanently retires slotIdx from reuse after a render-thread
// timeout and purges all active leases belonging to that slot.
func (rb *renderBridge) markSlotAbandoned(slotIdx int) {
	slot := rb.slotAt(slotIdx)
	if slot == nil {
		return
	}
	rb.removeLeasesForSlot(slotIdx)
	if !slot.abandoned {
		slot.abandoned = true
		rb.abandonedCount++
	}
	if rb.workSlotPlusOne-1 == slotIdx {
		rb.workSlotPlusOne = 0
	}
}

func (rb *renderBridge) abandonedLimitReached() bool {
	return rb.abandonedCount >= maxAbandonedSceneSlots
}
