//go:build ambi_metrics

package ui

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// profileBenchmark attaches a profiling session to h for
// BenchmarkProfileOverhead; the returned func stops it.
func profileBenchmark(b *testing.B, h *Headless) func() {
	p, err := startProfileSession(b.TempDir(), 0, false)
	if err != nil {
		b.Fatal(err)
	}
	h.do(func() { h.w.enableProfile(p) })
	return func() {
		b.StopTimer()
		h.do(func() { err = p.stop() })
		if err != nil {
			b.Error(err)
		}
	}
}

// profileFrames runs rebuilds and spinner steps with p recording.
func profileFrames(t *testing.T, p *profileSession, rebuilds int) {
	t.Helper()
	h := NewHeadless(busyWindow(true, nil), HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		h.app.profile = p
		h.app.profileWindow(h.w)
	})
	for range rebuilds {
		h.do(func() {
			h.w.markDirty()
			h.w.produceFrame(true)
			*h.app.clock = h.app.clock.Add(100 * time.Millisecond)
			h.w.stepAnimation()
			h.w.produceFrame(true)
		})
	}
	h.do(func() { h.app.stopProfile() })
	noErrors(t, h)
}

func readProfileCSV(t *testing.T, path string) (header []string, rows [][]string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	header = strings.Split(lines[0], ",")
	for _, line := range lines[1:] {
		row := strings.Split(line, ",")
		if len(row) != len(header) {
			t.Fatalf("%s: row %q has %d fields, header %d", path, line, len(row), len(header))
		}
		rows = append(rows, row)
	}
	return header, rows
}

func readRunInfo(t *testing.T, dir string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "run.txt"))
	if err != nil {
		t.Fatal(err)
	}
	info := map[string]string{}
	for line := range strings.Lines(string(data)) {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if !ok {
			t.Fatalf("run.txt line %q is not key=value", line)
		}
		info[key] = value
	}
	return info
}

func TestProfileSession(t *testing.T) {
	p, err := startProfileSession(t.TempDir(), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	profileFrames(t, p, 5)

	info := readRunInfo(t, p.dir)
	if info["frame_scope"] != "handoff" {
		t.Errorf("run.txt frame scope = %q, want handoff", info["frame_scope"])
	}
	for _, key := range []string{"program", "go", "gomaxprocs", "gogc", "memprofilerate", "end", "frames"} {
		if info[key] == "" {
			t.Errorf("run.txt has no %s: %v", key, info)
		}
	}
	header, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
	if !slices.Equal(header, frameColumns[:]) {
		t.Fatalf("frames.csv header %v", header)
	}
	if strconv.Itoa(len(rows)) != info["frames"] || len(rows) < 10 {
		t.Fatalf("frames.csv has %d rows, run.txt frames=%s", len(rows), info["frames"])
	}
	col := func(name string) int { return slices.Index(header, name) }
	kinds := map[string]int{}
	var buildAlloc uint64
	for _, row := range rows {
		kinds[row[col("kind")]]++
		total, err := time.ParseDuration(row[col("frame_ms")] + "ms")
		if err != nil {
			t.Fatal(err)
		}
		var sum time.Duration
		for i := col("build_ms"); i <= col("other_ms"); i++ {
			if i == col("acquire_ms") || i == col("render_ms") {
				continue
			}
			d, err := time.ParseDuration(row[i] + "ms")
			if err != nil {
				t.Fatal(err)
			}
			sum += d
		}
		if sum != total {
			t.Errorf("phases add up to %s, frame %s: %v", sum, total, row)
		}
		if row[col("kind")] == "build" {
			if row[col("built")] == "0" || row[col("committed")] != "1" {
				t.Errorf("build frame did no work: %v", row)
			}
			n, _ := strconv.ParseUint(row[col("alloc_bytes")], 10, 64)
			buildAlloc += n
		}
	}
	if kinds["build"] < 5 || buildAlloc == 0 {
		t.Fatalf("kinds %v, build frames allocated %d bytes", kinds, buildAlloc)
	}

	header, rows = readProfileCSV(t, filepath.Join(p.dir, "metrics.csv"))
	if len(header) != 1+len(sampleMetrics)+1 || len(rows) < 2 {
		t.Fatalf("metrics.csv has %d columns and %d rows", len(header), len(rows))
	}
	for _, name := range []string{"heap.pprof", "allocs.pprof"} {
		data, err := os.ReadFile(filepath.Join(p.dir, name))
		if err != nil || len(data) < 2 || data[0] != 0x1f || data[1] != 0x8b {
			t.Errorf("%s is not a gzipped profile: %v", name, err)
		}
	}
}

func TestProfileStartupRecordsFirstSubmission(t *testing.T) {
	p, err := startProfileSession(t.TempDir(), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	p.processStart = p.start.Add(-20 * time.Millisecond)
	p.firstWindow = "w1"
	first := &windowRuntime{id: "w1"}
	other := &windowRuntime{id: "w2"}
	first.enableProfile(p)
	other.enableProfile(p)

	other.profileFirstSubmit(0, firstFrameStartupMetrics{}, time.Time{})
	if !p.firstSubmit.IsZero() {
		t.Fatal("a later window supplied the startup time")
	}
	first.profileFirstSubmit(0, firstFrameStartupMetrics{}, time.Time{})
	submitted := p.firstSubmit
	first.profileFirstSubmit(0, firstFrameStartupMetrics{}, time.Time{})
	if submitted.IsZero() || p.firstSubmit != submitted {
		t.Fatal("the first submission time was lost")
	}

	if err := p.stop(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(p.dir, "run.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"startup_ms=" + string(appendMillis(nil, submitted.Sub(p.processStart))),
		"startup_before_profile_ms=20.000",
		"startup_after_profile_ms=" + string(appendMillis(nil, submitted.Sub(p.start))),
	} {
		if !slices.Contains(strings.Split(string(data), "\n"), want) {
			t.Errorf("run.txt is missing %q", want)
		}
	}
}

// TestProfileRecordsRefreshInterval checks the refresh interval range in
// run.txt that profile-summary -matrix judges frame times against (D1171).
func TestProfileRecordsRefreshInterval(t *testing.T) {
	for _, tc := range []struct {
		name      string
		intervals []time.Duration
		want      map[string]string
	}{
		{"unknown", nil, map[string]string{"refresh_interval_ms": "", "refresh_interval_max_ms": ""}},
		{"one", []time.Duration{0, 8333333, 0}, map[string]string{"refresh_interval_ms": "8.333", "refresh_interval_max_ms": "8.333"}},
		{"range", []time.Duration{16666667, 8333333, 11111111}, map[string]string{"refresh_interval_ms": "8.333", "refresh_interval_max_ms": "16.667"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := startProfileSession(t.TempDir(), 0, false)
			if err != nil {
				t.Fatal(err)
			}
			h := NewHeadless(busyWindow(true, nil), HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
			defer h.Close()
			h.do(func() {
				h.app.profile = p
				h.app.profileWindow(h.w)
			})
			for _, iv := range tc.intervals {
				h.do(func() {
					h.w.display.Interval = iv
					h.w.markDirty()
					h.w.produceFrame(true)
				})
			}
			h.do(func() { h.app.stopProfile() })
			noErrors(t, h)
			info := readRunInfo(t, p.dir)
			for k, want := range tc.want {
				if info[k] != want {
					t.Errorf("run.txt %s = %q, want %q", k, info[k], want)
				}
			}
		})
	}
}

// TestProfileRecordingAllocatesNothing keeps the profile's allocation
// figures about the application, from a session's first frame on.
func TestProfileRecordingAllocatesNothing(t *testing.T) {
	h := NewHeadless(busyWindow(false, nil), HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
	defer h.Close()
	noErrors(t, h)
	p := newProfileSession(t.TempDir(), time.Now(), 0)
	p.frames = bufio.NewWriter(io.Discard)
	p.firstWindow = h.w.id
	p.processStart = p.start.Add(-time.Millisecond)
	p.metricsOut = bufio.NewWriter(io.Discard)
	var allocs uint64
	var frames int
	h.do(func() {
		h.w.enableProfile(p)
		h.w.display.Interval = 8333333
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		handler := (*platformHandler)(h.w)
		for i := range 100 {
			// Input of each class, from a native time and without one,
			// attributed to the frame below. The hooks are called
			// directly: dispatch itself may allocate.
			handler.NoteInputTime(time.Now())
			in := h.w.metricTextInputBegin()
			h.w.markPaintState("")
			h.w.metricInputEnd(in)
			handler.NoteInputTime(time.Time{})
			in = h.w.metricInputBegin(i%2 == 0, time.Time{})
			h.w.markDirty()
			h.w.metricInputEnd(in)
			h.w.metricFrameStart(false)
			for phase := range phaseAcquire {
				h.w.metricLap(phase)
			}
			h.w.metricFrameHandoff()
			timing := h.w.metricRenderTiming()
			signal := time.Now()
			timing.Acquire = time.Nanosecond
			timing.PresentReturned = time.Now()
			h.w.metricsState.active.Produced = i%2 == 0 // exercise filled and empty latency cells
			h.w.metricSurfaceEnd(timing, 0, signal, nil)
			h.w.profileFirstSubmit(h.w.metricsState.active.Gen, firstFrameStartupMetrics{}, timing.PresentReturned)
			h.w.metricFrameEnd()
			p.writeSample(time.Now())
		}
		runtime.ReadMemStats(&after)
		allocs = after.Mallocs - before.Mallocs
		frames = p.frameCount // the pump renders the input's frame after this
	})
	if allocs != 0 || frames != 100 || p.err != nil {
		t.Fatalf("%d allocations in 100 frames and samples; %d frames, error %v", allocs, frames, p.err)
	}
}

// BenchmarkProfileRecording measures what recording adds to one frame:
// the hooks, the allocation readings and the frames.csv row.
func BenchmarkProfileRecording(b *testing.B) {
	h := NewHeadless(busyWindow(false, nil), HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
	defer h.Close()
	p := newProfileSession(b.TempDir(), time.Now(), 0)
	p.frames = bufio.NewWriter(io.Discard)
	h.do(func() {
		h.w.enableProfile(p)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			h.w.metricFrameStart(false)
			for phase := range phaseCount {
				h.w.metricLap(phase)
			}
			h.w.metricFrameEnd()
		}
	})
}

func TestProfileSlowTraces(t *testing.T) {
	p, err := startProfileSession(t.TempDir(), time.Nanosecond, false)
	if err != nil {
		t.Fatal(err)
	}
	profileFrames(t, p, 3)
	traces, _ := filepath.Glob(filepath.Join(p.dir, "slow-*.trace"))
	if len(traces) != 1 || !strings.HasPrefix(filepath.Base(traces[0]), "slow-001-") {
		t.Fatalf("want one trace a window apart, got %v", traces)
	}
	data, err := os.ReadFile(traces[0])
	if err != nil || !strings.HasPrefix(string(data), "go 1.") {
		t.Fatalf("%s is not an execution trace: %v", traces[0], err)
	}
	info := readRunInfo(t, p.dir)
	if info["slow"] != "1ns" || info["slow_traces"] != "1" || info["slow_skipped"] == "0" {
		t.Fatalf("run.txt: %v", info)
	}
}

func TestProfileEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(profileEnv, dir)
	t.Setenv(profileSlowEnv, "soon")
	a := newApp(nil, nil)
	var errs []error
	a.onError = func(err error) { errs = append(errs, err) }
	a.startProfile()
	p := a.profile
	if p == nil || p.flight != nil || len(errs) != 1 || !strings.Contains(errs[0].Error(), profileSlowEnv) {
		t.Fatalf("a bad %s should only turn slow traces off: session %v, errors %v", profileSlowEnv, p, errs)
	}
	if filepath.Dir(p.dir) != dir {
		t.Fatalf("session directory %s is not in %s", p.dir, dir)
	}
	a.stopProfile()
	a.stopProfile()
	if a.profile != nil || len(errs) != 1 {
		t.Fatalf("stop: session %v, errors %v", a.profile, errs)
	}
}

func TestProfileStartupFullBreakdown(t *testing.T) {
	p, err := startProfileSession(t.TempDir(), 0, false)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	p.processStart = base
	p.startup = startupTimeline{
		uiInit:        base.Add(12 * time.Millisecond),
		runEnter:      base.Add(15 * time.Millisecond),
		platformStart: base.Add(17 * time.Millisecond),
		platformEnd:   base.Add(47 * time.Millisecond),
		fontEnd:       base.Add(72 * time.Millisecond),
		ready:         base.Add(95 * time.Millisecond),
		windowStart:   base.Add(98 * time.Millisecond),
		windowEnd:     base.Add(113 * time.Millisecond),
	}
	p.start = base.Add(80 * time.Millisecond)
	p.firstWindow = "w1"
	p.firstFrameStart = base.Add(118 * time.Millisecond)
	p.firstSubmit = base.Add(140 * time.Millisecond)
	p.firstFrameMetrics = firstFrameStartupMetrics{
		valid:   true,
		ui:      9 * time.Millisecond,
		build:   4 * time.Millisecond,
		layout:  2 * time.Millisecond,
		paint:   1 * time.Millisecond,
		acquire: 3 * time.Millisecond,
		render:  8 * time.Millisecond,
	}

	if err := p.stop(); err != nil {
		t.Fatal(err)
	}
	info := readRunInfo(t, p.dir)
	wants := map[string]string{
		"startup_ms":                     "140.000",
		"startup_before_profile_ms":      "80.000",
		"startup_after_profile_ms":       "60.000",
		"startup_pre_go_ms":              "15.000",
		"startup_pre_ui_init_ms":         "12.000",
		"startup_ui_init_to_run_ms":      "3.000",
		"startup_single_instance_ms":     "2.000",
		"startup_platform_ms":            "30.000",
		"startup_fonts_ms":               "25.000",
		"startup_app_ms":                 "8.000",
		"startup_platform_run_ms":        "15.000",
		"startup_setup_ms":               "3.000",
		"startup_window_ms":              "15.000",
		"startup_first_frame_wait_ms":    "5.000",
		"startup_first_frame_ms":         "22.000",
		"startup_first_frame_ui_ms":      "9.000",
		"startup_first_frame_build_ms":   "4.000",
		"startup_first_frame_layout_ms":  "2.000",
		"startup_first_frame_paint_ms":   "1.000",
		"startup_first_frame_acquire_ms": "3.000",
		"startup_first_frame_render_ms":  "8.000",
	}
	for k, want := range wants {
		if info[k] != want {
			t.Errorf("run.txt[%s] = %q, want %q", k, info[k], want)
		}
	}
}

func TestProfileStartupDegradationAndMonotonicity(t *testing.T) {
	t.Run("missing_os_process_start", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = time.Time{} // simulate platform without OS process start time
		p.startup = startupTimeline{
			uiInit:        p.start.Add(-50 * time.Millisecond),
			runEnter:      p.start.Add(-45 * time.Millisecond),
			platformStart: p.start.Add(-44 * time.Millisecond),
			platformEnd:   p.start.Add(-24 * time.Millisecond),
			fontEnd:       p.start.Add(-4 * time.Millisecond),
			ready:         p.start.Add(10 * time.Millisecond),
			windowStart:   p.start.Add(12 * time.Millisecond),
			windowEnd:     p.start.Add(20 * time.Millisecond),
		}
		p.firstWindow = "w1"
		p.firstFrameStart = p.start.Add(25 * time.Millisecond)
		p.firstSubmit = p.start.Add(40 * time.Millisecond)

		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		for _, absent := range []string{"startup_ms", "startup_before_profile_ms", "startup_pre_go_ms", "startup_pre_ui_init_ms"} {
			if _, ok := info[absent]; ok {
				t.Errorf("expected %s to be omitted without OS process start, got %q", absent, info[absent])
			}
		}
		for k, want := range map[string]string{
			"startup_after_profile_ms":    "40.000",
			"startup_ui_init_to_run_ms":   "5.000",
			"startup_single_instance_ms":  "1.000",
			"startup_platform_ms":         "20.000",
			"startup_fonts_ms":            "20.000",
			"startup_app_ms":              "4.000",
			"startup_platform_run_ms":     "10.000",
			"startup_setup_ms":            "2.000",
			"startup_window_ms":           "8.000",
			"startup_first_frame_wait_ms": "5.000",
			"startup_first_frame_ms":      "15.000",
		} {
			if info[k] != want {
				t.Errorf("run.txt[%s] = %q, want %q", k, info[k], want)
			}
		}
	})

	t.Run("no_first_submit_headless_degradation", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-50 * time.Millisecond)
		p.startup = startupTimeline{
			uiInit:        p.start.Add(-40 * time.Millisecond),
			runEnter:      p.start.Add(-35 * time.Millisecond),
			platformStart: p.start.Add(-34 * time.Millisecond),
			platformEnd:   p.start.Add(-14 * time.Millisecond),
			fontEnd:       p.start.Add(-4 * time.Millisecond),
		}
		// Leave firstSubmit zero (headless or quit before first presentation).
		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		for _, absent := range []string{
			"startup_ms", "startup_before_profile_ms", "startup_after_profile_ms",
			"startup_pre_go_ms", "startup_pre_ui_init_ms",
			"startup_platform_run_ms", "startup_first_frame_ms",
		} {
			if _, ok := info[absent]; ok {
				t.Errorf("expected %s to be omitted without first submit, got %q", absent, info[absent])
			}
		}
		if info["startup_platform_ms"] != "20.000" || info["startup_fonts_ms"] != "10.000" {
			t.Errorf("expected in-process init timings to remain recorded: %v", info)
		}
	})

	t.Run("non_monotonic_clamping", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		base := time.Now()
		p.start = base.Add(100 * time.Millisecond)
		p.processStart = base
		p.firstSubmit = base.Add(150 * time.Millisecond)
		// Deliberately inject out-of-order / skewed timestamps.
		p.startup = startupTimeline{
			uiInit:        base.Add(-5 * time.Millisecond),  // earlier than processStart
			runEnter:      base.Add(20 * time.Millisecond),  // normal
			platformStart: base.Add(10 * time.Millisecond),  // earlier than runEnter
			platformEnd:   base.Add(120 * time.Millisecond), // later than p.start
			fontEnd:       base.Add(80 * time.Millisecond),  // earlier than clamped platformEnd (=100ms)
			ready:         base.Add(90 * time.Millisecond),  // earlier than p.start
			windowStart:   base.Add(160 * time.Millisecond), // later than firstSubmit
			windowEnd:     base.Add(130 * time.Millisecond), // earlier than clamped windowStart (=150ms)
		}
		p.firstFrameStart = base.Add(120 * time.Millisecond)

		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		leafKeys := []string{
			"startup_pre_ui_init_ms", "startup_ui_init_to_run_ms",
			"startup_single_instance_ms", "startup_platform_ms", "startup_fonts_ms", "startup_app_ms",
			"startup_platform_run_ms", "startup_setup_ms", "startup_window_ms",
			"startup_first_frame_wait_ms", "startup_first_frame_ms",
		}
		var sum float64
		for _, k := range leafKeys {
			v, err := strconv.ParseFloat(info[k], 64)
			if err != nil {
				t.Fatalf("missing or invalid %s (%q): %v", k, info[k], err)
			}
			if v < 0 {
				t.Fatalf("negative segment %s = %f", k, v)
			}
			sum += v
		}
		total, err := strconv.ParseFloat(info["startup_ms"], 64)
		if err != nil {
			t.Fatalf("startup_ms: %v", err)
		}
		if diff := sum - total; diff < -0.02 || diff > 0.02 {
			t.Fatalf("clamped sum %.3f differs from startup_ms %.3f (info=%v)", sum, total, info)
		}
	})

	t.Run("invalid_endpoints_rejected", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(10 * time.Millisecond) // invalid: after start
		p.firstSubmit = p.start.Add(-10 * time.Millisecond) // invalid: before start
		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		for k := range info {
			if strings.HasPrefix(k, "startup_") {
				t.Errorf("unexpected startup key %s=%q on invalid endpoints", k, info[k])
			}
		}
	})
}

func TestProfileStartupThreadedReceiptMetrics(t *testing.T) {
	submitFrame := func(w *windowRuntime, gen uint64, buildDur time.Duration) {
		w.metricFrameStart(false)
		time.Sleep(buildDur)
		w.metricLap(phaseBuild)
		f := &frame{gen: gen}
		w.presented = f
		w.metricFrameOutput(f)
		w.metricFrameCommit(f)
		w.metricLap(phaseCommit)
		w.metricFrameHandoff()
		sub := w.metricPrepareAsyncSubmit()
		if !sub.measure {
			t.Fatal("expected async submit metrics enabled")
		}
		w.metricMarkAsyncSubmission(gen, 0, time.Now())
		w.metricFrameEnd()
	}

	t.Run("gen1_receipt_arrives_after_gen2_commit", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-30 * time.Millisecond)
		p.startup.windowEnd = p.start
		p.firstWindow = "w1"
		app := newApp(nil, nil)
		w := &windowRuntime{id: "w1", app: app}
		w.enableProfile(p)

		// Submit gen=1 and capture its started timestamp.
		submitFrame(w, 1, 2*time.Millisecond)
		gen1Start := w.metricsState.staged[0].started
		gen1PresentReturned := gen1Start.Add(15 * time.Millisecond)

		// Commit gen=2 before gen=1's GPU receipt returns (w.presented.gen == 2).
		time.Sleep(3 * time.Millisecond)
		submitFrame(w, 2, 1*time.Millisecond)
		if w.presented.gen != 2 {
			t.Fatalf("presented gen = %d, want 2", w.presented.gen)
		}

		// Real gen=1 receipt arrives while w.presented is already gen=2.
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  1,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         2 * time.Millisecond,
				render:          5 * time.Millisecond,
				presentReturned: gen1PresentReturned,
			},
		}, false)
		if p.firstFrameStart != gen1Start || p.firstSubmit != gen1PresentReturned {
			t.Fatalf("gen=1 startup mismatch: firstFrameStart=%v (want %v), firstSubmit=%v (want %v)",
				p.firstFrameStart, gen1Start, p.firstSubmit, gen1PresentReturned)
		}

		// Subsequent gen=2 receipt must not overwrite gen=1 metrics.
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  2,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         9 * time.Millisecond,
				render:          9 * time.Millisecond,
				presentReturned: time.Now().Add(50 * time.Millisecond),
			},
		}, false)

		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		if info["startup_first_frame_ms"] != "15.000" {
			t.Errorf("startup_first_frame_ms = %q, want 15.000", info["startup_first_frame_ms"])
		}
		if info["startup_first_frame_acquire_ms"] != "2.000" || info["startup_first_frame_render_ms"] != "5.000" {
			t.Errorf("expected gen=1 acquire/render (2.000/5.000), got %v", info)
		}
	})

	t.Run("stale_device_epoch_ignored_then_gen2_succeeds", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start
		p.firstWindow = "w1"
		app := newApp(nil, nil)
		app.deviceEpoch++
		w := &windowRuntime{id: "w1", app: app}
		w.enableProfile(p)

		// gen=1 receipt carries an obsolete deviceEpoch and must not lock startup.
		submitFrame(w, 1, 1*time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  1,
			deviceEpoch: app.deviceEpoch - 1,
			outcome:     renderPresented,
			metrics:     renderMetricsReceipt{measured: true, acquire: 9 * time.Millisecond},
		}, false)
		if !p.firstSubmit.IsZero() || !p.firstFrameStart.IsZero() {
			t.Fatal("stale deviceEpoch receipt must not lock startup submission")
		}

		// Recovery frame gen=2 with current deviceEpoch succeeds.
		time.Sleep(15 * time.Millisecond)
		submitFrame(w, 2, 1*time.Millisecond)
		gen2Start := w.metricsState.staged[0].started
		gen2Present := gen2Start.Add(7 * time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  2,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         2 * time.Millisecond,
				render:          4 * time.Millisecond,
				presentReturned: gen2Present,
			},
		}, false)
		if p.firstFrameStart != gen2Start || p.firstSubmit != gen2Present {
			t.Fatalf("expected gen=2 startup match, got start=%v submit=%v", p.firstFrameStart, p.firstSubmit)
		}
		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		if info["startup_first_frame_ms"] != "7.000" || info["startup_first_frame_acquire_ms"] != "2.000" || info["startup_first_frame_render_ms"] != "4.000" {
			t.Errorf("unexpected recovery metrics: %v", info)
		}
	})

	t.Run("skipped_first_frame_attributes_wait_to_wait_bucket", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start
		p.firstWindow = "w1"
		app := newApp(nil, nil)
		w := &windowRuntime{id: "w1", app: app}
		w.enableProfile(p)

		// Frame 1 is skipped/occluded and does not present.
		submitFrame(w, 1, 1*time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  1,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderSkipped,
		}, false)
		if !p.firstSubmit.IsZero() || !p.firstFrameStart.IsZero() {
			t.Fatal("skipped frame must not lock firstSubmit or firstFrameStart")
		}

		// Simulate occlusion/vsync wait before frame 2 builds and succeeds.
		time.Sleep(25 * time.Millisecond)
		submitFrame(w, 2, 1*time.Millisecond)
		gen2Start := w.metricsState.staged[0].started
		gen2Present := gen2Start.Add(6 * time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  2,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         1 * time.Millisecond,
				render:          3 * time.Millisecond,
				presentReturned: gen2Present,
			},
		}, false)

		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		waitMS, err := strconv.ParseFloat(info["startup_first_frame_wait_ms"], 64)
		if err != nil || waitMS < 20.0 {
			t.Fatalf("startup_first_frame_wait_ms = %q (err=%v), want >= 20ms covering occlusion wait", info["startup_first_frame_wait_ms"], err)
		}
		if info["startup_first_frame_ms"] != "6.000" {
			t.Errorf("startup_first_frame_ms = %q, want 6.000 (gen=2 only)", info["startup_first_frame_ms"])
		}
		if info["startup_first_frame_acquire_ms"] != "1.000" || info["startup_first_frame_render_ms"] != "3.000" {
			t.Errorf("expected gen=2 acquire/render (1.000/3.000), got %v", info)
		}
	})

	t.Run("closed_window_receipt_ignored", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.firstWindow = "w1"
		app := newApp(nil, nil)
		w := &windowRuntime{id: "w1", app: app, closed: true}
		w.enableProfile(p)
		submitFrame(w, 1, 0)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  1,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
		}, false)
		if !p.firstSubmit.IsZero() {
			t.Fatal("closed window receipt must not record firstSubmit")
		}
		_ = p.stop()
	})

	t.Run("surface_ready_control_receipt_ignored_then_gen1_succeeds", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start
		p.firstWindow = "w1"
		app := newApp(nil, nil)
		w := &windowRuntime{id: "w1", app: app, surfaceGen: 1, surfaceState: surfaceOpening}
		w.enableProfile(p)

		// W2-B openSlotSurface emits {surfaceReady: true, outcome: renderPresented, generation: 0}.
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			surfaceGen:  1,
			deviceEpoch: app.deviceEpoch,
			flags:       receiptSurfaceReady,
			outcome:     renderPresented,
		}, false)
		if w.surfaceState != surfaceReady {
			t.Fatalf("surfaceState = %v, want surfaceReady", w.surfaceState)
		}
		if !p.firstSubmit.IsZero() || !p.firstFrameStart.IsZero() {
			t.Fatalf("surfaceReady control receipt locked startup: firstSubmit=%v firstFrameStart=%v",
				p.firstSubmit, p.firstFrameStart)
		}

		time.Sleep(15 * time.Millisecond)
		submitFrame(w, 1, 1*time.Millisecond)
		gen1Start := w.metricsState.staged[0].started
		gen1Present := gen1Start.Add(8 * time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  1,
			surfaceGen:  1,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         2 * time.Millisecond,
				render:          4 * time.Millisecond,
				presentReturned: gen1Present,
			},
		}, false)
		if p.firstFrameStart != gen1Start || p.firstSubmit != gen1Present {
			t.Fatalf("gen=1 startup mismatch: firstFrameStart=%v (want %v), firstSubmit=%v (want %v)",
				p.firstFrameStart, gen1Start, p.firstSubmit, gen1Present)
		}
		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		if info["startup_first_frame_ms"] != "8.000" ||
			info["startup_first_frame_acquire_ms"] != "2.000" ||
			info["startup_first_frame_render_ms"] != "4.000" {
			t.Errorf("unexpected gen=1 metrics after surfaceReady: %v", info)
		}
		if waitMS, err := strconv.ParseFloat(info["startup_first_frame_wait_ms"], 64); err != nil || waitMS < 10.0 {
			t.Errorf("startup_first_frame_wait_ms = %q (err=%v), want >= 10ms", info["startup_first_frame_wait_ms"], err)
		}
	})

	t.Run("stale_surface_gen_ignored_then_current_surface_succeeds", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start
		p.firstWindow = "w1"
		app := newApp(nil, nil)
		w := &windowRuntime{id: "w1", app: app, surfaceGen: 2, surfaceState: surfaceReady}
		w.enableProfile(p)

		// Obsolete surfaceGen=1 receipt must not lock startup submission.
		submitFrame(w, 1, 1*time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  1,
			surfaceGen:  1,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         9 * time.Millisecond,
				render:          9 * time.Millisecond,
				presentReturned: time.Now(),
			},
		}, false)
		if !p.firstSubmit.IsZero() || !p.firstFrameStart.IsZero() || w.visualGen != 0 {
			t.Fatalf("stale surfaceGen receipt must not lock startup or advance visualGen: firstSubmit=%v visualGen=%d",
				p.firstSubmit, w.visualGen)
		}

		// Recovery frame on current surfaceGen=2 succeeds.
		time.Sleep(15 * time.Millisecond)
		submitFrame(w, 2, 1*time.Millisecond)
		gen2Start := w.metricsState.staged[0].started
		gen2Present := gen2Start.Add(7 * time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  2,
			surfaceGen:  2,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         2 * time.Millisecond,
				render:          4 * time.Millisecond,
				presentReturned: gen2Present,
			},
		}, false)
		if p.firstFrameStart != gen2Start || p.firstSubmit != gen2Present || w.visualGen != 2 {
			t.Fatalf("expected gen=2 on surfaceGen=2 match, got start=%v submit=%v visualGen=%d",
				p.firstFrameStart, p.firstSubmit, w.visualGen)
		}
		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		if info["startup_first_frame_ms"] != "7.000" ||
			info["startup_first_frame_acquire_ms"] != "2.000" ||
			info["startup_first_frame_render_ms"] != "4.000" {
			t.Errorf("unexpected current surfaceGen metrics: %v", info)
		}
	})

	t.Run("error_receipt_with_zero_outcome_ignored_then_clean_succeeds", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start
		p.firstWindow = "w1"
		app := newApp(nil, nil)
		w := &windowRuntime{id: "w1", app: app}
		w.enableProfile(p)

		// Zero-value outcome defaults to renderPresented; err != nil guard must reject it.
		submitFrame(w, 1, 1*time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  1,
			deviceEpoch: app.deviceEpoch,
			err:         errors.New("present error"),
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         9 * time.Millisecond,
				presentReturned: time.Now(),
			},
		}, false)
		if !p.firstSubmit.IsZero() || !p.firstFrameStart.IsZero() {
			t.Fatalf("receipt with err != nil and zero outcome must not lock startup: firstSubmit=%v firstFrameStart=%v",
				p.firstSubmit, p.firstFrameStart)
		}

		// Clean frame gen=2 succeeds cleanly.
		time.Sleep(15 * time.Millisecond)
		submitFrame(w, 2, 1*time.Millisecond)
		gen2Start := w.metricsState.staged[0].started
		gen2Present := gen2Start.Add(6 * time.Millisecond)
		w.applyRenderReceipt(renderReceipt{
			window:      w,
			generation:  2,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics: renderMetricsReceipt{
				measured:        true,
				acquire:         1 * time.Millisecond,
				render:          3 * time.Millisecond,
				presentReturned: gen2Present,
			},
		}, false)
		if p.firstFrameStart != gen2Start || p.firstSubmit != gen2Present {
			t.Fatalf("expected clean gen=2 match, got start=%v submit=%v", p.firstFrameStart, p.firstSubmit)
		}
		if err := p.stop(); err != nil {
			t.Fatal(err)
		}
		info := readRunInfo(t, p.dir)
		if info["startup_first_frame_ms"] != "6.000" ||
			info["startup_first_frame_acquire_ms"] != "1.000" ||
			info["startup_first_frame_render_ms"] != "3.000" {
			t.Errorf("unexpected clean recovery metrics: %v", info)
		}
	})
}

func TestProfileStartupThreadedOccludedOrSkippedResubmit(t *testing.T) {
	runCase := func(t *testing.T, injectErr error) {
		t.Helper()
		dir := t.TempDir()
		p, err := startProfileSessionWithExecutor(dir, 0, false, "threaded")
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start

		backend := newFakeScriptedBackend()
		surf := newGatedSurface(nil)
		backend.surfaces[1] = surf
		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		clk := time.Now()
		app.clock = &clk
		var errs []error
		app.onError = func(err error) { errs = append(errs, err) }
		app.gpu = backend
		app.profile = p
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec

		var viewRenders atomic.Int32
		pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		w := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
			viewRenders.Add(1)
			return Div().Size(80)
		}))
		app.windows = append(app.windows, w)
		app.profileWindow(w)
		w.plat = pw
		exec.registerWindow(w, pw.Target())

		// Attempt 1 hits renderOccluded or renderSkipped inside threadedRenderExecutor.
		surf.mu.Lock()
		surf.nextErr = injectErr
		surf.mu.Unlock()
		w.invalidate(w.root)
		w.produceFrame(true)
		waitForCond(t, "initial threaded non-present receipt", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualStale && w.metricsState.stagedCount == 0 && len(w.metricsState.stagedOverflow) == 0
		})
		if viewRenders.Load() != 1 || w.presented == nil || w.presented.gen != 1 || w.needsFrame {
			t.Fatalf("unexpected state after attempt 1: viewRenders=%d presented=%v needsFrame=%v",
				viewRenders.Load(), w.presented, w.needsFrame)
		}
		if !p.firstSubmit.IsZero() || !p.firstFrameStart.IsZero() {
			t.Fatalf("%v must not lock startup timestamps (firstSubmit=%v, firstFrameStart=%v)",
				injectErr, p.firstSubmit, p.firstFrameStart)
		}

		// Wait and resubmit w.presented directly without going through produceFrame.
		time.Sleep(25 * time.Millisecond)
		*app.clock = time.Now()
		(*platformHandler)(w).Frame(platform.FrameInfo{Signal: time.Now()})
		resubmitGen := w.metricsState.lastPresentedGen
		resubmitStarted := w.metricsState.lastPresentedMetrics.started
		if resubmitGen != 1 || resubmitStarted.IsZero() {
			t.Fatalf("expected metricNoteResubmit to record gen=1 start, got gen=%d started=%v",
				resubmitGen, resubmitStarted)
		}

		waitForCond(t, "threaded resubmit presented", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen == 1 && !w.visualStale
		})
		if viewRenders.Load() != 1 {
			t.Fatalf("direct resubmit unexpectedly rebuilt UI: viewRenders=%d", viewRenders.Load())
		}
		if p.firstFrameStart != resubmitStarted || p.firstSubmit.IsZero() || p.firstSubmit.Before(p.firstFrameStart) {
			t.Fatalf("unexpected startup bounds: firstFrameStart=%v (want %v), firstSubmit=%v",
				p.firstFrameStart, resubmitStarted, p.firstSubmit)
		}

		app.Quit()
		waitForCond(t, "profile shutdown", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return app.profile == nil
		})
		if len(errs) != 0 {
			t.Fatalf("unexpected app errors: %v", errs)
		}

		info := readRunInfo(t, p.dir)
		waitMS, err := strconv.ParseFloat(info["startup_first_frame_wait_ms"], 64)
		if err != nil || waitMS < 20.0 {
			t.Fatalf("startup_first_frame_wait_ms = %q (err=%v), want >= 20ms", info["startup_first_frame_wait_ms"], err)
		}
		frameMS, err := strconv.ParseFloat(info["startup_first_frame_ms"], 64)
		if err != nil || frameMS >= waitMS {
			t.Fatalf("startup_first_frame_ms = %q (err=%v), want < waitMS (%.3f)", info["startup_first_frame_ms"], err, waitMS)
		}
		if _, ok := info["startup_first_frame_ui_ms"]; ok {
			t.Errorf("direct resubmit without produceFrame must not emit startup_first_frame_ui_ms: %v", info)
		}
		_, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
		if len(rows) != 1 || info["frames"] != "1" {
			t.Errorf("expected 1 frames.csv row matching single produceFrame, got rows=%d frames=%q", len(rows), info["frames"])
		}
	}

	t.Run("occluded_then_threaded_resubmit", func(t *testing.T) {
		runCase(t, errOccluded)
	})
	t.Run("skipped_then_threaded_resubmit", func(t *testing.T) {
		runCase(t, errSkipped)
	})
}

func TestProfileStartupMultiWindowCloseFirstWindow(t *testing.T) {
	t.Run("close_w1_before_present_keeps_first_window_semantics", func(t *testing.T) {
		dir := t.TempDir()
		p, err := startProfileSessionWithExecutor(dir, 0, false, "threaded")
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start

		gate1 := make(chan struct{})
		releaseGate1 := sync.OnceFunc(func() { close(gate1) })
		t.Cleanup(releaseGate1)

		backend := newFakeScriptedBackend()
		surf1 := newGatedSurface(gate1)
		surf2 := newGatedSurface(nil)
		backend.surfaces[1] = surf1
		backend.surfaces[2] = surf2

		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		var errs []error
		app.onError = func(err error) { errs = append(errs, err) }
		app.gpu = backend
		app.profile = p
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec

		pw1 := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		pw2 := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 2}}
		w1 := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element { return Div().Size(40) }))
		w2 := newWindowRuntime(app, "w2", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element { return Div().Size(60) }))
		app.windows = append(app.windows, w1, w2)
		app.profileWindow(w1)
		app.profileWindow(w2)
		w1.plat = pw1
		w2.plat = pw2
		exec.registerWindow(w1, pw1.Target())
		exec.registerWindow(w2, pw2.Target())
		if p.firstWindow != "w1" {
			t.Fatalf("firstWindow = %q, want w1", p.firstWindow)
		}

		// Start w1's first frame and hold it on the render thread, then close w1
		// while w2 stays open (established D2087 semantics: startup tracks w1 only).
		w1.invalidate(w1.root)
		w1.produceFrame(true)
		select {
		case <-surf1.enterRender:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for w1 frame to enter render")
		}

		w1.closeRuntime()
		if !w1.closed || !p.firstSubmit.IsZero() || len(app.windows) != 1 || app.windows[0] != w2 {
			t.Fatalf("unexpected state after closing w1: closed=%v firstSubmit=%v windows=%d",
				w1.closed, p.firstSubmit, len(app.windows))
		}

		// Release w1's in-flight frame so its late receipt and destroy completion drain.
		releaseGate1()
		waitForCond(t, "w1 late receipt and close drained", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return pw1.released.Load() == 1
		})
		surf1.mu.Lock()
		w1RenderCount := len(surf1.renders)
		surf1.mu.Unlock()
		if w1RenderCount != 1 {
			t.Fatalf("expected w1 surface render count = 1, got %d", w1RenderCount)
		}
		// Explicitly exercise a late renderPresented receipt targeting closed w1.
		w1.applyRenderReceipt(renderReceipt{
			window:      w1,
			generation:  1,
			deviceEpoch: app.deviceEpoch,
			outcome:     renderPresented,
			metrics:     renderMetricsReceipt{measured: true, presentReturned: time.Now()},
		}, false)
		if w1.visualGen != 0 || !p.firstSubmit.IsZero() {
			t.Fatalf("closed w1 late receipt must neither advance visualGen (%d) nor lock firstSubmit (%v)",
				w1.visualGen, p.firstSubmit)
		}

		// w2 renders and presents normally without taking over w1's firstWindow slot
		// or blocking profile completion.
		w2.invalidate(w2.root)
		w2.produceFrame(true)
		waitForCond(t, "w2 presented normally", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w2.visualGen == 1 && !w2.visualStale
		})
		if !p.firstSubmit.IsZero() {
			t.Fatalf("w2 presentation must not overwrite closed firstWindow w1 semantics: firstSubmit=%v", p.firstSubmit)
		}

		app.Quit()
		waitForCond(t, "multi-window profile shutdown", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return app.profile == nil
		})
		if len(errs) != 0 {
			t.Fatalf("unexpected app errors: %v", errs)
		}

		info := readRunInfo(t, p.dir)
		for _, absent := range []string{"startup_ms", "startup_before_profile_ms", "startup_after_profile_ms"} {
			if _, ok := info[absent]; ok {
				t.Errorf("expected %s omitted when firstWindow w1 closed before present, got %q", absent, info[absent])
			}
		}
		_, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
		if len(rows) != 2 {
			t.Errorf("expected 2 frames.csv rows (w1 + w2), got %d", len(rows))
		}
	})

	t.Run("w2_presents_first_then_w1_locks_startup", func(t *testing.T) {
		dir := t.TempDir()
		p, err := startProfileSessionWithExecutor(dir, 0, false, "threaded")
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start

		backend := newFakeScriptedBackend()
		backend.surfaces[1] = newGatedSurface(nil)
		backend.surfaces[2] = newGatedSurface(nil)

		plat := newFakeThreadedPlatform()
		app := newApp(plat, nil)
		app.gpu = backend
		app.profile = p
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec

		pw1 := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		pw2 := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 2}}
		w1 := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element { return Div().Size(40) }))
		w2 := newWindowRuntime(app, "w2", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element { return Div().Size(60) }))
		app.windows = append(app.windows, w1, w2)
		app.profileWindow(w1)
		app.profileWindow(w2)
		w1.plat = pw1
		w2.plat = pw2
		exec.registerWindow(w1, pw1.Target())
		exec.registerWindow(w2, pw2.Target())

		// w2 presents first and must not lock firstSubmit before w1 presents.
		w2.invalidate(w2.root)
		w2.produceFrame(true)
		waitForCond(t, "w2 first present", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w2.visualGen == 1
		})
		if !p.firstSubmit.IsZero() {
			t.Fatalf("w2 early present locked firstSubmit = %v", p.firstSubmit)
		}

		time.Sleep(15 * time.Millisecond)
		w1.invalidate(w1.root)
		w1.produceFrame(true)
		waitForCond(t, "w1 first present", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w1.visualGen == 1 && !p.firstSubmit.IsZero()
		})

		app.Quit()
		waitForCond(t, "profile shutdown", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return app.profile == nil
		})

		info := readRunInfo(t, p.dir)
		if info["startup_ms"] == "" || info["startup_first_frame_ms"] == "" {
			t.Fatalf("expected w1 startup breakdown after w2 presented earlier: %v", info)
		}
		waitMS, err := strconv.ParseFloat(info["startup_first_frame_wait_ms"], 64)
		if err != nil || waitMS < 10.0 {
			t.Errorf("startup_first_frame_wait_ms = %q (err=%v), want >= 10ms", info["startup_first_frame_wait_ms"], err)
		}
	})
}
