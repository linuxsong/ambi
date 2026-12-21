//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Run the real gate with a stub go driver, without building or opening windows.
func runGateScript(t *testing.T, dir, script string, want int, env ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join("..", "..", "..", "scripts", script))
	cmd.Env = append([]string{"PATH=" + dir + ":" + os.Getenv("PATH"), "TMPDIR=" + dir}, env...)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
		t.Fatalf("%s: %v, want exit %d\n%s", script, err, want, out)
	}
}

func TestVerifyNotifyScript(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "go", `if [ "$2" = "-json" ]; then
  printf '%s' "$EVENTS"
  exit "$DRIVER"
fi
`)
	known := filepath.Join(dir, "known")
	if err := os.WriteFile(known, []byte("TestKnown\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const passed = `{"Action":"run","Package":"github.com/linuxsong/ambi/ui","Test":"TestOK"}
{"Action":"pass","Package":"github.com/linuxsong/ambi/ui","Test":"TestOK"}
`
	const failed = `{"Action":"run","Package":"github.com/linuxsong/ambi/ui","Test":"TestKnown"}
{"Action":"fail","Package":"github.com/linuxsong/ambi/ui","Test":"TestKnown"}
`
	const running = `{"Action":"run","Package":"github.com/linuxsong/ambi/ui","Test":"TestMore"}
`
	const skipped = `{"Action":"skip","Package":"github.com/linuxsong/ambi/ui","Test":"TestMore"}
`
	const panicLine = `{"Action":"output","Package":"github.com/linuxsong/ambi/ui","Output":"panic: unexpected\n"}
`
	const pkgFail = `{"Action":"fail","Package":"github.com/linuxsong/ambi/ui"}`
	const pkgPass = `{"Action":"pass","Package":"github.com/linuxsong/ambi/ui"}`
	for _, tc := range []struct {
		name, events, known string
		driver, want        int
	}{
		{"expected failure", passed + failed + running + skipped + pkgFail, known, 1, 0},
		{"empty list", passed + pkgPass, os.DevNull, 0, 0},
		{"driver crash", passed + failed + pkgFail, known, 2, 1},
		{"driver mismatch", passed + failed + pkgFail, known, 0, 1},
		{"missing package result", passed + failed, known, 1, 1},
		{"package mismatch", passed + failed + pkgPass, known, 1, 1},
		{"unfinished test", passed + failed + running + pkgFail, known, 1, 1},
		{"panic", passed + failed + panicLine + pkgFail, known, 1, 1},
		{"no passes", failed + pkgFail, known, 1, 1},
		{"stale list", passed + pkgPass, known, 0, 1},
		{"new failure", passed + failed + pkgFail, os.DevNull, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runGateScript(t, dir, "verify-notify.sh", tc.want, "_AMBI_TEST_ENV_READY=1",
				"AMBI_TEST_NOTIFY_SKIP=", "AMBI_TEST_NOTIFY_KNOWN="+tc.known,
				"EVENTS="+tc.events, "DRIVER="+strconv.Itoa(tc.driver))
		})
	}
}

func TestMacGUIScript(t *testing.T) {
	dir := t.TempDir()
	bin := writeScript(t, dir, "native", `if [ "$1" = "-test.list" ]; then echo TestGUIAccessKitSmoke; fi
if [ "$1" = "-test.run" ] || [ "$2" = "-test.run" ]; then
  echo "test-run" >> "$CALL_LOG"
fi
if [ "$MODE" = "$1" ] || [ "$MODE" = "$2" ]; then
  echo "panic: unexpected" >&2
  exit 2
fi
`)
	writeScript(t, dir, "go", `if [ "$1" = "run" ]; then
  if [ "$MODE" = "accesskit-missing" ]; then
    exit 1
  fi
  exit 0
elif [ "$2" = "-c" ]; then
  cp "$NATIVE" "$4"
elif [ "$2" = "-tags" ] && [ "$3" = "ambi_metrics" ]; then
  echo "ambi_metrics" >> "$CALL_LOG"
  if [ "$MODE" = "ambi-metrics-fail" ]; then
    echo "panic: ambi_metrics test crashed" >&2
    exit 2
  fi
elif [ "$4" = "./e2e/" ]; then
  if [ "${AMBI_ACCESSKIT:-}" = "0" ]; then
    echo "unexpected AMBI_ACCESSKIT=0 for ./e2e/" >&2
    exit 1
  fi
  case "$MODE" in
    pass|accesskit-missing|ambi-metrics-fail)
      echo "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)"
      echo "    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)"
      ;;
    idle)
      echo "--- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/idle"
      echo "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)"
      echo "    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)"
      ;;
    onnextframe-skip)
      echo "    --- SKIP: TestOnNextFrameInWindow/inline (0.01s)"
      echo "    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)"
      echo "--- PASS: TestOnNextFrameInWindow (0.02s)"
      ;;
    onnextframe-missing)
      echo "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)"
      echo "    --- PASS: TestOnNextFrameInWindow (0.01s)"
      ;;
  esac
fi
`)
	for _, tc := range []struct {
		mode            string
		want            int
		omitAccessKit   bool
		wantTestRun     bool
		wantAmbiMetrics bool
	}{
		{mode: "pass", want: 0, wantTestRun: true, wantAmbiMetrics: true},
		{mode: "accesskit-missing", want: 2, omitAccessKit: true, wantTestRun: false, wantAmbiMetrics: false},
		{mode: "ambi-metrics-fail", want: 1, wantTestRun: true, wantAmbiMetrics: true},
		{mode: "idle", want: 2, wantTestRun: true, wantAmbiMetrics: true},
		{mode: "onnextframe-skip", want: 2, wantTestRun: true, wantAmbiMetrics: true},
		{mode: "onnextframe-missing", want: 1, wantTestRun: true, wantAmbiMetrics: true},
		{mode: "-test.list", want: 1},
		{mode: "-test.skip", want: 1},
		{mode: "-test.run", want: 1, wantTestRun: true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			callLog := filepath.Join(t.TempDir(), "calls.log")
			env := []string{
				"AMBI_WGPU_LIB=" + bin,
				"AMBI_MAC_GUI_FORCE_E2E=1",
				"NATIVE=" + bin,
				"MODE=" + tc.mode,
				"CALL_LOG=" + callLog,
			}
			if tc.omitAccessKit {
				env = append(env, "AMBI_AUTO_FETCH=")
			} else {
				env = append(env, "AMBI_ACCESSKIT_LIB="+bin)
			}
			runGateScript(t, dir, "mac-gui-check.sh", tc.want, env...)
			raw, _ := os.ReadFile(callLog)
			calls := string(raw)
			if got := strings.Contains(calls, "test-run"); got != tc.wantTestRun {
				t.Fatalf("mode=%s test-run invoked=%v, want %v (calls=%q)", tc.mode, got, tc.wantTestRun, calls)
			}
			if got := strings.Contains(calls, "ambi_metrics"); got != tc.wantAmbiMetrics {
				t.Fatalf("mode=%s ambi_metrics invoked=%v, want %v (calls=%q)", tc.mode, got, tc.wantAmbiMetrics, calls)
			}
		})
	}
}
