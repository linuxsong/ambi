package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// idleCaseTimeout bounds one idlecheck run: the default 15 s first-present
// and settle limit, the 10 s window, the final query and the quit grace.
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
	CPU struct {
		Available       bool    `json:"available"`
		TotalMS         float64 `json:"total_ms"`
		WarnThresholdMS float64 `json:"warn_threshold_ms"`
		Warn            bool    `json:"warn"`
	} `json:"cpu"`
	AllocStacks []struct {
		Objects int64    `json:"objects"`
		Bytes   int64    `json:"bytes"`
		Stack   []string `json:"stack"`
	} `json:"alloc_stacks"`
}

// buildIdleCheckBinary returns an idlecheck binary built with -tags
// ambi_metrics. With AMBI_E2E_BIN set (VM guests without a Go toolchain) it
// uses the prebuilt binary that the packaging script found through build();
// that script must also pass -tags ambi_metrics, or the binary reports
// env_unavailable and every subtest skips (fails with AMBI_E2E_STRICT_IDLE=1).
func buildIdleCheckBinary(t *testing.T) string {
	t.Helper()
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	if os.Getenv("AMBI_E2E_BIN") != "" {
		return build(t, "internal/cmd/idlecheck")
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	bin := filepath.Join(t.TempDir(), "idlecheck"+ext)
	cmd := exec.Command("go", "build", "-tags", "ambi_metrics", "-o", bin, "github.com/linuxsong/ambi/internal/cmd/idlecheck")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("build idlecheck (-tags ambi_metrics): %v", err)
	}
	return bin
}

// TestIdleWindowZeroFrameAndZeroAlloc checks that a settled static window
// has no frame, framework wakeup, allocation or GC cycle for 10 s, once per
// render executor, and that a redraw or a single 16 B allocation during the
// window is caught. A run that ends in attention because of external events
// is rerun once. Attention (exit 2) skips the subtest unless
// AMBI_E2E_STRICT_IDLE=1, which fails it. AMBI_E2E_IDLE_ALLOC_STACKS=1 logs
// the call stacks that allocated during each window.
func TestIdleWindowZeroFrameAndZeroAlloc(t *testing.T) {
	bin := buildIdleCheckBinary(t)
	strict := os.Getenv("AMBI_E2E_STRICT_IDLE") == "1"
	allocStacks := os.Getenv("AMBI_E2E_IDLE_ALLOC_STACKS") == "1"
	for _, c := range []struct {
		name, executor, fault, duration string
	}{
		{"inline", "inline", "none", "10s"},
		{"threaded", "threaded", "none", "10s"},
		{"inline-redraw-control", "inline", "redraw", "2s"},
		{"inline-alloc-control", "inline", "alloc", "2s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			args := []string{"-json", "-executor=" + c.executor, "-fault=" + c.fault, "-duration=" + c.duration}
			if allocStacks {
				args = append(args, "-alloc-stacks")
			}
			rep := runIdleCheck(t, bin, args)
			if rep.ExitCode == 2 && rep.Reason == "external_interference" {
				t.Logf("rerunning once after external interference: %s", rep.Detail)
				rep = runIdleCheck(t, bin, args)
			}
			if rep.ExitCode == 2 {
				if strict {
					t.Fatalf("attention (AMBI_E2E_STRICT_IDLE=1): %s: %s", rep.Reason, rep.Detail)
				}
				t.Skipf("attention: %s: %s", rep.Reason, rep.Detail)
			}
			if c.fault == "redraw" {
				if rep.ExitCode != 1 || rep.Reason != "idle_activity_detected" ||
					rep.Delta.ProduceFrames == 0 || rep.Delta.WSIPresents == 0 || rep.Delta.RuntimeErrors != 0 {
					t.Fatalf("redraw negative control not caught: exit=%d reason=%s detail=%s delta=%+v",
						rep.ExitCode, rep.Reason, rep.Detail, rep.Delta)
				}
				return
			}
			if c.fault == "alloc" {
				if rep.ExitCode != 1 || rep.Reason != "idle_activity_detected" ||
					rep.Delta.Mallocs == 0 || rep.Delta.AllocBytes < 16 || rep.Delta.ProduceFrames != 0 {
					t.Fatalf("allocation negative control not caught: exit=%d reason=%s detail=%s delta=%+v",
						rep.ExitCode, rep.Reason, rep.Detail, rep.Delta)
				}
				return
			}
			if rep.ExitCode != 0 {
				t.Fatalf("exit %d, %s: %s", rep.ExitCode, rep.Reason, rep.Detail)
			}
		})
	}
}

// runIdleCheck runs one idlecheck case and returns its report after checking
// that the process exit code agrees with it.
func runIdleCheck(t *testing.T, bin string, args []string) idleReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), idleCaseTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("idlecheck %v timed out after %s\nstderr:\n%s", args, idleCaseTimeout, stderr.String())
	}
	code := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("idlecheck %v: %v\nstderr:\n%s", args, err, stderr.String())
	}
	var rep idleReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil || rep.Reason == "" || rep.ExitCode != code {
		t.Fatalf("idlecheck %v exited %d with an unusable report (%v)\nstdout:\n%s\nstderr:\n%s",
			args, code, err, stdout.String(), stderr.String())
	}
	d := rep.Delta
	t.Logf("%s exit=%d reason=%s executor=%s window=%.0fms callbacks=%d requests=%d timers=%d posts=%d produce=%d present=%d alloc_bytes=%d mallocs=%d gc=%d external=%d cpu=%.2fms (warn>%.2fms: %v)",
		rep.Status, rep.ExitCode, rep.Reason, rep.ExecutorActual, d.DurationMS,
		d.PlatformFrameCallbacks, d.FrameRequests, d.TimerWakeups, d.PostWakeups, d.ProduceFrames, d.WSIPresents,
		d.AllocBytes, d.Mallocs, d.GCCycles, d.ExternalEvents, rep.CPU.TotalMS, rep.CPU.WarnThresholdMS, rep.CPU.Warn)
	for _, a := range rep.AllocStacks {
		t.Logf("alloc %d object(s), %d B:\n\t%s", a.Objects, a.Bytes, strings.Join(a.Stack, "\n\t"))
	}
	return rep
}
