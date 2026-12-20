// Command idlecheck opens one static real window, waits until it settles and
// checks that the following idle window (10 s by default) has no frame,
// framework wakeup, Go heap allocation or GC cycle. It implements item 3 of
// stage 1c in the performance measurement draft and must be built with
// -tags ambi_metrics.
//
// Each run probes one render executor and prints one report. Exit codes
// (D2082, D2089):
//
//	0: pass
//	1: idle activity, runtime error, timeout, or a negative control result
//	2: environment unavailable, window occluded, or activity that coincided
//	   with external events (input, focus, resize, ...)
//
// The e2e test TestIdleWindowZeroFrameAndZeroAlloc runs it once per executor
// plus one redraw negative control, owns the timeouts, and reruns an
// external-interference result once.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

const (
	exitPass      = 0
	exitFail      = 1
	exitAttention = 2

	queryTimeout = 2 * time.Second
	quitGrace    = 3 * time.Second
	settlePoll   = 50 * time.Millisecond
)

type config struct {
	executor            string
	duration            time.Duration
	settle              time.Duration
	settleTimeout       time.Duration
	fault               string
	cpuWarnPer10s       time.Duration
	threadCPUWarnPer10s time.Duration
	threadCswWarnPer10s uint64
	jsonOut             bool
	allocStacks         bool
}

type cpuReport struct {
	Available       bool    `json:"available"`
	UserMS          float64 `json:"user_ms"`
	SysMS           float64 `json:"sys_ms"`
	TotalMS         float64 `json:"total_ms"`
	WarnThresholdMS float64 `json:"warn_threshold_ms"`
	Warn            bool    `json:"warn"`
}

type report struct {
	Status            string                     `json:"status"`
	ExitCode          int                        `json:"exit_code"`
	Reason            string                     `json:"reason"`
	Detail            string                     `json:"detail,omitempty"`
	ExecutorRequested string                     `json:"executor_requested"`
	ExecutorActual    string                     `json:"executor_actual,omitempty"`
	Fault             string                     `json:"fault"`
	SettleMS          float64                    `json:"settle_ms"`
	MeasureTargetMS   float64                    `json:"measure_target_ms"`
	Start             uibridge.IdleProbeSnapshot `json:"start_snapshot"`
	End               uibridge.IdleProbeSnapshot `json:"end_snapshot"`
	Delta             uibridge.IdleProbeDelta    `json:"delta"`
	CPU               cpuReport                  `json:"cpu"`
	OSMetrics         osMetricsReport            `json:"os_metrics"`
	FinalState        uibridge.IdleProbeAppState `json:"final_state"`
	AllocStacks       []allocStack               `json:"alloc_stacks,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return exitPass
	}
	if err != nil {
		fmt.Fprintf(stderr, "idlecheck: %v\n", err)
		return exitFail
	}
	if cfg.allocStacks {
		runtime.MemProfileRate = 0
	}
	rep := probe(cfg)
	writeReport(stdout, rep, cfg.jsonOut)
	return rep.ExitCode
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("idlecheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfg config
	fs.StringVar(&cfg.executor, "executor", "inline", "render executor: inline or threaded")
	fs.DurationVar(&cfg.duration, "duration", 10*time.Second, "idle measurement window")
	fs.DurationVar(&cfg.settle, "settle", 500*time.Millisecond, "quiet time required before the window starts")
	fs.DurationVar(&cfg.settleTimeout, "settle-timeout", 15*time.Second, "limit for the first present plus settling")
	fs.StringVar(&cfg.fault, "fault", "none", "negative control: none, redraw or alloc")
	fs.DurationVar(&cfg.cpuWarnPer10s, "cpu-warn", 50*time.Millisecond, "process CPU per 10 s above which the report warns")
	fs.DurationVar(&cfg.threadCPUWarnPer10s, "thread-cpu-warn", 10*time.Millisecond, "pinned UI/render thread CPU per 10 s above which the report warns")
	fs.Uint64Var(&cfg.threadCswWarnPer10s, "thread-csw-warn", 20, "pinned UI/render thread context switches per 10 s above which the report warns")
	fs.BoolVar(&cfg.jsonOut, "json", false, "print the report as JSON")
	fs.BoolVar(&cfg.allocStacks, "alloc-stacks", false, "report the call stacks that allocated during the window")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	switch {
	case fs.NArg() != 0:
		return cfg, fmt.Errorf("unexpected arguments %q", fs.Args())
	case cfg.executor != "inline" && cfg.executor != "threaded":
		return cfg, fmt.Errorf("invalid -executor %q (want inline or threaded)", cfg.executor)
	case cfg.fault != "none" && cfg.fault != "redraw" && cfg.fault != "alloc":
		return cfg, fmt.Errorf("invalid -fault %q (want none, redraw or alloc)", cfg.fault)
	case cfg.duration <= 0 || cfg.settle <= 0 || cfg.settleTimeout <= 0 || cfg.cpuWarnPer10s <= 0 || cfg.threadCPUWarnPer10s <= 0:
		return cfg, errors.New("durations must be positive")
	}
	return cfg, nil
}

type staticIdleView struct{}

func (*staticIdleView) Render(*ui.Cx) ui.Element {
	return ui.Div().
		WidthFull().
		HeightFull().
		Background(ui.RGB(0xF6F7F9)).
		Padding(24).
		Child(
			ui.Text("ambi idle window probe").
				FontSize(16).
				TextColor(ui.RGB(0x1E242B)),
		)
}

func probe(cfg config) report {
	if !uibridge.IdleProbeAvailable() {
		return newReport(cfg, exitAttention, "env_unavailable", "idlecheck must be built with -tags ambi_metrics")
	}
	if p := os.Getenv("AMBI_WGPU_LIB"); p != "" {
		if _, err := os.Stat(p); err != nil {
			return newReport(cfg, exitFail, "invalid_config", fmt.Sprintf("AMBI_WGPU_LIB=%q: %v", p, err))
		}
	}
	renderThread := "0"
	if cfg.executor == "threaded" {
		renderThread = "1"
	}
	_ = os.Setenv("AMBI_RENDER_THREAD", renderThread)
	_ = os.Setenv("AMBI_GPU_ERROR_DIALOG", "0")
	// The profile sampler, presentation probe, and agent server would wake the app.
	_ = os.Unsetenv("AMBI_PROFILE")
	_ = os.Unsetenv("AMBI_PRESENT_PROBE")
	_ = os.Unsetenv("AMBI_AGENT")

	_ = uibridge.IdleProbeSetActive(true)
	defer func() { _ = uibridge.IdleProbeSetActive(false) }()
	firstPresent := make(chan struct{}, 1)
	_ = uibridge.IdleProbeOnFirstPresent(func() {
		select {
		case firstPresent <- struct{}{}:
		default:
		}
	})

	var (
		errMu   sync.Mutex
		firstEr error
	)
	startupErr := func() error {
		errMu.Lock()
		defer errMu.Unlock()
		return firstEr
	}
	appReady := make(chan *ui.App, 1)
	runDone := make(chan error, 1)
	result := make(chan report, 1)
	go func() { result <- measure(cfg, appReady, firstPresent, runDone, startupErr) }()

	runErr := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OnError(func(err error) {
			errMu.Lock()
			if firstEr == nil {
				firstEr = err
			}
			errMu.Unlock()
		})
		app.OpenWindow(ui.WindowOptions{Title: "ambi idle check", Width: 640, Height: 480}, &staticIdleView{})
		appReady <- app
	})
	runDone <- runErr
	return <-result
}

// measure waits for the first present and a settled, quiet app, then
// measures the idle window. ui.Run owns the main goroutine meanwhile.
func measure(cfg config, appReady <-chan *ui.App, firstPresent <-chan struct{}, runDone <-chan error, startupErr func() error) report {
	// Warm OS sampling and OS sleep before measuring so lazy dynamic library
	// lookups or diagnostic buffers never allocate inside the idle window.
	var sampler osSampler
	sampler.warm()
	defer sampler.close()
	osSleep(time.Millisecond)

	deadline := time.Now().Add(cfg.settleTimeout)
	timer := time.NewTimer(cfg.settleTimeout)
	defer timer.Stop()

	var app *ui.App
	select {
	case app = <-appReady:
	case err := <-runDone:
		return exitedEarly(cfg, false, err, startupErr())
	case <-timer.C:
		return newReport(cfg, exitFail, "startup_timeout", "ui.Run setup did not run")
	}
	quit := func() {
		app.Post(app.Quit)
		select {
		case <-runDone:
		case <-time.After(quitGrace):
		}
	}

	select {
	case <-firstPresent:
	case err := <-runDone:
		return exitedEarly(cfg, false, err, startupErr())
	case <-timer.C:
		st, _ := queryState(app, queryTimeout)
		quit()
		return firstPresentTimeout(cfg, st, startupErr())
	}

	// wait blocks on the timer for d; ok is false if ui.Run returned first.
	var runErr error
	wait := func(d time.Duration) (ok bool) {
		timer.Reset(d)
		select {
		case <-timer.C:
			return true
		case runErr = <-runDone:
			timer.Stop()
			return false
		}
	}
	// pause is wait without a Go timer, for the quiet periods. A channel
	// timer enters the runtime's per-P timer heap only when a receiver
	// blocks on it, after the snapshot that opens the period; growing a
	// heap that has never been as large allocated 16 B inside the window
	// (FOLLOWUPS item 17(g), D3540). osSleep blocks the thread in the OS
	// instead. pause notices ui.Run returning only after the sleep.
	pause := func(d time.Duration) (ok bool) {
		osSleep(d)
		select {
		case runErr = <-runDone:
			return false
		default:
			return true
		}
	}

	// Settle: the app reports itself settled and the counters, read before
	// and after cfg.settle, did not move.
	var (
		last           uibridge.IdleProbeAppState
		lastExtEvents  uint64
		lastExtEventAt time.Time
	)
	noteExternal := func(s uibridge.IdleProbeSnapshot) {
		if s.ExternalEvents != lastExtEvents {
			lastExtEvents = s.ExternalEvents
			lastExtEventAt = time.Now()
		}
	}
	if s, err := uibridge.IdleProbeSnapshotNow(); err == nil {
		lastExtEvents = s.ExternalEvents
	}
	for {
		if time.Until(deadline) <= cfg.settle {
			quit()
			return settleFailure(cfg, last, lastExtEventAt)
		}
		st, err := queryState(app, min(queryTimeout, time.Until(deadline)))
		if err != nil {
			select {
			case runErr = <-runDone:
				return exitedEarly(cfg, true, runErr, startupErr())
			default:
			}
			quit()
			return newReport(cfg, exitFail, "query_state_failed", err.Error())
		}
		last = st
		noteExternal(st.Snapshot)
		if st.LastError != "" {
			quit()
			rep := newReport(cfg, exitFail, "runtime_error", st.LastError)
			rep.FinalState = st
			return rep
		}
		if !st.Settled {
			if !wait(settlePoll) {
				return exitedEarly(cfg, true, runErr, startupErr())
			}
			continue
		}
		base, _ := uibridge.IdleProbeSnapshotNow()
		if !pause(cfg.settle) {
			return exitedEarly(cfg, true, runErr, startupErr())
		}
		candidate, _ := uibridge.IdleProbeSnapshotNow()
		noteExternal(candidate)
		if candidate.CountersEqual(base) {
			break
		}
	}

	// Measure from a third reading. Until the end snapshot this goroutine
	// only reads the CPU time and sleeps in the OS (see pause). The quiet
	// check above blocks the same way, so a runtime M that sysmon needs
	// when it hands off this P would have been created there and moved
	// the counters.
	first := cfg.duration
	inject := min(200*time.Millisecond, cfg.duration/4)
	if cfg.fault != "none" {
		first = inject
	}
	// Sample OS-level process and pinned-thread counters strictly outside the
	// idle snapshot boundaries so the window itself stays zero-allocation.
	// Warm bound thread queries and take osStart before rec.begin(), pause
	// profiling via rec.stop() before osEnd, and run rec.end() (which invokes
	// runtime.GC) only after osEnd so out-of-window SyscallN allocations never
	// appear in alloc_stacks and GC never inflates osEnd.
	sampler.bindThreads(last.UIThreadID, last.RenderThreadID)
	_ = sampler.sample()
	osStart := sampler.sample()
	var rec *allocRecorder
	if cfg.allocStacks {
		rec = &allocRecorder{}
		rec.begin()
	}
	start, _ := uibridge.IdleProbeSnapshotNow()
	ok := pause(first)
	if ok && cfg.fault != "none" {
		if cfg.fault == "alloc" {
			allocSink = new([2]uint64)
			runtime.KeepAlive(allocSink)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
			err := uibridge.IdleProbeTriggerRedraw(ctx, app)
			cancel()
			if err != nil {
				quit()
				return newReport(cfg, exitFail, "fault_injection_failed", err.Error())
			}
		}
		ok = pause(cfg.duration - inject)
	}
	end, _ := uibridge.IdleProbeSnapshotNow()
	if rec != nil {
		rec.stop()
	}
	osEnd := sampler.sample()
	windowNano := end.TimestampNano - start.TimestampNano
	cpu := computeCPUReport(cfg, windowNano,
		osEnd.process.userCPU-osStart.process.userCPU,
		osEnd.process.sysCPU-osStart.process.sysCPU,
		osStart.process.cpuAvailable && osEnd.process.cpuAvailable)
	osMetrics := computeOSMetricsReport(cfg, windowNano, osStart, osEnd)
	var stacks []allocStack
	if rec != nil {
		stacks = rec.end()
	}
	rep := measured(cfg, app, quit, ok, runErr, startupErr, start, end, cpu, osMetrics)
	rep.AllocStacks = stacks
	return rep
}

// allocSink keeps the -fault=alloc allocation on the heap: one 16 B object,
// the size of the residual in FOLLOWUPS item 17(g).
var allocSink *[2]uint64

// measured classifies the window once the end readings are taken.
func measured(cfg config, app *ui.App, quit func(), ok bool, runErr error, startupErr func() error,
	start, end uibridge.IdleProbeSnapshot, cpu cpuReport, osMetrics osMetricsReport) report {
	if !ok {
		rep := exitedEarly(cfg, true, runErr, startupErr())
		if rep.Reason == "unexpected_exit" {
			if d := uibridge.DiffIdleProbeSnapshots(start, end); d.ExternalEvents > 0 {
				rep = newReport(cfg, exitAttention, "external_interference",
					"the app quit during the window after external events: "+d.ExternalEventNames)
			}
		}
		rep.Start, rep.End, rep.Delta, rep.CPU, rep.OSMetrics = start, end, uibridge.DiffIdleProbeSnapshots(start, end), cpu, osMetrics
		return rep
	}

	final, err := queryState(app, queryTimeout)
	quit()
	if err != nil {
		rep := newReport(cfg, exitFail, "final_query_failed", err.Error())
		rep.Start, rep.End, rep.Delta, rep.CPU, rep.OSMetrics = start, end, uibridge.DiffIdleProbeSnapshots(start, end), cpu, osMetrics
		return rep
	}
	return evaluate(cfg, start, end, final, cpu, osMetrics)
}

func queryState(app *ui.App, timeout time.Duration) (uibridge.IdleProbeAppState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return uibridge.IdleProbeQueryAppState(ctx, app)
}

// evaluate classifies a completed window. Runtime errors win over every
// other outcome; external events only matter when activity was observed.
func evaluate(cfg config, start, end uibridge.IdleProbeSnapshot, final uibridge.IdleProbeAppState, cpu cpuReport, osMetrics osMetricsReport) report {
	d := uibridge.DiffIdleProbeSnapshots(start, end)
	rep := newReport(cfg, exitPass, "ok", "")
	rep.ExecutorActual = final.ExecutorMode
	rep.Start, rep.End, rep.Delta, rep.CPU, rep.OSMetrics, rep.FinalState = start, end, d, cpu, osMetrics, final

	set := func(code int, reason, detail string) report {
		rep.ExitCode, rep.Status, rep.Reason, rep.Detail = code, statusFor(code), reason, detail
		return rep
	}
	switch {
	case d.RuntimeErrors > 0 || final.LastError != "":
		detail := final.LastError
		if detail == "" {
			detail = fmt.Sprintf("%d runtime error(s) during the window", d.RuntimeErrors)
		}
		return set(exitFail, "runtime_error", detail)
	case final.AnyOccluded:
		return set(exitAttention, "external_interference", "the window was occluded at the end of the window")
	case final.WindowCount == 0 || final.AnyHidden:
		if d.ExternalEvents > 0 {
			return set(exitAttention, "external_interference", "the window was closed or hidden after external events: "+d.ExternalEventNames)
		}
		return set(exitFail, "unexpected_window_state",
			fmt.Sprintf("windows=%d hidden=%v without external events", final.WindowCount, final.AnyHidden))
	case final.ExecutorMode != cfg.executor:
		if cfg.executor == "threaded" && final.ExecutorMode == "inline" {
			return set(exitAttention, "env_unavailable", "the platform fell back to the inline render executor")
		}
		return set(exitFail, "executor_mismatch", fmt.Sprintf("requested %s, got %s", cfg.executor, final.ExecutorMode))
	case d.NoActivity():
		if d.ExternalEvents > 0 {
			return set(exitPass, "ok", fmt.Sprintf("%d external event(s) caused no activity: %s", d.ExternalEvents, d.ExternalEventNames))
		}
		return rep
	case d.ExternalEvents > 0:
		return set(exitAttention, "external_interference",
			fmt.Sprintf("activity coincided with %d external event(s): %s; %s", d.ExternalEvents, d.ExternalEventNames, activitySummary(d)))
	default:
		return set(exitFail, "idle_activity_detected", activitySummary(d))
	}
}

func activitySummary(d uibridge.IdleProbeDelta) string {
	return fmt.Sprintf("callbacks=%d requests=%d timers=%d posts=%d produce=%d present=%d alloc_bytes=%d mallocs=%d gc=%d",
		d.PlatformFrameCallbacks, d.FrameRequests, d.TimerWakeups, d.PostWakeups,
		d.ProduceFrames, d.WSIPresents, d.AllocBytes, d.Mallocs, d.GCCycles)
}

// settleFailure classifies a settle timeout after the first present.
func settleFailure(cfg config, last uibridge.IdleProbeAppState, lastExtEventAt time.Time) report {
	var rep report
	switch {
	case last.LastError != "":
		rep = newReport(cfg, exitFail, "runtime_error", last.LastError)
	case last.AnyOccluded:
		rep = newReport(cfg, exitAttention, "external_interference", "the window was occluded while settling")
	case !lastExtEventAt.IsZero() && time.Since(lastExtEventAt) <= 2*cfg.settle:
		rep = newReport(cfg, exitAttention, "external_interference", "external events kept the app from settling")
	default:
		rep = newReport(cfg, exitFail, "idle_spin_before_settle",
			fmt.Sprintf("the app did not stay settled and quiet for %s", cfg.settle))
	}
	rep.FinalState = last
	rep.End = last.Snapshot
	return rep
}

func firstPresentTimeout(cfg config, st uibridge.IdleProbeAppState, startupErr error) report {
	var rep report
	switch {
	case startupErr != nil:
		rep = exitedEarly(cfg, false, startupErr, nil)
	case st.LastError != "":
		rep = exitedEarly(cfg, false, errors.New(st.LastError), nil)
	case st.AnyOccluded:
		rep = newReport(cfg, exitAttention, "external_interference", "the window stayed occluded before its first present")
	default:
		rep = newReport(cfg, exitFail, "first_present_timeout", "no window presented its frame")
	}
	rep.FinalState = st
	return rep
}

// exitedEarly classifies ui.Run returning, or a startup error, before the
// window ended. Before the first present an unavailable display, GPU or
// library backs off with exit 2; afterwards every error fails.
func exitedEarly(cfg config, afterFirstPresent bool, runErr, startupErr error) report {
	err := runErr
	if err == nil {
		err = startupErr
	}
	switch {
	case err == nil:
		return newReport(cfg, exitFail, "unexpected_exit", "ui.Run returned without an error before the window ended")
	case !afterFirstPresent && looksLikeEnvUnavailable(err):
		return newReport(cfg, exitAttention, "env_unavailable", err.Error())
	case afterFirstPresent:
		return newReport(cfg, exitFail, "runtime_error", err.Error())
	default:
		return newReport(cfg, exitFail, "startup_error", err.Error())
	}
}

// looksLikeEnvUnavailable reports missing libraries, adapters or display
// servers. Surface and device-lost failures are real failures.
func looksLikeEnvUnavailable(err error) bool {
	var ge *ui.GPUError
	if errors.As(err, &ge) {
		switch ge.Stage {
		case ui.GPUStageLibrary, ui.GPUStageAdapter:
			return true
		case ui.GPUStageSurface, ui.GPUStageDeviceLost:
			return false
		}
	}
	if errors.Is(err, ui.ErrNoRenderer) || errors.Is(err, ui.ErrUnsupported) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"library not found",
		"no suitable adapter",
		"no usable gpu adapter",
		"no gpu renderer available",
		"cannot open display",
		"cannot connect to wayland display",
		"wayland is unavailable",
		"display not set",
		"platform: unavailable",
		"platform: unsupported",
		"no window server",
		"window server unavailable",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// computeCPUReport scales the per-10 s warning threshold to the window
// length. The threshold only warns: the D1484 idle target asks for CPU "about
// zero" without a number.
func computeCPUReport(cfg config, windowNano int64, user, sys time.Duration, ok bool) cpuReport {
	threshold := cfg.cpuWarnPer10s
	if windowNano > 0 {
		threshold = time.Duration(float64(cfg.cpuWarnPer10s) * float64(windowNano) / float64(10*time.Second))
	}
	rep := cpuReport{WarnThresholdMS: msOf(threshold)}
	if !ok {
		return rep
	}
	user, sys = max(user, 0), max(sys, 0)
	rep.Available = true
	rep.UserMS, rep.SysMS, rep.TotalMS = msOf(user), msOf(sys), msOf(user+sys)
	rep.Warn = user+sys > threshold
	return rep
}

func msOf(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func statusFor(code int) string {
	switch code {
	case exitPass:
		return "pass"
	case exitAttention:
		return "attention"
	default:
		return "fail"
	}
}

func newReport(cfg config, code int, reason, detail string) report {
	return report{
		Status:            statusFor(code),
		ExitCode:          code,
		Reason:            reason,
		Detail:            detail,
		ExecutorRequested: cfg.executor,
		Fault:             cfg.fault,
		SettleMS:          msOf(cfg.settle),
		MeasureTargetMS:   msOf(cfg.duration),
	}
}

func writeReport(w io.Writer, rep report, asJSON bool) {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return
	}
	fmt.Fprintf(w, "idlecheck[%s fault=%s]: %s exit=%d reason=%s", rep.ExecutorRequested, rep.Fault, rep.Status, rep.ExitCode, rep.Reason)
	if rep.Detail != "" {
		fmt.Fprintf(w, " (%s)", rep.Detail)
	}
	fmt.Fprintf(w, "\n  window %.1f ms: %s external=%d\n", rep.Delta.DurationMS, activitySummary(rep.Delta), rep.Delta.ExternalEvents)
	if rep.CPU.Available {
		fmt.Fprintf(w, "  cpu: total=%.3f ms (user %.3f, sys %.3f), warn above %.3f ms: %v\n",
			rep.CPU.TotalMS, rep.CPU.UserMS, rep.CPU.SysMS, rep.CPU.WarnThresholdMS, rep.CPU.Warn)
	}
	writeOSMetricsReport(w, rep.OSMetrics)
	for _, a := range rep.AllocStacks {
		fmt.Fprintf(w, "  alloc: %d object(s), %d B\n", a.Objects, a.Bytes)
		for _, f := range a.Stack {
			fmt.Fprintf(w, "    %s\n", f)
		}
	}
}
