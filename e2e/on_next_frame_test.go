package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/uibridge"
)

const onNextFrameCaseTimeout = 45 * time.Second

type onNextFrameReport struct {
	OK                   bool                       `json:"ok"`
	Attention            bool                       `json:"attention,omitempty"`
	Stage                string                     `json:"stage,omitempty"`
	Error                string                     `json:"error,omitempty"`
	SingleDelta          uibridge.IdleProbeDelta    `json:"single_delta"`
	SinglePaintsDelta    int64                      `json:"single_paints_delta"`
	NoCommitCount        int64                      `json:"no_commit_count,omitempty"`
	NoCommitWallMS       float64                    `json:"no_commit_wall_ms,omitempty"`
	NoCommitCPUMS        float64                    `json:"no_commit_cpu_ms,omitempty"`
	NoCommitCPUAvailable bool                       `json:"no_commit_cpu_available,omitempty"`
	NoCommitDelta        uibridge.IdleProbeDelta    `json:"no_commit_delta,omitempty"`
	NoCommitPaintsDelta  int64                      `json:"no_commit_paints_delta,omitempty"`
	ChainTicks           int                        `json:"chain_ticks"`
	ChainPaintsDelta     int64                      `json:"chain_paints_delta"`
	ChainWidthAtTick7    uint32                     `json:"chain_width_at_tick7"`
	ChainLastWidth       uint32                     `json:"chain_last_width"`
	ChainDelta           uibridge.IdleProbeDelta    `json:"chain_delta"`
	IdleDelta            uibridge.IdleProbeDelta    `json:"idle_delta"`
	IdlePaintsDelta      int64                      `json:"idle_paints_delta"`
	FinalState           uibridge.IdleProbeAppState `json:"final_state"`
}

func runOnNextFrameProbe(t *testing.T, bin string, env []string, args ...string) (onNextFrameReport, int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), onNextFrameCaseTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 5 * time.Second
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("on_next_frame %v timed out after %s\nstderr:\n%s", args, onNextFrameCaseTimeout, stderr.String())
	}
	code := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("on_next_frame %v: %v\nstderr:\n%s", args, err, stderr.String())
	}
	var rep onNextFrameReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("on_next_frame %v exited %d with unusable output (%v)\nstdout:\n%s\nstderr:\n%s",
			args, code, err, stdout.String(), stderr.String())
	}
	return rep, code, stderr.String()
}

func assertOnNextFrameCoreReport(t *testing.T, rep onNextFrameReport) {
	t.Helper()
	if !rep.OK {
		t.Fatalf("on_next_frame failed at stage %q: %s (idle=%+v final=%+v)",
			rep.Stage, rep.Error, rep.IdleDelta, rep.FinalState)
	}
	if rep.SingleDelta.ExternalEvents == 0 {
		if rep.SingleDelta.PlatformFrameCallbacks != 1 || rep.SingleDelta.FrameRequests != 1 ||
			rep.SingleDelta.ProduceFrames != 0 || rep.SingleDelta.WSIPresents != 0 || rep.SinglePaintsDelta != 0 {
			t.Fatalf("single zero-invalidation OnNextFrame unexpected work: paints=%d delta=%+v",
				rep.SinglePaintsDelta, rep.SingleDelta)
		}
	} else if rep.SingleDelta.ProduceFrames != 0 || rep.SingleDelta.WSIPresents != 0 || rep.SinglePaintsDelta != 0 {
		t.Fatalf("single zero-invalidation OnNextFrame painted despite zero change: paints=%d delta=%+v",
			rep.SinglePaintsDelta, rep.SingleDelta)
	}
	if rep.ChainTicks != 10 {
		t.Fatalf("10-tick chain ran %d ticks, want 10", rep.ChainTicks)
	}
	if rep.ChainWidthAtTick7 != 96 || rep.ChainLastWidth != 96 {
		t.Fatalf("tick-6 Canvas Value mutation not visible immediately before tick 7: tick7Width=%d lastWidth=%d",
			rep.ChainWidthAtTick7, rep.ChainLastWidth)
	}
	if rep.ChainPaintsDelta != 1 || rep.ChainDelta.ProduceFrames < 1 || rep.ChainDelta.WSIPresents < 1 {
		t.Fatalf("10-tick chain Canvas repaint counts unexpected: paints=%d delta=%+v",
			rep.ChainPaintsDelta, rep.ChainDelta)
	}
	if !rep.IdleDelta.NoActivity() || rep.IdlePaintsDelta != 0 || rep.IdleDelta.RuntimeErrors != 0 {
		t.Fatalf("post-stop window did not return to zero-frame idle: paints=%d delta=%+v",
			rep.IdlePaintsDelta, rep.IdleDelta)
	}
}

func TestOnNextFrameInWindow(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	bin := buildMetrics(t, "e2e/testdata/on_next_frame")
	strict := os.Getenv("AMBI_E2E_STRICT_IDLE") == "1"

	for _, executor := range []string{"inline", "threaded"} {
		t.Run(executor, func(t *testing.T) {
			args := []string{"-executor=" + executor, "-idle-duration=400ms"}
			rep, code, stderr := runOnNextFrameProbe(t, bin, nil, args...)
			if code == 2 && rep.Attention {
				t.Logf("rerunning %s once after external attention (%s): %s", executor, rep.Stage, rep.Error)
				rep, code, stderr = runOnNextFrameProbe(t, bin, nil, args...)
			}
			if code == 2 {
				if strict {
					t.Fatalf("attention (AMBI_E2E_STRICT_IDLE=1) stage=%s: %s\nstderr:\n%s", rep.Stage, rep.Error, stderr)
				}
				t.Skipf("attention at stage=%s: %s", rep.Stage, rep.Error)
			}
			if code != 0 {
				t.Fatalf("on_next_frame exited %d at stage=%s: %s\nstderr:\n%s", code, rep.Stage, rep.Error, stderr)
			}
			if rep.FinalState.ExecutorMode != executor {
				t.Fatalf("FinalState.ExecutorMode = %q, want %q", rep.FinalState.ExecutorMode, executor)
			}
			assertOnNextFrameCoreReport(t, rep)
		})
	}
}

func validateWaylandNoCommitReport(rep onNextFrameReport) error {
	if rep.NoCommitWallMS <= 0 {
		return fmt.Errorf("no-commit wall duration = %.3fms, want > 0", rep.NoCommitWallMS)
	}
	if rep.NoCommitCount < 5 {
		return fmt.Errorf("no-commit OnNextFrame loop stalled or exited early: count=%d wallMS=%.1f",
			rep.NoCommitCount, rep.NoCommitWallMS)
	}
	maxAllowedTicks := int64(math.Ceil(rep.NoCommitWallMS/16.0)) + 5
	if rep.NoCommitCount > maxAllowedTicks {
		return fmt.Errorf("no-commit OnNextFrame loop exceeded 60Hz Weston pacing: count=%d wallMS=%.1f maxAllowed=%d",
			rep.NoCommitCount, rep.NoCommitWallMS, maxAllowedTicks)
	}
	if !rep.NoCommitCPUAvailable {
		return errors.New("process CPU usage unavailable during Wayland no-commit check")
	}
	if cpuRatio := rep.NoCommitCPUMS / rep.NoCommitWallMS; rep.NoCommitCPUMS < 0 || cpuRatio >= 0.50 {
		return fmt.Errorf("no-commit OnNextFrame loop spun CPU: cpuMS=%.2f wallMS=%.1f ratio=%.3f",
			rep.NoCommitCPUMS, rep.NoCommitWallMS, cpuRatio)
	}
	if rep.NoCommitPaintsDelta != 0 || rep.NoCommitDelta.ProduceFrames != 0 || rep.NoCommitDelta.WSIPresents != 0 {
		return fmt.Errorf("no-commit OnNextFrame loop triggered rendering/presents: paints=%d delta=%+v",
			rep.NoCommitPaintsDelta, rep.NoCommitDelta)
	}
	return nil
}

func TestWaylandNoCommitReportValidation(t *testing.T) {
	base := onNextFrameReport{
		NoCommitCount:        18,
		NoCommitWallMS:       300,
		NoCommitCPUMS:        12,
		NoCommitCPUAvailable: true,
	}
	if err := validateWaylandNoCommitReport(base); err != nil {
		t.Fatalf("valid 60Hz report rejected: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*onNextFrameReport)
	}{
		{
			name:   "overclock_60_ticks_in_300ms",
			mutate: func(r *onNextFrameReport) { r.NoCommitCount = 60 },
		},
		{
			name:   "cpu_spin_full_core",
			mutate: func(r *onNextFrameReport) { r.NoCommitCPUMS = 290 },
		},
		{
			name:   "cpu_unavailable",
			mutate: func(r *onNextFrameReport) { r.NoCommitCPUAvailable = false },
		},
		{
			name:   "stalled_zero_ticks",
			mutate: func(r *onNextFrameReport) { r.NoCommitCount = 0 },
		},
		{
			name:   "stalled_too_few_ticks",
			mutate: func(r *onNextFrameReport) { r.NoCommitCount = 2 },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep := base
			tc.mutate(&rep)
			if err := validateWaylandNoCommitReport(rep); err == nil {
				t.Fatalf("%s unexpectedly passed validation: %+v", tc.name, rep)
			}
		})
	}
}
