//go:build ambi_metrics

package core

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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	profileSlowEnv    = "AMBI_PROFILE_SLOW"
	profileWastedEnv  = "AMBI_PROFILE_WASTED"
	slowTraceWindow   = 2 * time.Second
	slowTraceInterval = slowTraceWindow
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

var viewColumns = [...]string{
	"t_ms", "window", "gen", "kind", "type", "owner", "scope", "cause", "cause_id", "runs", "wasted", "time_ms",
}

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

type appProfile struct {
	profile *profileSession
}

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

func shouldPreinitFontsForProfile() bool {
	return os.Getenv(profileEnv) != ""
}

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
		build:   max(m.Phases[metricPhaseBuild], 0),
		layout:  max(m.Phases[metricPhaseLayout], 0),
		paint:   max(m.Phases[metricPhasePaint], 0),
		acquire: max(m.Phases[metricPhaseAcquire], 0),
		render:  max(m.Phases[metricPhaseRender], 0),
	}
}

// profileSession writes AMBI_PROFILE artifacts with zero steady-state per-frame
// allocations. Lock order is strictly sampleMu -> mu.
type profileSession struct {
	dir   string
	start time.Time
	slow  time.Duration

	// UI thread exclusive startup timeline fields.
	processStart      time.Time
	firstSubmit       time.Time
	firstWindow       string
	startup           startupTimeline
	firstFrameStart   time.Time
	firstFrameMetrics firstFrameStartupMetrics

	// Guarded by mu.
	mu         sync.Mutex
	closed     bool
	frames     *bufio.Writer
	framesFile *os.File
	views      *bufio.Writer
	viewsFile  *os.File
	images     *bufio.Writer
	imagesFile *os.File
	err        error
	row        []byte
	frameCount int

	// Guarded by sampleMu (only nested lock order: sampleMu -> mu).
	sampleInterval time.Duration // immutable after creation
	sampleDone     chan struct{} // test synchronization signal only
	sampleMu       sync.Mutex
	sampleStopped  bool
	metricsFile    *os.File
	metricsOut     *bufio.Writer
	samples        []metrics.Sample
	sampleRow      []byte

	flight        *trace.FlightRecorder
	tracing       atomic.Bool
	lastTrace     time.Time
	traces        int
	tracesSkipped int

	refreshMin, refreshMax time.Duration

	wg       sync.WaitGroup
	stopOnce sync.Once
	stopErr  error
}

func (a *App) startProfile() {
	if a == nil {
		return
	}
	dir := os.Getenv(profileEnv)
	if dir == "" {
		return
	}
	var slow time.Duration
	if s := os.Getenv(profileSlowEnv); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			a.recordAppError(fmt.Errorf("core: %s=%q is not a positive duration such as 12ms; slow-frame traces are off", profileSlowEnv, s))
		} else {
			slow = d
		}
	}
	if os.Getenv(profileWastedEnv) == "1" {
		a.recordAppError(fmt.Errorf("core: %s=1 is not supported in this build; continuing without wasted-run tracking", profileWastedEnv))
	}
	execMode := "inline"
	if h := a.host.Load(); h != nil && h.executor().isThreadedActive() {
		execMode = "threaded"
	}
	p, err := startProfileSessionWithInterval(dir, slow, profileFlushEvery, execMode)
	if err != nil {
		a.recordAppError(fmt.Errorf("core: %s: %w", profileEnv, err))
		return
	}
	a.appProfile.profile = p
	_, _ = fmt.Fprintln(a.stderrWriter(), "ambi: profiling to", p.dir)
}

func (a *App) profileAttachStartup(s startupTimeline) {
	if a != nil && a.appProfile.profile != nil {
		a.appProfile.profile.startup = s
	}
}

func (a *App) profileReady() {
	if a != nil && a.appProfile.profile != nil && a.appProfile.profile.startup.ready.IsZero() {
		a.appProfile.profile.startup.ready = time.Now()
	}
}

func (a *App) profileWindowOpenStart() time.Time {
	if a != nil && a.appProfile.profile != nil {
		return time.Now()
	}
	return time.Time{}
}

func (a *App) profileAttachWindow(w *Window, winStart time.Time) {
	if a == nil || w == nil || a.appProfile.profile == nil {
		return
	}
	p := a.appProfile.profile
	wid := "w" + strconv.FormatUint(w.id, 10)
	w.metrics.bindRecorder(newMetricsRecorder(p), wid)
	if p.firstWindow == "" {
		p.firstWindow = wid
		p.startup.windowStart = winStart
		p.startup.windowEnd = time.Now()
	}
}

func (w *Window) profileFirstSubmitReceipt(rec renderMetricsReceipt) {
	if w == nil {
		return
	}
	r := w.metrics.recorder
	if r == nil || r.profile == nil {
		return
	}
	p := r.profile
	wid := w.metricWindowID()
	if wid != p.firstWindow || !p.firstSubmit.IsZero() {
		return
	}
	var ff firstFrameStartupMetrics
	s := &w.metrics
	gen := rec.frameGen
	subID := rec.submitID
	if s.cur.active != nil &&
		s.cur.inlinePresented &&
		(subID == 0 || s.cur.inlineSubmit.submitID == subID) &&
		(gen == 0 || s.cur.active.Gen == gen) {
		ff = captureFirstFrameMetrics(s.cur.rawStarted, s.cur.active)
	} else if gen != 0 && s.lastPresentedGen == gen {
		ff = s.lastPresentedMetrics
	} else if gen == 0 && s.lastPresentedGen != 0 {
		ff = s.lastPresentedMetrics
	}
	submitTime := time.Now()
	if !rec.presentReturned.IsZero() && !rec.presentReturned.Before(p.start) && (ff.started.IsZero() || !rec.presentReturned.Before(ff.started)) {
		submitTime = rec.presentReturned
	}
	p.firstFrameStart = ff.started
	p.firstSubmit = submitTime
	p.firstFrameMetrics = ff
}

// stopProfile detaches any remaining live windows from the session before
// closing session file handles, then finalizes the session.
func (a *App) stopProfile() {
	if a == nil {
		return
	}
	p := a.appProfile.profile
	if p == nil {
		return
	}
	a.appProfile.profile = nil
	for _, w := range a.windows {
		if w != nil {
			w.metricDetachProfile(p)
		}
	}
	if err := p.stop(); err != nil {
		if a.isAlive() {
			a.recordAppError(fmt.Errorf("core: %s: %w", profileEnv, err))
		} else {
			_, _ = fmt.Fprintf(a.stderrWriter(), "ambi: core: %s: %v\n", profileEnv, err)
		}
	}
}

func newProfileSession(dir string, start time.Time, slow, interval time.Duration) *profileSession {
	if interval <= 0 {
		interval = profileFlushEvery
	}
	p := &profileSession{
		dir:            dir,
		start:          start,
		slow:           slow,
		sampleInterval: interval,
		sampleDone:     make(chan struct{}),
		row:            make([]byte, 0, 768),
		sampleRow:      make([]byte, 0, 512),
	}
	p.samples = make([]metrics.Sample, len(sampleMetrics))
	for i, name := range sampleMetrics {
		p.samples[i].Name = name
	}
	metrics.Read(p.samples) // pre-allocate histogram backing slice once
	return p
}

func startProfileSessionWithInterval(parent string, slow, interval time.Duration, executor string) (_ *profileSession, err error) {
	start := time.Now()
	name := fmt.Sprintf("%s-%s-%d", programName(), start.Format("20060102-150405"), os.Getpid())
	p := newProfileSession(filepath.Join(parent, name), start, slow, interval)
	p.processStart = anchorProcessStart(processStartTime(), processInitTime, start)
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			p.mu.Lock()
			p.closed = true
			p.closeFilesLocked()
			p.mu.Unlock()
			p.closeMetricsFile()
		}
	}()
	if err := os.WriteFile(filepath.Join(p.dir, "run.txt"), runInfo(start, slow, executor), 0o644); err != nil {
		return nil, err
	}
	if p.framesFile, err = os.Create(filepath.Join(p.dir, "frames.csv")); err != nil {
		return nil, err
	}
	p.frames = bufio.NewWriterSize(p.framesFile, 64<<10)
	_, _ = p.frames.WriteString(strings.Join(frameColumns[:], ",") + "\n")
	if p.viewsFile, err = os.Create(filepath.Join(p.dir, "views.csv")); err != nil {
		return nil, err
	}
	p.views = bufio.NewWriterSize(p.viewsFile, 64<<10)
	_, _ = p.views.WriteString(strings.Join(viewColumns[:], ",") + "\n")
	if p.imagesFile, err = os.Create(filepath.Join(p.dir, "images.csv")); err != nil {
		return nil, err
	}
	p.images = bufio.NewWriterSize(p.imagesFile, 16<<10)
	_, _ = p.images.WriteString("t_ms,decode_ms,accepted,failed\n")
	if p.metricsFile, err = os.Create(filepath.Join(p.dir, "metrics.csv")); err != nil {
		return nil, err
	}
	p.metricsOut = bufio.NewWriterSize(p.metricsFile, 16<<10)
	var header strings.Builder
	header.WriteString("t_s")
	for _, metricName := range sampleMetrics {
		if isHistogram(metricName) {
			header.WriteString("," + metricName + "[count]," + metricName + "[max]")
		} else {
			header.WriteString("," + metricName)
		}
	}
	header.WriteByte('\n')
	_, _ = p.metricsOut.WriteString(header.String())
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

func runInfo(start time.Time, slow time.Duration, executor string) []byte {
	if executor == "" {
		executor = "inline"
	}
	s := []metrics.Sample{{Name: "/gc/gogc:percent"}, {Name: "/gc/gomemlimit:bytes"}}
	metrics.Read(s)
	var b strings.Builder
	line := func(key string, value any) { fmt.Fprintf(&b, "%s=%v\n", key, value) }
	line("program", os.Args[0])
	line("args", strings.Join(os.Args[1:], " "))
	line("start", start.Format(time.RFC3339Nano))
	line("frame_scope", "handoff")
	line("render_executor", executor)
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
	return []byte(b.String())
}

func isHistogram(name string) bool { return strings.HasPrefix(name, "/sched/pauses/") }

func (p *profileSession) noteRefresh(interval time.Duration) {
	if interval <= 0 {
		return
	}
	if p.refreshMin == 0 || interval < p.refreshMin {
		p.refreshMin = interval
	}
	p.refreshMax = max(p.refreshMax, interval)
}

// writeFrame appends m's 42-column row to frames.csv on the UI thread with 0 allocs/op.
func (p *profileSession) writeFrame(window string, m *frameMetrics, started time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.frames == nil {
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
	// Round UI phase boundaries independently of GPU acquire/render work.
	var elapsed, previous time.Duration
	for phase, d := range m.Phases {
		if metricPhase(phase) == metricPhaseAcquire || metricPhase(phase) == metricPhaseRender {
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
	if p.flight != nil && m.FrameTime+m.Phases[metricPhaseAcquire]+m.Phases[metricPhaseRender] >= p.slow {
		p.captureSlow(window, m.Gen, started)
	}
}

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

func appendMillis(b []byte, d time.Duration) []byte {
	return strconv.AppendFloat(b, float64(d)/float64(time.Millisecond), 'f', 3, 64)
}

func (p *profileSession) captureSlow(window string, gen uint64, at time.Time) {
	if p.traces >= maxSlowTraces || (p.traces > 0 && at.Sub(p.lastTrace) < slowTraceInterval) || !p.tracing.CompareAndSwap(false, true) {
		p.tracesSkipped++
		return
	}
	p.traces++
	p.lastTrace = at
	path := filepath.Join(p.dir, fmt.Sprintf("slow-%03d-%s-gen%d.trace", p.traces, window, gen))
	p.wg.Go(func() {
		defer p.tracing.Store(false)
		if err := writeProfileFile(path, func(w io.Writer) error {
			_, err := p.flight.WriteTo(w)
			return err
		}); err != nil {
			p.fail(err)
		}
	})
}

func (p *profileSession) fail(err error) {
	p.mu.Lock()
	if p.err == nil {
		p.err = err
	}
	p.mu.Unlock()
}

// sample writes metrics.csv periodically using time.Sleep (no blocking select
// or ticker channel, preserving zero-allocation steady-state idle windows per D1178).
func (p *profileSession) sample() {
	defer close(p.sampleDone)
	interval := p.sampleInterval
	next := time.Now().Add(interval)
	for {
		time.Sleep(time.Until(next))
		p.sampleMu.Lock()
		if p.sampleStopped {
			p.sampleMu.Unlock()
			return
		}
		now := time.Now()
		p.writeSample(now)
		p.flushLockedUnderSampleMu()
		p.sampleMu.Unlock()
		if next = next.Add(interval); !next.After(now) {
			next = now.Add(interval)
		}
	}
}

func (p *profileSession) writeSample(now time.Time) {
	if p.metricsOut == nil {
		return
	}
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
		case metrics.KindBad:
		}
	}
	b = append(b, '\n')
	p.sampleRow = b
	if _, err := p.metricsOut.Write(b); err != nil {
		p.fail(err)
	}
}

func histogramMax(h *metrics.Float64Histogram) float64 {
	for i, c := range slices.Backward(h.Counts) {
		if c != 0 {
			return h.Buckets[i+1]
		}
	}
	return 0
}

func (p *profileSession) flushLockedUnderSampleMu() {
	p.mu.Lock()
	if !p.closed {
		p.flushLocked()
	}
	p.mu.Unlock()
	if p.metricsOut != nil {
		if err := p.metricsOut.Flush(); err != nil {
			p.fail(err)
		}
	}
}

func (p *profileSession) flush() {
	p.sampleMu.Lock()
	if !p.sampleStopped {
		p.flushLockedUnderSampleMu()
	} else {
		p.mu.Lock()
		if !p.closed {
			p.flushLocked()
		}
		p.mu.Unlock()
	}
	p.sampleMu.Unlock()
}

// stop finalizes the profiling session idempotently under stopOnce.
func (p *profileSession) stop() error {
	p.stopOnce.Do(func() {
		// Step 1: stop sampler under sampleMu and take the final metrics sample.
		p.sampleMu.Lock()
		p.sampleStopped = true
		p.writeSample(time.Now())
		if p.metricsOut != nil {
			if err := p.metricsOut.Flush(); err != nil {
				p.fail(err)
			}
		}
		p.closeMetricsFile()
		p.sampleMu.Unlock()

		// Step 2: wait for any in-flight slow-frame trace writers, then stop flight recorder.
		p.wg.Wait()
		if p.flight != nil {
			p.flight.Stop()
		}

		// Step 3: under mu, flush CSV writers, mark closed, and close handles.
		p.mu.Lock()
		frames := p.frameCount
		traces, tracesSkipped := p.traces, p.tracesSkipped
		p.flushLocked()
		p.closed = true
		p.frames, p.views, p.images = nil, nil, nil
		p.closeFilesLocked()
		p.mu.Unlock()

		// Step 4: write heap/allocs pprof and append run.txt totals/startup.
		for _, name := range [...]string{"heap", "allocs"} {
			if err := writeProfileFile(filepath.Join(p.dir, name+".pprof"), func(w io.Writer) error {
				return pprof.Lookup(name).WriteTo(w, 0)
			}); err != nil {
				p.fail(err)
			}
		}
		end := time.Now()
		info := fmt.Sprintf("end=%s\nduration=%s\nframes=%d\nslow_traces=%d\nslow_skipped=%d\n",
			end.Format(time.RFC3339Nano), end.Sub(p.start), frames, traces, tracesSkipped)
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
		p.stopErr = p.err
		p.mu.Unlock()
	})
	return p.stopErr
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

func (p *profileSession) closeFilesLocked() {
	for _, f := range [...]*os.File{p.framesFile, p.viewsFile, p.imagesFile} {
		if f == nil {
			continue
		}
		if err := f.Close(); err != nil && p.err == nil {
			p.err = err
		}
	}
	p.framesFile, p.viewsFile, p.imagesFile = nil, nil, nil
}

func (p *profileSession) closeMetricsFile() {
	p.metricsOut = nil
	if p.metricsFile != nil {
		if err := p.metricsFile.Close(); err != nil {
			p.fail(err)
		}
		p.metricsFile = nil
	}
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
