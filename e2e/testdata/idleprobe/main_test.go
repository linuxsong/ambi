//go:build ambi_metrics

package main

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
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
