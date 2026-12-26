package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// testEvent is one line of go tool test2json output.
type testEvent struct {
	Action  string  `json:"Action"`
	Test    string  `json:"Test"`
	Elapsed float64 `json:"Elapsed"`
	Output  string  `json:"Output"`
}

// shardSpec is one process of a sharded package run.
type shardSpec struct {
	label string // "shard 1", "parallel lane"
	file  string // log file stem: "shard-1", "lane"
	names []string
	// expected holds the names that must report pass, skip or fail.
	expected []string
}

// shardResult is what one shard process reported.
type shardResult struct {
	spec     shardSpec
	exitCode int
	// startErr is set when the process or its converter did not start.
	startErr error
	// convErr is set when test2json failed, so results may be missing.
	convErr error
	// killed is set when the process outlived its -test.timeout by the
	// kill grace and was stopped.
	killed      bool
	interrupted bool
	wall        time.Duration
	cpu         time.Duration
	maxRSS      uint64

	status   map[string]string // top-level name → pass, fail or skip
	elapsed  map[string]float64
	runs     map[string]shardCounts
	paused   map[string]bool
	output   map[string][]string // top-level name → its and its subtests' output
	pkgLines []string            // output outside any test
	tail     []string            // last lines of the raw output
}

// shardCounts keeps a later incomplete run from hiding behind an earlier pass.
type shardCounts struct {
	started, finished int
}

// shardVerdict is the evaluation of a shardResult.
type shardVerdict struct {
	failed     []string // tests that reported fail
	notRun     []string // expected tests without a result
	unexpected []string // results for names the shard was not given
	problem    string   // a failure not tied to a test (exit status, crash, converter)
}

func (v shardVerdict) ok() bool {
	return len(v.failed) == 0 && len(v.notRun) == 0 && len(v.unexpected) == 0 && v.problem == ""
}

// evaluateShard decides whether a shard passed. A shard passes only when the
// process exited 0, every expected name reported pass or skip, and nothing
// outside its names ran. That catches failures, panics and crashes (tests
// that never report), data races, timeouts, os.Exit(0) (through
// -test.paniconexit0) and a -test.run pattern that matched too little.
func evaluateShard(r *shardResult) shardVerdict {
	var v shardVerdict
	switch {
	case r.startErr != nil:
		v.problem = fmt.Sprintf("did not start: %v", r.startErr)
	case r.interrupted:
		v.problem = "interrupted"
	case r.killed:
		v.problem = "still running after -test.timeout and the kill grace; stopped"
	case r.convErr != nil:
		v.problem = fmt.Sprintf("test2json: %v", r.convErr)
	}
	given := make(map[string]bool, len(r.spec.names))
	for _, n := range r.spec.names {
		given[n] = true
	}
	for _, n := range slices.Sorted(maps.Keys(r.status)) {
		if !given[n] {
			v.unexpected = append(v.unexpected, n)
		}
		if r.status[n] == "fail" {
			v.failed = append(v.failed, n)
		}
	}
	for _, n := range r.spec.expected {
		if _, ok := r.status[n]; !ok {
			v.notRun = append(v.notRun, n)
		}
	}
	if v.problem == "" && r.exitCode != 0 && len(v.failed) == 0 {
		v.problem = fmt.Sprintf("exit status %d", r.exitCode)
	}
	return v
}

// shardRunConfig is shared by the shards of one package run.
type shardRunConfig struct {
	bin       string
	dir       string // package directory, the working directory of go test
	pkg       string
	env       []string
	timeout   time.Duration
	test2json []string // argv prefix of the converter
	logDir    string
	// extraArgs are more test binary flags, such as -test.count.
	extraArgs []string
	// cancelDeadline returns the shared cancellation stop deadline once ctx is cancelled.
	cancelDeadline func(context.Context) time.Time
}

// shardKillGrace matches go test: a test binary still running a minute
// after its -test.timeout is stopped.
const shardKillGrace = time.Minute

const shardTailLines = 80

// convDrainTimeout returns how long runShard waits for test2json to flush
// after its stdin closes. Normal teardown uses shardConvDrainTimeout so a
// cold-starting converter is not killed early; cancellation and budget
// exhaustion stay bounded by shardConvWaitDelay and budget.
func convDrainTimeout(ctxErr error, budget, now time.Time) time.Duration {
	if ctxErr == nil && budget.IsZero() {
		return shardConvDrainTimeout
	}
	if !budget.IsZero() {
		return min(shardConvWaitDelay, max(0, budget.Sub(now)-shardConvWaitDelay))
	}
	return shardConvWaitDelay
}

// runShard runs one shard: the test binary with -test.v=test2json, its
// combined output into a raw log and into go tool test2json, whose events
// are collected. The process stays in the runner's process group, so a stop
// of the whole step reaches it; ctx ends it on an interrupt.
func runShard(ctx context.Context, cfg shardRunConfig, spec shardSpec) *shardResult {
	r := &shardResult{
		spec:    spec,
		status:  map[string]string{},
		elapsed: map[string]float64{},
		runs:    map[string]shardCounts{},
		paused:  map[string]bool{},
		output:  map[string][]string{},
	}
	start := time.Now()
	defer func() { r.wall = time.Since(start) }()
	if ctx.Err() != nil {
		r.interrupted = true
		return r
	}
	if cfg.cancelDeadline != nil {
		stopBudget := context.AfterFunc(ctx, func() { cfg.cancelDeadline(ctx) })
		defer stopBudget()
	}

	raw, err := os.Create(filepath.Join(cfg.logDir, spec.file+".log"))
	if err != nil {
		r.startErr = err
		return r
	}
	defer raw.Close()
	events, err := os.Create(filepath.Join(cfg.logDir, spec.file+".jsonl"))
	if err != nil {
		r.startErr = err
		return r
	}
	defer events.Close()

	convCtx, convCancel := context.WithCancel(context.Background())
	defer convCancel()
	conv := exec.CommandContext(convCtx, cfg.test2json[0], append(slices.Clone(cfg.test2json[1:]), "-t", "-p", cfg.pkg)...)
	conv.Dir = cfg.dir
	conv.Env = cfg.env
	var convStderr syncBuffer
	conv.Stderr = &convStderr
	pipeR, pipeW := io.Pipe()
	conv.Stdout = pipeW
	setProcessGroup(conv)
	var convGroup processGroup
	conv.Cancel = func() error {
		convGroup.terminate(conv.Process)
		return nil
	}
	conv.WaitDelay = shardConvWaitDelay
	convIn, err := conv.StdinPipe()
	if err != nil {
		_ = pipeW.Close()
		_ = pipeR.Close()
		r.startErr = err
		return r
	}
	if err := conv.Start(); err != nil {
		_ = convIn.Close()
		_ = pipeW.Close()
		_ = pipeR.Close()
		r.startErr = fmt.Errorf("test2json: %w", err)
		return r
	}
	parsed := make(chan error, 1)
	go func() {
		defer pipeR.Close()
		parsed <- r.collectEvents(pipeR, events)
	}()

	var (
		runCtx context.Context
		cancel context.CancelFunc
	)
	if cfg.timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, cfg.timeout+shardKillGrace)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	args := append([]string{"-test.v=test2json", "-test.paniconexit0", "-test.timeout=" + cfg.timeout.String(), "-test.run=" + FormatTestRunRegex(spec.names)}, cfg.extraArgs...)
	cmd := exec.CommandContext(runCtx, cfg.bin, args...)
	cmd.Dir = cfg.dir
	cmd.Env = append(slices.Clone(cfg.env), "PWD="+cfg.dir)
	sink := &shardSink{raw: raw, conv: convIn}
	cmd.Stdout = sink
	cmd.Stderr = sink
	setProcessGroup(cmd)
	var cmdGroup processGroup
	cmd.Cancel = func() error {
		if ctx.Err() == nil {
			// The kill grace after -test.timeout ran out: ask for a goroutine
			// dump first, as go test does.
			return quitProcess(cmd.Process)
		}
		if cfg.cancelDeadline != nil {
			cfg.cancelDeadline(ctx)
		}
		cmdGroup.terminate(cmd.Process)
		return nil
	}
	cmd.WaitDelay = gotestWaitDelay

	cmdDone := make(chan struct{})
	guardDone := make(chan struct{})
	stopConvGuard := context.AfterFunc(runCtx, func() {
		defer close(guardDone)
		waitBeforeCancel := gotestWaitDelay
		if ctx.Err() != nil {
			var b time.Time
			if cfg.cancelDeadline != nil {
				b = cfg.cancelDeadline(ctx)
			} else {
				b = time.Now().Add(gotestStopBudget)
			}
			waitBeforeCancel = min(gotestWaitDelay, max(0, time.Until(b)-shardConvWaitDelay))
		}
		select {
		case <-cmdDone:
			return
		default:
		}
		if waitBeforeCancel > 0 {
			t1 := time.NewTimer(waitBeforeCancel)
			select {
			case <-cmdDone:
				t1.Stop()
				return
			case <-t1.C:
			}
		}
		convCancel()
		t2 := time.NewTimer(shardConvWaitDelay)
		select {
		case <-cmdDone:
			t2.Stop()
			return
		case <-t2.C:
		}
		killProcessGroup(conv.Process)
	})
	waitErr := cmd.Start()
	if waitErr == nil {
		waitErr = cmd.Wait()
	} else {
		r.startErr = waitErr
	}
	close(cmdDone)
	if !stopConvGuard() {
		<-guardDone
	}
	if ps := cmd.ProcessState; ps != nil {
		r.cpu = ps.UserTime() + ps.SystemTime()
		r.maxRSS = maxRSSBytes(ps)
	}
	var budget time.Time
	if cfg.cancelDeadline != nil {
		budget = cfg.cancelDeadline(ctx)
	} else if ctx.Err() != nil {
		budget = time.Now().Add(gotestStopBudget)
	}
	if cmd.Process != nil {
		cmdGroup.stopRestWithDeadline(cmd.Process, gotestTermGrace, stopKillDeadline(budget))
	}
	_ = convIn.Close()
	drainTimeout := convDrainTimeout(ctx.Err(), budget, time.Now())
	if drainTimeout == 0 {
		convCancel()
	} else {
		drainTimer := time.AfterFunc(drainTimeout, convCancel)
		defer drainTimer.Stop()
	}
	convErr := conv.Wait()
	_ = pipeW.Close()
	parseErr := <-parsed
	convGroup.stopRestWithDeadline(conv.Process, shardConvWaitDelay, stopKillDeadline(budget))

	switch {
	case ctx.Err() != nil:
		r.interrupted = true
	case runCtx.Err() != nil:
		r.killed = true
	}
	var exitErr *exec.ExitError
	switch {
	case waitErr == nil, errors.Is(waitErr, exec.ErrWaitDelay):
	case errors.As(waitErr, &exitErr):
		r.exitCode = exitErr.ExitCode()
	case r.startErr == nil:
		r.startErr = waitErr
	}
	if err := errors.Join(parseErr, sink.convError(), convErr); err != nil {
		if s := strings.TrimSpace(convStderr.String()); s != "" {
			err = fmt.Errorf("%w: %s", err, s)
		}
		r.convErr = err
	}
	r.tail = sink.tail()
	return r
}

// collectEvents reads test2json output, copies it to events and records the
// results of top-level tests.
func (r *shardResult) collectEvents(in io.Reader, events io.Writer) error {
	br := bufio.NewReaderSize(in, 64<<10)
	var writeErr error
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if writeErr == nil {
				_, writeErr = events.Write(line)
			}
			var ev testEvent
			if jerr := json.Unmarshal(line, &ev); jerr == nil {
				r.record(ev)
			}
		}
		if err == io.EOF {
			return writeErr
		}
		if err != nil {
			return err
		}
	}
}

func (r *shardResult) record(ev testEvent) {
	if ev.Test == "" {
		if ev.Action == "output" {
			r.pkgLines = append(r.pkgLines, ev.Output)
		}
		return
	}
	top, _, sub := strings.Cut(ev.Test, "/")
	switch ev.Action {
	case "output":
		r.output[top] = append(r.output[top], ev.Output)
	case "run":
		if !sub {
			counts := r.runs[top]
			counts.started++
			r.runs[top] = counts
		}
	case "pause":
		if !sub {
			r.paused[top] = true
		}
	case "pass", "fail", "skip":
		// With -test.count above 1 a test reports once per run; a failure
		// stays.
		if sub {
			return
		}
		counts := r.runs[top]
		counts.finished++
		r.runs[top] = counts
		if r.status[top] != "fail" {
			r.status[top] = ev.Action
			r.elapsed[top] = ev.Elapsed
		}
	}
}

// shardSink receives a test binary's combined output: it keeps a raw log,
// feeds test2json and remembers the last lines for a crash report. One
// goroutine writes to it (exec shares one pipe when Stdout == Stderr).
type shardSink struct {
	raw     io.Writer
	conv    io.Writer
	convErr error

	mu      sync.Mutex
	partial []byte
	last    []string
}

func (s *shardSink) Write(p []byte) (int, error) {
	_, _ = s.raw.Write(p)
	s.mu.Lock()
	skipConv := s.convErr != nil
	s.mu.Unlock()
	if !skipConv {
		if _, err := s.conv.Write(p); err != nil {
			s.mu.Lock()
			if s.convErr == nil {
				s.convErr = err
			}
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partial = append(s.partial, p...)
	for {
		i := bytes.IndexByte(s.partial, '\n')
		if i < 0 {
			break
		}
		s.last = append(s.last, string(s.partial[:i+1]))
		s.partial = s.partial[i+1:]
		if len(s.last) > 2*shardTailLines {
			s.last = slices.Clone(s.last[len(s.last)-shardTailLines:])
		}
	}
	return len(p), nil
}

func (s *shardSink) convError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.convErr
}

func (s *shardSink) tail() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.last
	if len(s.partial) > 0 {
		out = append(slices.Clone(out), string(s.partial)+"\n")
	}
	if len(out) > shardTailLines {
		out = out[len(out)-shardTailLines:]
	}
	return slices.Clone(out)
}
