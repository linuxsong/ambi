//go:build !ambi_metrics

package idleprobe

import (
	"errors"
	"testing"
)

func TestIdleProbeDisabledInDefaultBuild(t *testing.T) {
	if Available() {
		t.Fatal("Available() must be false in default build")
	}
	RegisterController(nil)
	SetActive(true)
	RecordPlatformFrameCallback()
	RecordFrameRequest()
	RecordTimerWakeup()
	RecordPostWakeup()
	RecordProduceFrame()
	RecordWSIPresent()
	RecordExternal(ExtEventPointer)
	RecordError(errors.New("ignored"))
	if got := SnapshotNow(); got != (Snapshot{}) {
		t.Fatalf("SnapshotNow() = %+v, want zero", got)
	}
	if _, err := QueryAppState(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("QueryAppState() err = %v, want ErrUnavailable", err)
	}
	if err := TriggerRedraw(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("TriggerRedraw() err = %v, want ErrUnavailable", err)
	}
	if got := LastError(); got != "" {
		t.Fatalf("LastError() = %q, want empty", got)
	}
	if NoteFirstPresent() || HasFirstPresent() {
		t.Fatal("first present must be false in default build")
	}
	called := false
	OnFirstPresent(func() { called = true })
	DispatchFirstPresent()
	ResetFirstPresentForTest()
	if called {
		t.Fatal("OnFirstPresent callback must not run in default build")
	}
}
