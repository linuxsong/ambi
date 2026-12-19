package main

import (
	"bytes"
	"errors"
	"fmt"
	"math/bits"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

// windowEnd returns an end snapshot 10 s after a zero start snapshot, with
// edit applied.
func windowEnd(edit func(*uibridge.IdleProbeSnapshot)) uibridge.IdleProbeSnapshot {
	s := uibridge.IdleProbeSnapshot{TimestampNano: int64(10 * time.Second)}
	if edit != nil {
		edit(&s)
	}
	return s
}

func externalEvents(s *uibridge.IdleProbeSnapshot) {
	s.ExternalEvents = 2
	s.ExternalEventKinds[bits.TrailingZeros64(uint64(uibridge.ExtEventPointer))] = 1
	s.ExternalEventKinds[bits.TrailingZeros64(uint64(uibridge.ExtEventFocus))] = 1
}

func TestEvaluateClassifiesWindow(t *testing.T) {
	visible := uibridge.IdleProbeAppState{WindowCount: 1, VisibleUnoccluded: true, ExecutorMode: "inline"}
	occluded := uibridge.IdleProbeAppState{WindowCount: 1, AnyOccluded: true, ExecutorMode: "inline"}
	hidden := uibridge.IdleProbeAppState{WindowCount: 1, AnyHidden: true, ExecutorMode: "inline"}
	for _, tc := range []struct {
		name       string
		executor   string
		edit       func(*uibridge.IdleProbeSnapshot)
		final      uibridge.IdleProbeAppState
		wantCode   int
		wantReason string
	}{
		{"quiet", "inline", nil, visible, exitPass, "ok"},
		{"external events without activity", "inline", externalEvents, visible, exitPass, "ok"},
		{"frame", "inline", func(s *uibridge.IdleProbeSnapshot) { s.ProduceFrames = 1 }, visible, exitFail, "idle_activity_detected"},
		{"tiny allocation without new bytes", "inline", func(s *uibridge.IdleProbeSnapshot) { s.Mallocs = 1 }, visible, exitFail, "idle_activity_detected"},
		{"gc", "inline", func(s *uibridge.IdleProbeSnapshot) { s.GCCycles = 1 }, visible, exitFail, "idle_activity_detected"},
		{"activity with external events", "inline", func(s *uibridge.IdleProbeSnapshot) {
			externalEvents(s)
			s.PostWakeups = 1
		}, visible, exitAttention, "external_interference"},
		{"runtime error wins", "inline", func(s *uibridge.IdleProbeSnapshot) {
			externalEvents(s)
			s.RuntimeErrors = 1
		}, occluded, exitFail, "runtime_error"},
		{"occluded", "inline", nil, occluded, exitAttention, "external_interference"},
		{"hidden without external events", "inline", nil, hidden, exitFail, "unexpected_window_state"},
		{"hidden after external events", "inline", externalEvents, hidden, exitAttention, "external_interference"},
		{"threaded fell back to inline", "threaded", nil, visible, exitAttention, "env_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config{executor: tc.executor, fault: "none", duration: 10 * time.Second}
			rep := evaluate(cfg, uibridge.IdleProbeSnapshot{}, windowEnd(tc.edit), tc.final, cpuReport{}, osMetricsReport{})
			if rep.ExitCode != tc.wantCode || rep.Reason != tc.wantReason || rep.Status != statusFor(tc.wantCode) {
				t.Fatalf("got exit=%d status=%s reason=%s (%s), want exit=%d reason=%s",
					rep.ExitCode, rep.Status, rep.Reason, rep.Detail, tc.wantCode, tc.wantReason)
			}
		})
	}
}

func TestComputeCPUReportWarnsAboveScaledThreshold(t *testing.T) {
	cfg := config{cpuWarnPer10s: 50 * time.Millisecond}
	tenSeconds := int64(10 * time.Second)
	if rep := computeCPUReport(cfg, tenSeconds, 30*time.Millisecond, 20*time.Millisecond, true); rep.Warn || rep.TotalMS != 50 {
		t.Fatalf("CPU at the threshold: %+v, want no warning at 50 ms", rep)
	}
	if rep := computeCPUReport(cfg, tenSeconds, 30*time.Millisecond, 20*time.Millisecond+time.Nanosecond, true); !rep.Warn {
		t.Fatalf("CPU 1 ns above the threshold did not warn: %+v", rep)
	}
	if rep := computeCPUReport(cfg, tenSeconds/2, 25*time.Millisecond, time.Nanosecond, true); !rep.Warn || rep.WarnThresholdMS != 25 {
		t.Fatalf("5 s window: %+v, want a 25 ms threshold that 25 ms + 1 ns exceeds", rep)
	}
	if rep := computeCPUReport(cfg, tenSeconds, time.Second, 0, false); rep.Available || rep.Warn {
		t.Fatalf("unavailable CPU reading reported %+v", rep)
	}
}

func TestSettleFailureClassification(t *testing.T) {
	cfg := config{executor: "inline", fault: "none", settle: 500 * time.Millisecond}
	for _, tc := range []struct {
		name       string
		last       uibridge.IdleProbeAppState
		extAt      time.Time
		wantCode   int
		wantReason string
	}{
		{name: "busy app", wantCode: exitFail, wantReason: "idle_spin_before_settle"},
		{name: "old external event", extAt: time.Now().Add(-2 * time.Second), wantCode: exitFail, wantReason: "idle_spin_before_settle"},
		{name: "recent external event", extAt: time.Now(), wantCode: exitAttention, wantReason: "external_interference"},
		{name: "occluded", last: uibridge.IdleProbeAppState{AnyOccluded: true}, wantCode: exitAttention, wantReason: "external_interference"},
		{name: "runtime error", last: uibridge.IdleProbeAppState{LastError: "boom", AnyOccluded: true}, extAt: time.Now(), wantCode: exitFail, wantReason: "runtime_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep := settleFailure(cfg, tc.last, tc.extAt)
			if rep.ExitCode != tc.wantCode || rep.Reason != tc.wantReason {
				t.Fatalf("got exit=%d reason=%s, want exit=%d reason=%s", rep.ExitCode, rep.Reason, tc.wantCode, tc.wantReason)
			}
		})
	}
}

func TestExitedEarlyBacksOffOnlyBeforeFirstPresent(t *testing.T) {
	cfg := config{executor: "inline", fault: "none"}
	library := &ui.GPUError{Stage: ui.GPUStageLibrary, Err: errors.New("dlopen failed")}
	surface := &ui.GPUError{Stage: ui.GPUStageSurface, Err: errors.New("configure failed")}
	display := fmt.Errorf("x11: cannot open display %q", ":9")
	for _, tc := range []struct {
		name       string
		after      bool
		runErr     error
		startupErr error
		wantCode   int
		wantReason string
	}{
		{name: "missing library", runErr: library, wantCode: exitAttention, wantReason: "env_unavailable"},
		{name: "missing display", startupErr: display, wantCode: exitAttention, wantReason: "env_unavailable"},
		{name: "surface failure", runErr: surface, wantCode: exitFail, wantReason: "startup_error"},
		{name: "library error after first present", after: true, runErr: library, wantCode: exitFail, wantReason: "runtime_error"},
		{name: "clean early return", after: true, wantCode: exitFail, wantReason: "unexpected_exit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep := exitedEarly(cfg, tc.after, tc.runErr, tc.startupErr)
			if rep.ExitCode != tc.wantCode || rep.Reason != tc.wantReason {
				t.Fatalf("got exit=%d reason=%s (%s), want exit=%d reason=%s", rep.ExitCode, rep.Reason, rep.Detail, tc.wantCode, tc.wantReason)
			}
		})
	}
}

func TestRunRejectsInvalidFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-executor=gpu"},
		{"-fault=gc"},
		{"-duration=0s"},
		{"extra"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != exitFail || stdout.Len() != 0 || !strings.Contains(stderr.String(), "idlecheck:") {
			t.Fatalf("run(%q) = %d, stdout %q, stderr %q; want exit 1 and an error", args, code, stdout.String(), stderr.String())
		}
	}
}

//go:noinline
func allocateForRecorderTest() { allocSink = new([2]uint64) }

func TestAllocRecorderAttributesWindowAllocation(t *testing.T) {
	saved := runtime.MemProfileRate
	t.Cleanup(func() { runtime.MemProfileRate = saved })
	runtime.MemProfileRate = 0
	var rec allocRecorder
	rec.begin()
	allocateForRecorderTest()
	for _, a := range rec.end() {
		// Instrumented builds (-race) skip the size-specialized mallocs,
		// so runtime.newobject and runtime.mallocgc top the stack there.
		top := a.Stack
		for len(top) > 0 && strings.HasPrefix(top[0], "runtime.") {
			top = top[1:]
		}
		if len(top) > 0 && strings.Contains(top[0], "allocateForRecorderTest") {
			if a.Objects != 1 || a.Bytes != 16 {
				t.Fatalf("recorded %d object(s), %d B; want 1 and 16", a.Objects, a.Bytes)
			}
			return
		}
	}
	t.Fatal("the allocation in the window was not attributed")
}

func TestOSSleepWaitsWithoutAllocating(t *testing.T) {
	const d = 5 * time.Millisecond
	osSleep(d) // warms the lazy SleepEx lookup on Windows, as measure does
	start := time.Now()
	// AllocsPerRun calls the function once more before counting.
	allocs := testing.AllocsPerRun(3, func() { osSleep(d) })
	// Only darwin, linux, and windows have zero-allocation OS sleep backends;
	// sleep_other.go (e.g. js/wasm) falls back to time.Sleep.
	if (runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows") && allocs != 0 {
		t.Errorf("osSleep allocated %.1f objects per call, want 0", allocs)
	}
	if elapsed := time.Since(start); elapsed < 4*d {
		t.Errorf("4 sleeps of %v took %v", d, elapsed)
	}
}
