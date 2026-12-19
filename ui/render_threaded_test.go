package ui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/testexcl"
	"github.com/linuxsong/ambi/internal/text"
)

type webgpuTestBackend struct {
	mu            sync.Mutex
	newDevice     func() webgpu.Device
	quota         *gpu.AbandonedQuota
	ctx           *gpu.Context
	offscreen     *gpu.Context
	watch         *gpu.RenderWatch
	driverLabel   string
	released      []uint64
	renderImgs    int
	onNewSurface  func(platform.SurfaceTarget) error
	onRenderImage func(*scene.Scene)
}

func newWebGPUTestBackend(dev webgpu.Device) *webgpuTestBackend {
	return &webgpuTestBackend{newDevice: func() webgpu.Device { return dev }, quota: gpu.NewAbandonedQuota()}
}

func newWebGPUTestFactoryBackend(fn func() webgpu.Device) *webgpuTestBackend {
	return &webgpuTestBackend{newDevice: fn, quota: gpu.NewAbandonedQuota()}
}

func (b *webgpuTestBackend) ensureQuota() *gpu.AbandonedQuota {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.quota == nil {
		b.quota = gpu.NewAbandonedQuota()
	}
	return b.quota
}

func (b *webgpuTestBackend) abandonedExhausted() bool { return b.ensureQuota().Exhausted() }

func (b *webgpuTestBackend) setRenderWatch(w *gpu.RenderWatch) {
	b.mu.Lock()
	b.watch = w
	ctx := b.ctx
	b.mu.Unlock()
	if ctx != nil {
		ctx.SetRenderWatch(w)
	}
}

func (b *webgpuTestBackend) renderDiagnostics() (driver, presentMode string) {
	b.mu.Lock()
	driver = b.driverLabel
	b.mu.Unlock()
	if driver == "" {
		driver = "webgputest (Vulkan)"
	}
	return driver, "FIFO"
}

func (b *webgpuTestBackend) failed() bool {
	return b.ctx != nil && b.ctx.DeviceError() != nil
}

func (b *webgpuTestBackend) reset() {
	if b.ctx != nil {
		b.ctx.Close()
		b.ctx = nil
	}
	if b.offscreen != nil {
		b.offscreen.Close()
		b.offscreen = nil
	}
}

func (b *webgpuTestBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	if b.onNewSurface != nil {
		if err := b.onNewSurface(t); err != nil {
			return nil, err
		}
	}
	if b.ctx == nil {
		ctx, err := gpu.NewContextWithQuota(b.newDevice(), b.ensureQuota())
		if err != nil {
			return nil, err
		}
		b.mu.Lock()
		watch := b.watch
		b.driverLabel = formatAdapterDriver(ctx.Adapter())
		b.mu.Unlock()
		if watch != nil {
			ctx.SetRenderWatch(watch)
		}
		b.ctx = ctx
	}
	s, err := b.ctx.NewSurface(t)
	if err != nil {
		return nil, err
	}
	return &testGPUSurface{s: s, ctx: b.ctx}, nil
}

func (b *webgpuTestBackend) renderImage(sc *scene.Scene, r scene.GlyphRasterizer) (*image.RGBA, error) {
	b.mu.Lock()
	b.renderImgs++
	hook := b.onRenderImage
	b.mu.Unlock()
	if hook != nil {
		hook(sc)
	}
	if b.ctx != nil && !b.failed() {
		return b.ctx.RenderImage(sc, r)
	}
	if b.offscreen == nil {
		ctx, err := gpu.NewContextWithQuota(b.newDevice(), b.ensureQuota())
		if err != nil {
			return nil, err
		}
		b.offscreen = ctx
	}
	return b.offscreen.RenderImage(sc, r)
}

func (b *webgpuTestBackend) releaseImages(keys []uint64) {
	b.mu.Lock()
	b.released = append(b.released, keys...)
	b.mu.Unlock()
	if len(keys) == 0 {
		return
	}
	if b.ctx != nil && !b.failed() {
		b.ctx.ReleaseImages(keys)
		return
	}
	if b.offscreen != nil {
		b.offscreen.ReleaseImages(keys)
	}
}

type testGPUSurface struct {
	s   *gpu.Surface
	ctx *gpu.Context
}

func (w *testGPUSurface) SetNextPresentation(frame platform.PresentationFrame) {
	w.s.SetNextPresentation(frame)
}

func (w *testGPUSurface) SetNextValidator(valid func() bool) {
	w.s.SetNextValidator(valid)
}

func (w *testGPUSurface) Configure(width, height int) error {
	return surfaceRenderError(w.s.Configure(width, height))
}

func (w *testGPUSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	err := w.s.Render(sc, r)
	switch {
	case errors.Is(err, gpu.ErrOccluded):
		return errOccluded
	case errors.Is(err, gpu.ErrRevoked):
		return errRevoked
	case errors.Is(err, gpu.ErrSkipped):
		return errSkipped
	}
	return err
}

func (w *testGPUSurface) releaseImages(keys []uint64) { w.ctx.ReleaseImages(keys) }
func (w *testGPUSurface) Abandon()                    { w.s.Abandon() }
func (w *testGPUSurface) Close()                      { w.s.Close() }

// gatedSurface lets tests block and inspect per-window Configure/Render calls
// running on the render thread.
type gatedSurface struct {
	mu          sync.Mutex
	enterRender chan uint64
	gate        chan struct{}
	nextErr     error
	renders     []uint64
	sizes       [][2]int
	closed      bool
	abandoned   atomic.Bool
}

func newGatedSurface(gate chan struct{}) *gatedSurface {
	return &gatedSurface{
		enterRender: make(chan uint64, 16),
		gate:        gate,
	}
}

func (s *gatedSurface) Configure(w, h int) error {
	s.mu.Lock()
	s.sizes = append(s.sizes, [2]int{w, h})
	s.mu.Unlock()
	return nil
}

func (s *gatedSurface) Render(sc *scene.Scene, _ scene.GlyphRasterizer) error {
	var markers uint64
	if sc != nil {
		markers = uint64(len(sc.Quads))
	}
	select {
	case s.enterRender <- markers:
	default:
	}
	if s.gate != nil {
		<-s.gate
	}
	s.mu.Lock()
	s.renders = append(s.renders, markers)
	err := s.nextErr
	s.nextErr = nil
	s.mu.Unlock()
	return err
}

func (s *gatedSurface) Abandon() {
	s.abandoned.Store(true)
}

func (s *gatedSurface) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

type fakeScriptedBackend struct {
	mu       sync.Mutex
	surfaces map[uintptr]gpuSurface
	resets   int
	fail     bool
	newErr   error
}

func newFakeScriptedBackend() *fakeScriptedBackend {
	return &fakeScriptedBackend{surfaces: make(map[uintptr]gpuSurface)}
}

func (b *fakeScriptedBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.newErr != nil {
		return nil, b.newErr
	}
	return b.surfaces[t.WaylandSurface], nil
}

func (b *fakeScriptedBackend) failed() bool {
	b.mu.Lock()
	f := b.fail
	b.mu.Unlock()
	return f
}

func (b *fakeScriptedBackend) reset() {
	b.mu.Lock()
	b.resets++
	b.mu.Unlock()
}

type fakeThreadedWindow struct {
	target         platform.SurfaceTarget
	requests       atomic.Int32
	occluded       atomic.Bool
	held           atomic.Bool
	released       atomic.Int32
	onRequest      func()
	offThreadMu    sync.Mutex
	offThreadCalls []bool
}

func (f *fakeThreadedWindow) SetOffThreadSurface(active bool) {
	f.offThreadMu.Lock()
	f.offThreadCalls = append(f.offThreadCalls, active)
	f.offThreadMu.Unlock()
}

func (f *fakeThreadedWindow) Target() platform.SurfaceTarget { return f.target }
func (f *fakeThreadedWindow) Size() (float32, float32, float32) {
	return 320, 240, 1
}
func (f *fakeThreadedWindow) SetTitle(string) {}
func (f *fakeThreadedWindow) RequestFrame() {
	f.requests.Add(1)
	if f.onRequest != nil {
		f.onRequest()
	}
}
func (f *fakeThreadedWindow) SetCursor(platform.Cursor)        {}
func (f *fakeThreadedWindow) SetTextInput(*platform.TextInput) {}
func (f *fakeThreadedWindow) NativeTextInput() bool            { return false }
func (f *fakeThreadedWindow) CommitsCompositionOnBlur() bool   { return false }
func (f *fakeThreadedWindow) SetKeyCapture(bool)               {}
func (f *fakeThreadedWindow) TextInputRect() (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (f *fakeThreadedWindow) Hide()                                  {}
func (f *fakeThreadedWindow) Activate()                              {}
func (f *fakeThreadedWindow) Minimize()                              {}
func (f *fakeThreadedWindow) ToggleMaximize()                        {}
func (f *fakeThreadedWindow) Close()                                 {}
func (f *fakeThreadedWindow) SetAccessibility(*platform.AXNode)      {}
func (f *fakeThreadedWindow) SetAccessibilityFocus(string)           {}
func (f *fakeThreadedWindow) PublishesAccessibility() bool           { return false }
func (f *fakeThreadedWindow) SyncHosts([]platform.HostSpec)          {}
func (f *fakeThreadedWindow) HostCommand(string, any) error          { return nil }
func (f *fakeThreadedWindow) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }
func (f *fakeThreadedWindow) SupportsHost(platform.HostKind) bool    { return false }
func (f *fakeThreadedWindow) StandardTitleBarHeight() float32        { return 0 }
func (f *fakeThreadedWindow) SetTitleBar(platform.TitleBarStyle, platform.TitleBarHeightOption, float32, bool) {
}
func (f *fakeThreadedWindow) Occluded() bool { return f.occluded.Load() }
func (f *fakeThreadedWindow) HoldDestroy() func() {
	f.held.Store(true)
	return func() {
		f.released.Add(1)
	}
}

type fakeThreadedPlatform struct {
	platform.Platform
	mu    sync.Mutex
	quits int
	work  chan func()
}

func newFakeThreadedPlatform() *fakeThreadedPlatform {
	return &fakeThreadedPlatform{work: make(chan func(), 64)}
}

func (p *fakeThreadedPlatform) Post(fn func()) {
	if fn != nil {
		p.work <- fn
	}
}

func (p *fakeThreadedPlatform) Quit() {
	p.mu.Lock()
	p.quits++
	p.mu.Unlock()
}

func waitForCond(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestThreadedRenderHandoffAndReplacement(t *testing.T) {
	gate := make(chan struct{})
	surf := newGatedSurface(gate)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = surf

	label := "one"
	view := newView(func(*Cx) Element { return Text(label).ID("txt") })
	h := headless(t, view)
	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
		h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	})
	defer h.do(func() {
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		h.w.plat = nil
	})

	var resolved1, resolved2, resolved3 bool
	h.do(func() {
		rev := h.w.semRev
		beforeGen := h.w.presented.gen
		h.w.addWaiter(&waiter{afterRev: rev, idle: true, afterGen: beforeGen + 1, done: func(uint64, bool) { resolved1 = true }}, 0)
		label = "two"
		h.w.invalidate(view)
		h.w.produceFrame(true)
		if !resolved1 || h.w.presented.sem.Find("txt").Label != "two" {
			t.Error("commit and waiter did not resolve immediately on handoff")
		}
	})

	// Wait until frame 1 enters Render and blocks on gate.
	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("render thread did not pick up first frame")
	}

	// Submit frame 2 (fills pending) and frame 3 (replaces frame 2 in pending).
	h.do(func() {
		rev := h.w.semRev
		gen := h.w.presented.gen
		h.w.addWaiter(&waiter{afterRev: rev, idle: true, afterGen: gen + 1, done: func(uint64, bool) { resolved2 = true }}, 0)
		label = "three"
		h.w.invalidate(view)
		h.w.produceFrame(true)

		rev = h.w.semRev
		gen = h.w.presented.gen
		h.w.addWaiter(&waiter{afterRev: rev, idle: true, afterGen: gen + 1, done: func(uint64, bool) { resolved3 = true }}, 0)
		label = "four"
		h.w.invalidate(view)
		h.w.produceFrame(true)

		if !resolved2 || !resolved3 || !h.w.visualStale {
			t.Errorf("expected immediate commit & stale flag during replacement: r2=%v r3=%v stale=%v",
				resolved2, resolved3, h.w.visualStale)
		}
	})

	// Release gate; frame 1 finishes and frame 3 runs while frame 2 was replaced (never entered Render).
	close(gate)
	waitForCond(t, "latest generation presented", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen
		})
		return ok
	})
	surf.mu.Lock()
	renderCount := len(surf.renders)
	surf.mu.Unlock()
	if renderCount != 2 {
		t.Fatalf("expected 2 GPU renders (frame 1 + frame 3 replacing frame 2), got %d", renderCount)
	}
}

func TestThreadedRenderAnimationBackpressure(t *testing.T) {
	gate := make(chan struct{})
	surf := newGatedSurface(gate)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = surf

	var reqs atomic.Int32
	view := newView(func(*Cx) Element { return Div() })
	h := headless(t, view)
	var exec *threadedRenderExecutor
	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}, onRequest: func() { reqs.Add(1) }}
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = pw
		exec.registerWindow(h.w, pw.target)
		// Frame 1 enters Render and blocks on gate.
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	defer h.do(func() {
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		h.w.plat = nil
	})

	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("frame 1 did not enter render")
	}

	h.do(func() {
		// Frame 2 fills the pending slot.
		h.w.invalidate(view)
		h.w.produceFrame(true)

		// Simulate pure animation tick while pending slot is full: must backpressure.
		h.w.animOnly = true
		h.w.needsFrame = true
		beforeGen := h.w.presented.gen
		h.w.produceFrame(true)
		if !h.w.animBackpressured || h.w.presented.gen != beforeGen {
			t.Errorf("expected animBackpressured without commit: bp=%v gen=%d->%d",
				h.w.animBackpressured, beforeGen, h.w.presented.gen)
		}

		// Input / invalidation wakes an animBackpressured window immediately.
		h.w.markDirty()
		if h.w.animBackpressured || !h.w.needsFrame {
			t.Errorf("markDirty did not clear animBackpressured: bp=%v needs=%v", h.w.animBackpressured, h.w.needsFrame)
		}
		h.w.produceFrame(true) // replaces frame 2 in pending
		if h.w.presented.gen != beforeGen+1 {
			t.Error("input frame did not replace pending frame")
		}

		// Set animBackpressured again to test slot-emptying RequestFrame recovery.
		h.w.animOnly = true
		h.w.needsFrame = true
		h.w.produceFrame(true)
		if !h.w.animBackpressured {
			t.Error("expected second animBackpressured")
		}
	})

	reqsBefore := reqs.Load()
	close(gate)
	waitForCond(t, "animBackpressured resumed via RequestFrame", 2*time.Second, func() bool {
		var resumed bool
		h.do(func() {
			resumed = !h.w.animBackpressured && reqs.Load() > reqsBefore
		})
		return resumed
	})
}

func TestThreadedRenderPermissionRevocationAndResizeDrop(t *testing.T) {
	gate := make(chan struct{})
	surf := newGatedSurface(gate)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = surf

	view := newView(func(*Cx) Element { return Div() })
	h := headless(t, view)
	var exec *threadedRenderExecutor
	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = pw
		exec.registerWindow(h.w, pw.target)
		// First frame blocks on gate so we can queue a resize frame.
		h.w.width, h.w.height = 320, 240
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	defer h.do(func() {
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		h.w.plat = nil
	})

	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("frame 1 did not enter render")
	}

	h.do(func() {
		// Queue old-size pending frame, then hide window: pending frame must be revoked.
		h.w.invalidate(view)
		h.w.produceFrame(true)
		(*platformHandler)(h.w).VisibilityChanged(false)
		exec.drainReceipts()
		if exec.pendingFull(h.w) || !h.w.visualStale {
			t.Errorf("VisibilityChanged(false) did not revoke pending frame: pending=%v stale=%v",
				exec.pendingFull(h.w), h.w.visualStale)
		}

		// Show window again, submit size A into slot, then verify isFrameStillValid drops A when size B is pending.
		(*platformHandler)(h.w).VisibilityChanged(true)
		h.w.width, h.w.height = 400, 300
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})

	close(gate)
	waitForCond(t, "resized frame presented", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			ok = !h.w.visualStale
		})
		return ok
	})

	// Directly verify isFrameStillValid drops old-size frame when newer size is pending.
	h.do(func() {
		exec.mu.Lock()
		slot := exec.slots[h.w]
		slot.inFlight = true
		slot.inFlightPermitGen = slot.permitGen
		slot.inFlightSurfaceGen = slot.surfaceGen
		slot.inFlightEpoch = exec.deviceEpoch
		slot.hasPending = true
		slot.pending = renderSubmission{window: h.w, width: 500, height: 400}
		exec.mu.Unlock()
		oldSub := renderSubmission{window: h.w, width: 400, height: 300}
		if exec.isFrameStillValid(slot, oldSub) {
			t.Error("expected old-size frame to be dropped when newer-size frame is pending")
		}
		exec.mu.Lock()
		slot.inFlight = false
		slot.inFlightPermitGen = 0
		slot.inFlightSurfaceGen = 0
		slot.inFlightEpoch = 0
		slot.hasPending = false
		slot.pending = renderSubmission{}
		exec.mu.Unlock()
	})
}

func TestThreadedRenderMultiWindowScheduling(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	exec := newThreadedRenderExecutor(nil, nil)
	s1 := &renderWindowSlot{window: &windowRuntime{id: "w1"}, surface: &countingSurface{}, permitted: true}
	s2 := &renderWindowSlot{window: &windowRuntime{id: "w2"}, surface: &countingSurface{}, permitted: true}
	s3 := &renderWindowSlot{window: &windowRuntime{id: "w3"}, surface: &countingSurface{}, permitted: true}
	exec.slotList = []*renderWindowSlot{s1, s2, s3}

	// 1. Earliest Target wins when syncResize is false and none is starved.
	s1.hasPending, s1.pending = true, renderSubmission{target: base.Add(32 * time.Millisecond)}
	s2.hasPending, s2.pending = true, renderSubmission{target: base.Add(8 * time.Millisecond)}
	s3.hasPending, s3.pending = true, renderSubmission{target: base.Add(16 * time.Millisecond)}
	if got := exec.pickNextSlotLocked(); got != s2 {
		t.Fatalf("picked %s, want earliest-target s2", got.window.id)
	}

	// 2. Starvation threshold (>= 2 skipped rounds) overrides later Target.
	s1.skippedRounds = 2
	if got := exec.pickNextSlotLocked(); got != s1 {
		t.Fatalf("picked %s, want starved s1", got.window.id)
	}

	// 3. syncResize overrides both Target and starvation.
	s3.pending.setFlag(submitSyncResize, true)
	if got := exec.pickNextSlotLocked(); got != s3 {
		t.Fatalf("picked %s, want syncResize s3", got.window.id)
	}
}

func TestThreadedRenderLateReceiptAndDeviceRecovery(t *testing.T) {
	var (
		devMu   sync.Mutex
		devices []*webgputest.Device
	)
	backend := newWebGPUTestFactoryBackend(func() webgpu.Device {
		d := webgputest.New()
		d.Strict = true
		devMu.Lock()
		devices = append(devices, d)
		devMu.Unlock()
		return d
	})

	view := newView(func(*Cx) Element { return Div() })
	h := headless(t, view)
	var exec *threadedRenderExecutor
	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Kind: platform.SurfaceWayland, WaylandSurface: 1}}
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = pw
		exec.registerWindow(h.w, pw.target)
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	waitForCond(t, "initial frame on webgputest", 2*time.Second, func() bool {
		var ok bool
		h.do(func() { ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen })
		return ok
	})

	h.do(func() {
		// Bump deviceEpoch via recoverGPU; stale-epoch and stale-gen receipts must be ignored.
		oldGen := h.w.presented.gen
		h.app.recoverGPU()
		exec.drainReceipts()
		h.w.visualStale = true
		h.w.applyRenderReceipt(renderReceipt{
			window:      h.w,
			generation:  oldGen,
			deviceEpoch: h.app.deviceEpoch - 1,
			outcome:     renderPresented,
		}, false)
		if !h.w.visualStale {
			t.Error("stale deviceEpoch receipt cleared visualStale")
		}
		h.w.produceFrame(true)
	})

	waitForCond(t, "post-recovery frame presented", 2*time.Second, func() bool {
		var ok bool
		h.do(func() { ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen })
		return ok
	})

	h.do(func() {
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		h.w.plat = nil
	})
	devMu.Lock()
	defer devMu.Unlock()
	if len(devices) < 2 {
		t.Fatalf("expected >= 2 created devices across recovery, got %d", len(devices))
	}
	for i, d := range devices {
		if len(d.Violations) != 0 {
			t.Fatalf("device %d webgputest Strict violations: %v", i, d.Violations)
		}
	}
}

func TestThreadedRenderDeferredDestroyAndGracefulShutdown(t *testing.T) {
	plat := newFakeThreadedPlatform()
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(plat, fonts)
	dev := webgputest.New()
	dev.Strict = true
	backend := newWebGPUTestBackend(dev)
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec

	view := newView(func(*Cx) Element { return Div() })
	w := app.openHeadless(WindowOptions{}, view)
	pw := &fakeThreadedWindow{target: platform.SurfaceTarget{Kind: platform.SurfaceWayland, WaylandSurface: 1}}
	w.plat = pw
	exec.registerWindow(w, pw.target)
	w.produceFrame(true)

	// Pump until initial frame finishes so Close follows normal lifecycle.
	for i := 0; i < 20 && (w.visualStale || w.visualGen == 0); i++ {
		select {
		case fn := <-plat.work:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for initial render receipt")
		}
	}

	// Simulate platform Closed -> closeRuntime -> HoldDestroy + Quit barrier.
	(*platformHandler)(w).Closed()
	if !pw.held.Load() {
		t.Fatal("closeRuntime did not acquire DeferredDestroy hold")
	}
	if pw.released.Load() != 0 {
		t.Fatal("DeferredDestroy released before render thread closed gpuSurface")
	}
	plat.mu.Lock()
	quitsBefore := plat.quits
	plat.mu.Unlock()
	if quitsBefore != 0 {
		t.Fatalf("plat.Quit called before graceful exit barrier drained, quits=%d", quitsBefore)
	}

	// Drain UI work until Quit fires; verify releaseDestroy ran BEFORE plat.Quit.
	deadline := time.After(2 * time.Second)
	for {
		plat.mu.Lock()
		done := plat.quits == 1
		plat.mu.Unlock()
		if done {
			break
		}
		select {
		case fn := <-plat.work:
			fn()
		case <-deadline:
			t.Fatal("graceful exit barrier never called plat.Quit")
		}
	}
	if pw.released.Load() != 1 {
		t.Fatalf("releaseDestroy call count = %d, want 1 before Quit", pw.released.Load())
	}
	waitForCond(t, "render thread exit", 2*time.Second, exec.isStopped)
	exec.shutdown(nil)
	if len(dev.Violations) != 0 {
		t.Fatalf("webgputest Strict violations: %v", dev.Violations)
	}
}

func TestThreadedRenderIdleAndWaitSignal(t *testing.T) {
	plat := newFakeThreadedPlatform()
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(plat, fonts)
	gate := make(chan struct{})
	surf := newGatedSurface(gate)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = surf
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec

	w1 := app.openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
	w2 := app.openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
	w1.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	w2.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 2}}
	backend.surfaces[2] = &countingSurface{}
	exec.registerWindow(w1, w1.plat.Target())
	exec.registerWindow(w2, w2.plat.Target())

	w1.produceFrame(true)
	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("w1 frame did not enter render")
	}

	// Submit a frame for w2 while waitForReceiptOnUI waits only on w1's generation
	// without running plat.work (proving waitForReceiptOnUI does not depend on App.Post).
	w2.produceFrame(true)
	time.AfterFunc(15*time.Millisecond, func() { close(gate) })
	if !exec.waitForReceiptOnUI(w1, w1.presented.gen, 2*time.Second) {
		t.Fatal("waitForReceiptOnUI returned false before target generation receipt arrived")
	}
	if w1.visualGen != w1.presented.gen {
		t.Fatalf("w1 visualGen=%d, want %d", w1.visualGen, w1.presented.gen)
	}
	exec.shutdown(nil)
	surf.mu.Lock()
	idleRenders := len(surf.renders)
	surf.mu.Unlock()
	if idleRenders != 1 {
		t.Fatalf("idle render thread ran extra renders: got %d, want 1", idleRenders)
	}
}

func BenchmarkThreadedFrameHandoff(b *testing.B) {
	drainAppQueue := func(app *App) {
		app.mu.Lock()
		app.queue, app.drainQueue = app.drainQueue[:0], app.queue
		q := app.drainQueue
		app.mu.Unlock()
		for i, fn := range q {
			fn()
			q[i] = nil
		}
		app.drainQueue = q[:0]
	}

	run := func(b *testing.B, replacePending bool) {
		gate := make(chan struct{})
		surf := newGatedSurface(gate)
		fonts, err := text.NewFontSystem(text.Options{})
		if err != nil {
			b.Fatal(err)
		}
		app := newApp(nil, fonts)
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf
		exec := newThreadedRenderExecutor(app, backend)
		app.executor = exec
		w := app.openHeadless(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
		w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		exec.registerWindow(w, w.plat.Target())
		// Put one frame onto the render thread blocked on gate so steady-state
		// benchmarks measure the pure UI <-> executor <-> App.queue handoff at 0 allocs/op.
		w.produceFrame(true)
		select {
		case <-surf.enterRender:
		case <-time.After(time.Second):
			b.Fatal("warmup render did not start")
		}
		defer func() {
			close(gate)
			exec.shutdown(nil)
			drainAppQueue(app)
		}()

		f := w.presented
		sub := w.submission(f)
		// Warm up both executor receipt buffers and App post/drain queues.
		for range 8 {
			exec.submit(sub, nil)
			exec.mu.Lock()
			exec.pushReceiptLocked(renderReceipt{
				window:      w,
				generation:  f.gen,
				deviceEpoch: exec.deviceEpoch,
				outcome:     renderPresented,
				flags:       receiptSlotFreed,
			})
			exec.mu.Unlock()
			app.post(exec.postDrain)
			drainAppQueue(app)
		}
		exec.mu.Lock()
		slot := exec.slots[w]
		exec.mu.Unlock()

		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if replacePending {
				exec.mu.Lock()
				slot.pending = sub
				slot.hasPending = true
				exec.mu.Unlock()
				// Replacing a full pending slot exercises pushReceiptLocked + App.post(e.postDrain) + drainAppQueue.
				exec.submit(sub, nil)
				drainAppQueue(app)
				continue
			}
			exec.mu.Lock()
			slot.hasPending = false
			exec.mu.Unlock()
			exec.submit(sub, nil)
			exec.mu.Lock()
			needWake := exec.pushReceiptLocked(renderReceipt{
				window:      w,
				generation:  f.gen,
				deviceEpoch: exec.deviceEpoch,
				outcome:     renderPresented,
				flags:       receiptSlotFreed,
			})
			exec.mu.Unlock()
			if needWake {
				app.post(exec.postDrain)
			}
			w.visualStale = true
			w.visualGen = 0
			drainAppQueue(app)
		}
	}

	b.Run("SubmitAndDrain", func(b *testing.B) { run(b, false) })
	b.Run("ReplacePending", func(b *testing.B) { run(b, true) })
}

func TestThreadedRenderScrollbarFlashConsumedOnHandoff(t *testing.T) {
	gate := make(chan struct{})
	surf := newGatedSurface(gate)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = surf

	showProbe := true
	var scrollProbe Ref
	view := newView(func(*Cx) Element {
		children := []Element{Text("header")}
		if showProbe {
			children = append(children, Div().ID("scroll-probe").Ref(&scrollProbe).
				Width(150).Height(100).Shrink(0).OverflowScroll().
				Child(Div().Width(400).Height(600).Shrink(0)))
		}
		return Div().ID("root").Column().Child(children...)
	})
	h := NewHeadless(view, HeadlessOptions{Width: 300, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	h.Advance(scrollbarIdle)

	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
		h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	})
	defer func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
		h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
			h.w.plat = nil
		})
	}()

	// Trigger Ref + ID flash requests on f1, which hands off and blocks on gate.
	h.do(func() {
		cx := &Cx{w: h.w, view: view}
		scrollProbe.FlashScrollbars(cx)
		cx.FlashScrollbars("root/scroll-probe")
	})

	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("render thread did not receive f1")
	}

	// While f1 has not produced a receipt yet, handoff must have already consumed
	// and validated its flash queue, then commit f2 with scroll-probe removed.
	h.do(func() {
		if n := len(h.w.scrollbarFlashes); n != 0 {
			t.Errorf("expected f1 flashes consumed at async handoff, got %d remaining", n)
		}
		showProbe = false
		h.w.invalidate(view)
	})

	close(gate)
	waitForCond(t, "f2 presented after gate release", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen
		})
		return ok
	})

	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors after async handoff flash & removal: %v", errs)
	}
	var flashesLeft int
	var visualPending bool
	h.do(func() {
		flashesLeft = len(h.w.scrollbarFlashes)
		visualPending = h.w.scrollbarVisualPending
	})
	if flashesLeft != 0 || visualPending {
		t.Fatalf("expected clean scrollbar state after f2 present, got flashes=%d visualPending=%v",
			flashesLeft, visualPending)
	}
}

type hostSyncTestWindow struct {
	fakeThreadedWindow
	mu        sync.Mutex
	snapshots map[string]platform.HostImage
	captures  map[string]platform.HostImage
	events    []hostCompletionEvent
}

type hostCompletionEvent struct {
	x         float32
	presented bool
}

func (w *hostSyncTestWindow) SupportsHost(k platform.HostKind) bool { return k == platform.HostWebView }

func (w *hostSyncTestWindow) HostSnapshot(id string) platform.HostImage {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.snapshots[id]
}

func (w *hostSyncTestWindow) CaptureHost(id string, done func(platform.HostImage)) {
	w.mu.Lock()
	img := w.captures[id]
	w.mu.Unlock()
	done(img)
}

func (w *hostSyncTestWindow) BeginHostFrame(specs []platform.HostSpec) func(bool) {
	var x float32
	if len(specs) > 0 {
		x = specs[0].Rect.X
	}
	return func(presented bool) {
		w.mu.Lock()
		w.events = append(w.events, hostCompletionEvent{x: x, presented: presented})
		w.mu.Unlock()
	}
}

func (w *hostSyncTestWindow) eventList() []hostCompletionEvent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.events)
}

func TestThreadedRenderHostFramePairing(t *testing.T) {
	var gateMu sync.Mutex
	gate := make(chan struct{})
	close(gate)
	nextGate := func(block bool) chan struct{} {
		gateMu.Lock()
		defer gateMu.Unlock()
		ch := make(chan struct{})
		if !block {
			close(ch)
		}
		gate = ch
		return ch
	}

	surf := &gatedSurface{enterRender: make(chan uint64, 16)}
	backend := newFakeScriptedBackend()
	stepSurf := &dynamicGatedSurface{
		getGate: func() chan struct{} {
			gateMu.Lock()
			defer gateMu.Unlock()
			return gate
		},
		inner: surf,
	}
	backend.surfaces[1] = stepSurf

	x := float32(10)
	view := newView(func(*Cx) Element {
		return Div().ID("root").Size(300).Child(WebView("web").Absolute().Left(x).Size(100))
	})
	h := NewHeadless(view, HeadlessOptions{Width: 300, Height: 240, ManualClock: true})
	defer h.Close()

	hw := &hostSyncTestWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}}
	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = hw
		exec.registerWindow(h.w, hw.target)
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	defer h.do(func() {
		gateMu.Lock()
		select {
		case <-gate:
		default:
			close(gate)
		}
		gateMu.Unlock()
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		h.w.plat = nil
	})

	waitForCond(t, "initial host frame presented", 2*time.Second, func() bool {
		return len(hw.eventList()) == 1
	})
	if evs := hw.eventList(); !evs[0].presented || evs[0].x != 10 {
		t.Fatalf("unexpected initial host completion: %+v", evs)
	}

	// Skipped frame fires end(false), then retry fires end(true).
	h.do(func() {
		surf.mu.Lock()
		surf.nextErr = errSkipped
		surf.mu.Unlock()
		x = 20
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	waitForCond(t, "skipped host completion", 2*time.Second, func() bool {
		return len(hw.eventList()) == 2
	})
	if evs := hw.eventList(); evs[1] != (hostCompletionEvent{x: 20, presented: false}) {
		t.Fatalf("skipped host completion = %+v, want {20 false}", evs[1])
	}
	h.do(func() {
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
	})
	waitForCond(t, "retried host completion", 2*time.Second, func() bool {
		return len(hw.eventList()) == 3
	})
	if evs := hw.eventList(); evs[2] != (hostCompletionEvent{x: 20, presented: true}) {
		t.Fatalf("retried host completion = %+v, want {20 true}", evs[2])
	}

	// Block f3 (x=30) in flight, then submit f4 (x=40) and replace with f5 (x=50).
	// Neither f4's replacement nor f3's stale completion may roll back or fire.
	curGate := nextGate(true)
	for len(surf.enterRender) > 0 {
		<-surf.enterRender
	}
	h.do(func() {
		x = 30
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("render thread did not enter f3")
	}
	h.do(func() {
		x = 40
		h.w.invalidate(view)
		h.w.produceFrame(true)
		x = 50
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	close(curGate)

	waitForCond(t, "latest host frame x=50 completed", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen
		})
		return ok && len(hw.eventList()) == 4
	})
	evs := hw.eventList()
	if len(evs) != 4 || evs[3] != (hostCompletionEvent{x: 50, presented: true}) {
		t.Fatalf("unexpected host completion sequence %+v, want only {50 true} after replacement", evs)
	}
	var slotsClean bool
	h.do(func() {
		slotsClean = h.w.hostFrames[0].end == nil && h.w.hostFrames[1].end == nil &&
			h.w.hostFrames[0].gen == 0 && h.w.hostFrames[1].gen == 0
	})
	if !slotsClean {
		t.Fatal("hostFrames 2-slot table not cleared after completion")
	}
}

type dynamicGatedSurface struct {
	getGate func() chan struct{}
	inner   *gatedSurface
}

func (s *dynamicGatedSurface) Configure(w, h int) error { return s.inner.Configure(w, h) }
func (s *dynamicGatedSurface) Close()                   { s.inner.Close() }
func (s *dynamicGatedSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	s.inner.gate = s.getGate()
	return s.inner.Render(sc, r)
}

func TestThreadedRenderAsyncScreenshotAndHostTextureRelease(t *testing.T) {
	testexcl.Exclusive(t)
	dev := webgputest.New()
	dev.Strict = true
	backend := newWebGPUTestBackend(dev)

	shotEntered := make(chan struct{}, 4)
	shotGate := make(chan struct{})
	backend.onRenderImage = func(*scene.Scene) {
		select {
		case shotEntered <- struct{}{}:
		default:
		}
		<-shotGate
	}

	snapPix := image.NewRGBA(image.Rect(0, 0, 8, 8))
	snapPix.SetRGBA(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})

	shotPix := image.NewRGBA(image.Rect(0, 0, 8, 8))
	shotPix.SetRGBA(0, 0, color.RGBA{R: 200, G: 100, B: 50, A: 255})

	view := newView(func(*Cx) Element {
		return Div().ID("root").Column().Size(240).
			Child(
				Div().ID("panel").Width(120).Height(80).
					Child(WebView("snap_wv").Absolute().Left(0).Top(0).Width(100).Height(60)).
					Child(Anchored(Div().ID("cover").Absolute().Left(0).Top(0).Width(120).Height(80).Background(RGB(0x111111))).PassThrough()),
				WebView("live_wv").Width(100).Height(60),
			)
	})
	h := NewHeadless(view, HeadlessOptions{Width: 240, Height: 240, ManualClock: true})
	defer h.Close()

	hw := &hostSyncTestWindow{
		fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}},
		snapshots: map[string]platform.HostImage{
			"root/panel/snap_wv": {
				Pixels: snapPix,
			},
		},
		captures: map[string]platform.HostImage{
			"root/live_wv": {
				Pixels: shotPix,
			},
		},
	}

	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = hw
		exec.registerWindow(h.w, hw.target)
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	defer func() {
		select {
		case <-shotGate:
		default:
			close(shotGate)
		}
		h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
			h.w.plat = nil
		})
	}()

	waitForCond(t, "snapshot frame rendered on render thread", 2*time.Second, func() bool {
		var ok bool
		h.do(func() { ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen })
		return ok
	})

	// Extract the real host texture key tracked by the presented scene & slot.hostImages.
	var snapKey uint64
	h.do(func() {
		if h.w.presented != nil && h.w.presented.scene != nil {
			for _, im := range h.w.presented.scene.Images {
				if im.Host {
					snapKey = im.Key
					break
				}
			}
		}
	})
	if snapKey == 0 {
		t.Fatal("presented scene did not record a real Host image key for snap_wv")
	}

	ac := h.Agent()
	if _, err := ac.Hello(agent.HelloParams{Client: "test"}); err != nil {
		t.Fatal(err)
	}

	type shotRes struct {
		res agent.ScreenshotResult
		err error
	}
	shotCh := make(chan shotRes, 1)
	go func() {
		res, err := ac.Screenshot(agent.ScreenshotParams{})
		shotCh <- shotRes{res, err}
	}()

	select {
	case <-shotEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("renderScreenshot did not enter render thread")
	}

	// While RenderImage is blocked on the render thread, the UI thread & Agent
	// Observe must stay completely responsive.
	start := time.Now()
	obs, obsErr := ac.Observe(agent.ObserveParams{})
	if obsErr != nil || obs.Window == "" {
		t.Fatalf("Agent Observe while screenshot blocked failed: %v", obsErr)
	}
	if time.Since(start) > 250*time.Millisecond {
		t.Fatalf("Agent Observe took %v while render thread was blocked", time.Since(start))
	}

	close(shotGate)
	sr := <-shotCh
	if sr.err != nil {
		t.Fatalf("Agent Screenshot failed: %v", sr.err)
	}
	if sr.res.Width != 240 || sr.res.Height != 240 || len(sr.res.PNG) == 0 {
		t.Fatalf("unexpected screenshot result: %dx%d png=%d", sr.res.Width, sr.res.Height, len(sr.res.PNG))
	}

	backend.mu.Lock()
	released := slices.Clone(backend.released)
	renderImgs := backend.renderImgs
	backend.mu.Unlock()
	if renderImgs != 1 {
		t.Fatalf("renderImage calls = %d, want 1", renderImgs)
	}
	if len(released) == 0 {
		t.Fatal("expected temporary shot host texture to be released on render thread")
	}
	if slices.Contains(released, snapKey) {
		t.Fatalf("active window host image key %d was wrongly released: %v", snapKey, released)
	}
	if err := dev.Fault(); err != nil {
		t.Fatalf("webgputest device fault: %v", err)
	}
}

func TestThreadedRenderDeviceOpenFailureAndRecoveryRateLimit(t *testing.T) {
	t.Run("create_surface_error_and_ready_drain", func(t *testing.T) {
		surf := newGatedSurface(nil)
		var allow atomic.Bool
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf

		wrapped := &failFirstBackend{
			inner: backend,
			failIf: func() error {
				if !allow.Load() {
					return errors.New("adapter unavailable")
				}
				return nil
			},
		}

		label := "queued"
		view := newView(func(*Cx) Element { return Text(label).ID("txt") })
		h := NewHeadless(view, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, wrapped)
			h.app.executor = exec
			h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
		})
		defer func() {
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
			})
		}()

		// Wait for cmdCreateSurface failure receipt to reach OnError.
		waitForCond(t, "create surface failure reported", 2*time.Second, func() bool {
			return len(h.Errors()) > 0
		})
		if errs := h.Errors(); !strings.Contains(errs[0].Error(), "adapter unavailable") {
			t.Fatalf("unexpected surface error: %v", errs)
		}

		// Commit a logical frame while device/surface is not ready; it stays in
		// the pending slot until recovery provides a surface.
		allow.Store(true)
		var pending, stale bool
		h.do(func() {
			h.w.offThreadSurface = true
			label = "ready-now"
			h.w.invalidate(view)
			h.w.produceFrame(true)
			pending = exec.pendingFull(h.w)
			stale = h.w.visualStale
			if h.w.presented.sem.Find("txt").Label != "ready-now" {
				t.Error("logical frame did not commit while surface missing")
			}
		})
		if !pending || !stale {
			t.Fatalf("expected frame waiting in pending slot (pending=%v stale=%v)", pending, stale)
		}
		h.do(func() {
			h.app.deviceEpoch++
			exec.recoverDevice([]windowTargetSnapshot{{window: h.w, target: platform.SurfaceTarget{WaylandSurface: 1}}})
		})
		waitForCond(t, "queued frame presented after recovery", 2*time.Second, func() bool {
			var ok bool
			h.do(func() { ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen })
			return ok
		})
	})

	t.Run("recovery_rate_limit_stops_after_3_resets", func(t *testing.T) {
		backend := newWebGPUTestFactoryBackend(func() webgpu.Device {
			d := webgputest.New()
			d.Strict = true
			d.FailSubmission = 1
			return d
		})
		countBackend := &countingResetBackend{inner: backend}

		view := newView(func(*Cx) Element { return Div().ID("box").Size(100) })
		h := NewHeadless(view, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, countBackend)
			h.app.executor = exec
			h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
		})
		defer h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
			h.w.plat = nil
		})

		h.do(func() {
			h.w.markDirty()
			h.w.produceFrame(true)
		})

		waitForCond(t, "fatal device-lost give-up and window close", 2*time.Second, func() bool {
			for _, err := range h.Errors() {
				var ge *GPUError
				if errors.As(err, &ge) && ge.Stage == GPUStageDeviceLost && strings.Contains(err.Error(), "keeps failing") {
					return true
				}
			}
			return false
		})

		// Wait for shutdown triggered by closing the last window to finish.
		waitForCond(t, "executor stopped on fatal close", 2*time.Second, func() bool {
			return exec.shutdownStopped()
		})

		// 3 recovery resets + 1 final shutdown cleanup reset.
		if got := countBackend.resets.Load(); got != 4 {
			t.Fatalf("resets = %d, want 4 (3 recovery resets + 1 shutdown reset)", got)
		}
		var offThread, closed bool
		var fatalErr *GPUError
		h.do(func() {
			offThread = h.w.offThreadSurface
			closed = h.w.closed
			fatalErr = h.app.gpuFatalErr
		})
		if offThread {
			t.Fatal("expected offThreadSurface cleared after giving up GPU recovery")
		}
		if !closed {
			t.Fatal("expected window closed after giving up GPU recovery (ADR-056 §4.5)")
		}
		if fatalErr == nil || fatalErr.Stage != GPUStageDeviceLost {
			t.Fatalf("gpuFatalErr = %v, want GPUStageDeviceLost", fatalErr)
		}
	})
}

type failFirstBackend struct {
	inner  *fakeScriptedBackend
	failIf func() error
}

func (b *failFirstBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	if b.failIf != nil {
		if err := b.failIf(); err != nil {
			return nil, err
		}
	}
	return b.inner.newSurface(t)
}
func (b *failFirstBackend) failed() bool { return b.inner.failed() }
func (b *failFirstBackend) reset()       { b.inner.reset() }

type countingResetBackend struct {
	inner  gpuBackend
	resets atomic.Int32
}

func (b *countingResetBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	return b.inner.newSurface(t)
}
func (b *countingResetBackend) failed() bool { return b.inner.failed() }
func (b *countingResetBackend) reset() {
	b.resets.Add(1)
	b.inner.reset()
}

type inlineReqFakePlatform struct {
	*fakeThreadedPlatform
	requireInline bool
	created       []*inlineReqFakeWindow
}

func (p *inlineReqFakePlatform) RequiresInlinePresentation() bool { return p.requireInline }
func (p *inlineReqFakePlatform) NewWindow(_ platform.WindowOptions, _ platform.Handler) (platform.Window, error) {
	w := &inlineReqFakeWindow{
		fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: uintptr(len(p.created) + 1)}},
		requireInline:      p.requireInline,
	}
	p.created = append(p.created, w)
	return w, nil
}

type inlineReqFakeWindow struct {
	fakeThreadedWindow
	requireInline bool
}

func (w *inlineReqFakeWindow) RequiresInlinePresentation() bool { return w.requireInline }

func TestThreadedRenderInlineFallbackForHostTransactions(t *testing.T) {
	var (
		devMu   sync.Mutex
		devices []*webgputest.Device
	)
	backend := newWebGPUTestFactoryBackend(func() webgpu.Device {
		d := webgputest.New()
		d.Strict = true
		devMu.Lock()
		devices = append(devices, d)
		devMu.Unlock()
		return d
	})

	t.Run("selectRenderExecutor_honors_RequiresInlinePresentation", func(t *testing.T) {
		app := newApp(&inlineReqFakePlatform{fakeThreadedPlatform: newFakeThreadedPlatform(), requireInline: true}, nil)
		app.gpu = backend
		if exec := selectRenderExecutor(app, true); exec.deferConfigure() {
			t.Fatalf("expected inlineRenderExecutor when platform requires inline presentation, got %T", exec)
		}
		app.plat.(*inlineReqFakePlatform).requireInline = false
		exec := selectRenderExecutor(app, true)
		if !exec.deferConfigure() {
			t.Fatalf("expected threadedRenderExecutor when inline requirement is false, got %T", exec)
		}
		exec.shutdown(nil)
	})

	t.Run("OpenWindow_falls_back_to_inline_on_transaction_window", func(t *testing.T) {
		devMu.Lock()
		devices = nil
		devMu.Unlock()

		p := &inlineReqFakePlatform{fakeThreadedPlatform: newFakeThreadedPlatform()}
		fonts, err := text.NewFontSystem(text.Options{System: false})
		if err != nil {
			t.Fatal(err)
		}
		app := newApp(p, fonts)
		app.gpu = backend
		app.executor = selectRenderExecutor(app, true)
		threadedExec, ok := app.executor.(*threadedRenderExecutor)
		if !ok {
			t.Fatalf("expected *threadedRenderExecutor, got %T", app.executor)
		}

		view := newView(func(*Cx) Element { return Div().Size(100) })
		w1 := app.OpenWindow(WindowOptions{Width: 200, Height: 120}, view)
		if !w1.rt.offThreadSurface {
			t.Fatal("w1 did not start on threaded executor")
		}
		// Ensure render thread creates w1's surface before triggering fallback.
		waitForCond(t, "w1 surface created on render thread", 2*time.Second, func() bool {
			threadedExec.mu.Lock()
			slot := threadedExec.slots[w1.rt]
			ready := slot != nil && slot.surface != nil
			threadedExec.mu.Unlock()
			return ready
		})

		// Now open a window whose platform reports RequiresInlinePresentation() == true.
		p.requireInline = true
		w2 := app.OpenWindow(WindowOptions{Width: 200, Height: 120}, view)

		if app.executor.deferConfigure() {
			t.Fatal("app executor did not fall back to inline")
		}
		if !threadedExec.isStopped() {
			t.Fatal("previous threaded executor was not stopped during fallback")
		}
		if w1.rt.offThreadSurface || w2.rt.offThreadSurface {
			t.Fatal("windows kept offThreadSurface after inline fallback")
		}
		if w1.rt.surface == nil || w2.rt.surface == nil {
			t.Fatalf("windows missing inline surfaces after fallback: w1=%v w2=%v", w1.rt.surface, w2.rt.surface)
		}

		// Clean up both windows and backend on UI thread.
		app.shutdown()
		devMu.Lock()
		devs := slices.Clone(devices)
		devMu.Unlock()
		if len(devs) < 2 {
			t.Fatalf("expected distinct GPU devices for threaded and inline phases, got %d", len(devs))
		}
		for i, d := range devs {
			if len(d.Violations) != 0 {
				t.Fatalf("device %d recorded strict violations after fallback shutdown: %v", i, d.Violations)
			}
		}
	})
}

type hookPresentationFrame struct {
	before func()
}

func (h hookPresentationFrame) BeforePresent() {
	if h.before != nil {
		h.before()
	}
}

type hookPresentWindow struct {
	fakeThreadedWindow
	beforePresent func()
}

func (w *hookPresentWindow) PreparePresent() platform.PresentationFrame {
	return hookPresentationFrame{before: w.beforePresent}
}
func (w *hookPresentWindow) CompletePresent(platform.PresentationFrame, bool) {}

func TestThreadedRenderSurfaceValidatorAbortsOldSizeBeforePresent(t *testing.T) {
	baseDev := webgputest.New()
	baseDev.Strict = true

	enteredFirstPresent := make(chan struct{}, 1)
	unblockFirstPresent := make(chan struct{})
	var firstFrameSuperseded atomic.Bool
	var beforePresentCount atomic.Int32

	dev := &blockingAcquireDevice{
		Device: baseDev,
		onCurrentTexture: func() {
			if firstFrameSuperseded.CompareAndSwap(true, false) {
				close(enteredFirstPresent)
				<-unblockFirstPresent
			}
		},
	}
	backend := newWebGPUTestBackend(dev)

	view := newView(func(*Cx) Element { return Div().Size(100) })
	h := NewHeadless(view, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
	defer h.Close()

	hw := &hookPresentWindow{
		fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}},
		beforePresent: func() {
			beforePresentCount.Add(1)
		},
	}

	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = hw
		exec.registerWindow(h.w, hw.target)
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})
	defer func() {
		select {
		case <-unblockFirstPresent:
		default:
			close(unblockFirstPresent)
		}
		h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
			h.w.plat = nil
		})
	}()

	waitForCond(t, "initial frame presented", 2*time.Second, func() bool {
		var ok bool
		h.do(func() { ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen })
		return ok
	})

	// Pause inside real webgpu Device.CurrentTexture for size 200x120 so we can
	// supersede it with size 320x240 and verify SetNextValidator aborts before Present.
	dev.Acquisitions = []webgputest.Acquisition{
		{Status: webgpu.SurfaceStatusOptimal, WithTexture: true},
	}
	baseCalls := len(dev.Calls)
	h.do(func() {
		firstFrameSuperseded.Store(true)
		h.w.width, h.w.height = 200, 120
		h.w.invalidate(view)
		h.w.produceFrame(true)
	})

	select {
	case <-enteredFirstPresent:
	case <-time.After(2 * time.Second):
		t.Fatal("render thread did not enter CurrentTexture for frame 200x120")
	}

	// Queue a newer size while the old-size frame is blocked inside CurrentTexture.
	countBeforeSupersede := beforePresentCount.Load()
	h.do(func() {
		(*platformHandler)(h.w).Resized(320, 240, 1)
		h.w.produceFrame(true)
	})
	close(unblockFirstPresent)

	waitForCond(t, "new size 320x240 presented", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen && h.w.width == 320 && h.w.height == 240
		})
		return ok
	})
	// Only the new 320x240 frame should have reached BeforePresent after superseding.
	if delta := beforePresentCount.Load() - countBeforeSupersede; delta != 1 {
		t.Fatalf("BeforePresent delta = %d, want 1 (old size aborted before Present)", delta)
	}
	h.do(func() {
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		h.w.plat = nil
	})
	if len(dev.Calls) <= baseCalls || len(dev.Violations) != 0 {
		t.Fatalf("unexpected webgputest state: calls=%d violations=%v", len(dev.Calls), dev.Violations)
	}
}

type blockingAcquireDevice struct {
	*webgputest.Device
	onCurrentTexture func()
}

func (d *blockingAcquireDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	if d.onCurrentTexture != nil {
		d.onCurrentTexture()
	}
	return d.Device.CurrentTexture(s)
}

func TestThreadedRenderSyncResizeBoundedWait(t *testing.T) {
	testexcl.Exclusive(t)
	t.Run("waits_for_matching_gen_defers_callbacks_and_applies_peer_receipts", func(t *testing.T) {
		gate := make(chan struct{})
		surf1 := newGatedSurface(gate)
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf1
		backend.surfaces[2] = newGatedSurface(nil)

		view1 := newView(func(*Cx) Element { return Div().Size(100) })
		view2 := newView(func(*Cx) Element { return Div().Size(80) })
		h := NewHeadless(view1, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		var w2 *windowRuntime
		var shotDone atomic.Bool
		var closeGate sync.Once
		unlockGate := func() { closeGate.Do(func() { close(gate) }) }
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			h.app.executor = exec
			h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
			h.w.display.Interval = 50 * time.Millisecond // won't hit timeout before release
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})

			w2 = newWindowRuntime(h.app, "w2", WindowOptions{Width: 160, Height: 120}, view2)
			h.app.windows = append(h.app.windows, w2)
			w2.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 2}}
			exec.registerWindow(w2, platform.SurfaceTarget{WaylandSurface: 2})
			w2.produceFrame(true)
			w2.visualStale = true
			w2.visualGen = 0
		})
		defer func() {
			unlockGate()
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
				if w2 != nil {
					w2.plat = nil
				}
			})
		}()

		// Queue a peer receipt and a reentrant screenshot callback onto the receipt queue
		// before triggering SyncResize on h.w.
		var w2Gen uint64
		h.do(func() {
			w2Gen = w2.presented.gen
			w2.visualStale = true
			w2.visualGen = 0
		})
		go func() {
			select {
			case <-surf1.enterRender:
			case <-time.After(time.Second):
				return
			}
			exec.mu.Lock()
			exec.pushReceiptLocked(renderReceipt{
				window:      w2,
				generation:  w2Gen,
				deviceEpoch: exec.deviceEpoch,
				outcome:     renderPresented,
			})
			exec.pushReceiptLocked(renderReceipt{
				window:     h.w,
				onShotDone: func(*image.RGBA, error) { shotDone.Store(true) },
			})
			exec.mu.Unlock()
			exec.notifyUI(true)
			time.Sleep(10 * time.Millisecond)
			unlockGate()
		}()

		var peerUpdatedDuringWait, shotDeferredDuringWait bool
		h.do(func() {
			h.w.width, h.w.height = 240, 140
			h.w.invalidate(view1)
			(*platformHandler)(h.w).Frame(platform.FrameInfo{SyncResize: true})
			peerUpdatedDuringWait = !w2.visualStale && w2.visualGen == w2Gen
			shotDeferredDuringWait = !shotDone.Load()
			if h.w.visualGen < h.w.presented.gen {
				t.Errorf("sync resize returned before visualGen reached presented gen (%d < %d)",
					h.w.visualGen, h.w.presented.gen)
			}
		})
		if !peerUpdatedDuringWait {
			t.Fatal("peer window receipt was not applied while waiting for SyncResize")
		}
		if !shotDeferredDuringWait {
			t.Fatal("reentrant screenshot callback fired inside waitSyncResize instead of being deferred")
		}
		waitForCond(t, "deferred screenshot callback delivered after sync wait", 2*time.Second, func() bool {
			h.do(func() { exec.drainReceipts() })
			return shotDone.Load()
		})
	})

	t.Run("bounds_wait_to_refresh_interval_and_skips_when_false", func(t *testing.T) {
		gate := make(chan struct{})
		surf := newGatedSurface(gate)
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf

		view := newView(func(*Cx) Element { return Div().Size(100) })
		h := NewHeadless(view, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			h.app.executor = exec
			h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
			h.w.display.Interval = 20 * time.Millisecond
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
		})
		defer func() {
			close(gate)
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
			})
		}()

		var nonSyncElapsed, syncElapsed time.Duration
		h.do(func() {
			h.w.invalidate(view)
			t0 := time.Now()
			(*platformHandler)(h.w).Frame(platform.FrameInfo{SyncResize: false})
			nonSyncElapsed = time.Since(t0)

			h.w.width = 250
			h.w.invalidate(view)
			t1 := time.Now()
			(*platformHandler)(h.w).Frame(platform.FrameInfo{SyncResize: true})
			syncElapsed = time.Since(t1)
		})
		if nonSyncElapsed > 15*time.Millisecond {
			t.Fatalf("non-SyncResize blocked UI thread for %v", nonSyncElapsed)
		}
		if syncElapsed < 15*time.Millisecond || syncElapsed > 150*time.Millisecond {
			t.Fatalf("bounded SyncResize elapsed = %v, want ~20ms (bounded)", syncElapsed)
		}
	})
}

type nonDeferredWindow struct {
	fakeThreadedWindow
}

func (*nonDeferredWindow) HoldDestroy() func() { return nil }

func TestThreadedRenderBoundedStopAndAbandonOnExternalDestroy(t *testing.T) {
	testexcl.Exclusive(t)
	t.Run("completes_within_bound_when_render_thread_healthy", func(t *testing.T) {
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = newGatedSurface(nil)

		view := newView(func(*Cx) Element { return Div().Size(100) })
		h := NewHeadless(view, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			h.app.executor = exec
			h.w.plat = &nonDeferredWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}}
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
			h.w.invalidate(view)
			h.w.produceFrame(true)
		})
		waitForCond(t, "surface active before close", 2*time.Second, func() bool {
			var ok bool
			h.do(func() { ok = h.w.visualGen > 0 })
			return ok
		})
		t0 := time.Now()
		h.do(func() {
			h.w.closeRuntime()
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
		})
		if elapsed := time.Since(t0); elapsed > 150*time.Millisecond {
			t.Fatalf("bounded stop took %v when healthy", elapsed)
		}
		backend.surfaces[1].(*gatedSurface).mu.Lock()
		closed := backend.surfaces[1].(*gatedSurface).closed
		backend.surfaces[1].(*gatedSurface).mu.Unlock()
		if !closed {
			t.Fatal("surface was not closed during bounded stop")
		}
	})

	t.Run("abandons_surface_after_timeout_when_gpu_blocked", func(t *testing.T) {
		gate := make(chan struct{})
		surf := newGatedSurface(gate)
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf

		view := newView(func(*Cx) Element { return Div().Size(100) })
		h := NewHeadless(view, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			h.app.executor = exec
			h.w.plat = &nonDeferredWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}}
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
			h.w.invalidate(view)
			h.w.produceFrame(true)
		})

		select {
		case <-surf.enterRender:
		case <-time.After(2 * time.Second):
			t.Fatal("render thread did not block on gate")
		}

		var stopped bool
		h.do(func() {
			stopped = exec.stopWindowBounded(h.w, 25*time.Millisecond)
		})
		if stopped {
			t.Fatal("expected stopWindowBounded to time out while render thread blocked")
		}
		exec.mu.Lock()
		abandoned := exec.slots[h.w].abandoned
		exec.mu.Unlock()
		if !abandoned {
			t.Fatal("slot was not marked abandoned after bounded stop timeout")
		}

		// Unblocking the GPU thread now must not close the abandoned native surface.
		close(gate)
		h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
		})
		surf.mu.Lock()
		surfClosed := surf.closed
		surf.mu.Unlock()
		if surfClosed {
			t.Fatal("abandoned surface Close() called after timeout (unsafe for destroyed native window)")
		}
	})
}

type threadedFakeTray struct{}

func (*threadedFakeTray) Update(platform.TraySpec) {}
func (*threadedFakeTray) Close()                   {}

type threadedFakeTrayPanel struct {
	*fakeThreadedWindow
	h       platform.Handler
	w, ht   float32
	shows   int
	hides   int
	resizes int
	closed  bool
}

func (p *threadedFakeTrayPanel) Size() (float32, float32, float32) {
	if p.w > 0 && p.ht > 0 {
		return p.w, p.ht, 1
	}
	return 320, 240, 1
}

func (p *threadedFakeTrayPanel) ShowAtTray(*platform.TrayAnchor) {
	p.shows++
	p.h.VisibilityChanged(true)
}

func (p *threadedFakeTrayPanel) HidePanel() {
	p.hides++
	p.h.VisibilityChanged(false)
}

func (p *threadedFakeTrayPanel) SetContentSize(w, h float32) {
	p.w, p.ht = w, h
	p.resizes++
}

func (p *threadedFakeTrayPanel) Close() {
	if !p.closed {
		p.closed = true
		p.h.Closed()
	}
}

type threadedFakeTrayPanelPlatform struct {
	*fakeThreadedPlatform
	lastPanel *threadedFakeTrayPanel
}

func (*threadedFakeTrayPanelPlatform) DarkAppearance() bool { return false }
func (*threadedFakeTrayPanelPlatform) TrayAvailable() bool  { return true }

func (*threadedFakeTrayPanelPlatform) NewTray(platform.TraySpec, platform.TrayHandler) (platform.Tray, error) {
	return &threadedFakeTray{}, nil
}

func (p *threadedFakeTrayPanelPlatform) NewTrayPanel(_ platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	p.lastPanel = &threadedFakeTrayPanel{
		fakeThreadedWindow: &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}},
		h:                  h,
		w:                  opts.Width,
		ht:                 opts.Height,
	}
	return p.lastPanel, nil
}

func TestThreadedRenderTrayPanelLifecycle(t *testing.T) {
	dev := webgputest.New()
	backend := newWebGPUTestBackend(dev)
	plat := &threadedFakeTrayPanelPlatform{fakeThreadedPlatform: newFakeThreadedPlatform()}
	app := newApp(plat, nil)
	app.gpu = backend
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec
	defer exec.shutdown(nil)

	icon := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	icon.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	tr, err := app.NewTray(TrayOptions{
		Icon: icon,
		Panel: &TrayPanelOptions{
			Width: 280, Height: 200,
			Root: newView(func(*Cx) Element { return Div().ID("tray-panel-box").Size(80) }),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	exec.mu.Lock()
	slotsBefore := len(exec.slots)
	exec.mu.Unlock()
	if slotsBefore != 0 {
		t.Fatalf("expected lazy tray panel to register 0 slots before first open, got %d", slotsBefore)
	}

	tr.OpenPanel()
	pw := plat.lastPanel
	if pw == nil || tr.panel.rt == nil {
		t.Fatal("expected tray panel window runtime on first OpenPanel")
	}
	rt := tr.panel.rt
	if !rt.offThreadSurface {
		t.Fatal("expected tray panel to register off-thread surface with threaded executor")
	}

	(*platformHandler)(rt).Frame(platform.FrameInfo{Signal: time.Now()})
	waitForCond(t, "tray panel initial present", 2*time.Second, func() bool {
		drainFakePlatform(plat.fakeThreadedPlatform)
		return rt.visualGen >= 1
	})

	tr.ClosePanel()
	if !rt.frozenTrayPanel() || pw.hides != 1 {
		t.Fatalf("expected hidden tray panel frozen (frozen=%v hides=%d)", rt.frozenTrayPanel(), pw.hides)
	}
	pw.requests.Store(0)
	rt.markDirty()
	if got := pw.requests.Load(); got != 0 {
		t.Fatalf("frozen tray panel requested %d frames while hidden, want 0", got)
	}

	genBeforeReopen := rt.visualGen
	tr.OpenPanel()
	(*platformHandler)(rt).Frame(platform.FrameInfo{Signal: time.Now()})
	waitForCond(t, "tray panel second present", 2*time.Second, func() bool {
		drainFakePlatform(plat.fakeThreadedPlatform)
		return rt.visualGen > genBeforeReopen
	})

	tr.Close()
	if !pw.held.Load() {
		t.Fatal("expected tray panel DeferredDestroy hold on close")
	}
	waitForCond(t, "tray panel DeferredDestroy release", 2*time.Second, func() bool {
		drainFakePlatform(plat.fakeThreadedPlatform)
		return pw.released.Load() == 1
	})
}

func TestThreadedRenderTrayPanelFitContent(t *testing.T) {
	dev := webgputest.New()
	backend := newWebGPUTestBackend(dev)
	plat := &threadedFakeTrayPanelPlatform{fakeThreadedPlatform: newFakeThreadedPlatform()}
	app := newApp(plat, nil)
	app.gpu = backend
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec
	defer exec.shutdown(nil)

	boxH := float32(120)
	var fitView View
	fitView = newView(func(*Cx) Element {
		return Div().ID("tray-fit-box").Width(280).Height(boxH)
	})

	icon := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	icon.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	tr, err := app.NewTray(TrayOptions{
		Icon: icon,
		Panel: &TrayPanelOptions{
			Width:      280,
			FitContent: true,
			MinHeight:  40,
			MaxHeight:  400,
			Root:       fitView,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	tr.OpenPanel()
	pw := plat.lastPanel
	if pw == nil || tr.panel.rt == nil {
		t.Fatal("expected tray panel runtime on first OpenPanel")
	}
	rt := tr.panel.rt
	if !rt.offThreadSurface {
		t.Fatal("expected off-thread surface for FitContent tray panel")
	}
	if rt.height != 120 || pw.ht != 120 {
		t.Fatalf("expected prepareFitBeforeShow height=120, got rt.height=%v pw.ht=%v", rt.height, pw.ht)
	}

	(*platformHandler)(rt).Frame(platform.FrameInfo{Signal: time.Now()})
	waitForCond(t, "fit tray panel initial present", 2*time.Second, func() bool {
		drainFakePlatform(plat.fakeThreadedPlatform)
		return rt.visualGen >= 1
	})

	genAfterFirst := rt.visualGen
	boxH = 210
	rt.invalidate(fitView)
	rt.markDirty()
	(*platformHandler)(rt).Frame(platform.FrameInfo{Signal: time.Now()})
	waitForCond(t, "fit tray panel passFitResize present", 2*time.Second, func() bool {
		drainFakePlatform(plat.fakeThreadedPlatform)
		if rt.height != 210 || pw.ht != 210 {
			return false
		}
		if rt.needsFrame {
			(*platformHandler)(rt).Frame(platform.FrameInfo{Signal: time.Now()})
		}
		return rt.visualGen > genAfterFirst
	})

	tr.Close()
	if !pw.held.Load() {
		t.Fatal("expected DeferredDestroy hold on FitContent tray panel close")
	}
	waitForCond(t, "fit tray panel DeferredDestroy release", 2*time.Second, func() bool {
		drainFakePlatform(plat.fakeThreadedPlatform)
		return pw.released.Load() == 1
	})
}

type fontProbeSurface struct {
	*gatedSurface
	key     scene.GlyphKey
	postOK  atomic.Bool
	hasPost atomic.Bool
}

func (s *fontProbeSurface) Render(sc *scene.Scene, rast scene.GlyphRasterizer) error {
	err := s.gatedSurface.Render(sc, rast)
	if rast != nil && s.key != (scene.GlyphKey{}) {
		_, _, _, ok := rast.RasterizeGlyph(s.key)
		s.postOK.Store(ok)
		s.hasPost.Store(true)
	}
	return err
}

func TestShutdownSkipsFontSystemCloseWhenRenderThreadTimedOut(t *testing.T) {
	if !(inlineRenderExecutor{}).shutdownStopped() {
		t.Fatal("inlineRenderExecutor.shutdownStopped() = false, want true")
	}

	setupBlocked := func(t *testing.T, plat platform.Platform) (*App, *text.FontSystem, *threadedRenderExecutor, *fontProbeSurface, chan struct{}) {
		t.Helper()
		fonts, err := text.NewFontSystem(text.Options{System: false})
		if err != nil {
			t.Fatal(err)
		}
		para := fonts.Layout("A", text.Style{Size: 16}, text.LayoutOptions{})
		if len(para.Lines) == 0 || len(para.Lines[0].Glyphs) == 0 {
			fonts.Close()
			t.Fatal("failed to shape sample glyph")
		}
		g := para.Lines[0].Glyphs[0]
		probeKey := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size}

		gate := make(chan struct{})
		surf := &fontProbeSurface{gatedSurface: newGatedSurface(gate), key: probeKey}
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf

		app := newApp(plat, fonts)
		app.gpu = backend
		exec := newThreadedRenderExecutor(app, backend)
		baseTime := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		var nowCalls atomic.Int64
		exec.nowFn = func() time.Time {
			if nowCalls.Add(1) == 1 {
				return baseTime
			}
			return baseTime.Add(threadedShutdownTimeout + time.Millisecond)
		}
		app.executor = exec
		return app, fonts, exec, surf, gate
	}

	t.Run("App.shutdown", func(t *testing.T) {
		app, fonts, exec, surf, gate := setupBlocked(t, newFakeThreadedPlatform())
		w := newWindowRuntime(app, "w1", WindowOptions{Width: 320, Height: 240}, nil)
		app.windows = append(app.windows, w)
		exec.registerWindow(w, platform.SurfaceTarget{WaylandSurface: 1})
		exec.submit(renderSubmission{window: w, generation: 1, width: 320, height: 240, scene: &scene.Scene{}}, nil)

		select {
		case <-surf.enterRender:
		case <-time.After(2 * time.Second):
			close(gate)
			fonts.Close()
			t.Fatal("render thread did not enter Render")
		}

		app.shutdown()
		if exec.shutdownStopped() {
			close(gate)
			fonts.Close()
			t.Fatal("expected shutdownStopped() == false after shutdown timeout")
		}
		if app.fonts != fonts {
			close(gate)
			fonts.Close()
			t.Fatal("App.shutdown closed/cleared app.fonts while render thread was still running")
		}

		close(gate)
		waitForCond(t, "render thread exit after gate release", 2*time.Second, exec.shutdownStopped)
		if !exec.shutdownStopped() {
			fonts.Close()
			t.Fatal("expected shutdownStopped() == true once render thread exited")
		}
		if !surf.hasPost.Load() || !surf.postOK.Load() {
			fonts.Close()
			t.Fatalf("post-shutdown GlyphRasterizer probe failed: has=%v ok=%v", surf.hasPost.Load(), surf.postOK.Load())
		}
		fonts.Close()
	})

	t.Run("Headless.pump", func(t *testing.T) {
		app, fonts, exec, surf, gate := setupBlocked(t, nil)
		h := &Headless{headlessApp: &headlessApp{app: app, stop: make(chan struct{})}}
		w := app.openHeadless(WindowOptions{Width: 320, Height: 240}, newView(func(*Cx) Element { return Div() }))
		h.w = w

		pumpDone := make(chan struct{})
		go func() {
			defer close(pumpDone)
			h.pump()
		}()

		h.do(func() {
			exec.registerWindow(w, platform.SurfaceTarget{WaylandSurface: 1})
			exec.submit(renderSubmission{window: w, generation: 1, width: 320, height: 240, scene: &scene.Scene{}}, nil)
		})
		select {
		case <-surf.enterRender:
		case <-time.After(2 * time.Second):
			close(gate)
			h.Close()
			<-pumpDone
			fonts.Close()
			t.Fatal("render thread did not enter Render")
		}

		h.Close()
		select {
		case <-pumpDone:
		case <-time.After(2 * time.Second):
			close(gate)
			<-pumpDone
			fonts.Close()
			t.Fatal("Headless.pump did not return after shutdown timeout")
		}
		if exec.shutdownStopped() {
			close(gate)
			fonts.Close()
			t.Fatal("expected shutdownStopped() == false after Headless.pump shutdown timeout")
		}
		if app.fonts != fonts {
			close(gate)
			fonts.Close()
			t.Fatal("Headless.pump closed/cleared app.fonts while render thread was still running")
		}

		close(gate)
		waitForCond(t, "headless render thread exit after gate release", 2*time.Second, exec.shutdownStopped)
		if !exec.shutdownStopped() {
			fonts.Close()
			t.Fatal("expected shutdownStopped() == true once render thread exited")
		}
		if !surf.hasPost.Load() || !surf.postOK.Load() {
			fonts.Close()
			t.Fatalf("post-pump GlyphRasterizer probe failed: has=%v ok=%v", surf.hasPost.Load(), surf.postOK.Load())
		}
		fonts.Close()
	})
}

func TestThreadedRenderDrainReceiptsReentrantNoAlias(t *testing.T) {
	backend := newFakeScriptedBackend()
	exec := newThreadedRenderExecutor(nil, backend)
	defer exec.shutdown(nil)

	var (
		outerCalls atomic.Int32
		innerCalls atomic.Int32
		midBatch   = make(chan struct{})
		pusherDone = make(chan struct{})
	)
	// Simulate concurrent receipt pushes from the render thread while the UI thread drains reentrantly.
	go func() {
		defer close(pusherDone)
		for i := range 200 {
			exec.mu.Lock()
			exec.pushReceiptLocked(renderReceipt{
				deviceEpoch: uint64(i + 1),
				outcome:     renderRevoked,
				releaseDestroy: func() {
					innerCalls.Add(1)
				},
			})
			exec.mu.Unlock()
			if i == 50 {
				close(midBatch)
			}
		}
	}()

	<-midBatch
	exec.mu.Lock()
	exec.pushReceiptLocked(renderReceipt{
		outcome: renderRevoked,
		releaseDestroy: func() {
			outerCalls.Add(1)
			// Reentrant drain must not alias or mutate the active outer slice.
			exec.drainReceiptsMode(false)
		},
	})
	exec.pushReceiptLocked(renderReceipt{
		outcome: renderRevoked,
		releaseDestroy: func() {
			outerCalls.Add(1)
		},
	})
	exec.mu.Unlock()

	exec.drainReceiptsMode(false)
	<-pusherDone
	exec.drainReceiptsMode(false)

	if outerCalls.Load() != 2 {
		t.Fatalf("outer reentrant batch lost receipts: got %d, want 2", outerCalls.Load())
	}
	if innerCalls.Load() != 200 {
		t.Fatalf("concurrent receipts lost during reentrant drain: got %d, want 200", innerCalls.Load())
	}
	exec.mu.Lock()
	sameAlias := cap(exec.receipts) > 0 && cap(exec.drainBuf) > 0 && &exec.receipts[:1][0] == &exec.drainBuf[:1][0]
	exec.mu.Unlock()
	if sameAlias {
		t.Fatal("e.receipts and e.drainBuf ended up aliasing the same backing array")
	}
}

type shutdownSafetyFakePlatform struct {
	*fakeThreadedPlatform
	abandonedCalls atomic.Int32
}

func (p *shutdownSafetyFakePlatform) MarkRenderThreadAbandoned() {
	p.abandonedCalls.Add(1)
}

func TestFallbackToInlineTimeoutOrphansExecutorAndIsolatesGPU(t *testing.T) {
	gate := make(chan struct{})
	oldSurf := newGatedSurface(gate)
	oldBackend := newFakeScriptedBackend()
	oldBackend.surfaces[1] = oldSurf

	newSurfOld := newGatedSurface(nil)
	newSurfFresh := newGatedSurface(nil)
	newBackend := newFakeScriptedBackend()
	newBackend.surfaces[1] = newSurfOld
	newBackend.surfaces[2] = newSurfFresh

	fonts, err := text.NewFontSystem(text.Options{System: false})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	plat := &shutdownSafetyFakePlatform{fakeThreadedPlatform: newFakeThreadedPlatform()}
	app := newApp(plat, fonts)
	var reported []error
	app.OnError(func(err error) { reported = append(reported, err) })
	app.gpu = oldBackend
	app.newGPUBackendFn = func() gpuBackend { return newBackend }

	view := newView(func(*Cx) Element { return Div().Size(100) })
	w := newWindowRuntime(app, "w1", WindowOptions{Width: 200, Height: 120}, view)
	hw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
	w.plat = hw

	wNew := newWindowRuntime(app, "w2", WindowOptions{Width: 200, Height: 120}, view)
	hwNew := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 2}}
	wNew.plat = hwNew
	app.windows = append(app.windows, w, wNew)

	oldExec := newThreadedRenderExecutor(app, oldBackend)
	// Fast-forward wall clock on shutdown wait so the timeout triggers immediately without waiting 2s.
	var clockStep atomic.Int64
	oldExec.nowFn = func() time.Time {
		step := clockStep.Add(1)
		return time.Unix(1000, 0).Add(time.Duration(step) * 5 * time.Second)
	}
	app.executor = oldExec
	oldExec.registerWindow(w, hw.target)
	w.produceFrame(true)

	select {
	case <-oldSurf.enterRender:
	case <-time.After(2 * time.Second):
		close(gate)
		t.Fatal("render thread did not enter old surface Render")
	}

	app.fallbackToInline()
	if oldExec.shutdownStopped() {
		close(gate)
		t.Fatal("expected old executor to remain unstopped while Render is blocked")
	}
	if len(app.orphanedExecutors) != 1 || app.orphanedExecutors[0] != oldExec {
		close(gate)
		t.Fatalf("orphanedExecutors = %v, want [%p]", app.orphanedExecutors, oldExec)
	}
	if plat.abandonedCalls.Load() == 0 {
		close(gate)
		t.Fatal("fallbackToInline did not notify platform.ShutdownSafety on timeout")
	}
	if app.gpu != newBackend {
		close(gate)
		t.Fatal("fallbackToInline reused the old gpuBackend instead of allocating an isolated backend")
	}
	if app.allExecutorsStopped() {
		close(gate)
		t.Fatal("allExecutorsStopped must be false while orphaned executor is running")
	}
	if !w.offThreadSurface || w.surface != nil {
		close(gate)
		t.Fatalf("stalled old window got rebound or relinquished: offThreadSurface=%v surface=%v", w.offThreadSurface, w.surface)
	}
	hw.offThreadMu.Lock()
	oldOffThreadCalls := slices.Clone(hw.offThreadCalls)
	hw.offThreadMu.Unlock()
	if !slices.Equal(oldOffThreadCalls, []bool{true}) {
		close(gate)
		t.Fatalf("old window SetOffThreadSurface calls = %v, want [true]", oldOffThreadCalls)
	}
	if len(reported) == 0 {
		close(gate)
		t.Fatal("expected App.OnError report for stalled off-thread window during inline fallback")
	}
	if wNew.offThreadSurface || wNew.surface != newSurfFresh {
		close(gate)
		t.Fatalf("new window inline fallback failed: offThread=%v surface=%v want false/%p", wNew.offThreadSurface, wNew.surface, newSurfFresh)
	}
	if w.hasRenderSurface() {
		close(gate)
		t.Fatal("stalled old window must report hasRenderSurface() == false on inline executor")
	}

	// Verify orphaned old window survives inline Resized/produceFrame/Frame/recoverGPU
	// without nil-surface panic or creating a duplicate inline Surface.
	(*platformHandler)(w).Resized(300, 200, 1)
	w.produceFrame(true)
	(*platformHandler)(w).Frame(platform.FrameInfo{})
	app.recoverGPU()
	if w.surface != nil || !w.offThreadSurface {
		close(gate)
		t.Fatalf("recoverGPU rebound stalled old window: surface=%v offThreadSurface=%v", w.surface, w.offThreadSurface)
	}

	// Shutting down while orphaned executor is still blocked must preserve fonts and OffThreadSurface ownership.
	app.shutdown()
	if app.fonts != fonts {
		close(gate)
		t.Fatal("App.shutdown freed fonts while orphaned executor was still blocked")
	}
	hw.offThreadMu.Lock()
	afterShutdownCalls := slices.Clone(hw.offThreadCalls)
	hw.offThreadMu.Unlock()
	if !slices.Equal(afterShutdownCalls, []bool{true}) || !w.offThreadSurface {
		close(gate)
		t.Fatalf("App.shutdown prematurely relinquished OffThreadSurface while orphaned executor active: calls=%v offThread=%v",
			afterShutdownCalls, w.offThreadSurface)
	}

	close(gate)
	waitForCond(t, "orphaned executor exit after gate release", 2*time.Second, app.allExecutorsStopped)
	if !oldSurf.abandoned.Load() {
		t.Fatal("old surface was not marked Abandoned after orphaned shutdown unblocked")
	}
	oldSurf.mu.Lock()
	oldClosed := oldSurf.closed
	oldSurf.mu.Unlock()
	if oldClosed {
		t.Fatal("old abandoned surface must not have Close() called after unblock")
	}
	fonts.Close()
}

type spyClosableRasterizer struct {
	closed atomic.Int32
	onDone func()
}

func (s *spyClosableRasterizer) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	return nil, 0, 0, false
}

func (s *spyClosableRasterizer) Close() {
	s.closed.Add(1)
	if s.onDone != nil {
		s.onDone()
	}
}

func TestThreadedRenderExecutorClosesGlyphRasterizer(t *testing.T) {
	t.Run("unstarted", func(t *testing.T) {
		spy := &spyClosableRasterizer{}
		exec := &threadedRenderExecutor{
			raster: spy,
			signal: newChanSignal(),
			slots:  make(map[*windowRuntime]*renderWindowSlot),
		}
		exec.cond = sync.NewCond(&exec.mu)
		exec.shutdown(nil)
		if got := spy.closed.Load(); got != 1 {
			t.Fatalf("unstarted shutdown Close calls = %d, want 1", got)
		}
	})

	t.Run("started", func(t *testing.T) {
		var closedBeforeDone atomic.Bool
		var doneCh chan struct{}
		spy := &spyClosableRasterizer{
			onDone: func() {
				select {
				case <-doneCh:
				default:
					closedBeforeDone.Store(true)
				}
			},
		}
		exec := &threadedRenderExecutor{
			raster: spy,
			signal: newChanSignal(),
			slots:  make(map[*windowRuntime]*renderWindowSlot),
		}
		exec.cond = sync.NewCond(&exec.mu)
		exec.mu.Lock()
		exec.startLocked()
		doneCh = exec.done
		exec.mu.Unlock()
		exec.shutdown(nil)
		<-doneCh
		if got := spy.closed.Load(); got != 1 {
			t.Fatalf("started shutdown Close calls = %d, want 1", got)
		}
		if !closedBeforeDone.Load() {
			t.Fatal("GlyphRasterizer.Close did not complete before executor done channel closed")
		}
	})

	t.Run("multiWindowCloseKeepsRasterizerUntilShutdown", func(t *testing.T) {
		spy := &spyClosableRasterizer{}
		exec := &threadedRenderExecutor{
			raster: spy,
			signal: newChanSignal(),
			slots:  make(map[*windowRuntime]*renderWindowSlot),
		}
		exec.cond = sync.NewCond(&exec.mu)
		w1 := &windowRuntime{id: "w1"}
		w2 := &windowRuntime{id: "w2"}
		exec.mu.Lock()
		exec.ensureSlotLocked(w1)
		exec.ensureSlotLocked(w2)
		exec.startLocked()
		doneCh := exec.done
		exec.mu.Unlock()

		var released atomic.Bool
		exec.closeWindow(w1, func() { released.Store(true) })
		waitForCond(t, "first window close", 2*time.Second, func() bool {
			exec.drainReceipts()
			return released.Load()
		})
		if got := spy.closed.Load(); got != 0 {
			t.Fatalf("closing first window prematurely closed rasterizer %d time(s)", got)
		}
		exec.shutdown(nil)
		<-doneCh
		if got := spy.closed.Load(); got != 1 {
			t.Fatalf("shutdown Close calls = %d, want 1", got)
		}
	})

	t.Run("textRasterizerIdempotent", func(t *testing.T) {
		fs, err := text.NewFontSystem(text.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		r := fs.NewGlyphRasterizer()
		r.Close()
		r.Close()
		if _, _, _, ok := r.RasterizeGlyph(scene.GlyphKey{Face: 1, Glyph: 3, Size: 14}); ok {
			t.Fatal("closed text.GlyphRasterizer returned ok=true")
		}
	})
}

type blockingPresentWindow struct {
	fakeThreadedWindow
	completed []bool
	mu        sync.Mutex
}

func (w *blockingPresentWindow) PreparePresent() platform.PresentationFrame {
	return &hookPresentationFrame{}
}

func (w *blockingPresentWindow) CompletePresent(_ platform.PresentationFrame, presented bool) {
	w.mu.Lock()
	w.completed = append(w.completed, presented)
	w.mu.Unlock()
}

func TestThreadedRenderShutdownReleasesTrayPanelAndHandlesStoppingClose(t *testing.T) {
	testexcl.Exclusive(t)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = newGatedSurface(nil)
	backend.surfaces[2] = newGatedSurface(nil)

	gate := make(chan struct{})
	surfStopping := newGatedSurface(gate)
	backend.surfaces[3] = surfStopping

	plat := newFakeThreadedPlatform()
	app := newApp(plat, nil)
	exec := newThreadedRenderExecutor(app, backend)
	app.executor = exec

	view := newView(func(*Cx) Element { return Div().Size(80) })
	w1 := newWindowRuntime(app, "w1", WindowOptions{Width: 160, Height: 120}, view)
	w2 := newWindowRuntime(app, "w2", WindowOptions{Width: 160, Height: 120}, view)
	w3 := newWindowRuntime(app, "w3", WindowOptions{Width: 160, Height: 120}, view)
	pw1 := &blockingPresentWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}}
	pw2 := &blockingPresentWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 2}}}
	pw3 := &blockingPresentWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 3}}}
	w1.plat, w2.plat, w3.plat = pw1, pw2, pw3
	app.windows = []*windowRuntime{w1, w2, w3}

	exec.registerWindow(w1, pw1.target)
	exec.registerWindow(w2, pw2.target)
	exec.registerWindow(w3, pw3.target)
	w3.produceFrame(true)
	select {
	case <-surfStopping.enterRender:
	case <-time.After(2 * time.Second):
		close(gate)
		t.Fatal("w3 did not enter blocked Render")
	}
	// Stage pending frame with PresentationFrame on w2 before shutdown.
	w2.produceFrame(true)

	var cb1Done, cb2Done, relDuringStopping, relAfterStop atomic.Int32
	exec.shutdown(func() { cb1Done.Add(1) })
	exec.shutdown(func() { cb2Done.Add(1) })
	// Closing w2 while e.stopping && !e.stopped must still execute releaseDestroy and revoke pending PresentFrame.
	exec.closeWindow(w2, func() { relDuringStopping.Add(1) })

	close(gate)
	drainLoop := make(chan struct{})
	go func() {
		defer close(drainLoop)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			exec.drainReceipts()
			if exec.shutdownStopped() && cb1Done.Load() == 1 && cb2Done.Load() == 1 && relDuringStopping.Load() == 1 {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	<-drainLoop

	if cb1Done.Load() != 1 || cb2Done.Load() != 1 {
		t.Fatalf("shutdown callbacks lost: cb1=%d cb2=%d", cb1Done.Load(), cb2Done.Load())
	}
	if relDuringStopping.Load() != 1 {
		t.Fatalf("closeWindow during e.stopping lost releaseDestroy: %d", relDuringStopping.Load())
	}
	pw2.mu.Lock()
	pw2Completed := slices.Clone(pw2.completed)
	pw2.mu.Unlock()
	if len(pw2Completed) == 0 || pw2Completed[0] {
		t.Fatalf("pending PresentFrame during stopping was not revoked via CompletePresent(_, false): %v", pw2Completed)
	}

	// Closing another window/tray panel AFTER e.stopped must immediately release and not hang 250ms.
	exec.closeWindow(w1, func() { relAfterStop.Add(1) })
	if relAfterStop.Load() != 1 {
		t.Fatalf("closeWindow after e.stopped did not invoke releaseDestroy synchronously: %d", relAfterStop.Load())
	}
	startBounded := time.Now()
	if !exec.stopWindowBounded(w1, 250*time.Millisecond) {
		t.Fatal("stopWindowBounded after e.stopped returned false")
	}
	if elapsed := time.Since(startBounded); elapsed >= 100*time.Millisecond {
		t.Fatalf("stopWindowBounded after e.stopped stalled for %v", elapsed)
	}
	var cb3Done atomic.Int32
	exec.shutdown(func() { cb3Done.Add(1) })
	if cb3Done.Load() != 1 {
		t.Fatalf("shutdown(cb) after stopped did not invoke cb: %d", cb3Done.Load())
	}
}

func TestThreadedRenderShutdownDoneDeferredDuringSyncWait(t *testing.T) {
	plat := newFakeThreadedPlatform()
	app := newApp(plat, nil)
	exec := newThreadedRenderExecutor(app, newFakeScriptedBackend())

	var doneCalled atomic.Int32
	exec.mu.Lock()
	exec.stopping = true
	exec.stopped = true
	exec.receipts = append(exec.receipts, renderReceipt{
		onShutdownDone: func() { doneCalled.Add(1) },
	})
	exec.mu.Unlock()

	exec.drainReceiptsMode(true)
	if doneCalled.Load() != 0 {
		t.Fatal("onShutdownDone ran inside inSyncWait")
	}
	exec.mu.Lock()
	scheduled := exec.uiDrainScheduled
	exec.mu.Unlock()
	if !scheduled {
		t.Fatal("expected postDrain to be scheduled even when e.stopping is true")
	}
	drained := 0
	for {
		select {
		case fn := <-plat.work:
			fn()
			drained++
		default:
			goto doneDrain
		}
	}
doneDrain:
	if drained == 0 {
		t.Fatal("expected platform Post queue to receive e.postDrain")
	}
	if doneCalled.Load() != 1 {
		t.Fatalf("deferred onShutdownDone calls = %d, want 1", doneCalled.Load())
	}
}

func TestThreadedRenderDoesNotResubmitActiveFrameAcrossVSync(t *testing.T) {
	gate := make(chan struct{})
	surf := newGatedSurface(gate)
	backend := newFakeScriptedBackend()
	backend.surfaces[1] = surf

	h := NewHeadless(newView(func(*Cx) Element { return Div().Size(100) }), HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
	defer h.Close()

	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	defer func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
		h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
			h.w.plat = nil
		})
	}()

	select {
	case <-surf.enterRender:
	case <-time.After(2 * time.Second):
		t.Fatal("frame 1 did not enter Render")
	}

	// Next VSync fires with visualStale still true while gen 2 is inFlight on the render thread.
	h.do(func() {
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
	})
	exec.mu.Lock()
	slot := exec.slots[h.w]
	resubmitted := slot != nil && slot.hasPending
	exec.mu.Unlock()
	if resubmitted {
		t.Fatal("Frame() across VSync re-submitted identical active generation/size")
	}

	close(gate)
	waitForCond(t, "single frame rendered cleanly", 2*time.Second, func() bool {
		var ok bool
		h.do(func() { ok = !h.w.visualStale })
		return ok
	})
	surf.mu.Lock()
	gotRenders := len(surf.renders)
	surf.mu.Unlock()
	if gotRenders != 1 {
		t.Fatalf("surface render count = %d, want 1", gotRenders)
	}
}

type abandoningSurface struct {
	closeCount   atomic.Int32
	abandonCount atomic.Int32
	configCalls  []struct{ w, h int }
	mu           sync.Mutex
}

func (s *abandoningSurface) Configure(w, h int) error {
	s.mu.Lock()
	s.configCalls = append(s.configCalls, struct{ w, h int }{w, h})
	s.mu.Unlock()
	return nil
}
func (s *abandoningSurface) Render(*scene.Scene, scene.GlyphRasterizer) error { return nil }
func (s *abandoningSurface) Abandon()                                         { s.abandonCount.Add(1) }
func (s *abandoningSurface) Close()                                           { s.closeCount.Add(1) }

type blockingCreateBackend struct {
	mu           sync.Mutex
	enterCreate  chan struct{}
	unblock      chan struct{}
	failErr      error
	createdSurfs []*abandoningSurface
}

func (b *blockingCreateBackend) failed() bool                        { return false }
func (b *blockingCreateBackend) reset()                              {}
func (b *blockingCreateBackend) renderDiagnostics() (string, string) { return "fake", "FIFO" }
func (b *blockingCreateBackend) newSurface(platform.SurfaceTarget) (gpuSurface, error) {
	if b.enterCreate != nil {
		select {
		case <-b.enterCreate:
		default:
			close(b.enterCreate)
		}
	}
	if b.unblock != nil {
		<-b.unblock
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failErr != nil {
		return nil, b.failErr
	}
	s := &abandoningSurface{}
	b.createdSurfs = append(b.createdSurfs, s)
	return s, nil
}

func TestThreadedRenderAbandonedSurfaceSkipsCloseAndZeroSizeUnconfigures(t *testing.T) {
	t.Run("abandoned_createSurface_skips_close", func(t *testing.T) {
		backend := &blockingCreateBackend{
			enterCreate: make(chan struct{}),
			unblock:     make(chan struct{}),
		}
		exec := newThreadedRenderExecutor(nil, backend)
		defer exec.shutdown(nil)

		w := &windowRuntime{id: "w1", width: 100, height: 80, scale: 1}
		exec.registerWindow(w, platform.SurfaceTarget{WaylandSurface: 1})
		select {
		case <-backend.enterCreate:
		case <-time.After(2 * time.Second):
			close(backend.unblock)
			t.Fatal("cmdCreateSurface did not start")
		}
		if exec.stopWindowBounded(w, 5*time.Millisecond) {
			close(backend.unblock)
			t.Fatal("expected stopWindowBounded to timeout and mark slot abandoned")
		}
		close(backend.unblock)
		waitForCond(t, "abandoned slot surface created and discarded", 2*time.Second, func() bool {
			backend.mu.Lock()
			defer backend.mu.Unlock()
			return len(backend.createdSurfs) == 1
		})
		// Give executeCommand a moment to finish checking slot.abandoned after newSurface returns.
		exec.shutdown(nil)
		backend.mu.Lock()
		closed := backend.createdSurfs[0].closeCount.Load()
		backend.mu.Unlock()
		if closed != 0 {
			t.Fatalf("abandoned surface had Close() called %d times, want 0", closed)
		}
	})

	t.Run("createSurface_error_revokes_pending_presentFrame", func(t *testing.T) {
		backend := &blockingCreateBackend{
			enterCreate: make(chan struct{}),
			unblock:     make(chan struct{}),
			failErr:     errors.New("boom"),
		}
		h := NewHeadless(newView(func(*Cx) Element { return Div().Size(50) }), HeadlessOptions{Width: 100, Height: 80, ManualClock: true})
		defer h.Close()

		hw := &blockingPresentWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}}
		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			h.app.executor = exec
			h.w.plat = hw
			exec.registerWindow(h.w, hw.target)
		})
		defer func() {
			select {
			case <-backend.unblock:
			default:
				close(backend.unblock)
			}
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
			})
		}()

		select {
		case <-backend.enterCreate:
		case <-time.After(2 * time.Second):
			t.Fatal("cmdCreateSurface did not start")
		}
		h.do(func() {
			h.w.markDirty()
			h.w.produceFrame(true)
		})
		close(backend.unblock)

		waitForCond(t, "pending PresentFrame returned after createSurface error", 2*time.Second, func() bool {
			hw.mu.Lock()
			defer hw.mu.Unlock()
			return len(hw.completed) > 0
		})
		hw.mu.Lock()
		revoked := !hw.completed[0]
		hw.mu.Unlock()
		if !revoked {
			t.Fatal("expected pending PresentFrame to complete with presented=false")
		}
	})

	t.Run("zero_size_calls_Configure_0_0_and_skips", func(t *testing.T) {
		surf := &abandoningSurface{}
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf
		h := NewHeadless(newView(func(*Cx) Element { return Div().Size(100) }), HeadlessOptions{Width: 120, Height: 90, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			h.app.executor = exec
			h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
			exec.mu.Lock()
			if slot := exec.slots[h.w]; slot != nil {
				slot.surface = surf
			}
			exec.mu.Unlock()
			h.w.markDirty()
			h.w.produceFrame(true)
		})
		defer func() {
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
			})
		}()

		waitForCond(t, "initial configure 120x90", 2*time.Second, func() bool {
			var ok bool
			h.do(func() { ok = !h.w.visualStale })
			return ok
		})

		h.do(func() {
			(*platformHandler)(h.w).Resized(0, 0, 1)
			h.w.produceFrame(true)
		})
		waitForCond(t, "zero size unconfigures surface", 2*time.Second, func() bool {
			surf.mu.Lock()
			defer surf.mu.Unlock()
			if len(surf.configCalls) < 2 {
				return false
			}
			last := surf.configCalls[len(surf.configCalls)-1]
			return last.w == 0 && last.h == 0
		})
	})
}

type abandonedWebGPUDevice struct {
	*webgputest.Device
	mu              sync.Mutex
	abandonedHandle webgpu.Surface
	enteredCurrent  chan struct{}
	unblockCurrent  chan struct{}
	blockOnce       atomic.Bool
}

func (d *abandonedWebGPUDevice) CreateSurface(t platform.SurfaceTarget) (webgpu.Surface, error) {
	s, err := d.Device.CreateSurface(t)
	if err == nil {
		d.mu.Lock()
		if d.abandonedHandle == 0 {
			d.abandonedHandle = s
		}
		d.mu.Unlock()
	}
	return s, err
}

func (d *abandonedWebGPUDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	if d.blockOnce.CompareAndSwap(true, false) {
		close(d.enteredCurrent)
		<-d.unblockCurrent
	}
	return d.Device.CurrentTexture(s)
}

func TestThreadedRenderAbandonedWebGPUSurfaceSkipsUnconfigureAndRelease(t *testing.T) {
	baseDev := webgputest.New()
	baseDev.Strict = true
	dev := &abandonedWebGPUDevice{
		Device:         baseDev,
		enteredCurrent: make(chan struct{}),
		unblockCurrent: make(chan struct{}),
	}
	dev.blockOnce.Store(true)
	backend := newWebGPUTestBackend(dev)

	h := NewHeadless(newView(func(*Cx) Element { return Div().Size(100) }), HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
	defer h.Close()

	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	defer func() {
		select {
		case <-dev.unblockCurrent:
		default:
			close(dev.unblockCurrent)
		}
	}()

	select {
	case <-dev.enteredCurrent:
	case <-time.After(2 * time.Second):
		t.Fatal("render thread did not enter CurrentTexture")
	}

	var stopOK bool
	h.do(func() {
		stopOK = exec.stopWindowBounded(h.w, 5*time.Millisecond)
	})
	if stopOK {
		t.Fatal("stopWindowBounded unexpectedly succeeded while CurrentTexture was blocked")
	}

	close(dev.unblockCurrent)
	h.do(func() {
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		h.w.plat = nil
	})

	dev.mu.Lock()
	abandonedHandle := dev.abandonedHandle
	dev.mu.Unlock()
	if abandonedHandle == 0 {
		t.Fatal("expected non-zero abandoned Surface handle")
	}

	var unconfigCount, releaseCount int
	for _, c := range baseDev.Calls {
		if c.Handle != uint64(abandonedHandle) {
			continue
		}
		switch c.Method {
		case "UnconfigureSurface":
			unconfigCount++
		case "ReleaseSurface":
			releaseCount++
		}
	}
	if unconfigCount != 0 || releaseCount != 0 {
		t.Fatalf("abandoned surface handle %d had UnconfigureSurface=%d ReleaseSurface=%d, want 0/0",
			abandonedHandle, unconfigCount, releaseCount)
	}
	expectedLeak := fmt.Sprintf("webgputest: leaked Surface handle %d", abandonedHandle)
	for _, v := range baseDev.Violations {
		if v == nil || v.Error() != expectedLeak {
			t.Fatalf("unexpected webgputest Strict violation: %v (all=%v)", v, baseDev.Violations)
		}
	}
}

func TestThreadedRenderHasFrameActiveOcclusionAndSyncResize(t *testing.T) {
	t.Run("occlusion_revoke_allows_resubmit_while_old_inflight", func(t *testing.T) {
		gate := make(chan struct{})
		surf := newGatedSurface(gate)
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf

		h := NewHeadless(newView(func(*Cx) Element { return Div().Size(100) }), HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		hw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			fixedNow := time.Unix(2000, 0)
			exec.nowFn = func() time.Time { return fixedNow }
			h.app.executor = exec
			h.w.plat = hw
			h.w.display.Interval = 50 * time.Millisecond
			exec.registerWindow(h.w, hw.target)
			h.w.markDirty()
			h.w.produceFrame(true)
		})
		defer func() {
			select {
			case <-gate:
			default:
				close(gate)
			}
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
			})
		}()

		select {
		case <-surf.enterRender:
		case <-time.After(2 * time.Second):
			t.Fatal("initial frame did not enter Render")
		}

		// Occlude while inFlight is still blocked -> Frame() revokes slot.permitted.
		// Immediately un-occlude -> Frame() must not skip submission even if gen/size match inFlight.
		var activeAfterUnocclude, hasPendingAfterFrame bool
		h.do(func() {
			hw.occluded.Store(true)
			(*platformHandler)(h.w).Frame(platform.FrameInfo{})
			hw.occluded.Store(false)
			activeAfterUnocclude = exec.hasFrameActive(h.w, h.w.presented.gen, 200, 120)
			(*platformHandler)(h.w).Frame(platform.FrameInfo{})
			exec.mu.Lock()
			hasPendingAfterFrame = exec.slots[h.w] != nil && exec.slots[h.w].hasPending
			exec.mu.Unlock()
		})
		if activeAfterUnocclude {
			t.Fatal("hasFrameActive must return false after revokeWindow cleared slot.permitted")
		}
		if !hasPendingAfterFrame {
			t.Fatal("Frame after un-occlude did not resubmit pending frame while old inFlight lingered")
		}

		close(gate)
		waitForCond(t, "resubmitted frame after un-occlude presented", 2*time.Second, func() bool {
			var ok bool
			h.do(func() { ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen })
			return ok
		})
		surf.mu.Lock()
		gotRenders := len(surf.renders)
		surf.mu.Unlock()
		if gotRenders < 2 {
			t.Fatalf("surface renders = %d, want >= 2", gotRenders)
		}
	})

	t.Run("syncResize_hits_hasFrameActive_promotes_and_waits", func(t *testing.T) {
		gate := make(chan struct{})
		surf := newGatedSurface(gate)
		backend := newFakeScriptedBackend()
		backend.surfaces[1] = surf

		h := NewHeadless(newView(func(*Cx) Element { return Div().Size(100) }), HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		hw := &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			fixedNow := time.Unix(2000, 0)
			exec.nowFn = func() time.Time { return fixedNow }
			h.app.executor = exec
			h.w.plat = hw
			h.w.display.Interval = 50 * time.Millisecond
			exec.registerWindow(h.w, hw.target)
			h.w.markDirty()
			h.w.produceFrame(true)
		})
		defer func() {
			select {
			case <-gate:
			default:
				close(gate)
			}
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
			})
		}()

		select {
		case <-surf.enterRender:
		case <-time.After(2 * time.Second):
			t.Fatal("blocking frame did not enter Render")
		}

		var targetGen uint64
		h.do(func() {
			h.w.invalidate(h.w.root)
			h.w.produceFrame(true) // queues non-syncResize pending while frame 1 is inFlight
			targetGen = h.w.presented.gen
		})

		frameReturned := make(chan struct{})
		go func() {
			defer close(frameReturned)
			h.do(func() {
				(*platformHandler)(h.w).Frame(platform.FrameInfo{SyncResize: true})
			})
		}()

		waitForCond(t, "pending syncResize promoted", 2*time.Second, func() bool {
			exec.mu.Lock()
			defer exec.mu.Unlock()
			slot := exec.slots[h.w]
			return slot != nil && slot.hasPending && slot.pending.syncResize()
		})

		select {
		case <-frameReturned:
			t.Fatal("Frame(SyncResize: true) returned without waiting while active frame was still in flight")
		case <-time.After(20 * time.Millisecond):
		}

		close(gate)
		select {
		case <-frameReturned:
		case <-time.After(2 * time.Second):
			t.Fatal("Frame(SyncResize: true) did not finish after gate released")
		}

		var presented bool
		h.do(func() {
			presented = h.w.visualGen >= targetGen && !h.w.visualStale
		})
		if !presented {
			t.Fatalf("expected visualGen >= %d after Frame(SyncResize: true) waited", targetGen)
		}
	})
}

func TestThreadedRenderRecoverGPUSurfaceFailureRevokesPendingPresentFrame(t *testing.T) {
	backend := &blockingCreateBackend{
		enterCreate: make(chan struct{}),
		unblock:     make(chan struct{}),
	}
	close(backend.unblock)

	h := NewHeadless(newView(func(*Cx) Element { return Div().Size(60) }), HeadlessOptions{Width: 100, Height: 80, ManualClock: true})
	defer h.Close()

	hw := &blockingPresentWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}}
	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = hw
		exec.registerWindow(h.w, hw.target)
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	defer func() {
		backend.mu.Lock()
		ub := backend.unblock
		backend.mu.Unlock()
		if ub != nil {
			select {
			case <-ub:
			default:
				close(ub)
			}
		}
		h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
			h.w.plat = nil
		})
	}()

	waitForCond(t, "initial surface presented before recovery", 2*time.Second, func() bool {
		var ok bool
		h.do(func() { ok = !h.w.visualStale })
		return ok
	})

	hw.mu.Lock()
	hw.completed = nil
	hw.mu.Unlock()

	enterRecover := make(chan struct{})
	unblockRecover := make(chan struct{})
	backend.mu.Lock()
	backend.enterCreate = enterRecover
	backend.unblock = unblockRecover
	backend.failErr = errors.New("recover failed")
	backend.mu.Unlock()

	h.do(func() {
		exec.recoverDevice([]windowTargetSnapshot{{window: h.w, target: hw.target}})
	})

	select {
	case <-enterRecover:
	case <-time.After(2 * time.Second):
		t.Fatal("cmdRecoverGPU did not enter newSurface")
	}

	// Queue a frame whose PresentFrame must be completed with presented=false when recovery fails.
	h.do(func() {
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
	})
	close(unblockRecover)

	waitForCond(t, "pending PresentFrame returned after recoverGPU error", 2*time.Second, func() bool {
		hw.mu.Lock()
		defer hw.mu.Unlock()
		return len(hw.completed) > 0
	})
	hw.mu.Lock()
	revoked := !hw.completed[0]
	hw.mu.Unlock()
	if !revoked {
		t.Fatal("expected pending PresentFrame on recoverGPU failure to complete with presented=false")
	}
}

type blockingPresentWebGPUDevice struct {
	*webgputest.Device
	mu             sync.Mutex
	surfaceHandle  webgpu.Surface
	enteredPresent chan struct{}
	unblockPresent chan struct{}
	blockOnce      atomic.Bool
}

func (d *blockingPresentWebGPUDevice) CreateSurface(t platform.SurfaceTarget) (webgpu.Surface, error) {
	s, err := d.Device.CreateSurface(t)
	if err == nil {
		d.mu.Lock()
		if d.surfaceHandle == 0 {
			d.surfaceHandle = s
		}
		d.mu.Unlock()
	}
	return s, err
}

func (d *blockingPresentWebGPUDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	if d.blockOnce.CompareAndSwap(true, false) {
		close(d.enteredPresent)
		<-d.unblockPresent
	}
	return d.Device.Present(s)
}

func TestThreadedRenderNewSurfaceAndSuboptimalReconfigureRecheck(t *testing.T) {
	t.Run("newSurface_abandoned_during_create_skips_configure", func(t *testing.T) {
		backend := &blockingCreateBackend{
			enterCreate: make(chan struct{}),
			unblock:     make(chan struct{}),
		}
		h := NewHeadless(newView(func(*Cx) Element { return Div().Size(60) }), HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			h.app.executor = exec
			h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
		})
		defer func() {
			select {
			case <-backend.unblock:
			default:
				close(backend.unblock)
			}
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
			})
		}()

		select {
		case <-backend.enterCreate:
		case <-time.After(2 * time.Second):
			t.Fatal("cmdCreateSurface did not enter newSurface")
		}

		var stopped bool
		h.do(func() {
			stopped = exec.stopWindowBounded(h.w, 5*time.Millisecond)
		})
		if stopped {
			t.Fatal("expected stopWindowBounded to timeout and abandon slot while newSurface blocked")
		}

		close(backend.unblock)
		waitForCond(t, "newSurface created", 2*time.Second, func() bool {
			backend.mu.Lock()
			defer backend.mu.Unlock()
			return len(backend.createdSurfs) == 1
		})
		h.do(func() {
			exec.shutdown(nil)
		})

		backend.mu.Lock()
		surf := backend.createdSurfs[0]
		backend.mu.Unlock()
		surf.mu.Lock()
		cfgCount := len(surf.configCalls)
		surf.mu.Unlock()
		if cfgCount != 0 {
			t.Fatalf("Configure called %d times on abandoned slot after newSurface, want 0", cfgCount)
		}
		if surf.closeCount.Load() != 0 || surf.abandonCount.Load() != 1 {
			t.Fatalf("closeCount=%d abandonCount=%d, want 0/1", surf.closeCount.Load(), surf.abandonCount.Load())
		}
	})

	t.Run("newSurface_revoked_and_suspended_during_create_skips_configure", func(t *testing.T) {
		t.Run("revoked", func(t *testing.T) {
			backend := &blockingCreateBackend{
				enterCreate: make(chan struct{}),
				unblock:     make(chan struct{}),
			}
			h := NewHeadless(newView(func(*Cx) Element { return Div().Size(60) }), HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
			defer h.Close()

			var exec *threadedRenderExecutor
			h.do(func() {
				exec = newThreadedRenderExecutor(h.app, backend)
				h.app.executor = exec
				h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
				exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
			})
			defer func() {
				select {
				case <-backend.unblock:
				default:
					close(backend.unblock)
				}
				h.do(func() {
					exec.shutdown(nil)
					h.app.executor = inlineRenderExecutor{}
					h.w.plat = nil
				})
			}()

			select {
			case <-backend.enterCreate:
			case <-time.After(2 * time.Second):
				t.Fatal("cmdCreateSurface did not enter newSurface")
			}

			h.do(func() {
				exec.revokeWindow(h.w)
			})
			close(backend.unblock)

			waitForCond(t, "surface attached without initial Configure", 2*time.Second, func() bool {
				exec.mu.Lock()
				defer exec.mu.Unlock()
				slot := exec.slots[h.w]
				return slot != nil && slot.surface != nil
			})
			backend.mu.Lock()
			surf := backend.createdSurfs[0]
			backend.mu.Unlock()
			surf.mu.Lock()
			cfgCount := len(surf.configCalls)
			surf.mu.Unlock()
			if cfgCount != 0 {
				t.Fatalf("Configure called %d times after revokeWindow, want 0", cfgCount)
			}
		})

		t.Run("suspended_surfaceGen_advanced", func(t *testing.T) {
			backend := &blockingCreateBackend{
				enterCreate: make(chan struct{}),
				unblock:     make(chan struct{}),
			}
			h := NewHeadless(newView(func(*Cx) Element { return Div().Size(60) }), HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
			defer h.Close()

			var exec *threadedRenderExecutor
			h.do(func() {
				exec = newThreadedRenderExecutor(h.app, backend)
				h.app.executor = exec
				h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
				exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
			})
			defer func() {
				select {
				case <-backend.unblock:
				default:
					close(backend.unblock)
				}
				h.do(func() {
					exec.shutdown(nil)
					h.app.executor = inlineRenderExecutor{}
					h.w.plat = nil
				})
			}()

			select {
			case <-backend.enterCreate:
			case <-time.After(2 * time.Second):
				t.Fatal("cmdCreateSurface did not enter newSurface")
			}

			h.do(func() {
				exec.suspendSurface(h.w, h.w.surfaceGen+1)
			})
			close(backend.unblock)

			waitForCond(t, "stale surface closed cleanly", 2*time.Second, func() bool {
				backend.mu.Lock()
				defer backend.mu.Unlock()
				return len(backend.createdSurfs) == 1 && backend.createdSurfs[0].closeCount.Load() == 1
			})
			backend.mu.Lock()
			surf := backend.createdSurfs[0]
			backend.mu.Unlock()
			surf.mu.Lock()
			cfgCount := len(surf.configCalls)
			surf.mu.Unlock()
			if cfgCount != 0 {
				t.Fatalf("Configure called %d times on stale suspended surface, want 0", cfgCount)
			}
		})
	})

	t.Run("suboptimal_present_abandoned_during_present_skips_reconfigure", func(t *testing.T) {
		baseDev := webgputest.New()
		baseDev.Strict = true
		baseDev.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusSuboptimal, WithTexture: true}}
		dev := &blockingPresentWebGPUDevice{
			Device:         baseDev,
			enteredPresent: make(chan struct{}),
			unblockPresent: make(chan struct{}),
		}
		dev.blockOnce.Store(true)
		backend := newWebGPUTestBackend(dev)

		h := NewHeadless(newView(func(*Cx) Element { return Div().Size(80) }), HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
		defer h.Close()

		var exec *threadedRenderExecutor
		h.do(func() {
			exec = newThreadedRenderExecutor(h.app, backend)
			h.app.executor = exec
			h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
			exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
			h.w.markDirty()
			h.w.produceFrame(true)
		})
		defer func() {
			select {
			case <-dev.unblockPresent:
			default:
				close(dev.unblockPresent)
			}
		}()

		select {
		case <-dev.enteredPresent:
		case <-time.After(2 * time.Second):
			t.Fatal("render thread did not enter Suboptimal Present")
		}

		var stopOK bool
		h.do(func() {
			stopOK = exec.stopWindowBounded(h.w, 5*time.Millisecond)
		})
		if stopOK {
			t.Fatal("stopWindowBounded unexpectedly succeeded while Present was blocked")
		}

		close(dev.unblockPresent)
		h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
			h.w.plat = nil
		})

		sawPresent := false
		for _, call := range baseDev.Calls {
			if call.Method == "Present" {
				sawPresent = true
				continue
			}
			if sawPresent && call.Method == "ConfigureSurface" {
				t.Fatalf("ConfigureSurface called after Suboptimal Present while slot was abandoned: %+v", baseDev.Calls)
			}
		}
		if !sawPresent {
			t.Fatal("expected Present call before stopWindowBounded check")
		}
		dev.mu.Lock()
		handle := dev.surfaceHandle
		dev.mu.Unlock()
		expectedLeak := fmt.Sprintf("webgputest: leaked Surface handle %d", handle)
		for _, v := range baseDev.Violations {
			if v == nil || v.Error() != expectedLeak {
				t.Fatalf("unexpected Strict violation: %v (all=%v)", v, baseDev.Violations)
			}
		}
	})

	t.Run("suboptimal_present_revoked_or_epoch_changed_skips_reconfigure", func(t *testing.T) {
		for _, mode := range []string{"revoked", "epoch_advanced"} {
			t.Run(mode, func(t *testing.T) {
				baseDev := webgputest.New()
				baseDev.Strict = true
				baseDev.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusSuboptimal, WithTexture: true}}
				dev := &blockingPresentWebGPUDevice{
					Device:         baseDev,
					enteredPresent: make(chan struct{}),
					unblockPresent: make(chan struct{}),
				}
				dev.blockOnce.Store(true)
				var devCalls atomic.Int32
				backend := newWebGPUTestFactoryBackend(func() webgpu.Device {
					if devCalls.Add(1) == 1 {
						return dev
					}
					d := webgputest.New()
					d.Strict = true
					return d
				})

				h := NewHeadless(newView(func(*Cx) Element { return Div().Size(80) }), HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
				defer h.Close()

				var exec *threadedRenderExecutor
				h.do(func() {
					exec = newThreadedRenderExecutor(h.app, backend)
					h.app.executor = exec
					h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
					exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
					h.w.markDirty()
					h.w.produceFrame(true)
				})
				defer func() {
					select {
					case <-dev.unblockPresent:
					default:
						close(dev.unblockPresent)
					}
					h.do(func() {
						exec.shutdown(nil)
						h.app.executor = inlineRenderExecutor{}
						h.w.plat = nil
					})
				}()

				select {
				case <-dev.enteredPresent:
				case <-time.After(2 * time.Second):
					t.Fatal("render thread did not enter Suboptimal Present")
				}

				h.do(func() {
					if mode == "revoked" {
						exec.revokeWindow(h.w)
					} else {
						exec.recoverDevice([]windowTargetSnapshot{{
							window:     h.w,
							surfaceGen: h.w.surfaceGen + 1,
							target:     platform.SurfaceTarget{WaylandSurface: 1},
						}})
					}
				})

				close(dev.unblockPresent)
				waitForCond(t, "inFlight cleared after Suboptimal Present", 2*time.Second, func() bool {
					exec.mu.Lock()
					defer exec.mu.Unlock()
					slot := exec.slots[h.w]
					return slot != nil && !slot.inFlight
				})
				h.do(func() {
					exec.shutdown(nil)
				})

				sawPresent := false
				for _, call := range baseDev.Calls {
					if call.Method == "Present" {
						sawPresent = true
						continue
					}
					if sawPresent && call.Method == "ConfigureSurface" {
						t.Fatalf("%s: ConfigureSurface called after Suboptimal Present: %+v", mode, baseDev.Calls)
					}
				}
				if !sawPresent {
					t.Fatal("expected Present call")
				}
				if len(baseDev.Violations) != 0 {
					t.Fatalf("%s: Strict violations: %v", mode, baseDev.Violations)
				}
			})
		}
	})
}

type quotaSwitchDevice struct {
	*webgputest.Device
	failPresent atomic.Bool
}

func (d *quotaSwitchDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	if d.failPresent.Load() {
		d.Device.PresentStatus = webgpu.SurfaceStatusError
	}
	return d.Device.Present(s)
}

type threadedQuotaTestBackend struct {
	mu               sync.Mutex
	quota            *gpu.AbandonedQuota
	ctx              *gpu.Context
	devices          []*quotaSwitchDevice
	resets           atomic.Int32
	onHealthyPresent func(int)
	preSeedMax       bool
}

func (b *threadedQuotaTestBackend) ensureQuota() *gpu.AbandonedQuota {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.quota == nil {
		b.quota = gpu.NewAbandonedQuota()
	}
	return b.quota
}

func (b *threadedQuotaTestBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	b.mu.Lock()
	if b.quota == nil {
		b.quota = gpu.NewAbandonedQuota()
	}
	quota := b.quota
	if b.ctx == nil {
		base := webgputest.New()
		base.Strict = true
		d := &quotaSwitchDevice{Device: base}
		if len(b.devices) == 0 {
			d.failPresent.Store(true)
		}
		ctx, err := gpu.NewContextWithQuota(d, quota)
		if err != nil {
			b.mu.Unlock()
			return nil, err
		}
		b.ctx = ctx
		b.devices = append(b.devices, d)
		// On generation 1, pre-abandon surfaces up to the requested cap so the
		// test reaches overflow/exhaustion deterministically without 16 timer rounds.
		if len(b.devices) == 1 {
			preSeed := gpu.MaxAbandonedSurfaces - 1
			if b.preSeedMax {
				preSeed = gpu.MaxProcessAbandonedSurfaces
			}
			for range preSeed {
				s, err := ctx.NewSurface(t)
				if err != nil {
					b.mu.Unlock()
					return nil, err
				}
				if err := s.Configure(32, 32); err != nil {
					s.Close()
					b.mu.Unlock()
					return nil, err
				}
				var sc scene.Scene
				sc.Reset(32, 32, scene.Color{A: 1})
				_ = s.Render(&sc, nil)
				s.Close()
			}
		}
	}
	ctx := b.ctx
	b.mu.Unlock()
	s, err := ctx.NewSurface(t)
	if err != nil {
		return nil, err
	}
	return &threadedQuotaSurface{s: s, backend: b}, nil
}

func (b *threadedQuotaTestBackend) armNextFailure() {
	b.mu.Lock()
	if n := len(b.devices); n > 0 {
		b.devices[n-1].failPresent.Store(true)
	}
	b.mu.Unlock()
}

func (b *threadedQuotaTestBackend) failed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ctx != nil && b.ctx.DeviceError() != nil
}
func (b *threadedQuotaTestBackend) setOpenOptions(gpuOpenOptions) {}
func (b *threadedQuotaTestBackend) canFallbackSoftware() bool     { return false }
func (b *threadedQuotaTestBackend) usingSoftware() bool           { return false }
func (b *threadedQuotaTestBackend) abandonedOverflow() bool       { return b.ensureQuota().Overflow() }
func (b *threadedQuotaTestBackend) abandonedExhausted() bool      { return b.ensureQuota().Exhausted() }
func (b *threadedQuotaTestBackend) reset() {
	b.resets.Add(1)
	b.mu.Lock()
	ctx := b.ctx
	b.ctx = nil
	b.mu.Unlock()
	if ctx != nil {
		ctx.Close()
	}
}

type threadedQuotaSurface struct {
	s       *gpu.Surface
	backend *threadedQuotaTestBackend
}

func (q *threadedQuotaSurface) Configure(w, h int) error {
	return surfaceRenderError(q.s.Configure(w, h))
}
func (q *threadedQuotaSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	err := surfaceRenderError(q.s.Render(sc, r))
	if err == nil {
		q.backend.mu.Lock()
		devCount := len(q.backend.devices)
		if devCount >= 2 && q.backend.ctx != nil && q.backend.ctx.AbandonedSurfaces() >= gpu.MaxAbandonedSurfaces+1 {
			count := q.backend.ctx.AbandonedSurfaces()
			if q.backend.onHealthyPresent != nil {
				q.backend.onHealthyPresent(count)
			}
		}
		q.backend.mu.Unlock()
	}
	return err
}
func (q *threadedQuotaSurface) Abandon() { q.s.Abandon() }
func (q *threadedQuotaSurface) Close()   { q.s.Close() }

func TestThreadedRenderAbandonedQuotaPersistsAcrossRecoveryAndTerminatesFatal(t *testing.T) {
	t.Run("persists_across_rebuilds_clearing_gpuRecoveries_until_exhausted", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")

		quota := gpu.NewAbandonedQuota()
		gen2HealthySeen := make(chan struct{}, 1)
		var gen2InitialCount int
		var once sync.Once
		var backend *threadedQuotaTestBackend
		backend = &threadedQuotaTestBackend{
			quota: quota,
			onHealthyPresent: func(count int) {
				once.Do(func() {
					gen2InitialCount = count
					close(gen2HealthySeen)
				})
			},
		}

		plat := newScriptedPlatform()
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			now := time.Unix(9000, 0)
			app.clock = &now
			win := app.OpenWindow(WindowOptions{Title: "QuotaPersist", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
			go func() {
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					doneCh := make(chan bool, 1)
					app.Post(func() {
						if app.gpuState == gpuStateFatal || app.quitting {
							doneCh <- true
							return
						}
						if len(app.timers) > 0 {
							now = now.Add(1100 * time.Millisecond)
							app.runTimers()
						}
						// Once a replacement generation reaches steady healthy state
						// (clearing gpuRecoveries and gpuRecoveryStart), arm Present
						// failure and dirty the window to prove persistent quota stops
						// infinite rebuilds at MaxProcessAbandonedSurfaces.
						if win.rt != nil && !win.rt.closed && win.rt.surfaceState == surfaceReady &&
							!win.rt.visualStale && app.gpuRecoveries == 0 && app.gpuRecoveryStart.IsZero() &&
							quota.Overflow() {
							backend.armNextFailure()
							win.rt.markDirty()
						}
						doneCh <- false
					})
					select {
					case d := <-doneCh:
						if d {
							return
						}
					case <-time.After(100 * time.Millisecond):
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				app.Post(func() { app.Quit() })
			}()
		})

		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("Run = %v, want GPUStageDeviceLost after process abandoned limit exhausted", err)
		}
		select {
		case <-gen2HealthySeen:
		default:
			t.Fatal("generation 2 never reached initial healthy present")
		}
		if gen2InitialCount != gpu.MaxAbandonedSurfaces+1 {
			t.Fatalf("generation 2 initial AbandonedSurfaces = %d, want %d (must persist across rebuild)",
				gen2InitialCount, gpu.MaxAbandonedSurfaces+1)
		}
		if !quota.Exhausted() {
			t.Fatalf("expected quota Exhausted=true, got count=%d", quota.Count())
		}
		if gpu.ProcessAbandonedSurfaces() != 0 {
			t.Fatalf("isolated quota leaked into process quota: %d", gpu.ProcessAbandonedSurfaces())
		}

		backend.mu.Lock()
		devices := slices.Clone(backend.devices)
		backend.mu.Unlock()
		// Gen 1 hits 9, then gens 2..9 each recover once (clearing gpuRecoveries)
		// and abandon 1 handle (10..17), at which point cmdRecoverGPU refuses a 10th device.
		wantDevices := 1 + (gpu.MaxProcessAbandonedSurfaces - gpu.MaxAbandonedSurfaces)
		if len(devices) != wantDevices {
			t.Fatalf("devices created = %d, want %d (stopped at process limit without further rebuild)", len(devices), wantDevices)
		}
		for i, d := range devices {
			if len(d.Violations) != 0 {
				t.Fatalf("device %d Strict violations: %v", i, d.Violations)
			}
		}
		for _, w := range plat.windows {
			if !w.closed.Load() {
				t.Fatal("window was not closed on fatal abandoned quota exhaustion")
			}
		}
	})

	t.Run("immediate_exhaustion_blocks_cmdRecoverGPU_before_new_device", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")

		backend := &threadedQuotaTestBackend{quota: gpu.NewAbandonedQuota(), preSeedMax: true}
		plat := newScriptedPlatform()
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.OpenWindow(WindowOptions{Title: "QuotaImmediateExhaust", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
		})

		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("Run = %v, want GPUStageDeviceLost", err)
		}
		backend.mu.Lock()
		devices := slices.Clone(backend.devices)
		backend.mu.Unlock()
		if len(devices) != 1 {
			t.Fatalf("devices created = %d, want 1 (cmdRecoverGPU must not create replacement device after exhaustion)", len(devices))
		}
		if len(devices[0].Violations) != 0 {
			t.Fatalf("device 0 Strict violations: %v", devices[0].Violations)
		}
	})
}

type pipelineHookDevice struct {
	*webgputest.Device
	enteredShader chan struct{}
	unblockShader chan struct{}
	blockShader   atomic.Bool
	cfgCount      atomic.Int32
}

func (d *pipelineHookDevice) CreateShaderModule(desc webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	if d.blockShader.CompareAndSwap(true, false) {
		close(d.enteredShader)
		<-d.unblockShader
	}
	return d.Device.CreateShaderModule(desc)
}

func (d *pipelineHookDevice) ConfigureSurface(s webgpu.Surface, cfg webgpu.SurfaceConfiguration) {
	d.cfgCount.Add(1)
	d.Device.ConfigureSurface(s, cfg)
}

func TestThreadedRenderInitialConfigurePositiveAndNegativeControls(t *testing.T) {
	openWin := func(app *App) *Window {
		return app.OpenWindow(WindowOptions{Title: "InitCfg", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
	}

	t.Run("positive_initial_config_calls_ConfigureSurface_once", func(t *testing.T) {
		baseDev := webgputest.New()
		baseDev.Strict = true
		dev := &pipelineHookDevice{Device: baseDev}
		backend := newWebGPUTestBackend(dev)
		plat := newScriptedPlatform()

		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			win := openWin(app)
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					done := make(chan bool, 1)
					app.Post(func() {
						done <- win.rt != nil && win.rt.surfaceState == surfaceReady && !win.rt.visualStale
					})
					if <-done {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				app.Post(func() { app.Quit() })
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if got := dev.cfgCount.Load(); got != 1 {
			t.Fatalf("ConfigureSurface calls = %d, want 1 on positive initialConfig", got)
		}
		if len(baseDev.Violations) != 0 {
			t.Fatalf("Strict violations: %v", baseDev.Violations)
		}
	})

	t.Run("negative_after_newSurface_hide_same_size_show_attaches_unconfigured_then_renders", func(t *testing.T) {
		baseDev := webgputest.New()
		baseDev.Strict = true
		dev := &pipelineHookDevice{Device: baseDev}
		backend := newWebGPUTestBackend(dev)
		enterCreate := make(chan struct{})
		unblockCreate := make(chan struct{})
		var gateOnce sync.Once
		backend.onNewSurface = func(platform.SurfaceTarget) error {
			gateOnce.Do(func() {
				close(enterCreate)
				<-unblockCreate
			})
			return nil
		}
		defer func() {
			select {
			case <-unblockCreate:
			default:
				close(unblockCreate)
			}
		}()

		plat := newScriptedPlatform()
		var (
			cfgAtReady atomic.Int32
			sawReady   atomic.Bool
			surfReady  atomic.Bool
			readyCh    = make(chan struct{}, 1)
		)
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			win := openWin(app)
			go func() {
				select {
				case <-enterCreate:
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
					return
				}
				done := make(chan struct{})
				app.Post(func() {
					exec := app.executor.(*threadedRenderExecutor)
					exec.mu.Lock()
					exec.afterReceiptPushLocked = func(r renderReceipt) {
						if r.surfaceReady() && !sawReady.Swap(true) {
							cfgAtReady.Store(dev.cfgCount.Load())
							slot := exec.slots[win.rt]
							surfReady.Store(slot != nil && slot.surface != nil && !slot.configured)
							close(readyCh)
						}
					}
					exec.mu.Unlock()

					// Hide (revoke permission) and re-show at exact same size while newSurface blocks.
					(*platformHandler)(win.rt).VisibilityChanged(false)
					(*platformHandler)(win.rt).VisibilityChanged(true)
					win.rt.invalidate(newView(func(*Cx) Element { return Div().Size(80) }))
					win.rt.produceFrame(true)
					close(done)
				})
				<-done
				close(unblockCreate)

				select {
				case <-readyCh:
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
					return
				}
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					okCh := make(chan bool, 1)
					app.Post(func() {
						okCh <- !win.rt.visualStale && dev.cfgCount.Load() == 1
					})
					if <-okCh {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				app.Post(func() { app.Quit() })
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !sawReady.Load() || !surfReady.Load() || cfgAtReady.Load() != 0 {
			t.Fatalf("at surfaceReady: saw=%v healthyUnconfigured=%v cfgCount=%d, want true/true/0",
				sawReady.Load(), surfReady.Load(), cfgAtReady.Load())
		}
		if got := dev.cfgCount.Load(); got != 1 {
			t.Fatalf("final ConfigureSurface calls = %d, want 1 (from subsequent frame)", got)
		}
		if len(baseDev.Violations) != 0 {
			t.Fatalf("Strict violations: %v", baseDev.Violations)
		}
	})

	t.Run("negative_after_pipelines_permit_change_or_abandon_skips_ConfigureSurface", func(t *testing.T) {
		for _, mode := range []string{"permit_changed", "abandoned"} {
			t.Run(mode, func(t *testing.T) {
				baseDev := webgputest.New()
				baseDev.Strict = true
				dev := &pipelineHookDevice{
					Device:        baseDev,
					enteredShader: make(chan struct{}),
					unblockShader: make(chan struct{}),
				}
				dev.blockShader.Store(true)
				defer func() {
					select {
					case <-dev.unblockShader:
					default:
						close(dev.unblockShader)
					}
				}()
				backend := newWebGPUTestBackend(dev)
				plat := newScriptedPlatform()

				var (
					cfgAtReady atomic.Int32
					sawReady   atomic.Bool
					surfReady  atomic.Bool
					readyCh    = make(chan struct{}, 1)
					timedOut   atomic.Bool
				)
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
					app.OnError(func(error) {})
					win := openWin(app)
					go func() {
						select {
						case <-dev.enteredShader:
						case <-time.After(3 * time.Second):
							app.Post(func() { app.Quit() })
							return
						}

						if mode == "permit_changed" {
							done := make(chan struct{})
							app.Post(func() {
								exec := app.executor.(*threadedRenderExecutor)
								exec.mu.Lock()
								exec.afterReceiptPushLocked = func(r renderReceipt) {
									if r.surfaceReady() && !sawReady.Swap(true) {
										cfgAtReady.Store(dev.cfgCount.Load())
										slot := exec.slots[win.rt]
										surfReady.Store(slot != nil && slot.surface != nil && !slot.configured)
										close(readyCh)
									}
								}
								exec.mu.Unlock()
								(*platformHandler)(win.rt).VisibilityChanged(false)
								(*platformHandler)(win.rt).VisibilityChanged(true)
								win.rt.invalidate(newView(func(*Cx) Element { return Div().Size(80) }))
								win.rt.produceFrame(true)
								close(done)
							})
							<-done
							close(dev.unblockShader)

							select {
							case <-readyCh:
							case <-time.After(3 * time.Second):
								app.Post(func() { app.Quit() })
								return
							}
							deadline := time.Now().Add(3 * time.Second)
							for time.Now().Before(deadline) {
								okCh := make(chan bool, 1)
								app.Post(func() {
									okCh <- !win.rt.visualStale && dev.cfgCount.Load() == 1
								})
								if <-okCh {
									break
								}
								time.Sleep(5 * time.Millisecond)
							}
							app.Post(func() { app.Quit() })
						} else {
							done := make(chan struct{})
							app.Post(func() {
								exec := app.executor.(*threadedRenderExecutor)
								timedOut.Store(!exec.stopWindowBounded(win.rt, 5*time.Millisecond))
								close(done)
							})
							<-done
							close(dev.unblockShader)
							app.Post(func() { app.Quit() })
						}
					}()
				})
				if err != nil {
					t.Fatalf("%s Run = %v, want nil", mode, err)
				}
				if mode == "permit_changed" {
					if !sawReady.Load() || !surfReady.Load() || cfgAtReady.Load() != 0 {
						t.Fatalf("at surfaceReady: saw=%v healthyUnconfigured=%v cfgCount=%d, want true/true/0",
							sawReady.Load(), surfReady.Load(), cfgAtReady.Load())
					}
					if got := dev.cfgCount.Load(); got != 1 {
						t.Fatalf("final ConfigureSurface calls = %d, want 1", got)
					}
				} else {
					if !timedOut.Load() {
						t.Fatal("expected stopWindowBounded timeout while blocked in pipelines")
					}
					if got := dev.cfgCount.Load(); got != 0 {
						t.Fatalf("ConfigureSurface calls = %d, want 0 after abandonment", got)
					}
					if backend.ensureQuota().Count() != 1 {
						t.Fatalf("abandoned count = %d, want 1", backend.ensureQuota().Count())
					}
				}
			})
		}
	})
}

func TestThreadedRenderSuboptimalHideRevokeSameSizeReshow(t *testing.T) {
	baseDev := webgputest.New()
	baseDev.Strict = true
	baseDev.Acquisitions = []webgputest.Acquisition{
		{Status: webgpu.SurfaceStatusSuboptimal, WithTexture: true},
		{Status: webgpu.SurfaceStatusSuboptimal, WithTexture: true},
	}
	dev := &blockingPresentWebGPUDevice{
		Device:         baseDev,
		enteredPresent: make(chan struct{}),
		unblockPresent: make(chan struct{}),
	}
	dev.blockOnce.Store(true)
	backend := newWebGPUTestBackend(dev)

	view := newView(func(*Cx) Element { return Div().Size(80) })
	h := NewHeadless(view, HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
	defer h.Close()

	hw := &blockingPresentWindow{fakeThreadedWindow: fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}}
	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		h.w.plat = hw
		exec.registerWindow(h.w, hw.Target())
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	defer func() {
		select {
		case <-dev.unblockPresent:
		default:
			close(dev.unblockPresent)
		}
		h.do(func() {
			exec.shutdown(nil)
			h.app.executor = inlineRenderExecutor{}
			h.w.plat = nil
		})
	}()

	select {
	case <-dev.enteredPresent:
	case <-time.After(2 * time.Second):
		t.Fatal("frame 1 did not enter Suboptimal Present")
	}

	// Hide (revoke permitGen 1->2) and re-show at exact same 200x120 (permitGen 2->3) while Present blocks.
	var gen2 uint64
	h.do(func() {
		hw.occluded.Store(true)
		(*platformHandler)(h.w).VisibilityChanged(false)
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
		hw.occluded.Store(false)
		(*platformHandler)(h.w).VisibilityChanged(true)
		h.w.invalidate(view)
		h.w.produceFrame(true)
		gen2 = h.w.presented.gen
	})

	close(dev.unblockPresent)
	waitForCond(t, "frame 2 after same-size hide/show presented", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			exec.drainReceipts()
			ok = !h.w.visualStale && h.w.visualGen >= gen2
		})
		return ok
	})
	h.do(func() { exec.shutdown(nil) })

	// Call sequence must show Present #1 -> Present #2 with NO ConfigureSurface in between,
	// and ConfigureSurface AFTER Present #2 (proving suboptimalSeen was cleared by Frame 1 skip).
	var seq []string
	for _, call := range baseDev.Calls {
		if call.Method == "Present" || call.Method == "ConfigureSurface" {
			seq = append(seq, call.Method)
		}
	}
	wantSeq := []string{"ConfigureSurface", "Present", "Present", "ConfigureSurface"}
	if !slices.Equal(seq, wantSeq) {
		t.Fatalf("Present/ConfigureSurface sequence = %v, want %v", seq, wantSeq)
	}
	if len(baseDev.Violations) != 0 {
		t.Fatalf("Strict violations: %v", baseDev.Violations)
	}
}

func TestThreadedRenderSingleGenChangesAndLateCloseQuotaDedup(t *testing.T) {
	t.Run("deviceEpoch_and_surfaceGen_single_mutations_block_post_Present_reconfigure", func(t *testing.T) {
		for _, field := range []string{"deviceEpoch_only", "surfaceGen_only"} {
			t.Run(field, func(t *testing.T) {
				baseDev := webgputest.New()
				baseDev.Strict = true
				baseDev.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusSuboptimal, WithTexture: true}}
				dev := &blockingPresentWebGPUDevice{
					Device:         baseDev,
					enteredPresent: make(chan struct{}),
					unblockPresent: make(chan struct{}),
				}
				dev.blockOnce.Store(true)
				backend := newWebGPUTestBackend(dev)

				h := NewHeadless(newView(func(*Cx) Element { return Div().Size(80) }), HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
				defer h.Close()

				var exec *threadedRenderExecutor
				h.do(func() {
					exec = newThreadedRenderExecutor(h.app, backend)
					h.app.executor = exec
					h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}
					exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
					h.w.markDirty()
					h.w.produceFrame(true)
				})
				defer func() {
					select {
					case <-dev.unblockPresent:
					default:
						close(dev.unblockPresent)
					}
					h.do(func() {
						exec.shutdown(nil)
						h.app.executor = inlineRenderExecutor{}
						h.w.plat = nil
					})
				}()

				select {
				case <-dev.enteredPresent:
				case <-time.After(2 * time.Second):
					t.Fatal("did not enter Suboptimal Present")
				}

				h.do(func() {
					exec.mu.Lock()
					if field == "deviceEpoch_only" {
						exec.deviceEpoch++
					} else {
						exec.slots[h.w].surfaceGen++
					}
					exec.mu.Unlock()
				})

				close(dev.unblockPresent)
				waitForCond(t, "inFlight cleared", 2*time.Second, func() bool {
					exec.mu.Lock()
					defer exec.mu.Unlock()
					s := exec.slots[h.w]
					return s != nil && !s.inFlight
				})
				h.do(func() { exec.shutdown(nil) })

				sawPresent := false
				for _, call := range baseDev.Calls {
					if call.Method == "Present" {
						sawPresent = true
						continue
					}
					if sawPresent && call.Method == "ConfigureSurface" {
						t.Fatalf("%s: unexpected ConfigureSurface after Suboptimal Present: %+v", field, baseDev.Calls)
					}
				}
				if !sawPresent {
					t.Fatal("expected Present call")
				}
			})
		}
	})

	t.Run("ui_timeout_accounts_once_then_late_close_stays_one", func(t *testing.T) {
		baseDev := webgputest.New()
		baseDev.Strict = true
		dev := &pipelineHookDevice{
			Device:        baseDev,
			enteredShader: make(chan struct{}),
			unblockShader: make(chan struct{}),
		}
		dev.blockShader.Store(true)
		defer func() {
			select {
			case <-dev.unblockShader:
			default:
				close(dev.unblockShader)
			}
		}()
		backend := newWebGPUTestBackend(dev)
		plat := newScriptedPlatform()
		var (
			timedOut         atomic.Bool
			countImmediately int32
		)
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			win := app.OpenWindow(WindowOptions{Title: "TimeoutOnce", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
			go func() {
				select {
				case <-dev.enteredShader:
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
					return
				}
				done := make(chan struct{})
				app.Post(func() {
					exec := app.executor.(*threadedRenderExecutor)
					timedOut.Store(!exec.stopWindowBounded(win.rt, 5*time.Millisecond))
					countImmediately = int32(backend.ensureQuota().Count())
					close(done)
				})
				<-done
				close(dev.unblockShader)
				app.Post(func() { app.Quit() })
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !timedOut.Load() || countImmediately != 1 {
			t.Fatalf("timedOut=%v countImmediately=%d, want true/1", timedOut.Load(), countImmediately)
		}
		if got := backend.ensureQuota().Count(); got != 1 {
			t.Fatalf("after late close cleanup and Context.Close: quota count = %d, want 1", got)
		}
		for _, call := range baseDev.Calls {
			if call.Method == "UnconfigureSurface" || call.Method == "ReleaseSurface" {
				t.Fatalf("abandoned surface received forbidden %s: %+v", call.Method, baseDev.Calls)
			}
		}
	})
}

type rawRevokeConfigureSurface struct {
	mu        sync.Mutex
	enterCfg  chan [2]int
	gateCfg   chan struct{}
	valid     func() bool
	revoked   int
	sizes     [][2]int
	renders   int
	closeOnce bool
}

func (s *rawRevokeConfigureSurface) SetNextValidator(valid func() bool) {
	s.mu.Lock()
	s.valid = valid
	s.mu.Unlock()
}

func (s *rawRevokeConfigureSurface) Configure(w, h int) error {
	s.mu.Lock()
	enter := s.enterCfg
	gate := s.gateCfg
	if gate != nil {
		s.enterCfg = nil
		s.gateCfg = nil
	}
	valid := s.valid
	s.mu.Unlock()
	if enter != nil {
		enter <- [2]int{w, h}
	}
	if gate != nil {
		<-gate
	}
	if valid != nil && !valid() {
		s.mu.Lock()
		s.revoked++
		s.mu.Unlock()
		// Intentionally return raw gpu.ErrRevoked to verify configureWithValidator
		// normalizes every surface Configure implementation to ui errRevoked.
		return gpu.ErrRevoked
	}
	s.mu.Lock()
	s.sizes = append(s.sizes, [2]int{w, h})
	s.mu.Unlock()
	return nil
}

func (s *rawRevokeConfigureSurface) Render(*scene.Scene, scene.GlyphRasterizer) error {
	s.mu.Lock()
	s.renders++
	s.mu.Unlock()
	return nil
}

func (s *rawRevokeConfigureSurface) Close() {
	s.mu.Lock()
	s.closeOnce = true
	s.mu.Unlock()
}

func TestThreadedRenderConfigureRawGPURevokedDoesNotReportSurfaceError(t *testing.T) {
	enterCfg := make(chan [2]int, 1)
	gateCfg := make(chan struct{})
	var gateOnce sync.Once
	unlockGate := func() { gateOnce.Do(func() { close(gateCfg) }) }
	surf := &rawRevokeConfigureSurface{
		enterCfg: enterCfg,
		gateCfg:  gateCfg,
	}
	backend := newFakeScriptedBackend()
	backend.surfaces[0xCAFE] = surf

	h := NewHeadless(newView(func(*Cx) Element { return Div().Size(80) }), HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		exec.registerWindow(h.w, platform.SurfaceTarget{Kind: platform.SurfaceWayland, WaylandSurface: 0xCAFE})
		h.w.markDirty()
	})
	defer func() {
		unlockGate()
		if exec != nil {
			h.do(func() { exec.shutdown(nil) })
		}
		h.Close()
	}()

	var cfgSize [2]int
	select {
	case cfgSize = <-enterCfg:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial Configure")
	}
	if cfgSize != [2]int{160, 120} {
		t.Fatalf("first Configure size = %v, want [160 120]", cfgSize)
	}
	// Trigger a concurrent resize while Configure is in flight so validFn fails
	// and Configure returns raw gpu.ErrRevoked.
	h.Resize(240, 180, 1)
	unlockGate()

	waitForCond(t, "new size configured and rendered cleanly", 3*time.Second, func() bool {
		h.do(func() { exec.drainReceipts() })
		surf.mu.Lock()
		defer surf.mu.Unlock()
		return surf.revoked >= 1 && surf.renders >= 1 && slices.Contains(surf.sizes, [2]int{240, 180})
	})

	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected UI errors after raw gpu.ErrRevoked in Configure: %v", errs)
	}
}

type blockingRecreateDevice struct {
	*webgputest.Device
	creates       atomic.Int32
	enterRecreate chan struct{}
	unblock       chan struct{}
}

func (d *blockingRecreateDevice) CreateSurface(target platform.SurfaceTarget) (webgpu.Surface, error) {
	if d.creates.Add(1) == 2 {
		close(d.enterRecreate)
		<-d.unblock
	}
	return d.Device.CreateSurface(target)
}

func TestThreadedRenderLostRecreateHideRevokeSameSizeReshowReconfigures(t *testing.T) {
	baseDev := webgputest.New()
	baseDev.Strict = true
	baseDev.Acquisitions = []webgputest.Acquisition{
		{Status: webgpu.SurfaceStatusOptimal},
		{Status: webgpu.SurfaceStatusLost},
	}
	dev := &blockingRecreateDevice{
		Device:        baseDev,
		enterRecreate: make(chan struct{}),
		unblock:       make(chan struct{}),
	}
	var unblockOnce sync.Once
	unlock := func() { unblockOnce.Do(func() { close(dev.unblock) }) }
	defer unlock()

	backend := newWebGPUTestBackend(dev)
	var tick atomic.Int32
	view := newView(func(*Cx) Element {
		return Div().ID("box").Size(float32(40 + tick.Load()))
	})
	h := NewHeadless(view, HeadlessOptions{Width: 160, Height: 120, ManualClock: true})
	var exec *threadedRenderExecutor
	var hw *fakeThreadedWindow
	var gen1 uint64
	h.do(func() {
		hw = &fakeThreadedWindow{target: platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 1}}
		h.w.plat = hw
		exec = newThreadedRenderExecutor(h.app, backend)
		h.app.executor = exec
		exec.registerWindow(h.w, hw.Target())
		h.w.markDirty()
		h.w.produceFrame(true)
		gen1 = h.w.presented.gen
	})
	defer func() {
		unlock()
		if exec != nil {
			h.do(func() {
				exec.shutdown(nil)
				h.app.executor = inlineRenderExecutor{}
				h.w.plat = nil
			})
		}
		h.Close()
	}()

	waitForCond(t, "frame 1 presented", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			exec.drainReceipts()
			ok = !h.w.visualStale && h.w.visualGen >= gen1
		})
		return ok
	})

	// Frame 2 hits SurfaceStatusLost -> recreate releases h1 and blocks creating h2.
	var gen2 uint64
	h.do(func() {
		tick.Add(1)
		h.w.invalidate(view)
		h.w.produceFrame(true)
		gen2 = h.w.presented.gen
	})
	select {
	case <-dev.enterRecreate:
	case <-time.After(2 * time.Second):
		t.Fatal("render thread did not enter replacement CreateSurface during Lost recreate")
	}

	// While replacement CreateSurface blocks, hide and re-show at exact same 160x120.
	h.do(func() {
		hw.occluded.Store(true)
		(*platformHandler)(h.w).VisibilityChanged(false)
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
		hw.occluded.Store(false)
		(*platformHandler)(h.w).VisibilityChanged(true)
	})
	unlock()

	waitForCond(t, "revoked recreate receipt settles", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			exec.drainReceipts()
			ok = h.w.lastReceiptGen >= gen2
		})
		return ok
	})

	// Submit same-size 160x120 Frame 3; render thread must ConfigureSurface(h2, 160, 120) and Present.
	var gen3 uint64
	h.do(func() {
		tick.Add(1)
		h.w.invalidate(view)
		h.w.produceFrame(true)
		gen3 = h.w.presented.gen
	})
	waitForCond(t, "same-size frame 3 configures replacement handle and presents", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			exec.drainReceipts()
			ok = !h.w.visualStale && h.w.visualGen >= gen3
		})
		return ok
	})

	// Submit a 0x0 frame to verify slot.configured remained true for zero-size unconfigure.
	h.do(func() {
		sub := h.w.submission(h.w.presented)
		sub.generation = gen3 + 1
		sub.width = 0
		sub.height = 0
		exec.updateWindowSize(h.w, 0, 0)
		exec.submit(sub, nil)
	})
	waitForCond(t, "zero-size frame unconfigures replacement handle", 2*time.Second, func() bool {
		var ok bool
		h.do(func() {
			exec.drainReceipts()
			ok = h.w.lastReceiptGen >= gen3+1
		})
		return ok
	})
	h.do(func() { exec.shutdown(nil) })

	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected UI errors: %v", errs)
	}
	if len(baseDev.Violations) != 0 {
		t.Fatalf("webgputest Strict violations: %v", baseDev.Violations)
	}

	var surfaces []uint64
	for _, call := range baseDev.Calls {
		if call.Method == "CreateSurface" {
			surfaces = append(surfaces, call.Handle)
		}
	}
	if len(surfaces) != 2 || surfaces[1] == 0 || surfaces[1] == surfaces[0] {
		t.Fatalf("CreateSurface handles = %v, want 2 distinct non-zero handles: %+v", surfaces, baseDev.Calls)
	}
	h2 := surfaces[1]
	var seq []string
	for _, call := range baseDev.Calls {
		if h2 != 0 && call.Handle == h2 && (call.Method == "ConfigureSurface" || call.Method == "Present" || call.Method == "UnconfigureSurface") {
			seq = append(seq, call.Method)
		}
	}
	wantSeq := []string{"ConfigureSurface", "Present", "UnconfigureSurface"}
	if !slices.Equal(seq, wantSeq) {
		t.Fatalf("replacement handle %d sequence = %v, want %v (all calls=%+v)", h2, seq, wantSeq, baseDev.Calls)
	}
}
