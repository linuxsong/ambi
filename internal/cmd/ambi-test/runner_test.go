package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestMetricsAllKeepsRaceIncrementalPasses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(dir, "internal", "cmd", "ambi-test", "gotest.go")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"ui", "internal/gpu", "internal/cmd/profile-summary"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Runner{OS: "windows", Config: &Config{Settings: map[string]string{"AMBI_TEST_METRICS_ALL": "1"}}}
	var calls [][]string
	r.ExecStep = func(_ string, env []string, _ io.Writer, argv []string) int {
		if len(env) != 0 {
			t.Errorf("incremental verification must be scoped to individual passes, got %v", env)
		}
		calls = append(calls, argv)
		return 0
	}
	if rc := r.runMetrics(&stepContext{workDir: dir, raceTriggered: true}, io.Discard); rc != 0 {
		t.Fatalf("metrics returned %d", rc)
	}
	want := []string{
		"scripts/test.sh", "gotest", "-race", "-count=1", "-tags", "ambi_metrics", "./ui", "./internal/gpu", "./internal/cmd/profile-summary",
		"---", "AMBI_VERIFY_INCREMENTAL=1", "-race", "-count=1", "-tags", "ambi_metrics", "-run",
		"^(TestThreadedRender|TestShutdownSkipsFontSystemClose|TestFallbackToInline|TestAgent|TestHeadlessClose|TestImageSource|TestImageURL|TestDerivedApplicationOwnership)", "./ui",
		"---", "AMBI_VERIFY_INCREMENTAL=1", "-race", "-count=1", "-tags", "ambi_metrics", "-run", "^TestIncrementalRandomChanges$/^threaded$", "./ui",
	}
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("metrics calls = %q, want one call %q", calls, want)
	}

	// Without ./ui (origin/next layout), skip ./ui and its race intersection passes.
	if err := os.RemoveAll(filepath.Join(dir, "ui")); err != nil {
		t.Fatal(err)
	}
	calls = nil
	if rc := r.runMetrics(&stepContext{workDir: dir, raceTriggered: true}, io.Discard); rc != 0 {
		t.Fatalf("metrics without ui returned %d", rc)
	}
	wantNoUI := []string{"scripts/test.sh", "gotest", "-race", "-count=1", "-tags", "ambi_metrics", "./internal/gpu", "./internal/cmd/profile-summary"}
	if len(calls) != 1 || !slices.Equal(calls[0], wantNoUI) {
		t.Fatalf("metrics without ui calls = %q, want %q", calls, wantNoUI)
	}
}

func TestRunnerSkipsMissingUnmountedPackageDirs(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(DefaultManifest(), nil)
	if err != nil {
		t.Fatal(err)
	}
	emptyDir := t.TempDir()
	var calls [][]string
	var out bytes.Buffer
	r := &Runner{OS: "windows", Config: cfg}
	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		calls = append(calls, slices.Clone(argv))
		return 0
	}
	sc := &stepContext{workDir: emptyDir}

	for _, targetOS := range []string{"windows", "linux", "darwin"} {
		out.Reset()
		r.OS = targetOS
		if rc := r.runMetrics(sc, &out); rc != 0 || len(calls) != 0 || !strings.Contains(out.String(), "skipped") {
			t.Fatalf("empty metrics (%s): rc=%d calls=%v out=%q", targetOS, rc, calls, out.String())
		}
	}
	r.OS = "windows"
	out.Reset()
	if rc := r.runLayoutCheck(sc, true, &out); rc != 0 || len(calls) != 0 || !strings.Contains(out.String(), "./ui not present") {
		t.Fatalf("empty layoutcheck: rc=%d calls=%v out=%q", rc, calls, out.String())
	}
	out.Reset()
	if rc := r.runFuzz(sc, "", &out); rc != 0 || len(calls) != 0 || !strings.Contains(out.String(), "skipped") {
		t.Fatalf("empty fuzz: rc=%d calls=%v out=%q", rc, calls, out.String())
	}

	// Fuzz falls back to ./core when ./ui is absent, and uses ./ui when present.
	coreDir := filepath.Join(emptyDir, "core")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if rc := r.runFuzz(sc, "", &out); rc != 0 || len(calls) != 1 || calls[0][2] != "./core" {
		t.Fatalf("core fuzz fallback: rc=%d calls=%v", rc, calls)
	}
	calls = nil
	if err := os.MkdirAll(filepath.Join(emptyDir, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rc := r.runFuzz(sc, "", &out); rc != 0 || len(calls) != 1 || calls[0][2] != "./ui" {
		t.Fatalf("ui fuzz preference: rc=%d calls=%v", rc, calls)
	}
}

func TestLinuxWPEBridgeKeepsNativeGroups(t *testing.T) {
	t.Parallel()
	cmd := []string{"scripts/linux/container-test.sh", "all"}
	for _, tc := range []struct {
		changed []string
		want    []string
	}{
		{[]string{"internal/platform/x11/platform_linux.go"}, []string{"x11", "x11-wm", "ime", "wpe"}},
		{[]string{"internal/platform/wayland/platform_linux.go"}, []string{"all", "wpe"}},
		{[]string{"internal/platform/linuxdesktop/atspi_linux.go"}, []string{"all", "wpe"}},
		{[]string{"internal/platform/x11/accessibility_linux.go", "internal/platform/linuxwpe/view_linux.go"}, []string{"x11", "x11-wm", "ime", "wpe"}},
		{[]string{"ui/runtime.go", "internal/platform/x11/platform_linux.go"}, []string{"all", "wpe"}},
		{[]string{"internal/platform/wayland/webview_linux.go"}, []string{"wpe"}},
		{[]string{"internal/platform/linuxdesktop/titlebar.go"}, []string{"all"}},
	} {
		plan, err := EvalGUI(true, tc.changed, "linux", DefaultGUIPaths, map[string][]string{"linux": DefaultGUIPathsLinux})
		if err != nil || !plan.RunLocal {
			t.Fatalf("EvalGUI(%v) = %+v, %v", tc.changed, plan, err)
		}
		got := narrowLinuxGUICmd(cmd, plan, true, tc.changed, DefaultGUIPathsLinux)
		if !slices.Equal(got[1:], tc.want) {
			t.Errorf("groups for %v = %v, want %v", tc.changed, got[1:], tc.want)
		}
	}
}

func TestBenchStepTimeoutOverridesZeroExit(t *testing.T) {
	t.Parallel()
	ctx := &stepContext{tier: TierStage, logDir: t.TempDir()}
	var out bytes.Buffer
	r := &Runner{Config: &Config{}, Stdout: &out}
	r.RunBenchFunc = func(string, string, []string, string, io.Writer) int {
		<-ctx.ctx.Done()
		return 0
	}
	rc, note := r.runStepWithLog(t.Context(), time.Millisecond, "bench", ctx, ctx.logDir, nil)
	if rc != 1 || note != "timed out after 1ms" || !strings.Contains(out.String(), "AMBI_TEST_STEP_TIMEOUT") {
		t.Fatalf("rc = %d, note = %q, output = %s", rc, note, out.String())
	}
}

func TestCleanupStackPushScopedConcurrencyAndIdempotency(t *testing.T) {
	t.Parallel()
	// 1. Nil stack returns a once-wrapped normal cleanup.
	var nilStack *cleanupStack
	nilRuns := 0
	nilCleanup := nilStack.pushScoped(nil, func() { nilRuns++ })
	nilCleanup()
	nilCleanup()
	if nilRuns != 1 {
		t.Fatalf("nil stack pushScoped ran %d times, want 1", nilRuns)
	}

	// 2. Both callbacks nil returns a no-op.
	var s cleanupStack
	s.pushScoped(nil, nil)()

	// 3. Explicit runAll before defer runOrYield makes runOrYield idempotent.
	var order []string
	var mu sync.Mutex
	record := func(name string) {
		mu.Lock()
		order = append(order, name)
		mu.Unlock()
	}
	runOrYield := s.pushScoped(func() { record("signal") }, func() { record("normal") })
	s.runAll()
	runOrYield()
	if !slices.Equal(order, []string{"signal"}) {
		t.Fatalf("after runAll + runOrYield order = %v, want [signal]", order)
	}

	// 4. beginDrain makes subsequent runOrYield yield without executing onNormal.
	order = nil
	var drained cleanupStack
	ryDrained := drained.pushScoped(func() { record("sig-drain") }, func() { record("norm-drain") })
	drained.beginDrain()
	ryDrained()
	drained.runAll()
	if !slices.Equal(order, []string{"sig-drain"}) {
		t.Fatalf("after beginDrain order = %v, want [sig-drain]", order)
	}

	// 5. Concurrent runAll waits for an in-flight onNormal before popping older entries.
	order = nil
	var syncStack cleanupStack
	syncStack.push(func() { record("worktree") })
	entered := make(chan struct{})
	releaseNormal := make(chan struct{})
	ryInFlight := syncStack.pushScoped(func() { record("lock-sig") }, func() {
		record("lock-start")
		close(entered)
		<-releaseNormal
		record("lock-end")
	})
	normalDone := make(chan struct{})
	go func() {
		defer close(normalDone)
		ryInFlight()
	}()
	<-entered
	runAllDone := make(chan struct{})
	go func() {
		defer close(runAllDone)
		syncStack.runAll()
	}()
	time.Sleep(40 * time.Millisecond)
	close(releaseNormal)
	<-normalDone
	<-runAllDone
	if !slices.Equal(order, []string{"lock-start", "lock-end", "worktree"}) {
		t.Fatalf("in-flight ordering = %v, want [lock-start lock-end worktree]", order)
	}

	// 6. Stress concurrent pushScoped, runOrYield, and runAll under -race.
	var stress cleanupStack
	var count atomic.Int64
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ry := stress.pushScoped(func() { count.Add(1) }, func() { count.Add(1) })
			if idx%2 == 0 {
				ry()
				ry()
			}
			if idx%4 == 0 {
				stress.runAll()
			}
		}(i)
	}
	wg.Wait()
	stress.runAll()
	if got := count.Load(); got != 32 {
		t.Fatalf("stress cleanup executions = %d, want 32", got)
	}
}

func TestSignalHandlerClaimAndFinish(t *testing.T) {
	t.Parallel()
	// 1. Claimed window ignores first signal for cleanup, exits on second signal.
	h := &signalHandler{sigCh: make(chan os.Signal, 2), doneCh: make(chan struct{})}
	var stack cleanupStack
	ranCleanup := false
	stack.push(func() { ranCleanup = true })
	var ranClaim bool
	if !h.claimAndFinish(func() { ranClaim = true }) || !ranClaim {
		t.Fatal("claimAndFinish refused a running handler")
	}
	if h.claimAndFinish(func() {}) {
		t.Fatal("repeat claimAndFinish must return false")
	}
	if h.beginShutdown() {
		t.Fatal("beginShutdown must return false after claimAndFinish")
	}
	exitCh := make(chan int, 1)
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		h.onFirstSignal(syscall.SIGINT, nil, &stack, func(code int) { exitCh <- code })
	}()
	// Send second signal inside claimed window -> immediate exit with signalExitCode(SIGTERM).
	h.sigCh <- syscall.SIGTERM
	select {
	case code := <-exitCh:
		if code != signalExitCode(syscall.SIGTERM) {
			t.Fatalf("second signal exit code = %d, want %d", code, signalExitCode(syscall.SIGTERM))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second signal during claimed window did not exit")
	}
	<-done1
	if ranCleanup {
		t.Fatal("claimed window must not run signal cleanup stack")
	}
	h.stop()
	h.stop() // idempotent

	// 2. Claimed window without second signal exits cleanly when stop() closes doneCh.
	h2 := &signalHandler{sigCh: make(chan os.Signal, 2), doneCh: make(chan struct{})}
	h2.claimAndFinish(nil)
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		h2.onFirstSignal(syscall.SIGINT, nil, &stack, func(int) {
			t.Error("unexpected exitFn on stop() during claimed window")
		})
	}()
	time.Sleep(20 * time.Millisecond)
	h2.stop()
	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("onFirstSignal leaked after stop() during claimed window")
	}

	// 3. Running state runs beginDrain, cancel, stack.runAll, and exitFn.
	h3 := &signalHandler{sigCh: make(chan os.Signal, 2), doneCh: make(chan struct{})}
	var s3 cleanupStack
	cancelled := false
	cleaned := false
	s3.push(func() { cleaned = true })
	var gotCode int
	h3.onFirstSignal(syscall.SIGINT, func() { cancelled = true }, &s3, func(code int) { gotCode = code })
	if !cancelled || !cleaned || gotCode != signalExitCode(syscall.SIGINT) {
		t.Fatalf("running signal = (cancelled=%v cleaned=%v code=%d), want (true, true, %d)", cancelled, cleaned, gotCode, signalExitCode(syscall.SIGINT))
	}
	if h3.claimAndFinish(func() {}) {
		t.Fatal("claimAndFinish must fail after shutting down")
	}
	// Repeat onFirstSignal when already shutting down is a no-op.
	h3.onFirstSignal(syscall.SIGTERM, nil, &s3, func(int) { t.Fatal("unexpected second shutdown exit") })
}

func TestHoldExclusiveLockCancelExitsImmediately(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "js" {
		t.Skip("requires kernel file locks")
	}
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "exclusive.lock")
	exLock, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "other"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer exLock.Release()

	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
		"AMBI_TEST_LOCK_FILE=" + lockPath,
		"AMBI_TEST_LOCK_WAIT=30s",
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Config: cfg, Now: time.Now, lockPollInterval: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	var out bytes.Buffer
	start := time.Now()
	_, ok := r.holdExclusiveLock(&stepContext{ctx: ctx, tier: TierStage, cleanups: &cleanupStack{}}, "profile-overhead", &out)
	if ok || time.Since(start) > 2*time.Second || !strings.Contains(out.String(), "context canceled") {
		t.Fatalf("holdExclusiveLock = (ok=%v elapsed=%s out=%q), want immediate cancel", ok, time.Since(start), out.String())
	}
}

func TestDailyFirstRunDoesNotWriteBenchBaseUntilFinish(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_STEPS_DAILY=bench",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r := &Runner{Manifest: DefaultManifest(), Config: cfg, StateDir: stateDir, Stdout: &out, Stderr: &out, Now: time.Now}
	sc := &stepContext{ctx: context.Background(), tier: TierDaily, headRev: "abc123", logDir: stateDir, cleanups: &cleanupStack{}}
	if rc := r.runStep("bench", sc, &out); rc != 0 {
		t.Fatalf("runStep(bench) = %d\n%s", rc, out.String())
	}
	if _, ok, _ := ReadStateLine(stateDir, "bench-base"); ok {
		t.Fatal("runStep(bench) must not write bench-base before fullDaily completes")
	}
}
