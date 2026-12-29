package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseGoTestArgs(t *testing.T) {
	t.Parallel()
	a, err := parseGoTestArgs([]string{"-race", "-timeout", "20m", "-tags=ambi_metrics", "-run=.*", "./ui/...", "./chart/..."})
	if err != nil {
		t.Fatal(err)
	}
	if !a.race || a.timeout != 20*time.Minute || a.tags != "ambi_metrics" || a.run != ".*" {
		t.Errorf("parsed %+v", a)
	}
	if want := []string{"-race", "-timeout", "20m", "-tags=ambi_metrics", "-run=.*"}; !slices.Equal(a.flags, want) {
		t.Errorf("flags = %q, want %q", a.flags, want)
	}
	if want := []string{"./ui/...", "./chart/..."}; !slices.Equal(a.patterns, want) {
		t.Errorf("patterns = %q, want %q", a.patterns, want)
	}

	a, err = parseGoTestArgs([]string{"./..."})
	if err != nil || a.timeout != defaultGoTestTimeout || len(a.flags) != 0 {
		t.Errorf("defaults: %+v, %v", a, err)
	}
	if a, err := parseGoTestArgs([]string{"-count=1", "-run", "X", "./ui"}); err != nil || a.count != "1" || !slices.Equal(a.otherFlags, []string{"-count=1"}) {
		t.Errorf("-count: %+v, %v", a, err)
	}
	for _, bad := range [][]string{{"-v", "./..."}, {"-count=0", "./..."}, {"-timeout"}, {"-race=1"}, {"-timeout", "soon"}} {
		if _, err := parseGoTestArgs(bad); err == nil {
			t.Errorf("parseGoTestArgs(%q) accepted", bad)
		}
	}
}

func TestResolveShardCount(t *testing.T) {
	t.Parallel()
	const gib = 1 << 30
	for _, tc := range []struct {
		raw    string
		cpus   int
		mem    uint64
		race   bool
		want   int
		wantOK bool
	}{
		{"auto", 18, 64 * gib, true, 4, true},
		{"", 18, 64 * gib, false, 4, true},
		{"auto", 8, 64 * gib, true, 2, true},
		{"auto", 18, 16 * gib, true, 1, true}, // 4 GiB for race processes: one process
		{"auto", 18, 16 * gib, false, 3, true},
		{"auto", 2, 0, false, 1, true},
		{"1", 18, 64 * gib, true, 1, true},
		{"6", 2, 0, true, 6, true},
		{"0", 18, 0, false, 0, false},
		{"-2", 18, 0, false, 0, false},
		{"2x", 18, 0, false, 0, false},
	} {
		got, err := resolveShardCount(tc.raw, tc.cpus, tc.mem, tc.race)
		if (err == nil) != tc.wantOK || got != tc.want {
			t.Errorf("resolveShardCount(%q, %d, %d GiB, race=%v) = %d, %v; want %d (ok=%v)", tc.raw, tc.cpus, tc.mem/gib, tc.race, got, err, tc.want, tc.wantOK)
		}
	}
}

func TestPlanShardsLPTBalancesAndSeparatesParallelTests(t *testing.T) {
	t.Parallel()
	set := shardTestSet{
		Tests:    []string{"TestA", "TestB", "TestC", "TestD", "TestE", "TestNew", "TestRandom"},
		Examples: []string{"ExampleX"},
		Parallel: map[string]bool{"TestRandom": true},
	}
	hist := &durationHistory{Tests: map[string]float64{
		"TestA": 10, "TestB": 6, "TestC": 5, "TestD": 4, "TestE": 1, "ExampleX": 0.5, "TestRandom": 100,
	}, Parallel: []string{"TestGone"}}
	p := planShards("pkg", "ui-race", set, 2, hist)
	if p.Method != "lpt" {
		t.Errorf("method = %s, want lpt", p.Method)
	}
	if !slices.Equal(p.Lane, []string{"TestRandom"}) {
		t.Errorf("lane = %q", p.Lane)
	}
	// LPT order A10 B6 C5 TestNew5 (the median) D4 E1 X0.5: {A, TestNew, E}=16, {B, C, D, X}=15.5.
	want := [][]string{{"TestA", "TestE", "TestNew"}, {"ExampleX", "TestB", "TestC", "TestD"}}
	if len(p.Shards) != 2 || !slices.Equal(p.Shards[0], want[0]) || !slices.Equal(p.Shards[1], want[1]) {
		t.Errorf("shards = %q, want %q", p.Shards, want)
	}
	if !slices.Equal(p.Predicted, []float64{16, 15.5}) {
		t.Errorf("predicted = %v", p.Predicted)
	}
	again := planShards("pkg", "ui-race", set, 2, hist)
	if !slices.EqualFunc(p.Shards, again.Shards, slices.Equal) {
		t.Errorf("plan is not deterministic: %q then %q", p.Shards, again.Shards)
	}
}

func TestPlanShardsHashCoversEveryNameOnce(t *testing.T) {
	t.Parallel()
	var tests []string
	for i := range 200 {
		tests = append(tests, "Test"+strings.Repeat("x", i%7)+string(rune('A'+i%26))+strings.Repeat("y", i/26))
	}
	slices.Sort(tests)
	tests = slices.Compact(tests)
	set := shardTestSet{Tests: tests, Examples: []string{"ExampleA"}, Parallel: map[string]bool{tests[3]: true}}
	p := planShards("pkg", "ui", set, 4, nil)
	if p.Method != "hash" || len(p.Shards) != 4 || p.Predicted != nil {
		t.Errorf("method %s, %d shards, predicted %v", p.Method, len(p.Shards), p.Predicted)
	}
	got := p.names()
	slices.Sort(got)
	want := append(slices.Clone(tests), "ExampleA")
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("plan covers %d names, want %d", len(got), len(want))
	}
	for i, s := range p.Shards {
		if len(s) == 0 {
			t.Errorf("shard %d is empty", i)
		}
	}
}

func TestMergeDurationHistoryKeepsPlanThroughNoise(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 21, 0, 0, 0, time.UTC)
	old := &durationHistory{Version: shardPlanVersion, Package: "p", Variant: "v", Tests: map[string]float64{"TestA": 10, "TestB": 10}, Parallel: []string{"TestP"}, TestFileCount: 16}
	if got, changed := mergeDurationHistory(old, "p", "v", map[string]float64{"TestA": 12, "TestB": 12}, []string{"TestP"}, 0, 16, now); changed || got != old {
		t.Errorf("20%% drift replaced the history")
	}
	if got, changed := mergeDurationHistory(old, "p", "v", map[string]float64{"TestA": 14, "TestB": 12}, []string{"TestP"}, 0, 16, now); !changed || got.Tests["TestA"] != 14 {
		t.Errorf("30%% drift kept the history")
	}
	if _, changed := mergeDurationHistory(old, "p", "v", map[string]float64{"TestA": 10, "TestC": 10}, []string{"TestP"}, 0, 16, now); !changed {
		t.Errorf("a changed test set kept the history")
	}
	if _, changed := mergeDurationHistory(old, "p", "v", map[string]float64{"TestA": 10, "TestB": 10}, nil, 0, 16, now); !changed {
		t.Errorf("a changed parallel set kept the history")
	}
	if got, changed := mergeDurationHistory(old, "p", "v", old.Tests, old.Parallel, 0, 20, now); !changed || got.TestFileCount != 20 {
		t.Errorf("25%% test file growth kept the old history: changed=%v count=%d", changed, got.TestFileCount)
	}
	legacy := *old
	legacy.TestFileCount = 0
	if got, changed := mergeDurationHistory(&legacy, "p", "v", old.Tests, old.Parallel, 0, 16, now); !changed || got.TestFileCount != 16 {
		t.Errorf("legacy history without test_file_count did not refresh: changed=%v count=%d", changed, got.TestFileCount)
	}
	got, changed := mergeDurationHistory(nil, "p", "v", map[string]float64{"TestA": 1}, []string{"TestQ", "TestP"}, 2<<30, 16, now)
	if !changed || got.Version != shardPlanVersion || !slices.Equal(got.Parallel, []string{"TestP", "TestQ"}) || got.Updated != "2026-12-06T21:00:00Z" || got.PeakRSS != 2<<30 || got.TestFileCount != 16 {
		t.Errorf("first history = %+v", got)
	}
	withRSS := *old
	withRSS.PeakRSS = 1 << 30
	if _, changed := mergeDurationHistory(&withRSS, "p", "v", old.Tests, old.Parallel, 1<<30+1<<28, 16, now); changed {
		t.Errorf("a peak memory 25%% higher replaced the history")
	}
	if h, changed := mergeDurationHistory(&withRSS, "p", "v", old.Tests, old.Parallel, 2<<30, 16, now); !changed || h.PeakRSS != 2<<30 {
		t.Errorf("a doubled peak memory kept the history")
	}

	path := durationHistoryPath(t.TempDir(), "v")
	if err := writeDurationHistory(path, got); err != nil {
		t.Fatal(err)
	}
	if h, err := loadDurationHistory(path, "p", "v"); err != nil || h == nil || h.Tests["TestA"] != 1 {
		t.Errorf("load = %+v, %v", h, err)
	}
	if h, err := loadDurationHistory(path, "p", "other"); err != nil || h != nil {
		t.Errorf("another variant loaded %+v, %v", h, err)
	}
}

func TestReadShardPlanRejectsAPlanForAnotherBuild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	set := shardTestSet{Tests: []string{"TestA", "TestB"}, Examples: []string{"ExampleA"}}
	write := func(p shardPlan) string {
		data, _ := json.Marshal(p)
		path := filepath.Join(dir, "plan.json")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	good := shardPlan{Version: shardPlanVersion, Package: "p", Variant: "v", Method: "lpt", Shards: [][]string{{"TestA"}, {"ExampleA"}}, Lane: []string{"TestB"}}
	p, err := readShardPlan(write(good), "p", "v", set)
	if err != nil || p.Method != "replay" {
		t.Fatalf("good plan: %+v, %v", p, err)
	}
	missing := good
	missing.Lane = nil
	if _, err := readShardPlan(write(missing), "p", "v", set); err == nil || !strings.Contains(err.Error(), "TestB") {
		t.Errorf("a plan without TestB: %v", err)
	}
	duplicate := good
	duplicate.Exclusive = []string{"TestB"}
	if _, err := readShardPlan(write(duplicate), "p", "v", set); err == nil || !strings.Contains(err.Error(), "TestB") {
		t.Errorf("a plan assigning TestB twice: %v", err)
	}
	if _, err := readShardPlan(write(good), "p", "v-race", set); err == nil {
		t.Errorf("a plan for another variant was accepted")
	}
}

func TestParseTestListAndScanTestSources(t *testing.T) {
	t.Parallel()
	tests, examples := parseTestList("TestB\nBenchmarkX\nExampleY\nTestA\nFuzzZ\ninit: some log line\nok  \tpkg\t0.1s\n\n")
	if !slices.Equal(tests, []string{"FuzzZ", "TestA", "TestB"}) || !slices.Equal(examples, []string{"ExampleY"}) {
		t.Errorf("tests %q, examples %q", tests, examples)
	}

	parallel, runnable, err := scanTestSources(filepath.Join("testdata", "gotest", "big"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"TestParallelA": true, "TestParallelB": true}; !mapsEqual(parallel, want) {
		t.Errorf("parallel = %v, want %v", parallel, want)
	}
	if want := map[string]bool{"ExampleAdd": true}; !mapsEqual(runnable, want) {
		t.Errorf("runnable = %v, want %v", runnable, want)
	}
}

func mapsEqual(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestEvaluateShard(t *testing.T) {
	t.Parallel()
	spec := shardSpec{label: "shard 1", names: []string{"TestA", "TestB", "ExampleQuiet"}, expected: []string{"TestA", "TestB"}}
	newResult := func(exit int, status map[string]string) *shardResult {
		return &shardResult{spec: spec, exitCode: exit, status: status}
	}
	for _, tc := range []struct {
		name string
		r    *shardResult
		want shardVerdict
	}{
		{"pass", newResult(0, map[string]string{"TestA": "pass", "TestB": "skip"}), shardVerdict{}},
		{"fail", newResult(1, map[string]string{"TestA": "fail", "TestB": "pass"}), shardVerdict{failed: []string{"TestA"}}},
		{"crash", newResult(2, map[string]string{"TestA": "pass"}), shardVerdict{notRun: []string{"TestB"}, problem: "exit status 2"}},
		{"empty match", newResult(0, map[string]string{}), shardVerdict{notRun: []string{"TestA", "TestB"}}},
		{"race at exit", newResult(66, map[string]string{"TestA": "pass", "TestB": "pass"}), shardVerdict{problem: "exit status 66"}},
		{"unexpected", newResult(0, map[string]string{"TestA": "pass", "TestB": "pass", "TestZ": "pass"}), shardVerdict{unexpected: []string{"TestZ"}}},
		{"killed", &shardResult{spec: spec, killed: true, exitCode: -1, status: map[string]string{"TestA": "pass"}}, shardVerdict{notRun: []string{"TestB"}, problem: "still running after -test.timeout and the kill grace; stopped"}},
	} {
		got := evaluateShard(tc.r)
		if !slices.Equal(got.failed, tc.want.failed) || !slices.Equal(got.notRun, tc.want.notRun) ||
			!slices.Equal(got.unexpected, tc.want.unexpected) || got.problem != tc.want.problem {
			t.Errorf("%s: verdict %+v, want %+v", tc.name, got, tc.want)
		}
		if got.ok() != (tc.name == "pass") {
			t.Errorf("%s: ok() = %v", tc.name, got.ok())
		}
	}
}

func TestHeavyProcREMatchesShardProcesses(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{
		"/var/folders/q/T/ambi-shard-123/ui.test -test.v=test2json -test.paniconexit0 -test.timeout=20m0s -test.run=^(TestA|TestB)$",
		`C:\Temp\ambi-shard-1\ui.test.exe -test.v=test2json -test.run=^(TestA)$`,
	} {
		if !heavyProcRE.MatchString(cmd) {
			t.Errorf("heavyProcRE should match %q", cmd)
		}
	}
	for _, cmd := range []string{
		"/usr/local/go/pkg/tool/darwin_arm64/test2json -t -p github.com/linuxsong/ambi/ui",
		"vim notes.test",
	} {
		if heavyProcRE.MatchString(cmd) {
			t.Errorf("heavyProcRE should not match %q", cmd)
		}
	}
}

// runFixture runs gotest on the fixture module with big sharded.
func runFixture(t *testing.T, mode string, shards int, stateDir, logDir, planFile string, args ...string) (int, string) {
	t.Helper()
	return runFixtureEnv(t, []string{"GOTEST_FIXTURE=" + mode}, shards, stateDir, logDir, planFile, args...)
}

// runFixtureEnv is runFixture with more environment.
func runFixtureEnv(t *testing.T, env []string, shards int, stateDir, logDir, planFile string, args ...string) (int, string) {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("testdata", "gotest"))
	if err != nil {
		t.Fatal(err)
	}
	base := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, sharedPhaseEnv+"=") })
	passes, err := parseGoTestPasses(args, append(append(base, env...), "GOWORK=off", "GOFLAGS="))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range passes {
		p.shards = shards
	}
	var out bytes.Buffer
	g := &goTester{
		passes:     passes,
		repoDir:    repo,
		stateDir:   stateDir,
		keepLogDir: logDir,
		shardPkgs:  []string{"fixture/big"},
		exclPkg:    "fixture/testexcl",
		maxProcs:   4,
		out:        &lockedWriter{w: &out},
		now:        time.Now,
	}
	if planFile != "" {
		if g.replay, err = loadShardPlanFile(planFile); err != nil {
			t.Fatal(err)
		}
		g.replayPath = planFile
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return g.run(ctx), out.String()
}

func TestGoTestShardsFixturePassesAndRecordsDurations(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the fixture")
	}
	stateDir, logDir := t.TempDir(), t.TempDir()
	rc, out := runFixture(t, "", 2, stateDir, logDir, "", "-timeout", "60s", "./...")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, out)
	}
	for _, want := range []string{"ok  \tfixture/big\t", "(shards=2)", "ok  \tfixture/small\t", "(hash plan)", "a lane of 2 parallel tests"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	h, err := loadDurationHistory(durationHistoryPath(stateDir, "big"), "fixture/big", "big")
	if err != nil || h == nil {
		t.Fatalf("history: %v, %v", h, err)
	}
	if _, ok := h.Tests["ExampleAdd"]; !ok || len(h.Tests) != 15 || !slices.Equal(h.Parallel, []string{"TestParallelA", "TestParallelB"}) {
		t.Errorf("history = %+v", h)
	}
	planPath := filepath.Join(logDir, "big", "plan.json")
	if _, err := os.Stat(planPath); err != nil {
		t.Fatal(err)
	}

	rc, out = runFixture(t, "", 2, stateDir, logDir, "", "-timeout", "60s", "./big")
	if rc != 0 || !strings.Contains(out, "(lpt plan)") || strings.Contains(out, "fixture/small") {
		t.Errorf("second run rc = %d:\n%s", rc, out)
	}
	rc, out = runFixture(t, "", 2, stateDir, logDir, planPath, "-count=2", "-timeout", "60s", "./big")
	if rc != 0 || !strings.Contains(out, "(replay plan)") {
		t.Errorf("replay rc = %d:\n%s", rc, out)
	}
	rc, out = runFixture(t, "", 1, stateDir, logDir, "", "-timeout", "60s", "./...")
	if rc != 0 || strings.Contains(out, "shards=") || !strings.Contains(out, "ok  \tfixture/big\t") {
		t.Errorf("AMBI_TEST_GO_SHARDS=1 rc = %d:\n%s", rc, out)
	}
}

func TestGoTestShardsFixtureRunsPassesTogether(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the fixture")
	}
	stateDir, logDir := t.TempDir(), t.TempDir()
	rc, out := runFixture(t, "", 2, stateDir, logDir, "",
		"-timeout", "60s", "./...", "---", "AMBI_VERIFY_INCREMENTAL=1", "-run=.*", "./big", "---", "-race", "-timeout", "60s", "./big")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, out)
	}
	// Each pass prints its lines together, in pass order.
	first := strings.Index(out, "gotest: big: ")
	second := strings.Index(out, "gotest: big-verify: ")
	third := strings.Index(out, "gotest: big-race: ")
	if first < 0 || second < first || third < second || strings.Count(out, "ok  \tfixture/big\t") != 3 {
		t.Errorf("passes out of order or missing:\n%s", out)
	}
	for _, v := range []string{"big", "big-verify", "big-race"} {
		if _, err := os.Stat(durationHistoryPath(stateDir, v)); err != nil {
			t.Errorf("no history for %s: %v", v, err)
		}
	}

	rc, out = runFixture(t, "fail", 2, t.TempDir(), "", "", "-timeout", "60s", "./big", "---", "AMBI_VERIFY_INCREMENTAL=1", "-timeout", "60s", "./big")
	if rc != 1 || !strings.Contains(out, "rerun: AMBI_VERIFY_INCREMENTAL=1 go test -run '^TestFail$' ./big") {
		t.Errorf("fail rc = %d:\n%s", rc, out)
	}

	// AMBI_TEST_GO_SHARDS=1 runs the passes one after another and stops at
	// the first failure, as check.sh did.
	rc, out = runFixture(t, "fail", 1, t.TempDir(), "", "", "-timeout", "60s", "./big", "---", "-timeout", "60s", "./small")
	if rc != 1 || strings.Contains(out, "fixture/small") {
		t.Errorf("unsharded rc = %d:\n%s", rc, out)
	}
}

func TestParseGoTestPasses(t *testing.T) {
	t.Parallel()
	passes, err := parseGoTestPasses([]string{"-race", "./...", "---", "AMBI_VERIFY_INCREMENTAL=1", "X=1", "-run=.*", "./ui/...", "---", "AMBI_VERIFY_INCREMENTAL=0", "-tags", "t", "./ui"},
		[]string{"HOME=/h", "AMBI_VERIFY_INCREMENTAL=1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(passes) != 3 {
		t.Fatalf("%d passes", len(passes))
	}
	if !passes[0].args.race || passes[0].assign != nil || !passes[0].verify {
		t.Errorf("pass 1 = %+v", passes[0])
	}
	if !slices.Equal(passes[1].assign, []string{"AMBI_VERIFY_INCREMENTAL=1", "X=1"}) || passes[1].args.run != ".*" || !slices.Equal(passes[1].args.patterns, []string{"./ui/..."}) {
		t.Errorf("pass 2 = %+v", passes[1])
	}
	if passes[2].verify || passes[2].args.tags != "t" || parseEnvSlice(passes[2].env)["HOME"] != "/h" {
		t.Errorf("pass 3 = %+v", passes[2])
	}
	if _, err := parseGoTestPasses([]string{"./...", "---", "-shuffle=on"}, nil); err == nil || !strings.Contains(err.Error(), "pass 2") {
		t.Errorf("bad second pass: %v", err)
	}
}

func TestParseShardSlice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw       string
		wantIdx   int
		wantTotal int
		wantOK    bool
	}{
		{"", 0, 0, true},
		{"  ", 0, 0, true},
		{"1/1", 1, 1, true},
		{"1/4", 1, 4, true},
		{"4/4", 4, 4, true},
		{"0/4", 0, 0, false},
		{"5/4", 0, 0, false},
		{"1/0", 0, 0, false},
		{"-1/4", 0, 0, false},
		{"1/4/2", 0, 0, false},
		{"a/b", 0, 0, false},
		{"1", 0, 0, false},
		{"01/4", 0, 0, false},
	} {
		got, err := parseShardSlice(tc.raw)
		if (err == nil) != tc.wantOK || got.index != tc.wantIdx || got.total != tc.wantTotal {
			t.Errorf("parseShardSlice(%q) = (%+v, %v), want (%d/%d, ok=%v)", tc.raw, got, err, tc.wantIdx, tc.wantTotal, tc.wantOK)
		}
	}
}

func TestSliceTestSetPartitionCompleteAndDisjoint(t *testing.T) {
	t.Parallel()
	tests := make([]string, 37)
	for i := range tests {
		tests[i] = fmt.Sprintf("TestCase%02d", i)
	}
	examples := []string{"ExampleAlpha", "ExampleBeta", "ExampleGamma", "ExampleDelta"}
	set := shardTestSet{
		Tests:     tests,
		Examples:  examples,
		Runnable:  map[string]bool{"ExampleAlpha": true, "ExampleGamma": true},
		Parallel:  map[string]bool{"TestCase03": true, "TestCase17": true, "TestCase29": true},
		Exclusive: map[string]bool{"TestCase05": true, "TestCase31": true},
	}
	for _, total := range []int{1, 2, 3, 4, 7} {
		seenTests := map[string]int{}
		seenExamples := map[string]int{}
		seenRunnable := map[string]int{}
		seenParallel := map[string]int{}
		seenExclusive := map[string]int{}
		for idx := 1; idx <= total; idx++ {
			part := sliceTestSet(set, shardSlice{index: idx, total: total})
			for _, n := range part.Tests {
				seenTests[n]++
			}
			for _, e := range part.Examples {
				seenExamples[e]++
			}
			for n := range part.Runnable {
				seenRunnable[n]++
			}
			for n := range part.Parallel {
				seenParallel[n]++
			}
			for n := range part.Exclusive {
				seenExclusive[n]++
			}
		}
		if len(seenTests) != len(set.Tests) {
			t.Fatalf("total=%d: covered %d tests, want %d", total, len(seenTests), len(set.Tests))
		}
		for _, n := range set.Tests {
			if seenTests[n] != 1 {
				t.Errorf("total=%d: test %s seen %d times, want 1", total, n, seenTests[n])
			}
		}
		if len(seenExamples) != len(set.Examples) {
			t.Fatalf("total=%d: covered %d examples, want %d", total, len(seenExamples), len(set.Examples))
		}
		for _, e := range set.Examples {
			if seenExamples[e] != 1 {
				t.Errorf("total=%d: example %s seen %d times, want 1", total, e, seenExamples[e])
			}
		}
		for name, wantMap := range map[string]map[string]bool{
			"runnable":  set.Runnable,
			"parallel":  set.Parallel,
			"exclusive": set.Exclusive,
		} {
			gotMap := map[string]map[string]int{"runnable": seenRunnable, "parallel": seenParallel, "exclusive": seenExclusive}[name]
			if len(gotMap) != len(wantMap) {
				t.Errorf("total=%d: %s covered %d, want %d", total, name, len(gotMap), len(wantMap))
			}
			for k := range wantMap {
				if gotMap[k] != 1 {
					t.Errorf("total=%d: %s %s seen %d times, want 1", total, name, k, gotMap[k])
				}
			}
		}
	}
}

func TestGoTestShardSliceEndToEnd(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the fixture")
	}
	repo, err := filepath.Abs(filepath.Join("testdata", "gotest"))
	if err != nil {
		t.Fatal(err)
	}
	base := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, sharedPhaseEnv+"=") })
	stateDir := t.TempDir()
	// Run all 3 slices of the fixture with shards=1 (simulating a 4-core CI host)
	// and verify every slice passes, does not write partial duration history,
	// and unsharded packages run only in slice 1/3.
	for idx := 1; idx <= 3; idx++ {
		sl := fmt.Sprintf("%d/3", idx)
		logDir := t.TempDir()
		rawEnv := append(slices.Clone(base),
			"GOWORK=off",
			"GOFLAGS=",
			"AMBI_TEST_GO_SHARDS=1",
			"AMBI_TEST_STATE_DIR="+stateDir,
			"AMBI_TEST_SHARD_SLICE="+sl,
			gotestLogDirEnv+"="+logDir,
		)
		passes, err := parseGoTestPasses([]string{"-timeout", "60s", "./..."}, rawEnv)
		if err != nil {
			t.Fatal(err)
		}
		passes[0].shards = 1
		var out bytes.Buffer
		g := &goTester{
			passes:     passes,
			repoDir:    repo,
			stateDir:   stateDir,
			keepLogDir: logDir,
			slice:      shardSlice{index: idx, total: 3},
			shardPkgs:  []string{"fixture/big"},
			exclPkg:    "fixture/testexcl",
			memBudget:  0,
			maxProcs:   2,
			out:        &lockedWriter{w: &out},
			now:        time.Now,
		}
		if rc := g.run(t.Context()); rc != 0 {
			t.Fatalf("slice %s rc = %d:\n%s", sl, rc, out.String())
		}
		if !strings.Contains(out.String(), "[slice "+sl+"]") && !strings.Contains(out.String(), "[no tests in slice "+sl+"]") {
			t.Errorf("slice %s output missing slice marker:\n%s", sl, out.String())
		}
		hasSmall := strings.Contains(out.String(), "fixture/small")
		if idx == 1 && !hasSmall {
			t.Errorf("slice 1/3 should run unsharded fixture/small:\n%s", out.String())
		}
		if idx > 1 && hasSmall {
			t.Errorf("slice %s should skip unsharded fixture/small:\n%s", sl, out.String())
		}
	}
	if _, err := os.Stat(durationHistoryPath(stateDir, "big")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sliced runs must not write partial duration history, stat err = %v", err)
	}
	// Reject invalid slice and slice + replay plan combination.
	cfg, err := LoadConfig(DefaultManifest(), []string{"AMBI_TEST_SHARD_SLICE=5/4"})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if rc := runGoTestCommand([]string{"./big"}, []string{"AMBI_TEST_SHARD_SLICE=5/4"}, repo, cfg, &stdout, &stderr); rc != 2 {
		t.Errorf("invalid slice rc = %d, want 2 (stderr=%q)", rc, stderr.String())
	}
	cfgBoth, err := LoadConfig(DefaultManifest(), []string{"AMBI_TEST_SHARD_SLICE=1/2", "AMBI_TEST_SHARD_PLAN=/tmp/nonexistent.json"})
	if err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if rc := runGoTestCommand([]string{"./big"}, []string{"AMBI_TEST_SHARD_SLICE=1/2"}, repo, cfgBoth, &stdout, &stderr); rc != 2 || !strings.Contains(stderr.String(), "mutually exclusive") {
		t.Errorf("slice+plan rc = %d, want 2 (stderr=%q)", rc, stderr.String())
	}
}

func TestShardPoolRespectsLimitsAndPriority(t *testing.T) {
	t.Parallel()
	const gib = 1 << 30
	// Job i has priority i. Each batch is the set of jobs that start while
	// the batch before it is released; nothing else may start meanwhile.
	for _, tc := range []struct {
		name     string
		budget   uint64
		maxProcs int
		weights  []uint64
		batches  [][]int
	}{
		{"processes", 0, 2, []uint64{gib, gib, gib, gib, gib}, [][]int{{3, 4}, {1, 2}, {0}}},
		{"memory", 3 * gib, 10, []uint64{2 * gib, 2 * gib, gib, gib, gib}, [][]int{{2, 3, 4}, {1}, {0}}},
		{"oversized runs alone", gib, 10, []uint64{4 * gib, 4 * gib}, [][]int{{1}, {0}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := newShardPool(tc.budget, tc.maxProcs)
			started := make(chan int, len(tc.weights))
			release := make([]chan struct{}, len(tc.weights))
			for i, w := range tc.weights {
				release[i] = make(chan struct{})
				pool.submit(poolJob{priority: float64(i), weight: w, run: func() {
					started <- i
					<-release[i]
				}})
			}
			pool.close()
			done := make(chan struct{})
			go func() {
				pool.run()
				close(done)
			}()
			for b, batch := range tc.batches {
				var got []int
				for range batch {
					select {
					case i := <-started:
						got = append(got, i)
					case <-time.After(5 * time.Second):
						t.Fatalf("batch %d: started %v, want %v", b+1, got, batch)
					}
				}
				select {
				case i := <-started:
					t.Fatalf("batch %d: job %d started beyond the limits with %v", b+1, i, got)
				case <-time.After(50 * time.Millisecond):
				}
				slices.Sort(got)
				if !slices.Equal(got, batch) {
					t.Fatalf("batch %d = %v, want %v", b+1, got, batch)
				}
				for _, i := range batch {
					close(release[i])
				}
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("pool did not return after its jobs")
			}
		})
	}
}

func TestGoTestShardsFixtureReportsEveryFailure(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the fixture")
	}
	for _, tc := range []struct {
		mode string
		args []string
		want []string
	}{
		{"fail", []string{"-timeout", "60s", "./big"}, []string{"fixture failure", "rerun: go test -run '^TestFail$' ./big"}},
		{"panic", []string{"-timeout", "60s", "./big"}, []string{"fixture panic", "TestPanic"}},
		{"exit0", []string{"-timeout", "60s", "./big"}, []string{"TestExit0", "os.Exit(0)"}},
		{"timeout", []string{"-timeout", "3s", "./big"}, []string{"TestHang", "test timed out"}},
		{"race", []string{"-race", "-timeout", "60s", "./big"}, []string{"race detected", "rerun: go test -race -run '^TestRace$' ./big"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			rc, out := runFixture(t, tc.mode, 2, t.TempDir(), "", "", tc.args...)
			if rc != 1 {
				t.Errorf("rc = %d, want 1", rc)
			}
			for _, want := range append(tc.want, "FAIL\tfixture/big\t", "(shards=2)") {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
		})
	}
}

func TestScanTestFilesFindsExclusiveDeclarations(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a_test.go", `package p
import (
	"testing"
	"x/testexcl"
)
func TestA(t *testing.T) { testexcl.Exclusive(t) }
func TestNested(t *testing.T) {
	if true {
		testexcl.Exclusive(t)
	}
}
func TestOtherArg(t *testing.T) { testexcl.Exclusive(nil) }
func helper(t *testing.T) { testexcl.Exclusive(t) }
`)
	write("b_test.go", `package p
import (
	"testing"
	tx "x/testexcl"
)
func TestB(tt *testing.T) {
	tt.Helper()
	tx.Exclusive(tt)
}
`)
	write("c_test.go", `package p_test
import (
	"testing"
	. "x/testexcl"
)
func TestC(t *testing.T) { Exclusive(t) }
`)
	write("d_test.go", `package p
import (
	"testing"
	"y/testexcl"
)
func TestD(t *testing.T) { testexcl.Exclusive(t) }
`)
	write("e_test.go", `package p
import (
	"testing"
	"x/testexcl"
)
func TestE(t *testing.T) { testexcl.Exclusive(t) }
`)
	sc, err := scanTestFiles(dir, []string{"a_test.go", "b_test.go", "c_test.go", "d_test.go"}, "x/testexcl")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"TestA": true, "TestB": true, "TestC": true}; !mapsEqual(sc.Exclusive, want) {
		t.Errorf("exclusive = %v, want %v (e_test.go is not in this build)", sc.Exclusive, want)
	}
	if !sc.Tests["TestNested"] || !sc.Tests["TestD"] || sc.Tests["TestE"] || len(sc.Tests) != 6 {
		t.Errorf("tests = %v", sc.Tests)
	}
	if sc, err := scanTestFiles(dir, []string{}, "x/testexcl"); err != nil || len(sc.Tests) != 0 {
		t.Errorf("no files: %v, %v", sc.Tests, err)
	}

	write("f_test.go", `package p
import (
	"testing"
	"x/testexcl"
)
func TestBoth(t *testing.T) {
	t.Parallel()
	testexcl.Exclusive(t)
}
`)
	if _, err := scanTestFiles(dir, []string{"f_test.go"}, "x/testexcl"); err == nil || !strings.Contains(err.Error(), "TestBoth") {
		t.Errorf("parallel and exclusive: %v", err)
	}
}

func TestSplitRunPattern(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"", []string{""}},
		{"^TestA$", []string{"^TestA$"}},
		{"^TestA$/^threaded$", []string{"^TestA$", "^threaded$"}},
		{"A[/]B/C", []string{"A[/]B", "C"}},
		{"(A/B)/C", []string{"(A/B)", "C"}},
		{`A\/B/C`, []string{`A\/B`, "C"}},
	} {
		if got := splitRunPattern(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("splitRunPattern(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMoveExclusiveFromAReplayedPlan(t *testing.T) {
	t.Parallel()
	set := shardTestSet{Tests: []string{"TestA", "TestB", "TestX"}, Exclusive: map[string]bool{"TestX": true}}
	path := filepath.Join(t.TempDir(), "plan.json")
	old := shardPlan{Version: shardPlanVersion, Package: "p", Variant: "v", Shards: [][]string{{"TestA", "TestX"}, {"TestB"}}}
	data, _ := json.Marshal(old)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := readShardPlan(path, "p", "v", set)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Shards[0], []string{"TestA"}) || !slices.Equal(p.Exclusive, []string{"TestX"}) {
		t.Errorf("replayed plan = %+v", p)
	}

	// After removing the declaration, TestX has no shared assignment.
	data, _ = json.Marshal(p)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	set.Exclusive = nil
	if _, err := readShardPlan(path, "p", "v", set); err == nil || !strings.Contains(err.Error(), "TestX") {
		t.Errorf("replay lost a formerly exclusive test: %v", err)
	}
}

func TestFinishShardedChecksDiscoveryAgainstAllResults(t *testing.T) {
	t.Parallel()
	result := func(name string, actions ...string) *shardResult {
		r := &shardResult{
			spec:   shardSpec{names: []string{name}, expected: []string{name}},
			status: map[string]string{}, elapsed: map[string]float64{}, runs: map[string]shardCounts{},
		}
		for _, action := range actions {
			r.record(testEvent{Test: name, Action: action})
		}
		return r
	}
	one := result("TestA", "run", "pass")
	two := result("TestA", "run", "pass", "run", "skip")
	example := result("ExampleA", "run", "pass")
	for _, tc := range []struct {
		name, count string
		results     []*shardResult
		wantOK      bool
	}{
		{"complete", "", []*shardResult{one, example}, true},
		{"missing shard", "", []*shardResult{example}, false},
		{"duplicate shards", "", []*shardResult{one, one, example}, false},
		{"duplicate within shard", "", []*shardResult{two, example}, false},
		{"count repeats tests only", "2", []*shardResult{two, example}, true},
		{"missing repeat", "2", []*shardResult{one, example}, false},
		{"unfinished repeat", "2", []*shardResult{result("TestA", "run", "pass", "run"), example}, false},
		{"unexpected result", "", []*shardResult{one, example, result("TestExtra", "run", "pass")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			sr := &shardedRun{
				pass: &goTestPass{args: goTestArgs{count: tc.count}, out: &out}, start: time.Now(),
				expected: map[string]bool{"TestA": true, "ExampleA": true}, results: tc.results,
				plan: &shardPlan{}, histPath: filepath.Join(t.TempDir(), "history.json"), keepLogs: true,
			}
			g := goTester{now: time.Now}
			if ok := g.finishSharded(t.Context(), sr); ok != tc.wantOK {
				t.Errorf("ok = %v, want %v:\n%s", ok, tc.wantOK, out.String())
			}
			if _, err := os.Stat(sr.histPath); (err == nil) != tc.wantOK {
				t.Errorf("history after run: %v", err)
			}
		})
	}
}

// fixtureStamps reads the stamps the fixture tests wrote: name to start and
// end.
func fixtureStamps(t *testing.T, dir string) map[string][2]int64 {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "stamps"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][2]int64{}
	for line := range strings.Lines(string(data)) {
		var name string
		var start, end int64
		if _, err := fmt.Sscan(line, &name, &start, &end); err != nil {
			t.Fatalf("stamp %q: %v", line, err)
		}
		if _, dup := out[name]; dup {
			t.Errorf("%s ran twice", name)
		}
		out[name] = [2]int64{start, end}
	}
	return out
}

func TestGoTestExclusivePhaseRunsAlone(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the fixture")
	}
	stamps := t.TempDir()
	rc, out := runFixtureEnv(t, []string{"GOTEST_FIXTURE_STAMPS=" + stamps}, 2, t.TempDir(), "", "",
		"-timeout", "60s", "./big", "---", "-timeout", "60s", "./small", "./other")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, out)
	}
	for _, want := range []string{"+ 1 exclusive tests", "big: exclusive phase: 1 tests", "gotest: exclusive phase: go test -p 1 -run '^(TestSame)$' fixture/small fixture/other", "gotest: exclusive phase "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	got := fixtureStamps(t, stamps)
	shared := []string{"big/TestSlowShared", "big/TestParallelA", "big/TestParallelB", "small/TestSlowPlain"}
	exclusive := []string{"big/TestExclBig", "small/TestSame", "other/TestSame"}
	var sharedEnd int64
	for _, n := range shared {
		s, ok := got[n]
		if !ok {
			t.Fatalf("%s did not run: %v", n, got)
		}
		sharedEnd = max(sharedEnd, s[1])
	}
	var spans [][2]int64
	for _, n := range exclusive {
		s, ok := got[n]
		if !ok {
			t.Fatalf("%s did not run (a -skip of the shared phase must not lose it): %v", n, got)
		}
		if s[0] < sharedEnd {
			t.Errorf("%s started %v before the shared phase ended", n, time.Duration(sharedEnd-s[0]))
		}
		spans = append(spans, s)
	}
	slices.SortFunc(spans, func(a, b [2]int64) int { return cmp.Compare(a[0], b[0]) })
	for i := 1; i < len(spans); i++ {
		if spans[i][0] < spans[i-1][1] {
			t.Errorf("exclusive tests overlap: %v", spans)
		}
	}
}

func TestGoTestExclusiveFailuresAndSelfCheck(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the fixture")
	}
	for _, tc := range []struct {
		mode string
		args []string
		want []string
	}{
		{"hidden", []string{"-timeout", "60s", "./big"}, []string{"declares testexcl.Exclusive but ran in the shared phase", "rerun: go test -run '^TestHidden$' ./big"}},
		{"exclfail", []string{"-timeout", "60s", "./big"}, []string{"exclusive fixture failure", "rerun: go test -run '^TestExclBig$' ./big", "FAIL\tfixture/big\t"}},
		{"samefail", []string{"-timeout", "60s", "./small", "./other"}, []string{"plain exclusive fixture failure", "rerun: go test -run '^TestSame$' ./small"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			rc, out := runFixture(t, tc.mode, 2, t.TempDir(), "", "", tc.args...)
			if rc != 1 {
				t.Errorf("rc = %d, want 1", rc)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
		})
	}

	// A -run with a subtest part makes the pass a plain go test; the
	// exclusive phase keeps the subtest part.
	stamps := t.TempDir()
	rc, out := runFixtureEnv(t, []string{"GOTEST_FIXTURE_STAMPS=" + stamps}, 2, t.TempDir(), "", "",
		"-run", "Same|SlowPlain/none", "-timeout", "60s", "./small", "./other")
	if rc != 0 || !strings.Contains(out, "-run '^(TestSame)$/none'") {
		t.Fatalf("rc = %d:\n%s", rc, out)
	}
	if got := fixtureStamps(t, stamps); len(got) != 3 || got["small/TestSame"][0] < got["small/TestSlowPlain"][1] {
		t.Errorf("stamps = %v", got)
	}
}

func TestRunGoTestCommandWaitsOnExclusiveLockAndHonorsOwnerPID(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires file flock")
	}
	repo := initTestGitRepo(t)
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "exclusive.lock")
	exLock, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer exLock.Release()

	baseEnv := []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
		"AMBI_TEST_LOCK_FILE=" + lockPath,
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_GO_SHARDS=1",
	}
	cfg, err := LoadConfig(DefaultManifest(), baseEnv)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if rc := runGoTestCommand([]string{"./nonexistent"}, baseEnv, repo, cfg, &stdout, &stderr); rc != 1 || !strings.Contains(stderr.String(), "exclusive lock") {
		t.Fatalf("blocked gotest = (rc=%d, err=%q), want rc=1 with exclusive lock message", rc, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	ownerEnv := append(slices.Clone(baseEnv), exclusiveOwnerPIDEnv+"="+strconv.Itoa(os.Getpid()))
	if rc := runGoTestCommand([]string{"./nonexistent"}, ownerEnv, repo, cfg, &stdout, &stderr); strings.Contains(stderr.String(), "exclusive lock") {
		t.Fatalf("owner-exempt gotest must bypass lock wait, rc=%d stderr=%q", rc, stderr.String())
	}
}

func TestGoTestSequentialMultiPackageExclusives(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the fixture")
	}
	stamps := t.TempDir()
	rc, out := runFixtureEnv(t, []string{"GOTEST_FIXTURE_STAMPS=" + stamps}, 1, t.TempDir(), "", "",
		"-timeout", "60s", "./small", "./other")
	if rc != 0 {
		t.Fatalf("rc = %d\n%s", rc, out)
	}
	if !strings.Contains(out, "gotest: exclusive phase: go test -p 1 -run '^(TestSame)$' fixture/small fixture/other") {
		t.Fatalf("output missing exclusive phase command:\n%s", out)
	}
	got := fixtureStamps(t, stamps)
	for _, n := range []string{"small/TestSlowPlain", "small/TestSame", "other/TestSame"} {
		if _, ok := got[n]; !ok {
			t.Fatalf("%s did not run: %v", n, got)
		}
	}
	if got["small/TestSame"][0] < got["small/TestSlowPlain"][1] {
		t.Errorf("small/TestSame started before shared phase finished: %v", got)
	}
	if got["other/TestSame"][0] < got["small/TestSlowPlain"][1] {
		t.Errorf("other/TestSame started before shared phase finished: %v", got)
	}

	// Shared-phase failure stops before the exclusive phase.
	failStamps := t.TempDir()
	rc, out = runFixtureEnv(t, []string{"GOTEST_FIXTURE=fail", "GOTEST_FIXTURE_STAMPS=" + failStamps}, 1, t.TempDir(), "", "",
		"-timeout", "60s", "./big", "./small", "./other")
	if rc != 1 {
		t.Fatalf("fail-fast rc = %d, want 1\n%s", rc, out)
	}
	if strings.Contains(out, "gotest: exclusive phase:") {
		t.Fatalf("exclusive phase ran after shared-phase failure:\n%s", out)
	}

	// Multi-package pass without exclusive matches still runs cleanly with sharedEnv.
	rc, out = runFixture(t, "", 1, t.TempDir(), "", "", "-run", "^TestOne$", "-timeout", "60s", "./small", "./other")
	if rc != 0 || !strings.Contains(out, "fixture/small") || !strings.Contains(out, "fixture/other") {
		t.Fatalf("no-exclusive sequential multi-pkg rc = %d:\n%s", rc, out)
	}
}

func TestGoTestReplayWithSingleShardRoutesPrecisely(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the fixture")
	}
	stateDir, logDir := t.TempDir(), t.TempDir()
	rc, out := runFixture(t, "", 2, stateDir, logDir, "", "-timeout", "60s", "./big")
	if rc != 0 {
		t.Fatalf("seed plan rc = %d\n%s", rc, out)
	}
	planPath := filepath.Join(logDir, "big", "plan.json")

	// Matching pass replays even when shards=1.
	rc, out = runFixture(t, "", 1, stateDir, logDir, planPath, "-timeout", "60s", "./big")
	if rc != 0 || !strings.Contains(out, "(replay plan)") {
		t.Fatalf("shards=1 replay rc = %d:\n%s", rc, out)
	}

	// Non-matching variant pass stays plain and reports matched no pass.
	rc, out = runFixture(t, "", 1, stateDir, logDir, planPath, "-race", "-timeout", "60s", "./big")
	if rc != 0 || strings.Contains(out, "(replay plan)") || !strings.Contains(out, "matched no pass") {
		t.Fatalf("shards=1 unmatched replay rc = %d:\n%s", rc, out)
	}

	// Subtest -run with "/" must not bypass !plainOnly guard into sharding.
	rc, out = runFixture(t, "", 1, stateDir, logDir, planPath, "-run", "TestSlowShared/none", "-timeout", "60s", "./big")
	if rc != 0 || !strings.Contains(out, "selects subtests; running go test unsharded") || !strings.Contains(out, "matched no pass") {
		t.Fatalf("shards=1 subtest replay rc = %d:\n%s", rc, out)
	}
}

func TestShouldShardPackage(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	lp := listedPackage{ImportPath: "fixture/big", Dir: filepath.Join(repo, "big")}
	plan := &shardPlan{Package: "fixture/big", Variant: "big"}
	cases := []struct {
		name string
		g    *goTester
		p    *goTestPass
		want bool
	}{
		{
			name: "multi_shard",
			g:    &goTester{repoDir: repo, shardPkgs: []string{"fixture/big"}},
			p:    &goTestPass{shards: 2},
			want: true,
		},
		{
			name: "slice_active",
			g:    &goTester{repoDir: repo, shardPkgs: []string{"fixture/big"}, slice: shardSlice{index: 1, total: 2}},
			p:    &goTestPass{shards: 1},
			want: true,
		},
		{
			name: "single_shard_no_replay",
			g:    &goTester{repoDir: repo, shardPkgs: []string{"fixture/big"}},
			p:    &goTestPass{shards: 1},
			want: false,
		},
		{
			name: "replay_match",
			g:    &goTester{repoDir: repo, shardPkgs: []string{"fixture/big"}, replay: plan},
			p:    &goTestPass{shards: 1},
			want: true,
		},
		{
			name: "replay_variant_mismatch",
			g:    &goTester{repoDir: repo, shardPkgs: []string{"fixture/big"}, replay: plan},
			p:    &goTestPass{shards: 1, args: goTestArgs{race: true}},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.g.shouldShardPackage(tc.p, lp); got != tc.want {
				t.Fatalf("shouldShardPackage() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestShouldAutoShard(t *testing.T) {
	t.Parallel()
	makeFiles := func(n int) []string {
		out := make([]string, n)
		for i := range n {
			out[i] = fmt.Sprintf("f%d_test.go", i)
		}
		return out
	}
	cases := []struct {
		name        string
		files       int
		hist        *durationHistory
		sliceActive bool
		want        bool
	}{
		{"cold_below_threshold", 14, nil, false, false},
		{"cold_at_threshold", 15, nil, false, true},
		{"history_promote_slow", 4, &durationHistory{Tests: map[string]float64{"TestA": 7, "TestB": 5}, TestFileCount: 4}, false, true},
		{"history_demote_fast", 16, &durationHistory{Tests: map[string]float64{"TestA": 4, "TestB": 3}, TestFileCount: 16}, false, false},
		{"history_resample_25pct_growth", 20, &durationHistory{Tests: map[string]float64{"TestA": 2}, TestFileCount: 16}, false, true},
		{"history_no_resample_small_growth", 19, &durationHistory{Tests: map[string]float64{"TestA": 2}, TestFileCount: 16}, false, false},
		{"history_legacy_zero_file_count_resamples", 16, &durationHistory{Tests: map[string]float64{"TestA": 2}, TestFileCount: 0}, false, true},
		{"slice_ignores_slow_history_small_pkg", 4, &durationHistory{Tests: map[string]float64{"TestA": 60}, TestFileCount: 4}, true, false},
		{"slice_uses_cold_file_threshold", 15, &durationHistory{Tests: map[string]float64{"TestA": 1}, TestFileCount: 15}, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lp := listedPackage{ImportPath: "example.com/p", TestGoFiles: makeFiles(tc.files)}
			if got := shouldAutoShard(lp, tc.hist, tc.sliceActive); got != tc.want {
				t.Fatalf("shouldAutoShard(files=%d, slice=%v) = %v, want %v", tc.files, tc.sliceActive, got, tc.want)
			}
		})
	}

	// Verify goTester auto-mode reads history when !slice.active() and ignores it when slice.active().
	stateDir := t.TempDir()
	repo := t.TempDir()
	lp := listedPackage{ImportPath: "example.com/big", Dir: filepath.Join(repo, "big"), TestGoFiles: makeFiles(16)}
	if err := writeDurationHistory(durationHistoryPath(stateDir, "big"), &durationHistory{
		Version: shardPlanVersion, Package: "example.com/big", Variant: "big",
		Tests: map[string]float64{"TestFast": 1.5}, TestFileCount: 16,
	}); err != nil {
		t.Fatal(err)
	}
	g := &goTester{repoDir: repo, stateDir: stateDir}
	if g.shouldShardPackage(&goTestPass{shards: 2}, lp) {
		t.Fatal("auto mode should demote fast 16-file package based on duration history")
	}
	gSlice := &goTester{repoDir: repo, stateDir: stateDir, slice: shardSlice{index: 1, total: 2}}
	if !gSlice.shouldShardPackage(&goTestPass{shards: 1}, lp) {
		t.Fatal("sliced auto mode must ignore fast local history and apply deterministic cold threshold")
	}
}

func TestParseTest2JSONPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		raw    string
		want   string
		wantOK bool
	}{
		{"windows_spaces", "C:\\Program Files\\Go\\pkg\\tool\\windows_amd64\\test2json.exe\r\n", `C:\Program Files\Go\pkg\tool\windows_amd64\test2json.exe`, true},
		{"unix_plain", "/usr/local/go/pkg/tool/darwin_arm64/test2json\n", "/usr/local/go/pkg/tool/darwin_arm64/test2json", true},
		{"empty", "  \r\n", "", false},
		{"multiline_lf", "line1\nline2\n", "", false},
		{"multiline_cr", "line1\rline2\r\n", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseTest2JSONPath([]byte(tc.raw))
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("parseTest2JSONPath(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestConvDrainTimeout(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		ctxErr error
		budget time.Time
		want   time.Duration
	}{
		{"normal_teardown", nil, time.Time{}, shardConvDrainTimeout},
		{"canceled_no_budget", context.Canceled, time.Time{}, shardConvWaitDelay},
		{"budget_plenty", context.Canceled, now.Add(5 * time.Second), shardConvWaitDelay},
		{"budget_tight", context.Canceled, now.Add(1400 * time.Millisecond), 400 * time.Millisecond},
		{"budget_expired", context.Canceled, now.Add(500 * time.Millisecond), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := convDrainTimeout(tc.ctxErr, tc.budget, now); got != tc.want {
				t.Fatalf("convDrainTimeout(%v, %v) = %v, want %v", tc.ctxErr, tc.budget, got, tc.want)
			}
		})
	}
}

func TestRunShardAllowsSlowConverterDrainOnNormalExit(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds and spawns helper subprocesses")
	}
	dir := t.TempDir()
	logDir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	code := `package main
import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)
func main() {
	if strings.Contains(filepath.Base(os.Args[0]), "conv") {
		_, _ = io.Copy(io.Discard, os.Stdin)
		time.Sleep(1300 * time.Millisecond)
		_, _ = io.WriteString(os.Stdout, "{\"Action\":\"pass\",\"Test\":\"TestSlowConv\",\"Elapsed\":0.01}\n")
	}
}
`
	if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	bin := filepath.Join(dir, "slow-shard-bin"+suffix)
	convDir := filepath.Join(dir, "conv with spaces")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	conv := filepath.Join(convDir, "fake-conv"+suffix)
	g := &goTester{repoDir: dir}
	if out, err := g.runCaptured(t.Context(), dir, os.Environ(), true, "go", "build", "-o", bin, src); err != nil {
		t.Fatalf("build helper: %v\n%s", err, out)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conv, data, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := shardRunConfig{
		bin:            bin,
		dir:            dir,
		pkg:            "example/slow",
		env:            os.Environ(),
		timeout:        30 * time.Second,
		test2json:      []string{conv},
		logDir:         logDir,
		cancelDeadline: g.cancelBudgetDeadline,
	}
	res := runShard(t.Context(), cfg, shardSpec{label: "shard 1", file: "slow-drain", names: []string{"TestSlowConv"}, expected: []string{"TestSlowConv"}})
	if v := evaluateShard(res); !v.ok() || res.convErr != nil {
		t.Fatalf("slow converter normal exit failed: convErr=%v verdict=%+v", res.convErr, v)
	}
}

func TestSanitizeDurationAndLoadHistory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   float64
		want float64
	}{
		{math.NaN(), 0},
		{math.Inf(1), 0},
		{math.Inf(-1), 0},
		{-0.5, 0},
		{0, 0},
		{12.5, 12.5},
	} {
		if got := sanitizeDuration(tc.in); got != tc.want {
			t.Errorf("sanitizeDuration(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}

	dir := t.TempDir()
	cases := []struct {
		name    string
		hist    durationHistory
		wantNil bool
	}{
		{
			name:    "plain_duration_only_valid",
			hist:    durationHistory{Version: shardPlanVersion, Package: "p", Variant: "v", PlainDuration: 15.2},
			wantNil: false,
		},
		{
			name:    "demoted_plain_duration_only_valid",
			hist:    durationHistory{Version: shardPlanVersion, Package: "p", Variant: "v", DemotedPlainDuration: 14.0},
			wantNil: false,
		},
		{
			name:    "all_zero_rejected",
			hist:    durationHistory{Version: shardPlanVersion, Package: "p", Variant: "v"},
			wantNil: true,
		},
		{
			name:    "negative_plain_sanitized_and_rejected",
			hist:    durationHistory{Version: shardPlanVersion, Package: "p", Variant: "v", PlainDuration: -3, DemotedPlainDuration: -2},
			wantNil: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(dir, tc.name+".json")
			if err := writeDurationHistory(path, &tc.hist); err != nil {
				t.Fatal(err)
			}
			got, err := loadDurationHistory(path, "p", "v")
			if err != nil {
				t.Fatalf("loadDurationHistory: %v", err)
			}
			if (got == nil) != tc.wantNil {
				t.Fatalf("loadDurationHistory() = %+v, wantNil=%v", got, tc.wantNil)
			}
		})
	}
}

func TestAutoShardAndPlanShardsPlainHistory(t *testing.T) {
	t.Parallel()
	lp := listedPackage{ImportPath: "example.com/small", TestGoFiles: []string{"a_test.go", "b_test.go"}}
	if !shouldAutoShard(lp, &durationHistory{PlainDuration: autoShardDurationThreshold, TestFileCount: 2}, false) {
		t.Fatal("PlainDuration >= threshold must trigger auto-sharding")
	}
	if shouldAutoShard(lp, &durationHistory{PlainDuration: autoShardDurationThreshold - 0.1, TestFileCount: 2}, false) {
		t.Fatal("PlainDuration < threshold must not trigger auto-sharding")
	}
	if shouldAutoShard(lp, &durationHistory{DemotedPlainDuration: 30, TestFileCount: 2}, false) {
		t.Fatal("DemotedPlainDuration alone must not trigger auto-sharding")
	}
	if shouldAutoShard(lp, &durationHistory{PlainDuration: 60, TestFileCount: 2}, true) {
		t.Fatal("sliceActive must ignore PlainDuration")
	}

	set := shardTestSet{Tests: []string{"TestA", "TestB", "TestC"}}
	plan := planShards("example.com/small", "small", set, 2, &durationHistory{PlainDuration: 20})
	if plan.Method != "hash" {
		t.Fatalf("empty Tests history must use hash plan for sampling, got %q", plan.Method)
	}

	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	promoted := &durationHistory{
		Version: shardPlanVersion, Package: "p", Variant: "v",
		Tests: map[string]float64{"TestA": 1}, TestFileCount: 2, PlainDuration: 15.0,
	}
	// Sharded measurement below threshold demotes and captures DemotedPlainDuration while clearing PlainDuration.
	demoted, changed := mergeDurationHistory(promoted, "p", "v", map[string]float64{"TestA": 5.0}, nil, 0, 2, now)
	if !changed || demoted.PlainDuration != 0 || demoted.DemotedPlainDuration != 15.0 {
		t.Fatalf("demote merge = (%+v, changed=%v), want Plain=0 Demoted=15 changed=true", demoted, changed)
	}
	// Repeating below threshold with unchanged DemotedPlainDuration stays stable (no rewrite).
	kept, changed := mergeDurationHistory(demoted, "p", "v", map[string]float64{"TestA": 5.0}, nil, 0, 2, now)
	if changed || kept != demoted {
		t.Fatalf("steady demoted merge should not rewrite: (%+v, changed=%v)", kept, changed)
	}
	// Rising back >= threshold clears stale DemotedPlainDuration and forces rewrite.
	repromoted, changed := mergeDurationHistory(demoted, "p", "v", map[string]float64{"TestA": 12.5}, nil, 0, 2, now)
	if !changed || repromoted.DemotedPlainDuration != 0 || repromoted.PlainDuration != 0 {
		t.Fatalf("steady sharded merge should clear DemotedPlainDuration: (%+v, changed=%v)", repromoted, changed)
	}
	// Direct promotion that measures >= threshold clears PlainDuration immediately.
	cleared, changed := mergeDurationHistory(promoted, "p", "v", map[string]float64{"TestA": 14.0}, nil, 0, 2, now)
	if !changed || cleared.PlainDuration != 0 || cleared.DemotedPlainDuration != 0 {
		t.Fatalf("promoted -> sharded steady merge = (%+v, changed=%v)", cleared, changed)
	}
}

func TestParseGoTestPackageDurationAndObserver(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		line     string
		wantPkg  string
		wantSecs float64
		wantOK   bool
	}{
		{"seconds", "ok  \texample.com/a\t12.345s\n", "example.com/a", 12.345, true},
		{"milliseconds", "ok  \texample.com/b\t125ms\r\n", "example.com/b", 0.125, true},
		{"coverage", "ok  \texample.com/c\t14.5s\tcoverage: 82.1% of statements\n", "example.com/c", 14.5, true},
		{"coverage_no_tests", "ok  \texample.com/d\t0.2s\tcoverage: [no statements] [no tests to run]", "", 0, false},
		{"cached", "ok  \texample.com/e\t(cached)\n", "", 0, false},
		{"no_test_files", "ok  \texample.com/f\t0.1s [no test files]\n", "", 0, false},
		{"no_fuzz", "ok  \texample.com/g\t0.1s [no fuzz tests to fuzz]\n", "", 0, false},
		{"fuzz_flag", "ok  \texample.com/h\t15.0s [-fuzz FuzzX]\n", "", 0, false},
		{"empty_pkg", "ok  \t\t1.0s\n", "", 0, false},
		{"bad_prefix", "FAIL\texample.com/i\t1.0s\n", "", 0, false},
		{"missing_tab", "ok  \texample.com/j 1.0s\n", "", 0, false},
		{"empty_rest", "ok  \texample.com/k\t\n", "", 0, false},
		{"no_unit", "ok  \texample.com/l\t12.3\n", "", 0, false},
		{"nan", "ok  \texample.com/m\tNaNs\n", "", 0, false},
		{"inf", "ok  \texample.com/n\t+Infs\n", "", 0, false},
		{"zero", "ok  \texample.com/o\t0s\n", "", 0, false},
		{"negative", "ok  \texample.com/p\t-1.5s\n", "", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pkg, secs, ok := parseGoTestPackageDuration(tc.line)
			if ok != tc.wantOK || pkg != tc.wantPkg || math.Abs(secs-tc.wantSecs) > 1e-9 {
				t.Fatalf("parseGoTestPackageDuration(%q) = (%q, %v, %v), want (%q, %v, %v)",
					tc.line, pkg, secs, ok, tc.wantPkg, tc.wantSecs, tc.wantOK)
			}
		})
	}

	var passthrough bytes.Buffer
	obs := &plainDurationObserver{dst: &passthrough}
	const exactPrefix, exactSuffix = "ok  \texample.com/", "\t1.25s"
	pkgExact := "example.com/" + strings.Repeat("a", maxPlainObserverLineBytes-len(exactPrefix)-len(exactSuffix))
	lineExact := "ok  \t" + pkgExact + "\t1.25s"
	if len(lineExact) != maxPlainObserverLineBytes {
		t.Fatalf("lineExact len = %d, want %d", len(lineExact), maxPlainObserverLineBytes)
	}
	const overPrefix, overSuffix = "ok  \texample.com/", "\t2.5s"
	pkgOver := "example.com/" + strings.Repeat("b", maxPlainObserverLineBytes+1-len(overPrefix)-len(overSuffix))
	lineOver := "ok  \t" + pkgOver + "\t2.5s"
	if len(lineOver) != maxPlainObserverLineBytes+1 {
		t.Fatalf("lineOver len = %d, want %d", len(lineOver), maxPlainObserverLineBytes+1)
	}
	longPart1 := "ok  \texample.com/long\t" + strings.Repeat("x", maxPlainObserverLineBytes+100)
	longPart2 := "\t20.0s\n"
	chunks := []string{
		"ok  \texample.com/dup\t1.5s\n",
		lineExact + "\n",
		lineOver + "\n",
		longPart1,
		longPart2,
		"ok  \t", "example.com/", "split\t", "3.5", "s\n",
		"ok  \texample.com/dup\t15.25s\r\n",
		"ok  \texample.com/tail\t250ms",
	}
	for _, ch := range chunks {
		if n, err := obs.Write([]byte(ch)); err != nil || n != len(ch) {
			t.Fatalf("Write(%q) = (%d, %v)", ch, n, err)
		}
	}
	if passthrough.String() != strings.Join(chunks, "") {
		t.Fatal("observer altered or buffered passthrough bytes")
	}
	obs.flush()
	if got := obs.durations[pkgExact]; got != 1.25 {
		t.Fatalf("exact %dB line duration = %v, want 1.25", maxPlainObserverLineBytes, got)
	}
	if _, leaked := obs.durations[pkgOver]; leaked {
		t.Fatalf("line of length %dB should have been dropped", maxPlainObserverLineBytes+1)
	}
	if _, leaked := obs.durations["example.com/long"]; leaked {
		t.Fatal("oversized line should have been dropped until newline")
	}
	if got := obs.durations["example.com/split"]; got != 3.5 {
		t.Fatalf("split-chunk duration = %v, want 3.5", got)
	}
	if got := obs.durations["example.com/dup"]; got != 15.25 {
		t.Fatalf("last duration for dup = %v, want 15.25", got)
	}
	if got := obs.durations["example.com/tail"]; got != 0.25 {
		t.Fatalf("flushed tail duration = %v, want 0.25", got)
	}
}

func TestRecordPlainDurationsLifecycle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	repo := t.TempDir()
	stateDir := t.TempDir()
	lp := listedPackage{
		ImportPath:  "example.com/small",
		Dir:         filepath.Join(repo, "small"),
		TestGoFiles: []string{"a_test.go", "b_test.go"},
	}
	var out bytes.Buffer
	g := &goTester{repoDir: repo, stateDir: stateDir, now: func() time.Time { return now }}
	_, variant := g.packageVariant(&goTestPass{shards: 2}, lp)
	histPath := durationHistoryPath(stateDir, variant)

	// 1. Corrupt history file is treated as absent and repaired when duration crosses threshold.
	if err := os.MkdirAll(filepath.Dir(histPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(histPath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	pr1 := &passRun{
		p:              &goTestPass{shards: 2, out: &out},
		plainPkgs:      []listedPackage{lp},
		plainDurations: map[string]float64{lp.ImportPath: 16.0},
	}
	g.recordPlainDurations(t.Context(), pr1, 0)
	h, err := loadDurationHistory(histPath, lp.ImportPath, variant)
	if err != nil || h == nil || h.PlainDuration != 16.0 {
		t.Fatalf("round 1 promote history = (%+v, %v)", h, err)
	}
	if !strings.Contains(out.String(), "gotest: ignoring ") {
		t.Fatalf("expected corrupt history warning, got %q", out.String())
	}

	// 2. Next run shards using hash plan (no per-test history yet), then demotes when measured < threshold.
	if !shouldAutoShard(lp, h, false) {
		t.Fatal("promoted package should auto-shard")
	}
	if p := planShards(lp.ImportPath, variant, shardTestSet{Tests: []string{"TestA", "TestB"}}, 2, h); p.Method != "hash" {
		t.Fatalf("promoted package without Tests should use hash plan, got %q", p.Method)
	}
	demoted, changed := mergeDurationHistory(h, lp.ImportPath, variant, map[string]float64{"TestA": 4.0, "TestB": 3.0}, []string{"TestA"}, 2<<20, 2, now)
	if !changed || demoted.PlainDuration != 0 || demoted.DemotedPlainDuration != 16.0 {
		t.Fatalf("demoted = (%+v, changed=%v)", demoted, changed)
	}
	if err := writeDurationHistory(histPath, demoted); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(histPath)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Steady state below 16.0 * 1.25 = 20.0 must not rewrite history.
	prSteady := &passRun{
		p:              &goTestPass{shards: 2, out: &out},
		plainPkgs:      []listedPackage{lp},
		plainDurations: map[string]float64{lp.ImportPath: 19.9},
	}
	g.recordPlainDurations(t.Context(), prSteady, 0)
	afterSteady, err := loadDurationHistory(histPath, lp.ImportPath, variant)
	if err != nil || afterSteady.PlainDuration != 0 || afterSteady.DemotedPlainDuration != 16.0 {
		t.Fatalf("steady state wrongly rewrote history: (%+v, %v)", afterSteady, err)
	}
	if afterInfo, err := os.Stat(histPath); err != nil || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("steady state touched history mtime: before=%v after=%v err=%v", beforeInfo.ModTime(), afterInfo.ModTime(), err)
	}

	// 4. Plain duration rising >= 25% re-promotes while preserving Tests/Parallel/PeakRSS.
	prRepromote := &passRun{
		p:              &goTestPass{shards: 2, args: goTestArgs{count: "3"}, out: &out},
		plainPkgs:      []listedPackage{lp},
		plainDurations: map[string]float64{lp.ImportPath: 60.0}, // 60 / 3 = 20.0 >= 16 * 1.25
	}
	g.recordPlainDurations(t.Context(), prRepromote, 0)
	repromoted, err := loadDurationHistory(histPath, lp.ImportPath, variant)
	if err != nil || repromoted.PlainDuration != 20.0 || repromoted.DemotedPlainDuration != 16.0 ||
		repromoted.PeakRSS != 2<<20 || !slices.Equal(repromoted.Parallel, []string{"TestA"}) || repromoted.Tests["TestA"] != 4.0 {
		t.Fatalf("repromoted history = (%+v, %v)", repromoted, err)
	}

	// 5. All guard conditions prevent writing history.
	guardState := t.TempDir()
	_, guardVariant := (&goTester{repoDir: repo, stateDir: guardState}).packageVariant(&goTestPass{shards: 2}, lp)
	guardPath := durationHistoryPath(guardState, guardVariant)
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	guards := []struct {
		name        string
		ctx         context.Context
		g           *goTester
		pr          *passRun
		plainExclRC int
	}{
		{"plain_rc_nonzero", t.Context(), &goTester{repoDir: repo, stateDir: guardState, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plainRC: 1, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"plain_excl_nonzero", t.Context(), &goTester{repoDir: repo, stateDir: guardState, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plain: plainExclusive{re: "^T$"}, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 1},
		{"ctx_canceled", canceledCtx, &goTester{repoDir: repo, stateDir: guardState, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"plain_only", t.Context(), &goTester{repoDir: repo, stateDir: guardState, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plainOnly: true, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"shards_one", t.Context(), &goTester{repoDir: repo, stateDir: guardState, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 1, out: &out}, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"no_plain_pkgs", t.Context(), &goTester{repoDir: repo, stateDir: guardState, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"slice_active", t.Context(), &goTester{repoDir: repo, stateDir: guardState, slice: shardSlice{index: 1, total: 2}, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"empty_state_dir", t.Context(), &goTester{repoDir: repo, stateDir: "", now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"explicit_shard_pkgs", t.Context(), &goTester{repoDir: repo, stateDir: guardState, shardPkgs: []string{"example.com/other"}, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"subtest_run", t.Context(), &goTester{repoDir: repo, stateDir: guardState, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, args: goTestArgs{run: "TestA/sub"}, out: &out}, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{lp.ImportPath: 20}}, 0},
		{"missing_pkg_duration", t.Context(), &goTester{repoDir: repo, stateDir: guardState, now: func() time.Time { return now }}, &passRun{p: &goTestPass{shards: 2, out: &out}, plainPkgs: []listedPackage{lp}, plainDurations: map[string]float64{"example.com/other": 20}}, 0},
	}
	for _, tc := range guards {
		tc.g.recordPlainDurations(tc.ctx, tc.pr, tc.plainExclRC)
		if _, err := os.Stat(guardPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("guard %s wrote %s unexpectedly (err=%v)", tc.name, guardPath, err)
		}
	}

	// 6. Write failure logs non-fatally without panicking.
	blockedState := filepath.Join(t.TempDir(), "state-as-file")
	if err := os.WriteFile(blockedState, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	gBlocked := &goTester{repoDir: repo, stateDir: blockedState, now: func() time.Time { return now }}
	gBlocked.recordPlainDurations(t.Context(), &passRun{
		p:              &goTestPass{shards: 2, out: &errOut},
		plainPkgs:      []listedPackage{lp},
		plainDurations: map[string]float64{lp.ImportPath: 20},
	}, 0)
	if !strings.Contains(errOut.String(), "gotest: write ") {
		t.Fatalf("expected non-fatal write warning, got %q", errOut.String())
	}
}
