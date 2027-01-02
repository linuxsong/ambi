package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newDAGTestRunner(t *testing.T, extraEnv ...string) (*Runner, *bytes.Buffer, string, string) {
	t.Helper()
	repo := initTestGitRepo(t)
	for _, rel := range []string{"ui", "internal/layout"} {
		if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stateDir := t.TempDir()
	env := append([]string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_DAILY_FETCH=0",
		"AMBI_TEST_DAILY_REV=HEAD",
		"AMBI_TEST_GUI_DARWIN=echo darwin",
		"AMBI_TEST_GUI_LINUX=scripts/linux/container-test.sh all",
		"AMBI_TEST_GUI_WINDOWS=scripts/windows/vm-test.sh ./e2e",
	}, extraEnv...)
	cfg, err := LoadConfig(DefaultManifest(), env)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	r.OS = "darwin"
	r.Now = func() time.Time { return time.Unix(1_700_000_000, 0).UTC() }
	r.hostMemBytes = func() uint64 { return 32 << 30 }
	return r, &out, repo, stateDir
}

func TestResTrackerSymmetricMatrix(t *testing.T) {
	t.Parallel()
	allRes := []struct {
		name  string
		mask  ResourceMask
		local bool
	}{
		{"none", ResNone, false},
		{"exclusive", ResExclusive, false},
		{"timing", ResTimingSensitive, false},
		{"heavy", ResLocalHeavy, true},
		{"linuxVM", ResLocalLinuxVM, true},
		{"windowsVM", ResLocalWindowsVM, true},
		{"window", ResLocalWindow, true},
		{"remote", ResRemoteLinux, false},
	}

	// Expected 8x8 symmetric coexistence matrix (for >=24 GiB; linuxVM<->windowsVM flips false below 24 GiB).
	// Order: none, exclusive, timing, heavy, linuxVM, windowsVM, window, remote.
	baseWant := [8][8]bool{
		/* none      */ {true, false, true, true, true, true, true, true},
		/* exclusive */ {false, false, false, false, false, false, false, false},
		/* timing    */ {true, false, false, false, false, false, false, true},
		/* heavy     */ {true, false, false, true, true, true, false, true},
		/* linuxVM   */ {true, false, false, true, false, true, false, true},
		/* windowsVM */ {true, false, false, true, true, false, false, true},
		/* window    */ {true, false, false, false, false, false, false, true},
		/* remote    */ {true, false, true, true, true, true, true, false},
	}

	for _, mem := range []uint64{0, 16 << 30, 24 << 30, 32 << 30} {
		for i, a := range allRes {
			for j, b := range allRes {
				want := baseWant[i][j]
				if (a.mask == ResLocalLinuxVM && b.mask == ResLocalWindowsVM) ||
					(a.mask == ResLocalWindowsVM && b.mask == ResLocalLinuxVM) {
					want = mem >= minDualVMMemBytes
				}
				ab := resourcesCoexist(a.mask, a.local, b.mask, b.local, 4, mem)
				ba := resourcesCoexist(b.mask, b.local, a.mask, a.local, 4, mem)
				if ab != want || ba != want {
					t.Fatalf("mem=%d matrix[%s][%s]: ab=%v ba=%v, want %v", mem, a.name, b.name, ab, ba, want)
				}
			}
		}
	}

	// Capacity limit and idempotent/nil lease release.
	var nilLease *resLease
	nilLease.release()
	tr := newResTracker(2, 32<<30)
	l1 := tr.tryAcquire(ResLocalHeavy, true)
	l2 := tr.tryAcquire(ResLocalHeavy, true)
	if l1 == nil || l2 == nil {
		t.Fatal("expected 2 local heavy leases under maxLocalParallel=2")
	}
	if tr.tryAcquire(ResLocalLinuxVM, true) != nil {
		t.Fatal("expected local slot cap to reject 3rd local lease")
	}
	if lRem := tr.tryAcquire(ResRemoteLinux, false); lRem == nil {
		t.Fatal("remote lease must not consume local slot")
	} else {
		lRem.release()
		lRem.release()
	}
	l1.release()
	l1.release()
	l2.release()
	counts, activeLocal, total := tr.snapshotCounts()
	if activeLocal != 0 || total != 0 || counts != [numResBits]int{} {
		t.Fatalf("counts not zero after releases: counts=%v local=%d total=%d", counts, activeLocal, total)
	}
	// None lease still blocks Exclusive until released.
	lNone := tr.tryAcquire(ResNone, false)
	if lNone == nil || tr.tryAcquire(ResExclusive, false) != nil {
		t.Fatal("active ResNone must block ResExclusive")
	}
	lNone.release()
	if lEx := tr.tryAcquire(ResExclusive, false); lEx == nil {
		t.Fatal("expected ResExclusive after ResNone release")
	} else {
		lEx.release()
	}
}

func TestResTrackerAcquireBlockingAndCancel(t *testing.T) {
	t.Parallel()
	tr := newResTracker(2, 16<<30)
	held := tr.tryAcquire(ResLocalLinuxVM, true)
	if held == nil {
		t.Fatal("expected initial linux VM lease")
	}

	// Pre-cancelled ctx exits promptly without deadlock.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if l, err := tr.acquireBlocking(preCtx, ResLocalLinuxVM, true); l != nil || err == nil {
		t.Fatalf("pre-cancelled acquireBlocking = (%v, %v), want (nil, err)", l, err)
	}

	// Live ctx cancelled while blocked inside cond.Wait() exercises context.AfterFunc wakeup.
	waitCtx, waitCancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	var enteredOnce sync.Once
	tr.onWaitEntered = func() { enteredOnce.Do(func() { close(entered) }) }
	cancelErrCh := make(chan error, 1)
	go func() {
		l, err := tr.acquireBlocking(waitCtx, ResLocalWindowsVM, true)
		if l != nil {
			l.release()
		}
		cancelErrCh <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting to enter cond.Wait")
	}
	waitCancel()
	select {
	case err := <-cancelErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("AfterFunc cancel err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for AfterFunc cancel wakeup")
	}
	tr.onWaitEntered = nil

	// Non-local resource (countsLocal=false) also blocks until conflicting remote lease releases.
	heldRem := tr.tryAcquire(ResRemoteLinux, false)
	if heldRem == nil {
		t.Fatal("expected initial remote lease")
	}
	remEntered := make(chan struct{})
	var remEnteredOnce sync.Once
	tr.onWaitEntered = func() { remEnteredOnce.Do(func() { close(remEntered) }) }
	remCh := make(chan *resLease, 1)
	go func() {
		l, err := tr.acquireBlocking(context.Background(), ResRemoteLinux, false)
		if err != nil {
			t.Errorf("unexpected remote acquireBlocking err: %v", err)
		}
		remCh <- l
	}()
	select {
	case <-remEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for remote acquireBlocking to enter cond.Wait")
	}
	heldRem.release()
	select {
	case l := <-remCh:
		if l == nil {
			t.Fatal("expected woken remote lease")
		}
		l.release()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for woken remote lease")
	}
	tr.onWaitEntered = nil

	// Normal wakeup when conflicting lease releases.
	normEntered := make(chan struct{})
	var normEnteredOnce sync.Once
	tr.onWaitEntered = func() { normEnteredOnce.Do(func() { close(normEntered) }) }
	gotCh := make(chan *resLease, 1)
	go func() {
		l, err := tr.acquireBlocking(context.Background(), ResLocalWindowsVM, true)
		if err != nil {
			t.Errorf("unexpected acquireBlocking err: %v", err)
		}
		gotCh <- l
	}()
	select {
	case <-normEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for normal acquireBlocking to enter cond.Wait")
	}
	select {
	case <-gotCh:
		t.Fatal("dual VM acquired under 16 GiB while linux VM held")
	default:
	}
	held.release()
	select {
	case l := <-gotCh:
		if l == nil {
			t.Fatal("expected woken lease")
		}
		l.release()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for woken lease")
	}
	tr.onWaitEntered = nil
}

func TestDAGLocalHeavyAndDarwinOrdering(t *testing.T) {
	t.Parallel()
	r, out, _, _ := newDAGTestRunner(t, "AMBI_TEST_STEPS=layoutcheck fuzz gui", "AMBI_TEST_MAX_PARALLEL=3")
	r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux && h != HostWindows, "skip vm" }

	heavyStarted := make(chan string, 2)
	releaseLayout := make(chan struct{})
	layoutExited := make(chan struct{})
	releaseFuzz := make(chan struct{})
	var layoutDone, fuzzDone, darwinStarted atomic.Bool
	var darwinAfterBoth atomic.Bool

	r.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		switch {
		case slices.Contains(argv, "./internal/layout"):
			heavyStarted <- "layoutcheck"
			<-releaseLayout
			layoutDone.Store(true)
			close(layoutExited)
		case slices.Contains(argv, "./ui") && slices.Contains(argv, "-v"):
			heavyStarted <- "fuzz"
			<-releaseFuzz
			fuzzDone.Store(true)
		case argv[0] == "echo" && len(argv) > 1 && argv[1] == "darwin":
			darwinStarted.Store(true)
			darwinAfterBoth.Store(layoutDone.Load() && fuzzDone.Load())
			fmt.Fprintln(w, "darwin ran")
		}
		return 0
	}

	done := make(chan int, 1)
	go func() { done <- r.RunTier("stage") }()

	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case name := <-heavyStarted:
			seen[name] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("expected layoutcheck and fuzz concurrently, saw %v", seen)
		}
	}
	close(releaseLayout)
	<-layoutExited
	if darwinStarted.Load() {
		t.Fatal("gui:darwin started while fuzz was still active")
	}
	close(releaseFuzz)

	if rc := <-done; rc != 2 { // linux/windows skipped -> attention
		t.Fatalf("rc=%d, want 2\n%s", rc, out.String())
	}
	if !darwinAfterBoth.Load() {
		t.Fatalf("gui:darwin started before both layoutcheck and fuzz finished\n%s", out.String())
	}
}

func TestDAGRemoteFallbackLeaseSwapAndZeroCounts(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// 1. Real non-native change with base ref (hasBase=true, addLocalArm64=false):
	// remote infra_fail enters beforeFallback, releases ResRemoteLinux, blocks on
	// ResLocalLinuxVM while gui:darwin holds ResLocalWindow, resumes once darwin
	// exits, runs bench, and leaves all resTracker counts at zero.
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(filepath.Join(env.controlDir, "ssh_down"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, out := env.newRunner("AMBI_TEST_STEPS=gui bench", "AMBI_TEST_MAX_PARALLEL=3", "AMBI_TEST_GUI_DARWIN=echo darwin", "AMBI_TEST_GUI_WINDOWS=")
	r.hostMemBytes = func() uint64 { return 32 << 30 }
	r.ProbeHost = func(h Host) (bool, string) { return h == HostLinux, "" }

	darwinHeld := make(chan struct{})
	releaseDarwin := make(chan struct{})
	var darwinReleased, colimaRan, darwinRan, benchRan, colimaBeforeRelease atomic.Bool
	r.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		switch {
		case filepath.Base(argv[0]) == "container-test.sh":
			if !darwinReleased.Load() {
				colimaBeforeRelease.Store(true)
			}
			colimaRan.Store(true)
			fmt.Fprintln(w, "colima fallback ok")
		case argv[0] == "echo" && len(argv) > 1 && argv[1] == "darwin":
			close(darwinHeld)
			<-releaseDarwin
			darwinReleased.Store(true)
			darwinRan.Store(true)
			fmt.Fprintln(w, "darwin ok")
		}
		return 0
	}
	r.RunBenchFunc = func(_, _ string, _ []string, _ string, _ io.Writer) int {
		benchRan.Store(true)
		return 0
	}

	var cleanups cleanupStack
	runEnv := stepRunEnv{
		tier:      TierStage,
		workDir:   env.repo,
		logDir:    t.TempDir(),
		hasBase:   true,
		mergeBase: gitRev(t, env.repo, "base"),
		changed:   []string{"internal/platform/x11/win_linux.go"},
		headRev:   gitRev(t, env.repo, "HEAD"),
		cleanups:  &cleanups,
		hostMem:   32 << 30,
	}
	// ResolveSteps keeps exclusive bench before gui; run gui then bench explicitly on DAG.
	sched, err := r.newDAGScheduler(context.Background(), time.Minute, []string{"gui", "bench"}, runEnv, true, 3)
	if err != nil {
		t.Fatal(err)
	}
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		sched.run()
	}()
	<-darwinHeld
	// Wait until remote infra failure reaches beforeFallback and releases ResRemoteLinux.
	deadline := time.Now().Add(10 * time.Second)
	sawRemoteReleased := false
	for time.Now().Before(deadline) {
		counts, _, _ := sched.res.snapshotCounts()
		if counts[6] == 0 { // ResRemoteLinux = 1 << 6
			sawRemoteReleased = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawRemoteReleased {
		close(releaseDarwin)
		<-doneCh
		t.Fatal("expected remote task to release ResRemoteLinux while waiting for ResLocalLinuxVM")
	}
	if colimaRan.Load() {
		close(releaseDarwin)
		<-doneCh
		t.Fatal("colima fallback started while gui:darwin still held ResLocalWindow")
	}
	close(releaseDarwin)
	<-doneCh
	cleanups.runAll()

	counts, activeLocal, total := sched.res.snapshotCounts()
	if activeLocal != 0 || total != 0 || counts != [numResBits]int{} {
		t.Fatalf("resTracker not zero after lease swap: counts=%v local=%d total=%d", counts, activeLocal, total)
	}
	if colimaBeforeRelease.Load() || !colimaRan.Load() || !darwinRan.Load() || !benchRan.Load() {
		t.Fatalf("unexpected execution after lease swap: beforeRel=%v colima=%v darwin=%v bench=%v\n%s",
			colimaBeforeRelease.Load(), colimaRan.Load(), darwinRan.Load(), benchRan.Load(), out.String())
	}

	// 2. Direct beforeFallback cancellation branch hits runner.go error path cleanly.
	rFB, _ := env.newRunner()
	t.Run("before_fallback_ctx_cancel", func(t *testing.T) {
		t.Parallel()
		rFB.ProbeHost = func(h Host) (bool, string) { return h == HostLinux, "" }
		doneTask := &remoteTask{
			session: "fb-cancel-sess",
			cfg:     resolveRemoteLinuxConfig(rFB.Config),
			groups:  []string{"x11"},
			phase:   remotePhaseDone,
			outcome: remoteOutcome{class: remoteOutcomeInfraFail, rc: 2, note: "ssh down"},
			doneCh:  make(chan struct{}),
		}
		close(doneTask.doneCh)
		var o guiOutcome
		fbCtx := &stepContext{ctx: context.Background(), workDir: env.repo, logDir: t.TempDir(), cleanups: &cleanupStack{}}
		tgt := guiTarget{
			osName:        "linux",
			host:          HostLinux,
			isRemoteLinux: true,
			remoteTask:    doneTask,
			remotePlan:    linuxGUIPlan{useRemote: true, addLocalArm64: false, groups: []string{"x11"}, localFallbackCmd: []string{"scripts/linux/container-test.sh", "x11"}},
		}
		rc := rFB.runRemoteGUITargetWithHooks(fbCtx, "gui", tgt, &o, nil, func(context.Context) error {
			return context.Canceled
		})
		if rc != 1 || !strings.Contains(o.log.String(), "local linux fallback wait aborted") {
			t.Fatalf("beforeFallback cancel = (rc=%d, log=%q), want rc=1 with abort diagnostic", rc, o.log.String())
		}
	})
}

func gitRev(t *testing.T, dir, ref string) string {
	t.Helper()
	r := &Runner{}
	s, err := r.gitOutput(dir, "rev-parse", ref)
	if err != nil {
		t.Fatalf("git rev-parse %s: %v", ref, err)
	}
	return s
}

func execGitCmd(dir string, args ...string) error {
	r := &Runner{}
	return r.gitRun(dir, args...)
}

func TestDAGStageTopologyAndPriority(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// With remote linux + 32 GiB: metrics -> notify -> (layoutcheck || fuzz || gui:windows || gui:linux-remote),
	// gui:darwin after heavy & windows VM (may overlap gui:linux-remote), maxConcurrent >= 3.
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	env.commitFile("internal/layout/tree.go", "package layout\n")
	env.commitFile("ui/m_test.go", "//go:build ambi_metrics\npackage ui\nimport \"testing\"\nfunc TestM(t *testing.T){}\n")
	env.commitFile("internal/gpu/m_test.go", "//go:build ambi_metrics\npackage gpu\nimport \"testing\"\nfunc TestM(t *testing.T){}\n")
	r, out := env.newRunner(
		"AMBI_TEST_STEPS=metrics notify layoutcheck fuzz gui",
		"AMBI_TEST_MAX_PARALLEL=4",
		"AMBI_TEST_GUI_DARWIN=echo darwin",
		"AMBI_TEST_GUI_WINDOWS=scripts/windows/vm-test.sh ./e2e",
	)
	r.hostMemBytes = func() uint64 { return 32 << 30 }
	r.ProbeHost = func(Host) (bool, string) { return true, "" }

	var (
		mu              sync.Mutex
		events          []string
		active          int
		maxActive       int
		threeReady      = make(chan struct{})
		threeOnce       sync.Once
		darwinStarted   atomic.Bool
		darwinSawActive []string
		activeSet       = map[string]bool{}
	)
	enter := func(name string) {
		mu.Lock()
		active++
		activeSet[name] = true
		if active > maxActive {
			maxActive = active
		}
		if active >= 3 {
			threeOnce.Do(func() { close(threeReady) })
		}
		events = append(events, "+"+name)
		if name == "darwin" {
			darwinStarted.Store(true)
			for k := range activeSet {
				if k != "darwin" {
					darwinSawActive = append(darwinSawActive, k)
				}
			}
		}
		mu.Unlock()
	}
	leave := func(name string) {
		mu.Lock()
		delete(activeSet, name)
		active--
		events = append(events, "-"+name)
		mu.Unlock()
	}

	r.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		switch {
		case filepath.Base(argv[0]) == "verify-notify.sh":
			enter("notify")
			// Wait for prestarted remote unit to start before completing notify.
			if !waitForStartedUnit(t, env.startedLog, 15*time.Second) {
				t.Error("remote prestart unit did not launch during notify")
			}
			leave("notify")
		case slices.Contains(argv, "ambi_metrics"):
			enter("metrics")
			leave("metrics")
		case slices.Contains(argv, "./internal/layout"):
			enter("layoutcheck")
			<-threeReady
			if darwinStarted.Load() {
				t.Error("darwin started while layoutcheck held gate")
			}
			leave("layoutcheck")
		case slices.Contains(argv, "./ui") && slices.Contains(argv, "-v"):
			enter("fuzz")
			<-threeReady
			if darwinStarted.Load() {
				t.Error("darwin started while fuzz held gate")
			}
			leave("fuzz")
		case filepath.Base(argv[0]) == "vm-test.sh":
			enter("windows")
			<-threeReady
			if darwinStarted.Load() {
				t.Error("darwin started while windows VM held gate")
			}
			leave("windows")
		case filepath.Base(argv[0]) == "container-test.sh":
			enter("linux-local")
			leave("linux-local")
		case argv[0] == "echo" && len(argv) > 1 && argv[1] == "darwin":
			enter("darwin")
			leave("darwin")
		}
		fmt.Fprintln(w, "ok")
		return 0
	}

	if rc := r.RunTier("stage"); rc != 0 {
		t.Fatalf("stage topology rc=%d, want 0\n%s", rc, out.String())
	}
	if maxActive < 3 {
		t.Fatalf("expected maxConcurrent >= 3 across layoutcheck/fuzz/windows, got %d; events=%v", maxActive, events)
	}
	for _, peer := range darwinSawActive {
		if peer == "layoutcheck" || peer == "fuzz" || peer == "windows" {
			t.Fatalf("gui:darwin overlapped with %s; events=%v", peer, events)
		}
	}
	iMetrics := slices.Index(events, "+metrics")
	iNotify := slices.Index(events, "+notify")
	iEndNotify := slices.Index(events, "-notify")
	iLayout := slices.Index(events, "+layoutcheck")
	if !(iMetrics >= 0 && iMetrics < iNotify && iEndNotify < iLayout) {
		t.Fatalf("expected metrics -> notify -> layoutcheck ordering; events=%v", events)
	}
}

func TestDAGDuplicateStepsAndMultiGUISerialized(t *testing.T) {
	t.Parallel()
	// Under 32 GiB, ResLocalLinuxVM and ResLocalWindowsVM can coexist, so rule 4
	// alone must serialize gui-if-touched (linux VM) before gui (windows VM).
	r, out, repo, _ := newDAGTestRunner(
		t,
		"AMBI_TEST_STEPS=fuzz fuzz gui-if-touched gui",
		"AMBI_TEST_MAX_PARALLEL=4",
		"AMBI_TEST_BASE=base",
		"AMBI_TEST_GUI_DARWIN=",
		"AMBI_TEST_GUI_LINUX=scripts/linux/container-test.sh all",
		"AMBI_TEST_GUI_WINDOWS=scripts/windows/vm-test.sh ./e2e",
	)
	if err := execGitCmd(repo, "branch", "base"); err != nil {
		t.Fatal(err)
	}
	linuxFile := filepath.Join(repo, "internal", "platform", "x11", "win_linux.go")
	if err := os.MkdirAll(filepath.Dir(linuxFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(linuxFile, []byte("package x11\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := execGitCmd(repo, "add", "."); err != nil {
		t.Fatal(err)
	}
	if err := execGitCmd(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "touch linux"); err != nil {
		t.Fatal(err)
	}
	r.hostMemBytes = func() uint64 { return 32 << 30 }
	r.ProbeHost = func(Host) (bool, string) { return true, "" }

	// Drive the single-threaded coordinator loop directly to assert both static
	// rule 4 edges and runtime non-dispatch of successors while predecessors run.
	var cleanups cleanupStack
	envGraph := stepRunEnv{
		tier:      TierStage,
		workDir:   repo,
		logDir:    t.TempDir(),
		hasBase:   true,
		mergeBase: gitRev(t, repo, "base"),
		changed:   []string{"internal/platform/x11/win_linux.go"},
		headRev:   gitRev(t, repo, "HEAD"),
		cleanups:  &cleanups,
		hostMem:   32 << 30,
	}
	steps := []string{"fuzz", "fuzz", "gui-if-touched", "gui"}
	sched, err := r.newDAGScheduler(context.Background(), time.Minute, steps, envGraph, true, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		sched.cancelSched()
		sched.workersWG.Wait()
		sched.finalizeAllGUIStatesOnAbort()
		sched.releaseAllGUIGateLocks()
		cleanups.runAll()
	}()
	graph := sched.graph
	var fuzz0ID, fuzz1ID = -1, -1
	for i := range graph.nodes {
		if graph.nodes[i].kind == nodeStep && graph.nodes[i].stepIdx == 0 {
			fuzz0ID = graph.nodes[i].id
		}
		if graph.nodes[i].kind == nodeStep && graph.nodes[i].stepIdx == 1 {
			fuzz1ID = graph.nodes[i].id
		}
	}
	if !slices.Contains(graph.nodes[fuzz0ID].succ, fuzz1ID) {
		t.Fatalf("missing rule 4 edge fuzz[0]->fuzz[1]")
	}
	join2 := graph.guiStates[2].joinNodeID
	gate3 := graph.guiStates[3].gateNodeID
	if !slices.Contains(graph.nodes[join2].succ, gate3) {
		t.Fatalf("missing rule 4 edge gui-if-touched.join->gui.gate")
	}

	var fuzzActive, maxFuzz, linuxCount atomic.Int32
	var firstLinuxDone, windowsRan, windowsSawOverlap atomic.Bool
	var firstLinuxActive atomic.Bool
	fuzz0Entered := make(chan struct{})
	releaseFuzz0 := make(chan struct{})
	linux0Entered := make(chan struct{})
	releaseLinux0 := make(chan struct{})
	var mu sync.Mutex
	var events []string
	var fuzzSeen atomic.Int32
	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		switch {
		case slices.Contains(argv, "./ui") && slices.Contains(argv, "-v"):
			cur := fuzzActive.Add(1)
			updateAtomicMax(&maxFuzz, cur)
			if fuzzSeen.Add(1) == 1 {
				close(fuzz0Entered)
				<-releaseFuzz0
			}
			fuzzActive.Add(-1)
		case filepath.Base(argv[0]) == "container-test.sh":
			n := linuxCount.Add(1)
			if n == 1 {
				firstLinuxActive.Store(true)
				mu.Lock()
				events = append(events, "+gui-if-touched:linux")
				mu.Unlock()
				close(linux0Entered)
				<-releaseLinux0
				firstLinuxActive.Store(false)
				firstLinuxDone.Store(true)
				mu.Lock()
				events = append(events, "-gui-if-touched:linux")
				mu.Unlock()
			} else {
				mu.Lock()
				events = append(events, "gui:linux")
				mu.Unlock()
			}
		case filepath.Base(argv[0]) == "vm-test.sh":
			windowsRan.Store(true)
			if firstLinuxActive.Load() || !firstLinuxDone.Load() {
				windowsSawOverlap.Store(true)
			}
			mu.Lock()
			events = append(events, "gui:windows")
			mu.Unlock()
		}
		return 0
	}

	var fuzzCh <-chan struct{} = fuzz0Entered
	var linuxCh <-chan struct{} = linux0Entered
	for {
		sched.dispatchReady()
		if sched.activeAsync == 0 {
			break
		}
		select {
		case <-fuzzCh:
			if sched.states[fuzz1ID] != statePending || sched.inDeg[fuzz1ID] == 0 {
				close(releaseFuzz0)
				t.Fatalf("fuzz[1] was not blocked while fuzz[0] ran: state=%v inDeg=%d", sched.states[fuzz1ID], sched.inDeg[fuzz1ID])
			}
			if sched.dispatchReady() {
				close(releaseFuzz0)
				t.Fatal("dispatchReady launched successor while fuzz[0] was running")
			}
			fuzzCh = nil
			close(releaseFuzz0)
		case <-linuxCh:
			if sched.states[gate3] != statePending || sched.inDeg[gate3] == 0 {
				close(releaseLinux0)
				t.Fatalf("gui.gate was not blocked while gui-if-touched:linux ran: state=%v inDeg=%d", sched.states[gate3], sched.inDeg[gate3])
			}
			for _, slot := range graph.guiStates[3].targetSlots {
				if slot.nodeID >= 0 && sched.states[slot.nodeID] != statePending {
					close(releaseLinux0)
					t.Fatalf("gui target node %d left pending while gui-if-touched:linux ran", slot.nodeID)
				}
			}
			if sched.dispatchReady() {
				close(releaseLinux0)
				t.Fatal("dispatchReady launched gui successor while gui-if-touched:linux was running")
			}
			linuxCh = nil
			close(releaseLinux0)
		case done := <-sched.doneCh:
			sched.activeAsync--
			sched.handleNodeDone(done)
		}
	}
	if fuzzCh != nil || linuxCh != nil {
		t.Fatalf("barriers not observed: fuzzPending=%v linuxPending=%v", fuzzCh != nil, linuxCh != nil)
	}
	if maxFuzz.Load() != 1 {
		t.Fatalf("expected duplicate fuzz serialized: maxFuzz=%d", maxFuzz.Load())
	}
	if !windowsRan.Load() || linuxCount.Load() != 2 || windowsSawOverlap.Load() {
		t.Fatalf("rule 4 multi-gui serialization failed: linuxCount=%d windowsRan=%v overlap=%v events=%v",
			linuxCount.Load(), windowsRan.Load(), windowsSawOverlap.Load(), events)
	}
	_ = out
}

func updateAtomicMax(dst *atomic.Int32, cur int32) {
	for {
		prev := dst.Load()
		if cur <= prev || dst.CompareAndSwap(prev, cur) {
			return
		}
	}
}

func TestDAGCycleDetectionAndCrossPlatformMapping(t *testing.T) {
	t.Parallel()
	cyclic := []dagNode{
		{id: 0, succ: []int{1}, inDeg: 1},
		{id: 1, succ: []int{0}, inDeg: 1},
	}
	if err := validateDAG(cyclic); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got %v", err)
	}

	cases := []struct {
		target    guiTarget
		wantMask  ResourceMask
		wantLocal bool
	}{
		{guiTarget{host: HostLocal}, ResLocalWindow, true},
		{guiTarget{host: HostLocal, offscreen: true}, ResLocalHeavy, true},
		{guiTarget{host: HostLinux}, ResLocalLinuxVM, true},
		{guiTarget{host: HostWindows}, ResLocalWindowsVM, true},
		{guiTarget{host: HostLinux, isRemoteLinux: true}, ResRemoteLinux, false},
	}
	for _, tc := range cases {
		gotMask, gotLocal := guiTargetResource(tc.target)
		if gotMask != tc.wantMask || gotLocal != tc.wantLocal {
			t.Fatalf("guiTargetResource(%+v) = (%d, %v), want (%d, %v)", tc.target, gotMask, gotLocal, tc.wantMask, tc.wantLocal)
		}
	}
}

func TestDAGEvalGUIErrorInGate(t *testing.T) {
	t.Parallel()
	r, out, repo, _ := newDAGTestRunner(t, "AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_BASE=HEAD", "AMBI_TEST_GUI_PATHS=[invalid")
	// Trigger a non-empty diff against base so EvalGUI compiles AMBI_TEST_GUI_PATHS.
	writeFile := func(rel, content string) {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.gitRun(repo, "branch", "base"); err != nil {
		t.Fatal(err)
	}
	r.Config.Settings["AMBI_TEST_BASE"] = "base"
	writeFile("ui/app.go", "package ui\n// touch\n")
	if err := r.gitRun(repo, "add", "ui/app.go"); err != nil {
		t.Fatal(err)
	}
	if err := r.gitRun(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "touch"); err != nil {
		t.Fatal(err)
	}
	if rc := r.RunTier("stage"); rc != 1 {
		t.Fatalf("invalid gui regex rc=%d, want 1\n%s", rc, out.String())
	}
	if !strings.Contains(out.String(), "gui:") {
		t.Fatalf("expected gui error message in output:\n%s", out.String())
	}
}

func TestDAGPrestartInfraFailWaitsUntilGUIGate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(filepath.Join(env.controlDir, "ssh_down"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, out := env.newRunner("AMBI_TEST_STEPS=notify gui-if-touched", "AMBI_TEST_MAX_PARALLEL=3")
	r.ProbeHost = func(Host) (bool, string) { return true, "" }

	sshFailed := filepath.Join(t.TempDir(), "ssh.failed")
	origSSH := r.remoteHooks.sshBin
	wrap := filepath.Join(t.TempDir(), "ssh-fail-marker.sh")
	script := fmt.Sprintf("#!/usr/bin/env bash\n%s \"$@\"\nrc=$?\nif [ \"$rc\" -ne 0 ]; then : > %s; fi\nexit \"$rc\"\n", shellQuote(origSSH), shellQuote(sshFailed))
	if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r.remoteHooks.sshBin = wrap

	var notifyDone atomic.Bool
	var fallbackBeforeNotify atomic.Bool
	var observedSSHFail atomic.Bool
	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "verify-notify.sh" {
			// Wait deterministically for the prestarted remote ssh probe to fail under ssh_down.
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(sshFailed); err == nil {
					observedSSHFail.Store(true)
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			notifyDone.Store(true)
			return 0
		}
		if filepath.Base(argv[0]) == "container-test.sh" {
			if !notifyDone.Load() {
				fallbackBeforeNotify.Store(true)
			}
			return 0
		}
		return 0
	}
	if rc := r.RunTier("stage"); rc != 0 {
		t.Fatalf("rc=%d, want 0\n%s", rc, out.String())
	}
	if !observedSSHFail.Load() {
		t.Fatal("timed out waiting for prestarted remote ssh probe failure")
	}
	if fallbackBeforeNotify.Load() {
		t.Fatal("local colima fallback triggered before notify finished")
	}
}

func TestDAGAllProbesFalseWithLockedExReturnsAttention(t *testing.T) {
	t.Parallel()
	r, out, _, stateDir := newDAGTestRunner(t, "AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_GUI_DARWIN=", "AMBI_TEST_MAX_PARALLEL=3")
	lockPath := filepath.Join(stateDir, "exclusive.lock")
	ex, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "other"}, 0, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Release()
	r.ProbeHost = func(Host) (bool, string) { return false, "unavailable" }
	if rc := r.RunTier("stage"); rc != 2 {
		t.Fatalf("all probes false under LOCK_EX rc=%d, want 2\n%s", rc, out.String())
	}
}

func TestDAGGUIGateEarlyExitsStopRemoteAndReport(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// 1. End-to-end lock_busy after prestart launches during notify: guiGate must
	// stop the running remote unit immediately and write env.txt.
	t.Run("lock_busy", func(t *testing.T) {
		t.Parallel()
		env := newFakeRemoteEnv(t)
		env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
		if err := os.WriteFile(env.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
			t.Fatal(err)
		}
		lockPath := filepath.Join(env.stateDir, "gate.lock")
		var ex *ExclusiveLock
		defer func() {
			if ex != nil {
				ex.Release()
			}
		}()
		r, out := env.newRunner(
			"AMBI_TEST_STEPS=notify gui-if-touched",
			"AMBI_TEST_LOCK_FILE="+lockPath,
			"AMBI_TEST_LOCK_WAIT=0",
			"AMBI_TEST_MAX_PARALLEL=3",
		)
		r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
		r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			if filepath.Base(argv[0]) == "verify-notify.sh" {
				if !waitForStartedUnit(t, env.startedLog, 15*time.Second) {
					t.Error("prestart unit did not launch during notify")
				}
				var err error
				ex, err = AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "holder"}, 0, io.Discard)
				if err != nil {
					t.Errorf("acquire lock after prestart launch: %v", err)
				}
			}
			return 0
		}
		if rc := r.RunTier("stage"); rc != 1 {
			t.Fatalf("lock_busy rc=%d, want 1\n%s", rc, out.String())
		}
		stopped, _ := os.ReadFile(env.stoppedLog)
		if !strings.Contains(string(stopped), "-linux-gui-amd64.service") {
			t.Fatalf("lock_busy did not stop remote unit; stopped=%q", stopped)
		}
		envData, err := os.ReadFile(filepath.Join(latestLogDir(t, env.stateDir), "env.txt"))
		if err != nil || !strings.Contains(string(envData), "remote_linux_class=cancelled") {
			t.Fatalf("lock_busy missing env.txt remote report: err=%v\n%s", err, envData)
		}
	})

	// 2. Direct guiGate early exits for invalid AMBI_TEST_LOCK_WAIT and expired
	// stepCtx.Deadline both stop an active remote unit and write env.txt once.
	for _, tc := range []struct {
		name            string
		lockWait        string
		expiredDeadline bool
		wantLog         string
	}{
		{"invalid_lock_wait", "not-a-dur", false, "AMBI_TEST_LOCK_WAIT"},
		{"expired_deadline", "10m", true, "deadline expired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newFakeRemoteEnv(t)
			if err := os.WriteFile(env.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
				t.Fatal(err)
			}
			r, _ := env.newRunner("AMBI_TEST_LOCK_WAIT=" + tc.lockWait)
			r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
			logDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(logDir, "env.txt"), []byte("# env\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var cs cleanupStack
			task, err := r.newRemoteTask("gate-"+tc.name, env.repo, env.repo, "", logDir, time.Minute, []string{"x11"}, false)
			if err != nil {
				t.Fatal(err)
			}
			task.start(context.Background(), &cs)
			if !waitForStartedUnit(t, env.startedLog, 15*time.Second) {
				t.Fatal("remote unit did not launch before guiGate")
			}

			rootCtx := context.Background()
			schedCtx := rootCtx
			var cancelSched context.CancelFunc
			if tc.expiredDeadline {
				schedCtx, cancelSched = context.WithDeadline(rootCtx, time.Now().Add(-time.Second))
				defer cancelSched()
			}
			st := &guiRunState{
				stepName: "gui-if-touched",
				remote:   task,
			}
			for i := range st.targetSlots {
				st.targetSlots[i].nodeID = -1
			}
			st.targetSlots[0] = guiTargetSlot{nodeID: 1, osName: "darwin", spec: guiTarget{osName: "darwin", host: HostLocal, cmd: []string{"echo", "ok"}}}
			sched := &dagScheduler{
				runner:      r,
				env:         stepRunEnv{logDir: logDir, cleanups: &cs},
				rootCtx:     rootCtx,
				schedCtx:    schedCtx,
				stepTimeout: time.Minute,
				graph: &dagGraph{
					nodes:     []dagNode{{id: 0, kind: nodeGUIGate, stepIdx: 0, stepName: "gui-if-touched"}},
					guiStates: map[int]*guiRunState{0: st},
				},
			}
			sched.execGUIGateNode(&sched.graph.nodes[0])
			if !st.gateFailed || st.gateRC != 1 || !st.remoteReportWritten {
				t.Fatalf("%s unexpected gate state: failed=%v rc=%d reported=%v log=%q", tc.name, st.gateFailed, st.gateRC, st.remoteReportWritten, st.gateLog.String())
			}
			if tc.wantLog != "" && !strings.Contains(st.gateLog.String(), tc.wantLog) {
				t.Fatalf("%s gate log missing %q: %q", tc.name, tc.wantLog, st.gateLog.String())
			}
			if st.cancelStep != nil {
				st.cancelStep()
			}
			stopped, _ := os.ReadFile(env.stoppedLog)
			if !strings.Contains(string(stopped), "-linux-gui-amd64.service") {
				t.Fatalf("%s did not stop remote unit; stopped=%q", tc.name, stopped)
			}
			envData, err := os.ReadFile(filepath.Join(logDir, "env.txt"))
			if err != nil || !strings.Contains(string(envData), "remote_linux_class=cancelled") {
				t.Fatalf("%s missing env.txt remote report: err=%v\n%s", tc.name, err, envData)
			}
		})
	}
}

func TestDAGGUITargetFailureKeepGoing0WaitsSiblings(t *testing.T) {
	t.Parallel()
	r, out, _, _ := newDAGTestRunner(t, "AMBI_TEST_STEPS=gui notify", "AMBI_TEST_KEEP_GOING=0", "AMBI_TEST_MAX_PARALLEL=3")
	r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }

	windowsFailed := make(chan struct{})
	releaseDarwin := make(chan struct{})
	var darwinCompleted, notifyCalled atomic.Bool
	r.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "vm-test.sh" {
			fmt.Fprintln(w, "windows boom")
			close(windowsFailed)
			return 1
		}
		if argv[0] == "echo" {
			<-windowsFailed
			<-releaseDarwin
			darwinCompleted.Store(true)
			fmt.Fprintln(w, "darwin finished")
			return 0
		}
		if filepath.Base(argv[0]) == "verify-notify.sh" {
			notifyCalled.Store(true)
			return 0
		}
		return 0
	}
	done := make(chan int, 1)
	go func() { done <- r.RunTier("stage") }()
	select {
	case <-windowsFailed:
	case <-time.After(5 * time.Second):
		t.Fatal("windows target did not fail")
	}
	if notifyCalled.Load() {
		close(releaseDarwin)
		<-done
		t.Fatal("notify started before guiJoin completed")
	}
	close(releaseDarwin)
	if rc := <-done; rc != 1 {
		t.Fatalf("rc=%d, want 1\n%s", rc, out.String())
	}
	if !darwinCompleted.Load() {
		t.Fatal("expected darwin sibling to complete before guiJoin aborted tier")
	}
	if notifyCalled.Load() {
		t.Fatal("expected notify to be blocked after gui failed with KEEP_GOING=0")
	}
	if !strings.Contains(out.String(), "darwin finished") || !strings.Contains(out.String(), "windows boom") {
		t.Fatalf("expected joined gui log output:\n%s", out.String())
	}
}

func TestDAGPrestartAbortNilSafe(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	env.commitFile("internal/layout/tree.go", "package layout\n")
	env.commitFile("ui/m_test.go", "//go:build ambi_metrics\npackage ui\nimport \"testing\"\nfunc TestM(t *testing.T){}\n")
	env.commitFile("internal/gpu/m_test.go", "//go:build ambi_metrics\npackage gpu\nimport \"testing\"\nfunc TestM(t *testing.T){}\n")
	if err := os.WriteFile(env.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ := env.newRunner("AMBI_TEST_STEPS=notify gui-if-touched", "AMBI_TEST_KEEP_GOING=0", "AMBI_TEST_MAX_PARALLEL=3")
	r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "verify-notify.sh" {
			waitForStartedUnit(t, env.startedLog, 15*time.Second)
			return 1
		}
		return 0
	}
	if rc := r.RunTier("stage"); rc != 1 {
		t.Fatalf("rc=%d, want 1", rc)
	}
	envData, err := os.ReadFile(filepath.Join(latestLogDir(t, env.stateDir), "env.txt"))
	if err != nil || !strings.Contains(string(envData), "# remote-linux (gui-if-touched)") || !strings.Contains(string(envData), "remote_linux_class=cancelled") {
		t.Fatalf("expected env.txt remote abort report with step label: err=%v\n%s", err, envData)
	}
}

func TestDAGGUIStepTimeoutAndJoinOrder(t *testing.T) {
	t.Parallel()
	// 1. Step timeout diagnostic written by guiJoin before cancelStep().
	r, out, _, _ := newDAGTestRunner(t, "AMBI_TEST_STEPS=gui", "AMBI_TEST_STEP_TIMEOUT=80ms", "AMBI_TEST_MAX_PARALLEL=3")
	r.ProbeHost = func(h Host) (bool, string) { return h == HostLocal, "" }
	r.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		time.Sleep(180 * time.Millisecond)
		return 0
	}
	if rc := r.RunTier("stage"); rc != 1 {
		t.Fatalf("gui timeout rc=%d, want 1\n%s", rc, out.String())
	}
	if !strings.Contains(out.String(), "timed out after 80ms") {
		t.Fatalf("missing timeout diagnostic in gui output:\n%s", out.String())
	}

	// 2. Dual-arch + darwin + windows join strictly in darwin/linux/linux-arm64/windows order.
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		return
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/nativedeps/manifest.go", "package nativedeps\n")
	r2, out2 := env.newRunner(
		"AMBI_TEST_STEPS=gui-if-touched",
		"AMBI_TEST_MAX_PARALLEL=4",
		"AMBI_TEST_GUI_DARWIN=echo darwin",
		"AMBI_TEST_GUI_WINDOWS=scripts/windows/vm-test.sh ./e2e",
	)
	r2.hostMemBytes = func() uint64 { return 32 << 30 }
	r2.ProbeHost = func(Host) (bool, string) { return true, "" }
	r2.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		fmt.Fprintf(w, "ran %s\n", filepath.Base(argv[0]))
		return 0
	}
	if rc := r2.RunTier("stage"); rc != 0 {
		t.Fatalf("4-way gui join rc=%d, want 0\n%s", rc, out2.String())
	}
	s := out2.String()
	iD := strings.Index(s, "=== gui (darwin)")
	iL := strings.Index(s, "=== gui (linux)")
	iA := strings.Index(s, "=== gui (linux-arm64)")
	iW := strings.Index(s, "=== gui (windows)")
	if !(iD >= 0 && iD < iL && iL < iA && iA < iW) {
		t.Fatalf("unexpected 4-segment join order:\n%s", s)
	}
}

func TestDAGBufferedReplayNoInterleaveAndCancel(t *testing.T) {
	t.Parallel()
	// 1. >128 KiB concurrent output from layoutcheck and fuzz replays without interleaving.
	r, out, _, _ := newDAGTestRunner(t, "AMBI_TEST_STEPS=layoutcheck fuzz", "AMBI_TEST_MAX_PARALLEL=2")
	const linesPerStep = 2400 // > 128 KiB each
	payload := func(tag string) string {
		var b strings.Builder
		for i := range linesPerStep {
			fmt.Fprintf(&b, "%s-line-%04d-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n", tag, i)
		}
		return b.String()
	}
	layoutPayload := payload("LAYOUT")
	fuzzPayload := payload("FUZZ")
	bothEntered := make(chan struct{})
	var enteredCount atomic.Int32
	r.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		isLayout := slices.Contains(argv, "./internal/layout")
		isFuzz := slices.Contains(argv, "./ui") && slices.Contains(argv, "-v")
		if !isLayout && !isFuzz {
			return 0
		}
		if enteredCount.Add(1) == 2 {
			close(bothEntered)
		}
		<-bothEntered
		if isLayout {
			_, _ = io.WriteString(w, layoutPayload)
		} else {
			_, _ = io.WriteString(w, fuzzPayload)
		}
		return 0
	}
	if rc := r.RunTier("stage"); rc != 0 {
		t.Fatalf("buffered replay rc=%d, want 0", rc)
	}
	s := out.String()
	iLayout := strings.Index(s, "=== layoutcheck\n")
	iFuzz := strings.Index(s, "=== fuzz\n")
	if iLayout < 0 || iFuzz < 0 {
		t.Fatalf("missing step replay headers in output")
	}
	if !strings.Contains(s[iLayout:], layoutPayload) || !strings.Contains(s[iFuzz:], fuzzPayload) {
		t.Fatalf("buffered >128KiB payloads interleaved or truncated")
	}

	// 2. replayStepLog aborts between 32 KiB chunks when rootCtx is cancelled.
	tmp := filepath.Join(t.TempDir(), "big.log")
	if err := os.WriteFile(tmp, bytes.Repeat([]byte("A"), 160*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cw := &cancelAfterFirstChunkWriter{cancel: cancel}
	lw := &lockedWriter{w: cw}
	replayStepLog(lw, ctx, "big", tmp)
	if cw.n >= 160*1024 {
		t.Fatalf("expected replayStepLog to stop on cancel, wrote %d bytes", cw.n)
	}
}

type cancelAfterFirstChunkWriter struct {
	cancel context.CancelFunc
	n      int
	chunks int
}

func (w *cancelAfterFirstChunkWriter) Write(p []byte) (int, error) {
	w.n += len(p)
	if len(p) >= streamCopyBufSize {
		w.chunks++
		if w.chunks == 1 {
			w.cancel()
		}
	}
	return len(p), nil
}

func TestDAGDailySparseNotRunAndBenchFailure(t *testing.T) {
	t.Parallel()
	// 1. Direct verification of canceledByAbort snapshot: when schedCtx is cancelled
	// while rootCtx is still live, runStepWithLogMode reports canceledByAbort=true
	// and suppresses buffered terminal replay.
	rCancel, outCancel, _, _ := newDAGTestRunner(t)
	rootCtx := context.Background()
	schedCtx, cancelSched := context.WithCancel(rootCtx)
	rCancel.ExecStep = func(_ string, _ []string, w io.Writer, _ []string) int {
		fmt.Fprintln(w, "SHOULD_NOT_REPLAY")
		cancelSched()
		return 1
	}
	stepCtx := &stepContext{
		ctx:      schedCtx,
		session:  "abort-snap",
		tier:     TierDaily,
		workDir:  rCancel.RepoDir,
		logDir:   t.TempDir(),
		cleanups: &cleanupStack{},
	}
	lw := &lockedWriter{w: outCancel}
	_, _, aborted := rCancel.runStepWithLogMode(rootCtx, schedCtx, time.Minute, "fuzz-explore", stepCtx, stepCtx.logDir, stepCtx.cleanups, outputBuffered, lw)
	if !aborted {
		t.Fatal("expected canceledByAbort=true when schedCtx canceled while rootCtx live")
	}
	if strings.Contains(outCancel.String(), "SHOULD_NOT_REPLAY") {
		t.Fatalf("aborted buffered step must not replay to stdout:\n%s", outCancel.String())
	}

	// 1b. Concurrent success (rc=0) with schedCtx cancelled is NOT masked as canceledByAbort,
	// and real step timeout takes precedence over concurrent schedCtx cancellation.
	rKeepOK, outKeepOK, _, _ := newDAGTestRunner(t)
	sCtxOK, cancelOK := context.WithCancel(context.Background())
	rKeepOK.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		cancelOK()
		return 0
	}
	scOK := &stepContext{ctx: sCtxOK, session: "ok-snap", tier: TierDaily, workDir: rKeepOK.RepoDir, logDir: t.TempDir(), cleanups: &cleanupStack{}}
	if rcOK, _, abOK := rKeepOK.runStepWithLogMode(context.Background(), sCtxOK, time.Minute, "fuzz-explore", scOK, scOK.logDir, scOK.cleanups, outputBuffered, &lockedWriter{w: outKeepOK}); rcOK != 0 || abOK {
		t.Fatalf("rc=0 concurrent abort = (rc=%d, aborted=%v), want (0, false)", rcOK, abOK)
	}
	var outAtt bytes.Buffer
	sCtxAtt, cancelAtt := context.WithCancel(context.Background())
	rKeepOK.ExecStep = func(_ string, _ []string, w io.Writer, _ []string) int {
		fmt.Fprintln(w, "ATTENTION_REPLAY")
		cancelAtt()
		return 2
	}
	scAtt := &stepContext{ctx: sCtxAtt, session: "att-snap", tier: TierDaily, workDir: rKeepOK.RepoDir, logDir: t.TempDir(), cleanups: &cleanupStack{}}
	if rcAtt, _, abAtt := rKeepOK.runStepWithLogMode(context.Background(), sCtxAtt, time.Minute, "fuzz-explore", scAtt, scAtt.logDir, scAtt.cleanups, outputBuffered, &lockedWriter{w: &outAtt}); rcAtt != 2 || abAtt || !strings.Contains(outAtt.String(), "ATTENTION_REPLAY") {
		t.Fatalf("rc=2 concurrent abort = (rc=%d, aborted=%v, out=%q), want (2, false, with replay)", rcAtt, abAtt, outAtt.String())
	}
	sCtxTO, cancelTO := context.WithCancel(context.Background())
	defer cancelTO()
	scTO := &stepContext{ctx: sCtxTO, session: "to-snap", tier: TierDaily, workDir: rKeepOK.RepoDir, logDir: t.TempDir(), cleanups: &cleanupStack{}}
	rKeepOK.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		// Wait until step timeout fires, then a concurrent sibling triggers schedCtx cancel.
		<-scTO.ctx.Done()
		cancelTO()
		return 1
	}
	if rcTO, noteTO, abTO := rKeepOK.runStepWithLogMode(context.Background(), sCtxTO, 20*time.Millisecond, "fuzz-explore", scTO, scTO.logDir, scTO.cleanups, outputBuffered, &lockedWriter{w: outKeepOK}); rcTO != 1 || abTO || !strings.Contains(noteTO, "timed out") {
		t.Fatalf("timeout+abort = (rc=%d, note=%q, aborted=%v), want (1, timed out, false)", rcTO, noteTO, abTO)
	}

	// 1c. guiJoin never retroactively marks a finished GUI step as canceledByAbort.
	schedCancelCtx, cancelSchedJoin := context.WithCancel(context.Background())
	cancelSchedJoin()
	stJoin := &guiRunState{stepName: "gui", gateRC: 0, startTime: time.Now()}
	for i := range stJoin.targetSlots {
		stJoin.targetSlots[i].nodeID = -1
	}
	var joinBuf bytes.Buffer
	joinSched := &dagScheduler{
		runner:       rKeepOK,
		env:          stepRunEnv{logDir: t.TempDir(), cleanups: &cleanupStack{}},
		rootCtx:      context.Background(),
		schedCtx:     schedCancelCtx,
		lockedStdout: &lockedWriter{w: &joinBuf},
		graph: &dagGraph{
			nodes:     []dagNode{{id: 0, kind: nodeGUIJoin, stepIdx: 0, stepName: "gui", isTopLevel: true}},
			guiStates: map[int]*guiRunState{0: stJoin},
		},
	}
	if jd := joinSched.execGUIJoinNode(&joinSched.graph.nodes[0]); jd.canceledByAbort {
		t.Fatal("execGUIJoinNode must not set canceledByAbort=true")
	}

	// 2. Concurrent sibling that finished normally (code=0) before layoutcheck failed
	// under KEEP_GOING=0 is preserved as fuzz-explore=0 while bench is bench=not-run.
	r, out, repo, stateDir := newDAGTestRunner(t, "AMBI_TEST_KEEP_GOING=0", "AMBI_TEST_MAX_PARALLEL=3")
	for rel, content := range map[string]string{
		"internal/layout/tree.go": "package layout\n",
		"ui/m_test.go":            "//go:build ambi_metrics\npackage ui\nimport \"testing\"\nfunc TestM(t *testing.T){}\n",
		"internal/gpu/m_test.go":  "//go:build ambi_metrics\npackage gpu\nimport \"testing\"\nfunc TestM(t *testing.T){}\n",
	} {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.gitRun(repo, "add", "."); err != nil {
		t.Fatal(err)
	}
	if err := r.gitRun(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "add metrics stubs"); err != nil {
		t.Fatal(err)
	}
	fuzzFinished := make(chan struct{})
	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		switch {
		case slices.Contains(argv, "./internal/layout"):
			<-fuzzFinished
			return 1
		case slices.Contains(argv, "./ui") && slices.Contains(argv, "-v"):
			defer close(fuzzFinished)
			return 0
		}
		return 0
	}
	if rc := r.RunTier("daily"); rc != 1 {
		t.Fatalf("daily abort rc=%d, want 1\n%s", rc, out.String())
	}
	last, ok, err := ReadLastResult(stateDir)
	if err != nil || !ok {
		t.Fatalf("read last-result failed: ok=%v err=%v", ok, err)
	}
	if !strings.Contains(last.Steps, "fuzz-explore=0") || !strings.Contains(last.Steps, "bench=not-run") {
		t.Fatalf("expected fuzz-explore=0 and bench=not-run in %q", last.Steps)
	}

	// 3. Direct sparse recordDaily check: middle hole marked not-run, ShouldAdvanceLastPass false.
	stateDir2 := t.TempDir()
	r2, _, repo2, _ := newDAGTestRunner(t)
	r2.StateDir = stateDir2
	steps := []string{"race", "metrics", "layoutcheck", "notify", "fuzz-explore", "bench"}
	ran := []bool{true, true, true, true, false, true}
	results := []StepResult{
		{Name: "race", Code: 0, Label: "pass"},
		{Name: "metrics", Code: 0, Label: "pass"},
		{Name: "layoutcheck", Code: 1, Label: "fail"},
		{Name: "notify", Code: 0, Label: "pass"},
		{},
		{Name: "bench", Code: 0, Label: "pass"},
	}
	r2.recordDaily(1, steps, ran, results, "rev-sparse", t.TempDir())
	last2, ok, _ := ReadLastResult(stateDir2)
	if !ok || !strings.Contains(last2.Steps, "fuzz-explore=not-run") || !strings.Contains(last2.Steps, "bench=0") {
		t.Fatalf("sparse last-result unexpected: %+v", last2)
	}
	if _, hasLP, _ := ReadStateLine(stateDir2, "last-pass"); hasLP {
		t.Fatalf("sparse daily must not advance last-pass")
	}

	// 4. Bench-only failure across full daily run still advances last-pass.
	r2.recordDaily(1, steps, []bool{true, true, true, true, true, true}, []StepResult{
		{Name: "race", Code: 0, Label: "pass"},
		{Name: "metrics", Code: 0, Label: "pass"},
		{Name: "layoutcheck", Code: 0, Label: "pass"},
		{Name: "notify", Code: 0, Label: "pass"},
		{Name: "fuzz-explore", Code: 0, Label: "pass"},
		{Name: "bench", Code: 1, Label: "fail"},
	}, "rev-bench-fail", repo2)
	if lp, ok, _ := ReadStateLine(stateDir2, "last-pass"); !ok || lp != "rev-bench-fail" {
		t.Fatalf("bench-only failure should advance last-pass, got (%q, %v)", lp, ok)
	}
}

func TestDAGRunDoneBlocksWorktreeTeardownOnSignal(t *testing.T) {
	t.Parallel()
	r, _, _, _ := newDAGTestRunner(t, "AMBI_TEST_STEPS=layoutcheck fuzz", "AMBI_TEST_MAX_PARALLEL=2")
	var cleanups cleanupStack
	var mu sync.Mutex
	var order []string
	workerStarted := make(chan struct{})
	releaseWorker := make(chan struct{})
	cleanups.push(func() {
		mu.Lock()
		order = append(order, "worktree-removed")
		mu.Unlock()
	})

	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if slices.Contains(argv, "./internal/layout") {
			close(workerStarted)
			<-releaseWorker
			mu.Lock()
			order = append(order, "worker-exited")
			mu.Unlock()
		}
		return 0
	}

	rootCtx, cancelRoot := context.WithCancel(context.Background())
	env := stepRunEnv{
		tier:     TierStage,
		workDir:  r.RepoDir,
		logDir:   t.TempDir(),
		cleanups: &cleanups,
		hostMem:  32 << 30,
	}
	dagDone := make(chan struct{})
	go func() {
		defer close(dagDone)
		_, _, _, err := r.runTierDAG(rootCtx, time.Minute, []string{"layoutcheck", "fuzz"}, env, true, 2)
		if err != nil {
			t.Errorf("runTierDAG err: %v", err)
		}
	}()

	<-workerStarted
	drainEntered := make(chan struct{})
	cleanups.push(func() {
		close(drainEntered)
	})
	drainDone := make(chan struct{})
	go func() {
		cleanups.beginDrain()
		cancelRoot()
		cleanups.runAll()
		close(drainDone)
	}()
	<-drainEntered
	select {
	case <-drainDone:
		t.Fatal("worktree teardown ran before worker exited")
	default:
	}
	close(releaseWorker)
	<-drainDone
	<-dagDone

	if !slices.Equal(order, []string{"worker-exited", "worktree-removed"}) {
		t.Fatalf("expected worker exit before worktree removal, got %v", order)
	}
}

func TestConfigMaxParallelAndDailyPlan(t *testing.T) {
	t.Parallel()
	if got := autoMaxParallel(4); got != 2 {
		t.Fatalf("autoMaxParallel(4)=%d, want 2", got)
	}
	if got := autoMaxParallel(8); got != 3 {
		t.Fatalf("autoMaxParallel(8)=%d, want 3", got)
	}
	if got := autoMaxParallel(12); got != 4 {
		t.Fatalf("autoMaxParallel(12)=%d, want 4", got)
	}
	if got, err := resolveMaxParallel("   ", 8); err != nil || got != 3 {
		t.Fatalf("whitespace max parallel = (%d, %v), want (3, nil)", got, err)
	}
	for _, bad := range []string{"0", "-1", "abc", "2.5", "+2"} {
		if _, err := resolveMaxParallel(bad, 8); err == nil {
			t.Fatalf("expected resolveMaxParallel(%q) error", bad)
		}
	}

	// LoadConfig end-to-end: reject invalid AMBI_TEST_MAX_PARALLEL and fall back
	// whitespace-only env value to local config (normalized without spaces).
	cfgDir := t.TempDir()
	confPath := filepath.Join(cfgDir, "test.conf")
	if err := os.WriteFile(confPath, []byte("AMBI_TEST_MAX_PARALLEL= 3 \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	baseCfgEnv := []string{
		"HOME=" + cfgDir,
		"AMBI_TEST_LOCAL_CONFIG=" + confPath,
		"AMBI_TEST_STATE_DIR=" + cfgDir,
	}
	if cfg, err := LoadConfig(DefaultManifest(), append(slices.Clone(baseCfgEnv), "AMBI_TEST_MAX_PARALLEL=   ")); err != nil || cfg.Get("AMBI_TEST_MAX_PARALLEL") != "3" {
		t.Fatalf("whitespace env max parallel = (%q, %v), want (\"3\", nil)", cfg.Get("AMBI_TEST_MAX_PARALLEL"), err)
	}
	if _, err := LoadConfig(DefaultManifest(), append(slices.Clone(baseCfgEnv), "AMBI_TEST_MAX_PARALLEL=0")); err == nil {
		t.Fatal("expected LoadConfig to reject AMBI_TEST_MAX_PARALLEL=0")
	}

	// dailyPlan ignores AMBI_TEST_MAX_PARALLEL.
	r1, _, _, _ := newDAGTestRunner(t, "AMBI_TEST_MAX_PARALLEL=1")
	r2, _, _, _ := newDAGTestRunner(t, "AMBI_TEST_MAX_PARALLEL=4")
	if r1.dailyPlan() != r2.dailyPlan() {
		t.Fatalf("dailyPlan changed with AMBI_TEST_MAX_PARALLEL: %+v vs %+v", r1.dailyPlan(), r2.dailyPlan())
	}

	// AMBI_TEST_MAX_PARALLEL=1 disables remote prestart (zero SSH calls during notify).
	if runtime.GOOS != "windows" && runtime.GOOS != "js" {
		env := newFakeRemoteEnv(t)
		env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
		sshCalls := filepath.Join(t.TempDir(), "ssh-calls.log")
		rSerial, outSerial := env.newRunner("AMBI_TEST_STEPS=notify gui-if-touched", "AMBI_TEST_MAX_PARALLEL=1")
		rSerial.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
		wrap := filepath.Join(t.TempDir(), "ssh-count.sh")
		script := fmt.Sprintf("#!/usr/bin/env bash\necho call >> %s\nexec %s \"$@\"\n", shellQuote(sshCalls), shellQuote(rSerial.remoteHooks.sshBin))
		if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		rSerial.remoteHooks.sshBin = wrap
		rSerial.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			if filepath.Base(argv[0]) == "verify-notify.sh" {
				if data, err := os.ReadFile(sshCalls); err == nil && len(bytes.TrimSpace(data)) > 0 {
					t.Errorf("AMBI_TEST_MAX_PARALLEL=1 invoked SSH during notify: %s", data)
				}
			}
			return 0
		}
		if rc := rSerial.RunTier("stage"); rc != 0 {
			t.Fatalf("serial rc=%d, want 0\n%s", rc, outSerial.String())
		}
	}

	// list -json must not expose StepSpec.Resources.
	var listBuf bytes.Buffer
	if rc := runCLI([]string{"list", "-json"}, []string{"HOME=" + t.TempDir()}, t.TempDir(), &listBuf, &listBuf); rc != 0 {
		t.Fatalf("list -json rc=%d: %s", rc, listBuf.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(listBuf.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	stepsJSON, _ := parsed["steps"].([]any)
	for _, raw := range stepsJSON {
		if m, ok := raw.(map[string]any); ok {
			if _, leaked := m["resources"]; leaked {
				t.Fatalf("StepSpec.Resources leaked into list -json: %v", m)
			}
		}
	}
}

func TestConfigGPUTestTimeoutAndRemoteForwarding(t *testing.T) {
	t.Parallel()
	if !strings.Contains(DefaultKeepEnv, "AMBI_GPU_TEST_TIMEOUT") {
		t.Fatalf("DefaultKeepEnv missing AMBI_GPU_TEST_TIMEOUT: %q", DefaultKeepEnv)
	}
	dir := t.TempDir()
	baseEnv := []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_STATE_DIR=" + dir,
	}

	// Invalid values rejected when retained in AMBI_TEST_KEEP_ENV.
	for _, bad := range []string{"   ", " 10m ", "0s", "-1s", "1201s", "21m", "bad"} {
		env := append(slices.Clone(baseEnv), "AMBI_GPU_TEST_TIMEOUT="+bad)
		if _, err := LoadConfig(DefaultManifest(), env); err == nil {
			t.Fatalf("expected LoadConfig to reject AMBI_GPU_TEST_TIMEOUT=%q", bad)
		}
	}
	// Unset, empty, or removed from KEEP_ENV allowed.
	if _, err := LoadConfig(DefaultManifest(), baseEnv); err != nil {
		t.Fatalf("unset AMBI_GPU_TEST_TIMEOUT rejected: %v", err)
	}
	if _, err := LoadConfig(DefaultManifest(), append(slices.Clone(baseEnv), "AMBI_GPU_TEST_TIMEOUT=")); err != nil {
		t.Fatalf("empty AMBI_GPU_TEST_TIMEOUT rejected: %v", err)
	}
	noKeep := append(slices.Clone(baseEnv), "AMBI_TEST_KEEP_ENV=AMBI_CHECK_JOBS", "AMBI_GPU_TEST_TIMEOUT=bad")
	if _, err := LoadConfig(DefaultManifest(), noKeep); err != nil {
		t.Fatalf("removed-from-KEEP_ENV AMBI_GPU_TEST_TIMEOUT rejected: %v", err)
	}

	// Direct call to formatRemoteReproduceLines omits invalid timeout.
	badCfg := &Config{CleanEnv: []string{"AMBI_GPU_TEST_TIMEOUT=bad"}}
	badTask := &remoteTask{
		runner: &Runner{Config: badCfg},
		cfg:    remoteLinuxConfig{Host: "ci-box", Root: "/var/lib/ambi-ci"},
		groups: []string{"gpu"},
	}
	if repro := formatRemoteReproduceLines(badTask); strings.Contains(repro, "AMBI_GPU_TEST_TIMEOUT") {
		t.Fatalf("invalid timeout leaked into reproduce lines:\n%s", repro)
	}

	// Valid timeout forwarded to both remote & local reproduce lines and startRemoteUnit script.
	goodCfg, err := LoadConfig(DefaultManifest(), append(slices.Clone(baseEnv), "AMBI_GPU_TEST_TIMEOUT=10m"))
	if err != nil {
		t.Fatal(err)
	}
	goodTask := &remoteTask{
		runner: &Runner{Config: goodCfg},
		cfg:    remoteLinuxConfig{Host: "ci-box", Root: "/var/lib/ambi-ci"},
		groups: []string{"gpu"},
	}
	repro := formatRemoteReproduceLines(goodTask)
	if strings.Count(repro, "AMBI_GPU_TEST_TIMEOUT=") != 2 ||
		!strings.Contains(repro, "10m0s") ||
		!strings.Contains(repro, "env AMBI_GPU_TEST_TIMEOUT='10m0s' scripts/linux/container-test.sh gpu") {
		t.Fatalf("expected AMBI_GPU_TEST_TIMEOUT in both remote and local reproduce lines:\n%s", repro)
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "js" {
		env := newFakeRemoteEnv(t)
		env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
		capture := filepath.Join(t.TempDir(), "ssh-stdin.log")
		rCap, outCap := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_GPU_TEST_TIMEOUT=10m")
		rCap.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
		wrap := filepath.Join(t.TempDir(), "ssh-wrap.sh")
		script := fmt.Sprintf("#!/usr/bin/env bash\ntee -a %s | %s \"$@\"\n", shellQuote(capture), shellQuote(rCap.remoteHooks.sshBin))
		if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		rCap.remoteHooks.sshBin = wrap
		if rc := rCap.RunTier("stage"); rc != 0 {
			t.Fatalf("gpu timeout remote run rc=%d, want 0\n%s", rc, outCap.String())
		}
		data, _ := os.ReadFile(capture)
		if !strings.Contains(string(data), `AMBI_GPU_TEST_TIMEOUT='\''10m0s'\''`) {
			t.Fatalf("startRemoteUnit did not forward AMBI_GPU_TEST_TIMEOUT='10m0s'; captured len=%d", len(data))
		}
	}
}

func TestDAGSignalHoldsSharedLockUntilRemoteStops(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh and flock")
	}
	// Run "notify gui-if-touched" so prestarted remote registers its cleanup BELOW LOCK_SH.
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(env.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(env.stateDir, "sig.lock")
	r, _ := env.newRunner(
		"AMBI_TEST_STEPS=notify gui-if-touched",
		"AMBI_TEST_LOCK_FILE="+lockPath,
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_GUI_DARWIN=echo darwin",
		"AMBI_TEST_GUI_WINDOWS=",
	)
	r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }

	stopEntered := filepath.Join(t.TempDir(), "stop.entered")
	allowStop := filepath.Join(t.TempDir(), "stop.allow")
	origSSH := r.remoteHooks.sshBin
	wrap := filepath.Join(t.TempDir(), "ssh-block-stop.sh")
	script := fmt.Sprintf(`#!/usr/bin/env bash
if [[ "$*" == *"bash -s"* ]]; then
  body=$(cat)
  if [[ "$body" == *"systemctl"* && "$body" == *" stop "* ]]; then
    : > %s
    while [ ! -f %s ]; do sleep 0.02; done
  fi
  printf '%%s' "$body" | %s "$@"
  exit $?
fi
exec %s "$@"
`, shellQuote(stopEntered), shellQuote(allowStop), shellQuote(origSSH), shellQuote(origSSH))
	if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r.remoteHooks.sshBin = wrap

	localTargetEntered := make(chan struct{})
	releaseLocalTarget := make(chan struct{})
	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "verify-notify.sh" {
			if !waitForStartedUnit(t, env.startedLog, 15*time.Second) {
				t.Error("prestart remote unit did not launch during notify")
			}
			return 0
		}
		if argv[0] == "echo" {
			close(localTargetEntered)
			<-releaseLocalTarget
			return 0
		}
		return 0
	}

	var cleanups cleanupStack
	rootCtx, cancelRoot := context.WithCancel(context.Background())
	runEnv := stepRunEnv{
		tier:     TierStage,
		workDir:  env.repo,
		logDir:   t.TempDir(),
		hasBase:  true,
		changed:  []string{"internal/platform/x11/win_linux.go", "internal/platform/darwin/win_darwin.go"},
		cleanups: &cleanups,
		hostMem:  32 << 30,
	}
	sched, err := r.newDAGScheduler(rootCtx, time.Minute, []string{"notify", "gui-if-touched"}, runEnv, true, 3)
	if err != nil {
		t.Fatal(err)
	}
	dagDone := make(chan struct{})
	go func() {
		defer close(dagDone)
		sched.run()
	}()
	// Local target running proves guiGate already acquired LOCK_SH above prestart remote cleanup.
	select {
	case <-localTargetEntered:
	case <-time.After(15 * time.Second):
		cancelRoot()
		close(releaseLocalTarget)
		<-dagDone
		t.Fatal("local gui target never entered after prestart")
	}

	drainDone := make(chan struct{})
	go func() {
		cleanups.beginDrain()
		cancelRoot()
		cleanups.runAll()
		close(drainDone)
	}()
	close(releaseLocalTarget)

	deadline := time.Now().Add(10 * time.Second)
	entered := false
	for time.Now().Before(deadline) {
		if _, err := os.Stat(stopEntered); err == nil {
			entered = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !entered {
		_ = os.WriteFile(allowStop, []byte("1"), 0o644)
		<-drainDone
		<-dagDone
		t.Fatal("remote stop never entered during signal drain")
	}

	// LOCK_EX must remain blocked while prestarted remote stopAndWait is still running.
	if ex, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "probe"}, 0, io.Discard); err == nil {
		ex.Release()
		_ = os.WriteFile(allowStop, []byte("1"), 0o644)
		<-drainDone
		<-dagDone
		t.Fatal("LOCK_SH was released before prestarted remote stopAndWait completed")
	}

	_ = os.WriteFile(allowStop, []byte("1"), 0o644)
	<-drainDone
	<-dagDone

	ex, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "after"}, 0, io.Discard)
	if err != nil {
		t.Fatalf("LOCK_EX after signal drain failed: %v", err)
	}
	ex.Release()
}

func TestDAGSignalHoldsSharedLockDuringContainerCleanup(t *testing.T) {
	t.Parallel()
	lockPath := filepath.Join(t.TempDir(), "ctr.lock")
	r, _, _, _ := newDAGTestRunner(
		t,
		"AMBI_TEST_STEPS=gui",
		"AMBI_TEST_LOCK_FILE="+lockPath,
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_GUI_DARWIN=",
		"AMBI_TEST_GUI_WINDOWS=",
	)
	r.ProbeHost = func(h Host) (bool, string) { return h == HostLinux, "" }
	targetEntered := make(chan struct{})
	releaseTarget := make(chan struct{})
	rmEntered := make(chan struct{})
	allowRM := make(chan struct{})
	r.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		close(targetEntered)
		<-releaseTarget
		return 0
	}
	r.docker = func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "ps" {
			return []byte("ctr-1\n"), nil
		}
		if len(args) > 0 && args[0] == "rm" {
			close(rmEntered)
			<-allowRM
		}
		return nil, nil
	}

	var cleanups cleanupStack
	rootCtx, cancelRoot := context.WithCancel(context.Background())
	env := stepRunEnv{tier: TierStage, workDir: r.RepoDir, logDir: t.TempDir(), cleanups: &cleanups, hostMem: 32 << 30}
	sched, err := r.newDAGScheduler(rootCtx, time.Minute, []string{"gui"}, env, true, 2)
	if err != nil {
		t.Fatal(err)
	}
	dagDone := make(chan struct{})
	go func() {
		defer close(dagDone)
		sched.run()
	}()
	<-targetEntered

	// Enter draining and cancel rootCtx synchronously before launching runAll()
	// so container cleanup deterministically executes via onSignal (never onNormal).
	cleanups.beginDrain()
	cancelRoot()
	drainDone := make(chan struct{})
	go func() {
		cleanups.runAll()
		close(drainDone)
	}()
	close(releaseTarget)
	<-rmEntered
	<-dagDone

	if ex, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "probe"}, 0, io.Discard); err == nil {
		ex.Release()
		close(allowRM)
		<-drainDone
		t.Fatal("LOCK_SH released before container cleanup finished")
	}
	close(allowRM)
	<-drainDone

	ex, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "after"}, 0, io.Discard)
	if err != nil {
		t.Fatalf("LOCK_EX after container cleanup drain failed: %v", err)
	}
	ex.Release()
}

func TestDAGGUIJoinYieldsLockWhenDraining(t *testing.T) {
	t.Parallel()
	lockPath := filepath.Join(t.TempDir(), "drain-join.lock")
	r, _, _, _ := newDAGTestRunner(t, "AMBI_TEST_LOCK_FILE="+lockPath, "AMBI_TEST_LOCK_WAIT=0")
	var cleanups cleanupStack
	releaseLock, ok := r.acquireGUISharedLockRaw(context.Background(), &bytes.Buffer{})
	if !ok {
		t.Fatal("expected shared lock")
	}
	st := &guiRunState{stepName: "gui", startTime: time.Now(), releaseGateLock: releaseLock}
	for i := range st.targetSlots {
		st.targetSlots[i].nodeID = -1
	}
	var out bytes.Buffer
	sched := &dagScheduler{
		runner:       r,
		env:          stepRunEnv{logDir: t.TempDir(), cleanups: &cleanups},
		steps:        []string{"gui"},
		rootCtx:      context.Background(),
		schedCtx:     context.Background(),
		lockedStdout: &lockedWriter{w: &out},
		graph: &dagGraph{
			nodes:     []dagNode{{id: 0, kind: nodeGUIJoin, stepIdx: 0, stepName: "gui", isTopLevel: true}},
			guiStates: map[int]*guiRunState{0: st},
		},
	}

	// Simulate beginDrain() before cancel(): execGUIJoinNode must yield lock release.
	cleanups.beginDrain()
	sched.execGUIJoinNode(&sched.graph.nodes[0])
	if ex, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "probe"}, 0, io.Discard); err == nil {
		ex.Release()
		t.Fatal("execGUIJoinNode released LOCK_SH while cleanupStack was draining")
	}
	if st.releaseGateLock == nil {
		t.Fatal("expected st.releaseGateLock to stay assigned for releaseAllGUIGateLocks")
	}
	sched.releaseAllGUIGateLocks()
	ex, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "after"}, 0, io.Discard)
	if err != nil {
		t.Fatalf("LOCK_EX after releaseAllGUIGateLocks failed: %v", err)
	}
	ex.Release()
}

func TestSerialRunGUITargetsSignalWaitsForActiveTargets(t *testing.T) {
	t.Parallel()
	lockPath := filepath.Join(t.TempDir(), "serial-gui.lock")
	r, _, _, _ := newDAGTestRunner(t, "AMBI_TEST_LOCK_FILE="+lockPath, "AMBI_TEST_LOCK_WAIT=0")
	r.ProbeHost = func(h Host) (bool, string) { return h == HostLocal, "" }

	var mu sync.Mutex
	var order []string
	var cleanups cleanupStack
	// Sentinel pushed below LOCK_SH verifies LIFO teardown runs it only after active target exits.
	cleanups.push(func() {
		mu.Lock()
		order = append(order, "below-lock")
		mu.Unlock()
	})

	targetEntered := make(chan struct{})
	releaseTarget := make(chan struct{})
	r.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		close(targetEntered)
		<-releaseTarget
		mu.Lock()
		order = append(order, "target-exited")
		mu.Unlock()
		return 0
	}
	ctx := &stepContext{
		ctx:      context.Background(),
		session:  "serial-sig",
		tier:     TierStage,
		workDir:  r.RepoDir,
		logDir:   t.TempDir(),
		cleanups: &cleanups,
	}
	guiDone := make(chan int, 1)
	go func() {
		guiDone <- r.runGUITargets(ctx, "gui", []string{"darwin"}, false, GUIPlan{}, &bytes.Buffer{})
	}()
	<-targetEntered

	drainEntered := make(chan struct{})
	cleanups.push(func() { close(drainEntered) })
	cleanups.beginDrain()
	drainDone := make(chan struct{})
	go func() {
		cleanups.runAll()
		close(drainDone)
	}()
	<-drainEntered

	select {
	case <-drainDone:
		close(releaseTarget)
		<-guiDone
		t.Fatal("serial runGUITargets drain finished before active target exited")
	default:
	}
	close(releaseTarget)
	<-drainDone
	<-guiDone

	mu.Lock()
	gotOrder := slices.Clone(order)
	mu.Unlock()
	if !slices.Equal(gotOrder, []string{"target-exited", "below-lock"}) {
		t.Fatalf("serial teardown order = %v, want [target-exited below-lock]", gotOrder)
	}

	ex, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "after"}, 0, io.Discard)
	if err != nil {
		t.Fatalf("LOCK_EX after serial runGUITargets drain failed: %v", err)
	}
	ex.Release()
}

func TestDAGManualOSesSorted(t *testing.T) {
	t.Parallel()
	got := sortManualOSes([]string{"windows", "linux-arm64", "custom", "darwin", "linux"})
	want := []string{"darwin", "linux", "linux-arm64", "windows", "custom"}
	if !slices.Equal(got, want) {
		t.Fatalf("sortManualOSes = %v, want %v", got, want)
	}
}

func TestDAGStageTopologyNextLayoutCoreFuzz(t *testing.T) {
	t.Parallel()
	repo := initTestGitRepo(t)
	if err := execGitCmd(repo, "branch", "base"); err != nil {
		t.Fatal(err)
	}
	for rel, content := range map[string]string{
		"core/inc.go":             "package core\n",
		"internal/layout/tree.go": "package layout\n",
		"internal/gpu/m_test.go":  "//go:build ambi_metrics\n\npackage gpu\n\nimport \"testing\"\n\nfunc TestM(t *testing.T) {}\n",
	} {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := execGitCmd(repo, "add", "."); err != nil {
		t.Fatal(err)
	}
	if err := execGitCmd(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "next layout core and gpu metrics"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, "ui")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected repo without ./ui, stat err=%v", err)
	}

	stateDir := t.TempDir()
	steps := []string{"bench", "race-if-touched", "metrics", "layoutcheck-if-touched", "notify", "fuzz", "gui-if-touched"}
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDir,
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(stateDir, "exclusive.lock"),
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_BASE=base",
		"AMBI_TEST_STEPS=" + strings.Join(steps, " "),
		"AMBI_TEST_MAX_PARALLEL=4",
		"AMBI_TEST_GUI_DARWIN=echo darwin",
		"AMBI_TEST_GUI_WINDOWS=echo windows",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, repo, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	r.OS = "darwin"
	r.hostMemBytes = func() uint64 { return 32 << 30 }
	r.ProbeHost = func(h Host) (bool, string) {
		return h == HostLocal || h == HostWindows, "linux unavailable"
	}

	const linesPerStep = 2400 // > 128 KiB each across buffered replay chunks
	payload := func(tag string) string {
		var b strings.Builder
		for i := range linesPerStep {
			fmt.Fprintf(&b, "%s-line-%04d-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n", tag, i)
		}
		return b.String()
	}
	layoutPayload := payload("NEXT_LAYOUT")
	fuzzPayload := payload("NEXT_FUZZ")
	winPayload := payload("NEXT_WIN")

	var (
		mu              sync.Mutex
		events          []string
		active          int
		maxActive       int
		activeSet       = map[string]bool{}
		benchRan        bool
		benchActive     bool
		benchSawActive  int
		benchOverlapped bool
		raceTriggered   bool
		notifyRan       bool
		darwinRan       bool
		darwinSawActive []string
		metricsArgv     []string
		fuzzArgv        []string
		layoutArgvs     [][]string
		threeReady      = make(chan struct{})
		threeOnce       sync.Once
	)
	enter := func(name string) {
		mu.Lock()
		if benchActive {
			benchOverlapped = true
		}
		active++
		activeSet[name] = true
		if active > maxActive {
			maxActive = active
		}
		if active >= 3 {
			threeOnce.Do(func() { close(threeReady) })
		}
		events = append(events, "+"+name)
		if name == "darwin" {
			darwinRan = true
			for k := range activeSet {
				if k != "darwin" {
					darwinSawActive = append(darwinSawActive, k)
				}
			}
		}
		mu.Unlock()
	}
	leave := func(name string) {
		mu.Lock()
		delete(activeSet, name)
		active--
		events = append(events, "-"+name)
		mu.Unlock()
	}
	waitThree := func(name string) {
		select {
		case <-threeReady:
		case <-time.After(10 * time.Second):
			t.Errorf("%s timed out waiting for 3-way parallel barrier", name)
		}
	}

	r.RunBenchFunc = func(_, _ string, _ []string, _ string, _ io.Writer) int {
		mu.Lock()
		benchRan = true
		benchActive = true
		if active > benchSawActive {
			benchSawActive = active
		}
		events = append(events, "+bench")
		mu.Unlock()
		mu.Lock()
		if active > benchSawActive {
			benchSawActive = active
		}
		benchActive = false
		events = append(events, "-bench")
		mu.Unlock()
		return 0
	}
	r.ExecStep = func(_ string, extraEnv []string, w io.Writer, argv []string) int {
		switch {
		case filepath.Base(argv[0]) == "check.sh":
			mu.Lock()
			if slices.Contains(extraEnv, "RACE=1") {
				raceTriggered = true
			}
			mu.Unlock()
			enter("race-if-touched")
			leave("race-if-touched")
		case slices.Contains(argv, "ambi_metrics"):
			mu.Lock()
			metricsArgv = slices.Clone(argv)
			mu.Unlock()
			enter("metrics")
			leave("metrics")
		case filepath.Base(argv[0]) == "verify-notify.sh":
			mu.Lock()
			notifyRan = true
			mu.Unlock()
			enter("notify")
			leave("notify")
		case slices.Contains(argv, "ambi_layoutcheck"):
			mu.Lock()
			layoutArgvs = append(layoutArgvs, slices.Clone(argv))
			mu.Unlock()
			enter("layoutcheck")
			waitThree("layoutcheck")
			_, _ = io.WriteString(w, layoutPayload)
			leave("layoutcheck")
		case slices.Contains(argv, "./core") && slices.Contains(argv, "-v"):
			mu.Lock()
			fuzzArgv = slices.Clone(argv)
			mu.Unlock()
			enter("fuzz")
			waitThree("fuzz")
			_, _ = io.WriteString(w, fuzzPayload)
			leave("fuzz")
		case argv[0] == "echo" && len(argv) > 1 && argv[1] == "windows":
			enter("windows")
			waitThree("windows")
			_, _ = io.WriteString(w, winPayload)
			leave("windows")
		case argv[0] == "echo" && len(argv) > 1 && argv[1] == "darwin":
			enter("darwin")
			leave("darwin")
		default:
			t.Errorf("unexpected ExecStep argv: %v", argv)
			return 1
		}
		return 0
	}

	rc := r.RunTier("stage")
	s := out.String()
	if rc != 2 {
		t.Fatalf("rc=%d, want 2 (attention for manual linux)\n%s", rc, s)
	}
	if strings.Contains(s, "no base revision to compare with") {
		t.Fatalf("expected valid git base comparison, log contained missing-base warning:\n%s", s)
	}
	if !strings.Contains(s, "gui: also run the real-window tests on: linux") {
		t.Fatalf("expected gui manual linux notice in output:\n%s", s)
	}
	if !benchRan || benchSawActive != 0 || benchOverlapped {
		t.Fatalf("bench exclusivity violated: ran=%v sawActive=%d overlapped=%v events=%v",
			benchRan, benchSawActive, benchOverlapped, events)
	}
	if !raceTriggered || !notifyRan || !darwinRan {
		t.Fatalf("expected all steps to execute: raceTriggered=%v notifyRan=%v darwinRan=%v events=%v",
			raceTriggered, notifyRan, darwinRan, events)
	}
	if !slices.Contains(fuzzArgv, "./core") || slices.Contains(fuzzArgv, "./ui") {
		t.Fatalf("fuzz argv = %v, want ./core without ./ui", fuzzArgv)
	}
	if !slices.Contains(metricsArgv, "-race") || !slices.Contains(metricsArgv, "./internal/gpu") || slices.Contains(metricsArgv, "./ui") {
		t.Fatalf("metrics argv = %v, want -race and ./internal/gpu without ./ui", metricsArgv)
	}
	if len(layoutArgvs) != 1 || !slices.Contains(layoutArgvs[0], "./internal/layout") || slices.Contains(layoutArgvs[0], "./ui") {
		t.Fatalf("layoutcheck argvs = %v, want single run on ./internal/layout without ./ui", layoutArgvs)
	}
	if maxActive < 3 {
		t.Fatalf("expected maxActive >= 3 across layoutcheck/fuzz/windows, got %d; events=%v", maxActive, events)
	}
	if len(darwinSawActive) > 0 {
		t.Fatalf("gui:darwin overlapped with %v; events=%v", darwinSawActive, events)
	}

	iLayout := strings.Index(s, "=== layoutcheck-if-touched\n")
	iFuzz := strings.Index(s, "=== fuzz\n")
	iWin := strings.Index(s, "=== gui (windows)\n")
	if iLayout < 0 || iFuzz < 0 || iWin < 0 {
		t.Fatalf("missing replay headers: layout=%d fuzz=%d win=%d", iLayout, iFuzz, iWin)
	}
	if !strings.Contains(s[iLayout:], layoutPayload) || !strings.Contains(s[iFuzz:], fuzzPayload) || !strings.Contains(s[iWin:], winPayload) {
		t.Fatalf("buffered multi-line payloads interleaved or truncated")
	}

	sumData, err := os.ReadFile(filepath.Join(latestLogDir(t, stateDir), "summary"))
	if err != nil {
		t.Fatalf("read summary: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(sumData)), "\n")
	if len(lines) != len(steps) {
		t.Fatalf("summary lines = %d, want %d:\n%s", len(lines), len(steps), string(sumData))
	}
	for i, wantStep := range steps {
		fields := strings.Fields(lines[i])
		wantLabel := "pass"
		if wantStep == "gui-if-touched" {
			wantLabel = "attention"
		}
		if len(fields) < 2 || fields[0] != wantStep || fields[1] != wantLabel {
			t.Fatalf("summary[%d] = %q, want step=%s label=%s\nfull summary:\n%s",
				i, lines[i], wantStep, wantLabel, string(sumData))
		}
	}
}

func TestDAGMacGUISplitConcurrencyAndQuietVisible(t *testing.T) {
	t.Parallel()

	t.Run("multi_host_gui_splits_mac_gui_check", func(t *testing.T) {
		t.Parallel()
		r, out, _, stateDir := newDAGTestRunner(
			t,
			"AMBI_TEST_STEPS=layoutcheck fuzz gui",
			"AMBI_TEST_MAX_PARALLEL=5",
			"AMBI_TEST_GUI_DARWIN="+DefaultGUIDarwin,
			"AMBI_TEST_GUI_LINUX=scripts/linux/container-test.sh all",
			"AMBI_TEST_GUI_WINDOWS=scripts/windows/vm-test.sh ./e2e",
		)
		r.hostMemBytes = func() uint64 { return 32 << 30 }
		r.ProbeHost = func(Host) (bool, string) { return true, "" }
		r.docker = func(_ context.Context, _ ...string) ([]byte, error) { return nil, nil }

		var (
			mu                sync.Mutex
			active            = map[string]bool{}
			hiddenSawPeers    []string
			visibleSawActive  []string
			maxActive         int
			hiddenAndPeerSync = make(chan struct{})
			syncOnce          sync.Once
			hiddenDone        atomic.Bool
			visibleRan        atomic.Bool
		)
		enter := func(name string) {
			mu.Lock()
			active[name] = true
			if len(active) > maxActive {
				maxActive = len(active)
			}
			if active["darwin-hidden"] && (active["layoutcheck"] || active["fuzz"] || active["linux"] || active["windows"]) {
				for k := range active {
					if k != "darwin-hidden" {
						hiddenSawPeers = append(hiddenSawPeers, k)
					}
				}
				syncOnce.Do(func() { close(hiddenAndPeerSync) })
			}
			if name == "darwin-visible" {
				visibleRan.Store(true)
				for k := range active {
					if k != "darwin-visible" {
						visibleSawActive = append(visibleSawActive, k)
					}
				}
			}
			mu.Unlock()
		}
		leave := func(name string) {
			mu.Lock()
			delete(active, name)
			mu.Unlock()
		}
		waitSync := func(name string) {
			select {
			case <-hiddenAndPeerSync:
			case <-time.After(10 * time.Second):
				t.Errorf("%s timed out waiting for darwin-hidden concurrent overlap", name)
			}
		}

		r.ExecStep = func(_ string, extraEnv []string, w io.Writer, argv []string) int {
			switch {
			case slices.Contains(argv, "ambi_layoutcheck"):
				if slices.Contains(argv, "./internal/layout") {
					enter("layoutcheck")
					waitSync("layoutcheck")
					leave("layoutcheck")
				}
			case slices.Contains(argv, "./ui") && slices.Contains(argv, "-v"):
				enter("fuzz")
				waitSync("fuzz")
				leave("fuzz")
			case filepath.Base(argv[0]) == "container-test.sh":
				enter("linux")
				waitSync("linux")
				fmt.Fprintln(w, "linux ok")
				leave("linux")
			case filepath.Base(argv[0]) == "vm-test.sh":
				enter("windows")
				waitSync("windows")
				fmt.Fprintln(w, "windows ok")
				leave("windows")
			case filepath.Base(argv[0]) == "mac-gui-check.sh":
				switch {
				case slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=hidden"):
					enter("darwin-hidden")
					waitSync("darwin-hidden")
					fmt.Fprintln(w, "darwin hidden ok")
					hiddenDone.Store(true)
					leave("darwin-hidden")
				case slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=visible"):
					if !hiddenDone.Load() {
						t.Error("darwin-visible started before darwin-hidden finished")
					}
					enter("darwin-visible")
					fmt.Fprintln(w, "darwin visible ok")
					leave("darwin-visible")
				default:
					t.Errorf("mac-gui-check.sh missing AMBI_MAC_GUI_SCOPE env: %v", extraEnv)
					return 1
				}
			default:
				t.Errorf("unexpected argv: %v", argv)
				return 1
			}
			return 0
		}

		if rc := r.RunTier("stage"); rc != 0 {
			t.Fatalf("split multi-host gui rc=%d, want 0\n%s", rc, out.String())
		}
		if len(hiddenSawPeers) == 0 || maxActive < 2 {
			t.Fatalf("expected darwin-hidden to run concurrently with heavy/VM work: peers=%v maxActive=%d", hiddenSawPeers, maxActive)
		}
		if !visibleRan.Load() || len(visibleSawActive) > 0 {
			t.Fatalf("darwin-visible must run quietly after all heavy/VM work: ran=%v active=%v", visibleRan.Load(), visibleSawActive)
		}
		s := out.String()
		iH := strings.Index(s, "=== gui (darwin-hidden)")
		iV := strings.Index(s, "=== gui (darwin-visible)")
		iL := strings.Index(s, "=== gui (linux)")
		iW := strings.Index(s, "=== gui (windows)")
		if !(iH >= 0 && iH < iV && iV < iL && iL < iW) {
			t.Fatalf("unexpected split gui join order:\n%s", s)
		}
		logDir := latestLogDir(t, stateDir)
		for _, f := range []string{"gui-target-darwin-hidden.log", "gui-target-darwin-visible.log"} {
			if _, err := os.Stat(filepath.Join(logDir, f)); err != nil {
				t.Fatalf("missing per-target log %s: %v", f, err)
			}
		}
	})

	t.Run("alias_gui_darwin_concurrent_hidden_and_quiet_visible", func(t *testing.T) {
		t.Parallel()
		r, out, _, stateDir := newDAGTestRunner(
			t,
			"AMBI_TEST_STEPS=fuzz gui-darwin",
			"AMBI_TEST_MAX_PARALLEL=3",
			"AMBI_TEST_GUI_DARWIN="+DefaultGUIDarwin,
		)
		lockPath := filepath.Join(stateDir, "exclusive.lock")
		overlapCh := make(chan struct{})
		var overlapOnce sync.Once
		var mu sync.Mutex
		active := map[string]bool{}
		var visibleSawActive []string
		var hiddenRan, visibleRan, lockExBlocked atomic.Bool

		r.ExecStep = func(_ string, extraEnv []string, w io.Writer, argv []string) int {
			switch {
			case slices.Contains(argv, "./ui") && slices.Contains(argv, "-v"):
				mu.Lock()
				active["fuzz"] = true
				if active["hidden"] {
					overlapOnce.Do(func() { close(overlapCh) })
				}
				mu.Unlock()
				select {
				case <-overlapCh:
				case <-time.After(10 * time.Second):
					t.Error("fuzz did not overlap with gui-darwin-hidden")
				}
				mu.Lock()
				delete(active, "fuzz")
				mu.Unlock()
			case filepath.Base(argv[0]) == "mac-gui-check.sh":
				switch {
				case slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=hidden"):
					hiddenRan.Store(true)
					mu.Lock()
					active["hidden"] = true
					if active["fuzz"] {
						overlapOnce.Do(func() { close(overlapCh) })
					}
					mu.Unlock()
					if ex, err := AcquireLock(lockPath, true, LockMeta{Step: "probe"}, 0, io.Discard); err != nil {
						lockExBlocked.Store(true)
					} else {
						ex.Release()
					}
					select {
					case <-overlapCh:
					case <-time.After(10 * time.Second):
						t.Error("gui-darwin-hidden did not overlap with fuzz")
					}
					fmt.Fprintln(w, "hidden ok")
					mu.Lock()
					delete(active, "hidden")
					mu.Unlock()
				case slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=visible"):
					visibleRan.Store(true)
					mu.Lock()
					for k := range active {
						visibleSawActive = append(visibleSawActive, k)
					}
					mu.Unlock()
					fmt.Fprintln(w, "visible ok")
				default:
					t.Errorf("unexpected extraEnv for mac-gui-check.sh: %v", extraEnv)
					return 1
				}
			default:
				t.Errorf("unexpected argv: %v", argv)
				return 1
			}
			return 0
		}

		if rc := r.RunTier("stage"); rc != 0 {
			t.Fatalf("fuzz gui-darwin rc=%d, want 0\n%s", rc, out.String())
		}
		if !hiddenRan.Load() || !visibleRan.Load() || len(visibleSawActive) > 0 {
			t.Fatalf("hidden=%v visible=%v visibleSawActive=%v", hiddenRan.Load(), visibleRan.Load(), visibleSawActive)
		}
		if runtime.GOOS != "js" && !lockExBlocked.Load() {
			t.Fatal("expected gui-darwin-hidden to hold LOCK_SH blocking LOCK_EX")
		}
		if ex, err := AcquireLock(lockPath, true, LockMeta{Step: "post"}, 0, io.Discard); err != nil {
			t.Fatalf("LOCK_EX after gui-darwin failed: %v", err)
		} else {
			ex.Release()
		}
	})

	t.Run("standalone_darwin_scope_non_darwin_empty_and_lock_blocked", func(t *testing.T) {
		t.Parallel()
		// 1. Non-darwin host returns attention (2) without executing command.
		rNonDarwin, outNonDarwin, _, _ := newDAGTestRunner(t, "AMBI_TEST_STEPS=gui-darwin-hidden gui-darwin-visible", "AMBI_TEST_MAX_PARALLEL=2")
		rNonDarwin.OS = "linux"
		rNonDarwin.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			t.Fatalf("non-darwin host must not execute %v", argv)
			return 1
		}
		if rc := rNonDarwin.RunTier("stage"); rc != 2 || !strings.Contains(outNonDarwin.String(), "skipped on linux") {
			t.Fatalf("non-darwin rc=%d, want 2\n%s", rc, outNonDarwin.String())
		}

		// 2. Empty AMBI_TEST_GUI_DARWIN returns attention (2) without executing command.
		rEmpty, outEmpty, _, _ := newDAGTestRunner(t, "AMBI_TEST_STEPS=gui-darwin-hidden", "AMBI_TEST_GUI_DARWIN=", "AMBI_TEST_MAX_PARALLEL=2")
		rEmpty.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			t.Fatalf("empty AMBI_TEST_GUI_DARWIN must not execute %v", argv)
			return 1
		}
		if rc := rEmpty.RunTier("stage"); rc != 2 ||
			!strings.Contains(outEmpty.String(), "AMBI_TEST_GUI_DARWIN is empty") ||
			!strings.Contains(outEmpty.String(), "(darwin skipped: AMBI_TEST_GUI_DARWIN is empty)") {
			t.Fatalf("empty darwin cmd rc=%d, want 2 with summary note\n%s", rc, outEmpty.String())
		}

		// 3. Active LOCK_EX with LOCK_WAIT=0 fails (1) without executing command.
		if runtime.GOOS != "js" {
			rLocked, outLocked, _, stateDir := newDAGTestRunner(t, "AMBI_TEST_STEPS=gui-darwin-visible", "AMBI_TEST_MAX_PARALLEL=2")
			ex, err := AcquireLock(filepath.Join(stateDir, "exclusive.lock"), true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			defer ex.Release()
			rLocked.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
				t.Fatalf("locked gui-darwin-visible must not execute %v", argv)
				return 1
			}
			if rc := rLocked.RunTier("stage"); rc != 1 || !strings.Contains(outLocked.String(), "gui:") {
				t.Fatalf("locked gui-darwin-visible rc=%d, want 1\n%s", rc, outLocked.String())
			}
		}
	})

	t.Run("serial_waves_darwin_visible_after_hidden_and_vms", func(t *testing.T) {
		t.Parallel()
		r, out, _, _ := newDAGTestRunner(
			t,
			"AMBI_TEST_STEPS=gui",
			"AMBI_TEST_MAX_PARALLEL=1",
			"AMBI_TEST_GUI_DARWIN="+DefaultGUIDarwin,
			"AMBI_TEST_GUI_LINUX=",
			"AMBI_TEST_GUI_WINDOWS=scripts/windows/vm-test.sh ./e2e",
		)
		r.ProbeHost = func(h Host) (bool, string) { return h == HostLocal || h == HostWindows, "" }

		var hiddenDone, winDone, visibleRan atomic.Bool
		r.ExecStep = func(_ string, extraEnv []string, w io.Writer, argv []string) int {
			switch filepath.Base(argv[0]) {
			case "vm-test.sh":
				winDone.Store(true)
				fmt.Fprintln(w, "win ok")
			case "mac-gui-check.sh":
				if slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=hidden") {
					hiddenDone.Store(true)
					fmt.Fprintln(w, "hidden ok")
				} else if slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=visible") {
					if !hiddenDone.Load() || !winDone.Load() {
						t.Errorf("serial darwin-visible started before wave 1 finished: hidden=%v win=%v", hiddenDone.Load(), winDone.Load())
					}
					visibleRan.Store(true)
					fmt.Fprintln(w, "visible ok")
				} else {
					t.Errorf("missing AMBI_MAC_GUI_SCOPE in serial mode: %v", extraEnv)
					return 1
				}
			}
			return 0
		}
		if rc := r.RunTier("stage"); rc != 2 || !visibleRan.Load() {
			t.Fatalf("serial wave rc=%d (want 2 for manual linux) visibleRan=%v\n%s", rc, visibleRan.Load(), out.String())
		}
	})

	t.Run("custom_darwin_cmd_stays_unsplit_and_serializes_with_darwin_steps", func(t *testing.T) {
		t.Parallel()
		r, out, _, _ := newDAGTestRunner(
			t,
			"AMBI_TEST_STEPS=gui-darwin-hidden gui",
			"AMBI_TEST_MAX_PARALLEL=3",
			"AMBI_TEST_GUI_DARWIN=scripts/custom-darwin.sh",
			"AMBI_TEST_GUI_LINUX=",
			"AMBI_TEST_GUI_WINDOWS=",
		)
		var events []string
		var mu sync.Mutex
		r.ExecStep = func(_ string, extraEnv []string, _ io.Writer, argv []string) int {
			mu.Lock()
			if slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=hidden") {
				events = append(events, "step-hidden")
			} else if len(extraEnv) == 0 {
				events = append(events, "gui-unsplit")
			} else {
				events = append(events, fmt.Sprintf("unexpected:%v:%v", argv, extraEnv))
			}
			mu.Unlock()
			return 0
		}
		if rc := r.RunTier("stage"); rc != 2 {
			t.Fatalf("custom darwin rc=%d, want 2 (manual linux/windows)\n%s", rc, out.String())
		}
		if !slices.Equal(events, []string{"step-hidden", "gui-unsplit"}) {
			t.Fatalf("events = %v, want [step-hidden gui-unsplit]", events)
		}
	})

	t.Run("split_gui_target_logs_do_not_collide_with_darwin_step_logs", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			steps     string
			stepFirst bool
		}{
			{"step_before_gui", "gui-darwin-hidden gui", true},
			{"gui_before_step", "gui gui-darwin-hidden", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				r, out, _, stateDir := newDAGTestRunner(
					t,
					"AMBI_TEST_STEPS="+tc.steps,
					"AMBI_TEST_MAX_PARALLEL=3",
					"AMBI_TEST_GUI_DARWIN="+DefaultGUIDarwin,
					"AMBI_TEST_GUI_LINUX=",
					"AMBI_TEST_GUI_WINDOWS=",
				)
				var hiddenCalls atomic.Int32
				r.ExecStep = func(_ string, extraEnv []string, w io.Writer, _ []string) int {
					if slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=hidden") {
						n := hiddenCalls.Add(1)
						isStandalone := (tc.stepFirst && n == 1) || (!tc.stepFirst && n == 2)
						if isStandalone {
							fmt.Fprintln(w, "STANDALONE_HIDDEN_LOG_MARKER")
						} else {
							fmt.Fprintln(w, "MULTI_HOST_HIDDEN_TARGET_MARKER")
						}
						return 0
					}
					if slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=visible") {
						fmt.Fprintln(w, "MULTI_HOST_VISIBLE_TARGET_MARKER")
						return 0
					}
					t.Errorf("unexpected extraEnv: %v", extraEnv)
					return 1
				}
				if rc := r.RunTier("stage"); rc != 2 {
					t.Fatalf("%s rc=%d, want 2 (manual linux/windows)\n%s", tc.name, rc, out.String())
				}
				logDir := latestLogDir(t, stateDir)
				stepBytes, err := os.ReadFile(filepath.Join(logDir, "gui-darwin-hidden.log"))
				if err != nil || !strings.Contains(string(stepBytes), "STANDALONE_HIDDEN_LOG_MARKER") || strings.Contains(string(stepBytes), "MULTI_HOST_HIDDEN_TARGET_MARKER") {
					t.Fatalf("%s gui-darwin-hidden.log = %q, err=%v", tc.name, string(stepBytes), err)
				}
				targetBytes, err := os.ReadFile(filepath.Join(logDir, "gui-target-darwin-hidden.log"))
				if err != nil || !strings.Contains(string(targetBytes), "MULTI_HOST_HIDDEN_TARGET_MARKER") || strings.Contains(string(targetBytes), "STANDALONE_HIDDEN_LOG_MARKER") {
					t.Fatalf("%s gui-target-darwin-hidden.log = %q, err=%v", tc.name, string(targetBytes), err)
				}
				visibleBytes, err := os.ReadFile(filepath.Join(logDir, "gui-target-darwin-visible.log"))
				if err != nil || !strings.Contains(string(visibleBytes), "MULTI_HOST_VISIBLE_TARGET_MARKER") {
					t.Fatalf("%s gui-target-darwin-visible.log = %q, err=%v", tc.name, string(visibleBytes), err)
				}
			})
		}
	})

	t.Run("standalone_darwin_step_preserves_order_with_timing_sensitive_steps", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			steps string
			want  []string
		}{
			{"darwin_before_metrics", "gui-darwin-hidden metrics", []string{"+darwin-hidden", "-darwin-hidden", "+metrics:ui", "-metrics:ui", "+metrics:gpu", "-metrics:gpu"}},
			{"metrics_before_darwin", "metrics gui-darwin-hidden", []string{"+metrics:ui", "-metrics:ui", "+metrics:gpu", "-metrics:gpu", "+darwin-hidden", "-darwin-hidden"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				r, out, repo, _ := newDAGTestRunner(
					t,
					"AMBI_TEST_STEPS="+tc.steps,
					"AMBI_TEST_MAX_PARALLEL=3",
					"AMBI_TEST_GUI_DARWIN="+DefaultGUIDarwin,
				)
				for rel, content := range map[string]string{
					"ui/m_test.go":           "//go:build ambi_metrics\npackage ui\nimport \"testing\"\nfunc TestM(t *testing.T){}\n",
					"internal/gpu/m_test.go": "//go:build ambi_metrics\npackage gpu\nimport \"testing\"\nfunc TestM(t *testing.T){}\n",
				} {
					full := filepath.Join(repo, filepath.FromSlash(rel))
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				var mu sync.Mutex
				var events []string
				r.ExecStep = func(_ string, extraEnv []string, _ io.Writer, argv []string) int {
					var tag string
					switch {
					case slices.Contains(argv, "ambi_metrics") && slices.Contains(argv, "./ui"):
						tag = "metrics:ui"
					case slices.Contains(argv, "ambi_metrics") && slices.Contains(argv, "./internal/gpu"):
						tag = "metrics:gpu"
					case filepath.Base(argv[0]) == "mac-gui-check.sh" && slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=hidden"):
						tag = "darwin-hidden"
					default:
						t.Errorf("unexpected argv=%v env=%v", argv, extraEnv)
						return 1
					}
					mu.Lock()
					events = append(events, "+"+tag)
					mu.Unlock()
					mu.Lock()
					events = append(events, "-"+tag)
					mu.Unlock()
					return 0
				}
				if rc := r.RunTier("stage"); rc != 0 {
					t.Fatalf("%s rc=%d, want 0\n%s", tc.name, rc, out.String())
				}
				if !slices.Equal(events, tc.want) {
					t.Fatalf("%s events = %v, want %v", tc.name, events, tc.want)
				}
			})
		}
	})

	t.Run("remote_prestart_suppressed_immediately_after_darwin_gui_step", func(t *testing.T) {
		t.Parallel()
		r, _, repo, _ := newDAGTestRunner(
			t,
			"AMBI_TEST_REMOTE_LINUX=ambi-vps",
			"AMBI_TEST_REMOTE_LINUX_ROOT=/var/lib/ambi-ci",
			"AMBI_TEST_GUI_DARWIN="+DefaultGUIDarwin,
			"AMBI_TEST_GUI_LINUX=scripts/linux/container-test.sh all",
			"AMBI_TEST_GUI_WINDOWS=",
		)
		env := stepRunEnv{
			tier:     TierStage,
			workDir:  repo,
			logDir:   t.TempDir(),
			cleanups: &cleanupStack{},
			hostMem:  32 << 30,
		}
		for _, prevStep := range []string{"gui-darwin-hidden", "gui-darwin-visible"} {
			g, err := r.buildDAGGraph([]string{prevStep, "gui"}, env, 3)
			if err != nil {
				t.Fatalf("buildDAGGraph(%s, gui): %v", prevStep, err)
			}
			if st := g.guiStates[1]; st == nil || st.prestartNodeID != -1 {
				t.Fatalf("gui immediately after %s got prestartNodeID=%d, want -1", prevStep, st.prestartNodeID)
			}
		}
		gGap, err := r.buildDAGGraph([]string{"gui-darwin-hidden", "notify", "gui"}, env, 3)
		if err != nil {
			t.Fatalf("buildDAGGraph(gui-darwin-hidden, notify, gui): %v", err)
		}
		if st := gGap.guiStates[2]; st == nil || st.prestartNodeID < 0 {
			t.Fatalf("gui separated from gui-darwin-hidden by notify got prestartNodeID=%d, want >= 0", st.prestartNodeID)
		}
	})

	t.Run("legacy_workdir_and_non_repo_mac_gui_cmds_fail_closed_or_stay_unsplit", func(t *testing.T) {
		t.Parallel()
		// 1. Legacy workDir whose scripts/mac-gui-check.sh lacks AMBI_MAC_GUI_SCOPE:
		// multi-host gui falls back to single unsplit darwin (ResLocalWindow), while
		// explicit gui-darwin-hidden fails closed (rc=1) without invoking ExecStep.
		rLegacy, outLegacy, legacyRepo, _ := newDAGTestRunner(
			t,
			"AMBI_TEST_STEPS=gui",
			"AMBI_TEST_MAX_PARALLEL=3",
			"AMBI_TEST_GUI_DARWIN=./scripts/mac-gui-check.sh",
			"AMBI_TEST_GUI_LINUX=",
			"AMBI_TEST_GUI_WINDOWS=",
		)
		legacyScript := filepath.Join(legacyRepo, "scripts", "mac-gui-check.sh")
		if err := os.MkdirAll(filepath.Dir(legacyScript), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacyScript, []byte("#!/usr/bin/env bash\necho legacy\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if supportsMacGUIScopeSplit(legacyRepo, []string{"scripts/mac-gui-check.sh"}) ||
			supportsMacGUIScopeSplit(legacyRepo, []string{"./scripts/mac-gui-check.sh"}) {
			t.Fatal("legacy mac-gui-check.sh without AMBI_MAC_GUI_SCOPE must not split")
		}
		var legacyCalls int
		rLegacy.ExecStep = func(_ string, extraEnv []string, w io.Writer, _ []string) int {
			legacyCalls++
			if slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=hidden") || slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=visible") {
				t.Errorf("legacy script unexpectedly received scope env: %v", extraEnv)
			}
			fmt.Fprintln(w, "legacy darwin ran")
			return 0
		}
		if rc := rLegacy.RunTier("stage"); rc != 2 || legacyCalls != 1 || !strings.Contains(outLegacy.String(), "=== gui (darwin)") || strings.Contains(outLegacy.String(), "darwin-hidden") {
			t.Fatalf("legacy gui rc=%d calls=%d\n%s", rc, legacyCalls, outLegacy.String())
		}

		// Explicit gui-darwin-hidden against the same legacy workDir fails closed.
		rLegacyScoped, outLegacyScoped, _, _ := newDAGTestRunner(
			t,
			"AMBI_TEST_STEPS=gui-darwin-hidden",
			"AMBI_TEST_MAX_PARALLEL=2",
			"AMBI_TEST_GUI_DARWIN=scripts/mac-gui-check.sh",
		)
		rLegacyScoped.RepoDir = legacyRepo
		rLegacyScoped.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			t.Fatalf("legacy workDir must fail closed before executing %v", argv)
			return 0
		}
		if rc := rLegacyScoped.RunTier("stage"); rc != 1 || !strings.Contains(outLegacyScoped.String(), "does not support AMBI_MAC_GUI_SCOPE") {
			t.Fatalf("legacy gui-darwin-hidden rc=%d, want 1\n%s", rc, outLegacyScoped.String())
		}

		// 2. Modern workDir supports scripts/mac-gui-check.sh and ./scripts/mac-gui-check.sh,
		// but never splits external paths (/tmp/custom/mac-gui-check.sh), extra args, or unreadable script dir.
		modernDir := t.TempDir()
		modernScript := filepath.Join(modernDir, "scripts", "mac-gui-check.sh")
		if err := os.MkdirAll(filepath.Dir(modernScript), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(modernScript, []byte("#!/usr/bin/env bash\n# AMBI_MAC_GUI_SCOPE\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if !supportsMacGUIScopeSplit(modernDir, []string{"scripts/mac-gui-check.sh"}) ||
			!supportsMacGUIScopeSplit(modernDir, []string{"./scripts/mac-gui-check.sh"}) ||
			!supportsMacGUIScopeSplit("", []string{"scripts/mac-gui-check.sh"}) {
			t.Fatal("expected repo-default mac-gui-check.sh to support scope split")
		}
		for _, cmd := range [][]string{
			{"/tmp/custom/mac-gui-check.sh"},
			{"scripts/mac-gui-check.sh", "--custom"},
			{"scripts/mac-gui-check.sh", "extra"},
		} {
			if supportsMacGUIScopeSplit(modernDir, cmd) {
				t.Fatalf("supportsMacGUIScopeSplit unexpectedly accepted %v", cmd)
			}
		}
		dirAsScript := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dirAsScript, "scripts", "mac-gui-check.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
		if workDirMacGUISupportsScope(dirAsScript) {
			t.Fatal("unreadable mac-gui-check.sh directory must return false")
		}

		for _, customCmd := range []string{"/tmp/custom/mac-gui-check.sh", "scripts/mac-gui-check.sh --custom"} {
			rCustom, outCustom, _, _ := newDAGTestRunner(
				t,
				"AMBI_TEST_STEPS=gui",
				"AMBI_TEST_MAX_PARALLEL=2",
				"AMBI_TEST_GUI_DARWIN="+customCmd,
				"AMBI_TEST_GUI_LINUX=",
				"AMBI_TEST_GUI_WINDOWS=",
			)
			rCustom.RepoDir = modernDir
			var calls int
			rCustom.ExecStep = func(_ string, extraEnv []string, _ io.Writer, _ []string) int {
				calls++
				if len(extraEnv) > 0 {
					t.Errorf("unsplit custom cmd %q unexpectedly got env %v", customCmd, extraEnv)
				}
				return 0
			}
			if rc := rCustom.RunTier("stage"); rc != 2 || calls != 1 || !strings.Contains(outCustom.String(), "=== gui (darwin)") {
				t.Fatalf("custom cmd %q rc=%d calls=%d\n%s", customCmd, rc, calls, outCustom.String())
			}
		}
	})

	t.Run("serial_canceled_first_wave_skips_quiet_wave", func(t *testing.T) {
		t.Parallel()
		r, _, _, _ := newDAGTestRunner(
			t,
			"AMBI_TEST_GUI_DARWIN="+DefaultGUIDarwin,
			"AMBI_TEST_GUI_LINUX=",
			"AMBI_TEST_GUI_WINDOWS=",
		)
		waveCtx, cancelWave := context.WithCancel(context.Background())
		var visibleCalled atomic.Bool
		r.ExecStep = func(_ string, extraEnv []string, _ io.Writer, _ []string) int {
			if slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=hidden") {
				cancelWave()
				return 0
			}
			if slices.Contains(extraEnv, "AMBI_MAC_GUI_SCOPE=visible") {
				visibleCalled.Store(true)
			}
			return 0
		}
		var buf bytes.Buffer
		sc := &stepContext{
			ctx:      waveCtx,
			tier:     TierStage,
			workDir:  r.RepoDir,
			logDir:   t.TempDir(),
			cleanups: &cleanupStack{},
		}
		rc := r.runGUITargets(sc, "gui", []string{"darwin"}, false, GUIPlan{}, &buf)
		if rc != 1 || visibleCalled.Load() || strings.Contains(buf.String(), "=== gui ()") {
			t.Fatalf("canceled wave1 rc=%d visibleCalled=%v out=%q", rc, visibleCalled.Load(), buf.String())
		}
	})
}
