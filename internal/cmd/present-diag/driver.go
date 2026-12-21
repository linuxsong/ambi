package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

const (
	backendWGPU               = "wgpu"
	backendMetal              = "metal"
	maxMissingFeedbackPercent = 1
)

// driverConfig is the presentation timing diagnostic schedule: every condition
// runs once per round, in a random order within the round, each until frames frames.
type driverConfig struct {
	backend    string
	rounds     int
	frames     int
	conditions []string
	seed       uint64
	screen     string
	timeout    time.Duration
	out        string
	keep       bool
}

// conditionEnv maps a condition to the render executor it selects.
var conditionEnv = map[string]string{
	"inline":   "AMBI_RENDER_THREAD=0",
	"threaded": "AMBI_RENDER_THREAD=1",
}

var probeAgreementRe = regexp.MustCompile(`^(\d+) frames shown on both sides;\s*(\d+) checked.*?; (\d+) disagree on discard, (\d+) shown without feedback\.?$`)

type probeAgreementStats struct {
	shown           int
	checked         int
	discardMismatch int
	missingFeedback int
}

func (s probeAgreementStats) missingSummary() string {
	totalShown := s.shown + s.missingFeedback
	if totalShown <= 0 {
		return "0/0 (0.00%)"
	}
	return fmt.Sprintf("%d/%d (%.2f%%)", s.missingFeedback, totalShown, 100*float64(s.missingFeedback)/float64(totalShown))
}

func parseDriverFlags(args []string, stderr io.Writer) (driverConfig, error) {
	cfg := driverConfig{backend: backendWGPU, seed: uint64(time.Now().UnixNano())}
	fs := flag.NewFlagSet("present-diag run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.backend, "backend", cfg.backend, "GPU backend: wgpu or metal (metal requires darwin/arm64)")
	fs.IntVar(&cfg.rounds, "rounds", 3, "rounds; each runs every condition once")
	fs.IntVar(&cfg.frames, "frames", 1800, "frames per run")
	conditions := fs.String("conditions", "inline,threaded", "comma-separated conditions: inline, threaded")
	fs.Uint64Var(&cfg.seed, "seed", cfg.seed, "seed for the order within each round")
	defaultScreen := ""
	if runtime.GOOS == "darwin" {
		defaultScreen = "builtin"
	}
	fs.StringVar(&cfg.screen, "screen", defaultScreen, "macOS screen for the window: builtin, main, external or an NSScreen index; empty leaves it on the focused screen")
	fs.DurationVar(&cfg.timeout, "timeout", 2*time.Minute, "limit for each build, run and summary step")
	fs.StringVar(&cfg.out, "out", "", "directory for the runs (default: a temporary directory removed at exit)")
	fs.BoolVar(&cfg.keep, "keep", false, "keep the temporary run directory")
	if err := fs.Parse(args); err != nil {
		return driverConfig{}, err
	}
	if fs.NArg() != 0 {
		return driverConfig{}, fmt.Errorf("unexpected arguments %q", fs.Args())
	}
	switch cfg.backend {
	case backendWGPU:
	case backendMetal:
		if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
			return driverConfig{}, errors.New("-backend metal requires darwin/arm64")
		}
	default:
		return driverConfig{}, fmt.Errorf("unknown backend %q (expected wgpu or metal)", cfg.backend)
	}
	if cfg.rounds < 1 || cfg.frames < 1 || cfg.timeout <= 0 {
		return driverConfig{}, errors.New("-rounds, -frames and -timeout must be positive")
	}
	for c := range strings.SplitSeq(*conditions, ",") {
		if _, ok := conditionEnv[c]; !ok {
			return driverConfig{}, fmt.Errorf("unknown condition %q", c)
		}
		cfg.conditions = append(cfg.conditions, c)
	}
	return cfg, nil
}

func workloadBuildArgs(backend, app string) []string {
	tags := "ambi_metrics"
	if backend == backendMetal {
		tags = "ambi_metrics,ambi_metal_native"
	}
	return []string{"go", "build", "-tags", tags, "-o", app, "./internal/cmd/present-diag"}
}

// schedule returns the conditions of each round in a seeded random order.
func (cfg driverConfig) schedule() [][]string {
	rng := rand.New(rand.NewPCG(cfg.seed, 0))
	rounds := make([][]string, cfg.rounds)
	for r := range rounds {
		order := make([]string, len(cfg.conditions))
		for i, j := range rng.Perm(len(cfg.conditions)) {
			order[i] = cfg.conditions[j]
		}
		rounds[r] = order
	}
	return rounds
}

type runResult struct {
	round     int
	condition string
	status    string
	missing   string
	agreement string
}

// runDriver builds the workload and profile-summary, runs the schedule and
// prints each run's summary, then a table of the runs. It returns 1 when a
// step fails or times out, presentation samples are missing, the probe
// disagrees with the feedback, missing feedback exceeds its threshold,
// wgpu-native is loaded in metal mode, or the window could not be pinned, 2 for
// bad flags, and 130 or 143 after SIGINT or SIGTERM, which also kill the
// running step's process group.
func runDriver(args []string) int {
	cfg, err := parseDriverFlags(args, os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(os.Stderr, "present-diag run:", err)
		return 2
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	go func() {
		select {
		case sig := <-sigs:
			cancel(interrupted{sig})
		case <-ctx.Done():
		}
	}()

	out := cfg.out
	if out == "" {
		if out, err = os.MkdirTemp("", "ambi-present-diag-"); err != nil {
			fmt.Fprintln(os.Stderr, "present-diag run:", err)
			return 1
		}
		if !cfg.keep {
			defer os.RemoveAll(out)
		}
	} else if err := os.MkdirAll(out, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "present-diag run:", err)
		return 1
	}
	app := filepath.Join(out, "present-diag-app")
	summary := filepath.Join(out, "profile-summary")
	for _, b := range [][]string{
		workloadBuildArgs(cfg.backend, app),
		{"go", "build", "-o", summary, "./internal/cmd/profile-summary"},
	} {
		if err := runStep(ctx, cfg.timeout, os.Stdout, nil, b...); err != nil {
			fmt.Fprintf(os.Stderr, "present-diag run: %s: %v\n", strings.Join(b, " "), err)
			return exitCode(ctx)
		}
	}

	fmt.Printf("==> present-diag: backend=%s, %d rounds x %v, %d frames each, seed %d, screen %q, runs in %s\n",
		cfg.backend, cfg.rounds, cfg.conditions, cfg.frames, cfg.seed, cfg.screen, out)
	var results []runResult
	failed := false
	for r, order := range cfg.schedule() {
		for _, cond := range order {
			res := runOne(ctx, cfg, app, summary, out, r+1, cond)
			results = append(results, res)
			failed = failed || res.status != "PASS"
			if ctx.Err() != nil {
				printResults(results)
				return exitCode(ctx)
			}
		}
	}
	printResults(results)
	if failed {
		return 1
	}
	return 0
}

func runOne(ctx context.Context, cfg driverConfig, app, summary, out string, round int, cond string) runResult {
	res := runResult{round: round, condition: cond, status: "PASS"}
	dir := filepath.Join(out, fmt.Sprintf("r%d-%s", round, cond))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		res.status = "FAIL: " + err.Error()
		return res
	}
	probe := filepath.Join(dir, "present-probe.csv")
	env := []string{"AMBI_PROFILE=" + dir, conditionEnv[cond], "AMBI_PRESENT_PROBE=" + probe}
	if cfg.screen != "" {
		env = append(env, "AMBI_PRESENT_SCREEN="+cfg.screen)
	}
	appArgs := []string{app, "-frames", strconv.Itoa(cfg.frames), "-duration", cfg.timeout.String()}
	imagesPath := ""
	if cfg.backend == backendMetal {
		imagesPath = filepath.Join(dir, "loaded-images.txt")
		appArgs = append(appArgs, "-images-out", imagesPath)
	}
	fmt.Printf("\n==> round %d, %s (%s)\n", round, cond, cfg.backend)
	// -duration lets a workload orphaned by a killed driver still quit.
	if err := runStep(ctx, cfg.timeout, os.Stdout, env, appArgs...); err != nil {
		res.status = "FAIL: workload: " + err.Error()
		return res
	}
	if imagesPath != "" {
		if err := checkNoWGPUImage(imagesPath); err != nil {
			res.status = "FAIL: images: " + err.Error()
			return res
		}
	}
	runs, _ := filepath.Glob(filepath.Join(dir, "*", "frames.csv"))
	if len(runs) != 1 {
		res.status = fmt.Sprintf("FAIL: %d profile runs in %s", len(runs), dir)
		return res
	}
	if err := checkFrames(runs[0], cfg.frames); err != nil {
		res.status = "FAIL: frames.csv: " + err.Error()
	}
	args := []string{summary}
	// The macOS workload always enables the probe, even with -screen="".
	_, probeErr := os.Stat(probe)
	requireProbe := runtime.GOOS == "darwin" || cfg.screen != ""
	if probeErr == nil {
		args = append(args, "-probe", probe)
	} else if res.status == "PASS" && (requireProbe || !os.IsNotExist(probeErr)) {
		res.status = "FAIL: probe: " + probeErr.Error()
	}
	var buf bytes.Buffer
	err := runStep(ctx, cfg.timeout, io.MultiWriter(os.Stdout, &buf), nil, append(args, filepath.Dir(runs[0]))...)
	for line := range strings.Lines(buf.String()) {
		if strings.HasPrefix(line, "Probe agreement:") {
			res.agreement = strings.TrimSpace(strings.TrimPrefix(line, "Probe agreement:"))
		}
	}
	if err != nil && res.status == "PASS" {
		res.status = "FAIL: profile-summary: " + err.Error()
	}
	if probeErr == nil {
		stats, chkErr := checkProbe(probe, cfg.screen, res.agreement)
		res.missing = stats.missingSummary()
		if chkErr != nil && res.status == "PASS" {
			res.status = "FAIL: probe: " + chkErr.Error()
		}
	}
	return res
}

func checkNoWGPUImage(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var count int
	var sawMetal bool
	for line := range strings.Lines(string(data)) {
		img := strings.TrimSpace(line)
		if img == "" {
			continue
		}
		count++
		base := filepath.Base(strings.ToLower(img))
		if strings.Contains(base, "wgpu_native") || strings.Contains(base, "libwgpu") {
			return fmt.Errorf("unexpected wgpu image loaded: %s", img)
		}
		if strings.Contains(img, "/Metal.framework/") {
			sawMetal = true
		}
	}
	if count == 0 {
		return errors.New("loaded image list is empty")
	}
	if !sawMetal {
		return errors.New("expected Metal.framework in loaded image list")
	}
	return nil
}

// A profile can reach the frame count without ever timing a presentation.
// Surfaces without screen feedback still report latency_ms at Present.
func checkFrames(path string, want int) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return err
	}
	if len(rows) <= want {
		return fmt.Errorf("fewer than %d frames", want)
	}
	flush := slices.Index(rows[0], "discrete_flush")
	for i, column := range rows[0] {
		if column != "latency_ms" && column != "glass_ms" && column != "queue_ms" {
			continue
		}
		for _, row := range rows[1:] {
			if flush >= 0 && row[flush] == "1" {
				continue
			}
			if v, err := strconv.ParseFloat(row[i], 64); err == nil && v >= 0 && !math.IsInf(v, 0) {
				return nil
			}
		}
	}
	return errors.New("no valid presentation timing samples")
}

func parseProbeAgreement(agreement string) (probeAgreementStats, error) {
	m := probeAgreementRe.FindStringSubmatch(strings.TrimSpace(agreement))
	if m == nil {
		return probeAgreementStats{}, errors.New("no valid probe agreement samples")
	}
	shown, err1 := strconv.Atoi(m[1])
	checked, err2 := strconv.Atoi(m[2])
	mismatch, err3 := strconv.Atoi(m[3])
	missing, err4 := strconv.Atoi(m[4])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return probeAgreementStats{}, errors.New("invalid probe agreement counts")
	}
	return probeAgreementStats{
		shown:           shown,
		checked:         checked,
		discardMismatch: mismatch,
		missingFeedback: missing,
	}, nil
}

func checkProbe(path, screen, agreement string) (probeAgreementStats, error) {
	info, err := os.ReadFile(strings.TrimSuffix(path, ".csv") + ".txt")
	if err != nil {
		return probeAgreementStats{}, err
	}
	fields := readKeyValues(bytes.NewReader(info))
	if fields["present_hooked"] != "1" {
		return probeAgreementStats{}, errors.New("present call was not hooked")
	}
	if actual := fields["screen"]; screen != "" && (actual == "" || strings.HasPrefix(actual, "unpinned")) {
		return probeAgreementStats{}, fmt.Errorf("window not on screen %s", screen)
	}
	stats, err := parseProbeAgreement(agreement)
	if err != nil || stats.checked <= 0 || stats.checked > stats.shown {
		return stats, errors.New("no valid probe agreement samples")
	}
	if stats.discardMismatch > 0 {
		return stats, fmt.Errorf("probe disagrees with feedback on discard for %d frames", stats.discardMismatch)
	}
	totalShown := stats.shown + stats.missingFeedback
	if totalShown <= 0 {
		return stats, errors.New("no shown frames in probe agreement")
	}
	if stats.missingFeedback*100 > totalShown*maxMissingFeedbackPercent {
		return stats, fmt.Errorf("missing feedback %s exceeds %d%% limit (not counted as discarded)",
			stats.missingSummary(), maxMissingFeedbackPercent)
	}
	return stats, nil
}

func printResults(results []runResult) {
	fmt.Println("\n==> present-diag results")
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "round\tcondition\tstatus\tmissing feedback\tprobe agreement")
	for _, r := range results {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", r.round, r.condition, r.status, r.missing, r.agreement)
	}
	tw.Flush()
}

// interrupted is the cancellation cause when the driver receives a signal.
type interrupted struct{ sig os.Signal }

func (i interrupted) Error() string { return "interrupted by " + i.sig.String() }

// exitCode is 128 plus the signal number after a signal, as a shell reports
// a command a signal ended, and 1 otherwise.
func exitCode(ctx context.Context) int {
	var i interrupted
	if errors.As(context.Cause(ctx), &i) {
		if n, ok := i.sig.(syscall.Signal); ok {
			return 128 + int(n)
		}
		return 130
	}
	return 1
}

// runStep runs argv in its own process group with the environment extended
// by env. When timeout passes or ctx ends, the whole group is killed;
// WaitDelay bounds the wait for output pipes a stray descendant still holds.
func runStep(ctx context.Context, timeout time.Duration, stdout io.Writer, env []string, argv ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = stdout
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 2 * time.Second
	ownProcessGroup(cmd)
	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s", timeout)
	}
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("interrupted: %w", err)
	}
	return err
}

// readKeyValues parses key=value lines.
func readKeyValues(r io.Reader) map[string]string {
	kv := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			kv[k] = v
		}
	}
	return kv
}
