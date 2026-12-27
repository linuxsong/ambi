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
	scriptSrc, err := os.ReadFile(filepath.Join("..", "..", "..", "scripts", "verify-notify.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Fixture repository with ./ui present exercises the full JSON validation logic.
	repoWithUI := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoWithUI, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoWithUI, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoWithUI, "scripts", "verify-notify.sh"), scriptSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	// Fixture repository without ./ui, ./examples, or ./internal/loads skips cleanly.
	repoEmpty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoEmpty, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoEmpty, "scripts", "verify-notify.sh"), scriptSrc, 0o755); err != nil {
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
			cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(repoWithUI, "scripts", "verify-notify.sh"))
			cmd.Env = []string{
				"PATH=" + dir + ":" + os.Getenv("PATH"),
				"TMPDIR=" + dir,
				"_AMBI_TEST_ENV_READY=1",
				"AMBI_TEST_NOTIFY_SKIP=",
				"AMBI_TEST_NOTIFY_KNOWN=" + tc.known,
				"EVENTS=" + tc.events,
				"DRIVER=" + strconv.Itoa(tc.driver),
			}
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.want {
				t.Fatalf("verify-notify.sh: %v, want exit %d\n%s", err, tc.want, out)
			}
		})
	}
	t.Run("missing ui skips cleanly", func(t *testing.T) {
		cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(repoEmpty, "scripts", "verify-notify.sh"))
		cmd.Env = []string{
			"PATH=" + dir + ":" + os.Getenv("PATH"),
			"TMPDIR=" + dir,
			"_AMBI_TEST_ENV_READY=1",
			"AMBI_TEST_NOTIFY_SKIP=",
			"AMBI_TEST_NOTIFY_KNOWN=" + known,
		}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "./ui not present, skipped") {
			t.Fatalf("missing ui verify-notify: err=%v out=%s", err, out)
		}
	})
}

func TestMacGUIScript(t *testing.T) {
	dir := t.TempDir()
	bin := writeScript(t, dir, "native", `ak="${AMBI_ACCESSKIT-<unset>}"
if [ "$1" = "-test.list" ]; then echo TestGUIAccessKitSmoke; fi
if [ "$1" = "-test.skip" ] || [ "$2" = "-test.skip" ]; then
  echo "test-skip:$ak" >> "$CALL_LOG"
fi
if [ "$1" = "-test.run" ] || [ "$2" = "-test.run" ]; then
  echo "test-run:$ak" >> "$CALL_LOG"
fi
if [ "$MODE" = "$1" ] || [ "$MODE" = "$2" ]; then
  echo "panic: unexpected" >&2
  exit 2
fi
`)
	writeScript(t, dir, "go", `ak="${AMBI_ACCESSKIT-<unset>}"
if [ "$1" = "run" ]; then
  if [ "$3" = "install" ]; then
    echo "install:$*" >> "$CALL_LOG"
    echo "unexpected install invocation: $*" >&2
    exit 1
  fi
  if [ "$OMIT_ACCESSKIT" = "1" ]; then
    case "$*" in
      *accesskit*) exit 1 ;;
    esac
  fi
  echo "$NATIVE"
  exit 0
elif [ "$2" = "-c" ]; then
  cp "$NATIVE" "$4"
elif [ "$2" = "-tags" ] && [ "$3" = "ambi_metrics" ]; then
  case "$7" in
    *TestAccessKitExternalEventNotification*)
      echo "ambi_metrics_accesskit:$ak" >> "$CALL_LOG"
      if [ "$MODE" = "ambi-metrics-fail" ]; then
        echo "panic: accesskit ambi_metrics test crashed" >&2
        exit 2
      fi
      ;;
    *)
      echo "ambi_metrics_native:$ak" >> "$CALL_LOG"
      if [ "$MODE" = "native-ambi-metrics-fail" ]; then
        echo "panic: native ambi_metrics test crashed" >&2
        exit 2
      fi
      ;;
  esac
elif [ "$4" = "./e2e/" ]; then
  echo "e2e:$ak" >> "$CALL_LOG"
  case "$MODE" in
    pass|accesskit-missing|outer-env-isolated|ambi-metrics-fail|native-ambi-metrics-fail)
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
		mode                string
		want                int
		omitAccessKit       bool
		invalidAccessKitEnv bool
		outerAK             string
		wantTestSkip        bool
		wantTestRun         bool
		wantNativeMetrics   bool
		wantAccessKitMetric bool
		wantE2E             bool
	}{
		{mode: "pass", want: 0, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "accesskit-missing", want: 0, omitAccessKit: true, wantTestSkip: true, wantNativeMetrics: true, wantE2E: true},
		{mode: "invalid-accesskit-env", want: 1, invalidAccessKitEnv: true},
		{mode: "outer-env-isolated", want: 0, outerAK: "1", wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "native-ambi-metrics-fail", want: 1, wantTestSkip: true, wantNativeMetrics: true},
		{mode: "ambi-metrics-fail", want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true},
		{mode: "idle", want: 2, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "onnextframe-skip", want: 2, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "onnextframe-missing", want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "-test.list", want: 1},
		{mode: "-test.skip", want: 1, wantTestSkip: true},
		{mode: "-test.run", want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true},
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
			if tc.outerAK != "" {
				env = append(env, "AMBI_ACCESSKIT="+tc.outerAK)
			}
			switch {
			case tc.omitAccessKit:
				env = append(env, "OMIT_ACCESSKIT=1", "AMBI_AUTO_FETCH=1")
			case tc.invalidAccessKitEnv:
				env = append(env, "AMBI_ACCESSKIT_LIB="+filepath.Join(dir, "does-not-exist.dylib"))
			default:
				env = append(env, "AMBI_ACCESSKIT_LIB="+bin)
			}
			runGateScript(t, dir, "mac-gui-check.sh", tc.want, env...)
			raw, _ := os.ReadFile(callLog)
			calls := string(raw)
			check := func(entry string, want bool) {
				t.Helper()
				if got := strings.Contains(calls, entry); got != want {
					t.Errorf("mode=%s %q present=%v, want %v (calls=%q)", tc.mode, entry, got, want, calls)
				}
			}
			check("test-skip:<unset>", tc.wantTestSkip)
			check("ambi_metrics_native:<unset>", tc.wantNativeMetrics)
			check("e2e:<unset>", tc.wantE2E)
			check("test-run:1", tc.wantTestRun)
			check("ambi_metrics_accesskit:1", tc.wantAccessKitMetric)
			if strings.Contains(calls, "test-skip:1") || strings.Contains(calls, "ambi_metrics_native:1") || strings.Contains(calls, "e2e:1") {
				t.Errorf("mode=%s leaked AMBI_ACCESSKIT=1 into default flow (calls=%q)", tc.mode, calls)
			}
			if strings.Contains(calls, "install:") {
				t.Errorf("mode=%s unexpectedly invoked ambi-dependencies install (calls=%q)", tc.mode, calls)
			}
		})
	}
}
