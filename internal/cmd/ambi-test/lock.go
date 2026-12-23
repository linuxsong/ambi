package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultLockPollInterval = 5 * time.Second
	// exclusiveOwnerPIDEnv carries the PID of an ancestor runner holding LOCK_EX
	// for a single exclusive step's child processes (profile-overhead, loads) so
	// read-only lock probes in that step's own process tree do not self-block.
	exclusiveOwnerPIDEnv = "_AMBI_TEST_EXCLUSIVE_OWNER_PID"
)

// ErrLockBusy is returned (wrapped) when a lock acquisition, probe wait, or
// non-atomic downgrade fails due to contention or wait timeout.
var ErrLockBusy = errors.New("lock busy")

// sleepContext waits for d or until ctx is cancelled.
func sleepContext(ctx context.Context, d time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// LockMeta describes the active holder of the host-wide exclusive test lock
// and is stored in the companion `<lockPath>.meta.json` file.
type LockMeta struct {
	PID       int    `json:"pid"`
	Hostname  string `json:"hostname,omitempty"`
	Step      string `json:"step,omitempty"`
	Tier      string `json:"tier,omitempty"`
	Worktree  string `json:"worktree,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Rev       string `json:"rev,omitempty"`
	StartedAt string `json:"started_at"`
}

// ExclusiveLock represents an active host-wide kernel exclusive (LOCK_EX) or
// shared (LOCK_SH) lock. The underlying lock file itself is never removed so
// all processes serialize on the same inode without delete/recreate races.
type ExclusiveLock struct {
	mu        sync.Mutex
	path      string
	file      *os.File
	exclusive bool
}

// Release removes the companion metadata (for exclusive locks only) while still
// holding the kernel lock, then releases the kernel lock and closes the file
// descriptor. Safe for concurrent and repeated calls.
func (l *ExclusiveLock) Release() {
	_ = l.release()
}

// release releases the lock and reports whether it released an active
// exclusive (LOCK_EX) lock.
func (l *ExclusiveLock) release() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return false
	}
	wasExclusive := l.exclusive
	if wasExclusive {
		_ = os.Remove(lockMetaPath(l.path))
	}
	l.exclusive = false
	_ = unlockFileOS(l.file)
	_ = l.file.Close()
	l.file = nil
	return wasExclusive
}

// DowngradeToShared converts an active exclusive (LOCK_EX) lock into a shared
// (LOCK_SH) lock. On Unix it performs an atomic in-place flock downgrade.
func (l *ExclusiveLock) DowngradeToShared(ctx context.Context, wait, poll time.Duration, out io.Writer) error {
	_, err := l.downgradeToSharedWith(ctx, wait, poll, out, time.Now, nil)
	return err
}

func (l *ExclusiveLock) downgradeToSharedWith(
	ctx context.Context,
	wait time.Duration,
	pollInterval time.Duration,
	out io.Writer,
	now func() time.Time,
	sleepFn func(context.Context, time.Duration) error,
) (wasExclusive bool, err error) {
	return l.downgradeToSharedMode(ctx, atomicDowngradeOS(), wait, pollInterval, out, now, sleepFn)
}

func (l *ExclusiveLock) downgradeToSharedMode(
	ctx context.Context,
	atomic bool,
	wait time.Duration,
	pollInterval time.Duration,
	out io.Writer,
	now func() time.Time,
	sleepFn func(context.Context, time.Duration) error,
) (wasExclusive bool, err error) {
	if l == nil {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if pollInterval <= 0 {
		pollInterval = defaultLockPollInterval
	}
	if now == nil {
		now = time.Now
	}
	if sleepFn == nil {
		sleepFn = sleepContext
	}

	l.mu.Lock()
	f := l.file
	if f == nil || !l.exclusive {
		l.mu.Unlock()
		return false, nil
	}
	path := l.path
	if atomic {
		locked, lockErr := tryLockFileOS(f, false)
		if lockErr != nil {
			l.mu.Unlock()
			return false, fmt.Errorf("downgrade lock %s: %w", path, lockErr)
		}
		if !locked {
			l.mu.Unlock()
			return false, fmt.Errorf("exclusive lock %s could not be downgraded in place: %w", path, ErrLockBusy)
		}
		_ = os.Remove(lockMetaPath(path))
		l.exclusive = false
		l.mu.Unlock()
		return true, nil
	}

	// Non-atomic platforms (Windows / other): remove companion metadata and
	// clear l.exclusive before unlocking so concurrent Release or signal
	// cleanup cannot remove a subsequent holder's .meta.json.
	_ = os.Remove(lockMetaPath(path))
	l.exclusive = false
	if unlockErr := unlockFileOS(f); unlockErr != nil {
		_ = f.Close()
		l.file = nil
		l.mu.Unlock()
		return true, fmt.Errorf("unlock exclusive lock %s during downgrade: %w", path, unlockErr)
	}
	locked, lockErr := tryLockFileOS(f, false)
	if lockErr != nil {
		_ = f.Close()
		l.file = nil
		l.mu.Unlock()
		return true, fmt.Errorf("downgrade lock %s: %w", path, lockErr)
	}
	if locked {
		l.mu.Unlock()
		return true, nil
	}
	l.mu.Unlock()

	return true, l.pollSharedLockAfterUnlock(ctx, f, path, wait, pollInterval, out, now, sleepFn)
}

func (l *ExclusiveLock) pollSharedLockAfterUnlock(
	ctx context.Context,
	f *os.File,
	path string,
	wait time.Duration,
	pollInterval time.Duration,
	out io.Writer,
	now func() time.Time,
	sleepFn func(context.Context, time.Duration) error,
) error {
	finishFailed := func(retErr error) error {
		l.mu.Lock()
		if l.file == f {
			_ = f.Close()
			l.file = nil
		}
		l.mu.Unlock()
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return retErr
	}

	var waited time.Duration
	for {
		if err := ctx.Err(); err != nil {
			return finishFailed(err)
		}
		// Never pass f outside l.mu: a concurrent Release may have closed it.
		holder := formatLockMeta(conflictHolderMeta(nil, path, false), now())
		if wait <= 0 {
			return finishFailed(fmt.Errorf("exclusive lock %s is held (%s) during downgrade: %w", path, holder, ErrLockBusy))
		}
		remaining := wait - waited
		if remaining <= 0 {
			return finishFailed(fmt.Errorf("timed out after %s waiting for exclusive lock %s downgrade (%s): %w", waited.Round(time.Second), path, holder, ErrLockBusy))
		}
		if out != nil {
			fmt.Fprintf(out, "lock: waiting for %s during downgrade (%s, remaining %s)\n", path, holder, remaining.Round(time.Second))
		}
		sleepFor := min(pollInterval, remaining)
		before := now()
		if err := sleepFn(ctx, sleepFor); err != nil {
			return finishFailed(err)
		}
		step := max(now().Sub(before), sleepFor)
		waited += step
		if err := ctx.Err(); err != nil {
			return finishFailed(err)
		}

		l.mu.Lock()
		if l.file != f {
			l.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return err
			}
			return errors.New("lock released during downgrade")
		}
		locked, lockErr := tryLockFileOS(f, false)
		if lockErr != nil {
			_ = f.Close()
			l.file = nil
			l.mu.Unlock()
			return fmt.Errorf("downgrade lock %s: %w", path, lockErr)
		}
		if locked {
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
	}
}

// ResolveExclusiveLockPath returns the configured AMBI_TEST_LOCK_FILE or the
// host-wide UID-private exclusive lock path.
func ResolveExclusiveLockPath(cfg *Config) string {
	if cfg != nil {
		if v := strings.TrimSpace(cfg.Get("AMBI_TEST_LOCK_FILE")); v != "" {
			return v
		}
	}
	return defaultExclusiveLockPath()
}

// ResolveLockWait resolves AMBI_TEST_LOCK_WAIT. When unset or empty, it inherits
// fallback (typically AMBI_TEST_BENCH_WAIT, default 10m). Explicit "0" returns 0.
func ResolveLockWait(cfg *Config, fallback time.Duration) (time.Duration, error) {
	if cfg == nil {
		return fallback, nil
	}
	raw := strings.TrimSpace(cfg.Get("AMBI_TEST_LOCK_WAIT"))
	if raw == "" {
		return fallback, nil
	}
	return parseWaitDuration(raw)
}

// resolveRunnerLockWait resolves AMBI_TEST_LOCK_WAIT, falling back to
// AMBI_TEST_BENCH_WAIT (or DefaultBenchWait when cfg is nil).
func resolveRunnerLockWait(cfg *Config) (time.Duration, error) {
	if cfg == nil {
		d, _ := parseWaitDuration(DefaultBenchWait)
		return d, nil
	}
	rawBench := cfg.Get("AMBI_TEST_BENCH_WAIT")
	benchWait, err := parseWaitDuration(rawBench)
	if err != nil {
		return 0, fmt.Errorf("AMBI_TEST_BENCH_WAIT=%q: %w", rawBench, err)
	}
	lockWait, err := ResolveLockWait(cfg, benchWait)
	if err != nil {
		return 0, fmt.Errorf("AMBI_TEST_LOCK_WAIT=%q: %w", cfg.Get("AMBI_TEST_LOCK_WAIT"), err)
	}
	return lockWait, nil
}

func parseExclusiveOwnerPID(raw string) int {
	pid, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func parseWaitDuration(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, err
	}
	if d < 0 {
		return 0, fmt.Errorf("negative duration %q", raw)
	}
	return d, nil
}

// BuildLockMeta populates metadata for the current process and worktree.
func BuildLockMeta(workDir, step, tier, rev string, now time.Time) LockMeta {
	absWork := workDir
	if workDir != "" {
		if a, err := filepath.Abs(workDir); err == nil {
			absWork = a
		}
	}
	host, _ := os.Hostname()
	branch := ""
	if workDir != "" {
		cmd := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
		cmd.Dir = workDir
		if out, err := cmd.Output(); err == nil {
			branch = strings.TrimSpace(string(out))
		}
		if rev == "" {
			rCmd := exec.Command("git", "rev-parse", "HEAD")
			rCmd.Dir = workDir
			if out, err := rCmd.Output(); err == nil {
				rev = strings.TrimSpace(string(out))
			}
		}
	}
	return LockMeta{
		PID:       os.Getpid(),
		Hostname:  host,
		Step:      step,
		Tier:      tier,
		Worktree:  absWork,
		Branch:    branch,
		Rev:       rev,
		StartedAt: now.UTC().Format(time.RFC3339),
	}
}

// AcquireLock acquires a host-wide kernel lock at path: exclusive=true takes an
// exclusive write lock (LOCK_EX) and writes companion metadata; exclusive=false
// takes a shared read lock (LOCK_SH) without touching companion metadata.
// When wait == 0, contention fails immediately with holder details.
// When wait > 0, it polls every 5s until acquired or the wait budget expires.
func AcquireLock(path string, exclusive bool, meta LockMeta, wait time.Duration, out io.Writer) (*ExclusiveLock, error) {
	return acquireLockWith(path, exclusive, meta, wait, defaultLockPollInterval, out, time.Now, time.Sleep)
}

func acquireLockWith(
	path string,
	exclusive bool,
	meta LockMeta,
	wait time.Duration,
	pollInterval time.Duration,
	out io.Writer,
	now func() time.Time,
	sleepFn func(time.Duration),
) (*ExclusiveLock, error) {
	return acquireLockContextWith(context.Background(), path, exclusive, meta, wait, pollInterval, out, now, wrapDurationSleep(sleepFn))
}

func wrapDurationSleep(sleepFn func(time.Duration)) func(context.Context, time.Duration) error {
	if sleepFn == nil {
		return sleepContext
	}
	return func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		sleepFn(d)
		return ctx.Err()
	}
}

func acquireLockContextWith(
	ctx context.Context,
	path string,
	exclusive bool,
	meta LockMeta,
	wait time.Duration,
	pollInterval time.Duration,
	out io.Writer,
	now func() time.Time,
	sleepFn func(context.Context, time.Duration) error,
) (*ExclusiveLock, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if path == "" {
		return nil, errors.New("lock path is empty")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if pollInterval <= 0 {
		pollInterval = defaultLockPollInterval
	}
	if now == nil {
		now = time.Now
	}
	if sleepFn == nil {
		sleepFn = sleepContext
	}
	if err := ensureLockDirOS(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("create lock dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", path, err)
	}
	setCloseOnExecOS(f)

	var waited time.Duration
	for {
		if err := ctx.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		locked, err := tryLockFileOS(f, exclusive)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if locked {
			if exclusive {
				if meta.PID == 0 {
					meta.PID = os.Getpid()
				}
				if meta.StartedAt == "" {
					meta.StartedAt = now().UTC().Format(time.RFC3339)
				}
				data, err := json.MarshalIndent(meta, "", "  ")
				if err != nil {
					_ = unlockFileOS(f)
					_ = f.Close()
					return nil, fmt.Errorf("marshal lock metadata: %w", err)
				}
				data = append(data, '\n')
				if err := writeFileAtomic(lockMetaPath(path), data); err != nil {
					_ = unlockFileOS(f)
					_ = f.Close()
					return nil, fmt.Errorf("write lock metadata %s: %w", lockMetaPath(path), err)
				}
			}
			return &ExclusiveLock{path: path, file: f, exclusive: exclusive}, nil
		}

		holder := formatLockMeta(conflictHolderMeta(f, path, exclusive), now())
		if wait <= 0 {
			_ = f.Close()
			return nil, fmt.Errorf("exclusive lock %s is held (%s); wait or set AMBI_TEST_LOCK_WAIT (e.g. 15m): %w", path, holder, ErrLockBusy)
		}
		remaining := wait - waited
		if remaining <= 0 {
			_ = f.Close()
			return nil, fmt.Errorf("timed out after %s waiting for exclusive lock %s (%s): %w", waited.Round(time.Second), path, holder, ErrLockBusy)
		}
		if out != nil {
			fmt.Fprintf(out, "lock: waiting for %s (%s, remaining %s)\n", path, holder, remaining.Round(time.Second))
		}
		sleepFor := min(pollInterval, remaining)
		before := now()
		if err := sleepFn(ctx, sleepFor); err != nil {
			_ = f.Close()
			return nil, err
		}
		step := max(now().Sub(before), sleepFor)
		waited += step
	}
}

// ProbeExclusiveLock checks without blocking whether an active exclusive lock
// (LOCK_EX) currently blocks a shared lock probe at path, and returns any
// companion metadata. It never creates the lock file when absent.
func ProbeExclusiveLock(path string) (bool, LockMeta, error) {
	return probeLockConflict(path, false)
}

// probeLockConflict checks without blocking whether acquiring a lock in the
// requested mode (exclusive=true probes LOCK_EX and detects both LOCK_EX and
// LOCK_SH holders; exclusive=false probes LOCK_SH and detects LOCK_EX holders)
// would conflict. It never creates path when absent.
func probeLockConflict(path string, wantExclusive bool) (bool, LockMeta, error) {
	if !hasKernelProcessLock() || path == "" {
		return false, LockMeta{}, nil
	}
	flags := os.O_RDONLY
	if wantExclusive {
		// Windows LockFileEx LOCKFILE_EXCLUSIVE_LOCK requires write access; Unix
		// flock also accepts O_RDWR on mode 0600 lock files.
		flags = os.O_RDWR
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, LockMeta{}, nil
		}
		return false, LockMeta{}, err
	}
	locked, err := tryLockFileOS(f, wantExclusive)
	if err != nil {
		_ = f.Close()
		return false, LockMeta{}, err
	}
	if locked {
		_ = unlockFileOS(f)
		_ = f.Close()
		return false, LockMeta{}, nil
	}
	meta := conflictHolderMeta(f, path, wantExclusive)
	_ = f.Close()
	return true, meta, nil
}

// waitForLockProbeWith waits up to wait for any conflicting lock (LOCK_EX when
// wantExclusive is false, or either LOCK_EX or LOCK_SH when wantExclusive is true)
// to release before waitQuiet("startup") runs, returning the wait duration consumed.
func waitForLockProbeWith(
	path string,
	wantExclusive bool,
	wait time.Duration,
	pollInterval time.Duration,
	out io.Writer,
	now func() time.Time,
	sleepFn func(time.Duration),
) (time.Duration, error) {
	return waitForLockProbeContextWith(context.Background(), path, wantExclusive, wait, pollInterval, out, now, wrapDurationSleep(sleepFn))
}

func waitForLockProbeContextWith(
	ctx context.Context,
	path string,
	wantExclusive bool,
	wait time.Duration,
	pollInterval time.Duration,
	out io.Writer,
	now func() time.Time,
	sleepFn func(context.Context, time.Duration) error,
) (time.Duration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if pollInterval <= 0 {
		pollInterval = defaultLockPollInterval
	}
	if now == nil {
		now = time.Now
	}
	if sleepFn == nil {
		sleepFn = sleepContext
	}
	var waited time.Duration
	for {
		if err := ctx.Err(); err != nil {
			return waited, err
		}
		held, meta, err := probeLockConflict(path, wantExclusive)
		if err != nil {
			return waited, fmt.Errorf("probe lock %s: %w", path, err)
		}
		if !held {
			return waited, nil
		}
		holder := formatLockMeta(meta, now())
		if wait <= 0 {
			return waited, fmt.Errorf("exclusive lock %s is held (%s); wait or set AMBI_TEST_LOCK_WAIT (e.g. 15m): %w", path, holder, ErrLockBusy)
		}
		remaining := wait - waited
		if remaining <= 0 {
			return waited, fmt.Errorf("timed out after %s waiting for exclusive lock %s (%s): %w", waited.Round(time.Second), path, holder, ErrLockBusy)
		}
		if out != nil {
			fmt.Fprintf(out, "lock: waiting for active lock %s (%s, remaining %s)\n", path, holder, remaining.Round(time.Second))
		}
		sleepFor := min(pollInterval, remaining)
		before := now()
		if err := sleepFn(ctx, sleepFor); err != nil {
			return waited, err
		}
		step := max(now().Sub(before), sleepFor)
		waited += step
	}
}

// waitUntilExclusiveLockFreeWith polls ProbeExclusiveLock without creating path
// or holding LOCK_SH until no active LOCK_EX blocks it, ctx is cancelled, or
// wait expires. A holder is exempted only when ownerPID > 0 matches meta.PID.
func waitUntilExclusiveLockFreeWith(
	ctx context.Context,
	path string,
	ownerPID int,
	wait time.Duration,
	pollInterval time.Duration,
	out io.Writer,
	now func() time.Time,
	sleepFn func(context.Context, time.Duration) error,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if pollInterval <= 0 {
		pollInterval = defaultLockPollInterval
	}
	if now == nil {
		now = time.Now
	}
	if sleepFn == nil {
		sleepFn = sleepContext
	}
	var waited time.Duration
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		held, meta, err := ProbeExclusiveLock(path)
		if err != nil {
			return fmt.Errorf("probe lock %s: %w", path, err)
		}
		if !held || (ownerPID > 0 && ownerPID == meta.PID) {
			return nil
		}
		holder := formatLockMeta(meta, now())
		if wait <= 0 {
			return fmt.Errorf("exclusive lock %s is held (%s); wait or set AMBI_TEST_LOCK_WAIT (e.g. 15m): %w", path, holder, ErrLockBusy)
		}
		remaining := wait - waited
		if remaining <= 0 {
			return fmt.Errorf("timed out after %s waiting for exclusive lock %s (%s): %w", waited.Round(time.Second), path, holder, ErrLockBusy)
		}
		if out != nil {
			fmt.Fprintf(out, "lock: waiting for active lock %s (%s, remaining %s)\n", path, holder, remaining.Round(time.Second))
		}
		sleepFor := min(pollInterval, remaining)
		before := now()
		if err := sleepFn(ctx, sleepFor); err != nil {
			return err
		}
		step := max(now().Sub(before), sleepFor)
		waited += step
	}
}

func lockMetaPath(lockPath string) string {
	return lockPath + ".meta.json"
}

func readLockMeta(lockPath string) (LockMeta, bool) {
	data, err := os.ReadFile(lockMetaPath(lockPath))
	if err != nil {
		return LockMeta{}, false
	}
	var meta LockMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return LockMeta{}, false
	}
	return meta, true
}

func readLockMetaWithRetry(lockPath string) (LockMeta, bool) {
	if meta, ok := readLockMeta(lockPath); ok {
		return meta, true
	}
	for range 3 {
		time.Sleep(15 * time.Millisecond)
		if meta, ok := readLockMeta(lockPath); ok {
			return meta, true
		}
	}
	return LockMeta{}, false
}

// conflictHolderMeta returns companion metadata when an active LOCK_EX holder
// causes the conflict, and returns LockMeta{} when wantExclusive failed only
// because active LOCK_SH holder(s) hold the lock (ignoring any stale .meta.json
// left behind by a previously SIGKILLed LOCK_EX holder).
func conflictHolderMeta(f *os.File, path string, wantExclusive bool) LockMeta {
	if wantExclusive && f != nil {
		if shOK, err := tryLockFileOS(f, false); err == nil && shOK {
			_ = unlockFileOS(f)
			return LockMeta{}
		}
	}
	meta, _ := readLockMetaWithRetry(path)
	return meta
}

func formatLockMeta(meta LockMeta, now time.Time) string {
	if meta.PID == 0 && meta.Step == "" && meta.Worktree == "" {
		return "active shared lock(s) or holder metadata unavailable"
	}
	var parts []string
	if meta.PID > 0 {
		parts = append(parts, fmt.Sprintf("pid=%d", meta.PID))
	}
	if meta.Step != "" {
		parts = append(parts, "step="+meta.Step)
	}
	if meta.Tier != "" {
		parts = append(parts, "tier="+meta.Tier)
	}
	if meta.Branch != "" {
		parts = append(parts, "branch="+meta.Branch)
	}
	if meta.Rev != "" {
		rev := meta.Rev
		if len(rev) > 12 {
			rev = rev[:12]
		}
		parts = append(parts, "rev="+rev)
	}
	if meta.Worktree != "" {
		parts = append(parts, "worktree="+meta.Worktree)
	}
	if meta.Hostname != "" {
		parts = append(parts, "host="+meta.Hostname)
	}
	if meta.StartedAt != "" {
		if started, err := time.Parse(time.RFC3339, meta.StartedAt); err == nil {
			elapsed := max(now.Sub(started), 0)
			parts = append(parts, "running="+elapsed.Round(time.Second).String())
		}
	}
	return strings.Join(parts, " ")
}
