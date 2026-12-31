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
echo "darwin-bin wgpu=${AMBI_WGPU_LIB-<unset>} backend=${AMBI_GPU_TEST_BACKEND-<unset>} args=$*" >> "$CALL_LOG"
`
	if err := os.WriteFile(bin, []byte(nativeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	goScript := `#!/usr/bin/env bash
set -euo pipefail
echo "go wgpu=${AMBI_WGPU_LIB-<unset>} backend=${AMBI_GPU_TEST_BACKEND-<unset>} args=$*" >> "$CALL_LOG"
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
      echo "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)"
      echo "    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)"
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
	scriptPath := filepath.Join(repoRoot, "scripts", "mac-gui-check.sh")

	run := func(extraEnv ...string) (int, string, string) {
		t.Helper()
		callLog := filepath.Join(t.TempDir(), "calls.log")
		cmd := exec.CommandContext(t.Context(), "bash", scriptPath)
		cmd.Dir = repoRoot
		env := make([]string, 0, len(os.Environ())+len(extraEnv)+6)
		for _, e := range os.Environ() {
			if strings.HasPrefix(e, "AMBI_WGPU_LIB=") ||
				strings.HasPrefix(e, "AMBI_ACCESSKIT_LIB=") ||
				strings.HasPrefix(e, "AMBI_GPU_TEST_BACKEND=") ||
				strings.HasPrefix(e, "AMBI_MAC_WGPU=") {
				continue
			}
			env = append(env, e)
		}
		env = append(env,
			"PATH="+dir+":"+os.Getenv("PATH"),
			"NATIVE="+bin,
			"CALL_LOG="+callLog,
			"AMBI_MAC_GUI_FORCE_E2E=1",
		)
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

	t.Run("invalid_value", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run("AMBI_MAC_WGPU=2")
		if rc != 1 || !strings.Contains(out, "AMBI_MAC_WGPU must be 0 or 1") || calls != "" {
			t.Fatalf("rc=%d out=%q calls=%q", rc, out, calls)
		}
	})

	t.Run("default_missing_wgpu_exits_2", func(t *testing.T) {
		t.Parallel()
		rc, out, _ := run("AMBI_MAC_WGPU=", "MOCK_MISSING_WGPU=1", "MOCK_MISSING_ACCESSKIT=1", "AMBI_GPU_TEST_BACKEND=native")
		if rc != 2 || !strings.Contains(out, "missing verified wgpu-native library") {
			t.Fatalf("rc=%d out=%q", rc, out)
		}
	})

	t.Run("default_isolates_outer_backend_env", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run("AMBI_WGPU_LIB="+bin, "AMBI_GPU_TEST_BACKEND=native", "MOCK_MISSING_ACCESSKIT=1")
		if rc != 0 {
			t.Fatalf("rc=%d out=%q calls=%q", rc, out, calls)
		}
		if strings.Contains(calls, "backend=native") || strings.Contains(calls, "ambi_metal_native") {
			t.Fatalf("default mode leaked native backend or tag:\n%s", calls)
		}
	})

	t.Run("zero_wgpu_uses_native_metal", func(t *testing.T) {
		t.Parallel()
		rc, out, calls := run(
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
			"/wgpu-disabled.dylib backend=native args=test -tags ambi_metal_native -count=1 -v -skip ",
			"./internal/gpu ./internal/gpu/metalnative",
			"/wgpu-disabled.dylib backend=native args=test -tags ambi_metal_native -c -o ",
			"TestWebViewSyncProbe",
			"TestGUIMetalLayerColorSpacePreservedAcrossGPUBackends$/^wgpunative$",
			"TestGUITrayPanel$/^GPURenderAndReopenLatencyAndHiddenZeroFrames$",
			"/wgpu-disabled.dylib backend=native args=test -tags ambi_metrics,ambi_metal_native -count=1 ./internal/platform/darwin",
			"/wgpu-disabled.dylib backend=native args=test -tags ambi_metal_native -count=1 -v ./e2e/",
		} {
			if !strings.Contains(calls, want) {
				t.Fatalf("AMBI_MAC_WGPU=0 calls missing %q:\n%s", want, calls)
			}
		}
	})

	t.Run("zero_wgpu_rejects_any_gpu_skip", func(t *testing.T) {
		t.Parallel()
		rc, out, _ := run("AMBI_MAC_WGPU=0", "MOCK_MISSING_ACCESSKIT=1", "MOCK_GPU_SKIP=1")
		if rc != 1 || !strings.Contains(out, "unexpected skip in native ./internal/gpu ./internal/gpu/metalnative") {
			t.Fatalf("rc=%d out=%q", rc, out)
		}
	})
}
