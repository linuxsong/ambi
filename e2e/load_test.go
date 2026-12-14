package e2e

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

// The load tests run the representative loads of internal/loads in real
// windows through internal/cmd/load, built with -tags ambi_metrics, and
// drive them with the Agent protocol and platform input injection
// (docs/adr/草案-性能测量与剖析.md §6 1b, D1170). They are a group of their
// own: set AMBI_LOAD_TESTS=1 as well as AMBI_GUI_TESTS=1.
//
// Each run records into its own AMBI_PROFILE directory, <out>/<load>-<n>,
// where <out> is AMBI_LOAD_OUT (a temporary directory when unset) and n
// counts the runs of the load in <out>. Next to the profile session the
// directory holds stdout.txt, the program's output, and phases.txt, the
// phase boundaries the program and the test driver printed:
//
//	<driver>: phase=<name> at=<RFC 3339 time>
//
// AMBI_LOAD_DURATION sets the measured duration of the loads that take one
// (default 5s); the full matrix runs set a longer one.

// loadDuration is the measured duration of a load test run.
func loadDuration(t *testing.T) time.Duration {
	t.Helper()
	s := os.Getenv("AMBI_LOAD_DURATION")
	if s == "" {
		return 5 * time.Second
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		t.Fatalf("AMBI_LOAD_DURATION=%q: want a positive duration", s)
	}
	return d
}

// loadTests skips the test unless the load tests are enabled.
func loadTests(t *testing.T) {
	t.Helper()
	if os.Getenv("AMBI_GUI_TESTS") != "1" || os.Getenv("AMBI_LOAD_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 and AMBI_LOAD_TESTS=1 to run the loads in real windows")
	}
}

// buildLoad returns the load runner built with -tags ambi_metrics.
func buildLoad(t *testing.T) string {
	t.Helper()
	loadTests(t)
	return buildMetrics(t, "internal/cmd/load")
}

// buildMetrics builds the package with -tags ambi_metrics. With
// AMBI_E2E_BIN set it uses the prebuilt <pkg>_metrics binary there, which
// the packaging script builds with -tags ambi_metrics for every literal
// buildMetrics call.
func buildMetrics(t *testing.T, pkg string) string {
	t.Helper()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if dir := os.Getenv("AMBI_E2E_BIN"); dir != "" {
		bin := filepath.Join(dir, strings.ReplaceAll(pkg, "/", "_")+"_metrics"+ext)
		if _, err := os.Stat(bin); err != nil {
			t.Fatal(err)
		}
		return bin
	}
	bin := filepath.Join(t.TempDir(), filepath.Base(pkg)+ext)
	cmd := exec.Command("go", "build", "-tags", "ambi_metrics", "-o", bin, "github.com/linuxsong/ambi/"+pkg)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("build %s (-tags ambi_metrics): %v", pkg, err)
	}
	return bin
}

// runDir creates the next run directory of the load, <out>/<name>-<n>.
func runDir(t *testing.T, name string) string {
	t.Helper()
	out := os.Getenv("AMBI_LOAD_OUT")
	if out == "" {
		out = t.TempDir()
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	for n := 1; ; n++ {
		dir := filepath.Join(out, fmt.Sprintf("%s-%d", name, n))
		if err := os.Mkdir(dir, 0o755); err == nil {
			return dir
		} else if !os.IsExist(err) {
			t.Fatal(err)
		}
	}
}

// loadRun is one run of a load.
type loadRun struct {
	name   string
	dir    string // AMBI_PROFILE: the run's own directory
	cmd    *exec.Cmd
	app    *app // the Agent session, nil without one
	stderr *lockedBuffer

	mu      sync.Mutex
	phases  *os.File
	scanned chan struct{} // closed when stdout reaches EOF
	exited  chan struct{}
	exitErr error
}

// startLoad starts the load runner with -load name and args in a new run
// directory. With withAgent set the runner serves the Agent protocol on a
// private socket and the run's app is connected to it; stdout stays free
// for the phase boundaries either way.
func startLoad(t *testing.T, name string, withAgent bool, args ...string) *loadRun {
	t.Helper()
	bin := buildLoad(t)
	r := &loadRun{name: name, dir: runDir(t, name), stderr: &lockedBuffer{}, scanned: make(chan struct{}), exited: make(chan struct{})}
	var err error
	if r.phases, err = os.Create(filepath.Join(r.dir, "phases.txt")); err != nil {
		t.Fatal(err)
	}
	stdout, err := os.Create(filepath.Join(r.dir, "stdout.txt"))
	if err != nil {
		t.Fatal(err)
	}
	r.cmd = exec.Command(bin, append([]string{"-load", name}, args...)...)
	env := append(os.Environ(), "AMBI_PROFILE="+r.dir)
	var sock string
	if withAgent {
		// A short path: Unix socket paths are limited to about 100 bytes.
		sockDir, err := os.MkdirTemp("", "ambi-load")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		sock = filepath.Join(sockDir, "a.sock")
		env = append(env, "AMBI_AGENT=unix:"+sock)
	} else {
		env = append(env, "AMBI_AGENT=")
	}
	r.cmd.Env = env
	r.cmd.Stderr = io.MultiWriter(os.Stderr, r.stderr)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.cmd.Stdout = pw
	if err := r.cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		t.Fatal(err)
	}
	_ = pw.Close()
	go func() {
		defer close(r.scanned)
		defer stdout.Close()
		s := bufio.NewScanner(pr)
		for s.Scan() {
			line := s.Text()
			fmt.Fprintln(stdout, line)
			if strings.Contains(line, ": phase=") {
				r.writePhase(line)
			}
		}
		_ = pr.Close()
	}()
	go func() {
		r.exitErr = r.cmd.Wait()
		close(r.exited)
	}()
	t.Cleanup(func() {
		select {
		case <-r.exited:
		default:
			_ = r.cmd.Process.Kill()
			<-r.exited
		}
		<-r.scanned
		r.mu.Lock()
		_ = r.phases.Close()
		r.mu.Unlock()
	})
	if withAgent {
		r.app = r.connect(t, sock)
	}
	return r
}

// connect waits for the runner's Agent socket and opens a session on it.
func (r *loadRun) connect(t *testing.T, sock string) *app {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		conn, err := net.DialTimeout("unix", sock, 100*time.Millisecond)
		if err == nil {
			t.Cleanup(func() { _ = conn.Close() })
			a := &app{cmd: r.cmd, c: agent.NewClient(conn, conn), waitDone: make(chan struct{})}
			go func() {
				<-r.exited
				a.waitErr = r.exitErr
				close(a.waitDone)
			}()
			a.hello(t)
			return a
		}
		select {
		case <-r.exited:
			t.Fatalf("%s exited before opening its Agent socket: %v\n%s", r.name, r.exitErr, r.stderr)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not open its Agent socket: %v\n%s", r.name, err, r.stderr)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (r *loadRun) writePhase(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintln(r.phases, line)
}

// phase records a phase boundary of the test driver.
func (r *loadRun) phase(name string) {
	r.writePhase(fmt.Sprintf("driver: phase=%s at=%s", name, time.Now().Format(time.RFC3339Nano)))
}

// wait waits up to timeout for the runner to exit on its own and fails the
// test unless it exits cleanly. It returns the runner's output.
func (r *loadRun) wait(t *testing.T, timeout time.Duration) string {
	t.Helper()
	select {
	case <-r.exited:
	case <-time.After(timeout):
		t.Fatalf("%s did not finish within %v\n%s", r.name, timeout, r.stderr)
	}
	<-r.scanned
	if r.exitErr != nil {
		t.Fatalf("%s: %v\n%s", r.name, r.exitErr, r.stderr)
	}
	out, err := os.ReadFile(filepath.Join(r.dir, "stdout.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// session returns the profile session directory the run recorded into.
func (r *loadRun) session(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) != 1 {
		t.Fatalf("%s: want one profile session in %s, have %v", r.name, r.dir, dirs)
	}
	return filepath.Join(r.dir, dirs[0])
}

// presented waits until the run's window has presented a frame. Unlike
// app.observe it does not wait for the UI to be idle, which a load being
// driven never is.
func (r *loadRun) presented(t *testing.T) agent.ObserveResult {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		obs, err := r.app.c.Observe(agent.ObserveParams{})
		if err == nil && obs.Frame > 0 {
			return obs
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s presented no frame: %v\n%s", r.name, err, r.stderr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// checkPhases fails the test unless phases.txt records the named phases in
// order.
func (r *loadRun) checkPhases(t *testing.T, want ...string) {
	t.Helper()
	r.mu.Lock()
	b, err := os.ReadFile(r.phases.Name())
	r.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	at := 0
	for _, p := range want {
		i := strings.Index(text[at:], "phase="+p+" ")
		if i < 0 {
			t.Fatalf("%s: phase %s missing or out of order in phases.txt:\n%s", r.name, p, text)
		}
		at += i + 1
	}
}

// checkRecorded fails the test unless the run's profile session holds
// frames.
func (r *loadRun) checkRecorded(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.session(t), "frames.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(b), "\n"); lines < 2 {
		t.Fatalf("%s: frames.csv has no frames", r.name)
	}
}

// TestLoadTrading runs the trading workstation (D1804) with its default
// cell rate, then its idle tail.
func TestLoadTrading(t *testing.T) {
	d := loadDuration(t)
	r := startLoad(t, "trading", true, "-duration", d.String())
	if obs := r.presented(t); obs.Tree == nil || len(obs.Tree.Children) == 0 {
		t.Fatal("trading: the Agent tree is empty")
	}
	out := r.wait(t, d+time.Minute)
	r.checkPhases(t, "measure", "measure-end", "idle", "done")
	r.checkRecorded(t)
	if !strings.Contains(out, "trading: ") {
		t.Fatalf("trading printed no summary:\n%s", out)
	}
}

// TestLoadImageHot runs the hot image list (ADR-045 fixed scroll trace).
func TestLoadImageHot(t *testing.T) {
	d := loadDuration(t)
	r := startLoad(t, "image-hot", false, "-duration", d.String())
	r.wait(t, d+2*time.Minute)
	r.checkPhases(t, "warmup", "measure", "measure-end", "idle", "done")
	r.checkRecorded(t)
}

// runPaced runs a load that moves by itself (D1176) for the measured
// duration and checks its phases and summary.
func runPaced(t *testing.T, name string) string {
	t.Helper()
	d := loadDuration(t)
	r := startLoad(t, name, false, "-duration", d.String())
	out := r.wait(t, d+2*time.Minute)
	r.checkPhases(t, "measure", "measure-end", "idle", "done")
	r.checkRecorded(t)
	if !strings.Contains(out, name+": ") || strings.Contains(out, " 0 ticks") {
		t.Fatalf("%s did not step:\n%s", name, out)
	}
	return out
}

// TestLoadMotion runs the animation load: entering, leaving and moving
// tiles with layout animation and a looping spinner.
func TestLoadMotion(t *testing.T) { runPaced(t, "motion") }

// TestLoadRebuild runs the whole-tree rebuild load: page switches and new
// windows.
func TestLoadRebuild(t *testing.T) {
	if out := runPaced(t, "rebuild"); strings.Contains(out, " 0 secondary windows") {
		t.Fatalf("rebuild opened no window:\n%s", out)
	}
}

// TestLoadResize runs the window load: SetSize every refresh interval
// along a triangle wave between the load's minimum and maximum size.
func TestLoadResize(t *testing.T) { runPaced(t, "resize") }

// TestLoadIdle shows a static window through the idle tail.
func TestLoadIdle(t *testing.T) {
	r := startLoad(t, "idle", false)
	r.wait(t, 2*time.Minute)
	r.checkPhases(t, "idle", "done")
	r.checkRecorded(t)
}
