package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const lockHelperEnv = "AMBI_TEST_LOCK_HELPER"

func TestHelperExclusiveLockProcess(t *testing.T) {
	if os.Getenv(lockHelperEnv) != "1" {
		return
	}
	mode := os.Getenv("AMBI_TEST_LOCK_HELPER_MODE")
	if mode == "sleep" {
		fmt.Println("STARTED")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	exclusive := mode != "shared"

	lockPath := os.Getenv("AMBI_TEST_LOCK_HELPER_PATH")
	holdRaw := os.Getenv("AMBI_TEST_LOCK_HELPER_HOLD")
	holdDur := 30 * time.Second
	if holdRaw != "" && holdRaw != "stdin" {
		if d, err := time.ParseDuration(holdRaw); err == nil {
			holdDur = d
		}
	}
	meta := LockMeta{
		PID:       os.Getpid(),
		Hostname:  "helper-host",
		Step:      os.Getenv("AMBI_TEST_LOCK_HELPER_STEP"),
		Tier:      "stage",
		Worktree:  "/tmp/wt-helper",
		Branch:    "feat/helper",
		Rev:       "abcdef123456",
		StartedAt: time.Now().Add(-10 * time.Second).UTC().Format(time.RFC3339),
	}
	lock, err := AcquireLock(lockPath, exclusive, meta, 0, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println("LOCKED")
	if holdRaw == "stdin" {
		eof := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			close(eof)
		}()
		timer := time.NewTimer(30 * time.Second)
		select {
		case <-eof:
			timer.Stop()
		case <-timer.C:
		}
	} else {
		time.Sleep(holdDur)
	}
	lock.Release()
	os.Exit(0)
}

// triggerWriter records all written bytes under a mutex and invokes onMatch
// once after releasing the mutex when needle first appears in the buffer.
type triggerWriter struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	needle    []byte
	triggered bool
	onMatch   func()
}

func newTriggerWriter(needle string, onMatch func()) *triggerWriter {
	return &triggerWriter{
		needle:  []byte(needle),
		onMatch: onMatch,
	}
}

func (w *triggerWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	fire := false
	if !w.triggered && len(w.needle) > 0 && bytes.Contains(w.buf.Bytes(), w.needle) {
		w.triggered = true
		fire = true
	}
	onMatch := w.onMatch
	w.mu.Unlock()
	if fire && onMatch != nil {
		onMatch()
	}
	return n, err
}

func (w *triggerWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (w *triggerWriter) Triggered() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.triggered
}

// controlledLockHelper owns a lock-holder subprocess released deterministically
// by closing its stdin pipe so it calls lock.Release() cleanly.
type controlledLockHelper struct {
	cmd         *exec.Cmd
	stdin       *os.File
	waitDone    chan struct{}
	waitErr     error
	releaseOnce sync.Once
}

func startControlledLockHelper(t *testing.T, lockPath, mode, step string) *controlledLockHelper {
	t.Helper()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperExclusiveLockProcess$")
	cmd.Env = append(os.Environ(),
		lockHelperEnv+"=1",
		"AMBI_TEST_LOCK_HELPER_MODE="+mode,
		"AMBI_TEST_LOCK_HELPER_PATH="+lockPath,
		"AMBI_TEST_LOCK_HELPER_STEP="+step,
		"AMBI_TEST_LOCK_HELPER_HOLD=stdin",
	)
	cmd.Stdin = pr

	readyCh := make(chan struct{})
	readyOut := newTriggerWriter("LOCKED\n", func() { close(readyCh) })
	var stderr syncBuffer
	cmd.Stdout = readyOut
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		t.Fatal(err)
	}
	_ = pr.Close()

	h := &controlledLockHelper{
		cmd:      cmd,
		stdin:    pw,
		waitDone: make(chan struct{}),
	}
	go func() {
		h.waitErr = cmd.Wait()
		close(h.waitDone)
	}()
	t.Cleanup(func() {
		h.release()
		select {
		case <-h.waitDone:
		case <-time.After(2 * time.Second):
			if h.cmd.Process != nil {
				_ = h.cmd.Process.Kill()
			}
			<-h.waitDone
		}
	})

	select {
	case <-readyCh:
	case <-h.waitDone:
		t.Fatalf("controlled lock helper exited before LOCKED: err=%v stdout=%q stderr=%q", h.waitErr, readyOut.String(), stderr.String())
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for controlled lock helper (stdout=%q stderr=%q)", readyOut.String(), stderr.String())
	}
	return h
}

func (h *controlledLockHelper) release() {
	h.releaseOnce.Do(func() {
		if h.stdin != nil {
			_ = h.stdin.Close()
		}
	})
}

func (h *controlledLockHelper) wait() error {
	h.release()
	<-h.waitDone
	return h.waitErr
}

func startLockHelperProcessWithMode(t *testing.T, lockPath, mode, step string, hold time.Duration, wantLine string) (*exec.Cmd, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperExclusiveLockProcess$")
	cmd.Env = append(os.Environ(),
		lockHelperEnv+"=1",
		"AMBI_TEST_LOCK_HELPER_MODE="+mode,
		"AMBI_TEST_LOCK_HELPER_PATH="+lockPath,
		"AMBI_TEST_LOCK_HELPER_STEP="+step,
		"AMBI_TEST_LOCK_HELPER_HOLD="+hold.String(),
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr syncBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})

	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if sc.Scan() {
			lineCh <- sc.Text()
			return
		}
		if err := sc.Err(); err != nil {
			errCh <- err
			return
		}
		errCh <- fmt.Errorf("helper exited before %s (stderr: %s)", wantLine, stderr.String())
	}()

	select {
	case line := <-lineCh:
		if line != wantLine {
			t.Fatalf("helper output = %q, want %s (stderr: %s)", line, wantLine, stderr.String())
		}
	case err := <-errCh:
		t.Fatalf("helper failed: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for lock helper (%s)", wantLine)
	}
	return cmd, cmd.Process.Pid
}

func startLockHelperProcess(t *testing.T, lockPath, step string, hold time.Duration) (*exec.Cmd, int) {
	return startLockHelperProcessWithMode(t, lockPath, "exclusive", step, hold, "LOCKED")
}

func TestDefaultAndResolveExclusiveLockPath(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "js" {
		// 1. $XDG_RUNTIME_DIR takes precedence when writable and creates a 0700 ambi-test subdir.
		xdg := t.TempDir()
		t.Setenv("XDG_RUNTIME_DIR", xdg)
		got := defaultExclusiveLockPath()
		wantXDG := filepath.Join(xdg, "ambi-test", "exclusive.lock")
		if got != wantXDG {
			t.Fatalf("defaultExclusiveLockPath() with XDG_RUNTIME_DIR = %q, want %q", got, wantXDG)
		}
		if info, err := os.Lstat(filepath.Dir(got)); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("XDG lock dir mode = %v, err=%v, want 0700", info, err)
		}

		// 2. Without XDG_RUNTIME_DIR, Unix falls back to UID-scoped /tmp/ambi-test-<uid>/exclusive.lock
		// (never per-session $TMPDIR).
		t.Setenv("XDG_RUNTIME_DIR", "")
		got = defaultExclusiveLockPath()
		wantTmp := filepath.Join(fmt.Sprintf("/tmp/ambi-test-%d", os.Getuid()), "exclusive.lock")
		if got != wantTmp {
			t.Fatalf("defaultExclusiveLockPath() without XDG = %q, want %q", got, wantTmp)
		}
		if err := ensureLockDirOS(filepath.Dir(got)); err == nil {
			if info, err := os.Lstat(filepath.Dir(got)); err != nil || info.Mode().Perm() != 0o700 {
				t.Fatalf("UID lock dir mode = %v, err=%v, want 0700", info, err)
			}
		}

		// 3. Symlink lock directory must be rejected.
		symlinkParent := t.TempDir()
		realDir := filepath.Join(symlinkParent, "real")
		linkDir := filepath.Join(symlinkParent, "link")
		if err := os.Mkdir(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatal(err)
		}
		if err := ensureLockDirOS(linkDir); err == nil {
			t.Fatalf("expected symlink lock directory %s to be rejected", linkDir)
		}

		// 4. Explicit AMBI_TEST_LOCK_FILE pointing directly to a shared real directory
		// targeted by a symlinked $XDG_RUNTIME_DIR/ambi-test must stay external
		// (never chmod 0700 on sharedDir), and defaultExclusiveLockPath must skip
		// the symlinked XDG dir without altering sharedDir permissions.
		sharedDir := filepath.Join(t.TempDir(), "shared")
		if err := os.Mkdir(sharedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(sharedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		xdgWithLink := t.TempDir()
		if err := os.Symlink(sharedDir, filepath.Join(xdgWithLink, "ambi-test")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", xdgWithLink)
		if err := ensureLockDirOS(sharedDir); err != nil {
			t.Fatalf("ensureLockDirOS(%s) = %v", sharedDir, err)
		}
		if info, err := os.Lstat(sharedDir); err != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("sharedDir permissions mutated: mode=%v err=%v, want 0755", info.Mode().Perm(), err)
		}
		fallback := defaultExclusiveLockPath()
		wantFallback := filepath.Join(fmt.Sprintf("/tmp/ambi-test-%d", os.Getuid()), "exclusive.lock")
		if fallback != wantFallback {
			t.Fatalf("defaultExclusiveLockPath with symlinked XDG = %q, want %q", fallback, wantFallback)
		}
		if info, err := os.Lstat(sharedDir); err != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("defaultExclusiveLockPath mutated symlinked sharedDir permissions: mode=%v err=%v", info.Mode().Perm(), err)
		}
	}

	dir := t.TempDir()
	custom := filepath.Join(dir, "custom.lock")
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_LOCK_FILE=" + custom,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := ResolveExclusiveLockPath(cfg); got != custom {
		t.Fatalf("ResolveExclusiveLockPath = %q, want %q", got, custom)
	}
}

func TestResolveLockWait(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	loadWait := func(extra ...string) (time.Duration, error) {
		env := append([]string{
			"HOME=" + dir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		}, extra...)
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			return 0, err
		}
		benchWait, err := parseBenchWait(cfg.Get("AMBI_TEST_BENCH_WAIT"))
		if err != nil {
			return 0, err
		}
		return ResolveLockWait(cfg, benchWait)
	}

	if got, err := loadWait(); err != nil || got != 10*time.Minute {
		t.Fatalf("default ResolveLockWait = (%s, %v), want 10m", got, err)
	}
	if got, err := loadWait("AMBI_TEST_BENCH_WAIT=7m"); err != nil || got != 7*time.Minute {
		t.Fatalf("inherited ResolveLockWait = (%s, %v), want 7m", got, err)
	}
	if got, err := loadWait("AMBI_TEST_LOCK_WAIT=0"); err != nil || got != 0 {
		t.Fatalf("explicit 0 ResolveLockWait = (%s, %v), want 0", got, err)
	}
	if got, err := loadWait("AMBI_TEST_LOCK_WAIT=15m"); err != nil || got != 15*time.Minute {
		t.Fatalf("explicit 15m ResolveLockWait = (%s, %v), want 15m", got, err)
	}
	if _, err := loadWait("AMBI_TEST_LOCK_WAIT=-1s"); err == nil {
		t.Fatal("expected error for negative AMBI_TEST_LOCK_WAIT")
	}
	if _, err := loadWait("AMBI_TEST_LOCK_WAIT=bogus"); err == nil {
		t.Fatal("expected error for invalid AMBI_TEST_LOCK_WAIT")
	}
}

func TestExclusiveLockMutualExclusionAndMetadata(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires process spawning")
	}
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "exclusive.lock")

	// Absent lock file -> ProbeExclusiveLock returns false and does not create it.
	held, _, err := ProbeExclusiveLock(lockPath)
	if err != nil || held {
		t.Fatalf("absent ProbeExclusiveLock = (%v, %v), want (false, nil)", held, err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("ProbeExclusiveLock must not create lock file")
	}

	// Start child process holding the exclusive lock.
	cmd, childPID := startLockHelperProcess(t, lockPath, "bench", 30*time.Second)

	// Probe observes active exclusive lock + companion metadata.
	held, meta, err := ProbeExclusiveLock(lockPath)
	if err != nil || !held {
		t.Fatalf("held ProbeExclusiveLock = (%v, %v), want (true, nil)", held, err)
	}
	if meta.PID != childPID || meta.Step != "bench" || meta.Tier != "stage" || meta.Branch != "feat/helper" || meta.Rev != "abcdef123456" {
		t.Fatalf("unexpected companion metadata: %+v (childPID=%d)", meta, childPID)
	}

	// Verify companion metadata file exists on disk with expected JSON fields.
	rawMeta, err := os.ReadFile(lockMetaPath(lockPath))
	if err != nil {
		t.Fatalf("read companion metadata: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawMeta, &decoded); err != nil {
		t.Fatalf("unmarshal companion metadata: %v", err)
	}
	for _, key := range []string{"pid", "hostname", "step", "tier", "worktree", "branch", "rev", "started_at"} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("companion metadata missing key %q in %s", key, string(rawMeta))
		}
	}

	// Non-blocking acquire (both exclusive and shared) must fail immediately with holder details.
	var buf syncBuffer
	for _, wantExcl := range []bool{true, false} {
		_, err = AcquireLock(lockPath, wantExcl, LockMeta{Step: "profile-overhead"}, 0, &buf)
		if err == nil {
			t.Fatalf("expected contention error (exclusive=%v) with wait=0", wantExcl)
		}
		errStr := err.Error()
		for _, want := range []string{strconv.Itoa(childPID), "step=bench", "tier=stage", "branch=feat/helper", "running="} {
			if !strings.Contains(errStr, want) {
				t.Errorf("contention error %q missing %q", errStr, want)
			}
		}
	}

	// Bounded wait timeout returns error containing holder details.
	_, err = acquireLockWith(lockPath, true, LockMeta{Step: "bench"}, 60*time.Millisecond, 15*time.Millisecond, &buf, time.Now, time.Sleep)
	if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), strconv.Itoa(childPID)) {
		t.Fatalf("expected wait timeout error with holder PID %d, got err=%v", childPID, err)
	}
	if !strings.Contains(buf.String(), "lock: waiting for") {
		t.Fatalf("expected waiting log line, got %q", buf.String())
	}

	// Kill holder with SIGKILL (no graceful unlock/cleanup). Kernel releases immediately!
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	// Even with stale companion .meta.json left behind by SIGKILL, Probe sees unlocked
	// and Acquire succeeds immediately and overwrites metadata.
	held, _, err = ProbeExclusiveLock(lockPath)
	if err != nil || held {
		t.Fatalf("post-SIGKILL ProbeExclusiveLock = (%v, %v), want (false, nil)", held, err)
	}

	parentLock, err := AcquireLock(lockPath, true, LockMeta{Step: "profile-overhead", Tier: "daily"}, 0, &buf)
	if err != nil {
		t.Fatalf("post-SIGKILL AcquireLock failed: %v", err)
	}
	held, meta, err = ProbeExclusiveLock(lockPath)
	if err != nil || !held || meta.PID != os.Getpid() || meta.Step != "profile-overhead" {
		t.Fatalf("post-acquire Probe = (%v, %+v, %v), want parent PID %d", held, meta, err, os.Getpid())
	}

	// Concurrent Release calls must be race-free and idempotent.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			parentLock.Release()
		}()
	}
	wg.Wait()

	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock file itself must never be removed: %v", err)
	}
	if _, err := os.Stat(lockMetaPath(lockPath)); !os.IsNotExist(err) {
		t.Fatalf("companion metadata should be removed on Release, got err=%v", err)
	}
	held, _, err = ProbeExclusiveLock(lockPath)
	if err != nil || held {
		t.Fatalf("post-release ProbeExclusiveLock = (%v, %v), want (false, nil)", held, err)
	}
}

func TestSharedLocksConcurrentAndMutuallyExclusiveWithEx(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires process spawning")
	}
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "rw.lock")

	// Start child holding LOCK_SH (exclusive=false).
	cmd, _ := startLockHelperProcessWithMode(t, lockPath, "shared", "alloc-only", 30*time.Second, "LOCKED")

	// Shared lock must not write companion .meta.json.
	if _, err := os.Stat(lockMetaPath(lockPath)); !os.IsNotExist(err) {
		t.Fatalf("shared lock should not write companion metadata")
	}

	// Parent can concurrently hold LOCK_SH without blocking.
	var buf syncBuffer
	shLock, err := AcquireLock(lockPath, false, LockMeta{Step: "alloc-only-2"}, 0, &buf)
	if err != nil {
		t.Fatalf("second LOCK_SH should succeed concurrently: %v", err)
	}

	// LOCK_EX must be blocked while LOCK_SH is held.
	if _, err := AcquireLock(lockPath, true, LockMeta{Step: "bench"}, 0, &buf); err == nil {
		t.Fatal("LOCK_EX must block while LOCK_SH is held")
	}

	// Shared probe (ProbeExclusiveLock) ignores LOCK_SH holders, whereas exclusive
	// probe (probeLockConflict(..., true)) detects active LOCK_SH and wait=0 fails
	// with the shared-lock fallback holder message.
	heldShProbe, _, err := ProbeExclusiveLock(lockPath)
	if err != nil || heldShProbe {
		t.Fatalf("ProbeExclusiveLock during LOCK_SH = (%v, %v), want (false, nil)", heldShProbe, err)
	}
	heldExProbe, _, err := probeLockConflict(lockPath, true)
	if err != nil || !heldExProbe {
		t.Fatalf("probeLockConflict(..., true) during LOCK_SH = (%v, %v), want (true, nil)", heldExProbe, err)
	}
	if _, err := waitForLockProbeWith(lockPath, true, 0, 10*time.Millisecond, &buf, time.Now, func(d time.Duration) {
		t.Fatalf("wait=0 exclusive probe must not sleep (slept %s)", d)
	}); err == nil || !strings.Contains(err.Error(), "active shared lock(s)") {
		t.Fatalf("waitForLockProbeWith during LOCK_SH err = %v, want active shared lock(s)", err)
	}

	// Releasing child's LOCK_SH still keeps parent's LOCK_SH blocking LOCK_EX.
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if _, err := AcquireLock(lockPath, true, LockMeta{Step: "bench"}, 0, &buf); err == nil {
		t.Fatal("LOCK_EX must block while parent LOCK_SH is held")
	}

	// Releasing parent's LOCK_SH unblocks LOCK_EX immediately.
	shLock.Release()
	exLock, err := AcquireLock(lockPath, true, LockMeta{Step: "bench"}, 0, &buf)
	if err != nil {
		t.Fatalf("LOCK_EX after all LOCK_SH released failed: %v", err)
	}
	exLock.Release()
}

func TestTriggerWriterSplitChunkAndIdempotency(t *testing.T) {
	t.Parallel()

	var emptyCalls atomic.Int32
	empty := newTriggerWriter("", func() { emptyCalls.Add(1) })
	if _, err := io.WriteString(empty, "anything\n"); err != nil {
		t.Fatal(err)
	}
	if empty.Triggered() || emptyCalls.Load() != 0 {
		t.Fatalf("empty needle must never trigger: triggered=%v calls=%d", empty.Triggered(), emptyCalls.Load())
	}

	var calls atomic.Int32
	var seenInCallback bool
	var tw *triggerWriter
	tw = newTriggerWriter("lock: waiting for", func() {
		calls.Add(1)
		// Reading Triggered/String inside onMatch must not deadlock.
		seenInCallback = tw.Triggered() && strings.Contains(tw.String(), "lock: waiting for")
	})
	for _, chunk := range []string{"lock: ", "wait", "ing ", "for"} {
		if _, err := io.WriteString(tw, chunk); err != nil {
			t.Fatal(err)
		}
	}
	if !tw.Triggered() || calls.Load() != 1 || !seenInCallback {
		t.Fatalf("split chunk match failed: triggered=%v calls=%d seenInCallback=%v buf=%q",
			tw.Triggered(), calls.Load(), seenInCallback, tw.String())
	}
	if _, err := io.WriteString(tw, " lock: waiting for again\n"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("trigger fired %d times, want 1", calls.Load())
	}

	var raceCalls atomic.Int32
	rtw := newTriggerWriter("READY", func() { raceCalls.Add(1) })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				_, _ = io.WriteString(rtw, "READY ")
				_ = rtw.Triggered()
				_ = rtw.String()
			}
		})
	}
	wg.Wait()
	if !rtw.Triggered() || raceCalls.Load() != 1 {
		t.Fatalf("concurrent trigger = (triggered=%v, calls=%d), want (true, 1)", rtw.Triggered(), raceCalls.Load())
	}
}

func TestControlledLockHelperCleanupOnEarlyRelease(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("requires process spawning")
	}
	lockPath := filepath.Join(t.TempDir(), "early-release.lock")
	metaPath := lockMetaPath(lockPath)

	t.Run("holder", func(t *testing.T) {
		startControlledLockHelper(t, lockPath, "exclusive", "bench")
		held, _, err := ProbeExclusiveLock(lockPath)
		if err != nil {
			t.Fatalf("ProbeExclusiveLock while held: %v", err)
		}
		if !held {
			t.Fatal("expected lock to be held before cleanup")
		}
		if _, err := os.Stat(metaPath); err != nil {
			t.Fatalf("expected metadata %s to exist while held: %v", metaPath, err)
		}
	})

	held, _, err := ProbeExclusiveLock(lockPath)
	if err != nil {
		t.Fatalf("ProbeExclusiveLock after cleanup: %v", err)
	}
	if held {
		t.Fatal("expected lock to be released after subtest cleanup")
	}
	if _, err := os.Stat(metaPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected metadata %s to be removed by clean lock.Release(), stat err=%v", metaPath, err)
	}

	sharedPath := filepath.Join(t.TempDir(), "early-release-shared.lock")
	t.Run("shared", func(t *testing.T) {
		startControlledLockHelper(t, sharedPath, "shared", "gui")
		if _, err := AcquireLock(sharedPath, true, LockMeta{Step: "bench"}, 0, nil); !errors.Is(err, ErrLockBusy) {
			t.Fatalf("expected LOCK_EX to conflict with shared helper, got err=%v", err)
		}
	})
	exLock, err := AcquireLock(sharedPath, true, LockMeta{Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatalf("expected LOCK_EX to succeed after shared helper cleanup: %v", err)
	}
	exLock.Release()
}

func TestExclusiveLockBoundedWaitSucceedsOnRelease(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires process spawning")
	}
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "wait-success.lock")

	helper := startControlledLockHelper(t, lockPath, "exclusive", "bench")

	waitOut := newTriggerWriter("lock: waiting for", helper.release)
	lock, err := acquireLockWith(lockPath, true, LockMeta{Step: "profile-overhead"}, 5*time.Second, 20*time.Millisecond, waitOut, time.Now, time.Sleep)
	if err != nil {
		t.Fatalf("bounded wait should succeed after child releases: %v\n%s", err, waitOut.String())
	}
	defer lock.Release()
	if !waitOut.Triggered() {
		t.Fatalf("expected at least one waiting log line, got %q", waitOut.String())
	}
	if err := helper.wait(); err != nil {
		t.Fatalf("controlled lock helper exited with error: %v", err)
	}
}

func TestLockFDNotInheritedByChildProcess(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires process spawning")
	}
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "cloexec.lock")

	var buf syncBuffer
	lock, err := AcquireLock(lockPath, true, LockMeta{Step: "bench"}, 0, &buf)
	if err != nil {
		t.Fatal(err)
	}

	// Spawn a long-lived child while parent holds the kernel lock.
	child, _ := startLockHelperProcessWithMode(t, lockPath, "sleep", "", 30*time.Second, "STARTED")
	// Reap child in a background goroutine so a prematurely exited child is
	// observed via waitCh instead of lingering as a POSIX zombie where Kill returns nil.
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- child.Wait()
	}()
	reaped := false
	defer func() {
		if !reaped {
			_ = child.Process.Kill()
			<-waitCh
			reaped = true
		}
	}()

	// Close ONLY the parent's file descriptor without calling unlockFileOS.
	// If the child had inherited the lock FD/handle, the kernel would keep the
	// lock held until the child exited; with O_CLOEXEC / non-inheritable handle,
	// closing the parent FD releases the lock immediately.
	lock.mu.Lock()
	f := lock.file
	lock.file = nil
	lock.mu.Unlock()
	if f != nil {
		_ = f.Close()
	}

	// Under parallel tests, an unrelated goroutine's fork()->execve() window can
	// briefly hold a duplicate of the O_CLOEXEC FD until execve closes it. Poll
	// briefly instead of probing once with wait=0, then assert child is still
	// alive so a real FD leak to the 30s-sleeping child still fails deterministically.
	start := time.Now()
	next, err := acquireLockWith(lockPath, true, LockMeta{Step: "next"}, 2*time.Second, 20*time.Millisecond, &buf, time.Now, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("child inherited lock FD after parent closed fd (waited %s): %v", elapsed, err)
	}
	next.Release()
	select {
	case waitErr := <-waitCh:
		reaped = true
		t.Fatalf("child exited prematurely before lock check (elapsed %s): %v", elapsed, waitErr)
	default:
	}
	killErr := child.Process.Kill()
	waitErr := <-waitCh
	reaped = true
	if killErr != nil {
		t.Fatalf("child exited before Kill after lock check (elapsed %s, waitErr=%v): %v", elapsed, waitErr, killErr)
	}
}

func TestExternalLockDirPreservesPermissionsAndDefaultPrivateLocksDown(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("unix permission semantics")
	}

	// Explicit external directory permissions (e.g., 0755) must not be altered.
	parent := t.TempDir()
	extDir := filepath.Join(parent, "shared-locks")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf syncBuffer
	extLock, err := AcquireLock(filepath.Join(extDir, "custom.lock"), true, LockMeta{Step: "ext"}, 0, &buf)
	if err != nil {
		t.Fatalf("AcquireLock on external dir failed: %v", err)
	}
	extLock.Release()
	info, err := os.Stat(extDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Fatalf("external lock dir mode = %#o, want preserved 0755", got)
	}

	// Default private UID lock directory under XDG_RUNTIME_DIR still enforces 0700.
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	privDir := filepath.Join(xdg, "ambi-test")
	if err := os.MkdirAll(privDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(privDir, 0o755); err != nil {
		t.Fatal(err)
	}
	defPath := defaultExclusiveLockPath()
	privInfo, err := os.Stat(filepath.Dir(defPath))
	if err != nil {
		t.Fatal(err)
	}
	if got := privInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("default private lock dir mode = %#o, want 0700", got)
	}

	// Uncreated external nested parent directory is created safely without error.
	nestedLockPath := filepath.Join(parent, "nested", "subdir", "custom.lock")
	nestedLock, err := AcquireLock(nestedLockPath, true, LockMeta{Step: "nested"}, 0, &buf)
	if err != nil {
		t.Fatalf("AcquireLock on uncreated nested external dir failed: %v", err)
	}
	nestedLock.Release()
}

func TestResolveRunnerLockWait(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if got, err := resolveRunnerLockWait(nil); err != nil || got != 10*time.Minute {
		t.Fatalf("nil cfg resolveRunnerLockWait = (%s, %v), want 10m", got, err)
	}
	load := func(extra ...string) (time.Duration, error) {
		env := append([]string{
			"HOME=" + dir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		}, extra...)
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			return 0, err
		}
		return resolveRunnerLockWait(cfg)
	}
	if got, err := load(); err != nil || got != 10*time.Minute {
		t.Fatalf("default = (%s, %v), want 10m", got, err)
	}
	if got, err := load("AMBI_TEST_BENCH_WAIT=6m"); err != nil || got != 6*time.Minute {
		t.Fatalf("inherit bench wait = (%s, %v), want 6m", got, err)
	}
	if got, err := load("AMBI_TEST_BENCH_WAIT=6m", "AMBI_TEST_LOCK_WAIT=0"); err != nil || got != 0 {
		t.Fatalf("override 0 = (%s, %v), want 0", got, err)
	}
	if got, err := load("AMBI_TEST_LOCK_WAIT=2m"); err != nil || got != 2*time.Minute {
		t.Fatalf("override 2m = (%s, %v), want 2m", got, err)
	}
	if _, err := load("AMBI_TEST_BENCH_WAIT=bogus"); err == nil {
		t.Fatal("expected error for invalid AMBI_TEST_BENCH_WAIT")
	}
	if _, err := load("AMBI_TEST_LOCK_WAIT=-5s"); err == nil {
		t.Fatal("expected error for negative AMBI_TEST_LOCK_WAIT")
	}
}

func TestWaitUntilExclusiveLockFreeWith(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires file flock")
	}
	dir := t.TempDir()

	// 1. Absent lock file returns nil without creating the file.
	absent := filepath.Join(dir, "absent.lock")
	if err := waitUntilExclusiveLockFreeWith(context.Background(), absent, 0, 0, 10*time.Millisecond, nil, time.Now, nil); err != nil {
		t.Fatalf("absent lock failed: %v", err)
	}
	if _, err := os.Stat(absent); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("waitUntilExclusiveLockFreeWith must not create lock file, stat err=%v", err)
	}

	// 2. Shared LOCK_SH does not block read-only probe.
	shPath := filepath.Join(dir, "shared.lock")
	shLock, err := AcquireLock(shPath, false, LockMeta{Step: "gui"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer shLock.Release()
	if err := waitUntilExclusiveLockFreeWith(context.Background(), shPath, 0, 0, 10*time.Millisecond, nil, time.Now, nil); err != nil {
		t.Fatalf("LOCK_SH must not block read-only probe: %v", err)
	}

	// 3. Same-process LOCK_EX must NOT be exempted when ownerPID == 0, and MUST
	// be exempted when ownerPID matches meta.PID.
	exPath := filepath.Join(dir, "self.lock")
	exLock, err := AcquireLock(exPath, true, LockMeta{PID: os.Getpid(), Step: "profile-overhead"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer exLock.Release()
	var buf syncBuffer
	if err := waitUntilExclusiveLockFreeWith(context.Background(), exPath, 0, 0, 10*time.Millisecond, &buf, time.Now, nil); err == nil || !strings.Contains(err.Error(), "pid="+strconv.Itoa(os.Getpid())) {
		t.Fatalf("ownerPID=0 must not exempt same-process LOCK_EX, got err=%v", err)
	}
	if err := waitUntilExclusiveLockFreeWith(context.Background(), exPath, os.Getpid(), 0, 10*time.Millisecond, &buf, time.Now, nil); err != nil {
		t.Fatalf("matching ownerPID must exempt LOCK_EX, got err=%v", err)
	}

	// 4. Pre-cancelled context returns immediately at loop top.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitUntilExclusiveLockFreeWith(cancelledCtx, exPath, 0, time.Minute, time.Second, nil, time.Now, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled ctx err = %v, want context.Canceled", err)
	}

	// 5. Context cancellation wakes default timer sleep immediately without waiting pollInterval.
	ctx, cancelLater := context.WithCancel(context.Background())
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancelLater()
	}()
	start := time.Now()
	err = waitUntilExclusiveLockFreeWith(ctx, exPath, 0, time.Minute, 30*time.Second, &buf, time.Now, nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Fatalf("cancelled wait = (%v, elapsed %s), want immediate context.Canceled", err, time.Since(start))
	}

	// 6. Wait timeout reports timeout error with holder metadata (deterministic fake clock + sleepFn).
	var timeoutBuf syncBuffer
	fakeNow := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	sleepCalls := 0
	err = waitUntilExclusiveLockFreeWith(context.Background(), exPath, 0, 50*time.Millisecond, 20*time.Millisecond, &timeoutBuf, func() time.Time {
		return fakeNow
	}, func(_ context.Context, d time.Duration) error {
		sleepCalls++
		fakeNow = fakeNow.Add(d)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "pid="+strconv.Itoa(os.Getpid())) || sleepCalls != 3 {
		t.Fatalf("timeout = (err=%v, sleepCalls=%d), want timed out with holder pid and 3 sleeps", err, sleepCalls)
	}

	// 7. Release during wait unblocks and emits waiting progress.
	relPath := filepath.Join(dir, "release.lock")
	helper := startControlledLockHelper(t, relPath, "exclusive", "bench")
	waitOut := newTriggerWriter("lock: waiting for active lock", helper.release)
	if err := waitUntilExclusiveLockFreeWith(context.Background(), relPath, 0, 5*time.Second, 20*time.Millisecond, waitOut, time.Now, nil); err != nil {
		t.Fatalf("wait for release failed: %v\n%s", err, waitOut.String())
	}
	if !waitOut.Triggered() {
		t.Fatalf("expected waiting progress log, got %q", waitOut.String())
	}
	if err := helper.wait(); err != nil {
		t.Fatalf("controlled lock helper exited with error: %v", err)
	}
}

func TestLockBusyErrorWrapping(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires kernel file locks")
	}
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "busy.lock")
	exLock, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer exLock.Release()

	// Helper process needed? For acquireLockWith / waitForLockProbeWith on Unix,
	// flock is per-open-file-description so opening again in the same process conflicts.
	if _, err := acquireLockWith(lockPath, false, LockMeta{}, 0, time.Millisecond, nil, time.Now, nil); !errors.Is(err, ErrLockBusy) || !strings.Contains(err.Error(), "exclusive lock") {
		t.Fatalf("acquireLockWith wait=0 err = %v, want ErrLockBusy with exclusive lock", err)
	}
	if _, err := acquireLockWith(lockPath, false, LockMeta{}, time.Millisecond, time.Millisecond, nil, time.Now, func(time.Duration) {}); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("acquireLockWith timeout err = %v, want ErrLockBusy", err)
	}
	if _, err := waitForLockProbeWith(lockPath, true, 0, time.Millisecond, nil, time.Now, nil); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("waitForLockProbeWith wait=0 err = %v, want ErrLockBusy", err)
	}
	if _, err := waitForLockProbeWith(lockPath, true, time.Millisecond, time.Millisecond, nil, time.Now, func(time.Duration) {}); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("waitForLockProbeWith timeout err = %v, want ErrLockBusy", err)
	}
	if err := waitUntilExclusiveLockFreeWith(context.Background(), lockPath, 0, 0, time.Millisecond, nil, time.Now, nil); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("waitUntilExclusiveLockFreeWith wait=0 err = %v, want ErrLockBusy", err)
	}
	if err := waitUntilExclusiveLockFreeWith(context.Background(), lockPath, 0, time.Millisecond, time.Millisecond, nil, time.Now, func(context.Context, time.Duration) error { return nil }); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("waitUntilExclusiveLockFreeWith timeout err = %v, want ErrLockBusy", err)
	}
	// Pre-cancelled context on acquireLockContextWith returns context.Canceled immediately.
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := acquireLockContextWith(cCtx, lockPath, false, LockMeta{}, time.Minute, time.Second, nil, time.Now, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled acquireLockContextWith err = %v, want context.Canceled", err)
	}
	// conflictHolderMeta guards nil file when wantExclusive is true.
	_ = conflictHolderMeta(nil, lockPath, true)
}

func TestDowngradeToSharedAtomicEntryCancelAndNonAtomicPaths(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires kernel file locks")
	}
	dir := t.TempDir()

	// 1. Entry ctx.Err() leaves LOCK_EX and metadata intact and returns (false, context.Canceled).
	p1 := filepath.Join(dir, "entry-cancel.lock")
	l1, err := AcquireLock(p1, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if wasExcl, err := l1.downgradeToSharedWith(cCtx, time.Second, time.Millisecond, nil, time.Now, nil); wasExcl || !errors.Is(err, context.Canceled) {
		t.Fatalf("entry cancel downgrade = (%v, %v), want (false, context.Canceled)", wasExcl, err)
	}
	if _, ok := readLockMeta(p1); !ok {
		t.Fatal("entry cancel must preserve .meta.json")
	}
	if held, _, _ := ProbeExclusiveLock(p1); !held {
		t.Fatal("entry cancel must keep LOCK_EX held")
	}
	if !l1.release() {
		t.Fatal("release after entry cancel should report wasExclusive=true")
	}
	if l1.release() {
		t.Fatal("second release must report wasExclusive=false")
	}

	// 2. Unix atomic downgrade converts LOCK_EX -> LOCK_SH in place and removes metadata.
	p2 := filepath.Join(dir, "atomic.lock")
	l2, err := AcquireLock(p2, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := l2.DowngradeToShared(context.Background(), time.Second, time.Millisecond, nil); err != nil {
		t.Fatalf("DowngradeToShared failed: %v", err)
	}
	if _, ok := readLockMeta(p2); ok {
		t.Fatal("DowngradeToShared must remove .meta.json")
	}
	// Shared lock now allowed, exclusive lock still blocked.
	shPeer, err := AcquireLock(p2, false, LockMeta{}, 0, nil)
	if err != nil {
		t.Fatalf("peer LOCK_SH after downgrade failed: %v", err)
	}
	shPeer.Release()
	if _, err := AcquireLock(p2, true, LockMeta{}, 0, nil); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("peer LOCK_EX after downgrade err = %v, want ErrLockBusy", err)
	}
	// Repeated downgrade is a no-op returning (false, nil).
	if wasExcl, err := l2.downgradeToSharedWith(context.Background(), time.Second, time.Millisecond, nil, time.Now, nil); wasExcl || err != nil {
		t.Fatalf("repeat downgrade = (%v, %v), want (false, nil)", wasExcl, err)
	}
	if l2.release() {
		t.Fatal("release after downgrade should report wasExclusive=false")
	}

	// 3. Concurrent DowngradeToShared and Release race test.
	for range 32 {
		pr := filepath.Join(dir, "race.lock")
		lr, err := AcquireLock(pr, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = lr.DowngradeToShared(context.Background(), 50*time.Millisecond, time.Millisecond, nil)
		}()
		go func() {
			defer wg.Done()
			lr.Release()
		}()
		wg.Wait()
	}

	// 4. Non-atomic downgrade mode (Windows semantics): uncontested succeeds.
	p4 := filepath.Join(dir, "nonatomic-ok.lock")
	l4, err := AcquireLock(p4, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if wasExcl, err := l4.downgradeToSharedMode(context.Background(), false, time.Second, time.Millisecond, nil, time.Now, nil); !wasExcl || err != nil {
		t.Fatalf("non-atomic uncontested = (%v, %v), want (true, nil)", wasExcl, err)
	}
	if _, ok := readLockMeta(p4); ok {
		t.Fatal("non-atomic downgrade must remove .meta.json")
	}
	l4.Release()

	// 5. Non-atomic downgrade wait=0 under contention returns (true, ErrLockBusy) and closes f.
	p5 := filepath.Join(dir, "nonatomic-wait0.lock")
	l5, err := AcquireLock(p5, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Replace l5.file with a contending file lock? We can hold LOCK_EX from another fd
	// only after l5 unlocks; instead use pollSharedLockAfterUnlock directly against a held lock.
	blocker, err := AcquireLock(p5+".blk", true, LockMeta{PID: os.Getpid(), Step: "other"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Release()
	f5, err := os.OpenFile(p5+".blk", os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fakeLock := &ExclusiveLock{path: p5 + ".blk", file: f5, exclusive: false}
	if err := fakeLock.pollSharedLockAfterUnlock(context.Background(), f5, p5+".blk", 0, time.Millisecond, nil, time.Now, nil); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("pollSharedLockAfterUnlock wait=0 err = %v, want ErrLockBusy", err)
	}
	if fakeLock.file != nil {
		t.Fatal("pollSharedLockAfterUnlock must clear l.file on failure")
	}

	// 6. Non-atomic poll timeout returns ErrLockBusy; sleep cancel returns context.Canceled;
	// concurrent Release during sleep reports "lock released during downgrade".
	f6, err := os.OpenFile(p5+".blk", os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fake6 := &ExclusiveLock{path: p5 + ".blk", file: f6, exclusive: false}
	var out6 syncBuffer
	if err := fake6.pollSharedLockAfterUnlock(context.Background(), f6, p5+".blk", 2*time.Millisecond, time.Millisecond, &out6, time.Now, func(context.Context, time.Duration) error { return nil }); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("pollSharedLockAfterUnlock timeout err = %v, want ErrLockBusy", err)
	}
	f7, err := os.OpenFile(p5+".blk", os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fake7 := &ExclusiveLock{path: p5 + ".blk", file: f7, exclusive: false}
	pollCtx, pollCancel := context.WithCancel(context.Background())
	if err := fake7.pollSharedLockAfterUnlock(pollCtx, f7, p5+".blk", time.Second, time.Millisecond, nil, time.Now, func(context.Context, time.Duration) error {
		pollCancel()
		return pollCtx.Err()
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("pollSharedLockAfterUnlock cancel err = %v, want context.Canceled", err)
	}
	f8, err := os.OpenFile(p5+".blk", os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fake8 := &ExclusiveLock{path: p5 + ".blk", file: f8, exclusive: false}
	if err := fake8.pollSharedLockAfterUnlock(context.Background(), f8, p5+".blk", time.Second, time.Millisecond, nil, time.Now, func(context.Context, time.Duration) error {
		fake8.Release()
		return nil
	}); err == nil || !strings.Contains(err.Error(), "lock released during downgrade") {
		t.Fatalf("pollSharedLockAfterUnlock released err = %v, want lock released during downgrade", err)
	}
	l5.Release()
}
