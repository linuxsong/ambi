//go:build ambi_metrics && ((darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64))

package ui

import (
	"bufio"
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
)

type profileRenderDevice struct {
	*webgputest.Device
	acquiring time.Duration
	delay     time.Duration
	presented time.Time
}

func (d *profileRenderDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	start := time.Now()
	time.Sleep(d.delay)
	texture, status := d.Device.CurrentTexture(s)
	d.acquiring += time.Since(start)
	return texture, status
}

func (d *profileRenderDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	status := d.Device.Present(s)
	d.presented = time.Now()
	return status
}

func profileSurface(t *testing.T, w *windowRuntime, d *profileRenderDevice) {
	t.Helper()
	ctx, err := gpu.NewContextWithQuota(d, gpu.NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ctx.Close)
	b := contextGPUBackend{ctx: ctx}
	w.surface, err = b.newSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.surface.Configure(int(w.width*w.scale), int(w.height*w.scale)); err != nil {
		t.Fatal(err)
	}
}

func TestProfileSeparatesAcquire(t *testing.T) {
	w := newApp(nil, nil).openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
	d := &profileRenderDevice{Device: webgputest.New(), delay: 20 * time.Millisecond}
	profileSurface(t, w, d)
	d.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusOutdated}}
	w.metricsState.recorder = newMetricsRecorder(nil)
	w.produceFrame(true)

	frames := w.metricsState.recorder.Drain()
	if len(frames) != 1 || !frames[0].Committed {
		t.Fatalf("expected one committed frame, got %+v", frames)
	}
	m := frames[0]
	if acquire := m.Phases[phaseAcquire]; acquire < d.acquiring || acquire < 2*d.delay {
		t.Fatalf("acquire phase = %s, device measured %s", acquire, d.acquiring)
	}
	if render := m.Phases[phaseRender]; render >= d.delay || render < 0 {
		t.Fatalf("render phase = %s, should exclude acquisition", render)
	}
	var sum time.Duration
	for phase, elapsed := range m.Phases {
		if framePhase(phase) != phaseAcquire && framePhase(phase) != phaseRender {
			sum += elapsed
		}
	}
	if sum != m.FrameTime {
		t.Fatalf("UI phase sum = %s, frame time = %s", sum, m.FrameTime)
	}
}

func TestProfileRefreshLatency(t *testing.T) {
	w := newApp(nil, nil).openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
	w.app.onError = func(error) {}
	h := (*platformHandler)(w)
	d := &profileRenderDevice{Device: webgputest.New()}
	profileSurface(t, w, d)
	w.metricsState.recorder = newMetricsRecorder(nil)
	signal := time.Now().Add(-10 * time.Millisecond)

	run := func(name string, frame func(), hasLatency bool, kind string) {
		t.Helper()
		frame()
		rows := w.metricsState.recorder.Drain()
		if len(rows) != 1 {
			t.Fatalf("%s: recorded %d rows, want one", name, len(rows))
		}
		m := rows[0]
		if m.HasLatency != hasLatency || m.kind() != kind {
			t.Fatalf("%s: kind %s, latency set %v, want %s / %v", name, m.kind(), m.HasLatency, kind, hasLatency)
		}
		var csv bytes.Buffer
		p := newProfileSession(t.TempDir(), signal, 0)
		p.frames = bufio.NewWriter(&csv)
		p.writeFrame(w.id, &m, time.Now())
		if err := p.frames.Flush(); err != nil {
			t.Fatal(err)
		}
		field := strings.Split(csv.String(), ",")[slices.Index(frameColumns[:], "latency_ms")]
		if hasLatency {
			if m.Latency < d.presented.Sub(signal) || m.Latency > time.Since(signal) || field == "" {
				t.Errorf("%s: recorded %s (%q), Present returned at %s", name, m.Latency, field, d.presented.Sub(signal))
			}
		} else if field != "" {
			t.Errorf("%s: latency_ms = %q, want an empty cell", name, field)
		}
	}

	tick := func() { h.Frame(platform.FrameInfo{Signal: signal}) }
	run("frame callback", tick, true, "build")
	run("synchronous resize redraw", func() {
		h.Resized(700, 500, 1)
		w.produceFrame(true)
	}, false, "build")
	w.markDirty()
	run("unknown signal", func() {
		h.Frame(platform.FrameInfo{Target: time.Now().Add(time.Second / 60)})
	}, false, "build")
	w.markDirty()
	w.platHidden = true
	run("hidden", tick, false, "build")
	w.platHidden = false
	w.markDirty()
	d.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusOccluded}}
	run("occluded", tick, false, "build")
	w.markDirty()
	d.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusTimeout}}
	run("skipped", tick, false, "build")
	w.markDirty()
	d.PresentStatus = webgpu.SurfaceStatusError
	run("error", tick, false, "build")
	w.markDirty()
	w.surface = nil
	run("headless", func() { w.produceFrame(true) }, false, "build")
	w.markDirty()
	w.repaint = true
	w.platHidden = true
	run("no output", tick, false, "none")
}

func TestProfileStartupRenderSkippedAndOccludedResubmit(t *testing.T) {
	runCase := func(t *testing.T, status webgpu.SurfaceStatus, rebuild bool) {
		t.Helper()
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		p.processStart = p.start.Add(-20 * time.Millisecond)
		p.startup.windowEnd = p.start

		app := newApp(nil, nil)
		app.profile = p
		app.onError = func(error) {}
		w := app.openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
		p.firstWindow = w.id
		w.enableProfile(p)
		d := &profileRenderDevice{Device: webgputest.New()}
		profileSurface(t, w, d)
		h := (*platformHandler)(w)

		// First attempt hits timeout (renderSkipped) or occlusion (renderOccluded).
		d.Acquisitions = []webgputest.Acquisition{{Status: status}}
		h.Frame(platform.FrameInfo{Signal: time.Now()})
		if !p.firstSubmit.IsZero() || !p.firstFrameStart.IsZero() {
			t.Fatalf("status %v must not lock startup timing", status)
		}

		// Wait before recovery so the wait bucket dominates over frame submit.
		time.Sleep(25 * time.Millisecond)
		if rebuild {
			w.markDirty()
		}
		h.Frame(platform.FrameInfo{Signal: time.Now()})
		if p.firstSubmit.IsZero() || p.firstFrameStart.IsZero() {
			t.Fatalf("expected recovery frame to record firstSubmit=%v and firstFrameStart=%v", p.firstSubmit, p.firstFrameStart)
		}
		if err := p.stop(); err != nil {
			t.Fatal(err)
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
		if rebuild && info["startup_first_frame_ui_ms"] == "" {
			t.Errorf("expected rebuild recovery to include startup_first_frame_ui_ms: %v", info)
		}
	}

	t.Run("skipped_then_rebuild", func(t *testing.T) {
		runCase(t, webgpu.SurfaceStatusTimeout, true)
	})
	t.Run("occluded_then_resubmit", func(t *testing.T) {
		runCase(t, webgpu.SurfaceStatusOccluded, false)
	})
}
