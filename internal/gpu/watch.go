package gpu

import (
	"sync/atomic"
	"time"
)

// CallStage identifies the active blocking driver call on the render thread.
type CallStage uint32

const (
	CallIdle CallStage = iota
	CallAcquire
	CallSubmit
	CallPresent
)

// String returns the canonical diagnostic name for the call stage.
func (s CallStage) String() string {
	switch s {
	case CallAcquire:
		return "acquire"
	case CallSubmit:
		return "submit"
	case CallPresent:
		return "present"
	default:
		return "idle"
	}
}

var watchEpoch = time.Now()

// RenderWatch tracks the active blocking GPU call stage and entry time using
// atomics so a process-wide watchdog can inspect stalled calls lock-free and
// with zero per-frame allocations.
type RenderWatch struct {
	stage     atomic.Uint32
	enteredNS atomic.Int64
	seq       atomic.Uint64
	nowFn     func() int64 // optional test clock in monotonic nanoseconds
}

func (w *RenderWatch) nowNS() int64 {
	if w.nowFn != nil {
		return w.nowFn()
	}
	return time.Since(watchEpoch).Nanoseconds()
}

// Enter marks the start of a driver call stage on the owning render thread.
func (w *RenderWatch) Enter(stage CallStage) {
	if w == nil || stage == CallIdle {
		return
	}
	w.seq.Add(1)
	w.enteredNS.Store(w.nowNS())
	w.stage.Store(uint32(stage))
}

// Leave marks completion of the active driver call stage on the owning render
// thread.
func (w *RenderWatch) Leave() {
	if w == nil {
		return
	}
	w.stage.Store(uint32(CallIdle))
}

// Snapshot returns a consistent view of the current stage, elapsed duration in
// that stage, and monotonic call sequence number.
func (w *RenderWatch) Snapshot() (stage CallStage, elapsed time.Duration, seq uint64) {
	if w == nil {
		return CallIdle, 0, 0
	}
	for range 4 {
		seq1 := w.seq.Load()
		st := CallStage(w.stage.Load())
		if st == CallIdle {
			return CallIdle, 0, seq1
		}
		ent := w.enteredNS.Load()
		seq2 := w.seq.Load()
		if seq1 == seq2 {
			d := time.Duration(w.nowNS() - ent)
			if d < 0 {
				d = 0
			}
			return st, d, seq1
		}
	}
	return CallIdle, 0, 0
}
