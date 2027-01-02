package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// StepResult holds the normalized outcome of a single step.
type StepResult struct {
	Name    string
	Code    int
	Label   string
	Elapsed time.Duration
}

// NormalizeExitCode maps arbitrary process exit codes into the D2082 0/1/2
// contract.
func NormalizeExitCode(rc int) (code int, label string) {
	switch rc {
	case 0:
		return 0, "pass"
	case 2:
		return 2, "attention"
	default:
		return 1, "fail"
	}
}

// SummarizeExitCodes computes the overall 0/1/2 exit code from step results.
func SummarizeExitCodes(results []StepResult) int {
	overall := 0
	for _, r := range results {
		if r.Code == 1 {
			return 1
		}
		if r.Code == 2 && overall == 0 {
			overall = 2
		}
	}
	return overall
}

// ShouldAdvanceLastPass mirrors D2082's rule: the next daily run compares
// against the last revision whose full daily step list all ran without a
// non-benchmark failure.
func ShouldAdvanceLastPass(planned []string, results []StepResult) bool {
	if len(results) != len(planned) {
		return false
	}
	for _, r := range results {
		if r.Name == "bench" {
			continue
		}
		if r.Code == 1 {
			return false
		}
	}
	return true
}

// Runner executes tiers, steps, status, and accept-bench operations.
type Runner struct {
	Manifest Manifest
	Config   *Config
	RepoDir  string
	StateDir string
	OS       string
	Stdout   io.Writer
	Stderr   io.Writer
	Now      func() time.Time

	// ExecStep optionally overrides external command execution in tests.
	ExecStep func(workDir string, extraEnv []string, out io.Writer, argv []string) int

	// RunBenchFunc optionally overrides benchmark execution in tests.
	RunBenchFunc func(workDir, base string, groups []string, outDir string, out io.Writer) int

	// BenchProbe optionally overrides host power/load/process probes in tests.
	BenchProbe BenchHostProbe

	// ProbeHost optionally overrides host capability probing in tests.
	ProbeHost func(host Host) (bool, string)

	// lockPollInterval optionally overrides the 5s exclusive-lock poll interval in tests.
	lockPollInterval time.Duration

	// stopGrace optionally overrides the grace between SIGTERM and SIGKILL
	// for a stopped step's process group in tests.
	stopGrace time.Duration

	// stepTimeoutFn optionally overrides withStepTimeout per step in tests.
	stepTimeoutFn func(root context.Context, stepName string, timeout time.Duration) (context.Context, context.CancelFunc)

	// docker optionally overrides the docker CLI used to remove a session's
	// containers in tests.
	docker func(ctx context.Context, args ...string) ([]byte, error)

	// remoteHooks optionally overrides remote Linux runner settings in tests.
	remoteHooks *remoteLinuxHooks

	// hostMemBytes optionally overrides physical memory probing in tests.
	hostMemBytes func() uint64
}

func (r *Runner) hostMem() uint64 {
	if r != nil && r.hostMemBytes != nil {
		return r.hostMemBytes()
	}
	return hostMemoryBytes()
}

func NewRunner(manifest Manifest, cfg *Config, repoDir string, stdout, stderr io.Writer) (*Runner, error) {
	stateDir := cfg.Get("AMBI_TEST_STATE_DIR")
	if stateDir == "" {
		return nil, errors.New("AMBI_TEST_STATE_DIR is empty")
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, fmt.Errorf("create state dir %s: %w", stateDir, err)
	}
	absState, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, err
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, err
	}
	return &Runner{
		Manifest: manifest,
		Config:   cfg,
		RepoDir:  absRepo,
		StateDir: absState,
		OS:       runtime.GOOS,
		Stdout:   stdout,
		Stderr:   stderr,
		Now:      time.Now,
	}, nil
}

// ResolveSteps returns the ordered steps to execute, the run name for logs,
// and whether the run counts as a complete daily run for state updates.
func (r *Runner) ResolveSteps(explicitTier string) (tier Tier, steps []string, runName string, fullDaily bool, err error) {
	if explicitTier == "" {
		tier = TierCommit
	} else {
		tier = Tier(explicitTier)
	}
	var tierKey string
	switch tier {
	case TierCommit:
		tierKey = "AMBI_TEST_STEPS_COMMIT"
	case TierStage:
		tierKey = "AMBI_TEST_STEPS_STAGE"
	case TierDaily:
		tierKey = "AMBI_TEST_STEPS_DAILY"
	default:
		return "", nil, "", false, fmt.Errorf("unknown tier or command %q; see scripts/test.sh -h", explicitTier)
	}

	if custom := r.Config.Fields("AMBI_TEST_STEPS"); len(custom) > 0 {
		steps = custom
		if explicitTier != "" {
			runName = explicitTier + "-custom"
		} else {
			runName = "custom"
		}
	} else {
		steps = r.Config.Fields(tierKey)
		runName = string(tier)
	}

	steps = expandStepAliases(steps)
	for _, step := range steps {
		if _, ok := findStep(r.Manifest, step); !ok {
			return "", nil, "", false, fmt.Errorf("unknown step %q; see scripts/test.sh -h", step)
		}
	}
	steps = orderExclusiveBeforeGUI(r.Manifest, steps)

	dailySteps := orderExclusiveBeforeGUI(r.Manifest, expandStepAliases(r.Config.Fields("AMBI_TEST_STEPS_DAILY")))
	fullDaily = tier == TierDaily && slices.Equal(steps, dailySteps)
	return tier, steps, runName, fullDaily, nil
}

type remotePrestartMode int

const (
	remotePrestartNone remotePrestartMode = iota
	remotePrestartBeforeLoop
	remotePrestartAfterIndex
)

type remotePrestartSchedule struct {
	mode       remotePrestartMode
	afterIndex int
}

// planRemotePrestart determines whether remote Linux pre-start should be
// skipped, launched before the step loop, or launched after the last local
// Exclusive step preceding the first gui or gui-if-touched step.
func planRemotePrestart(m Manifest, steps []string) remotePrestartSchedule {
	firstGUI := -1
	for i, name := range steps {
		if name == "gui" || name == "gui-if-touched" {
			firstGUI = i
			break
		}
	}
	if firstGUI <= 0 {
		return remotePrestartSchedule{mode: remotePrestartNone}
	}
	lastExcl := -1
	for i, name := range steps[:firstGUI] {
		if spec, ok := findStep(m, name); ok && spec.Exclusive && spec.Host == HostLocal {
			lastExcl = i
		}
	}
	if lastExcl >= 0 {
		return remotePrestartSchedule{mode: remotePrestartAfterIndex, afterIndex: lastExcl}
	}
	return remotePrestartSchedule{mode: remotePrestartBeforeLoop}
}

// RunTier executes commit, stage, or daily (or a custom AMBI_TEST_STEPS run).
func (r *Runner) RunTier(explicitTier string) int {
	tier, steps, runName, fullDaily, err := r.ResolveSteps(explicitTier)
	if err != nil {
		fmt.Fprintf(r.Stderr, "test.sh: %v\n", err)
		return 1
	}

	revSpec := r.Config.Get("AMBI_TEST_REV")
	if tier == TierDaily && revSpec == "" {
		revSpec = r.Config.Get("AMBI_TEST_DAILY_REV")
		if r.Config.Get("AMBI_TEST_DAILY_FETCH") == "1" && strings.HasPrefix(revSpec, "origin/") {
			branch := strings.TrimPrefix(revSpec, "origin/")
			refspec := fmt.Sprintf("+refs/heads/%s:refs/remotes/origin/%s", branch, branch)
			if err := r.gitRun(r.RepoDir, "fetch", "-q", "origin", refspec); err != nil {
				fmt.Fprintf(r.Stderr, "test.sh: git fetch %s: %v\n", revSpec, err)
				return 1
			}
		}
	}

	stepTimeout, err := ParseStepTimeout(r.Config.Get("AMBI_TEST_STEP_TIMEOUT"))
	if err != nil {
		fmt.Fprintf(r.Stderr, "test.sh: %v\n", err)
		return 1
	}

	workDir := r.RepoDir
	rootCtx, cancelRoot := context.WithCancel(context.Background())
	defer cancelRoot()
	var cleanups cleanupStack
	signals := installCleanupSignalHandler(cancelRoot, &cleanups)
	defer signals.stop()

	if revSpec != "" {
		rev, err := r.gitOutput(r.RepoDir, "rev-parse", "--verify", revSpec+"^{commit}")
		if err != nil {
			fmt.Fprintf(r.Stderr, "test.sh: invalid revision %q: %v\n", revSpec, err)
			return 1
		}
		if fullDaily && r.Config.Get("AMBI_TEST_FORCE") != "1" {
			if last, ok, err := ReadLastResult(r.StateDir); err == nil && ok && last.Rev == rev && last.matches(r.dailyPlan()) {
				fmt.Fprintf(r.Stdout, "daily: %s already tested; AMBI_TEST_FORCE=1 runs it again\n", rev)
				return r.dailyStatus(r.Stdout, last)
			}
		}

		tmpDir, err := os.MkdirTemp("", "ambi-test.*")
		if err != nil {
			fmt.Fprintf(r.Stderr, "test.sh: create temp dir: %v\n", err)
			return 1
		}
		treeDir := filepath.Join(tmpDir, "tree")
		if err := r.gitRun(r.RepoDir, "worktree", "add", "--detach", "-q", treeDir, rev); err != nil {
			os.RemoveAll(tmpDir)
			fmt.Fprintf(r.Stderr, "test.sh: git worktree add %s: %v\n", rev, err)
			return 1
		}
		var worktreeOnce sync.Once
		cleanupWorktree := func() {
			worktreeOnce.Do(func() {
				_ = r.gitRun(r.RepoDir, "worktree", "remove", "--force", treeDir)
				_ = os.RemoveAll(tmpDir)
			})
		}
		runOrYieldWorktree := cleanups.pushScoped(cleanupWorktree, cleanupWorktree)
		defer runOrYieldWorktree()

		// Link untracked native libraries (falling back to the main repo via
		// --git-common-dir when invoked from a linked worktree after verifying
		// pinned dependency versions) so real-window tests do not skip.
		linkThirdParty(r.RepoDir, treeDir, r.Stderr)
		workDir = treeDir
	}

	// Keep macOS awake during long test runs.
	if r.OS == "darwin" {
		if path, err := exec.LookPath("caffeinate"); err == nil {
			stopCaffeinate := startCaffeinateCmd(rootCtx, path, "-i", "-w", strconv.Itoa(os.Getpid()))
			runOrYieldCaffeinate := cleanups.pushScoped(stopCaffeinate, stopCaffeinate)
			defer runOrYieldCaffeinate()
		}
	}

	// Determine base revision and changed files since merge base.
	var base string
	if tier == TierDaily {
		if lp, ok, err := ReadStateLine(r.StateDir, "last-pass"); err == nil && ok {
			base = lp
		}
	} else {
		base = r.Config.Get("AMBI_TEST_BASE")
	}

	var mergeBase string
	hasBase := false
	if base != "" {
		if mb, err := r.gitOutput(workDir, "merge-base", base, "HEAD"); err == nil && mb != "" {
			mergeBase = mb
			hasBase = true
		}
	}

	var changed []string
	if hasBase {
		var err error
		changed, err = ChangedFiles(workDir, mergeBase)
		if err != nil {
			fmt.Fprintf(r.Stderr, "test.sh: list changed files: %v\n", err)
			return 1
		}
	}

	headRev, _ := r.gitOutput(workDir, "rev-parse", "HEAD")
	shortHead, _ := r.gitOutput(workDir, "rev-parse", "--short", "HEAD")
	if shortHead == "" {
		shortHead = "unknown"
	}

	logDir := filepath.Join(r.StateDir, "logs", fmt.Sprintf("%s-%s-%s", runName, r.Now().UTC().Format("20060102T150405Z"), shortHead))
	if _, err := os.Stat(logDir); err == nil {
		logDir = fmt.Sprintf("%s-%d", logDir, os.Getpid())
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		fmt.Fprintf(r.Stderr, "test.sh: create log dir %s: %v\n", logDir, err)
		return 1
	}

	envText := r.buildEnvReport(workDir, runName, steps, headRev, base, mergeBase, changed)
	_ = os.WriteFile(filepath.Join(logDir, "env.txt"), []byte(envText), 0o644)
	changedText := ""
	if len(changed) > 0 {
		changedText = strings.Join(changed, "\n") + "\n"
	}
	_ = os.WriteFile(filepath.Join(logDir, "changed.txt"), []byte(changedText), 0o644)

	// Print the header lines of env.txt (first 9 lines, matching test.sh).
	envLines := strings.Split(strings.TrimSuffix(envText, "\n"), "\n")
	headerCount := min(9, len(envLines))
	for _, line := range envLines[:headerCount] {
		fmt.Fprintln(r.Stdout, line)
	}

	keepGoing := r.Config.Get("AMBI_TEST_KEEP_GOING") == "1"
	maxParallel, err := resolveMaxParallel(r.Config.Get("AMBI_TEST_MAX_PARALLEL"), runtime.NumCPU())
	if err != nil {
		fmt.Fprintf(r.Stderr, "test.sh: %v\n", err)
		return 1
	}

	var (
		ran        []bool
		results    []StepResult
		summaryBuf bytes.Buffer
	)
	if maxParallel == 1 {
		ran, results, summaryBuf = r.runTierSerial(rootCtx, stepTimeout, tier, steps, workDir, logDir, hasBase, mergeBase, changed, headRev, keepGoing, &cleanups)
	} else {
		env := stepRunEnv{
			tier:      tier,
			workDir:   workDir,
			logDir:    logDir,
			hasBase:   hasBase,
			mergeBase: mergeBase,
			changed:   changed,
			headRev:   headRev,
			cleanups:  &cleanups,
			hostMem:   r.hostMem(),
		}
		var dagErr error
		ran, results, summaryBuf, dagErr = r.runTierDAG(rootCtx, stepTimeout, steps, env, keepGoing, maxParallel)
		if dagErr != nil {
			fmt.Fprintf(r.Stderr, "test.sh: %v\n", dagErr)
			return 1
		}
	}

	ranResults := compactRanResults(ran, results)
	overall := SummarizeExitCodes(ranResults)
	// An interrupted run records nothing: its stopped steps did not fail.
	recorded := signals.claimAndFinish(func() {
		if fullDaily {
			r.recordDaily(overall, steps, ran, results, headRev, logDir)
		}
	})
	if !recorded {
		fmt.Fprintf(r.Stdout, "=== interrupted (%s, logs in %s); no results recorded\n", runName, logDir)
		return overall
	}

	fmt.Fprintf(r.Stdout, "=== summary (%s, logs in %s)\n", runName, logDir)
	_, _ = r.Stdout.Write(summaryBuf.Bytes())
	switch overall {
	case 0:
		fmt.Fprintln(r.Stdout, "test: pass")
	case 2:
		fmt.Fprintln(r.Stdout, "test: pass, with items for a person (see above)")
	default:
		fmt.Fprintln(r.Stdout, "test: FAIL")
	}
	cleanups.runAll()
	return overall
}

// startCaffeinateCmd starts the keep-awake command and returns an idempotent
// stop function that kills and reaps the child process.
func startCaffeinateCmd(ctx context.Context, name string, args ...string) func() {
	cmd := exec.CommandContext(ctx, name, args...)
	if err := cmd.Start(); err != nil {
		return func() {}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if cmd.Process != nil {
				// Ignore os.ErrProcessDone; Wait below still reaps the child.
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
		})
	}
}

func (r *Runner) runTierSerial(
	rootCtx context.Context,
	stepTimeout time.Duration,
	tier Tier,
	steps []string,
	workDir, logDir string,
	hasBase bool,
	mergeBase string,
	changed []string,
	headRev string,
	keepGoing bool,
	cleanups *cleanupStack,
) (ran []bool, results []StepResult, summaryBuf bytes.Buffer) {
	ctx := &stepContext{
		session:   newSessionID(),
		tier:      tier,
		workDir:   workDir,
		logDir:    logDir,
		hasBase:   hasBase,
		mergeBase: mergeBase,
		changed:   changed,
		headRev:   headRev,
		cleanups:  cleanups,
	}
	ran = make([]bool, len(steps))
	results = make([]StepResult, len(steps))
	for i, stepName := range steps {
		fmt.Fprintf(r.Stdout, "=== %s\n", stepName)
		start := r.Now()
		rawRC, note := r.runStepWithLog(rootCtx, stepTimeout, stepName, ctx, logDir, cleanups)
		elapsed := r.Now().Sub(start)
		code, label := NormalizeExitCode(rawRC)
		ran[i] = true
		results[i] = StepResult{
			Name:    stepName,
			Code:    code,
			Label:   label,
			Elapsed: elapsed,
		}
		if note != "" {
			note = "  (" + note + ")"
		}
		fmt.Fprintf(&summaryBuf, "%-17s %-9s %6ds%s\n", stepName, label, int64(elapsed.Seconds()), note)
		_ = os.WriteFile(filepath.Join(logDir, "summary"), summaryBuf.Bytes(), 0o644)

		if rootCtx.Err() != nil {
			break
		}
		if code == 1 && !keepGoing {
			break
		}
	}
	return ran, results, summaryBuf
}

func compactRanResults(ran []bool, results []StepResult) []StepResult {
	out := make([]StepResult, 0, len(results))
	for i := range results {
		if i < len(ran) && ran[i] {
			out = append(out, results[i])
		}
	}
	return out
}

// recordDaily writes a full daily run's last-result, bench-base and
// last-pass state.
func (r *Runner) recordDaily(overall int, steps []string, ran []bool, results []StepResult, headRev, logDir string) {
	var resultLabel string
	switch overall {
	case 0:
		resultLabel = "pass"
	case 2:
		resultLabel = "attention"
	default:
		resultLabel = "fail"
	}
	parts := make([]string, len(steps))
	benchPassed := false
	ranResults := make([]StepResult, 0, len(steps))
	for i, name := range steps {
		if i >= len(ran) || !ran[i] {
			parts[i] = name + "=not-run"
			continue
		}
		res := results[i]
		ranResults = append(ranResults, res)
		parts[i] = fmt.Sprintf("%s=%d", res.Name, res.Code)
		if res.Name == "bench" && res.Code == 0 {
			benchPassed = true
		}
	}
	_ = WriteLastResult(r.StateDir, LastResult{
		Result: resultLabel,
		Rev:    headRev,
		Time:   r.Now().Unix(),
		Plan:   r.dailyPlan(),
		Steps:  strings.Join(parts, " "),
		Log:    logDir,
	})
	if benchPassed {
		_ = WriteStateLine(r.StateDir, "bench-base", headRev)
	}
	if ShouldAdvanceLastPass(steps, ranResults) {
		_ = WriteStateLine(r.StateDir, "last-pass", headRev)
	}
}

type stepContext struct {
	// ctx bounds the current step: it ends at the step timeout or on a
	// shutdown signal.
	ctx context.Context
	// session labels the Docker containers the step starts
	// (AMBI_TEST_SESSION), so they can be removed after the step.
	session       string
	tier          Tier
	workDir       string
	logDir        string
	hasBase       bool
	mergeBase     string
	changed       []string
	headRev       string
	raceTriggered bool
	// step is the name of the running step.
	step     string
	cleanups *cleanupStack
	// notes collects what the current step reports in the summary line, such
	// as a host the step skipped.
	notes []string
	// remote holds an optional pre-started remote Linux GUI task for this tier.
	remote *remoteTask
	// exclusiveOwnerPID is set only while holdExclusiveLock owns LOCK_EX for
	// the running step and propagated to its child processes so read-only lock
	// probes inside that step's process tree do not self-block.
	exclusiveOwnerPID int
	// shared holds cross-step atomic state when running under the DAG scheduler;
	// nil preserves direct single-step calls using raceTriggered.
	shared *runSharedState
}

func (c *stepContext) setRaceTriggered() {
	if c.shared != nil {
		c.shared.raceTriggered.Store(true)
		return
	}
	c.raceTriggered = true
}

func (c *stepContext) isRaceTriggered() bool {
	if c.shared != nil {
		return c.shared.raceTriggered.Load()
	}
	return c.raceTriggered
}

func (c *stepContext) consumeRemote() *remoteTask {
	if c == nil {
		return nil
	}
	t := c.remote
	c.remote = nil
	return t
}

type cleanupEntry struct {
	id uint64
	fn func()
}

// cleanupStack maintains LIFO cleanup handlers shared with a single tier or
// standalone benchmark signal handler so step cleanups run before worktree
// teardown without signal-handler data races or preemption.
type cleanupStack struct {
	mu         sync.Mutex
	nextID     uint64
	entries    []cleanupEntry
	draining   bool
	inFlight   int
	inFlightCh chan struct{}
}

func (s *cleanupStack) push(fn func()) (unregister func()) {
	if s == nil || fn == nil {
		return func() {}
	}
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.entries = append(s.entries, cleanupEntry{id: id, fn: fn})
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		for i := len(s.entries) - 1; i >= 0; i-- {
			if s.entries[i].id == id {
				s.entries = append(s.entries[:i], s.entries[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}
}

// beginDrain prevents subsequent pushScoped normal-path closures from starting
// while a signal shutdown drains the stack.
func (s *cleanupStack) beginDrain() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.draining = true
	s.mu.Unlock()
}

// runIfNotDraining executes fn once under the stack's in-flight tracking when
// signal draining has not begun, returning false without running fn otherwise.
func (s *cleanupStack) runIfNotDraining(fn func()) bool {
	if s == nil {
		if fn != nil {
			fn()
		}
		return true
	}
	s.mu.Lock()
	if s.draining {
		s.mu.Unlock()
		return false
	}
	s.inFlight++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inFlight--
		if s.inFlight == 0 && s.inFlightCh != nil {
			close(s.inFlightCh)
			s.inFlightCh = nil
		}
		s.mu.Unlock()
	}()
	if fn != nil {
		fn()
	}
	return true
}

// pushScoped registers a resource cleanup owned jointly by normal scope exit
// (onNormal) and signal teardown (onSignal). The returned closure either runs
// onNormal once (blocking runAll until it completes) or yields when draining or
// already executed by runAll.
func (s *cleanupStack) pushScoped(onSignal, onNormal func()) (runOrYield func()) {
	if s == nil {
		var once sync.Once
		return func() {
			once.Do(func() {
				if onNormal != nil {
					onNormal()
				}
			})
		}
	}
	if onSignal == nil && onNormal == nil {
		return func() {}
	}
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.entries = append(s.entries, cleanupEntry{id: id, fn: onSignal})
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		if s.draining {
			s.mu.Unlock()
			return
		}
		found := false
		for i := len(s.entries) - 1; i >= 0; i-- {
			if s.entries[i].id == id {
				s.entries = append(s.entries[:i], s.entries[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			s.mu.Unlock()
			return
		}
		s.inFlight++
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			s.inFlight--
			if s.inFlight == 0 && s.inFlightCh != nil {
				close(s.inFlightCh)
				s.inFlightCh = nil
			}
			s.mu.Unlock()
		}()
		if onNormal != nil {
			onNormal()
		}
	}
}

func (s *cleanupStack) runAll() {
	if s == nil {
		return
	}
	for {
		s.mu.Lock()
		if s.inFlight > 0 {
			if s.inFlightCh == nil {
				s.inFlightCh = make(chan struct{})
			}
			ch := s.inFlightCh
			s.mu.Unlock()
			<-ch
			continue
		}
		n := len(s.entries)
		if n == 0 {
			s.mu.Unlock()
			return
		}
		fn := s.entries[n-1].fn
		s.entries = s.entries[:n-1]
		s.mu.Unlock()
		if fn != nil {
			fn()
		}
	}
}

type signalPhase int

const (
	signalPhaseRunning signalPhase = iota
	signalPhaseClaimed
	signalPhaseShuttingDown
)

// signalHandler runs the cleanups on SIGINT, SIGTERM or SIGHUP (see
// shutdownSignals): it cancels the run, which stops the running step's
// process group, runs the cleanup stack, and exits with 128 plus the signal
// number. A second signal exits at once.
type signalHandler struct {
	sigCh  chan os.Signal
	doneCh chan struct{}

	mu      sync.Mutex
	stopped bool
	phase   signalPhase
}

func installCleanupSignalHandler(cancel context.CancelFunc, stack *cleanupStack) *signalHandler {
	h := &signalHandler{sigCh: make(chan os.Signal, 2), doneCh: make(chan struct{})}
	signal.Notify(h.sigCh, shutdownSignals()...)
	go func() {
		var sig os.Signal
		select {
		case <-h.doneCh:
			return
		case sig = <-h.sigCh:
		}
		h.onFirstSignal(sig, cancel, stack, os.Exit)
	}()
	return h
}

func (h *signalHandler) onFirstSignal(sig os.Signal, cancel context.CancelFunc, stack *cleanupStack, exitFn func(int)) {
	h.mu.Lock()
	if h.stopped || h.phase == signalPhaseShuttingDown {
		h.mu.Unlock()
		return
	}
	if h.phase == signalPhaseClaimed {
		h.mu.Unlock()
		select {
		case <-h.doneCh:
			return
		default:
		}
		select {
		case <-h.doneCh:
			return
		case s2 := <-h.sigCh:
			exitFn(signalExitCode(s2))
			return
		}
	}
	h.phase = signalPhaseShuttingDown
	h.mu.Unlock()

	code := signalExitCode(sig)
	secondDone := make(chan struct{})
	defer close(secondDone)
	go func() {
		select {
		case <-secondDone:
			return
		case <-h.doneCh:
			return
		case <-h.sigCh:
			exitFn(code)
		}
	}()
	stack.beginDrain()
	if cancel != nil {
		cancel()
	}
	stack.runAll()
	exitFn(code)
}

// beginShutdown marks the run as interrupted unless it already finished.
func (h *signalHandler) beginShutdown() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped || h.phase != signalPhaseRunning {
		return false
	}
	h.phase = signalPhaseShuttingDown
	return true
}

// finish runs fn, which records the run's results, unless a signal
// interrupted the run; a signal arriving meanwhile waits for fn. It reports
// whether fn ran.
func (h *signalHandler) finish(fn func()) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.phase == signalPhaseShuttingDown {
		return false
	}
	fn()
	return true
}

// claimAndFinish atomically runs fn and claims normal teardown so a late first
// signal lets normal teardown finish (while a second signal still exits at once).
func (h *signalHandler) claimAndFinish(fn func()) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped || h.phase != signalPhaseRunning {
		return false
	}
	if fn != nil {
		fn()
	}
	h.phase = signalPhaseClaimed
	return true
}

// stop uninstalls the handler. While a signal shutdown is in progress it does
// not return: the handler exits the process once the cleanups are done, so
// the run cannot exit with a step's status first.
func (h *signalHandler) stop() {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	if h.phase == signalPhaseShuttingDown {
		h.stopped = true
		h.mu.Unlock()
		select {}
	}
	h.stopped = true
	h.mu.Unlock()
	if h.sigCh != nil {
		signal.Stop(h.sigCh)
	}
	if h.doneCh != nil {
		close(h.doneCh)
	}
}

func raceScopeForTier(tier Tier) string {
	if tier == TierStage {
		return "stage"
	}
	return "full"
}

func (r *Runner) shouldWaitExclusiveLockFree(name string) bool {
	spec, ok := findStep(r.Manifest, name)
	if !ok || spec.Exclusive {
		return false
	}
	if name == "daily-status" || isAnyGUIStep(name) {
		return false
	}
	return true
}

func (r *Runner) waitExclusiveLockFree(ctx *stepContext, out io.Writer) error {
	lockWait, err := resolveRunnerLockWait(r.Config)
	if err != nil {
		return err
	}
	lockPath := ResolveExclusiveLockPath(r.Config)
	var ownerPID int
	if r.Config != nil {
		ownerPID = parseExclusiveOwnerPID(parseEnvSlice(r.Config.CleanEnv)[exclusiveOwnerPIDEnv])
	}
	return waitUntilExclusiveLockFreeWith(ctx.ctx, lockPath, ownerPID, lockWait, r.lockPollInterval, out, r.Now, nil)
}

func (r *Runner) runStep(name string, ctx *stepContext, out io.Writer) int {
	if r.shouldWaitExclusiveLockFree(name) {
		if err := r.waitExclusiveLockFree(ctx, out); err != nil {
			fmt.Fprintf(out, "%s: %v\n", name, err)
			return 1
		}
	}
	switch name {
	case "check":
		return r.execStepCmd(ctx, []string{"AMBI_REQUIRE_SOCKETS=1"}, out, []string{"scripts/check.sh"})

	case "race":
		ctx.setRaceTriggered()
		return r.execStepCmd(ctx, []string{"RACE=1", "RACE_SCOPE=" + raceScopeForTier(ctx.tier), "AMBI_REQUIRE_SOCKETS=1"}, out, []string{"scripts/check.sh"})

	case "race-if-touched":
		patStr := r.Config.Get("AMBI_TEST_RACE_PATTERN")
		re, err := regexp.Compile(patStr)
		if err != nil {
			fmt.Fprintf(out, "race: invalid AMBI_TEST_RACE_PATTERN %q: %v\n", patStr, err)
			return 1
		}
		needed, why := EvalConcurrencyInRepo(
			ctx.workDir,
			ctx.mergeBase,
			ctx.hasBase,
			ctx.changed,
			r.Config.Fields("AMBI_TEST_RACE_PATHS"),
			re,
		)
		if needed {
			ctx.setRaceTriggered()
			fmt.Fprintf(out, "race: %s\n", why)
			return r.execStepCmd(ctx, []string{"RACE=1", "RACE_SCOPE=" + raceScopeForTier(ctx.tier), "AMBI_REQUIRE_SOCKETS=1"}, out, []string{"scripts/check.sh"})
		}
		fmt.Fprintln(out, "race: no concurrency code changed, plain check (the daily run races everything)")
		return r.execStepCmd(ctx, []string{"AMBI_REQUIRE_SOCKETS=1"}, out, []string{"scripts/check.sh"})

	case "metrics":
		return r.runMetrics(ctx, out)

	case "layoutcheck":
		return r.runLayoutCheck(ctx, true, out)

	case "layoutcheck-if-touched":
		patterns := r.Config.Fields("AMBI_TEST_LAYOUTCHECK_PATHS")
		needed, why, err := EvalLayoutCheck(ctx.hasBase, ctx.changed, patterns)
		if err != nil {
			fmt.Fprintf(out, "layoutcheck: %v\n", err)
			return 1
		}
		if !needed {
			fmt.Fprintln(out, "layoutcheck: no layout or ui leaf code changed, skipped (daily runs it unconditionally)")
			return 0
		}
		fmt.Fprintf(out, "layoutcheck: %s\n", why)
		includeUI := !ctx.hasBase
		if !includeUI {
			uiMatched, _, err := EvalLayoutCheck(true, filterPrefix(ctx.changed, "ui/"), patterns)
			if err != nil {
				fmt.Fprintf(out, "layoutcheck: %v\n", err)
				return 1
			}
			includeUI = uiMatched
		}
		return r.runLayoutCheck(ctx, includeUI, out)

	case "notify":
		return r.execStepCmd(ctx, nil, out, []string{"scripts/verify-notify.sh"})

	case "fuzz":
		return r.runFuzz(ctx, "", out)

	case "fuzz-explore":
		n, err := r.Config.Int("AMBI_TEST_FUZZ_RANDOM_SEEDS", 1)
		if err != nil {
			fmt.Fprintf(out, "fuzz: %v\n", err)
			return 1
		}
		seeds, err := generateSeeds(n)
		if err != nil {
			fmt.Fprintf(out, "fuzz: generate seeds: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "fuzz: extra seeds %s; a failure reruns with AMBI_INCREMENTAL_SEEDS=%s\n", seeds, seeds)
		return r.runFuzz(ctx, seeds, out)

	case "bench":
		base := r.Config.Get("AMBI_TEST_BASE")
		if ctx.tier == TierDaily {
			bb, ok, err := ReadStateLine(r.StateDir, "bench-base")
			if err != nil {
				fmt.Fprintf(out, "bench: read bench-base: %v\n", err)
				return 1
			}
			if !ok {
				fmt.Fprintf(out, "bench: first daily run, baseline will be set to %s when daily completes\n", ctx.headRev)
				return 0
			}
			base = bb
		}
		benchOut := filepath.Join(ctx.logDir, "bench")
		if r.RunBenchFunc != nil {
			return r.RunBenchFunc(ctx.workDir, base, nil, benchOut, out)
		}
		return r.runBench(ctx.ctx, ctx.workDir, base, nil, benchOut, string(ctx.tier), ctx.cleanups, out)

	case "gui":
		return r.runGUI(ctx, out)

	case "gui-if-touched":
		return r.runGUIIfTouched(ctx, out)

	case "gui-darwin-hidden":
		return r.runGUIDarwinScope(ctx, "hidden", out)

	case "gui-darwin-visible":
		return r.runGUIDarwinScope(ctx, "visible", out)

	case "daily-status":
		return r.CheckDailyStatus(out)

	case "profile-overhead":
		release, ok := r.holdExclusiveLock(ctx, name, out)
		if !ok {
			return 1
		}
		defer release()
		return r.execStepCmd(ctx, nil, out, []string{"scripts/profile-selfcheck.sh", r.Config.Get("AMBI_TEST_PROFILE_ROUNDS")})

	case "loads":
		argv := r.Config.Fields("AMBI_TEST_LOADS")
		if len(argv) == 0 {
			fmt.Fprintln(out, "loads: AMBI_TEST_LOADS is empty")
			return 1
		}
		release, ok := r.holdExclusiveLock(ctx, name, out)
		if !ok {
			return 1
		}
		defer release()
		loadOut := filepath.Join(ctx.logDir, "loads")
		fmt.Fprintf(out, "loads: run directories and matrix.md in %s\n", loadOut)
		env := []string{"AMBI_LOAD_OUT=" + loadOut, "AMBI_LOAD_DURATION=" + r.Config.Get("AMBI_TEST_LOAD_DURATION")}
		return r.execStepCmd(ctx, env, out, argv)

	default:
		fmt.Fprintf(out, "test.sh: unknown step %q\n", name)
		return 1
	}
}

// holdExclusiveLock takes the machine-wide exclusive lock for a
// noise-sensitive step. The returned release is idempotent with the cleanup
// that a shutdown runs.
func (r *Runner) holdExclusiveLock(ctx *stepContext, step string, out io.Writer) (release func(), ok bool) {
	lockWait, err := resolveRunnerLockWait(r.Config)
	if err != nil {
		fmt.Fprintf(out, "%s: %v\n", step, err)
		return nil, false
	}
	lockPath := ResolveExclusiveLockPath(r.Config)
	meta := BuildLockMeta(ctx.workDir, step, string(ctx.tier), ctx.headRev, r.Now())
	lock, err := acquireLockContextWith(ctx.ctx, lockPath, true, meta, lockWait, r.lockPollInterval, out, r.Now, sleepContext)
	if err != nil {
		fmt.Fprintf(out, "%s: %v\n", step, err)
		return nil, false
	}
	ctx.exclusiveOwnerPID = os.Getpid()
	runOrYield := ctx.cleanups.pushScoped(
		func() { _ = lock.release() },
		func() { _ = lock.release() },
	)
	return func() {
		ctx.exclusiveOwnerPID = 0
		runOrYield()
	}, true
}

// metricsPass is one go test run of the metrics step: NAME=VALUE
// environment words, then go test flags and packages.
type metricsPass struct {
	env  []string
	args []string
}

// existingPkgDirs returns the subset of package patterns whose backing
// directory exists under workDir. Trailing "/..." wildcards are stripped only
// for the existence check while preserving the original pattern string.
func existingPkgDirs(workDir string, pkgs ...string) []string {
	var out []string
	for _, pkg := range pkgs {
		rel := strings.TrimPrefix(pkg, "./")
		rel = strings.TrimSuffix(rel, "/...")
		rel = strings.TrimSuffix(rel, "/")
		dir := workDir
		if rel != "" && rel != "." {
			dir = filepath.Join(workDir, filepath.FromSlash(rel))
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			out = append(out, pkg)
		}
	}
	return out
}

func (r *Runner) runMetrics(ctx *stepContext, out io.Writer) int {
	raceTriggered := ctx.isRaceTriggered()
	baseArgs := []string{}
	if raceTriggered {
		baseArgs = append(baseArgs, "-race")
	}
	baseArgs = append(baseArgs, "-count=1", "-tags", "ambi_metrics")
	withArgs := func(env []string, more ...string) metricsPass {
		return metricsPass{env: env, args: append(slices.Clone(baseArgs), more...)}
	}

	targetOS := r.OS
	if targetOS == "" {
		targetOS = runtime.GOOS
	}

	hasUI := len(existingPkgDirs(ctx.workDir, "./ui")) > 0
	var passes []metricsPass
	if r.Config.Get("AMBI_TEST_METRICS_ALL") == "1" {
		if allPkgs := existingPkgDirs(ctx.workDir, "./ui", "./internal/gpu", "./internal/cmd/profile-summary"); len(allPkgs) > 0 {
			passes = append(passes, withArgs(nil, allPkgs...))
		}
	} else {
		for _, pkg := range existingPkgDirs(ctx.workDir, "./ui", "./internal/gpu") {
			pkgDir := filepath.Join(ctx.workDir, filepath.FromSlash(strings.TrimPrefix(pkg, "./")))
			tests, err := DiscoverMetricsTestsForPlatform(pkgDir, targetOS, runtime.GOARCH)
			if err != nil {
				fmt.Fprintf(out, "metrics: discover %s: %v\n", pkg, err)
				return 1
			}
			if len(tests) == 0 {
				fmt.Fprintf(out, "metrics: discovered 0 ambi_metrics tests in %s\n", pkg)
				return 1
			}
			passes = append(passes, withArgs(nil, "-run", FormatTestRunRegex(tests), pkg))
		}
		if summaryPkgs := existingPkgDirs(ctx.workDir, "./internal/cmd/profile-summary"); len(summaryPkgs) > 0 {
			passes = append(passes, withArgs(nil, summaryPkgs...))
		}
	}
	platform, err := platformMetricsPasses(ctx.workDir, targetOS)
	if err != nil {
		fmt.Fprintf(out, "metrics: %v\n", err)
		return 1
	}
	for _, pp := range platform {
		passes = append(passes, withArgs(nil, pp...))
	}
	if raceTriggered && hasUI {
		// Cover the cross-cutting concurrency intersection under -race +
		// -tags ambi_metrics + AMBI_VERIFY_INCREMENTAL=1 without re-running the
		// entire non-concurrent ui suite under -race.
		incEnv := []string{"AMBI_VERIFY_INCREMENTAL=1"}
		concRegex := "^(TestThreadedRender|TestShutdownSkipsFontSystemClose|TestFallbackToInline|TestAgent|TestHeadlessClose|TestImageSource|TestImageURL|TestDerivedApplicationOwnership)"
		passes = append(passes,
			withArgs(incEnv, "-run", concRegex, "./ui"),
			withArgs(incEnv, "-run", "^TestIncrementalRandomChanges$/^threaded$", "./ui"))
	}
	if len(passes) == 0 {
		fmt.Fprintln(out, "metrics: no matching package directories present, skipped")
		return 0
	}

	if treeHasGoTest(ctx.workDir) {
		// One gotest call: the runs share the shard pool and the exclusive
		// phase (D3403 stage 3, D3411).
		argv := []string{"scripts/test.sh", "gotest"}
		for i, mp := range passes {
			if i > 0 {
				argv = append(argv, "---")
			}
			argv = append(append(argv, mp.env...), mp.args...)
		}
		return r.execStepCmd(ctx, nil, out, argv)
	}
	// A tree from before gotest (AMBI_TEST_REV): one go test after another.
	for _, mp := range passes {
		if rc := r.execStepCmd(ctx, mp.env, out, append([]string{"go", "test"}, mp.args...)); rc != 0 {
			return rc
		}
	}
	return 0
}

// treeHasGoTest reports whether the tree under test has the gotest
// subcommand of scripts/test.sh.
func treeHasGoTest(workDir string) bool {
	_, err := os.Stat(filepath.Join(workDir, "internal", "cmd", "ambi-test", "gotest.go"))
	return err == nil
}

// platformMetricsPasses returns the go test flags and package of the
// platform frame-signal metrics runs for goos.
func platformMetricsPasses(workDir, goos string) ([][]string, error) {
	var pkgs [][2]string
	switch goos {
	case "darwin":
		pkgs = [][2]string{{"./internal/platform/darwin", "TestLinkFrameSignal"}}
	case "linux":
		pkgs = [][2]string{{"./internal/platform/wayland", "TestFrameSignal"}, {"./internal/platform/x11", "TestX11FrameSignal"}}
	}
	var out [][]string
	for _, p := range pkgs {
		if len(existingPkgDirs(workDir, p[0])) == 0 {
			continue
		}
		run, err := platformMetricsRun(workDir, p[0], goos, p[1])
		if err != nil {
			return nil, fmt.Errorf("discover %s: %w", p[0], err)
		}
		out = append(out, []string{"-run", run, p[0]})
	}
	return out, nil
}

// platformMetricsRun returns the -run pattern for a platform package: its
// frame-signal test plus the tests compiled only with ambi_metrics there
// (the ADR-080 presentation feedback tests).
func platformMetricsRun(workDir, pkg, goos, frameSignalTest string) (string, error) {
	tests, err := DiscoverMetricsTestsForPlatform(filepath.Join(workDir, filepath.FromSlash(strings.TrimPrefix(pkg, "./"))), goos, runtime.GOARCH)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if len(tests) == 0 {
		return "^" + frameSignalTest + "$", nil
	}
	return FormatTestRunRegex(append(tests, frameSignalTest)), nil
}

func (r *Runner) runLayoutCheck(ctx *stepContext, includeUI bool, out io.Writer) int {
	extra := []string{"AMBI_LAYOUT_SEEDS=" + r.Config.Get("AMBI_TEST_LAYOUTCHECK_SEEDS")}
	timeout := r.Config.Get("AMBI_TEST_LAYOUTCHECK_TIMEOUT")
	if len(existingPkgDirs(ctx.workDir, "./internal/layout")) > 0 {
		if rc := r.execStepCmd(ctx, extra, out, []string{
			"go", "test",
			"-tags", "ambi_layoutcheck",
			"-count=1",
			"-timeout", timeout,
			"./internal/layout",
		}); rc != 0 {
			return rc
		}
	} else {
		fmt.Fprintln(out, "layoutcheck: ./internal/layout not present, skipped")
	}
	if !includeUI {
		return 0
	}
	if len(existingPkgDirs(ctx.workDir, "./ui")) == 0 {
		fmt.Fprintln(out, "layoutcheck: ./ui not present, skipped")
		return 0
	}
	return r.execStepCmd(ctx, extra, out, []string{
		"go", "test",
		"-tags", "ambi_layoutcheck",
		"-count=1",
		"-timeout", timeout,
		"./ui",
	})
}

func filterPrefix(files []string, prefix string) []string {
	var out []string
	for _, f := range files {
		if strings.HasPrefix(f, prefix) {
			out = append(out, f)
		}
	}
	return out
}

func (r *Runner) runFuzz(ctx *stepContext, seeds string, out io.Writer) int {
	var pkg string
	switch {
	case len(existingPkgDirs(ctx.workDir, "./ui")) > 0:
		pkg = "./ui"
	case len(existingPkgDirs(ctx.workDir, "./core")) > 0:
		pkg = "./core"
	default:
		fmt.Fprintln(out, "fuzz: neither ./ui nor ./core present, skipped")
		return 0
	}
	extra := []string{"AMBI_INCREMENTAL_STEPS=" + r.Config.Get("AMBI_TEST_FUZZ_STEPS")}
	if seeds != "" {
		extra = append(extra, "AMBI_INCREMENTAL_SEEDS="+seeds)
	}
	return r.execStepCmd(ctx, extra, out, []string{
		"go", "test", pkg,
		"-run", r.Config.Get("AMBI_TEST_FUZZ_TESTS"),
		"-count=1",
		"-timeout", r.Config.Get("AMBI_TEST_FUZZ_TIMEOUT"),
		"-v",
	})
}

type guiTarget struct {
	osName string
	host   Host
	cmd    []string
	// env is added to the command's environment (for example DOCKER_HOST for a
	// Linux container target or AMBI_MAC_GUI_SCOPE for split macOS runs).
	env []string
	// offscreen marks a local host target that opens no on-screen windows and
	// can therefore share local execution slots with heavy steps and VMs.
	offscreen     bool
	isRemoteLinux bool
	remoteTask    *remoteTask
	remotePlan    linuxGUIPlan
}

func isRepoDefaultMacGUICmd(cmdFields []string) bool {
	return len(cmdFields) == 1 && filepath.ToSlash(filepath.Clean(strings.TrimSpace(cmdFields[0]))) == "scripts/mac-gui-check.sh"
}

func workDirMacGUISupportsScope(workDir string) bool {
	if workDir == "" {
		return true
	}
	data, err := os.ReadFile(filepath.Join(workDir, "scripts", "mac-gui-check.sh"))
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return bytes.Contains(data, []byte("AMBI_MAC_GUI_SCOPE"))
}

// supportsMacGUIScopeSplit reports whether cmdFields is the repository's
// scripts/mac-gui-check.sh driver and workDir's copy supports splitting into
// offscreen hidden and quiet-desktop visible scopes via AMBI_MAC_GUI_SCOPE.
func supportsMacGUIScopeSplit(workDir string, cmdFields []string) bool {
	return isRepoDefaultMacGUICmd(cmdFields) && workDirMacGUISupportsScope(workDir)
}

func (r *Runner) runGUIDarwinScope(ctx *stepContext, scope string, out io.Writer) int {
	stepName := "gui-darwin-" + scope
	if r.localOS() != "darwin" {
		fmt.Fprintf(out, "%s: skipped on %s; run the macOS %s real-window checks on darwin\n", stepName, r.localOS(), scope)
		ctx.notes = append(ctx.notes, fmt.Sprintf("darwin skipped: host is %s", r.localOS()))
		return 2
	}
	cmdFields := r.Config.Fields("AMBI_TEST_GUI_DARWIN")
	if len(cmdFields) == 0 {
		fmt.Fprintf(out, "%s: AMBI_TEST_GUI_DARWIN is empty; run the macOS %s real-window checks manually\n", stepName, scope)
		ctx.notes = append(ctx.notes, "darwin skipped: AMBI_TEST_GUI_DARWIN is empty")
		return 2
	}
	if isRepoDefaultMacGUICmd(cmdFields) && !workDirMacGUISupportsScope(ctx.workDir) {
		fmt.Fprintf(out, "%s: scripts/mac-gui-check.sh in %s does not support AMBI_MAC_GUI_SCOPE\n", stepName, ctx.workDir)
		return 1
	}
	releaseLock, ok := r.acquireGUISharedLock(ctx.ctx, ctx.cleanups, out)
	if !ok {
		return 1
	}
	defer releaseLock()
	return r.execStepCmd(ctx, []string{"AMBI_MAC_GUI_SCOPE=" + scope}, out, cmdFields)
}

func (r *Runner) probeHost(host Host) (bool, string) {
	if r.ProbeHost != nil {
		return r.ProbeHost(host)
	}
	return ProbeHost(host, r.Config)
}

func (r *Runner) localOS() string {
	if r.OS != "" {
		return r.OS
	}
	return runtime.GOOS
}

func (r *Runner) runGUI(ctx *stepContext, out io.Writer) int {
	return r.runGUITargets(ctx, "gui", guiTargetOSes, false, GUIPlan{}, out)
}

func (r *Runner) evalGUIStep(hasBase bool, changed []string) (GUIPlan, error) {
	return EvalGUI(
		hasBase,
		changed,
		r.localOS(),
		r.Config.Fields("AMBI_TEST_GUI_PATHS"),
		map[string][]string{
			"darwin":  r.Config.Fields("AMBI_TEST_GUI_PATHS_DARWIN"),
			"linux":   r.Config.Fields("AMBI_TEST_GUI_PATHS_LINUX"),
			"windows": r.Config.Fields("AMBI_TEST_GUI_PATHS_WINDOWS"),
		},
	)
}

func neededGUIOses(plan GUIPlan, localOS string) []string {
	need := make(map[string]bool, len(guiTargetOSes))
	if plan.RunLocal {
		need[localOS] = true
	}
	for _, m := range plan.ManualOSes {
		need[m] = true
	}
	var ordered []string
	for _, osName := range guiTargetOSes {
		if need[osName] {
			ordered = append(ordered, osName)
		}
	}
	return ordered
}

func (r *Runner) runGUIIfTouched(ctx *stepContext, out io.Writer) int {
	plan, err := r.evalGUIStep(ctx.hasBase, ctx.changed)
	if err != nil {
		fmt.Fprintf(out, "gui: %v\n", err)
		return 1
	}
	for _, h := range plan.Hits {
		if h.Target == "all" {
			fmt.Fprintf(out, "gui: real windows on every OS (%s)\n", h.Reason)
		} else {
			fmt.Fprintf(out, "gui: real windows on %s (%s)\n", h.Target, h.Reason)
		}
	}
	if !plan.RunLocal && len(plan.ManualOSes) == 0 {
		fmt.Fprintln(out, "gui: no platform or window code changed; the Headless tests cover the rest")
		return 0
	}
	return r.runGUITargets(ctx, "gui-if-touched", neededGUIOses(plan, r.localOS()), true, plan, out)
}

func (r *Runner) resolveGUITargetPlan(workDir string, hasBase bool, changed []string, oses []string, narrowLinux bool, plan GUIPlan) (candidates []guiTarget, manualOSes []string) {
	localOS := r.localOS()
	for _, osName := range oses {
		if osName == "linux" {
			linuxPlan := r.resolveLinuxGUIPlan(workDir, hasBase, changed, narrowLinux, plan)
			if !linuxPlan.enabled {
				manualOSes = append(manualOSes, osName)
				continue
			}
			if linuxPlan.useRemote {
				candidates = append(candidates, guiTarget{
					osName:        "linux",
					host:          HostLinux,
					isRemoteLinux: true,
					remotePlan:    linuxPlan,
				})
				if linuxPlan.addLocalArm64 {
					candidates = append(candidates, guiTarget{
						osName: "linux-arm64",
						host:   HostLinux,
						cmd:    linuxPlan.localArm64Cmd,
						env:    r.linuxDockerEnv(),
					})
				}
				continue
			}
			cmdFields := linuxPlan.localDirectCmd
			targetHost := HostLinux
			if localOS == "linux" && filepath.Base(cmdFields[0]) != "container-test.sh" {
				targetHost = HostLocal
			}
			var env []string
			if targetHost == HostLinux {
				env = r.linuxDockerEnv()
			}
			candidates = append(candidates, guiTarget{
				osName: osName,
				host:   targetHost,
				cmd:    cmdFields,
				env:    env,
			})
			continue
		}

		envKey := "AMBI_TEST_GUI_" + strings.ToUpper(osName)
		cmdFields := r.Config.Fields(envKey)
		if len(cmdFields) == 0 {
			manualOSes = append(manualOSes, osName)
			continue
		}
		targetHost, canRun := guiTargetHostForOS(localOS, osName, cmdFields)
		if !canRun {
			manualOSes = append(manualOSes, osName)
			continue
		}
		if osName == "darwin" && supportsMacGUIScopeSplit(workDir, cmdFields) {
			candidates = append(candidates,
				guiTarget{
					osName:    "darwin-hidden",
					host:      targetHost,
					cmd:       cmdFields,
					env:       []string{"AMBI_MAC_GUI_SCOPE=hidden"},
					offscreen: true,
				},
				guiTarget{
					osName: "darwin-visible",
					host:   targetHost,
					cmd:    cmdFields,
					env:    []string{"AMBI_MAC_GUI_SCOPE=visible"},
				},
			)
			continue
		}
		candidates = append(candidates, guiTarget{
			osName: osName,
			host:   targetHost,
			cmd:    cmdFields,
		})
	}
	return candidates, manualOSes
}

func guiTargetHostForOS(localOS, osName string, cmdFields []string) (Host, bool) {
	switch osName {
	case "darwin":
		if localOS != "darwin" {
			return "", false
		}
		return HostLocal, true
	case "windows":
		if localOS == "windows" && filepath.Base(cmdFields[0]) != "vm-test.sh" {
			return HostLocal, true
		}
		return HostWindows, true
	default:
		if localOS != osName {
			return "", false
		}
		return HostLocal, true
	}
}

func (r *Runner) acquireGUISharedLockRaw(stepCtx context.Context, out io.Writer) (release func(), ok bool) {
	lockWait, waitErr := resolveRunnerLockWait(r.Config)
	if waitErr != nil {
		fmt.Fprintf(out, "gui: %v\n", waitErr)
		return nil, false
	}
	if stepCtx != nil {
		if dl, hasDL := stepCtx.Deadline(); hasDL {
			rem := time.Until(dl)
			if rem <= 0 {
				fmt.Fprintln(out, "gui: step deadline expired before acquiring shared lock")
				return nil, false
			}
			lockWait = min(lockWait, rem)
		}
	}
	lockPath := ResolveExclusiveLockPath(r.Config)
	lock, lockErr := acquireLockContextWith(stepCtx, lockPath, false, LockMeta{}, lockWait, r.lockPollInterval, out, r.Now, sleepContext)
	if lockErr != nil {
		fmt.Fprintf(out, "gui: %v\n", lockErr)
		return nil, false
	}
	var once sync.Once
	return func() {
		once.Do(func() { _ = lock.release() })
	}, true
}

func (r *Runner) acquireGUISharedLock(stepCtx context.Context, cleanups *cleanupStack, out io.Writer) (release func(), ok bool) {
	rawRelease, ok := r.acquireGUISharedLockRaw(stepCtx, out)
	if !ok {
		return nil, false
	}
	return cleanups.pushScoped(rawRelease, rawRelease), true
}

func (r *Runner) prepareRemoteTaskForTarget(ctx *stepContext, _ string, target *guiTarget, rem *remoteTask) (task *remoteTask, replaced *remoteTask, replacedOut remoteOutcome, err error) {
	prevSess := ""
	if rem != nil {
		_, _, _, _, _, remClass, _ := rem.snapshotInfo()
		if remClass == remoteOutcomePrepLockSkipped {
			prevSess = rem.session
			_ = rem.wait()
			rem = nil
		} else if !slices.Equal(rem.groups, target.remotePlan.groups) {
			prevSess = rem.session
			rem.stopAndWait()
			replaced = rem
			replacedOut = rem.wait()
			rem = nil
		}
	}
	if rem == nil {
		sess := newSessionID()
		for sess == prevSess {
			sess = newSessionID()
		}
		workDir := ctx.workDir
		if workDir == "" {
			workDir = r.RepoDir
		}
		rem, err = r.newRemoteTask(sess, workDir, r.RepoDir, r.Config.Get("AMBI_TEST_REV"), ctx.logDir, r.remoteStepTimeout(), target.remotePlan.groups, false)
		if err != nil {
			return nil, replaced, replacedOut, err
		}
		rem.start(ctx.ctx, ctx.cleanups)
	}
	return rem, replaced, replacedOut, nil
}

func (r *Runner) runGUITargets(ctx *stepContext, stepName string, oses []string, narrowLinux bool, plan GUIPlan, out io.Writer) int {
	candidates, manualOSes := r.resolveGUITargetPlan(ctx.workDir, ctx.hasBase, ctx.changed, oses, narrowLinux, plan)
	var targets []guiTarget
	arm64Skipped := false
	arm64SkipReason := ""
	for i := range candidates {
		cand := &candidates[i]
		if cand.isRemoteLinux && cand.remotePlan.addLocalArm64 {
			fmt.Fprintf(out, "gui: linux native layer touched (%s); running local arm64 alongside remote amd64\n", cand.remotePlan.nativeHitReason)
		}
		if !cand.isRemoteLinux && cand.host != HostLocal {
			if ok, reason := r.probeHost(cand.host); !ok {
				fmt.Fprintf(out, "gui: skipping %s (%s)\n", cand.osName, reason)
				ctx.notes = append(ctx.notes, fmt.Sprintf("%s skipped: %s", cand.osName, reason))
				manualOSes = append(manualOSes, cand.osName)
				if cand.osName == "linux-arm64" {
					arm64Skipped = true
					arm64SkipReason = reason
				}
				continue
			}
		}
		targets = append(targets, *cand)
	}

	overall := 0
	if len(targets) > 0 {
		remoteAttached := false
		if slices.ContainsFunc(targets, func(t guiTarget) bool { return t.isRemoteLinux }) {
			defer func() {
				if !remoteAttached {
					if rem := ctx.consumeRemote(); rem != nil {
						rem.stopAndWait()
						appendRemoteEnvReport(ctx.logDir, stepName, rem, rem.wait())
					}
				}
			}()
		}
		releaseLock, ok := r.acquireGUISharedLock(ctx.ctx, ctx.cleanups, out)
		if !ok {
			return 1
		}
		defer releaseLock()

		// Mirror DAG cleanup ordering: worktree < LOCK_SH < <-targetsDone < targets.
		targetsDone := make(chan struct{})
		unregTargets := ctx.cleanups.push(func() { <-targetsDone })
		defer func() {
			close(targetsDone)
			unregTargets()
		}()

		for i := range targets {
			if !targets[i].isRemoteLinux {
				continue
			}
			rem, replaced, replacedOut, taskErr := r.prepareRemoteTaskForTarget(ctx, stepName, &targets[i], ctx.consumeRemote())
			if replaced != nil {
				appendRemoteEnvReport(ctx.logDir, stepName+"-prestarted", replaced, replacedOut)
			}
			if taskErr != nil {
				fmt.Fprintf(out, "gui: remote linux setup error: %v\n", taskErr)
				return 1
			}
			targets[i].remoteTask = rem
			remoteAttached = true
		}

		outcomes := make([]guiOutcome, len(targets))
		runWave := func(indices []int) {
			var wg sync.WaitGroup
			for _, idx := range indices {
				tgt := targets[idx]
				outcomes[idx].osName = tgt.osName
				wg.Add(1)
				go func(o *guiOutcome, t guiTarget) {
					defer wg.Done()
					if t.isRemoteLinux {
						o.code = r.runRemoteGUITarget(ctx, stepName, t, o)
						return
					}
					o.code = r.runGUITarget(ctx, stepName, t, o)
				}(&outcomes[idx], tgt)
			}
			wg.Wait()
		}
		var firstWave, quietWave []int
		for i, tgt := range targets {
			if tgt.osName == "darwin-visible" {
				quietWave = append(quietWave, i)
			} else {
				firstWave = append(firstWave, i)
			}
		}
		runWave(firstWave)
		if ctx.ctx == nil || ctx.ctx.Err() == nil {
			runWave(quietWave)
		} else if len(quietWave) > 0 {
			overall = 1
		}

		var arm64Outcome *guiOutcome
		for i := range outcomes {
			if outcomes[i].osName == "linux-arm64" {
				arm64Outcome = &outcomes[i]
				break
			}
		}
		for i := range outcomes {
			o := &outcomes[i]
			if o.needsDeferredFallback {
				r.applyDeferredArm64Fallback(o, arm64Outcome, arm64Skipped, arm64SkipReason)
			}
			if o.skipManual != "" {
				manualOSes = append(manualOSes, o.skipManual)
			}
			if len(o.notes) > 0 {
				ctx.notes = append(ctx.notes, o.notes...)
			}
			if o.remoteTask != nil {
				appendRemoteEnvReport(ctx.logDir, stepName, o.remoteTask, o.remoteOut)
			}
		}

		copyBuf := make([]byte, streamCopyBufSize)
		for i := range outcomes {
			o := &outcomes[i]
			if o.osName == "" {
				continue
			}
			fmt.Fprintf(out, "=== gui (%s)\n", o.osName)
			_, _ = out.Write(o.log.Bytes())
			if o.logPath != "" {
				if err := copyFileToWriter(out, o.logPath, copyBuf); err != nil {
					fmt.Fprintf(out, "gui: read %s: %v\n", o.logPath, err)
					o.code = 1
				}
			}
			if o.code == 1 {
				overall = 1
			} else if o.code == 2 && overall == 0 {
				overall = 2
			}
		}
	}

	if len(manualOSes) > 0 {
		fmt.Fprintf(out, "gui: also run the real-window tests on: %s\n", strings.Join(sortManualOSes(manualOSes), " "))
		if overall != 1 {
			overall = 2
		}
	}
	return overall
}

type guiOutcome struct {
	osName                string
	code                  int
	logPath               string
	log                   bytes.Buffer
	notes                 []string
	skipManual            string
	remoteTask            *remoteTask
	remoteOut             remoteOutcome
	needsDeferredFallback bool
}

func (r *Runner) runRemoteGUITarget(ctx *stepContext, stepName string, t guiTarget, o *guiOutcome) int {
	return r.runRemoteGUITargetWithHooks(ctx, stepName, t, o, nil, nil)
}

func (r *Runner) runRemoteGUITargetWithHooks(
	ctx *stepContext,
	stepName string,
	t guiTarget,
	o *guiOutcome,
	onRemoteTask func(*remoteTask),
	beforeFallback func(context.Context) error,
) int {
	remOut := t.remoteTask.waitContext(ctx.ctx)
	if remOut.class == remoteOutcomePrepLockSkipped {
		if ctx.ctx != nil && ctx.ctx.Err() != nil {
			o.remoteTask = t.remoteTask
			o.remoteOut = remOut
			return 1
		}
		prevSess := t.remoteTask.session
		sess := newSessionID()
		for sess == prevSess {
			sess = newSessionID()
		}
		workDir := ctx.workDir
		if workDir == "" {
			workDir = r.RepoDir
		}
		retryTask, taskErr := r.newRemoteTask(sess, workDir, r.RepoDir, r.Config.Get("AMBI_TEST_REV"), ctx.logDir, r.remoteStepTimeout(), t.remotePlan.groups, false)
		if taskErr != nil {
			o.remoteTask = t.remoteTask
			o.remoteOut = remOut
			fmt.Fprintf(&o.log, "gui: remote linux retry setup error: %v\n", taskErr)
			return 1
		}
		retryTask.start(ctx.ctx, ctx.cleanups)
		t.remoteTask = retryTask
		if onRemoteTask != nil {
			onRemoteTask(retryTask)
		}
		remOut = retryTask.waitContext(ctx.ctx)
	}
	o.remoteTask = t.remoteTask
	o.remoteOut = remOut

	treeHash, snapCommit, leftovers, fallback, prepared, _, _ := t.remoteTask.snapshotInfo()
	fmt.Fprintf(&o.log, "remote linux host=%s arch=amd64 groups=%s\n", t.remoteTask.cfg.Host, strings.Join(t.remoteTask.groups, " "))
	if treeHash != "" {
		fmt.Fprintf(&o.log, "remote tree=%s snapshot=%s\n", treeHash, snapCommit)
	}
	if prepared {
		fmt.Fprintln(&o.log, "remote image prepared (non-unattended prepare completed)")
	}
	if leftovers != "" {
		safeLeft := sanitizeRemoteError(leftovers)
		fmt.Fprintf(&o.log, "gui: 预清扫发现遗留: %s\n", safeLeft)
		o.notes = append(o.notes, "linux 遗留: "+safeLeft)
	}
	for _, line := range remOut.summaryLines {
		fmt.Fprintln(&o.log, line)
	}
	if remOut.logFetchErr != nil {
		safeFetch := sanitizeRemoteError(remOut.logFetchErr.Error())
		fmt.Fprintf(&o.log, "gui: WARN fetch remote full log failed (preserving outcome %s): %s\n", remOut.class, safeFetch)
		o.notes = append(o.notes, "linux full log fetch failed: "+safeFetch)
	}
	if remOut.logSaveErr != nil {
		fmt.Fprintf(&o.log, "gui: write remote linux-gui.log failed: %v\n", remOut.logSaveErr)
		return 1
	}
	if remOut.logSavedPath != "" {
		fmt.Fprintf(&o.log, "remote full log saved: %s\n", remOut.logSavedPath)
	}

	safeNote := sanitizeRemoteError(remOut.note)
	switch remOut.class {
	case remoteOutcomePass:
		if remOut.logFetchErr != nil {
			o.skipManual = "linux"
			return 2
		}
		return 0
	case remoteOutcomeAttention:
		if safeNote != "" {
			fmt.Fprintf(&o.log, "gui: linux (remote) %s\n", safeNote)
			o.notes = append(o.notes, "linux: "+safeNote)
		}
		return 2
	case remoteOutcomeCancelled:
		return 1
	case remoteOutcomePrepLockSkipped:
		return 1
	case remoteOutcomeTestFail, remoteOutcomeTimeout, remoteOutcomeOOM:
		fmt.Fprintf(&o.log, "gui: linux (remote %s) failed [%s]: %s\n", t.remoteTask.cfg.Host, remOut.class, safeNote)
		_, _ = io.WriteString(&o.log, formatRemoteReproduceLines(t.remoteTask))
		if remOut.class == remoteOutcomeTimeout {
			o.notes = append(o.notes, "linux: 超时")
		} else if remOut.class == remoteOutcomeOOM {
			o.notes = append(o.notes, "linux: OOM")
		} else {
			o.notes = append(o.notes, "linux: "+safeNote)
		}
		return 1
	case remoteOutcomeInfraFail:
		fmt.Fprintf(&o.log, "gui: remote linux infrastructure failure: %s\n", safeNote)
		if fallback == "fail" {
			fmt.Fprintln(&o.log, "gui: skipping linux (remote infrastructure failure; AMBI_TEST_REMOTE_LINUX_FALLBACK=fail)")
			o.notes = append(o.notes, "linux skipped: "+safeNote)
			o.skipManual = "linux"
			return 2
		}

		if t.remotePlan.addLocalArm64 {
			o.needsDeferredFallback = true
			return 2
		}

		// Verify local colima availability before claiming fallback was executed.
		if ok, probeReason := r.probeHost(HostLinux); !ok {
			fbMsg := sanitizeRemoteError(fmt.Sprintf("local colima unavailable (%s)", probeReason))
			t.remoteTask.setFallbackNote(fbMsg)
			o.remoteOut.fallbackNote = fbMsg
			fmt.Fprintf(&o.log, "gui: skipping linux fallback (%s) after remote failure (%s)\n", sanitizeRemoteError(probeReason), safeNote)
			o.notes = append(o.notes, "linux fallback skipped: "+sanitizeRemoteError(probeReason))
			o.skipManual = "linux"
			return 2
		}

		if beforeFallback != nil {
			if err := beforeFallback(ctx.ctx); err != nil {
				fmt.Fprintf(&o.log, "gui: local linux fallback wait aborted: %v\n", err)
				return 1
			}
		}

		reason := fmt.Sprintf("已回退 (%s)", safeNote)
		t.remoteTask.markFallbackUsed(safeNote)
		o.remoteOut.fallbackUsed = true
		o.remoteOut.fallbackNote = safeNote
		fmt.Fprintf(&o.log, "gui: linux %s -> running on local colima\n", reason)
		o.notes = append(o.notes, "linux "+reason)

		fbCtx := ctx
		if beforeFallback != nil {
			copied := *ctx
			copied.session = newSessionID()
			fbCtx = &copied
		}
		fbTarget := guiTarget{
			osName: "linux",
			host:   HostLinux,
			cmd:    t.remotePlan.localFallbackCmd,
			env:    r.linuxDockerEnv(),
		}
		return r.runGUITarget(fbCtx, stepName, fbTarget, o)
	default:
		return 1
	}
}

func (r *Runner) applyDeferredArm64Fallback(o *guiOutcome, arm64Outcome *guiOutcome, arm64Skipped bool, arm64SkipReason string) {
	safeNote := sanitizeRemoteError(o.remoteOut.note)
	if arm64Skipped || arm64Outcome == nil {
		fbMsg := sanitizeRemoteError(fmt.Sprintf("local colima unavailable (%s)", arm64SkipReason))
		if !arm64Skipped && arm64Outcome == nil {
			fbMsg = "local colima arm64 did not run"
		}
		o.remoteTask.setFallbackNote(fbMsg)
		o.remoteOut.fallbackNote = fbMsg
		fmt.Fprintf(&o.log, "gui: skipping linux fallback; %s (remote: %s)\n", fbMsg, safeNote)
		o.notes = append(o.notes, "linux fallback skipped: "+fbMsg)
		o.skipManual = "linux"
		o.code = 2
		return
	}

	reason := fmt.Sprintf("已回退 (%s)", safeNote)
	o.remoteTask.markFallbackUsed(safeNote)
	o.remoteOut.fallbackUsed = true
	o.remoteOut.fallbackNote = safeNote
	o.notes = append(o.notes, "linux "+reason)
	fmt.Fprintf(&o.log, "gui: linux %s; covered by concurrent local colima arm64 run (exit %d)\n", reason, arm64Outcome.code)
	o.code = arm64Outcome.code
}

// runGUITarget runs one host's real-window command with its output in
// <logDir>/<step>-<os>.log (or <step>-target-<os>.log when <step>-<os> matches
// a top-level manifest step name, or o.log without a log directory). After a
// Linux container run, timed out or interrupted too, the containers labelled
// with the run's session are removed.
func (r *Runner) runGUITarget(ctx *stepContext, stepName string, t guiTarget, o *guiOutcome) int {
	var w io.Writer = &o.log
	var f *os.File
	if ctx.logDir != "" {
		logBase := fmt.Sprintf("%s-%s", stepName, t.osName)
		if _, collides := findStep(r.Manifest, logBase); collides {
			logBase = fmt.Sprintf("%s-target-%s", stepName, t.osName)
		}
		o.logPath = filepath.Join(ctx.logDir, logBase+".log")
		var err error
		if f, err = os.Create(o.logPath); err != nil {
			fmt.Fprintf(&o.log, "gui: create %s: %v\n", o.logPath, err)
			o.logPath = ""
			return 1
		}
		w = f
	}
	runOrYieldContainers := func() {}
	if t.host == HostLinux {
		var containerOnce sync.Once
		removeTo := func(dst io.Writer) {
			containerOnce.Do(func() { r.removeSessionContainers(ctx.session, t.env, dst) })
		}
		runOrYieldContainers = ctx.cleanups.pushScoped(
			func() { removeTo(io.Discard) },
			func() { removeTo(w) },
		)
	}
	rc := r.execStepCmd(ctx, t.env, w, t.cmd)
	runOrYieldContainers()
	code, _ := NormalizeExitCode(rc)
	if f != nil {
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			fmt.Fprintf(&o.log, "gui: write %s: %v\n", o.logPath, err)
			code = 1
		}
	}
	return code
}

func isLinuxWPEOnlyFile(f string) bool {
	return strings.HasPrefix(f, "internal/platform/linuxwpe/") ||
		strings.HasPrefix(f, "scripts/linux/wpe-") ||
		f == "scripts/linux/build-wpe-runtime.sh" ||
		strings.HasPrefix(f, "e2e/gui_webview_linux") ||
		f == "internal/platform/wayland/webview_linux.go" ||
		f == "internal/platform/wayland/webview_linux_test.go" ||
		f == "internal/platform/x11/webview_linux.go" ||
		f == "internal/platform/x11/webview_linux_test.go" ||
		strings.HasPrefix(f, "ui/webview")
}

// The platform loops poll and dispatch WPE alongside native events. Changes
// to those loops or the AT-SPI bridge need both native and WPE coverage.
func isSharedLinuxWPEFile(f string) bool {
	switch f {
	case "internal/platform/wayland/platform_linux.go", "internal/platform/x11/platform_linux.go",
		"internal/platform/wayland/accessibility_linux.go", "internal/platform/x11/accessibility_linux.go",
		"internal/platform/wayland/services_linux.go", "internal/platform/x11/xsettings_linux.go",
		"internal/platform/linuxdesktop/atspi_linux.go", "internal/platform/linuxdesktop/settings_linux.go",
		"internal/platform/linuxdesktop/services_linux.go":
		return true
	}
	return false
}

func narrowLinuxGUICmd(cmd []string, plan GUIPlan, hasBase bool, changed []string, linuxPatterns []string) []string {
	out := slices.Clone(cmd)
	if len(out) < 2 || filepath.Base(out[0]) != "container-test.sh" || out[len(out)-1] != "all" {
		return out
	}
	if !hasBase {
		return append(out, "wpe")
	}

	hasWPE := false
	for _, f := range changed {
		if isLinuxWPEOnlyFile(f) || isSharedLinuxWPEFile(f) {
			hasWPE = true
			break
		}
	}

	for _, h := range plan.Hits {
		if h.Target == "all" {
			if hasWPE {
				return append(out, "wpe")
			}
			return out
		}
	}

	var linuxRegexes []*regexp.Regexp
	for _, p := range linuxPatterns {
		if re, err := regexp.Compile("^" + p); err == nil {
			linuxRegexes = append(linuxRegexes, re)
		}
	}
	isLinuxFile := func(f string) bool {
		for _, re := range linuxRegexes {
			if re.MatchString(f) {
				return true
			}
		}
		return false
	}

	groupSet := map[string]bool{}
	expandNonWPEAll := false
	for _, f := range changed {
		if !isLinuxFile(f) || isLinuxWPEOnlyFile(f) {
			continue
		}
		mapped, all := mapLinuxChangedFileGroups(f)
		if all {
			expandNonWPEAll = true
			break
		}
		for _, g := range mapped {
			groupSet[g] = true
		}
	}

	prefix := slices.Clone(out[:len(out)-1])
	var groups []string
	if expandNonWPEAll {
		groups = append(groups, "all")
	} else {
		if groupSet["ime"] {
			delete(groupSet, "wayland-ime")
		}
		for _, g := range []string{"x11", "x11-wm", "wayland", "sway", "ime", "wayland-ime"} {
			if groupSet[g] {
				groups = append(groups, g)
			}
		}
	}
	if hasWPE {
		groups = append(groups, "wpe")
	}
	if len(groups) == 0 {
		return out
	}
	return append(prefix, groups...)
}

func mapLinuxChangedFileGroups(f string) (groups []string, expandAll bool) {
	switch {
	case f == "internal/platform/x11/titlebar_linux_test.go",
		f == "internal/platform/x11/geometry_linux_test.go":
		return []string{"x11", "x11-wm"}, false
	case strings.HasPrefix(f, "internal/platform/x11/") && strings.HasSuffix(f, "_test.go"):
		return []string{"x11"}, false
	case strings.HasPrefix(f, "internal/platform/x11/") && strings.HasSuffix(f, ".go"):
		return []string{"x11", "x11-wm", "ime"}, false
	case f == "scripts/linux/x11-test.sh",
		f == "scripts/linux/ime.Dockerfile":
		return []string{"x11-wm", "ime"}, false
	case f == "scripts/linux/atspi-test.sh":
		return []string{"x11"}, false
	case f == "scripts/linux/atspi-tree-test.py":
		return []string{"x11", "wayland"}, false
	case f == "scripts/linux/ime-test.sh",
		strings.HasPrefix(f, "e2e/ime/"):
		return []string{"ime"}, false
	case f == "scripts/linux/wayland-ime-test.sh":
		return []string{"wayland-ime"}, false
	case f == "scripts/linux/wayland-sway-test.sh":
		return []string{"sway", "wayland-ime"}, false
	case f == "scripts/linux/wayland-test.sh",
		f == "scripts/linux/wayland-atspi-test.sh",
		f == "scripts/linux/wayland-frame-bench.py":
		return []string{"wayland"}, false
	default:
		// Core wayland/linuxdesktop/sni/gui.Dockerfile/container-test changes
		// exercise the entire container matrix (including x11-wm and ime).
		return nil, true
	}
}

// defaultStopGrace is how long a stopped step's process group has between
// SIGTERM and SIGKILL, and how long its output pipes may stay open after the
// leader exits.
const defaultStopGrace = 15 * time.Second

// sessionLabel is the Docker label that identifies the containers a run
// starts; container scripts read the value from AMBI_TEST_SESSION.
const sessionLabel = "ambi.test.session"

// dockerCleanupTimeout bounds the removal of a session's containers.
const dockerCleanupTimeout = 60 * time.Second

// ParseStepTimeout parses AMBI_TEST_STEP_TIMEOUT; 0 disables the limit.
func ParseStepTimeout(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("AMBI_TEST_STEP_TIMEOUT=%q: want a duration such as 4h or 90m, or 0 for no limit", raw)
	}
	return d, nil
}

func newSessionID() string {
	var buf [4]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("ambi-test-%d-%x", os.Getpid(), buf)
}

func withStepTimeout(root context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(root, timeout)
	}
	return context.WithCancel(root)
}

// runStepWithLog runs one step under its own deadline with the output in
// <logDir>/<step>.log and on stdout. The returned note explains a failure the
// step's own output does not show.
func (r *Runner) runStepWithLog(root context.Context, timeout time.Duration, name string, ctx *stepContext, logDir string, cleanups *cleanupStack) (int, string) {
	rc, note, _ := r.runStepWithLogMode(root, root, timeout, name, ctx, logDir, cleanups, outputDirect, nil)
	return rc, note
}

func (r *Runner) runStepWithLogMode(
	root, schedCtx context.Context,
	timeout time.Duration,
	name string,
	ctx *stepContext,
	logDir string,
	cleanups *cleanupStack,
	mode stepOutputMode,
	lockedOut *lockedWriter,
) (int, string, bool) {
	termOut := r.Stdout
	if lockedOut != nil {
		termOut = lockedOut
	}
	logPath := filepath.Join(logDir, name+".log")
	f, err := os.Create(logPath)
	if err != nil {
		fmt.Fprintf(termOut, "test.sh: create %s: %v\n", logPath, err)
		canceledByAbort := schedCtx.Err() != nil && root.Err() == nil
		return 1, fmt.Sprintf("create log failed: %v", err), canceledByAbort
	}
	stepLog := &syncSafeFile{f: f}
	unregLog := cleanups.push(func() { _ = stepLog.closeSync() })
	defer unregLog()
	var mirror io.Writer
	if mode == outputDirect {
		mirror = termOut
	}
	out := &teeWriter{primary: stepLog, mirror: mirror}

	var (
		stepCtx context.Context
		cancel  context.CancelFunc
	)
	if r.stepTimeoutFn != nil {
		stepCtx, cancel = r.stepTimeoutFn(schedCtx, name, timeout)
	} else {
		stepCtx, cancel = withStepTimeout(schedCtx, timeout)
	}
	ctx.ctx = stepCtx
	ctx.step = name
	ctx.notes = nil
	rc := r.runStep(name, ctx, out)
	// Snapshot timeout and abort flags before cancel() marks stepCtx done.
	timedOut := root.Err() == nil && errors.Is(stepCtx.Err(), context.DeadlineExceeded)
	canceledByAbort := !timedOut && schedCtx.Err() != nil && root.Err() == nil && rc != 0 && rc != 2
	cancel()
	ctx.ctx = schedCtx

	notes := ctx.notes
	ctx.notes = nil
	if timedOut {
		fmt.Fprintf(out, "test.sh: %s timed out after %s (AMBI_TEST_STEP_TIMEOUT); its processes were stopped\n", name, timeout)
		rc = 1
		notes = append([]string{"timed out after " + timeout.String()}, notes...)
	}
	note := strings.Join(notes, "; ")
	if err := stepLog.closeSync(); err != nil {
		fmt.Fprintf(termOut, "test.sh: write %s: %v\n", logPath, err)
		if rc == 0 || rc == 2 {
			rc = 1
		}
		note = fmt.Sprintf("log write failed: %v", err)
		return rc, note, canceledByAbort
	}
	if mode == outputBuffered && root.Err() == nil && !canceledByAbort {
		replayStepLog(lockedOut, root, name, logPath)
	}
	return rc, note, canceledByAbort
}

// teeWriter writes to the step log, whose errors fail the step, and mirrors
// the output to the terminal on a best-effort basis.
type teeWriter struct {
	primary io.Writer
	mirror  io.Writer
}

func (w *teeWriter) Write(p []byte) (int, error) {
	n, err := w.primary.Write(p)
	if w.mirror != nil {
		_, _ = w.mirror.Write(p)
	}
	return n, err
}

// syncSafeFile is a step log: it remembers the first write error and rejects
// writes after close, so lost log output fails the step.
type syncSafeFile struct {
	mu     sync.Mutex
	f      *os.File
	err    error
	closed bool
}

func (w *syncSafeFile) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		if w.err == nil {
			w.err = fs.ErrClosed
		}
		return 0, fs.ErrClosed
	}
	n, err := w.f.Write(p)
	if err != nil && w.err == nil {
		w.err = err
	}
	return n, err
}

// closeSync flushes and closes the file once and returns the first error.
func (w *syncSafeFile) closeSync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.closed = true
		syncErr := w.f.Sync()
		closeErr := w.f.Close()
		if w.err == nil {
			w.err = errors.Join(syncErr, closeErr)
		}
	}
	return w.err
}

type errTrackingWriter struct {
	mu  sync.Mutex
	w   io.Writer
	err error
}

func (w *errTrackingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.w.Write(p)
	if err != nil && w.err == nil {
		w.err = err
	}
	return n, err
}

func (w *errTrackingWriter) firstErr() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func (r *Runner) execStepCmd(ctx *stepContext, extraEnv []string, out io.Writer, argv []string) int {
	if r.ExecStep == nil {
		cloned := false
		appendEnv := func(kv string) {
			if !cloned {
				extraEnv = slices.Clone(extraEnv)
				cloned = true
			}
			extraEnv = append(extraEnv, kv)
		}
		if ctx.logDir != "" && ctx.step != "" {
			// gotest keeps its shard logs with the step's log (D3403).
			appendEnv(gotestLogDirEnv + "=" + filepath.Join(ctx.logDir, ctx.step+"-gotest"))
		}
		if ctx.exclusiveOwnerPID > 0 {
			appendEnv(exclusiveOwnerPIDEnv + "=" + strconv.Itoa(ctx.exclusiveOwnerPID))
		}
	}
	return r.execCmdContext(ctx.ctx, ctx.cleanups, ctx.session, ctx.workDir, extraEnv, out, argv)
}

// execCmdContext runs argv as the leader of a new process group. When ctx
// ends (step timeout or shutdown signal) the group gets SIGTERM and, after
// the stop grace, SIGKILL. The output pipes are closed at most one grace
// after the leader exits, and any process left in the group afterwards is
// stopped the same way, so a step never leaves processes behind. A shutdown
// waits for all of this through the cleanup stack.
func (r *Runner) execCmdContext(ctx context.Context, cleanups *cleanupStack, session, workDir string, extraEnv []string, out io.Writer, argv []string) int {
	if r.ExecStep != nil {
		return r.ExecStep(workDir, extraEnv, out, argv)
	}
	if out == nil {
		out = io.Discard
	}
	if len(argv) == 0 {
		fmt.Fprintln(out, "test.sh: empty command")
		return 1
	}
	if ctx == nil {
		ctx = context.Background()
	}
	bin := argv[0]
	if strings.Contains(bin, "/") && !filepath.IsAbs(bin) {
		bin = filepath.Join(workDir, filepath.FromSlash(bin))
	}
	env := extraEnv
	if session != "" {
		env = append(slices.Clone(extraEnv), "AMBI_TEST_SESSION="+session)
	}
	tw := &errTrackingWriter{w: out}
	cmds := stepCommands{ctx: ctx, cleanups: cleanups, grace: r.stopGrace, log: out}
	waitErr := cmds.run(workDir, r.Config.ChildEnv(env...), tw, tw, bin, argv[1:]...)
	if ctx.Err() != nil {
		fmt.Fprintf(out, "test.sh: stopped %s: %v\n", argv[0], ctx.Err())
		return 1
	}
	if wErr := tw.firstErr(); wErr != nil {
		fmt.Fprintf(out, "test.sh: write %s output: %v\n", argv[0], wErr)
		return 1
	}
	if waitErr != nil {
		if errors.Is(waitErr, exec.ErrWaitDelay) {
			return 0
		}
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(out, "test.sh: run %s: %v\n", argv[0], waitErr)
		return 1
	}
	return 0
}

// stepCommands supervises both ordinary steps and benchmark subprocesses.
// Benchmarks need separate streams so diagnostics never enter sample data.
type stepCommands struct {
	ctx      context.Context
	cleanups *cleanupStack
	grace    time.Duration
	log      io.Writer
}

func (c stepCommands) run(dir string, env []string, stdout, stderr io.Writer, name string, args ...string) error {
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	grace := c.grace
	if grace <= 0 {
		grace = defaultStopGrace
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdout, cmd.Stderr = stdout, stderr
	setProcessGroup(cmd)
	var group processGroup
	cmd.Cancel = func() error {
		group.terminate(cmd.Process)
		return nil
	}
	cmd.WaitDelay = grace

	done := make(chan struct{})
	unreg := c.cleanups.push(func() { <-done })
	defer unreg()
	defer close(done)

	err := cmd.Run()
	if group.stopRest(cmd.Process, grace) && ctx.Err() == nil && c.log != nil {
		fmt.Fprintf(c.log, "test.sh: %s left processes behind; they were stopped\n", name)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (c stepCommands) output(dir string, env []string, name string, args ...string) ([]byte, error) {
	var buf bytes.Buffer
	err := c.run(dir, env, &buf, nil, name, args...)
	return buf.Bytes(), err
}

// processGroup tracks when a step's process group was sent SIGTERM.
type processGroup struct {
	mu     sync.Mutex
	termAt time.Time
}

func (g *processGroup) terminate(p *os.Process) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.termAt.IsZero() {
		g.termAt = time.Now()
		_ = terminateProcessGroup(p)
	}
}

// stopRest stops what is left of the group after its leader was reaped:
// SIGTERM unless already sent, SIGKILL once the grace since SIGTERM ends. It
// reports whether any process was left.
func (g *processGroup) stopRest(p *os.Process, grace time.Duration) bool {
	if !processGroupAlive(p) {
		return false
	}
	g.terminate(p)
	g.mu.Lock()
	deadline := g.termAt.Add(grace)
	g.mu.Unlock()
	for time.Now().Before(deadline) {
		if !processGroupAlive(p) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	killProcessGroup(p)
	for range 250 {
		if !processGroupAlive(p) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

// stopRestWithDeadline stops any remaining processes in p's group after its
// leader exits, escalating to SIGKILL at min(g.termAt+termGrace, killDeadline)
// and bounding polling by killDeadline. When killDeadline has already passed
// and the group is still alive, SIGKILL is still delivered before returning.
func (g *processGroup) stopRestWithDeadline(p *os.Process, termGrace time.Duration, killDeadline time.Time) bool {
	if !processGroupAlive(p) {
		return false
	}
	g.terminate(p)
	g.mu.Lock()
	termAt := g.termAt
	g.mu.Unlock()
	termDeadline := minTime(termAt.Add(termGrace), killDeadline)
	for time.Now().Before(termDeadline) {
		if !processGroupAlive(p) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		if !processGroupAlive(p) {
			return true
		}
		killProcessGroup(p)
		if !time.Now().Before(killDeadline) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// removeSessionContainers removes every container labelled with the run's
// session, also after an interrupted or timed-out container step. env selects
// the Docker daemon the step used.
func (r *Runner) removeSessionContainers(session string, env []string, out io.Writer) {
	if session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dockerCleanupTimeout)
	defer cancel()
	docker := r.docker
	if docker == nil {
		docker = func(ctx context.Context, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, "docker", args...)
			cmd.Env = r.Config.ChildEnv(env...)
			return cmd.Output()
		}
	}
	listed, err := docker(ctx, sessionContainersArgs(session)...)
	if err != nil {
		fmt.Fprintf(out, "test.sh: list containers of session %s: %v\n", session, err)
		return
	}
	ids := strings.Fields(string(listed))
	if len(ids) == 0 {
		return
	}
	if _, err := docker(ctx, append([]string{"rm", "-f"}, ids...)...); err != nil {
		fmt.Fprintf(out, "test.sh: remove containers of session %s (%s): %v\n", session, strings.Join(ids, " "), err)
		return
	}
	fmt.Fprintf(out, "test.sh: removed %d leftover container(s) of session %s\n", len(ids), session)
}

func sessionContainersArgs(session string) []string {
	return []string{"ps", "-aq", "--filter", "label=" + sessionLabel + "=" + session}
}

// AcceptBench updates bench-base to revArg (or the last daily revision when
// empty) and updates last-result if it matches that revision.
func (r *Runner) AcceptBench(revArg string) int {
	target := revArg
	if target == "" {
		last, ok, err := ReadLastResult(r.StateDir)
		if err != nil || !ok || last.Rev == "" {
			fmt.Fprintf(r.Stderr, "accept-bench: no revision given and no daily run recorded in %s\n", r.StateDir)
			return 1
		}
		target = last.Rev
	}
	rev, err := r.gitOutput(r.RepoDir, "rev-parse", "--verify", target+"^{commit}")
	if err != nil {
		fmt.Fprintf(r.Stderr, "accept-bench: invalid revision %q: %v\n", target, err)
		return 1
	}
	if err := WriteStateLine(r.StateDir, "bench-base", rev); err != nil {
		fmt.Fprintf(r.Stderr, "accept-bench: write bench-base: %v\n", err)
		return 1
	}
	fmt.Fprintf(r.Stdout, "daily benchmark baseline: %s\n", rev)

	if last, ok, err := ReadLastResult(r.StateDir); err == nil && ok && last.Rev == rev {
		last.AcceptBenchSteps()
		if err := WriteLastResult(r.StateDir, last); err != nil {
			fmt.Fprintf(r.Stderr, "accept-bench: update last-result: %v\n", err)
			return 1
		}
		r.dailyStatus(r.Stdout, last)
	}
	fmt.Fprintln(r.Stdout, "A regression accepted here needs its reason in docs/DECISIONS.md (D1484).")
	return 0
}

func (r *Runner) buildEnvReport(workDir, runName string, steps []string, headRev, base, mergeBase string, changed []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "tier %s: %s\n", runName, strings.Join(steps, " "))

	dirtySuffix := ""
	if err := r.gitRun(workDir, "diff", "--quiet", "HEAD"); err != nil {
		dirtySuffix = " with uncommitted changes"
	}
	fmt.Fprintf(&b, "rev %s%s\n", headRev, dirtySuffix)

	baseLabel := base
	if baseLabel == "" {
		baseLabel = "none"
	}
	mbLabel := mergeBase
	if mbLabel == "" {
		mbLabel = "none"
	}
	fmt.Fprintf(&b, "base %s (merge base %s); %d changed files\n", baseLabel, mbLabel, len(changed))

	if len(r.Config.Cleared) > 0 {
		fmt.Fprintf(&b, "cleared from the environment: %s\n", strings.Join(r.Config.Cleared, " "))
	}

	appendCmdLine(&b, workDir, "go", "version")
	if out := captureCmd(workDir, "uname", "-a"); out != "" {
		b.WriteString(out)
		b.WriteByte('\n')
	} else {
		fmt.Fprintf(&b, "%s/%s\n", runtime.GOOS, runtime.GOARCH)
	}
	if r.OS == "darwin" {
		if hw := captureCmd(workDir, "sysctl", "-n", "machdep.cpu.brand_string", "hw.ncpu", "hw.memsize"); hw != "" {
			b.WriteString(strings.Join(strings.Split(hw, "\n"), " "))
			b.WriteByte('\n')
		}
		if batt := captureCmd(workDir, "pmset", "-g", "batt"); batt != "" {
			first, _, _ := strings.Cut(batt, "\n")
			b.WriteString(first)
			b.WriteByte('\n')
		}
	}
	appendCmdLine(&b, workDir, "uptime")

	for _, line := range r.Config.SortedSettings() {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func (r *Runner) gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (r *Runner) gitRun(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	return cmd.Run()
}

func appendCmdLine(b *strings.Builder, dir, name string, args ...string) {
	if out := captureCmd(dir, name, args...); out != "" {
		b.WriteString(out)
		b.WriteByte('\n')
	}
}

func captureCmd(dir, name string, args ...string) string {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func generateSeeds(n int) (string, error) {
	if n <= 0 {
		return "", nil
	}
	parts := make([]string, 0, n)
	var buf [4]byte
	for range n {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		parts = append(parts, strconv.FormatUint(uint64(binary.LittleEndian.Uint32(buf[:])), 10))
	}
	return strings.Join(parts, ","), nil
}

func mainRepoRoot(repoDir string) string {
	cmd := exec.Command("git", "rev-parse", "--git-common-dir")
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	common := strings.TrimSpace(string(out))
	if common == "" {
		return ""
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(repoDir, common)
	}
	common = filepath.Clean(common)
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	return common
}

func linkThirdParty(repoDir, treeDir string, errOut io.Writer) {
	if absRepo, err := filepath.Abs(repoDir); err == nil {
		repoDir = absRepo
	}
	mainRoot := mainRepoRoot(repoDir)
	hasDepsTool := false
	if _, err := os.Stat(filepath.Join(treeDir, "cmd", "ambi-dependencies", "main.go")); err == nil {
		hasDepsTool = true
	}
	for _, dep := range []struct {
		component string
		target    string
		rel       string
	}{
		{"wgpu", "", "third_party/wgpu"},
		{"accesskit", "", "third_party/accesskit"},
		{"webview2", "windows-amd64", "third_party/webview2/windows-amd64"},
	} {
		relOS := filepath.FromSlash(dep.rel)
		src := filepath.Join(repoDir, relOS)
		if info, err := os.Stat(src); err != nil || !info.IsDir() {
			src = ""
			if mainRoot != "" && mainRoot != repoDir {
				cand := filepath.Join(mainRoot, relOS)
				if info, err := os.Stat(cand); err == nil && info.IsDir() {
					if hasDepsTool {
						args := []string{"run", "./cmd/ambi-dependencies", "verify", "-components", dep.component, "-dir", mainRoot}
						if dep.target != "" {
							args = append(args, "-target", dep.target)
						}
						cmd := exec.Command("go", args...)
						cmd.Dir = treeDir
						if out, vErr := cmd.CombinedOutput(); vErr != nil {
							if errOut != nil {
								fmt.Fprintf(errOut, "test.sh: skipping main repo %s (%s): %v (%s)\n", dep.rel, mainRoot, vErr, strings.TrimSpace(string(out)))
							}
							continue
						}
					}
					src = cand
				}
			}
		}
		if src == "" {
			continue
		}
		dst := filepath.Join(treeDir, relOS)
		if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
				_ = os.Symlink(src, dst)
			}
		}
	}
}
