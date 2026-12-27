package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"hash/fnv"
	"maps"
	"math"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Sharding of a large test package (D3403): the tests of one compiled test
// binary are split across processes. Serial tests are packed into K shards by
// their recorded durations (longest processing time first) or, without a
// history, by name hash. Top-level tests that call t.Parallel run in a lane
// of their own, so they do not wait for the serial tests of a shard.

// shardPlanVersion is the format of plan and duration files.
const shardPlanVersion = 1

// shardPlan assigns the top-level tests and examples of one package variant
// to processes. It is written next to the shard logs and can be replayed
// with AMBI_TEST_SHARD_PLAN.
type shardPlan struct {
	Version int    `json:"version"`
	Package string `json:"package"`
	Variant string `json:"variant"`
	// Method is "lpt", "hash" or "replay".
	Method string `json:"method"`
	// Shards holds the serial shards; Lane the tests that call t.Parallel;
	// Exclusive the tests that run alone after every other test process of
	// the gotest call (D3410).
	Shards    [][]string `json:"shards"`
	Lane      []string   `json:"lane,omitempty"`
	Exclusive []string   `json:"exclusive,omitempty"`
	// Predicted is the expected wall time of each shard in seconds (LPT only).
	Predicted []float64 `json:"predicted_seconds,omitempty"`
}

// names returns every name the plan runs.
func (p *shardPlan) names() []string {
	var out []string
	for _, s := range p.Shards {
		out = append(out, s...)
	}
	out = append(out, p.Lane...)
	out = append(out, p.Exclusive...)
	return out
}

// durationHistory holds the top-level test durations of one package variant
// from its last passing sharded run.
type durationHistory struct {
	Version int    `json:"version"`
	Package string `json:"package"`
	Variant string `json:"variant"`
	Updated string `json:"updated"`
	// Tests maps a top-level test or example to its duration in seconds.
	Tests map[string]float64 `json:"tests"`
	// Parallel lists the top-level tests seen pausing for t.Parallel.
	Parallel []string `json:"parallel,omitempty"`
	// PeakRSS is the largest peak resident memory of one process; the pool
	// weighs the next run's processes by it.
	PeakRSS uint64 `json:"peak_rss_bytes,omitempty"`
	// TestFileCount records the package's _test.go count at sampling time so
	// auto-sharding re-samples after substantial package growth.
	TestFileCount int `json:"test_file_count,omitempty"`
	// PlainDuration records the normalized wall duration of the package from a
	// passing unsharded run so auto-sharding promotes slow small packages.
	PlainDuration float64 `json:"plain_duration_seconds,omitempty"`
	// DemotedPlainDuration records the plain duration that triggered promotion
	// when a sharded run subsequently measured below autoShardDurationThreshold,
	// preventing plain<->sharded ping-pong until plain duration grows enough.
	DemotedPlainDuration float64 `json:"demoted_plain_duration_seconds,omitempty"`
}

// sanitizeDuration clamps negative, NaN, and infinite durations to 0.
func sanitizeDuration(v float64) float64 {
	if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

const (
	autoShardColdFileThreshold = 15
	autoShardDurationThreshold = 12.0 // seconds
	autoShardGrowthRatio       = 0.25
)

// shouldAutoShard decides whether lp should be sharded when no explicit
// shardPkgs allowlist is configured. Sliced runs never consult local history
// so every host chooses the exact same partition.
func shouldAutoShard(lp listedPackage, hist *durationHistory, sliceActive bool) bool {
	fileCount := len(lp.TestGoFiles) + len(lp.XTestGoFiles)
	if sliceActive || hist == nil {
		return fileCount >= autoShardColdFileThreshold
	}
	if hist.PlainDuration >= autoShardDurationThreshold {
		return true
	}
	if fileCount >= autoShardColdFileThreshold &&
		(hist.TestFileCount <= 0 || float64(fileCount) >= (1+autoShardGrowthRatio)*float64(hist.TestFileCount)) {
		return true
	}
	var total float64
	for _, d := range hist.Tests {
		total += d
	}
	return total >= autoShardDurationThreshold
}

// historyDriftLimit is the relative change in recorded durations below which
// a passing run keeps the old history, so the plan stays stable from run to
// run (D3403).
const historyDriftLimit = 0.25

// shardVariant names the build, environment and test selection a test
// binary runs with, for the duration history and the plan. A -run pattern
// other than "" or ".*" adds a hash of it: the metrics step runs subsets of
// ./ui whose histories must not replace each other.
func shardVariant(pkgRel string, race bool, tags string, verify bool, run string) string {
	parts := []string{sanitizeVariantPart(pkgRel)}
	if race {
		parts = append(parts, "race")
	}
	if tags != "" {
		parts = append(parts, "tags_"+sanitizeVariantPart(tags))
	}
	if verify {
		parts = append(parts, "verify")
	}
	if run != "" && run != ".*" {
		h := fnv.New32a()
		_, _ = h.Write([]byte(run))
		parts = append(parts, fmt.Sprintf("run_%08x", h.Sum32()))
	}
	return strings.Join(parts, "-")
}

func sanitizeVariantPart(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			b[i] = '_'
		}
	}
	if len(b) == 0 {
		return "_"
	}
	return string(b)
}

func durationHistoryPath(stateDir, variant string) string {
	return filepath.Join(stateDir, "durations", variant+".json")
}

// loadDurationHistory returns nil without error when there is no history or
// it belongs to another format, package or variant.
func loadDurationHistory(path, pkg, variant string) (*durationHistory, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h durationHistory
	if err := json.Unmarshal(data, &h); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	h.PlainDuration = sanitizeDuration(h.PlainDuration)
	h.DemotedPlainDuration = sanitizeDuration(h.DemotedPlainDuration)
	if h.Version != shardPlanVersion || h.Package != pkg || h.Variant != variant ||
		(len(h.Tests) == 0 && h.PlainDuration <= 0 && h.DemotedPlainDuration <= 0) {
		return nil, nil
	}
	return &h, nil
}

func writeDurationHistory(path string, h *durationHistory) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'))
}

// mergeDurationHistory returns the history to keep after a passing run and
// whether it changed. The history is replaced when the set of tests changed,
// the durations moved by more than historyDriftLimit in total, or the peak
// memory grew by more than that; otherwise the old one stays, so small noise
// does not reshuffle the plan.
func mergeDurationHistory(old *durationHistory, pkg, variant string, measured map[string]float64, parallel []string, peakRSS uint64, testFileCount int, now time.Time) (*durationHistory, bool) {
	fresh := &durationHistory{
		Version:       shardPlanVersion,
		Package:       pkg,
		Variant:       variant,
		Updated:       now.UTC().Format(time.RFC3339),
		Tests:         maps.Clone(measured),
		Parallel:      slices.Sorted(slices.Values(parallel)),
		PeakRSS:       peakRSS,
		TestFileCount: testFileCount,
		PlainDuration: 0,
	}
	var measuredTotal float64
	for _, d := range measured {
		measuredTotal += d
	}
	switch {
	case measuredTotal >= autoShardDurationThreshold:
		fresh.DemotedPlainDuration = 0
	case old != nil && old.PlainDuration > 0:
		fresh.DemotedPlainDuration = old.PlainDuration
	case old != nil:
		fresh.DemotedPlainDuration = old.DemotedPlainDuration
	}
	fileCountGrew := old != nil && testFileCount > 0 &&
		(old.TestFileCount <= 0 || float64(testFileCount) >= (1+autoShardGrowthRatio)*float64(old.TestFileCount))
	if old == nil || fileCountGrew ||
		old.PlainDuration > 0 || fresh.DemotedPlainDuration != old.DemotedPlainDuration ||
		!slices.Equal(slices.Sorted(maps.Keys(old.Tests)), slices.Sorted(maps.Keys(measured))) ||
		!slices.Equal(old.Parallel, fresh.Parallel) || float64(peakRSS) > (1+historyDriftLimit)*float64(old.PeakRSS) {
		return fresh, true
	}
	var total, drift float64
	for name, d := range old.Tests {
		total += d
		drift += math.Abs(measured[name] - d)
	}
	if drift > historyDriftLimit*total {
		return fresh, true
	}
	return old, false
}

// shardTestSet is what -test.list and the sources say about a package.
type shardTestSet struct {
	// Tests holds the listed top-level tests and fuzz targets, which all run.
	Tests []string
	// Examples holds the listed examples; only those in Runnable run.
	Examples []string
	// Runnable holds the examples with an output comment.
	Runnable map[string]bool
	// Parallel holds the tests that call t.Parallel at their top level.
	Parallel map[string]bool
	// Exclusive holds the tests that declare testexcl.Exclusive at their top
	// level (D3410).
	Exclusive map[string]bool
}

// expected returns the names that must report a result.
func (s shardTestSet) expected() []string {
	out := slices.Clone(s.Tests)
	for _, e := range s.Examples {
		if s.Runnable[e] {
			out = append(out, e)
		}
	}
	slices.Sort(out)
	return out
}

// parseTestList splits -test.list output into tests (and fuzz targets) and
// examples; benchmarks and other lines are dropped.
func parseTestList(out string) (tests, examples []string) {
	for line := range strings.Lines(out) {
		name := strings.TrimSpace(line)
		switch {
		case name == "" || strings.ContainsAny(name, " \t"):
		case strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Fuzz"):
			tests = append(tests, name)
		case strings.HasPrefix(name, "Example"):
			examples = append(examples, name)
		}
	}
	slices.Sort(tests)
	slices.Sort(examples)
	return slices.Compact(tests), slices.Compact(examples)
}

// testScan is what the _test.go files of a package declare.
type testScan struct {
	// Tests holds the top-level Test functions.
	Tests map[string]bool
	// Parallel holds the tests that call t.Parallel at their top level.
	Parallel map[string]bool
	// Exclusive holds the tests that call <testexcl>.Exclusive(t) at their
	// top level (D3410).
	Exclusive map[string]bool
	// Runnable holds the examples with an output comment.
	Runnable map[string]bool
}

// scanTestFiles reads the named _test.go files of dir, or all of them when
// files is nil. exclPkg is the import path of the package that declares
// Exclusive; "" skips that part. A test that is both parallel and exclusive
// is an error: the parallel lane runs at the same time as the shards.
func scanTestFiles(dir string, files []string, exclPkg string) (testScan, error) {
	sc := testScan{Tests: map[string]bool{}, Parallel: map[string]bool{}, Exclusive: map[string]bool{}, Runnable: map[string]bool{}}
	if files == nil {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return sc, err
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), "_test.go") {
				files = append(files, e.Name())
			}
		}
	}
	fset := token.NewFileSet()
	var parsed []*ast.File
	for _, name := range files {
		path := filepath.Join(dir, name)
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return sc, fmt.Errorf("parse %s: %w", path, err)
		}
		parsed = append(parsed, f)
		aliases, dot := importAliases(f, exclPkg)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !isTopLevelTest(fn) {
				continue
			}
			sc.Tests[fn.Name.Name] = true
			if callsParallel(fn) {
				sc.Parallel[fn.Name.Name] = true
			}
			if exclPkg != "" && callsExclusive(fn, aliases, dot) {
				sc.Exclusive[fn.Name.Name] = true
			}
		}
	}
	for _, ex := range doc.Examples(parsed...) {
		if ex.Output != "" || ex.EmptyOutput {
			sc.Runnable["Example"+ex.Name] = true
		}
	}
	var both []string
	for n := range sc.Exclusive {
		if sc.Parallel[n] {
			both = append(both, n)
		}
	}
	if len(both) > 0 {
		slices.Sort(both)
		return sc, fmt.Errorf("%s: %s call both t.Parallel and testexcl.Exclusive; an exclusive test runs alone and cannot be parallel (D3410)", dir, strings.Join(both, ", "))
	}
	return sc, nil
}

// scanTestSources reads all _test.go files of dir for the tests that call
// t.Parallel at their top level and the examples go test runs.
func scanTestSources(dir string) (parallel, runnable map[string]bool, err error) {
	sc, err := scanTestFiles(dir, nil, "")
	return sc.Parallel, sc.Runnable, err
}

// importAliases returns the names under which f imports path, and whether
// it dot-imports it.
func importAliases(f *ast.File, path string) (aliases map[string]bool, dot bool) {
	aliases = map[string]bool{}
	if path == "" {
		return aliases, false
	}
	for _, imp := range f.Imports {
		if imp.Path == nil || strings.Trim(imp.Path.Value, "`\"") != path {
			continue
		}
		switch {
		case imp.Name == nil:
			aliases[pathpkg.Base(path)] = true
		case imp.Name.Name == ".":
			dot = true
		case imp.Name.Name != "_":
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, dot
}

// isTopLevelTest reports whether fn is func TestXxx(t *testing.T).
func isTopLevelTest(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") {
		return false
	}
	params := fn.Type.Params
	return params != nil && len(params.List) == 1 && len(params.List[0].Names) == 1
}

// callsExclusive reports whether the body of the top-level test fn calls
// Exclusive of the testexcl package on its *testing.T parameter as a
// statement of its own.
func callsExclusive(fn *ast.FuncDecl, aliases map[string]bool, dot bool) bool {
	tName := fn.Type.Params.List[0].Names[0].Name
	for _, stmt := range fn.Body.List {
		es, ok := stmt.(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := es.X.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			continue
		}
		if arg, ok := call.Args[0].(*ast.Ident); !ok || arg.Name != tName {
			continue
		}
		switch fun := call.Fun.(type) {
		case *ast.SelectorExpr:
			if x, ok := fun.X.(*ast.Ident); ok && aliases[x.Name] && fun.Sel.Name == "Exclusive" {
				return true
			}
		case *ast.Ident:
			if dot && fun.Name == "Exclusive" {
				return true
			}
		}
	}
	return false
}

// callsParallel reports whether fn is a top-level test whose body calls
// Parallel on its *testing.T parameter as a statement of its own.
func callsParallel(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") {
		return false
	}
	params := fn.Type.Params
	if params == nil || len(params.List) != 1 || len(params.List[0].Names) != 1 {
		return false
	}
	tName := params.List[0].Names[0].Name
	for _, stmt := range fn.Body.List {
		es, ok := stmt.(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := es.X.(*ast.CallExpr)
		if !ok || len(call.Args) != 0 {
			continue
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Parallel" {
			continue
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == tName {
			return true
		}
	}
	return false
}

// planShards assigns the tests and examples of set to k serial shards and,
// when there are parallel tests, a lane. Examples without an output comment
// are still assigned: they cost nothing, and a source scan that missed one
// would otherwise drop it.
func planShards(pkg, variant string, set shardTestSet, k int, hist *durationHistory) *shardPlan {
	parallel := maps.Clone(set.Parallel)
	if parallel == nil {
		parallel = map[string]bool{}
	}
	if hist != nil {
		for _, n := range hist.Parallel {
			parallel[n] = true
		}
	}
	var serial, lane, exclusive []string
	for _, n := range set.Tests {
		switch {
		case set.Exclusive[n]:
			exclusive = append(exclusive, n)
		case parallel[n]:
			lane = append(lane, n)
		default:
			serial = append(serial, n)
		}
	}
	serial = append(serial, set.Examples...)
	slices.Sort(serial)

	p := &shardPlan{Version: shardPlanVersion, Package: pkg, Variant: variant, Lane: lane, Exclusive: exclusive, Shards: make([][]string, k)}
	if hist == nil || len(hist.Tests) == 0 {
		p.Method = "hash"
		for _, n := range serial {
			h := fnv.New32a()
			_, _ = h.Write([]byte(n))
			i := int(h.Sum32() % uint32(k))
			p.Shards[i] = append(p.Shards[i], n)
		}
	} else {
		p.Method = "lpt"
		est := medianDuration(hist.Tests)
		dur := func(n string) float64 {
			if d, ok := hist.Tests[n]; ok {
				return d
			}
			return est
		}
		order := slices.Clone(serial)
		sort.SliceStable(order, func(i, j int) bool { return dur(order[i]) > dur(order[j]) })
		p.Predicted = make([]float64, k)
		for _, n := range order {
			i := 0
			for j := 1; j < k; j++ {
				if p.Predicted[j] < p.Predicted[i] {
					i = j
				}
			}
			p.Shards[i] = append(p.Shards[i], n)
			p.Predicted[i] += dur(n)
		}
		for i := range p.Predicted {
			p.Predicted[i] = math.Round(p.Predicted[i]*1000) / 1000
		}
	}
	for i := range p.Shards {
		slices.Sort(p.Shards[i])
	}
	return p
}

func medianDuration(m map[string]float64) float64 {
	if len(m) == 0 {
		return 0
	}
	v := slices.Sorted(maps.Values(m))
	return v[len(v)/2]
}

// loadShardPlanFile reads a plan for replay (AMBI_TEST_SHARD_PLAN).
func loadShardPlanFile(path string) (*shardPlan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("AMBI_TEST_SHARD_PLAN: %w", err)
	}
	var p shardPlan
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("AMBI_TEST_SHARD_PLAN %s: %w", path, err)
	}
	if p.Version != shardPlanVersion || len(p.Shards) == 0 {
		return nil, fmt.Errorf("AMBI_TEST_SHARD_PLAN %s: not a version %d plan with shards", path, shardPlanVersion)
	}
	return &p, nil
}

// readShardPlan loads a plan for replay and checks that it is for pkg and
// variant and covers exactly the names of the current build.
func readShardPlan(path, pkg, variant string, set shardTestSet) (*shardPlan, error) {
	p, err := loadShardPlanFile(path)
	if err != nil {
		return nil, err
	}
	if p.Package != pkg || p.Variant != variant {
		return nil, fmt.Errorf("AMBI_TEST_SHARD_PLAN %s is for %s variant %s, not %s variant %s", path, p.Package, p.Variant, pkg, variant)
	}
	return p.forReplay(path, set)
}

// forReplay validates both the saved assignment and the one we will run.
// A formerly exclusive test has no shared assignment in the saved plan.
func (p shardPlan) forReplay(path string, set shardTestSet) (*shardPlan, error) {
	if err := p.checkNames(path, set); err != nil {
		return nil, err
	}
	p.Shards = slices.Clone(p.Shards)
	p.moveExclusive(set)
	if err := p.checkNames(path, set); err != nil {
		return nil, err
	}
	p.Method = "replay"
	return &p, nil
}

// checkNames reports an error unless the plan covers exactly the names of
// the current build.
func (p *shardPlan) checkNames(path string, set shardTestSet) error {
	got := p.names()
	slices.Sort(got)
	want := append(slices.Clone(set.Tests), set.Examples...)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		for i := 1; i < len(got); i++ {
			if got[i] == got[i-1] {
				return fmt.Errorf("AMBI_TEST_SHARD_PLAN %s assigns %s more than once", path, got[i])
			}
		}
		missing, extra := setDifference(want, got), setDifference(got, want)
		return fmt.Errorf("AMBI_TEST_SHARD_PLAN %s does not match the build: %d names missing %s, %d not in the build %s",
			path, len(missing), abbreviateNames(missing), len(extra), abbreviateNames(extra))
	}
	return nil
}

// moveExclusive takes the exclusive names of set out of the shards and the
// lane of a replayed plan, which may come from a run before they were
// declared, and lists them as the plan's exclusive tests.
func (p *shardPlan) moveExclusive(set shardTestSet) {
	keep := func(names []string) []string {
		return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return set.Exclusive[n] })
	}
	for i := range p.Shards {
		p.Shards[i] = keep(p.Shards[i])
	}
	p.Lane = keep(p.Lane)
	p.Exclusive = nil
	for _, n := range set.Tests {
		if set.Exclusive[n] {
			p.Exclusive = append(p.Exclusive, n)
		}
	}
}

// setDifference returns the names of a (sorted) that are not in b (sorted).
func setDifference(a, b []string) []string {
	var out []string
	for _, n := range a {
		if _, ok := slices.BinarySearch(b, n); !ok {
			out = append(out, n)
		}
	}
	return out
}

func abbreviateNames(names []string) string {
	const limit = 10
	if len(names) <= limit {
		return "[" + strings.Join(names, " ") + "]"
	}
	return "[" + strings.Join(names[:limit], " ") + fmt.Sprintf(" ... and %d more]", len(names)-limit)
}

// Estimated peak resident memory of one ui test process, used by the
// automatic shard count until the stage 0 measurement replaces it (D3403).
const (
	raceProcBytes  = 3 << 30
	plainProcBytes = 1 << 30
	maxAutoShards  = 4
)

// autoShardCount is AMBI_TEST_GO_SHARDS=auto: min(4, CPUs/4, memory limit),
// where the processes (the shards plus the parallel lane) may use a quarter
// of the memory.
func autoShardCount(numCPU int, memBytes uint64, race bool) int {
	k := min(maxAutoShards, numCPU/4)
	if memBytes > 0 {
		per := uint64(plainProcBytes)
		if race {
			per = raceProcBytes
		}
		k = min(k, int(memBytes/4/per)-1)
	}
	return max(k, 1)
}

// resolveShardCount parses AMBI_TEST_GO_SHARDS.
func resolveShardCount(raw string, numCPU int, memBytes uint64, race bool) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "auto" {
		return autoShardCount(numCPU, memBytes, race), nil
	}
	var k int
	if _, err := fmt.Sscan(raw, &k); err != nil || k < 1 || fmt.Sprint(k) != raw {
		return 0, fmt.Errorf("AMBI_TEST_GO_SHARDS=%q: want auto or a positive integer (1 runs go test unsharded)", raw)
	}
	return k, nil
}

// shardSlice selects one deterministic cross-host partition ("index/total",
// 1-based) of a sharded package's top-level tests and examples.
type shardSlice struct {
	index int
	total int
}

func (s shardSlice) active() bool { return s.total > 0 }

func (s shardSlice) String() string {
	if !s.active() {
		return ""
	}
	return fmt.Sprintf("%d/%d", s.index, s.total)
}

// parseShardSlice parses AMBI_TEST_SHARD_SLICE in "k/N" form (1 <= k <= N).
func parseShardSlice(raw string) (shardSlice, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return shardSlice{}, nil
	}
	left, right, ok := strings.Cut(raw, "/")
	if !ok {
		return shardSlice{}, fmt.Errorf("AMBI_TEST_SHARD_SLICE=%q: want k/N with 1 <= k <= N", raw)
	}
	var idx, total int
	if _, err := fmt.Sscan(left, &idx); err != nil || fmt.Sprint(idx) != left {
		return shardSlice{}, fmt.Errorf("AMBI_TEST_SHARD_SLICE=%q: want k/N with 1 <= k <= N", raw)
	}
	if _, err := fmt.Sscan(right, &total); err != nil || fmt.Sprint(total) != right {
		return shardSlice{}, fmt.Errorf("AMBI_TEST_SHARD_SLICE=%q: want k/N with 1 <= k <= N", raw)
	}
	if total < 1 || idx < 1 || idx > total {
		return shardSlice{}, fmt.Errorf("AMBI_TEST_SHARD_SLICE=%q: want k/N with 1 <= k <= N", raw)
	}
	return shardSlice{index: idx, total: total}, nil
}

func shardSliceBucket(name string, total int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return int(h.Sum32()%uint32(total)) + 1
}

// sliceTestSet partitions set deterministically by name hash across sl.total
// hosts, independent of local duration history, so every test and example runs
// on exactly one host.
func sliceTestSet(set shardTestSet, sl shardSlice) shardTestSet {
	if !sl.active() || sl.total == 1 {
		return set
	}
	out := shardTestSet{
		Runnable:  map[string]bool{},
		Parallel:  map[string]bool{},
		Exclusive: map[string]bool{},
	}
	for _, n := range set.Tests {
		if shardSliceBucket(n, sl.total) == sl.index {
			out.Tests = append(out.Tests, n)
			if set.Parallel[n] {
				out.Parallel[n] = true
			}
			if set.Exclusive[n] {
				out.Exclusive[n] = true
			}
		}
	}
	for _, e := range set.Examples {
		if shardSliceBucket(e, sl.total) == sl.index {
			out.Examples = append(out.Examples, e)
			if set.Runnable[e] {
				out.Runnable[e] = true
			}
		}
	}
	return out
}
