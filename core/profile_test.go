//go:build ambi_metrics

package core

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func buildProfileOverheadBenchTree(tick *State[int]) Element {
	return Func(func(cx *Cx) Element {
		n := tick.Get(cx)
		rows := make([]Element, 80)
		for i := range rows {
			rows[i] = Row(
				Text(fmt.Sprintf("item-%03d", i)),
				Text(fmt.Sprintf("v=%d", n+i)),
			).Style(NewStyle().Height(24).Padding(4).Build())
		}
		return Column(rows...).Style(NewStyle().Width(1280).Height(800).Build())
	})
}

func BenchmarkProfileOverhead(b *testing.B) {
	b.Run("rebuild", func(b *testing.B) {
		p, err := startProfileSessionWithInterval(b.TempDir(), 0, profileFlushEvery, "inline")
		if err != nil {
			b.Fatalf("startProfileSession: %v", err)
		}
		defer func() { _ = p.stop() }()

		app := NewApp()
		tick := NewState(0)
		hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         app,
			Root:        buildProfileOverheadBenchTree(tick),
			Width:       1280,
			Height:      800,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		defer hc.Close()
		hc.win.metrics.bindRecorder(newMetricsRecorder(p), "w1")
		hc.Frame()

		b.ReportAllocs()
		runtime.GC()
		b.ResetTimer()
		for i := range b.N {
			tick.Set(i + 1)
			hc.Frame()
		}
		b.StopTimer()
	})
}

func BenchmarkProfileRecording(b *testing.B) {
	app := NewApp()
	hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
		App:         app,
		Root:        Div().Style(NewStyle().Width(320).Height(200).Build()),
		Width:       320,
		Height:      200,
		Scale:       1,
		ManualClock: true,
	}).(*headlessCore)
	defer hc.Close()
	p := newProfileSession(b.TempDir(), time.Now(), 0, time.Hour)
	p.frames = bufio.NewWriter(io.Discard)
	hc.win.metrics.bindRecorder(newMetricsRecorder(p), "w1")

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		saved := hc.win.metricFrameBegin(false)
		for phase := range metricPhaseCount {
			hc.win.metricLap(phase)
		}
		hc.win.metricFrameCommit(true)
		hc.win.metricFrameHandoff()
		hc.win.metricFrameEndRestore(false, saved)
	}
}

func TestProfileRecordingAllocatesNothing(t *testing.T) {
	app := NewApp()
	hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
		App:         app,
		Root:        Div().Style(NewStyle().Width(320).Height(200).Build()),
		Width:       320,
		Height:      200,
		Scale:       1,
		ManualClock: true,
	}).(*headlessCore)
	defer hc.Close()
	p := newProfileSession(t.TempDir(), time.Now(), 0, time.Hour)
	p.frames = bufio.NewWriter(io.Discard)
	hc.win.metrics.bindRecorder(newMetricsRecorder(p), "w1")

	// Warm up one frame so internal bufio/metrics buffers are initialized.
	warm := hc.win.metricFrameBegin(false)
	hc.win.metricLap(metricPhaseBuild)
	hc.win.metricFrameCommit(true)
	hc.win.metricFrameHandoff()
	hc.win.metricFrameEndRestore(false, warm)

	allocs := testing.AllocsPerRun(50, func() {
		saved := hc.win.metricFrameBegin(false)
		for phase := range metricPhaseCount {
			hc.win.metricLap(phase)
		}
		hc.win.metricFrameCommit(true)
		hc.win.metricFrameHandoff()
		hc.win.metricFrameEndRestore(false, saved)
	})
	if allocs != 0 {
		t.Fatalf("frame metrics recording allocated %.2f allocs/op, want 0", allocs)
	}
}

func parseRunTxt(t *testing.T, dir string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "run.txt"))
	if err != nil {
		t.Fatalf("read run.txt: %v", err)
	}
	out := make(map[string]string)
	for line := range strings.Lines(string(data)) {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r\n"), "=")
		if ok {
			out[k] = v
		}
	}
	return out
}

func TestProfileSession(t *testing.T) {
	t.Run("writes_all_files_headers_refresh_and_idempotent_stop", func(t *testing.T) {
		dir := t.TempDir()
		p, err := startProfileSessionWithInterval(dir, 0, 10*time.Millisecond, "inline")
		if err != nil {
			t.Fatalf("startProfileSessionWithInterval: %v", err)
		}
		// Let sampler produce at least one periodic sample.
		time.Sleep(25 * time.Millisecond)

		p.noteRefresh(16666 * time.Microsecond)
		p.noteRefresh(8333 * time.Microsecond)
		m := frameMetrics{
			Gen:             1,
			Produced:        true,
			Committed:       true,
			FrameTime:       2 * time.Millisecond,
			Latency:         5 * time.Millisecond,
			HasLatency:      true,
			GlassLatency:    9 * time.Millisecond,
			HasGlassLatency: true,
			QueueLatency:    4 * time.Millisecond,
			HasQueueLatency: true,
			Input: inputMetrics{
				Continuous:         3 * time.Millisecond,
				HasContinuous:      true,
				Discrete:           4 * time.Millisecond,
				HasDiscrete:        true,
				ContinuousGlass:    7 * time.Millisecond,
				HasContinuousGlass: true,
				DiscreteGlass:      8 * time.Millisecond,
				HasDiscreteGlass:   true,
				Events:             2,
				Wait:               time.Millisecond,
				HasWait:            true,
				Fallbacks:          1,
			},
		}
		p.writeFrame("w1", &m, time.Now())

		// Idempotent stop returns consistent nil error and stops sampler cleanly.
		if err := p.stop(); err != nil {
			t.Fatalf("first stop(): %v", err)
		}
		if err := p.stop(); err != nil {
			t.Fatalf("second stop(): %v", err)
		}
		<-p.sampleDone

		// Writing after closed is a safe no-op.
		p.writeFrame("w1", &m, time.Now())

		// Validate frames.csv (42 columns + 1 data row).
		framesData, err := os.ReadFile(filepath.Join(p.dir, "frames.csv"))
		if err != nil {
			t.Fatalf("read frames.csv: %v", err)
		}
		records, err := csv.NewReader(bytes.NewReader(framesData)).ReadAll()
		if err != nil {
			t.Fatalf("parse frames.csv: %v", err)
		}
		if len(records) != 2 || len(records[0]) != 42 || len(records[1]) != 42 {
			t.Fatalf("frames.csv shape = %d rows x %d cols, want 2 x 42", len(records), len(records[0]))
		}

		// Validate views.csv (12 columns header), images.csv (4 columns header), metrics.csv (15 columns).
		for _, chk := range []struct {
			file     string
			wantCols int
			minRows  int
		}{
			{"views.csv", 12, 1},
			{"images.csv", 4, 1},
			{"metrics.csv", 16, 3},
		} {
			raw, err := os.ReadFile(filepath.Join(p.dir, chk.file))
			if err != nil {
				t.Fatalf("read %s: %v", chk.file, err)
			}
			rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
			if err != nil {
				t.Fatalf("parse %s: %v", chk.file, err)
			}
			if len(rows) < chk.minRows || len(rows[0]) != chk.wantCols {
				t.Fatalf("%s shape = %d rows x %d cols, want >=%d x %d", chk.file, len(rows), len(rows[0]), chk.minRows, chk.wantCols)
			}
		}

		for _, prof := range []string{"heap.pprof", "allocs.pprof"} {
			if st, err := os.Stat(filepath.Join(p.dir, prof)); err != nil || st.Size() == 0 {
				t.Fatalf("%s missing or empty: err=%v", prof, err)
			}
		}

		info := parseRunTxt(t, p.dir)
		if info["frame_scope"] != "handoff" || info["render_executor"] != "inline" || info["frames"] != "1" {
			t.Fatalf("run.txt mismatch: %+v", info)
		}
		if info["refresh_interval_ms"] != "8.333" || info["refresh_interval_max_ms"] != "16.666" {
			t.Fatalf("refresh interval mismatch: min=%q max=%q", info["refresh_interval_ms"], info["refresh_interval_max_ms"])
		}
	})

	t.Run("env_diagnostics_and_dead_app_stderr_fallback", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(profileEnv, dir)
		t.Setenv(profileSlowEnv, "invalid-dur")
		t.Setenv(profileWastedEnv, "1")

		a := NewApp()
		var gotErrs []string
		a.OnError(func(err error) { gotErrs = append(gotErrs, err.Error()) })
		var stderr bytes.Buffer
		a.setStderrOut(&stderr)

		a.startProfile()
		if a.appProfile.profile == nil {
			t.Fatal("startProfile should continue after invalid slow / unsupported wasted warnings")
		}
		if len(gotErrs) != 2 {
			t.Fatalf("expected 2 diagnostic errors (slow + wasted), got %v", gotErrs)
		}

		// Nil profileSession guard on appendStartupInfo.
		if got := appendStartupInfo(nil, nil); len(got) != 0 {
			t.Fatalf("appendStartupInfo(nil, nil) = %q, want empty", got)
		}

		// Force a stop error while !a.isAlive() to verify stderr fallback path.
		a.appProfile.profile.fail(errors.New("forced-stop-error"))
		a.closeApp()
		a.stopProfile()
		if !strings.Contains(stderr.String(), "forced-stop-error") {
			t.Fatalf("dead app stopProfile did not write error to stderr: %q", stderr.String())
		}
		// Nil app and nil profile guards on stopProfile.
		(*App)(nil).stopProfile()
		a.stopProfile()
	})

	t.Run("stop_io_errors_and_alive_app_error_reporting", func(t *testing.T) {
		dir := t.TempDir()
		p, err := startProfileSessionWithInterval(dir, 0, time.Hour, "inline")
		if err != nil {
			t.Fatalf("startProfileSessionWithInterval: %v", err)
		}
		// Make metricsOut.Flush fail (closed underlying file with buffered bytes)
		// and remove p.dir so heap/allocs pprof and run.txt appends all fail.
		_, _ = p.metricsOut.WriteString("pending-unflushed-row\n")
		_ = p.metricsFile.Close()
		if err := os.RemoveAll(p.dir); err != nil {
			t.Fatalf("RemoveAll(%s): %v", p.dir, err)
		}

		a := NewApp()
		var aliveErrs []string
		a.OnError(func(err error) { aliveErrs = append(aliveErrs, err.Error()) })
		a.appProfile.profile = p
		a.stopProfile()
		if len(aliveErrs) == 0 {
			t.Fatal("expected alive app stopProfile to report stop error via OnError")
		}
	})
}

func TestProfileStartupTimeline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(profileEnv, dir)

	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	openAttempt := 0
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		openAttempt++
		if openAttempt == 1 {
			// Simulate first window creation failure after 15ms; must NOT pollute second window's startup_window_ms.
			time.Sleep(15 * time.Millisecond)
			return nil, errors.New("first-window-open-failed")
		}
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}
	gpuBE := &measuredFakeGPUBackend{
		setup: func(s *measuredFakeRenderSurface) {
			s.onRenderMeasured = func(_ *scene.Scene, _ scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
				timing.Acquire = time.Millisecond
				timing.PresentReturned = time.Now()
				return nil
			}
		},
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		// Failed first open attempt.
		if _, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div()); err == nil {
			t.Fatal("expected first OpenWindow to fail")
		}
		// Successful second window becomes the profiled firstWindow.
		if _, err := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build())); err != nil {
			return err
		}
		// Deliver first frame on binder-less window with explicit refresh interval.
		fw.h.Frame(platform.FrameInfo{Signal: time.Now(), Interval: 16667 * time.Microsecond})
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 profile run dir in %s, got %d (err=%v)", dir, len(entries), err)
	}
	runDir := filepath.Join(dir, entries[0].Name())
	info := parseRunTxt(t, runDir)

	if info["refresh_interval_ms"] != "16.667" {
		t.Fatalf("binder-less refresh_interval_ms = %q, want 16.667", info["refresh_interval_ms"])
	}
	for _, key := range []string{
		"startup_after_profile_ms",
		"startup_platform_run_ms",
		"startup_setup_ms",
		"startup_window_ms",
		"startup_first_frame_wait_ms",
		"startup_first_frame_ms",
		"startup_first_frame_ui_ms",
		"startup_first_frame_build_ms",
		"startup_first_frame_layout_ms",
		"startup_first_frame_paint_ms",
		"startup_first_frame_acquire_ms",
		"startup_first_frame_render_ms",
	} {
		if info[key] == "" {
			t.Fatalf("run.txt missing startup key %q: %+v", key, info)
		}
	}
}
