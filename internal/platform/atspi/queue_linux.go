//go:build linux && !android && (amd64 || arm64)

package atspi

import "sync"

type slotState uint8

const (
	slotPending slotState = iota
	slotReady
	slotClaimed
	slotSettled
)

type writeOutcome uint8

const (
	outcomeFalse writeOutcome = iota
	outcomeTrue
	outcomeSkipped
	outcomeFailed
)

type writeResult struct {
	status  writeOutcome
	errName string
	errMsg  string
}

type writeKind uint8

const (
	writeGrabFocus writeKind = iota
	writeDoAction
	writeSetValue
	writeSelectChild
	writeDeselectChild
	writeSelectAll
	writeClearSelection
	writeAddRowSelection
	writeRemoveRowSelection
	writeSetCaretOffset
	writeSetSelection
	writeAddSelection
	writeRemoveSelection
	writeSetTextContents
	writeInsertText
	writeDeleteText
)

type writeRequest struct {
	kind              writeKind
	pubEpoch          uint64
	winEpoch          uint64
	nodeID            uint64
	incarnation       uint64
	actionNodeID      string
	fp                actionFingerprint
	targetNodeID      uint64
	targetIncarnation uint64
	targetActionID    string
	targetFP          actionFingerprint
	actionName        string
	valueStr          string
	valueFloat        float64
	textStartByte     int
	textEndByte       int
	docText           string
	secure            bool
	docHash           [32]byte
	origByteLen       int
}

type writeSlot struct {
	seq      uint64
	state    slotState
	result   writeResult
	req      writeRequest
	resultCh chan writeResult
}

// epochWriteQueue enforces per-(connGen, winEpoch) wire-order execution of
// mutating AT-SPI calls (GrabFocus, DoAction, Value.CurrentValue). Lock order: pendingMu -> mu.
type epochWriteQueue struct {
	connGen        uint64
	winEpoch       uint64
	mu             sync.Mutex
	retired        bool
	nextReadSeq    uint64
	nextConsumeSeq uint64
	slots          map[uint64]*writeSlot
}

func newEpochWriteQueue(connGen, winEpoch uint64) *epochWriteQueue {
	return &epochWriteQueue{
		connGen:        connGen,
		winEpoch:       winEpoch,
		nextConsumeSeq: 1,
		slots:          make(map[uint64]*writeSlot),
	}
}

func (q *epochWriteQueue) reserve() (uint64, *writeSlot, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.retired {
		return 0, nil, false
	}
	q.nextReadSeq++
	seq := q.nextReadSeq
	slot := &writeSlot{
		seq:      seq,
		state:    slotPending,
		resultCh: make(chan writeResult, 1),
	}
	q.slots[seq] = slot
	return seq, slot, true
}

func (q *epochWriteQueue) submit(seq uint64, req writeRequest) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	slot, ok := q.slots[seq]
	if q.retired || !ok || slot.state != slotPending {
		return false
	}
	slot.req = req
	slot.state = slotReady
	return true
}

func (q *epochWriteQueue) settleLocked(slot *writeSlot, res writeResult) {
	if slot.state == slotSettled {
		return
	}
	slot.state = slotSettled
	slot.result = res
	select {
	case slot.resultCh <- res:
	default:
	}
}

func (q *epochWriteQueue) advanceConsumeLocked() {
	for {
		slot, ok := q.slots[q.nextConsumeSeq]
		if !ok || slot.state != slotSettled {
			return
		}
		delete(q.slots, q.nextConsumeSeq)
		q.nextConsumeSeq++
	}
}

func (q *epochWriteQueue) isRetired() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.retired
}

func (q *epochWriteQueue) headReadyLocked() bool {
	if q.retired {
		return false
	}
	head, ok := q.slots[q.nextConsumeSeq]
	return ok && head.state == slotReady
}

func (q *epochWriteQueue) cancel(seq uint64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	slot, ok := q.slots[seq]
	if !ok || (slot.state != slotPending && slot.state != slotReady) {
		return false
	}
	before := q.nextConsumeSeq
	q.settleLocked(slot, writeResult{status: outcomeSkipped})
	q.advanceConsumeLocked()
	return q.nextConsumeSeq != before && q.headReadyLocked()
}

// tryCancelOrInspect atomically cancels a slot that has not been claimed yet.
// It inspects slot state directly under q.mu (never relying on q.slots presence)
// so a concurrent settle(true) + prefix advance is never misreported as skipped.
// Once a slot is slotClaimed, it returns claimed=true so callers surface a
// transport timeout rather than falsely claiming zero side effects (D3614-5).
func (q *epochWriteQueue) tryCancelOrInspect(slot *writeSlot) (claimed, settled bool, res writeResult, headReady bool) {
	if slot == nil {
		return false, true, writeResult{status: outcomeSkipped}, false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	switch slot.state {
	case slotPending, slotReady:
		before := q.nextConsumeSeq
		q.settleLocked(slot, writeResult{status: outcomeSkipped})
		q.advanceConsumeLocked()
		return false, true, writeResult{status: outcomeSkipped}, q.nextConsumeSeq != before && q.headReadyLocked()
	case slotClaimed:
		return true, false, writeResult{status: outcomeFalse}, false
	case slotSettled:
		return false, true, slot.result, false
	default:
		return false, true, writeResult{status: outcomeSkipped}, false
	}
}

// drainReady claims the next contiguous ready slot in read order. Callers must
// call settle(slot.seq, ...) after running the UI action to advance the prefix.
func (q *epochWriteQueue) drainReady() *writeSlot {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.advanceConsumeLocked()
	slot, ok := q.slots[q.nextConsumeSeq]
	if !ok || slot.state != slotReady {
		return nil
	}
	slot.state = slotClaimed
	return slot
}

func (q *epochWriteQueue) settle(seq uint64, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	slot, exists := q.slots[seq]
	if !exists {
		return
	}
	outcome := outcomeFalse
	if ok {
		outcome = outcomeTrue
	}
	q.settleLocked(slot, writeResult{status: outcome})
	q.advanceConsumeLocked()
}

func (q *epochWriteQueue) settleErr(seq uint64, errName, errMsg string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	slot, exists := q.slots[seq]
	if !exists {
		return
	}
	q.settleLocked(slot, writeResult{status: outcomeFailed, errName: errName, errMsg: errMsg})
	q.advanceConsumeLocked()
}

// retire permanently closes the queue and skips slots that are already
// slotClaimed so in-flight UI commits keep honest D3614-5 timeout semantics.
func (q *epochWriteQueue) retire() {
	if q == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.retired = true
	for _, slot := range q.slots {
		if slot.state == slotClaimed {
			continue
		}
		q.settleLocked(slot, writeResult{status: outcomeSkipped})
	}
	q.advanceConsumeLocked()
}
