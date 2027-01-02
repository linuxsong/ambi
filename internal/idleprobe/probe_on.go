//go:build ambi_metrics

package idleprobe

import (
	"math/bits"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

type probeState struct {
	active atomic.Bool

	platformFrameCallbacks atomic.Uint64
	frameRequests          atomic.Uint64
	timerWakeups           atomic.Uint64
	postWakeups            atomic.Uint64
	produceFrames          atomic.Uint64
	wsiPresents            atomic.Uint64
	externalEvents         [ExternalEventKindCount]atomic.Uint64
	runtimeErrors          atomic.Uint64

	firstPresentSeen   atomic.Bool
	firstPresentMu     sync.Mutex
	firstPresentNotify func()

	errMu     sync.Mutex
	lastError string

	memMu    sync.Mutex
	memStats runtime.MemStats
}

var state probeState

// SetActive activates (after zeroing measurement counters and lastError) or
// deactivates idle probe counting. firstPresentSeen is never cleared here.
func SetActive(active bool) {
	if active {
		resetCounters()
	}
	state.active.Store(active)
}

func resetCounters() {
	state.platformFrameCallbacks.Store(0)
	state.frameRequests.Store(0)
	state.timerWakeups.Store(0)
	state.postWakeups.Store(0)
	state.produceFrames.Store(0)
	state.wsiPresents.Store(0)
	for i := range state.externalEvents {
		state.externalEvents[i].Store(0)
	}
	state.runtimeErrors.Store(0)
	state.errMu.Lock()
	state.lastError = ""
	state.errMu.Unlock()
}

// SnapshotNow reads all idle probe counters and runtime.MemStats without
// allocating. ReadMemStats flushes every per-P mcache including the tiny
// allocator so allocation deltas are exact.
func SnapshotNow() Snapshot {
	state.memMu.Lock()
	runtime.ReadMemStats(&state.memStats)
	allocBytes := state.memStats.TotalAlloc
	mallocs := state.memStats.Mallocs
	numGC := uint64(state.memStats.NumGC)
	state.memMu.Unlock()

	s := Snapshot{
		TimestampNano:          time.Now().UnixNano(),
		PlatformFrameCallbacks: state.platformFrameCallbacks.Load(),
		FrameRequests:          state.frameRequests.Load(),
		TimerWakeups:           state.timerWakeups.Load(),
		PostWakeups:            state.postWakeups.Load(),
		ProduceFrames:          state.produceFrames.Load(),
		WSIPresents:            state.wsiPresents.Load(),
		AllocBytes:             allocBytes,
		Mallocs:                mallocs,
		NumGC:                  numGC,
		RuntimeErrors:          state.runtimeErrors.Load(),
	}
	for i := range state.externalEvents {
		n := state.externalEvents[i].Load()
		s.ExternalEventKinds[i] = n
		s.ExternalEvents += n
	}
	return s
}

func recordCounter(c *atomic.Uint64) {
	if state.active.Load() {
		c.Add(1)
	}
}

func RecordPlatformFrameCallback() { recordCounter(&state.platformFrameCallbacks) }
func RecordFrameRequest()          { recordCounter(&state.frameRequests) }
func RecordTimerWakeup()           { recordCounter(&state.timerWakeups) }
func RecordPostWakeup()            { recordCounter(&state.postWakeups) }
func RecordProduceFrame()          { recordCounter(&state.produceFrames) }
func RecordWSIPresent()            { recordCounter(&state.wsiPresents) }

// RecordExternal counts OS/platform-delivered external events for every set bit in mask.
func RecordExternal(mask ExternalEventMask) {
	if !state.active.Load() || mask == 0 {
		return
	}
	for m := uint64(mask); m != 0; m &= m - 1 {
		if i := bits.TrailingZeros64(m); i < len(state.externalEvents) {
			state.externalEvents[i].Add(1)
		}
	}
}

// RecordError records a runtime error while the probe is active. Error text is
// formatted outside errMu to keep errMu a strict leaf lock.
func RecordError(err error) {
	if !state.active.Load() || err == nil {
		return
	}
	msg := err.Error()
	state.runtimeErrors.Add(1)
	state.errMu.Lock()
	state.lastError = msg
	state.errMu.Unlock()
}

// LastError returns the most recent error text recorded during the active session.
func LastError() string {
	state.errMu.Lock()
	defer state.errMu.Unlock()
	return state.lastError
}

// NoteFirstPresent marks the first hardware/WSI presentation on a lock-free
// atomic fast path regardless of active state, returning true only on the
// transition from false to true.
func NoteFirstPresent() bool {
	return state.firstPresentSeen.CompareAndSwap(false, true)
}

// HasFirstPresent reports whether at least one presentation has been noted.
func HasFirstPresent() bool {
	return state.firstPresentSeen.Load()
}

// OnFirstPresent registers fn to run at most once while the app is alive when
// the first presentation occurs. Passing nil clears any pending callback. If
// first presentation has already occurred, fn runs synchronously once on the
// caller's goroutine outside firstPresentMu.
func OnFirstPresent(fn func()) {
	if fn == nil {
		state.firstPresentMu.Lock()
		state.firstPresentNotify = nil
		state.firstPresentMu.Unlock()
		return
	}
	state.firstPresentMu.Lock()
	already := state.firstPresentSeen.Load()
	if !already {
		state.firstPresentNotify = fn
	}
	state.firstPresentMu.Unlock()
	if already {
		fn()
	}
}

// DispatchFirstPresent consumes and runs the registered first-present callback
// at most once, typically posted to the UI thread by core after NoteFirstPresent.
func DispatchFirstPresent() {
	state.firstPresentMu.Lock()
	fn := state.firstPresentNotify
	state.firstPresentNotify = nil
	state.firstPresentMu.Unlock()
	if fn != nil {
		fn()
	}
}

// ResetFirstPresentForTest clears the process-wide first-presentation latch
// and any pending OnFirstPresent callback for test isolation without altering
// the registered controller.
func ResetFirstPresentForTest() {
	state.firstPresentMu.Lock()
	state.firstPresentSeen.Store(false)
	state.firstPresentNotify = nil
	state.firstPresentMu.Unlock()
}

func resetForTest() {
	state.active.Store(false)
	resetCounters()
	ResetFirstPresentForTest()
	RegisterController(nil)
}
