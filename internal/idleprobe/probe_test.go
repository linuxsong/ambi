//go:build ambi_metrics

package idleprobe

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

type stubController struct {
	state  AppState
	qErr   error
	rErr   error
	redraw int
}

func (s *stubController) QueryAppState() (AppState, error) { return s.state, s.qErr }
func (s *stubController) TriggerRedraw() error {
	s.redraw++
	return s.rErr
}

func TestProbeCountersSnapshotAndDiff(t *testing.T) {
	t.Cleanup(resetForTest)
	resetForTest()

	// Inactive calls must not record counters or errors.
	RecordPlatformFrameCallback()
	RecordFrameRequest()
	RecordTimerWakeup()
	RecordPostWakeup()
	RecordProduceFrame()
	RecordWSIPresent()
	RecordExternal(ExtEventPointer)
	RecordError(errors.New("ignored-inactive"))
	if got := SnapshotNow(); got.PlatformFrameCallbacks != 0 || got.FrameRequests != 0 ||
		got.TimerWakeups != 0 || got.PostWakeups != 0 || got.ProduceFrames != 0 ||
		got.WSIPresents != 0 || got.ExternalEvents != 0 || got.RuntimeErrors != 0 {
		t.Fatalf("inactive counters mutated: %+v", got)
	}
	if got := LastError(); got != "" {
		t.Fatalf("inactive LastError = %q, want empty", got)
	}

	SetActive(true)
	start := SnapshotNow()

	RecordPlatformFrameCallback()
	RecordFrameRequest()
	RecordTimerWakeup()
	RecordPostWakeup()
	RecordProduceFrame()
	RecordWSIPresent()
	RecordExternal(0) // zero mask no-op
	RecordExternal(ExtEventPointer)
	RecordExternal(ExtEventAccessibility)
	RecordExternal(ExtEventAccessibility)
	RecordExternal(ExternalEventMask(1 << 40)) // out-of-range mask ignored
	RecordExternal(ExtEventPointer | ExtEventKey | ExtEventAccessibility | ExternalEventMask(1<<60))
	RecordError(nil)
	RecordError(errors.New("boom"))

	end := SnapshotNow()
	d := Diff(start, end)
	if d.PlatformFrameCallbacks != 1 || d.FrameRequests != 1 || d.TimerWakeups != 1 ||
		d.PostWakeups != 1 || d.ProduceFrames != 1 || d.WSIPresents != 1 ||
		d.ExternalEvents != 6 || d.RuntimeErrors != 1 {
		t.Fatalf("unexpected delta: %+v", d)
	}
	wantExtMask := uint64(ExtEventPointer | ExtEventKey | ExtEventAccessibility)
	if d.ExternalEventMask != wantExtMask {
		t.Fatalf("ExternalEventMask = %#x, want %#x", d.ExternalEventMask, wantExtMask)
	}
	if d.ExternalEventNames != "pointer,key,accessibility" {
		t.Fatalf("ExternalEventNames = %q, want %q", d.ExternalEventNames, "pointer,key,accessibility")
	}
	if end.ExternalEventKinds[0]-start.ExternalEventKinds[0] != 2 ||
		end.ExternalEventKinds[1]-start.ExternalEventKinds[1] != 1 ||
		end.ExternalEventKinds[7]-start.ExternalEventKinds[7] != 3 {
		t.Fatalf("ExternalEventKinds counts = %v, want pointer=2 key=1 accessibility=3", end.ExternalEventKinds)
	}
	if d.NoActivity() {
		t.Fatal("expected NoActivity() == false when counters incremented")
	}
	if got := LastError(); got != "boom" {
		t.Fatalf("LastError = %q, want %q", got, "boom")
	}

	// Deactivating preserves LastError for final reporting; reactivating resets it.
	SetActive(false)
	if got := LastError(); got != "boom" {
		t.Fatalf("LastError cleared on SetActive(false): %q", got)
	}
	SetActive(true)
	if got := LastError(); got != "" {
		t.Fatalf("LastError not reset on SetActive(true): %q", got)
	}

	// Diff clamps decreasing counters and non-increasing timestamps to 0.
	clamped := Diff(
		Snapshot{
			TimestampNano:          200,
			PlatformFrameCallbacks: 5,
			FrameRequests:          4,
			TimerWakeups:           3,
			PostWakeups:            2,
			ProduceFrames:          1,
			WSIPresents:            1,
			AllocBytes:             64,
			Mallocs:                2,
			NumGC:                  1,
			ExternalEventKinds:     [ExternalEventKindCount]uint64{0: 3},
			RuntimeErrors:          2,
		},
		Snapshot{TimestampNano: 100},
	)
	if clamped.DurationMS != 0 || !clamped.NoActivity() || clamped.ExternalEvents != 0 || clamped.RuntimeErrors != 0 {
		t.Fatalf("clamped diff = %+v, want all zero", clamped)
	}
}

func TestSnapshotCountersEqualZeroAlloc(t *testing.T) {
	a := Snapshot{
		TimestampNano:          10,
		PlatformFrameCallbacks: 1,
		FrameRequests:          2,
		TimerWakeups:           3,
		PostWakeups:            4,
		ProduceFrames:          5,
		WSIPresents:            6,
		AllocBytes:             7,
		Mallocs:                8,
		NumGC:                  9,
		ExternalEvents:         10,
		ExternalEventKinds:     [ExternalEventKindCount]uint64{0: 4, 7: 6},
		RuntimeErrors:          11,
	}
	b := a
	b.TimestampNano = 999
	if !a.CountersEqual(b) {
		t.Fatal("expected CountersEqual to ignore TimestampNano")
	}
	b.ExternalEventKinds[7] = 5
	if a.CountersEqual(b) {
		t.Fatal("expected CountersEqual to detect ExternalEventKinds mismatch")
	}
	b = a
	b.NumGC++
	if a.CountersEqual(b) {
		t.Fatal("expected CountersEqual to detect NumGC mismatch")
	}

	allocs := testing.AllocsPerRun(100, func() {
		if !a.CountersEqual(a) {
			t.Fatal("unexpected mismatch")
		}
	})
	if allocs != 0 {
		t.Fatalf("CountersEqual allocated %.2f times/op, want 0", allocs)
	}
}

func TestFirstPresentAtMostOnceAndClear(t *testing.T) {
	t.Cleanup(resetForTest)
	resetForTest()

	if HasFirstPresent() {
		t.Fatal("HasFirstPresent should start false")
	}
	// Dispatch with no callback registered is a safe no-op.
	DispatchFirstPresent()

	// Registering then clearing with nil prevents execution.
	called := 0
	OnFirstPresent(func() { called++ })
	OnFirstPresent(nil)
	if !NoteFirstPresent() {
		t.Fatal("first NoteFirstPresent should return true")
	}
	if !HasFirstPresent() {
		t.Fatal("HasFirstPresent should be true after NoteFirstPresent")
	}
	if NoteFirstPresent() {
		t.Fatal("second NoteFirstPresent must return false")
	}
	DispatchFirstPresent()
	if called != 0 {
		t.Fatalf("cleared callback ran %d times", called)
	}

	// SetActive(true) must never clear firstPresentSeen.
	SetActive(true)
	if !HasFirstPresent() {
		t.Fatal("SetActive(true) must preserve firstPresentSeen")
	}

	// OnFirstPresent after first present fires synchronously once on caller goroutine.
	syncCalled := 0
	OnFirstPresent(func() { syncCalled++ })
	if syncCalled != 1 {
		t.Fatalf("late OnFirstPresent ran %d times, want 1", syncCalled)
	}

	// Reset and verify pre-present registration runs exactly once on DispatchFirstPresent.
	resetForTest()
	preCalled := 0
	OnFirstPresent(func() { preCalled++ })
	if preCalled != 0 {
		t.Fatal("callback ran before NoteFirstPresent")
	}
	if !NoteFirstPresent() {
		t.Fatal("NoteFirstPresent should return true after reset")
	}
	DispatchFirstPresent()
	DispatchFirstPresent()
	if preCalled != 1 {
		t.Fatalf("pre-present callback ran %d times, want 1", preCalled)
	}
}

func TestFirstPresentConcurrentRegistration(t *testing.T) {
	t.Cleanup(resetForTest)
	resetForTest()

	var runs atomic.Int32
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		OnFirstPresent(func() { runs.Add(1) })
	}()
	go func() {
		defer wg.Done()
		if NoteFirstPresent() {
			DispatchFirstPresent()
		}
	}()
	wg.Wait()
	DispatchFirstPresent()
	if got := runs.Load(); got != 1 {
		t.Fatalf("concurrent OnFirstPresent + NoteFirstPresent ran %d times, want 1", got)
	}
}

func TestControllerRegistrationAndDispatch(t *testing.T) {
	t.Cleanup(resetForTest)
	resetForTest()

	if Available() {
		t.Fatal("Available should be false without controller")
	}
	if _, err := QueryAppState(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("QueryAppState err = %v, want ErrUnavailable", err)
	}
	if err := TriggerRedraw(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("TriggerRedraw err = %v, want ErrUnavailable", err)
	}

	ctrl := &stubController{state: AppState{WindowCount: 1, Settled: true, VisibleUnoccluded: true}}
	RegisterController(ctrl)
	if !Available() {
		t.Fatal("Available should be true after RegisterController")
	}
	st, err := QueryAppState()
	if err != nil || !st.Settled || st.WindowCount != 1 {
		t.Fatalf("QueryAppState = (%+v, %v), want settled window", st, err)
	}
	if err := TriggerRedraw(); err != nil || ctrl.redraw != 1 {
		t.Fatalf("TriggerRedraw = %v (calls=%d), want nil (1)", err, ctrl.redraw)
	}
}
