package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoadConfigPrecedenceAndSanitize(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	localConf := filepath.Join(dir, "test.conf")
	content := `
# Local machine overrides (plain KEY=value)
AMBI_TEST_POLICY=full
AMBI_TEST_DAILY_MAX_AGE=72
AMBI_TEST_BENCH_GROUP_local="ui 30x ^BenchmarkLocal$"
AMBI_TEST_GUI_LINUX="scripts/linux/custom.sh"
AMBI_WGPU_LIB=/opt/libwgpu.dylib
`
	if err := os.WriteFile(localConf, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	rawEnv := []string{
		"HOME=" + dir,
		"PATH=/usr/bin:/bin",
		"AMBI_TEST_LOCAL_CONFIG=" + localConf,
		"AMBI_TEST_DAILY_MAX_AGE=24", // env overrides local config
		"AMBI_TEST_BENCH_GROUP_custom=ui 50x ^BenchmarkCustom$",
		"AMBI_ACCESSKIT_LIB=/env/libaccesskit.dylib", // kept by AMBI_TEST_KEEP_ENV
		"AMBI_LINUX_WPE_IMAGE=custom-wpe:dev",        // kept by default AMBI_TEST_KEEP_ENV
		"AMBI_CHECK_JOBS=2",                          // kept by AMBI_TEST_KEEP_ENV
		"AMBI_VERIFY_INCREMENTAL=1",                  // must be cleared
		"AMBI_GUI_TESTS=1",                           // must be cleared
		"AMBI_VM_DISPLAY=1",                          // must be cleared
		"AMBI_TEST_BOGUS=1",                          // unknown AMBI_TEST_* must be cleared
	}

	cfg, err := LoadConfig(DefaultManifest(), rawEnv)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.Policy != "full" {
		t.Fatalf("Policy = %q, want full (from local config)", cfg.Policy)
	}
	if got := cfg.Get("AMBI_TEST_DAILY_MAX_AGE"); got != "24" {
		t.Fatalf("AMBI_TEST_DAILY_MAX_AGE = %q, want 24 (env overrides local config)", got)
	}
	if got := cfg.Get("AMBI_TEST_STEPS_STAGE"); got != "daily-status bench race metrics layoutcheck notify fuzz-explore gui" {
		t.Fatalf("AMBI_TEST_STEPS_STAGE = %q, want full policy steps", got)
	}
	if got := cfg.Get("AMBI_TEST_GUI_LINUX"); got != "scripts/linux/custom.sh" {
		t.Fatalf("AMBI_TEST_GUI_LINUX = %q, want scripts/linux/custom.sh", got)
	}
	if got := cfg.Get("AMBI_TEST_BENCH_GROUP_local"); got != "ui 30x ^BenchmarkLocal$" {
		t.Fatalf("AMBI_TEST_BENCH_GROUP_local = %q", got)
	}
	if got := cfg.Get("AMBI_TEST_BENCH_GROUP_custom"); got != "ui 50x ^BenchmarkCustom$" {
		t.Fatalf("AMBI_TEST_BENCH_GROUP_custom = %q", got)
	}

	wantCleared := []string{"AMBI_GUI_TESTS", "AMBI_TEST_BOGUS", "AMBI_VERIFY_INCREMENTAL", "AMBI_VM_DISPLAY"}
	if !slices.Equal(cfg.Cleared, wantCleared) {
		t.Fatalf("Cleared = %v, want %v", cfg.Cleared, wantCleared)
	}

	cleanMap := parseEnvSlice(cfg.CleanEnv)
	for _, k := range wantCleared {
		if _, present := cleanMap[k]; present {
			t.Errorf("CleanEnv still contains cleared variable %s", k)
		}
	}
	if cleanMap["AMBI_ACCESSKIT_LIB"] != "/env/libaccesskit.dylib" {
		t.Errorf("CleanEnv lost kept env var AMBI_ACCESSKIT_LIB: %q", cleanMap["AMBI_ACCESSKIT_LIB"])
	}
	if cleanMap["AMBI_LINUX_WPE_IMAGE"] != "custom-wpe:dev" {
		t.Errorf("CleanEnv lost default kept env var AMBI_LINUX_WPE_IMAGE: %q", cleanMap["AMBI_LINUX_WPE_IMAGE"])
	}
	if cleanMap["AMBI_CHECK_JOBS"] != "2" {
		t.Errorf("CleanEnv lost kept env var AMBI_CHECK_JOBS: %q", cleanMap["AMBI_CHECK_JOBS"])
	}
	if cleanMap["AMBI_WGPU_LIB"] != "/opt/libwgpu.dylib" {
		t.Errorf("CleanEnv lost local kept var AMBI_WGPU_LIB: %q", cleanMap["AMBI_WGPU_LIB"])
	}
	if cleanMap["AMBI_TEST_BENCH_GROUP_custom"] != "ui 50x ^BenchmarkCustom$" {
		t.Errorf("CleanEnv lost custom bench group: %q", cleanMap["AMBI_TEST_BENCH_GROUP_custom"])
	}
	if cleanMap["AMBI_TEST_BENCH_GROUP_frame"] == "" {
		t.Errorf("CleanEnv missing default bench group frame")
	}
}

func TestParseLocalConfigRejectsOldBashSyntax(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
	}{
		{"colon_default", `: "${AMBI_TEST_POLICY:=full}"`},
		{"export_stmt", `export AMBI_TEST_POLICY=full`},
		{"missing_eq", `AMBI_TEST_POLICY`},
		{"bad_key", `123BAD=1`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseLocalConfig(strings.NewReader(tc.body), "test.conf"); err == nil {
				t.Fatalf("expected error for %q, got nil", tc.body)
			}
		})
	}
}

func TestLoadConfigRejectsUnknownLocalKey(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	localConf := filepath.Join(dir, "test.conf")
	if err := os.WriteFile(localConf, []byte("AMBI_TEST_MAX_AGE=12\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + localConf,
	})
	if err == nil {
		t.Fatal("expected error for typo key AMBI_TEST_MAX_AGE in local config")
	}
}

func TestLoadConfigUnknownPolicy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "missing"),
		"AMBI_TEST_POLICY=bogus",
	})
	if err == nil {
		t.Fatal("expected error for unknown policy")
	}
}

func TestEvalConcurrencyNineCases(t *testing.T) {
	t.Parallel()
	re := regexp.MustCompile(DefaultRacePattern)
	workFiles := map[string]string{
		"docs/DECISIONS.md":          "plain doc\n",
		"ui/button.go":               "package ui\nfunc Button() {}\n",
		"ui/worker.go":               "package ui\nimport \"sync\"\nvar mu sync.Mutex\n",
		"ui/spawn.go":                "package ui\nfunc f() {\ngo run()\n}\n",
		"ui/cleaned_concurrency.go":  "package ui\nfunc f() {}\n",
		"ui/atomic_import.go":        "package ui\nimport \"sync/atomic\"\n",
		"ui/parallel_test.go":        "package ui\nfunc TestX(t *testing.T) { t.Parallel() }\n",
		"ui/channel.go":              "package ui\nvar ch chan int\n",
		"internal/platform/darwin/a": "",
	}
	baseFiles := map[string]string{
		"ui/cleaned_concurrency.go": "package ui\nfunc f() { <-done }\n",
	}
	readWork := func(f string) ([]byte, error) {
		if s, ok := workFiles[f]; ok {
			return []byte(s), nil
		}
		return nil, os.ErrNotExist
	}
	readBase := func(f string) ([]byte, error) {
		if s, ok := baseFiles[f]; ok {
			return []byte(s), nil
		}
		return nil, os.ErrNotExist
	}

	tests := []struct {
		name    string
		hasBase bool
		changed []string
		want    bool
		whySub  string
	}{
		{"docs_only", true, []string{"docs/DECISIONS.md"}, false, ""},
		{"plain_ui_go", true, []string{"ui/button.go"}, false, ""},
		{"ui_sync", true, []string{"ui/worker.go"}, true, "uses concurrency"},
		{"ui_go_at_col0", true, []string{"ui/spawn.go"}, true, "uses concurrency"},
		{"ui_removed_concurrency", true, []string{"ui/cleaned_concurrency.go"}, true, "used concurrency"},
		{"ui_atomic", true, []string{"ui/atomic_import.go"}, true, "uses concurrency"},
		{"ui_parallel_test", true, []string{"ui/parallel_test.go"}, true, "uses concurrency"},
		{"ui_channel", true, []string{"ui/channel.go"}, true, "uses concurrency"},
		{"race_path_prefix", true, []string{"internal/platform/darwin/a"}, true, "matches internal/platform/"},
		{"go_mod", true, []string{"go.mod"}, true, "matches go.mod"},
		{"no_merge_base", false, nil, true, "no base revision"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, why := EvalConcurrency(tc.hasBase, tc.changed, DefaultRacePaths, re, readWork, readBase)
			if got != tc.want {
				t.Fatalf("EvalConcurrency() = (%v, %q), want %v", got, why, tc.want)
			}
			if tc.whySub != "" && !strings.Contains(why, tc.whySub) {
				t.Fatalf("why = %q, want substring %q", why, tc.whySub)
			}
		})
	}
}

func TestEvalGUINineCases(t *testing.T) {
	t.Parallel()
	osPats := map[string][]string{
		"darwin":  DefaultGUIPathsDarwin,
		"linux":   DefaultGUIPathsLinux,
		"windows": DefaultGUIPathsWindows,
	}

	tests := []struct {
		name       string
		hasBase    bool
		thisOS     string
		changed    []string
		wantLocal  bool
		wantManual []string
	}{
		{"docs_only", true, "darwin", []string{"docs/STATUS.md"}, false, nil},
		{"plain_ui", true, "darwin", []string{"ui/button.go"}, false, nil},
		{"darwin_only_on_darwin", true, "darwin", []string{"internal/platform/darwin/window_darwin.go"}, true, nil},
		{"darwin_only_on_linux", true, "linux", []string{"internal/platform/darwin/window_darwin.go"}, false, []string{"darwin"}},
		{"linux_only_on_darwin", true, "darwin", []string{"internal/platform/x11/window_linux.go"}, false, []string{"linux"}},
		{"windows_only_on_darwin", true, "darwin", []string{"internal/platform/win32/window_windows.go"}, false, []string{"windows"}},
		{"linux_and_windows_on_darwin", true, "darwin", []string{"scripts/linux/x11-test.sh", "scripts/windows/vm-test.sh"}, false, []string{"linux", "windows"}},
		{"common_platform_root", true, "darwin", []string{"internal/platform/platform.go"}, true, []string{"linux", "windows"}},
		{"common_gpu", true, "darwin", []string{"internal/gpu/renderer.go"}, true, []string{"linux", "windows"}},
		{"common_ui_runtime", true, "linux", []string{"ui/runtime.go"}, true, []string{"darwin", "windows"}},
		{"scripts_lib_shared", true, "darwin", []string{"scripts/lib/container-prune.sh"}, true, []string{"linux", "windows"}},
		{"no_merge_base", false, "darwin", nil, true, []string{"linux", "windows"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := EvalGUI(tc.hasBase, tc.changed, tc.thisOS, DefaultGUIPaths, osPats)
			if err != nil {
				t.Fatalf("EvalGUI error: %v", err)
			}
			if plan.RunLocal != tc.wantLocal {
				t.Errorf("RunLocal = %v, want %v (hits=%+v)", plan.RunLocal, tc.wantLocal, plan.Hits)
			}
			if !slices.Equal(plan.ManualOSes, tc.wantManual) {
				t.Errorf("ManualOSes = %v, want %v (hits=%+v)", plan.ManualOSes, tc.wantManual, plan.Hits)
			}
		})
	}
}

func TestSummarizeAndNormalizeExitCodes(t *testing.T) {
	t.Parallel()
	if c, l := NormalizeExitCode(0); c != 0 || l != "pass" {
		t.Fatalf("NormalizeExitCode(0) = (%d, %q)", c, l)
	}
	if c, l := NormalizeExitCode(2); c != 2 || l != "attention" {
		t.Fatalf("NormalizeExitCode(2) = (%d, %q)", c, l)
	}
	if c, l := NormalizeExitCode(137); c != 1 || l != "fail" {
		t.Fatalf("NormalizeExitCode(137) = (%d, %q)", c, l)
	}

	cases := []struct {
		name  string
		codes []int
		want  int
	}{
		{"all_pass", []int{0, 0, 0}, 0},
		{"one_attention", []int{0, 2, 0}, 2},
		{"fail_overrides_attention", []int{2, 1, 0}, 1},
		{"attention_after_fail", []int{1, 2}, 1},
	}
	for _, tc := range cases {
		var res []StepResult
		for _, c := range tc.codes {
			res = append(res, StepResult{Name: "s", Code: c})
		}
		if got := SummarizeExitCodes(res); got != tc.want {
			t.Errorf("%s: SummarizeExitCodes = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestDailyStatusAndAcceptBench(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	cfg, err := LoadConfig(DefaultManifest(), []string{"HOME=" + stateDir, "AMBI_TEST_STEPS_DAILY=race notify bench"})
	if err != nil {
		t.Fatal(err)
	}
	r := Runner{Manifest: DefaultManifest(), Config: cfg, StateDir: stateDir, Now: func() time.Time { return now }}
	if rc := r.CheckDailyStatus(io.Discard); rc != 2 {
		t.Fatalf("missing last-result rc = %d, want 2", rc)
	}
	plan := r.dailyPlan()
	for _, tc := range []struct {
		name, result, steps string
		plan                dailyPlan
		age                 time.Duration
		want                int
	}{
		{"fresh", "pass", "race=0 notify=0 bench=0", plan, 10 * time.Hour, 0},
		{"stale", "pass", "race=0 notify=0 bench=0", plan, 49 * time.Hour, 2},
		{"attention", "attention", "race=0 notify=0 bench=2", plan, 0, 2},
		{"failure", "fail", "race=0 notify=0 bench=1", plan, 0, 1},
		{"legacy", "pass", "race=0 notify=0 bench=0", dailyPlan{}, 0, 2},
		{"truncated", "pass", "race=0 notify=0", plan, 0, 2},
		{"duplicate", "pass", "race=0 race=0 bench=0", plan, 0, 2},
		{"contradiction", "pass", "race=0 notify=1 bench=accepted", plan, 0, 2},
	} {
		last := LastResult{Result: tc.result, Rev: "abc123", Time: now.Add(-tc.age).Unix(), Plan: tc.plan, Steps: tc.steps, Log: "/tmp/log"}
		if err := WriteLastResult(stateDir, last); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if rc := r.CheckDailyStatus(&buf); rc != tc.want {
			t.Errorf("%s rc = %d, want %d (%s)", tc.name, rc, tc.want, buf.String())
		}
	}

	for _, tc := range []struct {
		steps, wantSteps, result string
	}{
		{"race=0 notify=0 bench=1", "race=0 notify=0 bench=accepted", "pass"},
		{"race=0 notify=2 bench=1", "race=0 notify=2 bench=accepted", "attention"},
		{"race=1 notify=0 bench=2", "race=1 notify=0 bench=accepted", "fail"},
		{"race=0 bench=1", "race=0 bench=accepted", "fail"},
		{"race=accepted notify=0 bench=1", "race=accepted notify=0 bench=accepted", "fail"},
		{"race=0 notify=0", "race=0 notify=0", "fail"},
	} {
		last := LastResult{Result: "fail", Plan: plan, Steps: tc.steps}
		last.AcceptBenchSteps()
		if last.Steps != tc.wantSteps || last.Result != tc.result {
			t.Errorf("accept %q: got %q %q, want %q %q", tc.steps, last.Steps, last.Result, tc.wantSteps, tc.result)
		}
	}
}

func TestDailyCoverageSettings(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	plan := func(extra ...string) dailyPlan {
		t.Helper()
		cfg, err := LoadConfig(DefaultManifest(), append([]string{"HOME=" + home}, extra...))
		if err != nil {
			t.Fatal(err)
		}
		return (&Runner{Manifest: DefaultManifest(), Config: cfg}).dailyPlan()
	}
	base := plan()
	for _, override := range []string{
		"AMBI_TEST_STEPS_DAILY=notify", "AMBI_TEST_FUZZ_STEPS=1", "AMBI_TEST_FUZZ_RANDOM_SEEDS=5",
		"AMBI_TEST_LAYOUTCHECK_SEEDS=2", "AMBI_TEST_NOTIFY_SKIP=TestNew", "AMBI_TEST_METRICS_ALL=1",
		"AMBI_TEST_BENCH_GROUPS=frame", "AMBI_TEST_BENCH_GROUP_frame=ui 1x ^BenchmarkFrame$",
		"AMBI_TEST_BENCH_ALPHA=0.01", "AMBI_WGPU_LIB=/tmp/wgpu", "GOFLAGS=-short",
	} {
		if plan(override) == base {
			t.Errorf("daily coverage ignores %s", override)
		}
	}
	if plan("AMBI_TEST_FORCE=1", "AMBI_TEST_BASE=HEAD", "AMBI_TEST_STEPS=daily-status") != base {
		t.Error("run controls changed daily coverage")
	}
}

func TestShouldAdvanceLastPass(t *testing.T) {
	t.Parallel()
	planned := []string{"race", "metrics", "notify", "fuzz-explore", "bench"}
	allPass := []StepResult{
		{Name: "race", Code: 0},
		{Name: "metrics", Code: 0},
		{Name: "notify", Code: 0},
		{Name: "fuzz-explore", Code: 0},
		{Name: "bench", Code: 1}, // bench failure still allows last-pass to advance
	}
	if !ShouldAdvanceLastPass(planned, allPass) {
		t.Fatal("expected last-pass to advance when only bench failed")
	}

	nonBenchFail := slices.Clone(allPass)
	nonBenchFail[2].Code = 1
	if ShouldAdvanceLastPass(planned, nonBenchFail) {
		t.Fatal("last-pass must not advance when notify failed")
	}

	partial := allPass[:4]
	if ShouldAdvanceLastPass(planned, partial) {
		t.Fatal("last-pass must not advance when not all steps ran")
	}
}

func TestResolveStepsPoliciesAndCustom(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")

	makeRunner := func(extraEnv ...string) *Runner {
		env := append([]string{
			"HOME=" + dir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
		}, extraEnv...)
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			t.Fatal(err)
		}
		r, err := NewRunner(DefaultManifest(), cfg, dir, ioDiscard{}, ioDiscard{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// Default dev commit.
	tier, steps, name, fullDaily, err := makeRunner().ResolveSteps("")
	if err != nil || tier != TierCommit || name != "commit" || fullDaily || !slices.Equal(steps, []string{"check"}) {
		t.Fatalf("dev commit = (%q, %v, %q, %v, %v)", tier, steps, name, fullDaily, err)
	}

	// Full policy daily.
	tier, steps, name, fullDaily, err = makeRunner("AMBI_TEST_POLICY=full").ResolveSteps("daily")
	wantFullDaily := []string{"race", "metrics", "layoutcheck", "notify", "fuzz-explore", "bench", "profile-overhead"}
	if err != nil || tier != TierDaily || name != "daily" || !fullDaily || !slices.Equal(steps, wantFullDaily) {
		t.Fatalf("full daily = (%q, %v, %q, %v, %v)", tier, steps, name, fullDaily, err)
	}

	// Custom steps override.
	tier, steps, name, fullDaily, err = makeRunner("AMBI_TEST_STEPS=notify fuzz").ResolveSteps("stage")
	if err != nil || tier != TierStage || name != "stage-custom" || fullDaily || !slices.Equal(steps, []string{"notify", "fuzz"}) {
		t.Fatalf("custom stage = (%q, %v, %q, %v, %v)", tier, steps, name, fullDaily, err)
	}

	// Unknown step fails.
	if _, _, _, _, err := makeRunner("AMBI_TEST_STEPS=nope").ResolveSteps(""); err == nil {
		t.Fatal("expected error for unknown step")
	}
}

func TestListJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	rc := runCLI([]string{"list", "-json"}, []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
	}, dir, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("list -json rc = %d, stderr = %s", rc, stderr.String())
	}
	var out listOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if out.Policy != "dev" {
		t.Errorf("policy = %q, want dev", out.Policy)
	}
	if len(out.Policies) != 2 || len(out.Steps) != 15 || len(out.BenchGroups) != 27 {
		t.Errorf("unexpected counts: policies=%d steps=%d bench_groups=%d", len(out.Policies), len(out.Steps), len(out.BenchGroups))
	}
	stepByName := make(map[string]StepSpec, len(out.Steps))
	for _, s := range out.Steps {
		stepByName[s.Name] = s
	}
	wantMultiHosts := []Host{HostLocal, HostLinux, HostWindows}
	for _, name := range []string{"gui", "gui-if-touched"} {
		st, ok := stepByName[name]
		if !ok {
			t.Fatalf("missing step %q in list -json", name)
		}
		if st.Host != HostMulti || !slices.Equal(st.Hosts, wantMultiHosts) {
			t.Errorf("%s = (host=%q hosts=%v), want (%q, %v)", name, st.Host, st.Hosts, HostMulti, wantMultiHosts)
		}
	}
	if checkStep := stepByName["check"]; checkStep.Host != HostLocal || len(checkStep.Hosts) != 0 {
		t.Errorf("check step = (host=%q hosts=%v), want single host=local", checkStep.Host, checkStep.Hosts)
	}
	var textOut, textErr bytes.Buffer
	if textRC := runCLI([]string{"list"}, []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
	}, dir, &textOut, &textErr); textRC != 0 {
		t.Fatalf("list text rc = %d, stderr = %s", textRC, textErr.String())
	}
	if !strings.Contains(textOut.String(), "host=multi") || !strings.Contains(textOut.String(), "hosts=local,linux,windows") {
		t.Fatalf("text list missing multi host metadata:\n%s", textOut.String())
	}
	defaultGroups, optInGroups := 0, 0
	for _, g := range out.BenchGroups {
		if g.OptIn {
			optInGroups++
		} else {
			defaultGroups++
		}
	}
	if defaultGroups != 6 || optInGroups != 21 {
		t.Errorf("bench group split = (%d default, %d opt-in), want (6, 21)", defaultGroups, optInGroups)
	}
	if out.Bench.GOMAXPROCS != 2 || out.Bench.AllocRounds != 5 || out.Bench.NoisePct != 8 || out.Bench.NoiseRounds != 20 || out.Bench.MaxLoad != 3.0 || out.Bench.Wait != DefaultBenchWait {
		t.Errorf("unexpected bench defaults: %+v", out.Bench)
	}
	if v, ok := out.Settings["AMBI_TEST_KEEP_ENV"]; !ok || v != DefaultKeepEnv || !strings.Contains(v, "AMBI_CHECK_JOBS") {
		t.Errorf("AMBI_TEST_KEEP_ENV = (%q, %v), want %q with AMBI_CHECK_JOBS", v, ok, DefaultKeepEnv)
	}
	if v, ok := out.Settings["AMBI_TEST_LOCK_WAIT"]; !ok || v != DefaultLockWait {
		t.Errorf("AMBI_TEST_LOCK_WAIT = (%q, %v), want %q", v, ok, DefaultLockWait)
	}
	if v, ok := out.Settings["AMBI_TEST_LOCK_FILE"]; !ok || v != DefaultLockFile {
		t.Errorf("AMBI_TEST_LOCK_FILE = (%q, %v), want %q", v, ok, DefaultLockFile)
	}
	if v, ok := out.Settings["AMBI_TEST_METRICS_ALL"]; !ok || v != DefaultMetricsAll {
		t.Errorf("AMBI_TEST_METRICS_ALL = (%q, %v), want %q", v, ok, DefaultMetricsAll)
	}
}

func TestRunnerKeepGoingAndDailyStateInGitRepo(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepoWithMetrics(t)
	stateDir := t.TempDir()

	// Helper to run Runner with mocked step execution.
	runWithMock := func(extraEnv []string, tier string, handler func(workDir string, extraEnv []string, argv []string) int) (int, string, [][]string) {
		env := append([]string{
			"HOME=" + stateDir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
			"AMBI_TEST_DAILY_FETCH=0",
			"AMBI_TEST_DAILY_REV=HEAD",
		}, extraEnv...)
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.OS = "darwin"
		r.Now = func() time.Time { return time.Unix(1_700_000_000, 0).UTC() }
		var callsMu sync.Mutex
		var calls [][]string
		r.ExecStep = func(workDir string, stepEnv []string, _ io.Writer, argv []string) int {
			callsMu.Lock()
			calls = append(calls, append([]string(nil), argv...))
			callsMu.Unlock()
			return handler(workDir, stepEnv, argv)
		}
		r.RunBenchFunc = func(workDir, base string, groups []string, outDir string, _ io.Writer) int {
			argv := []string{"bench", base}
			callsMu.Lock()
			calls = append(calls, argv)
			callsMu.Unlock()
			return handler(workDir, []string{"AMBI_TEST_BENCH_OUT=" + outDir}, argv)
		}
		rc := r.RunTier(tier)
		return rc, out.String(), calls
	}

	// First daily run: bench sets baseline on first run, all pass -> last-result, bench-base, last-pass written.
	// metrics runs 6 go test invocations on darwin (./ui, ./internal/gpu, ./internal/cmd/profile-summary,
	// ./internal/platform/darwin frame signal, plus the 2 stage concurrency -race intersection commands);
	// layoutcheck runs ./internal/layout and ./ui (2 invocations).
	rc, out, calls := runWithMock(nil, "daily", func(_ string, _ []string, _ []string) int { return 0 })
	if rc != 0 {
		t.Fatalf("first daily rc = %d, want 0\n%s", rc, out)
	}
	if len(calls) != 11 { // race, metrics (x6), layoutcheck (x2), notify, fuzz-explore
		t.Fatalf("expected 9 external calls on first daily run, got %d: %v", len(calls), calls)
	}
	headCmd := exec.Command("git", "rev-parse", "HEAD")
	headCmd.Dir = repo
	headBytes, err := headCmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(headBytes))

	if bb, ok, _ := ReadStateLine(stateDir, "bench-base"); !ok || bb != head {
		t.Fatalf("bench-base = (%q, %v), want %q", bb, ok, head)
	}
	if lp, ok, _ := ReadStateLine(stateDir, "last-pass"); !ok || lp != head {
		t.Fatalf("last-pass = (%q, %v), want %q", lp, ok, head)
	}

	// Second daily run on same rev without AMBI_TEST_FORCE skips!
	rc, out, calls = runWithMock(nil, "daily", func(_ string, _ []string, _ []string) int {
		t.Error("expected skip without executing steps")
		return 1
	})
	if rc != 0 || len(calls) != 0 || !strings.Contains(out, "already tested") {
		t.Fatalf("repeat daily should skip: rc=%d calls=%d out=%s", rc, len(calls), out)
	}

	// With AMBI_TEST_FORCE=1 and bench failing (rc=1): overall=1, last-pass still advances, bench-base unchanged.
	if err := WriteStateLine(stateDir, "bench-base", "oldbase"); err != nil {
		t.Fatal(err)
	}
	rc, out, calls = runWithMock([]string{"AMBI_TEST_FORCE=1"}, "daily", func(_ string, _ []string, argv []string) int {
		if argv[0] == "bench" {
			return 1
		}
		return 0
	})
	if rc != 1 || len(calls) != 12 {
		t.Fatalf("forced daily with bench fail: rc=%d calls=%d\n%s", rc, len(calls), out)
	}
	if bb, _, _ := ReadStateLine(stateDir, "bench-base"); bb != "oldbase" {
		t.Fatalf("bench-base advanced on bench failure: %q", bb)
	}

	// accept-bench updates bench-base and promotes last-result from fail to pass.
	cfg, _ := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
	})
	var abOut bytes.Buffer
	abRunner, _ := NewRunner(DefaultManifest(), cfg, repo, &abOut, &abOut)
	abRunner.Now = func() time.Time { return time.Unix(1_700_000_060, 0).UTC() }
	if rc := abRunner.AcceptBench(""); rc != 0 {
		t.Fatalf("AcceptBench rc = %d: %s", rc, abOut.String())
	}
	if bb, _, _ := ReadStateLine(stateDir, "bench-base"); bb != head {
		t.Fatalf("bench-base after accept-bench = %q, want %q", bb, head)
	}
	if last, _, _ := ReadLastResult(stateDir); last.Result != "pass" || !strings.Contains(last.Steps, "bench=accepted") {
		t.Fatalf("last-result after accept-bench = %+v", last)
	}

	pass := func(_ string, _ []string, _ []string) int { return 0 }
	full := []string{"AMBI_TEST_POLICY=full"}
	if rc, out, _ := runWithMock(append(full, "AMBI_TEST_STEPS=daily-status"), "stage", pass); rc != 2 {
		t.Fatalf("full stage trusted dev daily: rc=%d\n%s", rc, out)
	}
	rc, out, calls = runWithMock(full, "daily", pass)
	if rc != 0 || len(calls) == 0 || calls[len(calls)-1][0] != "scripts/profile-selfcheck.sh" {
		t.Fatalf("full daily did not run profile-overhead: rc=%d calls=%v\n%s", rc, calls, out)
	}
	rc, out, calls = runWithMock(append(full, "AMBI_TEST_FUZZ_STEPS=17"), "daily", pass)
	if rc != 0 || len(calls) == 0 {
		t.Fatalf("changed coverage reused cached daily: rc=%d\n%s", rc, out)
	}

	// A failed bench leaves profile-overhead unrun. Acceptance is local to bench.
	rc, out, calls = runWithMock(append(full, "AMBI_TEST_KEEP_GOING=0", "AMBI_TEST_FORCE=1"), "daily", func(_ string, _ []string, argv []string) int {
		if argv[0] == "bench" {
			return 1
		}
		return 0
	})
	if rc != 1 || len(calls) == 0 || calls[len(calls)-1][0] != "bench" {
		t.Fatalf("full daily did not stop at bench: rc=%d calls=%v\n%s", rc, calls, out)
	}
	if rc := abRunner.AcceptBench(""); rc != 0 {
		t.Fatalf("accept-bench rc=%d: %s", rc, abOut.String())
	}
	if last, _, _ := ReadLastResult(stateDir); last.Result != "fail" || !strings.HasSuffix(last.Steps, "bench=accepted profile-overhead=not-run") {
		t.Fatalf("accept-bench promoted an incomplete daily: %+v", last)
	}
	if rc, out, calls := runWithMock(full, "daily", pass); rc != 0 || len(calls) == 0 {
		t.Fatalf("incomplete daily prevented rerun: rc=%d\n%s", rc, out)
	}

	// KEEP_GOING=0 stops at first failure.
	rc, _, calls = runWithMock([]string{"AMBI_TEST_STEPS=metrics notify fuzz", "AMBI_TEST_KEEP_GOING=0"}, "stage", func(_ string, _ []string, argv []string) int {
		if argv[0] == "go" {
			return 1
		}
		return 0
	})
	if rc != 1 || len(calls) != 1 {
		t.Fatalf("KEEP_GOING=0 expected 1 call and rc=1, got rc=%d calls=%d", rc, len(calls))
	}
}

func TestFormatShellEnvRoundTripInBash(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	dir := t.TempDir()
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_BENCH_GROUP_quote=ui 30x ^Benchmark'Test'$",
		"AMBI_VERIFY_INCREMENTAL=1",
	})
	if err != nil {
		t.Fatal(err)
	}
	script := cfg.FormatShellEnv() + `
if [[ -n ${AMBI_VERIFY_INCREMENTAL:-} ]]; then echo "LEAKED"; exit 1; fi
printf '%s\n' "$AMBI_TEST_BENCH_GROUP_quote"
printf '%s\n' "$AMBI_TEST_POLICY"
printf '%s\n' "$_AMBI_TEST_ENV_READY"
`
	cmd := exec.Command("bash", "-s")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "AMBI_VERIFY_INCREMENTAL=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash eval failed: %v\n%s", err, out)
	}
	normalized := strings.ReplaceAll(string(out), "\r\n", "\n")
	lines := strings.Split(strings.TrimSpace(normalized), "\n")
	want := []string{"ui 30x ^Benchmark'Test'$", "dev", "1"}
	if !slices.Equal(lines, want) {
		t.Fatalf("bash eval output = %v, want %v", lines, want)
	}
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-q", "-m", "init")
	return dir
}

func initTestGitRepoWithMetrics(t *testing.T) string {
	t.Helper()
	dir := initTestGitRepo(t)
	commitFiles := func(msg string, files map[string]string) {
		t.Helper()
		for rel, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", msg}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
	commitFiles("add metrics and plain ui", map[string]string{
		"ui/plain.go":                                       "package ui\nfunc Plain() int { return 1 }\n",
		"ui/metrics_sample_test.go":                         "//go:build ambi_metrics\n\npackage ui\n\nimport \"testing\"\n\nfunc TestUIMetricsSample(t *testing.T) {}\n",
		"internal/gpu/timing_sample_test.go":                "//go:build ambi_metrics\n\npackage gpu\n\nimport \"testing\"\n\nfunc TestGPUMetricsSample(t *testing.T) {}\n",
		"internal/cmd/profile-summary/main.go":              "package main\nfunc main() {}\n",
		"internal/layout/tree.go":                           "package layout\n",
		"internal/platform/darwin/feedback_sample_test.go":  "//go:build darwin && ambi_metrics\n\npackage darwin\n\nimport \"testing\"\n\nfunc TestDarwinFeedbackSample(t *testing.T) {}\n",
		"internal/platform/wayland/feedback_sample_test.go": "//go:build linux && ambi_metrics\n\npackage wayland\n\nimport \"testing\"\n\nfunc TestWaylandFeedbackSample(t *testing.T) {}\n",
		"internal/platform/x11/input_time_sample_test.go":   "//go:build linux && ambi_metrics\n\npackage x11\n\nimport \"testing\"\n\nfunc TestX11InputTimeSample(t *testing.T) {}\n",
	})
	return dir
}

func TestRunnerStageRaceScopeAndMetricsDiscovery(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepoWithMetrics(t)
	stateDir := t.TempDir()

	commitChange := func(msg, rel, body string) {
		t.Helper()
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", msg}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}

	type execRec struct {
		env  []string
		argv []string
	}
	runWith := func(tier string, extraEnv ...string) []execRec {
		t.Helper()
		env := append([]string{
			"HOME=" + stateDir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
			"AMBI_TEST_BASE=HEAD~1",
		}, extraEnv...)
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		r.OS = "darwin"
		var recs []execRec
		r.ExecStep = func(_ string, stepEnv []string, _ io.Writer, argv []string) int {
			recs = append(recs, execRec{
				env:  append([]string(nil), stepEnv...),
				argv: append([]string(nil), argv...),
			})
			return 0
		}
		if rc := r.RunTier(tier); rc != 0 {
			t.Fatalf("RunTier(%q) rc=%d\n%s", tier, rc, out.String())
		}
		return recs
	}

	// 1. Plain non-concurrent change in stage: race-if-touched runs non-race check,
	// and metrics runs targeted tests + darwin frame signal WITHOUT -race.
	commitChange("plain ui change", "ui/plain.go", "package ui\nfunc Plain() int { return 2 }\n")
	recs := runWith("stage", "AMBI_TEST_STEPS=race-if-touched metrics")
	if len(recs) != 5 {
		t.Fatalf("plain stage recs = %d, want 5: %+v", len(recs), recs)
	}
	if slices.Contains(recs[0].env, "RACE=1") {
		t.Errorf("plain stage should not set RACE=1: %v", recs[0].env)
	}
	for i := 1; i <= 4; i++ {
		if slices.Contains(recs[i].argv, "-race") {
			t.Errorf("metrics[%d] should not contain -race when race did not trigger: %v", i, recs[i].argv)
		}
	}
	if !slices.Equal(recs[1].argv, []string{"go", "test", "-count=1", "-tags", "ambi_metrics", "-run", "^(TestUIMetricsSample)$", "./ui"}) {
		t.Errorf("unexpected ui metrics argv: %v", recs[1].argv)
	}
	if !slices.Equal(recs[2].argv, []string{"go", "test", "-count=1", "-tags", "ambi_metrics", "-run", "^(TestGPUMetricsSample)$", "./internal/gpu"}) {
		t.Errorf("unexpected gpu metrics argv: %v", recs[2].argv)
	}
	if !slices.Equal(recs[3].argv, []string{"go", "test", "-count=1", "-tags", "ambi_metrics", "./internal/cmd/profile-summary"}) {
		t.Errorf("unexpected profile-summary metrics argv: %v", recs[3].argv)
	}
	if !slices.Equal(recs[4].argv, []string{"go", "test", "-count=1", "-tags", "ambi_metrics", "-run", "^(TestDarwinFeedbackSample|TestLinkFrameSignal)$", "./internal/platform/darwin"}) {
		t.Errorf("unexpected darwin frame signal argv: %v", recs[4].argv)
	}

	// 2. Concurrent change in stage: race-if-touched sets RACE=1 and RACE_SCOPE=stage,
	// and subsequent metrics calls include -race + platform frame signal + the 2
	// concurrency intersection commands under AMBI_VERIFY_INCREMENTAL=1.
	commitChange("concurrent ui change", "ui/worker.go", "package ui\nimport \"sync\"\nvar _ sync.Mutex\n")
	recs = runWith("stage", "AMBI_TEST_STEPS=race-if-touched metrics")
	if len(recs) != 7 {
		t.Fatalf("concurrent stage recs = %d, want 7: %+v", len(recs), recs)
	}
	if !slices.Contains(recs[0].env, "RACE=1") || !slices.Contains(recs[0].env, "RACE_SCOPE=stage") {
		t.Errorf("concurrent stage check missing RACE=1 / RACE_SCOPE=stage: %v", recs[0].env)
	}
	for i := 1; i <= 6; i++ {
		if !slices.Contains(recs[i].argv, "-race") {
			t.Errorf("metrics[%d] missing -race after race-if-touched triggered: %v", i, recs[i].argv)
		}
	}
	for i := 5; i <= 6; i++ {
		if !slices.Contains(recs[i].env, "AMBI_VERIFY_INCREMENTAL=1") {
			t.Errorf("concurrency intersection[%d] missing AMBI_VERIFY_INCREMENTAL=1: %v", i, recs[i].env)
		}
	}
	if !slices.Contains(recs[6].argv, "^TestIncrementalRandomChanges$/^threaded$") {
		t.Errorf("expected threaded fuzz regex in concurrency intersection, got %v", recs[6].argv)
	}

	// 3. Explicit race step under stage vs daily sets RACE_SCOPE=stage vs RACE_SCOPE=full.
	recs = runWith("stage", "AMBI_TEST_POLICY=full", "AMBI_TEST_STEPS=race metrics")
	if len(recs) != 7 {
		t.Fatalf("full stage race+metrics recs = %d, want 7: %+v", len(recs), recs)
	}
	if !slices.Contains(recs[0].env, "RACE=1") || !slices.Contains(recs[0].env, "RACE_SCOPE=stage") {
		t.Errorf("full policy stage race missing RACE_SCOPE=stage: %v", recs[0].env)
	}
	for i := 1; i <= 6; i++ {
		if !slices.Contains(recs[i].argv, "-race") {
			t.Errorf("stage metrics[%d] after race missing -race: %v", i, recs[i].argv)
		}
	}

	recs = runWith("daily", "AMBI_TEST_DAILY_FETCH=0", "AMBI_TEST_DAILY_REV=HEAD", "AMBI_TEST_FORCE=1", "AMBI_TEST_STEPS=race metrics")
	if len(recs) != 7 {
		t.Fatalf("daily race+metrics recs = %d, want 7: %+v", len(recs), recs)
	}
	if !slices.Contains(recs[0].env, "RACE=1") || !slices.Contains(recs[0].env, "RACE_SCOPE=full") {
		t.Errorf("daily race missing RACE_SCOPE=full: %v", recs[0].env)
	}
	for i := 1; i <= 6; i++ {
		if !slices.Contains(recs[i].argv, "-race") {
			t.Errorf("daily metrics[%d] after race missing -race: %v", i, recs[i].argv)
		}
	}

	// 4. Escape hatch AMBI_TEST_METRICS_ALL=1 falls back to running full packages without -run.
	recs = runWith("stage", "AMBI_TEST_STEPS=metrics", "AMBI_TEST_METRICS_ALL=1")
	if len(recs) != 2 || !slices.Equal(recs[0].argv, []string{"go", "test", "-count=1", "-tags", "ambi_metrics", "./ui", "./internal/gpu", "./internal/cmd/profile-summary"}) ||
		!slices.Equal(recs[1].argv, []string{"go", "test", "-count=1", "-tags", "ambi_metrics", "-run", "^(TestDarwinFeedbackSample|TestLinkFrameSignal)$", "./internal/platform/darwin"}) {
		t.Errorf("AMBI_TEST_METRICS_ALL=1 argv = %+v", recs)
	}

	// 5. Linux OS branch runs wayland and x11 frame signal tests.
	cfgLinux, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
		"AMBI_TEST_STEPS=metrics",
	})
	if err != nil {
		t.Fatal(err)
	}
	var linuxOut bytes.Buffer
	rLinux, err := NewRunner(DefaultManifest(), cfgLinux, repo, &linuxOut, &linuxOut)
	if err != nil {
		t.Fatal(err)
	}
	rLinux.OS = "linux"
	var linuxRecs [][]string
	rLinux.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		linuxRecs = append(linuxRecs, append([]string(nil), argv...))
		return 0
	}
	if rc := rLinux.RunTier("stage"); rc != 0 {
		t.Fatalf("linux metrics rc=%d\n%s", rc, linuxOut.String())
	}
	if len(linuxRecs) != 5 ||
		!slices.Equal(linuxRecs[3], []string{"go", "test", "-count=1", "-tags", "ambi_metrics", "-run", "^(TestWaylandFeedbackSample|TestFrameSignal)$", "./internal/platform/wayland"}) ||
		!slices.Equal(linuxRecs[4], []string{"go", "test", "-count=1", "-tags", "ambi_metrics", "-run", "^(TestX11InputTimeSample|TestX11FrameSignal)$", "./internal/platform/x11"}) {
		t.Errorf("unexpected linux metrics calls: %+v", linuxRecs)
	}

	// 6. Zero discovered tests in a target package must fail explicitly rather than passing silently.
	emptyUIRepo := initTestGitRepo(t)
	if err := os.MkdirAll(filepath.Join(emptyUIRepo, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyUIRepo, "ui", "plain_test.go"), []byte("package ui\nimport \"testing\"\nfunc TestPlain(t *testing.T){}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgEmpty, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
		"AMBI_TEST_STEPS=metrics",
	})
	if err != nil {
		t.Fatal(err)
	}
	var emptyOut bytes.Buffer
	rEmpty, err := NewRunner(DefaultManifest(), cfgEmpty, emptyUIRepo, &emptyOut, &emptyOut)
	if err != nil {
		t.Fatal(err)
	}
	rEmpty.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		t.Fatal("metrics with 0 discovered tests must not execute go test")
		return 0
	}
	if rc := rEmpty.RunTier("stage"); rc != 1 || !strings.Contains(emptyOut.String(), "discovered 0 ambi_metrics tests") {
		t.Fatalf("expected rc=1 and explicit error on 0 discovered tests, got rc=%d\n%s", rc, emptyOut.String())
	}
}

func TestRunnerProfileOverheadExclusiveLock(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires process spawning")
	}
	repo := initTestGitRepo(t)
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	lockPath := filepath.Join(stateDir, "exclusive.lock")

	// 1. When exclusive lock is held and AMBI_TEST_LOCK_WAIT=0, profile-overhead fails fast.
	cmd, holderPID := startLockHelperProcess(t, lockPath, "bench", 30*time.Second)
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_DAILY_FETCH=0",
		"AMBI_TEST_DAILY_REV=HEAD",
		"AMBI_TEST_FORCE=1",
		"AMBI_TEST_LOCK_FILE=" + lockPath,
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_STEPS=profile-overhead",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	r.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		called = true
		return 0
	}
	if rc := r.RunTier("daily"); rc != 1 {
		t.Fatalf("blocked profile-overhead rc = %d, want 1\n%s", rc, out.String())
	}
	if called {
		t.Fatal("profile-overhead must not run command when lock is held")
	}
	if !strings.Contains(out.String(), "pid="+strconv.Itoa(holderPID)) {
		t.Fatalf("expected holder pid=%d in output:\n%s", holderPID, out.String())
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()

	// 2. When lock is free, profile-overhead holds the lock during execution and releases it on return.
	out.Reset()
	sawHeld := false
	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		held, meta, err := ProbeExclusiveLock(lockPath)
		if err != nil {
			t.Fatalf("ProbeExclusiveLock during profile-overhead: %v", err)
		}
		if held && meta.Step == "profile-overhead" && meta.Tier == "daily" {
			sawHeld = true
		}
		return 0
	}
	if rc := r.RunTier("daily"); rc != 0 {
		t.Fatalf("profile-overhead rc = %d, want 0\n%s", rc, out.String())
	}
	if !sawHeld {
		t.Fatal("expected profile-overhead to hold exclusive lock during execution")
	}
	if held, _, err := ProbeExclusiveLock(lockPath); err != nil || held {
		t.Fatalf("exclusive lock leaked after profile-overhead: held=%v err=%v", held, err)
	}
}

func TestRunnerLoadsStep(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires process spawning")
	}
	repo := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	lockPath := filepath.Join(stateDir, "exclusive.lock")
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_DAILY_FETCH=0",
		"AMBI_TEST_DAILY_REV=HEAD",
		"AMBI_TEST_FORCE=1",
		"AMBI_TEST_LOCK_FILE=" + lockPath,
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_STEPS=loads",
		"AMBI_TEST_LOADS=scripts/load-matrix.sh linux",
		"AMBI_TEST_LOAD_DURATION=7s",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	var gotEnv, gotArgv []string
	sawHeld := false
	r.ExecStep = func(_ string, env []string, _ io.Writer, argv []string) int {
		gotEnv, gotArgv = env, argv
		held, meta, err := ProbeExclusiveLock(lockPath)
		sawHeld = err == nil && held && meta.Step == "loads"
		return 2
	}
	if rc := r.RunTier("daily"); rc != 2 {
		t.Fatalf("loads rc = %d, want 2 (needs a person)\n%s", rc, out.String())
	}
	if !slices.Equal(gotArgv, []string{"scripts/load-matrix.sh", "linux"}) {
		t.Errorf("argv = %q", gotArgv)
	}
	if len(gotEnv) != 2 || !strings.HasPrefix(gotEnv[0], "AMBI_LOAD_OUT="+stateDir) || !strings.HasSuffix(filepath.ToSlash(gotEnv[0]), "/loads") || gotEnv[1] != "AMBI_LOAD_DURATION=7s" {
		t.Errorf("env = %q", gotEnv)
	}
	if !sawHeld {
		t.Error("loads must hold the exclusive lock while the loads run")
	}
	if held, _, err := ProbeExclusiveLock(lockPath); err != nil || held {
		t.Fatalf("exclusive lock leaked after loads: held=%v err=%v", held, err)
	}
}

func TestLinkThirdPartyFallbackToMainRepo(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("symlink test uses Unix symlinks without elevated privilege")
	}
	mainRepo := initTestGitRepo(t)
	for _, rel := range []string{
		"third_party/wgpu/darwin-arm64/libwgpu_native.dylib",
		"third_party/accesskit/darwin-arm64/libaccesskit.dylib",
		"third_party/webview2/windows-amd64/WebView2Loader.dll",
	} {
		p := filepath.Join(mainRepo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("fake-lib:"+rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Create a linked git worktree that has no local third_party/ directory.
	wtDir := filepath.Join(t.TempDir(), "wt")
	cmd := exec.Command("git", "worktree", "add", "--detach", "-q", wtDir, "HEAD")
	cmd.Dir = mainRepo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		rm := exec.Command("git", "worktree", "remove", "--force", wtDir)
		rm.Dir = mainRepo
		_ = rm.Run()
	})

	treeDir := filepath.Join(t.TempDir(), "rev-tree")
	if err := os.MkdirAll(treeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	linkThirdParty(wtDir, treeDir, io.Discard)

	linkedFile := filepath.Join(treeDir, "third_party", "wgpu", "darwin-arm64", "libwgpu_native.dylib")
	data, err := os.ReadFile(linkedFile)
	if err != nil {
		t.Fatalf("read symlinked third_party fallback file: %v", err)
	}
	if string(data) != "fake-lib:third_party/wgpu/darwin-arm64/libwgpu_native.dylib" {
		t.Fatalf("linked content = %q, want wgpu content", string(data))
	}

	// Verify cmd/ambi-dependencies verify passes -target windows-amd64 for webview2
	// so non-Windows hosts still verify and symlink webview2 from mainRoot.
	verifiedTree := filepath.Join(t.TempDir(), "verified-tree")
	verifyLog := filepath.Join(t.TempDir(), "verify-args.log")
	verifyMain := filepath.Join(verifiedTree, "cmd", "ambi-dependencies", "main.go")
	if err := os.MkdirAll(filepath.Dir(verifyMain), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verifiedTree, "go.mod"), []byte("module example.com/verified\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mockVerifySrc := "package main\n" +
		"import (\n\t\"os\"\n\t\"strings\"\n)\n" +
		"func main() {\n" +
		"\tf, err := os.OpenFile(" + strconv.Quote(verifyLog) + ", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)\n" +
		"\tif err != nil { os.Exit(2) }\n" +
		"\t_, _ = f.WriteString(strings.Join(os.Args[1:], \" \") + \"\\n\")\n" +
		"\t_ = f.Close()\n" +
		"}\n"
	if err := os.WriteFile(verifyMain, []byte(mockVerifySrc), 0o644); err != nil {
		t.Fatal(err)
	}
	var verifiedErr bytes.Buffer
	linkThirdParty(wtDir, verifiedTree, &verifiedErr)
	if verifiedErr.Len() != 0 {
		t.Fatalf("unexpected linkThirdParty errors: %s", verifiedErr.String())
	}
	for _, rel := range []string{
		"third_party/wgpu/darwin-arm64/libwgpu_native.dylib",
		"third_party/accesskit/darwin-arm64/libaccesskit.dylib",
		"third_party/webview2/windows-amd64/WebView2Loader.dll",
	} {
		gotData, err := os.ReadFile(filepath.Join(verifiedTree, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("expected symlinked %s in verifiedTree: %v", rel, err)
		}
		if string(gotData) != "fake-lib:"+rel {
			t.Fatalf("verifiedTree %s content = %q", rel, string(gotData))
		}
	}
	loggedArgsBytes, err := os.ReadFile(verifyLog)
	if err != nil {
		t.Fatalf("read verify args log: %v", err)
	}
	loggedArgs := string(loggedArgsBytes)
	if !strings.Contains(loggedArgs, "verify -components webview2 -dir ") || !strings.Contains(loggedArgs, "-components webview2") || !strings.Contains(loggedArgs, "-target windows-amd64") {
		t.Fatalf("expected webview2 verify invocation with -target windows-amd64, got:\n%s", loggedArgs)
	}
	for _, line := range strings.Split(strings.TrimSpace(loggedArgs), "\n") {
		if strings.Contains(line, "-components webview2") && !strings.Contains(line, "-target windows-amd64") {
			t.Fatalf("webview2 verify call missing -target windows-amd64: %q", line)
		}
		if (strings.Contains(line, "-components wgpu") || strings.Contains(line, "-components accesskit")) && strings.Contains(line, "-target") {
			t.Fatalf("host-default verify call unexpectedly passed -target: %q", line)
		}
	}

	// If treeDir has cmd/ambi-dependencies and verify fails (version/SHA mismatch),
	// main repo third_party must NOT be symlinked.
	mismatchTree := filepath.Join(t.TempDir(), "mismatch-tree")
	depsMain := filepath.Join(mismatchTree, "cmd", "ambi-dependencies", "main.go")
	if err := os.MkdirAll(filepath.Dir(depsMain), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mismatchTree, "go.mod"), []byte("module example.com/mismatch\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(depsMain, []byte("package main\nimport \"os\"\nfunc main() { os.Stderr.WriteString(\"sha mismatch\"); os.Exit(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var errBuf bytes.Buffer
	linkThirdParty(wtDir, mismatchTree, &errBuf)
	if _, err := os.Lstat(filepath.Join(mismatchTree, "third_party", "wgpu")); !os.IsNotExist(err) {
		t.Fatalf("mismatched main repo third_party must not be symlinked, got err=%v", err)
	}
	if !strings.Contains(errBuf.String(), "skipping main repo") {
		t.Fatalf("expected version-mismatch warning, got %q", errBuf.String())
	}
}

func TestCleanupStackConcurrentLIFOAndIdempotent(t *testing.T) {
	t.Parallel()
	// Edge checks on nil stack / nil fn must not panic.
	var nilStack *cleanupStack
	nilStack.push(func() {})()
	nilStack.runAll()

	var stack cleanupStack
	stack.push(nil)()

	// Concurrent push + selective unregister under -race.
	var wg sync.WaitGroup
	var mu sync.Mutex
	var concRan int
	for i := range 32 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			unreg := stack.push(func() {
				mu.Lock()
				concRan++
				mu.Unlock()
			})
			if idx%2 == 0 {
				unreg()
			}
		}(i)
	}
	wg.Wait()
	stack.runAll()
	if concRan != 16 {
		t.Fatalf("concurrent remaining cleanups ran %d times, want 16", concRan)
	}

	// Sequential push verifies strict LIFO order, unregister skips entry, and
	// repeated runAll is idempotent.
	var order []string
	stack.push(func() { order = append(order, "worktree") })
	u2 := stack.push(func() { order = append(order, "skipped") })
	stack.push(func() { order = append(order, "lock") })
	stack.push(func() { order = append(order, "bench-temp") })
	u2()

	stack.runAll()
	want := []string{"bench-temp", "lock", "worktree"}
	if !slices.Equal(order, want) {
		t.Fatalf("LIFO cleanup order = %v, want %v", order, want)
	}
	stack.runAll()
	u2()
	if !slices.Equal(order, want) {
		t.Fatalf("repeated runAll should be idempotent: got %v, want %v", order, want)
	}
}

func TestDefaultFuzzTestsStaticGuard(t *testing.T) {
	t.Parallel()
	fuzzRe := regexp.MustCompile(DefaultFuzzTests)
	uiDir := filepath.Join("..", "..", "..", "ui")
	entries, err := os.ReadDir(uiDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			t.Skip("ui/ removed during next transition")
		}
		t.Fatalf("read ui dir: %v", err)
	}

	fset := token.NewFileSet()
	topFuncs := make(map[string]*ast.FuncDecl)
	reverseDeps := make(map[string]map[string]bool)
	var testFuncs []string

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(uiDir, e.Name()), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name == nil {
				continue
			}
			topFuncs[fn.Name.Name] = fn
			if strings.HasPrefix(fn.Name.Name, "Test") {
				testFuncs = append(testFuncs, fn.Name.Name)
			}
		}
	}

	for caller, fn := range topFuncs {
		if fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sel, isSel := n.(*ast.SelectorExpr)
			if isSel {
				// Visit receiver expression, but skip selector field identifier so
				// struct fields do not shadow package-level function names.
				ast.Inspect(sel.X, func(inner ast.Node) bool {
					if id, ok := inner.(*ast.Ident); ok && topFuncs[id.Name] != nil {
						if reverseDeps[id.Name] == nil {
							reverseDeps[id.Name] = make(map[string]bool)
						}
						reverseDeps[id.Name][caller] = true
					}
					return true
				})
				return false
			}
			id, ok := n.(*ast.Ident)
			if ok && topFuncs[id.Name] != nil {
				if reverseDeps[id.Name] == nil {
					reverseDeps[id.Name] = make(map[string]bool)
				}
				reverseDeps[id.Name][caller] = true
			}
			return true
		})
	}

	// Reverse BFS from incrementalSteps computes the transitive closure of every
	// top-level Test* that calls or passes a reference to incrementalSteps.
	visited := map[string]bool{"incrementalSteps": true}
	queue := []string{"incrementalSteps"}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for caller := range reverseDeps[cur] {
			if !visited[caller] {
				visited[caller] = true
				queue = append(queue, caller)
			}
		}
	}

	matchedReachable := 0
	for _, name := range testFuncs {
		if !visited[name] {
			continue
		}
		matchedReachable++
		if !fuzzRe.MatchString(name) {
			t.Errorf("test %s reaches incrementalSteps transitively but does not match DefaultFuzzTests (%s)", name, DefaultFuzzTests)
		}
	}
	if matchedReachable < 8 {
		t.Fatalf("expected at least 8 incremental fuzz tests reaching incrementalSteps, got %d", matchedReachable)
	}
}

func TestInputInjectionLinuxGUIGroups(t *testing.T) {
	t.Parallel()
	step, ok := findStep(DefaultManifest(), "gui-if-touched")
	if !ok {
		t.Fatal("missing gui-if-touched")
	}
	for _, changed := range [][]string{
		{"internal/inputinject/inputinject.go"},
		{"internal/cmd/inputprobe/main.go"},
		{"internal/inputinject/x11_linux.go"},
		{"internal/inputinject/x11_linux.go", "scripts/linux/wayland-test.sh"},
	} {
		plan, err := EvalGUI(true, changed, "linux", step.Trigger.Paths, step.Trigger.OSPaths)
		if err != nil || !plan.RunLocal {
			t.Fatalf("%v: Linux GUI plan = %+v, err = %v", changed, plan, err)
		}
		// The x11 group runs the injection tests in ./e2e, including via all.
		cmd := narrowLinuxGUICmd(strings.Fields(DefaultGUILinux), plan, true, changed, step.Trigger.OSPaths["linux"])
		if !slices.Contains(expandContainerGroups(cmd[1:]), "x11") {
			t.Errorf("%v: %v omits x11", changed, cmd)
		}
	}
}

func TestDefaultGUIPathsWhitelistAndRepoSelfCheck(t *testing.T) {
	t.Parallel()
	osPats := map[string][]string{
		"darwin":  DefaultGUIPathsDarwin,
		"linux":   DefaultGUIPathsLinux,
		"windows": DefaultGUIPathsWindows,
	}

	cases := []struct {
		path       string
		wantCommon bool
		wantOS     string
	}{
		// Positives
		{"internal/inputinject/chord.go", true, ""},
		{"internal/inputinject/inputinject.go", true, ""},
		{"internal/inputinject/other.go", true, ""},
		{"internal/cmd/inputprobe/main.go", true, ""},
		{"internal/inputinject/darwin.go", false, "darwin"},
		{"internal/inputinject/windows.go", false, "windows"},
		{"internal/inputinject/x11_linux.go", false, "linux"},
		{"internal/platform/ffi_guard.go", true, ""},
		{"internal/platform/file_handle.go", true, ""},
		{"internal/platform/locale.go", true, ""},
		{"internal/platform/menu_helpers.go", true, ""},
		{"internal/platform/outbound_barrier.go", true, ""},
		{"internal/platform/paste.go", true, ""},
		{"internal/platform/linuxwpe/webview_linux.go", false, "linux"},
		{"ui/render_scope_darwin.go", false, "darwin"},
		{"ui/platform_windows.go", false, "windows"},
		{"ui/agentlisten_windows.go", false, "windows"},
		{"ui/agentlisten_unix.go", true, ""},
		{"ui/profile_start_windows.go", false, "windows"},
		{"internal/platform/singleinstance/singleinstance_unix.go", true, ""},
		{"internal/nativedeps/manifest.go", true, ""},
		{"cmd/ambi-dependencies/fetch.go", true, ""},
		{"ui/webview.go", true, ""},
		{"ui/webview_dialog.go", true, ""},
		{"ui/tray_panel.go", true, ""},
		{"ui/gpu_context.go", true, ""},
		{"ui/gpu_metal_darwin.go", false, "darwin"},
		{"ui/gpu_metal_unsupported.go", true, ""},
		{"ui/gpu_wgpu.go", true, ""},
		{"ui/render_threaded.go", true, ""},
		{"ui/screenshot_context.go", true, ""},
		{"ui/screenshot_none.go", true, ""},
		{"ui/notification.go", true, ""},
		// Negatives (*_test.go, headless shims, pure Go UI files)
		{"ui/webview_headless.go", false, ""},
		{"ui/webview_test.go", false, ""},
		{"ui/webview_composited_test.go", false, ""},
		{"ui/window_geometry_test.go", false, ""},
		{"ui/agentlisten_other_test.go", false, ""},
		{"ui/agentlisten_unix_test.go", false, ""},
		{"ui/gpu_fault_test.go", false, ""},
		{"ui/tray_test.go", false, ""},
		{"ui/platform_windows_test.go", false, ""},
		{"ui/headless.go", false, ""},
		{"ui/headless_drag.go", false, ""},
		{"internal/inputinject/inputinject_test.go", false, ""},
		{"internal/cmd/inputprobe/main_test.go", false, ""},
		{"ui/titlebar_headless.go", false, ""},
		{"ui/screenshot.go", false, ""},
		{"internal/platform/ffi_guard_test.go", false, ""},
		{"internal/platform/file_handle_test.go", false, ""},
		{"internal/platform/geometry_test.go", false, ""},
		{"internal/platform/menu_helpers_test.go", false, ""},
		{"internal/platform/outbound_barrier_test.go", false, ""},
		{"internal/platform/paste_locale_test.go", false, ""},
		{"internal/platform/singleinstance/singleinstance_test.go", false, ""},
		{"internal/nativedeps/manifest_test.go", false, ""},
		{"cmd/ambi-dependencies/main_test.go", false, ""},
	}
	for _, tc := range cases {
		plan, err := EvalGUI(true, []string{tc.path}, "darwin", DefaultGUIPaths, osPats)
		if err != nil {
			t.Fatalf("%s: EvalGUI error: %v", tc.path, err)
		}
		gotAny := plan.RunLocal || len(plan.ManualOSes) > 0
		if !tc.wantCommon && tc.wantOS == "" {
			if gotAny {
				t.Errorf("%s matched GUI paths unexpectedly (hits=%+v)", tc.path, plan.Hits)
			}
			continue
		}
		if tc.wantCommon {
			if !plan.RunLocal || len(plan.ManualOSes) != 2 {
				t.Errorf("%s expected common match across all 3 OSes, got %+v", tc.path, plan)
			}
			continue
		}
		switch tc.wantOS {
		case "darwin":
			if !plan.RunLocal || len(plan.ManualOSes) != 0 {
				t.Errorf("%s expected darwin match only, got %+v", tc.path, plan)
			}
		default:
			if plan.RunLocal || !slices.Equal(plan.ManualOSes, []string{tc.wantOS}) {
				t.Errorf("%s expected %s match only, got %+v", tc.path, tc.wantOS, plan)
			}
		}
	}

	// Repository scan guard on mixed packages: zero *_test.go / headless shims match,
	// and all non-test production files in dedicated platform/GUI namespaces match.
	repoRoot := filepath.Join("..", "..", "..")
	matchesAnyGUI := func(rel string) bool {
		plan, err := EvalGUI(true, []string{rel}, "darwin", DefaultGUIPaths, osPats)
		if err != nil {
			t.Fatalf("EvalGUI(%s): %v", rel, err)
		}
		return plan.RunLocal || len(plan.ManualOSes) > 0
	}

	mixedDirs := []string{
		"ui",
		"internal/inputinject",
		"internal/cmd/inputprobe",
		"internal/platform",
		"internal/platform/singleinstance",
		"internal/nativedeps",
		"cmd/ambi-dependencies",
	}
	for _, dirRel := range mixedDirs {
		entries, err := os.ReadDir(filepath.Join(repoRoot, filepath.FromSlash(dirRel)))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && (dirRel == "ui" || dirRel == "internal/cmd/inputprobe") {
				t.Logf("skipping missing %s during next transition", dirRel)
				continue
			}
			t.Fatalf("read %s: %v", dirRel, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			rel := dirRel + "/" + e.Name()
			matched := matchesAnyGUI(rel)
			if strings.HasSuffix(e.Name(), "_test.go") || strings.Contains(e.Name(), "headless") {
				if matched {
					t.Errorf("test/headless file %s must not match DefaultGUIPaths*", rel)
				}
				continue
			}
			// Guard against new platform/GUI production files in known namespaces falling through.
			mustMatch := dirRel != "ui" ||
				strings.HasPrefix(e.Name(), "platform_") ||
				strings.HasPrefix(e.Name(), "webview") ||
				strings.HasPrefix(e.Name(), "tray") ||
				strings.HasPrefix(e.Name(), "window_") ||
				strings.HasPrefix(e.Name(), "gpu_") ||
				strings.HasPrefix(e.Name(), "render_") ||
				strings.HasPrefix(e.Name(), "screenshot_") ||
				strings.HasPrefix(e.Name(), "agentlisten") ||
				strings.HasSuffix(e.Name(), "_windows.go")
			if mustMatch && !matched {
				t.Errorf("GUI production file %s is not matched by DefaultGUIPaths*", rel)
			}
		}
	}
}

func TestDefaultBenchGroupsValidation(t *testing.T) {
	t.Parallel()
	if len(DefaultBenchGroups) != 27 {
		t.Fatalf("len(DefaultBenchGroups) = %d, want 27", len(DefaultBenchGroups))
	}
	repoRoot := filepath.Join("..", "..", "..")
	seen := make(map[string]bool)
	pkgBenchNames := make(map[string][]string)

	loadPkgBenchs := func(pkg string) []string {
		if list, ok := pkgBenchNames[pkg]; ok {
			return list
		}
		pkgDir := filepath.Join(repoRoot, filepath.FromSlash(pkg))
		entries, err := os.ReadDir(pkgDir)
		if err != nil {
			t.Fatalf("bench package %s missing: %v", pkg, err)
		}
		fset := token.NewFileSet()
		var names []string
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, filepath.Join(pkgDir, e.Name()), nil, 0)
			if err != nil {
				t.Fatalf("parse %s/%s: %v", pkg, e.Name(), err)
			}
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if ok && fn.Recv == nil && fn.Name != nil && strings.HasPrefix(fn.Name.Name, "Benchmark") {
					names = append(names, fn.Name.Name)
				}
			}
		}
		pkgBenchNames[pkg] = names
		return names
	}

	for _, g := range DefaultBenchGroups {
		if seen[g.Name] {
			t.Errorf("duplicate bench group %q", g.Name)
		}
		seen[g.Name] = true
		topPat := strings.Split(g.BenchRegex, "/")[0]
		re, err := regexp.Compile(topPat)
		if err != nil {
			t.Errorf("group %s invalid regex %q: %v", g.Name, g.BenchRegex, err)
			continue
		}
		pkgDir := filepath.Join(repoRoot, filepath.FromSlash(g.Package))
		if _, err := os.Stat(pkgDir); errors.Is(err, os.ErrNotExist) &&
			(g.Package == "ui" || g.Package == "chart" || g.Package == "internal/loads" || strings.HasPrefix(g.Package, "internal/loads/")) {
			t.Logf("skipping benchmark source scan for missing %s during next transition", g.Package)
		} else {
			names := loadPkgBenchs(g.Package)
			if !slices.ContainsFunc(names, re.MatchString) {
				// M2.5a-1 ports static charts before M2.5a-2 migrates interactive/scroll
				// benchmarks; remove this transition branch once M2.5a-2 lands.
				if _, uiErr := os.Stat(filepath.Join(repoRoot, "ui")); g.Package == "chart" && errors.Is(uiErr, os.ErrNotExist) {
					t.Logf("skipping benchmark source scan for %s (%s) while M2.5a-2 interactive/scroll chart benchmarks await migration during next transition", g.Package, g.Name)
				} else {
					t.Errorf("bench group %s (%s) matched 0 benchmarks in %s", g.Name, g.BenchRegex, g.Package)
				}
			}
		}
		if g.Name == "date" {
			for _, want := range []string{"BenchmarkDateControls", "BenchmarkRangeCalendarFlip"} {
				if !re.MatchString(want) {
					t.Errorf("date group %q must match %s", g.BenchRegex, want)
				}
			}
		}
		if g.Name == "chart" {
			for _, want := range []string{"BenchmarkHoverLine", "BenchmarkHoverArea", "BenchmarkFirstDrawLine", "BenchmarkFirstDrawArea", "BenchmarkXYChartSummary", "BenchmarkChartPathScroll"} {
				if !re.MatchString(want) {
					t.Errorf("chart group %q must match %s", g.BenchRegex, want)
				}
			}
			if re.MatchString("BenchmarkChartNineGridColdScroll") {
				t.Errorf("chart group %q must exclude second-scale BenchmarkChartNineGridColdScroll", g.BenchRegex)
			}
		}
		if g.Name == "chart_cold_scroll" {
			if !re.MatchString("BenchmarkChartNineGridColdScroll") {
				t.Errorf("chart_cold_scroll group %q must match BenchmarkChartNineGridColdScroll", g.BenchRegex)
			}
			if g.BenchTime != "3x" {
				t.Errorf("chart_cold_scroll bench_time = %q, want 3x", g.BenchTime)
			}
		}
	}
}

func TestProbeHostReadOnlyAllPaths(t *testing.T) {
	t.Parallel()
	fakeStat := func(files map[string]int64) func(string) (os.FileInfo, error) {
		return func(p string) (os.FileInfo, error) {
			sz, ok := files[filepath.ToSlash(p)]
			if !ok {
				return nil, os.ErrNotExist
			}
			return fakeFileInfo{name: filepath.Base(p), size: sz}, nil
		}
	}

	// HostLocal always ready.
	if ok, why := probeHostWith(HostLocal, hostProbeDeps{}); !ok || why != "" {
		t.Fatalf("HostLocal = (%v, %q), want (true, \"\")", ok, why)
	}

	// HostLinux checks docker binary and read-only docker info; see
	// TestProbeLinuxContainerHost for the daemon and memory checks.
	if ok, why := probeHostWith(HostLinux, hostProbeDeps{
		lookPath: func(string) (string, error) { return "", errors.New("missing") },
	}); ok || !strings.Contains(why, "docker CLI") {
		t.Fatalf("missing docker CLI = (%v, %q)", ok, why)
	}

	// HostWindows ready on darwin/arm64 with custom AMBI_VM_DIR and firmware.
	readyFiles := map[string]int64{
		"/vms/windows.qcow2":                            4096,
		"/vms/windows-vars.fd":                          2048,
		"/opt/homebrew/share/qemu/edk2-aarch64-code.fd": 1024,
		"/opt/homebrew/share/qemu/edk2-arm-vars.fd":     1024,
	}
	baseWinDeps := func() hostProbeDeps {
		return hostProbeDeps{
			osName: "darwin",
			arch:   "arm64",
			getenv: func(k string) string {
				if k == "AMBI_VM_DIR" {
					return "/vms"
				}
				return ""
			},
			stat:         fakeStat(readyFiles),
			canOpenWrite: func(string) bool { return false },
			lookPath: func(name string) (string, error) {
				if name == "qemu-system-aarch64" {
					return "/opt/homebrew/bin/qemu-system-aarch64", nil
				}
				return "/opt/homebrew/bin/" + name, nil
			},
			runReadOnly: func(_ time.Duration, _ []string, name string, args ...string) ([]byte, error) {
				t.Fatalf("probeWindowsVMHost must be read-only, ran %s %v", name, args)
				return nil, nil
			},
		}
	}
	if ok, why := probeHostWith(HostWindows, baseWinDeps()); !ok {
		t.Fatalf("ready windows VM probe failed: %q", why)
	}

	// Unsupported host without accel.
	badHost := baseWinDeps()
	badHost.osName, badHost.arch = "linux", "amd64"
	if ok, _ := probeHostWith(HostWindows, badHost); ok {
		t.Fatal("linux/amd64 without KVM/AMBI_VM_ACCEL must not probe ready")
	}

	// Linux arm64 with writable /dev/kvm + AAVMF firmware + XDG_CACHE_HOME.
	kvmDeps := baseWinDeps()
	kvmDeps.osName, kvmDeps.arch = "linux", "arm64"
	kvmDeps.canOpenWrite = func(p string) bool { return p == "/dev/kvm" }
	kvmDeps.getenv = func(k string) string {
		if k == "XDG_CACHE_HOME" {
			return "/xdgcache"
		}
		return ""
	}
	kvmDeps.stat = fakeStat(map[string]int64{
		"/xdgcache/ambi/windows-vm/windows.qcow2":   100,
		"/xdgcache/ambi/windows-vm/windows-vars.fd": 100,
		"/usr/share/AAVMF/AAVMF_CODE.fd":            100,
		"/usr/share/AAVMF/AAVMF_VARS.fd":            100,
	})
	if ok, why := probeHostWith(HostWindows, kvmDeps); !ok {
		t.Fatalf("linux/arm64 KVM windows VM probe failed: %q", why)
	}

	// Missing qemu / mformat / qcow2 / firmware must fail read-only.
	noQemu := baseWinDeps()
	noQemu.lookPath = func(name string) (string, error) {
		if name == "qemu-system-aarch64" {
			return "", errors.New("missing")
		}
		return "/bin/" + name, nil
	}
	if ok, _ := probeHostWith(HostWindows, noQemu); ok {
		t.Fatal("missing qemu must fail probe")
	}
	noMformat := baseWinDeps()
	noMformat.lookPath = func(name string) (string, error) {
		if name == "mformat" {
			return "", errors.New("missing")
		}
		return "/opt/homebrew/bin/" + name, nil
	}
	if ok, _ := probeHostWith(HostWindows, noMformat); ok {
		t.Fatal("missing mformat must fail probe")
	}
	emptyDisk := baseWinDeps()
	emptyDisk.stat = fakeStat(map[string]int64{
		"/vms/windows.qcow2":                            0,
		"/vms/windows-vars.fd":                          2048,
		"/opt/homebrew/share/qemu/edk2-aarch64-code.fd": 1024,
		"/opt/homebrew/share/qemu/edk2-arm-vars.fd":     1024,
	})
	if ok, _ := probeHostWith(HostWindows, emptyDisk); ok {
		t.Fatal("zero-size windows.qcow2 must fail probe")
	}
	noFW := baseWinDeps()
	noFW.stat = fakeStat(map[string]int64{"/vms/windows.qcow2": 4096, "/vms/windows-vars.fd": 2048})
	if ok, _ := probeHostWith(HostWindows, noFW); ok {
		t.Fatal("missing UEFI firmware must fail probe")
	}
}

// The Linux probe picks the Docker daemon like container-test.sh: an explicit
// DOCKER_HOST or DOCKER_CONTEXT, else the dedicated colima instance when its
// profile exists, else docker's current context; and it needs enough memory.
func TestProbeLinuxContainerHost(t *testing.T) {
	t.Parallel()
	const profile = "/home/u/.colima/ambi-atspi/colima.yaml"
	const ambiHost = "DOCKER_HOST=unix:///home/u/.colima/ambi-atspi/docker.sock"
	enough := strconv.FormatInt(minDockerMemoryMiB<<20, 10) + "\n"
	type call struct {
		env  []string
		args []string
	}
	probe := func(env map[string]string, files map[string]bool, out string, runErr error) (bool, string, []call) {
		var calls []call
		ok, why := probeHostWith(HostLinux, hostProbeDeps{
			getenv: func(k string) string { return env[k] },
			stat: func(p string) (os.FileInfo, error) {
				if files[filepath.ToSlash(p)] {
					return fakeFileInfo{name: filepath.Base(p), size: 1}, nil
				}
				return nil, os.ErrNotExist
			},
			lookPath: func(string) (string, error) { return "/usr/local/bin/docker", nil },
			runReadOnly: func(_ time.Duration, env []string, name string, args ...string) ([]byte, error) {
				if name != "docker" {
					t.Fatalf("unexpected probe command: %s %v", name, args)
				}
				calls = append(calls, call{env: env, args: args})
				return []byte(out), runErr
			},
		})
		return ok, why, calls
	}
	home := map[string]string{"HOME": "/home/u"}
	withProfile := map[string]bool{profile: true}
	infoArgs := []string{"info", "--format", "{{.MemTotal}}"}

	// The dedicated instance is the default when its profile exists.
	ok, why, calls := probe(home, withProfile, enough, nil)
	if !ok || why != "" || len(calls) != 1 || !slices.Equal(calls[0].env, []string{ambiHost}) || !slices.Equal(calls[0].args, infoArgs) {
		t.Fatalf("default instance = (%v, %q, %+v), want ready via %s", ok, why, calls, ambiHost)
	}
	if got := resolveLinuxDocker(func(k string) string { return home[k] }, func(p string) (os.FileInfo, error) {
		if filepath.ToSlash(p) == profile {
			return fakeFileInfo{name: "colima.yaml", size: 1}, nil
		}
		return nil, os.ErrNotExist
	}); !slices.Equal(got.env, []string{ambiHost}) || !got.colima {
		t.Fatalf("resolveLinuxDocker = %+v, want the dedicated instance", got)
	}
	// COLIMA_HOME moves the profile directory.
	ok, _, calls = probe(map[string]string{"HOME": "/home/u", "COLIMA_HOME": "/c"}, map[string]bool{"/c/ambi-atspi/colima.yaml": true}, enough, nil)
	if !ok || len(calls) != 1 || !slices.Equal(calls[0].env, []string{"DOCKER_HOST=unix:///c/ambi-atspi/docker.sock"}) {
		t.Fatalf("COLIMA_HOME instance = (%v, %+v)", ok, calls)
	}
	// An explicit DOCKER_HOST or DOCKER_CONTEXT wins over the instance.
	for _, k := range []string{"DOCKER_HOST", "DOCKER_CONTEXT"} {
		ok, why, calls = probe(map[string]string{"HOME": "/home/u", k: "x"}, withProfile, enough, nil)
		if !ok || len(calls) != 1 || calls[0].env != nil {
			t.Fatalf("explicit %s = (%v, %q, %+v), want docker run without an added DOCKER_HOST", k, ok, why, calls)
		}
	}
	// Without the profile, docker's current context.
	ok, _, calls = probe(home, nil, enough, nil)
	if !ok || len(calls) != 1 || calls[0].env != nil {
		t.Fatalf("no profile = (%v, %+v), want the current context", ok, calls)
	}

	// A stopped instance is reported, not replaced by another daemon.
	ok, why, calls = probe(home, withProfile, "", errors.New("exit status 1"))
	if ok || len(calls) != 1 || !strings.Contains(why, "not running") || !strings.Contains(why, "colima start ambi-atspi") {
		t.Fatalf("stopped instance = (%v, %q, %+v)", ok, why, calls)
	}
	ok, why, _ = probe(home, nil, "", errors.New("exit status 1"))
	if ok || !strings.Contains(why, "unavailable via docker's current context") {
		t.Fatalf("dead docker daemon = (%v, %q)", ok, why)
	}

	// Memory: the threshold passes, one MiB less does not.
	ok, why, _ = probe(home, withProfile, strconv.FormatInt(minDockerMemoryMiB<<20-1, 10), nil)
	if ok || !strings.Contains(why, fmt.Sprintf("%d MiB of memory, less than the %d MiB", minDockerMemoryMiB-1, minDockerMemoryMiB)) {
		t.Fatalf("low memory = (%v, %q)", ok, why)
	}
	ok, why, _ = probe(home, withProfile, "unknown", nil)
	if ok || !strings.Contains(why, "did not report the memory") {
		t.Fatalf("unparsable memory = (%v, %q)", ok, why)
	}
}

func TestProbeHostRespectsSanitizedConfigEnv(t *testing.T) {
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	customVMDir := filepath.Join(tmp, "custom-vm")
	prefix := filepath.Join(tmp, "qemu-prefix")
	binDir := filepath.Join(prefix, "bin")

	for _, dir := range []string{homeDir, customVMDir, binDir, filepath.Join(prefix, "share", "qemu")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, exe := range []string{"qemu-system-aarch64", "mformat"} {
		name := exe
		body := "#!/bin/sh\nexit 0\n"
		if runtime.GOOS == "windows" {
			name += ".cmd"
			body = "@echo off\r\nexit /b 0\r\n"
		}
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(customVMDir, "windows.qcow2"),
		filepath.Join(customVMDir, "windows-vars.fd"),
		filepath.Join(prefix, "share", "qemu", "edk2-aarch64-code.fd"),
		filepath.Join(prefix, "share", "qemu", "edk2-arm-vars.fd"),
	} {
		if err := os.WriteFile(f, []byte("fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("HOME", homeDir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(homeDir, ".cache"))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AMBI_VM_DIR", customVMDir)
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Setenv("AMBI_VM_ACCEL", "tcg")
	}

	baseEnv := []string{
		"HOME=" + homeDir,
		"XDG_CACHE_HOME=" + filepath.Join(homeDir, ".cache"),
		"PATH=" + os.Getenv("PATH"),
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(tmp, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(tmp, "state"),
		"AMBI_VM_DIR=" + customVMDir,
	}
	if v := os.Getenv("AMBI_VM_ACCEL"); v != "" {
		baseEnv = append(baseEnv, "AMBI_VM_ACCEL="+v)
	}

	// 1. Without AMBI_VM_DIR in AMBI_TEST_KEEP_ENV, Config sanitizes it out of ChildEnv,
	// so ProbeHost must ignore process os.Getenv("AMBI_VM_DIR") and fail on empty default HOME cache.
	noKeepEnv := baseEnv
	if os.Getenv("AMBI_VM_ACCEL") != "" {
		noKeepEnv = append(slices.Clone(baseEnv), "AMBI_TEST_KEEP_ENV="+DefaultKeepEnv+" AMBI_VM_ACCEL")
	}
	cfgNoKeep, err := LoadConfig(DefaultManifest(), noKeepEnv)
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range cfgNoKeep.ChildEnv() {
		if strings.HasPrefix(kv, "AMBI_VM_DIR=") {
			t.Fatalf("unexpected unkept AMBI_VM_DIR in ChildEnv: %s", kv)
		}
	}
	if ok, why := ProbeHost(HostWindows, cfgNoKeep); ok || !strings.Contains(why, filepath.Join("windows-vm", "windows.qcow2")) {
		t.Fatalf("ProbeHost without kept AMBI_VM_DIR = (%v, %q), want false pointing to default cache", ok, why)
	}

	// 2. When AMBI_VM_DIR (and AMBI_VM_ACCEL if needed) is kept in AMBI_TEST_KEEP_ENV,
	// both ChildEnv and ProbeHost observe it consistently.
	cfgKeep, err := LoadConfig(DefaultManifest(), append(slices.Clone(baseEnv),
		"AMBI_TEST_KEEP_ENV="+DefaultKeepEnv+" AMBI_VM_DIR AMBI_VM_ACCEL",
	))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfgKeep.ChildEnv(), "AMBI_VM_DIR="+customVMDir) {
		t.Fatalf("ChildEnv missing kept AMBI_VM_DIR=%s", customVMDir)
	}
	if ok, why := ProbeHost(HostWindows, cfgKeep); !ok {
		t.Fatalf("ProbeHost with kept AMBI_VM_DIR = (%v, %q), want true", ok, why)
	}
}

func TestResolveStepsForcesBenchBeforeGUI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")

	resolve := func(tier string, stepsEnv string) []string {
		env := []string{
			"HOME=" + dir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
		}
		if stepsEnv != "" {
			env = append(env, "AMBI_TEST_STEPS="+stepsEnv)
		}
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			t.Fatal(err)
		}
		r, err := NewRunner(DefaultManifest(), cfg, dir, ioDiscard{}, ioDiscard{})
		if err != nil {
			t.Fatal(err)
		}
		_, steps, _, _, err := r.ResolveSteps(tier)
		if err != nil {
			t.Fatal(err)
		}
		return steps
	}

	if got := resolve("stage", "gui bench"); !slices.Equal(got, []string{"bench", "gui"}) {
		t.Fatalf("gui before bench = %v, want [bench gui]", got)
	}
	if got := resolve("stage", "metrics gui-if-touched fuzz bench notify"); !slices.Equal(got, []string{"metrics", "fuzz", "bench", "gui-if-touched", "notify"}) {
		t.Fatalf("reordered custom steps = %v", got)
	}
	if got := resolve("stage", "gui profile-overhead"); !slices.Equal(got, []string{"profile-overhead", "gui"}) {
		t.Fatalf("gui before exclusive profile-overhead = %v", got)
	}
	if got := resolve("stage", ""); !slices.Equal(got, []string{"daily-status", "bench", "race-if-touched", "metrics", "layoutcheck-if-touched", "notify", "fuzz", "gui-if-touched"}) {
		t.Fatalf("default stage order disturbed: %v", got)
	}
}

func TestRunnerMultiHostGUIParallelNarrowAndSharedLock(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires file flock")
	}
	repo := initTestGitRepo(t)
	commit := func(rel, body string) {
		t.Helper()
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "touch " + rel}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}

	// 1. Non-test x11 production change covers x11, x11-wm, and ime, while
	// missing Windows host reports attention (exit 2) if windows is not probed.
	commit("internal/platform/x11/window_linux.go", "package x11\n")
	stateDir := t.TempDir()
	lockPath := filepath.Join(stateDir, "gui.lock")
	newRunner := func(extra ...string) (*Runner, *bytes.Buffer) {
		env := append([]string{
			"HOME=" + stateDir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_BASE=HEAD~1",
			"AMBI_TEST_LOCK_FILE=" + lockPath,
			"AMBI_TEST_LOCK_WAIT=0",
		}, extra...)
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &buf, &buf)
		if err != nil {
			t.Fatal(err)
		}
		r.OS = "darwin"
		return r, &buf
	}

	// With the dedicated colima instance's profile under HOME, the container
	// script runs against that instance.
	colimaDir := filepath.Join(stateDir, ".colima", "ambi-atspi")
	if err := os.MkdirAll(colimaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(colimaDir, "colima.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r1, out1 := newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r1.ProbeHost = func(h Host) (bool, string) { return h == HostLinux, "" }
	var calls1, env1 [][]string
	r1.ExecStep = func(_ string, env []string, _ io.Writer, argv []string) int {
		calls1 = append(calls1, slices.Clone(argv))
		env1 = append(env1, slices.Clone(env))
		return 0
	}
	if rc := r1.RunTier("stage"); rc != 0 {
		t.Fatalf("x11 narrow run rc = %d, want 0\n%s", rc, out1.String())
	}
	if len(calls1) != 1 || !slices.Equal(calls1[0], []string{"scripts/linux/container-test.sh", "x11", "x11-wm", "ime"}) {
		t.Fatalf("narrowed linux argv = %v, want [scripts/linux/container-test.sh x11 x11-wm ime]", calls1)
	}
	if wantEnv := []string{"DOCKER_HOST=unix://" + filepath.ToSlash(filepath.Join(colimaDir, "docker.sock"))}; !slices.Equal(env1[0], wantEnv) {
		t.Fatalf("linux container env = %q, want %q", env1[0], wantEnv)
	}

	// 2. Wayland package change keeps "all" because it affects both wayland and sway.
	commit("internal/platform/wayland/ime_linux.go", "package wayland\n")
	r2, out2 := newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r2.ProbeHost = func(Host) (bool, string) { return true, "" }
	var calls2 [][]string
	r2.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		calls2 = append(calls2, slices.Clone(argv))
		return 0
	}
	if rc := r2.RunTier("stage"); rc != 0 {
		t.Fatalf("wayland full container run rc = %d\n%s", rc, out2.String())
	}
	if len(calls2) != 1 || !slices.Equal(calls2[0], []string{"scripts/linux/container-test.sh", "all"}) {
		t.Fatalf("wayland argv = %v, want container-test.sh all", calls2)
	}

	// 3. Unready Linux/Windows hosts skip cleanly with exit 2 and never execute commands.
	r3, out3 := newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r3.ProbeHost = func(h Host) (bool, string) { return false, string(h) + " missing" }
	r3.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		t.Fatalf("unready host must not execute %v", argv)
		return 1
	}
	if rc := r3.RunTier("stage"); rc != 2 || !strings.Contains(out3.String(), "skipping linux") {
		t.Fatalf("unready linux host rc=%d, want 2 with skip notice\n%s", rc, out3.String())
	}
	// The summary line names the skipped host and the reason.
	if !regexp.MustCompile(`(?m)^gui-if-touched +attention .*\(linux skipped: \S+ missing`).MatchString(out3.String()) {
		t.Fatalf("summary does not report the skipped linux host\n%s", out3.String())
	}

	// 4. Full multi-host parallel `gui`: runs darwin + linux + windows concurrently
	// while holding shared LOCK_SH (excluding LOCK_EX, allowing concurrent LOCK_SH).
	r4, out4 := newRunner("AMBI_TEST_STEPS=gui")
	r4.hostMemBytes = func() uint64 { return 32 << 30 }
	r4.ProbeHost = func(Host) (bool, string) { return true, "" }
	var active atomic.Int32
	var maxActive atomic.Int32
	bothEntered := make(chan struct{})
	var closeOnce sync.Once
	var lockMu sync.Mutex
	var lockSharedOK, lockExBlocked atomic.Bool

	r4.ExecStep = func(_ string, _ []string, stepOut io.Writer, argv []string) int {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		if cur >= 2 {
			closeOnce.Do(func() { close(bothEntered) })
		}
		// Wait briefly for concurrent sibling target to overlap.
		select {
		case <-bothEntered:
		case <-time.After(2 * time.Second):
		}

		// Verify step holds LOCK_SH while executing.
		lockMu.Lock()
		var dummy bytes.Buffer
		if sh, err := AcquireLock(lockPath, false, LockMeta{Step: "peer"}, 0, &dummy); err == nil {
			lockSharedOK.Store(true)
			sh.Release()
		}
		if ex, err := AcquireLock(lockPath, true, LockMeta{Step: "excl"}, 0, &dummy); err != nil {
			lockExBlocked.Store(true)
		} else {
			ex.Release()
		}
		lockMu.Unlock()

		fmt.Fprintf(stepOut, "ran %s\n", argv[0])
		active.Add(-1)
		return 0
	}
	if rc := r4.RunTier("stage"); rc != 0 {
		t.Fatalf("parallel gui rc = %d, want 0\n%s", rc, out4.String())
	}
	if maxActive.Load() < 2 {
		t.Fatalf("expected concurrent multi-host execution (maxActive=%d)", maxActive.Load())
	}
	if !lockSharedOK.Load() || !lockExBlocked.Load() {
		t.Fatalf("gui LOCK_SH state unexpected: sharedOK=%v exBlocked=%v", lockSharedOK.Load(), lockExBlocked.Load())
	}
	// Exclusive lock succeeds immediately once gui completes.
	var postBuf bytes.Buffer
	exPost, err := AcquireLock(lockPath, true, LockMeta{Step: "post"}, 0, &postBuf)
	if err != nil {
		t.Fatalf("LOCK_EX after gui release failed: %v", err)
	}
	exPost.Release()

	// 5. Blocked by active LOCK_EX when AMBI_TEST_LOCK_WAIT=0 must fail without calling ExecStep.
	heldEx, err := AcquireLock(lockPath, true, LockMeta{Step: "bench"}, 0, &postBuf)
	if err != nil {
		t.Fatal(err)
	}
	r5, out5 := newRunner("AMBI_TEST_STEPS=gui")
	r5.ProbeHost = func(Host) (bool, string) { return true, "" }
	r5.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		t.Fatalf("gui must not execute %v while LOCK_EX is held", argv)
		return 1
	}
	if rc := r5.RunTier("stage"); rc != 1 || !strings.Contains(out5.String(), "gui:") {
		heldEx.Release()
		t.Fatalf("blocked gui rc=%d, want 1\n%s", rc, out5.String())
	}
	heldEx.Release()

	// 6. narrowLinuxGUICmd handles sway, wayland, mixed scripts, and custom non-all args.
	commit("scripts/linux/wayland-sway-test.sh", "#!/bin/sh\n")
	r6, out6 := newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r6.ProbeHost = func(h Host) (bool, string) { return h == HostLinux, "" }
	var calls6 [][]string
	r6.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		calls6 = append(calls6, slices.Clone(argv))
		return 0
	}
	if rc := r6.RunTier("stage"); rc != 0 {
		t.Fatalf("sway narrow rc=%d\n%s", rc, out6.String())
	}
	if len(calls6) != 1 || !slices.Equal(calls6[0], []string{"scripts/linux/container-test.sh", "sway", "wayland-ime"}) {
		t.Fatalf("sway narrow argv = %v, want [sway wayland-ime]", calls6)
	}

	commit("scripts/linux/wayland-test.sh", "#!/bin/sh\n")
	r7, _ := newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r7.ProbeHost = func(h Host) (bool, string) { return h == HostLinux, "" }
	var calls7 [][]string
	r7.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		calls7 = append(calls7, slices.Clone(argv))
		return 0
	}
	_ = r7.RunTier("stage")
	if len(calls7) != 1 || !slices.Equal(calls7[0], []string{"scripts/linux/container-test.sh", "wayland"}) {
		t.Fatalf("wayland script narrow argv = %v, want wayland", calls7)
	}

	// wayland-ime-test.sh runs real Fcitx5 Pinyin on sway and must narrow to
	// "wayland-ime" (never plain "sway" with AMBI_WAYLAND_REAL_IME=0).
	commit("scripts/linux/wayland-ime-test.sh", "#!/bin/sh\nexec scripts/linux/wayland-sway-test.sh\n")
	r8, _ := newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r8.ProbeHost = func(h Host) (bool, string) { return h == HostLinux, "" }
	var calls8 [][]string
	r8.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		calls8 = append(calls8, slices.Clone(argv))
		return 0
	}
	if rc := r8.RunTier("stage"); rc != 0 {
		t.Fatalf("wayland-ime narrow rc=%d", rc)
	}
	if len(calls8) != 1 || !slices.Equal(calls8[0], []string{"scripts/linux/container-test.sh", "wayland-ime"}) {
		t.Fatalf("wayland-ime narrow argv = %v, want wayland-ime", calls8)
	}

	// Mixing x11 and sway changes computes the union and drops wayland-ime when ime is present.
	baseCmd := []string{"scripts/linux/container-test.sh", "all"}
	mixed := narrowLinuxGUICmd(baseCmd, GUIPlan{}, true, []string{
		"internal/platform/x11/window_linux.go",
		"scripts/linux/wayland-sway-test.sh",
	}, DefaultGUIPathsLinux)
	if !slices.Equal(mixed, []string{"scripts/linux/container-test.sh", "x11", "x11-wm", "sway", "ime"}) {
		t.Fatalf("mixed linux narrow = %v, want [x11 x11-wm sway ime]", mixed)
	}

	// Specific Linux routes: union mapping, ime/wayland-ime dedup, wpe, and fallback to all.
	if got := narrowLinuxGUICmd(baseCmd, GUIPlan{}, true, []string{"internal/platform/x11/titlebar_linux.go"}, DefaultGUIPathsLinux); !slices.Equal(got, []string{"scripts/linux/container-test.sh", "x11", "x11-wm", "ime"}) {
		t.Fatalf("titlebar narrow = %v, want [x11 x11-wm ime]", got)
	}
	if got := narrowLinuxGUICmd(baseCmd, GUIPlan{}, true, []string{"scripts/linux/x11-test.sh"}, DefaultGUIPathsLinux); !slices.Equal(got, []string{"scripts/linux/container-test.sh", "x11-wm", "ime"}) {
		t.Fatalf("x11-test.sh narrow = %v, want [x11-wm ime]", got)
	}
	if got := narrowLinuxGUICmd(baseCmd, GUIPlan{}, true, []string{"internal/platform/x11/im_linux.go"}, DefaultGUIPathsLinux); !slices.Equal(got, []string{"scripts/linux/container-test.sh", "x11", "x11-wm", "ime"}) {
		t.Fatalf("x11 im narrow = %v, want [x11 x11-wm ime]", got)
	}
	if got := narrowLinuxGUICmd(baseCmd, GUIPlan{}, true, []string{"scripts/linux/ime-test.sh"}, DefaultGUIPathsLinux); !slices.Equal(got, []string{"scripts/linux/container-test.sh", "ime"}) {
		t.Fatalf("ime-test.sh narrow = %v, want ime", got)
	}
	for _, tc := range []struct {
		changed []string
		want    []string
	}{
		{[]string{"internal/platform/x11/titlebar_linux_test.go"}, []string{"x11", "x11-wm"}},
		{[]string{"internal/platform/x11/geometry_linux_test.go"}, []string{"x11", "x11-wm"}},
		{[]string{"internal/platform/x11/xim_linux_test.go"}, []string{"x11"}},
		{[]string{"scripts/linux/atspi-test.sh"}, []string{"x11"}},
		{[]string{"scripts/linux/atspi-tree-test.py"}, []string{"x11", "wayland"}},
		{[]string{"scripts/linux/ime.Dockerfile"}, []string{"x11-wm", "ime"}},
		{[]string{"scripts/linux/wayland-frame-bench.py"}, []string{"wayland"}},
		{[]string{"scripts/linux/ime-test.sh", "scripts/linux/wayland-ime-test.sh"}, []string{"ime"}},
		{[]string{"scripts/linux/wayland-ime-test.sh"}, []string{"wayland-ime"}},
		{[]string{"scripts/linux/atspi-test.sh", "scripts/linux/wayland-test.sh"}, []string{"x11", "wayland"}},
		{[]string{"internal/platform/x11/data.bin"}, []string{"all"}},
	} {
		if got := narrowLinuxGUICmd(baseCmd, GUIPlan{}, true, tc.changed, DefaultGUIPathsLinux); !slices.Equal(got[1:], tc.want) {
			t.Errorf("narrowLinuxGUICmd(%v) = %v, want %v", tc.changed, got[1:], tc.want)
		}
	}
	if groups, expandAll := mapLinuxChangedFileGroups("e2e/ime/basic_test.go"); expandAll || !slices.Equal(groups, []string{"ime"}) {
		t.Errorf("mapLinuxChangedFileGroups(e2e/ime/basic_test.go) = (%v, %v), want ([ime], false)", groups, expandAll)
	}
	if got := narrowLinuxGUICmd(baseCmd, GUIPlan{}, true, []string{"internal/platform/linuxwpe/view_linux.go"}, DefaultGUIPathsLinux); !slices.Equal(got, []string{"scripts/linux/container-test.sh", "wpe"}) {
		t.Fatalf("linuxwpe narrow = %v, want wpe", got)
	}
	if got := narrowLinuxGUICmd(baseCmd, GUIPlan{RunLocal: true, Hits: []GUIHit{{Target: "all"}}}, true, []string{"ui/webview.go"}, DefaultGUIPathsLinux); !slices.Equal(got, []string{"scripts/linux/container-test.sh", "all", "wpe"}) {
		t.Fatalf("ui/webview.go narrow = %v, want [all wpe]", got)
	}
	if got := narrowLinuxGUICmd(baseCmd, GUIPlan{}, false, nil, DefaultGUIPathsLinux); !slices.Equal(got, []string{"scripts/linux/container-test.sh", "all", "wpe"}) {
		t.Fatalf("!hasBase narrow = %v, want [all wpe]", got)
	}
}

func TestShellHelpersNativeDepsAndContainerPrune(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	// 1. native-deps.sh: ambi_verify_third_party keeps stderr warnings out of the
	// path, leaves no temp files, and preserves the caller's outer EXIT trap.
	wt := t.TempDir()
	libPath := filepath.Join(wt, "third_party", "wgpu", "darwin-arm64", "libwgpu_native.dylib")
	if err := os.MkdirAll(filepath.Dir(libPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(libPath, []byte("dylib"), 0o644); err != nil {
		t.Fatal(err)
	}
	scriptNative := `set -euo pipefail
trap 'printf "OUTER_TRAP_OK\n"' EXIT
source "$REPO/scripts/lib/native-deps.sh"
go() {
  for arg in "$@"; do
    case "$arg" in
      -verify|--verify|-verify=*|--verify=*)
        echo "unexpected $arg passed to ambi-dependencies" >&2
        return 1
        ;;
    esac
  done
  if [[ $# -lt 3 || $1 != run || $2 != ./cmd/ambi-dependencies || $3 != path ]]; then
    echo "unexpected go args: $*" >&2
    return 1
  fi
  echo "go: writing stat cache: operation not permitted" >&2
  printf '%s\n' "$WT/third_party/wgpu/darwin-arm64/libwgpu_native.dylib"
  return 0
}
out=$(ambi_verify_third_party wgpu darwin-arm64 wgpu/darwin-arm64/libwgpu_native.dylib "$WT" "$WT")
want_dir=$(cd "$WT/third_party/wgpu/darwin-arm64" && pwd -P)
printf 'WANT=%s/libwgpu_native.dylib\n' "$want_dir"
printf 'STDOUT=%s\n' "$out"
go() {
  echo "version mismatch" >&2
  return 1
}
if ambi_verify_third_party wgpu darwin-arm64 wgpu/darwin-arm64/libwgpu_native.dylib "$WT" "$WT"; then
  echo "UNEXPECTED_OK"
  exit 1
fi
if bad_out=$(ambi_resolve_file); then
  echo "NO_ARG_OK" >&2
  exit 1
elif [[ -n $bad_out ]]; then
  echo "NO_ARG_STDOUT=$bad_out" >&2
  exit 1
fi
if bad_out=$(ambi_resolve_file ""); then
  echo "EMPTY_OK" >&2
  exit 1
elif [[ -n $bad_out ]]; then
  echo "EMPTY_STDOUT=$bad_out" >&2
  exit 1
fi
if bad_out=$(ambi_resolve_file "$WT/missing-dir/foo.dylib" 2>/dev/null); then
  echo "MISSING_OK" >&2
  exit 1
elif [[ -n $bad_out ]]; then
  echo "MISSING_STDOUT=$bad_out" >&2
  exit 1
fi
if [[ $(ambi_resolve_file "/foo.dylib") != "/foo.dylib" ]]; then
  echo "ROOT_SLASH_MISMATCH" >&2
  exit 1
fi
go() {
  printf '%s\n' "$WT/bad-dir/libwgpu_native.dylib"
  return 0
}
if bad_out=$(ambi_verify_third_party wgpu darwin-arm64 wgpu/darwin-arm64/libwgpu_native.dylib "$WT" "$WT"); then
  echo "VERIFY_BAD_DIR_OK" >&2
  exit 1
elif [[ -n $bad_out ]]; then
  echo "VERIFY_BAD_DIR_STDOUT=$bad_out" >&2
  exit 1
fi
`
	var outNative, errNative bytes.Buffer
	cmdNative := exec.Command("bash", "-c", scriptNative)
	cmdNative.Env = append(os.Environ(), "REPO="+repoRoot, "WT="+wt, "TMPDIR="+wt)
	cmdNative.Stdout = &outNative
	cmdNative.Stderr = &errNative
	if err := cmdNative.Run(); err != nil {
		t.Fatalf("native-deps bash test failed: %v\nstdout=%s\nstderr=%s", err, outNative.String(), errNative.String())
	}
	realLibPath, err := filepath.EvalSymlinks(libPath)
	if err != nil {
		t.Fatal(err)
	}
	gotNativeLines := strings.Split(strings.TrimSpace(strings.ReplaceAll(outNative.String(), "\r\n", "\n")), "\n")
	if len(gotNativeLines) != 3 || !strings.HasPrefix(gotNativeLines[0], "WANT=") {
		t.Fatalf("ambi_verify_third_party stdout/trap lines = %v, want [WANT=... STDOUT=... OUTER_TRAP_OK]", gotNativeLines)
	}
	wantBashPath := strings.TrimPrefix(gotNativeLines[0], "WANT=")
	if runtime.GOOS != "windows" && wantBashPath != realLibPath {
		t.Fatalf("bash canonical path = %q, want %q", wantBashPath, realLibPath)
	}
	wantNativeLines := []string{"STDOUT=" + wantBashPath, "OUTER_TRAP_OK"}
	if !slices.Equal(gotNativeLines[1:], wantNativeLines) {
		t.Fatalf("ambi_verify_third_party stdout/trap lines = %v, want %v", gotNativeLines[1:], wantNativeLines)
	}
	if !strings.Contains(errNative.String(), "writing stat cache") || !strings.Contains(errNative.String(), "version mismatch") {
		t.Fatalf("expected stderr warnings preserved, got %q", errNative.String())
	}
	if leftovers, _ := filepath.Glob(filepath.Join(wt, "ambi-native-deps.*")); len(leftovers) != 0 {
		t.Fatalf("leftover temp error files: %v", leftovers)
	}

	// 2. container-prune.sh: pure selection filter restricts to 64-hex digests,
	// preserves manual tags (:dev/:latest), malformed empty IDs, crbot-*, <none>,
	// and protects images referenced by existing containers.
	dKeep := strings.Repeat("a", 64)
	dOld := strings.Repeat("b", 64)
	dShared := strings.Repeat("c", 64)
	dUsedTag := strings.Repeat("d", 64)
	dUsedID := strings.Repeat("e", 64)
	dImeOld := strings.Repeat("f", 64)
	scriptPrune := `set -euo pipefail
source "$REPO/scripts/lib/container-prune.sh"
images_table=$'ambi-gui-linux-arm64:'"$D_KEEP"$'\tsha256:aaa111222333444\n'
images_table+=$'ambi-gui-linux-arm64:'"$D_OLD"$'\tsha256:bbb222333444555\n'
images_table+=$'ambi-gui-linux-arm64:'"$D_SHARED"$'\tsha256:aaa111222333444\n'
images_table+=$'ambi-gui-linux-arm64:dev\tsha256:1111222233334444\n'
images_table+=$'ambi-gui-linux-arm64:latest\tsha256:2222333344445555\n'
images_table+=$'ambi-gui-linux-arm64:brokennoID\t\n'
images_table+=$'ambi-gui-linux-arm64:'"$D_USED_TAG"$'\tsha256:ccc333444555666\n'
images_table+=$'ambi-gui-linux-arm64:'"$D_USED_ID"$'\tddd444555666\n'
images_table+=$'ambi-gui-linux-arm64:<none>\tsha256:eee555666777888\n'
images_table+=$'ambi-ime-linux-arm64:'"$D_IME_OLD"$'\tsha256:fff666777888999\n'
images_table+=$'crbot-runner:latest\tsha256:999888777666555\n'
images_table+=$'ambi-gui-linux-arm64:crbot-pinned\tsha256:777666555444333\n'
images_table+=$'ubuntu:26.10\tsha256:1234567890abcdef'
used_refs=$'ambi-gui-linux-arm64:'"$D_USED_TAG"$'\nsha256:ddd444555666777888999'

ambi_select_stale_repo_images "ambi-gui-linux-arm64" "ambi-gui-linux-arm64:$D_KEEP" "$images_table" "$used_refs"
# Rejected callers: mismatched keep_ref, non-ambi-* repo, crbot-* repo.
echo "---GUARD---"
ambi_select_stale_repo_images "ambi-gui-linux-arm64" "other-repo:$D_KEEP" "$images_table" ""
ambi_select_stale_repo_images "ubuntu" "ubuntu:latest" "$images_table" ""
ambi_select_stale_repo_images "crbot-runner" "crbot-runner:new" "$images_table" ""
`
	cmdPrune := exec.Command("bash", "-c", scriptPrune)
	cmdPrune.Env = append(os.Environ(),
		"REPO="+repoRoot,
		"D_KEEP="+dKeep,
		"D_OLD="+dOld,
		"D_SHARED="+dShared,
		"D_USED_TAG="+dUsedTag,
		"D_USED_ID="+dUsedID,
		"D_IME_OLD="+dImeOld,
	)
	outPrune, err := cmdPrune.CombinedOutput()
	if err != nil {
		t.Fatalf("container-prune select bash test failed: %v\n%s", err, outPrune)
	}
	gotPrune := strings.Split(strings.TrimSpace(string(outPrune)), "\n")
	wantPrune := []string{"ambi-gui-linux-arm64:" + dOld, "ambi-gui-linux-arm64:" + dShared, "---GUARD---"}
	if !slices.Equal(gotPrune, wantPrune) {
		t.Fatalf("ambi_select_stale_repo_images = %v, want %v\nraw:\n%s", gotPrune, wantPrune, string(outPrune))
	}

	// 3. End-to-end ambi_prune_stale_repo_images against a mock docker binary in PATH:
	// verifies fail-safe abort on ps/inspect failure, the 64-hex digest restriction
	// (:dev survives) and guarded rmi on healthy output.
	mockDir := t.TempDir()
	mockDocker := filepath.Join(mockDir, "docker")
	rmiLog := filepath.Join(mockDir, "rmi.log")
	mockScript := `#!/usr/bin/env bash
set -euo pipefail
sub="${1:-}"
shift || true
case "$sub" in
  image)
    printf 'ambi-gui-linux-arm64:%s\tsha256:aaa111222333444\n' "$D_KEEP"
    printf 'ambi-gui-linux-arm64:%s\tsha256:bbb222333444555\n' "$D_OLD"
    printf 'ambi-gui-linux-arm64:dev\tsha256:444111222333555\n'
    printf 'ambi-gui-linux-arm64:brokenemptyid\t\n'
    printf 'ambi-gui-linux-arm64:<none>\tsha256:eee555666777888\n'
    printf 'ambi-gui-linux-arm64:%s\tsha256:ccc333444555666\n' "$D_USED_TAG"
    printf 'ambi-gui-linux-arm64:%s\tddd444555666\n' "$D_USED_ID"
    printf 'ambi-gui-linux-arm64:crbot-keep\tsha256:777666555444333\n'
    ;;
  ps)
    if [[ ${MOCK_DOCKER_MODE:-} == ps_fail ]]; then
      exit 1
    fi
    if [[ "$*" == *"--format"* ]]; then
      printf 'ambi-gui-linux-arm64:%s\n' "$D_USED_TAG"
    else
      printf 'c_running_1\n'
    fi
    ;;
  inspect)
    if [[ ${MOCK_DOCKER_MODE:-} == inspect_fail ]]; then
      exit 1
    fi
    if [[ ${MOCK_DOCKER_MODE:-} == inspect_empty ]]; then
      exit 0
    fi
    printf 'sha256:ddd444555666777888999\n'
    ;;
  rmi)
    printf '%s\n' "$@" >> "$RMI_LOG"
    ;;
esac
`
	if err := os.WriteFile(mockDocker, []byte(mockScript), 0o755); err != nil {
		t.Fatal(err)
	}

	runPruneMock := func(mode, repo, keepRef string) []string {
		_ = os.Remove(rmiLog)
		cmd := exec.Command("bash", "-c", `set -euo pipefail; source "$REPO/scripts/lib/container-prune.sh"; ambi_prune_stale_repo_images "$PRUNE_REPO" "$PRUNE_KEEP"`)
		cmd.Env = append(os.Environ(),
			"PATH="+mockDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"REPO="+repoRoot,
			"RMI_LOG="+rmiLog,
			"MOCK_DOCKER_MODE="+mode,
			"PRUNE_REPO="+repo,
			"PRUNE_KEEP="+keepRef,
			"D_KEEP="+dKeep,
			"D_OLD="+dOld,
			"D_USED_TAG="+dUsedTag,
			"D_USED_ID="+dUsedID,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("mock docker prune (mode=%s repo=%s) failed: %v\n%s", mode, repo, err, out)
		}
		data, err := os.ReadFile(rmiLog)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			return nil
		}
		return strings.Split(trimmed, "\n")
	}

	for _, tc := range []struct {
		name string
		mode string
		repo string
		keep string
		want []string
	}{
		{"ps_fail_failsafe", "ps_fail", "ambi-gui-linux-arm64", "ambi-gui-linux-arm64:" + dKeep, nil},
		{"inspect_fail_failsafe", "inspect_fail", "ambi-gui-linux-arm64", "ambi-gui-linux-arm64:" + dKeep, nil},
		{"inspect_empty_failsafe", "inspect_empty", "ambi-gui-linux-arm64", "ambi-gui-linux-arm64:" + dKeep, nil},
		{"mismatched_keep_ref", "normal", "ambi-gui-linux-arm64", "other:" + dKeep, nil},
		{"non_ambi_repo_rejected", "normal", "ubuntu", "ubuntu:26.10", nil},
		{"normal_prunes_only_unused_stale_digest", "normal", "ambi-gui-linux-arm64", "ambi-gui-linux-arm64:" + dKeep, []string{"ambi-gui-linux-arm64:" + dOld}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runPruneMock(tc.mode, tc.repo, tc.keep)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("docker rmi calls = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadConfigBlocksUnattendedReinstallAndCanonicalizesVMDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Verify AMBI_VM_REINSTALL is always stripped even when listed in AMBI_TEST_KEEP_ENV.
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_KEEP_ENV=" + DefaultKeepEnv + " AMBI_VM_REINSTALL AMBI_VM_DIR",
		"AMBI_VM_REINSTALL=1",
		"AMBI_VM_DIR=" + filepath.Join("rel", "windows-vm"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.Cleared, "AMBI_VM_REINSTALL") {
		t.Fatalf("Cleared = %v, must contain AMBI_VM_REINSTALL", cfg.Cleared)
	}
	childMap := parseEnvSlice(cfg.ChildEnv())
	if _, ok := childMap["AMBI_VM_REINSTALL"]; ok {
		t.Fatal("AMBI_VM_REINSTALL leaked into ChildEnv")
	}
	if childMap["AMBI_TEST_UNATTENDED"] != "1" {
		t.Fatalf("AMBI_TEST_UNATTENDED = %q, want 1", childMap["AMBI_TEST_UNATTENDED"])
	}
	if vmDir := childMap["AMBI_VM_DIR"]; vmDir == "" || !filepath.IsAbs(vmDir) {
		t.Fatalf("AMBI_VM_DIR in ChildEnv = %q, want non-empty absolute path", vmDir)
	}

	// Setting AMBI_VM_REINSTALL in local config must be rejected cleanly.
	badConf := filepath.Join(dir, "bad.conf")
	if err := os.WriteFile(badConf, []byte("AMBI_VM_REINSTALL=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + badConf,
	}); err == nil {
		t.Fatal("expected LoadConfig to reject AMBI_VM_REINSTALL in local config")
	}
}

func TestRunnerGUIFlushesPerHostLogAndReportsWriteErrors(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepo(t)
	stateDir := t.TempDir()
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "gui.lock"),
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_GUI_DARWIN=echo ok",
		"AMBI_TEST_GUI_LINUX=",
		"AMBI_TEST_GUI_WINDOWS=",
	})
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	r.OS = "darwin"
	r.ExecStep = func(_ string, _ []string, stepOut io.Writer, _ []string) int {
		_, _ = fmt.Fprintln(stepOut, "darwin-output-line")
		return 0
	}

	// Force log creation failure by passing a regular file as ctx.logDir.
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := &stepContext{
		tier:   TierStage,
		logDir: blockingFile,
	}
	if rc := r.runGUITargets(ctx, "gui", []string{"darwin"}, false, GUIPlan{}, &out); rc != 1 {
		t.Fatalf("unwritable logDir rc = %d, want 1\n%s", rc, out.String())
	}

	// Normal log dir writes and flushes gui-darwin.log cleanly.
	goodLogDir := t.TempDir()
	out.Reset()
	ctx.logDir = goodLogDir
	if rc := r.runGUITargets(ctx, "gui", []string{"darwin"}, false, GUIPlan{}, &out); rc != 0 {
		t.Fatalf("good logDir rc = %d, want 0\n%s", rc, out.String())
	}
	logBytes, err := os.ReadFile(filepath.Join(goodLogDir, "gui-darwin.log"))
	if err != nil || !strings.Contains(string(logBytes), "darwin-output-line") {
		t.Fatalf("flushed gui-darwin.log = %q, err=%v", string(logBytes), err)
	}
}

func TestCheckShSerialModeErrexitPropagation(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	checkSrc, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "check.sh"))
	if err != nil {
		t.Fatal(err)
	}
	tmpRepo := t.TempDir()
	scriptsDir := filepath.Join(tmpRepo, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "check.sh"), checkSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	// Stub scripts/test.sh to fail on check-matrix and verify check.sh propagates non-zero exit.
	stubTestSh := filepath.Join(scriptsDir, "test.sh")
	if err := os.WriteFile(stubTestSh, []byte("#!/bin/sh\nif [ \"$1\" = \"check-matrix\" ]; then echo \"matrix failed\" >&2; exit 1; fi\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(scriptsDir, "check.sh"))
	env := make([]string, 0, len(os.Environ())+3)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "AMBI_CHECK_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"AMBI_CHECK_DRYRUN=1",
		"AMBI_CHECK_ONLY_MATRIX=1",
		"AMBI_CHECK_JOBS=1",
	)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected AMBI_CHECK_JOBS=1 check.sh to propagate check-matrix failure, got exit 0:\n%s", string(out))
	}
	if !strings.Contains(string(out), "matrix failed") {
		t.Fatalf("expected matrix failed stderr in output, got:\n%s", string(out))
	}
}

func TestCheckShTargetsSelectionAndValidation(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	baseEnv := make([]string, 0, len(os.Environ())+5)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "AMBI_CHECK_") || strings.HasPrefix(kv, "AMBI_TEST_STATE_DIR=") {
			continue
		}
		baseEnv = append(baseEnv, kv)
	}
	baseEnv = append(baseEnv,
		"AMBI_TEST_STATE_DIR="+t.TempDir(),
		"AMBI_CHECK_DRYRUN=1",
		"AMBI_CHECK_ONLY_MATRIX=1",
		"AMBI_CHECK_JOBS=1",
	)
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "check.sh"))
	cmd.Env = append(slices.Clone(baseEnv), "AMBI_CHECK_TARGETS=windows/amd64,js/wasm")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("valid AMBI_CHECK_TARGETS failed: %v\n%s", err, string(out))
	}
	s := string(out)
	if !strings.Contains(s, "=== dryrun: windows/amd64 ===") || !strings.Contains(s, "=== dryrun: js/wasm ===") {
		t.Fatalf("missing requested targets in output:\n%s", s)
	}
	if strings.Contains(s, "=== dryrun: linux/amd64 ===") {
		t.Fatalf("unexpected unselected target linux/amd64 in output:\n%s", s)
	}

	// Unknown target must fail fast.
	bad := exec.Command("bash", filepath.Join(repoRoot, "scripts", "check.sh"))
	bad.Env = append(slices.Clone(baseEnv), "AMBI_CHECK_TARGETS=linux/amd64,plan9/386")
	badOut, badErr := bad.CombinedOutput()
	if badErr == nil || !strings.Contains(string(badOut), "unknown target in AMBI_CHECK_TARGETS") {
		t.Fatalf("expected unknown target error, err=%v out=%s", badErr, string(badOut))
	}

	// Empty target list must fail fast.
	empty := exec.Command("bash", filepath.Join(repoRoot, "scripts", "check.sh"))
	empty.Env = append(slices.Clone(baseEnv), "AMBI_CHECK_TARGETS=")
	emptyOut, emptyErr := empty.CombinedOutput()
	if emptyErr == nil || !strings.Contains(string(emptyOut), "AMBI_CHECK_TARGETS must not be empty") {
		t.Fatalf("expected empty target error, err=%v out=%s", emptyErr, string(emptyOut))
	}
}

// Results are recorded only when no signal interrupted the run, and a signal
// that arrives while they are recorded waits for them.
func TestSignalHandlerFinishGate(t *testing.T) {
	t.Parallel()
	h := &signalHandler{}
	ran := false
	if !h.finish(func() { ran = true }) || !ran {
		t.Fatal("finish skipped the results of an uninterrupted run")
	}
	if !h.beginShutdown() {
		t.Fatal("beginShutdown refused a running run")
	}
	ran = false
	if h.finish(func() { ran = true }) || ran {
		t.Fatal("finish recorded the results of an interrupted run")
	}

	done := &signalHandler{stopped: true}
	if done.beginShutdown() {
		t.Fatal("beginShutdown accepted a signal after the run finished")
	}
}

// EvalDepsOf must see a package's changes when the worktree is reached
// through a symlink, as AMBI_TEST_REV's temporary worktree is on macOS
// (/var -> /private/var); otherwise bench skips every group.
func TestEvalDepsOfThroughSymlinkedPath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	repo := t.TempDir()
	for rel, body := range map[string]string{
		"go.mod":    "module example.com/m\n\ngo 1.24\n",
		"pkg/a.go":  "package pkg\n",
		"docs/x.md": "x\n",
	} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{repo, link} {
		if why, hit, err := EvalDepsOf(root, "./pkg", true, []string{"pkg/a.go"}); err != nil || !hit || why != "pkg/a.go" {
			t.Fatalf("EvalDepsOf(%s, pkg change) = (%q, %v, %v), want a hit", root, why, hit, err)
		}
		if _, hit, err := EvalDepsOf(root, "./pkg", true, []string{"docs/x.md"}); err != nil || hit {
			t.Fatalf("EvalDepsOf(%s, docs change) = (%v, %v), want no hit", root, hit, err)
		}
	}
}

// When go list reports the package outside the repository root, the
// dependency closure is unknown: EvalDepsOf fails instead of letting bench
// skip the group as unchanged.
func TestEvalDepsOfFailsWhenClosureMissesThePackage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake go is a shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\necho 'D /elsewhere/pkg'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, hit, err := EvalDepsOf(t.TempDir(), "./pkg", true, []string{"docs/x.md"}); err == nil || hit {
		t.Fatalf("EvalDepsOf with a foreign closure = (%v, %v), want an error", hit, err)
	}
}

func TestRemoveSessionContainersByLabel(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(dir, "gui.lock"),
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_GUI_LINUX=scripts/linux/container-test.sh x11",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, dir, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	listed := "c1\nc2\n"
	r.docker = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, slices.Clone(args))
		if args[0] == "ps" {
			return []byte(listed), nil
		}
		return nil, nil
	}

	r.removeSessionContainers("s-1", nil, &out)
	want := [][]string{
		{"ps", "-aq", "--filter", "label=ambi.test.session=s-1"},
		{"rm", "-f", "c1", "c2"},
	}
	if !slices.EqualFunc(calls, want, slices.Equal[[]string]) {
		t.Fatalf("docker calls = %q, want %q", calls, want)
	}

	// Nothing labelled: no rm.
	calls, listed = nil, ""
	r.removeSessionContainers("s-1", nil, &out)
	if len(calls) != 1 || calls[0][0] != "ps" {
		t.Fatalf("docker calls without containers = %q, want only ps", calls)
	}

	// A Linux container target removes its session's containers after it ran.
	calls = nil
	r.OS = "darwin"
	r.ProbeHost = func(h Host) (bool, string) { return h == HostLinux, "" }
	r.ExecStep = func(string, []string, io.Writer, []string) int { return 1 }
	ctx := &stepContext{session: "s-2", tier: TierStage}
	if rc := r.runGUITargets(ctx, "gui", []string{"linux"}, false, GUIPlan{}, &out); rc != 1 {
		t.Fatalf("runGUITargets rc = %d, want the step's 1\n%s", rc, out.String())
	}
	if len(calls) == 0 || !slices.Equal(calls[0], []string{"ps", "-aq", "--filter", "label=ambi.test.session=s-2"}) {
		t.Fatalf("container target did not clean up its session; docker calls = %q", calls)
	}
}

// TestContainerAndVMScriptsWithMocks runs container-test.sh and vm-test.sh
// against mock docker, QEMU and ambi-dependencies binaries.
func TestContainerAndVMScriptsWithMocks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the scripts run on macOS and Linux hosts")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	mainRepo := initTestGitRepo(t)
	writeRepoFile := func(rel, content string, mode os.FileMode) {
		p := filepath.Join(mainRepo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"scripts/check-no-gpu-skip.sh",
		"scripts/lib/native-deps.sh",
		"scripts/lib/container-prune.sh",
		"scripts/linux/container-test.sh",
		"scripts/linux/remote-host-setup.sh",
		"scripts/linux/remote-host-sweep.sh",
		"scripts/windows/vm-test.sh",
		"scripts/windows/vm-foreground.ps1",
	} {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		writeRepoFile(rel, string(data), 0o755)
	}
	writeRepoFile("go.mod", "module example.com/fixture\n\ngo 1.24\n", 0o644)
	writeRepoFile("go.sum", "", 0o644)
	writeRepoFile("internal/nativedeps/stub.go", "package nativedeps\n", 0o644)
	writeRepoFile("pkg_test.go", "package fixture\n\nimport \"testing\"\n\nfunc TestPlaceholder(t *testing.T) {}\n", 0o644)
	writeRepoFile("scripts/linux/gui.Dockerfile", "FROM ubuntu:26.10\n", 0o644)
	writeRepoFile("scripts/linux/ime.Dockerfile", "ARG BASE\nFROM ${BASE}\n", 0o644)
	// The mock dependency tool installs nothing and verifies a library by its presence.
	writeRepoFile("cmd/ambi-dependencies/main.go", `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	var dir, comp, target, outDir string
	for i := 2; i+1 < len(os.Args); i++ {
		switch os.Args[i] {
		case "-dir":
			dir = os.Args[i+1]
		case "-components":
			comp = os.Args[i+1]
		case "-target":
			target = os.Args[i+1]
		case "-o":
			outDir = os.Args[i+1]
		}
	}
	if os.Args[1] == "download" {
		if logPath := os.Getenv("MOCK_DEPS_LOG"); logPath != "" {
			if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
				_, _ = fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
				_ = f.Close()
			}
		}
		if outDir != "" {
			t := target
			if t == "" {
				t = "linux-amd64"
			}
			for _, sub := range []string{"wgpu/" + t + "/libwgpu_native.so", "accesskit/" + t + "/libaccesskit.so"} {
				p := filepath.Join(outDir, filepath.FromSlash(sub))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					os.Exit(1)
				}
				if err := os.WriteFile(p, []byte("mock-dep:"+sub+"\n"), 0o644); err != nil {
					os.Exit(1)
				}
			}
		}
		return
	}
	if os.Args[1] != "path" {
		fmt.Fprintln(os.Stderr, "offline mode: no offline cache")
		os.Exit(1)
	}
	names := map[string]string{
		"wgpu/linux-arm64": "libwgpu_native.so", "accesskit/linux-arm64": "libaccesskit.so",
		"wgpu/linux-amd64": "libwgpu_native.so", "accesskit/linux-amd64": "libaccesskit.so",
		"wgpu/windows-amd64": "wgpu_native.dll", "webview2/windows-amd64": "WebView2Loader.dll",
		"accesskit/windows-amd64": "accesskit.dll",
	}
	p := filepath.Join(dir, "third_party", comp, target, names[comp+"/"+target])
	if _, err := os.Stat(p); err != nil {
		os.Exit(1)
	}
	fmt.Println(p)
}
`, 0o644)
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir = mainRepo
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// Pre-populate untracked native libraries before launching parallel subtests
	// so mainRepo stays strictly read-only; subtests needing no third_party clone mainRepo.
	for _, rel := range []string{
		"wgpu/linux-arm64/libwgpu_native.so", "accesskit/linux-arm64/libaccesskit.so",
		"wgpu/linux-amd64/libwgpu_native.so", "accesskit/linux-amd64/libaccesskit.so",
	} {
		writeRepoFile("third_party/"+rel, "lib:"+rel, 0o644)
	}
	for _, rel := range []string{
		"wgpu/windows-amd64/wgpu_native.dll",
		"webview2/windows-amd64/WebView2Loader.dll",
		"accesskit/windows-amd64/accesskit.dll",
		"accesskit/windows-amd64/VERSION",
	} {
		writeRepoFile("third_party/"+rel, "dll:"+rel, 0o644)
	}
	wtDir := filepath.Join(t.TempDir(), "wt")
	if out, err := exec.Command("git", "-C", mainRepo, "worktree", "add", "--detach", "-q", wtDir, "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("worktree add: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("git", "-C", mainRepo, "worktree", "remove", "--force", wtDir).Run() })

	// Build a minimal real flock tool so run.lock semantics run hermetically on macOS and Linux.
	flockSrc := t.TempDir()
	if err := os.WriteFile(filepath.Join(flockSrc, "go.mod"), []byte("module flockmock\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(flockSrc, "main.go"), []byte(`package main

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

func recordLock(fd int) {
	logPath := os.Getenv("MOCK_FLOCK_LOG")
	root := os.Getenv("MOCK_FLOCK_ROOT")
	if logPath == "" || root == "" {
		return
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return
	}
	for _, name := range []string{"sweep.lock", "run.lock"} {
		if fi, err := os.Stat(filepath.Join(root, name)); err == nil {
			if pst, ok := fi.Sys().(*syscall.Stat_t); ok && pst.Dev == st.Dev && pst.Ino == st.Ino {
				if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
					_, _ = f.WriteString(name + "\n")
					_ = f.Close()
				}
				return
			}
		}
	}
}

func main() {
	nonblock := false
	waitSec := 0
	var fdArg string
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-n":
			nonblock = true
		case "-w":
			if i+1 < len(args) {
				waitSec, _ = strconv.Atoi(args[i+1])
				i++
			}
		default:
			fdArg = args[i]
		}
	}
	fd, err := strconv.Atoi(fdArg)
	if err != nil {
		os.Exit(1)
	}
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	for {
		if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			recordLock(fd)
			return
		}
		if nonblock || time.Now().After(deadline) {
			os.Exit(1)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	flockBin := filepath.Join(t.TempDir(), "flock")
	flockBuild := exec.Command("go", "build", "-o", flockBin, ".")
	flockBuild.Dir = flockSrc
	if out, err := flockBuild.CombinedOutput(); err != nil {
		t.Fatalf("build mock flock: %v\n%s", err, out)
	}
	// Verify uname -m inference and Linux RAM+swap threshold with isolated mock uname.
	unameBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(unameBin, "uname"), []byte(`#!/usr/bin/env bash
case "${1:-}" in
  -s) printf '%s\n' "${MOCK_UNAME_S:-Linux}" ;;
  -m) printf '%s\n' "${MOCK_UNAME_M:-x86_64}" ;;
  *) /usr/bin/uname "$@" ;;
esac
`), 0o755); err != nil {
		t.Fatal(err)
	}

	colimaHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(colimaHome, ".colima", "ambi-atspi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(colimaHome, ".colima", "ambi-atspi", "colima.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ambiHost := "unix://" + filepath.Join(colimaHome, ".colima", "ambi-atspi", "docker.sock")
	goExe, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	testGoCache := t.TempDir()
	unattended := []string{"AMBI_TEST_UNATTENDED=1", "AMBI_TEST_SESSION=sess-1"}
	const mockDockerScript = `set -euo pipefail
printf '%s\n' "$*" >>"$MOCK_DOCKER_LOG"
case "$1" in
  info)
    printf 'info DOCKER_HOST=%s\n' "${DOCKER_HOST:-}" >>"$MOCK_DOCKER_LOG"
    [[ ${MOCK_DOCKER_DOWN:-0} == 1 ]] && exit 1
    if [[ $# -eq 1 ]]; then
      exit 0
    fi
    printf '%s\n' "${MOCK_DOCKER_MEMORY:-8589934592}"
    ;;
  context)
    if [[ ${2:-} == inspect ]]; then
      [[ ${MOCK_DOCKER_CONTEXT_FAIL:-0} == 1 ]] && exit 1
      printf '%s\n' "${MOCK_DOCKER_CONTEXT_ENDPOINT:-unix:///var/run/docker.sock}"
      exit 0
    fi
    if [[ ${2:-} == show ]]; then
      [[ ${MOCK_DOCKER_CONTEXT_FAIL:-0} == 1 ]] && exit 1
      printf '%s\n' "${MOCK_DOCKER_CONTEXT_NAME:-default}"
      exit 0
    fi
    exit 1
    ;;
  image)
    if [[ ${2:-} == ls ]]; then
      if [[ -n ${MOCK_DOCKER_IMAGES_FILE:-} && -f ${MOCK_DOCKER_IMAGES_FILE} ]]; then
        if [[ $# -ge 5 ]]; then
          for repo_filter in "$@"; do :; done
          awk -F'|' -v r="$repo_filter" '$1 == r { printf "%s:%s\t%s\n", $1, $2, $3 }' "$MOCK_DOCKER_IMAGES_FILE"
        else
          cat "$MOCK_DOCKER_IMAGES_FILE"
        fi
      fi
      exit 0
    fi
    [[ ${MOCK_DOCKER_NO_IMAGE:-0} == 1 ]] && exit 1
    exit 0
    ;;
  build)
    if [[ ${MOCK_ALLOW_BUILD:-0} == 1 ]]; then
      exit 0
    fi
    echo UNEXPECTED_DOCKER_BUILD >&2
    exit 99
    ;;
  ps)
    if [[ $* == *"--filter volume="* ]]; then
      [[ ${MOCK_DOCKER_VOL_PS_FAIL:-0} == 1 ]] && exit 1
      printf '%s' "${MOCK_DOCKER_VOL_IN_USE:-}"
      exit 0
    fi
    if [[ $* == *"-aq"* || $* == *"-a -q"* ]]; then
      printf '%s' "${MOCK_DOCKER_PS_IDS:-}"
      exit 0
    fi
    if [[ $* == *"--format {{.Image}}"* ]]; then
      printf '%s' "${MOCK_DOCKER_USED_IMAGES:-}"
      exit 0
    fi
    if [[ -n ${MOCK_DOCKER_PS_FILE:-} && -f ${MOCK_DOCKER_PS_FILE} ]]; then
      cat "$MOCK_DOCKER_PS_FILE"
    fi
    ;;
  inspect)
    if [[ $* == *"OOMKilled"* ]]; then
      printf '%s' "${MOCK_DOCKER_OOM_KILLED:-false}"
    else
      printf '%s' "${MOCK_DOCKER_INSPECT_IMAGES:-}"
    fi
    ;;
  volume)
    if [[ ${2:-} == ls ]]; then
      printf '%s' "${MOCK_DOCKER_VOLUMES:-}"
    fi
    ;;
  system)
    if [[ ${2:-} == df ]]; then
      if [[ -n ${MOCK_DOCKER_DF_FILE:-} && -f ${MOCK_DOCKER_DF_FILE} ]]; then
        cat "$MOCK_DOCKER_DF_FILE"
      fi
    fi
    ;;
  rm)
    exit 0
    ;;
  cp)
    if [[ ${2:-} == *:/tmp/.ambi-cgroup-oom* ]]; then
      if [[ -n ${MOCK_CONTAINER_CGROUP_OOM:-} && -e ${MOCK_CONTAINER_CGROUP_OOM} ]]; then
        dest=${3:--}
        if [[ $dest == - ]]; then
          cat "$MOCK_CONTAINER_CGROUP_OOM"
        elif [[ -L $MOCK_CONTAINER_CGROUP_OOM ]]; then
          ln -s "$(readlink "$MOCK_CONTAINER_CGROUP_OOM")" "$dest"
        elif [[ -d $MOCK_CONTAINER_CGROUP_OOM ]]; then
          mkdir -p "$dest"
        else
          cat "$MOCK_CONTAINER_CGROUP_OOM" >"$dest"
        fi
        exit 0
      fi
      exit 1
    fi
    exit 0
    ;;
  rmi)
    [[ ${MOCK_DOCKER_RMI_FAIL:-0} == 1 ]] && exit 1
    exit 0
    ;;
  run)
    if [[ $* == *"--label ambi.test.sweep=1"* ]]; then
      if [[ -n ${MOCK_SWEEP_VOL_ROOT:-} && -n ${MOCK_TRIM_BIN:-} ]]; then
        vol_name=""
        prev=""
        c_script=""
        target_arg=""
        expect_c=0
        expect_target=0
        for a in "$@"; do
          if (( expect_c )); then
            c_script=$a
            expect_c=0
          elif (( expect_target )); then
            target_arg=$a
            expect_target=0
          elif [[ $prev == -v ]]; then
            vol_name=${a%%:*}
          elif [[ $a == -c ]]; then
            expect_c=1
          elif [[ $a == bash && -n $c_script ]]; then
            expect_target=1
          fi
          prev=$a
        done
        vol_host_dir="$MOCK_SWEEP_VOL_ROOT/$vol_name"
        if [[ -n $vol_name && -d $vol_host_dir && -n $c_script ]]; then
          rewritten=${c_script//\/cache\/build/$vol_host_dir}
          PATH="$MOCK_TRIM_BIN:$PATH" bash -euo pipefail -c "$rewritten" bash "$target_arg"
        fi
      fi
      exit 0
    fi
    c_script=""
    expect_c=0
    post_args=()
    in_post=0
    for a in "$@"; do
      if (( expect_c )); then
        c_script=$a
        expect_c=0
        in_post=1
      elif (( in_post )); then
        post_args+=("$a")
      elif [[ $a == -c ]]; then
        expect_c=1
      fi
    done
    group=${post_args[1]:-${post_args[0]:-}}
    mkdir -p "$MOCK_EXTRACT_ROOT/$group"
    printf '%s\n' "$*" >"$MOCK_EXTRACT_ROOT/$group.args"
    tar -xf - -C "$MOCK_EXTRACT_ROOT/$group"
    if [[ -n ${MOCK_DOCKER_CGROUP_EVENTS:-} && -n $c_script ]]; then
      head_script=${c_script%%tar -xf -*}
      rewritten=${head_script//\/sys\/fs\/cgroup\/memory\.events/$MOCK_DOCKER_CGROUP_EVENTS}
      bash -euo pipefail -c "${rewritten}
exit ${MOCK_DOCKER_RUN_EXIT:-1}" bash "$group" "${MOCK_CONTAINER_CGROUP_OOM:-${post_args[2]:-}}" || exit $?
    fi
    exit "${MOCK_DOCKER_RUN_EXIT:-0}"
    ;;
esac
`

	type subHarness struct {
		mockRoot    string
		mockBin     string
		dockerLog   string
		extractRoot string
		unamePath   string
		writeMock   func(name, body string)
		writeDir    func(dir, name, body string)
		writeMem    func(memMiB, swapMiB int64) string
		runInRepo   func(repoDir, bashBin, script string, args, env []string) (int, string)
		runWithBash func(bashBin, script string, args, env []string) (int, string)
		run         func(script string, args, env []string) (int, string)
	}
	newSubHarness := func(t *testing.T) subHarness {
		t.Helper()
		subMockRoot := t.TempDir()
		subMockBin := filepath.Join(subMockRoot, "bin")
		dockerLog := filepath.Join(subMockRoot, "docker.log")
		extractRoot := filepath.Join(subMockRoot, "extracted")
		if err := os.MkdirAll(subMockBin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(flockBin, filepath.Join(subMockBin, "flock")); err != nil {
			t.Fatal(err)
		}
		writeDir := func(dir, name, body string) {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/usr/bin/env bash\n"+body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeMock := func(name, body string) {
			writeDir(subMockBin, name, body)
		}
		writeMock("docker", mockDockerScript)
		writeMem := func(memMiB, swapMiB int64) string {
			p := filepath.Join(t.TempDir(), "meminfo")
			content := fmt.Sprintf("MemTotal: %d kB\nSwapTotal: %d kB\n", memMiB*1024, swapMiB*1024)
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			return p
		}
		runInRepo := func(repoDir, bashBin, script string, args, env []string) (int, string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, bashBin, append([]string{filepath.Join(repoDir, filepath.FromSlash(script))}, args...)...)
			cmd.WaitDelay = 5 * time.Second
			cmd.Dir = t.TempDir()
			cmd.Env = append([]string{
				"PATH=" + subMockBin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"HOME=" + t.TempDir(),
				"TMPDIR=" + t.TempDir(),
				"GOCACHE=" + testGoCache,
				"GOFLAGS=-mod=mod",
				"AMBI_PROC_MEMINFO=/nonexistent",
				"MOCK_DOCKER_LOG=" + dockerLog,
				"MOCK_EXTRACT_ROOT=" + extractRoot,
				"AMBI_VM_TIMEOUT=60",
			}, env...)
			out, err := cmd.CombinedOutput()
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				return exitErr.ExitCode(), string(out)
			}
			if err != nil {
				t.Fatalf("run %s (%s): %v", script, bashBin, err)
			}
			return 0, string(out)
		}
		runWithBash := func(bashBin, script string, args, env []string) (int, string) {
			return runInRepo(wtDir, bashBin, script, args, env)
		}
		return subHarness{
			mockRoot:    subMockRoot,
			mockBin:     subMockBin,
			dockerLog:   dockerLog,
			extractRoot: extractRoot,
			unamePath:   "PATH=" + unameBin + string(os.PathListSeparator) + subMockBin + string(os.PathListSeparator) + os.Getenv("PATH"),
			writeMock:   writeMock,
			writeDir:    writeDir,
			writeMem:    writeMem,
			runInRepo:   runInRepo,
			runWithBash: runWithBash,
			run: func(script string, args, env []string) (int, string) {
				return runWithBash("bash", script, args, env)
			},
		}
	}

	t.Run("container_probes_and_staging", func(st *testing.T) {
		st.Parallel()
		h := newSubHarness(st)
		dockerLog, extractRoot, run := h.dockerLog, h.extractRoot, h.run
		if rc, out := run("scripts/linux/container-test.sh", []string{"prepare"}, unattended); rc != 2 {
			st.Fatalf("unattended prepare rc=%d, want 2\n%s", rc, out)
		}
		if rc, out := run("scripts/linux/container-test.sh", []string{"wpe"}, nil); rc != 2 || !strings.Contains(out, "WPEPlatform") {
			st.Fatalf("wpe without AMBI_LINUX_WPE_IMAGE rc=%d, want 2\n%s", rc, out)
		}

		// The Docker daemon and its memory (the wpe group stops right after the
		// check, at the missing WPE image).
		for _, tc := range []struct {
			name     string
			env      []string
			rc       int
			want     string
			wantHost string
		}{
			{"current context", nil, 2, "WPEPlatform", ""},
			{"dedicated instance", []string{"HOME=" + colimaHome}, 2, "WPEPlatform", ambiHost},
			{"explicit DOCKER_HOST", []string{"HOME=" + colimaHome, "DOCKER_HOST=unix:///x.sock"}, 2, "WPEPlatform", "unix:///x.sock"},
			{"explicit DOCKER_CONTEXT", []string{"HOME=" + colimaHome, "DOCKER_CONTEXT=other"}, 2, "WPEPlatform", ""},
			{"stopped instance", []string{"HOME=" + colimaHome, "MOCK_DOCKER_DOWN=1"}, 2, "colima instance ambi-atspi is not running; start it with: colima start ambi-atspi", ambiHost},
			{"daemon down", []string{"MOCK_DOCKER_DOWN=1"}, 2, "Docker is unavailable via docker's current context", ""},
			{"memory at the threshold", []string{"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(minDockerMemoryMiB<<20, 10)}, 2, "WPEPlatform", ""},
			{"memory below the threshold", []string{"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(minDockerMemoryMiB<<20-1, 10)}, 2, fmt.Sprintf("%d MiB of memory, less than the %d MiB", minDockerMemoryMiB-1, minDockerMemoryMiB), ""},
		} {
			_ = os.Remove(dockerLog)
			rc, out := run("scripts/linux/container-test.sh", []string{"wpe"}, tc.env)
			logData, _ := os.ReadFile(dockerLog)
			if rc != tc.rc || !strings.Contains(out, tc.want) || !strings.Contains(string(logData), "info DOCKER_HOST="+tc.wantHost+"\n") {
				st.Fatalf("%s: rc=%d, want %d with %q and DOCKER_HOST=%q\n%s\ndocker calls:\n%s", tc.name, rc, tc.rc, tc.want, tc.wantHost, out, logData)
			}
		}
		// A missing image is not built in an unattended run.
		rc, out := run("scripts/linux/container-test.sh", []string{"x11"}, append([]string{"MOCK_DOCKER_NO_IMAGE=1"}, unattended...))
		if rc != 2 || !strings.Contains(out, "prepare once by hand") || strings.Contains(out, "UNEXPECTED_DOCKER_BUILD") {
			st.Fatalf("unattended missing image rc=%d, want 2 with the prepare hint\n%s", rc, out)
		}
		// Missing native libraries are not downloaded in an unattended run.
		// Clone mainRepo so mainRepo stays strictly read-only and third_party/ is absent.
		noDepsRepo := filepath.Join(st.TempDir(), "no-deps")
		if out, err := exec.Command("git", "clone", "-q", mainRepo, noDepsRepo).CombinedOutput(); err != nil {
			st.Fatalf("git clone mainRepo: %v\n%s", err, out)
		}
		if rc, out := h.runInRepo(noDepsRepo, "bash", "scripts/linux/container-test.sh", []string{"x11"}, unattended); rc != 2 || !strings.Contains(out, "ambi-dependencies download") {
			st.Fatalf("unattended missing libraries rc=%d, want 2 with the download hint\n%s", rc, out)
		}

		// Libraries found in the main repository are staged into the payload, never
		// into the worktree; every container carries the session label and the
		// exit trap removes the session's containers.
		_ = os.Remove(dockerLog)
		if rc, out := run("scripts/linux/container-test.sh", []string{"--arch", "arm64", "all"}, unattended); rc != 0 {
			st.Fatalf("container-test --arch arm64 all rc=%d, want 0\n%s", rc, out)
		}
		if _, err := os.Stat(filepath.Join(wtDir, "third_party")); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("container-test wrote to the worktree's third_party: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(extractRoot, "x11", "third_party", "wgpu", "linux-arm64", "libwgpu_native.so")); err != nil || string(data) != "lib:wgpu/linux-arm64/libwgpu_native.so" {
			st.Fatalf("staged library in the payload = %q, %v", data, err)
		}
		logData, err := os.ReadFile(dockerLog)
		if err != nil {
			st.Fatal(err)
		}
		runs := 0
		for line := range strings.SplitSeq(string(logData), "\n") {
			if strings.HasPrefix(line, "run ") {
				runs++
				if !strings.Contains(line, "--label ambi.test.session=sess-1") || !strings.Contains(line, "--pull=never") {
					st.Fatalf("docker run without the session label or --pull=never: %s", line)
				}
			}
		}
		if runs != 6 {
			st.Fatalf("container-test all started %d containers, want 6 (x11 x11-wm wayland sway ime gpu)\n%s", runs, logData)
		}
		if !strings.Contains(string(logData), "ps -aq --filter label=ambi.test.session=sess-1") {
			st.Fatalf("exit trap did not look up the session's containers:\n%s", logData)
		}
		// gpu group must pass -p 1, -timeout, ./internal/gpu/..., AMBI_REQUIRE_GPU=1,
		// and forward AMBI_GPU_TEST_TIMEOUT into the container (ADR-098 Q9).
		gpuArgs, err := os.ReadFile(filepath.Join(extractRoot, "gpu.args"))
		if err != nil {
			st.Fatalf("read gpu.args: %v", err)
		}
		gpuArgsStr := string(gpuArgs)
		for _, want := range []string{
			"-e AMBI_GPU_TEST_TIMEOUT=",
			"AMBI_REQUIRE_GPU=1",
			"go test -p 1 -json -count=1 -timeout",
			"./internal/gpu/...",
			"scripts/check-no-gpu-skip.sh /tmp/gpu.log",
		} {
			if !strings.Contains(gpuArgsStr, want) {
				st.Fatalf("gpu group args missing %q:\n%s", want, gpuArgsStr)
			}
		}

	})

	t.Run("container_arch_prepare_oom_mem", func(st *testing.T) {
		st.Parallel()
		h := newSubHarness(st)
		mockRoot, dockerLog, extractRoot, unamePath := h.mockRoot, h.dockerLog, h.extractRoot, h.unamePath
		run, runWithBash, writeMeminfo := h.run, h.runWithBash, h.writeMem
		// Architecture flags (--arch, --arch=), AMBI_LINUX_ARCH, uname -m inference,
		// prepare option stripping, invalid arch, and Linux host RAM+swap threshold.
		archCases := []struct {
			name     string
			args     []string
			env      []string
			rc       int
			wantOut  string
			wantLog  string
			wantFile string
		}{
			{
				name:     "--arch amd64 all",
				args:     []string{"--arch", "amd64", "all"},
				env:      unattended,
				rc:       0,
				wantLog:  "--platform linux/amd64",
				wantFile: filepath.Join(extractRoot, "x11", "third_party", "wgpu", "linux-amd64", "libwgpu_native.so"),
			},
			{
				name:     "--arch=amd64 x11",
				args:     []string{"--arch=amd64", "x11"},
				env:      unattended,
				rc:       0,
				wantLog:  "-v ambi-gui-go-build-amd64:/cache/build",
				wantFile: filepath.Join(extractRoot, "x11", "third_party", "accesskit", "linux-amd64", "libaccesskit.so"),
			},
			{
				name:    "AMBI_LINUX_ARCH=amd64",
				args:    []string{"ime"},
				env:     append([]string{"AMBI_LINUX_ARCH=amd64"}, unattended...),
				rc:      0,
				wantLog: "ambi-ime-linux-amd64:",
			},
			{
				name:    "CLI --arch overrides AMBI_LINUX_ARCH",
				args:    []string{"--arch", "arm64", "x11"},
				env:     append([]string{"AMBI_LINUX_ARCH=amd64"}, unattended...),
				rc:      0,
				wantLog: "-v ambi-gui-go-build:/cache/build",
			},
			{
				name:    "invalid --arch",
				args:    []string{"--arch", "386", "x11"},
				env:     unattended,
				rc:      1,
				wantOut: "unsupported Linux architecture",
			},
			{
				name:    "empty --arch=",
				args:    []string{"--arch=", "x11"},
				env:     unattended,
				rc:      1,
				wantOut: "--arch= requires amd64 or arm64",
			},
			{
				name:    "invalid AMBI_LINUX_ARCH",
				args:    []string{"x11"},
				env:     append([]string{"AMBI_LINUX_ARCH=riscv64"}, unattended...),
				rc:      1,
				wantOut: "unsupported Linux architecture",
			},
			{
				name:    "prepare mixed with group fails",
				args:    []string{"--arch", "amd64", "prepare", "x11"},
				env:     nil,
				rc:      1,
				wantOut: "Usage:",
			},
			{
				name:    "group mixed with prepare fails",
				args:    []string{"x11", "prepare"},
				env:     nil,
				rc:      1,
				wantOut: "Usage:",
			},
			{
				name:    "--arch without group fails",
				args:    []string{"--arch", "amd64"},
				env:     nil,
				rc:      1,
				wantOut: "Usage:",
			},
		}
		for _, tc := range archCases {
			_ = os.Remove(dockerLog)
			_ = os.RemoveAll(extractRoot)
			rc, out := run("scripts/linux/container-test.sh", tc.args, tc.env)
			if rc != tc.rc {
				st.Fatalf("%s: rc=%d, want %d\n%s", tc.name, rc, tc.rc, out)
			}
			if tc.wantOut != "" && !strings.Contains(out, tc.wantOut) {
				st.Fatalf("%s: output missing %q\n%s", tc.name, tc.wantOut, out)
			}
			if tc.wantLog != "" {
				data, _ := os.ReadFile(dockerLog)
				if !strings.Contains(string(data), tc.wantLog) {
					st.Fatalf("%s: docker log missing %q\n%s", tc.name, tc.wantLog, data)
				}
			}
			if tc.wantFile != "" {
				if _, err := os.Stat(tc.wantFile); err != nil {
					st.Fatalf("%s: missing staged file %s: %v", tc.name, tc.wantFile, err)
				}
			}
		}

		// --arch amd64 prepare builds linux/amd64 images and downloads linux-amd64 deps.
		_ = os.Remove(dockerLog)
		depsLog := filepath.Join(mockRoot, "deps.log")
		rc, out := run("scripts/linux/container-test.sh", []string{"--arch", "amd64", "prepare"}, []string{
			"MOCK_DOCKER_NO_IMAGE=1",
			"MOCK_ALLOW_BUILD=1",
			"MOCK_DEPS_LOG=" + depsLog,
		})
		if rc != 0 {
			st.Fatalf("--arch amd64 prepare rc=%d, want 0\n%s", rc, out)
		}
		prepDocker, _ := os.ReadFile(dockerLog)
		if !strings.Contains(string(prepDocker), "build --platform linux/amd64 -t ambi-gui-linux-amd64:") ||
			!strings.Contains(string(prepDocker), "build --platform linux/amd64 --build-arg BASE=ambi-gui-linux-amd64:") ||
			!strings.Contains(string(prepDocker), "ambi-ime-linux-amd64:") {
			st.Fatalf("--arch amd64 prepare unexpected docker build calls:\n%s", prepDocker)
		}
		prepDeps, _ := os.ReadFile(depsLog)
		if !strings.Contains(string(prepDeps), "download -target linux-amd64 -components wgpu,accesskit") {
			st.Fatalf("--arch amd64 prepare deps log = %q", prepDeps)
		}
		if rc, out := run("scripts/linux/container-test.sh", []string{"prepare", "--arch=amd64"}, []string{
			"MOCK_DOCKER_NO_IMAGE=1",
			"MOCK_ALLOW_BUILD=1",
		}); rc != 0 {
			st.Fatalf("prepare --arch=amd64 rc=%d, want 0\n%s", rc, out)
		}

		// prepare with AMBI_AUTO_FETCH=0 builds images without calling ambi-dependencies download.
		_ = os.Remove(depsLog)
		if rc, out := run("scripts/linux/container-test.sh", []string{"--arch", "amd64", "prepare"}, []string{
			"MOCK_DOCKER_NO_IMAGE=1",
			"MOCK_ALLOW_BUILD=1",
			"AMBI_AUTO_FETCH=0",
			"MOCK_DEPS_LOG=" + depsLog,
		}); rc != 0 {
			st.Fatalf("prepare --arch=amd64 with AMBI_AUTO_FETCH=0 rc=%d, want 0\n%s", rc, out)
		}
		if depData, err := os.ReadFile(depsLog); !errors.Is(err, os.ErrNotExist) && strings.Contains(string(depData), "download") {
			st.Fatalf("prepare with AMBI_AUTO_FETCH=0 unexpectedly downloaded deps:\n%s", depData)
		}

		// Container OOM detection: both docker inspect OOMKilled=true and container cgroup memory.events oom_kill > 0.
		oomMarkerDocker := filepath.Join(mockRoot, "oom-docker.marker")
		rc, out = run("scripts/linux/container-test.sh", []string{"--arch", "amd64", "x11"}, append([]string{
			"MOCK_DOCKER_OOM_KILLED=true",
			"MOCK_DOCKER_RUN_EXIT=137",
			"AMBI_TEST_OOM_MARKER=" + oomMarkerDocker,
		}, unattended...))
		if rc != 1 || !strings.Contains(out, "container-test: oom-detected group=x11 source=docker-state") {
			st.Fatalf("docker OOMKilled detection rc=%d, want 1 with oom-detected docker-state\n%s", rc, out)
		}
		if markerData, err := os.ReadFile(oomMarkerDocker); err != nil || !strings.Contains(string(markerData), "group=x11") {
			st.Fatalf("docker OOM marker = %q, %v", markerData, err)
		}
		if x11Args, err := os.ReadFile(filepath.Join(extractRoot, "x11.args")); err != nil || strings.Contains(string(x11Args), "--rm ") {
			st.Fatalf("container-test must omit --rm before docker inspect OOMKilled: %v\n%s", err, x11Args)
		}

		fakeCgroupEvents := filepath.Join(mockRoot, "memory.events")
		if err := os.WriteFile(fakeCgroupEvents, []byte("low 0\nhigh 0\nmax 1\noom 1\noom_kill 2\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		mockContainerOOM := filepath.Join(mockRoot, "container-cgroup-oom")
		_ = os.Remove(mockContainerOOM)
		oomMarkerCgroup := filepath.Join(mockRoot, "oom-cgroup.marker")
		rc, out = run("scripts/linux/container-test.sh", []string{"--arch", "amd64", "x11"}, append([]string{
			"MOCK_DOCKER_CGROUP_EVENTS=" + fakeCgroupEvents,
			"MOCK_CONTAINER_CGROUP_OOM=" + mockContainerOOM,
			"MOCK_DOCKER_RUN_EXIT=0",
			"AMBI_TEST_OOM_MARKER=" + oomMarkerCgroup,
		}, unattended...))
		if rc != 1 || !strings.Contains(out, "container-test: oom-detected group=x11 source=cgroup oom_kill=2") {
			st.Fatalf("cgroup oom_kill detection rc=%d, want 1 with cgroup oom-detected\n%s", rc, out)
		}
		if _, err := os.Stat(mockContainerOOM); err != nil {
			st.Fatalf("container trap did not write /tmp/.ambi-cgroup-oom: %v", err)
		}
		if markerData, err := os.ReadFile(oomMarkerCgroup); err != nil || !strings.Contains(string(markerData), "group=x11") {
			st.Fatalf("cgroup OOM marker = %q, %v", markerData, err)
		}
		if dlog, _ := os.ReadFile(dockerLog); !strings.Contains(string(dlog), "cp ambi-gui-x11-") || !strings.Contains(string(dlog), ":/tmp/.ambi-cgroup-oom.") || !strings.Contains(string(dlog), "cgroup-oom.x11") {
			st.Fatalf("host did not probe per-session cgroup oom marker via docker cp:\n%s", dlog)
		}

		// Pre-seeded OOM marker inside a base/custom image must be removed before test run when oom_kill=0.
		noOOMEvents := filepath.Join(mockRoot, "memory-no-oom.events")
		if err := os.WriteFile(noOOMEvents, []byte("low 0\nhigh 0\noom_kill 0\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(mockContainerOOM, []byte("stale=1\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		_ = os.Remove(oomMarkerCgroup)
		rc, out = run("scripts/linux/container-test.sh", []string{"--arch", "amd64", "x11"}, append([]string{
			"MOCK_DOCKER_CGROUP_EVENTS=" + noOOMEvents,
			"MOCK_CONTAINER_CGROUP_OOM=" + mockContainerOOM,
			"MOCK_DOCKER_RUN_EXIT=0",
			"AMBI_TEST_OOM_MARKER=" + oomMarkerCgroup,
		}, unattended...))
		if rc != 0 {
			st.Fatalf("pre-seeded OOM marker without oom_kill rc=%d, want 0\n%s", rc, out)
		}
		if _, err := os.Stat(mockContainerOOM); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("pre-seeded container OOM marker was not cleared at start: %v", err)
		}
		if _, err := os.Stat(oomMarkerCgroup); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("false OOM marker written without oom_kill: %v", err)
		}

		_ = os.Remove(dockerLog)
		if rc, out := run("scripts/linux/container-test.sh", []string{"x11"}, append([]string{unamePath, "MOCK_UNAME_S=Darwin", "MOCK_UNAME_M=x86_64"}, unattended...)); rc != 0 {
			st.Fatalf("uname -m x86_64 inference rc=%d, want 0\n%s", rc, out)
		} else {
			dlog, _ := os.ReadFile(dockerLog)
			if !strings.Contains(string(dlog), "--platform linux/amd64") {
				st.Fatalf("uname -m x86_64 did not select linux/amd64:\n%s", dlog)
			}
		}
		_ = os.Remove(dockerLog)
		if rc, out := run("scripts/linux/container-test.sh", []string{"x11"}, append([]string{unamePath, "MOCK_UNAME_S=Darwin", "MOCK_UNAME_M=aarch64"}, unattended...)); rc != 0 {
			st.Fatalf("uname -m aarch64 inference rc=%d, want 0\n%s", rc, out)
		} else {
			dlog, _ := os.ReadFile(dockerLog)
			if !strings.Contains(string(dlog), "--platform linux/arm64") || !strings.Contains(string(dlog), "-v ambi-gui-go-build:/cache/build") {
				st.Fatalf("uname -m aarch64 did not select linux/arm64:\n%s", dlog)
			}
		}
		if rc, out := run("scripts/linux/container-test.sh", []string{"x11"}, append([]string{unamePath, "MOCK_UNAME_S=Darwin", "MOCK_UNAME_M=mips64"}, unattended...)); rc != 1 || !strings.Contains(out, "unsupported Linux architecture") {
			st.Fatalf("unknown uname -m mips64 rc=%d, want 1\n%s", rc, out)
		}

		memCases := []struct {
			name    string
			env     []string
			rc      int
			wantOut string
		}{
			{
				name: "linux host 3915 MiB + 8192 MiB swap passes",
				env: []string{
					unamePath,
					"MOCK_UNAME_S=Linux",
					"MOCK_UNAME_M=x86_64",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(3915<<20, 10),
					"AMBI_PROC_MEMINFO=" + writeMeminfo(3915, 8192),
				},
				rc:      0,
				wantOut: "3915 MiB RAM + 8192 MiB swap",
			},
			{
				name: "linux host boundary 3072 + 2560 = 5632 MiB passes",
				env: []string{
					unamePath,
					"MOCK_UNAME_S=Linux",
					"MOCK_UNAME_M=x86_64",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(3072<<20, 10),
					"AMBI_PROC_MEMINFO=" + writeMeminfo(3072, 2560),
				},
				rc: 0,
			},
			{
				name: "linux host RAM below 3072 MiB fails",
				env: []string{
					unamePath,
					"MOCK_UNAME_S=Linux",
					"MOCK_UNAME_M=x86_64",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(3071<<20, 10),
					"AMBI_PROC_MEMINFO=" + writeMeminfo(3071, 8192),
				},
				rc:      2,
				wantOut: "less than the 3072 MiB",
			},
			{
				name: "linux host RAM+swap below 5632 MiB fails",
				env: []string{
					unamePath,
					"MOCK_UNAME_S=Linux",
					"MOCK_UNAME_M=x86_64",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(3072<<20, 10),
					"AMBI_PROC_MEMINFO=" + writeMeminfo(3072, 2559),
				},
				rc:      2,
				wantOut: "less than the 5632 MiB",
			},
			{
				name: "colima VM ignores host swap and enforces 5632 MiB RAM",
				env: []string{
					unamePath,
					"HOME=" + colimaHome,
					"MOCK_UNAME_S=Linux",
					"MOCK_UNAME_M=arm64",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(5631<<20, 10),
					"AMBI_PROC_MEMINFO=" + writeMeminfo(3915, 8192),
				},
				rc:      2,
				wantOut: "less than the 5632 MiB",
			},
			{
				name: "AMBI_MIN_DOCKER_MEMORY_MIB override lowers limit",
				env: []string{
					unamePath,
					"MOCK_UNAME_S=Linux",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(3500<<20, 10),
					"AMBI_MIN_DOCKER_MEMORY_MIB=3500",
				},
				rc: 0,
			},
			{
				name: "AMBI_MIN_DOCKER_MEMORY_MIB override enforces higher RAM limit",
				env: []string{
					unamePath,
					"MOCK_UNAME_S=Linux",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(3915<<20, 10),
					"AMBI_PROC_MEMINFO=" + writeMeminfo(3915, 8192),
					"AMBI_MIN_DOCKER_MEMORY_MIB=4096",
				},
				rc:      2,
				wantOut: "less than the 4096 MiB",
			},
			{
				name: "remote ssh docker context endpoint ignores host swap",
				env: []string{
					unamePath,
					"MOCK_UNAME_S=Linux",
					"MOCK_UNAME_M=x86_64",
					"MOCK_DOCKER_CONTEXT_ENDPOINT=ssh://remote-docker",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(3915<<20, 10),
					"AMBI_PROC_MEMINFO=" + writeMeminfo(3915, 8192),
				},
				rc:      2,
				wantOut: "less than the 5632 MiB",
			},
			{
				name: "colima context endpoint ignores host swap",
				env: []string{
					unamePath,
					"MOCK_UNAME_S=Linux",
					"MOCK_UNAME_M=x86_64",
					"MOCK_DOCKER_CONTEXT_ENDPOINT=unix:///home/testuser/.colima/default/docker.sock",
					"MOCK_DOCKER_MEMORY=" + strconv.FormatInt(3915<<20, 10),
					"AMBI_PROC_MEMINFO=" + writeMeminfo(3915, 8192),
				},
				rc:      2,
				wantOut: "less than the 5632 MiB",
			},
			{
				name: "leading-zero AMBI_MIN_DOCKER_MEMORY_MIB rejected as invalid base-10",
				env: []string{
					"AMBI_MIN_DOCKER_MEMORY_MIB=0800",
				},
				rc:      1,
				wantOut: "invalid AMBI_MIN_DOCKER_MEMORY_MIB",
			},
		}
		for _, tc := range memCases {
			rc, out := run("scripts/linux/container-test.sh", []string{"x11"}, append(tc.env, unattended...))
			if rc != tc.rc || (tc.wantOut != "" && !strings.Contains(out, tc.wantOut)) {
				st.Fatalf("%s: rc=%d, want %d with %q\n%s", tc.name, rc, tc.rc, tc.wantOut, out)
			}
		}

		// Verify macOS /bin/bash (3.2) runtime compatibility when available.
		if _, err := os.Stat("/bin/bash"); err == nil {
			if rc, out := runWithBash("/bin/bash", "scripts/linux/container-test.sh", []string{"--arch", "amd64", "all"}, unattended); rc != 0 {
				st.Fatalf("/bin/bash 3.2 container-test --arch amd64 all rc=%d, want 0\n%s", rc, out)
			}
		}

	})

	t.Run("remote_host_sweep", func(st *testing.T) {
		st.Parallel()
		h := newSubHarness(st)
		mockRoot, mockBin, dockerLog := h.mockRoot, h.mockBin, h.dockerLog
		writeMock, run, runWithBash := h.writeMock, h.run, h.runWithBash
		// Test remote-host-sweep.sh with mock systemctl, docker, git bare repo, and expired data.
		sweepRoot := st.TempDir()
		for _, sub := range []string{"sessions", "runs/live-sess", "runs/expired-sess", "runs/unit-only-live"} {
			if err := os.MkdirAll(filepath.Join(sweepRoot, sub), 0o755); err != nil {
				st.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(sweepRoot, "sessions", "live-sess.alive"), []byte("ok\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sweepRoot, "sessions", "run-a-b.alive"), []byte("ok\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sweepRoot, "sessions", "build-linux-gui.alive"), []byte("ok\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		oldTime15m := time.Now().Add(-15 * time.Minute)
		for _, staleName := range []string{"stale-sess.alive", "stale-user.alive", "run-a.alive", "build.alive", "bare-unit.alive"} {
			p := filepath.Join(sweepRoot, "sessions", staleName)
			if err := os.WriteFile(p, []byte("ok\n"), 0o644); err != nil {
				st.Fatal(err)
			}
			if err := os.Chtimes(p, oldTime15m, oldTime15m); err != nil {
				st.Fatal(err)
			}
		}
		staleAlive := filepath.Join(sweepRoot, "sessions", "stale-sess.alive")
		oldTime15d := time.Now().Add(-15 * 24 * time.Hour)
		for _, oldRun := range []string{"expired-sess", "unit-only-live"} {
			if err := os.Chtimes(filepath.Join(sweepRoot, "runs", oldRun), oldTime15d, oldTime15d); err != nil {
				st.Fatal(err)
			}
		}
		bareRepo := filepath.Join(sweepRoot, "repo.git")
		if out, err := exec.Command("git", "init", "--bare", "-q", bareRepo).CombinedOutput(); err != nil {
			st.Fatalf("git init bare: %v\n%s", err, out)
		}
		if out, err := exec.Command("git", "-C", mainRepo, "push", "-q", bareRepo, "HEAD:refs/heads/seed").CombinedOutput(); err != nil {
			st.Fatalf("push seed: %v\n%s", err, out)
		}
		treeOut, err := exec.Command("git", "-C", mainRepo, "rev-parse", "HEAD^{tree}").Output()
		if err != nil {
			st.Fatal(err)
		}
		treeHash := strings.TrimSpace(string(treeOut))
		createSnapshotRef := func(refName string, commitDate time.Time, looseMtime *time.Time) {
			commitCmd := exec.Command("git", "-C", bareRepo, "commit-tree", treeHash, "-m", refName)
			commitCmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_AUTHOR_DATE="+commitDate.UTC().Format(time.RFC3339),
				"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e", "GIT_COMMITTER_DATE="+commitDate.UTC().Format(time.RFC3339),
			)
			cidOut, err := commitCmd.CombinedOutput()
			if err != nil {
				st.Fatalf("commit-tree: %v\n%s", err, cidOut)
			}
			cid := strings.TrimSpace(string(cidOut))
			if out, err := exec.Command("git", "-C", bareRepo, "update-ref", refName, cid).CombinedOutput(); err != nil {
				st.Fatalf("update-ref: %v\n%s", err, out)
			}
			if looseMtime != nil {
				loosePath := filepath.Join(bareRepo, filepath.FromSlash(refName))
				if err := os.Chtimes(loosePath, *looseMtime, *looseMtime); err != nil {
					st.Fatal(err)
				}
			}
		}
		createSnapshotRef("refs/ambi-test/recent-wt", time.Now(), nil)
		createSnapshotRef("refs/ambi-test/old-commit-fresh-ref", oldTime15d, nil)
		oldRefTime := time.Now().Add(-15 * 24 * time.Hour)
		createSnapshotRef("refs/ambi-test/old-wt", oldTime15d, &oldRefTime)
		createSnapshotRef("refs/ambi-test/packed-wt", oldTime15d, &oldRefTime)
		// Pack packed-wt only (no loose file and no reflog -> missing trustworthy update time -> preserved).
		if out, err := exec.Command("git", "-C", bareRepo, "pack-refs", "--all").CombinedOutput(); err != nil {
			st.Fatalf("pack-refs: %v\n%s", err, out)
		}
		// Recreate the loose refs for the three loose test cases with controlled mtimes.
		for _, item := range []struct {
			name  string
			mtime *time.Time
		}{
			{"refs/ambi-test/recent-wt", nil},
			{"refs/ambi-test/old-commit-fresh-ref", nil},
			{"refs/ambi-test/old-wt", &oldRefTime},
		} {
			oidOut, err := exec.Command("git", "-C", bareRepo, "rev-parse", item.name).Output()
			if err != nil {
				st.Fatal(err)
			}
			loosePath := filepath.Join(bareRepo, filepath.FromSlash(item.name))
			if err := os.MkdirAll(filepath.Dir(loosePath), 0o755); err != nil {
				st.Fatal(err)
			}
			if err := os.WriteFile(loosePath, oidOut, 0o644); err != nil {
				st.Fatal(err)
			}
			if item.mtime != nil {
				if err := os.Chtimes(loosePath, *item.mtime, *item.mtime); err != nil {
					st.Fatal(err)
				}
			}
		}
		_ = exec.Command("git", "-C", bareRepo, "update-ref", "-d", "refs/heads/seed").Run()

		stoppedUnitsFile := filepath.Join(mockRoot, "stopped_units.txt")
		systemctlLog := filepath.Join(mockRoot, "systemctl.log")
		writeMock("systemctl", `set -euo pipefail
	printf '%s\n' "$*" >>"$MOCK_SYSTEMCTL_LOG"
	is_user=0
	if [[ ${1:-} == --user ]]; then
	  is_user=1
	  shift
	fi
	stopped_file=${MOCK_SYSTEMCTL_STOPPED:-}
	emit_unit() {
	  local unit=$1 line=$2
	  if [[ -n $stopped_file && -f $stopped_file ]] && grep -Fxq -- "$unit" "$stopped_file"; then
	    return 0
	  fi
	  printf '%s\n' "$line"
	}
	case "${1:-}" in
	  list-units)
	    [[ ${MOCK_SYSTEMCTL_LIST_FAIL:-0} == 1 ]] && exit 1
	    if (( is_user )); then
	      emit_unit "ambi-test-stale-user-linux-gui.service" "ambi-test-stale-user-linux-gui.service loaded active running stale user test"
	    else
	      emit_unit "ambi-test-stale-sess-linux-gui.service" "ambi-test-stale-sess-linux-gui.service loaded active running stale test"
	      emit_unit "ambi-test-live-sess-linux-gui.service" "ambi-test-live-sess-linux-gui.service loaded active running live test"
	      emit_unit "ambi-test-unit-only-live-linux-gui.service" "ambi-test-unit-only-live-linux-gui.service loaded active running unit only live"
	      emit_unit "ambi-test-run-a-linux-gui.service" "ambi-test-run-a-linux-gui.service loaded active running run-a test"
	      emit_unit "ambi-test-run-a-b-linux-gui.service" "ambi-test-run-a-b-linux-gui.service loaded active running run-a-b test"
	      emit_unit "ambi-test-build-linux-gui-linux-gui.service" "ambi-test-build-linux-gui-linux-gui.service loaded active running build-linux-gui test"
	      emit_unit "ambi-test-bare-unit.service" "ambi-test-bare-unit.service loaded active running bare custom unit"
	      emit_unit "ambi-test-stale-busy-linux-gui.service" "ambi-test-stale-busy-linux-gui.service loaded active running stale busy test"
	      emit_unit "ambi-test-run-a.timer" "ambi-test-run-a.timer loaded active waiting timer"
	    fi
	    ;;
	  stop)
	    [[ ${MOCK_SYSTEMCTL_STOP_FAIL:-0} == 1 ]] && exit 1
	    shift
	    if [[ -n $stopped_file ]]; then
	      for u in "$@"; do
	        [[ $u == -* ]] && continue
	        printf '%s\n' "$u" >>"$stopped_file"
	      done
	    fi
	    exit 0
	    ;;
	  reset-failed)
	    exit 0
	    ;;
	esac
	`)
		newDigest := strings.Repeat("a", 64)
		oldDigest := strings.Repeat("b", 64)
		inUseDigest := strings.Repeat("c", 64)
		imagesListFile := filepath.Join(mockRoot, "images.txt")
		if err := os.WriteFile(imagesListFile, []byte(strings.Join([]string{
			"ambi-gui-linux-amd64|" + newDigest + "|imgnew1111111",
			"ambi-gui-linux-amd64|" + oldDigest + "|imgold2222222",
			"ambi-gui-linux-amd64|" + inUseDigest + "|imguse3333333",
			"ambi-gui-linux-amd64|dev|imgdev4444444",
			"crbot-linux-amd64|" + oldDigest + "|imgcrbot55555",
		}, "\n")+"\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		psListFile := filepath.Join(mockRoot, "ps.txt")
		if err := os.WriteFile(psListFile, []byte(strings.Join([]string{
			"cid-live|live-sess|running|ambi-gui-x11-live",
			"cid-unit-only|unit-only-live|running|ambi-gui-x11-unit",
			"cid-run-ab|run-a-b|running|ambi-gui-x11-run-ab",
			"cid-orphan|orphan-sess|exited|ambi-gui-x11-orphan",
			"cid-created|created-orphan|created|ambi-gui-x11-created",
			"cid-stale|stale-sess|running|ambi-gui-x11-stale",
		}, "\n")+"\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		dfListFile := filepath.Join(mockRoot, "df.txt")
		if err := os.WriteFile(dfListFile, []byte("Local Volumes space usage:\nVOLUME NAME       LINKS     SIZE\nambi-gui-go-build-amd64   0   5.0MB\nambi-gui-go-build-arm64   0   9.0GB\nambi-gui-go-build-backup   0   9.0GB\nambi-gui-go-mod   0   64MB\n\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		volCacheRoot := filepath.Join(mockRoot, "vol-cache")
		volAmd64 := filepath.Join(volCacheRoot, "ambi-gui-go-build-amd64")
		if err := os.MkdirAll(filepath.Join(volAmd64, "sub"), 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(volAmd64, "empty_dir"), 0o755); err != nil {
			st.Fatal(err)
		}
		oldCacheObj := filepath.Join(volAmd64, "sub", "old.obj")
		newCacheObj := filepath.Join(volAmd64, "sub", "new.obj")
		if err := os.WriteFile(oldCacheObj, make([]byte, 3*1048576), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(newCacheObj, make([]byte, 2*1048576), 0o644); err != nil {
			st.Fatal(err)
		}
		oldCacheTime := time.Now().Add(-2 * time.Hour)
		if err := os.Chtimes(oldCacheObj, oldCacheTime, oldCacheTime); err != nil {
			st.Fatal(err)
		}
		trimBin := filepath.Join(mockRoot, "trim-bin")
		if err := os.MkdirAll(trimBin, 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(trimBin, "du"), []byte(`#!/usr/bin/env bash
	set -euo pipefail
	if [[ ${1:-} == -sb ]]; then
	  dir=$2
	  total=0
	  while IFS= read -r -d '' f; do
	    sz=$(stat -c %s "$f" 2>/dev/null || stat -f %z "$f")
	    total=$((total + sz))
	  done < <(/usr/bin/find "$dir" -type f -print0)
	  printf '%d\t%s\n' "$total" "$dir"
	  exit 0
	fi
	exec /usr/bin/du "$@"
	`), 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(trimBin, "find"), []byte(`#!/usr/bin/env bash
	set -euo pipefail
	if [[ $* == *"-printf"* ]]; then
	  dir=$1
	  while IFS= read -r -d '' f; do
	    meta=$(stat -c '%Y %s %n' "$f" 2>/dev/null || stat -f '%m %z %N' "$f")
	    printf '%s\0' "$meta"
	  done < <(/usr/bin/find "$dir" -type f -print0)
	  exit 0
	fi
	exec /usr/bin/find "$@"
	`), 0o755); err != nil {
			st.Fatal(err)
		}

		_ = os.Remove(dockerLog)
		_ = os.Remove(systemctlLog)
		sweepEnv := []string{
			"MOCK_SYSTEMCTL_LOG=" + systemctlLog,
			"MOCK_SYSTEMCTL_STOPPED=" + stoppedUnitsFile,
			"MOCK_DOCKER_IMAGES_FILE=" + imagesListFile,
			"MOCK_DOCKER_PS_FILE=" + psListFile,
			"MOCK_DOCKER_PS_IDS=cid-live",
			"MOCK_DOCKER_USED_IMAGES=ambi-gui-linux-amd64:" + inUseDigest,
			"MOCK_DOCKER_INSPECT_IMAGES=sha256:imguse3333333",
			"MOCK_DOCKER_VOLUMES=ambi-gui-go-build-amd64\nambi-gui-go-build-arm64\nambi-gui-go-build-backup\nambi-gui-go-mod",
			"MOCK_DOCKER_DF_FILE=" + dfListFile,
			"MOCK_SWEEP_VOL_ROOT=" + volCacheRoot,
			"MOCK_TRIM_BIN=" + trimBin,
			"AMBI_SWEEP_GO_CACHE_MAX_MIB=4",
			"AMBI_SWEEP_MOCK_USER_BUS=" + filepath.Join(mockRoot, "xdg"),
			"AMBI_SWEEP_DISK_WARN_MIB=999999999",
		}
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot}, sweepEnv); rc != 0 {
			st.Fatalf("remote-host-sweep.sh rc=%d, want 0\n%s", rc, out)
		} else if !strings.Contains(out, "stopped stale unit ambi-test-stale-sess-linux-gui.service") ||
			!strings.Contains(out, "stopped stale unit ambi-test-stale-user-linux-gui.service") ||
			!strings.Contains(out, "stopped stale unit ambi-test-run-a-linux-gui.service") ||
			!strings.Contains(out, "removed stale heartbeat build.alive") ||
			!strings.Contains(out, "removed orphan container ambi-gui-x11-orphan") ||
			!strings.Contains(out, "removed orphan container ambi-gui-x11-created") ||
			!strings.Contains(out, "removed orphan container ambi-gui-x11-stale") ||
			!strings.Contains(out, "removed expired run dir expired-sess") ||
			!strings.Contains(out, "deleted expired ref refs/ambi-test/old-wt") ||
			!strings.Contains(out, "pruned stale image ambi-gui-linux-amd64:"+oldDigest) ||
			!strings.Contains(out, "pruned_images=1") ||
			!strings.Contains(out, "trimmed Go build cache volume ambi-gui-go-build-amd64") ||
			!strings.Contains(out, "trimmed_volumes=1") ||
			!strings.Contains(out, "WARN low disk space") {
			st.Fatalf("remote-host-sweep.sh missing expected actions:\n%s", out)
		}
		sysLogData, _ := os.ReadFile(systemctlLog)
		if strings.Contains(string(sysLogData), "stop ambi-test-run-a-b-linux-gui.service") ||
			strings.Contains(string(sysLogData), "stop ambi-test-build-linux-gui") ||
			strings.Contains(string(sysLogData), "stop ambi-test-bare-unit.service") ||
			strings.Contains(string(sysLogData), "stop ambi-test-run-a.timer") ||
			strings.Contains(string(sysLogData), "stop ambi-test-live-sess-linux-gui.service") ||
			strings.Contains(string(sysLogData), "stop ambi-test-unit-only-live-linux-gui.service") {
			st.Fatalf("sweep stopped an active, bare, or non-service unit:\n%s", sysLogData)
		}
		if _, err := os.Stat(staleAlive); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("stale.alive should have been removed: %v", err)
		}
		for _, kept := range []string{
			filepath.Join(sweepRoot, "sessions", "live-sess.alive"),
			filepath.Join(sweepRoot, "sessions", "run-a-b.alive"),
			filepath.Join(sweepRoot, "sessions", "build-linux-gui.alive"),
			filepath.Join(sweepRoot, "runs", "live-sess"),
			filepath.Join(sweepRoot, "runs", "unit-only-live"),
		} {
			if _, err := os.Stat(kept); err != nil {
				st.Fatalf("active path %s should be preserved: %v", kept, err)
			}
		}
		if _, err := os.Stat(filepath.Join(sweepRoot, "runs", "expired-sess")); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("runs/expired-sess should have been removed: %v", err)
		}
		for _, keptRef := range []string{"refs/ambi-test/recent-wt", "refs/ambi-test/old-commit-fresh-ref", "refs/ambi-test/packed-wt"} {
			if err := exec.Command("git", "-C", bareRepo, "show-ref", "--verify", "--quiet", keptRef).Run(); err != nil {
				st.Fatalf("ref %s should be preserved: %v", keptRef, err)
			}
		}
		if err := exec.Command("git", "-C", bareRepo, "show-ref", "--verify", "--quiet", "refs/ambi-test/old-wt").Run(); err == nil {
			st.Fatalf("old ref refs/ambi-test/old-wt should have been deleted")
		}
		sweepDocker, _ := os.ReadFile(dockerLog)
		if strings.Contains(string(sweepDocker), "rm -f cid-live") ||
			strings.Contains(string(sweepDocker), "rm -f cid-unit-only") ||
			strings.Contains(string(sweepDocker), "rm -f cid-run-ab") ||
			!strings.Contains(string(sweepDocker), "rm -f cid-orphan") ||
			!strings.Contains(string(sweepDocker), "rm -f cid-created") ||
			!strings.Contains(string(sweepDocker), "rm -f cid-stale") ||
			!strings.Contains(string(sweepDocker), "rmi ambi-gui-linux-amd64:"+oldDigest) ||
			!strings.Contains(string(sweepDocker), "-v ambi-gui-go-build-amd64:/cache/build") ||
			strings.Contains(string(sweepDocker), "ambi-gui-go-build-arm64") ||
			strings.Contains(string(sweepDocker), "ambi-gui-go-build-backup") ||
			strings.Contains(string(sweepDocker), "rmi ambi-gui-linux-amd64:"+newDigest) ||
			strings.Contains(string(sweepDocker), "rmi ambi-gui-linux-amd64:"+inUseDigest) ||
			strings.Contains(string(sweepDocker), "rmi ambi-gui-linux-amd64:dev") ||
			strings.Contains(string(sweepDocker), "crbot-linux-amd64") {
			st.Fatalf("sweep docker operations violated whitelist:\n%s", sweepDocker)
		}
		if _, err := os.Stat(oldCacheObj); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("trimmed Go cache should delete old.obj: %v", err)
		}
		if _, err := os.Stat(newCacheObj); err != nil {
			st.Fatalf("trimmed Go cache should preserve new.obj: %v", err)
		}
		if _, err := os.Stat(filepath.Join(volAmd64, "empty_dir")); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("trimmed Go cache should delete empty_dir: %v", err)
		}
		if sweepLogData, err := os.ReadFile(filepath.Join(sweepRoot, "sweep.log")); err != nil || !strings.Contains(string(sweepLogData), "sweep: summary") {
			st.Fatalf("sweep.log missing summary: %v\n%s", err, sweepLogData)
		}

		// Verify sweep boundary guards: invalid --root, symlinked --root/runs, list-units/stop failures, run.lock contention, volume ps failure.
		for _, badRoot := range []string{"/", "/var", "/tmp/../bad"} {
			if rc, _ := run("scripts/linux/remote-host-sweep.sh", []string{"--root", badRoot, "--no-log-file"}, nil); rc != 1 {
				st.Fatalf("sweep --root %q rc=%d, want 1", badRoot, rc)
			}
		}
		symlinkRoot := filepath.Join(st.TempDir(), "symroot")
		if err := os.Symlink(sweepRoot, symlinkRoot); err != nil {
			st.Fatal(err)
		}
		if rc, _ := run("scripts/linux/remote-host-sweep.sh", []string{"--root", symlinkRoot, "--no-log-file"}, nil); rc != 1 {
			st.Fatalf("sweep symlink root rc=%d, want 1", rc)
		}
		symRunsRoot := st.TempDir()
		if err := os.Symlink(st.TempDir(), filepath.Join(symRunsRoot, "runs")); err != nil {
			st.Fatal(err)
		}
		if rc, _ := run("scripts/linux/remote-host-sweep.sh", []string{"--root", symRunsRoot, "--no-log-file"}, nil); rc != 1 {
			st.Fatalf("sweep symlink runs/ rc=%d, want 1", rc)
		}

		// Re-create stale-sess.alive for failure-preservation tests.
		if err := os.WriteFile(staleAlive, []byte("ok\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.Chtimes(staleAlive, oldTime15m, oldTime15m); err != nil {
			st.Fatal(err)
		}
		rmCmdRe := regexp.MustCompile(`(?m)^rm -f `)
		_ = os.Remove(dockerLog)
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, append([]string{"MOCK_SYSTEMCTL_LIST_FAIL=1"}, sweepEnv...)); rc != 0 {
			st.Fatalf("sweep list-units fail rc=%d, want 0\n%s", rc, out)
		} else if dlog, _ := os.ReadFile(dockerLog); rmCmdRe.Match(dlog) {
			st.Fatalf("sweep removed containers when list-units failed:\n%s", dlog)
		}
		if _, err := os.Stat(staleAlive); err != nil {
			st.Fatalf("stale.alive should be preserved when list-units failed: %v", err)
		}

		_ = os.Remove(dockerLog)
		_ = os.Remove(stoppedUnitsFile)
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, append([]string{"MOCK_SYSTEMCTL_STOP_FAIL=1"}, sweepEnv...)); rc != 0 {
			st.Fatalf("sweep stop fail rc=%d, want 0\n%s", rc, out)
		} else if dlog, _ := os.ReadFile(dockerLog); strings.Contains(string(dlog), "rm -f cid-stale") {
			st.Fatalf("sweep removed cid-stale when systemctl stop failed:\n%s", dlog)
		}
		if _, err := os.Stat(staleAlive); err != nil {
			st.Fatalf("stale.alive should be preserved when systemctl stop failed: %v", err)
		}

		// Volume ps failure must never be treated as empty/idle; rmi failure must not increment pruned_images.
		_ = os.Remove(dockerLog)
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, append([]string{"MOCK_DOCKER_RMI_FAIL=1"}, sweepEnv...)); rc != 0 || !strings.Contains(out, "pruned_images=0") {
			st.Fatalf("sweep rmi failure rc=%d\n%s", rc, out)
		}
		_ = os.Remove(dockerLog)
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, append([]string{"MOCK_DOCKER_VOL_PS_FAIL=1"}, sweepEnv...)); rc != 0 || !strings.Contains(out, "skipped Go build cache trim for ambi-gui-go-build-amd64 (docker ps failed)") {
			st.Fatalf("sweep volume ps failure rc=%d\n%s", rc, out)
		} else if dlog, _ := os.ReadFile(dockerLog); strings.Contains(string(dlog), "--label ambi.test.sweep=1") {
			st.Fatalf("sweep trimmed volume despite docker ps failure:\n%s", dlog)
		}

		// Pre-lock Step 1 (sweep.lock only) vs run.lock behavior:
		// Case A: A dead orchestrator left an orphaned stale unit holding run.lock.
		// Step 1 stops the stale unit before run.lock, unblocking flock -w 5 so Steps 2-5 run.
		liveLockAlive := filepath.Join(sweepRoot, "sessions", "live-sess.alive")
		if err := os.WriteFile(liveLockAlive, []byte("ok\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		staleBusyAlive := filepath.Join(sweepRoot, "sessions", "stale-busy.alive")
		if err := os.WriteFile(staleBusyAlive, []byte("ok\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.Chtimes(staleBusyAlive, oldTime15m, oldTime15m); err != nil {
			st.Fatal(err)
		}
		expiredBusyRun := filepath.Join(sweepRoot, "runs", "expired-busy")
		if err := os.MkdirAll(expiredBusyRun, 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.Chtimes(expiredBusyRun, oldTime15d, oldTime15d); err != nil {
			st.Fatal(err)
		}
		createSnapshotRef("refs/ambi-test/old-busy-wt", oldTime15d, &oldRefTime)

		expiredIncoming := filepath.Join(sweepRoot, "deps-cache", ".incoming", "expired-incoming-sess")
		if err := os.MkdirAll(expiredIncoming, 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(expiredIncoming, "part"), []byte("stale"), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.Chtimes(expiredIncoming, oldTime15d, oldTime15d); err != nil {
			st.Fatal(err)
		}

		_ = os.Remove(dockerLog)
		_ = os.Remove(systemctlLog)
		unwedgeCmd := exec.Command("bash", "-c", `
			exec 9>"$1"
			flock -n 9 || exit 1
			printf 'LOCKED\n'
			for _ in $(seq 1 100); do
				if [[ -f "$2" ]] && grep -Fxq -- "ambi-test-stale-busy-linux-gui.service" "$2"; then
					exit 0
				fi
				sleep 0.05
			done
			exit 2
		`, "_", filepath.Join(sweepRoot, "run.lock"), stoppedUnitsFile)
		unwedgeCmd.Env = []string{"PATH=" + mockBin + string(os.PathListSeparator) + os.Getenv("PATH")}
		unwedgeOut, err := unwedgeCmd.StdoutPipe()
		if err != nil {
			st.Fatal(err)
		}
		if err := unwedgeCmd.Start(); err != nil {
			st.Fatal(err)
		}
		buf := make([]byte, 7)
		if _, err := io.ReadFull(unwedgeOut, buf); err != nil || string(buf) != "LOCKED\n" {
			_ = unwedgeCmd.Process.Kill()
			st.Fatalf("failed acquiring unwedge run.lock: %v %q", err, string(buf))
		}
		rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, sweepEnv)
		if err := unwedgeCmd.Wait(); err != nil {
			st.Fatalf("unwedge lock holder exited unexpectedly: %v", err)
		}
		if rc != 0 || strings.Contains(out, "run.lock busy") {
			st.Fatalf("expected stale unit stop to release run.lock for flock -w 5, got rc=%d\n%s", rc, out)
		}
		if slog, _ := os.ReadFile(systemctlLog); !strings.Contains(string(slog), "stop ambi-test-stale-busy-linux-gui.service") || strings.Contains(string(slog), "stop ambi-test-live-sess-linux-gui.service") {
			st.Fatalf("sweep should stop stale-busy without stopping live-sess:\n%s", slog)
		}
		if _, err := os.Stat(staleBusyAlive); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("stale-busy.alive should be removed: %v", err)
		}
		if _, err := os.Stat(liveLockAlive); err != nil {
			st.Fatalf("fresh live-sess.alive should be preserved: %v", err)
		}
		if _, err := os.Stat(expiredBusyRun); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("runs/expired-busy should be removed once unwedged: %v", err)
		}
		if _, err := os.Stat(expiredIncoming); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("deps-cache/.incoming/expired-incoming-sess should be removed once unwedged: %v", err)
		}
		if err := exec.Command("git", "-C", bareRepo, "show-ref", "--verify", "--quiet", "refs/ambi-test/old-busy-wt").Run(); err == nil {
			st.Fatalf("refs/ambi-test/old-busy-wt should be removed once unwedged")
		}

		// Case B: An active live session holds run.lock with no stale units;
		// Step 1 must preserve live-sess and Steps 2-5 must immediately skip with run.lock busy.
		expiredBusyRun2 := filepath.Join(sweepRoot, "runs", "expired-busy-2")
		if err := os.MkdirAll(expiredBusyRun2, 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.Chtimes(expiredBusyRun2, oldTime15d, oldTime15d); err != nil {
			st.Fatal(err)
		}
		createSnapshotRef("refs/ambi-test/old-busy-wt-2", oldTime15d, &oldRefTime)
		_ = os.Remove(dockerLog)
		_ = os.Remove(systemctlLog)
		lockCmd := exec.Command("bash", "-c", `exec 9>"$1"; flock -n 9 || exit 1; printf 'LOCKED\n'; read -r || true`, "_", filepath.Join(sweepRoot, "run.lock"))
		lockCmd.Env = []string{"PATH=" + mockBin + string(os.PathListSeparator) + os.Getenv("PATH")}
		lockIn, err := lockCmd.StdinPipe()
		if err != nil {
			st.Fatal(err)
		}
		lockOut, err := lockCmd.StdoutPipe()
		if err != nil {
			st.Fatal(err)
		}
		if err := lockCmd.Start(); err != nil {
			st.Fatal(err)
		}
		if _, err := io.ReadFull(lockOut, buf); err != nil || string(buf) != "LOCKED\n" {
			_ = lockCmd.Process.Kill()
			st.Fatalf("failed acquiring test run.lock: %v %q", err, string(buf))
		}
		rc, out = run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, sweepEnv)
		_ = lockIn.Close()
		if err := lockCmd.Wait(); err != nil {
			st.Fatalf("run.lock holder exited unexpectedly: %v", err)
		}
		if rc != 0 || !strings.Contains(out, "run.lock busy") {
			st.Fatalf("sweep under held run.lock rc=%d\n%s", rc, out)
		}
		if slog, _ := os.ReadFile(systemctlLog); strings.Contains(string(slog), "stop ") {
			st.Fatalf("sweep stopped fresh units while run.lock was held:\n%s", slog)
		}
		if _, err := os.Stat(liveLockAlive); err != nil {
			st.Fatalf("live-sess.alive removed while run.lock was held: %v", err)
		}
		if _, err := os.Stat(expiredBusyRun2); err != nil {
			st.Fatalf("runs/expired-busy-2 removed while run.lock was held: %v", err)
		}
		if err := exec.Command("git", "-C", bareRepo, "show-ref", "--verify", "--quiet", "refs/ambi-test/old-busy-wt-2").Run(); err != nil {
			st.Fatalf("refs/ambi-test/old-busy-wt-2 removed while run.lock was held: %v", err)
		}
		if dlog, _ := os.ReadFile(dockerLog); rmCmdRe.Match(dlog) || strings.Contains(string(dlog), "rmi ") || strings.Contains(string(dlog), "--label ambi.test.sweep=1") {
			st.Fatalf("sweep mutated docker state while run.lock was held:\n%s", dlog)
		}

		// --no-log-file --root <nonexistent> must still acquire sweep.lock BEFORE run.lock.
		freshSweepRoot := filepath.Join(st.TempDir(), "fresh-sweep")
		flockOrderLog := filepath.Join(mockRoot, "flock-order.log")
		_ = os.Remove(flockOrderLog)
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", freshSweepRoot, "--no-log-file"}, append([]string{
			"MOCK_FLOCK_ROOT=" + freshSweepRoot,
			"MOCK_FLOCK_LOG=" + flockOrderLog,
		}, sweepEnv...)); rc != 0 {
			st.Fatalf("--no-log-file nonexistent root rc=%d\n%s", rc, out)
		}
		if flockOrder, err := os.ReadFile(flockOrderLog); err != nil || !strings.HasPrefix(string(flockOrder), "sweep.lock\nrun.lock\n") {
			st.Fatalf("expected sweep.lock before run.lock for fresh --no-log-file root, got err=%v %q", err, flockOrder)
		}

		// Unavailable outer sweep.lock (symlink or read-only or held) must prevent ALL cleanups.
		symLockRoot := st.TempDir()
		for _, sub := range []string{"sessions", "runs/expired-outer"} {
			if err := os.MkdirAll(filepath.Join(symLockRoot, sub), 0o755); err != nil {
				st.Fatal(err)
			}
		}
		outerStaleAlive := filepath.Join(symLockRoot, "sessions", "stale-sess.alive")
		if err := os.WriteFile(outerStaleAlive, []byte("ok\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		_ = os.Chtimes(outerStaleAlive, oldTime15m, oldTime15m)
		_ = os.Chtimes(filepath.Join(symLockRoot, "runs", "expired-outer"), oldTime15d, oldTime15d)
		if err := os.Symlink(filepath.Join(st.TempDir(), "target"), filepath.Join(symLockRoot, "sweep.lock")); err != nil {
			st.Fatal(err)
		}
		_ = os.Remove(dockerLog)
		_ = os.Remove(systemctlLog)
		_ = os.Remove(stoppedUnitsFile)
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", symLockRoot, "--no-log-file"}, sweepEnv); rc != 1 || !strings.Contains(out, "refusing symlink") || !strings.Contains(out, "sweep.lock") {
			st.Fatalf("symlink sweep.lock rc=%d\n%s", rc, out)
		}
		if _, err := os.Stat(filepath.Join(symLockRoot, "runs", "expired-outer")); err != nil {
			st.Fatalf("expired run deleted despite symlink sweep.lock: %v", err)
		}
		if _, err := os.Stat(outerStaleAlive); err != nil {
			st.Fatalf("stale alive removed despite symlink sweep.lock: %v", err)
		}
		if slog, _ := os.ReadFile(systemctlLog); strings.Contains(string(slog), "stop ") {
			st.Fatalf("unit stopped despite symlink sweep.lock:\n%s", slog)
		}
		if dlog, _ := os.ReadFile(dockerLog); rmCmdRe.Match(dlog) || strings.Contains(string(dlog), "rmi ") || strings.Contains(string(dlog), "--label ambi.test.sweep=1") {
			st.Fatalf("docker mutated despite symlink sweep.lock:\n%s", dlog)
		}

		roLockRoot := st.TempDir()
		for _, sub := range []string{"sessions", "runs/expired-ro"} {
			if err := os.MkdirAll(filepath.Join(roLockRoot, sub), 0o755); err != nil {
				st.Fatal(err)
			}
		}
		_ = os.Chtimes(filepath.Join(roLockRoot, "runs", "expired-ro"), oldTime15d, oldTime15d)
		roSweepLock := filepath.Join(roLockRoot, "sweep.lock")
		if err := os.Mkdir(roSweepLock, 0o755); err != nil {
			st.Fatal(err)
		}
		_ = os.Remove(dockerLog)
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", roLockRoot, "--no-log-file"}, sweepEnv); rc != 0 || !strings.Contains(out, "cannot open") {
			st.Fatalf("unwritable sweep.lock rc=%d\n%s", rc, out)
		}
		if _, err := os.Stat(filepath.Join(roLockRoot, "runs", "expired-ro")); err != nil {
			st.Fatalf("expired run deleted despite unwritable sweep.lock: %v", err)
		}

		// Active outer sweep.lock held by another sweep must also skip all cleanups (including Step 1).
		_ = os.Remove(dockerLog)
		_ = os.Remove(systemctlLog)
		staleHeldAlive := filepath.Join(sweepRoot, "sessions", "stale-sweep-held.alive")
		if err := os.WriteFile(staleHeldAlive, []byte("ok\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.Chtimes(staleHeldAlive, oldTime15m, oldTime15m); err != nil {
			st.Fatal(err)
		}
		sweepLockCmd := exec.Command("bash", "-c", `exec 8>"$1"; flock -n 8 || exit 1; printf 'LOCKED\n'; read -r || true`, "_", filepath.Join(sweepRoot, "sweep.lock"))
		sweepLockCmd.Env = []string{"PATH=" + mockBin + string(os.PathListSeparator) + os.Getenv("PATH")}
		sweepLockIn, err := sweepLockCmd.StdinPipe()
		if err != nil {
			st.Fatal(err)
		}
		sweepLockOut, err := sweepLockCmd.StdoutPipe()
		if err != nil {
			st.Fatal(err)
		}
		if err := sweepLockCmd.Start(); err != nil {
			st.Fatal(err)
		}
		if _, err := io.ReadFull(sweepLockOut, buf); err != nil || string(buf) != "LOCKED\n" {
			_ = sweepLockCmd.Process.Kill()
			st.Fatalf("failed acquiring test sweep.lock: %v %q", err, string(buf))
		}
		rc, out = run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, sweepEnv)
		_ = sweepLockIn.Close()
		if err := sweepLockCmd.Wait(); err != nil {
			st.Fatalf("sweep.lock holder exited unexpectedly: %v", err)
		}
		if rc != 0 || !strings.Contains(out, "another sweep holds") {
			st.Fatalf("held sweep.lock rc=%d\n%s", rc, out)
		}
		if slog, _ := os.ReadFile(systemctlLog); strings.Contains(string(slog), "stop ") {
			st.Fatalf("sweep stopped units while sweep.lock was held:\n%s", slog)
		}
		if _, err := os.Stat(staleHeldAlive); err != nil {
			st.Fatalf("stale-sweep-held.alive removed while sweep.lock was held: %v", err)
		}
		if _, err := os.Stat(expiredBusyRun2); err != nil {
			st.Fatalf("runs/expired-busy-2 removed while sweep.lock was held: %v", err)
		}
		if err := exec.Command("git", "-C", bareRepo, "show-ref", "--verify", "--quiet", "refs/ambi-test/old-busy-wt-2").Run(); err != nil {
			st.Fatalf("refs/ambi-test/old-busy-wt-2 removed while sweep.lock was held: %v", err)
		}

		if _, err := os.Stat("/bin/bash"); err == nil {
			if rc, out := runWithBash("/bin/bash", "scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, sweepEnv); rc != 0 {
				st.Fatalf("/bin/bash 3.2 remote-host-sweep.sh rc=%d, want 0\n%s", rc, out)
			}
		}

		// Case C: AMBI_SWEEP_RETENTION_DAYS=0 still enforces a >= 3600s protection window on deps-cache/.incoming.
		freshInc := filepath.Join(sweepRoot, "deps-cache", ".incoming", "fresh-incoming-sess")
		staleInc := filepath.Join(sweepRoot, "deps-cache", ".incoming", "stale-incoming-sess")
		for _, p := range []string{freshInc, staleInc} {
			if err := os.MkdirAll(p, 0o755); err != nil {
				st.Fatal(err)
			}
		}
		nowInc := time.Now()
		freshIncTime := nowInc.Add(-1800 * time.Second)
		staleIncTime := nowInc.Add(-4000 * time.Second)
		if err := os.Chtimes(freshInc, freshIncTime, freshIncTime); err != nil {
			st.Fatal(err)
		}
		if err := os.Chtimes(staleInc, staleIncTime, staleIncTime); err != nil {
			st.Fatal(err)
		}
		if rc, out := run("scripts/linux/remote-host-sweep.sh", []string{"--root", sweepRoot, "--no-log-file"}, append([]string{
			"AMBI_SWEEP_RETENTION_DAYS=0",
		}, sweepEnv...)); rc != 0 {
			st.Fatalf("retention=0 sweep rc=%d\n%s", rc, out)
		}
		if _, err := os.Stat(freshInc); err != nil {
			st.Fatalf("1800s-old .incoming dir deleted under retention=0 (< 3600s protection): %v", err)
		}
		if _, err := os.Stat(staleInc); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("4000s-old .incoming dir should be removed under retention=0 (> 3600s): %v", err)
		}

	})

	t.Run("remote_host_setup", func(st *testing.T) {
		st.Parallel()
		h := newSubHarness(st)
		mockRoot := h.mockRoot
		run, writeMeminfo := h.run, h.writeMem
		// Test remote-host-setup.sh CLI validation, private-key rejection, isolated root swap safety, and stdin-consuming --host mock SSH.
		if rc, _ := run("scripts/linux/remote-host-setup.sh", []string{"--help"}, nil); rc != 0 {
			st.Fatalf("remote-host-setup.sh --help rc=%d, want 0", rc)
		}
		for _, badArgs := range [][]string{
			{"--arch", "386"},
			{"--root", "relative/path"},
			{"--root", "/"},
			{"--root", "/var"},
			{"--root", "/tmp/../bad"},
			{"--root", "/tmp/ambi root"},
			{"--root", "/tmp/a'b"},
			{"--root", `/tmp/a"b`},
			{"--root", `/tmp/a\b`},
			{"--root", "/tmp/a%b"},
			{"--swap-file", "/swap file"},
			{"--swap-mib", "0800"},
		} {
			if rc, _ := run("scripts/linux/remote-host-setup.sh", badArgs, nil); rc != 1 {
				st.Fatalf("remote-host-setup.sh %v rc=%d, want 1", badArgs, rc)
			}
		}

		// Isolated fake-root harness: tests zero-command path validation rejection, swap activation failure safety, and loginctl error propagation.
		rootMockBin := filepath.Join(mockRoot, "root-bin")
		rootOpsLog := filepath.Join(mockRoot, "root-ops.log")
		h.writeDir(rootMockBin, "id", `case "${1:-}" in
	  -u) echo 0 ;;
	  -nG) echo "docker" ;;
	  *) echo "uid=999(ambi-ci)" ;;
	esac
	`)
		h.writeDir(rootMockBin, "getent", `printf 'ambi-ci:x:999:988::%s:/bin/bash\n' "$MOCK_CI_HOME"
	`)
		h.writeDir(rootMockBin, "dpkg", "printf 'dpkg %s\\n' \"$*\" >>\"$MOCK_ROOT_OPS_LOG\"; exit 0\n")
		h.writeDir(rootMockBin, "apt-get", "printf 'apt-get %s\\n' \"$*\" >>\"$MOCK_ROOT_OPS_LOG\"; exit 0\n")
		h.writeDir(rootMockBin, "useradd", "printf 'useradd %s\\n' \"$*\" >>\"$MOCK_ROOT_OPS_LOG\"; exit 0\n")
		h.writeDir(rootMockBin, "usermod", "printf 'usermod %s\\n' \"$*\" >>\"$MOCK_ROOT_OPS_LOG\"; exit 0\n")
		h.writeDir(rootMockBin, "chown", "printf 'chown %s\\n' \"$*\" >>\"$MOCK_ROOT_OPS_LOG\"; exit 0\n")
		h.writeDir(rootMockBin, "chmod", "exit 0\n")
		h.writeDir(rootMockBin, "install", `printf 'install %s\\n' "$*" >>"$MOCK_ROOT_OPS_LOG"
	src="" dst=""
	for a in "$@"; do src=$dst; dst=$a; done
	# Handle "-m 0755 -o user -g group src dst": copy src to dst cleanly without chown.
	mkdir -p "$(dirname "$dst")"
	cp "$src" "$dst"
	`)
		h.writeDir(rootMockBin, "runuser", `printf 'runuser %s\\n' "$*" >>"$MOCK_ROOT_OPS_LOG"
	while [[ $# -gt 0 ]]; do
	  if [[ $1 == -- ]]; then shift; break; fi
	  shift
	done
	exec "$@"
	`)
		h.writeDir(rootMockBin, "systemctl", `printf 'systemctl %s\\n' "$*" >>"$MOCK_ROOT_OPS_LOG"; exit 0
	`)
		h.writeDir(rootMockBin, "loginctl", `printf 'loginctl %s\\n' "$*" >>"$MOCK_ROOT_OPS_LOG"
	if [[ ${1:-} == show-user ]]; then
	  printf '%s\n' "${MOCK_LOGINCTL_LINGER:-yes}"
	  exit 0
	fi
	if [[ ${1:-} == enable-linger && ${MOCK_LOGINCTL_FAIL:-0} == 1 ]]; then
	  echo "loginctl enable-linger failed" >&2
	  exit 1
	fi
	exit 0
	`)
		h.writeDir(rootMockBin, "stat", `if [[ ${1:-} == -c && ${2:-} == %s ]]; then
	  wc -c <"$3" | tr -d '[:space:]'
	  printf '\n'
	  exit 0
	fi
	exec /usr/bin/stat "$@"
	`)
		h.writeDir(rootMockBin, "df", `printf 'Filesystem 1048576-blocks Used Available Capacity Mounted on\n'
	printf '/dev/vda1 50000 10000 %s 25%% /\n' "${MOCK_DF_AVAIL_MIB:-30000}"
	`)
		h.writeDir(rootMockBin, "fallocate", `printf 'fallocate %s\\n' "$*" >>"$MOCK_ROOT_OPS_LOG"
	for a in "$@"; do last=$a; done
	printf 'newswap' >"$last"
	`)
		h.writeDir(rootMockBin, "mkswap", `printf 'mkswap %s\\n' "$*" >>"$MOCK_ROOT_OPS_LOG"; exit 0
	`)
		h.writeDir(rootMockBin, "swapon", `printf 'swapon %s\\n' "$*" >>"$MOCK_ROOT_OPS_LOG"
	if [[ ${1:-} == --show=* ]]; then
	  printf '%b' "${MOCK_SWAPON_LINES:-}"
	  exit 0
	fi
	if [[ ${MOCK_SWAPON_NEW_FAIL:-0} == 1 && ${1:-} == *.new.* ]]; then
	  echo "swapon rejected staged swapfile $1" >&2
	  exit 1
	fi
	exit 0
	`)
		h.writeDir(rootMockBin, "swapoff", `printf 'swapoff %s\\n' "$*" >>"$MOCK_ROOT_OPS_LOG"; exit 0
	`)
		h.writeDir(rootMockBin, "getconf", `if [[ ${1:-} == PAGESIZE ]]; then echo 4096; exit 0; fi
	exec /usr/bin/getconf "$@"
	`)

		rootTestDir := st.TempDir()
		rootEtcDir := filepath.Join(rootTestDir, "etc")
		rootCiHome := filepath.Join(rootTestDir, "home")
		rootLocalVar := filepath.Join(rootTestDir, "ambi-ci")
		rootSwapDir := filepath.Join(rootTestDir, "swapdir")
		if err := os.MkdirAll(rootEtcDir, 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.MkdirAll(rootCiHome, 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.MkdirAll(rootSwapDir, 0o755); err != nil {
			st.Fatal(err)
		}
		oldSwapFile := filepath.Join(rootSwapDir, "swapfile")
		if err := os.WriteFile(oldSwapFile, []byte("oldswap"), 0o600); err != nil {
			st.Fatal(err)
		}
		initFstab := oldSwapFile + " none swap sw 0 0\n"
		fstabPath := filepath.Join(rootEtcDir, "fstab")
		if err := os.WriteFile(fstabPath, []byte(initFstab), 0o644); err != nil {
			st.Fatal(err)
		}
		fakeRootEnv := []string{
			"PATH=" + rootMockBin + string(os.PathListSeparator) + unameBin + string(os.PathListSeparator) + h.mockBin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"MOCK_UNAME_S=Linux",
			"MOCK_UNAME_M=x86_64",
			"MOCK_ROOT_OPS_LOG=" + rootOpsLog,
			"MOCK_CI_HOME=" + rootCiHome,
			"AMBI_REMOTE_ETC_DIR=" + rootEtcDir,
		}

		// Fake root with relative --root must fail validation BEFORE invoking any provisioning command.
		_ = os.Remove(rootOpsLog)
		if rc, out := run("scripts/linux/remote-host-setup.sh", []string{"--root", "relative/path", "--no-copy-root-keys"}, fakeRootEnv); rc != 1 || !strings.Contains(out, "must be a clean absolute path") {
			st.Fatalf("fake-root relative --root rc=%d, want 1 with path diagnostic\n%s", rc, out)
		}
		if opsData, err := os.ReadFile(rootOpsLog); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("fake-root invalid --root executed provisioning commands:\n%s", opsData)
		}

		// Existing 2 GiB swap when new swapfile activation fails: old swap must never be swapped off or deleted, fstab untouched.
		_ = os.Remove(rootOpsLog)
		failSwapEnv := append(slices.Clone(fakeRootEnv),
			"MOCK_SWAPON_LINES="+oldSwapFile+" 2147483648\n",
			"MOCK_SWAPON_NEW_FAIL=1",
			"MOCK_DF_AVAIL_MIB=30000",
		)
		if rc, out := run("scripts/linux/remote-host-setup.sh", []string{"--root", rootLocalVar, "--swap-file", oldSwapFile, "--swap-mib", "8192", "--no-copy-root-keys", "--skip-deps", "--skip-prepare"}, failSwapEnv); rc == 0 || !strings.Contains(out, "failed activating new swapfile") {
			st.Fatalf("failed new swapon rc=%d, want !=0\n%s", rc, out)
		}
		if opsData, _ := os.ReadFile(rootOpsLog); strings.Contains(string(opsData), "swapoff") {
			st.Fatalf("old swap was deactivated despite new swapon failure:\n%s", opsData)
		}
		if oldData, err := os.ReadFile(oldSwapFile); err != nil || string(oldData) != "oldswap" {
			st.Fatalf("old swapfile was modified or deleted on failed new swapon: err=%v data=%q", err, oldData)
		}
		if fstabData, err := os.ReadFile(fstabPath); err != nil || string(fstabData) != initFstab {
			st.Fatalf("fstab changed despite new swapon failure: err=%v data=%q", err, fstabData)
		}
		if entries, _ := os.ReadDir(rootSwapDir); len(entries) != 1 || entries[0].Name() != "swapfile" {
			st.Fatalf("unexpected files left in swap dir after failure: %v", entries)
		}

		// loginctl enable-linger failures must propagate rather than being swallowed.
		_ = os.Remove(rootOpsLog)
		failLingerEnv := append(slices.Clone(fakeRootEnv),
			"MOCK_SWAPON_LINES="+oldSwapFile+" 8589934592\n",
			"MOCK_LOGINCTL_LINGER=no",
			"MOCK_LOGINCTL_FAIL=1",
		)
		if rc, out := run("scripts/linux/remote-host-setup.sh", []string{"--root", rootLocalVar, "--swap-file", oldSwapFile, "--swap-mib", "8192", "--no-copy-root-keys", "--skip-deps", "--skip-prepare"}, failLingerEnv); rc == 0 {
			st.Fatalf("loginctl enable-linger failure was swallowed (rc=0)\n%s", out)
		}

		// Successful swap expansion activates staged swap BEFORE updating fstab and retiring old swap.
		_ = os.Remove(rootOpsLog)
		okSwapEnv := append(slices.Clone(fakeRootEnv),
			"MOCK_SWAPON_LINES="+oldSwapFile+" 2147483648\n",
			"MOCK_SWAPON_NEW_FAIL=0",
			"MOCK_DF_AVAIL_MIB=30000",
		)
		if rc, out := run("scripts/linux/remote-host-setup.sh", []string{"--root", rootLocalVar, "--swap-file", oldSwapFile, "--swap-mib", "8192", "--no-copy-root-keys", "--skip-deps", "--skip-prepare"}, okSwapEnv); rc != 0 {
			st.Fatalf("successful local swap expansion rc=%d\n%s", rc, out)
		}
		opsStr := func() string {
			b, _ := os.ReadFile(rootOpsLog)
			return string(b)
		}()
		newOnIdx := strings.Index(opsStr, "swapon "+oldSwapFile+".new.")
		offIdx := strings.Index(opsStr, "swapoff "+oldSwapFile)
		if newOnIdx < 0 || offIdx < 0 || newOnIdx > offIdx {
			st.Fatalf("expected swapon <new> before swapoff <old>:\n%s", opsStr)
		}
		if _, err := os.Stat(oldSwapFile); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("old swapfile should be retired after switching to new swap: %v", err)
		}
		if fstabData, err := os.ReadFile(fstabPath); err != nil || !strings.Contains(string(fstabData), oldSwapFile+".new.") || strings.Contains(string(fstabData), oldSwapFile+" ") {
			st.Fatalf("fstab not updated to new staged swapfile:\n%s", fstabData)
		}

		// Dual-active rerun with old 2G listed FIRST and staged 8G listed SECOND must keep the 8G file and retire the 2G file.
		dualSwapDir := st.TempDir()
		dualOld2G := filepath.Join(dualSwapDir, "swapfile")
		dualNew8G := filepath.Join(dualSwapDir, "swapfile.new.prev8g")
		for _, p := range []string{dualOld2G, dualNew8G} {
			if err := os.WriteFile(p, []byte("swap"), 0o600); err != nil {
				st.Fatal(err)
			}
		}
		if err := os.WriteFile(fstabPath, []byte(dualOld2G+" none swap sw 0 0\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		_ = os.Remove(rootOpsLog)
		dualEnv := append(slices.Clone(fakeRootEnv),
			"MOCK_SWAPON_LINES="+dualOld2G+" 2147483648\n"+dualNew8G+" 8589934592\n",
		)
		if rc, out := run("scripts/linux/remote-host-setup.sh", []string{"--root", rootLocalVar, "--swap-file", dualOld2G, "--swap-mib", "8192", "--no-copy-root-keys", "--skip-deps", "--skip-prepare"}, dualEnv); rc != 0 {
			st.Fatalf("dual-active swap rerun rc=%d\n%s", rc, out)
		}
		if opsData, _ := os.ReadFile(rootOpsLog); !strings.Contains(string(opsData), "swapoff "+dualOld2G) || strings.Contains(string(opsData), "swapoff "+dualNew8G) {
			st.Fatalf("dual-active rerun retired wrong swap:\n%s", opsData)
		}
		if _, err := os.Stat(dualOld2G); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("old 2G swapfile should be removed: %v", err)
		}
		if _, err := os.Stat(dualNew8G); err != nil {
			st.Fatalf("new 8G swapfile should be preserved: %v", err)
		}
		if fstabData, err := os.ReadFile(fstabPath); err != nil || !strings.Contains(string(fstabData), dualNew8G) || strings.Contains(string(fstabData), dualOld2G+" ") {
			st.Fatalf("fstab should switch to 8G swapfile:\n%s", fstabData)
		}
		if timerData, err := os.ReadFile(filepath.Join(rootEtcDir, "systemd", "system", "ambi-ci-sweep.timer")); err != nil || !strings.Contains(string(timerData), "OnUnitActiveSec=5min") || !strings.Contains(string(timerData), "AccuracySec=30s") {
			st.Fatalf("ambi-ci-sweep.timer missing 5min/30s cadence: err=%v\n%s", err, timerData)
		}

		// Literal glob metacharacters (e.g. swap[1]) must never glob-expand and delete sibling swap1 files.
		globSwapDir := st.TempDir()
		globOld := filepath.Join(globSwapDir, "swap[1]")
		globOldStaged := filepath.Join(globSwapDir, "swap[1].new.old")
		globKeep8G := filepath.Join(globSwapDir, "swap[1].new.keep8g")
		sibling1 := filepath.Join(globSwapDir, "swap1")
		sibling1Staged := filepath.Join(globSwapDir, "swap1.new.old")
		for _, p := range []string{globOld, globOldStaged, globKeep8G, sibling1, sibling1Staged} {
			if err := os.WriteFile(p, []byte("swap"), 0o600); err != nil {
				st.Fatal(err)
			}
		}
		if err := os.WriteFile(fstabPath, []byte(globOld+" none swap sw 0 0\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		_ = os.Remove(rootOpsLog)
		globEnv := append(slices.Clone(fakeRootEnv),
			"MOCK_SWAPON_LINES="+globOld+" 2147483648\n"+globOldStaged+" 1073741824\n"+globKeep8G+" 8589934592\n",
		)
		if rc, out := run("scripts/linux/remote-host-setup.sh", []string{"--root", rootLocalVar, "--swap-file", globOld, "--swap-mib", "8192", "--no-copy-root-keys", "--skip-deps", "--skip-prepare"}, globEnv); rc != 0 {
			st.Fatalf("literal bracket swapfile rc=%d\n%s", rc, out)
		}
		if opsData, _ := os.ReadFile(rootOpsLog); strings.Contains(string(opsData), "swapoff "+sibling1) {
			st.Fatalf("literal glob swapfile touched sibling swap1:\n%s", opsData)
		}
		for _, mustKeep := range []string{globKeep8G, sibling1, sibling1Staged} {
			if _, err := os.Stat(mustKeep); err != nil {
				st.Fatalf("file %s should be preserved untouched: %v", mustKeep, err)
			}
		}
		for _, mustDrop := range []string{globOld, globOldStaged} {
			if _, err := os.Stat(mustDrop); !errors.Is(err, os.ErrNotExist) {
				st.Fatalf("retired managed swap %s should be removed: %v", mustDrop, err)
			}
		}
		if fstabData, err := os.ReadFile(fstabPath); err != nil || !strings.Contains(string(fstabData), globKeep8G) || strings.Contains(string(fstabData), globOld+" ") {
			st.Fatalf("fstab should reference literal globKeep8G:\n%s", fstabData)
		}

		// Control-host --host mock SSH harness: must consume real stdin on bash -s heredocs (never </dev/null), run deps upload + prepare, and be idempotent.
		sshLog := filepath.Join(mockRoot, "ssh.log")
		sshStdinLog := filepath.Join(mockRoot, "ssh-stdin.log")
		remoteStage := filepath.Join(mockRoot, "remote-stage")
		remoteHostRoot := filepath.Join(st.TempDir(), "ambi-ci")
		sshMockBin := filepath.Join(mockRoot, "ssh-bin")
		h.writeDir(sshMockBin, "stat", `if [[ ${1:-} == -c && ${2:-} == %s ]]; then
	  wc -c <"$3" | tr -d '[:space:]'
	  printf '\n'
	  exit 0
	fi
	exec /usr/bin/stat "$@"
	`)
		h.writeDir(sshMockBin, "sha256sum", `if command -v /usr/bin/sha256sum >/dev/null 2>&1; then
	  exec /usr/bin/sha256sum "$@"
	fi
	exec shasum -a 256 "$@"
	`)
		h.writeDir(sshMockBin, "chown", "exit 0\n")
		h.writeDir(sshMockBin, "runuser", `while [[ $# -gt 0 ]]; do
	  if [[ $1 == -- ]]; then shift; break; fi
	  shift
	done
	exec "$@"
	`)
		h.writeDir(sshMockBin, "env", `args=()
	for a in "$@"; do
	  if [[ $a == PATH=* && -n ${MOCK_PREPEND_PATH:-} ]]; then
	    args+=("PATH=${MOCK_PREPEND_PATH}:${a#PATH=}")
	  else
	    args+=("$a")
	  fi
	done
	exec /usr/bin/env "${args[@]}"
	`)
		h.writeDir(sshMockBin, "ssh", `set -euo pipefail
	printf '%s\n' "$*" >>"$MOCK_SSH_LOG"
	for a in "$@"; do
	  case "$a" in
	    -G) exit 0 ;;
	    exit) exit 0 ;;
	  esac
	done
	for cmd in "$@"; do :; done
	case "$cmd" in
	  true)
	    exit 0
	    ;;
	  "id && docker info"*)
	    printf 'uid=999(ambi-ci)\ndocker_mem=%s\n' "${MOCK_DOCKER_MEMORY:-4105560064}"
	    exit 0
	    ;;
	  *mktemp*)
	    mkdir -p "$MOCK_REMOTE_STAGE"
	    printf '%s\n' "$MOCK_REMOTE_STAGE"
	    ;;
	  *"tar --no-xattrs"*"-xf -"*)
	    tar -xf - -C "$MOCK_REMOTE_STAGE"
	    ;;
	  *"cat >"*)
	    cat >"$MOCK_REMOTE_STAGE/pubkeys"
	    ;;
	  *remote-host-setup.sh*)
	    exit 0
	    ;;
	  *"bash -s"*)
	    body=$(cat)
	    if [[ -z $body ]]; then
	      echo "MOCK_SSH_EMPTY_STDIN: $cmd" >&2
	      exit 91
	    fi
	    printf '=== CMD: %s ===\n%s\n' "$cmd" "$body" >>"$MOCK_SSH_STDIN_LOG"
	    eval "$cmd" <<<"$body"
	    ;;
	  *recv_chunk.sh*)
	    eval "$cmd"
	    ;;
	  *)
	    cat >/dev/null || true
	    exit 0
	    ;;
	esac
	`)

		// Reject private key passed to --ssh-pubkey BEFORE invoking ssh.
		privKeyFile := filepath.Join(st.TempDir(), "id_ed25519")
		if err := os.WriteFile(privKeyFile, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"), 0o600); err != nil {
			st.Fatal(err)
		}
		_ = os.Remove(sshLog)
		sshPath := sshMockBin + string(os.PathListSeparator) + unameBin + string(os.PathListSeparator) + h.mockBin + string(os.PathListSeparator) + os.Getenv("PATH")
		sshEnv := []string{
			"PATH=" + sshPath,
			"MOCK_PREPEND_PATH=" + sshMockBin + string(os.PathListSeparator) + unameBin + string(os.PathListSeparator) + h.mockBin + string(os.PathListSeparator) + filepath.Dir(goExe),
			"MOCK_SSH_LOG=" + sshLog,
			"MOCK_SSH_STDIN_LOG=" + sshStdinLog,
			"MOCK_REMOTE_STAGE=" + remoteStage,
			"MOCK_UNAME_S=Linux",
			"MOCK_UNAME_M=x86_64",
			"MOCK_ALLOW_BUILD=1",
			"MOCK_DOCKER_MEMORY=4105560064",
			"AMBI_PROC_MEMINFO=" + writeMeminfo(3915, 8192),
		}
		if rc, out := run("scripts/linux/remote-host-setup.sh", []string{"--host", "mock-vps-root", "--ssh-pubkey", privKeyFile, "--skip-deps", "--skip-prepare"}, sshEnv); rc != 1 || !strings.Contains(out, "refusing private key") {
			st.Fatalf("private key in --ssh-pubkey rc=%d, want 1\n%s", rc, out)
		}
		if _, err := os.Stat(sshLog); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("ssh was called despite private key in --ssh-pubkey")
		}

		pubKeyFile := filepath.Join(st.TempDir(), "id_ed25519.pub")
		if err := os.WriteFile(pubKeyFile, []byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockKeyDataForUnitTestsOnly test@local\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		_ = os.Remove(sshLog)
		_ = os.Remove(sshStdinLog)
		setupHostArgs := []string{"--host", "mock-vps-root", "--ci-host", "mock-vps", "--ssh-pubkey", pubKeyFile, "--root", remoteHostRoot}
		if rc, out := run("scripts/linux/remote-host-setup.sh", setupHostArgs, sshEnv); rc != 0 {
			st.Fatalf("remote-host-setup.sh --host default rc=%d, want 0\n%s", rc, out)
		} else if !strings.Contains(out, "uploaded wgpu/linux-amd64/libwgpu_native.so") ||
			!strings.Contains(out, "container-test: images ready") ||
			!strings.Contains(out, "remote provisioning of mock-vps-root completed") {
			st.Fatalf("default --host run missed deps upload or prepare:\n%s", out)
		}
		if sshData, err := os.ReadFile(sshLog); err != nil || !strings.Contains(string(sshData), "mock-vps-root") || !strings.Contains(string(sshData), "mock-vps") {
			st.Fatalf("mock ssh log unexpected: %v\n%s", err, sshData)
		}
		if stdinData, err := os.ReadFile(sshStdinLog); err != nil ||
			!strings.Contains(string(stdinData), "chown -R") ||
			!strings.Contains(string(stdinData), "container-test.sh --arch") {
			st.Fatalf("ssh stdin log did not capture non-empty deps-finish and prepare heredoc bodies: %v\n%s", err, stdinData)
		}
		if _, err := os.Stat(filepath.Join(remoteHostRoot, "deps-cache", "wgpu", "linux-amd64", "libwgpu_native.so")); err != nil {
			st.Fatalf("uploaded remote deps file missing: %v", err)
		}

		// Repeat idempotently: remote SHA-256 matches without re-uploading chunks, and prepare succeeds again.
		if rc, out := run("scripts/linux/remote-host-setup.sh", setupHostArgs, sshEnv); rc != 0 {
			st.Fatalf("remote-host-setup.sh --host second idempotent run rc=%d, want 0\n%s", rc, out)
		} else if !strings.Contains(out, "cached remotely: wgpu/linux-amd64/libwgpu_native.so") ||
			!strings.Contains(out, "container-test: images ready") ||
			!strings.Contains(out, "remote provisioning of mock-vps-root completed") {
			st.Fatalf("idempotent --host run unexpected output:\n%s", out)
		}

	})

	t.Run("vm_script_mocks", func(st *testing.T) {
		st.Parallel()
		h := newSubHarness(st)
		mockRoot := h.mockRoot
		writeMock, run := h.writeMock, h.run
		// vm-test.sh: no install in an unattended run.
		writeMock("qemu-system-aarch64", `set -euo pipefail
	if [[ ${MOCK_QEMU_EXIT:-0} != 0 ]]; then
	  exit "$MOCK_QEMU_EXIT"
	fi
	printf 'VM status: paused (shutdown)\n'
	while IFS= read -r cmd; do [[ $cmd == quit ]] && break; done
	exit 0
	`)
		writeMock("mformat", "exit 0\n")
		writeMock("qemu-img", "for a in \"$@\"; do last=$a; done; touch \"$last\"\n")
		// mcopy hands out a passing result log; mtype then stands in for another
		// run publishing its failing log to the shared last-result.log meanwhile.
		writeMock("mcopy", `for a in "$@"; do last=$a; done
	for a in "$@"; do
	  if [[ -n ${MOCK_RUN_CMD_OUT:-} && -d $a && -f $a/run.cmd ]]; then
	    cp "$a/run.cmd" "$MOCK_RUN_CMD_OUT"
	  fi
	  if [[ -n ${MOCK_JOB_DIR_OUT:-} && -d $a && -f $a/run.cmd ]]; then
	    rm -rf "$MOCK_JOB_DIR_OUT"
	    cp -R "$a" "$MOCK_JOB_DIR_OUT"
	  fi
	  if [[ $a == ::/ambi-job/result.log ]]; then
	    if [[ ${MOCK_VM_NO_RESULT_LOG:-0} == 1 ]]; then
	      exit 1
	    fi
	    if [[ -n ${MOCK_VM_RESULT:-} ]]; then
	      printf '%s' "$MOCK_VM_RESULT" >"$last"
	    else
	      printf '### pkg\nPASS\n' >"$last"
	    fi
	  fi
	  if [[ $a == ::/ambi-job/foreground.log ]]; then
	    if [[ -n ${MOCK_VM_FOREGROUND:-} ]]; then
	      printf '%s' "$MOCK_VM_FOREGROUND" >"$last"
	    else
	      exit 1
	    fi
	  fi
	done
	exit 0
	`)
		writeMock("mtype", `printf -- '--- SKIP: TestX (no GPU renderer)\nFAIL\n' >"$AMBI_VM_DIR/last-result.log"
	echo 0
	`)
		fwDir := filepath.Join(mockRoot, "share", "qemu")
		if err := os.MkdirAll(fwDir, 0o755); err != nil {
			st.Fatal(err)
		}
		for _, name := range []string{"edk2-aarch64-code.fd", "edk2-arm-vars.fd"} {
			if err := os.WriteFile(filepath.Join(fwDir, name), []byte("fw"), 0o644); err != nil {
				st.Fatal(err)
			}
		}
		vmDir := st.TempDir()
		vmEnv := append([]string{"AMBI_VM_ACCEL=hvf", "AMBI_VM_DIR=" + vmDir}, unattended...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmEnv); rc != 2 || !strings.Contains(out, "run scripts/windows/vm-test.sh once by hand") {
			st.Fatalf("unattended missing base image rc=%d, want 2\n%s", rc, out)
		}
		// The verdict comes from the run's own copy of the result, not from the
		// last-result.log another run may overwrite.
		for _, name := range []string{"windows.qcow2", "windows-vars.fd"} {
			if err := os.WriteFile(filepath.Join(vmDir, name), []byte("image"), 0o644); err != nil {
				st.Fatal(err)
			}
		}
		runCmdOut := filepath.Join(st.TempDir(), "run.cmd")
		vmPassEnv := append([]string{
			"MOCK_RUN_CMD_OUT=" + runCmdOut,
			"MOCK_VM_FOREGROUND=12:00:00 TestWin\r\n",
		}, vmEnv...)
		rcPass, outPass := run("scripts/windows/vm-test.sh", []string{"."}, vmPassEnv)
		if rcPass != 0 || !strings.Contains(outPass, "passed (log: ") {
			st.Fatalf("vm-test rc=%d, want 0 with per-run log path\n%s", rcPass, outPass)
		}
		logPathRe := regexp.MustCompile(`passed \(log: ([^)\n]+)\)`)
		logMatch := logPathRe.FindStringSubmatch(outPass)
		if logMatch == nil {
			st.Fatalf("vm-test output missing per-run log path:\n%s", outPass)
		}
		runLogPath := logMatch[1]
		if filepath.Dir(runLogPath) != vmDir || !strings.HasPrefix(filepath.Base(runLogPath), "result-") || strings.HasSuffix(runLogPath, "last-result.log") {
			st.Fatalf("unexpected per-run log path %q (vmDir=%q)", runLogPath, vmDir)
		}
		runLogData, err := os.ReadFile(runLogPath)
		if err != nil || string(runLogData) != "### pkg\nPASS\n" {
			st.Fatalf("per-run log corrupted by concurrent last-result.log overwrite: err=%v data=%q", err, runLogData)
		}
		fgMatches, err := filepath.Glob(filepath.Join(vmDir, "foreground-*"))
		if err != nil || len(fgMatches) != 1 {
			st.Fatalf("expected 1 per-run foreground log, got %v (err=%v)", fgMatches, err)
		}
		fgData, err := os.ReadFile(fgMatches[0])
		if err != nil || string(fgData) != "12:00:00 TestWin\n" {
			st.Fatalf("per-run foreground log = %q, err=%v", fgData, err)
		}
		lastFgData, err := os.ReadFile(filepath.Join(vmDir, "last-foreground.log"))
		if err != nil || string(lastFgData) != "12:00:00 TestWin\n" {
			st.Fatalf("last-foreground.log = %q, err=%v", lastFgData, err)
		}
		runCmdData, err := os.ReadFile(runCmdOut)
		if err != nil || !strings.Contains(string(runCmdData), "set AMBI_REQUIRE_GPU=1\r\n") {
			st.Fatalf("run.cmd missing set AMBI_REQUIRE_GPU=1: err=%v\n%s", err, runCmdData)
		}
		if !strings.Contains(string(runCmdData), "AMBI_VM_ARCH=amd64\r\n") {
			st.Fatalf("run.cmd missing AMBI_VM_ARCH=amd64:\n%s", runCmdData)
		}
		if !strings.Contains(string(runCmdData), "missing accesskit.dll") {
			st.Fatalf("default amd64 run.cmd missing accesskit.dll check:\n%s", runCmdData)
		}
		if strings.Contains(string(runCmdData), "set AMBI_ACCESSKIT=1\r\n") || strings.Contains(string(runCmdData), "set AMBI_WIN32_UIA=1\r\n") {
			st.Fatalf("default amd64 run.cmd unexpectedly forced backend env:\n%s", runCmdData)
		}

		// Verify missing result.log with exit-code.txt fails explicitly.
		vmNoResultEnv := append([]string{"MOCK_VM_NO_RESULT_LOG=1"}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmNoResultEnv); rc != 1 || !strings.Contains(out, "the agent recorded no result.log; the guest screen is in "+vmDir+"/screen.png") {
			st.Fatalf("vm-test missing result.log rc=%d, want 1 with explicit message\n%s", rc, out)
		}

		// Verify incomplete VM run with a captured result.log reports the per-run log path.
		vmCrashEnv := append([]string{"MOCK_QEMU_EXIT=1"}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmCrashEnv); rc != 1 || !strings.Contains(out, "the VM did not finish the run (log: "+vmDir+"/result-") {
			st.Fatalf("vm-test non-zero VM status rc=%d, want 1 with per-run log\n%s", rc, out)
		}

		// Verify full-repo defaults, cleaned meta-packages, full-module forms, and Go
		// local/absolute wildcard patterns fail explicitly before building when e2e/ is
		// absent even alongside valid packages.
		realWtDir, err := filepath.EvalSymlinks(wtDir)
		if err != nil {
			st.Fatal(err)
		}
		for _, targetArgs := range [][]string{
			nil,
			{"./..."},
			{"..."},
			{"example.com/fixture/..."},
			{"example.com/fixture/e2e"},
			{"github.com/linuxsong/ambi/e2e"},
			{"./internal/nativedeps", "./e2e..."},
			{"./internal/nativedeps", "./e2..."},
			{".", "./e2e..."},
			{".", "./e2..."},
			{"./internal/nativedeps", "example.com/fixture/e2..."},
			{"./internal/nativedeps", "github.com/linuxsong/ambi/e2..."},
			{"./internal/nativedeps", "all/"},
			{"./internal/nativedeps", "all/."},
			{"./internal/nativedeps", "all//"},
			{"./internal/nativedeps", "all/../all"},
			{"./internal/nativedeps", "work"},
			{"./internal/nativedeps", "work/"},
			{"./internal/nativedeps", "work/."},
			{"./internal/nativedeps", "work//"},
			{"./internal/nativedeps", "work/../work"},
			{"./internal/nativedeps", `.\e2e...`},
			{"./internal/nativedeps", `.\e2...`},
			{"./internal/nativedeps", wtDir + "/e2e..."},
			{"./internal/nativedeps", realWtDir + "/e2e..."},
			{"./internal/nativedeps", "./../" + filepath.Base(wtDir) + "/e2e..."},
		} {
			if rc, out := run("scripts/windows/vm-test.sh", targetArgs, vmEnv); rc != 1 || !strings.Contains(out, "missing required e2e suite") {
				st.Fatalf("vm-test %v without e2e dir rc=%d, want 1\n%s", targetArgs, rc, out)
			}
		}

		// Verify non-e2e local/absolute patterns do not false-positive as e2e.
		if rc, out := run("scripts/windows/vm-test.sh", []string{".", "./.../e2e"}, vmPassEnv); rc != 0 || strings.Contains(out, "missing required e2e suite") {
			st.Fatalf("vm-test . ./.../e2e without e2e dir rc=%d, want 0 without e2e guard\n%s", rc, out)
		}
		for _, nonE2EArgs := range [][]string{
			{"./all"},
			{"./all/"},
			{"./work"},
			{"./work/"},
			{"work..."},
			{"work/..."},
			{"./.../e2e"},
			{"/e2e"},
			{"/nonexistent/other/e2e..."},
		} {
			if _, out := run("scripts/windows/vm-test.sh", nonE2EArgs, vmEnv); strings.Contains(out, "missing required e2e suite") {
				st.Fatalf("vm-test non-e2e pattern %v falsely triggered e2e guard:\n%s", nonE2EArgs, out)
			}
		}

		// Verify relative AMBI_VM_DIR and AMBI_WINDOWS_ISO resolve against caller cwd,
		// while absolute AMBI_WINDOWS_ISO is preserved verbatim.
		callerDir := st.TempDir()
		runFromCaller := func(extraEnv []string) (int, string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", filepath.Join(wtDir, "scripts", "windows", "vm-test.sh"), ".")
			cmd.WaitDelay = 5 * time.Second
			cmd.Dir = callerDir
			cmd.Env = append([]string{
				"PATH=" + h.mockBin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"HOME=" + st.TempDir(),
				"TMPDIR=" + st.TempDir(),
				"GOCACHE=" + testGoCache,
				"GOFLAGS=-mod=mod",
				"AMBI_VM_ACCEL=hvf",
				"AMBI_VM_TIMEOUT=60",
			}, extraEnv...)
			out, err := cmd.CombinedOutput()
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				return exitErr.ExitCode(), string(out)
			}
			if err != nil {
				st.Fatalf("run vm-test from callerDir: %v", err)
			}
			return 0, string(out)
		}
		realCallerDir, err := filepath.EvalSymlinks(callerDir)
		if err != nil {
			st.Fatalf("EvalSymlinks(%s): %v", callerDir, err)
		}
		relVMDir := filepath.Join("rel", "windows-vm")
		wantRelVMDir := filepath.Join(realCallerDir, relVMDir)
		relEnv := append([]string{"AMBI_VM_DIR=" + relVMDir}, unattended...)
		if rc, out := runFromCaller(relEnv); rc != 2 || !strings.Contains(out, "the Windows base image "+wantRelVMDir+"/windows.qcow2 is missing") {
			st.Fatalf("relative AMBI_VM_DIR rc=%d, want 2 at %s\n%s", rc, wantRelVMDir, out)
		}
		if _, err := os.Stat(wantRelVMDir); err != nil {
			st.Fatalf("relative AMBI_VM_DIR was not created under callerDir: %v", err)
		}
		if _, err := os.Stat(filepath.Join(wtDir, relVMDir)); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("relative AMBI_VM_DIR leaked into repo root: %v", err)
		}
		relISO := filepath.Join("isos", "missing.iso")
		wantRelISO := filepath.Join(realCallerDir, relISO)
		if rc, out := runFromCaller([]string{"AMBI_VM_DIR=" + relVMDir, "AMBI_WINDOWS_ISO=" + relISO}); rc != 1 || !strings.Contains(out, "AMBI_WINDOWS_ISO="+wantRelISO+" does not exist") {
			st.Fatalf("relative AMBI_WINDOWS_ISO rc=%d, want 1 at %s\n%s", rc, wantRelISO, out)
		}
		absISO := filepath.Join(st.TempDir(), "abs-missing.iso")
		if rc, out := runFromCaller([]string{"AMBI_VM_DIR=" + relVMDir, "AMBI_WINDOWS_ISO=" + absISO}); rc != 1 || !strings.Contains(out, "AMBI_WINDOWS_ISO="+absISO+" does not exist") {
			st.Fatalf("absolute AMBI_WINDOWS_ISO rc=%d, want 1 at %s\n%s", rc, absISO, out)
		}

		// Verify AMBI_VM_ARCH rejects unsupported architectures.
		vmBadArchEnv := append([]string{"AMBI_VM_ARCH=riscv64"}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmBadArchEnv); rc != 1 || !strings.Contains(out, "AMBI_VM_ARCH must be amd64 or arm64") {
			st.Fatalf("vm-test invalid arch rc=%d, want 1\n%s", rc, out)
		}

		// Verify AMBI_VM_ARCH=arm64 skips x64 DLL staging/checks, passes GOARCH=arm64
		// and -tags ambi_metrics to go list/test, and stages zero x64 DLLs.
		arm64GoLog := filepath.Join(st.TempDir(), "go.log")
		arm64JobDir := filepath.Join(st.TempDir(), "arm64-job")
		arm64MockBin := filepath.Join(mockRoot, "arm64-go-bin")
		h.writeDir(arm64MockBin, "go", `printf 'GOOS=%s GOARCH=%s ARGS=%s\n' "${GOOS:-}" "${GOARCH:-}" "$*" >>"$MOCK_GO_LOG"
	exec "$MOCK_REAL_GO" "$@"
	`)
		arm64RunCmdOut := filepath.Join(st.TempDir(), "run-arm64.cmd")
		vmArm64Env := append([]string{
			"PATH=" + arm64MockBin + string(os.PathListSeparator) + h.mockBin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"MOCK_REAL_GO=" + goExe,
			"MOCK_GO_LOG=" + arm64GoLog,
			"MOCK_JOB_DIR_OUT=" + arm64JobDir,
			"AMBI_VM_ARCH=arm64",
			"AMBI_VM_GO_TAGS=ambi_metrics",
			"MOCK_RUN_CMD_OUT=" + arm64RunCmdOut,
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmArm64Env); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test arm64 rc=%d, want 0\n%s", rc, out)
		}
		arm64RunCmd, err := os.ReadFile(arm64RunCmdOut)
		if err != nil {
			st.Fatalf("read arm64 run.cmd: %v", err)
		}
		arm64Text := string(arm64RunCmd)
		if !strings.Contains(arm64Text, "echo AMBI_VM_ARCH=arm64\r\n") {
			st.Fatalf("arm64 run.cmd missing AMBI_VM_ARCH=arm64:\n%s", arm64Text)
		}
		if strings.Contains(arm64Text, "set AMBI_REQUIRE_GPU=1") || strings.Contains(arm64Text, "accesskit.dll") {
			st.Fatalf("arm64 run.cmd unexpectedly requires x64 GPU/AccessKit DLLs:\n%s", arm64Text)
		}
		goLogData, err := os.ReadFile(arm64GoLog)
		if err != nil {
			st.Fatalf("read arm64 go.log: %v", err)
		}
		goLogText := string(goLogData)
		if !strings.Contains(goLogText, "GOOS=windows GOARCH=arm64 ARGS=list -tags ambi_metrics") ||
			!strings.Contains(goLogText, "GOOS=windows GOARCH=arm64 ARGS=test -c -tags ambi_metrics") {
			st.Fatalf("arm64 go invocations missing expected GOARCH/tags:\n%s", goLogText)
		}
		for _, forbidden := range []string{
			filepath.Join(arm64JobDir, "bin", "accesskit.dll"),
			filepath.Join(arm64JobDir, "src", "third_party", "accesskit"),
			filepath.Join(arm64JobDir, "src", "third_party", "wgpu"),
			filepath.Join(arm64JobDir, "src", "third_party", "webview2"),
		} {
			if _, err := os.Stat(forbidden); !errors.Is(err, os.ErrNotExist) {
				st.Fatalf("arm64 job staged unexpected x64 artifact %s: %v", forbidden, err)
			}
		}

		// Verify AMBI_VM_ARCH=arm64 rejects e2e packages before launching the VM.
		// Clone mainRepo so parallel subtests never mutate the shared worktree or mainRepo.
		e2eRepo := filepath.Join(st.TempDir(), "e2e-repo")
		if out, err := exec.Command("git", "clone", "-q", mainRepo, e2eRepo).CombinedOutput(); err != nil {
			st.Fatalf("git clone mainRepo: %v\n%s", err, out)
		}
		e2eDir := filepath.Join(e2eRepo, "e2e")
		if err := os.MkdirAll(e2eDir, 0o755); err != nil {
			st.Fatal(err)
		}
		const e2eHelloSrc = `package e2e

import "testing"

func build(_ *testing.T, _ string) string        { return "" }
func buildDev(_ *testing.T, _ string) string     { return "" }
func buildMetrics(_ *testing.T, _ string) string { return "" }

func TestHelloInWindow(t *testing.T) {
	_ = build(t, "examples/hello")
	_ = buildDev(t, "examples/hello")
	_ = buildMetrics(t, "examples/hello")
}
`
		const e2eIdleSrc = `package e2e

import "testing"

func TestIdleWindowZeroFrameAndZeroAlloc(t *testing.T) {
	_ = buildMetrics(t, "e2e/testdata/idleprobe")
}
`
		if err := os.WriteFile(filepath.Join(e2eDir, "hello_window_test.go"), []byte(e2eHelloSrc), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e2eDir, "idle_window_test.go"), []byte(e2eIdleSrc), 0o644); err != nil {
			st.Fatal(err)
		}
		for rel, content := range map[string]string{
			"e2e/testdata/idleprobe/main.go":                        "//go:build ambi_metrics\n\npackage main\nfunc main() {}\n",
			"third_party/wgpu/windows-amd64/wgpu_native.dll":        "wgpu",
			"third_party/webview2/windows-amd64/WebView2Loader.dll": "wv2",
		} {
			p := filepath.Join(e2eRepo, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				st.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				st.Fatal(err)
			}
		}
		if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, vmArm64Env); rc != 1 || !strings.Contains(out, "does not support e2e") {
			st.Fatalf("vm-test arm64 ./e2e rc=%d, want 1\n%s", rc, out)
		}

		// Verify vm-test.sh rejects "no tests to run" without a run filter, allows
		// per-package warnings when another package matches a run filter, and
		// rejects filtered runs with zero PASS lines.
		vmNoTestsEnv := append([]string{"MOCK_VM_RESULT=### pkg\ntesting: warning: no tests to run\nPASS\n"}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmNoTestsEnv); rc != 1 || !strings.Contains(out, "required tests did not run") {
			st.Fatalf("vm-test no tests to run rc=%d, want 1\n%s", rc, out)
		}
		vmMultiPkgFilterEnv := append([]string{
			"AMBI_VM_TEST_ARGS=-test.run \"^TestMatch\"",
			"MOCK_VM_RESULT=### pkgA\n=== RUN   TestMatch\n--- PASS: TestMatch (0.00s)\nPASS\n### pkgB\ntesting: warning: no tests to run\nPASS\n",
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmMultiPkgFilterEnv); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test multi-package filtered run rc=%d, want 0\n%s", rc, out)
		}
		vmFilterAllWarnEnv := append([]string{
			"AMBI_VM_TEST_ARGS=-test.run \"^TestMissing\"",
			"MOCK_VM_RESULT=### pkg\ntesting: warning: no tests to run\nPASS\n",
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmFilterAllWarnEnv); rc != 1 || !strings.Contains(out, "no PASS lines") {
			st.Fatalf("vm-test filtered run with only no-tests warnings rc=%d, want 1\n%s", rc, out)
		}
		vmEmptyFilterEnv := append([]string{
			"AMBI_VM_TEST_ARGS=-test.run \"^TestMissing\"",
			"MOCK_VM_RESULT=### pkg\nPASS\n",
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmEmptyFilterEnv); rc != 1 || !strings.Contains(out, "no PASS lines") {
			st.Fatalf("vm-test filtered run with zero PASS lines rc=%d, want 1\n%s", rc, out)
		}

		// Verify AMBI_VM_ACCESSKIT rejects invalid values, supports explicit
		// no-DLL native UIA mode (AMBI_VM_ACCESSKIT=0), and explicit fallback
		// mode (AMBI_VM_ACCESSKIT=1).
		vmBadAKEnv := append([]string{"AMBI_VM_ACCESSKIT=2"}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmBadAKEnv); rc != 1 || !strings.Contains(out, "AMBI_VM_ACCESSKIT must be 0 or 1") {
			st.Fatalf("vm-test invalid AMBI_VM_ACCESSKIT rc=%d, want 1\n%s", rc, out)
		}
		emptyAKRunCmdOut := filepath.Join(st.TempDir(), "run-empty-ak.cmd")
		vmEmptyAKEnv := append([]string{
			"AMBI_VM_ACCESSKIT=",
			"MOCK_RUN_CMD_OUT=" + emptyAKRunCmdOut,
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmEmptyAKEnv); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test empty AMBI_VM_ACCESSKIT rc=%d, want 0\n%s", rc, out)
		}
		emptyAKRunCmd, err := os.ReadFile(emptyAKRunCmdOut)
		if err != nil {
			st.Fatalf("read empty-ak run.cmd: %v", err)
		}
		emptyAKText := string(emptyAKRunCmd)
		if !strings.Contains(emptyAKText, "echo AMBI_VM_ACCESSKIT=1\r\n") || !strings.Contains(emptyAKText, "missing accesskit.dll") {
			st.Fatalf("empty AMBI_VM_ACCESSKIT did not behave as default=1:\n%s", emptyAKText)
		}
		for _, forbidden := range []string{
			"set AMBI_ACCESSKIT=1\r\n",
			"set AMBI_WIN32_UIA=1\r\n",
			"set AMBI_WIN32_UIA=\r\n",
			"-test.skip=",
		} {
			if strings.Contains(emptyAKText, forbidden) {
				st.Fatalf("empty AMBI_VM_ACCESSKIT run.cmd unexpectedly contains %q:\n%s", forbidden, emptyAKText)
			}
		}
		noAKJobDir := filepath.Join(st.TempDir(), "no-ak-job")
		noAKRunCmdOut := filepath.Join(st.TempDir(), "run-no-ak.cmd")
		vmNoAKEnv := append([]string{
			"AMBI_VM_ACCESSKIT=0",
			"MOCK_JOB_DIR_OUT=" + noAKJobDir,
			"MOCK_RUN_CMD_OUT=" + noAKRunCmdOut,
			"MOCK_VM_RESULT=### pkg\nwin32: AccessKit unavailable: expected unit test log\nPASS\n",
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmNoAKEnv); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test AMBI_VM_ACCESSKIT=0 rc=%d, want 0\n%s", rc, out)
		}
		noAKRunCmd, err := os.ReadFile(noAKRunCmdOut)
		if err != nil {
			st.Fatalf("read no-ak run.cmd: %v", err)
		}
		noAKText := string(noAKRunCmd)
		for _, want := range []string{
			"echo AMBI_VM_ACCESSKIT=0\r\n",
			"set AMBI_VM_ACCESSKIT=0\r\n",
			"set AMBI_ACCESSKIT=\r\n",
			"set AMBI_ACCESSKIT_LIB=\r\n",
			"set AMBI_WIN32_UIA=1\r\n",
			"unexpected accesskit.dll in guest bin",
			"unexpected accesskit.dll in guest workspace",
			"echo ACCESSKIT_ABSENT=1\r\n",
		} {
			if !strings.Contains(noAKText, want) {
				st.Fatalf("AMBI_VM_ACCESSKIT=0 run.cmd missing %q:\n%s", want, noAKText)
			}
		}
		if strings.Contains(noAKText, "missing accesskit.dll") {
			st.Fatalf("AMBI_VM_ACCESSKIT=0 run.cmd unexpectedly checks missing accesskit.dll:\n%s", noAKText)
		}
		for _, forbidden := range []string{
			filepath.Join(noAKJobDir, "bin", "accesskit.dll"),
			filepath.Join(noAKJobDir, "bin", "accesskit.dll.VERSION"),
			filepath.Join(noAKJobDir, "src", "third_party", "accesskit"),
		} {
			if _, err := os.Stat(forbidden); !errors.Is(err, os.ErrNotExist) {
				st.Fatalf("AMBI_VM_ACCESSKIT=0 job staged unexpected AccessKit artifact %s: %v", forbidden, err)
			}
		}
		e2eNoAKRunCmdOut := filepath.Join(st.TempDir(), "run-e2e-no-ak.cmd")
		e2eNoAKJobDir := filepath.Join(st.TempDir(), "e2e-no-ak-job")
		e2eNoAKGoLog := filepath.Join(st.TempDir(), "e2e-no-ak-go.log")
		e2eNoAKMockBin := filepath.Join(mockRoot, "e2e-no-ak-go-bin")
		h.writeDir(e2eNoAKMockBin, "go", `if [[ ${1:-} == build ]]; then
  line="GOOS=${GOOS:-} GOARCH=${GOARCH:-} ARGS="
  for a in "$@"; do
    line+="[$a] "
  done
  printf '%s\n' "$line" >>"$MOCK_GO_LOG"
  out=""
  prev=""
  for a in "$@"; do
    if [[ $prev == -o ]]; then out=$a; fi
    prev=$a
  done
  if [[ -n $out ]]; then
    mkdir -p "$(dirname "$out")"
    printf 'stub-exe\n' >"$out"
  fi
  exit 0
fi
printf 'GOOS=%s GOARCH=%s ARGS=%s\n' "${GOOS:-}" "${GOARCH:-}" "$*" >>"$MOCK_GO_LOG"
exec "$MOCK_REAL_GO" "$@"
`)
		const e2eIdlePass = "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)\n--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.06s)\n"
		const e2eHelloPass = "### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestHelloInWindow (0.02s)\n" + e2eIdlePass + "PASS\n"
		e2eNoAKBaseEnv := append([]string{
			"PATH=" + e2eNoAKMockBin + string(os.PathListSeparator) + h.mockBin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"MOCK_REAL_GO=" + goExe,
			"MOCK_GO_LOG=" + e2eNoAKGoLog,
			"AMBI_VM_ACCESSKIT=0",
			"MOCK_JOB_DIR_OUT=" + e2eNoAKJobDir,
			"MOCK_RUN_CMD_OUT=" + e2eNoAKRunCmdOut,
		}, vmEnv...)
		if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, append([]string{
			"AMBI_VM_GO_TAGS=",
			"MOCK_VM_RESULT=" + e2eHelloPass,
		}, e2eNoAKBaseEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test AMBI_VM_ACCESSKIT=0 ./e2e without packaged fixture rc=%d, want 0\n%s", rc, out)
		}
		// Full-repo default (nil args -> ./...) and explicit ./... succeed when e2e suite is intact.
		for _, fullArgs := range [][]string{nil, {"./..."}} {
			if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", fullArgs, append([]string{
				"AMBI_VM_GO_TAGS=",
				"MOCK_VM_RESULT=" + e2eHelloPass,
			}, e2eNoAKBaseEnv...)); rc != 0 || !strings.Contains(out, "passed") {
				st.Fatalf("vm-test full repo %v rc=%d, want 0\n%s", fullArgs, rc, out)
			}
		}
		e2eNoAKGoData, err := os.ReadFile(e2eNoAKGoLog)
		if err != nil {
			st.Fatalf("read e2e no-ak go.log: %v", err)
		}
		e2eNoAKGoLogText := string(e2eNoAKGoData)
		if strings.Contains(e2eNoAKGoLogText, "ambi-bundle") {
			st.Fatalf("vm-test AMBI_VM_ACCESSKIT=0 ./e2e unexpectedly invoked ambi-bundle:\n%s", e2eNoAKGoLogText)
		}
		for _, wantBuild := range []string{
			"GOOS=windows GOARCH=amd64 ARGS=[build] [-tags] [] [-o] ",
			"GOOS=windows GOARCH=amd64 ARGS=[build] [-tags] [ambi_dev] [-o] ",
			"GOOS=windows GOARCH=amd64 ARGS=[build] [-tags] [ambi_metrics] [-o] ",
		} {
			if !strings.Contains(e2eNoAKGoLogText, wantBuild) {
				st.Fatalf("empty AMBI_VM_GO_TAGS build log missing %q:\n%s", wantBuild, e2eNoAKGoLogText)
			}
		}
		for _, wantExe := range []string{
			"examples_hello.default.exe",
			"examples_hello.dev.exe",
			"examples_hello.metrics.exe",
			"e2e_testdata_idleprobe.metrics.exe",
		} {
			if _, err := os.Stat(filepath.Join(e2eNoAKJobDir, "bin", "e2e", wantExe)); err != nil {
				st.Fatalf("missing staged e2e binary %s: %v", wantExe, err)
			}
		}
		e2eNoAKRunCmd, err := os.ReadFile(e2eNoAKRunCmdOut)
		if err != nil {
			st.Fatalf("read e2e no-ak run.cmd: %v", err)
		}
		if strings.Contains(string(e2eNoAKRunCmd), "missing accesskit.dll") || !strings.Contains(string(e2eNoAKRunCmd), "echo ACCESSKIT_ABSENT=1\r\n") {
			st.Fatalf("e2e no-ak run.cmd unexpected AccessKit requirement:\n%s", e2eNoAKRunCmd)
		}
		// Verify merge_go_tags inherits ambi_d3d11_native while stripping ambi_metrics/ambi_dev across all 3 variants.
		e2eTaggedGoLog := filepath.Join(st.TempDir(), "e2e-tagged-go.log")
		e2eTaggedJobDir := filepath.Join(st.TempDir(), "e2e-tagged-job")
		e2eTaggedEnv := append(slices.Clone(e2eNoAKBaseEnv),
			"MOCK_GO_LOG="+e2eTaggedGoLog,
			"MOCK_JOB_DIR_OUT="+e2eTaggedJobDir,
			"AMBI_VM_GO_TAGS=ambi_d3d11_native,ambi_metrics,ambi_dev",
			"MOCK_VM_RESULT="+e2eHelloPass,
		)
		if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, e2eTaggedEnv); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test ./e2e with AMBI_VM_GO_TAGS rc=%d, want 0\n%s", rc, out)
		}
		e2eTaggedGoData, err := os.ReadFile(e2eTaggedGoLog)
		if err != nil {
			st.Fatalf("read e2e tagged go.log: %v", err)
		}
		e2eTaggedGoText := string(e2eTaggedGoData)
		for _, tc := range []struct {
			tags string
			exe  string
		}{
			{tags: "ambi_d3d11_native", exe: "examples_hello.default.exe"},
			{tags: "ambi_d3d11_native,ambi_dev", exe: "examples_hello.dev.exe"},
			{tags: "ambi_d3d11_native,ambi_metrics", exe: "examples_hello.metrics.exe"},
			{tags: "ambi_d3d11_native,ambi_metrics", exe: "e2e_testdata_idleprobe.metrics.exe"},
		} {
			matched := false
			for line := range strings.SplitSeq(e2eTaggedGoText, "\n") {
				if strings.Contains(line, "ARGS=[build] [-tags] ["+tc.tags+"] [-o] ") && strings.Contains(line, tc.exe) {
					matched = true
					break
				}
			}
			if !matched {
				st.Fatalf("tagged e2e build log missing tags=%q exe=%q:\n%s", tc.tags, tc.exe, e2eTaggedGoText)
			}
			if _, err := os.Stat(filepath.Join(e2eTaggedJobDir, "bin", "e2e", tc.exe)); err != nil {
				st.Fatalf("missing staged tagged e2e binary %s: %v", tc.exe, err)
			}
		}
		if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, append([]string{
			"MOCK_VM_RESULT=### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n" + e2eIdlePass + "PASS\n",
		}, e2eNoAKBaseEnv...)); rc != 1 || !strings.Contains(out, "TestHelloInWindow/default-cold-start did not report PASS") {
			st.Fatalf("vm-test ./e2e missing Hello subtest rc=%d, want 1\n%s", rc, out)
		}
		if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, append([]string{
			"MOCK_VM_RESULT=### example.com/fixture/e2e\n    --- SKIP: TestHelloInWindow/agent (0.00s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n" + e2eIdlePass + "PASS\n",
		}, e2eNoAKBaseEnv...)); rc != 1 || !strings.Contains(out, "TestHelloInWindow skipped") {
			st.Fatalf("vm-test ./e2e Hello SKIP rc=%d, want 1\n%s", rc, out)
		}
		// Verify missing e2e/idle_window_test.go fails for both ./e2e and ./...;
		// verify missing idleprobe reference in e2e/idle_window_test.go fails scan.
		idlePath := filepath.Join(e2eDir, "idle_window_test.go")
		if err := os.Remove(idlePath); err != nil {
			st.Fatal(err)
		}
		for _, targetArgs := range [][]string{
			{"./e2e"},
			{"./..."},
			{"..."},
			{"./e2e..."},
			{"./e2..."},
			{"example.com/fixture/e2e"},
			{"example.com/fixture/..."},
			{"example.com/fixture/e2..."},
			{"./scripts/../e2e"},
		} {
			if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", targetArgs, append([]string{
				"MOCK_VM_RESULT=" + e2eHelloPass,
			}, e2eNoAKBaseEnv...)); rc != 1 || !strings.Contains(out, "missing required e2e suite") {
				_ = os.WriteFile(idlePath, []byte(e2eIdleSrc), 0o644)
				st.Fatalf("vm-test missing idle_window_test.go %v rc=%d, want 1\n%s", targetArgs, rc, out)
			}
		}
		if err := os.WriteFile(idlePath, []byte("package e2e\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, append([]string{
			"MOCK_VM_RESULT=" + e2eHelloPass,
		}, e2eNoAKBaseEnv...)); rc != 1 || !strings.Contains(out, "e2e metrics helper scan missing required e2e/testdata/idleprobe") {
			_ = os.WriteFile(idlePath, []byte(e2eIdleSrc), 0o644)
			st.Fatalf("vm-test missing idleprobe scan hit rc=%d, want 1\n%s", rc, out)
		}
		if err := os.WriteFile(idlePath, []byte(e2eIdleSrc), 0o644); err != nil {
			st.Fatal(err)
		}
		// Verify idle and optional on_next_frame_test.go result guards, then clean up onfStub.
		onfStub := filepath.Join(e2eDir, "on_next_frame_test.go")
		if err := os.WriteFile(onfStub, []byte("package e2e\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		const e2eONFPass = "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)\n--- PASS: TestOnNextFrameInWindow (0.01s)\n"
		layeredCases := []struct {
			name    string
			result  string
			wantRC  int
			wantSub string
		}{
			{
				name:    "all_layered_pass",
				result:  "### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n" + e2eIdlePass + e2eONFPass + "PASS\n",
				wantRC:  0,
				wantSub: "passed",
			},
			{
				name:    "idle_missing_parent_pass_fails",
				result:  "### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n" + e2eONFPass + "PASS\n",
				wantRC:  1,
				wantSub: "TestIdleWindowZeroFrameAndZeroAlloc did not report PASS",
			},
			{
				name:    "idle_missing_subtest_fails",
				result:  "### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.02s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n" + e2eONFPass + "PASS\n",
				wantRC:  1,
				wantSub: "TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control did not report PASS",
			},
			{
				name:    "idle_skip_fails",
				result:  "### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.00s)\n" + e2eONFPass + "PASS\n",
				wantRC:  1,
				wantSub: "TestIdleWindowZeroFrameAndZeroAlloc skipped",
			},
			{
				name:    "onf_missing_pass_fails",
				result:  "### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n" + e2eIdlePass + "PASS\n",
				wantRC:  1,
				wantSub: "TestOnNextFrameInWindow did not report PASS",
			},
			{
				name:    "onf_subtest_skip_fails",
				result:  "### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n" + e2eIdlePass + "    --- SKIP: TestOnNextFrameInWindow/inline (0.00s)\nPASS\n",
				wantRC:  1,
				wantSub: "TestOnNextFrameInWindow skipped",
			},
		}
		for _, lc := range layeredCases {
			if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, append([]string{
				"MOCK_VM_RESULT=" + lc.result,
			}, e2eNoAKBaseEnv...)); rc != lc.wantRC || !strings.Contains(out, lc.wantSub) {
				_ = os.Remove(onfStub)
				st.Fatalf("vm-test layered %s rc=%d want %d (want %q)\n%s", lc.name, rc, lc.wantRC, lc.wantSub, out)
			}
		}
		if err := os.Remove(onfStub); err != nil {
			st.Fatal(err)
		}
		// Verify fail-closed e2e PASS enforcement by default regardless of AMBI_VM_TEST_ARGS
		// (-test.v, -test.run=..., -test.skip ... -test.run=...), relaxing full Hello/Idle
		// assertions only when AMBI_ALLOW_FILTERED_E2E=1 is explicitly set while preserving
		// non-empty PASS enforcement.
		const e2eHelloOnlyResult = "### example.com/fixture/e2e\n    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestHelloInWindow (0.02s)\nPASS\n"
		for _, fc := range []struct {
			name     string
			testArgs string
			allow    string
			result   string
			wantRC   int
			wantSub  string
		}{
			{
				name:     "verbose_flag_without_opt_in_enforces_idle_pass",
				testArgs: "-test.v",
				result:   e2eHelloOnlyResult,
				wantRC:   1,
				wantSub:  "TestIdleWindowZeroFrameAndZeroAlloc did not report PASS in Windows VM",
			},
			{
				name:     "run_filter_without_opt_in_enforces_idle_pass",
				testArgs: `"-test.run=^TestHelloInWindow$"`,
				result:   e2eHelloOnlyResult,
				wantRC:   1,
				wantSub:  "TestIdleWindowZeroFrameAndZeroAlloc did not report PASS in Windows VM",
			},
			{
				name:     "skip_and_run_filter_without_opt_in_enforces_idle_pass",
				testArgs: `"-test.skip=TestOther" "-test.run=^TestHelloInWindow$"`,
				result:   e2eHelloOnlyResult,
				wantRC:   1,
				wantSub:  "TestIdleWindowZeroFrameAndZeroAlloc did not report PASS in Windows VM",
			},
			{
				name:     "no_tests_warning_without_opt_in_fails_even_with_run_flag",
				testArgs: `"-test.run=^TestMissing$"`,
				result:   "### example.com/fixture/e2e\ntesting: warning: no tests to run\nPASS\n",
				wantRC:   1,
				wantSub:  "required tests did not run",
			},
			{
				name:     "allow_filtered_opt_in_allows_hello_only",
				testArgs: `"-test.run=^TestHelloInWindow$"`,
				allow:    "1",
				result:   e2eHelloOnlyResult,
				wantRC:   0,
				wantSub:  "passed",
			},
			{
				name:     "allow_filtered_opt_in_still_rejects_zero_pass_lines",
				testArgs: `"-test.run=^TestMissing$"`,
				allow:    "1",
				result:   "### example.com/fixture/e2e\ntesting: warning: no tests to run\nPASS\n",
				wantRC:   1,
				wantSub:  "filtered test run reported no PASS lines",
			},
			{
				name:     "allow_filtered_opt_in_still_rejects_hello_skip",
				testArgs: `"-test.run=^TestHelloInWindow$"`,
				allow:    "1",
				result:   "### example.com/fixture/e2e\n    --- SKIP: TestHelloInWindow/agent (0.00s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestHelloInWindow (0.02s)\nPASS\n",
				wantRC:   1,
				wantSub:  "TestHelloInWindow skipped in Windows VM",
			},
			{
				name:     "allow_filtered_opt_in_still_rejects_idle_skip",
				testArgs: `"-test.run=^TestIdleWindowZeroFrameAndZeroAlloc$"`,
				allow:    "1",
				result:   "### example.com/fixture/e2e\n    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.00s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.02s)\nPASS\n",
				wantRC:   1,
				wantSub:  "TestIdleWindowZeroFrameAndZeroAlloc skipped in Windows VM",
			},
			{
				name:     "allow_filtered_opt_in_still_rejects_on_next_frame_skip",
				testArgs: `"-test.run=^TestOnNextFrameInWindow$"`,
				allow:    "1",
				result:   "### example.com/fixture/e2e\n    --- SKIP: TestOnNextFrameInWindow/inline (0.00s)\n--- PASS: TestOnNextFrameInWindow (0.01s)\nPASS\n",
				wantRC:   1,
				wantSub:  "TestOnNextFrameInWindow skipped in Windows VM",
			},
			{
				name:     "test_skip_without_opt_in_enforces_idle_pass",
				testArgs: `"-test.skip=^TestIdleWindowZeroFrameAndZeroAlloc$"`,
				result:   e2eHelloOnlyResult,
				wantRC:   1,
				wantSub:  "TestIdleWindowZeroFrameAndZeroAlloc did not report PASS in Windows VM",
			},
			{
				name:     "test_skip_all_rejects_zero_pass_lines",
				testArgs: `"-test.skip=^Test"`,
				allow:    "1",
				result:   "### example.com/fixture/e2e\ntesting: warning: no tests to run\nPASS\n",
				wantRC:   1,
				wantSub:  "filtered test run reported no PASS lines",
			},
		} {
			env := append([]string{
				"AMBI_VM_TEST_ARGS=" + fc.testArgs,
				"MOCK_VM_RESULT=" + fc.result,
			}, e2eNoAKBaseEnv...)
			if fc.allow != "" {
				env = append([]string{"AMBI_ALLOW_FILTERED_E2E=" + fc.allow}, env...)
			}
			if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, env); rc != fc.wantRC || !strings.Contains(out, fc.wantSub) {
				st.Fatalf("vm-test filter %s (%q allow=%q) rc=%d want %d (want %q)\n%s", fc.name, fc.testArgs, fc.allow, rc, fc.wantRC, fc.wantSub, out)
			}
		}
		packagedFixtureDir := filepath.Join(e2eRepo, "e2e", "testdata", "packaged")
		if err := os.MkdirAll(packagedFixtureDir, 0o755); err != nil {
			st.Fatal(err)
		}
		rcPkg, outPkg := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, append([]string{
			"MOCK_VM_RESULT=" + e2eHelloPass,
		}, e2eNoAKBaseEnv...))
		if err := os.RemoveAll(packagedFixtureDir); err != nil {
			st.Fatal(err)
		}
		if rcPkg != 1 || !strings.Contains(outPkg, "does not support e2e") {
			st.Fatalf("vm-test AMBI_VM_ACCESSKIT=0 ./e2e with packaged fixture rc=%d, want 1\n%s", rcPkg, outPkg)
		}
		win32Repo := filepath.Join(st.TempDir(), "win32-repo")
		if out, err := exec.Command("git", "clone", "-q", mainRepo, win32Repo).CombinedOutput(); err != nil {
			st.Fatalf("git clone mainRepo for win32: %v\n%s", err, out)
		}
		win32Dir := filepath.Join(win32Repo, "internal", "platform", "win32")
		if err := os.MkdirAll(win32Dir, 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(win32Dir, "stub_test.go"), []byte("package win32\nimport \"testing\"\nfunc TestWin32Stub(t *testing.T) {}\n"), 0o644); err != nil {
			st.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(win32Repo, "third_party", "wgpu", "windows-amd64"), 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(win32Repo, "third_party", "webview2", "windows-amd64"), 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(win32Repo, "third_party", "accesskit", "windows-amd64"), 0o755); err != nil {
			st.Fatal(err)
		}
		for rel, content := range map[string]string{
			"third_party/wgpu/windows-amd64/wgpu_native.dll":        "wgpu",
			"third_party/webview2/windows-amd64/WebView2Loader.dll": "wv2",
			"third_party/accesskit/windows-amd64/accesskit.dll":     "ak",
			"third_party/accesskit/windows-amd64/VERSION":           "0.23.2\n",
		} {
			if err := os.WriteFile(filepath.Join(win32Repo, rel), []byte(content), 0o644); err != nil {
				st.Fatal(err)
			}
		}
		const wantAutoSkip = `"-test.skip=^(TestWin32AccessKitUIA3Subprocess|TestWin32UIAStage4AABDiff)$|^TestAccessibilityFlushTriStateAndQueryReschedule/real-accesskit-dll$"`
		w32NoAKOut := filepath.Join(st.TempDir(), "run-w32-no-ak.cmd")
		if rc, out := h.runInRepo(win32Repo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/platform/win32"}, append([]string{
			"AMBI_VM_ACCESSKIT=0",
			"MOCK_RUN_CMD_OUT=" + w32NoAKOut,
		}, vmEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test win32 AMBI_VM_ACCESSKIT=0 rc=%d, want 0\n%s", rc, out)
		}
		w32NoAKData, err := os.ReadFile(w32NoAKOut)
		if err != nil || !strings.Contains(string(w32NoAKData), wantAutoSkip) {
			st.Fatalf("win32 AMBI_VM_ACCESSKIT=0 run.cmd missing auto -test.skip %s: err=%v\n%s", wantAutoSkip, err, w32NoAKData)
		}
		w32CustomSkipOut := filepath.Join(st.TempDir(), "run-w32-custom-skip.cmd")
		if rc, out := h.runInRepo(win32Repo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/platform/win32"}, append([]string{
			"AMBI_VM_ACCESSKIT=0",
			`AMBI_VM_TEST_ARGS=-test.skip "^TestCustom"`,
			"MOCK_RUN_CMD_OUT=" + w32CustomSkipOut,
			"MOCK_VM_RESULT=### pkg\n=== RUN   TestWin32Stub\n--- PASS: TestWin32Stub (0.00s)\nPASS\n",
		}, vmEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test win32 AMBI_VM_ACCESSKIT=0 custom skip rc=%d, want 0\n%s", rc, out)
		}
		w32CustomSkipData, err := os.ReadFile(w32CustomSkipOut)
		if err != nil || strings.Contains(string(w32CustomSkipData), wantAutoSkip) || !strings.Contains(string(w32CustomSkipData), `-test.skip "^TestCustom"`) {
			st.Fatalf("win32 custom -test.skip unexpectedly overridden: err=%v\n%s", err, w32CustomSkipData)
		}
		w32AKOut := filepath.Join(st.TempDir(), "run-w32-ak.cmd")
		if rc, out := h.runInRepo(win32Repo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/platform/win32"}, append([]string{
			"AMBI_VM_ACCESSKIT=1",
			"MOCK_RUN_CMD_OUT=" + w32AKOut,
		}, vmEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test win32 AMBI_VM_ACCESSKIT=1 rc=%d, want 0\n%s", rc, out)
		}
		w32AKData, err := os.ReadFile(w32AKOut)
		if err != nil || strings.Contains(string(w32AKData), "-test.skip=") {
			st.Fatalf("win32 AMBI_VM_ACCESSKIT=1 run.cmd unexpectedly injected -test.skip: err=%v\n%s", err, w32AKData)
		}
		akRunCmdOut := filepath.Join(st.TempDir(), "run-ak.cmd")
		vmAKEnv := append([]string{
			"AMBI_VM_ACCESSKIT=1",
			"MOCK_RUN_CMD_OUT=" + akRunCmdOut,
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmAKEnv); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test AMBI_VM_ACCESSKIT=1 rc=%d, want 0\n%s", rc, out)
		}
		akRunCmd, err := os.ReadFile(akRunCmdOut)
		if err != nil {
			st.Fatalf("read ak run.cmd: %v", err)
		}
		akText := string(akRunCmd)
		for _, want := range []string{
			"echo AMBI_VM_ACCESSKIT=1\r\n",
			"set AMBI_VM_ACCESSKIT=1\r\n",
			"set AMBI_ACCESSKIT=1\r\n",
			"set AMBI_WIN32_UIA=\r\n",
			"missing accesskit.dll",
		} {
			if !strings.Contains(akText, want) {
				st.Fatalf("AMBI_VM_ACCESSKIT=1 run.cmd missing %q:\n%s", want, akText)
			}
		}
		vmAKDegradeEnv := append([]string{
			"AMBI_VM_ACCESSKIT=1",
			"MOCK_VM_RESULT=### pkg\nwin32: AccessKit unavailable: missing dll\nPASS\n",
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmAKDegradeEnv); rc != 1 || !strings.Contains(out, "skipped or degraded without AccessKit") {
			st.Fatalf("vm-test AMBI_VM_ACCESSKIT=1 degrade rc=%d, want 1\n%s", rc, out)
		}

		vmSkipEnv := append([]string{"MOCK_VM_RESULT=### pkg\n    render_test.go:45: gpu unavailable: no GPU adapter\nPASS\n"}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmSkipEnv); rc != 1 || !strings.Contains(out, "skipped or degraded without GPU") {
			st.Fatalf("vm-test gpu unavailable skip rc=%d, want 1\n%s", rc, out)
		}
		if _, err := os.Stat(filepath.Join(wtDir, "third_party")); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("vm-test wrote to the worktree's third_party: %v", err)
		}

		// Verify AMBI_VM_WGPU rejects invalid values, defaults empty to 1,
		// supports explicit no-DLL native backend mode (AMBI_VM_WGPU=0),
		// merges auto-skip filters with AMBI_VM_ACCESSKIT=0 without duplicate
		// flags, and preserves explicit AMBI_VM_WGPU=1 behavior.
		vmBadWGPUEnv := append([]string{"AMBI_VM_WGPU=2"}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmBadWGPUEnv); rc != 1 || !strings.Contains(out, "AMBI_VM_WGPU must be 0 or 1") {
			st.Fatalf("vm-test invalid AMBI_VM_WGPU rc=%d, want 1\n%s", rc, out)
		}
		emptyWGPURunCmdOut := filepath.Join(st.TempDir(), "run-empty-wgpu.cmd")
		vmEmptyWGPUEnv := append([]string{
			"AMBI_VM_WGPU=",
			"MOCK_RUN_CMD_OUT=" + emptyWGPURunCmdOut,
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmEmptyWGPUEnv); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test empty AMBI_VM_WGPU rc=%d, want 0\n%s", rc, out)
		}
		emptyWGPURunCmd, err := os.ReadFile(emptyWGPURunCmdOut)
		if err != nil {
			st.Fatalf("read empty-wgpu run.cmd: %v", err)
		}
		emptyWGPUText := string(emptyWGPURunCmd)
		if !strings.Contains(emptyWGPUText, "echo AMBI_VM_WGPU=1\r\n") {
			st.Fatalf("empty AMBI_VM_WGPU did not behave as default=1:\n%s", emptyWGPUText)
		}
		for _, forbidden := range []string{
			"set AMBI_GPU_TEST_BACKEND=native\r\n",
			"set AMBI_GPU_TEST_BACKEND=wgpu\r\n",
			"echo WGPU_ABSENT=1\r\n",
			"-test.skip=",
		} {
			if strings.Contains(emptyWGPUText, forbidden) {
				st.Fatalf("empty AMBI_VM_WGPU run.cmd unexpectedly contains %q:\n%s", forbidden, emptyWGPUText)
			}
		}
		noWGPUJobDir := filepath.Join(st.TempDir(), "no-wgpu-job")
		noWGPURunCmdOut := filepath.Join(st.TempDir(), "run-no-wgpu.cmd")
		vmNoWGPUEnv := append([]string{
			"AMBI_VM_WGPU=0",
			"MOCK_JOB_DIR_OUT=" + noWGPUJobDir,
			"MOCK_RUN_CMD_OUT=" + noWGPURunCmdOut,
		}, vmEnv...)
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, vmNoWGPUEnv); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test AMBI_VM_WGPU=0 rc=%d, want 0\n%s", rc, out)
		}
		noWGPURunCmd, err := os.ReadFile(noWGPURunCmdOut)
		if err != nil {
			st.Fatalf("read no-wgpu run.cmd: %v", err)
		}
		noWGPUText := string(noWGPURunCmd)
		for _, want := range []string{
			"echo AMBI_VM_WGPU=0\r\n",
			"set AMBI_VM_WGPU=0\r\n",
			"set AMBI_WGPU_LIB=\r\n",
			"set AMBI_GPU_TEST_BACKEND=native\r\n",
			"unexpected wgpu_native.dll in guest bin",
			"unexpected wgpu_native.dll in guest workspace",
			"echo WGPU_ABSENT=1\r\n",
		} {
			if !strings.Contains(noWGPUText, want) {
				st.Fatalf("AMBI_VM_WGPU=0 run.cmd missing %q:\n%s", want, noWGPUText)
			}
		}
		for _, forbidden := range []string{
			filepath.Join(noWGPUJobDir, "bin", "wgpu_native.dll"),
			filepath.Join(noWGPUJobDir, "src", "third_party", "wgpu"),
		} {
			if _, err := os.Stat(forbidden); !errors.Is(err, os.ErrNotExist) {
				st.Fatalf("AMBI_VM_WGPU=0 job staged unexpected wgpu artifact %s: %v", forbidden, err)
			}
		}
		if rc, out := h.runInRepo(e2eRepo, "bash", "scripts/windows/vm-test.sh", []string{"./e2e"}, vmNoWGPUEnv); rc != 1 || !strings.Contains(out, "does not support e2e") {
			st.Fatalf("vm-test AMBI_VM_WGPU=0 ./e2e rc=%d, want 1\n%s", rc, out)
		}
		gpuRepo := filepath.Join(st.TempDir(), "gpu-repo")
		if out, err := exec.Command("git", "clone", "-q", mainRepo, gpuRepo).CombinedOutput(); err != nil {
			st.Fatalf("git clone mainRepo for gpu: %v\n%s", err, out)
		}
		for _, rel := range []string{"internal/gpu", "internal/gpu/wgpunative", "internal/swrender"} {
			dir := filepath.Join(gpuRepo, rel)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				st.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "stub_test.go"), []byte("package stub\nimport \"testing\"\nfunc TestStub(t *testing.T) {}\n"), 0o644); err != nil {
				st.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(gpuRepo, "third_party", "wgpu", "windows-amd64"), 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(gpuRepo, "third_party", "webview2", "windows-amd64"), 0o755); err != nil {
			st.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(gpuRepo, "third_party", "accesskit", "windows-amd64"), 0o755); err != nil {
			st.Fatal(err)
		}
		for rel, content := range map[string]string{
			"third_party/wgpu/windows-amd64/wgpu_native.dll":        "wgpu",
			"third_party/webview2/windows-amd64/WebView2Loader.dll": "wv2",
			"third_party/accesskit/windows-amd64/accesskit.dll":     "ak",
			"third_party/accesskit/windows-amd64/VERSION":           "0.23.2\n",
		} {
			if err := os.WriteFile(filepath.Join(gpuRepo, rel), []byte(content), 0o644); err != nil {
				st.Fatal(err)
			}
		}
		if rc, out := h.runInRepo(gpuRepo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/gpu/wgpunative"}, vmNoWGPUEnv); rc != 1 || !strings.Contains(out, "does not support internal/gpu/wgpunative") {
			st.Fatalf("vm-test AMBI_VM_WGPU=0 ./internal/gpu/wgpunative rc=%d, want 1\n%s", rc, out)
		}
		if rc, out := h.runInRepo(gpuRepo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/swrender"}, vmNoWGPUEnv); rc != 1 || !strings.Contains(out, "does not support internal/swrender") {
			st.Fatalf("vm-test AMBI_VM_WGPU=0 ./internal/swrender rc=%d, want 1\n%s", rc, out)
		}
		arm64NoWGPUJob := filepath.Join(st.TempDir(), "arm64-no-wgpu-job")
		arm64NoWGPURunCmdOut := filepath.Join(st.TempDir(), "run-arm64-no-wgpu.cmd")
		if rc, out := h.runInRepo(gpuRepo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/gpu"}, append([]string{
			"AMBI_VM_ARCH=arm64",
			"AMBI_VM_WGPU=0",
			"MOCK_JOB_DIR_OUT=" + arm64NoWGPUJob,
			"MOCK_RUN_CMD_OUT=" + arm64NoWGPURunCmdOut,
		}, vmEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test arm64 AMBI_VM_WGPU=0 rc=%d, want 0\n%s", rc, out)
		}
		arm64NoWGPUData, err := os.ReadFile(arm64NoWGPURunCmdOut)
		if err != nil {
			st.Fatal(err)
		}
		for _, want := range []string{
			"echo AMBI_VM_ARCH=arm64\r\n",
			"echo AMBI_VM_WGPU=0\r\n",
			"set AMBI_GPU_TEST_BACKEND=native\r\n",
			"unexpected wgpu_native.dll in guest bin",
			"windows-amd64\\wgpu_native.dll",
			"windows-arm64\\wgpu_native.dll",
			"echo WGPU_ABSENT=1\r\n",
		} {
			if !strings.Contains(string(arm64NoWGPUData), want) {
				st.Fatalf("arm64 AMBI_VM_WGPU=0 run.cmd missing %q:\n%s", want, arm64NoWGPUData)
			}
		}
		if _, err := os.Stat(filepath.Join(arm64NoWGPUJob, "src", "third_party", "wgpu")); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("arm64 AMBI_VM_WGPU=0 job retained third_party/wgpu: %v", err)
		}
		gpuNoWGPUOut := filepath.Join(st.TempDir(), "run-gpu-no-wgpu.cmd")
		gpuNoWGPUJob := filepath.Join(st.TempDir(), "gpu-no-wgpu-job")
		if rc, out := h.runInRepo(gpuRepo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/gpu"}, append([]string{
			"AMBI_VM_WGPU=0",
			"MOCK_JOB_DIR_OUT=" + gpuNoWGPUJob,
			"MOCK_RUN_CMD_OUT=" + gpuNoWGPUOut,
		}, vmEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test gpu AMBI_VM_WGPU=0 rc=%d, want 0\n%s", rc, out)
		}
		gpuNoWGPUData, err := os.ReadFile(gpuNoWGPUOut)
		if err != nil {
			st.Fatal(err)
		}
		for _, want := range []string{
			"TestNativeDeviceLossProbe",
			"TestD3D11MultiSlotSceneParity",
			"TestGPUTiledImagePixelEquivalence$/^wgpunative_device_limit_matches_default_8192$",
			"TestOpenTestDeviceBackendSelection$/^wgpu_returns_surface_device$",
		} {
			if !strings.Contains(string(gpuNoWGPUData), want) {
				st.Fatalf("gpu AMBI_VM_WGPU=0 run.cmd missing skip entry %q:\n%s", want, gpuNoWGPUData)
			}
		}
		if _, err := os.Stat(filepath.Join(gpuNoWGPUJob, "src", "third_party", "wgpu")); !errors.Is(err, os.ErrNotExist) {
			st.Fatalf("gpu AMBI_VM_WGPU=0 job retained tracked/untracked third_party/wgpu: %v", err)
		}
		gpuCustomSkipOut := filepath.Join(st.TempDir(), "run-gpu-custom-skip.cmd")
		if rc, out := h.runInRepo(gpuRepo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/gpu"}, append([]string{
			"AMBI_VM_WGPU=0",
			`AMBI_VM_TEST_ARGS=-test.skip "^TestCustom"`,
			"MOCK_RUN_CMD_OUT=" + gpuCustomSkipOut,
			"MOCK_VM_RESULT=### pkg\n=== RUN   TestStub\n--- PASS: TestStub (0.00s)\nPASS\n",
		}, vmEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test gpu AMBI_VM_WGPU=0 custom skip rc=%d, want 0\n%s", rc, out)
		}
		gpuCustomSkipData, err := os.ReadFile(gpuCustomSkipOut)
		if err != nil || strings.Contains(string(gpuCustomSkipData), "TestNativeDeviceLossProbe") || !strings.Contains(string(gpuCustomSkipData), `-test.skip "^TestCustom"`) {
			st.Fatalf("gpu custom -test.skip unexpectedly overridden: err=%v\n%s", err, gpuCustomSkipData)
		}
		w32BothZeroOut := filepath.Join(st.TempDir(), "run-w32-both-zero.cmd")
		if rc, out := h.runInRepo(win32Repo, "bash", "scripts/windows/vm-test.sh", []string{"./internal/platform/win32"}, append([]string{
			"AMBI_VM_ACCESSKIT=0",
			"AMBI_VM_WGPU=0",
			"MOCK_RUN_CMD_OUT=" + w32BothZeroOut,
		}, vmEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test win32 both zero rc=%d, want 0\n%s", rc, out)
		}
		w32BothZeroData, err := os.ReadFile(w32BothZeroOut)
		if err != nil {
			st.Fatal(err)
		}
		w32BothZeroText := string(w32BothZeroData)
		if got := strings.Count(w32BothZeroText, `"-test.skip=`); got != 1 {
			st.Fatalf("win32 both-zero run.cmd emitted %d -test.skip flags, want 1 merged flag:\n%s", got, w32BothZeroText)
		}
		for _, want := range []string{
			"TestWin32AccessKitUIA3Subprocess",
			"TestWin32TrayPanel",
			"TestGUIWebViewGeometryAndSnapshot",
			"TestGUIWebViewFrameObservation",
		} {
			if !strings.Contains(w32BothZeroText, want) {
				st.Fatalf("win32 both-zero run.cmd missing %q:\n%s", want, w32BothZeroText)
			}
		}
		wgpuOneRunCmdOut := filepath.Join(st.TempDir(), "run-wgpu-one.cmd")
		if rc, out := run("scripts/windows/vm-test.sh", []string{"."}, append([]string{
			"AMBI_VM_WGPU=1",
			"MOCK_RUN_CMD_OUT=" + wgpuOneRunCmdOut,
		}, vmEnv...)); rc != 0 || !strings.Contains(out, "passed") {
			st.Fatalf("vm-test AMBI_VM_WGPU=1 rc=%d, want 0\n%s", rc, out)
		}
		wgpuOneData, err := os.ReadFile(wgpuOneRunCmdOut)
		if err != nil {
			st.Fatal(err)
		}
		for _, want := range []string{
			"echo AMBI_VM_WGPU=1\r\n",
			"set AMBI_VM_WGPU=1\r\n",
			"set AMBI_GPU_TEST_BACKEND=wgpu\r\n",
		} {
			if !strings.Contains(string(wgpuOneData), want) {
				st.Fatalf("AMBI_VM_WGPU=1 run.cmd missing %q:\n%s", want, wgpuOneData)
			}
		}

	})
}

type fakeFileInfo struct {
	name string
	size int64
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() os.FileMode  { return 0o644 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

func TestEvalLayoutCheck(t *testing.T) {
	t.Parallel()
	if needed, _, err := EvalLayoutCheck(false, nil, DefaultLayoutCheckPaths); err != nil || !needed {
		t.Fatalf("missing base = (%v, %v), want (true, nil)", needed, err)
	}
	if needed, why, err := EvalLayoutCheck(true, []string{"internal/layout/leaf.go"}, DefaultLayoutCheckPaths); err != nil || !needed || why != "internal/layout/leaf.go" {
		t.Fatalf("layout change = (%v, %q, %v)", needed, why, err)
	}
	if needed, why, err := EvalLayoutCheck(true, []string{"ui/build.go"}, DefaultLayoutCheckPaths); err != nil || !needed || why != "ui/build.go" {
		t.Fatalf("ui leaf change = (%v, %q, %v)", needed, why, err)
	}
	if needed, why, err := EvalLayoutCheck(true, []string{"ui/build_test.go", "ui/button.go", "docs/STATUS.md"}, DefaultLayoutCheckPaths); err != nil || needed || why != "" {
		t.Fatalf("unrelated change = (%v, %q, %v), want (false, \"\", nil)", needed, why, err)
	}
	if _, _, err := EvalLayoutCheck(true, []string{"ui/build.go"}, []string{"[unclosed"}); err == nil {
		t.Fatal("expected error for invalid pattern")
	}
}

func TestRunnerLayoutCheckSteps(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepo(t)
	commit := func(rel, body string) {
		t.Helper()
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "touch " + rel}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}

	type callRec struct {
		env  []string
		argv []string
	}
	runWith := func(step string) (int, string, []callRec) {
		stateDir := t.TempDir()
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + stateDir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
			"AMBI_TEST_STATE_DIR=" + stateDir,
			"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
			"AMBI_TEST_BASE=base",
			"AMBI_TEST_STEPS=" + step,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
		if err != nil {
			t.Fatal(err)
		}
		var recs []callRec
		r.ExecStep = func(_ string, extraEnv []string, _ io.Writer, argv []string) int {
			recs = append(recs, callRec{env: slices.Clone(extraEnv), argv: slices.Clone(argv)})
			return 0
		}
		rc := r.RunTier("stage")
		return rc, out.String(), recs
	}

	if err := os.MkdirAll(filepath.Join(repo, "internal", "layout"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", repo, "branch", "base").Run(); err != nil {
		t.Fatal(err)
	}

	// 1. Unrelated file skips layoutcheck-if-touched.
	commit("ui/button.go", "package ui\n")
	rc, out, recs := runWith("layoutcheck-if-touched")
	if rc != 0 || len(recs) != 0 || !strings.Contains(out, "skipped") {
		t.Fatalf("unrelated skip: rc=%d recs=%v\n%s", rc, recs, out)
	}

	// 2. Unconditional layoutcheck runs both ./internal/layout and ./ui with seeds.
	rc, out, recs = runWith("layoutcheck")
	if rc != 0 || len(recs) != 2 {
		t.Fatalf("layoutcheck: rc=%d recs=%v\n%s", rc, recs, out)
	}
	wantSeedEnv := "AMBI_LAYOUT_SEEDS=" + DefaultLayoutCheckSeeds
	if !slices.Contains(recs[0].env, wantSeedEnv) || !slices.Contains(recs[0].argv, "./internal/layout") || !slices.Contains(recs[0].argv, "ambi_layoutcheck") {
		t.Fatalf("layoutcheck[0] = %+v", recs[0])
	}
	if !slices.Contains(recs[1].argv, "./ui") || !slices.Contains(recs[1].argv, "ambi_layoutcheck") {
		t.Fatalf("layoutcheck[1] = %+v", recs[1])
	}

	// 3. internal/layout change runs only ./internal/layout.
	commit("internal/layout/tree.go", "package layout\n")
	rc, out, recs = runWith("layoutcheck-if-touched")
	if rc != 0 || len(recs) != 1 || !slices.Contains(recs[0].argv, "./internal/layout") {
		t.Fatalf("layout-only change: rc=%d recs=%v\n%s", rc, recs, out)
	}

	// 4. ui leaf change runs both ./internal/layout and ./ui.
	commit("ui/build.go", "package ui\n")
	rc, out, recs = runWith("layoutcheck-if-touched")
	if rc != 0 || len(recs) != 2 || !slices.Contains(recs[0].argv, "./internal/layout") || !slices.Contains(recs[1].argv, "./ui") {
		t.Fatalf("ui leaf change: rc=%d recs=%v\n%s", rc, recs, out)
	}
}

// Keep errors import check clean across build tags.
var _ = errors.Is

func TestRunnerMetricsRunsOneGoTestCallWhenTheTreeHasIt(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepoWithMetrics(t)
	marker := filepath.Join(repo, "internal", "cmd", "ambi-test")
	if err := os.MkdirAll(marker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(marker, "gotest.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "ui", "worker.go"), []byte("package ui\nimport \"sync\"\nvar _ sync.Mutex\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "gotest and a concurrent change"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	stateDir := t.TempDir()
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
		"AMBI_TEST_BASE=HEAD~1",
		"AMBI_TEST_STEPS=race-if-touched metrics",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	r.OS = "darwin"
	var recs [][]string
	r.ExecStep = func(_ string, env []string, _ io.Writer, argv []string) int {
		if len(env) != 0 && argv[0] != "scripts/check.sh" {
			t.Errorf("gotest call got step environment %v; the passes carry their own", env)
		}
		recs = append(recs, slices.Clone(argv))
		return 0
	}
	if rc := r.RunTier("stage"); rc != 0 {
		t.Fatalf("rc=%d\n%s", rc, out.String())
	}
	race := []string{"-race", "-count=1", "-tags", "ambi_metrics"}
	want := []string{"scripts/test.sh", "gotest"}
	for i, pass := range [][]string{
		append(slices.Clone(race), "-run", "^(TestUIMetricsSample)$", "./ui"),
		append(slices.Clone(race), "-run", "^(TestGPUMetricsSample)$", "./internal/gpu"),
		append(slices.Clone(race), "./internal/cmd/profile-summary"),
		append(slices.Clone(race), "-run", "^(TestDarwinFeedbackSample|TestLinkFrameSignal)$", "./internal/platform/darwin"),
		append(append([]string{"AMBI_VERIFY_INCREMENTAL=1"}, race...), "-run", "^(TestThreadedRender|TestShutdownSkipsFontSystemClose|TestFallbackToInline|TestAgent|TestHeadlessClose|TestImageSource|TestImageURL|TestDerivedApplicationOwnership)", "./ui"),
		append(append([]string{"AMBI_VERIFY_INCREMENTAL=1"}, race...), "-run", "^TestIncrementalRandomChanges$/^threaded$", "./ui"),
	} {
		if i > 0 {
			want = append(want, "---")
		}
		want = append(want, pass...)
	}
	if len(recs) != 2 || recs[0][0] != "scripts/check.sh" || !slices.Equal(recs[1], want) {
		t.Errorf("calls = %q\nwant check.sh, then %q", recs, want)
	}
	if _, err := parseGoTestPasses(recs[1][2:], nil); err != nil {
		t.Errorf("gotest cannot parse the metrics call: %v", err)
	}
}

func TestLockStatusSubcommandAndOwnerExemption(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires file flock")
	}
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "exclusive.lock")
	baseEnv := []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_LOCK_FILE=" + lockPath,
	}

	// 1. Free lock: stdout "lock: free", exit 0.
	var stdout, stderr bytes.Buffer
	if rc := runCLI([]string{"lock-status"}, baseEnv, dir, &stdout, &stderr); rc != 0 || strings.TrimSpace(stdout.String()) != "lock: free" || stderr.Len() != 0 {
		t.Fatalf("free lock-status = (rc=%d, out=%q, err=%q), want (0, lock: free, empty)", rc, stdout.String(), stderr.String())
	}

	// 2. Unknown flag: exit 1 on stderr.
	stdout.Reset()
	stderr.Reset()
	if rc := runCLI([]string{"lock-status", "-bogus"}, baseEnv, dir, &stdout, &stderr); rc != 1 || stderr.Len() == 0 {
		t.Fatalf("unknown flag = (rc=%d, out=%q, err=%q), want exit 1 with stderr", rc, stdout.String(), stderr.String())
	}

	// 3. Held LOCK_EX: immediate query exits 2 with holder metadata on stdout.
	exLock, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer exLock.Release()
	stdout.Reset()
	stderr.Reset()
	if rc := runCLI([]string{"lock-status"}, baseEnv, dir, &stdout, &stderr); rc != 2 || !strings.Contains(stdout.String(), "lock: held (") || !strings.Contains(stdout.String(), "pid="+strconv.Itoa(os.Getpid())) {
		t.Fatalf("held lock-status = (rc=%d, out=%q, err=%q), want rc=2 with holder meta", rc, stdout.String(), stderr.String())
	}

	// 4. -wait with AMBI_TEST_LOCK_WAIT=0 exits 1 on stderr.
	stdout.Reset()
	stderr.Reset()
	waitZeroEnv := append(slices.Clone(baseEnv), "AMBI_TEST_LOCK_WAIT=0")
	if rc := runCLI([]string{"lock-status", "-wait"}, waitZeroEnv, dir, &stdout, &stderr); rc != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "exclusive lock") {
		t.Fatalf("wait=0 held lock-status = (rc=%d, out=%q, err=%q), want rc=1 on stderr", rc, stdout.String(), stderr.String())
	}

	// 5. --wait with matching _AMBI_TEST_EXCLUSIVE_OWNER_PID exempts holder and prints lock: free.
	stdout.Reset()
	stderr.Reset()
	ownerEnv := append(slices.Clone(waitZeroEnv), exclusiveOwnerPIDEnv+"="+strconv.Itoa(os.Getpid()))
	if rc := runCLI([]string{"lock-status", "--wait"}, ownerEnv, dir, &stdout, &stderr); rc != 0 || strings.TrimSpace(stdout.String()) != "lock: free" {
		t.Fatalf("owner-exempt lock-status --wait = (rc=%d, out=%q, err=%q), want (0, lock: free)", rc, stdout.String(), stderr.String())
	}

	// 6. Release during wait: waits on stderr and prints lock: free on stdout with exit 0.
	exLock.Release()
	relLockPath := filepath.Join(dir, "release.lock")
	helper := startControlledLockHelper(t, relLockPath, "exclusive", "bench")
	stdout.Reset()
	stderrTrigger := newTriggerWriter("lock: waiting for active lock", helper.release)
	waitEnv := []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_LOCK_FILE=" + relLockPath,
		"AMBI_TEST_LOCK_WAIT=15s",
	}
	if rc := runCLI([]string{"lock-status", "-wait"}, waitEnv, dir, &stdout, stderrTrigger); rc != 0 || strings.TrimSpace(stdout.String()) != "lock: free" || !stderrTrigger.Triggered() {
		t.Fatalf("wait-for-release lock-status = (rc=%d, out=%q, err=%q, triggered=%v), want rc=0 with wait log on stderr", rc, stdout.String(), stderrTrigger.String(), stderrTrigger.Triggered())
	}
	if err := helper.wait(); err != nil {
		t.Fatalf("controlled lock helper exited with error: %v", err)
	}
}

func TestHoldExclusiveLockInjectsOwnerPIDIntoChildProcess(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix shell script")
	}
	repo := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	lockPath := filepath.Join(stateDir, "exclusive.lock")
	outFile := filepath.Join(stateDir, "owner-pid.txt")
	scriptsDir := filepath.Join(repo, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s' \"${_AMBI_TEST_EXCLUSIVE_OWNER_PID:-}\" >" + outFile + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "profile-selfcheck.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"PATH=" + os.Getenv("PATH"),
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + lockPath,
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_STEPS=profile-overhead",
	})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(cfg.CleanEnv, func(kv string) bool { return strings.HasPrefix(kv, exclusiveOwnerPIDEnv+"=") }) {
		t.Fatalf("Config.CleanEnv must not contain %s", exclusiveOwnerPIDEnv)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	if rc := r.RunTier("stage"); rc != 0 {
		t.Fatalf("profile-overhead rc=%d\n%s", rc, out.String())
	}
	got, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("child %s = %q, want %d", exclusiveOwnerPIDEnv, string(got), os.Getpid())
	}
}
