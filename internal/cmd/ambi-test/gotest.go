package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// gotest runs go test with the packages in shardPackages split across
// processes (D3403). scripts/check.sh calls it as
//
//	scripts/test.sh gotest PASS [--- PASS]...
//	PASS: [NAME=VALUE]... [-race] [-timeout D] [-tags T] [-run R] [packages]
//
// Each pass is one go test invocation with its own environment. The passes
// run at the same time: the packages of a pass that are not sharded run in
// one plain go test, which keeps the go test cache, and the shards of every
// pass share one pool of processes. AMBI_TEST_GO_SHARDS=1 runs the passes
// one after another as plain go test, stopping at the first failure.

// gotestLogDirEnv is set by the runner for its steps: shard logs are kept
// under it. Without it they go to a temporary directory that is removed when
// the package passes.
const gotestLogDirEnv = "_AMBI_TEST_LOG_DIR"

// defaultGoTestTimeout is go test's default -timeout.
const defaultGoTestTimeout = 10 * time.Minute

// defaultExclusivePkg declares Exclusive, which marks a test that must run
// alone (D3410).
const defaultExclusivePkg = "github.com/linuxsong/ambi/internal/testexcl"

// sharedPhaseEnv is set to 1 for the test processes of the shared phase, in
// which testexcl.Exclusive fails the test (internal/testexcl).
const sharedPhaseEnv = "AMBI_TEST_SHARED_PHASE"

// goTestArgs are the go test flags gotest accepts.
type goTestArgs struct {
	race    bool
	timeout time.Duration
	tags    string
	run     string
	count   string
	flags   []string // as given, for a plain go test
	// otherFlags are the flags without -run, for the exclusive phase.
	otherFlags []string
	patterns   []string
}

func parseGoTestArgs(args []string) (goTestArgs, error) {
	a := goTestArgs{timeout: defaultGoTestTimeout}
	i := 0
	for ; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			i++
			break
		}
		if !strings.HasPrefix(arg, "-") {
			break
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		flag := []string{arg}
		if name != "race" && !hasVal {
			if i+1 >= len(args) {
				return a, fmt.Errorf("flag -%s needs a value", name)
			}
			i++
			val = args[i]
			flag = append(flag, val)
		}
		switch name {
		case "race":
			if hasVal {
				return a, fmt.Errorf("flag -race takes no value")
			}
			a.race = true
		case "timeout":
			d, err := time.ParseDuration(val)
			if err != nil {
				return a, fmt.Errorf("-timeout %q: %v", val, err)
			}
			a.timeout = d
		case "tags":
			a.tags = val
		case "run":
			a.run = val
		case "count":
			if n, err := strconv.Atoi(val); err != nil || n < 1 {
				return a, fmt.Errorf("-count %q: want a positive integer", val)
			}
			a.count = val
		default:
			return a, fmt.Errorf("unsupported flag %s (gotest takes -race, -timeout, -tags, -run and -count)", arg)
		}
		a.flags = append(a.flags, flag...)
		if name != "run" {
			a.otherFlags = append(a.otherFlags, flag...)
		}
	}
	a.patterns = args[i:]
	return a, nil
}

// goTestPass is one go test invocation of a gotest command line.
type goTestPass struct {
	args goTestArgs
	// assign holds the NAME=VALUE words that start the pass; env is the
	// environment they make.
	assign []string
	env    []string
	// sharedEnv and exclEnv are env with and without sharedPhaseEnv=1.
	sharedEnv, exclEnv []string
	verify             bool
	shards             int
	// out receives the pass's output while the passes run at the same time.
	out io.Writer
}

// all returns the pass's flags and packages for a plain go test.
func (p *goTestPass) all() []string {
	return append(slices.Clone(p.args.flags), p.args.patterns...)
}

// parseGoTestPasses splits a gotest command line at "---" into passes.
func parseGoTestPasses(args []string, baseEnv []string) ([]*goTestPass, error) {
	var passes []*goTestPass
	for {
		i := slices.Index(args, "---")
		seg := args
		if i >= 0 {
			seg = args[:i]
		}
		p := &goTestPass{}
		for len(seg) > 0 && isEnvAssignment(seg[0]) {
			p.assign = append(p.assign, seg[0])
			seg = seg[1:]
		}
		a, err := parseGoTestArgs(seg)
		if err != nil {
			return nil, fmt.Errorf("pass %d: %w", len(passes)+1, err)
		}
		p.args = a
		p.env = append(slices.Clone(baseEnv), p.assign...)
		p.exclEnv = slices.DeleteFunc(slices.Clone(p.env), func(kv string) bool { return strings.HasPrefix(kv, sharedPhaseEnv+"=") })
		p.sharedEnv = append(slices.Clone(p.exclEnv), sharedPhaseEnv+"=1")
		v := parseEnvSlice(p.env)["AMBI_VERIFY_INCREMENTAL"]
		p.verify = v != "" && v != "0"
		passes = append(passes, p)
		if i < 0 {
			return passes, nil
		}
		args = args[i+1:]
	}
}

func isEnvAssignment(s string) bool {
	name, _, ok := strings.Cut(s, "=")
	return ok && isValidEnvKey(name)
}

// runGoTestCommand is the gotest subcommand.
func runGoTestCommand(args, rawEnv []string, repoDir string, cfg *Config, stdout, stderr io.Writer) int {
	passes, err := parseGoTestPasses(args, rawEnv)
	if err != nil {
		fmt.Fprintf(stderr, "gotest: %v\n", err)
		return 2
	}
	mem := hostMemoryBytes()
	for _, p := range passes {
		if p.shards, err = resolveShardCount(cfg.Get("AMBI_TEST_GO_SHARDS"), runtime.NumCPU(), mem, p.args.race); err != nil {
			fmt.Fprintf(stderr, "gotest: %v\n", err)
			return 2
		}
	}
	slice, err := parseShardSlice(cfg.Get("AMBI_TEST_SHARD_SLICE"))
	if err != nil {
		fmt.Fprintf(stderr, "gotest: %v\n", err)
		return 2
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		fmt.Fprintf(stderr, "gotest: %v\n", err)
		return 1
	}
	g := &goTester{
		passes:     passes,
		repoDir:    absRepo,
		stateDir:   cfg.Get("AMBI_TEST_STATE_DIR"),
		keepLogDir: parseEnvSlice(rawEnv)[gotestLogDirEnv],
		slice:      slice,
		exclPkg:    defaultExclusivePkg,
		memBudget:  mem / 4,
		maxProcs:   max(2, runtime.NumCPU()/2),
		out:        &lockedWriter{w: stdout},
		now:        time.Now,
	}
	if path := cfg.Get("AMBI_TEST_SHARD_PLAN"); path != "" {
		if g.slice.active() {
			fmt.Fprintf(stderr, "gotest: AMBI_TEST_SHARD_SLICE and AMBI_TEST_SHARD_PLAN are mutually exclusive\n")
			return 2
		}
		if g.replay, err = loadShardPlanFile(path); err != nil {
			fmt.Fprintf(stderr, "gotest: %v\n", err)
			return 2
		}
		g.replayPath = path
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, shutdownSignals()...)
	defer signal.Stop(sigCh)
	var (
		sigMu sync.Mutex
		sig   os.Signal
	)
	go func() {
		select {
		case s := <-sigCh:
			sigMu.Lock()
			sig = s
			sigMu.Unlock()
			cancel()
		case <-ctx.Done():
		}
	}()

	lockWait, err := resolveRunnerLockWait(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "gotest: %v\n", err)
		return 1
	}
	lockPath := ResolveExclusiveLockPath(cfg)
	ownerPID := parseExclusiveOwnerPID(parseEnvSlice(rawEnv)[exclusiveOwnerPIDEnv])
	if err := waitUntilExclusiveLockFreeWith(ctx, lockPath, ownerPID, lockWait, defaultLockPollInterval, stderr, time.Now, nil); err != nil {
		sigMu.Lock()
		interrupted := sig
		sigMu.Unlock()
		if interrupted != nil {
			return signalExitCode(interrupted)
		}
		fmt.Fprintf(stderr, "gotest: %v\n", err)
		return 1
	}

	rc := g.run(ctx)
	sigMu.Lock()
	defer sigMu.Unlock()
	if sig != nil {
		return signalExitCode(sig)
	}
	return rc
}

// syncBuffer guards a bytes.Buffer for concurrent reads and writes across
// subprocess output goroutines and ErrWaitDelay teardown.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}

const (
	gotestStopBudget      = 6 * time.Second
	gotestTermGrace       = 3 * time.Second
	gotestWaitDelay       = 2 * time.Second
	shardConvWaitDelay    = 1 * time.Second
	shardConvDrainTimeout = 10 * time.Second
)

func stopKillDeadline(budget time.Time) time.Time {
	if !budget.IsZero() {
		return budget
	}
	return time.Now().Add(gotestStopBudget - gotestWaitDelay)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// goTester runs one gotest invocation.
type goTester struct {
	passes     []*goTestPass
	repoDir    string
	stateDir   string
	keepLogDir string
	slice      shardSlice
	replay     *shardPlan
	replayPath string
	shardPkgs  []string
	// exclPkg is the import path of the package that declares Exclusive.
	exclPkg string
	// memBudget (0: unlimited) and maxProcs bound the shard processes that
	// run at once across all passes.
	memBudget uint64
	maxProcs  int
	out       io.Writer
	now       func() time.Time

	test2jsonOnce  sync.Once
	test2jsonArgv  []string
	replayed       bool
	replayMu       sync.Mutex
	cancelOnce     sync.Once
	cancelDeadline time.Time
}

func (g *goTester) cancelBudgetDeadline(ctx context.Context) time.Time {
	if g == nil || ctx == nil || ctx.Err() == nil {
		return time.Time{}
	}
	g.cancelOnce.Do(func() {
		g.cancelDeadline = time.Now().Add(gotestStopBudget)
	})
	return g.cancelDeadline
}

func (g *goTester) watchCancelBudget(ctx context.Context) func() {
	if g == nil || ctx == nil {
		return func() {}
	}
	stop := context.AfterFunc(ctx, func() { g.cancelBudgetDeadline(ctx) })
	return func() { stop() }
}

type listedPackage struct {
	ImportPath   string
	Dir          string
	TestGoFiles  []string
	XTestGoFiles []string
}

// testFiles returns the package's _test.go files in this build.
func (lp listedPackage) testFiles() []string {
	files := make([]string, 0, len(lp.TestGoFiles)+len(lp.XTestGoFiles))
	return append(append(files, lp.TestGoFiles...), lp.XTestGoFiles...)
}

func (g *goTester) forceShardPool() bool {
	return g.slice.active() || g.replay != nil
}

func (g *goTester) passUsesShardPool(p *goTestPass) bool {
	return p.shards > 1 || g.forceShardPool()
}

func (g *goTester) run(ctx context.Context) int {
	if !g.forceShardPool() && !slices.ContainsFunc(g.passes, g.passUsesShardPool) {
		for _, p := range g.passes {
			if rc := g.runSequentialPass(ctx, p); rc != 0 {
				return rc
			}
		}
		return 0
	}

	output := newOrderedOutput(g.out, len(g.passes))
	for i, p := range g.passes {
		p.out = output.writer(i)
	}
	pool := newShardPool(g.memBudget, g.maxProcs)
	poolDone := make(chan struct{})
	go func() {
		pool.run()
		close(poolDone)
	}()

	// Shared phase: every pass at once, its shards in the pool.
	runs := make([]*passRun, len(g.passes))
	var shared, submitted sync.WaitGroup
	for i, p := range g.passes {
		shared.Add(1)
		submitted.Add(1)
		go func() {
			defer shared.Done()
			runs[i] = g.runShared(ctx, p, pool, sync.OnceFunc(submitted.Done))
		}()
	}
	go func() {
		submitted.Wait()
		pool.close()
	}()
	shared.Wait()
	<-poolDone

	// Exclusive phase: no other test process of this call runs any more;
	// the passes take turns, one process at a time (D3410).
	rc := 0
	var exclusive time.Duration
	for i, pr := range runs {
		prc, d := g.runExclusive(ctx, pr)
		exclusive += d
		output.finish(i)
		if rc == 0 {
			rc = prc
		}
	}
	if exclusive > 0 {
		fmt.Fprintf(g.out, "gotest: exclusive phase %.1fs\n", exclusive.Seconds())
	}
	if g.replay != nil && !g.replayed {
		fmt.Fprintf(g.out, "gotest: AMBI_TEST_SHARD_PLAN %s (%s variant %s) matched no pass\n", g.replayPath, g.replay.Package, g.replay.Variant)
	}
	return rc
}

// passRun is one pass between its shared and its exclusive phase.
type passRun struct {
	p *goTestPass
	// rc is the result of the shared phase's plain go test and of the
	// sharded packages that did not get as far as their shards.
	rc             int
	runs           []*shardedRun
	plain          plainExclusive
	plainPkgs      []listedPackage
	plainDurations map[string]float64
	plainRC        int
	plainOnly      bool
}

// plainExclusive is what the exclusive phase runs from the packages of a
// pass that are not sharded.
type plainExclusive struct {
	// re matches the exclusive names; it is the -skip of the shared phase.
	re string
	// runRest is the subtest part of the pass's -run, "" or "/...".
	runRest string
	pkgs    []listedPackage
	// expected maps a package to its tests that match re.
	expected map[string][]string
}

// runSequentialPass runs one unsharded pass sequentially. When multiple
// packages are selected and testexcl is enabled, it still separates shared and
// exclusive tests so exclusive tests run alone after the shared phase.
func (g *goTester) runSequentialPass(ctx context.Context, p *goTestPass) int {
	p.out = g.out
	if g.exclPkg == "" {
		return g.goTest(ctx, p.env, p.all(), p.out)
	}
	pkgs, err := g.listPackages(ctx, p)
	if err != nil || len(pkgs) <= 1 {
		return g.goTest(ctx, p.env, p.all(), p.out)
	}
	pe, err := g.plainExclusives(p, pkgs)
	if err != nil {
		fmt.Fprintf(p.out, "gotest: %v\n", err)
		return 1
	}
	if pe.re == "" {
		return g.goTest(ctx, p.sharedEnv, p.all(), p.out)
	}
	args := append(slices.Clone(p.args.flags), "-skip", pe.re)
	for _, lp := range pkgs {
		args = append(args, lp.ImportPath)
	}
	if rc := g.goTest(ctx, p.sharedEnv, args, p.out); rc != 0 {
		return rc
	}
	return g.runPlainExclusive(ctx, &passRun{p: p, plain: pe})
}

func (g *goTester) packageVariant(p *goTestPass, lp listedPackage) (rel, variant string) {
	rel, err := filepath.Rel(g.repoDir, lp.Dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = path.Base(lp.ImportPath)
	}
	rel = filepath.ToSlash(rel)
	return rel, shardVariant(rel, p.args.race, p.args.tags, p.verify, p.args.run)
}

func (g *goTester) shouldShardPackage(p *goTestPass, lp listedPackage) bool {
	_, variant := g.packageVariant(p, lp)
	if g.replay != nil && lp.ImportPath == g.replay.Package && variant == g.replay.Variant {
		return true
	}
	if p.shards <= 1 && !g.slice.active() {
		return false
	}
	if len(g.shardPkgs) > 0 {
		return slices.Contains(g.shardPkgs, lp.ImportPath)
	}
	var hist *durationHistory
	if !g.slice.active() && g.stateDir != "" {
		var err error
		hist, err = loadDurationHistory(durationHistoryPath(g.stateDir, variant), lp.ImportPath, variant)
		if err != nil {
			hist = nil
		}
	}
	return shouldAutoShard(lp, hist, g.slice.active())
}

// runShared runs the shared phase of one pass: its sharded packages through
// the pool and the rest in a plain go test, which skips the exclusive tests.
// It calls submitted once its shard jobs are in the pool and returns when
// all of them and the plain go test have ended.
func (g *goTester) runShared(ctx context.Context, p *goTestPass, pool *shardPool, submitted func()) *passRun {
	stopBudget := g.watchCancelBudget(ctx)
	defer stopBudget()
	defer submitted()
	pr := &passRun{p: p}
	plainOnly := !g.passUsesShardPool(p)
	if !plainOnly && strings.Contains(p.args.run, "/") {
		if g.slice.active() {
			fmt.Fprintf(p.out, "gotest: AMBI_TEST_SHARD_SLICE=%s cannot be combined with subtest -run %q\n", g.slice, p.args.run)
			submitted()
			pr.rc = 1
			return pr
		}
		fmt.Fprintf(p.out, "gotest: -run %q selects subtests; running go test unsharded\n", p.args.run)
		plainOnly = true
	}
	pkgs, err := g.listPackages(ctx, p)
	if err != nil {
		// go test reports the problem itself.
		submitted()
		pr.rc = g.goTest(ctx, p.sharedEnv, p.all(), p.out)
		return pr
	}
	var sharded, plain []listedPackage
	for _, lp := range pkgs {
		if !plainOnly && g.shouldShardPackage(p, lp) {
			sharded = append(sharded, lp)
		} else {
			plain = append(plain, lp)
		}
	}
	if g.slice.active() && g.slice.index > 1 && len(plain) > 0 {
		fmt.Fprintf(p.out, "gotest: slice %s: skipping %d unsharded packages (covered by slice 1/%d)\n", g.slice, len(plain), g.slice.total)
		plain = nil
	}
	if pr.plain, err = g.plainExclusives(p, plain); err != nil {
		fmt.Fprintf(p.out, "gotest: %v\n", err)
		submitted()
		pr.rc = 1
		return pr
	}

	pr.plainOnly = plainOnly
	pr.plainPkgs = plain
	var obs *plainDurationObserver
	restRC := make(chan int, 1)
	if len(plain) > 0 {
		args := slices.Clone(p.args.flags)
		if pr.plain.re != "" {
			args = append(args, "-skip", pr.plain.re)
		}
		for _, lp := range plain {
			args = append(args, lp.ImportPath)
		}
		obs = &plainDurationObserver{dst: p.out}
		go func() { restRC <- g.goTestWithObserver(ctx, p.sharedEnv, args, p.out, obs) }()
	} else {
		restRC <- 0
	}
	ok := true
	for _, lp := range sharded {
		sr, early := g.prepareSharded(ctx, p, lp)
		if sr == nil {
			ok = ok && early
			continue
		}
		pr.runs = append(pr.runs, sr)
		sr.submit(ctx, pool, g.test2json(ctx), g.cancelBudgetDeadline)
	}
	submitted()
	for _, sr := range pr.runs {
		sr.wg.Wait()
	}
	pr.rc = <-restRC
	pr.plainRC = pr.rc
	if obs != nil {
		pr.plainDurations = obs.durations
	}
	if pr.rc == 0 && !ok {
		pr.rc = 1
	}
	return pr
}

func compileTopRunPattern(run string) (top *regexp.Regexp, rest string, ok bool) {
	elems := splitRunPattern(run)
	re, err := regexp.Compile(elems[0])
	if err != nil {
		return nil, "", false
	}
	if len(elems) > 1 {
		rest = "/" + strings.Join(elems[1:], "/")
	}
	return re, rest, true
}

// plainExclusives finds the exclusive tests of the packages a pass runs in
// a plain go test, within the top-level part of its -run.
func (g *goTester) plainExclusives(p *goTestPass, plain []listedPackage) (plainExclusive, error) {
	var pe plainExclusive
	var top *regexp.Regexp
	if p.args.run != "" {
		var ok bool
		top, pe.runRest, ok = compileTopRunPattern(p.args.run)
		if !ok {
			// go test reports the bad pattern.
			return pe, nil
		}
	}
	names := map[string]bool{}
	tests := map[string]map[string]bool{}
	for _, lp := range plain {
		sc, err := scanTestFiles(lp.Dir, lp.testFiles(), g.exclPkg)
		if err != nil {
			return pe, err
		}
		tests[lp.ImportPath] = sc.Tests
		for n := range sc.Exclusive {
			if top == nil || top.MatchString(n) {
				names[n] = true
			}
		}
	}
	if len(names) == 0 {
		return pe, nil
	}
	pe.re = FormatTestRunRegex(slices.Sorted(maps.Keys(names)))
	pe.expected = map[string][]string{}
	for _, lp := range plain {
		// -skip also skips a test of another package with the same name;
		// the exclusive phase runs those too.
		var exp []string
		for n := range names {
			if tests[lp.ImportPath][n] {
				exp = append(exp, n)
			}
		}
		if len(exp) > 0 {
			slices.Sort(exp)
			pe.pkgs = append(pe.pkgs, lp)
			pe.expected[lp.ImportPath] = exp
		}
	}
	return pe, nil
}

// splitRunPattern splits a -run pattern at its unbracketed slashes, as the
// testing package does.
func splitRunPattern(re string) []string {
	var elems []string
	cs, cp := 0, 0
	start := 0
	for i := 0; i < len(re); i++ {
		switch re[i] {
		case '[':
			cs++
		case ']':
			if cs--; cs < 0 {
				cs = 0
			}
		case '(':
			if cs == 0 {
				cp++
			}
		case ')':
			if cs == 0 {
				cp--
			}
		case '\\':
			i++
		case '/':
			if cs == 0 && cp == 0 {
				elems = append(elems, re[start:i])
				start = i + 1
			}
		}
	}
	return append(elems, re[start:])
}

// runExclusive runs the exclusive tests of one pass, one process at a time,
// then evaluates its sharded packages. It returns the pass's result and
// how long its exclusive tests took.
func (g *goTester) runExclusive(ctx context.Context, pr *passRun) (int, time.Duration) {
	stopBudget := g.watchCancelBudget(ctx)
	defer stopBudget()
	p := pr.p
	rc := pr.rc
	start := g.now()
	n := 0
	for _, names := range pr.plain.expected {
		n += len(names)
	}
	for _, sr := range pr.runs {
		n += len(sr.plan.Exclusive)
	}
	for _, sr := range pr.runs {
		if len(sr.plan.Exclusive) > 0 && ctx.Err() == nil {
			fmt.Fprintf(p.out, "gotest: %s: exclusive phase: %d tests\n", sr.variant, len(sr.plan.Exclusive))
			cfg := sr.cfg
			cfg.env = p.exclEnv
			cfg.cancelDeadline = g.cancelBudgetDeadline
			spec := newShardSpec("exclusive", "exclusive", sr.plan.Exclusive, sr.expected)
			sr.results = append(sr.results, runShard(ctx, cfg, spec))
		}
		if !g.finishSharded(ctx, sr) && rc == 0 {
			rc = 1
		}
	}
	plainExclRC := 0
	if pr.plain.re != "" && ctx.Err() == nil {
		plainExclRC = g.runPlainExclusive(ctx, pr)
		if plainExclRC != 0 && rc == 0 {
			rc = plainExclRC
		}
	}
	g.recordPlainDurations(ctx, pr, plainExclRC)
	if n == 0 {
		return rc, 0
	}
	return rc, g.now().Sub(start)
}

// recordPlainDurations persists normalized plain-batch durations for small
// packages that crossed the auto-sharding trigger (including hysteresis after
// a previous demotion). It runs on the main goroutine in runExclusive so
// duration history files are never written concurrently.
func (g *goTester) recordPlainDurations(ctx context.Context, pr *passRun, plainExclRC int) {
	p := pr.p
	if pr.plainRC != 0 || (pr.plain.re != "" && plainExclRC != 0) || ctx.Err() != nil ||
		pr.plainOnly || p.shards <= 1 || len(pr.plainPkgs) == 0 ||
		g.slice.active() || g.stateDir == "" || len(g.shardPkgs) > 0 ||
		strings.Contains(p.args.run, "/") || len(pr.plainDurations) == 0 {
		return
	}
	count, _ := strconv.Atoi(p.args.count)
	divisor := float64(max(1, count))
	for _, lp := range pr.plainPkgs {
		dur, ok := pr.plainDurations[lp.ImportPath]
		if !ok || dur <= 0 {
			continue
		}
		normDur := dur / divisor
		_, variant := g.packageVariant(p, lp)
		histPath := durationHistoryPath(g.stateDir, variant)
		old, err := loadDurationHistory(histPath, lp.ImportPath, variant)
		if err != nil {
			fmt.Fprintf(p.out, "gotest: ignoring %v\n", err)
			old = nil
		}
		trigger := autoShardDurationThreshold
		if old != nil && old.DemotedPlainDuration > 0 {
			trigger = max(trigger, old.DemotedPlainDuration*(1+autoShardGrowthRatio))
		}
		if normDur < trigger {
			continue
		}
		next := &durationHistory{
			Version:       shardPlanVersion,
			Package:       lp.ImportPath,
			Variant:       variant,
			Updated:       g.now().UTC().Format(time.RFC3339),
			PlainDuration: normDur,
			TestFileCount: len(lp.testFiles()),
		}
		if old != nil {
			next.Tests = maps.Clone(old.Tests)
			next.Parallel = slices.Clone(old.Parallel)
			next.PeakRSS = old.PeakRSS
			next.DemotedPlainDuration = old.DemotedPlainDuration
		}
		if err := writeDurationHistory(histPath, next); err != nil {
			fmt.Fprintf(p.out, "gotest: write %s: %v\n", histPath, err)
		}
	}
}

// goTestEvent is one line of go test -json output.
type goTestEvent struct {
	Action     string
	Package    string
	ImportPath string
	Test       string
	Output     string
}

// runPlainExclusive runs the exclusive tests of the packages a pass ran in
// a plain go test: one go test -p 1 over the packages that have a test of
// one of the names, with the pass's flags. Every expected name has to report
// a result, as in a shard.
func (g *goTester) runPlainExclusive(ctx context.Context, pr *passRun) int {
	stopBudget := g.watchCancelBudget(ctx)
	defer stopBudget()
	p, pe := pr.p, pr.plain
	if ctx.Err() != nil {
		fmt.Fprintf(p.out, "gotest: go test: %v\n", ctx.Err())
		return 1
	}
	args := append(slices.Clone(p.args.otherFlags), "-json", "-p", "1", "-run", pe.re+pe.runRest)
	for _, lp := range pe.pkgs {
		args = append(args, lp.ImportPath)
	}
	fmt.Fprintf(p.out, "gotest: exclusive phase: go test -p 1 -run %s %s\n", shellQuote(pe.re+pe.runRest), strings.Join(args[len(args)-len(pe.pkgs):], " "))
	pipeR, pipeW := io.Pipe()
	cmd := exec.CommandContext(ctx, "go", append([]string{"test"}, args...)...)
	cmd.Dir = g.repoDir
	cmd.Env = p.exclEnv
	cmd.Stdout = pipeW
	var stderr syncBuffer
	cmd.Stderr = &stderr
	setProcessGroup(cmd)
	var group processGroup
	cmd.Cancel = func() error {
		if ctx.Err() != nil {
			g.cancelBudgetDeadline(ctx)
		}
		group.terminate(cmd.Process)
		return nil
	}
	cmd.WaitDelay = gotestWaitDelay
	if err := cmd.Start(); err != nil {
		_ = pipeW.Close()
		_ = pipeR.Close()
		fmt.Fprintf(p.out, "gotest: go test: %v\n", err)
		return 1
	}
	type key struct{ pkg, test string }
	status := map[key]string{}
	output := map[key][]string{}
	decodeDone := make(chan struct{})
	go func() {
		defer close(decodeDone)
		defer pipeR.Close()
		dec := json.NewDecoder(pipeR)
		for {
			var ev goTestEvent
			if err := dec.Decode(&ev); err != nil {
				if err != io.EOF {
					fmt.Fprintf(p.out, "gotest: go test -json: %v\n", err)
					_, _ = io.Copy(p.out, pipeR)
				}
				break
			}
			top, _, sub := strings.Cut(ev.Test, "/")
			k := key{ev.Package, top}
			switch {
			case ev.Action == "build-output":
				_, _ = io.WriteString(p.out, ev.Output)
			case ev.Action == "output" && ev.Test == "":
				if ev.Output != "PASS\n" {
					_, _ = io.WriteString(p.out, ev.Output)
				}
			case ev.Action == "output":
				output[k] = append(output[k], ev.Output)
			case !sub && (ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip") && ev.Test != "":
				if status[k] != "fail" {
					status[k] = ev.Action
				}
			}
		}
	}()
	waitErr := cmd.Wait()
	_ = pipeW.Close()
	<-decodeDone
	group.stopRestWithDeadline(cmd.Process, gotestTermGrace, stopKillDeadline(g.cancelBudgetDeadline(ctx)))
	_, _ = p.out.Write(stderr.Bytes())

	rc := 0
	var exitErr *exec.ExitError
	switch {
	case waitErr == nil:
	case errors.As(waitErr, &exitErr):
		rc = exitErr.ExitCode()
	default:
		fmt.Fprintf(p.out, "gotest: go test: %v\n", waitErr)
		rc = 1
	}
	for _, lp := range pe.pkgs {
		rel, err := filepath.Rel(g.repoDir, lp.Dir)
		if err != nil {
			rel = lp.ImportPath
		}
		var missing []string
		for _, n := range pe.expected[lp.ImportPath] {
			k := key{lp.ImportPath, n}
			switch status[k] {
			case "":
				missing = append(missing, n)
			case "fail":
				for _, line := range output[k] {
					_, _ = io.WriteString(p.out, line)
				}
				fmt.Fprintf(p.out, "    rerun: %s\n", rerunCommand(p, filepath.ToSlash(rel), "^"+n+"$"+pe.runRest))
			}
		}
		if len(missing) > 0 && ctx.Err() == nil {
			fmt.Fprintf(p.out, "gotest: exclusive phase: %s: %d tests did not report a result: %s\n", lp.ImportPath, len(missing), abbreviateNames(missing))
			if rc == 0 {
				rc = 1
			}
		}
	}
	return rc
}

const maxPlainObserverLineBytes = 4096

// plainDurationObserver passes writes straight through to dst with no extra
// buffering delay while scanning complete lines (bounded to 4096 bytes) for
// non-cached package durations. It is single-writer and lock-free.
type plainDurationObserver struct {
	dst       io.Writer
	line      []byte
	overflow  bool
	durations map[string]float64
}

func (o *plainDurationObserver) Write(p []byte) (int, error) {
	n, err := o.dst.Write(p)
	o.feed(p[:n])
	return n, err
}

func (o *plainDurationObserver) feed(p []byte) {
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			o.appendFragment(p)
			return
		}
		o.appendFragment(p[:i])
		o.commitLine()
		p = p[i+1:]
	}
}

func (o *plainDurationObserver) appendFragment(chunk []byte) {
	if o.overflow {
		return
	}
	if len(o.line)+len(chunk) > maxPlainObserverLineBytes {
		o.overflow = true
		o.line = o.line[:0]
		return
	}
	o.line = append(o.line, chunk...)
}

func (o *plainDurationObserver) commitLine() {
	if !o.overflow && len(o.line) > 0 {
		if pkg, secs, ok := parseGoTestPackageDuration(string(o.line)); ok {
			if o.durations == nil {
				o.durations = map[string]float64{}
			}
			o.durations[pkg] = secs
		}
	}
	o.line = o.line[:0]
	o.overflow = false
}

func (o *plainDurationObserver) flush() {
	o.commitLine()
}

// parseGoTestPackageDuration parses a passing non-cached `go test` summary
// line ("ok  \t<pkg>\t<dur>[\tcoverage: ...]").
func parseGoTestPackageDuration(line string) (pkg string, secs float64, ok bool) {
	line = strings.TrimRight(line, "\r\n")
	rest, found := strings.CutPrefix(line, "ok  \t")
	if !found {
		return "", 0, false
	}
	pkg, rest, found = strings.Cut(rest, "\t")
	if !found || pkg == "" {
		return "", 0, false
	}
	if strings.Contains(rest, "(cached)") ||
		strings.Contains(rest, "[no tests to run]") ||
		strings.Contains(rest, "[no test files]") ||
		strings.Contains(rest, "[no fuzz tests to fuzz]") ||
		strings.Contains(rest, "[-fuzz ") {
		return "", 0, false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", 0, false
	}
	tok := fields[0]
	divisor := 1.0
	num, hasUnit := strings.CutSuffix(tok, "ms")
	if hasUnit {
		divisor = 1000
	} else if num, hasUnit = strings.CutSuffix(tok, "s"); !hasUnit {
		return "", 0, false
	}
	v, err := strconv.ParseFloat(num, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return "", 0, false
	}
	return pkg, v / divisor, true
}

// goTest runs a plain go test.
func (g *goTester) goTest(ctx context.Context, env, args []string, out io.Writer) int {
	return g.goTestWithObserver(ctx, env, args, out, nil)
}

func (g *goTester) goTestWithObserver(ctx context.Context, env, args []string, out io.Writer, obs *plainDurationObserver) int {
	stopBudget := g.watchCancelBudget(ctx)
	defer stopBudget()
	if ctx.Err() != nil {
		fmt.Fprintf(out, "gotest: go test: %v\n", ctx.Err())
		return 1
	}
	pipeR, pipeW := io.Pipe()
	cmd := exec.CommandContext(ctx, "go", append([]string{"test"}, args...)...)
	cmd.Dir = g.repoDir
	cmd.Env = env
	cmd.Stdout = pipeW
	cmd.Stderr = pipeW
	setProcessGroup(cmd)
	var group processGroup
	cmd.Cancel = func() error {
		if ctx.Err() != nil {
			g.cancelBudgetDeadline(ctx)
		}
		group.terminate(cmd.Process)
		return nil
	}
	cmd.WaitDelay = gotestWaitDelay
	if err := cmd.Start(); err != nil {
		_ = pipeW.Close()
		_ = pipeR.Close()
		fmt.Fprintf(out, "gotest: go test: %v\n", err)
		return 1
	}
	dst := out
	if obs != nil {
		dst = obs
	}
	copyDone := make(chan struct{})
	go func() {
		defer close(copyDone)
		defer pipeR.Close()
		_, _ = io.Copy(dst, pipeR)
	}()
	err := cmd.Wait()
	_ = pipeW.Close()
	<-copyDone
	if obs != nil {
		obs.flush()
	}
	group.stopRestWithDeadline(cmd.Process, gotestTermGrace, stopKillDeadline(g.cancelBudgetDeadline(ctx)))
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exitErr):
		return exitErr.ExitCode()
	default:
		fmt.Fprintf(out, "gotest: go test: %v\n", err)
		return 1
	}
}

func (g *goTester) runCaptured(ctx context.Context, dir string, env []string, combineStderr bool, name string, args ...string) ([]byte, error) {
	stopBudget := g.watchCancelBudget(ctx)
	defer stopBudget()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr syncBuffer
	cmd.Stdout = &stdout
	if combineStderr {
		cmd.Stderr = &stdout
	} else {
		cmd.Stderr = &stderr
	}
	setProcessGroup(cmd)
	var group processGroup
	cmd.Cancel = func() error {
		if ctx.Err() != nil {
			g.cancelBudgetDeadline(ctx)
		}
		group.terminate(cmd.Process)
		return nil
	}
	cmd.WaitDelay = gotestWaitDelay
	err := cmd.Run()
	if cmd.Process != nil {
		group.stopRestWithDeadline(cmd.Process, gotestTermGrace, stopKillDeadline(g.cancelBudgetDeadline(ctx)))
	}
	if err != nil {
		if !combineStderr {
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				if b := stderr.Bytes(); len(b) > 0 {
					exitErr.Stderr = b
				}
			}
		}
		return stdout.Bytes(), err
	}
	return stdout.Bytes(), nil
}

func (g *goTester) listPackages(ctx context.Context, p *goTestPass) ([]listedPackage, error) {
	args := []string{"list", "-json=ImportPath,Dir,TestGoFiles,XTestGoFiles"}
	if p.args.tags != "" {
		args = append(args, "-tags", p.args.tags)
	}
	args = append(args, p.args.patterns...)
	out, err := g.runCaptured(ctx, g.repoDir, p.env, false, "go", args...)
	if err != nil {
		return nil, err
	}
	var pkgs []listedPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var lp listedPackage
		if err := dec.Decode(&lp); err != nil {
			return nil, err
		}
		pkgs = append(pkgs, lp)
	}
	return pkgs, nil
}

func parseTest2JSONPath(out []byte) (string, bool) {
	p := strings.TrimSpace(string(out))
	if p == "" || strings.ContainsAny(p, "\r\n") {
		return "", false
	}
	return p, true
}

// test2json returns the argv prefix of the converter: the tool binary when
// go tool -n can name it, otherwise go tool test2json.
func (g *goTester) test2json(ctx context.Context) []string {
	g.test2jsonOnce.Do(func() {
		g.test2jsonArgv = []string{"go", "tool", "test2json"}
		if out, err := g.runCaptured(ctx, g.repoDir, nil, false, "go", "tool", "-n", "test2json"); err == nil {
			if p, ok := parseTest2JSONPath(out); ok {
				if _, err := os.Stat(p); err == nil {
					g.test2jsonArgv = []string{p}
				}
			}
		}
	})
	return g.test2jsonArgv
}

// shardedRun is one sharded package of one pass.
type shardedRun struct {
	pass     *goTestPass
	pkg      listedPackage
	rel      string
	variant  string
	start    time.Time
	binDir   string
	cfg      shardRunConfig
	plan     *shardPlan
	planPath string
	logDir   string
	keepLogs bool
	hist     *durationHistory
	histPath string
	specs    []shardSpec
	expected map[string]bool
	// priority orders the specs in the pool: predicted seconds.
	priority []float64
	results  []*shardResult
	wg       sync.WaitGroup
}

// prepareSharded builds the test binary of one package once, lists its
// tests and plans the shards. A nil run means the package needs no shards;
// ok then tells whether it passed, and the report is already in p.out.
func (g *goTester) prepareSharded(ctx context.Context, p *goTestPass, lp listedPackage) (sr *shardedRun, ok bool) {
	start := g.now()
	fail := func(format string, a ...any) (*shardedRun, bool) {
		var b bytes.Buffer
		fmt.Fprintf(&b, format, a...)
		fmt.Fprintf(&b, "FAIL\t%s\t%.3fs\n", lp.ImportPath, g.now().Sub(start).Seconds())
		_, _ = p.out.Write(b.Bytes())
		return nil, false
	}

	rel, variant := g.packageVariant(p, lp)

	// The binary's path must not contain "ambi-test": the benchmark's busy
	// check skips such command lines as the runner's own (D3403).
	binDir, err := os.MkdirTemp("", "ambi-shard-*")
	if err != nil {
		return fail("gotest: %v\n", err)
	}
	keepBin := false
	defer func() {
		if !keepBin {
			_ = os.RemoveAll(binDir)
		}
	}()
	bin := filepath.Join(binDir, path.Base(lp.ImportPath)+".test")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := []string{"test", "-c", "-o", bin}
	if p.args.race {
		build = append(build, "-race")
	}
	if p.args.tags != "" {
		build = append(build, "-tags", p.args.tags)
	}
	build = append(build, lp.ImportPath)
	if out, err := g.capture(ctx, p, g.repoDir, "go", build...); err != nil {
		return fail("%s", out)
	}
	if _, err := os.Stat(bin); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(p.out, "?   \t%s\t[no test files]\n", lp.ImportPath)
		return nil, true
	}

	listRE := p.args.run
	if listRE == "" {
		listRE = ".*"
	}
	listOut, err := g.capture(ctx, p, lp.Dir, bin, "-test.list", listRE)
	if err != nil {
		return fail("%sgotest: %s -test.list: %v\n", listOut, rel, err)
	}
	tests, examples := parseTestList(listOut)
	sc, err := scanTestFiles(lp.Dir, lp.testFiles(), g.exclPkg)
	if err != nil {
		return fail("gotest: %v\n", err)
	}
	set := shardTestSet{Tests: tests, Examples: examples, Runnable: sc.Runnable, Parallel: map[string]bool{}, Exclusive: map[string]bool{}}
	for _, t := range tests {
		if sc.Parallel[t] {
			set.Parallel[t] = true
		}
		if sc.Exclusive[t] {
			set.Exclusive[t] = true
		}
	}
	if len(tests)+len(examples) == 0 {
		fmt.Fprintf(p.out, "ok  \t%s\t%.3fs [no tests to run]\n", lp.ImportPath, g.now().Sub(start).Seconds())
		return nil, true
	}
	if g.slice.active() {
		set = sliceTestSet(set, g.slice)
		if len(set.Tests)+len(set.Examples) == 0 {
			fmt.Fprintf(p.out, "ok  \t%s\t%.3fs [no tests in slice %s]\n", lp.ImportPath, g.now().Sub(start).Seconds(), g.slice)
			return nil, true
		}
	}

	histPath := durationHistoryPath(g.stateDir, variant)
	var hist *durationHistory
	if !g.slice.active() {
		hist, err = loadDurationHistory(histPath, lp.ImportPath, variant)
		if err != nil {
			fmt.Fprintf(p.out, "gotest: ignoring %v\n", err)
			hist = nil
		}
	}
	var plan *shardPlan
	if g.replay != nil && g.replay.Package == lp.ImportPath && g.replay.Variant == variant {
		plan, err = g.replay.forReplay(g.replayPath, set)
		if err != nil {
			return fail("gotest: %v\n", err)
		}
		g.replayMu.Lock()
		g.replayed = true
		g.replayMu.Unlock()
	} else {
		plan = planShards(lp.ImportPath, variant, set, p.shards, hist)
	}

	logDir, keepLogs, err := g.shardLogDir(variant)
	if err != nil {
		return fail("gotest: %v\n", err)
	}
	planPath := filepath.Join(logDir, "plan.json")
	if data, err := json.MarshalIndent(plan, "", "  "); err == nil {
		_ = os.WriteFile(planPath, append(data, '\n'), 0o644)
	}

	expected := map[string]bool{}
	for _, n := range set.expected() {
		expected[n] = true
	}
	sr = &shardedRun{
		pass: p, pkg: lp, rel: rel, variant: variant, start: start, binDir: binDir, expected: expected,
		plan: plan, planPath: planPath, logDir: logDir, keepLogs: keepLogs, hist: hist, histPath: histPath,
		cfg: shardRunConfig{bin: bin, dir: lp.Dir, pkg: lp.ImportPath, env: p.sharedEnv, timeout: p.args.timeout, logDir: logDir},
	}
	if p.args.count != "" {
		sr.cfg.extraArgs = []string{"-test.count=" + p.args.count}
	}
	for i, names := range plan.Shards {
		if len(names) > 0 {
			sr.specs = append(sr.specs, newShardSpec(fmt.Sprintf("shard %d", i+1), fmt.Sprintf("shard-%d", i+1), names, expected))
			prio := 1e6
			if plan.Predicted != nil {
				prio = plan.Predicted[i]
			}
			sr.priority = append(sr.priority, prio)
		}
	}
	if len(plan.Lane) > 0 {
		// The lane always goes first. Its length is not in the history: a
		// parallel test's reported time leaves out its parallel subtests
		// (stage 0: 4 s reported, about 130 s of wall time under -race).
		sr.specs = append(sr.specs, newShardSpec("parallel lane", "lane", plan.Lane, expected))
		sr.priority = append(sr.priority, 1e9)
	}
	lane := ""
	if len(plan.Lane) > 0 {
		lane = fmt.Sprintf(" + a lane of %d parallel tests", len(plan.Lane))
	}
	if len(plan.Exclusive) > 0 {
		lane += fmt.Sprintf(" + %d exclusive tests", len(plan.Exclusive))
	}
	sliceTag := ""
	if g.slice.active() {
		sliceTag = fmt.Sprintf(" [slice %s]", g.slice)
	}
	fmt.Fprintf(p.out, "gotest: %s%s: %d serial tests and examples in %d shards%s (%s plan), logs in %s\n",
		variant, sliceTag, len(plan.names())-len(plan.Lane)-len(plan.Exclusive), len(plan.Shards), lane, plan.Method, logDir)
	keepBin = true
	return sr, true
}

// submit queues the shard processes of sr in the pool, weighted by the peak
// memory of one process in the last passing run, or an estimate.
func (sr *shardedRun) submit(ctx context.Context, pool *shardPool, test2json []string, cancelDeadline func(context.Context) time.Time) {
	sr.cfg.test2json = test2json
	sr.cfg.cancelDeadline = cancelDeadline
	sr.results = make([]*shardResult, len(sr.specs))
	weight := uint64(plainProcBytes)
	if sr.pass.args.race {
		weight = raceProcBytes
	}
	if sr.hist != nil && sr.hist.PeakRSS > 0 {
		weight = sr.hist.PeakRSS + sr.hist.PeakRSS/4
	}
	sr.wg.Add(len(sr.specs))
	for i, spec := range sr.specs {
		pool.submit(poolJob{priority: sr.priority[i], weight: weight, run: func() {
			defer sr.wg.Done()
			sr.results[i] = runShard(ctx, sr.cfg, spec)
		}})
	}
}

// finishSharded evaluates the shards of sr, writes the report to its pass
// and records the durations of a passing run. It reports whether the
// package passed.
func (g *goTester) finishSharded(ctx context.Context, sr *shardedRun) bool {
	defer os.RemoveAll(sr.binDir)
	var report bytes.Buffer
	ok := true
	count, _ := strconv.Atoi(sr.pass.args.count)
	measured := map[string]float64{}
	var paused, walls []string
	var totalRSS, peakRSS uint64
	for _, r := range sr.results {
		walls = append(walls, fmt.Sprintf("%s %.1fs (cpu %.0fs, rss %.1f GiB)", r.spec.file, r.wall.Seconds(), r.cpu.Seconds(), float64(r.maxRSS)/(1<<30)))
		if r.spec.file != "exclusive" {
			// The exclusive process ran alone, not alongside the others.
			totalRSS += r.maxRSS
		}
		peakRSS = max(peakRSS, r.maxRSS)
		// Check the union against discovery, independently of the per-shard
		// specs. A missing process cannot report its own missing tests.
		for n := range r.status {
			if _, seen := measured[n]; seen || !sr.expected[n] {
				fmt.Fprintf(&report, "gotest: %s: duplicate or unexpected result for %s\n", r.spec.label, n)
				ok = false
			}
			measured[n] = r.elapsed[n]
		}
		for n, runs := range r.runs {
			want := max(1, count)
			if strings.HasPrefix(n, "Example") {
				want = 1 // go test runs examples only once, even with -count.
			}
			if runs.started != want || runs.finished != want {
				fmt.Fprintf(&report, "gotest: %s: %s started %d times and finished %d times, want %d\n", r.spec.label, n, runs.started, runs.finished, want)
				ok = false
			}
		}
		for n := range r.paused {
			paused = append(paused, n)
		}
		v := evaluateShard(r)
		if v.ok() {
			continue
		}
		ok = false
		g.reportShard(&report, sr, r, v)
	}
	var missing []string
	for n := range sr.expected {
		if _, seen := measured[n]; !seen {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		fmt.Fprintf(&report, "gotest: %d tests did not report a result across all shards: %s\n", len(missing), abbreviateNames(missing))
		ok = false
	}
	fmt.Fprintf(sr.pass.out, "gotest: %s: %s; peak rss sum %.1f GiB\n", sr.variant, strings.Join(walls, ", "), float64(totalRSS)/(1<<30))
	elapsed := g.now().Sub(sr.start).Seconds()
	if !ok {
		if ctx.Err() == nil {
			fmt.Fprintf(&report, "gotest: rerun this assignment with AMBI_TEST_SHARD_PLAN=%s; logs in %s\n", sr.planPath, sr.logDir)
		}
		fmt.Fprintf(&report, "FAIL\t%s\t%.3fs (shards=%d)\n", sr.pkg.ImportPath, elapsed, len(sr.plan.Shards))
		_, _ = sr.pass.out.Write(report.Bytes())
		return false
	}
	fmt.Fprintf(&report, "ok  \t%s\t%.3fs (shards=%d)\n", sr.pkg.ImportPath, elapsed, len(sr.plan.Shards))
	if !g.slice.active() {
		if next, changed := mergeDurationHistory(sr.hist, sr.pkg.ImportPath, sr.variant, measured, paused, peakRSS, len(sr.pkg.testFiles()), g.now()); changed {
			if err := writeDurationHistory(sr.histPath, next); err != nil {
				fmt.Fprintf(&report, "gotest: write %s: %v\n", sr.histPath, err)
			}
		}
	}
	_, _ = sr.pass.out.Write(report.Bytes())
	if !sr.keepLogs {
		_ = os.RemoveAll(sr.logDir)
	}
	return true
}

func newShardSpec(label, file string, names []string, expected map[string]bool) shardSpec {
	s := shardSpec{label: label, file: file, names: names}
	for _, n := range names {
		if expected[n] {
			s.expected = append(s.expected, n)
		}
	}
	return s
}

// reportShard writes what went wrong in one shard: the output of each
// failed test with a command that reruns it, the tests that never reported,
// and the end of the raw output when the process died.
func (g *goTester) reportShard(w io.Writer, sr *shardedRun, r *shardResult, v shardVerdict) {
	fmt.Fprintf(w, "=== gotest: %s %s (%d names, %.1fs)", sr.variant, r.spec.label, len(r.spec.names), r.wall.Seconds())
	if v.problem != "" {
		fmt.Fprintf(w, ": %s", v.problem)
	}
	fmt.Fprintln(w)
	for _, n := range v.failed {
		for _, line := range r.output[n] {
			_, _ = io.WriteString(w, line)
		}
		fmt.Fprintf(w, "    rerun: %s\n", rerunCommand(sr.pass, sr.rel, "^"+n+"$"))
	}
	if len(v.notRun) > 0 {
		fmt.Fprintf(w, "gotest: %s: %d tests did not report a result: %s\n", r.spec.label, len(v.notRun), abbreviateNames(v.notRun))
		var running []string
		for n, runs := range r.runs {
			if runs.started > runs.finished {
				running = append(running, n)
			}
		}
		slices.Sort(running)
		if len(running) > 0 {
			fmt.Fprintf(w, "gotest: %s: running when the process ended: %s\n", r.spec.label, strings.Join(running, " "))
		}
	}
	if len(v.unexpected) > 0 {
		fmt.Fprintf(w, "gotest: %s: ran names it was not given: %s\n", r.spec.label, abbreviateNames(v.unexpected))
	}
	// Exit status 1 is an ordinary test failure; anything else (a panic,
	// a timeout, a race found at exit) may have printed outside any test.
	if v.problem != "" || len(v.notRun) > 0 || (r.exitCode != 0 && r.exitCode != 1) {
		fmt.Fprintf(w, "--- last %d lines of %s.log:\n", len(r.tail), r.spec.file)
		for _, line := range r.tail {
			_, _ = io.WriteString(w, line)
		}
	}
}

// rerunCommand is a go test command line that reruns tests of a pass.
func rerunCommand(p *goTestPass, rel, runRE string) string {
	var b strings.Builder
	for _, a := range p.assign {
		b.WriteString(a + " ")
	}
	b.WriteString("go test")
	if p.args.race {
		b.WriteString(" -race")
	}
	if p.args.tags != "" {
		b.WriteString(" -tags " + shellQuote(p.args.tags))
	}
	b.WriteString(" -run " + shellQuote(runRE) + " ./" + rel)
	return b.String()
}

// shardLogDir returns a fresh directory for one package's shard logs and
// whether to keep it after a pass.
func (g *goTester) shardLogDir(variant string) (string, bool, error) {
	if g.keepLogDir == "" {
		dir, err := os.MkdirTemp("", "ambi-shard-logs-*")
		return dir, false, err
	}
	base := filepath.Join(g.keepLogDir, variant)
	dir := base
	for i := 2; ; i++ {
		err := os.MkdirAll(filepath.Dir(dir), 0o755)
		if err == nil {
			err = os.Mkdir(dir, 0o755)
		}
		if err == nil {
			return dir, true, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", false, err
		}
		dir = fmt.Sprintf("%s-%d", base, i)
	}
}

// capture runs a command with the pass's environment and returns its
// combined output.
func (g *goTester) capture(ctx context.Context, p *goTestPass, dir, name string, args ...string) (string, error) {
	out, err := g.runCaptured(ctx, dir, append(slices.Clone(p.env), "PWD="+dir), true, name, args...)
	return string(out), err
}

// poolJob is one shard process waiting for room in the pool.
type poolJob struct {
	priority float64
	weight   uint64
	run      func()
}

// shardPool runs the shard processes of every pass, the highest priority
// first, as long as they fit under the memory budget and process limit
// (D3403). A job that fits nothing still starts when nothing else runs.
type shardPool struct {
	budget    uint64
	maxProcs  int
	submitCh  chan poolJob
	closeOnce sync.Once
}

func newShardPool(budget uint64, maxProcs int) *shardPool {
	return &shardPool{budget: budget, maxProcs: max(1, maxProcs), submitCh: make(chan poolJob, 64)}
}

func (p *shardPool) submit(j poolJob) { p.submitCh <- j }

// close ends submissions; run returns once the queued jobs have finished.
func (p *shardPool) close() { p.closeOnce.Do(func() { close(p.submitCh) }) }

func (p *shardPool) run() {
	var queue []poolJob
	var running int
	var used uint64
	done := make(chan poolJob)
	in := p.submitCh
	for {
		// Stable, so jobs of equal priority keep the order they came in.
		slices.SortStableFunc(queue, func(a, b poolJob) int { return cmp.Compare(b.priority, a.priority) })
		for len(queue) > 0 {
			j := queue[0]
			if running > 0 && (running >= p.maxProcs || (p.budget > 0 && used+j.weight > p.budget)) {
				break
			}
			queue = queue[1:]
			running++
			used += j.weight
			go func() {
				j.run()
				done <- j
			}()
		}
		if in == nil && len(queue) == 0 && running == 0 {
			return
		}
		select {
		case j, ok := <-in:
			if !ok {
				in = nil
				continue
			}
			queue = append(queue, j)
			// Take the rest of a burst before starting any, so priority
			// orders the jobs a package submits together.
		drain:
			for {
				select {
				case j, ok := <-in:
					if !ok {
						in = nil
						break drain
					}
					queue = append(queue, j)
				default:
					break drain
				}
			}
		case j := <-done:
			running--
			used -= j.weight
		}
	}
}

// orderedOutput prints the passes in order while they run at the same time:
// the first unfinished pass writes straight through, so a long run shows
// progress, and the later ones are held until it is their turn.
type orderedOutput struct {
	mu      sync.Mutex
	w       io.Writer
	current int
	bufs    []bytes.Buffer
	done    []bool
}

func newOrderedOutput(w io.Writer, n int) *orderedOutput {
	return &orderedOutput{w: w, bufs: make([]bytes.Buffer, n), done: make([]bool, n)}
}

func (o *orderedOutput) writer(i int) io.Writer { return passWriter{o, i} }

// finish marks pass i done and lets the next unfinished pass through.
func (o *orderedOutput) finish(i int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.done[i] = true
	for o.current < len(o.done) && o.done[o.current] {
		o.current++
		if o.current < len(o.bufs) {
			_, _ = o.w.Write(o.bufs[o.current].Bytes())
			o.bufs[o.current] = bytes.Buffer{}
		}
	}
}

type passWriter struct {
	o *orderedOutput
	i int
}

func (pw passWriter) Write(p []byte) (int, error) {
	o := pw.o
	o.mu.Lock()
	defer o.mu.Unlock()
	if pw.i == o.current {
		return o.w.Write(p)
	}
	return o.bufs[pw.i].Write(p)
}

// lockedWriter serializes writes to one writer.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// withLock holds l.mu across fn, passing the underlying writer to avoid
// re-entrant locking.
func (l *lockedWriter) withLock(fn func(w io.Writer)) {
	if fn == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(l.w)
}
