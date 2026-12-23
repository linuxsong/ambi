package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BenchSettings holds the typed benchmark execution and judging parameters
// resolved from Config (ADR-009 §2.9, D2082, D2094, D2095).
type BenchSettings struct {
	Groups       []string
	Rounds       int
	AllocRounds  int
	NoiseRounds  int
	GOMAXPROCS   int
	FailPct      float64
	NotePct      float64
	NoisePct     float64
	Alpha        string
	ShortNS      float64
	ShortTime    string
	RequireAC    bool
	MaxLoad      float64
	Wait         time.Duration
	LockWait     time.Duration
	Hosts        []string
	CopyFiles    []string
	BenchstatCmd []string
	Force        bool
	OutDir       string
}

// effectiveAllocRounds returns the round count used when timing is unjudged
// and only machine-independent allocation metrics (allocs/op, B/op) are
// evaluated (D2095). Five rounds give benchstat's two-sided Mann-Whitney U
// test (alpha=0.05) a minimum p-value of 2/C(10,5)=0.0079 (n=4 is the
// theoretical floor 0.0286), cutting runtime in half while retaining full
// statistical power.
func effectiveAllocRounds(settings BenchSettings) int {
	if settings.AllocRounds > 0 && settings.AllocRounds < settings.Rounds {
		return settings.AllocRounds
	}
	return settings.Rounds
}

func parseBenchSettings(cfg *Config) (BenchSettings, error) {
	rounds, err := cfg.Int("AMBI_TEST_BENCH_ROUNDS", 10)
	if err != nil {
		return BenchSettings{}, err
	}
	allocRounds, err := cfg.Int("AMBI_TEST_BENCH_ALLOC_ROUNDS", 5)
	if err != nil {
		return BenchSettings{}, err
	}
	noiseRounds, err := cfg.Int("AMBI_TEST_BENCH_NOISE_ROUNDS", 20)
	if err != nil {
		return BenchSettings{}, err
	}
	procs, err := cfg.Int("AMBI_TEST_BENCH_GOMAXPROCS", 2)
	if err != nil {
		return BenchSettings{}, err
	}
	failPct, err := cfg.Float("AMBI_TEST_BENCH_FAIL_PCT", 10)
	if err != nil {
		return BenchSettings{}, err
	}
	notePct, err := cfg.Float("AMBI_TEST_BENCH_NOTE_PCT", 5)
	if err != nil {
		return BenchSettings{}, err
	}
	noisePct, err := cfg.Float("AMBI_TEST_BENCH_NOISE_PCT", 8)
	if err != nil {
		return BenchSettings{}, err
	}
	shortNS, err := cfg.Float("AMBI_TEST_BENCH_SHORT_NS", 50000)
	if err != nil {
		return BenchSettings{}, err
	}
	waitDur, err := parseBenchWait(cfg.Get("AMBI_TEST_BENCH_WAIT"))
	if err != nil {
		return BenchSettings{}, fmt.Errorf("AMBI_TEST_BENCH_WAIT=%q: %w", cfg.Get("AMBI_TEST_BENCH_WAIT"), err)
	}
	lockWaitDur, err := ResolveLockWait(cfg, waitDur)
	if err != nil {
		return BenchSettings{}, fmt.Errorf("AMBI_TEST_LOCK_WAIT=%q: %w", cfg.Get("AMBI_TEST_LOCK_WAIT"), err)
	}
	maxLoad, err := cfg.Float("AMBI_TEST_BENCH_MAX_LOAD", 3.0)
	if err != nil {
		return BenchSettings{}, err
	}
	benchstatCmd := cfg.Fields("AMBI_TEST_BENCHSTAT")
	if len(benchstatCmd) == 0 {
		return BenchSettings{}, errors.New("AMBI_TEST_BENCHSTAT is empty")
	}
	return BenchSettings{
		Groups:       cfg.Fields("AMBI_TEST_BENCH_GROUPS"),
		Rounds:       rounds,
		AllocRounds:  allocRounds,
		NoiseRounds:  noiseRounds,
		GOMAXPROCS:   procs,
		FailPct:      failPct,
		NotePct:      notePct,
		NoisePct:     noisePct,
		Alpha:        cfg.Get("AMBI_TEST_BENCH_ALPHA"),
		ShortNS:      shortNS,
		ShortTime:    cfg.Get("AMBI_TEST_BENCH_SHORT_TIME"),
		RequireAC:    cfg.Get("AMBI_TEST_BENCH_REQUIRE_AC") == "1",
		MaxLoad:      maxLoad,
		Wait:         waitDur,
		LockWait:     lockWaitDur,
		Hosts:        cfg.Fields("AMBI_TEST_BENCH_HOSTS"),
		CopyFiles:    cfg.Fields("AMBI_TEST_BENCH_COPY"),
		BenchstatCmd: benchstatCmd,
		Force:        cfg.Get("AMBI_TEST_BENCH_FORCE") == "1",
		OutDir:       cfg.Get("AMBI_TEST_BENCH_OUT"),
	}, nil
}

func parseBenchWait(raw string) (time.Duration, error) {
	return parseWaitDuration(raw)
}

// BenchRow is one parsed measurement row from `benchstat -format csv`.
type BenchRow struct {
	Unit    string
	Name    string
	BaseVal float64
	BaseRaw string
	BaseCI  string
	CandVal float64
	CandRaw string
	CandCI  string
	VsBase  string
	P       string
}

// ParseBenchCSV parses the CSV output produced by `benchstat -format csv`.
func ParseBenchCSV(r io.Reader) ([]BenchRow, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true

	var rows []BenchRow
	unit := ""
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse benchstat csv: %w", err)
		}
		if len(rec) >= 3 && rec[0] == "" && strings.TrimSpace(rec[2]) == "CI" {
			unit = strings.TrimSpace(rec[1])
			continue
		}
		name := strings.TrimSpace(rec[0])
		if unit == "" || name == "" || name == "geomean" || len(rec) == 1 {
			continue
		}
		// benchstat omits trailing empty cells on one-sided rows.
		if len(rec) < 7 {
			return nil, fmt.Errorf("benchstat csv: incomplete comparison for %s %s", name, unit)
		}
		baseRaw := strings.TrimSpace(rec[1])
		candRaw := strings.TrimSpace(rec[3])
		baseVal, err1 := strconv.ParseFloat(baseRaw, 64)
		candVal, err2 := strconv.ParseFloat(candRaw, 64)
		if err1 != nil || err2 != nil || math.IsNaN(baseVal) || math.IsNaN(candVal) || math.IsInf(baseVal, 0) || math.IsInf(candVal, 0) {
			return nil, fmt.Errorf("benchstat csv: invalid comparison for %s %s: base=%q cand=%q", name, unit, baseRaw, candRaw)
		}
		rows = append(rows, BenchRow{
			Unit:    unit,
			Name:    name,
			BaseVal: baseVal,
			BaseRaw: baseRaw,
			BaseCI:  strings.TrimSpace(rec[2]),
			CandVal: candVal,
			CandRaw: candRaw,
			CandCI:  strings.TrimSpace(rec[4]),
			VsBase:  strings.TrimSpace(rec[5]),
			P:       strings.TrimSpace(rec[6]),
		})
	}
	if len(rows) == 0 {
		return nil, errors.New("benchstat csv produced 0 comparison rows")
	}
	return rows, nil
}

// The render group also includes WebGPUTest simulations. Require a paired
// measurement for each requested top-level benchmark using newTestContext.
func checkRenderCoverage(rows []BenchRow, pattern string) error {
	top, err := regexp.Compile(splitRunPattern(pattern)[0])
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if row.Unit == "sec/op" {
			name, _, _ := strings.Cut(row.Name, "/")
			name, _, _ = strings.Cut(name, "-")
			seen[name] = true
		}
	}
	required := 0
	for _, name := range renderGPUEntrypoints {
		if top.MatchString("Benchmark" + name) {
			required++
			if !seen[name] {
				return fmt.Errorf("render: missing paired GPU samples for Benchmark%s", name)
			}
		}
	}
	if required == 0 {
		return errors.New("render: no real GPU benchmarks selected")
	}
	return nil
}

// ParseCIPct parses a benchstat CSV CI field (column 3 or 5, e.g. "12%", "0%").
// Empty, "∞", non-percentage or non-finite values return (0, false) so the
// noise gate treats them as unjudged (D2094).
func ParseCIPct(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "∞" || strings.EqualFold(s, "inf") || strings.EqualFold(s, "+inf") {
		return 0, false
	}
	if !strings.HasSuffix(s, "%") {
		return 0, false
	}
	s = strings.TrimSuffix(s, "%")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

var benchPctRE = regexp.MustCompile(`^[+-][0-9.]+%$`)

func parseDeltaPct(vsBase string) (float64, bool) {
	if !benchPctRE.MatchString(vsBase) {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSuffix(vsBase, "%"), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// BenchVerdictKind classifies a single benchmark row judgment.
type BenchVerdictKind string

const (
	VerdictFail   BenchVerdictKind = "FAIL"
	VerdictNote   BenchVerdictKind = "NOTE"
	VerdictAlloc1 BenchVerdictKind = "ALLOC1"
	VerdictShort  BenchVerdictKind = "SHORT"
	VerdictNoise  BenchVerdictKind = "NOISE"
)

// BenchVerdict is one finding emitted by JudgeBenchCSV.
type BenchVerdict struct {
	Kind        BenchVerdictKind
	Unit        string
	Name        string
	BaseRaw     string
	CandRaw     string
	BaseCI      string
	CandCI      string
	VsBase      string
	P           string
	ShortReason string // "change" or "noise" when Kind == VerdictShort
	RerunCount  int    // target fixed iteration count when Kind == VerdictShort
}

func (v BenchVerdict) Summary() string {
	return fmt.Sprintf("%s %s %s -> %s %s %s", v.Unit, v.Name, v.BaseRaw, v.CandRaw, v.VsBase, v.P)
}

func (v BenchVerdict) NoiseSummary() string {
	baseCI := v.BaseCI
	if baseCI == "" {
		baseCI = "missing"
	}
	candCI := v.CandCI
	if candCI == "" {
		candCI = "missing"
	}
	return fmt.Sprintf("%s %s base=%s (±%s) cand=%s (±%s) %s %s",
		v.Unit, v.Name, v.BaseRaw, baseCI, v.CandRaw, candCI, v.VsBase, v.P)
}

// JudgeOptions configures JudgeBenchCSV.
type JudgeOptions struct {
	FailPct     float64
	NotePct     float64
	NoisePct    float64 // <= 0 disables the noise gate
	ShortNS     float64
	CurCount    int  // current fixed iteration count; <= 0 disables reruns
	ShortCount  int  // rerun count for benchmarks faster than ShortNS (default 5000)
	TieredRerun bool // enable duration-tiered fixed-count reruns (ADR-009 §2.9 rule 8, D2094)
	JudgeTiming bool
}

// rerunCountFor picks a larger fixed iteration count for short fixed-count
// samples so GC cycle boundary jitter averages out without switching to
// adaptive counts (preserving D111 allocation comparability).
func rerunCountFor(baseSec float64, opts JudgeOptions) (int, bool) {
	if opts.CurCount <= 0 || baseSec <= 0 {
		return 0, false
	}
	var target int
	switch {
	case baseSec*1e9 < opts.ShortNS:
		target = opts.ShortCount
	case !opts.TieredRerun:
		return 0, false
	case baseSec < 250e-6:
		target = 1000
	case baseSec < 1.2e-3:
		target = 400
	case baseSec < 5e-3:
		target = 200
	case baseSec < 20e-3:
		target = 100
	default:
		return 0, false
	}
	if target <= opts.CurCount {
		return 0, false
	}
	return target, true
}

// JudgeBenchCSV evaluates benchstat CSV rows according to ADR-009 §2.9 rules
// 3, 6, 7, 8 and 9 (D2094 split allocation vs timing judgment and noise gate).
func JudgeBenchCSV(rows []BenchRow, opts JudgeOptions) []BenchVerdict {
	var verdicts []BenchVerdict
	for _, row := range rows {
		switch row.Unit {
		case "sec/op":
			if !opts.JudgeTiming {
				continue
			}
			rerunN, canRerun := rerunCountFor(row.BaseVal, opts)
			noisy := false
			if opts.NoisePct > 0 {
				bCI, bOK := ParseCIPct(row.BaseCI)
				cCI, cOK := ParseCIPct(row.CandCI)
				if !bOK || !cOK || bCI > opts.NoisePct || cCI > opts.NoisePct {
					noisy = true
				}
			}

			pct, hasDelta := parseDeltaPct(row.VsBase)
			changed := hasDelta && pct >= opts.NotePct
			switch {
			case changed && canRerun:
				verdicts = append(verdicts, makeShortVerdict(row, "change", rerunN))
			case changed && pct > opts.FailPct:
				// A regression takes precedence over noise, but a note must wait for clean samples.
				verdicts = append(verdicts, makeVerdict(VerdictFail, row, ""))
			case noisy && canRerun:
				verdicts = append(verdicts, makeShortVerdict(row, "noise", rerunN))
			case noisy:
				verdicts = append(verdicts, makeVerdict(VerdictNoise, row, ""))
			case changed:
				verdicts = append(verdicts, makeVerdict(VerdictNote, row, ""))
			}

		case "allocs/op", "B/op":
			// benchstat applies -alpha before formatting the delta. Only ~
			// means insignificant; a significant increase may print ? or +0.00%.
			if row.VsBase == "~" || row.CandVal <= row.BaseVal {
				continue
			}
			kind := VerdictNote
			if row.Unit == "allocs/op" && row.CandVal-row.BaseVal <= 1 {
				kind = VerdictAlloc1
			}
			verdicts = append(verdicts, makeVerdict(kind, row, ""))
		}
	}
	return verdicts
}

func makeVerdict(kind BenchVerdictKind, row BenchRow, shortReason string) BenchVerdict {
	return BenchVerdict{
		Kind:        kind,
		Unit:        row.Unit,
		Name:        row.Name,
		BaseRaw:     row.BaseRaw,
		CandRaw:     row.CandRaw,
		BaseCI:      row.BaseCI,
		CandCI:      row.CandCI,
		VsBase:      row.VsBase,
		P:           row.P,
		ShortReason: shortReason,
	}
}

func makeShortVerdict(row BenchRow, shortReason string, rerunCount int) BenchVerdict {
	v := makeVerdict(VerdictShort, row, shortReason)
	v.RerunCount = rerunCount
	return v
}

// benchSingleRegex builds the exact -test.bench regex selecting one benchmark
// row name (mirroring scripts/bench-ab.sh's regex helper).
func benchSingleRegex(name string, procs int) string {
	if procs > 1 {
		suffix := "-" + strconv.Itoa(procs)
		name = strings.TrimSuffix(name, suffix)
	}
	full := "Benchmark" + name
	parts := strings.Split(full, "/")
	for i, p := range parts {
		parts[i] = "^" + regexp.QuoteMeta(p) + "$"
	}
	return strings.Join(parts, "/")
}

func parseBenchGroupSpec(spec string) (dir, benchTime, regex string, err error) {
	fields := strings.Fields(spec)
	if len(fields) < 3 {
		return "", "", "", fmt.Errorf("expected '<package dir> <benchtime> <regex>', got %q", spec)
	}
	dir = fields[0]
	benchTime = fields[1]
	// Reconstruct the regex portion verbatim in case it contains spaces.
	idx := strings.Index(spec, fields[1])
	rest := strings.TrimSpace(spec[idx+len(fields[1]):])
	return dir, benchTime, rest, nil
}

func benchBuildArgs(dir, binPath string) []string {
	args := []string{"test", "-c", "-trimpath", "-o", binPath}
	// BenchmarkHover reports builds/op through the metrics-only view probe.
	if path.Clean(dir) == "internal/loads/hover" {
		args = append(args, "-tags", metricsBuildTag)
	}
	return append(args, "./"+dir)
}

func parseBenchCount(bt string) (int, bool) {
	if !strings.HasSuffix(bt, "x") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSuffix(bt, "x"))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// BenchHostProbe abstracts host power, load and process inspection so unit
// tests can simulate battery, low power mode, busy load and competing jobs.
type BenchHostProbe struct {
	OnBattery       func() (bool, error)
	LowPowerMode    func() (bool, error)
	LoadAvg         func() (load1 float64, raw string, ok bool)
	OtherBenchmarks func(selfPID int) []string
	HeavyWorkloads  func(selfPID int) []string
	TopCPU          func(selfPID int) []string
	Sleep           func(time.Duration)
}

// defaultBenchHostProbe inspects this host; dockerEnv selects the Docker
// daemon of the Linux container groups.
func (cmds stepCommands) defaultBenchHostProbe(goos string, dockerEnv []string) BenchHostProbe {
	return BenchHostProbe{
		OnBattery: func() (bool, error) {
			if goos != "darwin" {
				return false, nil
			}
			out, err := cmds.output("", nil, "pmset", "-g", "batt")
			if err != nil {
				return false, err
			}
			return !strings.Contains(string(out), "'AC Power'"), nil
		},
		LowPowerMode: func() (bool, error) {
			if goos != "darwin" {
				return false, nil
			}
			out, err := cmds.output("", nil, "pmset", "-g")
			if err != nil {
				return false, err
			}
			return parseDarwinLowPowerMode(string(out)), nil
		},
		LoadAvg: func() (float64, string, bool) {
			return cmds.readSystemLoadAvg(goos)
		},
		OtherBenchmarks: func(selfPID int) []string {
			return cmds.detectCompetingProcesses(selfPID, true, nil)
		},
		HeavyWorkloads: func(selfPID int) []string {
			return cmds.detectCompetingProcesses(selfPID, false, dockerEnv)
		},
		TopCPU: func(selfPID int) []string {
			if goos != "darwin" && goos != "linux" {
				return nil
			}
			return cmds.detectTopCPUProcesses(selfPID, 15.0, 5)
		},
		Sleep: func(d time.Duration) {
			_ = sleepContext(cmds.ctx, d)
		},
	}
}

func parseDarwinLowPowerMode(pmsetOut string) bool {
	for line := range strings.Lines(pmsetOut) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && (fields[0] == "lowpowermode" || fields[0] == "powermode") && fields[1] == "1" {
			return true
		}
	}
	return false
}

func (cmds stepCommands) readSystemLoadAvg(goos string) (float64, string, bool) {
	if goos == "darwin" {
		if out, err := cmds.output("", nil, "sysctl", "-n", "vm.loadavg"); err == nil {
			s := strings.TrimSpace(strings.Trim(strings.TrimSpace(string(out)), "{}"))
			fields := strings.Fields(s)
			if len(fields) >= 1 {
				if v, err := strconv.ParseFloat(strings.ReplaceAll(fields[0], ",", "."), 64); err == nil {
					return v, strings.Join(fields, " "), true
				}
			}
		}
	}
	if goos == "linux" {
		if data, err := os.ReadFile("/proc/loadavg"); err == nil {
			fields := strings.Fields(string(data))
			if len(fields) >= 3 {
				if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
					return v, strings.Join(fields[:3], " "), true
				}
			}
		}
	}
	if out, err := cmds.output("", nil, "uptime"); err == nil {
		return parseUptimeLoad(string(out))
	}
	return 0, "", false
}

func parseUptimeLoad(uptimeOut string) (float64, string, bool) {
	lower := strings.ToLower(uptimeOut)
	idx := strings.Index(lower, "load average")
	if idx < 0 {
		return 0, "", false
	}
	rest := uptimeOut[idx:]
	if colon := strings.Index(rest, ":"); colon >= 0 {
		rest = rest[colon+1:]
	} else {
		rest = strings.TrimPrefix(rest, "load averages")
		rest = strings.TrimPrefix(rest, "load average")
	}
	rest = strings.TrimSpace(rest)
	cleaned := strings.ReplaceAll(rest, ",", " ")
	fields := strings.Fields(cleaned)
	if len(fields) == 0 {
		return 0, "", false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, "", false
	}
	if len(fields) > 3 {
		fields = fields[:3]
	}
	return v, strings.Join(fields, " "), true
}

var (
	otherBenchProcRE = regexp.MustCompile(`-test\.bench|go test .*-bench`)
	// heavyProcRE also matches the shard processes of gotest, which run a
	// test binary directly (D3403).
	heavyProcRE = regexp.MustCompile(`-test\.bench|\bgo (test|vet|build)\b|\.test(\.exe)?\s.*-test\.(run|v)\b|TestIncrementalRandom|qemu-system-|\bambi-dependencies\b|\bgit[- ]pack-objects\b`)
)

func (cmds stepCommands) detectCompetingProcesses(selfPID int, benchOnly bool, dockerEnv []string) []string {
	var hits []string
	out, err := cmds.output("", nil, "ps", "-Ao", "pid=,ppid=,command=")
	if err == nil {
		re := otherBenchProcRE
		if !benchOnly {
			re = heavyProcRE
		}
		hits = parseCompetingProcesses(string(out), selfPID, re)
	}
	if !benchOnly {
		// Check for ephemeral ambi-gui-* test containers (D2091/D2092). Long-lived
		// idle containers on the host are not flagged unless they push load above
		// AMBI_TEST_BENCH_MAX_LOAD.
		if dockerPath, err := exec.LookPath("docker"); err == nil {
			ctx, cancel := context.WithTimeout(cmds.ctx, 3*time.Second)
			defer cancel()
			cmds.ctx = ctx
			dOut, dErr := cmds.output("", append(os.Environ(), dockerEnv...), dockerPath, "ps", "--filter", "name=ambi-gui-", "--format", "{{.Names}}")
			if dErr == nil {
				for line := range strings.Lines(string(dOut)) {
					name := strings.TrimSpace(line)
					if name != "" {
						hits = append(hits, "container:"+name)
					}
				}
			}
		}
	}
	return hits
}

// parseCompetingProcesses returns the "pid command" lines of `ps -Ao
// pid=,ppid=,command=` output that match re, skipping this run's own process
// tree. Ancestors are skipped because a wrapper such as `bash -c 'bench-ab.sh
// ...; go test -bench ...'` only waits for this run, yet its command line
// matches heavyProcRE and would otherwise keep the quiet-host wait from ever
// ending. Descendants are this run's own go test and test binaries.
func parseCompetingProcesses(psOut string, selfPID int, re *regexp.Regexp) []string {
	type proc struct {
		pid, ppid int
		cmdLine   string
	}
	var procs []proc
	parent := make(map[int]int)
	children := make(map[int][]int)
	for line := range strings.Lines(psOut) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		procs = append(procs, proc{pid: pid, ppid: ppid, cmdLine: strings.Join(fields[2:], " ")})
		parent[pid] = ppid
		children[ppid] = append(children[ppid], pid)
	}
	own := map[int]bool{selfPID: true}
	for pid := parent[selfPID]; pid > 1 && !own[pid]; pid = parent[pid] {
		own[pid] = true
	}
	for queue := []int{selfPID}; len(queue) > 0; queue = queue[1:] {
		for _, child := range children[queue[0]] {
			if !own[child] {
				own[child] = true
				queue = append(queue, child)
			}
		}
	}
	var hits []string
	for _, p := range procs {
		// A child listed before ps saw its parent is still caught by ppid.
		if own[p.pid] || p.ppid == selfPID {
			continue
		}
		if strings.Contains(p.cmdLine, "ambi-test") && !strings.Contains(p.cmdLine, "-test.bench") {
			continue
		}
		if re.MatchString(p.cmdLine) {
			hits = append(hits, fmt.Sprintf("%d %s", p.pid, p.cmdLine))
		}
	}
	return hits
}

// detectTopCPUProcesses snapshots non-self processes consuming at least minPct
// CPU so benchmark env/noise reports surface foreground GUI/renderer contention
// (for example WindowServer or IDE renderers sharing the L2 cache) that does
// not trip the 1-minute load average threshold (D2094).
func (cmds stepCommands) detectTopCPUProcesses(selfPID int, minPct float64, limit int) []string {
	out, err := cmds.output("", nil, "ps", "-Ao", "pid=,ppid=,pcpu=,comm=")
	if err != nil {
		return nil
	}
	return parseTopCPUProcesses(string(out), selfPID, minPct, limit)
}

func parseTopCPUProcesses(psOut string, selfPID int, minPct float64, limit int) []string {
	type procCPU struct {
		pid  int
		pct  float64
		name string
	}
	var procs []procCPU
	for line := range strings.Lines(psOut) {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		fields := strings.Fields(s)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		pct, err3 := strconv.ParseFloat(strings.ReplaceAll(fields[2], ",", "."), 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		if pid == selfPID || ppid == selfPID || pct < minPct {
			continue
		}
		// Keep spaces in macOS app bundle executable names (e.g.
		// ".../Antigravity Helper (Renderer)") by extracting the tail after the
		// 3rd column and trimming to its basename.
		rawComm := strings.Join(fields[3:], " ")
		if idx := strings.LastIndexByte(rawComm, '/'); idx >= 0 && idx+1 < len(rawComm) {
			rawComm = rawComm[idx+1:]
		}
		rawComm = strings.TrimSpace(rawComm)
		if rawComm == "" {
			continue
		}
		procs = append(procs, procCPU{pid: pid, pct: pct, name: rawComm})
	}
	slices.SortFunc(procs, func(a, b procCPU) int {
		if a.pct > b.pct {
			return -1
		}
		if a.pct < b.pct {
			return 1
		}
		if a.pid < b.pid {
			return -1
		}
		if a.pid > b.pid {
			return 1
		}
		return 0
	})
	if limit > 0 && len(procs) > limit {
		procs = procs[:limit]
	}
	out := make([]string, 0, len(procs))
	for _, p := range procs {
		out = append(out, fmt.Sprintf("%s(%.1f%%)", p.name, p.pct))
	}
	return out
}

func formatNoiseContext(loadBefore, loadAfter string, topCPU []string) string {
	if len(topCPU) == 0 {
		return fmt.Sprintf("load before %s, after %s", loadBefore, loadAfter)
	}
	return fmt.Sprintf("load before %s, after %s; top_cpu %s", loadBefore, loadAfter, strings.Join(topCPU, ", "))
}

// benchTimingWaiter tracks power preconditions and a shared cumulative wait
// budget for quiet-host checks across startup, benchmark groups, and reruns
// (D2094). Time spent running benchmarks does not consume the wait budget.
type benchTimingWaiter struct {
	ctx      context.Context
	settings BenchSettings
	probe    BenchHostProbe
	now      func() time.Time
	selfPID  int
	out      io.Writer
	waited   time.Duration
}

func newBenchTimingWaiter(ctx context.Context, settings BenchSettings, probe BenchHostProbe, now func() time.Time, selfPID int, out io.Writer) *benchTimingWaiter {
	if ctx == nil {
		ctx = context.Background()
	}
	return &benchTimingWaiter{
		ctx:      ctx,
		settings: settings,
		probe:    probe,
		now:      now,
		selfPID:  selfPID,
		out:      out,
	}
}

func (w *benchTimingWaiter) checkPower() []string {
	var reasons []string
	if w.settings.RequireAC {
		if onBatt, err := w.probe.OnBattery(); err == nil && onBatt {
			reasons = append(reasons, "on battery (ADR-009 §2.9 rule 4)")
		}
	}
	if lpm, err := w.probe.LowPowerMode(); err == nil && lpm {
		reasons = append(reasons, "Low Power Mode is on (ADR-009 §2.9 rule 4)")
	}
	return reasons
}

func (w *benchTimingWaiter) waitQuiet(stage string) ([]string, error) {
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.settings.MaxLoad <= 0 {
		return nil, nil
	}
	const pollInterval = 15 * time.Second

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		load1, rawLoad, hasLoad := w.probe.LoadAvg()
		heavy := w.probe.HeavyWorkloads(w.selfPID)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		loadHigh := hasLoad && load1 >= w.settings.MaxLoad
		if !loadHigh && len(heavy) == 0 {
			return nil, nil
		}

		remaining := w.settings.Wait - w.waited
		if remaining <= 0 {
			var reasons []string
			waited := w.waited.Round(time.Second)
			prefix := ""
			if stage != "" && stage != "startup" {
				prefix = "before " + stage + ": "
			}
			if loadHigh {
				if w.settings.Wait > 0 {
					reasons = append(reasons, fmt.Sprintf("%ssystem load %.2f >= %.2f (load %s) after waiting %s", prefix, load1, w.settings.MaxLoad, rawLoad, waited))
				} else {
					reasons = append(reasons, fmt.Sprintf("%ssystem load %.2f >= %.2f (load %s)", prefix, load1, w.settings.MaxLoad, rawLoad))
				}
			}
			if len(heavy) > 0 {
				if w.settings.Wait > 0 {
					reasons = append(reasons, fmt.Sprintf("%sother heavy workloads still running (%d) after waiting %s", prefix, len(heavy), waited))
				} else {
					reasons = append(reasons, fmt.Sprintf("%sother heavy workloads running (%d)", prefix, len(heavy)))
				}
			}
			return reasons, nil
		}

		sleepFor := min(pollInterval, remaining)
		if stage != "" && stage != "startup" {
			fmt.Fprintf(w.out, "bench: waiting for quiet host before %s (load %.2f, limit %.2f, heavy=%d, waited %s/%s)\n",
				stage, load1, w.settings.MaxLoad, len(heavy), w.waited.Round(time.Second), w.settings.Wait)
		} else {
			fmt.Fprintf(w.out, "bench: waiting for quiet host (load %.2f, limit %.2f, heavy=%d, elapsed %s/%s)\n",
				load1, w.settings.MaxLoad, len(heavy), w.waited.Round(time.Second), w.settings.Wait)
		}
		before := w.now()
		w.probe.Sleep(sleepFor)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		elapsed := max(w.now().Sub(before), sleepFor)
		w.waited += elapsed
	}
}

// evaluateTimingPreconditions checks AC power, Low Power Mode, and waits for
// host load/competing workloads before starting timing measurements (D2094).
// Returns the list of reasons preventing timing judgment (empty if timing can
// be judged).
func evaluateTimingPreconditions(
	ctx context.Context,
	settings BenchSettings,
	probe BenchHostProbe,
	now func() time.Time,
	selfPID int,
	out io.Writer,
) ([]string, error) {
	waiter := newBenchTimingWaiter(ctx, settings, probe, now, selfPID, out)
	if reasons := waiter.checkPower(); len(reasons) > 0 {
		// Timing is already unjudged; do not waste time waiting for low load.
		return reasons, nil
	}
	return waiter.waitQuiet("startup")
}

// acquireBenchInitialLock determines whether timing can be judged and acquires
// the initial exclusive (LOCK_EX) or shared (LOCK_SH) benchmark lock.
func (r *Runner) acquireBenchInitialLock(
	ctx context.Context,
	hostAllowed bool,
	host string,
	settings BenchSettings,
	lockPath string,
	lockMeta LockMeta,
	waiter *benchTimingWaiter,
	probe BenchHostProbe,
	out io.Writer,
) (*ExclusiveLock, []string, int) {
	var timingBlocked []string
	if !hostAllowed {
		// Non-judging hosts still run and judge machine-independent allocation
		// metrics (allocs/op, B/op) without waiting for quiet load or claiming
		// the exclusive timing lock (D2095).
		timingBlocked = []string{fmt.Sprintf("host %s does not judge timing (AMBI_TEST_BENCH_HOSTS: %s)", host, strings.Join(settings.Hosts, " "))}
	} else {
		timingBlocked = waiter.checkPower()
	}

	sleepFn := wrapDurationSleep(probe.Sleep)
	if len(timingBlocked) > 0 {
		// Allocation-only branch: hold shared LOCK_SH without waitQuiet.
		sh, lockErr := acquireLockContextWith(ctx, lockPath, false, lockMeta, settings.LockWait, r.lockPollInterval, out, r.Now, sleepFn)
		if lockErr != nil {
			fmt.Fprintf(out, "bench: %v\n", lockErr)
			return nil, nil, 1
		}
		return sh, timingBlocked, 0
	}

	// Timing branch: check/wait for any conflicting LOCK_EX or LOCK_SH BEFORE
	// waitQuiet("startup") so lock contention with wait=0 fails immediately
	// instead of stalling 10m inside waitQuiet, and waiting for a running lock
	// holder does not burn AMBI_TEST_BENCH_WAIT (D2094, D2097).
	remainingLockWait := settings.LockWait
	lockWaited, probeErr := waitForLockProbeContextWith(ctx, lockPath, true, remainingLockWait, r.lockPollInterval, out, r.Now, sleepFn)
	if probeErr != nil {
		if ctx.Err() != nil || settings.LockWait <= 0 {
			fmt.Fprintf(out, "bench: %v\n", probeErr)
			return nil, nil, 1
		}
		// Bounded wait expired while blocked: downgrade to alloc-only and take LOCK_SH.
		// If an active LOCK_EX still holds the lock, taking LOCK_SH fails fast (exit 1)
		// rather than disturbing the timing run.
		shLock, shErr := acquireLockContextWith(ctx, lockPath, false, lockMeta, 0, r.lockPollInterval, out, r.Now, sleepFn)
		if shErr != nil {
			fmt.Fprintf(out, "bench: %v\n", probeErr)
			return nil, nil, 1
		}
		timingBlocked = append(timingBlocked, probeErr.Error())
		return shLock, timingBlocked, 0
	}

	if remainingLockWait > 0 {
		remainingLockWait = max(remainingLockWait-lockWaited, 0)
	}
	var waitErr error
	timingBlocked, waitErr = waiter.waitQuiet("startup")
	if waitErr != nil {
		fmt.Fprintf(out, "bench: %v\n", waitErr)
		return nil, nil, 1
	}
	if ctx.Err() != nil {
		return nil, nil, 1
	}
	if len(timingBlocked) > 0 {
		shLock, shErr := acquireLockContextWith(ctx, lockPath, false, lockMeta, remainingLockWait, r.lockPollInterval, out, r.Now, sleepFn)
		if shErr != nil {
			fmt.Fprintf(out, "bench: %v\n", shErr)
			return nil, nil, 1
		}
		return shLock, timingBlocked, 0
	}

	exLock, lockErr := acquireLockContextWith(ctx, lockPath, true, lockMeta, remainingLockWait, r.lockPollInterval, out, r.Now, sleepFn)
	if lockErr == nil {
		return exLock, timingBlocked, 0
	}
	if ctx.Err() != nil || settings.LockWait <= 0 {
		fmt.Fprintf(out, "bench: %v\n", lockErr)
		return nil, nil, 1
	}
	// LOCK_EX wait expired (for example blocked by concurrent LOCK_SH):
	// downgrade to alloc-only by taking LOCK_SH.
	shLock, shErr := acquireLockContextWith(ctx, lockPath, false, lockMeta, 0, r.lockPollInterval, out, r.Now, sleepFn)
	if shErr != nil {
		fmt.Fprintf(out, "bench: %v\n", lockErr)
		return nil, nil, 1
	}
	timingBlocked = append(timingBlocked, lockErr.Error())
	return shLock, timingBlocked, 0
}

// RunBench executes ADR-009 §2.9 alternating A/B benchmarks against baseSpec
// for the requested groups (or AMBI_TEST_BENCH_GROUPS when groups is empty).
func (r *Runner) RunBench(workDir, baseSpec string, groups []string, outDirOverride string, out io.Writer) int {
	timeout, err := ParseStepTimeout(r.Config.Get("AMBI_TEST_STEP_TIMEOUT"))
	if err != nil {
		fmt.Fprintf(out, "bench: %v\n", err)
		return 1
	}
	ctx, cancel := withStepTimeout(context.Background(), timeout)
	defer cancel()
	var cleanups cleanupStack
	signals := installCleanupSignalHandler(cancel, &cleanups)
	defer signals.stop()
	rc := r.runBench(ctx, workDir, baseSpec, groups, outDirOverride, "bench", &cleanups, out)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		fmt.Fprintf(out, "bench: timed out after %s (AMBI_TEST_STEP_TIMEOUT)\n", timeout)
		return 1
	}
	return rc
}

func (r *Runner) runBench(ctx context.Context, workDir, baseSpec string, groups []string, outDirOverride, tierLabel string, cleanups *cleanupStack, out io.Writer) int {
	cmds := stepCommands{ctx: ctx, cleanups: cleanups, grace: r.stopGrace, log: out}
	settings, err := parseBenchSettings(r.Config)
	if err != nil {
		fmt.Fprintf(out, "bench: %v\n", err)
		return 1
	}
	if len(groups) == 0 {
		groups = settings.Groups
	}

	baseRev, err := r.gitOutput(workDir, "rev-parse", "--verify", baseSpec+"^{commit}")
	if err != nil {
		fmt.Fprintf(out, "bench: invalid base revision %q: %v\n", baseSpec, err)
		return 1
	}
	// The initial date-control baseline has no date benchmarks (ADR-051).
	dateAbsolute := r.gitRun(workDir, "cat-file", "-e", baseRev+":ui/date_bench_test.go") != nil

	host := r.OS + "/" + runtime.GOARCH
	hostAllowed := false
	for _, h := range settings.Hosts {
		if h == host {
			hostAllowed = true
			break
		}
	}

	outDir := outDirOverride
	if outDir == "" {
		outDir = settings.OutDir
	}
	if outDir == "" {
		stamp := r.Now().UTC().Format("20060102T150405Z")
		outDir = filepath.Join(r.StateDir, "bench", stamp)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Fprintf(out, "bench: create output dir %s: %v\n", outDir, err)
		return 1
	}

	reportPath := filepath.Join(outDir, "report.txt")
	var reportBuf bytes.Buffer
	recordLine := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		fmt.Fprintln(out, line)
		reportBuf.WriteString(line)
		reportBuf.WriteByte('\n')
		_ = os.WriteFile(reportPath, reportBuf.Bytes(), 0o644)
	}

	changed, err := ChangedFiles(workDir, baseRev)
	if err != nil {
		fmt.Fprintf(out, "bench: list changed files: %v\n", err)
		return 1
	}

	type resolvedGroup struct {
		name      string
		dir       string
		benchTime string
		regex     string
	}
	copySet := map[string]bool{}
	for _, f := range settings.CopyFiles {
		copySet[f] = true
	}

	var runGroups []resolvedGroup
	copyWarnings := 0
	for _, g := range groups {
		if !isBenchGroupKey(benchGroupEnvPrefix + g) {
			fmt.Fprintf(out, "bench: bad group name %s\n", g)
			return 1
		}
		spec := r.Config.Get(benchGroupEnvPrefix + g)
		if spec == "" {
			fmt.Fprintf(out, "bench: %s%s is not set\n", benchGroupEnvPrefix, g)
			return 1
		}
		dir, bt, reStr, err := parseBenchGroupSpec(spec)
		if err != nil {
			fmt.Fprintf(out, "bench: %s%s: %v\n", benchGroupEnvPrefix, g, err)
			return 1
		}
		if !settings.Force {
			_, hit, err := EvalDepsOf(workDir, dir, true, changed)
			if err != nil {
				fmt.Fprintf(out, "bench: %v\n", err)
				return 1
			}
			if !hit {
				fmt.Fprintf(out, "bench: %s skipped, no package it depends on changed\n", g)
				continue
			}
		}
		runGroups = append(runGroups, resolvedGroup{
			name:      g,
			dir:       strings.TrimSuffix(dir, "/"),
			benchTime: bt,
			regex:     reStr,
		})

		// Warn when candidate modifies benchmark functions without AMBI_TEST_BENCH_COPY (rule 1).
		dirPrefix := strings.TrimSuffix(dir, "/") + "/"
		for _, f := range changed {
			if !strings.HasPrefix(f, dirPrefix) {
				continue
			}
			rest := strings.TrimPrefix(f, dirPrefix)
			if strings.Contains(rest, "/") || !strings.HasSuffix(rest, "_test.go") {
				continue
			}
			if copySet[f] {
				continue
			}
			if dateAbsolute && f == "ui/date_bench_test.go" {
				continue
			}
			if data, err := readRepoFile(workDir, f); err == nil && matchLines(regexp.MustCompile(`^func Benchmark`), data) {
				recordLine("bench: %s changes benchmarks; set AMBI_TEST_BENCH_COPY so the base runs the same file (rule 1)", f)
				copyWarnings++
			}
		}
	}

	if len(runGroups) == 0 {
		fmt.Fprintf(out, "bench: no group to run: nothing the %d group(s) depend on changed since %s\n", len(groups), baseRev)
		if copyWarnings > 0 {
			return 2
		}
		return 0
	}

	// Clamp LockWait to the context deadline while preserving caller wait budgets.
	if deadline, ok := ctx.Deadline(); ok {
		settings.LockWait = min(settings.LockWait, max(0, time.Until(deadline)))
	}
	lockPath := ResolveExclusiveLockPath(r.Config)
	headRev, _ := r.gitOutput(workDir, "rev-parse", "HEAD")
	lockMeta := BuildLockMeta(workDir, "bench", tierLabel, headRev, r.Now())

	var cleanupMu sync.Mutex
	var activeLock *ExclusiveLock
	setActiveLock := func(l *ExclusiveLock) {
		cleanupMu.Lock()
		activeLock = l
		cleanupMu.Unlock()
	}
	releaseLock := func(announce bool) {
		cleanupMu.Lock()
		l := activeLock
		activeLock = nil
		cleanupMu.Unlock()
		if l != nil && l.release() && announce {
			fmt.Fprintln(out, "bench: exclusive lock released")
		}
	}
	runOrYieldLock := cleanups.pushScoped(
		func() { releaseLock(false) },
		func() { releaseLock(true) },
	)
	defer runOrYieldLock()

	probe := r.BenchProbe
	if probe.LoadAvg == nil {
		probe = cmds.defaultBenchHostProbe(r.OS, r.linuxDockerEnv())
	}
	swapToSharedLock := func() error {
		cleanupMu.Lock()
		l := activeLock
		cleanupMu.Unlock()
		if l == nil {
			return nil
		}
		downgradeWait := min(max(settings.LockWait, 0), 30*time.Second)
		wasExcl, err := l.downgradeToSharedWith(ctx, downgradeWait, r.lockPollInterval, out, r.Now, wrapDurationSleep(probe.Sleep))
		if wasExcl {
			fmt.Fprintln(out, "bench: exclusive lock released")
		}
		return err
	}

	waiter := newBenchTimingWaiter(ctx, settings, probe, r.Now, os.Getpid(), out)
	initialLock, timingBlocked, lockRC := r.acquireBenchInitialLock(ctx, hostAllowed, host, settings, lockPath, lockMeta, waiter, probe, out)
	if lockRC != 0 {
		return lockRC
	}
	setActiveLock(initialLock)

	workTmp, err := os.MkdirTemp("", "ambi-bench.*")
	if err != nil {
		fmt.Fprintf(out, "bench: create temp dir: %v\n", err)
		return 1
	}
	baseTree := filepath.Join(workTmp, "base")

	var workOnce sync.Once
	cleanupWork := func() {
		workOnce.Do(func() {
			_ = r.gitRun(workDir, "worktree", "remove", "--force", baseTree)
			_ = os.RemoveAll(workTmp)
		})
	}
	runOrYieldWork := cleanups.pushScoped(cleanupWork, cleanupWork)
	defer runOrYieldWork()

	if len(timingBlocked) == 0 {
		var waitErr error
		timingBlocked, waitErr = waiter.waitQuiet("lock")
		if waitErr != nil {
			fmt.Fprintf(out, "bench: %v\n", waitErr)
			return 1
		}
		if len(timingBlocked) > 0 {
			if err := swapToSharedLock(); err != nil {
				fmt.Fprintf(out, "bench: downgrade to shared lock: %v\n", err)
				return 1
			}
		}
	}
	if len(timingBlocked) > 0 {
		allocRounds := effectiveAllocRounds(settings)
		for _, reason := range timingBlocked {
			recordLine("bench: timing unjudged: %s (allocation metrics will still be judged in %d rounds; D2094, D2095)", reason, allocRounds)
		}
	}

	if err := cmds.run(workDir, nil, nil, out, "git", "worktree", "add", "--detach", "-q", baseTree, baseRev); err != nil {
		fmt.Fprintf(out, "bench: git worktree add %s: %v\n", baseRev, err)
		return 1
	}
	// Without the untracked native libraries, GPU benchmarks skip on the base
	// side and benchstat has nothing to compare.
	linkThirdParty(workDir, baseTree, out)
	for _, f := range settings.CopyFiles {
		src := filepath.Join(workDir, filepath.FromSlash(f))
		dst := filepath.Join(baseTree, filepath.FromSlash(f))
		data, err := os.ReadFile(src)
		if err != nil {
			fmt.Fprintf(out, "bench: copy %s: %v\n", f, err)
			return 1
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			fmt.Fprintf(out, "bench: mkdir for %s: %v\n", f, err)
			return 1
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			fmt.Fprintf(out, "bench: write %s: %v\n", f, err)
			return 1
		}
	}

	// Write env.txt.
	groupNames := make([]string, 0, len(runGroups))
	for _, g := range runGroups {
		groupNames = append(groupNames, g.name)
	}
	envText := r.buildBenchEnvText(cmds, workDir, baseRev, groupNames, settings, probe, len(timingBlocked) > 0)
	_ = os.WriteFile(filepath.Join(outDir, "env.txt"), []byte(envText), 0o644)
	_, _ = io.WriteString(out, envText)

	// Build each needed test binary once per side (base and cand).
	builtBin := map[string]string{}
	treeOf := func(side string) string {
		if side == "base" {
			return baseTree
		}
		return workDir
	}
	for _, g := range runGroups {
		for _, side := range []string{"base", "cand"} {
			if g.name == "date" && dateAbsolute && side == "base" {
				continue
			}
			key := side + ":" + g.dir
			if _, ok := builtBin[key]; ok {
				continue
			}
			flat := strings.ReplaceAll(g.dir, "/", "_")
			binPath := filepath.Join(workTmp, fmt.Sprintf("%s.%s.test", side, flat))
			// -trimpath eliminates worktree path differences so identical base and
			// candidate revisions compile to bit-for-bit identical test binaries.
			if err := cmds.run(treeOf(side), r.Config.ChildEnv(), out, out, "go", benchBuildArgs(g.dir, binPath)...); err != nil {
				fmt.Fprintf(out, "bench: build %s %s: %v\n", side, g.dir, err)
				return 1
			}
			builtBin[key] = binPath
		}
	}

	// Resolve/build benchstat once before sampling so runBenchstat never hits
	// GOPROXY or recompiles between groups (prevents mid-run network EOFs; D2094).
	benchstatCmd, err := resolveBenchstatCmd(workDir, workTmp, r.StateDir, r.OS, settings.BenchstatCmd, r.Config.ChildEnv(), cmds)
	if err != nil {
		fmt.Fprintf(out, "bench: prepare benchstat: %v\n", err)
		return 1
	}

	othersPath := filepath.Join(outDir, "others.txt")
	var othersBuf bytes.Buffer
	otherBenchDetected := false

	runRoundsRange := func(prefix, dir, bt, reStr string, sides []string, startRound, endRound, totalRounds int, appendFiles bool) error {
		files := make(map[string]*os.File, len(sides))
		defer func() {
			for _, f := range files {
				_ = f.Close()
			}
		}()
		flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		if appendFiles {
			flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		}
		for _, side := range sides {
			f, err := os.OpenFile(filepath.Join(outDir, prefix+"."+side+".txt"), flags, 0o644)
			if err != nil {
				return err
			}
			files[side] = f
		}

		for round := startRound; round <= endRound; round++ {
			for _, side := range roundSideOrder(sides, round) {
				if err := cmds.ctx.Err(); err != nil {
					return err
				}
				if len(timingBlocked) == 0 && !otherBenchDetected {
					busy := probe.OtherBenchmarks(os.Getpid())
					if err := cmds.ctx.Err(); err != nil {
						return err
					}
					if len(busy) > 0 {
						otherBenchDetected = true
						if err := swapToSharedLock(); err != nil {
							return fmt.Errorf("downgrade to shared lock: %w", err)
						}
						for _, bLine := range busy {
							othersBuf.WriteString(bLine)
							othersBuf.WriteByte('\n')
						}
						fmt.Fprintf(&othersBuf, "bench: other benchmarks running before %s round %d %s\n", prefix, round, side)
						_ = os.WriteFile(othersPath, othersBuf.Bytes(), 0o644)
					}
				}
				binPath := builtBin[side+":"+dir]
				pkgDir := filepath.Join(treeOf(side), filepath.FromSlash(dir))
				env := r.Config.ChildEnv("GOMAXPROCS=" + strconv.Itoa(settings.GOMAXPROCS))
				if err := cmds.run(pkgDir, env, files[side], out, binPath,
					"-test.run", "^$",
					"-test.bench", reStr,
					"-test.benchtime", bt,
					"-test.benchmem",
					"-test.count", "1",
					"-test.timeout", "60m",
				); err != nil {
					return fmt.Errorf("run %s %s round %d: %w", prefix, side, round, err)
				}
			}
			_, rawLoad, _ := probe.LoadAvg()
			if rawLoad == "" {
				rawLoad = "unknown"
			}
			fmt.Fprintf(out, "bench: %s round %d/%d done (load %s)\n", prefix, round, totalRounds, rawLoad)
		}
		return nil
	}
	currentRounds := func() int {
		if len(timingBlocked) > 0 || otherBenchDetected {
			return effectiveAllocRounds(settings)
		}
		return settings.Rounds
	}
	runRounds := func(prefix, dir, bt, reStr string, sides []string) error {
		n := currentRounds()
		return runRoundsRange(prefix, dir, bt, reStr, sides, 1, n, n, false)
	}

	benchstatText := func(prefix string, args ...string) ([]byte, error) {
		var buf bytes.Buffer
		argv := append(slices.Clone(benchstatCmd[1:]), args...)
		err := cmds.run(workDir, r.Config.ChildEnv(), &buf, &buf, benchstatCmd[0], argv...)
		_ = os.WriteFile(filepath.Join(outDir, prefix+".benchstat.txt"), buf.Bytes(), 0o644)
		_, _ = out.Write(buf.Bytes())
		if err != nil {
			return nil, fmt.Errorf("benchstat text %s: %w", prefix, err)
		}
		return buf.Bytes(), nil
	}

	runBenchstatSingle := func(prefix string) error {
		txtOut, err := benchstatText(prefix, "cand="+filepath.Join(outDir, prefix+".cand.txt"))
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(txtOut)) == 0 {
			return fmt.Errorf("benchstat text %s produced empty output", prefix)
		}
		return nil
	}

	runBenchstat := func(prefix string) ([]BenchRow, error) {
		baseArg := "base=" + filepath.Join(outDir, prefix+".base.txt")
		candArg := "cand=" + filepath.Join(outDir, prefix+".cand.txt")

		if _, err := benchstatText(prefix, "-alpha", settings.Alpha, baseArg, candArg); err != nil {
			return nil, err
		}

		csvArgs := append(slices.Clone(benchstatCmd[1:]), "-alpha", settings.Alpha, "-format", "csv", baseArg, candArg)
		csvOut, err := cmds.output(workDir, r.Config.ChildEnv(), benchstatCmd[0], csvArgs...)
		_ = os.WriteFile(filepath.Join(outDir, prefix+".csv"), csvOut, 0o644)
		if err != nil {
			return nil, fmt.Errorf("benchstat csv %s: %w", prefix, err)
		}
		return ParseBenchCSV(bytes.NewReader(csvOut))
	}

	shortTimeN, hasShortTimeN := parseBenchCount(settings.ShortTime)
	if !hasShortTimeN {
		shortTimeN = 0
	}

	waitBeforeStage := func(stage string) error {
		if len(timingBlocked) > 0 || otherBenchDetected {
			return nil
		}
		reasons, err := waiter.waitQuiet(stage)
		if err != nil {
			return err
		}
		if len(reasons) > 0 {
			if err := swapToSharedLock(); err != nil {
				return fmt.Errorf("downgrade to shared lock: %w", err)
			}
			allocRounds := effectiveAllocRounds(settings)
			for _, reason := range reasons {
				timingBlocked = append(timingBlocked, reason)
				recordLine("bench: timing unjudged: %s (allocation metrics will still be judged in %d rounds; D2094, D2095)", reason, allocRounds)
			}
		}
		return nil
	}

	allocNotes := 0
	timingFails := 0
	timingNotes := 0
	timingNoises := 0

	bothSides := []string{"base", "cand"}
	for gi, g := range runGroups {
		if gi > 0 {
			if err := waitBeforeStage(g.name); err != nil {
				fmt.Fprintf(out, "bench: %v\n", err)
				return 1
			}
		}
		if g.name == "date" && dateAbsolute {
			fmt.Fprintf(out, "bench: date has no baseline at %s, recording absolute values\n", baseRev)
			if err := runRounds(g.name, g.dir, g.benchTime, g.regex, []string{"cand"}); err != nil {
				fmt.Fprintf(out, "bench: %v\n", err)
				return 1
			}
			if err := runBenchstatSingle(g.name); err != nil {
				fmt.Fprintf(out, "bench: %v\n", err)
				return 1
			}
			continue
		}
		_, loadBefore, _ := probe.LoadAvg()
		if loadBefore == "" {
			loadBefore = "unknown"
		}
		if err := runRounds(g.name, g.dir, g.benchTime, g.regex, bothSides); err != nil {
			fmt.Fprintf(out, "bench: %v\n", err)
			return 1
		}
		_, loadAfter, _ := probe.LoadAvg()
		if loadAfter == "" {
			loadAfter = "unknown"
		}

		rows, err := runBenchstat(g.name)
		if err == nil && g.name == "render" {
			err = checkRenderCoverage(rows, g.regex)
		}
		if err != nil {
			recordLine("bench: %s failed: %v", g.name, err)
			return 1
		}

		judgeTiming := len(timingBlocked) == 0 && !otherBenchDetected
		btN, hasBtN := parseBenchCount(g.benchTime)
		curCount := 0
		if hasBtN {
			curCount = btN
		}

		verdicts := JudgeBenchCSV(rows, JudgeOptions{
			FailPct:     settings.FailPct,
			NotePct:     settings.NotePct,
			NoisePct:    settings.NoisePct,
			ShortNS:     settings.ShortNS,
			CurCount:    curCount,
			ShortCount:  shortTimeN,
			TieredRerun: true,
			JudgeTiming: judgeTiming,
		})

		shortIdx := 0
		noiseIdx := 0
		var groupTopCPU []string
		groupTopSampled := false
		judgeFinalTiming := func(rows []BenchRow, label, lBefore, lAfter string) {
			fVerdicts := JudgeBenchCSV(rows, JudgeOptions{
				FailPct:     settings.FailPct,
				NotePct:     settings.NotePct,
				NoisePct:    settings.NoisePct,
				ShortNS:     settings.ShortNS,
				CurCount:    0,
				ShortCount:  shortTimeN,
				TieredRerun: false,
				JudgeTiming: true,
			})
			var fTopCPU []string
			fTopSampled := false
			for _, fv := range fVerdicts {
				if fv.Unit != "sec/op" {
					continue
				}
				switch fv.Kind {
				case VerdictFail:
					recordLine("bench: %s regression %s (rules 3, 8, 9): %s", g.name, label, fv.Summary())
					timingFails++
				case VerdictNote:
					recordLine("bench: %s explain %s (rules 3, 8, 9): %s", g.name, label, fv.Summary())
					timingNotes++
				case VerdictNoise:
					if !fTopSampled && probe.TopCPU != nil {
						fTopCPU = probe.TopCPU(os.Getpid())
						fTopSampled = true
					}
					recordLine("bench: %s unjudged %s (noise > %.4g%%, rules 8, 9): %s (%s)",
						g.name, label, settings.NoisePct, fv.NoiseSummary(), formatNoiseContext(lBefore, lAfter, fTopCPU))
					timingNoises++
				}
			}
		}

		for _, v := range verdicts {
			switch v.Kind {
			case VerdictFail:
				recordLine("bench: %s regression (rule 3): %s", g.name, v.Summary())
				timingFails++

			case VerdictNote:
				if v.Unit == "sec/op" {
					recordLine("bench: %s explain (rule 3): %s", g.name, v.Summary())
					timingNotes++
				} else {
					recordLine("bench: %s allocation explain (rule 6): %s", g.name, v.Summary())
					allocNotes++
				}

			case VerdictAlloc1:
				recordLine("bench: %s allocs/op differ by one (rule 7), compare MemAllocs/N: %s", g.name, v.Summary())
				allocNotes++

			case VerdictNoise:
				if settings.NoiseRounds > settings.Rounds && len(timingBlocked) == 0 && !otherBenchDetected {
					noiseIdx++
					prefix := fmt.Sprintf("%s.noise%d", g.name, noiseIdx)
					fmt.Fprintf(out, "bench: %s %s is noisy (CI ±%s / ±%s), rerunning %d rounds at %s (rule 9)\n",
						g.name, v.Name, v.BaseCI, v.CandCI, settings.NoiseRounds, g.benchTime)
					if err := waitBeforeStage(prefix); err != nil {
						fmt.Fprintf(out, "bench: %v\n", err)
						return 1
					}
					if len(timingBlocked) > 0 || otherBenchDetected {
						continue
					}
					_, nLoadBefore, _ := probe.LoadAvg()
					if nLoadBefore == "" {
						nLoadBefore = "unknown"
					}
					if err := runRoundsRange(prefix, g.dir, g.benchTime, benchSingleRegex(v.Name, settings.GOMAXPROCS), bothSides, 1, settings.NoiseRounds, settings.NoiseRounds, false); err != nil {
						fmt.Fprintf(out, "bench: %v\n", err)
						return 1
					}
					_, nLoadAfter, _ := probe.LoadAvg()
					if nLoadAfter == "" {
						nLoadAfter = "unknown"
					}
					nRows, err := runBenchstat(prefix)
					if err != nil {
						fmt.Fprintf(out, "bench: %v\n", err)
						return 1
					}
					if otherBenchDetected {
						continue
					}
					judgeFinalTiming(nRows, fmt.Sprintf("at %s (n=%d)", g.benchTime, settings.NoiseRounds), nLoadBefore, nLoadAfter)
					continue
				}
				if !groupTopSampled && probe.TopCPU != nil {
					groupTopCPU = probe.TopCPU(os.Getpid())
					groupTopSampled = true
				}
				recordLine("bench: %s unjudged (noise > %.4g%%, rule 9): %s (%s)",
					g.name, settings.NoisePct, v.NoiseSummary(), formatNoiseContext(loadBefore, loadAfter, groupTopCPU))
				timingNoises++

			case VerdictShort:
				shortIdx++
				prefix := fmt.Sprintf("%s.short%d", g.name, shortIdx)
				rerunTime := fmt.Sprintf("%dx", v.RerunCount)
				if v.ShortReason == "noise" {
					fmt.Fprintf(out, "bench: %s %s is short and noisy (CI ±%s / ±%s), rerunning at %s (rules 8, 9)\n",
						g.name, v.Name, v.BaseCI, v.CandCI, rerunTime)
				} else {
					fmt.Fprintf(out, "bench: %s %s is short (%s -> %s %s %s), rerunning at %s (rule 8)\n",
						g.name, v.Name, v.BaseRaw, v.CandRaw, v.VsBase, v.P, rerunTime)
				}
				if err := waitBeforeStage(prefix); err != nil {
					fmt.Fprintf(out, "bench: %v\n", err)
					return 1
				}
				if len(timingBlocked) > 0 || otherBenchDetected {
					continue
				}
				_, sLoadBefore, _ := probe.LoadAvg()
				if sLoadBefore == "" {
					sLoadBefore = "unknown"
				}
				if err := runRounds(prefix, g.dir, rerunTime, benchSingleRegex(v.Name, settings.GOMAXPROCS), bothSides); err != nil {
					fmt.Fprintf(out, "bench: %v\n", err)
					return 1
				}
				_, sLoadAfter, _ := probe.LoadAvg()
				if sLoadAfter == "" {
					sLoadAfter = "unknown"
				}
				sRows, err := runBenchstat(prefix)
				if err != nil {
					fmt.Fprintf(out, "bench: %v\n", err)
					return 1
				}
				if otherBenchDetected {
					// Competing benchmark detected during rerun; timing becomes unjudged.
					continue
				}
				sVerdicts := JudgeBenchCSV(sRows, JudgeOptions{
					FailPct:     settings.FailPct,
					NotePct:     settings.NotePct,
					NoisePct:    settings.NoisePct,
					ShortNS:     settings.ShortNS,
					CurCount:    0,
					ShortCount:  shortTimeN,
					TieredRerun: false,
					JudgeTiming: true,
				})
				var sTopCPU []string
				sTopSampled := false
				extendedNoise := false
				for _, sv := range sVerdicts {
					if sv.Unit != "sec/op" {
						continue
					}
					switch sv.Kind {
					case VerdictFail:
						recordLine("bench: %s regression at %s (rules 3, 8): %s", g.name, rerunTime, sv.Summary())
						timingFails++
					case VerdictNote:
						recordLine("bench: %s explain at %s (rules 3, 8): %s", g.name, rerunTime, sv.Summary())
						timingNotes++
					case VerdictNoise:
						if !extendedNoise && settings.NoiseRounds > settings.Rounds && len(timingBlocked) == 0 && !otherBenchDetected {
							extendedNoise = true
							fmt.Fprintf(out, "bench: %s %s still noisy at %s (CI ±%s / ±%s), extending to %d rounds (rules 8, 9)\n",
								g.name, sv.Name, rerunTime, sv.BaseCI, sv.CandCI, settings.NoiseRounds)
							if err := waitBeforeStage(prefix + ".ext"); err != nil {
								fmt.Fprintf(out, "bench: %v\n", err)
								return 1
							}
							if len(timingBlocked) > 0 || otherBenchDetected {
								continue
							}
							if err := runRoundsRange(prefix, g.dir, rerunTime, benchSingleRegex(v.Name, settings.GOMAXPROCS), bothSides, settings.Rounds+1, settings.NoiseRounds, settings.NoiseRounds, true); err != nil {
								fmt.Fprintf(out, "bench: %v\n", err)
								return 1
							}
							_, eLoadAfter, _ := probe.LoadAvg()
							if eLoadAfter == "" {
								eLoadAfter = "unknown"
							}
							eRows, err := runBenchstat(prefix)
							if err != nil {
								fmt.Fprintf(out, "bench: %v\n", err)
								return 1
							}
							if otherBenchDetected {
								continue
							}
							judgeFinalTiming(eRows, fmt.Sprintf("at %s (n=%d)", rerunTime, settings.NoiseRounds), sLoadBefore, eLoadAfter)
							continue
						}
						if !sTopSampled && probe.TopCPU != nil {
							sTopCPU = probe.TopCPU(os.Getpid())
							sTopSampled = true
						}
						recordLine("bench: %s unjudged at %s (noise > %.4g%%, rules 8, 9): %s (%s)",
							g.name, rerunTime, settings.NoisePct, sv.NoiseSummary(), formatNoiseContext(sLoadBefore, sLoadAfter, sTopCPU))
						timingNoises++
					}
				}
			}
		}
	}

	if otherBenchDetected {
		timingBlocked = append(timingBlocked, fmt.Sprintf("other benchmarks ran during the comparison (rule 4, see %s)", othersPath))
		recordLine("bench: other benchmarks ran during the comparison (rule 4), see %s", othersPath)
	}

	// Emit split allocation vs timing summary (D2094).
	if allocNotes == 0 {
		recordLine("bench: allocation: pass")
	} else {
		recordLine("bench: allocation: explain (%d item(s))", allocNotes)
	}

	status, summaryLines := summarizeBenchTiming(timingFails, timingNoises, timingNotes, allocNotes, copyWarnings, timingBlocked, settings.NoisePct)
	for _, line := range summaryLines {
		recordLine("%s", line)
	}

	fmt.Fprintf(out, "bench: result %d, data in %s\n", status, outDir)
	return status
}

// summarizeBenchTiming decides the overall bench exit status and summary lines.
// Real timing regressions (status 1) always take precedence over blocked or
// noisy unjudged items (status 2).
func summarizeBenchTiming(timingFails, timingNoises, timingNotes, allocNotes, copyWarnings int, timingBlocked []string, noisePct float64) (status int, lines []string) {
	switch {
	case timingFails > 0:
		if timingNoises > 0 {
			lines = append(lines, fmt.Sprintf("bench: timing: regression (%d item(s), %d noisy item(s))", timingFails, timingNoises))
		} else {
			lines = append(lines, fmt.Sprintf("bench: timing: regression (%d item(s))", timingFails))
		}
		if len(timingBlocked) > 0 {
			lines = append(lines, fmt.Sprintf("bench: timing: unjudged (%s)", strings.Join(timingBlocked, "; ")))
		}
		return 1, lines
	case len(timingBlocked) > 0:
		return 2, []string{fmt.Sprintf("bench: timing: unjudged (%s)", strings.Join(timingBlocked, "; "))}
	case timingNoises > 0 && timingNotes > 0:
		return 2, []string{fmt.Sprintf("bench: timing: unjudged (%d noisy item(s), %d note(s))", timingNoises, timingNotes)}
	case timingNoises > 0:
		return 2, []string{fmt.Sprintf("bench: timing: unjudged (noise > %.4g%% on %d item(s))", noisePct, timingNoises)}
	case timingNotes > 0:
		return 2, []string{fmt.Sprintf("bench: timing: explain (%d item(s))", timingNotes)}
	default:
		if allocNotes > 0 || copyWarnings > 0 {
			return 2, []string{"bench: timing: pass"}
		}
		return 0, []string{"bench: timing: pass"}
	}
}

// roundSideOrder flips the execution order of a two-sided A/B pair on even
// rounds (odd: base->cand, even: cand->base) so periodic OS scheduling or
// thermal/frequency cycles cannot systematically bias one side (D2094).
func roundSideOrder(sides []string, round int) []string {
	if len(sides) == 2 && round%2 == 0 {
		return []string{sides[1], sides[0]}
	}
	return sides
}

func (r *Runner) buildBenchEnvText(cmds stepCommands, workDir, baseRev string, groups []string, settings BenchSettings, probe BenchHostProbe, allocOnly bool) string {
	var b strings.Builder
	baseSubj, _ := r.gitOutput(workDir, "log", "-1", "--format=%s", baseRev)
	fmt.Fprintf(&b, "base %s (%s)\n", baseRev, baseSubj)

	headRev, _ := r.gitOutput(workDir, "rev-parse", "HEAD")
	dirty := ""
	if err := r.gitRun(workDir, "diff", "--quiet", "HEAD"); err != nil {
		dirty = " with uncommitted changes"
	}
	fmt.Fprintf(&b, "candidate %s%s\n", headRev, dirty)
	if allocOnly {
		fmt.Fprintf(&b, "groups %s; GOMAXPROCS=%d; rounds %d (allocation-only; full rounds %d)\n",
			strings.Join(groups, " "), settings.GOMAXPROCS, effectiveAllocRounds(settings), settings.Rounds)
	} else if settings.NoiseRounds > settings.Rounds {
		fmt.Fprintf(&b, "groups %s; GOMAXPROCS=%d; rounds %d (noise_rounds %d); noise_pct %.4g; max_load %.4g\n",
			strings.Join(groups, " "), settings.GOMAXPROCS, settings.Rounds, settings.NoiseRounds, settings.NoisePct, settings.MaxLoad)
	} else {
		fmt.Fprintf(&b, "groups %s; GOMAXPROCS=%d; rounds %d; noise_pct %.4g; max_load %.4g\n",
			strings.Join(groups, " "), settings.GOMAXPROCS, settings.Rounds, settings.NoisePct, settings.MaxLoad)
	}
	if version, err := cmds.output(workDir, nil, "go", "version"); err == nil {
		fmt.Fprintln(&b, strings.TrimSpace(string(version)))
	}
	if out := captureCmd(workDir, "uname", "-a"); out != "" {
		b.WriteString(out)
		b.WriteByte('\n')
	}
	if r.OS == "darwin" {
		appendCmdLine(&b, workDir, "sysctl", "-n", "machdep.cpu.brand_string", "hw.memsize")
		if batt := captureCmd(workDir, "pmset", "-g", "batt"); batt != "" {
			first, _, _ := strings.Cut(batt, "\n")
			b.WriteString(first)
			b.WriteByte('\n')
		}
	}
	if _, rawLoad, ok := probe.LoadAvg(); ok {
		fmt.Fprintf(&b, "load %s\n", rawLoad)
	}
	if probe.TopCPU != nil {
		if top := probe.TopCPU(os.Getpid()); len(top) > 0 {
			fmt.Fprintf(&b, "top_cpu %s\n", strings.Join(top, ", "))
		} else {
			b.WriteString("top_cpu none\n")
		}
	}
	return b.String()
}

// resolveBenchstatCmd turns a default "go run <pkg>@<ver>" benchstat command
// into a local prebuilt binary so repeated runBenchstat invocations never query
// GOPROXY or fail mid-run on transient network errors (D2094).
// Non-"go run" commands (custom binaries or test scripts) are returned unchanged.
func resolveBenchstatCmd(workDir, workTmp, stateDir, goos string, cmd, env []string, cmds stepCommands) ([]string, error) {
	if len(cmd) < 3 || cmd[0] != "go" || cmd[1] != "run" {
		return cmd, nil
	}
	pkgSpec := cmd[2]
	pkgPath, ver, hasAt := strings.Cut(pkgSpec, "@")
	if !hasAt || pkgPath == "" || ver == "" {
		return cmd, nil
	}
	extraArgs := cmd[3:]
	base := path.Base(pkgPath)
	if base == "" || base == "." || base == "/" {
		return cmd, nil
	}
	exeExt := ""
	if goos == "windows" {
		exeExt = ".exe"
	}

	pinned := ver != "latest"
	cachedBin := ""
	if pinned && stateDir != "" {
		cachedBin = filepath.Join(stateDir, "bin", fmt.Sprintf("%s-%s%s", base, sanitizeFilePart(ver), exeExt))
		if st, err := os.Stat(cachedBin); err == nil && !st.IsDir() {
			return append([]string{cachedBin}, extraArgs...), nil
		}
	}

	tmpBinDir := filepath.Join(workTmp, "benchstat-bin")
	if err := os.MkdirAll(tmpBinDir, 0o755); err != nil {
		return nil, err
	}
	tmpBin := filepath.Join(tmpBinDir, base+exeExt)

	built := false
	// First try building completely offline from GOMODCACHE when a pinned
	// version is already cached (Go 1.27 "go install pkg@ver" still contacts
	// GOPROXY to check deprecation even when the module is cached locally).
	if pinned {
		if modDir, subPkg, ok := findCachedGoModule(cmds, workDir, env, pkgPath, ver); ok {
			offline := append(slices.Clone(env), "GOPROXY=off")
			built = cmds.run(modDir, offline, cmds.log, cmds.log, "go", "build", "-o", tmpBin, subPkg) == nil
		}
	}

	if !built {
		installEnv := append(slices.Clone(env), "GOBIN="+tmpBinDir)
		if err := cmds.run(workDir, installEnv, cmds.log, cmds.log, "go", "install", pkgSpec); err != nil {
			return nil, fmt.Errorf("go install %s: %w", pkgSpec, err)
		}
	}

	if _, err := os.Stat(tmpBin); err != nil {
		return nil, fmt.Errorf("expected built binary %s: %w", tmpBin, err)
	}
	if cachedBin != "" {
		if err := copyFileAtomic(tmpBin, cachedBin, 0o755); err == nil {
			return append([]string{cachedBin}, extraArgs...), nil
		}
	}
	return append([]string{tmpBin}, extraArgs...), nil
}

func findCachedGoModule(cmds stepCommands, workDir string, env []string, pkgPath, ver string) (modDir, subPkg string, ok bool) {
	out, err := cmds.output(workDir, env, "go", "env", "GOMODCACHE")
	if err != nil {
		return "", "", false
	}
	modCache := strings.TrimSpace(string(out))
	if modCache == "" {
		return "", "", false
	}
	parts := strings.Split(pkgPath, "/")
	for n := len(parts); n >= 1; n-- {
		modPath := strings.Join(parts[:n], "/")
		candDir := filepath.Join(modCache, filepath.FromSlash(escapeModPath(modPath))+"@"+ver)
		if st, err := os.Stat(filepath.Join(candDir, "go.mod")); err == nil && !st.IsDir() {
			if n == len(parts) {
				return candDir, ".", true
			}
			return candDir, "./" + strings.Join(parts[n:], "/"), true
		}
	}
	return "", "", false
}

func escapeModPath(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c >= 'A' && c <= 'Z' {
			b.WriteByte('!')
			b.WriteByte(c + ('a' - 'A'))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func sanitizeFilePart(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", dst, os.Getpid())
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
