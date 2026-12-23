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

func helperCmd(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	t.Setenv("PERF_SURVEY_HELPER_MODE", mode)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exec.Command(exe, "-test.run=^TestHelperProcess$")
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
		name       string
		mode       string
		cancelAt   time.Duration
		at         time.Duration
		grace      time.Duration
		wantSubstr string
	}{
		{"exit fast no deadlock", "exit-fast", 0, 5 * time.Second, 200 * time.Millisecond, "exited after"},
		{"cancel terminates sleeping child", "sleep-term", 100 * time.Millisecond, 5 * time.Second, 2 * time.Second, context.Canceled.Error()},
		{"ignore term escalates to kill", "ignore-term", 100 * time.Millisecond, 5 * time.Second, 150 * time.Millisecond, context.Canceled.Error()},
		{"startup failure kills child", "startup-fail", 0, 5 * time.Second, 2 * time.Second, "fetch-wgpu.sh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newTestMemOptions(t, tc.at)
			ctx := context.Background()
			if tc.cancelAt > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				timer := time.AfterFunc(tc.cancelAt, cancel)
				defer timer.Stop()
				defer cancel()
			}
			cmd := helperCmd(t, tc.mode)
			start := time.Now()
			samples := measureProcessCmd(ctx, o, memTarget{label: tc.mode, name: "helper"}, buildDefault, 1, cmd, tc.grace)
			elapsed := time.Since(start)
			if len(samples) != 1 || !strings.Contains(samples[0].err, tc.wantSubstr) {
				t.Fatalf("samples = %+v, want error containing %q", samples, tc.wantSubstr)
			}
			if elapsed > 5*time.Second {
				t.Fatalf("measureProcessCmd took %s, expected prompt reaping", elapsed)
			}
			if cmd.ProcessState == nil {
				t.Fatal("child process was not reaped")
			}
			if tc.mode == "ignore-term" && runtime.GOOS != "windows" && elapsed < tc.cancelAt+tc.grace/2 {
				t.Fatalf("ignore-term exited too quickly (%s), expected grace wait before Kill", elapsed)
			}
		})
	}
}
