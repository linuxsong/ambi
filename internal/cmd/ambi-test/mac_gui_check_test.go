//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMacGUICheckWGPUFlag(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "native")
	nativeScript := `#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = "-test.list" ]; then
  echo TestGUIAccessKitSmoke
  exit 0
fi
echo "darwin-bin wgpu=${AMBI_WGPU_LIB-<unset>} backend=${AMBI_GPU_TEST_BACKEND-<unset>} ak=${AMBI_ACCESSKIT-<unset>} scope=${AMBI_GUI_TEST_SCOPE-<unset>} args=$*" >> "$CALL_LOG"
`
	if err := os.WriteFile(bin, []byte(nativeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedBin, err := filepath.EvalSymlinks(bin)
	if err != nil {
		resolvedBin = bin
	}
	goScript := `#!/usr/bin/env bash
set -euo pipefail
echo "go wgpu=${AMBI_WGPU_LIB-<unset>} backend=${AMBI_GPU_TEST_BACKEND-<unset>} ak=${AMBI_ACCESSKIT-<unset>} scope=${AMBI_GUI_TEST_SCOPE-<unset>} args=$*" >> "$CALL_LOG"
if [ "${1:-}" = "run" ]; then
  if [ "${MOCK_MISSING_WGPU:-0}" = "1" ]; then
    case "$*" in
      *wgpu*) exit 1 ;;
    esac
  fi
  if [ "${MOCK_MISSING_ACCESSKIT:-0}" = "1" ]; then
    case "$*" in
      *accesskit*) exit 1 ;;
    esac
  fi
  echo "$NATIVE"
  exit 0
fi
if [ "${1:-}" = "test" ]; then
  for arg in "$@"; do
    if [ "$arg" = "-c" ]; then
      prev=""
      for a in "$@"; do
        if [ "$prev" = "-o" ]; then
          cp "$NATIVE" "$a"
          exit 0
        fi
        prev="$a"
      done
    fi
  done
  case "$*" in
    *"./internal/gpu ./internal/gpu/metalnative"*)
      if [ "${MOCK_GPU_SKIP:-0}" = "1" ]; then
        echo "--- SKIP: TestUnexpected (0.00s)"
      fi
      ;;
    *"./e2e/"*)
      if [ -n "${MOCK_E2E_LOG:-}" ]; then
        printf '%s' "$MOCK_E2E_LOG"
      else
        echo "    --- PASS: TestHelloInWindow/agent (0.01s)"
        echo "    --- PASS: TestHelloInWindow/default-cold-start (0.01s)"
        echo "--- PASS: TestHelloInWindow (0.02s)"
      fi
      ;;
  esac
fi
`
	goBin := filepath.Join(dir, "go")
	if err := os.WriteFile(goBin, []byte(goScript), 0o755); err != nil {
		t.Fatal(err)
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	scriptSources := map[string][]byte{}
	for _, rel := range []string{"scripts/mac-gui-check.sh", "scripts/lib/native-deps.sh", "scripts/check-no-gpu-skip.sh"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		scriptSources[rel] = data
	}

	makeRepo := func(t *testing.T, withE2EDir bool, e2eFiles ...string) string {
		t.Helper()
		repo := t.TempDir()
		dirs := []string{"scripts/lib", "internal/platform/darwin"}
		if withE2EDir || len(e2eFiles) > 0 {
			dirs = append(dirs, "e2e")
		}
		for _, sub := range dirs {
			if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(sub)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for rel, data := range scriptSources {
			if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(rel)), data, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range e2eFiles {
			if err := os.WriteFile(filepath.Join(repo, "e2e", f), []byte("package e2e\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return repo
	}

	runIn := func(t *testing.T, repo string, forceE2E bool, extraEnv ...string) (int, string, string) {
		t.Helper()
		callLog := filepath.Join(t.TempDir(), "calls.log")
		cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(repo, "scripts", "mac-gui-check.sh"))
		cmd.Dir = repo
		env := make([]string, 0, len(os.Environ())+len(extraEnv)+6)
		for _, e := range os.Environ() {
			if strings.HasPrefix(e, "AMBI_WGPU_LIB=") ||
				strings.HasPrefix(e, "AMBI_ACCESSKIT_LIB=") ||
				strings.HasPrefix(e, "AMBI_GPU_TEST_BACKEND=") ||
				strings.HasPrefix(e, "AMBI_MAC_WGPU=") ||
				strings.HasPrefix(e, "AMBI_MAC_GUI_SCOPE=") ||
				strings.HasPrefix(e, "AMBI_GUI_TEST_SCOPE=") ||
				strings.HasPrefix(e, "AMBI_MAC_GUI_FORCE_E2E=") {
				continue
			}
			env = append(env, e)
		}
		env = append(env,
			"PATH="+dir+":"+os.Getenv("PATH"),
			"NATIVE="+bin,
			"CALL_LOG="+callLog,
		)
		if forceE2E {
			env = append(env, "AMBI_MAC_GUI_FORCE_E2E=1")
		}
		env = append(env, extraEnv...)
		cmd.Env = env
		out, runErr := cmd.CombinedOutput()
		rc := 0
		if runErr != nil {
			if ee, ok := errors.AsType[*exec.ExitError](runErr); ok {
				rc = ee.ExitCode()
			} else {
				t.Fatalf("exec failed: %v", runErr)
			}
		}
		rawCalls, _ := os.ReadFile(callLog)
		return rc, string(out), string(rawCalls)
	}

	baseRepo := makeRepo(t, false)
	run := func(t *testing.T, extraEnv ...string) (int, string, string) {
		t.Helper()
		return runIn(t, baseRepo, true, extraEnv...)
	}

	t.Run("invalid_value", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run(t, "AMBI_MAC_WGPU=2")
		if rc != 1 || !strings.Contains(out, "AMBI_MAC_WGPU must be 0 or 1") || calls != "" {
			t.Fatalf("rc=%d out=%q calls=%q", rc, out, calls)
		}
	})

	t.Run("default_missing_wgpu_exits_2", func(t *testing.T) {
		t.Parallel()
		rc, out, _ := run(t, "AMBI_MAC_WGPU=", "MOCK_MISSING_WGPU=1", "MOCK_MISSING_ACCESSKIT=1", "AMBI_GPU_TEST_BACKEND=native")
		if rc != 2 || !strings.Contains(out, "missing verified wgpu-native library") {
			t.Fatalf("rc=%d out=%q", rc, out)
		}
	})

	t.Run("default_isolates_outer_backend_env", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run(t, "AMBI_WGPU_LIB="+bin, "AMBI_GPU_TEST_BACKEND=native", "MOCK_MISSING_ACCESSKIT=1")
		if rc != 0 {
			t.Fatalf("rc=%d out=%q calls=%q", rc, out, calls)
		}
		if strings.Contains(calls, "backend=native") || strings.Contains(calls, "ambi_metal_native") {
			t.Fatalf("default mode leaked native backend or tag:\n%s", calls)
		}
	})

	t.Run("zero_wgpu_uses_native_metal", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run(t,
			"AMBI_MAC_WGPU=0",
			"AMBI_WGPU_LIB=/nonexistent/libwgpu_native.dylib",
			"MOCK_MISSING_WGPU=1",
			"MOCK_MISSING_ACCESSKIT=1",
		)
		if rc != 0 {
			t.Fatalf("rc=%d out=%q calls=%q", rc, out, calls)
		}
		if strings.Contains(calls, "wgpu darwin-arm64") {
			t.Fatalf("AMBI_MAC_WGPU=0 unexpectedly looked up wgpu:\n%s", calls)
		}
		for _, want := range []string{
			"/wgpu-disabled.dylib backend=native ak=<unset> scope=<unset> args=test -tags ambi_metal_native -count=1 -v -skip ",
			"./internal/gpu ./internal/gpu/metalnative",
			"/wgpu-disabled.dylib backend=native ak=<unset> scope=<unset> args=test -tags ambi_metal_native -c -o ",
			"TestWebViewSyncProbe",
			"TestGUIMetalLayerColorSpacePreservedAcrossGPUBackends$/^wgpunative$",
			"TestGUITrayPanel$/^GPURenderAndReopenLatencyAndHiddenZeroFrames$",
			"/wgpu-disabled.dylib backend=native ak=<unset> scope=<unset> args=test -tags ambi_metrics,ambi_metal_native -count=1 ./internal/platform/darwin",
			"/wgpu-disabled.dylib backend=native ak=<unset> scope=<unset> args=test -tags ambi_metal_native -count=1 -v ./e2e/",
		} {
			if !strings.Contains(calls, want) {
				t.Fatalf("AMBI_MAC_WGPU=0 calls missing %q:\n%s", want, calls)
			}
		}
	})

	t.Run("zero_wgpu_rejects_any_gpu_skip", func(t *testing.T) {
		t.Parallel()
		rc, out, _ := run(t, "AMBI_MAC_WGPU=0", "MOCK_MISSING_ACCESSKIT=1", "MOCK_GPU_SKIP=1")
		if rc != 1 || !strings.Contains(out, "unexpected skip in native ./internal/gpu ./internal/gpu/metalnative") {
			t.Fatalf("rc=%d out=%q", rc, out)
		}
	})

	const helloPass = "    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestHelloInWindow (0.02s)\n"
	const idlePass = "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n"
	const onfPass = "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)\n    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)\n"

	t.Run("layered_idle_file_gating", func(t *testing.T) {
		t.Parallel()
		repo := makeRepo(t, true, "idle_window_test.go")
		if rc, out, _ := runIn(t, repo, false, "AMBI_WGPU_LIB="+bin, "MOCK_MISSING_ACCESSKIT=1", "MOCK_E2E_LOG="+helloPass); rc != 1 || !strings.Contains(out, "missing TestIdleWindowZeroFrameAndZeroAlloc/inline subtest result") {
			t.Fatalf("idle missing rc=%d out=%q", rc, out)
		}
		if rc, out, _ := runIn(t, repo, false, "AMBI_WGPU_LIB="+bin, "MOCK_MISSING_ACCESSKIT=1", "MOCK_E2E_LOG="+helloPass+idlePass); rc != 0 {
			t.Fatalf("idle pass rc=%d out=%q", rc, out)
		}
		idleSkip := helloPass +
			"    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n" +
			"    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n" +
			"    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n"
		if rc, out, _ := runIn(t, repo, false, "AMBI_WGPU_LIB="+bin, "MOCK_MISSING_ACCESSKIT=1", "MOCK_E2E_LOG="+idleSkip); rc != 2 {
			t.Fatalf("idle skip rc=%d want 2 out=%q", rc, out)
		}
	})

	t.Run("layered_onf_file_gating", func(t *testing.T) {
		t.Parallel()
		repo := makeRepo(t, true, "on_next_frame_test.go")
		if rc, out, _ := runIn(t, repo, false, "AMBI_WGPU_LIB="+bin, "MOCK_MISSING_ACCESSKIT=1", "MOCK_E2E_LOG="+helloPass); rc != 1 || !strings.Contains(out, "missing TestOnNextFrameInWindow/inline subtest result") {
			t.Fatalf("onf missing rc=%d out=%q", rc, out)
		}
		if rc, out, _ := runIn(t, repo, false, "AMBI_WGPU_LIB="+bin, "MOCK_MISSING_ACCESSKIT=1", "MOCK_E2E_LOG="+helloPass+onfPass); rc != 0 {
			t.Fatalf("onf pass rc=%d out=%q", rc, out)
		}
		onfSkip := helloPass +
			"    --- SKIP: TestOnNextFrameInWindow/inline (0.01s)\n" +
			"    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)\n"
		if rc, out, _ := runIn(t, repo, false, "AMBI_WGPU_LIB="+bin, "MOCK_MISSING_ACCESSKIT=1", "MOCK_E2E_LOG="+onfSkip); rc != 2 {
			t.Fatalf("onf skip rc=%d want 2 out=%q", rc, out)
		}
	})

	t.Run("scope_invalid_fails_closed", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run(t, "AMBI_MAC_GUI_SCOPE=bogus", "AMBI_WGPU_LIB="+bin)
		if rc != 1 || !strings.Contains(out, "AMBI_MAC_GUI_SCOPE must be all, hidden, or visible") || calls != "" {
			t.Fatalf("invalid scope rc=%d out=%q calls=%q", rc, out, calls)
		}
	})

	t.Run("scope_all_isolates_outer_gui_scope", func(t *testing.T) {
		t.Parallel()
		for _, scopeEnv := range []string{"", "all"} {
			extra := []string{
				"AMBI_WGPU_LIB=" + bin,
				"AMBI_ACCESSKIT_LIB=" + bin,
				"AMBI_GUI_TEST_SCOPE=hidden",
			}
			if scopeEnv != "" {
				extra = append(extra, "AMBI_MAC_GUI_SCOPE="+scopeEnv)
			}
			rc, out, calls := run(t, extra...)
			if rc != 0 {
				t.Fatalf("scope=%q rc=%d out=%q calls=%q", scopeEnv, rc, out, calls)
			}
			for _, want := range []string{
				"scope=<unset> args=test -count=1 -v ./internal/gpu/...",
				"darwin-bin wgpu=" + resolvedBin + " backend=<unset> ak=<unset> scope=<unset> args=-test.v -test.skip",
				"ak=<unset> scope=<unset> args=test -tags ambi_metrics -count=1 ./internal/platform/darwin -run ^(TestAXExternalEventNotification|TestGUIAXExternalEventNotification)$",
				"darwin-bin wgpu=" + resolvedBin + " backend=<unset> ak=1 scope=<unset> args=-test.v -test.run",
				"ak=1 scope=<unset> args=test -tags ambi_metrics -count=1 ./internal/platform/darwin -run ^TestAccessKitExternalEventNotification$",
				"scope=<unset> args=test -count=1 -v ./e2e/",
			} {
				if !strings.Contains(calls, want) {
					t.Fatalf("scope=%q missing %q:\n%s", scopeEnv, want, calls)
				}
			}
			if strings.Contains(calls, "scope=hidden") || strings.Contains(calls, "scope=visible") {
				t.Fatalf("scope=%q leaked outer AMBI_GUI_TEST_SCOPE:\n%s", scopeEnv, calls)
			}
		}
	})

	t.Run("scope_hidden_runs_gpu_darwin_metrics_without_e2e", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run(t,
			"AMBI_MAC_GUI_SCOPE=hidden",
			"AMBI_GUI_TEST_SCOPE=visible",
			"AMBI_WGPU_LIB="+bin,
			"AMBI_ACCESSKIT_LIB="+bin,
		)
		if rc != 0 {
			t.Fatalf("hidden scope rc=%d out=%q calls=%q", rc, out, calls)
		}
		for _, want := range []string{
			"scope=hidden args=test -count=1 -v ./internal/gpu/...",
			"darwin-bin wgpu=" + resolvedBin + " backend=<unset> ak=<unset> scope=hidden args=-test.v -test.skip",
			"ak=<unset> scope=hidden args=test -tags ambi_metrics -count=1 ./internal/platform/darwin -run ^(TestAXExternalEventNotification|TestGUIAXExternalEventNotification)$",
			"darwin-bin wgpu=" + resolvedBin + " backend=<unset> ak=1 scope=hidden args=-test.v -test.run",
			"ak=1 scope=hidden args=test -tags ambi_metrics -count=1 ./internal/platform/darwin -run ^TestAccessKitExternalEventNotification$",
		} {
			if !strings.Contains(calls, want) {
				t.Fatalf("hidden scope missing %q:\n%s", want, calls)
			}
		}
		if strings.Contains(calls, "./e2e/") {
			t.Fatalf("hidden scope must not run ./e2e/:\n%s", calls)
		}
	})

	t.Run("scope_visible_runs_darwin_and_e2e_without_gpu_or_metrics", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run(t,
			"AMBI_MAC_GUI_SCOPE=visible",
			"AMBI_GUI_TEST_SCOPE=hidden",
			"AMBI_WGPU_LIB="+bin,
			"AMBI_ACCESSKIT_LIB="+bin,
		)
		if rc != 0 {
			t.Fatalf("visible scope rc=%d out=%q calls=%q", rc, out, calls)
		}
		for _, want := range []string{
			"darwin-bin wgpu=" + resolvedBin + " backend=<unset> ak=<unset> scope=visible args=-test.v -test.skip",
			"darwin-bin wgpu=" + resolvedBin + " backend=<unset> ak=1 scope=visible args=-test.v -test.run",
			"scope=visible args=test -count=1 -v ./e2e/",
		} {
			if !strings.Contains(calls, want) {
				t.Fatalf("visible scope missing %q:\n%s", want, calls)
			}
		}
		for _, forbidden := range []string{"./internal/gpu/...", "ambi_metrics"} {
			if strings.Contains(calls, forbidden) {
				t.Fatalf("visible scope must not run %q:\n%s", forbidden, calls)
			}
		}
	})

	t.Run("scope_split_with_native_metal_zero_wgpu", func(t *testing.T) {
		t.Parallel()
		rcH, outH, callsH := run(t,
			"AMBI_MAC_WGPU=0",
			"AMBI_MAC_GUI_SCOPE=hidden",
			"MOCK_MISSING_WGPU=1",
			"MOCK_MISSING_ACCESSKIT=1",
		)
		if rcH != 0 {
			t.Fatalf("native hidden rc=%d out=%q calls=%q", rcH, outH, callsH)
		}
		if !strings.Contains(callsH, "./internal/gpu ./internal/gpu/metalnative") ||
			!strings.Contains(callsH, "scope=hidden args=test -tags ambi_metrics,ambi_metal_native") ||
			strings.Contains(callsH, "./e2e/") {
			t.Fatalf("native hidden calls unexpected:\n%s", callsH)
		}

		rcV, outV, callsV := run(t,
			"AMBI_MAC_WGPU=0",
			"AMBI_MAC_GUI_SCOPE=visible",
			"MOCK_MISSING_WGPU=1",
			"MOCK_MISSING_ACCESSKIT=1",
		)
		if rcV != 0 {
			t.Fatalf("native visible rc=%d out=%q calls=%q", rcV, outV, callsV)
		}
		if strings.Contains(callsV, "./internal/gpu/metalnative") ||
			strings.Contains(callsV, "ambi_metrics") ||
			!strings.Contains(callsV, "scope=visible args=test -tags ambi_metal_native -count=1 -v ./e2e/") {
			t.Fatalf("native visible calls unexpected:\n%s", callsV)
		}
	})
}
