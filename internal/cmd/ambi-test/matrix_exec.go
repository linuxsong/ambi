package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// matrixCorePool dynamically allocates CPU core tokens across concurrent
// cross-platform build/vet/test-compile steps. Remaining tail work expands up
// to the full host CPU count instead of staying pinned to ncpu/jobs.
type matrixCorePool struct {
	mu      sync.Mutex
	cond    *sync.Cond
	total   int
	used    int
	maxJobs int
	running int
}

func newMatrixCorePool(totalCores, maxJobs int) *matrixCorePool {
	if totalCores < 1 {
		totalCores = 1
	}
	if maxJobs < 1 {
		maxJobs = 1
	}
	p := &matrixCorePool{total: totalCores, maxJobs: maxJobs}
	p.cond = sync.NewCond(&p.mu)
	return p
}

func (p *matrixCorePool) acquire(ctx context.Context, queuedCount func() int) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.used >= p.total || p.running >= p.maxJobs {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		p.cond.Wait()
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	free := p.total - p.used
	pending := 1
	if queuedCount != nil {
		pending += max(0, queuedCount())
	}
	slotsLeft := max(1, min(p.maxJobs-p.running, pending))
	grant := free
	if !(slotsLeft == 1 && p.running == 0) {
		want := (free + slotsLeft - 1) / slotsLeft
		grant = max(1, min(free, want))
	}
	p.used += grant
	p.running++
	return grant, nil
}

func (p *matrixCorePool) release(n int) {
	p.mu.Lock()
	p.used -= n
	if p.used < 0 {
		p.used = 0
	}
	p.running--
	if p.running < 0 {
		p.running = 0
	}
	p.cond.Broadcast()
	p.mu.Unlock()
}

func (p *matrixCorePool) wakeAll() {
	p.mu.Lock()
	p.cond.Broadcast()
	p.mu.Unlock()
}

type matrixWorkKind uint8

const (
	workIOSBuild matrixWorkKind = iota
	workWarmBuild
	workVet
	workTestBatch
	workTagBuild
	workTagMainBuild
)

type matrixWorkItem struct {
	targetIdx int
	kind      matrixWorkKind
	tags      string
	pkgs      []string
}

type targetExecState struct {
	plan   targetPlan
	mu     sync.Mutex
	log    bytes.Buffer
	failed bool
	rc     int
	rem    int // remaining work items (including warm build)
}

func (ts *targetExecState) isFailed() bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.failed
}

func (ts *targetExecState) appendLog(data []byte) {
	if len(data) == 0 {
		return
	}
	ts.mu.Lock()
	_, _ = ts.log.Write(data)
	ts.mu.Unlock()
}

func (ts *targetExecState) markFailed(rc int, msg string) {
	ts.mu.Lock()
	if !ts.failed {
		ts.failed = true
		if rc == 0 {
			rc = 1
		}
		ts.rc = rc
	}
	if msg != "" {
		_, _ = ts.log.WriteString(msg)
		if !strings.HasSuffix(msg, "\n") {
			_ = ts.log.WriteByte('\n')
		}
	}
	ts.mu.Unlock()
}

func stripEnvKeys(baseEnv []string, keys ...string) []string {
	out := make([]string, 0, len(baseEnv))
	for _, kv := range baseEnv {
		drop := false
		for _, k := range keys {
			if strings.HasPrefix(kv, k+"=") {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}

func detectHostEnv(ctx context.Context, repoDir string, env []string) (goos, goarch, cgo string, err error) {
	cmd := exec.CommandContext(ctx, "go", "env", "GOOS", "GOARCH", "CGO_ENABLED")
	cmd.Dir = repoDir
	cmd.Env = stripEnvKeys(env, "GOFLAGS")
	out, err := cmd.Output()
	if err != nil {
		return "", "", "", fmt.Errorf("check.sh: go env GOOS GOARCH CGO_ENABLED: %w", err)
	}
	lines := strings.Fields(string(out))
	if len(lines) != 3 {
		return "", "", "", fmt.Errorf("check.sh: unexpected go env output: %q", strings.TrimSpace(string(out)))
	}
	return lines[0], lines[1], lines[2], nil
}

func detectHostTriple(ctx context.Context, repoDir string, env []string) (string, error) {
	goos, goarch, cgo, err := detectHostEnv(ctx, repoDir, env)
	if err != nil {
		return "", err
	}
	return goos + "/" + goarch + "/" + cgo, nil
}

func runCheckMatrixCommand(args, rawEnv []string, repoDir string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "ambi-test check-matrix: unexpected arguments %q\n", strings.Join(args, " "))
		return 1
	}
	envMap := parseEnvSlice(rawEnv)
	rawTargets, targetsSet := envMap["AMBI_CHECK_TARGETS"]
	targets, err := parseMatrixTargets(rawTargets, targetsSet)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ncpu := runtime.NumCPU()
	jobs, err := resolveMatrixJobs(envMap["AMBI_CHECK_JOBS"], ncpu)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	hostTriple, err := detectHostTriple(context.Background(), repoDir, rawEnv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	plan, err := buildMatrixPlan(repoDir, targets, hostTriple)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	dryrun := envMap["AMBI_CHECK_DRYRUN"] != ""
	if dryrun {
		printMatrixDryrun(stdout, plan, max(1, ncpu/jobs))
		return 0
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

	rc := executeMatrixPlan(ctx, plan, rawEnv, ncpu, jobs, stderr)
	sigMu.Lock()
	interrupted := sig
	sigMu.Unlock()
	if interrupted != nil {
		return signalExitCode(interrupted)
	}
	return rc
}

func formatMatrixArgs(item matrixWorkItem, p int) []string {
	pStr := strconv.Itoa(p)
	switch item.kind {
	case workIOSBuild:
		return append([]string{"build", "-p", pStr}, item.pkgs...)
	case workWarmBuild:
		return []string{"build", "-p", pStr, "./..."}
	case workVet:
		return []string{"vet", "-p", pStr, "./..."}
	case workTestBatch:
		args := []string{"test", "-c", "-p", pStr}
		if item.tags != "" {
			args = append(args, "-tags", item.tags)
		}
		args = append(args, "-o", "<tmp>/")
		return append(args, item.pkgs...)
	case workTagBuild:
		args := make([]string, 0, 5+len(item.pkgs))
		args = append(args, "build", "-tags", item.tags, "-p", pStr)
		return append(args, item.pkgs...)
	case workTagMainBuild:
		return []string{"build", "-tags", item.tags, "-p", pStr, "-o", "<tmp>/main", item.pkgs[0]}
	default:
		return nil
	}
}

func printMatrixDryrun(w io.Writer, plan *matrixPlan, p int) {
	for i := range plan.targets {
		tp := &plan.targets[i]
		fmt.Fprintf(w, "=== dryrun: %s ===\n", tp.target)
		prefix := fmt.Sprintf("DRYRUN: GOOS=%s GOARCH=%s CGO_ENABLED=0 go ", tp.goos, tp.goarch)
		items := append(phase1ItemsFor(0, tp), phase2ItemsFor(0, tp)...)
		for _, item := range items {
			fmt.Fprintf(w, "%s%s\n", prefix, strings.Join(formatMatrixArgs(item, p), " "))
		}
	}
}

func phase1ItemsFor(targetIdx int, tp *targetPlan) []matrixWorkItem {
	if tp.isIOS {
		return []matrixWorkItem{{targetIdx: targetIdx, kind: workIOSBuild, pkgs: tp.iosPkgs}}
	}
	return []matrixWorkItem{{targetIdx: targetIdx, kind: workWarmBuild}}
}

func phase2ItemsFor(targetIdx int, tp *targetPlan) []matrixWorkItem {
	if tp.isIOS {
		return nil
	}
	var items []matrixWorkItem
	if tp.runVet {
		items = append(items, matrixWorkItem{targetIdx: targetIdx, kind: workVet})
	}
	for _, batch := range tp.baseTests {
		items = append(items, matrixWorkItem{targetIdx: targetIdx, kind: workTestBatch, pkgs: batch})
	}
	for _, tj := range tp.tagJobs {
		if len(tj.buildPkgs) > 0 {
			items = append(items, matrixWorkItem{targetIdx: targetIdx, kind: workTagBuild, tags: tj.tags, pkgs: tj.buildPkgs})
		}
		for _, mainPkg := range tj.mainBuildPkgs {
			items = append(items, matrixWorkItem{targetIdx: targetIdx, kind: workTagMainBuild, tags: tj.tags, pkgs: []string{mainPkg}})
		}
		for _, batch := range tj.testBatches {
			items = append(items, matrixWorkItem{targetIdx: targetIdx, kind: workTestBatch, tags: tj.tags, pkgs: batch})
		}
	}
	return items
}

func executeMatrixPlan(ctx context.Context, plan *matrixPlan, baseEnv []string, ncpu, jobs int, stderr io.Writer) int {
	return executeMatrixPlanWithRunner(ctx, plan, baseEnv, ncpu, jobs, stderr, runGoMatrixItem)
}

type matrixItemRunner func(ctx context.Context, repoDir string, baseEnv []string, tp targetPlan, item matrixWorkItem, p int) (output []byte, rc int)

func executeMatrixPlanWithRunner(
	ctx context.Context,
	plan *matrixPlan,
	baseEnv []string,
	ncpu, jobs int,
	stderr io.Writer,
	runItem matrixItemRunner,
) int {
	pool := newMatrixCorePool(ncpu, jobs)
	stopWake := context.AfterFunc(ctx, pool.wakeAll)
	defer stopWake()

	states := make([]*targetExecState, len(plan.targets))
	var (
		qMu   sync.Mutex
		qCond = sync.NewCond(&qMu)
		queue []matrixWorkItem
		done  int
	)
	for i := range plan.targets {
		tp := &plan.targets[i]
		p1 := phase1ItemsFor(i, tp)
		p2 := phase2ItemsFor(i, tp)
		states[i] = &targetExecState{plan: *tp, rem: len(p1) + len(p2)}
		queue = append(queue, p1...)
	}
	totalTargets := len(plan.targets)
	var wg sync.WaitGroup

	enqueue := func(items []matrixWorkItem) {
		if len(items) == 0 {
			return
		}
		qMu.Lock()
		queue = append(queue, items...)
		qCond.Broadcast()
		qMu.Unlock()
	}
	readyLen := func() int {
		qMu.Lock()
		defer qMu.Unlock()
		return len(queue)
	}
	popNext := func() (matrixWorkItem, bool) {
		qMu.Lock()
		defer qMu.Unlock()
		for len(queue) == 0 && done < totalTargets {
			if ctx.Err() != nil {
				return matrixWorkItem{}, false
			}
			qCond.Wait()
		}
		if len(queue) == 0 {
			return matrixWorkItem{}, false
		}
		// Keep phase-1 warm builds ahead of phase-2 items to unlock GOCACHE early.
		pick := 0
		for i, item := range queue {
			if item.kind == workWarmBuild || item.kind == workIOSBuild {
				pick = i
				break
			}
		}
		item := queue[pick]
		queue = append(queue[:pick], queue[pick+1:]...)
		return item, true
	}
	finishTarget := func(ts *targetExecState, remaining int) {
		ts.mu.Lock()
		ts.rem -= remaining
		finished := ts.rem == 0
		ts.mu.Unlock()
		if !finished {
			return
		}
		qMu.Lock()
		done++
		qCond.Broadcast()
		qMu.Unlock()
	}

	stopQWake := context.AfterFunc(ctx, func() {
		qMu.Lock()
		qCond.Broadcast()
		qMu.Unlock()
	})
	defer stopQWake()

	for {
		item, ok := popNext()
		if !ok {
			break
		}
		ts := states[item.targetIdx]
		if ctx.Err() != nil || ts.isFailed() {
			dropped := 1
			if item.kind == workWarmBuild {
				dropped += len(phase2ItemsFor(item.targetIdx, &ts.plan))
			}
			finishTarget(ts, dropped)
			continue
		}
		grant, err := pool.acquire(ctx, readyLen)
		if err != nil {
			break
		}
		wg.Add(1)
		go func(it matrixWorkItem, p int, st *targetExecState) {
			defer wg.Done()
			defer pool.release(p)
			if st.isFailed() || ctx.Err() != nil {
				dropped := 1
				if it.kind == workWarmBuild {
					dropped += len(phase2ItemsFor(it.targetIdx, &st.plan))
				}
				finishTarget(st, dropped)
				return
			}
			out, rc := runItem(ctx, plan.repoDir, baseEnv, st.plan, it, p)
			st.appendLog(out)
			if rc != 0 {
				st.markFailed(rc, "")
				dropped := 1
				if it.kind == workWarmBuild {
					dropped += len(phase2ItemsFor(it.targetIdx, &st.plan))
				}
				finishTarget(st, dropped)
				return
			}
			if it.kind == workWarmBuild {
				enqueue(phase2ItemsFor(it.targetIdx, &st.plan))
			}
			finishTarget(st, 1)
		}(item, grant, ts)
	}
	wg.Wait()

	failed := false
	for _, ts := range states {
		ts.mu.Lock()
		bad := ts.failed
		rc := ts.rc
		logText := ts.log.String()
		ts.mu.Unlock()
		if bad {
			failed = true
			fmt.Fprintf(stderr, "=== check failed: %s (exit %d) ===\n", ts.plan.target, rc)
			_, _ = io.WriteString(stderr, logText)
		}
	}
	if failed {
		return 1
	}
	if ctx.Err() != nil {
		fmt.Fprintf(stderr, "check.sh: matrix canceled: %v\n", ctx.Err())
		return 1
	}
	return 0
}

func runGoMatrixItem(ctx context.Context, repoDir string, baseEnv []string, tp targetPlan, item matrixWorkItem, p int) ([]byte, int) {
	args := formatMatrixArgs(item, p)
	var tmpDir string
	if item.kind == workTestBatch || item.kind == workTagMainBuild {
		var err error
		tmpDir, err = os.MkdirTemp("", "ambi-matrix-*")
		if err != nil {
			return []byte(err.Error() + "\n"), 1
		}
		defer os.RemoveAll(tmpDir)
		for i, a := range args {
			switch a {
			case "<tmp>/":
				args[i] = tmpDir + string(filepath.Separator)
			case "<tmp>/main":
				args[i] = filepath.Join(tmpDir, "main")
			}
		}
	}
	env := stripEnvKeys(baseEnv, "GOOS", "GOARCH", "CGO_ENABLED", "GOMAXPROCS", "GOFLAGS")
	env = append(env,
		"GOOS="+tp.goos,
		"GOARCH="+tp.goarch,
		"CGO_ENABLED=0",
		"GOMAXPROCS="+strconv.Itoa(p),
	)

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = repoDir
	cmd.Env = env
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	setProcessGroup(cmd)
	var group processGroup
	cmd.Cancel = func() error {
		group.terminate(cmd.Process)
		return nil
	}
	cmd.WaitDelay = gotestWaitDelay
	err := cmd.Run()
	if cmd.Process != nil {
		group.stopRestWithDeadline(cmd.Process, gotestTermGrace, time.Now().Add(gotestStopBudget))
	}
	if err == nil {
		return buf.Bytes(), 0
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return buf.Bytes(), exitErr.ExitCode()
	}
	buf.WriteString(err.Error())
	buf.WriteByte('\n')
	return buf.Bytes(), 1
}
