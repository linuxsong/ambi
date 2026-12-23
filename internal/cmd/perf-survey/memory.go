package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	buildDefault = "default"
	buildMetrics = "metrics" // -tags ambi_metrics, run with AMBI_PROFILE
)

type memOptions struct {
	at   []time.Duration
	n    int
	out  string
	root string
}

type memTarget struct {
	label string // as given, such as logviewer:-generate=1000000
	name  string // the example
	args  []string
}

type memSample struct {
	run    int
	target string
	build  string
	at     time.Duration
	err    string

	// Bytes. footprint is phys_footprint on macOS and Rss + Swap on Linux; peak
	// is phys_footprint_peak on macOS, 0 on Linux.
	footprint, peak float64
	categories      map[string]memCategory

	// From metrics.csv, for the metrics build: the Go live heap, the
	// memory the Go runtime holds (all it mapped less what it released),
	// the rest of the footprint, the heap goal, GC cycles and the seconds
	// since the last one, at the metrics sample time.
	hasMetrics          bool
	metricsAt           float64
	live, goHeld, nonGo float64
	heapGoal, gcCycles  float64
	sinceGC             float64

	load1 float64
}

// A memCategory is a footprint category on macOS or a smaps_rollup field
// on Linux (bytes only). On macOS bytes is footprint's dirty, which already
// includes swapped (compressed or paged-out) memory and is what
// phys_footprint counts; swapped is that part of it.
type memCategory struct {
	bytes, swapped, clean float64
	regions               int
}

func runMemory(args []string) error {
	var o memOptions
	var at string
	flags := flag.NewFlagSet("memory", flag.ExitOnError)
	flags.StringVar(&at, "at", "10s,200s", "sample times after start, comma separated")
	flags.IntVar(&o.n, "n", 1, "runs of each target and build")
	flags.StringVar(&o.out, "out", "", "output directory (required)")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "usage: perf-survey memory -out dir [flags] [target ...]")
		flags.PrintDefaults()
	}
	flags.Parse(args)
	if o.out == "" || o.n < 1 {
		flags.Usage()
		os.Exit(2)
	}
	for _, s := range strings.Split(at, ",") {
		d, err := time.ParseDuration(strings.TrimSpace(s))
		if err != nil || d <= 0 {
			return fmt.Errorf("bad -at time %q", s)
		}
		o.at = append(o.at, d)
	}
	slices.Sort(o.at)
	var err error
	if o.out, err = filepath.Abs(o.out); err != nil {
		return err
	}
	if o.root, _, err = moduleRoot(); err != nil {
		return err
	}
	labels := flags.Args()
	if len(labels) == 0 {
		labels = []string{"hello", "todo", "gallery", "logviewer:-generate=1000000"}
	}
	var targets []memTarget
	for _, l := range labels {
		targets = append(targets, parseTarget(l))
	}
	for _, sub := range []string{"bin", "log", "profile"} {
		if err := os.MkdirAll(filepath.Join(o.out, sub), 0o755); err != nil {
			return err
		}
	}
	env := environment(o.root)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	built := map[string]bool{}
	for _, t := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if built[t.name] {
			continue
		}
		built[t.name] = true
		fmt.Fprintf(os.Stderr, "build %s\n", t.name)
		if _, err := commandContext(ctx, "go", "build", "-o", binaryPath(o, t, buildDefault), "./examples/"+t.name); err != nil {
			return err
		}
		if _, err := commandContext(ctx, "go", "build", "-tags", "ambi_metrics", "-o", binaryPath(o, t, buildMetrics), "./examples/"+t.name); err != nil {
			return err
		}
	}

	var samples []*memSample
	var loads []string
	for run := 1; run <= o.n; run++ {
		for _, t := range targets {
			for _, b := range []string{buildDefault, buildMetrics} {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				loads = append(loads, fmt.Sprintf("run %d %s %s: %s", run, t.label, b, busiestProcesses()))
				got := measureProcess(ctx, o, t, b, run)
				samples = append(samples, got...)
				for _, s := range got {
					fmt.Fprintf(os.Stderr, "run %d %s %s %s: footprint %s live %s %s\n", run, t.label, b, s.at, formatMiB(s.footprint), formatMiB(s.live), s.err)
				}
				if err := sleepContext(ctx, 5*time.Second); err != nil {
					return err
				}
			}
		}
	}

	if err := writeMemoryCSV(filepath.Join(o.out, "memory.csv"), samples); err != nil {
		return err
	}
	if err := writeCategoriesCSV(filepath.Join(o.out, "categories.csv"), samples); err != nil {
		return err
	}
	var summary bytes.Buffer
	writeMemorySummary(&summary, o, env, targets, samples, loads)
	if err := os.WriteFile(filepath.Join(o.out, "summary.md"), summary.Bytes(), 0o644); err != nil {
		return err
	}
	for _, s := range samples {
		if s.err != "" {
			return errFailed
		}
	}
	return nil
}

// parseTarget reads "name" or "name:arg,arg".
func parseTarget(label string) memTarget {
	name, rest, _ := strings.Cut(label, ":")
	t := memTarget{label: label, name: name}
	if rest != "" {
		t.args = strings.Split(rest, ",")
	}
	return t
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func binaryPath(o memOptions, t memTarget, build string) string {
	p := filepath.Join(o.out, "bin", t.name)
	if build == buildMetrics {
		p += "-metrics"
	}
	return p + binarySuffix(runtime.GOOS)
}

func terminateProcess(proc *os.Process, done <-chan struct{}, grace time.Duration) {
	select {
	case <-done:
		return
	default:
	}
	if grace > 0 {
		if err := proc.Signal(syscall.SIGTERM); err != nil {
			_ = proc.Kill()
			<-done
			return
		}
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-done:
			return
		case <-timer.C:
		}
	}
	_ = proc.Kill()
	<-done
}

func waitForSample(ctx context.Context, done <-chan struct{}, watch *time.Ticker, due time.Time, logPath string) (exited bool, startupErr string, canceled bool) {
	timer := time.NewTimer(time.Until(due))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false, "", true
		case <-done:
			return true, startupFailure(logPath), false
		case <-watch.C:
			if msg := startupFailure(logPath); msg != "" {
				return false, msg, false
			}
		case <-timer.C:
			return false, "", false
		}
	}
}

// measureProcess starts a build of a target, samples it at each -at time
// and stops it.
func measureProcess(ctx context.Context, o memOptions, t memTarget, build string, run int) []*memSample {
	cmd := exec.CommandContext(ctx, binaryPath(o, t, build), t.args...)
	// Let terminateProcess handle graceful SIGTERM and timed Kill escalation.
	cmd.Cancel = func() error { return nil }
	return measureProcessCmd(ctx, o, t, build, run, cmd, 15*time.Second)
}

func measureProcessCmd(ctx context.Context, o memOptions, t memTarget, build string, run int, cmd *exec.Cmd, grace time.Duration) []*memSample {
	var samples []*memSample
	for _, at := range o.at {
		samples = append(samples, &memSample{run: run, target: t.label, build: build, at: at})
	}
	fail := func(from int, msg string) []*memSample {
		for _, s := range samples[from:] {
			s.err = msg
		}
		return samples
	}
	name := fmt.Sprintf("%s-%s-%d", slug(t.label), build, run)
	logFile, err := os.Create(filepath.Join(o.out, "log", name+".txt"))
	if err != nil {
		return fail(0, err.Error())
	}
	defer logFile.Close()
	cmd.Dir = o.root
	cmd.Stdout, cmd.Stderr = logFile, logFile
	var environ []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, profileEnv+"=") && !strings.HasPrefix(e, gpuErrorDialogEnv+"=") {
			environ = append(environ, e)
		}
	}
	// A failed start must not leave a modal alert on the screen of a
	// shared machine.
	environ = append(environ, gpuErrorDialogEnv+"=0")
	profileDir := filepath.Join(o.out, "profile", name)
	if build == buildMetrics {
		environ = append(environ, profileEnv+"="+profileDir)
	}
	cmd.Env = environ
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return fail(0, err.Error())
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	defer terminateProcess(cmd.Process, done, grace)
	watch := time.NewTicker(250 * time.Millisecond)
	defer watch.Stop()
	for i, s := range samples {
		exited, msg, canceled := waitForSample(ctx, done, watch, start.Add(s.at), logFile.Name())
		if canceled {
			return fail(i, ctx.Err().Error())
		}
		if exited {
			if msg != "" {
				return fail(0, msg)
			}
			return fail(i, fmt.Sprintf("exited after %s: %v", time.Since(start).Round(time.Second), waitErr))
		}
		if msg != "" {
			terminateProcess(cmd.Process, done, 0)
			return fail(0, msg)
		}
		s.load1 = load1()
		if err := sampleFootprint(ctx, s, pid); err != nil {
			s.err = err.Error()
			if ctx.Err() != nil {
				return fail(i, ctx.Err().Error())
			}
		}
		if build == buildMetrics {
			if err := sampleMetricsCSV(s, profileDir, pid); err != nil && s.err == "" {
				s.err = err.Error()
			}
		}
	}
	if msg := startupFailure(logFile.Name()); msg != "" {
		terminateProcess(cmd.Process, done, 0)
		return fail(0, msg)
	}
	return samples
}

// startupFailures are log lines of an example that started without its
// GPU device or native libraries. Such a run measures something else, and
// its process is killed at once.
var startupFailures = []struct{ text, fix string }{
	{"library not found", "run scripts/fetch-wgpu.sh"},
	{"AccessKit unavailable", "run scripts/fetch-accesskit.sh"},
	{"graphics device", "see the log"},
	{"gpu library:", "see the log"},
}

// startupFailure returns why the log at path shows a failed start, or "".
func startupFailure(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, f := range startupFailures {
		if bytes.Contains(data, []byte(f.text)) {
			return f.text + "; " + f.fix
		}
	}
	return ""
}

const (
	profileEnv        = "AMBI_PROFILE"
	gpuErrorDialogEnv = "AMBI_GPU_ERROR_DIALOG"
)

func sampleFootprint(ctx context.Context, s *memSample, pid int) error {
	switch runtime.GOOS {
	case "darwin":
		f, err := os.CreateTemp("", "perf-survey-footprint-*.json")
		if err != nil {
			return err
		}
		path := f.Name()
		f.Close()
		defer os.Remove(path)
		if _, err := commandContext(ctx, "footprint", "-j", path, "-p", strconv.Itoa(pid)); err != nil {
			return fmt.Errorf("footprint: %v", firstLine(err.Error()))
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return parseFootprint(s, data)
	case "linux":
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", pid))
		if err != nil {
			return err
		}
		return parseSmapsRollup(s, data)
	}
	return fmt.Errorf("no footprint sampling on %s", runtime.GOOS)
}

// parseFootprint reads the JSON footprint -j writes for one process.
func parseFootprint(s *memSample, data []byte) error {
	var doc struct {
		BytesPerUnit float64 `json:"bytes per unit"`
		Processes    []struct {
			Footprint  float64 `json:"footprint"`
			Categories map[string]struct {
				Dirty, Swapped, Clean float64
				Regions               int
			} `json:"categories"`
			Auxiliary struct {
				PhysFootprint     float64 `json:"phys_footprint"`
				PhysFootprintPeak float64 `json:"phys_footprint_peak"`
			} `json:"auxiliary"`
		} `json:"processes"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("footprint: %v", err)
	}
	if len(doc.Processes) != 1 {
		return fmt.Errorf("footprint: %d processes", len(doc.Processes))
	}
	unit := doc.BytesPerUnit
	if unit == 0 {
		unit = 1
	}
	p := doc.Processes[0]
	s.footprint, s.peak = p.Auxiliary.PhysFootprint*unit, p.Auxiliary.PhysFootprintPeak*unit
	if s.footprint == 0 {
		s.footprint = p.Footprint * unit
	}
	s.categories = map[string]memCategory{}
	for name, c := range p.Categories {
		s.categories[name] = memCategory{bytes: c.Dirty * unit, swapped: c.Swapped * unit, clean: c.Clean * unit, regions: c.Regions}
	}
	return nil
}

// parseSmapsRollup reads /proc/<pid>/smaps_rollup, whose fields are in kB.
func parseSmapsRollup(s *memSample, data []byte) error {
	s.categories = map[string]memCategory{}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		v, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			continue
		}
		s.categories[strings.TrimSuffix(fields[0], ":")] = memCategory{bytes: v * 1024}
	}
	rss, ok := s.categories["Rss"]
	if !ok {
		return fmt.Errorf("smaps_rollup: no Rss")
	}
	s.footprint = rss.bytes + s.categories["Swap"].bytes
	return nil
}

// sampleMetricsCSV reads the metrics.csv of the process's profile run,
// <dir>/<program>-<time>-<pid>.
func sampleMetricsCSV(s *memSample, dir string, pid int) error {
	runs, _ := filepath.Glob(filepath.Join(dir, "*-"+strconv.Itoa(pid)))
	if len(runs) != 1 {
		return fmt.Errorf("%d profile runs for pid %d in %s", len(runs), pid, dir)
	}
	data, err := os.ReadFile(filepath.Join(runs[0], "metrics.csv"))
	if err != nil {
		return err
	}
	return parseMetricsCSV(s, data)
}

// parseMetricsCSV takes the last complete row of metrics.csv; the file is
// flushed once a second, so a last line may be cut short.
func parseMetricsCSV(s *memSample, data []byte) error {
	if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
		data = data[:i+1]
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		return fmt.Errorf("metrics.csv: %v", err)
	}
	if len(records) < 2 {
		return fmt.Errorf("metrics.csv: no samples")
	}
	col := map[string]int{}
	for i, name := range records[0] {
		col[name] = i
	}
	value := func(row []string, name string) (float64, error) {
		i, ok := col[name]
		if !ok || i >= len(row) {
			return 0, fmt.Errorf("metrics.csv: no %s", name)
		}
		return strconv.ParseFloat(row[i], 64)
	}
	last := records[len(records)-1]
	get := func(name string) float64 {
		v, e := value(last, name)
		if e != nil && err == nil {
			err = e
		}
		return v
	}
	s.metricsAt = get("t_s")
	s.live = get("/gc/heap/live:bytes")
	s.goHeld = get("/memory/classes/total:bytes") - get("/memory/classes/heap/released:bytes")
	s.heapGoal = get("/gc/heap/goal:bytes")
	s.gcCycles = get("/gc/cycles/total:gc-cycles")
	if err != nil {
		return err
	}
	since := s.metricsAt
	for _, row := range records[1:] {
		c, e := value(row, "/gc/cycles/total:gc-cycles")
		if e == nil && c == s.gcCycles {
			if t, e := value(row, "t_s"); e == nil {
				since = s.metricsAt - t
				break
			}
		}
	}
	s.sinceGC = since
	s.nonGo = max(0, s.footprint-s.goHeld)
	s.hasMetrics = true
	return nil
}

// load1 returns the one-minute load average, NaN if unknown.
func load1() float64 {
	var text string
	switch runtime.GOOS {
	case "darwin":
		out, err := command("sysctl", "-n", "vm.loadavg")
		if err != nil {
			return math.NaN()
		}
		text = strings.Trim(strings.TrimSpace(out), "{ }")
	case "linux":
		data, err := os.ReadFile("/proc/loadavg")
		if err != nil {
			return math.NaN()
		}
		text = string(data)
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return math.NaN()
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return math.NaN()
	}
	return v
}

// busiestProcesses lists the processes using the most CPU, which on a
// shared machine say what ran beside the measurement.
func busiestProcesses() string {
	var out string
	var err error
	if runtime.GOOS == "linux" {
		out, err = command("ps", "-eo", "%cpu=,rss=,comm=", "--sort=-%cpu")
	} else {
		out, err = command("ps", "-A", "-r", "-o", "%cpu=,rss=,comm=")
	}
	if err != nil {
		return "?"
	}
	var procs []string
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		procs = append(procs, fmt.Sprintf("%s%% %s", fields[0], filepath.Base(strings.Join(fields[2:], " "))))
		if len(procs) == 5 {
			break
		}
	}
	return fmt.Sprintf("load %.2f; %s", load1(), strings.Join(procs, ", "))
}

func writeMemoryCSV(path string, samples []*memSample) error {
	records := [][]string{{"run", "target", "build", "at_s", "error", "footprint_bytes", "peak_bytes", "live_bytes", "go_held_bytes",
		"non_go_bytes", "heap_goal_bytes", "gc_cycles", "since_gc_s", "metrics_at_s", "load1"}}
	for _, s := range samples {
		rec := []string{strconv.Itoa(s.run), s.target, s.build, num(s.at.Seconds()), s.err, num(s.footprint), num(s.peak)}
		if s.hasMetrics {
			rec = append(rec, num(s.live), num(s.goHeld), num(s.nonGo), num(s.heapGoal), num(s.gcCycles), num(s.sinceGC), num(s.metricsAt))
		} else {
			rec = append(rec, "", "", "", "", "", "", "")
		}
		records = append(records, append(rec, num(s.load1)))
	}
	return writeCSV(path, records)
}

func writeCategoriesCSV(path string, samples []*memSample) error {
	records := [][]string{{"run", "target", "build", "at_s", "category", "bytes", "swapped_bytes", "clean_bytes", "regions"}}
	for _, s := range samples {
		names := make([]string, 0, len(s.categories))
		for name := range s.categories {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			c := s.categories[name]
			records = append(records, []string{strconv.Itoa(s.run), s.target, s.build, num(s.at.Seconds()), name, num(c.bytes), num(c.swapped), num(c.clean), strconv.Itoa(c.regions)})
		}
	}
	return writeCSV(path, records)
}

func writeMemorySummary(w *bytes.Buffer, o memOptions, env []string, targets []memTarget, samples []*memSample, loads []string) {
	fmt.Fprintf(w, "# Memory survey\n\n")
	for _, line := range env {
		fmt.Fprintf(w, "- %s\n", line)
	}
	primary := "phys_footprint (footprint -j)"
	if runtime.GOOS == "linux" {
		primary = "Rss + Swap (/proc/<pid>/smaps_rollup)"
	}
	fmt.Fprintf(w, "- footprint: %s; %d runs of each target and build, one process at a time\n", primary, o.n)
	fmt.Fprintf(w, "\nMiB. With more than one run, the median and the range. Go held is /memory/classes/total less heap/released; non-Go is max(0, footprint - Go held), a lower bound when footprint excludes swapped or unmapped memory.\n\n")
	fmt.Fprintf(w, "| target | build | at | footprint | peak | live heap | Go held | non-Go | heap goal | since GC | load1 |\n")
	fmt.Fprintf(w, "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	type key struct {
		target, build string
		at            time.Duration
	}
	pick := func(k key) []*memSample {
		var out []*memSample
		for _, s := range samples {
			if s.target == k.target && s.build == k.build && s.at == k.at && s.err == "" {
				out = append(out, s)
			}
		}
		return out
	}
	stat := func(in []*memSample, f func(*memSample) float64) string {
		if len(in) == 0 {
			return "-"
		}
		var v []float64
		for _, s := range in {
			v = append(v, f(s))
		}
		slices.Sort(v)
		m := median(v)
		if len(v) == 1 {
			return formatMiB(m)
		}
		return fmt.Sprintf("%s (%s–%s)", formatMiB(m), formatMiB(v[0]), formatMiB(v[len(v)-1]))
	}
	for _, t := range targets {
		for _, b := range []string{buildDefault, buildMetrics} {
			for _, at := range o.at {
				in := pick(key{t.label, b, at})
				metricsCol := func(f func(*memSample) float64) string {
					if b != buildMetrics {
						return ""
					}
					return stat(in, f)
				}
				since, load := "-", "-"
				if len(in) > 0 {
					var l []float64
					for _, s := range in {
						l = append(l, s.load1)
					}
					slices.Sort(l)
					load = fmt.Sprintf("%.1f", median(l))
					if b == buildMetrics {
						since = fmt.Sprintf("%.0f s", in[len(in)-1].sinceGC)
					} else {
						since = ""
					}
				}
				fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", t.label, b, at,
					stat(in, func(s *memSample) float64 { return s.footprint }),
					stat(in, func(s *memSample) float64 { return s.peak }),
					metricsCol(func(s *memSample) float64 { return s.live }),
					metricsCol(func(s *memSample) float64 { return s.goHeld }),
					metricsCol(func(s *memSample) float64 { return s.nonGo }),
					metricsCol(func(s *memSample) float64 { return s.heapGoal }),
					since, load)
			}
		}
	}

	last := o.at[len(o.at)-1]
	fmt.Fprintf(w, "\n## Metrics build less default build at %s\n\n", last)
	for _, t := range targets {
		d, m := pick(key{t.label, buildDefault, last}), pick(key{t.label, buildMetrics, last})
		if len(d) == 0 || len(m) == 0 {
			continue
		}
		fp := func(in []*memSample) float64 {
			var v []float64
			for _, s := range in {
				v = append(v, s.footprint)
			}
			slices.Sort(v)
			return median(v)
		}
		fmt.Fprintf(w, "- %s: %+.1f MiB\n", t.label, (fp(m)-fp(d))/(1<<20))
	}

	fmt.Fprintf(w, "\n## Largest categories at %s, default build\n", last)
	for _, t := range targets {
		in := pick(key{t.label, buildDefault, last})
		if len(in) == 0 {
			continue
		}
		byName := map[string][]float64{}
		for _, s := range in {
			for name, c := range s.categories {
				byName[name] = append(byName[name], c.bytes)
			}
		}
		type cat struct {
			name  string
			bytes float64
		}
		var cats []cat
		for name, v := range byName {
			slices.Sort(v)
			cats = append(cats, cat{name, median(v)})
		}
		slices.SortFunc(cats, func(a, b cat) int { return cmp.Or(cmp.Compare(b.bytes, a.bytes), cmp.Compare(a.name, b.name)) })
		fmt.Fprintf(w, "\n%s:", t.label)
		for _, c := range cats[:min(8, len(cats))] {
			fmt.Fprintf(w, " %s %s;", c.name, formatMiB(c.bytes))
		}
		fmt.Fprintln(w)
	}

	fmt.Fprintf(w, "\n## Busiest processes before each run\n\n")
	for _, l := range loads {
		fmt.Fprintf(w, "- %s\n", l)
	}
	fmt.Fprintf(w, "\n## Failed samples\n\n")
	failed := 0
	for _, s := range samples {
		if s.err != "" {
			fmt.Fprintf(w, "- run %d %s %s %s: %s\n", s.run, s.target, s.build, s.at, s.err)
			failed++
		}
	}
	if failed == 0 {
		fmt.Fprintf(w, "None.\n")
	}
}

// median of sorted values.
func median(v []float64) float64 {
	n := len(v)
	if n == 0 {
		return math.NaN()
	}
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

func formatMiB(b float64) string { return fmt.Sprintf("%.1f", b/(1<<20)) }
