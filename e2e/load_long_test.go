package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/inputinject"
)

// The startup and longrun items of the load matrix (D1177).

// loadCount reads a positive count from the environment variable, def
// when it is unset.
func loadCount(t *testing.T, name string, def int) int {
	t.Helper()
	s := os.Getenv(name)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		t.Fatalf("%s=%q: want a positive count", name, s)
	}
	return n
}

// TestLoadStartup starts hello and gallery, built with -tags ambi_metrics,
// AMBI_LOAD_STARTUPS times each (default 20; the matrix needs 10), each
// run recording into its own <out>/startup-<example>-<n>. A run waits for
// the first frame in frames.csv and then quits gracefully, which is when
// run.txt gets startup_ms: SIGTERM on Linux, the title bar's close button
// through inputinject on macOS and Windows.
func TestLoadStartup(t *testing.T) {
	loadTests(t)
	switch runtime.GOOS {
	case "linux", "darwin", "windows":
	default:
		t.Skipf("no graceful quit for the startup runs on %s", runtime.GOOS)
	}
	n := loadCount(t, "AMBI_LOAD_STARTUPS", 20)
	// Literal buildMetrics calls, which the Windows packaging finds.
	for _, ex := range []struct {
		name, title string
		build       func(*testing.T) string
	}{
		{"hello", "Hello", func(t *testing.T) string { return buildMetrics(t, "examples/hello") }},
		{"gallery", "ambi Gallery", func(t *testing.T) string { return buildMetrics(t, "examples/gallery") }},
	} {
		t.Run(ex.name, func(t *testing.T) {
			bin := ex.build(t)
			var startups []string
			for range n {
				startups = append(startups, startOnce(t, bin, ex.name, ex.title))
			}
			t.Logf("startup_ms: %s", strings.Join(startups, " "))
		})
	}
}

// startOnce runs the example once and returns its startup_ms.
func startOnce(t *testing.T, bin, name, title string) string {
	t.Helper()
	dir := runDir(t, "startup-"+name)
	phases, err := os.Create(filepath.Join(dir, "phases.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer phases.Close()
	mark := func(p string) {
		fmt.Fprintf(phases, "driver: phase=%s at=%s\n", p, time.Now().Format(time.RFC3339Nano))
	}
	stderr := &lockedBuffer{}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "AMBI_PROFILE="+dir, "AMBI_AGENT=")
	cmd.Stderr = stderr
	mark("launch")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var waitErr error
	exited := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		select {
		case <-exited:
		default:
			_ = cmd.Process.Kill()
			<-exited
		}
	})

	// The profile flushes frames.csv every second.
	deadline := time.Now().Add(30 * time.Second)
	for !recordedFrame(dir) {
		select {
		case <-exited:
			t.Fatalf("%s exited before its first frame: %v\n%s", name, waitErr, stderr)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s recorded no frame within 30s\n%s", name, stderr)
		}
		time.Sleep(100 * time.Millisecond)
	}
	mark("quit")
	if err := quitGracefully(cmd.Process, title); err != nil {
		t.Fatalf("%s: graceful quit: %v", name, err)
	}
	select {
	case <-exited:
	case <-time.After(30 * time.Second):
		t.Fatalf("%s did not quit within 30s\n%s", name, stderr)
	}
	if waitErr != nil {
		t.Fatalf("%s: %v\n%s", name, waitErr, stderr)
	}
	mark("done")

	runs, _ := filepath.Glob(filepath.Join(dir, "*", "run.txt"))
	if len(runs) != 1 {
		t.Fatalf("%s: want one profile session in %s, have %v", name, dir, runs)
	}
	b, err := os.ReadFile(runs[0])
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "startup_ms="); ok {
			return v
		}
	}
	t.Fatalf("%s: run.txt has no startup_ms:\n%s", name, b)
	return ""
}

// recordedFrame reports whether a profile session in dir has a row in
// frames.csv.
func recordedFrame(dir string) bool {
	files, _ := filepath.Glob(filepath.Join(dir, "*", "frames.csv"))
	if len(files) != 1 {
		return false
	}
	b, err := os.ReadFile(files[0])
	return err == nil && strings.Count(string(b), "\n") >= 2
}

// quitGracefully ends an ambi application with one window as a user would,
// without the pointer or the keyboard focus.
func quitGracefully(p *os.Process, title string) error {
	if runtime.GOOS == "linux" {
		return p.Signal(syscall.SIGTERM)
	}
	d, err := inputinject.Open(p.Pid, title, 10*time.Second)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.CloseWindow()
}

// TestLoadLongrun runs the longrun load for AMBI_LOAD_LONGRUN_DURATION
// (default 30m) with AMBI_LOAD_LONGRUN=1, and samples the runner's
// resident set size every 5 s into <run>/rss.csv, for the matrix's memory
// item. Windows has no rss.csv; the item then reports the RSS as untested.
func TestLoadLongrun(t *testing.T) {
	loadTests(t)
	if os.Getenv("AMBI_LOAD_LONGRUN") != "1" {
		t.Skip("set AMBI_LOAD_LONGRUN=1 to run the 30-minute longrun load")
	}
	d := 30 * time.Minute
	if s := os.Getenv("AMBI_LOAD_LONGRUN_DURATION"); s != "" {
		var err error
		if d, err = time.ParseDuration(s); err != nil || d <= 0 {
			t.Fatalf("AMBI_LOAD_LONGRUN_DURATION=%q: want a positive duration", s)
		}
	}
	r := startLoad(t, "longrun", false, "-duration", d.String())
	sampled := make(chan struct{})
	if runtime.GOOS != "windows" {
		go func() {
			defer close(sampled)
			sampleRSS(t, r, 5*time.Second)
		}()
	} else {
		close(sampled)
	}
	out := r.wait(t, d+5*time.Minute)
	<-sampled
	r.checkPhases(t, "measure", "measure-end", "idle", "done")
	r.checkRecorded(t)
	want := int(d / time.Minute)
	m := regexp.MustCompile(`longrun: (\d+) cycles`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("longrun printed no summary:\n%s", out)
	}
	if cycles, _ := strconv.Atoi(m[1]); cycles < want {
		t.Fatalf("longrun: %d cycles, want at least %d:\n%s", cycles, want, out)
	}
}

// sampleRSS writes the resident set size of the run's process to
// <run>/rss.csv every interval until the process exits.
func sampleRSS(t *testing.T, r *loadRun, interval time.Duration) {
	f, err := os.Create(filepath.Join(r.dir, "rss.csv"))
	if err != nil {
		t.Error(err)
		return
	}
	defer f.Close()
	fmt.Fprintln(f, "time_unix_ms,rss_bytes")
	pid := strconv.Itoa(r.cmd.Process.Pid)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		now := time.Now()
		if b, err := exec.Command("ps", "-o", "rss=", "-p", pid).Output(); err == nil {
			if kib, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
				fmt.Fprintf(f, "%d,%d\n", now.UnixMilli(), kib<<10)
			}
		}
		select {
		case <-r.exited:
			return
		case <-tick.C:
		}
	}
}
