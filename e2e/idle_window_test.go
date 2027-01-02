package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const idleCaseTimeout = 60 * time.Second

type idleReport struct {
	Status         string `json:"status"`
	ExitCode       int    `json:"exit_code"`
	Reason         string `json:"reason"`
	Detail         string `json:"detail"`
	ExecutorActual string `json:"executor_actual"`
	Fault          string `json:"fault"`
	Delta          struct {
		DurationMS             float64 `json:"duration_ms"`
		PlatformFrameCallbacks uint64  `json:"platform_frame_callbacks"`
		FrameRequests          uint64  `json:"frame_requests"`
		TimerWakeups           uint64  `json:"timer_wakeups"`
		PostWakeups            uint64  `json:"post_wakeups"`
		ProduceFrames          uint64  `json:"produce_frames"`
		WSIPresents            uint64  `json:"wsi_presents"`
		AllocBytes             uint64  `json:"alloc_bytes"`
		Mallocs                uint64  `json:"mallocs"`
		GCCycles               uint64  `json:"gc_cycles"`
		ExternalEvents         uint64  `json:"external_events"`
		ExternalEventNames     string  `json:"external_event_names"`
		RuntimeErrors          uint64  `json:"runtime_errors"`
	} `json:"delta"`
	FinalState struct {
		HasFirstPresent   bool   `json:"has_first_present"`
		Settled           bool   `json:"settled"`
		VisibleUnoccluded bool   `json:"visible_unoccluded"`
		AnyOccluded       bool   `json:"any_occluded"`
		AnyHidden         bool   `json:"any_hidden"`
		WindowCount       int    `json:"window_count"`
		ExecutorMode      string `json:"executor_mode"`
		LastError         string `json:"last_error"`
	} `json:"final_state"`
}

func envWithOverride(key, val string) []string {
	prefix := key + "="
	base := os.Environ()
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+val)
}

func verifyIdlePassReport(t *testing.T, rep idleReport, wantExecutor string, wantDuration time.Duration) {
	t.Helper()
	if rep.ExitCode != 0 || rep.Status != "pass" || rep.Reason != "ok" || rep.Fault != "none" {
		t.Fatalf("unexpected pass report header: exit=%d status=%q reason=%q fault=%q detail=%q",
			rep.ExitCode, rep.Status, rep.Reason, rep.Fault, rep.Detail)
	}
	if rep.ExecutorActual != wantExecutor {
		t.Fatalf("executor_actual = %q, want %q", rep.ExecutorActual, wantExecutor)
	}
	minMS := float64(wantDuration.Milliseconds()) * 0.95
	maxMS := float64(wantDuration.Milliseconds()) * 3.0
	if rep.Delta.DurationMS < minMS || rep.Delta.DurationMS > maxMS {
		t.Fatalf("measurement duration_ms = %.2f, want in [%.0f, %.0f]", rep.Delta.DurationMS, minMS, maxMS)
	}
	d := rep.Delta
	if d.PlatformFrameCallbacks != 0 || d.FrameRequests != 0 || d.TimerWakeups != 0 ||
		d.PostWakeups != 0 || d.ProduceFrames != 0 || d.WSIPresents != 0 ||
		d.AllocBytes != 0 || d.Mallocs != 0 || d.GCCycles != 0 ||
		d.ExternalEvents != 0 || d.RuntimeErrors != 0 {
		t.Fatalf("non-zero idle delta: %+v", d)
	}
	fs := rep.FinalState
	if !fs.HasFirstPresent || !fs.Settled || !fs.VisibleUnoccluded || fs.AnyOccluded || fs.AnyHidden ||
		fs.WindowCount != 1 || fs.ExecutorMode != wantExecutor || fs.LastError != "" {
		t.Fatalf("unexpected final_state: %+v (want settled visible window with executor=%q)", fs, wantExecutor)
	}
}

// TestIdleWindowZeroFrameAndZeroAlloc checks that a settled static real window
// has zero frames, framework wakeups, Go heap allocations, and GC cycles for
// 10s under both inline and threaded executors, and that redraw and 16 B
// allocation negative controls are reliably caught.
func TestIdleWindowZeroFrameAndZeroAlloc(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	bin := buildMetrics(t, "e2e/testdata/idleprobe")
	strict := os.Getenv("AMBI_E2E_STRICT_IDLE") == "1"

	for _, tc := range []struct {
		name         string
		renderThread string
		wantExecutor string
		fault        string
		duration     time.Duration
	}{
		{name: "inline", renderThread: "0", wantExecutor: "inline", fault: "none", duration: 10 * time.Second},
		{name: "inline-redraw-control", renderThread: "0", wantExecutor: "inline", fault: "redraw", duration: 2 * time.Second},
		{name: "inline-alloc-control", renderThread: "0", wantExecutor: "inline", fault: "alloc", duration: 2 * time.Second},
		{name: "threaded", renderThread: "1", wantExecutor: "threaded", fault: "none", duration: 10 * time.Second},
		{name: "threaded-redraw-control", renderThread: "1", wantExecutor: "threaded", fault: "redraw", duration: 2 * time.Second},
		{name: "threaded-alloc-control", renderThread: "1", wantExecutor: "threaded", fault: "alloc", duration: 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"-json", "-fault=" + tc.fault, "-duration=" + tc.duration.String()}
			env := envWithOverride("AMBI_RENDER_THREAD", tc.renderThread)
			rep := runIdleProbe(t, bin, args, env)
			if rep.ExitCode == 2 {
				t.Logf("rerunning once after attention (%s): %s", rep.Reason, rep.Detail)
				rep = runIdleProbe(t, bin, args, env)
			}
			if rep.ExitCode == 2 {
				if strict {
					t.Fatalf("attention (AMBI_E2E_STRICT_IDLE=1): %s: %s", rep.Reason, rep.Detail)
				}
				t.Skipf("attention: %s: %s", rep.Reason, rep.Detail)
			}
			if rep.ExecutorActual != tc.wantExecutor {
				t.Fatalf("executor_actual = %q, want %q (exit=%d reason=%s detail=%s)",
					rep.ExecutorActual, tc.wantExecutor, rep.ExitCode, rep.Reason, rep.Detail)
			}
			if tc.fault == "redraw" {
				if rep.ExitCode != 1 || rep.Reason != "idle_activity_detected" || rep.Fault != "redraw" ||
					rep.Delta.ProduceFrames == 0 || rep.Delta.WSIPresents == 0 || rep.Delta.RuntimeErrors != 0 {
					t.Fatalf("redraw negative control not caught: exit=%d reason=%s detail=%s delta=%+v",
						rep.ExitCode, rep.Reason, rep.Detail, rep.Delta)
				}
				return
			}
			if tc.fault == "alloc" {
				if rep.ExitCode != 1 || rep.Reason != "idle_activity_detected" || rep.Fault != "alloc" ||
					rep.Delta.Mallocs == 0 || rep.Delta.AllocBytes < 16 || rep.Delta.ProduceFrames != 0 || rep.Delta.RuntimeErrors != 0 {
					t.Fatalf("allocation negative control not caught: exit=%d reason=%s detail=%s delta=%+v",
						rep.ExitCode, rep.Reason, rep.Detail, rep.Delta)
				}
				return
			}
			verifyIdlePassReport(t, rep, tc.wantExecutor, tc.duration)
		})
	}
}

func runIdleProbe(t *testing.T, bin string, args, env []string) idleReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), idleCaseTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("idleprobe %v timed out after %s\nstderr:\n%s", args, idleCaseTimeout, stderr.String())
	}
	code := 0
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("idleprobe %v: %v\nstderr:\n%s", args, err, stderr.String())
	}
	var rep idleReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil || rep.Reason == "" || rep.ExitCode != code {
		t.Fatalf("idleprobe %v exited %d with unusable report (%v)\nstdout:\n%s\nstderr:\n%s",
			args, code, err, stdout.String(), stderr.String())
	}
	d := rep.Delta
	t.Logf("%s exit=%d reason=%s executor=%s window=%.0fms callbacks=%d requests=%d timers=%d posts=%d produce=%d present=%d alloc_bytes=%d mallocs=%d gc=%d external=%d",
		rep.Status, rep.ExitCode, rep.Reason, rep.ExecutorActual, d.DurationMS,
		d.PlatformFrameCallbacks, d.FrameRequests, d.TimerWakeups, d.PostWakeups, d.ProduceFrames, d.WSIPresents,
		d.AllocBytes, d.Mallocs, d.GCCycles, d.ExternalEvents)
	return rep
}
