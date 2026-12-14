//go:build ambi_metrics

package ui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type orderedMetricsDevice struct {
	webgpu.Device
	mu        sync.Mutex
	gate      chan struct{}
	entered   chan struct{}
	armed     bool
	inPresent bool
}

func newOrderedMetricsDevice() *orderedMetricsDevice {
	return &orderedMetricsDevice{
		Device:  webgputest.New(),
		entered: make(chan struct{}, 8),
	}
}

func (d *orderedMetricsDevice) armGate(inPresent bool) chan struct{} {
	g := make(chan struct{})
	d.mu.Lock()
	d.armed = true
	d.inPresent = inPresent
	d.gate = g
	d.mu.Unlock()
	return g
}

func (d *orderedMetricsDevice) armNextAcquire() chan struct{} { return d.armGate(false) }
func (d *orderedMetricsDevice) armNextPresent() chan struct{} { return d.armGate(true) }

func (d *orderedMetricsDevice) maybeBlock(inPresent bool) {
	d.mu.Lock()
	var gate chan struct{}
	if d.armed && d.inPresent == inPresent {
		gate = d.gate
		d.armed = false
		d.gate = nil
	}
	d.mu.Unlock()
	if gate != nil {
		d.entered <- struct{}{}
		<-gate
	}
}

func (d *orderedMetricsDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	d.maybeBlock(false)
	time.Sleep(150 * time.Microsecond)
	return d.Device.CurrentTexture(s)
}

func (d *orderedMetricsDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	d.maybeBlock(true)
	time.Sleep(150 * time.Microsecond)
	return d.Device.Present(s)
}

func TestThreadedRenderOrderedProfileMetrics(t *testing.T) {
	dir := t.TempDir()
	p, err := startProfileSessionWithExecutor(dir, 0, false, "threaded")
	if err != nil {
		t.Fatal(err)
	}
	dev := newOrderedMetricsDevice()
	backend := newWebGPUTestBackend(dev)
	plat := newFakeThreadedPlatform()
	app := newApp(plat, nil)
	var errs []error
	app.onError = func(err error) { errs = append(errs, err) }
	app.gpu = backend
	app.profile = p
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec

	tick := 0
	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element {
		return Div().ID("tick").Width(float32(20 + tick*10)).Height(40)
	}))
	app.windows = append(app.windows, w)
	app.profileWindow(w)
	w.plat = pw
	exec.registerWindow(w, pw.Target())

	// Gen 1: slow blocked frame (staged[0], awaiting receipt in Present).
	gate1 := dev.armNextPresent()
	tick = 1
	w.metricsState.setFrameSignal(time.Now())
	w.invalidate(w.root)
	w.produceFrame(true)
	select {
	case <-dev.entered:
	case <-time.After(2 * time.Second):
		close(gate1)
		t.Fatal("timed out waiting for gen 1 present")
	}

	// Gen 2: pending on slot, then replaced by Gen 3 before GPU picks it up.
	tick = 2
	w.invalidate(w.root)
	w.produceFrame(true)
	tick = 3
	w.metricsState.setFrameSignal(time.Now())
	w.invalidate(w.root)
	w.produceFrame(true)

	// Gen 4: occluded frame never reaches GPU (revokes Gen 3 and sits in overflow behind Gen 1).
	pw.occluded.Store(true)
	tick = 4
	w.invalidate(w.root)
	w.produceFrame(true)
	pw.occluded.Store(false)

	// Gen 5: normal presented frame queued before releasing Gen 1, then trigger Quit barrier.
	tick = 5
	w.metricsState.setFrameSignal(time.Now())
	w.invalidate(w.root)
	w.produceFrame(true)
	close(gate1)

	waitForCond(t, "gen 5 presented", 2*time.Second, func() bool {
		drainFakePlatform(plat)
		return w.visualGen >= 5
	})

	app.Quit()
	waitForCond(t, "graceful profile shutdown", 2*time.Second, func() bool {
		drainFakePlatform(plat)
		plat.mu.Lock()
		quits := plat.quits
		plat.mu.Unlock()
		return app.profile == nil && quits == 1
	})
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}

	info := readRunInfo(t, p.dir)
	if info["frame_scope"] != "handoff" || info["render_executor"] != "threaded" {
		t.Fatalf("unexpected run.txt metadata: %v", info)
	}
	header, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
	if !slices.Equal(header, frameColumns[:]) {
		t.Fatalf("frames.csv header = %v", header)
	}
	if len(rows) != 5 || strconv.Itoa(len(rows)) != info["frames"] {
		t.Fatalf("got %d rows (run.txt frames=%s), want 5", len(rows), info["frames"])
	}
	col := func(name string) int { return slices.Index(header, name) }
	var prevGen uint64
	byGen := make(map[uint64][]string, len(rows))
	for _, row := range rows {
		gen, err := strconv.ParseUint(row[col("gen")], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if gen <= prevGen {
			t.Fatalf("frames.csv out of order: gen %d after %d", gen, prevGen)
		}
		prevGen = gen
		byGen[gen] = row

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
			t.Fatalf("gen %d phases sum %s != frame_ms %s: %v", gen, sum, total, row)
		}
	}

	// Gen 1 and 5 presented with a frame signal; Gen 2 (replaced), Gen 3 (revoked), Gen 4 (occluded) did not present.
	for _, presentedGen := range []uint64{1, 5} {
		row := byGen[presentedGen]
		if row == nil {
			t.Fatalf("missing row for presented gen %d", presentedGen)
		}
		if row[col("latency_ms")] == "" {
			t.Fatalf("presented gen %d has empty latency_ms: %v", presentedGen, row)
		}
		acq, _ := strconv.ParseFloat(row[col("acquire_ms")], 64)
		ren, _ := strconv.ParseFloat(row[col("render_ms")], 64)
		if acq <= 0 || ren <= 0 {
			t.Fatalf("presented gen %d missing GPU timings (acquire=%v render=%v): %v", presentedGen, acq, ren, row)
		}
	}
	for _, nonPresentedGen := range []uint64{2, 3, 4} {
		row := byGen[nonPresentedGen]
		if row == nil {
			t.Fatalf("missing row for non-presented gen %d", nonPresentedGen)
		}
		if row[col("latency_ms")] != "" {
			t.Fatalf("non-presented gen %d should have empty latency_ms, got %q", nonPresentedGen, row[col("latency_ms")])
		}
	}
	vh, vr := readProfileCSV(t, filepath.Join(p.dir, "views.csv"))
	if len(vh) == 0 || len(vr) == 0 {
		t.Fatalf("expected non-empty views.csv, got header=%v rows=%d", vh, len(vr))
	}
}

func TestThreadedRenderSlowTraceTask(t *testing.T) {
	dir := t.TempDir()
	p, err := startProfileSessionWithExecutor(dir, time.Nanosecond, false, "threaded")
	if err != nil {
		t.Fatal(err)
	}
	backend := newWebGPUTestBackend(webgputest.New())
	plat := newFakeThreadedPlatform()
	app := newApp(plat, nil)
	app.gpu = backend
	app.profile = p
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 240, Height: 180}, newView(func(*Cx) Element {
		return Div().ID("root").Width(80).Height(40)
	}))
	app.windows = append(app.windows, w)
	app.profileWindow(w)
	w.plat = pw
	exec.registerWindow(w, pw.Target())

	w.invalidate(w.root)
	w.produceFrame(true)
	waitForCond(t, "frame presented", 2*time.Second, func() bool {
		drainFakePlatform(plat)
		return w.visualGen >= 1
	})
	app.Quit()
	waitForCond(t, "profile shutdown", 2*time.Second, func() bool {
		drainFakePlatform(plat)
		return app.profile == nil
	})

	traces, err := filepath.Glob(filepath.Join(p.dir, "slow-*.trace"))
	if err != nil || len(traces) == 0 {
		t.Fatalf("expected slow trace in threaded mode, got %v (err=%v)", traces, err)
	}
	data, err := os.ReadFile(traces[0])
	if err != nil || !strings.HasPrefix(string(data), "go 1.") {
		t.Fatalf("%s is not a valid execution trace: err=%v", traces[0], err)
	}
}

type gpuImageStatsSurface struct {
	gpuSurface
	uploads    uint64
	bytes      uint64
	cacheBytes uint64
}

func (s *gpuImageStatsSurface) imageGPUStats() imageGPUStats {
	return imageGPUStats{uploads: s.uploads, bytes: s.bytes, cacheBytes: s.cacheBytes}
}

func (s *gpuImageStatsSurface) renderMeasured(sc *scene.Scene, r scene.GlyphRasterizer, timing *gpu.RenderTiming) error {
	s.uploads += 2
	s.bytes += 4096
	s.cacheBytes += 4096
	if ms, ok := s.gpuSurface.(interface {
		renderMeasured(*scene.Scene, scene.GlyphRasterizer, *gpu.RenderTiming) error
	}); ok {
		return ms.renderMeasured(sc, r, timing)
	}
	return s.gpuSurface.Render(sc, r)
}

type gpuImageStatsBackend struct {
	*webgpuTestBackend
}

func (b *gpuImageStatsBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	s, err := b.webgpuTestBackend.newSurface(t)
	if err != nil {
		return nil, err
	}
	return &gpuImageStatsSurface{gpuSurface: s}, nil
}

func TestThreadedRenderGPUImageStatsReceipt(t *testing.T) {
	dir := t.TempDir()
	p, err := startProfileSessionWithExecutor(dir, 0, false, "threaded")
	if err != nil {
		t.Fatal(err)
	}
	backend := &gpuImageStatsBackend{webgpuTestBackend: newWebGPUTestBackend(webgputest.New())}
	plat := newFakeThreadedPlatform()
	app := newApp(plat, nil)
	app.gpu = backend
	app.profile = p
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	tick := 0
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 240, Height: 180}, newView(func(*Cx) Element {
		return Div().ID("img-box").Width(float32(40 + tick*10)).Height(40)
	}))
	app.windows = append(app.windows, w)
	app.profileWindow(w)
	w.plat = pw
	exec.registerWindow(w, pw.Target())

	for i := 1; i <= 2; i++ {
		tick = i
		w.invalidate(w.root)
		w.produceFrame(true)
		want := uint64(i)
		waitForCond(t, "frame presented", 2*time.Second, func() bool {
			drainFakePlatform(plat)
			return w.visualGen >= want
		})
	}
	app.Quit()
	waitForCond(t, "profile shutdown", 2*time.Second, func() bool {
		drainFakePlatform(plat)
		return app.profile == nil
	})

	headers, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
	if len(rows) != 2 {
		t.Fatalf("expected 2 frame rows, got %d", len(rows))
	}
	col := func(name string) int { return slices.Index(headers, name) }
	if col("gpu_image_uploads") < 0 || col("gpu_image_bytes") < 0 || col("gpu_image_cache_bytes") < 0 {
		t.Fatalf("missing GPU image columns in %v", headers)
	}
	for i, row := range rows {
		wantCache := strconv.Itoa((i + 1) * 4096)
		if row[col("gpu_image_uploads")] != "2" || row[col("gpu_image_bytes")] != "4096" || row[col("gpu_image_cache_bytes")] != wantCache {
			t.Fatalf("row %d gpu image stats = (%s, %s, %s), want (2, 4096, %s)",
				i, row[col("gpu_image_uploads")], row[col("gpu_image_bytes")], row[col("gpu_image_cache_bytes")], wantCache)
		}
	}
}

func TestThreadedRenderCreateSurfaceFailureMetricsRace(t *testing.T) {
	dir := t.TempDir()
	p, err := startProfileSessionWithExecutor(dir, 0, false, "threaded")
	if err != nil {
		t.Fatal(err)
	}
	backend := &blockingCreateBackend{
		enterCreate: make(chan struct{}),
		unblock:     make(chan struct{}),
		failErr:     errors.New("create failed"),
	}
	plat := newFakeThreadedPlatform()
	app := newApp(plat, nil)
	app.gpu = backend
	app.profile = p
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec

	pw := &blockingPresentWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}}
	step := 0
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 200, Height: 140}, newView(func(*Cx) Element {
		return Div().Size(float32(50 + step*5))
	}))
	app.windows = append(app.windows, w)
	app.profileWindow(w)
	w.plat = pw
	exec.registerWindow(w, pw.Target())

	select {
	case <-backend.enterCreate:
	case <-time.After(2 * time.Second):
		close(backend.unblock)
		t.Fatal("cmdCreateSurface did not start")
	}

	// Queue first pending frame while cmdCreateSurface is blocked, unblock failure,
	// and keep submitting UI frames concurrently so metricsState is exercised under -race.
	w.invalidate(w.root)
	w.produceFrame(true)
	close(backend.unblock)
	for i := 1; i <= 5; i++ {
		step = i
		drainFakePlatform(plat)
		w.invalidate(w.root)
		w.produceFrame(true)
		time.Sleep(time.Millisecond)
	}

	app.Quit()
	waitForCond(t, "profile shutdown after createSurface failure", 2*time.Second, func() bool {
		drainFakePlatform(plat)
		return app.profile == nil
	})
}

func TestThreadedRenderStoppingCloseWindowFlushesMetrics(t *testing.T) {
	dir := t.TempDir()
	p, err := startProfileSessionWithExecutor(dir, 0, false, "threaded")
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	surf := newGatedSurface(gate)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = surf

	plat := newFakeThreadedPlatform()
	app := newApp(plat, nil)
	app.gpu = backend
	app.profile = p
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec

	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 200, Height: 140}, newView(func(*Cx) Element {
		return Div().Size(80)
	}))
	app.windows = append(app.windows, w)
	app.profileWindow(w)
	w.plat = pw
	exec.registerWindow(w, pw.Target())

	w.invalidate(w.root)
	w.produceFrame(true)
	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		close(gate)
		t.Fatal("frame did not enter gated surface Render")
	}

	var (
		released   atomic.Int32
		shutdowned atomic.Bool
	)
	exec.shutdown(func() {
		shutdowned.Store(true)
	})
	exec.closeWindow(w, func() {
		released.Add(1)
	})

	close(gate)
	waitForCond(t, "stopping closeWindow releaseDestroy invoked", 2*time.Second, func() bool {
		drainFakePlatform(plat)
		return shutdowned.Load() && released.Load() == 1
	})
	if w.metricsState.stagedCount != 0 || len(w.metricsState.stagedOverflow) != 0 {
		t.Fatalf("staged metrics leaked across stopping closeWindow: count=%d overflow=%d",
			w.metricsState.stagedCount, len(w.metricsState.stagedOverflow))
	}
	if err := p.stop(); err != nil {
		t.Fatalf("profile stop: %v", err)
	}
	_, rows := readProfileCSV(t, filepath.Join(p.dir, "frames.csv"))
	if len(rows) != 1 {
		t.Fatalf("expected 1 flushed row in frames.csv after stopping closeWindow, got %d", len(rows))
	}
}
