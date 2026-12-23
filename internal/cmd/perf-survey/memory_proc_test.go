//go:build !js

package main

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestHelperProcess(_ *testing.T) {
	mode := os.Getenv("PERF_SURVEY_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "exit-fast":
		os.Exit(0)
	case "sleep-term":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "ignore-term":
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGTERM)
		if ready := os.Getenv("PERF_SURVEY_READY_FILE"); ready != "" {
			_ = os.WriteFile(ready, []byte("ready"), 0o644)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "startup-fail":
		_, _ = os.Stdout.WriteString("library not found\n")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	default:
		os.Exit(2)
	}
}

func helperCmd(ctx context.Context, t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	t.Setenv("PERF_SURVEY_HELPER_MODE", mode)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestHelperProcess$")
	// Mirror measureProcess: let terminateProcess handle SIGTERM and timed Kill escalation.
	cmd.Cancel = func() error { return nil }
	return cmd
}

func newTestMemOptions(t *testing.T, at time.Duration) memOptions {
	t.Helper()
	out := t.TempDir()
	for _, sub := range []string{"bin", "log", "profile"} {
		if err := os.MkdirAll(filepath.Join(out, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return memOptions{at: []time.Duration{at}, n: 1, out: out, root: out}
}

func TestMeasureProcessCancelAndReap(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mode         string
		waitReady    bool
		cancelAt     time.Duration
		at           time.Duration
		grace        time.Duration
		wantSubstr   string
		forbidSubstr []string
	}{
		{"exit fast no deadlock", "exit-fast", false, 0, 5 * time.Second, 200 * time.Millisecond, "exited after", nil},
		{"cancel terminates sleeping child", "sleep-term", false, 100 * time.Millisecond, 5 * time.Second, 2 * time.Second, context.Canceled.Error(), nil},
		{"ignore term escalates to kill", "ignore-term", true, 0, 5 * time.Second, 150 * time.Millisecond, context.Canceled.Error(), nil},
		{"startup failure kills child", "startup-fail", false, 0, 5 * time.Second, 2 * time.Second, "fetch-wgpu.sh", nil},
		{"sample completes then terminates child", "sleep-term", false, 0, 50 * time.Millisecond, 2 * time.Second, "", []string{"exited after", context.Canceled.Error()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newTestMemOptions(t, tc.at)
			ctx := context.Background()
			var cancelTime atomic.Int64
			if tc.waitReady {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
				readyFile := filepath.Join(t.TempDir(), "ready")
				t.Setenv("PERF_SURVEY_READY_FILE", readyFile)
				stopWait := make(chan struct{})
				defer close(stopWait)
				go func() {
					deadline := time.Now().Add(5 * time.Second)
					for time.Now().Before(deadline) {
						select {
						case <-stopWait:
							return
						default:
						}
						if _, err := os.Stat(readyFile); err == nil {
							cancelTime.Store(time.Now().UnixNano())
							cancel()
							return
						}
						time.Sleep(10 * time.Millisecond)
					}
					cancelTime.Store(time.Now().UnixNano())
					cancel()
				}()
			} else if tc.cancelAt > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				timer := time.AfterFunc(tc.cancelAt, func() {
					cancelTime.Store(time.Now().UnixNano())
					cancel()
				})
				defer timer.Stop()
				defer cancel()
			}
			cmd := helperCmd(ctx, t, tc.mode)
			start := time.Now()
			samples := measureProcessCmd(ctx, o, memTarget{label: tc.mode, name: "helper"}, buildDefault, 1, cmd, tc.grace)
			elapsed := time.Since(start)
			if len(samples) != 1 || (tc.wantSubstr != "" && !strings.Contains(samples[0].err, tc.wantSubstr)) {
				t.Fatalf("samples = %+v, want error containing %q", samples, tc.wantSubstr)
			}
			for _, bad := range tc.forbidSubstr {
				if strings.Contains(samples[0].err, bad) {
					t.Fatalf("samples = %+v, unexpected error containing %q", samples, bad)
				}
			}
			if elapsed > 5*time.Second {
				t.Fatalf("measureProcessCmd took %s, expected prompt reaping", elapsed)
			}
			if cmd.ProcessState == nil {
				t.Fatal("child process was not reaped")
			}
			if tc.mode == "ignore-term" && runtime.GOOS != "windows" {
				ct := cancelTime.Load()
				if ct == 0 || time.Since(time.Unix(0, ct)) < tc.grace/2 {
					t.Fatalf("ignore-term exited too quickly (cancel=%d, elapsed=%s), expected grace wait before Kill", ct, elapsed)
				}
			}
		})
	}
}
