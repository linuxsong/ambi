//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBenchTimeoutStopsSampleProcessGroup(t *testing.T) {
	repo := initBenchTestGitRepo(t)
	dir := t.TempDir()
	pid := filepath.Join(dir, "sample.pid")
	pgidFile := filepath.Join(dir, "pgid.pid")
	grandPID := filepath.Join(dir, "grand.pid")
	killGroupOnCleanup(t, pgidFile)
	// Avoid compiling a fixture before signaling timeout. The grandchild ignores
	// SIGTERM and holds the sample's stderr pipe after its leader exits zero.
	writeScript(t, dir, "go", `case "$1" in
version) echo "go version fixture" ;;
test)
  while [ "$1" != "-o" ]; do shift; done
  cp "$SAMPLE" "$2" ;;
*) exit 1 ;;
esac
`)
	// Record pgid.pid immediately for cleanup, publish grand.pid atomically only
	// after trap "" TERM is active, then publish sample.pid so timeout fires
	// after both leader and grandchild are ready.
	sample := writeScript(t, dir, "sample", `trap 'exit 0' TERM
echo $$ >"$PGID_FILE"
sh -c 'trap "" TERM; echo $$ >"$GRAND_PID_FILE.tmp" && mv "$GRAND_PID_FILE.tmp" "$GRAND_PID_FILE"; exec sleep 30' &
while [ ! -s "$GRAND_PID_FILE" ]; do sleep 0.01; done
echo $$ >"$PID_FILE.tmp" && mv "$PID_FILE.tmp" "$PID_FILE"
wait
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := newExecTestRunner(t, "SAMPLE="+sample, "PID_FILE="+pid, "PGID_FILE="+pgidFile, "GRAND_PID_FILE="+grandPID,
		"AMBI_TEST_BASE=HEAD", "AMBI_TEST_BENCH_FORCE=1",
		"AMBI_TEST_BENCHSTAT=false",
		"AMBI_TEST_BENCH_HOSTS=other/host", "AMBI_TEST_BENCH_GROUPS=demo",
		"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
		"AMBI_TEST_LOCK_FILE="+filepath.Join(dir, "lock"))
	r.stopGrace = 100 * time.Millisecond
	var out syncBuffer
	r.Stdout = &out
	ctx := &stepContext{workDir: repo, logDir: dir, tier: TierStage, cleanups: &cleanupStack{}}

	const stepTimeout = 30 * time.Second
	schedCtx, stopSched := newManualDeadlineContext(t.Context())
	defer stopSched()

	type stepResult struct {
		rc   int
		note string
	}
	var res stepResult
	done := make(chan struct{})
	go func() {
		defer close(done)
		rc, note, _ := r.runStepWithLogMode(t.Context(), schedCtx, stepTimeout, "bench", ctx, dir, ctx.cleanups, outputDirect, nil)
		res = stepResult{rc: rc, note: note}
	}()

	pids, ready, waitErr := waitPIDsOrDone(done, 30*time.Second, grandPID, pid)
	if !ready {
		schedCtx.expire()
		<-done
		t.Fatalf("bench exited before sample ready (err=%v, rc=%d, note=%q):\n%s", waitErr, res.rc, res.note, out.String())
	}
	triggeredAt := time.Now()
	schedCtx.expire()
	<-done

	stopElapsed := time.Since(triggeredAt)
	wantNote := "timed out after " + stepTimeout.String()
	if res.rc != 1 || res.note != wantNote || !strings.Contains(out.String(), "run demo base round 1: context deadline exceeded") {
		t.Fatalf("rc = %d, note = %q (want %q), output = %s", res.rc, res.note, wantNote, out.String())
	}
	if stopElapsed > 10*time.Second {
		t.Fatalf("stopping benchmark process group after timeout took %s", stopElapsed)
	}
	if !waitGroupGone(pids[1], 5*time.Second) {
		t.Fatalf("benchmark process group %d was not stopped promptly", pids[1])
	}
	if err := waitProcessGone(pids[0], 5*time.Second); err != nil {
		t.Fatalf("benchmark grandchild %d survived timeout: %v", pids[0], err)
	}
	if held, _, err := probeLockConflict(ResolveExclusiveLockPath(r.Config), true); held || err != nil {
		t.Fatalf("benchmark lock after timeout: held = %v, err = %v", held, err)
	}
}
