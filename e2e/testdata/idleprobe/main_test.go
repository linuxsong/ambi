//go:build ambi_metrics

package main

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/idleprobe"
)

func TestStartupTimeoutDrainsLateAppReady(t *testing.T) {
	t.Run("late_app_ready_triggers_quit_and_returns_startup_timeout", func(t *testing.T) {
		origQuit := quitAppFn
		origDone := startupCleanupDone
		t.Cleanup(func() {
			quitAppFn = origQuit
			startupCleanupDone = origDone
		})

		var gotApp atomic.Pointer[core.App]
		quitCalled := make(chan struct{})
		cleanupExited := make(chan struct{})
		quitAppFn = func(app *core.App, runDone <-chan struct{}) {
			gotApp.Store(app)
			close(quitCalled)
			origQuit(app, runDone)
		}
		startupCleanupDone = func() {
			close(cleanupExited)
		}

		cfg := config{
			duration:      50 * time.Millisecond,
			settleQuiet:   10 * time.Millisecond,
			settleTimeout: 20 * time.Millisecond,
			fault:         "none",
		}
		appReady := make(chan *core.App, 1)
		firstPresentCh := make(chan struct{})
		runDone := make(chan struct{})
		var runErr error

		rep := measure(cfg, appReady, firstPresentCh, runDone, &runErr, func() error { return nil })
		if rep.ExitCode != exitFail || rep.Reason != "startup_timeout" {
			t.Fatalf("measure() = (exit=%d reason=%q), want (exit=%d reason=startup_timeout)",
				rep.ExitCode, rep.Reason, exitFail)
		}

		lateApp := core.NewApp()
		appReady <- lateApp

		select {
		case <-quitCalled:
			close(runDone)
		case <-time.After(time.Second):
			close(runDone)
			t.Fatal("late appReady did not trigger quitApp after startup_timeout")
		}
		select {
		case <-cleanupExited:
		case <-time.After(time.Second):
			t.Fatal("startup timeout cleanup goroutine did not exit after runDone")
		}
		if got := gotApp.Load(); got != lateApp {
			t.Fatalf("quitApp app = %p, want %p", got, lateApp)
		}
	})

	t.Run("run_done_without_late_app_exits_cleanup_goroutine", func(t *testing.T) {
		origQuit := quitAppFn
		origDone := startupCleanupDone
		t.Cleanup(func() {
			quitAppFn = origQuit
			startupCleanupDone = origDone
		})

		var calls atomic.Int32
		cleanupExited := make(chan struct{})
		quitAppFn = func(app *core.App, runDone <-chan struct{}) {
			calls.Add(1)
			origQuit(app, runDone)
		}
		startupCleanupDone = func() {
			close(cleanupExited)
		}

		cfg := config{
			duration:      50 * time.Millisecond,
			settleQuiet:   10 * time.Millisecond,
			settleTimeout: 20 * time.Millisecond,
			fault:         "none",
		}
		appReady := make(chan *core.App, 1)
		firstPresentCh := make(chan struct{})
		runDone := make(chan struct{})
		var runErr error

		rep := measure(cfg, appReady, firstPresentCh, runDone, &runErr, func() error { return nil })
		if rep.ExitCode != exitFail || rep.Reason != "startup_timeout" {
			t.Fatalf("measure() = (exit=%d reason=%q), want (exit=%d reason=startup_timeout)",
				rep.ExitCode, rep.Reason, exitFail)
		}

		close(runDone)
		select {
		case <-cleanupExited:
		case <-time.After(time.Second):
			t.Fatal("startup timeout cleanup goroutine did not exit when runDone closed")
		}
		if got := calls.Load(); got != 0 {
			t.Fatalf("quitApp called %d times without late appReady, want 0", got)
		}
	})
}

func TestWGPULibValidationAndReportExecutorState(t *testing.T) {
	t.Run("missing_wgpu_lib_matches_backend_requirement", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "wgpu-disabled.dylib")
		t.Setenv("AMBI_WGPU_LIB", missing)
		detail := validateWGPULibEnv()
		if idleprobeUsesWGPU {
			if detail == "" || !strings.Contains(detail, missing) {
				t.Fatalf("validateWGPULibEnv() = %q, want error mentioning %q", detail, missing)
			}
			rep := probe(config{duration: time.Second, settleQuiet: 100 * time.Millisecond, settleTimeout: time.Second, fault: "none"})
			if rep.ExitCode != exitFail || rep.Reason != "invalid_config" || !strings.Contains(rep.Detail, missing) {
				t.Fatalf("probe() with missing AMBI_WGPU_LIB = %+v, want invalid_config", rep)
			}
			t.Setenv("AMBI_WGPU_LIB", "")
			if got := validateWGPULibEnv(); got != "" {
				t.Fatalf("validateWGPULibEnv() with empty env = %q, want empty", got)
			}
			t.Setenv("AMBI_WGPU_LIB", t.TempDir())
			if got := validateWGPULibEnv(); got != "" {
				t.Fatalf("validateWGPULibEnv() with existing path = %q, want empty", got)
			}
			return
		}
		if detail != "" {
			t.Fatalf("non-wgpu build rejected disabled AMBI_WGPU_LIB: %q", detail)
		}
	})

	t.Run("report_state_propagates_executor_mode", func(t *testing.T) {
		cfg := config{fault: "none"}
		rep := newReport(cfg, exitFail, "settle_timeout", "timed out")
		setReportState(&rep, idleprobe.AppState{ExecutorMode: "threaded", WindowCount: 1})
		if rep.ExecutorActual != "threaded" || rep.FinalState.ExecutorMode != "threaded" {
			t.Fatalf("setReportState did not propagate threaded executor: %+v", rep)
		}
		// Empty ExecutorMode preserves existing ExecutorActual.
		setReportState(&rep, idleprobe.AppState{WindowCount: 1})
		if rep.ExecutorActual != "threaded" {
			t.Fatalf("empty ExecutorMode overwrote ExecutorActual: %+v", rep)
		}
	})
}
