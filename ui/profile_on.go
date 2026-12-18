//go:build ambi_metrics

package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"runtime/trace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Profiling sessions (AMBI_PROFILE, docs/adr/草案-性能测量与剖析.md, phase 1a).
// Run starts one when AMBI_PROFILE names a directory and stops it when the
// application quits. Each run writes a subdirectory:
//
//   - run.txt: the program, Go runtime settings and, at the end, startup and totals;
//   - frames.csv: one row per produceFrame of every window (frameColumns);
//   - views.csv: per built frame, one row per view type and per component
//     type that ran, by cause (viewColumns); with AMBI_PROFILE_WASTED, also
//     how many runs returned the previous output again (each Render and
//     Build then runs twice, so the times describe the first run only);
//   - images.csv: completed image decodes, including results discarded by the UI;
//   - metrics.csv: runtime/metrics once a second (sampleMetrics);
//   - heap.pprof and allocs.pprof, written when the application quits;
//   - slow-*.trace: with AMBI_PROFILE_SLOW, a flight recorder trace of
//     the seconds before a frame whose UI and rendering work reaches the threshold.
//
// Recording allocates nothing per frame or sample, so the allocation and GC
// figures describe the application. The flight recorder copies trace data
// to the Go heap: a run with AMBI_PROFILE_SLOW is for finding slow frames,
// not for allocation or GC figures.

const (
	profileSlowEnv   = "AMBI_PROFILE_SLOW"
	profileWastedEnv = "AMBI_PROFILE_WASTED"
)

const (
	slowTraceWindow   = 2 * time.Second // FlightRecorderConfig.MinAge
	slowTraceInterval = slowTraceWindow // between two traces
	maxSlowTraces     = 50
	profileFlushEvery = time.Second
)

var frameColumns = [...]string{
	"t_ms", "window", "gen", "kind", "committed", "discrete_flush", "frame_ms", "latency_ms", "glass_ms", "queue_ms", "no_feedback",
	"build_ms", "layout_ms", "summarize_ms", "paint_ms", "semantics_ms", "acquire_ms", "render_ms", "commit_ms", "other_ms",
	"alloc_bytes", "alloc_objects", "gc_cycle", "gc_pauses", "built", "reused", "restyled", "style_overlays",
	"derived_computes", "derived_cutoffs", "layout_computes", "gpu_image_uploads", "gpu_image_bytes", "gpu_image_cache_bytes", "idle_image_bytes",
	"input_continuous_ms", "input_discrete_ms", "input_continuous_glass_ms", "input_discrete_glass_ms",
	"input_events", "input_wait_ms", "input_fallbacks",
}

// viewColumns are views.csv's: t_ms and window join a row to its frame in
// frames.csv; kind is view or component; owner is a component's view; runs
// counts the Render or Build calls, wasted those that returned the previous
// output (AMBI_PROFILE_WASTED, else 0) and time_ms their total time.
var viewColumns = [...]string{
	"t_ms", "window", "gen", "kind", "type", "owner", "scope", "cause", "cause_id", "runs", "wasted", "time_ms",
}

// sampleMetrics are metrics.csv's columns after t_s. The GC pause
// histogram gives two: its count and the upper bound of its highest
// non-empty bucket.
var sampleMetrics = [...]string{
	"/gc/heap/allocs:bytes",
	"/gc/heap/allocs:objects",
	"/gc/heap/live:bytes",
	"/gc/heap/objects:objects",
	"/gc/heap/goal:bytes",
	"/gc/cycles/total:gc-cycles",
	"/cpu/classes/gc/total:cpu-seconds",
	"/cpu/classes/gc/mark/idle:cpu-seconds",
	"/cpu/classes/idle:cpu-seconds",
	"/cpu/classes/total:cpu-seconds",
	"/memory/classes/total:bytes",
	"/memory/classes/heap/released:bytes",
	"/sched/goroutines:goroutines",
	"/sched/pauses/total/gc:seconds",
}

// appProfile is the App's profiling session, nil when not profiling.
type appProfile struct{ profile *profileSession }

// processInitTime captures when package ui finishes package-level
// initialization (after dynamic loader, Go runtime, and ui's imports).
var processInitTime = time.Now()

type startupTimeline struct {
	uiInit        time.Time
	runEnter      time.Time
	platformStart time.Time
	platformEnd   time.Time
	fontEnd       time.Time
	ready         time.Time
	windowStart   time.Time
	windowEnd     time.Time
}

func noteRunEnter() startupTimeline {
	return startupTimeline{
		uiInit:   processInitTime,
		runEnter: time.Now(),
	}
}

func (s *startupTimeline) notePlatformStart() { s.platformStart = time.Now() }
func (s *startupTimeline) notePlatformEnd()   { s.platformEnd = time.Now() }
func (s *startupTimeline) noteFontEnd()       { s.fontEnd = time.Now() }

type firstFrameStartupMetrics struct {
	started time.Time
	valid   bool
	ui      time.Duration
	build   time.Duration
	layout  time.Duration
	paint   time.Duration
	acquire time.Duration
	render  time.Duration
}

func captureFirstFrameMetrics(started time.Time, m *frameMetrics) firstFrameStartupMetrics {
	if m == nil || !m.Produced {
		return firstFrameStartupMetrics{started: started}
	}
	return firstFrameStartupMetrics{
		started: started,
		valid:   true,
		ui:      max(m.FrameTime, 0),
		build:   max(m.Phases[phaseBuild], 0),
		layout:  max(m.Phases[phaseLayout], 0),
		paint:   max(m.Phases[phasePaint], 0),
		acquire: max(m.Phases[phaseAcquire], 0),
		render:  max(m.Phases[phaseRender], 0),
	}
}

// profileSession files are written by the UI thread (frames), the sampler
// goroutine (metrics) and slow-trace goroutines; stop runs on the UI thread
// after the others have finished.
type profileSession struct {
	dir   string
	start time.Time
	slow  time.Duration

	// All startup fields are accessed only on the UI thread.
	processStart      time.Time
	firstSubmit       time.Time
	firstWindow       string
	startup           startupTimeline
	firstFrameStart   time.Time
	firstFrameMetrics firstFrameStartupMetrics

	wasted bool // AMBI_PROFILE_WASTED

	mu         sync.Mutex // frames, framesFile, views, viewsFile and err
	frames     *bufio.Writer
	framesFile *os.File
	views      *bufio.Writer
	viewsFile  *os.File
	images     *bufio.Writer
	imagesFile *os.File
	err        error
	row        []byte // UI thread
	imageRow   []byte // UI thread
	viewRow    []byte // UI thread
	frameCount int

	metricsFile *os.File
	// sampleMu orders the sampler goroutine and stop over metricsOut,
	// samples and sampleRow; once sampleStopped is set they are stop's.
	sampleMu      sync.Mutex
	sampleStopped bool
	metricsOut    *bufio.Writer
	samples       []metrics.Sample
	sampleRow     []byte

	flight        *trace.FlightRecorder
	tracing       atomic.Bool // a slow-frame trace is being written
	lastTrace     time.Time   // UI thread
	traces        int         // UI thread
	tracesSkipped int         // UI thread

	// The shortest and longest display refresh interval the recorded frames
	// were produced for (UI thread); zero while unknown. run.txt reports
	// them for judging frame times against the refresh interval (D1171).
	refreshMin, refreshMax time.Duration

	wg sync.WaitGroup // slow-frame trace writers
}

// startProfile starts the session AMBI_PROFILE asks for. A failure is
// reported and leaves profiling off.
func (a *App) startProfile() {
	dir := os.Getenv(profileEnv)
	if dir == "" {
		return
	}
	var slow time.Duration
	if s := os.Getenv(profileSlowEnv); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			a.reportError(fmt.Errorf("ui: %s=%q is not a positive duration such as 12ms; slow-frame traces are off", profileSlowEnv, s))
		} else {
			slow = d
		}
	}
	execName := "inline"
	if a.executor != nil && a.executor.deferConfigure() {
		execName = "threaded"
	}
	p, err := startProfileSessionWithExecutor(dir, slow, os.Getenv(profileWastedEnv) == "1", execName)
	if err != nil {
		a.reportError(fmt.Errorf("ui: %s: %w", profileEnv, err))
		return
	}
	a.profile = p
	fmt.Fprintln(os.Stderr, "ambi: profiling to", p.dir)
}

// profileWindow records a new window's frames in the session.
func (a *App) profileWindow(w *windowRuntime) {
	if a.profile != nil {
		p := a.profile
		if p.firstWindow == "" {
			p.firstWindow = w.id
		}
		w.enableProfile(p)
	}
}

func (a *App) profileAttachStartup(s startupTimeline) {
	if a.profile != nil {
		a.profile.startup = s
	}
}

func (a *App) profileReady() {
	if a.profile != nil && a.profile.startup.ready.IsZero() {
		a.profile.startup.ready = time.Now()
	}
}

func (a *App) profileFirstWindowStart(w *windowRuntime) {
	if a.profile != nil && w != nil && w.id == a.profile.firstWindow && a.profile.startup.windowStart.IsZero() {
		a.profile.startup.windowStart = time.Now()
	}
}

func (a *App) profileFirstWindowEnd(w *windowRuntime) {
	if a.profile != nil && w != nil && w.id == a.profile.firstWindow && a.profile.startup.windowEnd.IsZero() {
		a.profile.startup.windowEnd = time.Now()
	}
}

func (w *windowRuntime) enableProfile(p *profileSession) {
	w.metricsState = metricsState{recorder: newMetricsRecorder(p)}
	if p.wasted {
		w.enableWasted()
	}
}

// profileFirstSubmit atomically records the first window's first valid
// presentation start, end, and frame metrics. A frame committed only for
// semantics or discarded before presentation is not a GPU submission.
func (w *windowRuntime) profileFirstSubmit(gen uint64, ff firstFrameStartupMetrics, presentReturned time.Time) {
	r := w.metricsState.recorder
	if r == nil || r.profile == nil {
		return
	}
	p := r.profile
	if w.id != p.firstWindow || !p.firstSubmit.IsZero() {
		return
	}
	if ff.started.IsZero() {
		if s := &w.metricsState; s.active != nil && (gen == 0 || s.active.Gen == gen) {
			ff = captureFirstFrameMetrics(s.started, s.active)
		} else if gen != 0 && s.lastPresentedGen == gen {
			ff = s.lastPresentedMetrics
		} else if gen == 0 && s.lastPresentedGen != 0 {
			ff = s.lastPresentedMetrics
		}
	}
	submitTime := time.Now()
	if !presentReturned.IsZero() && !presentReturned.Before(p.start) && (ff.started.IsZero() || !presentReturned.Before(ff.started)) {
		submitTime = presentReturned
	}
	p.firstFrameStart = ff.started
	p.firstSubmit = submitTime
	p.firstFrameMetrics = ff
}

// stopProfile ends the session when the application quits, before the
// windows close.
func (a *App) stopProfile() {
	p := a.profile
	if p == nil {
		return
	}
	a.profile = nil
	if err := p.stop(); err != nil {
		a.reportError(fmt.Errorf("ui: %s: %w", profileEnv, err))
	}
}

func (a *App) profileImageDecode(done imageCompletion, accepted bool) {
	p := a.profile
	if p == nil || done.duration <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.images == nil {
		return
	}
	row := appendMillis(p.imageRow[:0], time.Since(p.start))
	row = append(row, ',')
	row = appendMillis(row, done.duration)
	if accepted {
		row = append(row, ",1"...)
	} else {
		row = append(row, ",0"...)
	}
	if done.err != nil {
		row = append(row, ",1\n"...)
	} else {
		row = append(row, ",0\n"...)
	}
	p.imageRow = row
	if _, err := p.images.Write(row); err != nil && p.err == nil {
		p.err = err
	}
}

func newProfileSession(dir string, start time.Time, slow time.Duration) *profileSession {
	// The rows' buffers are allocated here, so that frames and samples
	// do not grow them.
	p := &profileSession{
		dir: dir, start: start, slow: slow,
		row: make([]byte, 0, 768), viewRow: make([]byte, 0, 512), sampleRow: make([]byte, 0, 512), imageRow: make([]byte, 0, 128),
	}
	p.samples = make([]metrics.Sample, len(sampleMetrics))
	for i, name := range sampleMetrics {
		p.samples[i].Name = name
	}
	metrics.Read(p.samples) // allocates the histogram, so samples do not
	return p
}

func startProfileSession(parent string, slow time.Duration, wasted bool) (*profileSession, error) {
	return startProfileSessionWithExecutor(parent, slow, wasted, "")
}

func startProfileSessionWithExecutor(parent string, slow time.Duration, wasted bool, executor string) (_ *profileSession, err error) {
	start := time.Now()
	name := fmt.Sprintf("%s-%s-%d", programName(), start.Format("20060102-150405"), os.Getpid())
	p := newProfileSession(filepath.Join(parent, name), start, slow)
	p.wasted = wasted
	p.processStart = anchorProcessStart(processStartTime(), processInitTime, start)
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			p.closeFiles()
		}
	}()
	if err := os.WriteFile(filepath.Join(p.dir, "run.txt"), runInfo(start, slow, wasted, executor), 0o644); err != nil {
		return nil, err
	}
	if p.framesFile, err = os.Create(filepath.Join(p.dir, "frames.csv")); err != nil {
		return nil, err
	}
	p.frames = bufio.NewWriterSize(p.framesFile, 64<<10)
	p.frames.WriteString(strings.Join(frameColumns[:], ",") + "\n")
	if p.viewsFile, err = os.Create(filepath.Join(p.dir, "views.csv")); err != nil {
		return nil, err
	}
	p.views = bufio.NewWriterSize(p.viewsFile, 64<<10)
	p.views.WriteString(strings.Join(viewColumns[:], ",") + "\n")
	if p.imagesFile, err = os.Create(filepath.Join(p.dir, "images.csv")); err != nil {
		return nil, err
	}
	p.images = bufio.NewWriterSize(p.imagesFile, 16<<10)
	p.images.WriteString("t_ms,decode_ms,accepted,failed\n")
	if p.metricsFile, err = os.Create(filepath.Join(p.dir, "metrics.csv")); err != nil {
		return nil, err
	}
	p.metricsOut = bufio.NewWriterSize(p.metricsFile, 16<<10)
	header := "t_s"
	for _, name := range sampleMetrics {
		if isHistogram(name) {
			header += "," + name + "[count]," + name + "[max]"
		} else {
			header += "," + name
		}
	}
	p.metricsOut.WriteString(header + "\n")
	if slow > 0 {
		p.flight = trace.NewFlightRecorder(trace.FlightRecorderConfig{MinAge: slowTraceWindow})
		if err := p.flight.Start(); err != nil {
			return nil, fmt.Errorf("slow-frame traces: %w", err)
		}
	}
	p.writeSample(start)
	go p.sample()
	return p, nil
}

func programName() string {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "ambi"
	}
	return name
}

// runInfo describes the run as key=value lines.
func runInfo(start time.Time, slow time.Duration, wasted bool, executor string) []byte {
	s := []metrics.Sample{{Name: "/gc/gogc:percent"}, {Name: "/gc/gomemlimit:bytes"}}
	metrics.Read(s)
	var b strings.Builder
	line := func(key string, value any) { fmt.Fprintf(&b, "%s=%v\n", key, value) }
	line("program", os.Args[0])
	line("args", strings.Join(os.Args[1:], " "))
	line("start", start.Format(time.RFC3339Nano))
	line("frame_scope", "handoff")
	if executor != "" {
		line("render_executor", executor)
	}
	line("go", runtime.Version())
	line("os", runtime.GOOS+"/"+runtime.GOARCH)
	line("gomaxprocs", runtime.GOMAXPROCS(0))
	line("gogc", s[0].Value.Uint64())
	line("gomemlimit", s[1].Value.Uint64())
	line("memprofilerate", runtime.MemProfileRate)
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" || setting.Key == "vcs.modified" || setting.Key == "-tags" {
				line(setting.Key, setting.Value)
			}
		}
	}
	if slow > 0 {
		line("slow", slow)
	}
	if wasted {
		line("wasted", 1)
	}
	return []byte(b.String())
}

func isHistogram(name string) bool { return strings.HasPrefix(name, "/sched/pauses/") }

// noteRefresh records the display refresh interval of a frame on the UI
// thread; zero, an unknown interval, is ignored.
func (p *profileSession) noteRefresh(interval time.Duration) {
	if interval <= 0 {
		return
	}
	if p.refreshMin == 0 || interval < p.refreshMin {
		p.refreshMin = interval
	}
	p.refreshMax = max(p.refreshMax, interval)
}

// writeFrame appends m's row to frames.csv on the UI thread.
func (p *profileSession) writeFrame(window string, m *frameMetrics, started time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frames == nil {
		return
	}
	b := appendMillis(p.row[:0], started.Sub(p.start))
	b = append(b, ',')
	b = append(b, window...)
	b = append(b, ',')
	b = strconv.AppendUint(b, m.Gen, 10)
	b = append(b, ',')
	b = append(b, m.kind()...)
	if m.Committed {
		b = append(b, ",1"...)
	} else {
		b = append(b, ",0"...)
	}
	if m.DiscreteFlush {
		b = append(b, ",1,"...)
	} else {
		b = append(b, ",0,"...)
	}
	b = appendMillis(b, m.FrameTime.Round(time.Microsecond))
	b = append(b, ',')
	if m.HasLatency {
		b = appendMillis(b, m.Latency)
	}
	b = append(b, ',')
	if m.HasGlassLatency {
		b = appendMillis(b, m.GlassLatency)
	}
	b = append(b, ',')
	if m.HasQueueLatency {
		b = appendMillis(b, m.QueueLatency)
	}
	if m.NoFeedback {
		b = append(b, ",1"...)
	} else {
		b = append(b, ",0"...)
	}
	// Round the UI phase boundaries independently of surface work.
	var elapsed, previous time.Duration
	for phase, d := range m.Phases {
		if framePhase(phase) == phaseAcquire || framePhase(phase) == phaseRender {
			b = append(b, ',')
			b = appendMillis(b, d.Round(time.Microsecond))
			continue
		}
		elapsed += d
		rounded := elapsed.Round(time.Microsecond)
		b = append(b, ',')
		b = appendMillis(b, rounded-previous)
		previous = rounded
	}
	for _, n := range [...]uint64{
		m.AllocBytes, m.AllocObjects, m.GCCycle, m.GCPauses, uint64(m.Built), uint64(m.Reused),
		uint64(m.Restyled), uint64(m.StyleOverlays),
		uint64(m.DerivedComputes), uint64(m.DerivedCutoffs),
		uint64(m.Computes), m.GPUImageUploads, m.GPUImageBytes, m.GPUImageCacheBytes, m.IdleImageBytes,
	} {
		b = append(b, ',')
		b = strconv.AppendUint(b, n, 10)
	}
	b = appendInputMetrics(b, &m.Input)
	b = append(b, '\n')
	p.row = b
	if _, err := p.frames.Write(b); err != nil && p.err == nil {
		p.err = err
	}
	p.frameCount++
	if p.flight != nil && m.FrameTime+m.Phases[phaseAcquire]+m.Phases[phaseRender] >= p.slow {
		p.captureSlow(window, m.Gen, started)
	}
}

// appendInputMetrics appends the input latency columns (D1166). Durations
// are empty when unknown; the counts are 0 for frames without input.
func appendInputMetrics(b []byte, in *inputMetrics) []byte {
	for _, d := range [...]struct {
		v   time.Duration
		has bool
	}{
		{in.Continuous, in.HasContinuous}, {in.Discrete, in.HasDiscrete},
		{in.ContinuousGlass, in.HasContinuousGlass}, {in.DiscreteGlass, in.HasDiscreteGlass},
	} {
		b = append(b, ',')
		if d.has {
			b = appendMillis(b, d.v)
		}
	}
	b = append(b, ',')
	b = strconv.AppendInt(b, int64(in.Events), 10)
	b = append(b, ',')
	if in.HasWait {
		b = appendMillis(b, in.Wait)
	}
	b = append(b, ',')
	return strconv.AppendInt(b, int64(in.Fallbacks), 10)
}

// writeViews appends a built frame's view and component runs to views.csv
// on the UI thread.
func (p *profileSession) writeViews(window string, runs []viewRuns, started time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.views == nil {
		return
	}
	for i := range runs {
		r := &runs[i]
		b := appendMillis(p.viewRow[:0], started.Sub(p.start))
		b = append(b, ',')
		b = appendCSV(b, window)
		b = append(b, ',')
		b = strconv.AppendUint(b, r.Gen, 10)
		if r.Component {
			b = append(b, ",component,"...)
		} else {
			b = append(b, ",view,"...)
		}
		for _, s := range [...]string{typeName(r.Type), typeName(r.Owner), r.Scope, r.Cause.String(), r.CauseID} {
			b = appendCSV(b, s)
			b = append(b, ',')
		}
		b = strconv.AppendInt(b, int64(r.Runs), 10)
		b = append(b, ',')
		b = strconv.AppendInt(b, int64(r.Wasted), 10)
		b = append(b, ',')
		b = appendMillis(b, r.Time)
		b = append(b, '\n')
		p.viewRow = b
		if _, err := p.views.Write(b); err != nil && p.err == nil {
			p.err = err
		}
	}
}

// appendCSV appends s as a CSV field, quoted when it holds a comma (as
// generic type names do), a quote or a line break.
func appendCSV(b []byte, s string) []byte {
	if !strings.ContainsAny(s, ",\"\n\r") {
		return append(b, s...)
	}
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			b = append(b, '"')
		}
		b = append(b, s[i])
	}
	return append(b, '"')
}

func appendMillis(b []byte, d time.Duration) []byte {
	return strconv.AppendFloat(b, float64(d)/float64(time.Millisecond), 'f', 3, 64)
}

// captureSlow writes the flight recorder's window in the background. At
// most one trace is written at a time, and traces are at least a window
// apart.
func (p *profileSession) captureSlow(window string, gen uint64, at time.Time) {
	if p.traces >= maxSlowTraces || (p.traces > 0 && at.Sub(p.lastTrace) < slowTraceInterval) || !p.tracing.CompareAndSwap(false, true) {
		p.tracesSkipped++
		return
	}
	p.traces++
	p.lastTrace = at
	path := filepath.Join(p.dir, fmt.Sprintf("slow-%03d-%s-gen%d.trace", p.traces, window, gen))
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer p.tracing.Store(false)
		if err := writeProfileFile(path, func(w io.Writer) error {
			_, err := p.flight.WriteTo(w)
			return err
		}); err != nil {
			p.fail(err)
		}
	}()
}

func (p *profileSession) fail(err error) {
	p.mu.Lock()
	if p.err == nil {
		p.err = err
	}
	p.mu.Unlock()
}

// sample writes metrics.csv once a second and flushes both files, so a
// killed process keeps all but the last second. It waits in time.Sleep
// rather than a select on a ticker and a done channel: a blocking select
// takes a sudog per case from the P's cache and allocates new ones when the
// cache is empty, which an idle window can count (D1178). stop writes the
// last sample itself and does not wait for this goroutine, which returns at
// its next wakeup.
func (p *profileSession) sample() {
	next := time.Now().Add(profileFlushEvery)
	for {
		time.Sleep(time.Until(next))
		p.sampleMu.Lock()
		if p.sampleStopped {
			p.sampleMu.Unlock()
			return
		}
		now := time.Now()
		p.writeSample(now)
		p.flush()
		p.sampleMu.Unlock()
		if next = next.Add(profileFlushEvery); !next.After(now) {
			next = now.Add(profileFlushEvery) // drop missed samples, as a ticker does
		}
	}
}

func (p *profileSession) writeSample(now time.Time) {
	metrics.Read(p.samples)
	b := strconv.AppendFloat(p.sampleRow[:0], now.Sub(p.start).Seconds(), 'f', 3, 64)
	for _, s := range p.samples {
		b = append(b, ',')
		switch s.Value.Kind() {
		case metrics.KindUint64:
			b = strconv.AppendUint(b, s.Value.Uint64(), 10)
		case metrics.KindFloat64:
			b = strconv.AppendFloat(b, s.Value.Float64(), 'f', 6, 64)
		case metrics.KindFloat64Histogram:
			h := s.Value.Float64Histogram()
			b = strconv.AppendUint(b, histogramCount(h), 10)
			b = append(b, ',')
			b = strconv.AppendFloat(b, histogramMax(h), 'g', 6, 64)
		}
	}
	b = append(b, '\n')
	p.sampleRow = b
	if _, err := p.metricsOut.Write(b); err != nil {
		p.fail(err)
	}
}

// histogramMax is the upper bound of the highest non-empty bucket, 0 for
// none.
func histogramMax(h *metrics.Float64Histogram) float64 {
	for i := len(h.Counts) - 1; i >= 0; i-- {
		if h.Counts[i] != 0 {
			return h.Buckets[i+1]
		}
	}
	return 0
}

func (p *profileSession) flush() {
	p.mu.Lock()
	p.flushLocked()
	p.mu.Unlock()
	if err := p.metricsOut.Flush(); err != nil {
		p.fail(err)
	}
}

// stop finishes the files and writes the heap profiles. Their in-use
// figures are the heap as of the last GC, while the application ran.
func (p *profileSession) stop() error {
	p.mu.Lock()
	frames := p.frameCount
	p.flushLocked()
	p.frames, p.views, p.images = nil, nil, nil // later frames and image decodes are not recorded
	p.mu.Unlock()
	p.sampleMu.Lock()
	p.sampleStopped = true
	p.writeSample(time.Now())
	p.sampleMu.Unlock()
	p.wg.Wait()
	if p.flight != nil {
		p.flight.Stop()
	}
	for _, name := range [...]string{"heap", "allocs"} {
		if err := writeProfileFile(filepath.Join(p.dir, name+".pprof"), func(w io.Writer) error {
			return pprof.Lookup(name).WriteTo(w, 0)
		}); err != nil {
			p.fail(err)
		}
	}
	if err := p.metricsOut.Flush(); err != nil {
		p.fail(err)
	}
	p.closeFiles()
	end := time.Now()
	info := fmt.Sprintf("end=%s\nduration=%s\nframes=%d\nslow_traces=%d\nslow_skipped=%d\n",
		end.Format(time.RFC3339Nano), end.Sub(p.start), frames, p.traces, p.tracesSkipped)
	if p.refreshMin > 0 {
		info += fmt.Sprintf("refresh_interval_ms=%.3f\nrefresh_interval_max_ms=%.3f\n",
			float64(p.refreshMin)/1e6, float64(p.refreshMax)/1e6)
	}
	if startup := appendStartupInfo(nil, p); len(startup) > 0 {
		info += string(startup)
	}
	f, err := os.OpenFile(filepath.Join(p.dir, "run.txt"), os.O_APPEND|os.O_WRONLY, 0)
	if err == nil {
		_, err = f.WriteString(info)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		p.fail(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func anchorProcessStart(created, initAnchor, sessionStart time.Time) time.Time {
	if created.IsZero() || created.After(sessionStart) {
		return time.Time{}
	}
	anchor := sessionStart
	if !initAnchor.IsZero() && !initAnchor.After(sessionStart) {
		anchor = initAnchor
	}
	ps := anchor.Add(created.Sub(anchor))
	if ps.After(sessionStart) {
		return time.Time{}
	}
	return ps
}

func clampTimelinePoints(floor, ceil time.Time, pts ...*time.Time) {
	for _, pt := range pts {
		if pt.IsZero() {
			continue
		}
		if !ceil.IsZero() && pt.After(ceil) {
			*pt = ceil
		}
		if !floor.IsZero() && pt.Before(floor) {
			*pt = floor
		}
		floor = *pt
	}
}

func appendStartupInfo(b []byte, p *profileSession) []byte {
	if p == nil || p.start.IsZero() {
		return b
	}
	start := p.start
	hasSubmit := !p.firstSubmit.IsZero() && !p.firstSubmit.Before(start)
	firstSubmit := time.Time{}
	if hasSubmit {
		firstSubmit = p.firstSubmit
	}
	processStart := time.Time{}
	if hasSubmit && !p.processStart.IsZero() && !p.processStart.After(start) {
		processStart = p.processStart
	}

	uiInit := p.startup.uiInit
	runEnter := p.startup.runEnter
	platStart := p.startup.platformStart
	platEnd := p.startup.platformEnd
	fontEnd := p.startup.fontEnd
	clampTimelinePoints(processStart, start, &uiInit, &runEnter, &platStart, &platEnd, &fontEnd)

	var ready, winStart, winEnd, firstFrameStart time.Time
	if hasSubmit {
		ready = p.startup.ready
		winStart = p.startup.windowStart
		winEnd = p.startup.windowEnd
		firstFrameStart = p.firstFrameStart
		clampTimelinePoints(start, firstSubmit, &ready, &winStart, &winEnd, &firstFrameStart)
	}

	writeLine := func(key string, d time.Duration) {
		b = append(b, key...)
		b = append(b, '=')
		b = appendMillis(b, d)
		b = append(b, '\n')
	}

	segments := [...]struct {
		key  string
		from time.Time
		to   time.Time
	}{
		{"startup_ms", processStart, firstSubmit},
		{"startup_before_profile_ms", processStart, start},
		{"startup_after_profile_ms", start, firstSubmit},
		{"startup_pre_go_ms", processStart, runEnter},
		{"startup_pre_ui_init_ms", processStart, uiInit},
		{"startup_ui_init_to_run_ms", uiInit, runEnter},
		{"startup_single_instance_ms", runEnter, platStart},
		{"startup_platform_ms", platStart, platEnd},
		{"startup_fonts_ms", platEnd, fontEnd},
		{"startup_app_ms", fontEnd, start},
		{"startup_platform_run_ms", start, ready},
		{"startup_setup_ms", ready, winStart},
		{"startup_window_ms", winStart, winEnd},
		{"startup_first_frame_wait_ms", winEnd, firstFrameStart},
		{"startup_first_frame_ms", firstFrameStart, firstSubmit},
	}
	for i := range segments {
		seg := &segments[i]
		if !seg.from.IsZero() && !seg.to.IsZero() {
			writeLine(seg.key, seg.to.Sub(seg.from))
		}
	}

	if hasSubmit && p.firstFrameMetrics.valid {
		ff := p.firstFrameMetrics
		for _, item := range [...]struct {
			key string
			d   time.Duration
		}{
			{"startup_first_frame_ui_ms", ff.ui},
			{"startup_first_frame_build_ms", ff.build},
			{"startup_first_frame_layout_ms", ff.layout},
			{"startup_first_frame_paint_ms", ff.paint},
			{"startup_first_frame_acquire_ms", ff.acquire},
			{"startup_first_frame_render_ms", ff.render},
		} {
			writeLine(item.key, item.d)
		}
	}
	return b
}

// flushLocked flushes frames.csv and views.csv; p.mu is held.
func (p *profileSession) flushLocked() {
	for _, w := range [...]*bufio.Writer{p.frames, p.views, p.images} {
		if w == nil {
			continue
		}
		if err := w.Flush(); err != nil && p.err == nil {
			p.err = err
		}
	}
}

func (p *profileSession) closeFiles() {
	for _, f := range []*os.File{p.framesFile, p.viewsFile, p.imagesFile, p.metricsFile} {
		if f == nil {
			continue
		}
		if err := f.Close(); err != nil {
			p.fail(err)
		}
	}
	p.framesFile, p.viewsFile, p.imagesFile, p.metricsFile = nil, nil, nil, nil
}

func writeProfileFile(path string, write func(io.Writer) error) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	err = write(w)
	return errors.Join(err, w.Flush(), f.Close())
}
