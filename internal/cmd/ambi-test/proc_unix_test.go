//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// writeScript writes an executable sh script into dir.
func writeScript(t *testing.T, dir, rel, body string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// waitPID waits for a script to record a PID in path.
func waitPID(t *testing.T, path string) int {
	t.Helper()
	pid, err := waitPIDErr(path)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func groupGone(pgid int) bool {
	return errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH)
}

// killGroupOnCleanup keeps a failing test from leaking the script's group.
func killGroupOnCleanup(t *testing.T, pidFile string) {
	t.Cleanup(func() {
		if data, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 && !groupGone(pid) {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		}
	})
}

func newExecTestRunner(t *testing.T, env ...string) *Runner {
	t.Helper()
	home := t.TempDir()
	cfg, err := LoadConfig(DefaultManifest(), append([]string{
		"HOME=" + home,
		"PATH=" + os.Getenv("PATH"),
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(home, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(home, "state"),
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(home, "exclusive.lock"),
	}, env...))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, home, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// manualDeadlineContext transitions deterministically to
// context.DeadlineExceeded when expire is called, allowing timeout tests to
// wait for child readiness before firing the deadline.
type manualDeadlineContext struct {
	context.Context
	done chan struct{}
	once sync.Once
	err  atomic.Pointer[error]
}

func newManualDeadlineContext(parent context.Context) (*manualDeadlineContext, func()) {
	c := &manualDeadlineContext{
		Context: parent,
		done:    make(chan struct{}),
	}
	stop := context.AfterFunc(parent, func() {
		c.cancel(parent.Err())
	})
	return c, func() { _ = stop() }
}

func (c *manualDeadlineContext) Done() <-chan struct{} { return c.done }

func (c *manualDeadlineContext) Err() error {
	if p := c.err.Load(); p != nil {
		return *p
	}
	return c.Context.Err()
}

func (c *manualDeadlineContext) cancel(err error) {
	c.once.Do(func() {
		if err == nil {
			err = context.Canceled
		}
		c.err.Store(&err)
		close(c.done)
	})
}

func (c *manualDeadlineContext) expire() {
	c.cancel(context.DeadlineExceeded)
}

func waitPIDsOrDone(done <-chan struct{}, timeout time.Duration, paths ...string) ([]int, bool, error) {
	pids := make([]int, len(paths))
	deadline := time.Now().Add(timeout)
	for {
		allReady := true
		for i, path := range paths {
			if pids[i] > 0 {
				continue
			}
			data, err := os.ReadFile(path)
			if err == nil {
				if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
					pids[i] = pid
					continue
				}
			}
			allReady = false
		}
		if allReady {
			return pids, true, nil
		}
		if time.Now().After(deadline) {
			return pids, false, errors.New("timed out waiting for PID files: " + strings.Join(paths, ", "))
		}
		select {
		case <-done:
			return pids, false, errors.New("step exited before PID files were ready")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func waitGroupGone(pgid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if groupGone(pgid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitProcessGone(pid int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if time.Now().After(deadline) {
			if err == nil {
				return fmt.Errorf("process %d still alive after %s", pid, timeout)
			}
			return fmt.Errorf("process %d still not gone after %s: %w", pid, timeout, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A timed-out step's whole process group goes: the leader gets SIGTERM, a
// grandchild that ignores SIGTERM and holds the output pipe gets SIGKILL
// after the grace, and Wait does not block on the pipe it holds.
func TestExecCmdTimeoutStopsProcessGroup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	leaderPID := filepath.Join(dir, "leader.pid")
	pgidFile := filepath.Join(dir, "pgid.pid")
	grandPID := filepath.Join(dir, "grandchild.pid")
	killGroupOnCleanup(t, pgidFile)
	// Record pgid.pid immediately for cleanup, publish grandchild.pid atomically
	// after trap "" TERM is installed, print started, and only then publish
	// leader.pid so timeout fires after readiness.
	script := writeScript(t, dir, "step.sh", `echo $$ >"$3"
sh -c 'trap "" TERM; echo $$ >"$1.tmp" && mv "$1.tmp" "$1"; exec sleep 60' sh "$2" &
while [ ! -s "$2" ]; do sleep 0.01; done
echo started
echo $$ >"$1.tmp" && mv "$1.tmp" "$1"
sleep 60
`)
	r := newExecTestRunner(t)
	r.stopGrace = 300 * time.Millisecond

	ctx, stopCtx := newManualDeadlineContext(t.Context())
	defer stopCtx()
	var out syncBuffer
	var rc int
	done := make(chan struct{})
	go func() {
		defer close(done)
		rc = r.execCmdContext(ctx, nil, "", dir, nil, &out, []string{"/bin/sh", script, leaderPID, grandPID, pgidFile})
	}()

	pids, ready, waitErr := waitPIDsOrDone(done, 30*time.Second, leaderPID, grandPID)
	if !ready {
		ctx.expire()
		<-done
		t.Fatalf("step exited before PIDs ready (err=%v, rc=%d):\n%s", waitErr, rc, out.String())
	}
	triggeredAt := time.Now()
	ctx.expire()
	<-done
	elapsed := time.Since(triggeredAt)

	if rc != 1 {
		t.Fatalf("rc = %d, want 1\n%s", rc, out.String())
	}
	if !strings.Contains(out.String(), "started") || !strings.Contains(out.String(), "test.sh: stopped") {
		t.Fatalf("output lacks the step output or the stop note:\n%s", out.String())
	}
	if elapsed > 10*time.Second {
		t.Fatalf("stopping took %v; the grandchild's pipe must not block past the grace", elapsed)
	}
	pgid, grandchild := pids[0], pids[1]
	if !waitGroupGone(pgid, 5*time.Second) {
		t.Fatalf("process group %d still has members after the step", pgid)
	}
	if err := waitProcessGone(grandchild, 5*time.Second); err != nil {
		t.Fatalf("grandchild %d survived the step: kill(0) = %v", grandchild, err)
	}
}

// A leader that exits leaving a background process on its output still
// succeeds, but the leftover process is stopped and reported.
func TestExecCmdStopsLeftoverBackgroundProcess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	leaderPID := filepath.Join(dir, "leader.pid")
	grandPID := filepath.Join(dir, "grandchild.pid")
	killGroupOnCleanup(t, leaderPID)
	script := writeScript(t, dir, "step.sh", `echo $$ >"$1"
sh -c 'trap "" TERM; echo $$ >"$1"; exec sleep 60' sh "$2" &
while [ ! -s "$2" ]; do sleep 0.01; done
echo done
`)
	r := newExecTestRunner(t)
	r.stopGrace = 300 * time.Millisecond

	var out bytes.Buffer
	start := time.Now()
	rc := r.execCmdContext(context.Background(), nil, "", dir, nil, &out, []string{"/bin/sh", script, leaderPID, grandPID})
	if rc != 0 {
		t.Fatalf("rc = %d, want 0\n%s", rc, out.String())
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("took %v", elapsed)
	}
	if !strings.Contains(out.String(), "left processes behind") {
		t.Fatalf("missing leftover note:\n%s", out.String())
	}
	if pgid := waitPID(t, leaderPID); !groupGone(pgid) {
		t.Fatalf("process group %d still has members", pgid)
	}
	if grandchild := waitPID(t, grandPID); !errors.Is(syscall.Kill(grandchild, 0), syscall.ESRCH) {
		t.Fatalf("background process %d survived", grandchild)
	}
}

// A timed-out step fails with a note in the summary, its process group is
// gone, and the following steps still run (D2089).
func TestRunTierStepTimeoutContinuesWithOtherSteps(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepo(t)
	work := t.TempDir()
	leaderPID := filepath.Join(work, "leader.pid")
	pgidFile := filepath.Join(work, "pgid.pid")
	grandPID := filepath.Join(work, "grandchild.pid")
	killGroupOnCleanup(t, pgidFile)
	writeScript(t, repo, "scripts/check.sh", `echo $$ >"`+pgidFile+`"
sh -c 'trap "" TERM; echo $$ >"`+grandPID+`.tmp" && mv "`+grandPID+`.tmp" "`+grandPID+`"; exec sleep 60' &
while [ ! -s "`+grandPID+`" ]; do sleep 0.01; done
echo $$ >"`+leaderPID+`.tmp" && mv "`+leaderPID+`.tmp" "`+leaderPID+`"
sleep 60
`)
	writeScript(t, repo, "scripts/verify-notify.sh", "echo notify ran\n")
	const stepTimeout = 30 * time.Second
	r := newExecTestRunner(t,
		"AMBI_TEST_STEPS=check notify",
		"AMBI_TEST_STEP_TIMEOUT="+stepTimeout.String(),
	)
	r.RepoDir = repo
	r.stopGrace = 300 * time.Millisecond
	checkCtxCh := make(chan *manualDeadlineContext, 1)
	r.stepTimeoutFn = func(root context.Context, stepName string, timeout time.Duration) (context.Context, context.CancelFunc) {
		if stepName != "check" {
			return withStepTimeout(root, timeout)
		}
		mc, stop := newManualDeadlineContext(root)
		checkCtxCh <- mc
		return mc, stop
	}
	var out syncBuffer
	r.Stdout, r.Stderr = &out, &out

	var rc int
	done := make(chan struct{})
	go func() {
		defer close(done)
		rc = r.RunTier("")
	}()

	var checkCtx *manualDeadlineContext
	select {
	case checkCtx = <-checkCtxCh:
	case <-done:
		t.Fatalf("RunTier exited before starting check step (rc=%d):\n%s", rc, out.String())
	}
	pids, ready, waitErr := waitPIDsOrDone(done, 30*time.Second, leaderPID, grandPID)
	if !ready {
		checkCtx.expire()
		<-done
		t.Fatalf("check exited before PIDs ready (err=%v, rc=%d):\n%s", waitErr, rc, out.String())
	}
	triggeredAt := time.Now()
	checkCtx.expire()
	<-done

	if rc != 1 {
		t.Fatalf("RunTier rc = %d, want 1\n%s", rc, out.String())
	}
	if elapsed := time.Since(triggeredAt); elapsed > 20*time.Second {
		t.Fatalf("RunTier took %v after check timeout", elapsed)
	}
	text := out.String()
	for _, want := range []string{
		"test.sh: check timed out after " + stepTimeout.String(),
		"notify ran",
		"(timed out after " + stepTimeout.String() + ")",
		"test: FAIL",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
	var checkLine, notifyLine string
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "check" {
			checkLine = line
		}
		if len(fields) >= 2 && fields[0] == "notify" {
			notifyLine = line
		}
	}
	if !strings.Contains(checkLine, "fail") || !strings.Contains(notifyLine, "pass") {
		t.Fatalf("summary lines check=%q notify=%q", checkLine, notifyLine)
	}
	if !waitGroupGone(pids[0], 5*time.Second) {
		t.Fatalf("timed-out step left process group %d", pids[0])
	}
	if err := waitProcessGone(pids[1], 5*time.Second); err != nil {
		t.Fatalf("timed-out step left grandchild %d: %v", pids[1], err)
	}
	if _, err := ParseStepTimeout("soon"); err == nil {
		t.Fatal("ParseStepTimeout accepted an invalid duration")
	}
	if d, err := ParseStepTimeout("0"); err != nil || d != 0 {
		t.Fatalf("ParseStepTimeout(0) = %v, %v; want no limit", d, err)
	}
}

// TestHelperRunCLI runs the CLI in a child process for the signal tests:
// AMBI_TEST_HELPER_ARGS holds its arguments.
func TestHelperRunCLI(t *testing.T) {
	if os.Getenv("AMBI_TEST_HELPER_REPO") == "" {
		t.Skip("helper process only")
	}
	args := strings.Fields(os.Getenv("AMBI_TEST_HELPER_ARGS"))
	os.Exit(runCLI(args, os.Environ(), os.Getenv("AMBI_TEST_HELPER_REPO"), os.Stdout, os.Stderr))
}

// runnerProcess is the CLI running in a child process.
type runnerProcess struct {
	cmd    *exec.Cmd
	out    bytes.Buffer
	waited chan error
}

var hupStartMu sync.Mutex

// startRunner starts the CLI on repo, through wrapper (such as nohup) when
// given.
func startRunner(t *testing.T, repo string, wrapper []string, env ...string) *runnerProcess {
	t.Helper()
	argv := append(slices.Clone(wrapper), os.Args[0], "-test.run=^TestHelperRunCLI$")
	p := &runnerProcess{cmd: exec.Command(argv[0], argv[1:]...), waited: make(chan error, 1)}
	p.cmd.Env = append(append(environWithoutAmbi(), "AMBI_TEST_HELPER_REPO="+repo), env...)
	p.cmd.Stdout, p.cmd.Stderr = &p.out, &p.out
	p.cmd.WaitDelay = 5 * time.Second
	start := func() error {
		if len(wrapper) == 0 && hupIgnored {
			// Under non-interactive runners that start with SIGHUP ignored,
			// temporarily catch SIGHUP across Start so Go's clearSignalHandlers/execve
			// resets the child's SIGHUP disposition to SIG_DFL, then restore the
			// parent's original disposition with Stop. Check package-init hupIgnored
			// rather than signal.Ignored(syscall.SIGHUP): Go's runtime clears
			// sig.ignored on Notify and does not set it back on Stop even though
			// Stop restores the OS SIG_IGN handler.
			hupStartMu.Lock()
			defer hupStartMu.Unlock()
			ch := make(chan os.Signal, 1)
			signal.Notify(ch, syscall.SIGHUP)
			defer signal.Stop(ch)
		}
		return p.cmd.Start()
	}
	if err := start(); err != nil {
		t.Fatal(err)
	}
	go func() { p.waited <- p.cmd.Wait() }()
	t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		p.waited <- <-p.waited
	})
	return p
}

// environWithoutAmbi is the test's environment without the runner's own
// settings: a stage run (for example with AMBI_TEST_REV) must not steer the
// runner a test starts.
func environWithoutAmbi() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AMBI_") && !strings.HasPrefix(kv, "_AMBI_") {
			env = append(env, kv)
		}
	}
	return env
}

// waitPID waits for the step to record its PID in path and fails at once if
// the runner exits first.
func (p *runnerProcess) waitPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 {
				return pid
			}
		}
		select {
		case err := <-p.waited:
			p.waited <- err
			t.Fatalf("runner exited (%v) before the step started\n%s", err, p.out.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatalf("no PID in %s\n%s", path, p.out.String())
	return 0
}

// signalAndWait sends sig and returns the exit status.
func (p *runnerProcess) signalAndWait(t *testing.T, sig os.Signal) int {
	t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	var err error
	select {
	case err = <-p.waited:
		p.waited <- err
	case <-time.After(30 * time.Second):
		t.Fatalf("runner did not exit after %v\n%s", sig, p.out.String())
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("runner exit = %v after %v\n%s", err, sig, p.out.String())
	}
	return exitErr.ExitCode()
}

// SIGINT, SIGTERM or SIGHUP during a container step stops the step's process
// group, removes the containers labelled with the run's session, and exits
// with 128 plus the signal number.
func TestRunnerInterruptStopsStepAndRemovesContainers(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		code int
	}{
		{syscall.SIGINT, 130},
		{syscall.SIGTERM, 143},
		{syscall.SIGHUP, 129},
	} {
		t.Run(tc.sig.String(), func(t *testing.T) {
			repo := initTestGitRepo(t)
			work := t.TempDir()
			leaderPID := filepath.Join(work, "leader.pid")
			grandPID := filepath.Join(work, "grandchild.pid")
			killGroupOnCleanup(t, leaderPID)
			dockerLog := filepath.Join(work, "docker.log")
			bin := filepath.Join(work, "bin")
			// The fake docker answers the host probe, lists the containers the
			// fake container script "started" for its session, and records
			// removals.
			writeScript(t, bin, "docker", `log=`+dockerLog+`
echo "$*" >>"$log"
case "$1" in
info) echo 8589934592; exit 0 ;;
ps) for f in `+work+`/containers-*; do [ -e "$f" ] || continue; case "$*" in *"label=ambi.test.session=${f##*/containers-}"*) cat "$f" ;; esac; done ;;
rm) shift; [ "$1" = -f ] && rm -f `+work+`/containers-* ;;
esac
exit 0
`)
			containerScript := writeScript(t, work, "linux/container-test.sh", `echo $$ >`+leaderPID+`
sh -c 'echo $$ >`+grandPID+`; exec sleep 60' &
printf 'c1\nc2\n' >`+work+`/containers-"$AMBI_TEST_SESSION"
echo container step started
sleep 60
`)
			p := startRunner(t, repo, nil,
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"HOME="+work,
				"AMBI_TEST_LOCAL_CONFIG="+filepath.Join(work, "none"),
				"AMBI_TEST_STATE_DIR="+filepath.Join(work, "state"),
				"AMBI_TEST_LOCK_FILE="+filepath.Join(work, "gui.lock"),
				"AMBI_TEST_STEPS=gui",
				"AMBI_TEST_GUI_DARWIN=",
				"AMBI_TEST_GUI_WINDOWS=",
				"AMBI_TEST_GUI_LINUX="+containerScript+" all",
			)
			pgid := p.waitPID(t, leaderPID)
			grandchild := p.waitPID(t, grandPID)
			if code := p.signalAndWait(t, tc.sig); code != tc.code {
				t.Fatalf("runner exit = %d after %v, want %d\n%s", code, tc.sig, tc.code, p.out.String())
			}
			if !groupGone(pgid) || !errors.Is(syscall.Kill(grandchild, 0), syscall.ESRCH) {
				t.Fatalf("container step's processes survived %v (group %d, grandchild %d)", tc.sig, pgid, grandchild)
			}
			logData, _ := os.ReadFile(dockerLog)
			if !strings.Contains(string(logData), "ps -aq --filter label=ambi.test.session=ambi-test-") || !strings.Contains(string(logData), "rm -f c1 c2") {
				t.Fatalf("session containers not removed; docker calls:\n%s\nrunner output:\n%s", logData, p.out.String())
			}
			if leftovers, _ := filepath.Glob(filepath.Join(work, "containers-*")); len(leftovers) != 0 {
				t.Fatalf("containers left: %v", leftovers)
			}
		})
	}
}

// writeHangingNotify commits a scripts/verify-notify.sh that records its PID
// and hangs, for runs in a temporary worktree of repo.
func writeHangingNotify(t *testing.T, repo, pidFile string) {
	t.Helper()
	writeScript(t, repo, "scripts/verify-notify.sh", "echo $$ >"+pidFile+"\nsleep 60\n")
	for _, args := range [][]string{{"add", "scripts"}, {"commit", "-q", "-m", "notify"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// An interrupted full daily run records nothing: no last-result, bench-base
// or last-pass, so stage is not blocked and the daily run can be repeated.
func TestRunnerInterruptedDailyLeavesNoState(t *testing.T) {
	repo := initTestGitRepo(t)
	work := t.TempDir()
	leaderPID := filepath.Join(work, "leader.pid")
	killGroupOnCleanup(t, leaderPID)
	writeHangingNotify(t, repo, leaderPID)
	stateDir := filepath.Join(work, "state")
	p := startRunner(t, repo, nil,
		"HOME="+work,
		"AMBI_TEST_LOCAL_CONFIG="+filepath.Join(work, "none"),
		"AMBI_TEST_STATE_DIR="+stateDir,
		"AMBI_TEST_LOCK_FILE="+filepath.Join(stateDir, "exclusive.lock"),
		"AMBI_TEST_HELPER_ARGS=daily",
		"AMBI_TEST_STEPS_DAILY=daily-status notify",
		"AMBI_TEST_DAILY_REV=HEAD",
		"AMBI_TEST_DAILY_FETCH=0",
	)
	pgid := p.waitPID(t, leaderPID)
	if code := p.signalAndWait(t, syscall.SIGINT); code != 130 {
		t.Fatalf("runner exit = %d, want 130\n%s", code, p.out.String())
	}
	if !groupGone(pgid) {
		t.Fatalf("notify step's process group %d survived", pgid)
	}
	for _, name := range []string{"last-result", "bench-base", "last-pass"} {
		if _, err := os.Stat(filepath.Join(stateDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("interrupted daily wrote %s (stat err %v)\n%s", name, err, p.out.String())
		}
	}
	list, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(list), "worktree "); n != 1 {
		t.Fatalf("temporary worktree left after the interrupt:\n%s", list)
	}
}

// Under nohup, SIGHUP leaves the run alone.
func TestRunnerKeepsRunningOnIgnoredSIGHUP(t *testing.T) {
	nohup, err := exec.LookPath("nohup")
	if err != nil {
		t.Skip("nohup not available")
	}
	repo := initTestGitRepo(t)
	work := t.TempDir()
	leaderPID := filepath.Join(work, "leader.pid")
	killGroupOnCleanup(t, leaderPID)
	writeHangingNotify(t, repo, leaderPID)
	p := startRunner(t, repo, []string{nohup},
		"HOME="+work,
		"AMBI_TEST_LOCAL_CONFIG="+filepath.Join(work, "none"),
		"AMBI_TEST_STATE_DIR="+filepath.Join(work, "state"),
		"AMBI_TEST_LOCK_FILE="+filepath.Join(work, "exclusive.lock"),
		"AMBI_TEST_STEPS=notify",
	)
	pgid := p.waitPID(t, leaderPID)
	if err := p.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-p.waited:
		p.waited <- err
		t.Fatalf("runner exited on an ignored SIGHUP: %v\n%s", err, p.out.String())
	case <-time.After(500 * time.Millisecond):
	}
	if groupGone(pgid) {
		t.Fatal("the step stopped on an ignored SIGHUP")
	}
	if code := p.signalAndWait(t, syscall.SIGINT); code != 130 {
		t.Fatalf("runner exit = %d after SIGINT, want 130\n%s", code, p.out.String())
	}
}

func waitPIDErr(path string) (int, error) {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 {
				return pid, nil
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return 0, errors.New("no PID in " + path)
}

func mustReadDeadPID(t *testing.T, path string) {
	t.Helper()
	pidBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil || pid <= 0 {
		t.Fatalf("parse pid from %s (%q): %v", path, string(pidBytes), err)
	}
	if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatalf("process from %s (pid %d) survived", path, pid)
	}
}

func waitFileSnippet(path string) string {
	return `i=0
while [ ! -s "` + path + `" ] && [ "$i" -lt 200 ]; do
  sleep 0.01
  i=$((i+1))
done
`
}

func TestStopRestWithDeadlineExpiredStillSendsSIGKILL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	killGroupOnCleanup(t, pidFile)
	script := writeScript(t, dir, "ign-term.sh", `trap '' TERM
echo $$ >`+pidFile+`
exec sleep 60
`)
	cmd := exec.Command(script)
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := waitPID(t, pidFile)
	var g processGroup
	past := time.Now().Add(-time.Second)
	start := time.Now()
	if !g.stopRestWithDeadline(cmd.Process, gotestTermGrace, past) {
		t.Fatal("stopRestWithDeadline returned false for live group")
	}
	_ = cmd.Wait()
	if time.Since(start) > 2*time.Second {
		t.Fatalf("stopRestWithDeadline waited too long on expired deadline: %s", time.Since(start))
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !groupGone(pgid) {
		time.Sleep(15 * time.Millisecond)
	}
	if !groupGone(pgid) {
		t.Fatalf("process group %d survived expired-deadline SIGKILL", pgid)
	}
}

func TestGoTestSubprocessTreeHarvestedOnHangingGrandchild(t *testing.T) {
	// 1. goTest with raw bytes.Buffer + hanging grandchild inheriting stdout/stderr.
	t.Run("goTest_hanging_grandchild", func(t *testing.T) {
		dir := t.TempDir()
		binDir := filepath.Join(dir, "bin")
		grandPID := filepath.Join(dir, "grand.pid")
		killGroupOnCleanup(t, grandPID)
		writeScript(t, binDir, "go", `sh -c 'trap "" TERM; echo $$ >`+grandPID+`; exec sleep 60' &
`+waitFileSnippet(grandPID)+`echo "started"
exit 0
`)
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		var rawBuf bytes.Buffer
		g := &goTester{repoDir: dir}
		start := time.Now()
		rc := g.goTest(context.Background(), os.Environ(), []string{"./pkg"}, &rawBuf)
		elapsed := time.Since(start)
		if rc != 1 || !strings.Contains(rawBuf.String(), "started") {
			t.Fatalf("goTest = (rc=%d out=%q), want rc=1 with started output", rc, rawBuf.String())
		}
		if elapsed > 7500*time.Millisecond {
			t.Fatalf("goTest took %s to harvest hanging grandchild, want <= 7.5s", elapsed)
		}
		mustReadDeadPID(t, grandPID)
	})

	// 2. capture with hanging grandchild + ctx cancel.
	t.Run("capture_hanging_grandchild_cancel", func(t *testing.T) {
		dir := t.TempDir()
		grandPID := filepath.Join(dir, "grand.pid")
		killGroupOnCleanup(t, grandPID)
		script := writeScript(t, dir, "hang.sh", `sh -c 'trap "" TERM; echo $$ >`+grandPID+`; exec sleep 60' &
`+waitFileSnippet(grandPID)+`sleep 60
`)
		g := &goTester{repoDir: dir}
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			defer cancel()
			_, err := waitPIDErr(grandPID)
			errCh <- err
		}()
		start := time.Now()
		_, err := g.capture(ctx, &goTestPass{env: os.Environ()}, dir, script)
		elapsed := time.Since(start)
		if wErr := <-errCh; wErr != nil {
			t.Fatal(wErr)
		}
		if err == nil || elapsed > 7500*time.Millisecond {
			t.Fatalf("capture = (err=%v elapsed=%s), want cancel error within 7.5s", err, elapsed)
		}
		mustReadDeadPID(t, grandPID)
	})

	// 3. runPlainExclusive with hanging grandchild inheriting stdout/stderr.
	t.Run("runPlainExclusive_hanging_grandchild", func(t *testing.T) {
		dir := t.TempDir()
		binDir := filepath.Join(dir, "bin")
		grandPID := filepath.Join(dir, "grand.pid")
		killGroupOnCleanup(t, grandPID)
		writeScript(t, binDir, "go", `echo '{"Action":"run","Package":"example/p","Test":"TestExcl"}'
echo '{"Action":"pass","Package":"example/p","Test":"TestExcl"}'
sh -c 'trap "" TERM; echo $$ >`+grandPID+`; exec sleep 60' &
`+waitFileSnippet(grandPID)+`exit 0
`)
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		var out syncBuffer
		g := &goTester{repoDir: dir}
		pr := &passRun{
			p: &goTestPass{exclEnv: os.Environ(), out: &out},
			plain: plainExclusive{
				re:       "^TestExcl$",
				pkgs:     []listedPackage{{ImportPath: "example/p", Dir: dir}},
				expected: map[string][]string{"example/p": {"TestExcl"}},
			},
		}
		start := time.Now()
		rc := g.runPlainExclusive(context.Background(), pr)
		elapsed := time.Since(start)
		if rc != 1 {
			t.Fatalf("runPlainExclusive rc = %d, want 1 (out=%q)", rc, out.String())
		}
		if elapsed > 7500*time.Millisecond {
			t.Fatalf("runPlainExclusive took %s to harvest hanging grandchild, want <= 7.5s", elapsed)
		}
		mustReadDeadPID(t, grandPID)
	})

	// 4. runShard with hanging grandchild AND hanging test2json converter ignoring SIGTERM.
	t.Run("runShard_hanging_grandchild_and_conv", func(t *testing.T) {
		dir := t.TempDir()
		logDir := t.TempDir()
		grandPID := filepath.Join(dir, "grand.pid")
		convPID := filepath.Join(dir, "conv.pid")
		killGroupOnCleanup(t, grandPID)
		killGroupOnCleanup(t, convPID)
		fakeBin := writeScript(t, dir, "fake.test", `echo "=== RUN   TestA"
sh -c 'trap "" TERM; echo $$ >`+grandPID+`; exec sleep 60' &
`+waitFileSnippet(grandPID)+`echo "--- PASS: TestA (0.00s)"
sleep 60
`)
		fakeConv := writeScript(t, dir, "fake-conv", `trap '' TERM
echo $$ >`+convPID+`
echo '{"Action":"pass","Test":"TestA","Elapsed":0.01}'
exec sleep 60
`)
		g := &goTester{repoDir: dir}
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			defer cancel()
			if _, err := waitPIDErr(grandPID); err != nil {
				errCh <- err
				return
			}
			if _, err := waitPIDErr(convPID); err != nil {
				errCh <- err
				return
			}
			time.Sleep(50 * time.Millisecond)
			errCh <- nil
		}()
		cfg := shardRunConfig{
			bin:            fakeBin,
			dir:            dir,
			pkg:            "example/p",
			env:            os.Environ(),
			timeout:        30 * time.Second,
			test2json:      []string{fakeConv},
			logDir:         logDir,
			cancelDeadline: g.cancelBudgetDeadline,
		}
		start := time.Now()
		res := runShard(ctx, cfg, shardSpec{label: "shard 1", file: "shard-1", names: []string{"TestA"}, expected: []string{"TestA"}})
		elapsed := time.Since(start)
		if wErr := <-errCh; wErr != nil {
			t.Fatal(wErr)
		}
		if !res.interrupted || elapsed > 7500*time.Millisecond {
			t.Fatalf("runShard = (interrupted=%v convErr=%v elapsed=%s), want interrupted within 7.5s", res.interrupted, res.convErr, elapsed)
		}
		mustReadDeadPID(t, grandPID)
		mustReadDeadPID(t, convPID)
	})

	// 5. runShard converter backpressure deadlock: test writes >= 512 KiB while
	// converter and its stdin-inheriting grandchild ignore SIGTERM and never read stdin.
	t.Run("runShard_conv_backpressure_deadlock", func(t *testing.T) {
		dir := t.TempDir()
		logDir := t.TempDir()
		testPID := filepath.Join(dir, "test.pid")
		testGrandPID := filepath.Join(dir, "test-grand.pid")
		convPID := filepath.Join(dir, "conv.pid")
		convGrandPID := filepath.Join(dir, "conv-grand.pid")
		killGroupOnCleanup(t, testPID)
		killGroupOnCleanup(t, testGrandPID)
		killGroupOnCleanup(t, convPID)
		killGroupOnCleanup(t, convGrandPID)
		fakeBin := writeScript(t, dir, "fake-bp.test", `echo $$ >`+testPID+`
sh -c 'trap "" TERM; echo $$ >`+testGrandPID+`; exec sleep 60' &
`+waitFileSnippet(testGrandPID)+`echo "=== RUN   TestBP"
dd if=/dev/zero bs=4096 count=256 2>/dev/null | tr '\0' 'A'
sleep 60
`)
		fakeConv := writeScript(t, dir, "fake-bp-conv", `trap '' TERM
echo $$ >`+convPID+`
sh -c 'trap "" TERM; echo $$ >`+convGrandPID+`; exec sleep 60' &
`+waitFileSnippet(convGrandPID)+`exec sleep 60
`)
		g := &goTester{repoDir: dir}
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			defer cancel()
			for _, pf := range []string{testPID, testGrandPID, convPID, convGrandPID} {
				if _, err := waitPIDErr(pf); err != nil {
					errCh <- err
					return
				}
			}
			// Wait briefly for the pipe buffer to saturate and block cmd.Stdout.
			time.Sleep(150 * time.Millisecond)
			errCh <- nil
		}()
		cfg := shardRunConfig{
			bin:            fakeBin,
			dir:            dir,
			pkg:            "example/p",
			env:            os.Environ(),
			timeout:        30 * time.Second,
			test2json:      []string{fakeConv},
			logDir:         logDir,
			cancelDeadline: g.cancelBudgetDeadline,
		}
		start := time.Now()
		res := runShard(ctx, cfg, shardSpec{label: "shard 1", file: "shard-bp", names: []string{"TestBP"}, expected: []string{"TestBP"}})
		elapsed := time.Since(start)
		if wErr := <-errCh; wErr != nil {
			t.Fatal(wErr)
		}
		if !res.interrupted || elapsed > 6*time.Second {
			t.Fatalf("backpressure runShard = (interrupted=%v convErr=%v elapsed=%s), want interrupted within 6s", res.interrupted, res.convErr, elapsed)
		}
		for _, pf := range []string{testPID, testGrandPID, convPID, convGrandPID} {
			mustReadDeadPID(t, pf)
		}
	})

	// 6. Pre-cancelled entry checks and explicit cmd.Cancel hits for goTest/runPlainExclusive.
	t.Run("precancel_and_cmd_cancel", func(t *testing.T) {
		dir := t.TempDir()
		logDir := t.TempDir()
		cCtx, cCancel := context.WithCancel(context.Background())
		cCancel()
		var out syncBuffer
		gPre := &goTester{repoDir: dir}
		prPre := &passRun{p: &goTestPass{exclEnv: os.Environ(), out: &out}, plain: plainExclusive{re: "^T$"}}
		if rc := gPre.runPlainExclusive(cCtx, prPre); rc != 1 {
			t.Fatalf("pre-cancelled runPlainExclusive rc = %d, want 1", rc)
		}
		if rc := gPre.goTest(cCtx, os.Environ(), []string{"./p"}, &out); rc != 1 {
			t.Fatalf("pre-cancelled goTest rc = %d, want 1", rc)
		}
		if _, err := gPre.runCaptured(cCtx, dir, os.Environ(), true, "echo", "hi"); !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-cancelled runCaptured err = %v, want context.Canceled", err)
		}
		if res := runShard(cCtx, shardRunConfig{logDir: logDir}, shardSpec{file: "pre"}); !res.interrupted {
			t.Fatal("pre-cancelled runShard must set interrupted=true")
		}

		// Cancel running goTest and runPlainExclusive to hit cmd.Cancel paths.
		binDir := filepath.Join(dir, "bin")
		pidGT := filepath.Join(dir, "gt.pid")
		pidPE := filepath.Join(dir, "pe.pid")
		killGroupOnCleanup(t, pidGT)
		killGroupOnCleanup(t, pidPE)
		writeScript(t, binDir, "go", `echo $$ >"$TEST_PID_FILE"
sleep 60
`)
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		ctxGT, cancelGT := context.WithCancel(context.Background())
		errGT := make(chan error, 1)
		go func() {
			defer cancelGT()
			_, err := waitPIDErr(pidGT)
			errGT <- err
		}()
		gGT := &goTester{repoDir: dir}
		startGT := time.Now()
		rcGT := gGT.goTest(ctxGT, append(os.Environ(), "TEST_PID_FILE="+pidGT), []string{"./p"}, &out)
		if wErr := <-errGT; wErr != nil {
			t.Fatal(wErr)
		}
		if rcGT == 0 || time.Since(startGT) > 6*time.Second {
			t.Fatalf("cancelled goTest = (rc=%d elapsed=%s), want non-zero within 6s", rcGT, time.Since(startGT))
		}
		mustReadDeadPID(t, pidGT)

		ctxPE, cancelPE := context.WithCancel(context.Background())
		errPE := make(chan error, 1)
		go func() {
			defer cancelPE()
			_, err := waitPIDErr(pidPE)
			errPE <- err
		}()
		gPE := &goTester{repoDir: dir}
		prPE := &passRun{
			p:     &goTestPass{exclEnv: append(os.Environ(), "TEST_PID_FILE="+pidPE), out: &out},
			plain: plainExclusive{re: "^T$", pkgs: []listedPackage{{ImportPath: "example/p", Dir: dir}}},
		}
		startPE := time.Now()
		rcPE := gPE.runPlainExclusive(ctxPE, prPE)
		if wErr := <-errPE; wErr != nil {
			t.Fatal(wErr)
		}
		if rcPE == 0 || time.Since(startPE) > 6*time.Second {
			t.Fatalf("cancelled runPlainExclusive = (rc=%d elapsed=%s), want non-zero within 6s", rcPE, time.Since(startPE))
		}
		mustReadDeadPID(t, pidPE)
	})
}

func TestLockStatusWaitSignalExitCode(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepo(t)
	work := t.TempDir()
	lockPath := filepath.Join(work, "exclusive.lock")
	exLock, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer exLock.Release()

	for _, tc := range []struct {
		name string
		sig  syscall.Signal
		want int
	}{
		{"sigint", syscall.SIGINT, 130},
		{"sigterm", syscall.SIGTERM, 143},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperRunCLI$")
			cmd.Env = append(environWithoutAmbi(),
				"AMBI_TEST_HELPER_REPO="+repo,
				"HOME="+work,
				"AMBI_TEST_LOCAL_CONFIG="+filepath.Join(work, "none"),
				"AMBI_TEST_LOCK_FILE="+lockPath,
				"AMBI_TEST_LOCK_WAIT=30s",
				"AMBI_TEST_HELPER_ARGS=lock-status -wait",
			)
			stderrPipe, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			})
			lineCh := make(chan string, 1)
			go func() {
				var buf [1024]byte
				sent := false
				for {
					n, readErr := stderrPipe.Read(buf[:])
					if n > 0 && !sent {
						sent = true
						lineCh <- string(buf[:n])
					}
					if readErr != nil {
						if !sent {
							lineCh <- ""
						}
						return
					}
				}
			}()
			select {
			case got := <-lineCh:
				if !strings.Contains(got, "lock: waiting for active lock") {
					t.Fatalf("unexpected stderr before signal: %q", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("lock-status -wait did not emit waiting log")
			}
			start := time.Now()
			if err := cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != tc.want {
				t.Fatalf("exit err = %v, want exit code %d (stdout=%q)", err, tc.want, stdout.String())
			}
			if time.Since(start) > 2*time.Second {
				t.Fatalf("signal exit took %s, expected prompt cancellation", time.Since(start))
			}
		})
	}
}

func TestStartCaffeinateCmdStopAndReap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "keepawake.pid")
	killGroupOnCleanup(t, pidFile)
	wrapper := writeScript(t, dir, "record-caffeinate.sh", "echo $$ >"+pidFile+"\nexec sleep 60\n")
	stop := startCaffeinateCmd(t.Context(), wrapper)
	defer stop()
	pid := waitPID(t, pidFile)
	stop()
	// Second call must be a safe idempotent no-op.
	stop()
	if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatalf("process %d survived stop()", pid)
	}
	// Missing binary returns a safe no-op stop function.
	startCaffeinateCmd(t.Context(), filepath.Join(dir, "nonexistent-caffeinate"))()
}
