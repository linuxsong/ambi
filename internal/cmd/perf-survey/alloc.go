package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type allocOptions struct {
	k1, k2  int
	bench   *regexp.Regexp
	jobs    int
	timeout time.Duration
	top     int
	out     string
	reuse   bool
	cpu     int    // -test.cpu, so result names end in -cpu
	show    string // pprof -show: frames of this module
	root    string
}

type benchPackage struct {
	importPath string
	dir        string
	binary     string
}

// A leaf is a benchmark without sub-benchmarks, the unit the survey
// measures.
type leaf struct {
	pkg     *benchPackage
	name    string // full name without the -cpu suffix
	group   string
	status  string // ok, skip or fail
	note    string
	elapsed time.Duration

	iterations int // K2-K1
	// Per op, from the profiles: the total, the part no frame of this
	// module allocated, and the part each function of this module did.
	bytes, objects                         float64
	unattributedBytes, unattributedObjects float64
	funcs                                  map[funcKey]*funcCost
	// Per op, the steady state from -benchmem: (K2*B2-K1*B1)/(K2-K1).
	benchBytes, benchAllocs float64
	// Why the profile does not stand for the timed loop (see
	// disagreement); such a leaf stays out of the shares and the
	// function tables.
	excluded string
}

type funcKey struct{ name, file string }

type funcCost struct{ bytes, objects float64 }

func runAllocations(args []string) error {
	var o allocOptions
	var bench string
	flags := flag.NewFlagSet("allocations", flag.ExitOnError)
	flags.IntVar(&o.k1, "k1", 10, "iterations of the first run of each benchmark")
	flags.IntVar(&o.k2, "k2", 40, "iterations of the second run of each benchmark")
	flags.StringVar(&bench, "bench", ".", "run the top-level benchmarks whose name matches this regexp")
	flags.IntVar(&o.jobs, "j", 4, "top-level benchmarks to run at once")
	flags.DurationVar(&o.timeout, "timeout", 10*time.Minute, "time limit of each test binary run")
	flags.IntVar(&o.top, "top", 10, "functions per module and group in summary.md")
	flags.StringVar(&o.out, "out", "", "output directory (required)")
	flags.BoolVar(&o.reuse, "reuse", false, "summarize the logs and profiles an earlier run left in -out instead of running the benchmarks")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "usage: perf-survey allocations -out dir [flags] [packages]")
		flags.PrintDefaults()
	}
	flags.Parse(args)
	if o.out == "" || o.k1 < 1 || o.k2 <= o.k1 || o.jobs < 1 || o.top < 1 {
		flags.Usage()
		os.Exit(2)
	}
	var err error
	if o.bench, err = regexp.Compile(bench); err != nil {
		return err
	}
	if o.out, err = filepath.Abs(o.out); err != nil {
		return err
	}
	root, modPath, err := moduleRoot()
	if err != nil {
		return err
	}
	o.root, o.cpu = root, runtime.NumCPU()
	o.show = "^" + regexp.QuoteMeta(modPath+"/")
	for _, sub := range []string{"bin", "prof", "log"} {
		if err := os.MkdirAll(filepath.Join(o.out, sub), 0o755); err != nil {
			return err
		}
	}
	env, err := allocEnvironment(o, root)
	if err != nil {
		return err
	}
	patterns := flags.Args()
	if len(patterns) == 0 {
		patterns = []string{modPath + "/..."}
	}
	pkgs, unbuilt, err := benchmarkPackages(root, patterns)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var leaves []*leaf
	type task struct {
		pkg *benchPackage
		top string
	}
	var tasks []task
	for _, p := range pkgs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p.binary = filepath.Join(o.out, "bin", slug(p.importPath)+".test"+binarySuffix(runtime.GOOS))
		if o.reuse {
			// The profiles name the code of the binary that wrote them.
			if _, err := os.Stat(p.binary); err != nil {
				leaves = append(leaves, &leaf{pkg: p, name: "(build)", status: "fail", note: "-reuse: " + err.Error()})
				continue
			}
		} else {
			fmt.Fprintf(os.Stderr, "build %s\n", p.importPath)
			if _, err := commandContext(ctx, "go", "test", "-c", "-o", p.binary, p.importPath); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				leaves = append(leaves, &leaf{pkg: p, name: "(build)", status: "fail", note: firstLine(err.Error())})
				continue
			}
		}
		out, err := runBinary(ctx, p, o.timeout, "-test.list", "^Benchmark")
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			leaves = append(leaves, &leaf{pkg: p, name: "(list)", status: "fail", note: tail(out, err)})
			continue
		}
		for line := range strings.Lines(out) {
			name := strings.TrimSpace(line)
			if strings.HasPrefix(name, "Benchmark") && o.bench.MatchString(name) {
				tasks = append(tasks, task{p, name})
			}
		}
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	next := make(chan task)
	done := 0
	for range o.jobs {
		wg.Go(func() {
			for t := range next {
				if ctx.Err() != nil {
					return
				}
				start := time.Now()
				got := surveyBenchmark(ctx, o, t.pkg, t.top)
				mu.Lock()
				leaves = append(leaves, got...)
				done++
				fmt.Fprintf(os.Stderr, "[%d/%d] %s %s: %d leaves, %s\n", done, len(tasks), t.pkg.importPath, t.top, len(got), time.Since(start).Round(time.Second))
				mu.Unlock()
			}
		})
	}
sendTasks:
	for _, t := range tasks {
		select {
		case <-ctx.Done():
			break sendTasks
		case next <- t:
		}
	}
	close(next)
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	slices.SortFunc(leaves, func(a, b *leaf) int {
		return cmp.Or(cmp.Compare(a.pkg.importPath, b.pkg.importPath), cmp.Compare(a.name, b.name))
	})
	funcs := aggregate(leaves)
	if err := writeBenchmarks(filepath.Join(o.out, "benchmarks.csv"), leaves); err != nil {
		return err
	}
	if err := writeFunctions(filepath.Join(o.out, "functions.csv"), funcs); err != nil {
		return err
	}
	if err := writeFiles(filepath.Join(o.out, "files.csv"), root); err != nil {
		return err
	}
	var summary bytes.Buffer
	writeAllocSummary(&summary, o, env, leaves, funcs, unbuilt)
	if err := os.WriteFile(filepath.Join(o.out, "summary.md"), summary.Bytes(), 0o644); err != nil {
		return err
	}
	for _, l := range leaves {
		if l.status == "fail" {
			return errFailed
		}
	}
	return nil
}

// allocEnvironment describes the machine of the run and saves it to
// env.txt; with -reuse it returns the description the earlier run saved.
func allocEnvironment(o allocOptions, root string) ([]string, error) {
	path := filepath.Join(o.out, "env.txt")
	if o.reuse {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		env := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		return append(env, "summarized again with -reuse at "+time.Now().Format(time.RFC3339)), nil
	}
	env := environment(root)
	return env, os.WriteFile(path, []byte(strings.Join(env, "\n")+"\n"), 0o644)
}

// benchmarkPackages returns the packages matching patterns whose tests
// have benchmarks, leaving out internal/cmd, and the benchmarks in test
// files this platform does not build ("package: BenchmarkX").
func benchmarkPackages(root string, patterns []string) ([]*benchPackage, []string, error) {
	args := append([]string{"list", "-e", "-f",
		"{{.ImportPath}}\t{{.Dir}}\t{{join .TestGoFiles \",\"}},{{join .XTestGoFiles \",\"}}\t{{join .IgnoredGoFiles \",\"}}"}, patterns...)
	out, err := command("go", args...)
	if err != nil {
		return nil, nil, err
	}
	var pkgs []*benchPackage
	var unbuilt []string
	for line := range strings.Lines(out) {
		fields := strings.Split(strings.TrimRight(line, "\n"), "\t")
		if len(fields) != 4 || strings.Contains(fields[0], "/internal/cmd/") {
			continue
		}
		p := &benchPackage{importPath: fields[0], dir: fields[1]}
		has := false
		for _, f := range strings.Split(fields[2], ",") {
			if f != "" && len(benchmarkNames(filepath.Join(p.dir, f))) > 0 {
				has = true
			}
		}
		if has {
			pkgs = append(pkgs, p)
		}
		for _, f := range strings.Split(fields[3], ",") {
			if strings.HasSuffix(f, "_test.go") {
				for _, name := range benchmarkNames(filepath.Join(p.dir, f)) {
					unbuilt = append(unbuilt, p.importPath+": "+name)
				}
			}
		}
	}
	return pkgs, unbuilt, nil
}

var benchmarkFunc = regexp.MustCompile(`(?m)^func (Benchmark\w*)\(`)

func benchmarkNames(file string) []string {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var names []string
	for _, m := range benchmarkFunc.FindAllSubmatch(data, -1) {
		names = append(names, string(m[1]))
	}
	return names
}

// surveyBenchmark finds the leaves of a top-level benchmark with a run of
// one iteration and measures each.
func surveyBenchmark(ctx context.Context, o allocOptions, p *benchPackage, top string) []*leaf {
	out, err := runLogged(ctx, o, p, filepath.Join(o.out, "log", slug(p.importPath, top)+"-1.txt"),
		"-test.run=^$", "-test.bench="+benchPattern(top), "-test.benchtime=1x", "-test.v", "-test.cpu="+strconv.Itoa(o.cpu))
	res := parseBenchOutput(out, o.cpu)
	var leaves []*leaf
	add := func(name, status, note string) {
		leaves = append(leaves, &leaf{pkg: p, name: name, group: groupOf(name), status: status, note: note})
	}
	for _, name := range res.order {
		switch {
		case res.results[name] != nil:
			add(name, "ok", "")
		case res.failed[name] && !res.hasChild(name):
			add(name, "fail", "failed in the 1x run")
		case res.skipped[name] != "" && !res.hasChild(name):
			add(name, "skip", res.skipped[name])
		}
	}
	if err != nil && !slices.ContainsFunc(leaves, func(l *leaf) bool { return l.status == "fail" }) {
		add(top, "fail", tail(out, err))
	}
	for _, l := range leaves {
		if ctx.Err() != nil {
			return leaves
		}
		if l.status == "ok" {
			start := time.Now()
			measureLeaf(ctx, o, l)
			l.elapsed = time.Since(start)
		}
	}
	return leaves
}

// measureLeaf runs a leaf benchmark K1 and K2 times and takes the
// difference of the two memory profiles.
func measureLeaf(ctx context.Context, o allocOptions, l *leaf) {
	pattern := benchPattern(l.name)
	base := filepath.Join(o.out, "prof", slug(l.pkg.importPath, l.name))
	var runs [2]*benchResult
	for i, k := range []int{o.k1, o.k2} {
		suffix := "-" + strconv.Itoa(k)
		out, err := runLogged(ctx, o, l.pkg, filepath.Join(o.out, "log", filepath.Base(base)+suffix+".txt"),
			"-test.run=^$", "-test.bench="+pattern, "-test.benchtime="+strconv.Itoa(k)+"x", "-test.benchmem", "-test.v",
			"-test.cpu="+strconv.Itoa(o.cpu), "-test.memprofilerate=1", "-test.memprofile="+base+suffix+".pprof")
		res := parseBenchOutput(out, o.cpu)
		switch r := res.results[l.name]; {
		case r != nil && err == nil:
			runs[i] = r
		case res.skipped[l.name] != "":
			l.status, l.note = "skip", res.skipped[l.name]
			return
		default:
			l.status, l.note = "fail", fmt.Sprintf("%dx run: %s", k, tail(out, err))
			return
		}
	}
	l.iterations = runs[1].n - runs[0].n
	if l.iterations <= 0 {
		l.status, l.note = "fail", fmt.Sprintf("ran %d then %d iterations", runs[0].n, runs[1].n)
		return
	}
	n := float64(l.iterations)
	l.benchBytes = (float64(runs[1].n)*runs[1].bytes - float64(runs[0].n)*runs[0].bytes) / n
	l.benchAllocs = (float64(runs[1].n)*runs[1].allocs - float64(runs[0].n)*runs[0].allocs) / n
	l.funcs = make(map[funcKey]*funcCost)
	for _, index := range []string{"alloc_space", "alloc_objects"} {
		top, err := pprofDiff(ctx, o, l.pkg.binary, base+"-"+strconv.Itoa(o.k1)+".pprof", base+"-"+strconv.Itoa(o.k2)+".pprof", index)
		if err != nil {
			l.status, l.note = "fail", firstLine(err.Error())
			return
		}
		attributed := 0.0
		for _, row := range top.rows {
			attributed += row.flat
			key := funcKey{row.name, row.file}
			c := l.funcs[key]
			if c == nil {
				c = new(funcCost)
				l.funcs[key] = c
			}
			if index == "alloc_space" {
				c.bytes += row.flat / n
			} else {
				c.objects += row.flat / n
			}
		}
		if index == "alloc_space" {
			l.bytes, l.unattributedBytes = top.total/n, (top.total-attributed)/n
		} else {
			l.objects, l.unattributedObjects = top.total/n, (top.total-attributed)/n
		}
	}
	l.excluded = disagreement(l)
}

// A profile that differs from -benchmem by more than maxDisagreeShare of
// it and more than maxDisagreeBytes per op does not stand for the timed
// loop: the difference is allocation outside it, which the profile
// cannot tell apart from the loop's own.
const (
	maxDisagreeShare = 0.10
	maxDisagreeBytes = 1024
)

// disagreement returns why the profile of l does not stand for its timed
// loop, or "" if it does.
func disagreement(l *leaf) string {
	d := l.bytes - l.benchBytes
	if math.Abs(d) <= maxDisagreeBytes || math.Abs(d) <= maxDisagreeShare*math.Abs(l.benchBytes) {
		return ""
	}
	if d > 0 {
		return "above: untimed allocations grow with b.N, such as StopTimer sections"
	}
	return "below: untimed allocations differ between the two runs, not a steady state"
}

// runLogged runs the test binary of p and saves its output to log; with
// -reuse it returns the output saved there instead. A saved run that
// failed has no "ok" or "PASS" line and is reported as failed again.
func runLogged(ctx context.Context, o allocOptions, p *benchPackage, log string, args ...string) (string, error) {
	if o.reuse {
		data, err := os.ReadFile(log)
		if err != nil {
			return "", err
		}
		out := string(data)
		if !strings.Contains(out, "\nPASS\n") && !strings.HasPrefix(out, "PASS\n") {
			return out, errors.New("the saved run did not pass")
		}
		return out, nil
	}
	out, err := runBinary(ctx, p, o.timeout, args...)
	if ctx.Err() == nil {
		_ = os.WriteFile(log, []byte(out), 0o644)
	}
	return out, err
}

func runBinary(ctx context.Context, p *benchPackage, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout+time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.binary, append(args, "-test.timeout="+timeout.String())...)
	cmd.Dir = p.dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// benchPattern returns the -test.bench pattern that matches exactly the
// benchmark with this full name, one element per level.
func benchPattern(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = "^" + regexp.QuoteMeta(p) + "$"
	}
	return strings.Join(parts, "/")
}

type benchResult struct {
	n             int
	bytes, allocs float64 // per op, as -benchmem reports them
}

type benchOutput struct {
	order   []string // names in the order they first appear
	results map[string]*benchResult
	skipped map[string]string // name: reason
	failed  map[string]bool
}

func (b benchOutput) hasChild(name string) bool {
	return slices.ContainsFunc(b.order, func(n string) bool { return strings.HasPrefix(n, name+"/") })
}

// parseBenchOutput reads the output of a -test.v benchmark run: result
// lines, and the --- SKIP and --- FAIL lines a parent prints for its
// children too. Names lose their -cpu suffix.
func parseBenchOutput(out string, cpu int) benchOutput {
	b := benchOutput{results: map[string]*benchResult{}, skipped: map[string]string{}, failed: map[string]bool{}}
	trim := func(name string) string {
		if cpu != 1 {
			name = strings.TrimSuffix(name, "-"+strconv.Itoa(cpu))
		}
		if !slices.Contains(b.order, name) {
			b.order = append(b.order, name)
		}
		return name
	}
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		fields := strings.Fields(line)
		switch {
		case len(fields) >= 3 && fields[0] == "---" && fields[1] == "SKIP:":
			reason := "skipped"
			if i+1 < len(lines) && strings.HasPrefix(lines[i+1], "    ") {
				reason = strings.TrimSpace(lines[i+1])
			}
			b.skipped[trim(fields[2])] = reason
		case len(fields) >= 3 && fields[0] == "---" && fields[1] == "FAIL:":
			b.failed[trim(fields[2])] = true
		case len(fields) >= 4 && strings.HasPrefix(fields[0], "Benchmark") && slices.Contains(fields, "ns/op"):
			n, err := strconv.Atoi(fields[1])
			if err != nil {
				continue
			}
			r := &benchResult{n: n}
			for j := 2; j+1 < len(fields); j++ {
				v, err := strconv.ParseFloat(fields[j], 64)
				if err != nil {
					continue
				}
				switch fields[j+1] {
				case "B/op":
					r.bytes = v
				case "allocs/op":
					r.allocs = v
				}
			}
			b.results[trim(fields[0])] = r
		}
	}
	return b
}

type pprofTop struct {
	// The sum of the flat values of the nodes shown, and the sum of the
	// absolute values of the samples, from the header.
	shown, total float64
	rows         []pprofRow
}

type pprofRow struct {
	flat       float64
	name, file string // file is relative to the module root
}

// pprofDiff returns the flat allocations of each function of this module
// in prof minus base, and in total the net allocations of prof minus base.
func pprofDiff(ctx context.Context, o allocOptions, binary, base, prof, index string) (pprofTop, error) {
	args := []string{"tool", "pprof", "-top", "-nodecount=1000000", "-nodefraction=0", "-edgefraction=0",
		"-sample_index=" + index, "-base=" + base}
	if index == "alloc_space" {
		args = append(args, "-unit=B")
	}
	out, err := commandContext(ctx, "go", append(args, "-filefunctions", "-show="+o.show, binary, prof)...)
	if err != nil {
		return pprofTop{}, err
	}
	top, err := parsePprofTop(out, o.root)
	if err != nil {
		return top, err
	}
	// The "of ... total" of the header sums absolute values, before -show
	// drops frames: an allocation the two runs made from different stacks
	// adds up there instead of cancelling out. With nothing dropped, the
	// flat values of all nodes sum to the net.
	out, err = commandContext(ctx, "go", append(args, "-files", binary, prof)...)
	if err != nil {
		return top, err
	}
	all, err := parsePprofHeader(out)
	top.total = all.shown
	return top, err
}

// parsePprofHeader reads the header "Showing nodes accounting for X, P%
// of Z total" of go tool pprof -top output.
func parsePprofHeader(out string) (pprofTop, error) {
	var t pprofTop
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "Showing nodes accounting for ")
		if !ok {
			continue
		}
		shown, rest, ok1 := strings.Cut(rest, ", ")
		_, total, ok2 := strings.Cut(rest, " of ")
		total, ok3 := strings.CutSuffix(total, " total")
		if !ok1 || !ok2 || !ok3 {
			return t, fmt.Errorf("pprof: bad header %q", line)
		}
		var err error
		if t.shown, err = parseQuantity(shown); err != nil {
			return t, err
		}
		t.total, err = parseQuantity(total)
		return t, err
	}
	return t, errors.New("pprof: no header in output")
}

// parsePprofTop reads go tool pprof -top -filefunctions output. A row is
// "flat flat% sum% cum cum% name file [(inline)|(partial-inline)]"; generic shapes can put
// spaces in the name. It matches known root prefixes first (handling spaces
// in module paths and Windows drive case), then falls back to POSIX, drive,
// or UNC path markers.
func parsePprofTop(out, root string) (pprofTop, error) {
	t, err := parsePprofHeader(out)
	if err != nil {
		return t, err
	}
	prefixes := rootPrefixes(root)
	rows := false
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "flat ") {
			rows = true
			continue
		}
		if !rows || line == "" {
			continue
		}
		rest := line
		var cols [5]string
		for k := range cols {
			var ok bool
			cols[k], rest, ok = strings.Cut(rest, " ")
			if !ok {
				return t, fmt.Errorf("pprof: bad row %q", line)
			}
			rest = strings.TrimLeft(rest, " ")
		}
		flat, err := parseQuantity(cols[0])
		if err != nil {
			return t, err
		}
		// pprof marks inlined frames with " (inline)" or " (partial-inline)".
		if k := strings.LastIndex(rest, " ("); k >= 0 && strings.HasSuffix(rest, "inline)") {
			rest = rest[:k]
		}
		name, file := splitPprofNameFile(rest, prefixes)
		t.rows = append(t.rows, pprofRow{flat: flat, name: name, file: file})
	}
	return t, nil
}

func splitPprofNameFile(rest string, prefixes []string) (name, file string) {
	normRest := strings.ReplaceAll(rest, "\\", "/")
	for _, pref := range prefixes {
		if idx, rel := findPrefixedFile(normRest, pref); idx >= 0 {
			return rest[:idx], strings.TrimPrefix(normalizePath(rel), "/")
		}
	}
	if idx := findFallbackFileStart(rest); idx >= 0 {
		raw := rest[idx+1:]
		if rel, ok := stripRootPrefix(raw, prefixes); ok {
			return rest[:idx], rel
		}
		return rest[:idx], normalizePath(raw)
	}
	return rest, ""
}

func findPrefixedFile(normRest, pref string) (int, string) {
	for i := len(normRest) - 1; i >= 0; i-- {
		if normRest[i] != ' ' {
			continue
		}
		if rel, ok := matchRootPrefix(normRest[i+1:], pref); ok && rel != "" {
			return i, rel
		}
	}
	return -1, ""
}

func findFallbackFileStart(rest string) int {
	for i := len(rest) - 1; i >= 0; i-- {
		if rest[i] != ' ' {
			continue
		}
		tail := rest[i+1:]
		switch {
		case strings.HasPrefix(tail, "/"):
			return i
		case strings.HasPrefix(tail, `\\`):
			return i
		case len(tail) >= 3 && isASCIILetter(tail[0]) && tail[1] == ':' && (tail[2] == '/' || tail[2] == '\\'):
			return i
		}
	}
	return -1
}

// parseQuantity parses a pprof value: a number, with a B suffix under
// -unit=B.
func parseQuantity(s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSuffix(s, "B"), 64)
	if err != nil {
		return 0, fmt.Errorf("pprof: bad value %q", s)
	}
	return v, nil
}

// A funcRow is a function's allocations summed over the benchmarks of a
// group, each benchmark weighing one op.
type funcRow struct {
	group, module, name, file string
	bytes, objects            float64
	// The sum of its share of the bytes of each benchmark that counts
	// toward mean shares (see minShareBytes); divided by their number
	// in the summary.
	shareSum float64
	hits     int     // benchmarks where it allocated
	top      string  // the benchmark where it allocated the most bytes
	topBytes float64 // per op, in that benchmark
}

func aggregate(leaves []*leaf) []*funcRow {
	rows := map[[3]string]*funcRow{}
	for _, l := range leaves {
		if !counts(l) {
			continue
		}
		for k, c := range l.funcs {
			key := [3]string{l.group, k.name, k.file}
			r := rows[key]
			if r == nil {
				r = &funcRow{group: l.group, module: moduleOf(k.file), name: k.name, file: k.file}
				rows[key] = r
			}
			r.bytes += c.bytes
			r.objects += c.objects
			if weighs(l) {
				r.shareSum += c.bytes / l.bytes
			}
			if c.bytes > 0 || c.objects > 0 {
				r.hits++
			}
			if r.top == "" || c.bytes > r.topBytes {
				r.top, r.topBytes = l.name, c.bytes
			}
		}
	}
	out := make([]*funcRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b *funcRow) int {
		return cmp.Or(cmp.Compare(a.group, b.group), cmp.Compare(b.bytes, a.bytes), cmp.Compare(a.name, b.name), cmp.Compare(a.file, b.file))
	})
	return out
}

// counts reports whether l counts toward the totals and the function
// tables: measured, and its profile stands for its timed loop.
func counts(l *leaf) bool {
	return l.status == "ok" && l.excluded == ""
}

// weighs reports whether l counts toward mean shares.
func weighs(l *leaf) bool {
	return counts(l) && l.benchBytes >= minShareBytes && l.bytes > 0 && l.objects > 0
}

// moduleCosts sums the allocations of a leaf by module.
func moduleCosts(l *leaf) map[string]funcCost {
	m := map[string]funcCost{}
	for k, c := range l.funcs {
		mod := moduleOf(k.file)
		s := m[mod]
		s.bytes += c.bytes
		s.objects += c.objects
		m[mod] = s
	}
	return m
}

func writeBenchmarks(path string, leaves []*leaf) error {
	header := []string{"package", "benchmark", "group", "status", "note", "excluded", "iterations", "bytes_per_op", "objects_per_op",
		"benchmem_bytes_per_op", "benchmem_allocs_per_op", "unattributed_bytes_per_op", "unattributed_objects_per_op"}
	for _, m := range modules {
		header = append(header, m+"_bytes_per_op", m+"_objects_per_op")
	}
	header = append(header, "seconds")
	records := [][]string{header}
	for _, l := range leaves {
		rec := []string{l.pkg.importPath, l.name, l.group, l.status, l.note, l.excluded, strconv.Itoa(l.iterations),
			num(l.bytes), num(l.objects), num(l.benchBytes), num(l.benchAllocs), num(l.unattributedBytes), num(l.unattributedObjects)}
		costs := moduleCosts(l)
		for _, m := range modules {
			rec = append(rec, num(costs[m].bytes), num(costs[m].objects))
		}
		records = append(records, append(rec, num(l.elapsed.Seconds())))
	}
	return writeCSV(path, records)
}

func writeFunctions(path string, funcs []*funcRow) error {
	records := [][]string{{"group", "module", "function", "file", "bytes_per_op", "objects_per_op", "share_sum", "benchmarks", "top_benchmark", "top_bytes_per_op"}}
	for _, r := range funcs {
		records = append(records, []string{r.group, r.module, r.name, r.file, num(r.bytes), num(r.objects), num(r.shareSum), strconv.Itoa(r.hits), r.top, num(r.topBytes)})
	}
	return writeCSV(path, records)
}

// writeFiles lists the module of every Go file outside tests, for review
// of moduleRules.
func writeFiles(path, root string) error {
	records := [][]string{{"file", "module"}}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			rel, _ := filepath.Rel(root, p)
			rel = normalizePath(rel)
			records = append(records, []string{rel, moduleOf(rel)})
		}
		return nil
	})
	if err != nil {
		return err
	}
	return writeCSV(path, records)
}

func writeCSV(path string, records [][]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	w.WriteAll(records)
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Rows below both are one-time work that did not cancel out between the
// two runs, not steady state.
const (
	noiseBytes   = 8
	noiseObjects = 0.1
)

// Benchmarks below minShareBytes per op by -benchmem stay out of the mean
// shares: what their profiles show is mostly setup that did not cancel
// out between the two runs.
const minShareBytes = 64

func writeAllocSummary(w *bytes.Buffer, o allocOptions, env []string, leaves []*leaf, funcs []*funcRow, unbuilt []string) {
	fmt.Fprintf(w, "# Allocation survey\n\n")
	for _, line := range env {
		fmt.Fprintf(w, "- %s\n", line)
	}
	fmt.Fprintf(w, "- runs: -benchtime %dx and %dx, -memprofilerate 1, -test.cpu %d, %d at once\n", o.k1, o.k2, o.cpu, o.jobs)
	count := map[string]int{}
	excluded := 0
	for _, l := range leaves {
		count[l.status]++
		if l.status == "ok" && l.excluded != "" {
			excluded++
		}
	}
	fmt.Fprintf(w, "- benchmarks: %d measured, %d of them excluded (see Excluded), %d skipped, %d failed\n", count["ok"], excluded, count["skip"], count["fail"])
	fmt.Fprintf(w, "\nValues are per op in the steady state, summed over the benchmarks of a group, each weighing one op. "+
		"Objects are a lower bound: the runtime profiles a tiny allocation (under 16 B, no pointers) only when it starts a new 16 B block. "+
		"Function tables leave out rows under %d B and %.1f objects per op. "+
		"Benchmarks whose profile differs from -benchmem by more than %.0f%% of it and more than %d B per op are left out of everything but the Excluded list.\n",
		noiseBytes, noiseObjects, 100*maxDisagreeShare, maxDisagreeBytes)

	for _, g := range groups {
		var in []*leaf
		out := 0
		for _, l := range leaves {
			if l.status == "ok" && l.group == g {
				if counts(l) {
					in = append(in, l)
				} else {
					out++
				}
			}
		}
		fmt.Fprintf(w, "\n## %s (%d benchmarks, %d more excluded)\n\n", g, len(in), out)
		// Summed per op, the largest benchmarks dominate; the mean of
		// each benchmark's own shares weighs every benchmark that
		// allocates the same.
		var total, unattributed, unattributedShare funcCost
		byModule, shares := map[string]funcCost{}, map[string]funcCost{}
		weighed := 0
		for _, l := range in {
			total.bytes += l.bytes
			total.objects += l.objects
			unattributed.bytes += l.unattributedBytes
			unattributed.objects += l.unattributedObjects
			costs := moduleCosts(l)
			for m, c := range costs {
				s := byModule[m]
				s.bytes += c.bytes
				s.objects += c.objects
				byModule[m] = s
			}
			if !weighs(l) {
				continue
			}
			weighed++
			for m, c := range costs {
				s := shares[m]
				s.bytes += c.bytes / l.bytes
				s.objects += c.objects / l.objects
				shares[m] = s
			}
			unattributedShare.bytes += l.unattributedBytes / l.bytes
			unattributedShare.objects += l.unattributedObjects / l.objects
		}
		fmt.Fprintf(w, "Mean share: the mean of each benchmark's own shares, over the %d benchmarks with -benchmem at least %d B per op.\n\n", weighed, minShareBytes)
		fmt.Fprintf(w, "| module | bytes | share | mean share | objects | share | mean share |\n|---|---:|---:|---:|---:|---:|---:|\n")
		row := func(name string, c, share funcCost) {
			fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s |\n", name, formatBytes(c.bytes), percent(c.bytes, total.bytes), percent(share.bytes, float64(weighed)),
				formatCount(c.objects), percent(c.objects, total.objects), percent(share.objects, float64(weighed)))
		}
		for _, m := range modules {
			row(m, byModule[m], shares[m])
		}
		row("(no frame of this module)", unattributed, unattributedShare)
		row("total", total, funcCost{float64(weighed), float64(weighed)})

		for _, m := range modules {
			var rows []*funcRow
			for _, r := range funcs {
				if r.group == g && r.module == m && (r.bytes >= noiseBytes || r.objects >= noiseObjects) {
					rows = append(rows, r)
				}
			}
			if len(rows) == 0 {
				continue
			}
			objectRank := map[*funcRow]int{}
			byObjects := slices.Clone(rows)
			slices.SortStableFunc(byObjects, func(a, b *funcRow) int { return cmp.Compare(b.objects, a.objects) })
			for i, r := range byObjects {
				objectRank[r] = i + 1
			}
			fmt.Fprintf(w, "\n### %s / %s\n\n", g, m)
			fmt.Fprintf(w, "| # | function | file | bytes | mean share | objects | objects # | benchmarks | most in |\n|---:|---|---|---:|---:|---:|---:|---:|---|\n")
			for i, r := range rows[:min(o.top, len(rows))] {
				fmt.Fprintf(w, "| %d | `%s` | %s | %s | %s | %s | %d | %d | %s |\n", i+1, shortName(r.name), r.file, formatBytes(r.bytes), percent(r.shareSum, float64(weighed)),
					formatCount(r.objects), objectRank[r], r.hits, strings.TrimPrefix(r.top, "Benchmark"))
			}
		}
	}

	fmt.Fprintf(w, "\n## Benchmarks\n\n| benchmark | group | bytes | objects | -benchmem bytes | -benchmem allocs |\n|---|---|---:|---:|---:|---:|\n")
	for _, l := range leaves {
		if counts(l) {
			fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s |\n", strings.TrimPrefix(l.name, "Benchmark"), l.group, formatBytes(l.bytes), formatCount(l.objects), formatBytes(l.benchBytes), formatCount(l.benchAllocs))
		}
	}
	fmt.Fprintf(w, "\n## Excluded (%d)\n\nThe profile differs from -benchmem by more than %.0f%% of it and more than %d B per op, so it does not stand for the timed loop.\n\n",
		excluded, 100*maxDisagreeShare, maxDisagreeBytes)
	if excluded == 0 {
		fmt.Fprintf(w, "None.\n")
	} else {
		fmt.Fprintf(w, "| benchmark | group | profile bytes | -benchmem bytes | profile objects | -benchmem allocs | reason |\n|---|---|---:|---:|---:|---:|---|\n")
		for _, l := range leaves {
			if l.status == "ok" && l.excluded != "" {
				fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s |\n", strings.TrimPrefix(l.name, "Benchmark"), l.group, formatBytes(l.bytes), formatBytes(l.benchBytes),
					formatCount(l.objects), formatCount(l.benchAllocs), l.excluded)
			}
		}
	}
	fmt.Fprintf(w, "\n## Skipped and failed\n\n")
	for _, l := range leaves {
		if l.status != "ok" {
			fmt.Fprintf(w, "- %s %s %s: %s\n", l.status, l.pkg.importPath, l.name, l.note)
		}
	}
	fmt.Fprintf(w, "\n## Not built on %s\n\n", runtime.GOOS)
	for _, u := range unbuilt {
		fmt.Fprintf(w, "- %s\n", u)
	}
}

var shapeHash = regexp.MustCompile(`(go\.shape\.[0-9a-f]{6})[0-9a-f]{10,}`)

// shortName drops the module path, shortens generic shape hashes to
// their first six digits and type arguments longer than maxTypeArgs to
// "[…]".
func shortName(name string) string {
	name = strings.TrimPrefix(name, "github.com/linuxsong/ambi/")
	name = shapeHash.ReplaceAllString(name, "$1")
	var b strings.Builder
	for {
		i := strings.IndexByte(name, '[')
		if i < 0 {
			break
		}
		depth, j := 0, i
		for ; j < len(name); j++ {
			if name[j] == '[' {
				depth++
			} else if name[j] == ']' {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		if j == len(name) {
			break
		}
		b.WriteString(name[:i])
		if j-i-1 > maxTypeArgs {
			b.WriteString("[…]")
		} else {
			b.WriteString(name[i : j+1])
		}
		name = name[j+1:]
	}
	b.WriteString(name)
	return b.String()
}

const maxTypeArgs = 40

func formatBytes(b float64) string {
	switch a := math.Abs(b); {
	case a >= 1<<20:
		return fmt.Sprintf("%.2f MiB", b/(1<<20))
	case a >= 1<<10:
		return fmt.Sprintf("%.1f KiB", b/(1<<10))
	default:
		return fmt.Sprintf("%.0f B", notNegativeZero(b, 0.5))
	}
}

// notNegativeZero keeps a net value that rounds to zero from printing as "-0".
func notNegativeZero(v, half float64) float64 {
	if math.Abs(v) < half {
		return 0
	}
	return v
}

func formatCount(n float64) string {
	if math.Abs(n) >= 1000 {
		return fmt.Sprintf("%.0f", n)
	}
	return fmt.Sprintf("%.1f", notNegativeZero(n, 0.05))
}

func percent(part, total float64) string {
	if total == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", notNegativeZero(100*part/total, 0.05))
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func slug(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			h.Write([]byte{0})
		}
		h.Write([]byte(p))
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	digest := hex.EncodeToString(sum[:8])
	prefix := safeSlugPrefix(strings.Join(parts, "_"))
	if prefix == "" {
		return digest
	}
	return prefix + "-" + digest
}

func safeSlugPrefix(s string) string {
	const maxPrefixLen = 96
	s = strings.TrimPrefix(s, "github.com/linuxsong/ambi/")
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= maxPrefixLen {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// tail returns the error and the last lines of a run's output.
func tail(out string, err error) string {
	var lines []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if t := strings.TrimSpace(sc.Text()); t != "" && t != "FAIL" && !strings.HasPrefix(t, "exit status") {
			lines = append(lines, t)
		}
	}
	lines = lines[max(0, len(lines)-3):]
	msg := strings.Join(lines, " / ")
	if err != nil {
		msg = err.Error() + ": " + msg
	}
	return msg
}
