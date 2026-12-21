//go:build unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Stand in for the workload and a successful summary to exercise the
// driver's own evidence checks without opening a window.
func TestRunOneRequiresProbeEvidence(t *testing.T) {
	const pinned = "screen=Built-in builtin=true max_fps=120\npresent_hooked=1\n"
	const agreement = "Probe agreement: 200 frames shown on both sides; 200 checked (probe read gap at most 500ns): max |feedback - probe| 0.500 µs, 0 over 1µs; 0 excluded (0 wide read gap, 0 unknown time; 0.00%, limit 1%); 0 disagree on discard, 0 shown without feedback."
	const agreementMissingOK = "Probe agreement: 99 frames shown on both sides; 99 checked (probe read gap at most 500ns): max |feedback - probe| 0.500 µs, 0 over 1µs; 0 excluded (0 wide read gap, 0 unknown time; 0.00%, limit 1%); 0 disagree on discard, 1 shown without feedback."
	const agreementMissingHigh = "Probe agreement: 98 frames shown on both sides; 98 checked (probe read gap at most 500ns): max |feedback - probe| 0.500 µs, 0 over 1µs; 0 excluded (0 wide read gap, 0 unknown time; 0.00%, limit 1%); 0 disagree on discard, 2 shown without feedback."
	const agreementDiscardMismatch = "Probe agreement: 100 frames shown on both sides; 100 checked (probe read gap at most 500ns): max |feedback - probe| 0.500 µs, 0 over 1µs; 0 excluded (0 wide read gap, 0 unknown time; 0.00%, limit 1%); 1 disagree on discard, 0 shown without feedback."
	defaultStatus := "PASS"
	if runtime.GOOS == "darwin" {
		defaultStatus = "present-probe.csv"
	}
	for _, tc := range []struct {
		name, screen, info, output, want string
	}{
		{"missing probe", "builtin", "", "", "present-probe.csv"},
		{"missing sidecar", "builtin", "", agreement, "present-probe.txt"},
		{"unhooked", "", "present_hooked=0\n", agreement, "not hooked"},
		{"unpinned", "builtin", "screen=unpinned builtin\npresent_hooked=1\n", agreement, "not on screen"},
		{"missing agreement", "builtin", pinned, "", "no valid probe"},
		{"nothing checked", "builtin", pinned, "Probe agreement: 2 frames shown on both sides; 0 checked (probe read gap at most 500ns): max |feedback - probe| 0.000 µs, 0 over 1µs; 0 excluded (0 wide read gap, 0 unknown time; 0.00%, limit 1%); 0 disagree on discard, 0 shown without feedback.", "no valid probe"},
		{"checked", "builtin", pinned, agreement, "PASS"},
		{"missing feedback within limit", "builtin", pinned, agreementMissingOK, "PASS"},
		{"missing feedback over limit", "builtin", pinned, agreementMissingHigh, "missing feedback"},
		{"discard mismatch", "builtin", pinned, agreementDiscardMismatch, "disagree"},
		{"default probe policy", "", "", "", defaultStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := t.TempDir()
			dir := filepath.Join(out, "r1-inline")
			if err := os.MkdirAll(filepath.Join(dir, "run"), 0o755); err != nil {
				t.Fatal(err)
			}
			write := func(name, data string) string {
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(data), 0o755); err != nil {
					t.Fatal(err)
				}
				return path
			}
			write("run/frames.csv", "latency_ms\n1.3\n")
			if tc.info != "" || tc.output != "" {
				write("present-probe.csv", "frame_id\n1\n2\n")
			}
			if tc.info != "" {
				write("present-probe.txt", tc.info)
			}
			app := write("app", "#!/bin/sh\nexit 0\n")
			summary := write("summary", "#!/bin/sh\necho '"+tc.output+"'\n")
			cfg := driverConfig{frames: 1, screen: tc.screen, timeout: 5 * time.Second}
			res := runOne(t.Context(), cfg, app, summary, out, 1, "inline")
			if !strings.Contains(res.status, tc.want) {
				t.Fatalf("status %q, want %q", res.status, tc.want)
			}
		})
	}
}

// TestScriptPropagatesExitAndStopsOnSIGTERM runs scripts/present-diag.sh with
// a fake go that stands in for the workload build, so no window opens.
func TestScriptPropagatesExitAndStopsOnSIGTERM(t *testing.T) {
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "..", "scripts", "present-diag.sh"))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	lib := filepath.Join(tmp, "libwgpu_native")
	if err := os.WriteFile(lib, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "AMBI_WGPU_LIB="+lib, "XDG_STATE_HOME="+filepath.Join(tmp, "state"))
	exitCode := func(err error) int {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	}

	// The driver's status for bad flags reaches the caller unchanged.
	cmd := exec.Command(script, "-rounds", "0")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); exitCode(err) != 2 {
		t.Fatalf("bad flags: exit %d, want 2\n%s", exitCode(err), out)
	}

	// -backend metal skips AMBI_WGPU_LIB lookup and fails with exit 2 on invalid args.
	metalEnv := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AMBI_WGPU_LIB=") {
			metalEnv = append(metalEnv, kv)
		}
	}
	metalEnv = append(metalEnv, "AMBI_WGPU_LIB="+filepath.Join(tmp, "does_not_exist.dylib"), "XDG_STATE_HOME="+filepath.Join(tmp, "state"))
	metalCmd := exec.Command(script, "-backend", "metal", "-rounds", "0")
	metalCmd.Env = metalEnv
	if out, err := metalCmd.CombinedOutput(); exitCode(err) != 2 {
		t.Fatalf("metal bad flags: exit %d, want 2\n%s", exitCode(err), out)
	}
	badBackendCmd := exec.Command(script, "-backend", "invalid")
	badBackendCmd.Env = metalEnv
	if out, err := badBackendCmd.CombinedOutput(); exitCode(err) != 2 {
		t.Fatalf("invalid backend: exit %d, want 2\n%s", exitCode(err), out)
	}
	helpCmd := exec.Command(script, "-h")
	helpCmd.Env = metalEnv
	if out, err := helpCmd.CombinedOutput(); exitCode(err) != 0 {
		t.Fatalf("help flag without wgpu: exit %d, want 0\n%s", exitCode(err), out)
	}
	outFlagCmd := exec.Command(script, "-out", "-backend", "-rounds", "0")
	outFlagCmd.Env = env
	if out, err := outFlagCmd.CombinedOutput(); exitCode(err) != 2 || strings.Contains(string(out), "unsupported backend") {
		t.Fatalf("-out -backend should be consumed as -out value: exit %d, out=%s", exitCode(err), out)
	}

	// SIGTERM to the script's PID while the driver builds the workload stops
	// the driver with 143 and kills the build's process group.
	bin := filepath.Join(tmp, "bin")
	pids := filepath.Join(tmp, "build.pids")
	fake := "#!/bin/sh\n" +
		"case \" $* \" in\n" +
		"*\" -tags ambi_metrics \"*) sleep 60 & echo \"$$ $!\" > \"" + pids + "\"; wait; exit 0 ;;\n" +
		"esac\n" +
		"exec \"" + realGo + "\" \"$@\"\n"
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(script, "-out", filepath.Join(tmp, "runs"))
	env = append(env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var group []int
	deadline := time.Now().Add(3 * time.Minute)
	for len(group) == 0 {
		select {
		case err := <-done:
			t.Fatalf("script ended before the workload build: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		if data, err := os.ReadFile(pids); err == nil && strings.HasSuffix(string(data), "\n") {
			for f := range strings.FieldsSeq(string(data)) {
				pid, err := strconv.Atoi(f)
				if err != nil {
					t.Fatal(err)
				}
				group = append(group, pid)
			}
		}
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			t.Fatal("the driver never started the workload build")
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if code := exitCode(err); code != 143 {
			t.Fatalf("after SIGTERM: exit %d, want 143", code)
		}
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the driver did not stop after SIGTERM")
	}
	for _, pid := range group {
		stopped := time.Now().Add(2 * time.Second)
		for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			if time.Now().After(stopped) {
				syscall.Kill(pid, syscall.SIGKILL)
				t.Fatalf("workload build process %d survived", pid)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
