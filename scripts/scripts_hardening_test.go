//go:build unix

package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestCheckNoGPUSkip(t *testing.T) {
	dir := t.TempDir()
	runCheck := func(args ...string) (int, string) {
		cmd := exec.Command("bash", append([]string{"check-no-gpu-skip.sh"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			if cmd.ProcessState == nil {
				t.Fatalf("check-no-gpu-skip failed to start: %v", err)
			}
			return cmd.ProcessState.ExitCode(), string(out)
		}
		return 0, string(out)
	}

	if rc, _ := runCheck(); rc != 2 {
		t.Fatalf("missing arg rc=%d, want 2", rc)
	}
	if rc, _ := runCheck(filepath.Join(dir, "does-not-exist.log")); rc != 2 {
		t.Fatalf("missing file rc=%d, want 2", rc)
	}
	if rc, _ := runCheck(dir); rc != 2 {
		t.Fatalf("directory arg rc=%d, want 2", rc)
	}

	cleanLog := filepath.Join(dir, "clean.log")
	cleanBody := strings.Join([]string{
		"=== RUN   TestRenderQuads",
		"    render_test.go:100: adapter \"lavapipe\" backend 1 software true",
		"stderr: simulated negative test gpu unavailable: expected",
		"--- PASS: TestRenderQuads (0.10s)",
	}, "\n") + "\n"
	if err := os.WriteFile(cleanLog, []byte(cleanBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc, out := runCheck(cleanLog); rc != 0 {
		t.Fatalf("clean log rc=%d, want 0\n%s", rc, out)
	}

	badPhrases := []string{
		"gpu unavailable: no GPU adapter",
		"no usable GPU adapter",
		"library not found",
		"no GPU renderer",
		"real wgpu-native renderer unavailable",
		"GPU backend unavailable",
		"GPU backend unavailable on this target",
		"wgpu-native unavailable (run scripts/fetch-wgpu.sh)",
		"wgpu-native not installed",
		"no GPU adapter",
		"CAMetalLayer unavailable",
		"QuartzCore: dlopen failed",
		"no surface texture acquired",
		"Metal framework unavailable",
		"no Metal GPU device available",
		"failed to create Metal command queue",
		"no Vulkan adapter for the X11 surface",
		"D3D11 unavailable: no adapter",
		"no D3D11 adapter",
	}
	for i, phrase := range badPhrases {
		logPath := filepath.Join(dir, fmt.Sprintf("bad-%d.log", i))
		content := fmt.Sprintf("    render_test.go:%d: %s\n", 10+i, phrase)
		if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if rc, out := runCheck(logPath); rc != 1 {
			t.Fatalf("phrase %q rc=%d, want 1\n%s", phrase, rc, out)
		}
	}
}

func TestMacGUICheckSkipOrderingAndGPULogGuards(t *testing.T) {
	dir := t.TempDir()
	nativeBin := filepath.Join(dir, "native")
	nativeScript := `#!/usr/bin/env bash
if [[ $1 == -test.list ]]; then
  echo TestGUIAccessKitSmoke
  exit 0
fi
if [[ $1 == -test.v && $2 == -test.skip ]]; then
  printf '%s' "${DARWIN_LOG:-}"
fi
exit 0
`
	if err := os.WriteFile(nativeBin, []byte(nativeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	goStub := filepath.Join(dir, "go")
	goScript := `#!/usr/bin/env bash
if [[ $2 == -c ]]; then
  cp "$NATIVE" "$4"
  exit 0
fi
if [[ $4 == ./internal/gpu/... ]]; then
  printf '%s' "${GPU_LOG:-}"
  exit 0
fi
if [[ $4 == ./e2e/ ]]; then
  printf '%s' "${E2E_LOG:-}"
  exit 0
fi
exit 0
`
	if err := os.WriteFile(goStub, []byte(goScript), 0o755); err != nil {
		t.Fatal(err)
	}

	const helloPass = "    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestHelloInWindow (0.02s)\n"
	const idlePass = "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.03s)\n"
	const onfPass = "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)\n    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)\n--- PASS: TestOnNextFrameInWindow (0.02s)\n"

	scriptFiles := map[string][]byte{}
	for _, rel := range []string{"mac-gui-check.sh", "lib/native-deps.sh", "check-no-gpu-skip.sh"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		scriptFiles[rel] = data
	}

	makeFixtureRepo := func(t *testing.T, e2eFiles ...string) string {
		t.Helper()
		repo := t.TempDir()
		for _, sub := range []string{"scripts/lib", "internal/platform/darwin", "e2e"} {
			if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(sub)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for rel, data := range scriptFiles {
			if err := os.WriteFile(filepath.Join(repo, "scripts", filepath.FromSlash(rel)), data, 0o755); err != nil {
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

	cases := []struct {
		name      string
		e2eFiles  []string
		gpuLog    string
		darwinLog string
		e2eLog    string
		wantRC    int
		wantSub   string
	}{
		{
			name:     "unknown_e2e_skip_not_downgraded_by_idle_attention",
			e2eFiles: []string{"idle_window_test.go", "on_next_frame_test.go"},
			e2eLog:   helloPass + "--- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/idle\n--- SKIP: TestUnknownThing (0.01s)\n" + onfPass,
			wantRC:   1,
			wantSub:  "unexpected skip in ./e2e/",
		},
		{
			name:     "allowed_e2e_skips_without_padding_or_duration",
			e2eFiles: []string{"on_next_frame_test.go"},
			e2eLog:   helloPass + "--- SKIP: TestLoadSmoke\n--- SKIP: TestInjectPointer/scroll\n" + onfPass,
			wantRC:   0,
		},
		{
			name:   "hello_only_without_idle_or_onf_files_passes",
			e2eLog: helloPass,
			wantRC: 0,
		},
		{
			name:    "hello_missing_subtest_fails",
			e2eLog:  "    --- PASS: TestHelloInWindow/agent (0.01s)\n",
			wantRC:  1,
			wantSub: "missing TestHelloInWindow/default-cold-start PASS result",
		},
		{
			name:     "hello_skip_fails_and_not_downgraded",
			e2eFiles: []string{"idle_window_test.go"},
			e2eLog:   "    --- SKIP: TestHelloInWindow/agent (0.00s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n",
			wantRC:   1,
			wantSub:  "unexpected skip in ./e2e/",
		},
		{
			name:    "idle_skip_without_idle_file_fails",
			e2eLog:  helloPass + "    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n",
			wantRC:  1,
			wantSub: "unexpected skip in ./e2e/",
		},
		{
			name:    "onf_skip_without_onf_file_fails",
			e2eLog:  helloPass + "    --- SKIP: TestOnNextFrameInWindow/inline (0.01s)\n",
			wantRC:  1,
			wantSub: "unexpected skip in ./e2e/",
		},
		{
			name:     "idle_file_present_all_pass",
			e2eFiles: []string{"idle_window_test.go"},
			e2eLog:   helloPass + idlePass,
			wantRC:   0,
		},
		{
			name:     "idle_file_present_missing_subtest_fails",
			e2eFiles: []string{"idle_window_test.go"},
			e2eLog:   helloPass + "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n",
			wantRC:   1,
			wantSub:  "missing TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control subtest result",
		},
		{
			name:     "idle_file_present_skip_exits_2",
			e2eFiles: []string{"idle_window_test.go"},
			e2eLog:   helloPass + "    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n",
			wantRC:   2,
			wantSub:  "needs attention",
		},
		{
			name:     "onf_file_present_missing_subtest_fails",
			e2eFiles: []string{"on_next_frame_test.go"},
			e2eLog:   helloPass + "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)\n",
			wantRC:   1,
			wantSub:  "missing TestOnNextFrameInWindow/threaded subtest result",
		},
		{
			name:     "onf_file_present_skip_exits_2",
			e2eFiles: []string{"on_next_frame_test.go"},
			e2eLog:   helloPass + "    --- SKIP: TestOnNextFrameInWindow/inline (0.01s)\n    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)\n",
			wantRC:   2,
			wantSub:  "needs attention",
		},
		{
			name:    "unexpected_gpu_skip_fails",
			gpuLog:  "--- SKIP: TestUnexpectedGPU (0.01s)\n",
			e2eLog:  helloPass,
			wantRC:  1,
			wantSub: "unexpected skip in ./internal/gpu/...",
		},
		{
			name:    "gpu_unavailable_in_gpu_log_fails",
			gpuLog:  "    render_test.go:45: gpu unavailable: no GPU adapter\n",
			e2eLog:  helloPass,
			wantRC:  1,
			wantSub: "check-no-gpu-skip:",
		},
		{
			name:      "gpu_unavailable_in_darwin_log_fails",
			darwinLog: "    gpu_smoke_darwin_test.go:28: gpu unavailable: wgpu-native unavailable\n",
			e2eLog:    helloPass,
			wantRC:    1,
			wantSub:   "check-no-gpu-skip:",
		},
		{
			name:      "darwin_opt_in_skip_is_allowed",
			darwinLog: "--- SKIP: TestSomeOptIn (0.01s)\n",
			e2eLog:    helloPass,
			wantRC:    0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := makeFixtureRepo(t, tc.e2eFiles...)
			cmd := exec.Command("bash", filepath.Join(repo, "scripts", "mac-gui-check.sh"))
			cmd.Dir = repo
			cmd.Env = append(os.Environ(),
				"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"AMBI_WGPU_LIB="+nativeBin,
				"AMBI_ACCESSKIT_LIB="+nativeBin,
				"NATIVE="+nativeBin,
				"GPU_LOG="+tc.gpuLog,
				"DARWIN_LOG="+tc.darwinLog,
				"E2E_LOG="+tc.e2eLog,
			)
			out, err := cmd.CombinedOutput()
			gotRC := 0
			if err != nil {
				if cmd.ProcessState == nil {
					t.Fatalf("mac-gui-check failed to start: %v", err)
				}
				gotRC = cmd.ProcessState.ExitCode()
			}
			if gotRC != tc.wantRC {
				t.Fatalf("rc=%d, want %d\n%s", gotRC, tc.wantRC, out)
			}
			if tc.wantSub != "" && !strings.Contains(string(out), tc.wantSub) {
				t.Fatalf("output missing %q:\n%s", tc.wantSub, out)
			}
		})
	}
}

func TestProfileSelfcheck(t *testing.T) {
	manifestData, err := os.ReadFile(filepath.Join("..", "internal", "cmd", "ambi-test", "manifest.go"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`DefaultBenchstat\s*=\s*"([^"]+)"`)
	m := re.FindStringSubmatch(string(manifestData))
	if m == nil {
		t.Fatal("DefaultBenchstat not found in manifest.go")
	}
	wantBenchstat := m[1]
	scriptData, err := os.ReadFile("profile-selfcheck.sh")
	if err != nil {
		t.Fatal(err)
	}
	assignRe := regexp.MustCompile(`(?m)^benchstat_cmd_str=\$\{AMBI_TEST_BENCHSTAT:-` + regexp.QuoteMeta(wantBenchstat) + `\}$`)
	if !assignRe.Match(scriptData) {
		t.Fatalf("profile-selfcheck.sh assignment does not pin DefaultBenchstat %q", wantBenchstat)
	}

	// Build a temporary repo fixture so the script runs past the examples/hello and core/profile_on.go early exit.
	repo := t.TempDir()
	for _, d := range []string{"scripts", "examples/hello", "core", "ui"} {
		if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "core", "profile_on.go"), []byte("//go:build ambi_metrics\n\npackage core\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "scripts", "profile-selfcheck.sh"), scriptData, 0o755); err != nil {
		t.Fatal(err)
	}

	commonSyms := []string{
		"ui.nextPresentationSubmitSeq",
		"gpu.(*renderPresentationGuard).",
	}
	metricsOnlySyms := []string{
		"ui.(*profileSession).writeFrame",
		"ui.appendStartupInfo",
		"ui.idleProbeNotePresentReceipt",
		"ui.appendInputMetrics",
	}
	if runtime.GOOS == "darwin" {
		commonSyms = append(commonSyms,
			"darwin.(*presentSlotPool)",
			"darwin.(*layerBinder)",
			"darwin.ensureMetalLayerSlots",
			"darwin.metalMediaClock",
		)
		if runtime.GOARCH == "arm64" {
			metricsOnlySyms = append(metricsOnlySyms, "runlooptrace.InterceptSendEvent")
		}
	}
	defaultNM := strings.Join(commonSyms, "\n") + "\n"
	metricsNM := strings.Join(append(commonSyms, metricsOnlySyms...), "\n") + "\n"

	stubBin := t.TempDir()
	goStub := filepath.Join(stubBin, "go")
	goScript := `#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  build)
    out=""
    prev=""
    for a in "$@"; do
      if [[ $prev == -o ]]; then out=$a; fi
      prev=$a
    done
    : >"$out"
    ;;
  tool)
    if [[ ${2:-} == nm ]]; then
      if [[ ${3:-} == *.metrics ]]; then
        printf '%s' "$MOCK_NM_METRICS"
      else
        printf '%s' "$MOCK_NM_DEFAULT"
      fi
    fi
    ;;
  test)
    if [[ ${MOCK_FAIL_ON_GO_TEST:-0} == 1 ]]; then
      echo "unexpected go test invocation before threshold validation" >&2
      exit 99
    fi
    out=""
    prev=""
    for a in "$@"; do
      if [[ $prev == -o ]]; then out=$a; fi
      prev=$a
    done
    cat >"$out" <<'EOF'
#!/usr/bin/env bash
if [[ $* == *BenchmarkProfileOverhead* ]]; then
  echo "BenchmarkProfileOverhead-8    30    1000 ns/op    0 B/op    0 allocs/op"
else
  echo "BenchmarkProfileRecording-8    1000    50 ns/op    0 B/op    ${MOCK_REC_ALLOCS:-0} allocs/op"
fi
EOF
    chmod +x "$out"
    ;;
  run)
    if [[ ${MOCK_BENCHSTAT_FAIL:-0} == 1 ]]; then
      echo "benchstat failed" >&2
      exit 1
    fi
    printf '%s' "$MOCK_BENCHSTAT_OUT"
    ;;
esac
`
	if err := os.WriteFile(goStub, []byte(goScript), 0o755); err != nil {
		t.Fatal(err)
	}

	makeBenchstat := func(secRow string) string {
		return strings.Join([]string{
			"goos: " + runtime.GOOS,
			"goarch: " + runtime.GOARCH,
			"pkg: github.com/linuxsong/ambi/ui",
			"                   │   default    │                metrics                │",
			"                   │    sec/op    │    sec/op      vs base                │",
			secRow,
			"geomean              1.000m         1.020m        +2.00%",
			"",
			"                   │   default    │                metrics                │",
			"                   │     B/op     │     B/op       vs base                │",
			"ProfileOverhead-8     0.000 ± 0%     0.000 ± 0%  +99.00% (p=0.001 n=10)",
		}, "\n") + "\n"
	}

	cases := []struct {
		name          string
		benchstatOut  string
		benchstatFail bool
		recAllocs     string
		maxPct        string
		failOnGoTest  bool
		wantRC        int
		wantSub       string
	}{
		{
			name:         "pass_with_footnote_under_threshold",
			benchstatOut: makeBenchstat("ProfileOverhead-8    1.000m ± 1%    1.021m ± 1%  +2.11%¹ (p=0.023 n=10)"),
			recAllocs:    "0",
			wantRC:       0,
		},
		{
			name:         "pass_unsigned_zero_percent",
			benchstatOut: makeBenchstat("ProfileOverhead-8    1.000m ± 1%    1.000m ± 1%  0.00% (p=0.010 n=10)"),
			recAllocs:    "0",
			wantRC:       0,
		},
		{
			name:         "fail_over_threshold_with_spaced_footnote",
			benchstatOut: makeBenchstat("ProfileOverhead-8    1.000m ± 1%    1.125m ± 1%  +12.50% ² (p=0.001 n=10)"),
			recAllocs:    "0",
			wantRC:       1,
			wantSub:      "exceeds limit +10.0%",
		},
		{
			name:         "fail_inconclusive_delta",
			benchstatOut: makeBenchstat("ProfileOverhead-8    1.000m ± 1%    1.010m ± 1%  ? (p=0.020 n=3)"),
			recAllocs:    "0",
			wantRC:       1,
			wantSub:      "inconclusive benchstat delta (?)",
		},
		{
			name:         "fail_unrecognized_delta_inf",
			benchstatOut: makeBenchstat("ProfileOverhead-8    1.000m ± 1%    1.010m ± 1%  +Inf% (p=0.001 n=10)"),
			recAllocs:    "0",
			wantRC:       1,
			wantSub:      "unrecognized benchstat delta '+Inf%' in row:",
		},
		{
			name:         "fail_unrecognized_delta_bogus",
			benchstatOut: makeBenchstat("ProfileOverhead-8    1.000m ± 1%    1.010m ± 1%  bogus (p=0.001 n=10)"),
			recAllocs:    "0",
			wantRC:       1,
			wantSub:      "unrecognized benchstat delta 'bogus' in row:",
		},
		{
			name:         "fail_invalid_max_pct_overflow_before_go_test",
			maxPct:       "1e999",
			failOnGoTest: true,
			wantRC:       1,
			wantSub:      "invalid AMBI_PROFILE_MAX_OVERHEAD_PCT=1e999",
		},
		{
			name:         "fail_invalid_max_pct_negative_before_go_test",
			maxPct:       "-1",
			failOnGoTest: true,
			wantRC:       1,
			wantSub:      "invalid AMBI_PROFILE_MAX_OVERHEAD_PCT=-1",
		},
		{
			name:         "fail_recording_allocs_nonzero",
			benchstatOut: makeBenchstat("ProfileOverhead-8    1.000m ± 1%    1.001m ± 1%  ~ (p=0.900 n=10)"),
			recAllocs:    "1",
			wantRC:       1,
			wantSub:      "allocated 1 allocs/op",
		},
		{
			name:          "fail_benchstat_error_not_swallowed",
			benchstatFail: true,
			recAllocs:     "0",
			wantRC:        1,
			wantSub:       "benchstat failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("bash", "scripts/profile-selfcheck.sh", "1")
			cmd.Dir = repo
			env := []string{
				"PATH=" + stubBin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"MOCK_NM_DEFAULT=" + defaultNM,
				"MOCK_NM_METRICS=" + metricsNM,
				"MOCK_BENCHSTAT_OUT=" + tc.benchstatOut,
				"MOCK_REC_ALLOCS=" + tc.recAllocs,
			}
			if tc.benchstatFail {
				env = append(env, "MOCK_BENCHSTAT_FAIL=1")
			}
			if tc.maxPct != "" {
				env = append(env, "AMBI_PROFILE_MAX_OVERHEAD_PCT="+tc.maxPct)
			}
			if tc.failOnGoTest {
				env = append(env, "MOCK_FAIL_ON_GO_TEST=1")
			}
			cmd.Env = append(os.Environ(), env...)
			out, err := cmd.CombinedOutput()
			gotRC := 0
			if err != nil {
				if cmd.ProcessState == nil {
					t.Fatalf("profile-selfcheck failed to start: %v", err)
				}
				gotRC = cmd.ProcessState.ExitCode()
			}
			if gotRC != tc.wantRC {
				t.Fatalf("rc=%d, want %d\n%s", gotRC, tc.wantRC, out)
			}
			if tc.wantSub != "" && !strings.Contains(string(out), tc.wantSub) {
				t.Fatalf("output missing %q:\n%s", tc.wantSub, out)
			}
		})
	}

	t.Run("skip_early_when_core_profile_on_missing", func(t *testing.T) {
		noProfileRepo := t.TempDir()
		for _, d := range []string{"scripts", "examples/hello"} {
			if err := os.MkdirAll(filepath.Join(noProfileRepo, filepath.FromSlash(d)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(noProfileRepo, "scripts", "profile-selfcheck.sh"), scriptData, 0o755); err != nil {
			t.Fatal(err)
		}
		failGoDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(failGoDir, "go"), []byte("#!/usr/bin/env bash\necho unexpected go invocation >&2\nexit 99\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "scripts/profile-selfcheck.sh", "1")
		cmd.Dir = noProfileRepo
		cmd.Env = append(os.Environ(), "PATH="+failGoDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("expected early exit 0 without core/profile_on.go, got err=%v\n%s", err, out)
		}
		if !strings.Contains(string(out), "core/profile_on.go") {
			t.Fatalf("expected skip message mentioning core/profile_on.go, got:\n%s", out)
		}
	})
}

func TestTestShRunnerHashCoversInternalDeps(t *testing.T) {
	testShBytes, err := os.ReadFile("test.sh")
	if err != nil {
		t.Fatal(err)
	}
	testSh := string(testShBytes)
	if !strings.Contains(testSh, "cat go.sum") {
		t.Fatal("scripts/test.sh runner_hash must include go.sum")
	}

	depsCmd := exec.Command("go", "list", "-deps", "./internal/cmd/ambi-test")
	depsCmd.Dir = ".."
	depsOut, err := depsCmd.Output()
	if err != nil {
		t.Fatalf("go list -deps ./internal/cmd/ambi-test: %v", err)
	}
	const prefix = "github.com/linuxsong/ambi/"
	for line := range strings.FieldsSeq(string(depsOut)) {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		rel := strings.TrimPrefix(line, prefix)
		wantGlob := rel + "/*.go"
		if !strings.Contains(testSh, wantGlob) {
			t.Fatalf("scripts/test.sh runner_hash does not cover internal dependency %s (want %q)", rel, wantGlob)
		}
	}

	// Verify empirically that changing internal/nativedeps/*.go or go.sum alters the binary hash.
	repo := t.TempDir()
	for _, d := range []string{"scripts", "internal/cmd/ambi-test", "internal/nativedeps"} {
		if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "scripts", "test.sh"), testShBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/test\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.sum"), []byte("sum-v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "internal", "cmd", "ambi-test", "main.go"), []byte("package main\nfunc main(){}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "internal", "nativedeps", "deps.go"), []byte("package nativedeps\nconst V = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stubBin := t.TempDir()
	buildLog := filepath.Join(stubBin, "build.log")
	goStub := filepath.Join(stubBin, "go")
	goScript := `#!/usr/bin/env bash
set -euo pipefail
if [[ $1 == version ]]; then
  echo "go version go1.27.3"
  exit 0
fi
if [[ $1 == build ]]; then
  out=""
  prev=""
  for a in "$@"; do
    if [[ $prev == -o ]]; then out=$a; fi
    prev=$a
  done
  printf '%s\n' "$out" >>"$MOCK_BUILD_LOG"
  printf '#!/usr/bin/env bash\nexit 0\n' >"$out"
  chmod +x "$out"
  exit 0
fi
exit 0
`
	if err := os.WriteFile(goStub, []byte(goScript), 0o755); err != nil {
		t.Fatal(err)
	}

	stateDir := t.TempDir()
	runOnce := func() string {
		if err := os.WriteFile(buildLog, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "scripts/test.sh")
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"PATH="+stubBin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"AMBI_TEST_STATE_DIR="+stateDir,
			"MOCK_BUILD_LOG="+buildLog,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("scripts/test.sh failed: %v\n%s", err, out)
		}
		raw, err := os.ReadFile(buildLog)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Base(strings.TrimSpace(string(raw)))
	}

	h1 := runOnce()
	if err := os.WriteFile(filepath.Join(repo, "internal", "nativedeps", "deps.go"), []byte("package nativedeps\nconst V = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h2 := runOnce()
	if h1 == h2 {
		t.Fatalf("modifying internal/nativedeps did not change runner hash: %s", h1)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.sum"), []byte("sum-v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h3 := runOnce()
	if h2 == h3 || h1 == h3 {
		t.Fatalf("modifying go.sum did not change runner hash: h1=%s h2=%s h3=%s", h1, h2, h3)
	}
}

func TestCachedGoToolHashCoversInternalDeps(t *testing.T) {
	scriptBytes, err := os.ReadFile(filepath.Join("lib", "cached-go-tool.sh"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(scriptBytes)
	for _, want := range []string{"recipe=v2", "go version", "go env GOOS GOARCH", "go.mod", "go.sum", `"$d"/*.go`, "internal/nativedeps", "unset GOOS GOARCH GOFLAGS", "mktemp"} {
		if !strings.Contains(script, want) {
			t.Fatalf("cached-go-tool.sh missing %s", want)
		}
	}

	// Guard: structcheck, importcheck, and ambi-test must not acquire unhashed internal deps.
	const prefix = "github.com/linuxsong/ambi/"
	allowedDeps := map[string]map[string]bool{
		"./internal/cmd/structcheck": {},
		"./internal/cmd/importcheck": {},
		"./internal/cmd/ambi-test":   {prefix + "internal/nativedeps": true},
	}
	for _, pkg := range []string{"./internal/cmd/structcheck", "./internal/cmd/importcheck", "./internal/cmd/ambi-test"} {
		self := prefix + strings.TrimPrefix(pkg, "./")
		depsCmd := exec.Command("go", "list", "-deps", pkg)
		depsCmd.Dir = ".."
		out, err := depsCmd.Output()
		if err != nil {
			t.Fatalf("go list -deps %s: %v", pkg, err)
		}
		for dep := range strings.FieldsSeq(string(out)) {
			if strings.HasPrefix(dep, prefix) && dep != self && !allowedDeps[pkg][dep] {
				t.Fatalf("%s acquired internal dependency %s not covered by cached-go-tool.sh hash", pkg, dep)
			}
		}
	}

	// Empirical check: reuse cache on unchanged inputs; clear GOOS/GOARCH/GOFLAGS on build;
	// invalidate on source, go.sum, and go version/GOOS changes; fallback uses 0700 private dir.
	repo := t.TempDir()
	for _, d := range []string{"scripts/lib", "internal/cmd/sampletool"} {
		if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "scripts", "lib", "cached-go-tool.sh"), scriptBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/tool\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.sum"), []byte("sum-v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	toolSrc := filepath.Join(repo, "internal", "cmd", "sampletool", "main.go")
	if err := os.WriteFile(toolSrc, []byte("package main\nfunc main(){}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stubBin := t.TempDir()
	buildLog := filepath.Join(stubBin, "build.log")
	goStub := filepath.Join(stubBin, "go")
	goScript := `#!/usr/bin/env bash
set -euo pipefail
if [[ $1 == version ]]; then
  echo "${MOCK_GO_VERSION:-go version go1.27.0}"
  exit 0
fi
if [[ $1 == env ]]; then
  echo "${MOCK_GO_OS:-darwin}"
  echo "${MOCK_GO_ARCH:-arm64}"
  exit 0
fi
if [[ $1 == build ]]; then
  if [[ -n ${GOOS+x} || -n ${GOARCH+x} || -n ${GOFLAGS+x} ]]; then
    echo "build inherited GOOS/GOARCH/GOFLAGS" >&2
    exit 9
  fi
  out=""
  prev=""
  for a in "$@"; do
    if [[ $prev == -o ]]; then out=$a; fi
    prev=$a
  done
  printf '%s\n' "$out" >>"$MOCK_BUILD_LOG"
  printf '#!/usr/bin/env bash\necho ran\n' >"$out"
  chmod +x "$out"
  exit 0
fi
exit 0
`
	if err := os.WriteFile(goStub, []byte(goScript), 0o755); err != nil {
		t.Fatal(err)
	}

	stateDir := t.TempDir()
	runOnce := func(goVer, goOS, customState string) []string {
		if err := os.WriteFile(buildLog, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "scripts/lib/cached-go-tool.sh", "./internal/cmd/sampletool")
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"PATH="+stubBin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"AMBI_TEST_STATE_DIR="+customState,
			"MOCK_BUILD_LOG="+buildLog,
			"MOCK_GO_VERSION="+goVer,
			"MOCK_GO_OS="+goOS,
			"GOOS=plan9",
			"GOARCH=386",
			"GOFLAGS=-bogus",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cached-go-tool.sh failed: %v\n%s", err, out)
		}
		if strings.TrimSpace(string(out)) != "ran" {
			t.Fatalf("unexpected tool output: %q", out)
		}
		raw, err := os.ReadFile(buildLog)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(raw))
	}

	b1 := runOnce("go version go1.27.0", "darwin", stateDir)
	if len(b1) != 1 {
		t.Fatalf("first run builds=%d, want 1", len(b1))
	}
	if b1Hit := runOnce("go version go1.27.0", "darwin", stateDir); len(b1Hit) != 0 {
		t.Fatalf("second run should reuse cache, got builds=%v", b1Hit)
	}
	if err := os.WriteFile(toolSrc, []byte("package main\nfunc main(){ _ = 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b2 := runOnce("go version go1.27.0", "darwin", stateDir)
	if len(b2) != 1 || filepath.Base(b2[0]) == filepath.Base(b1[0]) {
		t.Fatalf("source change did not invalidate hash: b1=%v b2=%v", b1, b2)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.sum"), []byte("sum-v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b3 := runOnce("go version go1.27.0", "darwin", stateDir)
	if len(b3) != 1 || filepath.Base(b3[0]) == filepath.Base(b2[0]) {
		t.Fatalf("go.sum change did not invalidate hash: b2=%v b3=%v", b2, b3)
	}
	b4 := runOnce("go version go1.27.1", "darwin", stateDir)
	if len(b4) != 1 || filepath.Base(b4[0]) == filepath.Base(b3[0]) {
		t.Fatalf("go version change did not invalidate hash: b3=%v b4=%v", b3, b4)
	}
	b5 := runOnce("go version go1.27.1", "linux", stateDir)
	if len(b5) != 1 || filepath.Base(b5[0]) == filepath.Base(b4[0]) {
		t.Fatalf("GOOS change did not invalidate hash: b4=%v b5=%v", b4, b5)
	}

	// Unwritable cache base falls back to a private 0700 temp dir and cleans it up.
	blockedFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockedFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fb := runOnce("go version go1.27.1", "linux", blockedFile)
	if len(fb) != 1 {
		t.Fatalf("fallback run builds=%d, want 1", len(fb))
	}
	fbDir := filepath.Dir(fb[0])
	if !strings.Contains(filepath.Base(fbDir), "ambi-test-tools-") {
		t.Fatalf("fallback did not use per-user temp dir: %s", fbDir)
	}
	if _, err := os.Stat(fbDir); !os.IsNotExist(err) {
		t.Fatalf("fallback temp dir was not cleaned up: %s err=%v", fbDir, err)
	}
}

func TestAtspiScriptsPythonUnitTests(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	cmd := exec.Command(py, "-B", "-m", "unittest", "scripts/linux/test_atspi_scripts.py")
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python3 AT-SPI unit tests failed: %v\n%s", err, out)
	}
}

func TestBash32SyntaxCheck(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("/bin/bash unavailable")
	}
	scripts := []string{
		"test.sh",
		"mac-gui-check.sh",
		"lib/native-deps.sh",
		"lib/linux-test-helpers.sh",
		"linux/wayland-test.sh",
		"linux/x11-test.sh",
		"linux/wpe-e2e-test.sh",
		"linux/wpe-e2e-test_test.sh",
		"windows/vm-test.sh",
	}
	for _, script := range scripts {
		cmd := exec.Command("/bin/bash", "-n", script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("/bin/bash -n %s failed: %v\n%s", script, err, out)
		}
	}
}

func TestLinuxTestHelpersContract(t *testing.T) {
	tmp := t.TempDir()
	stubBin := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(stubBin, 0o755); err != nil {
		t.Fatal(err)
	}
	goStub := filepath.Join(stubBin, "go")
	goScript := `#!/usr/bin/env bash
printf '%s\n' "$*" >>"$MOCK_GO_LOG"
printf '%s' "${MOCK_GO_OUT:-}"
exit "${MOCK_GO_RC:-0}"
`
	if err := os.WriteFile(goStub, []byte(goScript), 0o755); err != nil {
		t.Fatal(err)
	}
	timeoutStub := filepath.Join(stubBin, "timeout")
	if err := os.WriteFile(timeoutStub, []byte("#!/usr/bin/env bash\nshift\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	script := `set -euo pipefail
source lib/linux-test-helpers.sh

# 1. Environment initialization appends -buildvcs=false and defaults dialog flag.
unset AMBI_GPU_ERROR_DIALOG GOFLAGS
linux_test_init_env
[[ $AMBI_GPU_ERROR_DIALOG == 0 ]]
[[ $GOFLAGS == *"-buildvcs=false"* ]]
AMBI_GPU_ERROR_DIALOG=1 GOFLAGS="-tags=foo -buildvcs=true" linux_test_init_env
export AMBI_GPU_ERROR_DIALOG=1 GOFLAGS="-tags=foo -buildvcs=true"
linux_test_init_env
[[ $AMBI_GPU_ERROR_DIALOG == 1 ]]
[[ $GOFLAGS == "-tags=foo -buildvcs=true" ]]

# 2. BSD/GNU-compatible temp dir naming and alloc_x_display bounds.
td=$(TMPDIR="$WT" linux_test_mktemp_dir sample)
[[ -d $td && $td == "$WT"/ambi-sample.* ]]
rm -rf "$td"
disp=$(alloc_x_display helper-test)
[[ $disp =~ ^:(9[0-9]|1[0-9][0-9])$ ]]

# 3. linux_strict_go_test passes -p 1 -count=1 -v and validates required PASS.
log_ok="$WT/ok.log"
: >"$MOCK_GO_LOG"
MOCK_GO_OUT=$'    --- PASS: TestAlpha/sub (0.01s)\n--- PASS: TestAlpha (0.01s)\nPASS\n' \
  linux_strict_go_test --prefix helper-test --log "$log_ok" --timeout 30s \
  --require TestAlpha --require TestAlpha/sub -- ./pkg/a
grep -qE '^test -p 1 -count=1 -v \./pkg/a$' "$MOCK_GO_LOG"

# 4. Deeply nested SKIP (8+ spaces) is rejected even when top-level PASSes.
log_skip="$WT/skip.log"
if MOCK_GO_OUT=$'        --- SKIP: TestAlpha/mid/leaf (0.00s)\n--- PASS: TestAlpha (0.01s)\nPASS\n' \
  linux_strict_go_test --prefix helper-test --log "$log_skip" --require TestAlpha -- ./pkg/a 2>"$WT/skip.err"; then
  echo "DEEP_SKIP_NOT_REJECTED" >&2
  exit 1
fi
grep -q 'helper-test:' "$WT/skip.err"

# 5. Missing required PASS is rejected with prefix and test name.
log_miss="$WT/miss.log"
if MOCK_GO_OUT=$'--- PASS: TestAlpha (0.01s)\nPASS\n' \
  linux_strict_go_test --prefix helper-test --log "$log_miss" \
  --require TestAlpha --require TestBeta -- ./pkg/a 2>"$WT/miss.err"; then
  echo "MISSING_PASS_NOT_REJECTED" >&2
  exit 1
fi
grep -q 'helper-test: TestBeta did not report PASS' "$WT/miss.err"

# 5b. Empty test run and tee write failures are both rejected.
log_empty="$WT/empty.log"
if MOCK_GO_OUT=$'testing: warning: no tests to run\nPASS\n' \
  linux_strict_go_test --prefix helper-test --log "$log_empty" -- ./pkg/a 2>"$WT/empty.err"; then
  echo "EMPTY_RUN_NOT_REJECTED" >&2
  exit 1
fi
grep -q 'helper-test:' "$WT/empty.err"
if MOCK_GO_OUT=$'--- PASS: TestAlpha (0.01s)\nPASS\n' \
  linux_strict_go_test --prefix helper-test --log "$WT/no-such-dir/out.log" -- ./pkg/a 2>"$WT/tee.err"; then
  echo "TEE_FAIL_NOT_REJECTED" >&2
  exit 1
fi
grep -q 'helper-test: tee failed writing' "$WT/tee.err"

# 6. linux_wait_bg_ready exits early when background daemon crashes.
probe_count=0
fail_probe() {
  probe_count=$((probe_count + 1))
  return 1
}
(exit 1) &
dead_pid=$!
if linux_wait_bg_ready "$dead_pid" 100 0.05 fail_probe; then
  echo "DEAD_DAEMON_REPORTED_READY" >&2
  exit 1
fi
if (( probe_count >= 10 )); then
  echo "DEAD_DAEMON_DID_NOT_EXIT_EARLY probes=$probe_count" >&2
  exit 1
fi

# 7. LIFO cleanup stops children in reverse registration order and prints summary.
stop_order="$WT/stop.order"
(
  sp=""
  trap 'echo first >>"$stop_order"; [[ -n $sp ]] && kill "$sp" 2>/dev/null || true; exit 0' TERM
  sleep 10 &
  sp=$!
  wait "$sp"
) &
p1=$!
(
  sp=""
  trap 'echo second >>"$stop_order"; [[ -n $sp ]] && kill "$sp" 2>/dev/null || true; exit 0' TERM
  sleep 10 &
  sp=$!
  wait "$sp"
) &
p2=$!
linux_register_bg_pid "$p1"
linux_register_bg_pid "$p2"
sleep 0.1
linux_stop_all_bg
got_order=$(paste -sd, "$stop_order")
if [[ $got_order != "second,first" ]]; then
  echo "LIFO_ORDER_MISMATCH=$got_order" >&2
  exit 1
fi

linux_test_record_step "unit" "PASS"
linux_test_record_step "wayland" "FAIL (weston failed to start)"
summary=$(linux_test_print_summary helper-test)
grep -q '=== helper-test summary ===' <<<"$summary"
grep -q '\[1/2\] unit: PASS' <<<"$summary"
grep -q '\[2/2\] wayland: FAIL (weston failed to start)' <<<"$summary"
grep -q 'helper-test: 1/2 passed, 1/2 failed' <<<"$summary"
`

	var shells []string
	var sysInfo os.FileInfo
	if info, err := os.Stat("/bin/bash"); err == nil {
		shells = append(shells, "/bin/bash")
		sysInfo = info
	}
	if pathBash, err := exec.LookPath("bash"); err == nil {
		pathInfo, statErr := os.Stat(pathBash)
		if sysInfo == nil || statErr != nil || !os.SameFile(sysInfo, pathInfo) {
			shells = append(shells, pathBash)
		}
	}
	if len(shells) == 0 {
		t.Skip("bash unavailable")
	}
	for _, shell := range shells {
		t.Run(shell, func(t *testing.T) {
			caseDir := t.TempDir()
			cmd := exec.Command(shell, "-c", script)
			cmd.Env = append(os.Environ(),
				"PATH="+stubBin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"WT="+caseDir,
				"MOCK_GO_LOG="+filepath.Join(caseDir, "go.log"),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("linux-test-helpers contract failed under %s: %v\n%s", shell, err, out)
			}
		})
	}
}

func TestNativeDepsResolveFileAndVerifyFailures(t *testing.T) {
	wt := t.TempDir()
	libPath := filepath.Join(wt, "third_party", "wgpu", "darwin-arm64", "libwgpu_native.dylib")
	if err := os.MkdirAll(filepath.Dir(libPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(libPath, []byte("dylib"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Create a CDPATH trap containing a directory matching a basename under wt.
	cdpathTrap := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cdpathTrap, "darwin-arm64"), 0o755); err != nil {
		t.Fatal(err)
	}

	script := `set -euo pipefail
source lib/native-deps.sh

if out=$(ambi_resolve_file); then
  echo "NO_ARG_OK" >&2; exit 1
elif [[ -n $out ]]; then
  echo "NO_ARG_STDOUT=$out" >&2; exit 1
fi

if out=$(ambi_resolve_file ""); then
  echo "EMPTY_OK" >&2; exit 1
elif [[ -n $out ]]; then
  echo "EMPTY_STDOUT=$out" >&2; exit 1
fi

if out=$(ambi_resolve_file "$WT/missing-dir/foo.dylib" 2>/dev/null); then
  echo "MISSING_OK" >&2; exit 1
elif [[ -n $out ]]; then
  echo "MISSING_STDOUT=$out" >&2; exit 1
fi

root_out=$(ambi_resolve_file "/foo.dylib")
if [[ $root_out != "/foo.dylib" ]]; then
  echo "ROOT_GOT=$root_out" >&2; exit 1
fi

# Leading dash filename must not be parsed as an option to dirname/basename.
dash_dir="$WT/-dashdir"
mkdir -p "$dash_dir"
dash_out=$(ambi_resolve_file "$dash_dir/-lib.dylib")
want_dash_dir=$(CDPATH='' cd -- "$dash_dir" && pwd -P)
if [[ $dash_out != "$want_dash_dir/-lib.dylib" ]]; then
  echo "DASH_GOT=$dash_out want=$want_dash_dir/-lib.dylib" >&2; exit 1
fi

# CDPATH must not divert relative resolution or pollute stdout.
cd "$WT/third_party/wgpu"
cdpath_out=$(CDPATH="$CDPATH_TRAP" ambi_resolve_file "darwin-arm64/libwgpu_native.dylib")
want_cdpath_dir=$(CDPATH='' cd -- "$WT/third_party/wgpu/darwin-arm64" && pwd -P)
if [[ $cdpath_out != "$want_cdpath_dir/libwgpu_native.dylib" ]]; then
  echo "CDPATH_GOT=$cdpath_out want=$want_cdpath_dir/libwgpu_native.dylib" >&2; exit 1
fi

# ambi_verify_third_party must propagate ambi_resolve_file failures instead of returning 0.
go() {
  printf '%s\n' "$WT/no-such-dir/libwgpu_native.dylib"
  return 0
}
if vout=$(ambi_verify_third_party wgpu darwin-arm64 wgpu/darwin-arm64/libwgpu_native.dylib "$WT" "$WT" 2>"$WT/bad.err"); then
  echo "VERIFY_BAD_DIR_OK" >&2; exit 1
elif [[ -n $vout ]]; then
  echo "VERIFY_BAD_DIR_STDOUT=$vout" >&2; exit 1
fi
if ! grep -q "ignoring " "$WT/bad.err"; then
  echo "VERIFY_BAD_DIR_MISSING_IGNORING" >&2; exit 1
fi

go() {
  return 0
}
if vout=$(ambi_verify_third_party wgpu darwin-arm64 wgpu/darwin-arm64/libwgpu_native.dylib "$WT" "$WT" 2>"$WT/empty.err"); then
  echo "VERIFY_EMPTY_OK" >&2; exit 1
elif [[ -n $vout ]]; then
  echo "VERIFY_EMPTY_STDOUT=$vout" >&2; exit 1
fi
if ! grep -q "ignoring " "$WT/empty.err"; then
  echo "VERIFY_EMPTY_MISSING_IGNORING" >&2; exit 1
fi
`
	var shells []string
	var sysInfo os.FileInfo
	if info, err := os.Stat("/bin/bash"); err == nil {
		shells = append(shells, "/bin/bash")
		sysInfo = info
	}
	if pathBash, err := exec.LookPath("bash"); err == nil {
		pathInfo, statErr := os.Stat(pathBash)
		if sysInfo == nil || statErr != nil || !os.SameFile(sysInfo, pathInfo) {
			shells = append(shells, pathBash)
		}
	}
	if len(shells) == 0 {
		t.Skip("bash unavailable")
	}
	for _, shell := range shells {
		t.Run(shell, func(t *testing.T) {
			cmd := exec.Command(shell, "-c", script)
			cmd.Env = append(os.Environ(), "WT="+wt, "CDPATH_TRAP="+cdpathTrap)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("native-deps failure tests failed under %s: %v\n%s", shell, err, out)
			}
		})
	}
}

func TestMacGUICheckScopeContracts(t *testing.T) {
	dir := t.TempDir()
	nativeBin := filepath.Join(dir, "native")
	nativeScript := `#!/usr/bin/env bash
if [[ $1 == -test.list ]]; then
  echo TestGUIAccessKitSmoke
  exit 0
fi
printf 'native ak=%s scope=%s args=%s\n' "${AMBI_ACCESSKIT-<unset>}" "${AMBI_GUI_TEST_SCOPE-<unset>}" "$*" >>"$CALL_LOG"
if [[ $1 == -test.v && $2 == -test.skip ]]; then
  printf '%s' "${DARWIN_LOG:-}"
fi
exit 0
`
	if err := os.WriteFile(nativeBin, []byte(nativeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	goStub := filepath.Join(dir, "go")
	goScript := `#!/usr/bin/env bash
printf 'go ak=%s scope=%s args=%s\n' "${AMBI_ACCESSKIT-<unset>}" "${AMBI_GUI_TEST_SCOPE-<unset>}" "$*" >>"$CALL_LOG"
if [[ $2 == -c ]]; then
  cp "$NATIVE" "$4"
  exit 0
fi
if [[ $4 == ./internal/gpu/... ]]; then
  printf '%s' "${GPU_LOG:-}"
  exit 0
fi
if [[ $4 == ./e2e/ ]]; then
  printf '%s' "${E2E_LOG:-}"
  exit 0
fi
exit 0
`
	if err := os.WriteFile(goStub, []byte(goScript), 0o755); err != nil {
		t.Fatal(err)
	}

	const helloPass = "    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestHelloInWindow (0.02s)\n"
	const idleSkip = helloPass + "    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n"

	repo := t.TempDir()
	for _, sub := range []string{"scripts/lib", "internal/platform/darwin", "e2e"} {
		if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(sub)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"mac-gui-check.sh", "lib/native-deps.sh", "check-no-gpu-skip.sh"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "scripts", filepath.FromSlash(rel)), data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "e2e", "idle_window_test.go"), []byte("package e2e\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	shell := "bash"
	if _, err := os.Stat("/bin/bash"); err == nil {
		shell = "/bin/bash"
	}

	cases := []struct {
		name      string
		scope     string
		outer     string
		gpuLog    string
		darwinLog string
		e2eLog    string
		wantRC    int
		wantOut   string
		wantCalls []string
		denyCalls []string
	}{
		{
			name:      "invalid_scope_fails_before_invoking_tools",
			scope:     "partial",
			wantRC:    1,
			wantOut:   "AMBI_MAC_GUI_SCOPE must be all, hidden, or visible",
			denyCalls: []string{"go ", "native "},
		},
		{
			name:   "hidden_runs_gpu_darwin_metrics_and_skips_e2e",
			scope:  "hidden",
			outer:  "visible",
			e2eLog: "--- SKIP: TestUnexpectedE2E (0.01s)\n",
			wantRC: 0,
			wantCalls: []string{
				"go ak=<unset> scope=hidden args=test -count=1 -v ./internal/gpu/...",
				"native ak=<unset> scope=hidden args=-test.v -test.skip",
				"go ak=<unset> scope=hidden args=test -tags ambi_metrics",
				"native ak=1 scope=hidden args=-test.v -test.run",
				"go ak=1 scope=hidden args=test -tags ambi_metrics",
			},
			denyCalls: []string{"./e2e/"},
		},
		{
			name:    "hidden_enforces_gpu_skip_guard",
			scope:   "hidden",
			gpuLog:  "--- SKIP: TestUnexpectedGPU (0.01s)\n",
			wantRC:  1,
			wantOut: "unexpected skip in ./internal/gpu/...",
		},
		{
			name:    "visible_runs_darwin_and_e2e_without_gpu_or_metrics",
			scope:   "visible",
			outer:   "hidden",
			gpuLog:  "--- SKIP: TestUnexpectedGPU (0.01s)\n",
			e2eLog:  idleSkip,
			wantRC:  2,
			wantOut: "needs attention",
			wantCalls: []string{
				"native ak=<unset> scope=visible args=-test.v -test.skip",
				"native ak=1 scope=visible args=-test.v -test.run",
				"go ak=<unset> scope=visible args=test -count=1 -v ./e2e/",
			},
			denyCalls: []string{"./internal/gpu/...", "ambi_metrics"},
		},
		{
			name:      "visible_enforces_darwin_gpu_unavailable_guard",
			scope:     "visible",
			darwinLog: "    gpu_smoke_darwin_test.go:28: gpu unavailable: wgpu-native unavailable\n",
			e2eLog:    helloPass,
			wantRC:    1,
			wantOut:   "check-no-gpu-skip:",
		},
		{
			name:   "all_clears_outer_gui_scope_and_runs_full_suite",
			scope:  "all",
			outer:  "hidden",
			e2eLog: helloPass + "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n",
			wantRC: 0,
			wantCalls: []string{
				"go ak=<unset> scope=<unset> args=test -count=1 -v ./internal/gpu/...",
				"native ak=<unset> scope=<unset> args=-test.v -test.skip",
				"go ak=<unset> scope=<unset> args=test -tags ambi_metrics",
				"native ak=1 scope=<unset> args=-test.v -test.run",
				"go ak=1 scope=<unset> args=test -tags ambi_metrics",
				"go ak=<unset> scope=<unset> args=test -count=1 -v ./e2e/",
			},
			denyCalls: []string{"scope=hidden", "scope=visible"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			callLog := filepath.Join(t.TempDir(), "calls.log")
			cmd := exec.Command(shell, filepath.Join(repo, "scripts", "mac-gui-check.sh"))
			cmd.Dir = repo
			env := make([]string, 0, len(os.Environ())+10)
			for _, kv := range os.Environ() {
				if strings.HasPrefix(kv, "AMBI_MAC_GUI_SCOPE=") || strings.HasPrefix(kv, "AMBI_GUI_TEST_SCOPE=") || strings.HasPrefix(kv, "AMBI_MAC_WGPU=") {
					continue
				}
				env = append(env, kv)
			}
			env = append(env,
				"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"AMBI_WGPU_LIB="+nativeBin,
				"AMBI_ACCESSKIT_LIB="+nativeBin,
				"AMBI_MAC_GUI_SCOPE="+tc.scope,
				"NATIVE="+nativeBin,
				"CALL_LOG="+callLog,
				"GPU_LOG="+tc.gpuLog,
				"DARWIN_LOG="+tc.darwinLog,
				"E2E_LOG="+tc.e2eLog,
			)
			if tc.outer != "" {
				env = append(env, "AMBI_GUI_TEST_SCOPE="+tc.outer)
			}
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			gotRC := 0
			if err != nil {
				if cmd.ProcessState == nil {
					t.Fatalf("mac-gui-check failed to start: %v", err)
				}
				gotRC = cmd.ProcessState.ExitCode()
			}
			if gotRC != tc.wantRC {
				t.Fatalf("rc=%d, want %d\n%s", gotRC, tc.wantRC, out)
			}
			if tc.wantOut != "" && !strings.Contains(string(out), tc.wantOut) {
				t.Fatalf("output missing %q:\n%s", tc.wantOut, out)
			}
			rawCalls, _ := os.ReadFile(callLog)
			calls := string(rawCalls)
			for _, want := range tc.wantCalls {
				if !strings.Contains(calls, want) {
					t.Fatalf("calls missing %q:\n%s", want, calls)
				}
			}
			for _, deny := range tc.denyCalls {
				if strings.Contains(calls, deny) {
					t.Fatalf("calls unexpectedly contained %q:\n%s", deny, calls)
				}
			}
		})
	}
}

func TestWindowsVMToastSilencingHardening(t *testing.T) {
	// 1. Static baseline check on scripts/windows/vm-setup.cmd (new base image).
	setupBytes, err := os.ReadFile(filepath.Join("windows", "vm-setup.cmd"))
	if err != nil {
		t.Fatal(err)
	}
	setup := string(setupBytes)
	if strings.Contains(strings.ReplaceAll(setup, "\r\n", ""), "\n") {
		t.Fatal("scripts/windows/vm-setup.cmd must use CRLF line endings")
	}
	for _, want := range []string{
		`set setup_rc=0`,
		`reg add "HKLM\SOFTWARE\Policies\Microsoft\Windows\CurrentVersion\PushNotifications" /v NoToastApplicationNotification /t REG_DWORD /d 1 /f || set setup_rc=1`,
		`reg add "HKLM\SOFTWARE\Policies\Microsoft\Windows\CurrentVersion\PushNotifications" /v NoToastApplicationNotificationOnLockScreen /t REG_DWORD /d 1 /f || set setup_rc=1`,
		`reg add "HKLM\SOFTWARE\Policies\Microsoft\Windows\CurrentVersion\PushNotifications" /v NoCloudApplicationNotification /t REG_DWORD /d 1 /f || set setup_rc=1`,
		`reg load "HKU\AmbiDefault" "C:\Users\Default\NTUSER.DAT"`,
		`reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\PushNotifications" /v ToastEnabled /t REG_DWORD /d 0 /f || set setup_rc=1`,
		`reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_TOASTS_ENABLED /t REG_DWORD /d 0 /f || set setup_rc=1`,
		`reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_ALLOW_TOASTS_ABOVE_LOCK /t REG_DWORD /d 0 /f || set setup_rc=1`,
		`reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_ALLOW_CRITICAL_TOASTS_ABOVE_LOCK /t REG_DWORD /d 0 /f || set setup_rc=1`,
		`reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings\Windows.ActionCenter.SmartOptOut" /v Enabled /t REG_DWORD /d 0 /f || set setup_rc=1`,
		`reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager" /v SubscribedContent-338389Enabled /t REG_DWORD /d 0 /f || set setup_rc=1`,
		`reg unload "HKU\AmbiDefault" || set setup_rc=1`,
		`exit /b %setup_rc%`,
	} {
		if !strings.Contains(setup, want) {
			t.Fatalf("vm-setup.cmd missing %q", want)
		}
	}
	iLoad := strings.Index(setup, `reg load "HKU\AmbiDefault"`)
	iToast := strings.Index(setup, `HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\PushNotifications`)
	iUnload := strings.Index(setup, `reg unload "HKU\AmbiDefault"`)
	if !(iLoad >= 0 && iLoad < iToast && iToast < iUnload) {
		t.Fatalf("vm-setup.cmd default hive load/write/unload order invalid: load=%d toast=%d unload=%d", iLoad, iToast, iUnload)
	}

	// 2. Rendered run.cmd check via scripts/windows/vm-test.sh (cached base images).
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "t"}, {"config", "user.email", "t@e"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	copyFile := func(src, dst string, mode os.FileMode) {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(filepath.Join("windows", "vm-test.sh"), filepath.Join(repo, "scripts", "windows", "vm-test.sh"), 0o755)
	copyFile(filepath.Join("windows", "vm-foreground.ps1"), filepath.Join(repo, "scripts", "windows", "vm-foreground.ps1"), 0o644)
	copyFile(filepath.Join("lib", "native-deps.sh"), filepath.Join(repo, "scripts", "lib", "native-deps.sh"), 0o755)
	copyFile("check-no-gpu-skip.sh", filepath.Join(repo, "scripts", "check-no-gpu-skip.sh"), 0o755)
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/vmtoast\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(repo, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_test.go"), []byte("package pkg\nimport \"testing\"\nfunc TestSample(t *testing.T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	mockRoot := t.TempDir()
	mockBin := filepath.Join(mockRoot, "bin")
	fwDir := filepath.Join(mockRoot, "share", "qemu")
	for _, d := range []string{mockBin, fwDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"edk2-aarch64-code.fd", "edk2-arm-vars.fd"} {
		if err := os.WriteFile(filepath.Join(fwDir, f), []byte("fw"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeMock := func(name, body string) {
		if err := os.WriteFile(filepath.Join(mockBin, name), []byte("#!/usr/bin/env bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeMock("qemu-system-aarch64", "printf 'VM status: paused (shutdown)\\n'\nwhile IFS= read -r cmd; do [[ $cmd == quit ]] && break; done\n")
	writeMock("mformat", "exit 0\n")
	writeMock("qemu-img", "for a in \"$@\"; do last=$a; done; touch \"$last\"\n")
	writeMock("mtype", "echo 0\n")
	capturedRunCmd := filepath.Join(t.TempDir(), "run.cmd")
	writeMock("mcopy", `for a in "$@"; do last=$a; done
for a in "$@"; do
  if [[ -d $a && -f $a/run.cmd ]]; then
    cp "$a/run.cmd" "$MOCK_RUN_CMD_OUT"
    exit 0
  fi
  if [[ $a == ::/ambi-job/result.log ]]; then
    printf '### example.com/vmtoast/pkg\nPASS\n' >"$last"
    exit 0
  fi
  if [[ $a == ::/ambi-job/* ]]; then
    exit 1
  fi
done
exit 1
`)
	vmDir := t.TempDir()
	for _, f := range []string{"windows.qcow2", "windows-vars.fd"} {
		if err := os.WriteFile(filepath.Join(vmDir, f), []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	shell := "bash"
	if _, err := os.Stat("/bin/bash"); err == nil {
		shell = "/bin/bash"
	}
	cmd := exec.Command(shell, filepath.Join(repo, "scripts", "windows", "vm-test.sh"), "./pkg")
	cmd.Env = append(os.Environ(),
		"PATH="+mockBin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AMBI_VM_ACCEL=hvf",
		"AMBI_VM_ARCH=arm64",
		"AMBI_VM_DIR="+vmDir,
		"AMBI_TEST_UNATTENDED=1",
		"MOCK_RUN_CMD_OUT="+capturedRunCmd,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("vm-test.sh render failed: %v\n%s", err, out)
	}
	rawRunCmd, err := os.ReadFile(capturedRunCmd)
	if err != nil {
		t.Fatal(err)
	}
	runCmd := string(rawRunCmd)
	if strings.Contains(strings.ReplaceAll(runCmd, "\r\n", ""), "\n") {
		t.Fatal("rendered run.cmd must use CRLF line endings")
	}
	wantLines := []string{
		`reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\PushNotifications" /v ToastEnabled /t REG_DWORD /d 0 /f >nul 2>&1`,
		`reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_TOASTS_ENABLED /t REG_DWORD /d 0 /f >nul 2>&1`,
		`reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_ALLOW_TOASTS_ABOVE_LOCK /t REG_DWORD /d 0 /f >nul 2>&1`,
		`reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_ALLOW_CRITICAL_TOASTS_ABOVE_LOCK /t REG_DWORD /d 0 /f >nul 2>&1`,
		`reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings\Windows.ActionCenter.SmartOptOut" /v Enabled /t REG_DWORD /d 0 /f >nul 2>&1`,
		`reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager" /v SubscribedContent-338389Enabled /t REG_DWORD /d 0 /f >nul 2>&1`,
		`reg add "HKCU\Software\Policies\Microsoft\Windows\CurrentVersion\PushNotifications" /v NoToastApplicationNotification /t REG_DWORD /d 1 /f >nul 2>&1`,
		`taskkill /f /im ShellExperienceHost.exe >nul 2>&1`,
	}
	for _, want := range wantLines {
		if !strings.Contains(runCmd, want+"\r\n") {
			t.Fatalf("rendered run.cmd missing %q:\n%s", want, runCmd)
		}
	}
	iCopy := strings.LastIndex(runCmd, `xcopy "%~dp0src"`)
	iFirstReg := strings.Index(runCmd, wantLines[0])
	iTaskkill := strings.Index(runCmd, wantLines[len(wantLines)-1])
	iWatcher := strings.Index(runCmd, `vm-foreground.ps1`)
	iPkg := strings.Index(runCmd, `### example.com/vmtoast/pkg`)
	if !(iCopy >= 0 && iCopy < iFirstReg && iFirstReg < iTaskkill && iTaskkill < iWatcher && iWatcher < iPkg) {
		t.Fatalf("rendered run.cmd ordering invalid: copy=%d reg=%d taskkill=%d watcher=%d pkg=%d\n%s",
			iCopy, iFirstReg, iTaskkill, iWatcher, iPkg, runCmd)
	}
}
