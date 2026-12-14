// Command perf-survey runs the phase 0 survey of
// docs/adr/草案-性能测量与剖析.md (D1163): the steady state allocations of
// every benchmark, summed by module, and the resident memory and Go live
// heap of the examples.
//
//	go run ./internal/cmd/perf-survey allocations -out dir [-k1 10] [-k2 40] [-bench re] [-j 4] [-timeout 10m] [-top 10] [-reuse] [packages]
//	go run ./internal/cmd/perf-survey memory -out dir [-at 10s,200s] [-n 1] [target ...]
//
// allocations compiles the test binary of each package with benchmarks
// and runs each leaf benchmark twice, -benchtime K1x and K2x, with
// -memprofilerate 1. Both processes do the same setup and warm-up, so the
// difference of their memory profiles is K2-K1 steady state iterations.
// Each allocation goes to the innermost frame of this module (pprof
// -show), and the file of that frame names its module (moduleOf).
// Benchmarks fall in two groups, frame and non-frame (groupOf); within a
// group every benchmark weighs one op. It writes benchmarks.csv,
// functions.csv, files.csv and summary.md to -out, keeps the profiles and
// logs there, and exits 1 if a benchmark failed. -bench matches top-level
// benchmark names; packages default to the whole module without
// internal/cmd. With -reuse it summarizes the binaries, logs and profiles
// of an earlier run in -out again without running anything.
//
// memory builds each example twice, as is and with -tags ambi_metrics,
// runs the builds one at a time with a real window, and samples each
// process at the -at times: the footprint on macOS (footprint -j), the
// resident set on Linux (/proc/<pid>/smaps_rollup). The default late
// sample comes after the runtime's forced GC, which runs once two minutes
// pass without a GC, and the scavenging that follows it, so an idle
// process shows the heap it keeps rather than the garbage of its startup.
// The metrics build
// runs with AMBI_PROFILE, and its metrics.csv gives the Go live heap and
// the memory the Go runtime holds. A target is an example name with
// optional arguments after a colon, separated by commas, such as
// logviewer:-generate=1000000; the default targets are hello, todo,
// gallery and logviewer with a million lines. It writes memory.csv,
// categories.csv and summary.md to -out and exits 1 if a sample failed.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// errFailed reports that the survey ran but some benchmark or sample
// failed; the outputs list which.
var errFailed = errors.New("some runs failed; see summary.md")

func main() {
	usage := func() {
		fmt.Fprintln(os.Stderr, "usage: perf-survey allocations|memory [flags] [args]")
		os.Exit(2)
	}
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "allocations":
		err = runAllocations(os.Args[2:])
	case "memory":
		err = runMemory(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "perf-survey:", err)
		os.Exit(1)
	}
}

// moduleRoot returns the directory and path of the main module.
func moduleRoot() (dir, path string, err error) {
	out, err := command("go", "list", "-m", "-f", "{{.Dir}}\t{{.Path}}")
	if err != nil {
		return "", "", err
	}
	dir, path, ok := strings.Cut(strings.TrimSpace(out), "\t")
	if !ok {
		return "", "", fmt.Errorf("go list -m: unexpected output %q", out)
	}
	return dir, path, nil
}

// command runs a command and returns its standard output.
func command(name string, args ...string) (string, error) {
	var out, stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, stderr.String())
	}
	return out.String(), nil
}

// environment describes the machine and the checkout for the summaries:
// the survey runs on a shared machine, so the load at the time matters.
func environment(root string) []string {
	try := func(name string, args ...string) string {
		out, err := command(name, args...)
		if err != nil {
			return "?"
		}
		return strings.Join(strings.Fields(out), " ")
	}
	commit := try("git", "-C", root, "rev-parse", "HEAD")
	if dirty := try("git", "-C", root, "status", "--porcelain"); dirty != "" && dirty != "?" {
		commit += " (uncommitted changes)"
	}
	lines := []string{
		"date: " + time.Now().Format(time.RFC3339),
		"commit: " + commit,
		"go: " + runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH,
		fmt.Sprintf("cpus: %d", runtime.NumCPU()),
	}
	switch runtime.GOOS {
	case "darwin":
		lines = append(lines,
			"cpu: "+try("sysctl", "-n", "machdep.cpu.brand_string"),
			"memory: "+try("sysctl", "-n", "hw.memsize")+" bytes",
			"os: "+try("sw_vers", "-productVersion")+" ("+try("sw_vers", "-buildVersion")+")",
			"power: "+try("pmset", "-g", "batt"),
		)
	case "linux":
		lines = append(lines, "os: "+try("uname", "-sr"))
	}
	return append(lines, "uptime: "+try("uptime"))
}
