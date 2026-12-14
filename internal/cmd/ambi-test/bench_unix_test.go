//go:build unix

package main

import (
	"bytes"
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
	killGroupOnCleanup(t, pid)
	// Avoid compiling a fixture under the short deadline. The child ignores
	// SIGTERM and holds the sample's stderr pipe after its leader exits zero.
	writeScript(t, dir, "go", `case "$1" in
version) echo "go version fixture" ;;
test)
  while [ "$1" != "-o" ]; do shift; done
  cp "$SAMPLE" "$2" ;;
*) exit 1 ;;
esac
`)
	sample := writeScript(t, dir, "sample", `trap 'exit 0' TERM
echo $$ > "$PID_FILE"
sh -c 'trap "" TERM; exec sleep 30' &
wait
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := newExecTestRunner(t, "SAMPLE="+sample, "PID_FILE="+pid,
		"AMBI_TEST_BASE=HEAD", "AMBI_TEST_BENCH_FORCE=1",
		"AMBI_TEST_BENCHSTAT=false",
		"AMBI_TEST_BENCH_HOSTS=other/host", "AMBI_TEST_BENCH_GROUPS=demo",
		"AMBI_TEST_BENCH_GROUP_demo=pkg 30x ^BenchmarkDemo$",
		"AMBI_TEST_LOCK_FILE="+filepath.Join(dir, "lock"))
	r.stopGrace = 100 * time.Millisecond
	var out bytes.Buffer
	r.Stdout = &out
	ctx := &stepContext{workDir: repo, logDir: dir, tier: TierStage, cleanups: &cleanupStack{}}
	start := time.Now()
	rc, note := r.runStepWithLog(t.Context(), 2*time.Second, "bench", ctx, dir, ctx.cleanups)
	if rc != 1 || note != "timed out after 2s" || !strings.Contains(out.String(), "run demo base round 1: context deadline exceeded") {
		t.Fatalf("rc = %d, note = %q, output = %s", rc, note, out.String())
	}
	if time.Since(start) > 10*time.Second || !groupGone(waitPID(t, pid)) {
		t.Fatal("the benchmark process group was not stopped promptly")
	}
	if held, _, err := ProbeExclusiveLock(ResolveExclusiveLockPath(r.Config)); held || err != nil {
		t.Fatalf("benchmark lock after timeout: held = %v, err = %v", held, err)
	}
}
