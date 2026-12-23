// Command profile-summary summarizes an AMBI_PROFILE run directory as
// Markdown: frame time percentiles and allocations by frame kind, phase
// times, slow frames, input latency by class, the views and components that
// ran most and why, process memory and GC figures, and the allocation and
// in-use heap hot spots (go tool pprof). See docs/adr/草案-性能测量与剖析.md.
//
//	go run ./internal/cmd/profile-summary [-from 5s] [-to 35s] [-window w1] [-budget 8.3ms] <run-dir>
//
// -from and -to select a time interval for frames and samples. -window
// selects a window for frames and views. The pprof profiles always cover
// the whole run.
//
//	go run ./internal/cmd/profile-summary -matrix <load-out-dir>
//
// -matrix judges the <load>-<n> run directories the e2e load tests wrote
// into AMBI_LOAD_OUT against the performance goals of
// docs/ARCHITECTURE.md (D1484) by the rules of D1171: every target is
// met (达标), exceeded (超出) or not measured (未测, with the reason). The
// matrix is a report; exceeded targets do not change the exit status.
package main

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type options struct {
	from, to time.Duration
	window   string
	budget   time.Duration
	top      int
	probe    string // present-probe.csv of the same run (ADR-080 section 10)
}

func (o options) inRange(seconds float64) bool {
	return seconds >= o.from.Seconds() && (o.to == 0 || seconds < o.to.Seconds())
}

func (o options) hasWindow(id string) bool {
	return o.window == "" || o.window == id
}

func main() {
	var opts options
	matrixMode := flag.Bool("matrix", false, "judge the load runs in <load-out-dir> against the performance goals (D1171)")
	flag.DurationVar(&opts.from, "from", 0, "include frames and samples at or after this time into the run")
	flag.DurationVar(&opts.to, "to", 0, "exclude frames and samples at or after this time into the run")
	flag.StringVar(&opts.window, "window", "", "include frames and views for this window ID")
	flag.DurationVar(&opts.budget, "budget", 8300*time.Microsecond, "frame budget for counting slow frames and slow continuous input")
	flag.IntVar(&opts.top, "top", 20, "pprof entries per table")
	flag.StringVar(&opts.probe, "probe", "", "present-probe.csv to compare with the presentation feedback (macOS, ADR-080 stage 1 exit condition)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: profile-summary [flags] <run-dir>\n       profile-summary -matrix <load-out-dir>")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || opts.from < 0 || opts.to < 0 || opts.to != 0 && opts.to <= opts.from {
		flag.Usage()
		os.Exit(2)
	}
	if *matrixMode {
		if err := matrix(os.Stdout, flag.Arg(0)); err != nil {
			fmt.Fprintln(os.Stderr, "profile-summary:", err)
			os.Exit(1)
		}
		return
	}
	if err := summarize(os.Stdout, flag.Arg(0), opts); err != nil {
		fmt.Fprintln(os.Stderr, "profile-summary:", err)
		os.Exit(1)
	}
}

func summarize(w io.Writer, dir string, opts options) error {
	info, keys, err := readRunInfo(filepath.Join(dir, "run.txt"))
	if err != nil {
		return err
	}
	frames, err := readTable(filepath.Join(dir, "frames.csv"))
	if err != nil {
		return err
	}
	samples, err := readTable(filepath.Join(dir, "metrics.csv"))
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "# %s\n\n", filepath.Base(dir))
	fmt.Fprintln(w, "| run | |\n| --- | --- |")
	for _, k := range keys {
		fmt.Fprintf(w, "| %s | %s |\n", k, info[k])
	}
	if info["frame_scope"] == "handoff" {
		fmt.Fprintln(w, "\nFrame time covers UI work through logical commit. Acquire and render are reported separately.")
	}
	if opts.to > 0 {
		fmt.Fprintf(w, "\nFrames and samples from %s through %s into the run; the pprof profiles cover the whole run.\n", opts.from, opts.to)
	} else if opts.from > 0 {
		fmt.Fprintf(w, "\nFrames and samples from %s into the run; the pprof profiles cover the whole run.\n", opts.from)
	}
	if opts.window != "" {
		fmt.Fprintf(w, "\nFrames and views for window %s; process metrics include all windows.\n", opts.window)
	}
	summarizeStartup(w, info)
	summarizeFrames(w, frames, opts)
	summarizeInput(w, frames, opts, info["os"])
	if views, err := readTable(filepath.Join(dir, "views.csv")); err == nil {
		summarizeViews(w, views, info["wasted"] == "1", opts)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	summarizeSamples(w, samples, opts)
	for _, p := range []struct{ title, file, index string }{
		{"Allocated bytes", "allocs.pprof", "alloc_space"},
		{"Allocated objects", "allocs.pprof", "alloc_objects"},
		{"In-use heap at the last GC", "heap.pprof", "inuse_space"},
	} {
		fmt.Fprintf(w, "\n## %s (%s, %s)\n\n", p.title, p.file, p.index)
		fmt.Fprintln(w, "```text")
		fmt.Fprint(w, pprofTop(filepath.Join(dir, p.file), p.index, opts.top))
		fmt.Fprintln(w, "```")
	}
	traces, _ := filepath.Glob(filepath.Join(dir, "slow-*.trace"))
	if len(traces) > 0 {
		fmt.Fprintf(w, "\n## Slow-frame traces\n\nOpen with `go tool trace <file>`; each frame is a region named ambi.frame.\n\n")
		for _, t := range traces {
			fmt.Fprintf(w, "- %s\n", filepath.Base(t))
		}
	}
	if opts.probe != "" {
		return summarizeProbe(w, opts.probe)
	}
	return nil
}

// The ADR-080 stage 1 exit condition: the presentation feedback and the
// diagnostic probe agree within probeAgreement on every frame both show
// whose probe clock reads were at most probeMaxReadGap apart. A wider gap
// means the probe's thread was preempted between its reads, which skews the
// probe by up to half the gap. Those frames, and frames where either side
// has no time (unknown), are excluded from the check; together they may be
// at most probeMaxExcludedPercent of the frames both sides show. Frames shown
// without presentation feedback may exceed probeMaxMissingTailFrames only if
// they stay within probeMaxMissingFeedbackPercent of all shown frames.
const (
	probeAgreement                 = time.Microsecond
	probeMaxReadGap                = 500 * time.Nanosecond
	probeMaxExcludedPercent        = 1
	probeMaxMissingFeedbackPercent = 1
	probeMaxMissingTailFrames      = 1
)

// summarizeProbe reports the macOS presentation probe (ADR-080 section 10):
// acquire wait and acquire start to screen from the probe's own observations,
// and how the presentation feedback compares with it frame by frame. It
// returns an error when a checked frame disagrees by more than
// probeAgreement, when one side reports the frame discarded and the other
// shown, when too many frames are excluded, when too many shown frames lack
// presentation feedback, or when no frame could be checked.
func summarizeProbe(w io.Writer, path string) error {
	t, err := readTable(path)
	if err != nil {
		return err
	}
	us := func(row []string, name string) (float64, bool) {
		return parseNonNegative(t.str(row, name))
	}
	var acquire, glass []float64
	var drawables, noPresent, undisplayed, inFlight, bothShown, checked, wideGap, unknown, over, discardMismatch, missingFeedback int
	var maxSkew float64
	for _, row := range t.rows {
		drawables++
		start, okStart := us(row, "acquire_start_us")
		if end, ok := us(row, "acquire_end_us"); ok && okStart {
			acquire = append(acquire, (end-start)/1000)
		}
		if _, ok := us(row, "present_us"); !ok {
			noPresent++
			continue
		}
		raw := t.str(row, "presented_raw_s")
		if raw == "" {
			inFlight++
			continue
		}
		shown := t.num(row, "presented_raw_s") != 0
		if !shown {
			undisplayed++
		}
		probeAt, probeOK := us(row, "probe_presented_us")
		if shown && probeOK && okStart {
			glass = append(glass, (probeAt-start)/1000)
		}
		if t.str(row, "frame_id") == "0" {
			continue
		}
		switch discarded := t.str(row, "feedback_discarded"); {
		case discarded == "":
			if shown {
				missingFeedback++
			}
		case (discarded == "1") == shown:
			discardMismatch++
		case shown:
			bothShown++
			fbAt, fbOK := us(row, "feedback_presented_us")
			gap, gapOK := parseNonNegative(t.str(row, "probe_read_gap_ns"))
			switch {
			case !probeOK || !fbOK:
				unknown++
			case !gapOK || gap > float64(probeMaxReadGap):
				wideGap++
			default:
				checked++
				skew := math.Abs(fbAt - probeAt)
				maxSkew = max(maxSkew, skew)
				if skew > float64(probeAgreement)/float64(time.Microsecond) {
					over++
				}
			}
		}
	}
	fmt.Fprintf(w, "\n## Presentation probe (%s)\n\n", filepath.Base(path))
	if info, err := os.ReadFile(strings.TrimSuffix(path, ".csv") + ".txt"); err == nil {
		for line := range strings.Lines(string(info)) {
			fmt.Fprintf(w, "- %s", line)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, "| drawables | presented | not shown | no present call | in flight at exit |\n| ---: | ---: | ---: | ---: | ---: |")
	fmt.Fprintf(w, "| %d | %d | %d | %d | %d |\n", drawables, drawables-noPresent-inFlight-undisplayed, undisplayed, noPresent, inFlight)
	for _, c := range []struct {
		title  string
		values []float64
	}{
		{"Acquire wait (probe)", acquire},
		{"Acquire start to Screen (probe)", glass},
	} {
		if len(c.values) == 0 {
			continue
		}
		slices.Sort(c.values)
		fmt.Fprintf(w, "\n### %s\n\n| frames | P50 ms | P95 ms | P99 ms | max ms |\n| ---: | ---: | ---: | ---: | ---: |\n", c.title)
		fmt.Fprintf(w, "| %d | %.3f | %.3f | %.3f | %.3f |\n", len(c.values),
			percentile(c.values, 50), percentile(c.values, 95), percentile(c.values, 99), c.values[len(c.values)-1])
	}
	excluded := wideGap + unknown
	fmt.Fprintf(w, "\nProbe agreement: %d frames shown on both sides; %d checked (probe read gap at most %s): max |feedback - probe| %.3f µs, %d over %s; %d excluded (%d wide read gap, %d unknown time; %.2f%%, limit %d%%); %d disagree on discard, %d shown without feedback.\n",
		bothShown, checked, probeMaxReadGap, maxSkew, over, probeAgreement, excluded, wideGap, unknown,
		100*float64(excluded)/math.Max(1, float64(bothShown)), probeMaxExcludedPercent, discardMismatch, missingFeedback)
	totalShown := bothShown + missingFeedback
	switch {
	case checked == 0:
		return fmt.Errorf("%s: no frame has both probe and feedback presentation times with a tight probe read", path)
	case over > 0 || discardMismatch > 0:
		return fmt.Errorf("%s: presentation feedback disagrees with the probe on %d frames", path, over+discardMismatch)
	case excluded*100 > bothShown*probeMaxExcludedPercent:
		return fmt.Errorf("%s: %d of %d frames shown on both sides are excluded (%d wide probe read gap, %d unknown time)", path, excluded, bothShown, wideGap, unknown)
	case missingFeedback > probeMaxMissingTailFrames && missingFeedback*100 > totalShown*probeMaxMissingFeedbackPercent:
		return fmt.Errorf("%s: %d of %d shown frames are missing presentation feedback (limit %d%% after %d tail frame)", path, missingFeedback, totalShown, probeMaxMissingFeedbackPercent, probeMaxMissingTailFrames)
	}
	return nil
}

// readRunInfo reads run.txt's key=value lines, keeping their order.
func readRunInfo(path string) (map[string]string, []string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	info := map[string]string{}
	var keys []string
	for line := range strings.Lines(string(data)) {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r\n"), "=")
		if !ok {
			continue
		}
		if _, seen := info[k]; !seen {
			keys = append(keys, k)
		}
		info[k] = v
	}
	return info, keys, nil
}

// table is a CSV file with named columns. A missing column reads as 0, so
// older runs still summarize.
type table struct {
	columns map[string]int
	rows    [][]string
}

func readTable(path string) (*table, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1 // a killed run can end with a partial row
	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("%s: empty", path)
	}
	t := &table{columns: map[string]int{}}
	for i, name := range records[0] {
		t.columns[name] = i
	}
	for _, row := range records[1:] {
		if len(row) == len(records[0]) {
			t.rows = append(t.rows, row)
		}
	}
	return t, nil
}

func (t *table) str(row []string, name string) string {
	if i, ok := t.columns[name]; ok {
		return row[i]
	}
	return ""
}

func (t *table) num(row []string, name string) float64 {
	v, _ := strconv.ParseFloat(t.str(row, name), 64)
	return v
}

var phases = []string{"build", "layout", "summarize", "paint", "semantics", "acquire", "render", "commit", "other"}

var kinds = []string{"build", "repaint", "color", "none"}

type startupStep struct {
	key, label string
}

var startupTimelineSteps = []startupStep{
	{"startup_pre_ui_init_ms", "Pre-Go: OS start -> ui init"},
	{"startup_ui_init_to_run_ms", "Pre-Go: ui init -> ui.Run"},
	{"startup_single_instance_ms", "Single instance"},
	{"startup_platform_ms", "Platform init (newPlatform)"},
	{"startup_fonts_ms", "Font init (NewFontSystem)"},
	{"startup_app_ms", "App, GPU & profile setup"},
	{"startup_platform_run_ms", "Platform run -> ready"},
	{"startup_setup_ms", "Setup before first window"},
	{"startup_window_ms", "First window & surface"},
	{"startup_first_frame_wait_ms", "Wait for first frame"},
	{"startup_first_frame_ms", "First frame -> submit"},
}

func parseStartupMS(info map[string]string, key string) (float64, bool) {
	raw, ok := info[key]
	if !ok || raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

var startupSummaryKeys = []string{
	"startup_ms",
	"startup_before_profile_ms",
	"startup_after_profile_ms",
	"startup_pre_go_ms",
}

var startupFirstFrameKeys = []struct{ key, name string }{
	{"startup_first_frame_ui_ms", "ui"},
	{"startup_first_frame_build_ms", "build"},
	{"startup_first_frame_layout_ms", "layout"},
	{"startup_first_frame_paint_ms", "paint"},
	{"startup_first_frame_acquire_ms", "acquire"},
	{"startup_first_frame_render_ms", "render"},
}

func hasKnownStartupMetric(info map[string]string) bool {
	for _, k := range startupSummaryKeys {
		if _, ok := parseStartupMS(info, k); ok {
			return true
		}
	}
	for _, step := range startupTimelineSteps {
		if _, ok := parseStartupMS(info, step.key); ok {
			return true
		}
	}
	for _, item := range startupFirstFrameKeys {
		if _, ok := parseStartupMS(info, item.key); ok {
			return true
		}
	}
	return false
}

func summarizeStartup(w io.Writer, info map[string]string) {
	if !hasKnownStartupMetric(info) {
		return
	}

	total, hasTotal := parseStartupMS(info, "startup_ms")
	beforeProf, hasBeforeProf := parseStartupMS(info, "startup_before_profile_ms")
	afterProf, hasAfterProf := parseStartupMS(info, "startup_after_profile_ms")

	fmt.Fprintln(w, "\n## Startup")

	fmtShare := func(ms float64, ok bool) string {
		if !ok || !hasTotal || total <= 0 {
			return "–"
		}
		return fmt.Sprintf("%.1f%%", 100*ms/total)
	}
	fmtMS := func(ms float64, ok bool) string {
		if !ok {
			return "–"
		}
		return fmt.Sprintf("%.3f", ms)
	}
	sumKeys := func(keys ...string) (sum float64, count int, present []string) {
		for _, k := range keys {
			if v, ok := parseStartupMS(info, k); ok {
				sum += v
				count++
				present = append(present, strings.TrimSuffix(strings.TrimPrefix(k, "startup_"), "_ms"))
			}
		}
		return sum, count, present
	}

	// Four-bucket attribution when any detailed breakdown key is available.
	var preGoMS float64
	var hasPreGo bool
	preGoScope := "OS start -> ui.Run"
	if v, ok := parseStartupMS(info, "startup_pre_go_ms"); ok {
		preGoMS, hasPreGo = v, true
	} else if s, cnt, parts := sumKeys("startup_pre_ui_init_ms", "startup_ui_init_to_run_ms"); cnt > 0 {
		preGoMS, hasPreGo = s, true
		if cnt < 2 {
			preGoScope = "partial: " + strings.Join(parts, " + ")
		}
	}
	platMS, platCnt, platParts := sumKeys("startup_platform_ms", "startup_platform_run_ms", "startup_window_ms")
	fontMS, fontCnt, _ := sumKeys("startup_fonts_ms")
	appFFMS, appFFCnt, appFFParts := sumKeys(
		"startup_single_instance_ms", "startup_app_ms", "startup_setup_ms",
		"startup_first_frame_wait_ms", "startup_first_frame_ms",
	)

	hasBreakdown := hasPreGo || platCnt > 0 || fontCnt > 0 || appFFCnt > 0
	if hasBreakdown {
		platScope := "newPlatform + plat.Run->ready + NewWindow/surface"
		if platCnt > 0 && platCnt < 3 {
			platScope = "partial: " + strings.Join(platParts, " + ")
		}
		appFFScope := "single instance, app/setup, frame wait & submit"
		if appFFCnt > 0 && appFFCnt < 5 {
			appFFScope = "partial: " + strings.Join(appFFParts, " + ")
		}
		fmt.Fprintln(w, "\n| attribution | ms | share | scope |")
		fmt.Fprintln(w, "| --- | ---: | ---: | --- |")
		fmt.Fprintf(w, "| 1. Pre-Go / before ui.Run | %s | %s | %s |\n", fmtMS(preGoMS, hasPreGo), fmtShare(preGoMS, hasPreGo), preGoScope)
		fmt.Fprintf(w, "| 2. Platform & window init | %s | %s | %s |\n", fmtMS(platMS, platCnt > 0), fmtShare(platMS, platCnt > 0), platScope)
		fmt.Fprintf(w, "| 3. Font init | %s | %s | NewFontSystem |\n", fmtMS(fontMS, fontCnt > 0), fmtShare(fontMS, fontCnt > 0))
		fmt.Fprintf(w, "| 4. App & first frame | %s | %s | %s |\n", fmtMS(appFFMS, appFFCnt > 0), fmtShare(appFFMS, appFFCnt > 0), appFFScope)
		if hasTotal {
			fmt.Fprintf(w, "| Total (startup_ms) | %.3f | 100.0%% | OS process start -> first submit |\n", total)
		}
	} else if hasTotal || hasBeforeProf || hasAfterProf {
		fmt.Fprintln(w, "\n| summary | ms | share |")
		fmt.Fprintln(w, "| --- | ---: | ---: |")
		if hasBeforeProf {
			fmt.Fprintf(w, "| Before profile (startup_before_profile_ms) | %.3f | %s |\n", beforeProf, fmtShare(beforeProf, true))
		}
		if hasAfterProf {
			fmt.Fprintf(w, "| After profile (startup_after_profile_ms) | %.3f | %s |\n", afterProf, fmtShare(afterProf, true))
		}
		if hasTotal {
			fmt.Fprintf(w, "| Total (startup_ms) | %.3f | 100.0%% |\n", total)
		}
	}

	var timelineCount int
	var timelineSum float64
	for _, step := range startupTimelineSteps {
		if _, ok := parseStartupMS(info, step.key); ok {
			timelineCount++
		}
	}
	if timelineCount > 0 {
		fmt.Fprintln(w, "\n### Startup timeline\n\n| step | ms | share |\n| --- | ---: | ---: |")
		for _, step := range startupTimelineSteps {
			if v, ok := parseStartupMS(info, step.key); ok {
				fmt.Fprintf(w, "| %s | %.3f | %s |\n", step.label, v, fmtShare(v, true))
				timelineSum += v
			}
			if step.key == "startup_app_ms" && hasBeforeProf {
				fmt.Fprintf(w, "| **Before profile subtotal** | **%.3f** | **%s** |\n", beforeProf, fmtShare(beforeProf, true))
			}
			if step.key == "startup_first_frame_ms" && hasAfterProf {
				fmt.Fprintf(w, "| **After profile subtotal** | **%.3f** | **%s** |\n", afterProf, fmtShare(afterProf, true))
			}
		}
		if hasTotal {
			fmt.Fprintf(w, "| **Total (startup_ms)** | **%.3f** | **100.0%%** |\n", total)
		}
		if timelineCount == len(startupTimelineSteps) && hasTotal {
			delta := timelineSum - total
			status := "ok"
			if math.Abs(delta) > 0.02 {
				status = "mismatch"
			}
			fmt.Fprintf(w, "\nTimeline sum check: %.3f ms vs startup_ms %.3f ms (delta %+.3f ms, %s).\n", timelineSum, total, delta, status)
		} else {
			fmt.Fprintf(w, "\nPartial startup breakdown: %d/%d timeline steps recorded (recorded sum %.3f ms).\n",
				timelineCount, len(startupTimelineSteps), timelineSum)
		}
	}

	var ffParts []string
	for _, item := range startupFirstFrameKeys {
		if v, ok := parseStartupMS(info, item.key); ok {
			ffParts = append(ffParts, fmt.Sprintf("%s=%.3f ms", item.name, v))
		}
	}
	if len(ffParts) > 0 {
		fmt.Fprintf(w, "\nFirst frame detail (ADR-040): %s.\n", strings.Join(ffParts, ", "))
	}
}

func summarizeFrames(w io.Writer, t *table, opts options) {
	var rows [][]string
	for _, row := range t.rows {
		if opts.inRange(t.num(row, "t_ms")/1000) && opts.hasWindow(t.str(row, "window")) {
			rows = append(rows, row)
		}
	}
	fmt.Fprintf(w, "\n## Frames\n\n")
	if len(rows) == 0 {
		fmt.Fprintln(w, "No frames.")
		return
	}
	fmt.Fprintln(w, "`none` attempts produced no frame. Per-frame allocations are approximate (runtime/metrics); means over many frames are reliable.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| kind | frames | P50 ms | P95 ms | P99 ms | max ms | mean alloc | mean objects | with GC pause |")
	fmt.Fprintln(w, "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
	byKind := map[string][][]string{}
	var produced, presented, discreteFlushes [][]string
	for _, row := range rows {
		if t.str(row, "discrete_flush") == "1" {
			discreteFlushes = append(discreteFlushes, row)
			continue
		}
		k := t.str(row, "kind")
		byKind[k] = append(byKind[k], row)
		if k != "none" {
			produced = append(produced, row)
			presented = append(presented, row)
			continue
		}
		if hasPresentationTiming(t, row) {
			presented = append(presented, row)
		}
	}
	line := func(name string, rows [][]string) {
		if len(rows) == 0 {
			return
		}
		times := make([]float64, len(rows))
		var alloc, objects float64
		var paused int
		for i, row := range rows {
			times[i] = t.num(row, "frame_ms")
			alloc += t.num(row, "alloc_bytes")
			objects += t.num(row, "alloc_objects")
			if t.num(row, "gc_pauses") > 0 {
				paused++
			}
		}
		slices.Sort(times)
		n := float64(len(rows))
		fmt.Fprintf(w, "| %s | %d | %.3f | %.3f | %.3f | %.3f | %s | %.0f | %d |\n", name, len(rows),
			percentile(times, 50), percentile(times, 95), percentile(times, 99), times[len(times)-1],
			formatBytes(alloc/n), objects/n, paused)
	}
	for _, k := range kinds {
		line(k, byKind[k])
	}
	line("produced", produced)
	if len(discreteFlushes) > 0 {
		line("discrete_flush", discreteFlushes)
		fmt.Fprintln(w, "\n`discrete_flush` builds ran between same-frame discrete inputs and are excluded from `produced`, `Slow frames`, and steady-state statistics.")
	}

	var latency []float64
	for _, row := range presented {
		if v, ok := parseNonNegative(t.str(row, "latency_ms")); ok {
			latency = append(latency, v)
		}
	}
	if len(latency) != 0 {
		slices.Sort(latency)
		fmt.Fprintln(w, "\n### Refresh signal to Present (latency_ms)\n\n| frames | P50 ms | P95 ms | P99 ms |")
		fmt.Fprintln(w, "| ---: | ---: | ---: | ---: |")
		fmt.Fprintf(w, "| %d | %.3f | %.3f | %.3f |\n", len(latency),
			percentile(latency, 50), percentile(latency, 95), percentile(latency, 99))
	}
	summarizeFeedback(w, t, presented)

	fmt.Fprintf(w, "\n### Phases (mean ms)\n\n| kind | %s |\n| ---%s |\n", strings.Join(phases, " | "), strings.Repeat(" | ---:", len(phases)))
	writePhaseRow := func(label string, phaseRows [][]string) {
		if len(phaseRows) == 0 {
			return
		}
		fmt.Fprintf(w, "| %s |", label)
		for _, p := range phases {
			var sum float64
			for _, row := range phaseRows {
				sum += t.num(row, p+"_ms")
			}
			fmt.Fprintf(w, " %.3f |", sum/float64(len(phaseRows)))
		}
		fmt.Fprintln(w)
	}
	for _, k := range kinds {
		writePhaseRow(k, byKind[k])
	}
	writePhaseRow("discrete_flush", discreteFlushes)

	if _, ok := t.columns["gpu_image_uploads"]; ok {
		var computes, uploads, bytes, cacheBytes float64
		for _, row := range rows {
			computes += t.num(row, "layout_computes")
			uploads += t.num(row, "gpu_image_uploads")
			bytes += t.num(row, "gpu_image_bytes")
			cacheBytes = max(cacheBytes, t.num(row, "gpu_image_cache_bytes"))
		}
		fmt.Fprintf(w, "\nLayout computations: %.0f. GPU image uploads: %.0f (%s), peak context image cache: %s.\n",
			computes, uploads, formatBytes(bytes), formatBytes(cacheBytes))
	}

	budget := float64(opts.budget) / 1e6
	var slow [][]string
	var slowPaused int
	for _, row := range produced {
		if t.num(row, "frame_ms") > budget {
			slow = append(slow, row)
			if t.num(row, "gc_pauses") > 0 {
				slowPaused++
			}
		}
	}
	fmt.Fprintf(w, "\n### Slow frames\n\n%d of %d produced frames (%.2f%%) took more than %s; %d of them include a GC stop-the-world pause.\n",
		len(slow), len(produced), 100*float64(len(slow))/math.Max(1, float64(len(produced))), opts.budget, slowPaused)
	if len(slow) == 0 {
		return
	}
	slices.SortStableFunc(slow, func(a, b []string) int { return cmp.Compare(t.num(b, "frame_ms"), t.num(a, "frame_ms")) })
	fmt.Fprintln(w, "\n| t s | window | gen | kind | ms | slowest phase | alloc | GC pauses |\n| ---: | --- | ---: | --- | ---: | --- | ---: | ---: |")
	for _, row := range slow[:min(len(slow), 10)] {
		top, topMS := "", -1.0
		for _, p := range phases {
			if d := t.num(row, p+"_ms"); d > topMS {
				top, topMS = p, d
			}
		}
		fmt.Fprintf(w, "| %.3f | %s | %s | %s | %.3f | %s %.3f | %s | %s |\n", t.num(row, "t_ms")/1000,
			t.str(row, "window"), t.str(row, "gen"), t.str(row, "kind"), t.num(row, "frame_ms"),
			top, topMS, formatBytes(t.num(row, "alloc_bytes")), t.str(row, "gc_pauses"))
	}
}

func parseNonNegative(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

func hasPresentationTiming(t *table, row []string) bool {
	for _, col := range []string{"latency_ms", "glass_ms", "queue_ms"} {
		if _, ok := parseNonNegative(t.str(row, col)); ok {
			return true
		}
	}
	return t.str(row, "no_feedback") == "1"
}

// summarizeFeedback reports hardware presentation timing (ADR-080): the
// glass_ms and queue_ms percentiles and the presented frames whose feedback
// was discarded or never arrived (no_feedback). Surfaces without feedback
// leave all three empty, and the section is omitted.
func summarizeFeedback(w io.Writer, t *table, presented [][]string) {
	if _, ok := t.columns["no_feedback"]; !ok {
		return
	}
	var glass, queue []float64
	var missing int
	for _, row := range presented {
		if v, ok := parseNonNegative(t.str(row, "glass_ms")); ok {
			glass = append(glass, v)
		}
		if v, ok := parseNonNegative(t.str(row, "queue_ms")); ok {
			queue = append(queue, v)
		}
		if t.str(row, "no_feedback") == "1" {
			missing++
		}
	}
	if len(glass) == 0 && len(queue) == 0 && missing == 0 {
		return
	}
	for _, c := range []struct {
		title  string
		values []float64
	}{
		{"Refresh signal to Screen (glass_ms)", glass},
		{"Present to Screen (queue_ms)", queue},
	} {
		if len(c.values) == 0 {
			continue
		}
		slices.Sort(c.values)
		fmt.Fprintf(w, "\n### %s\n\n| frames | P50 ms | P95 ms | P99 ms | max ms |\n| ---: | ---: | ---: | ---: | ---: |\n", c.title)
		fmt.Fprintf(w, "| %d | %.3f | %.3f | %.3f | %.3f |\n", len(c.values),
			percentile(c.values, 50), percentile(c.values, 95), percentile(c.values, 99), c.values[len(c.values)-1])
	}
	fmt.Fprintf(w, "\nPresented frames without feedback: %d.\n", missing)
}

// Input latency thresholds and histogram bucket edges in ms (D1166). The
// edges follow GPUI's input latency histogram, with 8, 16 and 33 moved to
// the 120, 60 and 30 Hz refresh intervals.
const (
	discreteSlowMS = 100
	discreteHangMS = 250
)

var inputBuckets = []float64{1, 2, 4, 8.3, 16.7, 33.3, 50, 100, 250, 500, 1000}

// summarizeInput reports the latency from native input events to the frame
// that holds their effect (D1166): per class, to the frame's handoff and to
// its presentation feedback, with a histogram and the inputs whose start
// fell back to their dispatch. Runs recorded before the input columns
// existed have no section.
func summarizeInput(w io.Writer, t *table, opts options, goos string) {
	if _, ok := t.columns["input_events"]; !ok {
		return
	}
	type series struct {
		class, end string
		column     string
		values     []float64
	}
	all := []*series{
		{"continuous", "handoff", "input_continuous_ms", nil},
		{"discrete", "handoff", "input_discrete_ms", nil},
		{"continuous", "screen", "input_continuous_glass_ms", nil},
		{"discrete", "screen", "input_discrete_glass_ms", nil},
	}
	var events, fallbacks, lost float64
	var perFrame, wait []float64
	for _, row := range t.rows {
		if !opts.inRange(t.num(row, "t_ms")/1000) || !opts.hasWindow(t.str(row, "window")) {
			continue
		}
		n := t.num(row, "input_events")
		if n <= 0 {
			continue
		}
		events += n
		fallbacks += t.num(row, "input_fallbacks")
		perFrame = append(perFrame, n)
		handedOff := false
		for _, s := range all {
			if v, ok := parseNonNegative(t.str(row, s.column)); ok {
				s.values = append(s.values, v)
				handedOff = handedOff || s.end == "handoff"
			}
		}
		if !handedOff {
			lost += n
		}
		if v, ok := parseNonNegative(t.str(row, "input_wait_ms")); ok {
			wait = append(wait, v)
		}
	}
	fmt.Fprintf(w, "\n## Input latency\n\n")
	if events == 0 {
		fmt.Fprintln(w, "No platform input changed a frame.")
		return
	}
	fmt.Fprintln(w, "From the earliest input of each class in a frame to the frame's handoff (input_*_ms) and to its presentation feedback (input_*_glass_ms). Only input whose dispatch requested a frame is counted.")
	if strings.HasPrefix(goos, "windows/") {
		fmt.Fprintln(w, "\nWindows message times are in system ticks, so event times are only accurate to 10–16 ms.")
	}
	for _, s := range all {
		slices.Sort(s.values)
	}
	stats := func(s *series) string {
		v := s.values
		return fmt.Sprintf("%s | %d | %.3f | %.3f | %.3f | %.3f", s.end, len(v),
			percentile(v, 50), percentile(v, 95), percentile(v, 99), v[len(v)-1])
	}
	over := func(v []float64, limit float64) string {
		n := len(v) - sort.SearchFloat64s(v, math.Nextafter(limit, math.Inf(1)))
		return fmt.Sprintf("%d (%.2f%%)", n, 100*float64(n)/float64(len(v)))
	}
	budget := float64(opts.budget) / 1e6
	for _, class := range []string{"continuous", "discrete"} {
		var rows []*series
		for _, s := range all {
			if s.class == class && len(s.values) != 0 {
				rows = append(rows, s)
			}
		}
		if len(rows) == 0 {
			continue
		}
		if class == "continuous" {
			fmt.Fprintf(w, "\n### Continuous input (pointer motion, scrolling, text editing, key repeat)\n\n| to | frames | P50 ms | P95 ms | P99 ms | max ms | over %s |\n| --- | ---: | ---: | ---: | ---: | ---: | ---: |\n", opts.budget)
			for _, s := range rows {
				fmt.Fprintf(w, "| %s | %s |\n", stats(s), over(s.values, budget))
			}
			continue
		}
		fmt.Fprintf(w, "\n### Discrete input (presses, releases, commands, accessibility actions)\n\n| to | frames | P50 ms | P95 ms | P99 ms | max ms | over %d ms | over %d ms |\n| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n", discreteSlowMS, discreteHangMS)
		for _, s := range rows {
			fmt.Fprintf(w, "| %s | %s | %s |\n", stats(s), over(s.values, discreteSlowMS), over(s.values, discreteHangMS))
		}
	}

	fmt.Fprint(w, "\n### Input latency histogram (frames)\n\n| class | to |")
	for _, e := range inputBuckets {
		fmt.Fprintf(w, " ≤%g |", e)
	}
	fmt.Fprintf(w, " >%g |\n| --- | --- |%s\n", inputBuckets[len(inputBuckets)-1], strings.Repeat(" ---: |", len(inputBuckets)+1))
	for _, s := range all {
		if len(s.values) == 0 {
			continue
		}
		counts := make([]int, len(inputBuckets)+1)
		for _, v := range s.values {
			counts[sort.SearchFloat64s(inputBuckets, v)]++
		}
		fmt.Fprintf(w, "| %s | %s |", s.class, s.end)
		for _, c := range counts {
			fmt.Fprintf(w, " %d |", c)
		}
		fmt.Fprintln(w)
	}

	slices.Sort(perFrame)
	fmt.Fprintf(w, "\n%.0f inputs in %d frames (per frame P50 %.0f, max %.0f).", events, len(perFrame), percentile(perFrame, 50), perFrame[len(perFrame)-1])
	if len(wait) != 0 {
		slices.Sort(wait)
		fmt.Fprintf(w, " Event to dispatch (input_wait_ms): P50 %.3f ms, P95 %.3f ms.", percentile(wait, 50), percentile(wait, 95))
	}
	fmt.Fprintf(w, " Started at dispatch for lack of a valid native time: %.0f (%.2f%%).", fallbacks, 100*fallbacks/events)
	fmt.Fprintf(w, " In frames that were not handed off: %.0f.\n", lost)
}

// summarizeViews ranks the view and component types by the time their
// Render or Build took, and the causes by the runs they started.
func summarizeViews(w io.Writer, t *table, wasted bool, opts options) {
	type stat struct {
		key          []string
		runs, wasted float64
		ms           float64
		frames       int
		causes       map[string]float64
		lastFrame    string
	}
	byType, byCause := map[string]*stat{}, map[string]*stat{}
	add := func(m map[string]*stat, key []string, row []string) *stat {
		k := strings.Join(key, "\x00")
		st := m[k]
		if st == nil {
			st = &stat{key: key, causes: map[string]float64{}}
			m[k] = st
		}
		runs := t.num(row, "runs")
		st.runs += runs
		st.wasted += t.num(row, "wasted")
		st.ms += t.num(row, "time_ms")
		if frame := t.str(row, "window") + "\x00" + t.str(row, "t_ms"); frame != st.lastFrame {
			st.frames++
			st.lastFrame = frame
		}
		return st
	}
	var total float64
	for _, row := range t.rows {
		if !opts.inRange(t.num(row, "t_ms")/1000) || !opts.hasWindow(t.str(row, "window")) {
			continue
		}
		total += t.num(row, "runs")
		st := add(byType, []string{t.str(row, "kind"), t.str(row, "type"), t.str(row, "owner")}, row)
		st.causes[t.str(row, "cause")] += t.num(row, "runs")
		add(byCause, []string{t.str(row, "cause"), t.str(row, "cause_id")}, row)
	}
	fmt.Fprintf(w, "\n## Views and components (views.csv)\n\n")
	if total == 0 {
		fmt.Fprintln(w, "No Render or Build runs.")
		return
	}
	share := func(st *stat) string {
		if !wasted {
			return "–"
		}
		return fmt.Sprintf("%.0f%%", 100*st.wasted/st.runs)
	}
	ranked := func(m map[string]*stat) []*stat {
		all := slices.Collect(maps.Values(m))
		slices.SortFunc(all, func(a, b *stat) int {
			return cmp.Or(cmp.Compare(b.ms, a.ms), cmp.Compare(b.runs, a.runs), slices.Compare(a.key, b.key))
		})
		return all[:min(len(all), opts.top)]
	}
	note := "Wasted runs returned the output of the previous run again (AMBI_PROFILE_WASTED)."
	if !wasted {
		note = "Run with AMBI_PROFILE_WASTED=1 to count the runs that returned the previous output again."
	}
	fmt.Fprintf(w, "%.0f runs. Time is spent in Render or Build alone, not in the views and components they return. %s\n\n", total, note)
	fmt.Fprintln(w, "| kind | type | owner | runs | frames | wasted | ms | µs/run | causes |\n| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | --- |")
	for _, st := range ranked(byType) {
		causes := slices.Collect(maps.Keys(st.causes))
		slices.SortFunc(causes, func(a, b string) int { return cmp.Or(cmp.Compare(st.causes[b], st.causes[a]), strings.Compare(a, b)) })
		var parts []string
		for _, c := range causes[:min(len(causes), 3)] {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", c, 100*st.causes[c]/st.runs))
		}
		fmt.Fprintf(w, "| %s | %s | %s | %.0f | %d | %s | %.3f | %.1f | %s |\n", st.key[0], markdownCell(st.key[1]), markdownCell(st.key[2]),
			st.runs, st.frames, share(st), st.ms, 1000*st.ms/st.runs, strings.Join(parts, ", "))
	}
	fmt.Fprintln(w, "\n### Causes\n\n| cause | id | runs | frames | wasted | ms |\n| --- | --- | ---: | ---: | ---: | ---: |")
	for _, st := range ranked(byCause) {
		fmt.Fprintf(w, "| %s | %s | %.0f | %d | %s | %.3f |\n", st.key[0], markdownCell(st.key[1]), st.runs, st.frames, share(st), st.ms)
	}
}

// markdownCell escapes the characters a Markdown table cell cannot hold.
func markdownCell(s string) string { return strings.ReplaceAll(s, "|", "\\|") }

// percentile uses the nearest rank of sorted values.
func percentile(sorted []float64, p float64) float64 {
	i := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	return sorted[max(i, 0)]
}

func summarizeSamples(w io.Writer, t *table, opts options) {
	var rows [][]string
	for _, row := range t.rows {
		if opts.inRange(t.num(row, "t_s")) {
			rows = append(rows, row)
		}
	}
	fmt.Fprintf(w, "\n## Process (metrics.csv)\n\n")
	if len(rows) < 2 {
		fmt.Fprintln(w, "Fewer than two samples.")
		return
	}
	first, last := rows[0], rows[len(rows)-1]
	delta := func(name string) float64 { return t.num(last, name) - t.num(first, name) }
	extent := func(f func(row []string) float64) (lo, hi float64) {
		lo, hi = math.Inf(1), math.Inf(-1)
		for _, row := range rows {
			v := f(row)
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
		return lo, hi
	}
	col := func(name string) func([]string) float64 {
		return func(row []string) float64 { return t.num(row, name) }
	}
	goMemory := func(row []string) float64 {
		return t.num(row, "/memory/classes/total:bytes") - t.num(row, "/memory/classes/heap/released:bytes")
	}
	seconds := delta("t_s")
	busy := delta("/cpu/classes/total:cpu-seconds") - delta("/cpu/classes/idle:cpu-seconds")
	gcShare := 0.0
	if busy > 0 {
		gcShare = 100 * delta("/cpu/classes/gc/total:cpu-seconds") / busy
	}
	cycles := delta("/gc/cycles/total:gc-cycles")
	liveLo, liveHi := extent(col("/gc/heap/live:bytes"))
	memLo, memHi := extent(goMemory)
	_, goroutines := extent(col("/sched/goroutines:goroutines"))
	fmt.Fprintln(w, "| figure | value |\n| --- | ---: |")
	fmt.Fprintf(w, "| duration | %.1f s |\n", seconds)
	fmt.Fprintf(w, "| allocation rate | %s/s, %.0f objects/s |\n",
		formatBytes(delta("/gc/heap/allocs:bytes")/seconds), delta("/gc/heap/allocs:objects")/seconds)
	fmt.Fprintf(w, "| GC cycles | %.0f (%.2f/s) |\n", cycles, cycles/seconds)
	// The target is judged without idle mark (D3520); runs before the idle
	// mark column have only the share with it.
	if _, ok := t.columns["/cpu/classes/gc/mark/idle:cpu-seconds"]; ok {
		if idleMark := delta("/cpu/classes/gc/mark/idle:cpu-seconds"); busy > idleMark {
			fmt.Fprintf(w, "| GC share of busy CPU without idle mark | %.2f%% |\n",
				100*(delta("/cpu/classes/gc/total:cpu-seconds")-idleMark)/(busy-idleMark))
		}
		fmt.Fprintf(w, "| GC share of busy CPU with idle mark | %.2f%% |\n", gcShare)
	} else {
		fmt.Fprintf(w, "| GC share of busy CPU | %.2f%% |\n", gcShare)
	}
	fmt.Fprintf(w, "| GC pauses | %.0f; longest since start ≤ %s |\n",
		delta("/sched/pauses/total/gc:seconds[count]"), formatSeconds(t.num(last, "/sched/pauses/total/gc:seconds[max]")))
	fmt.Fprintf(w, "| live heap after GC | %s – %s, last %s |\n", formatBytes(liveLo), formatBytes(liveHi), formatBytes(t.num(last, "/gc/heap/live:bytes")))
	fmt.Fprintf(w, "| Go memory (total − released) | %s – %s, last %s |\n", formatBytes(memLo), formatBytes(memHi), formatBytes(goMemory(last)))
	fmt.Fprintf(w, "| goroutines | max %.0f |\n", goroutines)
}

func formatBytes(b float64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.2f GiB", b/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.2f MiB", b/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KiB", b/(1<<10))
	default:
		return fmt.Sprintf("%.0f B", b)
	}
}

func formatSeconds(s float64) string {
	if math.IsInf(s, 0) || s <= 0 {
		return "-"
	}
	return time.Duration(s * 1e9).String()
}

// pprofTop runs go tool pprof -top, without the header lines that name
// the binary.
func pprofTop(path, index string, n int) string {
	if _, err := os.Stat(path); err != nil {
		return fmt.Sprintf("(no %s)\n", filepath.Base(path))
	}
	var out, stderr bytes.Buffer
	cmd := exec.Command("go", "tool", "pprof", "-top", "-nodecount="+strconv.Itoa(n), "-sample_index="+index, path)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Sprintf("(go tool pprof: %v)\n%s", err, stderr.String())
	}
	var b strings.Builder
	for line := range strings.Lines(out.String()) {
		if strings.HasPrefix(line, "File: ") || strings.HasPrefix(line, "Build ID: ") {
			continue
		}
		b.WriteString(line)
	}
	return b.String()
}
