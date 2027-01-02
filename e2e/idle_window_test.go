package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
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
}

// TestIdleWindowZeroFrameAndZeroAlloc checks that a settled static real window
// has zero frames, framework wakeups, Go heap allocations, and GC cycles for
// 10s, and that redraw and 16 B allocation negative controls are reliably caught.
func TestIdleWindowZeroFrameAndZeroAlloc(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	bin := buildMetrics(t, "e2e/testdata/idleprobe")
	strict := os.Getenv("AMBI_E2E_STRICT_IDLE") == "1"

	for _, tc := range []struct {
		name     string
		fault    string
		duration string
	}{
		{name: "inline", fault: "none", duration: "10s"},
		{name: "inline-redraw-control", fault: "redraw", duration: "2s"},
		{name: "inline-alloc-control", fault: "alloc", duration: "2s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"-json", "-fault=" + tc.fault, "-duration=" + tc.duration}
			rep := runIdleProbe(t, bin, args)
			if rep.ExitCode == 2 {
				t.Logf("rerunning once after attention (%s): %s", rep.Reason, rep.Detail)
				rep = runIdleProbe(t, bin, args)
			}
			if rep.ExitCode == 2 {
				if strict {
					t.Fatalf("attention (AMBI_E2E_STRICT_IDLE=1): %s: %s", rep.Reason, rep.Detail)
				}
				t.Skipf("attention: %s: %s", rep.Reason, rep.Detail)
			}
			if tc.fault == "redraw" {
				if rep.ExitCode != 1 || rep.Reason != "idle_activity_detected" ||
					rep.Delta.ProduceFrames == 0 || rep.Delta.WSIPresents == 0 || rep.Delta.RuntimeErrors != 0 {
					t.Fatalf("redraw negative control not caught: exit=%d reason=%s detail=%s delta=%+v",
						rep.ExitCode, rep.Reason, rep.Detail, rep.Delta)
				}
				return
			}
			if tc.fault == "alloc" {
				if rep.ExitCode != 1 || rep.Reason != "idle_activity_detected" ||
					rep.Delta.Mallocs == 0 || rep.Delta.AllocBytes < 16 || rep.Delta.ProduceFrames != 0 || rep.Delta.RuntimeErrors != 0 {
					t.Fatalf("allocation negative control not caught: exit=%d reason=%s detail=%s delta=%+v",
						rep.ExitCode, rep.Reason, rep.Detail, rep.Delta)
				}
				return
			}
			if rep.ExitCode != 0 {
				t.Fatalf("exit %d, %s: %s (delta=%+v)", rep.ExitCode, rep.Reason, rep.Detail, rep.Delta)
			}
		})
	}
}

func runIdleProbe(t *testing.T, bin string, args []string) idleReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), idleCaseTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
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
